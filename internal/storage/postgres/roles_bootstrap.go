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
// and verifies the result before returning.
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
	return EnsurePostgresRoles(ctx, db, cfg.Passwords)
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
	for _, stmt := range postgresRoleBootstrapStatements(passwords) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("postgres: bootstrap roles: %w", err)
		}
	}
	return verifyPostgresRoles(ctx, db)
}

// postgresRoleBootstrapStatements renders the idempotent provisioning DDL.
// Kept pure (no DB handle) so hermetic tests can assert the exact matrix.
func postgresRoleBootstrapStatements(passwords map[port.PoolRole]string) []string {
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
	for _, role := range []port.PoolRole{port.PoolRoleMigrator, port.PoolRoleDataPlane, port.PoolRoleControlTenant, port.PoolRoleControlOps} {
		if pw := passwords[role]; pw != "" {
			stmts = append(stmts, fmt.Sprintf("ALTER ROLE %s LOGIN PASSWORD '%s'", role, strings.ReplaceAll(pw, "'", "''")))
		}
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
		var canLogin, bypass, inherit, super bool
		err := db.QueryRowContext(ctx,
			`SELECT rolcanlogin, rolbypassrls, rolinherit, rolsuper FROM pg_catalog.pg_roles WHERE rolname = $1`, string(role)).
			Scan(&canLogin, &bypass, &inherit, &super)
		if err != nil {
			return fmt.Errorf("postgres: verify role %q: %w", role, err)
		}
		if canLogin != w.canLogin || bypass != w.bypass || inherit || super {
			return fmt.Errorf("%w: role %q attributes drifted (login=%t bypassrls=%t inherit=%t super=%t)",
				port.ErrWrongPoolRole, role, canLogin, bypass, inherit, super)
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
