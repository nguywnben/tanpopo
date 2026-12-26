// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

// ProviderCapabilities is the host-verified realtime capability
// descriptor of a provider adapter (ADR-CAND-23 §4.1). It is declared
// by the adapter manifest and verified host-side; client assertions
// are never trusted.
type ProviderCapabilities struct {
	// SupportsDirectEphemeralToken: the provider exposes a client
	// ephemeral-token API (false for AWS Bedrock Nova Sonic and any
	// SigV4/static-key provider).
	SupportsDirectEphemeralToken bool
	// DirectLocksSingleUse: direct handshake tokens are server-side
	// single-use (uses == 1).
	DirectLocksSingleUse bool
	// DirectLocksModel / DirectLocksInstructions / DirectLocksTools:
	// direct tokens cryptographically lock model, system
	// instructions, and tool definitions server-side so a client
	// session.update cannot mutate them post-connect.
	DirectLocksModel        bool
	DirectLocksInstructions bool
	DirectLocksTools        bool
	// DirectEnforcesSessionCutoff: the provider enforces a hard
	// session-duration cutoff server-side (expire_time).
	DirectEnforcesSessionCutoff bool
	// DirectReportsServerSideUsage: authoritative post-session usage
	// is retrievable by the gateway for direct sessions.
	DirectReportsServerSideUsage bool
	// SupportsGovernedBidiProxy: Tanpopo can proxy this provider's
	// realtime transport (WS JSON or AWS EventStream).
	SupportsGovernedBidiProxy bool
}

// PolicyRequirements is the org/project/route realtime policy that
// direct admission must satisfy and governed proxying must enforce.
type PolicyRequirements struct {
	// AllowDirectEphemeralBroker explicitly enables direct brokering
	// for the route (default false -> GOVERNED_BIDI_PROXY).
	AllowDirectEphemeralBroker bool
	// RequireInlineFrameDLP mandates BRULE-026 frame inspection —
	// impossible in direct mode.
	RequireInlineFrameDLP bool
	// RequireVPCEgressPinning mandates VPC CIDR-pinned egress —
	// impossible in direct mode.
	RequireVPCEgressPinning bool
	// RequireMidSessionRevocation mandates <5s mid-call revocation /
	// kill-switch — impossible in direct mode.
	RequireMidSessionRevocation bool
	// RequireAuthoritativeMetering mandates synchronous/authoritative
	// frame metering; satisfiable in direct mode only when the
	// provider reports server-side usage or the policy explicitly
	// accepts conservative SESSION_ESCROW ceiling settlement.
	RequireAuthoritativeMetering bool
	AcceptCeilingSettlement      bool
	// Locked model/instructions/tools requirements.
	RequireLockedModel        bool
	RequireLockedInstructions bool
	RequireLockedTools        bool
	// RequireMandatoryPreamble mandates a locked system preamble
	// (unless the provider locks instructions in direct mode).
	RequireMandatoryPreamble bool
	// RequireSingleUseToken mandates single-use handshake tokens.
	RequireSingleUseToken bool
	// RequireHardSessionCutoff mandates a server-enforced hard
	// cutoff; HardCutoffMs tightens it (0 = provider ceiling only).
	RequireHardSessionCutoff bool
	HardCutoffMs             int64
	// RequireRawAudioDLP mandates content-level redaction of raw
	// audio pre-egress; governed admission fails closed without an
	// in-boundary STT gate. (Direct mode already fails on
	// RequireInlineFrameDLP.)
	RequireRawAudioDLP bool
}

// UnsatisfiedControl names one policy control the candidate mode
// cannot enforce, with the reason it fails.
type UnsatisfiedControl struct {
	Control string `json:"control"`
	Reason  string `json:"reason"`
}

// EvaluateDirectAdmission is the deterministic RealtimeCapabilityMatrix
// gate (BRULE-008, AC-127-01/03): DIRECT_EPHEMERAL_BROKER is permitted
// if and only if the returned list is empty. Evaluation order is
// fixed so denial responses are byte-stable.
func EvaluateDirectAdmission(policy PolicyRequirements, caps ProviderCapabilities) []UnsatisfiedControl {
	var out []UnsatisfiedControl
	add := func(control, reason string) {
		out = append(out, UnsatisfiedControl{Control: control, Reason: reason})
	}
	if !policy.AllowDirectEphemeralBroker {
		add("allow_direct_ephemeral_broker_disabled", "route policy does not explicitly enable DIRECT_EPHEMERAL_BROKER; GOVERNED_BIDI_PROXY is the default")
	}
	if !caps.SupportsDirectEphemeralToken {
		add("provider_lacks_ephemeral_token_api", "provider adapter exposes no constrained client ephemeral-token API (SigV4/static-key providers are proxy-only)")
	}
	if policy.RequireInlineFrameDLP {
		add("inline_frame_dlp_unenforceable_in_direct_mode", "policy requires inline BRULE-026 frame DLP, which direct brokering cannot enforce")
	}
	if policy.RequireVPCEgressPinning {
		add("vpc_egress_pinning_unenforceable_in_direct_mode", "policy requires VPC CIDR egress pinning, which direct client connections bypass")
	}
	if policy.RequireMidSessionRevocation {
		add("mid_session_revocation_unenforceable_in_direct_mode", "policy requires <5s mid-session revocation/kill-switch, unavailable once the client connects directly")
	}
	if policy.RequireAuthoritativeMetering && !caps.DirectReportsServerSideUsage && !policy.AcceptCeilingSettlement {
		add("authoritative_metering_unavailable_in_direct_mode", "provider does not report authoritative direct-session usage and policy does not accept conservative SESSION_ESCROW ceiling settlement")
	}
	if policy.RequireLockedModel && !caps.DirectLocksModel {
		add("model_not_lockable_in_direct_mode", "provider direct tokens do not lock the model server-side")
	}
	if (policy.RequireLockedInstructions || policy.RequireMandatoryPreamble) && !caps.DirectLocksInstructions {
		add("instructions_not_lockable_in_direct_mode", "provider direct tokens permit client session.update instruction overrides")
	}
	if policy.RequireLockedTools && !caps.DirectLocksTools {
		add("tools_not_lockable_in_direct_mode", "provider direct tokens do not lock tool definitions server-side")
	}
	if policy.RequireSingleUseToken && !caps.DirectLocksSingleUse {
		add("single_use_handshake_unenforceable_in_direct_mode", "provider direct tokens are multi-use until expiry")
	}
	if policy.RequireHardSessionCutoff && !caps.DirectEnforcesSessionCutoff {
		add("hard_session_cutoff_unenforceable_in_direct_mode", "provider direct mode does not enforce a server-side hard session cutoff")
	}
	return out
}

// EvaluateGovernedAdmission fails governed proxying closed when the
// adapter cannot be proxied, or when raw-audio DLP is mandated
// without an in-boundary STT gate (ADR-CAND-23 §4.2).
func EvaluateGovernedAdmission(policy PolicyRequirements, caps ProviderCapabilities, sttGateAvailable bool) []UnsatisfiedControl {
	var out []UnsatisfiedControl
	if !caps.SupportsGovernedBidiProxy {
		out = append(out, UnsatisfiedControl{
			Control: "governed_bidi_proxy_unsupported",
			Reason:  "provider adapter does not support governed bidirectional proxying",
		})
	}
	if policy.RequireRawAudioDLP && !sttGateAvailable {
		out = append(out, UnsatisfiedControl{
			Control: "raw_audio_dlp_without_stt_gate",
			Reason:  "raw audio content-level DLP is mandated but no in-boundary STT gate is available; refusing to forward uninspectable audio bytes",
		})
	}
	return out
}
