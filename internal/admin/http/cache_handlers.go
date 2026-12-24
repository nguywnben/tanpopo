// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	ingresscache "github.com/nguywnben/tanpopo/internal/ingress/cache"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0073 (DOM-07) admin cache surface: scoped invalidation
// (POST /admin/v1/cache:invalidate, FEAT-044/045), tenant analytics
// (GET /admin/v1/cache/analytics), and semantic namespace lifecycle
// (POST|GET /admin/v1/cache/semantic/namespaces, FEAT-045). Route
// registration lives in server.go (path refinement, TP-IMP-0071
// Ruling-B pattern). Handlers are org/project scoped under FORCE RLS
// and return counts only — never cached payload bytes.

func (s *Server) exactCache() (*ingresscache.ExactCache, error) {
	if s.db == nil || s.vault == nil {
		return nil, errors.New("cache stores unavailable")
	}
	return ingresscache.NewExactCache(ingresscache.Config{DB: s.db, Vault: s.vault, NowMs: s.nowMs})
}

func (s *Server) semanticCache() (*ingresscache.SemanticCache, error) {
	if s.db == nil || s.vault == nil {
		return nil, errors.New("cache stores unavailable")
	}
	return ingresscache.NewSemanticCache(ingresscache.SemanticConfig{DB: s.db, Vault: s.vault, NowMs: s.nowMs})
}

func (s *Server) appendCacheAudit(ctx context.Context, orgID, entityID, mutationType, eventType string, actorID string, meta map[string]any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	if err := s.appendChangelogAndAuditTx(ctx, tx, &orgID, "response_cache", entityID, mutationType, false, actorID, eventType, meta, requestIDFromContext(ctx), s.nowMs()); err != nil {
		return err
	}
	return tx.Commit()
}

type invalidateCacheRequest struct {
	ProjectID string `json:"project_id"`
	EnvID     string `json:"env_id,omitempty"`
	Tier      string `json:"tier,omitempty"`
}

// handleInvalidateCache implements POST /admin/v1/cache:invalidate
// (BR-044-03 / BR-045-03): scoped exact-cache deletion or semantic
// namespace flush. Tier may come from ?tier=exact|semantic or the body.
func (s *Server) handleInvalidateCache(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req invalidateCacheRequest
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
	projectID := strings.TrimSpace(req.ProjectID)
	if projectID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "project_id is required", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
		return
	}
	tier := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tier")))
	if tier == "" {
		tier = strings.ToLower(strings.TrimSpace(req.Tier))
	}
	if tier == "" {
		tier = "exact"
	}
	envID := strings.TrimSpace(req.EnvID)
	ctx := r.Context()

	switch tier {
	case "exact":
		ec, err := s.exactCache()
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "cache_unavailable", "upstream_error", "exact cache unavailable", true, nil)
			return
		}
		n, err := ec.InvalidateProject(ctx, orgID, projectID, envID)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed invalidating exact cache", true, nil)
			return
		}
		if aErr := s.appendCacheAudit(ctx, orgID, projectID, port.MutationDelete, "cache.invalidated", sc.Actor.PrincipalID, map[string]any{
			"tier": "exact", "project_id": projectID, "env_id": envID, "deleted_entries": n,
		}); aErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording cache audit", true, nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"tier": "exact", "project_id": projectID, "env_id": envID, "deleted_entries": n,
		})
	case "semantic":
		if envID == "" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "env_id is required for semantic invalidation", false, nil)
			return
		}
		scache, err := s.semanticCache()
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "cache_unavailable", "upstream_error", "semantic cache unavailable", true, nil)
			return
		}
		n, err := scache.FlushNamespace(ctx, orgID, projectID, envID)
		if err != nil {
			if errors.Is(err, ingresscache.ErrSemanticNamespaceInvalid) {
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "semantic cache namespace not found", false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed flushing semantic cache", true, nil)
			return
		}
		if aErr := s.appendCacheAudit(ctx, orgID, projectID, port.MutationDelete, "cache.semantic_flushed", sc.Actor.PrincipalID, map[string]any{
			"tier": "semantic", "project_id": projectID, "env_id": envID, "flushed_entries": n,
		}); aErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording cache audit", true, nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"tier": "semantic", "project_id": projectID, "env_id": envID, "flushed_entries": n,
		})
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "tier must be exact or semantic", false, nil)
	}
}

// handleCacheAnalytics implements GET /admin/v1/cache/analytics
// (BR-044-03): counts-only tenant cache statistics. Entry counts are
// DB-authoritative (FORCE RLS); hit/miss counters are process-local.
func (s *Server) handleCacheAnalytics(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "project_id is required", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteRead, rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
		return
	}
	envID := strings.TrimSpace(r.URL.Query().Get("env_id"))
	ctx := r.Context()

	ec, err := s.exactCache()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "cache_unavailable", "upstream_error", "exact cache unavailable", true, nil)
		return
	}
	stats, err := ec.Stats(ctx, orgID, projectID, envID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed querying cache analytics", true, nil)
		return
	}
	scache, err := s.semanticCache()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "cache_unavailable", "upstream_error", "semantic cache unavailable", true, nil)
		return
	}
	namespaces, err := scache.ListNamespaces(ctx, orgID, projectID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing semantic namespaces", true, nil)
		return
	}
	filtered := make([]ingresscache.SemanticNamespace, 0, len(namespaces))
	for _, ns := range namespaces {
		if envID == "" || ns.EnvID == envID {
			filtered = append(filtered, ns)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": projectID,
		"env_id":     envID,
		"exact":      stats,
		"semantic": map[string]any{
			"namespaces": filtered,
			"counters":   scache.Counters(),
		},
	})
}

type upsertSemanticNamespaceRequest struct {
	ProjectID               string `json:"project_id"`
	EnvID                   string `json:"env_id"`
	ExtensionInstallationID string `json:"extension_installation_id"`
	Mode                    string `json:"mode"`
	SimilarityFloorBPS      *int64 `json:"similarity_floor_bps,omitempty"`
	TTLMs                   *int64 `json:"ttl_ms,omitempty"`
	// ZDRVerified attests the serving target is zero-data-retention:
	// LIVE_SERVE semantic serving conflicts with ZDR (422
	// cache_zdr_policy_conflict, FEAT-045).
	ZDRVerified bool `json:"zdr_verified,omitempty"`
}

// handleUpsertSemanticNamespace implements
// POST /admin/v1/cache/semantic/namespaces (FEAT-045): create/update
// the tenant semantic namespace for one env. Returns 201 on create,
// 200 on update.
func (s *Server) handleUpsertSemanticNamespace(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req upsertSemanticNamespaceRequest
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
	projectID := strings.TrimSpace(req.ProjectID)
	envID := strings.TrimSpace(req.EnvID)
	extID := strings.TrimSpace(req.ExtensionInstallationID)
	mode := ingresscache.SemanticMode(strings.ToUpper(strings.TrimSpace(req.Mode)))
	if projectID == "" || envID == "" || extID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "project_id, env_id, and extension_installation_id are required", false, nil)
		return
	}
	if mode != "" && !mode.Valid() {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_semantic_cache_policy", "invalid_request_error", "mode must be OFF, SHADOW_LOG_ONLY, or LIVE_SERVE", false, nil)
		return
	}
	if mode == ingresscache.SemanticLiveServe && req.ZDRVerified {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "cache_zdr_policy_conflict", "invalid_request_error", "LIVE_SERVE semantic caching conflicts with zero-data-retention targets", false, nil)
		return
	}
	floor := int64(9500)
	if req.SimilarityFloorBPS != nil {
		floor = *req.SimilarityFloorBPS
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteWrite, rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
		return
	}
	ctx := r.Context()
	// Env must belong to this project; installation must exist.
	var envOK bool
	envErr := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		var one int
		err := q.QueryRowContext(ctx, s.rebind(`SELECT 1 FROM environments WHERE org_id = ? AND project_id = ? AND id = ?`), orgID, projectID, envID).Scan(&one)
		envOK = err == nil
		return err
	})
	if envErr != nil && !errors.Is(envErr, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying environment", true, nil)
		return
	}
	if !envOK {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found in project", false, nil)
		return
	}
	var instOK bool
	instErr := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		var one int
		// SA L2 remediation: installations are instance-global (no
		// org_id column exists), so scope the reference oracle by
		// requiring a CACHE_STRATEGY package installation explicitly.
		err := q.QueryRowContext(ctx, s.rebind(`SELECT 1 FROM extension_installations i JOIN extension_packages p ON p.id = i.package_id WHERE i.id = ? AND p.extension_kind = 'CACHE_STRATEGY'`), extID).Scan(&one)
		instOK = err == nil
		return err
	})
	if instErr != nil && !errors.Is(instErr, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying extension installation", true, nil)
		return
	}
	if !instOK {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
		return
	}

	scache, err := s.semanticCache()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "cache_unavailable", "upstream_error", "semantic cache unavailable", true, nil)
		return
	}
	ns := ingresscache.SemanticNamespace{
		OrgID: orgID, ProjectID: projectID, EnvID: envID,
		ExtensionInstallationID: extID, Mode: mode,
		SimilarityFloorBPS: floor,
	}
	if req.TTLMs != nil {
		ns.TTLMs = *req.TTLMs
	}
	stored, err := scache.UpsertNamespace(ctx, ns)
	if err != nil {
		if errors.Is(err, ingresscache.ErrInvalidSimilarityFloor) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_similarity_floor", "invalid_request_error", "similarity_floor_bps must be between 9500 and 10000", false, nil)
			return
		}
		if errors.Is(err, ingresscache.ErrSemanticNamespaceInvalid) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_semantic_cache_policy", "invalid_request_error", err.Error(), false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed storing semantic namespace", true, nil)
		return
	}
	event := "cache.semantic_namespace_upserted"
	if stored.Version <= 1 {
		event = "cache.semantic_namespace_created"
	}
	if aErr := s.appendCacheAudit(ctx, orgID, stored.ID, port.MutationUpsert, event, sc.Actor.PrincipalID, map[string]any{
		"project_id": projectID, "env_id": envID, "mode": string(stored.Mode), "similarity_floor_bps": stored.SimilarityFloorBPS,
	}); aErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording cache audit", true, nil)
		return
	}
	status := http.StatusOK
	if stored.Version <= 1 {
		status = http.StatusCreated
	}
	writeJSON(w, status, stored)
}

// handleListSemanticNamespaces implements
// GET /admin/v1/cache/semantic/namespaces?project_id=...
func (s *Server) handleListSemanticNamespaces(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "project_id is required", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionRouteRead, rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) {
		return
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
		return
	}
	scache, err := s.semanticCache()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "cache_unavailable", "upstream_error", "semantic cache unavailable", true, nil)
		return
	}
	namespaces, err := scache.ListNamespaces(r.Context(), orgID, projectID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing semantic namespaces", true, nil)
		return
	}
	if namespaces == nil {
		namespaces = []ingresscache.SemanticNamespace{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": namespaces})
}
