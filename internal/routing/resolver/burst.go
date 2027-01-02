// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver

import (
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
)

const (
	defaultBurstMaxInflight   = 64
	defaultExitHysteresisMill = 625 // 0.625 drain ratio (AC-030-01: 64 -> 40)
)

// burstDecision is the Step-6 outcome for HYBRID_GPU_BURST routes.
type burstDecision struct {
	ordered []rawCandidate
	burst   bool
	reject  *RejectionError
}

// rankBurst partitions survivors into local ON_PREM GPU targets and cloud
// targets, latching burst mode while local saturation (inflight, queue
// depth, or TTFT EWMA) exceeds configured thresholds and draining at the
// exit hysteresis (BR-030-01). The ON_PREM residency fence never spills
// externally (BR-030-02); an exhausted CloudBurstBudgetEnvelope halts burst
// without disrupting local GPUs.
func (r *Resolver) rankBurst(routeKey string, cfg snapshot.BurstRoutingConfig, items []rawCandidate, signals map[string]DeploymentSignal, reqRegion string, routeAllowed []string, dryRun bool) burstDecision {
	var locals, clouds []rawCandidate
	for _, it := range items {
		region := strings.ToUpper(strings.TrimSpace(it.target.Deployment.DataRegion))
		if region == "ON_PREM" {
			locals = append(locals, it)
		} else {
			clouds = append(clouds, it)
		}
	}
	if len(locals) == 0 {
		return burstDecision{ordered: r.rankPriorityFailover(routeKey, items, dryRun)}
	}
	maxInflight := cfg.MaxInflightRequests
	if maxInflight <= 0 {
		maxInflight = defaultBurstMaxInflight
	}
	hystMilli := cfg.ExitHysteresisMilli
	if hystMilli <= 0 || hystMilli >= 1000 {
		hystMilli = defaultExitHysteresisMill
	}
	exitAt := maxInflight * int64(hystMilli) / 1000

	saturated := false
	drained := true
	for _, it := range locals {
		load := r.loadOf(it.deploymentID, signals)
		queue := int64(0)
		if sig, ok := signals[it.deploymentID]; ok {
			queue = sig.QueueDepth
		}
		ttftMs, _, hasTTFT, _ := r.timingFor(it.deploymentID, 2000)
		if load > maxInflight || (cfg.MaxQueueDepth > 0 && queue > cfg.MaxQueueDepth) ||
			(cfg.BurstTTFTThresholdMs > 0 && hasTTFT && ttftMs > float64(cfg.BurstTTFTThresholdMs)) {
			saturated = true
		}
		if load > exitAt || (cfg.MaxQueueDepth > 0 && queue > cfg.MaxQueueDepth) ||
			(cfg.BurstTTFTThresholdMs > 0 && hasTTFT && ttftMs > float64(cfg.BurstTTFTThresholdMs)) {
			drained = false
		}
	}

	r.burstMu.Lock()
	latched := r.burstLatch[routeKey]
	r.burstMu.Unlock()
	bursting := latched || saturated
	if latched && drained && !dryRun {
		r.burstMu.Lock()
		if r.burstLatch == nil {
			r.burstLatch = make(map[string]bool)
		}
		r.burstLatch[routeKey] = false
		r.burstMu.Unlock()
		bursting = false
	}
	if bursting && !latched && !dryRun {
		r.burstMu.Lock()
		if r.burstLatch == nil {
			r.burstLatch = make(map[string]bool)
		}
		r.burstLatch[routeKey] = true
		r.burstMu.Unlock()
	}

	orderedLocals := r.rankPriorityFailover(routeKey+"|burst-local", locals, dryRun)
	if !bursting {
		orderedClouds := r.rankPriorityFailover(routeKey+"|burst-cloud", clouds, dryRun)
		return burstDecision{ordered: append(orderedLocals, orderedClouds...)}
	}

	fenced := strings.EqualFold(strings.TrimSpace(reqRegion), "ON_PREM") ||
		(len(routeAllowed) == 1 && strings.EqualFold(routeAllowed[0], "ON_PREM"))
	eligibleClouds := clouds
	if fenced {
		eligibleClouds = nil
	}
	if len(eligibleClouds) == 0 {
		if fenced && saturated {
			return burstDecision{reject: &RejectionError{
				HTTPStatus: http.StatusServiceUnavailable,
				Code:       "local_gpu_saturated_onprem_fenced",
				ErrorType:  "residency_unavailable_error",
				Message:    "Local ON_PREM GPU capacity is saturated and residency forbids cloud spill.",
				Retryable:  true,
			}}
		}
		return burstDecision{ordered: orderedLocals}
	}

	// CloudBurstBudgetEnvelope: remaining budget gates external overflow.
	r.burstMu.Lock()
	spent := r.burstSpent[routeKey]
	r.burstMu.Unlock()
	remaining := cfg.BudgetMicros - spent
	if remaining <= 0 {
		if saturated {
			return burstDecision{reject: &RejectionError{
				HTTPStatus: http.StatusTooManyRequests,
				Code:       "burst_halted_budget_exhausted",
				ErrorType:  "rate_limit_error",
				Message:    "Cloud burst budget is exhausted; local capacity continues without external spill.",
				Retryable:  true,
			}}
		}
		return burstDecision{ordered: orderedLocals}
	}
	orderedClouds := r.rankPriorityFailover(routeKey+"|burst-cloud", eligibleClouds, dryRun)
	for i := range orderedClouds {
		orderedClouds[i].burst = true
	}
	if !dryRun && len(orderedClouds) > 0 {
		costMicros := orderedClouds[0].estCostNano / 1000
		r.burstMu.Lock()
		if r.burstSpent == nil {
			r.burstSpent = make(map[string]int64)
		}
		r.burstSpent[routeKey] += costMicros
		r.burstMu.Unlock()
	}
	return burstDecision{ordered: append(orderedClouds, orderedLocals...), burst: true}
}
