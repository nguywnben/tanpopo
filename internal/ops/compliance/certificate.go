// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0080 (FEAT-074, BR-074-03): Ed25519-signed JCS tenant
// erasure certificates. A certificate binds a shredded organization
// to its terminal audit receipt (audit seq + entry hash) and the
// destroyed DEK identity; offline verification (operator restore /
// break-glass checks, AC-074-03) recomputes the signature from the
// embedded or pinned signer public key without database access.

package compliance

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/audit"
)

// CertificateSchema identifies the erasure certificate format.
const CertificateSchema = "tanpopo/erasure-certificate:v1"

// CertificateSigningDomain separates erasure-certificate signatures.
const CertificateSigningDomain = "tanpopo:erasure-certificate:v1\x00"

// TerminalStatusCryptoShredded is the terminal offboarding status a
// completed certificate attests (LC-10).
const TerminalStatusCryptoShredded = "CRYPTO_SHREDDED_TOMBSTONED"

// ErasureCertificate is the signed offboarding evidence for one org.
type ErasureCertificate struct {
	Schema             string `json:"schema"`
	OrgID              string `json:"org_id"`
	DestroyedDEKID     string `json:"destroyed_dek_id"`
	TerminalStatus     string `json:"terminal_status"`
	ShreddedAtMs       int64  `json:"shredded_at_ms"`
	RevokedVirtualKeys int    `json:"revoked_virtual_keys"`
	AuditSeqNo         int64  `json:"audit_seq_no"`
	AuditEntryHash     string `json:"audit_entry_hash"`
	SignerKeyID        string `json:"signer_key_id"`
	SignerPublicKeyB64 string `json:"signer_public_key_b64"`
	SignatureB64       string `json:"signature_b64"`
}

func (c ErasureCertificate) coreMap() map[string]any {
	return map[string]any{
		"schema":                c.Schema,
		"org_id":                c.OrgID,
		"destroyed_dek_id":      c.DestroyedDEKID,
		"terminal_status":       c.TerminalStatus,
		"shredded_at_ms":        c.ShreddedAtMs,
		"revoked_virtual_keys":  c.RevokedVirtualKeys,
		"audit_seq_no":          c.AuditSeqNo,
		"audit_entry_hash":      c.AuditEntryHash,
		"signer_key_id":         c.SignerKeyID,
		"signer_public_key_b64": c.SignerPublicKeyB64,
		"signature_b64":         "",
	}
}

func certificateCoreBytes(c ErasureCertificate) ([]byte, error) {
	return audit.CanonicalizeValue(c.coreMap())
}

// SignErasureCertificate stamps signer identity and signs the
// canonical core. TerminalStatus defaults to
// CRYPTO_SHREDDED_TOMBSTONED when unset.
func SignErasureCertificate(signerKeyID, signerPublicKeyB64 string, sign SignFunc, cert ErasureCertificate) (ErasureCertificate, error) {
	if strings.TrimSpace(cert.OrgID) == "" {
		return ErasureCertificate{}, fmt.Errorf("%w: erasure certificate requires org_id", ErrBundleInvalid)
	}
	if strings.TrimSpace(signerKeyID) == "" || strings.TrimSpace(signerPublicKeyB64) == "" || sign == nil {
		return ErasureCertificate{}, fmt.Errorf("%w: erasure certificate signer not configured", ErrBundleInvalid)
	}
	if cert.Schema == "" {
		cert.Schema = CertificateSchema
	}
	if cert.TerminalStatus == "" {
		cert.TerminalStatus = TerminalStatusCryptoShredded
	}
	cert.SignerKeyID = signerKeyID
	cert.SignerPublicKeyB64 = signerPublicKeyB64
	cert.SignatureB64 = ""
	core, err := certificateCoreBytes(cert)
	if err != nil {
		return ErasureCertificate{}, fmt.Errorf("%w: canonicalize erasure certificate: %v", ErrBundleInvalid, err)
	}
	sig, err := sign(CertificateSigningDomain, core)
	if err != nil {
		return ErasureCertificate{}, fmt.Errorf("%w: sign erasure certificate: %v", ErrBundleInvalid, err)
	}
	cert.SignatureB64 = sig
	return cert, nil
}

// VerifyErasureCertificate verifies the certificate signature under
// expectedPubKeyB64 when set, otherwise the embedded signer key.
func VerifyErasureCertificate(cert ErasureCertificate, expectedPubKeyB64 string) error {
	if cert.Schema != CertificateSchema {
		return fmt.Errorf("%w: unknown certificate schema %q", ErrBundleInvalid, cert.Schema)
	}
	pubB64 := strings.TrimSpace(expectedPubKeyB64)
	if pubB64 == "" {
		pubB64 = cert.SignerPublicKeyB64
	}
	pubRaw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid certificate signer public key", ErrBundleInvalid)
	}
	core, err := certificateCoreBytes(cert)
	if err != nil {
		return fmt.Errorf("%w: canonicalize erasure certificate: %v", ErrBundleInvalid, err)
	}
	sigRaw, err := base64.StdEncoding.DecodeString(cert.SignatureB64)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pubRaw), append([]byte(CertificateSigningDomain), core...), sigRaw) {
		return fmt.Errorf("%w: erasure certificate signature verification failed", ErrBundleInvalid)
	}
	return nil
}

// EncodeErasureCertificateJSON renders the full certificate
// (including signature) as canonical JCS JSON.
func EncodeErasureCertificateJSON(cert ErasureCertificate) ([]byte, error) {
	m := cert.coreMap()
	m["signature_b64"] = cert.SignatureB64
	out, err := audit.CanonicalizeValue(m)
	if err != nil {
		return nil, fmt.Errorf("%w: encode erasure certificate: %v", ErrBundleInvalid, err)
	}
	return out, nil
}

// ParseErasureCertificateJSON parses a certificate produced by
// EncodeErasureCertificateJSON.
func ParseErasureCertificateJSON(data []byte) (ErasureCertificate, error) {
	var cert ErasureCertificate
	if err := json.Unmarshal(data, &cert); err != nil {
		return ErasureCertificate{}, fmt.Errorf("%w: parse erasure certificate: %v", ErrBundleInvalid, err)
	}
	return cert, nil
}
