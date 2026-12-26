// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0080 (FEAT-071, LC-03): EU AI Act high-risk provenance
// profile logic. Pure policy helpers consumed by the admin
// compliance-profile surface and available to data-plane handlers:
// provenance response headers only under the high-risk profile
// (BRULE-034: a default solo workspace emits zero extra headers),
// sanitized model provenance with zero prompt bytes, the >=180-day
// retention floor with auto-elevation, and monotonic ceiling rules
// (422 policy_ceiling_violation / retention_below_compliance_floor).

package audit

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

// EUAIActHighRiskProfile is the organizations.compliance_profile
// value enabling the FEAT-071 high-risk logging profile.
const EUAIActHighRiskProfile = "EU_AI_ACT_HIGH_RISK"

// HighRiskRetentionFloorDays is the minimum audit/telemetry
// retention (days) while EU_AI_ACT_HIGH_RISK is in force (AC-071-01).
const HighRiskRetentionFloorDays = 180

// Canonical error codes for profile-ceiling violations.
const (
	ErrCodePolicyCeilingViolation = "policy_ceiling_violation"
	ErrCodeRetentionBelowFloor    = "retention_below_compliance_floor"
)

// ErrPolicyCeilingViolation marks a profile mutation that would
// lower protection below a mandated parent (org-scope) profile.
var ErrPolicyCeilingViolation = errors.New("audit: policy ceiling violation")

// ErrRetentionBelowComplianceFloor marks a retention below the
// 180-day high-risk floor.
var ErrRetentionBelowComplianceFloor = errors.New("audit: retention below compliance floor")

var adapterDigestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// IsEUAIActHighRisk reports whether a compliance profile enables
// the FEAT-071 high-risk provenance profile.
func IsEUAIActHighRisk(profile string) bool {
	return strings.EqualFold(strings.TrimSpace(profile), EUAIActHighRiskProfile)
}

// SanitizeModelProvenance reduces a model identifier to a safe
// header token: control/whitespace runs collapse, header-hostile
// characters are dropped, and the result is length-capped. Prompt
// bytes never belong in provenance values; callers pass model IDs
// only.
func SanitizeModelProvenance(model string) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range strings.TrimSpace(model) {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte('-')
				lastSpace = true
			}
			continue
		}
		if r == '"' || r == '\\' || r == '\n' || r == '\r' {
			continue
		}
		b.WriteRune(r)
		lastSpace = false
		if b.Len() >= 128 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

// ProvenanceHeaders returns the FEAT-071 response headers for a
// completed generation. When the high-risk profile is not enabled
// it returns nil (AC-071-03: zero extra headers). The adapter digest
// is emitted only when it is a well-formed sha256 pin.
func ProvenanceHeaders(profile, model, adapterDigest string) map[string]string {
	if !IsEUAIActHighRisk(profile) {
		return nil
	}
	headers := map[string]string{"X-Tanpopo-AI-Generated": "true"}
	if sanitized := SanitizeModelProvenance(model); sanitized != "" {
		headers["X-Tanpopo-Model-Provenance"] = sanitized
	}
	if d := strings.TrimSpace(adapterDigest); adapterDigestRe.MatchString(d) {
		headers["X-Tanpopo-Adapter-Digest"] = d
	}
	return headers
}

// EffectiveRetentionDays applies the high-risk floor: enabling the
// profile auto-elevates a lower retention to 180 days (AC-071-01);
// any other profile keeps the requested value untouched.
func EffectiveRetentionDays(profile string, requestedDays int) int {
	if IsEUAIActHighRisk(profile) && requestedDays < HighRiskRetentionFloorDays {
		return HighRiskRetentionFloorDays
	}
	return requestedDays
}

// ValidateRetentionDays rejects an explicit retention below the
// 180-day floor under the high-risk profile (AC-071-02).
func ValidateRetentionDays(profile string, retentionDays int) error {
	if IsEUAIActHighRisk(profile) && retentionDays > 0 && retentionDays < HighRiskRetentionFloorDays {
		return ErrRetentionBelowComplianceFloor
	}
	return nil
}

// ValidateProfileTransition enforces monotonic inheritance
// (BR-071-03): disabling or weakening a profile that is mandated
// at org scope is a ceiling violation for non-owner actors, and
// enabling the high-risk profile may not carry a sub-floor
// retention. current/mandated describe the org-scope mandate.
func ValidateProfileTransition(currentProfile, nextProfile string, mandated bool, actorIsOrgOwnerOrOperator bool, retentionDays int) error {
	currentHigh := IsEUAIActHighRisk(currentProfile)
	nextHigh := IsEUAIActHighRisk(nextProfile)
	if currentHigh && !nextHigh && mandated && !actorIsOrgOwnerOrOperator {
		return ErrPolicyCeilingViolation
	}
	if nextHigh && retentionDays > 0 && retentionDays < HighRiskRetentionFloorDays {
		return ErrRetentionBelowComplianceFloor
	}
	return nil
}
