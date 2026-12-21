// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/port"
)

// fakeResponsesRuntime replays canned Responses SSE frames for the
// upward translator (AC-003-04 host-side: Tier-2 adapter frames are
// translated to valid chat chunks with 0 schema drift).
type fakeResponsesRuntime struct {
	frames [][]byte
	used   int
}

func (f *fakeResponsesRuntime) BuildValidationProbe(ctx context.Context, in port.ValidationProbeInput) (port.UpstreamHttpSpec, error) {
	return port.UpstreamHttpSpec{}, nil
}
func (f *fakeResponsesRuntime) VerifyValidationResult(ctx context.Context, in port.ValidationResultInput) (port.ValidationVerdict, error) {
	return port.ValidationVerdict{}, nil
}
func (f *fakeResponsesRuntime) TransformRequest(ctx context.Context, in port.TransformRequestInput) (port.UpstreamHttpSpec, error) {
	return port.UpstreamHttpSpec{}, nil
}
func (f *fakeResponsesRuntime) TransformResponse(ctx context.Context, in port.TransformResponseInput) (port.NormalizedInferenceResponse, error) {
	if in.Modality != "RESPONSES" {
		return port.NormalizedInferenceResponse{}, errFakeModality
	}
	return port.NormalizedInferenceResponse{
		NormalizedResponseJSON: []byte(`{"id":"resp_1","model":"gpt-up","output":[{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"q\":\"x\"}"},{"type":"message","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":3,"output_tokens":4}}`),
		Usage:                  &port.NormalizedUsage{InputTokens: 3, OutputTokens: 4, Accuracy: port.UsageAccuracyExact},
	}, nil
}
func (f *fakeResponsesRuntime) TransformStreamChunk(ctx context.Context, in port.StreamChunkInput) (port.StreamChunkOutput, error) {
	if f.used >= len(f.frames) {
		return port.StreamChunkOutput{StreamCompleted: f.used > 0}, nil
	}
	frame := f.frames[f.used]
	f.used++
	return port.StreamChunkOutput{
		NormalizedSSEFrames: [][]byte{frame},
		IncrementalUsage:    &port.NormalizedUsage{InputTokens: 3, OutputTokens: 4, Accuracy: port.UsageAccuracyExact},
		StreamCompleted:     f.used >= len(f.frames),
	}, nil
}
func (f *fakeResponsesRuntime) NormalizeError(ctx context.Context, in port.NormalizeErrorInput) (port.CanonicalProviderError, error) {
	return port.CanonicalProviderError{}, nil
}
func (f *fakeResponsesRuntime) ExtractUsage(ctx context.Context, in port.ExtractUsageInput) (port.NormalizedUsage, error) {
	return port.NormalizedUsage{}, nil
}
func (f *fakeResponsesRuntime) InspectNativeRequest(ctx context.Context, in port.NativeRequestInput) (port.NativeRoutingHints, error) {
	return port.NativeRoutingHints{}, nil
}

var errFakeModality = errString("fake runtime: expected RESPONSES modality")

type errString string

func (e errString) Error() string { return string(e) }

// AC-003-04 (host translation): 2-turn function_call loop frames
// become chat tool_call deltas + finish_reason tool_calls + [DONE].
func TestTPIMP0067UpwardStreamTranslatesFunctionCallLoop(t *testing.T) {
	ctx := context.Background()
	frames := [][]byte{
		[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"model\":\"gpt-up\",\"created_at\":1700000000}}\n\n"),
		[]byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"lookup\",\"arguments\":\"\"}}\n\n"),
		[]byte("event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"call_id\":\"call_1\",\"delta\":\"{\\\"q\\\":\\\"x\\\"}\"}\n\n"),
		[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n"),
		[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"model\":\"gpt-up\",\"usage\":{\"input_tokens\":3,\"output_tokens\":4}}}\n\n"),
	}
	rt := newUpwardChatRuntime(&fakeResponsesRuntime{frames: frames}, "req_abc")
	var out bytes.Buffer
	state := []byte(nil)
	for {
		chunk, err := rt.TransformStreamChunk(ctx, port.StreamChunkInput{
			RequestID: "req_abc", SessionState: state, RawUpstreamChunk: []byte("x"),
		})
		if err != nil {
			t.Fatal(err)
		}
		state = chunk.NextSessionState
		for _, f := range chunk.NormalizedSSEFrames {
			out.Write(f)
		}
		if chunk.StreamCompleted {
			break
		}
		if out.Len() > 1<<20 {
			t.Fatal("translator loop did not terminate")
		}
	}
	body := out.String()
	for _, needle := range []string{
		"chat.completion.chunk",
		`"tool_calls"`,
		`"id":"call_1"`,
		`"name":"lookup"`,
		`"content":"done"`,
		`"finish_reason":"tool_calls"`,
		`"prompt_tokens":3`,
		"data: [DONE]",
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("translated stream missing %q\nbody=%s", needle, body)
		}
	}
	if strings.Contains(body, "response.output_text") || strings.Contains(body, "response.completed") {
		t.Fatalf("responses events must not leak to chat caller\nbody=%s", body)
	}
}

// AC-003-01 sync translation: Responses JSON -> chat.completion.
func TestTPIMP0067UpwardSyncTranslatesResponsesJSON(t *testing.T) {
	ctx := context.Background()
	rt := newUpwardChatRuntime(&fakeResponsesRuntime{}, "req_abc")
	out, err := rt.TransformResponse(ctx, port.TransformResponseInput{RequestID: "req_abc", Modality: "CHAT"})
	if err != nil {
		t.Fatal(err)
	}
	body := string(out.NormalizedResponseJSON)
	for _, needle := range []string{`"object":"chat.completion"`, `"tool_calls"`, `"finish_reason":"tool_calls"`, `"content":"done"`} {
		if !strings.Contains(body, needle) {
			t.Fatalf("sync translation missing %q in %s", needle, body)
		}
	}
	if out.Usage == nil || out.Usage.InputTokens != 3 || out.Usage.OutputTokens != 4 {
		t.Fatalf("usage must pass through untouched, got %+v", out.Usage)
	}
}

func TestTPIMP0067UpwardGatingAndBodyBuild(t *testing.T) {
	// DEV-D pins (Tech Lead ruling, superseding exact-"true" rule):
	// override-present enables, base-present enables, absent disables,
	// differently-named key does not enable.
	mkTarget := func(overrides, base map[string]string) *snapshot.ResolvedTarget {
		return &snapshot.ResolvedTarget{
			Deployment: &snapshot.ModelDeploymentView{
				UpstreamModelName:   "gpt-up",
				CapabilityOverrides: overrides,
			},
			LogicalModel: &snapshot.LogicalModelView{BaseCapabilities: base},
		}
	}
	if !deploymentRequiresResponses(mkTarget(map[string]string{"requires_responses_for_reasoning_tools": "VERIFIED"}, nil)) {
		t.Fatal("deployment override present must enable upward adaptation")
	}
	if !deploymentRequiresResponses(mkTarget(nil, map[string]string{"requires_responses_for_reasoning_tools": "TESTED"})) {
		t.Fatal("logical-model base present (no override) must enable upward adaptation")
	}
	if deploymentRequiresResponses(mkTarget(nil, nil)) {
		t.Fatal("flag absent in both maps must disable upward adaptation")
	}
	if deploymentRequiresResponses(mkTarget(map[string]string{"requires_responses_for_reasoning_tools_typo": "VERIFIED"}, nil)) {
		t.Fatal("differently-named key must not enable upward adaptation")
	}
	if deploymentRequiresResponses(mkTarget(map[string]string{"tool_calling": "VERIFIED"}, nil)) {
		t.Fatal("unrelated capability key must not enable upward adaptation")
	}

	target := mkTarget(map[string]string{"requires_responses_for_reasoning_tools": "VERIFIED"}, nil)
	req := &chatCompletionIngressRequest{ReasoningEffort: "high", Tools: []any{map[string]any{"type": "function"}}}
	if !chatRequestNeedsUpwardAdaptation(req, target) {
		t.Fatal("tools+high reasoning on flagged deployment must adapt upward")
	}
	req.ReasoningEffort = "none"
	if chatRequestNeedsUpwardAdaptation(req, target) {
		t.Fatal("reasoning none must not adapt upward")
	}
	req.ReasoningEffort = "high"
	req.Tools = nil
	if chatRequestNeedsUpwardAdaptation(req, target) {
		t.Fatal("no tools must not adapt upward")
	}

	built, err := buildUpwardResponsesBody([]byte(`{"model":"alias","messages":[{"role":"system","content":"sys"},{"role":"user","content":[{"type":"text","text":"hi"}]},{"role":"assistant","content":"","tool_calls":[{"id":"call_9","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_9","content":"sunny"}],"tools":[{"type":"function"}],"reasoning_effort":"high","max_completion_tokens":77,"stream":true}`), "gpt-up")
	if err != nil {
		t.Fatal(err)
	}
	s := string(built)
	for _, needle := range []string{`"model":"gpt-up"`, `"store":false`, `"effort":"high"`, `"max_output_tokens":77`, `"function_call_output"`, `"call_9"`, `"sunny"`, `"input_text"`} {
		if !strings.Contains(s, needle) {
			t.Fatalf("upward body missing %q in %s", needle, s)
		}
	}
	if strings.Contains(s, `"messages"`) || strings.Contains(s, "reasoning_effort") {
		t.Fatalf("upward body leaked chat shape: %s", s)
	}
}

func TestTPIMP0067RemoteMCPAllowlist(t *testing.T) {
	tools := []any{map[string]any{"type": "mcp", "server_url": "https://ext.example/mcp"}}
	key := &snapshot.VirtualKeyView{}
	if got := deniedRemoteMCPServerURL(tools, key); got != "https://ext.example/mcp" {
		t.Fatalf("unallowlisted MCP URL must deny, got %q", got)
	}
	key.AllowedMCPTools = []string{"https://ext.example/mcp"}
	if got := deniedRemoteMCPServerURL(tools, key); got != "" {
		t.Fatalf("allowlisted MCP URL must pass, got %q", got)
	}
	fnTools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}}
	if got := deniedRemoteMCPServerURL(fnTools, key); got != "" {
		t.Fatalf("function tools must pass, got %q", got)
	}
}

// R4/O1/O2/O4 pins (Code Reviewer TP-IMP-0067): cross-vendor family
// enforcement inputs, DEV-D tier-only acceptance, upward passthrough
// and unsupported-field rejection, malformed conversation object.
func TestTPIMP0067CrossVendorAndStrictnessPins(t *testing.T) {
	if got := vendorFamilyOf("OPENAI_ENCRYPTED_REASONING"); got != "OPENAI" {
		t.Fatalf("vendorFamilyOf OPENAI_ENCRYPTED_REASONING = %q", got)
	}
	if got := vendorFamilyOf("NONE"); got != "" {
		t.Fatalf("vendorFamilyOf NONE = %q, want empty", got)
	}
	openaiTarget := &snapshot.ResolvedTarget{Connection: &snapshot.ProviderConnectionView{AdapterSlug: "@tanpopo/openai"}}
	azureTarget := &snapshot.ResolvedTarget{Connection: &snapshot.ProviderConnectionView{AdapterSlug: "@tanpopo/azure-openai"}}
	anthropicTarget := &snapshot.ResolvedTarget{Adapter: &snapshot.ProviderAdapterView{AdapterSlug: "@tanpopo/anthropic"}}
	if targetVendorFamily(azureTarget) != "OPENAI" {
		t.Fatal("azure slug must map to the OPENAI family")
	}
	binding := &responsesThreadBinding{storedFamilies: map[string]bool{"OPENAI": true}}
	if crossVendorSignatureMismatch(binding, openaiTarget) || crossVendorSignatureMismatch(binding, azureTarget) {
		t.Fatal("same-family (openai/azure) replay must be allowed")
	}
	if !crossVendorSignatureMismatch(binding, anthropicTarget) {
		t.Fatal("cross-vendor replay must mismatch")
	}
	if !crossVendorSignatureMismatch(binding, &snapshot.ResolvedTarget{}) {
		t.Fatal("unknown target family must fail closed")
	}

	// O1: non-tier values (incl. "TRUE") never enable adaptation.
	truthy := &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
		CapabilityOverrides: map[string]string{"requires_responses_for_reasoning_tools": "TRUE"},
	}}
	if deploymentRequiresResponses(truthy) {
		t.Fatal(`"TRUE" must not enable upward adaptation (tiers only)`)
	}

	// O4: conversation object without id is malformed.
	if _, err := parseStrictResponsesRequest([]byte(`{"model":"m","input":"hi","conversation":{}}`)); err == nil {
		t.Fatal("conversation object without id must be rejected")
	}
	if _, err := parseStrictResponsesRequest([]byte(`{"model":"m","input":"hi","conversation":{"id":"cnv_x"}}`)); err != nil {
		t.Fatalf("conversation object with id must parse: %v", err)
	}

	// O2: tool_choice/parallel_tool_calls pass through; penalties reject.
	built, err := buildUpwardResponsesBody([]byte(`{"model":"a","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function"}],"reasoning_effort":"high","tool_choice":"auto","parallel_tool_calls":false}`), "gpt-up")
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{`"tool_choice":"auto"`, `"parallel_tool_calls":false`} {
		if !strings.Contains(string(built), needle) {
			t.Fatalf("upward body missing %q in %s", needle, built)
		}
	}
	if _, err := buildUpwardResponsesBody([]byte(`{"model":"a","messages":[{"role":"user","content":"hi"}],"presence_penalty":0.5}`), "gpt-up"); err == nil {
		t.Fatal("non-zero presence_penalty must reject upward adaptation")
	}
}
