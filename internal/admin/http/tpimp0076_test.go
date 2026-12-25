// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// AC-051-01: GET retention + POST run purges expired traces (dry-run first).
func TestTP0076RetentionGetAndRun(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	h.registerBearerToken("tok_diag_owner", &rbac.Actor{
		PrincipalID:     "prc_diag_owner",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeOrg, ScopeID: "org_diag_owner", OrgID: strPtr("org_diag_owner"), RoleName: rbac.RoleOrgOwner}},
	})
	ctx := context.Background()
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "ret-org", DisplayName: "Ret Org"})
	if err != nil {
		t.Fatal(err)
	}
	prj, err := h.st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "ret-prj", DisplayName: "Ret Prj"})
	if err != nil {
		t.Fatal(err)
	}
	aged := time.Now().UTC().Add(-40 * 24 * time.Hour).UnixMilli()
	if _, err := h.srv.db.ExecContext(ctx, `
		INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, entry_point, http_status, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
		VALUES ('trc_ret_aged', ?, ?, ?, ?, 'env_1', 'unified_http', 200, 120, 45, '[]')`,
		aged, aged, org.ID, prj.ID); err != nil {
		t.Fatalf("seed aged trace: %v", err)
	}

	rec := h.doBearer(t, http.MethodGet, "/admin/v1/settings/retention", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"v1"` {
		t.Fatalf("GET retention code=%d etag=%q body=%s", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}

	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/retention/run", "tok_diag_operator", "", map[string]any{"dry_run": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted_traces_meta":1`) {
		t.Fatalf("dry run code=%d body=%s", rec.Code, rec.Body.String())
	}
	var n int
	if err := h.srv.db.QueryRowContext(ctx, `SELECT count(*) FROM request_traces_meta WHERE request_id='trc_ret_aged'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("dry-run must not delete: n=%d err=%v", n, err)
	}

	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/retention/run", "tok_diag_owner", "", map[string]any{"dry_run": false})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org-owner retention run code=%d want 403 body=%s", rec.Code, rec.Body.String())
	}

	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/retention/run", "tok_diag_operator", "", map[string]any{"dry_run": false})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted_traces_meta":1`) {
		t.Fatalf("retention run code=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := h.srv.db.QueryRowContext(ctx, `SELECT count(*) FROM request_traces_meta WHERE request_id='trc_ret_aged'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("aged trace not purged: n=%d err=%v", n, err)
	}
}

// AC-050-01/02 at the API layer: preset CRUD with CIDR guard + blind probe.
func TestTP0076TelemetryExportersCRUDAndProbe(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)

	rec := h.doBearer(t, http.MethodGet, "/admin/v1/settings/telemetry-exporters", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"v1"` {
		t.Fatalf("GET exporters code=%d etag=%q body=%s", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}

	validPreset := map[string]any{"presets": []any{map[string]any{
		"name": "local-http", "protocol": "otlp-http", "endpoint": "http://127.0.0.1:4318",
		"allow_private_ip": true, "allowed_cidrs": []any{"127.0.0.0/8"},
	}}}
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-exporters", "tok_diag_operator", `"v1"`, validPreset)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"v2"` {
		t.Fatalf("PUT exporters code=%d etag=%q body=%s", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}
	rawCfg, err := os.ReadFile(h.srv.configPath)
	if err != nil || !strings.Contains(string(rawCfg), "telemetry_exporters") || !strings.Contains(string(rawCfg), "local-http") {
		t.Fatalf("exporters not persisted: err=%v cfg=%s", err, rawCfg)
	}

	// Stale version conflicts.
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-exporters", "tok_diag_operator", `"v1"`, validPreset)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "optimistic_lock_conflict") {
		t.Fatalf("stale PUT code=%d body=%s", rec.Code, rec.Body.String())
	}
	// IMDS preset is blocked fail-closed even when its CIDR is listed.
	imdsPreset := map[string]any{"presets": []any{map[string]any{
		"name": "imds", "protocol": "otlp-http", "endpoint": "http://169.254.169.254:4318",
		"allow_private_ip": true, "allowed_cidrs": []any{"169.254.0.0/16"},
	}}}
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-exporters", "tok_diag_operator", `"v2"`, imdsPreset)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "ssrf_cidr_disallowed") {
		t.Fatalf("IMDS PUT code=%d body=%s want 422 ssrf_cidr_disallowed", rec.Code, rec.Body.String())
	}
	// Out-of-CIDR private endpoint blocked.
	oorPreset := map[string]any{"presets": []any{map[string]any{
		"name": "oor", "protocol": "otlp-grpc", "endpoint": "https://10.99.0.5:4317",
		"allow_private_ip": true, "allowed_cidrs": []any{"10.42.0.0/16"},
	}}}
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-exporters", "tok_diag_operator", `"v2"`, oorPreset)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "ssrf_cidr_disallowed") {
		t.Fatalf("out-of-CIDR PUT code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Blind probe of a live loopback listener via inline endpoint.
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer probeSrv.Close()
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/settings/telemetry-exporters/test", "tok_diag_operator", "", map[string]any{
		"endpoint": probeSrv.URL, "allow_private_ip": true, "allowed_cidrs": []any{"127.0.0.0/8"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reachable":true`) {
		t.Fatalf("probe live code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Probe by stored preset name (nothing listens on 4318 → reachable false, still HTTP 200).
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/settings/telemetry-exporters/test", "tok_diag_operator", "", map[string]any{
		"preset_name": "local-http",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reachable":false`) {
		t.Fatalf("probe preset code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/settings/telemetry-exporters/test", "tok_diag_operator", "", map[string]any{
		"preset_name": "missing",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("probe missing preset code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = h.doBearer(t, http.MethodDelete, "/admin/v1/settings/telemetry-exporters", "tok_diag_operator", `"v2"`, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"v3"` || !strings.Contains(rec.Body.String(), `"presets":[]`) {
		t.Fatalf("DELETE exporters code=%d etag=%q body=%s", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}
}

// AC-052-03 at the API layer + sampling persistence/version fence.
func TestTP0076TelemetrySamplingGate(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)

	rec := h.doBearer(t, http.MethodGet, "/admin/v1/settings/telemetry-sampling", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"healthy_sample_rate_bps":10000`) {
		t.Fatalf("GET sampling code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-sampling", "tok_diag_operator", `"v1"`, map[string]any{
		"healthy_sample_rate_bps": 500, "eu_ai_act_high_risk_mode": true, "archive_sink_configured": false,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "high_risk_logging_requires_unsampled_sink") {
		t.Fatalf("high-risk PUT code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-sampling", "tok_diag_operator", `"v1"`, map[string]any{
		"healthy_sample_rate_bps": 10001,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_sample_rate_bps") {
		t.Fatalf("bps PUT code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/telemetry-sampling", "tok_diag_operator", `"v1"`, map[string]any{
		"healthy_sample_rate_bps": 500, "eu_ai_act_high_risk_mode": true, "archive_sink_configured": true,
	})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"v2"` {
		t.Fatalf("valid sampling PUT code=%d etag=%q body=%s", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}
}
