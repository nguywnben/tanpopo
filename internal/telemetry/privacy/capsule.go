// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0078 (FEAT-134, FND-004, LC-13, DEC-CAND-13): RFC 9180 HPKE
// failure flight recorder replacing the symmetric Project-DEK debug
// stub for primary capture.
//
// Capture ordering is load-bearing (TP-IMP-0077 DEV-0077-A boundary,
// AC-136-03): reversible tokenization (when a Tokenize hook is
// configured) runs BEFORE egress consumers, so sealed capsules carry
// <PERSON_01>-style placeholders instead of raw PII; then the
// BlindBroker-equivalent redactor scrub (SanitizeDebugPayload)
// strips credential material; then HPKE sealing to the offline
// recipient public key happens in RAM and plaintext copies are
// zeroized before the DB write. Capsules expire after
// capsule_ttl_hours <= 72 (422 capsule_ttl_exceeds_hard_cap) and are
// undecryptable by Master KEK / Org DEK / Project DEK (AC-134-01).
// Honest threat model (BRULE-035): capsules protect data at rest
// against DB/backup/KEK compromise, never against active host-RAM
// compromise at capture time.
package privacy

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Capsule custody modes (hpke_debug_capsules CHECK domain).
const (
	CapsuleCustodyRecipientHPKE = "RECIPIENT_HPKE_PRIMARY"
	CapsuleCustodyFourEyes      = "FOUR_EYES_VAULT_SESSION"
)

// Capsule lifecycle states (LC-13).
const (
	CapsuleStatePolicyArmed      = "POLICY_ARMED"
	CapsuleStateSealedStored     = "SEALED_STORED"
	CapsuleStateExportedAudited  = "EXPORTED_AUDITED"
	CapsuleStateTTLExpiredPurged = "TTL_EXPIRED_PURGED"
	CapsuleStateShredded         = "SHREDDED"
)

// Hard caps.
const (
	MaxCapsuleTTLHours      = 72
	MaxFourEyesSessionHours = 1
	capsuleMaxPayloadBytes  = 256 * 1024
	capsuleAeadTagBytes     = 16
)

var (
	// ErrCapsuleTTLExceedsHardCap maps to 422 capsule_ttl_exceeds_hard_cap.
	ErrCapsuleTTLExceedsHardCap = errors.New("capsule_ttl_exceeds_hard_cap")
	// ErrCapsuleFourEyesRequired maps to 422 four_eyes_approval_required
	// (canonical catalog) for vault-session custody violations.
	ErrCapsuleFourEyesRequired = errors.New("four_eyes_approval_required")
	// ErrCapsuleNotFound indicates an unknown capsule id.
	ErrCapsuleNotFound = errors.New("privacy: debug capsule not found")
	// ErrCapsuleShredded is the canonical 410 debug_capsule_shredded.
	ErrCapsuleShredded = errors.New("debug_capsule_shredded")
	// ErrCapsuleRecipientNotConfigured fails capture closed when no
	// recipient public key is registered for the org.
	ErrCapsuleRecipientNotConfigured = errors.New("privacy: capsule recipient key not configured")
	// ErrCapsuleInvalidInput indicates malformed capture arguments.
	ErrCapsuleInvalidInput = errors.New("privacy: invalid capsule input")
	// ErrCapsuleInvalidTransition indicates an illegal LC-13 move.
	ErrCapsuleInvalidTransition = errors.New("privacy: illegal capsule transition")
)

// CapsuleInfo binds HPKE ciphertexts to their capture context.
func CapsuleInfo(orgID, projectID, requestID, capsuleID string) []byte {
	return []byte("tanpopo:hpke-debug-capsule:v1\x00" + orgID + "\x00" + projectID + "\x00" + requestID + "\x00" + capsuleID)
}

// RecipientKey is one registered offline recipient public key.
type RecipientKey struct {
	KeyID     string
	KEMSuite  string
	PubKeyB64 string
}

// CaptureInput is one failure-payload capture request.
type CaptureInput struct {
	OrgID            string
	ProjectID        string
	RequestID        string
	SubjectPseudonym string
	Payload          []byte
	TTLHours         int
	CustodyMode      string
	ProposerID       string
	ApproverID       string
}

// Capsule is stored capsule metadata (ciphertext only on Export).
type Capsule struct {
	ID               string
	OrgID            string
	ProjectID        string
	RequestID        string
	SubjectPseudonym string
	CustodyMode      string
	KEMSuite         string
	RecipientKeyID   string
	State            string
	CreatedAtMs      int64
	ExpiresAtMs      int64
}

// CapsuleExport carries ciphertext to the offline recipient; the
// gateway never returns plaintext on this path.
type CapsuleExport struct {
	Capsule
	EncBlobB64 string
	SealedB64  string
}

// CapsuleRecorder seals failure payloads to the offline recipient.
type CapsuleRecorder struct {
	DB       *sql.DB
	Dialect  port.Dialect
	Redactor *Redactor
	Holds    *LegalHoldService
	NowMs    func() int64
	// Tokenize, when set, applies reversible PII tokenization BEFORE
	// scrub/seal (AC-136-03 ordering). It receives payload text and
	// returns tokenized text; request-scoped tokenizer instances are
	// owned by the caller.
	Tokenize func(text string) string
}

func (r *CapsuleRecorder) nowMs() int64 {
	if r != nil && r.NowMs != nil {
		return r.NowMs()
	}
	return time.Now().UTC().UnixMilli()
}

func (r *CapsuleRecorder) rebind(q string) string {
	d := r.Dialect
	if d == "" {
		d = port.DialectSQLite
	}
	return port.Rebind(d, q)
}

func (r *CapsuleRecorder) withOrgTx(ctx context.Context, orgID string, fn func(q holdQuerier) error) error {
	if r == nil || r.DB == nil {
		return fmt.Errorf("%w: database is not configured", ErrCapsuleInvalidInput)
	}
	if r.Dialect != port.DialectPostgres {
		return fn(r.DB)
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("privacy: begin capsule tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, port.DialectPostgres, orgID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.migration_tx', 'on', true)`); err != nil {
		return fmt.Errorf("privacy: set migration tx context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func mintCapsuleID() (string, error) {
	b := make([]byte, 13)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("privacy: mint capsule id: %w", err)
	}
	return "cap_" + hex.EncodeToString(b), nil
}

// ValidateCapture enforces TTL and four-eyes custody rules
// (AC-134-02) before any payload handling.
func ValidateCapture(in CaptureInput) error {
	if strings.TrimSpace(in.OrgID) == "" || strings.TrimSpace(in.ProjectID) == "" || strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: org_id, project_id, and request_id are required", ErrCapsuleInvalidInput)
	}
	if len(in.Payload) == 0 {
		return fmt.Errorf("%w: payload must not be empty", ErrCapsuleInvalidInput)
	}
	if in.TTLHours <= 0 || in.TTLHours > MaxCapsuleTTLHours {
		return fmt.Errorf("%w: capsule_ttl_hours must be within 1..%d", ErrCapsuleTTLExceedsHardCap, MaxCapsuleTTLHours)
	}
	switch in.CustodyMode {
	case CapsuleCustodyRecipientHPKE, "":
	case CapsuleCustodyFourEyes:
		if strings.TrimSpace(in.ProposerID) == "" || strings.TrimSpace(in.ApproverID) == "" || in.ProposerID == in.ApproverID {
			return ErrCapsuleFourEyesRequired
		}
		if in.TTLHours > MaxFourEyesSessionHours {
			return fmt.Errorf("%w: four-eyes vault session TTL must be <= %dh", ErrCapsuleTTLExceedsHardCap, MaxFourEyesSessionHours)
		}
	default:
		return fmt.Errorf("%w: unknown custody_mode %q", ErrCapsuleInvalidInput, in.CustodyMode)
	}
	return nil
}

// ScrubForSeal applies tokenize-before-capsule ordering then the
// credential scrub. Exported for data-plane wiring tests: the
// recorder's Capture path uses exactly this pipeline.
func (r *CapsuleRecorder) ScrubForSeal(payload []byte) []byte {
	work := append([]byte(nil), payload...)
	if r.Tokenize != nil {
		work = []byte(r.Tokenize(string(work)))
	}
	red := r.Redactor
	if red == nil {
		red = NewDefaultRedactor()
	}
	maxPT := capsuleMaxPayloadBytes - capsuleAeadTagBytes
	scrubbed := red.SanitizeDebugPayload(work, maxPT)
	clear(work)
	return scrubbed
}

// Capture scrubs, seals, and stores one failure capsule.
func (r *CapsuleRecorder) Capture(ctx context.Context, recipient RecipientKey, in CaptureInput) (Capsule, error) {
	if err := ValidateCapture(in); err != nil {
		return Capsule{}, err
	}
	if strings.TrimSpace(recipient.KeyID) == "" || strings.TrimSpace(recipient.PubKeyB64) == "" {
		return Capsule{}, ErrCapsuleRecipientNotConfigured
	}
	if _, err := vault.ParseRecipientPublicKey(recipient.KEMSuite, recipient.PubKeyB64); err != nil {
		return Capsule{}, fmt.Errorf("%w: %v", ErrCapsuleInvalidInput, err)
	}
	capsuleID, err := mintCapsuleID()
	if err != nil {
		return Capsule{}, err
	}
	scrubbed := r.ScrubForSeal(in.Payload)
	if len(scrubbed) == 0 {
		return Capsule{}, fmt.Errorf("%w: payload scrubbed to empty", ErrCapsuleInvalidInput)
	}
	defer clear(scrubbed)
	custody := in.CustodyMode
	if custody == "" {
		custody = CapsuleCustodyRecipientHPKE
	}
	info := CapsuleInfo(in.OrgID, in.ProjectID, in.RequestID, capsuleID)
	enc, sealed, serr := vault.SealHPKE(recipient.KEMSuite, recipient.PubKeyB64, info, scrubbed)
	if serr != nil {
		return Capsule{}, serr
	}
	if len(enc) > 4096 || len(sealed) > capsuleMaxPayloadBytes {
		return Capsule{}, fmt.Errorf("%w: sealed capsule exceeds storage bounds", ErrCapsuleInvalidInput)
	}
	now := r.nowMs()
	expires := now + int64(in.TTLHours)*int64(time.Hour/time.Millisecond)
	var psuArg any
	if in.SubjectPseudonym != "" {
		psuArg = in.SubjectPseudonym
	}
	cap := Capsule{
		ID: capsuleID, OrgID: in.OrgID, ProjectID: in.ProjectID, RequestID: in.RequestID,
		SubjectPseudonym: in.SubjectPseudonym, CustodyMode: custody, KEMSuite: recipient.KEMSuite,
		RecipientKeyID: recipient.KeyID, State: CapsuleStateSealedStored,
		CreatedAtMs: now, ExpiresAtMs: expires,
	}
	ierr := r.withOrgTx(ctx, in.OrgID, func(q holdQuerier) error {
		_, xerr := q.ExecContext(ctx, r.rebind(`
			INSERT INTO hpke_debug_capsules (
				id, org_id, project_id, request_id, subject_pseudonym,
				custody_mode, hpke_kem_suite, recipient_key_id,
				hpke_enc_blob, sealed_payload_blob, state, expires_at_ms, created_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			cap.ID, cap.OrgID, cap.ProjectID, cap.RequestID, psuArg,
			cap.CustodyMode, cap.KEMSuite, cap.RecipientKeyID,
			enc, sealed, cap.State, cap.ExpiresAtMs, cap.CreatedAtMs)
		if xerr != nil {
			return fmt.Errorf("privacy: insert hpke capsule: %w", xerr)
		}
		return nil
	})
	if ierr != nil {
		return Capsule{}, ierr
	}
	return cap, nil
}

const capsuleSelectCols = `
		SELECT id, org_id, project_id, request_id, subject_pseudonym,
			custody_mode, hpke_kem_suite, recipient_key_id, state,
			created_at_ms, expires_at_ms FROM hpke_debug_capsules`

func scanCapsule(row interface{ Scan(dest ...any) error }) (Capsule, error) {
	var c Capsule
	var psu sql.NullString
	err := row.Scan(&c.ID, &c.OrgID, &c.ProjectID, &c.RequestID, &psu,
		&c.CustodyMode, &c.KEMSuite, &c.RecipientKeyID, &c.State,
		&c.CreatedAtMs, &c.ExpiresAtMs)
	if err != nil {
		return Capsule{}, err
	}
	if psu.Valid {
		c.SubjectPseudonym = psu.String
	}
	return c, nil
}

func (r *CapsuleRecorder) loadCapsule(ctx context.Context, q holdQuerier, orgID, projectID, capsuleID string) (Capsule, error) {
	row := q.QueryRowContext(ctx, r.rebind(capsuleSelectCols+` WHERE org_id = ? AND project_id = ? AND id = ?`), orgID, projectID, capsuleID)
	c, err := scanCapsule(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Capsule{}, ErrCapsuleNotFound
		}
		return Capsule{}, fmt.Errorf("privacy: load capsule: %w", err)
	}
	return c, nil
}

// List returns capsule metadata (never ciphertext) newest first.
func (r *CapsuleRecorder) List(ctx context.Context, orgID, projectID string, limit int) ([]Capsule, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Capsule
	err := r.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		query := capsuleSelectCols + ` WHERE org_id = ? ORDER BY created_at_ms DESC LIMIT ?`
		args := []any{orgID, limit}
		if projectID != "" {
			query = capsuleSelectCols + ` WHERE org_id = ? AND project_id = ? ORDER BY created_at_ms DESC LIMIT ?`
			args = []any{orgID, projectID, limit}
		}
		rows, qerr := q.QueryContext(ctx, r.rebind(query), args...)
		if qerr != nil {
			return fmt.Errorf("privacy: list capsules: %w", qerr)
		}
		defer rows.Close()
		for rows.Next() {
			c, serr := scanCapsule(rows)
			if serr != nil {
				return serr
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Export returns ciphertext for offline recovery and transitions
// SEALED_STORED -> EXPORTED_AUDITED (LC-13). Shredded capsules fail
// with the canonical 410; expired sealed capsules are TTL-purged
// on contact and likewise fail 410.
func (r *CapsuleRecorder) Export(ctx context.Context, orgID, projectID, capsuleID string) (CapsuleExport, error) {
	var out CapsuleExport
	err := r.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		c, lerr := r.loadCapsule(ctx, q, orgID, projectID, capsuleID)
		if lerr != nil {
			return lerr
		}
		if c.State == CapsuleStateShredded {
			return ErrCapsuleShredded
		}
		if c.State != CapsuleStateSealedStored && c.State != CapsuleStateExportedAudited {
			return ErrCapsuleShredded
		}
		now := r.nowMs()
		if c.State == CapsuleStateSealedStored && now >= c.ExpiresAtMs {
			if _, xerr := q.ExecContext(ctx, r.rebind(`
				UPDATE hpke_debug_capsules SET hpke_enc_blob = ?, sealed_payload_blob = ?, state = ?
				WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
				[]byte{}, []byte{}, CapsuleStateTTLExpiredPurged, orgID, projectID, capsuleID, CapsuleStateSealedStored); xerr != nil {
				return xerr
			}
			return ErrCapsuleShredded
		}
		var enc, sealed []byte
		row := q.QueryRowContext(ctx, r.rebind(`
			SELECT hpke_enc_blob, sealed_payload_blob FROM hpke_debug_capsules
			WHERE org_id = ? AND project_id = ? AND id = ?`), orgID, projectID, capsuleID)
		if serr := row.Scan(&enc, &sealed); serr != nil {
			return fmt.Errorf("privacy: read capsule ciphertext: %w", serr)
		}
		if len(enc) == 0 || len(sealed) == 0 {
			return ErrCapsuleShredded
		}
		if c.State == CapsuleStateSealedStored {
			if _, xerr := q.ExecContext(ctx, r.rebind(`
				UPDATE hpke_debug_capsules SET state = ?
				WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
				CapsuleStateExportedAudited, orgID, projectID, capsuleID, CapsuleStateSealedStored); xerr != nil {
				return xerr
			}
			c.State = CapsuleStateExportedAudited
		}
		out = CapsuleExport{
			Capsule:    c,
			EncBlobB64: base64.StdEncoding.EncodeToString(enc),
			SealedB64:  base64.StdEncoding.EncodeToString(sealed),
		}
		return nil
	})
	if err != nil {
		return CapsuleExport{}, err
	}
	return out, nil
}

// Shred permanently destroys one capsule unless an active LC-12
// DEBUG_CAPSULES hold covers it (409 scoped retention).
func (r *CapsuleRecorder) Shred(ctx context.Context, orgID, projectID, capsuleID string) error {
	return r.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		c, lerr := r.loadCapsule(ctx, q, orgID, projectID, capsuleID)
		if lerr != nil {
			return lerr
		}
		if c.State == CapsuleStateShredded {
			return ErrCapsuleShredded
		}
		if r.Holds != nil {
			holds, herr := r.Holds.ActiveHolds(ctx, orgID)
			if herr != nil {
				return herr
			}
			if matterID, held := CoveredByActiveHold(holds, projectID, c.SubjectPseudonym, "DEBUG_CAPSULES", c.CreatedAtMs); held {
				return &LegalHoldScopedError{MatterID: matterID}
			}
		}
		_, xerr := q.ExecContext(ctx, r.rebind(`
			UPDATE hpke_debug_capsules
			SET hpke_enc_blob = ?, sealed_payload_blob = ?, state = ?
			WHERE org_id = ? AND project_id = ? AND id = ?`),
			[]byte{}, []byte{}, CapsuleStateShredded, orgID, projectID, capsuleID)
		if xerr != nil {
			return fmt.Errorf("privacy: shred capsule: %w", xerr)
		}
		return nil
	})
}

// PurgeExpiredCapsules deletes expired SEALED_STORED ciphertext rows
// (LC-13 TTL_EXPIRED_PURGED side effect) unless held. Exported rows
// purge only via explicit shred/erasure transitions.
func (r *CapsuleRecorder) PurgeExpiredCapsules(ctx context.Context, orgID string) (int64, error) {
	var deleted int64
	err := r.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		now := r.nowMs()
		rows, qerr := q.QueryContext(ctx, r.rebind(capsuleSelectCols+`
			WHERE org_id = ? AND state = ? AND expires_at_ms <= ?`), orgID, CapsuleStateSealedStored, now)
		if qerr != nil {
			return fmt.Errorf("privacy: list expired capsules: %w", qerr)
		}
		var expired []Capsule
		for rows.Next() {
			c, serr := scanCapsule(rows)
			if serr != nil {
				_ = rows.Close()
				return serr
			}
			expired = append(expired, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		var holds []Matter
		if r.Holds != nil {
			h, herr := r.Holds.ActiveHolds(ctx, orgID)
			if herr != nil {
				return herr
			}
			holds = h
		}
		for _, c := range expired {
			if _, held := CoveredByActiveHold(holds, c.ProjectID, c.SubjectPseudonym, "DEBUG_CAPSULES", c.CreatedAtMs); held {
				continue
			}
			res, xerr := q.ExecContext(ctx, r.rebind(`
				DELETE FROM hpke_debug_capsules
				WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`),
				orgID, c.ProjectID, c.ID, CapsuleStateSealedStored)
			if xerr != nil {
				return fmt.Errorf("privacy: purge expired capsule: %w", xerr)
			}
			n, _ := res.RowsAffected()
			deleted += n
		}
		return nil
	})
	if err != nil {
		return deleted, err
	}
	return deleted, nil
}

// DecryptCapsuleBytes recovers a sealed capsule with the offline
// recipient private key (AC-134-01 decrypt-capsule parity). The
// caller must zeroize the returned plaintext after use.
func DecryptCapsuleBytes(c Capsule, enc, sealed, privRaw []byte) ([]byte, error) {
	return vault.OpenHPKE(c.KEMSuite, enc, sealed, CapsuleInfo(c.OrgID, c.ProjectID, c.RequestID, c.ID), privRaw)
}
