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
