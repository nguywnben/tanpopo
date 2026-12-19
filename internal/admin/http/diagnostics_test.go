// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/storage/port"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	registerDiagnosticsOperator(t, h.adminTestHarness)
	boot, ownerCookie := h.bootstrapOwner(t, "Dispatch Org", "dispatch-proj")
	ctx := context.Background()
	// Foreign org seeded directly (bootstrap token is single-use).
	org2, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "dispatch-two", DisplayName: "Dispatch Two"})
	if err != nil {
		t.Fatalf("seed foreign org: %v", err)
	}
	proj2, err := h.st.Tenancy().CreateProject(ctx, org2.ID, port.CreateProjectParams{Slug: "dispatch-two-proj", DisplayName: "Dispatch Two Proj"})
	if err != nil {
		t.Fatalf("seed foreign project: %v", err)
	}
	env2, err := h.st.Tenancy().CreateEnvironment(ctx, org2.ID, proj2.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("seed foreign environment: %v", err)
	}
	nowMs := h.fk.Now().UTC().UnixMilli()
	futureMs := nowMs + 600_000

	mintKey := func(orgID, projectID, envID, owner string, ephemeral bool, expiresMs int64) *vkey.CreatedVirtualKey {
		t.Helper()
		params := vkey.CreateParams{
			AllowedPlanes: "PROVIDER", OrgID: orgID, ProjectID: projectID, EnvID: envID,
			Name: "dispatch-probe", IsEphemeralPlayground: ephemeral,
			ActorID: owner,
		}
		if owner != "" {
			params.OwnerPrincipalID = &owner
		}
		if expiresMs > 0 {
			params.ExpiresAtMs = &expiresMs
		}
		created, err := h.vkeys.Create(ctx, params)
		if err != nil {
			t.Fatalf("mint dispatch key (org=%s ephemeral=%t): %v", orgID, ephemeral, err)
		}
		return created
	}
	ephemeralKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, true, futureMs)
	productionKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, false, 0)
	foreignKey := mintKey(org2.ID, proj2.ID, env2.ID, "", true, futureMs)
	expiredKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, true, futureMs)
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET expires_at_ms = ? WHERE id = ?`, nowMs-1000, expiredKey.Summary.ID); err != nil {
		t.Fatalf("expire key: %v", err)
	}
	revokedKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, true, futureMs)
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET revoked_at_ms = ?, state = 'REVOKED' WHERE id = ?`, nowMs, revokedKey.Summary.ID); err != nil {
		t.Fatalf("revoke key: %v", err)
	}
	otherOwnerKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, true, futureMs)
	const otherPrincipalID = "prc_dispatch_other"
	if _, err := h.st.RawDB().ExecContext(ctx, `INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'HUMAN_LOCAL', 'other@example.test', 'ACTIVE', 1, ?, ?)`, otherPrincipalID, boot.OrgID, nowMs, nowMs); err != nil {
		t.Fatalf("seed other principal: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET owner_principal_id = ? WHERE id = ?`, otherPrincipalID, otherOwnerKey.Summary.ID); err != nil {
		t.Fatalf("reassign key owner: %v", err)
	}

	dispatchCalls := 0
	var sawAuth, sawPath string
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dispatchCalls++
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

	dispatchAsOwner := func(secret string) *httptest.ResponseRecorder {
		return h.doRaw(t, http.MethodPost, "/admin/v1/playground/dispatch", map[string]any{
			"target_path": "/v1/chat/completions",
			"method":      "POST",
			"body":        map[string]any{"model": "m1", "messages": []any{}},
		}, map[string]string{
			"X-CSRF-Token":      boot.CSRFToken,
			"X-Playground-VKey": secret,
			"Content-Type":      "application/json",
		}, []*http.Cookie{ownerCookie})
	}

	// Unwired Data Plane handler answers 503 playground_unavailable.
	h.srv.dataPlaneHandler = nil
	if unwired := dispatchAsOwner(ephemeralKey.SecretKey); unwired.Code != http.StatusServiceUnavailable || !strings.Contains(unwired.Body.String(), "playground_unavailable") {
		t.Fatalf("unwired dispatch code=%d body=%s want 503 playground_unavailable", unwired.Code, unwired.Body.String())
	}
	h.srv.dataPlaneHandler = stub

	// Positive: bound ephemeral key streams through, bearer forwarded.
	rec := dispatchAsOwner(ephemeralKey.SecretKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("bound dispatch code=%d body=%s", rec.Code, rec.Body.String())
	}
	if dispatchCalls != 1 || sawAuth != "Bearer "+ephemeralKey.SecretKey || sawPath != "/v1/chat/completions" {
		t.Fatalf("dispatch forwarding wrong: calls=%d auth=%q path=%q", dispatchCalls, sawAuth, sawPath)
	}
	if !strings.Contains(rec.Body.String(), "chunk-1") || !strings.Contains(rec.Body.String(), "chunk-2") {
		t.Fatalf("dispatch body=%q want streamed chunks", rec.Body.String())
	}

	// SA High-1 negatives for the operator session (bootstrap owner
	// holds instance OPERATOR): production, expired, revoked, and
	// unknown keys reject 403 and never reach the handler.
	negatives := []struct {
		name   string
		secret string
	}{
		{"production key", productionKey.SecretKey},
		{"expired ephemeral", expiredKey.SecretKey},
		{"revoked ephemeral", revokedKey.SecretKey},
		{"unknown secret", "vk_tp_never_minted_anywhere"},
	}
	for _, neg := range negatives {
		before := dispatchCalls
		negRec := dispatchAsOwner(neg.secret)
		if negRec.Code != http.StatusForbidden || !strings.Contains(negRec.Body.String(), "playground_key_not_bound") {
			t.Fatalf("%s dispatch code=%d body=%s want 403 playground_key_not_bound", neg.name, negRec.Code, negRec.Body.String())
		}
		if dispatchCalls != before {
			t.Fatalf("%s dispatch reached Data Plane handler (calls %d -> %d)", neg.name, before, dispatchCalls)
		}
	}

	// Operator presenting a foreign-org ephemeral key: the org derives
	// from the key (SA-prescribed OPERATOR rule) and dispatch proceeds.
	if foreignRec := dispatchAsOwner(foreignKey.SecretKey); foreignRec.Code != http.StatusOK {
		t.Fatalf("operator foreign-org dispatch code=%d body=%s want 200 (org derived from key)", foreignRec.Code, foreignRec.Body.String())
	}

	// Non-operator DEVELOPER session: org + owner binding is enforced.
	recMember := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/members", ownerCookie, boot.CSRFToken, "", map[string]any{
		"email": "dev-dispatch@pg-test.local",
		"roles": []string{"DEVELOPER"},
	})
	if recMember.Code != http.StatusCreated {
		t.Fatalf("create developer member code=%d body=%s", recMember.Code, recMember.Body.String())
	}
	var memberResp struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, recMember.Body.Bytes(), &memberResp)
	recTok := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/members/"+memberResp.ID+"/enrollment-token", ownerCookie, boot.CSRFToken, "", map[string]any{})
	if recTok.Code != http.StatusCreated {
		t.Fatalf("developer enrollment token code=%d body=%s", recTok.Code, recTok.Body.String())
	}
	var tokResp struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	mustDecodeJSON(t, recTok.Body.Bytes(), &tokResp)
	recEnroll := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/enroll", nil, "", "", map[string]any{
		"token":    tokResp.EnrollmentToken,
		"password": "DevStrong#2026!",
	})
	if recEnroll.Code != http.StatusOK {
		t.Fatalf("developer enroll code=%d body=%s", recEnroll.Code, recEnroll.Body.String())
	}
	recLoginDev := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/login", nil, "", "", map[string]any{
		"email":    "dev-dispatch@pg-test.local",
		"password": "DevStrong#2026!",
	})
	if recLoginDev.Code != http.StatusOK {
		t.Fatalf("developer login code=%d body=%s", recLoginDev.Code, recLoginDev.Body.String())
	}
	var devLoginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	mustDecodeJSON(t, recLoginDev.Body.Bytes(), &devLoginResp)
	devCookie := findCookie(t, recLoginDev.Result().Cookies(), "__Host-tanpopo_session")

	devKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, memberResp.ID, true, futureMs)
	dispatchAsDev := func(secret string) *httptest.ResponseRecorder {
		return h.doRaw(t, http.MethodPost, "/admin/v1/playground/dispatch", map[string]any{
			"target_path": "/v1/chat/completions",
			"method":      "POST",
			"body":        map[string]any{"model": "m1", "messages": []any{}},
		}, map[string]string{
			"X-CSRF-Token":      devLoginResp.CSRFToken,
			"X-Playground-VKey": secret,
			"Content-Type":      "application/json",
		}, []*http.Cookie{devCookie})
	}
	if devRec := dispatchAsDev(devKey.SecretKey); devRec.Code != http.StatusOK {
		t.Fatalf("developer own-key dispatch code=%d body=%s want 200", devRec.Code, devRec.Body.String())
	}
	ownerlessKey := mintKey(boot.OrgID, boot.ProjectID, boot.EnvID, "", true, futureMs)
	devNegatives := []struct {
		name   string
		secret string
	}{
		{"developer foreign-org ephemeral", foreignKey.SecretKey},
		{"developer other-owner ephemeral", otherOwnerKey.SecretKey},
		{"developer ownerless ephemeral", ownerlessKey.SecretKey},
		{"developer production key", productionKey.SecretKey},
	}
	for _, neg := range devNegatives {
		before := dispatchCalls
		negRec := dispatchAsDev(neg.secret)
		if negRec.Code != http.StatusForbidden || !strings.Contains(negRec.Body.String(), "playground_key_not_bound") {
			t.Fatalf("%s dispatch code=%d body=%s want 403 playground_key_not_bound", neg.name, negRec.Code, negRec.Body.String())
		}
		if dispatchCalls != before {
			t.Fatalf("%s dispatch reached Data Plane handler (calls %d -> %d)", neg.name, before, dispatchCalls)
		}
	}

	// Operator presenting a tenant ephemeral key: org derives from the
	// key and the dispatch proceeds (audited under the key org).
	opReq := httptest.NewRequest(http.MethodPost, "/admin/v1/playground/dispatch", strings.NewReader(`{"target_path":"/v1/models","body":{}}`))
	opReq.Header.Set("Authorization", "Bearer tok_diag_operator")
	opReq.Header.Set("X-Playground-VKey", ephemeralKey.SecretKey)
	opReq.Header.Set("Content-Type", "application/json")
	opRec := httptest.NewRecorder()
	h.srv.ServeHTTP(opRec, opReq)
	if opRec.Code != http.StatusOK {
		t.Fatalf("operator bound dispatch code=%d body=%s", opRec.Code, opRec.Body.String())
	}

	// SA Low-2: every successful dispatch is audit-recorded.
	var dispatchAudits int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE event_type = 'playground.dispatch'`).Scan(&dispatchAudits); err != nil {
		t.Fatalf("query dispatch audit: %v", err)
	}
	if dispatchAudits < 2 {
		t.Fatalf("expected >=2 playground.dispatch audit rows (tenant + operator), got %d", dispatchAudits)
	}

	// Envelope validation: absolute targets and missing vkey are 400s.
	badReq := httptest.NewRequest(http.MethodPost, "/admin/v1/playground/dispatch", strings.NewReader(`{"target_path":"https://evil.example/v1/models","body":{}}`))
	badReq.Header.Set("Authorization", "Bearer tok_diag_operator")
	badReq.Header.Set("X-Playground-VKey", ephemeralKey.SecretKey)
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

// --- SA Medium-2 / CR Required: audit coherence ---------------------------

type failingAuditSink struct{}

func (failingAuditSink) Append(context.Context, port.AuditEvent) error {
	return errors.New("audit sink unavailable")
}

type failingTxAuditSink struct{ inner port.AuditSink }

func (f *failingTxAuditSink) Append(ctx context.Context, ev port.AuditEvent) error {
	return f.inner.Append(ctx, ev)
}

func (f *failingTxAuditSink) AppendTx(context.Context, *sql.Tx, port.AuditEvent) error {
	return errors.New("tx audit sink unavailable")
}

func TestRetentionPreservesUnrelatedYAMLAndRestoresOnAuditFailure(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	original := "# operator comment\ndata_dir: /var/lib/tanpopo\nunrelated:\n  nested: keep-me # inline note\nretention:\n  trace_metadata_ttl_days: 7 # old trace window\n"
	if err := os.WriteFile(h.srv.configPath, []byte(original), 0o600); err != nil {
		t.Fatalf("rewrite config fixture: %v", err)
	}
	validBody := map[string]any{
		"trace_metadata_ttl_days":       21,
		"audit_ledger_ttl_days":         365,
		"debug_payload_capture_enabled": false,
		"debug_payload_ttl_hours":       24,
	}
	rec := h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_operator", `"v1"`, validBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("retention round-trip PUT code=%d body=%s", rec.Code, rec.Body.String())
	}
	rawCfg, err := os.ReadFile(h.srv.configPath)
	if err != nil {
		t.Fatalf("read config after PUT: %v", err)
	}
	for _, want := range []string{"# operator comment", "nested: keep-me", "trace_metadata_ttl_days: 21", "version: 2"} {
		if !strings.Contains(string(rawCfg), want) {
			t.Fatalf("round-trip lost %q; config:\n%s", want, string(rawCfg))
		}
	}

	// Failing audit sink: PUT reports failure AND the file is restored
	// to the exact prior bytes (response/state coherence).
	priorBytes, _ := os.ReadFile(h.srv.configPath)
	realAudit := h.srv.audit
	h.srv.audit = failingAuditSink{}
	defer func() { h.srv.audit = realAudit }()
	rec = h.doBearer(t, http.MethodPut, "/admin/v1/settings/retention", "tok_diag_operator", `"v2"`, validBody)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "audit_failed") {
		t.Fatalf("failing-audit retention PUT code=%d body=%s want 500 audit_failed", rec.Code, rec.Body.String())
	}
	restored, _ := os.ReadFile(h.srv.configPath)
	if string(restored) != string(priorBytes) {
		t.Fatalf("retention file not restored after audit failure:\n%s\nwant:\n%s", string(restored), string(priorBytes))
	}
}

func TestMaintenanceAuditFailureRollsBack(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	nowMs := h.fk.Now().UTC().UnixMilli()
	seedClusterNodeForDiag(t, h, "dp-audit-1", "data-plane", "READY_SERVING", nowMs)

	realAudit := h.srv.audit
	h.srv.audit = &failingTxAuditSink{inner: realAudit}
	defer func() { h.srv.audit = realAudit }()

	rec := h.doBearer(t, http.MethodPost, "/admin/v1/ops/cluster-nodes/dp-audit-1/maintenance", "tok_diag_operator", "", map[string]any{
		"draining": true, "force_maintenance_outage": true,
	})
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "audit_failed") {
		t.Fatalf("failing-audit maintenance code=%d body=%s want 500 audit_failed", rec.Code, rec.Body.String())
	}
	var state string
	if err := h.st.RawDB().QueryRowContext(context.Background(), `SELECT state FROM cluster_nodes WHERE node_id = 'dp-audit-1'`).Scan(&state); err != nil {
		t.Fatalf("read node state after rollback: %v", err)
	}
	if state != "READY_SERVING" {
		t.Fatalf("maintenance mutation committed despite audit failure: state=%q want READY_SERVING", state)
	}
}

func TestBearerFailureThrottle(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	for i := 0; i < bearerMaxFailures; i++ {
		rec := h.doBearer(t, http.MethodGet, "/admin/v1/ops/cluster-status", "wrong-token", "", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d code=%d want 401 body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := h.doBearer(t, http.MethodGet, "/admin/v1/ops/cluster-status", "wrong-token", "", nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "rate_limit_exceeded") {
		t.Fatalf("throttled code=%d body=%s want 429 rate_limit_exceeded", rec.Code, rec.Body.String())
	}
	// Even the correct token is throttled inside the window, then the
	// window expiry restores access.
	rec = h.doBearer(t, http.MethodGet, "/admin/v1/ops/cluster-status", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("correct token during throttle code=%d want 429 body=%s", rec.Code, rec.Body.String())
	}
	h.fk.Advance(time.Minute + time.Second)
	rec = h.doBearer(t, http.MethodGet, "/admin/v1/ops/cluster-status", "tok_diag_operator", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("correct token after window code=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
}
