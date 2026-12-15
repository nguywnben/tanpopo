// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// registryRingEnv builds a Store over the test env DB whose KEK provider is
// a two-key ring (kek_v2 active, kek_v1 previous) so registry lifecycle
// transitions exercise the real provider surface.
func registryRingEnv(t *testing.T) (*vaultTestEnv, *Store, *RingKEKProvider) {
	t.Helper()
	env := newVaultTestEnv(t, 0)
	ring, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	pNew := mustStatic(t, "kek_v2", 21)
	pOld := mustStatic(t, "kek_v1", 77)
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v2", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v2"}, pNew); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}, pOld); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ring.Close)
	store, err := NewStore(Config{DB: env.vault.db, KEK: ring, PostShredHook: env.vault.postShred, NowMs: env.vault.nowMs})
	if err != nil {
		t.Fatal(err)
	}
	return env, store, ring
}

func mustRegistryOrg(t *testing.T, env *vaultTestEnv, slug string) string {
	t.Helper()
	org, err := env.sqlite.Tenancy().CreateOrganization(context.Background(), port.CreateOrgParams{Slug: slug, DisplayName: slug})
	if err != nil {
		t.Fatal(err)
	}
	return org.ID
}

func (env *vaultTestEnv) insertClusterNode(t *testing.T, nodeID, loadedJSON string, heartbeatMs int64) {
	t.Helper()
	now := env.vault.nowMs()
	_, err := env.vault.db.ExecContext(context.Background(), `
		INSERT INTO cluster_nodes (node_id, role, listen_addr, config_epoch, snapshot_age_ms, health, storage_engine, wal_bytes, loaded_kek_ids_json, last_heartbeat_ms, started_at_ms)
		VALUES (?, 'all', '127.0.0.1:0', 1, 0, 'ok', 'sqlite', 0, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET loaded_kek_ids_json = excluded.loaded_kek_ids_json, last_heartbeat_ms = excluded.last_heartbeat_ms, health = 'ok'`,
		nodeID, loadedJSON, heartbeatMs, now)
	if err != nil {
		t.Fatalf("insert cluster node: %v", err)
	}
}

func TestKEKRegistry_SyncListAndIdempotency(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	infos := ring.LoadedInfos()
	if err := store.SyncKEKRegistry(ctx, infos, "kek_v2"); err != nil {
		t.Fatal(err)
	}
	entries, err := store.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	byID := map[string]KEKRegistryEntry{}
	for _, e := range entries {
		byID[e.KeyID] = e
	}
	if byID["kek_v2"].State != KEKStateActivePrimary || !byID["kek_v2"].IsPrimary {
		t.Fatalf("kek_v2 = %+v", byID["kek_v2"])
	}
	if byID["kek_v1"].State != KEKStateDecryptOnlyRewrapping || byID["kek_v1"].IsPrimary {
		t.Fatalf("kek_v1 = %+v", byID["kek_v1"])
	}
	// Re-sync is idempotent and preserves states.
	if err := store.SyncKEKRegistry(ctx, infos, "kek_v2"); err != nil {
		t.Fatal(err)
	}
	entries, _ = store.ListKEKRegistry(ctx)
	if len(entries) != 2 {
		t.Fatalf("after resync entries = %+v", entries)
	}
}

func TestKEKRegistry_CountDependentsIncludesBackups(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	// Org DEK wrapped under active kek_v2 counts for kek_v2 only.
	orgCountID := mustRegistryOrg(t, env, "org-reg-count")
	if _, err := store.EnsureOrgDEK(ctx, orgCountID); err != nil {
		t.Fatal(err)
	}
	if n, err := store.CountKEKDependents(ctx, "kek_v2"); err != nil || n != 1 {
		t.Fatalf("count(kek_v2) = %d, %v want 1", n, err)
	}
	if n, err := store.CountKEKDependents(ctx, "kek_v1"); err != nil || n != 0 {
		t.Fatalf("count(kek_v1) = %d, %v want 0", n, err)
	}
	// A PASSED backup verification referencing kek_v1 adds a dependent
	// (mirrors tanpopo_count_kek_dependents backup branch, FND-001).
	now := store.nowMs()
	hex64 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := env.vault.db.ExecContext(ctx, `
		INSERT INTO backup_verification_runs (id, storage_engine, run_kind, backup_uri, manifest_sha256, referenced_kek_ids_jcs, witness_seq_watermark, witness_anchor_mode, verdict, signed_receipt_jcs_json, completed_at_ms)
		VALUES ('bvr_reg_1', 'sqlite', 'ENVELOPE_VERIFY', 'file:///tmp/x.tpop.enc', ?, '["kek_v1"]', 0, 'MODE_A_LOCAL_NON_BYZANTINE_WITNESS', 'PASSED', '{}', ?)`,
		hex64, now); err != nil {
		t.Fatalf("insert backup run: %v", err)
	}
	if n, err := store.CountKEKDependents(ctx, "kek_v1"); err != nil || n != 1 {
		t.Fatalf("count(kek_v1) with backup = %d, %v want 1", n, err)
	}
}

func TestKEKRegistry_RetireLifecycleAndConvergence(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	// Retiring the ACTIVE_PRIMARY is an invalid-state error (LC-09: retire
	// only from DECRYPT_ONLY_REWRAPPING).
	if _, err := store.RetireMasterKEK(ctx, "kek_v2"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("retire active err = %v, want ErrKEKInvalidState", err)
	}
	// Live node still loading kek_v1 blocks retirement (not converged).
	env.insertClusterNode(t, "dp-node-1", `["kek_v1","kek_v2"]`, env.vault.nowMs())
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, ErrClusterNodesNotConverged) {
		t.Fatalf("retire unconverged err = %v, want ErrClusterNodesNotConverged", err)
	}
	// Node heartbeat drops kek_v1 (scrubbed/restarted without it): retire
	// succeeds, registry transitions, ring scrubs the key.
	env.insertClusterNode(t, "dp-node-1", `["kek_v2"]`, env.vault.nowMs())
	verified, err := store.RetireMasterKEK(ctx, "kek_v1")
	if err != nil {
		t.Fatalf("retire converged: %v", err)
	}
	if len(verified) != 1 || verified[0] != "dp-node-1" {
		t.Fatalf("verified nodes = %v", verified)
	}
	entries, _ := store.ListKEKRegistry(ctx)
	for _, e := range entries {
		if e.KeyID == "kek_v1" && e.State != KEKStateRetiredScrubbed {
			t.Fatalf("kek_v1 state after retire = %+v", e)
		}
	}
	if ids := ring.LoadedKeyIDs(); len(ids) != 1 || ids[0] != "kek_v2" {
		t.Fatalf("ring after retire = %v", ids)
	}
	// Re-retire reports the distinct already-retired sentinel (handlers map
	// it to 410 unless the retry carries the original change request).
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, ErrKEKAlreadyRetired) {
		t.Fatalf("re-retire err = %v, want ErrKEKAlreadyRetired", err)
	}
}

func TestKEKRegistry_RetireBlockedByDependents_AC059_01(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	// Wrap an org DEK under kek_v1 directly (pre-rotation row), then attempt
	// retirement: dependents must block with the canonical 409 class.
	orgBID := mustRegistryOrg(t, env, "org-tenant-b")
	if _, err := store.EnsureOrgDEK(ctx, orgBID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_v1' WHERE org_id = ?`, orgBID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, ErrKEKHasActiveDependents) {
		t.Fatalf("retire with dependents err = %v, want ErrKEKHasActiveDependents", err)
	}
}

func TestKEKRegistry_PromoteRotatesPrimary(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	// Demote path: promote kek_v1 (loaded previous) -> ACTIVE_PRIMARY,
	// kek_v2 drops to DECRYPT_ONLY_REWRAPPING, ring active follows.
	if err := store.PromoteKEK(ctx, "kek_v1"); err != nil {
		t.Fatal(err)
	}
	entries, _ := store.ListKEKRegistry(ctx)
	byID := map[string]KEKRegistryEntry{}
	for _, e := range entries {
		byID[e.KeyID] = e
	}
	if byID["kek_v1"].State != KEKStateActivePrimary || !byID["kek_v1"].IsPrimary {
		t.Fatalf("kek_v1 after promote = %+v", byID["kek_v1"])
	}
	if byID["kek_v2"].State != KEKStateDecryptOnlyRewrapping || byID["kek_v2"].IsPrimary {
		t.Fatalf("kek_v2 after promote = %+v", byID["kek_v2"])
	}
	if active, _ := ring.ActiveKeyID(ctx); active != "kek_v1" {
		t.Fatalf("ring active = %q", active)
	}
	if err := store.PromoteKEK(ctx, "kek_missing"); err == nil {
		t.Fatal("promote missing key succeeded")
	}
}

// SA Medium-6: promotion must fail before commit when the provider cannot
// switch (static single-key provider, target only in registry).
func TestKEKRegistry_PromoteFailsPreCommitWhenProviderCannotSwitch(t *testing.T) {
	ctx := context.Background()
	env := newVaultTestEnv(t, 0)
	// Static provider loads only kek_v1 (active). Seed a kek_v2 registry row
	// via sync infos so the registry knows a key the provider cannot activate.
	if err := env.vault.SyncKEKRegistry(ctx, []KEKProviderInfo{
		{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"},
		{KeyID: "kek_v2", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v2"},
	}, "kek_v1"); err != nil {
		t.Fatal(err)
	}
	if err := env.vault.PromoteKEK(ctx, "kek_v2"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("promote err = %v, want ErrKEKInvalidState (pre-commit refusal)", err)
	}
	entries, err := env.vault.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.KeyID == "kek_v2" && e.State == KEKStateActivePrimary {
			t.Fatalf("registry diverged: kek_v2 promoted despite provider refusal: %+v", e)
		}
		if e.KeyID == "kek_v1" && e.State != KEKStateActivePrimary {
			t.Fatalf("kek_v1 demoted despite refused promotion: %+v", e)
		}
	}
}

// SA Low-1: the final committing transaction recounts dependents and
// aborts if a dependent appeared after the pre-check.
func TestKEKRegistry_FinalizeRecountBlocks(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	orgID := mustRegistryOrg(t, env, "org-finalize-recount")
	if _, err := store.EnsureOrgDEK(ctx, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_v1' WHERE org_id = ?`, orgID); err != nil {
		t.Fatal(err)
	}
	tx, err := store.registryWriteTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finalizeKEKRetirementTx(ctx, tx, "kek_v1"); !errors.Is(err, ErrKEKHasActiveDependents) {
		t.Fatalf("finalize err = %v, want ErrKEKHasActiveDependents (recount)", err)
	}
	_ = tx.Rollback()
	entries, _ := store.ListKEKRegistry(ctx)
	for _, e := range entries {
		if e.KeyID == "kek_v1" && e.State != KEKStateDecryptOnlyRewrapping {
			t.Fatalf("kek_v1 state after aborted finalize = %+v", e)
		}
	}
}
