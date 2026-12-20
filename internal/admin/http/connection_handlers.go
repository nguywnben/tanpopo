// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0061 blind two-phase connection probing (DOM-02 Part 1).
//
// Phase 1 ("reachability") validates endpoint structure, SSRF/DNS safety and
// credential-binding presence with zero secret material: no broker unsealing
// and no runtime probe execution occur, so nothing can echo a secret.
// Phase 2 (the default full probe in connections.go) binds credentials
// through the BlindHostCredentialBroker and transitions DRAFT connections to
// ACTIVE on success. Both phases return HTTP 200 verdicts; a failed verdict
// carries a canonical failure_code the console renders as a localized danger
// Banner (PG-013) — never a silent success.

const (
	probePhaseReachability = "reachability"
	probePhaseComplete     = "complete"
)

// connectionTestRequest is the optional POST /connections/{id}/test body.
type connectionTestRequest struct {
	Phase string `json:"phase,omitempty"`
}

// decodeConnectionTestPhase reads the optional probe phase. An absent body,
// empty object, or phase="complete" selects the full two-phase probe;
// phase="reachability" selects phase 1 only.
func decodeConnectionTestPhase(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Body == nil {
		return probePhaseComplete, true
	}
	defer func() { _ = r.Body.Close() }()
	var req connectionTestRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	if err := dec.Decode(&req); err != nil {
		if err == io.EOF {
			return probePhaseComplete, true
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "probe request body must be a JSON object", false, nil)
		return "", false
	}
	phase := strings.TrimSpace(strings.ToLower(req.Phase))
	switch phase {
	case "", probePhaseComplete:
		return probePhaseComplete, true
	case probePhaseReachability:
		return probePhaseReachability, true
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "phase must be reachability or complete", false, nil)
		return "", false
	}
}

// probeFailureCodeCharset is the allowlist every raw upstream failure code
// must satisfy before mapping (M-3): bounded length and a closed character
// set, so arbitrary tenant-controlled code strings can never reach the
// console verdict or audit metadata raw.
const probeFailureCodeMaxLen = 64

func probeFailureCodeWellFormed(code string) bool {
	if code == "" || len(code) > probeFailureCodeMaxLen {
		return false
	}
	for _, r := range code {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == ':' || r == '-':
		default:
			return false
		}
	}
	return true
}

// canonicalProbeFailureCode maps adapter/broker failure codes onto the
// closed canonical probe vocabulary the console localizes via
// providers.probeError.* keys. Unknown or malformed codes collapse to the
// constant UPSTREAM_ERROR (M-3); raw upstream payloads never pass through.
func canonicalProbeFailureCode(raw string) string {
	code := strings.TrimSpace(raw)
	if code == "" {
		return "UPSTREAM_UNREACHABLE"
	}
	if !probeFailureCodeWellFormed(code) {
		return "UPSTREAM_ERROR"
	}
	lower := strings.ToLower(code)
	switch {
	case lower == "mtls_injection_mismatch":
		// Exact-match first (QA note): the tls substring branch below must
		// not collapse the explicit mTLS mismatch reason.
		return "MTLS_CLIENT_CERT_MISMATCH"
	case strings.Contains(lower, "auth") || strings.Contains(lower, "401") || strings.Contains(lower, "403"):
		return "AUTH_INVALID_401"
	case strings.Contains(lower, "rate") || strings.Contains(lower, "429"):
		return "RATE_LIMITED_429"
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline"):
		return "UPSTREAM_TIMEOUT"
	case strings.Contains(lower, "tls") || strings.Contains(lower, "certificate") || strings.Contains(lower, "x509"):
		return "UPSTREAM_TLS_ERROR"
	case strings.Contains(lower, "credential") || strings.Contains(lower, "binding"):
		return "CREDENTIAL_BINDING_MISSING"
	case strings.Contains(lower, "residency"):
		return "RESIDENCY_VIOLATION"
	case strings.Contains(lower, "unreachable") || strings.Contains(lower, "dial") || strings.Contains(lower, "connect"):
		return "UPSTREAM_UNREACHABLE"
	default:
		return "UPSTREAM_ERROR"
	}
}

// boundSanitizedMessage applies the same bound to adapter-supplied verdict
// messages (M-3): control characters are stripped and length is capped so
// upstream text reaching the console verdict or audit trails stays bounded.
const probeSanitizedMessageMaxRunes = 256

func boundSanitizedMessage(msg string) string {
	var b strings.Builder
	runes := 0
	for _, r := range msg {
		if runes >= probeSanitizedMessageMaxRunes {
			break
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}

// handleConnectionProbeReachability executes phase 1 of the blind probe. The
// caller has already authenticated, authorized ActionConnectionWrite, loaded
// the connection, and passed endpoint SSRF validation (which performs the
// DNS resolution reachability check). No credential is unsealed here.
func (s *Server) handleConnectionProbeReachability(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, cur *catalog.ProviderConnection) {
	switch cur.State {
	case catalog.ConnStateDraft, catalog.ConnStateActive, catalog.ConnStateDegraded, catalog.ConnStateAuthExpired, catalog.ConnStateSuspendedAdmin:
	default:
		if catalog.IsTombstonedState(cur.State) {
			writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", "cannot probe tombstoned connection in state "+cur.State, false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_state_transition", "invalid_request_error", "cannot probe connection in state "+cur.State, false, nil)
		return
	}

	resp := connectionTestResponseDTO{
		Valid:            true,
		Phase:            probePhaseReachability,
		DetectedModelIDs: []string{},
	}
	if cur.AuthMode != catalog.AuthModeNone && len(cur.SecretBindings) == 0 && (cur.CredentialID == nil || strings.TrimSpace(*cur.CredentialID) == "") {
		resp.Valid = false
		code := canonicalProbeFailureCode("credential_binding_missing")
		resp.FailureCode = &code
		msg := "connection has no bound credential for its auth_mode"
		resp.SanitizedMessage = &msg
	}

	if audID, aerr := idgen.New(idgen.PrefixAudit); aerr == nil && s.audit != nil {
		rawMeta, _ := json.Marshal(map[string]any{
			"valid":        resp.Valid,
			"phase":        probePhaseReachability,
			"failure_code": resp.FailureCode,
		})
		_ = s.audit.Append(r.Context(), port.AuditEvent{
			ID:           audID,
			CreatedAtMs:  s.nowMs(),
			OrgID:        &orgID,
			ActorKind:    "PRINCIPAL",
			ActorID:      sc.Actor.PrincipalID,
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "provider_connection.tested",
			TargetType:   "provider_connection",
			TargetID:     cur.ID,
			RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
			MetadataJSON: string(rawMeta),
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// TP-IMP-0062 (DOM-02 Part 2): setup templates + stateless preview probe,
// atomic onboard, LC-01 lifecycle actions, in-place vault rotation with
// consumer lineage, and PTU capacity commitments.
// ---------------------------------------------------------------------------

type providerTemplateDTO struct {
	Slug                     string   `json:"slug"`
	AdapterSlug              string   `json:"adapter_slug"`
	EndpointURL              string   `json:"endpoint_url"`
	DataRegion               string   `json:"data_region"`
	BillingMode              string   `json:"billing_mode"`
	AuthMode                 string   `json:"auth_mode"`
	SecretKind               string   `json:"secret_kind,omitempty"`
	SecretSlot               string   `json:"secret_slot,omitempty"`
	RequiresPrivateIPConsent bool     `json:"requires_private_ip_consent"`
	SelfHostedZeroCost       bool     `json:"self_hosted_zero_cost"`
	AllowedCIDRsHint         []string `json:"allowed_cidrs_hint,omitempty"`
	EndpointEditable         bool     `json:"endpoint_editable"`
}

func templateToDTO(tmpl catalog.ProviderTemplate) providerTemplateDTO {
	return providerTemplateDTO{
		Slug:                     tmpl.Slug,
		AdapterSlug:              tmpl.AdapterSlug,
		EndpointURL:              tmpl.EndpointURL,
		DataRegion:               tmpl.DataRegion,
		BillingMode:              tmpl.BillingMode,
		AuthMode:                 tmpl.AuthMode,
		SecretKind:               tmpl.SecretKind,
		SecretSlot:               tmpl.SecretSlot,
		RequiresPrivateIPConsent: tmpl.RequiresPrivateIPConsent,
		SelfHostedZeroCost:       tmpl.SelfHostedZeroCost,
		AllowedCIDRsHint:         append([]string(nil), tmpl.AllowedCIDRsHint...),
		EndpointEditable:         tmpl.EndpointEditable,
	}
}

// handleListProviderTemplates serves the offline curated template registry
// (FEAT-011 / BR-011-01). Zero database rows involved.
func (s *Server) handleListProviderTemplates(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionConnectionRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	templates := catalog.ListProviderTemplates()
	data := make([]providerTemplateDTO, len(templates))
	for i, tmpl := range templates {
		data[i] = templateToDTO(tmpl)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "has_more": false})
}

type previewProbeRequestDTO struct {
	TemplateSlug   string   `json:"template_slug,omitempty"`
	AdapterID      string   `json:"adapter_id,omitempty"`
	EndpointURL    string   `json:"endpoint_url"`
	DataRegion     string   `json:"data_region,omitempty"`
	AllowPrivateIP bool     `json:"allow_private_ip,omitempty"`
	AllowedCIDRs   []string `json:"allowed_cidrs,omitempty"`
}

type previewProbeResponseDTO struct {
	Valid                      bool     `json:"valid"`
	Phase                      string   `json:"phase"`
	NormalizedEndpointURL      string   `json:"normalized_endpoint_url,omitempty"`
	EndpointChanged            bool     `json:"endpoint_changed"`
	LatencyMs                  int64    `json:"latency_ms"`
	DetectedModelIDs           []string `json:"detected_model_ids"`
	DetectedEntitledModelCount int      `json:"detected_entitled_model_count"`
	FailureCode                *string  `json:"failure_code,omitempty"`
	SanitizedMessage           *string  `json:"sanitized_message,omitempty"`
}

// narrowCIDRConsent reports whether explicit private-IP consent is present:
// allow_private_ip plus at least one non-wildcard CIDR.
func narrowCIDRConsent(allowPrivate bool, cidrs []string) bool {
	if !allowPrivate {
		return false
	}
	for _, cidr := range cidrs {
		trimmed := strings.TrimSpace(cidr)
		if trimmed == "" || trimmed == "0.0.0.0/0" || trimmed == "::/0" || trimmed == "*" {
			continue
		}
		return true
	}
	return false
}

// resolvePreviewTemplate validates the shared preview/onboard preconditions
// that do not touch the database: canonicalize the endpoint, enforce the
// template private-IP consent gate, then run SSRF/DNS validation. It writes
// the error envelope and returns ok=false on failure.
func (s *Server) resolvePreviewTemplate(w http.ResponseWriter, r *http.Request, templateSlug, rawEndpoint string, allowPrivate bool, cidrs []string) (catalog.ProviderTemplate, string, bool, bool) {
	var tmpl catalog.ProviderTemplate
	hasTemplate := false
	if strings.TrimSpace(templateSlug) != "" {
		found, exists := catalog.TemplateBySlug(templateSlug)
		if !exists {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unknown template_slug", false, nil)
			return tmpl, "", false, false
		}
		tmpl, hasTemplate = found, true
	}
	endpoint := strings.TrimSpace(rawEndpoint)
	if endpoint == "" && hasTemplate {
		endpoint = tmpl.EndpointURL
	}
	canonical, changed, err := catalog.CanonicalizeEndpointURL(endpoint)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_endpoint_url", "invalid_request_error", "endpoint_url is invalid", false, nil)
		return tmpl, "", false, false
	}
	if hasTemplate && tmpl.RequiresPrivateIPConsent && !narrowCIDRConsent(allowPrivate, cidrs) {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "private_ip_consent_required", "invalid_request_error", "this template targets a private or host-local endpoint and requires allow_private_ip with explicit narrow allowed_cidrs consent", false, nil)
		return tmpl, canonical, changed, false
	}
	if ssrfErr := validateEndpointSSRF(r.Context(), canonical, allowPrivate, s.hostResolver, s.blockedPorts); ssrfErr != nil {
		writeConnectionSSRFError(w, r, ssrfErr)
		return tmpl, canonical, changed, false
	}
	return tmpl, canonical, changed, true
}

// handlePreviewProbeConnection executes the stateless phase-1 preview
// (FEAT-011 / BR-011-02): canonicalization + consent + SSRF/DNS in RAM with
// zero persisted secrets or connections. Credentialed verification happens
// at the onboard gate (HTTP 422 on failure, frozen probe schema).
func (s *Server) handlePreviewProbeConnection(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req previewProbeRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionConnectionWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.probeLimiter.Allow(orgID+"|"+sc.Actor.PrincipalID, s.nowMs()) {
		writeErrorEnvelope(w, r, http.StatusTooManyRequests, "probe_rate_limited", "rate_limit_error", "connection probe rate limit exceeded", true, nil)
		return
	}
	started := time.Now()
	_, canonical, changed, ok := s.resolvePreviewTemplate(w, r, req.TemplateSlug, req.EndpointURL, req.AllowPrivateIP, req.AllowedCIDRs)
	if !ok {
		return
	}
	latencyMs := time.Since(started).Milliseconds()
	if latencyMs < 0 {
		latencyMs = 0
	}
	writeJSON(w, http.StatusOK, previewProbeResponseDTO{
		Valid:                      true,
		Phase:                      probePhaseReachability,
		NormalizedEndpointURL:      canonical,
		EndpointChanged:            changed,
		LatencyMs:                  latencyMs,
		DetectedModelIDs:           []string{},
		DetectedEntitledModelCount: 0,
	})
}

// validateOCIRegistryAuthSecret enforces the FEAT-015 OCI_REGISTRY_AUTH
// payload shape: a JSON object with non-empty string username and password.
// The secret must additionally be organization-scoped (enforced by callers).
func validateOCIRegistryAuthSecret(value string) bool {
	var payload struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal([]byte(value), &payload); err != nil {
		return false
	}
	return strings.TrimSpace(payload.Username) != "" && payload.Password != ""
}

type onboardConnectionRequestDTO struct {
	Name             string            `json:"name"`
	TemplateSlug     string            `json:"template_slug,omitempty"`
	ProjectID        *string           `json:"project_id,omitempty"`
	SharedProjectIDs []string          `json:"shared_project_ids,omitempty"`
	AdapterID        string            `json:"adapter_id,omitempty"`
	BillingMode      string            `json:"billing_mode,omitempty"`
	EndpointURL      string            `json:"endpoint_url"`
	DataRegion       string            `json:"data_region,omitempty"`
	AllowPrivateIP   bool              `json:"allow_private_ip,omitempty"`
	AllowedCIDRs     []string          `json:"allowed_cidrs,omitempty"`
	AuthMode         string            `json:"auth_mode,omitempty"`
	Config           map[string]any    `json:"config,omitempty"`
	SecretName       string            `json:"secret_name,omitempty"`
	SecretKind       string            `json:"secret_kind,omitempty"`
	SecretValue      string            `json:"secret_value,omitempty"`
	SecretBindings   map[string]string `json:"secret_bindings,omitempty"`
}

// lookupAdapterIDBySlug resolves the first registered provider_adapters row
// for a template adapter slug.
func (s *Server) lookupAdapterIDBySlug(ctx context.Context, slug string) (string, bool) {
	var id string
	err := s.db.QueryRowContext(ctx, s.rebind(`SELECT id FROM provider_adapters WHERE adapter_slug = ? ORDER BY created_at_ms ASC, id ASC LIMIT 1`), strings.TrimSpace(slug)).Scan(&id)
	if err != nil {
		return "", false
	}
	return id, true
}

// deleteSecretCredentialRow hard-deletes one secret_credentials row (onboard
// rollback compensation after the bound connection is already removed).
func (s *Server) deleteSecretCredentialRow(ctx context.Context, orgID, credID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.rebind(`DELETE FROM secret_credentials WHERE org_id = ? AND id = ?`), orgID, credID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) auditPrincipalEvent(ctx context.Context, orgID, principalID, eventType, targetID string, meta map[string]any, requestID string) {
	if audID, aerr := idgen.New(idgen.PrefixAudit); aerr == nil && s.audit != nil {
		rawMeta, _ := json.Marshal(meta)
		_ = s.audit.Append(ctx, port.AuditEvent{
			ID:           audID,
			CreatedAtMs:  s.nowMs(),
			OrgID:        &orgID,
			ActorKind:    "PRINCIPAL",
			ActorID:      principalID,
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    eventType,
			TargetType:   "provider_connection",
			TargetID:     targetID,
			RequestID:    ptrOrNil(requestID),
			MetadataJSON: string(rawMeta),
		})
	}
}

// handleOnboardConnection atomically onboards from a template (FEAT-011 /
// AC-011-01/03): preview preconditions -> seal secret -> create connection
// -> full blind probe -> ACTIVE. Any probe failure rolls back both the
// connection and the freshly sealed secret (zero orphan rows) and returns
// HTTP 422 with the canonical probe failure code.
func (s *Server) handleOnboardConnection(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req onboardConnectionRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	var ownerProjPtr *string
	if req.ProjectID != nil {
		if trimmed := strings.TrimSpace(*req.ProjectID); trimmed != "" {
			ownerProjPtr = &trimmed
		}
	}
	authProjID := ptrStrValue(ownerProjPtr)
	if len(req.SharedProjectIDs) > 0 {
		authProjID = ""
	}
	if !s.authorize(w, r, sc, rbac.ActionConnectionWrite, rbac.TargetScope{OrgID: orgID, ProjectID: authProjID}) {
		return
	}
	if !s.probeLimiter.Allow(orgID+"|"+sc.Actor.PrincipalID, s.nowMs()) {
		writeErrorEnvelope(w, r, http.StatusTooManyRequests, "probe_rate_limited", "rate_limit_error", "connection probe rate limit exceeded", true, nil)
		return
	}

	tmpl, canonical, _, ok := s.resolvePreviewTemplate(w, r, req.TemplateSlug, req.EndpointURL, req.AllowPrivateIP, req.AllowedCIDRs)
	if !ok {
		return
	}
	hasTemplate := strings.TrimSpace(req.TemplateSlug) != ""

	adapterID := strings.TrimSpace(req.AdapterID)
	if adapterID == "" && hasTemplate {
		resolved, found := s.lookupAdapterIDBySlug(r.Context(), tmpl.AdapterSlug)
		if !found {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "no registered provider adapter matches template "+tmpl.Slug, false, nil)
			return
		}
		adapterID = resolved
	}
	billingMode := strings.TrimSpace(req.BillingMode)
	if billingMode == "" && hasTemplate {
		billingMode = tmpl.BillingMode
	}
	dataRegion := strings.TrimSpace(req.DataRegion)
	if dataRegion == "" && hasTemplate {
		dataRegion = tmpl.DataRegion
	}
	authMode := strings.TrimSpace(req.AuthMode)
	if authMode == "" && hasTemplate {
		authMode = tmpl.AuthMode
	}

	// Seal a fresh secret when raw material is supplied (write-only vault);
	// otherwise fall back to caller-supplied existing bindings.
	bindings := req.SecretBindings
	var sealedCredID string
	if strings.TrimSpace(req.SecretValue) != "" {
		if !s.authorize(w, r, sc, rbac.ActionSecretWrite, rbac.TargetScope{OrgID: orgID, ProjectID: ptrStrValue(ownerProjPtr)}) {
			return
		}
		if s.vault == nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "vault_unavailable", "upstream_error", "credential vault is not configured", true, nil)
			return
		}
		kindInput := strings.TrimSpace(req.SecretKind)
		if kindInput == "" && hasTemplate {
			kindInput = tmpl.SecretKind
		}
		if kindInput == "" {
			kindInput = "API_KEY"
		}
		kind, validKind := normalizeSecretKindInput(kindInput)
		if !validKind {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid secret_kind", false, nil)
			return
		}
		if kind == vault.SecretKindOCIRegistryAuth {
			if ownerProjPtr != nil || !validateOCIRegistryAuthSecret(req.SecretValue) {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_oci_registry_auth", "invalid_request_error", "OCI_REGISTRY_AUTH secret must be organization-scoped JSON with username and password", false, nil)
				return
			}
		}
		if kind == vault.SecretKindMTLSClientCert {
			if _, _, perr := broker.ParseMTLSClientCert([]byte(req.SecretValue)); perr != nil {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "mtls_client_cert_invalid", "invalid_request_error", "MTLS_CLIENT_CERT secret must contain a matching certificate and private key pair", false, nil)
				return
			}
		}
		secretName := strings.TrimSpace(req.SecretName)
		if secretName == "" {
			secretName = strings.TrimSpace(req.Name) + "-key"
		}
		secretBuf := []byte(req.SecretValue)
		meta, serr := s.vault.SealSecret(r.Context(), vault.SealSecretParams{
			OrgID: orgID, OwnerProjectID: ownerProjPtr, Name: secretName,
			SecretKind: kind, Plaintext: secretBuf,
		})
		clear(secretBuf)
		if serr != nil {
			switch {
			case errors.Is(serr, port.ErrAlreadyExists):
				writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "credential already exists", false, nil)
			case errors.Is(serr, port.ErrNotFound):
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization or project not found", false, nil)
			case errors.Is(serr, vault.ErrInvalidInput), errors.Is(serr, port.ErrInvalidInput):
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", serr.Error(), false, nil)
			default:
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed sealing credential", true, nil)
			}
			return
		}
		sealedCredID = meta.ID
		slot := "api_key"
		if hasTemplate && strings.TrimSpace(tmpl.SecretSlot) != "" {
			slot = tmpl.SecretSlot
		}
		bindings = map[string]string{slot: sealedCredID}
	}

	rollbackSealed := func() {
		if sealedCredID != "" {
			_ = s.deleteSecretCredentialRow(r.Context(), orgID, sealedCredID)
		}
	}

	// Create via the canonical create handler (single validation path).
	createBody := map[string]any{
		"name":             strings.TrimSpace(req.Name),
		"adapter_id":       adapterID,
		"billing_mode":     billingMode,
		"endpoint_url":     canonical,
		"data_region":      dataRegion,
		"allow_private_ip": req.AllowPrivateIP,
		"allowed_cidrs":    req.AllowedCIDRs,
		"secret_bindings":  bindings,
	}
	if ownerProjPtr != nil {
		createBody["project_id"] = *ownerProjPtr
	}
	if len(req.SharedProjectIDs) > 0 {
		createBody["shared_project_ids"] = req.SharedProjectIDs
	}
	if authMode != "" {
		createBody["auth_mode"] = authMode
	}
	if len(req.Config) > 0 {
		createBody["config"] = req.Config
	}
	rawCreate, _ := json.Marshal(createBody)
	rec := httptest.NewRecorder()
	createReq := r.Clone(r.Context())
	createReq.Body = io.NopCloser(bytes.NewReader(rawCreate))
	createReq.ContentLength = int64(len(rawCreate))
	createReq.Header.Set("Content-Type", "application/json")
	s.handleCreateConnection(rec, createReq)
	if rec.Code != http.StatusCreated {
		rollbackSealed()
		for k, vals := range rec.Header() {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return
	}
	var created providerConnectionDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// Full blind probe gate: reuse the catalog validation lifecycle.
	failOnboard := func(failureCode, sanitized string) {
		if current, gerr := s.catalog.GetProviderConnection(r.Context(), orgID, created.ID); gerr == nil {
			_ = s.catalog.DeleteProviderConnection(r.Context(), orgID, current.ID, current.Version)
		}
		rollbackSealed()
		s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "provider_connection.onboard_failed", created.ID, map[string]any{
			"failure_code": failureCode, "rolled_back": true,
		}, requestIDFromContext(r.Context()))
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, strings.ToLower(failureCode), "invalid_request_error", sanitized, false, map[string]any{
			"failure_code":      failureCode,
			"sanitized_message": sanitized,
		})
	}

	if s.broker == nil || s.catalog == nil {
		failOnboard("UPSTREAM_UNREACHABLE", "connection validation broker is unavailable")
		return
	}
	runtime := s.providerRuntime
	var releaseRuntime func()
	if s.providerRuntimeFactory != nil {
		var ferr error
		runtime, releaseRuntime, ferr = s.providerRuntimeFactory(r.Context(), orgID, created.ID)
		if ferr != nil || runtime == nil {
			failOnboard("UPSTREAM_UNREACHABLE", "connection validation runtime unavailable")
			return
		}
	}
	if runtime == nil {
		failOnboard("UPSTREAM_UNREACHABLE", "connection validation runtime unavailable")
		return
	}
	if releaseRuntime != nil {
		defer releaseRuntime()
	}
	verdict, _, verr := s.catalog.ValidateConnection(r.Context(), orgID, created.ID, runtime, s.broker)
	if verr != nil || verdict == nil || !verdict.Valid {
		code := "UPSTREAM_UNREACHABLE"
		msg := "upstream validation probe failed"
		if verdict != nil && verdict.FailureCode != "" {
			code = canonicalProbeFailureCode(verdict.FailureCode)
		} else if verr != nil {
			rawCode, safeMsg := classifySafeProbeError(verr)
			code = canonicalProbeFailureCode(rawCode)
			msg = safeMsg
		}
		if verdict != nil && verdict.SanitizedMessage != "" {
			msg = boundSanitizedMessage(verdict.SanitizedMessage)
		}
		failOnboard(code, msg)
		return
	}

	current, gerr := s.catalog.GetProviderConnection(r.Context(), orgID, created.ID)
	if gerr != nil {
		failOnboard("UPSTREAM_ERROR", "failed loading onboarded connection")
		return
	}
	dto, ferr := s.buildProviderConnectionDTO(r.Context(), current)
	if ferr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading onboarded connection", true, nil)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "provider_connection.onboarded", dto.ID, map[string]any{
		"template_slug":    strings.TrimSpace(req.TemplateSlug),
		"endpoint_changed": canonical != strings.TrimSpace(req.EndpointURL),
	}, requestIDFromContext(r.Context()))
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusCreated, dto)
}

type connectionLifecycleRequestDTO struct {
	Action      string `json:"action"`
	ForceDetach bool   `json:"force_detach,omitempty"`
}

// handleConnectionLifecycle executes one LC-01 action (FEAT-014): drain,
// disable, enable, retire under If-Match. Retire blocked by routes returns
// 409 resource_in_use with dependent IDs; terminal states return 410
// tombstoned_resource_non_resurrectable.
func (s *Server) handleConnectionLifecycle(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req connectionLifecycleRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	connID := strings.TrimSpace(r.PathValue("connectionId"))
	if connID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionConnectionWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	cur, err := s.catalog.GetProviderConnection(r.Context(), orgID, connID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading provider connection", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionConnectionWrite, rbac.TargetScope{OrgID: orgID, ProjectID: ptrStrValue(cur.OwnerProjectID)}) {
		return
	}
	if cur.OwnerProjectID != nil {
		if !s.requireActiveOrgAndProject(w, r, orgID, *cur.OwnerProjectID) {
			return
		}
	} else if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	curDTO, _ := s.buildProviderConnectionDTO(r.Context(), cur)
	if expectedVer != cur.Version {
		writeOptimisticConflict(w, r, cur.Version, curDTO)
		return
	}
	if catalog.IsTombstonedState(cur.State) {
		writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", "cannot apply lifecycle action to tombstoned connection in state "+cur.State, false, curDTO)
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	updated, err := s.catalog.TransitionConnectionLifecycle(r.Context(), catalog.ConnectionLifecycleParams{
		OrgID: orgID, ConnectionID: connID, Action: action,
		ExpectedVersion: expectedVer, ForceDetach: req.ForceDetach,
		ActorID: sc.Actor.PrincipalID, RequestID: requestIDFromContext(r.Context()),
	})
	if err != nil {
		switch {
		case errors.Is(err, catalog.ErrTombstonedResource):
			writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", err.Error(), false, curDTO)
		case errors.Is(err, port.ErrVersionConflict):
			latest, lerr := s.catalog.GetProviderConnection(r.Context(), orgID, connID)
			if lerr == nil {
				latestDTO, _ := s.buildProviderConnectionDTO(r.Context(), latest)
				writeOptimisticConflict(w, r, latest.Version, latestDTO)
				return
			}
			writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "provider connection changed; reload before retrying", false, nil)
		case errors.Is(err, port.ErrResourceInUse):
			deps, derr := s.catalog.ListConnectionDependents(r.Context(), orgID, connID)
			payload := map[string]any{"connection_id": connID}
			if derr == nil {
				payload["dependent_deployment_ids"] = deps.DeploymentIDs
				payload["dependent_route_ids"] = deps.RouteIDs
			}
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_in_use", "conflict_error", "connection is referenced by active routes or deployments", false, payload)
		case errors.Is(err, catalog.ErrInvalidStateTransition):
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_state_transition", "invalid_request_error", err.Error(), false, curDTO)
		case errors.Is(err, port.ErrInvalidInput):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed applying connection lifecycle action", true, nil)
		}
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "provider_connection.lifecycle_applied", connID, map[string]any{
		"action": action, "force_detach": req.ForceDetach, "to_state": updated.State,
	}, requestIDFromContext(r.Context()))
	dto, ferr := s.buildProviderConnectionDTO(r.Context(), updated)
	if ferr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading updated connection", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusOK, dto)
}

// ---------------------------------------------------------------------------
// FEAT-015: secret consumers + in-place rotation.
// ---------------------------------------------------------------------------

type secretConsumerDTO struct {
	Kind         string  `json:"kind"`
	ID           string  `json:"id"`
	SlotName     *string `json:"slot_name,omitempty"`
	ConnectionID *string `json:"connection_id,omitempty"`
}

type secretConsumersResponseDTO struct {
	Consumers []secretConsumerDTO `json:"consumers"`
	Counts    map[string]int      `json:"counts"`
	Total     int                 `json:"total"`
}

// listSecretConsumers gathers reverse-dependency lineage for one credential:
// provider connections (slot bindings + primary), MCP servers, agent
// endpoints, and webhook subscriptions.
func (s *Server) listSecretConsumers(ctx context.Context, orgID, credID string) ([]secretConsumerDTO, error) {
	consumers := []secretConsumerDTO{}
	seen := map[string]struct{}{}
	add := func(kind, id string, slot *string) {
		key := kind + "|" + id + "|" + ptrStrValue(slot)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		consumers = append(consumers, secretConsumerDTO{Kind: kind, ID: id, SlotName: slot})
	}
	err := s.withOrgReadTx(ctx, orgID, func(dbq adminDBQuerier) error {
		rows, qerr := dbq.QueryContext(ctx, s.rebind(`
			SELECT connection_id, slot_name FROM connection_secret_bindings
			WHERE org_id = ? AND credential_id = ? ORDER BY connection_id ASC, slot_name ASC`), orgID, credID)
		if qerr != nil {
			return qerr
		}
		for rows.Next() {
			var connID, slot string
			if serr := rows.Scan(&connID, &slot); serr != nil {
				_ = rows.Close()
				return serr
			}
			slotCopy := slot
			add("provider_connection", connID, &slotCopy)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		queries := []struct {
			kind string
			sql  string
		}{
			{"provider_connection", `SELECT id FROM provider_connections WHERE org_id = ? AND credential_id = ? ORDER BY id ASC`},
			{"mcp_server", `SELECT id FROM mcp_servers WHERE org_id = ? AND credential_id = ? ORDER BY id ASC`},
			{"agent_endpoint", `SELECT id FROM agent_endpoints WHERE org_id = ? AND credential_id = ? ORDER BY id ASC`},
			{"webhook_subscription", `SELECT id FROM webhook_subscriptions WHERE org_id = ? AND (signing_secret_credential_id = ? OR target_url_credential_id = ?) ORDER BY id ASC`},
		}
		for _, q := range queries {
			var rows2 *sql.Rows
			var qerr2 error
			if q.kind == "webhook_subscription" {
				rows2, qerr2 = dbq.QueryContext(ctx, s.rebind(q.sql), orgID, credID, credID)
			} else {
				rows2, qerr2 = dbq.QueryContext(ctx, s.rebind(q.sql), orgID, credID)
			}
			if qerr2 != nil {
				return qerr2
			}
			for rows2.Next() {
				var id string
				if serr := rows2.Scan(&id); serr != nil {
					_ = rows2.Close()
					return serr
				}
				// Primary-credential connections already added via bindings
				// keep their slot entry; a bare duplicate is suppressed by
				// the seen-set.
				add(q.kind, id, nil)
			}
			_ = rows2.Close()
			if err := rows2.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return consumers, nil
}

func consumersResponse(consumers []secretConsumerDTO) secretConsumersResponseDTO {
	counts := map[string]int{}
	for _, c := range consumers {
		counts[c.Kind]++
	}
	if consumers == nil {
		consumers = []secretConsumerDTO{}
	}
	return secretConsumersResponseDTO{Consumers: consumers, Counts: counts, Total: len(consumers)}
}

// handleListSecretConsumers returns reverse-dependency lineage (BR-015-02).
func (s *Server) handleListSecretConsumers(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	credID := strings.TrimSpace(r.PathValue("credentialId"))
	if credID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "secret credential not found", false, nil)
		return
	}
	cur, found, err := s.loadSecretMetadataDTO(r, orgID, credID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading secret credential", true, nil)
		return
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "secret credential not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSecretReadMeta, rbac.TargetScope{OrgID: orgID, ProjectID: ptrStrValue(cur.ProjectID)}) {
		return
	}
	consumers, err := s.listSecretConsumers(r.Context(), orgID, credID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing secret consumers", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, consumersResponse(consumers))
}

type rotateSecretRequestDTO struct {
	SecretValue            string  `json:"secret_value"`
	VerifyBoundConnections bool    `json:"verify_bound_connections,omitempty"`
	BoundAudience          *string `json:"bound_audience,omitempty"`
	ClearBoundAudience     bool    `json:"clear_bound_audience,omitempty"`
}

type rotateSecretResponseDTO struct {
	secretMetadataDTO
	Consumers     []secretConsumerDTO `json:"consumers"`
	ConsumerCount int                 `json:"consumer_count"`
	Verified      bool                `json:"verified"`
}

// handleRotateSecret performs in-place vault rotation (FEAT-015 / LC-09
// credential axis): If-Match CAS, kind-specific candidate validation, and
// optional pre-commit verification of bound ACTIVE connections with the
// RAM-only candidate through the blind broker. A failed verification aborts
// before any mutation (secret_version unchanged).
func (s *Server) handleRotateSecret(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req rotateSecretRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	credID := strings.TrimSpace(r.PathValue("credentialId"))
	if credID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "secret credential not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionSecretWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	cur, found, err := s.loadSecretMetadataDTO(r, orgID, credID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading secret credential", true, nil)
		return
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "secret credential not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSecretWrite, rbac.TargetScope{OrgID: orgID, ProjectID: ptrStrValue(cur.ProjectID)}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, ptrStrValue(cur.ProjectID)) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if expectedVer != cur.Version {
		writeOptimisticConflict(w, r, cur.Version, cur)
		return
	}
	if strings.TrimSpace(req.SecretValue) == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "secret_value is required", false, nil)
		return
	}
	// Kind-specific candidate validation (mirrors create-time gates).
	switch cur.SecretKind {
	case vault.SecretKindOCIRegistryAuth:
		if cur.ProjectID != nil || !validateOCIRegistryAuthSecret(req.SecretValue) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_oci_registry_auth", "invalid_request_error", "OCI_REGISTRY_AUTH secret must be organization-scoped JSON with username and password", false, nil)
			return
		}
	case vault.SecretKindMTLSClientCert:
		if _, _, perr := broker.ParseMTLSClientCert([]byte(req.SecretValue)); perr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "mtls_client_cert_invalid", "invalid_request_error", "MTLS_CLIENT_CERT secret must contain a matching certificate and private key pair", false, nil)
			return
		}
	}
	if s.vault == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "vault_unavailable", "upstream_error", "credential vault is not configured", true, nil)
		return
	}

	secretBuf := []byte(req.SecretValue)
	defer clear(secretBuf)

	verified := false
	if req.VerifyBoundConnections {
		consumers, cerr := s.listSecretConsumers(r.Context(), orgID, credID)
		if cerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing secret consumers", true, nil)
			return
		}
		if !s.probeLimiter.Allow(orgID+"|"+sc.Actor.PrincipalID, s.nowMs()) {
			writeErrorEnvelope(w, r, http.StatusTooManyRequests, "probe_rate_limited", "rate_limit_error", "connection probe rate limit exceeded", true, nil)
			return
		}
		for _, consumer := range consumers {
			if consumer.Kind != "provider_connection" {
				continue
			}
			connCur, gerr := s.catalog.GetProviderConnection(r.Context(), orgID, consumer.ID)
			if gerr != nil {
				continue
			}
			if connCur.State != catalog.ConnStateActive && connCur.State != catalog.ConnStateDegraded {
				continue
			}
			if ssrfErr := validateEndpointSSRF(r.Context(), connCur.EndpointBaseURL, connCur.AllowPrivateIP, s.hostResolver, s.blockedPorts); ssrfErr != nil {
				writeConnectionSSRFError(w, r, ssrfErr)
				return
			}
			if s.broker == nil {
				writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "probe_runtime_unavailable", "upstream_error", "connection validation broker unavailable; rotation aborted fail-closed", true, nil)
				return
			}
			runtime := s.providerRuntime
			var releaseRuntime func()
			if s.providerRuntimeFactory != nil {
				var ferr error
				runtime, releaseRuntime, ferr = s.providerRuntimeFactory(r.Context(), orgID, connCur.ID)
				if ferr != nil || runtime == nil {
					writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "probe_runtime_unavailable", "upstream_error", "connection validation runtime unavailable; rotation aborted fail-closed", true, nil)
					return
				}
			}
			if runtime == nil {
				writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "probe_runtime_unavailable", "upstream_error", "connection validation runtime unavailable; rotation aborted fail-closed", true, nil)
				return
			}
			verdict, perr := s.probeActiveConnectionInternal(r.Context(), orgID, connCur, runtime, map[string][]byte{credID: secretBuf}, false)
			if releaseRuntime != nil {
				releaseRuntime()
			}
			if perr != nil && verdict == nil {
				code, safeMsg := classifySafeProbeError(perr)
				canonical := canonicalProbeFailureCode(code)
				s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "secret_credential.rotation_aborted", credID, map[string]any{
					"failure_code": canonical, "connection_id": connCur.ID,
				}, requestIDFromContext(r.Context()))
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, strings.ToLower(canonical), "invalid_request_error", safeMsg, false, map[string]any{
					"failure_code": canonical, "connection_id": connCur.ID,
				})
				return
			}
			if verdict == nil || !verdict.Valid {
				code := "AUTH_INVALID_401"
				msg := "bound connection rejected the candidate credential"
				if verdict != nil && verdict.FailureCode != "" {
					code = canonicalProbeFailureCode(verdict.FailureCode)
				}
				if verdict != nil && verdict.SanitizedMessage != "" {
					msg = boundSanitizedMessage(verdict.SanitizedMessage)
				}
				s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "secret_credential.rotation_aborted", credID, map[string]any{
					"failure_code": code, "connection_id": connCur.ID,
				}, requestIDFromContext(r.Context()))
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, strings.ToLower(code), "invalid_request_error", msg, false, map[string]any{
					"failure_code": code, "connection_id": connCur.ID,
				})
				return
			}
			verified = true
		}
	}

	meta, rerr := s.vault.RotateSecret(r.Context(), orgID, credID, expectedVer, vault.RotateSecretParams{
		Plaintext:          secretBuf,
		BoundAudience:      req.BoundAudience,
		ClearBoundAudience: req.ClearBoundAudience,
	})
	if rerr != nil {
		switch {
		case errors.Is(rerr, port.ErrVersionConflict):
			latest, exists, lerr := s.loadSecretMetadataDTO(r, orgID, credID)
			if lerr == nil && exists {
				writeOptimisticConflict(w, r, latest.Version, latest)
				return
			}
			writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "secret credential changed; reload before retrying", false, nil)
		case errors.Is(rerr, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "secret credential not found", false, nil)
		case errors.Is(rerr, vault.ErrInvalidInput), errors.Is(rerr, port.ErrInvalidInput):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", rerr.Error(), false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed rotating credential", true, nil)
		}
		return
	}

	consumers, _ := s.listSecretConsumers(r.Context(), orgID, credID)
	if consumers == nil {
		consumers = []secretConsumerDTO{}
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "secret_credential.rotated", credID, map[string]any{
		"from_version": cur.Version, "to_version": meta.Version,
		"verified": verified, "consumer_count": len(consumers),
	}, requestIDFromContext(r.Context()))
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	dto := rotateSecretResponseDTO{
		secretMetadataDTO: secretMetadataDTO{
			CredentialID:        meta.ID,
			ProjectID:           meta.OwnerProjectID,
			Name:                meta.Name,
			SecretKind:          meta.SecretKind,
			TrailingFingerprint: formatTrailingFingerprint(meta.KeyFingerprint),
			Version:             meta.Version,
			CreatedAt:           formatTimeRFC3339Ms(meta.CreatedAtMs),
		},
		Consumers:     consumers,
		ConsumerCount: len(consumers),
		Verified:      verified,
	}
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusOK, dto)
}

// ---------------------------------------------------------------------------
// FEAT-016: PTU capacity commitment endpoints.
// ---------------------------------------------------------------------------

type ptuCommitmentDTO struct {
	ID                      string `json:"id"`
	DeploymentID            string `json:"deployment_id"`
	CommittedTPM            int64  `json:"committed_tpm"`
	CommittedRPM            int64  `json:"committed_rpm"`
	HourlyCommitmentPicos   string `json:"hourly_commitment_picos"`
	HourlyCommitmentMicros  int64  `json:"hourly_commitment_micros"`
	HourlyCommitmentPicoRem int64  `json:"hourly_commitment_pico_rem"`
	SoftSpilloverPct        int64  `json:"soft_spillover_utilization_pct"`
	PriorityHeadroomPct     int64  `json:"priority_headroom_pct"`
	DisallowPaygSpillover   bool   `json:"disallow_payg_spillover"`
	Version                 int64  `json:"version"`
	UpdatedAt               string `json:"updated_at"`
}

type ptuUpsertRequestDTO struct {
	CommittedTPM            int64 `json:"committed_tpm"`
	CommittedRPM            int64 `json:"committed_rpm"`
	HourlyCommitmentMicros  int64 `json:"hourly_commitment_micros"`
	HourlyCommitmentPicoRem int64 `json:"hourly_commitment_pico_rem"`
	SoftSpilloverPct        int64 `json:"soft_spillover_utilization_pct"`
	PriorityHeadroomPct     int64 `json:"priority_headroom_pct"`
	DisallowPaygSpillover   bool  `json:"disallow_payg_spillover"`
}

func ptuToDTO(c *catalog.PTUCommitment) ptuCommitmentDTO {
	return ptuCommitmentDTO{
		ID:                      c.ID,
		DeploymentID:            c.DeploymentID,
		CommittedTPM:            c.CommittedTPM,
		CommittedRPM:            c.CommittedRPM,
		HourlyCommitmentPicos:   c.HourlyCommitment.String(),
		HourlyCommitmentMicros:  c.HourlyMicros,
		HourlyCommitmentPicoRem: c.HourlyPicoRem,
		SoftSpilloverPct:        c.SoftSpilloverPct,
		PriorityHeadroomPct:     c.PriorityHeadroomPct,
		DisallowPaygSpillover:   c.DisallowPaygSpillover,
		Version:                 c.Version,
		UpdatedAt:               formatTimeRFC3339Ms(c.UpdatedAtMs),
	}
}

// loadPTUDeploymentScope loads the deployment and authorizes the caller.
// Write=true requires ModelWrite via the shared deployment-scope helper;
// reads mirror its scope derivation with ModelRead.
func (s *Server) loadPTUDeploymentScope(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID, depID string, write bool) bool {
	cur, ownerProj, sharedJSON, err := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return false
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading deployment", true, nil)
		return false
	}
	if write {
		_, ok := s.authorizeDeploymentScope(w, r, sc, orgID, cur, ownerProj, sharedJSON)
		return ok
	}
	scopeProj := ""
	if cur.EnvID != "" {
		pid, found, lerr := s.lookupEnvironmentProject(r.Context(), orgID, cur.EnvID)
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating deployment environment", true, nil)
			return false
		}
		if found {
			scopeProj = pid
		}
	}
	if scopeProj == "" && ownerProj.Valid {
		scopeProj = ownerProj.String
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, ProjectID: scopeProj}) {
		return false
	}
	return s.requireActiveOrgAndProject(w, r, orgID, scopeProj)
}

func (s *Server) writePTUConflict(w http.ResponseWriter, r *http.Request, orgID, depID string) {
	if current, err := s.catalog.GetPTUCommitment(r.Context(), orgID, depID); err == nil {
		writeOptimisticConflict(w, r, current.Version, ptuToDTO(current))
		return
	}
	writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "PTU commitment changed; reload before retrying", false, nil)
}

func (s *Server) handleGetPTUCommitment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	depID := strings.TrimSpace(r.PathValue("deploymentId"))
	if depID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelRead); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.loadPTUDeploymentScope(w, r, sc, orgID, depID, false) {
		return
	}
	commitment, err := s.catalog.GetPTUCommitment(r.Context(), orgID, depID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "PTU capacity commitment not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading PTU commitment", true, nil)
		return
	}
	dto := ptuToDTO(commitment)
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) handleUpsertPTUCommitment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req ptuUpsertRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	depID := strings.TrimSpace(r.PathValue("deploymentId"))
	if depID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.loadPTUDeploymentScope(w, r, sc, orgID, depID, true) {
		return
	}
	var expectedVer int64
	if strings.TrimSpace(r.Header.Get("If-Match")) != "" {
		v, perr := parseIfMatchHeader(r)
		if perr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_if_match", "invalid_request_error", `If-Match header must carry an exact strong ETag such as "v1"`, false, nil)
			return
		}
		expectedVer = v
	}
	commitment, err := s.catalog.UpsertPTUCommitment(r.Context(), catalog.UpsertPTUCommitmentParams{
		OrgID: orgID, DeploymentID: depID, ExpectedVersion: expectedVer,
		CommittedTPM: req.CommittedTPM, CommittedRPM: req.CommittedRPM,
		HourlyMicros: req.HourlyCommitmentMicros, HourlyPicoRem: req.HourlyCommitmentPicoRem,
		SoftSpilloverPct: req.SoftSpilloverPct, PriorityHeadroomPct: req.PriorityHeadroomPct,
		DisallowPaygSpillover: req.DisallowPaygSpillover,
	})
	if err != nil {
		switch {
		case errors.Is(err, catalog.ErrInvalidPTUCommitment):
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_ptu_commitment", "invalid_request_error", err.Error(), false, nil)
		case errors.Is(err, port.ErrAlreadyExists), errors.Is(err, port.ErrVersionConflict):
			s.writePTUConflict(w, r, orgID, depID)
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed storing PTU commitment", true, nil)
		}
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "ptu_capacity_commitment.upserted", commitment.ID, map[string]any{
		"deployment_id": depID, "version": commitment.Version,
	}, requestIDFromContext(r.Context()))
	dto := ptuToDTO(commitment)
	w.Header().Set("ETag", FormatETag(dto.Version))
	status := http.StatusOK
	if dto.Version == 1 {
		status = http.StatusCreated
	}
	writeJSON(w, status, dto)
}

func (s *Server) handleDeletePTUCommitment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	depID := strings.TrimSpace(r.PathValue("deploymentId"))
	if depID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.loadPTUDeploymentScope(w, r, sc, orgID, depID, true) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if err := s.catalog.DeletePTUCommitment(r.Context(), orgID, depID, expectedVer); err != nil {
		switch {
		case errors.Is(err, port.ErrVersionConflict):
			s.writePTUConflict(w, r, orgID, depID)
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "PTU capacity commitment not found", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting PTU commitment", true, nil)
		}
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "ptu_capacity_commitment.deleted", depID, map[string]any{
		"deployment_id": depID,
	}, requestIDFromContext(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}
