// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TP-IMP-0064 (DOM-03 Part 2) HTTP coverage: LC-02 model lifecycle
// and PG-004 delete guard, BlindBroker discovery + bulk onboarding,
// weights-license waivers, and the migration advisor cutover.

type tp64Seed struct {
	connID string
	adpID  string
}

// tp64SeedConnection creates the local OpenAI adapter + connection
// once per seed (US region, self-hosted), mirroring tp63SeedDeployment.
func tp64SeedConnection(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, seed *tp64Seed, upstreamURL string) {
	t.Helper()
	if seed.connID != "" {
		return
	}
	upURL, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}
	seed.adpID = seedLocalOpenAIAdapter(t, h, upURL.Hostname())
	recSec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", cookie, boot.CSRFToken, "", map[string]any{
		"name": "tp64-key", "secret_kind": "API_KEY", "secret_value": "[REDACTED]",
	})
	if recSec.Code != http.StatusCreated {
		t.Fatalf("seed secret status=%d body=%s", recSec.Code, recSec.Body.String())
	}
	var secMeta secretMetadataDTO
	mustDecodeJSON(t, recSec.Body.Bytes(), &secMeta)
	recConn := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", cookie, boot.CSRFToken, "", map[string]any{
		"name": "tp64-conn", "adapter_id": seed.adpID, "billing_mode": "SELF_HOSTED_INFRA",
		"endpoint_url": upstreamURL, "data_region": "US",
		"allow_private_ip": true, "allowed_cidrs": []string{"127.0.0.1/32"},
		"secret_bindings": map[string]string{"api_key": secMeta.CredentialID},
	})
	if recConn.Code != http.StatusCreated {
		t.Fatalf("seed connection status=%d body=%s", recConn.Code, recConn.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, recConn.Body.Bytes(), &conn)
	recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", cookie, boot.CSRFToken, "", nil)
	if recTest.Code != http.StatusOK {
		t.Fatalf("seed connection test status=%d body=%s", recTest.Code, recTest.Body.String())
	}
	seed.connID = conn.ID
}

func decodeModel64(t *testing.T, body []byte) logicalModelDTO {
	t.Helper()
	var dto logicalModelDTO
	if err := json.Unmarshal(body, &dto); err != nil {
		t.Fatalf("decode logical model: %v (%s)", err, body)
	}
	return dto
}

func tp64CreateModel(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, slug string) logicalModelDTO {
	t.Helper()
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models", cookie, boot.CSRFToken, "", map[string]any{
		"slug":              slug,
		"display_name":      slug,
		"context_window":    200000,
		"max_output_tokens": 4096,
		"capabilities":      map[string]any{"streaming": true},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create model %s code=%d body=%s", slug, rec.Code, rec.Body.String())
	}
	return decodeModel64(t, rec.Body.Bytes())
}

func tp64CreateDeployment(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, seed *tp64Seed, modelID, upstream string) modelDeploymentDTO {
	t.Helper()
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments", cookie, boot.CSRFToken, "", map[string]any{
		"env_id":              boot.EnvID,
		"logical_model_id":    modelID,
		"connection_id":       seed.connID,
		"upstream_model_name": upstream,
		"data_region":         "US",
		"rate_card": map[string]any{
			"input_token_nano_usd":       0,
			"output_token_nano_usd":      0,
			"cache_read_token_nano_usd":  0,
			"cache_write_token_nano_usd": 0,
			"reasoning_token_nano_usd":   0,
			"image_unit_nano_usd":        0,
			"audio_sec_nano_usd":         0,
			"document_page_nano_usd":     0,
			"self_hosted_zero_rate":      true,
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create deployment code=%d body=%s", rec.Code, rec.Body.String())
	}
	var dto modelDeploymentDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("decode deployment: %v", err)
	}
	return dto
}

func tp64CreateRoute(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, slug string, depIDs ...string) routeResourceDTO {
	t.Helper()
	targets := make([]map[string]any, len(depIDs))
	for i, id := range depIDs {
		targets[i] = map[string]any{"deployment_id": id, "priority_order": i + 1, "weight": 100}
	}
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes", cookie, boot.CSRFToken, "", map[string]any{
		"slug":                 slug,
		"env_id":               boot.EnvID,
		"strategy":             "PRIORITY_FAILOVER",
		"allowed_data_regions": []string{"US"},
		"max_failover_hops":    1,
		"request_timeout_ms":   30000,
		"targets":              targets,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create route %s code=%d body=%s", slug, rec.Code, rec.Body.String())
	}
	var dto routeResourceDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &dto)
	return dto
}

func tp64Upstream(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	items := make([]string, len(models))
	for i, m := range models {
		items[i] = fmt.Sprintf(`{"id":%q}`, m)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[` + strings.Join(items, ",") + `]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTPIMP0064ModelLifecycleHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP64 Lifecycle Org", "tp64-life-proj")
	seed := &tp64Seed{}
	tp64SeedConnection(t, h, boot, ownerCookie, seed, tp64Upstream(t, "tp64-life-up").URL)

	created := tp64CreateModel(t, h, boot, ownerCookie, "tp64-http-model")

	recGet := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/models/"+created.ID, ownerCookie, "", "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("get model code=%d body=%s", recGet.Code, recGet.Body.String())
	}
	got := decodeModel64(t, recGet.Body.Bytes())
	if got.State != "ACTIVE" || got.Version != 1 {
		t.Fatalf("model = %+v", got)
	}

	recPatch := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/models/"+created.ID, ownerCookie, boot.CSRFToken, `"v1"`, map[string]any{
		"context_window":   262144,
		"capability_tiers": map[string]any{"streaming": "VERIFIED", "strict_json_schema": "VERIFIED"},
	})
	if recPatch.Code != http.StatusOK {
		t.Fatalf("patch model code=%d body=%s", recPatch.Code, recPatch.Body.String())
	}
	patched := decodeModel64(t, recPatch.Body.Bytes())
	if patched.Version != 2 || patched.ContextWindow != 262144 || patched.ID != created.ID {
		t.Fatalf("patched = %+v", patched)
	}
	recStale := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/models/"+created.ID, ownerCookie, boot.CSRFToken, `"v1"`, map[string]any{
		"context_window": 1,
	})
	if recStale.Code != http.StatusConflict {
		t.Fatalf("stale patch code=%d body=%s", recStale.Code, recStale.Body.String())
	}

	sunset := h.fk.Now().Add(30 * 24 * time.Hour).UnixMilli()
	recDep := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models/"+created.ID+"/lifecycle", ownerCookie, boot.CSRFToken, `"v2"`, map[string]any{
		"action":           "deprecate",
		"sunset_at_ms":     sunset,
		"replacement_slug": "tp64-http-successor",
	})
	if recDep.Code != http.StatusOK {
		t.Fatalf("deprecate code=%d body=%s", recDep.Code, recDep.Body.String())
	}
	deprecated := decodeModel64(t, recDep.Body.Bytes())
	if deprecated.State != "DEPRECATED" || deprecated.SunsetAtMs == nil || *deprecated.SunsetAtMs != sunset {
		t.Fatalf("deprecated = %+v", deprecated)
	}

	recRadar := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/models/deprecations", ownerCookie, "", "", nil)
	if recRadar.Code != http.StatusOK {
		t.Fatalf("radar code=%d body=%s", recRadar.Code, recRadar.Body.String())
	}
	var radar struct {
		Data []struct {
			LogicalModelID string `json:"logical_model_id"`
			Horizon        string `json:"horizon"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recRadar.Body.Bytes(), &radar); err != nil {
		t.Fatalf("decode radar: %v", err)
	}
	found := false
	for _, row := range radar.Data {
		if row.LogicalModelID == created.ID && row.Horizon == "30d" {
			found = true
		}
	}
	if !found {
		t.Fatalf("radar missing tp64 model at 30d: %s", recRadar.Body.String())
	}

	// New route binding to the deprecated model fails 409
	// model_deprecated (AC-021-02 second limb).
	dep := tp64CreateDeployment(t, h, boot, ownerCookie, seed, created.ID, "tp64-http-dep")
	recRoute := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/routes", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug":                 "tp64-deprecated-route",
		"env_id":               boot.EnvID,
		"strategy":             "PRIORITY_FAILOVER",
		"allowed_data_regions": []string{"US"},
		"max_failover_hops":    1,
		"request_timeout_ms":   30000,
		"targets": []map[string]any{
			{"deployment_id": dep.ID, "priority_order": 1, "weight": 100},
		},
	})
	if recRoute.Code != http.StatusConflict || !strings.Contains(recRoute.Body.String(), "model_deprecated") {
		t.Fatalf("bind deprecated code=%d body=%s", recRoute.Code, recRoute.Body.String())
	}
}

func TestTPIMP0064DeleteGuardHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP64 Delete Org", "tp64-del-proj")
	seed := &tp64Seed{}
	tp64SeedConnection(t, h, boot, ownerCookie, seed, tp64Upstream(t, "tp64-del-up").URL)

	created := tp64CreateModel(t, h, boot, ownerCookie, "tp64-delete-model")
	dep := tp64CreateDeployment(t, h, boot, ownerCookie, seed, created.ID, "tp64-delete-dep")
	tp64CreateRoute(t, h, boot, ownerCookie, "route_support_eu", dep.ID)

	recDel := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/models/"+created.ID, ownerCookie, boot.CSRFToken, `"v1"`, nil)
	if recDel.Code != http.StatusConflict {
		t.Fatalf("delete code=%d body=%s", recDel.Code, recDel.Body.String())
	}
	body := recDel.Body.String()
	if !strings.Contains(body, "model_in_use") || !strings.Contains(body, "route_support_eu") {
		t.Fatalf("delete guard body=%s", body)
	}
}

func TestTPIMP0064DiscoveryAndBulkOnboardHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP64 Discover Org", "tp64-disc-proj")
	upstream := tp64Upstream(t, "tp64-discovered-a", "tp64-discovered-b")
	seed := &tp64Seed{}
	tp64SeedConnection(t, h, boot, ownerCookie, seed, upstream.URL)

	recDisc := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+seed.connID+"/discover-models", ownerCookie, boot.CSRFToken, "", nil)
	if recDisc.Code != http.StatusOK {
		t.Fatalf("discover code=%d body=%s", recDisc.Code, recDisc.Body.String())
	}
	var disc struct {
		DetectedCount int `json:"detected_count"`
		Data          []struct {
			UpstreamName string `json:"upstream_model_name"`
			Entitled     bool   `json:"entitled"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recDisc.Body.Bytes(), &disc); err != nil {
		t.Fatalf("decode discover: %v", err)
	}
	if disc.DetectedCount != 2 || len(disc.Data) != 2 {
		t.Fatalf("discover=%+v", disc)
	}
	for _, row := range disc.Data {
		if !row.Entitled {
			t.Fatalf("discovered row not entitled: %+v", row)
		}
	}

	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/connections/"+seed.connID+"/discovered-models", ownerCookie, "", "", nil)
	if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), "tp64-discovered-a") {
		t.Fatalf("list discovered code=%d body=%s", recList.Code, recList.Body.String())
	}

	recAmb := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments/bulk-onboard", ownerCookie, boot.CSRFToken, "", map[string]any{
		"connection_id": seed.connID,
		"env_id":        boot.EnvID,
		"items":         []map[string]any{{"upstream_model_name": "tp64-discovered-a"}},
	})
	if recAmb.Code != http.StatusUnprocessableEntity || !strings.Contains(recAmb.Body.String(), "ambiguous_model_rate_confirmation_required") {
		t.Fatalf("ambiguous onboard code=%d body=%s", recAmb.Code, recAmb.Body.String())
	}
	recBulk := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments/bulk-onboard", ownerCookie, boot.CSRFToken, "", map[string]any{
		"connection_id": seed.connID,
		"env_id":        boot.EnvID,
		"items": []map[string]any{
			{"upstream_model_name": "tp64-discovered-a", "confirm_rate": true},
			{"upstream_model_name": "tp64-discovered-b", "confirm_rate": true},
		},
	})
	if recBulk.Code != http.StatusOK {
		t.Fatalf("bulk onboard code=%d body=%s", recBulk.Code, recBulk.Body.String())
	}
	var bulk struct {
		OnboardedCount int `json:"onboarded_count"`
		Data           []struct {
			State          string `json:"state"`
			LifecycleState string `json:"lifecycle_state"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recBulk.Body.Bytes(), &bulk); err != nil {
		t.Fatalf("decode bulk: %v", err)
	}
	if bulk.OnboardedCount != 2 {
		t.Fatalf("bulk=%+v body=%s", bulk, recBulk.Body.String())
	}
	for _, d := range bulk.Data {
		if d.State != "ACTIVE_HEALTHY" || d.LifecycleState != "ACTIVE" {
			t.Fatalf("onboarded deployment = %+v", d)
		}
	}
}

func TestTPIMP0064LicenseWaiverHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP64 Waiver Org", "tp64-waiv-proj")
	model := tp64CreateModel(t, h, boot, ownerCookie, "tp64-waiver-model")

	expires := h.fk.Now().Add(90 * 24 * time.Hour).UnixMilli()
	recGrant := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models/"+model.ID+"/license-waivers", ownerCookie, boot.CSRFToken, "", map[string]any{
		"license_waiver_ref": "LEGAL-2026-091",
		"expires_at_ms":      expires,
	})
	if recGrant.Code != http.StatusCreated {
		t.Fatalf("grant waiver code=%d body=%s", recGrant.Code, recGrant.Body.String())
	}
	recPast := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models/"+model.ID+"/license-waivers", ownerCookie, boot.CSRFToken, "", map[string]any{
		"license_waiver_ref": "LEGAL-OLD",
		"expires_at_ms":      int64(1),
	})
	if recPast.Code != http.StatusUnprocessableEntity || !strings.Contains(recPast.Body.String(), "invalid_license_waiver") {
		t.Fatalf("past waiver code=%d body=%s", recPast.Code, recPast.Body.String())
	}
}

func TestTPIMP0064MigrationAdvisorHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP64 Advice Org", "tp64-adv-proj")
	seed := &tp64Seed{}
	tp64SeedConnection(t, h, boot, ownerCookie, seed, tp64Upstream(t, "tp64-adv-up").URL)
	ctx := context.Background()

	current := tp64CreateModel(t, h, boot, ownerCookie, "tp64-advice-current")
	candidate := tp64CreateModel(t, h, boot, ownerCookie, "tp64-advice-successor")
	fromDep := tp64CreateDeployment(t, h, boot, ownerCookie, seed, current.ID, "tp64-advice-from")
	toDep := tp64CreateDeployment(t, h, boot, ownerCookie, seed, candidate.ID, "tp64-advice-to")
	route := tp64CreateRoute(t, h, boot, ownerCookie, "tp64-advice-route", fromDep.ID)

	now := h.fk.Now().UnixMilli()
	for i := 0; i < 5; i++ {
		if _, err := h.st.RawDB().ExecContext(ctx, `
			INSERT INTO usage_settlements (
				id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id,
				plane, deployment_id, logical_model_slug, billing_mode, usage_accuracy,
				input_tokens, output_tokens, total_cost_micros
			) VALUES (?, ?, ?, ?, ?, ?, 'vk_tp64', 'PROVIDER', ?, 'tp64-advice-current', 'SELF_HOSTED_INFRA', 'EXACT', 50000, 1000, 100)`,
			fmt.Sprintf("stl_tp64_http_%d", i), now, fmt.Sprintf("req_tp64_http_%d", i),
			boot.OrgID, boot.ProjectID, boot.EnvID, fromDep.ID); err != nil {
			t.Fatalf("insert settlement: %v", err)
		}
	}

	// Candidate deployments created manually are CUSTOM_DEPLOYMENT
	// scoped; the advisor entitlement check needs an entitled row on
	// the connection, so flip scope for the candidate deployment.
	if _, err := h.st.RawDB().ExecContext(ctx, `
		UPDATE model_deployments SET availability_scope = 'ACCOUNT_ENTITLED' WHERE id = ?`, toDep.ID); err != nil {
		t.Fatalf("flip candidate scope: %v", err)
	}

	recAdv := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models/"+current.ID+"/advise-migration", ownerCookie, boot.CSRFToken, "", map[string]any{
		"candidate_model_id": candidate.ID,
		"connection_id":      seed.connID,
		"env_id":             boot.EnvID,
	})
	if recAdv.Code != http.StatusOK {
		t.Fatalf("advise code=%d body=%s", recAdv.Code, recAdv.Body.String())
	}
	var advice struct {
		Blocking            bool   `json:"blocking"`
		CapabilityParityPct int    `json:"capability_parity_pct"`
		TraceCount30d       int64  `json:"trace_count_30d"`
		InsufficientHistory bool   `json:"insufficient_history"`
		UncertaintyNotice   string `json:"uncertainty_notice"`
	}
	if err := json.Unmarshal(recAdv.Body.Bytes(), &advice); err != nil {
		t.Fatalf("decode advice: %v", err)
	}
	if advice.Blocking || advice.CapabilityParityPct != 100 || advice.TraceCount30d != 5 || advice.InsufficientHistory {
		t.Fatalf("advice = %+v body=%s", advice, recAdv.Body.String())
	}
	if advice.UncertaintyNotice == "" {
		t.Fatal("missing uncertainty notice")
	}

	recCut := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models/"+current.ID+"/advise-migration", ownerCookie, boot.CSRFToken, FormatETag(route.Version), map[string]any{
		"candidate_model_id": candidate.ID,
		"connection_id":      seed.connID,
		"env_id":             boot.EnvID,
		"apply_cutover":      true,
		"route_id":           route.ID,
		"from_deployment_id": fromDep.ID,
		"to_deployment_id":   toDep.ID,
	})
	if recCut.Code != http.StatusOK {
		t.Fatalf("cutover code=%d body=%s", recCut.Code, recCut.Body.String())
	}
	var cut struct {
		RouteVersion *int64 `json:"route_version"`
	}
	if err := json.Unmarshal(recCut.Body.Bytes(), &cut); err != nil {
		t.Fatalf("decode cutover: %v", err)
	}
	if cut.RouteVersion == nil || *cut.RouteVersion != route.Version+1 {
		t.Fatalf("cutover route_version=%v, want %d", cut.RouteVersion, route.Version+1)
	}
}
