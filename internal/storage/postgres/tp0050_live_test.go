// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	postgresmigrations "github.com/nguywnben/tanpopo/db/migrations/postgres"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
)

// Live TP-IMP-0050 verification (Steps 1-3): requires a superuser admin DSN
// in TANPOPO_TEST_PG_ADMIN_DSN (CI Stage 2 provides one; local runs can use
// a throwaway postgres:16 container). Each test provisions its own database
// and drops it afterwards. Role passwords are set via BootstrapPostgresRoles
// on the admin database first (roles are cluster-global).
const tp0050TestPassword = "tp0050_test_pw"

func tp0050AdminDSN(t *testing.T) (string, bool) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_ADMIN_DSN"))
	if dsn == "" {
		if os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatalf("TANPOPO_TEST_PG_ADMIN_DSN is required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		return "", false
	}
	return dsn, true
}

func tp0050RoleDSN(t *testing.T, adminDSN, dbName, user string) string {
	t.Helper()
	u, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("parse admin DSN: %v", err)
	}
	u.User = url.UserPassword(user, tp0050TestPassword)
	u.Path = "/" + dbName
	return u.String()
}

func tp0050Passwords() map[port.PoolRole]string {
	return map[port.PoolRole]string{
		port.PoolRoleMigrator:      tp0050TestPassword,
		port.PoolRoleDataPlane:     tp0050TestPassword,
		port.PoolRoleControlTenant: tp0050TestPassword,
		port.PoolRoleControlOps:    tp0050TestPassword,
	}
}

// tp0050FreshDB creates a uniquely named database owned by owner and
// registers its DROP. Returns the database name.
func tp0050FreshDB(t *testing.T, adminDB *sql.DB, owner string) string {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("tp0050_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, name, owner)); err != nil {
		t.Fatalf("create test database %s: %v", name, err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, name))
	})
	return name
}

// tp0050BootstrapDSN returns an admin DSN pointed at a dedicated scratch
// database for BootstrapPostgresRoles. Roles and passwords are
// cluster-global, but the bootstrap's per-database statements (schema
// ownership transfer to tanpopo_migrator, REVOKEs) must not run against
// the shared tanpopo_test database: Stage 2 line-2 packages run app-role
// migrations there afterwards and hit 42501 on 0008's schema REVOKE once
// the runner no longer owns SCHEMA tanpopo (CI red on 9d11e182).
func tp0050BootstrapDSN(t *testing.T, adminDB *sql.DB, adminDSN string) string {
	t.Helper()
	u, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("parse admin DSN: %v", err)
	}
	owner := "postgres"
	if u.User != nil && u.User.Username() != "" {
		owner = u.User.Username()
	}
	scratch := tp0050FreshDB(t, adminDB, owner)
	u.Path = "/" + scratch
	return u.String()
}

func tp0050AdminDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type tp0050Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// tp0050ExecErr runs sql and returns its error (checked by callers).
func tp0050ExecErr(ctx context.Context, db tp0050Execer, sqlText string, args ...any) error {
	_, err := db.ExecContext(ctx, sqlText, args...)
	return err
}

func mustContain(t *testing.T, err error, substr, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error containing %q, got success", what, substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("%s: error %q does not contain %q", what, err.Error(), substr)
	}
}

func TestTP0050LiveBootstrapPoolsDefinersAndRLS(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()

	adminDB := tp0050AdminDB(t, adminDSN)
	bootstrapDSN := tp0050BootstrapDSN(t, adminDB, adminDSN)

	// Superuser bootstrap is idempotent and sets pool passwords.
	if err := postgres.BootstrapPostgresRoles(ctx, postgres.PostgresRolesConfig{AdminDSN: bootstrapDSN, Passwords: tp0050Passwords()}); err != nil {
		t.Fatalf("BootstrapPostgresRoles: %v", err)
	}
	if err := postgres.BootstrapPostgresRoles(ctx, postgres.PostgresRolesConfig{AdminDSN: bootstrapDSN, Passwords: tp0050Passwords()}); err != nil {
		t.Fatalf("BootstrapPostgresRoles re-run (idempotency): %v", err)
	}
	dbName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")

	migratorDSN := tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("OpenMigratorStore (fresh chain as migrator): %v", err)
	}
	defer func() { _ = migrator.Close() }()

	// Fresh-install shape: everything in SCHEMA tanpopo, nothing in public.
	var tanpopoTables, publicTables int
	if err := migrator.DB().QueryRowContext(ctx, `SELECT (SELECT count(*) FROM pg_tables WHERE schemaname='tanpopo'), (SELECT count(*) FROM pg_tables WHERE schemaname='public')`).Scan(&tanpopoTables, &publicTables); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if tanpopoTables < 80 || publicTables != 0 {
		t.Fatalf("fresh schema shape: tanpopo=%d public=%d, want >=80/0", tanpopoTables, publicTables)
	}

	// Seed tenant + system principals and a KEK-bound DEK as superuser
	// (runtime keeps RC9 policies for existing tables until TP-IMP-0051
	// adopts target policies; the migrator has no maintenance policy on
	// organizations yet, so the CTV-SEC-04 unfenced-invisibility half is
	// asserted via the migrator read below instead).
	seed := func(t *testing.T, superDB *sql.DB) {
		t.Helper()
		conn, err := superDB.Conn(ctx)
		if err != nil {
			t.Fatalf("seed conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, `SET search_path = tanpopo, pg_catalog`); err != nil {
			t.Fatalf("seed search_path: %v", err)
		}
		stmts := []string{
			fmt.Sprintf(`INSERT INTO organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, witness_org_digest, version, created_at_ms, updated_at_ms)
			 VALUES ('org_test1', 'tp0050', 'TP0050', 'ACTIVE', 'ANY_APPROVED', false, '%s', 1, 1700000000000, 1700000000000)`, port.WitnessOrgDigest("org_test1")),
			fmt.Sprintf(`INSERT INTO projects (id, org_id, slug, display_name, status, enforced_region, witness_project_digest, version, created_at_ms, updated_at_ms)
			 VALUES ('prj_test1', 'org_test1', 'tp0050', 'TP0050 Proj', 'ACTIVE', NULL, '%s', 1, 1700000000000, 1700000000000)`, port.WitnessProjectDigest("org_test1", "prj_test1")),
			`INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
			 VALUES ('prc_tenant1', 'org_test1', 'HUMAN_LOCAL', 'tenant@example.com', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
			`INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
			 VALUES ('prc_system1', NULL, 'HUMAN_LOCAL', 'root@example.com', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
			`INSERT INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, dek_version, key_generation, created_at_ms, rotated_at_ms)
			 VALUES ('org_test1', 'kek_v1', '\x0011', '\x2233', 1, 1, 1700000000000, 1700000000000)`,
			`INSERT INTO emergency_kill_switches (id, org_id, level, target_id, active, abort_active_streams, reason, triggered_by_principal_id, triggered_at_ms)
			 VALUES ('ksw_tp0050test1', NULL, 'PROJECT_OR_ORG_FREEZE', 'org_test1', TRUE, TRUE, 'tp0050 verification seed', 'prc_system1', 1700000000000)`,
		}
		for _, stmt := range stmts {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("seed %s: %v", stmt[:40], err)
			}
		}
	}
	superDB := tp0050AdminDB(t, func() string {
		u, _ := url.Parse(adminDSN)
		u.Path = "/" + dbName
		return u.String()
	}())
	seed(t, superDB)

	// CTV-SEC-04: migrator without the fence sees zero tenant rows.
	var visible int
	if err := migrator.DB().QueryRowContext(ctx, `SELECT count(*) FROM organizations`).Scan(&visible); err != nil {
		t.Fatalf("migrator unfenced read: %v", err)
	}
	if visible != 0 {
		t.Fatalf("CTV-SEC-04: unfenced migrator sees %d orgs, want 0", visible)
	}

	pools, err := postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlTenantDSN: tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlOpsDSN:    tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
		NowMs:            func() int64 { return time.Now().UTC().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("OpenPools: %v", err)
	}
	// Registered BEFORE poolDB checkouts below so LIFO cleanup returns the
	// checked-out connections first; a deferred pool Close would deadlock.
	t.Cleanup(func() { _ = pools.Close() })

	// Wrong-role DSN fails closed.
	_, err = postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlTenantDSN: tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlOpsDSN:    tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
	})
	if !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("OpenPools wrong-role: want ErrWrongPoolRole, got %v", err)
	}

	// Tenant-slot wrong role fails after the data-plane pool opened
	// (partial-open cleanup closes it) and still fails closed.
	_, err = postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlTenantDSN: tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlOpsDSN:    tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
	})
	if !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("OpenPools tenant wrong-role: want ErrWrongPoolRole, got %v", err)
	}

	// Migrator store with a serving-pool DSN fails role verification.
	if _, err := postgres.OpenMigratorStore(ctx, postgres.Options{
		DSN:                      tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		SkipMigrate:              true,
		PartitionLookaheadMonths: -1,
		PartitionRefreshInterval: -1,
	}); !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("OpenMigratorStore wrong-role: want ErrWrongPoolRole, got %v", err)
	}

	poolDB := func(t *testing.T, st *postgres.Store) *sql.Conn {
		t.Helper()
		c, err := st.DB().Conn(ctx)
		if err != nil {
			t.Fatalf("pool conn: %v", err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	dp := poolDB(t, pools.DataPlane)
	tenant := poolDB(t, pools.ControlTenant)
	ops := poolDB(t, pools.ControlOps)

	// SA High: migrator-run definers are migrator-owned (NOBYPASSRLS) behind
	// the maintenance fence, so the ops killswitch read sees nothing until
	// superuser owner convergence transfers them to tanpopo_definer.
	var ksCount int
	if err := ops.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.tanpopo_list_active_global_killswitches()`).Scan(&ksCount); err != nil {
		t.Fatalf("pre-convergence killswitch read: %v", err)
	}
	if ksCount != 0 {
		t.Fatalf("pre-convergence: ops killswitch read = %d, want 0 (migrator-owned definer behind fence)", ksCount)
	}
	if err := postgres.ConvergeDefinerOwnership(ctx, superDB); err != nil {
		t.Fatalf("ConvergeDefinerOwnership: %v", err)
	}
	var owned int
	if err := superDB.QueryRowContext(ctx, `
		SELECT count(*) FROM pg_catalog.pg_proc p
		JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
		JOIN pg_catalog.pg_roles r ON r.oid = p.proowner
		WHERE n.nspname = 'tanpopo' AND r.rolname = 'tanpopo_definer'`).Scan(&owned); err != nil {
		t.Fatalf("count definer-owned functions: %v", err)
	}
	if owned < 16 {
		t.Fatalf("definer-owned functions after convergence: %d, want >=16", owned)
	}
	if err := ops.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.tanpopo_list_active_global_killswitches()`).Scan(&ksCount); err != nil {
		t.Fatalf("post-convergence killswitch read: %v", err)
	}
	if ksCount < 1 {
		t.Fatalf("post-convergence: ops killswitch read = %d, want >=1 (definer BYPASSRLS)", ksCount)
	}

	// SA Medium: a serving role drifted to CREATEROLE fails CheckPoolRole.
	if _, err := adminDB.ExecContext(ctx, `ALTER ROLE tanpopo_dp_app CREATEROLE`); err != nil {
		t.Fatalf("drift dp_app to CREATEROLE: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), `ALTER ROLE tanpopo_dp_app NOCREATEROLE`)
	})
	if err := postgres.CheckPoolRole(ctx, pools.DataPlane.DB(), port.PoolRoleDataPlane); !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("CREATEROLE drift: want ErrWrongPoolRole, got %v", err)
	}
	if _, err := adminDB.ExecContext(ctx, `ALTER ROLE tanpopo_dp_app NOCREATEROLE`); err != nil {
		t.Fatalf("restore dp_app NOCREATEROLE: %v", err)
	}

	// Remaining CheckPoolRole matrix drifts (each restored inline + cleanup).
	roleDrifts := []struct{ alter, restore, what string }{
		{`ALTER ROLE tanpopo_dp_app INHERIT`, `ALTER ROLE tanpopo_dp_app NOINHERIT`, "INHERIT drift"},
		{`ALTER ROLE tanpopo_dp_app BYPASSRLS`, `ALTER ROLE tanpopo_dp_app NOBYPASSRLS`, "BYPASSRLS drift"},
		{`ALTER ROLE tanpopo_dp_app SUPERUSER`, `ALTER ROLE tanpopo_dp_app NOSUPERUSER`, "SUPERUSER drift"},
		{`GRANT tanpopo_definer TO tanpopo_dp_app`, `REVOKE tanpopo_definer FROM tanpopo_dp_app`, "definer membership drift"},
	}
	for _, d := range roleDrifts {
		if _, err := adminDB.ExecContext(ctx, d.alter); err != nil {
			t.Fatalf("%s alter: %v", d.what, err)
		}
		restore := d.restore
		t.Cleanup(func() { _, _ = adminDB.ExecContext(context.Background(), restore) })
		if err := postgres.CheckPoolRole(ctx, pools.DataPlane.DB(), port.PoolRoleDataPlane); !errors.Is(err, port.ErrWrongPoolRole) {
			t.Fatalf("%s: want ErrWrongPoolRole, got %v", d.what, err)
		}
		if _, err := adminDB.ExecContext(ctx, d.restore); err != nil {
			t.Fatalf("%s restore: %v", d.what, err)
		}
	}

	// CTV-RLS-01: SET ROLE tanpopo_definer denied from every login pool.
	for name, c := range map[string]*sql.Conn{"dp": dp, "tenant": tenant, "ops": ops} {
		mustContain(t, tp0050ExecErr(ctx, c, `SET ROLE tanpopo_definer`), "permission denied", "CTV-RLS-01 "+name)
	}
	// CTV-RLS-02: spoofed operator GUC does not unlock the ops counter.
	if _, err := tenant.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'true', false)`); err != nil {
		t.Fatalf("spoof GUC: %v", err)
	}
	mustContain(t, func() error {
		var n int
		return tenant.QueryRowContext(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents('kek_v1')`).Scan(&n)
	}(), "permission denied", "CTV-RLS-02")
	// CTV-RLS-03: data-plane pool cannot invoke the operator counter.
	mustContain(t, func() error {
		var n int
		return dp.QueryRowContext(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents('kek_v1')`).Scan(&n)
	}(), "permission denied", "CTV-RLS-03")
	// CTV-RLS-04: ops counter rejects tenant-scoped transactions in-function.
	if _, err := ops.ExecContext(ctx, `SELECT set_config('app.current_org_id', 'org_test1', false)`); err != nil {
		t.Fatalf("ops org GUC: %v", err)
	}
	mustContain(t, func() error {
		var n int
		return ops.QueryRowContext(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents('kek_v1')`).Scan(&n)
	}(), "tenant_scoped_tx_forbidden_for_operator_counter", "CTV-RLS-04")
	if _, err := ops.ExecContext(ctx, `SELECT set_config('app.current_org_id', '', false)`); err != nil {
		t.Fatalf("ops clear GUC: %v", err)
	}
	// CTV-RLS-07: backup_verification_runs landed in TP-IMP-0051 Step 8, so
	// the authorized ops EXECUTE now completes through the definer (the
	// former deferred-table error subcase is retired here; exact dependent
	// counting incl. backup rows is pinned by TP-IMP-0051 live tests).
	{
		var n int
		if err := ops.QueryRowContext(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents('kek_v1')`).Scan(&n); err != nil {
			t.Fatalf("CTV-RLS-07: ops EXECUTE must succeed post-TP-IMP-0051: %v", err)
		}
		if n < 1 {
			t.Fatalf("CTV-RLS-07: dependent count = %d, want >= 1 (seeded org key)", n)
		}
	}
	// CTV-RLS-05: TEMP table hijack blocked (REVOKE TEMP).
	mustContain(t, tp0050ExecErr(ctx, dp, `CREATE TEMP TABLE org_encryption_keys (id int)`), "permission denied", "CTV-RLS-05")
	// CTV-RLS-06: CREATE in public blocked.
	mustContain(t, tp0050ExecErr(ctx, dp, `CREATE TABLE public.hijack_tp0050 (id int)`), "permission denied", "CTV-RLS-06")
	// CTV-SEC-01: ops pool has no grant on TENANT tables; ORG_ROOT rows are
	// invisible without the system-principal fence.
	mustContain(t, func() error {
		var n int
		return ops.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.projects`).Scan(&n)
	}(), "permission denied", "CTV-SEC-01 projects")
	var opsOrgs int
	if err := ops.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.organizations`).Scan(&opsOrgs); err != nil {
		t.Fatalf("CTV-SEC-01 organizations read: %v", err)
	}
	if opsOrgs != 0 {
		t.Fatalf("CTV-SEC-01: ops sees %d orgs unfenced, want 0", opsOrgs)
	}
	// CTV-SEC-07: tenant pool holds no writes on non-RLS global tables.
	mustContain(t, tp0050ExecErr(ctx, tenant, `INSERT INTO tanpopo.extension_packages (id) VALUES ('pkg_tp0050')`), "permission denied", "CTV-SEC-07")
	// CTV-SEC-08: zero direct runtime witness writes on every pool.
	for name, c := range map[string]*sql.Conn{"dp": dp, "tenant": tenant, "ops": ops} {
		mustContain(t, tp0050ExecErr(ctx, c, `INSERT INTO tanpopo.tombstone_witness_entries (witness_seq) VALUES (99)`), "permission denied", "CTV-SEC-08 "+name)
	}
	// CTV-WIT-13 (runtime grants): db clock helper is definer/migrator-only.
	mustContain(t, func() error { var n int64; return dp.QueryRowContext(ctx, `SELECT tanpopo.db_unix_now_ms()`).Scan(&n) }(), "permission denied", "CTV-WIT-13 clock grant")

	// CTV-SEC-02 (PG): cross-scope token binding fails the composite FK;
	// the matching tenant binding succeeds (superuser conn, fresh DB).
	now := time.Now().UTC().UnixMilli()
	tokenSQL := `INSERT INTO tanpopo.admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES ($1, 'org_test1', 'org_test1', $2, 'TENANT', 'PAT', 't', $3, '1234', $4, $5, $5, $5)`
	sha := make([]byte, 32)
	if err := tp0050ExecErr(ctx, superDB, tokenSQL, "pat_good_pg", "prc_tenant1", "pat_tp_goodpg", sha, now+3600000); err != nil {
		t.Fatalf("CTV-SEC-02 matching token must succeed: %v", err)
	}
	sha2 := make([]byte, 32)
	sha2[0] = 0xff
	mustContain(t, tp0050ExecErr(ctx, superDB, tokenSQL, "pat_bad_pg", "prc_system1", "pat_tp_badpg", sha2, now+3600000), "foreign key", "CTV-SEC-02 cross-scope")

	// CTV-SEC-08 (PG digest CHECK): non-HMAC org_id_digest rejected 23514.
	sigB64 := base64.StdEncoding.EncodeToString(make([]byte, 64))
	mustContain(t, tp0050ExecErr(ctx, superDB,
		`INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, ed25519_key_id, ed25519_sig_b64, state)
		 VALUES (1, 'wit_tp0050', $1, $2, $3, 'WITNESS_GENESIS_ANCHOR', 'org_test1', 'SYSTEM', 'wit_v1', $4, 'PREPARED_PENDING_WITNESS')`,
		strings.Repeat("0", 64), strings.Repeat("a", 64), now, sigB64), "check", "CTV-SEC-08 digest check")

	// CTV-WIT-10 (PG crypto): in-DB RFC 8032 verification, valid/invalid/malleable.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	msg := []byte(`{"t":"tp0050"}`)
	sig := ed25519.Sign(priv, msg)
	verify := func(pubkey, message, signature []byte) bool {
		var ok bool
		if err := superDB.QueryRowContext(ctx, `SELECT tanpopo.ed25519_verify_rfc8032($1, $2, $3)`, pubkey, message, signature).Scan(&ok); err != nil {
			t.Fatalf("ed25519_verify_rfc8032: %v", err)
		}
		return ok
	}
	if !verify(pub, msg, sig) {
		t.Fatal("CTV-WIT-10: valid signature rejected")
	}
	flipped := append([]byte(nil), sig...)
	flipped[len(flipped)-1] ^= 1
	if verify(pub, msg, flipped) {
		t.Fatal("CTV-WIT-10: bit-flipped signature accepted")
	}
	// Malleable S+L encoding must be rejected (strict S < L).
	groupOrder, _ := new(big.Int).SetString("1000000000000000000000000000000014def9dea2f79cd65812631a5cf5d3ed", 16)
	sBytes := append([]byte(nil), sig[32:]...)
	sVal := new(big.Int).SetBytes(reverseBytes(sBytes))
	sPlus := new(big.Int).Add(sVal, groupOrder)
	malleable := append([]byte(nil), sig[:32]...)
	malleable = append(malleable, padLE(sPlus.Bytes(), 32)...)
	if verify(pub, msg, malleable) {
		t.Fatal("CTV-WIT-10: malleable S+L signature accepted")
	}
	// Runtime pools hold zero EXECUTE on the private verifier.
	mustContain(t, func() error {
		var ok bool
		return dp.QueryRowContext(ctx, `SELECT tanpopo.ed25519_verify_rfc8032($1, $2, $3)`, pub, msg, sig).Scan(&ok)
	}(), "permission denied", "CTV-WIT-13 verifier grant")

	// CTV-WIT-13 (proconfig): all 16 definers carry kernel timeouts.
	definers := []string{
		"tanpopo_count_kek_dependents", "tanpopo_lookup_login_candidates", "tanpopo_lookup_enrollment_org",
		"tanpopo_list_active_global_killswitches", "tanpopo_count_extension_dependents", "tanpopo_count_adapter_or_model_dependents",
		"tanpopo_claim_pending_outbox_orgs", "tanpopo_list_expired_rotation_orgs", "tanpopo_list_changelog_org_deltas",
		"tanpopo_resolve_admin_session", "tanpopo_resolve_oauth_state", "tanpopo_resolve_wif_policy",
		"tanpopo_resolve_saml_idp", "tanpopo_stage_tenant_tombstone_witness", "tanpopo_stage_system_tombstone_witness",
		"tanpopo_finalize_tombstone_witness_sync",
	}
	for _, name := range definers {
		var joined string
		if err := superDB.QueryRowContext(ctx,
			`SELECT array_to_string(COALESCE(p.proconfig, ARRAY[]::text[]), ';') FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'tanpopo' AND p.proname = $1 LIMIT 1`, name).Scan(&joined); err != nil {
			t.Fatalf("definer %s proconfig: %v", name, err)
		}
		if !strings.Contains(joined, "lock_timeout=2000ms") || !strings.Contains(joined, "statement_timeout=5000ms") {
			t.Fatalf("definer %s missing kernel timeouts: %s", name, joined)
		}
	}

	// Witness clock sanity via superuser (definer-owned helper).
	before := time.Now().UTC().UnixMilli()
	var dbNow int64
	if err := superDB.QueryRowContext(ctx, `SELECT tanpopo.db_unix_now_ms()`).Scan(&dbNow); err != nil {
		t.Fatalf("db_unix_now_ms: %v", err)
	}
	if dbNow < before-5000 || dbNow > time.Now().UTC().UnixMilli()+5000 {
		t.Fatalf("db_unix_now_ms out of band: %d (before %d)", dbNow, before)
	}

	// Tenancy digest population through the tenant pool + immutability.
	created, err := pools.ControlTenant.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{ID: "org_pool1", Slug: "pool1", DisplayName: "Pool 1"})
	if err != nil {
		t.Fatalf("tenant-pool CreateOrganization: %v", err)
	}
	if created.WitnessOrgDigest != port.WitnessOrgDigest("org_pool1") {
		t.Fatalf("pool-created org digest: got %q", created.WitnessOrgDigest)
	}
	mustContain(t, tp0050ExecErr(ctx, superDB, `UPDATE tanpopo.organizations SET witness_org_digest = $1 WHERE id = 'org_pool1'`, port.WitnessOrgDigest("org_evil")),
		"immutable", "witness digest immutability")

	// SA High-2: post-0009 role_bindings writes through the tenant pool must
	// derive scope from the principal (trigger body qualifies
	// tanpopo.principals under its pinned search_path) instead of erroring
	// with relation "principals" does not exist. Caller-supplied org is
	// overwritten by derivation for tenant-scope bindings.
	if _, err := tenant.ExecContext(ctx, `SELECT set_config('app.current_org_id', 'org_test1', false)`); err != nil {
		t.Fatalf("tenant org GUC for binding insert: %v", err)
	}
	if _, err := tenant.ExecContext(ctx,
		`INSERT INTO tanpopo.role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		 VALUES ('rb_pool_tenant1', 'org_bogus', 'prc_tenant1', 'ORG', 'org_test1', 'ORG_OWNER', 1, $1)`, now); err != nil {
		t.Fatalf("post-upgrade tenant-pool role_bindings insert (derivation trigger): %v", err)
	}
	var derivedOrg, derivedKind, derivedKey string
	if err := superDB.QueryRowContext(ctx,
		`SELECT org_id, scope_kind, org_key FROM tanpopo.role_bindings WHERE id = 'rb_pool_tenant1'`).Scan(&derivedOrg, &derivedKind, &derivedKey); err != nil {
		t.Fatalf("read derived binding: %v", err)
	}
	if derivedOrg != "org_test1" || derivedKind != "TENANT" || derivedKey != "org_test1" {
		t.Fatalf("derived binding scope: org=%q kind=%q key=%q, want org_test1/TENANT/org_test1", derivedOrg, derivedKind, derivedKey)
	}
	// Cross-scope FK negative: the derivation trigger fires only on
	// principal_id changes, so an org_key rewrite that points the binding
	// outside its principal's scope tuple fails the composite FK.
	mustContain(t, tp0050ExecErr(ctx, superDB,
		`UPDATE tanpopo.role_bindings SET org_key = 'org_other' WHERE id = 'rb_pool_tenant1'`),
		"foreign key", "cross-scope org_key rewrite")
	// Missing-principal negative: composite FK rejects the derived row.
	mustContain(t, tp0050ExecErr(ctx, superDB,
		`INSERT INTO tanpopo.role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		 VALUES ('rb_pool_missing1', 'org_test1', 'prc_missing1', 'ORG', 'org_test1', 'ORG_OWNER', 1, $1)`, now),
		"foreign key", "binding with missing principal")

	// Legacy raw-SQL inserters that omit witness digests get the canonical
	// in-kernel derivation (0010 BEFORE INSERT triggers) instead of a
	// NOT NULL violation — Stage 2 line-2 seed compatibility (CI red on
	// 9d11e182: audit CT30 seed projects insert).
	if _, err := superDB.ExecContext(ctx,
		`INSERT INTO tanpopo.projects (id, org_id, slug, display_name, status, enforced_region, version, created_at_ms, updated_at_ms)
		 VALUES ('prj_rawdigest1', 'org_test1', 'rawdigest', 'Raw Digest', 'ACTIVE', NULL, 1, $1, $1)`, now); err != nil {
		t.Fatalf("raw project insert without digest (derivation trigger): %v", err)
	}
	var derivedDigest string
	if err := superDB.QueryRowContext(ctx, `SELECT witness_project_digest FROM tanpopo.projects WHERE id = 'prj_rawdigest1'`).Scan(&derivedDigest); err != nil {
		t.Fatalf("read derived project digest: %v", err)
	}
	if want := port.WitnessProjectDigest("org_test1", "prj_rawdigest1"); derivedDigest != want {
		t.Fatalf("derived project digest = %q, want canonical %q", derivedDigest, want)
	}

	// SA delta Medium spoof-negative: the operator principal-read policy
	// is scoped TO ops/migrator/legacy roles, so a cp_tenant session that
	// spoofs is_instance_operator=true still sees only its own org's
	// principals (org-only tenant_isolation), and nothing with no org GUC.
	if _, err := tenant.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'true', false), set_config('app.current_org_id', 'org_test1', false)`); err != nil {
		t.Fatalf("spoof operator GUCs: %v", err)
	}
	var spoofVisible int
	if err := tenant.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.principals`).Scan(&spoofVisible); err != nil {
		t.Fatalf("spoofed principals read: %v", err)
	}
	if spoofVisible != 1 {
		t.Fatalf("cp_tenant spoof: %d principals visible, want 1 (org_test1 only)", spoofVisible)
	}
	if _, err := tenant.ExecContext(ctx, `SELECT set_config('app.current_org_id', '', false)`); err != nil {
		t.Fatalf("clear org GUC: %v", err)
	}
	if err := tenant.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.principals`).Scan(&spoofVisible); err != nil {
		t.Fatalf("spoofed principals read (no org): %v", err)
	}
	if spoofVisible != 0 {
		t.Fatalf("cp_tenant spoof without org GUC: %d principals visible, want 0", spoofVisible)
	}
	if _, err := tenant.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'false', false), set_config('app.current_org_id', 'org_test1', false)`); err != nil {
		t.Fatalf("restore tenant GUCs: %v", err)
	}
	// Data-plane pool holds no principals grants at all.
	mustContain(t, func() error {
		var n int
		return dp.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.principals`).Scan(&n)
	}(), "permission denied", "dp principals read")

	// Coverage-gate branches: dirty ledger and checksum tamper both fail
	// the migrator open closed (restored inline afterwards).
	var maxVer int64
	var origChecksum string
	if err := superDB.QueryRowContext(ctx, `SELECT max(version) FROM tanpopo.schema_migrations`).Scan(&maxVer); err != nil {
		t.Fatalf("read max migration version: %v", err)
	}
	if err := superDB.QueryRowContext(ctx, `SELECT checksum_sha256 FROM tanpopo.schema_migrations WHERE version = $1`, maxVer).Scan(&origChecksum); err != nil {
		t.Fatalf("read orig checksum: %v", err)
	}
	if _, err := superDB.ExecContext(ctx, `UPDATE tanpopo.schema_migrations SET dirty = TRUE WHERE version = $1`, maxVer); err != nil {
		t.Fatalf("set dirty: %v", err)
	}
	if _, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1}); !errors.Is(err, port.ErrDirtyMigration) {
		t.Fatalf("dirty ledger open: want ErrDirtyMigration, got %v", err)
	}
	if _, err := superDB.ExecContext(ctx, `UPDATE tanpopo.schema_migrations SET dirty = FALSE WHERE version = $1`, maxVer); err != nil {
		t.Fatalf("clear dirty: %v", err)
	}
	if _, err := superDB.ExecContext(ctx, `UPDATE tanpopo.schema_migrations SET checksum_sha256 = $1 WHERE version = $2`, strings.Repeat("0", 64), maxVer); err != nil {
		t.Fatalf("tamper checksum: %v", err)
	}
	mustContain(t, func() error {
		_, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
		return err
	}(), "checksum", "tampered checksum open")
	if _, err := superDB.ExecContext(ctx, `UPDATE tanpopo.schema_migrations SET checksum_sha256 = $1 WHERE version = $2`, origChecksum, maxVer); err != nil {
		t.Fatalf("restore checksum: %v", err)
	}

	// Owner-convergence failure branches: empty schema (0 of 16) and a
	// partial definer set via full bootstrap both fail closed.
	scratchDBName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")
	scratchAdminDSN := func() string {
		u, _ := url.Parse(adminDSN)
		u.Path = "/" + scratchDBName
		return u.String()
	}()
	scratchSuper := tp0050AdminDB(t, scratchAdminDSN)
	mustContain(t, postgres.ConvergeDefinerOwnership(ctx, scratchSuper), "found 0 of 16", "converge on empty schema")
	if _, err := scratchSuper.ExecContext(ctx, `CREATE SCHEMA tanpopo`); err != nil {
		t.Fatalf("scratch schema: %v", err)
	}
	if _, err := scratchSuper.ExecContext(ctx, `CREATE FUNCTION tanpopo.tanpopo_count_kek_dependents(text) RETURNS bigint LANGUAGE sql AS 'SELECT 1'`); err != nil {
		t.Fatalf("scratch partial definer: %v", err)
	}
	mustContain(t, postgres.BootstrapPostgresRoles(ctx, postgres.PostgresRolesConfig{AdminDSN: scratchAdminDSN}),
		"definer functions", "bootstrap with partial definer set")
}

func reverseBytes(b []byte) []byte {
	out := append([]byte(nil), b...)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func padLE(b []byte, n int) []byte {
	out := make([]byte, n)
	copy(out, reverseBytes(b))
	return out
}

// TestTP0050LiveLegacyPublicUpgrade proves the app-run upgrade path:
// a database migrated through 0007 in SCHEMA public (ledger included) is
// moved idempotently into SCHEMA tanpopo by the normal Open() flow, with
// scope/digest backfills applied to pre-existing rows.
func TestTP0050LiveLegacyPublicUpgrade(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0050AdminDB(t, adminDSN)
	bootstrapDSN := tp0050BootstrapDSN(t, adminDB, adminDSN)
	if err := postgres.BootstrapPostgresRoles(ctx, postgres.PostgresRolesConfig{AdminDSN: bootstrapDSN, Passwords: tp0050Passwords()}); err != nil {
		t.Fatalf("BootstrapPostgresRoles: %v", err)
	}
	// Dedicated throwaway owner role (never mutate the shared CI tanpopo_app
	// password: later tests in this package authenticate with it).
	legacyRole := fmt.Sprintf("tp0050_app_%d", time.Now().UnixNano()%100000000)
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, legacyRole))
	})
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE ROLE %s WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '%s'`, legacyRole, tp0050TestPassword)); err != nil {
		t.Fatalf("create legacy owner role: %v", err)
	}
	dbName := tp0050FreshDB(t, adminDB, legacyRole)
	appDSN := tp0050RoleDSN(t, adminDSN, dbName, legacyRole)

	// Phase 1: apply 0001..0007 in SCHEMA public as the app role via simple
	// protocol (multi-statement files), then seed legacy rows.
	pool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	appConn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("app acquire: %v", err)
	}
	defer func() {
		appConn.Release()
		pool.Close()
	}()
	entries, err := fs.ReadDir(postgresmigrations.FS, ".")
	if err != nil {
		t.Fatalf("read embed: %v", err)
	}
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".sql") || ent.Name() >= "0008_" {
			continue
		}
		raw, rerr := fs.ReadFile(postgresmigrations.FS, ent.Name())
		if rerr != nil {
			t.Fatalf("read %s: %v", ent.Name(), rerr)
		}
		if _, err := appConn.Conn().PgConn().Exec(ctx, string(raw)).ReadAll(); err != nil {
			t.Fatalf("legacy apply %s: %v", ent.Name(), err)
		}
	}
	seedStmts := []string{
		`INSERT INTO public.organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, version, created_at_ms, updated_at_ms) VALUES ('org_legacy1', 'legacy1', 'Legacy 1', 'ACTIVE', 'ANY_APPROVED', false, 1, 1700000000000, 1700000000000)`,
		`INSERT INTO public.projects (id, org_id, slug, display_name, status, version, created_at_ms, updated_at_ms) VALUES ('prj_legacy1', 'org_legacy1', 'legacy1', 'Legacy Proj', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
		`INSERT INTO public.principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES ('prc_tenant1', 'org_legacy1', 'HUMAN_LOCAL', 'tenant@example.com', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
		`INSERT INTO public.principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES ('prc_system1', NULL, 'HUMAN_LOCAL', 'root@example.com', 'ACTIVE', 1, 1700000000000, 1700000000000)`,
		`INSERT INTO public.role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms) VALUES ('rb_owner1', 'org_legacy1', 'prc_tenant1', 'ORG', 'org_legacy1', 'ORG_OWNER', 1, 1700000000000)`,
		`INSERT INTO public.role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms) VALUES ('rb_oper1', NULL, 'prc_tenant1', 'INSTANCE', 'instance', 'OPERATOR', 1, 1700000000000)`,
	}
	if _, err := appConn.Conn().PgConn().Exec(ctx, `SELECT set_config('app.current_org_id', 'org_legacy1', false), set_config('app.is_instance_operator', 'true', false)`).ReadAll(); err != nil {
		t.Fatalf("legacy seed GUCs: %v", err)
	}
	// Legacy ledger rows for 0001..0007 (produced by the RC9 runner shape):
	// record them so the TP-IMP-0050 runner honours the upgrade path.
	for _, stmt := range seedStmts[:4] {
		if _, err := appConn.Conn().PgConn().Exec(ctx, stmt).ReadAll(); err != nil {
			t.Fatalf("legacy seed: %v\n%s", err, stmt[:60])
		}
	}
	for _, stmt := range seedStmts[4:] {
		if _, err := appConn.Conn().PgConn().Exec(ctx, stmt).ReadAll(); err != nil {
			t.Fatalf("legacy seed binding: %v", err)
		}
	}
	// The RC9 runner would have recorded sha256 checksums per file; mirror
	// that by inserting rows with the runner's exact checksum algorithm.
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".sql") || ent.Name() >= "0008_" {
			continue
		}
		raw, _ := fs.ReadFile(postgresmigrations.FS, ent.Name())
		sum := sha256Hex(raw)
		ver := parseVersion(t, ent.Name())
		name := strings.TrimSuffix(strings.TrimPrefix(ent.Name(), fmt.Sprintf("%04d_", ver)), ".sql")
		ins := fmt.Sprintf(`INSERT INTO public.schema_migrations (version, name, checksum_sha256, dirty, applied_at_ms) VALUES (%d, '%s', '%s', false, 1700000000000) ON CONFLICT (version) DO NOTHING`, ver, name, sum)
		if _, err := appConn.Conn().PgConn().Exec(ctx, ins).ReadAll(); err != nil {
			t.Fatalf("legacy ledger %s: %v", ent.Name(), err)
		}
	}

	// Phase 2: normal Open() upgrade (pinned search_path + legacy detection).
	st, err := postgres.Open(ctx, postgres.Options{DSN: appDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("Open legacy upgrade: %v", err)
	}
	defer func() { _ = st.Close() }()

	org, err := st.Tenancy().GetOrganization(ctx, "org_legacy1")
	if err != nil {
		t.Fatalf("get upgraded org: %v", err)
	}
	if want := port.WitnessOrgDigest("org_legacy1"); org.WitnessOrgDigest != want {
		t.Fatalf("legacy org digest: got %q want %q", org.WitnessOrgDigest, want)
	}
	superDB := tp0050AdminDB(t, func() string {
		u, _ := url.Parse(adminDSN)
		u.Path = "/" + dbName
		return u.String()
	}())
	var scopeKind, orgKey string
	if err := superDB.QueryRowContext(ctx, `SELECT scope_kind, org_key FROM tanpopo.principals WHERE id = 'prc_system1'`).Scan(&scopeKind, &orgKey); err != nil || scopeKind != "SYSTEM" || orgKey != "__SYSTEM__" {
		t.Fatalf("legacy system principal scope: %q/%q err=%v", scopeKind, orgKey, err)
	}
	var modern, legacy int
	if err := st.DB().QueryRowContext(ctx, `SELECT (SELECT count(*) FROM pg_tables WHERE schemaname='tanpopo'), (SELECT count(*) FROM pg_tables WHERE schemaname='public')`).Scan(&modern, &legacy); err != nil {
		t.Fatalf("post-upgrade table counts: %v", err)
	}
	if legacy != 0 {
		t.Fatalf("public schema must be empty after upgrade, got %d tables", legacy)
	}

	// Re-open is idempotent (ledger continuity in SCHEMA tanpopo).
	st2, err := postgres.Open(ctx, postgres.Options{DSN: appDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("reopen upgraded: %v", err)
	}
	_ = st2.Close()
}

func sha256Hex(raw []byte) string {
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func parseVersion(t *testing.T, name string) int64 {
	t.Helper()
	var v int64
	if _, err := fmt.Sscanf(name, "%d_", &v); err != nil {
		t.Fatalf("parse version %s: %v", name, err)
	}
	return v
}
