// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package migrate

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// witnessBackfillHookName is the hook declared by migration 0030 via
// "-- tanpopo:backfill witness-digests" (TP-IMP-0050).
// WitnessDigestsHookName is the hook declared by SQLite migration 0030
// via "-- tanpopo:backfill witness-digests" (TP-IMP-0050).
const WitnessDigestsHookName = "witness-digests"

// Immutable-digest trigger DDL, byte-identical to migration
// 0030_vault_kek_privacy_worm_and_witness.sql. The backfill drops and
// recreates these triggers because the immutable trigger (correctly) blocks
// the placeholder -> digest transition itself.
const (
	orgWitnessDigestTriggerDDL = `CREATE TRIGGER trg_org_witness_digest_immutable
BEFORE UPDATE OF witness_org_digest ON organizations
FOR EACH ROW
WHEN OLD.witness_org_digest <> NEW.witness_org_digest
BEGIN
    SELECT RAISE(ABORT, 'witness_org_digest_immutable');
END;`
	projectWitnessDigestTriggerDDL = `CREATE TRIGGER trg_project_witness_digest_immutable
BEFORE UPDATE OF witness_project_digest ON projects
FOR EACH ROW
WHEN OLD.witness_project_digest <> NEW.witness_project_digest
BEGIN
    SELECT RAISE(ABORT, 'witness_project_digest_immutable');
END;`
)

// WitnessDigestsBackfill populates witness digests for legacy rows rebuilt
// with the ” placeholder by migration 0030 (SQLite has no SHA-256 builtin,
// so port.WitnessOrgDigest/WitnessProjectDigest compute the values in Go —
// byte-identical to the PostgreSQL in-kernel backfill). It then recreates
// the immutability triggers and adds the UNIQUE digest indexes. Idempotent:
// rows that already carry a digest are left untouched.
func WitnessDigestsBackfill(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("%w: nil *sql.DB", port.ErrInvalidInput)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: witness backfill begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`DROP TRIGGER IF EXISTS trg_org_witness_digest_immutable`,
		`DROP TRIGGER IF EXISTS trg_project_witness_digest_immutable`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate: witness backfill %q: %w", stmt, err)
		}
	}
	if err := backfillOrgDigests(ctx, tx); err != nil {
		return err
	}
	if err := backfillProjectDigests(ctx, tx); err != nil {
		return err
	}
	for _, stmt := range []string{
		orgWitnessDigestTriggerDDL,
		projectWitnessDigestTriggerDDL,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_organizations_witness_org_digest_uq ON organizations (witness_org_digest)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_witness_project_digest_uq ON projects (witness_project_digest)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate: witness backfill finalize: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate: witness backfill commit: %w", err)
	}
	return nil
}

func backfillOrgDigests(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM organizations WHERE witness_org_digest = '' ORDER BY id ASC`)
	if err != nil {
		return fmt.Errorf("migrate: witness backfill list organizations: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("migrate: witness backfill scan organization: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("migrate: witness backfill iterate organizations: %w", err)
	}
	_ = rows.Close()
	stmt, err := tx.PrepareContext(ctx, `UPDATE organizations SET witness_org_digest = ? WHERE id = ? AND witness_org_digest = ''`)
	if err != nil {
		return fmt.Errorf("migrate: witness backfill prepare organization: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, port.WitnessOrgDigest(id), id); err != nil {
			return fmt.Errorf("migrate: witness backfill organization %q: %w", id, err)
		}
	}
	return nil
}

func backfillProjectDigests(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT org_id, id FROM projects WHERE witness_project_digest = '' ORDER BY org_id ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("migrate: witness backfill list projects: %w", err)
	}
	type key struct{ orgID, projectID string }
	var keys []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.orgID, &k.projectID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("migrate: witness backfill scan project: %w", err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("migrate: witness backfill iterate projects: %w", err)
	}
	_ = rows.Close()
	stmt, err := tx.PrepareContext(ctx, `UPDATE projects SET witness_project_digest = ? WHERE org_id = ? AND id = ? AND witness_project_digest = ''`)
	if err != nil {
		return fmt.Errorf("migrate: witness backfill prepare project: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, k := range keys {
		if _, err := stmt.ExecContext(ctx, port.WitnessProjectDigest(k.orgID, k.projectID), k.orgID, k.projectID); err != nil {
			return fmt.Errorf("migrate: witness backfill project %q/%q: %w", k.orgID, k.projectID, err)
		}
	}
	return nil
}
