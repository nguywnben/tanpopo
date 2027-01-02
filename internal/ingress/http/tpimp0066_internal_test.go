// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/port"
)

func TestTPIMP0066ParseGeminiTopLevelPath(t *testing.T) {
	good := map[string]string{
		"/v1beta/models/gemini-2.5-pro:generateContent":                          "/v1beta/models/gemini-2.5-pro:generateContent",
		"/v1beta/models/gemini-2.5-pro:streamGenerateContent":                    "/v1beta/models/gemini-2.5-pro:streamGenerateContent",
		"/v1beta/models/gemini-2.5-flash:countTokens":                            "/v1beta/models/gemini-2.5-flash:countTokens",
		"/v1beta/models/gemini-2.5-flash:embedContent":                           "/v1beta/models/gemini-2.5-flash:embedContent",
		"/v1beta/models/publishers/google/models/gemini-2.5-pro:generateContent": "/v1beta/models/publishers/google/models/gemini-2.5-pro:generateContent",
		"/v1beta/interactions":                                                   "/v1beta/interactions",
	}
	for in, want := range good {
		got, ok := parseGeminiTopLevelPath(in)
		if !ok || got != want {
			t.Fatalf("parseGeminiTopLevelPath(%q) = %q,%v want %q,true", in, got, ok, want)
		}
	}
	bad := []string{
		"/v1beta/models/gemini-2.5-pro:batchGenerateContent",
		"/v1beta/models/gemini-2.5-pro",
		"/v1beta/models/:generateContent",
		"/v1beta/models/gemini-2.5-pro:",
		"/v1beta/models/../admin:generateContent",
		"/v1beta/models/a:b:generateContent",
		"/v1beta/other:generateContent",
		"/v1/messages",
	}
	for _, in := range bad {
		if got, ok := parseGeminiTopLevelPath(in); ok {
			t.Fatalf("parseGeminiTopLevelPath(%q) unexpectedly ok -> %q", in, got)
		}
	}
}

func TestTPIMP0066VendorErrorTranslation(t *testing.T) {
	canonical := []byte(`{"error":{"code":"disallowed_beta_header","type":"invalid_request_error","message":"anthropic-beta header is not allowlisted.","request_id":"req_x","retryable":false}}`)
	anth, ok := translateCanonicalToVendor("anthropic", http.StatusBadRequest, canonical)
	if !ok || !strings.Contains(string(anth), `"type":"error"`) || !strings.Contains(string(anth), `"type":"invalid_request_error"`) {
		t.Fatalf("anthropic translation failed: %s", anth)
	}
	if strings.Contains(string(anth), "disallowed_beta_header") || strings.Contains(string(anth), "canonical") {
		t.Fatalf("canonical code leaked into anthropic envelope: %s", anth)
	}
	goo, ok := translateCanonicalToVendor("gemini", http.StatusBadRequest, canonical)
	if !ok || !strings.Contains(string(goo), `"status":"INVALID_ARGUMENT"`) || !strings.Contains(string(goo), `"code":400`) {
		t.Fatalf("google translation failed: %s", goo)
	}
	leaky := []byte(`{"error":{"code":"x","type":"api_error","message":"bad vk_tp_secret_key","request_id":"req_x","retryable":false}}`)
	scrubbed, ok := translateCanonicalToVendor("anthropic", http.StatusInternalServerError, leaky)
	if !ok || strings.Contains(string(scrubbed), "vk_tp_") {
		t.Fatalf("vendor message must scrub vk substrings: %s", scrubbed)
	}
	if _, ok := translateCanonicalToVendor("gemini", http.StatusBadRequest, []byte(`not json`)); ok {
		t.Fatalf("non-canonical body must not translate")
	}
	if got := anthropicErrorType(529, "api_error"); got != "overloaded_error" {
		t.Fatalf("529 must map to overloaded_error, got %q", got)
	}
	if got := googleErrorStatus(429); got != "RESOURCE_EXHAUSTED" {
		t.Fatalf("429 must map to RESOURCE_EXHAUSTED, got %q", got)
	}
}

func TestTPIMP0066SpecializedParsers(t *testing.T) {
	if _, reject := parseFIMRequest([]byte(`{"model":"m","prompt":"def ","suffix":"):"}`)); reject != nil {
		t.Fatalf("valid FIM rejected: %+v", reject)
	}
	if _, reject := parseFIMRequest([]byte(`{"model":"m","suffix":"x"}`)); reject == nil || reject.code != "invalid_request_error" {
		t.Fatalf("FIM without prompt must reject invalid_request_error, got %+v", reject)
	}
	if _, reject := parseFIMRequest([]byte(`{"model":"m","prompt":"x","stream":"yes"}`)); reject == nil {
		t.Fatalf("FIM non-bool stream must reject")
	}
	if _, reject := parseFIMRequest([]byte(`{"model":"m","prompt":"x","max_tokens":0}`)); reject == nil {
		t.Fatalf("FIM max_tokens=0 must reject")
	}
	if _, reject := parseDecisionsRequest([]byte(`{"model":"m","input":"q","options":["a","b"]}`)); reject != nil {
		t.Fatalf("valid decisions rejected: %+v", reject)
	}
	for _, body := range []string{
		`{"model":"m","input":"q"}`,
		`{"model":"m","input":"q","options":[]}`,
		`{"model":"m","input":"q","options":"nope"}`,
	} {
		if _, reject := parseDecisionsRequest([]byte(body)); reject == nil || reject.code != "invalid_decision_options" || reject.status != http.StatusBadRequest {
			t.Fatalf("decisions %s must reject invalid_decision_options, got %+v", body, reject)
		}
	}
	many := `{"model":"m","input":"q","options":[` + strings.Repeat(`"o",`, 65)[:len(strings.Repeat(`"o",`, 65))-1] + `]}`
	if _, reject := parseDecisionsRequest([]byte(many)); reject == nil || reject.code != "invalid_decision_options" {
		t.Fatalf("65 options must reject invalid_decision_options, got %+v", reject)
	}
	if _, reject := parseDecisionsRequest([]byte(`{"model":"m","input":"q","options":["a"],"calibration_temp":"hot"}`)); reject == nil || reject.code != "invalid_request_error" {
		t.Fatalf("string calibration_temp must reject, got %+v", reject)
	}
	if _, reject := parseModerationsRequest([]byte(`{"model":"m","input":"hello"}`)); reject != nil {
		t.Fatalf("valid moderation rejected: %+v", reject)
	}
	if _, reject := parseModerationsRequest([]byte(`{"model":"m","input":[{"type":"text","text":"hi"}]}`)); reject != nil {
		t.Fatalf("multimodal moderation rejected: %+v", reject)
	}
	if _, reject := parseModerationsRequest([]byte(`{"model":"m","input":""}`)); reject == nil {
		t.Fatalf("empty moderation input must reject")
	}
	if _, reject := parseModerationsRequest([]byte(`{"model":"m"}`)); reject == nil {
		t.Fatalf("missing moderation input must reject")
	}
}

func TestTPIMP0066DeploymentZeroAttested(t *testing.T) {
	base := func(pricingJSON, billing string, selfHosted bool) *snapshot.ResolvedTarget {
		return &snapshot.ResolvedTarget{
			Deployment: &snapshot.ModelDeploymentView{PricingJSON: pricingJSON, Pricing: snapshot.PricingNanoUSD{SelfHostedZeroRate: selfHosted}},
			Connection: &snapshot.ProviderConnectionView{BillingMode: billing},
		}
	}
	cases := []struct {
		name   string
		target *snapshot.ResolvedTarget
		want   bool
	}{
		{"commercial flag", base(`{"commercial_zero_rate":true}`, "COMMERCIAL_API", false), true},
		{"commercial posture", base(`{"zero_cost_posture":"COMMERCIAL_ZERO_RATE"}`, "COMMERCIAL_API", false), true},
		{"self-hosted posture", base(`{"zero_cost_posture":"SELF_HOSTED_ZERO_COST"}`, "COMMERCIAL_API", false), true},
		{"self-hosted zero cost flag", base(`{"self_hosted_zero_cost":true}`, "SELF_HOSTED_INFRA", false), true},
		{"self-hosted rate+billing", base(`{}`, "SELF_HOSTED_INFRA", true), true},
		{"plain unpriced", base(`{}`, "COMMERCIAL_API", false), false},
		{"posture none", base(`{"zero_cost_posture":"NONE"}`, "COMMERCIAL_API", false), false},
		{"self-hosted rate on commercial", base(`{}`, "COMMERCIAL_API", true), false},
	}
	for _, tc := range cases {
		if got := deploymentZeroAttested(tc.target); got != tc.want {
			t.Fatalf("%s: attested=%v want %v", tc.name, got, tc.want)
		}
	}
	if deploymentZeroAttested(nil) {
		t.Fatalf("nil target must not attest")
	}
}

func TestTPIMP0066FinalizeSpecializedJSONAndChatGuard(t *testing.T) {
	chatNorm := port.NormalizedInferenceResponse{
		NormalizedResponseJSON: []byte(`{"object":"chat.completion","model":"m","choices":[]}`),
		Usage:                  &port.NormalizedUsage{InputTokens: 1, OutputTokens: 1, Accuracy: port.UsageAccuracyExact},
	}
	if _, err := finalizeSpecializedJSON("/v1/fim/completions", "m", chatNorm); err == nil {
		t.Fatalf("chat.completion downgrade must fail finalize")
	}
	modNorm := port.NormalizedInferenceResponse{
		NormalizedResponseJSON: []byte(`{"id":"modr_1","results":[{"flagged":false}]}`),
		UpstreamModelID:        "omni-mod",
		Usage:                  &port.NormalizedUsage{InputTokens: 4, OutputTokens: 0, Accuracy: port.UsageAccuracyExact},
	}
	out, err := finalizeSpecializedJSON("/v1/moderations", "omni-moderation-latest", modNorm)
	if err != nil {
		t.Fatalf("valid moderation finalize failed: %v", err)
	}
	if !strings.Contains(string(out), `"omni-mod"`) {
		t.Fatalf("model fill failed: %s", out)
	}
	badMod := port.NormalizedInferenceResponse{
		NormalizedResponseJSON: []byte(`{"id":"modr_1","results":{"flagged":false}}`),
	}
	if _, err := finalizeSpecializedJSON("/v1/moderations", "m", badMod); err == nil {
		t.Fatalf("non-array moderations results must fail finalize")
	}
	chatURLs := []string{
		"https://api.example.com/v1/chat/completions",
		"http://127.0.0.1:9/chat/completions?x=1",
	}
	for _, u := range chatURLs {
		if !specializedTargetLooksLikeChat(u) {
			t.Fatalf("%q must look like chat target", u)
		}
	}
	okURLs := []string{
		"https://api.example.com/v1/fim/completions",
		"https://api.example.com/v1/completions",
		"https://api.example.com/v1/moderations",
	}
	for _, u := range okURLs {
		if specializedTargetLooksLikeChat(u) {
			t.Fatalf("%q must not look like chat target", u)
		}
	}
}
