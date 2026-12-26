// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package staging_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

// fakeWrapper is a test DEKWrapper: AES-256-GCM under a static test key.
// It seeds the project_encryption_keys FK parent rows with dummy blobs so
// tenant_staged_files inserts satisfy foreign keys.
type fakeWrapper struct {
	db  *sql.DB
	key []byte
}

func (w *fakeWrapper) ensurePEK(ctx context.Context, orgID, projectID string, now int64) error {
	db := w.db
	if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, created_at_ms, rotated_at_ms) VALUES (?, 'kek-test', X'00', X'00', ?, ?)`, orgID, now, now); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, created_at_ms, rotated_at_ms) VALUES (?, ?, X'00', X'00', ?, ?)`, orgID, projectID, now, now)
	return err
}

func (w *fakeWrapper) WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) ([]byte, int64, error) {
	if err := w.ensurePEK(ctx, orgID, projectID, 1_700_000_000_000); err != nil {
		return nil, 0, err
	}
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, 0, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, 0, err
	}
	aad := []byte("test-wrap:" + orgID + ":" + projectID + ":" + fileID)
	return gcm.Seal(nil, nil, fileDEK, aad), 1, nil
}

func (w *fakeWrapper) UnwrapFileDEK(_ context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	aad := []byte("test-wrap:" + orgID + ":" + projectID + ":" + fileID)
	return gcm.Open(nil, nil, wrapped, aad)
}

type fixture struct {
	store  *staging.Store
	db     *sqlite.Store
	orgID  string
	projID string
	nowMs  int64
}

func newFixture(t *testing.T) *fixture {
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
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		RootDir: filepath.Join(t.TempDir(), "staged"),
		Wrapper: &fakeWrapper{db: st.RawDB(), key: key},
		NowMs:   func() int64 { return f.nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f.store, f.db, f.orgID, f.projID = store, st, org.ID, proj.ID
	return f
}

func (f *fixture) scope() staging.Scope { return staging.Scope{OrgID: f.orgID, ProjectID: f.projID} }

func (f *fixture) uploadReady(t *testing.T, data []byte) *staging.FileRecord {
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
	sum := sha256.Sum256(data)
	if err := f.store.MarkReady(ctx, f.scope(), rec.ID, "application/x-ndjson", hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Get(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestStagedRoundTripMultiChunkAndTamper(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := bytes.Repeat([]byte("0123456789abcdef"), 12_000) // 192,000 bytes = 3 frames
	data[65530] = 'X'                                        // near first frame boundary
	rec := f.uploadReady(t, data)
	if rec.State != staging.StateReady || rec.ChunkCount != 3 {
		t.Fatalf("state/chunks = %s/%d, want READY/3", rec.State, rec.ChunkCount)
	}
	rc, _, err := f.store.OpenPlaintext(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, data) {
		t.Fatalf("round trip mismatch: got %d bytes want %d", len(out), len(data))
	}

	// Frame swap must fail AAD authentication.
	rec2 := f.uploadReady(t, data)
	path := filepath.Join(f.store.RootDir(), f.orgID, f.projID, rec2.ID+".tstage")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	frameTotal := func(b []byte) int {
		return 4 + int(binary.BigEndian.Uint32(b[:4])) + 12 + 16
	}
	t0 := frameTotal(raw)
	frame0 := raw[:t0]
	rest := raw[t0:]
	if len(rest) < 4 {
		t.Fatal("second frame missing")
	}
	t1 := frameTotal(rest)
	frame1 := rest[:t1]
	swapped := append(append([]byte{}, frame1...), frame0...)
	swapped = append(swapped, rest[t1:]...)
	if err := os.WriteFile(path, swapped, 0o600); err != nil {
		t.Fatal(err)
	}
	rc2, _, err := f.store.OpenPlaintext(ctx, f.scope(), rec2.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, rerr := io.ReadAll(rc2)
	_ = rc2.Close()
	if !errors.Is(rerr, staging.ErrIntegrity) {
		t.Fatalf("swap read err = %v, want ErrIntegrity", rerr)
	}

	// Truncation (drop final frame) must fail closed, not EOF-clean.
	rec3 := f.uploadReady(t, data)
	path3 := filepath.Join(f.store.RootDir(), f.orgID, f.projID, rec3.ID+".tstage")
	raw3, err := os.ReadFile(path3)
	if err != nil {
		t.Fatal(err)
	}
	// Chop the last 40 bytes (inside final empty frame + tail of frame 2).
	if err := os.WriteFile(path3, raw3[:len(raw3)-40], 0o600); err != nil {
		t.Fatal(err)
	}
	rc3, _, err := f.store.OpenPlaintext(ctx, f.scope(), rec3.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, rerr = io.ReadAll(rc3)
	_ = rc3.Close()
	if !errors.Is(rerr, staging.ErrIntegrity) {
		t.Fatalf("truncation read err = %v, want ErrIntegrity", rerr)
	}
}

func TestCrossProjectGetIsNotFoundAndQuarantineWipes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rec := f.uploadReady(t, []byte("hello"))
	other := staging.Scope{OrgID: f.orgID, ProjectID: "prj_doesnotexist01"}
	if _, err := f.store.Get(ctx, other, rec.ID); !errors.Is(err, staging.ErrNotFound) {
		t.Fatalf("cross-project get err = %v, want ErrNotFound", err)
	}
	// Quarantine from DLP_SCANNING wipes chunks; content then unusable.
	sess, rec2, err := f.store.BeginUpload(ctx, f.scope(), staging.UploadMeta{Filename: "b.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Quarantine(ctx, f.scope(), rec2.ID); err != nil {
		t.Fatal(err)
	}
	qpath := filepath.Join(f.store.RootDir(), f.orgID, f.projID, rec2.ID+".tstage")
	if _, err := os.Stat(qpath); !os.IsNotExist(err) {
		t.Fatalf("quarantined chunk file still exists (stat err=%v)", err)
	}
	if _, _, err := f.store.OpenPlaintext(ctx, f.scope(), rec2.ID); !errors.Is(err, staging.ErrQuarantinedUnusable) {
		t.Fatalf("quarantined open err = %v, want ErrQuarantinedUnusable", err)
	}
}

func TestQuotaAndTooLargeRejectedPreWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Tiny quota store over same DB.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	small, err := staging.NewStore(staging.Config{
		DB: f.db.RawDB(), Dialect: port.DialectSQLite,
		RootDir:             filepath.Join(t.TempDir(), "small"),
		Wrapper:             &fakeWrapper{db: f.db.RawDB(), key: key},
		NowMs:               func() int64 { return f.nowMs },
		PerTenantQuotaBytes: 1024, GlobalQuotaBytes: 1 << 30,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 30, 1 << 31, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = small.Close() })
	if _, _, err := small.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "big.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 2048,
	}); !errors.Is(err, staging.ErrQuotaExceeded) {
		t.Fatalf("quota err = %v, want ErrQuotaExceeded", err)
	}
	if _, _, err := small.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "huge.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: staging.MaxFileBytesDefault + 1,
	}); !errors.Is(err, staging.ErrFileTooLarge) {
		t.Fatalf("too-large err = %v, want ErrFileTooLarge", err)
	}
}

func TestResumableAppendAndOffsetGuard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, rec, err := f.store.BeginUpload(ctx, f.scope(), staging.UploadMeta{Filename: "r.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AppendSegment(ctx, f.scope(), rec.ID, 7, []byte("x"), false); !errors.Is(err, staging.ErrOffsetMismatch) {
		t.Fatalf("bad offset err = %v, want ErrOffsetMismatch", err)
	}
	if _, err := f.store.AppendSegment(ctx, f.scope(), rec.ID, 0, []byte("part-one-"), false); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.AppendSegment(ctx, f.scope(), rec.ID, 1, []byte("part-two"), true)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != staging.StateDLPScanning {
		t.Fatalf("state after final segment = %s, want DLP_SCANNING", got.State)
	}
	sum := sha256.Sum256([]byte("part-one-part-two"))
	if err := f.store.MarkReady(ctx, f.scope(), rec.ID, "text/plain", hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	rc, _, err := f.store.OpenPlaintext(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(out) != "part-one-part-two" {
		t.Fatalf("resumed content = %q err=%v", out, err)
	}
}

func TestSweepExpiredShredsAndPurges(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rec := f.uploadReady(t, []byte("expire-me"))
	if err := f.store.RecordUpstreamRefs(ctx, f.scope(), rec.ID, []string{"file-upstream-1"}); err != nil {
		t.Fatal(err)
	}
	f.nowMs += 8 * 24 * 60 * 60 * 1000 // past 7d default TTL
	var purged []string
	purger := staging.PurgerFunc(func(_ context.Context, _, _, _ string, refs []string) error {
		purged = append(purged, refs...)
		return nil
	})
	n, err := f.store.SweepExpired(ctx, f.nowMs, 10, purger)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(purged) != 1 || purged[0] != "file-upstream-1" {
		t.Fatalf("sweep n=%d purged=%v, want 1/[file-upstream-1]", n, purged)
	}
	got, err := f.store.Get(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != staging.StateShreddedDeleted {
		t.Fatalf("state = %s, want SHREDDED_DELETED", got.State)
	}
	if !strings.Contains(rec.ID, "fil_") {
		t.Fatalf("id %q missing fil_ prefix", rec.ID)
	}
}

// SA C1 / CR C1 regression: ReaderAt must be idempotent — repeated and
// backward reads return identical bytes (the served cache is never
// zeroized under the reader).
func TestReaderAtIdempotentDoubleRead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := bytes.Repeat([]byte("0123456789abcdef"), 200) // 3200 B
	rec := f.uploadReady(t, data)
	ra, size, _, err := f.store.OpenPlaintextAt(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ra.Close() }()
	if size != int64(len(data)) {
		t.Fatalf("size = %d, want %d", size, len(data))
	}
	readAt := func(off int64, n int) []byte {
		buf := make([]byte, n)
		m, rerr := ra.ReadAt(buf, off)
		if rerr != nil && rerr != io.EOF {
			t.Fatal(rerr)
		}
		return buf[:m]
	}
	first := readAt(0, 512)
	second := readAt(0, 512)
	if !bytes.Equal(first, second) || !bytes.Equal(first, data[:512]) {
		t.Fatalf("double read at 0 differs")
	}
	tail := readAt(3000, 200)
	back := readAt(0, 512)
	if !bytes.Equal(tail, data[3000:3200]) || !bytes.Equal(back, data[:512]) {
		t.Fatalf("backward re-read corrupted")
	}
}

// SA H1 regression: unknown-size resumable growth is quota-checked
// pre-write; a rejected segment leaves offsets untouched.
func TestGrowthQuotaAppendRejectedPreWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	small, err := staging.NewStore(staging.Config{
		DB: f.db.RawDB(), Dialect: port.DialectSQLite,
		RootDir:             filepath.Join(t.TempDir(), "small2"),
		Wrapper:             &fakeWrapper{db: f.db.RawDB(), key: key},
		NowMs:               func() int64 { return f.nowMs },
		PerTenantQuotaBytes: 4096, GlobalQuotaBytes: 1 << 30,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 30, 1 << 31, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = small.Close() })
	_, rec, err := small.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "g.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := small.AppendSegment(ctx, f.scope(), rec.ID, 0, bytes.Repeat([]byte("x"), 8192), false); !errors.Is(err, staging.ErrQuotaExceeded) {
		t.Fatalf("oversize append err = %v, want ErrQuotaExceeded", err)
	}
	got, err := small.Get(ctx, f.scope(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ChunkCount != 0 {
		t.Fatalf("chunk_count after rejected append = %d, want 0", got.ChunkCount)
	}
	if _, err := small.AppendSegment(ctx, f.scope(), rec.ID, 0, []byte("small"), false); err != nil {
		t.Fatalf("fitting append after rejection: %v", err)
	}
}

// CR C2 regression: a failed upstream purge leaves the row EXPIRING;
// the next sweep must retry it (EXPIRING is a sweep candidate).
func TestSweepPurgeRetryAcrossSweeps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rec := f.uploadReady(t, []byte("retry-me"))
	if err := f.store.RecordUpstreamRefs(ctx, f.scope(), rec.ID, []string{"file-up-9"}); err != nil {
		t.Fatal(err)
	}
	f.nowMs += 8 * 24 * 60 * 60 * 1000
	failPurger := staging.PurgerFunc(func(context.Context, string, string, string, []string) error {
		return errors.New("upstream unavailable")
	})
	n, err := f.store.SweepExpired(ctx, f.nowMs, 10, failPurger)
	if err != nil || n != 0 {
		t.Fatalf("failing sweep n=%d err=%v, want 0/nil", n, err)
	}
	got, _ := f.store.Get(ctx, f.scope(), rec.ID)
	if got.State != staging.StateExpiring {
		t.Fatalf("state after failed purge = %s, want EXPIRING", got.State)
	}
	okPurger := staging.PurgerFunc(func(context.Context, string, string, string, []string) error { return nil })
	n, err = f.store.SweepExpired(ctx, f.nowMs, 10, okPurger)
	if err != nil || n != 1 {
		t.Fatalf("retry sweep n=%d err=%v, want 1/nil", n, err)
	}
	got, _ = f.store.Get(ctx, f.scope(), rec.ID)
	if got.State != staging.StateShreddedDeleted {
		t.Fatalf("state after retry = %s, want SHREDDED_DELETED", got.State)
	}
}

// CR R6 regression: UploadSession.Close releases the quota
// reservation (CreateUpload discards its session per call).
func TestSessionCloseReleasesReservation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	small, err := staging.NewStore(staging.Config{
		DB: f.db.RawDB(), Dialect: port.DialectSQLite,
		RootDir:             filepath.Join(t.TempDir(), "small3"),
		Wrapper:             &fakeWrapper{db: f.db.RawDB(), key: key},
		NowMs:               func() int64 { return f.nowMs },
		PerTenantQuotaBytes: 4096, GlobalQuotaBytes: 1 << 30,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 30, 1 << 31, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = small.Close() })
	sess, _, err := small.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "a.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 3000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := small.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "b.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 3000,
	}); err != nil {
		t.Fatalf("second BeginUpload after Close: %v (reservation leaked)", err)
	}
}

// CR R9: quarantined files are deletable (QUARANTINED_DLP -> EXPIRING).
// CR N2: quarantined rows surface ErrQuarantinedUnusable from the
// random-access openers (state checked before DEK unwrap).
func TestOpenAtQuarantinedReturnsErrQuarantinedUnusable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sess, rec, err := f.store.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "q.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Quarantine(ctx, f.scope(), rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.store.OpenPlaintextAt(ctx, f.scope(), rec.ID); !errors.Is(err, staging.ErrQuarantinedUnusable) {
		t.Fatalf("OpenPlaintextAt quarantined err = %v, want ErrQuarantinedUnusable", err)
	}
	if _, _, err := f.store.OpenScanHandle(ctx, f.scope(), rec.ID); !errors.Is(err, staging.ErrQuarantinedUnusable) {
		t.Fatalf("OpenScanHandle quarantined err = %v, want ErrQuarantinedUnusable", err)
	}
}

func TestQuarantinedFileDeletable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sess, rec, err := f.store.BeginUpload(ctx, f.scope(), staging.UploadMeta{
		Filename: "q.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Quarantine(ctx, f.scope(), rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.BeginExpiring(ctx, f.scope(), rec.ID); err != nil {
		t.Fatalf("BeginExpiring quarantined: %v", err)
	}
	if err := f.store.Shred(ctx, f.scope(), rec.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := f.store.Get(ctx, f.scope(), rec.ID)
	if got.State != staging.StateShreddedDeleted {
		t.Fatalf("state = %s, want SHREDDED_DELETED", got.State)
	}
}

type fakeRefChecker struct{ active bool }

func (c *fakeRefChecker) HasActiveReferences(context.Context, staging.Scope, string) (bool, error) {
	return c.active, nil
}

// CR R8: active-reference fence blocks BeginExpiring and sweep shred.
func TestReferenceFenceBlocksExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rec := f.uploadReady(t, []byte("fenced"))
	checker := &fakeRefChecker{active: true}
	f.store.SetReferenceChecker(checker)
	if _, err := f.store.BeginExpiring(ctx, f.scope(), rec.ID); !errors.Is(err, staging.ErrFileReferenced) {
		t.Fatalf("BeginExpiring fenced err = %v, want ErrFileReferenced", err)
	}
	f.nowMs += 8 * 24 * 60 * 60 * 1000
	n, err := f.store.SweepExpired(ctx, f.nowMs, 10, nil)
	if err != nil || n != 0 {
		t.Fatalf("fenced sweep n=%d err=%v, want 0/nil", n, err)
	}
	got, _ := f.store.Get(ctx, f.scope(), rec.ID)
	if got.State != staging.StateReady {
		t.Fatalf("fenced state = %s, want READY retained", got.State)
	}
	checker.active = false
	n, err = f.store.SweepExpired(ctx, f.nowMs, 10, nil)
	if err != nil || n != 1 {
		t.Fatalf("unfenced sweep n=%d err=%v, want 1/nil", n, err)
	}
}
