// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

func picoMicros(t *testing.T, micros uint64) fixedpoint.Uint128Pico {
	t.Helper()
	p, err := fixedpoint.FromUint64(micros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatalf("picoMicros(%d): %v", micros, err)
	}
	return p
}

func picoInt64(t *testing.T, p fixedpoint.Uint128Pico) int64 {
	t.Helper()
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed || rem != 0 {
		t.Fatalf("pico not whole micros: rem=%d overflowed=%v", rem, overflowed)
	}
	return micros
}

func grantTestLedger(t *testing.T, svc *ledger.Service, baseMs, hardLimitMicros int64) *ledger.BudgetLedger {
	t.Helper()
	bdg, err := svc.UpsertLedger(context.Background(), ledger.UpsertLedgerParams{
		OrgID:           "org_finops_01",
		ScopeType:       ledger.ScopeProject,
		ScopeID:         "prj_lease_01",
		PeriodKind:      ledger.PeriodMonthly,
		PeriodStartMs:   baseMs - 10_000,
		PeriodEndMs:     baseMs + 86_400_000,
		HardLimitMicros: hardLimitMicros,
	})
	if err != nil {
		t.Fatalf("UpsertLedger: %v", err)
	}
	return bdg
}

// TestCTVLease01SigkillQuarantine proves CTV-LSE-01: an uncheckpointed pod
// slice ($2.00 of a $10.00 cap) TTL-expires into EXPIRED_UNCERTAIN_QUARANTINED
// with 0 premature reclaim and conservation holding.
func TestCTVLease01SigkillQuarantine(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, clock, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)

	lease, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_sigkill_1",
		GrantedPicos: picoMicros(t, 2_000_000), TTLms: 10_000, QuarantineTTLms: 60_000,
	})
	if err != nil {
		t.Fatalf("GrantBudgetLease: %v", err)
	}
	if lease.FencingEpoch != 1 || lease.State != ledger.LeaseStateActive {
		t.Fatalf("lease epoch/state = %d/%s, want 1/ACTIVE", lease.FencingEpoch, lease.State)
	}
	// Uncheckpointed admitted spend is lost with the pod; the clock passes TTL.
	clock.Store(baseMs + 20_000)
	n, err := svc.ExpireOverdueBudgetLeases(ctx, "org_finops_01", 60_000)
	if err != nil {
		t.Fatalf("ExpireOverdueBudgetLeases: %v", err)
	}
	if n != 1 {
		t.Fatalf("expired count = %d, want 1", n)
	}
	got, err := svc.GetBudgetLease(ctx, "org_finops_01", bdg.ID, ledger.LeaseHolderPod, "pod_sigkill_1", 1)
	if err != nil {
		t.Fatalf("GetBudgetLease: %v", err)
	}
	if got.State != ledger.LeaseStateExpiredUncertainQuarantined {
		t.Fatalf("state = %s, want EXPIRED_UNCERTAIN_QUARANTINED", got.State)
	}
	if q := picoInt64(t, got.QuarantinedPicos); q != 2_000_000 {
		t.Fatalf("quarantined micros = %d, want 2000000", q)
	}
	rep, err := svc.GetConservationReport(ctx, "org_finops_01", bdg.ID)
	if err != nil {
		t.Fatalf("GetConservationReport: %v", err)
	}
	if !rep.ConservationHolds {
		t.Fatalf("conservation must hold: %+v", rep)
	}
	if pool := picoInt64(t, rep.UnallocatedPoolPicos); pool != 8_000_000 {
		t.Fatalf("unallocated pool micros = %d, want 8000000 (0 premature reclaim)", pool)
	}
	if q := picoInt64(t, rep.QuarantinedPicos); q != 2_000_000 {
		t.Fatalf("report quarantined = %d, want 2000000", q)
	}
}

// TestCTVLease02ZombieEpochRejected proves CTV-LSE-02: a partitioned zombie
// presenting superseded fencing_epoch=1 after the coordinator minted epoch 2
// is rejected with stale_budget_lease_fencing_epoch (409).
func TestCTVLease02ZombieEpochRejected(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)
	key1 := ledger.LeaseKey{OrgID: "org_finops_01", LedgerID: bdg.ID, HolderKind: ledger.LeaseHolderPod, HolderID: "pod_zombie_1", Epoch: 1}

	first, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_zombie_1",
		GrantedPicos: picoMicros(t, 1_000_000), TTLms: 60_000,
	})
	if err != nil {
		t.Fatalf("Grant #1: %v", err)
	}
	if first.FencingEpoch != 1 {
		t.Fatalf("epoch = %d, want 1", first.FencingEpoch)
	}
	// Coordinator fences the partitioned pod and re-grants epoch 2.
	if _, err := svc.FenceBudgetLease(ctx, "org_finops_01", bdg.ID, ledger.LeaseHolderPod, "pod_zombie_1", 60_000); err != nil {
		t.Fatalf("FenceBudgetLease: %v", err)
	}
	second, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_zombie_1",
		GrantedPicos: picoMicros(t, 1_000_000), TTLms: 60_000,
	})
	if err != nil {
		t.Fatalf("Grant #2: %v", err)
	}
	if second.FencingEpoch != 2 {
		t.Fatalf("epoch = %d, want 2", second.FencingEpoch)
	}
	// Zombie renew + surrender at epoch 1 must be rejected.
	if _, err := svc.RenewBudgetLease(ctx, key1, 60_000); !errors.Is(err, ledger.ErrStaleFencingEpoch) {
		t.Fatalf("zombie renew err = %v, want stale fencing epoch", err)
	}
	if _, err := svc.SurrenderBudgetLease(ctx, key1, fixedpoint.ZeroPico); !errors.Is(err, ledger.ErrStaleFencingEpoch) {
		t.Fatalf("zombie surrender err = %v, want stale fencing epoch", err)
	}
	// The fenced epoch-1 slice sits in quarantine with full exposure.
	old, err := svc.GetBudgetLease(ctx, "org_finops_01", bdg.ID, ledger.LeaseHolderPod, "pod_zombie_1", 1)
	if err != nil {
		t.Fatalf("GetBudgetLease epoch1: %v", err)
	}
	if old.State != ledger.LeaseStateExpiredUncertainQuarantined {
		t.Fatalf("epoch1 state = %s, want quarantine", old.State)
	}
}

// TestCTVLease04LateSettlementCarryover proves CTV-LSE-04: late $2.30 actual
// on a $2.00 quarantined slice absorbs $2.00 and books $0.30 (300,000 micros)
// to NegativeCarryover.
func TestCTVLease04LateSettlementCarryover(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)

	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_late_1",
		GrantedPicos: picoMicros(t, 2_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if _, err := svc.FenceBudgetLease(ctx, "org_finops_01", bdg.ID, ledger.LeaseHolderPod, "pod_late_1", 60_000); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	key := ledger.LeaseKey{OrgID: "org_finops_01", LedgerID: bdg.ID, HolderKind: ledger.LeaseHolderPod, HolderID: "pod_late_1", Epoch: 1}
	res, err := svc.ApplyLateSettlementToQuarantine(ctx, key, picoMicros(t, 2_300_000))
	if err != nil {
		t.Fatalf("ApplyLateSettlement: %v", err)
	}
	if absorbed := picoInt64(t, res.AbsorbedPicos); absorbed != 2_000_000 {
		t.Fatalf("absorbed = %d, want 2000000", absorbed)
	}
	if carry := picoInt64(t, res.NegativeCarryoverPicos); carry != 300_000 {
		t.Fatalf("negative carryover = %d, want 300000", carry)
	}
	ledAfter, err := svc.GetLedger(ctx, "org_finops_01", bdg.ID)
	if err != nil {
		t.Fatalf("GetLedger: %v", err)
	}
	if ledAfter.NegativeCarryoverMicros != 300_000 {
		t.Fatalf("ledger carryover = %d, want 300000", ledAfter.NegativeCarryoverMicros)
	}
	rep, err := svc.GetConservationReport(ctx, "org_finops_01", bdg.ID)
	if err != nil {
		t.Fatalf("GetConservationReport: %v", err)
	}
	if !rep.ConservationHolds {
		t.Fatalf("conservation must hold after late settlement: %+v", rep)
	}
}

// TestLeaseGrantConservationCap proves grants never exceed the parent hard
// cap in aggregate, and surrendered slices return headroom to the pool.
func TestLeaseGrantConservationCap(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 3_000_000)

	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_a",
		GrantedPicos: picoMicros(t, 2_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant pod_a: %v", err)
	}
	_, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_b",
		GrantedPicos: picoMicros(t, 2_000_000), TTLms: 60_000,
	})
	if !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("over-cap grant err = %v, want project_budget_exceeded", err)
	}
	// Surrender pod_a with 500k settled; remainder returns to the pool.
	key := ledger.LeaseKey{OrgID: "org_finops_01", LedgerID: bdg.ID, HolderKind: ledger.LeaseHolderPod, HolderID: "pod_a", Epoch: 1}
	if _, err := svc.SurrenderBudgetLease(ctx, key, picoMicros(t, 500_000)); err != nil {
		t.Fatalf("Surrender pod_a: %v", err)
	}
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_b",
		GrantedPicos: picoMicros(t, 2_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant pod_b after surrender: %v", err)
	}
}

// TestQuarantineResolutionPaths proves: no-proof resolution before deadline
// is refused; 0-egress proof returns exposure to the pool; deadline aging
// settles as unreconciled exposure.
func TestQuarantineResolutionPaths(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, clock, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)

	mk := func(holder string) ledger.LeaseKey {
		if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
			OrgID: "org_finops_01", LedgerID: bdg.ID,
			HolderKind: ledger.LeaseHolderPod, HolderID: holder,
			GrantedPicos: picoMicros(t, 1_000_000), TTLms: 60_000, QuarantineTTLms: 30_000,
		}); err != nil {
			t.Fatalf("Grant %s: %v", holder, err)
		}
		if _, err := svc.FenceBudgetLease(ctx, "org_finops_01", bdg.ID, ledger.LeaseHolderPod, holder, 30_000); err != nil {
			t.Fatalf("Fence %s: %v", holder, err)
		}
		return ledger.LeaseKey{OrgID: "org_finops_01", LedgerID: bdg.ID, HolderKind: ledger.LeaseHolderPod, HolderID: holder, Epoch: 1}
	}
	kProof := mk("pod_proof")
	kAge := mk("pod_age")

	if _, err := svc.ResolveQuarantinedLease(ctx, kAge, false); !errors.Is(err, ledger.ErrInvalidStateTransition) {
		t.Fatalf("early no-proof resolve err = %v, want invalid transition", err)
	}
	proven, err := svc.ResolveQuarantinedLease(ctx, kProof, true)
	if err != nil {
		t.Fatalf("Resolve with proof: %v", err)
	}
	if proven.State != ledger.LeaseStateSurrendered || !proven.QuarantinedPicos.IsZero() {
		t.Fatalf("proven lease = %s/%v, want SURRENDERED/0", proven.State, proven.QuarantinedPicos)
	}
	rep, err := svc.GetConservationReport(ctx, "org_finops_01", bdg.ID)
	if err != nil {
		t.Fatalf("GetConservationReport: %v", err)
	}
	if pool := picoInt64(t, rep.UnallocatedPoolPicos); pool != 9_000_000 {
		t.Fatalf("pool after proof = %d, want 9000000", pool)
	}
	// Age the second slice past its deadline and settle unreconciled.
	clock.Store(baseMs + 31_000)
	aged, err := svc.ResolveQuarantinedLease(ctx, kAge, false)
	if err != nil {
		t.Fatalf("Resolve aged: %v", err)
	}
	if aged.State != ledger.LeaseStateSettledUnreconciledExposure {
		t.Fatalf("aged state = %s, want SETTLED_UNRECONCILED_EXPOSURE", aged.State)
	}
}

// TestEscrowPostDispatchReleaseForbidden proves BR-037-03: RELEASED_ABORTED
// requires verified 0-egress; any settled picos forbid release.
func TestEscrowPostDispatchReleaseForbidden(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)

	esc, err := svc.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
		ID: "fil_leaseescrow01", OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdg.ID,
		EscrowKind: "BATCH_ESCROW", OwnerResourceID: "bat_job_1",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, 5_000_000),
		ExpiresAtMs: baseMs + 86_400_000,
	})
	if err != nil {
		t.Fatalf("CreateBudgetEscrow: %v", err)
	}
	if esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow state = %s", esc.State)
	}
	// No proof -> forbidden.
	if _, err := svc.ReleaseBudgetEscrow(ctx, "org_finops_01", esc.ID, false); !errors.Is(err, ledger.ErrPostDispatchEscrowReleaseForbidden) {
		t.Fatalf("release without proof err = %v, want post_dispatch_escrow_release_forbidden", err)
	}
	// With proof and zero settled -> RELEASED_ABORTED.
	rel, err := svc.ReleaseBudgetEscrow(ctx, "org_finops_01", esc.ID, true)
	if err != nil {
		t.Fatalf("Release with proof: %v", err)
	}
	if rel.State != ledger.EscrowStateReleasedAborted {
		t.Fatalf("state = %s, want RELEASED_ABORTED", rel.State)
	}
	// Settled escrow can never release-abort, even with proof.
	esc2, err := svc.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
		ID: "fil_leaseescrow02", OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdg.ID,
		EscrowKind: "SESSION_ESCROW", OwnerResourceID: "ses_1",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, 5_000_000),
		ExpiresAtMs: baseMs + 86_400_000,
	})
	if err != nil {
		t.Fatalf("CreateBudgetEscrow #2: %v", err)
	}
	if _, err := svc.SettleBudgetEscrow(ctx, "org_finops_01", esc2.ID, picoMicros(t, 1_000_000), "ACTUAL"); err != nil {
		t.Fatalf("SettleBudgetEscrow: %v", err)
	}
	if _, err := svc.ReleaseBudgetEscrow(ctx, "org_finops_01", esc2.ID, true); !errors.Is(err, ledger.ErrInvalidStateTransition) {
		t.Fatalf("release settled escrow err = %v, want invalid transition", err)
	}
}

// TestDeleteLedgerPreservesSettlements proves AC-038-03 delete lifecycle at
// the ledger layer: the budget row retires, settlements remain queryable.
func TestDeleteLedgerPreservesSettlements(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)

	res, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: "org_finops_01", ProjectID: "prj_lease_01", EnvID: "env_01",
		VirtualKeyID: "vky_01", RequestID: "req_del_01", HoldMicros: 1_000,
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	// Delete refused while a hold is in flight.
	if err := svc.DeleteBudgetLedger(ctx, "org_finops_01", bdg.ID); !errors.Is(err, ledger.ErrInvalidStateTransition) {
		t.Fatalf("delete with hold err = %v, want invalid transition", err)
	}
	if _, err := svc.Release(ctx, "org_finops_01", res.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := svc.DeleteBudgetLedger(ctx, "org_finops_01", bdg.ID); err != nil {
		t.Fatalf("DeleteBudgetLedger: %v", err)
	}
	if _, err := svc.GetLedger(ctx, "org_finops_01", bdg.ID); !errors.Is(err, ledger.ErrNotFound) {
		t.Fatalf("get deleted err = %v, want ErrNotFound", err)
	}
}

func TestLeaseTenantIsolation(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_iso",
		GrantedPicos: picoMicros(t, 1_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	// Cross-tenant list must never leak the other org's slices (SA Low):
	// on SQLite the org-scoped query returns empty; assert unconditionally.
	if leaked := mustList(t, svc, ctx, "org_other_tenant", bdg.ID); len(leaked) != 0 {
		t.Fatalf("cross-tenant lease leak: %d rows", len(leaked))
	}
}

func mustList(t *testing.T, svc *ledger.Service, ctx context.Context, orgID, ledgerID string) []ledger.BudgetLease {
	t.Helper()
	out, err := svc.ListBudgetLeases(ctx, orgID, ledgerID)
	if err != nil {
		return nil
	}
	return out
}

// TestGrantCapCountsHoldsAndEscrows is the C-1 regression: reserved holds
// and active escrows commit against the same hard cap as lease grants
// (8M hold + 8M lease must never both fit a 10M cap).
func TestGrantCapCountsHoldsAndEscrows(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)

	res, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: "org_finops_01", ProjectID: "prj_lease_01", EnvID: "env_01",
		VirtualKeyID: "vky_01", RequestID: "req_cap_01", HoldMicros: 8_000_000,
	})
	if err != nil {
		t.Fatalf("Reserve 8M: %v", err)
	}
	_, err = svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_cap",
		GrantedPicos: picoMicros(t, 8_000_000), TTLms: 60_000,
	})
	if !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("grant over hold-committed cap err = %v, want project_budget_exceeded", err)
	}
	if _, err := svc.Release(ctx, "org_finops_01", res.ID); err != nil {
		t.Fatalf("Release hold: %v", err)
	}
	// Escrow 8M commits; a second 8M escrow and an 8M lease must both fail.
	if _, err := svc.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
		ID: "fil_capescrow001", OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdg.ID,
		EscrowKind: "BATCH_ESCROW", OwnerResourceID: "bat_cap_1",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, 8_000_000),
		ExpiresAtMs: baseMs + 86_400_000,
	}); err != nil {
		t.Fatalf("CreateBudgetEscrow 8M: %v", err)
	}
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_cap",
		GrantedPicos: picoMicros(t, 8_000_000), TTLms: 60_000,
	}); !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("grant over escrow-committed cap err = %v, want project_budget_exceeded", err)
	}
	if _, err := svc.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
		ID: "fil_capescrow002", OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdg.ID,
		EscrowKind: "BATCH_ESCROW", OwnerResourceID: "bat_cap_2",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, 8_000_000),
		ExpiresAtMs: baseMs + 86_400_000,
	}); !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("second escrow over cap err = %v, want project_budget_exceeded", err)
	}
	// C-1 reverse ordering (CR cycle-2): lease first, then Reserve must deny.
	bdgRev, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: "org_finops_01", ScopeType: ledger.ScopeProject, ScopeID: "prj_lease_03",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: baseMs - 10_000,
		PeriodEndMs: baseMs + 86_400_000, HardLimitMicros: 10_000_000,
	})
	if err != nil {
		t.Fatalf("UpsertLedger reverse: %v", err)
	}
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdgRev.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_rev",
		GrantedPicos: picoMicros(t, 8_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant reverse lease: %v", err)
	}
	if _, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: "org_finops_01", ProjectID: "prj_lease_03", EnvID: "env_01",
		VirtualKeyID: "vky_01", RequestID: "req_cap_rev", HoldMicros: 8_000_000,
	}); !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("reverse Reserve err = %v, want project_budget_exceeded (C-1 reverse)", err)
	}
	// DeltaReserve reverse: 1M hold + 8M lease fits; delta to 8M must deny.
	bdgD, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: "org_finops_01", ScopeType: ledger.ScopeProject, ScopeID: "prj_lease_04",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: baseMs - 10_000,
		PeriodEndMs: baseMs + 86_400_000, HardLimitMicros: 10_000_000,
	})
	if err != nil {
		t.Fatalf("UpsertLedger delta: %v", err)
	}
	resD, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: "org_finops_01", ProjectID: "prj_lease_04", EnvID: "env_01",
		VirtualKeyID: "vky_01", RequestID: "req_cap_delta", HoldMicros: 1_000_000,
	})
	if err != nil {
		t.Fatalf("Reserve 1M: %v", err)
	}
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdgD.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_delta",
		GrantedPicos: picoMicros(t, 8_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant delta lease (1M hold + 8M <= 10M): %v", err)
	}
	if _, err := svc.DeltaReserve(ctx, ledger.DeltaReserveRequest{
		OrgID: "org_finops_01", ReservationID: resD.ID, NewHoldMicros: 8_000_000,
	}); !errors.Is(err, ledger.ErrBudgetExceeded) {
		t.Fatalf("DeltaReserve err = %v, want project_budget_exceeded (C-1 reverse)", err)
	}
}

// TestSurrenderRejectsSettledRegression is the R-2 regression; it also
// asserts R-1 (RecordSliceSettlement returns the updated lease).
func TestSurrenderRejectsSettledRegression(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_r2",
		GrantedPicos: picoMicros(t, 2_000_000), TTLms: 60_000,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	key := ledger.LeaseKey{OrgID: "org_finops_01", LedgerID: bdg.ID, HolderKind: ledger.LeaseHolderPod, HolderID: "pod_r2", Epoch: 1}
	rec, err := svc.RecordSliceSettlement(ctx, key, picoMicros(t, 400_000))
	if err != nil {
		t.Fatalf("RecordSliceSettlement: %v", err)
	}
	if got := picoInt64(t, rec.SettledFromSlicePicos); got != 400_000 {
		t.Fatalf("returned settled-from-slice = %d, want 400000 (R-1)", got)
	}
	if _, err := svc.SurrenderBudgetLease(ctx, key, picoMicros(t, 100_000)); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("regressing surrender err = %v, want ErrInvalidInput (R-2)", err)
	}
	if _, err := svc.SurrenderBudgetLease(ctx, key, picoMicros(t, 400_000)); err != nil {
		t.Fatalf("monotonic surrender: %v", err)
	}
}

// TestDeleteRefusedUnreconciledAndActiveEscrow is the R-4 regression:
// SETTLED_UNRECONCILED_EXPOSURE slices and active escrows block delete.
func TestDeleteRefusedUnreconciledAndActiveEscrow(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, clock, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)
	if _, err := svc.GrantBudgetLease(ctx, ledger.GrantLeaseRequest{
		OrgID: "org_finops_01", LedgerID: bdg.ID,
		HolderKind: ledger.LeaseHolderPod, HolderID: "pod_r4",
		GrantedPicos: picoMicros(t, 1_000_000), TTLms: 60_000, QuarantineTTLms: 10_000,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if _, err := svc.FenceBudgetLease(ctx, "org_finops_01", bdg.ID, ledger.LeaseHolderPod, "pod_r4", 10_000); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	key := ledger.LeaseKey{OrgID: "org_finops_01", LedgerID: bdg.ID, HolderKind: ledger.LeaseHolderPod, HolderID: "pod_r4", Epoch: 1}
	clock.Store(baseMs + 20_000)
	if _, err := svc.ResolveQuarantinedLease(ctx, key, false); err != nil {
		t.Fatalf("Resolve aged: %v", err)
	}
	if err := svc.DeleteBudgetLedger(ctx, "org_finops_01", bdg.ID); !errors.Is(err, ledger.ErrInvalidStateTransition) {
		t.Fatalf("delete with unreconciled exposure err = %v, want invalid transition (R-4)", err)
	}
	// Escrow-blocked delete on a second ledger.
	bdg2, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: "org_finops_01", ScopeType: ledger.ScopeProject, ScopeID: "prj_lease_02",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: baseMs - 10_000,
		PeriodEndMs: baseMs + 86_400_000, HardLimitMicros: 10_000_000,
	})
	if err != nil {
		t.Fatalf("UpsertLedger #2: %v", err)
	}
	if _, err := svc.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
		ID: "fil_r4escrow0001", OrgID: "org_finops_01",
		ProjectID: "prj_lease_02", EnvID: "env_01", LedgerID: bdg2.ID,
		EscrowKind: "SESSION_ESCROW", OwnerResourceID: "ses_r4",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, 1_000_000),
		ExpiresAtMs: baseMs + 86_400_000,
	}); err != nil {
		t.Fatalf("CreateBudgetEscrow: %v", err)
	}
	if err := svc.DeleteBudgetLedger(ctx, "org_finops_01", bdg2.ID); !errors.Is(err, ledger.ErrInvalidStateTransition) {
		t.Fatalf("delete with active escrow err = %v, want invalid transition (R-4)", err)
	}
}
