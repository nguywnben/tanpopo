// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package audit

import (
	"errors"
	"strings"
	"testing"
)

func TestTP0080ProvenanceHeadersHighRiskAndDefault(t *testing.T) {
	// AC-071-01: high-risk profile emits headers, sanitized provenance,
	// adapter digest pin only when well-formed; zero prompt bytes.
	headers := ProvenanceHeaders(EUAIActHighRiskProfile, "gpt-5\n\"injected\"", "sha256:"+strings.Repeat("a", 64))
	if headers["X-Tanpopo-AI-Generated"] != "true" {
		t.Fatalf("missing AI-generated header: %v", headers)
	}
	if strings.Contains(headers["X-Tanpopo-Model-Provenance"], "\"") || strings.Contains(headers["X-Tanpopo-Model-Provenance"], "\n") {
		t.Fatalf("provenance not sanitized: %q", headers["X-Tanpopo-Model-Provenance"])
	}
	if headers["X-Tanpopo-Adapter-Digest"] == "" {
		t.Fatalf("adapter digest missing: %v", headers)
	}
	badDigest := ProvenanceHeaders(EUAIActHighRiskProfile, "model-x", "not-a-digest")
	if _, ok := badDigest["X-Tanpopo-Adapter-Digest"]; ok {
		t.Fatalf("malformed adapter digest emitted: %v", badDigest)
	}

	// AC-071-03: default solo workspace (no profile) emits zero headers.
	if got := ProvenanceHeaders("STANDARD", "model-x", "sha256:"+strings.Repeat("a", 64)); got != nil {
		t.Fatalf("default profile must emit no headers, got %v", got)
	}
	if got := ProvenanceHeaders("", "model-x", ""); got != nil {
		t.Fatalf("empty profile must emit no headers, got %v", got)
	}
}

func TestTP0080EUAIActRetentionFloorAndCeiling(t *testing.T) {
	// AC-071-01: 30d auto-elevates to 180d under the high-risk profile.
	if got := EffectiveRetentionDays(EUAIActHighRiskProfile, 30); got != 180 {
		t.Fatalf("effective retention=%d want 180", got)
	}
	if got := EffectiveRetentionDays("STANDARD", 30); got != 30 {
		t.Fatalf("standard retention=%d want 30", got)
	}
	// AC-071-02: explicit sub-floor retention rejected.
	if err := ValidateRetentionDays(EUAIActHighRiskProfile, 90); !errors.Is(err, ErrRetentionBelowComplianceFloor) {
		t.Fatalf("90d under high-risk: err=%v", err)
	}
	if err := ValidateRetentionDays(EUAIActHighRiskProfile, 365); err != nil {
		t.Fatalf("365d under high-risk: err=%v", err)
	}
	// AC-071-02: TEAM_ADMIN (non-owner) disabling mandated profile rejected;
	// ORG_OWNER/OPERATOR may disable.
	if err := ValidateProfileTransition(EUAIActHighRiskProfile, "STANDARD", true, false, 365); !errors.Is(err, ErrPolicyCeilingViolation) {
		t.Fatalf("team-admin disable: err=%v", err)
	}
	if err := ValidateProfileTransition(EUAIActHighRiskProfile, "STANDARD", true, true, 365); err != nil {
		t.Fatalf("owner disable: err=%v", err)
	}
	// Enabling high-risk with sub-floor retention rejected at transition too.
	if err := ValidateProfileTransition("STANDARD", EUAIActHighRiskProfile, false, false, 90); !errors.Is(err, ErrRetentionBelowComplianceFloor) {
		t.Fatalf("enable with 90d: err=%v", err)
	}
}
