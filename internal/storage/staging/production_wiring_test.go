// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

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

// TP-IMP-0084-FINDING-001 regression (PAND-177): production wiring
// pairs the staging store with the validating DB audit logger
// (audit.NewLogger, as in serve.go). The store must never send an
// empty ActorID to that logger: with no per-request actor on ctx
// the defined system-actor fallback engages, and a per-request
// AuditActor is recorded verbatim. A DB-logger rejection must roll
// the state transition back with the audit append, never leave
// committed state diverging from the returned status.

type dbLoggerFixture struct {
	store  *staging.Store
	db     *sqlite.Store
	orgID  string
	projID string
}

func newDBLoggerFixture(t *testing.T, makeSink func(raw *sql.DB) port.AuditSink) *dbLoggerFixture {
	t.Helper()
	ctx := context.Background()
	nowMs := int64(1_700_000_000_000)
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "staging-prod.db"),
		NowMs:  func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "prod-org", DisplayName: "Prod Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "prod-proj", DisplayName: "Prod Proj"})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		RootDir: filepath.Join(t.TempDir(), "staged"),
		Wrapper: &fakeWrapper{db: st.RawDB(), key: key},
		Audit:   makeSink(st.RawDB()),
		NowMs:   func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &dbLoggerFixture{store: store, db: st, orgID: org.ID, projID: proj.ID}
}

func dbLoggerSink(nowMs func() int64) func(*sql.DB) port.AuditSink {
	return func(raw *sql.DB) port.AuditSink {
		logger, err := audit.NewLogger(audit.LoggerConfig{DB: raw, NowMs: nowMs})
		if err != nil {
			panic(err)
		}
		return logger
	}
}

func (f *dbLoggerFixture) scope() staging.Scope {
	return staging.Scope{OrgID: f.orgID, ProjectID: f.projID}
}

func (f *dbLoggerFixture) uploadScanning(t *testing.T, data []byte) string {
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
	return rec.ID
}

func (f *dbLoggerFixture) auditRow(t *testing.T, fileID, eventType string) (actorKind, actorID string) {
	t.Helper()
	err := f.db.RawDB().QueryRowContext(context.Background(),
		`SELECT actor_kind, actor_id FROM audit_events WHERE target_id = ? AND event_type = ? ORDER BY seq_no DESC LIMIT 1`,
		fileID, eventType).Scan(&actorKind, &actorID)
	if err != nil {
		t.Fatalf("audit row for %s %s: %v", eventType, fileID, err)
	}
	return actorKind, actorID
}

func TestProductionWiringMarkReadyQuarantineShredUnderDBLogger(t *testing.T) {
	ctx := context.Background()
	nowMs := int64(1_700_000_000_000)
	f := newDBLoggerFixture(t, dbLoggerSink(func() int64 { return nowMs }))
	store := f.store

	ready := func(id string, c context.Context) error {
		sum := sha256.Sum256([]byte("clean-line\n"))
		return store.MarkReady(c, f.scope(), id, "application/x-ndjson", hex.EncodeToString(sum[:]))
	}

	// Clean file with NO per-request actor: the system-actor fallback
	// must let the validating logger accept the event.
	cleanID := f.uploadScanning(t, []byte("clean-line\n"))
	if err := ready(cleanID, ctx); err != nil {
		t.Fatalf("MarkReady under DB logger (no actor): %v", err)
	}
	rec, err := store.Get(ctx, f.scope(), cleanID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != staging.StateReady {
		t.Fatalf("state after MarkReady = %s, want READY", rec.State)
	}
	if kind, id := f.auditRow(t, cleanID, "staged_file.ready"); kind != "SYSTEM" || id != "staging_store" {
		t.Fatalf("ready audit actor = %s/%s, want SYSTEM/staging_store fallback", kind, id)
	}

	// DLP-denied file: quarantine under the DB logger.
	deniedID := f.uploadScanning(t, []byte("denied-line\n"))
	if err := store.Quarantine(ctx, f.scope(), deniedID); err != nil {
		t.Fatalf("Quarantine under DB logger (no actor): %v", err)
	}
	rec, err = store.Get(ctx, f.scope(), deniedID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != staging.StateQuarantinedDLP {
		t.Fatalf("state after Quarantine = %s, want QUARANTINED_DLP", rec.State)
	}
	if kind, id := f.auditRow(t, deniedID, "staged_file.quarantined"); kind != "SYSTEM" || id != "staging_store" {
		t.Fatalf("quarantined audit actor = %s/%s, want SYSTEM/staging_store fallback", kind, id)
	}

	// Shred the READY file (the cleaner/Delete path also runs with a
	// background context carrying no actor).
	if _, err := store.BeginExpiring(ctx, f.scope(), cleanID); err != nil {
		t.Fatal(err)
	}
	if err := store.Shred(ctx, f.scope(), cleanID); err != nil {
		t.Fatalf("Shred under DB logger (no actor): %v", err)
	}
	if kind, id := f.auditRow(t, cleanID, "staged_file.shredded"); kind != "SYSTEM" || id != "staging_store" {
		t.Fatalf("shredded audit actor = %s/%s, want SYSTEM/staging_store fallback", kind, id)
	}

	// Per-request actor (data-plane authenticator injection) is
	// recorded verbatim instead of the fallback.
	actorCtx := port.WithAuditActor(ctx, port.AuditActor{
		ActorKind: "VIRTUAL_KEY", ActorID: "vky_actor_1",
		EntryPoint: port.AuditEntryPointDataPlaneGuard,
	})
	attributedID := f.uploadScanning(t, []byte("attributed-line\n"))
	if err := ready(attributedID, actorCtx); err != nil {
		t.Fatalf("MarkReady under DB logger (request actor): %v", err)
	}
	if kind, id := f.auditRow(t, attributedID, "staged_file.ready"); kind != "VIRTUAL_KEY" || id != "vky_actor_1" {
		t.Fatalf("ready audit actor = %s/%s, want VIRTUAL_KEY/vky_actor_1", kind, id)
	}
}

// failingTxSink rejects every append, modelling a DB logger that
// refuses the event. It implements TxAuditSink like audit.Logger.
type failingTxSink struct{}

func (failingTxSink) Append(context.Context, port.AuditEvent) error {
	return errors.New("audit sink unavailable")
}

func (failingTxSink) AppendTx(context.Context, *sql.Tx, port.AuditEvent) error {
	return errors.New("audit sink unavailable")
}

func TestProductionWiringAuditFailureRollsBackTransition(t *testing.T) {
	ctx := context.Background()
	f := newDBLoggerFixture(t, func(*sql.DB) port.AuditSink { return failingTxSink{} })
	fileID := f.uploadScanning(t, []byte("clean-line\n"))
	sum := sha256.Sum256([]byte("clean-line\n"))
	err := f.store.MarkReady(ctx, f.scope(), fileID, "application/x-ndjson", hex.EncodeToString(sum[:]))
	if err == nil {
		t.Fatal("MarkReady with rejecting audit sink = nil error, want failure")
	}
	// Fail-closed atomicity: the READY transition must have rolled
	// back with the rejected audit append — no silent divergence
	// between committed state and the returned status.
	rec, gerr := f.store.Get(ctx, f.scope(), fileID)
	if gerr != nil {
		t.Fatal(gerr)
	}
	if rec.State != staging.StateDLPScanning {
		t.Fatalf("state after rejected audit = %s, want DLP_SCANNING (rolled back)", rec.State)
	}
}
