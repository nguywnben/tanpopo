// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// playgroundSessionRevokeResponse confirms server-side revocation of an
// ephemeral Playground Virtual Key (PG-006, FEAT-124): End Session,
// scope change, and pagehide all await this before client state clears,
// so a pg-* key can never outlive its Studio session on the server.
type playgroundSessionRevokeResponse struct {
	SessionID string `json:"session_id"`
	State     string `json:"state"`
}

func (s *Server) handleRevokePlaygroundSession(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("sessionId"))
	if sessionID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "playground session not found", false, nil)
		return
	}
	authorizedOrg := ""
	// TP-IMP-0092 ruling (PAND-130): same grant as create/dispatch
	// (ActionPlaygroundCreate), not the broad ActionVKeyRevoke.
	if sc.IsOperator {
		if !s.authorize(w, r, sc, rbac.ActionPlaygroundCreate, rbac.TargetScope{}) {
			return
		}
	} else {
		resolved, rok := s.resolveTargetOrgID(w, r, sc)
		if !rok {
			return
		}
		authorizedOrg = resolved
		if !s.authorize(w, r, sc, rbac.ActionPlaygroundCreate, rbac.TargetScope{OrgID: resolved}) {
			return
		}
	}
	if s.vkeys == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "playground_unavailable", "upstream_error", "playground sessions are unavailable", true, nil)
		return
	}
	var orgID, state string
	var owner sql.NullString
	var version, ephemeral int64
	var expiresAtMs, revokedAtMs sql.NullInt64
	found := false
	err := s.withOperatorReadTx(r.Context(), func(q adminDBQuerier) error {
		qerr := q.QueryRowContext(r.Context(), s.rebind(`
			SELECT org_id, owner_principal_id, state, version, expires_at_ms, revoked_at_ms,
			       CASE WHEN is_ephemeral_playground = `+port.BoolExpr(s.dialect, true)+` THEN 1 ELSE 0 END
			FROM virtual_keys WHERE id = ?`), sessionID).Scan(
			&orgID, &owner, &state, &version, &expiresAtMs, &revokedAtMs, &ephemeral)
		if errors.Is(qerr, sql.ErrNoRows) {
			return nil
		}
		if qerr != nil {
			return qerr
		}
		found = true
		return nil
	})
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resolving playground session", true, nil)
		return
	}
	// Non-disclosing 404: unknown, foreign, non-ephemeral, and
	// other-principal sessions are indistinguishable to the caller.
	if !found || ephemeral != 1 {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "playground session not found", false, nil)
		return
	}
	if !sc.IsOperator && (orgID != authorizedOrg || !owner.Valid || owner.String != sc.Actor.PrincipalID) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "playground session not found", false, nil)
		return
	}
	// Idempotent terminal states (pagehide retries must not fail).
	if state == "REVOKED" || revokedAtMs.Valid {
		writeJSON(w, http.StatusOK, playgroundSessionRevokeResponse{SessionID: sessionID, State: "REVOKED"})
		return
	}
	if state == "EXPIRED" {
		writeJSON(w, http.StatusOK, playgroundSessionRevokeResponse{SessionID: sessionID, State: "EXPIRED"})
		return
	}
	receipt, rerr := s.vkeys.RevokeWithReceipt(r.Context(), vkey.RevokeParams{
		OrgID: orgID, KeyID: sessionID, ExpectedVersion: version,
		Mode: vkey.RevokeModeStandard, Reason: "playground session end (PG-006)", ActorID: sc.Actor.PrincipalID,
	})
	if rerr != nil {
		switch {
		case errors.Is(rerr, port.ErrVersionConflict):
			writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "playground session changed concurrently; retry", true, nil)
		case errors.Is(rerr, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "playground session not found", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed revoking playground session", true, nil)
		}
		return
	}
	// Audit only the revoke that actually succeeded; a failed revoke must
	// not leave a false session_revoked record for a still-live key.
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "playground.session_revoked", sessionID, map[string]any{
		"org_id": orgID,
		"state":  receipt.Summary.State,
	}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "playground session revocation could not be recorded", true, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, playgroundSessionRevokeResponse{
		SessionID: sessionID,
		State:     normalizeOpenAPIVKeyState(receipt.Summary.State),
	})
}
