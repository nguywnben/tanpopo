// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// covPlainSink implements port.AuditSink but not port.TxAuditSink.
type covPlainSink struct{}

func (covPlainSink) Append(context.Context, port.AuditEvent) error { return nil }

// covTxSink implements port.TxAuditSink.
type covTxSink struct{}

func (covTxSink) Append(context.Context, port.AuditEvent) error { return nil }
func (covTxSink) AppendTx(context.Context, *sql.Tx, port.AuditEvent) error {
	return nil
}

// TestReaderWriterPoolSeparation covers the TP-IMP-0050 pool split
// accessors and pragma verifiers (Stage 1 sqlite+migrate coverage gate).
func TestReaderWriterPoolSeparation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openTempStore(t, nil)

	if st.WriterDB() == nil || st.WriterDB() != st.RawDB() {
		t.Fatal("WriterDB must be the historical RawDB writer pool")
	}
	if st.ReaderDB() == nil || st.ReaderDB() == st.WriterDB() {
		t.Fatal("ReaderDB must be a distinct query_only pool")
	}
	var readerQ, writerQ int
	if err := st.ReaderDB().QueryRowContext(ctx, "PRAGMA query_only").Scan(&readerQ); err != nil || readerQ != 1 {
		t.Fatalf("reader query_only=%d err=%v, want 1", readerQ, err)
	}
	if err := st.WriterDB().QueryRowContext(ctx, "PRAGMA query_only").Scan(&writerQ); err != nil || writerQ != 0 {
		t.Fatalf("writer query_only=%d err=%v, want 0", writerQ, err)
	}
	if _, err := st.ReaderDB().ExecContext(ctx, "CREATE TABLE cov_probe (id INTEGER)"); err == nil {
		t.Fatal("reader pool must reject writes (query_only)")
	}
	if err := verifyReaderPragmas(ctx, st.ReaderDB()); err != nil {
		t.Fatalf("verifyReaderPragmas(reader): %v", err)
	}
	if err := verifyReaderPragmas(ctx, st.WriterDB()); err == nil || !strings.Contains(err.Error(), "query_only") {
		t.Fatalf("verifyReaderPragmas(writer): want query_only error, got %v", err)
	}
	if err := verifyWALPragmas(ctx, st.WriterDB()); err != nil {
		t.Fatalf("verifyWALPragmas(writer): %v", err)
	}
	// Zero-value store falls back to the writer pool in readExec.
	zero := &Store{db: st.WriterDB()}
	if _, err := zero.readExec().ExecContext(ctx, "CREATE TABLE cov_fallback (id INTEGER)"); err != nil {
		t.Fatalf("zero-value readExec must fall back to writer: %v", err)
	}
	if _, err := st.readExec().ExecContext(ctx, "CREATE TABLE cov_reader_reject (id INTEGER)"); err == nil {
		t.Fatal("readExec on a split store must route to the query_only reader")
	}
}

func TestVerifyPragmasErrorBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	memDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open memory db: %v", err)
	}
	defer func() { _ = memDB.Close() }()
	if err := verifyWALPragmas(ctx, memDB); err == nil || !strings.Contains(err.Error(), "journal_mode=wal") {
		t.Fatalf("verifyWALPragmas(memory): want journal_mode error, got %v", err)
	}

	closedPath := filepath.Join(t.TempDir(), "closed.db")
	closedStore, err := Open(ctx, Config{DBPath: closedPath})
	if err != nil {
		t.Fatalf("Open closed-fixture: %v", err)
	}
	if err := closedStore.Close(); err != nil {
		t.Fatalf("Close fixture: %v", err)
	}
	if err := verifyReaderPragmas(ctx, closedStore.WriterDB()); err == nil || !strings.Contains(err.Error(), "reader read PRAGMA foreign_keys") {
		t.Fatalf("verifyReaderPragmas(closed): want pragma read error, got %v", err)
	}
	if _, err := closedStore.BeginTx(ctx); err == nil || !strings.Contains(err.Error(), "begin tx") {
		t.Fatalf("BeginTx on closed store: want begin tx error, got %v", err)
	}
}

func TestSetAuditSinkAndOpenValidationBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openTempStore(t, nil)

	if err := st.SetAuditSink(nil); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("SetAuditSink(nil): %v", err)
	}
	if err := st.SetAuditSink(covPlainSink{}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("SetAuditSink(plain): %v", err)
	}
	txSink := covTxSink{}
	if err := st.SetAuditSink(txSink); err != nil {
		t.Fatalf("SetAuditSink(tx): %v", err)
	}
	if got := st.Audit(); got != port.AuditSink(txSink) {
		t.Fatalf("Audit() = %T, want the attached Tx sink", got)
	}

	if _, err := Open(ctx, Config{DBPath: ""}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("Open empty path: %v", err)
	}
	if _, err := Open(ctx, Config{DBPath: ":memory:"}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("Open memory path: %v", err)
	}
	badSinkPath := filepath.Join(t.TempDir(), "badsink.db")
	if _, err := Open(ctx, Config{DBPath: badSinkPath, AuditSink: covPlainSink{}}); err == nil || !strings.Contains(err.Error(), "TxAuditSink") {
		t.Fatalf("Open plain sink: want TxAuditSink error, got %v", err)
	}

	sizedPath := filepath.Join(t.TempDir(), "sized.db")
	sized, err := Open(ctx, Config{DBPath: sizedPath, ReaderMaxOpenConns: 2})
	if err != nil {
		t.Fatalf("Open sized reader: %v", err)
	}
	defer func() { _ = sized.Close() }()
	if got := sized.ReaderDB().Stats().MaxOpenConnections; got != 2 {
		t.Fatalf("reader MaxOpenConnections=%d, want 2", got)
	}
}

func TestBatcherValidationBranchesAndBackupExists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openTempStore(t, nil)
	db := st.RawDB()

	if _, err := NewWriteBatcher(nil, "INSERT INTO t (id) VALUES (?)", 1, BatcherConfig{}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil db batcher: %v", err)
	}
	if _, err := NewWriteBatcher(db, "INSERT INTO t (id) VALUES (?)", -1, BatcherConfig{}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("negative argCount batcher: %v", err)
	}
	if _, err := NewWriteBatcher(db, "INSERT INTO t (id, v) VALUES (?, ?)", 1, BatcherConfig{}); err == nil || !strings.Contains(err.Error(), "placeholder count") {
		t.Fatalf("placeholder mismatch batcher: %v", err)
	}
	if _, err := NewWriteBatcher(db, "UPDATE t SET v = ? WHERE id = ?", 2, BatcherConfig{}); err == nil || !strings.Contains(err.Error(), "single-row INSERT") {
		t.Fatalf("non-insert batcher: %v", err)
	}

	var nb *WriteBatcher
	if err := nb.Submit(ctx, 1); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil batcher submit: %v", err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE cov_batch (id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatalf("create cov_batch: %v", err)
	}
	batcher, err := NewWriteBatcher(db, "INSERT INTO cov_batch (id, v) VALUES (?, ?)", 2, BatcherConfig{Capacity: 8})
	if err != nil {
		t.Fatalf("NewWriteBatcher: %v", err)
	}
	defer func() { _ = batcher.Close() }()
	if err := batcher.Submit(ctx, 1); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("wrong arg count submit: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "existing-backup.db")
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if err := writeCovFile(t, dest); err != nil {
		t.Fatalf("write dest fixture: %v", err)
	}
	if err := st.BackupTo(ctx, dest); !errors.Is(err, port.ErrAlreadyExists) {
		t.Fatalf("BackupTo existing dest: want ErrAlreadyExists, got %v", err)
	}
}

func writeCovFile(t *testing.T, path string) error {
	t.Helper()
	return os.WriteFile(path, []byte("exists"), 0o600)
}
