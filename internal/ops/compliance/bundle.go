// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0080 (FEAT-072, LC-12): automated signed compliance
// evidence bundles. A bundle is a deterministic .zip containing the
// org audit-chain JSONL export, its offline verification report,
// Four-Eyes change-request history, an organization snapshot, and
// an RFC 8785 JCS manifest Ed25519-signed over file digests and the
// chain anchor. Truthful-status rules (BR-072-03): a broken audit
// chain stamps overall_technical_status=FAILED (never PASS), every
// framework is labeled CUSTOMER_ORGANIZATIONAL_SCOPE, and no text
// claims third-party SOC 2 / HIPAA / ISO 42001 certification.
// Fail-closed guards: pre-seal zero-secret scan
// (secret_leak_guard_triggered) and strict single-org isolation.

package compliance

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/audit"
)

// BundleSchema identifies the manifest format.
const BundleSchema = "tanpopo/compliance-bundle:v1"

// BundleSigningDomain separates bundle signatures from witness and
// certificate signatures.
const BundleSigningDomain = "tanpopo:compliance-bundle:v1\x00"

// OverallTechnicalStatus values.
const (
	StatusPass = "PASS"
	StatusFail = "FAILED"
)

// ScopeCustomerOrganizational is the only framework scope label a
// bundle may carry (BR-072-03 non-certification framing).
const ScopeCustomerOrganizational = "CUSTOMER_ORGANIZATIONAL_SCOPE"

// NonCertificationNotice is stamped into every manifest.
const NonCertificationNotice = "Customer-scoped technical evidence only. This bundle does not assert third-party SOC 2, HIPAA, ISO/IEC 42001, or EU AI Act certification; conformity determinations remain with the customer organization and its auditors."

var (
	// ErrSecretLeakGuard trips when a payload carries credential or
	// prompt material that must never enter a bundle.
	ErrSecretLeakGuard = errors.New("compliance: secret_leak_guard_triggered")
	// ErrBundleInvalid marks a structurally invalid or unverifiable bundle.
	ErrBundleInvalid = errors.New("compliance: invalid evidence bundle")
	// ErrOrgIsolation marks cross-org rows inside a single-org bundle.
	ErrOrgIsolation = errors.New("compliance: bundle org isolation violated")
)

// SignFunc signs payload under a domain prefix and returns the
// base64 signature. The matching key ID and public key travel in
// BundleInput so the signed core commits to the signer identity.
// In serve wiring this is backed by the server witness signer.
type SignFunc func(domain string, payload []byte) (sigB64 string, err error)

// Framework describes one labeled framework entry in the manifest.
type Framework struct {
	ID    string `json:"id"`
	Scope string `json:"scope"`
}

var allowedFrameworks = map[string]bool{
	"eu-ai-act": true,
	"iso42001":  true,
	"soc2":      true,
	"hipaa":     true,
}

// NormalizeFrameworkIDs validates and de-duplicates framework IDs.
// Empty input defaults to all four supported frameworks.
func NormalizeFrameworkIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{"eu-ai-act", "hipaa", "iso42001", "soc2"}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		n := strings.ToLower(strings.TrimSpace(id))
		n = strings.ReplaceAll(n, "iso-42001", "iso42001")
		n = strings.ReplaceAll(n, "iso/iec42001", "iso42001")
		n = strings.ReplaceAll(n, "iso-iec-42001", "iso42001")
		if !allowedFrameworks[n] {
			return nil, fmt.Errorf("%w: unsupported framework %q", ErrBundleInvalid, id)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

// secretGuardPatterns trip the pre-seal zero-secret guard. Deliberately
// narrow: credential material and prompt/payload keys that must never
// appear in evidence bundles, without matching ordinary audit words.
var secretGuardPatterns = []string{
	"vk_tp_", "pat_tp_", "sak_tp_", "sk-ant-", "sk-proj-", "ghp_",
	"BEGIN RSA PRIVATE KEY", "BEGIN EC PRIVATE KEY", "BEGIN PRIVATE KEY",
	"BEGIN OPENSSH PRIVATE KEY", "\"prompt\":", "\"messages\":",
	"\"password\":", "Bearer " + "tp_", "\"bearer ", "token_sha256",
}

// ScanSecretGuard returns ErrSecretLeakGuard when payload carries
// credential or prompt material. The scan runs on the raw payload
// and on a whitespace-compacted copy so spacing variants such as
// `"password" :` cannot slip exact-substring patterns (Security
// Auditor Low, PR #97).
func ScanSecretGuard(payload []byte) error {
	s := string(payload)
	lower := strings.ToLower(s)
	compact := strings.Join(strings.Fields(s), "")
	compactLower := strings.ToLower(compact)
	for _, p := range secretGuardPatterns {
		lp := strings.ToLower(p)
		if strings.Contains(s, p) || strings.Contains(lower, lp) || strings.Contains(compact, p) || strings.Contains(compactLower, lp) {
			return fmt.Errorf("%w: forbidden material pattern %q", ErrSecretLeakGuard, p)
		}
	}
	return nil
}

var forbiddenCertificationClaims = []string{
	"soc 2 certified", "soc2 certified", "certified soc 2", "certified soc2",
	"hipaa certified", "certified hipaa", "iso 42001 certified", "iso42001 certified",
	"certified iso", "third-party audited", "third party audited",
}

func scanCertificationClaims(payload []byte) error {
	lower := strings.ToLower(string(payload))
	for _, p := range forbiddenCertificationClaims {
		if strings.Contains(lower, p) {
			return fmt.Errorf("%w: forbidden certification claim %q", ErrBundleInvalid, p)
		}
	}
	return nil
}

// Manifest is the signed bundle manifest (manifest.jcs.json).
type Manifest struct {
	Schema                 string            `json:"schema"`
	OrgID                  string            `json:"org_id"`
	GeneratedAtMs          int64             `json:"generated_at_ms"`
	Frameworks             []Framework       `json:"frameworks"`
	OverallTechnicalStatus string            `json:"overall_technical_status"`
	NonCertificationNotice string            `json:"non_certification_notice"`
	Anchor                 audit.ChainAnchor `json:"anchor"`
	AuditValid             bool              `json:"audit_valid"`
	AuditVerifiedCount     int               `json:"audit_verified_count"`
	AuditFindingCount      int               `json:"audit_finding_count"`
	Files                  map[string]string `json:"files"`
	SignerKeyID            string            `json:"signer_key_id"`
	SignerPublicKeyB64     string            `json:"signer_public_key_b64"`
	SignatureB64           string            `json:"signature_b64"`
}

func (m Manifest) coreMap() map[string]any {
	fws := make([]any, 0, len(m.Frameworks))
	for _, f := range m.Frameworks {
		fws = append(fws, map[string]any{"id": f.ID, "scope": f.Scope})
	}
	files := map[string]any{}
	for k, v := range m.Files {
		files[k] = v
	}
	return map[string]any{
		"schema":                   m.Schema,
		"org_id":                   m.OrgID,
		"generated_at_ms":          m.GeneratedAtMs,
		"frameworks":               fws,
		"overall_technical_status": m.OverallTechnicalStatus,
		"non_certification_notice": m.NonCertificationNotice,
		"anchor":                   anchorMap(m.Anchor),
		"audit_valid":              m.AuditValid,
		"audit_verified_count":     m.AuditVerifiedCount,
		"audit_finding_count":      m.AuditFindingCount,
		"files":                    files,
		"signer_key_id":            m.SignerKeyID,
		"signer_public_key_b64":    m.SignerPublicKeyB64,
		"signature_b64":            "",
	}
}

func anchorMap(a audit.ChainAnchor) map[string]any {
	return map[string]any{
		"chain_key":           a.ChainKey,
		"start_seq_no":        a.StartSeqNo,
		"start_prev_hash":     a.StartPrevHash,
		"terminal_seq_no":     a.TerminalSeqNo,
		"terminal_entry_hash": a.TerminalHash,
		"source":              a.Source,
		"sealed_at_ms":        a.SealedAtMs,
		"ed25519_key_id":      a.Ed25519KeyID,
	}
}

func manifestCoreBytes(m Manifest) ([]byte, error) {
	return audit.CanonicalizeValue(m.coreMap())
}

func sha256Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// BundleInput carries the pre-seal evidence payloads. AuditEventsJSONL
// must be the org chain export; the builder re-verifies it against
// Anchor rather than trusting a caller-supplied verdict.
type BundleInput struct {
	OrgID                    string
	GeneratedAtMs            int64
	Frameworks               []string
	AuditEventsJSONL         []byte
	Anchor                   audit.ChainAnchor
	ChangeRequestHistoryJSON []byte // JSON array; empty means []
	OrganizationSnapshotJSON []byte // JSON object; must carry matching id
	SignerKeyID              string
	SignerPublicKeyB64       string
	Signer                   SignFunc
}

// BuildBundle produces the signed evidence zip. A broken audit chain
// yields a signed bundle stamped FAILED; secret material, cross-org
// rows, malformed payloads, and a missing signer fail closed.
func BuildBundle(in BundleInput) ([]byte, Manifest, error) {
	orgID := strings.TrimSpace(in.OrgID)
	if orgID == "" || strings.EqualFold(orgID, audit.SystemChainKey) {
		return nil, Manifest{}, fmt.Errorf("%w: bundle requires a tenant org_id", ErrBundleInvalid)
	}
	if in.Signer == nil {
		return nil, Manifest{}, fmt.Errorf("%w: bundle signer not configured", ErrBundleInvalid)
	}
	frameworkIDs, err := NormalizeFrameworkIDs(in.Frameworks)
	if err != nil {
		return nil, Manifest{}, err
	}
	if len(in.AuditEventsJSONL) == 0 {
		return nil, Manifest{}, fmt.Errorf("%w: audit export payload required", ErrBundleInvalid)
	}
	if len(in.OrganizationSnapshotJSON) == 0 {
		return nil, Manifest{}, fmt.Errorf("%w: organization snapshot required", ErrBundleInvalid)
	}
	var orgSnap map[string]any
	if err := json.Unmarshal(in.OrganizationSnapshotJSON, &orgSnap); err != nil {
		return nil, Manifest{}, fmt.Errorf("%w: organization snapshot: %v", ErrBundleInvalid, err)
	}
	if id, _ := orgSnap["id"].(string); id != orgID {
		return nil, Manifest{}, fmt.Errorf("%w: organization snapshot id %q != bundle org %q", ErrOrgIsolation, id, orgID)
	}
	crHistory := in.ChangeRequestHistoryJSON
	if len(crHistory) == 0 {
		crHistory = []byte("[]")
	}
	var crRows []map[string]any
	if err := json.Unmarshal(crHistory, &crRows); err != nil {
		return nil, Manifest{}, fmt.Errorf("%w: change-request history: %v", ErrBundleInvalid, err)
	}
	for _, row := range crRows {
		if v, ok := row["org_id"].(string); ok && v != "" && v != orgID {
			return nil, Manifest{}, fmt.Errorf("%w: change-request row org_id %q in bundle for %q", ErrOrgIsolation, v, orgID)
		}
	}

	// Org isolation over the audit export itself.
	if err := checkExportOrgIsolation(in.AuditEventsJSONL, orgID); err != nil {
		return nil, Manifest{}, err
	}

	anchor := in.Anchor
	report, verr := audit.VerifyExportedChain(bytes.NewReader(in.AuditEventsJSONL), &anchor)
	auditValid := verr == nil && report != nil && report.Valid
	findingCount := 0
	verifiedCount := 0
	if report != nil {
		findingCount = len(report.Findings)
		verifiedCount = report.VerifiedCount
	}
	reportJSON, err := json.Marshal(report)
	if err != nil {
		return nil, Manifest{}, fmt.Errorf("%w: encode audit verification: %v", ErrBundleInvalid, err)
	}

	files := map[string][]byte{
		"audit-events.jsonl":          in.AuditEventsJSONL,
		"audit-verification.json":     reportJSON,
		"change-request-history.json": crHistory,
		"organization.json":           in.OrganizationSnapshotJSON,
	}
	// Pre-seal zero-secret guard over every payload byte.
	for name, payload := range files {
		if err := ScanSecretGuard(payload); err != nil {
			return nil, Manifest{}, fmt.Errorf("%w: file %s: %v", ErrSecretLeakGuard, name, err)
		}
		if err := scanCertificationClaims(payload); err != nil {
			return nil, Manifest{}, err
		}
	}
	if err := scanCertificationClaims([]byte(NonCertificationNotice)); err != nil {
		return nil, Manifest{}, err
	}

	status := StatusPass
	if !auditValid {
		status = StatusFail
	}
	manifest := Manifest{
		Schema:                 BundleSchema,
		OrgID:                  orgID,
		GeneratedAtMs:          in.GeneratedAtMs,
		OverallTechnicalStatus: status,
		NonCertificationNotice: NonCertificationNotice,
		Anchor:                 anchor,
		AuditValid:             auditValid,
		AuditVerifiedCount:     verifiedCount,
		AuditFindingCount:      findingCount,
		Files:                  map[string]string{},
	}
	for _, id := range frameworkIDs {
		manifest.Frameworks = append(manifest.Frameworks, Framework{ID: id, Scope: ScopeCustomerOrganizational})
	}

	if strings.TrimSpace(in.SignerKeyID) == "" || strings.TrimSpace(in.SignerPublicKeyB64) == "" {
		return nil, Manifest{}, fmt.Errorf("%w: bundle signer identity not configured", ErrBundleInvalid)
	}
	manifest.SignerKeyID = in.SignerKeyID
	manifest.SignerPublicKeyB64 = in.SignerPublicKeyB64
	for name, payload := range files {
		manifest.Files[name] = sha256Digest(payload)
	}
	core, err := manifestCoreBytes(manifest)
	if err != nil {
		return nil, Manifest{}, fmt.Errorf("%w: canonicalize manifest: %v", ErrBundleInvalid, err)
	}
	sigB64, err := in.Signer(BundleSigningDomain, core)
	if err != nil {
		return nil, Manifest{}, fmt.Errorf("%w: sign bundle manifest: %v", ErrBundleInvalid, err)
	}
	manifest.SignatureB64 = sigB64
	manifestBytes, err := audit.CanonicalizeValue(manifestMap(manifest))
	if err != nil {
		return nil, Manifest{}, fmt.Errorf("%w: encode manifest: %v", ErrBundleInvalid, err)
	}
	if err := ScanSecretGuard(manifestBytes); err != nil {
		return nil, Manifest{}, err
	}
	files["manifest.jcs.json"] = manifestBytes

	zipBytes, err := writeDeterministicZip(files, in.GeneratedAtMs)
	if err != nil {
		return nil, Manifest{}, err
	}
	return zipBytes, manifest, nil
}

func manifestMap(m Manifest) map[string]any {
	core := m.coreMap()
	core["signature_b64"] = m.SignatureB64
	return core
}

func checkExportOrgIsolation(jsonl []byte, orgID string) error {
	dec := json.NewDecoder(bytes.NewReader(jsonl))
	for {
		var ev audit.ExportedEvent
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("%w: audit export line: %v", ErrBundleInvalid, err)
		}
		if ev.OrgID == nil || *ev.OrgID != orgID {
			return fmt.Errorf("%w: audit event seq_no=%d org_id mismatch for bundle org %q", ErrOrgIsolation, ev.SeqNo, orgID)
		}
		if ev.ChainKey != orgID {
			return fmt.Errorf("%w: audit event seq_no=%d chain_key %q != bundle org %q", ErrOrgIsolation, ev.SeqNo, ev.ChainKey, orgID)
		}
	}
}

func writeDeterministicZip(files map[string][]byte, generatedAtMs int64) ([]byte, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	modTime := time.UnixMilli(generatedAtMs).UTC()
	for _, name := range names {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modTime}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return nil, fmt.Errorf("%w: zip entry %s: %v", ErrBundleInvalid, name, err)
		}
		if _, err := w.Write(files[name]); err != nil {
			return nil, fmt.Errorf("%w: zip entry %s: %v", ErrBundleInvalid, name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("%w: close bundle zip: %v", ErrBundleInvalid, err)
	}
	return buf.Bytes(), nil
}

// VerifyOptions pins the expected signer when set; otherwise the
// manifest-embedded public key is used (self-consistent offline
// verification; pinning is recommended for auditor use).
type VerifyOptions struct {
	ExpectedPublicKeyB64 string
}

// VerifyBundle verifies bundle integrity: zip structure, manifest
// signature, per-file digests, org isolation, certification-claim
// scan, and the embedded audit chain against the manifest anchor.
// A bundle whose chain is broken but whose integrity is intact
// verifies successfully and reports OverallTechnicalStatus=FAILED;
// any tampering (digest/signature/isolation) is an error.
func VerifyBundle(zipBytes []byte, opts VerifyOptions) (Manifest, *audit.ChainReport, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: open bundle zip: %v", ErrBundleInvalid, err)
	}
	contents := map[string][]byte{}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") {
			return Manifest{}, nil, fmt.Errorf("%w: unsafe bundle entry %q", ErrBundleInvalid, f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return Manifest{}, nil, fmt.Errorf("%w: open entry %s: %v", ErrBundleInvalid, f.Name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, 64<<20))
		_ = rc.Close()
		if err != nil {
			return Manifest{}, nil, fmt.Errorf("%w: read entry %s: %v", ErrBundleInvalid, f.Name, err)
		}
		contents[f.Name] = data
	}
	manifestBytes, ok := contents["manifest.jcs.json"]
	if !ok {
		return Manifest{}, nil, fmt.Errorf("%w: manifest.jcs.json missing", ErrBundleInvalid)
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: parse manifest: %v", ErrBundleInvalid, err)
	}
	if manifest.Schema != BundleSchema {
		return Manifest{}, nil, fmt.Errorf("%w: unknown manifest schema %q", ErrBundleInvalid, manifest.Schema)
	}
	// Strict inventory: exactly the listed files plus the manifest.
	for name := range contents {
		if name == "manifest.jcs.json" {
			continue
		}
		if _, listed := manifest.Files[name]; !listed {
			return Manifest{}, nil, fmt.Errorf("%w: unlisted bundle entry %q", ErrBundleInvalid, name)
		}
	}
	for name, digest := range manifest.Files {
		data, ok := contents[name]
		if !ok {
			return Manifest{}, nil, fmt.Errorf("%w: listed file %s missing", ErrBundleInvalid, name)
		}
		if sha256Digest(data) != digest {
			return Manifest{}, nil, fmt.Errorf("%w: digest mismatch for %s", ErrBundleInvalid, name)
		}
		if err := ScanSecretGuard(data); err != nil {
			return Manifest{}, nil, err
		}
		if err := scanCertificationClaims(data); err != nil {
			return Manifest{}, nil, err
		}
	}
	if err := scanCertificationClaims(manifestBytes); err != nil {
		return Manifest{}, nil, err
	}
	for _, fw := range manifest.Frameworks {
		if fw.Scope != ScopeCustomerOrganizational {
			return Manifest{}, nil, fmt.Errorf("%w: framework %s scope %q != %s", ErrBundleInvalid, fw.ID, fw.Scope, ScopeCustomerOrganizational)
		}
	}
	// Signature over the canonical core (signature field blanked).
	pubB64 := strings.TrimSpace(opts.ExpectedPublicKeyB64)
	if pubB64 == "" {
		pubB64 = manifest.SignerPublicKeyB64
	}
	pubRaw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return Manifest{}, nil, fmt.Errorf("%w: invalid signer public key", ErrBundleInvalid)
	}
	core, err := manifestCoreBytes(manifest)
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: canonicalize manifest core: %v", ErrBundleInvalid, err)
	}
	sigRaw, err := base64.StdEncoding.DecodeString(manifest.SignatureB64)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pubRaw), append([]byte(BundleSigningDomain), core...), sigRaw) {
		return Manifest{}, nil, fmt.Errorf("%w: manifest signature verification failed", ErrBundleInvalid)
	}
	// Audit chain + isolation against the manifest anchor.
	auditJSONL, ok := contents["audit-events.jsonl"]
	if !ok {
		return Manifest{}, nil, fmt.Errorf("%w: audit-events.jsonl missing", ErrBundleInvalid)
	}
	if err := checkExportOrgIsolation(auditJSONL, manifest.OrgID); err != nil {
		return Manifest{}, nil, err
	}
	anchor := manifest.Anchor
	report, verr := audit.VerifyExportedChain(bytes.NewReader(auditJSONL), &anchor)
	chainValid := verr == nil && report != nil && report.Valid
	if chainValid && manifest.OverallTechnicalStatus != StatusPass {
		return Manifest{}, nil, fmt.Errorf("%w: manifest status %q but chain verifies PASS", ErrBundleInvalid, manifest.OverallTechnicalStatus)
	}
	if !chainValid && manifest.OverallTechnicalStatus != StatusFail {
		return Manifest{}, nil, fmt.Errorf("%w: manifest status %q but chain is broken", ErrBundleInvalid, manifest.OverallTechnicalStatus)
	}
	return manifest, report, nil
}
