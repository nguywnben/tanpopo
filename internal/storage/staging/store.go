// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package staging

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Config configures a Store.
type Config struct {
	DB      *sql.DB
	Dialect port.Dialect
	// RootDir is the quota-bounded staging root (Mode A local FS).
	RootDir string
	Wrapper DEKWrapper
	Audit   port.AuditSink
	NowMs   func() int64

	MaxFileBytes        int64
	MaxChunks           int64
	PerTenantQuotaBytes int64
	GlobalQuotaBytes    int64
	DefaultTTLMs        int64
	MinFreeBytes        int64
	FreeSpaceFunc       func(dir string) (freeBytes, totalBytes int64, err error)
	// ReferenceChecker fences BeginExpiring/SweepExpired while a
	// non-terminal batch references the file. Nil disables the fence.
	ReferenceChecker ReferenceChecker
}

// Store is a LocalQuotaStagingStore (ADR-CAND-25 Mode A): chunks confined
// under one os.Root, quota reserved pre-write, free-space headroom guarded
// so SQLite WAL commits are never starved (TENS-T03-05).
type Store struct {
	db      *sql.DB
	dialect port.Dialect
	root    *os.Root
	rootDir string
	wrapper DEKWrapper
	audit   port.AuditSink
	// txAudit is audit asserted to port.TxAuditSink (production DB
	// logger). When set, transition audit appends join the state
	// transaction so a failed append rolls the transition back
	// instead of committing state behind an error; plain AuditSink
	// wirings keep the post-commit append.
	txAudit    port.TxAuditSink
	nowMs      func() int64
	maxFile    int64
	maxChunks  int64
	tenantQP   int64
	globalQP   int64
	defaultTTL int64
	minFree    int64
	freeSpace  func(dir string) (int64, int64, error)
	refChecker ReferenceChecker

	mu           sync.Mutex
	reservations map[string]int64
	fileLocks    sync.Map // fileID -> *sync.Mutex
}

func NewStore(cfg Config) (*Store, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", ErrInvalidInput)
	}
	if cfg.Wrapper == nil {
		return nil, fmt.Errorf("%w: non-nil DEKWrapper is required", ErrInvalidInput)
	}
	if strings.TrimSpace(cfg.RootDir) == "" {
		return nil, fmt.Errorf("%w: RootDir is required", ErrInvalidInput)
	}
	abs, err := filepath.Abs(cfg.RootDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("staging: create root dir: %w", err)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, fmt.Errorf("staging: open root: %w", err)
	}
	d := cfg.Dialect
	if d == "" {
		d = port.DetectDialect(context.Background(), cfg.DB)
	}
	now := cfg.NowMs
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	s := &Store{
		db: cfg.DB, dialect: d, root: root, rootDir: abs,
		wrapper: cfg.Wrapper, audit: cfg.Audit, nowMs: now,
		maxFile: cfg.MaxFileBytes, maxChunks: cfg.MaxChunks,
		tenantQP: cfg.PerTenantQuotaBytes, globalQP: cfg.GlobalQuotaBytes,
		defaultTTL: cfg.DefaultTTLMs, minFree: cfg.MinFreeBytes,
		freeSpace: cfg.FreeSpaceFunc, reservations: map[string]int64{},
		refChecker: cfg.ReferenceChecker,
	}
	if txSink, ok := cfg.Audit.(port.TxAuditSink); ok {
		s.txAudit = txSink
	}
	if s.maxFile <= 0 {
		s.maxFile = MaxFileBytesDefault
	}
	if s.maxChunks <= 0 {
		s.maxChunks = MaxChunksDefault
	}
	if s.tenantQP <= 0 {
		s.tenantQP = DefaultPerTenantQuotaBytes
	}
	if s.globalQP <= 0 {
		s.globalQP = DefaultGlobalQuotaBytes
	}
	if s.defaultTTL <= 0 {
		s.defaultTTL = DefaultTTLMs
	}
	if s.minFree <= 0 {
		s.minFree = MinFreeBytesFloor
	}
	if s.freeSpace == nil {
		s.freeSpace = volumeSpace
	}
	return s, nil
}

// RootDir returns the absolute staging root (diagnostics/tests).
func (s *Store) RootDir() string { return s.rootDir }

// Close releases the root handle.
func (s *Store) Close() error { return s.root.Close() }

// SetReferenceChecker late-binds the active-batch reference fence
// (serve wiring order: staging store precedes the batch service).
func (s *Store) SetReferenceChecker(c ReferenceChecker) { s.refChecker = c }

func (s *Store) hasActiveReferences(ctx context.Context, scope Scope, fileID string) (bool, error) {
	if s.refChecker == nil {
		return false, nil
	}
	return s.refChecker.HasActiveReferences(ctx, scope, fileID)
}

func (s *Store) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("staging: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return fmt.Errorf("staging: set org RLS context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("staging: commit tx: %w", err)
	}
	return nil
}

func (s *Store) forUpdateClause() string {
	if s.dialect == port.DialectPostgres {
		return " FOR UPDATE"
	}
	return ""
}

func (s *Store) now() int64 { return s.nowMs() }

func (s *Store) fileLock(fileID string) *sync.Mutex {
	m, _ := s.fileLocks.LoadOrStore(fileID, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func relChunkPath(orgID, projectID, fileID string) string {
	return filepath.Join(orgID, projectID, fileID+".tstage")
}

type fileRow struct {
	rec        FileRecord
	wrapped    []byte
	generation int64
}

const fileCols = `id, org_id, project_id, pinned_connection_id, created_by_vkey_id,
	purpose, filename_sanitized, detected_mime_type, plaintext_size_bytes,
	ciphertext_size_bytes, chunk_count, plaintext_sha256, dlp_verdict,
	state, upstream_provider_refs, expires_at_ms, created_at_ms, updated_at_ms,
	project_dek_generation, wrapped_file_dek`

func scanFileRow(row interface{ Scan(dest ...any) error }) (*fileRow, error) {
	var (
		r         fileRow
		pin, vkey sql.NullString
		sha       sql.NullString
		refsJSON  string
		purpose   string
		state     string
		verdict   string
	)
	err := row.Scan(
		&r.rec.ID, &r.rec.OrgID, &r.rec.ProjectID, &pin, &vkey,
		&purpose, &r.rec.FilenameSanitized, &r.rec.DetectedMimeType,
		&r.rec.PlaintextSizeBytes, &r.rec.CiphertextSizeBytes, &r.rec.ChunkCount,
		&sha, &verdict, &state, &refsJSON,
		&r.rec.ExpiresAtMs, &r.rec.CreatedAtMs, &r.rec.UpdatedAtMs, &r.generation, &r.wrapped,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.rec.Purpose = Purpose(purpose)
	r.rec.State = State(state)
	r.rec.Verdict = Verdict(verdict)
	if pin.Valid {
		r.rec.PinnedConnectionID = pin.String
		r.rec.HasPinnedConnection = true
	}
	if vkey.Valid {
		r.rec.CreatedByVKeyID = vkey.String
	}
	if sha.Valid {
		r.rec.PlaintextSHA256 = sha.String
	}
	if refsJSON != "" {
		_ = json.Unmarshal([]byte(refsJSON), &r.rec.UpstreamProviderRefs)
	}
	if r.rec.UpstreamProviderRefs == nil {
		r.rec.UpstreamProviderRefs = []string{}
	}
	return &r, nil
}

func (s *Store) loadRowTx(ctx context.Context, tx *sql.Tx, scope Scope, fileID string) (*fileRow, error) {
	q := port.Rebind(s.dialect, `SELECT `+fileCols+` FROM tenant_staged_files WHERE org_id = ? AND project_id = ? AND id = ?`+s.forUpdateClause())
	return scanFileRow(tx.QueryRowContext(ctx, q, scope.OrgID, scope.ProjectID, fileID))
}

func (s *Store) loadRow(ctx context.Context, scope Scope, fileID string) (*fileRow, error) {
	var out *fileRow
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		r, lerr := s.loadRowTx(ctx, tx, scope, fileID)
		if lerr != nil {
			return lerr
		}
		out = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sumCiphertextTx returns live ciphertext bytes (excluding shredded and
// quarantined rows whose chunks are wiped). tenant=true scopes to
// (org,project); false sums the whole store.
func (s *Store) sumCiphertextTx(ctx context.Context, tx *sql.Tx, scope Scope, tenant bool) (int64, error) {
	var q string
	var args []any
	if s.dialect == port.DialectPostgres {
		if tenant {
			q = port.Rebind(s.dialect, `SELECT COALESCE(SUM(ciphertext_size_bytes),0)::bigint FROM tenant_staged_files WHERE org_id = ? AND project_id = ? AND state NOT IN (?, ?)`)
			args = []any{scope.OrgID, scope.ProjectID, StateShreddedDeleted, StateQuarantinedDLP}
		} else {
			q = port.Rebind(s.dialect, `SELECT COALESCE(SUM(ciphertext_size_bytes),0)::bigint FROM tenant_staged_files WHERE state NOT IN (?, ?)`)
			args = []any{StateShreddedDeleted, StateQuarantinedDLP}
		}
	} else {
		if tenant {
			q = `SELECT COALESCE(SUM(ciphertext_size_bytes),0) FROM tenant_staged_files WHERE org_id = ? AND project_id = ? AND state NOT IN (?, ?)`
			args = []any{scope.OrgID, scope.ProjectID, StateShreddedDeleted, StateQuarantinedDLP}
		} else {
			q = `SELECT COALESCE(SUM(ciphertext_size_bytes),0) FROM tenant_staged_files WHERE state NOT IN (?, ?)`
			args = []any{StateShreddedDeleted, StateQuarantinedDLP}
		}
	}
	var total int64
	if err := tx.QueryRowContext(ctx, q, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Store) reservationsTotalLocked() int64 {
	var total int64
	for _, v := range s.reservations {
		total += v
	}
	return total
}

func (s *Store) reservationsExcludingLocked(fileID string) int64 {
	var total int64
	for id, v := range s.reservations {
		if id != fileID {
			total += v
		}
	}
	return total
}

// enforceGrowthQuotaTx rejects a growth increment when persisted
// ciphertext plus other files' reservations plus the increment would
// exceed tenant or global quota (SA H1: BeginUpload declared-size
// checks alone must not be bypassable via unknown-size streaming or
// resumable appends). additionalCipher estimates the increment's
// sealed size. Caller holds any per-file lock; the file's own
// reservation is excluded because its persisted bytes are already in
// the DB sums.
func (s *Store) enforceGrowthQuotaTx(ctx context.Context, tx *sql.Tx, scope Scope, fileID string, additionalCipher int64) error {
	tenantSum, err := s.sumCiphertextTx(ctx, tx, scope, true)
	if err != nil {
		return err
	}
	globalSum, err := s.sumCiphertextTx(ctx, tx, scope, false)
	if err != nil {
		return err
	}
	s.mu.Lock()
	others := s.reservationsExcludingLocked(fileID)
	s.mu.Unlock()
	if tenantSum+others+additionalCipher > s.tenantQP {
		return ErrQuotaExceeded
	}
	if globalSum+others+additionalCipher > s.globalQP {
		return ErrQuotaExceeded
	}
	return nil
}

const frameOverheadBytes = frameHeaderBytes + nonceBytes + tagBytes

func frameCipherEstimate(plain int64) int64 {
	if plain <= 0 {
		return frameOverheadBytes
	}
	frames := (plain + ChunkPlaintextBytes - 1) / ChunkPlaintextBytes
	return plain + frames*frameOverheadBytes
}

func (s *Store) checkFreeSpace() error {
	free, total, err := s.freeSpace(s.rootDir)
	if err != nil {
		return fmt.Errorf("%w: free-space check failed: %v", ErrQuotaExceeded, err)
	}
	need := s.minFree
	if total > 0 && total/10 > need {
		need = total / 10
	}
	if free < need {
		return fmt.Errorf("%w: free %d bytes below floor %d", ErrQuotaExceeded, free, need)
	}
	return nil
}

func validateScope(scope Scope) error {
	if !ValidScopeID(scope.OrgID) || !ValidScopeID(scope.ProjectID) {
		return fmt.Errorf("%w: invalid org/project scope", ErrInvalidInput)
	}
	return nil
}

// BeginUpload reserves quota, mints the fil_ handle, wraps a fresh
// FileDEK, and opens the sealed chunk file for streaming.
func (s *Store) BeginUpload(ctx context.Context, scope Scope, meta UploadMeta) (*UploadSession, *FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, nil, err
	}
	if !meta.Purpose.Valid() {
		return nil, nil, fmt.Errorf("%w: unsupported purpose %q", ErrInvalidInput, meta.Purpose)
	}
	if meta.DeclaredSize < -1 {
		return nil, nil, fmt.Errorf("%w: declared size < -1", ErrInvalidInput)
	}
	if meta.DeclaredSize > s.maxFile {
		return nil, nil, ErrFileTooLarge
	}
	if meta.PinnedConnectionID != "" && !ValidScopeID(meta.PinnedConnectionID) {
		return nil, nil, fmt.Errorf("%w: invalid pinned connection id", ErrInvalidInput)
	}
	if len(meta.PinnedConnectionID) > 40 || len(meta.CreatedByVKeyID) > 40 {
		return nil, nil, fmt.Errorf("%w: id too long", ErrInvalidInput)
	}
	if err := s.checkFreeSpace(); err != nil {
		return nil, nil, err
	}
	reserve := meta.DeclaredSize
	if reserve <= 0 {
		reserve = s.maxFile
	}
	fileID, err := idgen.New(idgen.PrefixStagedFile)
	if err != nil {
		return nil, nil, err
	}
	fileDEK := make([]byte, 32)
	if _, err := rand.Read(fileDEK); err != nil {
		clear(fileDEK)
		return nil, nil, err
	}
	wrapped, generation, err := s.wrapper.WrapFileDEK(ctx, scope.OrgID, scope.ProjectID, fileID, fileDEK)
	if err != nil {
		clear(fileDEK)
		return nil, nil, err
	}
	if generation < 1 {
		generation = 1
	}
	// Create the chunk file before the row so a failed insert never
	// leaves a readable row without bytes.
	rel := relChunkPath(scope.OrgID, scope.ProjectID, fileID)
	if err := s.root.MkdirAll(filepath.Join(scope.OrgID, scope.ProjectID), 0o700); err != nil {
		clear(fileDEK)
		return nil, nil, fmt.Errorf("staging: mkdir tenant dir: %w", err)
	}
	wf, err := s.root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		clear(fileDEK)
		return nil, nil, fmt.Errorf("staging: create chunk file: %w", err)
	}
	now := s.now()
	ttl := meta.TTLMs
	if ttl <= 0 {
		ttl = s.defaultTTL
	}
	var pinArg, vkeyArg any
	if meta.PinnedConnectionID != "" {
		pinArg = meta.PinnedConnectionID
	}
	if meta.CreatedByVKeyID != "" {
		vkeyArg = meta.CreatedByVKeyID
	}
	rec := &FileRecord{
		ID: fileID, OrgID: scope.OrgID, ProjectID: scope.ProjectID,
		PinnedConnectionID: meta.PinnedConnectionID, HasPinnedConnection: meta.PinnedConnectionID != "",
		CreatedByVKeyID: meta.CreatedByVKeyID, Purpose: meta.Purpose,
		FilenameSanitized: SanitizeFilename(meta.Filename),
		DetectedMimeType:  "application/octet-stream",
		State:             StateUploadingStaged, Verdict: VerdictPending,
		UpstreamProviderRefs: []string{},
		ExpiresAtMs:          now + ttl, CreatedAtMs: now, UpdatedAtMs: now,
	}
	s.mu.Lock()
	insertErr := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		tenantSum, serr := s.sumCiphertextTx(ctx, tx, scope, true)
		if serr != nil {
			return serr
		}
		globalSum, serr := s.sumCiphertextTx(ctx, tx, scope, false)
		if serr != nil {
			return serr
		}
		reserved := s.reservationsTotalLocked()
		if tenantSum+reserved+reserve > s.tenantQP {
			return ErrQuotaExceeded
		}
		if globalSum+reserved+reserve > s.globalQP {
			return ErrQuotaExceeded
		}
		q := port.Rebind(s.dialect, `INSERT INTO tenant_staged_files (
			id, org_id, project_id, pinned_connection_id, created_by_vkey_id,
			purpose, filename_sanitized, detected_mime_type, plaintext_size_bytes,
			ciphertext_size_bytes, chunk_count, plaintext_sha256, aead_suite,
			wrapped_file_dek, project_dek_generation, staging_backend,
			staging_object_key, dlp_verdict, state, upstream_provider_refs,
			expires_at_ms, created_at_ms, updated_at_ms) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		_, ierr := tx.ExecContext(ctx, q,
			rec.ID, rec.OrgID, rec.ProjectID, pinArg, vkeyArg,
			string(rec.Purpose), rec.FilenameSanitized, rec.DetectedMimeType,
			int64(0), int64(0), int64(0), nil, AEADSsuite,
			wrapped, generation, BackendLocalQuotaFS,
			rel, string(VerdictPending), string(StateUploadingStaged), "[]",
			rec.ExpiresAtMs, now, now)
		return ierr
	})
	if insertErr != nil {
		s.mu.Unlock()
		_ = wf.Close()
		_ = s.root.Remove(rel)
		clear(fileDEK)
		return nil, nil, insertErr
	}
	s.reservations[fileID] = reserve
	s.mu.Unlock()
	gcm, err := newGCM(fileDEK)
	if err != nil {
		clear(fileDEK)
		return nil, nil, err
	}
	sess := &UploadSession{store: s, scope: scope, rec: rec, dek: fileDEK, gcm: gcm, wf: wf, rel: rel}
	return sess, rec, nil
}

func (s *Store) releaseReservation(fileID string) {
	s.mu.Lock()
	delete(s.reservations, fileID)
	s.mu.Unlock()
}

// UploadSession streams plaintext into sealed frames. The FileDEK lives
// only in this session's memory until Finish/Abort zeroizes it.
type UploadSession struct {
	store         *Store
	scope         Scope
	rec           *FileRecord
	dek           []byte
	gcm           cipher.AEAD
	wf            *os.File
	rel           string
	mu            sync.Mutex
	pending       []byte
	plainWritten  int64
	cipherWritten int64
	frames        int64
	done          bool
	finished      bool
}

// FileID returns the staged file handle for this session.
func (u *UploadSession) FileID() string { return u.rec.ID }

// Write seals full 64 KiB frames as they fill; the tail is held as the
// pending partial frame (<64 KiB) until Finish marks it final. Input is
// consumed in bounded slices so pending never retains the caller's
// whole buffer. Before sealing each frame the growth quota (tenant +
// global persisted sums, other reservations, this session's sealed
// bytes, free-space floor) is re-enforced — declared-size checks at
// BeginUpload alone are not bypassable via streaming (SA H1).
func (u *UploadSession) Write(p []byte) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.done {
		return 0, fmt.Errorf("%w: upload session finished", ErrInvalidState)
	}
	if u.plainWritten+int64(len(p)) > u.store.maxFile {
		return 0, ErrFileTooLarge
	}
	written := 0
	for len(p) > 0 {
		take := ChunkPlaintextBytes - len(u.pending)
		if take > len(p) {
			take = len(p)
		}
		u.pending = append(u.pending, p[:take]...)
		p = p[take:]
		written += take
		u.plainWritten += int64(take)
		if len(u.pending) < ChunkPlaintextBytes {
			continue
		}
		if err := u.enforceFrameGrowth(); err != nil {
			return written, err
		}
		aad := chunkAAD(u.scope.OrgID, u.scope.ProjectID, u.rec.ID, u.frames, false)
		sealed := sealFrame(u.gcm, aad, u.pending)
		if _, err := u.wf.Write(sealed); err != nil {
			return written, err
		}
		u.cipherWritten += int64(len(sealed))
		u.frames++
		clear(u.pending)
		u.pending = u.pending[:0]
	}
	return written, nil
}

// enforceFrameGrowth re-checks quota + free space before one more
// frame is sealed (cipherWritten excludes the frame about to seal).
func (u *UploadSession) enforceFrameGrowth() error {
	s := u.store
	if err := s.checkFreeSpace(); err != nil {
		return err
	}
	var qerr error
	_ = s.withOrgTx(context.Background(), u.scope.OrgID, func(tx *sql.Tx) error {
		qerr = s.enforceGrowthQuotaTx(context.Background(), tx, u.scope, u.rec.ID, u.cipherWritten+frameCipherEstimate(ChunkPlaintextBytes))
		return qerr
	})
	return qerr
}

// Finish seals the pending tail as the final frame (an empty final frame
// when the plaintext ended exactly on a frame boundary) and transitions
// the row to DLP_SCANNING.
func (u *UploadSession) Finish(ctx context.Context) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.done {
		return fmt.Errorf("%w: upload session finished", ErrInvalidState)
	}
	u.done = true
	defer clear(u.dek)
	// Release the BeginUpload reservation on every exit (success,
	// write error, tx error) so failed uploads cannot leak quota.
	defer u.store.releaseReservation(u.rec.ID)
	aad := chunkAAD(u.scope.OrgID, u.scope.ProjectID, u.rec.ID, u.frames, true)
	sealed := sealFrame(u.gcm, aad, u.pending)
	if _, err := u.wf.Write(sealed); err != nil {
		_ = u.wf.Close()
		return err
	}
	u.cipherWritten += int64(len(sealed))
	u.frames++
	clear(u.pending)
	u.pending = nil
	if err := u.wf.Close(); err != nil {
		return err
	}
	now := u.store.now()
	plain, cipherB, frames := u.plainWritten, u.cipherWritten, u.frames
	err := u.store.withOrgTx(ctx, u.scope.OrgID, func(tx *sql.Tx) error {
		q := port.Rebind(u.store.dialect, `UPDATE tenant_staged_files SET plaintext_size_bytes = ?, ciphertext_size_bytes = ?, chunk_count = ?, state = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, plain, cipherB, frames, string(StateDLPScanning), now, u.scope.OrgID, u.scope.ProjectID, u.rec.ID, string(StateUploadingStaged))
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrInvalidState
		}
		return nil
	})
	if err == nil {
		u.finished = true
	}
	return err
}

// Abort quarantines the upload: chunks are unlinked and the wrapped DEK
// zeroized so no plaintext is ever recoverable. After Finish (session
// done, file DLP_SCANNING) Abort still quarantines by ID so deferred
// cleanups on late handler errors cannot strand a scannable file.
func (u *UploadSession) Abort(ctx context.Context) error {
	u.mu.Lock()
	if u.done && !u.finished {
		u.mu.Unlock()
		return nil
	}
	alreadyDone := u.done
	u.done = true
	u.mu.Unlock()
	defer clear(u.dek)
	if alreadyDone {
		// Finished session: fd already closed by Finish.
		return u.store.quarantineLocked(ctx, u.scope, u.rec.ID)
	}
	_ = u.wf.Close()
	return u.store.quarantineLocked(ctx, u.scope, u.rec.ID)
}

// Close releases the session's in-memory FileDEK, chunk fd, and quota
// reservation WITHOUT changing the row state. Used by resumable-upload
// creation (each append unwraps per call, so no session state needs to
// persist) — without it every POST /v1/uploads would leak its
// reservation until process restart (CR R6).
func (u *UploadSession) Close() error {
	u.mu.Lock()
	if u.done {
		u.mu.Unlock()
		return nil
	}
	u.done = true
	u.mu.Unlock()
	clear(u.dek)
	err := u.wf.Close()
	u.store.releaseReservation(u.rec.ID)
	return err
}

func (s *Store) quarantineLocked(ctx context.Context, scope Scope, fileID string) error {
	mu := s.fileLock(fileID)
	mu.Lock()
	defer mu.Unlock()
	var wrappedLen int
	audited := false
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State == StateQuarantinedDLP {
			wrappedLen = len(row.wrapped)
			if s.txAudit != nil {
				if aerr := s.appendAuditTx(ctx, tx, scope, "staged_file.quarantined", fileID, nil); aerr != nil {
					return aerr
				}
				audited = true
			}
			return nil
		}
		if row.rec.State != StateDLPScanning && row.rec.State != StateUploadingStaged {
			return ErrInvalidState
		}
		wrappedLen = len(row.wrapped)
		zeros := make([]byte, wrappedLen)
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET state = ?, dlp_verdict = ?, wrapped_file_dek = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ?`)
		_, uerr := tx.ExecContext(ctx, q, string(StateQuarantinedDLP), string(VerdictQuarantinedDLP), zeros, s.now(), scope.OrgID, scope.ProjectID, fileID)
		if uerr != nil {
			return uerr
		}
		if s.txAudit != nil {
			if aerr := s.appendAuditTx(ctx, tx, scope, "staged_file.quarantined", fileID, nil); aerr != nil {
				return aerr
			}
			audited = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	_ = wrappedLen
	_ = s.root.Remove(relChunkPath(scope.OrgID, scope.ProjectID, fileID))
	s.releaseReservation(fileID)
	if audited {
		return nil
	}
	return s.appendAudit(ctx, scope, "staged_file.quarantined", fileID, nil)
}

// Quarantine transitions a DLP_SCANNING file to QUARANTINED_DLP and wipes
// its chunks (LC-07 forbidden QUARANTINED_DLP -> READY).
func (s *Store) Quarantine(ctx context.Context, scope Scope, fileID string) error {
	if err := validateScope(scope); err != nil {
		return err
	}
	return s.quarantineLocked(ctx, scope, fileID)
}

// AppendSegment appends resumable plaintext segment(s) at expectedIdx.
// Each segment is split into <=64 KiB frames; final=true seals the last
// frame as final and moves the row to DLP_SCANNING.
func (s *Store) AppendSegment(ctx context.Context, scope Scope, fileID string, expectedIdx int64, segment []byte, final bool) (*FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if len(segment) > 4<<20 {
		return nil, fmt.Errorf("%w: segment exceeds 4 MiB cap", ErrInvalidInput)
	}
	if err := s.checkFreeSpace(); err != nil {
		return nil, err
	}
	mu := s.fileLock(fileID)
	mu.Lock()
	defer mu.Unlock()
	relPre := relChunkPath(scope.OrgID, scope.ProjectID, fileID)
	preF, perr := s.root.Open(relPre)
	if perr != nil {
		return nil, perr
	}
	preStat, serr := preF.Stat()
	_ = preF.Close()
	if serr != nil {
		return nil, serr
	}
	origSizePre := preStat.Size()
	var out *FileRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State != StateUploadingStaged {
			return ErrInvalidState
		}
		if row.rec.ChunkCount != expectedIdx {
			return ErrOffsetMismatch
		}
		if row.rec.PlaintextSizeBytes+int64(len(segment)) > s.maxFile {
			return ErrFileTooLarge
		}
		if gerr := s.enforceGrowthQuotaTx(ctx, tx, scope, fileID, frameCipherEstimate(int64(len(segment)))); gerr != nil {
			return gerr
		}
		dek, derr := s.wrapper.UnwrapFileDEK(ctx, scope.OrgID, scope.ProjectID, fileID, row.wrapped)
		if derr != nil {
			return derr
		}
		defer clear(dek)
		gcm, gerr := newGCM(dek)
		if gerr != nil {
			return gerr
		}
		rel := relChunkPath(scope.OrgID, scope.ProjectID, fileID)
		wf, ferr := s.root.OpenFile(rel, os.O_APPEND|os.O_WRONLY, 0o600)
		if ferr != nil {
			return ferr
		}
		defer func() { _ = wf.Close() }()
		origSize, serr := wf.Stat()
		if serr != nil {
			return serr
		}
		// Rollback guard: frames appended to the chunk file before a
		// failed DB update are truncated back so DB chunk_count and
		// on-disk frames never diverge (single-writer Mode A).
		fail := func(err error) error {
			_ = wf.Truncate(origSize.Size())
			return err
		}
		idx := row.rec.ChunkCount
		plainTotal := row.rec.PlaintextSizeBytes
		cipherTotal := row.rec.CiphertextSizeBytes
		writeFrame := func(pt []byte, fin bool) error {
			if idx >= s.maxChunks {
				return ErrFileTooLarge
			}
			sealed := sealFrame(gcm, chunkAAD(scope.OrgID, scope.ProjectID, fileID, idx, fin), pt)
			if _, werr := wf.Write(sealed); werr != nil {
				return werr
			}
			idx++
			plainTotal += int64(len(pt))
			cipherTotal += int64(len(sealed))
			return nil
		}
		remain := segment
		for len(remain) > ChunkPlaintextBytes {
			if err := writeFrame(remain[:ChunkPlaintextBytes], false); err != nil {
				return fail(err)
			}
			remain = remain[ChunkPlaintextBytes:]
		}
		if final {
			if err := writeFrame(remain, true); err != nil {
				return fail(err)
			}
		} else if len(remain) > 0 {
			if err := writeFrame(remain, false); err != nil {
				return fail(err)
			}
		}
		if err := wf.Sync(); err != nil {
			return fail(err)
		}
		state := row.rec.State
		if final {
			state = StateDLPScanning
		}
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET plaintext_size_bytes = ?, ciphertext_size_bytes = ?, chunk_count = ?, state = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND chunk_count = ?`)
		res, uerr := tx.ExecContext(ctx, q, plainTotal, cipherTotal, idx, string(state), s.now(), scope.OrgID, scope.ProjectID, fileID, expectedIdx)
		if uerr != nil {
			return fail(uerr)
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return fail(ErrOffsetMismatch)
		}
		row.rec.PlaintextSizeBytes = plainTotal
		row.rec.CiphertextSizeBytes = cipherTotal
		row.rec.ChunkCount = idx
		row.rec.State = state
		out = &row.rec
		return nil
	})
	if err != nil {
		// Commit-time failure after the closure returned nil: DB
		// rolled back but frames may be on disk. Truncate back so
		// DB chunk_count and on-disk frames stay convergent.
		if wf, terr := s.root.OpenFile(relPre, os.O_WRONLY, 0o600); terr == nil {
			_ = wf.Truncate(origSizePre)
			_ = wf.Close()
		}
		return nil, err
	}
	if final {
		s.releaseReservation(fileID)
	}
	return out, nil
}

// Get returns metadata for one file in scope. Cross-project ids are
// indistinguishable from missing ids (ErrNotFound, BRULE-030).
func (s *Store) Get(ctx context.Context, scope Scope, fileID string) (*FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	row, err := s.loadRow(ctx, scope, fileID)
	if err != nil {
		return nil, err
	}
	return &row.rec, nil
}

// List returns one keyset page ordered by (created_at_ms, id). Cursor is
// "<createdAtMs>|<id>" of the last row of the previous page.
func (s *Store) List(ctx context.Context, scope Scope, cursor string, limit int) ([]*FileRecord, string, bool, error) {
	if err := validateScope(scope); err != nil {
		return nil, "", false, err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	var cursorMs int64
	var cursorID string
	if cursor != "" {
		parts := strings.SplitN(cursor, "|", 2)
		if len(parts) != 2 {
			return nil, "", false, fmt.Errorf("%w: malformed cursor", ErrInvalidInput)
		}
		var ms int64
		if _, err := fmt.Sscan(parts[0], &ms); err != nil {
			return nil, "", false, fmt.Errorf("%w: malformed cursor", ErrInvalidInput)
		}
		cursorMs, cursorID = ms, parts[1]
	}
	var out []*FileRecord
	var next string
	var hasMore bool
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := port.Rebind(s.dialect, `SELECT `+fileCols+` FROM tenant_staged_files
			WHERE org_id = ? AND project_id = ? AND (? = 0 OR created_at_ms > ? OR (created_at_ms = ? AND id > ?))
			ORDER BY created_at_ms ASC, id ASC LIMIT ?`)
		rows, qerr := tx.QueryContext(ctx, q, scope.OrgID, scope.ProjectID, cursorMs, cursorMs, cursorMs, cursorID, limit+1)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r, serr := scanFileRow(rows)
			if serr != nil {
				return serr
			}
			out = append(out, &r.rec)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out) > limit {
			hasMore = true
			last := out[limit-1]
			next = fmt.Sprintf("%d|%s", last.CreatedAtMs, last.ID)
			out = out[:limit]
		}
		return nil
	})
	if err != nil {
		return nil, "", false, err
	}
	return out, next, hasMore, nil
}

// openRowFileFor unwraps the FileDEK and opens the chunk file for an
// already-loaded row, under the per-file lock so a concurrent shred
// cannot unlink between load and open (the open fd stays valid after
// unlink on POSIX; the row-state check by the caller fences new refs).
func (s *Store) openRowFileFor(ctx context.Context, scope Scope, row *fileRow) (*os.File, cipher.AEAD, error) {
	dek, derr := s.wrapper.UnwrapFileDEK(ctx, scope.OrgID, scope.ProjectID, row.rec.ID, row.wrapped)
	if derr != nil {
		return nil, nil, derr
	}
	gcm, gerr := newGCM(dek)
	clear(dek)
	if gerr != nil {
		return nil, nil, gerr
	}
	mu := s.fileLock(row.rec.ID)
	mu.Lock()
	defer mu.Unlock()
	f, ferr := s.root.Open(relChunkPath(scope.OrgID, scope.ProjectID, row.rec.ID))
	if ferr != nil {
		return nil, nil, fmt.Errorf("staging: open chunk file: %w", ferr)
	}
	return f, gcm, nil
}

// OpenPlaintext streams decrypted plaintext for a READY file. Quarantined
// files fail with ErrQuarantinedUnusable; other non-READY states with
// ErrInvalidState (the returned record identifies the state).
func (s *Store) OpenPlaintext(ctx context.Context, scope Scope, fileID string) (io.ReadCloser, *FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, nil, err
	}
	row, err := s.loadRow(ctx, scope, fileID)
	if err != nil {
		return nil, nil, err
	}
	rec := row.rec
	switch rec.State {
	case StateQuarantinedDLP:
		return nil, &rec, ErrQuarantinedUnusable
	case StateReady:
	default:
		return nil, &rec, ErrInvalidState
	}
	f, gcm, err := s.openRowFileFor(ctx, scope, row)
	if err != nil {
		return nil, &rec, err
	}
	return &decryptReader{f: f, gcm: gcm, orgID: scope.OrgID, projID: scope.ProjectID, fileID: fileID}, &rec, nil
}

// ReadCloserAt is random-access plaintext with an explicit close.
type ReadCloserAt interface {
	io.ReaderAt
	io.Closer
}

// OpenPlaintextAt returns random access over decrypted plaintext (for
// structural archive inspection) plus the plaintext size.
func (s *Store) OpenPlaintextAt(ctx context.Context, scope Scope, fileID string) (ReadCloserAt, int64, *FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, 0, nil, err
	}
	row, lerr := s.loadRow(ctx, scope, fileID)
	if lerr != nil {
		return nil, 0, nil, lerr
	}
	rec := row.rec
	// State check BEFORE unwrap (N2): quarantined/shredded rows have
	// zeroed wrapped DEKs, so unwrapping first would surface a raw
	// vault/GCM error instead of ErrQuarantinedUnusable.
	switch rec.State {
	case StateQuarantinedDLP:
		return nil, 0, &rec, ErrQuarantinedUnusable
	case StateReady:
	default:
		return nil, 0, &rec, ErrInvalidState
	}
	f, gcm, err := s.openRowFileFor(ctx, scope, row)
	if err != nil {
		return nil, 0, &rec, err
	}
	frames, size, ierr := indexFrames(f)
	if ierr != nil {
		_ = f.Close()
		return nil, 0, &rec, ierr
	}
	ra := &decryptReaderAt{f: f, gcm: gcm, orgID: scope.OrgID, projID: scope.ProjectID, fileID: fileID, frames: frames, size: size, cacheIdx: -1}
	return &readerAtCloser{ra}, size, &rec, nil
}

type readerAtCloser struct{ *decryptReaderAt }

func (r *readerAtCloser) Close() error {
	r.mu.Lock()
	clear(r.cache)
	r.cache = nil
	r.cacheIdx = -1
	r.mu.Unlock()
	return r.f.Close()
}

// MarkReady transitions DLP_SCANNING -> READY with the scan verdict
// material (detected MIME + plaintext SHA-256 hex).
func (s *Store) MarkReady(ctx context.Context, scope Scope, fileID, mime, shaHex string) error {
	if err := validateScope(scope); err != nil {
		return err
	}
	if len(shaHex) != 64 {
		return fmt.Errorf("%w: sha256 must be 64 hex chars", ErrInvalidInput)
	}
	if _, err := hex.DecodeString(shaHex); err != nil {
		return fmt.Errorf("%w: sha256 must be hex", ErrInvalidInput)
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	audited := false
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET state = ?, dlp_verdict = ?, detected_mime_type = ?, plaintext_sha256 = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, string(StateReady), string(VerdictCleanReady), mime, shaHex, s.now(), scope.OrgID, scope.ProjectID, fileID, string(StateDLPScanning))
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			// Distinguish quarantined (quarantined_file_unusable) from
			// generic wrong-state for canonical error mapping.
			row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
			if lerr == nil && row.rec.State == StateQuarantinedDLP {
				return ErrQuarantinedUnusable
			}
			return ErrInvalidState
		}
		if s.txAudit != nil {
			if aerr := s.appendAuditTx(ctx, tx, scope, "staged_file.ready", fileID, map[string]any{"sha256": shaHex, "mime": mime}); aerr != nil {
				return aerr
			}
			audited = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if audited {
		return nil
	}
	return s.appendAudit(ctx, scope, "staged_file.ready", fileID, map[string]any{"sha256": shaHex, "mime": mime})
}

// BeginExpiring fences a live file from new references (READY /
// UPLOADING_STAGED / DLP_SCANNING -> EXPIRING) and returns its upstream
// refs for purge.
func (s *Store) BeginExpiring(ctx context.Context, scope Scope, fileID string) (*FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	// Reference fence (CR R8): never fence a file a non-terminal
	// batch still references — Finalize re-reads the staged input.
	if active, rerr := s.hasActiveReferences(ctx, scope, fileID); rerr != nil {
		return nil, rerr
	} else if active {
		return nil, ErrFileReferenced
	}
	var out *FileRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET state = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state IN (?, ?, ?, ?)`)
		res, uerr := tx.ExecContext(ctx, q, string(StateExpiring), s.now(), scope.OrgID, scope.ProjectID, fileID, string(StateReady), string(StateUploadingStaged), string(StateDLPScanning), string(StateQuarantinedDLP))
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
			if lerr != nil {
				return lerr
			}
			if row.rec.State == StateExpiring || row.rec.State == StateShreddedDeleted {
				out = &row.rec
				return nil
			}
			return ErrInvalidState
		}
		row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
		if lerr != nil {
			return lerr
		}
		out = &row.rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Shred crypto-erases an EXPIRING file: wrapped FileDEK zeroized and
// chunk bytes unlinked. Idempotent once SHREDDED_DELETED.
func (s *Store) Shred(ctx context.Context, scope Scope, fileID string) error {
	if err := validateScope(scope); err != nil {
		return err
	}
	mu := s.fileLock(fileID)
	mu.Lock()
	defer mu.Unlock()
	audited := false
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State == StateShreddedDeleted {
			if s.txAudit != nil {
				if aerr := s.appendAuditTx(ctx, tx, scope, "staged_file.shredded", fileID, nil); aerr != nil {
					return aerr
				}
				audited = true
			}
			return nil
		}
		if row.rec.State != StateExpiring {
			return ErrInvalidState
		}
		zeros := make([]byte, len(row.wrapped))
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET state = ?, wrapped_file_dek = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, string(StateShreddedDeleted), zeros, s.now(), scope.OrgID, scope.ProjectID, fileID, string(StateExpiring))
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrInvalidState
		}
		if s.txAudit != nil {
			if aerr := s.appendAuditTx(ctx, tx, scope, "staged_file.shredded", fileID, nil); aerr != nil {
				return aerr
			}
			audited = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	_ = s.root.Remove(relChunkPath(scope.OrgID, scope.ProjectID, fileID))
	s.releaseReservation(fileID)
	if audited {
		return nil
	}
	return s.appendAudit(ctx, scope, "staged_file.shredded", fileID, nil)
}

// RecordUpstreamRefs merges provider file refs observed after a READY
// file syncs upstream (populated only post-READY, ADR-CAND-25 §4.4).
func (s *Store) RecordUpstreamRefs(ctx context.Context, scope Scope, fileID string, refs []string) error {
	if err := validateScope(scope); err != nil {
		return err
	}
	if len(refs) > 16 {
		return fmt.Errorf("%w: too many upstream refs", ErrInvalidInput)
	}
	for _, r := range refs {
		if r == "" || len(r) > 128 {
			return fmt.Errorf("%w: invalid upstream ref", ErrInvalidInput)
		}
	}
	return s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadRowTx(ctx, tx, scope, fileID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State != StateReady {
			return ErrInvalidState
		}
		merged := append([]string{}, row.rec.UpstreamProviderRefs...)
		seen := map[string]bool{}
		for _, r := range merged {
			seen[r] = true
		}
		for _, r := range refs {
			if !seen[r] {
				merged = append(merged, r)
				seen[r] = true
			}
		}
		raw, merr := json.Marshal(merged)
		if merr != nil {
			return merr
		}
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET upstream_provider_refs = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, string(raw), s.now(), scope.OrgID, scope.ProjectID, fileID, string(StateReady))
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrInvalidState
		}
		return nil
	})
}

type sweepCandidate struct {
	scope Scope
	id    string
	refs  []string
}

// SweepExpired expires due files: fence to EXPIRING, purge upstream
// copies (purge failure leaves the row EXPIRING for the next sweep), then
// crypto-shred. Returns the number shredded.
func (s *Store) SweepExpired(ctx context.Context, nowMs int64, limit int, purger UpstreamPurger) (int, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var cands []sweepCandidate
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		if _, err := tx.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'true', true)`); err != nil {
			return 0, err
		}
	}
	q := port.Rebind(s.dialect, `SELECT org_id, project_id, id, upstream_provider_refs FROM tenant_staged_files WHERE expires_at_ms <= ? AND state IN (?, ?, ?, ?) ORDER BY expires_at_ms ASC, id ASC LIMIT ?`)
	rows, qerr := tx.QueryContext(ctx, q, nowMs, string(StateUploadingStaged), string(StateDLPScanning), string(StateReady), string(StateExpiring), limit)
	if qerr != nil {
		return 0, qerr
	}
	for rows.Next() {
		var c sweepCandidate
		var refsJSON string
		if serr := rows.Scan(&c.scope.OrgID, &c.scope.ProjectID, &c.id, &refsJSON); serr != nil {
			_ = rows.Close()
			return 0, serr
		}
		_ = json.Unmarshal([]byte(refsJSON), &c.refs)
		cands = append(cands, c)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	_ = tx.Rollback()

	shredded := 0
	for _, c := range cands {
		// Fence: referenced files stay live for the next sweep; the
		// batch settles first, then a later sweep shreds (CR R8).
		if active, rerr := s.hasActiveReferences(ctx, c.scope, c.id); rerr != nil || active {
			continue
		}
		rec, berr := s.BeginExpiring(ctx, c.scope, c.id)
		if berr != nil {
			continue
		}
		refs := rec.UpstreamProviderRefs
		if len(refs) == 0 {
			refs = c.refs
		}
		if purger != nil && len(refs) > 0 {
			if perr := purger.Purge(ctx, c.scope.OrgID, c.scope.ProjectID, c.id, refs); perr != nil {
				continue // stays EXPIRING; retried next sweep
			}
		}
		if serr := s.Shred(ctx, c.scope, c.id); serr != nil {
			continue
		}
		shredded++
	}
	return shredded, nil
}

// StartCleaner runs SweepExpired on an interval until ctx is cancelled.
// The returned stop func waits for the loop to exit.
func (s *Store) StartCleaner(ctx context.Context, interval time.Duration, purger UpstreamPurger) func() {
	if interval <= 0 {
		interval = time.Minute
	}
	// Derived cancelable context: the returned stop func cancels and
	// waits. Waiting on the parent ctx alone deadlocks serve
	// cleanup, which stops the cleaner before canceling runtimeCtx
	// (Stage-1 macOS/Windows hang, found via PR #94 CI).
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = s.SweepExpired(ctx, s.now(), 200, purger)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s *Store) appendAudit(ctx context.Context, scope Scope, eventType, fileID string, meta map[string]any) error {
	if s.audit == nil {
		return nil
	}
	return s.audit.Append(ctx, s.buildAuditEvent(ctx, scope, eventType, fileID, meta))
}

// appendAuditTx appends the transition audit event inside tx when
// the wired sink is transactional (the production DB logger).
// Callers invoke it as the last step of the transition transaction;
// a failure rolls the state change back with it. No-op when the
// sink is not transactional (callers then append post-commit).
func (s *Store) appendAuditTx(ctx context.Context, tx *sql.Tx, scope Scope, eventType, fileID string, meta map[string]any) error {
	if s.txAudit == nil {
		return nil
	}
	return s.txAudit.AppendTx(ctx, tx, s.buildAuditEvent(ctx, scope, eventType, fileID, meta))
}

func (s *Store) buildAuditEvent(ctx context.Context, scope Scope, eventType, fileID string, meta map[string]any) port.AuditEvent {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["file_id"] = fileID
	raw, err := jcs.CanonicalizeValue(meta)
	if err != nil {
		raw = []byte("{}")
	}
	// Data-plane store transitions are store-attributed system
	// events unless the caller context carries an explicit audit
	// actor (admin tenancy). The validating DB logger rejects an
	// empty actor_id, so the fallback must be non-empty:
	// SYSTEM/staging_store (cf. SYSTEM/mcp_hub, SYSTEM/system_reaper).
	actorKind, actorID := "SYSTEM", "staging_store"
	if actor, ok := port.AuditActorFromContext(ctx); ok {
		actorID = actor.ActorID
		actorKind = strings.TrimSpace(actor.ActorKind)
		if actorKind == "" {
			actorKind = "SYSTEM"
		}
	}
	orgID := scope.OrgID
	return port.AuditEvent{
		ID: idgen.MustNew(idgen.PrefixAudit), CreatedAtMs: s.now(),
		OrgID: &orgID, ActorKind: actorKind, ActorID: actorID,
		EntryPoint: "data_plane_guard", EventType: eventType,
		TargetType: "tenant_staged_file", TargetID: fileID,
		MetadataJSON: string(raw),
	}
}

// OpenScanHandle returns random-access plaintext for the DLP scanner
// while a file is DLP_SCANNING (pre-READY) or READY. Quarantined files
// fail with ErrQuarantinedUnusable.
func (s *Store) OpenScanHandle(ctx context.Context, scope Scope, fileID string) (ReadCloserAt, *FileRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, nil, err
	}
	row, lerr := s.loadRow(ctx, scope, fileID)
	if lerr != nil {
		return nil, nil, lerr
	}
	rec := row.rec
	// State check BEFORE unwrap (N2, see OpenPlaintextAt).
	switch rec.State {
	case StateQuarantinedDLP:
		return nil, &rec, ErrQuarantinedUnusable
	case StateReady, StateDLPScanning:
	default:
		return nil, &rec, ErrInvalidState
	}
	f, gcm, err := s.openRowFileFor(ctx, scope, row)
	if err != nil {
		return nil, &rec, err
	}
	frames, size, ierr := indexFrames(f)
	if ierr != nil {
		_ = f.Close()
		return nil, &rec, ierr
	}
	ra := &decryptReaderAt{f: f, gcm: gcm, orgID: scope.OrgID, projID: scope.ProjectID, fileID: fileID, frames: frames, size: size, cacheIdx: -1}
	return &readerAtCloser{ra}, &rec, nil
}

// UpdateUploadMeta patches purpose/pin while a file is still pre-READY
// (multipart fields may arrive after the file part; the handler streams
// the file part in place and reconciles metadata before scanning).
func (s *Store) UpdateUploadMeta(ctx context.Context, scope Scope, fileID string, purpose Purpose, pinned string) error {
	if err := validateScope(scope); err != nil {
		return err
	}
	if !purpose.Valid() {
		return ErrInvalidInput
	}
	if pinned != "" && !ValidScopeID(pinned) {
		return ErrInvalidInput
	}
	return s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		var pinArg any
		if pinned != "" {
			pinArg = pinned
		}
		q := port.Rebind(s.dialect, `UPDATE tenant_staged_files SET purpose = ?, pinned_connection_id = ?, updated_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state IN (?, ?)`)
		res, uerr := tx.ExecContext(ctx, q, string(purpose), pinArg, s.now(), scope.OrgID, scope.ProjectID, fileID, string(StateUploadingStaged), string(StateDLPScanning))
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrInvalidState
		}
		return nil
	})
}
