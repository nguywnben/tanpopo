// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0062 / FEAT-014 LC-01: drain/disable/enable/retire transitions,
// 409-guarded delete with dependent IDs (AC-014-03), and tombstone
// non-resurrection for terminal states (BRULE-053).
func TestTPIMP0062LifecycleTransitions(t *testing.T) {
	// Pure SM-02/LC-01 transition table (register-faithful edges).
	valid := [][2]string{
		{catalog.ConnStateActive, catalog.ConnStateDraining},
		{catalog.ConnStateDegraded, catalog.ConnStateDraining},
		{catalog.ConnStateDraining, catalog.ConnStateDisabled},
		{catalog.ConnStateDisabled, catalog.ConnStateRetired},
		{catalog.ConnStateDisabled, catalog.ConnStateDraft},
	}
	for _, tc := range valid {
		if !catalog.IsValidSM02Transition(tc[0], tc[1]) {
			t.Fatalf("expected %s -> %s valid", tc[0], tc[1])
		}
	}
	invalid := [][2]string{
		{catalog.ConnStateActive, catalog.ConnStateRetired},
		{catalog.ConnStateRetired, catalog.ConnStateActive},
		{catalog.ConnStateDraft, catalog.ConnStateDraining},
		{catalog.ConnStateDeleted, catalog.ConnStateActive},
	}
	for _, tc := range invalid {
		if catalog.IsValidSM02Transition(tc[0], tc[1]) {
			t.Fatalf("expected %s -> %s invalid", tc[0], tc[1])
		}
	}
}

func TestTPIMP0062LifecycleRepositoryFlow(t *testing.T) {
	h := newTestHarness(t)
	orgID, depID := seedTPIMP0062Deployment(t, h)
	ctx := context.Background()

	dep, err := h.repo.GetModelDeployment(ctx, orgID, depID)
	if err != nil {
		t.Fatalf("GetModelDeployment: %v", err)
	}
	connID := dep.ConnectionID

	// Seed ACTIVE directly (probe activation is covered by 0061 tests);
	// lifecycle transitions then run through the real catalog paths.
	if _, err := h.store.RawDB().ExecContext(ctx, `UPDATE provider_connections SET state = 'ACTIVE', version = 5 WHERE org_id = ? AND id = ?`, orgID, connID); err != nil {
		t.Fatalf("seed ACTIVE: %v", err)
	}

	dependents, err := h.repo.ListConnectionDependents(ctx, orgID, connID)
	if err != nil {
		t.Fatalf("ListConnectionDependents: %v", err)
	}
	if len(dependents.DeploymentIDs) != 1 || dependents.DeploymentIDs[0] != depID {
		t.Fatalf("dependents = %+v, want the seeded deployment", dependents)
	}

	// AC-014-03: DELETE with a bound deployment -> resource_in_use.
	if err := h.repo.DeleteProviderConnection(ctx, orgID, connID, 5); !errors.Is(err, port.ErrResourceInUse) {
		t.Fatalf("delete with dependents: err=%v, want ErrResourceInUse", err)
	}

	// Drain ACTIVE -> DRAINING (resolver excludes DRAINING from new work).
	drained, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionDrain, ExpectedVersion: 5,
	})
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if drained.State != catalog.ConnStateDraining || drained.Version != 6 {
		t.Fatalf("drained = %+v", drained)
	}

	// Stale version conflicts.
	if _, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionDisable, ExpectedVersion: 5,
	}); !errors.Is(err, port.ErrVersionConflict) {
		t.Fatalf("stale disable: err=%v, want version conflict", err)
	}

	disabled, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionDisable, ExpectedVersion: 6,
	})
	if err != nil || disabled.State != catalog.ConnStateDisabled {
		t.Fatalf("disable: %+v err=%v", disabled, err)
	}

	// Enable returns to DRAFT (must re-probe to ACTIVE).
	enabled, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionEnable, ExpectedVersion: 7,
	})
	if err != nil || enabled.State != catalog.ConnStateDraft {
		t.Fatalf("enable: %+v err=%v", enabled, err)
	}

	// Re-seed ACTIVE v9, drain+disable+retire; retire is blocked only by
	// route targets (none here), then terminal tombstone rules apply.
	if _, err := h.store.RawDB().ExecContext(ctx, `UPDATE provider_connections SET state = 'ACTIVE', version = 9 WHERE org_id = ? AND id = ?`, orgID, connID); err != nil {
		t.Fatalf("reseed ACTIVE: %v", err)
	}
	if _, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionDisable, ExpectedVersion: 9,
	}); err != nil {
		t.Fatalf("disable from ACTIVE: %v", err)
	}
	retired, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionRetire, ExpectedVersion: 10,
	})
	if err != nil || retired.State != catalog.ConnStateRetired {
		t.Fatalf("retire: %+v err=%v", retired, err)
	}
	if _, err := h.repo.TransitionConnectionLifecycle(ctx, catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: catalog.LifecycleActionEnable, ExpectedVersion: 11,
	}); !errors.Is(err, catalog.ErrTombstonedResource) {
		t.Fatalf("enable retired: err=%v, want ErrTombstonedResource", err)
	}
	name := "should not stick"
	if _, err := h.repo.UpdateProviderConnection(ctx, catalog.UpdateProviderConnectionParams{
		OrgID: orgID, ConnectionID: connID, ExpectedVersion: 11, Name: &name,
	}); !errors.Is(err, catalog.ErrTombstonedResource) {
		t.Fatalf("update retired: err=%v, want ErrTombstonedResource", err)
	}
}
