// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package conversation implements opt-in Project-DEK encrypted gateway
// thread storage for /v1/conversations and previous_response_id hydration
// (TP-IMP-0067, FEAT-003/FEAT-130, DEC-CAND-06=A).
//
// DEC-CAND-06=A posture: projects are STATELESS_DEFAULT unless the
// project row sets allow_stateful_threads, in which case threads are
// GATEWAY_ENCRYPTED_THREADS. Turn payloads are sealed under the Project
// DEK (vault RecordKindConvItem, canonical ProjectRecordAAD) and stored
// only as AEAD ciphertext in conversation_items; SQL never holds
// plaintext prompt or response bytes.
package conversation

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Posture is the per-project stateful posture derived from
// projects.allow_stateful_threads (DEC-CAND-06=A).
type Posture string

const (
	// PostureStatelessDefault persists zero prompt/response bytes and
	// rejects stateful references pre-dispatch.
	PostureStatelessDefault Posture = "STATELESS_DEFAULT"
	// PostureGatewayEncryptedThreads hydrates prior turns from
	// Project-DEK sealed conversation_threads/conversation_items.
	PostureGatewayEncryptedThreads Posture = "GATEWAY_ENCRYPTED_THREADS"
)

const (
	// DefaultThreadTTLMs is the opt-in thread lifetime when the project
	// row carries no positive default (AC-130-02: TTL 24h).
	DefaultThreadTTLMs int64 = 24 * 60 * 60 * 1000
	// MaxThreadTTLMs caps thread lifetime (ConversationCreateRequest
	// ttl_seconds maximum 2592000 = 30d in the frozen target contract).
	MaxThreadTTLMs int64 = 30 * 24 * 60 * 60 * 1000
	// MaxHydrationItems bounds per-turn decrypt work (O5): a thread
	// beyond the cap fails closed instead of hydrating unboundedly.
	MaxHydrationItems = 2048
	// MinThreadTTLMs floors caller-supplied lifetimes
	// (ConversationCreateRequest ttl_seconds minimum 60).
	MinThreadTTLMs int64 = 60 * 1000
)

var (
	// ErrNotFound covers missing, expired, cross-owner, and
	// crypto-shredded threads indistinguishably (BRULE-030
	// non-disclosing probe semantics, AC-130-03).
	ErrNotFound = errors.New("conversation: thread not found")
	// ErrInvalidInput indicates malformed store arguments.
	ErrInvalidInput = errors.New("conversation: invalid input")
)

// Sealer is the Project-DEK blob sealing surface required by Store;
// *vault.Store satisfies it.
type Sealer interface {
	SealProjectBlob(ctx context.Context, orgID, projectID, recordKind, recordID string, plaintext []byte) (nonce, ciphertext []byte, err error)
	UnsealProjectBlob(ctx context.Context, orgID, projectID, recordKind, recordID string, nonce, ciphertext []byte) ([]byte, error)
	EnsureProjectDEK(ctx context.Context, orgID, projectID string) (*vault.ProjectKeyMetadata, error)
}

// Thread is one conversation_threads row (metadata only; payloads live
// sealed in conversation_items).
type Thread struct {
	ID               string
	OrgID            string
	ProjectID        string
	OwnerVKeyID      string
	SubjectPseudonym *string
	HeadTurnSeq      int64
	TotalTokens      int64
	ExpiresAtMs      int64
	CreatedAtMs      int64
}

// Expired reports whether the thread lifetime has elapsed at nowMs.
func (t *Thread) Expired(nowMs int64) bool {
	return t == nil || nowMs >= t.ExpiresAtMs
}

// Item is one decrypted conversation_items turn payload.
type Item struct {
	ThreadID        string
	TurnSeq         int64
	ResponseID      string
	VendorSigFamily string
	TokenCount      int64
	CreatedAtMs     int64
	// Payload is the decrypted turn JSON (zeroized by callers after use).
	Payload []byte
}

// Store persists encrypted gateway threads on either storage engine
// under the tenant RLS model (PostgreSQL FORCE RLS via
// app.current_org_id; SQLite via explicit org/project predicates).
type Store struct {
	db      *sql.DB
	dialect port.Dialect
	sealer  Sealer
	nowMs   func() int64
}

// Config configures a Store.
type Config struct {
	DB      *sql.DB
	Dialect port.Dialect
	Sealer  Sealer
	NowMs   func() int64
}

// NewStore constructs a fail-closed Store.
func NewStore(cfg Config) (*Store, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", ErrInvalidInput)
	}
	if cfg.Sealer == nil {
		return nil, fmt.Errorf("%w: non-nil Sealer is required", ErrInvalidInput)
	}
	d := cfg.Dialect
	if d == "" {
		d = port.DetectDialect(context.Background(), cfg.DB)
	}
	now := cfg.NowMs
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Store{db: cfg.DB, dialect: d, sealer: cfg.Sealer, nowMs: now}, nil
}

// Dialect returns the store dialect.
func (s *Store) Dialect() port.Dialect { return s.dialect }

const crockfordAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

// NewThreadID mints a cnv_<26 crockford> thread identifier matching the
// frozen ConversationThreadResource pattern.
func NewThreadID() (string, error) { return mintID("cnv") }

// NewResponseID mints a tpr_<26 crockford> gateway response identifier
// usable as previous_response_id on the next turn.
func NewResponseID() (string, error) { return mintID("tpr") }

func mintID(prefix string) (string, error) {
	var raw [26]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("conversation: mint id: %w", err)
	}
	var b strings.Builder
	b.Grow(len(prefix) + 1 + 26)
	b.WriteString(prefix)
	b.WriteByte('_')
	for _, c := range raw {
		b.WriteByte(crockfordAlphabet[c&0x1f])
	}
	return b.String(), nil
}

func recordID(threadID string, turnSeq int64) string {
	// DEV-B (Tech Lead ruling): "<thread_id>:<turn_seq>" with the
	// sequence as a plain decimal integer and no other delimiters.
	return fmt.Sprintf("%s:%d", threadID, turnSeq)
}

// ProjectPosture resolves the DEC-CAND-06=A posture and default thread
// TTL for one project. A missing project is ErrNotFound (fail closed:
// callers must not treat unknown posture as opt-in).
func (s *Store) ProjectPosture(ctx context.Context, orgID, projectID string) (Posture, int64, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" {
		return "", 0, fmt.Errorf("%w: org_id and project_id are required", ErrInvalidInput)
	}
	// R1 (Code Reviewer): projects carries FORCE RLS on PostgreSQL, so
	// the read must run inside an org-scoped transaction
	// (app.current_org_id) like every sibling method; a direct s.db
	// query outside a transaction sees zero rows on PG.
	var allow bool
	var ttlMs sql.NullInt64
	err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, s.rebind(`
			SELECT allow_stateful_threads, default_thread_ttl_ms
			FROM projects WHERE org_id = ? AND id = ?`), orgID, projectID,
		).Scan(&allow, &ttlMs)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("conversation: read project posture: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	ttl := DefaultThreadTTLMs
	if ttlMs.Valid && ttlMs.Int64 > 0 {
		ttl = ttlMs.Int64
	}
	if !allow {
		return PostureStatelessDefault, ttl, nil
	}
	return PostureGatewayEncryptedThreads, ttl, nil
}

func (s *Store) rebind(query string) string { return port.Rebind(s.dialect, query) }

func (s *Store) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("conversation: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return fmt.Errorf("conversation: set org RLS context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("conversation: commit tx: %w", err)
	}
	return nil
}

// ClampTTLMs bounds a caller-supplied thread lifetime to
// [MinThreadTTLMs, MaxThreadTTLMs]; non-positive means the 24h default.
func ClampTTLMs(ttlMs int64) int64 {
	if ttlMs <= 0 {
		return DefaultThreadTTLMs
	}
	if ttlMs < MinThreadTTLMs {
		return MinThreadTTLMs
	}
	if ttlMs > MaxThreadTTLMs {
		return MaxThreadTTLMs
	}
	return ttlMs
}

// CreateThread mints and persists an empty encrypted thread. The
// Project DEK row is ensured first so the conversation_threads FK to
// project_encryption_keys holds on both engines.
func (s *Store) CreateThread(ctx context.Context, orgID, projectID, ownerVKeyID string, subjectPseudonym *string, ttlMs int64) (*Thread, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" || strings.TrimSpace(ownerVKeyID) == "" {
		return nil, fmt.Errorf("%w: org_id, project_id, and owner_vkey_id are required", ErrInvalidInput)
	}
	if _, err := s.sealer.EnsureProjectDEK(ctx, orgID, projectID); err != nil {
		return nil, fmt.Errorf("conversation: ensure project DEK: %w", err)
	}
	id, err := NewThreadID()
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	th := &Thread{
		ID: id, OrgID: orgID, ProjectID: projectID, OwnerVKeyID: ownerVKeyID,
		SubjectPseudonym: subjectPseudonym, HeadTurnSeq: 0, TotalTokens: 0,
		ExpiresAtMs: now + ClampTTLMs(ttlMs), CreatedAtMs: now,
	}
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, s.rebind(`
			INSERT INTO conversation_threads
				(id, org_id, project_id, owner_vkey_id, subject_pseudonym, head_turn_seq, total_tokens, expires_at_ms, created_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			th.ID, th.OrgID, th.ProjectID, th.OwnerVKeyID, th.SubjectPseudonym,
			th.HeadTurnSeq, th.TotalTokens, th.ExpiresAtMs, th.CreatedAtMs)
		if err != nil {
			return fmt.Errorf("conversation: insert thread: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return th, nil
}

const threadColumns = `id, org_id, project_id, owner_vkey_id, subject_pseudonym, head_turn_seq, total_tokens, expires_at_ms, created_at_ms`

func scanThread(row interface{ Scan(dest ...any) error }) (*Thread, error) {
	var th Thread
	var subj sql.NullString
	if err := row.Scan(&th.ID, &th.OrgID, &th.ProjectID, &th.OwnerVKeyID, &subj,
		&th.HeadTurnSeq, &th.TotalTokens, &th.ExpiresAtMs, &th.CreatedAtMs); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("conversation: scan thread: %w", err)
	}
	if subj.Valid {
		v := subj.String
		th.SubjectPseudonym = &v
	}
	return &th, nil
}

// GetThread returns thread metadata for its owner only. Cross-owner,
// missing, and expired threads are all ErrNotFound (BRULE-030).
func (s *Store) GetThread(ctx context.Context, orgID, projectID, threadID, ownerVKeyID string) (*Thread, error) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(ownerVKeyID) == "" {
		return nil, fmt.Errorf("%w: thread_id and owner_vkey_id are required", ErrInvalidInput)
	}
	var th *Thread
	err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		var err error
		th, err = scanThread(tx.QueryRowContext(ctx, s.rebind(`
			SELECT `+threadColumns+` FROM conversation_threads
			WHERE org_id = ? AND project_id = ? AND id = ? AND owner_vkey_id = ?`),
			orgID, projectID, threadID, ownerVKeyID))
		return err
	})
	if err != nil {
		return nil, err
	}
	if th.Expired(s.nowMs()) {
		return nil, ErrNotFound
	}
	return th, nil
}

// GetThreadByResponseID resolves the owning thread for a
// previous_response_id (tpr_*) turn handle, owner-scoped and
// expiry-checked. Unknown, cross-owner, and shredded handles are
// ErrNotFound.
func (s *Store) GetThreadByResponseID(ctx context.Context, orgID, projectID, responseID, ownerVKeyID string) (*Thread, error) {
	if strings.TrimSpace(responseID) == "" || strings.TrimSpace(ownerVKeyID) == "" {
		return nil, fmt.Errorf("%w: response_id and owner_vkey_id are required", ErrInvalidInput)
	}
	var th *Thread
	err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		var err error
		th, err = scanThread(tx.QueryRowContext(ctx, s.rebind(`
			SELECT t.id, t.org_id, t.project_id, t.owner_vkey_id, t.subject_pseudonym,
			       t.head_turn_seq, t.total_tokens, t.expires_at_ms, t.created_at_ms
			FROM conversation_items i
			JOIN conversation_threads t
			  ON t.org_id = i.org_id AND t.project_id = i.project_id AND t.id = i.thread_id
			WHERE i.org_id = ? AND i.project_id = ? AND i.response_id = ? AND t.owner_vkey_id = ?`),
			orgID, projectID, responseID, ownerVKeyID))
		return err
	})
	if err != nil {
		return nil, err
	}
	if th.Expired(s.nowMs()) {
		return nil, ErrNotFound
	}
	return th, nil
}

// AppendItem seals one turn payload under the Project DEK and appends
// it at head_turn_seq+1, advancing thread counters atomically. Only
// AEAD ciphertext (nonce-prefixed per vault sealAESGCM) reaches SQL.
// Returns the assigned turn sequence and the sealed response handle
// (minted tpr_* when responseID is empty).
func (s *Store) AppendItem(ctx context.Context, orgID, projectID, threadID, ownerVKeyID string, payload []byte, responseID, vendorSigFamily string, tokenCount int64) (int64, string, error) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(ownerVKeyID) == "" || len(payload) == 0 {
		return 0, "", fmt.Errorf("%w: thread_id, owner_vkey_id, and non-empty payload are required", ErrInvalidInput)
	}
	if tokenCount < 0 {
		tokenCount = 0
	}
	if vendorSigFamily == "" {
		vendorSigFamily = "NONE"
	}
	if strings.TrimSpace(responseID) == "" {
		minted, err := NewResponseID()
		if err != nil {
			return 0, "", err
		}
		responseID = minted
	}
	// Seal outside any store transaction: SealProjectBlob opens its
	// own vault transaction (SQLite single-writer would deadlock on a
	// nested begin). Head advancement is a CAS on head_turn_seq with
	// bounded retry for concurrent appends to the same thread.
	for attempt := 0; attempt < 4; attempt++ {
		var head int64
		err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
			th, err := scanThread(tx.QueryRowContext(ctx, s.rebind(`
				SELECT `+threadColumns+` FROM conversation_threads
				WHERE org_id = ? AND project_id = ? AND id = ? AND owner_vkey_id = ?`),
				orgID, projectID, threadID, ownerVKeyID))
			if err != nil {
				return err
			}
			if th.Expired(s.nowMs()) {
				return ErrNotFound
			}
			head = th.HeadTurnSeq
			return nil
		})
		if err != nil {
			return 0, "", err
		}
		seq := head + 1
		nonce, ciphertext, err := s.sealer.SealProjectBlob(ctx, orgID, projectID, vault.RecordKindConvItem, recordID(threadID, seq), payload)
		if err != nil {
			return 0, "", fmt.Errorf("conversation: seal item: %w", err)
		}
		clear(nonce)
		// vault ciphertext already carries the nonce prefix
		// (cipher.NewGCMWithRandomNonce); store it verbatim.
		now := s.nowMs()
		casMiss := false
		err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, s.rebind(`
				UPDATE conversation_threads
				SET head_turn_seq = ?, total_tokens = total_tokens + ?
				WHERE org_id = ? AND project_id = ? AND id = ? AND owner_vkey_id = ? AND head_turn_seq = ?`),
				seq, tokenCount, orgID, projectID, threadID, ownerVKeyID, head)
			if err != nil {
				return fmt.Errorf("conversation: advance thread head: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("conversation: advance thread head rows: %w", err)
			}
			if n == 0 {
				casMiss = true
				return nil
			}
			if _, err := tx.ExecContext(ctx, s.rebind(`
				INSERT INTO conversation_items
					(org_id, project_id, thread_id, turn_seq, response_id, vendor_sig_family, aead_ciphertext, token_count, created_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
				orgID, projectID, threadID, seq, responseID, vendorSigFamily, ciphertext, tokenCount, now); err != nil {
				return fmt.Errorf("conversation: insert item: %w", err)
			}
			return nil
		})
		clear(ciphertext)
		if err != nil {
			return 0, "", err
		}
		if casMiss {
			continue
		}
		return seq, responseID, nil
	}
	return 0, "", fmt.Errorf("%w: concurrent append contention on thread %s", ErrInvalidInput, threadID)
}

// HydrateItems decrypts all sealed items of an owned thread in turn
// order. Callers zeroize payloads after building the egress request.
func (s *Store) HydrateItems(ctx context.Context, orgID, projectID, threadID, ownerVKeyID string) ([]Item, error) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(ownerVKeyID) == "" {
		return nil, fmt.Errorf("%w: thread_id and owner_vkey_id are required", ErrInvalidInput)
	}
	type row struct {
		it Item
		ct []byte
	}
	var rows []row
	err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		th, err := scanThread(tx.QueryRowContext(ctx, s.rebind(`
			SELECT `+threadColumns+` FROM conversation_threads
			WHERE org_id = ? AND project_id = ? AND id = ? AND owner_vkey_id = ?`),
			orgID, projectID, threadID, ownerVKeyID))
		if err != nil {
			return err
		}
		if th.Expired(s.nowMs()) {
			return ErrNotFound
		}
		r, err := tx.QueryContext(ctx, s.rebind(`
			SELECT thread_id, turn_seq, response_id, vendor_sig_family, aead_ciphertext, token_count, created_at_ms
			FROM conversation_items
			WHERE org_id = ? AND project_id = ? AND thread_id = ?
			ORDER BY turn_seq ASC LIMIT ?`), orgID, projectID, threadID, MaxHydrationItems+1)
		if err != nil {
			return fmt.Errorf("conversation: list items: %w", err)
		}
		defer r.Close()
		for r.Next() {
			var rw row
			if err := r.Scan(&rw.it.ThreadID, &rw.it.TurnSeq, &rw.it.ResponseID,
				&rw.it.VendorSigFamily, &rw.ct, &rw.it.TokenCount, &rw.it.CreatedAtMs); err != nil {
				return fmt.Errorf("conversation: scan item: %w", err)
			}
			rows = append(rows, rw)
		}
		return r.Err()
	})
	if err != nil {
		return nil, err
	}
	if len(rows) > MaxHydrationItems {
		for _, rw := range rows {
			clear(rw.ct)
		}
		return nil, fmt.Errorf("%w: thread hydration exceeds %d sealed items", ErrInvalidInput, MaxHydrationItems)
	}
	items := make([]Item, 0, len(rows))
	for _, rw := range rows {
		if len(rw.ct) <= vault.NonceSizeBytes {
			clear(rw.ct)
			return nil, fmt.Errorf("%w: %v", vault.ErrDecryptionFailed, errors.New("ciphertext too short"))
		}
		pt, err := s.sealer.UnsealProjectBlob(ctx, orgID, projectID, vault.RecordKindConvItem,
			recordID(rw.it.ThreadID, rw.it.TurnSeq), rw.ct[:vault.NonceSizeBytes], rw.ct)
		clear(rw.ct)
		if err != nil {
			for _, done := range items {
				clear(done.Payload)
			}
			return nil, fmt.Errorf("conversation: unseal item seq %d: %w", rw.it.TurnSeq, err)
		}
		rw.it.Payload = pt
		items = append(items, rw.it)
	}
	return items, nil
}

// ListThreads returns metadata for threads in one org (admin surface;
// never includes payloads). projectID empty lists across projects.
func (s *Store) ListThreads(ctx context.Context, orgID, projectID string) ([]Thread, error) {
	var out []Thread
	err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		q := `SELECT ` + threadColumns + ` FROM conversation_threads WHERE org_id = ?`
		args := []any{orgID}
		if strings.TrimSpace(projectID) != "" {
			q += ` AND project_id = ?`
			args = append(args, projectID)
		}
		q += ` ORDER BY created_at_ms ASC, id ASC`
		r, err := tx.QueryContext(ctx, s.rebind(q), args...)
		if err != nil {
			return fmt.Errorf("conversation: list threads: %w", err)
		}
		defer r.Close()
		for r.Next() {
			th, err := scanThread(r)
			if err != nil {
				return err
			}
			out = append(out, *th)
		}
		return r.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetThreadByIDAdmin returns thread metadata org-scoped without an
// owner predicate (admin surface). Missing/expired is ErrNotFound.
func (s *Store) GetThreadByIDAdmin(ctx context.Context, orgID, threadID string) (*Thread, error) {
	if strings.TrimSpace(threadID) == "" {
		return nil, fmt.Errorf("%w: thread_id is required", ErrInvalidInput)
	}
	var th *Thread
	err := s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		var err error
		th, err = scanThread(tx.QueryRowContext(ctx, s.rebind(`
			SELECT `+threadColumns+` FROM conversation_threads
			WHERE org_id = ? AND id = ?`), orgID, threadID))
		return err
	})
	if err != nil {
		return nil, err
	}
	if th.Expired(s.nowMs()) {
		return nil, ErrNotFound
	}
	return th, nil
}

// DeleteThreadForOwner crypto-shreds one thread only when the caller
// owns it; missing, expired-owner, and cross-owner are ErrNotFound
// (owner-safe by construction, unlike the admin DeleteThread).
func (s *Store) DeleteThreadForOwner(ctx context.Context, orgID, projectID, threadID, ownerVKeyID string) error {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(ownerVKeyID) == "" {
		return fmt.Errorf("%w: thread_id and owner_vkey_id are required", ErrInvalidInput)
	}
	return s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := scanThread(tx.QueryRowContext(ctx, s.rebind(`
			SELECT `+threadColumns+` FROM conversation_threads
			WHERE org_id = ? AND project_id = ? AND id = ? AND owner_vkey_id = ?`), orgID, projectID, threadID, ownerVKeyID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`
			DELETE FROM conversation_items WHERE org_id = ? AND project_id = ? AND thread_id = ?`),
			orgID, projectID, threadID); err != nil {
			return fmt.Errorf("conversation: delete items: %w", err)
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`
			DELETE FROM conversation_threads WHERE org_id = ? AND project_id = ? AND id = ? AND owner_vkey_id = ?`),
			orgID, projectID, threadID, ownerVKeyID); err != nil {
			return fmt.Errorf("conversation: delete thread: %w", err)
		}
		return nil
	})
}

// DeleteThread crypto-shreds one thread: sealed items and the thread
// row are removed in one transaction, so the ciphertext is
// unrecoverable from the database. Project-DEK shredding removes the
// FK parent row and cascades identically. Missing thread is
// ErrNotFound.
func (s *Store) DeleteThread(ctx context.Context, orgID, projectID, threadID string) error {
	if strings.TrimSpace(threadID) == "" {
		return fmt.Errorf("%w: thread_id is required", ErrInvalidInput)
	}
	return s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := scanThread(tx.QueryRowContext(ctx, s.rebind(`
			SELECT `+threadColumns+` FROM conversation_threads
			WHERE org_id = ? AND project_id = ? AND id = ?`), orgID, projectID, threadID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`
			DELETE FROM conversation_items WHERE org_id = ? AND project_id = ? AND thread_id = ?`),
			orgID, projectID, threadID); err != nil {
			return fmt.Errorf("conversation: delete items: %w", err)
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`
			DELETE FROM conversation_threads WHERE org_id = ? AND project_id = ? AND id = ?`),
			orgID, projectID, threadID); err != nil {
			return fmt.Errorf("conversation: delete thread: %w", err)
		}
		return nil
	})
}
