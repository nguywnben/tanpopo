// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	ingresscache "github.com/nguywnben/tanpopo/internal/ingress/cache"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// DOM-04 Part 1 route configuration DTOs (TP-IMP-0068, FEAT-025/026/030).
// Persisted as route_policies.routing_config_json; validated fail-closed
// with the canonical DOM-04 error codes.

type affinityConfigDTO struct {
	MaxLoadFactor *float64 `json:"max_load_factor,omitempty"`
	VirtualNodes  *int     `json:"virtual_nodes,omitempty"`
}

type scoringWeightsDTO struct {
	TTFTWeightBPS           *int `json:"ttft_weight_bps,omitempty"`
	TPOTWeightBPS           *int `json:"tpot_weight_bps,omitempty"`
	CostWeightBPS           *int `json:"cost_weight_bps,omitempty"`
	MinExplorationWeightPct *int `json:"min_exploration_weight_pct,omitempty"`
	EWMAAlphaBPS            *int `json:"ewma_alpha_bps,omitempty"`
}

type sloTargetsDTO struct {
	TTFTMs *int64 `json:"ttft_ms,omitempty"`
	TPOTMs *int64 `json:"tpot_ms,omitempty"`
}

// hedgingPolicyDTO is the FEAT-035 route hedging_policy surface
// (TP-IMP-0070). Absent means hedging disabled (fail-closed default).
type hedgingPolicyDTO struct {
	Enabled         bool   `json:"enabled"`
	HedgeAfterMs    *int64 `json:"hedge_after_ms,omitempty"`
	MaxHedgeRatePct *int64 `json:"max_hedge_rate_pct,omitempty"`
}

// hedgingDTOFromConfig projects a persisted hedging_policy section;
// nil stays nil so legacy routes keep their pre-0070 wire shape.
func hedgingDTOFromConfig(cfg snapshot.RoutingConfig) *hedgingPolicyDTO {
	if cfg.Hedging == nil {
		return nil
	}
	dto := &hedgingPolicyDTO{Enabled: cfg.Hedging.Enabled}
	if cfg.Hedging.HedgeAfterMs != 0 {
		v := cfg.Hedging.HedgeAfterMs
		dto.HedgeAfterMs = &v
	}
	if cfg.Hedging.MaxHedgeRatePct != 0 {
		v := cfg.Hedging.MaxHedgeRatePct
		dto.MaxHedgeRatePct = &v
	}
	return dto
}

type burstPolicyDTO struct {
	MaxInflightRequests  *int64   `json:"max_inflight_requests,omitempty"`
	MaxQueueDepth        *int64   `json:"max_queue_depth,omitempty"`
	BurstTTFTThresholdMs *int64   `json:"burst_ttft_threshold_ms,omitempty"`
	ExitHysteresisRatio  *float64 `json:"exit_hysteresis_ratio,omitempty"`
	BurstBudgetMicros    *int64   `json:"burst_budget_micros,omitempty"`
}

// routingConfigDTOs projects a persisted routing configuration back to the
// API DTOs. Sections absent (all-zero) stay nil so legacy routes keep their
// pre-0068 wire shape.
func routingConfigDTOs(cfg snapshot.RoutingConfig) (aff *affinityConfigDTO, sco *scoringWeightsDTO, slo *sloTargetsDTO, burst *burstPolicyDTO) {
	if cfg.Affinity.MaxLoadFactorMilli != 0 || cfg.Affinity.VirtualNodes != 0 {
		aff = &affinityConfigDTO{}
		if cfg.Affinity.MaxLoadFactorMilli != 0 {
			v := float64(cfg.Affinity.MaxLoadFactorMilli) / 1000.0
			aff.MaxLoadFactor = &v
		}
		if cfg.Affinity.VirtualNodes != 0 {
			v := cfg.Affinity.VirtualNodes
			aff.VirtualNodes = &v
		}
	}
	if cfg.HasScoring() || cfg.Scoring.MinExplorationWeightPct != 0 || cfg.Scoring.EWMAAlphaBPS != 0 {
		sco = &scoringWeightsDTO{}
		if cfg.Scoring.TTFTWeightBPS != 0 {
			v := cfg.Scoring.TTFTWeightBPS
			sco.TTFTWeightBPS = &v
		}
		if cfg.Scoring.TPOTWeightBPS != 0 {
			v := cfg.Scoring.TPOTWeightBPS
			sco.TPOTWeightBPS = &v
		}
		if cfg.Scoring.CostWeightBPS != 0 {
			v := cfg.Scoring.CostWeightBPS
			sco.CostWeightBPS = &v
		}
		if cfg.Scoring.MinExplorationWeightPct != 0 {
			v := cfg.Scoring.MinExplorationWeightPct
			sco.MinExplorationWeightPct = &v
		}
		if cfg.Scoring.EWMAAlphaBPS != 0 {
			v := cfg.Scoring.EWMAAlphaBPS
			sco.EWMAAlphaBPS = &v
		}
	}
	if cfg.Scoring.TTFTSLOMs != 0 || cfg.Scoring.TPOTSLOMs != 0 {
		slo = &sloTargetsDTO{}
		if cfg.Scoring.TTFTSLOMs != 0 {
			v := cfg.Scoring.TTFTSLOMs
			slo.TTFTMs = &v
		}
		if cfg.Scoring.TPOTSLOMs != 0 {
			v := cfg.Scoring.TPOTSLOMs
			slo.TPOTMs = &v
		}
	}
	if cfg.Burst.MaxInflightRequests != 0 || cfg.Burst.MaxQueueDepth != 0 ||
		cfg.Burst.BurstTTFTThresholdMs != 0 || cfg.Burst.ExitHysteresisMilli != 0 || cfg.Burst.BudgetMicros != 0 {
		burst = &burstPolicyDTO{}
		if cfg.Burst.MaxInflightRequests != 0 {
			v := cfg.Burst.MaxInflightRequests
			burst.MaxInflightRequests = &v
		}
		if cfg.Burst.MaxQueueDepth != 0 {
			v := cfg.Burst.MaxQueueDepth
			burst.MaxQueueDepth = &v
		}
		if cfg.Burst.BurstTTFTThresholdMs != 0 {
			v := cfg.Burst.BurstTTFTThresholdMs
			burst.BurstTTFTThresholdMs = &v
		}
		if cfg.Burst.ExitHysteresisMilli != 0 {
			v := float64(cfg.Burst.ExitHysteresisMilli) / 1000.0
			burst.ExitHysteresisRatio = &v
		}
		if cfg.Burst.BudgetMicros != 0 {
			v := cfg.Burst.BudgetMicros
			burst.BurstBudgetMicros = &v
		}
	}
	return aff, sco, slo, burst
}

// buildRoutingConfig validates the DOM-04 Part 1 DTO sections fail-closed
// and folds them (plus the route region fence) into the persisted config.
// On validation failure it writes the canonical error envelope and returns
// ok=false.
func (s *Server) buildRoutingConfig(w http.ResponseWriter, r *http.Request, regions []string, aff *affinityConfigDTO, sco *scoringWeightsDTO, slo *sloTargetsDTO, burst *burstPolicyDTO, hedging *hedgingPolicyDTO) (snapshot.RoutingConfig, bool) {
	cfg := snapshot.RoutingConfig{AllowedDataRegions: regions}

	if aff != nil {
		if aff.MaxLoadFactor != nil {
			lf := *aff.MaxLoadFactor
			if math.IsNaN(lf) || math.IsInf(lf, 0) || lf < 1.0 || lf > 4.0 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_bounded_load_factor", "invalid_request_error", "affinity_config.max_load_factor must be between 1.0 and 4.0", false, nil)
				return cfg, false
			}
			cfg.Affinity.MaxLoadFactorMilli = int(math.Round(lf * 1000))
		}
		if aff.VirtualNodes != nil {
			if *aff.VirtualNodes < 1 || *aff.VirtualNodes > 256 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_bounded_load_factor", "invalid_request_error", "affinity_config.virtual_nodes must be between 1 and 256", false, nil)
				return cfg, false
			}
			cfg.Affinity.VirtualNodes = *aff.VirtualNodes
		}
	}

	if sco != nil {
		sum := 0
		for _, p := range []*int{sco.TTFTWeightBPS, sco.TPOTWeightBPS, sco.CostWeightBPS} {
			if p != nil {
				if *p < 0 || *p > 10000 {
					writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_scoring_weights", "invalid_request_error", "scoring_weights entries must be between 0 and 10000 basis points", false, nil)
					return cfg, false
				}
				sum += *p
			}
		}
		if sum <= 0 || sum > 10000 {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_scoring_weights", "invalid_request_error", "scoring_weights must sum to a positive total of at most 10000 basis points", false, nil)
			return cfg, false
		}
		if sco.TTFTWeightBPS != nil {
			cfg.Scoring.TTFTWeightBPS = *sco.TTFTWeightBPS
		}
		if sco.TPOTWeightBPS != nil {
			cfg.Scoring.TPOTWeightBPS = *sco.TPOTWeightBPS
		}
		if sco.CostWeightBPS != nil {
			cfg.Scoring.CostWeightBPS = *sco.CostWeightBPS
		}
		if sco.MinExplorationWeightPct != nil {
			if *sco.MinExplorationWeightPct < 0 || *sco.MinExplorationWeightPct > 50 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_scoring_weights", "invalid_request_error", "scoring_weights.min_exploration_weight_pct must be between 0 and 50", false, nil)
				return cfg, false
			}
			cfg.Scoring.MinExplorationWeightPct = *sco.MinExplorationWeightPct
		}
		if sco.EWMAAlphaBPS != nil {
			if *sco.EWMAAlphaBPS < 1 || *sco.EWMAAlphaBPS > 10000 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_scoring_weights", "invalid_request_error", "scoring_weights.ewma_alpha_bps must be between 1 and 10000", false, nil)
				return cfg, false
			}
			cfg.Scoring.EWMAAlphaBPS = *sco.EWMAAlphaBPS
		}
	}

	if slo != nil {
		if slo.TTFTMs != nil {
			if *slo.TTFTMs < 1 || *slo.TTFTMs > 300000 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_slo_target", "invalid_request_error", "slo_targets.ttft_ms must be between 1 and 300000 when set", false, nil)
				return cfg, false
			}
			cfg.Scoring.TTFTSLOMs = *slo.TTFTMs
		}
		if slo.TPOTMs != nil {
			if *slo.TPOTMs < 1 || *slo.TPOTMs > 60000 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_slo_target", "invalid_request_error", "slo_targets.tpot_ms must be between 1 and 60000 when set", false, nil)
				return cfg, false
			}
			cfg.Scoring.TPOTSLOMs = *slo.TPOTMs
		}
	}

	if burst != nil {
		if burst.ExitHysteresisRatio != nil {
			ratio := *burst.ExitHysteresisRatio
			if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 || ratio >= 1.0 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_burst_hysteresis", "invalid_request_error", "burst_policy.exit_hysteresis_ratio must be greater than 0 and less than 1.0", false, nil)
				return cfg, false
			}
			cfg.Burst.ExitHysteresisMilli = int(math.Round(ratio * 1000))
			if cfg.Burst.ExitHysteresisMilli < 1 || cfg.Burst.ExitHysteresisMilli >= 1000 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_burst_hysteresis", "invalid_request_error", "burst_policy.exit_hysteresis_ratio must be greater than 0 and less than 1.0", false, nil)
				return cfg, false
			}
		}
		if burst.MaxInflightRequests != nil {
			if *burst.MaxInflightRequests < 0 {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "burst_policy.max_inflight_requests must be >= 0", false, nil)
				return cfg, false
			}
			cfg.Burst.MaxInflightRequests = *burst.MaxInflightRequests
		}
		if burst.MaxQueueDepth != nil {
			if *burst.MaxQueueDepth < 0 {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "burst_policy.max_queue_depth must be >= 0", false, nil)
				return cfg, false
			}
			cfg.Burst.MaxQueueDepth = *burst.MaxQueueDepth
		}
		if burst.BurstTTFTThresholdMs != nil {
			if *burst.BurstTTFTThresholdMs < 0 {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "burst_policy.burst_ttft_threshold_ms must be >= 0", false, nil)
				return cfg, false
			}
			cfg.Burst.BurstTTFTThresholdMs = *burst.BurstTTFTThresholdMs
		}
		if burst.BurstBudgetMicros != nil {
			if *burst.BurstBudgetMicros < 0 {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "burst_policy.burst_budget_micros must be >= 0", false, nil)
				return cfg, false
			}
			cfg.Burst.BudgetMicros = *burst.BurstBudgetMicros
		}
	}

	if hedging != nil {
		h := snapshot.HedgingRoutingConfig{Enabled: hedging.Enabled}
		if hedging.HedgeAfterMs != nil {
			if *hedging.HedgeAfterMs < 0 || *hedging.HedgeAfterMs > 300000 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_hedging_policy", "invalid_request_error", "hedging_policy.hedge_after_ms must be between 0 and 300000 when set", false, nil)
				return cfg, false
			}
			h.HedgeAfterMs = *hedging.HedgeAfterMs
		}
		if hedging.MaxHedgeRatePct != nil {
			if *hedging.MaxHedgeRatePct < 0 || *hedging.MaxHedgeRatePct > 100 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_hedging_policy", "invalid_request_error", "hedging_policy.max_hedge_rate_pct must be between 0 and 100 when set", false, nil)
				return cfg, false
			}
			h.MaxHedgeRatePct = *hedging.MaxHedgeRatePct
		}
		cfg.Hedging = &h
	}

	return cfg, true
}

// DOM-04 Part 2 route configuration DTOs (TP-IMP-0069, FEAT-027/028/031).
// Persisted as route_policies.routing_config_json sections; validated
// fail-closed with the canonical DOM-04 error codes.

type conditionalRuleDTO struct {
	When          string   `json:"when"`
	DeploymentIDs []string `json:"deployment_ids"`
}

type canaryConfigDTO struct {
	WeightBPS     int      `json:"weight_bps"`
	DeploymentIDs []string `json:"deployment_ids"`
}

type shadowConfigDTO struct {
	DeploymentID    string `json:"deployment_id"`
	BudgetCapMicros int64  `json:"budget_cap_micros"`
}

type routingPluginDTO struct {
	ExtensionID             string `json:"extension_id"`
	FallbackBuiltinStrategy string `json:"fallback_builtin_strategy,omitempty"`
	StrategyConfigJSON      string `json:"strategy_config_json,omitempty"`
}

// dynamicRoutingDTOs projects persisted DOM-04 Part 2 sections back to
// API DTOs. Absent sections stay nil so legacy routes keep their
// pre-0069 wire shape.
func dynamicRoutingDTOs(cfg snapshot.RoutingConfig) (cond []conditionalRuleDTO, canary *canaryConfigDTO, shadow *shadowConfigDTO, plugin *routingPluginDTO, translation string) {
	for _, rule := range cfg.Conditional {
		cond = append(cond, conditionalRuleDTO{
			When:          rule.When,
			DeploymentIDs: append([]string(nil), rule.DeploymentIDs...),
		})
	}
	if cfg.Canary != nil {
		canary = &canaryConfigDTO{
			WeightBPS:     cfg.Canary.WeightBPS,
			DeploymentIDs: append([]string(nil), cfg.Canary.DeploymentIDs...),
		}
	}
	if cfg.Shadow != nil {
		shadow = &shadowConfigDTO{DeploymentID: cfg.Shadow.DeploymentID, BudgetCapMicros: cfg.Shadow.BudgetCapMicros}
	}
	if cfg.RoutingPlugin != nil {
		plugin = &routingPluginDTO{
			ExtensionID:             cfg.RoutingPlugin.ExtensionID,
			FallbackBuiltinStrategy: cfg.RoutingPlugin.FallbackStrategy,
			StrategyConfigJSON:      cfg.RoutingPlugin.ConfigJSON,
		}
	}
	return cond, canary, shadow, plugin, cfg.TranslationPolicy
}

// applyDynamicRoutingDTOs validates DOM-04 Part 2 DTO sections
// fail-closed and folds them into cfg. On validation failure it writes
// the canonical error envelope and returns ok=false. Section deployment
// membership in the route target set is enforced by the caller.
func (s *Server) applyDynamicRoutingDTOs(w http.ResponseWriter, r *http.Request, orgID string, cfg *snapshot.RoutingConfig, cond []conditionalRuleDTO, canary *canaryConfigDTO, shadow *shadowConfigDTO, plugin *routingPluginDTO, translationPolicy *string) bool {
	if translationPolicy != nil {
		switch strings.ToUpper(strings.TrimSpace(*translationPolicy)) {
		case "", resolver.TranslationStrict, resolver.TranslationStrictBijective:
			cfg.TranslationPolicy = strings.ToUpper(strings.TrimSpace(*translationPolicy))
		default:
			writeErrorEnvelope(w, r, http.StatusBadRequest, "capability_unsupported", "invalid_request_error", "translation_policy must be STRICT or STRICT_BIJECTIVE", false, nil)
			return false
		}
	}

	// Convert to the resolver validation shape and reuse the single
	// fail-closed validator (expr compile, canary bounds, shadow cap).
	probe := &resolver.DynamicRoutingConfig{}
	for _, rule := range cond {
		probe.Conditional = append(probe.Conditional, resolver.ConditionalRouteRule{
			When: rule.When, DeploymentIDs: rule.DeploymentIDs,
		})
	}
	if canary != nil {
		probe.Canary = &resolver.CanaryRoutingConfig{WeightBPS: canary.WeightBPS, DeploymentIDs: canary.DeploymentIDs}
	}
	if shadow != nil {
		probe.Shadow = &resolver.ShadowRoutingConfig{DeploymentID: shadow.DeploymentID, BudgetCapMicros: shadow.BudgetCapMicros}
	}
	if plugin != nil {
		probe.Plugin = &resolver.RoutingPluginConfig{
			ExtensionID: plugin.ExtensionID, FallbackStrategy: plugin.FallbackBuiltinStrategy, ConfigJSON: plugin.StrategyConfigJSON,
		}
	}
	if err := resolver.ValidateDynamicRoutingConfig(probe); err != nil {
		switch {
		case errors.Is(err, resolver.ErrInvalidRoutingExpression):
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_routing_expression", "invalid_request_error", "conditional route rule expression is invalid", false, nil)
		case errors.Is(err, resolver.ErrInvalidCanaryWeights):
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_canary_weights", "invalid_request_error", "canary weight_bps must be between 0 and 10000 with deployment_ids", false, nil)
		case errors.Is(err, resolver.ErrShadowBudgetRequired):
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "shadow_budget_required", "invalid_request_error", "shadow mirroring requires a positive budget_cap_micros", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_strategy_config", "invalid_request_error", "routing plugin configuration is invalid", false, nil)
		}
		return false
	}

	if plugin != nil && strings.TrimSpace(plugin.ExtensionID) != "" {
		if !s.routingPluginCapabilityOK(r.Context(), orgID, strings.TrimSpace(plugin.ExtensionID)) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "forbidden_routing_plugin_capability", "invalid_request_error", "routing plugin extension is missing, not a ROUTING_STRATEGY, or quarantined", false, nil)
			return false
		}
	}

	for _, rule := range cond {
		cfg.Conditional = append(cfg.Conditional, snapshot.ConditionalRuleRoutingConfig{
			When: rule.When, DeploymentIDs: append([]string(nil), rule.DeploymentIDs...),
		})
	}
	if canary != nil {
		cfg.Canary = &snapshot.CanaryRoutingConfig{
			WeightBPS: canary.WeightBPS, DeploymentIDs: append([]string(nil), canary.DeploymentIDs...),
		}
	}
	if shadow != nil {
		cfg.Shadow = &snapshot.ShadowRoutingConfig{DeploymentID: shadow.DeploymentID, BudgetCapMicros: shadow.BudgetCapMicros}
	}
	if plugin != nil {
		cfg.RoutingPlugin = &snapshot.RoutingPluginRoutingConfig{
			ExtensionID:      plugin.ExtensionID,
			FallbackStrategy: plugin.FallbackBuiltinStrategy,
			ConfigJSON:       plugin.StrategyConfigJSON,
		}
	}
	return true
}

// routingPluginCapabilityOK reports whether an installation may bind as
// a ROUTING_STRATEGY for orgID (FEAT-028, BR-028-01 fail-closed):
// state allowlist ENABLED_ACTIVE / INSTALLED_DISABLED (lifecycle
// precedent), active-version manifest category ROUTING_STRATEGY, and an
// enabled org_extension_policies row for the installation package in
// the caller's org (ops.go precedent). Anything else is forbidden.
func (s *Server) routingPluginCapabilityOK(ctx context.Context, orgID, extensionID string) bool {
	if orgID == "" {
		return false
	}
	var state, packageID, manifestJSON string
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT ei.state, ei.package_id, ev.manifest_json
		FROM extension_installations ei
		JOIN extension_versions ev ON ev.id = ei.active_version_id
		WHERE ei.id = ?`), extensionID).Scan(&state, &packageID, &manifestJSON)
	if err != nil {
		return false
	}
	if state != "ENABLED_ACTIVE" && state != "INSTALLED_DISABLED" {
		return false
	}
	var manifest struct {
		Category string `json:"category"`
	}
	if err := json.Unmarshal([]byte(manifestJSON), &manifest); err != nil {
		return false
	}
	if manifest.Category != "ROUTING_STRATEGY" {
		return false
	}
	var enabled bool
	err = s.db.QueryRowContext(ctx, s.rebind(`
		SELECT COUNT(*) > 0 FROM org_extension_policies
		WHERE org_id = ? AND package_id = ? AND enabled = `+port.BoolExpr(s.dialect, true)), orgID, packageID).Scan(&enabled)
	return err == nil && enabled
}

// DOM-07 cache policy DTOs (TP-IMP-0073, FEAT-045/046). Persisted as
// route_policies.routing_config_json sections; validated fail-closed
// with the canonical DOM-07 error codes.

type semanticCachePolicyDTO struct {
	Mode                    string `json:"mode"`
	SimilarityFloorBPS      *int64 `json:"similarity_floor_bps,omitempty"`
	TTLMs                   *int64 `json:"ttl_ms,omitempty"`
	ExtensionInstallationID string `json:"extension_installation_id,omitempty"`
}

type upstreamPromptCachePolicyDTO struct {
	Policy        string `json:"policy"`
	CachingTarget *bool  `json:"caching_target,omitempty"`
}

// cachePolicyDTOs projects persisted DOM-07 sections back to API DTOs.
// Absent sections stay nil so legacy routes keep their pre-0073 shape.
func cachePolicyDTOs(cfg snapshot.RoutingConfig) (sem *semanticCachePolicyDTO, up *upstreamPromptCachePolicyDTO) {
	if cfg.SemanticCache != nil {
		sem = &semanticCachePolicyDTO{
			Mode:                    cfg.SemanticCache.Mode,
			SimilarityFloorBPS:      cfg.SemanticCache.SimilarityFloorBPS,
			TTLMs:                   cfg.SemanticCache.TTLMs,
			ExtensionInstallationID: cfg.SemanticCache.ExtensionInstallationID,
		}
	}
	if cfg.UpstreamPromptCache != nil {
		up = &upstreamPromptCachePolicyDTO{
			Policy:        cfg.UpstreamPromptCache.Policy,
			CachingTarget: cfg.UpstreamPromptCache.CachingTarget,
		}
	}
	return sem, up
}

// applyCachePolicyDTOs validates DOM-07 DTO sections fail-closed and
// folds them into cfg. On validation failure it writes the canonical
// error envelope and returns ok=false.
func (s *Server) applyCachePolicyDTOs(w http.ResponseWriter, r *http.Request, cfg *snapshot.RoutingConfig, sem *semanticCachePolicyDTO, up *upstreamPromptCachePolicyDTO) bool {
	if sem != nil {
		mode := strings.ToUpper(strings.TrimSpace(sem.Mode))
		switch mode {
		case "OFF", "SHADOW_LOG_ONLY", "LIVE_SERVE":
		default:
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_semantic_cache_policy", "invalid_request_error", "semantic_cache_policy.mode must be OFF, SHADOW_LOG_ONLY, or LIVE_SERVE", false, nil)
			return false
		}
		if sem.SimilarityFloorBPS != nil && (*sem.SimilarityFloorBPS < 9500 || *sem.SimilarityFloorBPS > 10000) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_similarity_floor", "invalid_request_error", "semantic_cache_policy.similarity_floor_bps must be between 9500 and 10000", false, nil)
			return false
		}
		if sem.TTLMs != nil && *sem.TTLMs < 1000 {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_semantic_cache_policy", "invalid_request_error", "semantic_cache_policy.ttl_ms must be >= 1000", false, nil)
			return false
		}
		cfg.SemanticCache = &snapshot.SemanticCacheRoutingConfig{
			Mode:                    mode,
			SimilarityFloorBPS:      sem.SimilarityFloorBPS,
			TTLMs:                   sem.TTLMs,
			ExtensionInstallationID: strings.TrimSpace(sem.ExtensionInstallationID),
		}
	}
	if up != nil {
		policy, err := ingresscache.ValidatePromptCachePolicy(up.Policy)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_prompt_cache_policy", "invalid_request_error", "upstream_prompt_cache_policy.policy must be AUTO_5M_DEFAULT, EXTENDED_1H_OPT_IN, or OFF", false, nil)
			return false
		}
		cfg.UpstreamPromptCache = &snapshot.UpstreamPromptCacheRoutingConfig{
			Policy:        string(policy),
			CachingTarget: up.CachingTarget,
		}
	}
	return true
}
