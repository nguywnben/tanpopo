// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0062 / FEAT-016 PTU (provisioned throughput) capacity commitments
// and PAYG spillover planning over ptu_capacity_commitments (created by
// TP-IMP-0051 migrations 0031/0011; this unit owns the modeling semantics).
//
// Money is integer Uint128Pico only: the hourly commitment is stored as
// micros + pico-remainder (picos = micros*1_000_000 + rem) exactly as the
// dual-engine DDL CHECK requires. Zero float64 anywhere in this file.

// ErrInvalidPTUCommitment is the FEAT-016 canonical validation failure
// (HTTP 422 invalid_ptu_commitment at the admin surface).
var ErrInvalidPTUCommitment = fmt.Errorf("%w: invalid_ptu_commitment", port.ErrInvalidInput)

// Capacity tiers recorded against usage (FEAT-016 / BR-016-02).
const (
	PTUTierProvisioned   = "PROVISIONED"
	PTUTierPaygSpillover = "PAYG_SPILLOVER"
	PTUTierShed          = "SHED"
)

// PTUCommitment represents one ptu_capacity_commitments row.
type PTUCommitment struct {
	ID                    string
	OrgID                 string
	DeploymentID          string
	CommittedTPM          int64
	CommittedRPM          int64
	HourlyCommitment      fixedpoint.Uint128Pico
	HourlyMicros          int64
	HourlyPicoRem         int64
	SoftSpilloverPct      int64
	PriorityHeadroomPct   int64
	DisallowPaygSpillover bool
	Version               int64
	UpdatedAtMs           int64
}

// UpsertPTUCommitmentParams configures UpsertPTUCommitment. ExpectedVersion
// 0 means create-only; >0 updates by CAS against the existing row.
type UpsertPTUCommitmentParams struct {
	OrgID                 string
	DeploymentID          string
	CommittedTPM          int64
	CommittedRPM          int64
	HourlyMicros          int64
	HourlyPicoRem         int64
	SoftSpilloverPct      int64
	PriorityHeadroomPct   int64
	DisallowPaygSpillover bool
	ExpectedVersion       int64
}

// ValidatePTUCommitmentParams enforces the DDL CHECK domain plus the
// FEAT-016 modeling rules (a commitment must reserve some capacity).
func ValidatePTUCommitmentParams(params UpsertPTUCommitmentParams) error {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.DeploymentID) == "" {
		return fmt.Errorf("%w: org_id and deployment_id are required", ErrInvalidPTUCommitment)
	}
	if params.CommittedTPM < 0 || params.CommittedRPM < 0 {
		return fmt.Errorf("%w: committed_tpm and committed_rpm must be >= 0", ErrInvalidPTUCommitment)
	}
	if params.CommittedTPM == 0 && params.CommittedRPM == 0 {
		return fmt.Errorf("%w: committed_tpm and committed_rpm cannot both be zero", ErrInvalidPTUCommitment)
	}
	if params.HourlyMicros < 0 {
		return fmt.Errorf("%w: hourly_commitment_micros must be >= 0", ErrInvalidPTUCommitment)
	}
	if params.HourlyPicoRem < 0 || params.HourlyPicoRem > 999_999 {
		return fmt.Errorf("%w: hourly_commitment_pico_rem must be in [0, 999999]", ErrInvalidPTUCommitment)
	}
	if params.SoftSpilloverPct < 1 || params.SoftSpilloverPct > 100 {
		return fmt.Errorf("%w: soft_spillover_utilization_pct must be in [1, 100]", ErrInvalidPTUCommitment)
	}
	if params.PriorityHeadroomPct < 0 || params.PriorityHeadroomPct > 50 {
		return fmt.Errorf("%w: priority_headroom_pct must be in [0, 50]", ErrInvalidPTUCommitment)
	}
	if params.ExpectedVersion < 0 {
		return fmt.Errorf("%w: expected_version must be >= 0", ErrInvalidPTUCommitment)
	}
	return nil
}

// hourlyPicos derives the Uint128Pico hourly commitment from micros+rem.
func hourlyPicos(micros, rem int64) (fixedpoint.Uint128Pico, error) {
	base, err := fixedpoint.FromUint64(uint64(micros)).MulU64(1_000_000)
	if err != nil {
		return fixedpoint.Uint128Pico{}, fmt.Errorf("%w: hourly commitment overflow", ErrInvalidPTUCommitment)
	}
	return base.Add(fixedpoint.FromUint64(uint64(rem)))
}

func (r *Repository) ptuBoolParam(v bool) any {
	if r.dialect == port.DialectPostgres {
		return v
	}
	if v {
		return 1
	}
	return 0
}

// UpsertPTUCommitment creates (ExpectedVersion==0, must not exist) or
// CAS-updates (ExpectedVersion>0) the single commitment for a deployment.
func (r *Repository) UpsertPTUCommitment(ctx context.Context, params UpsertPTUCommitmentParams) (*PTUCommitment, error) {
	if err := ValidatePTUCommitmentParams(params); err != nil {
		return nil, err
	}
	picos, err := hourlyPicos(params.HourlyMicros, params.HourlyPicoRem)
	if err != nil {
		return nil, err
	}
	picosText, err := picos.FormatZeroPadded38()
	if err != nil {
		return nil, fmt.Errorf("%w: hourly commitment exceeds persistable range", ErrInvalidPTUCommitment)
	}
	now := r.nowMs()
	if err := r.withOrgTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		// Deployment must exist in this org (FK also enforces, but the
		// explicit check keeps tenant isolation errors as ErrNotFound).
		var depCount int
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `SELECT COUNT(1) FROM model_deployments WHERE org_id = ? AND id = ?`), params.OrgID, params.DeploymentID).Scan(&depCount); err != nil {
			return mapDBError(err)
		}
		if depCount == 0 {
			return fmt.Errorf("%w: model_deployment %q", port.ErrNotFound, params.DeploymentID)
		}
		var existingID string
		var existingVersion int64
		qerr := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `SELECT id, version FROM ptu_capacity_commitments WHERE org_id = ? AND deployment_id = ?`), params.OrgID, params.DeploymentID).Scan(&existingID, &existingVersion)
		if params.ExpectedVersion == 0 {
			if qerr == nil {
				return fmt.Errorf("%w: ptu commitment already exists for deployment %q", port.ErrAlreadyExists, params.DeploymentID)
			}
			if !errors.Is(qerr, sql.ErrNoRows) {
				return mapDBError(qerr)
			}
			id, idErr := idgen.New(idgen.PrefixPTUCommitment)
			if idErr != nil {
				return idErr
			}
			if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
				INSERT INTO ptu_capacity_commitments (
					id, org_id, deployment_id, committed_tpm, committed_rpm,
					hourly_commitment_picos, hourly_commitment_micros, hourly_commitment_pico_rem,
					soft_spillover_utilization_pct, priority_headroom_pct, disallow_payg_spillover,
					version, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`),
				id, params.OrgID, params.DeploymentID, params.CommittedTPM, params.CommittedRPM,
				picosText, params.HourlyMicros, params.HourlyPicoRem,
				params.SoftSpilloverPct, params.PriorityHeadroomPct, r.ptuBoolParam(params.DisallowPaygSpillover),
				now,
			); err != nil {
				return mapWriteDBError(err)
			}
			if err := r.appendChangelogTx(ctx, tx, &params.OrgID, "ptu_capacity_commitment", id, port.MutationUpsert, false, now); err != nil {
				return err
			}
			return r.emitAuditTx(ctx, tx, &params.OrgID, "ptu_capacity_commitment.created", "ptu_capacity_commitment", id, map[string]any{
				"deployment_id": params.DeploymentID, "committed_tpm": params.CommittedTPM, "committed_rpm": params.CommittedRPM,
			}, now)
		}
		if errors.Is(qerr, sql.ErrNoRows) {
			return fmt.Errorf("%w: ptu_capacity_commitment for deployment %q", port.ErrNotFound, params.DeploymentID)
		}
		if qerr != nil {
			return mapDBError(qerr)
		}
		if existingVersion != params.ExpectedVersion {
			return port.ErrVersionConflict
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE ptu_capacity_commitments
			SET committed_tpm = ?, committed_rpm = ?,
			    hourly_commitment_picos = ?, hourly_commitment_micros = ?, hourly_commitment_pico_rem = ?,
			    soft_spillover_utilization_pct = ?, priority_headroom_pct = ?, disallow_payg_spillover = ?,
			    version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND deployment_id = ? AND version = ?`),
			params.CommittedTPM, params.CommittedRPM,
			picosText, params.HourlyMicros, params.HourlyPicoRem,
			params.SoftSpilloverPct, params.PriorityHeadroomPct, r.ptuBoolParam(params.DisallowPaygSpillover),
			now, params.OrgID, params.DeploymentID, params.ExpectedVersion,
		)
		if err != nil {
			return mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, &params.OrgID, "ptu_capacity_commitment", existingID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, &params.OrgID, "ptu_capacity_commitment.updated", "ptu_capacity_commitment", existingID, map[string]any{
			"deployment_id": params.DeploymentID, "committed_tpm": params.CommittedTPM, "committed_rpm": params.CommittedRPM,
		}, now)
	}); err != nil {
		return nil, err
	}
	return r.GetPTUCommitment(ctx, params.OrgID, params.DeploymentID)
}

// GetPTUCommitment loads the commitment for one deployment in one org.
func (r *Repository) GetPTUCommitment(ctx context.Context, orgID, deploymentID string) (*PTUCommitment, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(deploymentID) == "" {
		return nil, fmt.Errorf("%w: org_id and deployment_id are required", port.ErrInvalidInput)
	}
	var out *PTUCommitment
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		var (
			c        PTUCommitment
			disallow port.FlexBool
		)
		// hourly_commitment_picos is derived from micros+remainder
		// (the canonical DDL form), so the stored column is not read.
		err := q.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT id, org_id, deployment_id, committed_tpm, committed_rpm,
			       hourly_commitment_micros, hourly_commitment_pico_rem,
			       soft_spillover_utilization_pct, priority_headroom_pct, disallow_payg_spillover,
			       version, updated_at_ms
			FROM ptu_capacity_commitments WHERE org_id = ? AND deployment_id = ?`),
			orgID, deploymentID,
		).Scan(
			&c.ID, &c.OrgID, &c.DeploymentID, &c.CommittedTPM, &c.CommittedRPM,
			&c.HourlyMicros, &c.HourlyPicoRem,
			&c.SoftSpilloverPct, &c.PriorityHeadroomPct, &disallow,
			&c.Version, &c.UpdatedAtMs,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: ptu_capacity_commitment for deployment %q", port.ErrNotFound, deploymentID)
		}
		if err != nil {
			return mapDBError(err)
		}
		picos, perr := hourlyPicos(c.HourlyMicros, c.HourlyPicoRem)
		if perr != nil {
			return perr
		}
		c.HourlyCommitment = picos
		c.DisallowPaygSpillover = bool(disallow)
		out = &c
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeletePTUCommitment removes the commitment under optimistic locking.
func (r *Repository) DeletePTUCommitment(ctx context.Context, orgID, deploymentID string, expectedVersion int64) error {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(deploymentID) == "" || expectedVersion < 1 {
		return fmt.Errorf("%w: org_id, deployment_id, and expected_version >= 1 are required", port.ErrInvalidInput)
	}
	now := r.nowMs()
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		// Resolve the commitment ID first so changelog/audit entity IDs
		// match create/update (previously the deployment ID was used).
		var commitmentID string
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `SELECT id FROM ptu_capacity_commitments WHERE org_id = ? AND deployment_id = ?`), orgID, deploymentID).Scan(&commitmentID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: ptu_capacity_commitment for deployment %q", port.ErrNotFound, deploymentID)
			}
			return mapDBError(err)
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			DELETE FROM ptu_capacity_commitments
			WHERE org_id = ? AND deployment_id = ? AND version = ?`),
			orgID, deploymentID, expectedVersion,
		)
		if err != nil {
			return mapWriteDBError(err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, &orgID, "ptu_capacity_commitment", commitmentID, port.MutationDelete, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, &orgID, "ptu_capacity_commitment.deleted", "ptu_capacity_commitment", commitmentID, map[string]any{
			"deployment_id": deploymentID,
		}, now)
	}); err != nil {
		return err
	}
	return r.syncSnapshot(ctx)
}

// PTUFallbackCandidate is one potential PAYG spillover target deployment.
type PTUFallbackCandidate struct {
	DeploymentID string
	DataRegion   string
	Routable     bool
}

// PTUPlanInput describes one capacity planning decision.
type PTUPlanInput struct {
	Commitment    PTUCommitment
	HomeRegion    string
	WindowTPMUsed int64
	WindowRPMUsed int64
	RequestTPM    int64
	RequestRPM    int64
	Priority      bool
	Fallbacks     []PTUFallbackCandidate
}

// PTUPlan is the deterministic spillover split for one request batch.
type PTUPlan struct {
	Tier                 string
	ProvisionedTPM       int64
	SpilloverTPM         int64
	ShedTPM              int64
	ProvisionedRPM       int64
	SpilloverRPM         int64
	ShedRPM              int64
	FallbackDeploymentID string
	RetryAfterSeconds    int64
}

// pctOf computes floor(committed * pct / 100) without overflow for any
// non-negative committed int64 and pct in [0,100]. Callers must keep pct
// inside that range (ValidatePTUCommitmentParams enforces it at the
// boundary); outside it the decomposition is not overflow-safe.
func pctOf(committed, pct int64) int64 {
	if committed <= 0 || pct <= 0 {
		return 0
	}
	return (committed/100)*pct + ((committed%100)*pct)/100
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// PlanPTUCapacity splits one demand batch into PROVISIONED / PAYG_SPILLOVER /
// SHED portions (AC-016-01..03). Provisioned allowance is the soft-spillover
// cap minus already-consumed window usage; non-priority demand additionally
// stops at the priority-headroom reserve. Excess spills only to a routable
// fallback in the home region (residency fence); when spillover is disallowed
// or no compliant fallback exists the excess sheds with Retry-After.
//
// Zero-dimension semantics (shard deviation DEV-0062-C): a zero committed
// TPM (or RPM) means ZERO allowance on that dimension — never unlimited.
// All demand on a zero dimension spills or sheds.
func PlanPTUCapacity(in PTUPlanInput) PTUPlan {
	c := in.Commitment
	softTPM := pctOf(c.CommittedTPM, c.SoftSpilloverPct)
	softRPM := pctOf(c.CommittedRPM, c.SoftSpilloverPct)
	capTPM, capRPM := softTPM, softRPM
	if !in.Priority {
		capTPM -= pctOf(c.CommittedTPM, c.PriorityHeadroomPct)
		capRPM -= pctOf(c.CommittedRPM, c.PriorityHeadroomPct)
	}
	provTPM := minInt64(in.RequestTPM, maxInt64(0, capTPM-in.WindowTPMUsed))
	provRPM := minInt64(in.RequestRPM, maxInt64(0, capRPM-in.WindowRPMUsed))
	if provTPM < 0 {
		provTPM = 0
	}
	if provRPM < 0 {
		provRPM = 0
	}
	excessTPM := maxInt64(0, in.RequestTPM-provTPM)
	excessRPM := maxInt64(0, in.RequestRPM-provRPM)

	var fallback string
	for _, fb := range in.Fallbacks {
		if fb.Routable && strings.TrimSpace(fb.DeploymentID) != "" && strings.EqualFold(strings.TrimSpace(fb.DataRegion), strings.TrimSpace(in.HomeRegion)) {
			fallback = fb.DeploymentID
			break
		}
	}
	plan := PTUPlan{
		ProvisionedTPM: provTPM,
		ProvisionedRPM: provRPM,
	}
	if !c.DisallowPaygSpillover && fallback != "" {
		plan.SpilloverTPM = excessTPM
		plan.SpilloverRPM = excessRPM
		plan.FallbackDeploymentID = fallback
	} else {
		plan.ShedTPM = excessTPM
		plan.ShedRPM = excessRPM
	}
	switch {
	case plan.SpilloverTPM > 0 || plan.SpilloverRPM > 0:
		plan.Tier = PTUTierPaygSpillover
	case plan.ShedTPM > 0 || plan.ShedRPM > 0:
		plan.Tier = PTUTierShed
		plan.RetryAfterSeconds = 60
	default:
		plan.Tier = PTUTierProvisioned
	}
	return plan
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
