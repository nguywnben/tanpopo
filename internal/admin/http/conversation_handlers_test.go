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
