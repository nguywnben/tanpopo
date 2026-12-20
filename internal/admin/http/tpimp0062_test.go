// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/trust"
)

// TP-IMP-0062 admin-plane behavior: provider setup templates + preview
// probe (FEAT-011), connection lifecycle actions (FEAT-014), in-place vault
// secret rotation with consumer tracking (FEAT-015), and PTU commitments
// (FEAT-016).

func tp62Upstream(t *testing.T, acceptBearers map[string]bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			auth := r.Header.Get("Authorization")
			if acceptBearers == nil || acceptBearers[strings.TrimPrefix(auth, "Bearer ")] {
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"llama3"}]}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key via ` + auth + `","code":"invalid_api_key"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTPIMP0062TemplatesAndPreviewProbe(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Tmpl Org", "tp62-tmpl-proj")
	upstream := tp62Upstream(t, nil)
	u, _ := url.Parse(upstream.URL)
	_ = seedLocalOpenAIAdapter(t, h, u.Hostname())

	// Templates ride the adapters catalogue (frozen contract): >=16 curated,
	// ollama carries the consent posture.
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/provider-adapters", ownerCookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET adapters status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Templates []struct {
			Slug                     string `json:"slug"`
			AdapterSlug              string `json:"adapter_slug"`
			EndpointURL              string `json:"endpoint_url"`
			RequiresPrivateIPConsent bool   `json:"requires_private_ip_consent"`
			SelfHostedZeroCost       bool   `json:"self_hosted_zero_cost"`
		} `json:"templates"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &list)
	if len(list.Templates) < 16 {
		t.Fatalf("expected >=16 templates, got %d", len(list.Templates))
	}
	foundOllama := false
	for _, tmpl := range list.Templates {
		if tmpl.Slug == "ollama" {
			foundOllama = true
			if !tmpl.RequiresPrivateIPConsent || !tmpl.SelfHostedZeroCost {
				t.Fatalf("ollama template posture wrong: %+v", tmpl)
			}
		}
	}
	if !foundOllama {
		t.Fatal("ollama template missing")
	}

	// AC-011-01 (preview limb): preview_only create canonicalizes with a
	// visible diff and persists nothing.
	recPrev := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"preview_only":     true,
		"template_slug":    "groq",
		"endpoint_url":     upstream.URL + "/openai/v1/",
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
	})
	if recPrev.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", recPrev.Code, recPrev.Body.String())
	}
	var verdict previewProbeResponseDTO
	mustDecodeJSON(t, recPrev.Body.Bytes(), &verdict)
	if verdict.NormalizedEndpointURL != upstream.URL+"/openai" {
		t.Fatalf("normalized url = %q, want %q", verdict.NormalizedEndpointURL, upstream.URL+"/openai")
	}
	if !verdict.EndpointChanged {
		t.Fatalf("expected endpoint_changed=true, got %+v", verdict)
	}

	// AC-011-02: ollama docker template without explicit narrow CIDR
	// consent -> 422 private_ip_consent_required (before any DNS work).
	recConsent := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"preview_only":  true,
		"template_slug": "ollama",
		"endpoint_url":  "http://host.docker.internal:11434",
	})
	if recConsent.Code != http.StatusUnprocessableEntity || !strings.Contains(recConsent.Body.String(), "private_ip_consent_required") {
		t.Fatalf("consent gate status=%d body=%s", recConsent.Code, recConsent.Body.String())
	}

	// With consent + narrow CIDR the same template previews valid.
	recOK := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"preview_only":     true,
		"template_slug":    "ollama",
		"endpoint_url":     upstream.URL,
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
	})
	if recOK.Code != http.StatusOK {
		t.Fatalf("preview with consent status=%d body=%s", recOK.Code, recOK.Body.String())
	}
	var okVerdict previewProbeResponseDTO
	mustDecodeJSON(t, recOK.Body.Bytes(), &okVerdict)
	if !okVerdict.Valid || okVerdict.Phase != "reachability" {
		t.Fatalf("preview verdict = %+v", okVerdict)
	}

	// Stateless: preview wrote zero connections/secrets.
	recConns := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/connections", ownerCookie, "", "", nil)
	var connList struct {
		Data []providerConnectionDTO `json:"data"`
	}
	mustDecodeJSON(t, recConns.Body.Bytes(), &connList)
	if len(connList.Data) != 0 {
		t.Fatalf("preview must persist nothing, found %d connections", len(connList.Data))
	}
}

func TestTPIMP0062OnboardAtomicAndRollback(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Onb Org", "tp62-onb-proj")

	good := tp62Upstream(t, nil)
	gu, _ := url.Parse(good.URL)
	_ = seedLocalOpenAIAdapter(t, h, gu.Hostname())

	// AC-011-01: atomic onboard (secret_value on create) seals the secret,
	// creates the connection and the blind probe activates it.
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":             "onboarded",
		"template_slug":    "openai",
		"endpoint_url":     good.URL + "/v1",
		"data_region":      "US",
		"secret_name":      "onboard-key",
		"secret_kind":      "API_KEY",
		"secret_value":     "sk-onboard-good",
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("onboard status=%d body=%s", rec.Code, rec.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &conn)
	if conn.State != "ACTIVE" {
		t.Fatalf("onboarded connection state = %q, want ACTIVE (body=%s)", conn.State, rec.Body.String())
	}
	if conn.EndpointURL != good.URL {
		t.Fatalf("onboard endpoint = %q, want canonical %q", conn.EndpointURL, good.URL)
	}
}

func TestTPIMP0062OnboardRollbackOn401(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Roll Org", "tp62-roll-proj")

	bad := tp62Upstream(t, map[string]bool{}) // accepts nothing
	bu, _ := url.Parse(bad.URL)
	_ = seedLocalOpenAIAdapter(t, h, bu.Hostname())

	// AC-011-03: dry-run 401 -> 422 AUTH_INVALID_401, zero orphan rows.
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":             "onboard-bad",
		"template_slug":    "openai",
		"endpoint_url":     bad.URL,
		"data_region":      "US",
		"secret_name":      "bad-key",
		"secret_kind":      "API_KEY",
		"secret_value":     "sk-wrong",
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("onboard bad status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "AUTH_INVALID_401") {
		t.Fatalf("expected AUTH_INVALID_401 in body: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-wrong") {
		t.Fatalf("secret leaked in onboard failure body: %s", rec.Body.String())
	}
	recConns := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/connections", ownerCookie, "", "", nil)
	var connList struct {
		Data []providerConnectionDTO `json:"data"`
	}
	mustDecodeJSON(t, recConns.Body.Bytes(), &connList)
	if len(connList.Data) != 0 {
		t.Fatalf("rollback must leave 0 connections, found %d", len(connList.Data))
	}
	recSecs := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets", ownerCookie, "", "", nil)
	var secList struct {
		Data []secretMetadataDTO `json:"data"`
	}
	mustDecodeJSON(t, recSecs.Body.Bytes(), &secList)
	if len(secList.Data) != 0 {
		t.Fatalf("rollback must leave 0 secrets, found %d", len(secList.Data))
	}
}

func tp62CreateSecret(t *testing.T, h *part2Harness, cookie *http.Cookie, csrf, name, value string) secretMetadataDTO {
	t.Helper()
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", cookie, csrf, "", map[string]any{
		"name": name, "secret_kind": "API_KEY", "secret_value": value,
	})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create secret status=%d body=%s", rec.Code, rec.Body.String())
	}
	var dto secretMetadataDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &dto)
	return dto
}

func tp62CreateConnection(t *testing.T, h *part2Harness, cookie *http.Cookie, csrf, adpID, upstreamURL, credID string) providerConnectionDTO {
	t.Helper()
	body := map[string]any{
		"name": "tp62-conn", "adapter_id": adpID, "billing_mode": "SELF_HOSTED_INFRA",
		"endpoint_url": upstreamURL, "data_region": "ON_PREM",
		"allow_private_ip": true, "allowed_cidrs": []string{"127.0.0.1/32"},
	}
	if credID != "" {
		body["secret_bindings"] = map[string]any{"api_key": credID}
	}
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", cookie, csrf, "", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create connection status=%d body=%s", rec.Code, rec.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &conn)
	return conn
}

func TestTPIMP0062LifecycleActionsAndTombstone(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 LC Org", "tp62-lc-proj")
	upstream := tp62Upstream(t, nil)
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, "")

	lifecycle := func(action, etag string, extra map[string]any) *httptest.ResponseRecorder {
		body := map[string]any{"action": action}
		for k, v := range extra {
			body[k] = v
		}
		return h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/lifecycle", ownerCookie, boot.CSRFToken, etag, body)
	}

	// Drain from DRAFT is an invalid LC-01 transition (422).
	rec := lifecycle("drain", FormatETag(conn.Version), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("drain DRAFT status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Disable from DRAFT -> DISABLED (DTO state DISABLED).
	rec = lifecycle("disable", FormatETag(conn.Version), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable status=%d body=%s", rec.Code, rec.Body.String())
	}
	var disabled providerConnectionDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &disabled)
	if disabled.State != "DISABLED" {
		t.Fatalf("disabled state=%q body=%s", disabled.State, rec.Body.String())
	}
	// Enable -> DRAFT renders CREATED_UNVERIFIED.
	rec = lifecycle("enable", FormatETag(disabled.Version), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable status=%d body=%s", rec.Code, rec.Body.String())
	}
	var enabled providerConnectionDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &enabled)
	if enabled.State != "CREATED_UNVERIFIED" {
		t.Fatalf("enabled state=%q body=%s", enabled.State, rec.Body.String())
	}
	// Disable + retire (no routes bound) -> RETIRED terminal.
	rec = lifecycle("disable", FormatETag(enabled.Version), nil)
	mustDecodeJSON(t, rec.Body.Bytes(), &disabled)
	rec = lifecycle("retire", FormatETag(disabled.Version), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("retire status=%d body=%s", rec.Code, rec.Body.String())
	}
	var retired providerConnectionDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &retired)
	if retired.State != "RETIRED" {
		t.Fatalf("retired state=%q body=%s", retired.State, rec.Body.String())
	}
	// Tombstone: lifecycle enable on RETIRED -> 410 canonical code.
	rec = lifecycle("enable", FormatETag(retired.Version), nil)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "tombstoned_resource_non_resurrectable") {
		t.Fatalf("tombstone lifecycle status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Tombstone: PATCH on RETIRED -> 410.
	recPatch := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/connections/"+conn.ID, ownerCookie, boot.CSRFToken, FormatETag(retired.Version), map[string]any{"name": "nope"})
	if recPatch.Code != http.StatusGone || !strings.Contains(recPatch.Body.String(), "tombstoned_resource_non_resurrectable") {
		t.Fatalf("tombstone PATCH status=%d body=%s", recPatch.Code, recPatch.Body.String())
	}
}

func TestTPIMP0062SecretRotationVerifyAndConsumers(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Rot Org", "tp62-rot-proj")
	upstream := tp62Upstream(t, map[string]bool{"stored-v1": true, "candidate-good": true, "rotated-v2": true})
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())

	secret := tp62CreateSecret(t, h, ownerCookie, boot.CSRFToken, "rot-key", "stored-v1")
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, secret.CredentialID)

	// Activate via the full blind probe (stored credential accepted).
	recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recTest.Code != http.StatusOK {
		t.Fatalf("probe status=%d body=%s", recTest.Code, recTest.Body.String())
	}
	var verdict connectionTestResponseDTO
	mustDecodeJSON(t, recTest.Body.Bytes(), &verdict)
	if !verdict.Valid {
		t.Fatalf("probe invalid: %+v body=%s", verdict, recTest.Body.String())
	}

	// AC-015-02: typoed candidate with verify_bound_connections aborts
	// AUTH_INVALID_401 and the stored version stays put.
	recBad := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), map[string]any{
		"secret_value": "typoed-key", "verify_bound_connections": true,
	})
	if recBad.Code != http.StatusUnprocessableEntity || !strings.Contains(recBad.Body.String(), "AUTH_INVALID_401") {
		t.Fatalf("bad rotate status=%d body=%s", recBad.Code, recBad.Body.String())
	}
	if strings.Contains(recBad.Body.String(), "typoed-key") || strings.Contains(recBad.Body.String(), "stored-v1") {
		t.Fatalf("rotation failure leaked secret material: %s", recBad.Body.String())
	}
	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets", ownerCookie, "", "", nil)
	var secList struct {
		Data []secretMetadataDTO `json:"data"`
	}
	mustDecodeJSON(t, recList.Body.Bytes(), &secList)
	if len(secList.Data) != 1 || secList.Data[0].Version != secret.Version {
		t.Fatalf("version must stay %d after aborted rotation, got %+v", secret.Version, secList.Data)
	}

	// AC-015-01: good candidate verifies in RAM, rotation commits v->v+1.
	recGood := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), map[string]any{
		"secret_value": "candidate-good", "verify_bound_connections": true,
	})
	if recGood.Code != http.StatusOK {
		t.Fatalf("good rotate status=%d body=%s", recGood.Code, recGood.Body.String())
	}
	var rotated struct {
		secretMetadataDTO
		Consumers     []secretConsumerDTO `json:"consumers"`
		ConsumerCount int                 `json:"consumer_count"`
	}
	mustDecodeJSON(t, recGood.Body.Bytes(), &rotated)
	if rotated.Version != secret.Version+1 {
		t.Fatalf("rotated version=%d want %d body=%s", rotated.Version, secret.Version+1, recGood.Body.String())
	}
	if rotated.TrailingFingerprint == secret.TrailingFingerprint {
		t.Fatalf("fingerprint must change on rotation: %s", recGood.Body.String())
	}
	if rotated.ConsumerCount < 1 {
		t.Fatalf("expected consumer_count>=1, got %+v", rotated)
	}
	foundConsumer := false
	for _, consumer := range rotated.Consumers {
		if consumer.Kind == "provider_connection" && consumer.ID == conn.ID {
			foundConsumer = true
		}
	}
	if !foundConsumer {
		t.Fatalf("rotate response consumers missing bound connection: %+v", rotated.Consumers)
	}

	// Stale If-Match conflicts.
	recStale := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), map[string]any{
		"secret_value": "rotated-v2",
	})
	if recStale.Code != http.StatusConflict {
		t.Fatalf("stale rotate status=%d body=%s", recStale.Code, recStale.Body.String())
	}

	// AC-015-03 surface: bound credential delete is already guarded; the
	// canonical code is now resource_in_use.
	recDel := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(rotated.Version), nil)
	if recDel.Code != http.StatusConflict || !strings.Contains(recDel.Body.String(), "resource_in_use") {
		t.Fatalf("bound delete status=%d body=%s", recDel.Code, recDel.Body.String())
	}
}

func TestTPIMP0062OCIValidationAndPTUEndpoints(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 OCI Org", "tp62-oci-proj")
	upstream := tp62Upstream(t, nil)
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, "")

	// Malformed OCI payload -> 400 invalid_oci_registry_auth at create.
	recBad := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name": "oci-bad", "secret_kind": "OCI_REGISTRY_AUTH", "secret_value": "not-json",
	})
	if recBad.Code != http.StatusBadRequest || !strings.Contains(recBad.Body.String(), "invalid_oci_registry_auth") {
		t.Fatalf("bad OCI create status=%d body=%s", recBad.Code, recBad.Body.String())
	}
	// Project-scoped OCI -> 400 (must be organization-scoped).
	recProj := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name": "oci-proj", "secret_kind": "OCI_REGISTRY_AUTH", "project_id": boot.ProjectID,
		"secret_value": `{"username":"robot","password":"s3cret"}`,
	})
	if recProj.Code != http.StatusBadRequest || !strings.Contains(recProj.Body.String(), "invalid_oci_registry_auth") {
		t.Fatalf("project OCI status=%d body=%s", recProj.Code, recProj.Body.String())
	}
	// Valid org-scoped OCI seals.
	recOCI := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name": "oci-ok", "secret_kind": "OCI_REGISTRY_AUTH",
		"secret_value": `{"username":"robot","password":"s3cret"}`,
	})
	if recOCI.Code != http.StatusCreated && recOCI.Code != http.StatusOK {
		t.Fatalf("valid OCI status=%d body=%s", recOCI.Code, recOCI.Body.String())
	}

	// Probe-activate the connection so deployments may bind to it.
	recActivate := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recActivate.Code != http.StatusOK {
		t.Fatalf("activate probe status=%d body=%s", recActivate.Code, recActivate.Body.String())
	}
	recConnNow := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/connections", ownerCookie, "", "", nil)
	if recConnNow.Code != http.StatusOK {
		t.Fatalf("reload connection status=%d body=%s", recConnNow.Code, recConnNow.Body.String())
	}
	var connListNow struct {
		Data []providerConnectionDTO `json:"data"`
	}
	mustDecodeJSON(t, recConnNow.Body.Bytes(), &connListNow)
	for _, c := range connListNow.Data {
		if c.ID == conn.ID {
			conn = c
		}
	}

	// Deployment for PTU + delete-guard coverage.
	recMod := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "tp62-model", "display_name": "TP62", "context_window": 128000,
		"max_output_tokens": 16384, "assurance_tier": "VERIFIED",
		"capabilities": map[string]any{"streaming": true},
	})
	if recMod.Code != http.StatusCreated {
		t.Fatalf("create model status=%d body=%s", recMod.Code, recMod.Body.String())
	}
	var mod logicalModelDTO
	mustDecodeJSON(t, recMod.Body.Bytes(), &mod)
	recDep := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments", ownerCookie, boot.CSRFToken, "", map[string]any{
		"env_id": boot.EnvID, "logical_model_id": mod.ID, "connection_id": conn.ID,
		"upstream_model_name": "tp62-model", "data_region": "ON_PREM",
		"rate_card": map[string]any{"input_token_nano_usd": 150, "output_token_nano_usd": 600},
	})
	if recDep.Code != http.StatusCreated {
		t.Fatalf("create deployment status=%d body=%s", recDep.Code, recDep.Body.String())
	}
	var dep modelDeploymentDTO
	mustDecodeJSON(t, recDep.Body.Bytes(), &dep)

	// AC-014-03: DELETE with a bound deployment -> 409 resource_in_use
	// naming the dependent deployment.
	recDelConn := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/connections/"+conn.ID, ownerCookie, boot.CSRFToken, FormatETag(conn.Version), nil)
	if recDelConn.Code != http.StatusConflict || !strings.Contains(recDelConn.Body.String(), "resource_in_use") || !strings.Contains(recDelConn.Body.String(), dep.ID) {
		t.Fatalf("delete-guarded connection status=%d body=%s", recDelConn.Code, recDelConn.Body.String())
	}

	// PTU upsert/read/update/delete rides PATCH deployment (FEAT-016).
	depPath := "/admin/v1/deployments/" + dep.ID
	patchPTU := func(etag string, ptu any) *httptest.ResponseRecorder {
		return h.doAuthedCookie(t, http.MethodPatch, depPath, ownerCookie, boot.CSRFToken, etag, map[string]any{"ptu": ptu})
	}
	recPTU := patchPTU(FormatETag(dep.Version), map[string]any{
		"committed_tpm": 100000, "committed_rpm": 10000,
		"hourly_commitment_micros": 2500, "hourly_commitment_pico_rem": 123456,
		"soft_spillover_utilization_pct": 90, "priority_headroom_pct": 10,
	})
	if recPTU.Code != http.StatusOK {
		t.Fatalf("PTU create status=%d body=%s", recPTU.Code, recPTU.Body.String())
	}
	mustDecodeJSON(t, recPTU.Body.Bytes(), &dep)
	if dep.Ptu == nil || dep.Ptu.Version != 1 || dep.Ptu.CommittedTPM != 100000 || dep.Ptu.HourlyCommitmentPicos != "2500123456" {
		t.Fatalf("PTU created = %+v body=%s", dep.Ptu, recPTU.Body.String())
	}
	// Invalid commitment -> 422 invalid_ptu_commitment (no partial writes).
	recPTUBad := patchPTU(FormatETag(dep.Version), map[string]any{
		"committed_tpm": 1000, "soft_spillover_utilization_pct": 0,
	})
	if recPTUBad.Code != http.StatusUnprocessableEntity || !strings.Contains(recPTUBad.Body.String(), "invalid_ptu_commitment") {
		t.Fatalf("PTU invalid status=%d body=%s", recPTUBad.Code, recPTUBad.Body.String())
	}
	// CAS update via the fresh deployment version.
	recPTUUpd := patchPTU(FormatETag(dep.Version), map[string]any{
		"committed_tpm": 150000, "committed_rpm": 12000,
		"soft_spillover_utilization_pct": 85, "disallow_payg_spillover": true,
	})
	if recPTUUpd.Code != http.StatusOK {
		t.Fatalf("PTU update status=%d body=%s", recPTUUpd.Code, recPTUUpd.Body.String())
	}
	mustDecodeJSON(t, recPTUUpd.Body.Bytes(), &dep)
	if dep.Ptu == nil || dep.Ptu.Version != 2 || !dep.Ptu.DisallowPaygSpillover {
		t.Fatalf("PTU updated = %+v", dep.Ptu)
	}
	// ptu:null deletes the commitment; the deployment then carries none.
	recPTUDel := patchPTU(FormatETag(dep.Version), nil)
	if recPTUDel.Code != http.StatusOK {
		t.Fatalf("PTU delete status=%d body=%s", recPTUDel.Code, recPTUDel.Body.String())
	}
	dep.Ptu = nil // fresh decode: absent ptu must not retain the prior value
	mustDecodeJSON(t, recPTUDel.Body.Bytes(), &dep)
	if dep.Ptu != nil {
		t.Fatalf("PTU must be absent after delete, got %+v", dep.Ptu)
	}
}

// --- Security Auditor remediation round on 897ba161 (F1-F3 + should-fix) ---

// F1: an invalid auth_mode on the atomic-onboard path must not seal (and
// orphan) the secret — validation happens before SealSecret, so both the
// secret and connection tables stay empty.
func TestTPIMP0062OnboardInvalidAuthModeLeavesNoOrphan(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 F1 Org", "tp62-f1-proj")
	upstream := tp62Upstream(t, nil)
	u, _ := url.Parse(upstream.URL)
	_ = seedLocalOpenAIAdapter(t, h, u.Hostname())

	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":             "onboard-bad-auth",
		"template_slug":    "openai",
		"endpoint_url":     upstream.URL,
		"data_region":      "US",
		"secret_name":      "orphan-key",
		"secret_kind":      "API_KEY",
		"secret_value":     "sk-orphan-check",
		"auth_mode":        "BOGUS_MODE",
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_auth_mode") {
		t.Fatalf("invalid auth_mode onboard status=%d body=%s", rec.Code, rec.Body.String())
	}
	recSecs := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets", ownerCookie, "", "", nil)
	var secList struct {
		Data []secretMetadataDTO `json:"data"`
	}
	mustDecodeJSON(t, recSecs.Body.Bytes(), &secList)
	if len(secList.Data) != 0 {
		t.Fatalf("invalid auth_mode must leave 0 secrets (no sealed orphan), found %d", len(secList.Data))
	}
	recConns := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/connections", ownerCookie, "", "", nil)
	var connList struct {
		Data []providerConnectionDTO `json:"data"`
	}
	mustDecodeJSON(t, recConns.Body.Bytes(), &connList)
	if len(connList.Data) != 0 {
		t.Fatalf("invalid auth_mode must leave 0 connections, found %d", len(connList.Data))
	}
}

// F2: when a bound ACTIVE connection cannot be loaded (non-NotFound
// error), rotation verification must abort fail-closed (503) instead of
// silently skipping the consumer and committing.
func TestTPIMP0062RotationConsumerLoadFailureFailsClosed(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 F2 Org", "tp62-f2-proj")
	upstream := tp62Upstream(t, map[string]bool{"stored-v1": true, "candidate-good": true})
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())

	secret := tp62CreateSecret(t, h, ownerCookie, boot.CSRFToken, "f2-key", "stored-v1")
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, secret.CredentialID)
	recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recTest.Code != http.StatusOK {
		t.Fatalf("activate probe status=%d body=%s", recTest.Code, recTest.Body.String())
	}

	// Force a non-NotFound load failure for the bound connection
	// (valid JSON, wrong shape: strict slice decode rejects it).
	ctx := context.Background()
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE provider_connections SET allowed_cidrs_json = '{"corrupt":true}' WHERE id = ?`, conn.ID); err != nil {
		t.Fatalf("corrupt connection row: %v", err)
	}
	rec := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), map[string]any{
		"secret_value": "candidate-good", "verify_bound_connections": true,
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("load-failure rotation must abort 503 fail-closed, got %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE provider_connections SET allowed_cidrs_json = '["127.0.0.1/32"]' WHERE id = ?`, conn.ID); err != nil {
		t.Fatalf("restore connection row: %v", err)
	}
	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets", ownerCookie, "", "", nil)
	var secList struct {
		Data []secretMetadataDTO `json:"data"`
	}
	mustDecodeJSON(t, recList.Body.Bytes(), &secList)
	if len(secList.Data) != 1 || secList.Data[0].Version != secret.Version {
		t.Fatalf("version must stay %d after load-failure abort, got %+v", secret.Version, secList.Data)
	}
}

// Should-fix: audience mutation must be rejected while
// verify_bound_connections is set (probes attest the stored audience).
func TestTPIMP0062RotationRejectsAudienceMutationWithVerify(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Aud Org", "tp62-aud-proj")
	upstream := tp62Upstream(t, map[string]bool{"stored-v1": true, "candidate-good": true})
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	secret := tp62CreateSecret(t, h, ownerCookie, boot.CSRFToken, "aud-key", "stored-v1")
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, secret.CredentialID)
	recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recTest.Code != http.StatusOK {
		t.Fatalf("activate probe status=%d body=%s", recTest.Code, recTest.Body.String())
	}

	for name, extra := range map[string]map[string]any{
		"bound_audience":       {"bound_audience": "https://api.example.com"},
		"clear_bound_audience": {"clear_bound_audience": true},
	} {
		body := map[string]any{"secret_value": "candidate-good", "verify_bound_connections": true}
		for k, v := range extra {
			body[k] = v
		}
		rec := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s with verify must be 400, got %d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets", ownerCookie, "", "", nil)
	var secList struct {
		Data []secretMetadataDTO `json:"data"`
	}
	mustDecodeJSON(t, recList.Body.Bytes(), &secList)
	if len(secList.Data) != 1 || secList.Data[0].Version != secret.Version {
		t.Fatalf("version must stay %d after rejected audience mutations, got %+v", secret.Version, secList.Data)
	}
}

// Should-fix: the probe rate limiter is charged per probed connection,
// not once per rotation request covering the whole consumer loop.
func TestTPIMP0062RotationRateLimitPerProbedConnection(t *testing.T) {
	t.Parallel()
	// Budget 3: two activation probes consume 2; a whole-loop single
	// token (old behavior) would fit the rotation, per-connection
	// charging (2 consumers) must exceed the budget on the second probe.
	h := newPart2TestHarness(t, 3)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 RL Org", "tp62-rl-proj")
	upstream := tp62Upstream(t, map[string]bool{"stored-v1": true, "candidate-good": true})
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	secret := tp62CreateSecret(t, h, ownerCookie, boot.CSRFToken, "rl-key", "stored-v1")
	for i := 0; i < 2; i++ {
		body := map[string]any{
			"name": "tp62-rl-conn", "adapter_id": adpID, "billing_mode": "SELF_HOSTED_INFRA",
			"endpoint_url": upstream.URL, "data_region": "ON_PREM",
			"allow_private_ip": true, "allowed_cidrs": []string{"127.0.0.1/32"},
			"secret_bindings": map[string]any{"api_key": secret.CredentialID},
		}
		if i == 1 {
			body["name"] = "tp62-rl-conn-2"
		}
		rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create rl connection %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
		var conn providerConnectionDTO
		mustDecodeJSON(t, rec.Body.Bytes(), &conn)
		recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
		if recTest.Code != http.StatusOK {
			t.Fatalf("activate rl connection %d status=%d body=%s", i, recTest.Code, recTest.Body.String())
		}
	}

	rec := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), map[string]any{
		"secret_value": "candidate-good", "verify_bound_connections": true,
	})
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "probe_rate_limited") {
		t.Fatalf("per-connection charging must 429 on the second consumer, got %d body=%s", rec.Code, rec.Body.String())
	}
	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets", ownerCookie, "", "", nil)
	var secList struct {
		Data []secretMetadataDTO `json:"data"`
	}
	mustDecodeJSON(t, recList.Body.Bytes(), &secList)
	if len(secList.Data) != 1 || secList.Data[0].Version != secret.Version {
		t.Fatalf("version must stay %d after rate-limited rotation, got %+v", secret.Version, secList.Data)
	}
}

// Info: an SSRF abort inside rotation verification emits the
// rotation_aborted audit event like the other abort paths.
func TestTPIMP0062RotationSSRFAbortAudits(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 SSRF Org", "tp62-ssrf-proj")
	upstream := tp62Upstream(t, map[string]bool{"stored-v1": true, "candidate-good": true})
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	secret := tp62CreateSecret(t, h, ownerCookie, boot.CSRFToken, "ssrf-key", "stored-v1")
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, secret.CredentialID)
	recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recTest.Code != http.StatusOK {
		t.Fatalf("activate probe status=%d body=%s", recTest.Code, recTest.Body.String())
	}
	ctx := context.Background()
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE provider_connections SET endpoint_base_url = 'http://169.254.169.254/latest' WHERE id = ?`, conn.ID); err != nil {
		t.Fatalf("retarget connection to metadata IP: %v", err)
	}
	rec := h.doAuthedCookie(t, http.MethodPut, "/admin/v1/secrets/"+secret.CredentialID, ownerCookie, boot.CSRFToken, FormatETag(secret.Version), map[string]any{
		"secret_value": "candidate-good", "verify_bound_connections": true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("SSRF rotation abort status=%d body=%s", rec.Code, rec.Body.String())
	}
	var audits int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE org_id = ? AND event_type = 'secret_credential.rotation_aborted' AND target_id = ?`, boot.OrgID, secret.CredentialID).Scan(&audits); err != nil {
		t.Fatalf("count rotation_aborted audits: %v", err)
	}
	if audits != 1 {
		t.Fatalf("SSRF abort must emit exactly one rotation_aborted audit, got %d", audits)
	}
}

// Should-fix: narrow CIDR consent parses CIDRs; unparsable entries do
// not count as consent.
func TestTPIMP0062NarrowCIDRConsentParsing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		allow bool
		cidrs []string
		want  bool
	}{
		{true, []string{"not-a-cidr"}, false},
		{true, []string{"10.0.0.0/8"}, true},
		{true, []string{"0.0.0.0/0"}, false},
		{true, []string{"::/0"}, false},
		{true, []string{"garbage", "127.0.0.1/32"}, true},
		{false, []string{"127.0.0.1/32"}, false},
		{true, nil, false},
	}
	for _, tc := range cases {
		if got := narrowCIDRConsent(tc.allow, tc.cidrs); got != tc.want {
			t.Fatalf("narrowCIDRConsent(%v, %q) = %v, want %v", tc.allow, tc.cidrs, got, tc.want)
		}
	}
}

// F3: force_detach on retire deletes route targets, so it requires
// ModelWrite deployment-scope authorization for every dependent
// deployment — a project-A ConnectionWrite principal must not detach
// routes belonging to a project-B deployment sharing the connection.
func TestTPIMP0062ForceDetachRequiresDeploymentScope(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	ctx := context.Background()
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 F3 Org", "tp62-f3-proj-a")

	// Project B + its environment (the dependent deployment lives there).
	recPB := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/projects", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "tp62-f3-proj-b", "name": "Project B",
	})
	if recPB.Code != http.StatusCreated {
		t.Fatalf("create proj-b: %d %s", recPB.Code, recPB.Body.String())
	}
	var projB projectDTO
	mustDecodeJSON(t, recPB.Body.Bytes(), &projB)
	recEnvB := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/projects/"+projB.ID+"/environments", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "staging", "name": "Staging",
	})
	if recEnvB.Code != http.StatusCreated {
		t.Fatalf("create env-b: %d %s", recEnvB.Code, recEnvB.Body.String())
	}
	var envB environmentDTO
	mustDecodeJSON(t, recEnvB.Body.Bytes(), &envB)

	upstream := tp62Upstream(t, nil)
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	// Project-scoped connections require a signed adapter version
	// (org trust policy; same fixture step as the part2 route tests).
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE extension_versions SET signing_key_fingerprint = ? WHERE package_id = 'tanpopo.local_openai'`, trust.PublicKeyFingerprint(h.rootPub)); err != nil {
		t.Fatalf("sign seeded local adapter: %v", err)
	}

	// Connection owned by project A.
	recConn := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name": "tp62-f3-conn", "project_id": boot.ProjectID, "adapter_id": adpID,
		"billing_mode": "COMMERCIAL_API", "endpoint_url": upstream.URL, "data_region": "US",
		"allow_private_ip": true, "allowed_cidrs": []string{"127.0.0.1/32"},
	})
	if recConn.Code != http.StatusCreated {
		t.Fatalf("create f3 connection: %d %s", recConn.Code, recConn.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, recConn.Body.Bytes(), &conn)

	recMod := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "tp62-f3-model", "display_name": "TP62 F3", "context_window": 128000,
		"max_output_tokens": 16384, "assurance_tier": "VERIFIED",
		"capabilities": map[string]any{"streaming": true},
	})
	if recMod.Code != http.StatusCreated {
		t.Fatalf("create model: %d %s", recMod.Code, recMod.Body.String())
	}
	var mod logicalModelDTO
	mustDecodeJSON(t, recMod.Body.Bytes(), &mod)

	// Fixture: project-B deployment on the project-A connection + a
	// route target binding them (direct rows; the handler gate under
	// test is the lifecycle authorization, not fixture creation APIs).
	now := h.fk.Now().UTC().UnixMilli()
	const depF3ID = "dep_tp62_f3_01"
	const routeF3ID = "rte_tp62_f3_01"
	pricingJSON := `{"env_id":"` + envB.ID + `","input_token_nano_usd":1,"output_token_nano_usd":1}`
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO model_deployments (
			id, org_id, connection_id, logical_model_id, upstream_model_name,
			pricing_nano_usd_json, state, connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms,
			version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, 'tp62-f3-model', ?, 'ACTIVE_HEALTHY', 5000, 30000, 15000, 1, ?, ?)`,
		depF3ID, boot.OrgID, conn.ID, mod.ID, pricingJSON, now, now,
	); err != nil {
		t.Fatalf("insert dep fixture: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO route_policies (id, org_id, project_id, env_id, route_slug, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, 'tp62-f3-route', 1, ?, ?)`,
		routeF3ID, boot.OrgID, projB.ID, envB.ID, now, now,
	); err != nil {
		t.Fatalf("insert route fixture: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight)
		VALUES (?, ?, ?, 1, 100)`,
		boot.OrgID, routeF3ID, depF3ID,
	); err != nil {
		t.Fatalf("insert route target fixture: %v", err)
	}

	// Owner disables the connection (retire requires DISABLED).
	lifecycle := "/admin/v1/connections/" + conn.ID + "/lifecycle"
	recDis := h.doAuthedCookie(t, http.MethodPost, lifecycle, ownerCookie, boot.CSRFToken, FormatETag(conn.Version), map[string]any{"action": "disable"})
	if recDis.Code != http.StatusOK {
		t.Fatalf("owner disable: %d %s", recDis.Code, recDis.Body.String())
	}
	var disabled providerConnectionDTO
	mustDecodeJSON(t, recDis.Body.Bytes(), &disabled)

	// TEAM_ADMIN scoped to project A holds ConnectionWrite (and
	// ModelWrite) in A only — force_detach must still be denied because
	// the dependent deployment belongs to project B.
	teamATok := "tok_tp62_f3_team_a"
	h.registerBearerToken(teamATok, &rbac.Actor{
		PrincipalID:     "pri_tp62_f3_a",
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeProject, ScopeID: boot.ProjectID, RoleName: rbac.RoleTeamAdmin}},
	})
	recDeny := h.doBearer(t, http.MethodPost, lifecycle, teamATok, FormatETag(disabled.Version), map[string]any{
		"action": "retire", "force_detach": true,
	})
	if recDeny.Code != http.StatusForbidden && recDeny.Code != http.StatusNotFound {
		t.Fatalf("cross-project force_detach must be denied 403/404, got %d body=%s", recDeny.Code, recDeny.Body.String())
	}
	var targets int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM route_targets WHERE org_id = ? AND deployment_id = ?`, boot.OrgID, depF3ID).Scan(&targets); err != nil {
		t.Fatalf("count route targets after deny: %v", err)
	}
	if targets != 1 {
		t.Fatalf("denied force_detach must leave route target intact, found %d", targets)
	}
	recConnNow := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/connections", ownerCookie, "", "", nil)
	var connList struct {
		Data []providerConnectionDTO `json:"data"`
	}
	mustDecodeJSON(t, recConnNow.Body.Bytes(), &connList)
	for _, c := range connList.Data {
		if c.ID == conn.ID && c.State == "RETIRED" {
			t.Fatal("denied force_detach must not retire the connection")
		}
	}

	// Owner (org-wide) force_detach succeeds and removes the target.
	recRetire := h.doAuthedCookie(t, http.MethodPost, lifecycle, ownerCookie, boot.CSRFToken, FormatETag(disabled.Version), map[string]any{
		"action": "retire", "force_detach": true,
	})
	if recRetire.Code != http.StatusOK {
		t.Fatalf("owner force_detach retire: %d %s", recRetire.Code, recRetire.Body.String())
	}
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM route_targets WHERE org_id = ? AND deployment_id = ?`, boot.OrgID, depF3ID).Scan(&targets); err != nil {
		t.Fatalf("count route targets after owner retire: %v", err)
	}
	if targets != 0 {
		t.Fatalf("owner force_detach must delete route targets, found %d remaining", targets)
	}
}

// Info: a PTU mutation must not survive a failed delegated deployment
// PATCH — the wrapper restores the prior PTU state (compensation).
func TestTPIMP0062PTUCompensatedWhenDeploymentPatchFails(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 PTU Org", "tp62-ptu-proj")
	upstream := tp62Upstream(t, nil)
	u, _ := url.Parse(upstream.URL)
	adpID := seedLocalOpenAIAdapter(t, h, u.Hostname())
	conn := tp62CreateConnection(t, h, ownerCookie, boot.CSRFToken, adpID, upstream.URL, "")

	recActivate := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recActivate.Code != http.StatusOK {
		t.Fatalf("activate probe status=%d body=%s", recActivate.Code, recActivate.Body.String())
	}
	recMod := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "tp62-ptu-model", "display_name": "TP62 PTU", "context_window": 128000,
		"max_output_tokens": 16384, "assurance_tier": "VERIFIED",
		"capabilities": map[string]any{"streaming": true},
	})
	if recMod.Code != http.StatusCreated {
		t.Fatalf("create model status=%d body=%s", recMod.Code, recMod.Body.String())
	}
	var mod logicalModelDTO
	mustDecodeJSON(t, recMod.Body.Bytes(), &mod)
	recDep := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments", ownerCookie, boot.CSRFToken, "", map[string]any{
		"env_id": boot.EnvID, "logical_model_id": mod.ID, "connection_id": conn.ID,
		"upstream_model_name": "tp62-ptu-model", "data_region": "ON_PREM",
		"rate_card": map[string]any{"input_token_nano_usd": 150, "output_token_nano_usd": 600},
	})
	if recDep.Code != http.StatusCreated {
		t.Fatalf("create deployment status=%d body=%s", recDep.Code, recDep.Body.String())
	}
	var dep modelDeploymentDTO
	mustDecodeJSON(t, recDep.Body.Bytes(), &dep)

	ptuBody := map[string]any{
		"ptu": map[string]any{
			"committed_tpm": 100000, "committed_rpm": 10000,
			"hourly_commitment_micros": 2500, "hourly_commitment_pico_rem": 123456,
			"soft_spillover_utilization_pct": 90, "priority_headroom_pct": 10,
		},
	}
	// Failing delegated PATCH (invalid deployment state): PTU must not stick.
	badBody := map[string]any{"ptu": ptuBody["ptu"], "state": "BOGUS_STATE"}
	recBad := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/deployments/"+dep.ID, ownerCookie, boot.CSRFToken, FormatETag(dep.Version), badBody)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad deployment patch status=%d body=%s", recBad.Code, recBad.Body.String())
	}
	recGet := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/deployments?env_id="+boot.EnvID, ownerCookie, "", "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("reload deployments status=%d body=%s", recGet.Code, recGet.Body.String())
	}
	var depList struct {
		Data []modelDeploymentDTO `json:"data"`
	}
	mustDecodeJSON(t, recGet.Body.Bytes(), &depList)
	var after modelDeploymentDTO
	foundAfter := false
	for _, row := range depList.Data {
		if row.ID == dep.ID {
			after = row
			foundAfter = true
		}
	}
	if !foundAfter {
		t.Fatalf("deployment %s missing from list reload: %s", dep.ID, recGet.Body.String())
	}
	if after.Ptu != nil {
		t.Fatalf("PTU must be compensated away after failed PATCH, got %+v", after.Ptu)
	}
	if after.Version != dep.Version {
		t.Fatalf("deployment version must stay %d after failed PATCH, got %d", dep.Version, after.Version)
	}

	// The same PTU upsert succeeds when the delegated PATCH succeeds.
	recGood := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/deployments/"+dep.ID, ownerCookie, boot.CSRFToken, FormatETag(dep.Version), ptuBody)
	if recGood.Code != http.StatusOK {
		t.Fatalf("good PTU patch status=%d body=%s", recGood.Code, recGood.Body.String())
	}
	var good modelDeploymentDTO
	mustDecodeJSON(t, recGood.Body.Bytes(), &good)
	if good.Ptu == nil || good.Ptu.CommittedTPM != 100000 {
		t.Fatalf("PTU must be present after successful PATCH, got %+v body=%s", good.Ptu, recGood.Body.String())
	}

	// CR R1 exact case: valid PTU plus idle_chunk_timeout_ms below the
	// delegate minimum returns 400 and leaves the prior commitment
	// unchanged (compensation restores it, it does not delete it).
	recIdle := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/deployments/"+dep.ID, ownerCookie, boot.CSRFToken, FormatETag(good.Version), map[string]any{
		"ptu": map[string]any{
			"committed_tpm": 200000, "committed_rpm": 10000,
			"hourly_commitment_micros": 2500, "hourly_commitment_pico_rem": 123456,
			"soft_spillover_utilization_pct": 90, "priority_headroom_pct": 10,
		},
		"idle_chunk_timeout_ms": 10,
	})
	if recIdle.Code != http.StatusBadRequest {
		t.Fatalf("idle-timeout PTU patch status=%d body=%s", recIdle.Code, recIdle.Body.String())
	}
	recGet2 := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/deployments?env_id="+boot.EnvID, ownerCookie, "", "", nil)
	if recGet2.Code != http.StatusOK {
		t.Fatalf("reload deployments after idle rejection status=%d body=%s", recGet2.Code, recGet2.Body.String())
	}
	var depList2 struct {
		Data []modelDeploymentDTO `json:"data"`
	}
	mustDecodeJSON(t, recGet2.Body.Bytes(), &depList2)
	restored := false
	for _, row := range depList2.Data {
		if row.ID == dep.ID {
			restored = row.Ptu != nil && row.Ptu.CommittedTPM == 100000
			if row.Version != good.Version {
				t.Fatalf("deployment version must stay %d after idle rejection, got %d", good.Version, row.Version)
			}
		}
	}
	if !restored {
		t.Fatalf("prior PTU commitment (100000 TPM) must be restored after idle-timeout rejection, list=%s", recGet2.Body.String())
	}
}

// CR/QA optional: usage chargeback grouped by capacity_tier separates
// PROVISIONED vs PAYG_SPILLOVER cost lines (BR-016-02).
func TestTPIMP0062UsageSummaryGroupByCapacityTier(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Tier Org", "tp62-tier-proj")
	ctx := context.Background()
	now := h.fk.Now().UTC().UnixMilli()
	rows := []struct {
		id     string
		tier   any
		micros int64
	}{
		{"stl_tier_prov", "PROVISIONED", 1200},
		{"stl_tier_payg", "PAYG_SPILLOVER", 300},
		// The column is NOT NULL with a named-tier CHECK domain, so
		// plain PAYG settlements form their own separated line.
		{"stl_tier_none", "PAYG", 50},
	}
	for _, row := range rows {
		if _, err := h.st.RawDB().ExecContext(ctx, `
			INSERT INTO usage_settlements (
				id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id,
				plane, logical_model_slug, billing_mode, usage_accuracy, total_cost_micros, capacity_tier
			) VALUES (?, ?, ?, ?, ?, ?, 'vk_tier', 'PROVIDER', 'gpt-4o', 'COMMERCIAL_API', 'EXACT', ?, ?)`,
			row.id, now, "req_"+row.id, boot.OrgID, boot.ProjectID, boot.EnvID, row.micros, row.tier,
		); err != nil {
			t.Fatalf("insert settlement %s: %v", row.id, err)
		}
	}

	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/usage/summary?group_by=capacity_tier", ownerCookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("usage summary capacity_tier status=%d body=%s", rec.Code, rec.Body.String())
	}
	var summary struct {
		Data []usageChargebackRowDTO `json:"data"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &summary)
	if len(summary.Data) != 3 {
		t.Fatalf("expected 3 capacity-tier rows, got %+v body=%s", summary.Data, rec.Body.String())
	}
	wantExact := map[string]int64{"PROVISIONED": 1200, "PAYG_SPILLOVER": 300, "PAYG": 50}
	for _, row := range summary.Data {
		want, ok := wantExact[row.GroupKey]
		if !ok {
			t.Fatalf("unexpected capacity tier group %q in %+v", row.GroupKey, summary.Data)
		}
		if row.GroupID != row.GroupKey {
			t.Fatalf("tier %q group_id=%q must equal group key", row.GroupKey, row.GroupID)
		}
		if row.ExactMicroUSD != want || row.ExactRequestCount != 1 {
			t.Fatalf("tier %q exact=%d/%d, want %d/1 (rows %+v)", row.GroupKey, row.ExactMicroUSD, row.ExactRequestCount, want, summary.Data)
		}
		delete(wantExact, row.GroupKey)
	}
	if len(wantExact) != 0 {
		t.Fatalf("missing capacity tier rows: %v (got %+v)", wantExact, summary.Data)
	}
}
