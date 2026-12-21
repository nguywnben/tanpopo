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

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0063 / FEAT-017+FEAT-020 rate-card v3 persistence over
// rate_card_versions + rate_card_tiers (created by TP-IMP-0051
// migrations; this unit owns the modeling semantics). Versions are
// immutable and forward-only (BR-017-02): edits mint successors and
// end-date predecessors; historical rows are never mutated except
// for effective_until_ms supersession windowing.

// Canonical rate-card error sentinels. Pricing-domain failures keep
// their pricing identities so HTTP mapping stays exact.
var (
	ErrInvalidRateCard = pricing.ErrInvalidRateCard
	// ErrRateCardNotFound wraps the tenant-scoped not-found barrier.
	ErrRateCardNotFound = fmt.Errorf("%w: rate_card_version", port.ErrNotFound)
	// ErrNoRateCardVersion means no version is effective for the
	// deployment at the evaluation instant.
	ErrNoRateCardVersion = errors.New("catalog: no effective rate card version")
)

// RateCardTierRow is one stored rate_card_tiers row.
type RateCardTierRow struct {
	ID               string
	UnitKind         pricing.UnitKind
	ServiceTier      pricing.ServiceTier
	RatePicos        fixedpoint.Uint128Pico
	Denominator      uint64
	MinContextTokens int64
	MaxContextTokens *int64
}

// ToPricing converts the row to the pure pricing tier.
func (r RateCardTierRow) ToPricing() pricing.RateTierV3 {
	return pricing.RateTierV3{
		UnitKind: r.UnitKind, ServiceTier: r.ServiceTier,
		RatePicos: r.RatePicos, Denominator: r.Denominator,
		MinContextTokens: r.MinContextTokens, MaxContextTokens: r.MaxContextTokens,
	}
}

// RateCardVersion is one stored rate_card_versions row with tiers.
type RateCardVersion struct {
	ID                   string
	OrgID                *string
	DeploymentID         *string
	LogicalModelID       *string
	VersionNum           int64
	PrecedenceLayer      int
	ZeroCostPosture      string
	ContractRefMemo      *string
	JCSDigest            string
	EffectiveFromMs      int64
	EffectiveUntilMs     *int64
	CreatedByPrincipalID *string
	CreatedAtMs          int64
	Tiers                []RateCardTierRow
}

// LayerName returns the frozen wire name of the precedence layer.
func (v *RateCardVersion) LayerName() string { return pricing.LayerName(v.PrecedenceLayer) }

// IsEffectiveAt reports whether the version window contains atMs
// (from inclusive, until exclusive).
func (v *RateCardVersion) IsEffectiveAt(atMs int64) bool {
	if atMs < v.EffectiveFromMs {
		return false
	}
	return v.EffectiveUntilMs == nil || atMs < *v.EffectiveUntilMs
}

// PricingTiers converts all tier rows to pricing-domain tiers.
func (v *RateCardVersion) PricingTiers() []pricing.RateTierV3 {
	out := make([]pricing.RateTierV3, len(v.Tiers))
	for i, t := range v.Tiers {
		out[i] = t.ToPricing()
	}
	return out
}

// CreateRateCardVersionParams configures CreateRateCardVersion.
// OrgID is carried by the explicit orgID argument ("" = global
// operator scope); CreatedByPrincipalID records the actor.
type CreateRateCardVersionParams struct {
	DeploymentID         *string
	LogicalModelID       *string
	PrecedenceLayer      int
	ZeroCostPosture      pricing.ZeroCostPosture
	ContractRefMemo      *string
	EffectiveFromMs      int64
	CreatedByPrincipalID *string
	Tiers                []pricing.RateTierV3
}

// UpdateRateCardOverrideParams configures a superseding edit.
type UpdateRateCardOverrideParams struct {
	Tiers           []pricing.RateTierV3
	ZeroCostPosture *pricing.ZeroCostPosture
	ContractRefMemo *string
	EffectiveFromMs int64
	// CreatedByPrincipalID records the acting principal on the
	// successor version (repudiation evidence, SA F6).
	CreatedByPrincipalID *string
}

// ListRateCardsFilter scopes ListRateCardVersions. Limit 0 means
// the default page size. After* implement keyset continuation over
// (effective_from_ms DESC, id DESC).
type ListRateCardsFilter struct {
	DeploymentID         string
	LogicalModelID       string
	PrecedenceLayer      int
	Limit                int
	AfterEffectiveFromMs int64
	AfterID              string
	// AllowedDeploymentIDs restricts rows for project-bound actors
	// (CR R2): nil means unrestricted; a non-nil slice (possibly
	// empty) limits to global org-NULL rows plus deployments in
	// the actor's projects.
	AllowedDeploymentIDs []string
}

// ResolvedRateCard is the effective version for a deployment with
// its quarantine-pin state.
type ResolvedRateCard struct {
	Version           *RateCardVersion
	Layer             int
	DeploymentID      string
	LogicalModelID    string
	QuarantinePending bool
}

// DriftAdvisory describes non-locked drift beneath a sticky
// override (BR-020-02): the would-be candidate version, its max
// matched-tier swing, and pack sunset drift.
type DriftAdvisory struct {
	CandidateVersionID       string
	CandidateLayer           int
	CandidateEffectiveFromMs int64
	MaxDeltaBps              int64
	SunsetDrift              bool
}

// LogicalModelRef is the minimal logical-model projection the
// rate-card domain resolves by slug.
type LogicalModelRef struct {
	ID            string
	OrgID         *string
	CanonicalSlug string
	SunsetAtMs    *int64
}

func nullAnyInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullAnyString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func strPtrAny(v any) *string {
	if v == nil {
		return nil
	}
	s := fmt.Sprint(v)
	return &s
}

// validateScope enforces the per-layer scope anchors (BRULE-006).
// Layer 3 is minted exclusively by pack import/promotion.
func validateCreateScope(p CreateRateCardVersionParams) error {
	switch p.PrecedenceLayer {
	case pricing.LayerStickyEnterpriseOverride, pricing.LayerLiveProviderDiscovery, pricing.LayerCustomAdminBaseline,
		pricing.LayerSignedModelPack:
	default:
		return fmt.Errorf("%w: precedence_layer must be 1..4", ErrInvalidRateCard)
	}
	if p.PrecedenceLayer == pricing.LayerSignedModelPack {
		return fmt.Errorf("%w: SIGNED_MODEL_PACK versions are minted by pack import or quarantine approval only", ErrInvalidRateCard)
	}
	if p.PrecedenceLayer == pricing.LayerStickyEnterpriseOverride {
		if p.DeploymentID == nil || strings.TrimSpace(*p.DeploymentID) == "" {
			return fmt.Errorf("%w: STICKY_ENTERPRISE_OVERRIDE requires deployment_id", ErrInvalidRateCard)
		}
		if p.ContractRefMemo == nil || strings.TrimSpace(*p.ContractRefMemo) == "" {
			return fmt.Errorf("%w: STICKY_ENTERPRISE_OVERRIDE requires contract_ref_memo", ErrInvalidRateCard)
		}
		if len(*p.ContractRefMemo) > 255 {
			return fmt.Errorf("%w: contract_ref_memo exceeds 255 characters", ErrInvalidRateCard)
		}
	}
	if p.PrecedenceLayer == pricing.LayerLiveProviderDiscovery &&
		(p.DeploymentID == nil || strings.TrimSpace(*p.DeploymentID) == "") {
		return fmt.Errorf("%w: LIVE_PROVIDER_DISCOVERY requires deployment_id", ErrInvalidRateCard)
	}
	if p.PrecedenceLayer == pricing.LayerCustomAdminBaseline &&
		(p.DeploymentID == nil || strings.TrimSpace(*p.DeploymentID) == "") &&
		(p.LogicalModelID == nil || strings.TrimSpace(*p.LogicalModelID) == "") {
		return fmt.Errorf("%w: CUSTOM_ADMIN_BASELINE requires deployment_id or logical_model_id", ErrInvalidRateCard)
	}
	posture := p.ZeroCostPosture
	if posture == "" {
		posture = pricing.PostureNone
	}
	return pricing.ValidateRateTiers(p.Tiers, posture)
}

func (r *Repository) writeTxForOrg(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	if strings.TrimSpace(orgID) != "" {
		return r.withOrgTx(ctx, orgID, fn)
	}
	return r.withOperatorTx(ctx, fn)
}

func (r *Repository) readTxForOrg(ctx context.Context, orgID string, fn func(q dbQuerier) error) error {
	if strings.TrimSpace(orgID) != "" {
		return r.withOrgReadTx(ctx, orgID, fn)
	}
	return r.withOperatorTx(ctx, func(tx *sql.Tx) error { return fn(tx) })
}

// nullEqFragment renders dialect-correct NULL-safe equality for a
// nullable scope column against a bound parameter.
func (r *Repository) nullEqFragment(col string) string {
	if r.dialect == port.DialectPostgres {
		return col + " IS NOT DISTINCT FROM ?"
	}
	return col + " IS ?"
}

const rateCardVersionColumns = `id, org_id, deployment_id, logical_model_id, version_num,
	precedence_layer, zero_cost_posture, contract_ref_memo, jcs_sha256,
	effective_from_ms, effective_until_ms, created_by_principal_id, created_at_ms`

type versionScanner interface {
	Scan(dest ...any) error
}

func scanRateCardVersion(row versionScanner) (*RateCardVersion, error) {
	var (
		v            RateCardVersion
		orgID        any
		deploymentID any
		logicalID    any
		memo         any
		createdBy    any
		until        sql.NullInt64
	)
	if err := row.Scan(
		&v.ID, &orgID, &deploymentID, &logicalID, &v.VersionNum,
		&v.PrecedenceLayer, &v.ZeroCostPosture, &memo, &v.JCSDigest,
		&v.EffectiveFromMs, &until, &createdBy, &v.CreatedAtMs,
	); err != nil {
		return nil, err
	}
	v.OrgID = strPtrAny(orgID)
	v.DeploymentID = strPtrAny(deploymentID)
	v.LogicalModelID = strPtrAny(logicalID)
	v.ContractRefMemo = strPtrAny(memo)
	v.CreatedByPrincipalID = strPtrAny(createdBy)
	if until.Valid {
		u := until.Int64
		v.EffectiveUntilMs = &u
	}
	return &v, nil
}

func (r *Repository) loadTiersTx(ctx context.Context, q dbQuerier, versionIDs []string) (map[string][]RateCardTierRow, error) {
	out := make(map[string][]RateCardTierRow, len(versionIDs))
	if len(versionIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(versionIDs))
	args := make([]any, len(versionIDs))
	for i, id := range versionIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `
		SELECT id, rate_card_version_id, unit_kind, service_tier,
		       CAST(rate_picos_per_unit AS TEXT), unit_denominator,
		       min_context_tokens, max_context_tokens
		FROM rate_card_tiers WHERE rate_card_version_id IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY rate_card_version_id, unit_kind, service_tier, min_context_tokens`
	rows, err := q.QueryContext(ctx, port.Rebind(r.dialect, query), args...)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			tier   RateCardTierRow
			verID  string
			picos  string
			maxTok sql.NullInt64
		)
		if err := rows.Scan(&tier.ID, &verID, &tier.UnitKind, &tier.ServiceTier, &picos, &tier.Denominator, &tier.MinContextTokens, &maxTok); err != nil {
			return nil, mapDBError(err)
		}
		trimmed := strings.TrimSpace(picos)
		var parsed fixedpoint.Uint128Pico
		var perr error
		if len(trimmed) == 38 {
			parsed, perr = fixedpoint.ParseZeroPadded38(trimmed)
		} else {
			parsed, perr = pricing.ParsePicoStr(trimmed)
		}
		if perr != nil {
			return nil, fmt.Errorf("%w: corrupt stored rate_picos_per_unit: %v", ErrInvalidRateCard, perr)
		}
		tier.RatePicos = parsed
		if maxTok.Valid {
			mv := maxTok.Int64
			tier.MaxContextTokens = &mv
		}
		out[verID] = append(out[verID], tier)
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError(err)
	}
	return out, nil
}

func (r *Repository) attachTiersTx(ctx context.Context, q dbQuerier, versions []*RateCardVersion) error {
	ids := make([]string, len(versions))
	for i, v := range versions {
		ids[i] = v.ID
	}
	byVersion, err := r.loadTiersTx(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, v := range versions {
		if tiers, ok := byVersion[v.ID]; ok {
			v.Tiers = tiers
		}
	}
	return nil
}

// insertVersionTx supersedes overlapping same-scope versions at
// effectiveFromMs, allocates the next version_num in scope, writes
// the version row (with its JCS digest) and all tier rows. Caller
// owns pointer maintenance and audit/changelog emission.
func (r *Repository) insertVersionTx(ctx context.Context, tx *sql.Tx, orgID *string, deploymentID *string, logicalID *string, layer int, posture pricing.ZeroCostPosture, memo *string, effectiveFromMs int64, createdBy *string, tiers []pricing.RateTierV3, now int64) (string, error) {
	return r.insertVersionModeTx(ctx, tx, orgID, deploymentID, logicalID, layer, posture, memo, effectiveFromMs, nil, true, createdBy, tiers, now)
}

// insertStagedVersionTx inserts a never-effective pack candidate
// row (SA F2): zero-width window [from, from), no supersession of
// the live predecessor. The JCS digest is computed over the staged
// document (until = from), which doubles as the staged marker on
// resume classification. Activation later clears the window and
// recomputes the digest (see activateStagedVersionTx).
func (r *Repository) insertStagedVersionTx(ctx context.Context, tx *sql.Tx, orgID *string, deploymentID *string, logicalID *string, layer int, posture pricing.ZeroCostPosture, memo *string, effectiveFromMs int64, createdBy *string, tiers []pricing.RateTierV3, now int64) (string, error) {
	until := effectiveFromMs
	return r.insertVersionModeTx(ctx, tx, orgID, deploymentID, logicalID, layer, posture, memo, effectiveFromMs, &until, false, createdBy, tiers, now)
}

// activateStagedVersionTx transitions a staged pack candidate to
// effective: clears the zero-width window (CAS on until = from),
// recomputes the JCS digest over the effective document, and
// supersedes same-scope predecessors at the effective instant.
func (r *Repository) activateStagedVersionTx(ctx context.Context, tx *sql.Tx, staged *RateCardVersion, now int64) error {
	digest, err := pricing.ComputeVersionJCSDigest(pricing.RateCardVersionDoc{
		OrgID: staged.OrgID, DeploymentID: staged.DeploymentID, LogicalModelID: staged.LogicalModelID,
		VersionNum: staged.VersionNum, PrecedenceLayer: staged.PrecedenceLayer,
		ZeroCostPosture: pricing.ZeroCostPosture(staged.ZeroCostPosture),
		ContractRefMemo: staged.ContractRefMemo, EffectiveFromMs: staged.EffectiveFromMs,
		Tiers: staged.PricingTiers(),
	})
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
		`UPDATE rate_card_versions SET effective_until_ms = NULL, jcs_sha256 = ? WHERE id = ? AND effective_until_ms = ?`),
		digest, staged.ID, staged.EffectiveFromMs)
	if err != nil {
		return mapWriteDBError(err)
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return fmt.Errorf("%w: staged version %s is no longer staged", ErrInvalidRateCard, staged.ID)
	}
	scope := fmt.Sprintf("%s AND %s AND %s AND precedence_layer = ?",
		r.nullEqFragment("org_id"), r.nullEqFragment("deployment_id"), r.nullEqFragment("logical_model_id"))
	scopeArgs := []any{nullAnyString(staged.OrgID), nullAnyString(staged.DeploymentID), nullAnyString(staged.LogicalModelID), staged.PrecedenceLayer}
	if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
		`UPDATE rate_card_versions SET effective_until_ms = ? WHERE `+scope+
			` AND id <> ? AND effective_from_ms <= ? AND (effective_until_ms IS NULL OR effective_until_ms > ?)`),
		append([]any{staged.EffectiveFromMs}, append(scopeArgs, staged.ID, staged.EffectiveFromMs, staged.EffectiveFromMs)...)...); err != nil {
		return mapWriteDBError(err)
	}
	return nil
}

func (r *Repository) insertVersionModeTx(ctx context.Context, tx *sql.Tx, orgID *string, deploymentID *string, logicalID *string, layer int, posture pricing.ZeroCostPosture, memo *string, effectiveFromMs int64, effectiveUntilMs *int64, supersede bool, createdBy *string, tiers []pricing.RateTierV3, now int64) (string, error) {
	scope := fmt.Sprintf("%s AND %s AND %s AND precedence_layer = ?",
		r.nullEqFragment("org_id"), r.nullEqFragment("deployment_id"), r.nullEqFragment("logical_model_id"))
	scopeArgs := []any{nullAnyString(orgID), nullAnyString(deploymentID), nullAnyString(logicalID), layer}

	var maxVersion int64
	if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT COALESCE(MAX(version_num), 0) FROM rate_card_versions WHERE `+scope),
		scopeArgs...).Scan(&maxVersion); err != nil {
		return "", mapDBError(err)
	}

	if supersede {
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
			`UPDATE rate_card_versions SET effective_until_ms = ? WHERE `+scope+
				` AND effective_from_ms <= ? AND (effective_until_ms IS NULL OR effective_until_ms > ?)`),
			append([]any{effectiveFromMs}, append(scopeArgs, effectiveFromMs, effectiveFromMs)...)...); err != nil {
			return "", mapWriteDBError(err)
		}
	}

	versionNum := maxVersion + 1
	postureStr := string(posture)
	if postureStr == "" {
		postureStr = string(pricing.PostureNone)
	}
	digest, err := pricing.ComputeVersionJCSDigest(pricing.RateCardVersionDoc{
		OrgID: orgID, DeploymentID: deploymentID, LogicalModelID: logicalID,
		VersionNum: versionNum, PrecedenceLayer: layer,
		ZeroCostPosture: pricing.ZeroCostPosture(postureStr),
		ContractRefMemo: memo, EffectiveFromMs: effectiveFromMs, EffectiveUntilMs: effectiveUntilMs, Tiers: tiers,
	})
	if err != nil {
		return "", err
	}
	id, err := idgen.New(idgen.PrefixRateCardVersion)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
		INSERT INTO rate_card_versions (
			id, org_id, deployment_id, logical_model_id, version_num,
			precedence_layer, zero_cost_posture, contract_ref_memo, jcs_sha256,
			effective_from_ms, effective_until_ms, created_by_principal_id, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		id, nullAnyString(orgID), nullAnyString(deploymentID), nullAnyString(logicalID),
		versionNum, layer, postureStr, nullAnyString(memo), digest,
		effectiveFromMs, nullAnyInt64(effectiveUntilMs), nullAnyString(createdBy), now,
	); err != nil {
		return "", mapWriteDBError(err)
	}
	for _, t := range tiers {
		tierID, terr := idgen.New(idgen.PrefixRateCardTier)
		if terr != nil {
			return "", terr
		}
		picosText, terr := t.RatePicos.FormatZeroPadded38()
		if terr != nil {
			return "", fmt.Errorf("%w: tier rate exceeds storage bound", ErrInvalidRateCard)
		}
		var maxTok any
		if t.MaxContextTokens != nil {
			maxTok = *t.MaxContextTokens
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			INSERT INTO rate_card_tiers (
				id, org_id, rate_card_version_id, unit_kind, service_tier,
				min_context_tokens, max_context_tokens, rate_picos_per_unit,
				unit_denominator, created_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			tierID, nullAnyString(orgID), id, string(t.UnitKind), string(t.ServiceTier),
			t.MinContextTokens, maxTok, picosText, t.Denominator, now,
		); err != nil {
			return "", mapWriteDBError(err)
		}
	}
	return id, nil
}

// resolveAnchorsTx verifies deployment/logical anchors inside tx
// and derives the effective org and logical model. tenantOrg ""
// means operator visibility (any org row may anchor; the derived
// org then owns the write).
func (r *Repository) resolveAnchorsTx(ctx context.Context, q dbQuerier, tenantOrg string, deploymentID *string, logicalID *string) (effectiveOrg string, effectiveLogical *string, err error) {
	effectiveOrg = tenantOrg
	if deploymentID != nil && strings.TrimSpace(*deploymentID) != "" {
		var depOrg, depLogical string
		query := `SELECT org_id, logical_model_id FROM model_deployments WHERE id = ?`
		args := []any{*deploymentID}
		if tenantOrg != "" {
			query += ` AND org_id = ?`
			args = append(args, tenantOrg)
		}
		qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect, query), args...).Scan(&depOrg, &depLogical)
		if errors.Is(qerr, sql.ErrNoRows) {
			return "", nil, fmt.Errorf("%w: model_deployment %q", port.ErrNotFound, *deploymentID)
		}
		if qerr != nil {
			return "", nil, mapDBError(qerr)
		}
		if effectiveOrg == "" {
			effectiveOrg = depOrg
		}
		if logicalID != nil && strings.TrimSpace(*logicalID) != "" && *logicalID != depLogical {
			return "", nil, fmt.Errorf("%w: logical_model_id does not match deployment logical model", ErrInvalidRateCard)
		}
		effectiveLogical = &depLogical
		return effectiveOrg, effectiveLogical, nil
	}
	if logicalID != nil && strings.TrimSpace(*logicalID) != "" {
		var modelOrg any
		query := `SELECT org_id FROM logical_models WHERE id = ?`
		args := []any{*logicalID}
		if tenantOrg != "" {
			query += ` AND (org_id IS NULL OR org_id = ?)`
			args = append(args, tenantOrg)
		}
		qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect, query), args...).Scan(&modelOrg)
		if errors.Is(qerr, sql.ErrNoRows) {
			return "", nil, fmt.Errorf("%w: logical_model %q", port.ErrNotFound, *logicalID)
		}
		if qerr != nil {
			return "", nil, mapDBError(qerr)
		}
		effectiveLogical = logicalID
	}
	return effectiveOrg, effectiveLogical, nil
}

// CreateRateCardVersion mints an immutable rate-card version for
// layers 1, 2, and 4, superseding overlapping same-scope versions.
func (r *Repository) CreateRateCardVersion(ctx context.Context, orgID string, p CreateRateCardVersionParams) (*RateCardVersion, error) {
	if err := validateCreateScope(p); err != nil {
		return nil, err
	}
	posture := p.ZeroCostPosture
	if posture == "" {
		posture = pricing.PostureNone
	}
	now := r.nowMs()
	effectiveFrom := p.EffectiveFromMs
	if effectiveFrom == 0 {
		effectiveFrom = now
	}
	if effectiveFrom < 0 {
		return nil, fmt.Errorf("%w: effective_from_ms must be >= 0", ErrInvalidRateCard)
	}
	var createdID string
	var effectiveOrg string
	var effectiveLogical *string
	resolveErr := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		var err error
		effectiveOrg, effectiveLogical, err = r.resolveAnchorsTx(ctx, q, orgID, p.DeploymentID, p.LogicalModelID)
		return err
	})
	if resolveErr != nil {
		return nil, resolveErr
	}
	if p.PrecedenceLayer == pricing.LayerStickyEnterpriseOverride && effectiveOrg == "" {
		return nil, fmt.Errorf("%w: STICKY_ENTERPRISE_OVERRIDE requires a tenant org", ErrInvalidRateCard)
	}
	var orgArg *string
	if effectiveOrg != "" {
		orgArg = &effectiveOrg
	}
	if err := r.writeTxForOrg(ctx, effectiveOrg, func(tx *sql.Tx) error {
		if _, _, err := r.resolveAnchorsTx(ctx, tx, effectiveOrg, p.DeploymentID, effectiveLogical); err != nil {
			return err
		}
		id, err := r.insertVersionTx(ctx, tx, orgArg, p.DeploymentID, effectiveLogical,
			p.PrecedenceLayer, posture, p.ContractRefMemo, effectiveFrom, p.CreatedByPrincipalID, p.Tiers, now)
		if err != nil {
			return err
		}
		createdID = id
		if p.DeploymentID != nil && effectiveOrg != "" {
			if err := r.setDeploymentActivePointerTx(ctx, tx, effectiveOrg, *p.DeploymentID, &id); err != nil {
				return err
			}
		}
		if err := r.appendChangelogTx(ctx, tx, orgArg, "rate_card_version", id, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, orgArg, "rate_card_version.created", "rate_card_version", id, map[string]any{
			"precedence_layer": p.PrecedenceLayer,
			"deployment_id":    nullAnyString(p.DeploymentID),
			"logical_model_id": nullAnyString(effectiveLogical),
		}, now)
	}); err != nil {
		return nil, err
	}
	return r.GetRateCardVersion(ctx, effectiveOrg, createdID)
}

func (r *Repository) tenantScopeClause(orgID string) (clause string, args []any) {
	if strings.TrimSpace(orgID) == "" {
		return "", nil
	}
	return " AND (org_id IS NULL OR org_id = ?)", []any{orgID}
}

// GetRateCardVersion loads one version with tiers. Tenant callers
// cannot see other tenants' versions (non-disclosing not-found).
func (r *Repository) GetRateCardVersion(ctx context.Context, orgID string, id string) (*RateCardVersion, error) {
	var out *RateCardVersion
	err := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		clause, args := r.tenantScopeClause(orgID)
		row := q.QueryRowContext(ctx, port.Rebind(r.dialect,
			`SELECT `+rateCardVersionColumns+` FROM rate_card_versions WHERE id = ?`+clause),
			append([]any{id}, args...)...)
		v, serr := scanRateCardVersion(row)
		if errors.Is(serr, sql.ErrNoRows) {
			return fmt.Errorf("%w: %q", ErrRateCardNotFound, id)
		}
		if serr != nil {
			return mapDBError(serr)
		}
		out = v
		return r.attachTiersTx(ctx, q, []*RateCardVersion{v})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListRateCardVersions returns one keyset page ordered by
// (effective_from_ms DESC, id DESC) plus whether more rows exist.
func (r *Repository) ListRateCardVersions(ctx context.Context, orgID string, f ListRateCardsFilter) ([]*RateCardVersion, bool, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var versions []*RateCardVersion
	var hasMore bool
	err := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		clause, args := r.tenantScopeClause(orgID)
		query := `SELECT ` + rateCardVersionColumns + ` FROM rate_card_versions WHERE 1=1` + clause
		if f.DeploymentID != "" {
			query += ` AND deployment_id = ?`
			args = append(args, f.DeploymentID)
		}
		if f.LogicalModelID != "" {
			query += ` AND logical_model_id = ?`
			args = append(args, f.LogicalModelID)
		}
		if f.PrecedenceLayer > 0 {
			query += ` AND precedence_layer = ?`
			args = append(args, f.PrecedenceLayer)
		}
		if f.AllowedDeploymentIDs != nil {
			if len(f.AllowedDeploymentIDs) == 0 {
				query += ` AND org_id IS NULL`
			} else {
				placeholders := make([]string, len(f.AllowedDeploymentIDs))
				for i, depID := range f.AllowedDeploymentIDs {
					placeholders[i] = "?"
					args = append(args, depID)
				}
				query += ` AND (org_id IS NULL OR deployment_id IN (` + strings.Join(placeholders, ",") + `))`
			}
		}
		if f.AfterID != "" {
			query += ` AND (effective_from_ms < ? OR (effective_from_ms = ? AND id < ?))`
			args = append(args, f.AfterEffectiveFromMs, f.AfterEffectiveFromMs, f.AfterID)
		}
		query += ` ORDER BY effective_from_ms DESC, id DESC LIMIT ?`
		args = append(args, limit+1)
		rows, qerr := q.QueryContext(ctx, port.Rebind(r.dialect, query), args...)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			v, serr := scanRateCardVersion(rows)
			if serr != nil {
				return mapDBError(serr)
			}
			versions = append(versions, v)
		}
		if err := rows.Err(); err != nil {
			return mapDBError(err)
		}
		if len(versions) > limit {
			hasMore = true
			versions = versions[:limit]
		}
		return r.attachTiersTx(ctx, q, versions)
	})
	if err != nil {
		return nil, false, err
	}
	return versions, hasMore, nil
}

// GetLogicalModelBySlug resolves a visible logical model by
// canonical slug (global rows win over tenant rows).
func (r *Repository) GetLogicalModelBySlug(ctx context.Context, orgID string, slug string) (*LogicalModelRef, error) {
	var out *LogicalModelRef
	err := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		query := `SELECT id, org_id, canonical_slug, sunset_at_ms FROM logical_models WHERE canonical_slug = ?`
		args := []any{slug}
		if strings.TrimSpace(orgID) != "" {
			query += ` AND (org_id IS NULL OR org_id = ?)`
			args = append(args, orgID)
		}
		query += ` ORDER BY (org_id IS NOT NULL) ASC, created_at_ms ASC LIMIT 1`
		var (
			ref    LogicalModelRef
			orgAny any
			sunset sql.NullInt64
		)
		qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect, query), args...).
			Scan(&ref.ID, &orgAny, &ref.CanonicalSlug, &sunset)
		if errors.Is(qerr, sql.ErrNoRows) {
			return fmt.Errorf("%w: logical_model slug %q", port.ErrNotFound, slug)
		}
		if qerr != nil {
			return mapDBError(qerr)
		}
		ref.OrgID = strPtrAny(orgAny)
		if sunset.Valid {
			sv := sunset.Int64
			ref.SunsetAtMs = &sv
		}
		out = &ref
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repository) setDeploymentActivePointerTx(ctx context.Context, tx *sql.Tx, orgID string, deploymentID string, versionID *string) error {
	if deploymentID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
		`UPDATE model_deployments SET active_rate_card_version_id = ? WHERE org_id = ? AND id = ?`),
		nullAnyString(versionID), orgID, deploymentID)
	if err != nil {
		return mapWriteDBError(err)
	}
	return nil
}

// loadVersionTx loads one version row inside tx with tenant scoping.
func (r *Repository) loadVersionTx(ctx context.Context, q dbQuerier, orgID string, id string) (*RateCardVersion, error) {
	clause, args := r.tenantScopeClause(orgID)
	v, err := scanRateCardVersion(q.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT `+rateCardVersionColumns+` FROM rate_card_versions WHERE id = ?`+clause),
		append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %q", ErrRateCardNotFound, id)
	}
	if err != nil {
		return nil, mapDBError(err)
	}
	if terr := r.attachTiersTx(ctx, q, []*RateCardVersion{v}); terr != nil {
		return nil, terr
	}
	return v, nil
}

// SupersedeRateCardOverride mints the successor of an active
// override (PATCH semantics): the current version is end-dated at
// the successor's effective instant and historical tiers stay
// immutable. expectedVersionNum is the If-Match CAS.
func (r *Repository) SupersedeRateCardOverride(ctx context.Context, orgID string, id string, expectedVersionNum int64, p UpdateRateCardOverrideParams) (*RateCardVersion, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, fmt.Errorf("%w: tenant org is required", ErrInvalidRateCard)
	}
	now := r.nowMs()
	var createdID string
	var createdOrg string
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		cur, err := r.loadVersionTx(ctx, tx, orgID, id)
		if err != nil {
			return err
		}
		if cur.OrgID == nil {
			return fmt.Errorf("%w: global catalog versions are not admin-editable", ErrInvalidRateCard)
		}
		if cur.PrecedenceLayer == pricing.LayerSignedModelPack {
			return fmt.Errorf("%w: SIGNED_MODEL_PACK versions are minted by pack import only", ErrInvalidRateCard)
		}
		if cur.VersionNum != expectedVersionNum {
			return port.ErrVersionConflict
		}
		if cur.EffectiveUntilMs != nil {
			return fmt.Errorf("%w: rate card version already superseded or ended", port.ErrVersionConflict)
		}
		posture := pricing.ZeroCostPosture(cur.ZeroCostPosture)
		if p.ZeroCostPosture != nil {
			posture = *p.ZeroCostPosture
		}
		if err := pricing.ValidateRateTiers(p.Tiers, posture); err != nil {
			return err
		}
		memo := cur.ContractRefMemo
		if p.ContractRefMemo != nil {
			memo = p.ContractRefMemo
		}
		if cur.PrecedenceLayer == pricing.LayerStickyEnterpriseOverride &&
			(memo == nil || strings.TrimSpace(*memo) == "") {
			return fmt.Errorf("%w: STICKY_ENTERPRISE_OVERRIDE requires contract_ref_memo", ErrInvalidRateCard)
		}
		effectiveFrom := p.EffectiveFromMs
		if effectiveFrom == 0 {
			effectiveFrom = now
		}
		if effectiveFrom < cur.EffectiveFromMs {
			return fmt.Errorf("%w: successor effective_from_ms precedes current version", ErrInvalidRateCard)
		}
		newID, err := r.insertVersionTx(ctx, tx, cur.OrgID, cur.DeploymentID, cur.LogicalModelID,
			cur.PrecedenceLayer, posture, memo, effectiveFrom, p.CreatedByPrincipalID, p.Tiers, now)
		if err != nil {
			return err
		}
		createdID = newID
		createdOrg = orgID
		if cur.DeploymentID != nil {
			if err := r.setDeploymentActivePointerTx(ctx, tx, orgID, *cur.DeploymentID, &newID); err != nil {
				return err
			}
		}
		if err := r.appendChangelogTx(ctx, tx, cur.OrgID, "rate_card_version", newID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, cur.OrgID, "rate_card_version.superseded", "rate_card_version", newID, map[string]any{
			"supersedes": cur.ID, "precedence_layer": cur.PrecedenceLayer,
		}, now)
	}); err != nil {
		return nil, err
	}
	return r.GetRateCardVersion(ctx, createdOrg, createdID)
}

// EndDateRateCardVersion ends an override's effectiveness (the
// frozen DELETE / reset-override semantics): the row and its tiers
// remain for historical settlements, resolution falls through to
// the next layer, and the deployment pointer is repointed.
func (r *Repository) EndDateRateCardVersion(ctx context.Context, orgID string, id string, expectedVersionNum int64, atMs int64) error {
	if strings.TrimSpace(orgID) == "" {
		return fmt.Errorf("%w: tenant org is required", ErrInvalidRateCard)
	}
	now := r.nowMs()
	if atMs == 0 {
		atMs = now
	}
	return r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		cur, err := r.loadVersionTx(ctx, tx, orgID, id)
		if err != nil {
			return err
		}
		if cur.OrgID == nil || cur.PrecedenceLayer == pricing.LayerSignedModelPack {
			return fmt.Errorf("%w: only tenant overrides can be ended via this operation", ErrInvalidRateCard)
		}
		if cur.VersionNum != expectedVersionNum {
			return port.ErrVersionConflict
		}
		if cur.EffectiveUntilMs != nil {
			return fmt.Errorf("%w: rate card version already ended", port.ErrVersionConflict)
		}
		if atMs < cur.EffectiveFromMs {
			return fmt.Errorf("%w: end instant precedes effective_from_ms", ErrInvalidRateCard)
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
			`UPDATE rate_card_versions SET effective_until_ms = ? WHERE id = ? AND org_id = ? AND effective_until_ms IS NULL`),
			atMs, id, orgID)
		if err != nil {
			return mapWriteDBError(err)
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, cur.OrgID, "rate_card_version", id, port.MutationUpsert, false, now); err != nil {
			return err
		}
		if err := r.emitAuditTx(ctx, tx, cur.OrgID, "rate_card_version.ended", "rate_card_version", id, map[string]any{
			"precedence_layer": cur.PrecedenceLayer,
		}, now); err != nil {
			return err
		}
		if cur.DeploymentID != nil {
			// Repoint to the post-end resolution winner, if any.
			logicalID, rerr := r.deploymentLogicalTx(ctx, tx, orgID, *cur.DeploymentID)
			if rerr != nil {
				return rerr
			}
			winner, rerr := r.resolveEffectiveTx(ctx, tx, orgID, *cur.DeploymentID, logicalID, atMs)
			if rerr != nil && !errors.Is(rerr, ErrNoRateCardVersion) {
				return rerr
			}
			var pointer *string
			if winner != nil {
				pointer = &winner.Version.ID
			}
			return r.setDeploymentActivePointerTx(ctx, tx, orgID, *cur.DeploymentID, pointer)
		}
		return nil
	})
}

func (r *Repository) deploymentLogicalTx(ctx context.Context, q dbQuerier, orgID string, deploymentID string) (string, error) {
	var org, logicalID string
	qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT org_id, logical_model_id FROM model_deployments WHERE org_id = ? AND id = ?`),
		orgID, deploymentID).Scan(&org, &logicalID)
	if errors.Is(qerr, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: model_deployment %q", port.ErrNotFound, deploymentID)
	}
	if qerr != nil {
		return "", mapDBError(qerr)
	}
	return logicalID, nil
}

// fetchEffectiveCandidatesTx loads every version visible to the
// precedence resolution for (org, deployment, logical) at atMs:
// tenant deployment/org scopes plus global pack/baseline rows.
// Rejected-quarantine candidate digests are excluded for global
// pack rows; a pending quarantine pins its active version.
func (r *Repository) fetchEffectiveCandidatesTx(ctx context.Context, q dbQuerier, orgID string, deploymentID string, logicalID string, atMs int64) ([]*RateCardVersion, string, error) {
	query := `SELECT ` + rateCardVersionColumns + ` FROM rate_card_versions
		WHERE effective_from_ms <= ? AND (effective_until_ms IS NULL OR effective_until_ms > ?)
		AND (
			(org_id = ? AND deployment_id = ?)
			OR (org_id IS NULL AND deployment_id IS NULL AND logical_model_id = ? AND precedence_layer = 3)
			OR (org_id = ? AND deployment_id IS NULL AND logical_model_id = ?)
			OR (org_id IS NULL AND deployment_id IS NULL AND logical_model_id = ? AND precedence_layer = 4)
		)`
	args := []any{atMs, atMs, orgID, deploymentID, logicalID, orgID, logicalID, logicalID}
	rows, err := q.QueryContext(ctx, port.Rebind(r.dialect, query), args...)
	if err != nil {
		return nil, "", mapDBError(err)
	}
	var candidates []*RateCardVersion
	for rows.Next() {
		v, serr := scanRateCardVersion(rows)
		if serr != nil {
			_ = rows.Close()
			return nil, "", mapDBError(serr)
		}
		candidates = append(candidates, v)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, "", mapDBError(err)
	}
	_ = rows.Close()
	if err := r.attachTiersTx(ctx, q, candidates); err != nil {
		return nil, "", err
	}

	// Pending quarantine pins the active version: live traffic
	// keeps settling on it until FinOps decides (BRULE-007).
	pinnedID := ""
	if deploymentID != "" {
		var pinned sql.NullString
		qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
			`SELECT active_rate_card_version_id FROM catalog_price_quarantines
			 WHERE org_id = ? AND deployment_id = ? AND state = 'PENDING_FINOPS_REVIEW'
			 ORDER BY created_at_ms ASC LIMIT 1`), orgID, deploymentID).Scan(&pinned)
		if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
			return nil, "", mapDBError(qerr)
		}
		if pinned.Valid {
			pinnedID = pinned.String
			// The pinned active version may have been end-dated
			// by the candidate's global supersession; load it
			// directly so traffic keeps settling on R_active.
			found := false
			for _, c := range candidates {
				if c.ID == pinnedID {
					found = true
					break
				}
			}
			if !found {
				pinnedVersion, lerr := r.loadVersionTx(ctx, q, orgID, pinnedID)
				if lerr != nil {
					return nil, "", lerr
				}
				candidates = append(candidates, pinnedVersion)
			}
		}
		// A rejected quarantine pins its active version as a
		// fallback candidate (without pin priority): the rejected
		// candidate is excluded below, so the pinned predecessor
		// remains effective until a newer clean candidate wins
		// on precedence ordering.
		var rejectedActive sql.NullString
		rqerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
			`SELECT active_rate_card_version_id FROM catalog_price_quarantines
			 WHERE org_id = ? AND deployment_id = ? AND state = 'REJECTED_PINNED'
			 ORDER BY created_at_ms DESC LIMIT 1`), orgID, deploymentID).Scan(&rejectedActive)
		if rqerr != nil && !errors.Is(rqerr, sql.ErrNoRows) {
			return nil, "", mapDBError(rqerr)
		}
		if rejectedActive.Valid && rejectedActive.String != pinnedID {
			found := false
			for _, c := range candidates {
				if c.ID == rejectedActive.String {
					found = true
					break
				}
			}
			if !found {
				pinnedVersion, lerr := r.loadVersionTx(ctx, q, orgID, rejectedActive.String)
				if lerr == nil {
					candidates = append(candidates, pinnedVersion)
				} else if !errors.Is(lerr, ErrRateCardNotFound) {
					return nil, "", lerr
				}
			}
		}
		// Rejected candidates stay excluded for this deployment.
		rejectedDigests, derr := r.rejectedCandidateDigestsTx(ctx, q, orgID, deploymentID)
		if derr != nil {
			return nil, "", derr
		}
		if len(rejectedDigests) > 0 {
			filtered := candidates[:0]
			for _, c := range candidates {
				if c.OrgID == nil && c.PrecedenceLayer == pricing.LayerSignedModelPack {
					if d, derr := ratesDigest(c.PricingTiers()); derr == nil && rejectedDigests[d] {
						continue
					}
				}
				filtered = append(filtered, c)
			}
			candidates = filtered
		}
	}
	return candidates, pinnedID, nil
}

func pickWinner(candidates []*RateCardVersion, pinnedID string) *RateCardVersion {
	if pinnedID != "" {
		// SA F5: a Layer-1 sticky override outranks the quarantine
		// pin (BRULE-006 strict order). The pin only holds against
		// the layer that would otherwise win from the same sync
		// source; drift advisory then surfaces the candidate.
		hasSticky := false
		for _, c := range candidates {
			if c.PrecedenceLayer == pricing.LayerStickyEnterpriseOverride {
				hasSticky = true
				break
			}
		}
		if !hasSticky {
			for _, c := range candidates {
				if c.ID == pinnedID {
					return c
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sorted := make([]*RateCardVersion, len(candidates))
	copy(sorted, candidates)
	sortVersionsForPrecedence(sorted)
	return sorted[0]
}

func sortVersionsForPrecedence(vs []*RateCardVersion) {
	for i := 1; i < len(vs); i++ {
		for j := i; j > 0 && versionWins(vs[j], vs[j-1]); j-- {
			vs[j], vs[j-1] = vs[j-1], vs[j]
		}
	}
}

// versionWins reports whether a outranks b: lower layer first,
// deployment-specific before logical-only, then latest effective
// instant, then highest version number.
func versionWins(a, b *RateCardVersion) bool {
	if a.PrecedenceLayer != b.PrecedenceLayer {
		return a.PrecedenceLayer < b.PrecedenceLayer
	}
	aDep := a.DeploymentID != nil
	bDep := b.DeploymentID != nil
	if aDep != bDep {
		return aDep
	}
	if a.EffectiveFromMs != b.EffectiveFromMs {
		return a.EffectiveFromMs > b.EffectiveFromMs
	}
	return a.VersionNum > b.VersionNum
}

func (r *Repository) resolveEffectiveTx(ctx context.Context, q dbQuerier, orgID string, deploymentID string, logicalID string, atMs int64) (*ResolvedRateCard, error) {
	candidates, pinnedID, err := r.fetchEffectiveCandidatesTx(ctx, q, orgID, deploymentID, logicalID, atMs)
	if err != nil {
		return nil, err
	}
	winner := pickWinner(candidates, pinnedID)
	if winner == nil {
		return nil, ErrNoRateCardVersion
	}
	return &ResolvedRateCard{
		Version: winner, Layer: winner.PrecedenceLayer,
		DeploymentID: deploymentID, LogicalModelID: logicalID,
		QuarantinePending: pinnedID != "" && winner.ID == pinnedID,
	}, nil
}

// ResolveEffectiveRateCard applies the deterministic 4-layer
// precedence (BRULE-006) for a deployment at atMs (0 = now).
func (r *Repository) ResolveEffectiveRateCard(ctx context.Context, orgID string, deploymentID string, atMs int64) (*ResolvedRateCard, error) {
	if atMs == 0 {
		atMs = r.nowMs()
	}
	var out *ResolvedRateCard
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		logicalID, err := r.deploymentLogicalTx(ctx, q, orgID, deploymentID)
		if err != nil {
			return err
		}
		resolved, err := r.resolveEffectiveTx(ctx, q, orgID, deploymentID, logicalID, atMs)
		if err != nil {
			return err
		}
		out = resolved
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ComputeDriftAdvisory surfaces non-locked drift beneath an active
// sticky override (BR-020-02). Returns nil when no sticky override
// is effective or nothing material drifted.
func (r *Repository) ComputeDriftAdvisory(ctx context.Context, orgID string, deploymentID string, atMs int64) (*DriftAdvisory, error) {
	if atMs == 0 {
		atMs = r.nowMs()
	}
	var out *DriftAdvisory
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		logicalID, err := r.deploymentLogicalTx(ctx, q, orgID, deploymentID)
		if err != nil {
			return err
		}
		candidates, pinnedID, err := r.fetchEffectiveCandidatesTx(ctx, q, orgID, deploymentID, logicalID, atMs)
		if err != nil {
			return err
		}
		winner := pickWinner(candidates, pinnedID)
		if winner == nil || winner.PrecedenceLayer != pricing.LayerStickyEnterpriseOverride {
			return nil
		}
		sunsetDrift := false
		if packSunset, perr := r.latestPackSunsetTx(ctx, q, logicalID); perr == nil && packSunset != nil {
			var stored sql.NullInt64
			qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
				`SELECT sunset_at_ms FROM logical_models WHERE id = ?`), logicalID).Scan(&stored)
			if qerr == nil {
				if !stored.Valid || stored.Int64 != *packSunset {
					sunsetDrift = true
				}
			}
		}
		// SA F5: surface the pending quarantine candidate beneath
		// the sticky override (the staged version is invisible to
		// precedence candidates by design).
		{
			var pendJCS string
			var pendBps, pendCreated int64
			qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
				`SELECT CAST(candidate_rates_jcs AS TEXT), max_delta_bps, created_at_ms
				 FROM catalog_price_quarantines
				 WHERE org_id = ? AND deployment_id = ? AND state = 'PENDING_FINOPS_REVIEW'
				 ORDER BY created_at_ms ASC LIMIT 1`), orgID, deploymentID).
				Scan(&pendJCS, &pendBps, &pendCreated)
			if qerr == nil {
				_, _, _, _, stagedID, perr := parseCandidateRates(pendJCS)
				candID := stagedID
				candLayer := pricing.LayerSignedModelPack
				candEff := pendCreated
				if perr == nil && stagedID != "" {
					if sv, lerr := r.loadVersionTx(ctx, q, orgID, stagedID); lerr == nil {
						candID = sv.ID
						candLayer = sv.PrecedenceLayer
						candEff = sv.EffectiveFromMs
					}
				}
				out = &DriftAdvisory{
					CandidateVersionID: candID, CandidateLayer: candLayer,
					CandidateEffectiveFromMs: candEff,
					MaxDeltaBps:              pendBps, SunsetDrift: sunsetDrift,
				}
				return nil
			}
			if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
				return mapDBError(qerr)
			}
		}
		var lower []*RateCardVersion
		for _, c := range candidates {
			if c.PrecedenceLayer > pricing.LayerStickyEnterpriseOverride {
				lower = append(lower, c)
			}
		}
		if len(lower) == 0 {
			return nil
		}
		sortVersionsForPrecedence(lower)
		candidate := lower[0]

		maxDelta := matchedMaxSwingBps(winner.PricingTiers(), candidate.PricingTiers())
		if maxDelta == 0 && !sunsetDrift && tierSetsEqual(winner.PricingTiers(), candidate.PricingTiers()) {
			return nil
		}
		out = &DriftAdvisory{
			CandidateVersionID: candidate.ID, CandidateLayer: candidate.PrecedenceLayer,
			CandidateEffectiveFromMs: candidate.EffectiveFromMs,
			MaxDeltaBps:              maxDelta, SunsetDrift: sunsetDrift,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func matchedMaxSwingBps(active []pricing.RateTierV3, candidate []pricing.RateTierV3) int64 {
	byKey := make(map[string]pricing.RateTierV3, len(candidate))
	for _, t := range candidate {
		byKey[pricing.TierKey(t)] = t
	}
	var maxBps int64
	for _, t := range active {
		cand, ok := byKey[pricing.TierKey(t)]
		if !ok {
			continue
		}
		bps, _ := pricing.SwingBpsPerUnit(t.RatePicos, t.Denominator, cand.RatePicos, cand.Denominator, pricing.DefaultQuarantineThresholdBps)
		if bps > maxBps {
			maxBps = bps
		}
	}
	return maxBps
}

func tierSetsEqual(a []pricing.RateTierV3, b []pricing.RateTierV3) bool {
	if len(a) != len(b) {
		return false
	}
	byKey := make(map[string]fixedpoint.Uint128Pico, len(b))
	for _, t := range b {
		byKey[pricing.TierKey(t)] = t.RatePicos
	}
	for _, t := range a {
		cand, ok := byKey[pricing.TierKey(t)]
		if !ok || cand.Cmp(t.RatePicos) != 0 {
			return false
		}
	}
	return true
}

// LogicalSlugsByIDs resolves canonical slugs for logical model
// IDs visible to the caller org (display/provenance mapping).
func (r *Repository) LogicalSlugsByIDs(ctx context.Context, orgID string, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	err := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		placeholders := make([]string, len(ids))
		args := make([]any, len(ids))
		for i, id := range ids {
			placeholders[i] = "?"
			args[i] = id
		}
		query := `SELECT id, canonical_slug FROM logical_models WHERE id IN (` + strings.Join(placeholders, ",") + `)`
		if strings.TrimSpace(orgID) != "" {
			query += ` AND (org_id IS NULL OR org_id = ?)`
			args = append(args, orgID)
		}
		rows, qerr := q.QueryContext(ctx, port.Rebind(r.dialect, query), args...)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, slug string
			if err := rows.Scan(&id, &slug); err != nil {
				return mapDBError(err)
			}
			out[id] = slug
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListDeploymentIDsByProjects returns deployment IDs whose
// environment belongs to one of the given projects (CR R2
// actor-project restriction for rate-card/quarantine reads).
// model_deployments carries no env column: the environment is
// recorded in the stored pricing document (deployment-list
// precedent, models.go), falling back to the connection owner
// project.
func (r *Repository) ListDeploymentIDsByProjects(ctx context.Context, orgID string, projectIDs []string) ([]string, error) {
	out := []string{}
	if len(projectIDs) == 0 {
		return out, nil
	}
	want := make(map[string]bool, len(projectIDs))
	for _, pid := range projectIDs {
		want[pid] = true
	}
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		envProject := make(map[string]string)
		erows, qerr := q.QueryContext(ctx, port.Rebind(r.dialect, `SELECT id, project_id FROM environments WHERE org_id = ?`), orgID)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = erows.Close() }()
		for erows.Next() {
			var envID, projectID string
			if err := erows.Scan(&envID, &projectID); err != nil {
				return mapDBError(err)
			}
			envProject[envID] = projectID
		}
		if err := erows.Err(); err != nil {
			return mapDBError(err)
		}
		drows, qerr := q.QueryContext(ctx, port.Rebind(r.dialect, `
			SELECT d.id, d.pricing_nano_usd_json, pc.owner_project_id
			FROM model_deployments d
			LEFT JOIN provider_connections pc ON pc.org_id = d.org_id AND pc.id = d.connection_id
			WHERE d.org_id = ?`), orgID)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = drows.Close() }()
		for drows.Next() {
			var id, pricingJSON string
			var ownerProject sql.NullString
			if err := drows.Scan(&id, &pricingJSON, &ownerProject); err != nil {
				return mapDBError(err)
			}
			projectID := ""
			var doc struct {
				EnvID string `json:"env_id,omitempty"`
			}
			_ = json.Unmarshal([]byte(pricingJSON), &doc)
			if doc.EnvID != "" {
				projectID = envProject[doc.EnvID]
			}
			if projectID == "" && ownerProject.Valid {
				projectID = ownerProject.String
			}
			if want[projectID] {
				out = append(out, id)
			}
		}
		return drows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
