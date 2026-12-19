// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package xai_test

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

func TestXaiRequestContract(t *testing.T) {
	manifest, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := declarative.ParseDeclarativeManifestYAML(manifest)
	if err != nil {
		t.Fatalf("parse xai manifest: %v", err)
	}
	probe, err := runtime.BuildValidationProbe(context.Background(), port.ValidationProbeInput{
		RequestID:       "xai-probe-contract",
		ConfigJSON:      `{"endpoint_base_url":"https://api.x.ai"}`,
		SecretSlotNames: []string{"api_key"},
	})
	if err != nil {
		t.Fatalf("BuildValidationProbe: %v", err)
	}
	if probe.Method != "GET" || probe.TargetURL != "https://api.x.ai/v1/models" {
		t.Fatalf("unexpected xai validation probe: %s %q", probe.Method, probe.TargetURL)
	}
	got, err := runtime.TransformRequest(context.Background(), port.TransformRequestInput{
		RequestID:             "xai-contract",
		ConfigJSON:            `{"endpoint_base_url":"https://api.x.ai"}`,
		NormalizedRequestJSON: []byte(`{"model":"grok-4","messages":[{"role":"user","content":"hello"}]}`),
		SecretSlotRefs:        map[string]string{"api_key": "slot_ref:api_key"},
	})
	if err != nil {
		t.Fatalf("TransformRequest: %v", err)
	}
	if got.Method != "POST" || got.TargetURL != "https://api.x.ai/v1/chat/completions" {
		t.Fatalf("request = %s %q, want POST %q", got.Method, got.TargetURL, "https://api.x.ai/v1/chat/completions")
	}
	if !strings.Contains(string(manifest), "xai") {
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
