// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package migrate

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// noTxRebuildMigration mirrors the TP-IMP-0050 SQLite rebuild pattern:
// PRAGMA foreign_keys=OFF outside any runner transaction, file-owned
// BEGIN IMMEDIATE block, foreign_key_check before COMMIT.
const noTxRebuildMigration = `-- tanpopo:no-tx
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;
ALTER TABLE rebuild_items RENAME TO _rebuild_items_legacy;
CREATE TABLE rebuild_items (id TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '');
INSERT INTO rebuild_items (id, note) SELECT id, note || '-rebuilt' FROM _rebuild_items_legacy;
DROP TABLE _rebuild_items_legacy;
PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
`

func TestNoTxDirectiveParsingAndRebuildApply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLite(t)

	mfs := fstest.MapFS{
		"0001_init.sql": &fstest.MapFile{Data: []byte(`
CREATE TABLE rebuild_items (id TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '');
INSERT INTO rebuild_items (id, note) VALUES ('a', 'one'), ('b', 'two');
`)},
		"0002_rebuild.sql": &fstest.MapFile{Data: []byte(noTxRebuildMigration)},
		"0003_plain.sql":   &fstest.MapFile{Data: []byte("ALTER TABLE rebuild_items ADD COLUMN extra TEXT;\n")},
	}

	loaded, err := LoadMigrations(mfs)
	if err != nil {
		t.Fatalf("LoadMigrations: %v", err)
	}
	if len(loaded) != 3 || loaded[0].NoTx || !loaded[1].NoTx || loaded[2].NoTx {
		t.Fatalf("directive parsing wrong: %+v", loaded)
	}
	if loaded[1].BackfillHook != "" {
		t.Fatalf("unexpected backfill hook %q", loaded[1].BackfillHook)
	}

	sum, err := Apply(ctx, db, mfs, nil)
	if err != nil {
		t.Fatalf("Apply no-tx rebuild: %v", err)
	}
	if sum.NewlyApplied != 3 || sum.LatestVersion != 3 {
		t.Fatalf("unexpected summary %+v", sum)
	}
	var note string
	if err := db.QueryRowContext(ctx, `SELECT note FROM rebuild_items WHERE id = 'a'`).Scan(&note); err != nil {
		t.Fatalf("read rebuilt row: %v", err)
	}
	if note != "one-rebuilt" {
		t.Fatalf("rebuild did not carry rows: note=%q", note)
	}

	// Idempotent re-apply: no-tx migration recorded once, never re-executed.
	sum2, err := Apply(ctx, db, mfs, nil)
	if err != nil {
		t.Fatalf("re-Apply: %v", err)
	}
	if sum2.NewlyApplied != 0 || sum2.AlreadyApplied != 3 {
		t.Fatalf("expected all already applied, got %+v", sum2)
	}
}

func hookedFS() fstest.MapFS {
	return fstest.MapFS{
		"0001_init.sql": &fstest.MapFile{Data: []byte("CREATE TABLE hook_items (id TEXT PRIMARY KEY, filled INTEGER NOT NULL DEFAULT 0);\n")},
		"0002_fill.sql": &fstest.MapFile{Data: []byte("-- tanpopo:no-tx\n-- tanpopo:backfill fill-items\nINSERT INTO hook_items (id) VALUES ('x');\n")},
	}
}

func TestNoTxMissingBackfillHookFailsClosedBeforeStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLite(t)

	_, err := ApplyWithOptions(ctx, db, hookedFS(), nil, ApplyOptions{Backfills: map[string]BackfillFunc{}})
	if !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("missing hook: want ErrInvalidInput, got %v", err)
	}
	if strings.Contains(err.Error(), "exit 31") {
		t.Fatalf("missing hook must fail before dirty recording, got %v", err)
	}
	applied, err := ReadApplied(ctx, db)
	if err != nil {
		t.Fatalf("ReadApplied: %v", err)
	}
	for _, rec := range applied {
		if rec.Version == 2 || rec.Dirty {
			t.Fatalf("migration 2 must not start when its hook is missing: %+v", applied)
		}
	}
}

func TestNoTxRegisteredBackfillHookRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLite(t)
	calls := 0
	sum, err := ApplyWithOptions(ctx, db, hookedFS(), nil, ApplyOptions{Backfills: map[string]BackfillFunc{
		"fill-items": func(ctx context.Context, db *sql.DB) error {
			calls++
			_, err := db.ExecContext(ctx, `UPDATE hook_items SET filled = 1 WHERE id = 'x'`)
			return err
		},
	}})
	if err != nil {
		t.Fatalf("Apply with hook: %v", err)
	}
	if sum.NewlyApplied != 2 || calls != 1 {
		t.Fatalf("unexpected summary %+v calls=%d", sum, calls)
	}
	var filled int
	if err := db.QueryRowContext(ctx, `SELECT filled FROM hook_items WHERE id = 'x'`).Scan(&filled); err != nil || filled != 1 {
		t.Fatalf("hook update not visible: filled=%d err=%v", filled, err)
	}
}

func TestBackfillHookInTxMigrationRejectedAndMalformedMarker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	txHooked := fstest.MapFS{
		"0001_init.sql": &fstest.MapFile{Data: []byte("CREATE TABLE t1 (id TEXT PRIMARY KEY);\n")},
		"0002_fill.sql": &fstest.MapFile{Data: []byte("-- tanpopo:backfill fill-items\nINSERT INTO t1 (id) VALUES ('x');\n")},
	}
	db := openTestSQLite(t)
	_, err := ApplyWithOptions(ctx, db, txHooked, nil, ApplyOptions{Backfills: map[string]BackfillFunc{
		"fill-items": func(context.Context, *sql.DB) error { return nil },
	}})
	if !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("tx-mode hook: want ErrInvalidInput, got %v", err)
	}

	malformed := fstest.MapFS{
		"0001_bad.sql": &fstest.MapFile{Data: []byte("-- tanpopo:no-tx\n-- tanpopo:backfill BAD_HOOK!\nSELECT 1;\n")},
	}
	if _, err := LoadMigrations(malformed); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("malformed marker: want ErrInvalidInput, got %v", err)
	}

	conflicting := fstest.MapFS{
		"0001_bad.sql": &fstest.MapFile{Data: []byte("-- tanpopo:no-tx\n-- tanpopo:backfill one-hook\n-- tanpopo:backfill other-hook\nSELECT 1;\n")},
	}
	if _, err := LoadMigrations(conflicting); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("conflicting markers: want ErrInvalidInput, got %v", err)
	}
}

func TestNoTxFailurePersistsDirtyExit31(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLite(t)
	mfs := fstest.MapFS{
		"0001_init.sql": &fstest.MapFile{Data: []byte("CREATE TABLE t1 (id TEXT PRIMARY KEY);\n")},
		"0002_bad.sql":  &fstest.MapFile{Data: []byte("-- tanpopo:no-tx\nINSERT INTO missing_table_xyz (id) VALUES ('x');\n")},
	}
	_, err := Apply(ctx, db, mfs, nil)
	if !errors.Is(err, port.ErrDirtyMigration) || ExitCode(err) != ExitCodeDirtyMigration {
		t.Fatalf("want dirty exit 31, got %v (code %d)", err, ExitCode(err))
	}
	applied, rerr := ReadApplied(ctx, db)
	if rerr != nil {
		t.Fatalf("ReadApplied: %v", rerr)
	}
	foundDirty := false
	for _, rec := range applied {
		if rec.Version == 2 && rec.Dirty {
			foundDirty = true
		}
	}
	if !foundDirty {
		t.Fatalf("expected dirty=1 persisted for failed no-tx migration: %+v", applied)
	}
}
