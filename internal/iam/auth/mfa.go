// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Local MFA (FEAT-060 / BR-060-02, ADR-CAND-12): RFC 6238 TOTP (SHA-1, 6
// digits, 30s steps, +-1 skew, replay-fenced counters), single-use recovery
// codes, and <= 900s session step-up. Secrets are AES-256-GCM sealed with a
// key derived from ServiceConfig.LoginHMACKey; enrollment rows live in
// mfa_enrollments (verified/revoked fencing, sign_count monotonicity).

const (
	FactorTOTP     = "TOTP_SHA1"
	FactorWebAuthn = "WEBAUTHN_PASSKEY"
	FactorRecovery = "RECOVERY_CODE_SET"

	totpStepSeconds   = 30
	totpDigits        = 6
	recoveryCodeCount = 10
)

var (
	ErrMFANotConfigured  = errors.New("auth: mfa_not_configured")
	ErrMFAInvalidCode    = errors.New("auth: invalid_mfa_code")
	ErrMFAEnrollmentGone = errors.New("auth: mfa_enrollment_not_found")
)

// MFAEnrollmentView is the safe projection of one mfa_enrollments row.
type MFAEnrollmentView struct {
	ID           string `json:"id"`
	PrincipalID  string `json:"principal_id"`
	FactorKind   string `json:"factor_kind"`
	Label        string `json:"label"`
	Verified     bool   `json:"verified"`
	CreatedAtMs  int64  `json:"created_at_ms"`
	LastUsedAtMs *int64 `json:"last_used_at_ms,omitempty"`
	CredentialID string `json:"credential_id,omitempty"`
}

// TOTPEnrollmentStart is returned once at enrollment: the base32 secret and
// otpauth URI for authenticator provisioning.
type TOTPEnrollmentStart struct {
	EnrollmentID string `json:"enrollment_id"`
	FactorKind   string `json:"factor_kind"`
	SecretBase32 string `json:"secret_base32"`
	OTPAuthURI   string `json:"otpauth_uri"`
	Label        string `json:"label"`
}

// RecoveryCodesIssue is returned once at generation; only digests persist.
type RecoveryCodesIssue struct {
	EnrollmentID string   `json:"enrollment_id"`
	FactorKind   string   `json:"factor_kind"`
	Codes        []string `json:"codes"`
}

func (s *LocalService) mfaSealKey() ([]byte, error) {
	if !s.mfaConfigured() {
		return nil, ErrMFANotConfigured
	}
	return s.derivedKey("tanpopo-mfa-seal-v1\x00"), nil
}

func sealMFA(key, plaintext []byte) (sealed, nonce []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return gcm.Seal(nil, nonce, plaintext, nil), nonce, nil
}

func openMFA(key, sealed, nonce []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, sealed, nil)
}

func totpCode(secret []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, secret)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binaryCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", binaryCode%1_000_000)
}

// verifyTOTPCounter accepts steps t-1..t+1 with strict replay fencing:
// the matched counter must exceed every previously accepted counter.
func verifyTOTPCounter(secret []byte, presented string, nowMs, lastCounter int64) (int64, bool) {
	presented = strings.TrimSpace(presented)
	if len(presented) != totpDigits {
		return 0, false
	}
	for _, tc := range presented {
		if tc < '0' || tc > '9' {
			return 0, false
		}
	}
	t := nowMs / (totpStepSeconds * 1000)
	for _, delta := range []int64{0, -1, 1} {
		c := t + delta
		if c <= lastCounter || c < 0 {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(totpCode(secret, uint64(c))), []byte(presented)) == 1 {
			return c, true
		}
	}
	return 0, false
}

type mfaRow struct {
	ID           string
	FactorKind   string
	Label        string
	Sealed       []byte
	Nonce        []byte
	CredentialID string
	SignCount    int64
	Verified     bool
	CreatedAtMs  int64
	LastUsedAtMs *int64
}

const mfaColumns = `id, factor_kind, label, sealed_secret_or_cose_key, aead_nonce, COALESCE(webauthn_credential_id,''), sign_count, verified, created_at_ms, last_used_at_ms`

func scanMFARow(row interface{ Scan(...any) error }) (*mfaRow, error) {
	var (
		r       mfaRow
		flex    port.FlexBool
		lastUse sql.NullInt64
		nonce   []byte
	)
	if err := row.Scan(&r.ID, &r.FactorKind, &r.Label, &r.Sealed, &nonce, &r.CredentialID, &r.SignCount, &flex, &r.CreatedAtMs, &lastUse); err != nil {
		return nil, err
	}
	r.Nonce = nonce
	r.Verified = bool(flex)
	if lastUse.Valid {
		v := lastUse.Int64
		r.LastUsedAtMs = &v
	}
	return &r, nil
}

// withMFATx runs fn in a plane-scoped write tx (org or SYSTEM ops).
func (s *LocalService) withMFATx(ctx context.Context, orgID *string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("auth: begin MFA tx: %w", err)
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
		return fmt.Errorf("auth: commit MFA tx: %w", err)
	}
	return nil
}

// repairPrincipalScopeTx normalizes legacy principals.org_key/scope_kind so
// the composite FK to mfa_enrollments holds for pre-0059 rows (SQLite rows
// minted before scope columns were written explicitly).
func (s *LocalService) repairPrincipalScopeTx(ctx context.Context, tx *sql.Tx, principalID string, orgID *string) error {
	scopeKind, orgKey := scopeForOrg(orgID)
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE principals SET scope_kind = ?, org_key = ? WHERE id = ?`), scopeKind, orgKey, principalID); err != nil {
		return fmt.Errorf("auth: repair principal scope: %w", err)
	}
	return nil
}

func (s *LocalService) insertMFARowTx(ctx context.Context, tx *sql.Tx, principalID string, orgID *string, factorKind, label string, sealed, nonce []byte, credentialID string, verified bool, signCount, now int64) (string, error) {
	rawID, err := idgen.New(idgen.PrefixPrincipal)
	if err != nil {
		return "", err
	}
	id := "mfa_" + rawID[len(idgen.PrefixPrincipal)+1:]
	scopeKind, orgKey := scopeForOrg(orgID)
	var orgVal any
	if orgID != nil {
		orgVal = *orgID
	}
	var credVal any
	if credentialID != "" {
		credVal = credentialID
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO mfa_enrollments (
			id, principal_id, scope_kind, org_id, org_key, factor_kind, label,
			sealed_secret_or_cose_key, aead_nonce, webauthn_credential_id,
			sign_count, verified, last_used_at_ms, revoked_at_ms, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?)`),
		id, principalID, scopeKind, orgVal, orgKey, factorKind, label,
		sealed, nonce, credVal, signCount, port.BoolVal(s.dialect, verified), now,
	); err != nil {
		return "", fmt.Errorf("auth: insert MFA enrollment: %w", err)
	}
	return id, nil
}

func (s *LocalService) revokeFactorTx(ctx context.Context, tx *sql.Tx, principalID, factorKind string, now int64) error {
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE mfa_enrollments SET revoked_at_ms = ?
		WHERE principal_id = ? AND factor_kind = ? AND revoked_at_ms IS NULL`), now, principalID, factorKind); err != nil {
		return fmt.Errorf("auth: revoke prior MFA factor: %w", err)
	}
	return nil
}

// loadMFARowTx loads the principal's active enrollment of one factor kind.
func (s *LocalService) loadMFARowTx(ctx context.Context, tx rowQuerier, principalID, factorKind string, requireVerified bool) (*mfaRow, error) {
	q := port.Rebind(s.dialect, `SELECT `+mfaColumns+` FROM mfa_enrollments
		WHERE principal_id = ? AND factor_kind = ? AND revoked_at_ms IS NULL`)
	if requireVerified {
		q += ` AND verified = ` + port.BoolExpr(s.dialect, true)
	}
	q += ` ORDER BY created_at_ms DESC, id DESC LIMIT 1`
	row, err := scanMFARow(tx.QueryRowContext(ctx, q, principalID, factorKind))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMFAEnrollmentGone
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load MFA enrollment: %w", err)
	}
	return row, nil
}

// EnrollTOTP starts TOTP enrollment: a fresh unverified enrollment is sealed
// alongside any prior verified factor, which stays active until the
// replacement is proven (VerifyTOTPEnrollment revokes it only then).
// Stale unverified enrollments are revoked so at most one pending
// enrollment exists. Verify with VerifyTOTPEnrollment.
func (s *LocalService) EnrollTOTP(ctx context.Context, principalID string, orgID *string, label string) (*TOTPEnrollmentStart, error) {
	key, err := s.mfaSealKey()
	if err != nil {
		return nil, err
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return nil, fmt.Errorf("%w: principal_id required", port.ErrInvalidInput)
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "TOTP authenticator"
	}
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	sealed, nonce, err := sealMFA(key, secret)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	var enrollmentID string
	err = s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		if err := s.repairPrincipalScopeTx(ctx, tx, principalID, orgID); err != nil {
			return err
		}
		// Revoke only stale UNVERIFIED TOTP enrollments; a verified factor
		// survives until its replacement is proven in VerifyTOTPEnrollment.
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET revoked_at_ms = ?
			WHERE principal_id = ? AND factor_kind = ? AND verified = `+port.BoolExpr(s.dialect, false)+` AND revoked_at_ms IS NULL`), now, principalID, FactorTOTP); err != nil {
			return fmt.Errorf("auth: revoke stale unverified TOTP enrollments: %w", err)
		}
		id, err := s.insertMFARowTx(ctx, tx, principalID, orgID, FactorTOTP, label, sealed, nonce, "", false, 0, now)
		enrollmentID = id
		return err
	})
	if err != nil {
		return nil, err
	}
	flags, _ := s.loadPrincipalFlags(ctx, principalID, orgID)
	accountName := principalID
	if flags != nil && flags.Email != "" {
		accountName = flags.Email
	}
	secretB32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	otpauth := "otpauth://totp/" + url.PathEscape("Tanpopo:"+accountName) +
		"?secret=" + secretB32 + "&issuer=Tanpopo&algorithm=SHA1&digits=6&period=30"
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.mfa_totp_enroll_started", "mfa_enrollment", enrollmentID, `{}`)
	return &TOTPEnrollmentStart{
		EnrollmentID: enrollmentID, FactorKind: FactorTOTP,
		SecretBase32: secretB32, OTPAuthURI: otpauth, Label: label,
	}, nil
}

// VerifyTOTPEnrollment completes TOTP enrollment by proving possession once.
func (s *LocalService) VerifyTOTPEnrollment(ctx context.Context, principalID string, orgID *string, code string) error {
	key, err := s.mfaSealKey()
	if err != nil {
		return err
	}
	now := s.nowMs()
	return s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		row, err := s.loadMFARowTx(ctx, tx, principalID, FactorTOTP, false)
		if err != nil {
			return err
		}
		if row.Verified {
			return ErrMFAInvalidCode
		}
		secret, err := openMFA(key, row.Sealed, row.Nonce)
		if err != nil {
			return fmt.Errorf("auth: open TOTP secret: %w", err)
		}
		counter, ok := verifyTOTPCounter(secret, code, now, row.SignCount)
		if !ok {
			return ErrMFAInvalidCode
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET verified = `+port.BoolExpr(s.dialect, true)+`, sign_count = ?, last_used_at_ms = ?
			WHERE id = ?`), counter, now, row.ID); err != nil {
			return fmt.Errorf("auth: mark TOTP verified: %w", err)
		}
		// Replacement proven: retire every other TOTP enrollment now.
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET revoked_at_ms = ?
			WHERE principal_id = ? AND factor_kind = ? AND id <> ? AND revoked_at_ms IS NULL`), now, principalID, FactorTOTP, row.ID); err != nil {
			return fmt.Errorf("auth: revoke replaced TOTP enrollments: %w", err)
		}
		return nil
	})
}

// AssertTOTP verifies one TOTP assertion against the verified enrollment
// (replay-fenced). Used by step-up flows.
func (s *LocalService) AssertTOTP(ctx context.Context, principalID string, orgID *string, code string) error {
	key, err := s.mfaSealKey()
	if err != nil {
		return err
	}
	now := s.nowMs()
	return s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		row, err := s.loadMFARowTx(ctx, tx, principalID, FactorTOTP, true)
		if err != nil {
			return err
		}
		secret, err := openMFA(key, row.Sealed, row.Nonce)
		if err != nil {
			return fmt.Errorf("auth: open TOTP secret: %w", err)
		}
		counter, ok := verifyTOTPCounter(secret, code, now, row.SignCount)
		if !ok {
			return ErrMFAInvalidCode
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET sign_count = ?, last_used_at_ms = ? WHERE id = ?`),
			counter, now, row.ID); err != nil {
			return fmt.Errorf("auth: update TOTP sign count: %w", err)
		}
		return nil
	})
}

func recoveryCodeDigest(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

func newRecoveryCode() (string, error) {
	raw := make([]byte, 10)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	return enc[:5] + "-" + enc[5:10], nil
}

// GenerateRecoveryCodes issues a fresh single-use recovery-code set,
// revoking the prior set. Plaintext codes return exactly once.
func (s *LocalService) GenerateRecoveryCodes(ctx context.Context, principalID string, orgID *string) (*RecoveryCodesIssue, error) {
	key, err := s.mfaSealKey()
	if err != nil {
		return nil, err
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return nil, fmt.Errorf("%w: principal_id required", port.ErrInvalidInput)
	}
	codes := make([]string, 0, recoveryCodeCount)
	digests := make([]string, 0, recoveryCodeCount)
	for i := 0; i < recoveryCodeCount; i++ {
		code, err := newRecoveryCode()
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
		digests = append(digests, recoveryCodeDigest(code))
	}
	payload, err := json.Marshal(digests)
	if err != nil {
		return nil, err
	}
	sealed, nonce, err := sealMFA(key, payload)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	var enrollmentID string
	err = s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		if err := s.repairPrincipalScopeTx(ctx, tx, principalID, orgID); err != nil {
			return err
		}
		if err := s.revokeFactorTx(ctx, tx, principalID, FactorRecovery, now); err != nil {
			return err
		}
		id, err := s.insertMFARowTx(ctx, tx, principalID, orgID, FactorRecovery, "Recovery codes", sealed, nonce, "", true, 0, now)
		enrollmentID = id
		return err
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.mfa_recovery_codes_issued", "mfa_enrollment", enrollmentID, `{}`)
	return &RecoveryCodesIssue{EnrollmentID: enrollmentID, FactorKind: FactorRecovery, Codes: codes}, nil
}

// AssertRecoveryCode consumes one recovery code (single-use).
func (s *LocalService) AssertRecoveryCode(ctx context.Context, principalID string, orgID *string, code string) error {
	key, err := s.mfaSealKey()
	if err != nil {
		return err
	}
	target := recoveryCodeDigest(code)
	now := s.nowMs()
	return s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		row, err := s.loadMFARowTx(ctx, tx, principalID, FactorRecovery, true)
		if err != nil {
			return err
		}
		raw, err := openMFA(key, row.Sealed, row.Nonce)
		if err != nil {
			return fmt.Errorf("auth: open recovery digests: %w", err)
		}
		var digests []string
		if err := json.Unmarshal(raw, &digests); err != nil {
			return fmt.Errorf("auth: decode recovery digests: %w", err)
		}
		match := -1
		for i, d := range digests {
			if subtle.ConstantTimeCompare([]byte(d), []byte(target)) == 1 {
				match = i
			}
		}
		if match < 0 {
			return ErrMFAInvalidCode
		}
		digests = append(digests[:match], digests[match+1:]...)
		payload, err := json.Marshal(digests)
		if err != nil {
			return err
		}
		sealed, nonce, err := sealMFA(key, payload)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET sealed_secret_or_cose_key = ?, aead_nonce = ?, last_used_at_ms = ? WHERE id = ?`),
			sealed, nonce, now, row.ID); err != nil {
			return fmt.Errorf("auth: consume recovery code: %w", err)
		}
		return nil
	})
}

// ListMFAEnrollments returns the principal's active enrollments (safe view).
func (s *LocalService) ListMFAEnrollments(ctx context.Context, principalID string, orgID *string) ([]MFAEnrollmentView, error) {
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return nil, fmt.Errorf("%w: principal_id required", port.ErrInvalidInput)
	}
	q := port.Rebind(s.dialect, `SELECT `+mfaColumns+` FROM mfa_enrollments
		WHERE principal_id = ? AND revoked_at_ms IS NULL ORDER BY created_at_ms ASC, id ASC`)
	scanAll := func(rows *sql.Rows) ([]MFAEnrollmentView, error) {
		defer func() { _ = rows.Close() }()
		var out []MFAEnrollmentView
		for rows.Next() {
			row, err := scanMFARow(rows)
			if err != nil {
				return nil, fmt.Errorf("auth: scan MFA enrollment: %w", err)
			}
			out = append(out, MFAEnrollmentView{
				ID: row.ID, PrincipalID: principalID, FactorKind: row.FactorKind,
				Label: row.Label, Verified: row.Verified, CreatedAtMs: row.CreatedAtMs,
				LastUsedAtMs: row.LastUsedAtMs, CredentialID: row.CredentialID,
			})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if out == nil {
			out = []MFAEnrollmentView{}
		}
		return out, nil
	}
	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, q, principalID)
		if err != nil {
			return nil, fmt.Errorf("auth: list MFA enrollments: %w", err)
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
	rows, err := tx.QueryContext(ctx, q, principalID)
	if err != nil {
		return nil, fmt.Errorf("auth: list MFA enrollments: %w", err)
	}
	return scanAll(rows)
}

// RevokeMFAEnrollment revokes one of the principal's own enrollments.
func (s *LocalService) RevokeMFAEnrollment(ctx context.Context, principalID string, orgID *string, enrollmentID string) error {
	enrollmentID = strings.TrimSpace(enrollmentID)
	if enrollmentID == "" {
		return fmt.Errorf("%w: enrollment_id required", port.ErrInvalidInput)
	}
	now := s.nowMs()
	err := s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		var owner string
		q := port.Rebind(s.dialect, `SELECT principal_id FROM mfa_enrollments WHERE id = ? AND revoked_at_ms IS NULL`)
		if err := tx.QueryRowContext(ctx, q, enrollmentID).Scan(&owner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrMFAEnrollmentGone
			}
			return fmt.Errorf("auth: load MFA enrollment owner: %w", err)
		}
		if owner != strings.TrimSpace(principalID) {
			return ErrMFAEnrollmentGone
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET revoked_at_ms = ? WHERE id = ?`), now, enrollmentID); err != nil {
			return fmt.Errorf("auth: revoke MFA enrollment: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.mfa_enrollment_revoked", "mfa_enrollment", enrollmentID, `{}`)
	return nil
}

// MarkStepUp stamps fresh step-up proof onto the session row.
func (s *LocalService) MarkStepUp(ctx context.Context, sessionID string, orgID *string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("%w: session_id required", port.ErrInvalidInput)
	}
	now := s.nowMs()
	return s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_sessions SET mfa_verified = `+port.BoolExpr(s.dialect, true)+`, mfa_verified_at_ms = ?
			WHERE id = ? AND revoked_at_ms IS NULL`), now, sessionID); err != nil {
			return fmt.Errorf("auth: stamp step-up: %w", err)
		}
		return nil
	})
}

// StepUpResult is returned by MFA verify flows.
type StepUpResult struct {
	StepUpToken       string `json:"step_up_token"`
	StepUpExpiresAtMs int64  `json:"step_up_expires_at_ms"`
	SessionID         string `json:"session_id,omitempty"`
}

// MintStepUpToken issues a stateless HMAC step-up proof (X-Tanpopo-Step-Up-Token
// surface) bound to principal+session with <= 900s expiry. The session-row
// stamp (MarkStepUp) remains authoritative in-process; the token serves
// split-plane callers that cannot read admin_sessions.
func (s *LocalService) MintStepUpToken(principalID, sessionID string, nowMs int64) (string, int64, error) {
	if !s.mfaConfigured() {
		return "", 0, ErrMFANotConfigured
	}
	exp := nowMs + StepUpWindowMs
	payload := strings.Join([]string{principalID, sessionID, strconv.FormatInt(exp, 10)}, "|")
	mac := hmac.New(sha256.New, s.derivedKey("tanpopo-stepup-v1\x00"))
	mac.Write([]byte(payload))
	token := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return token, exp, nil
}

// VerifyStepUpToken validates a MintStepUpToken proof in constant time.
func (s *LocalService) VerifyStepUpToken(token, principalID, sessionID string, nowMs int64) bool {
	if !s.mfaConfigured() {
		return false
	}
	payloadB64, macB64, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return false
	}
	parts := strings.Split(string(payload), "|")
	if len(parts) != 3 || parts[0] != principalID || parts[1] != sessionID {
		return false
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || nowMs > exp {
		return false
	}
	mac := hmac.New(sha256.New, s.derivedKey("tanpopo-stepup-v1\x00"))
	mac.Write(payload)
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(macB64)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(want, got) == 1
}

// AssertMFAForStepUp dispatches a factor assertion and, on success, stamps
// the session and mints the step-up token. factorKind is TOTP_SHA1 or
// RECOVERY_CODE_SET here; WebAuthn assertion has its own ceremony endpoints.
func (s *LocalService) AssertMFAForStepUp(ctx context.Context, principalID string, orgID *string, sessionID, factorKind, code string) (*StepUpResult, error) {
	switch factorKind {
	case FactorTOTP:
		if err := s.AssertTOTP(ctx, principalID, orgID, code); err != nil {
			return nil, err
		}
	case FactorRecovery:
		if err := s.AssertRecoveryCode(ctx, principalID, orgID, code); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: unsupported factor_kind %q for code assertion", port.ErrInvalidInput, factorKind)
	}
	now := s.nowMs()
	if strings.TrimSpace(sessionID) != "" {
		if err := s.MarkStepUp(ctx, sessionID, orgID); err != nil {
			return nil, err
		}
	}
	token, exp, err := s.MintStepUpToken(principalID, sessionID, now)
	if err != nil {
		// Session stamp already applied; token minting needs MFA keying which
		// assertion success implies. Surface the error rather than hiding it.
		return nil, err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.mfa_step_up_verified", "principal", principalID, `{}`)
	return &StepUpResult{StepUpToken: token, StepUpExpiresAtMs: exp, SessionID: sessionID}, nil
}
