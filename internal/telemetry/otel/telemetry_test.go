// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package otel_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"go.uber.org/goleak"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

func random32Key(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, vault.KeySizeBytes)
	if _, err := rand.Read(k); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return k
}

func TestMetricLabelAllowlistNEG1AndTenantToggle(t *testing.T) {
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}

	// NEG-1: Reject banned high-cardinality labels.
	for _, badLabel := range []string{"request_id", "virtual_key_id", "user_id", "prompt_hash", "email", "url", "prompt"} {
		if err := otel.ValidateMetricLabels("org_id", badLabel); !errors.Is(err, otel.ErrDisallowedMetricLabel) {
			t.Fatalf("expected ErrDisallowedMetricLabel for %q, got %v", badLabel, err)
		}
		if _, err := reg.RegisterCustomCounter("tanpopo_bad_custom_total", "bad", badLabel); !errors.Is(err, otel.ErrDisallowedMetricLabel) {
			t.Fatalf("expected RegisterCustomCounter rejection for %q, got %v", badLabel, err)
		}
	}

	// Allowed labels succeed.
	if err := otel.ValidateMetricLabels("org_id", "project_id", "adapter_id", "logical_model", "status_class", "error_code", "accuracy_tier"); err != nil {
		t.Fatalf("expected allowed labels to pass: %v", err)
	}
	if _, err := reg.RegisterCustomCounter("tanpopo_good_custom_total", "good", "org_id", "logical_model"); err != nil {
		t.Fatalf("expected valid custom counter to succeed: %v", err)
	}

	// Direct ServeHTTP without ScrapeBearerToken fails closed with
	// 403 metrics_token_unconfigured (FEAT-049) unless
	// AllowUnauthenticatedScrape is explicitly enabled.
	defaultRec := httptest.NewRecorder()
	reg.ServeHTTP(defaultRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if defaultRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 fail-closed on unauthenticated ServeHTTP when ScrapeBearerToken is unset, got %d", defaultRec.Code)
	}
	if !strings.Contains(defaultRec.Body.String(), "metrics_token_unconfigured") {
		t.Fatalf("expected metrics_token_unconfigured code, got %s", defaultRec.Body.String())
	}

	// OPS-AC-12 cluster toggle: IncludeTenantLabels = false removes org_id/project_id from exposition.
	f := false
	noTenantReg, err := otel.NewMetricsRegistry(otel.MetricsConfig{
		IncludeTenantLabels:        &f,
		AllowUnauthenticatedScrape: true,
	})
	if err != nil {
		t.Fatalf("NewMetricsRegistry(IncludeTenantLabels=false): %v", err)
	}
	noTenantReg.RecordHTTPRequest("unified_http", "org_secret", "prj_secret", "gpt-4o", 200, "")
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	noTenantReg.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /metrics, got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `org_id="`) || strings.Contains(body, `project_id="`) {
		t.Fatalf("expected org_id and project_id omitted when IncludeTenantLabels=false, got:\n%s", body)
	}
}

func TestOPSAC12BoundedSeriesAcross100kUniqueRequests(t *testing.T) {
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{
		ScrapeBearerToken: "scrape-secret-tok",
	})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}

	// Emit 100,000 events across 100,000 simulated unique request_id/virtual_key_id combinations
	// against bounded tenant/model/status dimensions and prove series count plateaus completely flat.
	for i := 0; i < 10000; i++ {
		reg.RecordHTTPRequest("unified_http", "org_1", "prj_1", "gpt-4o", 200, "")
		reg.RecordProxyOverhead("unified_http", "wasm", 250*time.Microsecond)
		reg.RecordUpstreamCall("adp_openai", "gpt-4o", "US", 200, "total", 20*time.Millisecond)
		reg.RecordUsageSettlement("org_1", "prj_1", "gpt-4o", "EXACT")
	}
	baseCount, err := reg.TimeSeriesCount()
	if err != nil || baseCount == 0 {
		t.Fatalf("unexpected base TimeSeriesCount=%d err=%v", baseCount, err)
	}

	for i := 10000; i < 100000; i++ {
		reg.RecordHTTPRequest("unified_http", "org_1", "prj_1", "gpt-4o", 200, "")
		reg.RecordProxyOverhead("unified_http", "wasm", 300*time.Microsecond)
		reg.RecordUpstreamCall("adp_openai", "gpt-4o", "US", 200, "total", 25*time.Millisecond)
		reg.RecordUsageSettlement("org_1", "prj_1", "gpt-4o", "EXACT")
	}
	after100kCount, err := reg.TimeSeriesCount()
	if err != nil {
		t.Fatalf("TimeSeriesCount after 100k: %v", err)
	}
	if after100kCount != baseCount {
		t.Fatalf("metric series grew with request volume: base=%d after100k=%d", baseCount, after100kCount)
	}

	// Verify /metrics bearer token guard + Prometheus text output.
	unauthRec := httptest.NewRecorder()
	reg.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", unauthRec.Code)
	}

	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	badReq.Header.Set("Authorization", "Bearer wrong")
	reg.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad token, got %d", badRec.Code)
	}

	postRec := httptest.NewRecorder()
	reg.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /metrics, got %d", postRec.Code)
	}

	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	okReq.Header.Set("Authorization", "Bearer scrape-secret-tok")
	reg.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on authenticated /metrics scrape, got %d", okRec.Code)
	}
	if !strings.Contains(okRec.Body.String(), otel.MetricHTTPRequestsTotal) || !strings.Contains(okRec.Body.String(), "tanpopo_http_requests_total") {
		t.Fatalf("expected canonical counter in /metrics output:\n%s", okRec.Body.String())
	}
}

func TestDebugCaptureTTLNEG2AndProjectDEKBlobRoundtrip(t *testing.T) {
	t.Cleanup(func() {
		goleak.VerifyNone(t)
	})

	ctx := context.Background()
	fc := clock.NewFakeClock(time.UnixMilli(1760000000000))
	nowFn := func() int64 { return fc.Now().UnixMilli() }

	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "otel_debug.db"),
		NowMs:  nowFn,
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	kek, err := vault.NewStaticKEKProvider("kek_v1", random32Key(t))
	if err != nil {
		t.Fatalf("NewStaticKEKProvider: %v", err)
	}
	t.Cleanup(kek.Close)

	vs, err := vault.NewStore(vault.Config{
		DB:            st.RawDB(),
		KEK:           kek,
		NowMs:         nowFn,
		PostShredHook: st.CheckpointWAL,
	})
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	t.Cleanup(vs.Close)

	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "dbg-org", DisplayName: "Dbg Org"})
	if err != nil {
		t.Fatal(err)
	}
	prj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "dbg-prj", DisplayName: "Dbg Prj"})
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		DB:     st.RawDB(),
		Vault:  vs,
		LogOut: &logBuf,
		NowMs:  nowFn,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()

	// NEG-2: ttl_hours = 168 rejected with HTTP 422 debug_capture_ttl_exceeds_72h.
	if _, err := pipe.CreateDebugCaptureSession("sess_bad", org.ID, prj.ID, "", 168); err == nil {
		t.Fatalf("expected NEG-2 rejection for 168h TTL")
	} else {
		var dce *otel.DebugCaptureError
		if !errors.As(err, &dce) || dce.HTTPStatus != http.StatusUnprocessableEntity || dce.Code != "debug_capture_ttl_exceeds_72h" {
			t.Fatalf("expected 422 debug_capture_ttl_exceeds_72h, got %v", err)
		}
	}

	// Default (no active session) persists 0 bytes.
	stored, err := pipe.StoreDebugBlobIfAuthorized(ctx, org.ID, prj.ID, "vk_1", "req_no_sess", []byte(`{"messages":[{"content":"secret"}]}`))
	if err != nil || stored {
		t.Fatalf("expected stored=false without active debug session, got stored=%v err=%v", stored, err)
	}

	// Activate valid 24h session -> blob sealed under Project DEK, capped <= 256 KiB, credentials scrubbed.
	if _, err := pipe.CreateDebugCaptureSession("sess_ok", org.ID, prj.ID, "vk_1", 24); err != nil {
		t.Fatalf("CreateDebugCaptureSession 24h: %v", err)
	}
	// Duplicate active session ID must be rejected cleanly with 409.
	if _, err := pipe.CreateDebugCaptureSession("sess_ok", org.ID, prj.ID, "vk_1", 24); !errors.Is(err, otel.ErrDuplicateDebugCaptureSession) {
		t.Fatalf("expected ErrDuplicateDebugCaptureSession on active duplicate, got %v", err)
	}

	oversized := strings.Repeat("x", 300*1024)
	canarySk := "sk-tp-" + "canary-998877"
	rawPayload := fmt.Sprintf(`{"api_key":%q,"azure_api_key":"azure-nonprefixed-secret","messages":[{"role":"user","content":"debug context"}],"body":%q}`, canarySk, oversized)
	stored, err = pipe.StoreDebugBlobIfAuthorized(ctx, org.ID, prj.ID, "vk_1", "req_with_sess", []byte(rawPayload))
	if err != nil || !stored {
		t.Fatalf("StoreDebugBlobIfAuthorized: stored=%v err=%v", stored, err)
	}

	var nonce, ct []byte
	var expMs, crMs int64
	if err := st.RawDB().QueryRowContext(ctx, `
		SELECT nonce, encrypted_payload_aead, created_at_ms, expires_at_ms
		FROM debug_payload_blobs WHERE request_id = 'req_with_sess'`).Scan(&nonce, &ct, &crMs, &expMs); err != nil {
		t.Fatalf("query stored debug blob: %v", err)
	}
	if len(ct) > otel.MaxDebugBlobCiphertextBytes {
		t.Fatalf("ciphertext exceeded 256 KiB cap: %d bytes", len(ct))
	}
	if expMs-crMs != 24*int64(time.Hour/time.Millisecond) {
		t.Fatalf("unexpected expiry delta: %d", expMs-crMs)
	}

	pt, err := vs.UnsealProjectBlob(ctx, org.ID, prj.ID, vault.RecordKindDebugBlob, "req_with_sess", nonce, ct)
	if err != nil {
		t.Fatalf("UnsealProjectBlob: %v", err)
	}
	for _, forbidden := range []string{canarySk, "azure-nonprefixed-secret"} {
		if strings.Contains(string(pt), forbidden) {
			t.Fatalf("debug blob plaintext leaked secret %q even after Redactor scrubbing", forbidden)
		}
	}

	// Request IDs > 40 bytes truncate consistently before SealProjectBlob so DB row and AAD always match.
	longReqID := "trc_0123456789012345678901234567890123456789_extra"
	pipe.EnqueueDebugBlob(org.ID, prj.ID, "vk_1", longReqID, []byte(`{"messages":[{"content":"long id blob"}]}`))
	pipe.EnqueueRequestTrace(otel.RequestTraceRecord{
		RequestID: longReqID, OrgID: org.ID, ProjectID: prj.ID, EnvID: "env_1", EntryPoint: "unified_http", HTTPStatus: 200,
	})
	if ferr := pipe.ForceFlush(ctx); ferr != nil {
		t.Fatalf("ForceFlush: %v", ferr)
	}
	var longNonce, longCT []byte
	if err := st.RawDB().QueryRowContext(ctx, `
		SELECT nonce, encrypted_payload_aead FROM debug_payload_blobs WHERE request_id = ?`, longReqID[:40]).Scan(&longNonce, &longCT); err != nil {
		t.Fatalf("query >40-char truncated debug blob: %v", err)
	}
	longPT, err := vs.UnsealProjectBlob(ctx, org.ID, prj.ID, vault.RecordKindDebugBlob, longReqID[:40], longNonce, longCT)
	if err != nil || !strings.Contains(string(longPT), "long id blob") {
		t.Fatalf("expected UnsealProjectBlob parity for >40-char requestID, got pt=%q err=%v", string(longPT), err)
	}

	// Once expired, session ID is pruned and can be recreated; invalid OTLP URLs fail closed.
	fc.Advance(25 * time.Hour)
	if _, err := pipe.CreateDebugCaptureSession("sess_ok", org.ID, prj.ID, "vk_1", 1); err != nil {
		t.Fatalf("expected expired session ID to be pruned and reusable, got %v", err)
	}
	for _, badEndpoint := range []string{
		"ftp://collector.local/v1/traces",
		"file:///tmp/traces",
		"https://alice:hunter2@collector.local/v1/traces",
	} {
		if _, perr := otel.NewPipeline(otel.PipelineConfig{OTLPEndpoint: badEndpoint}); perr == nil {
			t.Fatalf("expected NewPipeline to reject unsafe OTLP endpoint %q", badEndpoint)
		}
	}

	// Shredding Project DEK renders debug_payload_blobs permanently unreadable.
	if err := vs.ShredProjectDEK(ctx, org.ID, prj.ID, vault.ShredRequest{RequestID: "shred_dbg_1", ExpectedGeneration: 1}); err != nil {
		t.Fatalf("ShredProjectDEK: %v", err)
	}
	if _, err := vs.UnsealProjectBlob(ctx, org.ID, prj.ID, vault.RecordKindDebugBlob, "req_with_sess", nonce, ct); err == nil {
		t.Fatalf("expected UnsealProjectBlob failure after Project DEK crypto-shredding")
	}
}

func TestRingBufferDropOldestAgainstDeadBlackholeCollector(t *testing.T) {
	t.Cleanup(func() {
		goleak.VerifyNone(t)
	})

	// Deliberately blackhole TCP connections (Accept and hold open without replying).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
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
	defer func() {
		_ = ln.Close()
		<-acceptDone
	}()

	const maxBuf = 64 * 1024
	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		OTLPEndpoint:       "http://" + ln.Addr().String() + "/v1/traces",
		OTLPAllowPrivateIP: true,
		OTLPAllowedCIDRs:   []string{"127.0.0.1/32"},
		OTLPControlHook:    netguard.Control,
		MaxRingBufferBytes: maxBuf,
		ExportTimeout:      150 * time.Millisecond,
		FlushInterval:      10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 600; i++ {
		sCtx, root, _ := pipe.StartRequestSpan(ctx, "", fmt.Sprintf("req_bh_%d", i), "unified_http")
		cCtx, child := pipe.StartStageSpan(sCtx, "Egress")
		_ = cCtx
		pipe.EndSpan(child, nil)
		pipe.EndSpan(root, nil)
	}
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("non-blocking ring buffer stalled under blackhole OTLP collector: %v", elapsed)
	}

	_, peakBytes, droppedSpans := pipe.Ring.BufferStats()
	if peakBytes > maxBuf {
		t.Fatalf("ring buffer exceeded cap: peak=%d max=%d", peakBytes, maxBuf)
	}
	if droppedSpans == 0 || pipe.Metrics.DroppedCount("traces") == 0 {
		t.Fatalf("expected non-zero dropped telemetry count: ringDropped=%d metricsDropped=%d",
			droppedSpans, pipe.Metrics.DroppedCount("traces"))
	}

	if err := pipe.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestAlertsYAMLCrossLinkedToAllRunbooks(t *testing.T) {
	alertsPath := filepath.Join("..", "..", "..", "deploy", "monitoring", "alerts.yaml")
	raw, err := os.ReadFile(alertsPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", alertsPath, err)
	}

	var doc struct {
		Groups []struct {
			Name  string `yaml:"name"`
			Rules []struct {
				Alert       string            `yaml:"alert"`
				Expr        string            `yaml:"expr"`
				Labels      map[string]string `yaml:"labels"`
				Annotations map[string]string `yaml:"annotations"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("yaml.Unmarshal alerts.yaml: %v", err)
	}

	expectedAlerts := map[string]bool{
		"ALT-GATEWAY-BURN":   false,
		"ALT-LATENCY-SLO":    false,
		"ALT-REVOCATION-LAG": false,
		"ALT-AUDIT-TAMPER":   false,
		"ALT-PLUGIN-TRAP":    false,
		"ALT-BUDGET-80":      false,
		"ALT-OAUTH-EXPIRY":   false,
		"ALT-UNMETERED-SPEND": false,
		"ALT-TELEMETRY-DROP": false,
	}
	seenRunbooks := make(map[string]bool)

	for _, g := range doc.Groups {
		for _, r := range g.Rules {
			if _, ok := expectedAlerts[r.Alert]; ok {
				expectedAlerts[r.Alert] = true
			}
			if strings.TrimSpace(r.Expr) == "" {
				t.Fatalf("alert %q has empty expr", r.Alert)
			}
			rb := r.Labels["runbook"]
			if !strings.HasPrefix(rb, "INC-") {
				t.Fatalf("alert %q missing INC-xx runbook label: %+v", r.Alert, r.Labels)
			}
			seenRunbooks[rb] = true
			if !strings.Contains(r.Annotations["runbook_ref"], "docs/operations/monitoring-incidents.md#") {
				t.Fatalf("alert %q missing runbook_ref annotation: %+v", r.Alert, r.Annotations)
			}
		}
	}

	for name, seen := range expectedAlerts {
		if !seen {
			t.Fatalf("missing canonical alert %q in deploy/monitoring/alerts.yaml", name)
		}
	}
	for i := 1; i <= 7; i++ {
		id := fmt.Sprintf("INC-%02d", i)
		if !seenRunbooks[id] {
			t.Fatalf("expected alert cross-link for runbook %s", id)
		}
	}
}

func TestPersistQueueDropOldestBoundsMemory(t *testing.T) {
	t.Cleanup(func() {
		goleak.VerifyNone(t)
	})

	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "otel_drop.db"),
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		DB:                   st.RawDB(),
		MaxPersistQueueBytes: 2048,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()

	// Enqueue 100 trace records (>75 KiB estimated bytes against 2 KiB cap) cleanly without blocking.
	for i := 0; i < 100; i++ {
		pipe.EnqueueRequestTrace(otel.RequestTraceRecord{
			RequestID:  fmt.Sprintf("trc_drop_%03d", i),
			OrgID:      "org_drop",
			ProjectID:  "prj_drop",
			EnvID:      "env_drop",
			EntryPoint: "unified_http",
			HTTPStatus: 200,
			WaterfallStages: []otel.WaterfallStage{
				{Stage: "auth", OffsetUs: 0, DurationUs: 1000},
				{Stage: "upstream", OffsetUs: 1000, DurationUs: 5000},
			},
		})
	}
	if err := pipe.ForceFlush(ctx); err != nil {
		t.Fatalf("ForceFlush: %v", err)
	}
	if dropped := pipe.Metrics.DroppedCount("traces"); dropped == 0 {
		t.Fatalf("expected non-zero DroppedCount(traces) under 2048-byte persist queue cap, got 0")
	}
	// Latest trace record should still be present thanks to Drop-Oldest eviction.
	var count int
	if err := st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM request_traces_meta WHERE request_id = 'trc_drop_099'`).Scan(&count); err != nil {
		t.Fatalf("query latest trace: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected newest trace trc_drop_099 retained by Drop-Oldest, got count=%d", count)
	}
}

func TestTrapReasonSnapshotAgeAndSessionRevoke(t *testing.T) {
	t.Cleanup(func() {
		goleak.VerifyNone(t)
	})

	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "otel_rev.db"),
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		DB:                 st.RawDB(),
		MetricsScrapeToken: "scrape_tok_123",
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()

	pipe.Metrics.RecordSandboxTrap("adp_1", "trap")
	ageCalls := 0
	pipe.Metrics.SetConfigSnapshotAgeProvider(func() (string, time.Duration, bool) {
		ageCalls++
		return "db_poll", 12500 * time.Millisecond, true
	})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer scrape_tok_123")
	rec := httptest.NewRecorder()
	pipe.Metrics.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if ageCalls != 1 {
		t.Fatalf("expected SetConfigSnapshotAgeProvider called once on /metrics scrape, got %d", ageCalls)
	}
	if !strings.Contains(body, `tanpopo_sandbox_traps_total{adapter_id="adp_1",trap_reason="trap"} 1`) {
		t.Fatalf("expected explicit trap_reason=\"trap\" metric in /metrics output:\n%s", body)
	}
	if !strings.Contains(body, `tanpopo_config_snapshot_age_seconds{sync_channel="db_poll"} 12.5`) {
		t.Fatalf("expected live tanpopo_config_snapshot_age_seconds in /metrics output:\n%s", body)
	}

	if _, err := pipe.CreateDebugCaptureSession("sess_rev_1", "org_1", "prj_1", "vk_1", 1); err != nil {
		t.Fatalf("CreateDebugCaptureSession: %v", err)
	}
	if !pipe.HasActiveDebugSession("org_1", "prj_1", "vk_1") {
		t.Fatalf("expected active debug capture session before revoke")
	}
	if !pipe.RevokeDebugCaptureSession("sess_rev_1") {
		t.Fatalf("expected RevokeDebugCaptureSession to return true")
	}
	if pipe.HasActiveDebugSession("org_1", "prj_1", "vk_1") {
		t.Fatalf("expected inactive debug capture session after revoke")
	}
	if _, err := pipe.CreateDebugCaptureSession("sess_rev_2", "org_1", "prj_1", "", 1); err != nil {
		t.Fatalf("CreateDebugCaptureSession 2: %v", err)
	}
	if removed := pipe.RevokeProjectDebugCaptureSessions("org_1", "prj_1"); removed != 1 {
		t.Fatalf("expected 1 revoked project debug session, got %d", removed)
	}
	if pipe.HasActiveDebugSession("org_1", "prj_1", "vk_1") {
		t.Fatalf("expected inactive debug capture session after project revoke")
	}
}

func TestBatchRequestTracePersistence(t *testing.T) {
	t.Cleanup(func() {
		goleak.VerifyNone(t)
	})

	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "otel_batch.db"),
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		DB:                   st.RawDB(),
		MaxPersistQueueBytes: 8 * 1024 * 1024,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()

	const total = 150
	for i := 0; i < total; i++ {
		org := "org_batch_a"
		if i%2 == 1 {
			org = "org_batch_b"
		}
		pipe.EnqueueRequestTrace(otel.RequestTraceRecord{
			RequestID:       fmt.Sprintf("trc_batch_%03d", i),
			OrgID:           org,
			ProjectID:       "prj_batch",
			EnvID:           "env_batch",
			EntryPoint:      "unified_http",
			HTTPStatus:      200,
			TotalDurationMs: int64(i + 1),
		})
	}
	if err := pipe.ForceFlush(ctx); err != nil {
		t.Fatalf("ForceFlush: %v", err)
	}
	var count int
	if err := st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM request_traces_meta WHERE request_id LIKE 'trc_batch_%'`).Scan(&count); err != nil {
		t.Fatalf("count batched traces: %v", err)
	}
	if count != total {
		t.Fatalf("expected %d persisted traces across batches, got %d", total, count)
	}
}

func TestDEF065_OTLPTracesMetricsLogsAndPrivacyScrub(t *testing.T) {
	t.Cleanup(func() {
		goleak.VerifyNone(t)
	})

	var (
		mu         sync.Mutex
		traceReqs  []*coltracepb.ExportTraceServiceRequest
		metricReqs []*colmetricspb.ExportMetricsServiceRequest
		logReqs    []*collogspb.ExportLogsServiceRequest
		rawPayloads [][]byte
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		rawPayloads = append(rawPayloads, body)
		switch r.URL.Path {
		case "/v1/traces":
			req := &coltracepb.ExportTraceServiceRequest{}
			if uerr := proto.Unmarshal(body, req); uerr == nil {
				traceReqs = append(traceReqs, req)
			}
		case "/v1/metrics":
			req := &colmetricspb.ExportMetricsServiceRequest{}
			if uerr := proto.Unmarshal(body, req); uerr == nil {
				metricReqs = append(metricReqs, req)
			}
		case "/v1/logs":
			req := &collogspb.ExportLogsServiceRequest{}
			if uerr := proto.Unmarshal(body, req); uerr == nil {
				logReqs = append(logReqs, req)
			}
		default:
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	var logOut bytes.Buffer
	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		ServiceName:           "tanpopo-test",
		ServiceVersion:        "1.0.0-test",
		OTLPEndpoint:          collector.URL,
		OTLPAllowPrivateIP:    true,
		OTLPAllowedCIDRs:      []string{"127.0.0.1/32"},
		CapturePayloads:       false,
		FlushInterval:         10 * time.Millisecond,
		MetricsExportInterval: 25 * time.Millisecond,
		LogOut:                &logOut,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	ctx := context.Background()
	_, span := pipe.StartStageSpan(ctx, "RouteAttempt",
		attribute.String("authorization", "Bearer sk-secret-def065-leak"),
		attribute.String("prompt", "secret prompt body def065"),
		attribute.String("route_slug", "chat-default"),
	)
	pipe.EndSpan(span, nil)

	pipe.Metrics.RecordHTTPRequest("data_plane", "org_1", "prj_1", "gpt-test", http.StatusOK, "")
	if lerr := pipe.Logger.Log(privacy.LogRecord{
		Level:      "INFO",
		Event:      "gateway_request",
		EntryPoint: "unified_http",
		RequestID:  "req_def065",
		Fields: map[string]any{
			"authorization": "Bearer sk-secret-def065-leak",
			"prompt":        "secret prompt body def065",
			"http_status":   http.StatusOK,
		},
	}); lerr != nil {
		t.Fatalf("Logger.Log: %v", lerr)
	}

	if err := pipe.ForceFlush(ctx); err != nil {
		t.Fatalf("ForceFlush: %v", err)
	}
	if err := pipe.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	mu.Lock()
	tracesCount := len(traceReqs)
	metricsCount := len(metricReqs)
	logsCount := len(logReqs)
	allPayloads := make([]byte, 0)
	for _, b := range rawPayloads {
		allPayloads = append(allPayloads, b...)
	}
	mu.Unlock()

	if tracesCount == 0 {
		t.Fatalf("expected OTLP /v1/traces export, got 0 batches")
	}
	if metricsCount == 0 {
		t.Fatalf("expected OTLP /v1/metrics export, got 0 batches")
	}
	if logsCount == 0 {
		t.Fatalf("expected OTLP /v1/logs export, got 0 batches")
	}
	combined := logOut.String() + "\n" + string(allPayloads)
	for _, forbidden := range []string{"sk-secret-def065-leak", "secret prompt body def065"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("privacy leak %q detected in OTLP/log output", forbidden)
		}
	}
}
