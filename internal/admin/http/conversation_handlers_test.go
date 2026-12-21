// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
)

// TP-IMP-0067 admin conversation surface: metadata list/get expose no
// payloads; DELETE crypto-shreds the sealed thread rows.
func TestTPIMP0067AdminConversationListGetDelete(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP67 Conv Org", "tp67-conv-proj")
	ctx := context.Background()

	cs, err := conversation.NewStore(conversation.Config{DB: h.st.RawDB(), Sealer: h.vault})
	if err != nil {
		t.Fatal(err)
	}
	th, err := cs.CreateThread(ctx, boot.OrgID, boot.ProjectID, "vky_owner_67", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"input_items":[{"role":"user","content":"admin-secret-0067"}],"output_items":[]}`)
	if _, _, err := cs.AppendItem(ctx, boot.OrgID, boot.ProjectID, th.ID, "vky_owner_67", payload, "", "NONE", 7); err != nil {
		t.Fatal(err)
	}
	clear(payload)

	// List: metadata only, never the sealed plaintext.
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/conversations", ownerCookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "admin-secret-0067") {
		t.Fatalf("admin list must not expose payloads: %s", rec.Body.String())
	}
	var list struct {
		Data []struct {
			ID              string `json:"id"`
			ProjectID       string `json:"project_id"`
			HeadTurnSeq     int64  `json:"head_turn_seq"`
			EncryptedAtRest bool   `json:"encrypted_at_rest"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != th.ID || list.Data[0].HeadTurnSeq != 1 || !list.Data[0].EncryptedAtRest {
		t.Fatalf("unexpected list payload: %+v", list.Data)
	}

	// Get one.
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/conversations/"+th.ID, ownerCookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "admin-secret-0067") {
		t.Fatalf("admin get must not expose payloads: %s", rec.Body.String())
	}

	// Unknown thread is a plain 404.
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/conversations/cnv_missing", ownerCookie, "", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing thread status=%d body=%s", rec.Code, rec.Body.String())
	}

	// DELETE shreds (CSRF cookie flow).
	rec = h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/conversations/"+th.ID, ownerCookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var items int
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM conversation_items WHERE thread_id = ?`, th.ID).Scan(&items); err != nil {
		t.Fatal(err)
	}
	if items != 0 {
		t.Fatalf("expected sealed items shredded, got %d rows", items)
	}
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/conversations/"+th.ID, ownerCookie, "", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after shred status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// SA HIGH-1 (TP-IMP-0067): route actions must be enforced in-handler.
// ORG_OWNER holds ops:read but not ops:admin_execute; TEAM_ADMIN holds
// neither; a PROJECT-scoped binding does not satisfy the org-scoped
// ops target. Denied DELETE must leave the thread intact.
func TestTPIMP0067AdminConversationAuthorization(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, _ := h.bootstrapOwner(t, "TP67 AuthZ Org", "tp67-authz-proj")
	ctx := context.Background()

	cs, err := conversation.NewStore(conversation.Config{DB: h.st.RawDB(), Sealer: h.vault})
	if err != nil {
		t.Fatal(err)
	}
	th, err := cs.CreateThread(ctx, boot.OrgID, boot.ProjectID, "vky_owner_67", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	orgOwnerTok := "tok_tp67_orgowner"
	h.registerBearerToken(orgOwnerTok, &rbac.Actor{
		PrincipalID:     "pri_tp67_owner",
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeOrg, ScopeID: boot.OrgID, RoleName: rbac.RoleOrgOwner}},
	})
	teamAdminTok := "tok_tp67_teamadmin"
	h.registerBearerToken(teamAdminTok, &rbac.Actor{
		PrincipalID:     "pri_tp67_teamadmin",
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeOrg, ScopeID: boot.OrgID, RoleName: rbac.RoleTeamAdmin}},
	})
	projBoundTok := "tok_tp67_projbound"
	h.registerBearerToken(projBoundTok, &rbac.Actor{
		PrincipalID:     "pri_tp67_projbound",
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeProject, ScopeID: boot.ProjectID, RoleName: rbac.RoleOrgOwner}},
	})

	// No ops:read -> 403 on list/get, 403 on delete.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/admin/v1/conversations"},
		{http.MethodGet, "/admin/v1/conversations/" + th.ID},
		{http.MethodDelete, "/admin/v1/conversations/" + th.ID},
	} {
		rec := h.doBearer(t, tc.method, tc.path, teamAdminTok, "", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("TEAM_ADMIN %s %s: expected 403, got %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	// Project-scoped binding does not satisfy the org-scoped ops target.
	rec := h.doBearer(t, http.MethodGet, "/admin/v1/conversations/"+th.ID, projBoundTok, "", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("project-bound get: expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}

	// ORG_OWNER: ops:read passes, ops:admin_execute denied, thread intact.
	rec = h.doBearer(t, http.MethodGet, "/admin/v1/conversations", orgOwnerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ORG_OWNER list: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodDelete, "/admin/v1/conversations/"+th.ID, orgOwnerTok, "", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ORG_OWNER delete: expected 403 (no ops:admin_execute), got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodGet, "/admin/v1/conversations/"+th.ID, orgOwnerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("thread must survive denied DELETE: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
}
