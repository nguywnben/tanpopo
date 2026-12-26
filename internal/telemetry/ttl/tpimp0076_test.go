// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ttl_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/telemetry/ttl"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func fakeSigB64() string {
	// 86 base64 chars + "==" satisfies the STRICT matter sig CHECK.
	return strings.Repeat("A", 85) + "A=="
}

func seedDEKs(t *testing.T, ctx context.Context, db *sql.DB, orgID, projectID string, nowMs int64) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
		INSERT OR IGNORE INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, dek_version, key_generation, created_at_ms, rotated_at_ms)
		VALUES (?, 'kek_v1', X'0304', X'0102', 1, 1, ?, ?)`, orgID, nowMs, nowMs); err != nil {
		t.Fatalf("seed org dek: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT OR IGNORE INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, dek_version, key_generation, created_at_ms, rotated_at_ms)
		VALUES (?, ?, X'0304', X'0102', 1, 1, ?, ?)`, orgID, projectID, nowMs, nowMs); err != nil {
		t.Fatalf("seed project dek: %v", err)
	}
}

// AC-051-02: matter_09 preserves held project/subject records while
// non-held records purge on schedule. AC-051-01: dry-run counts without
// deleting.
func TestTP0076LegalHoldPreservationAndDryRun(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()
	fc := clock.NewFakeClock(time.UnixMilli(1760000000000))
	nowFn := func() int64 { return fc.Now().UnixMilli() }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "ttl0076.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "hold-org", DisplayName: "Hold Org"})
	if err != nil {
		t.Fatal(err)
	}
	projWealth, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-wealth", DisplayName: "Wealth"})
	if err != nil {
		t.Fatal(err)
	}
	projMarketing, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-marketing", DisplayName: "Marketing"})
	if err != nil {
		t.Fatal(err)
	}
	db := st.RawDB()
	nowMs := nowFn()
	seedDEKs(t, ctx, db, org.ID, projWealth.ID, nowMs)
	seedDEKs(t, ctx, db, org.ID, projMarketing.ID, nowMs)

	dayMs := int64(24 * time.Hour / time.Millisecond)
	aged := nowMs - 40*dayMs // beyond 30d trace retention
	windowFrom := nowMs - 60*dayMs
	// window covers aged traces (-40d) and the held blob (created -2h); rows at -65d fall before it.
	windowTo := nowMs
	sig := fakeSigB64()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO legal_hold_matters (
			id, org_id, matter_external_ref, legal_citation_note,
			scoped_project_ids_jcs, scoped_record_classes_jcs,
			window_from_ms, window_to_ms, periodic_review_due_at_ms,
			worm_backend_mode, matter_hpke_public_key_b64, matter_hpke_key_id,
			scope_jcs_sha256, proposer_principal_id, proposer_ed25519_sig_b64,
			approver_principal_id, approver_ed25519_sig_b64, state, created_at_ms)
		VALUES ('matter_09', ?, 'MATTER-09', 'test citation', '[]', '[]', ?, ?, ?,
			'LOCAL_SEALED_HASH_CHAIN', 'AAAA', 'key1', ?, 'usr_prop', ?, 'usr_appr', ?, 'DUAL_CUSTODY_ACTIVE', ?)`,
		org.ID, windowFrom, windowTo, nowMs+dayMs,
		strings.Repeat("a", 64), sig, sig, windowFrom); err != nil {
		t.Fatalf("insert matter: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO legal_hold_custodians (org_id, matter_id, project_id, custodian_pseudonym, added_at_ms)
		VALUES (?, 'matter_09', ?, 'psu_custodian1', ?)`, org.ID, projWealth.ID, windowFrom); err != nil {
		t.Fatalf("insert custodian: %v", err)
	}

	insertTrace := func(reqID, projectID, subject string, ts int64) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
			INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, subject_pseudonym, entry_point, http_status, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
			VALUES (?, ?, ?, ?, ?, 'env_1', ?, 'unified_http', 200, 120, 45, '[]')`,
			reqID, ts, ts, org.ID, projectID, subject); err != nil {
			t.Fatalf("insert trace %s: %v", reqID, err)
		}
	}
	insertTrace("trc_held_custodian", projWealth.ID, "psu_custodian1", aged)                 // held (custodian)
	insertTrace("trc_purge_other_subject", projWealth.ID, "psu_someone_else", aged)          // purge
	insertTrace("trc_purge_other_project", projMarketing.ID, "psu_custodian1", aged)         // purge
	insertTrace("trc_purge_outside_window", projWealth.ID, "psu_custodian1", nowMs-20*dayMs) // purge? aged? no: 20d < 30d retention, not expired at all
	// Outside-window but expired: 40d old is inside window; use a second aged row before windowFrom via created < windowFrom but >= cutoff: cutoff = now-30d, windowFrom=now-60d → any expired row is >= now-40d > windowFrom. Instead craft row at aged-25d = now-65d (expired + before window).
	insertTrace("trc_purge_before_window", projWealth.ID, "psu_custodian1", nowMs-65*dayMs) // purge (before window)

	insertBlob := func(reqID, projectID string, created, expires int64) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
			INSERT INTO debug_payload_blobs (request_id, org_id, project_id, aead_alg, nonce, encrypted_payload_aead, created_at_ms, expires_at_ms)
			VALUES (?, ?, ?, 'AES-256-GCM', X'0102030405060708090a0b0c', X'abcdef', ?, ?)`,
			reqID, org.ID, projectID, created, expires); err != nil {
			t.Fatalf("insert blob %s: %v", reqID, err)
		}
	}
	blobCreated := nowMs - int64(2*time.Hour/time.Millisecond)
	insertBlob("req_blob_held", projWealth.ID, blobCreated, nowMs-1000)     // held (custodian project)
	insertBlob("req_blob_purge", projMarketing.ID, blobCreated, nowMs-1000) // purge

	cleaner, err := ttl.NewCleaner(ttl.Config{DB: db, TraceRetentionDays: 30, BatchSize: 2, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}

	dry, err := cleaner.PurgeDryRun(ctx)
	if err != nil {
		t.Fatalf("PurgeDryRun: %v", err)
	}
	if dry.DeletedTracesMeta != 3 || dry.DeletedDebugBlobs != 1 || dry.HeldTracesMeta != 1 || dry.HeldDebugBlobs != 1 {
		t.Fatalf("dry-run summary = %+v want delTraces=3 delBlobs=1 heldTraces=1 heldBlobs=1", dry)
	}
	var nTraces int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM request_traces_meta`).Scan(&nTraces); err != nil {
		t.Fatal(err)
	}
	if nTraces != 5 {
		t.Fatalf("dry-run deleted rows: traces=%d want 5", nTraces)
	}

	sum, err := cleaner.PurgeOnce(ctx)
	if err != nil {
		t.Fatalf("PurgeOnce: %v", err)
	}
	if sum.DeletedTracesMeta != 3 || sum.DeletedDebugBlobs != 1 || sum.HeldTracesMeta != 1 || sum.HeldDebugBlobs != 1 {
		t.Fatalf("purge summary = %+v", sum)
	}
	remaining := map[string]bool{}
	rows, err := db.QueryContext(ctx, `SELECT request_id FROM request_traces_meta`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		remaining[id] = true
	}
	if !remaining["trc_held_custodian"] {
		t.Fatal("held custodian trace was purged")
	}
	if !remaining["trc_purge_outside_window"] {
		t.Fatal("recent (unexpired) trace was purged")
	}
	if remaining["trc_purge_other_subject"] || remaining["trc_purge_other_project"] || remaining["trc_purge_before_window"] {
		t.Fatalf("non-held traces survived: %v", remaining)
	}
	var nBlobs int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM debug_payload_blobs`).Scan(&nBlobs); err != nil {
		t.Fatal(err)
	}
	if nBlobs != 1 {
		t.Fatalf("blobs remaining=%d want 1 (held)", nBlobs)
	}
}

type fakePartitionLister struct{ names []string }

func (f *fakePartitionLister) ListPartitions(context.Context, string) ([]string, error) {
	return append([]string(nil), f.names...), nil
}
func (f *fakePartitionLister) EnsureLookahead(context.Context, time.Time, int) error { return nil }

// AC-051-03 (SQLite-sealable half): seal computation + idempotency, and
// seal-gated dry-run classification (unsealed expired partitions skip).
// The live PG detach/drop is exercised by gated PG tests.
func TestTP0076PartitionSealAndGating(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()
	fc := clock.NewFakeClock(time.UnixMilli(1760000000000)) // 2025-10-09
	nowFn := func() int64 { return fc.Now().UnixMilli() }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "ttl0076p.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "seal-org", DisplayName: "Seal Org"})
	if err != nil {
		t.Fatal(err)
	}
	db := st.RawDB()
	jan15 := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	hash := func(s string) string { return fmt.Sprintf("%064x", s) }
	for seq := int64(1); seq <= 2; seq++ {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO audit_events (id, created_at_ms, org_id, chain_key, seq_no, actor_kind, actor_id, entry_point, event_type, target_type, target_id, metadata_json, prev_hash, entry_hash)
			VALUES (?, ?, ?, ?, ?, 'admin', 'usr_1', 'admin_api', 'test.event', 'org', ?, '{}', ?, ?)`,
			fmt.Sprintf("aud_%d", seq), jan15+seq, org.ID, org.ID, seq, org.ID,
			hash(fmt.Sprintf("prev%d", seq)), hash(fmt.Sprintf("entry%d", seq))); err != nil {
			t.Fatalf("insert audit event %d: %v", seq, err)
		}
	}

	_, sealKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := func(payload []byte) (string, string, error) {
		return "kek1:audit-partition-seal", base64.StdEncoding.EncodeToString(ed25519.Sign(sealKey, payload)), nil
	}
	fl := &fakePartitionLister{names: []string{"audit_events_2024_01", "audit_events_2024_02", "audit_events_2025_10"}}
	lc, err := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{
		DB: db, Partitions: fl, Signer: signer, AuditRetentionDays: 365, NowMs: nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{DB: db, AuditRetentionDays: 30}); err == nil {
		t.Fatal("expected error for audit retention below 365d floor")
	}
	noSigner, err := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{DB: db, Partitions: fl, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	if err := noSigner.SealAuditPartition(ctx, "audit_events_2024_01"); err == nil {
		t.Fatal("expected fail-closed error sealing without signer")
	}

	if err := lc.SealAuditPartition(ctx, "audit_events_2024_01"); err != nil {
		t.Fatalf("SealAuditPartition: %v", err)
	}
	if err := lc.SealAuditPartition(ctx, "audit_events_2024_01"); err != nil {
		t.Fatalf("SealAuditPartition idempotent: %v", err)
	}
	var sealCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_partition_seals WHERE partition_name='audit_events_2024_01'`).Scan(&sealCount); err != nil {
		t.Fatal(err)
	}
	if sealCount != 1 {
		t.Fatalf("seals for 2024_01 = %d want 1 chain", sealCount)
	}
	var termSeq, firstSeq, evCount int64
	var termHash string
	if err := db.QueryRowContext(ctx, `SELECT first_seq_no, terminal_seq_no, terminal_entry_hash, event_count FROM audit_partition_seals WHERE partition_name='audit_events_2024_01'`).Scan(&firstSeq, &termSeq, &termHash, &evCount); err != nil {
		t.Fatal(err)
	}
	if firstSeq != 1 || termSeq != 2 || evCount != 2 || termHash != hash("entry2") {
		t.Fatalf("seal fields first=%d term=%d hash=%s count=%d", firstSeq, termSeq, termHash, evCount)
	}

	sum, err := lc.RunOnce(ctx, true)
	if err != nil {
		t.Fatalf("RunOnce dry: %v", err)
	}
	joined := func(xs []string) string { return strings.Join(xs, ",") }
	if joined(sum.WouldDrop) != "audit_events_2024_01" {
		t.Fatalf("WouldDrop=%v", sum.WouldDrop)
	}
	if joined(sum.SkippedUnsealed) != "audit_events_2024_02" {
		t.Fatalf("SkippedUnsealed=%v", sum.SkippedUnsealed)
	}
	if len(sum.Dropped) != 0 {
		t.Fatalf("dry-run dropped: %v", sum.Dropped)
	}
}

// SA M1/M2 regression: a partially-sealed partition (chain A sealed, chain
// B signer failure) is never dropped, and dry-run writes no seals.
func TestTP0076PartialSealNeverDropsAndDryRunReadOnly(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()
	fc := clock.NewFakeClock(time.UnixMilli(1760000000000))
	nowFn := func() int64 { return fc.Now().UnixMilli() }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "ttl0076m1.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	orgA, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{ID: "org_aaa", Slug: "seal-a", DisplayName: "Seal A"})
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{ID: "org_bbb", Slug: "seal-b", DisplayName: "Seal B"})
	if err != nil {
		t.Fatal(err)
	}
	db := st.RawDB()
	jan15 := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	hash := func(s string) string { return fmt.Sprintf("%064x", s) }
	for _, orgID := range []string{orgA.ID, orgB.ID} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO audit_events (id, created_at_ms, org_id, chain_key, seq_no, actor_kind, actor_id, entry_point, event_type, target_type, target_id, metadata_json, prev_hash, entry_hash)
			VALUES (?, ?, ?, ?, 1, 'admin', 'usr_1', 'admin_api', 'test.event', 'org', ?, '{}', ?, ?)`,
			"aud_"+orgID, jan15, orgID, orgID, orgID, hash("prev"+orgID), hash("entry"+orgID)); err != nil {
			t.Fatalf("insert audit event %s: %v", orgID, err)
		}
	}
	_, sealKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// Signer succeeds for orgA chain, fails for orgB chain (payload carries chain key).
	signer := func(payload []byte) (string, string, error) {
		if strings.Contains(string(payload), orgB.ID) {
			return "", "", fmt.Errorf("simulated signer failure for chain B")
		}
		return "kek1:audit-partition-seal", base64.StdEncoding.EncodeToString(ed25519.Sign(sealKey, payload)), nil
	}
	fl := &fakePartitionLister{names: []string{"audit_events_2024_01"}}
	lc, err := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{
		DB: db, Partitions: fl, Signer: signer, AuditRetentionDays: 365, NowMs: nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Dry-run before any sealing: read-only — no seal rows written, skipped.
	sumDry, err := lc.RunOnce(ctx, true)
	if err != nil {
		t.Fatalf("RunOnce dry: %v", err)
	}
	if len(sumDry.WouldDrop) != 0 || len(sumDry.SkippedUnsealed) != 1 {
		t.Fatalf("dry summary = %+v want skipped only", sumDry)
	}
	var sealsAfterDry int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_partition_seals`).Scan(&sealsAfterDry); err != nil {
		t.Fatal(err)
	}
	if sealsAfterDry != 0 {
		t.Fatalf("dry-run wrote %d seal rows, want 0 (read-only)", sealsAfterDry)
	}
	// Seal attempt fails on chain B after chain A sealed.
	if err := lc.SealAuditPartition(ctx, "audit_events_2024_01"); err == nil {
		t.Fatal("expected signer failure on chain B")
	}
	var sealsNow int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_partition_seals WHERE partition_name='audit_events_2024_01'`).Scan(&sealsNow); err != nil {
		t.Fatal(err)
	}
	if sealsNow != 1 {
		t.Fatalf("partial seals=%d want 1 (chain A only)", sealsNow)
	}
	// Dry-run classification with partial seal: still skipped, never would-drop.
	sumDry2, err := lc.RunOnce(ctx, true)
	if err != nil {
		t.Fatalf("RunOnce dry2: %v", err)
	}
	if len(sumDry2.WouldDrop) != 0 || len(sumDry2.SkippedUnsealed) != 1 {
		t.Fatalf("partial-seal dry summary = %+v want skipped only", sumDry2)
	}
}

// CR Required: a failing hold probe (cancelled context) aborts the purge
// fail-closed — nothing is deleted.
func TestTP0076HoldProbeFailureAbortsPurge(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()
	fc := clock.NewFakeClock(time.UnixMilli(1760000000000))
	nowFn := func() int64 { return fc.Now().UnixMilli() }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "ttl0076probe.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "probe-org", DisplayName: "Probe Org"})
	if err != nil {
		t.Fatal(err)
	}
	prj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "probe-prj", DisplayName: "Probe Prj"})
	if err != nil {
		t.Fatal(err)
	}
	db := st.RawDB()
	aged := nowFn() - 40*24*60*60*1000
	if _, err := db.ExecContext(ctx, `
		INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, entry_point, http_status, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
		VALUES ('trc_probe_aged', ?, ?, ?, ?, 'env_1', 'unified_http', 200, 120, 45, '[]')`,
		aged, aged, org.ID, prj.ID); err != nil {
		t.Fatalf("seed trace: %v", err)
	}
	cleaner, err := ttl.NewCleaner(ttl.Config{DB: db, TraceRetentionDays: 30, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cleaner.PurgeOnce(cancelled); err == nil {
		t.Fatal("expected error with cancelled context (fail-closed probe), got nil")
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM request_traces_meta WHERE request_id='trc_probe_aged'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("trace deleted despite probe failure: n=%d", n)
	}
}
