// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package failover_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// AC-033-02: monotonic X-Tanpopo-Timeout-Ms clamp.
func TestParseClientTimeoutMsMonotonicClamp(t *testing.T) {
	t.Parallel()
	policy := failover.DeadlinePolicy{RequestTimeout: 30 * time.Second}

	// Absent header -> route deadline.
	d, err := failover.ParseClientTimeoutMs("", policy)
	if err != nil || d != 30*time.Second {
		t.Fatalf("absent header: d=%v err=%v, want 30s", d, err)
	}
	// 999999ms clamped to the 30000ms route bound.
	d, err = failover.ParseClientTimeoutMs("999999", policy)
	if err != nil || d != 30*time.Second {
		t.Fatalf("oversized header must clamp to 30s, got d=%v err=%v", d, err)
	}
	// Small caller timeouts pass through (25ms).
	d, err = failover.ParseClientTimeoutMs("25", policy)
	if err != nil || d != 25*time.Millisecond {
		t.Fatalf("25ms header: d=%v err=%v", d, err)
	}
	// Malformed values fail closed.
	for _, raw := range []string{"abc", "-5", "0", "1.5", "99999999999999999999"} {
		if _, err := failover.ParseClientTimeoutMs(raw, policy); !errors.Is(err, failover.ErrInvalidTimeoutHeader) {
			t.Fatalf("header %q must fail invalid_timeout_header, got %v", raw, err)
		}
	}
	// No route policy: absolute 300s ceiling applies.
	d, err = failover.ParseClientTimeoutMs("999999", failover.DeadlinePolicy{})
	if err != nil || d != 300*time.Second {
		t.Fatalf("default ceiling must be 300s, got d=%v err=%v", d, err)
	}
}

// AC-033-01/02/03 classification: TTFT stall penalizes upstream; caller
// deadline is isolated from SM-04.
func TestClassifyAttemptDeadlineIsolation(t *testing.T) {
	t.Parallel()
	policy := failover.DeadlinePolicy{RequestTimeout: 30 * time.Second, TTFTTimeout: time.Second}

	// TTFT stall pre-stream -> system fault (tier-1 penalized, fail over).
	got := failover.ClassifyAttempt(policy, failover.AttemptResult{}, 2*time.Second, false)
	if got != breaker.OutcomeSystemFault {
		t.Fatalf("TTFT stall pre-stream must classify system fault, got %v", got)
	}
	// Caller deadline -> isolated from SM-04 even with slow first token.
	got = failover.ClassifyAttempt(policy, failover.AttemptResult{}, 2*time.Second, true)
	if got != breaker.OutcomeClientCanceled {
		t.Fatalf("caller deadline must isolate SM-04, got %v", got)
	}
	// Stream already started: late first token does not reclassify.
	got = failover.ClassifyAttempt(policy, failover.AttemptResult{StreamStarted: true, Outcome: breaker.OutcomeSuccess}, 2*time.Second, false)
	if got != breaker.OutcomeSuccess {
		t.Fatalf("started stream must keep own outcome, got %v", got)
	}
	// Within TTFT bound: own outcome preserved.
	got = failover.ClassifyAttempt(policy, failover.AttemptResult{Outcome: breaker.OutcomeThrottle429}, 500*time.Millisecond, false)
	if got != breaker.OutcomeThrottle429 {
		t.Fatalf("in-bound attempt must keep own outcome, got %v", got)
	}
}

func TestIdleWatcherDeadline(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	w := failover.NewIdleWatcher(5*time.Second, func() time.Time { return clk.Now() })

	clk.Advance(4 * time.Second)
	if w.Expired() {
		t.Fatal("watcher must not expire before the idle bound")
	}
	if w.ObserveChunk() {
		t.Fatal("chunk inside bound must not report late")
	}
	clk.Advance(6 * time.Second)
	if !w.Expired() {
		t.Fatal("watcher must expire after idle bound without chunks")
	}
	if !w.ObserveChunk() {
		t.Fatal("chunk after expiry must report late")
	}
	w.Finish()
	clk.Advance(time.Minute)
	if w.Expired() {
		t.Fatal("finished watcher must never expire")
	}
	// Zero timeout disables the watchdog.
	off := failover.NewIdleWatcher(0, func() time.Time { return clk.Now() })
	clk.Advance(time.Hour)
	if off.Expired() || off.ObserveChunk() {
		t.Fatal("disabled watchdog must stay inert")
	}
}

// QA defect 2 fix (executor half): cfg.TTFTTimeout reclassifies a
// pre-stream overrun as an upstream stall even when the attempt
// function returns a throttle outcome.
func TestExecutorTTFTReclassifiesPreStreamOverrun(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	cb := breaker.New(breaker.Config{
		Now:      func() time.Time { return clk.Now() },
		JitterFn: func(base time.Duration) time.Duration { return base },
	})
	attempts := 0
	execRes := failover.Execute(context.Background(), failover.Config{
		Breaker:     cb,
		TTFTTimeout: 50 * time.Millisecond,
		Now:         func() time.Time { return clk.Now() },
	}, []*resolver.RankedTarget{makeCandidate("dep_ttft", "EU")}, func(_ context.Context, _ int, _ *resolver.RankedTarget) failover.AttemptResult {
		attempts++
		clk.Advance(80 * time.Millisecond)
		return failover.AttemptResult{Succeeded: false, Retryable: false, Outcome: breaker.OutcomeThrottle429, HTTPStatus: 429}
	})
	if attempts != 1 {
		t.Fatalf("attempts=%d, want 1", attempts)
	}
	if execRes.Succeeded {
		t.Fatal("overrun attempt must not succeed")
	}
	found := false
	for _, tr := range execRes.Traces {
		if tr.DeploymentID == "dep_ttft" {
			found = true
			if tr.Outcome != breaker.OutcomeSystemFault {
				t.Fatalf("TTFT overrun must reclassify to system fault, got %v", tr.Outcome)
			}
		}
	}
	if !found {
		t.Fatal("trace for dep_ttft missing")
	}
	// Breaker penalized: repeated TTFT stalls trip the circuit.
	for i := 0; i < 6; i++ {
		failover.Execute(context.Background(), failover.Config{
			Breaker: cb, TTFTTimeout: 50 * time.Millisecond,
			Now: func() time.Time { return clk.Now() },
		}, []*resolver.RankedTarget{makeCandidate("dep_ttft", "EU")}, func(_ context.Context, _ int, _ *resolver.RankedTarget) failover.AttemptResult {
			clk.Advance(80 * time.Millisecond)
			return failover.AttemptResult{Succeeded: false, Retryable: false, Outcome: breaker.OutcomeThrottle429, HTTPStatus: 429}
		})
	}
	st := cb.PeekState("dep_ttft", breaker.StateActiveHealthy, nil)
	if st.State == breaker.StateActiveHealthy {
		t.Fatalf("repeated TTFT stalls must penalize SM-04, state=%s", st.State)
	}
}

// QA defect 1/2 boundary (executor half): caller RequestDeadline hits
// classify OutcomeClientCanceled and never penalize SM-04.
func TestExecutorClientDeadlineIsolatesBreaker(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	cb := breaker.New(breaker.Config{
		Now:      func() time.Time { return clk.Now() },
		JitterFn: func(base time.Duration) time.Duration { return base },
	})
	deadline := clk.Now().Add(30 * time.Second)
	attemptCtxOK := false
	execRes := failover.Execute(context.Background(), failover.Config{
		Breaker:         cb,
		RequestDeadline: deadline,
		TTFTTimeout:     time.Second,
		Now:             func() time.Time { return deadline.Add(time.Second) },
	}, []*resolver.RankedTarget{makeCandidate("dep_slow", "EU")}, func(ctx context.Context, _ int, _ *resolver.RankedTarget) failover.AttemptResult {
		attemptCtxOK = ctx != nil
		_ = attemptCtxOK
		return failover.AttemptResult{Succeeded: false, Retryable: true, Outcome: breaker.OutcomeSystemFault, HTTPStatus: 504}
	})
	if execRes.DeadlineExceeded != true {
		t.Fatalf("deadline must be reported exceeded, got %+v", execRes)
	}
	// Six more deadline-exceeded attempts: without isolation the
	// consecutive-failure streak (>=5) would trip the circuit OPEN.
	for i := 0; i < 6; i++ {
		failover.Execute(context.Background(), failover.Config{
			Breaker: cb, RequestDeadline: deadline, TTFTTimeout: time.Second,
			Now: func() time.Time { return deadline.Add(time.Second) },
		}, []*resolver.RankedTarget{makeCandidate("dep_slow", "EU")}, func(_ context.Context, _ int, _ *resolver.RankedTarget) failover.AttemptResult {
			return failover.AttemptResult{Succeeded: false, Retryable: true, Outcome: breaker.OutcomeSystemFault, HTTPStatus: 504}
		})
	}
	st := cb.PeekState("dep_slow", breaker.StateActiveHealthy, nil)
	if st.State != breaker.StateActiveHealthy {
		t.Fatalf("client deadline must leave SM-04 CLOSED, got state=%s", st.State)
	}
}
