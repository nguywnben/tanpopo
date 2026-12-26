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
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/finops/reconcile"
	"github.com/nguywnben/tanpopo/internal/finops/rollup"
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

// --- TP-IMP-0072 (DOM-06 Part 2): rollups, seals, reconciliation ---

func (s *Server) finopsReconcileSvc() *reconcile.Service {
	svc, _ := reconcile.NewServiceWithDialect(s.db, s.dialect, s.nowMs)
	return svc
}

func (s *Server) finopsRollupAgg() *rollup.Aggregator {
	agg, _ := rollup.NewAggregatorWithDialect(s.db, s.dialect, s.nowMs)
	return agg
}

// parseRequiredWindow parses RFC3339 from/to query params as a half-open
// [from,to) window; missing, malformed, or empty windows fail 400
// invalid_time_window (AC-039-03).
func parseRequiredWindow(w http.ResponseWriter, r *http.Request) (int64, int64, bool) {
	rawFrom := strings.TrimSpace(r.URL.Query().Get("from"))
	rawTo := strings.TrimSpace(r.URL.Query().Get("to"))
	if rawFrom == "" || rawTo == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_time_window", "invalid_request_error", "from and to are required RFC3339 date-times", false, nil)
		return 0, 0, false
	}
	fromT, errFrom := time.Parse(time.RFC3339Nano, rawFrom)
	toT, errTo := time.Parse(time.RFC3339Nano, rawTo)
	if errFrom != nil || errTo != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_time_window", "invalid_request_error", "from and to must be RFC3339 date-times", false, nil)
		return 0, 0, false
	}
	fromMs, toMs := fromT.UTC().UnixMilli(), toT.UTC().UnixMilli()
	if fromMs >= toMs {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_time_window", "invalid_request_error", "from must be before to", false, nil)
		return 0, 0, false
	}
	return fromMs, toMs, true
}

type usageRollupDTO struct {
	ProjectID             string `json:"project_id"`
	EnvID                 string `json:"env_id"`
	VirtualKeyID          string `json:"virtual_key_id"`
	LogicalModelSlug      string `json:"logical_model_slug"`
	BucketStartMs         int64  `json:"bucket_start_ms"`
	BillingPeriodRefMs    int64  `json:"billing_period_ref_ms"`
	RequestCount          int64  `json:"request_count"`
	ExactMicroUSD         int64  `json:"exact_micro_usd"`
	ExactPicos            string `json:"exact_picos"`
	EstimatedMicroUSD     int64  `json:"estimated_micro_usd"`
	EstimatedPicos        string `json:"estimated_picos"`
	UnreconciledMicroUSD  int64  `json:"unreconciled_micro_usd"`
	UnreconciledPicos     string `json:"unreconciled_picos"`
	TotalPicos            string `json:"total_cost_picos"`
	UnmeteredRequestCount int64  `json:"unmetered_request_count"`
	InputTokensSum        int64  `json:"input_tokens_sum"`
	OutputTokensSum       int64  `json:"output_tokens_sum"`
}

func toUsageRollupDTO(r rollup.HourlyRow) usageRollupDTO {
	return usageRollupDTO{
		ProjectID: r.ProjectID, EnvID: r.EnvID, VirtualKeyID: r.VirtualKeyID,
		LogicalModelSlug: r.LogicalModelSlug, BucketStartMs: r.BucketStartMs,
		BillingPeriodRefMs: r.BillingPeriodRefMs, RequestCount: r.RequestCount,
		ExactMicroUSD: r.ExactMicroUSD, ExactPicos: r.ExactPicos,
		EstimatedMicroUSD: r.EstimatedMicroUSD, EstimatedPicos: r.EstimatedPicos,
		UnreconciledMicroUSD: r.UnreconciledMicroUSD, UnreconciledPicos: r.UnreconciledPicos,
		TotalPicos: r.TotalPicos, UnmeteredRequestCount: r.UnmeteredRequestCount,
		InputTokensSum: r.InputTokensSum, OutputTokensSum: r.OutputTokensSum,
	}
}

// handleListUsageRollups returns watermarked hourly rollups unioned with
// the live settlement tail (FEAT-039, BR-039-03): zero pico drift.
func (s *Server) handleListUsageRollups(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	fromMs, toMs, okWin := parseRequiredWindow(w, r)
	if !okWin {
		return
	}
	tzName := strings.TrimSpace(r.URL.Query().Get("billing_timezone"))
	if tzName == "" {
		tzName = "UTC"
	}
	if _, err := rollup.LoadBillingTimezone(tzName); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_iana_timezone", "invalid_request_error", "billing_timezone must be an IANA timezone", false, nil)
		return
	}
	rows, err := s.finopsRollupAgg().QueryUnion(r.Context(), orgID, fromMs, toMs, tzName)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed querying usage rollups", true, nil)
		return
	}
	if !actorHasOrgScopeBinding(sc.Actor, orgID) {
		allowed := map[string]bool{}
		for _, pid := range actorProjectIDs(sc.Actor, orgID) {
			allowed[pid] = true
		}
		filtered := make([]rollup.HourlyRow, 0, len(rows))
		for _, row := range rows {
			if allowed[row.ProjectID] {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	out := make([]usageRollupDTO, 0, len(rows))
	for i := range rows {
		out = append(out, toUsageRollupDTO(rows[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

type aggregateRollupsRequest struct {
	From            string `json:"from"`
	To              string `json:"to"`
	BillingTimezone string `json:"billing_timezone,omitempty"`
}

// handleAggregateUsageRollups folds settlements into hourly rollups and
// advances watermarks, pre-minting next-period ledgers inside the T-1h
// rollover horizon (FEAT-039).
func (s *Server) handleAggregateUsageRollups(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req aggregateRollupsRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	fromT, errFrom := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.From))
	toT, errTo := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.To))
	if errFrom != nil || errTo != nil || fromT.UTC().UnixMilli() >= toT.UTC().UnixMilli() {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_time_window", "invalid_request_error", "from must be an RFC3339 time before to", false, nil)
		return
	}
	tzName := strings.TrimSpace(req.BillingTimezone)
	if tzName == "" {
		tzName = "UTC"
	}
	if _, err := rollup.LoadBillingTimezone(tzName); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_iana_timezone", "invalid_request_error", "billing_timezone must be an IANA timezone", false, nil)
		return
	}
	agg := s.finopsRollupAgg()
	minted, mErr := agg.EnsureNextPeriodLedgers(r.Context(), orgID, tzName, s.nowMs())
	if mErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed rolling budget periods", true, nil)
		return
	}
	buckets, aErr := agg.AggregateRangeForOrg(r.Context(), orgID, fromT.UTC().UnixMilli(), toT.UTC().UnixMilli())
	if aErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed aggregating usage rollups", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"buckets": buckets, "periods_minted": minted,
		"billing_timezone": tzName,
		"from_ms":          fromT.UTC().UnixMilli(), "to_ms": toT.UTC().UnixMilli(),
	})
}

type periodSealDTO struct {
	ID                       string `json:"id"`
	LedgerID                 string `json:"ledger_id"`
	PeriodStartMs            int64  `json:"period_start_ms"`
	PeriodEndMs              int64  `json:"period_end_ms"`
	BillingTimezone          string `json:"billing_timezone"`
	SettledActualPicos       string `json:"settled_actual_picos"`
	SettledEstimatedPicos    string `json:"settled_estimated_picos"`
	SettledUnreconciledPicos string `json:"settled_unreconciled_picos"`
	TotalCostPicos           string `json:"total_cost_picos"`
	SettlementRowCount       int64  `json:"settlement_row_count"`
	State                    string `json:"state"`
	ReceiptJCSJSON           string `json:"receipt_jcs_json"`
	ReceiptJCSHA256          string `json:"receipt_jcs_sha256"`
	KeyID                    string `json:"ed25519_key_id"`
	SignatureB64             string `json:"ed25519_sig_b64"`
	SealedByPrincipalID      string `json:"sealed_by_principal_id"`
	SealedAtMs               int64  `json:"sealed_at_ms"`
}

func toPeriodSealDTO(seal *reconcile.PeriodSeal) periodSealDTO {
	return periodSealDTO{
		ID: seal.ID, LedgerID: seal.LedgerID, PeriodStartMs: seal.PeriodStartMs,
		PeriodEndMs: seal.PeriodEndMs, BillingTimezone: seal.BillingTimezone,
		SettledActualPicos: seal.SettledActualPicos, SettledEstimatedPicos: seal.SettledEstimatedPicos,
		SettledUnreconciledPicos: seal.SettledUnreconciledPicos, TotalCostPicos: seal.TotalCostPicos,
		SettlementRowCount: seal.SettlementRowCount, State: seal.State,
		ReceiptJCSJSON: seal.ReceiptJCSJSON, ReceiptJCSHA256: seal.ReceiptJCSHA256,
		KeyID: seal.KeyID, SignatureB64: seal.SignatureB64,
		SealedByPrincipalID: seal.SealedByPrincipalID, SealedAtMs: seal.SealedAtMs,
	}
}

// handleListUsageReceipts lists signed period seals (FEAT-042).
func (s *Server) handleListUsageReceipts(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	// SA-M1: seal totals are org-wide financial figures; project-scoped
	// readers must not list other projects' seals (variances precedent).
	if !actorHasOrgScopeBinding(sc.Actor, orgID) {
		writeErrorEnvelope(w, r, http.StatusForbidden, "permission_error", "permission_error", "period seals require an organization-scoped FinOps binding", false, nil)
		return
	}
	seals, err := s.finopsReconcileSvc().ListSeals(r.Context(), orgID, strings.TrimSpace(r.URL.Query().Get("ledger_id")))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing period seals", true, nil)
		return
	}
	out := make([]periodSealDTO, 0, len(seals))
	for i := range seals {
		out = append(out, toPeriodSealDTO(&seals[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

type generateReceiptRequest struct {
	LedgerID string `json:"ledger_id"`
}

// handleGenerateUsageReceipt seals one ledger period with the
// configured witness signer (FEAT-042). Fences: pending holds/escrows
// 409 pending_final_settlements; unreviewed unreconciled spend 409
// unreviewed_unreconciled_spend; re-sealing 409 period_seal_immutable.
func (s *Server) handleGenerateUsageReceipt(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req generateReceiptRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	ledgerID := strings.TrimSpace(req.LedgerID)
	if ledgerID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "ledger_id is required", false, nil)
		return
	}
	if s.witnessSigner == nil || len(s.witnessSigner.PrivateKey) == 0 {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "signing_unavailable", "upstream_error", "period seal signing key is not configured", true, nil)
		return
	}
	seal, err := s.finopsReconcileSvc().SealPeriod(r.Context(), reconcile.SealRequest{
		OrgID: orgID, LedgerID: ledgerID, PrincipalID: sc.Actor.PrincipalID,
		KeyID: s.witnessSigner.KeyID, PrivateKey: s.witnessSigner.PrivateKey,
	})
	if err != nil {
		switch {
		case errors.Is(err, reconcile.ErrPendingFinalSettlements):
			writeErrorEnvelope(w, r, http.StatusConflict, "pending_final_settlements", "conflict_error", "active holds or escrows still carry this period", false, nil)
		case errors.Is(err, reconcile.ErrUnreviewedUnreconciledSpend):
			writeErrorEnvelope(w, r, http.StatusConflict, "unreviewed_unreconciled_spend", "conflict_error", "unreconciled settlements remain in this period", false, nil)
		case errors.Is(err, reconcile.ErrSealImmutable):
			writeErrorEnvelope(w, r, http.StatusConflict, "period_seal_immutable", "conflict_error", "period already sealed", false, nil)
		case errors.Is(err, reconcile.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "budget ledger not found", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed sealing billing period", true, nil)
		}
		return
	}
	writeJSON(w, http.StatusCreated, toPeriodSealDTO(seal))
}

type verifyReceiptRequest struct {
	SealID         string `json:"seal_id,omitempty"`
	ReceiptJCSJSON string `json:"receipt_jcs_json,omitempty"`
	SignatureB64   string `json:"ed25519_sig_b64,omitempty"`
}

// handleVerifyUsageReceipt verifies a seal signature against the
// configured witness public key (FEAT-042). Stored seals verify by id;
// detached receipts verify from the supplied JCS + signature.
func (s *Server) handleVerifyUsageReceipt(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req verifyReceiptRequest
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
	if s.witnessSigner == nil || len(s.witnessSigner.PrivateKey) == 0 {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "signing_unavailable", "upstream_error", "period seal verification key is not configured", true, nil)
		return
	}
	receipt := strings.TrimSpace(req.ReceiptJCSJSON)
	sigB64 := strings.TrimSpace(req.SignatureB64)
	sealID := strings.TrimSpace(req.SealID)
	if sealID != "" {
		seal, err := s.finopsReconcileSvc().GetSeal(r.Context(), orgID, sealID)
		if errors.Is(err, reconcile.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "period seal not found", false, nil)
			return
		}
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading period seal", true, nil)
			return
		}
		receipt = seal.ReceiptJCSJSON
		sigB64 = seal.SignatureB64
	}
	if receipt == "" || sigB64 == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "seal_id or receipt_jcs_json with ed25519_sig_b64 is required", false, nil)
		return
	}
	pub := reconcile.SealPublicKey(s.witnessSigner.PrivateKey)
	if sealID != "" {
		// Stored seals recompute period totals (SA-M2): a settlement
		// inserted after sealing fails merkle_root_mismatch even
		// though the stored signature still verifies.
		if err := s.finopsReconcileSvc().VerifyStoredSeal(r.Context(), orgID, sealID, pub); err != nil {
			switch {
			case errors.Is(err, reconcile.ErrMerkleMismatch):
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "merkle_root_mismatch", "invalid_request_error", "period seal totals no longer match recomputation", false, nil)
			case errors.Is(err, reconcile.ErrInvalidSignature):
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_signature", "invalid_request_error", "period seal signature verification failed", false, nil)
			default:
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying period seal", true, nil)
			}
			return
		}
	} else if err := reconcile.VerifyReceipt([]byte(receipt), sigB64, pub); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_signature", "invalid_request_error", "period seal signature verification failed", false, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valid": true, "seal_id": sealID, "ed25519_key_id": s.witnessSigner.KeyID,
	})
}

type reconcileInvoiceRequest struct {
	VendorKind           string `json:"vendor_kind"`
	InvoicePeriodStartMs int64  `json:"invoice_period_start_ms"`
	InvoicePeriodEndMs   int64  `json:"invoice_period_end_ms"`
	MaturityWindow       string `json:"maturity_window"`
	SourceCSV            string `json:"source_csv"`
}

type invoiceImportDTO struct {
	ID                   string `json:"id"`
	VendorKind           string `json:"vendor_kind"`
	InvoicePeriodStartMs int64  `json:"invoice_period_start_ms"`
	InvoicePeriodEndMs   int64  `json:"invoice_period_end_ms"`
	MaturityWindow       string `json:"maturity_window"`
	SourceSHA256         string `json:"source_sha256"`
	VendorTotalPicos     string `json:"vendor_total_picos"`
	GatewayTotalPicos    string `json:"gateway_total_picos"`
	VarianceLineCount    int    `json:"variance_line_count"`
	FlaggedLineCount     int    `json:"flagged_line_count"`
	State                string `json:"state"`
	CreatedAtMs          int64  `json:"created_at_ms"`
}

func toInvoiceImportDTO(imp *reconcile.Import) invoiceImportDTO {
	return invoiceImportDTO{
		ID: imp.ID, VendorKind: imp.VendorKind, InvoicePeriodStartMs: imp.PeriodStartMs,
		InvoicePeriodEndMs: imp.PeriodEndMs, MaturityWindow: imp.MaturityWindow,
		SourceSHA256: imp.SourceSHA256, VendorTotalPicos: imp.VendorTotalPicos,
		GatewayTotalPicos: imp.GatewayTotalPicos, VarianceLineCount: imp.VarianceLineCount,
		FlaggedLineCount: imp.FlaggedLineCount, State: imp.State, CreatedAtMs: imp.CreatedAtMs,
	}
}

// handleReconcileInvoice imports one offline vendor invoice (FEAT-043).
// Gateway settlements are never mutated (BRULE-017).
func (s *Server) handleReconcileInvoice(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req reconcileInvoiceRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	imp, err := s.finopsReconcileSvc().ImportInvoice(r.Context(), reconcile.ImportRequest{
		OrgID: orgID, VendorKind: strings.TrimSpace(req.VendorKind),
		PeriodStartMs: req.InvoicePeriodStartMs, PeriodEndMs: req.InvoicePeriodEndMs,
		MaturityWindow: strings.TrimSpace(req.MaturityWindow),
		SourceCSV:      []byte(req.SourceCSV), PrincipalID: sc.Actor.PrincipalID,
	})
	if err != nil {
		switch {
		case errors.Is(err, reconcile.ErrMalformedInvoice):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "malformed_invoice_file", "invalid_request_error", "vendor invoice file is malformed", false, nil)
		case errors.Is(err, reconcile.ErrInvoiceImportConflict):
			writeErrorEnvelope(w, r, http.StatusConflict, "invoice_import_conflict", "conflict_error", "identical source was already imported under a different vendor kind or invoice period", false, nil)
		case errors.Is(err, reconcile.ErrInvalidInput):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "vendor_kind, invoice period, maturity_window and source_csv are required and must be valid", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed importing vendor invoice", true, nil)
		}
		return
	}
	writeJSON(w, http.StatusCreated, toInvoiceImportDTO(imp))
}

type varianceLineDTO struct {
	ID                  string `json:"id"`
	ImportID            string `json:"import_id"`
	LogicalModelSlug    string `json:"logical_model_slug"`
	UsageDateUTC        string `json:"usage_date_utc"`
	GatewaySettledPicos string `json:"gateway_settled_picos"`
	VendorBilledPicos   string `json:"vendor_billed_picos"`
	VarianceIsNegative  bool   `json:"variance_is_negative"`
	VariancePicosMag    string `json:"variance_picos_mag"`
	VarianceBps         int64  `json:"variance_bps"`
	ReconciliationState string `json:"reconciliation_state"`
	CreatedAtMs         int64  `json:"created_at_ms"`
}

// handleListUsageVariances lists invoice variance lines (FEAT-043).
// Variance aggregates are org-wide (model/date), so project-scoped
// actors without an org binding are denied rather than shown partial
// org totals.
func (s *Server) handleListUsageVariances(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionBudgetRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	if !actorHasOrgScopeBinding(sc.Actor, orgID) {
		writeErrorEnvelope(w, r, http.StatusForbidden, "permission_error", "permission_error", "invoice variances require an organization-scoped FinOps binding", false, nil)
		return
	}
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
	lines, err := s.finopsReconcileSvc().ListVariances(r.Context(), orgID,
		strings.TrimSpace(r.URL.Query().Get("import_id")),
		strings.TrimSpace(r.URL.Query().Get("state")), limit, offset)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing invoice variances", true, nil)
		return
	}
	out := make([]varianceLineDTO, 0, len(lines))
	for _, l := range lines {
		out = append(out, varianceLineDTO{
			ID: l.ID, ImportID: l.ImportID, LogicalModelSlug: l.ModelSlug,
			UsageDateUTC: l.DateUTC, GatewaySettledPicos: l.GatewaySettledPicos,
			VendorBilledPicos: l.VendorBilledPicos, VarianceIsNegative: l.VarianceIsNegative,
			VariancePicosMag: l.VariancePicosMag, VarianceBps: l.VarianceBps,
			ReconciliationState: l.State, CreatedAtMs: l.CreatedAtMs,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}
