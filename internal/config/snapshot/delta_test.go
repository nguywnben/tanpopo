// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package snapshot

import (
	"context"
	"crypto/sha256"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func seedDeltaTenant(t *testing.T, st *sqlite.Store, fk *clock.FakeClock, slug, keyID, rawKey string) (orgID, projID, envID string) {
	t.Helper()
	ctx := context.Background()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: slug, DisplayName: "Org " + slug})
	if err != nil {
		t.Fatalf("CreateOrganization %s: %v", slug, err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-" + slug, DisplayName: "Proj " + slug})
	if err != nil {
		t.Fatalf("CreateProject %s: %v", slug, err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("CreateEnvironment %s: %v", slug, err)
	}
	sum := sha256.Sum256([]byte(rawKey))
	nowMs := fk.Now().UTC().UnixMilli()
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
			state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, NULL, NULL, 'CREATED_ACTIVE', 'PROVIDER', '["gpt-4o"]', '["*"]', '[]', 60, 20000, 10, 0, NULL, NULL, NULL, 1, ?, ?)`,
		keyID, org.ID, proj.ID, env.ID, "Key "+slug, "vk_tp_"+slug+"_", rawKey[len(rawKey)-4:], sum[:], nowMs, nowMs,
	); err != nil {
		t.Fatalf("insert virtual_key %s: %v", slug, err)
	}
	return org.ID, proj.ID, env.ID
}

// TP-IMP-0053/ARCH-006: an epoch delta reloads only the affected org; the
// untouched org's views and the provider catalog are reused verbatim, and
// catalog-neutral rows advance the epoch without replacing any catalog.
func TestEpochDeltaHydrationReloadsOnlyAffectedOrg(t *testing.T) {
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openTestSQLite(t, fk)
	ctx := context.Background()
	db := st.RawDB()

	orgA, _, _ := seedDeltaTenant(t, st, fk, "delta-a", "vky_delta_a_0000000000000001", "vk_tp_delta_a_key1")
	orgB, projB, envB := seedDeltaTenant(t, st, fk, "delta-b", "vky_delta_b_0000000000000002", "vk_tp_delta_b_key2")
	nowMs := fk.Now().UTC().UnixMilli()
	for _, row := range []deltaRow{{orgID: orgA, entityKind: "virtual_key"}, {orgID: orgB, entityKind: "virtual_key"}} {
		oid := row.orgID
		if _, err := db.ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES (?, ?, 'seed', 'UPSERT', 0, ?)`, oid, row.entityKind, nowMs); err != nil {
			t.Fatalf("seed changelog: %v", err)
		}
	}

	mgr, err := NewManager(ctx, ManagerConfig{DB: db})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	snap1 := mgr.Current()
	if snap1 == nil {
		t.Fatal("nil initial snapshot")
	}
	keyB1, ok := snap1.LookupVirtualKeyByID("vky_delta_b_0000000000000002")
	if !ok {
		t.Fatal("key B missing from initial snapshot")
	}
	effB1, ok := snap1.LookupEffectiveConfig(orgB, projB, envB)
	if !ok {
		t.Fatal("effective config B missing from initial snapshot")
	}

	// Mutate org A only: rename + revoke its key and append one delta row.
	if _, err := db.ExecContext(ctx, `UPDATE virtual_keys SET state = 'REVOKED', name = 'Key rotated' WHERE id = 'vky_delta_a_0000000000000001'`); err != nil {
		t.Fatalf("mutate key A: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES (?, 'virtual_key', 'vky_delta_a_0000000000000001', 'REVOKE', 1, ?)`, orgA, nowMs+1); err != nil {
		t.Fatalf("append delta changelog: %v", err)
	}
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("Refresh delta: %v", err)
	}
	snap2 := mgr.Current()
	if snap2.Epoch <= snap1.Epoch {
		t.Fatalf("epoch did not advance: %d -> %d", snap1.Epoch, snap2.Epoch)
	}
	keyA2, ok := snap2.LookupVirtualKeyByID("vky_delta_a_0000000000000001")
	if !ok {
		t.Fatal("key A missing after delta")
	}
	if keyA2.State != "REVOKED" || keyA2.Name != "Key rotated" {
		t.Fatalf("key A delta not applied: %+v", keyA2)
	}
	keyB2, ok := snap2.LookupVirtualKeyByID("vky_delta_b_0000000000000002")
	if !ok || keyB2 != keyB1 {
		t.Fatalf("untouched org B key view must be reused verbatim (same pointer): ok=%v same=%v", ok, keyB2 == keyB1)
	}
	effB2, ok := snap2.LookupEffectiveConfig(orgB, projB, envB)
	if !ok || effB2 != effB1 {
		t.Fatalf("untouched org B effective config must be reused verbatim: ok=%v same=%v", ok, effB2 == effB1)
	}
	if snap2.providers == snap1.providers {
		t.Fatal("provider catalog must reload on org-affecting delta (legacy any-advance semantics)")
	}

	// Catalog-neutral delta (kill-switch only): epoch advances, catalogs reused.
	if _, err := db.ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES (NULL, 'emergency_kill_switch', 'ksw_delta_neutral', 'QUARANTINE', 1, ?)`, nowMs+2); err != nil {
		t.Fatalf("append neutral changelog: %v", err)
	}
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("Refresh neutral delta: %v", err)
	}
	snap3 := mgr.Current()
	if snap3.Epoch <= snap2.Epoch {
		t.Fatalf("neutral epoch did not advance: %d -> %d", snap2.Epoch, snap3.Epoch)
	}
	keyB3, ok := snap3.LookupVirtualKeyByID("vky_delta_b_0000000000000002")
	if !ok || keyB3 != keyB1 {
		t.Fatalf("neutral delta must reuse key views verbatim: ok=%v same=%v", ok, keyB3 == keyB1)
	}
	if snap3.providers != snap2.providers {
		t.Fatal("neutral delta must reuse provider catalog")
	}
}

func TestClassifyDeltaFallbacks(t *testing.T) {
	t.Parallel()
	if d := classifyDelta([]deltaRow{{entityKind: "mystery_kind"}}); !d.fullReload {
		t.Fatal("unknown kind must full-reload")
	}
	if d := classifyDelta([]deltaRow{{entityKind: "virtual_key"}}); !d.fullReload {
		t.Fatal("org-scoped kind without org must full-reload")
	}
	if d := classifyDelta(nil); !d.fullReload {
		t.Fatal("empty delta (epoch gap) must full-reload")
	}
	d := classifyDelta([]deltaRow{{entityKind: "provider_adapter"}, {orgID: "org_x", entityKind: "virtual_key"}})
	if d.fullReload || !d.reloadProviders || !d.orgIDs["org_x"] {
		t.Fatalf("provider+org delta misclassified: %+v", d)
	}
	d = classifyDelta([]deltaRow{{entityKind: "emergency_kill_switch"}})
	if d.fullReload || !d.catalogNeutral || d.reloadProviders {
		t.Fatalf("kill-switch delta must be catalog-neutral: %+v", d)
	}
}
