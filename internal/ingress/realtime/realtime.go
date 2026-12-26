// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package realtime implements the capability-gated realtime
// bidirectional voice/audio gateway (TP-IMP-0082, FEAT-127, DOM-21,
// LC-08, ADR-CAND-08/22/23, DEC-CAND-02/07).
//
// Two wire modes share one session lifecycle:
//
//   - DIRECT_EPHEMERAL_BROKER: Tanpopo mints a constrained ephemeral
//     provider token (POST /v1/realtime/sessions, rts_* handle) and the
//     client connects straight to the provider. Direct brokering is
//     permitted only when the deterministic RealtimeCapabilityMatrix
//     gate proves the provider adapter can enforce every policy-
//     mandated control in direct mode; otherwise admission fails
//     closed pre-egress with 422
//     realtime_direct_mode_capability_mismatch (BRULE-008).
//   - GOVERNED_BIDI_PROXY: the client opens WSS /v1/realtime through
//     Tanpopo, which dials the upstream leg via injected SSRF-guarded
//     transport, inspects control/text frames in-boundary before a
//     single byte forwards, meters audio millis, renews SESSION_ESCROW
//     in rolling 30s tranches, and severs instantly on revocation.
//
// Handshake TTL vs session horizon are strictly separated (LC-08):
// connect_token_expires_at_ms (10..60s) bounds only the initial
// CONNECT_TOKEN_ISSUED handshake and never terminates an established
// session; max_session_end_ms bounds the session itself. Elapsed
// handshake time without verified non-redemption never auto-releases
// SESSION_ESCROW — a redeemed token with unknown usage books
// conservative SETTLED_UNRECONCILED exposure, never zero (BRULE-018,
// AC-127-04). Rolling pod drains emit tanpopo.session.draining with a
// single-use HMAC resume_ticket for >drain-timeout sessions.
package realtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// Scope is the authenticated tenant context for one request.
type Scope struct {
	OrgID        string
	ProjectID    string
	EnvID        string
	VirtualKeyID string
	PrincipalID  string
}

// Authenticator mirrors the files/batch broker auth port.
type Authenticator interface {
	Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)

func (f AuthenticatorFunc) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool) {
	return f(w, r, routePath)
}

var (
	ErrInvalidInput = errors.New("realtime: invalid input")
	ErrNotFound     = errors.New("realtime: session not found")
	// ErrActiveSessionNotUnredeemed is the canonical LC-08 forbidden
	// transition error (409): handshake token expiry never retroactively
	// marks an established session unredeemed.
	ErrActiveSessionNotUnredeemed = errors.New("409 active_session_not_unredeemed")
	ErrConnectTokenExpired        = errors.New("realtime: connect token expired before redemption")
	ErrConnectTokenMismatch       = errors.New("realtime: connect token does not match this session")
	ErrInvalidTransition          = errors.New("realtime: invalid state transition")
	ErrLedgerUnresolved           = errors.New("realtime: no active budget ledger in scope")
	ErrEscrowBudgetExceeded       = errors.New("realtime: session escrow exceeds budget headroom")
	ErrConnectionUnresolved       = errors.New("realtime: provider connection unresolved")
	ErrCapabilitiesUnresolved     = errors.New("realtime: provider realtime capabilities unresolved")
	ErrPolicyUnresolved           = errors.New("realtime: realtime policy unresolved")
	ErrRateCardUnresolved         = errors.New("realtime: rate card version unresolved")
	// ErrNonRedemptionProofRequired keeps SESSION_ESCROW conservative:
	// without verified non-redemption the escrow is retained untouched.
	ErrNonRedemptionProofRequired = errors.New("realtime: verified non-redemption proof required before escrow release")
	// ErrRawAudioDLPUnsupported fails governed admission closed when a
	// route mandates content-level redaction of raw audio that cannot
	// be verified pre-egress without an in-boundary STT gate
	// (ADR-CAND-23 §4.2).
	ErrRawAudioDLPUnsupported = errors.New("422 binary_audio_pre_egress_inspection_unsupported")
	// ErrUpstreamUnwired fails the governed dial closed when no
	// upstream transport is injected (never direct-dials defaults).
	ErrUpstreamUnwired = errors.New("realtime: upstream transport not wired")
	// ErrDirectBrokerUnwired fails direct minting closed when no
	// ephemeral-token broker is injected for the resolved connection.
	ErrDirectBrokerUnwired = errors.New("realtime: direct ephemeral token broker not wired")
)

// CapabilityMismatchError is the canonical 422
// realtime_direct_mode_capability_mismatch denial carrying the exact
// list of unsatisfied policy controls (ADR-CAND-23 §4.1).
type CapabilityMismatchError struct {
	Unsatisfied []UnsatisfiedControl
}

func (e *CapabilityMismatchError) Error() string {
	return fmt.Sprintf("422 realtime_direct_mode_capability_mismatch: %d unsatisfied control(s)", len(e.Unsatisfied))
}

// Is matches ErrDirectModeCapabilityMismatch for errors.Is checks.
func (e *CapabilityMismatchError) Is(target error) bool {
	return target == ErrDirectModeCapabilityMismatch
}

var ErrDirectModeCapabilityMismatch = errors.New("422 realtime_direct_mode_capability_mismatch")

// Modes (realtime_sessions.mode CHECK).
const (
	ModeDirect   = "DIRECT_EPHEMERAL_BROKER"
	ModeGoverned = "GOVERNED_BIDI_PROXY"
)

// LC-08 states (realtime_sessions.state CHECK).
const (
	StateConnectTokenIssued       = "CONNECT_TOKEN_ISSUED"
	StateActiveStreaming          = "ACTIVE_STREAMING_OR_RENDERING"
	StateClosingSettling          = "CLOSING_SETTLING"
	StateCompleted                = "COMPLETED"
	StateTerminatedPolicy         = "TERMINATED_POLICY"
	StateFailed                   = "FAILED"
	StateConnectTokenExpiredUnred = "CONNECT_TOKEN_EXPIRED_UNREDEEMED"
)

// Settlement accuracies (realtime_sessions.settlement_accuracy CHECK).
const (
	AccuracyProjected    = "PROJECTED"
	AccuracyActual       = "ACTUAL"
	AccuracyEstimated    = "ESTIMATED"
	AccuracyUnreconciled = "UNRECONCILED"
)

const (
	// Connect-token TTL bounds: 10..60s (DDL CHECK also caps at +60s).
	MinConnectTokenTTLMs     = 10_000
	MaxConnectTokenTTLMs     = 60_000
	DefaultConnectTokenTTLMs = MaxConnectTokenTTLMs
	// MaxSessionDurationMs hard ceiling offered at admission (24h);
	// provider hard caps and policy cutoffs tighten it per session.
	MaxSessionDurationCapMs = 24 * 60 * 60 * 1000
	// TrancheRenewalMs is the rolling SESSION_ESCROW renewal interval
	// for governed sessions (AC-127-02).
	TrancheRenewalMs = 30_000
	// DrainHandoffLeadMs is the lead time before drain deadline at
	// which tanpopo.session.draining is emitted (ADR-CAND-23 §4.3).
	DrainHandoffLeadMs = 15_000
	// MaxFramePayloadBytes bounds one WS frame in the governed pump
	// (64 KiB pooled ring buffers, ADR-CAND-23 §4.2).
	MaxFramePayloadBytes = 64 * 1024
)

// SessionRecord mirrors one realtime_sessions row.
type SessionRecord struct {
	ID                      string
	OrgID                   string
	ProjectID               string
	VirtualKeyID            string
	Mode                    string
	ConnectionID            string
	EscrowID                string
	ConnectTokenExpiresAtMs int64
	MaxSessionEndMs         int64
	AudioInputMillis        int64
	AudioOutputMillis       int64
	SettledPicos            fixedpoint.Uint128Pico
	SettlementAccuracy      string
	State                   string
	CreatedAtMs             int64
	ClosedAtMs              int64
	HasClosedAt             bool
	// Model is create-time only (no DDL column; reloads leave it empty).
	Model string
}

// Pricer freezes session pricing: the initial SESSION_ESCROW hold and
// the rolling 30s tranche size for a model/mode pair.
type Pricer interface {
	EstimateSession(ctx context.Context, scope Scope, model, mode string, maxDurationMs int64) (connectionID string, initialPicos, tranchePicos fixedpoint.Uint128Pico, err error)
	// SessionCost prices metered audio millis at settlement; the bool
	// reports any fallback-tier pricing (booked ESTIMATED).
	SessionCost(ctx context.Context, scope Scope, model string, audioInputMs, audioOutputMs int64) (fixedpoint.Uint128Pico, bool, error)
}

// CapabilityResolver returns the host-verified realtime capabilities
// of the adapter behind a connection (never client assertions).
type CapabilityResolver interface {
	Capabilities(ctx context.Context, scope Scope, connectionID string) (ProviderCapabilities, error)
}

// PolicyResolver returns the org/project/route realtime requirements
// governing direct-broker admission and governed-proxy inspection.
type PolicyResolver interface {
	Policy(ctx context.Context, scope Scope, connectionID, model string) (PolicyRequirements, error)
}

// DirectTokenBroker mints a constrained ephemeral provider token for
// an admitted DIRECT_EPHEMERAL_BROKER session. Nil on the Service
// fails direct minting closed (ErrDirectBrokerUnwired).
type DirectTokenBroker interface {
	MintDirectToken(ctx context.Context, scope Scope, sess *SessionRecord) (clientSecret string, expiresAtSec int64, err error)
}
