// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package guardrail implements the TP-IMP-0077 pre-egress AI security
// pipeline (FEAT-054..057, FEAT-136, ADR-CAND-25): deterministic
// PII/secret/GlassWorm scanning, rune-safe streaming holdback,
// external/sidecar neural connectors gated behind in-boundary
// scrubbing, indirect tool-output injection shielding, the hosted
// remote-MCP bypass firewall helpers, and ephemeral RAM-only
// reversible PII tokenization. All scanning is fail-closed and
// pre-egress: a blocked verdict means zero bytes leave the boundary.
package guardrail

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Classification is a data_classification_policies class whose rail
// posture is regulated by BR-054-01/BRULE-026.
type Classification string

const (
	ClassConfidentialityBlocking Classification = "CONFIDENTIALITY_BLOCKING"
	ClassSecretLeakPrevention    Classification = "SECRET_LEAK_PREVENTION"
	ClassPIIDetection            Classification = "PII_REDACTION"
	ClassContentModeration       Classification = "CONTENT_MODERATION"
)

// IsConfidentialityRail reports whether the class must complete
// in-boundary, sequentially and fail-closed, before any egress.
func (c Classification) IsConfidentialityRail() bool {
	switch c {
	case ClassConfidentialityBlocking, ClassSecretLeakPrevention, ClassPIIDetection:
		return true
	}
	return false
}

// Mode is a guardrail hook execution posture.
type Mode string

const (
	ModeFailClosed  Mode = "FAIL_CLOSED"
	ModeSpeculative Mode = "SPECULATIVE_PARALLEL"
	ModeFailOpen    Mode = "FAIL_OPEN"
)

// TokenizationMode mirrors data_classification_policies handling.
type TokenizationMode string

const (
	TokenizeBlock      TokenizationMode = "BLOCK"
	TokenizeReversible TokenizationMode = "REVERSIBLE_TOKENIZE_RAM"
	TokenizeRedact     TokenizationMode = "REDACT"
)

// Canonical error codes. dlp_pre_egress_blocked is the unit-owned
// catalog code (422, BRULE-026/ADR-CAND-25); the per-category codes
// are the FEAT-054..057 table codes asserted by AC-054..057.
const (
	CodeDLPPreEgressBlocked    = "dlp_pre_egress_blocked"
	CodeContentPolicyBlocked   = "content_policy_blocked"
	CodeSecretDetected         = "secret_detected_in_prompt"
	CodePIIDetected            = "pii_policy_blocked"
	CodeUnicodeSmuggling       = "unicode_smuggling_blocked"
	CodeIndirectInjection      = "indirect_injection_blocked"
	CodeConfidentialityRail    = "confidentiality_rail_must_complete_pre_egress"
	CodePolicyCeilingViolation = "policy_ceiling_violation"
	CodeComplianceConflict     = "compliance_conflict"
	CodeRemoteMCPBypass        = "remote_mcp_bypass_denied"
	CodeResidencyMismatch      = "residency_mismatch"
	CodeModelLicenseDenied     = "model_license_denied"
	CodeResourceInUse          = "resource_in_use"
	CodeGuardrailUnavailable   = "guardrail_unavailable"
	CodeInvalidRE2Pattern      = "invalid_or_oversized_re2_pattern"
)

// Category is a deterministic detector class. Findings never carry
// matched plaintext; only category, byte span, and a SHA-256 digest
// of the match (evidence without payload leakage, BR-055-03).
type Category string

const (
	CatSecretPEM         Category = "secret_pem_private_key"
	CatSecretAWSKey      Category = "secret_aws_access_key"
	CatSecretGitHubToken Category = "secret_github_token"
	CatSecretSlackToken  Category = "secret_slack_token"
	CatSecretAPIKey      Category = "secret_api_key"
	CatPIICardLuhn       Category = "pii_payment_card_luhn"
	CatPIIIBAN           Category = "pii_iban"
	CatPIISSN            Category = "pii_ssn"
	CatPIIEmail          Category = "pii_email"
	CatPIIPhone          Category = "pii_phone"
	CatGlassWormTags     Category = "glassworm_unicode_tags"
	CatBidiControls      Category = "unicode_bidi_controls"
	CatIndirectInjection Category = "indirect_tool_injection"
	CatCustomRule        Category = "custom_re2_rule"
	CatNeuralNE          Category = "neural_named_entity"
	CatNeuralInjection   Category = "neural_injection"
)

// ClassificationOf maps a category to its regulating classification.
func (c Category) ClassificationOf() Classification {
	switch {
	case strings.HasPrefix(string(c), "secret_"):
		return ClassSecretLeakPrevention
	case strings.HasPrefix(string(c), "pii_"):
		return ClassPIIDetection
	case c == CatGlassWormTags || c == CatBidiControls || c == CatIndirectInjection:
		return ClassConfidentialityBlocking
	default:
		return ClassContentModeration
	}
}

// CodeStatus maps a category to its canonical blocking code + HTTP status.
func (c Category) CodeStatus() (string, int) {
	switch {
	case c == CatGlassWormTags || c == CatBidiControls:
		return CodeUnicodeSmuggling, 400
	case strings.HasPrefix(string(c), "secret_"):
		return CodeSecretDetected, 400
	case c == CatIndirectInjection || c == CatNeuralInjection:
		return CodeIndirectInjection, 400
	case strings.HasPrefix(string(c), "pii_") || c == CatNeuralNE:
		return CodePIIDetected, 400
	default:
		return CodeContentPolicyBlocked, 400
	}
}

// Finding is redacted evidence for one detector hit.
type Finding struct {
	Category Category
	Class    Classification
	// ByteStart/ByteEnd are offsets into the scanned text.
	ByteStart int
	ByteEnd   int
	// DigestSHA256 is hex(SHA-256(matched text)); never the plaintext.
	DigestSHA256 string
}

// BlockError is the fail-closed verdict for a scan.
type BlockError struct {
	Code     string
	Status   int
	Findings []Finding
}

func (e *BlockError) Error() string {
	if e == nil {
		return "<nil>"
	}
	cats := make([]string, 0, len(e.Findings))
	for _, f := range e.Findings {
		cats = append(cats, string(f.Category))
	}
	return fmt.Sprintf("guardrail: %s (%d): %s", e.Code, e.Status, strings.Join(cats, ","))
}

// DLPCode is the unit-owned catalog code recorded in audit metadata for
// every pre-egress block (422 dlp_pre_egress_blocked, BRULE-026).
const DLPCode = CodeDLPPreEgressBlocked

// BlockForFindings picks the precedence-winning category code:
// unicode smuggling > secret > indirect injection > PII > custom.
func BlockForFindings(findings []Finding) *BlockError {
	if len(findings) == 0 {
		return nil
	}
	rank := func(c Category) int {
		switch {
		case c == CatGlassWormTags || c == CatBidiControls:
			return 0
		case strings.HasPrefix(string(c), "secret_"):
			return 1
		case c == CatIndirectInjection || c == CatNeuralInjection:
			return 2
		case strings.HasPrefix(string(c), "pii_") || c == CatNeuralNE:
			return 3
		default:
			return 4
		}
	}
	best := findings[0]
	for _, f := range findings[1:] {
		if rank(f.Category) < rank(best.Category) {
			best = f
		}
	}
	code, status := best.Category.CodeStatus()
	return &BlockError{Code: code, Status: status, Findings: findings}
}

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ClassificationPolicy is the validated shape of a
// data_classification_policies row consumed by the pipeline.
type ClassificationPolicy struct {
	Class                   Classification
	Mode                    Mode
	Tokenization            TokenizationMode
	AllowVendorHostedMCP    bool
	RequireHipaaBAA         bool
	RequireUpstreamZDR      bool
	BlockUnmanagedRemoteMCP bool
	// AllowlistExemption requests scanner allowlisting for this
	// class. On confidentiality rails this exceeds the policy
	// ceiling (422 policy_ceiling_violation, AC-055-03).
	AllowlistExemption bool
}

// Validate enforces BR-054-01 (confidentiality rails sequential
// fail-closed), BR-057-01/02 (remote-MCP default block + compliance
// conflict). Returns a *BlockError with the canonical code.
func (p ClassificationPolicy) Validate() *BlockError {
	if p.AllowlistExemption && p.Class.IsConfidentialityRail() {
		return &BlockError{Code: CodePolicyCeilingViolation, Status: 422}
	}
	if p.Class.IsConfidentialityRail() && p.Mode != ModeFailClosed {
		return &BlockError{Code: CodeConfidentialityRail, Status: 422}
	}
	if p.AllowVendorHostedMCP && (p.RequireHipaaBAA || p.RequireUpstreamZDR) {
		return &BlockError{Code: CodeComplianceConflict, Status: 422}
	}
	return nil
}
