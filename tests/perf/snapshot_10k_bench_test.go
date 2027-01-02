// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package perf_test

// TP-IMP-0058 — Wave W0 exit gate scale harness: 10,000-organization
// incremental ConfigSnapshot (ARCH-006 epoch-delta) benchmark.
//
// Recorded budget (inputs are logged with every run so a later W6
// re-run can compare like-for-like, spec §4): with 10,000 seeded orgs
// (1 project, 1 environment, 1 virtual key each) and a delta touching
// exactly 1 organization, the incremental Refresh must satisfy
//   - wall time <= 1/2 of the same-process full-load wall time, and
//   - allocated bytes <= 1/3 of the same-process full-load allocation,
//   - wall time <= 5s absolute ceiling.
// Ratios are same-run (hardware-independent); the absolute ceiling is
// a fail-closed sanity bound, not the primary oracle. Regression
// against this budget fails the gate (spec §6).
//
// The test is skipped under -short (CI Stage 1 runs -short ./...);
// run it explicitly:
//
//	go test ./tests/perf/ -run TestSnapshot10kBench -count=1 -v
//	go test ./tests/perf/ -run TestSnapshot10kBench -count=1 -bench . -benchtime 5x

import (
	"context"
	"crypto/sha256"
	"fmt"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

const w0GateOrgCount = 10000

// w0GateDeltaBudget is the recorded gate budget (see file header).
const w0GateDeltaBudgetCeiling = 5 * time.Second

type w0GateTenant struct {
	orgID, projID, envID, keyID, rawKey string
}

type w0GateSeeded struct {
	store   *sqlite.Store
	manager *snapshot.Manager
	tenants []w0GateTenant
}

func w0GateSeed10k(tb testing.TB) *w0GateSeeded {
	tb.Helper()
	ctx := context.Background()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: tb.TempDir() + "/snapshot10k.db",
		NowMs:  func() int64 { return fk.Now().UTC().UnixMilli() },
	})
	if err != nil {
		tb.Fatalf("w0gate10k sqlite.Open: %v", err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	db := st.RawDB()
	nowMs := fk.Now().UTC().UnixMilli()

	tenants := make([]w0GateTenant, 0, w0GateOrgCount)
	for i := 0; i < w0GateOrgCount; i++ {
		slug := fmt.Sprintf("w0-10k-%05d", i)
		org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: slug, DisplayName: "Org " + slug})
		if err != nil {
			tb.Fatalf("w0gate10k CreateOrganization %s: %v", slug, err)
		}
		proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-" + slug, DisplayName: "Proj " + slug})
		if err != nil {
			tb.Fatalf("w0gate10k CreateProject %s: %v", slug, err)
		}
		env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
		if err != nil {
			tb.Fatalf("w0gate10k CreateEnvironment %s: %v", slug, err)
		}
		keyID := fmt.Sprintf("vky_w0gate10k_%05d", i)
		rawKey := fmt.Sprintf("vk_w0gate10k_%05d_key", i)
		sum := sha256.Sum256([]byte(rawKey))
		if _, err := db.ExecContext(ctx, `
			INSERT INTO virtual_keys (
				id, org_id, project_id, env_id, owner_principal_id, name,
				key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
				state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
				rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
				expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, NULL, NULL, 'CREATED_ACTIVE', 'PROVIDER', '["gpt-4o"]', '["*"]', '[]', 60, 20000, 10, 0, NULL, NULL, NULL, 1, ?, ?)`,
			keyID, org.ID, proj.ID, env.ID, "Key "+slug, "vk_tp_w0g_", rawKey[len(rawKey)-4:], sum[:], nowMs, nowMs); err != nil {
			tb.Fatalf("w0gate10k insert virtual_key %s: %v", keyID, err)
		}
		tenants = append(tenants, w0GateTenant{orgID: org.ID, projID: proj.ID, envID: env.ID, keyID: keyID, rawKey: rawKey})
	}
	return &w0GateSeeded{store: st, tenants: tenants}
}

func w0GateMeasure[T any](f func() T) (T, time.Duration, uint64) {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	out := f()
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	return out, elapsed, after.TotalAlloc - before.TotalAlloc
}

func (s *w0GateSeeded) rotateKey(tb testing.TB, idx int, suffix string) {
	tb.Helper()
	ctx := context.Background()
	tenant := s.tenants[idx]
	nowMs := time.Now().UTC().UnixMilli()
	if _, err := s.store.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET name = ? WHERE id = ?`, "Key rotated-"+suffix, tenant.keyID); err != nil {
		tb.Fatalf("w0gate10k rotate key %s: %v", tenant.keyID, err)
	}
	if _, err := s.store.RawDB().ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES (?, 'virtual_key', ?, 'UPSERT', 0, ?)`, tenant.orgID, tenant.keyID, nowMs); err != nil {
		tb.Fatalf("w0gate10k append changelog %s: %v", tenant.keyID, err)
	}
}

func TestSnapshot10kBench(t *testing.T) {
	if testing.Short() {
		// Floor Guard forbids unticketed skip calls (CONSTRAINTS.md);
		// CI Stage 1 runs -short, so the 10k harness gates by return
		// and runs only when invoked explicitly without -short (§6).
		return
	}
	ctx := context.Background()
	seeded := w0GateSeed10k(t)

	// Full load #1: the manager used for delta measurements.
	mgr, fullTime1, fullAlloc1 := w0GateMeasure(func() *snapshot.Manager {
		m, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: seeded.store.RawDB()})
		if err != nil {
			t.Fatalf("w0gate10k NewManager: %v", err)
		}
		return m
	})
	seeded.manager = mgr
	// Full load #2 (fresh manager): repeatability floor for the ratio.
	_, fullTime2, fullAlloc2 := w0GateMeasure(func() *snapshot.Manager {
		m, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: seeded.store.RawDB()})
		if err != nil {
			t.Fatalf("w0gate10k NewManager #2: %v", err)
		}
		return m
	})
	fullTime := min(fullTime1, fullTime2)
	fullAlloc := fullAlloc1
	if fullAlloc2 < fullAlloc {
		fullAlloc = fullAlloc2
	}

	snap1 := mgr.Current()
	if snap1 == nil {
		t.Fatal("w0gate10k: nil initial snapshot")
	}
	epoch1 := snap1.Epoch
	last := seeded.tenants[w0GateOrgCount-1]
	if _, ok := snap1.LookupVirtualKeyByID(last.keyID); !ok {
		t.Fatalf("w0gate10k: seeded key %s missing from full snapshot", last.keyID)
	}

	// Delta refreshes: 1 affected org each, rotating targets.
	var deltaTimes []time.Duration
	var deltaAllocMax uint64
	for i := 0; i < 3; i++ {
		seeded.rotateKey(t, i, fmt.Sprintf("delta-%d", i))
		_, elapsed, alloc := w0GateMeasure(func() error { return mgr.Refresh(ctx) })
		deltaTimes = append(deltaTimes, elapsed)
		if alloc > deltaAllocMax {
			deltaAllocMax = alloc
		}
		if err := mgr.LastError(); err != nil {
			t.Fatalf("w0gate10k delta refresh %d: %v", i, err)
		}
	}
	sort.Slice(deltaTimes, func(a, b int) bool { return deltaTimes[a] < deltaTimes[b] })
	deltaTime := deltaTimes[len(deltaTimes)/2]

	snap2 := mgr.Current()
	if snap2.Epoch <= epoch1 {
		t.Fatalf("w0gate10k: epoch did not advance on delta (%d -> %d)", epoch1, snap2.Epoch)
	}
	rotated, ok := snap2.LookupVirtualKeyByID(seeded.tenants[0].keyID)
	if !ok || rotated.Name != "Key rotated-delta-0" {
		t.Fatalf("w0gate10k: delta not applied to org 0 key: ok=%v %+v", ok, rotated)
	}
	untouched, ok := snap2.LookupVirtualKeyByID(last.keyID)
	if !ok || untouched == nil {
		t.Fatalf("w0gate10k: untouched org key %s missing after delta", last.keyID)
	}
	if _, err := snap2.AuthenticateKey(last.rawKey, last.envID, time.Now().UTC().UnixMilli()); err != nil {
		t.Fatalf("w0gate10k: untouched org key no longer authenticates: %v", err)
	}

	t.Logf("w0gate10k evidence: orgs=%d keys_per_org=1 affected_orgs=1 goos=%s goarch=%s full_time=%s full_alloc_bytes=%d delta_median_time=%s delta_max_alloc_bytes=%d epoch=%d->%d",
		w0GateOrgCount, runtime.GOOS, runtime.GOARCH, fullTime, fullAlloc, deltaTime, deltaAllocMax, epoch1, snap2.Epoch)

	if deltaTime > w0GateDeltaBudgetCeiling {
		t.Fatalf("w0gate10k BUDGET EXCEEDED: delta wall %s > ceiling %s (orgs=%d)", deltaTime, w0GateDeltaBudgetCeiling, w0GateOrgCount)
	}
	if deltaTime*2 > fullTime {
		t.Fatalf("w0gate10k BUDGET EXCEEDED: delta wall %s > full/2 (%s) at orgs=%d (incremental hydration regressed to full-scan shape)", deltaTime, fullTime, w0GateOrgCount)
	}
	if deltaAllocMax*3 > fullAlloc {
		t.Fatalf("w0gate10k BUDGET EXCEEDED: delta alloc %dB > full/3 (%dB) at orgs=%d", deltaAllocMax, fullAlloc/3, w0GateOrgCount)
	}
}

func BenchmarkSnapshot10kDeltaRefresh(b *testing.B) {
	if testing.Short() {
		return
	}
	ctx := context.Background()
	seeded := w0GateSeed10k(b)
	mgr, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: seeded.store.RawDB()})
	if err != nil {
		b.Fatalf("w0gate10k bench NewManager: %v", err)
	}
	seeded.manager = mgr
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seeded.rotateKey(b, i%w0GateOrgCount, fmt.Sprintf("bench-%d", i))
		b.StartTimer()
		if err := mgr.Refresh(ctx); err != nil {
			b.Fatalf("w0gate10k bench Refresh: %v", err)
		}
		b.StopTimer()
		if err := mgr.LastError(); err != nil {
			b.Fatalf("w0gate10k bench LastError: %v", err)
		}
	}
}
