// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package failover_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func makeDialectCandidate(id, region, dialect string, translated bool) *resolver.RankedTarget {
	return &resolver.RankedTarget{
		Target: &snapshot.ResolvedTarget{
			Deployment: &snapshot.ModelDeploymentView{
				ID:            id,
				DataRegion:    region,
				NativeDialect: dialect,
				State:         breaker.StateActiveHealthy,
			},
		},
		DialectTranslated: translated,
	}
}

// AC-031-02 (executor half): a failure after the first token/streamed
// bytes started locks out any mid-stream vendor switch — exactly one
// attempt is recorded and no fallback candidate is dispatched. The
// trace names the dialect contract of the attempted hop (zero silent
// downgrade evidence, FEAT-031).
func TestTPIMP0069FailoverMidStreamLockout(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	cb := breaker.New(breaker.Config{
		Now:      func() time.Time { return clk.Now() },
		JitterFn: func(base time.Duration) time.Duration { return base },
	})
	cands := []*resolver.RankedTarget{
		makeDialectCandidate("dep_anthropic_primary", "EU", "anthropic", false),
		makeDialectCandidate("dep_openai_fallback", "EU", "openai", true),
	}
	attempts := 0
	res := failover.Execute(context.Background(), failover.Config{
		Breaker: cb,
		Now:     func() time.Time { return clk.Now() },
	}, cands, func(_ context.Context, _ int, _ *resolver.RankedTarget) failover.AttemptResult {
		attempts++
		// Simulate failure after 15 streamed tokens.
		return failover.AttemptResult{
			Succeeded:     false,
			StreamStarted: true,
			Retryable:     true,
			Outcome:       breaker.OutcomeSystemFault,
			HTTPStatus:    http.StatusBadGateway,
		}
	})
	if attempts != 1 || res.AttemptCount != 1 || res.Succeeded {
		t.Fatalf("mid-stream lockout: attempts=%d result=%+v, want exactly 1 failed attempt", attempts, res)
	}
	if len(res.Traces) != 1 || res.Traces[0].NativeDialect != "anthropic" || res.Traces[0].DialectTranslated {
		t.Fatalf("trace dialect evidence = %+v, want anthropic/non-translated primary", res.Traces)
	}
}

// AC-031-01 (executor half): pre-first-token failure fails over to the
// cross-dialect fallback; its trace records DialectTranslated=true so
// the translation hop is auditable, never silent.
func TestTPIMP0069FailoverCrossDialectTrace(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	cb := breaker.New(breaker.Config{
		Now:      func() time.Time { return clk.Now() },
		JitterFn: func(base time.Duration) time.Duration { return base },
	})
	cands := []*resolver.RankedTarget{
		makeDialectCandidate("dep_anthropic_primary", "EU", "anthropic", false),
		makeDialectCandidate("dep_openai_fallback", "EU", "openai", true),
	}
	res := failover.Execute(context.Background(), failover.Config{
		Breaker: cb,
		Now:     func() time.Time { return clk.Now() },
	}, cands, func(_ context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		if cand.Target.Deployment.ID == "dep_anthropic_primary" {
			return failover.AttemptResult{
				Succeeded:     false,
				StreamStarted: false,
				Retryable:     true,
				Outcome:       breaker.OutcomeSystemFault,
				HTTPStatus:    529,
			}
		}
		return failover.AttemptResult{
			Succeeded:     true,
			StreamStarted: false,
			Outcome:       breaker.OutcomeSuccess,
			HTTPStatus:    http.StatusOK,
		}
	})
	if !res.Succeeded || res.AttemptCount != 2 || res.Winner.Target.Deployment.ID != "dep_openai_fallback" {
		t.Fatalf("cross-dialect failover: %+v", res)
	}
	if len(res.Traces) != 2 || !res.Traces[1].DialectTranslated || res.Traces[1].NativeDialect != "openai" {
		t.Fatalf("fallback trace translation evidence = %+v, want openai/translated named", res.Traces)
	}
}
