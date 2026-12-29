// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tanpopo

// ValidationProbeInput initiates Phase 1 of blind connection validation.
type ValidationProbeInput struct {
	RequestID       string   `json:"request_id"`
	ConfigJSON      string   `json:"config_json"`
	SecretSlotNames []string `json:"secret_slot_names,omitempty"`
}

// ValidationResultInput delivers the host-sanitized probe response.
type ValidationResultInput struct {
	RequestID        string            `json:"request_id"`
	HTTPStatus       int32             `json:"http_status"`
	SanitizedHeaders map[string]string `json:"sanitized_headers,omitempty"`
	ResponseBody     []byte            `json:"response_body,omitempty"`
}

// ValidationVerdict reports connection health.
type ValidationVerdict struct {
	Valid            bool     `json:"valid"`
	DetectedModelIDs []string `json:"detected_model_ids,omitempty"`
	FailureCode      string   `json:"failure_code,omitempty"`
	SanitizedMessage string   `json:"sanitized_message,omitempty"`
}

// TransformRequestInput carries the normalized request envelope.
type TransformRequestInput struct {
	RequestID             string            `json:"request_id"`
	ConfigJSON            string            `json:"config_json"`
	NormalizedRequestJSON []byte            `json:"normalized_request_json"`
	BlobRefs              []BlobRef         `json:"blob_refs,omitempty"`
	SecretSlotRefs        map[string]string `json:"secret_slot_refs,omitempty"`
}

// TransformResponseInput carries a synchronous upstream response.
type TransformResponseInput struct {
	RequestID        string            `json:"request_id"`
	HTTPStatus       int32             `json:"http_status"`
	SanitizedHeaders map[string]string `json:"sanitized_headers,omitempty"`
	RawResponseBody  []byte            `json:"raw_response_body"`
	Modality         string            `json:"modality"`
}

// NormalizedInferenceResponse is the unified response + usage.
type NormalizedInferenceResponse struct {
	NormalizedResponseJSON []byte           `json:"normalized_response_json"`
	Usage                  *NormalizedUsage `json:"usage,omitempty"`
	UpstreamModelID        string           `json:"upstream_model_id,omitempty"`
	FinishReason           string           `json:"finish_reason,omitempty"`
}

// StreamChunkInput feeds one upstream stream slice.
type StreamChunkInput struct {
	RequestID        string `json:"request_id"`
	SessionState     []byte `json:"session_state,omitempty"`
	RawUpstreamChunk []byte `json:"raw_upstream_chunk"`
	IsEOF            bool   `json:"is_eof"`
}

// StreamChunkOutput emits normalized SSE frames + scratch state.
type StreamChunkOutput struct {
	NextSessionState    []byte           `json:"next_session_state,omitempty"`
	NormalizedSSEFrames [][]byte         `json:"normalized_sse_frames,omitempty"`
	IncrementalUsage    *NormalizedUsage `json:"incremental_usage,omitempty"`
	StreamCompleted     bool             `json:"stream_completed"`
}

// ExtractUsageInput provides raw upstream bytes + host fallbacks.
type ExtractUsageInput struct {
	RequestID                 string    `json:"request_id"`
	Modality                  string    `json:"modality"`
	RawResponseOrTrailerBytes []byte    `json:"raw_response_or_trailer_bytes"`
	FallbackUTF8InputBytes    int64     `json:"fallback_utf8_input_bytes"`
	FallbackUTF8OutputBytes   int64     `json:"fallback_utf8_output_bytes"`
	InputBlobs                []BlobRef `json:"input_blobs,omitempty"`
}

// NormalizeErrorInput supplies host-scrubbed failure details.
type NormalizeErrorInput struct {
	RequestID        string            `json:"request_id"`
	HTTPStatus       int32             `json:"http_status"`
	SanitizedHeaders map[string]string `json:"sanitized_headers,omitempty"`
	SanitizedBody    []byte            `json:"sanitized_body,omitempty"`
}

// CanonicalProviderError drives deterministic failover logic.
type CanonicalProviderError struct {
	CanonicalCode           string `json:"canonical_code"`
	ErrorType               string `json:"error_type"`
	RetryablePreStream      bool   `json:"retryable_pre_stream"`
	CooldownMs              int32  `json:"cooldown_ms,omitempty"`
	TriggerConnectionReauth bool   `json:"trigger_connection_reauth"`
	SanitizedPublicMessage  string `json:"sanitized_public_message"`
}

// NativeRequestInput passes a /native/* request envelope.
type NativeRequestInput struct {
	RequestID        string            `json:"request_id"`
	Dialect          string            `json:"dialect"`
	UpstreamPath     string            `json:"upstream_path"`
	SanitizedHeaders map[string]string `json:"sanitized_headers,omitempty"`
	RawRequestBody   []byte            `json:"raw_request_body,omitempty"`
	BlobRefs         []BlobRef         `json:"blob_refs,omitempty"`
}

// NativeRoutingHints enables host routing/budget for /native/*.
type NativeRoutingHints struct {
	TargetModel          string                        `json:"target_model"`
	Stream               bool                          `json:"stream"`
	RequiredCapabilities []string                      `json:"required_capabilities,omitempty"`
	MaxOutputTokensHint  int64                         `json:"max_output_tokens_hint,omitempty"`
	CredentialInjections []CredentialInjectInstruction `json:"credential_injections,omitempty"`
}

// GuardrailStage identifies the pipeline hook stage.
type GuardrailStage string

const (
	GuardrailStagePreRequest   = "GUARDRAIL_STAGE_PRE_REQUEST"
	GuardrailStagePostResponse = "GUARDRAIL_STAGE_POST_RESPONSE"
)

// GuardrailInput carries a payload into a guardrail guest.
type GuardrailInput struct {
	RequestID   string         `json:"request_id"`
	Stage       GuardrailStage `json:"stage"`
	PayloadJSON []byte         `json:"payload_json"`
}

// GuardrailVerdict determines pass/redact/block.
type GuardrailVerdict struct {
	Allowed             bool   `json:"allowed"`
	ViolationCode       string `json:"violation_code,omitempty"`
	RedactedPayloadJSON []byte `json:"redacted_payload_json,omitempty"`
	SanitizedReason     string `json:"sanitized_reason,omitempty"`
}

// CancelExecutionSignal notifies the guest to drop request state.
type CancelExecutionSignal struct {
	RequestID string `json:"request_id"`
	Reason    string `json:"reason,omitempty"`
}

// CancelAck confirms guest scratch teardown.
type CancelAck struct {
	Released bool `json:"released"`
}

// --- Category #1 discovery ---

type DiscoveredModelDescriptor struct {
	VendorModelID         string   `json:"vendor_model_id"`
	DisplayName           string   `json:"display_name,omitempty"`
	ContextWindowTokens   int64    `json:"context_window_tokens,omitempty"`
	MaxOutputTokens       int64    `json:"max_output_tokens,omitempty"`
	Capabilities          []string `json:"capabilities,omitempty"`
	EntitledForConnection bool     `json:"entitled_for_connection"`
}

type DiscoverModelsInput struct {
	RequestID            string            `json:"request_id"`
	ConfigJSON           string            `json:"config_json,omitempty"`
	StepIndex            int32             `json:"step_index"`
	PreviousHTTPStatus   int32             `json:"previous_http_status,omitempty"`
	SanitizedHeaders     map[string]string `json:"sanitized_headers,omitempty"`
	PreviousResponseBody []byte            `json:"previous_response_body,omitempty"`
	SecretSlotNames      []string          `json:"secret_slot_names,omitempty"`
}

type DiscoverModelsOutput struct {
	HasNextProbe     bool                        `json:"has_next_probe"`
	NextProbe        *UpstreamHttpSpec           `json:"next_probe,omitempty"`
	DiscoveredModels []DiscoveredModelDescriptor `json:"discovered_models,omitempty"`
	FailureCode      string                      `json:"failure_code,omitempty"`
}

// --- Category #2 auth ---

type EvaluateAuthInput struct {
	RequestID                 string            `json:"request_id"`
	ProviderConfigJSON        string            `json:"provider_config_json,omitempty"`
	AssertionKind             string            `json:"assertion_kind"`
	VerifiedClaimsOrAssertion []byte            `json:"verified_claims_or_assertion,omitempty"`
	RequestMetadata           map[string]string `json:"request_metadata,omitempty"`
}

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

// --- Category #3 routing (telemetry-only, integer millipoints) ---

type CandidateDeploymentTelemetry struct {
	DeploymentID             string `json:"deployment_id"`
	ConnectionID             string `json:"connection_id"`
	LogicalModel             string `json:"logical_model"`
	DataRegion               string `json:"data_region"`
	EWMATTFTMs               int64  `json:"ewma_ttft_ms"`
	EWMATPOTMs               int64  `json:"ewma_tpot_ms"`
	InflightStreams          uint32 `json:"inflight_streams"`
	EstimatedCallCostPicoStr string `json:"estimated_call_cost_pico_str"`
	PrefixAffinityHash       uint64 `json:"prefix_affinity_hash"`
}

type ScoreCandidatesInput struct {
	RequestID                    string                         `json:"request_id"`
	StrategyConfigJSON           string                         `json:"strategy_config_json"`
	EstimatedInputTokens         int64                          `json:"estimated_input_tokens"`
	MaxOutputTokens              int64                          `json:"max_output_tokens"`
	RequestTags                  map[string]string              `json:"request_tags,omitempty"`
	GovernanceApprovedCandidates []CandidateDeploymentTelemetry `json:"governance_approved_candidates"`
}

type ScoredCandidate struct {
	DeploymentID     string `json:"deployment_id"`
	ScoreMillipoints int64  `json:"score_millipoints"`
	RationaleCode    string `json:"rationale_code,omitempty"`
}

type ScoreCandidatesOutput struct {
	RankedCandidates []ScoredCandidate `json:"ranked_candidates"`
}

// --- Category #4 stream window ---

type EvaluateStreamWindowInput struct {
	RequestID       string         `json:"request_id"`
	Stage           GuardrailStage `json:"stage"`
	SessionState    []byte         `json:"session_state,omitempty"`
	UTF8WindowBytes []byte         `json:"utf8_window_bytes,omitempty"`
	IsFinalWindow   bool           `json:"is_final_window"`
}

type EvaluateStreamWindowOutput struct {
	Allowed               bool   `json:"allowed"`
	NextSessionState      []byte `json:"next_session_state,omitempty"`
	SafeFlushUTF8Bytes    []byte `json:"safe_flush_utf8_bytes,omitempty"`
	HoldbackTrailingBytes int32  `json:"holdback_trailing_bytes,omitempty"`
	ViolationCode         string `json:"violation_code,omitempty"`
	SanitizedReason       string `json:"sanitized_reason,omitempty"`
}

// --- Category #6 context transformer ---

type RagProvenanceCitation struct {
	SourceID     string `json:"source_id"`
	URISHA256    string `json:"uri_sha256,omitempty"`
	ChunkID      string `json:"chunk_id,omitempty"`
	RelevanceBPS int32  `json:"relevance_bps,omitempty"`
}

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

type TransformContextOutput struct {
	RequiresExternalRetrieval bool                    `json:"requires_external_retrieval"`
	ExternalRetrievalSpec     *UpstreamHttpSpec       `json:"external_retrieval_spec,omitempty"`
	TransformedRequestJSON    []byte                  `json:"transformed_request_json,omitempty"`
	ContextCompacted          bool                    `json:"context_compacted"`
	RagCitations              []RagProvenanceCitation `json:"rag_citations,omitempty"`
}

// --- Category #7 telemetry ---

type ExportTelemetryBatchInput struct {
	BatchID            string   `json:"batch_id"`
	ExporterConfigJSON string   `json:"exporter_config_json,omitempty"`
	RecordKind         string   `json:"record_kind"`
	RecordsNDJSON      []byte   `json:"records_ndjson,omitempty"`
	SecretSlotNames    []string `json:"secret_slot_names,omitempty"`
}

type ExportTelemetryBatchOutput struct {
	OutboundBatchSpec    *UpstreamHttpSpec `json:"outbound_batch_spec,omitempty"`
	ExportedRecordsCount int32             `json:"exported_records_count,omitempty"`
}

// --- Category #8 notification ---

type FormatNotificationInput struct {
	DeliveryID            string `json:"delivery_id"`
	SinkConfigJSON        string `json:"sink_config_json,omitempty"`
	Severity              string `json:"severity,omitempty"`
	EventType             string `json:"event_type,omitempty"`
	Locale                string `json:"locale,omitempty"`
	RedactedEventJSON     []byte `json:"redacted_event_json,omitempty"`
	HITLCallbackNonceHMAC string `json:"hitl_callback_nonce_hmac,omitempty"`
}

type FormatNotificationOutput struct {
	OutboundWebhookSpec *UpstreamHttpSpec `json:"outbound_webhook_spec,omitempty"`
}

// --- Category #9 catalog feed ---

type ParseCatalogFeedInput struct {
	SyncID         string `json:"sync_id"`
	FeedConfigJSON string `json:"feed_config_json,omitempty"`
	RawFeedBytes   []byte `json:"raw_feed_bytes,omitempty"`
}

type ParseCatalogFeedOutput struct {
	NormalizedRateCardV3JSON []byte `json:"normalized_rate_card_v3_json,omitempty"`
	ParsedModelsCount        int32  `json:"parsed_models_count,omitempty"`
}

// --- Category #10 tool connector ---

type ToolOperationRiskClass string

const (
	ToolRiskReadOnly    = "TOOL_OPERATION_RISK_CLASS_READ_ONLY"
	ToolRiskMutating    = "TOOL_OPERATION_RISK_CLASS_MUTATING"
	ToolRiskDestructive = "TOOL_OPERATION_RISK_CLASS_DESTRUCTIVE"
	ToolRiskRestricted  = "TOOL_OPERATION_RISK_CLASS_RESTRICTED"
)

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

type InvokeToolConnectorOutput struct {
	OutboundHTTPSpec        *UpstreamHttpSpec `json:"outbound_http_spec,omitempty"`
	MCPStructuredResultJSON []byte            `json:"mcp_structured_result_json,omitempty"`
	IsToolError             bool              `json:"is_tool_error"`
}

// --- Category #11 agent middleware ---

type EvaluateAgentMiddlewareInput struct {
	RequestID                  string `json:"request_id"`
	MiddlewareConfigJSON       string `json:"middleware_config_json,omitempty"`
	HookStage                  string `json:"hook_stage"`
	CausalRootID               string `json:"causal_root_id,omitempty"`
	HopCount                   int32  `json:"hop_count,omitempty"`
	RemainingTreeBudgetPicoStr string `json:"remaining_tree_budget_pico_str,omitempty"`
	ScrubbedPayloadJSON        []byte `json:"scrubbed_payload_json,omitempty"`
}

type EvaluateAgentMiddlewareOutput struct {
	Allowed                bool   `json:"allowed"`
	TransformedPayloadJSON []byte `json:"transformed_payload_json,omitempty"`
	EvalScoreBPS           int32  `json:"eval_score_bps,omitempty"`
	EvalPassed             bool   `json:"eval_passed"`
	ViolationCode          string `json:"violation_code,omitempty"`
	SanitizedReason        string `json:"sanitized_reason,omitempty"`
}
