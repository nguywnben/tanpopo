// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// SCIM 2.0 (RFC 7643/7644) provisioning service (FEAT-062): org-scoped
// scim_tp_* bearer tokens strictly isolated to the SCIM plane, user
// provisioning onto principals with external-ID correlation, group
// membership materialization into role_bindings, and atomic cascading
// offboarding revocation (<5s, legal-hold orthogonal).
package scim

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Canonical SCIM error sentinels (handler-mapped to RFC 7644 §3.12).
var (
	ErrUnauthorized        = errors.New("scim: scim_unauthorized")
	ErrPlaneNotAuthorized  = errors.New("scim: plane_not_authorized")
	ErrNotFound            = errors.New("scim: not found")
	ErrConflict            = errors.New("scim: conflict")
	ErrLastOrgOwner        = errors.New("scim: last_org_owner_protected")
	ErrInvalidInput        = errors.New("scim: invalid input")
	ErrForbidden           = errors.New("scim: forbidden")
	ErrRoleCeilingExceeded = errors.New("scim: role_ceiling_exceeded")
)

const (
	tokenPrefix     = "scim_tp_"
	tokenRandomLen  = 32
	maxMembersJSON  = 1000
	defaultTokenTTL = 365 * 24 * time.Hour
)

// Service persists SCIM directory state through the dual-DB storage port.
type Service struct {
	db      *sql.DB
	dialect port.Dialect
	audit   port.TxAuditSink
	nowMs   func() int64
	// SeverVirtualKey, when set, aborts live streams for a revoked
	// personal virtual key (wired to snapshot ActiveStreamRegistry).
	SeverVirtualKey func(keyID string)
	// SeverPrincipalSessions, when set, drops in-memory admin sessions
	// (wired to auth.LocalService.RevokePrincipalSessions).
	SeverPrincipalSessions func(principalID string)
}

// Config configures the SCIM service.
type Config struct {
	DB    *sql.DB
	Audit port.AuditSink
	NowMs func() int64
}

// NewService constructs a fail-closed SCIM service.
func NewService(cfg Config) (*Service, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	var txAudit port.TxAuditSink
	if cfg.Audit != nil {
		var ok bool
		txAudit, ok = cfg.Audit.(port.TxAuditSink)
		if !ok {
			return nil, fmt.Errorf("%w: Audit must implement port.TxAuditSink", port.ErrInvalidInput)
		}
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{db: cfg.DB, dialect: port.DetectDialect(context.Background(), cfg.DB), audit: txAudit, nowMs: nowFn}, nil
}

func scimRandomID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

func hashToken(raw string) []byte {
	h := sha256.Sum256([]byte(raw))
	return h[:]
}

// --- Tokens ----------------------------------------------------------------

// TokenRecord is a scim_tokens row projection (no secret material).
type TokenRecord struct {
	ID           string
	OrgID        string
	Name         string
	Prefix       string
	State        string
	ExpiresAtMs  int64
	LastUsedAtMs *int64
	CreatedAtMs  int64
	Version      int64
}

// CreateToken mints a scim_tp_* token; the raw secret is returned once.
func (s *Service) CreateToken(ctx context.Context, orgID, name, createdBy string, ttl time.Duration) (string, *TokenRecord, error) {
	orgID = strings.TrimSpace(orgID)
	name = strings.TrimSpace(name)
	if orgID == "" || name == "" || len(name) > 128 {
		return "", nil, fmt.Errorf("%w: org_id and name (<=128) required", ErrInvalidInput)
	}
	if ttl <= 0 {
		ttl = defaultTokenTTL
	}
	rawBytes := make([]byte, tokenRandomLen)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", nil, err
	}
	raw := tokenPrefix + hex.EncodeToString(rawBytes)
	id, err := scimRandomID("sct_")
	if err != nil {
		return "", nil, err
	}
	now := s.nowMs()
	expires := now + ttl.Milliseconds()
	prefix := raw
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	var createdByVal any
	if strings.TrimSpace(createdBy) != "" {
		// principals FK: only set when caller passed a principal-shaped id;
		// FK violation surfaces as error at insert and is mapped upstream.
		createdByVal = strings.TrimSpace(createdBy)
	}
	_, err = s.db.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO scim_tokens (id, org_id, name, token_prefix, token_sha256, created_by_principal_id, state, expires_at_ms, version, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, 'ISSUED_ACTIVE', ?, 1, ?)`),
		id, orgID, name, prefix, hashToken(raw), createdByVal, expires, now)
	if err != nil {
		return "", nil, fmt.Errorf("scim: create token: %w", err)
	}
	rec := &TokenRecord{ID: id, OrgID: orgID, Name: name, Prefix: prefix, State: "ISSUED_ACTIVE", ExpiresAtMs: expires, CreatedAtMs: now, Version: 1}
	return raw, rec, nil
}

// Authenticate resolves a raw scim_tp_* bearer to its org token record.
func (s *Service) Authenticate(ctx context.Context, raw string) (*TokenRecord, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, tokenPrefix) {
		return nil, ErrUnauthorized
	}
	var rec TokenRecord
	var lastUsed sql.NullInt64
	err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, name, token_prefix, state, expires_at_ms, last_used_at_ms, created_at_ms, version
		FROM scim_tokens WHERE token_sha256 = ?`),
		hashToken(raw)).Scan(&rec.ID, &rec.OrgID, &rec.Name, &rec.Prefix, &rec.State, &rec.ExpiresAtMs, &lastUsed, &rec.CreatedAtMs, &rec.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, fmt.Errorf("scim: lookup token: %w", err)
	}
	now := s.nowMs()
	if rec.State != "ISSUED_ACTIVE" && rec.State != "ROTATING_GRACE" {
		return nil, ErrUnauthorized
	}
	if rec.ExpiresAtMs <= now {
		return nil, ErrUnauthorized
	}
	if lastUsed.Valid {
		v := lastUsed.Int64
		rec.LastUsedAtMs = &v
	}
	// Throttle last-used bookkeeping: at most one write per token per
	// 5 minutes instead of one per authenticated request.
	if rec.LastUsedAtMs == nil || now-*rec.LastUsedAtMs >= 5*60*1000 {
		if _, uerr := s.db.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE scim_tokens SET last_used_at_ms = ? WHERE org_id = ? AND id = ?`), now, rec.OrgID, rec.ID); uerr == nil {
			v := now
			rec.LastUsedAtMs = &v
		}
	}
	return &rec, nil
}

// ListTokens returns org token metadata (never secrets/hashes).
func (s *Service) ListTokens(ctx context.Context, orgID string) ([]TokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, name, token_prefix, state, expires_at_ms, last_used_at_ms, created_at_ms, version
		FROM scim_tokens WHERE org_id = ? ORDER BY created_at_ms, id`), orgID)
	if err != nil {
		return nil, fmt.Errorf("scim: list tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []TokenRecord
	for rows.Next() {
		var rec TokenRecord
		var lastUsed sql.NullInt64
		if err := rows.Scan(&rec.ID, &rec.OrgID, &rec.Name, &rec.Prefix, &rec.State, &rec.ExpiresAtMs, &lastUsed, &rec.CreatedAtMs, &rec.Version); err != nil {
			return nil, fmt.Errorf("scim: scan token: %w", err)
		}
		if lastUsed.Valid {
			v := lastUsed.Int64
			rec.LastUsedAtMs = &v
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []TokenRecord{}
	}
	return out, nil
}

// RotateToken mints a replacement and moves the old token to grace.
func (s *Service) RotateToken(ctx context.Context, orgID, tokenID string, grace time.Duration) (string, *TokenRecord, error) {
	if grace <= 0 {
		grace = time.Hour
	}
	rec, err := s.getToken(ctx, orgID, tokenID)
	if err != nil {
		return "", nil, err
	}
	if rec.State == "REVOKED" || rec.State == "EXPIRED" {
		return "", nil, fmt.Errorf("%w: token not rotatable in state %s", ErrConflict, rec.State)
	}
	raw, newRec, err := s.CreateToken(ctx, orgID, rec.Name, "", defaultTokenTTL)
	if err != nil {
		return "", nil, err
	}
	now := s.nowMs()
	graceExpiry := now + grace.Milliseconds()
	var updErr error
	if graceExpiry < rec.ExpiresAtMs {
		_, updErr = s.db.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE scim_tokens SET state = 'ROTATING_GRACE', expires_at_ms = ?, version = version + 1
			WHERE org_id = ? AND id = ?`), graceExpiry, orgID, tokenID)
	} else {
		_, updErr = s.db.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE scim_tokens SET state = 'ROTATING_GRACE', version = version + 1
			WHERE org_id = ? AND id = ?`), orgID, tokenID)
	}
	if updErr != nil {
		if rerr := s.RevokeToken(ctx, orgID, newRec.ID); rerr != nil {
			return "", nil, fmt.Errorf("scim: rotate grace update failed (%v) and replacement revoke failed: %w", updErr, rerr)
		}
		return "", nil, fmt.Errorf("scim: rotate grace update: %w", updErr)
	}
	return raw, newRec, nil
}

// RevokeToken revokes a token (403 plane isolation is enforced by
// handlers: only admin-plane callers with token write may revoke).
func (s *Service) RevokeToken(ctx context.Context, orgID, tokenID string) error {
	now := s.nowMs()
	res, err := s.db.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE scim_tokens SET state = 'REVOKED', revoked_at_ms = ?, version = version + 1
		WHERE org_id = ? AND id = ? AND state NOT IN ('REVOKED')`), now, orgID, tokenID)
	if err != nil {
		return fmt.Errorf("scim: revoke token: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		if _, gerr := s.getToken(ctx, orgID, tokenID); gerr != nil {
			return gerr
		}
		return fmt.Errorf("%w: token already revoked", ErrConflict)
	}
	return nil
}

func (s *Service) getToken(ctx context.Context, orgID, tokenID string) (*TokenRecord, error) {
	var rec TokenRecord
	var lastUsed sql.NullInt64
	err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, name, token_prefix, state, expires_at_ms, last_used_at_ms, created_at_ms, version
		FROM scim_tokens WHERE org_id = ? AND id = ?`), orgID, tokenID,
	).Scan(&rec.ID, &rec.OrgID, &rec.Name, &rec.Prefix, &rec.State, &rec.ExpiresAtMs, &lastUsed, &rec.CreatedAtMs, &rec.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if lastUsed.Valid {
		v := lastUsed.Int64
		rec.LastUsedAtMs = &v
	}
	return &rec, nil
}

// ensureJSONStrings is a tiny local guard used by group member encoding.
func encodeMembers(ids []string) (string, error) {
	if ids == nil {
		ids = []string{}
	}
	b, err := json.Marshal(ids)
	return string(b), err
}

func decodeMembers(raw string) ([]string, error) {
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil, err
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}
