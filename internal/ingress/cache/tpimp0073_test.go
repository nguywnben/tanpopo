// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package cache

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	extport "github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

type cacheTestEnv struct {
	st            *sqlite.Store
	vs            *vault.Store
	orgA, orgB    string
	pA1, pA2, pB1 string
	eA1, eA2, eB1 string
	extID         string
}

func setupCacheTestEnv(t *testing.T) cacheTestEnv {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "tp0073.db")})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	masterRaw := sha256.Sum256([]byte("tp0073-master-kek"))
	kek, err := vault.NewStaticKEKProvider("kek_tp0073_v1", masterRaw[:])
	if err != nil {
		t.Fatalf("NewStaticKEKProvider: %v", err)
	}
	vs, err := vault.NewStore(vault.Config{DB: st.RawDB(), KEK: kek, PostShredHook: st.CheckpointWAL})
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	orgA, _ := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "org-a-73", DisplayName: "Org A"})
	orgB, _ := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "org-b-73", DisplayName: "Org B"})
	pA1, _ := st.Tenancy().CreateProject(ctx, orgA.ID, port.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	pA2, _ := st.Tenancy().CreateProject(ctx, orgA.ID, port.CreateProjectParams{Slug: "p2", DisplayName: "P2"})
	pB1, _ := st.Tenancy().CreateProject(ctx, orgB.ID, port.CreateProjectParams{Slug: "pb", DisplayName: "PB"})
	eA1, _ := st.Tenancy().CreateEnvironment(ctx, orgA.ID, pA1.ID, port.CreateEnvironmentParams{Slug: "prod"})
	eA2, _ := st.Tenancy().CreateEnvironment(ctx, orgA.ID, pA2.ID, port.CreateEnvironmentParams{Slug: "prod"})
	eB1, _ := st.Tenancy().CreateEnvironment(ctx, orgB.ID, pB1.ID, port.CreateEnvironmentParams{Slug: "prod"})
	now := int64(1760000000000)
	if _, err := st.RawDB().ExecContext(ctx, `INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES (?, ?, 'CACHE_STRATEGY', 'pub_73', 'official', ?)`, "pkg_73", "semantic-cache-73", now); err != nil {
		t.Fatalf("seed extension_packages: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `INSERT INTO extension_installations (id, package_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'ENABLED_ACTIVE', '{}', 1, ?, ?)`, "ins_73", "pkg_73", now, now); err != nil {
		t.Fatalf("seed extension_installations: %v", err)
	}
	return cacheTestEnv{st: st, vs: vs, orgA: orgA.ID, orgB: orgB.ID, pA1: pA1.ID, pA2: pA2.ID, pB1: pB1.ID, eA1: eA1.ID, eA2: eA2.ID, eB1: eB1.ID, extID: "ins_73"}
}

func enabledCachePolicy() engine.EffectivePolicy {
	ttl := int64(300)
	return engine.EffectivePolicy{HasResponseCache: true, ResponseCacheEnabled: true, ResponseCacheTTLSeconds: &ttl}
}

func TestTP0073ExactCacheHeaderBypassesAndTiers(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	newEC := func() *ExactCache {
		ec, err := NewExactCache(Config{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }})
		if err != nil {
			t.Fatalf("NewExactCache: %v", err)
		}
		return ec
	}
	ec := newEC()
	prompt := []byte(`{"model":"gpt-4o","temperature":0,"messages":[{"role":"user","content":"identical prompt Q"}]}`)
	base := KeyInput{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, PolicyRevision: "rev_1", ModelDeploymentID: "dpl_1", Model: "gpt-4o", PolicyVersion: "v1", RequestBody: prompt}

	// AC-044-02: X-Tanpopo-No-Cache: true -> BYPASS.
	el, _ := ec.EvaluateEligibility(http.Header{"X-Tanpopo-No-Cache": []string{"true"}}, enabledCachePolicy(), base)
	if el.Eligible || el.BypassReason != "x_tanpopo_no_cache" {
		t.Fatalf("X-Tanpopo-No-Cache must bypass, got %+v", el)
	}
	// Case-insensitive value; "false" does not bypass.
	el, _ = ec.EvaluateEligibility(http.Header{"X-Tanpopo-No-Cache": []string{"TRUE"}}, enabledCachePolicy(), base)
	if el.Eligible {
		t.Fatalf("X-Tanpopo-No-Cache TRUE must bypass")
	}
	el, _ = ec.EvaluateEligibility(http.Header{"X-Tanpopo-No-Cache": []string{"false"}}, enabledCachePolicy(), base)
	if !el.Eligible {
		t.Fatalf("X-Tanpopo-No-Cache false must stay eligible, got %+v", el)
	}
	// ZDR scope bypass.
	zdr := base
	zdr.ZDR = true
	el, _ = ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), zdr)
	if el.Eligible || el.BypassReason != "zdr_policy" {
		t.Fatalf("ZDR must bypass, got %+v", el)
	}
	// Stateful (previous_response_id) bypass.
	stateful := base
	stateful.RequestBody = []byte(`{"model":"gpt-4o","temperature":0,"previous_response_id":"resp_1","messages":[{"role":"user","content":"hi"}]}`)
	el, _ = ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), stateful)
	if el.Eligible || el.BypassReason != "stateful_request" {
		t.Fatalf("stateful must bypass, got %+v", el)
	}
	// Forced tool side-effect bypass.
	toolForced := base
	toolForced.RequestBody = []byte(`{"model":"gpt-4o","temperature":0,"tool_choice":{"type":"function","function":{"name":"refund"}},"messages":[{"role":"user","content":"hi"}]}`)
	el, _ = ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), toolForced)
	if el.Eligible || el.BypassReason != "tool_side_effect" {
		t.Fatalf("forced tool must bypass, got %+v", el)
	}

	// AC-044-01: repeat -> HIT_L2 on a fresh instance, then HIT_L1
	// after promotion; 0 spend is the gateway's settled path.
	elOK, err := ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), base)
	if err != nil || !elOK.Eligible {
		t.Fatalf("eligible expected: %+v err=%v", elOK, err)
	}
	payload := []byte(`{"id":"chatcmpl-73","choices":[{"message":{"role":"assistant","content":"cached"}}]}`)
	if err := ec.Store(ctx, env.orgA, env.pA1, env.eA1, "dpl_1", elOK.CacheKeySHA256, payload, 300); err != nil {
		t.Fatalf("Store: %v", err)
	}
	// L1 is shared across instances over one DB in-process: the
	// storing instance's L1 serves HIT_L1 anywhere. An L1-disabled
	// instance proves the L2 (DB) tier independently.
	fresh := newEC()
	got, tier, err := fresh.LookupWithTier(ctx, env.orgA, env.pA1, env.eA1, elOK.CacheKeySHA256)
	if err != nil || tier != TierHitL1 || string(got) != string(payload) {
		t.Fatalf("shared-L1 instance must HIT_L1, got tier=%q err=%v", tier, err)
	}
	l2Only, err := NewExactCache(Config{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }, L1MaxEntries: -1})
	if err != nil {
		t.Fatalf("NewExactCache L2-only: %v", err)
	}
	got, tier, err = l2Only.LookupWithTier(ctx, env.orgA, env.pA1, env.eA1, elOK.CacheKeySHA256)
	if err != nil || tier != TierHitL2 || string(got) != string(payload) {
		t.Fatalf("L1-disabled instance must HIT_L2, got tier=%q err=%v", tier, err)
	}

	// AC-044-03: policy_version bump -> different key -> MISS.
	bumped := base
	bumped.PolicyVersion = "v2"
	elBump, _ := ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), bumped)
	if elBump.CacheKeySHA256 == elOK.CacheKeySHA256 {
		t.Fatalf("policy_version bump must change the 9-tuple key")
	}
	if _, err := ec.Lookup(ctx, env.orgA, env.pA1, env.eA1, elBump.CacheKeySHA256); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("bumped policy lookup must MISS, got %v", err)
	}
	// Residency change also partitions.
	res := base
	res.ResidencyZone = "EU_CENTRAL_1"
	elRes, _ := ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), res)
	if elRes.CacheKeySHA256 == elOK.CacheKeySHA256 {
		t.Fatalf("residency_zone must partition the 9-tuple key")
	}

	// Stats + scoped invalidation (BR-044-03).
	stats, err := ec.Stats(ctx, env.orgA, env.pA1, env.eA1)
	if err != nil || stats.LiveEntries != 1 {
		t.Fatalf("Stats live=1 expected, got %+v err=%v", stats, err)
	}
	n, err := ec.InvalidateProject(ctx, env.orgA, env.pA1, env.eA1)
	if err != nil || n != 1 {
		t.Fatalf("InvalidateProject n=1 expected, got %d err=%v", n, err)
	}
	// Shared L1: invalidation clears every instance's L1 over this DB,
	// so the next lookup anywhere MISSes (AC-044-03).
	if _, err := fresh.Lookup(ctx, env.orgA, env.pA1, env.eA1, elOK.CacheKeySHA256); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("post-invalidation lookup must MISS, got %v", err)
	}
	fresh2 := newEC()
	if _, err := fresh2.Lookup(ctx, env.orgA, env.pA1, env.eA1, elOK.CacheKeySHA256); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("post-invalidation lookup must MISS, got %v", err)
	}
}

type hangingResolver struct{ delay time.Duration }

func (r hangingResolver) ResolveSemanticCandidates(ctx context.Context, in extport.CacheLookupInput) (extport.CacheLookupOutput, error) {
	select {
	case <-time.After(r.delay):
		return extport.CacheLookupOutput{}, nil
	case <-ctx.Done():
		return extport.CacheLookupOutput{}, ctx.Err()
	}
}

type foreignResolver struct{}

func (foreignResolver) ResolveSemanticCandidates(ctx context.Context, in extport.CacheLookupInput) (extport.CacheLookupOutput, error) {
	return extport.CacheLookupOutput{RankedCandidates: []extport.SemanticCandidate{{EntryID: "foreign_entry", SimilarityBPS: 9999}}}, nil
}

func TestTP0073SemanticCacheGuardsAndFailOpen(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	newSC := func(resolver extport.CacheStrategyResolver) *SemanticCache {
		sc, err := NewSemanticCache(SemanticConfig{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }, Resolver: resolver})
		if err != nil {
			t.Fatalf("NewSemanticCache: %v", err)
		}
		return sc
	}
	sc := newSC(nil)
	// Floor < 9500 rejected fail-closed (422 invalid_similarity_floor).
	bad := SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticLiveServe, SimilarityFloorBPS: 9000}
	if _, err := sc.UpsertNamespace(ctx, bad); !errors.Is(err, ErrInvalidSimilarityFloor) {
		t.Fatalf("floor 9000 must be rejected, got %v", err)
	}
	ns, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticLiveServe, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("UpsertNamespace: %v", err)
	}
	part := SemanticPartition{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, Model: "gpt-4o", ToolsSHA256: "tools73", SchemaSHA256: "schema73", ResidencyZone: "GLOBAL", PolicyVersion: "v1"}
	acl := ACLFingerprintSHA256("principal:vk_1")
	storePrompt := "What is the refund policy for annual plans?"
	payload := []byte(`{"id":"chatcmpl-sem","choices":[{"message":{"role":"assistant","content":"Refunds within 30 days."}}]}`)
	entryID, err := sc.StoreSemantic(ctx, ns, part, storePrompt, acl, false, payload)
	if err != nil || entryID == "" {
		t.Fatalf("StoreSemantic: id=%q err=%v", entryID, err)
	}

	// AC-045-01: near-paraphrase in same partition/ACL -> HIT_SEMANTIC.
	query := "What is the refund policy for annual plan?"
	res, err := sc.LookupSemantic(ctx, part, query, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("LookupSemantic: %v", err)
	}
	if res.Outcome != "HIT_SEMANTIC" || string(res.Body) != string(payload) {
		t.Fatalf("expected HIT_SEMANTIC, got outcome=%q reason=%q bps=%d", res.Outcome, res.Reason, res.SimilarityBPS)
	}

	// AC-045-02: Project B partition -> MISS.
	partB := part
	partB.ProjectID = env.pA2
	partB.EnvID = env.eA2
	// Namespace exists only for (pA1,eA1); B partition has none -> MISS.
	res, _ = sc.LookupSemantic(ctx, partB, query, acl, false, SemanticLiveServe)
	if res.Outcome == "HIT_SEMANTIC" {
		t.Fatalf("cross-project semantic hit must never happen")
	}
	// ACL mismatch -> MISS.
	res, _ = sc.LookupSemantic(ctx, part, query, ACLFingerprintSHA256("principal:vk_other"), false, SemanticLiveServe)
	if res.Outcome == "HIT_SEMANTIC" {
		t.Fatalf("ACL-mismatched semantic hit must never happen")
	}
	// Negated prompt -> BYPASS.
	res, _ = sc.LookupSemantic(ctx, part, "What is not the refund policy for annual plans?", acl, false, SemanticLiveServe)
	if res.Outcome != "BYPASS" || res.Reason != "negation_guard" {
		t.Fatalf("negated prompt must BYPASS, got %+v", res)
	}
	// Tools present -> BYPASS.
	res, _ = sc.LookupSemantic(ctx, part, query, acl, true, SemanticLiveServe)
	if res.Outcome != "BYPASS" || res.Reason != "tools_present" {
		t.Fatalf("tools prompt must BYPASS, got %+v", res)
	}
	// Cross-project AAD reject: decrypting the sealed entry under
	// Project B's DEK (different AAD binding) must fail closed.
	globalSemanticStore.RLock()
	entry := globalSemanticStore.m[sc.semanticKeyFor(entryID)]
	globalSemanticStore.RUnlock()
	partitionKey, _ := part.PartitionKeySHA256(ns.PartitionSaltSHA256)
	if _, err := env.vs.UnsealProjectBlob(ctx, env.orgA, env.pA2, vault.RecordKindCacheEntry, partitionKey+"|"+entryID, entry.nonce, entry.ciphertext); err == nil {
		t.Fatalf("cross-project AAD decrypt must fail")
	}

	// AC-045-03: hung plugin (50ms) vs 15ms budget -> fail-open MISS.
	scHung := newSC(hangingResolver{delay: 50 * time.Millisecond})
	// Entries are process-local to sc; re-store into the hung instance.
	if _, err := scHung.StoreSemantic(ctx, ns, part, storePrompt, acl, false, payload); err != nil {
		t.Fatalf("hung StoreSemantic: %v", err)
	}
	start := time.Now()
	res, err = scHung.LookupSemantic(ctx, part, query, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("hung lookup must fail open without error, got %v", err)
	}
	if res.Outcome != "CACHE_MISS" || res.Reason != "plugin_fault_fail_open" {
		t.Fatalf("hung plugin must fail open to CACHE_MISS, got %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 45*time.Millisecond {
		t.Fatalf("15ms plugin budget breached: elapsed=%v", elapsed)
	}
	// Foreign-entry plugin output rejected wholesale -> fail-open MISS.
	scForeign := newSC(foreignResolver{})
	if _, err := scForeign.StoreSemantic(ctx, ns, part, storePrompt, acl, false, payload); err != nil {
		t.Fatalf("foreign StoreSemantic: %v", err)
	}
	res, _ = scForeign.LookupSemantic(ctx, part, query, acl, false, SemanticLiveServe)
	if res.Outcome != "CACHE_MISS" || res.Reason != "plugin_fault_fail_open" {
		t.Fatalf("foreign entry must fail open, got %+v", res)
	}

	// SHADOW_LOG_ONLY: would-hit is logged, never served.
	nsShadow, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticShadowLogOnly, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("shadow UpsertNamespace: %v", err)
	}
	res, _ = sc.LookupSemantic(ctx, part, query, acl, false, SemanticLiveServe)
	if res.Outcome != "CACHE_MISS" || !res.ShadowWouldHit {
		t.Fatalf("shadow mode must MISS with would-hit logged, got %+v", res)
	}
	_ = nsShadow

	// Flush drops entries (BR-045-03).
	n, err := sc.FlushNamespace(ctx, env.orgA, env.pA1, env.eA1)
	if err != nil || n != 1 {
		t.Fatalf("FlushNamespace n=1 expected, got %d err=%v", n, err)
	}
}

func TestTP0073PromptCacheOptimizer(t *testing.T) {
	// AC-046-01: permuted tool parameter keys -> byte-identical prefix.
	turn1 := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"f","parameters":{"b":1,"a":{"y":2,"x":3}}}}],"messages":[{"role":"user","content":"hi"}]}`)
	turn2 := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"f","parameters":{"a":{"x":3,"y":2},"b":1}}}],"messages":[{"role":"user","content":"hi"}]}`)
	c1, ch1, err := CanonicalizeToolParameters(turn1)
	if err != nil || !ch1 {
		t.Fatalf("canonicalize turn1: changed=%v err=%v", ch1, err)
	}
	c2, _, err := CanonicalizeToolParameters(turn2)
	if err != nil {
		t.Fatalf("canonicalize turn2: %v", err)
	}
	if string(c1) != string(c2) {
		t.Fatalf("permuted tool keys must canonicalize byte-identical\n t1=%s\n t2=%s", c1, c2)
	}

	longText := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 220) // ~10k chars -> >1024 est tokens
	longBody := []byte(`{"model":"m","system":"` + longText + `","messages":[{"role":"user","content":"` + longText + `"}]}`)

	// AUTO_5M_DEFAULT injects without ttl; total blocks <= 4.
	res, err := InjectPromptCacheBreakpoints(longBody, PromptCacheAuto5MDefault, true)
	if err != nil {
		t.Fatalf("inject AUTO: %v", err)
	}
	if res.Injected == 0 {
		t.Fatalf("long prompt must inject >= 1 breakpoint")
	}
	if strings.Count(string(res.Body), `"cache_control"`) > MaxPromptCacheBreakpoints {
		t.Fatalf("vendor limit 4 breached: %s", res.Body)
	}
	if strings.Contains(string(res.Body), `"ttl"`) {
		t.Fatalf("AUTO_5M must not carry 1h ttl: %s", res.Body)
	}
	// EXTENDED_1H_OPT_IN carries ttl 1h.
	res1h, err := InjectPromptCacheBreakpoints(longBody, PromptCacheExtended1HOptIn, true)
	if err != nil || !strings.Contains(string(res1h.Body), `"ttl":"1h"`) {
		t.Fatalf("EXTENDED_1H must carry ttl, res=%+v err=%v", res1h.Injected, err)
	}

	// AC-046-02: 4 caller blocks preserved, 0 injected.
	callerBody := []byte(`{"model":"m","messages":[
		{"role":"user","content":[{"type":"text","text":"` + longText + `","cache_control":{"type":"ephemeral"}}]},
		{"role":"user","content":[{"type":"text","text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}}]},
		{"role":"user","content":[{"type":"text","text":"b","cache_control":{"type":"ephemeral"}}]},
		{"role":"user","content":[{"type":"text","text":"c","cache_control":{"type":"ephemeral"}}]}
	]}`)
	resCaller, err := InjectPromptCacheBreakpoints(callerBody, PromptCacheAuto5MDefault, true)
	if err != nil {
		t.Fatalf("inject caller: %v", err)
	}
	if resCaller.Injected != 0 || resCaller.ExistingCaller != 4 {
		t.Fatalf("caller 4 blocks must be preserved with 0 injected, got %+v", resCaller)
	}
	if strings.Count(string(resCaller.Body), `"cache_control"`) != 4 {
		t.Fatalf("caller blocks must survive verbatim count=4: %s", resCaller.Body)
	}

	// AC-046-03: short prompt and non-caching target inject 0.
	shortBody := []byte(`{"model":"m","messages":[{"role":"user","content":"tiny prompt"}]}`)
	resShort, err := InjectPromptCacheBreakpoints(shortBody, PromptCacheExtended1HOptIn, true)
	if err != nil || resShort.Injected != 0 || strings.Contains(string(resShort.Body), "cache_control") {
		t.Fatalf("short prompt must inject 0 markers and 0 1h surcharges, got %+v", resShort)
	}
	resNonCache, err := InjectPromptCacheBreakpoints(longBody, PromptCacheAuto5MDefault, false)
	if err != nil || resNonCache.Injected != 0 {
		t.Fatalf("non-caching target must inject 0, got %+v", resNonCache)
	}
	// OFF policy injects 0.
	resOff, err := InjectPromptCacheBreakpoints(longBody, PromptCacheOff, true)
	if err != nil || resOff.Injected != 0 {
		t.Fatalf("OFF policy must inject 0, got %+v", resOff)
	}
	// Invalid policy fails closed.
	if _, err := InjectPromptCacheBreakpoints(longBody, PromptCachePolicy("BOGUS"), true); !errors.Is(err, ErrInvalidPromptCachePolicy) {
		t.Fatalf("bogus policy must fail closed, got %v", err)
	}

	// BR-046-03 net savings integer pico math.
	sav, err := NewPromptCacheSavings("1000000000000000000000000000", "250000000000000000000000000")
	if err != nil {
		t.Fatalf("NewPromptCacheSavings: %v", err)
	}
	if sav.NetSavingsPicos != "750000000000000000000000000" {
		t.Fatalf("net savings mismatch: %s", sav.NetSavingsPicos)
	}
	neg, err := ComputeNetSavingsPicos("100", "250")
	if err != nil || neg != "-150" {
		t.Fatalf("negative net expected -150, got %q err=%v", neg, err)
	}
}

// TestTP0073SemanticStoreSideGuards pins SA H2/M1/M2 remediation:
// negated and tool-bearing stores are refused, entity-mismatched
// queries never serve, same-entity paraphrases still hit.
func TestTP0073SemanticStoreSideGuards(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	sc, err := NewSemanticCache(SemanticConfig{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }})
	if err != nil {
		t.Fatalf("NewSemanticCache: %v", err)
	}
	ns, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticLiveServe, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("UpsertNamespace: %v", err)
	}
	part := SemanticPartition{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, Model: "gpt-4o", ToolsSHA256: "tools73", SchemaSHA256: "schema73", ResidencyZone: "GLOBAL", PolicyVersion: "v1"}
	acl := ACLFingerprintSHA256("principal:vk_1")
	payload := []byte(`{"id":"chatcmpl-guard","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)

	// H2: negated prompt refused on store.
	longNeg := "Explain whether the Acme refund policy covers annual plans and whether the enterprise portal does not include industrial pretreatment purchases under the renewal window exceptions"
	if _, err := sc.StoreSemantic(ctx, ns, part, longNeg, acl, false, payload); !errors.Is(err, ErrSemanticNegatedPrompt) {
		t.Fatalf("negated store must be refused, got %v", err)
	}
	// M2: tool-bearing store refused.
	if _, err := sc.StoreSemantic(ctx, ns, part, "Explain the Acme refund policy for annual plans", acl, true, payload); !errors.Is(err, ErrSemanticToolsPresent) {
		t.Fatalf("tool-bearing store must be refused, got %v", err)
	}
	// M1: entity guard — Acme stored, Globex twin must MISS;
	// same-entity paraphrase must HIT.
	storePrompt := "Explain whether the Acme refund policy covers annual plans purchased through the enterprise portal during the renewal window and what exceptions apply to multi year commitments"
	if _, err := sc.StoreSemantic(ctx, ns, part, storePrompt, acl, false, payload); err != nil {
		t.Fatalf("StoreSemantic Acme: %v", err)
	}
	globex := "Explain whether the Globex refund policy covers annual plans purchased through the enterprise portal during the renewal window and what exceptions apply to multi year commitments"
	res, err := sc.LookupSemantic(ctx, part, globex, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("LookupSemantic Globex: %v", err)
	}
	if res.Outcome == "HIT_SEMANTIC" {
		t.Fatalf("entity-mismatched query must never serve (M1), got HIT bps=%d", res.SimilarityBPS)
	}
	acmeTwin := "Explain whether the Acme refund policy covers annual plan purchased through the enterprise portal during the renewal window and what exceptions apply to multi year commitments"
	res, err = sc.LookupSemantic(ctx, part, acmeTwin, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("LookupSemantic Acme twin: %v", err)
	}
	if res.Outcome != "HIT_SEMANTIC" {
		t.Fatalf("same-entity paraphrase must HIT, got outcome=%q reason=%q bps=%d", res.Outcome, res.Reason, res.SimilarityBPS)
	}
	// CR remediation: re-storing the same deterministic entry must
	// not drift entry_count upward.
	if _, err := sc.StoreSemantic(ctx, ns, part, storePrompt, acl, false, payload); err != nil {
		t.Fatalf("re-store: %v", err)
	}
	got, found, err := sc.GetNamespace(ctx, env.orgA, env.pA1, env.eA1)
	if err != nil || !found {
		t.Fatalf("GetNamespace: found=%v err=%v", found, err)
	}
	if got.EntryCount != 1 {
		t.Fatalf("entry_count drift: got %d, want 1 after overwrite", got.EntryCount)
	}
}

// TestTP0073SemanticConjunction pins SA H3 + CR Required 1 semantics:
// serving requires route∧namespace LIVE; either SHADOW logs a
// would-hit and never serves; storing works under SHADOW namespaces.
func TestTP0073SemanticConjunction(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	sc, err := NewSemanticCache(SemanticConfig{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }})
	if err != nil {
		t.Fatalf("NewSemanticCache: %v", err)
	}
	part := SemanticPartition{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, Model: "gpt-4o", ToolsSHA256: "tools73", SchemaSHA256: "schema73", ResidencyZone: "GLOBAL", PolicyVersion: "v1"}
	acl := ACLFingerprintSHA256("principal:vk_1")
	payload := []byte(`{"id":"chatcmpl-conj","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	prompt := "What is the refund policy for annual plans?"

	// Namespace created SHADOW: storing still works (CR1), serving never.
	nsShadow, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticShadowLogOnly, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("UpsertNamespace shadow: %v", err)
	}
	if _, err := sc.StoreSemantic(ctx, nsShadow, part, prompt, acl, false, payload); err != nil {
		t.Fatalf("shadow store must be allowed: %v", err)
	}
	query := "What is the refund policy for annual plan?"
	// route LIVE + ns SHADOW -> would-hit logged, never serves.
	res, _ := sc.LookupSemantic(ctx, part, query, acl, false, SemanticLiveServe)
	if res.Outcome == "HIT_SEMANTIC" || !res.ShadowWouldHit {
		t.Fatalf("ns SHADOW must shadow-log, got %+v", res)
	}
	// Promote namespace LIVE; route SHADOW -> still never serves.
	nsLive, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticLiveServe, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("UpsertNamespace live: %v", err)
	}
	_ = nsLive
	res, _ = sc.LookupSemantic(ctx, part, query, acl, false, SemanticShadowLogOnly)
	if res.Outcome == "HIT_SEMANTIC" || !res.ShadowWouldHit {
		t.Fatalf("route SHADOW must shadow-log even with ns LIVE (H3), got %+v", res)
	}
	// Both LIVE -> serves. Route OFF -> bypass.
	res, _ = sc.LookupSemantic(ctx, part, query, acl, false, SemanticLiveServe)
	if res.Outcome != "HIT_SEMANTIC" {
		t.Fatalf("both LIVE must serve, got %+v", res)
	}
	res, _ = sc.LookupSemantic(ctx, part, query, acl, false, SemanticOff)
	if res.Outcome != "BYPASS" || res.Reason != "route_off" {
		t.Fatalf("route OFF must bypass, got %+v", res)
	}
}

// TestTP0073PerScopeEviction pins SA M3 remediation: filling one
// tenant scope never evicts another scope's L1/semantic entries.
func TestTP0073PerScopeEviction(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	nowFn := func() int64 { return 1760000000000 }
	ec, err := NewExactCache(Config{DB: env.st.RawDB(), Vault: env.vs, NowMs: nowFn, L1MaxEntries: 2})
	if err != nil {
		t.Fatalf("NewExactCache: %v", err)
	}
	payload := []byte(`{"id":"chatcmpl-scope"}`)
	keyB := strings.Repeat("b", 64)
	if err := ec.Store(ctx, env.orgA, env.pA2, env.eA2, "dpl_1", keyB, payload, 300); err != nil {
		t.Fatalf("store scope B: %v", err)
	}
	for i := 0; i < 4; i++ {
		k := strings.Repeat("a", 62) + string(rune('0'+i)) + "x"
		if err := ec.Store(ctx, env.orgA, env.pA1, env.eA1, "dpl_1", k, payload, 300); err != nil {
			t.Fatalf("store scope A %d: %v", i, err)
		}
	}
	// Scope B entry survives scope A pressure (L1 hit, sealed decrypt).
	if _, tier, err := ec.LookupWithTier(ctx, env.orgA, env.pA2, env.eA2, keyB); err != nil || tier != TierHitL1 {
		t.Fatalf("scope B L1 entry must survive scope A pressure, tier=%q err=%v", tier, err)
	}
	// Counters are process-shared across instances (SA L1): a fresh
	// instance over the same DB/vault reads the recorded hit.
	fresh, err := NewExactCache(Config{DB: env.st.RawDB(), Vault: env.vs, NowMs: nowFn})
	if err != nil {
		t.Fatalf("fresh ExactCache: %v", err)
	}
	if fresh.Counters().HitsL1 < 1 {
		t.Fatalf("shared counters must show HIT_L1 across instances, got %+v", fresh.Counters())
	}
	// 1e-999 temperature is NOT zero (CR Nit remediation).
	bad := KeyInput{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, PolicyRevision: "rev_1", ModelDeploymentID: "dpl_1", RequestBody: []byte(`{"model":"m","temperature":1e-999,"messages":[{"role":"user","content":"hi"}]}`)}
	el, _ := ec.EvaluateEligibility(http.Header{}, enabledCachePolicy(), bad)
	if el.Eligible {
		t.Fatalf("temperature 1e-999 must not read as zero")
	}
}

// TestTP0073EntityCaseGuard pins SA round-2 Medium: entity
// symmetric-difference includes exactly-one-side-empty in both
// directions; both-sides-lowercase still serves.
func TestTP0073EntityCaseGuard(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	sc, err := NewSemanticCache(SemanticConfig{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }})
	if err != nil {
		t.Fatalf("NewSemanticCache: %v", err)
	}
	ns, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticLiveServe, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("UpsertNamespace: %v", err)
	}
	part := SemanticPartition{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, Model: "gpt-4o", ToolsSHA256: "tools73", SchemaSHA256: "schema73", ResidencyZone: "GLOBAL", PolicyVersion: "v1"}
	acl := ACLFingerprintSHA256("principal:vk_1")
	payload := []byte(`{"id":"chatcmpl-case","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)

	// Direction 1: capitalized store, all-lowercase twin query -> blocked.
	capsStore := "Explain whether the Acme refund policy covers annual plans purchased through the enterprise portal during the renewal window and what exceptions apply to multi year commitments"
	if _, err := sc.StoreSemantic(ctx, ns, part, capsStore, acl, false, payload); err != nil {
		t.Fatalf("StoreSemantic caps: %v", err)
	}
	lowerQuery := "explain whether the acme refund policy covers annual plans purchased through the enterprise portal during the renewal window and what exceptions apply to multi year commitments"
	res, err := sc.LookupSemantic(ctx, part, lowerQuery, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("lookup lowercase vs caps store: %v", err)
	}
	if res.Outcome == "HIT_SEMANTIC" {
		t.Fatalf("one-side-empty entity conflict must block (SA round-2 M), got HIT")
	}

	// Direction 2: lowercase store, capitalized query -> blocked.
	lowerStore := "describe the billing export format for quarterly invoices and how totals are grouped by payment method"
	if _, err := sc.StoreSemantic(ctx, ns, part, lowerStore, acl, false, payload); err != nil {
		t.Fatalf("StoreSemantic lower: %v", err)
	}
	capsQuery := "Describe the Globex billing export format for quarterly invoices and how totals are grouped by payment method"
	res, err = sc.LookupSemantic(ctx, part, capsQuery, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("lookup caps vs lower store: %v", err)
	}
	if res.Outcome == "HIT_SEMANTIC" {
		t.Fatalf("one-side-empty entity conflict must block reverse direction, got HIT bps=%d", res.SimilarityBPS)
	}
	// Both-sides-lowercase paraphrase still hits (heuristic limit).
	lowerTwin := "describe the billing export format for quarterly invoice and how totals are grouped by payment method"
	res, err = sc.LookupSemantic(ctx, part, lowerTwin, acl, false, SemanticLiveServe)
	if err != nil {
		t.Fatalf("lookup lower twin: %v", err)
	}
	if res.Outcome != "HIT_SEMANTIC" {
		t.Fatalf("both-sides-lowercase must still serve, got outcome=%q reason=%q", res.Outcome, res.Reason)
	}
}

// TestTP0073ConcurrentStoreLookupFlushRace pins SA round-2 High
// remediation: concurrent store+lookup+flush must be race-clean
// under one-lock discipline (run with -race in CI matrix).
func TestTP0073ConcurrentStoreLookupFlushRace(t *testing.T) {
	ctx := context.Background()
	env := setupCacheTestEnv(t)
	sc, err := NewSemanticCache(SemanticConfig{DB: env.st.RawDB(), Vault: env.vs, NowMs: func() int64 { return 1760000000000 }})
	if err != nil {
		t.Fatalf("NewSemanticCache: %v", err)
	}
	ns, err := sc.UpsertNamespace(ctx, SemanticNamespace{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, ExtensionInstallationID: env.extID, Mode: SemanticLiveServe, SimilarityFloorBPS: 9500, TTLMs: 3600000})
	if err != nil {
		t.Fatalf("UpsertNamespace: %v", err)
	}
	part := SemanticPartition{OrgID: env.orgA, ProjectID: env.pA1, EnvID: env.eA1, Model: "gpt-4o", ToolsSHA256: "tools73", SchemaSHA256: "schema73", ResidencyZone: "GLOBAL", PolicyVersion: "v1"}
	acl := ACLFingerprintSHA256("principal:vk_1")
	payload := []byte(`{"id":"chatcmpl-race","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				prompt := "What is the refund policy for annual plans question number " + string(rune('0'+g)) + string(rune('0'+i%10))
				if _, err := sc.StoreSemantic(ctx, ns, part, prompt, acl, false, payload); err != nil {
					errs <- err
					return
				}
				if _, err := sc.LookupSemantic(ctx, part, "What is the refund policy for annual plan?", acl, false, SemanticLiveServe); err != nil {
					errs <- err
					return
				}
			}
		}(g)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			_, _ = sc.FlushNamespace(ctx, env.orgA, env.pA1, env.eA1)
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent store/lookup/flush error: %v", err)
	}
}
