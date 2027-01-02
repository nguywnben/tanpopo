// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package bootstrap

import (
	"context"
	"database/sql"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
)

// BootstrapPostgresRoles is the TP-IMP-0050 superuser role-bootstrap entry
// point owned by internal/iam/bootstrap (unit target path) and implemented
// by the PostgreSQL storage package's canonical 5-role provisioner. It
// idempotently creates/alters tanpopo_migrator, tanpopo_definer (NOLOGIN,
// 0 members), tanpopo_dp_app, tanpopo_cp_tenant_app and tanpopo_cp_ops_app,
// applies kernel timeout settings, revokes TEMP/CREATE from PUBLIC, and
// ensures SCHEMA tanpopo owned by tanpopo_migrator. Operator CLIs and CI
// Stage 2 provisioning invoke this bootstrap before any migration runs;
// serving pools must already exist before OpenPools can authenticate.
func BootstrapPostgresRoles(ctx context.Context, cfg postgres.PostgresRolesConfig) error {
	return postgres.BootstrapPostgresRoles(ctx, cfg)
}

// EnsurePostgresRoles provisions/verifies the 5-role topology on an existing
// privileged handle. See BootstrapPostgresRoles.
func EnsurePostgresRoles(ctx context.Context, db *sql.DB, passwords map[port.PoolRole]string) error {
	return postgres.EnsurePostgresRoles(ctx, db, passwords)
}

// ConvergeDefinerOwnership transfers the 16 SECURITY DEFINER functions to
// tanpopo_definer and verifies proowner (superuser connection required).
// Canonical order: BootstrapPostgresRoles -> migrator migrations ->
// ConvergeDefinerOwnership. Migrations run as tanpopo_migrator cannot
// perform the transfer themselves (0-member invariant), so this step is
// what makes the definers execute with BYPASSRLS in production shape.
func ConvergeDefinerOwnership(ctx context.Context, db *sql.DB) error {
	return postgres.ConvergeDefinerOwnership(ctx, db)
}
