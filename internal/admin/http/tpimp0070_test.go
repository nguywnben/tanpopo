// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
)

type fakeReliabilityBreaker struct {
	status       breaker.DeploymentStatus
	tripCalls    int
	resetCalls   int
	lastCooldown time.Duration
	lastTripDep  string
	lastResetDep string
}

func (f *fakeReliabilityBreaker) Status(_ context.Context, _, _, _ string, _ *int64) breaker.DeploymentStatus {
	return f.status
}

func (f *fakeReliabilityBreaker) TripNow(_ context.Context, _, depID string, cooldown time.Duration) error {
	f.tripCalls++
	f.lastTripDep = depID
	f.lastCooldown = cooldown
	f.status = breaker.DeploymentStatus{State: breaker.StateCircuitOpenUnhealthy, Eligible: false}
	return nil
}

func (f *fakeReliabilityBreaker) ResetNow(_ context.Context, _, depID string) error {
	f.resetCalls++
	f.lastResetDep = depID
	f.status = breaker.DeploymentStatus{State: breaker.StateActiveHealthy, Eligible: true}
	return nil
}

// TP-IMP-0070 (FEAT-032): breaker-trip/reset/status endpoints enforce
// auth + org scope, parse colon actions, and fail closed (422 on bad
// config, 404 on unknown action, 503 when unwired).
func TestTPIMP0070BreakerEndpoints(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP70 Breaker Org", "tp70-proj")
	dep := tp68SeedActiveDeployment(t, h, boot, ownerCookie, tp64Upstream(t, "tp70-up").URL)

	fake := &fakeReliabilityBreaker{status: breaker.DeploymentStatus{State: breaker.StateActiveHealthy, Eligible: true}}
	h.srv.breaker = fake

	// Status read.
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/deployments/"+dep.ID+"/breaker-status", ownerCookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("breaker-status code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"state":"ACTIVE_HEALTHY"`) {
		t.Fatalf("breaker-status body=%s", rec.Body.String())
	}

	// Trip with explicit cooldown.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments/"+dep.ID+":breaker-trip", ownerCookie, boot.CSRFToken, "", map[string]any{"cooldown_ms": 5000})
	if rec.Code != http.StatusOK {
		t.Fatalf("breaker-trip code=%d body=%s", rec.Code, rec.Body.String())
	}
	if fake.tripCalls != 1 || fake.lastTripDep != dep.ID || fake.lastCooldown != 5*time.Second {
		t.Fatalf("trip wiring wrong: calls=%d dep=%q cooldown=%v", fake.tripCalls, fake.lastTripDep, fake.lastCooldown)
	}
	if !strings.Contains(rec.Body.String(), breaker.StateCircuitOpenUnhealthy) {
		t.Fatalf("trip response must report OPEN state, got %s", rec.Body.String())
	}

	// Negative cooldown fails closed 422 invalid_breaker_config.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments/"+dep.ID+":breaker-trip", ownerCookie, boot.CSRFToken, "", map[string]any{"cooldown_ms": -1})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_breaker_config") {
		t.Fatalf("negative cooldown code=%d body=%s", rec.Code, rec.Body.String())
	}
	if fake.tripCalls != 1 {
		t.Fatal("invalid trip must not reach the breaker")
	}

	// Reset.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments/"+dep.ID+":breaker-reset", ownerCookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("breaker-reset code=%d body=%s", rec.Code, rec.Body.String())
	}
	if fake.resetCalls != 1 || fake.lastResetDep != dep.ID {
		t.Fatalf("reset wiring wrong: calls=%d dep=%q", fake.resetCalls, fake.lastResetDep)
	}

	// Unknown colon action 404s without touching the breaker.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments/"+dep.ID+":bogus", ownerCookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown action code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Unwired breaker fails closed 503.
	h.srv.breaker = nil
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/deployments/"+dep.ID+"/breaker-status", ownerCookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "breaker_unavailable") {
		t.Fatalf("unwired breaker code=%d body=%s", rec.Code, rec.Body.String())
	}
}
