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
