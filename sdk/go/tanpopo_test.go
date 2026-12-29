// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tanpopo_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	tanpopo "github.com/nguywnben/tanpopo/sdk/go"
)

type echoProvider struct{}

func (echoProvider) BuildValidationProbe(_ context.Context, _ tanpopo.ValidationProbeInput) (tanpopo.UpstreamHttpSpec, error) {
	return tanpopo.UpstreamHttpSpec{Method: "GET", TargetURL: "https://api.example.com/v1/models"}, nil
}
func (echoProvider) VerifyValidationResult(_ context.Context, _ tanpopo.ValidationResultInput) (tanpopo.ValidationVerdict, error) {
	return tanpopo.ValidationVerdict{Valid: true}, nil
}
func (echoProvider) TransformRequest(_ context.Context, in tanpopo.TransformRequestInput) (tanpopo.UpstreamHttpSpec, error) {
	ref := tanpopo.NewHostSecretRef("api_key")
	spec := tanpopo.UpstreamHttpSpec{
		Method:               "POST",
		TargetURL:            "https://api.example.com/v1/chat/completions",
		BodyBytes:            in.NormalizedRequestJSON,
		CredentialInjections: []tanpopo.CredentialInjectInstruction{ref.HeaderInjection("Authorization", "Bearer ")},
	}
	return spec, spec.Validate()
}
func (echoProvider) TransformResponse(_ context.Context, _ tanpopo.TransformResponseInput) (tanpopo.NormalizedInferenceResponse, error) {
	return tanpopo.NormalizedInferenceResponse{}, nil
}
func (echoProvider) TransformStreamChunk(_ context.Context, _ tanpopo.StreamChunkInput) (tanpopo.StreamChunkOutput, error) {
	return tanpopo.StreamChunkOutput{}, nil
}
func (echoProvider) NormalizeError(_ context.Context, _ tanpopo.NormalizeErrorInput) (tanpopo.CanonicalProviderError, error) {
	return tanpopo.CanonicalProviderError{CanonicalCode: "upstream"}, nil
}
func (echoProvider) ExtractUsage(_ context.Context, _ tanpopo.ExtractUsageInput) (tanpopo.NormalizedUsage, error) {
	return tanpopo.NormalizedUsage{Accuracy: tanpopo.UsageAccuracyExact}, nil
}
func (echoProvider) InspectNativeRequest(_ context.Context, _ tanpopo.NativeRequestInput) (tanpopo.NativeRoutingHints, error) {
	return tanpopo.NativeRoutingHints{}, nil
}

func TestHandleDispatchTransformRequest(t *testing.T) {
	payload, _ := json.Marshal(tanpopo.TransformRequestInput{
		RequestID: "r1", ConfigJSON: "{}", NormalizedRequestJSON: []byte(`{"model":"m"}`),
	})
	out, err := tanpopo.Handle(context.Background(), echoProvider{}, "transform_request", payload)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	var spec tanpopo.UpstreamHttpSpec
	if err := json.Unmarshal(out, &spec); err != nil {
		t.Fatalf("decode spec: %v", err)
	}
	if spec.Method != "POST" || len(spec.CredentialInjections) != 1 {
		t.Fatalf("unexpected spec: %+v", spec)
	}
	if spec.CredentialInjections[0].SecretSlotName != "api_key" {
		t.Fatalf("injection must reference slot by name only: %+v", spec.CredentialInjections[0])
	}
}

func TestHandleEnvelopeFormAndUnsupportedOp(t *testing.T) {
	env := []byte(`{"op":"transform_request","input":{"request_id":"r2","config_json":"{}","normalized_request_json":"e30="}}`)
	out, err := tanpopo.Handle(context.Background(), echoProvider{}, "transform", env)
	if err != nil {
		t.Fatalf("Handle envelope: %v", err)
	}
	if !strings.Contains(string(out), "api.example.com") {
		t.Fatalf("unexpected envelope output: %s", out)
	}
	if _, err := tanpopo.Handle(context.Background(), echoProvider{}, "no_such_op", []byte(`{}`)); !errors.Is(err, tanpopo.ErrUnsupportedOp) {
		t.Fatalf("expected ErrUnsupportedOp, got %v", err)
	}
}

func TestCredentialValidationRejectsCookie(t *testing.T) {
	bad := tanpopo.CredentialInjectInstruction{
		SecretSlotName: "api_key", TargetLocation: tanpopo.TargetHeader, FieldName: "Cookie",
	}
	if err := bad.Validate(); !errors.Is(err, tanpopo.ErrProhibitedCookie) {
		t.Fatalf("expected cookie rejection, got %v", err)
	}
	good := tanpopo.NewHostSecretRef("api_key").HeaderInjection("Authorization", "Bearer ")
	if err := good.Validate(); err != nil {
		t.Fatalf("valid injection rejected: %v", err)
	}
}

func TestMediaUsageJSONUsesIntegerMillis(t *testing.T) {
	raw, err := json.Marshal(tanpopo.MediaUsage{AudioInputMillis: 1236})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"audio_input_millis":1236`) {
		t.Fatalf("unexpected media usage json: %s", raw)
	}
	if strings.Contains(string(raw), "seconds") {
		t.Fatalf("deprecated float seconds field leaked: %s", raw)
	}
}
