// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrNutritionMismatch is the canonical provenance_nutrition_mismatch (422)
// condition (AC-105-02): catalog-declared security attributes contradict the
// attributes recomputed from the package manifest and Wasm evidence.
var ErrNutritionMismatch = errors.New("installer: security nutrition label mismatch")

// NutritionLabel is the Security Nutrition Label (FEAT-105): fixed security
// attributes recomputed at staging time from manifest.yaml and the Wasm
// ImportSection evidence, then compared against catalog metadata.
type NutritionLabel struct {
	ExecutionTier       string   `json:"execution_tier"`
	MaxMemoryMib        int      `json:"max_memory_mib"`
	InspectRequestBody  bool     `json:"inspect_request_body"`
	InspectResponseBody bool     `json:"inspect_response_body"`
	AllowedEgressHosts  []string `json:"allowed_egress_hosts"`
	SecretSlots         []string `json:"secret_slots"`
	UISlots             []string `json:"ui_slots"`
	SPDXLicense         string   `json:"spdx_license"`
	CycloneDXSBOMSHA256 string   `json:"cyclonedx_sbom_sha256"`
	TrustTier           string   `json:"trust_tier"`
}

// NutritionInput carries the manifest-derived facts used to recompute a label.
type NutritionInput struct {
	ExecutionTier       string
	MaxMemoryMib        int
	InspectRequestBody  bool
	InspectResponseBody bool
	AllowedEgressHosts  []string
	SecretSlots         []string
	UISlots             []string
	SPDXLicense         string
	CycloneDXSBOMSHA256 string
	TrustTier           string
}

// ComputeNutritionLabel recomputes the Security Nutrition Label deterministically
// from manifest-derived inputs, normalizing host/slot sets (lowercase hosts,
// sorted, deduplicated) exactly like the permission normalizer.
func ComputeNutritionLabel(in NutritionInput) NutritionLabel {
	return NutritionLabel{
		ExecutionTier:       strings.TrimSpace(in.ExecutionTier),
		MaxMemoryMib:        in.MaxMemoryMib,
		InspectRequestBody:  in.InspectRequestBody,
		InspectResponseBody: in.InspectResponseBody,
		AllowedEgressHosts:  normalizeLabelHosts(in.AllowedEgressHosts),
		SecretSlots:         normalizeLabelSet(in.SecretSlots),
		UISlots:             normalizeLabelSet(in.UISlots),
		SPDXLicense:         strings.TrimSpace(in.SPDXLicense),
		CycloneDXSBOMSHA256: strings.ToLower(strings.TrimSpace(in.CycloneDXSBOMSHA256)),
		TrustTier:           strings.TrimSpace(in.TrustTier),
	}
}

// VerifyNutritionLabel fails closed with ErrNutritionMismatch (wrapping the
// mismatched field names) when a declared catalog label contradicts the
// recomputed label. Empty declared fields are treated as absent metadata and
// only contradict when the recomputed label carries a value the declaration
// explicitly got wrong; callers that require full labels must supply them.
func VerifyNutritionLabel(declared, actual NutritionLabel) error {
	var mismatched []string
	if declared.ExecutionTier != "" && declared.ExecutionTier != actual.ExecutionTier {
		mismatched = append(mismatched, "execution_tier")
	}
	if declared.MaxMemoryMib != 0 && declared.MaxMemoryMib != actual.MaxMemoryMib {
		mismatched = append(mismatched, "max_memory_mib")
	}
	// Inspect flags only contradict on escalation: a package that inspects
	// payloads while its label claims it does not (or vice versa).
	if declared.InspectRequestBody != actual.InspectRequestBody {
		mismatched = append(mismatched, "inspect_request_body")
	}
	if declared.InspectResponseBody != actual.InspectResponseBody {
		mismatched = append(mismatched, "inspect_response_body")
	}
	if !labelSetEqual(normalizeLabelHosts(declared.AllowedEgressHosts), normalizeLabelHosts(actual.AllowedEgressHosts)) {
		// An empty declaration contradicting a non-empty actual set is a
		// mismatch only when the declaration was supplied at all (non-nil
		// marker: callers pass a fully-populated label to enforce).
		if declared.AllowedEgressHosts != nil {
			mismatched = append(mismatched, "allowed_egress_hosts")
		}
	}
	if declared.SecretSlots != nil && !labelSetEqual(normalizeLabelSet(declared.SecretSlots), normalizeLabelSet(actual.SecretSlots)) {
		mismatched = append(mismatched, "secret_slots")
	}
	if declared.UISlots != nil && !labelSetEqual(normalizeLabelSet(declared.UISlots), normalizeLabelSet(actual.UISlots)) {
		mismatched = append(mismatched, "ui_slots")
	}
	if declared.SPDXLicense != "" && !strings.EqualFold(declared.SPDXLicense, actual.SPDXLicense) {
		mismatched = append(mismatched, "spdx_license")
	}
	if declared.CycloneDXSBOMSHA256 != "" && !strings.EqualFold(declared.CycloneDXSBOMSHA256, actual.CycloneDXSBOMSHA256) {
		mismatched = append(mismatched, "cyclonedx_sbom_sha256")
	}
	if declared.TrustTier != "" && declared.TrustTier != actual.TrustTier {
		mismatched = append(mismatched, "trust_tier")
	}
	if len(mismatched) > 0 {
		sort.Strings(mismatched)
		return fmt.Errorf("%w: fields %s contradict manifest/Wasm evidence", ErrNutritionMismatch, strings.Join(mismatched, ","))
	}
	return nil
}

func normalizeLabelHosts(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, h := range in {
		canon := strings.ToLower(strings.TrimSpace(h))
		if canon != "" && !seen[canon] {
			seen[canon] = true
			out = append(out, canon)
		}
	}
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}

func normalizeLabelSet(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		tr := strings.TrimSpace(s)
		if tr != "" && !seen[tr] {
			seen[tr] = true
			out = append(out, tr)
		}
	}
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}

func labelSetEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
