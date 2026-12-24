// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// Category #5 (CACHE_STRATEGY, FEAT-045 / ADR-CAND-11): a sandboxed
// semantic-similarity resolver over Host-selected candidates. The Host
// owns tenant partitioning, ACL/negation guards, similarity-floor
// enforcement, and all Project-DEK sealing: the guest receives only
// quantized embedding vectors and opaque entry IDs (0 plaintext prompts,
// 0 secrets, 0 DEKs) and returns ranked candidate IDs with integer
// similarity scores in basis points. Host execution is FAIL_OPEN to
// CACHE_MISS under a <= 15 ms deadline (BR-045-03); a guest fault never
// fails the request and never widens the tenant partition (BRULE-017).

// ErrCacheStrategyFault indicates a cache-strategy guest fault, timeout,
// or malformed output; the Host fails open to CACHE_MISS.
var ErrCacheStrategyFault = errors.New("extension: cache strategy fault")

// EmbeddingQuantizationScale converts a unit embedding component in
// [-1, 1] to the int32 wire representation carried by this port.
const EmbeddingQuantizationScale int32 = 1_000_000

// CacheCandidateTelemetry is one Host-approved semantic-cache candidate
// handed to a CACHE_STRATEGY guest: an opaque entry ID plus its
// quantized embedding and ACL fingerprint digest. No prompt bytes.
type CacheCandidateTelemetry struct {
	EntryID              string  `json:"entry_id"`
	EmbeddingQuantized   []int32 `json:"embedding_quantized"`
	ACLFingerprintSHA256 string  `json:"acl_fingerprint_sha256,omitempty"`
}

// CacheLookupInput is one semantic-cache resolution request. Every entry
// in Candidates has already survived Host partition scoping
// (org/project/env/model/tools/schema/residency/policy_version), the
// ACL-fingerprint equality guard, and the negation guard.
type CacheLookupInput struct {
	RequestID               string                    `json:"request_id"`
	StrategyConfigJSON      string                    `json:"strategy_config_json"`
	SimilarityFloorBPS      int64                     `json:"similarity_floor_bps"`
	QueryEmbeddingQuantized []int32                   `json:"query_embedding_quantized"`
	Candidates              []CacheCandidateTelemetry `json:"candidates"`
}

// SemanticCandidate is one plugin-ranked candidate. SimilarityBPS is a
// deterministic integer cosine similarity in basis points (0..10000);
// higher wins. 0 floats (proto contract).
type SemanticCandidate struct {
	EntryID       string `json:"entry_id"`
	SimilarityBPS int64  `json:"similarity_bps"`
	RationaleCode string `json:"rationale_code,omitempty"`
}

// CacheLookupOutput is the plugin ranking. It may rank a subset of the
// approved candidates; unranked candidates are ignored by the Host.
type CacheLookupOutput struct {
	RankedCandidates []SemanticCandidate `json:"ranked_candidates"`
}

// CacheStrategyResolver is the Host-side seam for a CACHE_STRATEGY
// extension (Tier-2 Wasm guest binding lives behind this interface).
// Implementations must be pure functions of the input and must complete
// within the caller's <= 15 ms budget; on any fault the Host fails open
// to CACHE_MISS (AC-045-03).
type CacheStrategyResolver interface {
	ResolveSemanticCandidates(ctx context.Context, in CacheLookupInput) (CacheLookupOutput, error)
}

// Validate checks structural invariants of a lookup input before it
// reaches a guest: non-empty unique entry IDs, consistent embedding
// dimensions, and a legal similarity floor (>= 9500 bps, BR-045-02).
func (in CacheLookupInput) Validate() error {
	if in.SimilarityFloorBPS < MinSemanticSimilarityFloorBPS || in.SimilarityFloorBPS > 10000 {
		return fmt.Errorf("%w: similarity_floor_bps %d outside [9500, 10000]", ErrInvalidSpec, in.SimilarityFloorBPS)
	}
	if len(in.QueryEmbeddingQuantized) == 0 {
		return fmt.Errorf("%w: query_embedding_quantized is required", ErrInvalidSpec)
	}
	seen := make(map[string]struct{}, len(in.Candidates))
	for _, c := range in.Candidates {
		if strings.TrimSpace(c.EntryID) == "" {
			return fmt.Errorf("%w: candidate entry_id is required", ErrInvalidSpec)
		}
		if _, dup := seen[c.EntryID]; dup {
			return fmt.Errorf("%w: duplicate candidate entry_id %q", ErrInvalidSpec, c.EntryID)
		}
		seen[c.EntryID] = struct{}{}
		if len(c.EmbeddingQuantized) != len(in.QueryEmbeddingQuantized) {
			return fmt.Errorf("%w: candidate %q embedding dimension mismatch", ErrInvalidSpec, c.EntryID)
		}
	}
	return nil
}

// ApprovedEntryIDs returns the governance-approved ID set of an input.
func (in CacheLookupInput) ApprovedEntryIDs() map[string]struct{} {
	out := make(map[string]struct{}, len(in.Candidates))
	for _, c := range in.Candidates {
		out[c.EntryID] = struct{}{}
	}
	return out
}

// ValidateAgainst reports whether every ranked entry was
// governance-approved. A guest returning a foreign entry ID is rejected
// wholesale (AC-045-02): the Host must never honor it.
func (out CacheLookupOutput) ValidateAgainst(in CacheLookupInput) error {
	approved := in.ApprovedEntryIDs()
	seen := make(map[string]struct{}, len(out.RankedCandidates))
	for _, sc := range out.RankedCandidates {
		if _, ok := approved[sc.EntryID]; !ok {
			return fmt.Errorf("%w: unapproved candidate entry_id %q", ErrCacheStrategyFault, sc.EntryID)
		}
		if _, dup := seen[sc.EntryID]; dup {
			return fmt.Errorf("%w: duplicate ranked entry_id %q", ErrCacheStrategyFault, sc.EntryID)
		}
		seen[sc.EntryID] = struct{}{}
		if sc.SimilarityBPS < 0 || sc.SimilarityBPS > 10000 {
			return fmt.Errorf("%w: similarity_bps %d outside [0, 10000]", ErrCacheStrategyFault, sc.SimilarityBPS)
		}
	}
	return nil
}

// MinSemanticSimilarityFloorBPS is the ratified semantic-cache floor
// bound (similarity_floor >= 0.95, BR-045-02 / AC-045-01).
const MinSemanticSimilarityFloorBPS int64 = 9500

// CosineSimilarityBPS computes the cosine similarity of two quantized
// embeddings in integer basis points (0..10000) with zero floating
// point: dot(a,b) * 10000 / (|a| * |b|) via math/big integer sqrt.
func CosineSimilarityBPS(a, b []int32) (int64, error) {
	if len(a) == 0 || len(a) != len(b) {
		return 0, fmt.Errorf("%w: embedding dimension mismatch", ErrInvalidSpec)
	}
	dot := new(big.Int)
	normA := new(big.Int)
	normB := new(big.Int)
	tmp := new(big.Int)
	for i := range a {
		av := big.NewInt(int64(a[i]))
		bv := big.NewInt(int64(b[i]))
		dot.Add(dot, tmp.Mul(av, bv))
		normA.Add(normA, tmp.Mul(av, av))
		normB.Add(normB, tmp.Mul(bv, bv))
	}
	if normA.Sign() == 0 || normB.Sign() == 0 {
		return 0, nil
	}
	denom := new(big.Int).Mul(
		new(big.Int).Sqrt(normA),
		new(big.Int).Sqrt(normB),
	)
	if denom.Sign() == 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(dot, big.NewInt(10000))
	bps := new(big.Int).Quo(num, denom)
	if !bps.IsInt64() {
		return 0, fmt.Errorf("%w: similarity overflow", ErrCacheStrategyFault)
	}
	v := bps.Int64()
	if v < 0 {
		return 0, nil
	}
	if v > 10000 {
		return 10000, nil
	}
	return v, nil
}
