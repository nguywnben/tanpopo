// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package otel_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"go.uber.org/goleak"
	"google.golang.org/protobuf/proto"

	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// AC-050-01: a collector inside the allowed CIDR receives gen_ai.* spans
// linked to the inbound traceparent with 0 prompt bytes.
func TestTP0076GenAICIDRExport(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	var (
		mu       sync.Mutex
		requests []*coltracepb.ExportTraceServiceRequest
		raw      [][]byte
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		raw = append(raw, body)
		req := &coltracepb.ExportTraceServiceRequest{}
		if err := proto.Unmarshal(body, req); err == nil {
			requests = append(requests, req)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		ServiceName:        "tanpopo-0076",
		OTLPEndpoint:       collector.URL,
		OTLPAllowPrivateIP: true,
		OTLPAllowedCIDRs:   []string{"127.0.0.0/8"},
		CapturePayloads:    false,
		FlushInterval:      10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	ctx := context.Background()
	parentTraceID := "0123456789abcdef0123456789abcdef"
	sCtx, root, tid := pipe.StartRequestSpan(ctx, "00-"+parentTraceID+"-0123456789abcdef-01", "req_0076_ac050", "unified_http")
	if tid != parentTraceID {
		t.Fatalf("traceparent trace_id = %q want %q", tid, parentTraceID)
	}
	_, child := pipe.StartStageSpan(sCtx, "RouteAttempt",
		attribute.String("logical_model", "model-alpha"),
		attribute.String("adapter_id", "adapter-x"),
		attribute.String("prompt", "TOPSECRET-PROMPT-BYTES-0076"),
	)
	pipe.EndSpan(child, nil)
	pipe.EndSpan(root, nil)
	if err := pipe.ForceFlush(ctx); err != nil {
		t.Fatalf("ForceFlush: %v", err)
	}
	if err := pipe.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(requests)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) == 0 {
		t.Fatal("collector received no spans")
	}
	for _, chunk := range raw {
		if strings.Contains(string(chunk), "TOPSECRET-PROMPT-BYTES-0076") {
			t.Fatal("prompt bytes leaked to collector")
		}
	}
	found := map[string]string{}
	var gotTraceID string
	for _, req := range requests {
		for _, rs := range req.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				for _, sp := range ss.Spans {
					gotTraceID = fmt.Sprintf("%x", sp.TraceId)
					for _, kv := range sp.Attributes {
						if kv.Value != nil && kv.Value.GetStringValue() != "" {
							found[kv.Key] = kv.Value.GetStringValue()
						}
					}
				}
			}
		}
	}
	if gotTraceID != parentTraceID {
		t.Fatalf("exported trace_id = %q want parent %q", gotTraceID, parentTraceID)
	}
	if found[otel.GenAIAttrOperationName] != "chat" {
		t.Fatalf("gen_ai.operation.name = %q want chat (attrs=%v)", found[otel.GenAIAttrOperationName], found)
	}
	if found[otel.GenAIAttrRequestModel] != "model-alpha" {
		t.Fatalf("gen_ai.request.model = %q want model-alpha", found[otel.GenAIAttrRequestModel])
	}
	if found[otel.GenAIAttrProviderName] != "adapter-x" {
		t.Fatalf("gen_ai.provider.name = %q want adapter-x", found[otel.GenAIAttrProviderName])
	}
}

// AC-050-02: endpoint outside allowed CIDRs (or IMDS even when listed) is
// blocked fail-closed; endpoint inside the CIDR with private allowed passes.
func TestTP0076CollectorCIDRGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := []struct {
		name     string
		endpoint string
		allow    bool
		cidrs    []string
		wantErr  bool
	}{
		{"in-cidr-private", "https://10.42.1.15:4317", true, []string{"10.42.0.0/16"}, false},
		{"out-of-cidr", "https://10.99.0.5:4317", true, []string{"10.42.0.0/16"}, true},
		{"imds-listed", "http://169.254.169.254/latest/meta-data", true, []string{"169.254.0.0/16"}, true},
		{"imds-unlisted", "http://169.254.169.254:4318", true, nil, true},
		{"private-not-allowed", "https://10.42.1.15:4317", false, []string{"10.42.0.0/16"}, true},
		{"loopback-in-cidr", "http://127.0.0.1:4318", true, []string{"127.0.0.0/8"}, false},
		{"loopback-out-of-cidr", "http://127.0.0.1:4318", true, []string{"10.42.0.0/16"}, true},
	}
	for _, tc := range cases {
		err := otel.ValidateCollectorEndpoint(ctx, tc.endpoint, tc.allow, tc.cidrs, nil)
		if tc.wantErr && !errors.Is(err, otel.ErrSSRFCIDRDisallowed) {
			t.Errorf("%s: err=%v want ErrSSRFCIDRDisallowed", tc.name, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("%s: err=%v want nil", tc.name, err)
		}
	}
}

// AC-050-02 blind probe: reachable loopback collector inside CIDR probes
// true; IMDS never dials.
func TestTP0076ProbeCollector(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	res := otel.ProbeCollector(context.Background(), srv.URL, true, []string{"127.0.0.0/8"}, nil, 2*time.Second)
	if !res.Reachable {
		t.Fatalf("loopback probe = %+v want reachable", res)
	}
	res = otel.ProbeCollector(context.Background(), "http://169.254.169.254:4318", true, []string{"169.254.0.0/16"}, nil, 500*time.Millisecond)
	if res.Reachable {
		t.Fatalf("IMDS probe reachable: %+v", res)
	}
}

// AC-050-03: blackholed collector caps the ring at 32 MiB, increments the
// drop counter, and span completion never blocks.
func TestTP0076BlackholeRingCap32MiB(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	if otel.DefaultMaxRingBufferBytes != 32<<20 {
		t.Fatalf("DefaultMaxRingBufferBytes=%d want 32MiB", otel.DefaultMaxRingBufferBytes)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		var held []net.Conn
		defer func() {
			for _, c := range held {
				_ = c.Close()
			}
		}()
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			held = append(held, c)
		}
	}()
	defer func() { _ = ln.Close(); <-acceptDone }()

	const maxBuf = 64 * 1024
	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		OTLPEndpoint:       "http://" + ln.Addr().String() + "/v1/traces",
		OTLPAllowPrivateIP: true,
		OTLPAllowedCIDRs:   []string{"127.0.0.1/32"},
		MaxRingBufferBytes: maxBuf,
		ExportTimeout:      100 * time.Millisecond,
		FlushInterval:      10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 400; i++ {
		_, root, _ := pipe.StartRequestSpan(ctx, "", fmt.Sprintf("req_bh76_%d", i), "unified_http")
		pipe.EndSpan(root, nil)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("span completion blocked on blackholed collector: %v", elapsed)
	}
	_, peak, dropped := pipe.Ring.BufferStats()
	if peak > maxBuf {
		t.Fatalf("ring peak %d exceeds configured cap %d (hard cap %d)", peak, maxBuf, otel.DefaultMaxRingBufferBytes)
	}
	if dropped == 0 {
		t.Fatal("expected dropped span counter > 0 under blackhole")
	}
	if err := pipe.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// Shipped presets validate under their own guard policy and render the
// documented PG-008 env surface.
func TestTP0076DefaultPresetsValid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, p := range otel.DefaultCollectorPresets() {
		if err := otel.ValidateCollectorEndpoint(ctx, p.Endpoint, p.AllowPrivateIP, p.AllowedCIDRs, nil); err != nil {
			t.Errorf("preset %s invalid under own policy: %v", p.Name, err)
		}
		lines := otel.PresetEnvLines(p)
		if !strings.Contains(lines, "TANPOPO_OTLP_ENDPOINT="+p.Endpoint) {
			t.Errorf("preset %s env lines missing endpoint: %q", p.Name, lines)
		}
		if len(p.AllowedCIDRs) > 0 && !strings.Contains(lines, "TANPOPO_OTLP_ALLOWED_CIDRS=") {
			t.Errorf("preset %s env lines missing CIDRs: %q", p.Name, lines)
		}
	}
	got, err := otel.ParseAllowedCIDRs("10.42.0.0/16, 127.0.0.1,10.42.0.0/16")
	if err != nil {
		t.Fatalf("ParseAllowedCIDRs: %v", err)
	}
	if len(got) != 2 || got[0] != "10.42.0.0/16" || got[1] != "127.0.0.1/32" {
		t.Fatalf("ParseAllowedCIDRs = %v", got)
	}
	if _, err := otel.ParseAllowedCIDRs("not-a-cidr"); err == nil {
		t.Fatal("expected error for invalid CIDR")
	}
	// SA M3: allow-everything CIDRs are rejected.
	if _, err := otel.ParseAllowedCIDRs("0.0.0.0/0"); err == nil {
		t.Fatal("expected error for 0.0.0.0/0")
	}
	if _, err := otel.ParseAllowedCIDRs("::/0"); err == nil {
		t.Fatal("expected error for ::/0")
	}
}
