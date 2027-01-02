// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0073 (FEAT-045 / DOM-07): tenant-isolated semantic response
// cache. Namespace configuration persists in semantic_cache_namespaces
// (mode OFF|SHADOW_LOG_ONLY|LIVE_SERVE, similarity floor >= 0.95);
// sealed entries live in the Host tier keyed by the strict partition
// (org_id, project_id, env_id, model, tools_sha256, schema_sha256,
// residency_zone, policy_version) plus the namespace salt. Ciphertexts
// are sealed under the Project DEK with the partition key as AAD
// record binding: 0 plaintext and 0 DEK bytes ever reach a
// CACHE_STRATEGY guest (ADR-CAND-11). Lookup runs post-BRULE-026
// scrubbing at the gateway and fails open to CACHE_MISS within 15 ms
// on any plugin fault (BR-045-03).

package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	extport "github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// SemanticMode is the opt-in semantic-cache posture (BR-045-02).
type SemanticMode string

const (
	SemanticOff           SemanticMode = "OFF"
	SemanticShadowLogOnly SemanticMode = "SHADOW_LOG_ONLY"
	SemanticLiveServe     SemanticMode = "LIVE_SERVE"
)

// Valid reports whether m is a recognized semantic-cache mode.
func (m SemanticMode) Valid() bool {
	switch m {
	case SemanticOff, SemanticShadowLogOnly, SemanticLiveServe:
		return true
	default:
		return false
	}
}

var (
	// ErrInvalidSimilarityFloor rejects similarity_floor_bps < 9500 at
	// the storage boundary as well as the admin boundary (422
	// invalid_similarity_floor, FEAT-045).
	ErrInvalidSimilarityFloor = errors.New("cache: invalid semantic similarity floor")

	// ErrSemanticNamespaceInvalid indicates missing namespace fields.
	ErrSemanticNamespaceInvalid = errors.New("cache: invalid semantic namespace")

	// ErrSemanticNegatedPrompt refuses to STORE a negated prompt: its
	// answer must never serve an affirmative paraphrase (SA H2).
	ErrSemanticNegatedPrompt = errors.New("cache: negated prompt refused on semantic store")

	// ErrSemanticToolsPresent refuses to STORE a tool-bearing request
	// (SA M2): tool-context responses never enter the semantic pool.
	ErrSemanticToolsPresent = errors.New("cache: tool-bearing request refused on semantic store")
)

// EntitiesIn extracts capitalized entity tokens from a prompt for the
// BR-045-02 entity guard (SA M1 remediation): maximal runs of
// capitalized words (sentence-starter function words excluded). The
// Host compares entity sets at lookup; mismatched entities never
// serve. Heuristic but fail-closed toward MISS, never toward a hit.
func EntitiesIn(prompt string) []string {
	starters := map[string]struct{}{
		"what": {}, "how": {}, "why": {}, "when": {}, "where": {}, "which": {},
		"who": {}, "is": {}, "are": {}, "does": {}, "do": {}, "the": {},
		"a": {}, "an": {}, "can": {}, "i": {}, "you": {}, "please": {},
		"tell": {}, "explain": {}, "list": {}, "compare": {}, "in": {}, "on": {},
	}
	words := strings.FieldsFunc(prompt, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '\'' || r > 127)
	})
	seen := map[string]struct{}{}
	var out []string
	for _, w := range words {
		w = strings.Trim(w, "'")
		if len(w) < 2 {
			continue
		}
		c := w[0]
		if !(c >= 'A' && c <= 'Z') {
			continue
		}
		if _, skip := starters[strings.ToLower(w)]; skip {
			continue
		}
		key := strings.ToLower(w)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, w)
	}
	return out
}

// entitySetsConflict reports whether two entity lists disagree in a
// way that must block serving (SA round-2 Medium remediation): any
// symmetric difference conflicts — including exactly-one-side-empty
// (all-lowercase twin of an entity-bearing prompt). Both-sides-empty
// (no extractable entities anywhere) is the documented heuristic
// limit and does not conflict.
func entitySetsConflict(a, b []string) bool {
	if (len(a) == 0) != (len(b) == 0) {
		return true
	}
	if len(a) == 0 {
		return false
	}
	setA := make(map[string]struct{}, len(a))
	for _, e := range a {
		setA[strings.ToLower(e)] = struct{}{}
	}
	if len(setA) != len(b) {
		return true
	}
	for _, e := range b {
		if _, ok := setA[strings.ToLower(e)]; !ok {
			return true
		}
	}
	return false
}

// SemanticNamespace mirrors one semantic_cache_namespaces row.
type SemanticNamespace struct {
	ID                      string       `json:"id"`
	OrgID                   string       `json:"org_id"`
	ProjectID               string       `json:"project_id"`
	EnvID                   string       `json:"env_id"`
	ExtensionInstallationID string       `json:"extension_installation_id"`
	Mode                    SemanticMode `json:"mode"`
	SimilarityFloorBPS      int64        `json:"similarity_floor_bps"`
	TTLMs                   int64        `json:"ttl_ms"`
	PartitionSaltSHA256     string       `json:"partition_salt_sha256"`
	EntryCount              int64        `json:"entry_count"`
	Version                 int64        `json:"version"`
	CreatedAtMs             int64        `json:"created_at_ms,omitempty"`
	UpdatedAtMs             int64        `json:"updated_at_ms,omitempty"`
}

// SemanticPartition is the strict tenant partition tuple for semantic
// entries (BR-045-01). Every dimension is bound into the partition
// key; a lookup under any different dimension can never observe the
// entry (AC-045-02).
type SemanticPartition struct {
	OrgID         string
	ProjectID     string
	EnvID         string
	Model         string
	ToolsSHA256   string
	SchemaSHA256  string
	ResidencyZone string
	PolicyVersion string
}

// PartitionKeySHA256 derives the sealed-entry partition binding from
// the full tuple plus the namespace salt.
func (p SemanticPartition) PartitionKeySHA256(saltSHA256 string) (string, error) {
	doc := map[string]any{
		"org_id":         strings.TrimSpace(p.OrgID),
		"project_id":     strings.TrimSpace(p.ProjectID),
		"env_id":         strings.TrimSpace(p.EnvID),
		"model":          strings.TrimSpace(p.Model),
		"tools_sha256":   strings.TrimSpace(p.ToolsSHA256),
		"schema_sha256":  strings.TrimSpace(p.SchemaSHA256),
		"residency_zone": residencyOrGlobal(p.ResidencyZone),
		"policy_version": strings.TrimSpace(p.PolicyVersion),
		"namespace_salt": strings.TrimSpace(saltSHA256),
	}
	jcs, err := audit.CanonicalizeValue(doc)
	if err != nil {
		return "", fmt.Errorf("cache: canonicalize semantic partition: %w", err)
	}
	sum := sha256.Sum256(jcs)
	return hex.EncodeToString(sum[:]), nil
}

func residencyOrGlobal(z string) string {
	if strings.TrimSpace(z) == "" {
		return "GLOBAL"
	}
	return strings.TrimSpace(z)
}

// ACLFingerprintSHA256 digests an ACL scope string (e.g. the caller's
// virtual-key ACL scope) for equality guarding without retaining the
// raw scope beside the entry.
func ACLFingerprintSHA256(scope string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(scope)))
	return hex.EncodeToString(sum[:])
}

// HasNegation reports whether a prompt carries an explicit negation
// guard trigger (BR-045-02): negated paraphrases must never serve a
// semantic hit (AC-045-02).
func HasNegation(prompt string) bool {
	for _, tok := range tokenizeForEmbedding(prompt) {
		switch tok {
		case "not", "no", "never", "none", "nothing", "neither", "nor", "without", "cannot":
			return true
		}
		if strings.HasSuffix(tok, "n't") {
			return true
		}
	}
	return false
}

// semanticEmbeddingDims is the builtin Host embedder width.
const semanticEmbeddingDims = 64

// BuiltinEmbed computes a deterministic quantized unit embedding for a
// prompt on the Host (hashed token features; no external model call).
// Identical token multisets embed identically; near-paraphrases with
// high token overlap score above the 0.95 floor. Output components are
// int32 quantized at extport.EmbeddingQuantizationScale.
func BuiltinEmbed(prompt string) []int32 {
	vec := make([]int64, semanticEmbeddingDims)
	for _, tok := range tokenizeForEmbedding(prompt) {
		sum := sha256.Sum256([]byte(tok))
		dim := binary.LittleEndian.Uint64(sum[:8]) % semanticEmbeddingDims
		vec[dim]++
		// Character-trigram features soften word-form variation
		// (plan/plans) without external state.
		for _, g := range trigrams(tok) {
			gsum := sha256.Sum256([]byte(g))
			gdim := binary.LittleEndian.Uint64(gsum[:8]) % semanticEmbeddingDims
			vec[gdim]++
		}
	}
	var normSq int64
	for _, v := range vec {
		normSq += v * v
	}
	out := make([]int32, semanticEmbeddingDims)
	if normSq == 0 {
		return out
	}
	norm := sqrtInt64(normSq)
	if norm == 0 {
		return out
	}
	for i, v := range vec {
		q := v * int64(extport.EmbeddingQuantizationScale) / norm
		if q > int64(extport.EmbeddingQuantizationScale) {
			q = int64(extport.EmbeddingQuantizationScale)
		}
		out[i] = int32(q)
	}
	return out
}

func sqrtInt64(n int64) int64 {
	if n <= 0 {
		return 0
	}
	// Integer Newton iteration (no floating point on this path).
	x := n
	y := (x + 1) / 2
	for y < x {
		x = y
		y = (x + n/x) / 2
	}
	return x
}

func trigrams(tok string) []string {
	r := []rune(tok)
	if len(r) < 3 {
		return nil
	}
	out := make([]string, 0, len(r)-2)
	for i := 0; i+3 <= len(r); i++ {
		out = append(out, string(r[i:i+3]))
	}
	return out
}

func tokenizeForEmbedding(s string) []string {
	s = strings.ToLower(s)
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '\'' || r > 127)
	})
	out := fields[:0]
	for _, f := range fields {
		f = strings.Trim(f, "'")
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// SemanticConfig configures the Host semantic cache.
type SemanticConfig struct {
	DB    *sql.DB
	Vault *vault.Store
	NowMs func() int64
	// Resolver is the optional CACHE_STRATEGY guest seam; nil uses the
	// builtin Host cosine resolver over the same candidate set.
	Resolver extport.CacheStrategyResolver
	// LookupTimeout bounds plugin resolution; <= 0 uses 15 ms (BR-045-03).
	LookupTimeout time.Duration
}

// SemanticCache is the Host-side semantic cache: persisted namespace
// configuration plus Project-DEK-sealed in-memory entries.
type SemanticCache struct {
	db            *sql.DB
	dialect       port.Dialect
	vault         *vault.Store
	nowMs         func() int64
	resolver      extport.CacheStrategyResolver
	lookupTimeout time.Duration

	// Sealed entries live in the process-global store keyed by DB
	// identity (see globalSemanticStore): gateway and admin instances
	// over the same DB share one entry set, so an admin flush also
	// evicts gateway-served entries in this process. Outcome counters
	// are likewise process-shared per store identity (SA L1
	// remediation) so admin analytics never reads per-instance zeros.
	shadowWouldHits *atomic.Int64
	hits            *atomic.Int64
	misses          *atomic.Int64
	bypasses        *atomic.Int64
}

type semanticEntry struct {
	entryID        string
	namespaceID    string
	partitionKey   string
	orgID          string
	projectID      string
	aclFingerprint string
	entities       []string
	embedding      []int32
	nonce          []byte
	ciphertext     []byte
	expiresAtMs    int64
}

// semanticScopeCap bounds retained entries per (org, project) scope
// per DB identity (SA M3 remediation): pressure evicts only entries
// of the storing tenant scope, never every tenant at once.
const semanticScopeCap = 256

// sharedSemanticCounters are the process-global semantic outcome
// counters for one store identity.
type sharedSemanticCounters struct {
	shadowWouldHits atomic.Int64
	hits            atomic.Int64
	misses          atomic.Int64
	bypasses        atomic.Int64
}

var globalSemanticCounters sync.Map // map[string]*sharedSemanticCounters

func semanticCountersFor(storeID string) *sharedSemanticCounters {
	if v, ok := globalSemanticCounters.Load(storeID); ok {
		if sc, ok := v.(*sharedSemanticCounters); ok {
			return sc
		}
	}
	sc := &sharedSemanticCounters{}
	actual, _ := globalSemanticCounters.LoadOrStore(storeID, sc)
	if sc2, ok := actual.(*sharedSemanticCounters); ok {
		return sc2
	}
	return sc
}

// NewSemanticCache constructs a fail-closed SemanticCache.
func NewSemanticCache(cfg SemanticConfig) (*SemanticCache, error) {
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
	timeout := cfg.LookupTimeout
	if timeout <= 0 {
		timeout = 15 * time.Millisecond
	}
	sc := semanticCountersFor(fmt.Sprintf("%p|%p", cfg.DB, cfg.Vault))
	return &SemanticCache{
		db:              cfg.DB,
		dialect:         port.DetectDialect(context.Background(), cfg.DB),
		vault:           cfg.Vault,
		nowMs:           nowFn,
		resolver:        cfg.Resolver,
		lookupTimeout:   timeout,
		shadowWouldHits: &sc.shadowWouldHits,
		hits:            &sc.hits,
		misses:          &sc.misses,
		bypasses:        &sc.bypasses,
	}, nil
}

// globalSemanticKey scopes sealed semantic entries to one DB handle.
type globalSemanticKey struct {
	dbID    string
	entryID string
}

var globalSemanticStore = struct {
	sync.RWMutex
	m map[globalSemanticKey]*semanticEntry
}{m: make(map[globalSemanticKey]*semanticEntry)}

// globalSemanticIndex maps (store identity, partition) -> entry IDs so
// lookup scans one tenant partition bucket, never the whole entry map
// (CR hot-path remediation). Guarded exclusively by
// globalSemanticStore's lock — the embedded RWMutex is unused;
// one-lock discipline for both maps (SA round-2 High remediation).
var globalSemanticIndex = struct {
	sync.RWMutex
	m map[globalSemanticIndexKey]map[string]struct{}
}{m: make(map[globalSemanticIndexKey]map[string]struct{})}

type globalSemanticIndexKey struct {
	dbID         string
	partitionKey string
}

func (s *SemanticCache) storeID() string {
	return fmt.Sprintf("%p|%p", s.db, s.vault)
}

func (s *SemanticCache) semanticKeyFor(entryID string) globalSemanticKey {
	return globalSemanticKey{dbID: s.storeID(), entryID: entryID}
}

func (s *SemanticCache) semanticIndexKeyFor(partitionKey string) globalSemanticIndexKey {
	return globalSemanticIndexKey{dbID: s.storeID(), partitionKey: partitionKey}
}

// sharedSemanticByExact memoizes one SemanticCache per ExactCache
// instance so gateway/admin planes sharing an ExactCache (same DB)
// also share resolver/timeout configuration.
var sharedSemanticByExact sync.Map // map[*ExactCache]*SemanticCache

// SharedSemanticCacheFor returns the process-shared SemanticCache
// bound to ec's DB/vault/dialect (builtin resolver; entries live in
// globalSemanticStore keyed by DB identity). Nil when ec is nil.
func SharedSemanticCacheFor(ec *ExactCache) *SemanticCache {
	if ec == nil {
		return nil
	}
	if v, ok := sharedSemanticByExact.Load(ec); ok {
		if sc, ok := v.(*SemanticCache); ok {
			return sc
		}
	}
	shared := semanticCountersFor(ec.storeID())
	sc := &SemanticCache{
		db:              ec.db,
		dialect:         ec.dialect,
		vault:           ec.vault,
		nowMs:           ec.nowMs,
		lookupTimeout:   15 * time.Millisecond,
		shadowWouldHits: &shared.shadowWouldHits,
		hits:            &shared.hits,
		misses:          &shared.misses,
		bypasses:        &shared.bypasses,
	}
	actual, _ := sharedSemanticByExact.LoadOrStore(ec, sc)
	if sc2, ok := actual.(*SemanticCache); ok {
		return sc2
	}
	return sc
}

// SemanticCounters is a process-local outcome snapshot for analytics.
type SemanticCounters struct {
	Hits            int64 `json:"hits_semantic"`
	Misses          int64 `json:"misses"`
	Bypasses        int64 `json:"bypasses"`
	ShadowWouldHits int64 `json:"shadow_would_hits"`
}

// Counters returns the current process-local counters.
func (s *SemanticCache) Counters() SemanticCounters {
	return SemanticCounters{
		Hits:            s.hits.Load(),
		Misses:          s.misses.Load(),
		Bypasses:        s.bypasses.Load(),
		ShadowWouldHits: s.shadowWouldHits.Load(),
	}
}
