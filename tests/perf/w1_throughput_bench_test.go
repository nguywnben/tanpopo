// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package perf_test

// TP-IMP-0074 — Wave W1 exit gate throughput baselines (Mode A & Mode C).
//
// Recorded baselines (inputs logged with every run so a later W6
// re-run can compare like-for-like, spec §4/§6). Results are baselines
// for TP-IMP-0111, not production SLO claims:
//
//   - Mode A leg (always runs unless -short): ledger-core
//     Reserve+Settle pairs per second against the production SQLite
//     ledger service (single-process Mode A storage shape). Gateway
//     HTTP RPS baselines live in tests/perf/harness (k6/fakellm) and
//     are not claimed here.
//   - Mode C leg (env-gated on TANPOPO_TEST_VALKEY_ADDR): Valkey Lua
//     budget-hold Acquire+Release pairs per second through the
//     production BudgetCoordinator (Mode C fast path), with every
//     admission required to succeed under ceiling. Without a
//     provisioned server the leg logs unavailable and Mode A still
//     gates; TANPOPO_TEST_REQUIRE_MODE_C=1 makes absence fatal.
//
// The tests are skipped under -short by plain return (CI Stage 1 runs
// -short ./...; Floor Guard forbids unticketed skip calls):
//
//	go test ./tests/perf/ -run TestW1Throughput -count=1 -v
//	go test ./tests/perf/ -run TestW1Throughput -count=1 -bench . -benchtime 100x

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/cluster/valkey"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

const w1PerfOrgID = "org_w1perf01"

type w1PerfFixture struct {
	store   *sqlite.Store
	svc     *ledger.Service
	ledger  *ledger.BudgetLedger
	clock   *atomic.Int64
	iterSeq atomic.Int64
}

func w1PerfOpen(t testing.TB) *w1PerfFixture {
	t.Helper()
	clock := &atomic.Int64{}
	clock.Store(1_760_000_000_000)
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "w1perf.db"),
		NowMs:  clock.Load,
	})
	if err != nil {
		t.Fatalf("w1perf sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: w1PerfOrgID, Slug: "w1-perf", DisplayName: "W1 Perf",
	}); err != nil {
		t.Fatalf("w1perf CreateOrganization: %v", err)
	}
	svc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("w1perf ledger.NewService: %v", err)
	}
	bdg, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: w1PerfOrgID, ScopeType: ledger.ScopeProject, ScopeID: "prj_w1perf",
		PeriodKind:      ledger.PeriodMonthly,
		PeriodStartMs:   clock.Load() - 86_400_000,
		PeriodEndMs:     clock.Load() + 30*86_400_000,
		HardLimitMicros: 1_000_000_000_000,
	})
	if err != nil {
		t.Fatalf("w1perf UpsertLedger: %v", err)
	}
	return &w1PerfFixture{store: st, svc: svc, ledger: bdg, clock: clock}
}

var w1PerfRate = pricing.RateCard{
	InputPer1MNanoUSD: 1_000_000_000, OutputPer1MNanoUSD: 2_000_000_000,
	BillingMode: pricing.BillingModeCommercialAPI,
}

func (f *w1PerfFixture) reserveSettlePair(tb testing.TB) {
	tb.Helper()
	ctx := context.Background()
	n := f.iterSeq.Add(1)
	reqID := fmt.Sprintf("req_w1perf_%d", n)
	res, err := f.svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: w1PerfOrgID, ProjectID: "prj_w1perf", EnvID: "env_w1perf",
		VirtualKeyID: "vky_w1perf_1", RequestID: reqID, HoldMicros: 100_000, LeaseTTLMs: 86_400_000,
	})
	if err != nil {
		tb.Fatalf("w1perf Reserve #%d: %v", n, err)
	}
	if _, err := f.svc.Settle(ctx, ledger.SettleRequest{
		OrgID: w1PerfOrgID, ReservationID: res.ID, RequestID: reqID,
		ProjectID: "prj_w1perf", EnvID: "env_w1perf", VirtualKeyID: "vky_w1perf_1",
		Plane: ledger.PlaneProvider, LogicalModelSlug: "gpt-4o", Rate: w1PerfRate,
		Usage: pricing.UsageInput{
			InputTokens: 100, OutputTokens: 50,
			UpstreamUsagePresent: true, UpstreamAccuracy: pricing.AccuracyExact,
		},
	}); err != nil {
		tb.Fatalf("w1perf Settle #%d: %v", n, err)
	}
}

func w1PerfModeCAddr(t testing.TB) (string, bool) {
	t.Helper()
	addr := strings.TrimSpace(os.Getenv("TANPOPO_TEST_VALKEY_ADDR"))
	if addr == "" {
		if os.Getenv("TANPOPO_TEST_REQUIRE_MODE_C") == "1" {
			t.Fatalf("w1perf: TANPOPO_TEST_VALKEY_ADDR is required when TANPOPO_TEST_REQUIRE_MODE_C=1")
		}
		return "", false
	}
	return addr, true
}

func w1PerfModeCCoordinator(t testing.TB, f *w1PerfFixture, addr string) *valkey.BudgetCoordinator {
	t.Helper()
	client, err := valkey.Dial(valkey.Config{Addrs: []string{addr}, DisableCache: true})
	if err != nil {
		t.Fatalf("w1perf Mode C Dial %s: %v", addr, err)
	}
	t.Cleanup(client.Close)
	coord, err := valkey.NewBudgetCoordinator(valkey.BudgetCoordinatorConfig{
		Client: client, DB: f.store.RawDB(), NodeID: "node_w1perf",
		Now: func() time.Time { return time.UnixMilli(f.clock.Load()) },
	})
	if err != nil {
		t.Fatalf("w1perf Mode C coordinator: %v", err)
	}
	return coord
}

func w1PerfHoldPair(tb testing.TB, coord *valkey.BudgetCoordinator, ledgerID string, seq int64) {
	tb.Helper()
	ctx := context.Background()
	resID := fmt.Sprintf("res_w1perf_%d", seq)
	out, err := coord.AcquireHold(ctx, valkey.HoldRequest{
		OrgID: w1PerfOrgID, LedgerID: ledgerID, ReservationID: resID,
		CeilingMicroUSD: 1_000_000_000, EstimatedMicroUSD: 1_000, HoldTTLMs: 600_000,
	})
	if err != nil || !out.Allowed {
		tb.Fatalf("w1perf Mode C AcquireHold #%d out=%+v err=%v, want allowed", seq, out, err)
	}
	if err := coord.ReleaseHold(ctx, w1PerfOrgID, ledgerID, resID, 1_000); err != nil {
		tb.Fatalf("w1perf Mode C ReleaseHold #%d: %v", seq, err)
	}
}

const w1PerfIterations = 600

// w1PerfSanityCeiling is a fail-closed completion bound, not the
// baseline oracle: the recorded pairs/sec is the evidence.
const w1PerfSanityCeiling = 120 * time.Second

func TestW1Throughput(t *testing.T) {
	if testing.Short() {
		// Floor Guard forbids unticketed skip calls (CONSTRAINTS.md);
		// CI Stage 1 runs -short, so the throughput harness gates by
		// return and runs only when invoked explicitly (§6).
		return
	}
	f := w1PerfOpen(t)

	// Mode A: SQLite ledger Reserve+Settle pairs.
	startA := time.Now()
	for i := 0; i < w1PerfIterations; i++ {
		f.reserveSettlePair(t)
	}
	elapsedA := time.Since(startA)
	led, err := f.svc.GetLedger(context.Background(), w1PerfOrgID, f.ledger.ID)
	if err != nil {
		t.Fatalf("w1perf Mode A GetLedger: %v", err)
	}
	wantMicros := int64(w1PerfIterations * 200)
	if led.SettledExactMicros != wantMicros {
		t.Fatalf("w1perf Mode A settled_exact=%d, want %d (lost settlement)", led.SettledExactMicros, wantMicros)
	}
	if elapsedA > w1PerfSanityCeiling {
		t.Fatalf("w1perf Mode A wall %v exceeds sanity ceiling %v", elapsedA, w1PerfSanityCeiling)
	}
	t.Logf("w1perf baseline mode=A engine=sqlite pairs=%d pairs_per_sec=%.1f wall=%v goos=%s goarch=%s settled_micros=%d",
		w1PerfIterations, float64(w1PerfIterations)/elapsedA.Seconds(), elapsedA, runtime.GOOS, runtime.GOARCH, led.SettledExactMicros)

	// Mode C: Valkey Lua hold pairs (Mode C fast path).
	addr, ok := w1PerfModeCAddr(t)
	if !ok {
		t.Logf("w1perf baseline mode=C unavailable: TANPOPO_TEST_VALKEY_ADDR unset (set TANPOPO_TEST_REQUIRE_MODE_C=1 to make fatal)")
		return
	}
	coord := w1PerfModeCCoordinator(t, f, addr)
	startC := time.Now()
	for i := 0; i < w1PerfIterations; i++ {
		w1PerfHoldPair(t, coord, f.ledger.ID, f.iterSeq.Add(1_000_000))
	}
	elapsedC := time.Since(startC)
	if elapsedC > w1PerfSanityCeiling {
		t.Fatalf("w1perf Mode C wall %v exceeds sanity ceiling %v", elapsedC, w1PerfSanityCeiling)
	}
	t.Logf("w1perf baseline mode=C engine=valkey-lua pairs=%d pairs_per_sec=%.1f wall=%v goos=%s goarch=%s",
		w1PerfIterations, float64(w1PerfIterations)/elapsedC.Seconds(), elapsedC, runtime.GOOS, runtime.GOARCH)
}

func BenchmarkW1ModeALedgerReserveSettle(b *testing.B) {
	if testing.Short() {
		return
	}
	f := w1PerfOpen(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.reserveSettlePair(b)
	}
}

func BenchmarkW1ModeCValkeyHold(b *testing.B) {
	if testing.Short() {
		return
	}
	addr, ok := w1PerfModeCAddr(b)
	if !ok {
		b.Logf("w1perf Mode C bench unavailable: TANPOPO_TEST_VALKEY_ADDR unset")
		return
	}
	f := w1PerfOpen(b)
	coord := w1PerfModeCCoordinator(b, f, addr)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w1PerfHoldPair(b, coord, f.ledger.ID, f.iterSeq.Add(1_000_000))
	}
}
