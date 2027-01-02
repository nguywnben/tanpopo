// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"fmt"
	"time"
)

// ExecutionTier selects where an extension executes. String values match
// manifest execution_tier exactly so host loaders compare without mapping.
type ExecutionTier string

const (
	Tier1Declarative ExecutionTier = "TIER_1_DECLARATIVE"
	Tier2Wasm        ExecutionTier = "TIER_2_WASM"
	Tier3Sidecar     ExecutionTier = "TIER_3_SIDECAR"
)

// IsValid reports whether t is a recognized execution tier.
func (t ExecutionTier) IsValid() bool {
	switch t {
	case Tier1Declarative, Tier2Wasm, Tier3Sidecar:
		return true
	default:
		return false
	}
}

// ExtensionCategory enumerates the 12 canonical extension categories
// (REC-02B-04; DOC-11 §1.1). String values match manifest category and
// proto ExtensionCategory suffixes exactly. Category #12 SOLUTION_PACK
// is pure-declarative Tier-1: zero runtime code, zero RPCs.
type ExtensionCategory string

const (
	CategoryUnspecified        ExtensionCategory = ""
	CategoryProviderAdapter    ExtensionCategory = "PROVIDER_ADAPTER"
	CategoryAuthProvider       ExtensionCategory = "AUTH_PROVIDER"
	CategoryRoutingStrategy    ExtensionCategory = "ROUTING_STRATEGY"
	CategoryGuardrailProcessor ExtensionCategory = "GUARDRAIL_PROCESSOR"
	CategoryCacheStrategy      ExtensionCategory = "CACHE_STRATEGY"
	CategoryContextTransformer ExtensionCategory = "CONTEXT_TRANSFORMER"
	CategoryTelemetryExporter  ExtensionCategory = "TELEMETRY_EXPORTER"
	CategoryNotificationSink   ExtensionCategory = "NOTIFICATION_SINK"
	CategoryCatalogFeed        ExtensionCategory = "CATALOG_FEED"
	CategoryToolConnector      ExtensionCategory = "TOOL_CONNECTOR"
	CategoryAgentMiddleware    ExtensionCategory = "AGENT_MIDDLEWARE"
	CategorySolutionPack       ExtensionCategory = "SOLUTION_PACK"
)

// IsValid reports whether c is one of the 12 canonical categories.
func (c ExtensionCategory) IsValid() bool {
	_, ok := LookupCategory(c)
	return ok
}

// CategoryRegistration binds one category to its allowed execution
// tiers, exact ExtensionRuntimeService RPCs, and default sandbox
// budget (DOC-11 §1.1 matrix). TimeoutMillis == 0 marks an async /
// unbounded-runtime category (telemetry batch export); the host still
// applies its per-call deadline ceiling at dispatch.
type CategoryRegistration struct {
	Order           int
	Category        ExtensionCategory
	Tiers           []ExecutionTier
	RPCs            []string
	MemoryLimitMiB  int
	TimeoutMillis   int
	PureDeclarative bool
}

// Timeout returns the registration budget as a duration (0 = async).
func (r CategoryRegistration) Timeout() time.Duration {
	return time.Duration(r.TimeoutMillis) * time.Millisecond
}

// AllowsTier reports whether the category may execute on tier t.
func (r CategoryRegistration) AllowsTier(t ExecutionTier) bool {
	for _, allowed := range r.Tiers {
		if allowed == t {
			return true
		}
	}
	return false
}

// HasRPC reports whether the category binds the named RPC.
func (r CategoryRegistration) HasRPC(name string) bool {
	for _, rpc := range r.RPCs {
		if rpc == name {
			return true
		}
	}
	return false
}

// CategoryRegistrations is the frozen DOC-11 §1.1 execution matrix in
// canonical #1..#12 order. Host loaders must consult this registry
// instead of hard-coding tier or RPC tables per category.
var CategoryRegistrations = []CategoryRegistration{
	{Order: 1, Category: CategoryProviderAdapter, Tiers: []ExecutionTier{Tier1Declarative, Tier2Wasm, Tier3Sidecar},
		RPCs:           []string{"BuildValidationProbe", "VerifyValidationResult", "TransformRequest", "TransformResponse", "TransformStreamChunk", "NormalizeError", "ExtractUsage", "InspectNativeRequest", "DiscoverModels", "CancelExecution"},
		MemoryLimitMiB: 16, TimeoutMillis: 5},
	{Order: 2, Category: CategoryAuthProvider, Tiers: []ExecutionTier{Tier1Declarative, Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"EvaluateAuth"}, MemoryLimitMiB: 8, TimeoutMillis: 2},
	{Order: 3, Category: CategoryRoutingStrategy, Tiers: []ExecutionTier{Tier2Wasm},
		RPCs: []string{"ScoreCandidates"}, MemoryLimitMiB: 8, TimeoutMillis: 1},
	{Order: 4, Category: CategoryGuardrailProcessor, Tiers: []ExecutionTier{Tier1Declarative, Tier2Wasm, Tier3Sidecar},
		RPCs:           []string{"EvaluateGuardrail", "EvaluateStreamWindow", "CancelExecution"},
		MemoryLimitMiB: 16, TimeoutMillis: 15},
	{Order: 5, Category: CategoryCacheStrategy, Tiers: []ExecutionTier{Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"LookupSemanticCache", "StoreSemanticCache"}, MemoryLimitMiB: 16, TimeoutMillis: 15},
	{Order: 6, Category: CategoryContextTransformer, Tiers: []ExecutionTier{Tier1Declarative, Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"TransformContext"}, MemoryLimitMiB: 16, TimeoutMillis: 10},
	{Order: 7, Category: CategoryTelemetryExporter, Tiers: []ExecutionTier{Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"ExportTelemetryBatch"}, MemoryLimitMiB: 16, TimeoutMillis: 0},
	{Order: 8, Category: CategoryNotificationSink, Tiers: []ExecutionTier{Tier1Declarative, Tier2Wasm},
		RPCs: []string{"FormatNotification"}, MemoryLimitMiB: 8, TimeoutMillis: 10},
	{Order: 9, Category: CategoryCatalogFeed, Tiers: []ExecutionTier{Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"ParseCatalogFeed"}, MemoryLimitMiB: 16, TimeoutMillis: 250},
	{Order: 10, Category: CategoryToolConnector, Tiers: []ExecutionTier{Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"InvokeToolConnector", "CancelExecution"}, MemoryLimitMiB: 16, TimeoutMillis: 10000},
	{Order: 11, Category: CategoryAgentMiddleware, Tiers: []ExecutionTier{Tier2Wasm, Tier3Sidecar},
		RPCs: []string{"EvaluateAgentMiddleware"}, MemoryLimitMiB: 16, TimeoutMillis: 50},
	{Order: 12, Category: CategorySolutionPack, Tiers: []ExecutionTier{Tier1Declarative},
		RPCs: []string{}, MemoryLimitMiB: 0, TimeoutMillis: 0, PureDeclarative: true},
}

// LookupCategory returns the registration for c, if canonical.
func LookupCategory(c ExtensionCategory) (CategoryRegistration, bool) {
	for _, reg := range CategoryRegistrations {
		if reg.Category == c {
			return reg, true
		}
	}
	return CategoryRegistration{}, false
}

// ValidateCategoryTier fails closed when category is unknown, tier is
// unknown, or the DOC-11 matrix forbids the pairing.
func ValidateCategoryTier(category ExtensionCategory, tier ExecutionTier) error {
	reg, ok := LookupCategory(category)
	if !ok {
		return fmt.Errorf("%w: unknown extension category %q", ErrInvalidSpec, category)
	}
	if !tier.IsValid() {
		return fmt.Errorf("%w: unknown execution tier %q", ErrInvalidSpec, tier)
	}
	if !reg.AllowsTier(tier) {
		return fmt.Errorf("%w: category %s is not permitted on %s", ErrInvalidSpec, category, tier)
	}
	return nil
}

// ToolOperationRiskClass classifies MCP/tool-connector side-effect
// posture (proto ToolOperationRiskClass; BRULE-037).
type ToolOperationRiskClass string

const (
	ToolRiskUnspecified ToolOperationRiskClass = "TOOL_OPERATION_RISK_CLASS_UNSPECIFIED"
	ToolRiskReadOnly    ToolOperationRiskClass = "TOOL_OPERATION_RISK_CLASS_READ_ONLY"
	ToolRiskMutating    ToolOperationRiskClass = "TOOL_OPERATION_RISK_CLASS_MUTATING"
	ToolRiskDestructive ToolOperationRiskClass = "TOOL_OPERATION_RISK_CLASS_DESTRUCTIVE"
	ToolRiskRestricted  ToolOperationRiskClass = "TOOL_OPERATION_RISK_CLASS_RESTRICTED"
)

// IsValid reports whether r is a declared (non-unspecified) risk class.
func (r ToolOperationRiskClass) IsValid() bool {
	switch r {
	case ToolRiskReadOnly, ToolRiskMutating, ToolRiskDestructive, ToolRiskRestricted:
		return true
	default:
		return false
	}
}

// EffectiveToolRiskClass applies BRULE-037: unspecified or unknown risk
// defaults to MUTATING so hosts never under-classify side effects.
func EffectiveToolRiskClass(r ToolOperationRiskClass) ToolOperationRiskClass {
	if r.IsValid() {
		return r
	}
	return ToolRiskMutating
}
