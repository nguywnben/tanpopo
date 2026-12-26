// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

func scoreInput() port.ScoreCandidatesInput {
	return port.ScoreCandidatesInput{
		RequestID:            "req-1",
		EstimatedInputTokens: 1200,
		MaxOutputTokens:      300,
		RequestTags:          map[string]string{"x-tenant-tier": "gold"},
		GovernanceApprovedCandidates: []port.CandidateDeploymentTelemetry{
			{DeploymentID: "dep_eu", DataRegion: "EU_CENTRAL_1", EWMATTFTMs: 240},
			{DeploymentID: "dep_us", DataRegion: "US_EAST_1", EWMATTFTMs: 90},
		},
	}
}

func TestScoreCandidatesInputValidation(t *testing.T) {
	t.Parallel()
	if err := scoreInput().Validate(); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
	empty := scoreInput()
	empty.GovernanceApprovedCandidates = nil
	if err := empty.Validate(); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("empty candidates: err=%v, want ErrInvalidSpec", err)
	}
	dup := scoreInput()
	dup.GovernanceApprovedCandidates = append(dup.GovernanceApprovedCandidates,
		port.CandidateDeploymentTelemetry{DeploymentID: "dep_eu"})
	if err := dup.Validate(); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("duplicate candidate: err=%v, want ErrInvalidSpec", err)
	}
	neg := scoreInput()
	neg.EstimatedInputTokens = -1
	if err := neg.Validate(); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("negative tokens: err=%v, want ErrInvalidSpec", err)
	}
}

func TestScoreCandidatesOutputRejectsUnapproved(t *testing.T) {
	t.Parallel()
	in := scoreInput()
	good := port.ScoreCandidatesOutput{RankedCandidates: []port.ScoredCandidate{
		{DeploymentID: "dep_us", ScoreMillipoints: 900},
		{DeploymentID: "dep_eu", ScoreMillipoints: 100},
	}}
	if err := good.ValidateAgainst(in); err != nil {
		t.Fatalf("approved ranking rejected: %v", err)
	}
	// AC-028-02 shape: plugin returns a pruned US target while only EU was
	// approved; the whole ranking must be rejected.
	inEUOnly := scoreInput()
	inEUOnly.GovernanceApprovedCandidates = inEUOnly.GovernanceApprovedCandidates[:1]
	bad := port.ScoreCandidatesOutput{RankedCandidates: []port.ScoredCandidate{
		{DeploymentID: "dep_us", ScoreMillipoints: 1000},
	}}
	if err := bad.ValidateAgainst(inEUOnly); !errors.Is(err, port.ErrRoutingStrategyFault) {
		t.Fatalf("unapproved ranking: err=%v, want ErrRoutingStrategyFault", err)
	}
	dup := port.ScoreCandidatesOutput{RankedCandidates: []port.ScoredCandidate{
		{DeploymentID: "dep_eu"}, {DeploymentID: "dep_eu"},
	}}
	if err := dup.ValidateAgainst(in); !errors.Is(err, port.ErrRoutingStrategyFault) {
		t.Fatalf("duplicate ranking: err=%v, want ErrRoutingStrategyFault", err)
	}
}

type fakeScorer struct{ out port.ScoreCandidatesOutput }

func (f fakeScorer) ScoreCandidates(_ context.Context, _ port.ScoreCandidatesInput) (port.ScoreCandidatesOutput, error) {
	return f.out, nil
}

func TestRoutingStrategyScorerSeam(t *testing.T) {
	t.Parallel()
	var scorer port.RoutingStrategyScorer = fakeScorer{out: port.ScoreCandidatesOutput{
		RankedCandidates: []port.ScoredCandidate{{DeploymentID: "dep_us", ScoreMillipoints: 5}},
	}}
	out, err := scorer.ScoreCandidates(context.Background(), scoreInput())
	if err != nil || len(out.RankedCandidates) != 1 {
		t.Fatalf("scorer seam: out=%+v err=%v", out, err)
	}
}
