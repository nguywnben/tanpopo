// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package gemini_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

func loadGeminiRuntime(t *testing.T) (*wasm.Runtime, func()) {
	t.Helper()
	ctx := context.Background()
	_, vm, wasmBytes, err := testharness.ValidateExtensionDir(ctx, ".")
	if err != nil {
		t.Fatalf("ValidateExtensionDir: %v", err)
	}
	var slots []string
	for _, s := range vm.Manifest.SecretSlots {
		slots = append(slots, s.Slot)
	}
	rt, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{
		WasmBytes:           wasmBytes,
		InstallationID:      "test:" + vm.Manifest.Metadata.ID,
		PoolSize:            2,
		MemoryLimitPages:    wasm.DefaultMemoryLimitPages,
		ABIMode:             wasm.ABIModeCanonicalEnvelope,
		AllowedHosts:        vm.Manifest.Permissions.NetworkEgress.AllowedHosts,
		ApprovedSecretSlots: slots,
	})
	if err != nil {
		t.Fatalf("wasm.NewRuntime: %v", err)
	}
	return rt, func() { _ = rt.Close(context.Background()) }
}

// TestGeminiEmbeddingsOutputDimensionality covers TP-IMP-0061 / AC-009-01:
// OpenAI-style /v1/embeddings with outputDimensionality executes against the
// Gemini embedContent endpoint and normalizes back to a data[] list.
func TestGeminiEmbeddingsOutputDimensionality(t *testing.T) {
	ctx := context.Background()
	rt, cleanup := loadGeminiRuntime(t)
	defer cleanup()

	spec, err := rt.TransformRequest(ctx, port.TransformRequestInput{
		RequestID:             "gemini-embed-1",
		ConfigJSON:            `{"endpoint_base_url":"https://generativelanguage.googleapis.com"}`,
		NormalizedRequestJSON: []byte(`{"model":"gemini-embedding-001","input":"hello tanpopo","dimensions":768}`),
		SecretSlotRefs:        map[string]string{"api_key": "slot_ref:api_key"},
	})
	if err != nil {
		t.Fatalf("TransformRequest embeddings: %v", err)
	}
	if !strings.Contains(spec.TargetURL, "/models/gemini-embedding-001:embedContent") {
		t.Fatalf("unexpected embeddings target %q", spec.TargetURL)
	}
	var body map[string]any
	if err := json.Unmarshal(spec.BodyBytes, &body); err != nil {
		t.Fatalf("invalid embedContent body %q: %v", spec.BodyBytes, err)
	}
	if body["outputDimensionality"] != float64(768) {
		t.Fatalf("expected outputDimensionality 768, got %s", spec.BodyBytes)
	}
	if body["model"] != "models/gemini-embedding-001" {
		t.Fatalf("expected models/ prefixed model, got %s", spec.BodyBytes)
	}

	// Batch form routes to batchEmbedContents.
	batchSpec, err := rt.TransformRequest(ctx, port.TransformRequestInput{
		RequestID:             "gemini-embed-2",
		ConfigJSON:            `{"endpoint_base_url":"https://generativelanguage.googleapis.com"}`,
		NormalizedRequestJSON: []byte(`{"model":"gemini-embedding-001","input":["one","two"],"dimensions":256}`),
		SecretSlotRefs:        map[string]string{"api_key": "slot_ref:api_key"},
	})
	if err != nil {
		t.Fatalf("TransformRequest batch embeddings: %v", err)
	}
	if !strings.Contains(batchSpec.TargetURL, ":batchEmbedContents") {
		t.Fatalf("unexpected batch target %q", batchSpec.TargetURL)
	}
	var batchBody map[string]any
	if err := json.Unmarshal(batchSpec.BodyBytes, &batchBody); err != nil {
		t.Fatalf("invalid batch body %q: %v", batchSpec.BodyBytes, err)
	}
	reqs, _ := batchBody["requests"].([]any)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 batch requests, got %s", batchSpec.BodyBytes)
	}

	normalized, err := rt.TransformResponse(ctx, port.TransformResponseInput{
		RequestID:        "gemini-embed-1",
		HTTPStatus:       200,
		RawResponseBody:  []byte(`{"embedding":{"values":[0.1,0.2,0.3]}}`),
		Modality:         "EMBEDDINGS",
	})
	if err != nil {
		t.Fatalf("TransformResponse embeddings: %v", err)
	}
	var norm map[string]any
	if err := json.Unmarshal(normalized.NormalizedResponseJSON, &norm); err != nil {
		t.Fatalf("invalid normalized embeddings %q: %v", normalized.NormalizedResponseJSON, err)
	}
	data, _ := norm["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("expected one embedding datum, got %s", normalized.NormalizedResponseJSON)
	}
	first, _ := data[0].(map[string]any)
	vals, _ := first["embedding"].([]any)
	if len(vals) != 3 {
		t.Fatalf("expected 3 embedding values, got %s", normalized.NormalizedResponseJSON)
	}
}
