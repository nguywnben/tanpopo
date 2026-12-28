// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sidecar

import (
	"context"
	"fmt"
	"net/http"

	"connectrpc.com/connect"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

// TP-IMP-0085 Tier-3 category bindings: the ConnectRPC client and
// handler implement every ABI v1.1 envelope category seam (DOC-11
// §1.1 #1,#2,#4,#6..#11) so OS-isolated sidecars host any executable
// category without Core rebuilds. Handler procedures fail with
// CodeUnimplemented when the wrapped runtime does not implement the
// seam. Categories #3/#5 stay host-side scorer contracts by design.

var (
	_ port.ModelDiscoverer          = (*Client)(nil)
	_ port.AuthEvaluator            = (*Client)(nil)
	_ port.StreamWindowEvaluator    = (*Client)(nil)
	_ port.ContextTransformer       = (*Client)(nil)
	_ port.TelemetryExporter        = (*Client)(nil)
	_ port.NotificationSink         = (*Client)(nil)
	_ port.CatalogFeedParser        = (*Client)(nil)
	_ port.ToolConnector            = (*Client)(nil)
	_ port.AgentMiddlewareEvaluator = (*Client)(nil)
)

// normalizeUsage enforces the CONF-T03-03 host-boundary bridge when an
// ABI version is configured; empty ABIVersion preserves pass-through.
func (c *Client) normalizeUsage(u *port.NormalizedUsage) error {
	if c == nil || u == nil || u.MediaUsage == nil || c.abiVersion == "" {
		return nil
	}
	if _, err := port.NormalizeMediaUsageInPlace(c.abiVersion, u.MediaUsage, false); err != nil {
		return fmt.Errorf("%w: host-boundary media normalization rejected: %w", port.ErrExecutionFault, err)
	}
	return nil
}

// validateReturnedSpec applies port spec validation to specs
// returned by untrusted Tier-3 sidecars before host callers can act
// on them (SA M3 mirror of the wasm validateOutboundSpec gate;
// SM-01 host allowlisting remains the dispatcher's duty).
func validateReturnedSpec(spec *port.UpstreamHttpSpec) error {
	if spec == nil {
		return nil
	}
	return spec.Validate()
}

func validateReturnedInjections(injs []port.CredentialInjectInstruction) error {
	for _, inj := range injs {
		if err := inj.Validate(); err != nil {
			return err
		}
		if !isOpaqueSecretSlotRef(inj.SecretSlotName) {
			return fmt.Errorf("%w: credential injection secret_slot_name must be an opaque slot_ref_/handle_", port.ErrInvalidSpec)
		}
	}
	return nil
}

// DiscoverModels executes ExtensionRuntimeService.DiscoverModels over ConnectRPC.
func (c *Client) DiscoverModels(ctx context.Context, in port.DiscoverModelsInput) (port.DiscoverModelsOutput, error) {
	if err := in.Validate(); err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.callTimeout, c.discoverModels, &in)
	if err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	if err := validateReturnedSpec(out.NextProbe); err != nil {
		return port.DiscoverModelsOutput{}, err
	}
	return out, nil
}

// EvaluateAuth executes ExtensionRuntimeService.EvaluateAuth over ConnectRPC.
func (c *Client) EvaluateAuth(ctx context.Context, in port.EvaluateAuthInput) (port.EvaluateAuthOutput, error) {
	if err := in.Validate(); err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.callTimeout, c.evaluateAuth, &in)
	if err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	if err := validateReturnedSpec(out.TokenExchangeProbe); err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	if err := validateReturnedInjections(out.OutboundCredentialInjections); err != nil {
		return port.EvaluateAuthOutput{}, err
	}
	return out, nil
}

// EvaluateStreamWindow executes ExtensionRuntimeService.EvaluateStreamWindow over ConnectRPC.
func (c *Client) EvaluateStreamWindow(ctx context.Context, in port.EvaluateStreamWindowInput) (port.EvaluateStreamWindowOutput, error) {
	if err := in.Validate(); err != nil {
		return port.EvaluateStreamWindowOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.chunkTimeout, c.evaluateStreamWindow, &in)
	if err != nil {
		return port.EvaluateStreamWindowOutput{}, err
	}
	if len(out.NextSessionState) > MaxSessionStateBytes {
		return port.EvaluateStreamWindowOutput{}, fmt.Errorf("%w: next_session_state exceeds %d bytes", port.ErrInvalidSpec, MaxSessionStateBytes)
	}
	return out, nil
}

// TransformContext executes ExtensionRuntimeService.TransformContext over ConnectRPC.
func (c *Client) TransformContext(ctx context.Context, in port.TransformContextInput) (port.TransformContextOutput, error) {
	if err := in.Validate(); err != nil {
		return port.TransformContextOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.callTimeout, c.transformContext, &in)
	if err != nil {
		return port.TransformContextOutput{}, err
	}
	if err := validateReturnedSpec(out.ExternalRetrievalSpec); err != nil {
		return port.TransformContextOutput{}, err
	}
	return out, nil
}

// ExportTelemetryBatch executes ExtensionRuntimeService.ExportTelemetryBatch over ConnectRPC.
func (c *Client) ExportTelemetryBatch(ctx context.Context, in port.ExportTelemetryBatchInput) (port.ExportTelemetryBatchOutput, error) {
	if err := in.Validate(); err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.callTimeout, c.exportTelemetryBatch, &in)
	if err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	if err := validateReturnedSpec(out.OutboundBatchSpec); err != nil {
		return port.ExportTelemetryBatchOutput{}, err
	}
	return out, nil
}

// FormatNotification executes ExtensionRuntimeService.FormatNotification over ConnectRPC.
func (c *Client) FormatNotification(ctx context.Context, in port.FormatNotificationInput) (port.FormatNotificationOutput, error) {
	if err := in.Validate(); err != nil {
		return port.FormatNotificationOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.callTimeout, c.formatNotification, &in)
	if err != nil {
		return port.FormatNotificationOutput{}, err
	}
	if err := validateReturnedSpec(out.OutboundWebhookSpec); err != nil {
		return port.FormatNotificationOutput{}, err
	}
	return out, nil
}

// ParseCatalogFeed executes ExtensionRuntimeService.ParseCatalogFeed over ConnectRPC.
func (c *Client) ParseCatalogFeed(ctx context.Context, in port.ParseCatalogFeedInput) (port.ParseCatalogFeedOutput, error) {
	if err := in.Validate(); err != nil {
		return port.ParseCatalogFeedOutput{}, err
	}
	return invokeUnary(c, ctx, c.callTimeout, c.parseCatalogFeed, &in)
}

// InvokeToolConnector executes ExtensionRuntimeService.InvokeToolConnector over ConnectRPC.
func (c *Client) InvokeToolConnector(ctx context.Context, in port.InvokeToolConnectorInput) (port.InvokeToolConnectorOutput, error) {
	if err := in.Validate(); err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	out, err := invokeUnary(c, ctx, c.callTimeout, c.invokeToolConnector, &in)
	if err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	if err := validateReturnedSpec(out.OutboundHTTPSpec); err != nil {
		return port.InvokeToolConnectorOutput{}, err
	}
	return out, nil
}

// EvaluateAgentMiddleware executes ExtensionRuntimeService.EvaluateAgentMiddleware over ConnectRPC.
func (c *Client) EvaluateAgentMiddleware(ctx context.Context, in port.EvaluateAgentMiddlewareInput) (port.EvaluateAgentMiddlewareOutput, error) {
	if err := in.Validate(); err != nil {
		return port.EvaluateAgentMiddlewareOutput{}, err
	}
	return invokeUnary(c, ctx, c.callTimeout, c.evaluateAgentMiddleware, &in)
}

func unimplementedCategory(op string) error {
	return connect.NewError(connect.CodeUnimplemented, fmt.Errorf("sidecar runtime does not implement %s", op))
}

// registerCategoryHandlers binds the ABI v1.1 category procedures on
// the handler mux. Runtimes lacking a seam answer CodeUnimplemented.
func registerCategoryHandlers(mux *http.ServeMux, rt port.ExtensionRuntime, opts []connect.HandlerOption, handleErr func(error) error) {
	mux.Handle(ProcDiscoverModels, connect.NewUnaryHandler(ProcDiscoverModels, func(ctx context.Context, req *connect.Request[port.DiscoverModelsInput]) (*connect.Response[port.DiscoverModelsOutput], error) {
		seam, ok := rt.(port.ModelDiscoverer)
		if !ok {
			return nil, unimplementedCategory("DiscoverModels")
		}
		out, err := seam.DiscoverModels(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcEvaluateAuth, connect.NewUnaryHandler(ProcEvaluateAuth, func(ctx context.Context, req *connect.Request[port.EvaluateAuthInput]) (*connect.Response[port.EvaluateAuthOutput], error) {
		seam, ok := rt.(port.AuthEvaluator)
		if !ok {
			return nil, unimplementedCategory("EvaluateAuth")
		}
		out, err := seam.EvaluateAuth(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcEvaluateStreamWindow, connect.NewUnaryHandler(ProcEvaluateStreamWindow, func(ctx context.Context, req *connect.Request[port.EvaluateStreamWindowInput]) (*connect.Response[port.EvaluateStreamWindowOutput], error) {
		seam, ok := rt.(port.StreamWindowEvaluator)
		if !ok {
			return nil, unimplementedCategory("EvaluateStreamWindow")
		}
		out, err := seam.EvaluateStreamWindow(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcTransformContext, connect.NewUnaryHandler(ProcTransformContext, func(ctx context.Context, req *connect.Request[port.TransformContextInput]) (*connect.Response[port.TransformContextOutput], error) {
		seam, ok := rt.(port.ContextTransformer)
		if !ok {
			return nil, unimplementedCategory("TransformContext")
		}
		out, err := seam.TransformContext(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcExportTelemetryBatch, connect.NewUnaryHandler(ProcExportTelemetryBatch, func(ctx context.Context, req *connect.Request[port.ExportTelemetryBatchInput]) (*connect.Response[port.ExportTelemetryBatchOutput], error) {
		seam, ok := rt.(port.TelemetryExporter)
		if !ok {
			return nil, unimplementedCategory("ExportTelemetryBatch")
		}
		out, err := seam.ExportTelemetryBatch(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcFormatNotification, connect.NewUnaryHandler(ProcFormatNotification, func(ctx context.Context, req *connect.Request[port.FormatNotificationInput]) (*connect.Response[port.FormatNotificationOutput], error) {
		seam, ok := rt.(port.NotificationSink)
		if !ok {
			return nil, unimplementedCategory("FormatNotification")
		}
		out, err := seam.FormatNotification(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcParseCatalogFeed, connect.NewUnaryHandler(ProcParseCatalogFeed, func(ctx context.Context, req *connect.Request[port.ParseCatalogFeedInput]) (*connect.Response[port.ParseCatalogFeedOutput], error) {
		seam, ok := rt.(port.CatalogFeedParser)
		if !ok {
			return nil, unimplementedCategory("ParseCatalogFeed")
		}
		out, err := seam.ParseCatalogFeed(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcInvokeToolConnector, connect.NewUnaryHandler(ProcInvokeToolConnector, func(ctx context.Context, req *connect.Request[port.InvokeToolConnectorInput]) (*connect.Response[port.InvokeToolConnectorOutput], error) {
		seam, ok := rt.(port.ToolConnector)
		if !ok {
			return nil, unimplementedCategory("InvokeToolConnector")
		}
		out, err := seam.InvokeToolConnector(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
	mux.Handle(ProcEvaluateAgentMiddleware, connect.NewUnaryHandler(ProcEvaluateAgentMiddleware, func(ctx context.Context, req *connect.Request[port.EvaluateAgentMiddlewareInput]) (*connect.Response[port.EvaluateAgentMiddlewareOutput], error) {
		seam, ok := rt.(port.AgentMiddlewareEvaluator)
		if !ok {
			return nil, unimplementedCategory("EvaluateAgentMiddleware")
		}
		out, err := seam.EvaluateAgentMiddleware(ctx, *req.Msg)
		if err != nil {
			return nil, handleErr(err)
		}
		return connect.NewResponse(&out), nil
	}, opts...))
}
