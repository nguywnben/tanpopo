// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
	"github.com/nguywnben/tanpopo/internal/telemetry/ttl"
)

// TP-IMP-0076 SA H1 regression (live): legal holds must load under the
// dp_app tenant RLS context — a pooled, context-free load sees zero rows
// under FORCE RLS and purge would delete held records. Requires
// TANPOPO_TEST_PG_ADMIN_DSN (CI Stage 2); hermetic runs skip.
func TestTP0076LiveLegalHoldPreservedUnderDPApp(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0051Bootstrap(t, ctx, adminDSN)
	dbName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")
	migratorDSN := tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("OpenMigratorStore: %v", err)
	}
	defer func() { _ = migrator.Close() }()

	super := tp0051SuperConn(t, ctx, adminDSN, dbName)
	// Deterministic clock inside the shipped traces partitions:
	// now=2026-12-25, aged rows inside request_traces_meta_2026_11.
	const nowMs = int64(1798156800000)  // 2026-12-25T00:00:00Z
	const agedMs = int64(1794800000000) // 2026-11-16 (2026_11 partition)
	dayMs := int64(24 * time.Hour / time.Millisecond)
	windowFrom := nowMs - 60*dayMs
	sig := strings.Repeat("A", 85) + "A=="
	seed := []string{
		fmt.Sprintf(`INSERT INTO organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, witness_org_digest, version, created_at_ms, updated_at_ms)
			VALUES ('org_0076h1', 'tp0076h1', 'TP0076 H1', 'ACTIVE', 'ANY_APPROVED', false, '%s', 1, %d, %d)`, port.WitnessOrgDigest("org_0076h1"), windowFrom, windowFrom),
		fmt.Sprintf(`INSERT INTO projects (id, org_id, slug, display_name, status, enforced_region, witness_project_digest, version, created_at_ms, updated_at_ms)
			VALUES ('prj_0076h1', 'org_0076h1', 'tp0076h1', 'TP0076 H1 Proj', 'ACTIVE', NULL, '%s', 1, %d, %d)`, port.WitnessProjectDigest("org_0076h1", "prj_0076h1"), windowFrom, windowFrom),
		`INSERT INTO environments (id, org_id, project_id, slug, created_at_ms, updated_at_ms)
			VALUES ('env_0076h1', 'org_0076h1', 'prj_0076h1', 'dev', ` + fmt.Sprint(windowFrom) + `, ` + fmt.Sprint(windowFrom) + `)`,
		fmt.Sprintf(`INSERT INTO legal_hold_matters (
			id, org_id, matter_external_ref, legal_citation_note,
			scoped_project_ids_jcs, scoped_record_classes_jcs,
			window_from_ms, window_to_ms, periodic_review_due_at_ms,
			worm_backend_mode, matter_hpke_public_key_b64, matter_hpke_key_id,
			scope_jcs_sha256, proposer_principal_id, proposer_ed25519_sig_b64,
			approver_principal_id, approver_ed25519_sig_b64, state, created_at_ms)
		VALUES ('matter_0076h1', 'org_0076h1', 'MATTER-0076H1', 'live test', '[]'::jsonb, '[]'::jsonb,
			%d, %d, %d, 'LOCAL_SEALED_HASH_CHAIN', 'AAAA', 'key1', '%s', 'prc_prop', '%s', 'prc_appr', '%s', 'DUAL_CUSTODY_ACTIVE', %d)`,
			windowFrom, nowMs, nowMs+dayMs, strings.Repeat("a", 64), sig, sig, windowFrom),
		fmt.Sprintf(`INSERT INTO legal_hold_custodians (org_id, matter_id, project_id, custodian_pseudonym, added_at_ms)
			VALUES ('org_0076h1', 'matter_0076h1', 'prj_0076h1', 'psu_custodian1', %d)`, windowFrom),
		fmt.Sprintf(`INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, subject_pseudonym, entry_point, http_status, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
			VALUES ('trc_0076_held', %d, %d, 'org_0076h1', 'prj_0076h1', 'env_0076h1', 'psu_custodian1', 'unified_http', 200, 120, 45, '[]'::jsonb)`, agedMs, agedMs),
		fmt.Sprintf(`INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, subject_pseudonym, entry_point, http_status, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
			VALUES ('trc_0076_purge', %d, %d, 'org_0076h1', 'prj_0076h1', 'env_0076h1', 'psu_other', 'unified_http', 200, 120, 45, '[]'::jsonb)`, agedMs, agedMs),
	}
	for _, stmt := range seed {
		tp0051Exec(t, ctx, super, stmt)
	}
	// Frozen grants give dp_app no DELETE on traces/blobs (append-only
	// schema); production reaping runs on an owner pool. Grant DELETE in
	// this disposable test database only so the dp_app RLS holds path is
	// exercised end-to-end. The grant gap itself is documented in the PR.
	for _, tbl := range []string{"request_traces_meta", "debug_payload_blobs", "request_traces_meta_2026_11", "request_traces_meta_2026_12"} {
		tp0051Exec(t, ctx, super, fmt.Sprintf(`GRANT DELETE ON TABLE %s TO tanpopo_dp_app`, tbl))
	}

	pools, err := postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlTenantDSN: tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlOpsDSN:    tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
		NowMs:            func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatalf("OpenPools: %v", err)
	}
	t.Cleanup(func() { _ = pools.Close() })

	cleaner, err := ttl.NewCleaner(ttl.Config{
		DB: pools.DataPlane.DB(), TraceRetentionDays: 30, BatchSize: 2,
		NowMs: func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := cleaner.PurgeOnce(ctx)
	if err != nil {
		t.Fatalf("PurgeOnce as dp_app: %v", err)
	}
	if sum.HeldTracesMeta != 1 || sum.DeletedTracesMeta != 1 {
		t.Fatalf("purge summary = %+v want held=1 deleted=1", sum)
	}
	count := func(reqID string) int {
		var n int
		if err := super.QueryRowContext(ctx, `SELECT count(*) FROM request_traces_meta WHERE request_id = $1`, reqID).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", reqID, err)
		}
		return n
	}
	if count("trc_0076_held") != 1 {
		t.Fatal("held trace was purged under dp_app (H1 regression)")
	}
	if count("trc_0076_purge") != 0 {
		t.Fatal("non-held aged trace survived purge")
	}
}

// TP-IMP-0076 SA M1/M2 regression (live): seal-gated partition lifecycle
// on PostgreSQL — dry-run is read-only, non-dry seals then drops only the
// fully-sealed expired partition. Requires TANPOPO_TEST_PG_ADMIN_DSN.
func TestTP0076LivePartitionSealAndDrop(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0051Bootstrap(t, ctx, adminDSN)
	dbName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")
	migratorDSN := tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("OpenMigratorStore: %v", err)
	}
	defer func() { _ = migrator.Close() }()

	super := tp0051SuperConn(t, ctx, adminDSN, dbName)
	tp0051Exec(t, ctx, super, fmt.Sprintf(`INSERT INTO organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, witness_org_digest, version, created_at_ms, updated_at_ms)
		VALUES ('org_0076lc', 'tp0076lc', 'TP0076 LC', 'ACTIVE', 'ANY_APPROVED', false, '%s', 1, 1700000000000, 1700000000000)`, port.WitnessOrgDigest("org_0076lc")))

	pm := migrator.Partitions()
	jan2024 := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	if err := pm.EnsureLookahead(ctx, jan2024, 2); err != nil {
		t.Fatalf("EnsureLookahead Jan2024: %v", err)
	}
	jan15ms := jan2024.UnixMilli()
	hash := func(s string) string { return fmt.Sprintf("%064x", s) }
	for seq := int64(1); seq <= 2; seq++ {
		tp0051Exec(t, ctx, super, fmt.Sprintf(`INSERT INTO audit_events (id, created_at_ms, org_id, chain_key, seq_no, actor_kind, actor_id, entry_point, event_type, target_type, target_id, metadata_json, prev_hash, entry_hash)
			VALUES ('aud_0076_%d', %d, 'org_0076lc', 'org_0076lc', %d, 'admin', 'usr_1', 'admin_api', 'test.event', 'org', 'org_0076lc', '{}'::jsonb, '%s', '%s')`,
			seq, jan15ms+seq, seq, hash(fmt.Sprintf("prev%d", seq)), hash(fmt.Sprintf("entry%d", seq))))
	}

	// Lifecycle runs on the migrator-owned pool (the serve single-pool
	// deployment shape): chain txs set org/system + migration_tx contexts
	// so the frozen migrator_maintenance policy admits seal writes.
	// Split-role pools without seal INSERT capability fail closed instead
	// (documented in partition_lifecycle.go) and never drop unsealed.

	_, sealKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := func(payload []byte) (string, string, error) {
		return "kek1:audit-partition-seal", base64.StdEncoding.EncodeToString(ed25519.Sign(sealKey, payload)), nil
	}
	lc, err := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{
		DB: migrator.DB(), Partitions: pm, Signer: signer, AuditRetentionDays: 365,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Dry-run: read-only, partition classified skipped (not yet sealed).
	sumDry, err := lc.RunOnce(ctx, true)
	if err != nil {
		t.Fatalf("RunOnce dry: %v", err)
	}
	joinedContains := func(xs []string, want string) bool {
		for _, x := range xs {
			if x == want {
				return true
			}
		}
		return false
	}
	if !joinedContains(sumDry.SkippedUnsealed, "audit_events_2024_01") || len(sumDry.WouldDrop) != 0 {
		t.Fatalf("dry summary = %+v want 2024_01 skipped, no would-drop", sumDry)
	}
	var seals int
	if err := super.QueryRowContext(ctx, `SELECT count(*) FROM audit_partition_seals WHERE partition_name='audit_events_2024_01'`).Scan(&seals); err != nil {
		t.Fatal(err)
	}
	if seals != 0 {
		t.Fatalf("dry-run wrote %d seals, want 0", seals)
	}
	// Real run: seals then drops the expired partition.
	sum, err := lc.RunOnce(ctx, false)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !joinedContains(sum.Dropped, "audit_events_2024_01") {
		t.Fatalf("run summary = %+v want 2024_01 dropped", sum)
	}
	if err := super.QueryRowContext(ctx, `SELECT count(*) FROM audit_partition_seals WHERE partition_name='audit_events_2024_01'`).Scan(&seals); err != nil {
		t.Fatal(err)
	}
	if seals != 1 {
		t.Fatalf("seals after run = %d want 1 chain sealed", seals)
	}
	var partitions int
	if err := super.QueryRowContext(ctx, `SELECT count(*) FROM pg_class WHERE relname='audit_events_2024_01'`).Scan(&partitions); err != nil {
		t.Fatal(err)
	}
	if partitions != 0 {
		t.Fatalf("partition still exists after drop: %d", partitions)
	}
}
