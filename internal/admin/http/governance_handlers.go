// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0079 (FEAT-068/069/073, LC-11/LC-03): enterprise governance
// admin surface (DOM-11 Part 1).
//
//	GET  /admin/v1/change-requests/{requestId}                  load one Four-Eyes request
//	POST /admin/v1/change-requests/{requestId}/diff-preview    JCS what-if diff vs live state
//	POST /admin/v1/change-requests/{requestId}/cancel          proposer cancel (If-Match)
//	GET  /admin/v1/governance/status                            four-eyes status + pending count
//	POST /admin/v1/governance/fence-evaluate                    residency/BAA/ZDR/DEC-004/license fence verdict
//	POST /admin/v1/connections/{connectionId}/compliance-attestation  BAA/ZDR attestation write (BR-069-03)
//
// Self-approval is enforced server-side in the foureyes service
// (403 self_approval_forbidden) regardless of any Console disabled
// control. Attestation writes are restricted to ORG_OWNER /
// SECURITY_REVIEWER org bindings (or instance OPERATOR), server-side.
package http

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/security/foureyes"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

func (s *Server) handleGetChangeRequest(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if s.fourEyes == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "foureyes_unavailable", "api_error", "four-eyes governance service unavailable", true, nil)
		return
	}
	reqID := strings.TrimSpace(r.PathValue("requestId"))
	if reqID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		return
	}
	orgID, orgPtr, ok := s.resolveChangeRequestScope(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionApprovalRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	cr, err := s.fourEyes.Get(r.Context(), orgPtr, reqID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading change request", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(cr.Version))
	writeJSON(w, http.StatusOK, cr)
}

type diffPreviewBody struct {
	OrgID        string          `json:"org_id,omitempty"`
	CurrentState json.RawMessage `json:"current_state"`
}

func (s *Server) handleDiffPreviewChangeRequest(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	if s.fourEyes == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "foureyes_unavailable", "api_error", "four-eyes governance service unavailable", true, nil)
		return
	}
	reqID := strings.TrimSpace(r.PathValue("requestId"))
	if reqID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		return
	}
	var body diffPreviewBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &body) {
		return
	}
	if len(strings.TrimSpace(string(body.CurrentState))) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "current_state is required", false, nil)
		return
	}
	orgID, orgPtr, ok := s.resolveChangeRequestScope(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionApprovalRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	cr, err := s.fourEyes.Get(r.Context(), orgPtr, reqID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading change request", true, nil)
		return
	}
	rows, derr := foureyes.DiffPayload(body.CurrentState, []byte(cr.PayloadJCSJSON))
	if derr != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", derr.Error(), false, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"request_id":     cr.ID,
		"payload_sha256": cr.PayloadSHA256,
		"base_etag":      cr.BaseETag,
		"rows":           rows,
	})
}

type cancelChangeRequestBody struct {
	OrgID  string `json:"org_id,omitempty"`
	Reason string `json:"reason"`
}

func (s *Server) handleCancelChangeRequest(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	if s.fourEyes == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "foureyes_unavailable", "api_error", "four-eyes governance service unavailable", true, nil)
		return
	}
	reqID := strings.TrimSpace(r.PathValue("requestId"))
	if reqID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	var body cancelChangeRequestBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &body) {
		return
	}
	orgID, orgPtr, ok := s.resolveChangeRequestScope(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionApprovalDecide, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	curCR, gerr := s.fourEyes.Get(r.Context(), orgPtr, reqID)
	if errors.Is(gerr, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		return
	}
	if gerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading change request", true, nil)
		return
	}
	// LC-11 proposer cancel: only the initiator (or an instance
	// OPERATOR on instance-scoped requests) may cancel.
	isProposer := sc.Actor != nil && sc.Actor.PrincipalID == curCR.InitiatorPrincipalID
	isInstanceOperator := sc.IsOperator && orgPtr == nil
	if !isProposer && !isInstanceOperator {
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "only the proposing principal can cancel this change request", false, nil)
		return
	}
	updated, err := s.fourEyes.Cancel(r.Context(), foureyes.CancelParams{
		OrgID:            orgPtr,
		RequestID:        reqID,
		ActorPrincipalID: sc.Actor.PrincipalID,
		Reason:           strings.TrimSpace(body.Reason),
		ExpectedVersion:  expectedVer,
		CorrelationID:    ptrOrNil(requestIDFromContext(r.Context())),
		ActorMayCancel:   isProposer || isInstanceOperator,
	})
	if err != nil {
		switch {
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "change request not found", false, nil)
		case errors.Is(err, port.ErrVersionConflict):
			latest, _ := s.fourEyes.Get(r.Context(), orgPtr, reqID)
			curVer := expectedVer
			if latest != nil {
				curVer = latest.Version
			}
			writeOptimisticConflict(w, r, curVer, latest)
		case errors.Is(err, foureyes.ErrCancelForbidden):
			writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "only the proposing principal can cancel this change request", false, nil)
		case errors.Is(err, foureyes.ErrInvalidStateTransition):
			writeErrorEnvelope(w, r, http.StatusConflict, "invalid_state_transition", "conflict_error", err.Error(), false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed cancelling change request", true, nil)
		}
		return
	}
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, updated)
}

// governanceCanAttest reports the BR-069-03 attestation role gate:
// instance OPERATOR (instance scope) or an ORG_OWNER / SECURITY_REVIEWER
// binding on the target org.
func governanceCanAttest(sc *authSessionContext, orgID string, orgPtr *string) bool {
	if sc == nil || sc.Actor == nil {
		return false
	}
	if sc.IsOperator && orgPtr == nil {
		return true
	}
	if orgID == "" {
		return false
	}
	return actorHasOrgScopedApproverBinding(sc.Actor, orgID)
}

func (s *Server) handleGovernanceStatus(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, orgPtr, scopeOK := s.resolveChangeRequestScope(w, r, sc)
	if !scopeOK {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionApprovalRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if s.fourEyes == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "foureyes_unavailable", "api_error", "four-eyes governance service unavailable", true, nil)
		return
	}
	enabled := false
	pending := 0
	if s.fourEyes != nil {
		var err error
		enabled, err = s.fourEyes.RequiresFourEyes(r.Context(), orgPtr)
		if err != nil {
			if errors.Is(err, port.ErrNotFound) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading governance status", true, nil)
			return
		}
		count, lerr := s.fourEyes.CountPending(r.Context(), orgPtr)
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed counting pending change requests", true, nil)
			return
		}
		pending = count
	}
	principalID := ""
	if sc.Actor != nil {
		principalID = sc.Actor.PrincipalID
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"org_id":            orgPtr,
		"four_eyes_enabled": enabled,
		"pending_count":     pending,
		"can_attest":        governanceCanAttest(sc, orgID, orgPtr),
		"principal_id":      principalID,
	})
}

type fenceEvaluateBody struct {
	OrgID                   string   `json:"org_id,omitempty"`
	RequestedDataRegion     string   `json:"requested_data_region"`
	DataRegion              string   `json:"data_region"`
	BAACovered              bool     `json:"baa_covered"`
	RequireBAA              bool     `json:"require_baa"`
	ZDRVerified             bool     `json:"zdr_verified"`
	RequireZDR              bool     `json:"require_zdr"`
	ModelName               string   `json:"model_name"`
	TargetURL               string   `json:"target_url"`
	HasCookieHeader         bool     `json:"has_cookie_header"`
	DomicileJurisdiction    string   `json:"domicile_jurisdiction"`
	RestrictedJurisdictions []string `json:"restricted_jurisdictions"`
	LicenseClass            string   `json:"license_class"`
	AllowedLicenseClasses   []string `json:"allowed_license_classes"`
	Environment             string   `json:"environment"`
}

func (s *Server) handleEvaluateGovernanceFence(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var body fenceEvaluateBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &body) {
		return
	}
	orgID, _, scopeOK := s.resolveChangeRequestScope(w, r, sc)
	if !scopeOK {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionPolicyRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	dec := policyengine.EvaluateGovernanceFence(policyengine.GovernanceFenceInput{
		RequestedDataRegion:     body.RequestedDataRegion,
		DataRegion:              body.DataRegion,
		BAACovered:              body.BAACovered,
		RequireBAA:              body.RequireBAA,
		ZDRVerified:             body.ZDRVerified,
		RequireZDR:              body.RequireZDR,
		ModelName:               body.ModelName,
		TargetURL:               body.TargetURL,
		HasCookieHeader:         body.HasCookieHeader,
		DomicileJurisdiction:    body.DomicileJurisdiction,
		RestrictedJurisdictions: body.RestrictedJurisdictions,
		LicenseClass:            body.LicenseClass,
		AllowedLicenseClasses:   body.AllowedLicenseClasses,
		Environment:             body.Environment,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"allowed":              dec.Allowed,
		"code":                 dec.Code,
		"http_status":          dec.HTTPStatus,
		"clause":               dec.Clause,
		"reason":               dec.Reason,
		"resolved_data_region": dec.ResolvedDataRegion,
		"inject_store_false":   dec.InjectStoreFalse,
	})
}

type complianceAttestationBody struct {
	OrgID               string `json:"org_id,omitempty"`
	BAACovered          *bool  `json:"baa_covered,omitempty"`
	UpstreamZDRVerified *bool  `json:"upstream_zdr_verified,omitempty"`
}

func (s *Server) handleComplianceAttestation(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	connectionID := strings.TrimSpace(r.PathValue("connectionId"))
	if connectionID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "connection not found", false, nil)
		return
	}
	var body complianceAttestationBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &body) {
		return
	}
	if body.BAACovered == nil && body.UpstreamZDRVerified == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "baa_covered or upstream_zdr_verified is required", false, nil)
		return
	}
	orgID, orgPtr, scopeOK := s.resolveChangeRequestScope(w, r, sc)
	if !scopeOK {
		return
	}
	// BR-069-03: BAA/ZDR attestation is ORG_OWNER / SECURITY_REVIEWER
	// (or instance OPERATOR) only — enforced server-side regardless of
	// any Console control state.
	if !governanceCanAttest(sc, orgID, orgPtr) {
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "compliance attestation requires ORG_OWNER or SECURITY_REVIEWER role", false, nil)
		return
	}

	now := s.nowMs()
	var (
		outBAA, outZDR bool
		outVersion     int64
		found          bool
	)
	applyUpdate := func(tx *sql.Tx) error {
		var curBAA, curZDR port.FlexBool
		var curVersion int64
		var q string
		var args []any
		if orgPtr != nil {
			q = s.rebind(`SELECT baa_covered, upstream_zdr_verified, version FROM provider_connections WHERE id = ? AND org_id = ?`)
			args = []any{connectionID, orgID}
		} else {
			q = s.rebind(`SELECT baa_covered, upstream_zdr_verified, version FROM provider_connections WHERE id = ? AND org_id IS NULL`)
			args = []any{connectionID}
		}
		if err := tx.QueryRowContext(r.Context(), q, args...).Scan(&curBAA, &curZDR, &curVersion); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		found = true
		outBAA, outZDR = bool(curBAA), bool(curZDR)
		var sets []string
		var setArgs []any
		if body.BAACovered != nil {
			sets = append(sets, "baa_covered = ?")
			setArgs = append(setArgs, port.BoolVal(s.dialect, *body.BAACovered))
			outBAA = *body.BAACovered
		}
		if body.UpstreamZDRVerified != nil {
			sets = append(sets, "upstream_zdr_verified = ?")
			setArgs = append(setArgs, port.BoolVal(s.dialect, *body.UpstreamZDRVerified))
			outZDR = *body.UpstreamZDRVerified
		}
		sets = append(sets, "version = version + 1", "updated_at_ms = ?")
		setArgs = append(setArgs, now)
		var uq string
		if orgPtr != nil {
			uq = s.rebind(`UPDATE provider_connections SET ` + strings.Join(sets, ", ") + ` WHERE id = ? AND org_id = ? AND version = ?`)
			setArgs = append(setArgs, connectionID, orgID, curVersion)
		} else {
			uq = s.rebind(`UPDATE provider_connections SET ` + strings.Join(sets, ", ") + ` WHERE id = ? AND org_id IS NULL AND version = ?`)
			setArgs = append(setArgs, connectionID, curVersion)
		}
		res, err := tx.ExecContext(r.Context(), uq, setArgs...)
		if err != nil {
			return err
		}
		aff, _ := res.RowsAffected()
		if aff == 0 {
			found = false
			return nil
		}
		outVersion = curVersion + 1
		audID, aerr := idgen.New(idgen.PrefixAudit)
		if aerr != nil {
			return aerr
		}
		meta, _ := json.Marshal(map[string]any{
			"baa_covered":           outBAA,
			"upstream_zdr_verified": outZDR,
		})
		if aerr := s.txAudit.AppendTx(r.Context(), tx, port.AuditEvent{
			ID:           audID,
			CreatedAtMs:  now,
			OrgID:        orgPtr,
			ActorKind:    "PRINCIPAL",
			ActorID:      sc.Actor.PrincipalID,
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "connection.compliance_attested",
			TargetType:   "provider_connection",
			TargetID:     connectionID,
			RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
			MetadataJSON: string(meta),
		}); aerr != nil {
			return aerr
		}
		return nil
	}

	var txErr error
	if orgPtr != nil {
		txErr = s.withOrgTx(r.Context(), orgID, applyUpdate)
	} else {
		txErr = s.withOperatorTx(r.Context(), applyUpdate)
	}
	if txErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording compliance attestation", true, nil)
		return
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "connection not found", false, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(outVersion))
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_id":         connectionID,
		"baa_covered":           outBAA,
		"upstream_zdr_verified": outZDR,
		"version":               outVersion,
	})
}
