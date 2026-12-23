// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0070 / FEAT-032 (DOM-05): manual SM-04 breaker operations —
// status read, :breaker-trip, and :breaker-reset on a deployment.
// Trips mirror cluster-wide through the shared breaker store when one
// is wired; resets clear it. Breaker state is ephemeral runtime state,
// so these operations intentionally do not bump the deployment row
// version (no If-Match), but they are audited and org/project scoped
// exactly like lifecycle actions.
package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ReliabilityBreaker is the breaker surface the admin plane needs
// (TP-IMP-0070). *breaker.ClusterCircuitBreaker satisfies it; a nil
// breaker fails closed with 503 breaker_unavailable.
type ReliabilityBreaker interface {
	Status(ctx context.Context, orgID, deploymentID, snapshotState string, snapshotCooldownUntilMs *int64) breaker.DeploymentStatus
	TripNow(ctx context.Context, orgID, deploymentID string, cooldown time.Duration) error
	ResetNow(ctx context.Context, orgID, deploymentID string) error
}

type breakerStatusDTO struct {
	DeploymentID  string `json:"deployment_id"`
	State         string `json:"state"`
	Eligible      bool   `json:"eligible"`
	ProbeInFlight bool   `json:"probe_in_flight"`
	// Epoch-millis deadlines (omitted when zero).
	CooldownUntilMs *int64 `json:"cooldown_until_ms,omitempty"`
	OpenUntilMs     *int64 `json:"open_until_ms,omitempty"`
	EWMALatencyMs   *int64 `json:"ewma_latency_ms,omitempty"`
	SharedFallbacks int64  `json:"shared_fallbacks,omitempty"`
}

type breakerTripRequest struct {
	CooldownMs *int64 `json:"cooldown_ms,omitempty"`
}

func breakerStatusResponse(depID string, st breaker.DeploymentStatus) breakerStatusDTO {
	dto := breakerStatusDTO{
		DeploymentID:  depID,
		State:         st.State,
		Eligible:      st.Eligible,
		ProbeInFlight: st.ProbeInFlight,
	}
	if !st.CooldownUntil.IsZero() {
		v := st.CooldownUntil.UnixMilli()
		dto.CooldownUntilMs = &v
	}
	if !st.OpenUntil.IsZero() {
		v := st.OpenUntil.UnixMilli()
		dto.OpenUntilMs = &v
	}
	if st.HasEWMALatency {
		v := st.EWMALatency.Milliseconds()
		dto.EWMALatencyMs = &v
	}
	return dto
}

// loadBreakerDeploymentScope loads the deployment DTO and enforces the
// same org/project scope authorization as lifecycle actions. The
// required RBAC action is checked against the caller's org permission.
func (s *Server) loadBreakerDeploymentScope(w http.ResponseWriter, r *http.Request, action rbac.Action) (orgID, depID string, dto modelDeploymentDTO, sc *authSessionContext, ok bool) {
	sc, authed := s.authenticate(w, r)
	if !authed {
		return "", "", dto, nil, false
	}
	depID = strings.TrimSpace(r.PathValue("deploymentId"))
	if depID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return "", "", dto, nil, false
	}
	orgID, ok = s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return "", "", dto, nil, false
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, action); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return "", "", dto, nil, false
	}
	cur, ownerProj, sharedJSON, err := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
			return "", "", dto, nil, false
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading deployment", true, nil)
		return "", "", dto, nil, false
	}
	if _, scoped := s.authorizeDeploymentScope(w, r, sc, orgID, cur, ownerProj, sharedJSON); !scoped {
		return "", "", dto, nil, false
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return "", "", dto, nil, false
	}
	return orgID, depID, cur, sc, true
}

func (s *Server) requireBreaker(w http.ResponseWriter, r *http.Request) bool {
	if s.breaker != nil {
		return true
	}
	writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "breaker_unavailable", "upstream_error", "circuit breaker is not wired on this node", true, nil)
	return false
}

func (s *Server) recordBreakerAudit(r *http.Request, actorID, orgID, depID, eventType string, meta map[string]any) {
	if s.audit == nil {
		return
	}
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return
	}
	rawMeta, _ := json.Marshal(meta)
	_ = s.audit.Append(r.Context(), port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  s.nowMs(),
		OrgID:        &orgID,
		ActorKind:    "PRINCIPAL",
		ActorID:      actorID,
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    eventType,
		TargetType:   "model_deployment",
		TargetID:     depID,
		RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
		MetadataJSON: string(rawMeta),
	})
}

// handleDeploymentBreakerStatus implements
// GET /admin/v1/deployments/{deploymentId}/breaker-status.
func (s *Server) handleDeploymentBreakerStatus(w http.ResponseWriter, r *http.Request) {
	orgID, depID, dto, _, ok := s.loadBreakerDeploymentScope(w, r, rbac.ActionModelRead)
	if !ok {
		return
	}
	if !s.requireBreaker(w, r) {
		return
	}
	var cooldownMs *int64
	if s.db != nil {
		var raw sql.NullInt64
		err := s.db.QueryRowContext(r.Context(), port.Rebind(s.dialect, `SELECT cooldown_until_ms FROM model_deployments WHERE id = ? AND org_id = ?`), depID, orgID).Scan(&raw)
		if err == nil && raw.Valid {
			v := raw.Int64
			cooldownMs = &v
		}
	}
	st := s.breaker.Status(r.Context(), orgID, depID, dto.State, cooldownMs)
	writeJSON(w, http.StatusOK, breakerStatusResponse(depID, st))
}

// handleDeploymentBreakerAction implements
// POST /admin/v1/deployments/{deploymentId}:breaker-trip and
// :breaker-reset (BR-032-03). The colon action rides the deploymentId
// segment, parsed here (canary-action precedent, TP-IMP-0069).
func (s *Server) handleDeploymentBreakerAction(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.PathValue("deploymentId"))
	depSegment, action, found := strings.Cut(rawID, ":")
	depSegment = strings.TrimSpace(depSegment)
	if !found || (action != "breaker-trip" && action != "breaker-reset") || depSegment == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	// Rebind the bare deployment id for the shared scope loader.
	r2 := r.Clone(r.Context())
	r2.SetPathValue("deploymentId", depSegment)
	orgID, depID, dto, sc, ok := s.loadBreakerDeploymentScope(w, r2, rbac.ActionModelWrite)
	if !ok {
		return
	}
	if !s.requireBreaker(w, r) {
		return
	}

	meta := map[string]any{"action": action}
	switch action {
	case "breaker-trip":
		var req breakerTripRequest
		if r.ContentLength != 0 {
			if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
				return
			}
		}
		var cooldown time.Duration
		if req.CooldownMs != nil {
			// Cap at 24h: bounds the duration conversion and keeps a
			// manual trip from parking a deployment indefinitely.
			if *req.CooldownMs < 0 || *req.CooldownMs > 86_400_000 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_breaker_config", "invalid_request_error", "cooldown_ms must be between 0 and 86400000 when set", false, nil)
				return
			}
			cooldown = time.Duration(*req.CooldownMs) * time.Millisecond
			meta["cooldown_ms"] = *req.CooldownMs
		}
		if err := s.breaker.TripNow(r.Context(), orgID, depID, cooldown); err != nil {
			if errors.Is(err, breaker.ErrInvalidBreakerConfig) {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_breaker_config", "invalid_request_error", "invalid breaker configuration", false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed tripping breaker", true, nil)
			return
		}
		s.recordBreakerAudit(r, sc.Actor.PrincipalID, orgID, depID, "model_deployment.breaker_tripped", meta)
		st := s.breaker.Status(r.Context(), orgID, depID, dto.State, nil)
		writeJSON(w, http.StatusOK, breakerStatusResponse(depID, st))
	case "breaker-reset":
		if err := s.breaker.ResetNow(r.Context(), orgID, depID); err != nil {
			if errors.Is(err, breaker.ErrInvalidBreakerConfig) {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_breaker_config", "invalid_request_error", "invalid breaker configuration", false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resetting breaker", true, nil)
			return
		}
		s.recordBreakerAudit(r, sc.Actor.PrincipalID, orgID, depID, "model_deployment.breaker_reset", meta)
		st := s.breaker.Status(r.Context(), orgID, depID, dto.State, nil)
		writeJSON(w, http.StatusOK, breakerStatusResponse(depID, st))
	}
}
