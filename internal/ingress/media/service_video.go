// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Async video lifecycle (LC-08, FEAT-128): create persists a
// durable MEDIA_ESCROW + media_async_jobs row in
// CONNECT_TOKEN_ISSUED and submits through the injected upstream
// port at create time when wired (no prompt/model columns exist
// for a later worker claim; DEV-0083-C). Cancel during rendering
// moves to CLOSING_SETTLING so the rendered continuation settles
// its incurred millis and never releases as zero spend
// (AC-128-06). Completed assets expire to ASSET_TTL_EXPIRED with
// the staged output shredded (AC-128-02).

type JobRecord struct {
	ID                 string `json:"id"`
	OrgID              string `json:"org_id"`
	ProjectID          string `json:"project_id"`
	ConnectionID       string `json:"connection_id"`
	Modality           string `json:"modality"`
	EscrowID           string `json:"escrow_id"`
	StagedOutputFileID string `json:"staged_output_file_id,omitempty"`
	RenderedDurationMs int64  `json:"rendered_duration_ms"`
	ResolutionTier     string `json:"resolution_tier"`
	State              string `json:"state"`
	AssetExpiresAtMs   int64  `json:"asset_expires_at_ms"`
	CreatedAtMs        int64  `json:"created_at_ms"`
	// Transient create-time/finalizer fields (no DDL columns):
	// Model and Prompt are carried only on the in-memory record
	// returned by CreateVideoJob and passed to SubmitVideo.
	Model  string `json:"model,omitempty"`
	Prompt string `json:"-"`
	// Escrow economics are enriched from the ledger on reads.
	RateCardVersionID string                 `json:"rate_card_version_id,omitempty"`
	EscrowedPicos     fixedpoint.Uint128Pico `json:"-"`
	SettledPicos      fixedpoint.Uint128Pico `json:"-"`
	SettlementState   string                 `json:"settlement_state,omitempty"`
}

type CreateVideoRequest struct {
	Model           string
	Prompt          string
	DurationMs      int64
	ResolutionTier  string
	ReferenceFileID string
}

type FinalizeVideoRequest struct {
	// Model is supplied by the finalizer (dispatch-side record)
	// for settlement repricing (DEV-0083-C).
	Model              string
	Outcome            string // COMPLETED | FAILED
	RenderedDurationMs int64
	UsageKnown         bool
	StagedOutputFileID string
	// ZeroRenderVerified asserts the job never began rendering
	// (only valid from CONNECT_TOKEN_ISSUED); the escrow releases.
	ZeroRenderVerified bool
}

const videoJobColumns = `id, org_id, project_id, connection_id, modality,
	escrow_id, staged_output_file_id, rendered_duration_ms,
	resolution_tier, state, asset_expires_at_ms, created_at_ms`

func scanVideoJob(row interface{ Scan(dest ...any) error }) (*JobRecord, error) {
	var rec JobRecord
	var outFile, resolution sql.NullString
	var rendered sql.NullInt64
	if err := row.Scan(
		&rec.ID, &rec.OrgID, &rec.ProjectID, &rec.ConnectionID, &rec.Modality,
		&rec.EscrowID, &outFile, &rendered, &resolution, &rec.State,
		&rec.AssetExpiresAtMs, &rec.CreatedAtMs,
	); err != nil {
		return nil, err
	}
	if outFile.Valid {
		rec.StagedOutputFileID = outFile.String
	}
	if rendered.Valid {
		rec.RenderedDurationMs = rendered.Int64
	}
	if resolution.Valid {
		rec.ResolutionTier = resolution.String
	}
	return &rec, nil
}

func (s *Service) loadJobTx(ctx context.Context, tx *sql.Tx, scope Scope, videoID string) (*JobRecord, error) {
	row := tx.QueryRowContext(ctx, s.q(`SELECT `+videoJobColumns+` FROM media_async_jobs WHERE org_id = ? AND project_id = ? AND id = ?`), scope.OrgID, scope.ProjectID, videoID)
	rec, err := scanVideoJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return rec, nil
}

func (s *Service) enrichEscrow(ctx context.Context, scope Scope, rec *JobRecord) error {
	esc, err := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, rec.EscrowID)
	if err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			return ErrLedgerUnresolved
		}
		return err
	}
	rec.EscrowedPicos = esc.EscrowedPicos
	rec.SettledPicos = esc.SettledPicos
	rec.SettlementState = esc.State
	return nil
}

func (s *Service) loadJob(ctx context.Context, scope Scope, videoID string) (*JobRecord, error) {
	var rec *JobRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		r, lerr := s.loadJobTx(ctx, tx, scope, videoID)
		if lerr != nil {
			return lerr
		}
		rec = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.enrichEscrow(ctx, scope, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func (s *Service) CreateVideoJob(ctx context.Context, scope Scope, req CreateVideoRequest) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantVideoGeneration); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > MaxPromptBytes {
		return nil, fmt.Errorf("%w: prompt required and bounded", ErrInvalidInput)
	}
	if req.DurationMs <= 0 || req.DurationMs > MaxVideoDurationMs {
		return nil, fmt.Errorf("%w: duration_ms must be within (0,%d]", ErrInvalidInput, MaxVideoDurationMs)
	}
	resolution := strings.TrimSpace(req.ResolutionTier)
	if resolution == "" {
		resolution = "1080p"
	}
	if len(resolution) > 32 {
		return nil, fmt.Errorf("%w: resolution_tier out of bounds", ErrInvalidInput)
	}
	if req.ReferenceFileID != "" {
		if _, err := s.stagedReadyFile(ctx, scope, req.ReferenceFileID, staging.PurposeVision); err != nil {
			return nil, err
		}
	}
	if err := s.scanText(ctx, []byte(req.Prompt)); err != nil {
		return nil, err
	}
	versionID, connID, hold, err := s.Pricer.EstimateVideo(ctx, scope, req.Model, req.DurationMs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	jobID, err := s.MintID(idgen.PrefixMediaVideoJob)
	if err != nil {
		return nil, err
	}
	now := s.now()
	assetExpires := now + s.AssetTTLMs
	escrowID, err := s.acquireEscrow(ctx, scope, jobID, hold, assetExpires)
	if err != nil {
		return nil, err
	}
	rec := &JobRecord{
		ID: jobID, OrgID: scope.OrgID, ProjectID: scope.ProjectID,
		ConnectionID: connID, Modality: ModalityVideoGeneration,
		EscrowID: escrowID, ResolutionTier: resolution,
		State: StateConnectTokenIssued, AssetExpiresAtMs: assetExpires,
		CreatedAtMs: now, Model: req.Model, Prompt: req.Prompt,
		RateCardVersionID: versionID, EscrowedPicos: hold,
	}
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		_, ierr := tx.ExecContext(ctx, s.q(`
			INSERT INTO media_async_jobs
				(id, org_id, project_id, connection_id, modality, escrow_id,
				 staged_output_file_id, rendered_duration_ms, resolution_tier,
				 state, asset_expires_at_ms, created_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, NULL, 0, ?, ?, ?, ?)`),
			rec.ID, rec.OrgID, rec.ProjectID, rec.ConnectionID, rec.Modality,
			rec.EscrowID, rec.ResolutionTier, rec.State, rec.AssetExpiresAtMs, rec.CreatedAtMs)
		return ierr
	})
	if err != nil {
		if rerr := s.releasePreDispatch(ctx, scope, escrowID); rerr != nil {
			return nil, fmt.Errorf("%w (escrow release: %v)", err, rerr)
		}
		return nil, err
	}
	if s.Upstream != nil {
		// Create-time submit with the durable escrow already held.
		// Any submit failure leaves the job CONNECT_TOKEN_ISSUED
		// (never released as zero spend) for the finalizer/worker
		// path; the caller still receives the durable job handle.
		_ = s.Upstream.SubmitVideo(ctx, scope, rec)
	}
	rec.SettlementState = "ESCROW_ACTIVE"
	return rec, nil
}

func (s *Service) GetVideoJob(ctx context.Context, scope Scope, videoID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantVideoGeneration); err != nil {
		return nil, err
	}
	rec, err := s.loadJob(ctx, scope, videoID)
	if err != nil {
		return nil, err
	}
	if s.jobExpired(rec) {
		if exp, eerr := s.ExpireVideoAsset(ctx, scope, videoID); eerr == nil {
			return exp, nil
		}
	}
	return rec, nil
}

func (s *Service) jobExpired(rec *JobRecord) bool {
	if s.now() < rec.AssetExpiresAtMs {
		return false
	}
	return rec.State == StateCompleted || rec.State == StateConnectTokenIssued
}

// BeginVideoRender claims a created job into ACTIVE rendering.
func (s *Service) BeginVideoRender(ctx context.Context, scope Scope, videoID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	var out *JobRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		rec, lerr := s.loadJobTx(ctx, tx, scope, videoID)
		if lerr != nil {
			return lerr
		}
		if rec.State == StateActiveRendering {
			out = rec
			return nil
		}
		if rec.State != StateConnectTokenIssued {
			return fmt.Errorf("%w: cannot begin rendering from %s", ErrInvalidTransition, rec.State)
		}
		res, uerr := tx.ExecContext(ctx, s.q(`
			UPDATE media_async_jobs SET state = ?
			WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
			StateActiveRendering, scope.OrgID, scope.ProjectID, videoID, StateConnectTokenIssued)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return fmt.Errorf("%w: concurrent begin lost", ErrInvalidTransition)
		}
		out = rec
		out.State = StateActiveRendering
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.enrichEscrow(ctx, scope, out); err != nil {
		return nil, err
	}
	return out, nil
}

func isTerminalVideoState(state string) bool {
	switch state {
	case StateCompleted, StateFailed, StateTerminatedPolicy, StateConnectTokenExpiredUnred, StateAssetTTLExpired:
		return true
	}
	return false
}

// CancelVideoJob mirrors the batch cancel law: pre-render cancel
// releases the escrow (zero-render proof is the state itself);
// cancel during rendering parks the job in CLOSING_SETTLING so the
// finalizer settles incurred millis (AC-128-06).
func (s *Service) CancelVideoJob(ctx context.Context, scope Scope, videoID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantVideoGeneration); err != nil {
		return nil, err
	}
	var out *JobRecord
	var releaseEscrowID string
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		rec, lerr := s.loadJobTx(ctx, tx, scope, videoID)
		if lerr != nil {
			return lerr
		}
		out = rec
		switch rec.State {
		case StateConnectTokenIssued:
			res, uerr := tx.ExecContext(ctx, s.q(`
				UPDATE media_async_jobs SET state = ?
				WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
				StateTerminatedPolicy, scope.OrgID, scope.ProjectID, videoID, StateConnectTokenIssued)
			if uerr != nil {
				return uerr
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fmt.Errorf("%w: concurrent cancel lost", ErrInvalidTransition)
			}
			out.State = StateTerminatedPolicy
			releaseEscrowID = rec.EscrowID
		case StateActiveRendering:
			res, uerr := tx.ExecContext(ctx, s.q(`
				UPDATE media_async_jobs SET state = ?
				WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
				StateClosingSettling, scope.OrgID, scope.ProjectID, videoID, StateActiveRendering)
			if uerr != nil {
				return uerr
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fmt.Errorf("%w: concurrent cancel lost", ErrInvalidTransition)
			}
			out.State = StateClosingSettling
		case StateClosingSettling:
			// Already closing; finalizer settles incurred.
		default:
			if isTerminalVideoState(rec.State) {
				if rec.State == StateTerminatedPolicy {
					releaseEscrowID = rec.EscrowID
				}
				return nil
			}
			return fmt.Errorf("%w: cannot cancel from %s", ErrInvalidTransition, rec.State)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if releaseEscrowID != "" {
		if _, lerr := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, releaseEscrowID); lerr == nil {
			if rerr := s.releasePreDispatch(ctx, scope, releaseEscrowID); rerr != nil {
				// Surface the failure instead of stranding an ACTIVE
				// hold on a terminal job: re-cancel retries the release.
				if escNow, gerr := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, releaseEscrowID); gerr == nil && escNow.State == ledger.EscrowStateActive {
					return out, fmt.Errorf("media: pre-render cancel escrow release failed: %w", rerr)
				}
			}
		}
	}
	if err := s.enrichEscrow(ctx, scope, out); err != nil {
		return out, err
	}
	return out, nil
}

// FinalizeVideoJob is the worker-facing terminal transition. From
// ACTIVE/CLOSING_SETTLING it settles exact rendered millis when
// known, otherwise the full hold UNRECONCILED — never zero spend
// (AC-128-06). From CONNECT_TOKEN_ISSUED it requires
// ZeroRenderVerified and releases the escrow.
func (s *Service) FinalizeVideoJob(ctx context.Context, scope Scope, videoID string, req FinalizeVideoRequest) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if req.Outcome != StateCompleted && req.Outcome != StateFailed {
		return nil, fmt.Errorf("%w: outcome must be COMPLETED or FAILED", ErrInvalidInput)
	}
	if req.RenderedDurationMs < 0 {
		return nil, fmt.Errorf("%w: rendered_duration_ms must not be negative", ErrInvalidInput)
	}
	if req.Outcome == StateCompleted {
		if req.StagedOutputFileID == "" {
			return nil, fmt.Errorf("%w: completed jobs require staged_output_file_id", ErrInvalidInput)
		}
		if _, err := s.stagedReadyFile(ctx, scope, req.StagedOutputFileID, staging.PurposeVision); err != nil {
			return nil, err
		}
	}
	var out *JobRecord
	var fromState string
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		rec, lerr := s.loadJobTx(ctx, tx, scope, videoID)
		if lerr != nil {
			return lerr
		}
		out = rec
		fromState = rec.State
		if isTerminalVideoState(rec.State) {
			return nil
		}
		if rec.State == StateConnectTokenIssued && !req.ZeroRenderVerified {
			return fmt.Errorf("%w: rendering never began; zero-render verification required", ErrInvalidTransition)
		}
		if rec.State == StateConnectTokenIssued && req.Outcome == StateCompleted {
			return fmt.Errorf("%w: a never-rendered job cannot complete", ErrInvalidTransition)
		}
		if rec.State != StateConnectTokenIssued && rec.State != StateActiveRendering && rec.State != StateClosingSettling {
			return fmt.Errorf("%w: cannot finalize from %s", ErrInvalidTransition, rec.State)
		}
		res, uerr := tx.ExecContext(ctx, s.q(`
			UPDATE media_async_jobs
			SET state = ?, staged_output_file_id = ?, rendered_duration_ms = ?
			WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
			req.Outcome, nullStr(req.StagedOutputFileID), req.RenderedDurationMs,
			scope.OrgID, scope.ProjectID, videoID, rec.State)
		if uerr != nil {
			return uerr
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: concurrent finalize lost", ErrInvalidTransition)
		}
		out.State = req.Outcome
		out.StagedOutputFileID = req.StagedOutputFileID
		out.RenderedDurationMs = req.RenderedDurationMs
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Settlement drives the escrow from its durable ACTIVE row,
	// including idempotent replay when the job already terminalized.
	settleErr := s.settleVideoEscrow(ctx, scope, out, fromState, req)
	if err := s.enrichEscrow(ctx, scope, out); err != nil {
		return out, err
	}
	if settleErr != nil {
		return out, settleErr
	}
	return out, nil
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func (s *Service) settleVideoEscrow(ctx context.Context, scope Scope, job *JobRecord, fromState string, req FinalizeVideoRequest) error {
	esc, err := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, job.EscrowID)
	if err != nil {
		return err
	}
	if esc.State != ledger.EscrowStateActive {
		return nil
	}
	if fromState == StateConnectTokenIssued {
		// Verified zero-render: the only release path.
		_, err := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, job.EscrowID, true)
		return err
	}
	if req.UsageKnown && req.RenderedDurationMs > 0 {
		cost, cerr := s.Pricer.VideoCost(ctx, scope, req.Model, job.ConnectionID, req.RenderedDurationMs)
		if cerr != nil {
			_, serr := s.settleEscrow(ctx, scope, job.EscrowID, esc.EscrowedPicos, AccuracyUnreconciled)
			if serr != nil {
				return serr
			}
			return nil
		}
		_, serr := s.settleEscrow(ctx, scope, job.EscrowID, cost, AccuracyActual)
		return serr
	}
	_, serr := s.settleEscrow(ctx, scope, job.EscrowID, esc.EscrowedPicos, AccuracyUnreconciled)
	return serr
}

// ExpireVideoAsset purges a completed asset past its TTL (output
// shredded first) and expires never-rendered jobs with escrow
// release (zero-render proof is the CONNECT_TOKEN_ISSUED state).
func (s *Service) ExpireVideoAsset(ctx context.Context, scope Scope, videoID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	rec, err := s.loadJob(ctx, scope, videoID)
	if err != nil {
		return nil, err
	}
	if !s.jobExpired(rec) {
		return rec, nil
	}
	if rec.State == StateCompleted && rec.StagedOutputFileID != "" {
		_ = s.shredStaged(ctx, scope, rec.StagedOutputFileID)
	}
	target := StateAssetTTLExpired
	if rec.State == StateConnectTokenIssued {
		target = StateConnectTokenExpiredUnred
	}
	var out *JobRecord
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		cur, lerr := s.loadJobTx(ctx, tx, scope, videoID)
		if lerr != nil {
			return lerr
		}
		out = cur
		if cur.State != StateCompleted && cur.State != StateConnectTokenIssued {
			return nil
		}
		res, uerr := tx.ExecContext(ctx, s.q(`
			UPDATE media_async_jobs SET state = ?
			WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
			target, scope.OrgID, scope.ProjectID, videoID, cur.State)
		if uerr != nil {
			return uerr
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: concurrent expiry lost", ErrInvalidTransition)
		}
		out.State = target
		return nil
	})
	if err != nil {
		return nil, err
	}
	if target == StateConnectTokenExpiredUnred {
		if _, gerr := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, out.EscrowID); gerr == nil {
			_ = s.releasePreDispatch(ctx, scope, out.EscrowID)
		}
	}
	if err := s.enrichEscrow(ctx, scope, out); err != nil {
		return out, err
	}
	return out, nil
}

// shredStaged best-effort destroys a staged output (EXPIRING then
// shred); missing rows are already gone.
func (s *Service) shredStaged(ctx context.Context, scope Scope, fileID string) error {
	_, err := s.Staging.BeginExpiring(ctx, scope.stagingScope(), fileID)
	if err != nil {
		if errors.Is(err, staging.ErrNotFound) {
			return nil
		}
		return err
	}
	if err := s.Staging.Shred(ctx, scope.stagingScope(), fileID); err != nil {
		if errors.Is(err, staging.ErrNotFound) {
			return nil
		}
		return err
	}
	return nil
}

// OpenVideoContent returns the completed asset bytes for retrieval.
// Expired assets purge lazily and then read as not found.
func (s *Service) OpenVideoContent(ctx context.Context, scope Scope, videoID string) (io.ReadCloser, *JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, nil, err
	}
	if err := requireGrant(scope, GrantVideoGeneration); err != nil {
		return nil, nil, err
	}
	rec, err := s.loadJob(ctx, scope, videoID)
	if err != nil {
		return nil, nil, err
	}
	if s.jobExpired(rec) {
		_, _ = s.ExpireVideoAsset(ctx, scope, videoID)
		return nil, nil, ErrNotFound
	}
	if rec.State == StateAssetTTLExpired {
		return nil, nil, ErrNotFound
	}
	if rec.State != StateCompleted {
		return nil, nil, fmt.Errorf("%w: video asset not completed (state %s)", ErrInvalidTransition, rec.State)
	}
	if rec.StagedOutputFileID == "" {
		return nil, nil, ErrNotFound
	}
	rc, _, err := s.Staging.OpenPlaintext(ctx, scope.stagingScope(), rec.StagedOutputFileID)
	if err != nil {
		return nil, nil, err
	}
	return rc, rec, nil
}
