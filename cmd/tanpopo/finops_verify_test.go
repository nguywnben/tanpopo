// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/reconcile"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
)

func writeFinOpsVerifyFixture(t *testing.T, tamperEnvelopeTotal bool) (receiptPath, pubkeyPath string, priv ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	actualPicos := strings.Repeat("0", 29) + "100000000"
	doc := map[string]any{
		"billing_timezone":           "UTC",
		"hourly_leaf_count":          int64(1),
		"hourly_merkle_root":         strings.Repeat("a", 64),
		"ledger_id":                  "bgt_test",
		"org_id":                     "org_test",
		"period_end_ms":              int64(2000),
		"period_start_ms":            int64(1000),
		"scope_notice":               "gateway-metered only; not a vendor invoice (BRULE-035)",
		"sealed_at_ms":               int64(3000),
		"sealed_by_principal_id":     "prc_test",
		"settled_actual_picos":       actualPicos,
		"settled_count_marker":       nil,
		"settled_estimated_picos":    strings.Repeat("0", 38),
		"settled_unreconciled_picos": strings.Repeat("0", 38),
		"settlement_row_count":       int64(2),
		"state":                      "PERIOD_SEALED_GATEWAY_METERED",
		"total_cost_picos":           actualPicos,
	}
	delete(doc, "settled_count_marker")
	canonical, err := jcs.CanonicalizeValue(doc)
	if err != nil {
		t.Fatalf("canonicalize: %v", err)
	}
	sigB64, err := reconcile.SignReceiptJCS(priv, canonical)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	sum := sha256.Sum256(canonical)
	envTotal := actualPicos
	if tamperEnvelopeTotal {
		envTotal = strings.Repeat("0", 29) + "100000001"
	}
	env := map[string]any{
		"receipt_jcs_json":           string(canonical),
		"ed25519_sig_b64":            sigB64,
		"receipt_jcs_sha256":         hex.EncodeToString(sum[:]),
		"settled_actual_picos":       envTotal,
		"settled_estimated_picos":    strings.Repeat("0", 38),
		"settled_unreconciled_picos": strings.Repeat("0", 38),
		"total_cost_picos":           actualPicos,
		"settlement_row_count":       int64(2),
	}
	envBytes, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	dir := t.TempDir()
	receiptPath = filepath.Join(dir, "receipt.json")
	if err := os.WriteFile(receiptPath, envBytes, 0o600); err != nil {
		t.Fatalf("write receipt: %v", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(reconcile.SealPublicKey(priv))
	if err != nil {
		t.Fatalf("marshal pubkey: %v", err)
	}
	pubkeyPath = filepath.Join(dir, "pubkey.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	if err := os.WriteFile(pubkeyPath, pemBytes, 0o600); err != nil {
		t.Fatalf("write pubkey: %v", err)
	}
	return receiptPath, pubkeyPath, priv
}

func runFinOpsVerifyCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	code := run(args, &outBuf, &errBuf)
	return code, outBuf.String(), errBuf.String()
}

func TestFinOpsVerifyInvoiceOffline(t *testing.T) {
	receiptPath, pubkeyPath, _ := writeFinOpsVerifyFixture(t, false)
	code, out, _ := runFinOpsVerifyCLI(t, "finops", "verify-invoice", receiptPath, "--pubkey", pubkeyPath)
	if code != 0 {
		t.Fatalf("valid receipt exit = %d, want 0 (out=%q)", code, out)
	}
	if !strings.Contains(out, "valid:") {
		t.Fatalf("valid output = %q, want valid line", out)
	}
}

func TestFinOpsVerifyInvoiceTamperedEnvelopeMerkleMismatch(t *testing.T) {
	receiptPath, pubkeyPath, _ := writeFinOpsVerifyFixture(t, true)
	code, _, errOut := runFinOpsVerifyCLI(t, "finops", "verify-invoice", receiptPath, "--pubkey", pubkeyPath)
	if code != 23 {
		t.Fatalf("tampered envelope exit = %d, want 23 (stderr=%q)", code, errOut)
	}
	if !strings.Contains(errOut, "MERKLE_ROOT_MISMATCH") {
		t.Fatalf("stderr = %q, want MERKLE_ROOT_MISMATCH", errOut)
	}
}

func TestFinOpsVerifyInvoiceWrongPubkeyFailsClosed(t *testing.T) {
	receiptPath, _, _ := writeFinOpsVerifyFixture(t, false)
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	pubDER, _ := x509.MarshalPKIXPublicKey(reconcile.SealPublicKey(otherPriv))
	wrongPath := filepath.Join(t.TempDir(), "wrong.pem")
	if err := os.WriteFile(wrongPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o600); err != nil {
		t.Fatalf("write wrong pubkey: %v", err)
	}
	code, _, errOut := runFinOpsVerifyCLI(t, "finops", "verify-invoice", receiptPath, "--pubkey", wrongPath)
	if code != 22 {
		t.Fatalf("wrong pubkey exit = %d, want 22 (stderr=%q)", code, errOut)
	}
	if !strings.Contains(errOut, "INVALID_SIGNATURE") {
		t.Fatalf("stderr = %q, want INVALID_SIGNATURE", errOut)
	}
}
