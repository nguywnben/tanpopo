// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package engine_test

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/policy/engine"
)

// AC-054-03 (engine side): child GUARDRAIL downgrade under a
// FAIL_CLOSED guardrail ancestor is a rail violation; cross-type
// isolation (TP-0019) is preserved.
func TestGuardrailRailDowngradeAC05403(t *testing.T) {
	child := engine.CandidatePolicy{
		ScopeType:   snapshot.PolicyScopeProject,
		PolicyType:  snapshot.PolicyTypeGuardrail,
		FailureMode: snapshot.PolicyFailureOpen,
		Rules: snapshot.PolicyRulesView{GuardrailHooks: []snapshot.GuardrailHookSpec{
			{ExtensionID: "ext_org", FailurePosture: snapshot.PolicyFailureOpen},
		}},
	}
	// Ancestor guardrail FAIL_CLOSED -> rail downgrade rejected.
	if err := engine.ValidateChildPolicyWithinAncestors(nil, true, child); !errors.Is(err, engine.ErrGuardrailRailMustCompletePreEgress) || !errors.Is(err, engine.ErrPolicyRelaxationForbidden) {
		t.Fatalf("expected rail+relaxation errors, got %v", err)
	}
	// No FAIL_CLOSED guardrail ancestor (cross-type isolation, TP-0019):
	// the store computes ancestorFailureClosed per policy type, so a
	// RATE_LIMIT-only FAIL_CLOSED ancestor arrives as false here.
	if err := engine.ValidateChildPolicyWithinAncestors(nil, false, child); err != nil {
		t.Fatalf("cross-type isolation must allow child guardrail, got %v", err)
	}
}
