// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
)

// DOM-04 Part 2 dynamic routing (TP-IMP-0069): conditional
// attribute/header rules, sticky canary splits, shadow planning,
// ROUTING_STRATEGY plugin re-ranking, tiered capability warnings, and
// cross-dialect translation gating (FEAT-027/028/029/031). All decisions
// are pure functions of the ResolveRequest inside the shared
// Resolve/Explain kernel, so live Select and Explain cannot diverge
// (DEF-027/028).

// Canonical dynamic-routing validation errors (admin layer maps these
// to the FEAT-027/028/031 422 envelope codes, fail-closed).
var (
	ErrInvalidRoutingExpression = errors.New("invalid_routing_expression")
	ErrInvalidCanaryWeights     = errors.New("invalid_canary_weights")
	ErrShadowBudgetRequired     = errors.New("shadow_budget_required")
	ErrInvalidStrategyConfig    = errors.New("invalid_strategy_config")
	ErrCapabilityUnsupported    = errors.New("capability_unsupported")
)

// TranslationPolicy values (FEAT-031, CT-08 zero-silent-downgrade).
const (
	TranslationStrict          = "STRICT"
	TranslationStrictBijective = "STRICT_BIJECTIVE"
)

// ConditionalRouteRule restricts survivors to DeploymentIDs when the
// tanpopo.expr.v1 predicate When evaluates true over request attributes
// (estimated tokens, tags/headers, tools, stream; BR-027-01).
type ConditionalRouteRule struct {
	When          string   `json:"when"`
	DeploymentIDs []string `json:"deployment_ids"`
}

// CanaryRoutingConfig is a basis-point sticky split: requests whose
// deterministic bucket falls under WeightBPS prefer DeploymentIDs.
type CanaryRoutingConfig struct {
	WeightBPS     int      `json:"weight_bps"`
	DeploymentIDs []string `json:"deployment_ids"`
}

// ShadowRoutingConfig mirrors one request to DeploymentID under a
// positive micro-USD budget cap (BR-027-03, default-off).
type ShadowRoutingConfig struct {
	DeploymentID    string `json:"deployment_id"`
	BudgetCapMicros int64  `json:"budget_cap_micros"`
}

// RoutingPluginConfig binds a ROUTING_STRATEGY extension as a Step-6
// re-ranker with FAIL_OPEN_TO_CORE_SCORER semantics (FEAT-028).
type RoutingPluginConfig struct {
	ExtensionID      string `json:"extension_id"`
	FallbackStrategy string `json:"fallback_builtin_strategy,omitempty"`
	ConfigJSON       string `json:"strategy_config_json,omitempty"`
}

// DynamicRoutingConfig carries the DOM-04 Part 2 route configuration
// into the resolver kernel. Nil sections keep legacy Part 1 behavior.
type DynamicRoutingConfig struct {
	Conditional       []ConditionalRouteRule `json:"conditional,omitempty"`
	Canary            *CanaryRoutingConfig   `json:"canary,omitempty"`
	Shadow            *ShadowRoutingConfig   `json:"shadow,omitempty"`
	Plugin            *RoutingPluginConfig   `json:"routing_plugin,omitempty"`
	TranslationPolicy string                 `json:"translation_policy,omitempty"`
}

// ValidateDynamicRoutingConfig checks a dynamic routing configuration
// fail-closed. It is the single validation entry used at admin write
// time and defensively at resolve time.
func ValidateDynamicRoutingConfig(cfg *DynamicRoutingConfig) error {
	if cfg == nil {
		return nil
	}
	for i, rule := range cfg.Conditional {
		if strings.TrimSpace(rule.When) == "" {
			return fmt.Errorf("%w: conditional rule %d: when is required", ErrInvalidRoutingExpression, i)
		}
		if _, err := policyengine.CompileExpr(rule.When); err != nil {
			return fmt.Errorf("%w: conditional rule %d: %v", ErrInvalidRoutingExpression, i, err)
		}
		if len(rule.DeploymentIDs) == 0 {
			return fmt.Errorf("%w: conditional rule %d: deployment_ids is required", ErrInvalidRoutingExpression, i)
		}
	}
	if cfg.Canary != nil {
		if cfg.Canary.WeightBPS < 0 || cfg.Canary.WeightBPS > 10000 {
			return fmt.Errorf("%w: canary weight_bps must be between 0 and 10000", ErrInvalidCanaryWeights)
		}
		if cfg.Canary.WeightBPS > 0 && len(cfg.Canary.DeploymentIDs) == 0 {
			return fmt.Errorf("%w: canary deployment_ids is required when weight_bps > 0", ErrInvalidCanaryWeights)
		}
	}
	if cfg.Shadow != nil {
		if cfg.Shadow.BudgetCapMicros <= 0 {
			return fmt.Errorf("%w: shadow budget_cap_micros must be positive", ErrShadowBudgetRequired)
		}
		if strings.TrimSpace(cfg.Shadow.DeploymentID) == "" {
			return fmt.Errorf("%w: shadow deployment_id is required", ErrShadowBudgetRequired)
		}
	}
	if cfg.Plugin != nil {
		if strings.TrimSpace(cfg.Plugin.ExtensionID) == "" {
			return fmt.Errorf("%w: routing_plugin extension_id is required", ErrInvalidStrategyConfig)
		}
		if fb := strings.ToUpper(strings.TrimSpace(cfg.Plugin.FallbackStrategy)); fb != "" {
			switch fb {
			case snapshot.RouteStrategyPriorityFailover,
				snapshot.RouteStrategyWeightedRR,
				snapshot.RouteStrategyWeighted,
				snapshot.RouteStrategyLowestCost,
				snapshot.RouteStrategyLowestLatency,
				snapshot.RouteStrategyPrefixAffinity,
				snapshot.RouteStrategyHybridBurst:
			default:
				return fmt.Errorf("%w: unknown fallback_builtin_strategy %q", ErrInvalidStrategyConfig, cfg.Plugin.FallbackStrategy)
			}
		}
	}
	switch strings.ToUpper(strings.TrimSpace(cfg.TranslationPolicy)) {
	case "", TranslationStrict, TranslationStrictBijective:
	default:
		return fmt.Errorf("%w: unknown translation_policy %q", ErrInvalidStrategyConfig, cfg.TranslationPolicy)
	}
	return nil
}

// dynamicFromSnapshot converts the persisted DOM-04 Part 2 snapshot
// sections into the resolver-local dynamic config. Returns nil when no
// Part 2 section is configured (legacy behavior byte-stable).
func dynamicFromSnapshot(cfg snapshot.RoutingConfig) *DynamicRoutingConfig {
	if !cfg.HasDynamic() {
		return nil
	}
	out := &DynamicRoutingConfig{TranslationPolicy: cfg.TranslationPolicy}
	for _, rule := range cfg.Conditional {
		out.Conditional = append(out.Conditional, ConditionalRouteRule{
			When:          rule.When,
			DeploymentIDs: append([]string(nil), rule.DeploymentIDs...),
		})
	}
	if cfg.Canary != nil {
		out.Canary = &CanaryRoutingConfig{
			WeightBPS:     cfg.Canary.WeightBPS,
			DeploymentIDs: append([]string(nil), cfg.Canary.DeploymentIDs...),
		}
	}
	if cfg.Shadow != nil {
		shadow := *cfg.Shadow
		out.Shadow = &ShadowRoutingConfig{
			DeploymentID:    shadow.DeploymentID,
			BudgetCapMicros: shadow.BudgetCapMicros,
		}
	}
	if cfg.RoutingPlugin != nil {
		out.Plugin = &RoutingPluginConfig{
			ExtensionID:      cfg.RoutingPlugin.ExtensionID,
			FallbackStrategy: cfg.RoutingPlugin.FallbackStrategy,
			ConfigJSON:       cfg.RoutingPlugin.ConfigJSON,
		}
	}
	return out
}

// ShadowPlan is the resolver's pure shadow-mirroring decision for one
// request. Execution (duplicate upstream call + settlement) happens in
// the ingress layer; the plan itself never affects the primary path
// (AC-027-02: 0 ms primary impact).
type ShadowPlan struct {
	DeploymentID      string `json:"deployment_id"`
	State             string `json:"state"`
	ReasonCode        string `json:"reason_code"`
	BudgetCapMicros   int64  `json:"budget_cap_micros"`
	BudgetSpentMicros int64  `json:"budget_spent_micros"`
	// EstimatedCostMicros is the shadow candidate's estimated call cost
	// for this request shape, used for budget accounting at dispatch.
	EstimatedCostMicros int64 `json:"estimated_cost_micros,omitempty"`
	// RouteKey is the internal budget-latch key (org|env|route); never
	// serialized — ingress charges spend against it after dispatch.
	RouteKey string `json:"-"`
}

// Shadow plan states.
const (
	ShadowStatePlanned                = "PLANNED"
	ShadowStateSkippedMutating        = "SKIPPED_MUTATING_REQUEST"
	ShadowStatePausedBudgetExhausted  = "SHADOW_PAUSED_BUDGET_EXHAUSTED"
	ShadowStateSkippedNotCompliant    = "SKIPPED_NOT_COMPLIANT"
	ShadowStateSkippedDisabled        = "SKIPPED_DISABLED"
	ShadowReasonSkippedMutating       = "shadow_skipped_mutating_request"
	ShadowReasonPausedBudgetExhausted = "SHADOW_PAUSED_BUDGET_EXHAUSTED"
)

// CapabilityWarning is a tier-partitioned primary-vs-fallback gap
// (DEF-050): capabilities the Tier-1 primary supports that a Tier-k
// fallback does not. Warnings are surfaced, never silent (CT-08).
type CapabilityWarning struct {
	DeploymentID        string   `json:"deployment_id"`
	Tier                string   `json:"tier"`
	MissingCapabilities []string `json:"missing_capabilities"`
}

const (
	CapabilityTierPrimary  = "PRIMARY"
	CapabilityTierFallback = "FALLBACK"
)

// canonicalCapabilityNames is the warning universe: every declared
// profile capability plus caller-required capabilities.
var canonicalCapabilityNames = []string{
	"streaming", "tool_calling", "parallel_tool_calls",
	"strict_json_schema", "json_object", "vision", "audio_input",
	"document_input", "reasoning", "prompt_caching", "embeddings", "rerank",
}

func buildCapabilityWarnings(ordered []rawCandidate, requiredCaps []string) []CapabilityWarning {
	if len(ordered) < 2 {
		return nil
	}
	universe := append([]string(nil), canonicalCapabilityNames...)
	for _, c := range requiredCaps {
		found := false
		for _, u := range universe {
			if u == c {
				found = true
				break
			}
		}
		if !found {
			universe = append(universe, c)
		}
	}
	primary := ordered[0].target
	var out []CapabilityWarning
	for _, item := range ordered[1:] {
		var missing []string
		for _, capName := range universe {
			if snapshot.DeploymentSupportsCapability(primary, false, capName) &&
				!snapshot.DeploymentSupportsCapability(item.target, false, capName) {
				missing = append(missing, capName)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			out = append(out, CapabilityWarning{
				DeploymentID:        item.deploymentID,
				Tier:                CapabilityTierFallback,
				MissingCapabilities: missing,
			})
		}
	}
	return out
}

// canaryBucketBPS is the deterministic sticky bucket in [0,10000) over
// org/project/route/request identity. Pure function: identical in
// Explain and Live, no Resolver state.
func canaryBucketBPS(orgID, projectID, routeSlug, requestID string) int {
	h := fnv.New64a()
	_, _ = h.Write([]byte(orgID + "|" + projectID + "|" + routeSlug + "|" + requestID))
	return int(h.Sum64() % 10000)
}

// applyCanaryPartition stably partitions ordered so canary deployments
// lead iff the sticky bucket falls under the configured weight.
func applyCanaryPartition(ordered []rawCandidate, cfg *CanaryRoutingConfig, bucketBPS int) ([]rawCandidate, bool) {
	if cfg == nil || cfg.WeightBPS <= 0 || len(cfg.DeploymentIDs) == 0 || len(ordered) == 0 {
		return ordered, false
	}
	member := make(map[string]struct{}, len(cfg.DeploymentIDs))
	for _, id := range cfg.DeploymentIDs {
		member[id] = struct{}{}
	}
	canaryFirst := bucketBPS < cfg.WeightBPS
	if canaryFirst {
		out := make([]rawCandidate, 0, len(ordered))
		for _, item := range ordered {
			if _, ok := member[item.deploymentID]; ok {
				out = append(out, item)
			}
		}
		for _, item := range ordered {
			if _, not := member[item.deploymentID]; !not {
				out = append(out, item)
			}
		}
		return out, true
	}
	return ordered, false
}

// conditionalContext builds the tanpopo.expr.v1 evaluation context for
// RouteRule.When predicates from request attributes only (BR-027-01:
// post-Steps 1..5, Turing-incomplete, 0 regex).
func conditionalContext(req ResolveRequest, routeSlug, reqRegion string, estIn, estOut int64) *policyengine.EvalContext {
	return &policyengine.EvalContext{
		Request: policyengine.RequestAttrs{
			Plane:                "data",
			LogicalModel:         routeSlug,
			EstimatedInputTokens: estIn,
			MaxOutputTokens:      estOut,
			Stream:               req.Stream,
			HasTools:             req.HasTools,
			Stateful:             req.Stateful,
			DataResidency:        reqRegion,
			Tags:                 req.RequestTags,
		},
	}
}

// applyConditionalRules evaluates rules in order; the first match
// restricts survivors to its deployment set (intersected with the
// already-pruned survivors, so a rule can never resurrect a pruned or
// cross-region target). A compile/eval failure fails closed.
func applyConditionalRules(
	survivors []rawCandidate,
	rules []ConditionalRouteRule,
	ctx *policyengine.EvalContext,
) (restricted []rawCandidate, matchedIndex int, excluded []rawCandidate, err error) {
	matchedIndex = -1
	for i, rule := range rules {
		prog, cerr := policyengine.CompileExpr(rule.When)
		if cerr != nil {
			return survivors, -1, nil, fmt.Errorf("%w: rule %d: %v", ErrInvalidRoutingExpression, i, cerr)
		}
		v, bad := prog.EvalE(ctx)
		if bad {
			return survivors, -1, nil, fmt.Errorf("%w: rule %d: evaluation exceeded safety bounds", ErrInvalidRoutingExpression, i)
		}
		if !v {
			continue
		}
		allowed := make(map[string]struct{}, len(rule.DeploymentIDs))
		for _, id := range rule.DeploymentIDs {
			allowed[id] = struct{}{}
		}
		for _, item := range survivors {
			if _, ok := allowed[item.deploymentID]; ok {
				restricted = append(restricted, item)
			} else {
				excluded = append(excluded, item)
			}
		}
		return restricted, i, excluded, nil
	}
	return survivors, -1, nil, nil
}

// routingPluginTimeout bounds Step-6 plugin execution (BR-028-02 <= 1 ms).
const routingPluginTimeout = time.Millisecond

// applyRoutingPlugin re-ranks ordered via the ROUTING_STRATEGY scorer
// with FAIL_OPEN_TO_CORE_SCORER: timeout, fault, unwired scorer, or an
// output naming any unapproved candidate silently (for selection
// purposes; the fallback reason is recorded) keeps the built-in order.
// Returns (reordered, fallbackReason).
func (r *Resolver) applyRoutingPlugin(
	req ResolveRequest,
	cfg *RoutingPluginConfig,
	scorer port.RoutingStrategyScorer,
	ordered []rawCandidate,
	affinityDigest string,
) ([]rawCandidate, string) {
	if cfg == nil || len(ordered) == 0 {
		return ordered, ""
	}
	if scorer == nil {
		return ordered, "plugin_unwired"
	}
	ctx := req.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, routingPluginTimeout)
	defer cancel()

	in := port.ScoreCandidatesInput{
		RequestID:            req.RequestID,
		StrategyConfigJSON:   cfg.ConfigJSON,
		EstimatedInputTokens: max(int64(0), req.EstimatedInputTokens),
		MaxOutputTokens:      max(int64(0), req.MaxOutputTokens),
		RequestTags:          req.RequestTags,
	}
	var affHash uint64
	if affinityDigest != "" {
		h := fnv.New64a()
		_, _ = h.Write([]byte(affinityDigest))
		affHash = h.Sum64()
	}
	for _, item := range ordered {
		ttftMs, tpotMs, _, _ := r.timingFor(item.deploymentID, 5000)
		dep := item.target.Deployment
		in.GovernanceApprovedCandidates = append(in.GovernanceApprovedCandidates, port.CandidateDeploymentTelemetry{
			DeploymentID:             item.deploymentID,
			ConnectionID:             dep.ConnectionID,
			LogicalModel:             dep.CanonicalModelSlug,
			DataRegion:               dep.DataRegion,
			EWMATTFTMs:               int64(ttftMs),
			EWMATPOTMs:               int64(tpotMs),
			InflightStreams:          uint32(max(int64(0), r.InflightCount(item.deploymentID))),
			EstimatedCallCostPicoStr: fmt.Sprintf("%d", item.estCostNano*1000),
			PrefixAffinityHash:       affHash,
		})
	}
	if err := in.Validate(); err != nil {
		return ordered, "invalid_plugin_input"
	}
	out, err := scorer.ScoreCandidates(ctx, in)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return ordered, "fuel_deadline_exceeded"
		}
		return ordered, "plugin_fault"
	}
	// A scorer that ignores ctx and returns after the deadline still
	// exceeded its <=1 ms fuel cap: fail open deterministically
	// instead of honoring a late ranking (AC-028-03).
	if ctx.Err() != nil {
		return ordered, "fuel_deadline_exceeded"
	}
	if err := out.ValidateAgainst(in); err != nil {
		return ordered, "unapproved_candidate_rejected"
	}
	score := make(map[string]int64, len(out.RankedCandidates))
	for _, sc := range out.RankedCandidates {
		score[sc.DeploymentID] = sc.ScoreMillipoints
	}
	ranked := append([]rawCandidate(nil), ordered...)
	sort.SliceStable(ranked, func(i, j int) bool {
		si, iok := score[ranked[i].deploymentID]
		sj, jok := score[ranked[j].deploymentID]
		switch {
		case iok && jok:
			return si > sj
		case iok:
			return true
		case jok:
			return false
		default:
			return false
		}
	})
	return ranked, ""
}

// planShadow computes the pure shadow decision for one request. The
// shadow deployment must have survived Steps 1..5 (so residency and
// capability fences already hold; AC-027-03 out-of-region blocked),
// the request must be non-mutating/non-stateful (AC-027-04), and the
// route budget latch must not be exhausted (AC-027-02).
func (r *Resolver) planShadow(req ResolveRequest, cfg *ShadowRoutingConfig, survivorIDs map[string]struct{}, routeKey string) *ShadowPlan {
	if cfg == nil {
		return nil
	}
	plan := &ShadowPlan{
		DeploymentID:    cfg.DeploymentID,
		BudgetCapMicros: cfg.BudgetCapMicros,
		RouteKey:        routeKey,
	}
	plan.BudgetSpentMicros = r.shadowSpentMicros(routeKey)
	switch {
	case req.Mutating || req.Stateful:
		plan.State = ShadowStateSkippedMutating
		plan.ReasonCode = ShadowReasonSkippedMutating
	case plan.BudgetCapMicros <= 0:
		// Unbudgeted shadow config is rejected at write time (422
		// shadow_budget_required); at resolve time fail closed.
		plan.State = ShadowStateSkippedDisabled
		plan.ReasonCode = "shadow_budget_required"
	case plan.BudgetSpentMicros >= plan.BudgetCapMicros:
		plan.State = ShadowStatePausedBudgetExhausted
		plan.ReasonCode = ShadowReasonPausedBudgetExhausted
	default:
		if _, ok := survivorIDs[cfg.DeploymentID]; !ok {
			plan.State = ShadowStateSkippedNotCompliant
			plan.ReasonCode = "SHADOW_DEPLOYMENT_NOT_COMPLIANT"
			return plan
		}
		plan.State = ShadowStatePlanned
		plan.ReasonCode = "shadow_planned"
	}
	return plan
}

// RecordShadowSpend charges settled shadow spend (micro-USD) against a
// route budget. Live-path only: the ingress records after a shadow
// dispatch settles. Monotonic: negative deltas are ignored so a buggy
// caller cannot resurrect an exhausted budget.
func (r *Resolver) RecordShadowSpend(routeKey string, spentMicros int64) {
	if r == nil || spentMicros <= 0 {
		return
	}
	r.shadowMu.Lock()
	defer r.shadowMu.Unlock()
	if r.shadowSpent == nil {
		r.shadowSpent = make(map[string]int64)
	}
	r.shadowSpent[routeKey] += spentMicros
}

func (r *Resolver) shadowSpentMicros(routeKey string) int64 {
	if r == nil {
		return 0
	}
	r.shadowMu.Lock()
	defer r.shadowMu.Unlock()
	return r.shadowSpent[routeKey]
}

// ShadowRouteKey derives the budget-latch key used by evaluate.
func ShadowRouteKey(orgID, envID, routeSlug string) string {
	return orgID + "|" + envID + "|" + routeSlug
}
