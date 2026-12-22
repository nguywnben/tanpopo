// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver_test

import (
	"context"
	"testing"
	"time"

	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
)

// seedTPIMP0068 adds ON_PREM + EU deployments and DOM-04 Part 1 routes to the
// shared routing fixture, then refreshes the snapshot.
func seedTPIMP0068(t testing.TB, fix *routingFixture) {
	t.Helper()
	ctx := context.Background()
	now := fix.clk.Now().UnixMilli()
	db := fix.st.RawDB()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed0068 error: %v (%s)", err, query)
		}
	}
	exec(`INSERT INTO provider_connections (id, org_id, owner_project_id, adapter_id, name, endpoint_base_url, allow_private_ip, allowed_cidrs_json, data_region, billing_mode, auth_mode, state, shared_project_ids_json, config_json, version, created_at_ms, updated_at_ms) VALUES
		('con_onprem', ?, ?, 'adp_1', 'onprem-conn', 'https://api.eu.example', 0, '[]', 'ON_PREM', 'COMMERCIAL_API', 'API_KEY', 'ACTIVE', '[]', '{}', 1, ?, ?)`,
		fix.orgID, fix.prjID, now, now)
	exec(`INSERT INTO model_deployments (id, org_id, connection_id, logical_model_id, upstream_model_name, native_dialect, capability_overrides_json, assurance_level, pricing_nano_usd_json, state, connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms, version, created_at_ms, updated_at_ms) VALUES
		('dep_onprem', ?, 'con_onprem', 'lmod_1', 'pro-onprem-1', 'openai', '{}', 'TESTED', '{"input_per_1m_nano_usd":900,"output_per_1m_nano_usd":1800}', 'ACTIVE_HEALTHY', 5000, 30000, 30000, 1, ?, ?)`,
		fix.orgID, now, now)

	exec(`INSERT INTO route_policies (id, org_id, project_id, env_id, route_slug, strategy, max_failover_hops, required_region, routing_config_json, version, created_at_ms, updated_at_ms) VALUES
		('rte_affinity', ?, ?, ?, 'affinity-chat', 'PREFIX_AFFINITY_CONSISTENT_HASH', 3, NULL, '{}', 1, ?, ?),
		('rte_score', ?, ?, ?, 'scored-chat', 'LOWEST_COST', 3, NULL, '{"scoring":{"ttft_weight_bps":4000,"tpot_weight_bps":3000,"cost_weight_bps":3000,"min_exploration_weight_pct":5,"ewma_alpha_bps":5000,"ttft_slo_ms":1200,"tpot_slo_ms":12}}', 1, ?, ?),
		('rte_burst', ?, ?, ?, 'burst-chat', 'HYBRID_GPU_BURST', 3, NULL, '{"burst":{"max_inflight_requests":64,"max_queue_depth":16,"burst_ttft_threshold_ms":2500,"exit_hysteresis_milli":625,"budget_micros":1000000}}', 1, ?, ?),
		('rte_burst_nobudget', ?, ?, ?, 'burst-nobudget-chat', 'HYBRID_GPU_BURST', 3, NULL, '{"burst":{"max_inflight_requests":64,"max_queue_depth":16,"burst_ttft_threshold_ms":2500,"exit_hysteresis_milli":625,"budget_micros":0}}', 1, ?, ?),
		('rte_res', ?, ?, ?, 'residency-chat', 'PRIORITY_FAILOVER', 3, NULL, '{"allowed_data_regions":["EU","ON_PREM"]}', 1, ?, ?),
		('rte_affinity_scored', ?, ?, ?, 'affinity-scored-chat', 'PREFIX_AFFINITY_CONSISTENT_HASH', 3, NULL, '{"affinity":{"max_load_factor_milli":1250},"scoring":{"ttft_weight_bps":4000,"tpot_weight_bps":3000,"cost_weight_bps":3000}}', 1, ?, ?)`,
		fix.orgID, fix.prjID, fix.envID, now, now,
		fix.orgID, fix.prjID, fix.envID, now, now,
		fix.orgID, fix.prjID, fix.envID, now, now,
		fix.orgID, fix.prjID, fix.envID, now, now,
		fix.orgID, fix.prjID, fix.envID, now, now,
		fix.orgID, fix.prjID, fix.envID, now, now)

	exec(`INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight) VALUES
		(?, 'rte_affinity', 'dep_eu_expensive', 1, 100),
		(?, 'rte_affinity', 'dep_eu_fallback', 2, 100),
		(?, 'rte_affinity', 'dep_eu_cheap', 3, 100),
		(?, 'rte_affinity', 'dep_onprem', 4, 100),
		(?, 'rte_score', 'dep_eu_expensive', 1, 100),
		(?, 'rte_score', 'dep_eu_fallback', 2, 100),
		(?, 'rte_burst', 'dep_onprem', 1, 100),
		(?, 'rte_burst', 'dep_eu_fallback', 2, 100),
		(?, 'rte_burst_nobudget', 'dep_onprem', 1, 100),
		(?, 'rte_burst_nobudget', 'dep_eu_fallback', 2, 100),
		(?, 'rte_res', 'dep_eu_fallback', 1, 100),
		(?, 'rte_res', 'dep_onprem', 2, 100),
		(?, 'rte_affinity_scored', 'dep_eu_expensive', 1, 100),
		(?, 'rte_affinity_scored', 'dep_eu_fallback', 2, 100),
		(?, 'rte_affinity_scored', 'dep_onprem', 3, 100)`,
		fix.orgID, fix.orgID, fix.orgID, fix.orgID, fix.orgID, fix.orgID,
		fix.orgID, fix.orgID, fix.orgID, fix.orgID, fix.orgID, fix.orgID,
		fix.orgID, fix.orgID, fix.orgID)

	if err := fix.mgr.Refresh(ctx); err != nil {
		t.Fatalf("refresh after 0068 seed: %v", err)
	}
}

func base0068Request(fix *routingFixture, cb *breaker.CircuitBreaker, model string) resolver.ResolveRequest {
	return resolver.ResolveRequest{
		Snapshot:             fix.mgr.Current(),
		OrgID:                fix.orgID,
		ProjectID:            fix.prjID,
		EnvID:                fix.envID,
		TargetModel:          model,
		EffectivePolicy:      policyengine.EffectivePolicy{},
		EstimatedInputTokens: 1000,
		MaxOutputTokens:      500,
		Breaker:              cb,
	}
}

// AC-025-01: 15 multi-turn calls sharing system+tools stick to one deployment
// and carry one opaque affinity key.
func TestTPIMP0068AffinityStickiness(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	prefix := []string{"You are a helpful assistant.", "tool:web_search", "user:hello"}

	var winner, key string
	for i := 0; i < 15; i++ {
		req := base0068Request(fix, cb, "affinity-chat")
		req.PrefixTexts = prefix
		cands, rej := res.Resolve(req)
		if rej != nil || len(cands) == 0 {
			t.Fatalf("call %d: rej=%v cands=%d", i, rej, len(cands))
		}
		if winner == "" {
			winner = cands[0].Target.Deployment.ID
			key = cands[0].AffinityKey
		}
		if cands[0].Target.Deployment.ID != winner {
			t.Fatalf("call %d: winner drifted %s -> %s", i, winner, cands[0].Target.Deployment.ID)
		}
		if cands[0].AffinityKey == "" || cands[0].AffinityKey != key {
			t.Fatalf("call %d: affinity key drifted %q -> %q", i, key, cands[0].AffinityKey)
		}
	}
	if got := resolver.ComputeAffinityDigest(fix.prjID, prefix); got != key {
		t.Fatalf("winner affinity key %q != digest %q", key, got)
	}
}

// AC-025-02: 200 flash-crowd calls across 4 targets cap at ceil(1.25*50)=63
// selections per target when the sticky owner saturates (inflight tracked).
func TestTPIMP0068AffinityBoundedLoad(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	prefix := []string{"You are a helpful assistant.", "tool:web_search"}

	counts := map[string]int{}
	for i := 0; i < 200; i++ {
		req := base0068Request(fix, cb, "affinity-chat")
		req.PrefixTexts = prefix
		cands, rej := res.Resolve(req)
		if rej != nil || len(cands) == 0 {
			t.Fatalf("call %d: rej=%v", i, rej)
		}
		dep := cands[0].Target.Deployment.ID
		counts[dep]++
		res.IncInflight(dep)
		defer res.DecInflight(dep)
	}
	for dep, n := range counts {
		if n > 63 {
			t.Fatalf("deployment %s selected %d times, exceeds bounded-load cap 63 (all=%v)", dep, n, counts)
		}
	}
	if len(counts) < 2 {
		t.Fatalf("bounded load never spilled: %v", counts)
	}
}

// AC-025-03: cross-project digests are uncorrelated; an open breaker on the
// sticky owner skips it instantly (Step 4 stays subordinate).
func TestTPIMP0068AffinityCrossProjectAndBreakerSkip(t *testing.T) {
	t.Parallel()
	prefix := []string{"shared system prompt", "tool:search"}
	a := resolver.ComputeAffinityDigest("prj_a", prefix)
	b := resolver.ComputeAffinityDigest("prj_b", prefix)
	if a == "" || b == "" || a == b {
		t.Fatalf("cross-project digests must differ and be non-empty: %q %q", a, b)
	}
	if got := resolver.ComputeAffinityDigest("prj_a", []string{"  shared   system prompt ", "tool:search"}); got != a {
		t.Fatalf("whitespace-normalized digest drifted: %q != %q", got, a)
	}
	if got := resolver.ComputeAffinityDigest("prj_a", nil); got != "" {
		t.Fatalf("empty prefix digest = %q, want empty", got)
	}

	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	req := base0068Request(fix, cb, "affinity-chat")
	req.PrefixTexts = prefix
	cands, rej := res.Resolve(req)
	if rej != nil || len(cands) == 0 {
		t.Fatalf("sticky resolve failed: %v", rej)
	}
	owner := cands[0].Target.Deployment.ID
	for i := 0; i < 5; i++ {
		cb.RecordOutcome(owner, breaker.AttemptOutcome{Kind: breaker.OutcomeSystemFault})
	}
	cands2, rej2 := res.Resolve(req)
	if rej2 != nil || len(cands2) == 0 {
		t.Fatalf("post-breaker resolve failed: %v", rej2)
	}
	if cands2[0].Target.Deployment.ID == owner {
		t.Fatalf("open-breaker owner %s still selected first", owner)
	}
}

// AC-026-01: 250ms TTFT / 120 tok/s stream outranks 1800ms / 12 tok/s.
func TestTPIMP0068ScoringTTFTOutranks(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	// dep_eu_expensive = fast (A); dep_eu_fallback = slow (B).
	for i := 0; i < 8; i++ {
		res.RecordTTFTSample("dep_eu_expensive", 250*time.Millisecond)
		res.RecordTPOTSample("dep_eu_expensive", 1000*time.Millisecond, 250*time.Millisecond, 120, false)
		res.RecordTTFTSample("dep_eu_fallback", 1800*time.Millisecond)
		res.RecordTPOTSample("dep_eu_fallback", 1000*time.Millisecond, 1800*time.Millisecond, 12, false)
	}
	req := base0068Request(fix, cb, "scored-chat")
	cands, rej := res.Resolve(req)
	if rej != nil || len(cands) < 2 {
		t.Fatalf("scored resolve failed: rej=%v cands=%d", rej, len(cands))
	}
	if cands[0].Target.Deployment.ID != "dep_eu_expensive" {
		t.Fatalf("fast verbose dep must rank first, got %s (scores %v/%v)",
			cands[0].Target.Deployment.ID, cands[0].Score, cands[1].Score)
	}
}

// AC-026-02: 2800ms prefill brownout shifts >=80% traffic, keeps >=5% floor.
func TestTPIMP0068ScoringBrownoutFloor(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	for i := 0; i < 10; i++ {
		res.RecordTTFTSample("dep_eu_expensive", 2800*time.Millisecond)
		res.RecordTTFTSample("dep_eu_fallback", 250*time.Millisecond)
	}
	counts := map[string]int{}
	for i := 0; i < 1000; i++ {
		req := base0068Request(fix, cb, "scored-chat")
		cands, rej := res.Resolve(req)
		if rej != nil || len(cands) == 0 {
			t.Fatalf("call %d rej=%v", i, rej)
		}
		counts[cands[0].Target.Deployment.ID]++
	}
	healthy := counts["dep_eu_fallback"]
	sick := counts["dep_eu_expensive"]
	if healthy < 800 {
		t.Fatalf("brownout must shift >=80%% to healthy: healthy=%d sick=%d (%v)", healthy, sick, counts)
	}
	if sick < 50 {
		t.Fatalf("recovery floor >=5%% violated: sick=%d (%v)", sick, counts)
	}
}

// AC-026-03: 1-token client disconnects do not poison TPOT EWMA.
func TestTPIMP0068TPOTPoisonGuard(t *testing.T) {
	t.Parallel()
	res := resolver.New()
	res.RecordTPOTSample("dep_x", 1000*time.Millisecond, 100*time.Millisecond, 120, false)
	_, tpot1, has1 := res.DeploymentTimingStats("dep_x")
	if !has1 {
		t.Fatal("expected TPOT sample recorded")
	}
	// 1-token disconnect + aborted stream must be ignored.
	res.RecordTPOTSample("dep_x", 10*time.Millisecond, 9*time.Millisecond, 1, true)
	_, tpot2, has2 := res.DeploymentTimingStats("dep_x")
	if !has2 || tpot2 != tpot1 {
		t.Fatalf("poison sample mutated TPOT: %v -> %v (has=%v)", tpot1, tpot2, has2)
	}
	res.RecordTPOTSample("dep_y", 10*time.Millisecond, 9*time.Millisecond, 1, false)
	if _, _, hasY := res.DeploymentTimingStats("dep_y"); hasY {
		t.Fatal("1-token sample must not create TPOT EWMA")
	}
}

// AC-030-01: 90 inflight > 64 bursts to cloud EU; drains back at 40 (hysteresis).
func TestTPIMP0068BurstLifecycle(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	req := base0068Request(fix, cb, "burst-chat")
	req.DeploymentSignals = map[string]resolver.DeploymentSignal{
		"dep_onprem": {Inflight: 90},
	}
	cands, rej := res.Resolve(req)
	if rej != nil || len(cands) == 0 {
		t.Fatalf("burst resolve failed: %v", rej)
	}
	if cands[0].Target.Deployment.ID != "dep_eu_fallback" || !cands[0].Burst {
		t.Fatalf("saturated local must burst to cloud EU first with Burst=true, got %+v", cands[0])
	}

	// Hysteresis: 50 is below enter (64) but above exit (40) — latch holds.
	req.DeploymentSignals["dep_onprem"] = resolver.DeploymentSignal{Inflight: 50}
	cands, rej = res.Resolve(req)
	if rej != nil || len(cands) == 0 || cands[0].Target.Deployment.ID != "dep_eu_fallback" {
		t.Fatalf("hysteresis latch must hold burst at inflight=50, got %v rej=%v", cands, rej)
	}

	// Drain at 40: local serves again.
	req.DeploymentSignals["dep_onprem"] = resolver.DeploymentSignal{Inflight: 40}
	cands, rej = res.Resolve(req)
	if rej != nil || len(cands) == 0 || cands[0].Target.Deployment.ID != "dep_onprem" || cands[0].Burst {
		t.Fatalf("drain at inflight=40 must return local first without burst, got %v rej=%v", cands, rej)
	}
}

// AC-030-02: ON_PREM-fenced saturation yields 0 cloud candidates (rejection,
// never silent spill).
func TestTPIMP0068BurstOnPremFence(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	req := base0068Request(fix, cb, "burst-chat")
	req.RequestedDataRegion = "ON_PREM"
	req.DeploymentSignals = map[string]resolver.DeploymentSignal{
		"dep_onprem": {Inflight: 90},
	}
	cands, rej := res.Resolve(req)
	if rej == nil {
		t.Fatalf("ON_PREM saturation must reject, got candidates %v", cands)
	}
	if rej.Code != "local_gpu_saturated_onprem_fenced" || rej.HTTPStatus != 503 {
		t.Fatalf("expected 503 local_gpu_saturated_onprem_fenced, got %+v", rej)
	}
}

// AC-030-03: zero burst budget halts external overflow; local is undisturbed.
func TestTPIMP0068BurstBudgetHalt(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	req := base0068Request(fix, cb, "burst-nobudget-chat")
	req.DeploymentSignals = map[string]resolver.DeploymentSignal{
		"dep_onprem": {Inflight: 90},
	}
	cands, rej := res.Resolve(req)
	if rej == nil || rej.Code != "burst_halted_budget_exhausted" || rej.HTTPStatus != 429 {
		t.Fatalf("expected 429 burst_halted_budget_exhausted, got cands=%v rej=%v", cands, rej)
	}
	// Under saturation threshold the local GPU serves normally (no burst needed).
	req.DeploymentSignals["dep_onprem"] = resolver.DeploymentSignal{Inflight: 10}
	cands, rej = res.Resolve(req)
	if rej != nil || len(cands) == 0 || cands[0].Target.Deployment.ID != "dep_onprem" {
		t.Fatalf("unsaturated local must serve despite zero burst budget: %v rej=%v", cands, rej)
	}
}

// AC-024-02/03: route allowed regions prune; disjoint requested region is a
// 403 residency_conflict with zero egress candidates.
func TestTPIMP0068ResidencyIntersection(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	req := base0068Request(fix, cb, "residency-chat")
	req.RequestedDataRegion = "EU"
	cands, rej := res.Resolve(req)
	if rej != nil || len(cands) == 0 || cands[0].Target.Deployment.DataRegion != "EU" {
		t.Fatalf("EU request must prune ON_PREM: cands=%v rej=%v", cands, rej)
	}

	req.RequestedDataRegion = "US"
	cands, rej = res.Resolve(req)
	if rej == nil || len(cands) != 0 || rej.HTTPStatus != 403 || rej.Code != "residency_conflict" {
		t.Fatalf("disjoint region must be 403 residency_conflict, got cands=%d rej=%+v", len(cands), rej)
	}
}

// QA-1 regression: console payload shape (affinity strategy + scoring
// weights always sent) must still stick — strategy dispatch wins.
func TestTPIMP0068AffinityBeatsScoringConsoleShape(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	prefix := []string{"You are a helpful assistant.", "tool:web_search"}

	var winner string
	for i := 0; i < 15; i++ {
		req := base0068Request(fix, cb, "affinity-scored-chat")
		req.PrefixTexts = prefix
		cands, rej := res.Resolve(req)
		if rej != nil || len(cands) == 0 {
			t.Fatalf("call %d: rej=%v", i, rej)
		}
		if winner == "" {
			winner = cands[0].Target.Deployment.ID
		}
		if cands[0].Target.Deployment.ID != winner {
			t.Fatalf("call %d: affinity+scoring route drifted %s -> %s (scoring must not preempt affinity dispatch)", i, winner, cands[0].Target.Deployment.ID)
		}
		if cands[0].AffinityKey == "" {
			t.Fatalf("call %d: affinity key missing on affinity strategy", i)
		}
	}
}

// QA-5: policy-fence disjoint (route contains requested, policy does not)
// is also a monotonic-intersection-empty 403 residency_conflict.
func TestTPIMP0068ResidencyPolicyDisjoint403(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	seedTPIMP0068(t, fix)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	req := base0068Request(fix, cb, "residency-chat")
	req.RequestedDataRegion = "EU"
	us := "US"
	req.EffectivePolicy = policyengine.EffectivePolicy{
		HasAllowedDataRegions: true,
		AllowedDataRegions:    []string{us},
	}
	cands, rej := res.Resolve(req)
	if rej == nil || rej.HTTPStatus != 403 || rej.Code != "residency_conflict" || len(cands) != 0 {
		t.Fatalf("policy-disjoint must be 403 residency_conflict, got cands=%d rej=%+v", len(cands), rej)
	}
}
