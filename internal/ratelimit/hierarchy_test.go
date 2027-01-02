// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ratelimit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/ratelimit"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func hierarchyScope(orgID, orgUnitID, projectID, vkID string) ratelimit.LimitScope {
	return ratelimit.LimitScope{
		OrgID:        orgID,
		OrgUnitID:    orgUnitID,
		ProjectID:    projectID,
		EnvID:        "env_1",
		VirtualKeyID: vkID,
	}
}

// AC-034-03: child ceiling above parent rejected (422 monotonic).
func TestMonotonicCeilingViolation(t *testing.T) {
	t.Parallel()
	parent := ratelimit.Limits{TPMLimit: int64Ptr(100_000), RPMLimit: int64Ptr(1000)}
	child := ratelimit.Limits{TPMLimit: int64Ptr(200_000)}
	err := ratelimit.ValidateMonotonicCeiling("virtual_key", "project", child, parent)
	if !errors.Is(err, ratelimit.ErrMonotonicCeilingViolation) {
		t.Fatalf("child TPM above project must violate monotonic ceiling, got %v", err)
	}
	// Unbounded child under bounded parent also violates.
	err = ratelimit.ValidateMonotonicCeiling("virtual_key", "project", ratelimit.Limits{}, parent)
	if !errors.Is(err, ratelimit.ErrMonotonicCeilingViolation) {
		t.Fatalf("unbounded child under bounded parent must violate, got %v", err)
	}
	// Bounded child under unbounded parent is fine.
	if err := ratelimit.ValidateMonotonicCeiling("project", "org", ratelimit.Limits{TPMLimit: int64Ptr(5)}, ratelimit.Limits{}); err != nil {
		t.Fatalf("bounded child under unbounded parent must pass, got %v", err)
	}
	// Full chain validation catches the deepest violation.
	levels := []ratelimit.HierarchyLevel{
		{Name: "org", Limits: ratelimit.Limits{TPMLimit: int64Ptr(100_000)}},
		{Name: "project", Limits: ratelimit.Limits{TPMLimit: int64Ptr(50_000)}},
		{Name: "virtual_key", Limits: ratelimit.Limits{TPMLimit: int64Ptr(60_000)}},
	}
	if err := ratelimit.ValidateHierarchyMonotonic(levels); !errors.Is(err, ratelimit.ErrMonotonicCeilingViolation) {
		t.Fatalf("chain validation must catch vk>project, got %v", err)
	}
}

// AC-034-01 (mechanism): project bulkhead throttles its flood while a
// sibling project keeps full headroom.
func TestHierarchyBulkheadIsolation(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	lim := ratelimit.NewMemoryLimiter(ratelimit.Config{Now: func() time.Time { return clk.Now() }})
	ctx := context.Background()

	projALevels := []ratelimit.HierarchyLevel{
		{Name: "org", Scope: hierarchyScope("org_1", "", "shared", "org"), Limits: ratelimit.Limits{TPMLimit: int64Ptr(100_000), MaxConcurrentStreams: int64Ptr(100)}},
		{Name: "project", Scope: hierarchyScope("org_1", "", "prj_a", "project-a"), Limits: ratelimit.Limits{TPMLimit: int64Ptr(100_000), MaxConcurrentStreams: int64Ptr(20)}},
		{Name: "virtual_key", Scope: hierarchyScope("org_1", "", "prj_a", "vk_a1"), Limits: ratelimit.Limits{TPMLimit: int64Ptr(100_000), MaxConcurrentStreams: int64Ptr(20)}},
	}
	// 15 keys flood project A: saturate project streams via hierarchy leases.
	// (Each iteration uses a distinct VK scope under the same project cap.)
	for i := 0; i < 20; i++ {
		levels := append([]ratelimit.HierarchyLevel{}, projALevels...)
		levels[2].Scope = hierarchyScope("org_1", "", "prj_a", "vk_flood")
		levels[2].Limits.MaxConcurrentStreams = int64Ptr(1000)
		leases, res, err := lim.AcquireHierarchyStreams(ctx, ratelimit.HierarchyConfig{}, levels, ratelimit.PriorityMissionCritical)
		_ = res
		if err != nil {
			t.Fatalf("stream %d within project cap must admit: %v", i+1, err)
		}
		_ = leases // held open: bulkhead stays saturated
		defer ratelimit.ReleaseHierarchyStreams(leases)
	}
	// 21st stream in project A: bulkhead denial at project level.
	levelsA := append([]ratelimit.HierarchyLevel{}, projALevels...)
	levelsA[2].Scope = hierarchyScope("org_1", "", "prj_a", "vk_flood")
	levelsA[2].Limits.MaxConcurrentStreams = int64Ptr(1000)
	_, res, err := lim.AcquireHierarchyStreams(ctx, ratelimit.HierarchyConfig{}, levelsA, ratelimit.PriorityMissionCritical)
	if err == nil || res.DenialCode != "tenant_bulkhead_exceeded" || res.DenialScope != "project" {
		t.Fatalf("21st project-A stream must bulkhead-deny at project, got res=%+v err=%v", res, err)
	}
	// Project B unaffected.
	levelsB := []ratelimit.HierarchyLevel{
		{Name: "org", Scope: hierarchyScope("org_1", "", "shared", "org"), Limits: ratelimit.Limits{TPMLimit: int64Ptr(100_000), MaxConcurrentStreams: int64Ptr(100)}},
		{Name: "project", Scope: hierarchyScope("org_1", "", "prj_b", "project-b"), Limits: ratelimit.Limits{TPMLimit: int64Ptr(100_000), MaxConcurrentStreams: int64Ptr(20)}},
	}
	leasesB, _, err := lim.AcquireHierarchyStreams(ctx, ratelimit.HierarchyConfig{}, levelsB, ratelimit.PriorityInteractive)
	if err != nil {
		t.Fatalf("project B must keep headroom while A is saturated: %v", err)
	}
	ratelimit.ReleaseHierarchyStreams(leasesB)
}

// AC-034-02: BATCH_BACKFILL sheds before INTERACTIVE; MISSION_CRITICAL survives.
func TestPriorityLoadSheddingOrder(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	lim := ratelimit.NewMemoryLimiter(ratelimit.Config{Now: func() time.Time { return clk.Now() }})
	ctx := context.Background()

	scope := hierarchyScope("org_1", "", "prj_1", "vk_1")
	levels := []ratelimit.HierarchyLevel{
		{Name: "project", Scope: scope, Limits: ratelimit.Limits{MaxConcurrentStreams: int64Ptr(10)}},
	}
	// Hold 8/10 streams (80% utilization >= 70% batch threshold).
	var held []*ratelimit.StreamLease
	for i := 0; i < 8; i++ {
		leases, _, err := lim.AcquireHierarchyStreams(ctx, ratelimit.HierarchyConfig{}, levels, ratelimit.PriorityMissionCritical)
		if err != nil {
			t.Fatalf("setup stream %d: %v", i+1, err)
		}
		held = append(held, leases...)
	}
	defer ratelimit.ReleaseHierarchyStreams(held)

	// BATCH_BACKFILL sheds with Retry-After guidance.
	res, err := lim.AllowHierarchy(ctx, ratelimit.HierarchyConfig{}, levels, 10, 0, ratelimit.PriorityBatchBackfill)
	if !errors.Is(err, ratelimit.ErrPriorityLoadShed) || res.DenialCode != "priority_load_shed" || res.RetryAfterSec <= 0 {
		t.Fatalf("batch must shed at 80%% util, got res=%+v err=%v", res, err)
	}
	// INTERACTIVE still admitted at 80% (sheds at 90%).
	if _, err := lim.AllowHierarchy(ctx, ratelimit.HierarchyConfig{}, levels, 10, 0, ratelimit.PriorityInteractive); err != nil {
		t.Fatalf("interactive must survive 80%% util: %v", err)
	}
	// MISSION_CRITICAL never priority-sheds.
	if _, err := lim.AllowHierarchy(ctx, ratelimit.HierarchyConfig{}, levels, 10, 0, ratelimit.PriorityMissionCritical); err != nil {
		t.Fatalf("mission-critical must survive priority shedding: %v", err)
	}

	// Push to 90%: INTERACTIVE now sheds too.
	for i := 0; i < 1; i++ {
		leases, _, err := lim.AcquireHierarchyStreams(ctx, ratelimit.HierarchyConfig{}, levels, ratelimit.PriorityMissionCritical)
		if err != nil {
			t.Fatalf("setup stream 9: %v", err)
		}
		held = append(held, leases...)
	}
	if _, err := lim.AllowHierarchy(ctx, ratelimit.HierarchyConfig{}, levels, 10, 0, ratelimit.PriorityInteractive); !errors.Is(err, ratelimit.ErrPriorityLoadShed) {
		t.Fatalf("interactive must shed at 90%% util, got %v", err)
	}
	if _, err := lim.AllowHierarchy(ctx, ratelimit.HierarchyConfig{}, levels, 10, 0, ratelimit.PriorityMissionCritical); err != nil {
		t.Fatalf("mission-critical must still survive at 90%% util: %v", err)
	}
}

func TestByteBulkheadAcquireRelease(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	lim := ratelimit.NewMemoryLimiter(ratelimit.Config{Now: func() time.Time { return clk.Now() }})
	scope := hierarchyScope("org_1", "", "prj_1", "vk_1")

	lease, res, err := lim.AcquireBytes(scope, 600, 1000)
	if err != nil || !res.Allowed || res.RemainingBytes != 400 {
		t.Fatalf("600/1000 bytes must admit with 400 remaining, got %+v err=%v", res, err)
	}
	if _, _, err := lim.AcquireBytes(scope, 500, 1000); !errors.Is(err, ratelimit.ErrBulkheadExceeded) {
		t.Fatalf("600+500 over 1000 must bulkhead-deny, got %v", err)
	}
	lease.Release()
	lease.Release() // idempotent
	if _, res, err := lim.AcquireBytes(scope, 1000, 1000); err != nil || res.RemainingBytes != 0 {
		t.Fatalf("released bytes must be reusable, got %+v err=%v", res, err)
	}
	// Hierarchy byte peek: oversized request denies at the bounding level.
	levels := []ratelimit.HierarchyLevel{
		{Name: "project", Scope: hierarchyScope("org_1", "", "prj_2", "vk_2"), Limits: ratelimit.Limits{MaxInflightInputBytes: int64Ptr(1000)}},
	}
	if _, err := lim.AllowHierarchy(context.Background(), ratelimit.HierarchyConfig{}, levels, 0, 2000, ratelimit.PriorityMissionCritical); !errors.Is(err, ratelimit.ErrBulkheadExceeded) {
		t.Fatalf("2000 est bytes over 1000 bulkhead must deny, got %v", err)
	}
}
