// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

// PAND-179 D-B: server side of the RFC 8628 CLI device-code flow
// (FEAT-118). POST /admin/v1/auth/device/authorize starts a grant,
// POST /admin/v1/auth/device/token polls it (RFC 8628 error
// shapes, matching the shipped CLI client), and the sanctioned
// POST /admin/v1/auth/device/approve records the authenticated
// user's decision (Tech Lead ruling
// 01a2d112-8c80-7634-8eb1-ad81607d50a3 on PAND-179).
//
// Grants live in a bounded in-memory store on the admin Server
// (10-minute TTL, SHA-256-hashed codes at rest, atomic single-use
// consume). Residual recorded per ruling: pending grants do not
// survive restart and the flow is single-admin-process; the
// 129-table schema is frozen, so no durable grant table exists.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/notification"
)

const (
	deviceGrantTTLms           = 10 * 60 * 1000
	deviceGrantCapacity        = 1024
	devicePollIntervalSec      = 5
	devicePollIntervalMaxSec   = 60
	deviceSlowDownIncrementSec = 5
	deviceTokenGrantType       = "urn:ietf:params:oauth:grant-type:device_code"
	deviceUserCodeAlphabet     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type deviceGrantStatus string

const (
	deviceGrantPending  deviceGrantStatus = "PENDING"
	deviceGrantApproved deviceGrantStatus = "APPROVED"
	deviceGrantDenied   deviceGrantStatus = "DENIED"
	deviceGrantConsumed deviceGrantStatus = "CONSUMED"
)

type deviceGrant struct {
	deviceCodeHash string
	userCodeHash   string
	agentProfile   string
	client         string
	status         deviceGrantStatus
	createdAtMs    int64
	expiresAtMs    int64
	intervalSec    int
	lastPollMs     int64

	approverPrincipalID string
	approverOrgID       string
	approverBindings    []rbac.RoleBinding
}

func deviceCodeHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func deviceFingerprint(hash string) string {
	if len(hash) > 16 {
		return hash[:16]
	}
	return hash
}

func normalizeDeviceUserCode(raw string) string {
	replacer := strings.NewReplacer("-", "", " ", "")
	return strings.ToUpper(replacer.Replace(strings.TrimSpace(raw)))
}

func newDeviceCodes() (deviceCode, userCode string, err error) {
	rawDevice := make([]byte, 32)
	if _, err := rand.Read(rawDevice); err != nil {
		return "", "", err
	}
	deviceCode = base64.RawURLEncoding.EncodeToString(rawDevice)
	codeBytes := make([]byte, 8)
	if _, err := rand.Read(codeBytes); err != nil {
		return "", "", err
	}
	var sb strings.Builder
	for i, b := range codeBytes {
		if i == 4 {
			sb.WriteByte('-')
		}
		sb.WriteByte(deviceUserCodeAlphabet[int(b)%len(deviceUserCodeAlphabet)])
	}
	return deviceCode, sb.String(), nil
}

// sweepDeviceGrantsLocked deletes expired grants. Caller holds
// s.deviceMu and audits the returned grants after unlocking
// (hash fingerprints only, never raw codes).
func (s *Server) sweepDeviceGrantsLocked(nowMs int64) []*deviceGrant {
	var expired []*deviceGrant
	for key, grant := range s.deviceGrants {
		if grant.expiresAtMs > nowMs {
			continue
		}
		delete(s.deviceGrants, key)
		delete(s.deviceByUserCode, grant.userCodeHash)
		expired = append(expired, grant)
	}
	return expired
}

func (s *Server) auditDeviceExpired(ctx context.Context, expired []*deviceGrant) {
	for _, grant := range expired {
		s.emitSecurityAudit(ctx, nil, "device.expired", map[string]any{
			"device_fingerprint": deviceFingerprint(grant.deviceCodeHash),
			"user_fingerprint":   deviceFingerprint(grant.userCodeHash),
			"outcome":            "expired",
		})
	}
}

func (s *Server) deviceVerificationBase(r *http.Request) string {
	if base := strings.TrimSpace(os.Getenv("TANPOPO_PUBLIC_URL")); base != "" {
		return strings.TrimRight(base, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

type deviceAuthorizeRequest struct {
	AgentProfile string `json:"agent_profile"`
	Client       string `json:"client"`
}

// handleStartCliDeviceAuthorization implements the RFC 8628 device
// authorization endpoint (public, per-IP rate limited; target
// contract security: []).
func (s *Server) handleStartCliDeviceAuthorization(w http.ResponseWriter, r *http.Request) {
	ip := bearerClientIP(r)
	if s.probeLimiter != nil && !s.probeLimiter.Allow("device-authorize|"+ip, s.nowMs()) {
		writeErrorEnvelope(w, r, http.StatusTooManyRequests, "rate_limited", "rate_limit_error", "too many device authorization requests", true, nil)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading request body", false, nil)
		return
	}
	if len(raw) > 64*1024 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request body too large", false, nil)
		return
	}
	var req deviceAuthorizeRequest
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "malformed JSON request payload", false, nil)
			return
		}
	}
	req.AgentProfile = strings.TrimSpace(req.AgentProfile)
	req.Client = strings.TrimSpace(req.Client)
	if len(req.AgentProfile) > 64 || len(req.Client) > 64 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "agent_profile and client must be <= 64 chars", false, nil)
		return
	}
	if req.AgentProfile != "" {
		if _, known := notification.AgentProfileByID(req.AgentProfile); !known {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unknown agent_profile", false, nil)
			return
		}
	}
	deviceCode, userCode, err := newDeviceCodes()
	if err != nil {
		mcpInternal(w, r, "failed generating device codes")
		return
	}
	now := s.nowMs()
	grant := &deviceGrant{
		deviceCodeHash: deviceCodeHash(deviceCode),
		userCodeHash:   deviceCodeHash(normalizeDeviceUserCode(userCode)),
		agentProfile:   req.AgentProfile,
		client:         req.Client,
		status:         deviceGrantPending,
		createdAtMs:    now,
		expiresAtMs:    now + deviceGrantTTLms,
		intervalSec:    devicePollIntervalSec,
	}
	s.deviceMu.Lock()
	if s.deviceGrants == nil {
		s.deviceGrants = make(map[string]*deviceGrant)
		s.deviceByUserCode = make(map[string]string)
	}
	expired := s.sweepDeviceGrantsLocked(now)
	if len(s.deviceGrants) >= deviceGrantCapacity {
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "temporarily_unavailable", "server_error", "device authorization capacity reached; retry shortly", true, nil)
		return
	}
	s.deviceGrants[grant.deviceCodeHash] = grant
	s.deviceByUserCode[grant.userCodeHash] = grant.deviceCodeHash
	s.deviceMu.Unlock()
	s.auditDeviceExpired(r.Context(), expired)

	s.emitSecurityAudit(r.Context(), nil, "device.authorize_created", map[string]any{
		"device_fingerprint": deviceFingerprint(grant.deviceCodeHash),
		"user_fingerprint":   deviceFingerprint(grant.userCodeHash),
		"agent_profile":      req.AgentProfile,
		"client":             req.Client,
		"ip":                 ip,
		"outcome":            "created",
	})
	base := s.deviceVerificationBase(r)
	verificationURI := base + "/activate"
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":               deviceCode,
		"user_code":                 userCode,
		"verification_uri":          verificationURI,
		"verification_uri_complete": verificationURI + "?user_code=" + url.QueryEscape(userCode),
		"expires_in":                int(deviceGrantTTLms / 1000),
		"interval":                  devicePollIntervalSec,
	})
}

func writeDeviceTokenError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":             code,
		"error_description": description,
	})
}

type deviceTokenRequest struct {
	DeviceCode string `json:"device_code"`
	GrantType  string `json:"grant_type"`
}

// handlePollCliDeviceToken implements the RFC 8628 token poll
// (public; possession of device_code is the credential until
// single-use exchange). Errors are RFC 8628 OAuth shapes matching
// the shipped CLI poll; success returns only the target
// AdminApiTokenResource (no access_token alias).
func (s *Server) handlePollCliDeviceToken(w http.ResponseWriter, r *http.Request) {
	// Per-IP gate identical to authorize (SA medium remediation):
	// unauthenticated polls must not flood the audit sink or the
	// grant sweep. Limiter-rejected polls are not audited.
	if s.probeLimiter != nil && !s.probeLimiter.Allow("device-token|"+bearerClientIP(r), s.nowMs()) {
		writeDeviceTokenError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many device token polls")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil || len(raw) > 64*1024 {
		writeDeviceTokenError(w, http.StatusBadRequest, "invalid_request", "malformed token request")
		return
	}
	var req deviceTokenRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeDeviceTokenError(w, http.StatusBadRequest, "invalid_request", "malformed token request")
		return
	}
	if req.GrantType != "" && req.GrantType != deviceTokenGrantType {
		writeDeviceTokenError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be the device_code grant")
		return
	}
	if strings.TrimSpace(req.DeviceCode) == "" {
		writeDeviceTokenError(w, http.StatusBadRequest, "invalid_request", "device_code is required")
		return
	}
	ip := bearerClientIP(r)
	codeHash := deviceCodeHash(strings.TrimSpace(req.DeviceCode))
	now := s.nowMs()

	s.deviceMu.Lock()
	if s.deviceGrants == nil {
		s.deviceMu.Unlock()
		writeDeviceTokenError(w, http.StatusBadRequest, "expired_token", "device code expired or unknown")
		return
	}
	expired := s.sweepDeviceGrantsLocked(now)
	grant, ok := s.deviceGrants[codeHash]
	if !ok {
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		s.emitSecurityAudit(r.Context(), nil, "device.exchange_failed", map[string]any{
			"device_fingerprint": deviceFingerprint(codeHash),
			"ip":                 ip,
			"outcome":            "unknown_code",
		})
		writeDeviceTokenError(w, http.StatusBadRequest, "expired_token", "device code expired or unknown")
		return
	}
	switch grant.status {
	case deviceGrantDenied:
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		writeDeviceTokenError(w, http.StatusBadRequest, "access_denied", "device authorization was denied")
		return
	case deviceGrantConsumed:
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		writeDeviceTokenError(w, http.StatusBadRequest, "expired_token", "device code already exchanged")
		return
	case deviceGrantApproved:
		// Atomic single-use consume before minting so concurrent
		// polls can never mint twice.
		grant.status = deviceGrantConsumed
		snapshot := *grant
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		s.exchangeApprovedDeviceGrant(w, r, &snapshot, ip)
		return
	default: // PENDING: RFC 8628 poll pacing.
		if grant.lastPollMs > 0 && now < grant.lastPollMs+int64(grant.intervalSec)*1000 {
			grant.intervalSec += deviceSlowDownIncrementSec
			if grant.intervalSec > devicePollIntervalMaxSec {
				grant.intervalSec = devicePollIntervalMaxSec
			}
			grant.lastPollMs = now
			s.deviceMu.Unlock()
			s.auditDeviceExpired(r.Context(), expired)
			writeDeviceTokenError(w, http.StatusBadRequest, "slow_down", "polling too frequently; increase interval")
			return
		}
		grant.lastPollMs = now
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		writeDeviceTokenError(w, http.StatusBadRequest, "authorization_pending", "device authorization pending user approval")
		return
	}
}

// exchangeApprovedDeviceGrant mints the scoped PAT at exchange
// time. Roles are re-fenced live by auth.CreateToken against the
// approver's current bindings, so a demoted approver's exchange
// fails and mints nothing.
func (s *Server) exchangeApprovedDeviceGrant(w http.ResponseWriter, r *http.Request, grant *deviceGrant, ip string) {
	auditSC := &authSessionContext{
		OrgID: grant.approverOrgID,
		Actor: &rbac.Actor{PrincipalID: grant.approverPrincipalID},
	}
	failExchange := func(outcome string) {
		s.emitSecurityAudit(r.Context(), auditSC, "device.exchange_failed", map[string]any{
			"device_fingerprint": deviceFingerprint(grant.deviceCodeHash),
			"ip":                 ip,
			"outcome":            outcome,
		})
		writeDeviceTokenError(w, http.StatusBadRequest, "access_denied", "device token exchange denied")
	}
	if s.auth == nil {
		failExchange("token_service_unavailable")
		return
	}
	rolesByName := map[string]bool{}
	projectIDs := map[string]bool{}
	var roles []string
	for _, binding := range grant.approverBindings {
		if !rolesByName[binding.RoleName] {
			rolesByName[binding.RoleName] = true
			roles = append(roles, binding.RoleName)
		}
		if binding.ScopeType == rbac.ScopeProject {
			projectIDs[binding.ScopeID] = true
		}
	}
	var projects []string
	for pid := range projectIDs {
		projects = append(projects, pid)
	}
	approverOrg := grant.approverOrgID
	actor := &rbac.Actor{
		PrincipalID:     grant.approverPrincipalID,
		SessionOrgID:    &approverOrg,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        grant.approverBindings,
	}
	name := "device-code"
	if grant.agentProfile != "" {
		name += ":" + grant.agentProfile
	}
	if grant.client != "" {
		name += ":" + grant.client
	}
	if len(name) > 128 {
		name = name[:128]
	}
	created, err := s.auth.CreateToken(r.Context(), auth.CreateTokenParams{
		Actor: actor, OwnerPrincipalID: grant.approverPrincipalID,
		Kind: auth.TokenKindPAT, Name: name,
		ScopedRoles: roles, ScopedProjectIDs: projects,
	})
	if err != nil {
		failExchange("mint_fence_denied")
		return
	}
	s.emitSecurityAudit(r.Context(), auditSC, "device.exchanged", map[string]any{
		"device_fingerprint": deviceFingerprint(grant.deviceCodeHash),
		"token_id":           created.Record.ID,
		"ip":                 ip,
		"outcome":            "exchanged",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                   created.Record.ID,
		"token_kind":           "PAT",
		"prefix":               created.Record.Prefix,
		"plaintext_token_once": created.Plaintext,
		"status":               created.Record.State,
		"expires_at":           time.UnixMilli(created.Record.ExpiresAtMs).UTC().Format(time.RFC3339),
	})
}

type deviceApproveRequest struct {
	UserCode string `json:"user_code"`
	Decision string `json:"decision"`
}

// handleApproveCliDevice records the authenticated approver's
// decision for a pending grant. Cookie session only (PAT bearer
// approval fails the cookie-plane fence, mirroring PAT mint),
// CSRF + step-up identical to handleCreateToken, RBAC
// token:write, closed request schema, per-principal + per-IP
// rate limits (user codes are human-enterable and enumerable).
func (s *Server) handleApproveCliDevice(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !requireCookiePlane(w, r, sc) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionTokenWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.requireStepUp(w, r, sc) {
		return
	}
	ip := bearerClientIP(r)
	if s.probeLimiter != nil {
		if !s.probeLimiter.Allow("device-approve|"+sc.Actor.PrincipalID, s.nowMs()) ||
			!s.probeLimiter.Allow("device-approve-ip|"+ip, s.nowMs()) {
			writeErrorEnvelope(w, r, http.StatusTooManyRequests, "rate_limited", "rate_limit_error", "too many device approval attempts", true, nil)
			return
		}
	}
	// Closed schema: pre-read + strict decode first (unknown fields
	// rejected), then the shared decode helper re-validates content
	// type and org-spoofing from the reset body.
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil || len(raw) > 64*1024 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading request body", false, nil)
		return
	}
	var strict deviceApproveRequest
	strictDec := json.NewDecoder(bytes.NewReader(raw))
	strictDec.DisallowUnknownFields()
	if err := strictDec.Decode(&strict); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "malformed device approval request", false, nil)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var req deviceApproveRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if req.Decision != "approve" && req.Decision != "deny" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "decision must be approve or deny", false, nil)
		return
	}
	normalized := normalizeDeviceUserCode(req.UserCode)
	if normalized == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "user_code is required", false, nil)
		return
	}
	userHash := deviceCodeHash(normalized)
	now := s.nowMs()

	s.deviceMu.Lock()
	if s.deviceGrants == nil {
		s.deviceMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "user code invalid or expired", false, nil)
		return
	}
	expired := s.sweepDeviceGrantsLocked(now)
	key, found := s.deviceByUserCode[userHash]
	grant := s.deviceGrants[key]
	if !found || grant == nil {
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		s.emitSecurityAudit(r.Context(), sc, "device.approve_rejected", map[string]any{
			"user_fingerprint": deviceFingerprint(userHash),
			"ip":               ip,
			"outcome":          "unknown_code",
		})
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "user code invalid or expired", false, nil)
		return
	}
	if grant.status != deviceGrantPending {
		s.deviceMu.Unlock()
		s.auditDeviceExpired(r.Context(), expired)
		writeErrorEnvelope(w, r, http.StatusConflict, "device_already_decided", "conflict_error", "device grant already decided", false, nil)
		return
	}
	if req.Decision == "deny" {
		grant.status = deviceGrantDenied
	} else {
		grant.status = deviceGrantApproved
		grant.approverPrincipalID = sc.Actor.PrincipalID
		grant.approverOrgID = orgID
		grant.approverBindings = append([]rbac.RoleBinding(nil), sc.Actor.Bindings...)
	}
	decisionOutcome := "approved"
	if req.Decision == "deny" {
		decisionOutcome = "denied"
	}
	s.deviceMu.Unlock()
	s.auditDeviceExpired(r.Context(), expired)

	s.emitSecurityAudit(r.Context(), sc, "device."+decisionOutcome, map[string]any{
		"device_fingerprint": deviceFingerprint(grant.deviceCodeHash),
		"user_fingerprint":   deviceFingerprint(grant.userCodeHash),
		"decision":           req.Decision,
		"ip":                 ip,
		"outcome":            decisionOutcome,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"decision": req.Decision,
		"status":   decisionOutcome,
	})
}
