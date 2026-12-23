// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package failover_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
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
