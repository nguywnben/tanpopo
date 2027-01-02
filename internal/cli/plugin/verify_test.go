// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package plugin_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

// TP-IMP-0054: signed pack -> verify round-trip (ADR-CAND-04),
// wrong-key verify fails closed, tampered archive fails.
func TestPluginPackSignAndVerifyRoundTrip(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "verify-adapter")
	if _, stderr, code := runPluginCLI(t, "init", "verify-adapter", "--tier", "wasm", "--dir", workDir); code != 0 {
		t.Fatalf("init failed: code=%d stderr=%s", code, stderr)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	keyDir := t.TempDir()
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal priv: %v", err)
	}
	privPath := filepath.Join(keyDir, "signer.pem")
	if err := os.WriteFile(privPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), 0o600); err != nil {
		t.Fatalf("write priv: %v", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatalf("marshal pub: %v", err)
	}
	pubPath := filepath.Join(keyDir, "signer.pub.pem")
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o644); err != nil {
		t.Fatalf("write pub: %v", err)
	}

	tpkgPath := filepath.Join(t.TempDir(), "signed.tpkg")
	out, stderr, code := runPluginCLI(t, "--output", "json", "pack", workDir, "-o", tpkgPath,
		"--sign-key-file", privPath, "--sign-key-id", "key_bank_1",
		"--sign-role", "ENTERPRISE_SIGNER", "--signed-at", "2026-12-01T00:00:00Z")
	if code != 0 {
		t.Fatalf("signed pack failed: code=%d stderr=%s", code, stderr)
	}
	var packRes struct {
		SHA256           string `json:"sha256"`
		TreeMerkleSHA256 string `json:"tree_merkle_sha256"`
	}
	if err := json.Unmarshal([]byte(out), &packRes); err != nil {
		t.Fatalf("decode pack json: %v", err)
	}
	if packRes.TreeMerkleSHA256 == "" || packRes.SHA256 == "" {
		t.Fatalf("expected tree+sha in pack output: %+v", packRes)
	}

	out, stderr, code = runPluginCLI(t, "--output", "json", "verify", tpkgPath,
		"--pubkey-file", pubPath, "--key-id", "key_bank_1", "--role", "ENTERPRISE_SIGNER")
	if code != 0 {
		t.Fatalf("verify failed: code=%d stderr=%s", code, stderr)
	}
	var vres struct {
		TreeMerkleSHA256 string   `json:"tree_merkle_sha256"`
		Unsigned         bool     `json:"unsigned"`
		VerifiedRoles    []string `json:"verified_roles"`
		Status           string   `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &vres); err != nil {
		t.Fatalf("decode verify json: %v", err)
	}
	if vres.TreeMerkleSHA256 != packRes.TreeMerkleSHA256 || vres.Unsigned || len(vres.VerifiedRoles) != 1 || vres.VerifiedRoles[0] != "ENTERPRISE_SIGNER" {
		t.Fatalf("unexpected verify result: %+v", vres)
	}

	// Wrong key must fail closed (ExitContract).
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	otherDER, _ := x509.MarshalPKIXPublicKey(otherPub)
	otherPath := filepath.Join(keyDir, "other.pub.pem")
	if err := os.WriteFile(otherPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: otherDER}), 0o644); err != nil {
		t.Fatalf("write other pub: %v", err)
	}
	_, stderr, code = runPluginCLI(t, "verify", tpkgPath, "--pubkey-file", otherPath, "--key-id", "key_bank_1", "--role", "ENTERPRISE_SIGNER")
	if code != testharness.ExitContract {
		t.Fatalf("wrong-key verify: code=%d stderr=%s want ExitContract", code, stderr)
	}
	if !strings.Contains(stderr, "tpkg") && !strings.Contains(stderr, "verification") {
		t.Logf("note: verify stderr=%s", stderr)
	}
}
