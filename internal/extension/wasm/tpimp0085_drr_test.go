// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
)

func waitForWaiting(t *testing.T, s *wasm.DRRScheduler, org string, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.Waiting(org) == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("Waiting(%q) never reached %d (last=%d)", org, want, s.Waiting(org))
}

type drrGrant struct {
	release func(time.Duration)
	err     error
}

func acquireAsync(s *wasm.DRRScheduler, ctx context.Context, org string) chan drrGrant {
	ch := make(chan drrGrant, 1)
	go func() {
		rel, err := s.Acquire(ctx, org)
		ch <- drrGrant{release: rel, err: err}
	}()
	return ch
}

func recvGrant(t *testing.T, ch chan drrGrant, what string) drrGrant {
	t.Helper()
	select {
	case g := <-ch:
		if g.err != nil {
			t.Fatalf("%s: Acquire error: %v", what, g.err)
		}
		return g
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: Acquire never granted", what)
		return drrGrant{}
	}
}

// Fairness (DOM-17 §2.1): while tenant A's head job occupies its quantum,
// tenant B's first job is granted in the same round — B never waits
// behind A's whole backlog.
func TestTP0085DRRFairnessAcrossTenants(t *testing.T) {
	t.Parallel()
	s := wasm.NewDRRScheduler(wasm.DRRConfig{})
	ctx := context.Background()

	// A1 granted immediately and held by the test.
	relA1, err := s.Acquire(ctx, "org-a")
	if err != nil {
		t.Fatalf("A1 Acquire: %v", err)
	}
	// Serialize enqueue order (goroutine launch order is not queue order).
	a2 := acquireAsync(s, ctx, "org-a")
	waitForWaiting(t, s, "org-a", 1)
	a3 := acquireAsync(s, ctx, "org-a")
	waitForWaiting(t, s, "org-a", 2)

	// B1 must be granted without releasing A1 or draining A's queue.
	b1 := acquireAsync(s, ctx, "org-b")
	gB1 := recvGrant(t, b1, "B1")
	gB1.release(0)

	// Release A1 with a heavy charge; queued A jobs must still progress.
	relA1(100 * time.Millisecond)
	gA2 := recvGrant(t, a2, "A2")
	gA2.release(0)
	gA3 := recvGrant(t, a3, "A3")
	gA3.release(0)
}

// Saturation: per-org waiting beyond maxWaitingPerOrg sheds load with
// the canonical 429 extension_sandbox_queue_saturated contract.
func TestTP0085DRRSaturationShedsLoad(t *testing.T) {
	t.Parallel()
	s := wasm.NewDRRScheduler(wasm.DRRConfig{MaxWaitingPerOrg: 2})
	ctx := context.Background()

	rel1, err := s.Acquire(ctx, "org-a")
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	defer rel1(0)
	_ = acquireAsync(s, ctx, "org-a")
	_ = acquireAsync(s, ctx, "org-a")
	waitForWaiting(t, s, "org-a", 2)

	_, err = s.Acquire(ctx, "org-a")
	if !errors.Is(err, wasm.ErrDRRQueueSaturated) {
		t.Fatalf("expected ErrDRRQueueSaturated, got %v", err)
	}
	var satErr *wasm.QueueSaturatedError
	if !errors.As(err, &satErr) {
		t.Fatalf("expected *QueueSaturatedError, got %T", err)
	}
	if satErr.HTTPStatus() != http.StatusTooManyRequests || satErr.CanonicalCode() != "extension_sandbox_queue_saturated" {
		t.Fatalf("saturation contract = %d/%q, want 429/extension_sandbox_queue_saturated", satErr.HTTPStatus(), satErr.CanonicalCode())
	}
	if satErr.RetryAfter() != time.Second {
		t.Fatalf("RetryAfter = %v, want 1s", satErr.RetryAfter())
	}
	// Other tenants are unaffected by org-a saturation.
	relB, err := s.Acquire(ctx, "org-b")
	if err != nil {
		t.Fatalf("org-b Acquire must not saturate: %v", err)
	}
	relB(0)
}

func TestTP0085DRRContextCancelDequeues(t *testing.T) {
	t.Parallel()
	s := wasm.NewDRRScheduler(wasm.DRRConfig{})
	ctx := context.Background()
	rel1, err := s.Acquire(ctx, "org-a")
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	defer rel1(0)

	cctx, cancel := context.WithCancel(ctx)
	ch := acquireAsync(s, cctx, "org-a")
	waitForWaiting(t, s, "org-a", 1)
	cancel()
	select {
	case g := <-ch:
		if !errors.Is(g.err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", g.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled Acquire never returned")
	}
	waitForWaiting(t, s, "org-a", 0)
}

// buildSlowPollWASM: slice guest that stores a 300ms clock timeout into
// subscription[0] (offset 24) and waits in poll_oneoff, holding its slot.
func buildSlowPollWASM() []byte {
	var body []byte
	body = append(body, iconst(24)...)          // addr = subscription clock.timeout field
	body = append(body, lconst(300_000_000)...) // timeout ns (300ms)
	body = append(body, 0x37, 0x03, 0x00)       // i64.store align=8 offset=0
	body = append(body, iconst(0)...)           // in=0
	body = append(body, iconst(64)...)          // out=64
	body = append(body, iconst(1)...)           // nsubs=1
	body = append(body, iconst(256)...)         // nevents=256
	body = append(body, callIdx(0)...)          // poll_oneoff
	body = append(body, 0x1a)                   // drop errno
	body = append(body, packedRet(256, 4)...)   // return nevents bytes
	return buildCallProbeWASM("wasi_snapshot_preview1", "poll_oneoff", sig4I32, body)
}

func TestTP0085DRRPoolIntegrationSaturation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sched := wasm.NewDRRScheduler(wasm.DRRConfig{MaxWaitingPerOrg: 1})
	rt, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{
		WasmBytes:      buildSlowPollWASM(),
		PoolSize:       1,
		AllowedHosts:   []string{"api.example.com"},
		ABIVersion:     "1.1",
		ABIMode:        wasm.ABIModeSliceTransform,
		CallTimeout:    3 * time.Second,
		SliceTransform: &wasm.SliceTransformConfig{Method: http.MethodPost, TargetURL: "https://api.example.com/v1/chat"},
		DRR:            sched,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close(ctx) }()

	scopeCtx := wasm.WithEgressScope(ctx, wasm.EgressScope{OrgID: "org-a", RequestID: "drr"})
	call := func(id string) chan error {
		ch := make(chan error, 1)
		go func() {
			_, err := rt.TransformRawSlice(scopeCtx, id, []byte("x"))
			ch <- err
		}()
		return ch
	}
	c1 := call("drr-1")
	// Wait until call1 holds the only slot and call2 queues behind DRR.
	c2 := call("drr-2")
	waitForWaiting(t, sched, "org-a", 1)

	// Third waiter exceeds maxWaitingPerOrg=1 -> 429 saturation, fail fast.
	_, err = rt.TransformRawSlice(scopeCtx, "drr-3", []byte("x"))
	if !errors.Is(err, wasm.ErrDRRQueueSaturated) {
		t.Fatalf("expected ErrDRRQueueSaturated from pool, got %v", err)
	}
	if err1 := <-c1; err1 != nil {
		t.Fatalf("first call must succeed: %v", err1)
	}
	if err2 := <-c2; err2 != nil {
		t.Fatalf("queued call must succeed after release: %v", err2)
	}
	_ = port.ErrInvalidSpec // keep port import anchored for future assertions
}

// Quantum throttle (CR R1): one visit credits one quantum, which buys
// exactly one grant (debit at grant, refunded net of elapsed at
// release). Tenant A's backlog drains one job per release cycle while
// tenant B is served in the first round behind A's queue.
func TestTP0085DRRQuantumCapsGrantsPerVisit(t *testing.T) {
	t.Parallel()
	s := wasm.NewDRRScheduler(wasm.DRRConfig{})
	ctx := context.Background()

	countGranted := func(chans []chan drrGrant) []drrGrant {
		var held []drrGrant
		for {
			progressed := false
			for _, ch := range chans {
				select {
				case g := <-ch:
					if g.err != nil {
						t.Fatalf("A Acquire error: %v", g.err)
					}
					held = append(held, g)
					progressed = true
				default:
				}
			}
			if !progressed {
				return held
			}
		}
	}

	// Seed round 1 with org-a visited, then idle-reset its deficit.
	relA1, err := s.Acquire(ctx, "org-a")
	if err != nil {
		t.Fatalf("seed Acquire: %v", err)
	}
	relA1(0)

	aChans := make([]chan drrGrant, 0, 5)
	for i := 0; i < 5; i++ {
		aChans = append(aChans, acquireAsync(s, ctx, "org-a"))
	}
	// Idle system grants the head job immediately; the rest queue.
	waitForWaiting(t, s, "org-a", 4)
	held := countGranted(aChans)
	if len(held) != 1 {
		t.Fatalf("expected exactly 1 A grant before B arrives, got %d", len(held))
	}

	// B is served in round 1 despite A's deep backlog, without
	// releasing A's held job.
	b1 := acquireAsync(s, ctx, "org-b")
	gB1 := recvGrant(t, b1, "B1")
	gB1.release(0)
	time.Sleep(50 * time.Millisecond)
	// One completion event starts at most one new round, which buys
	// at most one quantum of grants for A (deficit was spent by the
	// held job's grant debit). The pre-fix scheduler flooded all 4.
	extra := countGranted(aChans)
	if len(extra) > 1 {
		t.Fatalf("B release flooded A grants: %d extra granted, want <=1", len(extra))
	}
	held = append(held, extra...)

	// Drain: each release admits a bounded trickle (<=2 grants: one
	// refunded quantum + one round quantum), never the whole backlog.
	total := len(held)
	for total < 5 {
		g := held[0]
		held = held[1:]
		g.release(0)
		deadline := time.Now().Add(3 * time.Second)
		var cycle []drrGrant
		for len(cycle) == 0 {
			cycle = append(cycle, countGranted(aChans)...)
			if len(cycle) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("A drain stalled: release admitted no grant")
			}
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		cycle = append(cycle, countGranted(aChans)...)
		if len(cycle) > 2 {
			t.Fatalf("release admitted %d A grants, want <=2 (bounded trickle)", len(cycle))
		}
		held = append(held, cycle...)
		total += len(cycle)
	}
	held[0].release(0)
}
