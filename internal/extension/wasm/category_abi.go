// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm

import (
	"context"
	"fmt"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

// TP-IMP-0085 category RPC bindings (ABI v1.1, DOC-11 §1.1): the Tier-2
// wazero Runtime implements every executable category seam over the
// canonical envelope ABI. Category #3 ROUTING_STRATEGY and #5
// CACHE_STRATEGY keep their dedicated zero-float port contracts and
// host-side scorers; this file binds categories #1 (discovery), #2, #4
// (stream window), #6, #7, #8, #9, #10, #11. Category #12 is
// pure-declarative Tier-1 and has no guest binding by design.
//
// Slice-transform mode guests export only the POC "transform" slice;
// category RPCs fail closed there instead of misrouting envelopes.

var (
	_ port.ModelDiscoverer          = (*Runtime)(nil)
	_ port.AuthEvaluator            = (*Runtime)(nil)
	_ port.StreamWindowEvaluator    = (*Runtime)(nil)
	_ port.ContextTransformer       = (*Runtime)(nil)
	_ port.TelemetryExporter        = (*Runtime)(nil)
	_ port.NotificationSink         = (*Runtime)(nil)
	_ port.CatalogFeedParser        = (*Runtime)(nil)
	_ port.ToolConnector            = (*Runtime)(nil)
	_ port.AgentMiddlewareEvaluator = (*Runtime)(nil)
)

// validateCategoryOutbound applies the same SM-01/TLS/approved-slot
// gate as TransformRequest to category-returned outbound specs
// (SA M3). Nil specs (result-only replies) pass. Error text never
// embeds spec contents in the violation record.
func (r *Runtime) validateCategoryOutbound(ctx context.Context, op string, spec *port.UpstreamHttpSpec) error {
	if spec == nil {
		return nil
	}
	if err := r.validateOutboundSpec(*spec); err != nil {
		r.recordABIViolation(ctx, "category "+op+" returned invalid outbound spec")
		return err
	}
	return nil
}

func (r *Runtime) categoryPreflight(ctx context.Context, op string) error {
	if err := r.preflightGate(ctx); err != nil {
		return err
	}
	if r.abiMode == ABIModeSliceTransform {
		return fmt.Errorf("%w: %s unsupported in slice transform mode", port.ErrInvalidSpec, op)
	}
	return nil
}

// DiscoverModels executes Category #1 multi-step model discovery.
func (r *Runtime) DiscoverModels(ctx context.Context, in port.DiscoverModelsInput) (port.DiscoverModelsOutput, error) {
	if err := r.categoryPreflight(ctx, "discover_models"); err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	out, err := invokeEnvelope[port.DiscoverModelsInput, port.DiscoverModelsOutput](
		r, ctx, in.RequestID, "discover_models", []string{"discover_models", "transform"}, in, r.callTimeout,
	)
	if err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	if err := r.validateCategoryOutbound(ctx, "discover_models", out.NextProbe); err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	return out, nil
}

// EvaluateAuth executes Category #2 IdP/WIF claim mapping (FAIL_CLOSED).
func (r *Runtime) EvaluateAuth(ctx context.Context, in port.EvaluateAuthInput) (port.EvaluateAuthOutput, error) {
	if err := r.categoryPreflight(ctx, "evaluate_auth"); err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	out, err := invokeEnvelope[port.EvaluateAuthInput, port.EvaluateAuthOutput](
		r, ctx, in.RequestID, "evaluate_auth", []string{"evaluate_auth", "transform"}, in, r.callTimeout,
	)
	if err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	if err := r.validateCategoryOutbound(ctx, "evaluate_auth", out.TokenExchangeProbe); err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	if err := r.validateSecretSlots(out.OutboundCredentialInjections); err != nil {
		r.recordABIViolation(ctx, "category evaluate_auth returned invalid credential injections")
		return port.EvaluateAuthOutput{}, err
	}
	return out, nil
}

// EvaluateStreamWindow executes Category #4 rune-safe stream windows.
func (r *Runtime) EvaluateStreamWindow(ctx context.Context, in port.EvaluateStreamWindowInput) (port.EvaluateStreamWindowOutput, error) {
	if err := r.categoryPreflight(ctx, "evaluate_stream_window"); err != nil {
		return port.EvaluateStreamWindowOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.EvaluateStreamWindowOutput{}, err
	}
	out, err := invokeEnvelope[port.EvaluateStreamWindowInput, port.EvaluateStreamWindowOutput](
		r, ctx, in.RequestID, "evaluate_stream_window", []string{"evaluate_stream_window", "transform"}, in, r.streamChunkTimeout,
	)
	if err != nil {
		return port.EvaluateStreamWindowOutput{}, err
	}
	if len(out.NextSessionState) > port.MaxSessionStateBytes {
		r.recordABIViolation(ctx, "evaluate_stream_window next_session_state exceeds 64 KiB cap")
		return port.EvaluateStreamWindowOutput{}, &ExecutionFaultError{
			Kind:   FaultKindABIViolation,
			Reason: fmt.Sprintf("next_session_state %d bytes exceeds %d", len(out.NextSessionState), port.MaxSessionStateBytes),
		}
	}
	return out, nil
}

// TransformContext executes Category #6 preamble/RAG transformation.
func (r *Runtime) TransformContext(ctx context.Context, in port.TransformContextInput) (port.TransformContextOutput, error) {
	if err := r.categoryPreflight(ctx, "transform_context"); err != nil {
		return port.TransformContextOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.TransformContextOutput{}, err
	}
	out, err := invokeEnvelope[port.TransformContextInput, port.TransformContextOutput](
		r, ctx, in.RequestID, "transform_context", []string{"transform_context", "transform"}, in, r.callTimeout,
	)
	if err != nil {
		return port.TransformContextOutput{}, err
	}
	if err := r.validateCategoryOutbound(ctx, "transform_context", out.ExternalRetrievalSpec); err != nil {
		return port.TransformContextOutput{}, err
	}
	return out, nil
}

// ExportTelemetryBatch executes Category #7 async metadata export.
func (r *Runtime) ExportTelemetryBatch(ctx context.Context, in port.ExportTelemetryBatchInput) (port.ExportTelemetryBatchOutput, error) {
	if err := r.categoryPreflight(ctx, "export_telemetry_batch"); err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	out, err := invokeEnvelope[port.ExportTelemetryBatchInput, port.ExportTelemetryBatchOutput](
		r, ctx, in.BatchID, "export_telemetry_batch", []string{"export_telemetry_batch", "transform"}, in, r.callTimeout,
	)
	if err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	if err := r.validateCategoryOutbound(ctx, "export_telemetry_batch", out.OutboundBatchSpec); err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	return out, nil
}

// FormatNotification executes Category #8 outbox formatting.
func (r *Runtime) FormatNotification(ctx context.Context, in port.FormatNotificationInput) (port.FormatNotificationOutput, error) {
	if err := r.categoryPreflight(ctx, "format_notification"); err != nil {
		return port.FormatNotificationOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.FormatNotificationOutput{}, err
	}
	out, err := invokeEnvelope[port.FormatNotificationInput, port.FormatNotificationOutput](
		r, ctx, in.DeliveryID, "format_notification", []string{"format_notification", "transform"}, in, r.callTimeout,
	)
	if err != nil {
		return port.FormatNotificationOutput{}, err
	}
	if err := r.validateCategoryOutbound(ctx, "format_notification", out.OutboundWebhookSpec); err != nil {
		return port.FormatNotificationOutput{}, err
	}
	return out, nil
}

// ParseCatalogFeed executes Category #9 feed parsing.
func (r *Runtime) ParseCatalogFeed(ctx context.Context, in port.ParseCatalogFeedInput) (port.ParseCatalogFeedOutput, error) {
	if err := r.categoryPreflight(ctx, "parse_catalog_feed"); err != nil {
		return port.ParseCatalogFeedOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.ParseCatalogFeedOutput{}, err
	}
	return invokeEnvelope[port.ParseCatalogFeedInput, port.ParseCatalogFeedOutput](
		r, ctx, in.SyncID, "parse_catalog_feed", []string{"parse_catalog_feed", "transform"}, in, r.callTimeout,
	)
}

// InvokeToolConnector executes Category #10 MCP tool translation.
func (r *Runtime) InvokeToolConnector(ctx context.Context, in port.InvokeToolConnectorInput) (port.InvokeToolConnectorOutput, error) {
	if err := r.categoryPreflight(ctx, "invoke_tool_connector"); err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	out, err := invokeEnvelope[port.InvokeToolConnectorInput, port.InvokeToolConnectorOutput](
		r, ctx, in.RequestID, "invoke_tool_connector", []string{"invoke_tool_connector", "transform"}, in, r.callTimeout,
	)
	if err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	if err := r.validateCategoryOutbound(ctx, "invoke_tool_connector", out.OutboundHTTPSpec); err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	return out, nil
}

// EvaluateAgentMiddleware executes Category #11 A2A/eval guarding.
func (r *Runtime) EvaluateAgentMiddleware(ctx context.Context, in port.EvaluateAgentMiddlewareInput) (port.EvaluateAgentMiddlewareOutput, error) {
	if err := r.categoryPreflight(ctx, "evaluate_agent_middleware"); err != nil {
		return port.EvaluateAgentMiddlewareOutput{}, err
	}
	if err := in.Validate(); err != nil {
		return port.EvaluateAgentMiddlewareOutput{}, err
	}
	return invokeEnvelope[port.EvaluateAgentMiddlewareInput, port.EvaluateAgentMiddlewareOutput](
		r, ctx, in.RequestID, "evaluate_agent_middleware", []string{"evaluate_agent_middleware", "transform"}, in, r.callTimeout,
	)
}
