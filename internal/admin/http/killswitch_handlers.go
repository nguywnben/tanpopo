// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

// Emergency kill-switch handlers (TP-IMP-0053/FND-008): trigger/list/clear
// plus the atomic global extension quarantine. Moved from ops.go so the
// FEAT-058 surface lives in its owned file; behavior is unchanged except
// quarantine, which now commits barrier + QUARANTINED state + audit +
// changelog + one deduplicated webhook fanout in a single transaction
// (see killswitch.TriggerExtensionQuarantine).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/foureyes"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type killSwitchTriggerRequestDTO struct {
	TargetLevel        string `json:"target_level"`
	TargetID           string `json:"target_id"`
	ConfirmSlug        string `json:"confirm_slug"`
	AbortActiveStreams *bool  `json:"abort_active_streams"`
	Reason             string `json:"reason"`
}

type killSwitchTriggerResponseDTO struct {
	ConfigEpoch           int64 `json:"config_epoch"`
	SeveredStreamsCount   int   `json:"severed_streams_count"`
	AffectedEntitiesCount int   `json:"affected_entities_count"`
}

type clearKillSwitchRequestDTO struct {
	ExpectedVersion int64  `json:"expected_version"`
	ClearReason     string `json:"clear_reason"`
}

func (s *Server) handleTriggerKillSwitch(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req killSwitchTriggerRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	targetID := strings.TrimSpace(req.TargetID)
	reason := strings.TrimSpace(req.Reason)
	if targetID == "" || len([]rune(reason)) < 5 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "target_id and reason (>= 5 characters) are required", false, nil)
		return
	}

	level, okLevel := mapKillSwitchLevel(req.TargetLevel)
	if !okLevel {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "target_level must be VIRTUAL_KEY, PROJECT, PROVIDER_CONNECTION, or EXTENSION", false, nil)
		return
	}

	var orgID string
	if level == killswitch.LevelExtensionInstallation && sc.IsOperator {
		orgID = ""
	} else {
		orgID, ok = s.resolveTargetOrgID(w, r, sc)
		if !ok {
			return
		}
	}

	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionKillSwitchTrigger); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	// Cross-tenant & scope lookup (AUTH-15). For EXTENSION, authorize + check multi-tenant OPERATOR BEFORE lookup to prevent global ID enumeration.
	var scopeProj string
	var expectedConfirmSlug string
	switch level {
	case killswitch.LevelVirtualKey:
		var rowOrg, pid string
		err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id, project_id FROM virtual_keys WHERE id = ?`), targetID).Scan(&rowOrg, &pid)
		})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && rowOrg != orgID) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "virtual key not found", false, nil)
			return
		}
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking virtual key", true, nil)
			return
		}
		scopeProj = pid
	case killswitch.LevelProviderConnection:
		var rowOrg string
		var ownerProj sql.NullString
		err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id, owner_project_id FROM provider_connections WHERE id = ?`), targetID).Scan(&rowOrg, &ownerProj)
		})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && rowOrg != orgID) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
			return
		}
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking provider connection", true, nil)
			return
		}
		if ownerProj.Valid {
			scopeProj = ownerProj.String
		}
	case killswitch.LevelProjectOrOrgFreeze:
		if targetID != orgID {
			var rowOrg, slug string
			err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
				return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id, slug FROM projects WHERE id = ?`), targetID).Scan(&rowOrg, &slug)
			})
			if errors.Is(err, sql.ErrNoRows) || (err == nil && rowOrg != orgID) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "project not found", false, nil)
				return
			}
			if err != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking project", true, nil)
				return
			}
			expectedConfirmSlug = slug
			scopeProj = targetID
		} else {
			var orgSlug string
			err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
				return q.QueryRowContext(r.Context(), s.rebind(`SELECT slug FROM organizations WHERE id = ? AND status NOT IN ('DELETING', 'PENDING_ERASURE')`), orgID).Scan(&orgSlug)
			})
			if errors.Is(err, sql.ErrNoRows) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
				return
			}
			if err != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking organization", true, nil)
				return
			}
			expectedConfirmSlug = orgSlug
		}
	case killswitch.LevelExtensionInstallation:
		if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{OrgID: orgID}) {
			return
		}
		if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
			return
		}
		var exists int
		err := s.db.QueryRowContext(r.Context(), s.rebind(`SELECT 1 FROM extension_installations WHERE id = ?`), targetID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
			return
		}
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking extension installation", true, nil)
			return
		}
	}

	if level != killswitch.LevelExtensionInstallation {
		if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{OrgID: orgID, ProjectID: scopeProj}) {
			return
		}
	}
	if level == killswitch.LevelProjectOrOrgFreeze && strings.TrimSpace(req.ConfirmSlug) != expectedConfirmSlug {
		msg := "confirm_slug must match target project slug"
		if targetID == orgID {
			msg = "confirm_slug must match target organization slug"
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "confirm_slug_mismatch", "invalid_request_error", msg, false, nil)
		return
	}
	if s.killSwitch == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "kill_switch_unavailable", "upstream_error", "kill-switch registry is not configured", true, nil)
		return
	}

	abortStreams := true
	if req.AbortActiveStreams != nil {
		abortStreams = *req.AbortActiveStreams
	}

	var ksOrg *string
	if orgID != "" {
		ksOrg = &orgID
	}

	_, severedCount, err := s.killSwitch.TriggerWithSeveredCount(r.Context(), killswitch.TriggerParams{
		OrgID:                  ksOrg,
		ProjectID:              scopeProj,
		Level:                  level,
		TargetID:               targetID,
		Reason:                 reason,
		TriggeredByPrincipalID: sc.Actor.PrincipalID,
		EntryPoint:             port.AuditEntryPointAdminAPI,
		RequestID:              ptrOrNil(requestIDFromContext(r.Context())),
		AbortActiveStreams:     &abortStreams,
	})
	if err != nil {
		switch {
		case errors.Is(err, killswitch.ErrPermissionDenied):
			writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", err.Error(), false, nil)
		case errors.Is(err, killswitch.ErrAlreadyActive):
			writeErrorEnvelope(w, r, http.StatusConflict, "kill_switch_already_active", "conflict_error", err.Error(), false, nil)
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "kill-switch target not found", false, nil)
		case errors.Is(err, port.ErrInvalidInput):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed triggering kill-switch", true, nil)
		}
		return
	}
	configEpoch := int64(0)
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
		if curSnap := s.snapshots.Current(); curSnap != nil {
			configEpoch = curSnap.Epoch
		}
	}
	if configEpoch == 0 {
		qFn := func(q adminDBQuerier) error {
			return q.QueryRowContext(r.Context(), `SELECT COALESCE(MAX(config_epoch), 1) FROM config_changelog`).Scan(&configEpoch)
		}
		if orgID == "" || ksOrg == nil {
			_ = s.withOperatorReadTx(r.Context(), qFn)
		} else {
			_ = s.withOrgReadTx(r.Context(), orgID, qFn)
		}
	}

	affectedCount := s.countKillSwitchAffectedEntities(r.Context(), orgID, ksOrg == nil, level, targetID)
	writeJSON(w, http.StatusOK, killSwitchTriggerResponseDTO{
		ConfigEpoch:           configEpoch,
		SeveredStreamsCount:   severedCount,
		AffectedEntitiesCount: affectedCount,
	})
}

func (s *Server) handleListKillSwitches(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	activeOnly := true
	if raw := strings.TrimSpace(r.URL.Query().Get("active_only")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "active_only must be true or false", false, nil)
			return
		}
		activeOnly = parsed
	}
	qOrg := requestedTargetOrgID(r)
	instanceOnly := sc.IsOperator && qOrg == "" && sc.OrgID == ""
	if instanceOnly {
		if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{}) {
			return
		}
		if s.killSwitch == nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "kill_switch_unavailable", "upstream_error", "kill-switch registry is not configured", true, nil)
			return
		}
		switches, err := s.killSwitch.ListInstance(r.Context(), activeOnly)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing instance kill switches", true, nil)
			return
		}
		if switches == nil {
			switches = []killswitch.KillSwitch{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": switches})
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	if s.killSwitch == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "kill_switch_unavailable", "upstream_error", "kill-switch registry is not configured", true, nil)
		return
	}
	switches, err := s.killSwitch.ListWithFilter(r.Context(), killswitch.ListFilter{OrgID: orgID, AllowInstanceScope: sc.IsOperator, ActiveOnly: activeOnly})
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing kill switches", true, nil)
		return
	}
	if switches == nil {
		switches = []killswitch.KillSwitch{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": switches})
}

func (s *Server) handleClearKillSwitch(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var req clearKillSwitchRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if req.ExpectedVersion < 1 || len([]rune(strings.TrimSpace(req.ClearReason))) < 5 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "expected_version >= 1 and clear_reason (>= 5 characters) are required", false, nil)
		return
	}
	// Serialize clear with the quarantine transaction so an operator cannot
	// remove the abort barrier while the installation is still serving-active.
	s.quarantineMu.Lock()
	defer s.quarantineMu.Unlock()
	if s.killSwitch == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "kill_switch_unavailable", "upstream_error", "kill-switch registry is not configured", true, nil)
		return
	}
	id := strings.TrimSpace(r.PathValue("switchId"))
	qOrg := requestedTargetOrgID(r)
	instanceOnly := sc.IsOperator && qOrg == "" && sc.OrgID == ""
	var orgID string
	var ks *killswitch.KillSwitch
	var err error
	if instanceOnly {
		if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{}) {
			return
		}
		ks, err = s.killSwitch.GetInstance(r.Context(), id)
	} else {
		orgID, ok = s.resolveTargetOrgID(w, r, sc)
		if !ok {
			return
		}
		if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{OrgID: orgID}) {
			return
		}
		ks, err = s.killSwitch.Get(r.Context(), orgID, id)
		if errors.Is(err, port.ErrNotFound) && sc.IsOperator && strings.TrimSpace(r.URL.Query().Get("org_id")) == "" {
			if !s.authorize(w, r, sc, rbac.ActionKillSwitchTrigger, rbac.TargetScope{}) {
				return
			}
			instanceOnly = true
			ks, err = s.killSwitch.GetInstance(r.Context(), id)
		}
	}
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "kill switch not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading kill switch", true, nil)
		return
	}
	if ks.Version != req.ExpectedVersion {
		writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "kill switch version changed; reload before clearing", false, map[string]any{"current_version": ks.Version})
		return
	}
	if status, code, msg := s.verifyKillSwitchClearBarrier(r.Context(), ks); status != 0 {
		cat := "upstream_error"
		retryable := status >= 500
		if status == http.StatusNotFound {
			cat = "not_found_error"
		}
		writeErrorEnvelope(w, r, status, code, cat, msg, retryable, nil)
		return
	}
	var orgPtr *string
	if !instanceOnly {
		orgPtr = &orgID
	}
	if orgPtr != nil && s.fourEyes != nil {
		needFE, feErr := s.fourEyes.RequiresFourEyes(r.Context(), orgPtr)
		if feErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking four-eyes policy", true, nil)
			return
		}
		if needFE {
			payloadBytes, _ := json.Marshal(map[string]any{
				"expected_version": req.ExpectedVersion,
				"clear_reason":     req.ClearReason,
			})
			cr, crErr := s.fourEyes.Initiate(r.Context(), foureyes.InitiateParams{
				OrgID:                orgPtr,
				ActionType:           foureyes.ActionKillSwitchClear,
				TargetType:           "kill_switch",
				TargetID:             id,
				PayloadJSON:          payloadBytes,
				InitiatorPrincipalID: sc.Actor.PrincipalID,
				RequestID:            ptrOrNil(requestIDFromContext(r.Context())),
			})
			if crErr != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed initiating four-eyes kill-switch clear request", true, nil)
				return
			}
			w.Header().Set("ETag", FormatETag(cr.Version))
			writeJSON(w, http.StatusAccepted, cr)
			return
		}
	}
	cleared, err := s.killSwitch.Clear(r.Context(), killswitch.ClearParams{
		OrgID: orgPtr, KillSwitchID: id, ExpectedVersion: req.ExpectedVersion,
		ClearedByPrincipalID: sc.Actor.PrincipalID, ClearReason: req.ClearReason,
		EntryPoint: port.AuditEntryPointAdminAPI, RequestID: ptrOrNil(requestIDFromContext(r.Context())),
	})
	if err != nil {
		switch {
		case errors.Is(err, killswitch.ErrPermissionDenied), errors.Is(err, rbac.ErrPermissionDenied):
			writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "insufficient role permission", false, nil)
		case errors.Is(err, port.ErrNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "kill switch not found", false, nil)
		case errors.Is(err, port.ErrVersionConflict):
			writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "kill switch version changed; reload before clearing", false, nil)
		case errors.Is(err, killswitch.ErrAlreadyCleared):
			writeErrorEnvelope(w, r, http.StatusConflict, "kill_switch_already_cleared", "conflict_error", err.Error(), false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed clearing kill switch", true, nil)
		}
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	writeJSON(w, http.StatusOK, cleared)
}

func (s *Server) verifyKillSwitchClearBarrier(ctx context.Context, ks *killswitch.KillSwitch) (int, string, string) {
	if ks == nil || ks.Level != killswitch.LevelExtensionInstallation {
		return 0, "", ""
	}
	installation, _, loadErr := s.loadExtensionInstallationDTO(ctx, ks.TargetID)
	if errors.Is(loadErr, port.ErrNotFound) {
		return http.StatusNotFound, "resource_not_found", "extension installation not found"
	}
	if loadErr != nil {
		return http.StatusInternalServerError, "internal_error", "failed loading extension installation before clearing quarantine barrier"
	}
	if installation.State == installer.StateQuarantined && s.snapshots != nil {
		if err := s.snapshots.Refresh(ctx); err != nil {
			return http.StatusServiceUnavailable, "quarantine_snapshot_refresh_failed", "serving snapshot could not confirm quarantine; emergency barrier remains active"
		}
	}
	return 0, "", ""
}

func (s *Server) handleQueryBlastRadius(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	tType := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("target_type")))
	targetID := strings.TrimSpace(r.URL.Query().Get("target_id"))
	if targetID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "target_type and target_id are required", false, nil)
		return
	}
	if tType != "EXTENSION" && tType != "PROVIDER_CONNECTION" && tType != "PROJECT" && tType != "VIRTUAL_KEY" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "target_type must be EXTENSION, PROVIDER_CONNECTION, PROJECT, or VIRTUAL_KEY", false, nil)
		return
	}

	qOrg := requestedTargetOrgID(r)
	allowInstanceScope := tType == "EXTENSION" && sc.IsOperator && sc.OrgID == "" && qOrg == ""
	var orgID string
	if allowInstanceScope {
		orgID = ""
	} else {
		orgID, ok = s.resolveTargetOrgID(w, r, sc)
		if !ok {
			return
		}
	}
	if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	var targetProjectID string
	switch tType {
	case "EXTENSION":
		if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
			return
		}
	case "PROVIDER_CONNECTION":
		var rowOrg string
		var ownerProj sql.NullString
		err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id, owner_project_id FROM provider_connections WHERE id = ? AND org_id = ?`), targetID, orgID).Scan(&rowOrg, &ownerProj)
		})
		if errors.Is(err, sql.ErrNoRows) {
			var traceProjID string
			traceErr := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
				return q.QueryRowContext(r.Context(), s.rebind(`SELECT project_id FROM request_traces_meta WHERE org_id = ? AND connection_id = ? LIMIT 1`), orgID, targetID).Scan(&traceProjID)
			})
			if errors.Is(traceErr, sql.ErrNoRows) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
				return
			}
			if traceErr != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating provider connection", true, nil)
				return
			}
			targetProjectID = traceProjID
		} else if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating provider connection", true, nil)
			return
		} else if ownerProj.Valid && ownerProj.String != "" {
			targetProjectID = ownerProj.String
		}
		if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: orgID, ProjectID: targetProjectID}) {
			return
		}
	case "PROJECT":
		var rowOrg string
		err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id FROM projects WHERE id = ? AND status NOT IN ('DELETING', 'PENDING_ERASURE')`), targetID).Scan(&rowOrg)
		})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && rowOrg != orgID) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "project not found", false, nil)
			return
		}
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating project", true, nil)
			return
		}
		targetProjectID = targetID
		if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: orgID, ProjectID: targetProjectID}) {
			return
		}
	case "VIRTUAL_KEY":
		var rowOrg string
		err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id, project_id FROM virtual_keys WHERE id = ?`), targetID).Scan(&rowOrg, &targetProjectID)
		})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && rowOrg != orgID) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "virtual key not found", false, nil)
			return
		}
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating virtual key", true, nil)
			return
		}
		if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: orgID, ProjectID: targetProjectID}) {
			return
		}
	}

	sinceStr := strings.TrimSpace(r.URL.Query().Get("since"))
	if sinceStr == "" {
		sinceStr = "168h"
	}
	dur, err := time.ParseDuration(sinceStr)
	if err != nil || dur <= 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "since must be a valid positive Go duration (e.g. 24h, 168h)", false, nil)
		return
	}

	nowMs := s.nowMs()
	q := audit.BlastRadiusQuery{
		OrgID:              orgID,
		AllowInstanceScope: allowInstanceScope,
		ProjectID:          targetProjectID,
		FromMs:             nowMs - dur.Milliseconds(),
		ToMs:               nowMs,
	}
	switch tType {
	case "EXTENSION":
		q.ExtensionInstallationID = targetID
	case "PROVIDER_CONNECTION":
		q.ConnectionID = targetID
	case "PROJECT":
		q.ProjectID = targetID
	case "VIRTUAL_KEY":
		q.VirtualKeyID = targetID
	}

	report, err := audit.QueryBlastRadius(r.Context(), s.db, q)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed querying blast radius", true, nil)
		return
	}

	connSet := make(map[string]struct{})
	for _, tr := range report.Traces {
		if tr.ConnectionID != nil && *tr.ConnectionID != "" {
			connSet[*tr.ConnectionID] = struct{}{}
		}
	}
	if tType == "PROVIDER_CONNECTION" && report.TotalTraceCount > 0 {
		connSet[targetID] = struct{}{}
	}
	connections := make([]string, 0, len(connSet))
	for cid := range connSet {
		connections = append(connections, cid)
	}
	sort.Strings(connections)

	orgs := report.AffectedOrgs
	if orgs == nil {
		orgs = []string{}
	}
	projs := report.AffectedProjects
	if projs == nil {
		projs = []string{}
	}
	if tType == "PROJECT" {
		projs = appendUniqueString(projs, targetID)
		sort.Strings(projs)
	}
	vks := report.AffectedVirtualKeys
	if vks == nil {
		vks = []string{}
	}
	if tType == "VIRTUAL_KEY" {
		vks = appendUniqueString(vks, targetID)
		sort.Strings(vks)
	}

	writeJSON(w, http.StatusOK, blastRadiusResponseDTO{
		Organizations: orgs,
		Projects:      projs,
		VirtualKeys:   vks,
		Connections:   connections,
	})
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func mapKillSwitchLevel(raw string) (killswitch.Level, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "VIRTUAL_KEY":
		return killswitch.LevelVirtualKey, true
	case "PROJECT", "PROJECT_OR_ORG_FREEZE":
		return killswitch.LevelProjectOrOrgFreeze, true
	case "PROVIDER_CONNECTION":
		return killswitch.LevelProviderConnection, true
	case "EXTENSION", "EXTENSION_INSTALLATION":
		return killswitch.LevelExtensionInstallation, true
	default:
		return "", false
	}
}

func (s *Server) countKillSwitchAffectedEntities(ctx context.Context, orgID string, instanceWide bool, level killswitch.Level, targetID string) int {
	var cnt int
	switch level {
	case killswitch.LevelVirtualKey:
		return 1
	case killswitch.LevelProviderConnection:
		_ = s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
			return q.QueryRowContext(ctx, s.rebind(`SELECT COUNT(*) FROM model_deployments WHERE org_id = ? AND connection_id = ?`), orgID, targetID).Scan(&cnt)
		})
		if cnt < 1 {
			return 1
		}
		return cnt
	case killswitch.LevelExtensionInstallation:
		if instanceWide {
			if s.dialect == port.DialectPostgres {
				tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
				if err == nil {
					defer func() { _ = tx.Rollback() }()
					if orgIDs, lerr := port.ListOrgIDsTx(ctx, tx, s.dialect); lerr == nil {
						for _, oid := range orgIDs {
							if rerr := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); rerr != nil {
								break
							}
							var n int
							if qerr := tx.QueryRowContext(ctx, s.rebind(`
								SELECT COUNT(*)
								FROM provider_connections pc
								JOIN provider_adapters pa ON pa.id = pc.adapter_id
								WHERE pa.installation_id = ? AND pc.org_id = ?`), targetID, oid).Scan(&n); qerr == nil {
								cnt += n
							}
						}
					}
				}
			} else {
				_ = s.withOperatorReadTx(ctx, func(q adminDBQuerier) error {
					return q.QueryRowContext(ctx, s.rebind(`
					SELECT COUNT(*)
					FROM provider_connections pc
					JOIN provider_adapters pa ON pa.id = pc.adapter_id
					WHERE pa.installation_id = ?`), targetID).Scan(&cnt)
				})
			}
		} else {
			_ = s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
				return q.QueryRowContext(ctx, s.rebind(`
				SELECT COUNT(*)
				FROM provider_connections pc
				JOIN provider_adapters pa ON pa.id = pc.adapter_id
				WHERE pa.installation_id = ? AND pc.org_id = ?`), targetID, orgID).Scan(&cnt)
			})
		}
		if cnt < 1 {
			return 1
		}
		return cnt
	case killswitch.LevelProjectOrOrgFreeze:
		_ = s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
			if targetID == orgID {
				return q.QueryRowContext(ctx, s.rebind(`SELECT COUNT(*) FROM virtual_keys WHERE org_id = ? AND state IN ('CREATED_ACTIVE', 'ROTATING_DUAL_VALID')`), orgID).Scan(&cnt)
			}
			return q.QueryRowContext(ctx, s.rebind(`SELECT COUNT(*) FROM virtual_keys WHERE org_id = ? AND project_id = ? AND state IN ('CREATED_ACTIVE', 'ROTATING_DUAL_VALID')`), orgID, targetID).Scan(&cnt)
		})
		if cnt < 1 {
			return 1
		}
		return cnt
	default:
		return 1
	}
}

// handleQuarantineExtension atomically quarantines a global extension
// installation: the kill-switch barrier, QUARANTINED state flip, audit,
// changelog, and one deduplicated webhook fanout commit in a single
// transaction (TP-IMP-0053/FND-008; replaces the legacy two-transaction
// trigger-then-quarantine sequence).
func (s *Server) handleQuarantineExtension(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	insID := strings.TrimSpace(r.PathValue("installationId"))
	if insID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
		return
	}
	var req rollbackExtensionRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionQuarantine, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !sc.IsOperator {
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "global extension quarantine requires an instance OPERATOR", false, nil)
		return
	}
	if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
		return
	}
	// Serialize authorized quarantine requests so a request-created barrier
	// cannot be mistaken for a concurrent quarantine request's barrier.
	s.quarantineMu.Lock()
	defer s.quarantineMu.Unlock()
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len([]rune(reason)) < 5 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "reason must be at least 5 characters", false, nil)
		return
	}
	if s.installer == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "extension_installer_unavailable", "extension_error", "extension installer is not configured", true, nil)
		return
	}
	cur, _, err := s.loadExtensionInstallationDTO(r.Context(), insID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading extension installation", true, nil)
		return
	}
	if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, cur)
		return
	}
	if s.killSwitch == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "kill_switch_unavailable", "upstream_error", "extension quarantine requires the emergency kill-switch registry", true, nil)
		return
	}
	abortStreams := true
	// Single atomic transaction: barrier + QUARANTINED flip + audit +
	// changelog + one deduped webhook fanout (FND-008/FND-009). A stale
	// version rolls back everything, so no orphan barrier can strand.
	_, _, killErr := s.killSwitch.TriggerExtensionQuarantine(r.Context(), killswitch.TriggerParams{
		Level: killswitch.LevelExtensionInstallation, TargetID: insID, Reason: reason,
		TriggeredByPrincipalID: sc.Actor.PrincipalID, EntryPoint: port.AuditEntryPointAdminAPI,
		RequestID: ptrOrNil(requestIDFromContext(r.Context())), AbortActiveStreams: &abortStreams,
	}, expectedVer)
	if errors.Is(killErr, killswitch.ErrAlreadyActive) {
		// Barrier (and possibly the quarantine flip) already committed:
		// re-assert the abort barrier idempotently, then succeed below.
		if _, berr := s.killSwitch.EnsureActiveAbortBarrier(r.Context(), killswitch.LevelExtensionInstallation, insID, nil); berr != nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "quarantine_kill_switch_failed", "upstream_error", "extension quarantine could not establish its emergency stream barrier", true, nil)
			return
		}
		killErr = nil
	}
	if errors.Is(killErr, port.ErrVersionConflict) {
		latest, _, latestErr := s.loadExtensionInstallationDTO(r.Context(), insID)
		if latestErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading extension installation", true, nil)
			return
		}
		writeOptimisticConflict(w, r, latest.Version, latest)
		return
	}
	if errors.Is(killErr, killswitch.ErrInstallationNotQuarantinable) {
		latest, _, latestErr := s.loadExtensionInstallationDTO(r.Context(), insID)
		if latestErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading extension installation", true, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusConflict, "invalid_state_transition", "conflict_error", "extension installation cannot be quarantined from its current state", false, latest)
		return
	}
	if killErr != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "quarantine_kill_switch_failed", "upstream_error", "extension quarantine could not establish its emergency stream barrier", true, nil)
		return
	}
	if s.snapshots != nil {
		if err := s.snapshots.Refresh(r.Context()); err != nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "quarantine_snapshot_refresh_failed", "upstream_error", "extension quarantine committed but its serving snapshot could not be refreshed; emergency barrier remains active", true, nil)
			return
		}
	}
	quarantined, _, err := s.loadExtensionInstallationDTO(r.Context(), insID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading quarantined extension", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(quarantined.Version))
	writeJSON(w, http.StatusOK, quarantined)
}
