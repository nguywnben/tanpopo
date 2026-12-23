// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
)

func insertSettlement0072(t *testing.T, h *part2Harness, bootOrg, proj, env, id string, settledAt, billingRef int64, vkey, accuracy, costCenter string, feeBps int64, micros int64) {
	t.Helper()
	cc := any(nil)
	if costCenter != "" {
		cc = costCenter
	}
	picos := fmt.Sprintf("%032d%06d", micros, 0)
	_, err := h.st.RawDB().ExecContext(context.Background(), `
		INSERT INTO usage_settlements (
			id, settled_at_ms, billing_period_ref_ms, request_id, org_id, project_id, env_id, virtual_key_id,
			cost_center, plane, logical_model_slug, billing_mode, usage_accuracy,
			platform_fee_bps, total_cost_picos, total_cost_micros, total_cost_pico_rem
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'PROVIDER', 'gpt-4o', 'COMMERCIAL_API', ?, ?, ?, ?, 0)`,
		id, settledAt, billingRef, "req_"+id, bootOrg, proj, env, vkey, cc, accuracy, feeBps, picos, micros)
	if err != nil {
		t.Fatalf("insert settlement %s: %v", id, err)
	}
}

func rfc3339Ms(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// TestTPIMP0072FinOpsPart2Surfaces proves the DOM-06 Part 2 admin surface:
// half-open chargeback windows (FND-005), watermarked rollups, signed
// period seals with fences, invoice variance import, and FOCUS 1.1 export.
func TestTPIMP0072FinOpsPart2Surfaces(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP72 FinOps", "tp72-proj")
	now := h.fk.Now().UTC().UnixMilli()
	periodStart, periodEnd := computePeriodWindowMs(now, "MONTHLY")

	// Settlement inside the window (cost-center tagged) and one exactly
	// at `to` (must be excluded by the half-open window).
	insertSettlement0072(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, "set72_a", periodStart+1000, periodStart, "vky_1", "EXACT", "cc-1", 1000, 7000)
	insertSettlement0072(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, "set72_b", periodEnd, periodStart, "vky_1", "EXACT", "cc-1", 0, 999)

	// Half-open summary: [from,to) excludes the boundary settlement.
	sumPath := fmt.Sprintf("/admin/v1/usage/summary?group_by=project&from=%s&to=%s",
		rfc3339Ms(periodStart), rfc3339Ms(periodEnd))
	recSum := h.doAuthedCookie(t, http.MethodGet, sumPath, ownerCookie, boot.CSRFToken, "", nil)
	if recSum.Code != http.StatusOK {
		t.Fatalf("summary code=%d body=%s", recSum.Code, recSum.Body.String())
	}
	if !strings.Contains(recSum.Body.String(), "7000") || strings.Contains(recSum.Body.String(), "7999") {
		t.Fatalf("half-open summary drifted (closed-interval skew): %s", recSum.Body.String())
	}
	// from >= to -> 400 invalid_time_window (AC-039-03).
	badPath := fmt.Sprintf("/admin/v1/usage/summary?group_by=project&from=%s&to=%s",
		rfc3339Ms(periodStart), rfc3339Ms(periodStart))
	recBad := h.doAuthedCookie(t, http.MethodGet, badPath, ownerCookie, boot.CSRFToken, "", nil)
	if recBad.Code != http.StatusBadRequest || !strings.Contains(recBad.Body.String(), "invalid_time_window") {
		t.Fatalf("from>=to code=%d body=%s, want 400 invalid_time_window", recBad.Code, recBad.Body.String())
	}

	// Watermarked rollup fold + union read.
	recAgg := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/rollups:aggregate", ownerCookie, boot.CSRFToken, "", map[string]any{
		"from": rfc3339Ms(periodStart), "to": rfc3339Ms(periodEnd), "billing_timezone": "UTC",
	})
	if recAgg.Code != http.StatusOK {
		t.Fatalf("aggregate code=%d body=%s", recAgg.Code, recAgg.Body.String())
	}
	recRoll := h.doAuthedCookie(t, http.MethodGet,
		fmt.Sprintf("/admin/v1/usage/rollups?from=%s&to=%s&billing_timezone=UTC", rfc3339Ms(periodStart), rfc3339Ms(periodEnd)),
		ownerCookie, boot.CSRFToken, "", nil)
	if recRoll.Code != http.StatusOK || !strings.Contains(recRoll.Body.String(), "7000000") {
		t.Fatalf("rollups code=%d body=%s, want 200 with 7000-micro pico total", recRoll.Code, recRoll.Body.String())
	}
	// Invalid IANA timezone -> 422.
	recTZ := h.doAuthedCookie(t, http.MethodGet,
		fmt.Sprintf("/admin/v1/usage/rollups?from=%s&to=%s&billing_timezone=Not/AZone", rfc3339Ms(periodStart), rfc3339Ms(periodEnd)),
		ownerCookie, boot.CSRFToken, "", nil)
	if recTZ.Code != http.StatusUnprocessableEntity || !strings.Contains(recTZ.Body.String(), "invalid_iana_timezone") {
		t.Fatalf("bad tz code=%d body=%s, want 422 invalid_iana_timezone", recTZ.Code, recTZ.Body.String())
	}

	// FOCUS 1.1 CSV export: provider + fee == total identity in picos.
	recFocus := h.doAuthedCookie(t, http.MethodGet,
		fmt.Sprintf("/admin/v1/usage/export?format=focus_1_1_csv&from=%s&to=%s", rfc3339Ms(periodStart), rfc3339Ms(periodEnd)),
		ownerCookie, boot.CSRFToken, "", nil)
	if recFocus.Code != http.StatusOK || !strings.Contains(recFocus.Body.String(), "x_TanpopoVirtualKeyId") ||
		!strings.Contains(recFocus.Body.String(), "6300000000") || !strings.Contains(recFocus.Body.String(), "700000000") {
		t.Fatalf("focus csv code=%d body=%s", recFocus.Code, recFocus.Body.String())
	}
	// Parquet has no encoder dependency in this build: honest 501.
	recParquet := h.doAuthedCookie(t, http.MethodGet,
		fmt.Sprintf("/admin/v1/usage/export?format=focus_1_1_parquet&from=%s&to=%s", rfc3339Ms(periodStart), rfc3339Ms(periodEnd)),
		ownerCookie, boot.CSRFToken, "", nil)
	if recParquet.Code != http.StatusNotImplemented {
		t.Fatalf("parquet code=%d body=%s, want 501", recParquet.Code, recParquet.Body.String())
	}
	// Invalid fee bps -> 422 invalid_platform_fee_bps.
	recFee := h.doAuthedCookie(t, http.MethodGet,
		"/admin/v1/usage/export?format=focus_1_1_csv&platform_fee_bps=10001",
		ownerCookie, boot.CSRFToken, "", nil)
	if recFee.Code != http.StatusUnprocessableEntity || !strings.Contains(recFee.Body.String(), "invalid_platform_fee_bps") {
		t.Fatalf("fee bps code=%d body=%s, want 422", recFee.Code, recFee.Body.String())
	}

	// Budget ledger for the seal period (ORG scope monthly, same window).
	recBudget := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/budgets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"scope_tier": "ORGANIZATION", "scope_id": boot.OrgID,
		"period": "MONTHLY", "hard_limit_micros": 100_000_000,
		"soft_warning_percents": []int{80},
	})
	if recBudget.Code != http.StatusCreated {
		t.Fatalf("create budget code=%d body=%s", recBudget.Code, recBudget.Body.String())
	}
	var budget budgetResourceDTO
	mustDecodeJSON(t, recBudget.Body.Bytes(), &budget)

	// Signed seal happy path + duplicate fence + verify/tamper.
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	_ = pub
	h.srv.witnessSigner = &tombstone.Signer{KeyID: "seal-test-key", PrivateKey: priv}
	recSeal := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/receipts:generate", ownerCookie, boot.CSRFToken, "", map[string]any{
		"ledger_id": budget.ID,
	})
	if recSeal.Code != http.StatusCreated {
		t.Fatalf("generate seal code=%d body=%s", recSeal.Code, recSeal.Body.String())
	}
	var sealB struct {
		ID             string `json:"id"`
		ReceiptJCSJSON string `json:"receipt_jcs_json"`
		SignatureB64   string `json:"ed25519_sig_b64"`
		State          string `json:"state"`
	}
	mustDecodeJSON(t, recSeal.Body.Bytes(), &sealB)
	if sealB.State != "PERIOD_SEALED_GATEWAY_METERED" {
		t.Fatalf("seal state = %q body=%s", sealB.State, recSeal.Body.String())
	}
	recSealDup := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/receipts:generate", ownerCookie, boot.CSRFToken, "", map[string]any{
		"ledger_id": budget.ID,
	})
	if recSealDup.Code != http.StatusConflict || !strings.Contains(recSealDup.Body.String(), "period_seal_immutable") {
		t.Fatalf("duplicate seal code=%d body=%s, want 409 period_seal_immutable", recSealDup.Code, recSealDup.Body.String())
	}
	recVerify := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/receipts:verify", ownerCookie, boot.CSRFToken, "", map[string]any{
		"seal_id": sealB.ID,
	})
	if recVerify.Code != http.StatusOK || !strings.Contains(recVerify.Body.String(), `"valid":true`) {
		t.Fatalf("verify code=%d body=%s", recVerify.Code, recVerify.Body.String())
	}
	tampered := strings.Replace(sealB.ReceiptJCSJSON, "gateway-metered", "vendor-invoiced!", 1)
	recTamper := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/receipts:verify", ownerCookie, boot.CSRFToken, "", map[string]any{
		"receipt_jcs_json": tampered, "ed25519_sig_b64": sealB.SignatureB64,
	})
	if recTamper.Code != http.StatusUnprocessableEntity || !strings.Contains(recTamper.Body.String(), "invalid_signature") {
		t.Fatalf("tamper verify code=%d body=%s, want 422 invalid_signature", recTamper.Code, recTamper.Body.String())
	}

	// Invoice variance import (offline CSV) + variance listing.
	vendorDate := time.UnixMilli(periodStart + 1000).UTC().Format("2006-01-02")
	srcCSV := "logical_model_slug,usage_date_utc,vendor_billed_micros\ngpt-4o," + vendorDate + ",7700\n"
	recImp := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/reconcile", ownerCookie, boot.CSRFToken, "", map[string]any{
		"vendor_kind": "OPENAI_CUR", "invoice_period_start_ms": periodStart, "invoice_period_end_ms": periodEnd,
		"maturity_window": "FINAL_MATURE", "source_csv": srcCSV,
	})
	if recImp.Code != http.StatusCreated {
		t.Fatalf("reconcile import code=%d body=%s", recImp.Code, recImp.Body.String())
	}
	var impB struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	mustDecodeJSON(t, recImp.Body.Bytes(), &impB)
	recVar := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/usage/variances?import_id="+impB.ID, ownerCookie, boot.CSRFToken, "", nil)
	if recVar.Code != http.StatusOK || !strings.Contains(recVar.Body.String(), "variance_bps") {
		t.Fatalf("variances code=%d body=%s", recVar.Code, recVar.Body.String())
	}
	recMalformed := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/usage/reconcile", ownerCookie, boot.CSRFToken, "", map[string]any{
		"vendor_kind": "OPENAI_CUR", "invoice_period_start_ms": periodStart, "invoice_period_end_ms": periodEnd,
		"maturity_window": "FINAL_MATURE", "source_csv": "not,a,valid\n1,2,3\n",
	})
	if recMalformed.Code != http.StatusBadRequest || !strings.Contains(recMalformed.Body.String(), "malformed_invoice_file") {
		t.Fatalf("malformed invoice code=%d body=%s, want 400 malformed_invoice_file", recMalformed.Code, recMalformed.Body.String())
	}

	// FINOPS_VIEWER may read but never generate receipts (403).
	finopsTok := "tok_tp72_viewer"
	h.registerBearerToken(finopsTok, &rbac.Actor{
		PrincipalID: "pri_tp72_viewer", SessionOrgID: &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeOrg, ScopeID: boot.OrgID, RoleName: rbac.RoleFinOpsViewer}},
	})
	recViewerSeal := h.doBearer(t, http.MethodPost, "/admin/v1/usage/receipts:generate", finopsTok, "", map[string]any{"ledger_id": budget.ID})
	if recViewerSeal.Code != http.StatusForbidden {
		t.Fatalf("viewer generate seal code=%d body=%s, want 403", recViewerSeal.Code, recViewerSeal.Body.String())
	}
	recViewerList := h.doBearer(t, http.MethodGet, "/admin/v1/usage/receipts", finopsTok, "", nil)
	if recViewerList.Code != http.StatusOK {
		t.Fatalf("viewer list receipts code=%d body=%s, want 200", recViewerList.Code, recViewerList.Body.String())
	}
	_ = json.Marshal
}

// SA-M1: a project-scoped FinOps viewer must not list org-wide period
// seals (other projects' totals, hashes, and sealer principal IDs).
func TestTPIMP0072SealListProjectScopedDenied(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, _ := h.bootstrapOwner(t, "TP72 SA-M1", "tp72-sam1-proj")
	tok := "tok_tp72_proj_viewer"
	h.registerBearerToken(tok, &rbac.Actor{
		PrincipalID: "pri_tp72_proj_viewer", SessionOrgID: &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings: []rbac.RoleBinding{{
			OrgID: &boot.OrgID, ScopeType: rbac.ScopeProject, ScopeID: boot.ProjectID,
			RoleName: rbac.RoleFinOpsViewer,
		}},
	})
	rec := h.doBearer(t, http.MethodGet, "/admin/v1/usage/receipts", tok, "", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("project-scoped seal list code=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
}
