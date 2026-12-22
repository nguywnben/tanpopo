// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver_test

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
)

// CR Optional (cycle 2): canary bucket semantics are pinned, not just
// existence — the bucket for a fixed identity equals an independently
// recomputed FNV-1a bucket, activity follows bucket < weight_bps, and
// the active fraction over many identities approximates the weight.
func TestTPIMP0069CanaryBucketSemantics(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	dyn := &resolver.DynamicRoutingConfig{Canary: &resolver.CanaryRoutingConfig{
		WeightBPS: 500, DeploymentIDs: []string{"dep_eu_cheap"},
	}}

	expectedBucket := func(requestID string) int {
		h := fnv.New64a()
		_, _ = h.Write([]byte(fix.orgID + "|" + fix.prjID + "|prod-assistant|" + requestID))
		return int(h.Sum64() % 10000)
	}
	for _, id := range []string{"req-fixed-a", "req-fixed-b", "req-canary-7", "req-0069"} {
		req := dyn0069Request(fix, cb)
		req.RequestID = id
		req.DynamicRouting = dyn
		exp := res.Explain(req)
		want := expectedBucket(id)
		if exp.CanaryBucketBPS != want {
			t.Fatalf("id %s: bucket=%d, want independently recomputed %d", id, exp.CanaryBucketBPS, want)
		}
		if exp.CanaryActive != (want < 500) {
			t.Fatalf("id %s: active=%v bucket=%d, want active == (bucket < 500)", id, exp.CanaryActive, want)
		}
	}

	active := 0
	const n = 1000
	for i := 0; i < n; i++ {
		req := dyn0069Request(fix, cb)
		req.RequestID = fmt.Sprintf("req-dist-%d", i)
		req.DynamicRouting = dyn
		if res.Explain(req).CanaryActive {
			active++
		}
	}
	frac := float64(active) / float64(n)
	if frac < 0.02 || frac > 0.09 {
		t.Fatalf("canary active fraction over %d identities = %.3f (%d), want roughly 0.05", n, frac, active)
	}
}

// SA M-1 regression: with a server-minted CanarySeed set, varying the
// client-honored RequestID cannot change the canary side — the bucket
// derives from the seed alone.
func TestTPIMP0069CanarySeedIgnoresRequestID(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	dyn := &resolver.DynamicRoutingConfig{Canary: &resolver.CanaryRoutingConfig{
		WeightBPS: 500, DeploymentIDs: []string{"dep_eu_cheap"},
	}}

	const seed = "server-minted-seed-0069"
	h := fnv.New64a()
	_, _ = h.Write([]byte(fix.orgID + "|" + fix.prjID + "|prod-assistant|" + seed))
	wantBucket := int(h.Sum64() % 10000)

	for i := 0; i < 50; i++ {
		req := dyn0069Request(fix, cb)
		req.RequestID = fmt.Sprintf("req-grind-%d", i)
		req.CanarySeed = seed
		req.DynamicRouting = dyn
		exp := res.Explain(req)
		if exp.CanaryBucketBPS != wantBucket {
			t.Fatalf("grind %d: bucket=%d, want seed-derived %d (RequestID must not seed)", i, exp.CanaryBucketBPS, wantBucket)
		}
		if exp.CanaryActive != (wantBucket < 500) {
			t.Fatalf("grind %d: active=%v, want %v for seed bucket %d", i, exp.CanaryActive, wantBucket < 500, wantBucket)
		}
	}
}

func dyn0069Request(fix *routingFixture, cb *breaker.CircuitBreaker) resolver.ResolveRequest {
	req := base0068Request(fix, cb, "prod-assistant")
	req.RequestID = "req-0069"
	return req
}

// AC-027-01 (token bracket): >= 8k estimated input tokens route to the
// cheap deployment via RouteRule.When; below the bracket the builtin
// priority order wins untouched. Invalid expressions fail closed.
func TestTPIMP0069ConditionalTokenBracket(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	dyn := &resolver.DynamicRoutingConfig{Conditional: []resolver.ConditionalRouteRule{
		{When: "request.estimated_input_tokens >= 8000", DeploymentIDs: []string{"dep_eu_cheap"}},
	}}

	big := dyn0069Request(fix, cb)
	big.EstimatedInputTokens = 9000
	big.DynamicRouting = dyn
	cands, rej := res.Resolve(big)
	if rej != nil || len(cands) == 0 || cands[0].Target.Deployment.ID != "dep_eu_cheap" {
		t.Fatalf("big bracket: rej=%v cands=%v", rej, cands)
	}
	exp := res.Explain(big)
	if exp.ConditionalRuleIndex == nil || *exp.ConditionalRuleIndex != 0 {
		t.Fatalf("explain conditional index = %v, want 0", exp.ConditionalRuleIndex)
	}
	if len(exp.SelectedCandidatesOrdered) == 0 || exp.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_cheap" {
		t.Fatalf("explain winner = %+v, want dep_eu_cheap", exp.SelectedCandidatesOrdered)
	}

	small := dyn0069Request(fix, cb)
	small.DynamicRouting = dyn
	expSmall := res.Explain(small)
	if expSmall.ConditionalRuleIndex != nil {
		t.Fatalf("small bracket: conditional index = %v, want nil", *expSmall.ConditionalRuleIndex)
	}
	if len(expSmall.SelectedCandidatesOrdered) == 0 || expSmall.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_expensive" {
		t.Fatalf("small bracket winner = %+v, want dep_eu_expensive", expSmall.SelectedCandidatesOrdered)
	}

	bad := dyn0069Request(fix, cb)
	bad.DynamicRouting = &resolver.DynamicRoutingConfig{Conditional: []resolver.ConditionalRouteRule{
		{When: "request.estimated_input_tokens >>> 3", DeploymentIDs: []string{"dep_eu_cheap"}},
	}}
	_, rejBad := res.Resolve(bad)
	if rejBad == nil || rejBad.Code != "invalid_routing_expression" || rejBad.HTTPStatus != 422 {
		t.Fatalf("invalid expr: rej=%+v, want 422 invalid_routing_expression", rejBad)
	}
}

// AC-027-01 (5% sticky canary): the same request identity always lands
// in the same bucket; canary-bucket requests prefer the canary
// deployment, everyone else keeps builtin order. Explain == Live.
func TestTPIMP0069CanaryStickySplit(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	dyn := &resolver.DynamicRoutingConfig{Canary: &resolver.CanaryRoutingConfig{
		WeightBPS: 500, DeploymentIDs: []string{"dep_eu_cheap"},
	}}

	findID := func(wantCanary bool) (string, resolver.ExplainResult) {
		t.Helper()
		for i := 0; i < 5000; i++ {
			req := dyn0069Request(fix, cb)
			req.RequestID = fmt.Sprintf("req-canary-%d", i)
			req.DynamicRouting = dyn
			exp := res.Explain(req)
			if exp.CanaryActive == wantCanary {
				return req.RequestID, exp
			}
		}
		t.Fatalf("no request ID found for canaryActive=%v", wantCanary)
		return "", resolver.ExplainResult{}
	}

	canaryID, expC := findID(true)
	if len(expC.SelectedCandidatesOrdered) == 0 || expC.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_cheap" {
		t.Fatalf("canary winner = %+v, want dep_eu_cheap", expC.SelectedCandidatesOrdered)
	}
	// Stickiness: same identity, live path selects identically.
	req := dyn0069Request(fix, cb)
	req.RequestID = canaryID
	req.DynamicRouting = dyn
	cands, rej := res.Resolve(req)
	if rej != nil || cands[0].Target.Deployment.ID != "dep_eu_cheap" {
		t.Fatalf("canary sticky live: rej=%v winner=%v", rej, cands[0].Target.Deployment.ID)
	}

	_, expN := findID(false)
	if len(expN.SelectedCandidatesOrdered) == 0 || expN.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_expensive" {
		t.Fatalf("non-canary winner = %+v, want dep_eu_expensive", expN.SelectedCandidatesOrdered)
	}
}

// AC-027-02/03/04: shadow planning states — planned under budget,
// capped at 5,000,000 micro-USD, skipped for mutating requests, and
// skipped when the shadow deployment is not a compliant survivor.
func TestTPIMP0069ShadowPlan(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	dyn := &resolver.DynamicRoutingConfig{Shadow: &resolver.ShadowRoutingConfig{
		DeploymentID: "dep_eu_fallback", BudgetCapMicros: 5_000_000,
	}}

	req := dyn0069Request(fix, cb)
	req.DynamicRouting = dyn
	exp := res.Explain(req)
	if exp.Shadow == nil || exp.Shadow.State != resolver.ShadowStatePlanned {
		t.Fatalf("shadow plan = %+v, want PLANNED", exp.Shadow)
	}
	// CR Required (cycle 2): no phantom spend — a successful live
	// Resolve charges nothing while duplicate dispatch is residual;
	// the latch moves only via RecordShadowSpend from a real dispatch.
	if _, rej := res.Resolve(req); rej != nil {
		t.Fatalf("live resolve for shadow spend check: %v", rej)
	}
	if exp2 := res.Explain(req); exp2.Shadow == nil || exp2.Shadow.BudgetSpentMicros != 0 {
		t.Fatalf("shadow spend after live resolve = %+v, want 0 spent", exp2.Shadow)
	}

	mut := dyn0069Request(fix, cb)
	mut.DynamicRouting = dyn
	mut.Mutating = true
	expMut := res.Explain(mut)
	if expMut.Shadow == nil || expMut.Shadow.State != resolver.ShadowStateSkippedMutating ||
		expMut.Shadow.ReasonCode != "shadow_skipped_mutating_request" {
		t.Fatalf("mutating shadow = %+v, want SKIPPED_MUTATING_REQUEST", expMut.Shadow)
	}

	// Exhaust the 5,000,000 micro-USD cap: auto-halt, primary unaffected.
	key := resolver.ShadowRouteKey(fix.orgID, fix.envID, "prod-assistant")
	res.RecordShadowSpend(key, 5_000_000)
	expCap := res.Explain(req)
	if expCap.Shadow == nil || expCap.Shadow.State != resolver.ShadowStatePausedBudgetExhausted {
		t.Fatalf("capped shadow = %+v, want SHADOW_PAUSED_BUDGET_EXHAUSTED", expCap.Shadow)
	}
	if _, rej := res.Resolve(req); rej != nil {
		t.Fatalf("primary affected by shadow cap: rej=%v", rej)
	}

	// Shadow deployment outside the compliant survivor set is blocked.
	notCompliant := dyn0069Request(fix, cb)
	notCompliant.DynamicRouting = &resolver.DynamicRoutingConfig{Shadow: &resolver.ShadowRoutingConfig{
		DeploymentID: "dep_onprem", BudgetCapMicros: 1000,
	}}
	// Fresh resolver: the route budget latch above is already exhausted.
	expNC := resolver.New().Explain(notCompliant)
	if expNC.Shadow == nil || expNC.Shadow.State != resolver.ShadowStateSkippedNotCompliant {
		t.Fatalf("non-compliant shadow = %+v, want SKIPPED_NOT_COMPLIANT", expNC.Shadow)
	}
}

type fixedScorer struct {
	out port.ScoreCandidatesOutput
	err error
}

func (s fixedScorer) ScoreCandidates(_ context.Context, _ port.ScoreCandidatesInput) (port.ScoreCandidatesOutput, error) {
	return s.out, s.err
}

type slowScorer struct{}

// ScoreCandidates blocks until the host deadline fires — deterministic
// under load (a timer-based sleep races the 1 ms cap when both become
// ready under scheduling pressure).
func (slowScorer) ScoreCandidates(ctx context.Context, _ port.ScoreCandidatesInput) (port.ScoreCandidatesOutput, error) {
	<-ctx.Done()
	return port.ScoreCandidatesOutput{}, ctx.Err()
}

// lateScorer ignores ctx and returns a valid-but-late ranking; the host
// must still fail open with fuel_deadline_exceeded (AC-028-03).
type lateScorer struct{}

func (lateScorer) ScoreCandidates(ctx context.Context, in port.ScoreCandidatesInput) (port.ScoreCandidatesOutput, error) {
	<-ctx.Done()
	// Deliberately swallow the deadline and return a ranking.
	return port.ScoreCandidatesOutput{RankedCandidates: []port.ScoredCandidate{
		{DeploymentID: in.GovernanceApprovedCandidates[len(in.GovernanceApprovedCandidates)-1].DeploymentID, ScoreMillipoints: 1000},
	}}, nil
}

// AC-028-01/02/03: identical plugin ranking in Explain and Live;
// unapproved (pruned) targets rejected to the builtin fallback; a
// plugin exceeding the <=1 ms fuel cap falls back with 0 caller-visible
// errors. Unwired scorer also fails open to the builtin ranker.
func TestTPIMP0069RoutingPlugin(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	dyn := &resolver.DynamicRoutingConfig{Plugin: &resolver.RoutingPluginConfig{ExtensionID: "ext-route-1"}}

	// Plugin promotes cheap over the builtin priority winner.
	req := dyn0069Request(fix, cb)
	req.DynamicRouting = dyn
	req.RoutingScorer = fixedScorer{out: port.ScoreCandidatesOutput{RankedCandidates: []port.ScoredCandidate{
		{DeploymentID: "dep_eu_cheap", ScoreMillipoints: 900},
		{DeploymentID: "dep_eu_expensive", ScoreMillipoints: 100},
	}}}
	cands, rej := res.Resolve(req)
	if rej != nil || cands[0].Target.Deployment.ID != "dep_eu_cheap" {
		t.Fatalf("plugin live winner: rej=%v cands=%v", rej, cands)
	}
	exp := res.Explain(req)
	if exp.RoutingPluginFallback != "" || exp.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_cheap" {
		t.Fatalf("plugin explain: fallback=%q winner=%+v", exp.RoutingPluginFallback, exp.SelectedCandidatesOrdered)
	}

	// Plugin returns an unapproved/pruned target: reject wholesale.
	reqBad := dyn0069Request(fix, cb)
	reqBad.DynamicRouting = dyn
	reqBad.RoutingScorer = fixedScorer{out: port.ScoreCandidatesOutput{RankedCandidates: []port.ScoredCandidate{
		{DeploymentID: "dep_pruned_us", ScoreMillipoints: 1000},
	}}}
	expBad := res.Explain(reqBad)
	if expBad.RoutingPluginFallback != "unapproved_candidate_rejected" {
		t.Fatalf("pruned plugin fallback = %q, want unapproved_candidate_rejected", expBad.RoutingPluginFallback)
	}
	if expBad.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_expensive" {
		t.Fatalf("pruned plugin winner = %+v, want builtin dep_eu_expensive", expBad.SelectedCandidatesOrdered)
	}

	// Slow plugin hits the fuel deadline: builtin order, no 5xx.
	reqSlow := dyn0069Request(fix, cb)
	reqSlow.DynamicRouting = dyn
	reqSlow.RoutingScorer = slowScorer{}
	candsSlow, rejSlow := res.Resolve(reqSlow)
	if rejSlow != nil || candsSlow[0].Target.Deployment.ID != "dep_eu_expensive" {
		t.Fatalf("slow plugin: rej=%v winner=%v", rejSlow, candsSlow[0].Target.Deployment.ID)
	}
	if fb := res.Explain(reqSlow).RoutingPluginFallback; fb != "fuel_deadline_exceeded" {
		t.Fatalf("slow plugin fallback = %q, want fuel_deadline_exceeded", fb)
	}

	// Late scorer ignoring ctx: host post-check still fails open.
	reqLate := dyn0069Request(fix, cb)
	reqLate.DynamicRouting = dyn
	reqLate.RoutingScorer = lateScorer{}
	candsLate, rejLate := res.Resolve(reqLate)
	if rejLate != nil || candsLate[0].Target.Deployment.ID != "dep_eu_expensive" {
		t.Fatalf("late plugin: rej=%v winner=%v, want builtin dep_eu_expensive", rejLate, candsLate[0].Target.Deployment.ID)
	}
	if fb := res.Explain(reqLate).RoutingPluginFallback; fb != "fuel_deadline_exceeded" {
		t.Fatalf("late plugin fallback = %q, want fuel_deadline_exceeded", fb)
	}

	// Unwired scorer: FAIL_OPEN_TO_CORE_SCORER.
	reqUnwired := dyn0069Request(fix, cb)
	reqUnwired.DynamicRouting = dyn
	if fb := res.Explain(reqUnwired).RoutingPluginFallback; fb != "plugin_unwired" {
		t.Fatalf("unwired plugin fallback = %q, want plugin_unwired", fb)
	}
}

// AC-029-01/02 (resolver half): Tier-1 primary vs Tier-k fallback
// capability warnings are computed by the shared kernel — dep_eu_cheap
// lacks strict_json_schema/tool_calling that the expensive primary has,
// so it carries a FALLBACK warning while dep_eu_fallback (full parity)
// carries none. Live and Explain select identically.
func TestTPIMP0069CapabilityWarningsEquivalence(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	req := dyn0069Request(fix, cb)
	exp := res.Explain(req)
	if len(exp.SelectedCandidatesOrdered) < 3 {
		t.Fatalf("expected >=3 selected candidates, got %+v", exp.SelectedCandidatesOrdered)
	}
	byID := map[string]resolver.ExplainSelectedCandidate{}
	for _, c := range exp.SelectedCandidatesOrdered {
		byID[c.DeploymentID] = c
	}
	if exp.SelectedCandidatesOrdered[0].DeploymentID != "dep_eu_expensive" {
		t.Fatalf("primary = %s, want dep_eu_expensive", exp.SelectedCandidatesOrdered[0].DeploymentID)
	}
	cheapWarnings := byID["dep_eu_cheap"].CapabilityWarnings
	hasCap := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	if !hasCap(cheapWarnings, "strict_json_schema") || !hasCap(cheapWarnings, "tool_calling") {
		t.Fatalf("dep_eu_cheap warnings = %v, want strict_json_schema+tool_calling gaps", cheapWarnings)
	}
	if w := byID["dep_eu_fallback"].CapabilityWarnings; len(w) != 0 {
		t.Fatalf("dep_eu_fallback warnings = %v, want none (full parity)", w)
	}
	foundTier := false
	for _, w := range exp.CapabilityWarnings {
		if w.DeploymentID == "dep_eu_cheap" && w.Tier == resolver.CapabilityTierFallback {
			foundTier = true
		}
	}
	if !foundTier {
		t.Fatalf("capability_warnings = %+v, want FALLBACK tier entry for dep_eu_cheap", exp.CapabilityWarnings)
	}

	// AC-029-01 shape: open breaker on the primary prunes it identically
	// in Explain and Live.
	for i := 0; i < 4; i++ {
		cb.RecordOutcome("dep_eu_expensive", breaker.AttemptOutcome{Kind: breaker.OutcomeSystemFault})
	}
	exp2 := res.Explain(req)
	cands2, rej2 := res.Resolve(req)
	if rej2 != nil || len(cands2) == 0 {
		t.Fatalf("live after breaker trip: rej=%v", rej2)
	}
	if exp2.SelectedCandidatesOrdered[0].DeploymentID != cands2[0].Target.Deployment.ID {
		t.Fatalf("explain %s != live %s after breaker trip",
			exp2.SelectedCandidatesOrdered[0].DeploymentID, cands2[0].Target.Deployment.ID)
	}
}

// AC-031-01/02 (resolver half): STRICT rejects cross-dialect targets;
// STRICT_BIJECTIVE admits them flagged DialectTranslated, but required
// capabilities still hard-filter (CT-08: cheap lacks strict_json_schema
// and must never silently serve a strict-json request). Unknown
// policies fail closed with capability_unsupported.
func TestTPIMP0069CrossDialectTranslation(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()

	strictReq := dyn0069Request(fix, cb)
	strictReq.Dialect = "anthropic"
	if _, rej := res.Resolve(strictReq); rej == nil {
		t.Fatalf("STRICT cross-dialect: expected rejection, got success")
	}

	bijReq := dyn0069Request(fix, cb)
	bijReq.Dialect = "anthropic"
	bijReq.DynamicRouting = &resolver.DynamicRoutingConfig{TranslationPolicy: resolver.TranslationStrictBijective}
	cands, rej := res.Resolve(bijReq)
	if rej != nil || len(cands) == 0 || !cands[0].DialectTranslated {
		t.Fatalf("STRICT_BIJECTIVE: rej=%v cands=%v", rej, cands)
	}
	exp := res.Explain(bijReq)
	if len(exp.TranslatedDeployments) == 0 {
		t.Fatalf("explain translated_deployments empty, want cross-dialect admissions named")
	}

	// Zero-silent-downgrade: strict_json_schema required -> cheap out.
	downgradeReq := dyn0069Request(fix, cb)
	downgradeReq.Dialect = "anthropic"
	downgradeReq.RequiredCapabilities = []string{"strict_json_schema"}
	downgradeReq.DynamicRouting = &resolver.DynamicRoutingConfig{TranslationPolicy: resolver.TranslationStrictBijective}
	candsD, rejD := res.Resolve(downgradeReq)
	if rejD != nil {
		t.Fatalf("downgrade-guard resolve: rej=%v", rejD)
	}
	for _, c := range candsD {
		if c.Target.Deployment.ID == "dep_eu_cheap" {
			t.Fatalf("dep_eu_cheap (no strict_json_schema) admitted under translation: silent downgrade")
		}
	}

	badPolicy := dyn0069Request(fix, cb)
	badPolicy.DynamicRouting = &resolver.DynamicRoutingConfig{TranslationPolicy: "BEST_EFFORT"}
	_, rejBad := res.Resolve(badPolicy)
	if rejBad == nil || rejBad.Code != "capability_unsupported" || rejBad.HTTPStatus != 400 {
		t.Fatalf("unknown policy: rej=%+v, want 400 capability_unsupported", rejBad)
	}
}

// Persisted snapshot config: a route whose routing_config_json carries
// the conditional section resolves identically without any explicit
// request-level DynamicRouting (snapshot is the carrier, item 1).
func TestTPIMP0069PersistedSnapshotConditional(t *testing.T) {
	t.Parallel()
	fix := setupRoutingFixture(t)
	ctx := context.Background()
	now := fix.clk.Now().UnixMilli()
	db := fix.st.RawDB()
	if _, err := db.ExecContext(ctx, `INSERT INTO route_policies (id, org_id, project_id, env_id, route_slug, strategy, max_failover_hops, required_region, routing_config_json, version, created_at_ms, updated_at_ms) VALUES
		('rte_dyn69', ?, ?, ?, 'dyn69-chat', 'PRIORITY_FAILOVER', 3, NULL, '{"conditional":[{"when":"request.estimated_input_tokens >= 8000","deployment_ids":["dep_eu_cheap"]}],"translation_policy":"STRICT_BIJECTIVE"}', 1, ?, ?)`,
		fix.orgID, fix.prjID, fix.envID, now, now); err != nil {
		t.Fatalf("seed dyn69 route: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight) VALUES
		(?, 'rte_dyn69', 'dep_eu_expensive', 1, 100), (?, 'rte_dyn69', 'dep_eu_cheap', 2, 100)`,
		fix.orgID, fix.orgID); err != nil {
		t.Fatalf("seed dyn69 targets: %v", err)
	}
	if err := fix.mgr.Refresh(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	cb := breaker.New(breaker.Config{Now: func() time.Time { return fix.clk.Now() }})
	res := resolver.New()
	req := base0068Request(fix, cb, "dyn69-chat")
	req.EstimatedInputTokens = 9000
	cands, rej := res.Resolve(req)
	if rej != nil || len(cands) == 0 || cands[0].Target.Deployment.ID != "dep_eu_cheap" {
		t.Fatalf("persisted conditional: rej=%v cands=%v", rej, cands)
	}
	if idx := res.Explain(req); idx.ConditionalRuleIndex == nil || *idx.ConditionalRuleIndex != 0 {
		t.Fatalf("persisted conditional index = %v, want 0", idx.ConditionalRuleIndex)
	}
}

// Write-time validation sentinels (admin 422 mapping): invalid
// expression, out-of-range canary weights, unbudgeted shadow, bad
// plugin fallback strategy.
func TestTPIMP0069ValidateDynamicRoutingConfig(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  *resolver.DynamicRoutingConfig
		want error
	}{
		{"nil ok", nil, nil},
		{"empty ok", &resolver.DynamicRoutingConfig{}, nil},
		{"bad expr", &resolver.DynamicRoutingConfig{Conditional: []resolver.ConditionalRouteRule{
			{When: "request.stream &&&", DeploymentIDs: []string{"dep_x"}}}}, resolver.ErrInvalidRoutingExpression},
		{"canary bps range", &resolver.DynamicRoutingConfig{Canary: &resolver.CanaryRoutingConfig{
			WeightBPS: 10001, DeploymentIDs: []string{"dep_x"}}}, resolver.ErrInvalidCanaryWeights},
		{"canary no targets", &resolver.DynamicRoutingConfig{Canary: &resolver.CanaryRoutingConfig{
			WeightBPS: 500}}, resolver.ErrInvalidCanaryWeights},
		{"shadow unbudgeted", &resolver.DynamicRoutingConfig{Shadow: &resolver.ShadowRoutingConfig{
			DeploymentID: "dep_x"}}, resolver.ErrShadowBudgetRequired},
		{"plugin bad fallback", &resolver.DynamicRoutingConfig{Plugin: &resolver.RoutingPluginConfig{
			ExtensionID: "e1", FallbackStrategy: "MAGIC"}}, resolver.ErrInvalidStrategyConfig},
		{"plugin no id", &resolver.DynamicRoutingConfig{Plugin: &resolver.RoutingPluginConfig{}},
			resolver.ErrInvalidStrategyConfig},
		{"bad translation policy", &resolver.DynamicRoutingConfig{TranslationPolicy: "YOLO"},
			resolver.ErrInvalidStrategyConfig},
	}
	for _, tc := range cases {
		err := resolver.ValidateDynamicRoutingConfig(tc.cfg)
		if tc.want == nil && err != nil {
			t.Errorf("%s: err=%v, want nil", tc.name, err)
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("%s: err=%v, want %v", tc.name, err, tc.want)
		}
	}
}
