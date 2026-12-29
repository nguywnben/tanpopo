// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tanpopo

import (
	"context"
	"encoding/json"
	"fmt"
)

// ProviderHandler is the Category #1 guest contract (8 operations).
type ProviderHandler interface {
	BuildValidationProbe(ctx context.Context, in ValidationProbeInput) (UpstreamHttpSpec, error)
	VerifyValidationResult(ctx context.Context, in ValidationResultInput) (ValidationVerdict, error)
	TransformRequest(ctx context.Context, in TransformRequestInput) (UpstreamHttpSpec, error)
	TransformResponse(ctx context.Context, in TransformResponseInput) (NormalizedInferenceResponse, error)
	TransformStreamChunk(ctx context.Context, in StreamChunkInput) (StreamChunkOutput, error)
	NormalizeError(ctx context.Context, in NormalizeErrorInput) (CanonicalProviderError, error)
	ExtractUsage(ctx context.Context, in ExtractUsageInput) (NormalizedUsage, error)
	InspectNativeRequest(ctx context.Context, in NativeRequestInput) (NativeRoutingHints, error)
}

// Optional category seams. A handler implements whichever categories its
// manifest declares; dispatch fails closed with ErrUnsupportedOp for
// operations the handler does not implement.

type GuardrailHandler interface {
	EvaluateGuardrail(ctx context.Context, in GuardrailInput) (GuardrailVerdict, error)
	EvaluateStreamWindow(ctx context.Context, in EvaluateStreamWindowInput) (EvaluateStreamWindowOutput, error)
}

type AuthHandler interface {
	EvaluateAuth(ctx context.Context, in EvaluateAuthInput) (EvaluateAuthOutput, error)
}

type RoutingHandler interface {
	ScoreCandidates(ctx context.Context, in ScoreCandidatesInput) (ScoreCandidatesOutput, error)
}

type ContextHandler interface {
	TransformContext(ctx context.Context, in TransformContextInput) (TransformContextOutput, error)
}

type TelemetryHandler interface {
	ExportTelemetryBatch(ctx context.Context, in ExportTelemetryBatchInput) (ExportTelemetryBatchOutput, error)
}

type NotificationHandler interface {
	FormatNotification(ctx context.Context, in FormatNotificationInput) (FormatNotificationOutput, error)
}

type CatalogHandler interface {
	ParseCatalogFeed(ctx context.Context, in ParseCatalogFeedInput) (ParseCatalogFeedOutput, error)
}

type ToolHandler interface {
	InvokeToolConnector(ctx context.Context, in InvokeToolConnectorInput) (InvokeToolConnectorOutput, error)
}

type AgentMiddlewareHandler interface {
	EvaluateAgentMiddleware(ctx context.Context, in EvaluateAgentMiddlewareInput) (EvaluateAgentMiddlewareOutput, error)
}

type DiscoveryHandler interface {
	DiscoverModels(ctx context.Context, in DiscoverModelsInput) (DiscoverModelsOutput, error)
}

type CancelHandler interface {
	CancelExecution(ctx context.Context, sig CancelExecutionSignal) (CancelAck, error)
}

func decodeInto[T any](payload []byte) (T, error) {
	var out T
	if err := json.Unmarshal(payload, &out); err != nil {
		return out, fmt.Errorf("%w: decode input: %v", ErrInvalidSpec, err)
	}
	return out, nil
}

func call[In any, Out any](ctx context.Context, payload []byte, fn func(context.Context, In) (Out, error)) ([]byte, error) {
	in, err := decodeInto[In](payload)
	if err != nil {
		return nil, err
	}
	out, err := fn(ctx, in)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("%w: encode output: %v", ErrInvalidSpec, err)
	}
	return raw, nil
}

// Handle dispatches one canonical envelope payload to h. Dedicated
// exports pass the bare input JSON; the shared "transform" export passes
// {"op": "...", "input": {...}} which Handle also accepts.
func Handle(ctx context.Context, h any, op string, payload []byte) ([]byte, error) {
	// Envelope form: unwrap {"op","input"} when present.
	if len(payload) > 0 && payload[0] == '{' {
		var env struct {
			Op    string          `json:"op"`
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(payload, &env); err == nil && env.Op != "" && env.Input != nil {
			op = env.Op
			payload = env.Input
		}
	}
	switch op {
	case "build_validation_probe":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.BuildValidationProbe)
	case "verify_validation_result":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.VerifyValidationResult)
	case "transform_request":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.TransformRequest)
	case "transform_response":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.TransformResponse)
	case "transform_stream_chunk":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.TransformStreamChunk)
	case "normalize_error":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.NormalizeError)
	case "extract_usage":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.ExtractUsage)
	case "inspect_native_request":
		p, ok := h.(ProviderHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.InspectNativeRequest)
	case "evaluate_guardrail":
		p, ok := h.(GuardrailHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.EvaluateGuardrail)
	case "evaluate_stream_window":
		p, ok := h.(GuardrailHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.EvaluateStreamWindow)
	case "evaluate_auth":
		p, ok := h.(AuthHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.EvaluateAuth)
	case "score_candidates":
		p, ok := h.(RoutingHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.ScoreCandidates)
	case "transform_context":
		p, ok := h.(ContextHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.TransformContext)
	case "export_telemetry_batch":
		p, ok := h.(TelemetryHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.ExportTelemetryBatch)
	case "format_notification":
		p, ok := h.(NotificationHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.FormatNotification)
	case "parse_catalog_feed":
		p, ok := h.(CatalogHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.ParseCatalogFeed)
	case "invoke_tool_connector":
		p, ok := h.(ToolHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.InvokeToolConnector)
	case "evaluate_agent_middleware":
		p, ok := h.(AgentMiddlewareHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.EvaluateAgentMiddleware)
	case "discover_models":
		p, ok := h.(DiscoveryHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.DiscoverModels)
	case "cancel_execution":
		p, ok := h.(CancelHandler)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
		}
		return call(ctx, payload, p.CancelExecution)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedOp, op)
	}
}
