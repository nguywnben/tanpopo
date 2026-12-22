// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver

import (
	"sort"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
)

// timingSamples retains bounded per-deployment TTFT and TPOT sample rings so
// scoring can recompute a damped EWMA under each route's configured alpha
// (FEAT-026, BR-026-01).
type timingSamples struct {
	ttftMs []float64
	tpotMs []float64 // milliseconds per output token
}

const maxTimingSamples = 64

// RecordTTFTSample records one first-token latency observation. Non-positive
// samples are ignored fail-safe.
func (r *Resolver) RecordTTFTSample(deploymentID string, ttft time.Duration) {
	if deploymentID == "" || ttft <= 0 {
		return
	}
	r.timingMu.Lock()
	defer r.timingMu.Unlock()
	if r.timing == nil {
		r.timing = make(map[string]*timingSamples)
	}
	ts := r.timing[deploymentID]
	if ts == nil {
		ts = &timingSamples{}
		r.timing[deploymentID] = ts
	}
	ts.ttftMs = appendCapped(ts.ttftMs, float64(ttft.Microseconds())/1000.0)
}

// RecordTPOTSample records one inter-token latency observation derived from a
// completed stream. Client-aborted streams and degenerate 1-token streams
// never poison the EWMA (AC-026-03): samples require !clientAborted,
// outputTokens > 1, and a positive generation window beyond TTFT.
func (r *Resolver) RecordTPOTSample(deploymentID string, totalDuration, ttft time.Duration, outputTokens int64, clientAborted bool) {
	if deploymentID == "" || clientAborted || outputTokens <= 1 {
		return
	}
	gen := totalDuration - ttft
	if gen <= 0 {
		return
	}
	// Generation tokens exclude the first token (produced at TTFT).
	perTokenMs := float64(gen.Microseconds()) / 1000.0 / float64(outputTokens-1)
	if perTokenMs <= 0 {
		return
	}
	r.timingMu.Lock()
	defer r.timingMu.Unlock()
	if r.timing == nil {
		r.timing = make(map[string]*timingSamples)
	}
	ts := r.timing[deploymentID]
	if ts == nil {
		ts = &timingSamples{}
		r.timing[deploymentID] = ts
	}
	ts.tpotMs = appendCapped(ts.tpotMs, perTokenMs)
}

func appendCapped(in []float64, v float64) []float64 {
	if len(in) >= maxTimingSamples {
		copy(in, in[1:])
		in[len(in)-1] = v
		return in
	}
	return append(in, v)
}

// DeploymentTimingStats returns the current default-alpha (0.2 damped) EWMA
// TTFT and TPOT (ms per token) for a deployment, for Explain and tests.
func (r *Resolver) DeploymentTimingStats(deploymentID string) (ttftMs, tpotMsPerToken float64, hasTPOT bool) {
	r.timingMu.Lock()
	defer r.timingMu.Unlock()
	ts := r.timing[deploymentID]
	if ts == nil {
		return 0, 0, false
	}
	ttftMs = ewmaOf(ts.ttftMs, 0.2)
	tpotMsPerToken = ewmaOf(ts.tpotMs, 0.2)
	return ttftMs, tpotMsPerToken, len(ts.tpotMs) > 0
}

func ewmaOf(samples []float64, alpha float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	if alpha <= 0 || alpha > 1 {
		alpha = 0.2
	}
	v := samples[0]
	for _, s := range samples[1:] {
		v = alpha*s + (1-alpha)*v
	}
	return v
}

func (r *Resolver) timingFor(deploymentID string, alphaBPS int) (ttftMs, tpotMs float64, hasTTFT, hasTPOT bool) {
	alpha := 0.2
	if alphaBPS > 0 && alphaBPS <= 10000 {
		alpha = float64(alphaBPS) / 10000.0
	}
	r.timingMu.Lock()
	defer r.timingMu.Unlock()
	ts := r.timing[deploymentID]
	if ts == nil {
		return 0, 0, false, false
	}
	return ewmaOf(ts.ttftMs, alpha), ewmaOf(ts.tpotMs, alpha), len(ts.ttftMs) > 0, len(ts.tpotMs) > 0
}

// rankScored applies TTFT/TPOT SLO-aware multi-objective scoring (FEAT-026):
// each candidate scores in [0,1] (lower is better) over normalized TTFT,
// TPOT, and estimated-cost terms, then a deterministic smooth-weighted
// round-robin over inverse-score shares (with the configured exploration
// floor) picks the primary. Dry-run never advances SWRR state.
func (r *Resolver) rankScored(routeKey string, cfg snapshot.ScoringRoutingConfig, items []rawCandidate, dryRun bool) []rawCandidate {
	if len(items) <= 1 {
		return append([]rawCandidate(nil), items...)
	}
	scored := make([]rawCandidate, len(items))
	copy(scored, items)

	var maxTTFT, maxTPOT, maxCost float64
	for i := range scored {
		ttftMs, tpotMs, hasTTFT, hasTPOT := r.timingFor(scored[i].deploymentID, cfg.EWMAAlphaBPS)
		scored[i].ttftMs = ttftMs
		scored[i].tpotMs = tpotMs
		scored[i].hasTTFT = hasTTFT
		scored[i].hasTPOT = hasTPOT
		if hasTTFT && ttftMs > maxTTFT {
			maxTTFT = ttftMs
		}
		if hasTPOT && tpotMs > maxTPOT {
			maxTPOT = tpotMs
		}
		if scored[i].estCostNano > 0 && float64(scored[i].estCostNano) > maxCost {
			maxCost = float64(scored[i].estCostNano)
		}
	}

	ttftTerm := func(c rawCandidate) float64 {
		denom := float64(cfg.TTFTSLOMs)
		if denom <= 0 {
			denom = maxTTFT
		}
		if denom <= 0 {
			return 0.5
		}
		if !c.hasTTFT {
			return 1.0
		}
		return clamp01(c.ttftMs / denom)
	}
	tpotTerm := func(c rawCandidate) float64 {
		denom := float64(cfg.TPOTSLOMs)
		if denom <= 0 {
			denom = maxTPOT
		}
		if denom <= 0 {
			return 0.5
		}
		if !c.hasTPOT {
			return 1.0
		}
		return clamp01(c.tpotMs / denom)
	}
	costTerm := func(c rawCandidate) float64 {
		if maxCost <= 0 {
			return 0.5
		}
		return clamp01(float64(max(maxInt64(c.estCostNano, 0))) / maxCost)
	}

	sumW := float64(cfg.TTFTWeightBPS + cfg.TPOTWeightBPS + cfg.CostWeightBPS)
	if sumW <= 0 {
		sumW = 1
	}
	var invSum float64
	invs := make([]float64, len(scored))
	for i := range scored {
		s := (float64(cfg.TTFTWeightBPS)*ttftTerm(scored[i]) +
			float64(cfg.TPOTWeightBPS)*tpotTerm(scored[i]) +
			float64(cfg.CostWeightBPS)*costTerm(scored[i])) / sumW
		scored[i].score = s
		scored[i].hasScore = true
		invs[i] = 1.05 - s
		invSum += invs[i]
	}
	if invSum <= 0 {
		invSum = 1
	}
	floorPct := cfg.MinExplorationWeightPct
	if floorPct <= 0 {
		floorPct = 5
	}
	floor := float64(floorPct) / 100.0
	n := float64(len(scored))
	origWeights := make([]int, len(scored))
	for i := range scored {
		origWeights[i] = scored[i].weight
		var w float64
		if n*floor >= 1 {
			w = 1.0 / n
		} else {
			w = floor + (1-n*floor)*(invs[i]/invSum)
		}
		scored[i].weight = int(w*1000000) + 1
	}
	ordered := r.rankWeightedRR(routeKey+"|scored", scored, dryRun)
	// Restore operator-visible weights; scoring weights are selection-only.
	weightByDep := make(map[string]int, len(scored))
	for i := range scored {
		weightByDep[scored[i].deploymentID] = origWeights[i]
	}
	for i := range ordered {
		if w, ok := weightByDep[ordered[i].deploymentID]; ok {
			ordered[i].weight = w
		}
	}
	// Tail order: ascending score (deterministic), primary already placed by
	// SWRR at index 0 — re-sort only the tail.
	if len(ordered) > 2 {
		sort.SliceStable(ordered[1:], func(a, b int) bool {
			ia, ib := ordered[1+a], ordered[1+b]
			if ia.score != ib.score {
				return ia.score < ib.score
			}
			if ia.priorityOrder != ib.priorityOrder {
				return ia.priorityOrder < ib.priorityOrder
			}
			return ia.deploymentID < ib.deploymentID
		})
	}
	return ordered
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
