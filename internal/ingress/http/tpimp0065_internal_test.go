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
// foreign-vendor or unclassified target; same-vendor hops pass. Bedrock is
// Anthropic-compatible only for Claude-family upstream models (M-1).
func TestTPIMP0065CrossVendorSignatureGuard(t *testing.T) {
	reqEnv, err := parseStrictChatCompletionRequest([]byte(`{"model":"m","messages":[{"role":"assistant","content":[{"type":"thinking","signature":"sig-a"}]},{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	mkTarget := func(slug string) *snapshot.ResolvedTarget {
		return &snapshot.ResolvedTarget{Adapter: &snapshot.ProviderAdapterView{AdapterSlug: slug}}
	}
	mkBedrock := func(upstreamModel string) *snapshot.ResolvedTarget {
		return &snapshot.ResolvedTarget{
			Adapter:    &snapshot.ProviderAdapterView{AdapterSlug: "aws-bedrock"},
			Deployment: &snapshot.ModelDeploymentView{UpstreamModelName: upstreamModel},
		}
	}
	s := &Server{}

	for _, tc := range []struct {
		name   string
		target *snapshot.ResolvedTarget
		pass   bool
	}{
		{"openai foreign", mkTarget("openai"), false},
		{"anthropic same", mkTarget("anthropic"), true},
		{"bedrock claude", mkBedrock("us.anthropic.claude-sonnet-4-5"), true},
		{"bedrock titan", mkBedrock("amazon.titan-text-express"), false},
		{"bedrock unclassified model", mkBedrock("some-model"), false},
		{"unknown custom adapter", mkTarget("acme-decl"), false},
	} {
		rec := httptest.NewRecorder()
		_, ok := s.checkCrossVendorReasoningSignature(rec, "req_x1", reqEnv, tc.target)
		if ok != tc.pass {
			t.Fatalf("%s: guard pass=%v want %v body=%s", tc.name, ok, tc.pass, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	res, ok := s.checkCrossVendorReasoningSignature(rec, "req_x9", reqEnv, mkTarget("openai"))
	if ok || res.Retryable || res.HTTPStatus != 409 {
		t.Fatalf("anthropic signature to openai must 409 non-retryable, ok=%v res=%+v", ok, res)
	}
	res.FlushFinal()
	if !strings.Contains(rec.Body.String(), "cross_vendor_reasoning_signature_incompatible") {
		t.Fatalf("expected canonical cross-vendor code, body=%s", rec.Body.String())
	}
	if got := targetSignatureVendor(mkTarget("google-vertex-ai")); got != "gemini" {
		t.Fatalf("vertex slug must map to gemini, got %q", got)
	}
}

// AC-005-01/03 + H-1/M-1/M-3: bridge rehydration is (org, project, env)-scoped,
// TTL-bound, and enforces the originating (vendor, model_family) binding:
// a bridged Anthropic signature must never rehydrate onto an OpenAI target
// even when the client dropped the field (AC-005-02 shape).
func TestTPIMP0065SignatureBridgeScopingAndRehydrate(t *testing.T) {
	s := &Server{}
	keyA := &snapshot.VirtualKeyView{OrgID: "org-a", ProjectID: "proj-a", EnvID: "env-1"}
	keyB := &snapshot.VirtualKeyView{OrgID: "org-a", ProjectID: "proj-b", EnvID: "env-1"}
	keyOtherEnv := &snapshot.VirtualKeyView{OrgID: "org-a", ProjectID: "proj-a", EnvID: "env-2"}
	geminiTarget := &snapshot.ResolvedTarget{
		Adapter:    &snapshot.ProviderAdapterView{AdapterSlug: "gemini"},
		Deployment: &snapshot.ModelDeploymentView{UpstreamModelName: "gemini-3-pro"},
	}
	openAITarget := &snapshot.ResolvedTarget{Adapter: &snapshot.ProviderAdapterView{AdapterSlug: "openai"}}
	anthropicTarget := &snapshot.ResolvedTarget{
		Adapter:    &snapshot.ProviderAdapterView{AdapterSlug: "anthropic"},
		Deployment: &snapshot.ModelDeploymentView{UpstreamModelName: "claude-sonnet-4-5"},
	}

	s.captureReasoningSignaturesFromJSON(keyA, geminiTarget,
		[]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_99","thoughtSignature":"sig-99"}]}}]}`))
	s.captureReasoningSignaturesFromJSON(keyA, anthropicTarget,
		[]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_77","type":"thinking","signature":"sig-77"}]}}]}`))

	body99 := []byte(`{"model":"m","messages":[{"role":"assistant","tool_calls":[{"id":"call_99","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_99","content":"ok"}]}`)

	rehydrated, changed, conflict := s.rehydrateReasoningSignatures(keyA, geminiTarget, body99)
	if conflict != "" || !changed || !strings.Contains(string(rehydrated), `"thoughtSignature":"sig-99"`) {
		t.Fatalf("same-project turn 2 must rehydrate thoughtSignature, changed=%v conflict=%q body=%s", changed, conflict, rehydrated)
	}
	if _, changed, conflict := s.rehydrateReasoningSignatures(keyB, geminiTarget, body99); changed || conflict != "" {
		t.Fatalf("project B must not see project A's bridged signature (AC-005-03), changed=%v conflict=%q", changed, conflict)
	}
	if _, changed, conflict := s.rehydrateReasoningSignatures(keyOtherEnv, geminiTarget, body99); changed || conflict != "" {
		t.Fatalf("different env must not rehydrate (M-3), changed=%v conflict=%q", changed, conflict)
	}

	// H-1 bridge path: Anthropic-bridged call_77 onto an OpenAI target conflicts.
	body77 := []byte(`{"model":"m","messages":[{"role":"assistant","tool_calls":[{"id":"call_77","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`)
	if _, changed, conflict := s.rehydrateReasoningSignatures(keyA, openAITarget, body77); changed || conflict != "anthropic" {
		t.Fatalf("bridged anthropic signature to openai must conflict, changed=%v conflict=%q", changed, conflict)
	}
	if _, changed, conflict := s.rehydrateReasoningSignatures(keyA, anthropicTarget, body77); conflict != "" || !changed {
		t.Fatalf("bridged anthropic signature to anthropic must rehydrate, changed=%v conflict=%q", changed, conflict)
	}
	// Unclassified target with bridged signatures present fails closed (M-1).
	unknownTarget := &snapshot.ResolvedTarget{Adapter: &snapshot.ProviderAdapterView{AdapterSlug: "acme-decl"}}
	if _, _, conflict := s.rehydrateReasoningSignatures(keyA, unknownTarget, body99); conflict == "" {
		t.Fatal("bridged signature onto unclassified target must conflict")
	}

	// Streaming capture: an SSE-framed delta carrying thoughtSignature must
	// store a bridge entry that rehydrates on the next turn (CR Critical-1).
	s2 := &Server{}
	s2.captureReasoningSignaturesFromJSON(keyA, geminiTarget,
		[]byte("event: message\ndata: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"call_stream\",\"thoughtSignature\":\"sig-stream\"}]}}]}\n\n"))
	streamBody := []byte(`{"model":"m","messages":[{"role":"assistant","tool_calls":[{"id":"call_stream","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`)
	rehydrated2, changed2, conflict2 := s2.rehydrateReasoningSignatures(keyA, geminiTarget, streamBody)
	if conflict2 != "" || !changed2 || !strings.Contains(string(rehydrated2), `"thoughtSignature":"sig-stream"`) {
		t.Fatalf("SSE-streamed signature must capture and rehydrate, changed=%v conflict=%q body=%s", changed2, conflict2, rehydrated2)
	}

	// TTL expiry: advance the bridge clock past the retention bound.
	s.bridge().mu.Lock()
	s.bridge().now = func() time.Time { return time.Now().Add(2 * signatureBridgeTTL) }
	s.bridge().mu.Unlock()
	if _, changed, conflict := s.rehydrateReasoningSignatures(keyA, geminiTarget, body99); changed || conflict != "" {
		t.Fatalf("expired bridge entries must not rehydrate, changed=%v conflict=%q", changed, conflict)
	}
}
