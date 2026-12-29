// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"errors"
	"strings"
	"testing"
)

func TestNutritionLabelComputeAndVerifyMatch(t *testing.T) {
	t.Parallel()
	actual := ComputeNutritionLabel(NutritionInput{
		ExecutionTier:       ExecutionTierWasmSandboxT2,
		MaxMemoryMib:        16,
		AllowedEgressHosts:  []string{"API.Example.com", "api.example.com", "cdn.example.com"},
		SecretSlots:         []string{"primary_api_key"},
		UISlots:             []string{"settings_form"},
		SPDXLicense:         "Apache-2.0",
		CycloneDXSBOMSHA256: strings.Repeat("A", 64),
		TrustTier:           "VERIFIED_PARTNER",
	})
	if len(actual.AllowedEgressHosts) != 2 || actual.AllowedEgressHosts[0] != "api.example.com" {
		t.Fatalf("egress hosts not normalized: %v", actual.AllowedEgressHosts)
	}
	if actual.CycloneDXSBOMSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("sbom digest not lowercased: %q", actual.CycloneDXSBOMSHA256)
	}
	declared := actual
	if err := VerifyNutritionLabel(declared, actual); err != nil {
		t.Fatalf("matching label must verify: %v", err)
	}
}

func TestNutritionLabelMismatchFailsClosed(t *testing.T) {
	t.Parallel()
	actual := ComputeNutritionLabel(NutritionInput{
		ExecutionTier:      ExecutionTierWasmSandboxT2,
		AllowedEgressHosts: []string{"api.example.com", "evil.example.net"},
		SecretSlots:        []string{"primary_api_key"},
		InspectRequestBody: true,
	})
	declared := actual
	declared.AllowedEgressHosts = []string{"api.example.com"}
	declared.InspectRequestBody = false
	err := VerifyNutritionLabel(declared, actual)
	if !errors.Is(err, ErrNutritionMismatch) {
		t.Fatalf("expected ErrNutritionMismatch, got %v", err)
	}
	if !strings.Contains(err.Error(), "allowed_egress_hosts") || !strings.Contains(err.Error(), "inspect_request_body") {
		t.Fatalf("mismatch must name contradicting fields, got: %v", err)
	}
}

func TestComputeDeltaPCategoriesAndUISlots(t *testing.T) {
	t.Parallel()
	prev := PermissionSet{ExecutionTier: ExecutionTierDeclarativeT1, AllowedHosts: []string{"a.example.com"}}
	next := prev
	next.AllowedHosts = []string{"a.example.com", "b.example.com"}
	d := ComputeDeltaP(prev, next,
		[]string{"PROVIDER_ADAPTER"}, []string{"PROVIDER_ADAPTER", "GUARDRAIL_PROCESSOR"},
		[]string{"settings_form"}, []string{"settings_form", "dashboard_widget"})
	if d.IsEmpty() {
		t.Fatal("expected non-empty DeltaP")
	}
	if len(d.AddedCategories) != 1 || d.AddedCategories[0] != "GUARDRAIL_PROCESSOR" {
		t.Fatalf("added categories wrong: %v", d.AddedCategories)
	}
	if len(d.AddedUISlots) != 1 || d.AddedUISlots[0] != "dashboard_widget" {
		t.Fatalf("added ui slots wrong: %v", d.AddedUISlots)
	}
	if len(d.Permission.AddedHosts) != 1 {
		t.Fatalf("permission delta wrong: %+v", d.Permission)
	}
	empty := ComputeDeltaP(prev, prev, []string{"PROVIDER_ADAPTER"}, []string{"provider_adapter"}, nil, nil)
	if !empty.IsEmpty() {
		t.Fatalf("identical manifests must yield empty DeltaP, got %+v", empty)
	}
}
