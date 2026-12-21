// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0063 admin surface for Rate Cards v3, signed model
// intelligence packs, and price quarantines (FEAT-017/018/020).
// Routes ride the frozen-target operations (model-packs,
// rate-cards, price-quarantines); the spec-doc reset-override verb
// maps to the frozen DELETE rate-card operation (end-dating).

type rateCardTierV3DTO struct {
	Dimension               string `json:"dimension"`
	RatePicoStr             string `json:"rate_pico_str"`
	UnitDenominator         int64  `json:"unit_denominator"`
	ModalityTier            string `json:"modality_tier"`
	ContextBracketMinTokens int64  `json:"context_bracket_min_tokens"`
	ContextBracketMaxTokens *int64 `json:"context_bracket_max_tokens,omitempty"`
}

func (d rateCardTierV3DTO) toPricing() (pricing.RateTierV3, error) {
	rate, err := pricing.ParsePicoStr(strings.TrimSpace(d.RatePicoStr))
	if err != nil {
		return pricing.RateTierV3{}, err
	}
	if d.UnitDenominator < 0 {
		return pricing.RateTierV3{}, fmt.Errorf("%w: unit_denominator must be >= 0", pricing.ErrInvalidRateCard)
	}
	return pricing.RateTierV3{
		UnitKind:    pricing.UnitKind(strings.TrimSpace(d.Dimension)),
		ServiceTier: pricing.ServiceTier(strings.TrimSpace(d.ModalityTier)),
		RatePicos:   rate, Denominator: uint64(d.UnitDenominator),
		MinContextTokens: d.ContextBracketMinTokens, MaxContextTokens: d.ContextBracketMaxTokens,
	}, nil
}

func rateCardTierDTOFromPricing(t pricing.RateTierV3) rateCardTierV3DTO {
	return rateCardTierV3DTO{
		Dimension: string(t.UnitKind), RatePicoStr: t.RatePicos.String(),
		UnitDenominator: int64(t.Denominator), ModalityTier: string(t.ServiceTier),
		ContextBracketMinTokens: t.MinContextTokens, ContextBracketMaxTokens: t.MaxContextTokens,
	}
}

func tiersDTOToPricing(dtos []rateCardTierV3DTO) ([]pricing.RateTierV3, error) {
	out := make([]pricing.RateTierV3, len(dtos))
	for i, d := range dtos {
		t, err := d.toPricing()
		if err != nil {
			return nil, err
		}
		out[i] = t
	}
	return out, nil
}

type rateCardVersionDTO struct {
	ID               string              `json:"id"`
	OrgID            *string             `json:"org_id"`
	DeploymentID     *string             `json:"deployment_id"`
	LogicalModelID   *string             `json:"logical_model_id"`
	CanonicalModelID string              `json:"canonical_model_id"`
	PrecedenceLayer  string              `json:"precedence_layer"`
	ZeroCostPosture  string              `json:"zero_cost_posture"`
	ContractRefMemo  *string             `json:"contract_ref_memo"`
	EffectiveFrom    string              `json:"effective_from"`
	EffectiveUntil   *string             `json:"effective_until"`
	Tiers            []rateCardTierV3DTO `json:"tiers"`
	Version          int64               `json:"version"`
}

func rateCardVersionDTOFrom(v *catalog.RateCardVersion, slug string) rateCardVersionDTO {
	if slug == "" && v.LogicalModelID != nil {
		slug = *v.LogicalModelID
	}
	tiers := make([]rateCardTierV3DTO, len(v.Tiers))
	for i, t := range v.Tiers {
		tiers[i] = rateCardTierDTOFromPricing(t.ToPricing())
	}
	var until *string
	if v.EffectiveUntilMs != nil {
		s := time.UnixMilli(*v.EffectiveUntilMs).UTC().Format(time.RFC3339)
		until = &s
	}
	return rateCardVersionDTO{
		ID: v.ID, OrgID: v.OrgID, DeploymentID: v.DeploymentID, LogicalModelID: v.LogicalModelID,
		CanonicalModelID: slug, PrecedenceLayer: v.LayerName(), ZeroCostPosture: v.ZeroCostPosture,
		ContractRefMemo: v.ContractRefMemo,
		EffectiveFrom:   time.UnixMilli(v.EffectiveFromMs).UTC().Format(time.RFC3339),
		EffectiveUntil:  until, Tiers: tiers, Version: v.VersionNum,
	}
}

func (s *Server) rateCardSlugs(ctx context.Context, orgID string, versions []*catalog.RateCardVersion) (map[string]string, error) {
	ids := make([]string, 0, len(versions))
	seen := make(map[string]bool)
	for _, v := range versions {
		if v.LogicalModelID != nil && !seen[*v.LogicalModelID] {
			seen[*v.LogicalModelID] = true
			ids = append(ids, *v.LogicalModelID)
		}
	}
	return s.catalog.LogicalSlugsByIDs(ctx, orgID, ids)
}

// writeRateCardError maps domain failures to canonical envelopes.
func writeRateCardError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, catalog.ErrInvalidPackSignature):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_tpmpack_signature", "invalid_request_error", "pack signature verification failed", false, nil)
	case errors.Is(err, pricing.ErrScientificNotation):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "scientific_notation_forbidden", "invalid_request_error", "scientific notation is forbidden in rate inputs", false, nil)
	case errors.Is(err, catalog.ErrInvalidPack):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_tpmpack", "invalid_request_error", "invalid model intelligence pack: "+err.Error(), false, nil)
	case errors.Is(err, pricing.ErrInvalidRateCard):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_rate_card", "invalid_request_error", "invalid rate card: "+err.Error(), false, nil)
	case errors.Is(err, catalog.ErrPackExpired):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "tpmpack_expired", "invalid_request_error", "model intelligence pack is expired", false, nil)
	case errors.Is(err, catalog.ErrPackVersionConflict):
		writeErrorEnvelope(w, r, http.StatusConflict, "pack_version_conflict", "conflict_error", "pack_version already imported with a different manifest", false, nil)
	case errors.Is(err, catalog.ErrQuarantineAlreadyResolved):
		writeErrorEnvelope(w, r, http.StatusConflict, "quarantine_already_resolved", "conflict_error", "price quarantine already resolved", false, nil)
	case errors.Is(err, port.ErrVersionConflict):
		writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "resource version conflict", true, nil)
	case errors.Is(err, catalog.ErrRateCardNotFound), errors.Is(err, catalog.ErrQuarantineNotFound), errors.Is(err, port.ErrNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
	case errors.Is(err, pricing.ErrModelPricingUnconfigured):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "model_pricing_unconfigured", "invalid_request_error", "model pricing is not configured", false, nil)
	case errors.Is(err, pricing.ErrModalityRateMissing):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "modality_rate_missing", "invalid_request_error", "no rate tier for metered modality", false, nil)
	case errors.Is(err, catalog.ErrNoRateCardVersion):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "model_pricing_unconfigured", "invalid_request_error", "no effective rate card version", false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "rate card operation failed", true, nil)
	}
}

// actorDeploymentRestriction resolves the deployment allowlist for
// project-bound actors (CR R2, deployment-list precedent): nil for
// org-wide actors, otherwise the deployments in the actor's projects.
func (s *Server) actorDeploymentRestriction(ctx context.Context, sc *authSessionContext, orgID string) ([]string, error) {
	if actorHasOrgScopeBinding(sc.Actor, orgID) {
		return nil, nil
	}
	return s.catalog.ListDeploymentIDsByProjects(ctx, orgID, actorProjectIDs(sc.Actor, orgID))
}

// authorizeModelWriteProject authorizes a ModelWrite at project
// scope when a project is known, else at org collection scope.
func (s *Server) authorizeModelWriteProject(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, projectID string) bool {
	if strings.TrimSpace(projectID) != "" {
		return s.authorize(w, r, sc, rbac.ActionModelWrite, rbac.TargetScope{OrgID: orgID, ProjectID: projectID})
	}
	return s.authorize(w, r, sc, rbac.ActionModelWrite, rbac.TargetScope{OrgID: orgID, IsCollectionList: true})
}

// deploymentProjectID resolves a deployment's environment project
// for scope authorization ("" when org-scoped or unknown).
// model_deployments carries no env column: mirror the
// deployment-list precedent — env from the stored pricing
// document, else route policy, else connection owner project.
func (s *Server) deploymentProjectID(ctx context.Context, orgID string, deploymentID string) string {
	if s.db == nil || strings.TrimSpace(deploymentID) == "" {
		return ""
	}
	var pricingJSON string
	var ownerProject sql.NullString
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT d.pricing_nano_usd_json, pc.owner_project_id
		FROM model_deployments d
		LEFT JOIN provider_connections pc ON pc.org_id = d.org_id AND pc.id = d.connection_id
		WHERE d.org_id = ? AND d.id = ?`), orgID, deploymentID).Scan(&pricingJSON, &ownerProject)
	if err != nil {
		return ""
	}
	envID, _ := decodeStoredPricingDocument(pricingJSON)
	if envID == "" {
		envID = s.resolveDeploymentEnvID(ctx, orgID, deploymentID)
	}
	if envID != "" {
		projID, found, lerr := s.lookupEnvironmentProject(ctx, orgID, envID)
		if lerr == nil && found {
			return projID
		}
	}
	if ownerProject.Valid {
		return ownerProject.String
	}
	return ""
}

type createRateCardRequest struct {
	DeploymentID     *string             `json:"deployment_id"`
	LogicalModelID   *string             `json:"logical_model_id"`
	CanonicalModelID *string             `json:"canonical_model_id"`
	PrecedenceLayer  string              `json:"precedence_layer"`
	ZeroCostPosture  *string             `json:"zero_cost_posture"`
	ContractRefMemo  *string             `json:"contract_ref_memo"`
	EffectiveFromMs  *int64              `json:"effective_from_ms"`
	Tiers            []rateCardTierV3DTO `json:"tiers"`
}

func (s *Server) handleListRateCardVersions(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	depFilter := strings.TrimSpace(r.URL.Query().Get("deployment_id"))
	logicalFilter := strings.TrimSpace(r.URL.Query().Get("logical_model_id"))
	layerFilter := strings.TrimSpace(r.URL.Query().Get("precedence_layer"))
	layer := 0
	if layerFilter != "" {
		parsed, valid := pricing.ParseLayerName(layerFilter)
		if !valid {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_rate_card", "invalid_request_error", "invalid precedence_layer filter", false, nil)
			return
		}
		layer = parsed
	}
	// Accept a canonical slug in logical_model_id for console use.
	if logicalFilter != "" && !strings.HasPrefix(logicalFilter, "lmd_") {
		if ref, err := s.catalog.GetLogicalModelBySlug(r.Context(), orgID, logicalFilter); err == nil {
			logicalFilter = ref.ID
		}
	}
	filterHash := sha256HexString("rate-cards|" + depFilter + "|" + logicalFilter + "|" + layerFilter)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "rate-cards", orgID, filterHash)
	if !ok {
		return
	}
	restriction, rerr := s.actorDeploymentRestriction(r.Context(), sc, orgID)
	if rerr != nil {
		writeRateCardError(w, r, rerr)
		return
	}
	filter := catalog.ListRateCardsFilter{
		DeploymentID: depFilter, LogicalModelID: logicalFilter,
		PrecedenceLayer: layer, Limit: limit,
		AllowedDeploymentIDs: restriction,
	}
	if cur != nil {
		filter.AfterEffectiveFromMs = cur.CreatedMs
		filter.AfterID = cur.LastID
	}
	versions, hasMore, err := s.catalog.ListRateCardVersions(r.Context(), orgID, filter)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	slugs, err := s.rateCardSlugs(r.Context(), orgID, versions)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	data := make([]rateCardVersionDTO, len(versions))
	for i, v := range versions {
		slug := ""
		if v.LogicalModelID != nil {
			slug = slugs[*v.LogicalModelID]
		}
		data[i] = rateCardVersionDTOFrom(v, slug)
	}
	env := paginatedListEnvelope[rateCardVersionDTO]{Data: data, HasMore: hasMore}
	if hasMore && len(versions) > 0 {
		last := versions[len(versions)-1]
		next, cerr := encodePaginationCursor(s.cursorSecret, "rate-cards", orgID, filterHash, last.EffectiveFromMs, last.ID)
		if cerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding pagination cursor", true, nil)
			return
		}
		env.NextCursor = &next
	}
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleGetRateCardVersion(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	id := r.PathValue("rateCardId")
	v, err := s.catalog.GetRateCardVersion(r.Context(), orgID, id)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	if v.DeploymentID != nil {
		// CR R2: single-row reads authorize at project scope.
		projID := s.deploymentProjectID(r.Context(), orgID, *v.DeploymentID)
		if projID != "" {
			if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
				return
			}
		} else if !actorHasOrgScopeBinding(sc.Actor, orgID) {
			writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "project-scoped read requires a deployment project binding", false, nil)
			return
		}
	}
	slugs, _ := s.rateCardSlugs(r.Context(), orgID, []*catalog.RateCardVersion{v})
	slug := ""
	if v.LogicalModelID != nil {
		slug = slugs[*v.LogicalModelID]
	}
	w.Header().Set("ETag", FormatETag(v.VersionNum))
	writeJSON(w, http.StatusOK, rateCardVersionDTOFrom(v, slug))
}

func (s *Server) handleCreateRateCardOverride(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	var req createRateCardRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	projectID := ""
	if req.DeploymentID != nil {
		projectID = s.deploymentProjectID(r.Context(), orgID, *req.DeploymentID)
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, projectID) {
		return
	}
	layer, valid := pricing.ParseLayerName(strings.TrimSpace(req.PrecedenceLayer))
	if !valid {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_rate_card", "invalid_request_error", "precedence_layer is required and must be a canonical layer name", false, nil)
		return
	}
	tiers, err := tiersDTOToPricing(req.Tiers)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	posture := pricing.PostureNone
	if req.ZeroCostPosture != nil && strings.TrimSpace(*req.ZeroCostPosture) != "" {
		posture = pricing.ZeroCostPosture(strings.TrimSpace(*req.ZeroCostPosture))
	}
	logicalID := req.LogicalModelID
	if (logicalID == nil || strings.TrimSpace(*logicalID) == "") && req.CanonicalModelID != nil && strings.TrimSpace(*req.CanonicalModelID) != "" {
		ref, rerr := s.catalog.GetLogicalModelBySlug(r.Context(), orgID, strings.TrimSpace(*req.CanonicalModelID))
		if rerr != nil {
			writeRateCardError(w, r, rerr)
			return
		}
		logicalID = &ref.ID
	}
	params := catalog.CreateRateCardVersionParams{
		DeploymentID: req.DeploymentID, LogicalModelID: logicalID,
		PrecedenceLayer: layer, ZeroCostPosture: posture,
		ContractRefMemo: req.ContractRefMemo, Tiers: tiers,
		CreatedByPrincipalID: &sc.Actor.PrincipalID,
	}
	if req.EffectiveFromMs != nil {
		params.EffectiveFromMs = *req.EffectiveFromMs
	}
	created, err := s.catalog.CreateRateCardVersion(r.Context(), orgID, params)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	slugs, _ := s.rateCardSlugs(r.Context(), orgID, []*catalog.RateCardVersion{created})
	slug := ""
	if created.LogicalModelID != nil {
		slug = slugs[*created.LogicalModelID]
	}
	w.Header().Set("ETag", FormatETag(created.VersionNum))
	writeJSON(w, http.StatusCreated, rateCardVersionDTOFrom(created, slug))
}

type updateRateCardRequest struct {
	ZeroCostPosture *string             `json:"zero_cost_posture"`
	ContractRefMemo *string             `json:"contract_ref_memo"`
	EffectiveFromMs *int64              `json:"effective_from_ms"`
	Tiers           []rateCardTierV3DTO `json:"tiers"`
}

func (s *Server) loadRateCardForWrite(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, id string) (*catalog.RateCardVersion, bool) {
	v, err := s.catalog.GetRateCardVersion(r.Context(), orgID, id)
	if err != nil {
		writeRateCardError(w, r, err)
		return nil, false
	}
	projectID := ""
	if v.DeploymentID != nil {
		projectID = s.deploymentProjectID(r.Context(), orgID, *v.DeploymentID)
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, projectID) {
		return nil, false
	}
	return v, true
}

func (s *Server) handlePatchRateCardOverride(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	id := r.PathValue("rateCardId")
	current, ok := s.loadRateCardForWrite(w, r, sc, orgID, id)
	if !ok {
		return
	}
	expected, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if expected != current.VersionNum {
		slugs, _ := s.rateCardSlugs(r.Context(), orgID, []*catalog.RateCardVersion{current})
		slug := ""
		if current.LogicalModelID != nil {
			slug = slugs[*current.LogicalModelID]
		}
		writeOptimisticConflict(w, r, current.VersionNum, rateCardVersionDTOFrom(current, slug))
		return
	}
	var req updateRateCardRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	tiers, err := tiersDTOToPricing(req.Tiers)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	params := catalog.UpdateRateCardOverrideParams{
		Tiers:                tiers,
		ContractRefMemo:      req.ContractRefMemo,
		CreatedByPrincipalID: &sc.Actor.PrincipalID,
	}
	if req.ZeroCostPosture != nil && strings.TrimSpace(*req.ZeroCostPosture) != "" {
		posture := pricing.ZeroCostPosture(strings.TrimSpace(*req.ZeroCostPosture))
		params.ZeroCostPosture = &posture
	}
	if req.EffectiveFromMs != nil {
		params.EffectiveFromMs = *req.EffectiveFromMs
	}
	updated, err := s.catalog.SupersedeRateCardOverride(r.Context(), orgID, id, expected, params)
	if err != nil {
		if errors.Is(err, port.ErrVersionConflict) {
			writeOptimisticConflict(w, r, current.VersionNum, rateCardVersionDTOFrom(current, ""))
			return
		}
		writeRateCardError(w, r, err)
		return
	}
	slugs, _ := s.rateCardSlugs(r.Context(), orgID, []*catalog.RateCardVersion{updated})
	slug := ""
	if updated.LogicalModelID != nil {
		slug = slugs[*updated.LogicalModelID]
	}
	w.Header().Set("ETag", FormatETag(updated.VersionNum))
	writeJSON(w, http.StatusOK, rateCardVersionDTOFrom(updated, slug))
}

type genericAckDTO struct {
	Status string `json:"status"`
}

func (s *Server) handleDeleteRateCardOverride(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	id := r.PathValue("rateCardId")
	current, ok := s.loadRateCardForWrite(w, r, sc, orgID, id)
	if !ok {
		return
	}
	expected, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if expected != current.VersionNum {
		writeOptimisticConflict(w, r, current.VersionNum, rateCardVersionDTOFrom(current, ""))
		return
	}
	if err := s.catalog.EndDateRateCardVersion(r.Context(), orgID, id, expected, 0); err != nil {
		if errors.Is(err, port.ErrVersionConflict) {
			writeOptimisticConflict(w, r, current.VersionNum, rateCardVersionDTOFrom(current, ""))
			return
		}
		writeRateCardError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, genericAckDTO{Status: "ended"})
}

type modelPackDTO struct {
	ID             string `json:"id"`
	PackVersion    string `json:"pack_version"`
	SourceKind     string `json:"source_kind"`
	Ed25519KeyID   string `json:"ed25519_key_id"`
	ModelCount     int64  `json:"model_count"`
	ManifestSHA256 string `json:"manifest_sha256"`
	ImportedAt     string `json:"imported_at"`
}

func modelPackDTOFrom(p *catalog.ModelPack) modelPackDTO {
	return modelPackDTO{
		ID: p.ID, PackVersion: p.PackVersion, SourceKind: p.SourceKind,
		Ed25519KeyID: p.Ed25519KeyID, ModelCount: p.ModelCount,
		ManifestSHA256: p.ManifestSHA256,
		ImportedAt:     time.UnixMilli(p.ImportedAtMs).UTC().Format(time.RFC3339),
	}
}

type modelPackImportResultDTO struct {
	Pack             modelPackDTO `json:"pack"`
	ActivatedModels  []string     `json:"activated_models"`
	QuarantinedIDs   []string     `json:"quarantined_ids"`
	UnresolvedModels []string     `json:"unresolved_models"`
	DriftDeployments int          `json:"drift_deployments"`
}

func (s *Server) handleListModelPacks(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "model-packs", orgID, "model-packs")
	if !ok {
		return
	}
	var afterMs int64
	var afterID string
	if cur != nil {
		afterMs = cur.CreatedMs
		afterID = cur.LastID
	}
	packs, hasMore, err := s.catalog.ListModelPacks(r.Context(), limit, afterMs, afterID)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	data := make([]modelPackDTO, len(packs))
	for i, p := range packs {
		data[i] = modelPackDTOFrom(p)
	}
	env := paginatedListEnvelope[modelPackDTO]{Data: data, HasMore: hasMore}
	if hasMore && len(packs) > 0 {
		last := packs[len(packs)-1]
		next, cerr := encodePaginationCursor(s.cursorSecret, "model-packs", orgID, "model-packs", last.ImportedAtMs, last.ID)
		if cerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding pagination cursor", true, nil)
			return
		}
		env.NextCursor = &next
	}
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleGetModelPack(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	p, err := s.catalog.GetModelPack(r.Context(), r.PathValue("packId"))
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, modelPackDTOFrom(p))
}

const maxModelPackBodyBytes = 16 << 20

func (s *Server) handleImportModelPack(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelWrite, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	// SA F3: pack import is cluster-global in effect (mints global
	// versions, mutates sunsets, writes every tenant). Mirror the
	// extension-install precedent: in multi-tenant deployments only
	// an INSTANCE OPERATOR session may import; tenant admins fail
	// closed with 403 before the body is read.
	if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxModelPackBodyBytes+1))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading pack body", false, nil)
		return
	}
	if len(raw) > maxModelPackBodyBytes {
		writeErrorEnvelope(w, r, http.StatusRequestEntityTooLarge, "tpmpack_too_large", "invalid_request_error", "model pack exceeds maximum allowed size", false, nil)
		return
	}
	sourceKind := strings.TrimSpace(r.URL.Query().Get("source_kind"))
	result, err := s.catalog.ImportModelPack(r.Context(), raw, sourceKind, &sc.Actor.PrincipalID)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	activated := result.ActivatedSlugs
	if activated == nil {
		activated = []string{}
	}
	quarantined := result.QuarantinedIDs
	if quarantined == nil {
		quarantined = []string{}
	}
	unresolved := result.UnresolvedSlugs
	if unresolved == nil {
		unresolved = []string{}
	}
	writeJSON(w, http.StatusCreated, modelPackImportResultDTO{
		Pack:             modelPackDTOFrom(result.Pack),
		ActivatedModels:  activated,
		QuarantinedIDs:   quarantined,
		UnresolvedModels: unresolved,
		DriftDeployments: result.DriftDeployments,
	})
}

type priceQuarantineDTO struct {
	ID                   string  `json:"id"`
	PackID               string  `json:"pack_id"`
	DeploymentID         *string `json:"deployment_id"`
	CanonicalModelID     string  `json:"canonical_model_id"`
	SwingBps             int64   `json:"swing_bps"`
	PreviousRatePicoStr  string  `json:"previous_rate_pico_str"`
	CandidateRatePicoStr string  `json:"candidate_rate_pico_str"`
	State                string  `json:"state"`
	Reason               string  `json:"reason"`
	CreatedAt            string  `json:"created_at"`
	ReviewedAt           *string `json:"reviewed_at"`
	Version              int64   `json:"version"`
}

func priceQuarantineDTOFrom(q *catalog.PriceQuarantine) priceQuarantineDTO {
	packID := ""
	if q.PackID != nil {
		packID = *q.PackID
	}
	var reviewedAt *string
	if q.ReviewedAtMs != nil {
		s := time.UnixMilli(*q.ReviewedAtMs).UTC().Format(time.RFC3339)
		reviewedAt = &s
	}
	return priceQuarantineDTO{
		ID: q.ID, PackID: packID, DeploymentID: q.DeploymentID,
		CanonicalModelID: q.CanonicalModelID, SwingBps: q.MaxDeltaBps,
		PreviousRatePicoStr: q.PreviousRatePicoStr, CandidateRatePicoStr: q.CandidateRatePicoStr,
		State: q.State, Reason: q.Reason,
		CreatedAt:  time.UnixMilli(q.CreatedAtMs).UTC().Format(time.RFC3339),
		ReviewedAt: reviewedAt,
		Version:    q.CreatedAtMs,
	}
}

func (s *Server) handleListPriceQuarantines(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	stateFilter := strings.TrimSpace(r.URL.Query().Get("state"))
	filterHash := sha256HexString("price-quarantines|" + stateFilter)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "price-quarantines", orgID, filterHash)
	if !ok {
		return
	}
	restriction, rerr := s.actorDeploymentRestriction(r.Context(), sc, orgID)
	if rerr != nil {
		writeRateCardError(w, r, rerr)
		return
	}
	filter := catalog.ListPriceQuarantinesFilter{State: stateFilter, Limit: limit, AllowedDeploymentIDs: restriction}
	if cur != nil {
		filter.AfterCreatedMs = cur.CreatedMs
		filter.AfterID = cur.LastID
	}
	rows, hasMore, err := s.catalog.ListPriceQuarantines(r.Context(), orgID, filter)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	data := make([]priceQuarantineDTO, len(rows))
	for i, q := range rows {
		data[i] = priceQuarantineDTOFrom(q)
	}
	env := paginatedListEnvelope[priceQuarantineDTO]{Data: data, HasMore: hasMore}
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		next, cerr := encodePaginationCursor(s.cursorSecret, "price-quarantines", orgID, filterHash, last.CreatedAtMs, last.ID)
		if cerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding pagination cursor", true, nil)
			return
		}
		env.NextCursor = &next
	}
	writeJSON(w, http.StatusOK, env)
}

type decidePriceQuarantineRequest struct {
	Decision string `json:"decision"`
}

func (s *Server) handleDecidePriceQuarantine(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	id := r.PathValue("quarantineId")
	current, err := s.catalog.GetPriceQuarantine(r.Context(), orgID, id)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	projectID := ""
	if current.DeploymentID != nil {
		projectID = s.deploymentProjectID(r.Context(), orgID, *current.DeploymentID)
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, projectID) {
		return
	}
	// CR O2: If-Match is required (matches the generated operation
	// policy); the ETag denominator is created_at_ms, exposed as
	// the DTO version. The DB state CAS remains the race guard.
	expected, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if expected != current.CreatedAtMs {
		writeOptimisticConflict(w, r, current.CreatedAtMs, priceQuarantineDTOFrom(current))
		return
	}
	var req decidePriceQuarantineRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	decision := strings.TrimSpace(req.Decision)
	if decision != catalog.QuarantineDecisionApprove && decision != catalog.QuarantineDecisionReject {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "decision must be approve or reject", false, nil)
		return
	}
	decided, err := s.catalog.DecidePriceQuarantine(r.Context(), orgID, id, decision, &sc.Actor.PrincipalID)
	if err != nil {
		writeRateCardError(w, r, err)
		return
	}
	w.Header().Set("ETag", FormatETag(decided.CreatedAtMs))
	writeJSON(w, http.StatusOK, priceQuarantineDTOFrom(decided))
}

// --- Deployment DTO embed (FEAT-017/020 provenance) ---

type driftAdvisoryDTO struct {
	CandidateVersionID       string `json:"candidate_version_id"`
	CandidatePrecedenceLayer string `json:"candidate_precedence_layer"`
	CandidateEffectiveFrom   string `json:"candidate_effective_from"`
	MaxDeltaBps              int64  `json:"max_delta_bps"`
	SunsetDrift              bool   `json:"sunset_drift"`
}

type deploymentRateCardV3DTO struct {
	ActiveVersionID *string           `json:"active_version_id"`
	PrecedenceLayer *string           `json:"precedence_layer"`
	VersionNum      *int64            `json:"version_num"`
	DriftAdvisory   *driftAdvisoryDTO `json:"drift_advisory"`
}

// ---------------------------------------------------------------------------
// TP-IMP-0064 (DOM-03 Part 2): LC-02 model/deployment lifecycle,
// BlindBroker discovery + bulk onboarding, deprecation radar,
// migration advisor, and the weights-license gate.
// ---------------------------------------------------------------------------

func logicalModelDTOFromCatalog(m *catalog.LogicalModel) logicalModelDTO {
	dto := toLogicalModelDTO(m.ID, m.CanonicalSlug, m.DisplayName, m.ContextWindow, m.MaxOutputTokens, "", m.BaseCapabilities)
	dto.State = m.State
	dto.Version = m.Version
	dto.SPDXLicenseID = m.SPDXLicenseID
	dto.LicenseClass = m.LicenseClass
	dto.RestrictedJurisdictions = m.RestrictedJurisdictions
	dto.OutputDistillationProhibited = m.OutputDistillationProhibited
	dto.SunsetAtMs = m.SunsetAtMs
	dto.ReplacementModelSlug = m.ReplacementModelSlug
	return dto
}

// environmentSlugE resolves an environment ID to its slug for the
// FEAT-023 env-narrowed license gate. Resolution failure is surfaced
// (SA LOW-1): callers must fail closed instead of silently dropping
// env narrowing when envID is non-empty.
func (s *Server) environmentSlugE(ctx context.Context, orgID, envID string) (string, bool, error) {
	if strings.TrimSpace(envID) == "" {
		return "", false, nil
	}
	if s.db == nil {
		return "", false, fmt.Errorf("environment resolution unavailable")
	}
	var slug string
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(`SELECT slug FROM environments WHERE org_id = ? AND id = ?`), orgID, envID).Scan(&slug)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(slug), true, nil
}

func (s *Server) environmentSlug(ctx context.Context, orgID, envID string) string {
	slug, _, _ := s.environmentSlugE(ctx, orgID, envID)
	return slug
}

// evaluateModelLicenseGate evaluates FEAT-023 for one model in one
// environment (envID may be ""). The second result is false on
// denial; storage failures also fail closed (false) after logging
// via the verdict reason "policy_unavailable".
func (s *Server) evaluateModelLicenseGate(ctx context.Context, orgID, envID string, model *catalog.LogicalModel) (catalog.LicenseVerdict, bool) {
	policy, err := s.catalog.LoadOrgLicensePolicy(ctx, orgID)
	if err != nil {
		return catalog.LicenseVerdict{Allowed: false, Reason: "policy_unavailable"}, false
	}
	waiver, err := s.catalog.ActiveLicenseWaiver(ctx, orgID, model.ID)
	if err != nil {
		return catalog.LicenseVerdict{Allowed: false, Reason: "policy_unavailable"}, false
	}
	envSlug, envFound, envErr := "", true, error(nil)
	if strings.TrimSpace(envID) != "" {
		envSlug, envFound, envErr = s.environmentSlugE(ctx, orgID, envID)
	}
	if envErr != nil {
		return catalog.LicenseVerdict{Allowed: false, Reason: "policy_unavailable"}, false
	}
	if strings.TrimSpace(envID) != "" && !envFound {
		return catalog.LicenseVerdict{Allowed: false, Reason: "environment_not_found"}, false
	}
	verdict := catalog.EvaluateLicenseGate(policy, envSlug, model, waiver, s.nowMs())
	return verdict, verdict.Allowed
}

// loadModelForWrite loads a logical model visible to the org and
// returns it plus its owning scope (nil for global models). Write
// handlers authorize at org scope before calling.
func (s *Server) loadModelForWrite(w http.ResponseWriter, r *http.Request, orgID, modelID string) (*catalog.LogicalModel, *string, bool) {
	m, err := s.catalog.GetLogicalModel(r.Context(), &orgID, modelID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
			return nil, nil, false
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading logical model", true, nil)
		return nil, nil, false
	}
	var scope *string
	if m.OrgID != nil {
		v := *m.OrgID
		scope = &v
	}
	return m, scope, true
}

// requirePlatformScopeForGlobalModel gates writes to global
// (org_id IS NULL) reference models behind a platform operator
// (SA HIGH-1): org-scoped MODEL_WRITE holders must never rewrite
// shared catalog rows or their license metadata.
func requirePlatformScopeForGlobalModel(w http.ResponseWriter, r *http.Request, sc *authSessionContext, scope *string) bool {
	if scope != nil {
		return true
	}
	if actorHasOperator(sc.Actor) {
		return true
	}
	writeErrorEnvelope(w, r, http.StatusForbidden, "permission_denied", "permission_error", "global reference models require a platform operator", false, nil)
	return false
}

// writeModelLifecycleError maps TP-IMP-0064 catalog failures to
// canonical envelopes. dependents, when non-nil, is embedded on
// resource-in-use failures as the PG-004 blast radius.
func writeModelLifecycleError(w http.ResponseWriter, r *http.Request, err error, curDTO any, dependents *catalog.LogicalModelDependents, modelID string) {
	switch {
	case errors.Is(err, catalog.ErrTombstonedResource):
		writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", err.Error(), false, curDTO)
	case errors.Is(err, catalog.ErrModelLicenseDenied):
		writeErrorEnvelope(w, r, http.StatusForbidden, "model_license_denied", "permission_error", err.Error(), false, nil)
	case errors.Is(err, catalog.ErrModelDeprecated):
		writeErrorEnvelope(w, r, http.StatusConflict, "model_deprecated", "conflict_error", err.Error(), false, curDTO)
	case errors.Is(err, catalog.ErrModelNotEntitled):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "model_not_entitled", "invalid_request_error", err.Error(), false, nil)
	case errors.Is(err, catalog.ErrCandidateNotEntitled):
		writeErrorEnvelope(w, r, http.StatusConflict, "candidate_not_entitled", "conflict_error", err.Error(), false, nil)
	case errors.Is(err, catalog.ErrResidencyViolation):
		writeErrorEnvelope(w, r, http.StatusForbidden, "residency_violation", "permission_error", err.Error(), false, nil)
	case errors.Is(err, catalog.ErrAmbiguousRateConfirmation):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "ambiguous_model_rate_confirmation_required", "invalid_request_error", err.Error(), false, nil)
	case errors.Is(err, port.ErrVersionConflict):
		writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "resource version conflict; reload before retrying", true, curDTO)
	case errors.Is(err, port.ErrResourceInUse):
		payload := map[string]any{"model_id": modelID}
		if dependents != nil {
			payload["dependent_deployment_ids"] = dependents.DeploymentIDs
			payload["dependent_route_ids"] = dependents.RouteIDs
			payload["dependent_route_slugs"] = dependents.RouteSlugs
		}
		writeErrorEnvelope(w, r, http.StatusConflict, "model_in_use", "conflict_error", err.Error(), false, payload)
	case errors.Is(err, catalog.ErrInvalidStateTransition):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_state_transition", "invalid_request_error", err.Error(), false, curDTO)
	case errors.Is(err, port.ErrInvalidInput):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
	case errors.Is(err, port.ErrNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "model catalog operation failed", true, nil)
	}
}

// attachRateCardV3ToDeploymentDTO best-effort embeds the effective
// v3 resolution + drift advisory (mirrors the PTU embed pattern;
// legacy nano-USD deployments without v3 versions stay unembedded).
func (s *Server) attachRateCardV3ToDeploymentDTO(ctx context.Context, orgID string, dto *modelDeploymentDTO) {
	if dto == nil || s.catalog == nil {
		return
	}
	resolved, err := s.catalog.ResolveEffectiveRateCard(ctx, orgID, dto.ID, 0)
	if err != nil || resolved == nil || resolved.Version == nil {
		return
	}
	layer := resolved.Version.LayerName()
	vnum := resolved.Version.VersionNum
	vid := resolved.Version.ID
	embed := &deploymentRateCardV3DTO{
		ActiveVersionID: &vid, PrecedenceLayer: &layer, VersionNum: &vnum,
	}
	if advisory, aerr := s.catalog.ComputeDriftAdvisory(ctx, orgID, dto.ID, 0); aerr == nil && advisory != nil {
		embed.DriftAdvisory = &driftAdvisoryDTO{
			CandidateVersionID:       advisory.CandidateVersionID,
			CandidatePrecedenceLayer: pricing.LayerName(advisory.CandidateLayer),
			CandidateEffectiveFrom:   time.UnixMilli(advisory.CandidateEffectiveFromMs).UTC().Format(time.RFC3339),
			MaxDeltaBps:              advisory.MaxDeltaBps,
			SunsetDrift:              advisory.SunsetDrift,
		}
	}
	dto.RateCardV3 = embed
}

// handleGetAdminModel returns one logical model with LC-02 state and
// license metadata (BR-021-01).
func (s *Server) handleGetAdminModel(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	modelID := strings.TrimSpace(r.PathValue("modelId"))
	if modelID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	m, err := s.catalog.GetLogicalModel(r.Context(), &orgID, modelID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading logical model", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(m.Version))
	writeJSON(w, http.StatusOK, logicalModelDTOFromCatalog(m))
}

type updateLogicalModelRequestDTO struct {
	DisplayName                  *string           `json:"display_name"`
	ContextWindow                *int64            `json:"context_window"`
	MaxOutputTokens              *int64            `json:"max_output_tokens"`
	CapabilityTiers              map[string]string `json:"capability_tiers"`
	SPDXLicenseID                *string           `json:"spdx_license_id"`
	LicenseClass                 *string           `json:"license_class"`
	RestrictedJurisdictions      *[]string         `json:"restricted_jurisdictions"`
	OutputDistillationProhibited *bool             `json:"output_distillation_prohibited"`
	SunsetAtMs                   *int64            `json:"sunset_at_ms"`
	ReplacementModelSlug         *string           `json:"replacement_model_slug"`
}

// handlePatchAdminModel edits a logical model in place under
// If-Match (BR-021-01 / AC-021-01): identity, deployments, and
// settled lineage are preserved; only the version increments.
func (s *Server) handlePatchAdminModel(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req updateLogicalModelRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	modelID := strings.TrimSpace(r.PathValue("modelId"))
	if modelID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, "") {
		return
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	cur, scope, ok := s.loadModelForWrite(w, r, orgID, modelID)
	if !ok {
		return
	}
	if !requirePlatformScopeForGlobalModel(w, r, sc, scope) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	curDTO := logicalModelDTOFromCatalog(cur)
	if expectedVer != cur.Version {
		writeOptimisticConflict(w, r, cur.Version, curDTO)
		return
	}
	updated, err := s.catalog.UpdateLogicalModel(r.Context(), catalog.UpdateLogicalModelParams{
		OrgID:                      scope,
		ModelID:                    modelID,
		ExpectedVersion:            expectedVer,
		DisplayName:                req.DisplayName,
		ContextWindow:              req.ContextWindow,
		MaxOutputTokens:            req.MaxOutputTokens,
		BaseCapabilities:           req.CapabilityTiers,
		SPDXLicenseID:              req.SPDXLicenseID,
		LicenseClass:               req.LicenseClass,
		RestrictedJurisdictions:    req.RestrictedJurisdictions,
		OutputDistillationProhibited: req.OutputDistillationProhibited,
		SunsetAtMs:                 req.SunsetAtMs,
		ReplacementModelSlug:       req.ReplacementModelSlug,
	})
	if err != nil {
		writeModelLifecycleError(w, r, err, curDTO, nil, modelID)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "logical_model.updated", modelID, map[string]any{
		"version": updated.Version,
	}, requestIDFromContext(r.Context()))
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, logicalModelDTOFromCatalog(updated))
}

// handleDeleteAdminModel soft-tombstones a RETIRED logical model
// (LC-02 RETIRED -> DELETED, PG-004 / AC-021-03). Dependents block
// with 409 model_in_use listing deployment and route blast radius.
func (s *Server) handleDeleteAdminModel(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	modelID := strings.TrimSpace(r.PathValue("modelId"))
	if modelID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, "") {
		return
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	cur, scope, ok := s.loadModelForWrite(w, r, orgID, modelID)
	if !ok {
		return
	}
	if !requirePlatformScopeForGlobalModel(w, r, sc, scope) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	curDTO := logicalModelDTOFromCatalog(cur)
	if expectedVer != cur.Version {
		writeOptimisticConflict(w, r, cur.Version, curDTO)
		return
	}
	updated, err := s.catalog.DeleteLogicalModelLifecycle(r.Context(), scope, modelID, expectedVer)
	if err != nil {
		var dependents *catalog.LogicalModelDependents
		if errors.Is(err, port.ErrResourceInUse) {
			if deps, derr := s.catalog.ListLogicalModelDependents(r.Context(), scope, modelID); derr == nil {
				dependents = &deps
			}
		}
		writeModelLifecycleError(w, r, err, curDTO, dependents, modelID)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "logical_model.deleted", modelID, map[string]any{
		"to_state": updated.State,
	}, requestIDFromContext(r.Context()))
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, logicalModelDTOFromCatalog(updated))
}

type modelLifecycleRequestDTO struct {
	Action            string  `json:"action"`
	SunsetAtMs        *int64  `json:"sunset_at_ms"`
	ReplacementSlug   *string `json:"replacement_slug"`
	ReplacementModelSlug *string `json:"replacement_model_slug"`
}

// handleModelLifecycle executes one LC-02 action on a logical model
// (deprecate/drain/disable/enable/retire) under If-Match.
func (s *Server) handleModelLifecycle(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req modelLifecycleRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	modelID := strings.TrimSpace(r.PathValue("modelId"))
	if modelID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, "") {
		return
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	cur, scope, ok := s.loadModelForWrite(w, r, orgID, modelID)
	if !ok {
		return
	}
	if !requirePlatformScopeForGlobalModel(w, r, sc, scope) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	curDTO := logicalModelDTOFromCatalog(cur)
	if expectedVer != cur.Version {
		writeOptimisticConflict(w, r, cur.Version, curDTO)
		return
	}
	if catalog.IsTombstonedState(cur.State) {
		writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", "cannot apply lifecycle action to tombstoned logical model in state "+cur.State, false, curDTO)
		return
	}
	replacement := req.ReplacementSlug
	if replacement == nil {
		replacement = req.ReplacementModelSlug
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	updated, err := s.catalog.TransitionLogicalModelLifecycle(r.Context(), catalog.ModelLifecycleParams{
		OrgID: scope, ModelID: modelID, Action: action,
		ExpectedVersion: expectedVer, SunsetAtMs: req.SunsetAtMs, ReplacementSlug: replacement,
	})
	if err != nil {
		var dependents *catalog.LogicalModelDependents
		if errors.Is(err, port.ErrResourceInUse) {
			if deps, derr := s.catalog.ListLogicalModelDependents(r.Context(), scope, modelID); derr == nil {
				dependents = &deps
			}
		}
		writeModelLifecycleError(w, r, err, curDTO, dependents, modelID)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "logical_model.lifecycle_applied", modelID, map[string]any{
		"action": action, "to_state": updated.State,
	}, requestIDFromContext(r.Context()))
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, logicalModelDTOFromCatalog(updated))
}

type deploymentLifecycleRequestDTO struct {
	Action string `json:"action"`
}

// handleDeploymentLifecycle executes one LC-02 action on a
// deployment under If-Match; retire blocked by routes returns 409
// model_in_use with the dependent route list.
func (s *Server) handleDeploymentLifecycle(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req deploymentLifecycleRequestDTO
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
	curDTO, ownerProj, sharedJSON, err := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "deployment not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading deployment", true, nil)
		return
	}
	if _, ok := s.authorizeDeploymentScope(w, r, sc, orgID, curDTO, ownerProj, sharedJSON); !ok {
		return
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if expectedVer != curDTO.Version {
		writeOptimisticConflict(w, r, curDTO.Version, curDTO)
		return
	}
	if catalog.IsTombstonedState(curDTO.LifecycleState) {
		writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", "cannot apply lifecycle action to tombstoned deployment in state "+curDTO.LifecycleState, false, curDTO)
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	updated, err := s.catalog.TransitionDeploymentLifecycle(r.Context(), catalog.DeploymentLifecycleParams{
		OrgID: orgID, DeploymentID: depID, Action: action, ExpectedVersion: expectedVer,
	})
	if err != nil {
		if errors.Is(err, port.ErrResourceInUse) {
			deps, derr := s.catalog.ListLogicalModelDependents(r.Context(), &orgID, curDTO.LogicalModelID)
			var dependents *catalog.LogicalModelDependents
			if derr == nil {
				dependents = &deps
			}
			writeModelLifecycleError(w, r, err, curDTO, dependents, curDTO.LogicalModelID)
			return
		}
		writeModelLifecycleError(w, r, err, curDTO, nil, curDTO.LogicalModelID)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "model_deployment.lifecycle_applied", depID, map[string]any{
		"action": action, "to_state": updated.State, "lifecycle_state": updated.LifecycleState,
	}, requestIDFromContext(r.Context()))
	dto, _, _, lerr := s.loadDeploymentDTO(r.Context(), orgID, depID)
	if lerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading updated deployment", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(dto.Version))
	writeJSON(w, http.StatusOK, dto)
}

type discoveredModelDTO struct {
	UpstreamName       string `json:"upstream_model_name"`
	DeploymentID       string `json:"deployment_id"`
	LogicalModelID     string `json:"logical_model_id"`
	MatchedSlug        string `json:"matched_slug,omitempty"`
	MatchConfidencePct int    `json:"match_confidence_pct"`
	Entitled           bool   `json:"entitled"`
	ResidencyBlocked   bool   `json:"residency_blocked"`
	LicenseAllowed     bool   `json:"license_allowed"`
	LicenseReason      string `json:"license_reason,omitempty"`
	State              string `json:"state"`
	LifecycleState     string `json:"lifecycle_state"`
}

func discoveredModelDTOFrom(d catalog.DiscoveredModel) discoveredModelDTO {
	return discoveredModelDTO{
		UpstreamName: d.UpstreamName, DeploymentID: d.DeploymentID, LogicalModelID: d.LogicalModelID,
		MatchedSlug: d.MatchedSlug, MatchConfidencePct: d.MatchConfidencePct,
		Entitled: d.Entitled, ResidencyBlocked: d.ResidencyBlocked,
		LicenseAllowed: d.LicenseAllowed, LicenseReason: d.LicenseReason,
		State: d.State, LifecycleState: d.LifecycleState,
	}
}

// handleDiscoverConnectionModels runs the BlindBroker validation
// probe for one connection, takes the adapter-detected entitled
// model IDs, and persists them as DISCOVERED entitlements
// (FEAT-019 / BR-019-01). Raw credentials never leave the host
// broker; only upstream model names cross into the catalog.
func (s *Server) handleDiscoverConnectionModels(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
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
	if s.probeLimiter != nil && !s.probeLimiter.Allow(orgID+"|"+sc.Actor.PrincipalID, s.nowMs()) {
		writeErrorEnvelope(w, r, http.StatusTooManyRequests, "probe_rate_limited", "rate_limit_error", "connection discovery rate limit exceeded", true, nil)
		return
	}
	if ssrfErr := validateEndpointSSRF(r.Context(), cur.EndpointBaseURL, cur.AllowPrivateIP, s.hostResolver, s.blockedPorts); ssrfErr != nil {
		writeConnectionSSRFError(w, r, ssrfErr)
		return
	}
	if s.broker == nil || (s.providerRuntime == nil && s.providerRuntimeFactory == nil) {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "probe_runtime_unavailable", "upstream_error", "connection discovery broker or extension runtime unavailable", true, nil)
		return
	}
	runtime := s.providerRuntime
	var releaseRuntime func()
	if s.providerRuntimeFactory != nil {
		runtime, releaseRuntime, err = s.providerRuntimeFactory(r.Context(), orgID, connID)
		if err != nil || runtime == nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "probe_runtime_unavailable", "upstream_error", "connection discovery runtime unavailable", true, nil)
			return
		}
		if releaseRuntime != nil {
			defer releaseRuntime()
		}
	}
	var verdictDetected []string
	var failureCode, sanitized string
	switch cur.State {
	case catalog.ConnStateDraft, catalog.ConnStateAuthExpired, catalog.ConnStateSuspendedAdmin:
		verdict, _, verr := s.catalog.ValidateConnection(r.Context(), orgID, connID, runtime, s.broker)
		if verr != nil || verdict == nil || !verdict.Valid {
			if verdict != nil {
				failureCode = verdict.FailureCode
				sanitized = verdict.SanitizedMessage
			} else if verr != nil {
				sanitized = verr.Error()
			}
			writeErrorEnvelope(w, r, http.StatusBadGateway, "discovery_probe_failed", "upstream_error", "discovery probe failed: "+boundSanitizedMessage(sanitized), true, map[string]any{"failure_code": failureCode})
			return
		}
		verdictDetected = verdict.DetectedModelIDs
	case catalog.ConnStateActive, catalog.ConnStateDegraded:
		verdict, verr := s.probeActiveConnection(r.Context(), orgID, cur, runtime)
		if verr != nil || verdict == nil || !verdict.Valid {
			if verdict != nil {
				failureCode = verdict.FailureCode
				sanitized = verdict.SanitizedMessage
			} else if verr != nil {
				sanitized = verr.Error()
			}
			writeErrorEnvelope(w, r, http.StatusBadGateway, "discovery_probe_failed", "upstream_error", "discovery probe failed: "+boundSanitizedMessage(sanitized), true, map[string]any{"failure_code": failureCode})
			return
		}
		verdictDetected = verdict.DetectedModelIDs
	default:
		if catalog.IsTombstonedState(cur.State) {
			writeErrorEnvelope(w, r, http.StatusGone, "tombstoned_resource_non_resurrectable", "conflict_error", fmt.Sprintf("cannot discover models on tombstoned connection in state %s", cur.State), false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_state_transition", "invalid_request_error", fmt.Sprintf("cannot discover models on connection in state %s", cur.State), false, nil)
		return
	}
	rows, err := s.catalog.PersistDiscoveredModels(r.Context(), orgID, connID, verdictDetected)
	if err != nil {
		writeModelLifecycleError(w, r, err, nil, nil, "")
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "connection.models_discovered", connID, map[string]any{
		"detected_count": len(verdictDetected),
		"persisted_count": len(rows),
	}, requestIDFromContext(r.Context()))
	data := make([]discoveredModelDTO, len(rows))
	for i, row := range rows {
		data[i] = discoveredModelDTOFrom(row)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_id": connID,
		"detected_count": len(verdictDetected),
		"data": data,
	})
}

// handleListDiscoveredModels returns persisted discovery entitlements
// for one connection with per-row verdicts.
func (s *Server) handleListDiscoveredModels(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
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
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionConnectionRead); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	rows, err := s.catalog.ListDiscoveredModels(r.Context(), orgID, connID)
	if err != nil {
		writeModelLifecycleError(w, r, err, nil, nil, "")
		return
	}
	data := make([]discoveredModelDTO, len(rows))
	for i, row := range rows {
		data[i] = discoveredModelDTOFrom(row)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_id": connID,
		"data":          data,
		"has_more":      false,
	})
}

type bulkOnboardItemDTO struct {
	DeploymentID      string              `json:"deployment_id"`
	UpstreamModelName string              `json:"upstream_model_name"`
	ConfirmRate       bool                `json:"confirm_rate"`
	LogicalModelID    string              `json:"logical_model_id"`
	RateCard          *rateCardNanoUSDDTO `json:"rate_card"`
}

type bulkOnboardRequestDTO struct {
	ConnectionID string               `json:"connection_id"`
	EnvID        string               `json:"env_id"`
	Items        []bulkOnboardItemDTO `json:"items"`
}

// rateCardDTOToSnapshotPricing converts the wire rate-card DTO to
// the canonical per-token snapshot pricing used by bulk onboarding.
func rateCardDTOToSnapshotPricing(rc rateCardNanoUSDDTO) snapshot.PricingNanoUSD {
	if strings.EqualFold(strings.TrimSpace(rc.TokenRateUnit), "LEGACY_NANO_USD_PER_1M") {
		return snapshot.PricingNanoUSD{
			PricingSchemaVersion: 1, TokenRateUnit: "legacy_nano_usd_per_1m",
			InputPer1MNanoUSD: rc.InputTokenNanoUSD, OutputPer1MNanoUSD: rc.OutputTokenNanoUSD,
			CacheReadPer1MNanoUSD: rc.CacheReadTokenNanoUSD, CacheWritePer1MNanoUSD: rc.CacheWriteTokenNanoUSD,
			ReasoningPer1MNanoUSD: rc.ReasoningTokenNanoUSD, ImagePerUnitNanoUSD: rc.ImageUnitNanoUSD,
			AudioInputPerSecNanoUSD: rc.AudioSecNanoUSD, DocumentPageNanoUSD: rc.DocumentPageNanoUSD,
			SelfHostedZeroRate: rc.SelfHostedZeroRate,
		}
	}
	return snapshot.PricingNanoUSD{
		PricingSchemaVersion: 2, TokenRateUnit: "nano_usd_per_token",
		InputTokenNanoUSD: rc.InputTokenNanoUSD, OutputTokenNanoUSD: rc.OutputTokenNanoUSD,
		CacheReadTokenNanoUSD: rc.CacheReadTokenNanoUSD, CacheWriteTokenNanoUSD: rc.CacheWriteTokenNanoUSD,
		ReasoningTokenNanoUSD: rc.ReasoningTokenNanoUSD, ImagePerUnitNanoUSD: rc.ImageUnitNanoUSD,
		AudioInputPerSecNanoUSD: rc.AudioSecNanoUSD, DocumentPageNanoUSD: rc.DocumentPageNanoUSD,
		SelfHostedZeroRate: rc.SelfHostedZeroRate,
	}
}

// handleBulkOnboard activates discovered entitlements atomically
// (FEAT-019 / AC-019-01): all items validate and commit together or
// the batch rolls back with the offending item named.
func (s *Server) handleBulkOnboard(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req bulkOnboardRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	connID := strings.TrimSpace(req.ConnectionID)
	if connID == "" || len(req.Items) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "connection_id and at least one item are required", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	conn, err := s.catalog.GetProviderConnection(r.Context(), orgID, connID)
	if err != nil {
		if errors.Is(err, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "provider connection not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading provider connection", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelWrite, rbac.TargetScope{OrgID: orgID, ProjectID: ptrStrValue(conn.OwnerProjectID)}) {
		return
	}
	if conn.OwnerProjectID != nil {
		if !s.requireActiveOrgAndProject(w, r, orgID, *conn.OwnerProjectID) {
			return
		}
	} else if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	items := make([]catalog.BulkOnboardItem, len(req.Items))
	for i, dto := range req.Items {
		item := catalog.BulkOnboardItem{
			DeploymentID: strings.TrimSpace(dto.DeploymentID),
			UpstreamModelName: strings.TrimSpace(dto.UpstreamModelName),
			ConfirmRate: dto.ConfirmRate,
			LogicalModelID: strings.TrimSpace(dto.LogicalModelID),
		}
		if dto.RateCard != nil {
			if !validateRateCardNonNegative(*dto.RateCard) {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "rate_card nano-USD values cannot be negative", false, nil)
				return
			}
			pricing := rateCardDTOToSnapshotPricing(*dto.RateCard)
			item.Pricing = &pricing
		}
		items[i] = item
	}
	envSlug := ""
	if strings.TrimSpace(req.EnvID) != "" {
		slug, found, rerr := s.environmentSlugE(r.Context(), orgID, req.EnvID)
		if rerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resolving environment", true, nil)
			return
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
			return
		}
		envSlug = slug
	}
	updated, err := s.catalog.BulkOnboard(r.Context(), catalog.BulkOnboardParams{
		OrgID: orgID, ConnectionID: connID, Env: envSlug, Items: items,
	})
	if err != nil {
		writeModelLifecycleError(w, r, err, nil, nil, "")
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "model_deployment.bulk_onboarded", connID, map[string]any{
		"count": len(updated),
	}, requestIDFromContext(r.Context()))
	data := make([]modelDeploymentDTO, 0, len(updated))
	for _, depl := range updated {
		dto, _, _, lerr := s.loadDeploymentDTO(r.Context(), orgID, depl.ID)
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading onboarded deployment", true, nil)
			return
		}
		data = append(data, dto)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_id": connID,
		"onboarded_count": len(data),
		"data": data,
	})
}

type modelDeprecationDTO struct {
	LogicalModelID       string  `json:"logical_model_id"`
	CanonicalSlug        string  `json:"canonical_slug"`
	State                string  `json:"state"`
	SunsetAtMs           *int64  `json:"sunset_at_ms"`
	ReplacementModelSlug *string `json:"replacement_model_slug"`
	Horizon              string  `json:"horizon"`
}

// handleListModelDeprecations returns the Sunset Radar (FEAT-022).
func (s *Server) handleListModelDeprecations(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	rows, err := s.catalog.ListModelDeprecations(r.Context(), orgID)
	if err != nil {
		writeModelLifecycleError(w, r, err, nil, nil, "")
		return
	}
	data := make([]modelDeprecationDTO, len(rows))
	for i, row := range rows {
		data[i] = modelDeprecationDTO{
			LogicalModelID: row.LogicalModelID, CanonicalSlug: row.CanonicalSlug, State: row.State,
			SunsetAtMs: row.SunsetAtMs, ReplacementModelSlug: row.ReplacementModelSlug, Horizon: row.Horizon,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":     data,
		"has_more": false,
	})
}

type migrationAdviceDTO struct {
	CurrentModelID       string   `json:"current_model_id"`
	CandidateModelID     string   `json:"candidate_model_id"`
	Blocking             bool     `json:"blocking"`
	Flags                []string `json:"flags"`
	InsufficientHistory  bool     `json:"insufficient_history"`
	CapabilityParityPct  int      `json:"capability_parity_pct"`
	MissingCapabilities  []string `json:"missing_capabilities"`
	ContextRegressionPct int      `json:"context_regression_pct"`
	PeakInputTokens      int64    `json:"peak_input_tokens"`
	TraceCount30d        int64    `json:"trace_count_30d"`
	CurrentCostMicros30d   int64    `json:"current_cost_micros_30d"`
	CandidateCostMicros30d *int64   `json:"candidate_cost_micros_30d"`
	CostDeltaMicros30d     *int64   `json:"cost_delta_micros_30d"`
	UncertaintyNotice    string   `json:"uncertainty_notice"`
	SunsetAtMs           *int64   `json:"sunset_at_ms"`
	Horizon              string   `json:"horizon,omitempty"`
	Shadow               *shadowPlanDTO `json:"shadow,omitempty"`
	RouteVersion         *int64   `json:"route_version,omitempty"`
}

type shadowPlanDTO struct {
	TrafficPct      int   `json:"traffic_pct"`
	BudgetCapMicros int64 `json:"budget_cap_micros"`
}

func migrationAdviceDTOFrom(a *catalog.MigrationAdvice) migrationAdviceDTO {
	dto := migrationAdviceDTO{
		CurrentModelID: a.CurrentModelID, CandidateModelID: a.CandidateModelID,
		Blocking: a.Blocking, Flags: a.Flags, InsufficientHistory: a.InsufficientHistory,
		CapabilityParityPct: a.CapabilityParityPct, MissingCapabilities: a.MissingCapabilities,
		ContextRegressionPct: a.ContextRegressionPct, PeakInputTokens: a.PeakInputTokens,
		TraceCount30d: a.TraceCount30d, CurrentCostMicros30d: a.CurrentCostMicros30d,
		CandidateCostMicros30d: a.CandidateCostMicros30d, CostDeltaMicros30d: a.CostDeltaMicros30d,
		UncertaintyNotice: a.UncertaintyNotice, SunsetAtMs: a.SunsetAtMs, Horizon: a.Horizon,
	}
	if a.Shadow != nil {
		dto.Shadow = &shadowPlanDTO{TrafficPct: a.Shadow.TrafficPct, BudgetCapMicros: a.Shadow.BudgetCapMicros}
	}
	return dto
}

type adviseMigrationRequestDTO struct {
	CandidateModelID   string `json:"candidate_model_id"`
	CandidateID        string `json:"candidate_id"`
	ConnectionID       string `json:"connection_id"`
	EnvID              string `json:"env_id"`
	ShadowBudgetMicros *int64 `json:"shadow_budget_micros"`
	ShadowTrafficPct   *int   `json:"shadow_traffic_pct"`
	ApplyCutover       bool   `json:"apply_cutover"`
	RouteID            string `json:"route_id"`
	FromDeploymentID   string `json:"from_deployment_id"`
	ToDeploymentID     string `json:"to_deployment_id"`
}

// handleAdviseMigration evaluates a successor (always) and applies
// the If-Match route cutover when apply_cutover is set and no
// blocking flag fires (FEAT-022 / AC-022-01/02).
func (s *Server) handleAdviseMigration(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req adviseMigrationRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	modelID := strings.TrimSpace(r.PathValue("modelId"))
	candidateID := strings.TrimSpace(req.CandidateModelID)
	if candidateID == "" {
		candidateID = strings.TrimSpace(req.CandidateID)
	}
	if modelID == "" || candidateID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "modelId path value and candidate_model_id are required", false, nil)
		return
	}
	if req.ApplyCutover {
		if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
			s.writeAuthError(w, r, rerr)
			return
		}
		if !s.authorizeModelWriteProject(w, r, sc, orgID, "") {
			return
		}
	} else if !s.authorize(w, r, sc, rbac.ActionModelRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	envSlug := ""
	if strings.TrimSpace(req.EnvID) != "" {
		slug, found, rerr := s.environmentSlugE(r.Context(), orgID, req.EnvID)
		if rerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resolving environment", true, nil)
			return
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
			return
		}
		envSlug = slug
	}
	// MEDIUM-1: cutover rewrites route targets, so it requires
	// ROUTE_WRITE scoped to the target route's own project (mirror
	// routes.go), in addition to MODEL_WRITE above.
	if req.ApplyCutover {
		if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionRouteWrite); rerr != nil {
			s.writeAuthError(w, r, rerr)
			return
		}
		if strings.TrimSpace(req.RouteID) != "" {
			routeDTO, routeProjID, lerr := s.loadRouteResourceDTO(r.Context(), orgID, strings.TrimSpace(req.RouteID))
			if errors.Is(lerr, port.ErrNotFound) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
				return
			}
			if lerr != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading route", true, nil)
				return
			}
			_ = routeDTO
			if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: routeProjID}) {
				return
			}
		}
	}
	advice, err := s.catalog.AdviseMigration(r.Context(), catalog.MigrationAdviceParams{
		OrgID: orgID, ModelID: modelID, CandidateModelID: candidateID,
		ConnectionID: strings.TrimSpace(req.ConnectionID), Env: envSlug,
		ShadowBudgetMicros: req.ShadowBudgetMicros, ShadowTrafficPct: req.ShadowTrafficPct,
	})
	if err != nil {
		writeModelLifecycleError(w, r, err, nil, nil, modelID)
		return
	}
	dto := migrationAdviceDTOFrom(advice)
	if !req.ApplyCutover {
		writeJSON(w, http.StatusOK, dto)
		return
	}
	if advice.Blocking {
		writeErrorEnvelope(w, r, http.StatusConflict, "migration_advisor_blocked", "conflict_error", "migration advisor blocking flags prevent cutover: "+strings.Join(advice.Flags, ","), false, dto)
		return
	}
	if strings.TrimSpace(req.RouteID) == "" || strings.TrimSpace(req.FromDeploymentID) == "" || strings.TrimSpace(req.ToDeploymentID) == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "route_id, from_deployment_id, and to_deployment_id are required to apply cutover", false, dto)
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	newVersion, err := s.catalog.ApplyMigrationCutover(r.Context(), catalog.MigrationCutoverParams{
		OrgID: orgID, RouteID: strings.TrimSpace(req.RouteID), ExpectedRouteVersion: expectedVer,
		FromDeploymentID: strings.TrimSpace(req.FromDeploymentID), ToDeploymentID: strings.TrimSpace(req.ToDeploymentID),
		FromModelID: modelID, CandidateModelID: candidateID,
		Env: envSlug,
	})
	if err != nil {
		writeModelLifecycleError(w, r, err, dto, nil, modelID)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "route.migration_cutover_applied", strings.TrimSpace(req.RouteID), map[string]any{
		"from_model_id": modelID, "to_model_id": candidateID,
		"from_deployment_id": strings.TrimSpace(req.FromDeploymentID),
		"to_deployment_id":   strings.TrimSpace(req.ToDeploymentID),
		"route_version":      newVersion,
	}, requestIDFromContext(r.Context()))
	dto.RouteVersion = &newVersion
	w.Header().Set("ETag", FormatETag(newVersion))
	writeJSON(w, http.StatusOK, dto)
}

type licenseWaiverRequestDTO struct {
	LicenseWaiverRef string `json:"license_waiver_ref"`
	ExpiresAtMs      int64  `json:"expires_at_ms"`
}

// actorHasLicenseWaiverRole reports ORG_OWNER / SECURITY_REVIEWER
// eligibility for legal waivers (BR-023-01/02).
func actorHasLicenseWaiverRole(actor *rbac.Actor, orgID string) bool {
	if actor == nil {
		return false
	}
	for _, b := range actor.Bindings {
		if b.RoleName != rbac.RoleOrgOwner && b.RoleName != rbac.RoleSecurityReviewer {
			continue
		}
		// Explicit scope discrimination (SA LOW-3, mirroring
		// actorHasOrgScopeBinding): org-scoped bindings must target
		// this org; instance-scope bindings are platform-scope grants.
		if b.ScopeType == rbac.ScopeOrg && b.OrgID != nil && *b.OrgID == orgID {
			return true
		}
		if b.ScopeType == rbac.ScopeInstance && b.OrgID == nil {
			return true
		}
	}
	return false
}

// handleGrantLicenseWaiver records a legal weights-license waiver
// (FEAT-023 / AC-023-03). ORG_OWNER or SECURITY_REVIEWER only.
func (s *Server) handleGrantLicenseWaiver(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req licenseWaiverRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	modelID := strings.TrimSpace(r.PathValue("modelId"))
	if modelID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "logical model not found", false, nil)
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionModelWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	if !actorHasLicenseWaiverRole(sc.Actor, orgID) {
		writeErrorEnvelope(w, r, http.StatusForbidden, "permission_denied", "permission_error", "license waivers require ORG_OWNER or SECURITY_REVIEWER", false, nil)
		return
	}
	if !s.authorizeModelWriteProject(w, r, sc, orgID, "") {
		return
	}
	if !s.requireActiveOrg(w, r, orgID) {
		return
	}
	waiver, err := s.catalog.GrantLicenseWaiver(r.Context(), orgID, modelID, req.LicenseWaiverRef, req.ExpiresAtMs, sc.Actor.PrincipalID)
	if err != nil {
		if errors.Is(err, port.ErrInvalidInput) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_license_waiver", "invalid_request_error", err.Error(), false, nil)
			return
		}
		writeModelLifecycleError(w, r, err, nil, nil, modelID)
		return
	}
	s.auditPrincipalEvent(r.Context(), orgID, sc.Actor.PrincipalID, "model.license_waiver_granted", modelID, map[string]any{
		"license_waiver_ref": waiver.Ref, "expires_at_ms": waiver.ExpiresAtMs,
	}, requestIDFromContext(r.Context()))
	writeJSON(w, http.StatusCreated, map[string]any{
		"model_id":           modelID,
		"license_waiver_ref": waiver.Ref,
		"expires_at_ms":      waiver.ExpiresAtMs,
		"granted_by":         waiver.GrantedBy,
	})
}

// checkRouteTargetModelGate enforces the LC-02 bind guard and the
// FEAT-023 license gate for one new route target. Existing routes
// keep serving deprecated models (AC-021-02); only new binds are
// rejected. Returns false after writing the denial envelope.
func (s *Server) checkRouteTargetModelGate(w http.ResponseWriter, r *http.Request, orgID, envID, modelID, deploymentLifecycle string) bool {
	switch deploymentLifecycle {
	case catalog.ModelStateDeprecated, catalog.ModelStateDraining:
		writeErrorEnvelope(w, r, http.StatusConflict, "model_deprecated", "conflict_error", "logical model is "+strings.ToLower(deploymentLifecycle)+" and cannot accept new route bindings", false, nil)
		return false
	case catalog.ModelStateDiscovered, catalog.ModelStateDisabled, catalog.ModelStateRetired, catalog.ModelStateDeleted:
		writeErrorEnvelope(w, r, http.StatusConflict, "model_inactive", "conflict_error", "logical model is "+strings.ToLower(deploymentLifecycle)+" and cannot accept new route bindings", false, nil)
		return false
	}
	model, err := s.catalog.GetLogicalModel(r.Context(), &orgID, modelID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed evaluating route target model gate", true, nil)
		return false
	}
	switch model.State {
	case catalog.ModelStateDeprecated, catalog.ModelStateDraining:
		writeErrorEnvelope(w, r, http.StatusConflict, "model_deprecated", "conflict_error", "logical model is "+strings.ToLower(model.State)+" and cannot accept new route bindings", false, nil)
		return false
	case catalog.ModelStateDiscovered, catalog.ModelStateDisabled, catalog.ModelStateRetired, catalog.ModelStateDeleted:
		writeErrorEnvelope(w, r, http.StatusConflict, "model_inactive", "conflict_error", "logical model is "+strings.ToLower(model.State)+" and cannot accept new route bindings", false, nil)
		return false
	}
	if verdict, ok := s.evaluateModelLicenseGate(r.Context(), orgID, envID, model); !ok {
		writeErrorEnvelope(w, r, http.StatusForbidden, "model_license_denied", "permission_error", "model weights license denied for this organization/environment ("+verdict.Reason+")", false, nil)
		return false
	}
	return true
}
