// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0071 (DOM-06 Part 1) admin surface: hierarchical budget lifecycle
// (POST/GET/DELETE /admin/v1/budgets[/{id}], FEAT-038), epoch-fenced lease
// listing (GET /admin/v1/budgets/{id}/leases, FEAT-037), and conditional
// pricing preview (POST /admin/v1/finops:calc-preview, FEAT-040).
// Route registration lives in server.go (path refinement, cf. TP-IMP-0070).

type createBudgetRequest struct {
	ScopeTier           string `json:"scope_tier"`
	ScopeID             string `json:"scope_id"`
	Period              string `json:"period"`
	HardLimitMicros     *int64 `json:"hard_limit_micros"`
	SoftWarningPercents []int  `json:"soft_warning_percents"`
}

type budgetLeaseDTO struct {
	HolderKind            string `json:"holder_kind"`
	HolderID              string `json:"holder_id"`
	FencingEpoch          int64  `json:"fencing_epoch"`
	ValkeyRunID           string `json:"valkey_run_id,omitempty"`
	ParentCellID          string `json:"parent_cell_id,omitempty"`
	GrantedPicos          string `json:"granted_picos"`
	GrantedMicros         int64  `json:"granted_micros"`
	SettledFromSlicePicos string `json:"settled_from_slice_picos"`
	QuarantinedPicos      string `json:"quarantined_picos"`
	State                 string `json:"state"`
	LeaseExpiresAtMs      int64  `json:"lease_expires_at_ms"`
	QuarantineDeadlineMs  *int64 `json:"quarantine_deadline_ms,omitempty"`
}

func picoMicrosRem(p fixedpoint.Uint128Pico) (int64, int64) {
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return 0, 0
	}
	return micros, rem
}

func toBudgetLeaseDTO(l *ledger.BudgetLease) budgetLeaseDTO {
	dto := budgetLeaseDTO{
		HolderKind:            l.HolderKind,
		HolderID:              l.HolderID,
		FencingEpoch:          l.FencingEpoch,
		GrantedPicos:          l.GrantedPicos.String(),
		SettledFromSlicePicos: l.SettledFromSlicePicos.String(),
		QuarantinedPicos:      l.QuarantinedPicos.String(),
		State:                 l.State,
		LeaseExpiresAtMs:      l.LeaseExpiresAtMs,
	}
	dto.GrantedMicros, _ = picoMicrosRem(l.GrantedPicos)
	if l.HasValkeyRunID {
		dto.ValkeyRunID = l.ValkeyRunID
	}
	if l.HasParentCellID {
		dto.ParentCellID = l.ParentCellID
	}
	if l.HasQuarantineDeadline {
		d := l.QuarantineDeadlineMs
		dto.QuarantineDeadlineMs = &d
	}
	return dto
}

// appendBudgetAuditTx records a budget lifecycle audit/changelog event in
// its own org-scoped tx (the ledger service commits separately), mirroring
// handleUpdateBudget's event shape. No payload secrets are included.
// Residual: an audit-append failure reports 500 over an already-committed
// mutation; a POST retry then surfaces the duplicate-row 409 (documented).
func (s *Server) appendBudgetAudit(ctx context.Context, orgID, budgetID, mutationType, eventType string, actorID string, meta map[string]any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	if err := s.appendChangelogAndAuditTx(ctx, tx, &orgID, "budget_ledger", budgetID, mutationType, false, actorID, eventType, meta, requestIDFromContext(ctx), s.nowMs()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) publishBudgetChange(ctx context.Context, orgID, budgetID, mutationType string) {
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(ctx)
	}
	s.publishChange(ctx, snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "budget_ledger",
		EntityID:     budgetID,
		MutationType: mutationType,
	})
}

func parseNonNegativeInt(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, errors.New("negative pagination value")
	}
	return n, nil
}

// parentBudgetLedger resolves the parent-scope ledger (same period kind and
// period start) used by the scope-ceiling rule (FEAT-038).
func (s *Server) parentBudgetLedger(ctx context.Context, orgID, scopeType, scopeID, periodKind string, periodStartMs int64) (hardLimitMicros int64, found bool, err error) {
	var parentScopeType, parentScopeID string
	switch scopeType {
	case ledger.ScopeProject:
		parentScopeType, parentScopeID = ledger.ScopeOrg, orgID
	case ledger.ScopeEnv:
		pid, ok, lErr := s.lookupEnvironmentProject(ctx, orgID, scopeID)
		if lErr != nil {
			return 0, false, lErr
		}
		if !ok {
			return 0, false, nil
		}
		parentScopeType, parentScopeID = ledger.ScopeProject, pid
	case ledger.ScopeVirtualKey:
		var envID string
		qErr := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(ctx, s.rebind(`SELECT env_id FROM virtual_keys WHERE org_id = ? AND id = ?`), orgID, scopeID).Scan(&envID)
		})
		if errors.Is(qErr, sql.ErrNoRows) {
			return 0, false, nil
		}
		if qErr != nil {
			return 0, false, qErr
		}
		parentScopeType, parentScopeID = ledger.ScopeEnv, envID
	default:
		return 0, false, nil // ORG scope has no parent ceiling
	}
	qErr := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(`
			SELECT hard_limit_micros FROM budget_ledgers
			WHERE org_id = ? AND scope_type = ? AND scope_id = ? AND period_kind = ? AND period_start_ms = ?`),
			orgID, parentScopeType, parentScopeID, periodKind, periodStartMs).Scan(&hardLimitMicros)
	})
	if errors.Is(qErr, sql.ErrNoRows) {
		return 0, false, nil
	}
	if qErr != nil {
		return 0, false, qErr
	}
	return hardLimitMicros, true, nil
}

// handleCreateBudget creates a hierarchical budget (FEAT-038). A child
// scope limit above its parent ceiling is 403 scope_ceiling_forbidden;
// malformed thresholds are 422 invalid_budget_thresholds.
func (s *Server) handleCreateBudget(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createBudgetRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionBudgetWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	dbScope, sErr := mapBudgetScopeOpenAPIToDB(req.ScopeTier)
	if sErr != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", sErr.Error(), false, nil)
		return
	}
	targetScopeID := strings.TrimSpace(req.ScopeID)
	if targetScopeID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "scope_id is required", false, nil)
		return
	}
	if req.HardLimitMicros == nil || *req.HardLimitMicros < 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "non-negative hard_limit_micros is required", false, nil)
		return
	}
	period := strings.ToUpper(strings.TrimSpace(req.Period))
	if period != ledger.PeriodDaily && period != ledger.PeriodMonthly && period != ledger.PeriodTotalLifetime {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "period must be DAILY, MONTHLY, or TOTAL_LIFETIME", false, nil)
		return
	}
	thresholds, okThresh := normalizeAndValidateThresholds(req.SoftWarningPercents)
	if !okThresh {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_budget_thresholds", "invalid_request_error", "soft_warning_percents values must be integers between 1 and 100", false, nil)
		return
	}
	projID, validTarget, vErr := s.verifyBudgetTargetExists(r.Context(), orgID, dbScope, targetScopeID)
	if vErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying budget target scope", true, nil)
		return
	}
	if !validTarget {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget target scope not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetWrite, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projID) {
		return
	}
	now := s.nowMs()
	pStart, pEnd := computePeriodWindowMs(now, period)
	parentLimit, hasParent, pErr := s.parentBudgetLedger(r.Context(), orgID, dbScope, targetScopeID, period, pStart)
	if pErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resolving parent budget ceiling", true, nil)
		return
	}
	if hasParent && *req.HardLimitMicros > parentLimit {
		writeErrorEnvelope(w, r, http.StatusForbidden, "scope_ceiling_forbidden", "permission_error", "child budget hard limit exceeds parent scope ceiling", false, nil)
		return
	}
	// SA-Low: POST is create-only; an existing scope/period row is a 409
	// (the PUT path owns version-CAS updates), never a silent upsert.
	var existingID string
	exErr := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`
			SELECT id FROM budget_ledgers
			WHERE org_id = ? AND scope_type = ? AND scope_id = ? AND period_kind = ? AND period_start_ms = ?`),
			orgID, dbScope, targetScopeID, period, pStart).Scan(&existingID)
	})
	if exErr == nil {
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "budget ledger already exists for scope and period", false, nil)
		return
	}
	if !errors.Is(exErr, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking existing budget ledger", true, nil)
		return
	}
	created, cErr := s.ledgers.UpsertLedger(r.Context(), ledger.UpsertLedgerParams{
		ID:                     idgen.MustNew(idgen.PrefixBudget),
		OrgID:                  orgID,
		ScopeType:              dbScope,
		ScopeID:                targetScopeID,
		PeriodKind:             period,
		PeriodStartMs:          pStart,
		PeriodEndMs:            pEnd,
		HardLimitMicros:        *req.HardLimitMicros,
		SoftAlertThresholdsPct: thresholds,
	})
	if cErr != nil {
		// TOCTOU: a concurrent create winning the unique constraint after
		// the pre-check still surfaces as a clean 409, not a 500.
		if strings.Contains(strings.ToLower(cErr.Error()), "unique") || strings.Contains(cErr.Error(), "23505") {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "budget ledger already exists for scope and period", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed creating budget ledger", true, nil)
		return
	}
	dto, err := s.loadBudgetResourceDTO(r.Context(), orgID, created.ID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading budget ledger", true, nil)
		return
	}
	if aErr := s.appendBudgetAudit(r.Context(), orgID, created.ID, port.MutationUpsert, "budget.created", sc.Actor.PrincipalID, map[string]any{
		"scope_type":        dbScope,
		"scope_id":          targetScopeID,
		"period_kind":       period,
		"hard_limit_micros": *req.HardLimitMicros,
	}); aErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording budget audit", true, nil)
		return
	}
	s.publishBudgetChange(r.Context(), orgID, created.ID, port.MutationUpsert)
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusCreated, dto)
}

// authorizeBudgetRead authorizes a budget read scoped to the ledger's own
// project (O-6): project-scoped FinOps viewers who can list a budget can
// also read it and its leases, while ORG-scope ledgers stay org-scoped.
func (s *Server) authorizeBudgetRead(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, dto budgetResourceDTO) bool {
	dbScope, err := mapBudgetScopeOpenAPIToDB(dto.ScopeTier)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return false
	}
	projID := s.resolveBudgetScopeProjectID(r.Context(), orgID, dbScope, dto.ScopeID)
	return s.authorize(w, r, sc, rbac.ActionBudgetRead, rbac.TargetScope{OrgID: orgID, ProjectID: projID})
}

// handleGetBudget returns one budget ledger (FEAT-038).
func (s *Server) handleGetBudget(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	budgetID := strings.TrimSpace(r.PathValue("budgetId"))
	if budgetID == "" || len(budgetID) > 128 {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	dto, err := s.loadBudgetResourceDTO(r.Context(), orgID, budgetID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return
	}
	if !s.authorizeBudgetRead(w, r, sc, orgID, dto) {
		return
	}
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusOK, dto)
}

// handleDeleteBudget retires a budget (FEAT-038, AC-038-03): the ledger row
// is deleted while usage_settlements are preserved. Refused (409) while
// holds or conserving lease slices remain.
func (s *Server) handleDeleteBudget(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	budgetID := strings.TrimSpace(r.PathValue("budgetId"))
	if budgetID == "" || len(budgetID) > 128 {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionBudgetWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	current, loadErr := s.loadBudgetResourceDTO(r.Context(), orgID, budgetID)
	if loadErr != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return
	}
	// SA-Low: DELETE carries the same If-Match precondition as PUT.
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if expectedVer != current.Version {
		writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "budget version conflict", false, nil)
		return
	}
	if err := s.ledgers.DeleteBudgetLedger(r.Context(), orgID, budgetID); err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
			return
		}
		if errors.Is(err, ledger.ErrInvalidStateTransition) {
			writeErrorEnvelope(w, r, http.StatusConflict, "conflict_error", "conflict_error", "budget cannot be deleted while holds or lease slices remain active", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting budget ledger", true, nil)
		return
	}
	if aErr := s.appendBudgetAudit(r.Context(), orgID, budgetID, port.MutationDelete, "budget.deleted", sc.Actor.PrincipalID, map[string]any{
		"scope_type":        current.ScopeTier,
		"scope_id":          current.ScopeID,
		"period_kind":       current.Period,
		"hard_limit_micros": current.HardLimitMicros,
	}); aErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording budget audit", true, nil)
		return
	}
	s.publishBudgetChange(r.Context(), orgID, budgetID, port.MutationDelete)
	w.WriteHeader(http.StatusNoContent)
}

// handleListBudgetLeases lists epoch-fenced lease slices for one budget
// (FEAT-037). Quarantined slices surface their honest recovery state.
func (s *Server) handleListBudgetLeases(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	budgetID := strings.TrimSpace(r.PathValue("budgetId"))
	if budgetID == "" || len(budgetID) > 128 {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	dto, err := s.loadBudgetResourceDTO(r.Context(), orgID, budgetID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget not found", false, nil)
		return
	}
	if !s.authorizeBudgetRead(w, r, sc, orgID, dto) {
		return
	}
	leases, err := s.ledgers.ListBudgetLeases(r.Context(), orgID, budgetID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing budget leases", true, nil)
		return
	}
	// O-5: bounded pages (limit default 100, max 500; offset pagination).
	limit := 100
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, aErr := parseNonNegativeInt(v)
		if aErr != nil || n < 1 || n > 500 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "limit must be an integer between 1 and 500", false, nil)
			return
		}
		limit = n
	}
	offset := 0
	if v := strings.TrimSpace(r.URL.Query().Get("offset")); v != "" {
		n, aErr := parseNonNegativeInt(v)
		if aErr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "offset must be a non-negative integer", false, nil)
			return
		}
		offset = n
	}
	hasMore := false
	page := leases
	if offset > len(page) {
		page = nil
	} else {
		page = page[offset:]
	}
	if len(page) > limit {
		hasMore = true
		page = page[:limit]
	}
	out := make([]budgetLeaseDTO, 0, len(page))
	for i := range page {
		out = append(out, toBudgetLeaseDTO(&page[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"leases": out, "has_more": hasMore})
}

// --- Conditional pricing preview (FEAT-040) ---

type calcPreviewRequest struct {
	DeploymentID     string `json:"deployment_id"`
	ServiceTier      string `json:"service_tier"`
	ContextTokens    int64  `json:"context_tokens"`
	ContextCeiling   *int64 `json:"context_ceiling,omitempty"`
	InputTokens      uint64 `json:"input_tokens"`
	OutputTokens     uint64 `json:"output_tokens"`
	CacheReadTokens  uint64 `json:"cache_read_tokens"`
	CacheRead1H      bool   `json:"cache_read_1h,omitempty"`
	CacheWriteTokens uint64 `json:"cache_write_tokens"`
	CacheWriteTTL    string `json:"cache_write_ttl,omitempty"`
	ReasoningTokens  uint64 `json:"reasoning_tokens"`
}

type calcPreviewLineDTO struct {
	UnitKind    string `json:"unit_kind"`
	Units       uint64 `json:"units"`
	RatePicoStr string `json:"rate_pico_str"`
	CostPicoStr string `json:"cost_pico_str"`
	ContextMin  int64  `json:"min_context_tokens"`
}

type calcPreviewResponse struct {
	DeploymentID     string               `json:"deployment_id"`
	ServiceTier      string               `json:"service_tier"`
	Lines            []calcPreviewLineDTO `json:"lines"`
	TotalCostPicoStr string               `json:"total_cost_pico_str"`
	TotalCostMicros  *int64               `json:"total_cost_micros"`
	HoldMicros       *int64               `json:"hold_micros,omitempty"`
}

// handleFinOpsCalcPreview evaluates conditional multi-tier pricing against
// the deployment's effective rate-card version (FEAT-040): exact bracket
// settlement plus the conservative upper-cliff hold when a context ceiling
// is supplied. Overlapping brackets fail 422 overlapping_pricing_tiers.
func (s *Server) handleFinOpsCalcPreview(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req calcPreviewRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	deploymentID := strings.TrimSpace(req.DeploymentID)
	if deploymentID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "deployment_id is required", false, nil)
		return
	}
	tier := pricing.ServiceTier(strings.ToUpper(strings.TrimSpace(req.ServiceTier)))
	if !pricing.ValidServiceTier(tier) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid service_tier", false, nil)
		return
	}
	if s.catalog == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ledger_unavailable", "upstream_error", "pricing catalog unavailable", true, nil)
		return
	}
	versions, _, err := s.catalog.ListRateCardVersions(r.Context(), orgID, catalog.ListRateCardsFilter{
		DeploymentID: deploymentID, Limit: 50,
	})
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading rate card versions", true, nil)
		return
	}
	now := s.nowMs()
	var active *catalog.RateCardVersion
	for _, v := range versions {
		if v.EffectiveFromMs > now {
			continue
		}
		if v.EffectiveUntilMs != nil && now >= *v.EffectiveUntilMs {
			continue
		}
		if active == nil || v.EffectiveFromMs > active.EffectiveFromMs {
			active = v
		}
	}
	if active == nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "model_pricing_unconfigured", "invalid_request_error", "no effective rate card version for deployment", false, nil)
		return
	}
	tiers := make([]pricing.RateTierV3, 0, len(active.Tiers))
	for _, row := range active.Tiers {
		tiers = append(tiers, row.ToPricing())
	}
	posture := pricing.ZeroCostPosture(strings.ToUpper(strings.TrimSpace(active.ZeroCostPosture)))
	if err := pricing.ValidateConditionalTiers(tiers, posture); err != nil {
		if errors.Is(err, pricing.ErrOverlappingPricingTiers) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "overlapping_pricing_tiers", "invalid_request_error", "overlapping context brackets in effective rate card", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_rate_card", "invalid_request_error", "effective rate card is invalid", false, nil)
		return
	}
	condReq := pricing.ConditionalCostRequest{
		ServiceTier:      tier,
		ContextTokens:    req.ContextTokens,
		InputTokens:      req.InputTokens,
		OutputTokens:     req.OutputTokens,
		CacheReadTokens:  req.CacheReadTokens,
		CacheRead1H:      req.CacheRead1H,
		CacheWriteTokens: req.CacheWriteTokens,
		CacheWriteTTL:    pricing.CacheWriteTTLMode(strings.ToUpper(strings.TrimSpace(req.CacheWriteTTL))),
		ReasoningTokens:  req.ReasoningTokens,
	}
	cost, err := pricing.EvaluateConditionalCost(tiers, posture, condReq)
	if err != nil {
		if errors.Is(err, pricing.ErrModelPricingUnconfigured) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "model_pricing_unconfigured", "invalid_request_error", "deployment pricing is unconfigured", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "conditional pricing evaluation failed", false, nil)
		return
	}
	resp := calcPreviewResponse{
		DeploymentID:     deploymentID,
		ServiceTier:      string(tier),
		Lines:            []calcPreviewLineDTO{},
		TotalCostPicoStr: cost.TotalPicos.String(),
	}
	if micros, rem := picoMicrosRem(cost.TotalPicos); rem == 0 {
		resp.TotalCostMicros = &micros
	}
	for _, line := range cost.Lines {
		resp.Lines = append(resp.Lines, calcPreviewLineDTO{
			UnitKind:    string(line.UnitKind),
			Units:       line.Units,
			RatePicoStr: line.RatePicos.String(),
			CostPicoStr: line.CostPicos.String(),
			ContextMin:  line.ContextMin,
		})
	}
	if req.ContextCeiling != nil {
		hold, hErr := pricing.ConservativeHoldMicros(tiers, posture, condReq, *req.ContextCeiling)
		if hErr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "conservative hold evaluation failed", false, nil)
			return
		}
		resp.HoldMicros = &hold
	}
	writeJSON(w, http.StatusOK, resp)
}
