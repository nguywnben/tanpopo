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

func TestKEKRegistry_SyncLoadedWithRing(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	if err := store.SyncLoadedKEKRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err := store.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]KEKRegistryEntry{}
	for _, e := range entries {
		byID[e.KeyID] = e
	}
	if byID["kek_v2"].State != KEKStateActivePrimary || !byID["kek_v2"].IsPrimary {
		t.Fatalf("kek_v2 after loaded-sync = %+v", byID["kek_v2"])
	}
	if byID["kek_v1"].State != KEKStateDecryptOnlyRewrapping {
		t.Fatalf("kek_v1 after loaded-sync = %+v", byID["kek_v1"])
	}
	// Idempotent: a second sync preserves states.
	if err := store.SyncLoadedKEKRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	_ = ring
}

func TestKEKRegistry_SyncLoadedStaticFallback(t *testing.T) {
	ctx := context.Background()
	env := newVaultTestEnv(t, 0)
	if err := env.vault.SyncLoadedKEKRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err := env.vault.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].KeyID != "kek_v1" || entries[0].State != KEKStateActivePrimary || entries[0].ProviderKind != "LOCAL_ENV" {
		t.Fatalf("static loaded-sync entries = %+v", entries)
	}
}

func TestKEKRegistry_SyncGuards(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "bad id"); err == nil {
		t.Fatal("sync accepted invalid active id")
	}
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_nope"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("sync active-not-loaded err = %v, want ErrInvalidInput", err)
	}
	// A retired key loaded again at boot must fail closed (no resurrection).
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); err != nil {
		t.Fatalf("retire to seed retired row: %v", err)
	}
	infos := append(ring.LoadedInfos(), KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"})
	if err := store.SyncKEKRegistry(ctx, infos, "kek_v2"); !errors.Is(err, ErrCryptoShreddedIrreversible) {
		t.Fatalf("re-sync retired key err = %v, want ErrCryptoShreddedIrreversible", err)
	}
}

func TestKEKRegistry_PromoteBranches(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	if err := store.PromoteKEK(ctx, "bad id"); err == nil {
		t.Fatal("promote accepted invalid id")
	}
	if err := store.PromoteKEK(ctx, "kek_missing"); !errors.Is(err, ErrKEKRegistryNotFound) {
		t.Fatalf("promote missing err = %v, want ErrKEKRegistryNotFound", err)
	}
	// Already-primary promotion is idempotent success.
	if err := store.PromoteKEK(ctx, "kek_v2"); err != nil {
		t.Fatalf("promote already-active: %v", err)
	}
	// STAGED key loaded in the ring promotes to ACTIVE_PRIMARY.
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v3", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v3"}, mustStatic(t, "kek_v3", 55)); err != nil {
		t.Fatal(err)
	}
	now := store.nowMs()
	if _, err := env.vault.db.ExecContext(ctx, `
		INSERT INTO vault_kek_registry (kek_key_id, provider_kind, key_uri, state, envelope_format_version, is_primary_wrap_key, pending_rotation_obligation, version, created_at_ms, activated_at_ms, retired_at_ms, updated_at_ms)
		VALUES ('kek_v3', 'LOCAL_ENV', 'kek_v3', 'STAGED', 2, 0, 0, 1, ?, NULL, NULL, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if err := store.PromoteKEK(ctx, "kek_v3"); err != nil {
		t.Fatalf("promote staged: %v", err)
	}
	if active, _ := ring.ActiveKeyID(ctx); active != "kek_v3" {
		t.Fatalf("ring active after staged promote = %q", active)
	}
	// Retired and shredded keys fail closed irreversible.
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); err != nil {
		t.Fatalf("retire kek_v1 to seed retired row: %v", err)
	}
	if err := store.PromoteKEK(ctx, "kek_v1"); !errors.Is(err, ErrCryptoShreddedIrreversible) {
		t.Fatalf("promote retired err = %v, want ErrCryptoShreddedIrreversible", err)
	}
	if _, err := env.vault.db.ExecContext(ctx, `UPDATE vault_kek_registry SET state = 'CRYPTO_SHREDDED' WHERE kek_key_id = 'kek_v3'`); err != nil {
		t.Fatal(err)
	}
	if err := store.PromoteKEK(ctx, "kek_v3"); !errors.Is(err, ErrCryptoShreddedIrreversible) {
		t.Fatalf("promote shredded err = %v, want ErrCryptoShreddedIrreversible", err)
	}
	// NOTE: an unknown registry state cannot be seeded — the state CHECK
	// domain rejects it at write time, so PromoteKEK's default branch is
	// defensive-only on both dialects.
}

func TestKEKRegistry_CheckPromoteProviderBranches(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	// Loaded non-active key the ring can switch to.
	if err := store.checkPromoteProvider(ctx, "kek_v1"); err != nil {
		t.Fatalf("check loaded key: %v", err)
	}
	// Already-active key short-circuits.
	if err := store.checkPromoteProvider(ctx, "kek_v2"); err != nil {
		t.Fatalf("check active key: %v", err)
	}
	// Switchable provider that has not loaded the target fails closed.
	if err := store.checkPromoteProvider(ctx, "kek_ghost"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("check unloaded key err = %v, want ErrKEKInvalidState", err)
	}
	// Provider whose ActiveKeyID errors (empty ring) fails closed.
	emptyRing, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	defer emptyRing.Close()
	store.kek = emptyRing
	defer func() { store.kek = ring }()
	if err := store.checkPromoteProvider(ctx, "kek_v1"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("check with unreadable provider err = %v, want ErrKEKInvalidState", err)
	}
}

func TestKEKRegistry_RetireBranches(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireMasterKEK(ctx, "bad id"); err == nil {
		t.Fatal("retire accepted invalid id")
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_missing"); !errors.Is(err, ErrKEKRegistryNotFound) {
		t.Fatalf("retire missing err = %v, want ErrKEKRegistryNotFound", err)
	}
	now := store.nowMs()
	// STAGED keys cannot retire (state gate).
	if _, err := env.vault.db.ExecContext(ctx, `
		INSERT INTO vault_kek_registry (kek_key_id, provider_kind, key_uri, state, envelope_format_version, is_primary_wrap_key, pending_rotation_obligation, version, created_at_ms, activated_at_ms, retired_at_ms, updated_at_ms)
		VALUES ('kek_staged', 'LOCAL_ENV', 'kek_staged', 'STAGED', 2, 0, 0, 1, ?, NULL, NULL, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_staged"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("retire staged err = %v, want ErrKEKInvalidState", err)
	}
	// CRYPTO_SHREDDED keys report irreversible.
	if _, err := env.vault.db.ExecContext(ctx, `UPDATE vault_kek_registry SET state = 'CRYPTO_SHREDDED' WHERE kek_key_id = 'kek_staged'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_staged"); !errors.Is(err, ErrCryptoShreddedIrreversible) {
		t.Fatalf("retire shredded err = %v, want ErrCryptoShreddedIrreversible", err)
	}
	// Registry says DECRYPT_ONLY but the ring still has the key active:
	// the local scrub refuses and surfaces invalid-state (never strands
	// the registry transition half-applied silently).
	if err := ring.SetActive("kek_v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("retire ring-active err = %v, want ErrKEKInvalidState", err)
	}
}

func TestKEKRegistry_FinalizeBranches(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	runFinalize := func(kekID string) error {
		tx, err := store.registryWriteTx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := store.finalizeKEKRetirementTx(ctx, tx, kekID); err != nil {
			return err
		}
		return tx.Commit()
	}
	// Clean success transitions to RETIRED_SCRUBBED.
	if err := runFinalize("kek_v1"); err != nil {
		t.Fatalf("finalize clean: %v", err)
	}
	entries, _ := store.ListKEKRegistry(ctx)
	for _, e := range entries {
		if e.KeyID == "kek_v1" && e.State != KEKStateRetiredScrubbed {
			t.Fatalf("kek_v1 after finalize = %+v", e)
		}
	}
	// Second finalize observes the terminal state.
	if err := runFinalize("kek_v1"); !errors.Is(err, ErrKEKAlreadyRetired) {
		t.Fatalf("finalize again err = %v, want ErrKEKAlreadyRetired", err)
	}
	// Shredded state reports irreversible.
	if _, err := env.vault.db.ExecContext(ctx, `UPDATE vault_kek_registry SET state = 'CRYPTO_SHREDDED' WHERE kek_key_id = 'kek_v1'`); err != nil {
		t.Fatal(err)
	}
	if err := runFinalize("kek_v1"); !errors.Is(err, ErrCryptoShreddedIrreversible) {
		t.Fatalf("finalize shredded err = %v, want ErrCryptoShreddedIrreversible", err)
	}
	// Any other state (here ACTIVE_PRIMARY) is a concurrent-change abort.
	if err := runFinalize("kek_v2"); !errors.Is(err, ErrKEKInvalidState) {
		t.Fatalf("finalize active err = %v, want ErrKEKInvalidState", err)
	}
}

func TestKEKRegistry_ConvergenceUnparseableRow(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	// A loaded set that is valid JSON but not a string array fails closed
	// (no staleness exemption). Malformed JSON itself cannot be seeded:
	// the column carries a json_valid CHECK.
	env.insertClusterNode(t, "dp-node-bad", `{"kek_v1":true}`, env.vault.nowMs())
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, ErrClusterNodesNotConverged) {
		t.Fatalf("retire with unparseable node err = %v, want ErrClusterNodesNotConverged", err)
	}
}

func TestKEKRegistry_CountDependentsInvalidID(t *testing.T) {
	ctx := context.Background()
	_, store, _ := registryRingEnv(t)
	if _, err := store.CountKEKDependents(ctx, "bad id"); err == nil {
		t.Fatal("count accepted invalid kek id")
	}
}

func TestParseLoadedKEKIDs_Branches(t *testing.T) {
	if ids, err := parseLoadedKEKIDs(nil); err != nil || ids != nil {
		t.Fatalf("nil raw = %v, %v", ids, err)
	}
	for _, text := range []string{"", "  ", "null"} {
		if ids, err := parseLoadedKEKIDs(text); err != nil || ids != nil {
			t.Fatalf("raw %q = %v, %v want nil,nil", text, ids, err)
		}
	}
	ids, err := parseLoadedKEKIDs(`["kek_v1","kek_v2"]`)
	if err != nil || len(ids) != 2 || ids[0] != "kek_v1" {
		t.Fatalf("string raw = %v, %v", ids, err)
	}
	ids, err = parseLoadedKEKIDs([]byte(`["kek_v9"]`))
	if err != nil || len(ids) != 1 || ids[0] != "kek_v9" {
		t.Fatalf("bytes raw = %v, %v", ids, err)
	}
	if _, err := parseLoadedKEKIDs(int64(3)); err == nil {
		t.Fatal("unsupported raw type accepted")
	}
	if _, err := parseLoadedKEKIDs("{not-json"); err == nil {
		t.Fatal("malformed JSON accepted")
	}
	if _, err := parseLoadedKEKIDs(`{"kek_v1":true}`); err == nil {
		t.Fatal("non-array JSON accepted")
	}
}

// switchErrProvider delegates everything to a ring except SetActive, which
// fails — exercising PromoteKEK's post-commit switch-error surface.
type switchErrProvider struct {
	*RingKEKProvider
	err error
}

func (p *switchErrProvider) SetActive(string) error { return p.err }

// switchOnlyProvider exposes SetActive without LoadedKeyIDs, exercising
// checkPromoteProvider's no-loader fallthrough.
type switchOnlyProvider struct {
	KEKProvider
}

func (p *switchOnlyProvider) SetActive(string) error { return nil }

// retireErrProvider fails RetireKey with a non-sentinel error, exercising
// RetireMasterKEK's generic scrub-error wrap.
type retireErrProvider struct {
	KEKProvider
	err error
}

func (p *retireErrProvider) RetireKey(string) error { return p.err }

func TestKEKRegistry_SyncLoadedErrorBranches(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	// Provider with no active key: ActiveKeyID error propagates.
	emptyRing, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	defer emptyRing.Close()
	store.kek = emptyRing
	if err := store.SyncLoadedKEKRegistry(ctx); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("SyncLoaded empty provider err = %v, want ErrInvalidMasterKey", err)
	}
	// Provider without LoadedInfos/LoadedKeyIDs: single-key LOCAL_ENV
	// fallback synthesized from the active ID.
	store.kek = &switchOnlyProvider{KEKProvider: mustStatic(t, "kek_v1", 9)}
	if err := store.SyncLoadedKEKRegistry(ctx); err != nil {
		t.Fatalf("SyncLoaded no-loader fallback: %v", err)
	}
	store.kek = ring
	entries, err := store.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].KeyID != "kek_v1" || entries[0].State != KEKStateActivePrimary {
		t.Fatalf("entries after fallback sync = %+v", entries)
	}
}

func TestKEKRegistry_ListEmptyIsNonNil(t *testing.T) {
	ctx := context.Background()
	env := newVaultTestEnv(t, 0)
	entries, err := env.vault.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if entries == nil || len(entries) != 0 {
		t.Fatalf("empty list = %#v, want non-nil empty", entries)
	}
}

func TestKEKRegistry_PromotePostCommitSwitchError(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("fake switch failure")
	store.kek = &switchErrProvider{RingKEKProvider: ring, err: sentinel}
	if err := store.PromoteKEK(ctx, "kek_v1"); !errors.Is(err, sentinel) {
		t.Fatalf("promote switch err = %v, want sentinel wrap", err)
	}
	// The registry transition committed before the in-memory switch was
	// attempted; the error surfaces the divergence instead of hiding it.
	entries, err := store.ListKEKRegistry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.KeyID == "kek_v1" && e.State != KEKStateActivePrimary {
			t.Fatalf("kek_v1 after switch-failed promote = %+v, want committed ACTIVE_PRIMARY", e)
		}
	}
}

func TestKEKRegistry_CheckPromoteNoLoaderProvider(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	store.kek = &switchOnlyProvider{KEKProvider: ring}
	// Can switch, no LoadedKeyIDs surface: falls through to nil (the ring
	// SetActive call itself remains the fail-closed guard).
	if err := store.checkPromoteProvider(ctx, "kek_v1"); err != nil {
		t.Fatalf("checkPromote no-loader = %v, want nil", err)
	}
}

func TestKEKRegistry_RetireScrubGenericError(t *testing.T) {
	ctx := context.Background()
	_, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("fake scrub failure")
	store.kek = &retireErrProvider{KEKProvider: ring, err: sentinel}
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, sentinel) {
		t.Fatalf("retire scrub err = %v, want sentinel wrap", err)
	}
}

func TestKEKRegistry_PostgresDialectSeams(t *testing.T) {
	ctx := context.Background()
	env, store, _ := registryRingEnv(t)
	// Cancelled context fails the SQLite dependents count closed.
	tx0, err := env.vault.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.countKEKDependentsTx(cctx, tx0, "kek_v1"); err == nil {
		t.Fatal("cancelled dependents count accepted")
	}
	_ = tx0.Rollback()
	store.dialect = port.DialectPostgres
	// PG operator-RLS setup inside registryWriteTx fails closed on the
	// SQLite test DB instead of silently proceeding.
	if err := store.PromoteKEK(ctx, "kek_v1"); err == nil {
		t.Fatal("PG-dialect PromoteKEK on SQLite accepted")
	}
	if got := store.registryForUpdateSuffix(); got != " FOR UPDATE" {
		t.Fatalf("PG suffix = %q, want FOR UPDATE", got)
	}
	if got := store.effectiveDialect(ctx); got != port.DialectPostgres {
		t.Fatalf("effectiveDialect = %q, want postgres", got)
	}
	// PG dependents query against the SQLite test DB fails closed with a
	// wrapped error (no silent zero count).
	tx, err := env.vault.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := store.countKEKDependentsTx(ctx, tx, "kek_v1"); err == nil {
		t.Fatal("PG dependents query on SQLite accepted")
	}
	// PG org-read tx requires an org id before any DB work.
	called := false
	if err := store.withOrgReadTx(ctx, "", func(sqlQueryRowExecutor, port.Dialect) error { called = true; return nil }); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PG withOrgReadTx empty org err = %v, want ErrInvalidInput", err)
	}
	if called {
		t.Fatal("PG withOrgReadTx ran fn for empty org")
	}
}

func TestKEKRegistry_ClosedStoreFailsClosed(t *testing.T) {
	ctx := context.Background()
	env, store, ring := registryRingEnv(t)
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatal(err)
	}
	if err := env.vault.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err == nil {
		t.Fatal("SyncKEKRegistry on closed DB succeeded")
	}
	if err := store.PromoteKEK(ctx, "kek_v1"); err == nil {
		t.Fatal("PromoteKEK on closed DB succeeded")
	}
	if _, err := store.RetireMasterKEK(ctx, "kek_v1"); err == nil {
		t.Fatal("RetireMasterKEK on closed DB succeeded")
	}
	if _, err := store.ListKEKRegistry(ctx); err == nil {
		t.Fatal("ListKEKRegistry on closed DB succeeded")
	}
	if _, err := store.CountKEKDependents(ctx, "kek_v1"); err == nil {
		t.Fatal("CountKEKDependents on closed DB succeeded")
	}
	if err := store.VerifyAllDEKEnvelopes(ctx); err == nil {
		t.Fatal("VerifyAllDEKEnvelopes on closed DB succeeded")
	}
	if _, err := store.VerifyAllSecretEnvelopes(ctx); err == nil {
		t.Fatal("VerifyAllSecretEnvelopes on closed DB succeeded")
	}
}
