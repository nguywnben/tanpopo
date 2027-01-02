// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package valkey

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
)

// Nil-client store must error so ClusterCircuitBreaker degrades to RAM.
func TestBreakerStoreNilClientDegrades(t *testing.T) {
	t.Parallel()
	store := NewBreakerStore(nil)
	ctx := context.Background()
	if _, _, err := store.GetTrip(ctx, "org_1", "dep_a"); err == nil {
		t.Fatal("nil client GetTrip must error for RAM fallback")
	}
	if err := store.Trip(ctx, "org_1", "dep_a", breaker.SharedTrip{State: breaker.StateCircuitOpenUnhealthy, UntilUnixMs: 1}); err == nil {
		t.Fatal("nil client Trip must error")
	}
	if _, _, err := store.AcquireProbe(ctx, "org_1", "dep_a", "pod-1", time.Second); err == nil {
		t.Fatal("nil client AcquireProbe must error")
	}
}

func TestBreakerKeyHashTag(t *testing.T) {
	t.Parallel()
	key, err := breakerKey("org_1", "dep_a")
	if err != nil {
		t.Fatalf("breakerKey: %v", err)
	}
	if key != "tp:v1:{org_1}:breaker:dep:dep_a" {
		t.Fatalf("unexpected breaker key %q", key)
	}
	if err := AssertSameHashTag(key); err != nil {
		t.Fatalf("breaker key must carry the org hash tag: %v", err)
	}
	if _, err := breakerKey("org{bad}", "dep_a"); err == nil {
		t.Fatal("invalid org must be rejected")
	}
	// Retry budget shares the same org slot discipline.
	budget := NewRetryBudget(nil, 100, time.Minute, 4)
	ctx := context.Background()
	for i := 0; i < 25; i++ {
		ok, err := budget.AllowRetry(ctx, "org_1")
		if err != nil || !ok {
			t.Fatalf("fallback retry %d must admit: ok=%v err=%v", i+1, ok, err)
		}
	}
	ok, _ := budget.AllowRetry(ctx, "org_1")
	if ok {
		t.Fatal("fallback share (100/4=25) must cap retries during Valkey outage")
	}
	if _, err := budget.AllowRetry(ctx, "org{bad}"); err == nil {
		t.Fatal("invalid org must be rejected by retry budget keying")
	}
}

func TestBreakerLuaScriptsWellFormed(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"trip":         luaBreakerTripScript,
		"get":          luaBreakerGetScript,
		"acquireProbe": luaBreakerAcquireProbeScript,
		"releaseProbe": luaBreakerReleaseProbeScript,
		"retryBudget":  luaRetryBudgetScript,
	} {
		if strings.TrimSpace(script) == "" {
			t.Fatalf("%s script must be non-empty", name)
		}
		if !strings.Contains(script, "KEYS[1]") {
			t.Fatalf("%s script must use KEYS[1]", name)
		}
	}
	if !strings.Contains(luaBreakerAcquireProbeScript, "HINCRBY") {
		t.Fatal("probe acquisition must be atomic via HINCRBY seq")
	}
	if !strings.Contains(luaRetryBudgetScript, "INCR") {
		t.Fatal("retry budget must use atomic INCR")
	}
}
