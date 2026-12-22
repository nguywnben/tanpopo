// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
)

// TP-IMP-0067 admin conversation surface (FEAT-130, DEC-CAND-06=A):
// org-scoped encrypted-thread metadata and crypto-shred. Payloads are
// never returned here; thread bodies stay sealed under the Project
// DEK and are readable only by the owning Virtual Key on the data
// plane. DELETE shreds sealed items + thread row in one transaction.

func (s *Server) conversationStore() (*conversation.Store, error) {
	if s.db == nil || s.vault == nil {
		return nil, errors.New("conversation store unavailable")
	}
	return conversation.NewStore(conversation.Config{DB: s.db, Sealer: s.vault})
}

type adminConversationThreadDTO struct {
	ID               string  `json:"id"`
	OrgID            string  `json:"org_id"`
	ProjectID        string  `json:"project_id"`
	OwnerVKeyID      string  `json:"owner_vkey_id"`
	SubjectPseudonym *string `json:"subject_pseudonym,omitempty"`
	HeadTurnSeq      int64   `json:"head_turn_seq"`
	TotalTokens      int64   `json:"total_tokens"`
	EncryptedAtRest  bool    `json:"encrypted_at_rest"`
	ExpiresAt        string  `json:"expires_at"`
	CreatedAt        string  `json:"created_at"`
}

func toAdminConversationThreadDTO(th *conversation.Thread) adminConversationThreadDTO {
	return adminConversationThreadDTO{
		ID: th.ID, OrgID: th.OrgID, ProjectID: th.ProjectID,
		OwnerVKeyID: th.OwnerVKeyID, SubjectPseudonym: th.SubjectPseudonym,
		HeadTurnSeq: th.HeadTurnSeq, TotalTokens: th.TotalTokens,
		EncryptedAtRest: true,
		ExpiresAt:       time.UnixMilli(th.ExpiresAtMs).UTC().Format(time.RFC3339),
		CreatedAt:       time.UnixMilli(th.CreatedAtMs).UTC().Format(time.RFC3339),
	}
}

func (s *Server) handleListAdminConversations(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOpsRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	store, err := s.conversationStore()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "service_unavailable", "upstream_error", "conversation store unavailable", true, nil)
		return
	}
	projectFilter := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectFilter != "" {
		if bound := actorProjectIDs(sc.Actor, orgID); len(bound) > 0 {
			allowed := false
			for _, pid := range bound {
				if pid == projectFilter {
					allowed = true
					break
				}
			}
			if !allowed {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "the requested resource was not found", false, nil)
				return
			}
		}
	}
	threads, err := store.ListThreads(r.Context(), orgID, projectFilter)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing conversation threads", true, nil)
		return
	}
	bound := actorProjectIDs(sc.Actor, orgID)
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			offset = n
		}
	}
	nowMs := time.Now().UnixMilli()
	dtos := make([]adminConversationThreadDTO, 0, len(threads))
	seen := 0
	for _, th := range threads {
		// Expired threads are invisible here, mirroring get 404.
		if th.Expired(nowMs) {
			continue
		}
		if len(bound) > 0 {
			inScope := false
			for _, pid := range bound {
				if pid == th.ProjectID {
					inScope = true
					break
				}
			}
			if !inScope {
				continue
			}
		}
		seen++
		if seen <= offset {
			continue
		}
		if len(dtos) >= limit {
			break
		}
		dtos = append(dtos, toAdminConversationThreadDTO(&th))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": dtos})
}

func (s *Server) lookupAdminConversation(w http.ResponseWriter, r *http.Request, action rbac.Action) (*conversation.Thread, *conversation.Store, *authSessionContext, bool) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return nil, nil, nil, false
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return nil, nil, nil, false
	}
	if !s.authorize(w, r, sc, action, rbac.TargetScope{OrgID: orgID}) {
		return nil, nil, nil, false
	}
	store, err := s.conversationStore()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "service_unavailable", "upstream_error", "conversation store unavailable", true, nil)
		return nil, nil, nil, false
	}
	threadID := strings.TrimSpace(r.PathValue("threadId"))
	th, err := store.GetThreadByIDAdmin(r.Context(), orgID, threadID)
	if err != nil {
		if errors.Is(err, conversation.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "the requested resource was not found", false, nil)
			return nil, nil, nil, false
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading conversation thread", true, nil)
		return nil, nil, nil, false
	}
	if bound := actorProjectIDs(sc.Actor, orgID); len(bound) > 0 {
		inScope := false
		for _, pid := range bound {
			if pid == th.ProjectID {
				inScope = true
				break
			}
		}
		if !inScope {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "the requested resource was not found", false, nil)
			return nil, nil, nil, false
		}
	}
	return th, store, sc, true
}

func (s *Server) handleGetAdminConversation(w http.ResponseWriter, r *http.Request) {
	th, _, _, ok := s.lookupAdminConversation(w, r, rbac.ActionOpsRead)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toAdminConversationThreadDTO(th))
}

func (s *Server) handleDeleteAdminConversation(w http.ResponseWriter, r *http.Request) {
	th, store, sc, ok := s.lookupAdminConversation(w, r, rbac.ActionOpsWrite)
	if !ok {
		return
	}
	if err := store.DeleteThread(r.Context(), th.OrgID, th.ProjectID, th.ID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed shredding conversation thread", true, nil)
		return
	}
	s.emitSecurityAudit(r.Context(), sc, "conversation_thread_shredded", map[string]any{
		"thread_id":  th.ID,
		"project_id": th.ProjectID,
	})
	writeJSON(w, http.StatusOK, map[string]any{"id": th.ID, "deleted": true})
}
