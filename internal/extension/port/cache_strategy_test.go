// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"errors"
	"testing"
)

func TestCacheLookupValidateAndCosineBPS(t *testing.T) {
	in := CacheLookupInput{
		SimilarityFloorBPS:      9500,
		QueryEmbeddingQuantized: []int32{1000000, 0},
		Candidates: []CacheCandidateTelemetry{
			{EntryID: "e1", EmbeddingQuantized: []int32{1000000, 0}},
			{EntryID: "e2", EmbeddingQuantized: []int32{0, 1000000}},
		},
	}
	if err := in.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bps, err := CosineSimilarityBPS(in.QueryEmbeddingQuantized, in.Candidates[0].EmbeddingQuantized)
	if err != nil || bps != 10000 {
		t.Fatalf("identical vectors: bps=%d err=%v, want 10000", bps, err)
	}
	bps, err = CosineSimilarityBPS(in.QueryEmbeddingQuantized, in.Candidates[1].EmbeddingQuantized)
	if err != nil || bps != 0 {
		t.Fatalf("orthogonal vectors: bps=%d err=%v, want 0", bps, err)
	}
	bps, err = CosineSimilarityBPS(in.QueryEmbeddingQuantized, []int32{707107, 707107})
	if err != nil || bps < 7000 || bps > 7200 {
		t.Fatalf("45-degree vectors: bps=%d err=%v, want ~7071", bps, err)
	}
}

func TestCacheLookupRejectsBadFloorAndForeignEntry(t *testing.T) {
	bad := CacheLookupInput{
		SimilarityFloorBPS:      9499,
		QueryEmbeddingQuantized: []int32{1},
	}
	if err := bad.Validate(); err == nil {
		t.Fatalf("floor 9499 must be rejected (BR-045-02 >= 0.95)")
	}
	in := CacheLookupInput{
		SimilarityFloorBPS:      9500,
		QueryEmbeddingQuantized: []int32{1000000},
		Candidates:              []CacheCandidateTelemetry{{EntryID: "e1", EmbeddingQuantized: []int32{1000000}}},
	}
	out := CacheLookupOutput{RankedCandidates: []SemanticCandidate{{EntryID: "foreign", SimilarityBPS: 9900}}}
	if err := out.ValidateAgainst(in); !errors.Is(err, ErrCacheStrategyFault) {
		t.Fatalf("foreign entry must be rejected wholesale, got %v", err)
	}
	out = CacheLookupOutput{RankedCandidates: []SemanticCandidate{{EntryID: "e1", SimilarityBPS: 9900}}}
	if err := out.ValidateAgainst(in); err != nil {
		t.Fatalf("approved entry must validate: %v", err)
	}
}
