// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"math"
	"net/http"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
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
func (s *Server) buildRoutingConfig(w http.ResponseWriter, r *http.Request, regions []string, aff *affinityConfigDTO, sco *scoringWeightsDTO, slo *sloTargetsDTO, burst *burstPolicyDTO) (snapshot.RoutingConfig, bool) {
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

	return cfg, true
}
