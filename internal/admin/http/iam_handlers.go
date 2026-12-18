// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0059 handlers (FEAT-060/065/066/067): local MFA enrollment/verify,
// scoped PAT/SAK tokens, service accounts, enterprises, org units,
// organization patch/suspend, and virtual-key suspend/delete. Routes are
// registered in server.go; every route here is present in the frozen
// target OpenAPI contract.

func writeIAMError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrPrivilegeEscalationDenied):
		writeErrorEnvelope(w, r, http.StatusForbidden, "privilege_escalation_denied", "permission_error", "requested scopes exceed the token owner grants", false, nil)
	case errors.Is(err, auth.ErrTTLExceedsCeiling):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "ttl_exceeds_ceiling", "invalid_request_error", "token TTL exceeds the 365 day ceiling", false, nil)
	case errors.Is(err, auth.ErrTokenCIDRDenied):
		writeErrorEnvelope(w, r, http.StatusForbidden, "token_cidr_denied", "permission_error", "source IP is outside the token CIDR allowlist", false, nil)
	case errors.Is(err, auth.ErrTokenRevoked):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "credential_revoked_irreversible", "authentication_error", "credential has been revoked and cannot be used again", false, nil)
	case errors.Is(err, auth.ErrTokenExpired):
		writeErrorEnvelope(w, r, http.StatusConflict, "credential_expired_non_renewable", "permission_error", "credential has expired and cannot be renewed", false, nil)
	case errors.Is(err, auth.ErrMFANotConfigured):
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "mfa_not_configured", "upstream_error", "MFA is not configured on this deployment", true, nil)
	case errors.Is(err, auth.ErrMFAInvalidCode):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_mfa_code", "authentication_error", "MFA code is invalid or already used", false, nil)
	case errors.Is(err, auth.ErrWebAuthnChallengeInvalid):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "webauthn_challenge_invalid", "authentication_error", "WebAuthn challenge is invalid or expired", false, nil)
	case errors.Is(err, auth.ErrWebAuthnUnsupported):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "webauthn_unsupported", "invalid_request_error", "WebAuthn attestation format is not supported", false, nil)
	case errors.Is(err, auth.ErrWebAuthnVerification):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "webauthn_verification_failed", "authentication_error", "WebAuthn verification failed", false, nil)
	case errors.Is(err, auth.ErrHierarchyCycle):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "hierarchy_cycle_detected", "invalid_request_error", "org unit hierarchy cycle detected", false, nil)
	case errors.Is(err, auth.ErrMaxHierarchyDepth):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "max_hierarchy_depth_exceeded", "invalid_request_error", "org unit hierarchy exceeds the maximum depth of 6", false, nil)
	case errors.Is(err, auth.ErrLastOrgOwnerProtected):
		writeErrorEnvelope(w, r, http.StatusConflict, "last_org_owner_protected", "conflict_error", "the last organization owner cannot be removed", false, nil)
	case errors.Is(err, auth.ErrOrgResourceInUse):
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_in_use", "conflict_error", "resource is still referenced by other resources", false, nil)
	case errors.Is(err, auth.ErrPrincipalInactive):
		writeErrorEnvelope(w, r, http.StatusForbidden, "principal_inactive", "permission_error", "principal is suspended or disabled", false, nil)
	case errors.Is(err, auth.ErrTokenNotFound), errors.Is(err, auth.ErrSessionNotFound),
		errors.Is(err, auth.ErrMFAEnrollmentGone), errors.Is(err, auth.ErrEnterpriseNotFound),
		errors.Is(err, auth.ErrOrgUnitNotFound), errors.Is(err, port.ErrNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
	case errors.Is(err, port.ErrAlreadyExists):
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "resource already exists", false, nil)
	case errors.Is(err, port.ErrInvalidInput):
		if strings.Contains(err.Error(), "invalid CIDR") {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_cidr", "invalid_request_error", "cidr_allowlist contains an invalid CIDR", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "operation failed", true, nil)
	}
}

// sessionOrgPtr returns the actor's session org (nil for SYSTEM operators).
func sessionOrgPtr(sc *authSessionContext) *string {
	if sc == nil || sc.Actor == nil || sc.Actor.SessionOrgID == nil {
		return nil
	}
	v := *sc.Actor.SessionOrgID
	return &v
}

// requireCookiePlane confines MFA management to browser sessions (bearer
// PAT/SAK actors have no admin session to step up).
func requireCookiePlane(w http.ResponseWriter, r *http.Request, sc *authSessionContext) bool {
	if sc.Actor != nil && sc.Actor.CredentialPlane == rbac.CredentialPlaneAdminService {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "MFA management requires an admin browser session", false, nil)
		return false
	}
	return true
}

// requireStepUp enforces fresh (<= 900s) MFA step-up for destructive actions.
func (s *Server) requireStepUp(w http.ResponseWriter, r *http.Request, sc *authSessionContext) bool {
	info := &auth.SessionInfo{MFAVerified: sc.MFAVerified, MFAVerifiedAtMs: sc.MFAVerifiedAtMs}
	// Stateless step-up token presented by split-plane callers also counts.
	token := strings.TrimSpace(r.Header.Get("X-Tanpopo-Step-Up-Token"))
	if token != "" && sc.SessionID != "" &&
		s.auth.VerifyStepUpToken(token, sc.Actor.PrincipalID, sc.SessionID, s.nowMs()) {
		return true
	}
	if err := auth.RequireStepUp(info, s.nowMs()); err != nil {
		writeErrorEnvelope(w, r, http.StatusForbidden, "mfa_step_up_required", "permission_error", "fresh MFA step-up proof is required for this operation", false, nil)
		return false
	}
	return true
}

// webauthnRPContext resolves the WebAuthn RP ID and expected origin.
// A configured RP ID (TANPOPO_WEBAUTHN_RP_ID) pins the RP; otherwise the
// request host is used (dev fallback). When an origin allowlist is
// configured (TANPOPO_WEBAUTHN_ORIGINS), the expected origin is the
// request Origin only if allowlisted — otherwise empty, which the
// verifier rejects fail-closed. Without an allowlist the Origin header
// (or scheme://host) is used.
func (s *Server) webauthnRPContext(r *http.Request) (rpID, origin string) {
	host := strings.TrimSpace(r.Host)
	rpID = strings.TrimSpace(s.webauthnRPID)
	if rpID == "" {
		rpID = host
		if h, _, err := splitHostPortMaybe(host); err == nil && h != "" {
			rpID = h
		}
	}
	reqOrigin := strings.TrimSpace(r.Header.Get("Origin"))
	if len(s.webauthnOrigins) > 0 {
		for _, allowed := range s.webauthnOrigins {
			if reqOrigin != "" && reqOrigin == allowed {
				return rpID, reqOrigin
			}
		}
		return rpID, ""
	}
	origin = reqOrigin
	if origin == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		origin = scheme + "://" + host
	}
	return rpID, origin
}

func splitHostPortMaybe(host string) (string, string, error) {
	// Avoids importing net solely for host parsing in this file.
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host[:i], "]") {
		return host[:i], host[i+1:], nil
	}
	return host, "", nil
}

// requireFactorManagementProof fences factor replacement/rotation behind
// fresh step-up once any verified factor exists (H1: a password-only gated
// session must not be able to replace the victim's factors). First-ever
// enrollment (no verified factor) stays reachable from a gated session.
func (s *Server) requireFactorManagementProof(w http.ResponseWriter, r *http.Request, sc *authSessionContext) bool {
	list, err := s.auth.ListMFAEnrollments(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc))
	if err != nil {
		writeIAMError(w, r, err)
		return false
	}
	for i := range list {
		if list[i].Verified {
			return s.requireStepUp(w, r, sc)
		}
	}
	return true
}

// iamAuthorizeSelf runs the standard authenticate + SessionSelf authorize
// pair used by self-service MFA handlers.
func (s *Server) iamAuthorizeSelf(w http.ResponseWriter, r *http.Request) (*authSessionContext, bool) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return nil, false
	}
	if !s.authorize(w, r, sc, rbac.ActionSessionSelf, rbac.TargetScope{OrgID: sc.OrgID}) {
		return nil, false
	}
	if !requireCookiePlane(w, r, sc) {
		return nil, false
	}
	return sc, true
}

// --- MFA (FEAT-060) ---

type mfaEnrollRequest struct {
	FactorKind string `json:"factor_kind"`
	Label      string `json:"label,omitempty"`
}

func (s *Server) handleMFAEnroll(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	var req mfaEnrollRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if !s.requireFactorManagementProof(w, r, sc) {
		return
	}
	orgID := sessionOrgPtr(sc)
	switch strings.ToUpper(strings.TrimSpace(req.FactorKind)) {
	case auth.FactorTOTP:
		start, err := s.auth.EnrollTOTP(r.Context(), sc.Actor.PrincipalID, orgID, req.Label)
		if err != nil {
			writeIAMError(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, start)
	case auth.FactorRecovery:
		issue, err := s.auth.GenerateRecoveryCodes(r.Context(), sc.Actor.PrincipalID, orgID)
		if err != nil {
			writeIAMError(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, issue)
	case auth.FactorWebAuthn:
		rpID, _ := s.webauthnRPContext(r)
		opts, err := s.auth.WebAuthnRegisterOptionsFor(r.Context(), sc.Actor.PrincipalID, orgID, sc.SessionID, rpID, req.Label)
		if err != nil {
			writeIAMError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, opts)
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "factor_kind must be TOTP_SHA1, WEBAUTHN_PASSKEY, or RECOVERY_CODE_SET", false, nil)
	}
}

func (s *Server) handleMFAListEnrollments(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	list, err := s.auth.ListMFAEnrollments(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc))
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enrollments": list})
}

func (s *Server) handleMFARevokeEnrollment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	enrollmentID := strings.TrimSpace(r.PathValue("enrollmentId"))
	if enrollmentID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "enrollmentId path parameter is required", false, nil)
		return
	}
	orgID := sessionOrgPtr(sc)
	// Step-up required to retire ANY verified factor (including the sole
	// factor: a password-only session must never silently disarm MFA);
	// unverified enrollments (mid-flow cleanup) stay reachable.
	list, err := s.auth.ListMFAEnrollments(r.Context(), sc.Actor.PrincipalID, orgID)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	var target *auth.MFAEnrollmentView
	for i := range list {
		if list[i].ID == enrollmentID {
			target = &list[i]
		}
	}
	if target == nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "MFA enrollment not found", false, nil)
		return
	}
	if target.Verified {
		if !s.requireStepUp(w, r, sc) {
			return
		}
	}
	if err := s.auth.RevokeMFAEnrollment(r.Context(), sc.Actor.PrincipalID, orgID, enrollmentID); err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": enrollmentID, "revoked": true})
}

type mfaVerifyRequest struct {
	FactorKind string `json:"factor_kind"`
	Code       string `json:"code"`
}

func (s *Server) handleMFAVerify(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	var req mfaVerifyRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	factor := strings.ToUpper(strings.TrimSpace(req.FactorKind))
	if factor == auth.FactorTOTP || factor == auth.FactorRecovery {
		// An unverified TOTP enrollment completes enrollment on first proof.
		if factor == auth.FactorTOTP {
			if err := s.auth.VerifyTOTPEnrollment(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), req.Code); err == nil {
				// Enrollment completed; also stamp step-up for this session.
				result, serr := s.auth.AssertMFAForStepUp(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), sc.SessionID, auth.FactorTOTP, req.Code)
				if serr == nil {
					writeJSON(w, http.StatusOK, result)
					return
				}
				// Counter now consumed by the enrollment proof: mint step-up
				// directly (the enrollment itself was the assertion).
				token, exp, merr := s.auth.MintStepUpToken(sc.Actor.PrincipalID, sc.SessionID, s.nowMs())
				if merr == nil {
					_ = s.auth.MarkStepUp(r.Context(), sc.SessionID, sessionOrgPtr(sc))
					writeJSON(w, http.StatusOK, &auth.StepUpResult{StepUpToken: token, StepUpExpiresAtMs: exp, SessionID: sc.SessionID})
					return
				}
				writeIAMError(w, r, serr)
				return
			}
		}
		result, err := s.auth.AssertMFAForStepUp(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), sc.SessionID, factor, req.Code)
		if err != nil {
			writeIAMError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
		return
	}
	writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "factor_kind must be TOTP_SHA1 or RECOVERY_CODE_SET for code verification; use the WebAuthn assert endpoints for passkeys", false, nil)
}

func (s *Server) handleWebAuthnRegisterOptions(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	if !s.requireFactorManagementProof(w, r, sc) {
		return
	}
	rpID, _ := s.webauthnRPContext(r)
	opts, err := s.auth.WebAuthnRegisterOptionsFor(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), sc.SessionID, rpID, "")
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

type webAuthnRegisterVerifyRequest struct {
	Label             string `json:"label,omitempty"`
	AttestationObject string `json:"attestation_object"`
	ClientDataJSON    string `json:"client_data_json"`
}

func (s *Server) handleWebAuthnRegisterVerify(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	var req webAuthnRegisterVerifyRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if !s.requireFactorManagementProof(w, r, sc) {
		return
	}
	rpID, origin := s.webauthnRPContext(r)
	view, err := s.auth.RegisterWebAuthn(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), sc.SessionID, rpID, origin, req.Label, auth.WebAuthnAttestation{
		AttestationObject: req.AttestationObject,
		ClientDataJSON:    req.ClientDataJSON,
	})
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleWebAuthnAssertOptions(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	rpID, _ := s.webauthnRPContext(r)
	opts, err := s.auth.WebAuthnAssertOptionsFor(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), sc.SessionID, rpID)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

type webAuthnAssertVerifyRequest struct {
	CredentialID      string `json:"credential_id"`
	AuthenticatorData string `json:"authenticator_data"`
	ClientDataJSON    string `json:"client_data_json"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"user_handle,omitempty"`
}

func (s *Server) handleWebAuthnAssertVerify(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.iamAuthorizeSelf(w, r)
	if !ok {
		return
	}
	var req webAuthnAssertVerifyRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	rpID, origin := s.webauthnRPContext(r)
	result, err := s.auth.AssertWebAuthn(r.Context(), sc.Actor.PrincipalID, sessionOrgPtr(sc), sc.SessionID, rpID, origin, auth.WebAuthnAssertion{
		CredentialID:      req.CredentialID,
		AuthenticatorData: req.AuthenticatorData,
		ClientDataJSON:    req.ClientDataJSON,
		Signature:         req.Signature,
		UserHandle:        req.UserHandle,
	})
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// --- Scoped admin tokens (FEAT-065) ---

type createTokenRequest struct {
	TokenKind        string   `json:"token_kind"`
	Name             string   `json:"name"`
	OwnerPrincipalID string   `json:"owner_principal_id,omitempty"`
	ScopedRoles      []string `json:"scoped_roles"`
	ScopedProjectIDs []string `json:"scoped_project_ids"`
	CIDRAllowlist    []string `json:"cidr_allowlist"`
	TTLSeconds       int64    `json:"ttl_seconds,omitempty"`
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionTokenRead, rbac.TargetScope{OrgID: sc.OrgID}) {
		return
	}
	ownerFilter := strings.TrimSpace(r.URL.Query().Get("principal_id"))
	list, err := s.auth.ListTokens(r.Context(), sc.Actor, ownerFilter)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": list})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createTokenRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	kind := strings.ToUpper(strings.TrimSpace(req.TokenKind))
	if kind != auth.TokenKindPAT && kind != auth.TokenKindSAK {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "token_kind must be PAT or SAK", false, nil)
		return
	}
	targetOrg := sc.OrgID
	if kind == auth.TokenKindSAK {
		// Authorize against the requested target org (operator cross-org
		// allowed; org actors confined by Authorize + service org fence).
		if reqOrg := requestedTargetOrgID(r); reqOrg != "" {
			targetOrg = reqOrg
		}
	}
	if !s.authorize(w, r, sc, rbac.ActionTokenWrite, rbac.TargetScope{OrgID: targetOrg}) {
		return
	}
	// Minting requires a browser session with fresh step-up: a leaked
	// token:write PAT must not mint a successor that survives revocation.
	if !requireCookiePlane(w, r, sc) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	var ttlMs int64
	if req.TTLSeconds > 0 {
		ttlMs = req.TTLSeconds * 1000
	}
	created, err := s.auth.CreateToken(r.Context(), auth.CreateTokenParams{
		Actor: sc.Actor, OwnerPrincipalID: req.OwnerPrincipalID, Kind: kind, Name: req.Name,
		ScopedRoles: req.ScopedRoles, ScopedProjectIDs: req.ScopedProjectIDs,
		CIDRs: req.CIDRAllowlist, TTLMs: ttlMs,
	})
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

type rotateTokenRequest struct {
	GraceSeconds int64 `json:"grace_seconds,omitempty"`
	TTLSeconds   int64 `json:"ttl_seconds,omitempty"`
}

func (s *Server) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	tokenID := strings.TrimSpace(r.PathValue("tokenId"))
	var req rotateTokenRequest
	// Body is optional for rotate: an empty body proceeds, but a
	// present body must decode cleanly. Never rotate after the decode
	// helper has already rejected the request (no double response).
	rawBody, readErr := io.ReadAll(r.Body)
	if readErr != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading request body", false, nil)
		return
	}
	if len(bytes.TrimSpace(rawBody)) > 0 {
		r.Body = io.NopCloser(bytes.NewReader(rawBody))
		if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
			return
		}
	}
	if !s.authorize(w, r, sc, rbac.ActionTokenWrite, rbac.TargetScope{OrgID: sc.OrgID}) {
		return
	}
	// Rotation mints a successor credential: same cookie + step-up fence
	// as mint (a leaked token:write PAT must not rotate its way around
	// revocation of the original).
	if !requireCookiePlane(w, r, sc) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	var graceMs, ttlMs int64
	if req.GraceSeconds > 0 {
		graceMs = req.GraceSeconds * 1000
	}
	if req.TTLSeconds > 0 {
		ttlMs = req.TTLSeconds * 1000
	}
	created, err := s.auth.RotateToken(r.Context(), sc.Actor, tokenID, graceMs, ttlMs)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionTokenWrite, rbac.TargetScope{OrgID: sc.OrgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	rec, err := s.auth.RevokeToken(r.Context(), sc.Actor, strings.TrimSpace(r.PathValue("tokenId")))
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// --- Service accounts (FEAT-065) ---

type serviceAccountDTO struct {
	ID          string   `json:"id"`
	OrgID       *string  `json:"org_id"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Status      string   `json:"status"`
	Roles       []string `json:"roles"`
	CreatedAtMs int64    `json:"created_at_ms"`
	UpdatedAtMs int64    `json:"updated_at_ms"`
}

type createServiceAccountRequest struct {
	OrgID            string   `json:"org_id,omitempty"`
	Name             string   `json:"name"`
	DisplayName      string   `json:"display_name,omitempty"`
	ScopedRoles      []string `json:"scoped_roles"`
	ScopedProjectIDs []string `json:"scoped_project_ids"`
}

func (s *Server) loadServiceAccount(w http.ResponseWriter, r *http.Request, orgID, accountID string) (*serviceAccountDTO, bool) {
	var dto serviceAccountDTO
	var orgNS sql.NullString
	var displayNS sql.NullString
	q := s.rebind(`SELECT id, org_id, kind, email_or_sub, COALESCE(display_name,''), status, created_at_ms, updated_at_ms
		FROM principals WHERE id = ? AND org_id = ? AND kind = 'ADMIN_SERVICE_TOKEN'`)
	err := s.db.QueryRowContext(r.Context(), q, accountID, orgID).Scan(
		&dto.ID, &orgNS, &dto.Kind, &dto.Name, &displayNS, &dto.Status, &dto.CreatedAtMs, &dto.UpdatedAtMs)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "service account not found", false, nil)
			return nil, false
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading service account", true, nil)
		return nil, false
	}
	if orgNS.Valid {
		v := orgNS.String
		dto.OrgID = &v
	}
	dto.DisplayName = displayNS.String
	roleNames, _, _, berr := s.loadMemberBindingDetails(r.Context(), orgID, accountID)
	if berr == nil {
		seen := map[string]bool{}
		for _, rn := range roleNames {
			if !seen[rn] {
				seen[rn] = true
				dto.Roles = append(dto.Roles, rn)
			}
		}
	}
	if dto.Roles == nil {
		dto.Roles = []string{}
	}
	return &dto, true
}

func (s *Server) handleCreateServiceAccount(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createServiceAccountRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if strings.TrimSpace(req.OrgID) != "" && req.OrgID != orgID {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "org_id in body does not match the target organization", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "name is required", false, nil)
		return
	}
	// Pre-validate every binding before creating the principal so a late
	// BindRole failure cannot leave an orphaned ACTIVE service principal.
	roles := make([]string, 0, len(req.ScopedRoles))
	for _, role := range req.ScopedRoles {
		role = strings.TrimSpace(role)
		if !rbac.IsValidRole(role) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "scoped_roles contains an invalid role", false, nil)
			return
		}
		if role == rbac.RoleOperator {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "OPERATOR cannot be bound via service-account create", false, nil)
			return
		}
		roles = append(roles, role)
	}
	projectIDs := make([]string, 0, len(req.ScopedProjectIDs))
	for _, pid := range req.ScopedProjectIDs {
		pid = strings.TrimSpace(pid)
		if pid == "" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "scoped_project_ids must not contain empty entries", false, nil)
			return
		}
		projectIDs = append(projectIDs, pid)
	}
	prc, err := s.auth.CreatePrincipal(r.Context(), auth.CreatePrincipalParams{
		OrgID: &orgID, Kind: auth.PrincipalKindAdminServiceToken, EmailOrSub: name,
	})
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	// Bind scoped roles (project-scoped when project IDs are supplied).
	// On any late failure, compensate by disabling the fresh principal.
	bindFailed := func(err error) {
		if cerr := s.auth.DisablePrincipal(r.Context(), orgID, prc.ID); cerr != nil {
			// Compensation failure must stay visible: an orphaned ACTIVE
			// service principal may remain and needs operator attention.
			s.emitSecurityAudit(r.Context(), sc, "service_account.create_compensation_failed", map[string]any{
				"account_id": prc.ID, "error": cerr.Error(),
			})
		}
		writeIAMError(w, r, err)
	}
	for _, role := range roles {
		if len(projectIDs) > 0 && role != rbac.RoleOrgOwner {
			for _, pid := range projectIDs {
				if _, err := s.auth.BindRole(r.Context(), auth.BindRoleParams{
					OrgID: &orgID, PrincipalID: prc.ID, ScopeType: rbac.ScopeProject, ScopeID: pid, RoleName: role,
				}); err != nil {
					bindFailed(err)
					return
				}
			}
			continue
		}
		if _, err := s.auth.BindRole(r.Context(), auth.BindRoleParams{
			OrgID: &orgID, PrincipalID: prc.ID, ScopeType: rbac.ScopeOrg, ScopeID: orgID, RoleName: role,
		}); err != nil {
			bindFailed(err)
			return
		}
	}
	if dto, ok3 := s.loadServiceAccount(w, r, orgID, prc.ID); ok3 {
		writeJSON(w, http.StatusCreated, dto)
	}
}

func (s *Server) handleListServiceAccounts(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	q := s.rebind(`SELECT id FROM principals WHERE org_id = ? AND kind = 'ADMIN_SERVICE_TOKEN' ORDER BY created_at_ms ASC, id ASC LIMIT 200`)
	rows, err := s.db.QueryContext(r.Context(), q, orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing service accounts", true, nil)
		return
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing service accounts", true, nil)
			return
		}
		ids = append(ids, id)
	}
	out := []serviceAccountDTO{}
	for _, id := range ids {
		if dto, ok3 := s.loadServiceAccount(w, r, orgID, id); ok3 {
			out = append(out, *dto)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"service_accounts": out})
}

func (s *Server) handleGetServiceAccount(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	dto, ok3 := s.loadServiceAccount(w, r, orgID, strings.TrimSpace(r.PathValue("accountId")))
	if !ok3 {
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

type patchServiceAccountRequest struct {
	DisplayName string  `json:"display_name,omitempty"`
	Status      *string `json:"status,omitempty"`
}

func (s *Server) handlePatchServiceAccount(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req patchServiceAccountRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	dto, ok3 := s.loadServiceAccount(w, r, orgID, accountID)
	if !ok3 {
		return
	}
	_ = dto
	set := []string{"version = version + 1", "updated_at_ms = ?"}
	args := []any{s.nowMs()}
	if strings.TrimSpace(req.DisplayName) != "" {
		set = append(set, "display_name = ?")
		args = append(args, strings.TrimSpace(req.DisplayName))
	}
	if req.Status != nil {
		if *req.Status != "ACTIVE" && *req.Status != "SUSPENDED" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "status must be ACTIVE or SUSPENDED", false, nil)
			return
		}
		set = append(set, "status = ?")
		args = append(args, *req.Status)
	}
	q := s.rebind(`UPDATE principals SET ` + strings.Join(set, ", ") + ` WHERE id = ? AND org_id = ? AND kind = 'ADMIN_SERVICE_TOKEN'`)
	args = append(args, accountID, orgID)
	if _, err := s.db.ExecContext(r.Context(), q, args...); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating service account", true, nil)
		return
	}
	out, ok4 := s.loadServiceAccount(w, r, orgID, accountID)
	if !ok4 {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteServiceAccount(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	if _, ok3 := s.loadServiceAccount(w, r, orgID, accountID); !ok3 {
		return
	}
	// Revoke owned SAKs first (witness-recorded), then disable the principal.
	// Failures are audited (never silent): a disabled owner fails token
	// verification regardless, but a skipped revoke must stay visible.
	tokens, err := s.auth.ListTokens(r.Context(), sc.Actor, accountID)
	if err != nil {
		s.emitSecurityAudit(r.Context(), sc, "service_account.delete_token_list_failed", map[string]any{
			"account_id": accountID, "error": err.Error(),
		})
	}
	for _, tok := range tokens {
		if tok.Kind == auth.TokenKindSAK && tok.State != auth.TokenStateRevoked {
			if _, rerr := s.auth.RevokeToken(r.Context(), sc.Actor, tok.ID); rerr != nil {
				s.emitSecurityAudit(r.Context(), sc, "service_account.delete_token_revoke_failed", map[string]any{
					"account_id": accountID, "token_id": tok.ID, "error": rerr.Error(),
				})
			}
		}
	}
	q := s.rebind(`UPDATE principals SET status = 'DISABLED', version = version + 1, updated_at_ms = ? WHERE id = ? AND org_id = ?`)
	if _, err := s.db.ExecContext(r.Context(), q, s.nowMs(), accountID, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting service account", true, nil)
		return
	}
	out, ok4 := s.loadServiceAccount(w, r, orgID, accountID)
	if !ok4 {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type createServiceAccountKeyRequest struct {
	Name             string   `json:"name,omitempty"`
	ScopedRoles      []string `json:"scoped_roles"`
	ScopedProjectIDs []string `json:"scoped_project_ids"`
	CIDRAllowlist    []string `json:"cidr_allowlist"`
	TTLSeconds       int64    `json:"ttl_seconds,omitempty"`
}

func (s *Server) handleCreateServiceAccountKey(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createServiceAccountKeyRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	// Minting a successor SAK gets the same cookie-plane + step-up fence
	// as /tokens mint/rotate: a leaked service_account:write PAT must not
	// mint a key that survives revocation.
	if !requireCookiePlane(w, r, sc) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	dto, ok3 := s.loadServiceAccount(w, r, orgID, accountID)
	if !ok3 {
		return
	}
	roles := req.ScopedRoles
	if len(roles) == 0 {
		roles = dto.Roles
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = dto.Name + "-key"
	}
	var ttlMs int64
	if req.TTLSeconds > 0 {
		ttlMs = req.TTLSeconds * 1000
	}
	created, err := s.auth.CreateToken(r.Context(), auth.CreateTokenParams{
		Actor: sc.Actor, OwnerPrincipalID: accountID, Kind: auth.TokenKindSAK, Name: name,
		ScopedRoles: roles, ScopedProjectIDs: req.ScopedProjectIDs,
		CIDRs: req.CIDRAllowlist, TTLMs: ttlMs,
	})
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleDeleteServiceAccountKey(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionServiceAccountWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	keyID := strings.TrimSpace(r.PathValue("keyId"))
	if _, ok3 := s.loadServiceAccount(w, r, orgID, accountID); !ok3 {
		return
	}
	tokens, err := s.auth.ListTokens(r.Context(), sc.Actor, accountID)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	found := false
	for _, tok := range tokens {
		if tok.ID == keyID {
			found = true
		}
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "service account key not found", false, nil)
		return
	}
	rec, err := s.auth.RevokeToken(r.Context(), sc.Actor, keyID)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// --- Enterprises (FEAT-066, SYSTEM plane) ---

type createEnterpriseRequest struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	Domicile    string `json:"domicile_jurisdiction,omitempty"`
}

func (s *Server) handleListEnterprises(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionEnterpriseRead, rbac.TargetScope{}) {
		return
	}
	list, err := s.auth.ListEnterprises(r.Context())
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enterprises": list})
}

func (s *Server) handleCreateEnterprise(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createEnterpriseRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionEnterpriseWrite, rbac.TargetScope{}) {
		return
	}
	rec, err := s.auth.CreateEnterprise(r.Context(), req.Slug, req.DisplayName, req.Domicile)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleGetEnterprise(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionEnterpriseRead, rbac.TargetScope{}) {
		return
	}
	rec, err := s.auth.GetEnterprise(r.Context(), strings.TrimSpace(r.PathValue("enterpriseId")))
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

type patchEnterpriseRequest struct {
	DisplayName *string `json:"display_name,omitempty"`
	Domicile    *string `json:"domicile_jurisdiction,omitempty"`
	Status      *string `json:"status,omitempty"`
}

func (s *Server) handlePatchEnterprise(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req patchEnterpriseRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionEnterpriseWrite, rbac.TargetScope{}) {
		return
	}
	rec, err := s.auth.UpdateEnterprise(r.Context(), strings.TrimSpace(r.PathValue("enterpriseId")), req.DisplayName, req.Domicile, req.Status)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDeleteEnterprise(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionEnterpriseWrite, rbac.TargetScope{}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	if err := s.auth.DeleteEnterprise(r.Context(), strings.TrimSpace(r.PathValue("enterpriseId"))); err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// --- Org units (FEAT-066) ---

type createOrgUnitRequest struct {
	OrgID           string  `json:"org_id,omitempty"`
	ParentOrgUnitID *string `json:"parent_org_unit_id,omitempty"`
	Slug            string  `json:"slug"`
	DisplayName     string  `json:"display_name"`
}

func (s *Server) handleCreateOrgUnit(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createOrgUnitRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOrgUnitWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	rec, err := s.auth.CreateOrgUnit(r.Context(), orgID, req.ParentOrgUnitID, req.Slug, req.DisplayName)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleListOrgUnits(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOrgUnitRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	list, err := s.auth.ListOrgUnits(r.Context(), orgID)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"org_units": list})
}

func (s *Server) handleGetOrgUnit(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOrgUnitRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	rec, err := s.auth.GetOrgUnit(r.Context(), orgID, strings.TrimSpace(r.PathValue("orgUnitId")))
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handlePatchOrgUnit(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOrgUnitWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	// Presence-aware decode: parent_org_unit_id null = move to root,
	// absent = unchanged (tri-state via raw map).
	var raw map[string]json.RawMessage
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &raw) {
		return
	}
	// Strict presence-aware validation: malformed or empty field values
	// are rejected (400), never silently ignored.
	var displayName, slug, status *string
	if v, present := raw["display_name"]; present {
		var s2 string
		if err := json.Unmarshal(v, &s2); err != nil || strings.TrimSpace(s2) == "" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "display_name must be a non-empty string", false, nil)
			return
		}
		displayName = &s2
	}
	if v, present := raw["slug"]; present {
		var s2 string
		if err := json.Unmarshal(v, &s2); err != nil || strings.TrimSpace(s2) == "" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "slug must be a non-empty string", false, nil)
			return
		}
		slug = &s2
	}
	if v, present := raw["status"]; present {
		var s2 string
		if err := json.Unmarshal(v, &s2); err != nil || (strings.TrimSpace(s2) != "ACTIVE" && strings.TrimSpace(s2) != "SUSPENDED") {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "status must be ACTIVE or SUSPENDED", false, nil)
			return
		}
		status = &s2
	}
	var parentID **string
	if v, present := raw["parent_org_unit_id"]; present {
		if string(v) == "null" {
			var none *string
			parentID = &none
		} else {
			var s2 string
			if err := json.Unmarshal(v, &s2); err != nil || strings.TrimSpace(s2) == "" {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "parent_org_unit_id must be a non-empty string or null", false, nil)
				return
			}
			sp := &s2
			parentID = &sp
		}
	}
	rec, err := s.auth.UpdateOrgUnit(r.Context(), orgID, strings.TrimSpace(r.PathValue("orgUnitId")), displayName, slug, parentID, status)
	if err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDeleteOrgUnit(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOrgUnitWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	if err := s.auth.DeleteOrgUnit(r.Context(), orgID, strings.TrimSpace(r.PathValue("orgUnitId"))); err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// --- Organizations patch/suspend (FEAT-066) ---

func (s *Server) handlePatchOrganization(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID := strings.TrimSpace(r.PathValue("orgId"))
	if !s.authorize(w, r, sc, rbac.ActionOrgDelete, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	var raw map[string]json.RawMessage
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &raw) {
		return
	}
	// Strict presence-aware validation: malformed or empty field values
	// are rejected (400), never silently ignored. The patch then applies
	// atomically in one service transaction.
	var displayName *string
	if v, present := raw["display_name"]; present {
		var name string
		if err := json.Unmarshal(v, &name); err != nil || strings.TrimSpace(name) == "" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "display_name must be a non-empty string", false, nil)
			return
		}
		name = strings.TrimSpace(name)
		displayName = &name
	}
	var enterpriseID **string
	if v, present := raw["enterprise_id"]; present {
		if string(v) == "null" {
			var none *string
			enterpriseID = &none
		} else {
			var eid string
			if err := json.Unmarshal(v, &eid); err != nil || strings.TrimSpace(eid) == "" {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "enterprise_id must be a non-empty string or null", false, nil)
				return
			}
			eid = strings.TrimSpace(eid)
			ep := &eid
			enterpriseID = &ep
		}
	}
	var status *string
	if v, present := raw["status"]; present {
		var st string
		if err := json.Unmarshal(v, &st); err != nil || (strings.TrimSpace(st) != "ACTIVE" && strings.TrimSpace(st) != "SUSPENDED") {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "status must be ACTIVE or SUSPENDED", false, nil)
			return
		}
		st = strings.TrimSpace(st)
		status = &st
	}
	if err := s.auth.PatchOrganization(r.Context(), orgID, displayName, enterpriseID, status); err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"org_id": orgID, "updated": true})
}

func (s *Server) handleSuspendOrganization(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID := strings.TrimSpace(r.PathValue("orgId"))
	if !s.authorize(w, r, sc, rbac.ActionOrgDelete, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	if err := s.auth.SetOrganizationStatus(r.Context(), orgID, "SUSPENDED"); err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"org_id": orgID, "status": "SUSPENDED"})
}

func (s *Server) handleResumeOrganization(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID := strings.TrimSpace(r.PathValue("orgId"))
	if !s.authorize(w, r, sc, rbac.ActionOrgDelete, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if err := s.auth.SetOrganizationStatus(r.Context(), orgID, "ACTIVE"); err != nil {
		writeIAMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"org_id": orgID, "status": "ACTIVE"})
}

// --- Virtual key suspend/delete (FEAT-067) ---

func (s *Server) handleSuspendVirtualKey(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionVKeyRevoke, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	keyID := strings.TrimSpace(r.PathValue("keyId"))
	expectedVersion, ok3 := requireIfMatch(w, r)
	if !ok3 {
		return
	}
	summary, err := s.vkeys.Suspend(r.Context(), orgID, keyID, expectedVersion)
	if err != nil {
		switch {
		case errors.Is(err, vkey.ErrSnapshotSyncFailed) && summary != nil:
			// Mutation committed; only the snapshot refresh lagged.
			// Mirror DELETE: report the committed summary, not a 500.
			w.Header().Set("X-Tanpopo-Snapshot-Sync", "pending")
			w.Header().Set("ETag", FormatETag(summary.Version))
			writeJSON(w, http.StatusOK, toVirtualKeySummaryDTO(summary))
			return
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "virtual key not found", false, nil)
		case errors.Is(err, port.ErrVersionConflict):
			if latest, gerr := s.vkeys.Get(r.Context(), orgID, keyID); gerr == nil {
				writeOptimisticConflict(w, r, latest.Version, toVirtualKeySummaryDTO(latest))
				return
			}
			writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "resource version conflict", true, nil)
		case errors.Is(err, vkey.ErrInvalidStateTransition), errors.Is(err, vkey.ErrAlreadyRevoked):
			writeErrorEnvelope(w, r, http.StatusConflict, "invalid_state_transition", "conflict_error", err.Error(), false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed suspending virtual key", true, nil)
		}
		return
	}
	w.Header().Set("ETag", FormatETag(summary.Version))
	writeJSON(w, http.StatusOK, toVirtualKeySummaryDTO(summary))
}

func (s *Server) handleDeleteVirtualKey(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok2 := s.resolveTargetOrgID(w, r, sc)
	if !ok2 {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionVKeyRevoke, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	keyID := strings.TrimSpace(r.PathValue("keyId"))
	if _, err := s.vkeys.Get(r.Context(), orgID, keyID); err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "virtual key not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading virtual key", true, nil)
		return
	}
	// If-Match is mandatory (428 when missing), matching suspend and the
	// other state-mutating vkey operations.
	expectedVersion, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	receipt, err := s.vkeys.RevokeWithReceipt(r.Context(), vkey.RevokeParams{
		OrgID: orgID, KeyID: keyID, ExpectedVersion: expectedVersion,
		Mode: vkey.RevokeModeStandard, ActorID: sc.Actor.PrincipalID,
	})
	if err != nil {
		switch {
		case errors.Is(err, vkey.ErrSnapshotSyncFailed) && receipt != nil:
			w.Header().Set("X-Tanpopo-Snapshot-Sync", "pending")
			w.Header().Set("ETag", FormatETag(receipt.Summary.Version))
			writeJSON(w, http.StatusOK, toVirtualKeySummaryDTO(receipt.Summary))
			return
		case errors.Is(err, port.ErrVersionConflict):
			if latest, gerr := s.vkeys.Get(r.Context(), orgID, keyID); gerr == nil {
				writeOptimisticConflict(w, r, latest.Version, toVirtualKeySummaryDTO(latest))
				return
			}
			writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "resource version conflict", true, nil)
		case errors.Is(err, vkey.ErrAlreadyRevoked), errors.Is(err, vkey.ErrInvalidStateTransition):
			writeErrorEnvelope(w, r, http.StatusConflict, "invalid_state_transition", "conflict_error", err.Error(), false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting virtual key", true, nil)
		}
		return
	}
	w.Header().Set("ETag", FormatETag(receipt.Summary.Version))
	writeJSON(w, http.StatusOK, toVirtualKeySummaryDTO(receipt.Summary))
}
