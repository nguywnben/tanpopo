// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// PoolsOptions configures the 3-pool serving topology (TP-IMP-0050,
// ADR-CAND-12): one pgxpool per least-privilege LOGIN role. Serving pools
// never run DDL: migrations and partition maintenance run on the migrator
// pool (see OpenMigratorStore / RunMigrations), so OpenPools forces
// SkipMigrate and disables partition lookahead DDL on serving stores.
type PoolsOptions struct {
	DataPlaneDSN     string
	ControlTenantDSN string
	ControlOpsDSN    string

	// MaxConns per pool; zero selects the Open defaults (16 general,
	// 8 for the small MFA-verified ops pool per ADR-CAND-12).
	DataPlaneMaxConns     int32
	ControlTenantMaxConns int32
	ControlOpsMaxConns    int32

	NowMs     func() int64
	AuditSink port.AuditSink
}

// PoolSet holds the three role-separated serving stores.
type PoolSet struct {
	DataPlane     *Store
	ControlTenant *Store
	ControlOps    *Store
}

// OpenPools opens and role-verifies all three serving pools. Each DSN must
// authenticate as its pool role (tanpopo_dp_app / tanpopo_cp_tenant_app /
// tanpopo_cp_ops_app) with NOINHERIT and no tanpopo_definer membership;
// any mismatch fails closed with port.ErrWrongPoolRole.
func OpenPools(ctx context.Context, opts PoolsOptions) (*PoolSet, error) {
	for _, required := range []struct {
		role port.PoolRole
		dsn  string
	}{
		{port.PoolRoleDataPlane, opts.DataPlaneDSN},
		{port.PoolRoleControlTenant, opts.ControlTenantDSN},
		{port.PoolRoleControlOps, opts.ControlOpsDSN},
	} {
		if strings.TrimSpace(required.dsn) == "" {
			return nil, fmt.Errorf("%w: %s DSN is required for the 3-pool topology", port.ErrInvalidInput, required.role)
		}
	}
	open := func(dsn string, maxConns int32, want port.PoolRole) (*Store, error) {
		st, err := Open(ctx, Options{
			DSN:                      dsn,
			NowMs:                    opts.NowMs,
			AuditSink:                opts.AuditSink,
			MaxConns:                 maxConns,
			SkipMigrate:              true,
			PartitionLookaheadMonths: -1,
			PartitionRefreshInterval: -1,
		})
		if err != nil {
			return nil, err
		}
		if err := CheckPoolRole(ctx, st.db, want); err != nil {
			_ = st.Close()
			return nil, err
		}
		return st, nil
	}
	opsMax := opts.ControlOpsMaxConns
	if opsMax <= 0 {
		opsMax = 8
	}
	dp, err := open(opts.DataPlaneDSN, opts.DataPlaneMaxConns, port.PoolRoleDataPlane)
	if err != nil {
		return nil, err
	}
	tenant, err := open(opts.ControlTenantDSN, opts.ControlTenantMaxConns, port.PoolRoleControlTenant)
	if err != nil {
		_ = dp.Close()
		return nil, err
	}
	ops, err := open(opts.ControlOpsDSN, opsMax, port.PoolRoleControlOps)
	if err != nil {
		_ = dp.Close()
		_ = tenant.Close()
		return nil, err
	}
	return &PoolSet{DataPlane: dp, ControlTenant: tenant, ControlOps: ops}, nil
}

// OpenMigratorStore opens the DDL-owner serving store used to run migrations
// and partition maintenance (TP-IMP-0050). Migrations run through Open's
// standard advisory-locked path when SkipMigrate is false; the returned
// store is role-verified as tanpopo_migrator and must never serve traffic.
func OpenMigratorStore(ctx context.Context, opts Options) (*Store, error) {
	st, err := Open(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err := CheckPoolRole(ctx, st.db, port.PoolRoleMigrator); err != nil {
		_ = st.Close()
		return nil, err
	}
	return st, nil
}

// StoreFor returns the serving store for role, or port.ErrInvalidInput for
// non-serving roles (migrator/definer have no serving pool).
func (ps *PoolSet) StoreFor(role port.PoolRole) (*Store, error) {
	if ps == nil {
		return nil, fmt.Errorf("%w: nil PoolSet", port.ErrInvalidInput)
	}
	switch role {
	case port.PoolRoleDataPlane:
		return ps.DataPlane, nil
	case port.PoolRoleControlTenant:
		return ps.ControlTenant, nil
	case port.PoolRoleControlOps:
		return ps.ControlOps, nil
	default:
		return nil, fmt.Errorf("%w: role %q has no serving pool", port.ErrInvalidInput, role)
	}
}

// Close closes all pools in the set, joining errors.
func (ps *PoolSet) Close() error {
	if ps == nil {
		return nil
	}
	var err error
	for _, st := range []*Store{ps.DataPlane, ps.ControlTenant, ps.ControlOps} {
		if st != nil {
			err = errors.Join(err, st.Close())
		}
	}
	return err
}

// CheckPoolRole verifies the connection authenticates exactly as want:
// current_user matches, role is neither SUPERUSER (unless want is the
// definer, which is BYPASSRLS by design) nor BYPASSRLS for login roles,
// INHERIT is off, and the role is not a member of tanpopo_definer
// (CTV-RLS-01/02/03 fence). Failures wrap port.ErrWrongPoolRole.
func CheckPoolRole(ctx context.Context, db *sql.DB, want port.PoolRole) error {
	if db == nil {
		return fmt.Errorf("%w: nil PostgreSQL handle", port.ErrInvalidInput)
	}
	if !want.Valid() {
		return fmt.Errorf("%w: unknown pool role %q", port.ErrInvalidInput, want)
	}
	var (
		roleName      string
		rolSuper      bool
		rolBypass     bool
		rolInherit    bool
		rolCanLogin   bool
		rolCreateDB   bool
		rolCreateRole bool
		rolRepl       bool
		definerMemb   bool
		isSuperLevel  string
	)
	const query = `
		SELECT r.rolname, r.rolsuper, r.rolbypassrls, r.rolinherit, r.rolcanlogin,
		       r.rolcreatedb, r.rolcreaterole, r.rolreplication,
		       pg_catalog.pg_has_role(r.rolname, 'tanpopo_definer', 'MEMBER'),
		       COALESCE(current_setting('is_superuser', true), 'off')
		FROM pg_catalog.pg_roles r
		WHERE r.rolname = current_user
	`
	if err := db.QueryRowContext(ctx, query).Scan(&roleName, &rolSuper, &rolBypass, &rolInherit, &rolCanLogin, &rolCreateDB, &rolCreateRole, &rolRepl, &definerMemb, &isSuperLevel); err != nil {
		return fmt.Errorf("postgres: inspect pool role: %w", err)
	}
	if rolCreateDB || rolCreateRole || rolRepl {
		return fmt.Errorf("%w: role %q must be NOCREATEDB NOCREATEROLE NOREPLICATION (createdb=%t createrole=%t replication=%t)",
			port.ErrWrongPoolRole, roleName, rolCreateDB, rolCreateRole, rolRepl)
	}
	if roleName != string(want) {
		return fmt.Errorf("%w: authenticated role %q, want pool role %q", port.ErrWrongPoolRole, roleName, want)
	}
	if rolSuper || strings.EqualFold(isSuperLevel, "on") {
		return fmt.Errorf("%w: role %q must not be SUPERUSER", port.ErrWrongPoolRole, roleName)
	}
	if rolInherit {
		return fmt.Errorf("%w: role %q must be NOINHERIT", port.ErrWrongPoolRole, roleName)
	}
	if want == port.PoolRoleDefiner {
		if rolCanLogin {
			return fmt.Errorf("%w: tanpopo_definer must be NOLOGIN", port.ErrWrongPoolRole)
		}
		return nil
	}
	if !rolCanLogin {
		return fmt.Errorf("%w: role %q must be LOGIN for a serving pool", port.ErrWrongPoolRole, roleName)
	}
	if rolBypass {
		return fmt.Errorf("%w: role %q must be NOBYPASSRLS", port.ErrWrongPoolRole, roleName)
	}
	if definerMemb {
		return fmt.Errorf("%w: role %q must not be a member of tanpopo_definer", port.ErrWrongPoolRole, roleName)
	}
	return nil
}
