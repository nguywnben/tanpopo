// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TP-IMP-0092 (FEAT-124/PG-006): server-side End Session revocation for
// ephemeral Playground keys, plus the multi-dialect key widening.

func tpimp0092CreatePlaygroundSession(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie) playgroundSessionResponse {
	t.Helper()
	created := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/playground/sessions", cookie, boot.CSRFToken, "", map[string]any{
		"project_id": boot.ProjectID, "env_id": boot.EnvID, "ttl_seconds": 300, "max_budget_micros": 125000,
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create playground session status=%d body=%s", created.Code, created.Body.String())
	}
	var result playgroundSessionResponse
	mustDecodeJSON(t, created.Body.Bytes(), &result)
	return result
}

func TestTPIMP0092PlaygroundSessionRevokeLifecycle(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	h.fk.Set(time.Date(2026, time.November, 30, 23, 58, 0, 0, time.UTC))
	boot, cookie := h.bootstrapOwner(t, "Revoke Org", "playground-project")
	session := tpimp0092CreatePlaygroundSession(t, h, boot, cookie)

	// Multi-dialect widening persisted on the ephemeral key (FEAT-124).
	var planes, routesJSON string
	if err := h.st.RawDB().QueryRow(`SELECT allowed_planes, allowed_routes_json FROM virtual_keys WHERE org_id=? AND id=?`, boot.OrgID, session.SessionID).Scan(&planes, &routesJSON); err != nil {
		t.Fatal(err)
	}
	if planes != "PROVIDER,MCP" {
		t.Fatalf("allowed_planes=%q want PROVIDER,MCP", planes)
	}
	for _, want := range []string{"/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/rerank", "/native/*", "/mcp"} {
		if !strings.Contains(routesJSON, want) {
			t.Fatalf("allowed_routes_json %q missing %q", routesJSON, want)
		}
	}

	revokePath := "/admin/v1/playground/sessions/" + session.SessionID + "/revoke"
	// Missing CSRF fails closed.
	if got := h.doAuthedCookie(t, http.MethodPost, revokePath, cookie, "", "", map[string]any{}); got.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d body=%s", got.Code, got.Body.String())
	}
	revoked := h.doAuthedCookie(t, http.MethodPost, revokePath, cookie, boot.CSRFToken, "", map[string]any{})
	if revoked.Code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", revoked.Code, revoked.Body.String())
	}
	var result playgroundSessionRevokeResponse
	mustDecodeJSON(t, revoked.Body.Bytes(), &result)
	if result.SessionID != session.SessionID || result.State != "REVOKED" {
		t.Fatalf("unexpected revoke response: %+v", result)
	}
	var state string
	var revokedAt sql.NullInt64
	if err := h.st.RawDB().QueryRow(`SELECT state, revoked_at_ms FROM virtual_keys WHERE org_id=? AND id=?`, boot.OrgID, session.SessionID).Scan(&state, &revokedAt); err != nil {
		t.Fatal(err)
	}
	if state != "REVOKED" || !revokedAt.Valid {
		t.Fatalf("persisted state=%q revoked_at=%+v want REVOKED with timestamp", state, revokedAt)
	}
	// Idempotent: pagehide retries after End Session still succeed.
	again := h.doAuthedCookie(t, http.MethodPost, revokePath, cookie, boot.CSRFToken, "", map[string]any{})
	if again.Code != http.StatusOK {
		t.Fatalf("idempotent re-revoke status=%d body=%s", again.Code, again.Body.String())
	}
}

func TestTPIMP0092PlaygroundRevokeRejectsUnknownAndNonEphemeral(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	h.fk.Set(time.Date(2026, time.November, 30, 23, 58, 0, 0, time.UTC))
	boot, cookie := h.bootstrapOwner(t, "Revoke Bounds Org", "playground-project")

	unknown := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/playground/sessions/vk_missing/revoke", cookie, boot.CSRFToken, "", map[string]any{})
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown session status=%d body=%s", unknown.Code, unknown.Body.String())
	}

	// A regular (non-ephemeral) Virtual Key is not a playground session:
	// the generic revoke route owns it, this endpoint 404s.
	created := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/virtual-keys", cookie, boot.CSRFToken, "", map[string]any{
		"name": "regular", "project_id": boot.ProjectID, "env_id": boot.EnvID, "allowed_planes": []string{"PROVIDER"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create regular vkey status=%d body=%s", created.Code, created.Body.String())
	}
	var regular struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, created.Body.Bytes(), &regular)
	if regular.ID == "" {
		t.Fatalf("regular vkey response missing id: %s", created.Body.String())
	}
	wrongKind := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/playground/sessions/"+regular.ID+"/revoke", cookie, boot.CSRFToken, "", map[string]any{})
	if wrongKind.Code != http.StatusNotFound {
		t.Fatalf("non-ephemeral revoke status=%d body=%s", wrongKind.Code, wrongKind.Body.String())
	}
}

func TestTPIMP0092PlaygroundDispatchAllowsV1betaAndMcpTargets(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	h.fk.Set(time.Date(2026, time.November, 30, 23, 58, 0, 0, time.UTC))
	boot, cookie := h.bootstrapOwner(t, "Dispatch Org", "playground-project")
	session := tpimp0092CreatePlaygroundSession(t, h, boot, cookie)
	var forwarded []string
	h.srv.dataPlaneHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = append(forwarded, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	dispatch := func(target string) *httptest.ResponseRecorder {
		return h.doRaw(t, http.MethodPost, "/admin/v1/playground/dispatch", map[string]any{
			"target_path": target, "method": "POST", "body": map[string]any{},
		}, map[string]string{
			"X-CSRF-Token":      boot.CSRFToken,
			"X-Playground-VKey": session.EphemeralVirtualKey,
			"Content-Type":      "application/json",
		}, []*http.Cookie{cookie})
	}
	for _, target := range []string{"/v1beta/models/gemini-test:generateContent", "/mcp"} {
		got := dispatch(target)
		if got.Code != http.StatusOK {
			t.Fatalf("target %s status=%d want 200 body=%s", target, got.Code, got.Body.String())
		}
	}
	if len(forwarded) != 2 || forwarded[0] != "/v1beta/models/gemini-test:generateContent" || forwarded[1] != "/mcp" {
		t.Fatalf("forwarded paths=%v", forwarded)
	}
	// Absolute URLs and traversal remain rejected.
	for _, target := range []string{"https://evil.example/v1/models", "/v1/../admin/v1/playground/sessions"} {
		got := dispatch(target)
		if got.Code != http.StatusBadRequest {
			t.Fatalf("target %s status=%d want 400 body=%s", target, got.Code, got.Body.String())
		}
	}
}
