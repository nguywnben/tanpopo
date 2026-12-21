// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
)

// AC-006-01/02: settled retry replays with X-Tanpopo-Idempotent-Replay and 0
// duplicate upstream spend; modified payload on the same key is 422 payload_mismatch.
func TestTPIMP0065IdempotencyReplayAndPayloadMismatch(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()

	body := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"idem-0065"}]}`)
	hdr := map[string]string{"Idempotency-Key": "job-4401"}

	resp1 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code1, hdr1, _ := readJSONResp(t, resp1)
	if code1 != http.StatusOK {
		t.Fatalf("first call: expected 200, got %d hdr=%v", code1, hdr1)
	}
	if hdr1.Get("X-Tanpopo-Idempotent-Replay") != "" {
		t.Fatalf("fresh response must not carry the replay header, got %q", hdr1.Get("X-Tanpopo-Idempotent-Replay"))
	}
	hitsAfterFirst := len(h.fake.Requests())

	resp2 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code2, hdr2, _ := readJSONResp(t, resp2)
	if code2 != http.StatusOK || hdr2.Get("X-Tanpopo-Idempotent-Replay") != "true" {
		t.Fatalf("retry: expected 200 + X-Tanpopo-Idempotent-Replay=true, got %d hdr=%v", code2, hdr2)
	}
	if got := len(h.fake.Requests()); got != hitsAfterFirst {
		t.Fatalf("replay must make 0 upstream calls: hits %d -> %d", hitsAfterFirst, got)
	}

	modified := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"different"}]}`)
	resp3 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, modified, hdr)
	code3, _, body3 := readJSONResp(t, resp3)
	if code3 != http.StatusUnprocessableEntity || body3["error"].(map[string]any)["code"] != "payload_mismatch" {
		t.Fatalf("modified payload: expected 422 payload_mismatch, got %d body=%v", code3, body3)
	}
	if got := len(h.fake.Requests()); got != hitsAfterFirst {
		t.Fatalf("payload_mismatch must not dispatch upstream: hits=%d want %d", got, hitsAfterFirst)
	}
}

// AC-001-02 + AC-006-03 (pre-dispatch half): strict json_schema on an incapable
// deployment is rejected pre-egress with 0 spend, and the idempotency claim is
// released so the same key can be presented again (RELEASED_ABORTED).
func TestTPIMP0065StrictJSONSchemaIncapableReleasesKey(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()

	body := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"strict"}],"response_format":{"type":"json_schema","json_schema":{"name":"out","strict":true,"schema":{"type":"object"}}}}`)
	hdr := map[string]string{"Idempotency-Key": "k-strict-1"}

	for attempt := 1; attempt <= 2; attempt++ {
		resp := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
		code, _, respBody := readJSONResp(t, resp)
		if code != http.StatusBadRequest {
			t.Fatalf("attempt %d: expected 400 capability rejection, got %d body=%v", attempt, code, respBody)
		}
		if errObj, ok := respBody["error"].(map[string]any); !ok || errObj["code"] != "capability_not_supported" {
			t.Fatalf("attempt %d: expected capability_not_supported, body=%v", attempt, respBody)
		}
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("capability rejection must make 0 upstream calls, got %d", got)
	}
}

// AC-006-03 (post-dispatch half): a stream that resets after dispatch retains
// the key as INDETERMINATE_CONFLICT; the retry is 409 with 0 duplicate dispatch.
func TestTPIMP0065StreamResetRetainsIndeterminateKey(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	h.fake.EnqueueFault("tcp_rst_after_chunks=1")

	body := []byte(`{"model":"acme/chat-1","stream":true,"messages":[{"role":"user","content":"stream-indet"}]}`)
	hdr := map[string]string{"Idempotency-Key": "k2"}

	resp1 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	raw1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("stream attempt: expected 200 SSE, got %d body=%s", resp1.StatusCode, raw1)
	}
	if !strings.Contains(string(raw1), "mid_stream_abort") || strings.Contains(string(raw1), "data: [DONE]") {
		t.Fatalf("expected mid-stream abort frame without [DONE], body=%s", raw1)
	}
	hitsAfterReset := len(h.fake.Requests())

	resp2 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code2, _, body2 := readJSONResp(t, resp2)
	if code2 != http.StatusConflict || body2["error"].(map[string]any)["code"] != "idempotency_indeterminate_conflict" {
		t.Fatalf("retry after indeterminate: expected 409 idempotency_indeterminate_conflict, got %d body=%v", code2, body2)
	}
	if got := len(h.fake.Requests()); got != hitsAfterReset {
		t.Fatalf("indeterminate retry must not dispatch upstream: hits %d -> %d", hitsAfterReset, got)
	}
}

// AC-001-01: stream:true + reasoning_effort=xhigh with omitted stream_options
// streams valid SSE, injects include_usage upstream, and settles EXACT.
func TestTPIMP0065StreamingReasoningUsageInjection(t *testing.T) {
	h := setupIngressHarness(t, 0)
	lm, err := h.catalog.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		OrgID:            &h.org.ID,
		CanonicalSlug:    "acme/reason-1",
		ModalityKind:     catalog.ModalityChat,
		ContextWindow:    128000,
		BaseCapabilities: map[string]string{"streaming": "VERIFIED", "reasoning": "VERIFIED"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.catalog.CreateModelDeployment(h.ctx, catalog.CreateModelDeploymentParams{
		OrgID:             h.org.ID,
		ConnectionID:      h.connID,
		LogicalModelID:    lm.ID,
		UpstreamModelName: "acme-reason-upstream",
		AssuranceLevel:    catalog.AssuranceVerified,
		State:             catalog.DeployStateActiveHealthy,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.snapshots.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.fake.ResetRequests()

	body := []byte(`{"model":"acme/reason-1","stream":true,"reasoning_effort":"xhigh","messages":[{"role":"user","content":"deep thinks"}]}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, nil)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 SSE, got %d body=%s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "[DONE]") {
		t.Fatalf("expected clean [DONE] termination, body=%s", raw)
	}
	upstreamBodies := h.fake.Requests()
	if len(upstreamBodies) == 0 {
		t.Fatal("expected at least one upstream call")
	}
	if !bytes.Contains(upstreamBodies[len(upstreamBodies)-1].Body, []byte(`"include_usage":true`)) {
		t.Fatalf("host must inject stream_options.include_usage=true upstream, upstream body=%s", upstreamBodies[len(upstreamBodies)-1].Body)
	}
	if trailer := resp.Trailer.Get("X-Tanpopo-Usage-Accuracy"); trailer != "EXACT" {
		t.Fatalf("expected EXACT usage trailer on settled stream, got %q (body=%s)", trailer, raw)
	}
}

// AC-001-04: an MCP-plane-only Virtual Key is rejected 403 before routing with
// 0 upstream calls.
func TestTPIMP0065MCPOnlyKeyPlaneDenied(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()

	vkMCP, err := h.vkeys.Create(h.ctx, vkey.CreateParams{
		OrgID:         h.org.ID,
		ProjectID:     h.project.ID,
		EnvID:         h.env.ID,
		Name:          "mcp-only",
		AllowedPlanes: "MCP",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.snapshots.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"hi"}]}`)
	resp := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", vkMCP.SecretKey, body, nil)
	code, _, respBody := readJSONResp(t, resp)
	if code != http.StatusForbidden {
		t.Fatalf("MCP-only key: expected 403 plane denial, got %d body=%v", code, respBody)
	}
	if got := len(h.fake.Requests()); got != 0 {
		t.Fatalf("plane denial must happen pre-routing with 0 upstream calls, got %d", got)
	}
}

// CR Required: a cleanly settled stream with an Idempotency-Key retains a
// tombstone; the retry fails 409 with 0 duplicate dispatch.
func TestTPIMP0065CleanStreamTombstoneRetry(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()

	body := []byte(`{"model":"acme/chat-1","stream":true,"messages":[{"role":"user","content":"clean-stream"}]}`)
	hdr := map[string]string{"Idempotency-Key": "k-clean-stream"}

	resp1 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	raw1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || !strings.Contains(string(raw1), "[DONE]") {
		t.Fatalf("clean stream: expected 200 + [DONE], got %d body=%s", resp1.StatusCode, raw1)
	}
	hits := len(h.fake.Requests())

	resp2 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code2, _, body2 := readJSONResp(t, resp2)
	if code2 != http.StatusConflict || body2["error"].(map[string]any)["code"] != "idempotency_indeterminate_conflict" {
		t.Fatalf("settled-stream retry: expected 409 idempotency_indeterminate_conflict, got %d body=%v", code2, body2)
	}
	if got := len(h.fake.Requests()); got != hits {
		t.Fatalf("settled-stream retry must not re-dispatch: hits %d -> %d", hits, got)
	}
}

// CR Optional coverage: the payload fingerprint binds the canonical query
// over HTTP — same key + same body + different query is a 422 mismatch.
func TestTPIMP0065IdempotencyQueryFingerprint(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()

	body := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"query-fp"}]}`)
	hdr := map[string]string{"Idempotency-Key": "k-query-fp"}

	resp1 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions?api-version=2025-04-01", h.vkeyRaw, body, hdr)
	code1, _, _ := readJSONResp(t, resp1)
	if code1 != http.StatusOK {
		t.Fatalf("first call: expected 200, got %d", code1)
	}
	resp2 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions?api-version=2025-05-01", h.vkeyRaw, body, hdr)
	code2, _, body2 := readJSONResp(t, resp2)
	if code2 != http.StatusUnprocessableEntity || body2["error"].(map[string]any)["code"] != "payload_mismatch" {
		t.Fatalf("different query: expected 422 payload_mismatch, got %d body=%v", code2, body2)
	}
}

// CR Optional coverage: a post-dispatch upstream 504 on a sync call retains
// the key as indeterminate; the retry is 409 with 0 duplicate dispatch.
func TestTPIMP0065Sync504RetainsIndeterminateKey(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	h.fake.EnqueueFault("http_status=504")

	body := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"sync-504"}]}`)
	hdr := map[string]string{"Idempotency-Key": "k-sync-504"}

	resp1 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code1, _, body1 := readJSONResp(t, resp1)
	if code1 == http.StatusOK || code1 == http.StatusConflict {
		t.Fatalf("504 attempt: expected upstream error status, got %d body=%v", code1, body1)
	}
	hits := len(h.fake.Requests())

	resp2 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code2, _, body2 := readJSONResp(t, resp2)
	if code2 != http.StatusConflict || body2["error"].(map[string]any)["code"] != "idempotency_indeterminate_conflict" {
		t.Fatalf("retry after sync 504: expected 409 idempotency_indeterminate_conflict, got %d body=%v", code2, body2)
	}
	if got := len(h.fake.Requests()); got != hits {
		t.Fatalf("indeterminate retry must not re-dispatch: hits %d -> %d", hits, got)
	}
}

// QA-1/AC-006-03: a stream-initial upstream 504 (before any frame) retains
// the idempotency key as indeterminate; the retry is 409, 0 re-dispatch.
func TestTPIMP0065StreamInitial504RetainsIndeterminateKey(t *testing.T) {
	h := setupIngressHarness(t, 0)
	h.fake.ResetRequests()
	h.fake.EnqueueFault("http_status=504")

	body := []byte(`{"model":"acme/chat-1","stream":true,"messages":[{"role":"user","content":"stream-504"}]}`)
	hdr := map[string]string{"Idempotency-Key": "k-stream-504"}

	resp1 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	raw1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode == http.StatusOK || resp1.StatusCode == http.StatusConflict {
		t.Fatalf("stream-initial 504: expected upstream error status, got %d body=%s", resp1.StatusCode, raw1)
	}
	hits := len(h.fake.Requests())

	resp2 := doIngressReq(t, h, http.MethodPost, "/v1/chat/completions", h.vkeyRaw, body, hdr)
	code2, _, body2 := readJSONResp(t, resp2)
	if code2 != http.StatusConflict || body2["error"].(map[string]any)["code"] != "idempotency_indeterminate_conflict" {
		t.Fatalf("retry after stream-initial 504: expected 409 idempotency_indeterminate_conflict, got %d body=%v", code2, body2)
	}
	if got := len(h.fake.Requests()); got != hits {
		t.Fatalf("indeterminate retry must not re-dispatch: hits %d -> %d", hits, got)
	}
}
