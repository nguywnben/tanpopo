// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCategoryRegistryCoversAllTwelve(t *testing.T) {
	if len(CategoryRegistrations) != 12 {
		t.Fatalf("expected 12 category registrations (REC-02B-04), got %d", len(CategoryRegistrations))
	}
	wantOrder := []ExtensionCategory{
		CategoryProviderAdapter, CategoryAuthProvider, CategoryRoutingStrategy,
		CategoryGuardrailProcessor, CategoryCacheStrategy, CategoryContextTransformer,
		CategoryTelemetryExporter, CategoryNotificationSink, CategoryCatalogFeed,
		CategoryToolConnector, CategoryAgentMiddleware, CategorySolutionPack,
	}
	for i, want := range wantOrder {
		got := CategoryRegistrations[i]
		if got.Category != want {
			t.Fatalf("registration #%d: expected category %q, got %q", i+1, want, got.Category)
		}
		if got.Order != i+1 {
			t.Fatalf("registration #%d (%s): expected Order %d, got %d", i+1, want, i+1, got.Order)
		}
		if !want.IsValid() {
			t.Fatalf("category %q must be valid", want)
		}
	}
}

func TestCategoryTierMatrixMatchesDOC11(t *testing.T) {
	cases := []struct {
		category ExtensionCategory
		tier     ExecutionTier
		allowed  bool
	}{
		{CategoryProviderAdapter, Tier1Declarative, true},
		{CategoryProviderAdapter, Tier2Wasm, true},
		{CategoryProviderAdapter, Tier3Sidecar, true},
		{CategoryAuthProvider, Tier3Sidecar, true},
		{CategoryRoutingStrategy, Tier2Wasm, true},
		{CategoryRoutingStrategy, Tier1Declarative, false},
		{CategoryRoutingStrategy, Tier3Sidecar, false},
		{CategoryGuardrailProcessor, Tier1Declarative, true},
		{CategoryCacheStrategy, Tier1Declarative, false},
		{CategoryCacheStrategy, Tier2Wasm, true},
		{CategoryCacheStrategy, Tier3Sidecar, true},
		{CategoryContextTransformer, Tier3Sidecar, true},
		{CategoryTelemetryExporter, Tier1Declarative, false},
		{CategoryTelemetryExporter, Tier2Wasm, true},
		{CategoryNotificationSink, Tier3Sidecar, false},
		{CategoryNotificationSink, Tier2Wasm, true},
		{CategoryCatalogFeed, Tier1Declarative, false},
		{CategoryCatalogFeed, Tier3Sidecar, true},
		{CategoryToolConnector, Tier1Declarative, false},
		{CategoryAgentMiddleware, Tier2Wasm, true},
		{CategorySolutionPack, Tier1Declarative, true},
		{CategorySolutionPack, Tier2Wasm, false},
		{CategorySolutionPack, Tier3Sidecar, false},
	}
	for _, tc := range cases {
		reg, ok := LookupCategory(tc.category)
		if !ok {
			t.Fatalf("LookupCategory(%q) not found", tc.category)
		}
		if got := reg.AllowsTier(tc.tier); got != tc.allowed {
			t.Fatalf("%s on %s: AllowsTier=%v, want %v", tc.category, tc.tier, got, tc.allowed)
		}
		err := ValidateCategoryTier(tc.category, tc.tier)
		if tc.allowed && err != nil {
			t.Fatalf("%s on %s must be allowed: %v", tc.category, tc.tier, err)
		}
		if !tc.allowed && !errors.Is(err, ErrInvalidSpec) {
			t.Fatalf("%s on %s must fail closed with ErrInvalidSpec, got %v", tc.category, tc.tier, err)
		}
	}
}

func TestCategoryRPCBindingsAndBudgets(t *testing.T) {
	routing, _ := LookupCategory(CategoryRoutingStrategy)
	if len(routing.RPCs) != 1 || routing.RPCs[0] != "ScoreCandidates" {
		t.Fatalf("ROUTING_STRATEGY RPCs = %v, want [ScoreCandidates]", routing.RPCs)
	}
	if routing.TimeoutMillis != 1 {
		t.Fatalf("ROUTING_STRATEGY budget must be <=1ms, got %dms", routing.TimeoutMillis)
	}
	solution, _ := LookupCategory(CategorySolutionPack)
	if len(solution.RPCs) != 0 || !solution.PureDeclarative || solution.MemoryLimitMiB != 0 {
		t.Fatalf("SOLUTION_PACK must be pure-declarative with 0 RPCs/0 MiB: %+v", solution)
	}
	provider, _ := LookupCategory(CategoryProviderAdapter)
	for _, rpc := range []string{"TransformRequest", "DiscoverModels", "CancelExecution"} {
		if !provider.HasRPC(rpc) {
			t.Fatalf("PROVIDER_ADAPTER must bind RPC %q; has %v", rpc, provider.RPCs)
		}
	}
	tool, _ := LookupCategory(CategoryToolConnector)
	if tool.Timeout() != 10*time.Second {
		t.Fatalf("TOOL_CONNECTOR timeout = %v, want 10s", tool.Timeout())
	}
	// Every registration names at least one RPC except pure-declarative #12.
	for _, reg := range CategoryRegistrations {
		if reg.Category == CategorySolutionPack {
			continue
		}
		if len(reg.RPCs) == 0 {
			t.Fatalf("%s must bind at least one RPC", reg.Category)
		}
		for _, rpc := range reg.RPCs {
			if strings.TrimSpace(rpc) == "" {
				t.Fatalf("%s binds an empty RPC name", reg.Category)
			}
		}
	}
}

func TestToolRiskClassDefaultsToMutating(t *testing.T) {
	if got := EffectiveToolRiskClass(ToolRiskUnspecified); got != ToolRiskMutating {
		t.Fatalf("unspecified risk must default to MUTATING (BRULE-037), got %q", got)
	}
	if got := EffectiveToolRiskClass(ToolOperationRiskClass("BOGUS")); got != ToolRiskMutating {
		t.Fatalf("unknown risk must default to MUTATING, got %q", got)
	}
	if got := EffectiveToolRiskClass(ToolRiskReadOnly); got != ToolRiskReadOnly {
		t.Fatalf("declared READ_ONLY must be preserved, got %q", got)
	}
	if ToolRiskUnspecified.IsValid() {
		t.Fatal("UNSPECIFIED must not validate as a declared risk class")
	}
}

func TestCategoryMessageValidationFailClosed(t *testing.T) {
	if err := (DiscoverModelsInput{}).Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("DiscoverModelsInput without request_id must fail closed, got %v", err)
	}
	if err := (EvaluateAuthInput{RequestID: "r1", AssertionKind: "OIDC_JWT"}).Validate(); err != nil {
		t.Fatalf("valid EvaluateAuthInput must pass: %v", err)
	}
	if err := (InvokeToolConnectorInput{RequestID: "r1"}).Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("InvokeToolConnectorInput without tool_name must fail closed, got %v", err)
	}
	bigState := make([]byte, 64*1024+1) // exceeds bounded session_state ceiling
	in := EvaluateStreamWindowInput{RequestID: "r1", SessionState: bigState}
	if err := in.Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("oversized session_state must fail closed, got %v", err)
	}
	if err := (ParseCatalogFeedInput{SyncID: "s1"}).Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("empty catalog feed must fail closed, got %v", err)
	}
	if err := (TransformContextInput{RequestID: "r1", MaxContextTokens: -1}).Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("negative max_context_tokens must fail closed, got %v", err)
	}
}
