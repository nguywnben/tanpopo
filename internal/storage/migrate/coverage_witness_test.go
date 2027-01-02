// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package migrate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TestWitnessDigestsBackfillBranches covers the backfill error branches
// and the happy path against the port digest oracle (Stage 1
// sqlite+migrate coverage gate).
func TestWitnessDigestsBackfillBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	if err := WitnessDigestsBackfill(ctx, nil); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil db: %v", err)
	}

	// Missing organizations table: list-organizations branch.
	dbNoOrgs := openTestSQLite(t)
	if err := WitnessDigestsBackfill(ctx, dbNoOrgs); err == nil || !strings.Contains(err.Error(), "list organizations") {
		t.Fatalf("missing organizations: want list-organizations error, got %v", err)
	}

	// Organizations present, projects missing: list-projects branch.
	dbNoProjects := openTestSQLite(t)
	if _, err := dbNoProjects.ExecContext(ctx, `CREATE TABLE organizations (id TEXT PRIMARY KEY, witness_org_digest TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatalf("create organizations: %v", err)
	}
	if err := WitnessDigestsBackfill(ctx, dbNoProjects); err == nil || !strings.Contains(err.Error(), "list projects") {
		t.Fatalf("missing projects: want list-projects error, got %v", err)
	}
}

func TestWitnessDigestsBackfillHappyAndImmutable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLite(t)

	stmts := []string{
		`CREATE TABLE organizations (id TEXT PRIMARY KEY, witness_org_digest TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE projects (org_id TEXT NOT NULL, id TEXT NOT NULL, witness_project_digest TEXT NOT NULL DEFAULT '', PRIMARY KEY (org_id, id))`,
		`INSERT INTO organizations (id, witness_org_digest) VALUES ('org_a', ''), ('org_b', 'preset-digest-b')`,
		`INSERT INTO projects (org_id, id, witness_project_digest) VALUES ('org_a', 'prj_a', ''), ('org_a', 'prj_b', 'preset-digest-prjb')`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("setup %q: %v", stmt[:40], err)
		}
	}

	if err := WitnessDigestsBackfill(ctx, db); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	// Idempotent second run leaves digests untouched.
	if err := WitnessDigestsBackfill(ctx, db); err != nil {
		t.Fatalf("backfill re-run: %v", err)
	}

	assertDigest := func(query, want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil {
			t.Fatalf("query %q: %v", query, err)
		}
		if got != want {
			t.Fatalf("%s = %q, want %q", query, got, want)
		}
	}
	assertDigest(`SELECT witness_org_digest FROM organizations WHERE id = 'org_a'`, port.WitnessOrgDigest("org_a"))
	assertDigest(`SELECT witness_org_digest FROM organizations WHERE id = 'org_b'`, "preset-digest-b")
	assertDigest(`SELECT witness_project_digest FROM projects WHERE org_id = 'org_a' AND id = 'prj_a'`, port.WitnessProjectDigest("org_a", "prj_a"))
	assertDigest(`SELECT witness_project_digest FROM projects WHERE org_id = 'org_a' AND id = 'prj_b'`, "preset-digest-prjb")

	// Recreated immutability triggers block digest mutation.
	if _, err := db.ExecContext(ctx, `UPDATE organizations SET witness_org_digest = 'evil' WHERE id = 'org_a'`); err == nil || !strings.Contains(err.Error(), "witness_org_digest_immutable") {
		t.Fatalf("org digest mutation: want immutability error, got %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE projects SET witness_project_digest = 'evil' WHERE org_id = 'org_a' AND id = 'prj_a'`); err == nil || !strings.Contains(err.Error(), "witness_project_digest_immutable") {
		t.Fatalf("project digest mutation: want immutability error, got %v", err)
	}
}
