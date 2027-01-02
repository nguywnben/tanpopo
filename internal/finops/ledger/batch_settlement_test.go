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

func mustEscrow(t *testing.T, svc *ledger.Service, bdgID string, baseMs int64, id string, micros uint64) *ledger.BudgetEscrow {
	t.Helper()
	esc, err := svc.CreateBudgetEscrow(context.Background(), ledger.CreateEscrowRequest{
		ID: id, OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdgID,
		EscrowKind: "BATCH_ESCROW", OwnerResourceID: "bat_job_1",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, micros),
		ExpiresAtMs: baseMs + 86_400_000,
	})
	if err != nil {
		t.Fatalf("CreateBudgetEscrow: %v", err)
	}
	return esc
}

func TestSettleBatchEscrowReleasesOnlyUnexecutedRemainder(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	esc := mustEscrow(t, svc, bdg.ID, baseMs, "esc_batchsettle01", 20_000_000)

	// 850/1000 billed items: settle 17M of 20M, release 3M remainder.
	out, err := svc.SettleBatchEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 17_000_000), "ACTUAL")
	if err != nil {
		t.Fatal(err)
	}
	if out.State != ledger.EscrowStateSettledActual {
		t.Fatalf("state = %s, want SETTLED_ACTUAL", out.State)
	}
	if got := picoInt64(t, out.SettledPicos); got != 17_000_000 {
		t.Fatalf("settled micros = %d, want 17000000", got)
	}
	if got := picoInt64(t, out.ReleasedPicos); got != 3_000_000 {
		t.Fatalf("released micros = %d, want 3000000", got)
	}
	sum, err := out.SettledPicos.Add(out.ReleasedPicos)
	if err != nil || sum.Cmp(out.EscrowedPicos) != 0 {
		t.Fatalf("settled+released != escrowed: %v %v", sum, err)
	}

	// Idempotent replay with different numbers returns winner verbatim.
	replay, err := svc.SettleBatchEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 1), "UNRECONCILED")
	if err != nil {
		t.Fatal(err)
	}
	if replay.State != ledger.EscrowStateSettledActual || picoInt64(t, replay.SettledPicos) != 17_000_000 {
		t.Fatalf("replay = %s/%d micros, want SETTLED_ACTUAL/17000000", replay.State, picoInt64(t, replay.SettledPicos))
	}
}

func TestSettleBatchEscrowCapsAtEscrowedAndValidatesAccuracy(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	esc := mustEscrow(t, svc, bdg.ID, baseMs, "esc_batchcap01", 5_000_000)

	if _, err := svc.SettleBatchEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 1), "SIDEWAYS"); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("bad accuracy err = %v, want ErrInvalidInput", err)
	}
	// Incurred above escrow (delayed post-cancel continuation overrun):
	// settled caps at escrowed, released is exactly zero.
	out, err := svc.SettleBatchEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 8_000_000), "UNRECONCILED")
	if err != nil {
		t.Fatal(err)
	}
	if out.State != ledger.EscrowStateSettledUnreconciled {
		t.Fatalf("state = %s, want SETTLED_UNRECONCILED", out.State)
	}
	if picoInt64(t, out.SettledPicos) != 5_000_000 || !out.ReleasedPicos.IsZero() {
		t.Fatalf("settled/released = %s/%s, want 5000000/0", out.SettledPicos, out.ReleasedPicos)
	}
	// Sub-micro remainder preserved exactly (pico_rem split).
	esc2 := mustEscrow(t, svc, bdg.ID, baseMs, "esc_batchpico01", 2)
	odd := fixedpoint.Uint128Pico{Lo: 1_500_000} // 1 micro + 500k rem
	out2, err := svc.SettleBatchEscrow(ctx, "org_finops_01", esc2.ID, odd, "ACTUAL")
	if err != nil {
		t.Fatal(err)
	}
	if out2.SettledPicos.Cmp(odd) != 0 {
		t.Fatalf("settled = %s, want %s", out2.SettledPicos, odd)
	}
	wantReleased := fixedpoint.Uint128Pico{Lo: 500_000}
	if out2.ReleasedPicos.Cmp(wantReleased) != 0 {
		t.Fatalf("released = %s, want %s", out2.ReleasedPicos, wantReleased)
	}
}

func TestResolveActiveLedgersScopeChain(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	ids, err := svc.ResolveActiveLedgers(ctx, "org_finops_01", "prj_lease_01", "env_01", "vky_none")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != bdg.ID {
		t.Fatalf("ids = %v, want [%s]", ids, bdg.ID)
	}
	if _, err := svc.ResolveActiveLedgers(ctx, "org_finops_01", "prj_missing", "env_x", "vky_x"); !errors.Is(err, ledger.ErrNotFound) {
		t.Fatalf("missing scope err = %v, want ErrNotFound", err)
	}
}
