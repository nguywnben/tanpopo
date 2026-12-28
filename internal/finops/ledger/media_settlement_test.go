// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
)

func mustMediaEscrow(t *testing.T, svc *ledger.Service, bdgID string, baseMs int64, id string, micros uint64) *ledger.BudgetEscrow {
	t.Helper()
	esc, err := svc.CreateBudgetEscrow(context.Background(), ledger.CreateEscrowRequest{
		ID: id, OrgID: "org_finops_01",
		ProjectID: "prj_lease_01", EnvID: "env_01", LedgerID: bdgID,
		EscrowKind: "MEDIA_ESCROW", OwnerResourceID: "tpv_media_1",
		BillingPeriodRefMs: baseMs, EscrowedPicos: picoMicros(t, micros),
		ExpiresAtMs: baseMs + 86_400_000,
	})
	if err != nil {
		t.Fatalf("CreateBudgetEscrow: %v", err)
	}
	return esc
}

func TestSettleMediaEscrowConservationAndReplay(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	esc := mustMediaEscrow(t, svc, bdg.ID, baseMs, "esc_medsettle01", 1_000_000)

	out, err := svc.SettleMediaEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 400_000), "ACTUAL")
	if err != nil {
		t.Fatal(err)
	}
	if out.State != ledger.EscrowStateSettledActual {
		t.Fatalf("state = %s, want SETTLED_ACTUAL", out.State)
	}
	if got := picoInt64(t, out.SettledPicos); got != 400_000 {
		t.Fatalf("settled = %d micros, want 400000", got)
	}
	if got := picoInt64(t, out.ReleasedPicos); got != 600_000 {
		t.Fatalf("released = %d micros, want 600000 (settled+released==escrowed)", got)
	}
	// Idempotent replay returns the winner row unchanged.
	again, err := svc.SettleMediaEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 999_999), "UNRECONCILED")
	if err != nil {
		t.Fatal(err)
	}
	if again.State != ledger.EscrowStateSettledActual || picoInt64(t, again.SettledPicos) != 400_000 {
		t.Fatalf("replay = %s/%d micros, want winner SETTLED_ACTUAL/400000", again.State, picoInt64(t, again.SettledPicos))
	}
}

func TestSettleMediaEscrowKindGuardAndCap(t *testing.T) {
	ctx := context.Background()
	const baseMs = 1_700_000_000_000
	_, svc, _, _, _ := openLedgerFixture(t, baseMs)
	bdg := grantTestLedger(t, svc, baseMs, 100_000_000)
	sess := mustSessionEscrow(t, svc, bdg.ID, baseMs, "esc_seskind01", 1_000_000)
	if _, err := svc.SettleMediaEscrow(ctx, "org_finops_01", sess.ID, picoMicros(t, 1), "ACTUAL"); !errors.Is(err, ledger.ErrInvalidInput) {
		t.Fatalf("session escrow via media settler err = %v, want ErrInvalidInput", err)
	}
	esc := mustMediaEscrow(t, svc, bdg.ID, baseMs, "esc_medcap00001", 1_000)
	out, err := svc.SettleMediaEscrow(ctx, "org_finops_01", esc.ID, picoMicros(t, 5_000), "UNRECONCILED")
	if err != nil {
		t.Fatal(err)
	}
	if picoInt64(t, out.SettledPicos) != 1_000 || picoInt64(t, out.ReleasedPicos) != 0 {
		t.Fatalf("capped settle = settled %d released %d, want 1000/0", picoInt64(t, out.SettledPicos), picoInt64(t, out.ReleasedPicos))
	}
	if out.State != ledger.EscrowStateSettledUnreconciled {
		t.Fatalf("state = %s, want SETTLED_UNRECONCILED", out.State)
	}
}
