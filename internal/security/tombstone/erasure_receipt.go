// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0078 (FEAT-135, ADR-CAND-27): Ed25519-signed subject erasure
// receipts and journal scan helpers for post-restore tombstone
// enforcement (AC-135-01/03). Receipts commit to the pseudonymised
// subject reference and the witness entry that records the salt
// shred; raw subject identifiers never appear in receipts or journal
// payloads written by this helper.
package tombstone

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Signing domain for erasure receipts (separate from witness entries).
const erasureReceiptDomain = "tanpopo:subject-erasure-receipt:v1\x00"

// ErrInvalidErasureReceipt indicates a malformed or unverifiable receipt.
var ErrInvalidErasureReceipt = errors.New("tombstone: invalid erasure receipt")

// ErasureReceipt is the signed evidence returned after a per-project
// subject salt shred completes (AC-135-01 verify-receipt parity).
type ErasureReceipt struct {
	OrgID            string `json:"org_id"`
	ProjectID        string `json:"project_id"`
	SubjectPseudonym string `json:"subject_pseudonym"`
	WitnessSeq       int64  `json:"witness_seq"`
	WitnessEntrySHA  string `json:"witness_entry_sha256"`
	OccurredAtMs     int64  `json:"occurred_at_ms"`
	SignerKeyID      string `json:"signer_key_id"`
	SignatureB64     string `json:"signature_b64"`
	// Scope discloses the shred boundary (DEV-0078-B): receipts cover
	// subject salts + HPKE capsules only, never thread/cache payloads.
	Scope string `json:"scope,omitempty"`
}

func erasureReceiptCore(r ErasureReceipt) map[string]any {
	return map[string]any{
		"org_id":               r.OrgID,
		"project_id":           r.ProjectID,
		"subject_pseudonym":    r.SubjectPseudonym,
		"witness_seq":          r.WitnessSeq,
		"witness_entry_sha256": r.WitnessEntrySHA,
		"occurred_at_ms":       r.OccurredAtMs,
		"signer_key_id":        r.SignerKeyID,
		"scope":                r.Scope,
	}
}

// SignErasureReceipt signs the canonical receipt core with signer.
func SignErasureReceipt(signer Signer, r ErasureReceipt) (ErasureReceipt, error) {
	if len(signer.PrivateKey) != ed25519.PrivateKeySize || strings.TrimSpace(signer.KeyID) == "" {
		return ErasureReceipt{}, fmt.Errorf("%w: receipt signer requires key id and private key", ErrInvalidErasureReceipt)
	}
	if strings.TrimSpace(r.OrgID) == "" || strings.TrimSpace(r.ProjectID) == "" || strings.TrimSpace(r.SubjectPseudonym) == "" {
		return ErasureReceipt{}, fmt.Errorf("%w: receipt requires org, project, and subject pseudonym", ErrInvalidErasureReceipt)
	}
	r.SignerKeyID = signer.KeyID
	core, err := canonicalBytes(erasureReceiptCore(r))
	if err != nil {
		return ErasureReceipt{}, fmt.Errorf("%w: %v", ErrInvalidErasureReceipt, err)
	}
	msg := append([]byte(erasureReceiptDomain), core...)
	r.SignatureB64 = signB64(signer.PrivateKey, msg)
	return r, nil
}

// VerifyErasureReceipt verifies the receipt signature under pub.
func VerifyErasureReceipt(pub ed25519.PublicKey, r ErasureReceipt) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid public key", ErrInvalidErasureReceipt)
	}
	core, err := canonicalBytes(erasureReceiptCore(r))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidErasureReceipt, err)
	}
	msg := append([]byte(erasureReceiptDomain), core...)
	if !verifyB64(pub, msg, r.SignatureB64) {
		return fmt.Errorf("%w: signature verification failed", ErrInvalidErasureReceipt)
	}
	return nil
}

// SubjectErasurePayload builds the zero-PII journal payload for a
// SUBJECT_SALT_ERASED witness entry. Only the pseudonym (never the raw
// subject identifier) is recorded.
func SubjectErasurePayload(orgID, projectID, subjectPseudonym string) map[string]any {
	return map[string]any{
		"org_id":            orgID,
		"project_id":        projectID,
		"subject_pseudonym": subjectPseudonym,
	}
}

// FindSubjectErasure reports whether entries contain a
// SUBJECT_SALT_ERASED record for (orgID, projectID, pseudonym). This is
// the post-restore enforcement scan (AC-135-03): a restored pre-erasure
// snapshot must not resurrect the subject salt while the witness
// journal still carries the erasure.
func FindSubjectErasure(entries []Entry, orgID, projectID, subjectPseudonym string) (Entry, bool) {
	for _, e := range entries {
		if e.Kind != KindSubjectSaltErased {
			continue
		}
		if payloadString(e.Payload, "org_id") == orgID &&
			payloadString(e.Payload, "project_id") == projectID &&
			payloadString(e.Payload, "subject_pseudonym") == subjectPseudonym {
			return e, true
		}
	}
	return Entry{}, false
}

// EncodePubkeyB64 exposes the journal pubkey encoding for receipt
// verification wiring.
func EncodePubkeyB64(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString([]byte(pub))
}

// DecodePubkeyB64 parses a journal-encoded Ed25519 public key.
func DecodePubkeyB64(s string) (ed25519.PublicKey, error) {
	return decodePubB64(s)
}
