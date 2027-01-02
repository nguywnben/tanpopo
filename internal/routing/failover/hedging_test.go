// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package failover_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/failover"
)

// scriptedLeg emits: optional stall, first-token chunk, tail chunks,
// terminal Done. On ctx.Done during the stall it emits a terminal Done
// carrying the configured executed/tokens settlement inputs.
func scriptedLeg(tag string, stall time.Duration, executed bool, stallTokens int64, accuracy string) failover.LegFunc {
	return func(ctx context.Context, leg int, out chan<- failover.ChunkEvent) {
		if stall > 0 {
			select {
			case <-ctx.Done():
				out <- failover.ChunkEvent{Done: true, Err: ctx.Err(), Executed: executed, Tokens: stallTokens, UsageAccuracy: accuracy}
				return
			case <-time.After(stall):
			}
		}
		out <- failover.ChunkEvent{Data: []byte(tag + "-tok1"), FirstToken: true, Tokens: 1, Executed: true}
		out <- failover.ChunkEvent{Data: []byte(tag + "-tok2"), Tokens: 1, Executed: true}
		out <- failover.ChunkEvent{Done: true, Tokens: 0, Executed: true}
	}
}

// hedgeBarrierGuard bounds the barrier legs below purely as an
// anti-hang guard. On the success path the leg is released by
// context cancellation at the winner claim, never by this timer,
// so leg completion order is deterministic by construction
// rather than by competing wall-clock stalls (PAND-173).
const hedgeBarrierGuard = 30 * time.Second

// barrierLoserLeg blocks pre-first-token until the coordinator
// cancels its context at the winner claim, then emits late
// chunks (when lateChunks) that must be discarded plus the
// terminal settlement event. Cancellation happens strictly
// after the winner lock is claimed, so this leg can never win
// the race regardless of runner load or timer granularity.
func barrierLoserLeg(tag string, lateChunks, executed bool, tokens int64, accuracy string) failover.LegFunc {
	return func(ctx context.Context, leg int, out chan<- failover.ChunkEvent) {
		select {
		case <-ctx.Done():
		case <-time.After(hedgeBarrierGuard):
			// Anti-hang guard only: emit anyway so assertions
			// fail loudly instead of hanging to the test timeout.
		}
		if lateChunks {
			out <- failover.ChunkEvent{Data: []byte(tag + "-tok1"), FirstToken: true, Tokens: 1, Executed: true}
			out <- failover.ChunkEvent{Data: []byte(tag + "-tok2"), Tokens: 1, Executed: true}
		}
		out <- failover.ChunkEvent{Done: true, Err: ctx.Err(), Executed: executed, Tokens: tokens, UsageAccuracy: accuracy}
	}
}

func collectOut(t *testing.T, resCh <-chan failover.ChunkEvent) []string {
	t.Helper()
	var got []string
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev := <-resCh:
			if len(ev.Data) > 0 {
				got = append(got, string(ev.Data))
			}
			if ev.Done {
				return got
			}
		case <-timeout:
			t.Fatalf("timed out collecting winner stream, got %v", got)
		}
	}
}

func runHedged(t *testing.T, cfg failover.HedgingConfig, req failover.HedgeRequest, primary, hedge failover.LegFunc) (failover.HedgeResult, []string) {
	t.Helper()
	out := make(chan failover.ChunkEvent, 64)
	type result struct {
		res failover.HedgeResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := failover.ExecuteHedged(context.Background(), cfg, req, primary, hedge, out)
		done <- result{res, err}
	}()
	// Winner stream ends with its Done event; ExecuteHedged returns
	// after loser settlement. Collect concurrently to the Done.
	streamDone := make(chan []string, 1)
	go func() {
		var got []string
		for ev := range out {
			if len(ev.Data) > 0 {
				got = append(got, string(ev.Data))
			}
			if ev.Done {
				streamDone <- got
				return
			}
		}
		streamDone <- got
	}()
	r := <-done
	close(out)
	got := <-streamDone
	if r.err != nil {
		t.Fatalf("ExecuteHedged: %v", r.err)
	}
	return r.res, got
}

// AC-035-01: stalled primary loses to hedge; zero interleaved chunks.
// The primary is barrier-released by the claim-time cancellation
// (PAND-173), so the hedge win is causal, not a 120ms-vs-10ms
// wall-clock race that loaded windows runners can invert.
func TestHedgingFirstTokenWinnerNoInterleave(t *testing.T) {
	t.Parallel()
	for iter := 0; iter < 100; iter++ {
		cfg := failover.HedgingConfig{
			Policy:       failover.HedgingPolicy{Enabled: true, HedgeDelay: 10 * time.Millisecond, MaxHedgeRatePct: 100},
			BudgetCovers: func(primaryHold, hedgeHold int64) bool { return primaryHold+hedgeHold <= 10_000 },
		}
		req := failover.HedgeRequest{PrimaryHold: 2000, HedgeHold: 2000}
		primary := barrierLoserLeg("P", true, true, 7, "")
		hedge := scriptedLeg("H", 0, true, 0, "")
		res, got := runHedged(t, cfg, req, primary, hedge)

		if res.WinnerLeg != 1 {
			t.Fatalf("iter %d: hedge must win, got %+v", iter, res)
		}
		if !res.HedgeDispatched {
			t.Fatalf("iter %d: hedge must dispatch, got %+v", iter, res)
		}
		for _, chunk := range got {
			if !strings.HasPrefix(chunk, "H-") {
				t.Fatalf("iter %d: interleaved/loser chunk %q in winner stream %v", iter, chunk, got)
			}
		}
		if len(got) != 2 {
			t.Fatalf("iter %d: want 2 winner chunks, got %v", iter, got)
		}
		// Loser primary executed 7 tokens before cancel: ESTIMATED, never 0-class.
		if res.LoserSettlement != failover.SettlementEstimated || res.LoserTokens != 7 {
			t.Fatalf("iter %d: loser settlement = %q tokens=%d, want ESTIMATED/7", iter, res.LoserSettlement, res.LoserTokens)
		}
	}
}

// AC-035-02: budget cannot cover both holds -> soft skip, primary succeeds.
func TestHedgingInsufficientBudgetSoftSkip(t *testing.T) {
	t.Parallel()
	remaining := int64(3000)
	cfg := failover.HedgingConfig{
		Policy:       failover.HedgingPolicy{Enabled: true, HedgeDelay: 5 * time.Millisecond, MaxHedgeRatePct: 100},
		BudgetCovers: func(primaryHold, hedgeHold int64) bool { return primaryHold+hedgeHold <= remaining },
	}
	hedgeCalled := false
	hedge := func(ctx context.Context, leg int, out chan<- failover.ChunkEvent) {
		hedgeCalled = true
		out <- failover.ChunkEvent{Done: true, Executed: true}
	}
	primary := scriptedLeg("P", 0, true, 0, "")
	res, got := runHedged(t, cfg, failover.HedgeRequest{PrimaryHold: 2000, HedgeHold: 2000}, primary, hedge)
	if res.WinnerLeg != 0 || res.HedgeDispatched || hedgeCalled {
		t.Fatalf("insufficient budget must skip hedge softly, got %+v hedgeCalled=%v", res, hedgeCalled)
	}
	if res.SkipReason != failover.SkipInsufficientBudget {
		t.Fatalf("skip reason = %q, want hedge_skipped_insufficient_budget", res.SkipReason)
	}
	if len(got) == 0 || !strings.HasPrefix(got[0], "P-") {
		t.Fatalf("primary must succeed alone, got %v", got)
	}
}

// AC-035-03: default-off, mutating prohibition, 5% rate cap.
func TestHedgingGatesDisabledMutatingRateCap(t *testing.T) {
	t.Parallel()
	primary := scriptedLeg("P", 0, true, 0, "")

	// Disabled by default.
	hedgeCalled := false
	hedge := func(ctx context.Context, leg int, out chan<- failover.ChunkEvent) {
		hedgeCalled = true
		out <- failover.ChunkEvent{Done: true, Executed: true}
	}
	res, _ := runHedged(t, failover.HedgingConfig{
		Policy:       failover.HedgingPolicy{Enabled: false, MaxHedgeRatePct: 100},
		BudgetCovers: func(_, _ int64) bool { return true },
	}, failover.HedgeRequest{PrimaryHold: 1, HedgeHold: 1}, primary, hedge)
	if hedgeCalled || res.SkipReason != failover.SkipDisabled {
		t.Fatalf("disabled hedging must dispatch 0 hedges, got %+v called=%v", res, hedgeCalled)
	}

	// Mutating/stateful prohibition.
	res, _ = runHedged(t, failover.HedgingConfig{
		Policy:       failover.HedgingPolicy{Enabled: true, MaxHedgeRatePct: 100},
		BudgetCovers: func(_, _ int64) bool { return true },
	}, failover.HedgeRequest{Mutating: true, PrimaryHold: 1, HedgeHold: 1}, primary, hedge)
	if hedgeCalled || res.SkipReason != failover.SkipMutating {
		t.Fatalf("mutating request must dispatch 0 hedges, got %+v called=%v", res, hedgeCalled)
	}

	// Rate cap: 5% with sampler at 500 permille never admits.
	gate := failover.NewHedgeRateGate(5, func() int64 { return 500 })
	res, _ = runHedged(t, failover.HedgingConfig{
		Policy:       failover.HedgingPolicy{Enabled: true, HedgeDelay: 0, MaxHedgeRatePct: 5},
		Gate:         gate,
		BudgetCovers: func(_, _ int64) bool { return true },
	}, failover.HedgeRequest{PrimaryHold: 1, HedgeHold: 1}, primary, hedge)
	if res.HedgeDispatched || res.SkipReason != failover.SkipRateCapped {
		t.Fatalf("5%% cap with unlucky sampler must skip, got %+v", res)
	}
}

// AC-035-04: loser settlement honesty (ACTUAL passthrough; never-dispatched RELEASED_ABORTED).
func TestHedgingLoserSettlementClasses(t *testing.T) {
	t.Parallel()
	// Executed loser with provider-reported actuals -> ACTUAL passthrough.
	cfg := failover.HedgingConfig{
		Policy:       failover.HedgingPolicy{Enabled: true, HedgeDelay: 5 * time.Millisecond, MaxHedgeRatePct: 100},
		BudgetCovers: func(_, _ int64) bool { return true },
	}
	primary := barrierLoserLeg("P", false, true, 42, failover.SettlementActual)
	hedge := scriptedLeg("H", 0, true, 0, "")
	res, _ := runHedged(t, cfg, failover.HedgeRequest{PrimaryHold: 1, HedgeHold: 1}, primary, hedge)
	if res.LoserSettlement != failover.SettlementActual || res.LoserTokens != 42 {
		t.Fatalf("executed loser must settle ACTUAL/42, got %q/%d", res.LoserSettlement, res.LoserTokens)
	}

	// Never-dispatched loser -> RELEASED_ABORTED (strictly 0-execution).
	primaryNever := barrierLoserLeg("P", false, false, 0, "")
	res, _ = runHedged(t, cfg, failover.HedgeRequest{PrimaryHold: 1, HedgeHold: 1}, primaryNever, hedge)
	if res.LoserSettlement != failover.SettlementReleasedAborted {
		t.Fatalf("never-executed loser must be RELEASED_ABORTED, got %q", res.LoserSettlement)
	}
}

func TestValidateHedgingPolicy(t *testing.T) {
	t.Parallel()
	if err := failover.ValidateHedgingPolicy(failover.HedgingPolicy{MaxHedgeRatePct: 101}); err == nil {
		t.Fatal("pct>100 must fail validation (422 invalid_hedging_policy)")
	}
	if err := failover.ValidateHedgingPolicy(failover.HedgingPolicy{Enabled: true, MaxHedgeRatePct: 5, HedgeDelay: time.Second}); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
}
