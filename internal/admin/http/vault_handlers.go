// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/foureyes"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0052 vault KEK lifecycle handlers (FEAT-059, LC-09): registry
// listing, successor promotion + org-DEK rewrap, and Four-Eyes-gated
// retirement. Retire/rewrap follow the two-step Four-Eyes protocol of the
// other destructive SYSTEM operations: the first POST stages an
// admin_change_requests entry (202, initiator bound); a second operator's
// POST with change_request_id + expected_version executes via
// foureyes.Decide, whose service-level initiator != approver check yields
// 403 self_approval_forbidden on self-approval (AC-059-03). The LC-09
// guard also names an MFA step-up <= 900s for promotion; session MFA
// timestamps arrive with FEAT-060 (TP-IMP-0059), so step-up enforcement is
// deliberately deferred there rather than faked here.

// writeVaultKEKError maps vault registry failures to canonical envelopes:
// kek_has_active_dependents (409, canonical error catalog / BRULE-032),
// cluster_nodes_not_converged (409, BR-059-03), crypto_shredded_irreversible
// (410, BRULE-033), registry state/not-found, then a fail-closed 500.
func writeVaultKEKError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, vault.ErrKEKHasActiveDependents):
		writeErrorEnvelope(w, r, http.StatusConflict, "kek_has_active_dependents", "conflict_error", "master KEK retirement blocked: an active dependent still wraps under it", false, nil)
	case errors.Is(err, vault.ErrClusterNodesNotConverged):
		writeErrorEnvelope(w, r, http.StatusConflict, "cluster_nodes_not_converged", "conflict_error", "master KEK retirement blocked: live cluster nodes still load it", true, nil)
	case errors.Is(err, vault.ErrCryptoShreddedIrreversible):
		writeErrorEnvelope(w, r, http.StatusGone, "crypto_shredded_irreversible", "conflict_error", "key material is retired-scrubbed or crypto-shredded and permanently unrecoverable", false, nil)
	case errors.Is(err, vault.ErrKEKInvalidState):
		writeErrorEnvelope(w, r, http.StatusConflict, "kek_invalid_state", "conflict_error", "KEK registry state does not allow this operation", false, nil)
	case errors.Is(err, vault.ErrKEKRegistryNotFound), errors.Is(err, vault.ErrKEKNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "kek_not_found", "not_found_error", "master KEK not found in registry or loaded ring", false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "vault KEK operation failed", true, nil)
	}
}

func (s *Server) vaultKEKBackendReady(w http.ResponseWriter, r *http.Request) bool {
	if s.vault == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "vault is not initialized", true, nil)
		return false
	}
	return true
}

// executeVaultKEKRetire runs the shared retirement core (canonical endpoint
// and legacy alias): registry sync, witness publish (Step 2, only when a
// witness signer is configured), then the LC-09 registry retirement with
// dependent counting, local scrub, and cluster convergence. Publishing
// precedes the registry transition, mirroring the 3-step witness commit
// (stage -> publish -> finalize); a publish failure aborts before any
// irreversible registry change.
func (s *Server) executeVaultKEKRetire(ctx context.Context, kekKeyID string) ([]string, error) {
	if err := s.vault.SyncLoadedKEKRegistry(ctx); err != nil {
		return nil, err
	}
	if s.witnessVerifier != nil && s.witnessSigner != nil {
		if _, err := s.witnessVerifier.Publish(ctx, tombstone.KindMasterKEKRetired, map[string]any{"kek_id": kekKeyID}, *s.witnessSigner, nil, nil); err != nil {
			return nil, fmt.Errorf("publish MASTER_KEK_RETIRED witness entry: %w", err)
		}
	}
	return s.vault.RetireMasterKEK(ctx, kekKeyID)
}

// handleListVaultKEKs serves GET /admin/v1/vault/keks (frozen target listVaultKeks).
func (s *Server) handleListVaultKEKs(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	if !s.vaultKEKBackendReady(w, r) {
		return
	}
	ctx := r.Context()
	if err := s.vault.SyncLoadedKEKRegistry(ctx); err != nil {
		writeVaultKEKError(w, r, err)
		return
	}
	entries, err := s.vault.ListKEKRegistry(ctx)
	if err != nil {
		writeVaultKEKError(w, r, err)
		return
	}
	loaded := make(map[string]struct{})
	for _, id := range s.vault.LoadedKeyIDs(ctx) {
		loaded[id] = struct{}{}
	}
	items := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		deps, err := s.vault.CountKEKDependents(ctx, e.KeyID)
		if err != nil {
			writeVaultKEKError(w, r, err)
			return
		}
		_, isLoaded := loaded[e.KeyID]
		items = append(items, map[string]any{
			"kek_id":                  e.KeyID,
			"provider_kind":           e.ProviderKind,
			"kms_key_uri":             e.KeyURI,
			"key_uri":                 e.KeyURI,
			"state":                   e.State,
			"dependent_dek_count":     deps,
			"dependents_count":        deps,
			"is_active":               e.IsPrimary,
			"loaded":                  isLoaded,
			"envelope_format_version": e.EnvelopeFormatVersion,
			"updated_at":              time.UnixMilli(e.UpdatedAtMs).UTC().Format(time.RFC3339),
			"version":                 e.Version,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"page":  map[string]any{"next_cursor": nil, "has_more": false},
	})
}

type vaultKEKChangeRequestBody struct {
	ChangeRequestID string `json:"change_request_id"`
	ExpectedVersion int64  `json:"expected_version"`
	OldKEKID        string `json:"old_kek_id"`
	NewKEKID        string `json:"new_kek_id"`
}

func (s *Server) vaultFourEyesStage(w http.ResponseWriter, r *http.Request, sc *authSessionContext, actionType, targetID string, payload map[string]any) bool {
	if s.fourEyes == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "four-eyes service is unavailable", true, nil)
		return false
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding change request payload", true, nil)
		return false
	}
	cr, err := s.fourEyes.Initiate(r.Context(), foureyes.InitiateParams{
		OrgID:                nil,
		ActionType:           actionType,
		TargetType:           "master_kek",
		TargetID:             targetID,
		PayloadJSON:          payloadBytes,
		InitiatorPrincipalID: sc.Actor.PrincipalID,
		RequestID:            ptrOrNil(requestIDFromContext(r.Context())),
	})
	if err != nil {
		writeVaultKEKError(w, r, err)
		return false
	}
	w.Header().Set("ETag", FormatETag(cr.Version))
	writeJSON(w, http.StatusAccepted, cr)
	return true
}

func (s *Server) vaultFourEyesDecide(w http.ResponseWriter, r *http.Request, sc *authSessionContext, actionType, targetID string, body vaultKEKChangeRequestBody, apply func(ctx context.Context, req *foureyes.ChangeRequest) error) bool {
	if s.fourEyes == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "four-eyes service is unavailable", true, nil)
		return false
	}
	if body.ExpectedVersion < 1 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "expected_version must be >= 1 when change_request_id is supplied", false, nil)
		return false
	}
	decided, err := s.fourEyes.Decide(r.Context(), foureyes.DecideParams{
		OrgID:               nil,
		RequestID:           body.ChangeRequestID,
		ApproverPrincipalID: sc.Actor.PrincipalID,
		Decision:            foureyes.DecisionApprove,
		ExpectedVersion:     body.ExpectedVersion,
		CorrelationID:       ptrOrNil(requestIDFromContext(r.Context())),
	}, func(ctx context.Context, req *foureyes.ChangeRequest) error {
		if req.ActionType != actionType || req.TargetID != targetID {
			return fmt.Errorf("%w: change request targets %s/%s, not %s/%s", port.ErrInvalidInput, req.ActionType, req.TargetID, actionType, targetID)
		}
		return apply(ctx, req)
	})
	if err != nil {
		switch {
		case errors.Is(err, foureyes.ErrSelfApprovalForbidden):
			writeErrorEnvelope(w, r, http.StatusForbidden, "self_approval_forbidden", "permission_error", "initiator cannot approve own change request under four-eyes dual control", false, nil)
		case errors.Is(err, port.ErrVersionConflict):
			writeErrorEnvelope(w, r, http.StatusConflict, "version_conflict", "conflict_error", "change request was already decided or changed", false, nil)
		case errors.Is(err, foureyes.ErrInvalidStateTransition):
			writeErrorEnvelope(w, r, http.StatusConflict, "change_request_invalid_state", "conflict_error", "change request is not pending second approval", false, nil)
		case errors.Is(err, foureyes.ErrRequestExpired):
			writeErrorEnvelope(w, r, http.StatusConflict, "change_request_expired", "conflict_error", "change request has expired; stage a new one", false, nil)
		case errors.Is(err, port.ErrInvalidInput):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", fmt.Sprintf("invalid vault KEK change request: %v", err), false, nil)
		default:
			writeVaultKEKError(w, r, err)
		}
		return false
	}
	_ = decided
	return true
}

// handleRetireVaultKEK serves POST /admin/v1/vault/keks/{kekId}/retire (frozen target retireVaultKekById).
func (s *Server) handleRetireVaultKEK(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsWrite) {
		return
	}
	kekID := strings.TrimSpace(r.PathValue("kekId"))
	if kekID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "kekId path parameter is required", false, nil)
		return
	}
	var body vaultKEKChangeRequestBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &body) {
		return
	}
	if !s.vaultKEKBackendReady(w, r) {
		return
	}
	if strings.TrimSpace(body.ChangeRequestID) == "" {
		s.vaultFourEyesStage(w, r, sc, foureyes.ActionVaultKEKRetire, kekID, map[string]any{"kek_id": kekID})
		return
	}
	body.ChangeRequestID = strings.TrimSpace(body.ChangeRequestID)
	var verified []string
	if !s.vaultFourEyesDecide(w, r, sc, foureyes.ActionVaultKEKRetire, kekID, body, func(ctx context.Context, req *foureyes.ChangeRequest) error {
		v, err := s.executeVaultKEKRetire(ctx, kekID)
		if err != nil {
			return err
		}
		verified = v
		return s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.kek_retired", kekID, map[string]any{
			"initiator_principal_id": req.InitiatorPrincipalID,
			"change_request_id":      req.ID,
			"verified_nodes":         v,
		})
	}) {
		return
	}
	if verified == nil {
		verified = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"retired_key_id":    kekID,
		"verified_nodes":    verified,
		"change_request_id": body.ChangeRequestID,
	})
}

// handleVaultKEKRewrap serves POST /admin/v1/vault/keks/{kekId}/rewrap (frozen target rewrapOrgDeksToKek; kekId is the successor): promote the
// successor KEK to ACTIVE_PRIMARY (LC-09), then rewrap every org DEK from
// the old KEK to the new one. Retirement of the old KEK remains a separate
// Four-Eyes operation once its dependent count reaches zero.
func (s *Server) handleVaultKEKRewrap(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsWrite) {
		return
	}
	var body vaultKEKChangeRequestBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &body) {
		return
	}
	oldKEKID := strings.TrimSpace(body.OldKEKID)
	newKEKID := strings.TrimSpace(r.PathValue("kekId"))
	if bodyKEK := strings.TrimSpace(body.NewKEKID); bodyKEK != "" && bodyKEK != newKEKID {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "new_kek_id in body conflicts with kekId path parameter", false, nil)
		return
	}
	if oldKEKID == "" || newKEKID == "" || oldKEKID == newKEKID {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "old_kek_id is required and must differ from the kekId path parameter", false, nil)
		return
	}
	if !s.vaultKEKBackendReady(w, r) {
		return
	}
	if strings.TrimSpace(body.ChangeRequestID) == "" {
		s.vaultFourEyesStage(w, r, sc, foureyes.ActionVaultKEKRewrap, newKEKID, map[string]any{"old_kek_id": oldKEKID, "new_kek_id": newKEKID})
		return
	}
	body.ChangeRequestID = strings.TrimSpace(body.ChangeRequestID)
	var rewrapped int64
	if !s.vaultFourEyesDecide(w, r, sc, foureyes.ActionVaultKEKRewrap, newKEKID, body, func(ctx context.Context, req *foureyes.ChangeRequest) error {
		if err := s.vault.SyncLoadedKEKRegistry(ctx); err != nil {
			return err
		}
		if err := s.vault.PromoteKEK(ctx, newKEKID); err != nil {
			return err
		}
		summary, err := s.vault.RewrapAllOrgDEKs(ctx, oldKEKID, newKEKID)
		if err != nil {
			return err
		}
		rewrapped = int64(summary.Rewrapped)
		return s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.kek_rewrapped", newKEKID, map[string]any{
			"old_kek_id":             oldKEKID,
			"initiator_principal_id": req.InitiatorPrincipalID,
			"change_request_id":      req.ID,
			"rewrapped":              summary.Rewrapped,
		})
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"old_kek_id":        oldKEKID,
		"new_kek_id":        newKEKID,
		"rewrapped":         rewrapped,
		"change_request_id": body.ChangeRequestID,
	})
}
