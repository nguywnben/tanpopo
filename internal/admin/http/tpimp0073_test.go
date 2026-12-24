// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"net/http"
	"strings"
	"testing"

	ingresscache "github.com/nguywnben/tanpopo/internal/ingress/cache"
)

// TestTPIMP0073CacheAdminSurface proves the DOM-07 admin surface over
// HTTP: semantic namespace lifecycle with floor/ZDR fail-closed
// validation (422 invalid_similarity_floor / cache_zdr_policy_conflict),
// counts-only analytics, scoped exact invalidation + semantic flush,
// and route semantic/upstream prompt-cache policy sections.
func TestTPIMP0073CacheAdminSurface(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP73 Cache", "tp73-proj")
	ctx := context.Background()

	// Seed a CACHE_STRATEGY package + installation for the namespace FK.
	if _, err := h.st.RawDB().ExecContext(ctx, `INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES (?, ?, 'CACHE_STRATEGY', 'pub_73', 'official', ?)`, "pkg_73_adm", "semantic-cache-73-adm", int64(1760000000000)); err != nil {
		t.Fatalf("seed package: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `INSERT INTO extension_installations (id, package_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'ENABLED_ACTIVE', '{}', 1, ?, ?)`, "ins_73_adm", "pkg_73_adm", int64(1760000000000), int64(1760000000000)); err != nil {
		t.Fatalf("seed installation: %v", err)
	}
	nsBody := func(mode string, floor int64, zdr bool) map[string]any {
		return map[string]any{
			"project_id": boot.ProjectID, "env_id": boot.EnvID,
			"extension_installation_id": "ins_73_adm", "mode": mode,
			"similarity_floor_bps": floor, "zdr_verified": zdr,
		}
	}

	// Floor below 9500 -> 422 invalid_similarity_floor.
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache/semantic/namespaces", ownerCookie, boot.CSRFToken, "", nsBody("LIVE_SERVE", 9000, false))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_similarity_floor") {
		t.Fatalf("floor 9000 code=%d body=%s, want 422 invalid_similarity_floor", rec.Code, rec.Body.String())
	}
	// LIVE_SERVE + ZDR attestation -> 422 cache_zdr_policy_conflict.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache/semantic/namespaces", ownerCookie, boot.CSRFToken, "", nsBody("LIVE_SERVE", 9500, true))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "cache_zdr_policy_conflict") {
		t.Fatalf("zdr conflict code=%d body=%s, want 422 cache_zdr_policy_conflict", rec.Code, rec.Body.String())
	}
	// Valid create -> 201; update -> 200 version 2.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache/semantic/namespaces", ownerCookie, boot.CSRFToken, "", nsBody("SHADOW_LOG_ONLY", 9500, false))
	if rec.Code != http.StatusCreated {
		t.Fatalf("namespace create code=%d body=%s, want 201", rec.Code, rec.Body.String())
	}
	var ns ingresscache.SemanticNamespace
	mustDecodeJSON(t, rec.Body.Bytes(), &ns)
	if ns.EnvID != boot.EnvID || ns.Mode != ingresscache.SemanticShadowLogOnly || ns.Version != 1 {
		t.Fatalf("created namespace malformed: %+v", ns)
	}
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache/semantic/namespaces", ownerCookie, boot.CSRFToken, "", nsBody("LIVE_SERVE", 9750, false))
	if rec.Code != http.StatusOK {
		t.Fatalf("namespace update code=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &ns)
	if ns.Mode != ingresscache.SemanticLiveServe || ns.SimilarityFloorBPS != 9750 || ns.Version != 2 {
		t.Fatalf("updated namespace malformed: %+v", ns)
	}

	// Seed one exact cache entry directly through the cache store.
	ec, err := ingresscache.NewExactCache(ingresscache.Config{DB: h.st.RawDB(), Vault: h.vault, NowMs: func() int64 { return h.fk.Now().UTC().UnixMilli() }})
	if err != nil {
		t.Fatalf("NewExactCache: %v", err)
	}
	key73 := strings.Repeat("a", 64)
	if err := ec.Store(ctx, boot.OrgID, boot.ProjectID, boot.EnvID, "dpl_73", key73, []byte(`{"id":"x"}`), 300); err != nil {
		t.Fatalf("seed exact entry: %v", err)
	}

	// Analytics: counts only, one live exact entry + one namespace.
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/cache/analytics?project_id="+boot.ProjectID, ownerCookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("analytics code=%d body=%s", rec.Code, rec.Body.String())
	}
	var analytics struct {
		Exact struct {
			Entries     int64 `json:"entries"`
			LiveEntries int64 `json:"live_entries"`
		} `json:"exact"`
		Semantic struct {
			Namespaces []ingresscache.SemanticNamespace `json:"namespaces"`
		} `json:"semantic"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &analytics)
	if analytics.Exact.LiveEntries != 1 || len(analytics.Semantic.Namespaces) != 1 {
		t.Fatalf("analytics malformed: %+v", analytics)
	}
	if strings.Contains(rec.Body.String(), "ciphertext") || strings.Contains(rec.Body.String(), `{"id":"x"}`) {
		t.Fatalf("analytics must never leak payload bytes: %s", rec.Body.String())
	}

	// Semantic flush without env -> 400; with env -> 200.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache:invalidate?tier=semantic", ownerCookie, boot.CSRFToken, "", map[string]any{"project_id": boot.ProjectID, "tier": "semantic"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("semantic flush without env code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache:invalidate?tier=semantic", ownerCookie, boot.CSRFToken, "", map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "tier": "semantic"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tier":"semantic"`) {
		t.Fatalf("semantic flush code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Exact invalidation -> deleted_entries 1; analytics then live 0.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/cache:invalidate", ownerCookie, boot.CSRFToken, "", map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "tier": "exact"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted_entries":1`) {
		t.Fatalf("exact invalidate code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/cache/analytics?project_id="+boot.ProjectID, ownerCookie, boot.CSRFToken, "", nil)
	mustDecodeJSON(t, rec.Body.Bytes(), &analytics)
	if analytics.Exact.LiveEntries != 0 {
		t.Fatalf("post-invalidation live entries=%d, want 0", analytics.Exact.LiveEntries)
	}

	// Route policy sections: bad floor 422, valid sections persist.
	dep := tp68SeedActiveDeployment(t, h, boot, ownerCookie, tp64Upstream(t, "tp73-up").URL)
	baseRoute := func() map[string]any {
		return map[string]any{
			"env_id":               boot.EnvID,
			"slug":                 "tp73-cache-route",
			"strategy":             "PRIORITY_FAILOVER",
			"allowed_data_regions": []string{"US"},
			"targets":              []map[string]any{{"deployment_id": dep.ID, "priority_order": 1, "weight": 100}},
		}
	}
	recCreated := tp68PostRoute(t, h, boot, ownerCookie, baseRoute())
	if recCreated.Code != http.StatusCreated {
		t.Fatalf("create route code=%d body=%s", recCreated.Code, recCreated.Body.String())
	}
	var createdRoute routeResourceDTO
	mustDecodeJSON(t, recCreated.Body.Bytes(), &createdRoute)

	badRoute := baseRoute()
	badRoute["semantic_cache_policy"] = map[string]any{"mode": "LIVE_SERVE", "similarity_floor_bps": 9000}
	rec = h.doAuthedCookie(t, http.MethodPut, "/admin/v1/routes/"+createdRoute.ID, ownerCookie, boot.CSRFToken, FormatETag(createdRoute.Version), badRoute)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_similarity_floor") {
		t.Fatalf("route bad floor code=%d body=%s, want 422 invalid_similarity_floor", rec.Code, rec.Body.String())
	}
	okRoute := baseRoute()
	okRoute["semantic_cache_policy"] = map[string]any{"mode": "LIVE_SERVE", "similarity_floor_bps": 9750, "extension_installation_id": "ins_73_adm"}
	okRoute["upstream_prompt_cache_policy"] = map[string]any{"policy": "EXTENDED_1H_OPT_IN", "caching_target": true}
	rec = h.doAuthedCookie(t, http.MethodPut, "/admin/v1/routes/"+createdRoute.ID, ownerCookie, boot.CSRFToken, FormatETag(createdRoute.Version), okRoute)
	if rec.Code != http.StatusOK {
		t.Fatalf("route policy PUT code=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var updated routeResourceDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &updated)
	if updated.SemanticCachePolicy == nil || updated.SemanticCachePolicy.Mode != "LIVE_SERVE" ||
		updated.SemanticCachePolicy.SimilarityFloorBPS == nil || *updated.SemanticCachePolicy.SimilarityFloorBPS != 9750 {
		t.Fatalf("semantic policy not persisted: %+v", updated.SemanticCachePolicy)
	}
	if updated.UpstreamPromptCachePolicy == nil || updated.UpstreamPromptCachePolicy.Policy != "EXTENDED_1H_OPT_IN" {
		t.Fatalf("upstream prompt-cache policy not persisted: %+v", updated.UpstreamPromptCachePolicy)
	}
	// Bad prompt-cache policy value -> 422 invalid_prompt_cache_policy.
	badPrompt := baseRoute()
	badPrompt["upstream_prompt_cache_policy"] = map[string]any{"policy": "BOGUS"}
	rec = h.doAuthedCookie(t, http.MethodPut, "/admin/v1/routes/"+createdRoute.ID, ownerCookie, boot.CSRFToken, FormatETag(updated.Version), badPrompt)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_prompt_cache_policy") {
		t.Fatalf("route bad prompt policy code=%d body=%s, want 422 invalid_prompt_cache_policy", rec.Code, rec.Body.String())
	}
}
