// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package rollup_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/rollup"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

func mustNY(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	return loc
}

func TestPeriodWindowInTZCrossMidnightAttribution(t *testing.T) {
	loc := mustNY(t)
	// Reservation stamped 2026-11-30 23:59:50 in New York; stream settles
	// 2026-12-01 00:00:15 local (AC-039-01). The stamped November period
	// must win with zero skew.
	reservationMs := time.Date(2026, 11, 30, 23, 59, 50, 0, loc).UnixMilli()
	settledMs := time.Date(2026, 12, 1, 0, 0, 15, 0, loc).UnixMilli()
	ref, err := rollup.BillingPeriodRefMs("America/New_York", reservationMs, settledMs, rollup.PeriodMonthly)
	if err != nil {
		t.Fatalf("BillingPeriodRefMs: %v", err)
	}
	wantRef := time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UnixMilli()
	if ref != wantRef {
		t.Fatalf("cross-midnight ref = %d, want November start %d", ref, wantRef)
	}
	// Without a reservation stamp, attribution falls back to the settled
	// instant's own period (December), never a skewed boundary.
	ref2, err := rollup.BillingPeriodRefMs("America/New_York", 0, settledMs, rollup.PeriodMonthly)
	if err != nil {
		t.Fatalf("BillingPeriodRefMs fallback: %v", err)
	}
	wantDec := time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UnixMilli()
	if ref2 != wantDec {
		t.Fatalf("fallback ref = %d, want December start %d", ref2, wantDec)
	}
}

func TestPeriodWindowInTZKindsAndValidation(t *testing.T) {
	loc := mustNY(t)
	at := time.Date(2026, 3, 8, 12, 0, 0, 0, loc).UnixMilli() // DST spring-forward day
	start, end, err := rollup.PeriodWindowInTZ("America/New_York", at, rollup.PeriodDaily)
	if err != nil {
		t.Fatalf("daily: %v", err)
	}
	if start != time.Date(2026, 3, 8, 0, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("daily start = %d", start)
	}
	if end-start != 23*time.Hour.Milliseconds() {
		t.Fatalf("spring-forward day length = %d ms, want 23h", end-start)
	}
	// 2026-03-08 is a Sunday; weekly window starts Monday 2026-03-02.
	wStart, wEnd, err := rollup.PeriodWindowInTZ("America/New_York", at, rollup.PeriodWeekly)
	if err != nil {
		t.Fatalf("weekly: %v", err)
	}
	if wStart != time.Date(2026, 3, 2, 0, 0, 0, 0, loc).UnixMilli() || wEnd != time.Date(2026, 3, 9, 0, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("weekly window = [%d,%d)", wStart, wEnd)
	}
	if _, _, err := rollup.PeriodWindowInTZ("Not/AZone", at, rollup.PeriodDaily); err == nil {
		t.Fatal("invalid IANA timezone must fail")
	}
	if _, _, err := rollup.PeriodWindowInTZ("UTC", at, "YEARLY"); err == nil {
		t.Fatal("unknown period kind must fail")
	}
}

type rollup0072Fixture struct {
	agg   *rollup.Aggregator
	st    *sqlite.Store
	clock *atomic.Int64
}

func openRollup0072(t *testing.T) *rollup0072Fixture {
	t.Helper()
	ctx := context.Background()
	clock := &atomic.Int64{}
	clock.Store(1_760_000_000_000)
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "r72.db"), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: "org_0072", Slug: "org-0072", DisplayName: "0072 Org", MinPluginTrust: storageport.MinTrustOfficialOnly,
	}); err != nil {
		t.Fatalf("create org: %v", err)
	}
	agg, err := rollup.NewAggregator(st.RawDB(), clock.Load)
	if err != nil {
		t.Fatalf("NewAggregator: %v", err)
	}
	return &rollup0072Fixture{agg: agg, st: st, clock: clock}
}

func insertSettlement0072(t *testing.T, st *sqlite.Store, id, requestID string, settledAtMs int64, accuracy string, picos38 string, micros int64) {
	t.Helper()
	rem := int64(0)
	if len(picos38) == 38 {
		rem = int64(picos38[32]-'0')*100000 + int64(picos38[33]-'0')*10000 + int64(picos38[34]-'0')*1000 + int64(picos38[35]-'0')*100 + int64(picos38[36]-'0')*10 + int64(picos38[37]-'0')
	}
	_, err := st.RawDB().ExecContext(context.Background(), `
		INSERT INTO usage_settlements (
			id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id,
			plane, logical_model_slug, billing_mode, usage_accuracy,
			input_tokens, output_tokens, total_cost_picos, total_cost_micros, total_cost_pico_rem
		) VALUES (?, ?, ?, 'org_0072', 'prj_1', 'env_1', 'vky_1', 'PROVIDER', 'gpt-4o', 'COMMERCIAL_API', ?, 10, 5, ?, ?, ?)`,
		id, settledAtMs, requestID, accuracy, picos38, micros, rem)
	if err != nil {
		t.Fatalf("insert settlement %s: %v", id, err)
	}
}

func pad38_0072(micros, rem int64) string {
	return time.Unix(0, 0).UTC().Format("") + sprintPicos38(micros, rem)
}

func sprintPicos38(micros, rem int64) string {
	// 32-digit micros + 6-digit remainder.
	b := make([]byte, 38)
	m := micros
	for i := 31; i >= 0; i-- {
		b[i] = byte('0' + m%10)
		m /= 10
	}
	r := rem
	for i := 37; i >= 32; i-- {
		b[i] = byte('0' + r%10)
		r /= 10
	}
	return string(b)
}

func TestAggregatePicoSegregationWatermarkAndUnion(t *testing.T) {
	ctx := context.Background()
	f := openRollup0072(t)
	hourStart := (1_760_000_000_000 / rollup.HourMs) * rollup.HourMs
	// EXACT 200 micro + 7 pico-rem; ESTIMATED 50 micro; UNRECONCILED 30 micro + 3 rem.
	insertSettlement0072(t, f.st, "set_r72_1", "req_r72_1", hourStart+1_000, "EXACT", pad38_0072(200, 7), 200)
	insertSettlement0072(t, f.st, "set_r72_2", "req_r72_2", hourStart+2_000, "ESTIMATED", pad38_0072(50, 0), 50)
	insertSettlement0072(t, f.st, "set_r72_3", "req_r72_3", hourStart+3_000, "UNRECONCILED", pad38_0072(30, 3), 30)

	if _, err := f.agg.AggregateRange(ctx, hourStart, hourStart+rollup.HourMs); err != nil {
		t.Fatalf("AggregateRange: %v", err)
	}
	// Idempotent re-fold (carry-propagating recompute, no double count).
	if _, err := f.agg.AggregateRange(ctx, hourStart, hourStart+rollup.HourMs); err != nil {
		t.Fatalf("AggregateRange pass2: %v", err)
	}
	rows, err := f.agg.QueryOrgRollups(ctx, "org_0072", hourStart, hourStart+rollup.HourMs)
	if err != nil {
		t.Fatalf("QueryOrgRollups: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 rollup row, got %d %+v", len(rows), rows)
	}
	r := rows[0]
	if r.ExactPicos != pad38_0072(200, 7) || r.EstimatedPicos != pad38_0072(50, 0) || r.UnreconciledPicos != pad38_0072(30, 3) {
		t.Fatalf("pico segregation wrong: exact=%s est=%s unrec=%s", r.ExactPicos, r.EstimatedPicos, r.UnreconciledPicos)
	}
	if r.TotalPicos != pad38_0072(280, 10) {
		t.Fatalf("total picos = %s, want %s", r.TotalPicos, pad38_0072(280, 10))
	}
	wm, found, err := f.agg.Watermark(ctx, "org_0072")
	if err != nil || !found {
		t.Fatalf("Watermark found=%v err=%v", found, err)
	}
	if wm.LastSettledAtMs != hourStart+rollup.HourMs {
		t.Fatalf("watermark = %d, want folded-through %d", wm.LastSettledAtMs, hourStart+rollup.HourMs)
	}
	// Live tail: a settlement after the watermark must union with zero drift.
	insertSettlement0072(t, f.st, "set_r72_4", "req_r72_4", hourStart+rollup.HourMs+5_000, "EXACT", pad38_0072(10, 0), 10)
	union, err := f.agg.QueryUnion(ctx, "org_0072", hourStart, hourStart+2*rollup.HourMs, "UTC")
	if err != nil {
		t.Fatalf("QueryUnion: %v", err)
	}
	if len(union) != 2 {
		t.Fatalf("union rows = %d, want 2 (folded hour + live tail): %+v", len(union), union)
	}
	if union[0].TotalPicos != pad38_0072(280, 10) || union[1].ExactPicos != pad38_0072(10, 0) {
		t.Fatalf("union drift: %+v", union)
	}
}

func TestRolloverMintsNextPeriodOnceWithCarryover(t *testing.T) {
	ctx := context.Background()
	f := openRollup0072(t)
	loc := mustNY(t)
	nowMs := time.Date(2026, 11, 30, 23, 30, 0, 0, loc).UnixMilli()
	f.clock.Store(nowMs)
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UnixMilli()
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UnixMilli()
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, loc).UnixMilli()
	_, err := f.st.RawDB().ExecContext(ctx, `
		INSERT INTO budget_ledgers (
			id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, billing_timezone,
			hard_limit_micros, settled_exact_micros, created_at_ms, updated_at_ms
		) VALUES ('bgt_0072_nov', 'org_0072', 'ORG', 'org_0072', 'MONTHLY', ?, ?, 'America/New_York', 1000, 1500, ?, ?)`,
		novStart, decStart, nowMs, nowMs)
	if err != nil {
		t.Fatalf("insert ledger: %v", err)
	}
	// AC-039-03: three HA workers race the rollover; exactly one December
	// ledger row is minted, with the 500-micro excess carried over.
	for i := 0; i < 3; i++ {
		if _, err := f.agg.EnsureNextPeriodLedgers(ctx, "org_0072", "America/New_York", nowMs); err != nil {
			t.Fatalf("EnsureNextPeriodLedgers pass %d: %v", i, err)
		}
	}
	var count int
	var carry int64
	var endMs int64
	if err := f.st.RawDB().QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(MAX(negative_carryover_micros), 0), COALESCE(MAX(period_end_ms), 0)
		FROM budget_ledgers WHERE org_id='org_0072' AND period_start_ms=?`, decStart).Scan(&count, &carry, &endMs); err != nil {
		t.Fatalf("count december ledgers: %v", err)
	}
	if count != 1 {
		t.Fatalf("december ledger count = %d, want 1", count)
	}
	if carry != 500 {
		t.Fatalf("negative carryover = %d, want 500", carry)
	}
	if endMs != janStart {
		t.Fatalf("december period end = %d, want %d", endMs, janStart)
	}
}

func TestAggregateRangeForOrgOnlyFoldsTargetOrg(t *testing.T) {
	ctx := context.Background()
	f := openRollup0072(t)
	if _, err := f.st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: "org_0072_b", Slug: "org-0072-b", DisplayName: "0072 Org B", MinPluginTrust: storageport.MinTrustOfficialOnly,
	}); err != nil {
		t.Fatalf("create org B: %v", err)
	}
	hourStart := (1_760_000_000_000 / rollup.HourMs) * rollup.HourMs
	insertSettlement0072(t, f.st, "set_org_a", "req_org_a", hourStart+1000, "EXACT", pad38_0072(100, 0), 100)
	if _, err := f.st.RawDB().ExecContext(ctx, `
		INSERT INTO usage_settlements (
			id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id,
			plane, logical_model_slug, billing_mode, usage_accuracy,
			input_tokens, output_tokens, total_cost_picos, total_cost_micros, total_cost_pico_rem
		) VALUES ('set_org_b', ?, 'req_org_b', 'org_0072_b', 'prj_1', 'env_1', 'vky_1', 'PROVIDER', 'gpt-4o', 'COMMERCIAL_API', 'EXACT', 10, 5, ?, 200, 0)`,
		hourStart+1000, pad38_0072(200, 0)); err != nil {
		t.Fatalf("insert org B settlement: %v", err)
	}
	if _, err := f.agg.AggregateRangeForOrg(ctx, "org_0072", hourStart, hourStart+rollup.HourMs); err != nil {
		t.Fatalf("AggregateRangeForOrg: %v", err)
	}
	rowsB, err := f.agg.QueryOrgRollups(ctx, "org_0072_b", hourStart, hourStart+rollup.HourMs)
	if err != nil {
		t.Fatalf("QueryOrgRollups B: %v", err)
	}
	if len(rowsB) != 0 {
		t.Fatalf("org B folded under org A authorization: %+v", rowsB)
	}
	if _, found, err := f.agg.Watermark(ctx, "org_0072_b"); err != nil || found {
		t.Fatalf("org B watermark must not advance (found=%v err=%v)", found, err)
	}
}
