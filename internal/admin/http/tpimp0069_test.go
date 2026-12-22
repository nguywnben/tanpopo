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

	// Missing If-Match is a precondition failure, not a silent action.
	recNoMatch := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+created.ID+":promote-canary", ownerCookie, boot.CSRFToken, "", nil)
	if recNoMatch.Code != http.StatusPreconditionRequired {
		t.Fatalf("promote without If-Match code=%d body=%s, want 428", recNoMatch.Code, recNoMatch.Body.String())
	}
	// Missing CSRF token on a session POST is rejected.
	recNoCSRF := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+created.ID+":promote-canary", ownerCookie, "", `"v2"`, nil)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("promote without CSRF code=%d body=%s, want 403", recNoCSRF.Code, recNoCSRF.Body.String())
	}
}

// CR Required (cycle 2): the ROUTING_STRATEGY capability gate is an
// allowlist — DISCOVERED installs and installs without an enabled org
// policy are forbidden; ENABLED_ACTIVE + org policy passes.
func TestTPIMP0069PluginCapabilityGate(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP69 Plugin Org", "tp69-plug-proj")
	dep := tp68SeedActiveDeployment(t, h, boot, ownerCookie, tp64Upstream(t, "tp69-plug-up").URL)
	db := h.st.RawDB()
	manifest := `{"category":"ROUTING_STRATEGY"}`
	for _, q := range []string{
		`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES ('pkg_tp69_route', '@acme/router', 'ROUTING_STRATEGY', 'acme', 'verified', 1000)`,
		`INSERT INTO extension_versions (id, package_id, semver, contract_version, core_version_range, execution_tier, bundle_sha256, signature_verified, enterprise_signed, source_uri, manifest_json, created_at_ms) VALUES ('exv_tp69_route', 'pkg_tp69_route', '1.0.0', '0.2', '>=0.1.0', 'WASM_SANDBOX_T2', '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef', 1, 0, 'builtin://local', '` + manifest + `', 1000)`,
		`INSERT INTO extension_installations (id, package_id, active_version_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES ('ins_tp69_route', 'pkg_tp69_route', 'exv_tp69_route', 'DISCOVERED', '{}', 1, 1000, 1000)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed plugin gate: %v q=%s", err, q)
		}
	}

	body := map[string]any{
		"env_id":               boot.EnvID,
		"slug":                 "tp69-plug-route",
		"strategy":             "PRIORITY_FAILOVER",
		"allowed_data_regions": []string{"US"},
		"targets":              []map[string]any{{"deployment_id": dep.ID, "priority_order": 1, "weight": 100}},
		"routing_plugin":       map[string]any{"extension_id": "ins_tp69_route"},
	}
	rec := tp68PostRoute(t, h, boot, ownerCookie, body)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "forbidden_routing_plugin_capability") {
		t.Fatalf("DISCOVERED plugin code=%d body=%s, want 422 forbidden_routing_plugin_capability", rec.Code, rec.Body.String())
	}

	if _, err := db.Exec(`UPDATE extension_installations SET state = 'ENABLED_ACTIVE' WHERE id = 'ins_tp69_route'`); err != nil {
		t.Fatalf("enable installation: %v", err)
	}
	rec = tp68PostRoute(t, h, boot, ownerCookie, body)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "forbidden_routing_plugin_capability") {
		t.Fatalf("ENABLED without org policy code=%d body=%s, want 422 forbidden_routing_plugin_capability", rec.Code, rec.Body.String())
	}

	if _, err := db.Exec(`INSERT INTO org_extension_policies (org_id, package_id, enabled, org_owner_opt_in, version, created_at_ms, updated_at_ms) VALUES (?, 'pkg_tp69_route', 1, 0, 1, 1000, 1000)`, boot.OrgID); err != nil {
		t.Fatalf("seed org policy: %v", err)
	}
	rec = tp68PostRoute(t, h, boot, ownerCookie, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("ENABLED with org policy code=%d body=%s, want 201", rec.Code, rec.Body.String())
	}
}

// CR Optional (cycle 2): abort success path with two targets removes
// the canary deployment and retires the split.
func TestTPIMP0069AbortCanarySuccess(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP69 Abort Org", "tp69-abort-proj")
	dep := tp68SeedActiveDeployment(t, h, boot, ownerCookie, tp64Upstream(t, "tp69-abort-up").URL)
	db := h.st.RawDB()

	// Clone the deployment row under a new ID via PRAGMA-driven insert.
	rows, err := db.Query("SELECT name FROM pragma_table_info('model_deployments')")
	if err != nil {
		t.Fatalf("pragma model_deployments: %v", err)
	}
	var cols []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("pragma scan: %v", err)
		}
		cols = append(cols, name)
	}
	_ = rows.Close()
	placeholders := strings.Repeat("?,", len(cols))
	placeholders = placeholders[:len(placeholders)-1]
	colList := strings.Join(cols, ",")
	vals := make([]any, len(cols))
	scan := make([]any, len(cols))
	for i := range scan {
		vals[i] = &scan[i]
	}
	if err := db.QueryRow("SELECT "+colList+" FROM model_deployments WHERE id = ?", dep.ID).Scan(vals...); err != nil {
		t.Fatalf("read deployment row: %v", err)
	}
	for i, c := range cols {
		switch c {
		case "id":
			scan[i] = "dep_tp69_second"
		case "upstream_model_name":
			scan[i] = "tp69-upstream-2"
		}
	}
	args := make([]any, len(scan))
	for i, v := range scan {
		args[i] = v
	}
	if _, err := db.Exec("INSERT INTO model_deployments ("+colList+") VALUES ("+placeholders+")", args...); err != nil {
		t.Fatalf("clone deployment: %v", err)
	}

	body := map[string]any{
		"env_id":               boot.EnvID,
		"slug":                 "tp69-abort-ok",
		"strategy":             "PRIORITY_FAILOVER",
		"allowed_data_regions": []string{"US"},
		"targets": []map[string]any{
			{"deployment_id": dep.ID, "priority_order": 1, "weight": 100},
			{"deployment_id": "dep_tp69_second", "priority_order": 2, "weight": 100},
		},
		"canary_config": map[string]any{"weight_bps": 500, "deployment_ids": []string{"dep_tp69_second"}},
	}
	rec := tp68PostRoute(t, h, boot, ownerCookie, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create abort-ok route code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created routeResourceDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &created)

	recAbort := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/"+created.ID+":abort-canary", ownerCookie, boot.CSRFToken, `"v1"`, nil)
	if recAbort.Code != http.StatusOK {
		t.Fatalf("abort-canary code=%d body=%s", recAbort.Code, recAbort.Body.String())
	}
	var aborted routeResourceDTO
	mustDecodeJSON(t, recAbort.Body.Bytes(), &aborted)
	if aborted.CanaryConfig != nil || len(aborted.Targets) != 1 || aborted.Targets[0].DeploymentID != dep.ID {
		t.Fatalf("aborted route = %+v targets=%+v, want canary retired, sole primary target", aborted, aborted.Targets)
	}
}
