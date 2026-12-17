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
// 403 self_approval_forbidden on self-approval (AC-059-03).
//
// MFA step-up risk acceptance (SA Medium-1, recorded TP-IMP-0052): LC-09
// names an MFA step-up <= 900s for promotion, but session context carries
// no MFA timestamp until FEAT-060 (TP-IMP-0059) lands one. Accepted risk
// for this slice: Four-Eyes dual control (two distinct operators bound to
// the payload hash) is enforced now; step-up enforcement MUST land with
// FEAT-060 before production exposure of these endpoints. No partial
// step-up is faked here.

// kekRingSkewError reports active cluster nodes that still load the
// retiring KEK (BR-095-02/AC-095-03): retirement fails closed with 409
// kek_ring_skew_detected identifying every skewed node.
type kekRingSkewError struct {
	KekID   string
	NodeIDs []string
}

func (e *kekRingSkewError) Error() string {
	return "kek ring skew: nodes still load retiring kek " + e.KekID + ": " + strings.Join(e.NodeIDs, ",")
}

// activeKEKSkewNodes lists every non-tombstoned node whose
// heartbeat-reported loaded KEK ring still contains kekID. An
// unparseable loaded set counts as skewed (fail-closed, SA Low-1):
// the vault backstop stops retirement either way, but the named 409
// must not silently miss a holder.
func (s *Server) activeKEKSkewNodes(ctx context.Context, kekID string) ([]string, error) {
	var skewed []string
	err := s.withOperatorReadTx(ctx, func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(`
			SELECT node_id, loaded_kek_ids_json FROM cluster_nodes
			WHERE state <> 'STOPPED_TOMBSTONED'
			ORDER BY node_id ASC`))
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var nodeID string
			var raw any
			if serr := rows.Scan(&nodeID, &raw); serr != nil {
				return serr
			}
			var rawBytes []byte
			switch v := raw.(type) {
			case []byte:
				rawBytes = v
			case string:
				rawBytes = []byte(v)
			case nil:
				continue
			default:
				return fmt.Errorf("unsupported loaded_kek_ids type %T", raw)
			}
			ids, parseOK := parseLoadedKEKIDsStrict(rawBytes)
			if !parseOK {
				skewed = append(skewed, nodeID)
				continue
			}
			for _, id := range ids {
				if id == kekID {
					skewed = append(skewed, nodeID)
					break
				}
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return skewed, nil
}

// writeVaultKEKError maps vault registry failures to canonical envelopes:
// kek_ring_skew_detected (409, BR-095-02), kek_has_active_dependents
// (409, canonical error catalog / BRULE-032), cluster_nodes_not_converged
// (409, BR-059-03), crypto_shredded_irreversible (410, BRULE-033),
// registry state/not-found, then a fail-closed 500.
func writeVaultKEKError(w http.ResponseWriter, r *http.Request, err error) {
	var skewErr *kekRingSkewError
	if errors.As(err, &skewErr) {
		writeErrorEnvelope(w, r, http.StatusConflict, "kek_ring_skew_detected", "conflict_error",
			"master KEK retirement blocked: active nodes still load the retiring KEK: "+strings.Join(skewErr.NodeIDs, ", "), false,
			map[string]any{"kek_id": skewErr.KekID, "skewed_node_ids": skewErr.NodeIDs})
		return
	}
	switch {
	case errors.Is(err, vault.ErrKEKHasActiveDependents):
		writeErrorEnvelope(w, r, http.StatusConflict, "kek_has_active_dependents", "conflict_error", "master KEK retirement blocked: an active dependent still wraps under it", false, nil)
	case errors.Is(err, vault.ErrClusterNodesNotConverged):
		writeErrorEnvelope(w, r, http.StatusConflict, "cluster_nodes_not_converged", "conflict_error", "master KEK retirement blocked: live cluster nodes still load it", true, nil)
	case errors.Is(err, vault.ErrKEKAlreadyRetired), errors.Is(err, vault.ErrCryptoShreddedIrreversible):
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

// executeVaultKEKRetire runs the LC-09 retirement core for the canonical
// Four-Eyes endpoint: registry sync, dependent counting, local scrub,
// cluster convergence, terminal transition — and only AFTER the registry
// commit succeeds, witness publication (SA Medium-4: no signed entry on
// dependents/convergence failure). Publication is idempotent per kek_id:
// an existing MASTER_KEK_RETIRED journal entry for the key suppresses
// duplicates on retry. A retry of the SAME change request whose earlier
// apply committed the transition but crashed before finishing (SA
// Medium-5) succeeds via the intent-audit check instead of stranding at
// 410; any other already-retired attempt maps to 410.
func (s *Server) executeVaultKEKRetire(ctx context.Context, kekKeyID, changeRequestID string, intentAudit func() error) ([]string, error) {
	if err := s.vault.SyncLoadedKEKRegistry(ctx); err != nil {
		return nil, err
	}
	// Peek BEFORE appending this attempt's intent row: a fresh request for
	// an already-retired key must not mint its own same-request evidence.
	// Only a retry of the request that recorded intent/completion earlier
	// (crashed partial apply) qualifies for idempotent success.
	if state, serr := s.vaultKEKState(ctx, kekKeyID); serr == nil && state == vault.KEKStateRetiredScrubbed {
		same, qerr := s.auditHasKEKRetireRequest(ctx, kekKeyID, changeRequestID)
		if qerr != nil {
			return nil, qerr
		}
		if !same {
			return nil, fmt.Errorf("%w: kek_id %q already retired by another request", vault.ErrCryptoShreddedIrreversible, kekKeyID)
		}
		if s.witnessVerifier != nil && s.witnessSigner != nil {
			if err := s.publishMasterKEKRetiredIdempotent(ctx, kekKeyID); err != nil {
				return nil, fmt.Errorf("publish MASTER_KEK_RETIRED witness entry: %w", err)
			}
		}
		return []string{}, nil
	}
	// BR-095-02 skew fence runs before the intent audit and before any
	// vault-side scrub: a skewed ring rejects with the skewed node IDs
	// and leaves registry + key material untouched (AC-095-03).
	if skewed, serr := s.activeKEKSkewNodes(ctx, kekKeyID); serr != nil {
		return nil, serr
	} else if len(skewed) > 0 {
		return nil, &kekRingSkewError{KekID: kekKeyID, NodeIDs: skewed}
	}
	if intentAudit != nil {
		if err := intentAudit(); err != nil {
			return nil, err
		}
	}
	verified, err := s.vault.RetireMasterKEK(ctx, kekKeyID)
	if errors.Is(err, vault.ErrKEKAlreadyRetired) {
		// Lost a race with a concurrent same-request retry that committed
		// after our peek; the intent row above now legitimately binds us.
		same, qerr := s.auditHasKEKRetireRequest(ctx, kekKeyID, changeRequestID)
		if qerr != nil {
			return nil, qerr
		}
		if !same {
			return nil, fmt.Errorf("%w: kek_id %q already retired by another request", vault.ErrCryptoShreddedIrreversible, kekKeyID)
		}
		verified = []string{}
	} else if err != nil {
		return nil, err
	}
	if s.witnessVerifier != nil && s.witnessSigner != nil {
		if err := s.publishMasterKEKRetiredIdempotent(ctx, kekKeyID); err != nil {
			return nil, fmt.Errorf("publish MASTER_KEK_RETIRED witness entry: %w", err)
		}
	}
	if verified == nil {
		verified = []string{}
	}
	return verified, nil
}

// vaultKEKState peeks one registry row's lifecycle state (empty when absent).
func (s *Server) vaultKEKState(ctx context.Context, kekKeyID string) (string, error) {
	entries, err := s.vault.ListKEKRegistry(ctx)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.KeyID == kekKeyID {
			return e.State, nil
		}
	}
	return "", nil
}

// publishMasterKEKRetiredIdempotent appends the MASTER_KEK_RETIRED journal
// entry unless one for kekKeyID already exists (retry-safe Step 2).
func (s *Server) publishMasterKEKRetiredIdempotent(ctx context.Context, kekKeyID string) error {
	entries, err := s.witnessVerifier.Journal.Entries(ctx)
	if err != nil {
		return fmt.Errorf("read witness journal: %w", err)
	}
	for _, e := range entries {
		if e.Kind != tombstone.KindMasterKEKRetired {
			continue
		}
		if v, ok := e.Payload["kek_id"].(string); ok && v == kekKeyID {
			return nil
		}
	}
	_, err = s.witnessVerifier.Publish(ctx, tombstone.KindMasterKEKRetired, map[string]any{"kek_id": kekKeyID}, *s.witnessSigner, nil, nil)
	return err
}

// auditHasKEKRetireRequest reports whether an apply-intent or completion
// audit row already binds changeRequestID to kekKeyID (same-request retry
// detection for partially applied retirements).
func (s *Server) auditHasKEKRetireRequest(ctx context.Context, kekKeyID, changeRequestID string) (bool, error) {
	if strings.TrimSpace(changeRequestID) == "" {
		return false, nil
	}
	found := false
	err := s.withOperatorReadTx(ctx, func(q adminDBQuerier) error {
		rows, err := q.QueryContext(ctx, s.rebind(`SELECT metadata_json FROM audit_events WHERE target_id = ? AND event_type IN ('ops.kek_retired', 'ops.kek_retire_apply_started')`), kekKeyID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var metadata string
			if err := rows.Scan(&metadata); err != nil {
				return err
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(metadata), &decoded); err != nil {
				continue
			}
			if v, ok := decoded["change_request_id"].(string); ok && v == changeRequestID {
				found = true
			}
		}
		return rows.Err()
	})
	if err != nil {
		return false, fmt.Errorf("check kek retire audit trail: %w", err)
	}
	return found, nil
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
		// SA Medium-2: the staged payload is the bound intent — reject any
		// payload/path mismatch instead of executing on request-supplied ids.
		var staged struct {
			KekID string `json:"kek_id"`
		}
		if err := json.Unmarshal([]byte(req.PayloadJCSJSON), &staged); err != nil || staged.KekID != kekID {
			return fmt.Errorf("%w: staged payload kek_id does not match retire target", port.ErrInvalidInput)
		}
		// Intent audit is appended inside executeVaultKEKRetire AFTER the
		// already-retired peek (SA Medium-5): a fresh request can never
		// mint its own same-request evidence.
		v, err := s.executeVaultKEKRetire(ctx, kekID, req.ID, func() error {
			return s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.kek_retire_apply_started", kekID, map[string]any{
				"initiator_principal_id": req.InitiatorPrincipalID,
				"change_request_id":      req.ID,
			})
		})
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
		// SA Medium-2: parse the staged payload inside apply and reject any
		// payload/body/path mismatch (approver cannot substitute old_kek_id).
		var staged struct {
			OldKEKID string `json:"old_kek_id"`
			NewKEKID string `json:"new_kek_id"`
		}
		if err := json.Unmarshal([]byte(req.PayloadJCSJSON), &staged); err != nil || staged.NewKEKID != newKEKID || staged.OldKEKID != oldKEKID {
			return fmt.Errorf("%w: staged payload old/new kek_id does not match rewrap request", port.ErrInvalidInput)
		}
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
