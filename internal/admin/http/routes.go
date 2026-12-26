// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type routeTargetDTO struct {
	DeploymentID  string `json:"deployment_id"`
	PriorityOrder int    `json:"priority_order,omitempty"`
	Weight        int    `json:"weight"`
}

type routeUpsertRequest struct {
	Slug               string           `json:"slug"`
	EnvID              string           `json:"env_id"`
	Strategy           string           `json:"strategy"`
	AllowedDataRegions []string         `json:"allowed_data_regions"`
	MaxFailoverHops    *int             `json:"max_failover_hops"`
	RequestTimeoutMs   *int             `json:"request_timeout_ms"`
	Targets            []routeTargetDTO `json:"targets"`
	// DOM-04 Part 1 configuration (TP-IMP-0068).
	AffinityConfig *affinityConfigDTO `json:"affinity_config,omitempty"`
	ScoringWeights *scoringWeightsDTO `json:"scoring_weights,omitempty"`
	SLOTargets     *sloTargetsDTO     `json:"slo_targets,omitempty"`
	BurstPolicy    *burstPolicyDTO    `json:"burst_policy,omitempty"`
	// DOM-04 Part 2 configuration (TP-IMP-0069).
	ConditionalRules  []conditionalRuleDTO `json:"conditional_rules,omitempty"`
	CanaryConfig      *canaryConfigDTO     `json:"canary_config,omitempty"`
	ShadowConfig      *shadowConfigDTO     `json:"shadow_config,omitempty"`
	RoutingPlugin     *routingPluginDTO    `json:"routing_plugin,omitempty"`
	TranslationPolicy *string              `json:"translation_policy,omitempty"`
	// DOM-05 hedging policy (TP-IMP-0070, FEAT-035).
	HedgingPolicy *hedgingPolicyDTO `json:"hedging_policy,omitempty"`
	// DOM-07 cache policies (TP-IMP-0073, FEAT-045/046).
	SemanticCachePolicy       *semanticCachePolicyDTO       `json:"semantic_cache_policy,omitempty"`
	UpstreamPromptCachePolicy *upstreamPromptCachePolicyDTO `json:"upstream_prompt_cache_policy,omitempty"`
}

type routeResourceDTO struct {
	ID                 string           `json:"id"`
	Slug               string           `json:"slug"`
	EnvID              string           `json:"env_id"`
	Strategy           string           `json:"strategy"`
	AllowedDataRegions []string         `json:"allowed_data_regions"`
	MaxFailoverHops    int              `json:"max_failover_hops"`
	RequestTimeoutMs   int              `json:"request_timeout_ms"`
	Targets            []routeTargetDTO `json:"targets"`
	Version            int64            `json:"version"`
	UpdatedAt          string           `json:"updated_at"`
	// DOM-04 Part 1 configuration (TP-IMP-0068); nil sections omitted.
	AffinityConfig *affinityConfigDTO `json:"affinity_config,omitempty"`
	ScoringWeights *scoringWeightsDTO `json:"scoring_weights,omitempty"`
	SLOTargets     *sloTargetsDTO     `json:"slo_targets,omitempty"`
	BurstPolicy    *burstPolicyDTO    `json:"burst_policy,omitempty"`
	// DOM-04 Part 2 configuration (TP-IMP-0069); nil sections omitted.
	ConditionalRules  []conditionalRuleDTO `json:"conditional_rules,omitempty"`
	CanaryConfig      *canaryConfigDTO     `json:"canary_config,omitempty"`
	ShadowConfig      *shadowConfigDTO     `json:"shadow_config,omitempty"`
	RoutingPlugin     *routingPluginDTO    `json:"routing_plugin,omitempty"`
	TranslationPolicy string               `json:"translation_policy,omitempty"`
	// DOM-05 hedging policy (TP-IMP-0070, FEAT-035); nil omitted.
	HedgingPolicy *hedgingPolicyDTO `json:"hedging_policy,omitempty"`
	// DOM-07 cache policies (TP-IMP-0073, FEAT-045/046); nil omitted.
	SemanticCachePolicy       *semanticCachePolicyDTO       `json:"semantic_cache_policy,omitempty"`
	UpstreamPromptCachePolicy *upstreamPromptCachePolicyDTO `json:"upstream_prompt_cache_policy,omitempty"`
}

type deploymentSignalDTO struct {
	Inflight   int64 `json:"inflight"`
	QueueDepth int64 `json:"queue_depth"`
}

type routeExplainRequestDTO struct {
	EnvID                string                         `json:"env_id"`
	TargetModel          string                         `json:"target_model"`
	DataRegion           string                         `json:"data_region"`
	Dialect              string                         `json:"dialect"`
	RequiredCapabilities []string                       `json:"required_capabilities"`
	EstimatedInputTokens int64                          `json:"estimated_input_tokens"`
	MaxOutputTokens      int64                          `json:"max_output_tokens"`
	PrefixTexts          []string                       `json:"prefix_texts,omitempty"`
	DeploymentSignals    map[string]deploymentSignalDTO `json:"deployment_signals,omitempty"`
	// DOM-04 Part 2 explain inputs (TP-IMP-0069): mirror the live
	// ResolveRequest enrichment so Explain == Select holds for
	// conditional/canary/shadow decisions.
	RequestTags map[string]string `json:"request_tags,omitempty"`
	HasTools    bool              `json:"has_tools,omitempty"`
	Stateful    bool              `json:"stateful,omitempty"`
	Mutating    bool              `json:"mutating,omitempty"`
	Stream      bool              `json:"stream,omitempty"`
}

func (s *Server) handleListRoutes(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	envFilter := strings.TrimSpace(r.URL.Query().Get("env_id"))
	var scopeProj string
	if envFilter != "" {
		pid, found, err := s.lookupEnvironmentProject(r.Context(), orgID, envFilter)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating environment filter", true, nil)
			return
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
			return
		}
		scopeProj = pid
		if !s.authorize(w, r, sc, rbac.ActionRouteRead, rbac.TargetScope{OrgID: orgID, ProjectID: scopeProj}) {
			return
		}
	} else {
		if !s.authorize(w, r, sc, rbac.ActionRouteRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
			return
		}
	}

	filterHash := sha256HexString("routes|" + envFilter)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "routes", orgID, filterHash)
	if !ok {
		return
	}

	orgWide := actorHasOrgScopeBinding(sc.Actor, orgID)
	projIDs := actorProjectIDs(sc.Actor, orgID)

	var q strings.Builder
	args := []any{orgID}
	q.WriteString(`
		SELECT id, project_id, env_id, route_slug, strategy, max_failover_hops,
		       request_timeout_ms, required_region, routing_config_json, version, created_at_ms, updated_at_ms
		FROM route_policies
		WHERE org_id = ?`)
	if envFilter != "" {
		q.WriteString(` AND env_id = ?`)
		args = append(args, envFilter)
	}
	if !orgWide {
		if len(projIDs) == 0 {
			writeJSON(w, http.StatusOK, paginatedListEnvelope[routeResourceDTO]{Data: []routeResourceDTO{}, HasMore: false})
			return
		}
		q.WriteString(` AND project_id IN (` + strings.Repeat("?,", len(projIDs)-1) + `?)`)
		for _, pid := range projIDs {
			args = append(args, pid)
		}
	}
	if cur != nil {
		q.WriteString(` AND (created_at_ms < ? OR (created_at_ms = ? AND id < ?))`)
		args = append(args, cur.CreatedMs, cur.CreatedMs, cur.LastID)
	}
	q.WriteString(` ORDER BY created_at_ms DESC, id DESC LIMIT ?`)
	args = append(args, limit+1)

	type rteRow struct {
		dto       routeResourceDTO
		createdMs int64
	}
	var items []rteRow
	var scanErr error
	if err := s.withOrgReadTx(r.Context(), orgID, func(qdb adminDBQuerier) error {
		rows, qerr := qdb.QueryContext(r.Context(), s.rebind(q.String()), args...)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id, projID, envID, slug, strategy string
				maxHops, reqTimeoutMs             int
				reqRegion                         sql.NullString
				cfgRaw                            string
				ver, createdMs, updatedMs         int64
			)
			if serr := rows.Scan(&id, &projID, &envID, &slug, &strategy, &maxHops, &reqTimeoutMs, &reqRegion, &cfgRaw, &ver, &createdMs, &updatedMs); serr != nil {
				scanErr = serr
				return nil
			}
			_ = projID
			parsedCfg, perr := snapshot.ParseRoutingConfigJSONStrict(cfgRaw)
			if perr != nil {
				scanErr = perr
				return nil
			}
			regions := parsedCfg.AllowedDataRegions
			if len(regions) == 0 && reqRegion.Valid && reqRegion.String != "" {
				regions = []string{reqRegion.String}
			}
			if regions == nil {
				regions = []string{}
			}
			affDTO, scoDTO, sloDTO, burstDTO := routingConfigDTOs(parsedCfg)
			condDTO, canDTO, shdwDTO, pluginDTO, transDTO := dynamicRoutingDTOs(parsedCfg)
			semDTO, upDTO := cachePolicyDTOs(parsedCfg)
			items = append(items, rteRow{
				dto: routeResourceDTO{
					ID:                        id,
					Slug:                      slug,
					EnvID:                     envID,
					Strategy:                  mapRouteStrategyOpenAPI(strategy),
					AllowedDataRegions:        regions,
					MaxFailoverHops:           maxHops,
					RequestTimeoutMs:          reqTimeoutMs,
					Version:                   ver,
					UpdatedAt:                 formatTimeRFC3339Ms(updatedMs),
					AffinityConfig:            affDTO,
					ScoringWeights:            scoDTO,
					SLOTargets:                sloDTO,
					BurstPolicy:               burstDTO,
					ConditionalRules:          condDTO,
					CanaryConfig:              canDTO,
					ShadowConfig:              shdwDTO,
					RoutingPlugin:             pluginDTO,
					TranslationPolicy:         transDTO,
					SemanticCachePolicy:       semDTO,
					UpstreamPromptCachePolicy: upDTO,
				},
				createdMs: createdMs,
			})
		}
		if ierr := rows.Err(); ierr != nil {
			return ierr
		}
		return rows.Close()
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing routes", true, nil)
		return
	}
	if scanErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scanning route", true, nil)
		return
	}
	for i := range items {
		targets, terr := s.loadRouteTargets(r.Context(), orgID, items[i].dto.ID)
		if terr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading route targets", true, nil)
			return
		}
		items[i].dto.Targets = targets
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	data := make([]routeResourceDTO, len(items))
	for i := range items {
		data[i] = items[i].dto
	}
	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		tok, curErr := encodePaginationCursor(s.cursorSecret, "routes", orgID, filterHash, last.createdMs, last.dto.ID)
		if curErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding cursor", true, nil)
			return
		}
		nextCursor = &tok
	}

	writeJSON(w, http.StatusOK, paginatedListEnvelope[routeResourceDTO]{
		Data:       data,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	})
}

func (s *Server) handleCreateRoute(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req routeUpsertRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}

	norm, ok := s.validateRouteUpsert(w, r, sc, orgID, &req, "", nil)
	if !ok {
		return
	}

	routeID, err := idgen.New(idgen.PrefixRoute)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed minting route id", true, nil)
		return
	}
	now := s.nowMs()

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting route tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping route tx", true, nil)
		return
	}

	var reqRegArg any
	if norm.RequiredRegion != "" {
		reqRegArg = norm.RequiredRegion
	}
	if _, err := tx.ExecContext(r.Context(), s.rebind(`
		INSERT INTO route_policies (
			id, org_id, project_id, env_id, route_slug, strategy,
			max_failover_hops, request_timeout_ms, required_region, routing_config_json, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`),
		routeID, orgID, norm.ProjectID, norm.EnvID, norm.Slug, norm.Strategy,
		norm.MaxFailoverHops, norm.RequestTimeoutMs, reqRegArg, norm.RoutingConfigJSON, now, now,
	); err != nil {
		var pgErr *pgconn.PgError
		if (errors.As(err, &pgErr) && pgErr.Code == "23505") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "route slug already exists in environment", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting route policy", true, nil)
		return
	}

	for _, tgt := range norm.Targets {
		if _, err := tx.ExecContext(r.Context(), s.rebind(`
			INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight)
			VALUES (?, ?, ?, ?, ?)`),
			orgID, routeID, tgt.DeploymentID, tgt.PriorityOrder, tgt.Weight,
		); err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting route targets", true, nil)
			return
		}
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "route_policy", routeID, port.MutationUpsert, false, sc.Actor.PrincipalID, "route.created", map[string]any{
		"route_slug": norm.Slug,
		"env_id":     norm.EnvID,
		"strategy":   norm.Strategy,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording route audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing route", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "route_policy",
		EntityID:     routeID,
		MutationType: port.MutationUpsert,
	})

	regions := norm.RoutingConfig.AllowedDataRegions
	if regions == nil {
		regions = []string{}
	}
	affDTO, scoDTO, sloDTO, burstDTO := routingConfigDTOs(norm.RoutingConfig)
	condDTO, canDTO, shdwDTO, pluginDTO, transDTO := dynamicRoutingDTOs(norm.RoutingConfig)
	semDTO, upDTO := cachePolicyDTOs(norm.RoutingConfig)
	w.Header().Set("ETag", FormatETag(1))
	writeJSON(w, http.StatusCreated, routeResourceDTO{
		ID:                        routeID,
		Slug:                      norm.Slug,
		EnvID:                     norm.EnvID,
		Strategy:                  norm.Strategy,
		AllowedDataRegions:        regions,
		MaxFailoverHops:           norm.MaxFailoverHops,
		RequestTimeoutMs:          norm.RequestTimeoutMs,
		Targets:                   norm.Targets,
		Version:                   1,
		UpdatedAt:                 formatTimeRFC3339Ms(now),
		AffinityConfig:            affDTO,
		ScoringWeights:            scoDTO,
		SLOTargets:                sloDTO,
		BurstPolicy:               burstDTO,
		ConditionalRules:          condDTO,
		CanaryConfig:              canDTO,
		ShadowConfig:              shdwDTO,
		RoutingPlugin:             pluginDTO,
		TranslationPolicy:         transDTO,
		SemanticCachePolicy:       semDTO,
		UpstreamPromptCachePolicy: upDTO,
	})
}

func (s *Server) handleUpdateRoute(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	routeID := strings.TrimSpace(r.PathValue("routeId"))
	if routeID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
		return
	}
	var req routeUpsertRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionRouteWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	curDTO, curProjID, err := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading route", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: curProjID}) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if curDTO.Version != expectedVer {
		writeOptimisticConflict(w, r, curDTO.Version, curDTO)
		return
	}

	// Retained targets keep serving (e.g. a since-deprecated model);
	// the TP-IMP-0064 bind guard applies to newly added targets only.
	retained := make(map[string]bool, len(curDTO.Targets))
	for _, t := range curDTO.Targets {
		retained[t.DeploymentID] = true
	}
	norm, ok := s.validateRouteUpsert(w, r, sc, orgID, &req, curDTO.EnvID, retained)
	if !ok {
		return
	}
	now := s.nowMs()

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting route update tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping route update tx", true, nil)
		return
	}

	var reqRegArg any
	if norm.RequiredRegion != "" {
		reqRegArg = norm.RequiredRegion
	}
	res, err := tx.ExecContext(r.Context(), s.rebind(`
		UPDATE route_policies
		SET route_slug = ?, strategy = ?, max_failover_hops = ?, request_timeout_ms = ?, required_region = ?, routing_config_json = ?,
		    version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		norm.Slug, norm.Strategy, norm.MaxFailoverHops, norm.RequestTimeoutMs, reqRegArg, norm.RoutingConfigJSON, now, orgID, routeID, expectedVer,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if (errors.As(err, &pgErr) && pgErr.Code == "23505") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "route slug already exists in environment", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating route policy", true, nil)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		_ = tx.Rollback()
		latest, _, lerr := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
		if errors.Is(lerr, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
			return
		}
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading route", true, nil)
			return
		}
		writeOptimisticConflict(w, r, latest.Version, latest)
		return
	}

	if _, err := tx.ExecContext(r.Context(), s.rebind(`DELETE FROM route_targets WHERE org_id = ? AND route_id = ?`), orgID, routeID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed replacing route targets", true, nil)
		return
	}
	for _, tgt := range norm.Targets {
		if _, err := tx.ExecContext(r.Context(), s.rebind(`
			INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight)
			VALUES (?, ?, ?, ?, ?)`),
			orgID, routeID, tgt.DeploymentID, tgt.PriorityOrder, tgt.Weight,
		); err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting route targets", true, nil)
			return
		}
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "route_policy", routeID, port.MutationUpsert, false, sc.Actor.PrincipalID, "route.updated", map[string]any{
		"route_slug": norm.Slug,
		"env_id":     norm.EnvID,
		"strategy":   norm.Strategy,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording route update audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing route update", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "route_policy",
		EntityID:     routeID,
		MutationType: port.MutationUpsert,
	})

	regions := norm.RoutingConfig.AllowedDataRegions
	if regions == nil {
		regions = []string{}
	}
	affDTO, scoDTO, sloDTO, burstDTO := routingConfigDTOs(norm.RoutingConfig)
	condDTO, canDTO, shdwDTO, pluginDTO, transDTO := dynamicRoutingDTOs(norm.RoutingConfig)
	semDTO, upDTO := cachePolicyDTOs(norm.RoutingConfig)
	nextVer := expectedVer + 1
	w.Header().Set("ETag", FormatETag(nextVer))
	writeJSON(w, http.StatusOK, routeResourceDTO{
		ID:                        routeID,
		Slug:                      norm.Slug,
		EnvID:                     norm.EnvID,
		Strategy:                  norm.Strategy,
		AllowedDataRegions:        regions,
		MaxFailoverHops:           norm.MaxFailoverHops,
		RequestTimeoutMs:          norm.RequestTimeoutMs,
		Targets:                   norm.Targets,
		Version:                   nextVer,
		UpdatedAt:                 formatTimeRFC3339Ms(now),
		AffinityConfig:            affDTO,
		ScoringWeights:            scoDTO,
		SLOTargets:                sloDTO,
		BurstPolicy:               burstDTO,
		ConditionalRules:          condDTO,
		CanaryConfig:              canDTO,
		ShadowConfig:              shdwDTO,
		RoutingPlugin:             pluginDTO,
		TranslationPolicy:         transDTO,
		SemanticCachePolicy:       semDTO,
		UpstreamPromptCachePolicy: upDTO,
	})
}

func (s *Server) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	routeID := strings.TrimSpace(r.PathValue("routeId"))
	if routeID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionRouteWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	curDTO, curProjID, err := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading route", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: curProjID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, curProjID) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if curDTO.Version != expectedVer {
		writeOptimisticConflict(w, r, curDTO.Version, curDTO)
		return
	}

	now := s.nowMs()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting route delete tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping route delete tx", true, nil)
		return
	}

	if _, err := tx.ExecContext(r.Context(), s.rebind(`DELETE FROM route_targets WHERE org_id = ? AND route_id = ?`), orgID, routeID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting route targets", true, nil)
		return
	}
	res, err := tx.ExecContext(r.Context(), s.rebind(`DELETE FROM route_policies WHERE org_id = ? AND id = ? AND version = ?`), orgID, routeID, expectedVer)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting route", true, nil)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		_ = tx.Rollback()
		latest, _, lerr := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
		if errors.Is(lerr, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
			return
		}
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading route", true, nil)
			return
		}
		writeOptimisticConflict(w, r, latest.Version, latest)
		return
	}

	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "route_policy", routeID, port.MutationDelete, false, sc.Actor.PrincipalID, "route.deleted", map[string]any{
		"route_slug": curDTO.Slug,
		"env_id":     curDTO.EnvID,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording route delete audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing route deletion", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "route_policy",
		EntityID:     routeID,
		MutationType: port.MutationDelete,
	})

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleExplainRoute(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req routeExplainRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}

	envID := strings.TrimSpace(req.EnvID)
	targetModel := strings.TrimSpace(req.TargetModel)
	if envID == "" || targetModel == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "env_id and target_model are required", false, nil)
		return
	}
	projID, found, err := s.lookupEnvironmentProject(r.Context(), orgID, envID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating environment", true, nil)
		return
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteExplain, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
		return
	}

	if s.snapshots == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "snapshot_not_ready", "upstream_error", "configuration snapshot unavailable", true, nil)
		return
	}
	if err := s.snapshots.CheckServingReady(); err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "snapshot_not_ready", "upstream_error", "configuration snapshot unavailable", true, nil)
		return
	}
	snap := s.snapshots.Current()
	if snap == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "snapshot_not_ready", "upstream_error", "configuration snapshot unavailable", true, nil)
		return
	}

	effCfg, okCfg := snap.LookupEffectiveConfig(orgID, projID, envID)
	var effPol policyengine.EffectivePolicy
	if okCfg {
		effPol, err = policyengine.MergeEffectiveFromSnapshot(snap, effCfg, nil)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "policy_engine_unavailable", "upstream_error", "policy engine unavailable", true, nil)
			return
		}
	}

	estIn := req.EstimatedInputTokens
	if estIn == 0 {
		estIn = 512
	}
	maxOut := req.MaxOutputTokens
	if maxOut == 0 {
		maxOut = 1024
	}
	dialect := strings.TrimSpace(req.Dialect)
	if strings.EqualFold(dialect, "normalized") || strings.EqualFold(dialect, "auto") {
		dialect = ""
	}

	var deploySignals map[string]resolver.DeploymentSignal
	if len(req.DeploymentSignals) > 0 {
		deploySignals = make(map[string]resolver.DeploymentSignal, len(req.DeploymentSignals))
		for depID, sig := range req.DeploymentSignals {
			deploySignals[depID] = resolver.DeploymentSignal{
				Inflight:   max(int64(0), sig.Inflight),
				QueueDepth: max(int64(0), sig.QueueDepth),
			}
		}
	}

	res := s.routeResolver.Explain(resolver.ResolveRequest{
		RequestID:            requestIDFromContext(r.Context()),
		Snapshot:             snap,
		OrgID:                orgID,
		ProjectID:            projID,
		EnvID:                envID,
		TargetModel:          targetModel,
		EffectivePolicy:      effPol,
		RequestedDataRegion:  req.DataRegion,
		Dialect:              dialect,
		RequiredCapabilities: req.RequiredCapabilities,
		EstimatedInputTokens: estIn,
		MaxOutputTokens:      maxOut,
		RequireTestedCaps:    effCfg != nil && effCfg.RequireTestedCaps,
		DryRun:               true,
		PrefixTexts:          req.PrefixTexts,
		DeploymentSignals:    deploySignals,
		RequestTags:          req.RequestTags,
		HasTools:             req.HasTools,
		Stateful:             req.Stateful,
		Mutating:             req.Mutating,
		Stream:               req.Stream,
	})
	res.DryRun = true
	writeJSON(w, http.StatusOK, res)
}

type validatedRouteUpsert struct {
	ProjectID        string
	EnvID            string
	Slug             string
	Strategy         string
	RequiredRegion   string
	MaxFailoverHops  int
	RequestTimeoutMs int
	Targets          []routeTargetDTO
	// DOM-04 Part 1 persisted configuration (TP-IMP-0068).
	RoutingConfig     snapshot.RoutingConfig
	RoutingConfigJSON string
}

func (s *Server) validateRouteUpsert(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, req *routeUpsertRequest, lockedEnvID string, retained map[string]bool) (*validatedRouteUpsert, bool) {
	slug := strings.TrimSpace(req.Slug)
	envID := strings.TrimSpace(req.EnvID)
	if lockedEnvID != "" && envID != "" && envID != lockedEnvID {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "env_id cannot be changed on existing route", false, nil)
		return nil, false
	}
	if envID == "" {
		envID = lockedEnvID
	}
	strategy := strings.ToUpper(strings.TrimSpace(req.Strategy))
	if slug == "" || envID == "" || len(req.Targets) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "slug, env_id, and at least one target are required", false, nil)
		return nil, false
	}
	switch strategy {
	case snapshot.RouteStrategyPriorityFailover, snapshot.RouteStrategyWeighted, snapshot.RouteStrategyWeightedRR, snapshot.RouteStrategyLowestCost, snapshot.RouteStrategyLowestLatency, snapshot.RouteStrategyPrefixAffinity, snapshot.RouteStrategyHybridBurst:
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "strategy must be PRIORITY_FAILOVER, WEIGHTED, WEIGHTED_ROUND_ROBIN, LOWEST_COST, LOWEST_LATENCY_EWMA, PREFIX_AFFINITY_CONSISTENT_HASH, or HYBRID_GPU_BURST", false, nil)
		return nil, false
	}

	projID, found, err := s.lookupEnvironmentProject(r.Context(), orgID, envID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating environment", true, nil)
		return nil, false
	}
	if !found {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
		return nil, false
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
		return nil, false
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projID) {
		return nil, false
	}

	maxHops := 3
	if req.MaxFailoverHops != nil {
		if *req.MaxFailoverHops < 0 || *req.MaxFailoverHops > 3 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "max_failover_hops must be between 0 and 3", false, nil)
			return nil, false
		}
		maxHops = *req.MaxFailoverHops
	}
	reqTimeout := 60000
	if req.RequestTimeoutMs != nil {
		if *req.RequestTimeoutMs < 500 || *req.RequestTimeoutMs > 300000 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request_timeout_ms must be between 500 and 300000", false, nil)
			return nil, false
		}
		reqTimeout = *req.RequestTimeoutMs
	}

	allowedRegSet := make(map[string]bool)
	var allowedRegions []string
	for _, rawReg := range req.AllowedDataRegions {
		reg := strings.ToUpper(strings.TrimSpace(rawReg))
		if !isValidDataRegion(reg) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "allowed_data_regions must contain EU, US, APAC, or ON_PREM", false, nil)
			return nil, false
		}
		if !allowedRegSet[reg] {
			allowedRegSet[reg] = true
			allowedRegions = append(allowedRegions, reg)
		}
	}
	// Legacy required_region column mirrors single-region fences only;
	// multi-region fences live authoritatively in routing_config_json
	// (TP-IMP-0068, FEAT-024 monotonic narrowing).
	var reqRegion string
	if len(allowedRegions) == 1 {
		reqRegion = allowedRegions[0]
	}

	effPol, err := s.computeEffectivePolicySQL(r.Context(), orgID, projID, envID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed evaluating residency policy", true, nil)
		return nil, false
	}
	if len(allowedRegSet) > 0 && effPol.HasAllowedDataRegions {
		allowedAnc := make(map[string]bool, len(effPol.AllowedDataRegions))
		for _, r := range effPol.AllowedDataRegions {
			allowedAnc[r] = true
		}
		if !allowedAnc["*"] {
			for reg := range allowedRegSet {
				if !allowedAnc[reg] {
					writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "policy_relaxation_forbidden", "invalid_request_error", fmt.Sprintf("allowed_data_regions %s violates ancestor residency policy", reg), false, nil)
					return nil, false
				}
			}
		}
	}

	seenDeps := make(map[string]bool, len(req.Targets))
	normTargets := make([]routeTargetDTO, 0, len(req.Targets))
	weightSum := 0
	for i, tgt := range req.Targets {
		depID := strings.TrimSpace(tgt.DeploymentID)
		if depID == "" || seenDeps[depID] {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "each target requires a unique deployment_id", false, nil)
			return nil, false
		}
		seenDeps[depID] = true
		if tgt.Weight < 0 || tgt.Weight > 100 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "target weight must be between 0 and 100", false, nil)
			return nil, false
		}
		prio := tgt.PriorityOrder
		if prio < 1 {
			prio = i + 1
		}
		weight := tgt.Weight
		if strategy != snapshot.RouteStrategyWeighted && strategy != snapshot.RouteStrategyWeightedRR && weight == 0 {
			weight = 100
		}
		weightSum += tgt.Weight

		var (
			depRegion      string
			connOwnerProj  sql.NullString
			connSharedJSON string
			depPricingJSON string
			depModelID     string
			depLifecycle   string
		)
		qerr := s.withOrgReadTx(r.Context(), orgID, func(dbq adminDBQuerier) error {
			return dbq.QueryRowContext(r.Context(), s.rebind(`
				SELECT pc.data_region, pc.owner_project_id, pc.shared_project_ids_json, md.pricing_nano_usd_json, md.logical_model_id, md.lifecycle_state
				FROM model_deployments md
				JOIN provider_connections pc ON pc.org_id = md.org_id AND pc.id = md.connection_id
				WHERE md.org_id = ? AND md.id = ?`), orgID, depID,
			).Scan(&depRegion, &connOwnerProj, &connSharedJSON, &depPricingJSON, &depModelID, &depLifecycle)
		})
		if errors.Is(qerr, sql.ErrNoRows) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "target deployment not found", false, nil)
			return nil, false
		}
		if qerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking target deployment", true, nil)
			return nil, false
		}
		if !actorIsOrgOwnerOrOperator(sc.Actor, orgID) {
			vis, visErr := connectionVisibleToAnyProject(connOwnerProj, connSharedJSON, map[string]bool{projID: true})
			if visErr != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed parsing connection visibility metadata", true, nil)
				return nil, false
			}
			if !vis {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "target deployment not found", false, nil)
				return nil, false
			}
		}
		depEnvID, _ := decodeStoredPricingDocument(depPricingJSON)
		if depEnvID != "" && depEnvID != envID {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "target deployment does not belong to environment", false, nil)
			return nil, false
		}
		if len(allowedRegSet) > 0 && !allowedRegSet[depRegion] {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "residency_policy_violation", "invalid_request_error", fmt.Sprintf("deployment %s region %s violates route allowed_data_regions", depID, depRegion), false, nil)
			return nil, false
		}
		// TP-IMP-0064 route-bind guard (BR-021-02 / FEAT-023): new
		// bindings to deprecated models fail 409 model_deprecated;
		// weights-license conflicts fail closed 403. Targets retained
		// from the existing route are exempt: frozen LC-02 blocks
		// attachment to new routes only, so an existing route serving
		// a since-deprecated model stays editable.
		if !retained[depID] && !s.checkRouteTargetModelGate(w, r, orgID, envID, depModelID, depLifecycle) {
			return nil, false
		}

		normTargets = append(normTargets, routeTargetDTO{
			DeploymentID:  depID,
			PriorityOrder: prio,
			Weight:        weight,
		})
	}
	if (strategy == snapshot.RouteStrategyWeighted || strategy == snapshot.RouteStrategyWeightedRR) && weightSum != 100 {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_weight_sum", "invalid_request_error", fmt.Sprintf("WEIGHTED route target weights must sum to 100 (got %d)", weightSum), false, nil)
		return nil, false
	}

	routingCfg, okCfg := s.buildRoutingConfig(w, r, allowedRegions, req.AffinityConfig, req.ScoringWeights, req.SLOTargets, req.BurstPolicy, req.HedgingPolicy)
	if !okCfg {
		return nil, false
	}
	// DOM-04 Part 2 sections (TP-IMP-0069): validate fail-closed, then
	// require every referenced deployment to be a route target so a
	// rule/canary/shadow can never point outside the compliant set.
	if !s.applyDynamicRoutingDTOs(w, r, orgID, &routingCfg, req.ConditionalRules, req.CanaryConfig, req.ShadowConfig, req.RoutingPlugin, req.TranslationPolicy) {
		return nil, false
	}
	// DOM-07 cache policy sections (TP-IMP-0073, FEAT-045/046).
	if !s.applyCachePolicyDTOs(w, r, &routingCfg, req.SemanticCachePolicy, req.UpstreamPromptCachePolicy) {
		return nil, false
	}
	for _, rule := range routingCfg.Conditional {
		for _, depID := range rule.DeploymentIDs {
			if !seenDeps[depID] {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_routing_expression", "invalid_request_error", "conditional rule deployment_id must be a route target", false, nil)
				return nil, false
			}
		}
	}
	if routingCfg.Canary != nil {
		for _, depID := range routingCfg.Canary.DeploymentIDs {
			if !seenDeps[depID] {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_canary_weights", "invalid_request_error", "canary deployment_id must be a route target", false, nil)
				return nil, false
			}
		}
	}
	if routingCfg.Shadow != nil && !seenDeps[routingCfg.Shadow.DeploymentID] {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_request", "invalid_request_error", "shadow deployment_id must be a route target", false, nil)
		return nil, false
	}
	routingCfgJSON, err := snapshot.MarshalRoutingConfigJSON(routingCfg)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding routing configuration", true, nil)
		return nil, false
	}

	return &validatedRouteUpsert{
		ProjectID:         projID,
		EnvID:             envID,
		Slug:              slug,
		Strategy:          strategy,
		RequiredRegion:    reqRegion,
		MaxFailoverHops:   maxHops,
		RequestTimeoutMs:  reqTimeout,
		Targets:           normTargets,
		RoutingConfig:     routingCfg,
		RoutingConfigJSON: routingCfgJSON,
	}, true
}

func (s *Server) loadRouteTargets(ctx context.Context, orgID, routeID string) ([]routeTargetDTO, error) {
	targets := make([]routeTargetDTO, 0)
	err := s.withOrgReadTx(ctx, orgID, func(dbq adminDBQuerier) error {
		rows, err := dbq.QueryContext(ctx, s.rebind(`
			SELECT deployment_id, priority_order, weight
			FROM route_targets
			WHERE org_id = ? AND route_id = ?
			ORDER BY priority_order ASC, deployment_id ASC`), orgID, routeID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t routeTargetDTO
			if scanErr := rows.Scan(&t.DeploymentID, &t.PriorityOrder, &t.Weight); scanErr != nil {
				return scanErr
			}
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return targets, nil
}

func (s *Server) loadRouteResourceDTO(ctx context.Context, orgID, routeID string) (routeResourceDTO, string, error) {
	var (
		dto       routeResourceDTO
		projID    string
		reqRegion sql.NullString
		cfgRaw    string
		updatedMs int64
	)
	err := s.withOrgReadTx(ctx, orgID, func(dbq adminDBQuerier) error {
		return dbq.QueryRowContext(ctx, s.rebind(`
			SELECT id, project_id, env_id, route_slug, strategy, max_failover_hops,
			       request_timeout_ms, required_region, routing_config_json, version, updated_at_ms
			FROM route_policies
			WHERE org_id = ? AND id = ?`), orgID, routeID,
		).Scan(&dto.ID, &projID, &dto.EnvID, &dto.Slug, &dto.Strategy, &dto.MaxFailoverHops, &dto.RequestTimeoutMs, &reqRegion, &cfgRaw, &dto.Version, &updatedMs)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return routeResourceDTO{}, "", port.ErrNotFound
	}
	if err != nil {
		return routeResourceDTO{}, "", err
	}
	parsedCfg, perr := snapshot.ParseRoutingConfigJSONStrict(cfgRaw)
	if perr != nil {
		return routeResourceDTO{}, "", perr
	}
	dto.Strategy = mapRouteStrategyOpenAPI(dto.Strategy)
	dto.AllowedDataRegions = parsedCfg.AllowedDataRegions
	if len(dto.AllowedDataRegions) == 0 && reqRegion.Valid && reqRegion.String != "" {
		dto.AllowedDataRegions = []string{reqRegion.String}
	}
	if dto.AllowedDataRegions == nil {
		dto.AllowedDataRegions = []string{}
	}
	dto.AffinityConfig, dto.ScoringWeights, dto.SLOTargets, dto.BurstPolicy = routingConfigDTOs(parsedCfg)
	dto.ConditionalRules, dto.CanaryConfig, dto.ShadowConfig, dto.RoutingPlugin, dto.TranslationPolicy = dynamicRoutingDTOs(parsedCfg)
	dto.HedgingPolicy = hedgingDTOFromConfig(parsedCfg)
	dto.SemanticCachePolicy, dto.UpstreamPromptCachePolicy = cachePolicyDTOs(parsedCfg)
	dto.UpdatedAt = formatTimeRFC3339Ms(updatedMs)
	targets, err := s.loadRouteTargets(ctx, orgID, routeID)
	if err != nil {
		return routeResourceDTO{}, "", err
	}
	dto.Targets = targets
	return dto, projID, nil
}

// handleRouteCanaryAction implements POST /admin/v1/routes/{id}:promote-canary
// and :abort-canary (TP-IMP-0069, BR-027-02). The segment matcher binds
// "{id}:action" as one segment, parsed here. Guards mirror update:
// session auth, ActionRouteWrite on the route project, active
// org/project, If-Match optimistic concurrency, audit changelog.
func (s *Server) handleRouteCanaryAction(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	rawID := strings.TrimSpace(r.PathValue("routeId"))
	routeID, action, found := strings.Cut(rawID, ":")
	routeID = strings.TrimSpace(routeID)
	if !found || (action != "promote-canary" && action != "abort-canary") || routeID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionRouteWrite); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}
	curDTO, curProjID, err := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading route", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: curProjID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, curProjID) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if curDTO.Version != expectedVer {
		writeOptimisticConflict(w, r, curDTO.Version, curDTO)
		return
	}
	if curDTO.CanaryConfig == nil || len(curDTO.CanaryConfig.DeploymentIDs) == 0 {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_canary_weights", "invalid_request_error", "route has no active canary", false, nil)
		return
	}
	canarySet := make(map[string]bool, len(curDTO.CanaryConfig.DeploymentIDs))
	for _, depID := range curDTO.CanaryConfig.DeploymentIDs {
		canarySet[depID] = true
	}
	if action == "abort-canary" {
		remaining := 0
		for _, tgt := range curDTO.Targets {
			if !canarySet[tgt.DeploymentID] {
				remaining++
			}
		}
		if remaining == 0 {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_canary_weights", "invalid_request_error", "aborting canary would leave the route without targets", false, nil)
			return
		}
	}

	now := s.nowMs()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting canary tx", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scoping canary tx", true, nil)
		return
	}

	var cfgRaw string
	if err := tx.QueryRowContext(r.Context(), s.rebind(`
		SELECT routing_config_json FROM route_policies WHERE org_id = ? AND id = ?`), orgID, routeID).Scan(&cfgRaw); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading route configuration", true, nil)
		return
	}
	parsedCfg, perr := snapshot.ParseRoutingConfigJSONStrict(cfgRaw)
	if perr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed parsing route configuration", true, nil)
		return
	}
	parsedCfg.Canary = nil
	newCfgJSON, merr := snapshot.MarshalRoutingConfigJSON(parsedCfg)
	if merr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding routing configuration", true, nil)
		return
	}

	if action == "promote-canary" {
		// Canary deployments take top priority (stable within groups),
		// the split is retired, and traffic follows normal ranking.
		ordered := make([]routeTargetDTO, 0, len(curDTO.Targets))
		for _, tgt := range curDTO.Targets {
			if canarySet[tgt.DeploymentID] {
				ordered = append(ordered, tgt)
			}
		}
		for _, tgt := range curDTO.Targets {
			if !canarySet[tgt.DeploymentID] {
				ordered = append(ordered, tgt)
			}
		}
		for i, tgt := range ordered {
			if _, err := tx.ExecContext(r.Context(), s.rebind(`
				UPDATE route_targets SET priority_order = ? WHERE org_id = ? AND route_id = ? AND deployment_id = ?`),
				i+1, orgID, routeID, tgt.DeploymentID); err != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed promoting canary targets", true, nil)
				return
			}
		}
	} else {
		for depID := range canarySet {
			if _, err := tx.ExecContext(r.Context(), s.rebind(`
				DELETE FROM route_targets WHERE org_id = ? AND route_id = ? AND deployment_id = ?`),
				orgID, routeID, depID); err != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed aborting canary targets", true, nil)
				return
			}
		}
	}

	res, err := tx.ExecContext(r.Context(), s.rebind(`
		UPDATE route_policies SET routing_config_json = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		newCfgJSON, now, orgID, routeID, expectedVer)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating route canary", true, nil)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		_ = tx.Rollback()
		latest, _, lerr := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
		if errors.Is(lerr, port.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "route not found", false, nil)
			return
		}
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading route", true, nil)
			return
		}
		writeOptimisticConflict(w, r, latest.Version, latest)
		return
	}

	auditEvent := "route.canary_promoted"
	if action == "abort-canary" {
		auditEvent = "route.canary_aborted"
	}
	if err := s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "route_policy", routeID, port.MutationUpsert, false, sc.Actor.PrincipalID, auditEvent, map[string]any{
		"route_slug": curDTO.Slug,
		"env_id":     curDTO.EnvID,
	}, requestIDFromContext(r.Context()), now); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording canary audit", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing canary action", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID:        orgID,
		EntityKind:   "route_policy",
		EntityID:     routeID,
		MutationType: port.MutationUpsert,
	})

	updated, _, lerr := s.loadRouteResourceDTO(r.Context(), orgID, routeID)
	if lerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading route", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, updated)
}

func mapRouteStrategyOpenAPI(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case snapshot.RouteStrategyWeightedRR:
		return snapshot.RouteStrategyWeightedRR
	case snapshot.RouteStrategyWeighted:
		return snapshot.RouteStrategyWeighted
	case snapshot.RouteStrategyLowestLatency:
		return snapshot.RouteStrategyLowestLatency
	case snapshot.RouteStrategyLowestCost:
		return snapshot.RouteStrategyLowestCost
	case snapshot.RouteStrategyPrefixAffinity:
		return snapshot.RouteStrategyPrefixAffinity
	case snapshot.RouteStrategyHybridBurst:
		return snapshot.RouteStrategyHybridBurst
	default:
		return snapshot.RouteStrategyPriorityFailover
	}
}
