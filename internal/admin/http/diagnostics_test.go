// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"gopkg.in/yaml.v3"
)

func registerDiagnosticsOperator(t *testing.T, h *adminTestHarness) {
	t.Helper()
	h.registerBearerToken("tok_diag_operator", &rbac.Actor{
		PrincipalID:     "prc_diag_operator",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	})
}

// TestEmbeddedOpenAPIJSONMatchesYAML pins the embedded bundle to the
// YAML contract: the binary serves openapi-v1.json, so any YAML edit
// without regeneration (or vice versa) fails the build.
func TestEmbeddedOpenAPIJSONMatchesYAML(t *testing.T) {
	rawYAML, err := os.ReadFile("../../../openapi/admin-v1.yaml")
	if err != nil {
		t.Fatalf("read openapi/admin-v1.yaml: %v", err)
	}
	var yamlDoc any
	if err := yaml.Unmarshal(rawYAML, &yamlDoc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}
	var jsonDoc any
	if err := json.Unmarshal(embeddedOpenAPIJSON, &jsonDoc); err != nil {
		t.Fatalf("unmarshal embedded JSON: %v", err)
	}
	wantBytes, err := json.Marshal(yamlDoc)
	if err != nil {
		t.Fatalf("marshal YAML doc: %v", err)
	}
	gotBytes, err := json.Marshal(jsonDoc)
	if err != nil {
		t.Fatalf("marshal embedded doc: %v", err)
	}
	if !bytes.Equal(wantBytes, gotBytes) {
		t.Fatalf("embedded openapi-v1.json drifted from openapi/admin-v1.yaml; regenerate the bundle")
	}
	paths, _ := jsonDoc.(map[string]any)["paths"].(map[string]any)
	for _, requiredPath := range []string{
		"/admin/v1/openapi.json",
		"/admin/v1/diagnostics/smoke-test",
		"/admin/v1/diagnostics/support-bundle",
		"/admin/v1/settings/retention",
		"/admin/v1/ops/cluster-nodes/{nodeId}/maintenance",
		// /admin/v1/playground/dispatch intentionally absent: unlisted
		// internal bridge (CONTRACT-COMPAT forbids the YAML operation).
	} {
		if _, ok := paths[requiredPath]; !ok {
			t.Fatalf("embedded spec missing TP-IMP-0056 path %s", requiredPath)
		}
	}
}

func TestOpenAPIJSONEndpoint(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)

	rec := h.doBearer(t, http.MethodGet, "/admin/v1/openapi.json", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET openapi.json code=%d body=%s", rec.Code, rec.Body.String())
	}
	sum := sha256.Sum256(embeddedOpenAPIJSON)
	wantETag := `"sha256:` + hex.EncodeToString(sum[:]) + `"`
	if got := rec.Header().Get("ETag"); got != wantETag {
		t.Fatalf("ETag=%q want %q", got, wantETag)
	}
	var doc struct {
		OpenAPI string `json:"openapi"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || doc.OpenAPI != "3.1.0" {
		t.Fatalf("embedded spec openapi=%q err=%v", doc.OpenAPI, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/v1/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer tok_diag_operator")
	req.Header.Set("If-None-Match", wantETag)
	condRec := httptest.NewRecorder()
	h.srv.ServeHTTP(condRec, req)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match code=%d want 304 body=%s", condRec.Code, condRec.Body.String())
	}
	unauth := httptest.NewRequest(http.MethodGet, "/admin/v1/openapi.json", nil)
	unauthRec := httptest.NewRecorder()
	h.srv.ServeHTTP(unauthRec, unauth)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated openapi.json code=%d want 401", unauthRec.Code)
	}
}

func TestSmokeTestSubsystemAndTargeted(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	if err := h.snapshots.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh snapshots: %v", err)
	}

	rec := h.doBearer(t, http.MethodPost, "/admin/v1/diagnostics/smoke-test", "tok_diag_operator", "", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("smoke code=%d body=%s", rec.Code, rec.Body.String())
	}
	var result struct {
		Passed     bool               `json:"passed"`
		Overall    string             `json:"overall"`
		DurationMs int64              `json:"duration_ms"`
		Checks     []smokeCheckResult `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode smoke result: %v body=%s", err, rec.Body.String())
	}
	statusByName := map[string]string{}
	for _, c := range result.Checks {
		statusByName[c.Name] = c.Status
	}
	if statusByName["db_rls_ping"] != smokeStatusPass {
		t.Fatalf("db_rls_ping=%q want PASS (checks=%+v)", statusByName["db_rls_ping"], result.Checks)
	}
	if statusByName["valkey_ping"] != smokeStatusSkipped {
		t.Fatalf("valkey_ping=%q want SKIPPED without Valkey", statusByName["valkey_ping"])
	}
	anyFail := false
	for _, c := range result.Checks {
		if c.Status == smokeStatusFail {
			anyFail = true
		}
	}
	if result.Passed == anyFail {
		t.Fatalf("passed=%t inconsistent with anyFail=%t checks=%+v", result.Passed, anyFail, result.Checks)
	}

	// Targeted check against a missing virtual key fails the probe but
	// keeps HTTP 200 with the canonical result envelope.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/diagnostics/smoke-test", "tok_diag_operator", "", map[string]any{
		"check_kind": "VIRTUAL_KEY",
		"target_id":  "vk_missing_diag_probe",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("targeted smoke code=%d body=%s", rec.Code, rec.Body.String())
	}
	var targeted struct {
		Passed bool               `json:"passed"`
		Checks []smokeCheckResult `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &targeted); err != nil {
		t.Fatalf("decode targeted smoke: %v", err)
	}
	foundTarget := false
	for _, c := range targeted.Checks {
		if c.Name == "target_virtual_key" {
			foundTarget = true
			if c.Status != smokeStatusFail {
				t.Fatalf("missing target check status=%q want FAIL", c.Status)
			}
		}
	}
	if !foundTarget || targeted.Passed {
		t.Fatalf("targeted smoke must fail overall on missing target: %+v", targeted)
	}

	// Invalid check_kind and missing target_id are canonical 400s.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/diagnostics/smoke-test", "tok_diag_operator", "", map[string]any{
		"check_kind": "DATABASE",
		"target_id":  "x",
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request_payload") {
		t.Fatalf("invalid check_kind code=%d body=%s want 400 invalid_request_payload", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/diagnostics/smoke-test", "tok_diag_operator", "", map[string]any{
		"check_kind": "CONNECTION",
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request_payload") {
		t.Fatalf("missing target_id code=%d body=%s want 400 invalid_request_payload", rec.Code, rec.Body.String())
	}
}

func TestSupportBundleRedactedArchiveAndAudit(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	h.registerBearerToken("tok_diag_tenant", &rbac.Actor{
		PrincipalID:     "prc_diag_tenant",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeOrg, ScopeID: "org_diag_tenant", OrgID: strPtr("org_diag_tenant"), RoleName: rbac.RoleOrgOwner}},
	})

	rec := h.doBearer(t, http.MethodPost, "/admin/v1/diagnostics/support-bundle", "tok_diag_operator", "", map[string]any{"since": "2h"})
	if rec.Code != http.StatusOK {
		t.Fatalf("support-bundle code=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("support-bundle Content-Type=%q want application/gzip", ct)
	}
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gunzip bundle: %v", err)
	}
	tarBody, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read bundle tar: %v", err)
	}
	_ = gz.Close()
	members := map[string][]byte{}
	tr := tar.NewReader(bytes.NewReader(tarBody))
	for {
		hdr, terr := tr.Next()
		if terr == io.EOF {
			break
		}
		if terr != nil {
			t.Fatalf("tar next: %v", terr)
		}
		body, rerr := io.ReadAll(tr)
		if rerr != nil {
			t.Fatalf("read member %s: %v", hdr.Name, rerr)
		}
		members[hdr.Name] = body
	}
	for _, required := range []string{"cluster-status.json", "retention.json", "build-info.json", "redaction-manifest.jcs.json"} {
		if _, ok := members[required]; !ok {
			t.Fatalf("bundle missing member %s (have %v)", required, keysOf(members))
		}
	}
	// Canary credentials must never appear raw anywhere in the archive.
	joined := strings.Join(func() []string {
		out := make([]string, 0, len(members))
		for _, b := range members {
			out = append(out, string(b))
		}
		return out
	}(), "\n")
	for _, canarySecret := range []string{"vk_tp_canary", "TANPOPO_MASTER_KEY", "sk_live_canary"} {
		if strings.Contains(joined, canarySecret) {
			t.Fatalf("bundle leaked canary secret %q", canarySecret)
		}
	}
	var manifest struct {
		Files []struct {
			Name string `json:"name"`
		} `json:"files"`
	}
	if err := json.Unmarshal(members["redaction-manifest.jcs.json"], &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if len(manifest.Files) != 3 {
		t.Fatalf("manifest files=%d want 3 redacted members", len(manifest.Files))
	}
	// Export must be audit-recorded (AC-099-02).
	var auditCount int
	if err := h.st.RawDB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM audit_events WHERE event_type = 'diagnostics.support_bundle_exported' AND org_id IS NULL`).Scan(&auditCount); err != nil {
		// org_id column may be nullable-filtered differently; fall back unfiltered.
		if err2 := h.st.RawDB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM audit_events WHERE event_type = 'diagnostics.support_bundle_exported'`).Scan(&auditCount); err2 != nil {
			t.Fatalf("query bundle audit: %v / %v", err, err2)
		}
	}
	if auditCount < 1 {
		t.Fatalf("expected diagnostics.support_bundle_exported audit row, count=%d", auditCount)
	}

	// Tenant caller (ORG_OWNER) is denied even when asking for system
	// internals: the export is OPERATOR-only (AC-099-03).
	ownerRec := h.doBearer(t, http.MethodPost, "/admin/v1/diagnostics/support-bundle", "tok_diag_tenant", "", map[string]any{"include_system_internals": true})
	if ownerRec.Code != http.StatusForbidden {
		t.Fatalf("org-owner support-bundle code=%d want 403 body=%s", ownerRec.Code, ownerRec.Body.String())
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestRetentionSettingsOptimisticUpdate(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	h.registerBearerToken("tok_diag_owner", &rbac.Actor{
		PrincipalID:     "prc_diag_owner",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeOrg, ScopeID: "org_diag_owner", OrgID: strPtr("org_diag_owner"), RoleName: rbac.RoleOrgOwner}},
	})

	validBody := map[string]any{
		"trace_metadata_ttl_days":       14,
		"audit_ledger_ttl_days":         400,
		"debug_payload_capture_enabled": true,
		"debug_payload_ttl_hours":       48,
	}
	rec := h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_operator", `"v1"`, validBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("retention PUT code=%d body=%s", rec.Code, rec.Body.String())
	}
	if etag := rec.Header().Get("ETag"); etag != `"v2"` {
		t.Fatalf("retention ETag=%q want \"v2\"", etag)
	}
	rawCfg, err := os.ReadFile(h.srv.configPath)
	if err != nil {
		t.Fatalf("read config after retention PUT: %v", err)
	}
	if !strings.Contains(string(rawCfg), "data_dir:") {
		t.Fatalf("retention PUT clobbered existing config keys: %s", string(rawCfg))
	}
	if !strings.Contains(string(rawCfg), "trace_metadata_ttl_days: 14") {
		t.Fatalf("retention PUT did not persist settings: %s", string(rawCfg))
	}

	// Stale If-Match now conflicts with the canonical optimistic code.
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_operator", `"v1"`, validBody)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "optimistic_lock_conflict") {
		t.Fatalf("stale retention PUT code=%d body=%s want 409 optimistic_lock_conflict", rec.Code, rec.Body.String())
	}
	// Audit floor: 30d violates the >= 365d invariant.
	invalidBody := map[string]any{
		"trace_metadata_ttl_days":       14,
		"audit_ledger_ttl_days":         30,
		"debug_payload_capture_enabled": false,
		"debug_payload_ttl_hours":       24,
	}
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_operator", `"v2"`, invalidBody)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request_payload") {
		t.Fatalf("audit-floor violation code=%d body=%s want 400 invalid_request_payload", rec.Code, rec.Body.String())
	}
	// Missing If-Match is a precondition failure, not a silent write.
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_operator", "", validBody)
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("missing If-Match code=%d want 428 body=%s", rec.Code, rec.Body.String())
	}
	// ORG_OWNER lacks the instance-operator gate for retention writes.
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_owner", `"v2"`, validBody)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org-owner retention PUT code=%d want 403 body=%s", rec.Code, rec.Body.String())
	}
}

func strPtr(s string) *string { return &s }

func seedClusterNodeForDiag(t *testing.T, h *adminTestHarness, nodeID, role, state string, heartbeatMs int64) {
	t.Helper()
	if _, err := h.st.RawDB().ExecContext(context.Background(), `
		INSERT INTO cluster_nodes (node_id, role, state, listen_addr, config_epoch, snapshot_age_ms, health, storage_engine, wal_bytes, loaded_kek_ids_json, valkey_status, last_heartbeat_ms, started_at_ms, stopped_at_ms)
		VALUES (?, ?, ?, '127.0.0.1:8080', 0, 0, 'ok', 'sqlite_wal', 0, '[]', 'DISABLED_STANDALONE', ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET role = excluded.role, state = excluded.state, last_heartbeat_ms = excluded.last_heartbeat_ms, stopped_at_ms = excluded.stopped_at_ms`,
		nodeID, role, state, heartbeatMs, heartbeatMs, map[bool]*int64{true: &heartbeatMs, false: nil}[state == "STOPPED_TOMBSTONED"]); err != nil {
		t.Fatalf("seed cluster node %s: %v", nodeID, err)
	}
}

func TestClusterNodeMaintenanceQuorumGuard(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	nowMs := h.fk.Now().UTC().UnixMilli()
	seedClusterNodeForDiag(t, h, "dp-maint-1", "data-plane", "READY_SERVING", nowMs)
	seedClusterNodeForDiag(t, h, "dp-dead-1", "data-plane", "STOPPED_TOMBSTONED", nowMs)

	// Draining the last live DP node without force is refused.
	rec := h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-maint-1/maintenance", "tok_diag_operator", "", map[string]any{"draining": true})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "quorum_would_drop_to_zero") {
		t.Fatalf("unforced drain code=%d body=%s want 409 quorum_would_drop_to_zero", rec.Code, rec.Body.String())
	}
	// Explicit force overrides the lockout.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-maint-1/maintenance", "tok_diag_operator", "", map[string]any{"draining": true, "force_maintenance_outage": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"MAINTENANCE_DRAINING"`) {
		t.Fatalf("forced drain code=%d body=%s want 200 MAINTENANCE_DRAINING", rec.Code, rec.Body.String())
	}
	// Clearing maintenance returns the node to READY_SERVING.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-maint-1/maintenance", "tok_diag_operator", "", map[string]any{"draining": false})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"READY_SERVING"`) {
		t.Fatalf("clear maintenance code=%d body=%s want 200 READY_SERVING", rec.Code, rec.Body.String())
	}
	// Tombstoned nodes are terminal: never drainable, never resurrectable.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-dead-1/maintenance", "tok_diag_operator", "", map[string]any{"draining": true, "force_maintenance_outage": true})
	if rec.Code != http.StatusConflict {
		t.Fatalf("drain tombstoned code=%d body=%s want 409", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-dead-1/maintenance", "tok_diag_operator", "", map[string]any{"draining": false})
	if rec.Code != http.StatusConflict {
		t.Fatalf("resurrect tombstoned code=%d body=%s want 409", rec.Code, rec.Body.String())
	}
	// Unknown node and missing draining field.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-missing/maintenance", "tok_diag_operator", "", map[string]any{"draining": true})
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "resource_not_found") {
		t.Fatalf("unknown node code=%d body=%s want 404 resource_not_found", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-maint-1/maintenance", "tok_diag_operator", "", map[string]any{})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request_payload") {
		t.Fatalf("missing draining code=%d body=%s want 400 invalid_request_payload", rec.Code, rec.Body.String())
	}
}

func TestClusterStatusTombstoneRetainedAndRollup(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	nowMs := h.fk.Now().UTC().UnixMilli()
	seedClusterNodeForDiag(t, h, "dp-live-1", "data-plane", "READY_SERVING", nowMs)
	seedClusterNodeForDiag(t, h, "dp-gone-1", "data-plane", "STOPPED_TOMBSTONED", nowMs)

	rec := h.doBearer(t, http.MethodGet, "/admin/v1/ops/cluster-status", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cluster-status code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"overall_status":"HEALTHY"`) {
		t.Fatalf("expected HEALTHY rollup with one live DP, got %s", body)
	}
	if !strings.Contains(body, "dp-gone-1") || !strings.Contains(body, "STOPPED_TOMBSTONED") {
		t.Fatalf("tombstoned node must stay visible in topology, got %s", body)
	}
	if strings.Contains(body, `"id":"primary"`) {
		t.Fatalf("synthetic primary row fabricated: %s", body)
	}
}

func TestClusterOverallRollupTable(t *testing.T) {
	node := func(role, state, valkey string, drops int64) map[string]any {
		return map[string]any{"role": role, "state": state, "valkey_status": valkey, "otlp_dropped_spans": drops}
	}
	cases := []struct {
		name        string
		nodes       []map[string]any
		minDP       int
		wantOverall string
		wantLive    int
	}{
		{"empty inventory is critical", nil, 1, "CRITICAL_NO_DATAPLANE", 0},
		{"tombstones only is critical", []map[string]any{node("data-plane", "STOPPED_TOMBSTONED", "DISABLED_STANDALONE", 0)}, 1, "CRITICAL_NO_DATAPLANE", 0},
		{"one live below min2 degraded", []map[string]any{node("all", "READY_SERVING", "DISABLED_STANDALONE", 0)}, 2, "DEGRADED", 1},
		{"one live meets min1 healthy", []map[string]any{node("all", "READY_SERVING", "DISABLED_STANDALONE", 0)}, 1, "HEALTHY", 1},
		{"valkey fallback degraded", []map[string]any{node("all", "READY_SERVING", "DEGRADED_LOCAL_FALLBACK", 0)}, 1, "DEGRADED", 1},
		{"otlp drops degraded", []map[string]any{node("all", "READY_SERVING", "DISABLED_STANDALONE", 3)}, 1, "DEGRADED", 1},
		{"control plane only is critical", []map[string]any{node("control-plane", "READY_SERVING", "HEALTHY", 0)}, 1, "CRITICAL_NO_DATAPLANE", 0},
	}
	for _, tc := range cases {
		overall, live, _ := clusterOverallRollup(tc.nodes, tc.minDP)
		if overall != tc.wantOverall || live != tc.wantLive {
			t.Fatalf("%s: overall=%q live=%d want %q/%d", tc.name, overall, live, tc.wantOverall, tc.wantLive)
		}
	}
}

func TestPlaygroundDispatchBridge(t *testing.T) {
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)

	// Unwired Data Plane handler answers 503, never a silent pass.
	rec := h.doBearer(t, http.MethodPost, "/admin/v1/playground/dispatch", "tok_diag_operator", "", map[string]any{
		"target_path": "/v1/models",
		"body":        map[string]any{},
	})
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "playground_unavailable") {
		t.Fatalf("unwired dispatch code=%d body=%s want 503 playground_unavailable", rec.Code, rec.Body.String())
	}

	var sawAuth, sawPath string
	h.srv.dataPlaneHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawPath = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: chunk-1\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("data: chunk-2\n\n"))
	})

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/playground/dispatch", strings.NewReader(`{"target_path":"/v1/chat/completions","method":"POST","body":{"model":"m1","messages":[]}}`))
	req.Header.Set("Authorization", "Bearer tok_diag_operator")
	req.Header.Set("X-Playground-VKey", "vk_tp_ephemeral_test")
	req.Header.Set("Content-Type", "application/json")
	dispatchRec := httptest.NewRecorder()
	h.srv.ServeHTTP(dispatchRec, req)
	if dispatchRec.Code != http.StatusOK {
		t.Fatalf("dispatch code=%d body=%s", dispatchRec.Code, dispatchRec.Body.String())
	}
	if sawAuth != "Bearer vk_tp_ephemeral_test" {
		t.Fatalf("dispatch Authorization=%q want ephemeral vkey bearer", sawAuth)
	}
	if sawPath != "/v1/chat/completions" {
		t.Fatalf("dispatch path=%q want /v1/chat/completions", sawPath)
	}
	if !strings.Contains(dispatchRec.Body.String(), "chunk-1") || !strings.Contains(dispatchRec.Body.String(), "chunk-2") {
		t.Fatalf("dispatch body=%q want streamed chunks", dispatchRec.Body.String())
	}

	// Non-/v1/ targets and missing vkey are canonical 400s.
	badReq := httptest.NewRequest(http.MethodPost, "/admin/v1/playground/dispatch", strings.NewReader(`{"target_path":"https://evil.example/v1/models","body":{}}`))
	badReq.Header.Set("Authorization", "Bearer tok_diag_operator")
	badReq.Header.Set("X-Playground-VKey", "vk_tp_ephemeral_test")
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	h.srv.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "invalid_request_payload") {
		t.Fatalf("absolute target code=%d body=%s want 400 invalid_request_payload", badRec.Code, badRec.Body.String())
	}
	noKeyReq := httptest.NewRequest(http.MethodPost, "/admin/v1/playground/dispatch", strings.NewReader(`{"target_path":"/v1/models","body":{}}`))
	noKeyReq.Header.Set("Authorization", "Bearer tok_diag_operator")
	noKeyReq.Header.Set("Content-Type", "application/json")
	noKeyRec := httptest.NewRecorder()
	h.srv.ServeHTTP(noKeyRec, noKeyReq)
	if noKeyRec.Code != http.StatusBadRequest {
		t.Fatalf("missing playground vkey code=%d want 400 body=%s", noKeyRec.Code, noKeyRec.Body.String())
	}
}
