// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm

import (
	"context"
	"testing"
)

// SA Low: tenant bookkeeping must prune when a tenant drains to
// empty queue + zero inflight, so org churn cannot grow maps forever.
func TestDRRPrunesIdleTenants(t *testing.T) {
	s := NewDRRScheduler(DRRConfig{})
	ctx := context.Background()
	for _, org := range []string{"org-a", "org-b", "org-c"} {
		rel, err := s.Acquire(ctx, org)
		if err != nil {
			t.Fatalf("Acquire(%s): %v", org, err)
		}
		rel(0)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.order) != 0 || len(s.queues) != 0 || len(s.deficit) != 0 || len(s.inflight) != 0 {
		t.Fatalf("idle tenants not pruned: order=%v queues=%v deficit=%v inflight=%v", s.order, s.queues, s.deficit, s.inflight)
	}
}
