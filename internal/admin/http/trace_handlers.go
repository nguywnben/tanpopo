// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	otel "github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// TP-IMP-0075 (FEAT-047..049, FEAT-053): faceted trace export and the
// authenticated live trace tail. List/get handlers live in traces.go;
// shared filter, scope, and stage-mapping helpers live here so both
// surfaces bind cursors and authorization identically.

const (
	traceExportBatchSize       = 500
	traceStreamMaxPerPrincipal = 3
	traceSpikeWindowSeconds    = 60
	traceSpikeErrorThreshold   = 10

	traceStreamHeartbeatInterval  = 15 * time.Second
	traceStreamRevalidateInterval = 2 * time.Second
)

// traceQueryTimeout bounds one faceted list/export batch query
// (408 query_timeout). Variable so tests can force the deadline path.
var traceQueryTimeout = 10 * time.Second

// traceQueryDeadlineExceeded reports whether ctx's deadline has passed by
// wall clock. A driver's ctx check races the timer goroutine: on a loaded
// runner a trivial query can complete before the timer marks the context
// expired even with a near-zero budget (observed on windows-2022 CI), so
// handlers consult the deadline directly instead of trusting driver errors.
func traceQueryDeadlineExceeded(ctx context.Context) bool {
	dl, ok := ctx.Deadline()
	return ok && time.Now().After(dl)
}

// traceListFilters is the shared FEAT-048 facet set for list + export.
type traceListFilters struct {
	EnvID     string
	ProjectID string
	StatusRaw string
	Model     string
	ErrorCode string
	Plane     string
	FromMs    int64
	ToMs      int64
}

// parseTraceListFilters validates the from/to window (422
// invalid_time_window, finops precedent) and the status token shape.
func parseTraceListFilters(w http.ResponseWriter, r *http.Request) (traceListFilters, bool) {
	q := r.URL.Query()
	f := traceListFilters{
		EnvID:     strings.TrimSpace(q.Get("env_id")),
		ProjectID: strings.TrimSpace(q.Get("project_id")),
		StatusRaw: strings.TrimSpace(q.Get("status")),
		Model:     strings.TrimSpace(q.Get("model")),
		ErrorCode: strings.ToLower(strings.TrimSpace(q.Get("error_code"))),
		Plane:     strings.ToUpper(strings.TrimSpace(q.Get("plane"))),
	}
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		parsed, ok := parseTraceWindowBound(rawFrom)
		if !ok {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_time_window", "invalid_request_error", "from must be an RFC3339 date-time or epoch milliseconds", false, nil)
			return f, false
		}
		f.FromMs = parsed
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		parsed, ok := parseTraceWindowBound(rawTo)
		if !ok {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_time_window", "invalid_request_error", "to must be an RFC3339 date-time or epoch milliseconds", false, nil)
			return f, false
		}
		f.ToMs = parsed
	}
	if f.FromMs > 0 && f.ToMs > 0 && f.FromMs >= f.ToMs {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_time_window", "invalid_request_error", "from must be before to", false, nil)
		return f, false
	}
	switch f.Plane {
	case "", "PROVIDER", "NATIVE", "MCP", "A2A":
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "plane must be one of PROVIDER, NATIVE, MCP, A2A", false, nil)
		return f, false
	}
	if f.StatusRaw != "" {
		if _, err := strconv.Atoi(f.StatusRaw); err != nil {
			switch strings.ToLower(f.StatusRaw) {
			case "error", "failed", "ok", "success":
			default:
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "status filter must be an HTTP status code, ok, or error", false, nil)
				return f, false
			}
		}
	}
	return f, true
}

func parseTraceWindowBound(raw string) (int64, bool) {
	if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if ms < 0 {
			return 0, false
		}
		return ms, true
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.UTC().UnixMilli(), true
	}
	return 0, false
}

// filterHash binds a cursor to org + principal + authorized scope + the
// full facet set (FEAT-048 BR-048-02): replaying a cursor under another
// project or principal fails verification with 400 invalid_cursor.
func (f traceListFilters) filterHash(principalID, orgID, scopeHash string) string {
	return sha256HexString(strings.Join([]string{
		"traces", principalID, orgID, scopeHash,
		f.EnvID, f.ProjectID, f.StatusRaw, f.Model, f.ErrorCode, f.Plane,
		strconv.FormatInt(f.FromMs, 10), strconv.FormatInt(f.ToMs, 10),
	}, "|"))
}

func traceScopeHash(orgWide bool, projIDs []string) string {
	if orgWide {
		return "org-wide"
	}
	sorted := append([]string(nil), projIDs...)
	sort.Strings(sorted)
	return "projects:" + strings.Join(sorted, ",")
}

// authorizeTraceFilters resolves actor project scope for list/export
// surfaces. projIDs is the explicit SQL project restriction (nil +
// orgWide means unrestricted within the org).
func (s *Server) authorizeTraceFilters(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, f traceListFilters) (projIDs []string, orgWide bool, ok bool) {
	if f.EnvID != "" {
		projID, found, err := s.lookupEnvironmentProject(r.Context(), orgID, f.EnvID)
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating environment", true, nil)
			return nil, false, false
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment not found", false, nil)
			return nil, false, false
		}
		if !s.authorize(w, r, sc, rbac.ActionTraceReadMeta, rbac.TargetScope{OrgID: orgID, ProjectID: projID}) {
			return nil, false, false
		}
		return []string{projID}, false, true
	}
	if f.ProjectID != "" {
		if !s.authorize(w, r, sc, rbac.ActionTraceReadMeta, rbac.TargetScope{OrgID: orgID, ProjectID: f.ProjectID}) {
			return nil, false, false
		}
		return []string{f.ProjectID}, false, true
	}
	if !s.authorize(w, r, sc, rbac.ActionTraceReadMeta, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return nil, false, false
	}
	if actorHasOrgScopeBinding(sc.Actor, orgID) {
		return nil, true, true
	}
	return actorProjectIDs(sc.Actor, orgID), false, true
}

// buildTraceWhere assembles the server-side facet predicates shared by
// list, facets, and export (partition-pruned by the created_at window).
func buildTraceWhere(f traceListFilters, orgID string, projIDs []string, orgWide bool) ([]string, []any) {
	conds := []string{`t.org_id = ?`}
	args := []any{orgID}
	if f.EnvID != "" {
		conds = append(conds, `t.env_id = ?`)
		args = append(args, f.EnvID)
	}
	switch {
	case len(projIDs) == 1:
		conds = append(conds, `t.project_id = ?`)
		args = append(args, projIDs[0])
	case !orgWide && len(projIDs) > 0:
		conds = append(conds, `t.project_id IN (`+strings.Repeat("?,", len(projIDs)-1)+`?)`)
		for _, pid := range projIDs {
			args = append(args, pid)
		}
	}
	if f.Model != "" {
		conds = append(conds, `t.route_slug = ?`)
		args = append(args, f.Model)
	}
	if f.ErrorCode != "" {
		conds = append(conds, `t.canonical_error_code = ?`)
		args = append(args, f.ErrorCode)
	}
	if f.StatusRaw != "" {
		if code, err := strconv.Atoi(f.StatusRaw); err == nil {
			conds = append(conds, `t.http_status = ?`)
			args = append(args, code)
		} else if strings.EqualFold(f.StatusRaw, "error") || strings.EqualFold(f.StatusRaw, "failed") {
			conds = append(conds, `t.http_status >= 400`)
		} else {
			conds = append(conds, `t.http_status < 400`)
		}
	}
	switch f.Plane {
	case "NATIVE":
		conds = append(conds, `t.entry_point = ?`)
		args = append(args, "native_http")
	case "MCP":
		conds = append(conds, `t.entry_point = ?`)
		args = append(args, "mcp_http")
	case "A2A":
		conds = append(conds, `t.entry_point = ?`)
		args = append(args, "a2a_http")
	case "PROVIDER":
		conds = append(conds, `t.entry_point NOT IN (?, ?, ?)`)
		args = append(args, "native_http", "mcp_http", "a2a_http")
	}
	if f.FromMs > 0 {
		conds = append(conds, `t.created_at_ms >= ?`)
		args = append(args, f.FromMs)
	}
	if f.ToMs > 0 {
		conds = append(conds, `t.created_at_ms < ?`)
		args = append(args, f.ToMs)
	}
	return conds, args
}

type traceExportRowDTO struct {
	traceSummaryDTO
	ProjectID string `json:"project_id"`
}

var traceExportColumns = []string{
	"request_id", "created_at", "project_id", "env_id", "plane", "route_slug",
	"deployment_id", "data_region", "status_code", "error_code", "usage_accuracy",
	"total_cost_micros", "ttft_ms", "duration_ms", "virtual_key_id", "has_debug_payload",
}

// neutralizeCSVCell defangs spreadsheet formula injection: cells whose
// first non-whitespace character is =, +, -, or @ get a leading single
// quote (FEAT-048 AC-048-03). The whitespace set is the full Unicode
// space set (space, tab, LF, VT, FF, CR, NBSP, ...) so spreadsheet
// parsers cannot be reached through padded formula prefixes.
func neutralizeCSVCell(v string) string {
	trimmed := strings.TrimLeftFunc(v, unicode.IsSpace)
	if trimmed == "" {
		return v
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + v
	}
	return v
}

func traceExportCSVRow(row traceExportRowDTO) []string {
	d := row.traceSummaryDTO
	ttft := ""
	if d.TTFTMs != nil {
		ttft = strconv.FormatFloat(*d.TTFTMs, 'f', -1, 64)
	}
	cells := []string{
		d.RequestID,
		d.CreatedAt,
		row.ProjectID,
		d.EnvID,
		d.Plane,
		d.RouteSlug,
		ptrOrEmpty(d.DeploymentID),
		ptrOrEmpty(d.DataRegion),
		strconv.Itoa(d.StatusCode),
		ptrOrEmpty(d.ErrorCode),
		d.UsageAccuracy,
		strconv.FormatInt(d.TotalCostMicros, 10),
		ttft,
		strconv.FormatFloat(d.DurationMs, 'f', -1, 64),
		d.VirtualKeyID,
		strconv.FormatBool(d.HasDebugPayload),
	}
	for i := range cells {
		cells[i] = neutralizeCSVCell(cells[i])
	}
	return cells
}

func ptrOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// handleExportTraces streams pseudonymized trace metadata as CSV or
// JSONL with constant memory (keyset batches), formula-neutralized CSV
// cells, and a traces.metadata.exported audit event recorded before the
// first byte is streamed (fail-closed, FEAT-048 BR-048-03).
func (s *Server) handleExportTraces(w http.ResponseWriter, r *http.Request) {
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
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "jsonl"
	}
	if format != "csv" && format != "jsonl" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "format must be csv or jsonl", false, nil)
		return
	}

	filterHash := f.filterHash(sc.Actor.PrincipalID, orgID, traceScopeHash(orgWide, projIDs))
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed minting audit id", true, nil)
		return
	}
	rawMeta, _ := json.Marshal(map[string]any{
		"format":      format,
		"filter_hash": filterHash,
		"env_id":      f.EnvID,
		"project_id":  f.ProjectID,
	})
	if err := s.audit.Append(r.Context(), port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  s.nowMs(),
		OrgID:        &orgID,
		ActorKind:    "PRINCIPAL",
		ActorID:      sc.Actor.PrincipalID,
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    "traces.metadata.exported",
		TargetType:   "request_trace",
		TargetID:     "export",
		RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
		MetadataJSON: string(rawMeta),
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording immutable trace export audit", true, nil)
		return
	}

	conds, baseArgs := buildTraceWhere(f, orgID, projIDs, orgWide)
	if !orgWide && len(projIDs) == 0 {
		// Actor holds no project bindings in this org: the export is
		// legitimately empty, never org-wide.
		conds, baseArgs = []string{"1 = 0"}, nil
	}
	nowMs := s.nowMs()
	headersSent := false
	var csvWriter *csv.Writer
	enc := json.NewEncoder(w)
	sendHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		if reqID := requestIDFromContext(r.Context()); reqID != "" {
			w.Header().Set("X-Tanpopo-Request-Id", reqID)
		}
		if format == "csv" {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="tanpopo-traces-export.csv"`)
			csvWriter = csv.NewWriter(w)
		} else {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="tanpopo-traces-export.jsonl"`)
		}
	}

	var cursor *cursorPayload
	for {
		batchCtx, cancel := context.WithTimeout(r.Context(), traceQueryTimeout)
		items, lastCreatedMs, lastID, qerr := s.queryTraceExportBatch(batchCtx, orgID, conds, baseArgs, nowMs, cursor)
		deadlineExceeded := traceQueryDeadlineExceeded(batchCtx)
		cancel()
		if qerr != nil {
			if !headersSent {
				if errors.Is(qerr, context.DeadlineExceeded) {
					writeErrorEnvelope(w, r, http.StatusRequestTimeout, "query_timeout", "upstream_error", "trace export query timed out", true, nil)
				} else {
					writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed exporting traces", true, nil)
				}
			}
			return
		}
		if deadlineExceeded {
			if !headersSent {
				writeErrorEnvelope(w, r, http.StatusRequestTimeout, "query_timeout", "upstream_error", "trace export query timed out", true, nil)
			}
			return
		}
		sendHeaders()
		if format == "csv" && csvWriter != nil && cursor == nil {
			_ = csvWriter.Write(traceExportColumns)
		}
		for i := range items {
			if format == "csv" {
				_ = csvWriter.Write(traceExportCSVRow(items[i]))
			} else {
				_ = enc.Encode(items[i])
			}
		}
		if csvWriter != nil {
			csvWriter.Flush()
		}
		if len(items) < traceExportBatchSize {
			return
		}
		cursor = &cursorPayload{CreatedMs: lastCreatedMs, LastID: lastID}
	}
}

func (s *Server) queryTraceExportBatch(ctx context.Context, orgID string, conds []string, baseArgs []any, nowMs int64, cursor *cursorPayload) ([]traceExportRowDTO, int64, string, error) {
	batchConds := append([]string(nil), conds...)
	args := []any{nowMs}
	args = append(args, baseArgs...)
	if cursor != nil {
		batchConds = append(batchConds, `(t.created_at_ms < ? OR (t.created_at_ms = ? AND t.request_id < ?))`)
		args = append(args, cursor.CreatedMs, cursor.CreatedMs, cursor.LastID)
	}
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
		WHERE ` + strings.Join(batchConds, " AND ") + `
		ORDER BY t.created_at_ms DESC, t.request_id DESC
		LIMIT ?`
	args = append(args, traceExportBatchSize)

	var items []traceExportRowDTO
	var lastCreatedMs int64
	var lastID string
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(query), args...)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			dto, createdMs, projID, serr := scanTraceSummaryRowWithProject(rows)
			if serr != nil {
				return serr
			}
			items = append(items, traceExportRowDTO{traceSummaryDTO: dto, ProjectID: projID})
			lastCreatedMs = createdMs
			lastID = dto.RequestID
		}
		if ierr := rows.Err(); ierr != nil {
			return ierr
		}
		return rows.Close()
	})
	return items, lastCreatedMs, lastID, err
}

// canonicalizeTraceStages orders stage DTOs into the canonical 12-stage
// waterfall, filling unrecorded canonical stages as zero-duration
// "skipped" rows and preserving non-canonical extras afterwards
// (FEAT-047 read surface; write-side normalization lives in otel).
func canonicalizeTraceStages(in []traceWaterfallStageDTO) []traceWaterfallStageDTO {
	names := otel.CanonicalStageNames()
	index := make(map[string]int, len(names))
	slots := make([]traceWaterfallStageDTO, len(names))
	for i, name := range names {
		index[name] = i
		slots[i] = traceWaterfallStageDTO{Stage: name, DurationMs: 0, Outcome: otel.StageSkipped}
	}
	var extras []traceWaterfallStageDTO
	for _, st := range in {
		idx, ok := index[st.Stage]
		if !ok {
			extras = append(extras, st)
			continue
		}
		if slots[idx].Outcome == otel.StageSkipped {
			slots[idx] = st
			continue
		}
		slots[idx].DurationMs += st.DurationMs
		if strings.EqualFold(st.Outcome, "error") {
			slots[idx].Outcome = st.Outcome
		}
	}
	return append(slots, extras...)
}

func storedStagesToDTOs(stored []otel.WaterfallStage) []traceWaterfallStageDTO {
	in := make([]traceWaterfallStageDTO, 0, len(stored))
	for _, st := range stored {
		outcome := strings.TrimSpace(st.Status)
		if outcome == "" {
			outcome = "ok"
		}
		stageName := st.Stage
		if canonical, ok := otel.CanonicalWaterfallStage(stageName); ok {
			stageName = canonical
		}
		in = append(in, traceWaterfallStageDTO{
			Stage:      stageName,
			DurationMs: float64(st.DurationUs) / 1000.0,
			Outcome:    outcome,
		})
	}
	return canonicalizeTraceStages(in)
}

// mapStoredTraceStagesJSON decodes persisted waterfall_stages_json into
// canonical DTO stages (duration_us -> duration_ms, status -> outcome).
// A non-nil ttftMs synthesizes the upstream_ttft slot for rows persisted
// before write-side normalization existed.
func mapStoredTraceStagesJSON(raw string, ttftMs *int64) []traceWaterfallStageDTO {
	var stored []otel.WaterfallStage
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &stored)
	}
	out := storedStagesToDTOs(stored)
	if ttftMs != nil && *ttftMs >= 0 {
		for i := range out {
			if out[i].Stage == otel.StageUpstreamTTFT && out[i].Outcome == otel.StageSkipped {
				out[i].DurationMs = float64(*ttftMs)
				out[i].Outcome = "ok"
			}
		}
	}
	return out
}

// --- Live trace tail (FEAT-053) ---

func (s *Server) acquireTraceStreamSlot(principalID string) bool {
	s.traceStreamMu.Lock()
	defer s.traceStreamMu.Unlock()
	if s.traceStreamCounts == nil {
		s.traceStreamCounts = make(map[string]int)
	}
	if s.traceStreamCounts[principalID] >= traceStreamMaxPerPrincipal {
		return false
	}
	s.traceStreamCounts[principalID]++
	return true
}

func (s *Server) releaseTraceStreamSlot(principalID string) {
	s.traceStreamMu.Lock()
	defer s.traceStreamMu.Unlock()
	if s.traceStreamCounts[principalID] <= 1 {
		delete(s.traceStreamCounts, principalID)
		return
	}
	s.traceStreamCounts[principalID]--
}

type traceStreamFrameDTO struct {
	RequestID       string                   `json:"request_id"`
	ProjectID       string                   `json:"project_id"`
	EnvID           string                   `json:"env_id,omitempty"`
	Plane           string                   `json:"plane"`
	RouteSlug       string                   `json:"route_slug"`
	StatusCode      int                      `json:"status_code"`
	ErrorCode       *string                  `json:"error_code"`
	TTFTMs          *float64                 `json:"ttft_ms"`
	DurationMs      float64                  `json:"duration_ms"`
	CreatedAt       string                   `json:"created_at"`
	WaterfallStages []traceWaterfallStageDTO `json:"waterfall_stages,omitempty"`
}

func traceStreamFrameFromFanout(frame *otel.TraceFrame) traceStreamFrameDTO {
	var ttft *float64
	if frame.TTFTMs != nil {
		v := float64(*frame.TTFTMs)
		ttft = &v
	}
	var errCode *string
	if strings.TrimSpace(frame.ErrorCode) != "" {
		code := frame.ErrorCode
		errCode = &code
	}
	return traceStreamFrameDTO{
		RequestID:       frame.RequestID,
		ProjectID:       frame.ProjectID,
		EnvID:           frame.EnvID,
		Plane:           mapTracePlaneOpenAPI(frame.EntryPoint),
		RouteSlug:       frame.RouteSlug,
		StatusCode:      frame.HTTPStatus,
		ErrorCode:       errCode,
		TTFTMs:          ttft,
		DurationMs:      float64(frame.DurationMs),
		CreatedAt:       formatTimeRFC3339Ms(frame.CreatedAtMs),
		WaterfallStages: storedStagesToDTOs(frame.WaterfallStages),
	}
}

func writeSSEvent(w http.ResponseWriter, flusher http.Flusher, event string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	flusher.Flush()
}

// resolveTraceStreamActor quietly re-resolves the stream credential
// (bearer verifier or admin session) without writing an error response.
// It runs on a coarse ticker, never per frame, so credential revocation
// and scope/role downgrades sever the stream in under 5s while frame
// delivery stays at zero SQL selects. Nil means sever.
func (s *Server) resolveTraceStreamActor(ctx context.Context, r *http.Request, principalID string) *rbac.Actor {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		if s.tokenVerifier == nil {
			return nil
		}
		actor, _, err := s.tokenVerifier(auth.WithClientIP(ctx, s.extractClientIP(r)), strings.TrimSpace(authz[7:]))
		if err != nil || actor == nil || actor.PrincipalID != principalID {
			return nil
		}
		return actor
	}
	if s.auth == nil {
		return nil
	}
	actor, _, err := s.auth.AuthenticateAdminHTTPRequest(r)
	if err != nil || actor == nil || actor.PrincipalID != principalID {
		return nil
	}
	return actor
}

// handleStreamTraces serves the authenticated metadata-only live trace
// tail (FEAT-053) as Server-Sent Events. Frames come from the trace
// fanout with zero per-frame SQL selects; authorization is resolved once
// at connect and revalidated on a coarse ticker so PAT revoke or SCIM
// offboarding severs the stream in under 5s. Backpressure surfaces as
// coalesced count events; Valkey loss (or a local-only fanout) surfaces
// as a degraded_local_node_only event.
func (s *Server) handleStreamTraces(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectParam := strings.TrimSpace(r.URL.Query().Get("project_id"))
	modelFilter := strings.TrimSpace(r.URL.Query().Get("model"))
	if modelFilter == "" {
		modelFilter = strings.TrimSpace(r.URL.Query().Get("route"))
	}
	errorsOnly := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("errors_only"))) {
	case "1", "true", "yes":
		errorsOnly = true
	}

	orgWide := actorHasOrgScopeBinding(sc.Actor, orgID)
	boundProjects := actorProjectIDs(sc.Actor, orgID)
	projectSet := make(map[string]bool, len(boundProjects))
	for _, pid := range boundProjects {
		projectSet[pid] = true
	}
	if projectParam != "" && !orgWide && !projectSet[projectParam] {
		writeErrorEnvelope(w, r, http.StatusForbidden, "scope_forbidden", "permission_error", "actor is not bound to the requested project scope", false, nil)
		return
	}
	if projectParam != "" {
		if !s.authorize(w, r, sc, rbac.ActionTraceReadMeta, rbac.TargetScope{OrgID: orgID, ProjectID: projectParam}) {
			return
		}
	} else if !s.authorize(w, r, sc, rbac.ActionTraceReadMeta, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}

	if s.traceFanout == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "trace_stream_unavailable", "upstream_error", "live trace tail is not configured", true, nil)
		return
	}
	if !s.acquireTraceStreamSlot(sc.Actor.PrincipalID) {
		writeErrorEnvelope(w, r, http.StatusTooManyRequests, "stream_limit_exceeded", "rate_limit_error", "too many concurrent trace streams for this principal", true, nil)
		return
	}
	defer s.releaseTraceStreamSlot(sc.Actor.PrincipalID)

	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "streaming unsupported by response writer", true, nil)
		return
	}

	streamCtx, cancelStream := context.WithCancel(r.Context())
	defer cancelStream()
	if s.snapshots != nil {
		handle := s.snapshots.Streams().Register(orgID, projectParam, sc.Actor.PrincipalID, cancelStream)
		defer s.snapshots.Streams().Unregister(sc.Actor.PrincipalID, handle)
	}

	var events <-chan otel.FanoutEvent
	var sub *otel.TraceSubscription
	fanout := s.traceFanout
	localOnly := fanout.LocalOnly()
	if fanout != nil {
		sub = fanout.Subscribe(orgID)
		if sub != nil {
			defer sub.Close()
			events = sub.Events
		}
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	if reqID := requestIDFromContext(r.Context()); reqID != "" {
		w.Header().Set("X-Tanpopo-Request-Id", reqID)
	}
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	degradedSent := false
	sendDegraded := func() {
		if degradedSent {
			return
		}
		degradedSent = true
		writeSSEvent(w, flusher, "degraded", map[string]any{"mode": "degraded_local_node_only"})
	}
	if localOnly {
		sendDegraded()
	}

	heartbeat := time.NewTicker(traceStreamHeartbeatInterval)
	defer heartbeat.Stop()
	revalidate := time.NewTicker(traceStreamRevalidateInterval)
	defer revalidate.Stop()

	connectTarget := rbac.TargetScope{OrgID: orgID, IsCollectionList: projectParam == ""}
	if projectParam != "" {
		connectTarget.ProjectID = projectParam
	}

	var errorTimesMs []int64
	spikeActive := false
	for {
		select {
		case <-streamCtx.Done():
			return
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		case <-revalidate.C:
			fresh := s.resolveTraceStreamActor(streamCtx, r, sc.Actor.PrincipalID)
			if fresh == nil {
				cancelStream()
				return
			}
			// Scope/role revocation severs even when the credential
			// itself still resolves: the fresh actor must still be
			// authorized for the connect-time target (BR-053-03, SA Medium).
			if err := rbac.Authorize(fresh, rbac.ActionTraceReadMeta, connectTarget); err != nil {
				cancelStream()
				return
			}
			orgWide = actorHasOrgScopeBinding(fresh, orgID)
			boundProjects = actorProjectIDs(fresh, orgID)
			projectSet = make(map[string]bool, len(boundProjects))
			for _, pid := range boundProjects {
				projectSet[pid] = true
			}
			if projectParam != "" && !orgWide && !projectSet[projectParam] {
				cancelStream()
				return
			}
		case ev, open := <-events:
			if !open {
				// Relay subscription ended (e.g. Valkey loss): surface
				// the degraded posture once and keep the stream alive
				// on heartbeats until the client or revalidation ends it.
				sendDegraded()
				events = nil
				continue
			}
			if ev.Degraded {
				sendDegraded()
				continue
			}
			if ev.Frame == nil {
				continue
			}
			frame := ev.Frame
			if !orgWide && !projectSet[frame.ProjectID] {
				continue
			}
			if projectParam != "" && frame.ProjectID != projectParam {
				continue
			}
			if modelFilter != "" && frame.RouteSlug != modelFilter {
				continue
			}
			if errorsOnly && frame.HTTPStatus < 400 {
				continue
			}
			writeSSEvent(w, flusher, "trace", traceStreamFrameFromFanout(frame))
			if sub != nil {
				if dropped := sub.Dropped(); dropped > 0 {
					writeSSEvent(w, flusher, "coalesced", map[string]any{
						"mode":           "coalesced",
						"dropped":        dropped,
						"window_seconds": traceSpikeWindowSeconds,
					})
				}
			}
			nowMs := s.nowMs()
			cutoff := nowMs - traceSpikeWindowSeconds*1000
			kept := errorTimesMs[:0]
			for _, at := range errorTimesMs {
				if at > cutoff {
					kept = append(kept, at)
				}
			}
			errorTimesMs = kept
			if frame.HTTPStatus >= 400 {
				errorTimesMs = append(errorTimesMs, nowMs)
				if len(errorTimesMs) >= traceSpikeErrorThreshold && !spikeActive {
					spikeActive = true
					writeSSEvent(w, flusher, "spike", map[string]any{
						"errors_last_minute": len(errorTimesMs),
						"window_seconds":     traceSpikeWindowSeconds,
						"threshold":          traceSpikeErrorThreshold,
					})
				}
			}
			if len(errorTimesMs) == 0 {
				spikeActive = false
			}
		}
	}
}
