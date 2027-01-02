// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sqlite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	sqlitemigrations "github.com/nguywnben/tanpopo/db/migrations/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

var tp0050Tables = []string{
	"admin_api_tokens", "admin_sessions", "data_classification_policies", "enterprises",
	"environments", "hpke_debug_capsules", "idp_federations", "legal_hold_custodians",
	"legal_hold_matters", "member_enrollment_tokens", "mfa_enrollments",
	"migration_principal_lineage", "org_encryption_keys", "org_units", "organizations",
	"principal_login_directory", "principals", "project_encryption_keys", "projects",
	"role_bindings", "scim_tokens", "secret_credentials", "subject_privacy_salts",
	"tombstone_witness_entries", "vault_kek_registry", "vault_key_generations",
	"vault_pending_shred_cleanups", "vault_shred_requests", "virtual_keys", "wif_trust_policies",
}

func TestTP0050FreshChainHasAllThirtyOwnedTables(t *testing.T) {
	t.Parallel()
	st := openTempStore(t, clock.NewFakeClock(time.UnixMilli(1700000000000)))
	ctx := context.Background()
	for _, table := range tp0050Tables {
		var name string
		err := st.RawDB().QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name = ?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("owned table %s missing after 0028..0030: %v", table, err)
		}
	}
	rows, err := st.RawDB().QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		t.Fatal("foreign_key violations after fresh chain")
	}
}

func TestTP0050UpgradeBackfillsScopesAndDigests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "tp0050_upgrade.db")

	// Phase 1: apply only the RC9 chain (0001..0027).
	preFS := fstest.MapFS{}
	entries, err := fs.ReadDir(sqlitemigrations.FS, ".")
	if err != nil {
		t.Fatalf("ReadDir embed: %v", err)
	}
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".sql") || ent.Name() >= "0028_" {
			continue
		}
		data, rerr := fs.ReadFile(sqlitemigrations.FS, ent.Name())
		if rerr != nil {
			t.Fatalf("ReadFile %s: %v", ent.Name(), rerr)
		}
		preFS[ent.Name()] = &fstest.MapFile{Data: data}
	}
	st1, err := Open(ctx, Config{DBPath: dbPath, MigrationsFS: preFS, NowMs: func() int64 { return 1700000000000 }})
	if err != nil {
		t.Fatalf("open pre-0028 store: %v", err)
	}
	// Seed legacy rows with the 0027 column shape (raw SQL on the writer).
	seed := []string{
		`INSERT INTO organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, version, created_at_ms, updated_at_ms)
		 VALUES ('org_legacy1', 'legacy1', 'Legacy 1', 'ACTIVE', 'ANY_APPROVED', 0, 1, 1700000000000, 1700000000000)`,
		`INSERT INTO projects (id, org_id, slug, display_name, status, version, created_at_ms, updated_at_ms)
		 VALUES ('prj_legacy1', 'org_legacy1', 'legacy1', 'Legacy Proj', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
		`INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		 VALUES ('prc_tenant1', 'org_legacy1', 'HUMAN_LOCAL', 'tenant@example.com', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
		`INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		 VALUES ('prc_system1', NULL, 'HUMAN_LOCAL', 'root@example.com', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
		`INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		 VALUES ('rb_owner1', 'org_legacy1', 'prc_tenant1', 'ORG', 'org_legacy1', 'ORG_OWNER', 1, 1700000000000)`,
		`INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		 VALUES ('rb_oper1', NULL, 'prc_tenant1', 'INSTANCE', 'instance', 'OPERATOR', 1, 1700000000000)`,
	}
	for _, stmt := range seed {
		if _, err := st1.RawDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed legacy row: %v\n%s", err, stmt)
		}
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("close pre-0028 store: %v", err)
	}

	// Phase 2: reopen on the full embedded chain (0028..0030 upgrade).
	st2, err := Open(ctx, Config{DBPath: dbPath, NowMs: func() int64 { return 1700000001000 }})
	if err != nil {
		t.Fatalf("reopen upgraded store: %v", err)
	}
	defer func() { _ = st2.Close() }()

	org, err := st2.Tenancy().GetOrganization(ctx, "org_legacy1")
	if err != nil {
		t.Fatalf("get upgraded org: %v", err)
	}
	if want := port.WitnessOrgDigest("org_legacy1"); org.WitnessOrgDigest != want {
		t.Fatalf("org digest backfill: got %q want %q", org.WitnessOrgDigest, want)
	}
	prj, err := st2.Tenancy().GetProject(ctx, "org_legacy1", "prj_legacy1")
	if err != nil {
		t.Fatalf("get upgraded project: %v", err)
	}
	if want := port.WitnessProjectDigest("org_legacy1", "prj_legacy1"); prj.WitnessProjectDigest != want {
		t.Fatalf("project digest backfill: got %q want %q", prj.WitnessProjectDigest, want)
	}

	var scopeKind, orgKey string
	err = st2.RawDB().QueryRowContext(ctx, `SELECT scope_kind, org_key FROM principals WHERE id = 'prc_tenant1'`).Scan(&scopeKind, &orgKey)
	if err != nil || scopeKind != "TENANT" || orgKey != "org_legacy1" {
		t.Fatalf("tenant principal scope backfill: %q/%q err=%v", scopeKind, orgKey, err)
	}
	err = st2.RawDB().QueryRowContext(ctx, `SELECT scope_kind, org_key FROM principals WHERE id = 'prc_system1'`).Scan(&scopeKind, &orgKey)
	if err != nil || scopeKind != "SYSTEM" || orgKey != "__SYSTEM__" {
		t.Fatalf("system principal scope backfill: %q/%q err=%v", scopeKind, orgKey, err)
	}
	var bindingOrg sql.NullString
	err = st2.RawDB().QueryRowContext(ctx, `SELECT org_id FROM role_bindings WHERE id = 'rb_oper1'`).Scan(&bindingOrg)
	if err != nil || bindingOrg.Valid {
		t.Fatalf("legacy OPERATOR binding must keep org_id NULL: valid=%v err=%v", bindingOrg.Valid, err)
	}

	// Post-upgrade inserts through tenancy populate digests immediately.
	org2, err := st2.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{ID: "org_new1", Slug: "new1", DisplayName: "New 1"})
	if err != nil {
		t.Fatalf("create org post-upgrade: %v", err)
	}
	if org2.WitnessOrgDigest != port.WitnessOrgDigest("org_new1") {
		t.Fatalf("new org digest: got %q", org2.WitnessOrgDigest)
	}
	// Digest immutability (CTV-WIT-07 sqlite part).
	if _, err := st2.RawDB().ExecContext(ctx, `UPDATE organizations SET witness_org_digest = ? WHERE id = 'org_new1'`, port.WitnessOrgDigest("org_other")); err == nil || !strings.Contains(err.Error(), "witness_org_digest_immutable") {
		t.Fatalf("digest mutate must abort with immutability trigger, got %v", err)
	}
}

func TestTP0050CompositeScopeAndWitnessChainTriggers(t *testing.T) {
	t.Parallel()
	st := openTempStore(t, clock.NewFakeClock(time.UnixMilli(1700000000000)))
	ctx := context.Background()
	db := st.RawDB()
	now := time.Now().UTC().UnixMilli()

	if _, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{ID: "org_test1", Slug: "scope-test", DisplayName: "Scope Test"}); err != nil {
		t.Fatalf("create org: %v", err)
	}
	seedPrincipal := func(id string, orgID any, email string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'HUMAN_LOCAL', ?, 'ACTIVE', 1, ?, ?)`, id, orgID, email, now, now); err != nil {
			t.Fatalf("seed principal %s: %v", id, err)
		}
	}
	seedPrincipal("prc_sys_tok", nil, "sys-tok@example.com")
	seedPrincipal("prc_ten_tok", "org_test1", "ten-tok@example.com")

	// CTV-SEC-02 (SQLite): SYSTEM principal bound into a TENANT token fails
	// the composite FK; the matching tenant binding succeeds. The derivation
	// trigger rewrites scope columns from the principal, so the cross-scope
	// attempt is expressed via the derived tuple mismatch on org_key: a
	// TENANT token for the system principal derives SYSTEM/__SYSTEM__ with
	// org_id NULL, which the composite FK (principal_id, scope_kind, org_key)
	// still satisfies — therefore pin scope_kind explicitly wrong after
	// insert via a second row whose principal tuple cannot match.
	tokenCols := `(id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, expires_at_ms, created_at_ms, updated_at_ms)`
	goodToken := fmt.Sprintf(`INSERT INTO admin_api_tokens %s VALUES ('pat_good1', 'org_test1', 'org_test1', 'prc_ten_tok', 'TENANT', 'PAT', 'good', 'pat_tp_good1', '1234', X'0011223344556677889900112233445566778899001122334455667788990011', %d, %d, %d)`, tokenCols, now+3600000, now, now)
	if _, err := db.ExecContext(ctx, goodToken); err != nil {
		t.Fatalf("matching-scope token insert must succeed: %v", err)
	}
	badToken := fmt.Sprintf(`INSERT INTO admin_api_tokens %s VALUES ('pat_bad01', 'org_test1', 'org_test1', 'prc_sys_tok', 'TENANT', 'PAT', 'bad', 'pat_tp_bad01', '5678', X'ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100', %d, %d, %d)`, tokenCols, now+3600000, now, now)
	if _, err := db.ExecContext(ctx, badToken); err == nil {
		t.Fatal("cross-scope token insert must fail composite FK (CTV-SEC-02)")
	} else if !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("cross-scope token: want FK failure, got %v", err)
	}

	// Witness chain (CTV-WIT-10 sqlite part): seq 2 before genesis aborts;
	// a valid genesis row is accepted (Mode A trigger surface).
	sigB64 := base64.StdEncoding.EncodeToString(make([]byte, 64))
	zeros64 := strings.Repeat("0", 64)
	entrySHA := strings.Repeat("a", 64)
	genesis := `INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, ed25519_key_id, ed25519_sig_b64, state)
		VALUES (2, 'wit_inst_test_1', ?, ?, ?, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', 'SYSTEM', 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')`
	if _, err := db.ExecContext(ctx, genesis, zeros64, entrySHA, now, sigB64); err == nil {
		t.Fatal("witness seq=2 before genesis must abort (sequence gap)")
	}
	genesis1 := `INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, ed25519_key_id, ed25519_sig_b64, state)
		VALUES (1, 'wit_inst_test_1', ?, ?, ?, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', 'SYSTEM', 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')`
	if _, err := db.ExecContext(ctx, genesis1, zeros64, entrySHA, now, sigB64); err != nil {
		t.Fatalf("valid genesis witness row must be accepted: %v", err)
	}
	// Non-HMAC org digest rejected by CHECK (CTV-SEC-08 sqlite part).
	badDigest := `INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, ed25519_key_id, ed25519_sig_b64, state)
		VALUES (2, 'wit_inst_test_1', ?, ?, ?, 'MASTER_KEK_RETIRED', 'org_test1', 'SYSTEM', 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')`
	if _, err := db.ExecContext(ctx, badDigest, entrySHA, strings.Repeat("b", 64), now, sigB64); err == nil {
		t.Fatal("non-HMAC org_id_digest must be rejected (CTV-SEC-08)")
	}
}

func TestTP0050ReaderWriterSplit(t *testing.T) {
	t.Parallel()
	st := openTempStore(t, clock.NewFakeClock(time.UnixMilli(1700000000000)))
	ctx := context.Background()

	var queryOnly int
	if err := st.ReaderDB().QueryRowContext(ctx, `PRAGMA query_only`).Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("reader pool must be query_only=1, got %d err=%v", queryOnly, err)
	}
	if _, err := st.ReaderDB().ExecContext(ctx, `INSERT INTO organizations (id, slug, display_name, created_at_ms, updated_at_ms) VALUES ('org_ro', 'ro', 'RO', 1, 1)`); err == nil {
		t.Fatal("write via query_only reader pool must fail")
	}
	// Writer commits are immediately visible to reader-pool tenancy reads.
	if _, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{ID: "org_rw1", Slug: "rw1", DisplayName: "RW"}); err != nil {
		t.Fatalf("create via writer tx: %v", err)
	}
	org, err := st.Tenancy().GetOrganization(ctx, "org_rw1")
	if err != nil {
		t.Fatalf("reader-pool read after writer commit: %v", err)
	}
	if org.WitnessOrgDigest != port.WitnessOrgDigest("org_rw1") {
		t.Fatalf("reader read digest mismatch: %q", org.WitnessOrgDigest)
	}
}

func TestWriteBatcherGroupCommitSaturationAndFailure(t *testing.T) {
	t.Parallel()
	st := openTempStore(t, clock.NewFakeClock(time.UnixMilli(1700000000000)))
	ctx := context.Background()
	db := st.RawDB()
	if _, err := db.ExecContext(ctx, `CREATE TABLE batch_items (id TEXT PRIMARY KEY, val INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create batch table: %v", err)
	}

	batcher, err := NewWriteBatcher(db, `INSERT INTO batch_items (id, val) VALUES (?, ?)`, 2, BatcherConfig{Capacity: 64, FlushInterval: 5 * time.Millisecond, MaxBatch: 4})
	if err != nil {
		t.Fatalf("NewWriteBatcher: %v", err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- batcher.Submit(ctx, fmt.Sprintf("item_%02d", i), i)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("batch submit: %v", err)
		}
	}
	if err := batcher.Close(); err != nil {
		t.Fatalf("batcher close: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM batch_items`).Scan(&count); err != nil || count != 40 {
		t.Fatalf("group-committed rows: count=%d err=%v", count, err)
	}
	if err := batcher.Submit(ctx, "late", 1); !errors.Is(err, ErrBatcherClosed) {
		t.Fatalf("submit after close: want ErrBatcherClosed, got %v", err)
	}

	// Saturation: tiny queue + slow flush sheds with ErrBatchSaturated.
	slow, err := NewWriteBatcher(db, `INSERT INTO batch_items (id, val) VALUES (?, ?)`, 2, BatcherConfig{Capacity: 2, FlushInterval: time.Hour, MaxBatch: 100})
	if err != nil {
		t.Fatalf("NewWriteBatcher slow: %v", err)
	}
	acked := make(chan error, 2)
	go func() { acked <- slow.Submit(ctx, "slow_1", 1) }()
	go func() { acked <- slow.Submit(ctx, "slow_2", 2) }()
	// Deterministic saturation: wait until both submissions hold slots
	// (internal test access), then a synchronous overflow must shed.
	deadline := time.Now().Add(5 * time.Second)
	for len(slow.slots) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(slow.slots) != 2 {
		t.Fatalf("slow submissions did not occupy both slots: %d", len(slow.slots))
	}
	if err := slow.Submit(ctx, "overflow", 3); !errors.Is(err, ErrBatchSaturated) {
		t.Fatalf("overflow submit: want ErrBatchSaturated, got %v", err)
	}
	if err := slow.Close(); err != nil {
		t.Fatalf("slow batcher close: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := <-acked; err != nil {
			t.Fatalf("drained submission ack: %v", err)
		}
	}

	// Failure propagation: a UNIQUE conflict fails the whole batch and
	// leaves no partial rows (durability-before-release).
	failer, err := NewWriteBatcher(db, `INSERT INTO batch_items (id, val) VALUES (?, ?)`, 2, BatcherConfig{FlushInterval: 5 * time.Millisecond, MaxBatch: 2})
	if err != nil {
		t.Fatalf("NewWriteBatcher failer: %v", err)
	}
	defer func() { _ = failer.Close() }()
	batchErrs := make(chan error, 2)
	var fwg sync.WaitGroup
	for _, id := range []string{"item_00", "dup_new"} {
		fwg.Add(1)
		go func(id string) {
			defer fwg.Done()
			batchErrs <- failer.Submit(ctx, id, 99)
		}(id)
	}
	fwg.Wait()
	close(batchErrs)
	for err := range batchErrs {
		if err == nil {
			t.Fatal("conflicting batch submission must receive the batch error")
		}
	}
	var dupCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM batch_items WHERE id = 'dup_new'`).Scan(&dupCount); err != nil || dupCount != 0 {
		t.Fatalf("failed batch must not partially commit: dup_new count=%d err=%v", dupCount, err)
	}
}
