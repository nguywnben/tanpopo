// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Category #3 (ROUTING_STRATEGY, FEAT-028): a sandboxed pure-function
// re-ranker over candidates already pruned by Host Resolver Steps 1..5.
// Contracts mirror proto/tanpopo/extension/v1/runtime.proto 1:1. The
// plugin receives telemetry only: 0 sockets, 0 secrets, 0 prompt bytes,
// and it can never widen residency, capability, or ABAC pruning
// (BRULE-013/029). Host execution is FAIL_OPEN_TO_CORE_SCORER under a
// <= 1 ms fuel/deadline cap (BR-028-02).

// ErrRoutingStrategyFault indicates a routing-strategy guest fault,
// timeout, or malformed output; the Host falls back to the built-in
// scorer (FAIL_OPEN_TO_CORE_SCORER).
var ErrRoutingStrategyFault = errors.New("extension: routing strategy fault")

// CandidateDeploymentTelemetry is the governance-approved candidate view
// handed to a ROUTING_STRATEGY guest. Telemetry-only by construction:
// no credentials, endpoints, headers, or prompt content.
type CandidateDeploymentTelemetry struct {
	DeploymentID             string `json:"deployment_id"`
	ConnectionID             string `json:"connection_id"`
	LogicalModel             string `json:"logical_model"`
	DataRegion               string `json:"data_region"`
	EWMATTFTMs               int64  `json:"ewma_ttft_ms"`
	EWMATPOTMs               int64  `json:"ewma_tpot_ms"`
	InflightStreams          uint32 `json:"inflight_streams"`
	EstimatedCallCostPicoStr string `json:"estimated_call_cost_pico_str"`
	PrefixAffinityHash       uint64 `json:"prefix_affinity_hash"`
}

// ScoreCandidatesInput is one routing-strategy scoring request. Every
// candidate in GovernanceApprovedCandidates has already survived Host
// Steps 1..5 (ownership, health, residency, capability, monotonic ABAC).
type ScoreCandidatesInput struct {
	RequestID                    string                         `json:"request_id"`
	StrategyConfigJSON           string                         `json:"strategy_config_json"`
	EstimatedInputTokens         int64                          `json:"estimated_input_tokens"`
	MaxOutputTokens              int64                          `json:"max_output_tokens"`
	RequestTags                  map[string]string              `json:"request_tags,omitempty"`
	GovernanceApprovedCandidates []CandidateDeploymentTelemetry `json:"governance_approved_candidates"`
}

// ScoredCandidate is one plugin-ranked candidate. ScoreMillipoints is a
// deterministic integer score; higher wins. 0 floats (proto contract).
type ScoredCandidate struct {
	DeploymentID     string `json:"deployment_id"`
	ScoreMillipoints int64  `json:"score_millipoints"`
	RationaleCode    string `json:"rationale_code,omitempty"`
}

// ScoreCandidatesOutput is the plugin ranking. It may rank a subset of
// the approved candidates; unranked candidates keep Host order after.
type ScoreCandidatesOutput struct {
	RankedCandidates []ScoredCandidate `json:"ranked_candidates"`
}

// RoutingStrategyScorer is the Host-side seam for a ROUTING_STRATEGY
// extension (Tier-2 Wasm guest binding lives behind this interface).
// Implementations must be pure functions of the input: identical input
// yields identical output in Explain and Live paths (AC-028-01).
type RoutingStrategyScorer interface {
	ScoreCandidates(ctx context.Context, in ScoreCandidatesInput) (ScoreCandidatesOutput, error)
}

// Validate checks structural invariants of a scoring input before it
// reaches a guest: non-empty unique candidate IDs, non-negative token
// estimates, and control-character-free tags.
func (in ScoreCandidatesInput) Validate() error {
	if len(in.GovernanceApprovedCandidates) == 0 {
		return fmt.Errorf("%w: governance_approved_candidates is required", ErrInvalidSpec)
	}
	if in.EstimatedInputTokens < 0 || in.MaxOutputTokens < 0 {
		return fmt.Errorf("%w: token estimates cannot be negative", ErrInvalidSpec)
	}
	seen := make(map[string]struct{}, len(in.GovernanceApprovedCandidates))
	for _, c := range in.GovernanceApprovedCandidates {
		if strings.TrimSpace(c.DeploymentID) == "" {
			return fmt.Errorf("%w: candidate deployment_id is required", ErrInvalidSpec)
		}
		if _, dup := seen[c.DeploymentID]; dup {
			return fmt.Errorf("%w: duplicate candidate deployment_id %q", ErrInvalidSpec, c.DeploymentID)
		}
		seen[c.DeploymentID] = struct{}{}
	}
	for k, v := range in.RequestTags {
		if strings.ContainsAny(k, "\r\n\x00") || strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("%w: request_tags contain control characters", ErrInvalidSpec)
		}
	}
	return nil
}

// ApprovedDeploymentIDs returns the governance-approved ID set of an input.
func (in ScoreCandidatesInput) ApprovedDeploymentIDs() map[string]struct{} {
	out := make(map[string]struct{}, len(in.GovernanceApprovedCandidates))
	for _, c := range in.GovernanceApprovedCandidates {
		out[c.DeploymentID] = struct{}{}
	}
	return out
}

// ValidateAgainst reports whether every ranked deployment was
// governance-approved. A plugin returning a pruned or unknown target is
// rejected wholesale (AC-028-02): the Host must never honor it.
func (out ScoreCandidatesOutput) ValidateAgainst(in ScoreCandidatesInput) error {
	approved := in.ApprovedDeploymentIDs()
	seen := make(map[string]struct{}, len(out.RankedCandidates))
	for _, sc := range out.RankedCandidates {
		if _, ok := approved[sc.DeploymentID]; !ok {
			return fmt.Errorf("%w: unapproved candidate deployment_id %q", ErrRoutingStrategyFault, sc.DeploymentID)
		}
		if _, dup := seen[sc.DeploymentID]; dup {
			return fmt.Errorf("%w: duplicate ranked deployment_id %q", ErrRoutingStrategyFault, sc.DeploymentID)
		}
		seen[sc.DeploymentID] = struct{}{}
	}
	return nil
}
