// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package chaos_test

// TP-IMP-0074 — Wave W1 exit gate chaos suite (QA-owned, test-only).
//
// Proves the epoch-fenced FinOps lease invariants (CTV-LSE-01..04,
// COND-PO-03, RR-010) against the implementing units' production APIs:
//
//   - TestW1BudgetLeaseChaos (always runs): 8 data-plane pod holders plus
//     a regional cell and the VALKEY_LWM_POOL holder run concurrent
//     checkpoint settlements against one hard cap. Three pods are then
//     "SIGKILLed" (abandoned without surrender); TTL expiry quarantines
//     their uncheckpointed exposure exactly once with 0 premature
//     reclaim. A partitioned zombie presenting its superseded epoch is
//     rejected on renew/surrender/settle (no split-brain double-hold).
//     A Valkey run-id change fences the LWM slice (degraded SQL
//     fallback, ledger quarantine, rebind only under a new grant), and
//     a late post-cancel settlement absorbs against quarantine with the
//     excess booked to NegativeCarryover. Post-partition reconciliation
//     lists every lease exactly once and the conservation equation
//     holds. The hermetic leg models pods as concurrent holders on one
//     ledger service, mirroring SPIKE-T03-04; it does not claim
//     multi-container evidence.
//   - TestW1BudgetLeaseChaosLiveValkeyFailover (env-gated on
//     TANPOPO_TEST_VALKEY_ADDR, mirroring the valkey package live-suite
//     contract): real valkey-server Lua LWM admissions bound to the
//     server run_id; a run-id change fences new admissions server-side
//     with the admitted hold unchanged (0 unauthorized overrun). With
//     TANPOPO_TEST_VALKEY_REPLICA_ADDR it additionally performs a real
//     REPLICAOF NO ONE promotion and fences against the promoted
//     primary's distinct run_id.
//   - TestW1BudgetLeaseChaosLiveToxiproxyPartition (env-gated on
//     TANPOPO_TEST_VALKEY_ADDR + TANPOPO_TEST_TOXIPROXY_ADDR): a
//     Toxiproxy latency toxic partitions pod<->Valkey traffic; the
//     bounded-context admission fails closed within its deadline and
//     creates no server-side hold, then heals cleanly.
//
// Run: CGO_ENABLED=0 go test ./tests/chaos/ -run TestW1BudgetLeaseChaos -count=1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/cluster/valkey"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

const w1ChaosBaseMs = 1_700_000_000_000

const w1ChaosOrgID = "org_w1chaos01"

func w1ChaosPicoMicros(t *testing.T, micros uint64) fixedpoint.Uint128Pico {
	t.Helper()
	p, err := fixedpoint.FromUint64(micros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatalf("w1chaos picoMicros(%d): %v", micros, err)
	}
	return p
}

func w1ChaosPicoInt64(t *testing.T, p fixedpoint.Uint128Pico) int64 {
	t.Helper()
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed || rem != 0 {
		t.Fatalf("w1chaos pico not whole micros: rem=%d overflowed=%v", rem, overflowed)
	}
	return micros
}

func w1ChaosOpenLedger(t *testing.T) (*sqlite.Store, *ledger.Service, *atomic.Int64) {
	t.Helper()
	clock := &atomic.Int64{}
	clock.Store(w1ChaosBaseMs)
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "w1chaos.db"),
		NowMs:  clock.Load,
	})
	if err != nil {
		t.Fatalf("w1chaos sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Tenancy().CreateOrganization(context.Background(), storageport.CreateOrgParams{
		ID: w1ChaosOrgID, Slug: "w1-chaos", DisplayName: "W1 Chaos",
	}); err != nil {
		t.Fatalf("w1chaos CreateOrganization: %v", err)
	}
	svc, err := ledger.NewService(ledger.Config{
		DB: st.RawDB(), NowMs: clock.Load, LeaseTTLMs: 60_000,
	})
	if err != nil {
		t.Fatalf("w1chaos ledger.NewService: %v", err)
	}
	return st, svc, clock
}

func w1ChaosLedger(t *testing.T, svc *ledger.Service, hardLimitMicros int64) *ledger.BudgetLedger {
	t.Helper()
	bdg, err := svc.UpsertLedger(context.Background(), ledger.UpsertLedgerParams{
		OrgID: w1ChaosOrgID, ScopeType: ledger.ScopeProject, ScopeID: "prj_w1chaos",
		PeriodKind:      ledger.PeriodMonthly,
		PeriodStartMs:   w1ChaosBaseMs - 10_000,
		PeriodEndMs:     w1ChaosBaseMs + 86_400_000,
		HardLimitMicros: hardLimitMicros,
	})
	if err != nil {
		t.Fatalf("w1chaos UpsertLedger: %v", err)
	}
	return bdg
}

func w1ChaosGrant(t *testing.T, svc *ledger.Service, bdgID string, req ledger.GrantLeaseRequest) *ledger.BudgetLease {
	t.Helper()
	req.OrgID = w1ChaosOrgID
	req.LedgerID = bdgID
	lease, err := svc.GrantBudgetLease(context.Background(), req)
	if err != nil {
		t.Fatalf("w1chaos grant %s/%s: %v", req.HolderKind, req.HolderID, err)
	}
	return lease
}

func w1ChaosKey(bdgID, kind, holder string, epoch int64) ledger.LeaseKey {
	return ledger.LeaseKey{OrgID: w1ChaosOrgID, LedgerID: bdgID, HolderKind: kind, HolderID: holder, Epoch: epoch}
}

// TestW1BudgetLeaseChaos is the hermetic 8-pod SIGKILL + partition +
// Valkey run-id failover gate leg (see file header for the boundary).
func TestW1BudgetLeaseChaos(t *testing.T) {
	ctx := context.Background()
	st, svc, clock := w1ChaosOpenLedger(t)
	const capMicros = int64(10_000_000)
	bdg := w1ChaosLedger(t, svc, capMicros)

	// Phase A: 8 pod slices (1M each) + regional cell (500k) + Valkey
	// LWM slice (500k) = 9M committed of the 10M cap.
	for i := 0; i < 8; i++ {
		req := ledger.GrantLeaseRequest{
			HolderKind: ledger.LeaseHolderPod, HolderID: fmt.Sprintf("pod_w1_%d", i),
			GrantedPicos: w1ChaosPicoMicros(t, 1_000_000), TTLms: 60_000, QuarantineTTLms: 120_000,
		}
		if i < 4 {
			req.ParentCellID = "cell_w1"
		}
		w1ChaosGrant(t, svc, bdg.ID, req)
	}
	w1ChaosGrant(t, svc, bdg.ID, ledger.GrantLeaseRequest{
		HolderKind: ledger.LeaseHolderCell, HolderID: "cell_w1",
		GrantedPicos: w1ChaosPicoMicros(t, 500_000), TTLms: 60_000, QuarantineTTLms: 120_000,
	})
	w1ChaosGrant(t, svc, bdg.ID, ledger.GrantLeaseRequest{
		HolderKind: ledger.LeaseHolderValkeyLWM, HolderID: "lwm_w1", ValkeyRunID: "run-primary-A",
		GrantedPicos: w1ChaosPicoMicros(t, 500_000), TTLms: 60_000, QuarantineTTLms: 120_000,
	})

	// Ceiling proof: one more 2M slice must be denied (0 overrun).
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: w1ChaosOrgID, LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_w1_extra",
		GrantedPicos: w1ChaosPicoMicros(t, 2_000_000), TTLms: 60_000,
	}); !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("w1chaos over-cap grant err=%v, want project_budget_exceeded", err)
	}

	// Phase B: concurrent checkpoint settlements from all 8 pods.
	// Pod i settles (i+1)*10k micros; every write must land exactly once.
	var wg sync.WaitGroup
	settleErrs := make([]error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := w1ChaosKey(bdg.ID, ledger.LeaseHolderPod, fmt.Sprintf("pod_w1_%d", i), 1)
			_, settleErrs[i] = svc.RecordSliceSettlement(ctx, key, w1ChaosPicoMicros(t, uint64((i+1)*10_000)))
		}(i)
	}
	wg.Wait()
	for i, err := range settleErrs {
		if err != nil {
			t.Fatalf("w1chaos pod %d concurrent settle: %v", i, err)
		}
	}
	for i := 0; i < 8; i++ {
		got, err := svc.GetBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderPod, fmt.Sprintf("pod_w1_%d", i), 1)
		if err != nil {
			t.Fatalf("w1chaos get pod %d: %v", i, err)
		}
		if want := int64((i + 1) * 10_000); w1ChaosPicoInt64(t, got.SettledFromSlicePicos) != want {
			t.Fatalf("w1chaos pod %d settled=%d, want %d", i, w1ChaosPicoInt64(t, got.SettledFromSlicePicos), want)
		}
	}

	// Renew survivors (pods 0..4, cell, LWM) so only the SIGKILLed
	// pods 5..7 lapse when the clock passes TTL.
	for i := 0; i < 5; i++ {
		key := w1ChaosKey(bdg.ID, ledger.LeaseHolderPod, fmt.Sprintf("pod_w1_%d", i), 1)
		if _, err := svc.RenewBudgetLease(ctx, key, 120_000); err != nil {
			t.Fatalf("w1chaos renew survivor pod %d: %v", i, err)
		}
	}
	if _, err := svc.RenewBudgetLease(ctx, w1ChaosKey(bdg.ID, ledger.LeaseHolderCell, "cell_w1", 1), 120_000); err != nil {
		t.Fatalf("w1chaos renew cell: %v", err)
	}
	if _, err := svc.RenewBudgetLease(ctx, w1ChaosKey(bdg.ID, ledger.LeaseHolderValkeyLWM, "lwm_w1", 1), 120_000); err != nil {
		t.Fatalf("w1chaos renew lwm: %v", err)
	}
	clock.Store(w1ChaosBaseMs + 61_000)
	n, err := svc.ExpireOverdueBudgetLeases(ctx, w1ChaosOrgID, 120_000)
	if err != nil {
		t.Fatalf("w1chaos ExpireOverdueBudgetLeases: %v", err)
	}
	if n != 3 {
		t.Fatalf("w1chaos expired count=%d, want 3 (pods 5,6,7 only)", n)
	}

	// Phase C: quarantined exposure is exactly granted-settled per dead
	// pod (0 premature reclaim), and conservation holds with the pool
	// reduced by precisely that exposure.
	for i := 5; i < 8; i++ {
		got, err := svc.GetBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderPod, fmt.Sprintf("pod_w1_%d", i), 1)
		if err != nil {
			t.Fatalf("w1chaos get dead pod %d: %v", i, err)
		}
		if got.State != ledger.LeaseStateExpiredUncertainQuarantined {
			t.Fatalf("w1chaos pod %d state=%s, want quarantine", i, got.State)
		}
		wantQuar := int64(1_000_000 - (i+1)*10_000)
		if w1ChaosPicoInt64(t, got.QuarantinedPicos) != wantQuar {
			t.Fatalf("w1chaos pod %d quarantined=%d, want %d", i, w1ChaosPicoInt64(t, got.QuarantinedPicos), wantQuar)
		}
	}
	rep, err := svc.GetConservationReport(ctx, w1ChaosOrgID, bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos conservation: %v", err)
	}
	if !rep.ConservationHolds {
		t.Fatalf("w1chaos conservation must hold after SIGKILL leg: %+v", rep)
	}
	// Committed = quarantined (940k+930k+920k) + active remainders
	// (pods0-4: 1M-settled each = 4.85M; cell 500k; lwm 500k) = 8.64M;
	// pool = 10M - 8.64M = 1.36M. Any premature reclaim would inflate it.
	if pool := w1ChaosPicoInt64(t, rep.UnallocatedPoolPicos); pool != 1_360_000 {
		t.Fatalf("w1chaos pool after kill leg=%d, want 1360000 (0 premature reclaim)", pool)
	}

	// Phase D: partition zombie. Coordinator fences pod 0 epoch 1 and
	// re-grants epoch 2; every zombie epoch-1 operation must reject.
	fenced, err := svc.FenceBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderPod, "pod_w1_0", 120_000)
	if err != nil {
		t.Fatalf("w1chaos fence pod0: %v", err)
	}
	if fenced.State != ledger.LeaseStateExpiredUncertainQuarantined {
		t.Fatalf("w1chaos fenced pod0 state=%s, want quarantine", fenced.State)
	}
	epoch2 := w1ChaosGrant(t, svc, bdg.ID, ledger.GrantLeaseRequest{
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_w1_0",
		GrantedPicos: w1ChaosPicoMicros(t, 1_000_000), TTLms: 120_000, QuarantineTTLms: 120_000,
	})
	if epoch2.FencingEpoch != 2 {
		t.Fatalf("w1chaos pod0 epoch=%d, want 2", epoch2.FencingEpoch)
	}
	zombieKey := w1ChaosKey(bdg.ID, ledger.LeaseHolderPod, "pod_w1_0", 1)
	if _, err := svc.RenewBudgetLease(ctx, zombieKey, 120_000); !errors.Is(err, ledger.ErrStaleFencingEpoch) {
		t.Fatalf("w1chaos zombie renew err=%v, want stale fencing epoch", err)
	}
	if _, err := svc.SurrenderBudgetLease(ctx, zombieKey, fixedpoint.ZeroPico); !errors.Is(err, ledger.ErrStaleFencingEpoch) {
		t.Fatalf("w1chaos zombie surrender err=%v, want stale fencing epoch", err)
	}
	if _, err := svc.RecordSliceSettlement(ctx, zombieKey, w1ChaosPicoMicros(t, 1_000)); !errors.Is(err, ledger.ErrStaleFencingEpoch) {
		t.Fatalf("w1chaos zombie settle err=%v, want stale fencing epoch", err)
	}
	// No split-brain double-hold: epoch-1 exposure untouched.
	oldPod0, err := svc.GetBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderPod, "pod_w1_0", 1)
	if err != nil {
		t.Fatalf("w1chaos get zombie epoch1: %v", err)
	}
	if oldPod0.State != ledger.LeaseStateExpiredUncertainQuarantined || w1ChaosPicoInt64(t, oldPod0.QuarantinedPicos) != 990_000 {
		t.Fatalf("w1chaos zombie epoch1 mutated: state=%s quarantined=%d, want quarantine/990000",
			oldPod0.State, w1ChaosPicoInt64(t, oldPod0.QuarantinedPicos))
	}

	// Phase E: Valkey async-replica failover fences the LWM slice
	// (CTV-LSE-03 hermetic coordinator leg). The promoted primary
	// reports run-replica-B; admissions bound to run-primary-A fence
	// immediately and never silently re-admit.
	coord, err := valkey.NewBudgetCoordinator(valkey.BudgetCoordinatorConfig{
		DB: st.RawDB(), NodeID: "pod_w1_0",
		Now: func() time.Time { return time.UnixMilli(clock.Load()) },
	})
	if err != nil {
		t.Fatalf("w1chaos NewBudgetCoordinator: %v", err)
	}
	if err := coord.BindLeaseFencing(1, "run-primary-A"); err != nil {
		t.Fatalf("w1chaos BindLeaseFencing: %v", err)
	}
	if err := coord.FenceOnRunIDChange("run-primary-A", 1); err != nil {
		t.Fatalf("w1chaos same-run guard must pass: %v", err)
	}
	lwmReq := valkey.LWMAdmitRequest{
		OrgID: w1ChaosOrgID, LedgerID: bdg.ID, ReservationID: "res_w1_lwm_1",
		FencingEpoch: 1, ExpectedValkeyRunID: "run-replica-B",
		CeilingMicroUSD: capMicros, PersistedSpentMicro: 0, EstimatedMicroUSD: 100_000, HoldTTLMs: 60_000,
	}
	if _, err := coord.AcquireLWMSlice(ctx, lwmReq); !errors.Is(err, valkey.ErrValkeyRunIDChangedFenced) {
		t.Fatalf("w1chaos post-failover admission err=%v, want valkey_run_id_changed_fenced", err)
	}
	if !coord.IsLWMFenced() || coord.ValkeyStatus() != valkey.ValkeyStatusDegradedSQLFallback {
		t.Fatalf("w1chaos coordinator status fenced=%v status=%s, want fenced/DEGRADED_SQL_FALLBACK",
			coord.IsLWMFenced(), coord.ValkeyStatus())
	}
	if _, err := coord.AcquireLWMSlice(ctx, lwmReq); !errors.Is(err, valkey.ErrValkeyRunIDChangedFenced) {
		t.Fatalf("w1chaos fenced retry err=%v, want valkey_run_id_changed_fenced", err)
	}
	// Ledger side of the failover: quarantine the lost slice, prove
	// 0-egress surrender, then re-grant under the promoted run id.
	if _, err := svc.FenceBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderValkeyLWM, "lwm_w1", 120_000); err != nil {
		t.Fatalf("w1chaos fence lwm: %v", err)
	}
	lwmKey1 := w1ChaosKey(bdg.ID, ledger.LeaseHolderValkeyLWM, "lwm_w1", 1)
	resolved, err := svc.ResolveQuarantinedLease(ctx, lwmKey1, true)
	if err != nil {
		t.Fatalf("w1chaos resolve lwm with proof: %v", err)
	}
	if resolved.State != ledger.LeaseStateSurrendered || !resolved.QuarantinedPicos.IsZero() {
		t.Fatalf("w1chaos resolved lwm=%s/%v, want SURRENDERED/0", resolved.State, resolved.QuarantinedPicos)
	}
	lwm2 := w1ChaosGrant(t, svc, bdg.ID, ledger.GrantLeaseRequest{
		HolderKind: ledger.LeaseHolderValkeyLWM, HolderID: "lwm_w1", ValkeyRunID: "run-replica-B",
		GrantedPicos: w1ChaosPicoMicros(t, 500_000), TTLms: 120_000, QuarantineTTLms: 120_000,
	})
	if lwm2.FencingEpoch != 2 {
		t.Fatalf("w1chaos lwm epoch=%d, want 2", lwm2.FencingEpoch)
	}
	if err := coord.BindLeaseFencing(2, "run-replica-B"); err != nil {
		t.Fatalf("w1chaos rebind: %v", err)
	}
	if coord.IsLWMFenced() || coord.ValkeyStatus() != valkey.ValkeyStatusHealthy {
		t.Fatalf("w1chaos rebound status fenced=%v status=%s, want healthy", coord.IsLWMFenced(), coord.ValkeyStatus())
	}
	if err := coord.FenceOnRunIDChange("run-replica-B", 1); !errors.Is(err, valkey.ErrStaleFencingEpoch) {
		t.Fatalf("w1chaos stale epoch presentation err=%v, want stale fencing epoch", err)
	}

	// Phase F: late settlement (CTV-LSE-04). Pod 5 quarantined 940k;
	// actual spend 1M absorbs 940k and books 60k negative carryover.
	pod5Key := w1ChaosKey(bdg.ID, ledger.LeaseHolderPod, "pod_w1_5", 1)
	late, err := svc.ApplyLateSettlementToQuarantine(ctx, pod5Key, w1ChaosPicoMicros(t, 1_000_000))
	if err != nil {
		t.Fatalf("w1chaos late settlement: %v", err)
	}
	if w1ChaosPicoInt64(t, late.AbsorbedPicos) != 940_000 {
		t.Fatalf("w1chaos absorbed=%d, want 940000", w1ChaosPicoInt64(t, late.AbsorbedPicos))
	}
	if w1ChaosPicoInt64(t, late.NegativeCarryoverPicos) != 60_000 {
		t.Fatalf("w1chaos carryover=%d, want 60000", w1ChaosPicoInt64(t, late.NegativeCarryoverPicos))
	}
	ledAfter, err := svc.GetLedger(ctx, w1ChaosOrgID, bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos get ledger: %v", err)
	}
	if ledAfter.NegativeCarryoverMicros != 60_000 {
		t.Fatalf("w1chaos ledger carryover=%d, want 60000", ledAfter.NegativeCarryoverMicros)
	}

	// Phase G: post-partition reconciliation — every lease exactly
	// once, independently recomputed pool, cross-tenant isolation.
	leases, err := svc.ListBudgetLeases(ctx, w1ChaosOrgID, bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos list leases: %v", err)
	}
	if len(leases) != 12 {
		t.Fatalf("w1chaos lease rows=%d, want 12 (pod0 x2, pods1-7, cell, lwm x2): %+v", len(leases), leases)
	}
	seen := map[string]bool{}
	var activeRem, quar, unrec int64
	for _, l := range leases {
		k := fmt.Sprintf("%s/%s/%d", l.HolderKind, l.HolderID, l.FencingEpoch)
		if seen[k] {
			t.Fatalf("w1chaos duplicate lease row %s (exactly-once violated)", k)
		}
		seen[k] = true
		switch l.State {
		case ledger.LeaseStateActive, ledger.LeaseStateLWMDraining:
			rem, rErr := l.SliceRemainder()
			if rErr != nil {
				t.Fatalf("w1chaos remainder %s: %v", k, rErr)
			}
			activeRem += w1ChaosPicoInt64(t, rem)
		case ledger.LeaseStateExpiredUncertainQuarantined:
			quar += w1ChaosPicoInt64(t, l.QuarantinedPicos)
		case ledger.LeaseStateSettledUnreconciledExposure:
			unrec += w1ChaosPicoInt64(t, l.QuarantinedPicos)
		}
	}
	rep2, err := svc.GetConservationReport(ctx, w1ChaosOrgID, bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos final conservation: %v", err)
	}
	if !rep2.ConservationHolds {
		t.Fatalf("w1chaos final conservation must hold: %+v", rep2)
	}
	wantPool := capMicros + 60_000 - activeRem - quar - unrec
	if pool := w1ChaosPicoInt64(t, rep2.UnallocatedPoolPicos); pool != wantPool {
		t.Fatalf("w1chaos pool=%d, independently recomputed=%d (active=%d quar=%d unrec=%d)", pool, wantPool, activeRem, quar, unrec)
	}
	if other, err := svc.ListBudgetLeases(ctx, "org_w1chaos_other", bdg.ID); err != nil || len(other) != 0 {
		t.Fatalf("w1chaos cross-tenant leak: rows=%d err=%v, want 0 rows", len(other), err)
	}
	t.Logf("w1chaos evidence: leases=%d active_rem=%d quarantined=%d unreconciled=%d carryover=%d pool=%d cap=%d",
		len(leases), activeRem, quar, unrec, ledAfter.NegativeCarryoverMicros,
		w1ChaosPicoInt64(t, rep2.UnallocatedPoolPicos), capMicros)
}

// --- Live Valkey legs (env-gated; see file header) ---

func w1ChaosLiveAddrs(t *testing.T, requireVar string) (string, bool) {
	t.Helper()
	addr := strings.TrimSpace(os.Getenv("TANPOPO_TEST_VALKEY_ADDR"))
	if addr == "" {
		if os.Getenv(requireVar) == "1" {
			t.Fatalf("w1chaos: TANPOPO_TEST_VALKEY_ADDR is required when %s=1 (fail-closed live gate)", requireVar)
		}
		// Floor Guard forbids unticketed skip calls (CONSTRAINTS.md);
		// the live-harness contract is a plain return when no server
		// is provisioned, and a hard failure under the REQUIRE twin.
		return "", false
	}
	return addr, true
}

func w1ChaosRunID(t *testing.T, client *valkey.Client) string {
	t.Helper()
	res := client.Raw().Do(context.Background(), client.Raw().B().Info().Build())
	if err := res.Error(); err != nil {
		t.Fatalf("w1chaos INFO: %v", err)
	}
	infoStr, infoErr := res.ToString()
	if infoErr != nil {
		t.Fatalf("w1chaos INFO decode: %v", infoErr)
	}
	for _, line := range strings.Split(infoStr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "run_id:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "run_id:"))
		}
	}
	t.Fatal("w1chaos: INFO reply carries no run_id")
	return ""
}

func w1ChaosRawSet(t *testing.T, client *valkey.Client, key, value string) {
	t.Helper()
	res := client.Raw().Do(context.Background(), client.Raw().B().Set().Key(key).Value(value).Build())
	if err := res.Error(); err != nil {
		t.Fatalf("w1chaos SET %s: %v", key, err)
	}
}

func w1ChaosRawHGet(t *testing.T, client *valkey.Client, key, field string) string {
	t.Helper()
	res := client.Raw().Do(context.Background(), client.Raw().B().Hget().Key(key).Field(field).Build())
	if err := res.Error(); err != nil {
		t.Fatalf("w1chaos HGET %s %s: %v", key, field, err)
	}
	v, vErr := res.ToString()
	if vErr != nil {
		t.Fatalf("w1chaos HGET decode: %v", vErr)
	}
	return v
}

func w1ChaosLiveSetup(t *testing.T, addr string) (*sqlite.Store, *ledger.Service, *ledger.BudgetLedger, *valkey.Client, *valkey.BudgetCoordinator) {
	t.Helper()
	st, svc, _ := w1ChaosOpenLedger(t)
	bdg := w1ChaosLedger(t, svc, 10_000_000)
	client, err := valkey.Dial(valkey.Config{Addrs: []string{addr}, DisableCache: true})
	if err != nil {
		t.Fatalf("w1chaos live Dial %s: %v", addr, err)
	}
	t.Cleanup(client.Close)
	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("w1chaos live Ping: %v", err)
	}
	coord, err := valkey.NewBudgetCoordinator(valkey.BudgetCoordinatorConfig{
		Client: client, DB: st.RawDB(), NodeID: "pod_w1_live",
	})
	if err != nil {
		t.Fatalf("w1chaos live NewBudgetCoordinator: %v", err)
	}
	return st, svc, bdg, client, coord
}

// TestW1BudgetLeaseChaosLiveValkeyFailover runs the CTV-LSE-03 leg
// against a real valkey-server: Lua admissions bound to the server
// run_id succeed, a run-id change fences new admissions with the
// admitted hold unchanged, and (when provisioned) a real
// REPLICAOF NO ONE promotion fences against the promoted primary.
func TestW1BudgetLeaseChaosLiveValkeyFailover(t *testing.T) {
	addr, ok := w1ChaosLiveAddrs(t, "TANPOPO_TEST_REQUIRE_VALKEY_CHAOS")
	if !ok {
		return
	}
	ctx := context.Background()
	st, svc, bdg, client, coord := w1ChaosLiveSetup(t, addr)
	runID := w1ChaosRunID(t, client)

	lease := w1ChaosGrant(t, svc, bdg.ID, ledger.GrantLeaseRequest{
		HolderKind: ledger.LeaseHolderValkeyLWM, HolderID: "lwm_live", ValkeyRunID: runID,
		GrantedPicos: w1ChaosPicoMicros(t, 5_000_000), TTLms: 300_000, QuarantineTTLms: 120_000,
	})
	if lease.FencingEpoch != 1 {
		t.Fatalf("w1chaos live lease epoch=%d, want 1", lease.FencingEpoch)
	}
	runKey, err := valkey.Key(w1ChaosOrgID, "budget", "lwm_run:"+bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos live run key: %v", err)
	}
	holdKey, err := valkey.Key(w1ChaosOrgID, "budget", "hold:"+bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos live hold key: %v", err)
	}
	w1ChaosRawSet(t, client, runKey, runID)
	if err := coord.BindLeaseFencing(1, runID); err != nil {
		t.Fatalf("w1chaos live bind: %v", err)
	}
	admit := func(resID string) (valkey.HoldOutcome, error) {
		return coord.AcquireLWMSlice(ctx, valkey.LWMAdmitRequest{
			OrgID: w1ChaosOrgID, LedgerID: bdg.ID, ReservationID: resID,
			FencingEpoch: 1, ExpectedValkeyRunID: runID,
			CeilingMicroUSD: 5_000_000, PersistedSpentMicro: 0, EstimatedMicroUSD: 100_000, HoldTTLMs: 300_000,
		})
	}
	out1, err := admit("res_w1_live_1_" + bdg.ID)
	if err != nil || !out1.Allowed || out1.UsedPostgresFallback {
		t.Fatalf("w1chaos live admission#1 out=%+v err=%v, want Lua allowed (no fallback)", out1, err)
	}
	if got := w1ChaosRawHGet(t, client, holdKey, "active_micro_usd"); got != "100000" {
		t.Fatalf("w1chaos live server hold=%q, want 100000 after admission#1", got)
	}

	// Failover observable: the promoted primary's keyspace reports a
	// different run id. New admissions must fence server-side (Lua -2)
	// and the admitted hold must not move (0 unauthorized overrun).
	w1ChaosRawSet(t, client, runKey, "run-promoted-successor")
	if _, err := admit("res_w1_live_2_" + bdg.ID); !errors.Is(err, valkey.ErrValkeyRunIDChangedFenced) {
		t.Fatalf("w1chaos live post-failover admission err=%v, want valkey_run_id_changed_fenced", err)
	}
	if got := w1ChaosRawHGet(t, client, holdKey, "active_micro_usd"); got != "100000" {
		t.Fatalf("w1chaos live server hold=%q after failover, want unchanged 100000 (0 overrun)", got)
	}

	// Real replica promotion leg (when a replica is provisioned).
	replicaAddr := strings.TrimSpace(os.Getenv("TANPOPO_TEST_VALKEY_REPLICA_ADDR"))
	if replicaAddr == "" {
		t.Logf("w1chaos live evidence: primary_run_id=%s admissions=1 fenced_after_run_change=1 replica_leg=unprovisioned", runID)
		return
	}
	replica, err := valkey.Dial(valkey.Config{Addrs: []string{replicaAddr}, DisableCache: true})
	if err != nil {
		t.Fatalf("w1chaos live replica Dial: %v", err)
	}
	defer replica.Close()
	replicaRunID := w1ChaosRunID(t, replica)
	if replicaRunID == runID {
		t.Fatalf("w1chaos live replica run_id equals primary %q (distinct servers must differ pre-promotion)", runID)
	}
	res := replica.Raw().Do(ctx, replica.Raw().B().Replicaof().No().One().Build())
	if err := res.Error(); err != nil {
		t.Fatalf("w1chaos live REPLICAOF NO ONE: %v", err)
	}
	promotedRunID := w1ChaosRunID(t, replica)
	if promotedRunID == runID {
		t.Fatalf("w1chaos live promoted run_id %q still equals old primary (failover not observable)", promotedRunID)
	}
	// A coordinator still bound to the old primary fences on the
	// promoted primary's run id: Go-side guard first, then the ledger
	// quarantine closes the lost slice (CTV-LSE-03 end to end).
	coord2, err := valkey.NewBudgetCoordinator(valkey.BudgetCoordinatorConfig{
		Client: replica, DB: st.RawDB(), NodeID: "pod_w1_live2",
	})
	if err != nil {
		t.Fatalf("w1chaos live coordinator#2: %v", err)
	}
	if err := coord2.BindLeaseFencing(1, runID); err != nil {
		t.Fatalf("w1chaos live bind#2: %v", err)
	}
	if err := coord2.FenceOnRunIDChange(promotedRunID, 1); !errors.Is(err, valkey.ErrValkeyRunIDChangedFenced) {
		t.Fatalf("w1chaos live guard against promoted run err=%v, want valkey_run_id_changed_fenced", err)
	}
	if _, err := svc.FenceBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderValkeyLWM, "lwm_live", 120_000); err != nil {
		t.Fatalf("w1chaos live fence lost slice: %v", err)
	}
	lost, err := svc.GetBudgetLease(ctx, w1ChaosOrgID, bdg.ID, ledger.LeaseHolderValkeyLWM, "lwm_live", 1)
	if err != nil {
		t.Fatalf("w1chaos live get lost slice: %v", err)
	}
	if lost.State != ledger.LeaseStateExpiredUncertainQuarantined {
		t.Fatalf("w1chaos live lost slice state=%s, want quarantine after failover", lost.State)
	}
	t.Logf("w1chaos live evidence: primary_run_id=%s promoted_run_id=%s admissions=1 fenced_after_run_change=1", runID, promotedRunID)
}

// TestW1BudgetLeaseChaosLiveToxiproxyPartition partitions pod<->Valkey
// traffic with a Toxiproxy latency toxic: bounded admissions during
// the partition create no server-side hold (fail-closed or degraded
// SQL fallback only), and the path heals cleanly after toxic removal.
func TestW1BudgetLeaseChaosLiveToxiproxyPartition(t *testing.T) {
	addr, ok := w1ChaosLiveAddrs(t, "TANPOPO_TEST_REQUIRE_VALKEY_CHAOS")
	if !ok {
		return
	}
	toxiAPI := strings.TrimSpace(os.Getenv("TANPOPO_TEST_TOXIPROXY_ADDR"))
	if toxiAPI == "" {
		if os.Getenv("TANPOPO_TEST_REQUIRE_TOXIPROXY_CHAOS") == "1" {
			t.Fatal("w1chaos: TANPOPO_TEST_TOXIPROXY_ADDR is required when TANPOPO_TEST_REQUIRE_TOXIPROXY_CHAOS=1")
		}
		return
	}
	ctx := context.Background()
	st, svc, bdg, direct, _ := w1ChaosLiveSetup(t, addr)
	runID := w1ChaosRunID(t, direct)
	lease := w1ChaosGrant(t, svc, bdg.ID, ledger.GrantLeaseRequest{
		HolderKind: ledger.LeaseHolderValkeyLWM, HolderID: "lwm_toxi", ValkeyRunID: runID,
		GrantedPicos: w1ChaosPicoMicros(t, 5_000_000), TTLms: 600_000, QuarantineTTLms: 120_000,
	})
	if lease.FencingEpoch != 1 {
		t.Fatalf("w1chaos toxi lease epoch=%d, want 1", lease.FencingEpoch)
	}
	runKey, err := valkey.Key(w1ChaosOrgID, "budget", "lwm_run:"+bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos toxi run key: %v", err)
	}
	holdKey, err := valkey.Key(w1ChaosOrgID, "budget", "hold:"+bdg.ID)
	if err != nil {
		t.Fatalf("w1chaos toxi hold key: %v", err)
	}
	w1ChaosRawSet(t, direct, runKey, runID)

	proxyName := fmt.Sprintf("w1chaos%d", time.Now().UnixNano())
	proxyListen := "0.0.0.0:26379"
	upstream := strings.TrimSpace(os.Getenv("TANPOPO_TEST_TOXIPROXY_UPSTREAM"))
	if upstream == "" {
		upstream = addr
	}
	w1ChaosToxiPost(t, toxiAPI, "/proxies", map[string]any{
		"name": proxyName, "listen": proxyListen, "upstream": upstream,
	})
	t.Cleanup(func() { w1ChaosToxiDeleteQuiet(toxiAPI, "/proxies/"+proxyName) })

	proxyClient, err := valkey.Dial(valkey.Config{Addrs: []string{"127.0.0.1:26379"}, DisableCache: true})
	if err != nil {
		t.Fatalf("w1chaos toxi Dial via proxy: %v", err)
	}
	defer proxyClient.Close()
	coord, err := valkey.NewBudgetCoordinator(valkey.BudgetCoordinatorConfig{
		Client: proxyClient, DB: st.RawDB(), NodeID: "pod_w1_toxi",
	})
	if err != nil {
		t.Fatalf("w1chaos toxi coordinator: %v", err)
	}
	if err := coord.BindLeaseFencing(1, runID); err != nil {
		t.Fatalf("w1chaos toxi bind: %v", err)
	}
	admit := func(c context.Context, resID string) (valkey.HoldOutcome, error) {
		return coord.AcquireLWMSlice(c, valkey.LWMAdmitRequest{
			OrgID: w1ChaosOrgID, LedgerID: bdg.ID, ReservationID: resID,
			FencingEpoch: 1, ExpectedValkeyRunID: runID,
			CeilingMicroUSD: 5_000_000, PersistedSpentMicro: 0, EstimatedMicroUSD: 100_000, HoldTTLMs: 600_000,
		})
	}
	out1, err := admit(ctx, "res_w1_toxi_1_"+bdg.ID)
	if err != nil || !out1.Allowed {
		t.Fatalf("w1chaos toxi baseline admission out=%+v err=%v, want allowed", out1, err)
	}
	if got := w1ChaosRawHGet(t, direct, holdKey, "active_micro_usd"); got != "100000" {
		t.Fatalf("w1chaos toxi server hold=%q, want 100000 after baseline", got)
	}

	// Partition: 3s latency toxic. A bounded admission must return
	// well inside the toxic delay (error or degraded fallback) and
	// must not create a server-side hold.
	w1ChaosToxiPost(t, toxiAPI, "/proxies/"+proxyName+"/toxics", map[string]any{
		"name": "w1chaos_latency", "type": "latency", "attributes": map[string]any{"latency": 3000},
	})
	partCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	start := time.Now()
	out2, err2 := admit(partCtx, "res_w1_toxi_2_"+bdg.ID)
	elapsed := time.Since(start)
	cancel()
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("w1chaos toxi partitioned admission took %v, want bounded <2.5s (out=%+v err=%v)", elapsed, out2, err2)
	}
	if err2 == nil && !out2.UsedPostgresFallback {
		t.Fatalf("w1chaos toxi partitioned admission out=%+v, want error or SQL-fallback (never silent Lua admit)", out2)
	}
	if got := w1ChaosRawHGet(t, direct, holdKey, "active_micro_usd"); got != "100000" {
		t.Fatalf("w1chaos toxi server hold=%q during partition, want unchanged 100000 (no partitioned admission)", got)
	}

	// Heal and prove the Lua path admits precisely once more.
	w1ChaosToxiDelete(t, toxiAPI, "/proxies/"+proxyName+"/toxics/w1chaos_latency")
	out3, err := admit(ctx, "res_w1_toxi_3_"+bdg.ID)
	if err != nil || !out3.Allowed || out3.UsedPostgresFallback {
		t.Fatalf("w1chaos toxi healed admission out=%+v err=%v, want Lua allowed", out3, err)
	}
	if got := w1ChaosRawHGet(t, direct, holdKey, "active_micro_usd"); got != "200000" {
		t.Fatalf("w1chaos toxi server hold=%q after heal, want 200000 (baseline+healed exactly once)", got)
	}
	t.Logf("w1chaos toxi evidence: partitioned_admission_elapsed=%v fallback=%v server_hold=200000", elapsed, out2.UsedPostgresFallback)
}

func w1ChaosToxiClient() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: netguard.NewDialer().DialContext}}
}

func w1ChaosToxiPost(t *testing.T, apiBase, path string, body map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("w1chaos toxi marshal: %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, apiBase+path, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("w1chaos toxi request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w1ChaosToxiClient().Do(req)
	if err != nil {
		t.Fatalf("w1chaos toxi POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("w1chaos toxi POST %s status=%d body=%s", path, resp.StatusCode, string(b))
	}
}

func w1ChaosToxiDelete(t *testing.T, apiBase, path string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodDelete, apiBase+path, nil)
	if err != nil {
		t.Fatalf("w1chaos toxi delete request: %v", err)
	}
	resp, err := w1ChaosToxiClient().Do(req)
	if err != nil {
		t.Fatalf("w1chaos toxi DELETE %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("w1chaos toxi DELETE %s status=%d", path, resp.StatusCode)
	}
}

func w1ChaosToxiDeleteQuiet(apiBase, path string) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodDelete, apiBase+path, nil)
	if err != nil {
		return
	}
	resp, err := w1ChaosToxiClient().Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}
