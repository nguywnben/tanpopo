// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0070 / FEAT-032 (DOM-05): cluster-coordinated SM-04 breakers.
//
// The node-local CircuitBreaker above remains the RAM fallback. When a
// SharedBreakerStore is configured, trips, Retry-After cooldowns, and the
// single HALF_OPEN probe slot are coordinated cluster-wide through the
// store (Valkey-backed in production, see internal/cluster/valkey), so a
// 429 Retry-After observed on one pod parks the deployment on every pod
// (AC-032-01). Store outages degrade cleanly to the node-local breaker
// (AC-032-03): the wrapper counts fallbacks and never masks the local
// decision.
package breaker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// ErrInvalidBreakerConfig maps to HTTP 422 invalid_breaker_config.
var ErrInvalidBreakerConfig = errors.New("breaker: invalid_breaker_config")

// SharedTrip is the cluster-shared SM-04 view of one deployment.
type SharedTrip struct {
	State        string // THROTTLED_COOLDOWN or CIRCUIT_OPEN_UNHEALTHY
	UntilUnixMs  int64
	ProbeOwner   string // node ID holding the HALF_OPEN probe slot
	ProbeSeq     uint64
	ProbeUntilMs int64
	// ProbeInFlight reports a fresh shared probe slot (Valkey path;
	// the fake/store owner string may be empty there).
	ProbeInFlight bool
}

// SharedBreakerStore coordinates SM-04 trips and the single-pod HALF_OPEN
// probe across the cluster. Implementations must be linearizable per
// (orgID, deploymentID). A returned error means "unknown": callers fall
// back to node-local state.
type SharedBreakerStore interface {
	GetTrip(ctx context.Context, orgID, deploymentID string) (SharedTrip, bool, error)
	Trip(ctx context.Context, orgID, deploymentID string, trip SharedTrip) error
	AcquireProbe(ctx context.Context, orgID, deploymentID, nodeID string, ttl time.Duration) (seq uint64, ok bool, err error)
	ReleaseProbe(ctx context.Context, orgID, deploymentID, nodeID string, seq uint64) error
	Clear(ctx context.Context, orgID, deploymentID string) error
	// ClearExpired deletes the shared trip only when its cooldown
	// has already passed (conditional; never wipes a fresh re-trip).
	ClearExpired(ctx context.Context, orgID, deploymentID string) error
}

// ClusterCircuitBreaker wraps a node-local CircuitBreaker with optional
// cluster coordination. With a nil store it behaves exactly like the
// local breaker.
type ClusterCircuitBreaker struct {
	local     *CircuitBreaker
	store     SharedBreakerStore
	nodeID    string
	probeTTL  time.Duration
	fallbacks atomic.Int64
}

// ClusterConfig configures a ClusterCircuitBreaker.
type ClusterConfig struct {
	Local    *CircuitBreaker
	Store    SharedBreakerStore
	NodeID   string
	ProbeTTL time.Duration // default 30s
}

// NewClusterCircuitBreaker constructs the cluster-coordinated wrapper.
func NewClusterCircuitBreaker(cfg ClusterConfig) *ClusterCircuitBreaker {
	ttl := cfg.ProbeTTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &ClusterCircuitBreaker{local: cfg.Local, store: cfg.Store, nodeID: cfg.NodeID, probeTTL: ttl}
}

// Local returns the wrapped node-local breaker (RAM fallback authority).
func (c *ClusterCircuitBreaker) Local() *CircuitBreaker { return c.local }

// Fallbacks counts operations served from node-local state because the
// shared store was unavailable (AC-032-03 observability).
func (c *ClusterCircuitBreaker) Fallbacks() int64 { return c.fallbacks.Load() }

func (c *ClusterCircuitBreaker) now() time.Time {
	if c != nil && c.local != nil {
		return c.local.now()
	}
	return time.Now().UTC()
}

// SharedState reports the cluster-shared view when available; otherwise
// it reports the node-local view. found=false means no shared trip exists
// (or the store is unreachable and local state is healthy).
func (c *ClusterCircuitBreaker) SharedState(ctx context.Context, orgID, deploymentID string) (SharedTrip, bool) {
	if c == nil || c.store == nil {
		return SharedTrip{}, false
	}
	trip, found, err := c.store.GetTrip(ctx, orgID, deploymentID)
	if err != nil {
		c.fallbacks.Add(1)
		return SharedTrip{}, false
	}
	return trip, found
}

// AcquireAttempt consults the shared trip first: a cluster-wide cooldown
// or open circuit denies the attempt on every pod. When the shared
// circuit has cooled down, exactly one pod wins the HALF_OPEN probe slot
// through the store; other pods are denied until the probe resolves.
// All store errors degrade to the node-local decision.
func (c *ClusterCircuitBreaker) AcquireAttempt(ctx context.Context, orgID, deploymentID, snapshotState string, snapshotCooldownUntilMs *int64) (allowed bool, state string, isProbe bool, release func()) {
	if c == nil || c.store == nil {
		return c.local.AcquireAttempt(deploymentID, snapshotState, snapshotCooldownUntilMs)
	}
	now := c.now()
	trip, found, err := c.store.GetTrip(ctx, orgID, deploymentID)
	if err != nil {
		c.fallbacks.Add(1)
		return c.local.AcquireAttempt(deploymentID, snapshotState, snapshotCooldownUntilMs)
	}
	if !found {
		return c.local.AcquireAttempt(deploymentID, snapshotState, snapshotCooldownUntilMs)
	}
	until := time.UnixMilli(trip.UntilUnixMs).UTC()
	switch trip.State {
	case StateThrottledCooldown:
		if now.Before(until) {
			return false, StateThrottledCooldown, false, nil
		}
		_ = c.store.ClearExpired(ctx, orgID, deploymentID)
		return c.local.AcquireAttempt(deploymentID, snapshotState, snapshotCooldownUntilMs)
	case StateCircuitOpenUnhealthy:
		if now.Before(until) {
			return false, StateCircuitOpenUnhealthy, false, nil
		}
		// Cooled down: single-pod probe election across the cluster.
		seq, ok, perr := c.store.AcquireProbe(ctx, orgID, deploymentID, c.nodeID, c.probeTTL)
		if perr != nil {
			c.fallbacks.Add(1)
			return c.local.AcquireAttempt(deploymentID, snapshotState, snapshotCooldownUntilMs)
		}
		if !ok {
			return false, StateHalfOpenProbing, false, nil
		}
		// Mirror the probe locally so local accounting agrees. The
		// local mirror is authoritative same-pod (C-1): if it denies
		// because a probe is already in flight here, release the
		// just-acquired shared slot and deny.
		localAllowed, localState, _, localRelease := c.local.AcquireAttempt(deploymentID, StateHalfOpenProbing, nil)
		if !localAllowed {
			rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = c.store.ReleaseProbe(rctx, orgID, deploymentID, c.nodeID, seq)
			cancel()
			if localState == "" {
				localState = StateHalfOpenProbing
			}
			return false, localState, false, nil
		}
		return true, StateHalfOpenProbing, true, func() {
			if localRelease != nil {
				localRelease()
			}
			rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = c.store.ReleaseProbe(rctx, orgID, deploymentID, c.nodeID, seq)
		}
	default:
		return c.local.AcquireAttempt(deploymentID, snapshotState, snapshotCooldownUntilMs)
	}
}

// RecordOutcome records the outcome locally and mirrors throttle/open
// transitions into the shared store so peer pods observe them.
func (c *ClusterCircuitBreaker) RecordOutcome(ctx context.Context, orgID, deploymentID string, outcome AttemptOutcome) {
	if c == nil {
		return
	}
	c.local.RecordOutcome(deploymentID, outcome)
	if c.store == nil {
		return
	}
	st := c.local.PeekState(deploymentID, StateActiveHealthy, nil)
	if st.State != StateThrottledCooldown && st.State != StateCircuitOpenUnhealthy {
		return
	}
	until := st.CooldownUntil
	if st.State == StateCircuitOpenUnhealthy {
		until = st.OpenUntil
	}
	if until.IsZero() {
		until = c.now().Add(c.local.cfg.OpenCooldown)
	}
	trip := SharedTrip{State: st.State, UntilUnixMs: until.UnixMilli()}
	if err := c.store.Trip(ctx, orgID, deploymentID, trip); err != nil {
		c.fallbacks.Add(1)
	}
}

// TripNow manually trips a deployment open (BR-032-03 breaker-trip).
// The trip is mirrored to the shared store when configured.
func (b *CircuitBreaker) TripNow(deploymentID string, cooldown time.Duration) error {
	if b == nil || strings.TrimSpace(deploymentID) == "" {
		return fmt.Errorf("%w: deployment id required", ErrInvalidBreakerConfig)
	}
	if cooldown < 0 {
		return fmt.Errorf("%w: cooldown must be >= 0", ErrInvalidBreakerConfig)
	}
	if cooldown == 0 {
		cooldown = b.cfg.OpenCooldown
	}
	now := b.now()
	d := b.getOrCreate(deploymentID)
	d.mu.Lock()
	if d.state == "" {
		d.state = StateActiveHealthy
	}
	prev := d.state
	d.state = StateCircuitOpenUnhealthy
	d.openUntil = now.Add(cooldown)
	d.probeInFlight = false
	d.probeSuccesses = 0
	changed := prev != StateCircuitOpenUnhealthy
	d.mu.Unlock()
	if changed && b.cfg.OnTransition != nil {
		b.cfg.OnTransition(deploymentID, prev, StateCircuitOpenUnhealthy)
	}
	return nil
}

// ResetNow manually resets a deployment to ACTIVE_HEALTHY
// (BR-032-03 breaker-reset).
func (b *CircuitBreaker) ResetNow(deploymentID string) error {
	if b == nil || strings.TrimSpace(deploymentID) == "" {
		return fmt.Errorf("%w: deployment id required", ErrInvalidBreakerConfig)
	}
	d := b.getOrCreate(deploymentID)
	d.mu.Lock()
	prev := d.state
	b.resetToHealthyLocked(d)
	d.mu.Unlock()
	if prev != "" && prev != StateActiveHealthy && b.cfg.OnTransition != nil {
		b.cfg.OnTransition(deploymentID, prev, StateActiveHealthy)
	}
	return nil
}

// RecordStallProbe records an opt-in max_tokens:1 GPU stall canary
// (BR-032-03). A timed-out canary trips the circuit OPEN even when the
// shallow /health endpoint still returns 200 (AC-032-02). When stall
// probing is disabled the canary is a no-op and reports false.
func (b *CircuitBreaker) RecordStallProbe(deploymentID string, latency time.Duration, timedOut bool) bool {
	if b == nil || deploymentID == "" || !b.cfg.StallProbeEnabled {
		return false
	}
	if !timedOut {
		b.RecordOutcome(deploymentID, AttemptOutcome{Kind: OutcomeSuccess, Latency: latency, IsProbe: true})
		return false
	}
	b.RecordOutcome(deploymentID, AttemptOutcome{Kind: OutcomeStallTimeout, Latency: latency, IsProbe: true})
	return true
}

// ValidateBreakerConfig checks operator-supplied SM-04 thresholds
// (422 invalid_breaker_config on violation).
func ValidateBreakerConfig(cfg Config) error {
	if cfg.FailureRatio < 0 || cfg.FailureRatio > 1 {
		return fmt.Errorf("%w: failure_ratio must be in [0,1]", ErrInvalidBreakerConfig)
	}
	if cfg.OpenCooldown < 0 || cfg.ConsecutiveFailureLimit < 0 || cfg.MinSamples < 0 {
		return fmt.Errorf("%w: thresholds must be >= 0", ErrInvalidBreakerConfig)
	}
	if cfg.MaxRetryAfter > 0 && cfg.MinRetryAfter > cfg.MaxRetryAfter {
		return fmt.Errorf("%w: min_retry_after exceeds max_retry_after", ErrInvalidBreakerConfig)
	}
	return nil
}

// RetryBudget is the cluster retry-storm ceiling (BR-032-02): retries are
// capped at 10% of primary traffic per window so a brownout cannot turn
// into a self-inflicted retry storm (AC-032-03). The local implementation
// is a fixed-window counter; the Valkey implementation shares one counter
// under the org hash tag.
type RetryBudget interface {
	// AllowRetry reports whether one retry hop may proceed now.
	AllowRetry(ctx context.Context, orgID string) (bool, error)
}

// LocalRetryBudget is a node-local fixed-window RetryBudget.
type LocalRetryBudget struct {
	maxPerWindow int64
	window       time.Duration
	now          func() time.Time
	count        atomic.Int64
	windowStart  atomic.Int64 // unix nano
}

// NewLocalRetryBudget constructs a local retry budget. A non-positive
// maxPerWindow disables retries (fail-closed); a non-positive window
// uses one minute.
func NewLocalRetryBudget(maxPerWindow int64, window time.Duration, now func() time.Time) *LocalRetryBudget {
	if window <= 0 {
		window = time.Minute
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &LocalRetryBudget{maxPerWindow: maxPerWindow, window: window, now: now}
}

// AllowRetry consumes one retry token when the window budget remains.
func (r *LocalRetryBudget) AllowRetry(_ context.Context, _ string) (bool, error) {
	if r == nil || r.maxPerWindow <= 0 {
		return false, nil
	}
	nowNano := r.now().UnixNano()
	start := r.windowStart.Load()
	if start == 0 || nowNano-start >= int64(r.window) {
		for r.windowStart.CompareAndSwap(start, nowNano) {
			r.count.Store(0)
			break
		}
		// Another goroutine may have reset concurrently; reload.
		start = r.windowStart.Load()
		if nowNano-start < 0 {
			start = nowNano
		}
	}
	for {
		cur := r.count.Load()
		if cur >= r.maxPerWindow {
			return false, nil
		}
		if r.count.CompareAndSwap(cur, cur+1) {
			return true, nil
		}
	}
}

// DefaultRetryBudgetMax derives the 10% ceiling: at most one retry per
// ten primary requests in the window (integer arithmetic, no floats).
func DefaultRetryBudgetMax(primaryPerWindow int64) int64 {
	if primaryPerWindow <= 0 {
		return 0
	}
	return primaryPerWindow / 10
}

// SetOnTransition installs (or replaces) the transition observer. The
// ingress server uses it when adopting a serve-constructed local breaker
// so telemetry state gauges keep following cluster-mirrored trips.
func (b *CircuitBreaker) SetOnTransition(fn func(deploymentID, prevState, newState string)) {
	if b == nil {
		return
	}
	b.cfg.OnTransition = fn
}

// TripNow manually trips a deployment and mirrors the trip cluster-wide
// when a shared store is configured (admin breaker-trip, BR-032-03).
func (c *ClusterCircuitBreaker) TripNow(ctx context.Context, orgID, deploymentID string, cooldown time.Duration) error {
	if c == nil || c.local == nil {
		return fmt.Errorf("%w: breaker unavailable", ErrInvalidBreakerConfig)
	}
	if err := c.local.TripNow(deploymentID, cooldown); err != nil {
		return err
	}
	if c.store == nil {
		return nil
	}
	st := c.local.PeekState(deploymentID, StateActiveHealthy, nil)
	until := st.OpenUntil
	if until.IsZero() {
		until = c.now().Add(c.local.cfg.OpenCooldown)
	}
	if err := c.store.Trip(ctx, orgID, deploymentID, SharedTrip{State: StateCircuitOpenUnhealthy, UntilUnixMs: until.UnixMilli()}); err != nil {
		c.fallbacks.Add(1)
	}
	return nil
}

// ResetNow manually resets a deployment locally and clears the shared
// trip cluster-wide (admin breaker-reset, BR-032-03).
func (c *ClusterCircuitBreaker) ResetNow(ctx context.Context, orgID, deploymentID string) error {
	if c == nil || c.local == nil {
		return fmt.Errorf("%w: breaker unavailable", ErrInvalidBreakerConfig)
	}
	if err := c.local.ResetNow(deploymentID); err != nil {
		return err
	}
	if c.store == nil {
		return nil
	}
	if err := c.store.Clear(ctx, orgID, deploymentID); err != nil {
		c.fallbacks.Add(1)
	}
	return nil
}

// Status reports the effective SM-04 view: the shared trip when present
// and unexpired, otherwise the node-local view.
func (c *ClusterCircuitBreaker) Status(ctx context.Context, orgID, deploymentID, snapshotState string, snapshotCooldownUntilMs *int64) DeploymentStatus {
	if c == nil {
		return DeploymentStatus{State: StateActiveHealthy, Eligible: true}
	}
	if trip, found := c.SharedState(ctx, orgID, deploymentID); found {
		local := c.local.PeekState(deploymentID, snapshotState, snapshotCooldownUntilMs)
		until := time.UnixMilli(trip.UntilUnixMs).UTC()
		if c.now().Before(until) {
			st := DeploymentStatus{
				State:          trip.State,
				Eligible:       false,
				ProbeInFlight:  trip.ProbeOwner != "" || trip.ProbeInFlight,
				EWMALatency:    local.EWMALatency,
				HasEWMALatency: local.HasEWMALatency,
			}
			if trip.State == StateThrottledCooldown {
				st.CooldownUntil = until
			} else {
				st.OpenUntil = until
			}
			return st
		}
	}
	return c.local.PeekState(deploymentID, snapshotState, snapshotCooldownUntilMs)
}

// StallProbeEnabled reports the opt-in canary switch (worker gate).
func (b *CircuitBreaker) StallProbeEnabled() bool {
	return b != nil && b.cfg.StallProbeEnabled
}

// StallProbeInterval returns the effective canary cadence (default 30s).
func (b *CircuitBreaker) StallProbeInterval() time.Duration {
	if b == nil || b.cfg.StallProbeInterval <= 0 {
		return 30 * time.Second
	}
	return b.cfg.StallProbeInterval
}

// RecordStallProbe records a stall canary locally and mirrors the
// resulting trip cluster-wide when the canary trips the circuit
// (TP-IMP-0070 QA observation: stall trips must not stay pod-local).
func (c *ClusterCircuitBreaker) RecordStallProbe(ctx context.Context, orgID, deploymentID string, latency time.Duration, timedOut bool) bool {
	if c == nil || c.local == nil {
		return false
	}
	tripped := c.local.RecordStallProbe(deploymentID, latency, timedOut)
	if !tripped || c.store == nil {
		return tripped
	}
	st := c.local.PeekState(deploymentID, StateActiveHealthy, nil)
	until := st.OpenUntil
	if until.IsZero() {
		until = c.now().Add(c.local.cfg.OpenCooldown)
	}
	// Stall canaries record after their probe context timed out
	// (QA observation on cceab7e8): mirror on a fresh bounded
	// context when the caller's context is already done.
	tripCtx := ctx
	if ctx == nil || ctx.Err() != nil {
		var cancel context.CancelFunc
		tripCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	if err := c.store.Trip(tripCtx, orgID, deploymentID, SharedTrip{State: StateCircuitOpenUnhealthy, UntilUnixMs: until.UnixMilli()}); err != nil {
		c.fallbacks.Add(1)
	}
	return tripped
}
