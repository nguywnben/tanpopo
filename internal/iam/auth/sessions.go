// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Cluster-persistent admin sessions (FEAT-060 / BR-060-01, ADR-CAND-12):
// browser sessions live in the admin_sessions table on both engines so they
// survive CP restarts and replica failover. Absolute TTL is SQL-capped at
// <= 8h (SYSTEM) / <= 24h (TENANT); idle TTL is 30 minutes and slides on use.
// Revocation is update-only (revoked_at_ms): runtime pools hold no DELETE
// grant on admin_sessions.

const (
	// ScopeKindSystem / ScopeKindTenant mirror the principals/admin_sessions
	// scope_kind CHECK domain. SYSTEM rows carry org_id IS NULL and
	// org_key='__SYSTEM__' (org_1 decoupling, ADR-CAND-12).
	ScopeKindSystem = "SYSTEM"
	ScopeKindTenant = "TENANT"

	systemOrgKey = "__SYSTEM__"

	// SessionIdleTTLMs is the sliding idle lifetime of an admin session.
	SessionIdleTTLMs = 30 * 60 * 1000
	// SystemSessionMaxTTLMs caps SYSTEM absolute session lifetime (8h).
	SystemSessionMaxTTLMs = 8 * 60 * 60 * 1000
	// TenantSessionMaxTTLMs caps TENANT absolute session lifetime (24h).
	TenantSessionMaxTTLMs = 24 * 60 * 60 * 1000
	// StepUpWindowMs is the MFA step-up freshness window (<= 900s).
	StepUpWindowMs = 900 * 1000
)

// Canonical lifecycle-gate errors (FEAT-060). Mapped to the frozen canonical
// codes password_rotation_required / mfa_enrollment_required /
// mfa_step_up_required by the HTTP layer.
var (
	ErrPasswordRotationRequired = errors.New("auth: password_rotation_required")
	ErrMFAEnrollmentRequired    = errors.New("auth: mfa_enrollment_required")
	ErrMFAStepUpRequired        = errors.New("auth: mfa_step_up_required")
	ErrSessionNotFound          = errors.New("auth: session_not_found")
)

// dbSession is one admin_sessions row resolved for authentication.
type dbSession struct {
	ID              string
	PrincipalID     string
	ScopeKind       string
	OrgID           *string
	CSRFSealed      []byte // AEAD-sealed CSRF token (digest for legacy intermediate rows).
	CSRFNonce       []byte
	MFAVerified     bool
	MFAVerifiedAtMs *int64
	Revoked         bool
	IdleExpiresAtMs int64
	ExpiresAtMs     int64
	CreatedAtMs     int64
	tokenDigest     []byte // SHA-256 of the raw session token (insert-time only).
}

func scopeForOrg(orgID *string) (scopeKind, orgKey string) {
	if orgID != nil && strings.TrimSpace(*orgID) != "" {
		return ScopeKindTenant, strings.TrimSpace(*orgID)
	}
	return ScopeKindSystem, systemOrgKey
}

func (s *LocalService) sessionTTLForScope(scopeKind string) int64 {
	ttl := s.sessionTTL.Milliseconds()
	if scopeKind == ScopeKindSystem && ttl > SystemSessionMaxTTLMs {
		ttl = SystemSessionMaxTTLMs
	}
	if scopeKind == ScopeKindTenant && ttl > TenantSessionMaxTTLMs {
		ttl = TenantSessionMaxTTLMs
	}
	if ttl <= 0 {
		ttl = TenantSessionMaxTTLMs
	}
	return ttl
}

// setSessionRLSTx selects the plane-correct RLS context for a session row.
func (s *LocalService) setSessionRLSTx(ctx context.Context, tx *sql.Tx, orgID *string) error {
	if orgID != nil && strings.TrimSpace(*orgID) != "" {
		return port.SetOrgRLSTx(ctx, tx, s.dialect, strings.TrimSpace(*orgID))
	}
	return port.SetOperatorRLSTx(ctx, tx, s.dialect)
}

const sessionColumns = `id, principal_id, scope_kind, org_id, csrf_secret_sealed, csrf_nonce, mfa_verified, mfa_verified_at_ms, revoked_at_ms, idle_expires_at_ms, expires_at_ms, created_at_ms`

type sessionScanner interface{ Scan(dest ...any) error }

func scanDBSession(row sessionScanner) (*dbSession, error) {
	var (
		out       dbSession
		orgNS     sql.NullString
		csrfRaw   []byte
		csrfNonce []byte
		mfaFlex   port.FlexBool
		mfaAt     sql.NullInt64
		revokedAt sql.NullInt64
	)
	if err := row.Scan(&out.ID, &out.PrincipalID, &out.ScopeKind, &orgNS, &csrfRaw, &csrfNonce, &mfaFlex, &mfaAt, &revokedAt, &out.IdleExpiresAtMs, &out.ExpiresAtMs, &out.CreatedAtMs); err != nil {
		return nil, err
	}
	if orgNS.Valid {
		v := orgNS.String
		out.OrgID = &v
	}
	out.CSRFSealed = csrfRaw
	out.CSRFNonce = csrfNonce
	out.MFAVerified = bool(mfaFlex)
	out.Revoked = revokedAt.Valid
	if mfaAt.Valid {
		v := mfaAt.Int64
		out.MFAVerifiedAtMs = &v
	}
	return &out, nil
}

// insertSessionTx persists one admin session row inside tx. The CSRF token is
// stored only as its SHA-256 digest; the plaintext travels exclusively in the
// login response / session response for double-submit comparison. uaHash is
// the hex SHA-256 of the client User-Agent, or "" when unknown.
func (s *LocalService) insertSessionTx(ctx context.Context, tx *sql.Tx, sess *dbSession, csrfDigest []byte, csrfNonce []byte, ipPrefix, uaHash string) error {
	scopeKind, orgKey := scopeForOrg(sess.OrgID)
	var orgVal any
	if sess.OrgID != nil {
		orgVal = *sess.OrgID
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO admin_sessions (
			id, session_token_sha256, principal_id, scope_kind, org_id, org_key,
			csrf_secret_sealed, csrf_nonce, mfa_verified, mfa_verified_at_ms,
			ip_prefix, user_agent_sha256, idle_expires_at_ms, expires_at_ms,
			revoked_at_ms, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, NULL, ?)`),
		sess.ID, sess.tokenDigest, sess.PrincipalID, scopeKind, orgVal, orgKey,
		csrfDigest, csrfNonce, port.BoolVal(s.dialect, sess.MFAVerified),
		nullStringOrNil(ipPrefix), nullStringOrNil(uaHash),
		sess.IdleExpiresAtMs, sess.ExpiresAtMs, sess.CreatedAtMs,
	); err != nil {
		return fmt.Errorf("auth: insert admin session: %w", err)
	}
	return nil
}

func nullStringOrNil(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

// enforceSessionCapsTx revokes the oldest active sessions for the principal
// (and, at global scope, earliest-expiring sessions) so caps hold cluster-wide.
func (s *LocalService) enforceSessionCapsTx(ctx context.Context, tx *sql.Tx, principalID string, orgID *string, now int64) error {
	revokeOldest := func(where string, args []any, limit int) error {
		q := port.Rebind(s.dialect, `SELECT id FROM admin_sessions WHERE revoked_at_ms IS NULL AND expires_at_ms > ? AND `+where+` ORDER BY created_at_ms ASC, id ASC LIMIT ?`)
		full := append([]any{now}, args...)
		full = append(full, limit)
		rows, err := tx.QueryContext(ctx, q, full...)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		for _, id := range ids {
			idCopy := id
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE admin_sessions SET revoked_at_ms = ? WHERE id = ?`), now, idCopy); err != nil {
				return err
			}
		}
		return nil
	}

	// Per-principal cap.
	var pCount int
	if err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT COUNT(*) FROM admin_sessions
		WHERE principal_id = ? AND revoked_at_ms IS NULL AND expires_at_ms > ?`), principalID, now).Scan(&pCount); err != nil {
		return fmt.Errorf("auth: count principal sessions: %w", err)
	}
	if excess := pCount - s.maxSessionsPerPrincipal + 1; excess > 0 {
		if err := revokeOldest(`principal_id = ?`, []any{principalID}, excess); err != nil {
			return fmt.Errorf("auth: enforce per-principal session cap: %w", err)
		}
	}
	// Global cap within the plane scope (SYSTEM wide, or per-organization).
	var gCount int
	gWhere := `scope_kind = ?`
	gArgs := []any{ScopeKindSystem}
	if orgID != nil && strings.TrimSpace(*orgID) != "" {
		gWhere = `org_id = ?`
		gArgs = []any{strings.TrimSpace(*orgID)}
	}
	if err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT COUNT(*) FROM admin_sessions WHERE revoked_at_ms IS NULL AND expires_at_ms > ? AND `+gWhere), append([]any{now}, gArgs...)...).Scan(&gCount); err != nil {
		return fmt.Errorf("auth: count scoped sessions: %w", err)
	}
	if excess := gCount - s.maxActiveSessions + 1; excess > 0 {
		if err := revokeOldest(gWhere, gArgs, excess); err != nil {
			return fmt.Errorf("auth: enforce global session cap: %w", err)
		}
	}
	return nil
}

// rowQuerier abstracts *sql.DB and *sql.Tx single-row reads.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// loadSessionByDigestTx loads one session row by token digest inside an
// already plane-scoped tx. Returns ErrSessionNotFound when absent.
func (s *LocalService) loadSessionByDigestTx(ctx context.Context, tx rowQuerier, digest []byte) (*dbSession, error) {
	row := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT `+sessionColumns+` FROM admin_sessions WHERE session_token_sha256 = ?`), digest)
	sess, err := scanDBSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load admin session: %w", err)
	}
	return sess, nil
}

// loadSessionByIDTx loads one session row by id inside an already scoped tx.
func (s *LocalService) loadSessionByIDTx(ctx context.Context, tx rowQuerier, sessionID string) (*dbSession, error) {
	row := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT `+sessionColumns+` FROM admin_sessions WHERE id = ?`), sessionID)
	sess, err := scanDBSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load admin session: %w", err)
	}
	return sess, nil
}

// resolveSessionByDigest finds the session row for a raw token digest across
// planes. SQLite reads directly. PostgreSQL first calls the plane-isolated
// definer resolver tanpopo_resolve_admin_session (O(1), split-deployment
// correct), then falls back to scoped digest selects for single-pool Mode A
// topologies where SESSION_USER cannot express both planes.
func (s *LocalService) resolveSessionByDigest(ctx context.Context, digest []byte) (*dbSession, error) {
	if s.dialect != port.DialectPostgres {
		return s.loadSessionByDigestTx(ctx, s.db, digest)
	}

	// Definer path: plain tx, deliberately no org GUC (the function rejects
	// tenant-scoped txs and branches on the pool identity).
	{
		tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if txErr == nil {
			var sessionID, scopeKind, principalID string
			var orgNS sql.NullString
			err := tx.QueryRowContext(ctx, `SELECT session_id, scope_kind, org_id, principal_id FROM tanpopo_resolve_admin_session($1) LIMIT 1`, digest).
				Scan(&sessionID, &scopeKind, &orgNS, &principalID)
			_ = tx.Rollback()
			if err == nil {
				var orgCopy *string
				if orgNS.Valid {
					v := orgNS.String
					orgCopy = &v
				}
				if sess, lerr := s.loadSessionByIDScoped(ctx, sessionID, orgCopy); lerr == nil {
					return sess, nil
				}
			}
		}
	}

	// Fallback: SYSTEM (ops) scoped select by digest.
	if sess, err := s.loadSessionByDigestScoped(ctx, digest, nil); err == nil {
		return sess, nil
	}
	// Fallback: iterate organizations (cached list; only reached on
	// single-pool deployments where the definer plane split cannot apply).
	orgIDs, err := s.listAllOrgIDsCached(ctx)
	if err != nil {
		return nil, ErrSessionNotFound
	}
	for _, oid := range orgIDs {
		orgCopy := oid
		if sess, err := s.loadSessionByDigestScoped(ctx, digest, &orgCopy); err == nil {
			return sess, nil
		}
	}
	return nil, ErrSessionNotFound
}

func (s *LocalService) loadSessionByDigestScoped(ctx context.Context, digest []byte, orgID *string) (*dbSession, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	return s.loadSessionByDigestTx(ctx, tx, digest)
}

func (s *LocalService) loadSessionByIDScoped(ctx context.Context, sessionID string, orgID *string) (*dbSession, error) {
	if s.dialect != port.DialectPostgres {
		row := s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM admin_sessions WHERE id = ?`, sessionID)
		sess, err := scanDBSession(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return sess, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	return s.loadSessionByIDTx(ctx, tx, sessionID)
}

// orgListCacheTTLMs bounds how long the Mode-A fallback org list may be
// reused by the session/token digest resolvers. A newly created org's
// tokens/sessions resolve via the definer path immediately; on
// single-pool fallbacks they become visible within one TTL window.
const orgListCacheTTLMs = 60_000

func (s *LocalService) listAllOrgIDsCached(ctx context.Context) ([]string, error) {
	s.orgListMu.Lock()
	defer s.orgListMu.Unlock()
	now := s.nowMs()
	if s.orgListCache != nil && now-s.orgListCachedAtMs < orgListCacheTTLMs {
		return append([]string(nil), s.orgListCache...), nil
	}
	ids, err := s.listAllOrgIDs(ctx)
	if err != nil {
		return nil, err
	}
	s.orgListCache = ids
	s.orgListCachedAtMs = now
	return append([]string(nil), ids...), nil
}

func (s *LocalService) listAllOrgIDs(ctx context.Context) ([]string, error) {
	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, `SELECT id FROM organizations ORDER BY id ASC`)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, err
	}
	return port.ListOrgIDsTx(ctx, tx, s.dialect)
}

// slideSessionIdleTx extends the idle deadline when it is close to lapsing,
// bounded by the absolute expiry (BR-060-01: <= 30m idle TTL).
func (s *LocalService) slideSessionIdleTx(ctx context.Context, tx *sql.Tx, sess *dbSession, now int64) error {
	next := now + SessionIdleTTLMs
	if next >= sess.ExpiresAtMs {
		next = sess.ExpiresAtMs
	}
	if sess.IdleExpiresAtMs >= next || sess.IdleExpiresAtMs-now > SessionIdleTTLMs/2 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE admin_sessions SET idle_expires_at_ms = ? WHERE id = ?`), next, sess.ID); err != nil {
		return fmt.Errorf("auth: slide session idle expiry: %w", err)
	}
	return nil
}

// revokeSessionByIDTx marks one session revoked inside tx.
func (s *LocalService) revokeSessionByIDTx(ctx context.Context, tx *sql.Tx, sessionID string, now int64) error {
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE admin_sessions SET revoked_at_ms = ? WHERE id = ? AND revoked_at_ms IS NULL`), now, sessionID); err != nil {
		return fmt.Errorf("auth: revoke admin session: %w", err)
	}
	return nil
}

// SessionView is the safe, client-facing projection of one admin session.
type SessionView struct {
	SessionID         string `json:"session_id"`
	PrincipalID       string `json:"principal_id"`
	CreatedAtMs       int64  `json:"created_at_ms"`
	IdleExpiresAtMs   int64  `json:"idle_expires_at_ms"`
	ExpiresAtMs       int64  `json:"expires_at_ms"`
	MFAVerified       bool   `json:"mfa_verified"`
	MFAVerifiedAtMs   *int64 `json:"mfa_verified_at_ms,omitempty"`
	StepUpExpiresAtMs *int64 `json:"step_up_expires_at_ms,omitempty"`
	Current           bool   `json:"current"`
	IPPrefix          string `json:"ip_prefix,omitempty"`
}

// ListSessions returns the principal's active sessions (newest first).
func (s *LocalService) ListSessions(ctx context.Context, principalID string, orgID *string, currentRawToken string) ([]SessionView, error) {
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return nil, fmt.Errorf("%w: principal_id required", port.ErrInvalidInput)
	}
	now := s.nowMs()
	query := `SELECT ` + sessionColumns + `, COALESCE(ip_prefix, '') FROM admin_sessions
		WHERE principal_id = ? AND revoked_at_ms IS NULL AND expires_at_ms > ? AND idle_expires_at_ms > ?
		ORDER BY created_at_ms DESC, id DESC LIMIT 100`
	var currentDigest [32]byte
	hasCurrent := strings.TrimSpace(currentRawToken) != ""
	if hasCurrent {
		currentDigest = sha256.Sum256([]byte(strings.TrimSpace(currentRawToken)))
	}

	scanAll := func(rows *sql.Rows) ([]SessionView, error) {
		defer func() { _ = rows.Close() }()
		var out []SessionView
		for rows.Next() {
			sess, ip, err := scanSessionWithIP(rows)
			if err != nil {
				return nil, err
			}
			v := SessionView{
				SessionID: sess.ID, PrincipalID: sess.PrincipalID, CreatedAtMs: sess.CreatedAtMs,
				IdleExpiresAtMs: sess.IdleExpiresAtMs, ExpiresAtMs: sess.ExpiresAtMs,
				MFAVerified: sess.MFAVerified, MFAVerifiedAtMs: sess.MFAVerifiedAtMs, IPPrefix: ip,
			}
			if sess.MFAVerified && sess.MFAVerifiedAtMs != nil {
				exp := *sess.MFAVerifiedAtMs + StepUpWindowMs
				v.StepUpExpiresAtMs = &exp
			}
			out = append(out, v)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// Mark current by digest equality against the stored row digests:
		// re-resolve cheaply only when a current token was supplied.
		if hasCurrent {
			if cur, err := s.resolveSessionByDigest(ctx, currentDigest[:]); err == nil {
				for i := range out {
					if out[i].SessionID == cur.ID {
						out[i].Current = true
					}
				}
			}
		}
		return out, nil
	}

	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, query, principalID, now, now)
		if err != nil {
			return nil, fmt.Errorf("auth: list sessions: %w", err)
		}
		return scanAll(rows)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, query), principalID, now, now)
	if err != nil {
		return nil, fmt.Errorf("auth: list sessions: %w", err)
	}
	return scanAll(rows)
}

func scanSessionWithIP(row sessionScanner) (*dbSession, string, error) {
	var (
		out       dbSession
		orgNS     sql.NullString
		csrfRaw   []byte
		csrfNonce []byte
		mfaFlex   port.FlexBool
		mfaAt     sql.NullInt64
		revokedAt sql.NullInt64
		ipNS      sql.NullString
	)
	if err := row.Scan(&out.ID, &out.PrincipalID, &out.ScopeKind, &orgNS, &csrfRaw, &csrfNonce, &mfaFlex, &mfaAt, &revokedAt, &out.IdleExpiresAtMs, &out.ExpiresAtMs, &out.CreatedAtMs, &ipNS); err != nil {
		return nil, "", err
	}
	if orgNS.Valid {
		v := orgNS.String
		out.OrgID = &v
	}
	out.CSRFSealed = csrfRaw
	out.CSRFNonce = csrfNonce
	out.MFAVerified = bool(mfaFlex)
	out.Revoked = revokedAt.Valid
	if mfaAt.Valid {
		v := mfaAt.Int64
		out.MFAVerifiedAtMs = &v
	}
	return &out, ipNS.String, nil
}

// RevokeSession revokes one of the principal's own sessions (self-service,
// BR-060-03). Cross-principal targets fail closed as not-found.
func (s *LocalService) RevokeSession(ctx context.Context, principalID string, orgID *string, sessionID string) error {
	principalID = strings.TrimSpace(principalID)
	sessionID = strings.TrimSpace(sessionID)
	if principalID == "" || sessionID == "" {
		return fmt.Errorf("%w: principal_id and session_id required", port.ErrInvalidInput)
	}
	return s.withSessionTx(ctx, orgID, func(tx *sql.Tx) error {
		sess, err := s.loadSessionByIDTx(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if sess.PrincipalID != principalID {
			return ErrSessionNotFound
		}
		return s.revokeSessionByIDTx(ctx, tx, sessionID, s.nowMs())
	})
}

// RevokeOtherSessions revokes every session of the principal except the one
// identified by currentRawToken ("Revoke All Others", AC-060-03).
func (s *LocalService) RevokeOtherSessions(ctx context.Context, principalID string, orgID *string, currentRawToken string) (int, error) {
	principalID = strings.TrimSpace(principalID)
	currentRawToken = strings.TrimSpace(currentRawToken)
	if principalID == "" || currentRawToken == "" {
		return 0, fmt.Errorf("%w: principal_id and current session token required", port.ErrInvalidInput)
	}
	digest := sha256.Sum256([]byte(currentRawToken))
	current, err := s.resolveSessionByDigest(ctx, digest[:])
	if err != nil || current.PrincipalID != principalID {
		return 0, ErrSessionNotFound
	}
	now := s.nowMs()
	revoked := 0
	err = s.withSessionTx(ctx, orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_sessions SET revoked_at_ms = ?
			WHERE principal_id = ? AND id <> ? AND revoked_at_ms IS NULL`), now, principalID, current.ID)
		if err != nil {
			return fmt.Errorf("auth: revoke other sessions: %w", err)
		}
		n, _ := res.RowsAffected()
		revoked = int(n)
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.sessions_revoked_others", "principal", principalID, `{}`)
	return revoked, nil
}

// withSessionTx runs fn inside a plane-scoped write tx and commits on success.
func (s *LocalService) withSessionTx(ctx context.Context, orgID *string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("auth: begin session tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("auth: commit session tx: %w", err)
	}
	return nil
}

// principalFlags carries the live gate inputs for one principal.
type principalFlags struct {
	Status             string
	Version            int64
	Email              string
	Kind               string
	ScopeKind          string
	MFARequired        bool
	PasswordMustRotate bool
	UpdatedAtMs        int64
}

// loadPrincipalFlags reads status/version/gate flags under the correct plane.
func (s *LocalService) loadPrincipalFlags(ctx context.Context, principalID string, orgID *string) (*principalFlags, error) {
	q := port.Rebind(s.dialect, `SELECT status, version, email_or_sub, kind, COALESCE(scope_kind,'TENANT'), mfa_required, password_must_rotate, updated_at_ms FROM principals WHERE id = ?`)
	scan := func(row sessionScanner) (*principalFlags, error) {
		var f principalFlags
		var mfaFlex, rotFlex port.FlexBool
		if err := row.Scan(&f.Status, &f.Version, &f.Email, &f.Kind, &f.ScopeKind, &mfaFlex, &rotFlex, &f.UpdatedAtMs); err != nil {
			return nil, err
		}
		f.MFARequired = bool(mfaFlex)
		f.PasswordMustRotate = bool(rotFlex)
		return &f, nil
	}
	if s.dialect != port.DialectPostgres {
		f, err := scan(s.db.QueryRowContext(ctx, q, principalID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return f, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	f, serr := scan(tx.QueryRowContext(ctx, q, principalID))
	if errors.Is(serr, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	return f, serr
}

// mfaGateRequired reports whether the principal must hold a verified MFA
// factor before general API use (BR-060-02): explicit mfa_required, or any
// SYSTEM operator once MFA keying is configured.
func (s *LocalService) mfaGateRequired(f *principalFlags) bool {
	if f == nil || !s.mfaConfigured() {
		return false
	}
	if f.MFARequired {
		return true
	}
	return f.ScopeKind == ScopeKindSystem
}

// hasVerifiedMFA reports whether the principal owns a verified, unrevoked
// enrollment. Cross-plane reads stay inside the caller's session scope.
func (s *LocalService) hasVerifiedMFA(ctx context.Context, principalID string, orgID *string) (bool, error) {
	q := port.Rebind(s.dialect, `SELECT COUNT(*) FROM mfa_enrollments WHERE principal_id = ? AND verified = `+port.BoolExpr(s.dialect, true)+` AND revoked_at_ms IS NULL`)
	run := func(qr interface {
		QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	}) (bool, error) {
		var n int
		if err := qr.QueryRowContext(ctx, q, principalID).Scan(&n); err != nil {
			return false, err
		}
		return n > 0, nil
	}
	if s.dialect != port.DialectPostgres {
		return run(s.db)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return false, err
	}
	return run(tx)
}

// stepUpFresh reports whether the session holds step-up-grade MFA proof
// verified within the <= 900s window.
func stepUpFresh(sess *dbSession, now int64) bool {
	if sess == nil || !sess.MFAVerified || sess.MFAVerifiedAtMs == nil {
		return false
	}
	age := now - *sess.MFAVerifiedAtMs
	return age >= 0 && age <= StepUpWindowMs
}

// RequireStepUp fails closed with ErrMFAStepUpRequired unless the session
// carries fresh step-up proof. Exported for destructive-action handlers.
func RequireStepUp(info *SessionInfo, nowMs int64) error {
	if info == nil || !info.MFAVerified || info.MFAVerifiedAtMs == nil {
		return ErrMFAStepUpRequired
	}
	age := nowMs - *info.MFAVerifiedAtMs
	if age < 0 || age > StepUpWindowMs {
		return ErrMFAStepUpRequired
	}
	return nil
}

// csrfMatches compares a presented double-submit token against the stored
// sealed token (or legacy digest rows) in constant time.
func (s *LocalService) csrfMatches(presented string, sess *dbSession) bool {
	if len(presented) < MinCSRFTokenLength || sess == nil || len(sess.CSRFSealed) == 0 {
		return false
	}
	if plaintext, err := openMFA(s.csrfKey, sess.CSRFSealed, sess.CSRFNonce); err == nil {
		return subtle.ConstantTimeCompare([]byte(presented), plaintext) == 1
	}
	digest := sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(digest[:], sess.CSRFSealed) == 1
}

// csrfPlaintext recovers the stored CSRF token when sealed with this
// instance's key ("" for legacy digest rows / foreign ephemeral keys).
func (s *LocalService) csrfPlaintext(sess *dbSession) string {
	if sess == nil {
		return ""
	}
	plaintext, err := openMFA(s.csrfKey, sess.CSRFSealed, sess.CSRFNonce)
	if err != nil {
		return ""
	}
	return string(plaintext)
}

// ChangePassword rotates the caller's own password after verifying the
// current one, clears the rotation gate, and revokes every other session
// (BR-060-02 interstitial completion). Service-layer surface: the frozen
// target OpenAPI contract carries no self-service password operation, so the
// HTTP route ships with that contract's program amendment; console and CLI
// callers consume this method through the composition root meanwhile.
func (s *LocalService) ChangePassword(ctx context.Context, principalID string, orgID *string, currentPassword, newPassword, keepSessionToken string) error {
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return fmt.Errorf("%w: principal_id required", port.ErrInvalidInput)
	}
	if len(newPassword) < MinOwnerPasswordLength {
		return fmt.Errorf("%w: password must be at least %d characters", port.ErrInvalidInput, MinOwnerPasswordLength)
	}
	flags, err := s.loadPrincipalFlags(ctx, principalID, orgID)
	if err != nil {
		return err
	}
	if flags.Status != PrincipalStatusActive {
		return ErrPrincipalInactive
	}
	// Load the stored hash under the same plane.
	var storedHash sql.NullString
	hq := port.Rebind(s.dialect, `SELECT password_argon2id FROM principals WHERE id = ?`)
	loadHash := func(qr interface {
		QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	}) error {
		return qr.QueryRowContext(ctx, hq, principalID).Scan(&storedHash)
	}
	if s.dialect != port.DialectPostgres {
		if err := loadHash(s.db); err != nil {
			return fmt.Errorf("auth: load password hash: %w", err)
		}
	} else {
		tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if txErr != nil {
			return txErr
		}
		if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
			_ = tx.Rollback()
			return err
		}
		err = loadHash(tx)
		_ = tx.Rollback()
		if err != nil {
			return fmt.Errorf("auth: load password hash: %w", err)
		}
	}
	if !storedHash.Valid || storedHash.String == "" {
		return ErrInvalidCredentials
	}
	ok, err := s.verifyPasswordWithSemaphore(ctx, currentPassword, storedHash.String)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidCredentials
	}
	newHash, err := HashPasswordWithParams(newPassword, s.argon2)
	if err != nil {
		return err
	}
	now := s.nowMs()
	err = s.withSessionTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE principals SET password_argon2id = ?, password_must_rotate = `+port.BoolExpr(s.dialect, false)+`, version = version + 1, updated_at_ms = ? WHERE id = ?`),
			newHash, now, principalID); err != nil {
			return fmt.Errorf("auth: persist password rotation: %w", err)
		}
		if strings.TrimSpace(keepSessionToken) != "" {
			digest := sha256.Sum256([]byte(strings.TrimSpace(keepSessionToken)))
			if cur, rerr := s.loadSessionByDigestTx(ctx, tx, digest[:]); rerr == nil {
				if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
					UPDATE admin_sessions SET revoked_at_ms = ? WHERE principal_id = ? AND id <> ? AND revoked_at_ms IS NULL`),
					now, principalID, cur.ID); err != nil {
					return fmt.Errorf("auth: revoke other sessions on rotation: %w", err)
				}
				// Reissue marker: the kept session predates this rotation's
				// principals.updated_at_ms bump; align created_at_ms so the
				// stale-session guard in Authenticate keeps it alive.
				if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
					UPDATE admin_sessions SET created_at_ms = ? WHERE id = ?`), now, cur.ID); err != nil {
					return fmt.Errorf("auth: reissue kept session on rotation: %w", err)
				}
			}
		} else {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
				UPDATE admin_sessions SET revoked_at_ms = ? WHERE principal_id = ? AND revoked_at_ms IS NULL`),
				now, principalID); err != nil {
				return fmt.Errorf("auth: revoke sessions on rotation: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.password_rotated", "principal", principalID, `{}`)
	return nil
}
