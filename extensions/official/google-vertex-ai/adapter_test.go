// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package googlevertexai_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/declarative"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

func TestGoogleVertexAiRequestContract(t *testing.T) {
	manifest, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := declarative.ParseDeclarativeManifestYAML(manifest)
	if err != nil {
		t.Fatalf("parse google-vertex-ai manifest: %v", err)
	}
	probe, err := runtime.BuildValidationProbe(context.Background(), port.ValidationProbeInput{
		RequestID:       "google-vertex-ai-probe-contract",
		ConfigJSON:      `{"endpoint_base_url":"https://europe-west4-aiplatform.googleapis.com/v1/projects/test-project/locations/europe-west4/endpoints/openai"}`,
		SecretSlotNames: []string{"oauth_token"},
	})
	if err != nil {
		t.Fatalf("BuildValidationProbe: %v", err)
	}
	if probe.Method != "GET" || probe.TargetURL != "https://europe-west4-aiplatform.googleapis.com/v1/projects/test-project/locations/europe-west4/endpoints/openai/v1/models" {
		t.Fatalf("unexpected google-vertex-ai validation probe: %s %q", probe.Method, probe.TargetURL)
	}
	got, err := runtime.TransformRequest(context.Background(), port.TransformRequestInput{
		RequestID:             "google-vertex-ai-contract",
		ConfigJSON:            `{"endpoint_base_url":"https://europe-west4-aiplatform.googleapis.com/v1/projects/test-project/locations/europe-west4/endpoints/openai"}`,
		NormalizedRequestJSON: []byte(`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hello"}]}`),
		SecretSlotRefs:        map[string]string{"oauth_token": "slot_ref:oauth_token"},
	})
	if err != nil {
		t.Fatalf("TransformRequest: %v", err)
	}
	if got.Method != "POST" || got.TargetURL != "https://europe-west4-aiplatform.googleapis.com/v1/projects/test-project/locations/europe-west4/endpoints/openai/v1/chat/completions" {
		t.Fatalf("request = %s %q, want POST %q", got.Method, got.TargetURL, "https://europe-west4-aiplatform.googleapis.com/v1/projects/test-project/locations/europe-west4/endpoints/openai/v1/chat/completions")
	}
	if !strings.Contains(string(manifest), "google-vertex-ai") {
		t.Fatal("manifest missing slug")
	}
	report, err := testharness.TestExtension(context.Background(), testharness.TestOptions{Dir: "."})
	if err != nil {
		t.Fatalf("execute package cassette contracts: %v", err)
	}
	if report.Status != "PASSED" || report.CasesFailed != 0 || report.CasesPassed != 8 {
		t.Fatalf("unexpected cassette report: %+v", report)
	}
}
