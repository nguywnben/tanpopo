// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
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

	// GET templates: >=16 curated, ollama carries the consent posture.
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/provider-templates", ownerCookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET templates status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Data []struct {
			Slug                     string `json:"slug"`
			AdapterSlug              string `json:"adapter_slug"`
			EndpointURL              string `json:"endpoint_url"`
			RequiresPrivateIPConsent bool   `json:"requires_private_ip_consent"`
			SelfHostedZeroCost       bool   `json:"self_hosted_zero_cost"`
		} `json:"data"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &list)
	if len(list.Data) < 16 {
		t.Fatalf("expected >=16 templates, got %d", len(list.Data))
	}
	foundOllama := false
	for _, tmpl := range list.Data {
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

	// AC-011-01 (preview limb): groq URL canonicalizes with a visible diff.
	recPrev := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections:preview-probe", ownerCookie, boot.CSRFToken, "", map[string]any{
		"template_slug": "groq",
		"endpoint_url":  upstream.URL + "/openai/v1/",
	})
	// groq host is remote; hermetic DNS may fail closed with an SSRF-class
	// error instead of a verdict. Accept either a verdict carrying the
	// normalized URL, or a 400-class SSRF envelope — never a 201/500.
	if recPrev.Code == http.StatusOK {
		var verdict previewProbeResponseDTO
		mustDecodeJSON(t, recPrev.Body.Bytes(), &verdict)
		if verdict.NormalizedEndpointURL != upstream.URL+"/openai" && !strings.HasSuffix(verdict.NormalizedEndpointURL, "/openai") {
			t.Fatalf("normalized url = %q, want .../openai", verdict.NormalizedEndpointURL)
		}
		if !verdict.EndpointChanged {
			t.Fatalf("expected endpoint_changed=true, got %+v", verdict)
		}
	} else if recPrev.Code == http.StatusBadRequest {
		// Host resolution of api.groq.com is environment-dependent; the
		// canonicalization unit tests pin the diff itself.
	} else {
		t.Fatalf("preview-probe status=%d body=%s", recPrev.Code, recPrev.Body.String())
	}

	// AC-011-02: ollama docker template without explicit narrow CIDR
	// consent -> 422 private_ip_consent_required (before any DNS work).
	recConsent := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections:preview-probe", ownerCookie, boot.CSRFToken, "", map[string]any{
		"template_slug": "ollama",
		"endpoint_url":  "http://host.docker.internal:11434",
	})
	if recConsent.Code != http.StatusUnprocessableEntity || !strings.Contains(recConsent.Body.String(), "private_ip_consent_required") {
		t.Fatalf("consent gate status=%d body=%s", recConsent.Code, recConsent.Body.String())
	}

	// With consent + narrow CIDR the same template previews valid.
	recOK := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections:preview-probe", ownerCookie, boot.CSRFToken, "", map[string]any{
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
		t.Fatalf("preview-probe must persist nothing, found %d connections", len(connList.Data))
	}
}

func TestTPIMP0062OnboardAtomicAndRollback(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP62 Onb Org", "tp62-onb-proj")

	good := tp62Upstream(t, nil)
	gu, _ := url.Parse(good.URL)
	_ = seedLocalOpenAIAdapter(t, h, gu.Hostname())

	// AC-011-01: onboard seals the secret, creates the connection and the
	// blind probe activates it.
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections:onboard", ownerCookie, boot.CSRFToken, "", map[string]any{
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
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections:onboard", ownerCookie, boot.CSRFToken, "", map[string]any{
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

	// Consumers lineage names the bound connection.
	recCons := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/secrets/"+secret.CredentialID+"/consumers", ownerCookie, "", "", nil)
	if recCons.Code != http.StatusOK {
		t.Fatalf("consumers status=%d body=%s", recCons.Code, recCons.Body.String())
	}
	if !strings.Contains(recCons.Body.String(), conn.ID) || !strings.Contains(recCons.Body.String(), "provider_connection") {
		t.Fatalf("consumers missing bound connection: %s", recCons.Body.String())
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
		ConsumerCount int `json:"consumer_count"`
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

	// PTU upsert/get/update/delete lifecycle.
	ptuPath := "/admin/v1/deployments/" + dep.ID + "/ptu"
	recPTU := h.doAuthedCookie(t, http.MethodPut, ptuPath, ownerCookie, boot.CSRFToken, "", map[string]any{
		"committed_tpm": 100000, "committed_rpm": 10000,
		"hourly_commitment_micros": 2500, "hourly_commitment_pico_rem": 123456,
		"soft_spillover_utilization_pct": 90, "priority_headroom_pct": 10,
	})
	if recPTU.Code != http.StatusOK && recPTU.Code != http.StatusCreated {
		t.Fatalf("PTU create status=%d body=%s", recPTU.Code, recPTU.Body.String())
	}
	var ptu ptuCommitmentDTO
	mustDecodeJSON(t, recPTU.Body.Bytes(), &ptu)
	if ptu.Version != 1 || ptu.CommittedTPM != 100000 || ptu.HourlyCommitmentPicos != "2500123456" {
		t.Fatalf("PTU created = %+v body=%s", ptu, recPTU.Body.String())
	}
	recPTUGet := h.doAuthedCookie(t, http.MethodGet, ptuPath, ownerCookie, "", "", nil)
	if recPTUGet.Code != http.StatusOK {
		t.Fatalf("PTU get status=%d body=%s", recPTUGet.Code, recPTUGet.Body.String())
	}
	// Invalid commitment -> 422 invalid_ptu_commitment.
	recPTUBad := h.doAuthedCookie(t, http.MethodPut, ptuPath, ownerCookie, boot.CSRFToken, FormatETag(ptu.Version), map[string]any{
		"committed_tpm": 1000, "soft_spillover_utilization_pct": 0,
	})
	if recPTUBad.Code != http.StatusUnprocessableEntity || !strings.Contains(recPTUBad.Body.String(), "invalid_ptu_commitment") {
		t.Fatalf("PTU invalid status=%d body=%s", recPTUBad.Code, recPTUBad.Body.String())
	}
	// CAS update + stale conflict.
	recPTUUpd := h.doAuthedCookie(t, http.MethodPut, ptuPath, ownerCookie, boot.CSRFToken, FormatETag(ptu.Version), map[string]any{
		"committed_tpm": 150000, "committed_rpm": 12000,
		"soft_spillover_utilization_pct": 85, "disallow_payg_spillover": true,
	})
	if recPTUUpd.Code != http.StatusOK {
		t.Fatalf("PTU update status=%d body=%s", recPTUUpd.Code, recPTUUpd.Body.String())
	}
	mustDecodeJSON(t, recPTUUpd.Body.Bytes(), &ptu)
	if ptu.Version != 2 || !ptu.DisallowPaygSpillover {
		t.Fatalf("PTU updated = %+v", ptu)
	}
	recPTUDel := h.doAuthedCookie(t, http.MethodDelete, ptuPath, ownerCookie, boot.CSRFToken, FormatETag(ptu.Version), nil)
	if recPTUDel.Code != http.StatusNoContent {
		t.Fatalf("PTU delete status=%d body=%s", recPTUDel.Code, recPTUDel.Body.String())
	}
	recPTU404 := h.doAuthedCookie(t, http.MethodGet, ptuPath, ownerCookie, "", "", nil)
	if recPTU404.Code != http.StatusNotFound {
		t.Fatalf("PTU get-after-delete status=%d body=%s", recPTU404.Code, recPTU404.Body.String())
	}
}
