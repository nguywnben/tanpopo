// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0064 (DOM-03 Part 2): complete LC-02 LogicalModel and
// ModelDeployment lifecycle (FEAT-021 / PG-004), BlindBroker account
// discovery persistence and atomic bulk onboarding (FEAT-019), the
// weights-license gate (FEAT-023), deprecation monitoring and the
// migration advisor (FEAT-022 / INN-02).
//
// LC-02 legal chain (frozen register): DISCOVERED -> ACTIVE ->
// DEPRECATED -> DRAINING -> DISABLED -> RETIRED -> DELETED. This
// implementation additionally allows manual drain from ACTIVE,
// direct disable shortcuts, and enable (DISABLED -> ACTIVE) because
// BR-021-02 requires DISABLED to be reversible; recorded in the unit
// shard deviations, mirroring the TP-IMP-0062 LC-01 precedent.

const logicalModelSelectCols = `id, org_id, canonical_slug, COALESCE(NULLIF(display_name, ''), canonical_slug), modality_kind, context_window,
		       max_output_tokens, base_capabilities_json, state, spdx_license_id, license_class,
		       restricted_jurisdictions_json, output_distillation_prohibited, sunset_at_ms,
		       replacement_model_slug, version, created_at_ms, updated_at_ms`

// Canonical catalog errors owned by TP-IMP-0064.
var (
	ErrModelLicenseDenied          = errors.New("catalog: model_license_denied")
	ErrModelDeprecated             = errors.New("catalog: model_deprecated")
	ErrModelNotEntitled            = errors.New("catalog: model_not_entitled")
	ErrResidencyViolation          = errors.New("catalog: residency_violation")
	ErrAmbiguousRateConfirmation   = errors.New("catalog: ambiguous_model_rate_confirmation_required")
	ErrCandidateNotEntitled        = errors.New("catalog: candidate_not_entitled")
	ErrContextWindowRegression     = errors.New("catalog: context_window_regression")
	ErrAdvisorBlocked              = errors.New("catalog: migration_advisor_blocked")
)

// Lifecycle actions accepted by the LC-02 transition endpoints.
const (
	ModelLifecycleDeprecate = "deprecate"
	ModelLifecycleDrain     = "drain"
	ModelLifecycleDisable   = "disable"
	ModelLifecycleEnable    = "enable"
	ModelLifecycleRetire    = "retire"
)

func nullInt64Ptr(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// boolFromDBValue normalizes SQLite INTEGER 0/1 and PostgreSQL BOOLEAN
// scan results into a Go bool.
func boolFromDBValue(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case int64:
		return t != 0
	case int:
		return t != 0
	case []byte:
		s := strings.TrimSpace(string(t))
		return s == "1" || strings.EqualFold(s, "true")
	case string:
		s := strings.TrimSpace(t)
		return s == "1" || strings.EqualFold(s, "true")
	}
	return false
}

// marshalJurisdictions validates and marshals restricted jurisdiction
// codes (normalized to upper case, deduplicated, order-preserved).
func marshalJurisdictions(in []string) (string, error) {
	seen := map[string]struct{}{}
	out := []string{}
	for _, raw := range in {
		code := strings.ToUpper(strings.TrimSpace(raw))
		if code == "" {
			return "", fmt.Errorf("%w: restricted_jurisdictions entries must not be empty", port.ErrInvalidInput)
		}
		if len(code) > 64 {
			return "", fmt.Errorf("%w: restricted_jurisdictions entry %q exceeds 64 chars", port.ErrInvalidInput, raw)
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func normalizeJurisdictions(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if code := strings.ToUpper(strings.TrimSpace(raw)); code != "" {
			out = append(out, code)
		}
	}
	return out
}

// scanLogicalModelRow scans one logical_models row in
// logicalModelSelectCols order.
func scanLogicalModelRow(row interface{ Scan(dest ...any) error }) (*LogicalModel, error) {
	var (
		out          LogicalModel
		rowOrgID     sql.NullString
		capsJSON     string
		spdx         sql.NullString
		restrictions string
		distillation any
		sunset       sql.NullInt64
		replacement  sql.NullString
	)
	if err := row.Scan(
		&out.ID, &rowOrgID, &out.CanonicalSlug, &out.DisplayName, &out.ModalityKind, &out.ContextWindow,
		&out.MaxOutputTokens, &capsJSON, &out.State, &spdx, &out.LicenseClass,
		&restrictions, &distillation, &sunset, &replacement, &out.Version, &out.CreatedAtMs, &out.UpdatedAtMs,
	); err != nil {
		return nil, err
	}
	if rowOrgID.Valid {
		v := rowOrgID.String
		out.OrgID = &v
	}
	caps, err := decodeStringMapStrict(capsJSON, "base_capabilities_json")
	if err != nil {
		return nil, err
	}
	out.BaseCapabilities = caps
	if spdx.Valid {
		v := spdx.String
		out.SPDXLicenseID = &v
	}
	jurisdictions, err := decodeStringSliceStrict(restrictions, "restricted_jurisdictions_json")
	if err != nil {
		return nil, err
	}
	out.RestrictedJurisdictions = jurisdictions
	out.OutputDistillationProhibited = boolFromDBValue(distillation)
	if sunset.Valid {
		v := sunset.Int64
		out.SunsetAtMs = &v
	}
	if replacement.Valid {
		v := replacement.String
		out.ReplacementModelSlug = &v
	}
	return &out, nil
}

// getLogicalModelTx reads a model inside an already org/operator
// scoped transaction. When orgID is non-nil the model must belong to
// that org or be global; when nil only global models are visible.
func (r *Repository) getLogicalModelTx(ctx context.Context, tx dbQuerier, orgID *string, id string) (*LogicalModel, error) {
	var query string
	var args []any
	if orgID != nil && strings.TrimSpace(*orgID) != "" {
		query = port.Rebind(r.dialect, `SELECT `+logicalModelSelectCols+`
			FROM logical_models WHERE id = ? AND (org_id = ? OR org_id IS NULL)`)
		args = []any{id, strings.TrimSpace(*orgID)}
	} else {
		query = port.Rebind(r.dialect, `SELECT `+logicalModelSelectCols+`
			FROM logical_models WHERE id = ? AND org_id IS NULL`)
		args = []any{id}
	}
	m, err := scanLogicalModelRow(tx.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: logical_model %q", port.ErrNotFound, id)
	}
	if err != nil {
		return nil, mapDBError(err)
	}
	return m, nil
}

// withModelScopeTx runs fn in a transaction scoped to the owning org
// (non-nil) or the operator plane for global models (nil).
func (r *Repository) withModelScopeTx(ctx context.Context, orgID *string, fn func(tx *sql.Tx) error) error {
	return r.withTx(ctx, func(tx *sql.Tx) error {
		if orgID != nil && strings.TrimSpace(*orgID) != "" {
			if err := port.SetOrgRLSTx(ctx, tx, r.dialect, strings.TrimSpace(*orgID)); err != nil {
				return err
			}
		} else if err := port.SetOperatorRLSTx(ctx, tx, r.dialect); err != nil {
			return err
		}
		return fn(tx)
	})
}

// UpdateLogicalModelParams configures UpdateLogicalModel (LC-02 edit,
// BR-021-01). Nil fields are left unchanged.
type UpdateLogicalModelParams struct {
	OrgID                      *string
	ModelID                    string
	ExpectedVersion            int64
	DisplayName                *string
	ContextWindow              *int64
	MaxOutputTokens            *int64
	BaseCapabilities           map[string]string
	SPDXLicenseID              *string
	LicenseClass               *string
	RestrictedJurisdictions    *[]string
	OutputDistillationProhibited *bool
	SunsetAtMs                 *int64
	ReplacementModelSlug       *string
}

// UpdateLogicalModel applies an optimistic-locked edit to a logical
// model without recreating it (identity and deployments preserved).
// Tombstoned (RETIRED/DELETED) models reject edits with
// ErrTombstonedResource.
func (r *Repository) UpdateLogicalModel(ctx context.Context, params UpdateLogicalModelParams) (*LogicalModel, error) {
	if strings.TrimSpace(params.ModelID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: model_id and expected_version >= 1 are required", port.ErrInvalidInput)
	}
	var capsJSON *string
	if params.BaseCapabilities != nil {
		encoded, err := validateAndMarshalCapabilityMap(params.BaseCapabilities)
		if err != nil {
			return nil, err
		}
		capsJSON = &encoded
	}
	if params.ContextWindow != nil && *params.ContextWindow < 1 {
		return nil, fmt.Errorf("%w: context_window must be >= 1", port.ErrInvalidInput)
	}
	if params.MaxOutputTokens != nil && *params.MaxOutputTokens < 0 {
		return nil, fmt.Errorf("%w: max_output_tokens must be >= 0", port.ErrInvalidInput)
	}
	if params.LicenseClass != nil && !isValidLicenseClass(*params.LicenseClass) {
		return nil, fmt.Errorf("%w: invalid license_class %q", port.ErrInvalidInput, *params.LicenseClass)
	}
	var restrictionsJSON *string
	if params.RestrictedJurisdictions != nil {
		encoded, err := marshalJurisdictions(*params.RestrictedJurisdictions)
		if err != nil {
			return nil, err
		}
		restrictionsJSON = &encoded
	}
	now := r.nowMs()
	if err := r.withModelScopeTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		cur, err := r.getLogicalModelTx(ctx, tx, params.OrgID, params.ModelID)
		if err != nil {
			return err
		}
		if cur.Version != params.ExpectedVersion {
			return fmt.Errorf("%w: logical_model %q version=%d expected=%d", port.ErrVersionConflict, params.ModelID, cur.Version, params.ExpectedVersion)
		}
		if IsTombstonedState(cur.State) {
			return fmt.Errorf("%w: logical model in state %s", ErrTombstonedResource, cur.State)
		}
		displayName := cur.DisplayName
		if params.DisplayName != nil {
			displayName = strings.TrimSpace(*params.DisplayName)
		}
		contextWindow := cur.ContextWindow
		if params.ContextWindow != nil {
			contextWindow = *params.ContextWindow
		}
		maxOutput := cur.MaxOutputTokens
		if params.MaxOutputTokens != nil {
			maxOutput = *params.MaxOutputTokens
		}
		caps := cur.BaseCapabilities
		if capsJSON != nil {
			caps = params.BaseCapabilities
		}
		capsEncoded, err := validateAndMarshalCapabilityMap(caps)
		if err != nil {
			return err
		}
		spdx := cur.SPDXLicenseID
		if params.SPDXLicenseID != nil {
			spdx = params.SPDXLicenseID
		}
		licenseClass := cur.LicenseClass
		if params.LicenseClass != nil {
			licenseClass = *params.LicenseClass
		}
		restrictions := cur.RestrictedJurisdictions
		restrictionsEncoded := restrictionsJSON
		if restrictionsEncoded == nil {
			encoded, merr := marshalJurisdictions(restrictions)
			if merr != nil {
				return merr
			}
			restrictionsEncoded = &encoded
		}
		distillation := cur.OutputDistillationProhibited
		if params.OutputDistillationProhibited != nil {
			distillation = *params.OutputDistillationProhibited
		}
		sunset := cur.SunsetAtMs
		if params.SunsetAtMs != nil {
			sunset = params.SunsetAtMs
		}
		replacement := cur.ReplacementModelSlug
		if params.ReplacementModelSlug != nil {
			replacement = params.ReplacementModelSlug
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE logical_models SET
				display_name = ?, context_window = ?, max_output_tokens = ?,
				base_capabilities_json = ?, spdx_license_id = ?, license_class = ?,
				restricted_jurisdictions_json = ?, output_distillation_prohibited = ?,
				sunset_at_ms = ?, replacement_model_slug = ?,
				version = version + 1, updated_at_ms = ?
			WHERE id = ? AND version = ?`),
			displayName, contextWindow, maxOutput, capsEncoded, nullStrPtr(spdx), licenseClass,
			*restrictionsEncoded, port.BoolVal(r.dialect, distillation),
			nullInt64Ptr(sunset), nullStrPtr(replacement), now, params.ModelID, params.ExpectedVersion)
		if err != nil {
			return mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, params.OrgID, "logical_model", params.ModelID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		auditMeta := map[string]any{"version": params.ExpectedVersion + 1}
		if licenseClass != cur.LicenseClass {
			auditMeta["license_class"] = licenseClass
		}
		if params.SPDXLicenseID != nil {
			auditMeta["spdx_license_id"] = nullStrPtr(spdx)
		}
		if params.RestrictedJurisdictions != nil {
			auditMeta["restricted_jurisdictions"] = normalizeJurisdictions(*params.RestrictedJurisdictions)
		}
		if params.OutputDistillationProhibited != nil {
			auditMeta["output_distillation_prohibited"] = distillation
		}
		return r.emitAuditTx(ctx, tx, params.OrgID, "logical_model.updated", "logical_model", params.ModelID, auditMeta, now)
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	return r.GetLogicalModel(ctx, params.OrgID, params.ModelID)
}

// LogicalModelDependents is the PG-004 blast radius of a logical
// model: deployments that consume it and routes bound to them.
type LogicalModelDependents struct {
	DeploymentIDs []string
	RouteIDs      []string
	RouteSlugs    []string
}

// modelDependentsTx collects dependents inside a scoped transaction
// whose RLS scope already matches the caller's tenancy.
func (r *Repository) modelDependentsTx(ctx context.Context, tx *sql.Tx, modelID string) (LogicalModelDependents, error) {
	out := LogicalModelDependents{DeploymentIDs: []string{}, RouteIDs: []string{}, RouteSlugs: []string{}}
	rows, err := tx.QueryContext(ctx, port.Rebind(r.dialect, `
		SELECT id FROM model_deployments WHERE logical_model_id = ? ORDER BY id ASC`), modelID)
	if err != nil {
		return out, mapDBError(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return out, mapDBError(err)
		}
		out.DeploymentIDs = append(out.DeploymentIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return out, mapDBError(err)
	}
	_ = rows.Close()
	routeRows, err := tx.QueryContext(ctx, port.Rebind(r.dialect, `
		SELECT DISTINCT rp.id, rp.route_slug
		FROM route_targets rt
		JOIN model_deployments md ON md.org_id = rt.org_id AND md.id = rt.deployment_id
		JOIN route_policies rp ON rp.org_id = rt.org_id AND rp.id = rt.route_id
		WHERE md.logical_model_id = ?
		ORDER BY rp.route_slug ASC`), modelID)
	if err != nil {
		return out, mapDBError(err)
	}
	defer routeRows.Close()
	for routeRows.Next() {
		var id, slug string
		if err := routeRows.Scan(&id, &slug); err != nil {
			return out, mapDBError(err)
		}
		out.RouteIDs = append(out.RouteIDs, id)
		out.RouteSlugs = append(out.RouteSlugs, slug)
	}
	if err := routeRows.Err(); err != nil {
		return out, mapDBError(err)
	}
	return out, nil
}

// ListLogicalModelDependents returns the blast radius blocking a
// logical-model retire/delete (AC-021-03). orgID scopes visibility:
// org-owned models report their org's dependents; global models
// (nil) aggregate across orgs on PostgreSQL.
func (r *Repository) ListLogicalModelDependents(ctx context.Context, orgID *string, modelID string) (LogicalModelDependents, error) {
	if strings.TrimSpace(modelID) == "" {
		return LogicalModelDependents{}, fmt.Errorf("%w: model_id is required", port.ErrInvalidInput)
	}
	var out LogicalModelDependents
	err := r.withModelScopeTx(ctx, orgID, func(tx *sql.Tx) error {
		// Confirm the model is visible in this scope first.
		if _, err := r.getLogicalModelTx(ctx, tx, orgID, modelID); err != nil {
			return err
		}
		deps, err := r.modelDependentsTx(ctx, tx, modelID)
		if err != nil {
			return err
		}
		out = deps
		return nil
	})
	if err != nil {
		return LogicalModelDependents{}, err
	}
	return out, nil
}

// ModelLifecycleParams configures TransitionLogicalModelLifecycle.
type ModelLifecycleParams struct {
	OrgID           *string
	ModelID         string
	Action          string
	ExpectedVersion int64
	SunsetAtMs      *int64
	ReplacementSlug *string
}

// modelLifecycleTarget maps an LC-02 action to its target state and
// the source states it may fire from.
func modelLifecycleTarget(action, from string) (string, bool) {
	switch action {
	case ModelLifecycleDeprecate:
		if from == ModelStateActive || from == ModelStateDiscovered {
			return ModelStateDeprecated, true
		}
	case ModelLifecycleDrain:
		if from == ModelStateDeprecated || from == ModelStateActive {
			return ModelStateDraining, true
		}
	case ModelLifecycleDisable:
		if from == ModelStateDraining || from == ModelStateDeprecated ||
			from == ModelStateActive || from == ModelStateDiscovered {
			return ModelStateDisabled, true
		}
	case ModelLifecycleEnable:
		if from == ModelStateDisabled {
			return ModelStateActive, true
		}
	case ModelLifecycleRetire:
		if from == ModelStateDisabled {
			return ModelStateRetired, true
		}
	}
	return "", false
}

// TransitionLogicalModelLifecycle executes one LC-02 action under
// If-Match optimistic locking (BR-021-02):
//   - deprecate: ACTIVE|DISCOVERED -> DEPRECATED (optional sunset_at
//     and replacement slug recorded; new route binds are rejected by
//     the admin plane guard with 409 model_deprecated)
//   - drain:     DEPRECATED|ACTIVE -> DRAINING
//   - disable:   DRAINING|DEPRECATED|ACTIVE|DISCOVERED -> DISABLED
//   - enable:    DISABLED -> ACTIVE (reversible disable)
//   - retire:    DISABLED -> RETIRED, guarded by route targets
//     (409 ErrResourceInUse listing dependent routes)
//
// Deployments mirror the new lifecycle_state in the same
// transaction. Terminal models fail with ErrTombstonedResource.
func (r *Repository) TransitionLogicalModelLifecycle(ctx context.Context, params ModelLifecycleParams) (*LogicalModel, error) {
	if strings.TrimSpace(params.ModelID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: model_id and expected_version >= 1 are required", port.ErrInvalidInput)
	}
	action := strings.ToLower(strings.TrimSpace(params.Action))
	switch action {
	case ModelLifecycleDeprecate, ModelLifecycleDrain, ModelLifecycleDisable, ModelLifecycleEnable, ModelLifecycleRetire:
	default:
		return nil, fmt.Errorf("%w: action must be deprecate, drain, disable, enable, or retire", port.ErrInvalidInput)
	}
	now := r.nowMs()
	if err := r.withModelScopeTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		cur, err := r.getLogicalModelTx(ctx, tx, params.OrgID, params.ModelID)
		if err != nil {
			return err
		}
		if cur.Version != params.ExpectedVersion {
			return fmt.Errorf("%w: logical_model %q version=%d expected=%d", port.ErrVersionConflict, params.ModelID, cur.Version, params.ExpectedVersion)
		}
		if IsTombstonedState(cur.State) {
			return fmt.Errorf("%w: logical model in state %s", ErrTombstonedResource, cur.State)
		}
		target, ok := modelLifecycleTarget(action, cur.State)
		if !ok {
			return fmt.Errorf("%w: cannot %s logical model in state %s", ErrInvalidStateTransition, action, cur.State)
		}
		sunset := cur.SunsetAtMs
		if params.SunsetAtMs != nil {
			sunset = params.SunsetAtMs
		}
		replacement := cur.ReplacementModelSlug
		if params.ReplacementSlug != nil {
			replacement = params.ReplacementSlug
		}
		if action == ModelLifecycleRetire {
			deps, derr := r.modelDependentsTx(ctx, tx, params.ModelID)
			if derr != nil {
				return derr
			}
			if len(deps.RouteIDs) > 0 {
				return fmt.Errorf("%w: logical_model %q is referenced by routes %v", port.ErrResourceInUse, params.ModelID, deps.RouteSlugs)
			}
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE logical_models SET state = ?, sunset_at_ms = ?, replacement_model_slug = ?,
			       version = version + 1, updated_at_ms = ?
			WHERE id = ? AND version = ?`),
			target, nullInt64Ptr(sunset), nullStrPtr(replacement), now, params.ModelID, params.ExpectedVersion)
		if err != nil {
			return mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE model_deployments SET lifecycle_state = ?, version = version + 1, updated_at_ms = ?
			WHERE logical_model_id = ? AND lifecycle_state NOT IN ('RETIRED', 'DELETED')`),
			target, now, params.ModelID); err != nil {
			return mapWriteDBError(err)
		}
		if err := r.appendChangelogTx(ctx, tx, params.OrgID, "logical_model", params.ModelID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, params.OrgID, "logical_model.lifecycle", "logical_model", params.ModelID, map[string]any{
			"action": action, "from": cur.State, "to": target,
		}, now)
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	return r.GetLogicalModel(ctx, params.OrgID, params.ModelID)
}

// DeploymentLifecycleParams configures TransitionDeploymentLifecycle.
type DeploymentLifecycleParams struct {
	OrgID           string
	DeploymentID    string
	Action          string
	ExpectedVersion int64
}

// TransitionDeploymentLifecycle executes one LC-02 action on a
// deployment under If-Match locking, mirroring the logical-model
// chain onto lifecycle_state and the SM-04 state where the register
// couples them:
//   - deprecate: ACTIVE -> DEPRECATED (lifecycle only)
//   - drain:     ACTIVE|DEPRECATED -> DRAINING (+ DRAINING_MAINTENANCE)
//   - disable:   -> DISABLED (+ DISABLED)
//   - enable:    DISABLED -> ACTIVE (+ PROVISIONED; reactivation to
//     ACTIVE_HEALTHY goes through the existing PATCH state path)
//   - retire:    DISABLED -> RETIRED, guarded by route targets
func (r *Repository) TransitionDeploymentLifecycle(ctx context.Context, params DeploymentLifecycleParams) (*ModelDeployment, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.DeploymentID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: org_id, deployment_id, and expected_version >= 1 are required", port.ErrInvalidInput)
	}
	action := strings.ToLower(strings.TrimSpace(params.Action))
	switch action {
	case ModelLifecycleDeprecate, ModelLifecycleDrain, ModelLifecycleDisable, ModelLifecycleEnable, ModelLifecycleRetire:
	default:
		return nil, fmt.Errorf("%w: action must be deprecate, drain, disable, enable, or retire", port.ErrInvalidInput)
	}
	now := r.nowMs()
	if err := r.withOrgTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		cur, err := r.getDeploymentTx(ctx, tx, params.OrgID, params.DeploymentID)
		if err != nil {
			return err
		}
		if cur.Version != params.ExpectedVersion {
			return fmt.Errorf("%w: model_deployment %q version=%d expected=%d", port.ErrVersionConflict, params.DeploymentID, cur.Version, params.ExpectedVersion)
		}
		from := cur.LifecycleState
		if from == "" {
			from = ModelStateActive
		}
		if IsTombstonedState(from) {
			return fmt.Errorf("%w: deployment in lifecycle state %s", ErrTombstonedResource, from)
		}
		target, ok := modelLifecycleTarget(action, from)
		if !ok {
			return fmt.Errorf("%w: cannot %s deployment in lifecycle state %s", ErrInvalidStateTransition, action, cur.LifecycleState)
		}
		if action == ModelLifecycleRetire {
			var routeCount int
			if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
				SELECT COUNT(DISTINCT route_id) FROM route_targets
				WHERE org_id = ? AND deployment_id = ?`), params.OrgID, params.DeploymentID).Scan(&routeCount); err != nil {
				return mapDBError(err)
			}
			if routeCount > 0 {
				return fmt.Errorf("%w: model_deployment %q is referenced by %d route(s)", port.ErrResourceInUse, params.DeploymentID, routeCount)
			}
		}
		sm04 := cur.State
		switch target {
		case ModelStateDraining:
			sm04 = DeployStateDraining
		case ModelStateDisabled:
			sm04 = DeployStateDisabled
		case ModelStateActive:
			if action == ModelLifecycleEnable {
				sm04 = DeployStateProvisioned
			}
		case ModelStateRetired:
			sm04 = DeployStateDisabled
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE model_deployments SET lifecycle_state = ?, state = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND version = ?`),
			target, sm04, now, params.OrgID, params.DeploymentID, params.ExpectedVersion)
		if err != nil {
			return mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, &params.OrgID, "model_deployment", params.DeploymentID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, &params.OrgID, "model_deployment.lifecycle", "model_deployment", params.DeploymentID, map[string]any{
			"action": action, "from": cur.LifecycleState, "to": target,
		}, now)
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	return r.GetModelDeployment(ctx, params.OrgID, params.DeploymentID)
}

// DeleteLogicalModelLifecycle soft-deletes a RETIRED logical model
// (LC-02 RETIRED -> DELETED, PG-004): the row is tombstoned in place
// so settlement and audit lineage joins keep resolving. Models with
// dependents fail with ErrResourceInUse; non-RETIRED models fail
// with ErrInvalidStateTransition.
func (r *Repository) DeleteLogicalModelLifecycle(ctx context.Context, orgID *string, modelID string, expectedVersion int64) (*LogicalModel, error) {
	if strings.TrimSpace(modelID) == "" || expectedVersion < 1 {
		return nil, fmt.Errorf("%w: model_id and expected_version >= 1 are required", port.ErrInvalidInput)
	}
	now := r.nowMs()
	if err := r.withModelScopeTx(ctx, orgID, func(tx *sql.Tx) error {
		cur, err := r.getLogicalModelTx(ctx, tx, orgID, modelID)
		if err != nil {
			return err
		}
		if cur.Version != expectedVersion {
			return fmt.Errorf("%w: logical_model %q version=%d expected=%d", port.ErrVersionConflict, modelID, cur.Version, expectedVersion)
		}
		if cur.State == ModelStateDeleted {
			return fmt.Errorf("%w: logical model in state %s", ErrTombstonedResource, cur.State)
		}
		deps, derr := r.modelDependentsTx(ctx, tx, modelID)
		if derr != nil {
			return derr
		}
		if len(deps.RouteIDs) > 0 || len(deps.DeploymentIDs) > 0 {
			return fmt.Errorf("%w: logical_model %q is referenced by deployments %v and routes %v", port.ErrResourceInUse, modelID, deps.DeploymentIDs, deps.RouteSlugs)
		}
		if cur.State != ModelStateRetired {
			return fmt.Errorf("%w: cannot delete logical model in state %s (retire first)", ErrInvalidStateTransition, cur.State)
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE logical_models SET state = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ? AND version = ?`),
			ModelStateDeleted, now, modelID, expectedVersion)
		if err != nil {
			return mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, orgID, "logical_model", modelID, port.MutationDelete, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, orgID, "logical_model.deleted", "logical_model", modelID, map[string]any{
			"from": cur.State, "to": ModelStateDeleted, "soft_tombstone": true,
		}, now)
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	return r.GetLogicalModel(ctx, orgID, modelID)
}

// OrgLicensePolicy is the monotonic org-level weights-license policy
// (FEAT-023): domicile from the owning enterprise (or the org policy
// document), allowed license classes, and optional per-environment
// narrowing. Child scopes may only narrow (BRULE-029); the catalog
// gate consumes the org document only.
type OrgLicensePolicy struct {
	DomicileJurisdiction      string
	AllowedLicenseClasses     []string
	EnvAllowedLicenseClasses  map[string][]string
}

type orgLicensePolicyJSON struct {
	DomicileJurisdiction     string              `json:"domicile_jurisdiction"`
	AllowedLicenseClasses    []string            `json:"allowed_license_classes"`
	EnvAllowedLicenseClasses map[string][]string `json:"env_allowed_license_classes"`
}

// LicenseVerdict is the outcome of EvaluateLicenseGate. Reason is a
// stable machine code: allowed, waiver_active, domicile_restricted,
// or license_class_not_allowed.
type LicenseVerdict struct {
	Allowed   bool
	Reason    string
	WaiverRef string
	ExpiresAtMs *int64
}

// LicenseWaiver is a JCS-shaped legal waiver row persisted as a
// LICENSE_COMPLIANCE policy (see GrantLicenseWaiver).
type LicenseWaiver struct {
	Ref        string
	ModelID    string
	OrgID      string
	ExpiresAtMs int64
	GrantedBy  string
}

// EvaluateLicenseGate applies FEAT-023 fail-closed semantics:
// an active waiver allows; domicile intersection denies; a license
// class outside the effective allowed set (env narrowing intersected
// with the org set) denies. An empty allowed set means no class
// restriction beyond domicile.
func EvaluateLicenseGate(policy OrgLicensePolicy, env string, model *LogicalModel, waiver *LicenseWaiver, nowMs int64) LicenseVerdict {
	if waiver != nil && waiver.ExpiresAtMs > nowMs {
		return LicenseVerdict{Allowed: true, Reason: "waiver_active", WaiverRef: waiver.Ref, ExpiresAtMs: &waiver.ExpiresAtMs}
	}
	domicile := strings.ToUpper(strings.TrimSpace(policy.DomicileJurisdiction))
	if domicile != "" {
		for _, restricted := range normalizeJurisdictions(model.RestrictedJurisdictions) {
			if restricted == domicile {
				return LicenseVerdict{Allowed: false, Reason: "domicile_restricted"}
			}
		}
	}
	allowed := policy.AllowedLicenseClasses
	if env != "" && policy.EnvAllowedLicenseClasses != nil {
		if envAllowed, ok := policy.EnvAllowedLicenseClasses[env]; ok {
			allowed = intersectClasses(allowed, envAllowed)
			// SA LOW-2 (BRULE-029 monotonic narrowing): an env entry
			// present with an empty effective set denies for that
			// env; it must not widen to unrestricted.
			if len(allowed) == 0 {
				return LicenseVerdict{Allowed: false, Reason: "license_class_not_allowed"}
			}
		}
	}
	if len(allowed) > 0 {
		class := model.LicenseClass
		if class == "" {
			class = LicenseClassProprietaryCommercial
		}
		permitted := false
		for _, c := range allowed {
			if strings.EqualFold(strings.TrimSpace(c), class) {
				permitted = true
				break
			}
		}
		if !permitted {
			return LicenseVerdict{Allowed: false, Reason: "license_class_not_allowed"}
		}
	}
	return LicenseVerdict{Allowed: true, Reason: "allowed"}
}

func intersectClasses(orgAllowed, envAllowed []string) []string {
	if len(orgAllowed) == 0 {
		return envAllowed
	}
	envSet := map[string]struct{}{}
	for _, c := range envAllowed {
		envSet[strings.ToUpper(strings.TrimSpace(c))] = struct{}{}
	}
	out := []string{}
	for _, c := range orgAllowed {
		if _, ok := envSet[strings.ToUpper(strings.TrimSpace(c))]; ok {
			out = append(out, c)
		}
	}
	return out
}

// loadOrgLicensePolicyTx reads the org license policy document and
// the owning enterprise domicile inside an org-scoped transaction.
// Malformed policy JSON fails closed.
func (r *Repository) loadOrgLicensePolicyTx(ctx context.Context, tx dbQuerier, orgID string) (OrgLicensePolicy, error) {
	var policyJSON string
	var enterpriseID sql.NullString
	if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
		SELECT COALESCE(license_policy_json, '{}'), enterprise_id
		FROM organizations WHERE id = ?`), orgID).Scan(&policyJSON, &enterpriseID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OrgLicensePolicy{}, fmt.Errorf("%w: organization %q", port.ErrNotFound, orgID)
		}
		return OrgLicensePolicy{}, mapDBError(err)
	}
	var doc orgLicensePolicyJSON
	if trimmed := strings.TrimSpace(policyJSON); trimmed != "" && trimmed != "{}" {
		if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
			return OrgLicensePolicy{}, fmt.Errorf("%w: corrupt license_policy_json: %v", port.ErrInvalidInput, err)
		}
	}
	policy := OrgLicensePolicy{
		DomicileJurisdiction:     strings.ToUpper(strings.TrimSpace(doc.DomicileJurisdiction)),
		AllowedLicenseClasses:    doc.AllowedLicenseClasses,
		EnvAllowedLicenseClasses: doc.EnvAllowedLicenseClasses,
	}
	if policy.DomicileJurisdiction == "" && enterpriseID.Valid && strings.TrimSpace(enterpriseID.String) != "" {
		var domicile sql.NullString
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT domicile_jurisdiction FROM enterprises WHERE id = ?`), enterpriseID.String).Scan(&domicile); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return OrgLicensePolicy{}, fmt.Errorf("%w: enterprise %q", port.ErrNotFound, enterpriseID.String)
			}
			return OrgLicensePolicy{}, mapDBError(err)
		}
		if domicile.Valid {
			policy.DomicileJurisdiction = strings.ToUpper(strings.TrimSpace(domicile.String))
		}
	}
	for _, c := range policy.AllowedLicenseClasses {
		if !isValidLicenseClass(strings.ToUpper(strings.TrimSpace(c))) {
			return OrgLicensePolicy{}, fmt.Errorf("%w: license_policy_json allowed_license_classes contains invalid class %q", port.ErrInvalidInput, c)
		}
	}
	return policy, nil
}

// LoadOrgLicensePolicy reads the org license policy in a read
// transaction (used by handlers to render gate verdicts).
func (r *Repository) LoadOrgLicensePolicy(ctx context.Context, orgID string) (OrgLicensePolicy, error) {
	if strings.TrimSpace(orgID) == "" {
		return OrgLicensePolicy{}, fmt.Errorf("%w: org_id is required", port.ErrInvalidInput)
	}
	var policy OrgLicensePolicy
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		p, lerr := r.loadOrgLicensePolicyTx(ctx, q, orgID)
		if lerr != nil {
			return lerr
		}
		policy = p
		return nil
	})
	if err != nil {
		return OrgLicensePolicy{}, err
	}
	return policy, nil
}

type licenseWaiverRulesJSON struct {
	LicenseWaiverRef string `json:"license_waiver_ref"`
	ExpiresAtMs      int64  `json:"expires_at_ms"`
	GrantedBy        string `json:"granted_by"`
	ModelID          string `json:"model_id"`
}

// GrantLicenseWaiver records a legal waiver for one logical model as
// a LICENSE_COMPLIANCE policy row (scope ORG, scope_id = model). The
// handler enforces ORG_OWNER / SECURITY_REVIEWER eligibility
// (BR-023-01/02); the catalog records actor attribution and audit.
func (r *Repository) GrantLicenseWaiver(ctx context.Context, orgID, modelID, ref string, expiresAtMs int64, actorID string) (*LicenseWaiver, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(modelID) == "" || strings.TrimSpace(ref) == "" {
		return nil, fmt.Errorf("%w: org_id, model_id, and license_waiver_ref are required", port.ErrInvalidInput)
	}
	now := r.nowMs()
	if expiresAtMs <= now {
		return nil, fmt.Errorf("%w: license waiver expires_at_ms must be in the future", port.ErrInvalidInput)
	}
	policyID, err := idgen.New(idgen.PrefixPolicy)
	if err != nil {
		return nil, err
	}
	rules, err := json.Marshal(licenseWaiverRulesJSON{
		LicenseWaiverRef: strings.TrimSpace(ref),
		ExpiresAtMs:      expiresAtMs,
		GrantedBy:        strings.TrimSpace(actorID),
		ModelID:          modelID,
	})
	if err != nil {
		return nil, err
	}
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := r.getLogicalModelTx(ctx, tx, &orgID, modelID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			INSERT INTO policies (
				id, org_id, scope_type, scope_id, policy_type,
				failure_mode, rules_json, expression_ast_jcs, enabled, version, created_at_ms, updated_at_ms
			) VALUES (?, ?, 'ORG', ?, 'LICENSE_COMPLIANCE', 'FAIL_CLOSED', ?, '{}', ?, 1, ?, ?)`),
			policyID, orgID, modelID, string(rules), port.BoolVal(r.dialect, true), now, now); err != nil {
			return mapWriteDBError(err)
		}
		if err := r.appendChangelogTx(ctx, tx, &orgID, "policy", policyID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, &orgID, "model.license_waiver_granted", "logical_model", modelID, map[string]any{
			"license_waiver_ref": strings.TrimSpace(ref),
			"expires_at_ms":      expiresAtMs,
			"policy_id":          policyID,
		}, now)
	}); err != nil {
		return nil, err
	}
	return &LicenseWaiver{Ref: strings.TrimSpace(ref), ModelID: modelID, OrgID: orgID, ExpiresAtMs: expiresAtMs, GrantedBy: strings.TrimSpace(actorID)}, nil
}

// activeLicenseWaiverTx returns the latest unexpired waiver for a
// model in scope, or nil. Expired waivers are ignored (the resolver
// re-prunes immediately at expiry; AC-023-03).
func (r *Repository) activeLicenseWaiverTx(ctx context.Context, tx dbQuerier, orgID, modelID string, nowMs int64) (*LicenseWaiver, error) {
	rows, err := tx.QueryContext(ctx, port.Rebind(r.dialect, `
		SELECT rules_json, created_at_ms FROM policies
		WHERE org_id = ? AND scope_type = 'ORG' AND scope_id = ? AND policy_type = 'LICENSE_COMPLIANCE' AND enabled = ?
		ORDER BY created_at_ms DESC, id DESC`), orgID, modelID, port.BoolVal(r.dialect, true))
	if err != nil {
		return nil, mapDBError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var rulesJSON string
		var createdMs int64
		if err := rows.Scan(&rulesJSON, &createdMs); err != nil {
			return nil, mapDBError(err)
		}
		var rules licenseWaiverRulesJSON
		if err := json.Unmarshal([]byte(rulesJSON), &rules); err != nil {
			return nil, fmt.Errorf("%w: corrupt LICENSE_COMPLIANCE waiver rules_json: %v", port.ErrInvalidInput, err)
		}
		if rules.ExpiresAtMs > nowMs {
			return &LicenseWaiver{Ref: rules.LicenseWaiverRef, ModelID: modelID, OrgID: orgID, ExpiresAtMs: rules.ExpiresAtMs, GrantedBy: rules.GrantedBy}, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError(err)
	}
	return nil, nil
}

// ActiveLicenseWaiver returns the active waiver for a model, if any.
func (r *Repository) ActiveLicenseWaiver(ctx context.Context, orgID, modelID string) (*LicenseWaiver, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(modelID) == "" {
		return nil, fmt.Errorf("%w: org_id and model_id are required", port.ErrInvalidInput)
	}
	var waiver *LicenseWaiver
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		w, werr := r.activeLicenseWaiverTx(ctx, q, orgID, modelID, r.nowMs())
		if werr != nil {
			return werr
		}
		waiver = w
		return nil
	})
	if err != nil {
		return nil, err
	}
	return waiver, nil
}

// evaluateLicenseGateTx loads policy + waiver and evaluates the gate
// for one model inside a transaction. Denial wraps
// ErrModelLicenseDenied.
func (r *Repository) evaluateLicenseGateTx(ctx context.Context, tx *sql.Tx, orgID, env string, model *LogicalModel) (LicenseVerdict, error) {
	policy, err := r.loadOrgLicensePolicyTx(ctx, tx, orgID)
	if err != nil {
		return LicenseVerdict{}, err
	}
	waiver, err := r.activeLicenseWaiverTx(ctx, tx, orgID, model.ID, r.nowMs())
	if err != nil {
		return LicenseVerdict{}, err
	}
	verdict := EvaluateLicenseGate(policy, env, model, waiver, r.nowMs())
	if !verdict.Allowed {
		return verdict, fmt.Errorf("%w: logical_model %q (%s)", ErrModelLicenseDenied, model.ID, verdict.Reason)
	}
	return verdict, nil
}

// IsCloudRelayUpstreamName reports whether an upstream model name
// denotes a remote cloud relay: Ollama-style ":cloud" suffixes and
// Bedrock-style "global.*" inference-profile prefixes (BR-019-02 /
// AC-019-03).
func IsCloudRelayUpstreamName(upstreamName string) bool {
	name := strings.ToLower(strings.TrimSpace(upstreamName))
	if strings.HasSuffix(name, ":cloud") {
		return true
	}
	if strings.HasPrefix(name, "global.") || strings.Contains(name, "/global.") {
		return true
	}
	return false
}

// IsResidencyBlocked reports whether onboarding the upstream model
// violates the connection residency posture (ON_PREM connections may
// not relay to remote cloud models).
func IsResidencyBlocked(connectionDataRegion, upstreamName string) bool {
	if strings.EqualFold(strings.TrimSpace(connectionDataRegion), "ON_PREM") {
		return IsCloudRelayUpstreamName(upstreamName)
	}
	return false
}

// DiscoveredModel is one persisted BlindBroker entitlement row plus
// its catalog-match verdict (FEAT-019).
type DiscoveredModel struct {
	UpstreamName       string
	DeploymentID       string
	LogicalModelID     string
	MatchedSlug        string
	MatchConfidencePct int
	Entitled           bool
	ResidencyBlocked   bool
	LicenseAllowed     bool
	LicenseReason      string
	State              string
	LifecycleState     string
}

// PersistDiscoveredModels records BlindBroker-detected upstream
// model IDs as callable entitlements for one connection (BR-019-01):
// exact slug matches against the global reference catalog reuse that
// model at 100% confidence; unmatched names create org-scoped
// DISCOVERED placeholder models at 0% confidence. Deployments are
// persisted in DISCOVERED state with ACCOUNT_ENTITLED scope,
// strictly separate from REFERENCE_CATALOG rows. Re-discovery is
// idempotent per (connection, upstream name). The whole batch
// persists in one transaction.
func (r *Repository) PersistDiscoveredModels(ctx context.Context, orgID, connectionID string, upstreamNames []string) ([]DiscoveredModel, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(connectionID) == "" {
		return nil, fmt.Errorf("%w: org_id and connection_id are required", port.ErrInvalidInput)
	}
	seen := map[string]struct{}{}
	names := []string{}
	for _, raw := range upstreamNames {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) > 1000 {
		return nil, fmt.Errorf("%w: discovery returned %d models, exceeding the 1000-model persist bound", port.ErrInvalidInput, len(names))
	}
	conn, err := r.GetProviderConnection(ctx, orgID, connectionID)
	if err != nil {
		return nil, err
	}
	out := []DiscoveredModel{}
	now := r.nowMs()
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		policy, err := r.loadOrgLicensePolicyTx(ctx, tx, orgID)
		if err != nil {
			return err
		}
		for _, name := range names {
			row, perr := r.persistDiscoveredOneTx(ctx, tx, orgID, conn, name, policy, now)
			if perr != nil {
				return perr
			}
			out = append(out, *row)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repository) persistDiscoveredOneTx(ctx context.Context, tx *sql.Tx, orgID string, conn *ProviderConnection, upstreamName string, policy OrgLicensePolicy, now int64) (*DiscoveredModel, error) {
	// Existing deployment for this connection+upstream wins (idempotent
	// re-discovery), whatever its lifecycle state.
	var existingID, existingModelID string
	err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
		SELECT id, logical_model_id FROM model_deployments
		WHERE org_id = ? AND connection_id = ? AND upstream_model_name = ?
		ORDER BY created_at_ms ASC, id ASC LIMIT 1`), orgID, conn.ID, upstreamName).Scan(&existingID, &existingModelID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, mapDBError(err)
	}
	residencyBlocked := IsResidencyBlocked(conn.DataRegion, upstreamName)
	if err == nil {
		depl, gerr := r.getDeploymentTx(ctx, tx, orgID, existingID)
		if gerr != nil {
			return nil, gerr
		}
		model, gerr := r.getLogicalModelTx(ctx, tx, &orgID, existingModelID)
		if gerr != nil {
			return nil, gerr
		}
		verdict := EvaluateLicenseGate(policy, "", model, nil, now)
		confidence := 0
		matched := ""
		if model.OrgID == nil {
			confidence = 100
			matched = model.CanonicalSlug
		}
		return &DiscoveredModel{
			UpstreamName: upstreamName, DeploymentID: depl.ID, LogicalModelID: model.ID,
			MatchedSlug: matched, MatchConfidencePct: confidence,
			Entitled: depl.AvailabilityScope == AvailabilityAccountEntitled,
			ResidencyBlocked: residencyBlocked,
			LicenseAllowed: verdict.Allowed, LicenseReason: verdict.Reason,
			State: depl.State, LifecycleState: depl.LifecycleState,
		}, nil
	}

	// Catalog match: exact slug against the global reference catalog.
	var model *LogicalModel
	matchConfidence := 0
	matchedSlug := ""
	globalModel, gerr := scanLogicalModelRow(tx.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT `+logicalModelSelectCols+` FROM logical_models WHERE org_id IS NULL AND canonical_slug = ?`),
		upstreamName))
	if gerr != nil && !errors.Is(gerr, sql.ErrNoRows) {
		return nil, mapDBError(gerr)
	}
	if gerr == nil {
		model = globalModel
		matchConfidence = 100
		matchedSlug = globalModel.CanonicalSlug
	} else {
		// Org-scoped existing slug match reuses the model at 50%
		// confidence (operator confirming the upstream binding).
		orgModel, oerr := scanLogicalModelRow(tx.QueryRowContext(ctx, port.Rebind(r.dialect,
			`SELECT `+logicalModelSelectCols+` FROM logical_models WHERE org_id = ? AND canonical_slug = ?`),
			orgID, upstreamName))
		if oerr != nil && !errors.Is(oerr, sql.ErrNoRows) {
			return nil, mapDBError(oerr)
		}
		if oerr == nil {
			model = orgModel
			matchConfidence = 50
			matchedSlug = orgModel.CanonicalSlug
		}
	}
	if model == nil {
		placeholderID, idErr := idgen.New(idgen.PrefixLogicalModel)
		if idErr != nil {
			return nil, idErr
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			INSERT INTO logical_models (
				id, org_id, canonical_slug, display_name, modality_kind, context_window,
				max_output_tokens, base_capabilities_json, state, license_class,
				restricted_jurisdictions_json, output_distillation_prohibited,
				version, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, 'CHAT', 1, 0, '{}', ?, ?, '[]', ?, 1, ?, ?)`),
			placeholderID, orgID, upstreamName, upstreamName, ModelStateDiscovered,
			LicenseClassProprietaryCommercial, port.BoolVal(r.dialect, false), now, now); err != nil {
			return nil, mapWriteDBError(err)
		}
		created, gerr := r.getLogicalModelTx(ctx, tx, &orgID, placeholderID)
		if gerr != nil {
			return nil, gerr
		}
		model = created
	}
	deploymentID, idErr := idgen.New(idgen.PrefixDeployment)
	if idErr != nil {
		return nil, idErr
	}
	pricingJSON := "{}"
	if conn.BillingMode == BillingModeSelfHostedInfra {
		zeroPricing, merr := json.Marshal(snapshot.PricingNanoUSD{SelfHostedZeroRate: true})
		if merr != nil {
			return nil, merr
		}
		pricingJSON = string(zeroPricing)
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
		INSERT INTO model_deployments (
			id, org_id, connection_id, logical_model_id, upstream_model_name,
			capability_overrides_json, assurance_level, availability_scope,
			pricing_nano_usd_json, state, lifecycle_state,
			connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms,
			version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, '{}', ?, ?, ?, ?, ?, 5000, 30000, 15000, 1, ?, ?)`),
		deploymentID, orgID, conn.ID, model.ID, upstreamName,
		AssuranceDeclared, AvailabilityAccountEntitled, pricingJSON,
		DeployStateDiscovered, ModelStateDiscovered, now, now); err != nil {
		return nil, mapWriteDBError(err)
	}
	verdict := EvaluateLicenseGate(policy, "", model, nil, now)
	return &DiscoveredModel{
		UpstreamName: upstreamName, DeploymentID: deploymentID, LogicalModelID: model.ID,
		MatchedSlug: matchedSlug, MatchConfidencePct: matchConfidence,
		Entitled: true, ResidencyBlocked: residencyBlocked,
		LicenseAllowed: verdict.Allowed, LicenseReason: verdict.Reason,
		State: DeployStateDiscovered, LifecycleState: ModelStateDiscovered,
	}, nil
}

// ListDiscoveredModels returns persisted DISCOVERED entitlements for
// one connection with per-row verdicts (entitlement, catalog match,
// residency, license). Models present only in the reference catalog
// have no row here; the console renders them as not entitled.
func (r *Repository) ListDiscoveredModels(ctx context.Context, orgID, connectionID string) ([]DiscoveredModel, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(connectionID) == "" {
		return nil, fmt.Errorf("%w: org_id and connection_id are required", port.ErrInvalidInput)
	}
	conn, err := r.GetProviderConnection(ctx, orgID, connectionID)
	if err != nil {
		return nil, err
	}
	out := []DiscoveredModel{}
	now := r.nowMs()
	err = r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		tx := q
		policy, err := r.loadOrgLicensePolicyTx(ctx, tx, orgID)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, port.Rebind(r.dialect, `
			SELECT `+modelDeploymentSelectCols+`
			FROM model_deployments
			WHERE org_id = ? AND connection_id = ?
			ORDER BY upstream_model_name ASC, id ASC`), orgID, connectionID)
		if err != nil {
			return mapDBError(err)
		}
		depls := []*ModelDeployment{}
		for rows.Next() {
			depl, serr := scanModelDeploymentRow(rows)
			if serr != nil {
				_ = rows.Close()
				return serr
			}
			depls = append(depls, depl)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return mapDBError(err)
		}
		_ = rows.Close()
		for _, depl := range depls {
			model, gerr := r.getLogicalModelTx(ctx, tx, &orgID, depl.LogicalModelID)
			if gerr != nil {
				return gerr
			}
			verdict := EvaluateLicenseGate(policy, "", model, nil, now)
			confidence := 0
			matched := ""
			if model.OrgID == nil {
				confidence = 100
				matched = model.CanonicalSlug
			}
			out = append(out, DiscoveredModel{
				UpstreamName: depl.UpstreamModelName, DeploymentID: depl.ID, LogicalModelID: model.ID,
				MatchedSlug: matched, MatchConfidencePct: confidence,
				Entitled: depl.AvailabilityScope == AvailabilityAccountEntitled,
				ResidencyBlocked: IsResidencyBlocked(conn.DataRegion, depl.UpstreamModelName),
				LicenseAllowed: verdict.Allowed, LicenseReason: verdict.Reason,
				State: depl.State, LifecycleState: depl.LifecycleState,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

const modelDeploymentSelectCols = `id, org_id, connection_id, logical_model_id, upstream_model_name,
	       native_dialect, capability_overrides_json, assurance_level,
	       pricing_nano_usd_json, state, lifecycle_state, availability_scope, cooldown_until_ms,
	       connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms,
	       version, created_at_ms, updated_at_ms`

// scanModelDeploymentRow scans one row in modelDeploymentSelectCols
// order (the trailing columns of modelDeploymentSelectSQL).
func scanModelDeploymentRow(row interface{ Scan(dest ...any) error }) (*ModelDeployment, error) {
	var (
		out           ModelDeployment
		nativeDialect sql.NullString
		capsJSON      string
		pricingJSON   string
		cooldown      sql.NullInt64
	)
	if err := row.Scan(
		&out.ID, &out.OrgID, &out.ConnectionID, &out.LogicalModelID, &out.UpstreamModelName,
		&nativeDialect, &capsJSON, &out.AssuranceLevel,
		&pricingJSON, &out.State, &out.LifecycleState, &out.AvailabilityScope, &cooldown,
		&out.ConnectTimeoutMs, &out.FirstByteTimeoutMs, &out.IdleChunkTimeoutMs,
		&out.Version, &out.CreatedAtMs, &out.UpdatedAtMs,
	); err != nil {
		return nil, mapDBError(err)
	}
	if nativeDialect.Valid {
		v := nativeDialect.String
		out.NativeDialect = &v
	}
	if cooldown.Valid {
		v := cooldown.Int64
		out.CooldownUntilMs = &v
	}
	caps, err := decodeStringMapStrict(capsJSON, "capability_overrides_json")
	if err != nil {
		return nil, err
	}
	out.CapabilityOverrides = caps
	pricing, err := decodePricingNanoUSDStrict(pricingJSON)
	if err != nil {
		return nil, err
	}
	out.Pricing = pricing
	return &out, nil
}

// BulkOnboardItem selects one discovered entitlement for activation.
// DeploymentID or UpstreamModelName identifies the row;
// ConfirmRate acknowledges a sub-100% catalog match (BR-019-02);
// LogicalModelID optionally confirms the base model for custom
// upstream names (AC-019-02, BRULE-007); Pricing, when set, replaces
// the deployment rate card in the same transaction.
type BulkOnboardItem struct {
	DeploymentID     string
	UpstreamModelName string
	ConfirmRate      bool
	LogicalModelID   string
	Pricing          *snapshot.PricingNanoUSD
}

// BulkOnboardParams configures BulkOnboard.
type BulkOnboardParams struct {
	OrgID        string
	ConnectionID string
	Env          string
	Items        []BulkOnboardItem
}

// BulkOnboard activates discovered entitlements in ONE transaction
// (AC-019-01): every item is validated (entitlement, residency,
// license, rate confirmation, model state) and flipped to
// ACTIVE_HEALTHY / ACTIVE, or the whole batch rolls back. Already
// active items are returned unchanged (idempotent re-onboarding).
func (r *Repository) BulkOnboard(ctx context.Context, params BulkOnboardParams) ([]*ModelDeployment, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.ConnectionID) == "" || len(params.Items) == 0 {
		return nil, fmt.Errorf("%w: org_id, connection_id, and at least one item are required", port.ErrInvalidInput)
	}
	conn, err := r.GetProviderConnection(ctx, params.OrgID, params.ConnectionID)
	if err != nil {
		return nil, err
	}
	now := r.nowMs()
	out := []*ModelDeployment{}
	if err := r.withOrgTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		for _, item := range params.Items {
			depl, err := r.bulkOnboardOneTx(ctx, tx, params, conn, item, now)
			if err != nil {
				return err
			}
			out = append(out, depl)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	// Re-read committed rows for accurate versions.
	for i, depl := range out {
		fresh, err := r.GetModelDeployment(ctx, params.OrgID, depl.ID)
		if err != nil {
			return nil, err
		}
		out[i] = fresh
	}
	return out, nil
}

func (r *Repository) bulkOnboardOneTx(ctx context.Context, tx *sql.Tx, params BulkOnboardParams, conn *ProviderConnection, item BulkOnboardItem, now int64) (*ModelDeployment, error) {
	var depl *ModelDeployment
	if strings.TrimSpace(item.DeploymentID) != "" {
		d, err := r.getDeploymentTx(ctx, tx, params.OrgID, item.DeploymentID)
		if err != nil {
			return nil, err
		}
		depl = d
	} else if strings.TrimSpace(item.UpstreamModelName) != "" {
		var id string
		err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT id FROM model_deployments
			WHERE org_id = ? AND connection_id = ? AND upstream_model_name = ?
			ORDER BY created_at_ms ASC, id ASC LIMIT 1`),
			params.OrgID, params.ConnectionID, item.UpstreamModelName).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: upstream model %q is not discovered on connection %q", ErrModelNotEntitled, item.UpstreamModelName, params.ConnectionID)
		}
		if err != nil {
			return nil, mapDBError(err)
		}
		d, err := r.getDeploymentTx(ctx, tx, params.OrgID, id)
		if err != nil {
			return nil, err
		}
		depl = d
	} else {
		return nil, fmt.Errorf("%w: each bulk-onboard item requires deployment_id or upstream_model_name", port.ErrInvalidInput)
	}
	if depl.ConnectionID != params.ConnectionID {
		return nil, fmt.Errorf("%w: deployment %q does not belong to connection %q", port.ErrInvalidInput, depl.ID, params.ConnectionID)
	}
	if depl.AvailabilityScope != AvailabilityAccountEntitled {
		return nil, fmt.Errorf("%w: deployment %q is not an account-entitled discovery row", ErrModelNotEntitled, depl.ID)
	}
	if IsResidencyBlocked(conn.DataRegion, depl.UpstreamModelName) {
		return nil, fmt.Errorf("%w: upstream model %q is a remote cloud relay and cannot onboard on ON_PREM connection %q", ErrResidencyViolation, depl.UpstreamModelName, params.ConnectionID)
	}
	// Idempotent: already-active rows pass through unchanged.
	if depl.LifecycleState == ModelStateActive && depl.State == DeployStateActiveHealthy && strings.TrimSpace(item.LogicalModelID) == "" {
		return depl, nil
	}
	model, err := r.getLogicalModelTx(ctx, tx, &params.OrgID, depl.LogicalModelID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(item.LogicalModelID) != "" && item.LogicalModelID != depl.LogicalModelID {
		// Operator confirmed the base model for a custom upstream
		// name (BRULE-007): rebind to the confirmed logical model.
		base, err := r.getLogicalModelTx(ctx, tx, &params.OrgID, item.LogicalModelID)
		if err != nil {
			return nil, err
		}
		model = base
	}
	switch model.State {
	case ModelStateDeprecated:
		return nil, fmt.Errorf("%w: logical_model %q is deprecated", ErrModelDeprecated, model.ID)
	case ModelStateRetired, ModelStateDeleted:
		return nil, fmt.Errorf("%w: logical_model %q is in state %s", ErrTombstonedResource, model.ID, model.State)
	case ModelStateDraining, ModelStateDisabled:
		return nil, fmt.Errorf("%w: cannot onboard deployment for logical model in state %s", ErrInvalidStateTransition, model.State)
	}
	if _, err := r.evaluateLicenseGateTx(ctx, tx, params.OrgID, params.Env, model); err != nil {
		return nil, err
	}
	// Sub-100% catalog matches require explicit rate confirmation or
	// an explicit base-model confirmation (BR-019-02 / BRULE-007).
	// Confidence is recomputed deterministically at onboard time:
	// global-catalog matches are 100% (no confirmation needed);
	// org-scoped matches require confirmation. Persist-time
	// provenance (50% for org-slug matches in PersistDiscoveredModels)
	// is display metadata, not the onboard gate.
	confidence := 0
	if model.OrgID == nil {
		confidence = 100
	}
	if confidence < 100 && !item.ConfirmRate && item.Pricing == nil && strings.TrimSpace(item.LogicalModelID) == "" {
		return nil, fmt.Errorf("%w: upstream model %q matched the catalog at %d%% confidence; confirm the rate or base model", ErrAmbiguousRateConfirmation, depl.UpstreamModelName, confidence)
	}
	if item.Pricing != nil && hasNegativePricingRates(*item.Pricing) {
		return nil, fmt.Errorf("%w: nano-USD pricing rates cannot be negative", port.ErrInvalidInput)
	}
	pricingJSON := ""
	if item.Pricing != nil {
		encoded, merr := json.Marshal(*item.Pricing)
		if merr != nil {
			return nil, merr
		}
		pricingJSON = string(encoded)
	}
	// Flip the logical model DISCOVERED -> ACTIVE when needed.
	if model.State == ModelStateDiscovered {
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE logical_models SET state = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ? AND version = ?`),
			ModelStateActive, now, model.ID, model.Version)
		if err != nil {
			return nil, mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return nil, port.ErrVersionConflict
		}
	}
	query := `
		UPDATE model_deployments SET state = ?, lifecycle_state = ?, logical_model_id = ?,
		       version = version + 1, updated_at_ms = ?`
	args := []any{DeployStateActiveHealthy, ModelStateActive, model.ID, now}
	if pricingJSON != "" {
		query += `, pricing_nano_usd_json = ?`
		args = append(args, pricingJSON)
	}
	query += ` WHERE org_id = ? AND id = ? AND version = ?`
	args = append(args, params.OrgID, depl.ID, depl.Version)
	res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, query), args...)
	if err != nil {
		return nil, mapWriteDBError(err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return nil, port.ErrVersionConflict
	}
	if err := r.appendChangelogTx(ctx, tx, &params.OrgID, "model_deployment", depl.ID, port.MutationUpsert, false, now); err != nil {
		return nil, err
	}
	if err := r.emitAuditTx(ctx, tx, &params.OrgID, "model_deployment.onboarded", "model_deployment", depl.ID, map[string]any{
		"connection_id":        params.ConnectionID,
		"upstream_model_name":  depl.UpstreamModelName,
		"match_confidence_pct": confidence,
		"logical_model_id":     model.ID,
	}, now); err != nil {
		return nil, err
	}
	depl.State = DeployStateActiveHealthy
	depl.LifecycleState = ModelStateActive
	depl.LogicalModelID = model.ID
	depl.Version++
	return depl, nil
}

// ModelDeprecation is one Sunset Radar row (FEAT-022): a model in a
// deprecation-bearing state or carrying a sunset timestamp, with its
// 90d/30d/7d/Past-EOL horizon bucket.
type ModelDeprecation struct {
	LogicalModelID       string
	CanonicalSlug        string
	State                string
	SunsetAtMs           *int64
	ReplacementModelSlug *string
	Horizon              string
}

// DeprecationHorizon buckets a sunset timestamp into the radar
// horizons 90d, 30d, 7d, or past_eol relative to now.
func DeprecationHorizon(sunsetAtMs int64, nowMs int64) string {
	remainingMs := sunsetAtMs - nowMs
	dayMs := int64(24 * 60 * 60 * 1000)
	switch {
	case remainingMs < 0:
		return "past_eol"
	case remainingMs <= 7*dayMs:
		return "7d"
	case remainingMs <= 30*dayMs:
		return "30d"
	case remainingMs <= 90*dayMs:
		return "90d"
	default:
		return "beyond_90d"
	}
}

// ListModelDeprecations returns the Sunset Radar for the org:
// org-scoped plus global models that are DEPRECATED/DRAINING or
// carry a sunset timestamp, ordered by sunset.
func (r *Repository) ListModelDeprecations(ctx context.Context, orgID string) ([]ModelDeprecation, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, fmt.Errorf("%w: org_id is required", port.ErrInvalidInput)
	}
	out := []ModelDeprecation{}
	now := r.nowMs()
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		rows, err := q.QueryContext(ctx, port.Rebind(r.dialect, `
			SELECT `+logicalModelSelectCols+` FROM logical_models
			WHERE (org_id = ? OR org_id IS NULL)
			  AND (state IN ('DEPRECATED', 'DRAINING') OR sunset_at_ms IS NOT NULL)
			ORDER BY sunset_at_ms ASC, canonical_slug ASC`), orgID)
		if err != nil {
			return mapDBError(err)
		}
		defer rows.Close()
		for rows.Next() {
			m, serr := scanLogicalModelRow(rows)
			if serr != nil {
				return mapDBError(serr)
			}
			row := ModelDeprecation{
				LogicalModelID: m.ID, CanonicalSlug: m.CanonicalSlug, State: m.State,
				SunsetAtMs: m.SunsetAtMs, ReplacementModelSlug: m.ReplacementModelSlug,
			}
			if m.SunsetAtMs != nil {
				row.Horizon = DeprecationHorizon(*m.SunsetAtMs, now)
			}
			out = append(out, row)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MigrationAdviceParams configures AdviseMigration.
type MigrationAdviceParams struct {
	OrgID             string
	ModelID           string
	CandidateModelID  string
	ConnectionID      string
	Env               string
	ShadowBudgetMicros *int64
	ShadowTrafficPct  *int
}

// MigrationAdvice is the capability-verified migration evaluation
// (FEAT-022 / INN-02). Blocking flags prevent silent 1-click
// cutover; advisory flags never mutate anything.
type MigrationAdvice struct {
	CurrentModelID     string
	CandidateModelID   string
	Blocking          bool
	Flags              []string
	InsufficientHistory bool
	CapabilityParityPct int
	MissingCapabilities []string
	ContextRegressionPct int
	PeakInputTokens    int64
	TraceCount30d      int64
	CurrentCostMicros30d   int64
	CandidateCostMicros30d *int64
	CostDeltaMicros30d     *int64
	UncertaintyNotice  string
	SunsetAtMs         *int64
	Horizon            string
	Shadow             *ShadowPlan
}

// ShadowPlan describes an optional budget-capped shadow canary.
// Execution (traffic mirroring with auto-halt at the cap) is the
// FEAT-092 runtime scope; this unit plans and validates it.
type ShadowPlan struct {
	TrafficPct     int
	BudgetCapMicros int64
}

const migrationUncertaintyNotice = "Metadata parity cannot prove prose equivalence: behavioral drift and output-length variance remain possible (BRULE-052). Validate with shadow traffic or cassette replay before full cutover."

// per1MRatesNano normalizes a deployment rate card to nano-USD per
// 1M tokens per dimension (input, output, cache-read, cache-write,
// reasoning), accepting either canonical per-token or per-1M units.
func per1MRatesNano(p snapshot.PricingNanoUSD) (input, output, cacheRead, cacheWrite, reasoning int64) {
	if p.IsCanonicalPerToken() {
		return p.InputTokenNanoUSD * 1000000, p.OutputTokenNanoUSD * 1000000,
			p.CacheReadTokenNanoUSD * 1000000, p.CacheWriteTokenNanoUSD * 1000000,
			p.ReasoningTokenNanoUSD * 1000000
	}
	return p.InputPer1MNanoUSD, p.OutputPer1MNanoUSD, p.CacheReadPer1MNanoUSD,
		p.CacheWritePer1MNanoUSD, p.ReasoningPer1MNanoUSD
}

// assuranceTierRank orders the canonical capability assurance
// tiers (DECLARED < TESTED < VERIFIED). Unknown stored values rank
// as DECLARED-equivalent so tier-aware parity never credits a
// candidate above the assurance the current model actually has.
func assuranceTierRank(tier string) int {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case AssuranceVerified:
		return 3
	case AssuranceTested:
		return 2
	default:
		return 1
	}
}

// AdviseMigration evaluates a successor candidate for a deprecated
// model against 30 days of zero-prompt settlement metadata
// (BR-022-01/02): capability parity, context-window fit, license,
// entitlement, and an exact micro-USD delta with the BRULE-052
// uncertainty notice. It never mutates state.
func (r *Repository) AdviseMigration(ctx context.Context, params MigrationAdviceParams) (*MigrationAdvice, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.ModelID) == "" || strings.TrimSpace(params.CandidateModelID) == "" {
		return nil, fmt.Errorf("%w: org_id, model_id, and candidate_model_id are required", port.ErrInvalidInput)
	}
	if params.ShadowTrafficPct != nil && (*params.ShadowTrafficPct < 1 || *params.ShadowTrafficPct > 100) {
		return nil, fmt.Errorf("%w: shadow traffic_pct must be between 1 and 100", port.ErrInvalidInput)
	}
	if params.ShadowBudgetMicros != nil && *params.ShadowBudgetMicros < 1 {
		return nil, fmt.Errorf("%w: shadow_budget_micros must be positive", port.ErrInvalidInput)
	}
	current, err := r.GetLogicalModel(ctx, &params.OrgID, params.ModelID)
	if err != nil {
		return nil, err
	}
	candidate, err := r.GetLogicalModel(ctx, &params.OrgID, params.CandidateModelID)
	if err != nil {
		return nil, err
	}
	now := r.nowMs()
	advice := &MigrationAdvice{
		CurrentModelID: current.ID, CandidateModelID: candidate.ID,
		Flags: []string{}, MissingCapabilities: []string{},
		UncertaintyNotice: migrationUncertaintyNotice,
		SunsetAtMs: current.SunsetAtMs,
	}
	if current.SunsetAtMs != nil {
		advice.Horizon = DeprecationHorizon(*current.SunsetAtMs, now)
	}
	// Capability parity over the current model's declared-exercised
	// capability set.
	exercised := []string{}
	for key := range current.BaseCapabilities {
		exercised = append(exercised, key)
	}
	covered := 0
	for _, key := range exercised {
		candTier, ok := candidate.BaseCapabilities[key]
		if ok && assuranceTierRank(candTier) >= assuranceTierRank(current.BaseCapabilities[key]) {
			covered++
		} else {
			advice.MissingCapabilities = append(advice.MissingCapabilities, key)
		}
	}
	if len(exercised) == 0 {
		advice.CapabilityParityPct = 100
	} else {
		advice.CapabilityParityPct = covered * 100 / len(exercised)
	}
	if len(advice.MissingCapabilities) > 0 {
		advice.Flags = append(advice.Flags, "CAPABILITY_GAP")
		advice.Blocking = true
	}

	var candidateDeployment *ModelDeployment
	err = r.withOrgReadTx(ctx, params.OrgID, func(q dbQuerier) error {
		tx := q
		// License gate for the candidate (BR-022-01 residency/license).
		policy, err := r.loadOrgLicensePolicyTx(ctx, tx, params.OrgID)
		if err != nil {
			return err
		}
		waiver, err := r.activeLicenseWaiverTx(ctx, tx, params.OrgID, candidate.ID, now)
		if err != nil {
			return err
		}
		if verdict := EvaluateLicenseGate(policy, params.Env, candidate, waiver, now); !verdict.Allowed {
			advice.Flags = append(advice.Flags, "LICENSE_DENIED")
			advice.Blocking = true
		}
		// Candidate deployment: prefer the bound connection, else any
		// active entitlement in the org.
		query := `SELECT ` + modelDeploymentSelectCols + `
			FROM model_deployments
			WHERE org_id = ? AND logical_model_id = ? AND lifecycle_state NOT IN ('RETIRED', 'DELETED')`
		args := []any{params.OrgID, candidate.ID}
		if strings.TrimSpace(params.ConnectionID) != "" {
			query += ` AND connection_id = ?`
			args = append(args, params.ConnectionID)
		}
		query += ` ORDER BY CASE WHEN state = 'ACTIVE_HEALTHY' THEN 0 ELSE 1 END, created_at_ms ASC LIMIT 1`
		row := tx.QueryRowContext(ctx, port.Rebind(r.dialect, query), args...)
		depl, serr := scanModelDeploymentRow(row)
		if serr != nil && !errors.Is(serr, sql.ErrNoRows) {
			return serr
		}
		if serr == nil {
			candidateDeployment = depl
		}
		if strings.TrimSpace(params.ConnectionID) != "" {
			entitled := 0
			if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
				SELECT COUNT(1) FROM model_deployments
				WHERE org_id = ? AND connection_id = ? AND logical_model_id = ?
				  AND availability_scope = 'ACCOUNT_ENTITLED'
				  AND lifecycle_state NOT IN ('RETIRED', 'DELETED')`),
				params.OrgID, params.ConnectionID, candidate.ID).Scan(&entitled); err != nil {
				return mapDBError(err)
			}
			if entitled == 0 {
				advice.Flags = append(advice.Flags, "REQUIRES_PROVIDER_ENTITLEMENT")
				advice.Blocking = true
			}
		}
		// 30-day settlement metadata for current-model deployments.
		windowStart := now - 30*24*60*60*1000
		var traceCount, peakInput, overContext, totalCost int64
		var inTok, outTok, cacheReadTok, cacheWriteTok, reasoningTok int64
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT COUNT(1), COALESCE(MAX(us.input_tokens), 0),
			       COALESCE(SUM(us.input_tokens), 0), COALESCE(SUM(us.output_tokens), 0),
			       COALESCE(SUM(us.cache_read_tokens), 0), COALESCE(SUM(us.cache_write_tokens), 0),
			       COALESCE(SUM(us.reasoning_tokens), 0), COALESCE(SUM(us.total_cost_micros), 0),
			       COALESCE(SUM(CASE WHEN us.input_tokens > ? THEN 1 ELSE 0 END), 0)
			FROM usage_settlements us
			JOIN model_deployments md ON md.org_id = us.org_id AND md.id = us.deployment_id
			WHERE us.org_id = ? AND md.logical_model_id = ? AND us.settled_at_ms >= ?`),
			candidate.ContextWindow, params.OrgID, current.ID, windowStart).Scan(
			&traceCount, &peakInput, &inTok, &outTok, &cacheReadTok, &cacheWriteTok, &reasoningTok, &totalCost, &overContext); err != nil {
			return mapDBError(err)
		}
		advice.TraceCount30d = traceCount
		advice.PeakInputTokens = peakInput
		advice.CurrentCostMicros30d = totalCost
		if traceCount == 0 {
			advice.InsufficientHistory = true
		} else if overContext > 0 {
			advice.ContextRegressionPct = int(overContext * 100 / traceCount)
			advice.Flags = append(advice.Flags, "CONTEXT_WINDOW_REGRESSION")
			advice.Blocking = true
		}
		if candidateDeployment != nil && traceCount > 0 {
			rIn, rOut, rCR, rCW, rRe := per1MRatesNano(candidateDeployment.Pricing)
			projectedNano := (inTok*rIn + outTok*rOut + cacheReadTok*rCR + cacheWriteTok*rCW + reasoningTok*rRe) / 1000000
			projectedMicros := projectedNano / 1000
			advice.CandidateCostMicros30d = &projectedMicros
			delta := projectedMicros - totalCost
			advice.CostDeltaMicros30d = &delta
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if params.ShadowBudgetMicros != nil {
		pct := 1
		if params.ShadowTrafficPct != nil {
			pct = *params.ShadowTrafficPct
		}
		advice.Shadow = &ShadowPlan{TrafficPct: pct, BudgetCapMicros: *params.ShadowBudgetMicros}
	}
	return advice, nil
}

// MigrationCutoverParams configures ApplyMigrationCutover.
type MigrationCutoverParams struct {
	OrgID                string
	RouteID              string
	ExpectedRouteVersion int64
	FromDeploymentID     string
	ToDeploymentID       string
	// FromModelID is the path (current) model the from-deployment
	// must belong to; CandidateModelID is the advised successor the
	// to-deployment must belong to. Both bind the cutover to the
	// exact pair AdviseMigration evaluated.
	FromModelID      string
	CandidateModelID string
	Env              string
}

// ApplyMigrationCutover swaps one route target under route-version
// CAS (BR-022-02 If-Match cutover). The candidate deployment must be
// ACTIVE_HEALTHY, account-entitled, and license-clear; blocking
// advisor conditions are re-checked by the caller via AdviseMigration
// before invoking this method. Inside the transaction the swap is
// bound to the advised pair (from-deployment belongs to the path
// model, to-deployment belongs to the candidate) and the route
// residency constraint (allowed_data_regions vs the candidate
// connection region) is re-enforced.
func (r *Repository) ApplyMigrationCutover(ctx context.Context, params MigrationCutoverParams) (int64, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.RouteID) == "" || params.ExpectedRouteVersion < 1 ||
		strings.TrimSpace(params.FromDeploymentID) == "" || strings.TrimSpace(params.ToDeploymentID) == "" ||
		strings.TrimSpace(params.FromModelID) == "" || strings.TrimSpace(params.CandidateModelID) == "" {
		return 0, fmt.Errorf("%w: org_id, route_id, expected_route_version >= 1, from_deployment_id, to_deployment_id, from_model_id, and candidate_model_id are required", port.ErrInvalidInput)
	}
	now := r.nowMs()
	if err := r.withOrgTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		var routeVersion int64
		var routeRegion sql.NullString
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT version, required_region FROM route_policies WHERE org_id = ? AND id = ?`),
			params.OrgID, params.RouteID).Scan(&routeVersion, &routeRegion); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: route %q", port.ErrNotFound, params.RouteID)
			}
			return mapDBError(err)
		}
		if routeVersion != params.ExpectedRouteVersion {
			return fmt.Errorf("%w: route %q version=%d expected=%d", port.ErrVersionConflict, params.RouteID, routeVersion, params.ExpectedRouteVersion)
		}
		toDepl, err := r.getDeploymentTx(ctx, tx, params.OrgID, params.ToDeploymentID)
		if err != nil {
			return err
		}
		// Bind the swap to the advised pair: capability parity was
		// evaluated for CandidateModelID against the path model, so
		// divergent deployment IDs must not bypass it.
		if toDepl.LogicalModelID != params.CandidateModelID {
			return fmt.Errorf("%w: to_deployment %q belongs to model %q, not advised candidate %q", ErrCandidateNotEntitled, toDepl.ID, toDepl.LogicalModelID, params.CandidateModelID)
		}
		fromDepl, err := r.getDeploymentTx(ctx, tx, params.OrgID, params.FromDeploymentID)
		if err != nil {
			return err
		}
		if fromDepl.LogicalModelID != params.FromModelID {
			return fmt.Errorf("%w: from_deployment %q belongs to model %q, not path model %q", port.ErrInvalidInput, fromDepl.ID, fromDepl.LogicalModelID, params.FromModelID)
		}
		// Residency: the candidate connection region must satisfy
		// the route's allowed_data_regions (mirror validateRouteUpsert).
		if routeRegion.Valid && strings.TrimSpace(routeRegion.String) != "" {
			var depRegion string
			if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
				SELECT pc.data_region FROM model_deployments md
				JOIN provider_connections pc ON pc.org_id = md.org_id AND pc.id = md.connection_id
				WHERE md.org_id = ? AND md.id = ?`),
				params.OrgID, toDepl.ID).Scan(&depRegion); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("%w: candidate deployment %q has no connection", port.ErrNotFound, toDepl.ID)
				}
				return mapDBError(err)
			}
			if depRegion != routeRegion.String {
				return fmt.Errorf("%w: candidate deployment %q region %s violates route allowed_data_regions %s", ErrResidencyViolation, toDepl.ID, depRegion, routeRegion.String)
			}
		}
		if toDepl.LifecycleState != ModelStateActive || toDepl.State != DeployStateActiveHealthy {
			return fmt.Errorf("%w: candidate deployment %q is not ACTIVE", ErrInvalidStateTransition, toDepl.ID)
		}
		if toDepl.AvailabilityScope != AvailabilityAccountEntitled {
			return fmt.Errorf("%w: candidate deployment %q is not account-entitled on its connection", ErrCandidateNotEntitled, toDepl.ID)
		}
		candidateModel, err := r.getLogicalModelTx(ctx, tx, &params.OrgID, toDepl.LogicalModelID)
		if err != nil {
			return err
		}
		if _, err := r.evaluateLicenseGateTx(ctx, tx, params.OrgID, params.Env, candidateModel); err != nil {
			return err
		}
		var priorityOrder, weight int64
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT priority_order, weight FROM route_targets
			WHERE org_id = ? AND route_id = ? AND deployment_id = ?`),
			params.OrgID, params.RouteID, params.FromDeploymentID).Scan(&priorityOrder, &weight); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: route %q does not target deployment %q", port.ErrNotFound, params.RouteID, params.FromDeploymentID)
			}
			return mapDBError(err)
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			DELETE FROM route_targets WHERE org_id = ? AND route_id = ? AND deployment_id = ?`),
			params.OrgID, params.RouteID, params.FromDeploymentID); err != nil {
			return mapWriteDBError(err)
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight)
			VALUES (?, ?, ?, ?, ?)`),
			params.OrgID, params.RouteID, params.ToDeploymentID, priorityOrder, weight); err != nil {
			return mapWriteDBError(err)
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE route_policies SET version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND version = ?`),
			now, params.OrgID, params.RouteID, params.ExpectedRouteVersion)
		if err != nil {
			return mapWriteDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, &params.OrgID, "route_policy", params.RouteID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, &params.OrgID, "route.migration_cutover", "route_policy", params.RouteID, map[string]any{
			"from_deployment_id": params.FromDeploymentID,
			"to_deployment_id":   params.ToDeploymentID,
		}, now)
	}); err != nil {
		return 0, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return 0, err
	}
	return params.ExpectedRouteVersion + 1, nil
}
