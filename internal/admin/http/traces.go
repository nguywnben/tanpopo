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
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type traceWaterfallStageDTO struct {
	Stage      string  `json:"stage"`
	DurationMs float64 `json:"duration_ms"`
	Outcome    string  `json:"outcome"`
}

type traceSummaryDTO struct {
	RequestID       string                   `json:"request_id"`
	Plane           string                   `json:"plane"`
	EnvID           string                   `json:"env_id,omitempty"`
	VirtualKeyID    string                   `json:"virtual_key_id,omitempty"`
	RouteSlug       string                   `json:"route_slug"`
	DeploymentID    *string                  `json:"deployment_id"`
	DataRegion      *string                  `json:"data_region"`
	StatusCode      int                      `json:"status_code"`
	ErrorCode       *string                  `json:"error_code"`
	UsageAccuracy   string                   `json:"usage_accuracy"`
	CostState       string                   `json:"cost_state"`
	TotalCostMicros int64                    `json:"total_cost_micros"`
	TTFTMs          *float64                 `json:"ttft_ms"`
	DurationMs      float64                  `json:"duration_ms"`
	HasDebugPayload bool                     `json:"has_debug_payload"`
	WaterfallStages []traceWaterfallStageDTO `json:"waterfall_stages"`
	CreatedAt       string                   `json:"created_at"`
}

type debugPayloadResponseDTO struct {
	RequestID string `json:"request_id"`
	ExpiresAt string `json:"expires_at"`
	Payload   any    `json:"payload"`
}

type traceFacetsDTO struct {
	StatusCounts    map[string]int64 `json:"status_counts"`
	ErrorCodeCounts map[string]int64 `json:"error_code_counts"`
	PlaneCounts     map[string]int64 `json:"plane_counts"`
}

type traceListEnvelopeDTO struct {
	Data       []traceSummaryDTO `json:"data"`
	NextCursor *string           `json:"next_cursor,omitempty"`
	HasMore    bool              `json:"has_more"`
	Facets     traceFacetsDTO    `json:"facets"`
}

func emptyTraceFacets() traceFacetsDTO {
	return traceFacetsDTO{
		StatusCounts:    map[string]int64{},
		ErrorCodeCounts: map[string]int64{},
		PlaneCounts:     map[string]int64{},
	}
}

// parseTracePageParams mirrors parsePageParams but reports cursor
// failures with the FEAT-048 canonical code invalid_cursor.
func parseTracePageParams(w http.ResponseWriter, r *http.Request, secret []byte, orgID, filterHash string) (int, *cursorPayload, bool) {
	limit := defaultPageLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxPageLimit {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_pagination_limit", "invalid_request_error", fmt.Sprintf("limit must be between 1 and %d", maxPageLimit), false, nil)
			return 0, nil, false
		}
		limit = parsed
	}
	rawCursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	if rawCursor == "" {
		return limit, nil, true
	}
	cur, err := verifyPaginationCursor(secret, rawCursor, "traces", orgID, filterHash)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_cursor", "invalid_request_error", "invalid, expired, or cross-scope pagination cursor", false, nil)
		return 0, nil, false
	}
	return limit, cur, true
}

// handleListTraces is the FEAT-048 server-side faceted trace search:
// multi-dimensional filters pushed into SQL, scope+principal+filter
// bound HMAC keyset cursors, server-side facet counts, and a bounded
// query timeout (408 query_timeout).
func (s *Server) handleListTraces(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	f, ok := parseTraceListFilters(w, r)
	if !ok {
		return
	}
	projIDs, orgWide, ok := s.authorizeTraceFilters(w, r, sc, orgID, f)
	if !ok {
		return
	}
	filterHash := f.filterHash(sc.Actor.PrincipalID, orgID, traceScopeHash(orgWide, projIDs))
	limit, cur, ok := parseTracePageParams(w, r, s.cursorSecret, orgID, filterHash)
	if !ok {
		return
	}
	if !orgWide && len(projIDs) == 0 {
		writeJSON(w, http.StatusOK, traceListEnvelopeDTO{Data: []traceSummaryDTO{}, HasMore: false, Facets: emptyTraceFacets()})
		return
	}

	conds, baseArgs := buildTraceWhere(f, orgID, projIDs, orgWide)
	queryCtx, cancel := context.WithTimeout(r.Context(), traceQueryTimeout)
	defer cancel()

	// Facets describe the full filtered set, not the cursor remainder.
	facetConds := append([]string(nil), conds...)
	args := []any{s.nowMs()}
	args = append(args, baseArgs...)
	if cur != nil {
		conds = append(conds, `(t.created_at_ms < ? OR (t.created_at_ms = ? AND t.request_id < ?))`)
		args = append(args, cur.CreatedMs, cur.CreatedMs, cur.LastID)
	}
	args = append(args, limit+1)

	query := `
		SELECT t.request_id, t.created_at_ms, t.project_id, t.env_id, t.virtual_key_id,
		       t.entry_point, t.route_slug, t.selected_deployment_id, t.http_status,
		       t.canonical_error_code, t.ttft_ms, t.total_duration_ms, t.waterfall_stages_json,
		       pc.data_region,
		       (SELECT us.usage_accuracy FROM usage_settlements us WHERE us.org_id = t.org_id AND us.request_id = t.request_id ORDER BY us.settled_at_ms DESC LIMIT 1),
		       (SELECT COALESCE(SUM(us.total_cost_micros), 0) FROM usage_settlements us WHERE us.org_id = t.org_id AND us.request_id = t.request_id),
		       EXISTS(SELECT 1 FROM debug_payload_blobs d WHERE d.org_id = t.org_id AND d.project_id = t.project_id AND d.request_id = t.request_id AND d.expires_at_ms > ?)
		FROM request_traces_meta t
		LEFT JOIN provider_connections pc ON pc.org_id = t.org_id AND pc.id = t.connection_id
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY t.created_at_ms DESC, t.request_id DESC
		LIMIT ?`

	type trRow struct {
		dto       traceSummaryDTO
		createdMs int64
	}
	var items []trRow
	var scanErr error
	if err := s.withOrgReadTx(queryCtx, orgID, func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(queryCtx, s.rebind(query), args...)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			dto, createdMs, serr := scanTraceSummaryRow(rows)
			if serr != nil {
				scanErr = serr
				return nil
			}
			items = append(items, trRow{dto: dto, createdMs: createdMs})
		}
		if ierr := rows.Err(); ierr != nil {
			return ierr
		}
		return rows.Close()
	}); err != nil {
		s.writeTraceQueryError(w, r, queryCtx, err, "failed listing traces")
		return
	}
	if scanErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed scanning trace", true, nil)
		return
	}
	if traceQueryDeadlineExceeded(queryCtx) {
		s.writeTraceQueryError(w, r, queryCtx, context.DeadlineExceeded, "failed listing traces")
		return
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	data := make([]traceSummaryDTO, len(items))
	for i := range items {
		data[i] = items[i].dto
	}
	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		tok, curErr := encodePaginationCursor(s.cursorSecret, "traces", orgID, filterHash, last.createdMs, last.dto.RequestID)
		if curErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding cursor", true, nil)
			return
		}
		nextCursor = &tok
	}

	facets := s.queryTraceFacets(queryCtx, orgID, facetConds, baseArgs)
	writeJSON(w, http.StatusOK, traceListEnvelopeDTO{
		Data:       data,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Facets:     facets,
	})
}

func (s *Server) writeTraceQueryError(w http.ResponseWriter, r *http.Request, queryCtx context.Context, err error, message string) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(queryCtx.Err(), context.DeadlineExceeded) || traceQueryDeadlineExceeded(queryCtx) {
		writeErrorEnvelope(w, r, http.StatusRequestTimeout, "query_timeout", "upstream_error", "trace query timed out", true, nil)
		return
	}
	writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", message, true, nil)
}

// queryTraceFacets computes server-side facet counts over the same
// predicate set as the page query (without cursor/limit). Errors degrade
// to empty facets rather than failing the page.
func (s *Server) queryTraceFacets(ctx context.Context, orgID string, conds []string, args []any) traceFacetsDTO {
	facets := emptyTraceFacets()
	where := strings.Join(conds, " AND ")
	_ = s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		statusRows, err := q.QueryContext(ctx, s.rebind(`SELECT http_status, COUNT(*) FROM request_traces_meta t WHERE `+where+` GROUP BY http_status`), args...)
		if err != nil {
			return nil
		}
		defer func() { _ = statusRows.Close() }()
		for statusRows.Next() {
			var status int
			var count int64
			if err := statusRows.Scan(&status, &count); err == nil {
				facets.StatusCounts[strconv.Itoa(status)] = count
			}
		}
		_ = statusRows.Close()

		codeRows, err := q.QueryContext(ctx, s.rebind(`SELECT canonical_error_code, COUNT(*) FROM request_traces_meta t WHERE `+where+` AND canonical_error_code IS NOT NULL GROUP BY canonical_error_code ORDER BY COUNT(*) DESC LIMIT 10`), args...)
		if err != nil {
			return nil
		}
		defer func() { _ = codeRows.Close() }()
		for codeRows.Next() {
			var code string
			var count int64
			if err := codeRows.Scan(&code, &count); err == nil && code != "" {
				facets.ErrorCodeCounts[code] = count
			}
		}
		_ = codeRows.Close()

		planeRows, err := q.QueryContext(ctx, s.rebind(`SELECT entry_point, COUNT(*) FROM request_traces_meta t WHERE `+where+` GROUP BY entry_point`), args...)
		if err != nil {
			return nil
		}
		defer func() { _ = planeRows.Close() }()
		for planeRows.Next() {
			var entryPoint string
			var count int64
			if err := planeRows.Scan(&entryPoint, &count); err == nil {
				plane := mapTracePlaneOpenAPI(entryPoint)
				facets.PlaneCounts[plane] += count
			}
		}
		return planeRows.Close()
	})
	return facets
}

func (s *Server) handleGetTraceWaterfall(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	reqID := strings.TrimSpace(r.PathValue("requestId"))
	if reqID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "trace not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionTraceReadMeta); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	dto, projID, err := s.loadTraceByRequestID(r.Context(), orgID, reqID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "trace not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading trace", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionTraceReadMeta, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
		return
	}

	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) handleGetTraceDebugPayload(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	reqID := strings.TrimSpace(r.PathValue("requestId"))
	if reqID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "debug payload not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if rerr := rbac.HasAnyPermissionInOrg(sc.Actor, orgID, rbac.ActionTraceReadDebugBlob); rerr != nil {
		s.writeAuthError(w, r, rerr)
		return
	}

	var (
		blobOrgID, projID string
		nonce, ciphertext []byte
		expiresAtMs       int64
	)
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`
		SELECT org_id, project_id, nonce, encrypted_payload_aead, expires_at_ms
		FROM debug_payload_blobs
		WHERE org_id = ? AND request_id = ?
		ORDER BY created_at_ms DESC LIMIT 1`), orgID, reqID,
		).Scan(&blobOrgID, &projID, &nonce, &ciphertext, &expiresAtMs)
	})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && blobOrgID != orgID) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "debug payload not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed querying debug payload", true, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionTraceReadDebugBlob, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
		return
	}

	now := s.nowMs()
	if expiresAtMs <= now {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "debug payload expired or unavailable", false, nil)
		return
	}
	if s.vault == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "vault_unavailable", "upstream_error", "vault is not configured for debug payload decryption", true, nil)
		return
	}

	plaintext, err := s.vault.UnsealProjectBlob(r.Context(), orgID, projID, vault.RecordKindDebugBlob, reqID, nonce, ciphertext)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "debug payload unreadable or crypto-shredded", false, nil)
		return
	}
	defer clear(plaintext)

	var decodedObj map[string]any
	var payloadOut any
	if uErr := json.Unmarshal(plaintext, &decodedObj); uErr == nil && decodedObj != nil {
		payloadOut = decodedObj
	} else {
		payloadOut = map[string]any{"raw": string(plaintext)}
	}

	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed minting audit id", true, nil)
		return
	}
	rawMeta, _ := json.Marshal(map[string]any{
		"project_id":    projID,
		"expires_at_ms": expiresAtMs,
	})
	if err := s.audit.Append(r.Context(), port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  now,
		OrgID:        &orgID,
		ActorKind:    "PRINCIPAL",
		ActorID:      sc.Actor.PrincipalID,
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    "trace.debug_payload_viewed",
		TargetType:   "request_trace",
		TargetID:     reqID,
		RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
		MetadataJSON: string(rawMeta),
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording immutable debug payload view audit", true, nil)
		return
	}

	writeJSON(w, http.StatusOK, debugPayloadResponseDTO{
		RequestID: reqID,
		ExpiresAt: formatTimeRFC3339Ms(expiresAtMs),
		Payload:   payloadOut,
	})
}

func (s *Server) loadTraceByRequestID(ctx context.Context, orgID, reqID string) (traceSummaryDTO, string, error) {
	nowMs := s.nowMs()
	var (
		dto       traceSummaryDTO
		createdMs int64
		projID    string
	)
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(`
		SELECT t.request_id, t.created_at_ms, t.project_id, t.env_id, t.virtual_key_id,
		       t.entry_point, t.route_slug, t.selected_deployment_id, t.http_status,
		       t.canonical_error_code, t.ttft_ms, t.total_duration_ms, t.waterfall_stages_json,
		       pc.data_region,
		       (SELECT us.usage_accuracy FROM usage_settlements us WHERE us.org_id = t.org_id AND us.request_id = t.request_id ORDER BY us.settled_at_ms DESC LIMIT 1),
		       (SELECT COALESCE(SUM(us.total_cost_micros), 0) FROM usage_settlements us WHERE us.org_id = t.org_id AND us.request_id = t.request_id),
		       EXISTS(SELECT 1 FROM debug_payload_blobs d WHERE d.org_id = t.org_id AND d.project_id = t.project_id AND d.request_id = t.request_id AND d.expires_at_ms > ?)
		FROM request_traces_meta t
		LEFT JOIN provider_connections pc ON pc.org_id = t.org_id AND pc.id = t.connection_id
		WHERE t.org_id = ? AND t.request_id = ?
		ORDER BY t.created_at_ms DESC LIMIT 1`), nowMs, orgID, reqID,
		)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			if rerr := rows.Err(); rerr != nil {
				return rerr
			}
			return port.ErrNotFound
		}
		var serr error
		dto, createdMs, projID, serr = scanTraceSummaryRowWithProject(rows)
		_ = createdMs
		if serr != nil {
			return serr
		}
		if ierr := rows.Err(); ierr != nil {
			return ierr
		}
		return rows.Close()
	})
	if err != nil {
		return traceSummaryDTO{}, "", err
	}
	return dto, projID, nil
}

func scanTraceSummaryRow(rows *sql.Rows) (traceSummaryDTO, int64, error) {
	dto, createdMs, _, err := scanTraceSummaryRowWithProject(rows)
	return dto, createdMs, err
}

func scanTraceSummaryRowWithProject(rows *sql.Rows) (traceSummaryDTO, int64, string, error) {
	var (
		reqID, projID, envID, entryPoint, stagesJSON       string
		vkID, routeSlug, depID, errCode, dataReg, accuracy sql.NullString
		ttftMs                                             sql.NullInt64
		createdMs, totalDurMs, costMicros                  int64
		httpStatus                                         int
		hasBlob                                            port.FlexBool
	)
	if err := rows.Scan(
		&reqID, &createdMs, &projID, &envID, &vkID,
		&entryPoint, &routeSlug, &depID, &httpStatus,
		&errCode, &ttftMs, &totalDurMs, &stagesJSON,
		&dataReg, &accuracy, &costMicros, &hasBlob,
	); err != nil {
		return traceSummaryDTO{}, 0, "", err
	}

	// FEAT-047: stored stages use duration_us/status; map them onto the
	// canonical 12-stage DTO shape (duration_ms/outcome) on read.
	var ttftPtrVal *int64
	if ttftMs.Valid {
		v := ttftMs.Int64
		ttftPtrVal = &v
	}
	stages := mapStoredTraceStagesJSON(stagesJSON, ttftPtrVal)

	var ttftPtr *float64
	if ttftMs.Valid {
		v := float64(ttftMs.Int64)
		ttftPtr = &v
	}

	usageAcc := "UNSETTLED"
	if accuracy.Valid && accuracy.String != "" {
		usageAcc = accuracy.String
	}

	routeStr := ""
	if routeSlug.Valid {
		routeStr = routeSlug.String
	}
	vkStr := ""
	if vkID.Valid {
		vkStr = vkID.String
	}

	return traceSummaryDTO{
		RequestID:       reqID,
		Plane:           mapTracePlaneOpenAPI(entryPoint),
		EnvID:           envID,
		VirtualKeyID:    vkStr,
		RouteSlug:       routeStr,
		DeploymentID:    sqlNullStrPtr(depID),
		DataRegion:      sqlNullStrPtr(dataReg),
		StatusCode:      httpStatus,
		ErrorCode:       sqlNullStrPtr(errCode),
		UsageAccuracy:   usageAcc,
		CostState:       usageAcc,
		TotalCostMicros: costMicros,
		TTFTMs:          ttftPtr,
		DurationMs:      float64(totalDurMs),
		HasDebugPayload: bool(hasBlob),
		WaterfallStages: stages,
		CreatedAt:       formatTimeRFC3339Ms(createdMs),
	}, createdMs, projID, nil
}

func mapTracePlaneOpenAPI(entryPoint string) string {
	switch strings.ToLower(strings.TrimSpace(entryPoint)) {
	case "native_http":
		return "NATIVE"
	case "mcp_http":
		return "MCP"
	case "a2a_http":
		return "A2A"
	default:
		return "PROVIDER"
	}
}
