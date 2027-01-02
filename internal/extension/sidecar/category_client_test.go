// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sidecar

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// categoryMockRuntime adds the ABI v1.1 category seams on top of the
// existing 10-RPC mock.
type categoryMockRuntime struct {
	*mockSidecarRuntime
	extractSeconds float64
	badNotifyURL   string
	badAuthInj     bool
}

func (r *categoryMockRuntime) ExtractUsage(_ context.Context, _ port.ExtractUsageInput) (port.NormalizedUsage, error) {
	r.rpcCount.Add(1)
	u := port.NormalizedUsage{InputTokens: 4, OutputTokens: 6, Accuracy: port.UsageAccuracyExact}
	if r.extractSeconds != 0 {
		u.MediaUsage = &port.MediaUsage{AudioInputSeconds: r.extractSeconds}
	}
	return u, nil
}

func (r *categoryMockRuntime) DiscoverModels(_ context.Context, _ port.DiscoverModelsInput) (port.DiscoverModelsOutput, error) {
	r.rpcCount.Add(1)
	return port.DiscoverModelsOutput{DiscoveredModels: []port.DiscoveredModelDescriptor{{VendorModelID: "m1", EntitledForConnection: true}}}, nil
}

func (r *categoryMockRuntime) EvaluateAuth(_ context.Context, _ port.EvaluateAuthInput) (port.EvaluateAuthOutput, error) {
	r.rpcCount.Add(1)
	out := port.EvaluateAuthOutput{Authenticated: true, ExternalSubjectID: "sub-1"}
	if r.badAuthInj {
		out.OutboundCredentialInjections = []port.CredentialInjectInstruction{{
			SecretSlotName: "",
			FieldName:      "Authorization",
			TargetLocation: port.CredentialTargetLocationHeader,
		}}
	}
	return out, nil
}

func (r *categoryMockRuntime) EvaluateStreamWindow(_ context.Context, in port.EvaluateStreamWindowInput) (port.EvaluateStreamWindowOutput, error) {
	r.rpcCount.Add(1)
	return port.EvaluateStreamWindowOutput{Allowed: true, SafeFlushUTF8Bytes: in.UTF8WindowBytes}, nil
}

func (r *categoryMockRuntime) TransformContext(_ context.Context, in port.TransformContextInput) (port.TransformContextOutput, error) {
	r.rpcCount.Add(1)
	return port.TransformContextOutput{TransformedRequestJSON: in.NormalizedRequestJSON}, nil
}

func (r *categoryMockRuntime) ExportTelemetryBatch(_ context.Context, _ port.ExportTelemetryBatchInput) (port.ExportTelemetryBatchOutput, error) {
	r.rpcCount.Add(1)
	return port.ExportTelemetryBatchOutput{ExportedRecordsCount: 3}, nil
}

func (r *categoryMockRuntime) FormatNotification(_ context.Context, _ port.FormatNotificationInput) (port.FormatNotificationOutput, error) {
	r.rpcCount.Add(1)
	url := "https://hooks.example.com/x"
	if r.badNotifyURL != "" {
		url = r.badNotifyURL
	}
	return port.FormatNotificationOutput{OutboundWebhookSpec: &port.UpstreamHttpSpec{Method: http.MethodPost, TargetURL: url}}, nil
}

func (r *categoryMockRuntime) ParseCatalogFeed(_ context.Context, _ port.ParseCatalogFeedInput) (port.ParseCatalogFeedOutput, error) {
	r.rpcCount.Add(1)
	return port.ParseCatalogFeedOutput{ParsedModelsCount: 7}, nil
}

func (r *categoryMockRuntime) InvokeToolConnector(_ context.Context, _ port.InvokeToolConnectorInput) (port.InvokeToolConnectorOutput, error) {
	r.rpcCount.Add(1)
	return port.InvokeToolConnectorOutput{MCPStructuredResultJSON: []byte(`{"ok":true}`)}, nil
}

func (r *categoryMockRuntime) EvaluateAgentMiddleware(_ context.Context, _ port.EvaluateAgentMiddlewareInput) (port.EvaluateAgentMiddlewareOutput, error) {
	r.rpcCount.Add(1)
	return port.EvaluateAgentMiddlewareOutput{Allowed: true}, nil
}

// startCategoryPair spins the mTLS pair used by the legacy suite.
func startCategoryPair(t *testing.T, rt port.ExtensionRuntime, abiVersion string) *Client {
	t.Helper()
	clk := clock.NewFakeClock(time.Unix(1_760_000_000, 0).UTC())
	nowFn := clk.Now
	ca, err := NewEphemeralCA(DefaultCACertTTL, nowFn)
	if err != nil {
		t.Fatalf("NewEphemeralCA: %v", err)
	}
	clientSPIFFE := "spiffe://tanpopo.internal/core/gateway"
	serverSPIFFE := "spiffe://tanpopo.internal/sidecar/cat-1"
	clientSrc, err := NewRotatingCertSource(ca, clientSPIFFE, false, 20*time.Second)
	if err != nil {
		t.Fatalf("client cert source: %v", err)
	}
	serverSrc, err := NewRotatingCertSource(ca, serverSPIFFE, true, 20*time.Second)
	if err != nil {
		t.Fatalf("server cert source: %v", err)
	}
	serverTLS, err := BuildServerTLSConfig(ca, serverSrc, clientSPIFFE)
	if err != nil {
		t.Fatalf("server TLS: %v", err)
	}
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	tlsLn := tls.NewListener(rawLn, serverTLS)
	srv := &http.Server{Handler: NewConnectHandler(rt), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(tlsLn) }()
	t.Cleanup(func() { _ = srv.Close() })

	cl, err := NewClient(Config{
		Enabled:              true,
		InstallationID:       "ext_cat_1",
		EndpointURL:          "https://" + rawLn.Addr().String(),
		CA:                   ca,
		ClientCertSource:     clientSrc,
		ExpectedServerSPIFFE: serverSPIFFE,
		Now:                  nowFn,
		ABIVersion:           abiVersion,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

func TestTP0085SidecarCategoryRoundTrip(t *testing.T) {
	rt := &categoryMockRuntime{mockSidecarRuntime: &mockSidecarRuntime{}}
	cl := startCategoryPair(t, rt, "1.1")
	ctx := context.Background()

	out, err := cl.DiscoverModels(ctx, port.DiscoverModelsInput{RequestID: "r1", StepIndex: 1})
	if err != nil || len(out.DiscoveredModels) != 1 || out.DiscoveredModels[0].VendorModelID != "m1" {
		t.Fatalf("DiscoverModels: %+v err=%v", out, err)
	}
	auth, err := cl.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r2", AssertionKind: "OIDC_JWT"})
	if err != nil || !auth.Authenticated || auth.ExternalSubjectID != "sub-1" {
		t.Fatalf("EvaluateAuth: %+v err=%v", auth, err)
	}
	win, err := cl.EvaluateStreamWindow(ctx, port.EvaluateStreamWindowInput{RequestID: "r3", Stage: port.GuardrailStagePreRequest, UTF8WindowBytes: []byte("hi")})
	if err != nil || !win.Allowed || string(win.SafeFlushUTF8Bytes) != "hi" {
		t.Fatalf("EvaluateStreamWindow: %+v err=%v", win, err)
	}
	tc, err := cl.TransformContext(ctx, port.TransformContextInput{RequestID: "r4", NormalizedRequestJSON: []byte(`{}`)})
	if err != nil || string(tc.TransformedRequestJSON) != `{}` {
		t.Fatalf("TransformContext: %+v err=%v", tc, err)
	}
	exp, err := cl.ExportTelemetryBatch(ctx, port.ExportTelemetryBatchInput{BatchID: "b1", RecordKind: port.TelemetryKindAudit})
	if err != nil || exp.ExportedRecordsCount != 3 {
		t.Fatalf("ExportTelemetryBatch: %+v err=%v", exp, err)
	}
	notif, err := cl.FormatNotification(ctx, port.FormatNotificationInput{DeliveryID: "d1", Severity: "INFO"})
	if err != nil || notif.OutboundWebhookSpec == nil {
		t.Fatalf("FormatNotification: %+v err=%v", notif, err)
	}
	feed, err := cl.ParseCatalogFeed(ctx, port.ParseCatalogFeedInput{SyncID: "s1", RawFeedBytes: []byte("{}")})
	if err != nil || feed.ParsedModelsCount != 7 {
		t.Fatalf("ParseCatalogFeed: %+v err=%v", feed, err)
	}
	tool, err := cl.InvokeToolConnector(ctx, port.InvokeToolConnectorInput{RequestID: "r5", ToolName: "lookup"})
	if err != nil || string(tool.MCPStructuredResultJSON) != `{"ok":true}` {
		t.Fatalf("InvokeToolConnector: %+v err=%v", tool, err)
	}
	mw, err := cl.EvaluateAgentMiddleware(ctx, port.EvaluateAgentMiddlewareInput{RequestID: "r6", HookStage: port.AgentHookA2APreSend})
	if err != nil || !mw.Allowed {
		t.Fatalf("EvaluateAgentMiddleware: %+v err=%v", mw, err)
	}
	// Client-side validation fails closed before any RPC.
	before := rt.rpcCount.Load()
	if _, err := cl.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r7", AssertionKind: "BOGUS"}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("invalid assertion_kind must fail closed client-side, got %v", err)
	}
	if rt.rpcCount.Load() != before {
		t.Fatal("invalid input must not reach the sidecar runtime")
	}
}

func TestTP0085SidecarCategoryUnimplemented(t *testing.T) {
	// Plain 10-RPC mock lacks category seams: handler must answer
	// CodeUnimplemented (surfaced as ErrExecutionFault by the client).
	cl := startCategoryPair(t, &mockSidecarRuntime{}, "")
	_, err := cl.DiscoverModels(context.Background(), port.DiscoverModelsInput{RequestID: "r1", StepIndex: 1})
	if !errors.Is(err, port.ErrExecutionFault) {
		t.Fatalf("expected ErrExecutionFault for unimplemented category, got %v", err)
	}
}

func TestTP0085SidecarMediaBridgeEnforcement(t *testing.T) {
	ctx := context.Background()
	// ABI v1.1 sidecar returning float seconds fails closed at host.
	rt11 := &categoryMockRuntime{mockSidecarRuntime: &mockSidecarRuntime{}, extractSeconds: 0.5}
	cl11 := startCategoryPair(t, rt11, "1.1")
	if _, err := cl11.ExtractUsage(ctx, port.ExtractUsageInput{RequestID: "r1"}); !errors.Is(err, port.ErrDeprecatedFloatMediaUsage) {
		t.Fatalf("v1.1 float must fail closed with deprecated_float_media_usage, got %v", err)
	}
	// Legacy ABI v1.0 sidecar converts once to HalfEven millis.
	rt10 := &categoryMockRuntime{mockSidecarRuntime: &mockSidecarRuntime{}, extractSeconds: 1.2355}
	cl10 := startCategoryPair(t, rt10, "1.0")
	usage, err := cl10.ExtractUsage(ctx, port.ExtractUsageInput{RequestID: "r1"})
	if err != nil {
		t.Fatalf("legacy bridge must succeed: %v", err)
	}
	if usage.MediaUsage == nil || usage.MediaUsage.AudioInputMillis != 1236 || usage.MediaUsage.AudioInputSeconds != 0 {
		t.Fatalf("legacy bridge must yield 1236ms/zero float, got %+v", usage.MediaUsage)
	}
}

// SA M3 (sidecar mirror): specs/injections returned by untrusted
// Tier-3 code must pass port validation on the host client before
// callers can act on them.
func TestTP0085SidecarCategorySpecValidation(t *testing.T) {
	ctx := context.Background()
	rt := &categoryMockRuntime{
		mockSidecarRuntime: &mockSidecarRuntime{},
		badNotifyURL:       "https://user:pass@hooks.example.com/x",
		badAuthInj:         true,
	}
	cl := startCategoryPair(t, rt, "1.1")
	if _, err := cl.FormatNotification(ctx, port.FormatNotificationInput{DeliveryID: "d1", Severity: "INFO"}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("userinfo webhook URL must fail closed client-side, got %v", err)
	}
	if _, err := cl.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r1", AssertionKind: "OIDC_JWT"}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("empty-slot credential injection must fail closed client-side, got %v", err)
	}
}
