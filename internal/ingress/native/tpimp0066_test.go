// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package native_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.uber.org/goleak"

	"github.com/nguywnben/tanpopo/internal/iam/vkey"
)

// tpimp0066AnthropicManifest renders the CT-13 style Anthropic Wasm manifest;
// betaAllowed toggles anthropic-beta in allowedNativeHeaders (FEAT-002 gate).
func tpimp0066AnthropicManifest(t *testing.T, betaAllowed bool) (string, []byte) {
	t.Helper()
	wasmBytes := buildAnthropicNativeTestWasm()
	wasmSum := sha256.Sum256(wasmBytes)
	wasmHex := hex.EncodeToString(wasmSum[:])
	betaLine := `"anthropic-beta"`
	if !betaAllowed {
		betaLine = `"x-beta-denied-sentinel"`
	}
	manifest := `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/anthropic-0066"
  name: "Anthropic 0066 Wasm"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "sandboxed_wasm"
  entrypoint: "dist/adapter.wasm"
  sha256: "` + wasmHex + `"
  quotas:
    maxMemoryMib: 16
    maxCpuMsPerCall: 2000
capabilities:
  - type: "provider_adapter"
    adapterSlug: "anthropic-0066"
    supportedDialects: ["anthropic"]
    allowedNativePaths:
      - "^v1/messages(/count_tokens)?$"
    allowedNativeHeaders:
      - "anthropic-version"
      - ` + betaLine + `
    authMethods:
      - id: "api_key_hdr"
        mode: "host_blind_inject"
        headerName: "x-api-key"
secretSlots:
  - slot: "api_key"
    requiredForAuthMethods: ["api_key_hdr"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:inspect_native_request"
    - "provider:extract_usage"
    - "provider:normalize_error"
`
	return manifest, wasmBytes
}

const tpimp0066GeminiManifest = `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/gemini-0066"
  name: "Gemini 0066 Native"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "declarative"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "gemini-0066"
    supportedDialects: ["gemini"]
    allowedNativePaths:
      - "^v1beta/models/[A-Za-z0-9._-]+:(generateContent|streamGenerateContent|countTokens|embedContent)$"
      - "^v1beta/interactions$"
    authMethods:
      - id: "goog_key"
        mode: "host_blind_inject"
        headerName: "x-goog-api-key"
secretSlots:
  - slot: "api_key"
    requiredForAuthMethods: ["goog_key"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:inspect_native_request"
    - "provider:extract_usage"
adapter:
  slug: "gemini-0066"
  auth:
    - id: "goog_key"
      mode: "host_blind_inject"
      secretSlot: "api_key"
      headerName: "x-goog-api-key"
  usageExtraction:
    inputTokensPath: "usageMetadata.promptTokenCount"
    outputTokensPath: "usageMetadata.candidatesTokenCount"
    cacheReadTokensPath: "usageMetadata.cachedContentTokenCount"
`

// AC-002-01: unmodified Anthropic SDK shape via top-level /v1/messages with
// x-api-key streams native thinking events, preserves cache_control bytes,
// forwards allowlisted anthropic-beta, and settles cache tiers exactly.
func TestTPIMP0066TopLevelAnthropicMessagesPassthrough(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)

	syncResp := []byte(`{"id":"msg_0066","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"thinking","thinking":"ponder","signature":"sig_0066"},{"type":"text","text":"TopLevel OK"}],"stop_reason":"end_turn","usage":{"input_tokens":120,"cache_creation_input_tokens":30,"cache_read_input_tokens":40,"output_tokens":55}}`)
	sseEvents := []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_sse_0066\",\"usage\":{\"input_tokens\":120,\"cache_read_input_tokens\":40,\"output_tokens\":1}}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"pondering\",\"signature\":\"sig_chunk_0066\"}}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":55}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}
	up := newSpyUpstream(t, func(w http.ResponseWriter, _ *http.Request, body []byte) {
		if bytes.Contains(body, []byte(`"stream":true`)) {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			rc := http.NewResponseController(w)
			for _, ev := range sseEvents {
				_, _ = w.Write([]byte(ev))
				_ = rc.Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(syncResp)
	})
	manifest, wasmBytes := tpimp0066AnthropicManifest(t, true)
	h.registerAdapterDeployment("@acme/anthropic-0066", "anthropic-0066", "anthropic", "claude-sonnet-4-5", "claude-sonnet-4-5", up.srv.URL, manifest, wasmBytes)

	rawSyncReq := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"thinking":{"type":"enabled","budget_tokens":512},"messages":[{"role":"user","content":[{"type":"text","text":"Hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)
	req, err := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1/messages", bytes.NewReader(rawSyncReq))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", h.vkeyRaw)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync top-level: expected 200, got %d: %s", resp.StatusCode, respBody)
	}
	if !bytes.Equal(respBody, syncResp) {
		t.Fatalf("sync response mutated:\nwant: %s\ngot:  %s", syncResp, respBody)
	}
	gotUp := up.lastReq()
	if gotUp.Path != "/v1/messages" {
		t.Fatalf("expected upstream /v1/messages, got %q", gotUp.Path)
	}
	if !bytes.Equal(gotUp.Body, rawSyncReq) {
		t.Fatalf("request body rewritten (cache_control/thinking must pass verbatim):\nwant: %s\ngot:  %s", rawSyncReq, gotUp.Body)
	}
	if gotUp.Headers.Get("x-api-key") != h.secret || strings.Contains(gotUp.Headers.Get("x-api-key"), "vk_tp_") {
		t.Fatalf("caller key must be stripped and broker secret injected, got %q", gotUp.Headers.Get("x-api-key"))
	}
	if gotUp.Headers.Get("anthropic-beta") != "prompt-caching-2024-07-31" {
		t.Fatalf("allowlisted anthropic-beta must forward, got %q", gotUp.Headers.Get("anthropic-beta"))
	}
	if u := h.lastUsage(); u.Usage.InputTokens != 120 || u.Usage.CacheReadTokens != 40 || u.Usage.OutputTokens != 55 {
		t.Fatalf("expected settled cache tiers 120/40/55, got %+v", u.Usage)
	}

	// Streaming shape through the top-level route (delayed writer must commit).
	rawSSEReq := []byte(`{"model":"claude-sonnet-4-5","stream":true,"max_tokens":512,"messages":[{"role":"user","content":"stream"}]}`)
	sseReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1/messages", bytes.NewReader(rawSSEReq))
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("x-api-key", h.vkeyRaw)
	sseResp, err := h.client.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || string(sseBytes) != strings.Join(sseEvents, "") {
		t.Fatalf("SSE passthrough broken (%d): %s", sseResp.StatusCode, sseBytes)
	}
}

// FEAT-002 beta gate: anthropic-beta against an adapter that does not
// allowlist the header fails closed 400 in the Anthropic envelope, 0 dials.
func TestTPIMP0066TopLevelAnthropicBetaDenied(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	manifest, wasmBytes := tpimp0066AnthropicManifest(t, false)
	h.registerAdapterDeployment("@acme/anthropic-0066", "anthropic-0066", "anthropic", "claude-sonnet-4-5", "claude-sonnet-4-5", up.srv.URL, manifest, wasmBytes)

	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	req, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", h.vkeyRaw)
	req.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 disallowed beta, got %d: %s", resp.StatusCode, respBody)
	}
	var env map[string]any
	if err := json.Unmarshal(respBody, &env); err != nil {
		t.Fatalf("expected Anthropic envelope JSON, got %s", respBody)
	}
	if env["type"] != "error" {
		t.Fatalf("expected Anthropic error envelope, got %s", respBody)
	}
	if errObj, ok := env["error"].(map[string]any); !ok || errObj["type"] != "invalid_request_error" {
		t.Fatalf("expected invalid_request_error envelope, got %s", respBody)
	}
	if strings.Contains(string(respBody), "disallowed_beta_header") {
		t.Fatalf("canonical code must not leak into vendor envelope: %s", respBody)
	}
	if up.hits.Load() != 0 {
		t.Fatalf("beta-denied request must make 0 upstream calls, got %d", up.hits.Load())
	}
}

// Route allowlist written against the public top-level path must permit the
// rewritten native dispatch (FEAT-002 key scoping).
func TestTPIMP0066TopLevelRouteAllowlistByPublicPath(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_route","type":"message","usage":{"input_tokens":1,"output_tokens":1}}`))
	})
	manifest, wasmBytes := tpimp0066AnthropicManifest(t, true)
	h.registerAdapterDeployment("@acme/anthropic-0066", "anthropic-0066", "anthropic", "claude-sonnet-4-5", "claude-sonnet-4-5", up.srv.URL, manifest, wasmBytes)

	scoped, err := h.vkeys.Create(h.ctx, vkey.CreateParams{
		OrgID: h.org.ID, ProjectID: h.project.ID, EnvID: h.env.ID,
		Name: "top-level-scoped-vk", AllowedPlanes: "PROVIDER",
		AllowedRoutes: []string{"/v1/messages"}, MaxConcurrentStreams: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.snapshots.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	req, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", scoped.SecretKey)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public-path-scoped key must reach native dispatch, got %d: %s", resp.StatusCode, respBody)
	}
}

// AC-002-02: @google/genai shape via x-goog-api-key on top-level
// /v1beta/models/{model}:{action}; caller key stripped, thoughts preserved.
func TestTPIMP0066TopLevelGeminiPassthrough(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)

	gemSyncResp := []byte(`{"candidates":[{"content":{"parts":[{"text":"Gemini top"}]}}],"usageMetadata":{"promptTokenCount":21,"candidatesTokenCount":9,"thoughtsTokenCount":7,"cachedContentTokenCount":5}}`)
	gemSSE := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"chunk\"}]}}],\"usageMetadata\":{\"promptTokenCount\":21,\"candidatesTokenCount\":9,\"thoughtsTokenCount\":3}}\n\n"
	up := newSpyUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(gemSSE))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gemSyncResp)
	})
	h.registerAdapterDeployment("@acme/gemini-0066", "gemini-0066", "gemini", "gemini-2.5-flash", "gemini-2.5-flash", up.srv.URL, tpimp0066GeminiManifest, nil)

	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	req, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1beta/models/gemini-2.5-flash:generateContent", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", h.vkeyRaw)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gemini top-level: expected 200, got %d: %s", resp.StatusCode, respBody)
	}
	if !bytes.Equal(respBody, gemSyncResp) {
		t.Fatalf("gemini response mutated:\nwant: %s\ngot:  %s", gemSyncResp, respBody)
	}
	gotUp := up.lastReq()
	if gotUp.Path != "/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("expected upstream colon path preserved, got %q", gotUp.Path)
	}
	if gotUp.Headers.Get("x-goog-api-key") != h.secret || strings.Contains(gotUp.Headers.Get("x-goog-api-key"), "vk_tp_") {
		t.Fatalf("x-goog-api-key must be stripped/injected without vk leak, got %q", gotUp.Headers.Get("x-goog-api-key"))
	}
	if u := h.lastUsage(); u.Usage.InputTokens != 21 || u.Usage.OutputTokens != 9 {
		t.Fatalf("expected gemini usage 21/9, got %+v", u.Usage)
	}

	sseReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", bytes.NewReader(body))
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("x-goog-api-key", h.vkeyRaw)
	sseResp, err := h.client.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || string(sseBytes) != gemSSE {
		t.Fatalf("gemini SSE broken (%d): %s", sseResp.StatusCode, sseBytes)
	}
	if got := up.lastReq(); got.RawURI != "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse" {
		t.Fatalf("expected alt=sse forwarded, got %q", got.RawURI)
	}
}

// AC-002-03: ?key= rejected pre-dispatch in vendor envelopes with the key
// scrubbed (0 upstream calls, key substring absent from the response).
func TestTPIMP0066TopLevelQueryKeyForbidden(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	manifest, wasmBytes := tpimp0066AnthropicManifest(t, true)
	h.registerAdapterDeployment("@acme/anthropic-0066", "anthropic-0066", "anthropic", "claude-sonnet-4-5", "claude-sonnet-4-5", up.srv.URL, manifest, wasmBytes)
	h.registerAdapterDeployment("@acme/gemini-0066", "gemini-0066", "gemini", "gemini-2.5-flash", "gemini-2.5-flash", up.srv.URL, tpimp0066GeminiManifest, nil)

	secretQuery := h.vkeyRaw
	gemReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1beta/models/gemini-2.5-flash:generateContent?key="+secretQuery, bytes.NewReader([]byte(`{"contents":[]}`)))
	gemResp, err := h.client.Do(gemReq)
	if err != nil {
		t.Fatal(err)
	}
	gemBody, _ := io.ReadAll(gemResp.Body)
	_ = gemResp.Body.Close()
	if gemResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("gemini ?key=: expected 400, got %d: %s", gemResp.StatusCode, gemBody)
	}
	var gemEnv map[string]any
	if err := json.Unmarshal(gemBody, &gemEnv); err != nil {
		t.Fatalf("expected Google envelope, got %s", gemBody)
	}
	gemErr, _ := gemEnv["error"].(map[string]any)
	if gemErr == nil || gemErr["status"] != "INVALID_ARGUMENT" || gemErr["code"] == nil {
		t.Fatalf("expected Google INVALID_ARGUMENT envelope, got %s", gemBody)
	}
	if strings.Contains(string(gemBody), secretQuery) || strings.Contains(string(gemBody), "vk_tp_") {
		t.Fatalf("query key must be scrubbed from response: %s", gemBody)
	}

	anthReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1/messages?key="+secretQuery, bytes.NewReader([]byte(`{"model":"claude-sonnet-4-5","messages":[]}`)))
	anthResp, err := h.client.Do(anthReq)
	if err != nil {
		t.Fatal(err)
	}
	anthBody, _ := io.ReadAll(anthResp.Body)
	_ = anthResp.Body.Close()
	if anthResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("anthropic ?key=: expected 400, got %d: %s", anthResp.StatusCode, anthBody)
	}
	var anthEnv map[string]any
	if err := json.Unmarshal(anthBody, &anthEnv); err != nil || anthEnv["type"] != "error" {
		t.Fatalf("expected Anthropic envelope, got %s", anthBody)
	}
	if strings.Contains(string(anthBody), secretQuery) {
		t.Fatalf("query key must be scrubbed: %s", anthBody)
	}
	if up.hits.Load() != 0 {
		t.Fatalf("?key= must fail pre-dispatch with 0 upstream calls, got %d", up.hits.Load())
	}
}

// Malformed Gemini actions and non-POST top-level verbs fail in vendor
// envelopes before any dispatch.
func TestTPIMP0066TopLevelBadActionAndMethod(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	manifest, wasmBytes := tpimp0066AnthropicManifest(t, true)
	h.registerAdapterDeployment("@acme/anthropic-0066", "anthropic-0066", "anthropic", "claude-sonnet-4-5", "claude-sonnet-4-5", up.srv.URL, manifest, wasmBytes)
	h.registerAdapterDeployment("@acme/gemini-0066", "gemini-0066", "gemini", "gemini-2.5-flash", "gemini-2.5-flash", up.srv.URL, tpimp0066GeminiManifest, nil)

	badReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/v1beta/models/gemini-2.5-flash:deleteEverything", bytes.NewReader([]byte(`{}`)))
	badReq.Header.Set("x-goog-api-key", h.vkeyRaw)
	badResp, err := h.client.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badBody, _ := io.ReadAll(badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(badBody), "INVALID_ARGUMENT") {
		t.Fatalf("unknown action: expected 400 INVALID_ARGUMENT, got %d: %s", badResp.StatusCode, badBody)
	}

	getReq, _ := http.NewRequest(http.MethodGet, h.httpSrv.URL+"/v1/messages", nil)
	getReq.Header.Set("x-api-key", h.vkeyRaw)
	getResp, err := h.client.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /v1/messages: expected 405, got %d: %s", getResp.StatusCode, getBody)
	}
	var env map[string]any
	if err := json.Unmarshal(getBody, &env); err != nil || env["type"] != "error" {
		t.Fatalf("expected Anthropic envelope on 405, got %s", getBody)
	}
	if up.hits.Load() != 0 {
		t.Fatalf("bad action/method must make 0 upstream calls, got %d", up.hits.Load())
	}
}

const tpimp0066OpenAIManifest = `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/openai-0066"
  name: "OpenAI 0066 Native"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "declarative"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "openai-0066"
    supportedDialects: ["openai"]
    allowedNativePaths:
      - "^v1/(models|chat/completions|responses)$"
      - "^v1/items/[A-Za-z0-9._-]+$"
      - "^openai/deployments/[A-Za-z0-9._-]+/chat/completions$"
    authMethods:
      - id: "bearer"
        mode: "host_blind_inject"
        headerName: "Authorization"
secretSlots:
  - slot: "api_key"
    requiredForAuthMethods: ["bearer"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:inspect_native_request"
    - "provider:extract_usage"
adapter:
  slug: "openai-0066"
  wireProtocol: "openai_chat_v1"
  auth:
    - id: "bearer"
      mode: "host_blind_inject"
      secretSlot: "api_key"
      headerName: "Authorization"
      valuePrefix: "Bearer "
`

// FEAT-004: PUT/PATCH/DELETE forward verbatim; HEAD stays 405; traversal and
// unallowlisted query keys still fail closed with 0 dials (AC-004-02).
func TestTPIMP0066NativeFullMethodsAndFences(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"method":"` + r.Method + `","path":"` + r.URL.Path + `","usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	})
	h.registerAdapterDeployment("@acme/openai-0066", "openai-0066", "openai", "gpt-4o", "gpt-4o", up.srv.URL, tpimp0066OpenAIManifest, nil)

	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		body := []byte(`{"model":"gpt-4o","name":"renamed-0066"}`)
		req, _ := http.NewRequest(method, h.httpSrv.URL+"/native/openai/v1/items/item-0066", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		respBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: expected 200 passthrough, got %d: %s", method, resp.StatusCode, respBody)
		}
		gotUp := up.lastReq()
		if gotUp.Method != method {
			t.Fatalf("expected upstream method %s, got %s", method, gotUp.Method)
		}
		if !bytes.Equal(gotUp.Body, body) {
			t.Fatalf("%s body mutated:\nwant: %s\ngot:  %s", method, body, gotUp.Body)
		}
	}

	headReq, _ := http.NewRequest(http.MethodHead, h.httpSrv.URL+"/native/openai/v1/items/item-0066", nil)
	headReq.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	headResp, err := h.client.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(headResp.Body)
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD must stay 405, got %d", headResp.StatusCode)
	}

	hitsBefore := up.hits.Load()
	travReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/native/openai/v1/%2e%2e/admin", bytes.NewReader([]byte(`{"model":"gpt-4o"}`)))
	travReq.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	travResp, err := h.client.Do(travReq)
	if err != nil {
		t.Fatal(err)
	}
	travBody, _ := io.ReadAll(travResp.Body)
	_ = travResp.Body.Close()
	if travResp.StatusCode != http.StatusForbidden && travResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal: expected 400/403, got %d: %s", travResp.StatusCode, travBody)
	}
	qReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/native/openai/v1/chat/completions?debug_override=true", bytes.NewReader([]byte(`{"model":"gpt-4o","messages":[]}`)))
	qReq.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	qResp, err := h.client.Do(qReq)
	if err != nil {
		t.Fatal(err)
	}
	qBody, _ := io.ReadAll(qResp.Body)
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusForbidden {
		t.Fatalf("unallowlisted query: expected 403, got %d: %s", qResp.StatusCode, qBody)
	}
	if up.hits.Load() != hitsBefore {
		t.Fatalf("fenced requests must make 0 upstream calls (hits %d -> %d)", hitsBefore, up.hits.Load())
	}
}

// AC-004-01 (query half): Azure ?api-version=YYYY-MM-DD-preview forwards;
// malformed api-version fails closed with 0 dials.
func TestTPIMP0066NativeAPIVersionQuery(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-azure","object":"chat.completion","usage":{"prompt_tokens":11,"completion_tokens":4,"total_tokens":15}}`))
	})
	h.registerAdapterDeployment("@acme/openai-0066", "openai-0066", "openai", "gpt-4o", "gpt-4o", up.srv.URL, tpimp0066OpenAIManifest, nil)

	body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	okReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/native/openai/openai/deployments/gpt-4o/chat/completions?api-version=2025-04-01-preview", bytes.NewReader(body))
	okReq.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	okResp, err := h.client.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	okBody, _ := io.ReadAll(okResp.Body)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("api-version valid: expected 200, got %d: %s", okResp.StatusCode, okBody)
	}
	if got := up.lastReq(); !strings.Contains(got.RawURI, "api-version=2025-04-01-preview") {
		t.Fatalf("expected api-version forwarded upstream, got %q", got.RawURI)
	}
	if acc := okResp.Header.Get("X-Tanpopo-Usage-Accuracy"); acc != "EXACT" {
		t.Fatalf("expected EXACT accuracy on billable azure call, got %q", acc)
	}

	hitsBefore := up.hits.Load()
	badReq, _ := http.NewRequest(http.MethodPost, h.httpSrv.URL+"/native/openai/openai/deployments/gpt-4o/chat/completions?api-version=latest", bytes.NewReader(body))
	badReq.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	badResp, err := h.client.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badBody, _ := io.ReadAll(badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("malformed api-version: expected 403, got %d: %s", badResp.StatusCode, badBody)
	}
	if up.hits.Load() != hitsBefore {
		t.Fatalf("malformed api-version must make 0 upstream calls")
	}
}

// AC-004-01 (model-less half): GET /native/{dialect}/v1/models with no body
// model resolves connection-scoped and reaches upstream unbilled.
func TestTPIMP0066NativeModelLessModelsGET(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	h := setupNativeHarness(t, nil)
	up := newSpyUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o","object":"model"}]}`))
	})
	h.registerAdapterDeployment("@acme/openai-0066", "openai-0066", "openai", "gpt-4o", "gpt-4o", up.srv.URL, tpimp0066OpenAIManifest, nil)

	req, _ := http.NewRequest(http.MethodGet, h.httpSrv.URL+"/native/openai/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("model-less GET models: expected 200, got %d: %s", resp.StatusCode, respBody)
	}
	gotUp := up.lastReq()
	if gotUp.Method != http.MethodGet || gotUp.Path != "/v1/models" {
		t.Fatalf("expected upstream GET /v1/models, got %s %s", gotUp.Method, gotUp.Path)
	}
	if !strings.Contains(string(respBody), "gpt-4o") {
		t.Fatalf("expected catalog payload passthrough, got %s", respBody)
	}
}
