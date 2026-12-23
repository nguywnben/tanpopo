// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0070 / FEAT-033 (FND-004): multi-stage request deadlines —
// end-to-end request timeout, first-token (TTFT) timeout, idle-chunk
// timeout, and the monotonic X-Tanpopo-Timeout-Ms client clamp. Client
// deadlines are isolated from SM-04 (OutcomeClientCanceled); upstream
// TTFT stalls penalize the deployment (OutcomeSystemFault) and fail over
// pre-stream (AC-033-01..03).
package failover

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
)

// Canonical deadline errors (FEAT-033 wire codes).
var (
	ErrInvalidTimeoutHeader   = errors.New("failover: invalid_timeout_header")
	ErrClientDeadlineExceeded = errors.New("failover: client_deadline_exceeded")
	ErrTTFTTimeout            = errors.New("failover: upstream_ttft_timeout")
)

// DefaultMaxClientTimeoutMs is the absolute ceiling for
// X-Tanpopo-Timeout-Ms when a route policy sets no tighter bound
// (routes persist request_timeout_ms in [500, 300000]).
const DefaultMaxClientTimeoutMs = 300_000

// DeadlinePolicy carries the wired multi-stage deadlines for one route.
type DeadlinePolicy struct {
	RequestTimeout   time.Duration
	TTFTTimeout      time.Duration
	IdleChunkTimeout time.Duration
}

// ParseClientTimeoutMs parses X-Tanpopo-Timeout-Ms and clamps it
// monotonically: the client may only shorten the route deadline, never
// extend it (BR-033-02). An absent header returns the route deadline.
// Malformed, non-positive, or overflowing values fail closed with
// ErrInvalidTimeoutHeader (HTTP 400 invalid_timeout_header).
func ParseClientTimeoutMs(raw string, policy DeadlinePolicy) (time.Duration, error) {
	ceiling := policy.RequestTimeout
	if ceiling <= 0 {
		ceiling = time.Duration(DefaultMaxClientTimeoutMs) * time.Millisecond
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ceiling, nil
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms <= 0 {
		return 0, fmt.Errorf("%w: %q", ErrInvalidTimeoutHeader, raw)
	}
	d := time.Duration(ms) * time.Millisecond
	if d <= 0 { // overflow guard for absurd values
		return 0, fmt.Errorf("%w: %q", ErrInvalidTimeoutHeader, raw)
	}
	if d > ceiling {
		d = ceiling
	}
	return d, nil
}

// ClassifyAttempt maps a finished attempt's timing onto SM-04 outcomes
// under the deadline policy (BR-033-01/02/03):
//
//   - caller deadline exceeded -> OutcomeClientCanceled (SM-04 isolated)
//   - first token slower than TTFTTimeout (pre-stream failure) ->
//     OutcomeSystemFault (upstream stall penalized)
//   - otherwise -> the attempt's own outcome kind
func ClassifyAttempt(policy DeadlinePolicy, attempt AttemptResult, firstTokenLatency time.Duration, callerDeadlineHit bool) breaker.OutcomeKind {
	if callerDeadlineHit {
		return breaker.OutcomeClientCanceled
	}
	if !attempt.StreamStarted && policy.TTFTTimeout > 0 && firstTokenLatency > policy.TTFTTimeout {
		return breaker.OutcomeSystemFault
	}
	return attempt.Outcome
}

// IdleWatcher tracks the idle-chunk deadline for one stream: every chunk
// resets the timer; expiry before the next chunk aborts the stream
// (BR-033-01). A zero timeout disables the watchdog.
type IdleWatcher struct {
	timeout time.Duration
	now     func() time.Time

	mu   sync.Mutex
	last time.Time
	done bool
}

// NewIdleWatcher constructs an idle-chunk watchdog.
func NewIdleWatcher(timeout time.Duration, now func() time.Time) *IdleWatcher {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &IdleWatcher{timeout: timeout, now: now, last: now()}
}

// ObserveChunk records chunk progress and reports whether the idle
// deadline had already expired before this chunk (chunk too late).
func (w *IdleWatcher) ObserveChunk() bool {
	if w == nil || w.timeout <= 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	late := !w.done && now.Sub(w.last) > w.timeout
	w.last = now
	return late
}

// Expired reports whether the idle deadline has passed since the last
// chunk and the stream has not finished.
func (w *IdleWatcher) Expired() bool {
	if w == nil || w.timeout <= 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.done && w.now().Sub(w.last) > w.timeout
}

// Finish marks the stream complete; later expiry checks are inert.
func (w *IdleWatcher) Finish() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.done = true
	w.mu.Unlock()
}

// AttemptContext derives the per-attempt context bounded by the request
// deadline: the caller deadline always wins over the TTFT bound.
func AttemptContext(ctx context.Context, policy DeadlinePolicy, requestDeadline time.Time) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !requestDeadline.IsZero() {
		return context.WithDeadline(ctx, requestDeadline)
	}
	if policy.RequestTimeout > 0 {
		return context.WithTimeout(ctx, policy.RequestTimeout)
	}
	return context.WithCancel(ctx)
}
