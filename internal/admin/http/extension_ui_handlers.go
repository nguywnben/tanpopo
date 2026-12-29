// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	extensionui "github.com/nguywnben/tanpopo/internal/extension/ui"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Declarative extension UI handlers (TP-IMP-0087, FEAT-104, ADR-CAND-15):
// GET /admin/v1/ui-descriptors, GET .../ui-data/{sourceId}, and
// POST .../ui-actions/{actionId}. Descriptor validation is authoritative
// in internal/extension/ui; stored bytes are re-validated at render time
// and any failure surfaces as 422 invalid_declarative_ui_schema. Secret
// slot values travel only browser -> action executor (Vault/broker path)
// and are never echoed in ui-data/ui-action responses or audit metadata
// (CTV-SEC-10). Declared required_permission codes are 3-segment
// ABAC-style codes forwarded to the data/action ports; the host RBAC
// route gate (extension:read / extension:approve_capability) is the
// enforced host-side authorization in this slice.

type extensionUIDescriptorEnvelope struct {
	InstallationID string          `json:"installation_id"`
	PackageID      string          `json:"package_id"`
	SchemaVersion  string          `json:"schema_version"`
	Descriptor     json.RawMessage `json:"descriptor"`
}

type extensionUIPageMeta struct {
	NextCursor *string `json:"next_cursor"`
	HasMore    bool    `json:"has_more"`
}

type extensionUIDescriptorListResponse struct {
	Items []extensionUIDescriptorEnvelope `json:"items"`
	Page  extensionUIPageMeta             `json:"page"`
}

type extensionUIActionRequest struct {
	Values      map[string]any    `json:"values"`
	SecretSlots map[string]string `json:"secret_slots"`
}

func (s *Server) extensionUIServiceUnavailable(w http.ResponseWriter, r *http.Request) {
	writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "extension_ui_unavailable", "extension_error", "declarative extension UI service is not configured", true, nil)
}

func (s *Server) handleListExtensionUIDescriptors(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	if s.extensionUI == nil {
		s.extensionUIServiceUnavailable(w, r)
		return
	}
	installationFilter := strings.TrimSpace(r.URL.Query().Get("installation_id"))
	slotFilter := strings.TrimSpace(r.URL.Query().Get("slot"))
	if slotFilter != "" {
		valid := false
		for _, kind := range extensionui.AllSlotKinds() {
			if slotFilter == string(kind) {
				valid = true
				break
			}
		}
		if !valid {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unknown declarative UI slot filter", false, nil)
			return
		}
	}
	filterHash := sha256HexString("extension_ui_descriptors|" + installationFilter + "|" + slotFilter)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "extension_ui_descriptors", orgID, filterHash)
	if !ok {
		return
	}

	entries, err := s.extensionUI.ListForOrg(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing declarative UI descriptors", true, nil)
		return
	}
	type envelopeWithCursor struct {
		envelope  extensionUIDescriptorEnvelope
		createdMs int64
		key       string
	}
	seen := map[string]bool{}
	var envelopes []envelopeWithCursor
	for _, entry := range entries {
		if installationFilter != "" && entry.InstallationID != installationFilter {
			continue
		}
		key := entry.InstallationID + "|" + entry.Row.DescriptorSHA256
		if seen[key] {
			continue
		}
		seen[key] = true
		descriptor, _, verr := extensionui.Validate(entry.Row.DescriptorJSON)
		if verr != nil {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, extensionui.CanonicalErrorInvalidDeclarativeUI, "extension_error", "stored declarative UI descriptor is invalid", false, nil)
			return
		}
		if slotFilter != "" {
			found := false
			for _, contribution := range descriptor.Contributions {
				if string(contribution.Slot) == slotFilter {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		envelopes = append(envelopes, envelopeWithCursor{
			envelope: extensionUIDescriptorEnvelope{
				InstallationID: entry.InstallationID,
				PackageID:      entry.PackageID,
				SchemaVersion:  extensionui.SchemaVersion,
				Descriptor:     json.RawMessage(entry.Row.DescriptorJSON),
			},
			createdMs: entry.Row.CreatedMs,
			key:       key,
		})
	}
	start := 0
	if cur != nil {
		start = len(envelopes)
		for i, item := range envelopes {
			if item.key == cur.LastID {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	hasMore := false
	if end < len(envelopes) {
		hasMore = true
	} else {
		end = len(envelopes)
	}
	items := make([]extensionUIDescriptorEnvelope, 0, end-start)
	for _, item := range envelopes[start:end] {
		items = append(items, item.envelope)
	}
	var nextCursor *string
	if hasMore && end > start {
		last := envelopes[end-1]
		tok, curErr := encodePaginationCursor(s.cursorSecret, "extension_ui_descriptors", orgID, filterHash, last.createdMs, last.key)
		if curErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding cursor", true, nil)
			return
		}
		nextCursor = &tok
	}
	writeJSON(w, http.StatusOK, extensionUIDescriptorListResponse{
		Items: items,
		Page:  extensionUIPageMeta{NextCursor: nextCursor, HasMore: hasMore},
	})
}

func (s *Server) handleFetchExtensionUIData(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if s.extensionUI == nil {
		s.extensionUIServiceUnavailable(w, r)
		return
	}
	installationID := strings.TrimSpace(r.PathValue("installationId"))
	sourceID := strings.TrimSpace(r.PathValue("sourceId"))
	if installationID == "" || sourceID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension data source not found", false, nil)
		return
	}
	payload, _, err := s.extensionUI.FetchDataSource(r.Context(), orgID, installationID, sourceID)
	if err != nil {
		s.writeExtensionUIError(w, r, err, "extension data source not found")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (s *Server) handleInvokeExtensionUIAction(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	installationID := strings.TrimSpace(r.PathValue("installationId"))
	actionID := strings.TrimSpace(r.PathValue("actionId"))
	if installationID == "" || actionID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension action not found", false, nil)
		return
	}
	var req extensionUIActionRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if s.extensionUI == nil {
		s.extensionUIServiceUnavailable(w, r)
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	curDTO, _, err := s.loadExtensionInstallationDTO(r.Context(), installationID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading installation", true, nil)
		return
	}
	if curDTO.Version != expectedVer {
		writeOptimisticConflict(w, r, curDTO.Version, curDTO)
		return
	}
	descriptor, _, packageID, err := s.extensionUI.LoadForInstallation(r.Context(), installationID)
	if err != nil {
		s.writeExtensionUIError(w, r, err, "extension installation not found")
		return
	}
	action := descriptor.ActionByID(actionID)
	if action == nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension action not found", false, nil)
		return
	}
	// Mutating declarative actions escalate to the capability-approval
	// host permission; read-safe actions stay on the read gate above.
	if action.RiskClass != extensionui.RiskReadSafe {
		if !s.authorize(w, r, sc, rbac.ActionExtensionApprove, rbac.TargetScope{OrgID: orgID}) {
			return
		}
	}
	values := req.Values
	if values == nil {
		values = map[string]any{}
	}
	secrets := req.SecretSlots
	if secrets == nil {
		secrets = map[string]string{}
	}
	out, _, err := s.extensionUI.DispatchAction(r.Context(), extensionui.ActionInvocation{
		OrgID:          orgID,
		InstallationID: installationID,
		PackageID:      packageID,
		ActionID:       actionID,
		ActorID:        sc.Actor.PrincipalID,
		Values:         values,
		Secrets:        secrets,
	}, descriptor)
	if err != nil {
		s.writeExtensionUIError(w, r, err, "extension action not found")
		return
	}
	secretSlotNames := make([]string, 0, len(secrets))
	for name := range secrets {
		secretSlotNames = append(secretSlotNames, name)
	}
	s.emitSecurityAudit(r.Context(), sc, "extension.ui_action_invoked", map[string]any{
		"installation_id": installationID,
		"package_id":      packageID,
		"action_id":       actionID,
		"risk_class":      action.RiskClass,
		"secret_slots":    secretSlotNames,
	})
	w.Header().Set("Cache-Control", "no-store")
	if len(out) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (s *Server) writeExtensionUIError(w http.ResponseWriter, r *http.Request, err error, notFoundMessage string) {
	switch {
	case errors.Is(err, extensionui.ErrDescriptorNotFound),
		errors.Is(err, extensionui.ErrUnknownDataSource),
		errors.Is(err, extensionui.ErrUnknownAction),
		errors.Is(err, port.ErrNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", notFoundMessage, false, nil)
	case errors.Is(err, extensionui.ErrFourEyesStagingUnavailable):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "four_eyes_approval_required", "permission_error", "high-risk declarative actions require four-eyes staging, which is not wired for extension UI actions yet", false, nil)
	case errors.Is(err, extensionui.ErrSecretPayloadMisuse):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, extensionui.CanonicalErrorInvalidDeclarativeUI, "extension_error", "secret values must travel only through the secret_slots channel", false, nil)
	case errors.Is(err, extensionui.ErrInvalidDescriptor):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, extensionui.CanonicalErrorInvalidDeclarativeUI, "extension_error", "declarative UI descriptor is invalid", false, nil)
	case errors.Is(err, extensionui.ErrProviderUnavailable):
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "extension_ui_provider_unavailable", "extension_error", "no host provider is wired for this declarative UI operation", true, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "declarative UI operation failed", true, nil)
	}
}
