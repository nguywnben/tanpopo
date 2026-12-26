// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime_test

import (
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
)

func controls(list []realtime.UnsatisfiedControl) map[string]bool {
	out := map[string]bool{}
	for _, u := range list {
		out[u.Control] = true
	}
	return out
}

var fullCaps = realtime.ProviderCapabilities{
	SupportsDirectEphemeralToken:   true,
	DirectLocksSingleUse:           true,
	DirectLocksModel:               true,
	DirectLocksInstructions:        true,
	DirectLocksTools:               true,
	DirectEnforcesSessionCutoff:    true,
	DirectReportsServerSideUsage:   true,
	SupportsGovernedBidiProxy:      true,
}

// openAILikeCaps mirrors the dated provider audit: direct tokens do
// not lock model/instructions/tools, are multi-use until expiry, and
// enforce no server-side session cutoff (ADR-CAND-23 §3.1).
var openAILikeCaps = realtime.ProviderCapabilities{
	SupportsDirectEphemeralToken: true,
	SupportsGovernedBidiProxy:    true,
}

func TestGateDirectDisabledByDefault(t *testing.T) {
	unsat := realtime.EvaluateDirectAdmission(realtime.PolicyRequirements{}, fullCaps)
	if !controls(unsat)["allow_direct_ephemeral_broker_disabled"] {
		t.Fatalf("unsatisfied = %v, want allow_direct control", unsat)
	}
}

func TestGateInlineDLPAndControlsRejectDirect(t *testing.T) {
	// AC-127-03: inline frame DLP, VPC pinning, <5s revocation, and
	// authoritative metering each independently reject direct mode.
	policy := realtime.PolicyRequirements{
		AllowDirectEphemeralBroker: true,
		RequireInlineFrameDLP:      true,
		RequireVPCEgressPinning:    true,
		RequireMidSessionRevocation: true,
	}
	unsat := realtime.EvaluateDirectAdmission(policy, fullCaps)
	got := controls(unsat)
	for _, want := range []string{
		"inline_frame_dlp_unenforceable_in_direct_mode",
		"vpc_egress_pinning_unenforceable_in_direct_mode",
		"mid_session_revocation_unenforceable_in_direct_mode",
	} {
		if !got[want] {
			t.Fatalf("missing %q in %v", want, unsat)
		}
	}
	// Authoritative metering without server-side usage reports and
	// without ceiling-settlement acceptance also rejects.
	policy2 := realtime.PolicyRequirements{
		AllowDirectEphemeralBroker:   true,
		RequireAuthoritativeMetering: true,
	}
	unsat2 := realtime.EvaluateDirectAdmission(policy2, openAILikeCaps)
	if !controls(unsat2)["authoritative_metering_unavailable_in_direct_mode"] {
		t.Fatalf("metering unsatisfied = %v", unsat2)
	}
	// Accepting ceiling settlement satisfies that single control.
	policy2.AcceptCeilingSettlement = true
	for _, u := range realtime.EvaluateDirectAdmission(policy2, openAILikeCaps) {
		if u.Control == "authoritative_metering_unavailable_in_direct_mode" {
			t.Fatalf("ceiling acceptance should satisfy metering: %v", u)
		}
	}
}

func TestGateLockedControlsRejectOpenAILikeDirect(t *testing.T) {
	// AC-127-01: locked instructions/tools/model, single-use, and
	// hard cutoff requirements reject an adapter whose direct tokens
	// allow client session.update overrides.
	policy := realtime.PolicyRequirements{
		AllowDirectEphemeralBroker:    true,
		RequireLockedInstructions:     true,
		RequireLockedTools:            true,
		RequireLockedModel:            true,
		RequireSingleUseToken:         true,
		RequireHardSessionCutoff:      true,
		RequireMandatoryPreamble:      true,
	}
	unsat := realtime.EvaluateDirectAdmission(policy, openAILikeCaps)
	got := controls(unsat)
	for _, want := range []string{
		"instructions_not_lockable_in_direct_mode",
		"tools_not_lockable_in_direct_mode",
		"model_not_lockable_in_direct_mode",
		"single_use_handshake_unenforceable_in_direct_mode",
		"hard_session_cutoff_unenforceable_in_direct_mode",
	} {
		if !got[want] {
			t.Fatalf("missing %q in %v", want, unsat)
		}
	}
	// The fully-locking adapter passes the same policy.
	if unsat := realtime.EvaluateDirectAdmission(policy, fullCaps); len(unsat) != 0 {
		t.Fatalf("fullCaps should admit, got %v", unsat)
	}
}

func TestGateSigV4ProviderHasNoDirectAPI(t *testing.T) {
	caps := realtime.ProviderCapabilities{SupportsGovernedBidiProxy: true} // Bedrock-like
	policy := realtime.PolicyRequirements{AllowDirectEphemeralBroker: true}
	unsat := realtime.EvaluateDirectAdmission(policy, caps)
	if !controls(unsat)["provider_lacks_ephemeral_token_api"] {
		t.Fatalf("unsatisfied = %v", unsat)
	}
}

func TestGateGovernedAdmission(t *testing.T) {
	policy := realtime.PolicyRequirements{RequireRawAudioDLP: true}
	unsat := realtime.EvaluateGovernedAdmission(policy, fullCaps, false)
	if !controls(unsat)["raw_audio_dlp_without_stt_gate"] {
		t.Fatalf("unsatisfied = %v", unsat)
	}
	if unsat := realtime.EvaluateGovernedAdmission(policy, fullCaps, true); len(unsat) != 0 {
		t.Fatalf("STT gate should satisfy raw-audio DLP admission: %v", unsat)
	}
	proxyOnly := realtime.ProviderCapabilities{}
	unsat = realtime.EvaluateGovernedAdmission(realtime.PolicyRequirements{}, proxyOnly, true)
	if !controls(unsat)["governed_bidi_proxy_unsupported"] {
		t.Fatalf("unsatisfied = %v", unsat)
	}
}
