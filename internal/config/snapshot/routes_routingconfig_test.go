// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package snapshot_test

import (
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
)

// TP-IMP-0068: routing_config_json parsing is fail-closed and the route
// residency fence prefers the configured list with legacy required_region
// fallback.
func TestRoutingConfigParseStrictAndRegions(t *testing.T) {
	t.Parallel()

	cfg, err := snapshot.ParseRoutingConfigJSONStrict(`{"allowed_data_regions":["eu"," ON_PREM ","EU"],"burst":{"max_inflight_requests":64,"exit_hysteresis_milli":625}}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(cfg.AllowedDataRegions) != 2 || cfg.AllowedDataRegions[0] != "EU" || cfg.AllowedDataRegions[1] != "ON_PREM" {
		t.Fatalf("regions = %v, want [EU ON_PREM] normalized+deduped", cfg.AllowedDataRegions)
	}
	if cfg.Burst.MaxInflightRequests != 64 || cfg.Burst.ExitHysteresisMilli != 625 {
		t.Fatalf("burst = %+v", cfg.Burst)
	}

	if _, err := snapshot.ParseRoutingConfigJSONStrict(`{"burst":{}} trailing`); err == nil {
		t.Fatal("trailing data must fail closed")
	}
	if _, err := snapshot.ParseRoutingConfigJSONStrict(`["not-an-object"]`); err == nil {
		t.Fatal("non-object document must fail closed")
	}
	empty, err := snapshot.ParseRoutingConfigJSONStrict("")
	if err != nil || empty.HasScoring() {
		t.Fatalf("empty doc = %+v err=%v", empty, err)
	}
	zeroJSON, err := snapshot.MarshalRoutingConfigJSON(snapshot.RoutingConfig{})
	if err != nil || zeroJSON != "{}" {
		t.Fatalf("zero marshal = %q err=%v", zeroJSON, err)
	}

	eu := "EU"
	legacy := &snapshot.RoutePolicyView{RequiredRegion: &eu}
	if got := legacy.AllowedRegions(); len(got) != 1 || got[0] != "EU" {
		t.Fatalf("legacy fallback = %v", got)
	}
	configured := &snapshot.RoutePolicyView{
		RequiredRegion: &eu,
		RoutingConfig:  snapshot.RoutingConfig{AllowedDataRegions: []string{"EU", "ON_PREM"}},
	}
	if got := configured.AllowedRegions(); len(got) != 2 {
		t.Fatalf("configured fence = %v", got)
	}
	if got := (&snapshot.RoutePolicyView{}).AllowedRegions(); got != nil {
		t.Fatalf("unfenced route = %v, want nil", got)
	}
}

// TP-IMP-0069: DOM-04 Part 2 sections round-trip through
// routing_config_json, legacy documents still decode, and Clone is a
// true deep copy of the dynamic sections.
func TestRoutingConfigDynamicSections(t *testing.T) {
	t.Parallel()

	legacy, err := snapshot.ParseRoutingConfigJSONStrict(`{"burst":{"max_inflight_requests":64}}`)
	if err != nil {
		t.Fatalf("legacy parse: %v", err)
	}
	if legacy.HasDynamic() {
		t.Fatalf("legacy doc HasDynamic = true, want false")
	}

	raw := `{"conditional":[{"when":"request.estimated_input_tokens >= 8000","deployment_ids":["dep_big"]}],` +
		`"canary":{"weight_bps":500,"deployment_ids":["dep_canary"]},` +
		`"shadow":{"deployment_id":"dep_shadow","budget_cap_micros":5000000},` +
		`"routing_plugin":{"extension_id":"ext_route_1","fallback_builtin_strategy":"PRIORITY_FAILOVER","strategy_config_json":"{}"},` +
		`"translation_policy":"STRICT_BIJECTIVE"}`
	cfg, err := snapshot.ParseRoutingConfigJSONStrict(raw)
	if err != nil {
		t.Fatalf("dynamic parse: %v", err)
	}
	if !cfg.HasDynamic() || len(cfg.Conditional) != 1 || cfg.Canary == nil || cfg.Canary.WeightBPS != 500 ||
		cfg.Shadow == nil || cfg.Shadow.BudgetCapMicros != 5_000_000 ||
		cfg.RoutingPlugin == nil || cfg.RoutingPlugin.ExtensionID != "ext_route_1" ||
		cfg.TranslationPolicy != "STRICT_BIJECTIVE" {
		t.Fatalf("dynamic cfg = %+v", cfg)
	}

	marshaled, err := snapshot.MarshalRoutingConfigJSON(cfg)
	if err != nil {
		t.Fatalf("dynamic marshal: %v", err)
	}
	roundTrip, err := snapshot.ParseRoutingConfigJSONStrict(marshaled)
	if err != nil || !roundTrip.HasDynamic() || roundTrip.Shadow.BudgetCapMicros != 5_000_000 {
		t.Fatalf("round trip = %+v err=%v", roundTrip, err)
	}

	clone := cfg.Clone()
	clone.Conditional[0].DeploymentIDs[0] = "dep_mutated"
	clone.Canary.DeploymentIDs[0] = "dep_mutated"
	clone.Shadow.BudgetCapMicros = 1
	if cfg.Conditional[0].DeploymentIDs[0] != "dep_big" || cfg.Canary.DeploymentIDs[0] != "dep_canary" ||
		cfg.Shadow.BudgetCapMicros != 5_000_000 {
		t.Fatalf("clone leaked into original: %+v", cfg)
	}
}
