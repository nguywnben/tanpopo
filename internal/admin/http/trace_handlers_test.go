// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	otel "github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// TP-IMP-0075 (FEAT-047/048/053) handler coverage. Helpers mirror the
// part2 harness bootstrap so this file stays a test sibling of the owned
// trace_handlers.go.

func tp0075Bootstrap(t *testing.T, h *adminTestHarness, orgSlug, projSlug string) (bootstrapCompleteResponse, *http.Cookie) {
	t.Helper()
	tok := h.readBootstrapToken(t)
	rec := h.doPublic(t, http.MethodPost, "/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                tok,
		"owner_email":                    "owner@example.test",
		"owner_password":                 "StrongPassPart2#2026!",
		"org_name":                       orgSlug,
		"project_name":                   projSlug,
		"master_kek_backup_acknowledged": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap/complete failed status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp bootstrapCompleteResponse
	mustDecodeJSON(t, rec.Body.Bytes(), &resp)
	cookie := findCookie(t, rec.Result().Cookies(), "__Host-tanpopo_session")
	return resp, cookie
}

func tp0075CreateProject(t *testing.T, h *adminTestHarness, cookie *http.Cookie, csrf, slug string) string {
	t.Helper()
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/projects", cookie, csrf, "", map[string]any{
		"slug": slug,
		"name": "TP0075 Proj " + slug,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /projects failed status=%d body=%s", rec.Code, rec.Body.String())
	}
	var proj struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &proj)
	if proj.ID == "" {
		t.Fatalf("created project missing id: %s", rec.Body.String())
	}
	return proj.ID
}

func tp0075InsertTrace(t *testing.T, h *adminTestHarness, orgID, projectID, envID, reqID string, createdMs int64, status int, routeSlug, errCode, stagesJSON string, ttftMs *int64) {
	t.Helper()
	ctx := context.Background()
	var ttftAny any
	if ttftMs != nil {
		ttftAny = *ttftMs
	}
	var errAny any
	if errCode != "" {
		errAny = errCode
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO request_traces_meta (
			request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, entry_point, route_slug,
			http_status, canonical_error_code, proxy_overhead_us, ttft_ms, total_duration_ms, waterfall_stages_json
		) VALUES (?, ?, ?, ?, ?, ?, 'unified_http', ?, ?, ?, 120, ?, 45, ?)`,
		reqID, createdMs, createdMs-45, orgID, projectID, envID, routeSlug, status, errAny, ttftAny, stagesJSON,
	); err != nil {
		t.Fatalf("insert trace %s: %v", reqID, err)
	}
}

type tp0075TraceList struct {
	Data []struct {
		RequestID     string `json:"request_id"`
		StatusCode    int    `json:"status_code"`
		UsageAccuracy string `json:"usage_accuracy"`
		CostState     string `json:"cost_state"`
		RouteSlug     string `json:"route_slug"`
		Waterfall     []struct {
			Stage      string  `json:"stage"`
			DurationMs float64 `json:"duration_ms"`
			Outcome    string  `json:"outcome"`
		} `json:"waterfall_stages"`
	} `json:"data"`
	NextCursor *string `json:"next_cursor"`
	HasMore    bool    `json:"has_more"`
	Facets     struct {
		StatusCounts    map[string]int64 `json:"status_counts"`
		ErrorCodeCounts map[string]int64 `json:"error_code_counts"`
		PlaneCounts     map[string]int64 `json:"plane_counts"`
	} `json:"facets"`
}

// FEAT-048 / AC-048-01 (scaled): 42 upstream-502 rows are returned
// accurately behind a filler population, with server-side facets.
func TestTP0075TraceListFacetedSearchAndFacets(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-a", "tp0075-proj-a")
	ctx := context.Background()
	base := h.fk.Now().UTC().UnixMilli()

	tx, err := h.st.RawDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO request_traces_meta (
			request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, entry_point, route_slug,
			http_status, canonical_error_code, proxy_overhead_us, ttft_ms, total_duration_ms, waterfall_stages_json
		) VALUES (?, ?, ?, ?, ?, ?, 'unified_http', 'gpt-filler', ?, NULL, 120, NULL, 45, '[]')`)
	if err != nil {
		t.Fatalf("prepare insert: %v", err)
	}
	for i := 0; i < 2500; i++ {
		created := base - int64(2500-i)*1000
		if _, err := stmt.ExecContext(ctx, fmt.Sprintf("trc_0075fill_%04d", i), created, created-45, boot.OrgID, boot.ProjectID, boot.EnvID, 200); err != nil {
			t.Fatalf("insert filler %d: %v", i, err)
		}
	}
	if err := stmt.Close(); err != nil {
		t.Fatalf("close stmt: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit filler: %v", err)
	}
	for i := 0; i < 42; i++ {
		tp0075InsertTrace(t, h, boot.OrgID, boot.ProjectID, boot.EnvID,
			fmt.Sprintf("trc_0075err502_%02d", i), base+int64(i)*1000, 502, "gpt-broken", "upstream_unavailable", "[]", nil)
	}

	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces?status=502&limit=100", cookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET traces status=502 code=%d body=%s", rec.Code, rec.Body.String())
	}
	var list tp0075TraceList
	mustDecodeJSON(t, rec.Body.Bytes(), &list)
	if len(list.Data) != 42 {
		t.Fatalf("expected exactly 42 rows with status 502, got %d", len(list.Data))
	}
	for _, row := range list.Data {
		if row.StatusCode != 502 {
			t.Fatalf("non-502 row in filtered page: %+v", row)
		}
	}
	if list.Facets.StatusCounts["502"] != 42 {
		t.Fatalf("expected facet status 502=42, got %v", list.Facets.StatusCounts)
	}
	if got := list.Facets.PlaneCounts["PROVIDER"]; got != 42 {
		t.Fatalf("expected plane facet PROVIDER=42 (facets cover the filtered set), got %d (%v)", got, list.Facets.PlaneCounts)
	}
	if list.Facets.ErrorCodeCounts["upstream_unavailable"] != 42 {
		t.Fatalf("expected error_code facet 42, got %v", list.Facets.ErrorCodeCounts)
	}

	// Time-window facet: only filler rows exist before base-1000s.
	recWin := h.doAuthedCookie(t, http.MethodGet, fmt.Sprintf("/admin/v1/traces?from=%d&to=%d&limit=1", base-3000*1000, base-2000*1000), cookie, "", "", nil)
	if recWin.Code != http.StatusOK {
		t.Fatalf("window query code=%d body=%s", recWin.Code, recWin.Body.String())
	}
	var winList tp0075TraceList
	mustDecodeJSON(t, recWin.Body.Bytes(), &winList)
	if winList.Facets.StatusCounts["200"] != 500 {
		t.Fatalf("expected window facet 200=500, got %v", winList.Facets.StatusCounts)
	}

	// Reversed window fails closed 422 invalid_time_window.
	recBad := h.doAuthedCookie(t, http.MethodGet, fmt.Sprintf("/admin/v1/traces?from=%d&to=%d", base, base-1000), cookie, "", "", nil)
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reversed window code=%d body=%s", recBad.Code, recBad.Body.String())
	}
	var env CanonicalErrorEnvelope
	mustDecodeJSON(t, recBad.Body.Bytes(), &env)
	if env.Error.Code != "invalid_time_window" {
		t.Fatalf("expected invalid_time_window code, got %s", env.Error.Code)
	}
}

// FEAT-048 / AC-048-02: a cursor minted under proj_a replayed against
// proj_b fails closed 400 invalid_cursor with zero rows.
func TestTP0075TraceCursorReplayInvalidCursor(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-cur", "tp0075-proj-cur-a")
	projB := tp0075CreateProject(t, h, cookie, boot.CSRFToken, "tp0075-proj-cur-b")
	base := h.fk.Now().UTC().UnixMilli()
	for i := 0; i < 3; i++ {
		tp0075InsertTrace(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, fmt.Sprintf("trc_0075cur_a%d", i), base+int64(i)*1000, 200, "gpt-a", "", "[]", nil)
		tp0075InsertTrace(t, h, boot.OrgID, projB, boot.EnvID, fmt.Sprintf("trc_0075cur_b%d", i), base+int64(i)*1000, 200, "gpt-b", "", "[]", nil)
	}

	page1 := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces?project_id="+boot.ProjectID+"&limit=2", cookie, "", "", nil)
	if page1.Code != http.StatusOK {
		t.Fatalf("page1 code=%d body=%s", page1.Code, page1.Body.String())
	}
	var list1 tp0075TraceList
	mustDecodeJSON(t, page1.Body.Bytes(), &list1)
	if list1.NextCursor == nil {
		t.Fatalf("expected next_cursor on page1: %s", page1.Body.String())
	}

	replay := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces?project_id="+projB+"&limit=2&cursor="+*list1.NextCursor, cookie, "", "", nil)
	if replay.Code != http.StatusBadRequest {
		t.Fatalf("cross-project cursor replay code=%d body=%s", replay.Code, replay.Body.String())
	}
	var env CanonicalErrorEnvelope
	mustDecodeJSON(t, replay.Body.Bytes(), &env)
	if env.Error.Code != "invalid_cursor" {
		t.Fatalf("expected invalid_cursor, got %s", env.Error.Code)
	}

	// Same-scope replay still works.
	page2 := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces?project_id="+boot.ProjectID+"&limit=2&cursor="+*list1.NextCursor, cookie, "", "", nil)
	if page2.Code != http.StatusOK {
		t.Fatalf("same-scope page2 code=%d body=%s", page2.Code, page2.Body.String())
	}
	var list2 tp0075TraceList
	mustDecodeJSON(t, page2.Body.Bytes(), &list2)
	if len(list2.Data) != 1 {
		t.Fatalf("expected final page with 1 row, got %d", len(list2.Data))
	}
}

// FEAT-048 / AC-048-03: CSV formula cells are neutralized, JSONL export
// carries metadata only, and the export writes a
// traces.metadata.exported audit event.
func TestTP0075TraceExportCSVFormulaAndAudit(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-exp", "tp0075-proj-exp")
	base := h.fk.Now().UTC().UnixMilli()
	tp0075InsertTrace(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, "trc_0075exp_formula", base, 502, "=CMD|calc", "upstream_unavailable", "[]", nil)
	tp0075InsertTrace(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, "trc_0075exp_ok", base+1000, 200, "gpt-ok", "", "[]", nil)

	recCSV := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces/export?format=csv&status=error", cookie, "", "", nil)
	if recCSV.Code != http.StatusOK {
		t.Fatalf("csv export code=%d body=%s", recCSV.Code, recCSV.Body.String())
	}
	body := recCSV.Body.String()
	if !strings.Contains(body, "'=CMD|calc") {
		t.Fatalf("formula cell not neutralized:\n%s", body)
	}
	if strings.Contains(body, "\n=CMD|calc") {
		t.Fatalf("raw formula cell leaked:\n%s", body)
	}
	if !strings.Contains(body, "trc_0075exp_formula") || strings.Contains(body, "trc_0075exp_ok") {
		t.Fatalf("csv export row selection wrong:\n%s", body)
	}
	if ct := recCSV.Result().Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("expected text/csv content type, got %q", ct)
	}

	recJSONL := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces/export?format=jsonl", cookie, "", "", nil)
	if recJSONL.Code != http.StatusOK {
		t.Fatalf("jsonl export code=%d body=%s", recJSONL.Code, recJSONL.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(recJSONL.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 jsonl rows, got %d:\n%s", len(lines), recJSONL.Body.String())
	}
	for _, line := range lines {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("jsonl line not JSON: %v (%s)", err, line)
		}
		if _, hasPayload := row["prompt"]; hasPayload {
			t.Fatalf("export row carries payload keys: %s", line)
		}
	}

	var auditCount int
	if err := h.st.RawDB().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM audit_events WHERE event_type = 'traces.metadata.exported' AND org_id = ?`, boot.OrgID).Scan(&auditCount); err != nil {
		t.Fatalf("count export audit: %v", err)
	}
	if auditCount != 2 {
		t.Fatalf("expected 2 traces.metadata.exported audit rows, got %d", auditCount)
	}

	recBad := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces/export?format=xml", cookie, "", "", nil)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid format code=%d body=%s", recBad.Code, recBad.Body.String())
	}
}

// Ruling item 2 regression: stored-format stage JSON (duration_us/status)
// surfaces as non-zero duration_ms/outcome DTO stages in canonical
// order; cross-tenant GET is a non-disclosing 404 (AC-047-03).
func TestTP0075TraceWaterfallStoredStagesAndCrossTenant404(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-wf", "tp0075-proj-wf")
	base := h.fk.Now().UTC().UnixMilli()
	ttft := int64(9)
	stored := `[{"stage":"auth","offset_us":0,"duration_us":1500,"status":"ok","detail":"authn"},{"stage":"upstream_stream","offset_us":2000,"duration_us":8000,"status":"error","detail":"boom"}]`
	tp0075InsertTrace(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, "trc_0075wf_1", base, 502, "gpt-wf", "upstream_unavailable", stored, &ttft)

	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces/trc_0075wf_1", cookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET trace code=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		RequestID string `json:"request_id"`
		CostState string `json:"cost_state"`
		Stages    []struct {
			Stage      string  `json:"stage"`
			DurationMs float64 `json:"duration_ms"`
			Outcome    string  `json:"outcome"`
		} `json:"waterfall_stages"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &detail)
	if len(detail.Stages) != 12 {
		t.Fatalf("expected canonical 12 stages, got %d: %+v", len(detail.Stages), detail.Stages)
	}
	if detail.Stages[0].Stage != "auth" || detail.Stages[0].DurationMs != 1.5 || detail.Stages[0].Outcome != "ok" {
		t.Fatalf("stored auth stage mis-mapped: %+v", detail.Stages[0])
	}
	ttftStage := detail.Stages[7]
	if ttftStage.Stage != "upstream_ttft" || ttftStage.DurationMs != 9 || ttftStage.Outcome != "ok" {
		t.Fatalf("ttft stage mis-mapped: %+v", ttftStage)
	}
	streamStage := detail.Stages[8]
	if streamStage.Stage != "upstream_stream" || streamStage.DurationMs != 8 || streamStage.Outcome != "error" {
		t.Fatalf("stream stage mis-mapped: %+v", streamStage)
	}
	if detail.Stages[1].Outcome != otel.StageSkipped {
		t.Fatalf("unrecorded stage must be skipped, got %+v", detail.Stages[1])
	}
	if detail.CostState == "" {
		t.Fatalf("cost_state must be populated")
	}

	// Cross-tenant: an actor bound to another org gets a uniform 404.
	otherOrg := "org_beta_0075"
	h.registerBearerToken("tok_0075_beta", &rbac.Actor{
		PrincipalID:     "prc_0075_beta",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings: []rbac.RoleBinding{
			{OrgID: &otherOrg, ScopeType: rbac.ScopeOrg, ScopeID: otherOrg, RoleName: rbac.RoleTeamAdmin},
		},
	})
	recCross := h.doBearer(t, http.MethodGet, "/admin/v1/traces/trc_0075wf_1", "tok_0075_beta", "", nil)
	if recCross.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET code=%d body=%s (want non-disclosing 404)", recCross.Code, recCross.Body.String())
	}
}

func tp0075StreamActor(orgID, projectID string) *rbac.Actor {
	return &rbac.Actor{
		PrincipalID:     "prc_0075_stream",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings: []rbac.RoleBinding{
			{OrgID: &orgID, ScopeType: rbac.ScopeProject, ScopeID: projectID, RoleName: rbac.RoleTeamAdmin},
		},
	}
}

// FEAT-053 / AC-053-01+02+03: project-scoped errors-only tail receives
// only its project's error frames, a cross-project request is 403
// scope_forbidden, and credential revocation severs the stream.
func TestTP0075TraceStreamScopedErrorsOnlyAndRevokeSever(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-str", "tp0075-proj-str-a")
	projB := tp0075CreateProject(t, h, cookie, boot.CSRFToken, "tp0075-proj-str-b")
	fanout := otel.NewLocalTraceFanout()
	h.srv.traceFanout = fanout
	h.registerBearerToken("tok_0075_stream", tp0075StreamActor(boot.OrgID, boot.ProjectID))

	// AC-053-03: TEAM_ADMIN bound to proj_a requesting proj_b -> 403.
	recScope := h.doBearer(t, http.MethodGet, "/admin/v1/traces/stream?project_id="+projB, "tok_0075_stream", "", nil)
	if recScope.Code != http.StatusForbidden {
		t.Fatalf("cross-project stream code=%d body=%s", recScope.Code, recScope.Body.String())
	}
	var scopeEnv CanonicalErrorEnvelope
	mustDecodeJSON(t, recScope.Body.Bytes(), &scopeEnv)
	if scopeEnv.Error.Code != "scope_forbidden" {
		t.Fatalf("expected scope_forbidden, got %s", scopeEnv.Error.Code)
	}

	ts := httptest.NewServer(h.srv)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/admin/v1/traces/stream?errors_only=true", nil)
	if err != nil {
		t.Fatalf("build stream request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok_0075_stream")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected SSE content type, got %q", ct)
	}

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 4096), 1024*1024)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	expectLine := func(want string, timeout time.Duration) string {
		t.Helper()
		deadline := time.After(timeout)
		for {
			select {
			case line, open := <-lines:
				if !open {
					t.Fatalf("stream closed while waiting for %q", want)
				}
				if strings.Contains(line, want) {
					return line
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %q", want)
			}
		}
	}
	// Local fanout surfaces the degraded posture first.
	expectLine("degraded_local_node_only", 3*time.Second)

	nowMs := h.fk.Now().UTC().UnixMilli()
	publish := func(projectID, reqID string, status int) {
		fanout.PublishTrace(context.Background(), otel.TraceFrame{
			OrgID: boot.OrgID, ProjectID: projectID, RequestID: reqID,
			EntryPoint: "unified_http", RouteSlug: "gpt-live", HTTPStatus: status,
			DurationMs: 12, CreatedAtMs: nowMs,
		})
	}
	publish(boot.ProjectID, "trc_0075live_ok", 200)  // filtered: errors_only
	publish(projB, "trc_0075live_otherproj", 502)    // filtered: project scope
	publish(boot.ProjectID, "trc_0075live_err", 502) // delivered
	got := expectLine("trc_0075live_err", 3*time.Second)
	if !strings.Contains(got, `"status_code":502`) {
		t.Fatalf("expected delivered error frame, got %s", got)
	}

	// Revoke the credential: revalidation severs the stream < 5s.
	h.bearerMu.Lock()
	delete(h.bearerTokens, "tok_0075_stream")
	h.bearerMu.Unlock()
	deadline := time.Now().Add(6 * time.Second)
	closed := false
	for time.Now().Before(deadline) {
		select {
		case _, open := <-lines:
			if !open {
				closed = true
			}
		case <-time.After(500 * time.Millisecond):
		}
		if closed {
			break
		}
	}
	if !closed {
		t.Fatalf("stream survived credential revocation beyond the sever bound")
	}
}

// FEAT-053: nil fanout fails closed 503; the per-principal stream cap
// returns 429 stream_limit_exceeded.
func TestTP0075TraceStreamLimitAndUnconfigured(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, _ := tp0075Bootstrap(t, h, "tp0075-org-lim", "tp0075-proj-lim")
	h.registerBearerToken("tok_0075_lim", tp0075StreamActor(boot.OrgID, boot.ProjectID))

	rec503 := h.doBearer(t, http.MethodGet, "/admin/v1/traces/stream", "tok_0075_lim", "", nil)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured fanout code=%d body=%s (want fail-closed 503)", rec503.Code, rec503.Body.String())
	}

	h.srv.traceFanout = otel.NewLocalTraceFanout()
	principal := "prc_0075_stream"
	for i := 0; i < traceStreamMaxPerPrincipal; i++ {
		if !h.srv.acquireTraceStreamSlot(principal) {
			t.Fatalf("acquire slot %d unexpectedly refused", i)
		}
	}
	rec429 := h.doBearer(t, http.MethodGet, "/admin/v1/traces/stream", "tok_0075_lim", "", nil)
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("stream cap code=%d body=%s (want 429)", rec429.Code, rec429.Body.String())
	}
	var env CanonicalErrorEnvelope
	mustDecodeJSON(t, rec429.Body.Bytes(), &env)
	if env.Error.Code != "stream_limit_exceeded" {
		t.Fatalf("expected stream_limit_exceeded, got %s", env.Error.Code)
	}
	for i := 0; i < traceStreamMaxPerPrincipal; i++ {
		h.srv.releaseTraceStreamSlot(principal)
	}
}

// tp0075SlowTraceConn blocks queries against request_traces_meta until
// the caller's context ends, forcing deterministic deadline propagation
// through the driver. A near-zero budget against a trivial empty-table
// query instead races the context timer (and any wall-clock check) on
// loaded runners — observed failing on windows-2022 CI for two heads —
// while a blocked query can only be released by the deadline itself.
type tp0075SlowTraceConn struct{ driver.Conn }

func (c tp0075SlowTraceConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "request_traces_meta") {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	qc, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, fmt.Errorf("tp0075 slow driver: inner conn lacks QueryerContext")
	}
	return qc.QueryContext(ctx, query, args)
}

type tp0075SlowTraceDriver struct{ base driver.Driver }

func (d tp0075SlowTraceDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return tp0075SlowTraceConn{Conn: conn}, nil
}

var tp0075SlowDriverOnce sync.Once

// FEAT-048 BR-048-04: an exceeded query deadline surfaces 408
// query_timeout (forced via the package timeout knob and a slow-driver
// pool that holds the traces query open until the deadline fires).
func TestTP0075TraceListQueryTimeout408(t *testing.T) {
	h := newAdminTestHarness(t)
	_, cookie := tp0075Bootstrap(t, h, "tp0075-org-to", "tp0075-proj-to")

	// Open a second pool over the same database file through the slow
	// driver (production pragmas mirrored from sqlite.buildWALDSN) and
	// swap it in for the duration of the request.
	ctx := context.Background()
	rows, err := h.st.RawDB().QueryContext(ctx, "PRAGMA database_list")
	if err != nil {
		t.Fatalf("database_list: %v", err)
	}
	var dbFile string
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			t.Fatalf("scan database_list: %v", err)
		}
		if name == "main" {
			dbFile = file
		}
	}
	_ = rows.Close()
	if dbFile == "" {
		t.Fatalf("main database file not found in database_list")
	}
	slashPath := filepath.ToSlash(dbFile)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := url.URL{Scheme: "file", Path: slashPath}
	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "secure_delete(1)")
	q.Set("_txlock", "immediate")
	tp0075SlowDriverOnce.Do(func() {
		sql.Register("sqlite-tp0075slow", tp0075SlowTraceDriver{base: h.srv.db.Driver()})
	})
	slowDB, err := sql.Open("sqlite-tp0075slow", u.String())
	if err != nil {
		t.Fatalf("open slow pool: %v", err)
	}
	prevDB := h.srv.db
	h.srv.db = slowDB
	defer func() {
		h.srv.db = prevDB
		_ = slowDB.Close()
	}()

	prev := traceQueryTimeout
	traceQueryTimeout = 200 * time.Millisecond
	defer func() { traceQueryTimeout = prev }()
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces", cookie, "", "", nil)
	if rec.Code != http.StatusRequestTimeout {
		t.Fatalf("expected 408 query_timeout, got %d body=%s", rec.Code, rec.Body.String())
	}
	var env CanonicalErrorEnvelope
	mustDecodeJSON(t, rec.Body.Bytes(), &env)
	if env.Error.Code != "query_timeout" {
		t.Fatalf("expected query_timeout, got %s", env.Error.Code)
	}
}

// SA Medium (BR-053-03): scope/role revocation mid-stream severs or
// re-scopes the tail. Binding swap proj_a -> proj_b stops proj_a frames
// (fresh scope intersects the filter); emptying bindings severs.
func TestTP0075TraceStreamScopeRevocationSevers(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-sev", "tp0075-proj-sev-a")
	projB := tp0075CreateProject(t, h, cookie, boot.CSRFToken, "tp0075-proj-sev-b")
	fanout := otel.NewLocalTraceFanout()
	h.srv.traceFanout = fanout
	h.registerBearerToken("tok_0075_sev", tp0075StreamActor(boot.OrgID, boot.ProjectID))

	ts := httptest.NewServer(h.srv)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/admin/v1/traces/stream?errors_only=true", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok_0075_sev")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d", resp.StatusCode)
	}
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 4096), 1024*1024)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	nowMs := h.fk.Now().UTC().UnixMilli()
	publish := func(projectID, reqID string) {
		fanout.PublishTrace(context.Background(), otel.TraceFrame{
			OrgID: boot.OrgID, ProjectID: projectID, RequestID: reqID,
			EntryPoint: "unified_http", RouteSlug: "gpt-live", HTTPStatus: 502,
			DurationMs: 9, CreatedAtMs: nowMs,
		})
	}
	expectContains := func(want string, timeout time.Duration) {
		t.Helper()
		deadline := time.After(timeout)
		for {
			select {
			case line, open := <-lines:
				if !open {
					t.Fatalf("stream closed while waiting for %q", want)
				}
				if strings.Contains(line, want) {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %q", want)
			}
		}
	}
	expectContains("degraded_local_node_only", 3*time.Second)
	publish(boot.ProjectID, "trc_0075sev_before")
	expectContains("trc_0075sev_before", 3*time.Second)

	// Swap binding proj_a -> proj_b: after the next revalidation tick,
	// proj_a frames must stop and proj_b frames must flow.
	h.registerBearerToken("tok_0075_sev", tp0075StreamActor(boot.OrgID, projB))
	time.Sleep(2600 * time.Millisecond)
	publish(boot.ProjectID, "trc_0075sev_staleproj")
	publish(projB, "trc_0075sev_newproj")
	// Collect for a bounded window; newproj must arrive, staleproj must not.
	deadline := time.Now().Add(4 * time.Second)
	sawNew := false
	for time.Now().Before(deadline) {
		select {
		case line, open := <-lines:
			if !open {
				t.Fatalf("stream closed unexpectedly during scope swap window")
			}
			if strings.Contains(line, "trc_0075sev_staleproj") {
				t.Fatalf("stale-project frame delivered after binding revocation: %s", line)
			}
			if strings.Contains(line, "trc_0075sev_newproj") {
				sawNew = true
			}
		case <-time.After(200 * time.Millisecond):
		}
		if sawNew {
			break
		}
	}
	if !sawNew {
		t.Fatalf("proj_b frame not delivered after binding swap (fresh scope not applied)")
	}

	// Empty bindings: collection authorize fails on next tick -> sever.
	h.registerBearerToken("tok_0075_sev", &rbac.Actor{
		PrincipalID:     "prc_0075_stream",
		CredentialPlane: rbac.CredentialPlaneAdminService,
	})
	closedDeadline := time.Now().Add(6 * time.Second)
	closed := false
	for time.Now().Before(closedDeadline) {
		select {
		case _, open := <-lines:
			if !open {
				closed = true
			}
		case <-time.After(300 * time.Millisecond):
		}
		if closed {
			break
		}
	}
	if !closed {
		t.Fatalf("stream survived binding removal beyond the sever bound")
	}
}

// SA Low: CSV formula neutralization covers the full Unicode whitespace
// set before the formula character.
func TestTP0075NeutralizeCSVCellPrefixes(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"=cmd":         "'=cmd",
		"+cmd":         "'+cmd",
		"-cmd":         "'-cmd",
		"@cmd":         "'@cmd",
		" =cmd":        "' =cmd",
		"\t=cmd":       "'\t=cmd",
		"\n=cmd":       "'\n=cmd",
		"\x0b+cmd":     "'\x0b+cmd",
		"\x0c@cmd":     "'\x0c@cmd",
		"\u00a0-cmd":   "'\u00a0-cmd",
		"gpt-4o":       "gpt-4o",
		"":             "",
		"upstream_502": "upstream_502",
	}
	for in, want := range cases {
		if got := neutralizeCSVCell(in); got != want {
			t.Fatalf("neutralizeCSVCell(%q) = %q, want %q", in, got, want)
		}
	}
}

// CR Optional hardening: unknown plane values are rejected 400 instead
// of silently disabling the filter.
func TestTP0075TracePlaneValidation(t *testing.T) {
	h := newAdminTestHarness(t)
	_, cookie := tp0075Bootstrap(t, h, "tp0075-org-plane", "tp0075-proj-plane")
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces?plane=BOGUS", cookie, "", "", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bogus plane code=%d body=%s (want 400)", rec.Code, rec.Body.String())
	}
	recOK := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces?plane=MCP", cookie, "", "", nil)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid plane code=%d body=%s (want 200)", recOK.Code, recOK.Body.String())
	}
}

// CR Optional hardening: legacy stored rows with the coarse "Egress"
// stage fold into canonical upstream_stream on read.
func TestTP0075TraceLegacyEgressStageFolds(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := tp0075Bootstrap(t, h, "tp0075-org-leg", "tp0075-proj-leg")
	base := h.fk.Now().UTC().UnixMilli()
	stored := `[{"stage":"Egress","offset_us":100,"duration_us":4000,"status":"ok"}]`
	tp0075InsertTrace(t, h, boot.OrgID, boot.ProjectID, boot.EnvID, "trc_0075leg_1", base, 200, "gpt-leg", "", stored, nil)
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/traces/trc_0075leg_1", cookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET legacy trace code=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Stages []struct {
			Stage      string  `json:"stage"`
			DurationMs float64 `json:"duration_ms"`
			Outcome    string  `json:"outcome"`
		} `json:"waterfall_stages"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &detail)
	if len(detail.Stages) != 12 {
		t.Fatalf("expected canonical 12 stages (legacy folded, no extra), got %d: %+v", len(detail.Stages), detail.Stages)
	}
	stream := detail.Stages[8]
	if stream.Stage != "upstream_stream" || stream.DurationMs != 4 || stream.Outcome != "ok" {
		t.Fatalf("legacy Egress stage mis-folded: %+v", stream)
	}
}

type tp0075DropRelay struct {
	dropCh chan struct{}
}

func (r *tp0075DropRelay) Publish(_ context.Context, _, _ string) error { return nil }

func (r *tp0075DropRelay) Subscribe(ctx context.Context, _ string, _ func(string)) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.dropCh:
		return fmt.Errorf("relay dropped")
	}
}

// CR Required: relay loss mid-stream surfaces the degraded SSE event.
func TestTP0075TraceStreamRelayLossDegradedEvent(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, _ := tp0075Bootstrap(t, h, "tp0075-org-rloss", "tp0075-proj-rloss")
	relay := &tp0075DropRelay{dropCh: make(chan struct{})}
	fanout := otel.NewValkeyTraceFanout(relay)
	defer fanout.Close()
	h.srv.traceFanout = fanout
	h.registerBearerToken("tok_0075_rloss", tp0075StreamActor(boot.OrgID, boot.ProjectID))

	ts := httptest.NewServer(h.srv)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/admin/v1/traces/stream", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok_0075_rloss")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d", resp.StatusCode)
	}
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 4096), 1024*1024)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	// Let the relay loop attach, then kill it.
	time.Sleep(300 * time.Millisecond)
	close(relay.dropCh)
	deadline := time.After(5 * time.Second)
	found := false
	for !found {
		select {
		case line, open := <-lines:
			if !open {
				t.Fatalf("stream closed before degraded event")
			}
			if strings.Contains(line, "degraded_local_node_only") {
				found = true
			}
		case <-deadline:
			t.Fatalf("no degraded event after relay loss")
		}
	}
}
