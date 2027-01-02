// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Production-wiring regression coverage for TP-IMP-0084-FINDING-001:
// serve.go wires the staging store to the validating DB audit logger
// (audit.NewLogger), which rejects empty actor_id. The store must
// attribute its own transitions to a non-empty system actor when the
// caller context carries no AuditActor (the data-plane norm), and the
// audit append must join the transition transaction so a failed audit
// can never leave committed state behind a 500.

package staging_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// openAuditTestDB opens a migrated sqlite DB with one org/project,
// without a staging store, so each test can wire the store exactly
// as serve.go does: real audit.NewLogger over the same DB.
func openAuditTestDB(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{nowMs: 1_700_000_000_000}
	dbPath := filepath.Join(t.TempDir(), "staging.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: func() int64 { return f.nowMs }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "stage-org", DisplayName: "Stage Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "stage-proj", DisplayName: "Stage Proj"})
	if err != nil {
		t.Fatal(err)
	}
	f.db, f.orgID, f.projID = st, org.ID, proj.ID
	return f
}

// wireAuditedStore builds the production-shaped staging store on the
// fixture DB with sink as its audit sink (serve.go: Audit: auditLog).
func (f *fixture) wireAuditedStore(t *testing.T, sink port.AuditSink) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := staging.NewStore(staging.Config{
		DB: f.db.RawDB(), Dialect: port.DialectSQLite,
		RootDir: filepath.Join(t.TempDir(), "staged-audited"),
		Wrapper: &fakeWrapper{db: f.db.RawDB(), key: key},
		Audit:   sink,
		NowMs:   func() int64 { return f.nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f.store = store
}

func (f *fixture) realAuditLogger(t *testing.T) *audit.Logger {
	t.Helper()
	logger, err := audit.NewLogger(audit.LoggerConfig{DB: f.db.RawDB(), NowMs: func() int64 { return f.nowMs }})
	if err != nil {
		t.Fatal(err)
	}
	return logger
}

// stageScanning uploads data and finishes the session, leaving the
// file in DLP_SCANNING ready for a MarkReady/Quarantine transition.
func (f *fixture) stageScanning(t *testing.T, data []byte) *staging.FileRecord {
	t.Helper()
	ctx := context.Background()
	sess, rec, err := f.store.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "input.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: int64(len(data)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	return rec
}

func queryAuditActor(t *testing.T, f *fixture, eventType, targetID string) (kind, id, entry string) {
	t.Helper()
	err := f.db.RawDB().QueryRow(
		`SELECT actor_kind, actor_id, entry_point FROM audit_events WHERE event_type = ? AND target_id = ? ORDER BY rowid DESC LIMIT 1`,
		eventType, targetID,
	).Scan(&kind, &id, &entry)
	if err != nil {
		t.Fatalf("audit row for %s/%s: %v", eventType, targetID, err)
	}
	return kind, id, entry
}

func TestStagingAuditRealLoggerSystemActorFallback(t *testing.T) {
	ctx := context.Background()
	data := []byte("clean staged payload for audit-actor regression\n")
	sum := sha256.Sum256(data)

	f := openAuditTestDB(t)
	f.wireAuditedStore(t, f.realAuditLogger(t))

	// Clean upload: MarkReady must succeed under the validating
	// logger with no AuditActor in ctx, attributed to the store's
	// system actor — never a 500 behind committed READY state.
	rec := f.stageScanning(t, data)
	if err := f.store.MarkReady(ctx, f.scope(), rec.ID, "text/plain", hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("MarkReady under real audit logger: %v", err)
	}
	got, err := f.store.Get(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != staging.StateReady {
		t.Fatalf("state = %s, want READY", got.State)
	}
	kind, id, entry := queryAuditActor(t, f, "staged_file.ready", rec.ID)
	if kind != "SYSTEM" || id != "staging_store" || entry != "data_plane_guard" {
		t.Fatalf("ready audit actor = %s/%s entry=%s, want SYSTEM/staging_store entry=data_plane_guard", kind, id, entry)
	}

	// DLP-denied upload: Quarantine must succeed the same way so the
	// handler can surface canonical 422 staged_file_dlp_quarantined.
	rec2 := f.stageScanning(t, data)
	if err := f.store.Quarantine(ctx, f.scope(), rec2.ID); err != nil {
		t.Fatalf("Quarantine under real audit logger: %v", err)
	}
	got2, err := f.store.Get(ctx, f.scope(), rec2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.State != staging.StateQuarantinedDLP {
		t.Fatalf("state = %s, want QUARANTINED_DLP", got2.State)
	}
	kind, id, _ = queryAuditActor(t, f, "staged_file.quarantined", rec2.ID)
	if kind != "SYSTEM" || id != "staging_store" {
		t.Fatalf("quarantined audit actor = %s/%s, want SYSTEM/staging_store", kind, id)
	}

	// Background expiry path (cleaner ctx carries no request actor):
	// BeginExpiring + Shred must attribute to the system actor too.
	if _, err := f.store.BeginExpiring(ctx, f.scope(), rec.ID); err != nil {
		t.Fatalf("BeginExpiring: %v", err)
	}
	if err := f.store.Shred(ctx, f.scope(), rec.ID); err != nil {
		t.Fatalf("Shred under real audit logger: %v", err)
	}
	kind, id, _ = queryAuditActor(t, f, "staged_file.shredded", rec.ID)
	if kind != "SYSTEM" || id != "staging_store" {
		t.Fatalf("shredded audit actor = %s/%s, want SYSTEM/staging_store", kind, id)
	}
}

func TestStagingAuditContextActorPreserved(t *testing.T) {
	f := openAuditTestDB(t)
	f.wireAuditedStore(t, f.realAuditLogger(t))

	data := []byte("clean staged payload for ctx actor preservation\n")
	sum := sha256.Sum256(data)
	rec := f.stageScanning(t, data)
	actorCtx := port.WithAuditActor(context.Background(), port.AuditActor{
		ActorKind: "PRINCIPAL", ActorID: "usr_audit_actor_test", EntryPoint: port.AuditEntryPointAdminAPI,
	})
	if err := f.store.MarkReady(actorCtx, f.scope(), rec.ID, "text/plain", hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("MarkReady with ctx actor: %v", err)
	}
	kind, id, _ := queryAuditActor(t, f, "staged_file.ready", rec.ID)
	if kind != "PRINCIPAL" || id != "usr_audit_actor_test" {
		t.Fatalf("audit actor = %s/%s, want PRINCIPAL/usr_audit_actor_test preserved from ctx", kind, id)
	}
}

// failingTxAuditSink delegates Append to the real logger but fails
// every transactional append, simulating a DB audit failure inside
// the transition transaction.
type failingTxAuditSink struct {
	*audit.Logger
	err error
}

func (s failingTxAuditSink) AppendTx(_ context.Context, _ *sql.Tx, _ port.AuditEvent) error {
	return s.err
}

func TestStagingAuditFailureRollsBackTransition(t *testing.T) {
	ctx := context.Background()
	f := openAuditTestDB(t)
	sentinel := errors.New("forced audit append failure")
	f.wireAuditedStore(t, failingTxAuditSink{Logger: f.realAuditLogger(t), err: sentinel})

	data := []byte("clean staged payload for audit rollback\n")
	sum := sha256.Sum256(data)
	rec := f.stageScanning(t, data)
	if err := f.store.MarkReady(ctx, f.scope(), rec.ID, "text/plain", hex.EncodeToString(sum[:])); !errors.Is(err, sentinel) {
		t.Fatalf("MarkReady err = %v, want forced audit failure", err)
	}
	got, gerr := f.store.Get(ctx, f.scope(), rec.ID)
	if gerr != nil {
		t.Fatal(gerr)
	}
	if got.State != staging.StateDLPScanning {
		t.Fatalf("state = %s after audit failure, want DLP_SCANNING (rollback, no committed READY behind the error)", got.State)
	}
	var n int
	if err := f.db.RawDB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE event_type = 'staged_file.ready' AND target_id = ?`, rec.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("staged_file.ready audit rows = %d after failed append, want 0", n)
	}
}
