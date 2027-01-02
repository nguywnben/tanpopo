// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package reconcile_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/reconcile"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

func picoOfMicros(t *testing.T, micros uint64) fixedpoint.Uint128Pico {
	t.Helper()
	p, err := fixedpoint.FromUint64(micros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatalf("picoOfMicros: %v", err)
	}
	return p
}

func pad38(t *testing.T, micros, rem int64) string {
	t.Helper()
	p := picoOfMicros(t, uint64(micros))
	// Add remainder picos.
	p2, err := p.Add(fixedpoint.FromUint64(uint64(rem)))
	if err != nil {
		t.Fatalf("pad add: %v", err)
	}
	s, err := p2.FormatZeroPadded38()
	if err != nil {
		t.Fatalf("format: %v", err)
	}
	return s
}

type fixture0072 struct {
	svc   *reconcile.Service
	st    *sqlite.Store
	clock *atomic.Int64
	now   int64
}

func openFixture0072(t *testing.T) *fixture0072 {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	clock := &atomic.Int64{}
	clock.Store(now)
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "rec72.db"), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: "org_0072", Slug: "org-0072", DisplayName: "0072 Org", MinPluginTrust: storageport.MinTrustOfficialOnly,
	}); err != nil {
		t.Fatalf("create org: %v", err)
	}
	svc, err := reconcile.NewService(st.RawDB(), clock.Load)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return &fixture0072{svc: svc, st: st, clock: clock, now: now}
}

func dayMs(s string) int64 {
	tm, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return tm.UnixMilli()
}

func insertSettlementRec(t *testing.T, st *sqlite.Store, id string, settledAt int64, vkey, model, accuracy, costCenter string, feeBps int64, leaf int, billingRef int64, micros int64) {
	t.Helper()
	cc := any(nil)
	if costCenter != "" {
		cc = costCenter
	}
	_, err := st.RawDB().ExecContext(context.Background(), `
		INSERT INTO usage_settlements (
			id, settled_at_ms, billing_period_ref_ms, request_id, org_id, project_id, env_id, virtual_key_id,
			cost_center, is_leaf_execution, plane, logical_model_slug, billing_mode, usage_accuracy,
			platform_fee_bps, total_cost_picos, total_cost_micros, total_cost_pico_rem
		) VALUES (?, ?, ?, ?, 'org_0072', 'prj_1', 'env_1', ?, ?, ?, 'PROVIDER', ?, 'COMMERCIAL_API', ?, ?, ?, ?, 0)`,
		id, settledAt, billingRef, "req_"+id, vkey, cc, leaf, model, accuracy, feeBps, pad38(t, micros, 0), micros)
	if err != nil {
		t.Fatalf("insert settlement %s: %v", id, err)
	}
}

func TestComputeVarianceAndParseVendorCSV(t *testing.T) {
	gateway := picoOfMicros(t, 500_000_000)
	vendor := picoOfMicros(t, 570_000_000)
	variance, bps := reconcile.ComputeVariance(gateway, vendor)
	want := picoOfMicros(t, 70_000_000)
	if variance.Neg || variance.Mag != want {
		t.Fatalf("variance = %+v, want +%s", variance, want.String())
	}
	if bps != 1400 {
		t.Fatalf("bps = %d, want 1400 (+14%%)", bps)
	}
	// Canonical +0: never negative zero.
	zero, zbps := reconcile.ComputeVariance(gateway, gateway)
	if zero.Neg || !zero.Mag.IsZero() || zbps != 0 {
		t.Fatalf("zero variance = %+v bps=%d, want canonical +0", zero, zbps)
	}
	// Negative direction (vendor under-billed).
	neg, nbps := reconcile.ComputeVariance(vendor, gateway)
	if !neg.Neg || neg.Mag != want || nbps != -1228 {
		t.Fatalf("negative variance = %+v bps=%d, want -%s / -1228", neg, nbps, want.String())
	}

	lines, err := reconcile.ParseVendorCSV([]byte("logical_model_slug,usage_date_utc,vendor_billed_micros\ngpt-4o,2026-11-10,570000000\n"))
	if err != nil {
		t.Fatalf("ParseVendorCSV micros: %v", err)
	}
	if len(lines) != 1 || lines[0].VendorBilledPicos != vendor {
		t.Fatalf("micros lines = %+v", lines)
	}
	picosStr, _ := vendor.FormatZeroPadded38()
	lines, err = reconcile.ParseVendorCSV([]byte("logical_model_slug,usage_date_utc,vendor_billed_picos\ngpt-4o,2026-11-10," + picosStr + "\n"))
	if err != nil {
		t.Fatalf("ParseVendorCSV picos: %v", err)
	}
	if len(lines) != 1 || lines[0].VendorBilledPicos != vendor {
		t.Fatalf("picos lines = %+v", lines)
	}
	if _, err := reconcile.ParseVendorCSV([]byte("nope,nope\n1,2\n")); err == nil {
		t.Fatal("missing header columns must fail")
	}
	if _, err := reconcile.ParseVendorCSV([]byte("logical_model_slug,usage_date_utc,vendor_billed_micros\ngpt-4o,2026-13-40,5\n")); err == nil {
		t.Fatal("invalid usage_date_utc must fail")
	}
}

func TestImportInvoiceVarianceProvisionalAndNoSettlementMutation(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	dec1 := dayMs("2026-12-01")
	// Gateway settled 500,000,000 micros on Nov 10 (+14% vendor) and
	// 100 micros today (still inside the 24h provisional lag window).
	insertSettlementRec(t, f.st, "set_rec_1", dayMs("2026-11-10")+1000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 500_000_000)
	insertSettlementRec(t, f.st, "set_rec_2", f.now-1000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 100)
	var beforeCount int64
	var beforeSum int64
	if err := f.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(total_cost_micros),0) FROM usage_settlements`).Scan(&beforeCount, &beforeSum); err != nil {
		t.Fatalf("before snapshot: %v", err)
	}
	src := "logical_model_slug,usage_date_utc,vendor_billed_micros\n" +
		"gpt-4o,2026-11-10,570000000\n" +
		"gpt-4o,2026-11-15,140\n"
	imp, err := f.svc.ImportInvoice(ctx, reconcile.ImportRequest{
		OrgID: "org_0072", VendorKind: "OPENAI_CUR", PeriodStartMs: nov1, PeriodEndMs: dec1,
		MaturityWindow: "FINAL_MATURE", SourceCSV: []byte(src), PrincipalID: "prc_0072",
	})
	if err != nil {
		t.Fatalf("ImportInvoice: %v", err)
	}
	if imp.State != "INVOICE_VARIANCE_FLAGGED" || imp.FlaggedLineCount != 1 || imp.VarianceLineCount != 2 {
		t.Fatalf("import = %+v, want flagged state with 1 flagged of 2 lines", imp)
	}
	lines, err := f.svc.ListVariances(ctx, "org_0072", imp.ID, "", 10, 0)
	if err != nil {
		t.Fatalf("ListVariances: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	byDate := map[string]reconcile.VarianceLine{}
	for _, l := range lines {
		byDate[l.DateUTC] = l
	}
	mature := byDate["2026-11-10"]
	if mature.State != "INVOICE_VARIANCE_FLAGGED" || mature.VariancePicos.String() != picoOfMicros(t, 70_000_000).String() || mature.VarianceBps != 1400 {
		t.Fatalf("mature line = %+v", mature)
	}
	provisional := byDate["2026-11-15"]
	if provisional.State != "PROVISIONAL" {
		t.Fatalf("same-day line must stay PROVISIONAL (0 false alerts), got %+v", provisional)
	}
	// Zero mutation of gateway settlements (BRULE-017).
	var afterCount, afterSum int64
	if err := f.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(total_cost_micros),0) FROM usage_settlements`).Scan(&afterCount, &afterSum); err != nil {
		t.Fatalf("after snapshot: %v", err)
	}
	if beforeCount != afterCount || beforeSum != afterSum {
		t.Fatalf("settlements mutated: before (%d,%d) after (%d,%d)", beforeCount, beforeSum, afterCount, afterSum)
	}
	// Re-upload of the identical source is idempotent.
	again, err := f.svc.ImportInvoice(ctx, reconcile.ImportRequest{
		OrgID: "org_0072", VendorKind: "OPENAI_CUR", PeriodStartMs: nov1, PeriodEndMs: dec1,
		MaturityWindow: "FINAL_MATURE", SourceCSV: []byte(src), PrincipalID: "prc_0072",
	})
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if again.ID != imp.ID {
		t.Fatalf("dedupe failed: %s vs %s", again.ID, imp.ID)
	}
}

func TestSealPeriodFencesVerifyAndImmutability(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	dec1 := dayMs("2026-12-01")
	_, err := f.st.RawDB().ExecContext(ctx, `
		INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, billing_timezone, hard_limit_micros, created_at_ms, updated_at_ms)
		VALUES ('bgt_seal', 'org_0072', 'ORG', 'org_0072', 'MONTHLY', ?, ?, 'UTC', 1000000000, ?, ?)`, nov1, dec1, f.now, f.now)
	if err != nil {
		t.Fatalf("insert ledger: %v", err)
	}
	insertSettlementRec(t, f.st, "set_seal_1", nov1+5000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 1000)
	insertSettlementRec(t, f.st, "set_seal_2", nov1+6000, "vky_1", "gpt-4o", "ESTIMATED", "cc-1", 0, 1, nov1, 2000)
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	req := reconcile.SealRequest{OrgID: "org_0072", LedgerID: "bgt_seal", PrincipalID: "prc_0072", KeyID: "seal-key-1", PrivateKey: priv}

	// Fence 1: an active escrow carrying the period ref blocks sealing.
	if _, err := f.st.RawDB().ExecContext(ctx, `
		INSERT INTO budget_escrows (id, org_id, project_id, env_id, ledger_id, escrow_kind, owner_resource_id, billing_period_ref_ms, state, escrowed_picos, escrowed_micros, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES ('esc_seal', 'org_0072', 'prj_1', 'env_1', 'bgt_seal', 'BATCH_ESCROW', 'batch_1', ?, 'ESCROW_ACTIVE', ?, 500, ?, ?, ?)`,
		nov1, pad38(t, 500, 0), f.now+100000, f.now, f.now); err != nil {
		t.Fatalf("insert escrow: %v", err)
	}
	if _, err := f.svc.SealPeriod(ctx, req); err == nil || !strings.Contains(err.Error(), "pending_final_settlements") {
		t.Fatalf("escrow fence err = %v, want pending_final_settlements", err)
	}
	if _, err := f.st.RawDB().ExecContext(ctx, `DELETE FROM budget_escrows WHERE id='esc_seal'`); err != nil {
		t.Fatalf("delete escrow: %v", err)
	}
	// Fence 2: unreviewed unreconciled spend blocks sealing.
	insertSettlementRec(t, f.st, "set_seal_3", nov1+7000, "vky_1", "gpt-4o", "UNRECONCILED", "cc-1", 0, 1, nov1, 5)
	if _, err := f.svc.SealPeriod(ctx, req); err == nil || !strings.Contains(err.Error(), "unreviewed_unreconciled_spend") {
		t.Fatalf("unreconciled fence err = %v, want unreviewed_unreconciled_spend", err)
	}
	// Fresh DB state without the unreconciled row: rebuild via a second
	// org fixture is overkill — delete through a fresh settlement-free
	// ledger period instead (December, no settlements).
	_, err = f.st.RawDB().ExecContext(ctx, `
		INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, billing_timezone, hard_limit_micros, created_at_ms, updated_at_ms)
		VALUES ('bgt_seal_dec', 'org_0072', 'ORG', 'org_0072', 'MONTHLY', ?, ?, 'UTC', 1000000000, ?, ?)`,
		dec1, dayMs("2027-01-01"), f.now, f.now)
	if err != nil {
		t.Fatalf("insert dec ledger: %v", err)
	}
	// December has no settlements in the fixture clock window; sealing it
	// exercises the happy path shape, then November totals are verified
	// by sealing November after removing fence rows in a fresh org.
	decReq := req
	decReq.LedgerID = "bgt_seal_dec"
	seal, err := f.svc.SealPeriod(ctx, decReq)
	if err != nil {
		t.Fatalf("SealPeriod december: %v", err)
	}
	if seal.State != "PERIOD_SEALED_GATEWAY_METERED" || seal.SettlementRowCount != 0 {
		t.Fatalf("seal = %+v", seal)
	}
	if err := reconcile.VerifyReceipt([]byte(seal.ReceiptJCSJSON), seal.SignatureB64, reconcile.SealPublicKey(priv)); err != nil {
		t.Fatalf("VerifyReceipt: %v", err)
	}
	tampered := strings.Replace(seal.ReceiptJCSJSON, "PERIOD_SEALED", "PERIOD_SEALEE", 1)
	if err := reconcile.VerifyReceipt([]byte(tampered), seal.SignatureB64, reconcile.SealPublicKey(priv)); err == nil {
		t.Fatal("1-bit tamper must fail verification (exit-22 class)")
	}
	if _, err := f.svc.SealPeriod(ctx, decReq); err == nil || !strings.Contains(err.Error(), "period_seal_immutable") {
		t.Fatalf("duplicate seal err = %v, want period_seal_immutable", err)
	}
	if _, err := f.st.RawDB().ExecContext(ctx, `UPDATE finops_period_seals SET state='PERIOD_SEALED_GATEWAY_METERED' WHERE id=?`, seal.ID); err == nil {
		t.Fatal("seal UPDATE must abort via immutability trigger")
	}
}

func TestSealNovemberTotalsAgainstSettlements(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	dec1 := dayMs("2026-12-01")
	_, err := f.st.RawDB().ExecContext(ctx, `
		INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, billing_timezone, hard_limit_micros, created_at_ms, updated_at_ms)
		VALUES ('bgt_seal_nov', 'org_0072', 'ORG', 'org_0072', 'MONTHLY', ?, ?, 'UTC', 1000000000, ?, ?)`, nov1, dec1, f.now, f.now)
	if err != nil {
		t.Fatalf("insert ledger: %v", err)
	}
	insertSettlementRec(t, f.st, "set_nov_1", nov1+5000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 1000)
	insertSettlementRec(t, f.st, "set_nov_2", nov1+6000, "vky_1", "gpt-4o", "ESTIMATED", "cc-1", 0, 1, nov1, 2000)
	_, priv, _ := ed25519.GenerateKey(nil)
	seal, err := f.svc.SealPeriod(ctx, reconcile.SealRequest{
		OrgID: "org_0072", LedgerID: "bgt_seal_nov", PrincipalID: "prc_0072", KeyID: "seal-key-1", PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("SealPeriod: %v", err)
	}
	if seal.SettledActualPicos != pad38(t, 1000, 0) || seal.SettledEstimatedPicos != pad38(t, 2000, 0) {
		t.Fatalf("seal totals actual=%s est=%s", seal.SettledActualPicos, seal.SettledEstimatedPicos)
	}
	if seal.TotalCostPicos != pad38(t, 3000, 0) || seal.SettlementRowCount != 2 {
		t.Fatalf("seal total = %+v", seal)
	}
	if !strings.Contains(seal.ReceiptJCSJSON, "gateway") && !strings.Contains(seal.ReceiptJCSJSON, "GATEWAY") {
		t.Fatalf("receipt must carry gateway-metered scope notice (BRULE-035): %s", seal.ReceiptJCSJSON)
	}
}

func TestFocusRowsLeafOnlyFeeIdentityAndCSVNeutralization(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	// Two virtual keys sharing a display name stay distinct rows (DEF-077)
	// because grouping keys on virtual_key_id; the A2A parent span
	// (is_leaf_execution=0) never bills (BRULE-020).
	insertSettlementRec(t, f.st, "set_foc_1", nov1+1000, "vky_1", "gpt-4o", "EXACT", "cc =1+1", 1000, 1, nov1, 7000)
	insertSettlementRec(t, f.st, "set_foc_2", nov1+2000, "vky_2", "gpt-4o", "EXACT", "cc-9", 0, 1, nov1, 3000)
	insertSettlementRec(t, f.st, "set_foc_3", nov1+3000, "vky_1", "gpt-4o", "EXACT", "cc =1+1", 1000, 0, nov1, 999999)
	rows, err := f.svc.FocusRows(ctx, reconcile.FocusQuery{
		OrgID: "org_0072", FromMs: nov1, ToMs: dayMs("2026-12-01"), AllowMissingCostCenter: true,
	})
	if err != nil {
		t.Fatalf("FocusRows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("focus rows = %d, want 2 distinct keys (leaf only): %+v", len(rows), rows)
	}
	for _, r := range rows {
		prov, _ := fixedpoint.ParseZeroPadded38(r.ProviderCostPicos)
		fee, _ := fixedpoint.ParseZeroPadded38(r.PlatformFeePicos)
		tot, _ := fixedpoint.ParseZeroPadded38(r.TotalBilledPicos)
		sum, err := prov.AddPersistable(fee)
		if err != nil || sum != tot {
			t.Fatalf("provider+fee != total for %+v", r)
		}
	}
	// 1000 bps (10%) on 7000 micros -> fee 700 micros.
	for _, r := range rows {
		if r.VirtualKeyID == "vky_1" && r.PlatformFeePicos != pad38(t, 700, 0) {
			t.Fatalf("vky_1 fee = %s, want 700 micros in picos", r.PlatformFeePicos)
		}
	}
	var buf bytes.Buffer
	if err := reconcile.WriteFocusCSV(rows, &buf); err != nil {
		t.Fatalf("WriteFocusCSV: %v", err)
	}
	if !strings.Contains(buf.String(), "'cc =1+1") && !strings.Contains(buf.String(), "cc =1+1") {
		t.Fatalf("cost center cell missing: %s", buf.String())
	}
	// Formula-leading cell must be neutralized with a leading apostrophe.
	rows[0].CostCenter = "=1+1"
	buf.Reset()
	if err := reconcile.WriteFocusCSV(rows, &buf); err != nil {
		t.Fatalf("WriteFocusCSV formula: %v", err)
	}
	if !strings.Contains(buf.String(), "'=1+1") {
		t.Fatalf("formula cell not neutralized: %s", buf.String())
	}
	// Missing mandatory cost_center tag fails closed (AC-041-03).
	insertSettlementRec(t, f.st, "set_foc_4", nov1+4000, "vky_3", "gpt-4o", "EXACT", "", 0, 1, nov1, 10)
	if _, err := f.svc.FocusRows(ctx, reconcile.FocusQuery{OrgID: "org_0072", FromMs: nov1, ToMs: dayMs("2026-12-01")}); err == nil || !strings.Contains(err.Error(), "missing_cost_center_tag") {
		t.Fatalf("missing cost center err = %v, want missing_cost_center_tag", err)
	}
}

func TestImportRejectsOutOfWindowVendorRow(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	dec1 := dayMs("2026-12-01")
	insertSettlementRec(t, f.st, "set_win_1", dayMs("2026-11-10")+1000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 1000)
	// Vendor row dated December inside a November invoice period must
	// reject (R2), not inflate vendor totals against windowed gateway.
	src := "logical_model_slug,usage_date_utc,vendor_billed_micros\ngpt-4o,2026-12-05,5000\n"
	if _, err := f.svc.ImportInvoice(ctx, reconcile.ImportRequest{
		OrgID: "org_0072", VendorKind: "OPENAI_CUR", PeriodStartMs: nov1, PeriodEndMs: dec1,
		MaturityWindow: "FINAL_MATURE", SourceCSV: []byte(src), PrincipalID: "prc_0072",
	}); err == nil {
		t.Fatal("out-of-window vendor row must be rejected")
	}
}

func TestImportDedupeConflictDifferentPeriod(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	dec1 := dayMs("2026-12-01")
	src := "logical_model_slug,usage_date_utc,vendor_billed_micros\ngpt-4o,2026-11-10,100\n"
	if _, err := f.svc.ImportInvoice(ctx, reconcile.ImportRequest{
		OrgID: "org_0072", VendorKind: "OPENAI_CUR", PeriodStartMs: nov1, PeriodEndMs: dec1,
		MaturityWindow: "FINAL_MATURE", SourceCSV: []byte(src), PrincipalID: "prc_0072",
	}); err != nil {
		t.Fatalf("first import: %v", err)
	}
	// Same source bytes declared against a different month conflicts
	// instead of silently returning the earlier import (SA-L3).
	_, err := f.svc.ImportInvoice(ctx, reconcile.ImportRequest{
		OrgID: "org_0072", VendorKind: "OPENAI_CUR", PeriodStartMs: dayMs("2026-11-05"), PeriodEndMs: dayMs("2026-11-20"),
		MaturityWindow: "FINAL_MATURE", SourceCSV: []byte(src), PrincipalID: "prc_0072",
	})
	if err == nil || !strings.Contains(err.Error(), "invoice_import_conflict") {
		t.Fatalf("conflicting re-declaration err = %v, want invoice_import_conflict", err)
	}
}

func TestSealTotalsExcludeNonLeafAndRecomputeMismatch(t *testing.T) {
	ctx := context.Background()
	f := openFixture0072(t)
	nov1 := dayMs("2026-11-01")
	dec1 := dayMs("2026-12-01")
	_, err := f.st.RawDB().ExecContext(ctx, `
		INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, billing_timezone, hard_limit_micros, created_at_ms, updated_at_ms)
		VALUES ('bgt_leaf', 'org_0072', 'ORG', 'org_0072', 'MONTHLY', ?, ?, 'UTC', 1000000000, ?, ?)`, nov1, dec1, f.now, f.now)
	if err != nil {
		t.Fatalf("insert ledger: %v", err)
	}
	insertSettlementRec(t, f.st, "set_leaf_1", nov1+5000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 1000)
	// Non-leaf A2A parent span carrying cost must not seal (R1).
	insertSettlementRec(t, f.st, "set_leaf_2", nov1+6000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 0, nov1, 999999)
	_, priv, _ := ed25519.GenerateKey(nil)
	seal, err := f.svc.SealPeriod(ctx, reconcile.SealRequest{
		OrgID: "org_0072", LedgerID: "bgt_leaf", PrincipalID: "prc_0072", KeyID: "seal-key-1", PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("SealPeriod: %v", err)
	}
	if seal.TotalCostPicos != pad38(t, 1000, 0) || seal.SettlementRowCount != 1 {
		t.Fatalf("seal included non-leaf rows: total=%s count=%d", seal.TotalCostPicos, seal.SettlementRowCount)
	}
	// Domain-separated subkey: signature verifies under the derived
	// seal public key, not the raw witness key (SA-L1).
	if err := reconcile.VerifyReceipt([]byte(seal.ReceiptJCSJSON), seal.SignatureB64, reconcile.SealPublicKey(priv)); err != nil {
		t.Fatalf("VerifyReceipt with seal subkey: %v", err)
	}
	// A settlement inserted after sealing must fail recompute-verify
	// (SA-M2) even though the stored signature still verifies.
	insertSettlementRec(t, f.st, "set_leaf_3", nov1+7000, "vky_1", "gpt-4o", "EXACT", "cc-1", 0, 1, nov1, 5)
	if err := f.svc.VerifyStoredSeal(ctx, "org_0072", seal.ID, reconcile.SealPublicKey(priv)); err == nil || !strings.Contains(err.Error(), "merkle_root_mismatch") {
		t.Fatalf("recompute verify err = %v, want merkle_root_mismatch", err)
	}
}
