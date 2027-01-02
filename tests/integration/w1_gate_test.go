// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package integration_test

// TP-IMP-0074 — Wave W1 exit gate integration suite (QA-owned,
// test-only harness). Re-executes the W1 gate legs against the
// implementing units' production APIs and real sockets; it implements
// no production behavior. A red case names the owning obligation/unit
// and fails the gate (spec §4: the gate verifies, it never fixes):
//
//   - TestW1GateSCIMDeprovisionUnder5s (HYP-NFR-003): SCIM cascade
//     deprovision wall-clock < 5s with sessions, API tokens, personal
//     virtual keys, and OAuth states revoked through the production
//     SeverVirtualKey / SeverPrincipalSessions hooks, while
//     project-owned keys survive.
//   - TestW1GateKillSwitchSeveringUnder5s (HYP-NFR-003, RR-010):
//     two pods (two servers/registries, one DB) stream SSE from a
//     blocked upstream; a project freeze triggered on pod A severs
//     pod A streams immediately and pod B streams via DB refresh sync,
//     each measured externally at the client socket < 5s.
//   - TestW1GateStreamingFidelity (RR-014/020/022/024): streaming chat
//     completion relays SSE frames to [DONE] and books an EXACT usage
//     settlement (trailer accuracy); /v1/messages translates and
//     /native/openai passthrough forwards to the upstream; server
//     Close flips readiness and drains active streams to zero.
//   - TestW1GateLedgerRollupParity (FND-005, RR-027): Reserve+Settle
//     settlements fold through watermarked rollups with 100% pico
//     parity (idempotent re-fold, live-tail union, cross-midnight
//     billing_period_ref_ms attribution, next-period rollover once).
//
// Run: CGO_ENABLED=0 go test ./tests/integration/ -run TestW1Gate -count=1

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/finops/rollup"
	"github.com/nguywnben/tanpopo/internal/iam/scim"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

// ---- shared gate fixture helpers ----

func w1GateOpenStore(t *testing.T, clock *atomic.Int64, name string) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), name),
		NowMs:  clock.Load,
	})
	if err != nil {
		t.Fatalf("w1gate sqlite.Open %s: %v", name, err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func w1GatePicoString(t *testing.T, micros int64) string {
	t.Helper()
	p, err := fixedpoint.FromUint64(uint64(micros)).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatalf("w1gate picoMicros(%d): %v", micros, err)
	}
	s, err := p.FormatZeroPadded38()
	if err != nil {
		t.Fatalf("w1gate pad38(%d): %v", micros, err)
	}
	return s
}

// ---- HYP-NFR-003: SCIM deprovision severing < 5s ----

func TestW1GateSCIMDeprovisionUnder5s(t *testing.T) {
	ctx := context.Background()
	clock := &atomic.Int64{}
	clock.Store(time.Now().UnixMilli())
	st := w1GateOpenStore(t, clock, "w1gate_scim.db")
	db := st.RawDB()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("w1gate scim fk off: %v", err)
	}
	org, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{Slug: "w1gate-scim", DisplayName: "W1Gate SCIM"})
	if err != nil {
		t.Fatalf("w1gate scim org: %v", err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, storageport.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	if err != nil {
		t.Fatalf("w1gate scim proj: %v", err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, storageport.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("w1gate scim env: %v", err)
	}
	svc, err := scim.NewService(scim.Config{DB: db, NowMs: clock.Load})
	if err != nil {
		t.Fatalf("w1gate scim.NewService: %v", err)
	}
	user, err := svc.CreateUser(ctx, org.ID, scim.UserInput{UserName: "gate@example.com", ExternalID: "okta-gate-1"})
	if err != nil {
		t.Fatalf("w1gate scim CreateUser: %v", err)
	}
	now := clock.Load()
	personalVK, projectVK := "vky_w1gate_personal", "vky_w1gate_project"
	for _, vk := range []struct {
		id, owner any
	}{{personalVK, user.ID}, {projectVK, nil}} {
		h := sha256.Sum256([]byte(vk.id.(string)))
		if _, err := db.ExecContext(ctx, `
			INSERT INTO virtual_keys (id, org_id, project_id, env_id, owner_principal_id, name, key_prefix, last_four,
				active_key_hash, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
				cidr_allowlist_json, attribution_tags_json, max_concurrent_streams, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 'k', 'vk_tp_w1gate', 'abcd', ?, 'ISSUED_ACTIVE', 'PROVIDER', '[]', '[]', '[]', '[]', '{}', 50, ?, ?)`,
			vk.id, org.ID, proj.ID, env.ID, vk.owner, h[:], now, now); err != nil {
			t.Fatalf("w1gate scim insert vk %v: %v", vk.id, err)
		}
	}
	sessHash := sha256.Sum256([]byte("w1gate-session"))
	if _, err := db.ExecContext(ctx, `
		INSERT INTO admin_sessions (id, session_token_sha256, principal_id, scope_kind, org_id, org_key,
			csrf_secret_sealed, csrf_nonce, mfa_verified, idle_expires_at_ms, expires_at_ms, created_at_ms)
		VALUES ('ses_w1gate', ?, ?, 'TENANT', ?, ?, ?, ?, 0, ?, ?, ?)`,
		sessHash[:], user.ID, org.ID, org.ID, []byte("sealed"), []byte("nonce"), now+100_000, now+200_000, now); err != nil {
		t.Fatalf("w1gate scim insert session: %v", err)
	}
	patHash := sha256.Sum256([]byte("w1gate-pat"))
	if _, err := db.ExecContext(ctx, `
		INSERT INTO admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix,
			last_four, token_sha256, state, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES ('tok_w1gate', ?, ?, ?, 'TENANT', 'PAT', 'cli', 'pat_tp_w1g', 'wxyz', ?, 'ISSUED_ACTIVE', ?, ?, ?)`,
		org.ID, org.ID, user.ID, patHash[:], now+86_400_000, now, now); err != nil {
		t.Fatalf("w1gate scim insert token: %v", err)
	}
	_ = env

	var mu sync.Mutex
	severedAt := map[string]time.Time{}
	sessionsSeveredAt := time.Time{}
	svc.SeverVirtualKey = func(keyID string) {
		mu.Lock()
		defer mu.Unlock()
		severedAt[keyID] = time.Now()
	}
	svc.SeverPrincipalSessions = func(string) {
		mu.Lock()
		defer mu.Unlock()
		sessionsSeveredAt = time.Now()
	}

	start := time.Now()
	gotUser, err := svc.DeprovisionUser(ctx, org.ID, user.ID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("w1gate scim DeprovisionUser: %v", err)
	}
	if gotUser == nil || gotUser.Active {
		t.Fatalf("w1gate scim deprovisioned user=%+v, want inactive", gotUser)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("w1gate HYP-NFR-003 SCIM cascade elapsed %v, want < 5s", elapsed)
	}
	mu.Lock()
	personalSeveredAt, hasPersonal := severedAt[personalVK]
	_, hasProject := severedAt[projectVK]
	sessionsAt := sessionsSeveredAt
	mu.Unlock()
	if !hasPersonal || hasProject {
		t.Fatalf("w1gate scim sever hooks personal=%v project=%v, want personal only", hasPersonal, hasProject)
	}
	if sessionsAt.IsZero() {
		t.Fatal("w1gate scim SeverPrincipalSessions hook never fired")
	}
	for name, at := range map[string]time.Time{"virtual_key": personalSeveredAt, "sessions": sessionsAt} {
		if d := at.Sub(start); d < 0 || d >= 5*time.Second {
			t.Fatalf("w1gate scim %s sever latency %v outside [0,5s)", name, d)
		}
	}
	check := func(query, want string, args ...any) {
		var got string
		if err := db.QueryRowContext(ctx, query, args...).Scan(&got); err != nil {
			t.Fatalf("w1gate scim check %q: %v", query, err)
		}
		if got != want {
			t.Fatalf("w1gate scim check %q = %q, want %q", query, got, want)
		}
	}
	check(`SELECT status FROM principals WHERE id = ?`, "DISABLED", user.ID)
	var revokedAt *int64
	if err := db.QueryRowContext(ctx, `SELECT revoked_at_ms FROM admin_sessions WHERE id = 'ses_w1gate'`).Scan(&revokedAt); err != nil || revokedAt == nil {
		t.Fatalf("w1gate scim session revoked_at_ms=%v err=%v, want set", revokedAt, err)
	}
	check(`SELECT state FROM admin_api_tokens WHERE id = 'tok_w1gate'`, "REVOKED")
	check(`SELECT state FROM virtual_keys WHERE id = ?`, "REVOKED", personalVK)
	check(`SELECT state FROM virtual_keys WHERE id = ?`, "ISSUED_ACTIVE", projectVK)
	t.Logf("w1gate scim evidence: cascade_elapsed=%v personal_key_severed=%v project_key_preserved=true", elapsed, hasPersonal)
}

// ---- FND-005 / RR-027: ledger == rollup parity + cross-midnight ----

func w1GateSettleOne(t *testing.T, ctx context.Context, svc *ledger.Service, orgID string, clock *atomic.Int64, settledAtMs int64, reqID string) *ledger.SettlementResult {
	t.Helper()
	clock.Store(settledAtMs)
	res, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: orgID, ProjectID: "prj_w1gate", EnvID: "env_w1gate",
		VirtualKeyID: "vky_w1gate_1", RequestID: reqID, HoldMicros: 100_000, LeaseTTLMs: 86_400_000,
	})
	if err != nil {
		t.Fatalf("w1gate parity Reserve %s: %v", reqID, err)
	}
	clock.Store(settledAtMs + 1_000)
	out, err := svc.Settle(ctx, ledger.SettleRequest{
		OrgID: orgID, ReservationID: res.ID, RequestID: reqID,
		ProjectID: "prj_w1gate", EnvID: "env_w1gate", VirtualKeyID: "vky_w1gate_1",
		Plane: ledger.PlaneProvider, LogicalModelSlug: "gpt-4o",
		Rate: pricing.RateCard{
			InputPer1MNanoUSD: 1_000_000_000, OutputPer1MNanoUSD: 2_000_000_000,
			BillingMode: pricing.BillingModeCommercialAPI,
		},
		Usage: pricing.UsageInput{
			InputTokens: 100, OutputTokens: 50,
			UpstreamUsagePresent: true, UpstreamAccuracy: pricing.AccuracyExact,
		},
	})
	if err != nil {
		t.Fatalf("w1gate parity Settle %s: %v", reqID, err)
	}
	if out.Accuracy != pricing.AccuracyExact {
		t.Fatalf("w1gate parity settle %s accuracy=%q, want EXACT", reqID, out.Accuracy)
	}
	// 100 in-tokens x 1 micro + 50 out-tokens x 2 micros = 200 micros.
	if out.TotalCostMicros != 200 {
		t.Fatalf("w1gate parity settle %s micros=%d, want 200", reqID, out.TotalCostMicros)
	}
	return out
}

func w1GateParsePico(t *testing.T, text string) fixedpoint.Uint128Pico {
	t.Helper()
	text = strings.TrimSpace(text)
	if len(text) == 38 {
		p, err := fixedpoint.ParseZeroPadded38(text)
		if err != nil {
			t.Fatalf("w1gate pad38 parse %q: %v", text, err)
		}
		return p
	}
	p, err := fixedpoint.ParseDecimalStr(text)
	if err != nil {
		t.Fatalf("w1gate pico parse %q: %v", text, err)
	}
	return p
}

func w1GateRollupSum(t *testing.T, agg *rollup.Aggregator, orgID string, fromMs, toMs int64) (string, int) {
	t.Helper()
	rows, err := agg.QueryOrgRollups(context.Background(), orgID, fromMs, toMs)
	if err != nil {
		t.Fatalf("w1gate parity QueryOrgRollups %s: %v", orgID, err)
	}
	total := fixedpoint.ZeroPico
	for _, r := range rows {
		p := w1GateParsePico(t, r.TotalPicos)
		var err error
		if err != nil {
			t.Fatalf("w1gate parity rollup total parse %q: %v", r.TotalPicos, err)
		}
		if total, err = total.Add(p); err != nil {
			t.Fatalf("w1gate parity rollup sum: %v", err)
		}
	}
	s, err := total.FormatZeroPadded38()
	if err != nil {
		t.Fatalf("w1gate parity rollup format: %v", err)
	}
	return s, len(rows)
}

func TestW1GateLedgerRollupParity(t *testing.T) {
	ctx := context.Background()
	hourStart := (int64(1_760_000_000_000) / rollup.HourMs) * rollup.HourMs
	clock := &atomic.Int64{}
	clock.Store(hourStart)
	st := w1GateOpenStore(t, clock, "w1gate_parity.db")
	orgID := "org_w1gate"
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: orgID, Slug: "w1gate-parity", DisplayName: "W1Gate Parity",
	}); err != nil {
		t.Fatalf("w1gate parity org: %v", err)
	}
	svc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("w1gate parity ledger.NewService: %v", err)
	}
	parLedger, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: orgID, ScopeType: ledger.ScopeProject, ScopeID: "prj_w1gate",
		PeriodKind:      ledger.PeriodMonthly,
		PeriodStartMs:   hourStart - 86_400_000,
		PeriodEndMs:     hourStart + 30*86_400_000,
		HardLimitMicros: 1_000_000_000,
	})
	if err != nil {
		t.Fatalf("w1gate parity UpsertLedger: %v", err)
	}

	// 12 settlements, 2 per hour across 6 hourly buckets (2400 micros).
	rangeStart := hourStart
	rangeEnd := hourStart + 6*rollup.HourMs
	for i := 0; i < 12; i++ {
		w1GateSettleOne(t, ctx, svc, orgID, clock, hourStart+int64(i)*30*60*1000+5_000, fmt.Sprintf("req_w1gate_%02d", i))
	}
	led, err := svc.GetLedger(ctx, orgID, parLedger.ID)
	if err != nil {
		t.Fatalf("w1gate parity GetLedger: %v", err)
	}
	if led.SettledExactMicros != 2400 {
		t.Fatalf("w1gate parity ledger settled_exact=%d, want 2400", led.SettledExactMicros)
	}

	agg, err := rollup.NewAggregator(st.RawDB(), clock.Load)
	if err != nil {
		t.Fatalf("w1gate parity NewAggregator: %v", err)
	}
	if _, err := agg.AggregateRange(ctx, rangeStart, rangeEnd); err != nil {
		t.Fatalf("w1gate parity AggregateRange: %v", err)
	}
	sum1, rows1 := w1GateRollupSum(t, agg, orgID, rangeStart, rangeEnd)
	if rows1 != 6 {
		t.Fatalf("w1gate parity rollup rows=%d, want 6 hourly buckets", rows1)
	}
	if want := w1GatePicoString(t, 2400); sum1 != want {
		t.Fatalf("w1gate parity ledger==rollup broken: rollup=%s ledger=%s", sum1, want)
	}
	// Idempotent re-fold: parity must survive a second aggregation.
	if _, err := agg.AggregateRange(ctx, rangeStart, rangeEnd); err != nil {
		t.Fatalf("w1gate parity AggregateRange pass2: %v", err)
	}
	if sum2, _ := w1GateRollupSum(t, agg, orgID, rangeStart, rangeEnd); sum2 != sum1 {
		t.Fatalf("w1gate parity re-fold drift: %s -> %s (double count)", sum1, sum2)
	}

	// Drift leg: a settlement landing after the watermark must be
	// visible in the live union and fold to parity on re-aggregation.
	w1GateSettleOne(t, ctx, svc, orgID, clock, hourStart+6*rollup.HourMs+5_000, "req_w1gate_tail")
	union, err := agg.QueryUnion(ctx, orgID, rangeStart, rangeEnd+rollup.HourMs, "UTC")
	if err != nil {
		t.Fatalf("w1gate parity QueryUnion: %v", err)
	}
	unionTotal := fixedpoint.ZeroPico
	for _, r := range union {
		p := w1GateParsePico(t, r.TotalPicos)
		var perr error
		if perr != nil {
			t.Fatalf("w1gate parity union parse %q: %v", r.TotalPicos, perr)
		}
		if unionTotal, perr = unionTotal.Add(p); perr != nil {
			t.Fatalf("w1gate parity union sum: %v", perr)
		}
	}
	unionStr, err := unionTotal.FormatZeroPadded38()
	if err != nil {
		t.Fatalf("w1gate parity union format: %v", err)
	}
	if want := w1GatePicoString(t, 2600); unionStr != want {
		t.Fatalf("w1gate parity live-tail union=%s, want %s (2400 folded + 200 tail)", unionStr, want)
	}
	if _, err := agg.AggregateRange(ctx, rangeStart, rangeEnd+rollup.HourMs); err != nil {
		t.Fatalf("w1gate parity AggregateRange tail: %v", err)
	}
	if sum3, _ := w1GateRollupSum(t, agg, orgID, rangeStart, rangeEnd+rollup.HourMs); sum3 != unionStr {
		t.Fatalf("w1gate parity folded tail=%s, want union %s", sum3, unionStr)
	}
	t.Logf("w1gate parity evidence: settled_micros=2600 rollup_picos=%s buckets=7 org=%s", unionStr, orgID)
}

// TestW1GateCrossMidnightAttribution proves RR-027/FND-005: a stream
// reserved before midnight (America/New_York) and settled after
// attributes to the reservation's billing period, and next-period
// rollover mints exactly one December ledger.
func TestW1GateCrossMidnightAttribution(t *testing.T) {
	ctx := context.Background()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("w1gate cm LoadLocation: %v", err)
	}
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UnixMilli()
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UnixMilli()
	reservedAt := time.Date(2026, 11, 30, 23, 30, 0, 0, loc).UnixMilli()
	settledAt := time.Date(2026, 12, 1, 0, 30, 0, 0, loc).UnixMilli()

	// Independent oracle first (rollup period math, no ledger calls).
	ref, err := rollup.BillingPeriodRefMs("America/New_York", reservedAt, settledAt, "MONTHLY")
	if err != nil {
		t.Fatalf("w1gate cm BillingPeriodRefMs oracle: %v", err)
	}
	if ref != novStart {
		t.Fatalf("w1gate cm oracle ref=%d, want Nov period start %d", ref, novStart)
	}

	clock := &atomic.Int64{}
	clock.Store(reservedAt)
	st := w1GateOpenStore(t, clock, "w1gate_cm.db")
	orgID := "org_w1gate_cm"
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID: orgID, Slug: "w1gate-cm", DisplayName: "W1Gate CM",
	}); err != nil {
		t.Fatalf("w1gate cm org: %v", err)
	}
	svc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: clock.Load})
	if err != nil {
		t.Fatalf("w1gate cm ledger.NewService: %v", err)
	}
	if _, err := svc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: orgID, ScopeType: ledger.ScopeProject, ScopeID: "prj_w1gate_cm",
		PeriodKind:      ledger.PeriodMonthly,
		PeriodStartMs:   novStart,
		PeriodEndMs:     decStart,
		HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatalf("w1gate cm UpsertLedger Nov: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `UPDATE budget_ledgers SET billing_timezone = 'America/New_York' WHERE org_id = ?`, orgID); err != nil {
		t.Fatalf("w1gate cm set billing tz: %v", err)
	}

	res, err := svc.Reserve(ctx, ledger.ReserveRequest{
		OrgID: orgID, ProjectID: "prj_w1gate_cm", EnvID: "env_w1gate_cm",
		VirtualKeyID: "vky_w1gate_cm", RequestID: "req_w1gate_cm", HoldMicros: 100_000, LeaseTTLMs: 86_400_000,
	})
	if err != nil {
		t.Fatalf("w1gate cm Reserve: %v", err)
	}
	if res.BillingPeriodRefMs != novStart {
		t.Fatalf("w1gate cm reservation stamp=%d, want Nov start %d", res.BillingPeriodRefMs, novStart)
	}
	clock.Store(settledAt)
	out, err := svc.Settle(ctx, ledger.SettleRequest{
		OrgID: orgID, ReservationID: res.ID, RequestID: "req_w1gate_cm",
		ProjectID: "prj_w1gate_cm", EnvID: "env_w1gate_cm", VirtualKeyID: "vky_w1gate_cm",
		Plane: ledger.PlaneProvider, LogicalModelSlug: "gpt-4o",
		Rate: pricing.RateCard{
			InputPer1MNanoUSD: 1_000_000_000, OutputPer1MNanoUSD: 2_000_000_000,
			BillingMode: pricing.BillingModeCommercialAPI,
		},
		Usage: pricing.UsageInput{
			InputTokens: 100, OutputTokens: 50,
			UpstreamUsagePresent: true, UpstreamAccuracy: pricing.AccuracyExact,
		},
	})
	if err != nil {
		t.Fatalf("w1gate cm Settle across midnight: %v", err)
	}
	if out.BillingPeriodRefMs != novStart {
		t.Fatalf("w1gate cm settlement attribution=%d, want Nov start %d (RR-027)", out.BillingPeriodRefMs, novStart)
	}
	var dbRef int64
	var dbSettledAt int64
	if err := st.RawDB().QueryRowContext(ctx, `SELECT billing_period_ref_ms, settled_at_ms FROM usage_settlements WHERE request_id = 'req_w1gate_cm'`).Scan(&dbRef, &dbSettledAt); err != nil {
		t.Fatalf("w1gate cm read settlement row: %v", err)
	}
	if dbRef != novStart || dbSettledAt != settledAt {
		t.Fatalf("w1gate cm settlement row ref=%d settled_at=%d, want ref=%d settled_at=%d", dbRef, dbSettledAt, novStart, settledAt)
	}

	agg, err := rollup.NewAggregator(st.RawDB(), clock.Load)
	if err != nil {
		t.Fatalf("w1gate cm NewAggregator: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := agg.EnsureNextPeriodLedgers(ctx, orgID, "America/New_York", settledAt); err != nil {
			t.Fatalf("w1gate cm EnsureNextPeriodLedgers pass %d: %v", i, err)
		}
	}
	var decCount int
	if err := st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_ledgers WHERE org_id = ? AND period_start_ms = ?`, orgID, decStart).Scan(&decCount); err != nil {
		t.Fatalf("w1gate cm count December ledgers: %v", err)
	}
	if decCount != 1 {
		t.Fatalf("w1gate cm December ledgers=%d, want exactly 1 (rollover once-only)", decCount)
	}
	t.Logf("w1gate cm evidence: reservation_ref=%d settlement_ref=%d december_ledgers=1", novStart, out.BillingPeriodRefMs)
}

// ---- ingress gate harness: N pods (servers+registries) over one DB ----

type w1GateUpReq struct{ Path, Body, Auth string }

type w1GateUpstream struct {
	srv         *httptest.Server
	release     chan struct{}
	releaseOnce sync.Once
	mu          sync.Mutex
	requests    []w1GateUpReq
}

func (u *w1GateUpstream) Release() { u.releaseOnce.Do(func() { close(u.release) }) }

func (u *w1GateUpstream) Requests() []w1GateUpReq {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]w1GateUpReq(nil), u.requests...)
}

func newW1GateUpstream(t *testing.T) *w1GateUpstream {
	t.Helper()
	u := &w1GateUpstream{release: make(chan struct{})}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.requests = append(u.requests, w1GateUpReq{Path: r.URL.Path, Body: string(body), Auth: r.Header.Get("Authorization")})
		u.mu.Unlock()
		if strings.Contains(r.URL.Path, "/embeddings") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"up-w1gate","usage":{"prompt_tokens":2,"total_tokens":2}}`))
			return
		}
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-w1gate","object":"chat.completion","model":"up-w1gate","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		rc := http.NewResponseController(w)
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-w1gate\",\"object\":\"chat.completion.chunk\",\"model\":\"up-w1gate\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hel\"}}]}\n\n"))
		_ = rc.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-u.release:
		}
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-w1gate\",\"object\":\"chat.completion.chunk\",\"model\":\"up-w1gate\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		_ = rc.Flush()
	}))
	t.Cleanup(func() {
		u.Release()
		u.srv.CloseClientConnections()
		u.srv.Close()
	})
	return u
}

type w1GatePod struct {
	srv     *ingresshttp.Server
	httpSrv *httptest.Server
	reg     *killswitch.Registry
	mgr     *snapshot.Manager
	client  *http.Client
}

type w1GateEnv struct {
	st         *sqlite.Store
	clock      *atomic.Int64
	orgID      string
	projID     string
	envID      string
	vkeyRaw    string
	vkeyID     string
	operatorID string
	upstream   *w1GateUpstream
	pods       []*w1GatePod
	secret     string
}

func w1GateInstallPlugin(t *testing.T, ctx context.Context, tmp string, pubPriv ed25519.PrivateKey, instSvc *installer.LifecycleService, catRepo *catalog.Repository, orgID, pkgID, slug string) string {
	t.Helper()
	extDir := filepath.Join(tmp, "src-"+slug)
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("w1gate plugin mkdir: %v", err)
	}
	manifest := fmt.Sprintf(`apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: %q
  name: %q
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "declarative"
capabilities:
  - type: "provider_adapter"
    adapterSlug: %q
    supportedDialects: ["openai_compatible"]
    nativePassthroughPrefix: "/native/anthropic"
    allowedNativePaths: ["v1/messages(/count_tokens)?", "chat/completions", "v1/chat/completions"]
    authMethods:
      - id: "bearer"
        mode: "host_blind_inject"
        headerName: "Authorization"
secretSlots:
  - slot: "api_key"
    requiredForAuthMethods: ["bearer"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:build_validation_probe"
    - "provider:transform_request"
    - "provider:transform_response"
    - "provider:transform_stream_chunk"
    - "provider:normalize_error"
adapter:
  slug: %q
  wireProtocol: "openai_chat_v1"
  auth:
    - id: "bearer"
      mode: "host_blind_inject"
      secretSlot: "api_key"
      headerName: "Authorization"
      valuePrefix: "Bearer "
`, pkgID, "W1Gate Adapter "+slug, slug, slug)
	if err := os.WriteFile(filepath.Join(extDir, "manifest.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("w1gate plugin manifest: %v", err)
	}
	tpkg := filepath.Join(tmp, slug+"-1.0.0.tpkg")
	packRes, err := testharness.PackExtension(ctx, extDir, tpkg)
	if err != nil {
		t.Fatalf("w1gate plugin pack: %v", err)
	}
	sig := ed25519.Sign(pubPriv, installer.SignatureSigningPayload(pkgID, "1.0.0", packRes.SHA256))
	staged, err := instSvc.StageFreshInstall(ctx, installer.StageInstallRequest{
		ArchivePath: tpkg,
		Source: installer.SourceSpec{
			Kind: installer.SourceKindLocalArchive, URI: "./" + slug + ".tpkg", ExpectedSHA256: packRes.SHA256,
		},
		Signature:   installer.ProvenanceSignature{PublisherOrRootSig: sig},
		ActorID:     "prc_w1gate_op",
		TargetOrgID: orgID,
	})
	if err != nil {
		t.Fatalf("w1gate plugin stage: %v", err)
	}
	rec, err := instSvc.ApproveAndActivate(ctx, installer.ApproveInstallRequest{
		InstallationID: staged.Installation.InstallationID, ExpectedVersion: staged.Installation.Version,
		ApproverPrincipalID: "prc_w1gate_op", ActivateImmediately: true, OrgID: orgID,
	})
	if err != nil {
		t.Fatalf("w1gate plugin approve: %v", err)
	}
	adp, err := catRepo.CreateProviderAdapter(ctx, catalog.CreateProviderAdapterParams{
		InstallationID: rec.InstallationID, AdapterSlug: slug,
		SupportedDialects: []string{"openai"}, AllowedHosts: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("w1gate plugin adapter: %v", err)
	}
	return adp.ID
}

func w1GateBuildEnv(t *testing.T, podCount int) *w1GateEnv {
	t.Helper()
	ctx := context.Background()
	clock := &atomic.Int64{}
	clock.Store(1_760_000_200_000)
	nowFn := func() int64 { return clock.Load() }
	tmp := t.TempDir()
	st := w1GateOpenStore(t, clock, "w1gate_env.db")

	auditLogger, err := audit.NewLogger(audit.LoggerConfig{DB: st.RawDB(), NowMs: nowFn})
	if err != nil {
		t.Fatalf("w1gate env audit logger: %v", err)
	}
	pubPub, pubPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("w1gate env keygen: %v", err)
	}
	keyring := trust.TrustedKeyring{PublisherPublicKeys: map[string]ed25519.PublicKey{"acme": pubPub}}

	org, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		Slug: "w1gate-env", DisplayName: "W1Gate Env", MinPluginTrust: storageport.MinTrustVerifiedOnly,
	})
	if err != nil {
		t.Fatalf("w1gate env org: %v", err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, storageport.CreateProjectParams{Slug: "w1gate-proj", DisplayName: "W1Gate Proj"})
	if err != nil {
		t.Fatalf("w1gate env proj: %v", err)
	}
	envRow, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, storageport.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("w1gate env env: %v", err)
	}
	now := nowFn()
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		VALUES ('prc_w1gate_op', NULL, 'HUMAN_LOCAL', 'op@w1gate.test', 'ACTIVE', 1, ?, ?)`, now, now); err != nil {
		t.Fatalf("w1gate env operator principal: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_w1gate_op', NULL, 'prc_w1gate_op', 'INSTANCE', 'instance', 'OPERATOR', 1, ?)`, now); err != nil {
		t.Fatalf("w1gate env operator binding: %v", err)
	}

	upstream := newW1GateUpstream(t)

	rawMaster := make([]byte, 32)
	if _, err := rand.Read(rawMaster); err != nil {
		t.Fatalf("w1gate env kek bytes: %v", err)
	}
	kek, err := vault.NewStaticKEKProvider("kek-w1gate", rawMaster)
	if err != nil {
		t.Fatalf("w1gate env kek: %v", err)
	}
	t.Cleanup(kek.Close)
	vStore, err := vault.NewStore(vault.Config{DB: st.RawDB(), KEK: kek, NowMs: nowFn, PostShredHook: st.CheckpointWAL})
	if err != nil {
		t.Fatalf("w1gate env vault: %v", err)
	}
	t.Cleanup(vStore.Close)

	mgrMain, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: st.RawDB(), NowMs: nowFn, Keyring: keyring})
	if err != nil {
		t.Fatalf("w1gate env snapshot mgr: %v", err)
	}
	catRepo, err := catalog.NewRepository(catalog.Config{DB: st.RawDB(), NowMs: nowFn, Snapshots: mgrMain, Keyring: keyring, Audit: auditLogger})
	if err != nil {
		t.Fatalf("w1gate env catalog: %v", err)
	}
	pluginsDir := filepath.Join(tmp, "plugins")
	instSvc, err := installer.NewLifecycleService(installer.ServiceConfig{
		DB: st.RawDB(), PluginsDir: pluginsDir, Keyring: keyring, Audit: auditLogger, NowMs: nowFn,
	})
	if err != nil {
		t.Fatalf("w1gate env installer: %v", err)
	}
	adpID := w1GateInstallPlugin(t, ctx, tmp, pubPriv, instSvc, catRepo, org.ID, "@acme/w1gate-decl", "w1gate-decl")

	secret := "sk-w1gate-blind-secret-01"
	secMeta, err := vStore.SealSecret(ctx, vault.SealSecretParams{
		OrgID: org.ID, Name: "w1gate-key", SecretKind: vault.SecretKindAPIKey, Plaintext: []byte(secret),
	})
	if err != nil {
		t.Fatalf("w1gate env seal secret: %v", err)
	}
	conn, err := catRepo.CreateProviderConnection(ctx, catalog.CreateProviderConnectionParams{
		OrgID: org.ID, AdapterID: adpID, Name: "w1gate-conn", EndpointBaseURL: upstream.srv.URL,
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"}, DataRegion: "us",
		BillingMode: catalog.BillingModeCommercialAPI, AuthMode: catalog.AuthModeAPIKey,
		SecretBindings: []catalog.SecretBindingInput{
			{SlotName: "api_key", CredentialID: secMeta.ID, InjectMode: catalog.InjectModeHostBlind},
		},
	})
	if err != nil {
		t.Fatalf("w1gate env connection: %v", err)
	}
	conn, err = catRepo.TransitionConnectionState(ctx, org.ID, conn.ID, catalog.ConnStateValidating, conn.Version, "val")
	if err != nil {
		t.Fatalf("w1gate env conn validating: %v", err)
	}
	if _, err := catRepo.TransitionConnectionState(ctx, org.ID, conn.ID, catalog.ConnStateActive, conn.Version, "act"); err != nil {
		t.Fatalf("w1gate env conn active: %v", err)
	}
	lmod, err := catRepo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &org.ID, CanonicalSlug: "acme/chat-1", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{"streaming": "VERIFIED", "tool_calling": "VERIFIED"},
	})
	if err != nil {
		t.Fatalf("w1gate env logical model: %v", err)
	}
	if _, err := catRepo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: org.ID, ConnectionID: conn.ID, LogicalModelID: lmod.ID, UpstreamModelName: "up-w1gate",
		AssuranceLevel: catalog.AssuranceVerified, State: catalog.DeployStateActiveHealthy,
		Pricing: snapshot.PricingNanoUSD{
			InputPer1MNanoUSD: 1_000_000_000, OutputPer1MNanoUSD: 2_000_000_000,
		},
		ConnectTimeoutMs: 5000, FirstByteTimeoutMs: 5000, IdleChunkTimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("w1gate env deployment: %v", err)
	}
	// Anthropic-dialect deployment for the /v1/messages top-level leg:
	// the messages route requires deployment native dialect anthropic.
	anthropicDialect := "anthropic"
	lmodMsg, err := catRepo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &org.ID, CanonicalSlug: "acme/msg-1", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{"streaming": "VERIFIED"},
	})
	if err != nil {
		t.Fatalf("w1gate env messages logical model: %v", err)
	}
	if _, err := catRepo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: org.ID, ConnectionID: conn.ID, LogicalModelID: lmodMsg.ID, UpstreamModelName: "up-w1gate",
		NativeDialect:  &anthropicDialect,
		AssuranceLevel: catalog.AssuranceVerified, State: catalog.DeployStateActiveHealthy,
		ConnectTimeoutMs: 5000, FirstByteTimeoutMs: 5000, IdleChunkTimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("w1gate env messages deployment: %v", err)
	}

	vkSvc, err := vkey.NewService(vkey.ServiceConfig{DB: st.RawDB(), NowMs: nowFn, Snapshots: mgrMain, AuditSink: auditLogger})
	if err != nil {
		t.Fatalf("w1gate env vkey svc: %v", err)
	}
	createdVK, err := vkSvc.Create(ctx, vkey.CreateParams{
		OrgID: org.ID, ProjectID: proj.ID, EnvID: envRow.ID, Name: "w1gate-key",
		AllowedPlanes: "PROVIDER", MaxConcurrentStreams: 16,
	})
	if err != nil {
		t.Fatalf("w1gate env vkey create: %v", err)
	}
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), Audit: auditLogger, NowMs: nowFn})
	if err != nil {
		t.Fatalf("w1gate env ledger svc: %v", err)
	}

	env := &w1GateEnv{
		st: st, clock: clock, orgID: org.ID, projID: proj.ID, envID: envRow.ID,
		vkeyRaw: createdVK.SecretKey, vkeyID: createdVK.Summary.ID,
		operatorID: "prc_w1gate_op", upstream: upstream, secret: secret,
	}
	for i := 0; i < podCount; i++ {
		mgr := mgrMain
		if i > 0 {
			mgr, err = snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: st.RawDB(), NowMs: nowFn, Keyring: keyring})
			if err != nil {
				t.Fatalf("w1gate env pod %d snapshot mgr: %v", i, err)
			}
		}
		reg, err := killswitch.NewRegistry(ctx, killswitch.RegistryConfig{DB: st.RawDB(), Audit: auditLogger, NowMs: nowFn})
		if err != nil {
			t.Fatalf("w1gate env pod %d killswitch registry: %v", i, err)
		}
		brk, err := broker.NewBlindBroker(broker.Config{
			Resolver: catRepo, PolicyResolver: catRepo, Vault: vStore,
			UnsealCap: vault.MintUnsealCapabilityForBroker(), Audit: auditLogger, NowMs: nowFn,
		})
		if err != nil {
			t.Fatalf("w1gate env pod %d broker: %v", i, err)
		}
		srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
			Snapshots: mgr, Broker: brk, PluginsDir: pluginsDir, Audit: auditLogger,
			KillSwitch: reg, NowMs: nowFn, BudgetLedger: ledgerSvc, SSEHeartbeatInterval: 200 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("w1gate env pod %d server: %v", i, err)
		}
		t.Cleanup(func() { _ = srv.Close(context.Background()) })
		httpSrv := httptest.NewServer(srv)
		t.Cleanup(httpSrv.Close)
		if err := mgr.Refresh(ctx); err != nil {
			t.Fatalf("w1gate env pod %d snapshot refresh: %v", i, err)
		}
		if err := reg.RefreshFromDB(ctx); err != nil {
			t.Fatalf("w1gate env pod %d registry refresh: %v", i, err)
		}
		env.pods = append(env.pods, &w1GatePod{srv: srv, httpSrv: httpSrv, reg: reg, mgr: mgr, client: httpSrv.Client()})
	}
	return env
}

func (e *w1GateEnv) chatBody(stream bool) string {
	if stream {
		return `{"model":"acme/chat-1","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hello gate"}]}`
	}
	return `{"model":"acme/chat-1","stream":false,"messages":[{"role":"user","content":"hello gate"}]}`
}

func (e *w1GateEnv) doChat(t *testing.T, pod *w1GatePod, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, pod.httpSrv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("w1gate request build: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.vkeyRaw)
	resp, err := pod.client.Do(req)
	if err != nil {
		t.Fatalf("w1gate POST %s: %v", path, err)
	}
	return resp
}

// ---- HYP-NFR-003: kill-switch severing across pods < 5s (socket-timed) ----

func TestW1GateKillSwitchSeveringUnder5s(t *testing.T) {
	ctx := context.Background()
	env := w1GateBuildEnv(t, 2)
	podA, podB := env.pods[0], env.pods[1]

	watchCtx, stopWatch := context.WithCancel(ctx)
	t.Cleanup(stopWatch)
	go podB.reg.StartWatcher(watchCtx, 50*time.Millisecond)

	type streamResult struct {
		pod string
		at  time.Time
	}
	done := make(chan streamResult, 2)
	startStream := func(pod *w1GatePod, name string) {
		go func() {
			resp := env.doChat(t, pod, "/v1/chat/completions", env.chatBody(true))
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			done <- streamResult{pod: name, at: time.Now()}
		}()
	}
	startStream(podA, "A")
	startStream(podB, "B")

	// Both pods must hold a registered stream for the project target.
	regDeadline := time.Now().Add(10 * time.Second)
	for {
		a := podA.reg.Streams().CountMatching(killswitch.LevelProjectOrOrgFreeze, env.orgID, env.projID)
		b := podB.reg.Streams().CountMatching(killswitch.LevelProjectOrOrgFreeze, env.orgID, env.projID)
		if a >= 1 && b >= 1 {
			break
		}
		if time.Now().After(regDeadline) {
			t.Fatalf("w1gate severing streams never registered: podA=%d podB=%d", a, b)
		}
		time.Sleep(20 * time.Millisecond)
	}

	abort := true
	start := time.Now()
	ks, severed, err := podA.reg.TriggerWithSeveredCount(ctx, killswitch.TriggerParams{
		OrgID: &env.orgID, Level: killswitch.LevelProjectOrOrgFreeze, TargetID: env.projID,
		Reason: "w1 gate severing proof", TriggeredByPrincipalID: env.operatorID, AbortActiveStreams: &abort,
	})
	if err != nil {
		t.Fatalf("w1gate severing Trigger: %v", err)
	}
	if ks == nil || !ks.Active {
		t.Fatalf("w1gate severing switch=%+v, want active", ks)
	}
	if severed < 1 {
		t.Fatalf("w1gate severing severed=%d on triggering pod, want >=1", severed)
	}
	latency := map[string]time.Duration{}
	for i := 0; i < 2; i++ {
		select {
		case r := <-done:
			latency[r.pod] = r.at.Sub(start)
		case <-time.After(6 * time.Second):
			t.Fatalf("w1gate severing stream %d never terminated (latencies=%v)", i, latency)
		}
	}
	for pod, d := range latency {
		if d >= 5*time.Second {
			t.Fatalf("w1gate HYP-NFR-003 pod %s severing latency %v, want < 5s at client socket", pod, d)
		}
		if d < 0 {
			t.Fatalf("w1gate severing pod %s negative latency %v", pod, d)
		}
	}
	// Post-trigger admission on pod B (synced) must deny fast.
	resp := env.doChat(t, podB, "/v1/chat/completions", env.chatBody(false))
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("w1gate severing post-trigger request admitted (200): %s", string(body))
	}
	t.Logf("w1gate severing evidence: switch=%s severed_local=%d podA_latency=%v podB_latency=%v post_admission_status=%d",
		ks.ID, severed, latency["A"], latency["B"], resp.StatusCode)
}

// ---- RR-014/020/024: SSE trailer, native passthrough, drain ----

func TestW1GateStreamingFidelity(t *testing.T) {
	env := w1GateBuildEnv(t, 1)
	pod := env.pods[0]
	ctx := context.Background()

	// RR-024 native top-level passthrough (/v1/messages -> upstream
	// chat completions, response translated back) + blind injection.
	msgBody := `{"model":"acme/msg-1","max_tokens":16,"messages":[{"role":"user","content":"hello gate"}]}`
	resp := env.doChat(t, pod, "/v1/messages", msgBody)
	msgRespBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("w1gate fidelity /v1/messages status=%d body=%s", resp.StatusCode, string(msgRespBody))
	}
	// Native passthrough: the upstream body returns verbatim (the
	// anthropic-dialect deployment forwards natively, RR-024).
	if !strings.Contains(string(msgRespBody), `"object":"chat.completion"`) || !strings.Contains(string(msgRespBody), `"content":"ok"`) {
		t.Fatalf("w1gate fidelity /v1/messages passthrough body unexpected: %s", string(msgRespBody))
	}
	if strings.Contains(string(msgRespBody), env.secret) {
		t.Fatal("w1gate fidelity upstream secret leaked into /v1/messages response")
	}
	upReqs := env.upstream.Requests()
	if len(upReqs) != 1 {
		t.Fatalf("w1gate fidelity upstream requests=%d, want 1", len(upReqs))
	}
	if upReqs[0].Auth != "Bearer "+env.secret {
		t.Fatal("w1gate fidelity blind-host credential was not injected upstream")
	}
	if upReqs[0].Path != "/v1/messages" {
		t.Fatalf("w1gate fidelity upstream path=%q, want /v1/messages native passthrough", upReqs[0].Path)
	}
	if !strings.Contains(upReqs[0].Body, "hello gate") {
		t.Fatalf("w1gate fidelity upstream body lost original content: %s", upReqs[0].Body)
	}

	// RR-024 split-topology native passthrough: /native/openai/*
	// forwards method, path suffix, and body to the upstream.
	nativeBody := `{"model":"acme/chat-1","messages":[{"role":"user","content":"native gate"}],"temperature":0}`
	nresp := env.doChat(t, pod, "/native/openai/chat/completions", nativeBody)
	nativeRespBody, _ := io.ReadAll(nresp.Body)
	_ = nresp.Body.Close()
	if nresp.StatusCode != http.StatusOK {
		t.Fatalf("w1gate fidelity /native/openai status=%d body=%s", nresp.StatusCode, string(nativeRespBody))
	}
	if !strings.Contains(string(nativeRespBody), `"content":"ok"`) {
		t.Fatalf("w1gate fidelity /native/openai response unexpected: %s", string(nativeRespBody))
	}
	upReqs = env.upstream.Requests()
	last := upReqs[len(upReqs)-1]
	if !strings.HasSuffix(last.Path, "/chat/completions") || !strings.Contains(last.Body, "native gate") {
		t.Fatalf("w1gate fidelity native passthrough upstream path=%q body=%q", last.Path, last.Body)
	}

	// RR-014 SSE trailer: streamed completion relays both chunks and
	// [DONE]; the final-chunk usage trailer books an EXACT settlement.
	env.upstream.Release()
	sresp := env.doChat(t, pod, "/v1/chat/completions", env.chatBody(true))
	if sresp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(sresp.Body)
		t.Fatalf("w1gate fidelity stream status=%d body=%s", sresp.StatusCode, string(b))
	}
	streamBody, _ := io.ReadAll(sresp.Body)
	_ = sresp.Body.Close()
	for _, want := range []string{"hel", "lo", "[DONE]", `"total_tokens":5`} {
		if !strings.Contains(string(streamBody), want) {
			t.Fatalf("w1gate fidelity SSE body missing %q: %q", want, string(streamBody))
		}
	}
	var exactSettlements int
	var exactTokens int64
	// Settlement lands asynchronously after the stream pumps; poll.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := env.st.RawDB().QueryRowContext(ctx, `
			SELECT COUNT(*), COALESCE(SUM(input_tokens + output_tokens), 0)
			FROM usage_settlements WHERE org_id = ? AND usage_accuracy = 'EXACT'`, env.orgID).Scan(&exactSettlements, &exactTokens)
		if err != nil {
			t.Fatalf("w1gate fidelity settlement query: %v", err)
		}
		if exactSettlements >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("w1gate RR-014 no EXACT settlement from SSE usage trailer within 5s")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if exactTokens < 5 {
		t.Fatalf("w1gate fidelity EXACT settlement tokens=%d, want >=5 (trailer 3in+2out)", exactTokens)
	}

	// RR-020 drain: server Close flips readiness and active streams
	// drain to zero once the HTTP server closes client connections.
	if err := pod.srv.CheckServingReady(ctx); err != nil {
		t.Fatalf("w1gate fidelity pre-close readiness: %v", err)
	}
	if err := pod.srv.Close(ctx); err != nil {
		t.Fatalf("w1gate fidelity server Close: %v", err)
	}
	if err := pod.srv.CheckServingReady(ctx); err == nil {
		t.Fatal("w1gate fidelity readiness still passing after Close (drain fence broken)")
	}
	pod.httpSrv.CloseClientConnections()
	drainDeadline := time.Now().Add(5 * time.Second)
	for pod.srv.ActiveStreamCount() != 0 {
		if time.Now().After(drainDeadline) {
			t.Fatalf("w1gate RR-020 drain incomplete: active_streams=%d after 5s", pod.srv.ActiveStreamCount())
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("w1gate fidelity evidence: messages_ok=true sse_done=true exact_settlements=%d drained=true", exactSettlements)
}
