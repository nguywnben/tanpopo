// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/finops/reconcile"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
)

// exitMerkleMismatch is the canonical SPEC-OPS-04 exit code for
// MERKLE_ROOT_MISMATCH (INVALID_SIGNATURE uses testharness.ExitContract=22).
const exitMerkleMismatch = 23

func newFinOpsCommand(loc i18n.Locale) *cobra.Command {
	finopsCmd := &cobra.Command{
		Use:   "finops",
		Short: i18n.T(loc, "cli.finops.short"),
	}
	var pubkeyPath, sigPath string
	verifyCmd := &cobra.Command{
		Use:   "verify-invoice <receipt.json>",
		Short: i18n.T(loc, "cli.finops.verify.short"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFinOpsVerify(cmd.OutOrStdout(), args[0], pubkeyPath, sigPath)
		},
	}
	verifyCmd.Flags().StringVar(&pubkeyPath, "pubkey", "", i18n.T(loc, "cli.finops.verify.pubkey"))
	verifyCmd.Flags().StringVar(&sigPath, "sig", "", i18n.T(loc, "cli.finops.verify.sig"))
	finopsCmd.AddCommand(verifyCmd)
	return finopsCmd
}

type finOpsSealEnvelope struct {
	ReceiptJCSJSON           string `json:"receipt_jcs_json"`
	SignatureB64             string `json:"ed25519_sig_b64"`
	ReceiptJCSHA256          string `json:"receipt_jcs_sha256"`
	SettledActualPicos       string `json:"settled_actual_picos"`
	SettledEstimatedPicos    string `json:"settled_estimated_picos"`
	SettledUnreconciledPicos string `json:"settled_unreconciled_picos"`
	TotalCostPicos           string `json:"total_cost_picos"`
	SettlementRowCount       *int64 `json:"settlement_row_count"`
}

// runFinOpsVerifyOffline verifies a signed FinOps period receipt with
// zero DB/network access (BR-042-02): Ed25519 signature over the JCS
// canonical receipt (domain-separated seal subkey), plus envelope
// cross-checks (receipt hash and totals) reported as
// MERKLE_ROOT_MISMATCH. The receipt file is normally the seal DTO JSON
// returned by GET /admin/v1/usage/receipts; a raw JCS receipt file may
// be used together with --sig <b64-file>.
func runFinOpsVerifyOffline(out io.Writer, receiptPath, pubkeyPath, sigPath string) error {
	if strings.TrimSpace(pubkeyPath) == "" {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: "--pubkey is required"}
	}
	pubPEM, err := os.ReadFile(pubkeyPath)
	if err != nil {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: fmt.Sprintf("read pubkey: %v", err)}
	}
	block, _ := pem.Decode(pubPEM)
	if block == nil {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: "invalid pubkey PEM"}
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: "invalid pubkey PEM"}
	}
	pub, ok := parsed.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: "pubkey is not an Ed25519 public key"}
	}
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: fmt.Sprintf("read receipt: %v", err)}
	}
	var env finOpsSealEnvelope
	receipt := raw
	sigB64 := ""
	envelope := false
	if jErr := json.Unmarshal(raw, &env); jErr == nil && strings.TrimSpace(env.ReceiptJCSJSON) != "" {
		envelope = true
		receipt = []byte(env.ReceiptJCSJSON)
		sigB64 = strings.TrimSpace(env.SignatureB64)
	} else {
		if strings.TrimSpace(sigPath) == "" {
			return &testharness.ExitError{Code: testharness.ExitValidation, Message: "--sig is required for raw JCS receipt files"}
		}
		sigRaw, sErr := os.ReadFile(sigPath)
		if sErr != nil {
			return &testharness.ExitError{Code: testharness.ExitValidation, Message: fmt.Sprintf("read signature: %v", sErr)}
		}
		sigB64 = strings.TrimSpace(string(sigRaw))
	}
	if sigB64 == "" {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: "missing ed25519_sig_b64"}
	}
	if vErr := reconcile.VerifyReceipt(receipt, sigB64, pub); vErr != nil {
		if errors.Is(vErr, reconcile.ErrInvalidSignature) {
			return &testharness.ExitError{Code: testharness.ExitContract, Message: "INVALID_SIGNATURE"}
		}
		return &testharness.ExitError{Code: testharness.ExitContract, Message: "INVALID_SIGNATURE"}
	}
	var doc map[string]any
	if envelope {
		// Recompute/cross-check prong (offline): the envelope hash and
		// totals must match the signed receipt exactly, otherwise the
		// file was tampered outside the signed payload.
		canonical, cErr := jcs.CanonicalizeJSON(receipt)
		if cErr != nil {
			return &testharness.ExitError{Code: exitMerkleMismatch, Message: "MERKLE_ROOT_MISMATCH"}
		}
		if env.ReceiptJCSHA256 != "" {
			sum := sha256.Sum256(canonical)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(env.ReceiptJCSHA256)) {
				return &testharness.ExitError{Code: exitMerkleMismatch, Message: "MERKLE_ROOT_MISMATCH"}
			}
		}
		if jErr := json.Unmarshal(receipt, &doc); jErr != nil {
			return &testharness.ExitError{Code: exitMerkleMismatch, Message: "MERKLE_ROOT_MISMATCH"}
		}
		for field, envVal := range map[string]string{
			"settled_actual_picos":       env.SettledActualPicos,
			"settled_estimated_picos":    env.SettledEstimatedPicos,
			"settled_unreconciled_picos": env.SettledUnreconciledPicos,
			"total_cost_picos":           env.TotalCostPicos,
		} {
			if envVal == "" {
				continue
			}
			docVal, _ := doc[field].(string)
			if docVal != envVal {
				return &testharness.ExitError{Code: exitMerkleMismatch, Message: "MERKLE_ROOT_MISMATCH"}
			}
		}
		if env.SettlementRowCount != nil {
			if docCount, okCount := doc["settlement_row_count"].(float64); !okCount || int64(docCount) != *env.SettlementRowCount {
				return &testharness.ExitError{Code: exitMerkleMismatch, Message: "MERKLE_ROOT_MISMATCH"}
			}
		}
	}
	orgID, _ := doc["org_id"].(string)
	ledgerID, _ := doc["ledger_id"].(string)
	_, _ = fmt.Fprintf(out, "valid: %s %s\n", orgID, ledgerID)
	return nil
}

func runFinOpsVerify(out io.Writer, receiptPath, pubkeyPath, sigPath string) error {
	return runFinOpsVerifyOffline(out, receiptPath, pubkeyPath, sigPath)
}
