// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package breaker_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// fakeSharedStore is an in-memory SharedBreakerStore with the same
// linearizable semantics the Valkey implementation provides per key.
type fakeSharedStore struct {
	mu    sync.Mutex
	now   func() time.Time
	trips map[string]breaker.SharedTrip
	err   error
}

func newFakeSharedStore(now func() time.Time) *fakeSharedStore {
	return &fakeSharedStore{now: now, trips: map[string]breaker.SharedTrip{}}
}

func (f *fakeSharedStore) key(orgID, dep string) string { return orgID + "|" + dep }

func (f *fakeSharedStore) GetTrip(_ context.Context, orgID, dep string) (breaker.SharedTrip, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return breaker.SharedTrip{}, false, f.err
	}
	trip, ok := f.trips[f.key(orgID, dep)]
	if !ok {
		return breaker.SharedTrip{}, false, nil
	}
	// Expired rows stay visible so probe election can run (mirrors Lua).
	return trip, true, nil
}

func (f *fakeSharedStore) Trip(_ context.Context, orgID, dep string, trip breaker.SharedTrip) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	existing := f.trips[f.key(orgID, dep)]
	trip.ProbeOwner = existing.ProbeOwner
	trip.ProbeSeq = existing.ProbeSeq
	trip.ProbeUntilMs = existing.ProbeUntilMs
	f.trips[f.key(orgID, dep)] = trip
	return nil
}

func (f *fakeSharedStore) AcquireProbe(_ context.Context, orgID, dep, nodeID string, ttl time.Duration) (uint64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, false, f.err
	}
	k := f.key(orgID, dep)
	trip := f.trips[k]
	nowMs := f.now().UnixMilli()
	if trip.ProbeOwner != "" && trip.ProbeUntilMs > nowMs {
		return 0, false, nil
	}
	trip.ProbeSeq++
	trip.ProbeOwner = nodeID
	trip.ProbeUntilMs = nowMs + ttl.Milliseconds()
	f.trips[k] = trip
	return trip.ProbeSeq, true, nil
}

func (f *fakeSharedStore) ReleaseProbe(_ context.Context, orgID, dep, nodeID string, seq uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	k := f.key(orgID, dep)
	trip := f.trips[k]
	if trip.ProbeOwner == nodeID && trip.ProbeSeq == seq {
		trip.ProbeOwner = ""
		trip.ProbeUntilMs = 0
		f.trips[k] = trip
	}
	return nil
}

func (f *fakeSharedStore) ClearExpired(_ context.Context, orgID, dep string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	k := f.key(orgID, dep)
	if trip, ok := f.trips[k]; ok && trip.UntilUnixMs <= f.now().UnixMilli() {
		delete(f.trips, k)
	}
	return nil
}

func (f *fakeSharedStore) Clear(_ context.Context, orgID, dep string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	delete(f.trips, f.key(orgID, dep))
	return nil
}

func newLocalBreaker(clk *clock.FakeClock) *breaker.CircuitBreaker {
	return breaker.New(breaker.Config{
		Now:      func() time.Time { return clk.Now() },
		JitterFn: func(base time.Duration) time.Duration { return base },
	})
}

// AC-032-01: Pod 1 observes 429 Retry-After: 20; Pods 2..4 skip the
// deployment cluster-wide; after cooldown exactly one pod probes.
func TestClusterBreakerSharedCooldownAndSingleProbe(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	store := newFakeSharedStore(func() time.Time { return clk.Now() })
	ctx := context.Background()

	pod1 := breaker.NewClusterCircuitBreaker(breaker.ClusterConfig{Local: newLocalBreaker(clk), Store: store, NodeID: "pod-1"})
	pod2 := breaker.NewClusterCircuitBreaker(breaker.ClusterConfig{Local: newLocalBreaker(clk), Store: store, NodeID: "pod-2"})

	pod1.RecordOutcome(ctx, "org_1", "dep_a", breaker.AttemptOutcome{Kind: breaker.OutcomeThrottle429, RetryAfterRaw: "20"})

	// Pod 2 has a fresh local breaker but must observe the shared trip.
	ok, state, _, _ := pod2.AcquireAttempt(ctx, "org_1", "dep_a", breaker.StateActiveHealthy, nil)
	if ok || state != breaker.StateThrottledCooldown {
		t.Fatalf("pod2 must skip throttled dep cluster-wide, got ok=%v state=%s", ok, state)
	}

	// Trip pod1 open via stall-class faults, wait out cooldown, then race.
	for i := 0; i < 5; i++ {
		pod1.Local().RecordOutcome("dep_b", breaker.AttemptOutcome{Kind: breaker.OutcomeSystemFault})
	}
	pod1.RecordOutcome(ctx, "org_1", "dep_b", breaker.AttemptOutcome{Kind: breaker.OutcomeSystemFault})
	clk.Advance(31 * time.Second)

	// Sequential exclusivity: holder blocks the next pod.
	clk.Advance(31 * time.Second)
	// Force a fresh open trip shared by both pods.
	_ = pod1.Local().TripNow("dep_c", time.Second)
	pod1.RecordOutcome(ctx, "org_1", "dep_c", breaker.AttemptOutcome{Kind: breaker.OutcomeSystemFault})
	clk.Advance(2 * time.Second)
	okP1, _, probeP1, relP1 := pod1.AcquireAttempt(ctx, "org_1", "dep_c", breaker.StateActiveHealthy, nil)
	if !okP1 || !probeP1 {
		t.Fatalf("pod1 must win the single HALF_OPEN probe, ok=%v probe=%v", okP1, probeP1)
	}
	okP2, stateP2, _, _ := pod2.AcquireAttempt(ctx, "org_1", "dep_c", breaker.StateActiveHealthy, nil)
	if okP2 || stateP2 != breaker.StateHalfOpenProbing {
		t.Fatalf("pod2 must be denied while pod1 probes, ok=%v state=%s", okP2, stateP2)
	}
	relP1()
	okP2b, _, probeP2b, relP2b := pod2.AcquireAttempt(ctx, "org_1", "dep_c", breaker.StateActiveHealthy, nil)
	if !okP2b || !probeP2b {
		t.Fatalf("pod2 must win probe after pod1 releases, ok=%v probe=%v", okP2b, probeP2b)
	}
	relP2b()
}

// AC-032-02: max_tokens:1 stall timeout trips OPEN despite healthy /health.
func TestStallProbeTripsDespiteHealthyEndpoints(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	cb := breaker.New(breaker.Config{
		Now:               func() time.Time { return clk.Now() },
		JitterFn:          func(base time.Duration) time.Duration { return base },
		StallProbeEnabled: true,
	})
	// Healthy shallow checks keep succeeding.
	for i := 0; i < 3; i++ {
		cb.RecordOutcome("dep_gpu", breaker.AttemptOutcome{Kind: breaker.OutcomeSuccess, Latency: 5 * time.Millisecond})
	}
	if !cb.RecordStallProbe("dep_gpu", 2*time.Second, true) {
		t.Fatal("timed-out stall canary must report a trip")
	}
	st := cb.PeekState("dep_gpu", breaker.StateActiveHealthy, nil)
	if st.State != breaker.StateCircuitOpenUnhealthy || st.Eligible {
		t.Fatalf("stall timeout must trip OPEN, got %+v", st)
	}

	// Disabled probing is a no-op (default-off, BR-032-03).
	cbOff := newLocalBreaker(clk)
	if cbOff.RecordStallProbe("dep_gpu", 2*time.Second, true) {
		t.Fatal("disabled stall probe must be a no-op")
	}
	stOff := cbOff.PeekState("dep_gpu", breaker.StateActiveHealthy, nil)
	if stOff.State != breaker.StateActiveHealthy {
		t.Fatalf("disabled probe must not trip, got %+v", stOff)
	}
}

// AC-032-03 (local half): store outage degrades to RAM; retry budget caps at 10%.
func TestClusterBreakerStoreOutageFallbackAndRetryBudget(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	store := newFakeSharedStore(func() time.Time { return clk.Now() })
	store.err = errors.New("valkey unavailable")
	ctx := context.Background()

	pod := breaker.NewClusterCircuitBreaker(breaker.ClusterConfig{Local: newLocalBreaker(clk), Store: store, NodeID: "pod-1"})
	pod.RecordOutcome(ctx, "org_1", "dep_x", breaker.AttemptOutcome{Kind: breaker.OutcomeThrottle429, RetryAfterRaw: "20"})
	ok, state, _, _ := pod.AcquireAttempt(ctx, "org_1", "dep_x", breaker.StateActiveHealthy, nil)
	if ok || state != breaker.StateThrottledCooldown {
		t.Fatalf("local fallback must still enforce cooldown, ok=%v state=%s", ok, state)
	}
	if pod.Fallbacks() == 0 {
		t.Fatal("store outage must be counted as fallback")
	}

	// Retry budget: 1000 primaries/window -> <=100 retries (10%).
	if got := breaker.DefaultRetryBudgetMax(1000); got != 100 {
		t.Fatalf("10%% retry ceiling for 1000 primaries = 100, got %d", got)
	}
	budget := breaker.NewLocalRetryBudget(breaker.DefaultRetryBudgetMax(1000), time.Minute, func() time.Time { return clk.Now() })
	for i := 0; i < 100; i++ {
		allowed, err := budget.AllowRetry(ctx, "org_1")
		if err != nil || !allowed {
			t.Fatalf("retry %d must be allowed: allowed=%v err=%v", i+1, allowed, err)
		}
	}
	allowed, _ := budget.AllowRetry(ctx, "org_1")
	if allowed {
		t.Fatal("101st retry must exceed the 10% storm ceiling")
	}
	clk.Advance(time.Minute + time.Second)
	allowed, _ = budget.AllowRetry(ctx, "org_1")
	if !allowed {
		t.Fatal("retry budget must refill after the window")
	}
}

func TestBreakerManualTripResetAndConfigValidation(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	cb := newLocalBreaker(clk)

	if err := cb.TripNow("dep_m", 10*time.Second); err != nil {
		t.Fatalf("TripNow: %v", err)
	}
	st := cb.PeekState("dep_m", breaker.StateActiveHealthy, nil)
	if st.State != breaker.StateCircuitOpenUnhealthy {
		t.Fatalf("manual trip must open circuit, got %+v", st)
	}
	if err := cb.ResetNow("dep_m"); err != nil {
		t.Fatalf("ResetNow: %v", err)
	}
	st = cb.PeekState("dep_m", breaker.StateActiveHealthy, nil)
	if st.State != breaker.StateActiveHealthy || !st.Eligible {
		t.Fatalf("manual reset must restore healthy, got %+v", st)
	}
	if err := cb.TripNow("", time.Second); !errors.Is(err, breaker.ErrInvalidBreakerConfig) {
		t.Fatalf("empty deployment must fail config validation, got %v", err)
	}
	if err := breaker.ValidateBreakerConfig(breaker.Config{FailureRatio: 1.5}); !errors.Is(err, breaker.ErrInvalidBreakerConfig) {
		t.Fatalf("ratio>1 must fail validation (422), got %v", err)
	}
	if err := breaker.ValidateBreakerConfig(breaker.Config{MinRetryAfter: 10 * time.Second, MaxRetryAfter: time.Second}); !errors.Is(err, breaker.ErrInvalidBreakerConfig) {
		t.Fatalf("min>max retry-after must fail validation, got %v", err)
	}
}

// C-1 regression (Code Reviewer cycle 1): two concurrent attempts on
// the SAME pod must not both win the HALF_OPEN probe. Exactly one
// wins; the loser is denied HALF_OPEN_PROBING.
func TestClusterBreakerSamePodSingleProbeConcurrent(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	store := newFakeSharedStore(func() time.Time { return clk.Now() })
	ctx := context.Background()
	pod := breaker.NewClusterCircuitBreaker(breaker.ClusterConfig{Local: newLocalBreaker(clk), Store: store, NodeID: "pod-1"})

	// Seed an expired shared OPEN trip so probe election runs.
	if err := store.Trip(ctx, "org_1", "dep_c1", breaker.SharedTrip{
		State: breaker.StateCircuitOpenUnhealthy, UntilUnixMs: clk.Now().Add(-time.Second).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	const racers = 2
	start := make(chan struct{})
	results := make(chan bool, racers)
	releases := make(chan func(), racers)
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok, _, isProbe, release := pod.AcquireAttempt(ctx, "org_1", "dep_c1", breaker.StateActiveHealthy, nil)
			results <- ok && isProbe
			if release != nil {
				releases <- release
			}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(releases)
	wins := 0
	for ok := range results {
		if ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("same-pod concurrent probe winners=%d, want exactly 1", wins)
	}
	for release := range releases {
		release()
	}

	// Sequential: holder blocks, release frees the slot again.
	ok1, _, probe1, rel1 := pod.AcquireAttempt(ctx, "org_1", "dep_c1", breaker.StateActiveHealthy, nil)
	if !ok1 || !probe1 {
		t.Fatalf("first sequential probe must win, got ok=%v probe=%v", ok1, probe1)
	}
	ok2, state2, _, _ := pod.AcquireAttempt(ctx, "org_1", "dep_c1", breaker.StateActiveHealthy, nil)
	if ok2 {
		t.Fatal("second same-pod probe must be denied while first is held")
	}
	if state2 != breaker.StateHalfOpenProbing {
		t.Fatalf("denied probe state=%s, want %s", state2, breaker.StateHalfOpenProbing)
	}
	rel1()
	ok3, _, probe3, rel3 := pod.AcquireAttempt(ctx, "org_1", "dep_c1", breaker.StateActiveHealthy, nil)
	if !ok3 || !probe3 {
		t.Fatalf("probe must win again after release, got ok=%v probe=%v", ok3, probe3)
	}
	rel3()
}
