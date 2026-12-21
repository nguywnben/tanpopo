// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type capabilityProfileDTO struct {
	Streaming         bool `json:"streaming"`
	ToolCalling       bool `json:"tool_calling"`
	ParallelToolCalls bool `json:"parallel_tool_calls"`
	StrictJSONSchema  bool `json:"strict_json_schema"`
	JSONObject        bool `json:"json_object"`
	Vision            bool `json:"vision"`
	AudioInput        bool `json:"audio_input"`
	DocumentInput     bool `json:"document_input"`
	Reasoning         bool `json:"reasoning"`
	PromptCaching     bool `json:"prompt_caching"`
	Embeddings        bool `json:"embeddings"`
	Rerank            bool `json:"rerank"`
}

type logicalModelDTO struct {
	ID              string               `json:"id"`
	Slug            string               `json:"slug"`
	DisplayName     string               `json:"display_name"`
	ContextWindow   int64                `json:"context_window"`
	MaxOutputTokens int64                `json:"max_output_tokens"`
	AssuranceTier   string               `json:"assurance_tier"`
	Capabilities    capabilityProfileDTO `json:"capabilities"`
	// LC-02 lifecycle + weights-license metadata (TP-IMP-0064).
	State                       string   `json:"state,omitempty"`
	Version                     int64    `json:"version,omitempty"`
	SPDXLicenseID               *string  `json:"spdx_license_id,omitempty"`
	LicenseClass                string   `json:"license_class,omitempty"`
	RestrictedJurisdictions     []string `json:"restricted_jurisdictions,omitempty"`
	OutputDistillationProhibited bool    `json:"output_distillation_prohibited,omitempty"`
	SunsetAtMs                  *int64   `json:"sunset_at_ms,omitempty"`
	ReplacementModelSlug        *string  `json:"replacement_model_slug,omitempty"`
}

type createLogicalModelRequest struct {
	ID              string                `json:"id"`
	Slug            string                `json:"slug"`
	DisplayName     string                `json:"display_name"`
	ProjectID       string                `json:"project_id"`
	ModalityKind    string                `json:"modality_kind"`
	ContextWindow   int64                 `json:"context_window"`
	MaxOutputTokens int64                 `json:"max_output_tokens"`
	AssuranceTier   string                `json:"assurance_tier"`
	Capabilities    *capabilityProfileDTO `json:"capabilities"`
}

type rateCardNanoUSDDTO struct {
	InputTokenNanoUSD      int64  `json:"input_token_nano_usd"`
	OutputTokenNanoUSD     int64  `json:"output_token_nano_usd"`
	CacheReadTokenNanoUSD  int64  `json:"cache_read_token_nano_usd"`
	CacheWriteTokenNanoUSD int64  `json:"cache_write_token_nano_usd"`
	ReasoningTokenNanoUSD  int64  `json:"reasoning_token_nano_usd"`
	ImageUnitNanoUSD       int64  `json:"image_unit_nano_usd"`
	AudioSecNanoUSD        int64  `json:"audio_sec_nano_usd"`
	DocumentPageNanoUSD    int64  `json:"document_page_nano_usd"`
	SelfHostedZeroRate     bool   `json:"self_hosted_zero_rate"`
	TokenRateUnit          string `json:"token_rate_unit,omitempty"`
}

type storedPricingDocument struct {
	PricingSchemaVersion     int    `json:"pricing_schema_version,omitempty"`
	TokenRateUnit            string `json:"token_rate_unit,omitempty"`
	EnvID                    string `json:"env_id,omitempty"`
	InputPer1MNanoUSD        int64  `json:"input_per_1m_nano_usd,omitempty"`
	OutputPer1MNanoUSD       int64  `json:"output_per_1m_nano_usd,omitempty"`
	CacheReadPer1MNanoUSD    int64  `json:"cache_read_per_1m_nano_usd,omitempty"`
	CacheWritePer1MNanoUSD   int64  `json:"cache_write_per_1m_nano_usd,omitempty"`
	ReasoningPer1MNanoUSD    int64  `json:"reasoning_per_1m_nano_usd,omitempty"`
	ImagePerUnitNanoUSD      int64  `json:"image_per_unit_nano_usd,omitempty"`
	AudioInputPerSecNanoUSD  int64  `json:"audio_input_per_sec_nano_usd,omitempty"`
	DocumentPageNanoUSD      int64  `json:"document_page_nano_usd,omitempty"`
	InputTokenNanoUSD        int64  `json:"input_token_nano_usd"`
	OutputTokenNanoUSD       int64  `json:"output_token_nano_usd"`
	CacheReadTokenNanoUSD    int64  `json:"cache_read_token_nano_usd,omitempty"`
	CacheWriteTokenNanoUSD   int64  `json:"cache_write_token_nano_usd,omitempty"`
	ReasoningTokenNanoUSD    int64  `json:"reasoning_token_nano_usd,omitempty"`
	ImageUnitNanoUSD         int64  `json:"image_unit_nano_usd,omitempty"`
	AudioSecNanoUSD          int64  `json:"audio_sec_nano_usd,omitempty"`
	DocumentPageTokenNanoUSD int64  `json:"document_page_token_nano_usd,omitempty"`
	SelfHostedZeroRate       bool   `json:"self_hosted_zero_rate,omitempty"`
}

type modelDeploymentDTO struct {
	ID                 string             `json:"id"`
	EnvID              string             `json:"env_id"`
	LogicalModelID     string             `json:"logical_model_id"`
	ConnectionID       string             `json:"connection_id"`
	ConnectionState    string             `json:"connection_state,omitempty"`
	UpstreamModelName  string             `json:"upstream_model_name"`
	DataRegion         string             `json:"data_region"`
	State              string             `json:"state"`
	// LC-02 lifecycle_state + entitlement scope (TP-IMP-0064).
	LifecycleState    string `json:"lifecycle_state,omitempty"`
	AvailabilityScope string `json:"availability_scope,omitempty"`
	IdleChunkTimeoutMs int64              `json:"idle_chunk_timeout_ms"`
	FirstByteTimeoutMs int64              `json:"first_byte_timeout_ms"`
	RateCard           rateCardNanoUSDDTO `json:"rate_card"`
	Version            int64              `json:"version"`
	// PTUCommitment is the TP-IMP-0062 / FEAT-016 reserved-capacity
	// commitment when one exists for this deployment (absent otherwise).
	Ptu        *ptuCommitmentDTO        `json:"ptu,omitempty"`
	RateCardV3 *deploymentRateCardV3DTO `json:"rate_card_v3,omitempty"`
}

type createDeploymentRequest struct {
	EnvID               string              `json:"env_id"`
	LogicalModelID      string              `json:"logical_model_id"`
	ConnectionID        string              `json:"connection_id"`
	UpstreamModelName   string              `json:"upstream_model_name"`
	DataRegion          string              `json:"data_region"`
	ActivateImmediately *bool               `json:"activate_immediately"`
	IdleChunkTimeoutMs  int64               `json:"idle_chunk_timeout_ms"`
	FirstByteTimeoutMs  int64               `json:"first_byte_timeout_ms"`
	RateCard            *rateCardNanoUSDDTO `json:"rate_card"`
}

type updateDeploymentRequest struct {
	State              *string             `json:"state"`
	IdleChunkTimeoutMs *int64              `json:"idle_chunk_timeout_ms"`
	FirstByteTimeoutMs *int64              `json:"first_byte_timeout_ms"`
	RateCard           *rateCardNanoUSDDTO `json:"rate_card"`
}

func (s *Server) handleListAdminModels(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	envFilter := strings.TrimSpace(r.URL.Query().Get("env_id"))
	if envFilter != "" {
		projID, found, err := s.lookupEnvironmentProject(r.Context(), orgID, envFilter)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating environment filter", true, nil)
			return
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
			return
		}
		if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
			return
		}
	} else {
		if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
			return
		}
	}

	filterHash := sha256HexString("models|" + envFilter)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "models", orgID, filterHash)
	if !ok {
		return
	}

	var q strings.Builder
	args := []any{orgID}
	q.WriteString(`
		SELECT id, canonical_slug, COALESCE(NULLIF(display_name, ''), canonical_slug), context_window, max_output_tokens, base_capabilities_json, created_at_ms,
		       state, version, spdx_license_id, license_class, restricted_jurisdictions_json,
		       output_distillation_prohibited, sunset_at_ms, replacement_model_slug
		FROM logical_models
		WHERE (org_id = ? OR org_id IS NULL)`)
	if cur != nil {
		q.WriteString(` AND (created_at_ms < ? OR (created_at_ms = ? AND id < ?))`)
		args = append(args, cur.CreatedMs, cur.CreatedMs, cur.LastID)
	}
	q.WriteString(` ORDER BY created_at_ms DESC, id DESC LIMIT ?`)
	args = append(args, limit+1)

	type modelRow struct {
		dto       logicalModelDTO
		createdMs int64
	}
	var items []modelRow
	var scanErr error
	if err := s.withOrgReadTx(r.Context(), orgID, func(qdb adminDBQuerier) error {
		rows, qerr := qdb.QueryContext(r.Context(), s.rebind(q.String()), args...)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id, slug, displayName, capsJSON string
				ctxWin, maxOut                  int64
				createdMs                       int64
				state, licenseClass             string
				version                         int64
				spdx, restrictions              sql.NullString
				distillationRaw                 any
				sunset                          sql.NullInt64
				replacement                     sql.NullString
			)
			if serr := rows.Scan(&id, &slug, &displayName, &ctxWin, &maxOut, &capsJSON, &createdMs,
				&state, &version, &spdx, &licenseClass, &restrictions, &distillationRaw, &sunset, &replacement); serr != nil {
				scanErr = serr
				return nil
			}
			var capsMap map[string]string
			if strings.TrimSpace(capsJSON) != "" {
				_ = json.Unmarshal([]byte(capsJSON), &capsMap)
			}
			dto := toLogicalModelDTO(id, slug, displayName, ctxWin, maxOut, "", capsMap)
			dto.State = state
			dto.Version = version
			dto.LicenseClass = licenseClass
			if spdx.Valid {
				v := spdx.String
				dto.SPDXLicenseID = &v
			}
			if restrictions.Valid && strings.TrimSpace(restrictions.String) != "" && restrictions.String != "[]" {
				var jurisdictions []string
				if jerr := json.Unmarshal([]byte(restrictions.String), &jurisdictions); jerr == nil {
					dto.RestrictedJurisdictions = jurisdictions
				}
			}
			switch dv := distillationRaw.(type) {
			case bool:
				dto.OutputDistillationProhibited = dv
			case int64:
				dto.OutputDistillationProhibited = dv != 0
			case int:
				dto.OutputDistillationProhibited = dv != 0
			}
			if sunset.Valid {
				v := sunset.Int64
				dto.SunsetAtMs = &v
			}
			if replacement.Valid {
				v := replacement.String
				dto.ReplacementModelSlug = &v
			}
			items = append(items, modelRow{dto: dto, createdMs: createdMs})
		}
		if ierr := rows.Err(); ierr != nil {
			return ierr
		}
		return rows.Close()
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing logical models", true, nil)
		return
	}
	if scanErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scanning logical model", true, nil)
		return
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	data := make([]logicalModelDTO, len(items))
	for i := range items {
		data[i] = items[i].dto
	}
	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		tok, curErr := encodePaginationCursor(s.cursorSecret, "models", orgID, filterHash, last.createdMs, last.dto.ID)
		if curErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding pagination cursor", true, nil)
			return
		}
		nextCursor = &tok
	}

	writeJSON(w, http.StatusOK, paginatedListEnvelope[logicalModelDTO]{
		Data:       data,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	})
}

func resolveBoundProjectScopeForAction(actor *rbac.Actor, orgID string, action rbac.Action) (string, bool) {
	if actor == nil || strings.TrimSpace(orgID) == "" {
		return "", false
	}
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeInstance && b.RoleName == rbac.RoleOperator && b.OrgID == nil {
			return "", false
		}
		if b.ScopeType == rbac.ScopeOrg && b.OrgID != nil && *b.OrgID == orgID {
			return "", false
		}
	}
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeProject && b.OrgID != nil && *b.OrgID == orgID && strings.TrimSpace(b.ScopeID) != "" {
			if rbac.Authorize(actor, action, rbac.TargetScope{OrgID: orgID, ProjectID: b.ScopeID}) == nil {
				return b.ScopeID, true
			}
		}
	}
	return "", false
}

func (s *Server) handleCreateAdminModel(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createLogicalModelRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(req.ProjectID)
	targetScope := rbac.TargetScope{OrgID: orgID}
	if projectID != "" {
		targetScope.ProjectID = projectID
	} else if pid, hasBoundProj := resolveBoundProjectScopeForAction(sc.Actor, orgID, rbac.ActionModelWrite); hasBoundProj {
		targetScope.ProjectID = pid
	}
	if !s.authorize(w, r, sc, rbac.ActionModelWrite, targetScope) {
		return
	}
	if projectID != "" {
		if _, err := s.storage.Tenancy().GetProject(r.Context(), orgID, projectID); err != nil {
			if errors.Is(err, port.ErrNotFound) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "project not found", false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating project", true, nil)
			return
		}
		if !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
			return
		}
	} else if !s.requireActiveOrg(w, r, orgID) {
		return
	}

	slug := strings.TrimSpace(req.Slug)
	if slug == "" || req.ContextWindow < 1 || req.MaxOutputTokens < 1 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "slug, positive context_window, and positive max_output_tokens are required", false, nil)
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = slug
	}
	assurance := strings.ToUpper(strings.TrimSpace(req.AssuranceTier))
	if assurance == "" {
		assurance = catalog.AssuranceDeclared
	}
	switch assurance {
	case catalog.AssuranceDeclared, catalog.AssuranceTested, catalog.AssuranceVerified:
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "assurance_tier must be DECLARED, TESTED, or VERIFIED", false, nil)
		return
	}
	caps := capabilityProfileDTO{}
	if req.Capabilities != nil {
		caps = *req.Capabilities
	}
	modality := strings.ToUpper(strings.TrimSpace(req.ModalityKind))
	if modality == "" {
		switch {
		case caps.Embeddings && !caps.Streaming:
			modality = catalog.ModalityEmbedding
		case caps.Rerank && !caps.Streaming:
			modality = catalog.ModalityRerank
		case caps.Vision || caps.AudioInput || caps.DocumentInput:
			modality = catalog.ModalityMultimodal
		default:
			modality = catalog.ModalityChat
		}
	}
	switch modality {
	case catalog.ModalityChat, catalog.ModalityEmbedding, catalog.ModalityRerank, catalog.ModalityMultimodal:
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "modality_kind must be CHAT, EMBEDDING, RERANK, or MULTIMODAL", false, nil)
		return
	}

	baseCaps := capabilityProfileToMap(caps, assurance)
	capsJSON, err := json.Marshal(baseCaps)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding model capabilities", true, nil)
		return
	}
	modelID, err := idgen.New(idgen.PrefixLogicalModel)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed minting logical model id", true, nil)
		return
	}
	now := s.nowMs()

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting logical model tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping logical model tx", true, nil)
		return
	}

	if _, err := tx.ExecContext(r.Context(), s.rebind(`
		INSERT INTO logical_models (
			id, org_id, canonical_slug, display_name, modality_kind, context_window,
			max_output_tokens, base_capabilities_json, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`),
		modelID, orgID, slug, displayName, modality, req.ContextWindow, req.MaxOutputTokens, string(capsJSON), now, now,
	); err != nil {
		var pgErr *pgconn.PgError
		if (errors.As(err, &pgErr) && pgErr.Code == "23505") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "logical model slug already exists in organization", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed creating logical model", true, nil)
		return
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "logical_model", modelID, port.MutationUpsert, false, sc.Actor.PrincipalID, "logical_model.created", map[string]any{
		"canonical_slug": slug,
		"modality_kind":  modality,
		"assurance_tier": assurance,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording model audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing logical model", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "logical_model",
		EntityID:     modelID,
		MutationType: port.MutationUpsert,
	})

	w.Header().Set("ETag", FormatETag(1))
	writeJSON(w, http.StatusCreated, toLogicalModelDTO(modelID, slug, displayName, req.ContextWindow, req.MaxOutputTokens, assurance, baseCaps))
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}

	envFilter := strings.TrimSpace(r.URL.Query().Get("env_id"))
	projectFilter := strings.TrimSpace(r.URL.Query().Get("project_id"))
	statusFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	if envFilter != "" {
		projID, found, err := s.lookupEnvironmentProject(r.Context(), orgID, envFilter)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating environment", true, nil)
			return
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
			return
		}
		if projectFilter != "" && projID != projectFilter {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "env_id does not belong to specified project_id", false, nil)
			return
		}
		if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
			return
		}
	} else if projectFilter != "" {
		found, err := s.projectExistsInOrg(r.Context(), orgID, projectFilter)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating project", true, nil)
			return
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "project not found", false, nil)
			return
		}
		if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, ProjectID: projectFilter}) {
			return
		}
	} else {
		if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
			return
		}
	}

	filterHash := sha256HexString("deployments|" + projectFilter + "|" + envFilter + "|" + statusFilter)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "deployments", orgID, filterHash)
	if !ok {
		return
	}

	var allowedProjects map[string]bool
	orgWide := actorHasOrgScopeBinding(sc.Actor, orgID)
	if !orgWide {
		allowedProjects = make(map[string]bool)
		for _, pid := range actorProjectIDs(sc.Actor, orgID) {
			allowedProjects[pid] = true
		}
	}

	if !orgWide && envFilter == "" && (len(allowedProjects) == 0 || (projectFilter != "" && !allowedProjects[projectFilter])) {
		writeJSON(w, http.StatusOK, paginatedListEnvelope[modelDeploymentDTO]{
			Data:    []modelDeploymentDTO{},
			HasMore: false,
		})
		return
	}

	type depRow struct {
		dto       modelDeploymentDTO
		createdMs int64
	}
	items := make([]depRow, 0, limit+1)
	needFilter := envFilter != "" || projectFilter != "" || !orgWide
	batchLimit := limit + 1
	if needFilter {
		batchLimit = limit*2 + 20
	}
	hasCur := cur != nil
	var batchCreatedMs int64
	var batchLastID string
	if cur != nil {
		batchCreatedMs = cur.CreatedMs
		batchLastID = cur.LastID
	}

	for len(items) < limit+1 {
		var q strings.Builder
		args := []any{orgID}
		q.WriteString(`
		SELECT md.id, md.logical_model_id, md.connection_id, md.upstream_model_name,
		       md.pricing_nano_usd_json, md.state, md.lifecycle_state, md.availability_scope, md.idle_chunk_timeout_ms,
		       md.first_byte_timeout_ms, md.version, md.created_at_ms,
		       pc.data_region, pc.state, pc.owner_project_id, pc.shared_project_ids_json
		FROM model_deployments md
		JOIN provider_connections pc ON pc.org_id = md.org_id AND pc.id = md.connection_id
		WHERE md.org_id = ?`)
		if statusFilter != "" {
			q.WriteString(` AND md.state = ?`)
			args = append(args, statusFilter)
		}
		if hasCur {
			q.WriteString(` AND (md.created_at_ms < ? OR (md.created_at_ms = ? AND md.id < ?))`)
			args = append(args, batchCreatedMs, batchCreatedMs, batchLastID)
		}
		q.WriteString(` ORDER BY md.created_at_ms DESC, md.id DESC LIMIT ?`)
		args = append(args, batchLimit)

		type rawDepRow struct {
			id           string
			modelID      string
			connID       string
			upstreamName string
			pricingJSON  string
			state        string
			lifecycle    string
			availScope   string
			dataRegion   string
			connState    string
			sharedJSON   string
			ownerProj    sql.NullString
			idleTO       int64
			fbTO         int64
			ver          int64
			createdMs    int64
		}
		rawRows := make([]rawDepRow, 0, batchLimit)
		var scanErr error
		if err := s.withOrgReadTx(r.Context(), orgID, func(qdb adminDBQuerier) error {
			rows, qerr := qdb.QueryContext(r.Context(), s.rebind(q.String()), args...)
			if qerr != nil {
				return qerr
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var rrow rawDepRow
				if serr := rows.Scan(&rrow.id, &rrow.modelID, &rrow.connID, &rrow.upstreamName, &rrow.pricingJSON, &rrow.state, &rrow.lifecycle, &rrow.availScope, &rrow.idleTO, &rrow.fbTO, &rrow.ver, &rrow.createdMs, &rrow.dataRegion, &rrow.connState, &rrow.ownerProj, &rrow.sharedJSON); serr != nil {
					scanErr = serr
					return nil
				}
				rawRows = append(rawRows, rrow)
			}
			if ierr := rows.Err(); ierr != nil {
				return ierr
			}
			return rows.Close()
		}); err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing deployments", true, nil)
			return
		}
		if scanErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scanning deployment", true, nil)
			return
		}

		sqlCount := len(rawRows)
		for _, rrow := range rawRows {
			batchCreatedMs = rrow.createdMs
			batchLastID = rrow.id
			if !orgWide {
				vis, visErr := connectionVisibleToAnyProject(rrow.ownerProj, rrow.sharedJSON, allowedProjects)
				if visErr != nil {
					writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed parsing connection visibility metadata", true, nil)
					return
				}
				if !vis {
					continue
				}
			}
			envID, rateCard := decodeStoredPricingDocument(rrow.pricingJSON)
			if envID == "" {
				envID = s.resolveDeploymentEnvID(r.Context(), orgID, rrow.id)
			}
			if !orgWide || projectFilter != "" {
				var resolvedProjID string
				if envID != "" {
					envProjID, found, envErr := s.lookupEnvironmentProject(r.Context(), orgID, envID)
					if envErr != nil {
						writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resolving deployment environment", true, nil)
						return
					}
					if !found {
						continue
					}
					resolvedProjID = envProjID
				} else if rrow.ownerProj.Valid {
					resolvedProjID = rrow.ownerProj.String
				}
				if !orgWide && (resolvedProjID == "" || !allowedProjects[resolvedProjID]) {
					continue
				}
				if projectFilter != "" && resolvedProjID != projectFilter {
					continue
				}
			}
			if envFilter != "" && envID != envFilter {
				continue
			}
			items = append(items, depRow{
				dto: modelDeploymentDTO{
					ID:                 rrow.id,
					EnvID:              envID,
					LogicalModelID:     rrow.modelID,
					ConnectionID:       rrow.connID,
					ConnectionState:    mapConnectionStateOpenAPI(rrow.connState),
					UpstreamModelName:  rrow.upstreamName,
					DataRegion:         rrow.dataRegion,
					State:              rrow.state,
					LifecycleState:     rrow.lifecycle,
					AvailabilityScope:  rrow.availScope,
					IdleChunkTimeoutMs: rrow.idleTO,
					FirstByteTimeoutMs: rrow.fbTO,
					RateCard:           rateCard,
					Version:            rrow.ver,
				},
				createdMs: rrow.createdMs,
			})
			if len(items) >= limit+1 {
				break
			}
		}
		if len(items) >= limit+1 || sqlCount < batchLimit {
			break
		}
		hasCur = true
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	data := make([]modelDeploymentDTO, len(items))
	for i := range items {
		s.attachPTUToDeploymentDTO(r.Context(), orgID, &items[i].dto)
		s.attachRateCardV3ToDeploymentDTO(r.Context(), orgID, &items[i].dto)
		data[i] = items[i].dto
	}
	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		tok, curErr := encodePaginationCursor(s.cursorSecret, "deployments", orgID, filterHash, last.createdMs, last.dto.ID)
		if curErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding cursor", true, nil)
			return
		}
		nextCursor = &tok
	}

	writeJSON(w, http.StatusOK, paginatedListEnvelope[modelDeploymentDTO]{
		Data:       data,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	})
}

func (s *Server) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createDeploymentRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}

	envID := strings.TrimSpace(req.EnvID)
	modelID := strings.TrimSpace(req.LogicalModelID)
	connID := strings.TrimSpace(req.ConnectionID)
	upstreamName := strings.TrimSpace(req.UpstreamModelName)
	dataRegion := strings.ToUpper(strings.TrimSpace(req.DataRegion))
	if envID == "" || modelID == "" || connID == "" || upstreamName == "" || req.RateCard == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "env_id, logical_model_id, connection_id, upstream_model_name, and rate_card are required", false, nil)
		return
	}
	if !isValidDataRegion(dataRegion) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "data_region must be EU, US, APAC, or ON_PREM", false, nil)
		return
	}
	if !validateRateCardNonNegative(*req.RateCard) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "rate_card nano-USD values cannot be negative", false, nil)
		return
	}

	projID, found, err := s.lookupEnvironmentProject(r.Context(), orgID, envID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed looking up environment", true, nil)
		return
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelWrite, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projID) {
		return
	}

	var connRegion string
	var connState string
	var connOwnerProj sql.NullString
	var connSharedJSON string
	err = s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`
		SELECT data_region, state, owner_project_id, shared_project_ids_json
		FROM provider_connections
		WHERE org_id = ? AND id = ?`), orgID, connID,
		).Scan(&connRegion, &connState, &connOwnerProj, &connSharedJSON)
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying provider connection", true, nil)
		return
	}
	vis, visErr := connectionVisibleToAnyProject(connOwnerProj, connSharedJSON, map[string]bool{projID: true})
	if visErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed parsing connection visibility metadata", true, nil)
		return
	}
	if !vis && !actorIsOrgOwnerOrOperator(sc.Actor, orgID) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
		return
	}
	if connRegion != dataRegion {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "data_region_mismatch", "invalid_request_error", fmt.Sprintf("deployment data_region %s must match connection data_region %s", dataRegion, connRegion), false, nil)
		return
	}

	var modelOrg sql.NullString
	err = s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`SELECT org_id FROM logical_models WHERE id = ?`), modelID).Scan(&modelOrg)
	})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && modelOrg.Valid && modelOrg.String != orgID) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying logical model", true, nil)
		return
	}

	// FEAT-023 weights-license gate (TP-IMP-0064): fail closed on
	// domicile / license-class conflicts for this environment unless
	// an active legal waiver applies.
	modelForGate, gerr := s.catalog.GetLogicalModel(r.Context(), &orgID, modelID)
	if gerr != nil {
		if errors.Is(gerr, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed evaluating model license gate", true, nil)
		return
	}
	if verdict, ok := s.evaluateModelLicenseGate(r.Context(), orgID, envID, modelForGate); !ok {
		writeErrorEnvelope(w, r, http.StatusForbidden, "model_license_denied", "permission_error", "model weights license denied for this organization/environment ("+verdict.Reason+")", false, nil)
		return
	}

	state := catalog.DeployStateActiveHealthy
	if req.ActivateImmediately != nil && !*req.ActivateImmediately {
		state = catalog.DeployStateProvisioned
	} else if connState != catalog.ConnStateActive {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "connection_not_active", "invalid_request_error", fmt.Sprintf("provider connection %s is %s; verify the connection before activating a deployment or pass activate_immediately=false", connID, mapConnectionStateOpenAPI(connState)), false, nil)
		return
	}
	idleTO := req.IdleChunkTimeoutMs
	if idleTO == 0 {
		idleTO = 15000
	}
	fbTO := req.FirstByteTimeoutMs
	if fbTO == 0 {
		fbTO = 30000
	}
	if idleTO < 1000 || fbTO < 1000 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "timeouts must be >= 1000 ms", false, nil)
		return
	}

	rawUnit := strings.TrimSpace(req.RateCard.TokenRateUnit)
	if rawUnit != "" && !strings.EqualFold(rawUnit, "NANO_USD_PER_TOKEN") && !strings.EqualFold(rawUnit, "nano_usd_per_token") {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "new deployments must use canonical token_rate_unit NANO_USD_PER_TOKEN", false, nil)
		return
	}
	canonicalCard := *req.RateCard
	canonicalCard.TokenRateUnit = "NANO_USD_PER_TOKEN"

	pricingDoc := encodeStoredPricingDocument(envID, canonicalCard)
	pricingBytes, err := json.Marshal(pricingDoc)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding rate card", true, nil)
		return
	}

	depID, err := idgen.New(idgen.PrefixDeployment)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed minting deployment id", true, nil)
		return
	}
	now := s.nowMs()

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting deployment creation tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping deployment creation tx", true, nil)
		return
	}

	if _, err := tx.ExecContext(r.Context(), s.rebind(`
		INSERT INTO model_deployments (
			id, org_id, connection_id, logical_model_id, upstream_model_name,
			native_dialect, capability_overrides_json, assurance_level,
			availability_scope, pricing_nano_usd_json, state, lifecycle_state, cooldown_until_ms,
			connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms,
			version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, NULL, '{}', ?, ?, ?, ?, ?, NULL, 5000, ?, ?, 1, ?, ?)`),
		depID, orgID, connID, modelID, upstreamName, catalog.AssuranceDeclared,
		catalog.AvailabilityCustomDeployment, string(pricingBytes), state, catalog.ModelStateActive, fbTO, idleTO, now, now,
	); err != nil {
		var pgErr *pgconn.PgError
		if (errors.As(err, &pgErr) && pgErr.Code == "23505") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "model deployment already exists", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed creating model deployment", true, nil)
		return
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "model_deployment", depID, port.MutationUpsert, false, sc.Actor.PrincipalID, "model_deployment.created", map[string]any{
		"env_id":              envID,
		"connection_id":       connID,
		"logical_model_id":    modelID,
		"upstream_model_name": upstreamName,
		"state":               state,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording deployment audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing deployment", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "model_deployment",
		EntityID:     depID,
		MutationType: port.MutationUpsert,
	})

	w.Header().Set("ETag", FormatETag(1))
	writeJSON(w, http.StatusCreated, modelDeploymentDTO{
		ID:                 depID,
		EnvID:              envID,
		LogicalModelID:     modelID,
		ConnectionID:       connID,
		ConnectionState:    mapConnectionStateOpenAPI(connState),
		UpstreamModelName:  upstreamName,
		DataRegion:         connRegion,
		State:              state,
		LifecycleState:     catalog.ModelStateActive,
		AvailabilityScope:  catalog.AvailabilityCustomDeployment,
		IdleChunkTimeoutMs: idleTO,
		FirstByteTimeoutMs: fbTO,
		RateCard:           canonicalCard,
		Version:            1,
	})
}

func (s *Server) handleUpdateDeployment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	depID := strings.TrimSpace(r.PathValue("deploymentId"))
	if depID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	var req updateDeploymentRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	cur, ownerProj, sharedJSON, err := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading deployment", true, nil)
		return
	}
	if _, ok := s.authorizeDeploymentScope(w, r, sc, orgID, cur, ownerProj, sharedJSON); !ok {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, cur)
		return
	}

	nextState := cur.State
	if req.State != nil {
		sVal := strings.ToUpper(strings.TrimSpace(*req.State))
		switch sVal {
		case catalog.DeployStateActiveHealthy:
			if cur.ConnectionState != catalog.ConnStateActive {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "connection_not_active", "invalid_request_error", fmt.Sprintf("backing provider connection %s is %s; verify the connection before activating deployment", cur.ConnectionID, cur.ConnectionState), false, nil)
				return
			}
			nextState = sVal
		case catalog.DeployStateDraining, catalog.DeployStateDisabled:
			nextState = sVal
		default:
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "state must be ACTIVE_HEALTHY, DRAINING_MAINTENANCE, or DISABLED", false, nil)
			return
		}
	}
	nextIdle := cur.IdleChunkTimeoutMs
	if req.IdleChunkTimeoutMs != nil {
		if *req.IdleChunkTimeoutMs < 1000 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "idle_chunk_timeout_ms must be >= 1000", false, nil)
			return
		}
		nextIdle = *req.IdleChunkTimeoutMs
	}
	nextFB := cur.FirstByteTimeoutMs
	if req.FirstByteTimeoutMs != nil {
		if *req.FirstByteTimeoutMs < 1000 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "first_byte_timeout_ms must be >= 1000", false, nil)
			return
		}
		nextFB = *req.FirstByteTimeoutMs
	}
	nextCard := cur.RateCard
	if req.RateCard != nil {
		if !validateRateCardNonNegative(*req.RateCard) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "rate_card nano-USD values cannot be negative", false, nil)
			return
		}
		rawUnit := strings.TrimSpace(req.RateCard.TokenRateUnit)
		if rawUnit != "" && !strings.EqualFold(rawUnit, "NANO_USD_PER_TOKEN") && !strings.EqualFold(rawUnit, "nano_usd_per_token") {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "updated rate_card must use canonical token_rate_unit NANO_USD_PER_TOKEN", false, nil)
			return
		}
		nextCard = *req.RateCard
		nextCard.TokenRateUnit = "NANO_USD_PER_TOKEN"
	}

	pricingDoc := encodeStoredPricingDocument(cur.EnvID, nextCard)
	pricingBytes, err := json.Marshal(pricingDoc)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding rate card", true, nil)
		return
	}
	now := s.nowMs()

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting deployment update tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping deployment update tx", true, nil)
		return
	}

	res, err := tx.ExecContext(r.Context(), s.rebind(`
		UPDATE model_deployments
		SET pricing_nano_usd_json = ?, state = ?, first_byte_timeout_ms = ?, idle_chunk_timeout_ms = ?,
		    version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		string(pricingBytes), nextState, nextFB, nextIdle, now, orgID, depID, expectedVer,
	)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating deployment", true, nil)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		_ = tx.Rollback()
		latest, _, _, lerr := s.loadDeploymentDTO(r.Context(), orgID, depID)
		if errors.Is(lerr, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
			return
		}
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading deployment", true, nil)
			return
		}
		writeOptimisticConflict(w, r, latest.Version, latest)
		return
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "model_deployment", depID, port.MutationUpsert, false, sc.Actor.PrincipalID, "model_deployment.updated", map[string]any{
		"state":                 nextState,
		"idle_chunk_timeout_ms": nextIdle,
		"first_byte_timeout_ms": nextFB,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording deployment update audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing deployment update", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "model_deployment",
		EntityID:     depID,
		MutationType: port.MutationUpsert,
	})

	cur.State = nextState
	cur.IdleChunkTimeoutMs = nextIdle
	cur.FirstByteTimeoutMs = nextFB
	cur.RateCard = nextCard
	cur.Version = expectedVer + 1
	s.attachPTUToDeploymentDTO(r.Context(), orgID, &cur)
	s.attachRateCardV3ToDeploymentDTO(r.Context(), orgID, &cur)
	w.Header().Set("ETag", FormatETag(cur.Version))
	writeJSON(w, http.StatusOK, cur)
}

func (s *Server) handleDeleteDeployment(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	depID := strings.TrimSpace(r.PathValue("deploymentId"))
	if depID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	cur, ownerProj, sharedJSON, err := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading deployment", true, nil)
		return
	}
	if _, ok := s.authorizeDeploymentScope(w, r, sc, orgID, cur, ownerProj, sharedJSON); !ok {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, cur)
		return
	}

	now := s.nowMs()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting deployment deletion tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping deployment deletion tx", true, nil)
		return
	}

	var refCount int
	if err := tx.QueryRowContext(r.Context(), s.rebind(`SELECT COUNT(1) FROM route_targets WHERE org_id = ? AND deployment_id = ?`), orgID, depID).Scan(&refCount); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking deployment references", true, nil)
		return
	}
	if refCount > 0 {
		writeErrorEnvelope(w, r, http.StatusConflict, "deployment_referenced_by_routes", "conflict_error", "model deployment is referenced by active routes", false, nil)
		return
	}

	res, err := tx.ExecContext(r.Context(), s.rebind(`DELETE FROM model_deployments WHERE org_id = ? AND id = ? AND version = ?`), orgID, depID, expectedVer)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusConflict, "deployment_referenced_by_routes", "conflict_error", "model deployment cannot be deleted while referenced", false, nil)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		_ = tx.Rollback()
		latest, _, _, lerr := s.loadDeploymentDTO(r.Context(), orgID, depID)
		if errors.Is(lerr, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
			return
		}
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading deployment", true, nil)
			return
		}
		writeOptimisticConflict(w, r, latest.Version, latest)
		return
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "model_deployment", depID, port.MutationDelete, false, sc.Actor.PrincipalID, "model_deployment.deleted", map[string]any{
		"logical_model_id":    cur.LogicalModelID,
		"connection_id":       cur.ConnectionID,
		"upstream_model_name": cur.UpstreamModelName,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording deployment delete audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing deployment deletion", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "model_deployment",
		EntityID:     depID,
		MutationType: port.MutationDelete,
	})

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) authorizeDeploymentScope(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, cur modelDeploymentDTO, ownerProj sql.NullString, _ string) (string, bool) {
	scopeProj := ""
	if cur.EnvID != "" {
		pid, found, err := s.lookupEnvironmentProject(r.Context(), orgID, cur.EnvID)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating deployment environment", true, nil)
			return "", false
		}
		if found {
			scopeProj = pid
		}
	}
	if scopeProj == "" && ownerProj.Valid {
		scopeProj = ownerProj.String
	}
	// Keep scopeProj empty when neither deployment env_id nor connection owner_project_id
	// identifies a single owning project; org-level/shared deployments require org-wide privileges.
	if !s.authorize(w, r, sc, rbac.ActionModelWrite, rbac.TargetScope{OrgID: orgID, ProjectID: scopeProj}) {
		return "", false
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, scopeProj) {
		return "", false
	}
	return scopeProj, true
}

func (s *Server) projectExistsInOrg(ctx context.Context, orgID, projectID string) (bool, error) {
	var id string
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(`SELECT id FROM projects WHERE org_id = ? AND id = ?`), orgID, projectID).Scan(&id)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Server) lookupEnvironmentProject(ctx context.Context, orgID, envID string) (string, bool, error) {
	var projID string
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(`SELECT project_id FROM environments WHERE org_id = ? AND id = ?`), orgID, envID).Scan(&projID)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return projID, true, nil
}

func (s *Server) resolveDeploymentEnvID(ctx context.Context, orgID, depID string) string {
	var envID string
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(`
		SELECT rp.env_id
		FROM route_targets rt
		JOIN route_policies rp ON rp.org_id = rt.org_id AND rp.id = rt.route_id
		WHERE rt.org_id = ? AND rt.deployment_id = ?
		LIMIT 1`), orgID, depID,
		).Scan(&envID)
	})
	if err == nil && envID != "" {
		return envID
	}
	return ""
}

func (s *Server) loadDeploymentDTO(ctx context.Context, orgID, depID string) (modelDeploymentDTO, sql.NullString, string, error) {
	var (
		dto          modelDeploymentDTO
		rawConnState string
		pricingJSON  string
		ownerProj    sql.NullString
		sharedJSON   string
	)
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(`
		SELECT md.id, md.logical_model_id, md.connection_id, md.upstream_model_name,
		       md.pricing_nano_usd_json, md.state, md.lifecycle_state, md.availability_scope, md.idle_chunk_timeout_ms,
		       md.first_byte_timeout_ms, md.version,
		       pc.data_region, pc.state, pc.owner_project_id, pc.shared_project_ids_json
		FROM model_deployments md
		JOIN provider_connections pc ON pc.org_id = md.org_id AND pc.id = md.connection_id
		WHERE md.org_id = ? AND md.id = ?`), orgID, depID,
		).Scan(&dto.ID, &dto.LogicalModelID, &dto.ConnectionID, &dto.UpstreamModelName, &pricingJSON, &dto.State, &dto.LifecycleState, &dto.AvailabilityScope, &dto.IdleChunkTimeoutMs, &dto.FirstByteTimeoutMs, &dto.Version, &dto.DataRegion, &rawConnState, &ownerProj, &sharedJSON)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return modelDeploymentDTO{}, ownerProj, "", port.ErrNotFound
	}
	if err != nil {
		return modelDeploymentDTO{}, ownerProj, "", err
	}
	envID, rc := decodeStoredPricingDocument(pricingJSON)
	if envID == "" {
		envID = s.resolveDeploymentEnvID(ctx, orgID, depID)
	}
	dto.ConnectionState = mapConnectionStateOpenAPI(rawConnState)
	dto.EnvID = envID
	dto.RateCard = rc
	s.attachPTUToDeploymentDTO(ctx, orgID, &dto)
	s.attachRateCardV3ToDeploymentDTO(ctx, orgID, &dto)
	return dto, ownerProj, sharedJSON, nil
}

func (s *Server) appendChangelogAndAuditTx(
	ctx context.Context,
	tx *sql.Tx,
	orgID *string,
	entityKind, entityID, mutationType string,
	emergency bool,
	actorID, eventType string,
	meta map[string]any,
	reqID string,
	nowMs int64,
) error {
	var orgStr string
	if orgID != nil && *orgID != "" {
		orgStr = *orgID
	}
	if _, err := s.appendChangelogTx(ctx, tx, orgStr, entityKind, entityID, mutationType, emergency, nowMs); err != nil {
		return err
	}
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return err
	}
	if meta == nil {
		meta = map[string]any{}
	}
	rawMeta, _ := json.Marshal(meta)
	return s.txAudit.AppendTx(ctx, tx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  nowMs,
		OrgID:        orgID,
		ActorKind:    "PRINCIPAL",
		ActorID:      actorID,
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    eventType,
		TargetType:   entityKind,
		TargetID:     entityID,
		RequestID:    ptrOrNil(reqID),
		MetadataJSON: string(rawMeta),
	})
}

func toLogicalModelDTO(id, slug, displayName string, ctxWin, maxOut int64, assurance string, caps map[string]string) logicalModelDTO {
	if displayName == "" {
		displayName = slug
	}
	profile := capabilityProfileDTO{
		Streaming:         caps["streaming"] != "",
		ToolCalling:       caps["tool_calling"] != "",
		ParallelToolCalls: caps["parallel_tool_calls"] != "",
		StrictJSONSchema:  caps["strict_json_schema"] != "",
		JSONObject:        caps["json_object"] != "",
		Vision:            caps["vision"] != "",
		AudioInput:        caps["audio_input"] != "",
		DocumentInput:     caps["document_input"] != "",
		Reasoning:         caps["reasoning"] != "",
		PromptCaching:     caps["prompt_caching"] != "",
		Embeddings:        caps["embeddings"] != "",
		Rerank:            caps["rerank"] != "",
	}
	if assurance == "" {
		assurance = deriveModelAssuranceTier(caps)
	}
	return logicalModelDTO{
		ID:              id,
		Slug:            slug,
		DisplayName:     displayName,
		ContextWindow:   ctxWin,
		MaxOutputTokens: maxOut,
		AssuranceTier:   assurance,
		Capabilities:    profile,
	}
}

func deriveModelAssuranceTier(caps map[string]string) string {
	bestRank := 0
	tier := catalog.AssuranceDeclared
	for _, v := range caps {
		rank := 0
		switch v {
		case catalog.AssuranceVerified:
			rank = 3
		case catalog.AssuranceTested:
			rank = 2
		case catalog.AssuranceDeclared:
			rank = 1
		}
		if rank > bestRank {
			bestRank = rank
			tier = v
		}
	}
	return tier
}

func capabilityProfileToMap(p capabilityProfileDTO, assurance string) map[string]string {
	m := make(map[string]string)
	if p.Streaming {
		m["streaming"] = assurance
	}
	if p.ToolCalling {
		m["tool_calling"] = assurance
	}
	if p.ParallelToolCalls {
		m["parallel_tool_calls"] = assurance
	}
	if p.StrictJSONSchema {
		m["strict_json_schema"] = assurance
	}
	if p.JSONObject {
		m["json_object"] = assurance
	}
	if p.Vision {
		m["vision"] = assurance
	}
	if p.AudioInput {
		m["audio_input"] = assurance
	}
	if p.DocumentInput {
		m["document_input"] = assurance
	}
	if p.Reasoning {
		m["reasoning"] = assurance
	}
	if p.PromptCaching {
		m["prompt_caching"] = assurance
	}
	if p.Embeddings {
		m["embeddings"] = assurance
	}
	if p.Rerank {
		m["rerank"] = assurance
	}
	return m
}

func validateRateCardNonNegative(rc rateCardNanoUSDDTO) bool {
	return rc.InputTokenNanoUSD >= 0 &&
		rc.OutputTokenNanoUSD >= 0 &&
		rc.CacheReadTokenNanoUSD >= 0 &&
		rc.CacheWriteTokenNanoUSD >= 0 &&
		rc.ReasoningTokenNanoUSD >= 0 &&
		rc.ImageUnitNanoUSD >= 0 &&
		rc.AudioSecNanoUSD >= 0 &&
		rc.DocumentPageNanoUSD >= 0
}

func encodeStoredPricingDocument(envID string, rc rateCardNanoUSDDTO) storedPricingDocument {
	if strings.EqualFold(strings.TrimSpace(rc.TokenRateUnit), "LEGACY_NANO_USD_PER_1M") {
		return storedPricingDocument{
			PricingSchemaVersion:    1,
			TokenRateUnit:           "legacy_nano_usd_per_1m",
			EnvID:                   envID,
			InputPer1MNanoUSD:       rc.InputTokenNanoUSD,
			OutputPer1MNanoUSD:      rc.OutputTokenNanoUSD,
			CacheReadPer1MNanoUSD:   rc.CacheReadTokenNanoUSD,
			CacheWritePer1MNanoUSD:  rc.CacheWriteTokenNanoUSD,
			ReasoningPer1MNanoUSD:   rc.ReasoningTokenNanoUSD,
			ImagePerUnitNanoUSD:     rc.ImageUnitNanoUSD,
			AudioInputPerSecNanoUSD: rc.AudioSecNanoUSD,
			DocumentPageNanoUSD:     rc.DocumentPageNanoUSD,
			SelfHostedZeroRate:      rc.SelfHostedZeroRate,
		}
	}
	return storedPricingDocument{
		PricingSchemaVersion:     2,
		TokenRateUnit:            "nano_usd_per_token",
		EnvID:                    envID,
		ImagePerUnitNanoUSD:      rc.ImageUnitNanoUSD,
		AudioInputPerSecNanoUSD:  rc.AudioSecNanoUSD,
		DocumentPageNanoUSD:      rc.DocumentPageNanoUSD,
		InputTokenNanoUSD:        rc.InputTokenNanoUSD,
		OutputTokenNanoUSD:       rc.OutputTokenNanoUSD,
		CacheReadTokenNanoUSD:    rc.CacheReadTokenNanoUSD,
		CacheWriteTokenNanoUSD:   rc.CacheWriteTokenNanoUSD,
		ReasoningTokenNanoUSD:    rc.ReasoningTokenNanoUSD,
		ImageUnitNanoUSD:         rc.ImageUnitNanoUSD,
		AudioSecNanoUSD:          rc.AudioSecNanoUSD,
		DocumentPageTokenNanoUSD: rc.DocumentPageNanoUSD,
		SelfHostedZeroRate:       rc.SelfHostedZeroRate,
	}
}

func decodeStoredPricingDocument(raw string) (string, rateCardNanoUSDDTO) {
	var doc storedPricingDocument
	_ = json.Unmarshal([]byte(raw), &doc)
	hasLegacyPer1M := doc.InputPer1MNanoUSD > 0 ||
		doc.OutputPer1MNanoUSD > 0 ||
		doc.CacheReadPer1MNanoUSD > 0 ||
		doc.CacheWritePer1MNanoUSD > 0 ||
		doc.ReasoningPer1MNanoUSD > 0
	isCanonical := doc.PricingSchemaVersion >= 2 ||
		strings.EqualFold(strings.TrimSpace(doc.TokenRateUnit), "nano_usd_per_token") ||
		!hasLegacyPer1M
	unit := "NANO_USD_PER_TOKEN"
	if !isCanonical {
		unit = "LEGACY_NANO_USD_PER_1M"
	}
	var inTok, outTok, crTok, cwTok, reasTok int64
	if isCanonical {
		inTok = doc.InputTokenNanoUSD
		outTok = doc.OutputTokenNanoUSD
		crTok = doc.CacheReadTokenNanoUSD
		cwTok = doc.CacheWriteTokenNanoUSD
		reasTok = doc.ReasoningTokenNanoUSD
	} else {
		inTok = coalescePositiveInt64(doc.InputPer1MNanoUSD, doc.InputTokenNanoUSD)
		outTok = coalescePositiveInt64(doc.OutputPer1MNanoUSD, doc.OutputTokenNanoUSD)
		crTok = coalescePositiveInt64(doc.CacheReadPer1MNanoUSD, doc.CacheReadTokenNanoUSD)
		cwTok = coalescePositiveInt64(doc.CacheWritePer1MNanoUSD, doc.CacheWriteTokenNanoUSD)
		reasTok = coalescePositiveInt64(doc.ReasoningPer1MNanoUSD, doc.ReasoningTokenNanoUSD)
	}
	rc := rateCardNanoUSDDTO{
		InputTokenNanoUSD:      inTok,
		OutputTokenNanoUSD:     outTok,
		CacheReadTokenNanoUSD:  crTok,
		CacheWriteTokenNanoUSD: cwTok,
		ReasoningTokenNanoUSD:  reasTok,
		ImageUnitNanoUSD:       coalescePositiveInt64(doc.ImageUnitNanoUSD, doc.ImagePerUnitNanoUSD),
		AudioSecNanoUSD:        coalescePositiveInt64(doc.AudioSecNanoUSD, doc.AudioInputPerSecNanoUSD),
		DocumentPageNanoUSD:    coalescePositiveInt64(doc.DocumentPageTokenNanoUSD, doc.DocumentPageNanoUSD),
		SelfHostedZeroRate:     doc.SelfHostedZeroRate,
		TokenRateUnit:          unit,
	}
	return strings.TrimSpace(doc.EnvID), rc
}

func coalescePositiveInt64(primary, fallback int64) int64 {
	if primary != 0 {
		return primary
	}
	return fallback
}

func parseSharedProjectIDsJSON(sharedJSON string) ([]string, error) {
	trimmed := strings.TrimSpace(sharedJSON)
	if trimmed == "" {
		return nil, nil
	}
	var shared []string
	if err := json.Unmarshal([]byte(trimmed), &shared); err != nil {
		return nil, err
	}
	return shared, nil
}

func connectionVisibleToAnyProject(ownerProj sql.NullString, sharedJSON string, allowed map[string]bool) (bool, error) {
	shared, err := parseSharedProjectIDsJSON(sharedJSON)
	if err != nil {
		return false, err
	}
	if ownerProj.Valid && ownerProj.String != "" {
		if allowed[ownerProj.String] {
			return true, nil
		}
		for _, pid := range shared {
			if allowed[pid] {
				return true, nil
			}
		}
		return false, nil
	}
	if len(shared) == 0 {
		return true, nil
	}
	for _, pid := range shared {
		if allowed[pid] {
			return true, nil
		}
	}
	return false, nil
}
