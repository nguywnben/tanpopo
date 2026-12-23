// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0070 / FEAT-035: budget-safe pre-first-token speculative
// hedging. Hedging is default-off, forbidden on mutating/stateful
// calls, capped by max_hedge_rate_pct, and gated on an upfront
// hold(Primary)+hold(Hedge) budget reservation (K=2 worst-case holds):
// when the budget cannot cover both holds the hedge is skipped softly
// and the primary proceeds alone (AC-035-02). An atomic
// firstTokenWinner lock guarantees exactly one leg streams — zero
// interleaved chunks — and the loser socket is cancelled immediately
// with honest settlement (never RELEASED_ABORTED after execution,
// AC-035-04).
package failover

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ErrInvalidHedgingPolicy maps to HTTP 422 invalid_hedging_policy.
var ErrInvalidHedgingPolicy = errors.New("failover: invalid_hedging_policy")

// Loser settlement classes (honest settlement taxonomy, FEAT-035).
const (
	SettlementReleasedAborted = "RELEASED_ABORTED"
	SettlementActual          = "ACTUAL"
	SettlementEstimated       = "ESTIMATED"
	SettlementUnreconciled    = "UNRECONCILED"
)

// HedgeSkipReason explains why no hedge was dispatched.
type HedgeSkipReason string

const (
	SkipNone               HedgeSkipReason = ""
	SkipDisabled           HedgeSkipReason = "hedging_disabled"
	SkipMutating           HedgeSkipReason = "hedging_mutating_request"
	SkipInsufficientBudget HedgeSkipReason = "hedge_skipped_insufficient_budget"
	SkipRateCapped         HedgeSkipReason = "hedge_rate_capped"
	SkipNoHedgeCandidate   HedgeSkipReason = "no_hedge_candidate"
	SkipPrimaryFirstToken  HedgeSkipReason = "primary_first_token"
)

// ChunkEvent is one leg's stream progress report. Tokens is the delta
// produced by this event. Legs must close their channel when finished.
type ChunkEvent struct {
	Data          []byte
	FirstToken    bool
	Done          bool
	Err           error
	Tokens        int64
	Executed      bool
	UsageAccuracy string // ACTUAL | ESTIMATED | UNRECONCILED (loser input)
	// Header/Status ride the first-token event of a leg (TP-IMP-0070
	// ingress adoption): the consumer commits them to the client
	// writer exactly once, when the leg claims the winner lock.
	Header http.Header
	Status int
}

// LegFunc executes one speculative leg. leg 0 is primary, leg 1 hedge.
type LegFunc func(ctx context.Context, leg int, out chan<- ChunkEvent)

// HedgingPolicy is the per-route hedging configuration.
type HedgingPolicy struct {
	Enabled         bool
	HedgeDelay      time.Duration
	MaxHedgeRatePct int // 0..100; 0 never hedges
}

// ValidateHedgingPolicy checks a policy (422 invalid_hedging_policy).
func ValidateHedgingPolicy(p HedgingPolicy) error {
	if p.MaxHedgeRatePct < 0 || p.MaxHedgeRatePct > 100 {
		return fmt.Errorf("%w: max_hedge_rate_pct must be in [0,100]", ErrInvalidHedgingPolicy)
	}
	if p.HedgeDelay < 0 {
		return fmt.Errorf("%w: hedge_delay must be >= 0", ErrInvalidHedgingPolicy)
	}
	return nil
}

// HedgeRequest describes one request's hedging eligibility and holds.
// Holds are opaque integer budget units (picos); the budget gate decides
// coverage, this package never prices.
type HedgeRequest struct {
	Mutating    bool
	Stateful    bool
	PrimaryHold int64
	HedgeHold   int64
}

// HedgeResult reports the race outcome.
type HedgeResult struct {
	WinnerLeg       int // -1 none, 0 primary, 1 hedge
	HedgeDispatched bool
	SkipReason      HedgeSkipReason
	LoserSettlement string
	LoserTokens     int64
	WinnerTokens    int64
	ForwardedEvents int
}

// firstTokenWinner is the atomic first-token lock (BR-035-03).
type firstTokenWinner struct{ state atomic.Int32 }

func (w *firstTokenWinner) claim(leg int) bool { return w.state.CompareAndSwap(0, int32(leg+1)) }
func (w *firstTokenWinner) winner() int {
	v := w.state.Load()
	if v == 0 {
		return -1
	}
	return int(v) - 1
}

// HedgeRateGate caps hedge dispatch at max_hedge_rate_pct of attempts
// (persistent across calls). Decision is by permille sampling.
type HedgeRateGate struct {
	maxPct     int64
	rand       func() int64 // 0..999
	attempts   atomic.Int64
	hedges     atomic.Int64
	dispatched atomic.Int64
}

// NewHedgeRateGate constructs a rate gate. nil rand uses crypto.
func NewHedgeRateGate(maxPct int, randPermille func() int64) *HedgeRateGate {
	if randPermille == nil {
		randPermille = cryptoPermille
	}
	return &HedgeRateGate{maxPct: int64(maxPct), rand: randPermille}
}

func cryptoPermille() int64 {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return 500
	}
	return int64(binary.LittleEndian.Uint64(raw[:]) % 1000)
}

// Allow records one attempt and reports whether a hedge may dispatch.
func (g *HedgeRateGate) Allow() bool {
	if g == nil {
		return false
	}
	g.attempts.Add(1)
	if g.maxPct <= 0 {
		return false
	}
	if g.rand() < g.maxPct*10 {
		g.hedges.Add(1)
		g.dispatched.Add(1)
		return true
	}
	return false
}

// Stats returns (attempts, hedgesDispatched).
func (g *HedgeRateGate) Stats() (int64, int64) {
	if g == nil {
		return 0, 0
	}
	return g.attempts.Load(), g.dispatched.Load()
}

// HedgingConfig configures ExecuteHedged.
type HedgingConfig struct {
	Policy HedgingPolicy
	// Gate optionally persists the rate cap across calls. When nil an
	// ephemeral gate built from Policy.MaxHedgeRatePct is used.
	Gate *HedgeRateGate
	// BudgetCovers reports whether the remaining budget covers
	// hold(Primary)+hold(Hedge) upfront (K=2 worst case). Nil or false
	// skips the hedge softly; the primary always proceeds.
	BudgetCovers func(primaryHold, hedgeHold int64) bool
	// OnLoserSettled receives the loser leg's honest settlement class.
	OnLoserSettled func(leg int, class string, tokens int64)
}

// ExecuteHedged runs the primary leg and, when every gate passes, races
// a speculative hedge leg after Policy.HedgeDelay. Only the
// first-token winner's events are forwarded to out, in order, from this
// single goroutine: zero interleaved chunks by construction. The loser
// context is cancelled immediately at claim time and its settlement is
// classified honestly. Legs must close their channel when finished.
func ExecuteHedged(ctx context.Context, cfg HedgingConfig, req HedgeRequest, primary, hedge LegFunc, out chan<- ChunkEvent) (HedgeResult, error) {
	res := HedgeResult{WinnerLeg: -1}
	if err := ValidateHedgingPolicy(cfg.Policy); err != nil {
		return res, err
	}
	if primary == nil {
		return res, fmt.Errorf("%w: primary leg required", ErrInvalidHedgingPolicy)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gate := cfg.Gate
	if gate == nil {
		gate = NewHedgeRateGate(cfg.Policy.MaxHedgeRatePct, nil)
	}

	// Gate order: disabled -> mutating/stateful -> no candidate ->
	// budget -> rate. Every skip still runs the primary alone.
	var skip HedgeSkipReason
	switch {
	case !cfg.Policy.Enabled:
		skip = SkipDisabled
	case req.Mutating || req.Stateful:
		skip = SkipMutating
	case hedge == nil:
		skip = SkipNoHedgeCandidate
	case cfg.BudgetCovers == nil || !cfg.BudgetCovers(req.PrimaryHold, req.HedgeHold):
		skip = SkipInsufficientBudget
	default:
		// Rate gate is consulted at dispatch time inside the race; a
		// pre-check here would double-count attempts. Mark pending.
		skip = SkipNone
	}
	res.SkipReason = skip

	// Per-leg contexts: claiming the winner cancels ONLY the loser leg.
	primaryCtx, cancelPrimary := context.WithCancel(ctx)
	defer cancelPrimary()
	hedgeCtx, cancelHedge := context.WithCancel(ctx)
	defer cancelHedge()
	cancelLeg := func(leg int) {
		if leg == 0 {
			cancelPrimary()
		} else {
			cancelHedge()
		}
	}

	primaryCh := make(chan ChunkEvent, 64)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(primaryCh)
		primary(primaryCtx, 0, primaryCh)
	}()

	hedgeCh := make(chan ChunkEvent, 64)
	hedgeStarted := false
	hedgeDone := true // until dispatched; startHedge clears it
	var hedgeTimer *time.Timer
	var hedgeTimerC <-chan time.Time
	startHedge := func() {
		if hedgeStarted || hedge == nil {
			return
		}
		if !gate.Allow() {
			res.SkipReason = SkipRateCapped
			return
		}
		hedgeStarted = true
		hedgeDone = false
		res.HedgeDispatched = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(hedgeCh)
			hedge(hedgeCtx, 1, hedgeCh)
		}()
	}
	if skip == SkipNone {
		delay := cfg.Policy.HedgeDelay
		if delay <= 0 {
			startHedge()
		} else {
			hedgeTimer = time.NewTimer(delay)
			hedgeTimerC = hedgeTimer.C
		}
	}
	if hedgeTimer != nil {
		defer hedgeTimer.Stop()
	}

	winner := &firstTokenWinner{}
	loserSettled := false
	settleLoser := func(leg int, ev ChunkEvent) {
		if loserSettled || leg == winner.winner() || leg < 0 {
			return
		}
		loserSettled = true
		class := classifyLoserSettlement(ev)
		res.LoserSettlement = class
		res.LoserTokens = ev.Tokens
		if cfg.OnLoserSettled != nil {
			cfg.OnLoserSettled(leg, class, ev.Tokens)
		}
	}

	primaryDone := false
	// Pending only while the hedge timer is armed. An immediate
	// (delay<=0) dispatch attempt that the rate gate denied is final:
	// no timer exists to revisit it, so the race is primary-only.
	hedgePending := skip == SkipNone && !hedgeStarted && hedgeTimerC != nil
	for !primaryDone || hedgePending || (hedgeStarted && !hedgeDone) {
		select {
		case <-ctx.Done():
			cancelPrimary()
			cancelHedge()
			wg.Wait()
			res.WinnerLeg = winner.winner()
			return res, nil
		case <-hedgeTimerC:
			hedgeTimerC = nil
			hedgePending = false
			if winner.winner() == -1 {
				startHedge()
				if !hedgeStarted {
					hedgeDone = true
				}
			} else {
				hedgeDone = true
			}
		case ev, ok := <-primaryCh:
			if !ok {
				primaryDone = true
				// A leg closing without a Done event still settles
				// as loser when the other leg won (guarded inside).
				settleLoser(0, ChunkEvent{Done: true, Executed: true})
				continue
			}
			res = forwardLegEvent(0, ev, winner, cancelLeg, settleLoser, out, &res)
			if ev.Done {
				primaryDone = true
				// Winner finished; loser ctx already cancelled at
				// claim. Drain happens via loop until hedgeDone.
			}
		case ev, ok := <-hedgeCh:
			if !hedgeStarted {
				// No hedge running: this case must not spin. Block on
				// primary only by disabling via nil channel semantics:
				// emulate by sleeping on ctx timer path.
				hedgeCh = nil
				continue
			}
			if !ok {
				hedgeDone = true
				settleLoser(1, ChunkEvent{Done: true, Executed: true})
				continue
			}
			res = forwardLegEvent(1, ev, winner, cancelLeg, settleLoser, out, &res)
			if ev.Done {
				hedgeDone = true
			}
		}
		if winner.winner() >= 0 && hedgeStarted && !hedgeDone {
			// Loser cancelled; keep draining its channel above until
			// Done/close so settlement is recorded before return.
		}
	}
	wg.Wait()
	res.WinnerLeg = winner.winner()
	if res.WinnerLeg >= 0 && res.SkipReason == SkipNone && !res.HedgeDispatched {
		res.SkipReason = SkipPrimaryFirstToken
	}
	return res, nil
}

func otherLeg(w int) int {
	if w == 0 {
		return 1
	}
	if w == 1 {
		return 0
	}
	return -1
}

// forwardLegEvent claims the winner lock on first token, forwards only
// winner events, and settles the loser on its terminal event.
func forwardLegEvent(leg int, ev ChunkEvent, winner *firstTokenWinner, cancelLeg func(int), settleLoser func(int, ChunkEvent), out chan<- ChunkEvent, res *HedgeResult) HedgeResult {
	if ev.FirstToken {
		if winner.claim(leg) {
			cancelLeg(otherLeg(leg)) // loser socket cancelled immediately
		}
	}
	w := winner.winner()
	if w == leg {
		res.WinnerTokens += ev.Tokens
		res.ForwardedEvents++
		out <- ev
		return *res
	}
	if w >= 0 && w != leg {
		// Loser traffic: never forwarded. Terminal event settles it.
		if ev.Done {
			settleLoser(leg, ev)
		}
		return *res
	}
	// No winner yet: pre-first-token events (heartbeats, errors) from
	// either leg are not forwarded; a failed leg's Done with Err before
	// any first token leaves the race to the other leg.
	if ev.Done && ev.Err == nil && !ev.FirstToken {
		// Stream completed without an explicit first-token marker:
		// treat payload-bearing completion as the winner so a
		// non-streaming leg still delivers.
		if ev.Tokens > 0 || len(ev.Data) > 0 {
			if winner.claim(leg) {
				res.WinnerTokens += ev.Tokens
				res.ForwardedEvents++
				out <- ev
			}
		}
	}
	return *res
}

// classifyLoserSettlement maps a loser terminal event to its honest
// settlement class. RELEASED_ABORTED is reserved for never-dispatched
// legs; every executed loser settles ACTUAL/ESTIMATED/UNRECONCILED.
func classifyLoserSettlement(ev ChunkEvent) string {
	if !ev.Executed && ev.Tokens == 0 {
		return SettlementReleasedAborted
	}
	switch ev.UsageAccuracy {
	case SettlementActual, SettlementEstimated, SettlementUnreconciled:
		return ev.UsageAccuracy
	}
	if ev.Tokens > 0 {
		return SettlementEstimated
	}
	return SettlementUnreconciled
}
