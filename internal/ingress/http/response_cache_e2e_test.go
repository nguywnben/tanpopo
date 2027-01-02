// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/ingress/cache"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
)

func TestDataPlaneExactResponseCacheE2E(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx

	ec, err := cache.NewExactCache(cache.Config{
		DB:    h.store.RawDB(),
		Vault: h.vault,
		NowMs: func() int64 { return h.clk.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("cache.NewExactCache: %v", err)
	}

	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots:            h.snapshots,
		Broker:               h.broker,
		PluginsDir:           h.pluginsD,
		Audit:                h.audit,
		NowMs:                func() int64 { return h.clk.Now().UnixMilli() },
		SSEHeartbeatInterval: 200 * time.Millisecond,
		ResponseCache:        ec,
	})
	if err != nil {
		t.Fatalf("ingresshttp.NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	httpSrv := httptest.NewServer(srv)
	t.Cleanup(httpSrv.Close)

	send := func(body string, extraHdr map[string]string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL+"/v1/chat/completions", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
		for k, v := range extraHdr {
			req.Header.Set(k, v)
		}
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatalf("Do /v1/chat/completions: %v", err)
		}
		_ = resp.Body.Close()
		return resp
	}

	detBody := `{"model":"acme/chat-1","temperature":0,"messages":[{"role":"user","content":"deterministic question"}]}`

	// 1. Default disabled -> BYPASS (upstream invoked once).
	r0 := send(detBody, nil)
	if r0.StatusCode != http.StatusOK || r0.Header.Get("X-Tanpopo-Cache") != "BYPASS" {
		t.Fatalf("expected 200 + X-Tanpopo-Cache: BYPASS when policy unset, got status=%d cache=%q", r0.StatusCode, r0.Header.Get("X-Tanpopo-Cache"))
	}
	if len(h.fake.Requests()) != 1 {
		t.Fatalf("expected 1 upstream call, got %d", len(h.fake.Requests()))
	}

	// 2. Enable RESPONSE_CACHE policy for project -> first request MISS (upstream count=2), second request HIT_L1 (upstream count stays 2!).
	pStore, err := policyengine.NewStore(policyengine.StoreConfig{DB: h.store.RawDB(), Audit: h.audit})
	if err != nil {
		t.Fatalf("policyengine.NewStore: %v", err)
	}
	if _, err := pStore.CreatePolicy(ctx, policyengine.CreatePolicyParams{
		OrgID:       h.org.ID,
		ScopeType:   snapshot.PolicyScopeProject,
		ScopeID:     h.project.ID,
		PolicyType:  snapshot.PolicyTypeResponseCache,
		FailureMode: snapshot.PolicyFailureClosed,
		RulesJSON:   `{"enabled":true,"ttl_seconds":300}`,
		Enabled:     true,
		ActorKind:   "SYSTEM",
		ActorID:     "system",
		EntryPoint:  "ADMIN_API",
	}); err != nil {
		t.Fatalf("policy CreatePolicy RESPONSE_CACHE: %v", err)
	}
	if err := h.snapshots.Refresh(ctx); err != nil {
		t.Fatalf("snapshots.Refresh: %v", err)
	}

	r1 := send(detBody, nil)
	if r1.StatusCode != http.StatusOK || r1.Header.Get("X-Tanpopo-Cache") != "MISS" {
		t.Fatalf("expected 200 + MISS, got status=%d cache=%q", r1.StatusCode, r1.Header.Get("X-Tanpopo-Cache"))
	}
	if len(h.fake.Requests()) != 2 {
		t.Fatalf("expected 2 upstream calls after MISS, got %d", len(h.fake.Requests()))
	}

	r2 := send(detBody, nil)
	if r2.StatusCode != http.StatusOK || r2.Header.Get("X-Tanpopo-Cache") != "HIT_L1" {
		t.Fatalf("expected 200 + HIT_L1, got status=%d cache=%q", r2.StatusCode, r2.Header.Get("X-Tanpopo-Cache"))
	}
	if len(h.fake.Requests()) != 2 {
		t.Fatalf("expected upstream call count to remain 2 on HIT, got %d", len(h.fake.Requests()))
	}

	// 3. Cache-Control: no-store -> BYPASS even with policy enabled (upstream count=3).
	r3 := send(detBody, map[string]string{"Cache-Control": "no-store"})
	if r3.StatusCode != http.StatusOK || r3.Header.Get("X-Tanpopo-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS on Cache-Control: no-store, got %d cache=%q", r3.StatusCode, r3.Header.Get("X-Tanpopo-Cache"))
	}
	if len(h.fake.Requests()) != 3 {
		t.Fatalf("expected upstream count 3 on no-store BYPASS, got %d", len(h.fake.Requests()))
	}

	// 4. Non-deterministic temperature != 0 -> BYPASS (upstream count=4).
	r4 := send(`{"model":"acme/chat-1","temperature":0.7,"messages":[{"role":"user","content":"deterministic question"}]}`, nil)
	if r4.StatusCode != http.StatusOK || r4.Header.Get("X-Tanpopo-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS when temperature=0.7, got %d cache=%q", r4.StatusCode, r4.Header.Get("X-Tanpopo-Cache"))
	}
	if len(h.fake.Requests()) != 4 {
		t.Fatalf("expected upstream count 4 on temp=0.7 BYPASS, got %d", len(h.fake.Requests()))
	}

	// 5. X-Tanpopo-No-Cache: true -> BYPASS (TP-IMP-0073 FEAT-044, upstream count=5).
	r5 := send(detBody, map[string]string{"X-Tanpopo-No-Cache": "true"})
	if r5.StatusCode != http.StatusOK || r5.Header.Get("X-Tanpopo-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS on X-Tanpopo-No-Cache, got %d cache=%q", r5.StatusCode, r5.Header.Get("X-Tanpopo-Cache"))
	}
	if len(h.fake.Requests()) != 5 {
		t.Fatalf("expected upstream count 5 on X-Tanpopo-No-Cache BYPASS, got %d", len(h.fake.Requests()))
	}
}

// TestDataPlaneSemanticResponseCacheE2E pins the gateway semantic
// tier end to end (TP-IMP-0073 remediation round): LIVE serve on
// paraphrase, Cache-Control no-store bypass parity (no read, no
// write), and SHADOW_LOG_ONLY never serving while still storing
// (CR Required 1-2, SA H3).
func TestDataPlaneSemanticResponseCacheE2E(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	nowMs := h.clk.Now().UnixMilli()

	ec, err := cache.NewExactCache(cache.Config{
		DB: h.store.RawDB(), Vault: h.vault,
		NowMs: func() int64 { return h.clk.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("cache.NewExactCache: %v", err)
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots:            h.snapshots,
		Broker:               h.broker,
		PluginsDir:           h.pluginsD,
		Audit:                h.audit,
		NowMs:                func() int64 { return h.clk.Now().UnixMilli() },
		SSEHeartbeatInterval: 200 * time.Millisecond,
		ResponseCache:        ec,
	})
	if err != nil {
		t.Fatalf("ingresshttp.NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	httpSrv := httptest.NewServer(srv)
	t.Cleanup(httpSrv.Close)

	// Seed CACHE_STRATEGY extension + LIVE_SERVE namespace.
	for _, q := range []string{
		`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES ('pkg_sem_e2e', 'semantic-cache-e2e', 'CACHE_STRATEGY', 'pub_sem', 'official', 1760000200000)`,
		`INSERT INTO extension_installations (id, package_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES ('ins_sem_e2e', 'pkg_sem_e2e', 'ENABLED_ACTIVE', '{}', 1, 1760000200000, 1760000200000)`,
	} {
		if _, err := h.store.RawDB().ExecContext(ctx, q); err != nil {
			t.Fatalf("seed extension: %v", err)
		}
	}
	sc, err := cache.NewSemanticCache(cache.SemanticConfig{
		DB: h.store.RawDB(), Vault: h.vault,
		NowMs: func() int64 { return h.clk.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("cache.NewSemanticCache: %v", err)
	}
	upsertNS := func(mode cache.SemanticMode) {
		t.Helper()
		if _, err := sc.UpsertNamespace(ctx, cache.SemanticNamespace{
			OrgID: h.org.ID, ProjectID: h.project.ID, EnvID: h.env.ID,
			ExtensionInstallationID: "ins_sem_e2e", Mode: mode,
			SimilarityFloorBPS: 9500, TTLMs: 3600000,
		}); err != nil {
			t.Fatalf("UpsertNamespace %s: %v", mode, err)
		}
	}
	upsertNS(cache.SemanticLiveServe)

	// Route policy with semantic_cache_policy LIVE_SERVE on the harness model slug.
	seedRoutePolicy(t, h, "rt_sem_e2e", "acme/chat-1", "PRIORITY_FAILOVER", 1, nil, []struct {
		id       string
		depID    string
		priority int
		weight   int
	}{{depID: h.deplID, priority: 1, weight: 100}})
	if _, err := h.store.RawDB().ExecContext(ctx, `UPDATE route_policies SET routing_config_json = ?, version = version + 1 WHERE id = 'rt_sem_e2e'`, `{"semantic_cache_policy":{"mode":"LIVE_SERVE","similarity_floor_bps":9500}}`); err != nil {
		t.Fatalf("set routing_config_json: %v", err)
	}
	insertChangelogAndRefresh(t, h, "route_policy", "rt_sem_e2e")
	_ = nowMs

	send := func(body string, extraHdr map[string]string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL+"/v1/chat/completions", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
		for k, v := range extraHdr {
			req.Header.Set(k, v)
		}
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatalf("Do /v1/chat/completions: %v", err)
		}
		_ = resp.Body.Close()
		return resp
	}
	mkBody := func(prompt string) string {
		return `{"model":"acme/chat-1","temperature":0.7,"messages":[{"role":"user","content":"` + prompt + `"}]}`
	}
	upstream := func() int { return len(h.fake.Requests()) }

	// 1. First prompt spends upstream and stores semantically.
	r1 := send(mkBody("What is the refund policy for annual plans?"), nil)
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("step1 status=%d", r1.StatusCode)
	}
	if upstream() != 1 {
		t.Fatalf("step1 upstream=%d, want 1", upstream())
	}
	// 2. Paraphrase serves HIT_SEMANTIC without upstream spend.
	r2 := send(mkBody("What is the refund policy for annual plan?"), nil)
	if r2.StatusCode != http.StatusOK || r2.Header.Get("X-Tanpopo-Cache") != "HIT_SEMANTIC" {
		t.Fatalf("step2 want HIT_SEMANTIC, got status=%d cache=%q", r2.StatusCode, r2.Header.Get("X-Tanpopo-Cache"))
	}
	if upstream() != 1 {
		t.Fatalf("step2 upstream=%d, want 1 (semantic hit must not spend)", upstream())
	}
	// 3. Cache-Control: no-store on a fresh prompt spends upstream and
	// stores NOTHING: the same prompt without the header spends again.
	r3 := send(mkBody("How do I export my invoices for March?"), map[string]string{"Cache-Control": "no-store"})
	if r3.StatusCode != http.StatusOK || r3.Header.Get("X-Tanpopo-Cache") == "HIT_SEMANTIC" {
		t.Fatalf("step3 no-store must never HIT_SEMANTIC, got cache=%q", r3.Header.Get("X-Tanpopo-Cache"))
	}
	if upstream() != 2 {
		t.Fatalf("step3 upstream=%d, want 2", upstream())
	}
	r4 := send(mkBody("How do I export my invoices for March?"), nil)
	if r4.StatusCode != http.StatusOK {
		t.Fatalf("step4 status=%d", r4.StatusCode)
	}
	if upstream() != 3 {
		t.Fatalf("step4 upstream=%d, want 3 (no-store must not have stored)", upstream())
	}
	r5 := send(mkBody("How do I export my invoices for March?"), nil)
	if r5.Header.Get("X-Tanpopo-Cache") != "HIT_SEMANTIC" || upstream() != 3 {
		t.Fatalf("step5 want HIT_SEMANTIC cached, got cache=%q upstream=%d", r5.Header.Get("X-Tanpopo-Cache"), upstream())
	}
	// 4. Namespace SHADOW_LOG_ONLY: paraphrase still spends upstream
	// (never serves) while the store-side continues to populate.
	upsertNS(cache.SemanticShadowLogOnly)
	r6 := send(mkBody("What is the refund policy for annual plan?"), nil)
	if r6.StatusCode != http.StatusOK || r6.Header.Get("X-Tanpopo-Cache") == "HIT_SEMANTIC" {
		t.Fatalf("step6 SHADOW must never serve, got cache=%q", r6.Header.Get("X-Tanpopo-Cache"))
	}
	if upstream() != 4 {
		t.Fatalf("step6 upstream=%d, want 4 (shadow spends)", upstream())
	}
}

// TestDataPlaneZDRResponseCacheE2E pins the item-9 authoritative ZDR
// producer end to end (SA round-2 Required 4): connection
// upstream_zdr_verified=true bypasses BOTH tiers (no read, no write);
// clearing it restores cacheability.
func TestDataPlaneZDRResponseCacheE2E(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx

	ec, err := cache.NewExactCache(cache.Config{
		DB: h.store.RawDB(), Vault: h.vault,
		NowMs: func() int64 { return h.clk.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("cache.NewExactCache: %v", err)
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots:            h.snapshots,
		Broker:               h.broker,
		PluginsDir:           h.pluginsD,
		Audit:                h.audit,
		NowMs:                func() int64 { return h.clk.Now().UnixMilli() },
		SSEHeartbeatInterval: 200 * time.Millisecond,
		ResponseCache:        ec,
	})
	if err != nil {
		t.Fatalf("ingresshttp.NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	httpSrv := httptest.NewServer(srv)
	t.Cleanup(httpSrv.Close)

	// Enable exact RESPONSE_CACHE policy.
	pStore, err := policyengine.NewStore(policyengine.StoreConfig{DB: h.store.RawDB(), Audit: h.audit})
	if err != nil {
		t.Fatalf("policyengine.NewStore: %v", err)
	}
	if _, err := pStore.CreatePolicy(ctx, policyengine.CreatePolicyParams{
		OrgID:      h.org.ID,
		ScopeType:  snapshot.PolicyScopeProject,
		ScopeID:    h.project.ID,
		PolicyType: snapshot.PolicyTypeResponseCache,
		RulesJSON:  `{"enabled":true,"ttl_seconds":300}`,
		Enabled:    true,
		ActorKind:  "SYSTEM",
		ActorID:    "system",
		EntryPoint: "ADMIN_API",
	}); err != nil {
		t.Fatalf("policy CreatePolicy RESPONSE_CACHE: %v", err)
	}
	// Semantic namespace + route policy (LIVE) for the semantic half.
	for _, q := range []string{
		`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES ('pkg_zdr_e2e', 'semantic-cache-zdr-e2e', 'CACHE_STRATEGY', 'pub_zdr', 'official', 1760000300000)`,
		`INSERT INTO extension_installations (id, package_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES ('ins_zdr_e2e', 'pkg_zdr_e2e', 'ENABLED_ACTIVE', '{}', 1, 1760000300000, 1760000300000)`,
	} {
		if _, err := h.store.RawDB().ExecContext(ctx, q); err != nil {
			t.Fatalf("seed extension: %v", err)
		}
	}
	sc, err := cache.NewSemanticCache(cache.SemanticConfig{
		DB: h.store.RawDB(), Vault: h.vault,
		NowMs: func() int64 { return h.clk.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("cache.NewSemanticCache: %v", err)
	}
	if _, err := sc.UpsertNamespace(ctx, cache.SemanticNamespace{
		OrgID: h.org.ID, ProjectID: h.project.ID, EnvID: h.env.ID,
		ExtensionInstallationID: "ins_zdr_e2e", Mode: cache.SemanticLiveServe,
		SimilarityFloorBPS: 9500, TTLMs: 3600000,
	}); err != nil {
		t.Fatalf("UpsertNamespace: %v", err)
	}
	seedRoutePolicy(t, h, "rt_zdr_e2e", "acme/chat-1", "PRIORITY_FAILOVER", 1, nil, []struct {
		id       string
		depID    string
		priority int
		weight   int
	}{{depID: h.deplID, priority: 1, weight: 100}})
	if _, err := h.store.RawDB().ExecContext(ctx, `UPDATE route_policies SET routing_config_json = ?, version = version + 1 WHERE id = 'rt_zdr_e2e'`, `{"semantic_cache_policy":{"mode":"LIVE_SERVE","similarity_floor_bps":9500}}`); err != nil {
		t.Fatalf("set routing_config_json: %v", err)
	}
	setZDR := func(on bool) {
		t.Helper()
		v := 0
		if on {
			v = 1
		}
		if _, err := h.store.RawDB().ExecContext(ctx, `UPDATE provider_connections SET upstream_zdr_verified = ? WHERE id = ?`, v, h.connID); err != nil {
			t.Fatalf("set upstream_zdr_verified=%d: %v", v, err)
		}
		if err := h.snapshots.Refresh(ctx); err != nil {
			t.Fatalf("snapshots.Refresh after ZDR toggle: %v", err)
		}
	}
	setZDR(true)

	send := func(body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL+"/v1/chat/completions", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatalf("Do /v1/chat/completions: %v", err)
		}
		_ = resp.Body.Close()
		return resp
	}
	upstream := func() int { return len(h.fake.Requests()) }
	detBody := `{"model":"acme/chat-1","temperature":0,"messages":[{"role":"user","content":"zdr deterministic question"}]}`
	semBody := `{"model":"acme/chat-1","temperature":0.7,"messages":[{"role":"user","content":"What is the refund policy for annual plans?"}]}`

	// ZDR on: exact bypasses twice (no read, no write).
	for i := 1; i <= 2; i++ {
		r := send(detBody)
		if r.StatusCode != http.StatusOK || r.Header.Get("X-Tanpopo-Cache") != "BYPASS" {
			t.Fatalf("ZDR exact send %d want BYPASS, got status=%d cache=%q", i, r.StatusCode, r.Header.Get("X-Tanpopo-Cache"))
		}
		if upstream() != i {
			t.Fatalf("ZDR exact send %d upstream=%d, want %d", i, upstream(), i)
		}
	}
	// ZDR on: semantic bypasses twice (no read, no write).
	for i := 3; i <= 4; i++ {
		r := send(semBody)
		if r.StatusCode != http.StatusOK || r.Header.Get("X-Tanpopo-Cache") == "HIT_SEMANTIC" {
			t.Fatalf("ZDR semantic send %d must never HIT_SEMANTIC, got cache=%q", i, r.Header.Get("X-Tanpopo-Cache"))
		}
		if upstream() != i {
			t.Fatalf("ZDR semantic send %d upstream=%d, want %d", i, upstream(), i)
		}
	}
	// ZDR off: cacheable again on both tiers.
	setZDR(false)
	r := send(detBody)
	if r.Header.Get("X-Tanpopo-Cache") != "MISS" || upstream() != 5 {
		t.Fatalf("ZDR-off exact want MISS upstream=5, got cache=%q upstream=%d", r.Header.Get("X-Tanpopo-Cache"), upstream())
	}
	r = send(detBody)
	if r.Header.Get("X-Tanpopo-Cache") != "HIT_L1" || upstream() != 5 {
		t.Fatalf("ZDR-off exact want HIT_L1 upstream=5, got cache=%q upstream=%d", r.Header.Get("X-Tanpopo-Cache"), upstream())
	}
	r = send(semBody)
	if upstream() != 6 {
		t.Fatalf("ZDR-off semantic first spend upstream=%d, want 6", upstream())
	}
	r = send(semBody)
	if r.Header.Get("X-Tanpopo-Cache") != "HIT_SEMANTIC" || upstream() != 6 {
		t.Fatalf("ZDR-off semantic want HIT_SEMANTIC upstream=6, got cache=%q upstream=%d", r.Header.Get("X-Tanpopo-Cache"), upstream())
	}
}
