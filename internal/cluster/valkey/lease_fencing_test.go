// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package valkey

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func newFencingCoordinator(t *testing.T) (*BudgetCoordinator, *ledger.Service, string) {
	t.Helper()
	ctx := context.Background()
	fc := clock.NewFakeClock(time.Date(2026, 11, 21, 13, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "tanpopo_fence.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: func() int64 { return fc.Now().UnixMilli() }})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: idgen.MustNew(idgen.PrefixOrg), Slug: "vk-fence", DisplayName: "VK Fence",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	coord, err := NewBudgetCoordinator(BudgetCoordinatorConfig{
		Client: nil,
		DB:     st.RawDB(),
		NodeID: "node_fence",
		Now:    fc.Now,
	})
	if err != nil {
		t.Fatalf("NewBudgetCoordinator: %v", err)
	}
	lSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: func() int64 { return fc.Now().UnixMilli() }})
	if err != nil {
		t.Fatalf("ledger.NewService: %v", err)
	}
	return coord, lSvc, org.ID
}

// TestCTVLease03RunIDFailoverFences proves CTV-LSE-03 at the coordinator
// guard: after binding (epoch 1, run_A), promotion to run_B fences the LWM
// slice — admission returns valkey_run_id_changed_fenced, the coordinator
// reports DEGRADED_SQL_FALLBACK, and no silent re-admission occurs.
func TestCTVLease03RunIDFailoverFences(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	coord, lSvc, orgID := newFencingCoordinator(t)

	if err := coord.BindLeaseFencing(1, "run_A"); err != nil {
		t.Fatalf("BindLeaseFencing: %v", err)
	}
	if err := coord.FenceOnRunIDChange("run_A", 1); err != nil {
		t.Fatalf("matching run must pass: %v", err)
	}
	err := coord.FenceOnRunIDChange("run_B", 1)
	if !errors.Is(err, ErrValkeyRunIDChangedFenced) {
		t.Fatalf("run change err = %v, want valkey_run_id_changed_fenced", err)
	}
	if !coord.IsLWMFenced() {
		t.Fatalf("coordinator must report LWM fenced after run change")
	}
	if status := coord.ValkeyStatus(); status != ValkeyStatusDegradedSQLFallback {
		t.Fatalf("status = %s, want DEGRADED_SQL_FALLBACK", status)
	}
	// Admission attempts against the fenced binding keep failing closed.
	_, err = coord.AcquireLWMSlice(ctx, LWMAdmitRequest{
		OrgID: orgID, LedgerID: "led_x", ReservationID: "res_x",
		FencingEpoch: 1, ExpectedValkeyRunID: "run_A",
		CeilingMicroUSD: 10_000, EstimatedMicroUSD: 100,
	})
	if !errors.Is(err, ErrValkeyRunIDChangedFenced) {
		t.Fatalf("fenced admission err = %v, want run-id fenced", err)
	}
	// Stale epoch presentation against the bound run is also rejected.
	coord2, _, _ := newFencingCoordinator(t)
	if err := coord2.BindLeaseFencing(2, "run_B"); err != nil {
		t.Fatalf("BindLeaseFencing #2: %v", err)
	}
	if err := coord2.FenceOnRunIDChange("run_B", 1); !errors.Is(err, ErrStaleFencingEpoch) {
		t.Fatalf("stale epoch err = %v, want stale_budget_lease_fencing_epoch", err)
	}
	// Ledger-side quarantine of the lost slice keeps conservation (the
	// coordinator+ledger pair behind CTV-LSE-03's quarantined_micros=800000).
	now := time.Now().UnixMilli()
	led, err := lSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: orgID, ScopeType: ledger.ScopeOrg, ScopeID: orgID,
		PeriodKind: ledger.PeriodMonthly, HardLimitMicros: 10_000_000,
		PeriodStartMs: now - 1000, PeriodEndMs: now + 86_400_000,
	})
	if err != nil {
		t.Fatalf("UpsertLedger: %v", err)
	}
	grantPicos := picoMicrosV(t, 1_200_000)
	if _, err := lSvc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: orgID, LedgerID: led.ID, HolderKind: ledger.LeaseHolderValkeyLWM,
		HolderID: "lwm_pool", GrantedPicos: grantPicos,
		ValkeyRunID: "run_A", TTLms: 60_000,
	}); err != nil {
		t.Fatalf("GrantBudgetLease: %v", err)
	}
	key := ledger.LeaseKey{OrgID: orgID, LedgerID: led.ID, HolderKind: ledger.LeaseHolderValkeyLWM, HolderID: "lwm_pool", Epoch: 1}
	// 400k checkpointed into the slice before failover.
	recorded, err := lSvc.RecordSliceSettlement(ctx, key, picoMicrosV(t, 400_000))
	if err != nil {
		t.Fatalf("RecordSliceSettlement: %v", err)
	}
	if m, rem, ov := fixedpoint.SplitBigIntMicrosAndRem(recorded.SettledFromSlicePicos); ov || rem != 0 || m != 400_000 {
		t.Fatalf("returned settled-from-slice = %d micros (rem=%d ov=%v), want 400000 (R-1)", m, rem, ov)
	}
	fenced, err := lSvc.FenceBudgetLease(ctx, orgID, led.ID, ledger.LeaseHolderValkeyLWM, "lwm_pool", 60_000)
	if err != nil {
		t.Fatalf("FenceBudgetLease: %v", err)
	}
	micros, _, overflowed := fixedpoint.SplitBigIntMicrosAndRem(fenced.QuarantinedPicos)
	if overflowed || micros != 800_000 {
		t.Fatalf("quarantined micros = %d (overflow=%v), want 800000", micros, overflowed)
	}
}

func picoMicrosV(t *testing.T, micros uint64) fixedpoint.Uint128Pico {
	t.Helper()
	p, err := fixedpoint.FromUint64(micros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatalf("picoMicrosV: %v", err)
	}
	return p
}

func TestLWMLuaScriptFencingShape(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"boundRun", "expectedRun", "boundEpoch", "epoch < boundEpoch", "{-2", "{-3"} {
		if !strings.Contains(luaLWMAdmitScript, want) {
			t.Fatalf("LWM lua script missing %q", want)
		}
	}
}
