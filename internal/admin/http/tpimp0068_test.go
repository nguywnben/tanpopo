// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/routing/resolver"
)

// TP-IMP-0068 (DOM-04 Part 1) HTTP coverage: affinity/scoring/burst route
// configuration validation with canonical 422 codes, multi-region residency
// fence persistence, and Explain affinity provenance without prompt leakage.

func tp68SeedActiveDeployment(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, upstreamURL string) modelDeploymentDTO {
	t.Helper()
	// Mirrors the DEF-028 seed flow (adapter seed -> secret -> connection ->
	// probe -> VERIFIED model -> immediately-active deployment) whose
	// Explain selection is positively asserted in def_regressions_test.go.
	upURL, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}
	adpID := seedLocalOpenAIAdapter(t, h, upURL.Hostname())
	// Org extension policy enablement mirrors DEF-028: without it the
	// snapshot trust verdict blocks project visibility in Explain.
	var insID string
	if err := h.st.RawDB().QueryRowContext(context.Background(), `SELECT installation_id FROM provider_adapters WHERE id = ?`, adpID).Scan(&insID); err != nil {
		t.Fatalf("lookup installation_id for %s: %v", adpID, err)
	}
	recPol := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/organizations/"+boot.OrgID+"/extension-policies", cookie, boot.CSRFToken, `"v1"`, map[string]any{
		"min_plugin_trust": "ANY_APPROVED",
		"policies": []map[string]any{{
			"package_id":             "tanpopo.local_openai",
			"enabled":                true,
			"pinned_installation_id": insID,
		}},
	})
	if recPol.Code != http.StatusOK {
		t.Fatalf("PUT extension-policies code=%d body=%s", recPol.Code, recPol.Body.String())
	}
	recSec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", cookie, boot.CSRFToken, "", map[string]any{
		"name": "tp68-key", "secret_kind": "API_KEY", "secret_value": "sk-tp68-test",
	})
	if recSec.Code != http.StatusCreated {
		t.Fatalf("seed secret code=%d body=%s", recSec.Code, recSec.Body.String())
	}
	var secMeta secretMetadataDTO
	mustDecodeJSON(t, recSec.Body.Bytes(), &secMeta)
	recConn := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", cookie, boot.CSRFToken, "", map[string]any{
		"name": "tp68-conn", "adapter_id": adpID, "billing_mode": "SELF_HOSTED_INFRA",
		"endpoint_url": upstreamURL, "data_region": "US",
		"allow_private_ip": true, "allowed_cidrs": []string{"127.0.0.1/32"},
		"secret_bindings": map[string]string{"api_key": secMeta.CredentialID},
	})
	if recConn.Code != http.StatusCreated {
		t.Fatalf("seed connection code=%d body=%s", recConn.Code, recConn.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, recConn.Body.Bytes(), &conn)
	recProbe := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", cookie, boot.CSRFToken, "", nil)
	if recProbe.Code != http.StatusOK {
		t.Fatalf("probe connection code=%d body=%s", recProbe.Code, recProbe.Body.String())
	}
	var probe connectionTestResponseDTO
	mustDecodeJSON(t, recProbe.Body.Bytes(), &probe)
	if !probe.Valid {
		t.Fatalf("expected valid=true on test probe, got %+v", probe)
	}
	recMod := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models", cookie, boot.CSRFToken, "", map[string]any{
		"slug": "tp68-model", "display_name": "TP68 Model",
		"context_window": 128000, "max_output_tokens": 4096, "assurance_tier": "VERIFIED",
	})
	if recMod.Code != http.StatusCreated {
		t.Fatalf("create model code=%d body=%s", recMod.Code, recMod.Body.String())
	}
	var mod logicalModelDTO
	mustDecodeJSON(t, recMod.Body.Bytes(), &mod)
	recDep := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments", cookie, boot.CSRFToken, "", map[string]any{
		"env_id": boot.EnvID, "logical_model_id": mod.ID, "connection_id": conn.ID,
		"upstream_model_name": "tp68-up", "data_region": "US",
		"rate_card": map[string]any{"input_token_nano_usd": 100, "output_token_nano_usd": 200},
	})
	if recDep.Code != http.StatusCreated {
		t.Fatalf("create deployment code=%d body=%s", recDep.Code, recDep.Body.String())
	}
	var dep modelDeploymentDTO
	mustDecodeJSON(t, recDep.Body.Bytes(), &dep)
	return dep
}

func tp68PostRoute(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes", cookie, boot.CSRFToken, "", body)
}

func TestTPIMP0068RouteConfigHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP68 Routing Org", "tp68-proj")
	dep := tp68SeedActiveDeployment(t, h, boot, ownerCookie, tp64Upstream(t, "tp68-up").URL)

	targets := []map[string]any{{"deployment_id": dep.ID, "priority_order": 1, "weight": 100}}
	base := map[string]any{
		"env_id":               boot.EnvID,
		"allowed_data_regions": []string{"US"},
		"targets":              targets,
	}

	// Affinity route persists config and echoes it back.
	body := map[string]any{}
	for k, v := range base {
		body[k] = v
	}
	body["slug"] = "tp68-affinity"
	body["strategy"] = "PREFIX_AFFINITY_CONSISTENT_HASH"
	body["affinity_config"] = map[string]any{"max_load_factor": 1.25, "virtual_nodes": 64}
	rec := tp68PostRoute(t, h, boot, ownerCookie, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create affinity route code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created routeResourceDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &created)
	if created.Strategy != "PREFIX_AFFINITY_CONSISTENT_HASH" {
		t.Fatalf("strategy echo = %q", created.Strategy)
	}
	if created.AffinityConfig == nil || created.AffinityConfig.MaxLoadFactor == nil || *created.AffinityConfig.MaxLoadFactor != 1.25 {
		t.Fatalf("affinity_config echo = %+v", created.AffinityConfig)
	}

	// List round-trips the persisted configuration (no single-GET route op).
	recGet := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/routes?env_id="+boot.EnvID, ownerCookie, "", "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("list routes code=%d body=%s", recGet.Code, recGet.Body.String())
	}
	var listed paginatedListEnvelope[routeResourceDTO]
	mustDecodeJSON(t, recGet.Body.Bytes(), &listed)
	var fetched *routeResourceDTO
	for i := range listed.Data {
		if listed.Data[i].ID == created.ID {
			fetched = &listed.Data[i]
		}
	}
	if fetched == nil || fetched.AffinityConfig == nil || fetched.AffinityConfig.MaxLoadFactor == nil || *fetched.AffinityConfig.MaxLoadFactor != 1.25 {
		t.Fatalf("affinity_config round-trip = %+v", fetched)
	}

	// Canonical 422 codes for invalid DOM-04 Part 1 sections.
	cases := []struct {
		name string
		mut  func(map[string]any)
		code string
	}{
		{"load factor", func(b map[string]any) {
			b["strategy"] = "PREFIX_AFFINITY_CONSISTENT_HASH"
			b["affinity_config"] = map[string]any{"max_load_factor": 0.5}
		}, "invalid_bounded_load_factor"},
		{"scoring weights sum", func(b map[string]any) {
			b["strategy"] = "LOWEST_COST"
			b["scoring_weights"] = map[string]any{"ttft_weight_bps": 0, "tpot_weight_bps": 0, "cost_weight_bps": 0}
		}, "invalid_scoring_weights"},
		{"slo target", func(b map[string]any) {
			b["strategy"] = "LOWEST_COST"
			b["slo_targets"] = map[string]any{"ttft_ms": -5}
		}, "invalid_slo_target"},
		{"slo zero", func(b map[string]any) {
			b["strategy"] = "LOWEST_COST"
			b["slo_targets"] = map[string]any{"ttft_ms": 0}
		}, "invalid_slo_target"},
		{"burst hysteresis", func(b map[string]any) {
			b["strategy"] = "HYBRID_GPU_BURST"
			b["burst_policy"] = map[string]any{"exit_hysteresis_ratio": 1.0}
		}, "invalid_burst_hysteresis"},
	}
	for _, tc := range cases {
		b := map[string]any{}
		for k, v := range base {
			b[k] = v
		}
		b["slug"] = "tp68-invalid"
		tc.mut(b)
		rec := tp68PostRoute(t, h, boot, ownerCookie, b)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("%s: expected 422 %s, got code=%d body=%s", tc.name, tc.code, rec.Code, rec.Body.String())
		}
	}

	// Multi-region fence persists (FEAT-024 monotonic narrowing).
	b := map[string]any{}
	for k, v := range base {
		b[k] = v
	}
	b["slug"] = "tp68-multi-region"
	b["strategy"] = "PRIORITY_FAILOVER"
	b["allowed_data_regions"] = []string{"US", "ON_PREM"}
	rec = tp68PostRoute(t, h, boot, ownerCookie, b)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create multi-region route code=%d body=%s", rec.Code, rec.Body.String())
	}
	var multi routeResourceDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &multi)
	if len(multi.AllowedDataRegions) != 2 {
		t.Fatalf("multi-region echo = %v", multi.AllowedDataRegions)
	}

	// Explain carries the opaque affinity key and zero plaintext prompt
	// substrings (AC-025-01 surface).
	recExp := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/explain", ownerCookie, boot.CSRFToken, "", map[string]any{
		"env_id":       boot.EnvID,
		"target_model": "tp68-affinity",
		"prefix_texts": []string{"SECRET-SYSTEM-PROMPT-MARKER", "tool:web_search"},
	})
	if recExp.Code != http.StatusOK {
		t.Fatalf("explain affinity code=%d body=%s", recExp.Code, recExp.Body.String())
	}
	if strings.Contains(recExp.Body.String(), "SECRET-SYSTEM-PROMPT-MARKER") {
		t.Fatalf("explain leaked prompt plaintext: %s", recExp.Body.String())
	}
	var exp resolver.ExplainResult
	mustDecodeJSON(t, recExp.Body.Bytes(), &exp)
	if exp.AffinityKey == "" || len(exp.SelectedCandidatesOrdered) == 0 {
		t.Fatalf("explain affinity missing: key=%q selected=%+v rejected=%+v rej=%+v strategy=%q", exp.AffinityKey, exp.SelectedCandidatesOrdered, exp.RejectedDeployments, exp.Rejection, exp.Strategy)
	}
	if exp.SelectedCandidatesOrdered[0].AffinityKey != exp.AffinityKey {
		t.Fatalf("winner affinity key %q != result key %q", exp.SelectedCandidatesOrdered[0].AffinityKey, exp.AffinityKey)
	}

	// Explain residency conflict: US-only route + EU request yields zero
	// selected candidates with RESIDENCY_CONFLICT provenance (AC-024-03).
	recConf := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes/explain", ownerCookie, boot.CSRFToken, "", map[string]any{
		"env_id":       boot.EnvID,
		"target_model": "tp68-affinity",
		"data_region":  "EU",
	})
	if recConf.Code != http.StatusOK {
		t.Fatalf("explain conflict code=%d body=%s", recConf.Code, recConf.Body.String())
	}
	var expConf resolver.ExplainResult
	mustDecodeJSON(t, recConf.Body.Bytes(), &expConf)
	if len(expConf.SelectedCandidatesOrdered) != 0 {
		t.Fatalf("conflict explain must select none, got %+v", expConf.SelectedCandidatesOrdered)
	}
	found := false
	for _, rej := range expConf.RejectedDeployments {
		if rej.RuleCode == "RESIDENCY_CONFLICT" {
			found = true
		}
	}
	if !found {
		t.Fatalf("conflict explain missing RESIDENCY_CONFLICT provenance: %+v", expConf.RejectedDeployments)
	}
}
