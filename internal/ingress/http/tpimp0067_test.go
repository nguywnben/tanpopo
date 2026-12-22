// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
)

// tpimp0067Server builds a data-plane server with the conversation
// store wired (the shared harness server leaves it nil = stateless).
func tpimp0067Server(t *testing.T, h *ingressHarness) (*httptest.Server, *conversation.Store) {
	t.Helper()
	cs, err := conversation.NewStore(conversation.Config{
		DB: h.store.RawDB(), Sealer: h.vault,
		NowMs: func() int64 { return h.clk.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots:            h.snapshots,
		Broker:               h.broker,
		PluginsDir:           h.pluginsD,
		Audit:                h.audit,
		NowMs:                func() int64 { return h.clk.Now().UnixMilli() },
		SSEHeartbeatInterval: 200 * time.Millisecond,
		ConversationStore:    cs,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(func() { _ = srv.Close(context.Background()); ts.Close() })
	return ts, cs
}

func tpimp0067Do(t *testing.T, h *ingressHarness, baseURL, path, rawKey string, body []byte) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+rawKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, out
}

func errorCode(t *testing.T, body map[string]any) string {
	t.Helper()
	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing canonical error in %v", body)
	}
	code, _ := errObj["code"].(string)
	return code
}

// AC-003-02 / AC-130-01: stateless default rejects previous_response_id
// pre-dispatch with 400 stateful_thread_disabled and 0 upstream spend.
func TestTPIMP0067StatelessRejectsPreviousResponseID(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/chat-1","input":[{"role":"user","content":"hello"}],"previous_response_id":"tpr_abc"}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/responses", h.vkeyRaw, body, nil)
	code, _, respBody := readJSONResp(t, resp)
	if code != http.StatusBadRequest || errorCode(t, respBody) != "stateful_thread_disabled" {
		t.Fatalf("expected 400 stateful_thread_disabled, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("stateless reject must make 0 upstream calls, got %d", got)
	}
}

// DEV-A precedence pin: thread attach evaluates before background,
// so combined triggers deterministically return stateful_thread_disabled.
func TestTPIMP0067CombinedTriggerPrecedence(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/chat-1","input":"hello","previous_response_id":"tpr_abc","background":true}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/responses", h.vkeyRaw, body, nil)
	code, _, respBody := readJSONResp(t, resp)
	if code != http.StatusBadRequest || errorCode(t, respBody) != "stateful_thread_disabled" {
		t.Fatalf("combined trigger: expected 400 stateful_thread_disabled, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("combined reject must make 0 upstream calls, got %d", got)
	}
}

// DEV-F fail-closed pin: wired store + stateless project rejects
// conversation creation pre-dispatch with stateful_thread_disabled.
func TestTPIMP0067StatelessCreateConversationRejected(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts, _ := tpimp0067Server(t, h)
	h.fake.ResetRequests()
	code, body := tpimp0067Do(t, h, ts.URL, "/v1/conversations", h.vkeyRaw, []byte(`{}`))
	if code != http.StatusBadRequest || errorCode(t, body) != "stateful_thread_disabled" {
		t.Fatalf("stateless create: expected 400 stateful_thread_disabled, got %d body=%v", code, body)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("stateless create must make 0 upstream calls, got %d", got)
	}
}

// background:true under STATELESS_DEFAULT is the canonical
// stateful_mode_disabled condition.
func TestTPIMP0067StatelessBackgroundModeDisabled(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/chat-1","input":"hello","background":true}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/responses", h.vkeyRaw, body, nil)
	code, _, respBody := readJSONResp(t, resp)
	if code != http.StatusBadRequest || errorCode(t, respBody) != "stateful_mode_disabled" {
		t.Fatalf("expected 400 stateful_mode_disabled, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("background reject must make 0 upstream calls, got %d", got)
	}
}

// AC-003-03: unapproved hosted remote MCP tool blocked pre-egress.
func TestTPIMP0067RemoteMCPToolDenied(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/chat-1","input":"hi","tools":[{"type":"mcp","server_url":"https://ext.example/mcp"}]}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/responses", h.vkeyRaw, body, nil)
	code, _, respBody := readJSONResp(t, resp)
	if code != http.StatusForbidden || errorCode(t, respBody) != "remote_mcp_bypass_denied" {
		t.Fatalf("expected 403 remote_mcp_bypass_denied, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("MCP firewall reject must transmit 0 bytes upstream, got %d calls", got)
	}
}

// AC-130-02: opt-in encrypted thread hydrates across turns with
// upstream store:false and 0 SQL plaintext; AC-130-03 cross-owner 404.
func TestTPIMP0067EncryptedThreadHydrationAcrossTurns(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	if _, err := h.store.RawDB().ExecContext(ctx,
		`UPDATE projects SET allow_stateful_threads = 1 WHERE org_id = ? AND id = ?`, h.org.ID, h.project.ID); err != nil {
		t.Fatal(err)
	}
	ts, cs := tpimp0067Server(t, h)
	h.fake.ResetRequests()

	code, convBody := tpimp0067Do(t, h, ts.URL, "/v1/conversations", h.vkeyRaw, []byte(`{}`))
	if code != http.StatusOK {
		t.Fatalf("create conversation: expected 200, got %d body=%v", code, convBody)
	}
	cnvID, _ := convBody["id"].(string)
	if !strings.HasPrefix(cnvID, "cnv_") {
		t.Fatalf("expected cnv_ thread id, got %v", convBody)
	}
	if enc, _ := convBody["encrypted_at_rest"].(bool); !enc {
		t.Fatalf("expected encrypted_at_rest=true, got %v", convBody)
	}

	turn1 := []byte(`{"model":"acme/chat-1","conversation":"` + cnvID + `","input":[{"role":"user","content":"turn-one-secret-0067"}]}`)
	code, turn1Body := tpimp0067Do(t, h, ts.URL, "/v1/responses", h.vkeyRaw, turn1)
	if code != http.StatusOK {
		t.Fatalf("turn 1: expected 200, got %d body=%v", code, turn1Body)
	}
	tpr1, _ := turn1Body["id"].(string)
	if !strings.HasPrefix(tpr1, "tpr_") {
		t.Fatalf("turn 1: expected tpr_ response id, got %v", turn1Body)
	}
	reqs := h.fake.Requests()
	last := reqs[len(reqs)-1]
	if last.Path != "/v1/responses" {
		t.Fatalf("turn 1 upstream path = %q, want /v1/responses", last.Path)
	}
	if !bytes.Contains(last.Body, []byte(`"store":false`)) {
		t.Fatalf("turn 1 upstream must force store:false, body=%s", last.Body)
	}

	// 0 plaintext prompt bytes in SQL.
	var ct []byte
	if err := h.store.RawDB().QueryRowContext(ctx,
		`SELECT aead_ciphertext FROM conversation_items WHERE org_id = ? LIMIT 1`, h.org.ID).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("turn-one-secret-0067")) {
		t.Fatal("conversation_items must store 0 plaintext prompt bytes")
	}

	h.fake.ResetRequests()
	turn2 := []byte(`{"model":"acme/chat-1","previous_response_id":"` + tpr1 + `","input":[{"role":"user","content":"turn-two"}]}`)
	code, turn2Body := tpimp0067Do(t, h, ts.URL, "/v1/responses", h.vkeyRaw, turn2)
	if code != http.StatusOK {
		t.Fatalf("turn 2: expected 200, got %d body=%v", code, turn2Body)
	}
	reqs = h.fake.Requests()
	if len(reqs) == 0 {
		t.Fatal("turn 2: expected upstream call")
	}
	last = reqs[len(reqs)-1]
	if !bytes.Contains(last.Body, []byte("turn-one-secret-0067")) {
		t.Fatalf("turn 2 upstream must hydrate turn 1 input, body=%s", last.Body)
	}
	if !bytes.Contains(last.Body, []byte("turn-two")) || !bytes.Contains(last.Body, []byte(`"store":false`)) {
		t.Fatalf("turn 2 upstream missing current input or store:false, body=%s", last.Body)
	}
	if bytes.Contains(last.Body, []byte("previous_response_id")) {
		t.Fatalf("turn 2 upstream must not carry previous_response_id, body=%s", last.Body)
	}

	// Cross-owner probe denied non-disclosing (new vkey, same project).
	vkB, err := h.vkeys.Create(ctx, vkey.CreateParams{OrgID: h.org.ID, ProjectID: h.project.ID, EnvID: h.env.ID, Name: "probe-b", AllowedPlanes: "PROVIDER"})
	if err != nil {
		t.Fatal(err)
	}
	probe := []byte(`{"model":"acme/chat-1","previous_response_id":"` + tpr1 + `","input":"probe"}`)
	code, probeBody := tpimp0067Do(t, h, ts.URL, "/v1/responses", vkB.SecretKey, probe)
	if code != http.StatusNotFound {
		t.Fatalf("cross-owner probe: expected 404, got %d body=%v", code, probeBody)
	}

	// Store-level owner resolution agrees.
	th, err := cs.GetThreadByResponseID(ctx, h.org.ID, h.project.ID, tpr1, vkB.Summary.ID)
	if err == nil || th != nil {
		t.Fatalf("cross-owner store resolution must fail closed, th=%v err=%v", th, err)
	}
}

// AC-003-01: chat tools+reasoning upward-adapts to /v1/responses
// upstream (store:false) and streams chat.completion.chunk frames.
func TestTPIMP0067UpwardAdaptationStreaming(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	tpimp0067CreateUpwardModel(t, h, ctx)
	if err := h.snapshots.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	h.fake.ResetRequests()

	body := []byte(`{"model":"acme/upward-1","stream":true,"reasoning_effort":"high","tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"messages":[{"role":"user","content":"weather?"}]}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, nil)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upward stream: expected 200, got %d body=%s", resp.StatusCode, raw)
	}
	if !bytes.Contains(raw, []byte("chat.completion.chunk")) {
		t.Fatalf("upward stream must emit chat chunks, body=%s", raw)
	}
	if bytes.Contains(raw, []byte("response.output_text")) {
		t.Fatalf("upward stream must not leak responses events, body=%s", raw)
	}
	if !bytes.Contains(raw, []byte("[DONE]")) {
		t.Fatalf("upward stream must terminate with [DONE], body=%s", raw)
	}
	reqs := h.fake.Requests()
	if len(reqs) == 0 {
		t.Fatal("upward stream: expected upstream call")
	}
	last := reqs[len(reqs)-1]
	if last.Path != "/v1/responses" {
		t.Fatalf("upward upstream path = %q, want /v1/responses", last.Path)
	}
	if !bytes.Contains(last.Body, []byte(`"store":false`)) {
		t.Fatalf("upward upstream must force store:false, body=%s", last.Body)
	}
	if bytes.Contains(last.Body, []byte(`"messages"`)) {
		t.Fatalf("upward upstream must be responses-shaped (no chat messages), body=%s", last.Body)
	}
}

// AC-003-01 sync half: upward-adapted non-stream returns chat shape.
func TestTPIMP0067UpwardAdaptationSync(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	tpimp0067CreateUpwardModel(t, h, ctx)
	if err := h.snapshots.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/upward-1","reasoning_effort":"high","tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"messages":[{"role":"user","content":"weather?"}]}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, nil)
	code, _, respBody := readJSONResp(t, resp)
	if code != http.StatusOK {
		t.Fatalf("upward sync: expected 200, got %d body=%v", code, respBody)
	}
	if respBody["object"] != "chat.completion" {
		t.Fatalf("upward sync must return chat.completion shape, got %v", respBody)
	}
	choices, _ := respBody["choices"].([]any)
	if len(choices) == 0 {
		t.Fatalf("upward sync missing choices: %v", respBody)
	}
	reqs := h.fake.Requests()
	if len(reqs) == 0 || reqs[len(reqs)-1].Path != "/v1/responses" {
		t.Fatalf("upward sync upstream must hit /v1/responses, reqs=%+v", reqs)
	}
}

func tpimp0067CreateUpwardModel(t *testing.T, h *ingressHarness, ctx context.Context) string {
	t.Helper()
	lm, err := h.catalog.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID:            &h.org.ID,
		CanonicalSlug:    "acme/upward-1",
		ModalityKind:     catalog.ModalityChat,
		ContextWindow:    128000,
		BaseCapabilities: map[string]string{"streaming": "VERIFIED", "tool_calling": "VERIFIED", "reasoning": "VERIFIED"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := h.catalog.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID:             h.org.ID,
		ConnectionID:      h.connID,
		LogicalModelID:    lm.ID,
		UpstreamModelName: "acme-upward-upstream",
		AssuranceLevel:    catalog.AssuranceVerified,
		State:             catalog.DeployStateActiveHealthy,
		CapabilityOverrides: map[string]string{
			"requires_responses_for_reasoning_tools": "VERIFIED",
			"streaming":                              "VERIFIED",
			"tool_calling":                           "VERIFIED",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return dep.ID
}

// R3: opted-in thread attach + background:true rejects
// stateful_mode_disabled instead of silently downgrading to sync.
func TestTPIMP0067OptedInCombinedBackgroundRejected(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	if _, err := h.store.RawDB().ExecContext(ctx,
		`UPDATE projects SET allow_stateful_threads = 1 WHERE org_id = ? AND id = ?`, h.org.ID, h.project.ID); err != nil {
		t.Fatal(err)
	}
	ts, cs := tpimp0067Server(t, h)
	th, err := cs.CreateThread(ctx, h.org.ID, h.project.ID, h.vkeyID, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/chat-1","conversation":"` + th.ID + `","background":true,"input":"hi"}`)
	code, respBody := tpimp0067Do(t, h, ts.URL, "/v1/responses", h.vkeyRaw, body)
	if code != http.StatusBadRequest || errorCode(t, respBody) != "stateful_mode_disabled" {
		t.Fatalf("opted-in combined: expected 400 stateful_mode_disabled, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("combined reject must make 0 upstream calls, got %d", got)
	}
}

// R2: undecodable sealed payload fails closed with 503, never
// silently shrinks hydrated history.
func TestTPIMP0067UndecodableSealedTurnFailsClosed(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ctx := h.ctx
	if _, err := h.store.RawDB().ExecContext(ctx,
		`UPDATE projects SET allow_stateful_threads = 1 WHERE org_id = ? AND id = ?`, h.org.ID, h.project.ID); err != nil {
		t.Fatal(err)
	}
	ts, cs := tpimp0067Server(t, h)
	th, err := cs.CreateThread(ctx, h.org.ID, h.project.ID, h.vkeyID, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cs.AppendItem(ctx, h.org.ID, h.project.ID, th.ID, h.vkeyID, []byte("not-json-payload"), "", "NONE", 1); err != nil {
		t.Fatal(err)
	}
	h.fake.ResetRequests()
	body := []byte(`{"model":"acme/chat-1","conversation":"` + th.ID + `","input":"hi"}`)
	code, respBody := tpimp0067Do(t, h, ts.URL, "/v1/responses", h.vkeyRaw, body)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("undecodable sealed turn: expected 503, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("hydration failure must make 0 upstream calls, got %d", got)
	}
	// Items read path fails closed too.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/conversations/"+th.ID+"/items", nil)
	req.Header.Set("Authorization", "Bearer "+h.vkeyRaw)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("items read of undecodable turn: expected 503, got %d", resp.StatusCode)
	}
}
