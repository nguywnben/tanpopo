// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TP-IMP-0092 ruling item 6a: the composed Data Plane handler used by
// the playground bridge must route exact /mcp to the MCP Governance
// Hub (the ingress mux has no /mcp route) and everything else to the
// ingress server.
func TestTPIMP0092DataPlaneHandlerForRoleComposesMcp(t *testing.T) {
	var ingressHit, hubHit bool
	ingress := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ingressHit = true
		w.WriteHeader(http.StatusTeapot)
	})
	hub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hubHit = true
		w.WriteHeader(http.StatusUnauthorized)
	})

	composed := dataPlaneHandlerForRole("all", ingress, hub)
	if composed == nil {
		t.Fatal("composed handler is nil for role=all")
	}
	rec := httptest.NewRecorder()
	composed.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if !hubHit || ingressHit || rec.Code != http.StatusUnauthorized {
		t.Fatalf("/mcp must reach hub auth first: hub=%v ingress=%v code=%d", hubHit, ingressHit, rec.Code)
	}

	hubHit, ingressHit = false, false
	rec = httptest.NewRecorder()
	composed.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	if !ingressHit || hubHit || rec.Code != http.StatusTeapot {
		t.Fatalf("non-/mcp must reach ingress: ingress=%v hub=%v code=%d", ingressHit, hubHit, rec.Code)
	}

	if got := dataPlaneHandlerForRole("control-plane", ingress, hub); got != nil {
		t.Fatal("control-plane role must yield nil (fail-closed bridge)")
	}
	if got := dataPlaneHandlerForRole("all", nil, hub); got != nil {
		t.Fatal("nil data server must yield nil (fail-closed bridge)")
	}
}
