// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package engine

import "testing"

// TP-IMP-0079 governance fence conformance (FEAT-069 AC-069-01..03,
// FEAT-073 AC-073-01..03, DOM-11 spec §4.3).

func TestGovernanceFenceAC06901QuarantinedTargetUnsatisfied(t *testing.T) {
	// AC-069-01: quarantined eu-central-1 target with global.* trap and
	// unverified ZDR -> 503 residency_or_compliance_unsatisfied.
	dec := EvaluateGovernanceFence(GovernanceFenceInput{
		DataRegion:   "EU_CENTRAL_1",
		ModelName:    "global.anthropic.claude-sonnet-4",
		RequireZDR:   true,
		ZDRVerified:  false,
		RequireBAA:   true,
		BAACovered:   false,
		Environment:  "env_prod",
		LicenseClass: "Apache-2.0",
	})
	if dec.Allowed {
		t.Fatalf("expected denial, got allowed: %+v", dec)
	}
	if dec.Code != DenialCodeResidencyUnsatisfied || dec.HTTPStatus != 503 {
		t.Fatalf("expected 503 %q, got %d %q (%+v)", DenialCodeResidencyUnsatisfied, dec.HTTPStatus, dec.Code, dec)
	}
	if dec.InjectStoreFalse {
		t.Fatalf("denied fence must not inject store:false: %+v", dec)
	}
}

func TestGovernanceFenceAC06901TrapModels(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model string
	}{
		{"bedrock global profile under EU", "global.anthropic.claude-sonnet-4"},
		{"ollama cloud relay under EU", "qwen3:cloud"},
		{"ollama cloud relay under on-prem", "deepseek-v3.1:cloud"},
	} {
		region := "EU_CENTRAL_1"
		if tc.name == "ollama cloud relay under on-prem" {
			region = "ON_PREM"
		}
		dec := EvaluateGovernanceFence(GovernanceFenceInput{
			DataRegion: region, ModelName: tc.model, Environment: "env_prod",
		})
		if dec.Allowed || dec.Code != DenialCodeResidencyUnsatisfied {
			t.Fatalf("%s: expected %q denial, got %+v", tc.name, DenialCodeResidencyUnsatisfied, dec)
		}
	}
}

func TestGovernanceFenceAC06902HeaderExceedsPolicy(t *testing.T) {
	// AC-069-02: X-Tanpopo-Data-Region: US on an EU route -> 403.
	dec := EvaluateGovernanceFence(GovernanceFenceInput{
		RequestedDataRegion: "US",
		DataRegion:          "EU_CENTRAL_1",
		Environment:         "env_prod",
	})
	if dec.Allowed || dec.Code != DenialCodeResidencyHeaderExceeds || dec.HTTPStatus != 403 {
		t.Fatalf("expected 403 %q, got %+v", DenialCodeResidencyHeaderExceeds, dec)
	}
	if dec.Clause != "BR-069-03" {
		t.Fatalf("expected clause BR-069-03, got %q", dec.Clause)
	}
}

func TestGovernanceFenceAC06903CompliantZDRTarget(t *testing.T) {
	// AC-069-03: compliant eu-central-1 ZDR target injects store:false and
	// resolves data region "EU".
	dec := EvaluateGovernanceFence(GovernanceFenceInput{
		RequestedDataRegion: "EU",
		DataRegion:          "eu-central-1",
		ModelName:           "anthropic.claude-sonnet-4",
		RequireZDR:          true,
		ZDRVerified:         true,
		RequireBAA:          true,
		BAACovered:          true,
		Environment:         "env_prod",
		LicenseClass:        "Apache-2.0",
		AllowedLicenseClasses: []string{
			"Apache-2.0",
		},
	})
	if !dec.Allowed {
		t.Fatalf("expected allowed, got %+v", dec)
	}
	if dec.ResolvedDataRegion != "EU" {
		t.Fatalf("expected resolved_data_region EU, got %q", dec.ResolvedDataRegion)
	}
	if !dec.InjectStoreFalse {
		t.Fatalf("expected store:false injection for ZDR-verified target: %+v", dec)
	}
}

func TestGovernanceFenceAC07301ConsumerEndpointBlocked(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input GovernanceFenceInput
	}{
		{"chatgpt backend-api url", GovernanceFenceInput{
			TargetURL:   "https://chatgpt.com/backend-api/conversation",
			DataRegion:  "US",
			Environment: "env_prod",
		}},
		{"cookie header present", GovernanceFenceInput{
			TargetURL:       "https://api.openai.com/v1/chat/completions",
			HasCookieHeader: true,
			DataRegion:      "US",
			Environment:     "env_prod",
		}},
	} {
		dec := EvaluateGovernanceFence(tc.input)
		if dec.Allowed || dec.Code != DenialCodeDEC004Prohibited || dec.HTTPStatus != 422 {
			t.Fatalf("%s: expected 422 %q, got %+v", tc.name, DenialCodeDEC004Prohibited, dec)
		}
		if dec.Clause != "DEC-004" {
			t.Fatalf("%s: expected clause DEC-004, got %q", tc.name, dec.Clause)
		}
	}
}

func TestGovernanceFenceAC07302LicenseDenied(t *testing.T) {
	restricted := EvaluateGovernanceFence(GovernanceFenceInput{
		DataRegion:              "EU_CENTRAL_1",
		DomicileJurisdiction:    "EU",
		RestrictedJurisdictions: []string{"EU"},
		Environment:             "env_prod",
		LicenseClass:            "Apache-2.0",
	})
	if restricted.Allowed || restricted.Code != DenialCodeModelLicenseDenied || restricted.HTTPStatus != 403 {
		t.Fatalf("domicile-restricted: expected 403 %q, got %+v", DenialCodeModelLicenseDenied, restricted)
	}

	ncProd := EvaluateGovernanceFence(GovernanceFenceInput{
		DataRegion:   "US",
		Environment:  "env_prod",
		LicenseClass: "CC-BY-NC-4.0",
		AllowedLicenseClasses: []string{
			"Apache-2.0",
		},
	})
	if ncProd.Allowed || ncProd.Code != DenialCodeModelLicenseDenied {
		t.Fatalf("non-commercial in prod: expected %q, got %+v", DenialCodeModelLicenseDenied, ncProd)
	}
}

func TestGovernanceFenceAC07303ResearchAllowedProdBlocked(t *testing.T) {
	base := GovernanceFenceInput{
		DataRegion:   "US",
		LicenseClass: "CC-BY-NC-4.0",
	}
	research := base
	research.Environment = "env_research"
	research.AllowedLicenseClasses = []string{"CC-BY-NC-4.0", "Apache-2.0"}
	if dec := EvaluateGovernanceFence(research); !dec.Allowed {
		t.Fatalf("env_research with explicit allowlist must succeed, got %+v", dec)
	}

	prod := base
	prod.Environment = "env_prod"
	prod.AllowedLicenseClasses = []string{"CC-BY-NC-4.0", "Apache-2.0"}
	if dec := EvaluateGovernanceFence(prod); dec.Allowed {
		t.Fatalf("env_prod must block non-commercial class even when allowlisted by mistake: %+v", dec)
	}
}

func TestGovernanceFenceUnrestrictedPasses(t *testing.T) {
	dec := EvaluateGovernanceFence(GovernanceFenceInput{
		DataRegion:   "US_EAST_1",
		ModelName:    "gpt-5",
		Environment:  "env_prod",
		LicenseClass: "Apache-2.0",
	})
	if !dec.Allowed || dec.ResolvedDataRegion != "US" || dec.InjectStoreFalse {
		t.Fatalf("expected unrestricted allow with resolved US and no store injection, got %+v", dec)
	}
}

func TestGovernanceFenceEmptyRegionFailsClosed(t *testing.T) {
	// Code Reviewer probe on PR #93: empty deployment region must never
	// widen the fence (module contract: zero values never widen).
	for _, tc := range []struct {
		name  string
		input GovernanceFenceInput
	}{
		{"requested plus trap with empty region", GovernanceFenceInput{
			RequestedDataRegion: "US",
			ModelName:           "global.anthropic.claude-sonnet-4",
			Environment:         "env_prod",
		}},
		{"empty region alone", GovernanceFenceInput{
			ModelName:   "gpt-5",
			Environment: "env_prod",
		}},
	} {
		dec := EvaluateGovernanceFence(tc.input)
		if dec.Allowed || dec.Code != DenialCodeResidencyUnsatisfied || dec.HTTPStatus != 503 || dec.Clause != "BR-069-01" {
			t.Fatalf("%s: expected 503 %q clause BR-069-01, got %+v", tc.name, DenialCodeResidencyUnsatisfied, dec)
		}
	}
}

func TestGovernanceFenceNonProdEnvIsNotProduction(t *testing.T) {
	// "nonprod" contains the substring "prod" but is not a production
	// environment token; the NC fence must not fire there.
	dec := EvaluateGovernanceFence(GovernanceFenceInput{
		DataRegion:   "US",
		Environment:  "nonprod",
		LicenseClass: "CC-BY-NC-4.0",
		AllowedLicenseClasses: []string{
			"CC-BY-NC-4.0",
		},
	})
	if !dec.Allowed {
		t.Fatalf("nonprod env with explicit NC allowance must pass, got %+v", dec)
	}
}
