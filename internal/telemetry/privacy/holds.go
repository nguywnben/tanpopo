// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0078 (FEAT-137, ADR-CAND-24, LC-12): dual-custody 5D scoped
// WORM legal-hold engine.
//
// Placement and release each require two distinct principals
// (proposer != approver, BRULE-031); custody tokens are Ed25519
// signatures by the configured witness signer over
// domain-separated JCS scope/release bytes, stored in the
// legal_hold_matters token columns. Scope is frozen at creation by
// SQL trigger (scope_jcs_sha256 + windows + proposer immutable).
//
// Coverage is non-blanket (BRULE-033): a hold preserves only matching
// (org, projects, custodian pseudonyms or ALL sentinel, record
// classes, [window_from, window_to]) records; unrelated subjects and
// projects erase immediately.
package privacy

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/worm"
)

// Legal-hold lifecycle states (LC-12).
const (
	HoldStateProposed      = "PROPOSED_SCOPED"
	HoldStateActive        = "DUAL_CUSTODY_ACTIVE"
	HoldStateReviewDue     = "PERIODIC_REVIEW_DUE"
	HoldStateReleasePend   = "RELEASE_PENDING_SECOND_APPROVER"
	HoldStateReleased      = "RELEASED_RETENTION_RESUMED"
	HoldStateExpiredPurged = "EXPIRED_PURGED"
)

// Record classes admitted in scope dimension 4.
var HoldRecordClasses = map[string]bool{
	"AUDIT_EVENTS": true, "USAGE_SETTLEMENTS": true, "TRACE_METADATA": true,
	"CONFIG_REVISIONS": true, "DEBUG_CAPSULES": true, "PROMPT_VERSIONS": true,
}

// Worm backend modes admitted in scope.
var HoldWormBackendModes = map[string]bool{
	"CLOUD_OBJECT_LOCK_COMPLIANCE": true, "CLOUD_OBJECT_LOCK_GOVERNANCE": true,
	"LOCAL_SEALED_HASH_CHAIN": true,
}

// AllCustodiansSentinel substitutes an explicit custodian list when
// dimension 2 scope is every custodian in the scoped projects.
const AllCustodiansSentinel = "ALL_CUSTODIANS_IN_SCOPED_PROJECTS"

var (
	// ErrLegalHoldInvalidInput indicates an incomplete 5D scope or args.
	ErrLegalHoldInvalidInput = errors.New("privacy: invalid legal hold input")
	// ErrLegalHoldNotFound indicates the matter does not exist in org.
	ErrLegalHoldNotFound = errors.New("privacy: legal hold not found")
	// ErrLegalHoldSingleActorForbidden is the canonical 403
	// legal_hold_single_actor_release_forbidden condition (single
	// principal attempted a dual-custody transition alone).
	ErrLegalHoldSingleActorForbidden = errors.New("legal_hold_single_actor_release_forbidden")
	// ErrLegalHoldInvalidTransition indicates an illegal LC-12 transition.
	ErrLegalHoldInvalidTransition = errors.New("privacy: illegal legal hold transition")
	// ErrLegalHoldSignerNotConfigured fails closed when custody
	// signing is required but no witness signer is wired.
	ErrLegalHoldSignerNotConfigured = errors.New("privacy: legal hold signer not configured")
)

// LegalHoldScopedError carries the blocking matter for 409 responses
// (canonical code legal_hold_scoped_retention_active).
type LegalHoldScopedError struct {
	MatterID string
}

func (e *LegalHoldScopedError) Error() string {
	return "legal_hold_scoped_retention_active: matter " + e.MatterID
}

// IsLegalHoldScoped reports the canonical scoped-retention condition.
func IsLegalHoldScoped(err error) bool {
	var target *LegalHoldScopedError
	return errors.As(err, &target)
}

// HoldScope is the five-dimension legal-hold specification.
type HoldScope struct {
	MatterExternalRef      string
	LegalCitationNote      string
	CustodianPseudonyms    []string
	ScopedProjectIDs       []string
	ScopedRecordClasses    []string
	WindowFromMs           int64
	WindowToMs             int64
	PeriodicReviewDueAtMs  int64
	EnforcementMode        string
	WormBackendMode        string
	KEMSuite               string
	MatterHPKEPublicKeyB64 string
	MatterHPKEKeyID        string
}

// Matter is a loaded legal_hold_matters row plus custodian bindings.
type Matter struct {
	ID                string
	OrgID             string
	Scope             HoldScope
	ScopeJCSSHA256    string
	ProposerID        string
	ApproverID        string
	ReleaseProposerID string
	ReleaseApproverID string
	State             string
	CreatedAtMs       int64
	ActivatedAtMs     int64
	ReleasedAtMs      int64
	Custodians        []Custodian
}

// Custodian is one normalized scope binding row.
type Custodian struct {
	ProjectID string
	Pseudonym string
}

// LegalHoldService executes LC-12 transitions over legal_hold_* tables.
type LegalHoldService struct {
	DB      *sql.DB
	Dialect port.Dialect
	Signer  *tombstone.Signer
	Worm    worm.Port
	NowMs   func() int64
}

func (s *LegalHoldService) nowMs() int64 {
	if s != nil && s.NowMs != nil {
		return s.NowMs()
	}
	return time.Now().UTC().UnixMilli()
}

func (s *LegalHoldService) rebind(q string) string {
	d := s.Dialect
	if d == "" {
		d = port.DialectSQLite
	}
	return port.Rebind(d, q)
}

type holdQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// withOrgTx runs fn inside an org-scoped transaction (PostgreSQL FORCE
// RLS) or directly on the pooled connection (SQLite single-writer).
func (s *LegalHoldService) withOrgTx(ctx context.Context, orgID string, fn func(q holdQuerier) error) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("%w: database is not configured", ErrLegalHoldInvalidInput)
	}
	if s.Dialect != port.DialectPostgres {
		return fn(s.DB)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("privacy: begin legal hold tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, port.DialectPostgres, orgID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.migration_tx', 'on', true)`); err != nil {
		return fmt.Errorf("privacy: set migration tx context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *LegalHoldService) sign(domain string, msg []byte) (string, string, error) {
	if s.Signer == nil || len(s.Signer.PrivateKey) != ed25519.PrivateKeySize {
		return "", "", ErrLegalHoldSignerNotConfigured
	}
	full := append([]byte(domain), msg...)
	sig := ed25519.Sign(s.Signer.PrivateKey, full)
	return s.Signer.KeyID, base64.StdEncoding.EncodeToString(sig), nil
}

func scopeCoreMap(orgID string, sc HoldScope) map[string]any {
	return map[string]any{
		"org_id":                     orgID,
		"matter_external_ref":        sc.MatterExternalRef,
		"legal_citation_note":        sc.LegalCitationNote,
		"custodian_pseudonyms":       stringsOrEmpty(sc.CustodianPseudonyms),
		"scoped_project_ids":         stringsOrEmpty(sc.ScopedProjectIDs),
		"scoped_record_classes":      stringsOrEmpty(sc.ScopedRecordClasses),
		"window_from_ms":             sc.WindowFromMs,
		"window_to_ms":               sc.WindowToMs,
		"periodic_review_due_at_ms":  sc.PeriodicReviewDueAtMs,
		"enforcement_mode":           sc.EnforcementMode,
		"worm_backend_mode":          sc.WormBackendMode,
		"hpke_kem_suite":             sc.KEMSuite,
		"matter_hpke_public_key_b64": sc.MatterHPKEPublicKeyB64,
		"matter_hpke_key_id":         sc.MatterHPKEKeyID,
	}
}

func stringsOrEmpty(in []string) []any {
	out := make([]any, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	return out
}

func scopeJCS(orgID string, sc HoldScope) ([]byte, string, error) {
	b, err := audit.CanonicalizeValue(scopeCoreMap(orgID, sc))
	if err != nil {
		return nil, "", fmt.Errorf("%w: canonicalize hold scope: %v", ErrLegalHoldInvalidInput, err)
	}
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:]), nil
}

func jcsArray(items []string) (string, error) {
	b, err := audit.CanonicalizeValue(stringsOrEmpty(items))
	if err != nil {
		return "", fmt.Errorf("%w: canonicalize scope array: %v", ErrLegalHoldInvalidInput, err)
	}
	return string(b), nil
}

// ValidateScope enforces all five mandatory dimensions (ADR-CAND-24).
func ValidateScope(sc HoldScope) error {
	if strings.TrimSpace(sc.MatterExternalRef) == "" || len(sc.MatterExternalRef) > 128 {
		return fmt.Errorf("%w: matter_external_ref is required (dimension 1)", ErrLegalHoldInvalidInput)
	}
	if strings.TrimSpace(sc.LegalCitationNote) == "" {
		return fmt.Errorf("%w: legal_citation_note is required (dimension 1)", ErrLegalHoldInvalidInput)
	}
	if len(sc.CustodianPseudonyms) == 0 {
		return fmt.Errorf("%w: explicit custodian list or ALL sentinel is required (dimension 2)", ErrLegalHoldInvalidInput)
	}
	for _, c := range sc.CustodianPseudonyms {
		if strings.TrimSpace(c) == "" || len(c) > 48 {
			return fmt.Errorf("%w: custodian pseudonym %q is empty or over 48 chars (dimension 2)", ErrLegalHoldInvalidInput, c)
		}
	}
	if len(sc.ScopedProjectIDs) == 0 {
		return fmt.Errorf("%w: explicit scoped_project_ids are required (dimension 3)", ErrLegalHoldInvalidInput)
	}
	for _, p := range sc.ScopedProjectIDs {
		if strings.TrimSpace(p) == "" || len(p) > 40 {
			return fmt.Errorf("%w: scoped project id is empty or over 40 chars (dimension 3)", ErrLegalHoldInvalidInput)
		}
	}
	if len(sc.ScopedRecordClasses) == 0 {
		return fmt.Errorf("%w: explicit scoped_record_classes are required (dimension 4)", ErrLegalHoldInvalidInput)
	}
	for _, rc := range sc.ScopedRecordClasses {
		if !HoldRecordClasses[rc] {
			return fmt.Errorf("%w: unknown record class %q (dimension 4)", ErrLegalHoldInvalidInput, rc)
		}
	}
	if sc.WindowToMs < sc.WindowFromMs || sc.WindowFromMs <= 0 {
		return fmt.Errorf("%w: bounded window [from,to] is required (dimension 5)", ErrLegalHoldInvalidInput)
	}
	if sc.PeriodicReviewDueAtMs <= sc.WindowFromMs {
		return fmt.Errorf("%w: periodic_review_due_at_ms must follow window_from_ms (dimension 5)", ErrLegalHoldInvalidInput)
	}
	if sc.EnforcementMode != worm.EnforcementAsyncVerified && sc.EnforcementMode != worm.EnforcementFailClosedStrict {
		return fmt.Errorf("%w: enforcement_mode must be ASYNC_VERIFIED or FAIL_CLOSED_STRICT", ErrLegalHoldInvalidInput)
	}
	if !HoldWormBackendModes[sc.WormBackendMode] {
		return fmt.Errorf("%w: worm_backend_mode is not in the CHECK domain", ErrLegalHoldInvalidInput)
	}
	if !vault.ValidHKPESuite(sc.KEMSuite) {
		return fmt.Errorf("%w: hpke_kem_suite %q not in CHECK domain", ErrLegalHoldInvalidInput, sc.KEMSuite)
	}
	if _, err := vault.ParseRecipientPublicKey(sc.KEMSuite, sc.MatterHPKEPublicKeyB64); err != nil {
		return fmt.Errorf("%w: matter_hpke_public_key_b64: %v", ErrLegalHoldInvalidInput, err)
	}
	if strings.TrimSpace(sc.MatterHPKEKeyID) == "" {
		return fmt.Errorf("%w: matter_hpke_key_id is required", ErrLegalHoldInvalidInput)
	}
	return nil
}

// Create proposes a scoped matter (PROPOSED_SCOPED) signed by the
// custody signer over the place domain. Custodian bindings are
// normalized per (project, pseudonym); the ALL sentinel binds every
// scoped project.
func (s *LegalHoldService) Create(ctx context.Context, orgID, proposerID string, sc HoldScope) (Matter, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(proposerID) == "" {
		return Matter{}, fmt.Errorf("%w: org_id and proposer_principal_id are required", ErrLegalHoldInvalidInput)
	}
	if err := ValidateScope(sc); err != nil {
		return Matter{}, err
	}
	jcs, scopeSHA, err := scopeJCS(orgID, sc)
	if err != nil {
		return Matter{}, err
	}
	_, sigB64, err := s.sign("tanpopo:legal-hold-place:v1\x00", jcs)
	if err != nil {
		return Matter{}, err
	}
	projectsJCS, err := jcsArray(sc.ScopedProjectIDs)
	if err != nil {
		return Matter{}, err
	}
	classesJCS, err := jcsArray(sc.ScopedRecordClasses)
	if err != nil {
		return Matter{}, err
	}
	matterID, merr := idgen.New(idgen.PrefixLegalHold)
	if merr != nil {
		return Matter{}, fmt.Errorf("privacy: mint matter id: %w", merr)
	}
	now := s.nowMs()
	err = s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		if _, xerr := q.ExecContext(ctx, s.rebind(`
			INSERT INTO legal_hold_matters (
				id, org_id, matter_external_ref, legal_citation_note,
				scoped_project_ids_jcs, scoped_record_classes_jcs,
				window_from_ms, window_to_ms, periodic_review_due_at_ms,
				enforcement_mode, worm_backend_mode, worm_manifest_head_jcs,
				hpke_kem_suite, matter_hpke_public_key_b64, matter_hpke_key_id,
				scope_jcs_sha256, proposer_principal_id, proposer_ed25519_sig_b64,
				state, created_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, ?, ?, ?, ?, ?, ?, ?)`),
			matterID, orgID, sc.MatterExternalRef, sc.LegalCitationNote,
			projectsJCS, classesJCS, sc.WindowFromMs, sc.WindowToMs, sc.PeriodicReviewDueAtMs,
			sc.EnforcementMode, sc.WormBackendMode, sc.KEMSuite,
			sc.MatterHPKEPublicKeyB64, sc.MatterHPKEKeyID, scopeSHA,
			proposerID, sigB64, HoldStateProposed, now); xerr != nil {
			return fmt.Errorf("privacy: insert legal hold matter: %w", xerr)
		}
		for _, proj := range sc.ScopedProjectIDs {
			for _, cust := range sc.CustodianPseudonyms {
				if _, xerr := q.ExecContext(ctx, s.rebind(`
					INSERT INTO legal_hold_custodians (org_id, matter_id, project_id, custodian_pseudonym, added_at_ms)
					VALUES (?, ?, ?, ?, ?)`), orgID, matterID, proj, cust, now); xerr != nil {
					return fmt.Errorf("privacy: insert legal hold custodian: %w", xerr)
				}
			}
		}
		return nil
	})
	if err != nil {
		return Matter{}, err
	}
	return s.Load(ctx, orgID, matterID)
}

func parseJCSStrings(raw string) []string {
	var out []string
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func scanMatter(row interface{ Scan(dest ...any) error }) (Matter, error) {
	var m Matter
	var approver, relProp, relAppr sql.NullString
	var activated, released sql.NullInt64
	var projectsRaw, classesRaw string
	err := row.Scan(
		&m.ID, &m.OrgID, &m.Scope.MatterExternalRef, &m.Scope.LegalCitationNote,
		&projectsRaw, &classesRaw, &m.Scope.WindowFromMs, &m.Scope.WindowToMs,
		&m.Scope.PeriodicReviewDueAtMs, &m.Scope.EnforcementMode, &m.Scope.WormBackendMode,
		&m.Scope.KEMSuite, &m.Scope.MatterHPKEPublicKeyB64, &m.Scope.MatterHPKEKeyID,
		&m.ScopeJCSSHA256, &m.ProposerID, &approver, &relProp, &relAppr,
		&m.State, &m.CreatedAtMs, &activated, &released)
	if err != nil {
		return Matter{}, err
	}
	m.Scope.ScopedProjectIDs = parseJCSStrings(projectsRaw)
	m.Scope.ScopedRecordClasses = parseJCSStrings(classesRaw)
	if approver.Valid {
		m.ApproverID = approver.String
	}
	if relProp.Valid {
		m.ReleaseProposerID = relProp.String
	}
	if relAppr.Valid {
		m.ReleaseApproverID = relAppr.String
	}
	if activated.Valid {
		m.ActivatedAtMs = activated.Int64
	}
	if released.Valid {
		m.ReleasedAtMs = released.Int64
	}
	return m, nil
}

const matterSelectCols = `
		SELECT id, org_id, matter_external_ref, legal_citation_note,
			scoped_project_ids_jcs, scoped_record_classes_jcs,
			window_from_ms, window_to_ms, periodic_review_due_at_ms,
			enforcement_mode, worm_backend_mode,
			hpke_kem_suite, matter_hpke_public_key_b64, matter_hpke_key_id,
			scope_jcs_sha256, proposer_principal_id, approver_principal_id,
			release_proposer_id, release_approver_id,
			state, created_at_ms, activated_at_ms, released_at_ms
		FROM legal_hold_matters`

func (s *LegalHoldService) loadFrom(ctx context.Context, q holdQuerier, orgID, matterID string) (Matter, error) {
	row := q.QueryRowContext(ctx, s.rebind(matterSelectCols+` WHERE org_id = ? AND id = ?`), orgID, matterID)
	m, err := scanMatter(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Matter{}, ErrLegalHoldNotFound
		}
		return Matter{}, fmt.Errorf("privacy: load legal hold matter: %w", err)
	}
	crows, cerr := q.QueryContext(ctx, s.rebind(`
		SELECT project_id, custodian_pseudonym FROM legal_hold_custodians
		WHERE org_id = ? AND matter_id = ? ORDER BY project_id, custodian_pseudonym`), orgID, matterID)
	if cerr != nil {
		return Matter{}, fmt.Errorf("privacy: load legal hold custodians: %w", cerr)
	}
	defer crows.Close()
	for crows.Next() {
		var c Custodian
		if serr := crows.Scan(&c.ProjectID, &c.Pseudonym); serr != nil {
			return Matter{}, fmt.Errorf("privacy: scan legal hold custodian: %w", serr)
		}
		m.Custodians = append(m.Custodians, c)
	}
	if err := crows.Err(); err != nil {
		return Matter{}, fmt.Errorf("privacy: iterate legal hold custodians: %w", err)
	}
	// Custodian pseudonyms derived from normalized rows (sentinel rows
	// surface the sentinel; explicit rows surface each pseudonym).
	seen := map[string]bool{}
	for _, c := range m.Custodians {
		if !seen[c.Pseudonym] {
			seen[c.Pseudonym] = true
			m.Scope.CustodianPseudonyms = append(m.Scope.CustodianPseudonyms, c.Pseudonym)
		}
	}
	return m, nil
}

// Load returns one matter with custodian bindings.
func (s *LegalHoldService) Load(ctx context.Context, orgID, matterID string) (Matter, error) {
	var out Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		var lerr error
		out, lerr = s.loadFrom(ctx, q, orgID, matterID)
		return lerr
	})
	if err != nil {
		return Matter{}, err
	}
	return out, nil
}

// List returns matters for an org, newest first.
func (s *LegalHoldService) List(ctx context.Context, orgID string, limit int) ([]Matter, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(matterSelectCols+` WHERE org_id = ? ORDER BY created_at_ms DESC LIMIT ?`), orgID, limit)
		if qerr != nil {
			return fmt.Errorf("privacy: list legal hold matters: %w", qerr)
		}
		defer rows.Close()
		for rows.Next() {
			m, serr := scanMatter(rows)
			if serr != nil {
				return fmt.Errorf("privacy: scan legal hold matter: %w", serr)
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Approve activates a proposed matter. The approver must differ from
// the proposer (BRULE-031); the approver custody signature binds the
// same place-domain JCS scope.
func (s *LegalHoldService) Approve(ctx context.Context, orgID, matterID, approverID string) (Matter, error) {
	if strings.TrimSpace(approverID) == "" {
		return Matter{}, fmt.Errorf("%w: approver_principal_id is required", ErrLegalHoldInvalidInput)
	}
	var signed Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		m, lerr := s.loadFrom(ctx, q, orgID, matterID)
		if lerr != nil {
			return lerr
		}
		if m.State != HoldStateProposed {
			return fmt.Errorf("%w: approve requires PROPOSED_SCOPED, got %s", ErrLegalHoldInvalidTransition, m.State)
		}
		if approverID == m.ProposerID {
			return ErrLegalHoldSingleActorForbidden
		}
		scopeBytes, _, serr := scopeJCS(orgID, m.Scope)
		if serr != nil {
			return serr
		}
		_, sigB64, serr := s.sign("tanpopo:legal-hold-place:v1\x00", scopeBytes)
		if serr != nil {
			return serr
		}
		now := s.nowMs()
		res, xerr := q.ExecContext(ctx, s.rebind(`
			UPDATE legal_hold_matters
			SET state = ?, approver_principal_id = ?, approver_ed25519_sig_b64 = ?, activated_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`),
			HoldStateActive, approverID, sigB64, now, orgID, matterID, HoldStateProposed)
		if xerr != nil {
			return fmt.Errorf("privacy: approve legal hold: %w", xerr)
		}
		if rerr := requireOneRow(res, "approve legal hold"); rerr != nil {
			return rerr
		}
		signed, lerr = s.loadFrom(ctx, q, orgID, matterID)
		return lerr
	})
	if err != nil {
		return Matter{}, err
	}
	return signed, nil
}

// InitiateRelease moves an active matter to
// RELEASE_PENDING_SECOND_APPROVER (first custodian). The hold remains
// fully enforced until a distinct second principal approves.
func (s *LegalHoldService) InitiateRelease(ctx context.Context, orgID, matterID, initiatorID string) (Matter, error) {
	if strings.TrimSpace(initiatorID) == "" {
		return Matter{}, fmt.Errorf("%w: release initiator is required", ErrLegalHoldInvalidInput)
	}
	var out Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		m, lerr := s.loadFrom(ctx, q, orgID, matterID)
		if lerr != nil {
			return lerr
		}
		if m.State != HoldStateActive && m.State != HoldStateReviewDue {
			return fmt.Errorf("%w: initiate release requires an active hold, got %s", ErrLegalHoldInvalidTransition, m.State)
		}
		res, xerr := q.ExecContext(ctx, s.rebind(`
			UPDATE legal_hold_matters
			SET state = ?, release_proposer_id = ?
			WHERE org_id = ? AND id = ? AND state IN (?, ?)`),
			HoldStateReleasePend, initiatorID, orgID, matterID, HoldStateActive, HoldStateReviewDue)
		if xerr != nil {
			return fmt.Errorf("privacy: initiate legal hold release: %w", xerr)
		}
		if rerr := requireOneRow(res, "initiate legal hold release"); rerr != nil {
			return rerr
		}
		out, lerr = s.loadFrom(ctx, q, orgID, matterID)
		return lerr
	})
	if err != nil {
		return Matter{}, err
	}
	return out, nil
}

// ApproveRelease completes a pending release by a second, distinct
// principal. A direct release attempt on an active hold (no pending
// initiation) or by the initiator fails with the canonical
// single-actor error (AC-137-03).
func (s *LegalHoldService) ApproveRelease(ctx context.Context, orgID, matterID, approverID string) (Matter, error) {
	if strings.TrimSpace(approverID) == "" {
		return Matter{}, fmt.Errorf("%w: release approver is required", ErrLegalHoldInvalidInput)
	}
	var out Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		m, lerr := s.loadFrom(ctx, q, orgID, matterID)
		if lerr != nil {
			return lerr
		}
		if m.State == HoldStateActive || m.State == HoldStateReviewDue {
			return ErrLegalHoldSingleActorForbidden
		}
		if m.State != HoldStateReleasePend {
			return fmt.Errorf("%w: approve release requires RELEASE_PENDING_SECOND_APPROVER, got %s", ErrLegalHoldInvalidTransition, m.State)
		}
		if approverID == m.ReleaseProposerID {
			return ErrLegalHoldSingleActorForbidden
		}
		now := s.nowMs()
		tokenCore := map[string]any{
			"org_id":                orgID,
			"matter_id":             matterID,
			"scope_jcs_sha256":      m.ScopeJCSSHA256,
			"release_proposer_id":   m.ReleaseProposerID,
			"release_approver_id":   approverID,
			"released_at_ms":        now,
			"release_signer_key_id": s.signerKeyID(),
		}
		coreBytes, cerr := audit.CanonicalizeValue(tokenCore)
		if cerr != nil {
			return fmt.Errorf("%w: canonicalize release token: %v", ErrLegalHoldInvalidInput, cerr)
		}
		_, sigB64, serr := s.sign("tanpopo:legal-hold-release:v1\x00", coreBytes)
		if serr != nil {
			return serr
		}
		tokenCore["release_signature_b64"] = sigB64
		tokenBytes, cerr := audit.CanonicalizeValue(tokenCore)
		if cerr != nil {
			return fmt.Errorf("%w: canonicalize release token: %v", ErrLegalHoldInvalidInput, cerr)
		}
		res, xerr := q.ExecContext(ctx, s.rebind(`
			UPDATE legal_hold_matters
			SET state = ?, release_approver_id = ?, release_token_jcs_json = ?, released_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`),
			HoldStateReleased, approverID, string(tokenBytes), now, orgID, matterID, HoldStateReleasePend)
		if xerr != nil {
			return fmt.Errorf("privacy: approve legal hold release: %w", xerr)
		}
		if rerr := requireOneRow(res, "approve legal hold release"); rerr != nil {
			return rerr
		}
		out, lerr = s.loadFrom(ctx, q, orgID, matterID)
		return lerr
	})
	if err != nil {
		return Matter{}, err
	}
	return out, nil
}

// requireOneRow enforces CAS semantics: a transition update must
// affect exactly one row, else a concurrent transition already won
// (CR R2: never report success for a lost compare-and-swap).
func requireOneRow(res sql.Result, op string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("privacy: %s rows affected: %w", op, err)
	}
	if n != 1 {
		return fmt.Errorf("%w: %s lost compare-and-swap (rows=%d)", ErrLegalHoldInvalidTransition, op, n)
	}
	return nil
}

func (s *LegalHoldService) signerKeyID() string {
	if s.Signer == nil {
		return ""
	}
	return s.Signer.KeyID
}

// RenewReview returns a review-due matter to DUAL_CUSTODY_ACTIVE with
// an advanced periodic review date (second-principal attestation:
// caller must differ from the original proposer).
func (s *LegalHoldService) RenewReview(ctx context.Context, orgID, matterID, callerID string, newReviewDueMs int64) (Matter, error) {
	if newReviewDueMs <= s.nowMs() {
		return Matter{}, fmt.Errorf("%w: new periodic_review_due_at_ms must be in the future", ErrLegalHoldInvalidInput)
	}
	var out Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		m, lerr := s.loadFrom(ctx, q, orgID, matterID)
		if lerr != nil {
			return lerr
		}
		if m.State != HoldStateReviewDue {
			return fmt.Errorf("%w: renew requires PERIODIC_REVIEW_DUE, got %s", ErrLegalHoldInvalidTransition, m.State)
		}
		if callerID == m.ProposerID {
			return ErrLegalHoldSingleActorForbidden
		}
		res, xerr := q.ExecContext(ctx, s.rebind(`
			UPDATE legal_hold_matters
			SET state = ?, periodic_review_due_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`),
			HoldStateActive, newReviewDueMs, orgID, matterID, HoldStateReviewDue)
		if xerr != nil {
			return fmt.Errorf("privacy: renew legal hold review: %w", xerr)
		}
		if rerr := requireOneRow(res, "renew legal hold review"); rerr != nil {
			return rerr
		}
		out, lerr = s.loadFrom(ctx, q, orgID, matterID)
		return lerr
	})
	if err != nil {
		return Matter{}, err
	}
	return out, nil
}

// MarkReviewDue transitions an active matter whose review date has
// passed to PERIODIC_REVIEW_DUE (hold remains enforced).
func (s *LegalHoldService) MarkReviewDue(ctx context.Context, orgID, matterID string, nowMs int64) (bool, error) {
	done := false
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		m, lerr := s.loadFrom(ctx, q, orgID, matterID)
		if lerr != nil {
			return lerr
		}
		if m.State != HoldStateActive || nowMs < m.Scope.PeriodicReviewDueAtMs {
			return nil
		}
		res, xerr := q.ExecContext(ctx, s.rebind(`
			UPDATE legal_hold_matters SET state = ?
			WHERE org_id = ? AND id = ? AND state = ?`),
			HoldStateReviewDue, orgID, matterID, HoldStateActive)
		if xerr != nil {
			return fmt.Errorf("privacy: mark legal hold review due: %w", xerr)
		}
		n, _ := res.RowsAffected()
		done = n > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return done, nil
}

// ActiveHolds loads matters in enforced states for one org.
func (s *LegalHoldService) ActiveHolds(ctx context.Context, orgID string) ([]Matter, error) {
	var out []Matter
	err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(matterSelectCols+`
			WHERE org_id = ? AND state IN (?, ?, ?) ORDER BY created_at_ms`),
			orgID, HoldStateActive, HoldStateReviewDue, HoldStateReleasePend)
		if qerr != nil {
			return fmt.Errorf("privacy: load active legal holds: %w", qerr)
		}
		defer rows.Close()
		for rows.Next() {
			m, serr := scanMatter(rows)
			if serr != nil {
				return fmt.Errorf("privacy: scan active legal hold: %w", serr)
			}
			out = append(out, m)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		for i := range out {
			crows, cerr := q.QueryContext(ctx, s.rebind(`
				SELECT project_id, custodian_pseudonym FROM legal_hold_custodians
				WHERE org_id = ? AND matter_id = ? ORDER BY project_id, custodian_pseudonym`), orgID, out[i].ID)
			if cerr != nil {
				return fmt.Errorf("privacy: load active hold custodians: %w", cerr)
			}
			for crows.Next() {
				var c Custodian
				if serr := crows.Scan(&c.ProjectID, &c.Pseudonym); serr != nil {
					_ = crows.Close()
					return fmt.Errorf("privacy: scan active hold custodian: %w", serr)
				}
				out[i].Custodians = append(out[i].Custodians, c)
			}
			if err := crows.Err(); err != nil {
				_ = crows.Close()
				return err
			}
			_ = crows.Close()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CoveredByActiveHold reports whether an enforced matter covers the
// record slice (project, pseudonym, class, timestamp). Empty
// pseudonym matches project+class+window (subject-less records such
// as debug capsules, mirroring ttl blob preservation). Empty class
// matches any class (subject-salt erasure checks).
func CoveredByActiveHold(holds []Matter, projectID, pseudonym, recordClass string, atMs int64) (string, bool) {
	for _, m := range holds {
		if atMs < m.Scope.WindowFromMs || atMs > m.Scope.WindowToMs {
			continue
		}
		if recordClass != "" {
			classOK := false
			for _, rc := range m.Scope.ScopedRecordClasses {
				if rc == recordClass {
					classOK = true
				}
			}
			if !classOK {
				continue
			}
		}
		projOK := false
		for _, p := range m.Scope.ScopedProjectIDs {
			if p == projectID {
				projOK = true
			}
		}
		if !projOK {
			continue
		}
		if pseudonym == "" {
			return m.ID, true
		}
		for _, c := range m.Custodians {
			if c.ProjectID == projectID && (c.Pseudonym == pseudonym || c.Pseudonym == AllCustodiansSentinel) {
				return m.ID, true
			}
		}
	}
	return "", false
}

// ArchiveRecord seals one plaintext record under the matter HPKE
// public key and appends it to the WORM sink (AC-137-01). The
// manifest head pointer on the matter row advances atomically after
// the sink accept.
func (s *LegalHoldService) ArchiveRecord(ctx context.Context, orgID, matterID string, plaintext []byte) (worm.Receipt, error) {
	if s.Worm == nil {
		return worm.Receipt{}, fmt.Errorf("%w: worm sink is not configured", worm.ErrWormSinkUnavailable)
	}
	m, err := s.Load(ctx, orgID, matterID)
	if err != nil {
		return worm.Receipt{}, err
	}
	switch m.State {
	case HoldStateActive, HoldStateReviewDue, HoldStateReleasePend:
	default:
		return worm.Receipt{}, fmt.Errorf("%w: archive requires an active hold, got %s", ErrLegalHoldInvalidTransition, m.State)
	}
	metas, err := s.Worm.List(ctx, orgID, matterID)
	if err != nil {
		return worm.Receipt{}, err
	}
	seq := worm.NextSeq(metas)
	now := s.nowMs()
	info := []byte("tanpopo:worm:v1\x00" + orgID + "\x00" + matterID + "\x00" + fmt.Sprint(seq))
	enc, sealed, serr := vault.SealHPKE(m.Scope.KEMSuite, m.Scope.MatterHPKEPublicKeyB64, info, plaintext)
	if serr != nil {
		return worm.Receipt{}, serr
	}
	ctSum := sha256.Sum256(sealed)
	manifestCore := map[string]any{
		"org_id":             orgID,
		"matter_id":          matterID,
		"seq":                seq,
		"kem_suite":          m.Scope.KEMSuite,
		"matter_hpke_key_id": m.Scope.MatterHPKEKeyID,
		"ciphertext_sha256":  hex.EncodeToString(ctSum[:]),
		"created_at_ms":      now,
	}
	coreBytes, cerr := audit.CanonicalizeValue(manifestCore)
	if cerr != nil {
		return worm.Receipt{}, fmt.Errorf("%w: canonicalize worm manifest: %v", ErrLegalHoldInvalidInput, cerr)
	}
	_, sigB64, serr := s.sign("tanpopo:worm-manifest:v1\x00", coreBytes)
	if serr != nil {
		return worm.Receipt{}, serr
	}
	manifestCore["manifest_signature_b64"] = sigB64
	manifestCore["signer_key_id"] = s.signerKeyID()
	manifestBytes, cerr := audit.CanonicalizeValue(manifestCore)
	if cerr != nil {
		return worm.Receipt{}, fmt.Errorf("%w: canonicalize worm manifest: %v", ErrLegalHoldInvalidInput, cerr)
	}
	receipt, perr := s.Worm.Put(ctx, worm.Object{
		OrgID: orgID, MatterID: matterID, Seq: seq,
		Ciphertext: sealed, EncBlob: enc, KEMSuite: m.Scope.KEMSuite,
		ManifestJSON: manifestBytes, CreatedAtMs: now,
	})
	if perr != nil {
		return worm.Receipt{}, perr
	}
	headCore := map[string]any{
		"head_seq":          seq,
		"manifest_sha256":   receipt.ManifestSHA256,
		"storage_uri":       receipt.StorageURI,
		"worm_backend_mode": m.Scope.WormBackendMode,
	}
	headBytes, herr := audit.CanonicalizeValue(headCore)
	if herr != nil {
		return receipt, fmt.Errorf("%w: canonicalize worm head: %v", ErrLegalHoldInvalidInput, herr)
	}
	uerr := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		_, xerr := q.ExecContext(ctx, s.rebind(`
			UPDATE legal_hold_matters SET worm_manifest_head_jcs = ?
			WHERE org_id = ? AND id = ?`), string(headBytes), orgID, matterID)
		return xerr
	})
	if uerr != nil {
		return receipt, fmt.Errorf("privacy: update worm manifest head: %w", uerr)
	}
	return receipt, nil
}
