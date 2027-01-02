// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sqlite

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// TestTP0051DerivationTriggersPreserveRemainder pins MEDIUM-2 from the
// Security Auditor review of 696be4a6: SQLite derivation triggers must
// compute *_picos from BOTH *_micros and the *_pico_rem column (never a
// literal zero remainder), so a rem-aware dual-write tuple survives intact
// and micros-only legacy writes converge with rem = 0.
func TestTP0051DerivationTriggersPreserveRemainder(t *testing.T) {
	t.Parallel()
	st := openTempStore(t, clock.NewFakeClock(time.UnixMilli(1700000000000)))
	ctx := context.Background()
	db := st.RawDB()

	digest := func(c string) string { return "hmac-sha256:" + strings.Repeat(c, 64) }
	if _, err := db.ExecContext(ctx, `INSERT INTO organizations (id, slug, display_name, witness_org_digest, created_at_ms, updated_at_ms) VALUES ('org_51','tp0051','TP0051',?,1700000000000,1700000000000)`, digest("a")); err != nil {
		t.Fatalf("seed org: %v", err)
	}

	insertLedger := func(id string, periodStart int64, micros int64, rem int64, picos string) {
		t.Helper()
		if picos == "" {
			if _, err := db.ExecContext(ctx, `INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, created_at_ms, updated_at_ms) VALUES (?, 'org_51', 'ORG', 'org_51', 'MONTHLY', ?, 100000, ?, ?, 1700000000000, 1700000000000)`, id, periodStart, micros, rem); err != nil {
				t.Fatalf("insert ledger %s: %v", id, err)
			}
			return
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, hard_limit_picos, created_at_ms, updated_at_ms) VALUES (?, 'org_51', 'ORG', 'org_51', 'MONTHLY', ?, 100000, ?, ?, ?, 1700000000000, 1700000000000)`, id, periodStart, micros, rem, picos); err != nil {
			t.Fatalf("insert ledger %s: %v", id, err)
		}
	}
	wantPicos := func(micros, rem int64) string {
		return fmt.Sprintf("%038d", micros*1000000+rem)
	}
	readPicos := func(id string) string {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, `SELECT hard_limit_picos FROM budget_ledgers WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("read ledger %s: %v", id, err)
		}
		return got
	}

	// Micros-only legacy write (picos + rem omitted): rem defaults to 0.
	insertLedger("led_rem0", 0, 5, 0, "")
	if got, want := readPicos("led_rem0"), wantPicos(5, 0); got != want {
		t.Fatalf("led_rem0 picos = %s, want %s", got, want)
	}
	// Rem-aware write: micros column carries remainder, picos omitted.
	insertLedger("led_rem7", 1000, 5, 7, "")
	if got, want := readPicos("led_rem7"), wantPicos(5, 7); got != want {
		t.Fatalf("led_rem7 picos = %s, want %s (remainder must survive derivation)", got, want)
	}
	// Consistent explicit dual-write tuple must be preserved verbatim.
	insertLedger("led_explicit", 2000, 5, 7, wantPicos(5, 7))
	if got, want := readPicos("led_explicit"), wantPicos(5, 7); got != want {
		t.Fatalf("led_explicit picos = %s, want %s", got, want)
	}
	// Micros UPDATE re-derives with the stored remainder.
	if _, err := db.ExecContext(ctx, `UPDATE budget_ledgers SET hard_limit_micros = 6 WHERE id = 'led_rem7'`); err != nil {
		t.Fatalf("update ledger micros: %v", err)
	}
	if got, want := readPicos("led_rem7"), wantPicos(6, 7); got != want {
		t.Fatalf("led_rem7 after micros update picos = %s, want %s", got, want)
	}
	// Rem UPDATE re-derives (UPDATE OF includes rem columns).
	if _, err := db.ExecContext(ctx, `UPDATE budget_ledgers SET hard_limit_pico_rem = 9 WHERE id = 'led_rem7'`); err != nil {
		t.Fatalf("update ledger rem: %v", err)
	}
	if got, want := readPicos("led_rem7"), wantPicos(6, 9); got != want {
		t.Fatalf("led_rem7 after rem update picos = %s, want %s", got, want)
	}
}
