// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

// AC-039-01 (FND-005): a reservation stamped 2026-11-30 23:59:50 in
// America/New_York settles 2026-12-01 00:00:15 local into the stamped
// November billing period with zero skew.
func TestBillingPeriodStampCrossMidnight(t *testing.T) {
	ctx := context.Background()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	clock := &atomic.Int64{}
	clock.Store(time.Date(2026, 11, 30, 23, 59, 50, 0, loc).UnixMilli())

	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "bp72.db"), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: "org_bp72", Slug: "org-bp72", DisplayName: "BP Org", MinPluginTrust: storageport.MinTrustOfficialOnly,
	}); err != nil {
		t.Fatalf("create org: %v", err)
	}
	svc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UnixMilli()
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UnixMilli()
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, loc).UnixMilli()
	if _, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		ID: "bgt_bp_nov", OrgID: "org_bp72", ScopeType: ledger.ScopeOrg, ScopeID: "org_bp72",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: novStart, PeriodEndMs: decStart,
		HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatalf("upsert nov ledger: %v", err)
	}
	if _, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		ID: "bgt_bp_dec", OrgID: "org_bp72", ScopeType: ledger.ScopeOrg, ScopeID: "org_bp72",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: decStart, PeriodEndMs: janStart,
		HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatalf("upsert dec ledger: %v", err)
	}

	res, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: "org_bp72", ProjectID: "prj_1", EnvID: "env_1", VirtualKeyID: "vky_1",
		RequestID: "req_bp72_1", HoldMicros: 10_000,
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if res.BillingPeriodRefMs != novStart {
		t.Fatalf("reservation stamp = %d, want November start %d", res.BillingPeriodRefMs, novStart)
	}

	clock.Store(time.Date(2026, 12, 1, 0, 0, 15, 0, loc).UnixMilli())
	out, err := svc.Settle(ctx, ledger.SettleRequest{
		OrgID: "org_bp72", ReservationID: res.ID, RequestID: "req_bp72_1",
		ProjectID: "prj_1", EnvID: "env_1", VirtualKeyID: "vky_1",
		CostCenter: "cc-bp", PlatformFeeBps: 250,
		Rate:  pricing.RateCard{InputPer1MNanoUSD: 1_000_000_000, OutputPer1MNanoUSD: 2_000_000_000, BillingMode: pricing.BillingModeCommercialAPI},
		Usage: pricing.UsageInput{InputTokens: 100, OutputTokens: 50, UpstreamUsagePresent: true, UpstreamAccuracy: pricing.AccuracyExact},
	})
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if out.BillingPeriodRefMs != novStart {
		t.Fatalf("settlement ref = %d, want stamped November start %d", out.BillingPeriodRefMs, novStart)
	}
	var dbRef int64
	var dbPicos string
	var dbCostCenter string
	var dbFee int64
	var dbLeaf int64
	if err := st.RawDB().QueryRowContext(ctx,
		`SELECT billing_period_ref_ms, total_cost_picos, COALESCE(cost_center,''), platform_fee_bps, is_leaf_execution
		 FROM usage_settlements WHERE org_id='org_bp72' AND request_id='req_bp72_1'`).
		Scan(&dbRef, &dbPicos, &dbCostCenter, &dbFee, &dbLeaf); err != nil {
		t.Fatalf("read settlement row: %v", err)
	}
	if dbRef != novStart {
		t.Fatalf("db billing_period_ref_ms = %d, want %d", dbRef, novStart)
	}
	// 200 micros settled -> 200,000,000 picos persisted truthfully.
	wantPicos := strings.Repeat("0", 29) + "200000000"
	if dbPicos != wantPicos {
		t.Fatalf("total_cost_picos = %s, want %s", dbPicos, wantPicos)
	}
	if dbCostCenter != "cc-bp" || dbFee != 250 || dbLeaf != 1 {
		t.Fatalf("settlement attribution cols = (%q,%d,%d), want (cc-bp,250,1)", dbCostCenter, dbFee, dbLeaf)
	}
}
