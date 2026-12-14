// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// PostgresRolesConfig configures superuser provisioning of the 5-role
// topology (TP-IMP-0050 Step 1, ADR-CAND-12). Passwords are applied only
// when non-empty for the named role and are never logged or returned.
type PostgresRolesConfig struct {
	// AdminDSN connects as a superuser (or CREATEROLE holder) able to
	// CREATE ROLE and alter the database/schema defaults.
	AdminDSN string
	// Passwords optionally sets LOGIN passwords per serving/migrator role.
	Passwords map[port.PoolRole]string
}

// BootstrapPostgresRoles idempotently provisions the 5 least-privilege roles,
// kernel timeout settings, public-schema lockdown, REVOKE TEMP on the
// current database, and SCHEMA tanpopo (owner tanpopo_migrator) with USAGE
// grants. It is the Go implementation behind the "superuser role-bootstrap"
// step of TP-IMP-0050 (CI Stage 2 provisioning mirrors these statements);
// re-running it converges drifted attributes back to the canonical matrix
// and verifies the result before returning. Canonical order:
// bootstrap (roles) -> migrator migrations -> bootstrap (owner convergence).
func BootstrapPostgresRoles(ctx context.Context, cfg PostgresRolesConfig) error {
	if strings.TrimSpace(cfg.AdminDSN) == "" {
		return fmt.Errorf("%w: admin DSN is required", port.ErrInvalidInput)
	}
	db, err := sql.Open("pgx", cfg.AdminDSN)
	if err != nil {
		return fmt.Errorf("postgres: bootstrap open (%s): %w", RedactDSN(cfg.AdminDSN), err)
	}
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("postgres: bootstrap ping (%s): %w", RedactDSN(cfg.AdminDSN), err)
	}
	if err := EnsurePostgresRoles(ctx, db, cfg.Passwords); err != nil {
		return err
	}
	// Owner convergence (post-migration call pattern): migrations run as
	// tanpopo_migrator cannot transfer SECURITY DEFINER ownership (that
	// requires SET ROLE tanpopo_definer membership, which the 0-member
	// invariant forbids), so a superuser bootstrap must converge proowner
	// after migrations have created the functions. Runs only when the
	// definers already exist; pre-migration bootstrap calls skip it.
	count, err := countDefinerFunctions(ctx, db)
	if err != nil {
		return err
	}
	if count > 0 {
		if err := ConvergeDefinerOwnership(ctx, db); err != nil {
			return err
		}
	}
	return nil
}

// EnsurePostgresRoles provisions/verifies the 5-role topology on an existing
// privileged handle (superuser/CREATEROLE). Exported for operators that
// already manage their own admin connection (and for live verification).
func EnsurePostgresRoles(ctx context.Context, db *sql.DB, passwords map[port.PoolRole]string) error {
	if db == nil {
		return fmt.Errorf("%w: nil PostgreSQL handle", port.ErrInvalidInput)
	}
	for role, pw := range passwords {
		if !role.Valid() || role == port.PoolRoleDefiner {
			return fmt.Errorf("%w: password supplied for non-login role %q", port.ErrInvalidInput, role)
		}
		_ = pw
	}
	for _, stmt := range postgresRoleBootstrapStatements() {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("postgres: bootstrap roles: %w", err)
		}
	}
	// Passwords are applied through server-side %L formatting (the password
	// travels as a bound parameter into format(), never hand-quoted into DDL
	// by this process).
	for _, role := range []port.PoolRole{port.PoolRoleMigrator, port.PoolRoleDataPlane, port.PoolRoleControlTenant, port.PoolRoleControlOps} {
		pw := passwords[role]
		if pw == "" {
			continue
		}
		var stmt string
		if err := db.QueryRowContext(ctx,
			`SELECT pg_catalog.format('ALTER ROLE %I LOGIN PASSWORD %L', $1::text, $2::text)`, string(role), pw).Scan(&stmt); err != nil {
			return fmt.Errorf("postgres: bootstrap password for role %q: %w", role, err)
		}
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("postgres: bootstrap password for role %q: %w", role, err)
		}
	}
	return verifyPostgresRoles(ctx, db)
}

// postgresRoleBootstrapStatements renders the idempotent provisioning DDL.
// Kept pure (no DB handle) so hermetic tests can assert the exact matrix.
func postgresRoleBootstrapStatements() []string {
	stmts := []string{
		`DO $tanpopo_roles$
DECLARE r record;
BEGIN
    FOR r IN SELECT * FROM (VALUES
        ('tanpopo_migrator', 'LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS'),
        ('tanpopo_definer', 'NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS'),
        ('tanpopo_dp_app', 'LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS'),
        ('tanpopo_cp_tenant_app', 'LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS'),
        ('tanpopo_cp_ops_app', 'LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS')
    ) AS v(rolename, attrs) LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = r.rolename) THEN
            EXECUTE pg_catalog.format('CREATE ROLE %I %s', r.rolename, r.attrs);
        ELSE
            EXECUTE pg_catalog.format('ALTER ROLE %I %s', r.rolename, r.attrs);
        END IF;
    END LOOP;
END $tanpopo_roles$;`,
		`ALTER ROLE tanpopo_dp_app SET lock_timeout = '2000ms'`,
		`ALTER ROLE tanpopo_dp_app SET idle_in_transaction_session_timeout = '15000ms'`,
		`ALTER ROLE tanpopo_dp_app SET statement_timeout = '30000ms'`,
		`ALTER ROLE tanpopo_cp_tenant_app SET lock_timeout = '2000ms'`,
		`ALTER ROLE tanpopo_cp_tenant_app SET idle_in_transaction_session_timeout = '15000ms'`,
		`ALTER ROLE tanpopo_cp_tenant_app SET statement_timeout = '30000ms'`,
		`ALTER ROLE tanpopo_cp_ops_app SET lock_timeout = '2000ms'`,
		`ALTER ROLE tanpopo_cp_ops_app SET idle_in_transaction_session_timeout = '15000ms'`,
		`ALTER ROLE tanpopo_cp_ops_app SET statement_timeout = '30000ms'`,
		`DO $tanpopo_lockdown$
BEGIN
    EXECUTE pg_catalog.format('REVOKE TEMP ON DATABASE %I FROM PUBLIC', pg_catalog.current_database());
END $tanpopo_lockdown$;`,
	}
	stmts = append(stmts,
		`REVOKE CREATE ON SCHEMA public FROM PUBLIC`,
		`CREATE SCHEMA IF NOT EXISTS tanpopo AUTHORIZATION tanpopo_migrator`,
		`ALTER SCHEMA tanpopo OWNER TO tanpopo_migrator`,
		`REVOKE ALL ON SCHEMA tanpopo FROM PUBLIC`,
		`GRANT USAGE ON SCHEMA tanpopo TO tanpopo_migrator, tanpopo_definer, tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app`,
	)
	return stmts
}

// verifyPostgresRoles asserts the exact canonical attribute matrix.
func verifyPostgresRoles(ctx context.Context, db *sql.DB) error {
	type want struct {
		canLogin, bypass, inherit, super bool
	}
	expected := map[port.PoolRole]want{
		port.PoolRoleMigrator:      {canLogin: true},
		port.PoolRoleDefiner:       {canLogin: false, bypass: true},
		port.PoolRoleDataPlane:     {canLogin: true},
		port.PoolRoleControlTenant: {canLogin: true},
		port.PoolRoleControlOps:    {canLogin: true},
	}
	for role, w := range expected {
		var canLogin, bypass, inherit, super, canDB, canRole, canRepl bool
		err := db.QueryRowContext(ctx,
			`SELECT rolcanlogin, rolbypassrls, rolinherit, rolsuper, rolcreatedb, rolcreaterole, rolreplication FROM pg_catalog.pg_roles WHERE rolname = $1`, string(role)).
			Scan(&canLogin, &bypass, &inherit, &super, &canDB, &canRole, &canRepl)
		if err != nil {
			return fmt.Errorf("postgres: verify role %q: %w", role, err)
		}
		if canLogin != w.canLogin || bypass != w.bypass || inherit || super || canDB || canRole || canRepl {
			return fmt.Errorf("%w: role %q attributes drifted (login=%t bypassrls=%t inherit=%t super=%t createdb=%t createrole=%t replication=%t)",
				port.ErrWrongPoolRole, role, canLogin, bypass, inherit, super, canDB, canRole, canRepl)
		}
	}
	var definerMembers int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM pg_catalog.pg_auth_members m JOIN pg_catalog.pg_roles r ON r.oid = m.roleid WHERE r.rolname = 'tanpopo_definer' AND m.member <> m.roleid`).
		Scan(&definerMembers); err != nil {
		return fmt.Errorf("postgres: verify definer membership: %w", err)
	}
	if definerMembers != 0 {
		return fmt.Errorf("%w: tanpopo_definer has %d granted members, want 0", port.ErrWrongPoolRole, definerMembers)
	}
	return nil
}

// definerFunctionNames is the canonical 16-function SECURITY DEFINER set
// (TP-IMP-0050 Step 1, target section 8).
var definerFunctionNames = []string{
	"tanpopo_count_kek_dependents",
	"tanpopo_lookup_login_candidates",
	"tanpopo_lookup_enrollment_org",
	"tanpopo_list_active_global_killswitches",
	"tanpopo_count_extension_dependents",
	"tanpopo_count_adapter_or_model_dependents",
	"tanpopo_claim_pending_outbox_orgs",
	"tanpopo_list_expired_rotation_orgs",
	"tanpopo_list_changelog_org_deltas",
	"tanpopo_resolve_admin_session",
	"tanpopo_resolve_oauth_state",
	"tanpopo_resolve_wif_policy",
	"tanpopo_resolve_saml_idp",
	"tanpopo_stage_tenant_tombstone_witness",
	"tanpopo_stage_system_tombstone_witness",
	"tanpopo_finalize_tombstone_witness_sync",
}

func countDefinerFunctions(ctx context.Context, db *sql.DB) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `
		SELECT count(*) FROM pg_catalog.pg_proc p
		JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'tanpopo' AND p.proname = ANY($1)`, definerFunctionNames).Scan(&n); err != nil {
		return 0, fmt.Errorf("postgres: count definer functions: %w", err)
	}
	return n, nil
}

// ConvergeDefinerOwnership transfers all 16 SECURITY DEFINER functions to
// tanpopo_definer and verifies proowner, failing closed on any mismatch.
// It requires a superuser (or rolbypassrls) connection: ALTER FUNCTION ...
// OWNER TO tanpopo_definer needs SET ROLE membership the migrator must
// never hold (0-member invariant). Call order: after migrator migrations.
func ConvergeDefinerOwnership(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("%w: nil PostgreSQL handle", port.ErrInvalidInput)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT p.proname, pg_catalog.pg_get_function_identity_arguments(p.oid)
		FROM pg_catalog.pg_proc p
		JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'tanpopo' AND p.proname = ANY($1)
		ORDER BY p.proname, pg_catalog.pg_get_function_identity_arguments(p.oid)`, definerFunctionNames)
	if err != nil {
		return fmt.Errorf("postgres: list definer functions: %w", err)
	}
	type fnSig struct{ name, args string }
	var fns []fnSig
	for rows.Next() {
		var f fnSig
		if err := rows.Scan(&f.name, &f.args); err != nil {
			rows.Close()
			return fmt.Errorf("postgres: scan definer function: %w", err)
		}
		fns = append(fns, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("postgres: iterate definer functions: %w", err)
	}
	rows.Close()
	if len(fns) != len(definerFunctionNames) {
		return fmt.Errorf("%w: found %d of %d definer functions in SCHEMA tanpopo", port.ErrWrongPoolRole, len(fns), len(definerFunctionNames))
	}
	for _, f := range fns {
		stmt := fmt.Sprintf("ALTER FUNCTION tanpopo.%s(%s) OWNER TO tanpopo_definer",
			pgIdentifier(f.name), f.args)
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("postgres: converge owner of %s: %w", f.name, err)
		}
	}
	// Verify proowner for every definer (fail closed on any mismatch).
	var mismatched int
	if err := db.QueryRowContext(ctx, `
		SELECT count(*)
		FROM pg_catalog.pg_proc p
		JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
		JOIN pg_catalog.pg_roles r ON r.oid = p.proowner
		WHERE n.nspname = 'tanpopo' AND p.proname = ANY($1) AND r.rolname <> 'tanpopo_definer'`, definerFunctionNames).Scan(&mismatched); err != nil {
		return fmt.Errorf("postgres: verify definer ownership: %w", err)
	}
	if mismatched != 0 {
		return fmt.Errorf("%w: %d definer functions are not owned by tanpopo_definer after convergence", port.ErrWrongPoolRole, mismatched)
	}
	return nil
}

// pgIdentifier double-quotes an identifier for DDL built from catalog data.
func pgIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
