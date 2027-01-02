// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// O(1) org-disambiguated login via principal_login_directory (FEAT-060 /
// BR-060-01, ADR-CAND-12): the directory maps HMAC(email) -> principal plane
// rows so login never enumerates organizations. The HMAC key is injected via
// ServiceConfig.LoginHMACKey (composition root reads it from a 0600 file);
// when unset the directory and MFA are disabled and login transparently uses
// the legacy principals scan (pre-0059 deployments), backfilling directory
// rows once a key is configured.

const loginHMACDomain = "tanpopo-login-v1\x00"

// loginHMACEnabled reports whether directory/MFA keying is configured.
func (s *LocalService) loginHMACEnabled() bool {
	return s != nil && len(s.loginHMACKey) >= 32
}

// mfaConfigured is true when MFA enrollment/assertion material can be sealed.
func (s *LocalService) mfaConfigured() bool { return s.loginHMACEnabled() }

// emailHMAC computes the blind login-directory locator for a normalized email.
func (s *LocalService) emailHMAC(normalizedEmail string) []byte {
	mac := hmac.New(sha256.New, s.loginHMACKey)
	mac.Write([]byte(loginHMACDomain))
	mac.Write([]byte(normalizedEmail))
	return mac.Sum(nil)
}

// derivedKey stretches the configured master key into a domain-separated
// subkey (MFA sealing, WebAuthn/TOTP challenge signing).
func (s *LocalService) derivedKey(domain string) []byte {
	mac := hmac.New(sha256.New, s.loginHMACKey)
	mac.Write([]byte(domain))
	return mac.Sum(nil)
}

// upsertLoginDirectoryTx records (emailHMAC -> principal) inside tx. Insert
// conflicts on (email_hmac, org_key) are treated as already-registered (the
// mapping is a pure function of email+org, so a conflict means the row is
// already correct). Non-HUMAN_LOCAL kinds and empty emails are skipped.
func (s *LocalService) upsertLoginDirectoryTx(ctx context.Context, tx *sql.Tx, principalID, email string, orgID *string, now int64) error {
	if !s.loginHMACEnabled() {
		return nil
	}
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" || strings.TrimSpace(principalID) == "" {
		return nil
	}
	scopeKind, orgKey := scopeForOrg(orgID)
	var orgVal any
	if orgID != nil {
		orgVal = strings.TrimSpace(*orgID)
	}
	hmacBytes := s.emailHMAC(normEmail)
	insert := `
		INSERT INTO principal_login_directory (
			email_hmac, principal_id, scope_kind, org_id, org_key, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?)`
	if s.dialect == port.DialectPostgres {
		insert = `
		INSERT INTO principal_login_directory (
			email_hmac, principal_id, scope_kind, org_id, org_key, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (email_hmac, org_key) DO NOTHING`
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, insert),
		hmacBytes, principalID, scopeKind, orgVal, orgKey, now, now,
	); err != nil {
		if s.dialect == port.DialectPostgres {
			return fmt.Errorf("auth: insert login directory row: %w", err)
		}
		// SQLite has no portable ON CONFLICT here (port.Rebind is placeholder-only);
		// a uniqueness clash on the deterministic mapping is benign.
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil
		}
		return fmt.Errorf("auth: insert login directory row: %w", err)
	}
	return nil
}

// directoryCandidates returns principal ids (and orgs) for an email via the
// login directory. PG uses the plane-isolated definer locator; SQLite reads
// the directory table directly. Empty result means "fall back to scan".
func (s *LocalService) directoryCandidates(ctx context.Context, normalizedEmail, normOrg string) ([]directoryCandidate, error) {
	if !s.loginHMACEnabled() {
		return nil, nil
	}
	hmacBytes := s.emailHMAC(normalizedEmail)
	if s.dialect != port.DialectPostgres {
		q := `SELECT principal_id, scope_kind, org_id FROM principal_login_directory WHERE email_hmac = ?`
		args := []any{hmacBytes}
		if normOrg != "" {
			q += ` AND org_id = ?`
			args = append(args, normOrg)
		}
		q += ` ORDER BY created_at_ms ASC, principal_id ASC LIMIT 32`
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("auth: query login directory: %w", err)
		}
		defer func() { _ = rows.Close() }()
		return scanDirectoryRows(rows, normOrg)
	}

	// PostgreSQL: definer locator on a plain (no org GUC) tx. The function
	// branches on pool identity (SYSTEM via ops pool, TENANT via tenant pool);
	// single-pool topologies fall back to the legacy scan + backfill.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("auth: begin login directory tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT principal_id, scope_kind, org_id FROM tanpopo_lookup_login_candidates($1)`, hmacBytes)
	if err != nil {
		return nil, fmt.Errorf("auth: lookup login candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanDirectoryRows(rows, normOrg)
}

type directoryCandidate struct {
	PrincipalID string
	ScopeKind   string
	OrgID       *string
}

func scanDirectoryRows(rows *sql.Rows, normOrg string) ([]directoryCandidate, error) {
	var out []directoryCandidate
	for rows.Next() {
		var c directoryCandidate
		var orgNS sql.NullString
		if err := rows.Scan(&c.PrincipalID, &c.ScopeKind, &orgNS); err != nil {
			return nil, fmt.Errorf("auth: scan login directory: %w", err)
		}
		if orgNS.Valid {
			v := orgNS.String
			c.OrgID = &v
		} else if strings.TrimSpace(c.ScopeKind) == ScopeKindTenant {
			continue // malformed tenant row without org: ignore defensively
		}
		if normOrg != "" && (c.OrgID == nil || *c.OrgID != normOrg) {
			continue
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("auth: iterate login directory: %w", err)
	}
	return out, nil
}

// backfillLoginDirectory best-effort registers one principal in the login
// directory (post-login / post-enrollment self-healing for rows created
// before keying). Failures are swallowed: the scan fallback stays correct.
func (s *LocalService) backfillLoginDirectory(ctx context.Context, principalID, normalizedEmail string, orgID *string, now int64) {
	if !s.loginHMACEnabled() {
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
			return
		}
	}
	if err := s.upsertLoginDirectoryTx(ctx, tx, principalID, normalizedEmail, orgID, now); err != nil {
		return
	}
	_ = tx.Commit()
}
