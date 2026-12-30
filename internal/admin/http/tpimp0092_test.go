// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/storage/port"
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
	// Ruling 01a2c3e6 item 11: exact-set equality, no extra routes.
	var gotRoutes []string
	if err := json.Unmarshal([]byte(routesJSON), &gotRoutes); err != nil {
		t.Fatalf("allowed_routes_json unparseable: %v (%q)", err, routesJSON)
	}
	sort.Strings(gotRoutes)
	wantRoutes := []string{"/mcp", "/native/gemini/*", "/v1/chat/completions", "/v1/embeddings", "/v1/messages", "/v1/rerank", "/v1/responses"}
	if len(gotRoutes) != len(wantRoutes) {
		t.Fatalf("allowed_routes_json %q want exactly %v", routesJSON, wantRoutes)
	}
	for i := range wantRoutes {
		if gotRoutes[i] != wantRoutes[i] {
			t.Fatalf("allowed_routes_json %q want exactly %v", routesJSON, wantRoutes)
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

// Ruling item 1 negative coverage: foreign-org and foreign-owner
// sessions are indistinguishable 404s; unauthenticated calls fail.
func TestTPIMP0092PlaygroundRevokeCrossOrgAndOwner(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	h.fk.Set(time.Date(2026, time.November, 30, 23, 58, 0, 0, time.UTC))
	boot, cookie := h.bootstrapOwner(t, "Revoke Foreign Org", "playground-project")
	ctx := context.Background()
	nowMs := h.fk.Now().UTC().UnixMilli()
	futureMs := nowMs + 600_000

	org2, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "revoke-two", DisplayName: "Revoke Two"})
	if err != nil {
		t.Fatalf("seed foreign org: %v", err)
	}
	proj2, err := h.st.Tenancy().CreateProject(ctx, org2.ID, port.CreateProjectParams{Slug: "revoke-two-proj", DisplayName: "Revoke Two Proj"})
	if err != nil {
		t.Fatalf("seed foreign project: %v", err)
	}
	env2, err := h.st.Tenancy().CreateEnvironment(ctx, org2.ID, proj2.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("seed foreign environment: %v", err)
	}
	mint := func(orgID, projectID, envID, owner string) string {
		t.Helper()
		params := vkey.CreateParams{
			AllowedPlanes: "PROVIDER,MCP", OrgID: orgID, ProjectID: projectID, EnvID: envID,
			Name: "revoke-probe", IsEphemeralPlayground: true, ActorID: owner,
		}
		if owner != "" {
			params.OwnerPrincipalID = &owner
		}
		expires := futureMs
		params.ExpiresAtMs = &expires
		created, merr := h.vkeys.Create(ctx, params)
		if merr != nil {
			t.Fatalf("mint revoke probe (org=%s): %v", orgID, merr)
		}
		return created.Summary.ID
	}
	foreignID := mint(org2.ID, proj2.ID, env2.ID, "")
	otherOwnerID := mint(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID)
	const otherPrincipalID = "prc_revoke_other"
	if _, err := h.st.RawDB().ExecContext(ctx, `INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'HUMAN_LOCAL', 'other@example.test', 'ACTIVE', 1, ?, ?)`, otherPrincipalID, boot.OrgID, nowMs, nowMs); err != nil {
		t.Fatalf("seed other principal: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET owner_principal_id = ? WHERE id = ?`, otherPrincipalID, otherOwnerID); err != nil {
		t.Fatalf("reassign key owner: %v", err)
	}
	ownerlessID := mint(boot.OrgID, boot.ProjectID, boot.EnvID, "")

	// Tenant developer principal (bootstrap owner is an instance
	// OPERATOR, for whom cross-org revoke is the sanctioned path).
	recMember := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/members", cookie, boot.CSRFToken, "", map[string]any{
		"email": "dev-revoke@pg-test.local",
		"roles": []string{"DEVELOPER"},
	})
	if recMember.Code != http.StatusCreated {
		t.Fatalf("create developer member code=%d body=%s", recMember.Code, recMember.Body.String())
	}
	var memberResp struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, recMember.Body.Bytes(), &memberResp)
	recTok := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/members/"+memberResp.ID+"/enrollment-token", cookie, boot.CSRFToken, "", map[string]any{})
	if recTok.Code != http.StatusCreated {
		t.Fatalf("developer enrollment token code=%d body=%s", recTok.Code, recTok.Body.String())
	}
	var tokResp struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	mustDecodeJSON(t, recTok.Body.Bytes(), &tokResp)
	if recEnroll := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/enroll", nil, "", "", map[string]any{
		"token":    tokResp.EnrollmentToken,
		"password": "DevStrong#2026!",
	}); recEnroll.Code != http.StatusOK {
		t.Fatalf("developer enroll code=%d body=%s", recEnroll.Code, recEnroll.Body.String())
	}
	recLoginDev := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/login", nil, "", "", map[string]any{
		"email":    "dev-revoke@pg-test.local",
		"password": "DevStrong#2026!",
	})
	if recLoginDev.Code != http.StatusOK {
		t.Fatalf("developer login code=%d body=%s", recLoginDev.Code, recLoginDev.Body.String())
	}
	var devLoginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	mustDecodeJSON(t, recLoginDev.Body.Bytes(), &devLoginResp)
	devCookie := findCookie(t, recLoginDev.Result().Cookies(), "__Host-tanpopo_session")
	devOwnID := mint(boot.OrgID, boot.ProjectID, boot.EnvID, memberResp.ID)

	revokeAsDev := func(id string) int {
		return h.doAuthedCookie(t, http.MethodPost, "/admin/v1/playground/sessions/"+id+"/revoke", devCookie, devLoginResp.CSRFToken, "", map[string]any{}).Code
	}
	for _, target := range []string{foreignID, otherOwnerID, ownerlessID} {
		if got := revokeAsDev(target); got != http.StatusNotFound {
			t.Fatalf("developer foreign revoke %s status=%d want 404", target, got)
		}
	}
	for _, target := range []string{foreignID, otherOwnerID, ownerlessID} {
		var revokedAt sql.NullInt64
		if err := h.st.RawDB().QueryRowContext(ctx, `SELECT revoked_at_ms FROM virtual_keys WHERE id = ?`, target).Scan(&revokedAt); err != nil {
			t.Fatal(err)
		}
		if revokedAt.Valid {
			t.Fatalf("foreign key %s was revoked by non-owner developer", target)
		}
	}
	// Tenant owner revokes its own session.
	if got := revokeAsDev(devOwnID); got != http.StatusOK {
		t.Fatalf("developer own-session revoke status=%d want 200", got)
	}
	// Instance OPERATOR (bootstrap owner) derives org from the row.
	opRec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/playground/sessions/"+foreignID+"/revoke", cookie, boot.CSRFToken, "", map[string]any{})
	if opRec.Code != http.StatusOK {
		t.Fatalf("operator cross-org revoke status=%d want 200 body=%s", opRec.Code, opRec.Body.String())
	}
	// Unauthenticated calls fail closed.
	unauth := h.doRaw(t, http.MethodPost, "/admin/v1/playground/sessions/"+otherOwnerID+"/revoke", map[string]any{}, map[string]string{"Content-Type": "application/json"}, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated revoke status=%d want 401 body=%s", unauth.Code, unauth.Body.String())
	}
}

// Ruling item 6b: Mcp-Session-Id (and MCP-Protocol-Version) forward
// on inner bridge requests — two-step initialize -> tools/list.
func TestTPIMP0092PlaygroundBridgeForwardsMcpSessionHeaders(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	h.fk.Set(time.Date(2026, time.November, 30, 23, 58, 0, 0, time.UTC))
	boot, cookie := h.bootstrapOwner(t, "MCP Header Org", "playground-project")
	session := tpimp0092CreatePlaygroundSession(t, h, boot, cookie)
	var sawSession, sawVersion string
	calls := 0
	h.srv.dataPlaneHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Mcp-Session-Id", "mcp-session-123")
		}
		if calls == 2 {
			sawSession = r.Header.Get("Mcp-Session-Id")
			sawVersion = r.Header.Get("MCP-Protocol-Version")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{}}`))
	})
	dispatch := func(extra map[string]string) *httptest.ResponseRecorder {
		headers := map[string]string{
			"X-CSRF-Token":      boot.CSRFToken,
			"X-Playground-VKey": session.EphemeralVirtualKey,
			"Content-Type":      "application/json",
		}
		for k, v := range extra {
			headers[k] = v
		}
		return h.doRaw(t, http.MethodPost, "/admin/v1/playground/dispatch", map[string]any{
			"target_path": "/mcp", "method": "POST", "body": map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}},
		}, headers, []*http.Cookie{cookie})
	}
	if rec := dispatch(nil); rec.Code != http.StatusOK {
		t.Fatalf("initialize dispatch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := dispatch(map[string]string{"Mcp-Session-Id": "mcp-session-123", "MCP-Protocol-Version": "2025-03-26"}); rec.Code != http.StatusOK {
		t.Fatalf("tools/list dispatch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if sawSession != "mcp-session-123" || sawVersion != "2025-03-26" {
		t.Fatalf("forwarded Mcp-Session-Id=%q MCP-Protocol-Version=%q", sawSession, sawVersion)
	}
}

// CR final-review regression (head 0f161e85): the playground.session_revoked
// audit must record only a revoke that actually succeeded — a failed revoke
// (409 version conflict) leaves zero such rows while the key stays live.
func TestTPIMP0092PlaygroundRevokeAuditOnlyOnSuccess(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	h.fk.Set(time.Date(2026, time.November, 30, 23, 58, 0, 0, time.UTC))
	boot, cookie := h.bootstrapOwner(t, "Revoke Audit Org", "playground-project")
	session := tpimp0092CreatePlaygroundSession(t, h, boot, cookie)
	revokePath := "/admin/v1/playground/sessions/" + session.SessionID + "/revoke"

	countRevokedAudits := func() int {
		t.Helper()
		var n int
		if err := h.st.RawDB().QueryRowContext(context.Background(),
			`SELECT COUNT(1) FROM audit_events WHERE event_type = 'playground.session_revoked' AND target_id = ?`,
			session.SessionID).Scan(&n); err != nil {
			t.Fatalf("count session_revoked audits: %v", err)
		}
		return n
	}
	if n := countRevokedAudits(); n != 0 {
		t.Fatalf("session_revoked audits before revoke = %d, want 0", n)
	}

	// Inject a version conflict: the replacement service bumps the key
	// version inside RevokeWithReceipt's NowMs call (after the handler
	// fetched the current version, before the service re-reads it).
	origVKeys := h.srv.vkeys
	bumped := false
	conflictSvc, err := vkey.NewService(vkey.ServiceConfig{
		DB:        h.st.RawDB(),
		Snapshots: h.snapshots,
		AuditSink: h.auditLog,
		NowMs: func() int64 {
			if !bumped {
				bumped = true
				if _, berr := h.st.RawDB().ExecContext(context.Background(),
					`UPDATE virtual_keys SET version = version + 1 WHERE id = ?`, session.SessionID); berr != nil {
					t.Errorf("bump key version: %v", berr)
				}
			}
			return time.Now().UnixMilli()
		},
	})
	if err != nil {
		t.Fatalf("conflict vkey service: %v", err)
	}
	h.srv.vkeys = conflictSvc
	conflicted := h.doAuthedCookie(t, http.MethodPost, revokePath, cookie, boot.CSRFToken, "", map[string]any{})
	h.srv.vkeys = origVKeys
	if conflicted.Code != http.StatusConflict {
		t.Fatalf("conflicted revoke status=%d body=%s want 409", conflicted.Code, conflicted.Body.String())
	}
	if n := countRevokedAudits(); n != 0 {
		t.Fatalf("session_revoked audits after failed revoke = %d, want 0", n)
	}

	revoked := h.doAuthedCookie(t, http.MethodPost, revokePath, cookie, boot.CSRFToken, "", map[string]any{})
	if revoked.Code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", revoked.Code, revoked.Body.String())
	}
	if n := countRevokedAudits(); n != 1 {
		t.Fatalf("session_revoked audits after successful revoke = %d, want 1", n)
	}
}
