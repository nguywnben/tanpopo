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

func mustSessionEscrow(t *testing.T, svc *ledger.Service, bdgID string, baseMs int64, id string, micros uint64) *ledger.BudgetEscrow {
	t.Helper()
	esc, err := svc.CreateBudgetEscrow(context.Background(), ledger.CreateEscrowRequest{
		ID: id, OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdgID,
		EscrowKind: "SESSION_ESCROW", OwnerResourceID: "rts_session_1",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, micros),
		ExpiresAtMs: baseMs + 3_600_000,
	})
	if err != nil {
		t.Fatalf("CreateBudgetEscrow: %v", err)
	}
	return esc
}

func TestExtendSessionEscrowRollingTranche(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	esc := mustSessionEscrow(t, svc, bdg.ID, baseMs, "esc_sesextend01", 5_000_000)

	// 30s tranche: +2M micros escrowed, expiry only moves forward.
	out, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 2_000_000), baseMs+3_900_000)
	if err != nil {
		t.Fatal(err)
	}
	if got := picoInt64(t, out.EscrowedPicos); got != 7_000_000 {
		t.Fatalf("escrowed = %d micros, want 7000000", got)
	}
	if out.ExpiresAtMs != baseMs+3_900_000 || out.State != ledger.EscrowStateActive {
		t.Fatalf("expiry/state = %d/%s, want %d/ESCROW_ACTIVE", out.ExpiresAtMs, out.State, baseMs+3_900_000)
	}
	// Backward expiry and zero tranche fail closed, escrow untouched.
	if _, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 1), baseMs+1_000); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("backward expiry err = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", esc.ID, fixedpoint.Uint128Pico{}, baseMs+4_000_000); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("zero tranche err = %v, want ErrInvalidInput", err)
	}
	again, err := svc.GetBudgetEscrow(ctx, "org_finops_01", esc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if picoInt64(t, again.EscrowedPicos) != 7_000_000 {
		t.Fatalf("escrowed after failed extends = %d, want 7000000", picoInt64(t, again.EscrowedPicos))
	}
}

func TestExtendSessionEscrowRespectsHardCapAndKind(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 10_000_000)
	esc := mustSessionEscrow(t, svc, bdg.ID, baseMs, "esc_sescap00001", 8_000_000)

	// Tranche pushing committed total over the 10M cap fails closed.
	var budgetErr *ledger.BudgetExceededError
	if _, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 3_000_000), baseMs+3_900_000); !errors.As(err, &budgetErr) {
		t.Fatalf("over-cap tranche err = %v, want BudgetExceededError", err)
	}
	after, err := svc.GetBudgetEscrow(ctx, "org_finops_01", esc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if picoInt64(t, after.EscrowedPicos) != 8_000_000 || after.State != ledger.EscrowStateActive {
		t.Fatalf("escrow after rejected tranche = %d/%s, want 8000000/ESCROW_ACTIVE", picoInt64(t, after.EscrowedPicos), after.State)
	}

	// Kind guard: a BATCH_ESCROW cannot be tranche-extended or
	// session-settled through these APIs.
	batch := mustEscrow(t, svc, bdg.ID, baseMs, "esc_seskind0001", 1_000_000)
	if _, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", batch.ID, picoMicros(t, 1), baseMs+3_900_000); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("extend BATCH_ESCROW err = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.SettleSessionEscrow(ctx, "org_finops_01", batch.ID, picoMicros(t, 1), "ACTUAL"); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("settle BATCH_ESCROW err = %v, want ErrInvalidInput", err)
	}
}

func TestSettleSessionEscrowConservationAndReplay(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	esc := mustSessionEscrow(t, svc, bdg.ID, baseMs, "esc_sessettle01", 6_000_000)

	// Extend first (rolling tranches), then settle incurred ACTUAL:
	// settled+released must equal the extended escrowed total.
	if _, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 4_000_000), baseMs+3_900_000); err != nil {
		t.Fatal(err)
	}
	out, err := svc.SettleSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 7_500_000), "ACTUAL")
	if err != nil {
		t.Fatal(err)
	}
	if out.State != ledger.EscrowStateSettledActual {
		t.Fatalf("state = %s, want SETTLED_ACTUAL", out.State)
	}
	sum, err := out.SettledPicos.Add(out.ReleasedPicos)
	if err != nil || sum.Cmp(out.EscrowedPicos) != 0 || picoInt64(t, out.EscrowedPicos) != 10_000_000 {
		t.Fatalf("settled+released != extended escrowed (err=%v escrowed=%d)", err, picoInt64(t, out.EscrowedPicos))
	}
	// Settled escrow rejects further tranches.
	if _, err := svc.ExtendSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 1), baseMs+4_000_000); !errors.Is(err, ledger.ErrInvalidStateTransition) {
		t.Fatalf("extend settled escrow err = %v, want ErrInvalidStateTransition", err)
	}
	// Idempotent replay returns the winner verbatim.
	replay, err := svc.SettleSessionEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 1), "UNRECONCILED")
	if err != nil {
		t.Fatal(err)
	}
	if replay.State != ledger.EscrowStateSettledActual || picoInt64(t, replay.SettledPicos) != 7_500_000 {
		t.Fatalf("replay = %s/%d, want SETTLED_ACTUAL/7500000", replay.State, picoInt64(t, replay.SettledPicos))
	}
	// Unknown-usage redeemed session: full escrow UNRECONCILED, never 0.
	esc2 := mustSessionEscrow(t, svc, bdg.ID, baseMs, "esc_sesrecon001", 3_000_000)
	out2, err := svc.SettleSessionEscrow(ctx, "org_finops_01", esc2.ID, out2Full(t, esc2), "UNRECONCILED")
	if err != nil {
		t.Fatal(err)
	}
	if picoInt64(t, out2.SettledPicos) != 3_000_000 || !out2.ReleasedPicos.IsZero() {
		t.Fatalf("unreconciled settle = %d/%d, want 3000000/0", picoInt64(t, out2.SettledPicos), picoInt64(t, out2.ReleasedPicos))
	}
}

func out2Full(t *testing.T, esc *ledger.BudgetEscrow) fixedpoint.Uint128Pico {
	t.Helper()
	return esc.EscrowedPicos
}
