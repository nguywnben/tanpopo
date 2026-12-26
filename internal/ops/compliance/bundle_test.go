// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package compliance_test

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/ops/compliance"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

func testSigner(t *testing.T) (compliance.SignFunc, string, string) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return func(domain string, payload []byte) (string, error) {
		msg := append([]byte(domain), payload...)
		return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)), nil
	}, "test-signer-1", base64.StdEncoding.EncodeToString([]byte(pub))
}

// makeChainJSONL builds a correctly hash-chained export for orgID.
func makeChainJSONL(t *testing.T, orgID string, n int) ([]byte, audit.ChainAnchor) {
	t.Helper()
	prev := audit.GenesisHash(orgID)
	var lines []string
	var last audit.StoredEvent
	for i := 1; i <= n; i++ {
		meta := map[string]any{"i": float64(i)}
		ev := port.AuditEvent{
			ID: fmt.Sprintf("aud_%d", i), CreatedAtMs: int64(1700000000000 + i),
			OrgID: &orgID, ActorKind: "PRINCIPAL", ActorID: "principal-1",
			EntryPoint: port.AuditEntryPointAdminAPI, EventType: "test.event",
			TargetType: "widget", TargetID: "w1",
			MetadataJSON: fmt.Sprintf(`{"i":%d}`, i),
		}
		env, err := audit.CanonicalEnvelopeBytes(ev, meta)
		if err != nil {
			t.Fatal(err)
		}
		entry := audit.ComputeEntryHash(orgID, int64(i), prev, env)
		last = audit.StoredEvent{
			ID: ev.ID, CreatedAtMs: ev.CreatedAtMs, OrgID: &orgID, ChainKey: orgID,
			SeqNo: int64(i), ActorKind: ev.ActorKind, ActorID: ev.ActorID,
			EntryPoint: ev.EntryPoint, EventType: ev.EventType, TargetType: ev.TargetType,
			TargetID: ev.TargetID, MetadataJSON: ev.MetadataJSON,
			PrevHash: prev, EntryHash: entry,
		}
		line, err := json.Marshal(audit.ToExportedEvent(last))
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(line))
		prev = entry
	}
	return []byte(strings.Join(lines, "\n") + "\n"), audit.ChainAnchor{
		ChainKey: orgID, TerminalSeqNo: last.SeqNo, TerminalHash: last.EntryHash,
		Source: "audit_chain_heads",
	}
}

func bundleInput(t *testing.T, orgID string) compliance.BundleInput {
	t.Helper()
	jsonl, anchor := makeChainJSONL(t, orgID, 4)
	sign, keyID, pub := testSigner(t)
	return compliance.BundleInput{
		OrgID: orgID, GeneratedAtMs: 1700000001000,
		AuditEventsJSONL: jsonl, Anchor: anchor,
		OrganizationSnapshotJSON: []byte(fmt.Sprintf(`{"id":%q,"slug":"acme","compliance_profile":"EU_AI_ACT_HIGH_RISK"}`, orgID)),
		SignerKeyID:              keyID, SignerPublicKeyB64: pub, Signer: sign,
	}
}

func TestTP0080ComplianceBundleRoundTrip(t *testing.T) {
	in := bundleInput(t, "org_a")
	zipBytes, manifest, err := compliance.BuildBundle(in)
	if err != nil {
		t.Fatalf("BuildBundle: %v", err)
	}
	if manifest.OverallTechnicalStatus != compliance.StatusPass {
		t.Fatalf("status=%q want PASS", manifest.OverallTechnicalStatus)
	}
	if len(manifest.Frameworks) != 4 {
		t.Fatalf("frameworks=%d want 4", len(manifest.Frameworks))
	}
	for _, fw := range manifest.Frameworks {
		if fw.Scope != compliance.ScopeCustomerOrganizational {
			t.Fatalf("framework %s scope=%q", fw.ID, fw.Scope)
		}
	}
	// AC-072-03: zero certification claims anywhere in the zip.
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		rc, _ := f.Open()
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		lower := strings.ToLower(string(data))
		for _, claim := range []string{"soc 2 certified", "hipaa certified", "iso 42001 certified", "certified soc", "certified hipaa"} {
			if strings.Contains(lower, claim) {
				t.Fatalf("zip entry %s contains certification claim %q", f.Name, claim)
			}
		}
	}
	verified, report, err := compliance.VerifyBundle(zipBytes, compliance.VerifyOptions{})
	if err != nil {
		t.Fatalf("VerifyBundle: %v", err)
	}
	if verified.OrgID != "org_a" || !verified.AuditValid || report == nil || report.VerifiedCount != 4 {
		t.Fatalf("unexpected verify result manifest=%+v report=%+v", verified, report)
	}
}

func TestTP0080ComplianceBundleTamperAndBrokenChain(t *testing.T) {
	in := bundleInput(t, "org_a")
	zipBytes, _, err := compliance.BuildBundle(in)
	if err != nil {
		t.Fatal(err)
	}
	// Flip one byte inside the zip payload (compressed data region):
	// rebuild a zip with a tampered audit-events.jsonl instead.
	zr, _ := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = data
	}
	tampered := append([]byte{}, files["audit-events.jsonl"]...)
	tampered[10] ^= 0x01
	files["audit-events.jsonl"] = tampered
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, _ := zw.Create(name)
		_, _ = w.Write(data)
	}
	_ = zw.Close()
	if _, _, err := compliance.VerifyBundle(buf.Bytes(), compliance.VerifyOptions{}); err == nil {
		t.Fatal("expected tampered bundle verification to fail")
	}

	// Broken chain at export time: bundle stamps FAILED, still verifiable.
	broken := bundleInput(t, "org_a")
	lines := strings.Split(strings.TrimSpace(string(broken.AuditEventsJSONL)), "\n")
	var ev map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &ev); err != nil {
		t.Fatal(err)
	}
	ev["metadata"] = map[string]any{"i": 99.0}
	badLine, _ := json.Marshal(ev)
	lines[1] = string(badLine)
	broken.AuditEventsJSONL = []byte(strings.Join(lines, "\n") + "\n")
	zipBytes2, manifest2, err := compliance.BuildBundle(broken)
	if err != nil {
		t.Fatalf("BuildBundle broken chain: %v", err)
	}
	if manifest2.OverallTechnicalStatus != compliance.StatusFail {
		t.Fatalf("broken-chain status=%q want FAILED", manifest2.OverallTechnicalStatus)
	}
	verified2, _, err := compliance.VerifyBundle(zipBytes2, compliance.VerifyOptions{})
	if err != nil {
		t.Fatalf("VerifyBundle broken-chain bundle: %v", err)
	}
	if verified2.OverallTechnicalStatus != compliance.StatusFail {
		t.Fatalf("verified status=%q want FAILED (truthful, not PASS)", verified2.OverallTechnicalStatus)
	}
}

func TestTP0080ComplianceBundleIsolationAndSecretGuard(t *testing.T) {
	// org_b chain inside an org_a bundle must fail isolation.
	in := bundleInput(t, "org_b")
	in.OrgID = "org_a"
	if _, _, err := compliance.BuildBundle(in); !errors.Is(err, compliance.ErrOrgIsolation) {
		t.Fatalf("cross-org bundle: err=%v want ErrOrgIsolation", err)
	}

	// Secret material in any payload trips the pre-seal guard.
	in2 := bundleInput(t, "org_a")
	in2.OrganizationSnapshotJSON = []byte(`{"id":"org_a","note":"vk_tp_secretvalue"}`)
	if _, _, err := compliance.BuildBundle(in2); !errors.Is(err, compliance.ErrSecretLeakGuard) {
		t.Fatalf("secret guard: err=%v want ErrSecretLeakGuard", err)
	}

	// Whitespace-spacing variant of a guarded key also trips the guard.
	in3 := bundleInput(t, "org_a")
	in3.OrganizationSnapshotJSON = []byte(`{"id":"org_a","password" : "hunter2"}`)
	if _, _, err := compliance.BuildBundle(in3); !errors.Is(err, compliance.ErrSecretLeakGuard) {
		t.Fatalf("secret guard spacing variant: err=%v want ErrSecretLeakGuard", err)
	}
}

func TestTP0080ErasureCertificateSignVerify(t *testing.T) {
	sign, keyID, pub := testSigner(t)
	cert, err := compliance.SignErasureCertificate(keyID, pub, sign, compliance.ErasureCertificate{
		OrgID: "org_dead", DestroyedDEKID: "org_dead:v1:g1",
		ShreddedAtMs: 1700000002000, RevokedVirtualKeys: 3,
		AuditSeqNo: 42, AuditEntryHash: strings.Repeat("ab", 32),
	})
	if err != nil {
		t.Fatalf("SignErasureCertificate: %v", err)
	}
	if cert.TerminalStatus != compliance.TerminalStatusCryptoShredded {
		t.Fatalf("terminal status=%q", cert.TerminalStatus)
	}
	encoded, err := compliance.EncodeErasureCertificateJSON(cert)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := compliance.ParseErasureCertificateJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := compliance.VerifyErasureCertificate(parsed, ""); err != nil {
		t.Fatalf("VerifyErasureCertificate: %v", err)
	}
	// Tampered org binding must fail.
	parsed.OrgID = "org_other"
	if err := compliance.VerifyErasureCertificate(parsed, ""); err == nil {
		t.Fatal("expected tampered certificate to fail verification")
	}
	// Wrong pinned key must fail.
	otherSeed := make([]byte, ed25519.SeedSize)
	for i := range otherSeed {
		otherSeed[i] = byte(200 - i)
	}
	otherPub := base64.StdEncoding.EncodeToString([]byte(ed25519.NewKeyFromSeed(otherSeed).Public().(ed25519.PublicKey)))
	if err := compliance.VerifyErasureCertificate(cert, otherPub); err == nil {
		t.Fatal("expected wrong-key verification to fail")
	}
}
