// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/security/vault"
)

func mustCreateSpecializedModel(t *testing.T, h *ingressHarness, slug string, caps map[string]string, pricing snapshot.PricingNanoUSD) {
	t.Helper()
	mustCreateSpecializedModelOnConn(t, h, slug, caps, pricing, h.connID)
}

func mustCreateSpecializedModelOnConn(t *testing.T, h *ingressHarness, slug string, caps map[string]string, pricing snapshot.PricingNanoUSD, connID string) {
	t.Helper()
	// FEAT-008 capability keys accepted through the sanctioned catalog
	// allowlist (repository-path coverage; see TestTPIMP0066CapabilityKeysViaCatalog).
	lm, err := h.catalog.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		OrgID: &h.org.ID, CanonicalSlug: slug, ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096, BaseCapabilities: caps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.catalog.CreateModelDeployment(h.ctx, catalog.CreateModelDeploymentParams{
		OrgID: h.org.ID, ConnectionID: connID, LogicalModelID: lm.ID,
		UpstreamModelName: slug + "-upstream", AssuranceLevel: catalog.AssuranceTested,
		State: catalog.DeployStateActiveHealthy, Pricing: pricing,
		ConnectTimeoutMs: 5000, FirstByteTimeoutMs: 5000, IdleChunkTimeoutMs: 5000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.snapshots.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}
}

// Sanctioned refinement coverage (PAND-104): the three FEAT-008 keys are
// accepted through the catalog repository surface and unknown keys still
// fail validation.
func TestTPIMP0066CapabilityKeysViaCatalog(t *testing.T) {
	h := setupIngressHarness(t, 0)
	if _, err := h.catalog.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		OrgID: &h.org.ID, CanonicalSlug: "acme/spec-all-caps", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{
			"fim_completion": "TESTED", "structured_decisions": "TESTED", "moderation": "TESTED",
		},
	}); err != nil {
		t.Fatalf("FEAT-008 capability keys must validate via catalog: %v", err)
	}
	if _, err := h.catalog.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		OrgID: &h.org.ID, CanonicalSlug: "acme/spec-bogus-cap", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{"definitely_not_a_capability": "TESTED"},
	}); err == nil {
		t.Fatalf("unknown capability key must still be rejected")
	} else if !strings.Contains(err.Error(), "unknown capability key") {
		t.Fatalf("expected unknown-capability rejection, got: %v", err)
	}
}

func readSpecResp(t *testing.T, resp *http.Response) (int, http.Header, []byte) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

func specErrorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("expected JSON error body, got %s", raw)
	}
	errObj, _ := body["error"].(map[string]any)
	code, _ := errObj["code"].(string)
	return code
}

// AC-008-03: FIM against a chat-only model fails 400 capability_unsupported
// pre-egress with 0 upstream calls (never a chat rewrite).
func TestTPIMP0066FIMChatOnlyModelRejected(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	resp := doIngressReq(t, h, http.MethodPost, "/v1/fim/completions", h.vkeyRaw,
		[]byte(`{"model":"acme/chat-1","prompt":"def ","suffix":"pass"}`), nil)
	code, _, raw := readSpecResp(t, resp)
	if code != http.StatusBadRequest || specErrorCode(t, raw) != "capability_unsupported" {
		t.Fatalf("expected 400 capability_unsupported, got %d: %s", code, raw)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("capability rejection must make 0 upstream calls, got %d", got)
	}
}

// Decisions options bounds: missing/empty/65 all 400 invalid_decision_options.
func TestTPIMP0066DecisionsOptionsBounds(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	bodies := []string{
		`{"model":"acme/chat-1","input":"q"}`,
		`{"model":"acme/chat-1","input":"q","options":[]}`,
		`{"model":"acme/chat-1","input":"q","options":[` + strings.Repeat(`"o",`, 65)[:len(strings.Repeat(`"o",`, 65))-1] + `]}`,
	}
	for _, body := range bodies {
		resp := doIngressReq(t, h, http.MethodPost, "/v1/decisions", h.vkeyRaw, []byte(body), nil)
		code, _, raw := readSpecResp(t, resp)
		if code != http.StatusBadRequest || specErrorCode(t, raw) != "invalid_decision_options" {
			t.Fatalf("body %s: expected 400 invalid_decision_options, got %d: %s", body, code, raw)
		}
	}
	// Valid options pass parsing, then capability gate rejects chat-only model.
	resp := doIngressReq(t, h, http.MethodPost, "/v1/decisions", h.vkeyRaw, []byte(`{"model":"acme/chat-1","input":"q","options":["a"]}`), nil)
	code, _, raw := readSpecResp(t, resp)
	if code != http.StatusBadRequest || specErrorCode(t, raw) != "capability_unsupported" {
		t.Fatalf("valid options on chat-only: expected capability_unsupported, got %d: %s", code, raw)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("decisions rejections must make 0 upstream calls, got %d", got)
	}
}

func TestTPIMP0066SpecializedRequestValidation(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	cases := []struct{ path, body string }{
		{"/v1/fim/completions", `{"model":"acme/chat-1","suffix":"x"}`},
		{"/v1/fim/completions", `{"prompt":"x"}`},
		{"/v1/moderations", `{"model":"acme/chat-1"}`},
		{"/v1/moderations", `{"model":"acme/chat-1","input":""}`},
		{"/v1/decisions", `{"model":"acme/chat-1","options":["a"]}`},
	}
	for _, tc := range cases {
		resp := doIngressReq(t, h, http.MethodPost, tc.path, h.vkeyRaw, []byte(tc.body), nil)
		code, _, raw := readSpecResp(t, resp)
		if code != http.StatusBadRequest || specErrorCode(t, raw) != "invalid_request_error" {
			t.Fatalf("%s %s: expected 400 invalid_request_error, got %d: %s", tc.path, tc.body, code, raw)
		}
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("validation rejections must make 0 upstream calls, got %d", got)
	}
}

// BR-008-02: capability-present but unpriced deployment fails closed
// 422 model_pricing_unconfigured pre-egress.
func TestTPIMP0066SpecializedPricingUnconfigured(t *testing.T) {
	h := setupIngressHarness(t, 0)
	mustCreateSpecializedModel(t, h, "acme/fim-unpriced", map[string]string{"fim_completion": "TESTED"}, snapshot.PricingNanoUSD{})
	h.fake.ResetRequests()
	resp := doIngressReq(t, h, http.MethodPost, "/v1/fim/completions", h.vkeyRaw,
		[]byte(`{"model":"acme/fim-unpriced","prompt":"def ","suffix":"pass"}`), nil)
	code, _, raw := readSpecResp(t, resp)
	if code != http.StatusUnprocessableEntity || specErrorCode(t, raw) != "model_pricing_unconfigured" {
		t.Fatalf("expected 422 model_pricing_unconfigured, got %d: %s", code, raw)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("pricing rejection must make 0 upstream calls, got %d", got)
	}
}

// Tier-1 declarative adapters map unknown modalities onto chat-completions;
// the host guard must reject that mapping pre-egress (0 broker dials) even
// for a capable, priced deployment (AC-008-03 no-rewrite invariant).
func TestTPIMP0066SpecializedNoChatRewriteGuard(t *testing.T) {
	h := setupIngressHarness(t, 0)
	mustCreateSpecializedModel(t, h, "acme/fim-priced", map[string]string{"fim_completion": "TESTED"},
		snapshot.PricingNanoUSD{InputPer1MNanoUSD: 1000, OutputPer1MNanoUSD: 2000})
	h.fake.ResetRequests()
	resp := doIngressReq(t, h, http.MethodPost, "/v1/fim/completions", h.vkeyRaw,
		[]byte(`{"model":"acme/fim-priced","prompt":"def ","suffix":"pass"}`), nil)
	code, _, raw := readSpecResp(t, resp)
	if code != http.StatusBadRequest || specErrorCode(t, raw) != "capability_unsupported" {
		t.Fatalf("declarative chat mapping must fail capability_unsupported, got %d: %s", code, raw)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("no-rewrite guard must make 0 upstream calls, got %d", got)
	}
	for _, rec := range h.fake.Requests() {
		if strings.Contains(rec.Path, "chat/completions") {
			t.Fatalf("FIM must never reach chat-completions upstream, got %s", rec.Path)
		}
	}
}

// specStubRuntime is a modality-aware Tier-3 sidecar stub: it honors
// _tanpopo_modality like a first-party Wasm adapter (vllm-llmd/mistral class)
// instead of the declarative chat default.
type specStubRuntime struct{ base string }

func (r *specStubRuntime) BuildValidationProbe(_ context.Context, _ port.ValidationProbeInput) (port.UpstreamHttpSpec, error) {
	return port.UpstreamHttpSpec{Method: http.MethodGet, TargetURL: r.base + "/v1/models"}, nil
}
func (r *specStubRuntime) VerifyValidationResult(_ context.Context, in port.ValidationResultInput) (port.ValidationVerdict, error) {
	return port.ValidationVerdict{Valid: in.HTTPStatus == http.StatusOK}, nil
}
func (r *specStubRuntime) TransformRequest(_ context.Context, in port.TransformRequestInput) (port.UpstreamHttpSpec, error) {
	var cfg map[string]any
	_ = json.Unmarshal([]byte(in.ConfigJSON), &cfg)
	modality, _ := cfg["_tanpopo_modality"].(string)
	path := map[string]string{
		"fim_completion":       "/v1/fim/completions",
		"structured_decisions": "/v1/decisions",
		"moderation":           "/v1/moderations",
	}[modality]
	if path == "" {
		path = "/v1/chat/completions"
	}
	return port.UpstreamHttpSpec{
		Method:      http.MethodPost,
		TargetURL:   r.base + path,
		BodyBytes:   in.NormalizedRequestJSON,
		SafeHeaders: map[string]string{"Content-Type": "application/json"},
		CredentialInjections: []port.CredentialInjectInstruction{{
			SecretSlotName: "api_key", TargetLocation: port.CredentialTargetLocationHeader,
			FieldName: "Authorization", ValuePrefix: "Bearer ",
		}},
	}, nil
}
func (r *specStubRuntime) TransformResponse(_ context.Context, in port.TransformResponseInput) (port.NormalizedInferenceResponse, error) {
	return port.NormalizedInferenceResponse{
		NormalizedResponseJSON: in.RawResponseBody,
		Usage:                  &port.NormalizedUsage{InputTokens: 12, OutputTokens: 4, Accuracy: port.UsageAccuracyExact},
	}, nil
}
func (r *specStubRuntime) TransformStreamChunk(_ context.Context, in port.StreamChunkInput) (port.StreamChunkOutput, error) {
	return port.StreamChunkOutput{NextSessionState: in.SessionState, NormalizedSSEFrames: [][]byte{in.RawUpstreamChunk}, StreamCompleted: in.IsEOF}, nil
}
func (r *specStubRuntime) NormalizeError(_ context.Context, in port.NormalizeErrorInput) (port.CanonicalProviderError, error) {
	return port.CanonicalProviderError{CanonicalCode: "upstream_error", ErrorType: "upstream_error", SanitizedPublicMessage: "upstream failed"}, nil
}
func (r *specStubRuntime) ExtractUsage(_ context.Context, _ port.ExtractUsageInput) (port.NormalizedUsage, error) {
	return port.NormalizedUsage{InputTokens: 12, OutputTokens: 4, Accuracy: port.UsageAccuracyExact}, nil
}
func (r *specStubRuntime) InspectNativeRequest(_ context.Context, _ port.NativeRequestInput) (port.NativeRoutingHints, error) {
	return port.NativeRoutingHints{}, nil
}

// AC-008-01/02 happy paths via a modality-aware adapter stub: FIM sync+stream
// forwards prompt/suffix verbatim (no messages rewrite), decisions forwards
// options, zero-attested moderation settles EXACT (SETTLED_ACTUAL-shaped).
func TestTPIMP0066SpecializedSuccessViaStubRuntime(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()

	var mu sync.Mutex
	var seenPaths []string
	var seenBodies [][]byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seenPaths = append(seenPaths, r.URL.Path)
		seenBodies = append(seenBodies, append([]byte(nil), body...))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/fim/completions":
			if strings.Contains(string(body), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				_, _ = w.Write([]byte("data: {\"id\":\"cmpl-fim\",\"object\":\"text_completion\",\"choices\":[{\"text\":\"return \"}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"cmpl-fim\",\"object\":\"text_completion\",\"choices\":[{\"text\":\"value\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte(`{"id":"cmpl-fim","object":"text_completion","model":"fim-upstream","choices":[{"text":"return value","finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`))
		case "/v1/decisions":
			_, _ = w.Write([]byte(`{"id":"dec_1","model":"dec-upstream","choice":1,"label":"approve"}`))
		case "/v1/moderations":
			_, _ = w.Write([]byte(`{"id":"modr_1","model":"mod-upstream","results":[{"flagged":false,"categories":{"hate":0.001}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unexpected path"}`))
		}
	}))
	t.Cleanup(upstream.Close)

	manifestJSON := `{"apiVersion":"tanpopo.dev/extension/v1alpha1","kind":"ExtensionManifest","metadata":{"id":"@acme/spec-0066","version":"1.0.0","publisher":{"id":"acme","displayName":"Acme"}},"runtime":{"tier":"ISOLATED_SIDECAR_T3","entrypoint":"https://127.0.0.1:8443","sha256":"` + strings.Repeat("a", 64) + `"},"permissions":{"executionTier":"ISOLATED_SIDECAR_T3","secretSlots":["api_key"]}}`
	permsRaw, err := json.Marshal(installer.PermissionSet{
		ExecutionTier: installer.ExecutionTierIsolatedSidecarT3,
		AllowedHosts:  []string{"127.0.0.1"}, AllowPrivateIP: true, SecretSlots: []string{"api_key"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO extension_packages(id,canonical_name,extension_kind,publisher_id,origin_trust_tier,created_at_ms) VALUES(?,?,?,?,?,?)`, []any{"pkg_spec_0066", "@acme/spec-0066", "PROVIDER_ADAPTER", "acme", "official", now}},
		{`INSERT INTO extension_versions(id,package_id,semver,contract_version,core_version_range,execution_tier,bundle_sha256,signature_verified,signing_key_fingerprint,source_uri,manifest_json,created_at_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, []any{"ver_spec_0066", "pkg_spec_0066", "1.0.0", "1.0", ">=0.1.0", installer.ExecutionTierIsolatedSidecarT3, strings.Repeat("a", 64), 1, installer.PublicKeyFingerprint(h.pubPub), "builtin://spec-0066", manifestJSON, now}},
		{`INSERT INTO extension_installations(id,package_id,active_version_id,state,approved_permissions_json,version,created_at_ms,updated_at_ms) VALUES(?,?,?,?,?,?,?,?)`, []any{"inst_spec_0066", "pkg_spec_0066", "ver_spec_0066", "ENABLED_ACTIVE", string(permsRaw), 1, now, now}},
		{`INSERT INTO provider_adapters(id,installation_id,adapter_slug,supported_dialects_json,allowed_hosts_json,version,created_at_ms) VALUES(?,?,?,?,?,?,?)`, []any{"adp_spec_0066", "inst_spec_0066", "acme-spec-0066", `["openai"]`, `["127.0.0.1"]`, 1, now}},
	} {
		if _, err := h.store.RawDB().ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed spec adapter: %v", err)
		}
	}
	secMeta, err := h.vault.SealSecret(ctx, vault.SealSecretParams{
		OrgID: h.org.ID, Name: "spec-0066-key", SecretKind: vault.SecretKindAPIKey, Plaintext: []byte("spec-stub-secret-0066"),
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := h.catalog.CreateProviderConnection(ctx, catalog.CreateProviderConnectionParams{
		OrgID: h.org.ID, AdapterID: "adp_spec_0066", Name: "spec-conn",
		EndpointBaseURL: upstream.URL, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"},
		DataRegion: "US", BillingMode: catalog.BillingModeCommercialAPI, AuthMode: catalog.AuthModeAPIKey,
		SecretBindings: []catalog.SecretBindingInput{{SlotName: "api_key", CredentialID: secMeta.ID, InjectMode: catalog.InjectModeHostBlind}},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, err = h.catalog.TransitionConnectionState(ctx, h.org.ID, conn.ID, catalog.ConnStateValidating, conn.Version, "validate")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.catalog.TransitionConnectionState(ctx, h.org.ID, conn.ID, catalog.ConnStateActive, conn.Version, "activate"); err != nil {
		t.Fatal(err)
	}
	priced := snapshot.PricingNanoUSD{InputPer1MNanoUSD: 1000, OutputPer1MNanoUSD: 2000}
	mustCreateSpecializedModelOnConn(t, h, "acme/fim-stub", map[string]string{"fim_completion": "TESTED"}, priced, conn.ID)
	mustCreateSpecializedModelOnConn(t, h, "acme/dec-stub", map[string]string{"structured_decisions": "TESTED"}, priced, conn.ID)
	mustCreateSpecializedModelOnConn(t, h, "acme/mod-stub", map[string]string{"moderation": "TESTED"}, priced, conn.ID)
	mustCreateSpecializedModelOnConn(t, h, "acme/mod-zero", map[string]string{"moderation": "TESTED"}, snapshot.PricingNanoUSD{}, conn.ID)
	if _, err := h.store.RawDB().ExecContext(ctx, `UPDATE model_deployments SET pricing_nano_usd_json = '{"commercial_zero_rate":true}' WHERE logical_model_id IN (SELECT id FROM logical_models WHERE canonical_slug = 'acme/mod-zero')`); err != nil {
		t.Fatal(err)
	}
	if err := h.snapshots.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	specSrv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots: h.snapshots, Broker: h.broker, Audit: h.audit, PluginsDir: h.pluginsD,
		NowMs:          func() int64 { return h.clk.Now().UnixMilli() },
		SidecarEnabled: true,
		SidecarRuntimeFactory: func(_ context.Context, _ *snapshot.ProviderAdapterView, _ installer.PermissionSet) (port.ProviderRuntime, io.Closer, error) {
			return &specStubRuntime{base: upstream.URL}, io.NopCloser(strings.NewReader("")), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = specSrv.Close(ctx) }()
	srv := httptest.NewServer(specSrv)
	defer srv.Close()

	doSpec := func(path string, body []byte) (int, http.Header, []byte) {
		req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return readSpecResp(t, resp)
	}
	lastSeen := func() (string, string) {
		mu.Lock()
		defer mu.Unlock()
		if len(seenPaths) == 0 {
			return "", ""
		}
		return seenPaths[len(seenPaths)-1], string(seenBodies[len(seenBodies)-1])
	}

	code, hdr, raw := doSpec("/v1/fim/completions", []byte(`{"model":"acme/fim-stub","prompt":"def f(","suffix":"):\n    pass","max_tokens":64}`))
	if code != http.StatusOK {
		t.Fatalf("FIM sync: expected 200, got %d: %s", code, raw)
	}
	if !strings.Contains(string(raw), "return value") {
		t.Fatalf("FIM sync payload missing completion: %s", raw)
	}
	if hdr.Get("X-Tanpopo-Usage-Accuracy") != "EXACT" {
		t.Fatalf("FIM sync: expected EXACT accuracy, got %q", hdr.Get("X-Tanpopo-Usage-Accuracy"))
	}
	if p, b := lastSeen(); p != "/v1/fim/completions" || !strings.Contains(b, `"prompt":"def f("`) || !strings.Contains(b, `"suffix"`) || strings.Contains(b, `"messages"`) {
		t.Fatalf("FIM must forward prompt/suffix verbatim without messages rewrite, got %s %s", p, b)
	}

	code, _, raw = doSpec("/v1/fim/completions", []byte(`{"model":"acme/fim-stub","prompt":"def f(","suffix":"):\n    pass","stream":true}`))
	if code != http.StatusOK || !strings.Contains(string(raw), "return") || !strings.Contains(string(raw), "[DONE]") {
		t.Fatalf("FIM stream: expected SSE chunks + [DONE], got %d: %s", code, raw)
	}
	if _, b := lastSeen(); strings.Contains(b, `"messages"`) {
		t.Fatalf("FIM stream must not rewrite to chat messages: %s", b)
	}

	code, _, raw = doSpec("/v1/decisions", []byte(`{"model":"acme/dec-stub","input":"approve?","options":["reject","approve"],"calibration_temp":0.2}`))
	if code != http.StatusOK || !strings.Contains(string(raw), `"label":"approve"`) {
		t.Fatalf("decisions: expected approve payload, got %d: %s", code, raw)
	}
	if p, b := lastSeen(); p != "/v1/decisions" || !strings.Contains(b, `"options"`) {
		t.Fatalf("decisions upstream mismatch: %s %s", p, b)
	}

	code, hdr, raw = doSpec("/v1/moderations", []byte(`{"model":"acme/mod-zero","input":"hello world"}`))
	if code != http.StatusOK {
		t.Fatalf("zero-rate moderation: expected 200, got %d: %s", code, raw)
	}
	if hdr.Get("X-Tanpopo-Usage-Accuracy") != "EXACT" {
		t.Fatalf("zero-rate moderation must settle EXACT (SETTLED_ACTUAL 0), got %q: %s", hdr.Get("X-Tanpopo-Usage-Accuracy"), raw)
	}
	if p, _ := lastSeen(); p != "/v1/moderations" {
		t.Fatalf("moderation upstream path = %q", p)
	}
}
