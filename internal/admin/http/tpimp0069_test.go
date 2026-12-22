// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http"
	"strings"
	"testing"
)

// TP-IMP-0069 (DOM-04 Part 2) HTTP coverage: dynamic routing sections
// persist and round-trip, canonical 422/400 codes fire fail-closed, and
// canary promote/abort endpoints enforce If-Match + audit semantics.
func TestTPIMP0069DynamicRoutingHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP69 Routing Org", "tp69-proj")
	dep := tp68SeedActiveDeployment(t, h, boot, ownerCookie, tp64Upstream(t, "tp69-up").URL)

	targets := []map[string]any{{"deployment_id": dep.ID, "priority_order": 1, "weight": 100}}
	makeBody := func(slug string) map[string]any {
		return map[string]any{
			"env_id":               boot.EnvID,
			"slug":                 slug,
			"strategy":             "PRIORITY_FAILOVER",
			"allowed_data_regions": []string{"US"},
			"targets":              targets,
		}
	}

	// Full Part 2 section set persists and echoes.
	body := makeBody("tp69-dynamic")
	body["conditional_rules"] = []map[string]any{{
		"when":           "request.estimated_input_tokens >= 8000",
		"deployment_ids": []string{dep.ID},
	}}
	body["canary_config"] = map[string]any{"weight_bps": 500, "deployment_ids": []string{dep.ID}}
	body["shadow_config"] = map[string]any{"deployment_id": dep.ID, "budget_cap_micros": 5_000_000}
	body["translation_policy"] = "STRICT_BIJECTIVE"
	rec := tp68PostRoute(t, h, boot, ownerCookie, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create dynamic route code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created routeResourceDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &created)
	if len(created.ConditionalRules) != 1 || created.CanaryConfig == nil || created.CanaryConfig.WeightBPS != 500 ||
		created.ShadowConfig == nil || created.ShadowConfig.BudgetCapMicros != 5_000_000 ||
		created.TranslationPolicy != "STRICT_BIJECTIVE" {
		t.Fatalf("dynamic echo = %+v", created)
	}

	// Canonical validation codes, fail-closed.
	cases := []struct {
		name string
		mut  func(map[string]any)
		code int
		want string
	}{
		{"bad expr", func(b map[string]any) {
			b["conditional_rules"] = []map[string]any{{"when": "request.stream &&&", "deployment_ids": []string{dep.ID}}}
		}, http.StatusUnprocessableEntity, "invalid_routing_expression"},
		{"rule dep not target", func(b map[string]any) {
			b["conditional_rules"] = []map[string]any{{"when": "request.stream == true", "deployment_ids": []string{"dep_missing"}}}
		}, http.StatusUnprocessableEntity, "invalid_routing_expression"},
		{"canary bps range", func(b map[string]any) {
			b["canary_config"] = map[string]any{"weight_bps": 10001, "deployment_ids": []string{dep.ID}}
		}, http.StatusUnprocessableEntity, "invalid_canary_weights"},
		{"shadow unbudgeted", func(b map[string]any) {
			b["shadow_config"] = map[string]any{"deployment_id": dep.ID, "budget_cap_micros": 0}
		}, http.StatusUnprocessableEntity, "shadow_budget_required"},
		{"plugin unknown ext", func(b map[string]any) {
			b["routing_plugin"] = map[string]any{"extension_id": "ins_missing00000000000000001"}
		}, http.StatusUnprocessableEntity, "forbidden_routing_plugin_capability"},
		{"plugin bad fallback", func(b map[string]any) {
			b["routing_plugin"] = map[string]any{"extension_id": "ins_missing00000000000000001", "fallback_builtin_strategy": "MAGIC"}
		}, http.StatusUnprocessableEntity, "invalid_strategy_config"},
		{"bad translation policy", func(b map[string]any) {
			b["translation_policy"] = "BEST_EFFORT"
		}, http.StatusBadRequest, "capability_unsupported"},
	}
	for _, tc := range cases {
		b := makeBody("tp69-invalid")
		tc.mut(b)
		rec := tp68PostRoute(t, h, boot, ownerCookie, b)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s: expected %d %s, got code=%d body=%s", tc.name, tc.code, tc.want, rec.Code, rec.Body.String())
		}
	}

	// Promote-canary retires the split and bumps the version.
	recPromote := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+created.ID+":promote-canary", ownerCookie, boot.CSRFToken, `"v1"`, nil)
	if recPromote.Code != http.StatusOK {
		t.Fatalf("promote-canary code=%d body=%s", recPromote.Code, recPromote.Body.String())
	}
	var promoted routeResourceDTO
	mustDecodeJSON(t, recPromote.Body.Bytes(), &promoted)
	if promoted.CanaryConfig != nil || promoted.Version != 2 {
		t.Fatalf("promoted = %+v, want canary retired at version 2", promoted)
	}

	// Second promote without an active canary fails closed 422.
	recAgain := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+created.ID+":promote-canary", ownerCookie, boot.CSRFToken, `"v2"`, nil)
	if recAgain.Code != http.StatusUnprocessableEntity || !strings.Contains(recAgain.Body.String(), "invalid_canary_weights") {
		t.Fatalf("second promote code=%d body=%s, want 422 invalid_canary_weights", recAgain.Code, recAgain.Body.String())
	}

	// Abort on a fresh canary route whose only target is the canary
	// deployment is refused (would leave zero targets).
	abortBody := makeBody("tp69-abort")
	abortBody["canary_config"] = map[string]any{"weight_bps": 500, "deployment_ids": []string{dep.ID}}
	recAbortCreate := tp68PostRoute(t, h, boot, ownerCookie, abortBody)
	if recAbortCreate.Code != http.StatusCreated {
		t.Fatalf("create abort route code=%d body=%s", recAbortCreate.Code, recAbortCreate.Body.String())
	}
	var abortRoute routeResourceDTO
	mustDecodeJSON(t, recAbortCreate.Body.Bytes(), &abortRoute)
	recAbort := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+abortRoute.ID+":abort-canary", ownerCookie, boot.CSRFToken, `"v1"`, nil)
	if recAbort.Code != http.StatusUnprocessableEntity || !strings.Contains(recAbort.Body.String(), "invalid_canary_weights") {
		t.Fatalf("abort sole-target code=%d body=%s, want 422 invalid_canary_weights", recAbort.Code, recAbort.Body.String())
	}

	// Unknown colon action is a non-disclosing 404.
	recUnknown := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+created.ID+":explode", ownerCookie, boot.CSRFToken, `"v2"`, nil)
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("unknown canary action code=%d body=%s, want 404", recUnknown.Code, recUnknown.Body.String())
	}
}
