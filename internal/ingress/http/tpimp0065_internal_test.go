// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
)

// FEAT-001: reasoning_effort enum {none, minimal, low, medium, high, xhigh, max}.
func TestTPIMP0065ReasoningEffortEnumAndCaps(t *testing.T) {
	for _, ok := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
		if !validReasoningEffort(ok) {
			t.Fatalf("reasoning_effort %q must be valid", ok)
		}
	}
	for _, bad := range []string{"", "ultra", "HIGH", "0"} {
		if validReasoningEffort(bad) {
			t.Fatalf("reasoning_effort %q must be invalid", bad)
		}
	}
	if _, err := parseStrictChatCompletionRequest([]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"ultra"}`)); err == nil {
		t.Fatal("parse must reject invalid reasoning_effort")
	}
	req, err := parseStrictChatCompletionRequest([]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"xhigh"}`))
	if err != nil {
		t.Fatal(err)
	}
	caps := extractChatCapabilities(req)
	found := false
	for _, c := range caps {
		if c == "reasoning" {
			found = true
		}
	}
	if !found {
		t.Fatalf("xhigh must require the reasoning capability, caps=%v", caps)
	}
	reqNone, err := parseStrictChatCompletionRequest([]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"none"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range extractChatCapabilities(reqNone) {
		if c == "reasoning" {
			t.Fatal("reasoning_effort=none must not require the reasoning capability")
		}
	}
}

// BR-001-02: host normalization unconditionally sets stream_options.include_usage=true.
func TestTPIMP0065InjectStreamOptionsIncludeUsage(t *testing.T) {
	out, err := injectStreamOptionsIncludeUsage([]byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"include_usage":true`) || !strings.Contains(string(out), `"stream_options"`) {
		t.Fatalf("expected injected stream_options.include_usage=true, got %s", out)
	}
	out2, err := injectStreamOptionsIncludeUsage([]byte(`{"model":"m","stream":true,"stream_options":{"include_usage":false},"messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out2), `"include_usage":true`) || strings.Contains(string(out2), `"include_usage":false`) {
		t.Fatalf("expected include_usage forced true, got %s", out2)
	}
}

// FEAT-005 envelope: 64 KiB bound, type validity, vendor classification.
func TestTPIMP0065ReasoningSignatureEnvelope(t *testing.T) {
	msgs := []any{
		map[string]any{"role": "assistant", "tool_calls": []any{
			map[string]any{"id": "call_1", "thoughtSignature": "sig-gemini"},
		}},
	}
	vendors, sigErr := scanReasoningSignatureVendors(msgs)
	if sigErr != nil || !vendors["gemini"] {
		t.Fatalf("thoughtSignature must classify gemini, vendors=%v err=%v", vendors, sigErr)
	}

	anthropicMsgs := []any{
		map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "thinking", "thinking": "w", "signature": "sig-anthropic"},
		}},
	}
	vendors, sigErr = scanReasoningSignatureVendors(anthropicMsgs)
	if sigErr != nil || !vendors["anthropic"] {
		t.Fatalf("thinking signature must classify anthropic, vendors=%v err=%v", vendors, sigErr)
	}

	oversize := []any{
		map[string]any{"role": "assistant", "tool_calls": []any{
			map[string]any{"id": "call_1", "thoughtSignature": strings.Repeat("x", maxReasoningSignatureBytes+1)},
		}},
	}
	if _, sigErr := scanReasoningSignatureVendors(oversize); sigErr == nil || sigErr.Code != "reasoning_signature_oversize" {
		t.Fatalf("oversize signature must yield reasoning_signature_oversize, got %v", sigErr)
	}

	invalid := []any{
		map[string]any{"role": "assistant", "tool_calls": []any{
			map[string]any{"id": "call_1", "thoughtSignature": 42.0},
		}},
	}
	if _, sigErr := scanReasoningSignatureVendors(invalid); sigErr == nil || sigErr.Code != "reasoning_signature_invalid" {
		t.Fatalf("non-string signature must yield reasoning_signature_invalid, got %v", sigErr)
	}
}

// BR-005-02: vendor-bound signatures fail closed (409, non-retryable) on a
// foreign-vendor target; same-vendor and Bedrock-Anthropic hops pass.
func TestTPIMP0065CrossVendorSignatureGuard(t *testing.T) {
	reqEnv, err := parseStrictChatCompletionRequest([]byte(`{"model":"m","messages":[{"role":"assistant","content":[{"type":"thinking","signature":"sig-a"}]},{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	mkTarget := func(slug string) *snapshot.ResolvedTarget {
		return &snapshot.ResolvedTarget{Adapter: &snapshot.ProviderAdapterView{AdapterSlug: slug}}
	}
	s := &Server{}

	rec := httptest.NewRecorder()
	res, ok := s.checkCrossVendorReasoningSignature(rec, "req_x1", reqEnv, mkTarget("openai"))
	if ok || res.Retryable || res.HTTPStatus != 409 {
		t.Fatalf("anthropic signature to openai must 409 non-retryable, ok=%v res=%+v", ok, res)
	}
	res.FlushFinal()
	if !strings.Contains(rec.Body.String(), "cross_vendor_reasoning_signature_incompatible") {
		t.Fatalf("expected canonical cross-vendor code, body=%s", rec.Body.String())
	}

	for _, slug := range []string{"anthropic", "aws-bedrock", "acme-decl"} {
		rec2 := httptest.NewRecorder()
		if _, ok := s.checkCrossVendorReasoningSignature(rec2, "req_x2", reqEnv, mkTarget(slug)); !ok {
			t.Fatalf("anthropic signature to %q must pass the guard", slug)
		}
	}
	if got := targetSignatureVendor(mkTarget("google-vertex-ai")); got != "gemini" {
		t.Fatalf("vertex slug must map to gemini, got %q", got)
	}
}

// AC-005-01/03: bridge rehydration is (org, project)-scoped with TTL expiry;
// a foreign project probing the same tool_call_id gets nothing.
func TestTPIMP0065SignatureBridgeScopingAndRehydrate(t *testing.T) {
	s := &Server{}
	keyA := &snapshot.VirtualKeyView{OrgID: "org-a", ProjectID: "proj-a"}
	keyB := &snapshot.VirtualKeyView{OrgID: "org-a", ProjectID: "proj-b"}

	s.captureReasoningSignaturesFromJSON(keyA, &snapshot.ResolvedTarget{Adapter: &snapshot.ProviderAdapterView{AdapterSlug: "gemini"}},
		[]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_99","thoughtSignature":"sig-99"}]}}]}`))

	body := []byte(`{"model":"m","messages":[{"role":"assistant","tool_calls":[{"id":"call_99","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_99","content":"ok"}]}`)

	rehydrated, changed := s.rehydrateReasoningSignatures(keyA, body)
	if !changed || !strings.Contains(string(rehydrated), `"thoughtSignature":"sig-99"`) {
		t.Fatalf("same-project turn 2 must rehydrate thoughtSignature, changed=%v body=%s", changed, rehydrated)
	}
	if _, changed := s.rehydrateReasoningSignatures(keyB, body); changed {
		t.Fatal("project B must not see project A's bridged signature (AC-005-03)")
	}

	// TTL expiry: advance the bridge clock past the retention bound.
	s.bridge().mu.Lock()
	s.bridge().now = func() time.Time { return time.Now().Add(2 * signatureBridgeTTL) }
	s.bridge().mu.Unlock()
	if _, changed := s.rehydrateReasoningSignatures(keyA, body); changed {
		t.Fatal("expired bridge entries must not rehydrate")
	}
}
