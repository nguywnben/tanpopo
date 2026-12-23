// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/ratelimit"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func tp70Int64(v int64) *int64 { return &v }

func tp70Match(vkID, projectID string) snapshot.KeyMatchResult {
	return snapshot.KeyMatchResult{Key: &snapshot.VirtualKeyView{
		ID:        vkID,
		OrgID:     "org_70",
		ProjectID: projectID,
		EnvID:     "env_70",
	}}
}

func tp70Server(maxStreams int64) *Server {
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	return &Server{
		rateLimiter: ratelimit.NewMemoryLimiter(ratelimit.Config{Now: func() time.Time { return clk.Now() }}),
	}
}

func tp70Pre(maxStreams int64, priority ratelimit.Priority) *preAdmissionDecision {
	return &preAdmissionDecision{
		effPolicy: policyengine.EffectivePolicy{
			MaxConcurrentStreams: tp70Int64(maxStreams),
		},
		priority: priority,
	}
}

// AC-034-01 adoption: a second Virtual Key in the same project is
// bulkhead-denied while the first key holds the project streams.
func TestTP70HierarchyStreamBulkheadAcrossKeys(t *testing.T) {
	t.Parallel()
	s := tp70Server(2)
	ctx := context.Background()

	matchA := tp70Match("vk_a", "prj_70")
	matchB := tp70Match("vk_b", "prj_70")

	acquire := func(match snapshot.KeyMatchResult) (*admissionLease, *httptest.ResponseRecorder, bool) {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`))
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		adm, ok := s.acquireRateLimits(rec, req, "req_70", match, tp70Pre(2, ratelimit.PriorityMissionCritical), true)
		return adm, rec, ok
	}

	admA1, _, ok := acquire(matchA)
	if !ok {
		t.Fatal("first stream must admit")
	}
	admB1, _, ok := acquire(matchB)
	if !ok {
		t.Fatal("second stream (other key, same project) must admit up to cap")
	}
	admB2, recB2, ok := acquire(matchB)
	if ok {
		admB2.Release()
		t.Fatal("third stream must bulkhead-deny at the shared cap")
	}
	if !strings.Contains(recB2.Body.String(), "concurrency_limit_exceeded") {
		t.Fatalf("denial must carry concurrency_limit_exceeded, got %s", recB2.Body.String())
	}
	if recB2.Header().Get("X-Tanpopo-RateLimit-Scope") == "" {
		t.Fatal("denial must carry X-Tanpopo-RateLimit-Scope")
	}
	admA1.Release()
	admB1.Release()
	if adm, _, ok := acquire(matchB); !ok || adm == nil {
		t.Fatal("released bulkhead capacity must admit again")
	} else {
		adm.Release()
	}
}

// AC-034-02 adoption: BATCH_BACKFILL sheds at 80% stream utilization
// while MISSION_CRITICAL proceeds.
func TestTP70PrioritySheddingAtAdmission(t *testing.T) {
	t.Parallel()
	s := tp70Server(10)
	ctx := context.Background()
	match := tp70Match("vk_a", "prj_70")
	pre := tp70Pre(10, ratelimit.PriorityMissionCritical)

	levels := hierarchyLevelsForRequest(match, pre)
	projectScope := levels[1].Scope
	var held []*ratelimit.StreamLease
	for i := 0; i < 8; i++ {
		lease, _, err := s.rateLimiter.AcquireStreamSlot(ctx, projectScope, 10)
		if err != nil {
			t.Fatalf("setup hold %d: %v", i+1, err)
		}
		held = append(held, lease)
	}
	defer func() {
		for _, l := range held {
			l.Release()
		}
	}()

	// BATCH_BACKFILL sheds with 503 priority_load_shed.
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	batchPre := tp70Pre(10, ratelimit.PriorityBatchBackfill)
	if _, ok := s.acquireRateLimits(rec, req, "req_batch", match, batchPre, false); ok {
		t.Fatal("batch request must shed at 80% utilization")
	}
	if !strings.Contains(rec.Body.String(), "priority_load_shed") {
		t.Fatalf("batch denial must be priority_load_shed, got %s", rec.Body.String())
	}

	// MISSION_CRITICAL is admitted.
	req2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`)).WithContext(ctx)
	rec2 := httptest.NewRecorder()
	adm, ok := s.acquireRateLimits(rec2, req2, "req_mc", match, pre, false)
	if !ok {
		t.Fatalf("mission-critical must survive shedding, got %s", rec2.Body.String())
	}
	adm.Release()
}

// AC-036-02/03 adoption (pre-stream half): with the server draining,
// pump errors classify as server_draining_abort and never penalize SM-04.
func TestTP70DrainingAbortClassification(t *testing.T) {
	t.Parallel()
	s := &Server{}
	s.closed.Store(true)
	rec := httptest.NewRecorder()
	ctx := context.Background()
	res := s.classifyPreStreamPumpAttemptError(rec, ctx, ctx, "req_drain", errors.New("stream closed"))
	if res.Outcome != breaker.OutcomeClientCanceled {
		t.Fatalf("drain abort must not penalize SM-04, got outcome %v", res.Outcome)
	}
	if res.Retryable {
		t.Fatal("drain abort must not retry onto another deployment")
	}
	if res.FlushFinal == nil {
		t.Fatal("drain abort must flush a terminal error")
	}
	res.FlushFinal()
	if !strings.Contains(rec.Body.String(), "server_draining_abort") {
		t.Fatalf("drain abort body must carry server_draining_abort, got %s", rec.Body.String())
	}
	if rec.Code != 503 {
		t.Fatalf("drain abort status=%d, want 503", rec.Code)
	}
}

// AC-035-01 adoption: the hedged race commits only the winner's bytes
// (headers + body) to the client writer; loser chunks are discarded.
func TestTP70HedgedRaceWinnerOnlyBytes(t *testing.T) {
	t.Parallel()
	s := &Server{breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }})}

	mkCand := func(id string, hedging *snapshot.HedgingRoutingConfig) *resolver.RankedTarget {
		return &resolver.RankedTarget{
			Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
				ID: id, OrgID: "org_70", State: breaker.StateActiveHealthy, UpstreamModelName: "m",
			}},
			Hedging: hedging,
		}
	}
	policy := &snapshot.HedgingRoutingConfig{Enabled: true, HedgeAfterMs: 10, MaxHedgeRatePct: 100}
	candidates := []*resolver.RankedTarget{mkCand("dep_p", policy), mkCand("dep_h", nil)}

	attemptFn := func(ctx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		w, ok := legWriterFromContext(ctx)
		if !ok {
			t.Error("leg writer missing from hop context")
			return failover.AttemptResult{Succeeded: false, Outcome: breaker.OutcomeCallerError}
		}
		tag := "P"
		if cand.Target.Deployment.ID == "dep_h" {
			tag = "H"
		} else {
			// Primary stalls pre-first-token; hedge must win.
			select {
			case <-ctx.Done():
				return failover.AttemptResult{Succeeded: false, Outcome: breaker.OutcomeClientCanceled, StreamStarted: true}
			case <-time.After(120 * time.Millisecond):
			}
		}
		w.Header().Set("X-Leg", tag)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(tag + "-tok1"))
		_, _ = w.Write([]byte(tag + "-tok2"))
		return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: 200}
	}

	streamCtx := context.WithValue(context.Background(), hedgeBudgetContextKey{}, hedgeBudgetContext{
		primaryHold: 2000, hedgeHold: 2000,
		covers: func(a, b int64) bool { return a+b <= 10_000 },
	})
	if !s.hedgeEligible(streamCtx, candidates) {
		t.Fatal("hedge must be eligible with policy + budget context")
	}

	rec := httptest.NewRecorder()
	execRes := s.executeHedgedPreStreamFailover(rec, context.Background(), streamCtx, "req_hedge", "m", candidates, attemptFn, ingressRequestContext{})
	body := rec.Body.String()
	if !strings.Contains(body, "H-tok1") || !strings.Contains(body, "H-tok2") {
		t.Fatalf("winner (hedge) bytes must reach the client, got %q", body)
	}
	if strings.Contains(body, "P-tok") {
		t.Fatalf("loser bytes must never reach the client, got %q", body)
	}
	if rec.Header().Get("X-Leg") != "H" {
		t.Fatalf("winner headers must commit, got X-Leg=%q", rec.Header().Get("X-Leg"))
	}
	if execRes.Winner == nil || execRes.Winner.Target.Deployment.ID != "dep_h" {
		t.Fatalf("winner must be the hedge candidate, got %+v", execRes.Winner)
	}
}

// AC-035-03 adoption: mutating requests never dispatch the hedge leg.
func TestTP70HedgedMutatingSkipsHedge(t *testing.T) {
	t.Parallel()
	s := &Server{breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }})}
	policy := &snapshot.HedgingRoutingConfig{Enabled: true, HedgeAfterMs: 0, MaxHedgeRatePct: 100}
	mkCand := func(id string) *resolver.RankedTarget {
		return &resolver.RankedTarget{Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
			ID: id, OrgID: "org_70", State: breaker.StateActiveHealthy, UpstreamModelName: "m",
		}}}
	}
	candidates := []*resolver.RankedTarget{mkCand("dep_p"), mkCand("dep_h")}
	candidates[0].Hedging = policy

	hedgeRan := false
	attemptFn := func(ctx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		w, _ := legWriterFromContext(ctx)
		if cand.Target.Deployment.ID == "dep_h" {
			hedgeRan = true
		}
		if w != nil {
			_, _ = w.Write([]byte("tok"))
		}
		return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: 200}
	}
	streamCtx := context.WithValue(context.Background(), hedgeBudgetContextKey{}, hedgeBudgetContext{
		primaryHold: 1, hedgeHold: 1, covers: func(a, b int64) bool { return true },
	})
	rec := httptest.NewRecorder()
	execRes := s.executeHedgedPreStreamFailover(rec, context.Background(), streamCtx, "req_mut", "m", candidates, attemptFn, ingressRequestContext{Mutating: true})
	if hedgeRan {
		t.Fatal("mutating request must dispatch zero hedge legs")
	}
	if execRes.Winner == nil || execRes.Winner.Target.Deployment.ID != "dep_p" {
		t.Fatalf("primary must win mutating requests, got %+v", execRes.Winner)
	}
}
