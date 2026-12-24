// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package cache implements Tanpopo's default-disabled, strictly tenant-isolated
// Exact-Match Response Cache (CR-09, CT-28, FMEA-03 / TP-IMP-0041).
//
// TP-IMP-0073 (FEAT-044/DOM-07) extends the key to the ratified 9-tuple
// when the caller supplies a logical model (org, project, env, model,
// canonical_messages_sha256, tools_sha256, schema_sha256, residency_zone,
// policy_version), adds the L1 in-memory tier in front of the SQLite/PG
// L2 tier, honors X-Tanpopo-No-Cache, and exposes scoped invalidation
// and tenant analytics.
//
// Invariants:
//   - Disabled at every scope unless explicitly enabled via RESPONSE_CACHE policy.
//   - Only deterministic non-streaming temperature==0 requests without
//     Cache-Control: no-store/no-cache are eligible.
//   - Errors, truncated payloads, and tool-calling responses are never cached.
//   - Keys equal SHA-256(JCS({ org_id, project_id, env_id, policy_revision,
//     model_deployment_id, tools_schema_hash, canonical_request })).
//   - Values are sealed in AES-256-GCM under the tenant Project DEK with
//     ProjectRecordAAD(..., RecordKindCacheEntry, cache_key_sha256).
package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const (
	defaultCacheTTLSeconds   int64 = 300
	defaultMaxCacheEntrySize int64 = 1 << 20 // 1 MiB
)

var (
	// ErrCacheMiss indicates no valid cached entry was found for the exact key.
	ErrCacheMiss = errors.New("cache: miss")
	// ErrUndecryptable indicates a persisted entry cannot be decrypted because its Project DEK or external root key is destroyed.
	ErrUndecryptable = errors.New("cache: entry permanently undecryptable")
	// ErrInvalidConfig indicates missing ExactCache dependencies.
	ErrInvalidConfig = errors.New("cache: invalid exact cache configuration")
)

// Tier names returned by LookupWithTier (FEAT-044 AC-044-01).
const (
	TierHitL1 = "HIT_L1"
	TierHitL2 = "HIT_L2"
)

// defaultL1MaxEntries bounds the in-memory L1 tier (FEAT-044 multi-tier).
const defaultL1MaxEntries = 1024

// l1Entry holds the SEALED blob only (never plaintext): an L1 hit must
// still decrypt under the current Project DEK, so a DEK shred makes
// L1-resident entries unrecoverable exactly like L2 (AC-044-03).
type l1Entry struct {
	nonce       []byte
	ciphertext  []byte
	expiresAtMs int64
}

// Config configures ExactCache fail-closed.
type Config struct {
	DB            *sql.DB
	Vault         *vault.Store
	NowMs         func() int64
	MaxEntryBytes int64
	// L1MaxEntries bounds the in-memory L1 tier; <= 0 uses the default.
	// A negative value disables the L1 tier entirely.
	L1MaxEntries int
}

// ExactCache manages Project DEK-encrypted exact-match response cache entries in SQLite or PostgreSQL 16 FORCE RLS.
type ExactCache struct {
	db            *sql.DB
	dialect       port.Dialect
	vault         *vault.Store
	nowMs         func() int64
	maxEntryBytes int64

	// L1 sealed blobs live in the process-global store keyed by DB
	// identity (see globalL1Store): the gateway instance and the admin
	// instance over the same DB share one L1, so an admin invalidation
	// can never leave a stale gateway L1 hit (AC-044-03).
	l1MaxEntries int
}

// sharedExactCounters holds process-global exact-cache outcome
// counters keyed by DB identity (SA L1 remediation): the gateway
// instance records hits and the admin instance reads them in the
// analytics surface, instead of per-instance counters that always
// read zero outside the recording plane.
type sharedExactCounters struct {
	hitsL1            atomic.Int64
	hitsL2            atomic.Int64
	misses            atomic.Int64
	bypasses          atomic.Int64
	avoidedCostMicros atomic.Int64
}

var globalExactCounters sync.Map // map[string]*sharedExactCounters

func (c *ExactCache) counters() *sharedExactCounters {
	id := c.storeID()
	if v, ok := globalExactCounters.Load(id); ok {
		if sc, ok := v.(*sharedExactCounters); ok {
			return sc
		}
	}
	sc := &sharedExactCounters{}
	actual, _ := globalExactCounters.LoadOrStore(id, sc)
	if sc2, ok := actual.(*sharedExactCounters); ok {
		return sc2
	}
	return sc
}

// storeID is the process-shared store identity: DB handle + vault
// handle composite, so gateway/admin instances over the same DB and
// vault share L1/counters while distinct DB lifetimes never mix.
func (c *ExactCache) storeID() string {
	return fmt.Sprintf("%p|%p", c.db, c.vault)
}

// NewExactCache constructs a fail-closed ExactCache.
func NewExactCache(cfg Config) (*ExactCache, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB required", ErrInvalidConfig)
	}
	if cfg.Vault == nil {
		return nil, fmt.Errorf("%w: non-nil *vault.Store required", ErrInvalidConfig)
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	maxBytes := cfg.MaxEntryBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxCacheEntrySize
	}
	l1Max := cfg.L1MaxEntries
	if l1Max == 0 {
		l1Max = defaultL1MaxEntries
	}
	return &ExactCache{
		db:            cfg.DB,
		dialect:       port.DetectDialect(context.Background(), cfg.DB),
		vault:         cfg.Vault,
		nowMs:         nowFn,
		maxEntryBytes: maxBytes,
		l1MaxEntries:  l1Max,
	}, nil
}

// CacheCounters is a process-local snapshot of exact-cache outcomes for
// the analytics surface (BR-044-03). DB-persisted entry counts come from
// Stats; these counters are pod-local by construction.
type CacheCounters struct {
	HitsL1            int64 `json:"hits_l1"`
	HitsL2            int64 `json:"hits_l2"`
	Misses            int64 `json:"misses"`
	Bypasses          int64 `json:"bypasses"`
	AvoidedCostMicros int64 `json:"avoided_cost_micros"`
}

// Counters returns the process-shared counters for this DB identity
// (gateway records, admin analytics reads — never per-instance zeros).
func (c *ExactCache) Counters() CacheCounters {
	sc := c.counters()
	return CacheCounters{
		HitsL1:            sc.hitsL1.Load(),
		HitsL2:            sc.hitsL2.Load(),
		Misses:            sc.misses.Load(),
		Bypasses:          sc.bypasses.Load(),
		AvoidedCostMicros: sc.avoidedCostMicros.Load(),
	}
}

// RecordAvoidedCostMicros accumulates avoided-cost analytics for a hit
// whose upstream spend was skipped (BR-044-03). Negative values clamp
// to zero (analytics never subtracts).
func (c *ExactCache) RecordAvoidedCostMicros(micros int64) {
	if micros <= 0 {
		return
	}
	c.counters().avoidedCostMicros.Add(micros)
}

// globalL1Key scopes L1 entries to one DB handle: distinct ExactCache
// instances over the same *sql.DB (gateway + admin planes in one
// process) share entries; distinct DBs never mix.
type globalL1Key struct {
	dbID                                    string
	orgID, projectID, envID, cacheKeySHA256 string
}

var globalL1Store = struct {
	sync.Mutex
	m map[globalL1Key]l1Entry
}{m: make(map[globalL1Key]l1Entry)}

func (c *ExactCache) l1KeyFor(orgID, projectID, envID, cacheKeySHA256 string) globalL1Key {
	return globalL1Key{
		dbID: c.storeID(), orgID: orgID, projectID: projectID,
		envID: envID, cacheKeySHA256: cacheKeySHA256,
	}
}

func (c *ExactCache) l1Get(orgID, projectID, envID, cacheKeySHA256 string) (l1Entry, bool) {
	if c.l1MaxEntries <= 0 {
		return l1Entry{}, false
	}
	now := c.nowMs()
	globalL1Store.Lock()
	defer globalL1Store.Unlock()
	k := c.l1KeyFor(orgID, projectID, envID, cacheKeySHA256)
	e, ok := globalL1Store.m[k]
	if !ok {
		return l1Entry{}, false
	}
	if e.expiresAtMs <= now {
		delete(globalL1Store.m, k)
		return l1Entry{}, false
	}
	e.nonce = append([]byte(nil), e.nonce...)
	e.ciphertext = append([]byte(nil), e.ciphertext...)
	return e, true
}

func (c *ExactCache) l1Evict(orgID, projectID, envID, cacheKeySHA256 string) {
	globalL1Store.Lock()
	defer globalL1Store.Unlock()
	delete(globalL1Store.m, c.l1KeyFor(orgID, projectID, envID, cacheKeySHA256))
}

// l1Put inserts a sealed blob under a PER-TENANT bound (SA M3
// remediation): the cap counts only this org+project scope on this
// DB identity, and pressure evicts expired then arbitrary entries of
// THE SAME scope only — one tenant can never flush another tenant's
// L1 entries.
func (c *ExactCache) l1Put(orgID, projectID, envID, cacheKeySHA256 string, nonce, ciphertext []byte, expiresAtMs int64) {
	if c.l1MaxEntries <= 0 {
		return
	}
	globalL1Store.Lock()
	defer globalL1Store.Unlock()
	dbID := c.storeID()
	now := c.nowMs()
	scopeLive := 0
	for k, e := range globalL1Store.m {
		if k.dbID != dbID || k.orgID != orgID || k.projectID != projectID {
			continue
		}
		if e.expiresAtMs <= now {
			delete(globalL1Store.m, k)
			continue
		}
		scopeLive++
	}
	for scopeLive >= c.l1MaxEntries {
		evicted := false
		for k := range globalL1Store.m {
			if k.dbID == dbID && k.orgID == orgID && k.projectID == projectID {
				delete(globalL1Store.m, k)
				scopeLive--
				evicted = true
				break
			}
		}
		if !evicted {
			break
		}
	}
	globalL1Store.m[c.l1KeyFor(orgID, projectID, envID, cacheKeySHA256)] = l1Entry{
		nonce:       append([]byte(nil), nonce...),
		ciphertext:  append([]byte(nil), ciphertext...),
		expiresAtMs: expiresAtMs,
	}
}

func (c *ExactCache) l1InvalidateScope(orgID, projectID, envID string) {
	globalL1Store.Lock()
	defer globalL1Store.Unlock()
	dbID := c.storeID()
	for k := range globalL1Store.m {
		if k.dbID == dbID && k.orgID == orgID && k.projectID == projectID && (envID == "" || k.envID == envID) {
			delete(globalL1Store.m, k)
		}
	}
}

// KeyInput holds all tenant, routing, policy, tool, and canonical request dimensions bound into the cache key.
type KeyInput struct {
	OrgID             string
	ProjectID         string
	EnvID             string
	PolicyRevision    string
	ModelDeploymentID string
	RequestBody       []byte

	// TP-IMP-0073 (FEAT-044): when Model is set, ComputeCacheKeySHA256
	// uses the ratified 9-tuple key (logical model + residency zone +
	// policy version) instead of the legacy TP-IMP-0041 envelope. Empty
	// Model keeps legacy keys byte-stable for pre-0073 entries.
	Model         string
	ResidencyZone string
	PolicyVersion string

	// ZDR marks a zero-data-retention scope: such requests always
	// bypass the exact cache (BR-044-02).
	ZDR bool
	// Stateful marks a stateful request (server-side conversation
	// state): always bypasses (BR-044-02 / AC-044-02).
	Stateful bool
}

// EligibilityResult describes whether a request is eligible for lookup/storage and holds its precomputed cache key.
type EligibilityResult struct {
	Eligible       bool
	BypassReason   string
	CacheKeySHA256 string
	TTLSeconds     int64
	MaxEntryBytes  int64
}

// EvaluateEligibility checks policy opt-in, Cache-Control directives, streaming flag, and temperature == 0,
// and computes the deterministic JCS SHA-256 cache key when eligible.
func (c *ExactCache) EvaluateEligibility(headers http.Header, effPolicy engine.EffectivePolicy, in KeyInput) (EligibilityResult, error) {
	bypass := func(reason string) (EligibilityResult, error) {
		c.counters().bypasses.Add(1)
		return EligibilityResult{Eligible: false, BypassReason: reason}, nil
	}
	if hasTanpopoNoCache(headers) {
		return bypass("x_tanpopo_no_cache")
	}
	if !effPolicy.ResponseCacheEnabled {
		return bypass("cache_disabled")
	}
	if hasNoStoreCacheControl(headers) {
		return bypass("cache_control_no_store")
	}
	if in.ZDR {
		return bypass("zdr_policy")
	}
	if in.Stateful {
		return bypass("stateful_request")
	}
	if strings.TrimSpace(in.OrgID) == "" || strings.TrimSpace(in.ProjectID) == "" ||
		strings.TrimSpace(in.EnvID) == "" || strings.TrimSpace(in.ModelDeploymentID) == "" {
		return bypass("missing_scope")
	}

	var rawObj map[string]any
	dec := json.NewDecoder(bytes.NewReader(in.RequestBody))
	dec.UseNumber()
	if err := dec.Decode(&rawObj); err != nil || rawObj == nil {
		return bypass("invalid_json")
	}
	if streamVal, hasStream := rawObj["stream"]; hasStream {
		if b, ok := streamVal.(bool); ok && b {
			return bypass("streaming_unsupported")
		}
	}
	// Stateful requests (Responses-API conversation state) and
	// side-effecting tool calls always bypass (BR-044-02 / AC-044-02).
	if isStatefulRequestObject(rawObj) {
		return bypass("stateful_request")
	}
	if forcesToolSideEffect(rawObj) {
		return bypass("tool_side_effect")
	}
	tempVal, hasTemp := rawObj["temperature"]
	if !hasTemp || !isExactZeroJSONNumber(tempVal) {
		return bypass("non_deterministic_temperature")
	}

	keySHA, err := ComputeCacheKeySHA256(in)
	if err != nil {
		return EligibilityResult{}, err
	}
	ttlSec := defaultCacheTTLSeconds
	if effPolicy.ResponseCacheTTLSeconds != nil && *effPolicy.ResponseCacheTTLSeconds > 0 {
		ttlSec = *effPolicy.ResponseCacheTTLSeconds
	}
	maxEntry := c.maxEntryBytes
	if effPolicy.ResponseCacheMaxEntryBytes != nil && *effPolicy.ResponseCacheMaxEntryBytes > 0 && *effPolicy.ResponseCacheMaxEntryBytes < maxEntry {
		maxEntry = *effPolicy.ResponseCacheMaxEntryBytes
	}
	return EligibilityResult{
		Eligible:       true,
		CacheKeySHA256: keySHA,
		TTLSeconds:     ttlSec,
		MaxEntryBytes:  maxEntry,
	}, nil
}

// ComputePolicyRevision computes a deterministic fingerprint of an EffectivePolicy for cache-key isolation.
func ComputePolicyRevision(eff engine.EffectivePolicy) string {
	doc := map[string]any{
		"has_allowed_models":     eff.HasAllowedModels,
		"allowed_models":         eff.AllowedModels,
		"denied_models":          eff.DeniedModels,
		"has_allowed_adapters":   eff.HasAllowedAdapters,
		"allowed_adapters":       eff.AllowedAdapters,
		"denied_adapters":        eff.DeniedAdapters,
		"has_allowed_regions":    eff.HasAllowedDataRegions,
		"allowed_regions":        eff.AllowedDataRegions,
		"min_trust":              eff.MinPluginTrust,
		"min_assurance":          eff.MinCapabilityAssurance,
		"max_context":            eff.MaxContextTokens,
		"max_body":               eff.MaxRequestBodyBytes,
		"rpm_limit":              eff.RPMLimit,
		"tpm_limit":              eff.TPMLimit,
		"max_concurrent_streams": eff.MaxConcurrentStreams,
		"has_response_cache":     eff.HasResponseCache,
		"cache_enabled":          eff.ResponseCacheEnabled,
		"cache_ttl_seconds":      eff.ResponseCacheTTLSeconds,
		"cache_max_entry_bytes":  eff.ResponseCacheMaxEntryBytes,
		"guardrail_hooks":        eff.GuardrailHooks,
	}
	jcs, err := audit.CanonicalizeValue(doc)
	if err != nil {
		raw, _ := json.Marshal(doc)
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(jcs)
	return hex.EncodeToString(sum[:])
}

// ComputeCacheKeySHA256 implements CR-09 / FMEA-03 canonical cache key hashing:
// SHA-256(JCS({ org_id, project_id, env_id, policy_revision, model_deployment_id, tools_schema_hash, canonical_request })).
func ComputeCacheKeySHA256(in KeyInput) (string, error) {
	canonReqBytes, err := audit.CanonicalizeJSON(in.RequestBody)
	if err != nil {
		return "", fmt.Errorf("cache: canonicalize request JSON: %w", err)
	}
	var reqMap map[string]any
	dec := json.NewDecoder(bytes.NewReader(canonReqBytes))
	dec.UseNumber()
	if err := dec.Decode(&reqMap); err != nil || reqMap == nil {
		return "", fmt.Errorf("cache: decode canonical request object: %w", err)
	}

	toolsDoc := map[string]any{
		"tools":       reqMap["tools"],
		"tool_choice": reqMap["tool_choice"],
	}
	canonToolsBytes, err := audit.CanonicalizeValue(toolsDoc)
	if err != nil {
		return "", fmt.Errorf("cache: canonicalize tools schema: %w", err)
	}
	toolsSum := sha256.Sum256(canonToolsBytes)

	// TP-IMP-0073 9-tuple key (FEAT-044 BR-044-01) when the caller
	// supplies a logical model: org || project || env || model ||
	// canonical_messages_sha256 || tools_sha256 || schema_sha256 ||
	// residency_zone || policy_version. Legacy callers (Model unset)
	// keep the TP-IMP-0041 envelope byte-stable.
	if strings.TrimSpace(in.Model) != "" {
		msgBytes, err := audit.CanonicalizeValue(reqMap["messages"])
		if err != nil {
			return "", fmt.Errorf("cache: canonicalize messages: %w", err)
		}
		msgSum := sha256.Sum256(msgBytes)
		schemaDoc := map[string]any{
			"response_format": reqMap["response_format"],
			"parameters":      toolParameterSchemas(reqMap["tools"]),
		}
		schemaBytes, err := audit.CanonicalizeValue(schemaDoc)
		if err != nil {
			return "", fmt.Errorf("cache: canonicalize schema: %w", err)
		}
		schemaSum := sha256.Sum256(schemaBytes)
		residency := strings.TrimSpace(in.ResidencyZone)
		if residency == "" {
			residency = "GLOBAL"
		}
		policyVersion := strings.TrimSpace(in.PolicyVersion)
		if policyVersion == "" {
			policyVersion = strings.TrimSpace(in.PolicyRevision)
		}
		envelope9 := map[string]any{
			"org_id":                    strings.TrimSpace(in.OrgID),
			"project_id":                strings.TrimSpace(in.ProjectID),
			"env_id":                    strings.TrimSpace(in.EnvID),
			"model":                     strings.TrimSpace(in.Model),
			"canonical_messages_sha256": hex.EncodeToString(msgSum[:]),
			"tools_sha256":              hex.EncodeToString(toolsSum[:]),
			"schema_sha256":             hex.EncodeToString(schemaSum[:]),
			"residency_zone":            residency,
			"policy_version":            policyVersion,
		}
		jcs9, err := audit.CanonicalizeValue(envelope9)
		if err != nil {
			return "", fmt.Errorf("cache: canonicalize 9-tuple key document: %w", err)
		}
		keySum9 := sha256.Sum256(jcs9)
		return hex.EncodeToString(keySum9[:]), nil
	}

	envelope := map[string]any{
		"org_id":              strings.TrimSpace(in.OrgID),
		"project_id":          strings.TrimSpace(in.ProjectID),
		"env_id":              strings.TrimSpace(in.EnvID),
		"policy_revision":     strings.TrimSpace(in.PolicyRevision),
		"model_deployment_id": strings.TrimSpace(in.ModelDeploymentID),
		"tools_schema_hash":   hex.EncodeToString(toolsSum[:]),
		"canonical_request":   reqMap,
	}
	jcsKeyDoc, err := audit.CanonicalizeValue(envelope)
	if err != nil {
		return "", fmt.Errorf("cache: canonicalize key document: %w", err)
	}
	keySum := sha256.Sum256(jcsKeyDoc)
	return hex.EncodeToString(keySum[:]), nil
}

// PartitionDigests computes the tools_sha256 and schema_sha256
// partition dimensions for one request body (the same canonical
// documents bound into the FEAT-044 9-tuple key), for callers that
// partition semantic entries (FEAT-045) by tools/schema.
func PartitionDigests(requestBody []byte) (toolsSHA256, schemaSHA256 string, err error) {
	canonReqBytes, err := audit.CanonicalizeJSON(requestBody)
	if err != nil {
		return "", "", fmt.Errorf("cache: canonicalize request JSON: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(canonReqBytes))
	dec.UseNumber()
	var reqMap map[string]any
	if err := dec.Decode(&reqMap); err != nil || reqMap == nil {
		return "", "", fmt.Errorf("cache: decode canonical request object")
	}
	toolsDoc := map[string]any{
		"tools":       reqMap["tools"],
		"tool_choice": reqMap["tool_choice"],
	}
	canonToolsBytes, err := audit.CanonicalizeValue(toolsDoc)
	if err != nil {
		return "", "", fmt.Errorf("cache: canonicalize tools schema: %w", err)
	}
	toolsSum := sha256.Sum256(canonToolsBytes)
	schemaDoc := map[string]any{
		"response_format": reqMap["response_format"],
		"parameters":      toolParameterSchemas(reqMap["tools"]),
	}
	schemaBytes, err := audit.CanonicalizeValue(schemaDoc)
	if err != nil {
		return "", "", fmt.Errorf("cache: canonicalize schema: %w", err)
	}
	schemaSum := sha256.Sum256(schemaBytes)
	return hex.EncodeToString(toolsSum[:]), hex.EncodeToString(schemaSum[:]), nil
}

// IsCacheableResponse enforces FMEA-03 anti-cache-poisoning invariants:
// rejects non-200 HTTP status, oversized/malformed bodies, error envelopes, and responses containing tool calls.
func IsCacheableResponse(httpStatus int, body []byte, maxEntryBytes int64) bool {
	if httpStatus != http.StatusOK || len(body) == 0 {
		return false
	}
	if maxEntryBytes > 0 && int64(len(body)) > maxEntryBytes {
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if !bytes.HasPrefix(trimmed, []byte("{")) || !bytes.HasSuffix(trimmed, []byte("}")) {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return false
	}
	if _, hasErr := obj["error"]; hasErr {
		return false
	}
	if choices, ok := obj["choices"].([]any); ok {
		for _, ch := range choices {
			cm, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			if msg, ok := cm["message"].(map[string]any); ok {
				if tc, hasTC := msg["tool_calls"].([]any); hasTC && len(tc) > 0 {
					return false
				}
				if fc, hasFC := msg["function_call"]; hasFC && fc != nil {
					return false
				}
			}
		}
	}
	// Reject OpenAI Responses API or Anthropic-style tool invocations.
	if outArr, ok := obj["output"].([]any); ok {
		for _, item := range outArr {
			if im, ok := item.(map[string]any); ok {
				if t, _ := im["type"].(string); strings.Contains(t, "call") || strings.Contains(t, "tool") {
					return false
				}
			}
		}
	}
	if contentArr, ok := obj["content"].([]any); ok {
		for _, block := range contentArr {
			if bm, ok := block.(map[string]any); ok {
				if t, _ := bm["type"].(string); t == "tool_use" || t == "server_tool_use" {
					return false
				}
			}
		}
	}
	return true
}

// Lookup retrieves and Project-DEK decrypts a non-expired cached response entry strictly scoped by (orgID, projectID, envID, cacheKeySHA256).
func (c *ExactCache) Lookup(ctx context.Context, orgID, projectID, envID, cacheKeySHA256 string) ([]byte, error) {
	body, _, err := c.LookupWithTier(ctx, orgID, projectID, envID, cacheKeySHA256)
	return body, err
}

// LookupWithTier is Lookup plus the serving tier (HIT_L1|HIT_L2) for the
// X-Tanpopo-Cache response header (AC-044-01). L1 holds sealed blobs
// only: an L1 hit still decrypts under the current Project DEK (a DEK
// shred evicts and misses, AC-044-03) but never touches the database.
// L2 hits promote their sealed blob into L1.
func (c *ExactCache) LookupWithTier(ctx context.Context, orgID, projectID, envID, cacheKeySHA256 string) ([]byte, string, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" || strings.TrimSpace(envID) == "" || strings.TrimSpace(cacheKeySHA256) == "" {
		c.counters().misses.Add(1)
		return nil, "", ErrCacheMiss
	}
	if sealed, ok := c.l1Get(orgID, projectID, envID, cacheKeySHA256); ok {
		plaintext, uerr := c.vault.UnsealProjectBlob(ctx, orgID, projectID, vault.RecordKindCacheEntry, cacheKeySHA256, sealed.nonce, sealed.ciphertext)
		if uerr == nil {
			c.counters().hitsL1.Add(1)
			return plaintext, TierHitL1, nil
		}
		// Shredded/rotated DEK: evict and fall through to L2, which
		// surfaces the same undecryptable outcome authoritatively.
		c.l1Evict(orgID, projectID, envID, cacheKeySHA256)
	}
	body, nonce, ciphertext, expiresAtMs, err := c.lookupL2(ctx, orgID, projectID, envID, cacheKeySHA256)
	if err != nil {
		if errors.Is(err, ErrCacheMiss) {
			c.counters().misses.Add(1)
		}
		return nil, "", err
	}
	c.counters().hitsL2.Add(1)
	c.l1Put(orgID, projectID, envID, cacheKeySHA256, nonce, ciphertext, expiresAtMs)
	return body, TierHitL2, nil
}

func (c *ExactCache) lookupL2(ctx context.Context, orgID, projectID, envID, cacheKeySHA256 string) ([]byte, []byte, []byte, int64, error) {
	now := c.nowMs()

	tx, err := c.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, c.dialect, orgID); err != nil {
		return nil, nil, nil, 0, err
	}

	var aeadAlg string
	var nonce, ciphertext []byte
	var expiresAtMs int64
	q := port.Rebind(c.dialect, `
		SELECT aead_alg, nonce, ciphertext, expires_at_ms
		FROM response_cache_entries
		WHERE org_id = ? AND project_id = ? AND env_id = ? AND cache_key_sha256 = ? AND expires_at_ms > ?`)
	err = tx.QueryRowContext(ctx, q, orgID, projectID, envID, cacheKeySHA256, now).Scan(&aeadAlg, &nonce, &ciphertext, &expiresAtMs)
	_ = tx.Rollback()
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, 0, ErrCacheMiss
	}
	if err != nil {
		return nil, nil, nil, 0, err
	}
	if aeadAlg != "AES-256-GCM" {
		return nil, nil, nil, 0, fmt.Errorf("%w: unsupported cache aead_alg %q", ErrUndecryptable, aeadAlg)
	}

	plaintext, uerr := c.vault.UnsealProjectBlob(ctx, orgID, projectID, vault.RecordKindCacheEntry, cacheKeySHA256, nonce, ciphertext)
	if uerr != nil {
		if errors.Is(uerr, vault.ErrDecryptionFailed) || errors.Is(uerr, port.ErrNotFound) || errors.Is(uerr, vault.ErrProjectExternalKeyUnavailable) {
			return nil, nil, nil, 0, fmt.Errorf("%w: %v", ErrUndecryptable, uerr)
		}
		return nil, nil, nil, 0, uerr
	}
	return plaintext, nonce, ciphertext, expiresAtMs, nil
}

// StoreMeta carries the persisted policy_version / residency_zone
// partition columns (TP-IMP-0073). Zero values default to 1 / GLOBAL.
type StoreMeta struct {
	PolicyVersion int64
	ResidencyZone string
}

// Store encrypts responseBody under the tenant's Project DEK (RecordKindCacheEntry) and persists it in response_cache_entries.
func (c *ExactCache) Store(ctx context.Context, orgID, projectID, envID, modelDeploymentID, cacheKeySHA256 string, responseBody []byte, ttlSeconds int64) error {
	return c.StoreWithMeta(ctx, orgID, projectID, envID, modelDeploymentID, cacheKeySHA256, responseBody, ttlSeconds, StoreMeta{})
}

// StoreWithMeta is Store plus explicit policy_version / residency_zone
// partition metadata (BR-044-01). The sealed body is also placed in L1.
func (c *ExactCache) StoreWithMeta(ctx context.Context, orgID, projectID, envID, modelDeploymentID, cacheKeySHA256 string, responseBody []byte, ttlSeconds int64, meta StoreMeta) error {
	if len(responseBody) == 0 || int64(len(responseBody)) > c.maxEntryBytes {
		return nil
	}
	if ttlSeconds <= 0 {
		ttlSeconds = defaultCacheTTLSeconds
	}
	nonce, ciphertext, err := c.vault.SealProjectBlob(ctx, orgID, projectID, vault.RecordKindCacheEntry, cacheKeySHA256, responseBody)
	if err != nil {
		return err
	}
	now := c.nowMs()
	expiresAt := now + ttlSeconds*1000

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := port.SetOrgRLSTx(ctx, tx, c.dialect, orgID); err != nil {
		return err
	}
	policyVersion := meta.PolicyVersion
	if policyVersion < 1 {
		policyVersion = 1
	}
	residency := strings.TrimSpace(meta.ResidencyZone)
	if residency == "" {
		residency = "GLOBAL"
	}
	q := port.Rebind(c.dialect, `
		INSERT INTO response_cache_entries (
			org_id, project_id, env_id, cache_key_sha256, model_deployment_id,
			aead_alg, nonce, ciphertext, policy_version, residency_zone,
			created_at_ms, expires_at_ms
		) VALUES (?, ?, ?, ?, ?, 'AES-256-GCM', ?, ?, ?, ?, ?, ?)
		ON CONFLICT (org_id, project_id, cache_key_sha256) DO UPDATE SET
			env_id = EXCLUDED.env_id,
			model_deployment_id = EXCLUDED.model_deployment_id,
			nonce = EXCLUDED.nonce,
			ciphertext = EXCLUDED.ciphertext,
			policy_version = EXCLUDED.policy_version,
			residency_zone = EXCLUDED.residency_zone,
			created_at_ms = EXCLUDED.created_at_ms,
			expires_at_ms = EXCLUDED.expires_at_ms`)
	if _, err := tx.ExecContext(ctx, q, orgID, projectID, envID, cacheKeySHA256, modelDeploymentID, nonce, ciphertext, policyVersion, residency, now, expiresAt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	c.l1Put(orgID, projectID, envID, cacheKeySHA256, nonce, ciphertext, expiresAt)
	return nil
}

// ExactStats is the persisted (L2) tenant analytics view (BR-044-03):
// counts only, never payload bytes.
type ExactStats struct {
	Entries        int64         `json:"entries"`
	LiveEntries    int64         `json:"live_entries"`
	NextExpiryMs   int64         `json:"next_expiry_ms,omitempty"`
	LatestExpiryMs int64         `json:"latest_expiry_ms,omitempty"`
	Counters       CacheCounters `json:"counters"`
}

// Stats counts response_cache_entries for one tenant project (envID
// empty means all environments) under FORCE RLS.
func (c *ExactCache) Stats(ctx context.Context, orgID, projectID, envID string) (ExactStats, error) {
	out := ExactStats{Counters: c.Counters()}
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" {
		return out, fmt.Errorf("%w: org_id and project_id are required", ErrInvalidConfig)
	}
	now := c.nowMs()
	tx, err := c.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, c.dialect, orgID); err != nil {
		return out, err
	}
	var q string
	var args []any
	if strings.TrimSpace(envID) == "" {
		q = port.Rebind(c.dialect, `
			SELECT COUNT(*),
				COALESCE(SUM(CASE WHEN expires_at_ms > ? THEN 1 ELSE 0 END), 0),
				COALESCE(MIN(expires_at_ms), 0),
				COALESCE(MAX(expires_at_ms), 0)
			FROM response_cache_entries WHERE org_id = ? AND project_id = ?`)
		args = []any{now, orgID, projectID}
	} else {
		q = port.Rebind(c.dialect, `
			SELECT COUNT(*),
				COALESCE(SUM(CASE WHEN expires_at_ms > ? THEN 1 ELSE 0 END), 0),
				COALESCE(MIN(expires_at_ms), 0),
				COALESCE(MAX(expires_at_ms), 0)
			FROM response_cache_entries WHERE org_id = ? AND project_id = ? AND env_id = ?`)
		args = []any{now, orgID, projectID, envID}
	}
	if err := tx.QueryRowContext(ctx, q, args...).Scan(&out.Entries, &out.LiveEntries, &out.NextExpiryMs, &out.LatestExpiryMs); err != nil {
		return out, err
	}
	return out, nil
}

// InvalidateProject deletes exact-cache entries for one tenant project
// (envID empty means all environments) from L2 and L1 and returns the
// number of L2 rows deleted (BR-044-03 scoped invalidation / AC-044-03).
// A policy_version bump invalidates indirectly: the version is bound
// into the 9-tuple key, so bumped-version lookups miss by construction.
func (c *ExactCache) InvalidateProject(ctx context.Context, orgID, projectID, envID string) (int64, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" {
		return 0, fmt.Errorf("%w: org_id and project_id are required", ErrInvalidConfig)
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := port.SetOrgRLSTx(ctx, tx, c.dialect, orgID); err != nil {
		return 0, err
	}
	var q string
	var args []any
	if strings.TrimSpace(envID) == "" {
		q = port.Rebind(c.dialect, `DELETE FROM response_cache_entries WHERE org_id = ? AND project_id = ?`)
		args = []any{orgID, projectID}
	} else {
		q = port.Rebind(c.dialect, `DELETE FROM response_cache_entries WHERE org_id = ? AND project_id = ? AND env_id = ?`)
		args = []any{orgID, projectID, envID}
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	committed = true
	c.l1InvalidateScope(orgID, projectID, strings.TrimSpace(envID))
	return n, nil
}

// HasZDRAttestation reports a client-attested zero-data-retention
// request: X-Tanpopo-ZDR: true (case-insensitive). Bypass semantics
// are OR with the authoritative connection attestation (item 9
// ruling condition 3): either signal forces bypass on both tiers;
// attestation can only tighten, never loosen.
func HasZDRAttestation(headers http.Header) bool {
	if headers == nil {
		return false
	}
	for _, v := range headers.Values("X-Tanpopo-ZDR") {
		if strings.EqualFold(strings.TrimSpace(v), "true") {
			return true
		}
	}
	return false
}

// HasTanpopoNoCache reports X-Tanpopo-No-Cache: true (BR-044-02).
// Exported for gateway tiers (semantic lookup/store) that must honor
// the same bypass as the exact tier: no read, no write, no HIT.
func HasTanpopoNoCache(headers http.Header) bool {
	return hasTanpopoNoCache(headers)
}

// IsStatefulRequestBody reports server-side conversation state in a
// raw request body (previous_response_id / conversation / store:true).
// Exported for gateway tiers sharing the exact-cache bypass contract.
func IsStatefulRequestBody(body []byte) bool {
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return false
	}
	return isStatefulRequestObject(obj)
}

// hasTanpopoNoCache reports X-Tanpopo-No-Cache: true (BR-044-02).
// Values are case-insensitive; anything other than "true" (including
// "false") does not bypass.
func hasTanpopoNoCache(headers http.Header) bool {
	if headers == nil {
		return false
	}
	for _, v := range headers.Values("X-Tanpopo-No-Cache") {
		if strings.EqualFold(strings.TrimSpace(v), "true") {
			return true
		}
	}
	return false
}

// isStatefulRequestObject detects server-side conversation state in a
// decoded request object: Responses-API previous_response_id /
// conversation, or an explicit store:true.
func isStatefulRequestObject(obj map[string]any) bool {
	if _, ok := obj["previous_response_id"]; ok {
		return true
	}
	if _, ok := obj["conversation"]; ok {
		return true
	}
	if b, ok := obj["store"].(bool); ok && b {
		return true
	}
	return false
}

// forcesToolSideEffect reports a tool_choice that forces a specific
// tool invocation (side-effecting by construction, BR-044-02).
// tool_choice absent / "auto" / "none" / {"type":"auto"|"none"} do not
// force side effects; a named function choice does.
func forcesToolSideEffect(obj map[string]any) bool {
	switch tc := obj["tool_choice"].(type) {
	case string:
		s := strings.ToLower(strings.TrimSpace(tc))
		return s != "" && s != "auto" && s != "none"
	case map[string]any:
		t, _ := tc["type"].(string)
		s := strings.ToLower(strings.TrimSpace(t))
		if s == "auto" || s == "none" || s == "" {
			return false
		}
		return true
	default:
		return false
	}
}

// toolParameterSchemas extracts tools[].function.parameters (and the
// Responses-API tools[].parameters) for the schema_sha256 key dimension.
func toolParameterSchemas(toolsVal any) []any {
	arr, ok := toolsVal.([]any)
	if !ok {
		return nil
	}
	out := make([]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if fn, ok := m["function"].(map[string]any); ok {
			out = append(out, fn["parameters"])
			continue
		}
		out = append(out, m["parameters"])
	}
	return out
}

// HasNoStoreCacheControl reports Cache-Control: no-store/no-cache
// (BR-044-02). Exported so every cache tier (exact read/write and
// semantic read/write) shares one bypass gate at the gateway.
func HasNoStoreCacheControl(headers http.Header) bool {
	return hasNoStoreCacheControl(headers)
}

func hasNoStoreCacheControl(headers http.Header) bool {
	if headers == nil {
		return false
	}
	for _, raw := range headers.Values("Cache-Control") {
		for _, part := range strings.Split(raw, ",") {
			dir := strings.ToLower(strings.TrimSpace(part))
			if dir == "no-store" || dir == "no-cache" {
				return true
			}
		}
	}
	return false
}

func isExactZeroJSONNumber(v any) bool {
	switch n := v.(type) {
	case json.Number:
		// Exact rational parse: 1e-999 is NOT zero (float64 underflow
		// must never admit a non-zero temperature as deterministic).
		r, ok := new(big.Rat).SetString(string(n))
		return ok && r.Sign() == 0
	case float64:
		return n == 0.0
	case int64:
		return n == 0
	case int:
		return n == 0
	default:
		return false
	}
}
