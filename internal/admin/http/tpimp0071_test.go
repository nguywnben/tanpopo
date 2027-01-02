// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TestTPIMP0071BudgetLifecycleAndLeases proves the FEAT-038 lifecycle over
// HTTP: scope-ceiling denial (403 scope_ceiling_forbidden), invalid
// thresholds (422), create/get, lease listing with quarantined state, and
// delete preserving the row's settlements (handler-level; ledger delete
// semantics are proven in internal/finops/ledger).
func TestTPIMP0071BudgetLifecycleAndLeases(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP71 Budgets", "tp71-proj-a")
	ctx := context.Background()

	// ORG ceiling MONTHLY 1,000,000 micros (via legacy PUT path).
	if recOrg := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/budgets/bgt_tp71_org", ownerCookie, boot.CSRFToken, FormatETag(1), map[string]any{
		"scope_tier": "ORGANIZATION", "scope_id": boot.OrgID,
		"period": "MONTHLY", "hard_limit_micros": 1_000_000,
		"soft_warning_percents": []int{80},
	}); recOrg.Code != http.StatusCreated && recOrg.Code != http.StatusOK {
		t.Fatalf("PUT org budget code=%d body=%s", recOrg.Code, recOrg.Body.String())
	}

	// Child above parent ceiling -> 403 scope_ceiling_forbidden.
	recOver := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/budgets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"scope_tier": "PROJECT", "scope_id": boot.ProjectID,
		"period": "MONTHLY", "hard_limit_micros": 2_000_000,
		"soft_warning_percents": []int{80},
	})
	if recOver.Code != http.StatusForbidden || !strings.Contains(recOver.Body.String(), "scope_ceiling_forbidden") {
		t.Fatalf("over-ceiling create code=%d body=%s, want 403 scope_ceiling_forbidden", recOver.Code, recOver.Body.String())
	}

	// Malformed thresholds -> 422 invalid_budget_thresholds.
	recThresh := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/budgets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"scope_tier": "PROJECT", "scope_id": boot.ProjectID,
		"period": "MONTHLY", "hard_limit_micros": 500_000,
		"soft_warning_percents": []int{0, 101},
	})
	if recThresh.Code != http.StatusUnprocessableEntity || !strings.Contains(recThresh.Body.String(), "invalid_budget_thresholds") {
		t.Fatalf("bad thresholds code=%d body=%s, want 422 invalid_budget_thresholds", recThresh.Code, recThresh.Body.String())
	}

	// Within ceiling -> 201.
	recCreate := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/budgets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"scope_tier": "PROJECT", "scope_id": boot.ProjectID,
		"period": "MONTHLY", "hard_limit_micros": 500_000,
		"soft_warning_percents": []int{80},
	})
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("POST budget code=%d body=%s, want 201", recCreate.Code, recCreate.Body.String())
	}
	var created budgetResourceDTO
	mustDecodeJSON(t, recCreate.Body.Bytes(), &created)
	if created.ID == "" || created.HardLimitMicros != 500_000 {
		t.Fatalf("created budget malformed: %+v", created)
	}

	// Duplicate POST for same scope/period -> 409 (SA Low: no silent upsert).
	recDup := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/budgets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"scope_tier": "PROJECT", "scope_id": boot.ProjectID,
		"period": "MONTHLY", "hard_limit_micros": 500_000,
		"soft_warning_percents": []int{80},
	})
	if recDup.Code != http.StatusConflict {
		t.Fatalf("duplicate POST code=%d body=%s, want 409", recDup.Code, recDup.Body.String())
	}

	// GET one -> 200.
	recGet := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/budgets/"+created.ID, ownerCookie, boot.CSRFToken, "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET budget code=%d body=%s", recGet.Code, recGet.Body.String())
	}

	// Grant + fence a pod lease through the ledger service, then list it.
	grantPicos, err := fixedpoint.FromUint64(100_000).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatalf("pico grant: %v", err)
	}
	if _, err := h.srv.ledgers.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: boot.OrgID, LedgerID: created.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_tp71",
		GrantedPicos: grantPicos, TTLms: 60_000,
	}); err != nil {
		t.Fatalf("GrantBudgetLease: %v", err)
	}
	if _, err := h.srv.ledgers.FenceBudgetLease(ctx, boot.OrgID, created.ID, ledger.LeaseHolderPod, "pod_tp71", 60_000); err != nil {
		t.Fatalf("FenceBudgetLease: %v", err)
	}
	recLeases := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/budgets/"+created.ID+"/leases", ownerCookie, boot.CSRFToken, "", nil)
	if recLeases.Code != http.StatusOK {
		t.Fatalf("GET leases code=%d body=%s", recLeases.Code, recLeases.Body.String())
	}
	var leasesBody struct {
		Leases []budgetLeaseDTO `json:"leases"`
	}
	mustDecodeJSON(t, recLeases.Body.Bytes(), &leasesBody)
	if len(leasesBody.Leases) != 1 {
		t.Fatalf("leases = %d, want 1: %s", len(leasesBody.Leases), recLeases.Body.String())
	}
	lease0 := leasesBody.Leases[0]
	if lease0.State != ledger.LeaseStateExpiredUncertainQuarantined || lease0.FencingEpoch != 1 {
		t.Fatalf("lease0 = %+v, want quarantined epoch 1", lease0)
	}
	if lease0.QuarantinedPicos == "" || lease0.QuarantinedPicos == "0" {
		t.Fatalf("quarantined_picos must carry exposure: %+v", lease0)
	}

	// DELETE refused while quarantined slice conserves (409), then resolve
	// via 0-egress proof through the ledger and delete succeeds (204).
	recDelBlocked := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/budgets/"+created.ID, ownerCookie, boot.CSRFToken, FormatETag(created.Version), nil)
	if recDelBlocked.Code != http.StatusConflict {
		t.Fatalf("DELETE with quarantined lease code=%d body=%s, want 409", recDelBlocked.Code, recDelBlocked.Body.String())
	}
	key := ledger.LeaseKey{OrgID: boot.OrgID, LedgerID: created.ID, HolderKind: ledger.LeaseHolderPod, HolderID: "pod_tp71", Epoch: 1}
	if _, err := h.srv.ledgers.ResolveQuarantinedLease(ctx, key, true); err != nil {
		t.Fatalf("ResolveQuarantinedLease: %v", err)
	}
	// DELETE without If-Match -> 428 (SA Low precondition).
	recNoMatch := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/budgets/"+created.ID, ownerCookie, boot.CSRFToken, "", nil)
	if recNoMatch.Code != http.StatusPreconditionRequired {
		t.Fatalf("DELETE without If-Match code=%d body=%s, want 428", recNoMatch.Code, recNoMatch.Body.String())
	}
	recDel := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/budgets/"+created.ID, ownerCookie, boot.CSRFToken, FormatETag(created.Version), nil)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE budget code=%d body=%s, want 204", recDel.Code, recDel.Body.String())
	}
	// Cross-tenant / unknown budget leases never disclose (404).
	recUnknown := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/budgets/bgt_does_not_exist/leases", ownerCookie, boot.CSRFToken, "", nil)
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("unknown budget leases code=%d, want 404", recUnknown.Code)
	}
	// Sanity: error envelope shape decodes.
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recOver.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
}

// TestTPIMP0071ParentCeilingFailsClosedOnLookupError is the SA-M1/R-5
// regression: a failing parent lookup propagates an error instead of
// silently skipping the scope-ceiling check (fail-open).
func TestTPIMP0071ParentCeilingFailsClosedOnLookupError(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	// Close immediately so every query fails with a non-ErrNoRows error.
	_ = db.Close()
	srv := &Server{db: db, dialect: port.DialectSQLite}
	if _, _, err := srv.parentBudgetLedger(ctx, "org_x", ledger.ScopeEnv, "env_x", ledger.PeriodMonthly, 0); err == nil {
		t.Fatalf("parentBudgetLedger must fail closed on lookup error")
	}
	if _, _, err := srv.parentBudgetLedger(ctx, "org_x", ledger.ScopeVirtualKey, "vky_x", ledger.PeriodMonthly, 0); err == nil {
		t.Fatalf("parentBudgetLedger (VK) must fail closed on lookup error")
	}
}
