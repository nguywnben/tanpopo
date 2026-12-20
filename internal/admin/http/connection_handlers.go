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
	"net"
	"net/http"
	"strings"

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
// allow_private_ip plus at least one parsable, non-wildcard CIDR. Entries
// that do not parse as CIDRs never count as consent (SA should-fix), so a
// 422 from the gate genuinely means consent was missing.
func narrowCIDRConsent(allowPrivate bool, cidrs []string) bool {
	if !allowPrivate {
		return false
	}
	for _, cidr := range cidrs {
		trimmed := strings.TrimSpace(cidr)
		if trimmed == "" || trimmed == "*" {
			continue
		}
		_, network, err := net.ParseCIDR(trimmed)
		if err != nil {
			continue
		}
		if ones, _ := network.Mask.Size(); ones == 0 {
			continue // wildcard network (0.0.0.0/0 or ::/0)
		}
		return true
	}
	return false
}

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
	// SA F3: retire with force_detach hard-deletes route targets, so it
	// crosses the ConnectionWrite boundary — require ModelWrite with
	// deployment-scope authorization for every dependent deployment
	// before any detachment is honored.
	if req.ForceDetach && strings.EqualFold(strings.TrimSpace(req.Action), catalog.LifecycleActionRetire) {
		if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
			s.writeAuthError(w, r, rerr)
			return
		}
		deps, derr := s.catalog.ListConnectionDependents(r.Context(), orgID, connID)
		if derr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading connection dependents", true, nil)
			return
		}
		for _, depID := range deps.DeploymentIDs {
			depDTO, depOwnerProj, depShared, lerr := s.loadDeploymentDTO(r.Context(), orgID, depID)
			if lerr != nil {
				if errors.Is(lerr, port.ErrNotFound) {
					continue
				}
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading dependent deployment", true, nil)
				return
			}
			if _, ok := s.authorizeDeploymentScope(w, r, sc, orgID, depDTO, depOwnerProj, depShared); !ok {
				return
			}
		}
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
	// Probes attest the stored bound audience, so mutating it in the
	// same request while verification is requested would commit an
	// audience that was never verified (SA should-fix).
	if req.VerifyBoundConnections && (req.BoundAudience != nil || req.ClearBoundAudience) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "bound_audience cannot be changed while verify_bound_connections is set", false, nil)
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
		for _, consumer := range consumers {
			if consumer.Kind != "provider_connection" {
				continue
			}
			connCur, gerr := s.catalog.GetProviderConnection(r.Context(), orgID, consumer.ID)
			if gerr != nil {
				// SA F2: a concurrent delete (ErrNotFound) may skip, but
				// any other load failure aborts fail-closed — silently
				// continuing would commit an unverified rotation.
				if errors.Is(gerr, port.ErrNotFound) {
					continue
				}
				s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "secret_credential.rotation_aborted", credID, map[string]any{
					"failure_code": "CONSUMER_LOAD_FAILED", "connection_id": consumer.ID,
				}, requestIDFromContext(r.Context()))
				writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "probe_runtime_unavailable", "upstream_error", "bound connection could not be loaded; rotation aborted fail-closed", true, nil)
				return
			}
			if connCur.State != catalog.ConnStateActive && connCur.State != catalog.ConnStateDegraded {
				continue
			}
			// Charge the probe limiter per probed connection (SA
			// should-fix): one token must not cover the whole loop.
			if !s.probeLimiter.Allow(orgID+"|"+sc.Actor.PrincipalID, s.nowMs()) {
				writeErrorEnvelope(w, r, http.StatusTooManyRequests, "probe_rate_limited", "rate_limit_error", "connection probe rate limit exceeded", true, nil)
				return
			}
			if ssrfErr := validateEndpointSSRF(r.Context(), connCur.EndpointBaseURL, connCur.AllowPrivateIP, s.hostResolver, s.blockedPorts); ssrfErr != nil {
				s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "secret_credential.rotation_aborted", credID, map[string]any{
					"failure_code": "SSRF_BLOCKED", "connection_id": connCur.ID,
				}, requestIDFromContext(r.Context()))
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

// attachPTUToDeploymentDTO embeds the deployment PTU commitment when one
// exists (FEAT-016 modeling rides the frozen deployment representation).
func (s *Server) attachPTUToDeploymentDTO(ctx context.Context, orgID string, dto *modelDeploymentDTO) {
	if dto != nil {
		dto.Ptu = nil
	}
	if s.catalog == nil || dto == nil || dto.ID == "" {
		return
	}
	if commitment, err := s.catalog.GetPTUCommitment(ctx, orgID, dto.ID); err == nil {
		mapped := ptuToDTO(commitment)
		dto.Ptu = &mapped
	}
}

// handleUpdateDeploymentWithPTU wraps the frozen PATCH deployment operation:
// an optional `ptu` object upserts the FEAT-016 commitment (null deletes it)
// under the deployment If-Match CAS, then delegates the remaining patch to
// the canonical deployment handler via a replayed request. The delegated
// response is captured first; when it rejects the patch, the prior PTU
// state is restored (compensation) so a failed patch never half-applies
// (CR R1).
func (s *Server) handleUpdateDeploymentWithPTU(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading request body", false, nil)
		return
	}
	var raw map[string]json.RawMessage
	if len(bytes.TrimSpace(rawBody)) > 0 {
		if jerr := json.Unmarshal(rawBody, &raw); jerr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request body must be a JSON object", false, nil)
			return
		}
	}
	ptuRaw, hasPTU := raw["ptu"]
	if !hasPTU {
		s.handleUpdateDeployment(w, replayRequestBody(r, rawBody))
		return
	}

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
	cur, ownerProj, sharedJSON, lerr := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if errors.Is(lerr, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	if lerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading deployment", true, nil)
		return
	}
	if _, ok := s.authorizeDeploymentScope(w, r, sc, orgID, cur, ownerProj, sharedJSON); !ok {
		return
	}
	// Deployment CAS pre-check so a stale If-Match never half-applies PTU.
	expectedVer, okIF := requireIfMatch(w, r)
	if !okIF {
		return
	}
	if expectedVer != cur.Version {
		writeOptimisticConflict(w, r, cur.Version, cur)
		return
	}

	// Snapshot the prior PTU state so a failed delegated PATCH can be
	// compensated (SA info): the PTU mutation must not survive a patch
	// the client was told failed.
	var priorPTU *catalog.PTUCommitment
	if existing, gerr := s.catalog.GetPTUCommitment(r.Context(), orgID, depID); gerr == nil {
		copied := *existing
		priorPTU = &copied
	} else if !errors.Is(gerr, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading PTU commitment", true, nil)
		return
	}
	compensatePTU := func() {
		cerr := func() error {
			if priorPTU == nil {
				current, mgerr := s.catalog.GetPTUCommitment(r.Context(), orgID, depID)
				if mgerr != nil {
					if errors.Is(mgerr, port.ErrNotFound) {
						return nil
					}
					return mgerr
				}
				return s.catalog.DeletePTUCommitment(r.Context(), orgID, depID, current.Version)
			}
			params := catalog.UpsertPTUCommitmentParams{
				OrgID: orgID, DeploymentID: depID,
				CommittedTPM: priorPTU.CommittedTPM, CommittedRPM: priorPTU.CommittedRPM,
				HourlyMicros: priorPTU.HourlyMicros, HourlyPicoRem: priorPTU.HourlyPicoRem,
				SoftSpilloverPct: priorPTU.SoftSpilloverPct, PriorityHeadroomPct: priorPTU.PriorityHeadroomPct,
				DisallowPaygSpillover: priorPTU.DisallowPaygSpillover,
			}
			if current, mgerr := s.catalog.GetPTUCommitment(r.Context(), orgID, depID); mgerr == nil {
				params.ExpectedVersion = current.Version
			} else if !errors.Is(mgerr, port.ErrNotFound) {
				return mgerr
			}
			_, uerr := s.catalog.UpsertPTUCommitment(r.Context(), params)
			return uerr
		}()
		event := "ptu_capacity_commitment.compensated"
		if cerr != nil {
			event = "ptu_capacity_commitment.compensation_failed"
		}
		s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, event, depID, map[string]any{
			"deployment_id": depID,
		}, requestIDFromContext(r.Context()))
	}

	var pendingAuditEvent, pendingAuditTarget string
	var pendingAuditMeta map[string]any
	if string(bytes.TrimSpace(ptuRaw)) == "null" {
		if priorPTU != nil {
			if derr := s.catalog.DeletePTUCommitment(r.Context(), orgID, depID, priorPTU.Version); derr != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting PTU commitment", true, nil)
				return
			}
			pendingAuditEvent = "ptu_capacity_commitment.deleted"
			pendingAuditTarget = depID
			pendingAuditMeta = map[string]any{"deployment_id": depID}
		}
	} else {
		var ptuReq ptuUpsertRequestDTO
		if jerr := json.Unmarshal(ptuRaw, &ptuReq); jerr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "ptu must be an object or null", false, nil)
			return
		}
		params := catalog.UpsertPTUCommitmentParams{
			OrgID: orgID, DeploymentID: depID,
			CommittedTPM: ptuReq.CommittedTPM, CommittedRPM: ptuReq.CommittedRPM,
			HourlyMicros: ptuReq.HourlyCommitmentMicros, HourlyPicoRem: ptuReq.HourlyCommitmentPicoRem,
			SoftSpilloverPct: ptuReq.SoftSpilloverPct, PriorityHeadroomPct: ptuReq.PriorityHeadroomPct,
			DisallowPaygSpillover: ptuReq.DisallowPaygSpillover,
		}
		if verr := catalog.ValidatePTUCommitmentParams(params); verr != nil {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_ptu_commitment", "invalid_request_error", verr.Error(), false, nil)
			return
		}
		if priorPTU != nil {
			params.ExpectedVersion = priorPTU.Version
		}
		commitment, uerr := s.catalog.UpsertPTUCommitment(r.Context(), params)
		if uerr != nil {
			if errors.Is(uerr, catalog.ErrInvalidPTUCommitment) {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_ptu_commitment", "invalid_request_error", uerr.Error(), false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed storing PTU commitment", true, nil)
			return
		}
		pendingAuditEvent = "ptu_capacity_commitment.upserted"
		pendingAuditTarget = commitment.ID
		pendingAuditMeta = map[string]any{"deployment_id": depID, "version": commitment.Version}
	}

	delete(raw, "ptu")
	stripped, merr := json.Marshal(raw)
	if merr != nil {
		compensatePTU()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding deployment patch", true, nil)
		return
	}
	// Capture the delegated response so a failed PATCH can be detected
	// and compensated before anything reaches the client.
	recorder := &capturingResponseWriter{header: make(http.Header), status: http.StatusOK}
	s.handleUpdateDeployment(recorder, replayRequestBody(r, stripped))
	if recorder.status < 200 || recorder.status >= 300 {
		compensatePTU()
	} else if pendingAuditEvent != "" {
		s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, pendingAuditEvent, pendingAuditTarget, pendingAuditMeta, requestIDFromContext(r.Context()))
	}
	for key, values := range recorder.header {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	w.WriteHeader(recorder.status)
	_, _ = w.Write(recorder.body.Bytes())
}

// capturingResponseWriter buffers a delegated handler response so the
// caller can inspect the status before forwarding it to the client.
type capturingResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (c *capturingResponseWriter) Header() http.Header { return c.header }

func (c *capturingResponseWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(p)
}

func (c *capturingResponseWriter) WriteHeader(status int) { c.status = status }

// replayRequestBody clones r with a fresh JSON body reader (delegate replay).
func replayRequestBody(r *http.Request, body []byte) *http.Request {
	cloned := r.Clone(r.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(body))
	cloned.ContentLength = int64(len(body))
	cloned.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	return cloned
}
