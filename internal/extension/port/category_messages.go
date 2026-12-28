// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"context"
	"fmt"
	"strings"
)

// MaxSessionStateBytes bounds per-stream guest scratch state carried in
// stream-window envelopes (runtime.proto hard ceiling 65536).
const MaxSessionStateBytes = 64 * 1024

// ---- Category #1 PROVIDER_ADAPTER: DiscoverModels (FEAT-019) ----

// DiscoveredModelDescriptor is one entitlement-aware discovered model.
type DiscoveredModelDescriptor struct {
	VendorModelID         string   `json:"vendor_model_id"`
	DisplayName           string   `json:"display_name,omitempty"`
	ContextWindowTokens   int64    `json:"context_window_tokens,omitempty"`
	MaxOutputTokens       int64    `json:"max_output_tokens,omitempty"`
	Capabilities          []string `json:"capabilities,omitempty"`
	EntitledForConnection bool     `json:"entitled_for_connection"`
}

// DiscoverModelsInput drives multi-step discovery: step 0 builds the
// upstream probe; step >= 1 parses the sanitized upstream response.
type DiscoverModelsInput struct {
	RequestID            string            `json:"request_id"`
	ConfigJSON           string            `json:"config_json,omitempty"`
	StepIndex            int32             `json:"step_index"`
	PreviousHTTPStatus   int32             `json:"previous_http_status,omitempty"`
	SanitizedHeaders     map[string]string `json:"sanitized_headers,omitempty"`
	PreviousResponseBody []byte            `json:"previous_response_body,omitempty"`
	SecretSlotNames      []string          `json:"secret_slot_names,omitempty"`
}

// Validate checks the discovery envelope before guest dispatch.
func (in DiscoverModelsInput) Validate() error {
	if strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: discover_models request_id is required", ErrInvalidSpec)
	}
	if in.StepIndex < 0 {
		return fmt.Errorf("%w: discover_models step_index cannot be negative", ErrInvalidSpec)
	}
	return nil
}

// DiscoverModelsOutput carries either the next blind probe or results.
type DiscoverModelsOutput struct {
	HasNextProbe     bool                        `json:"has_next_probe"`
	NextProbe        *UpstreamHttpSpec           `json:"next_probe,omitempty"`
	DiscoveredModels []DiscoveredModelDescriptor `json:"discovered_models,omitempty"`
	FailureCode      string                      `json:"failure_code,omitempty"`
}

// ModelDiscoverer is the Category #1 discovery seam.
type ModelDiscoverer interface {
	DiscoverModels(ctx context.Context, in DiscoverModelsInput) (DiscoverModelsOutput, error)
}

// ---- Category #2 AUTH_PROVIDER: EvaluateAuth (FEAT-061..064) ----

// Assertion kinds accepted by EvaluateAuthInput.
const (
	AssertionOIDCJWT         = "OIDC_JWT"
	AssertionSAML2           = "SAML2_ASSERTION"
	AssertionWIFSubjectToken = "WIF_SUBJECT_TOKEN"
	AssertionCustomHeader    = "CUSTOM_HEADER"
	AssertionOutboundResolve = "OUTBOUND_GRANT_RESOLVE"
)

// EvaluateAuthInput carries host-verified claims (or a sanitized
// outbound exchange response) into an AUTH_PROVIDER guest. The guest
// can never widen ancestor RBAC/ABAC ceilings (BRULE-029).
type EvaluateAuthInput struct {
	RequestID                 string            `json:"request_id"`
	ProviderConfigJSON        string            `json:"provider_config_json,omitempty"`
	AssertionKind             string            `json:"assertion_kind"`
	VerifiedClaimsOrAssertion []byte            `json:"verified_claims_or_assertion,omitempty"`
	RequestMetadata           map[string]string `json:"request_metadata,omitempty"`
}

// Validate checks the auth envelope; unknown kinds fail closed.
func (in EvaluateAuthInput) Validate() error {
	if strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: evaluate_auth request_id is required", ErrInvalidSpec)
	}
	switch in.AssertionKind {
	case AssertionOIDCJWT, AssertionSAML2, AssertionWIFSubjectToken, AssertionCustomHeader, AssertionOutboundResolve:
		return nil
	default:
		return fmt.Errorf("%w: evaluate_auth unsupported assertion_kind %q", ErrInvalidSpec, in.AssertionKind)
	}
}

// EvaluateAuthOutput is the FAIL_CLOSED auth decision. When
// Authenticated is false the host must deny regardless of other fields.
type EvaluateAuthOutput struct {
	Authenticated                bool                          `json:"authenticated"`
	ExternalSubjectID            string                        `json:"external_subject_id,omitempty"`
	Email                        string                        `json:"email,omitempty"`
	MappedGroups                 []string                      `json:"mapped_groups,omitempty"`
	NormalizedABACClaims         map[string]string             `json:"normalized_abac_claims,omitempty"`
	MFAVerified                  bool                          `json:"mfa_verified"`
	SessionMaxTTLms              int64                         `json:"session_max_ttl_ms,omitempty"`
	DenialCode                   string                        `json:"denial_code,omitempty"`
	OutboundCredentialInjections []CredentialInjectInstruction `json:"outbound_credential_injections,omitempty"`
	TokenExchangeProbe           *UpstreamHttpSpec             `json:"token_exchange_probe,omitempty"`
}

// AuthEvaluator is the Category #2 seam (FAIL_CLOSED semantics).
type AuthEvaluator interface {
	EvaluateAuth(ctx context.Context, in EvaluateAuthInput) (EvaluateAuthOutput, error)
}

// ---- Category #4 GUARDRAIL_PROCESSOR: EvaluateStreamWindow ----

// EvaluateStreamWindowInput carries one UTF-8 rune-boundary window
// (BRULE-027) plus bounded session scratch state.
type EvaluateStreamWindowInput struct {
	RequestID       string         `json:"request_id"`
	Stage           GuardrailStage `json:"stage"`
	SessionState    []byte         `json:"session_state,omitempty"`
	UTF8WindowBytes []byte         `json:"utf8_window_bytes,omitempty"`
	IsFinalWindow   bool           `json:"is_final_window"`
}

// Validate bounds scratch state and requires a request id.
func (in EvaluateStreamWindowInput) Validate() error {
	if strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: evaluate_stream_window request_id is required", ErrInvalidSpec)
	}
	if !in.Stage.IsValid() || in.Stage == GuardrailStageUnspecified {
		return fmt.Errorf("%w: evaluate_stream_window stage is required", ErrInvalidSpec)
	}
	if len(in.SessionState) > MaxSessionStateBytes {
		return fmt.Errorf("%w: evaluate_stream_window session_state exceeds %d bytes", ErrInvalidSpec, MaxSessionStateBytes)
	}
	return nil
}

// EvaluateStreamWindowOutput returns the safe-to-flush prefix.
type EvaluateStreamWindowOutput struct {
	Allowed               bool   `json:"allowed"`
	NextSessionState      []byte `json:"next_session_state,omitempty"`
	SafeFlushUTF8Bytes    []byte `json:"safe_flush_utf8_bytes,omitempty"`
	HoldbackTrailingBytes int32  `json:"holdback_trailing_bytes,omitempty"`
	ViolationCode         string `json:"violation_code,omitempty"`
	SanitizedReason       string `json:"sanitized_reason,omitempty"`
}

// StreamWindowEvaluator is the Category #4 streaming seam.
type StreamWindowEvaluator interface {
	EvaluateStreamWindow(ctx context.Context, in EvaluateStreamWindowInput) (EvaluateStreamWindowOutput, error)
}

// ---- Category #6 CONTEXT_TRANSFORMER: TransformContext ----

// RagProvenanceCitation attributes one spliced RAG chunk.
type RagProvenanceCitation struct {
	SourceID     string `json:"source_id"`
	URISHA256    string `json:"uri_sha256,omitempty"`
	ChunkID      string `json:"chunk_id,omitempty"`
	RelevanceBPS int32  `json:"relevance_bps,omitempty"`
}

// TransformContextInput carries normalized request JSON plus caller
// ACL context; step 2 arrives with the external retrieval response.
type TransformContextInput struct {
	RequestID                 string            `json:"request_id"`
	TransformerConfigJSON     string            `json:"transformer_config_json,omitempty"`
	NormalizedRequestJSON     []byte            `json:"normalized_request_json,omitempty"`
	CallerPrincipalID         string            `json:"caller_principal_id,omitempty"`
	CallerGroups              []string          `json:"caller_groups,omitempty"`
	CallerABACClaims          map[string]string `json:"caller_abac_claims,omitempty"`
	MaxContextTokens          int64             `json:"max_context_tokens,omitempty"`
	ExternalRetrievalResponse []byte            `json:"external_retrieval_response,omitempty"`
}

// Validate checks the context envelope before guest dispatch.
func (in TransformContextInput) Validate() error {
	if strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: transform_context request_id is required", ErrInvalidSpec)
	}
	if in.MaxContextTokens < 0 {
		return fmt.Errorf("%w: transform_context max_context_tokens cannot be negative", ErrInvalidSpec)
	}
	return nil
}

// TransformContextOutput either requests a blind external retrieval
// or returns the transformed request JSON.
type TransformContextOutput struct {
	RequiresExternalRetrieval bool                    `json:"requires_external_retrieval"`
	ExternalRetrievalSpec     *UpstreamHttpSpec       `json:"external_retrieval_spec,omitempty"`
	TransformedRequestJSON    []byte                  `json:"transformed_request_json,omitempty"`
	ContextCompacted          bool                    `json:"context_compacted"`
	RagCitations              []RagProvenanceCitation `json:"rag_citations,omitempty"`
}

// ContextTransformer is the Category #6 seam.
type ContextTransformer interface {
	TransformContext(ctx context.Context, in TransformContextInput) (TransformContextOutput, error)
}

// ---- Category #7 TELEMETRY_EXPORTER: ExportTelemetryBatch ----

// Telemetry record kinds accepted by ExportTelemetryBatchInput.
const (
	TelemetryKindRequestTraces = "REQUEST_TRACES_META"
	TelemetryKindUsage         = "USAGE_SETTLEMENTS"
	TelemetryKindAudit         = "AUDIT_EVENTS"
)

// ExportTelemetryBatchInput carries pseudonymized metadata-only NDJSON
// (zero plaintext prompts/secrets, BRULE-025).
type ExportTelemetryBatchInput struct {
	BatchID            string   `json:"batch_id"`
	ExporterConfigJSON string   `json:"exporter_config_json,omitempty"`
	RecordKind         string   `json:"record_kind"`
	RecordsNDJSON      []byte   `json:"records_ndjson,omitempty"`
	SecretSlotNames    []string `json:"secret_slot_names,omitempty"`
}

// Validate checks the telemetry envelope before guest dispatch.
func (in ExportTelemetryBatchInput) Validate() error {
	if strings.TrimSpace(in.BatchID) == "" {
		return fmt.Errorf("%w: export_telemetry_batch batch_id is required", ErrInvalidSpec)
	}
	switch in.RecordKind {
	case TelemetryKindRequestTraces, TelemetryKindUsage, TelemetryKindAudit:
		return nil
	default:
		return fmt.Errorf("%w: export_telemetry_batch unsupported record_kind %q", ErrInvalidSpec, in.RecordKind)
	}
}

// ExportTelemetryBatchOutput returns the blind outbound batch spec.
type ExportTelemetryBatchOutput struct {
	OutboundBatchSpec    *UpstreamHttpSpec `json:"outbound_batch_spec,omitempty"`
	ExportedRecordsCount int32             `json:"exported_records_count,omitempty"`
}

// TelemetryExporter is the Category #7 seam (async batch).
type TelemetryExporter interface {
	ExportTelemetryBatch(ctx context.Context, in ExportTelemetryBatchInput) (ExportTelemetryBatchOutput, error)
}

// ---- Category #8 NOTIFICATION_SINK: FormatNotification ----

// FormatNotificationInput carries one redacted outbox event.
type FormatNotificationInput struct {
	DeliveryID            string `json:"delivery_id"`
	SinkConfigJSON        string `json:"sink_config_json,omitempty"`
	Severity              string `json:"severity,omitempty"`
	EventType             string `json:"event_type,omitempty"`
	Locale                string `json:"locale,omitempty"`
	RedactedEventJSON     []byte `json:"redacted_event_json,omitempty"`
	HITLCallbackNonceHMAC string `json:"hitl_callback_nonce_hmac,omitempty"`
}

// Validate checks the notification envelope before guest dispatch.
func (in FormatNotificationInput) Validate() error {
	if strings.TrimSpace(in.DeliveryID) == "" {
		return fmt.Errorf("%w: format_notification delivery_id is required", ErrInvalidSpec)
	}
	switch in.Severity {
	case "", "INFO", "WARNING", "CRITICAL":
		return nil
	default:
		return fmt.Errorf("%w: format_notification unsupported severity %q", ErrInvalidSpec, in.Severity)
	}
}

// FormatNotificationOutput returns the blind outbound webhook spec.
type FormatNotificationOutput struct {
	OutboundWebhookSpec *UpstreamHttpSpec `json:"outbound_webhook_spec,omitempty"`
}

// NotificationSink is the Category #8 seam. The host dispatches the
// returned spec via SSRFGuard + BlindBroker; guests never send directly.
type NotificationSink interface {
	FormatNotification(ctx context.Context, in FormatNotificationInput) (FormatNotificationOutput, error)
}

// ---- Category #9 CATALOG_FEED: ParseCatalogFeed ----

// ParseCatalogFeedInput carries one raw signed/upstream feed document.
type ParseCatalogFeedInput struct {
	SyncID         string `json:"sync_id"`
	FeedConfigJSON string `json:"feed_config_json,omitempty"`
	RawFeedBytes   []byte `json:"raw_feed_bytes,omitempty"`
}

// Validate requires a sync id and a non-empty feed payload.
func (in ParseCatalogFeedInput) Validate() error {
	if strings.TrimSpace(in.SyncID) == "" {
		return fmt.Errorf("%w: parse_catalog_feed sync_id is required", ErrInvalidSpec)
	}
	if len(in.RawFeedBytes) == 0 {
		return fmt.Errorf("%w: parse_catalog_feed raw_feed_bytes is required", ErrInvalidSpec)
	}
	return nil
}

// ParseCatalogFeedOutput returns normalized rate-card-v3 candidates
// (host still applies the >25% swing quarantine, BRULE-007).
type ParseCatalogFeedOutput struct {
	NormalizedRateCardV3JSON []byte `json:"normalized_rate_card_v3_json,omitempty"`
	ParsedModelsCount        int32  `json:"parsed_models_count,omitempty"`
}

// CatalogFeedParser is the Category #9 seam.
type CatalogFeedParser interface {
	ParseCatalogFeed(ctx context.Context, in ParseCatalogFeedInput) (ParseCatalogFeedOutput, error)
}

// ---- Category #10 TOOL_CONNECTOR: InvokeToolConnector ----

// InvokeToolConnectorInput translates one MCP tools/call step:
// step 0 builds the outbound spec; step 1 normalizes the response.
type InvokeToolConnectorInput struct {
	RequestID             string                 `json:"request_id"`
	ConnectorConfigJSON   string                 `json:"connector_config_json,omitempty"`
	ToolName              string                 `json:"tool_name"`
	RiskClass             ToolOperationRiskClass `json:"risk_class,omitempty"`
	ScrubbedArgumentsJSON []byte                 `json:"scrubbed_arguments_json,omitempty"`
	StepIndex             int32                  `json:"step_index"`
	UpstreamHTTPStatus    int32                  `json:"upstream_http_status,omitempty"`
	SanitizedUpstreamBody []byte                 `json:"sanitized_upstream_body,omitempty"`
}

// Validate checks the connector envelope before guest dispatch.
func (in InvokeToolConnectorInput) Validate() error {
	if strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: invoke_tool_connector request_id is required", ErrInvalidSpec)
	}
	if strings.TrimSpace(in.ToolName) == "" {
		return fmt.Errorf("%w: invoke_tool_connector tool_name is required", ErrInvalidSpec)
	}
	if in.StepIndex < 0 {
		return fmt.Errorf("%w: invoke_tool_connector step_index cannot be negative", ErrInvalidSpec)
	}
	return nil
}

// InvokeToolConnectorOutput carries the outbound spec or MCP result.
type InvokeToolConnectorOutput struct {
	OutboundHTTPSpec        *UpstreamHttpSpec `json:"outbound_http_spec,omitempty"`
	MCPStructuredResultJSON []byte            `json:"mcp_structured_result_json,omitempty"`
	IsToolError             bool              `json:"is_tool_error"`
}

// ToolConnector is the Category #10 seam (BRULE-037 risk defaulting
// applies to RiskClass via EffectiveToolRiskClass).
type ToolConnector interface {
	InvokeToolConnector(ctx context.Context, in InvokeToolConnectorInput) (InvokeToolConnectorOutput, error)
}

// ---- Category #11 AGENT_MIDDLEWARE: EvaluateAgentMiddleware ----

// Agent middleware hook stages (LF A2A / eval harness).
const (
	AgentHookA2APreSend      = "A2A_PRE_SEND"
	AgentHookA2APostArtifact = "A2A_POST_ARTIFACT"
	AgentHookEvalCaseScore   = "EVAL_CASE_SCORE"
)

// EvaluateAgentMiddlewareInput carries one scrubbed delegation/eval
// payload with its causal-tree budget context.
type EvaluateAgentMiddlewareInput struct {
	RequestID                  string `json:"request_id"`
	MiddlewareConfigJSON       string `json:"middleware_config_json,omitempty"`
	HookStage                  string `json:"hook_stage"`
	CausalRootID               string `json:"causal_root_id,omitempty"`
	HopCount                   int32  `json:"hop_count,omitempty"`
	RemainingTreeBudgetPicoStr string `json:"remaining_tree_budget_pico_str,omitempty"`
	ScrubbedPayloadJSON        []byte `json:"scrubbed_payload_json,omitempty"`
}

// Validate checks the middleware envelope before guest dispatch.
func (in EvaluateAgentMiddlewareInput) Validate() error {
	if strings.TrimSpace(in.RequestID) == "" {
		return fmt.Errorf("%w: evaluate_agent_middleware request_id is required", ErrInvalidSpec)
	}
	switch in.HookStage {
	case AgentHookA2APreSend, AgentHookA2APostArtifact, AgentHookEvalCaseScore:
		return nil
	default:
		return fmt.Errorf("%w: evaluate_agent_middleware unsupported hook_stage %q", ErrInvalidSpec, in.HookStage)
	}
}

// EvaluateAgentMiddlewareOutput is the allow/deny (+ eval score) verdict.
type EvaluateAgentMiddlewareOutput struct {
	Allowed                bool   `json:"allowed"`
	TransformedPayloadJSON []byte `json:"transformed_payload_json,omitempty"`
	EvalScoreBPS           int32  `json:"eval_score_bps,omitempty"`
	EvalPassed             bool   `json:"eval_passed"`
	ViolationCode          string `json:"violation_code,omitempty"`
	SanitizedReason        string `json:"sanitized_reason,omitempty"`
}

// AgentMiddlewareEvaluator is the Category #11 seam.
type AgentMiddlewareEvaluator interface {
	EvaluateAgentMiddleware(ctx context.Context, in EvaluateAgentMiddlewareInput) (EvaluateAgentMiddlewareOutput, error)
}
