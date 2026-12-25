// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package otel_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// TP-IMP-0075 FEAT-047: recorded ingress spans fold into the canonical
// 12-stage waterfall (Egress lands in upstream_stream; extras preserved;
// TTFT column synthesizes the upstream_ttft slot).
func TestNormalizeWaterfallStagesCanonical12(t *testing.T) {
	t.Parallel()
	ttft := int64(42)
	out := otel.NormalizeWaterfallStages([]otel.WaterfallStage{
		{Stage: "ExtensionHook", OffsetUs: 10, DurationUs: 300, Status: "ok"},
		{Stage: "Egress", OffsetUs: 400, DurationUs: 5000, Status: "ok", Detail: "inspect"},
		{Stage: "auth_us", OffsetUs: 0, DurationUs: 120, Status: "error"},
	}, &ttft)
	if len(out) != 13 {
		t.Fatalf("expected 12 canonical + 1 extra stage, got %d: %+v", len(out), out)
	}
	names := otel.CanonicalStageNames()
	for i, name := range names {
		if out[i].Stage != name {
			t.Fatalf("stage %d: expected %q got %q", i, name, out[i].Stage)
		}
	}
	byName := make(map[string]otel.WaterfallStage, len(out))
	for _, st := range out {
		byName[st.Stage] = st
	}
	if got := byName[otel.StageUpstreamStream]; got.DurationUs != 5000 || got.Status != "ok" {
		t.Fatalf("upstream_stream misnormalized: %+v", got)
	}
	if got := byName[otel.StageAuth]; got.DurationUs != 120 || got.Status != "error" {
		t.Fatalf("auth misnormalized: %+v", got)
	}
	if got := byName[otel.StageUpstreamTTFT]; got.DurationUs != 42000 || got.Status != "ok" {
		t.Fatalf("upstream_ttft not synthesized from ttft_ms: %+v", got)
	}
	if got := byName[otel.StageCacheLookup]; got.DurationUs != 0 || got.Status != otel.StageSkipped {
		t.Fatalf("unrecorded stage must render skipped/zero: %+v", got)
	}
	if out[12].Stage != "ExtensionHook" {
		t.Fatalf("extra stage must be preserved after canonical block, got %q", out[12].Stage)
	}
	if _, ok := otel.CanonicalWaterfallStage("broker_dial_ms"); !ok {
		t.Fatalf("spec _ms spelling must canonicalize")
	}
	if _, ok := otel.CanonicalWaterfallStage("prompt"); ok {
		t.Fatalf("payload stage name must not canonicalize")
	}
}

// TP-IMP-0075 FEAT-047/053: a fully staged MCP record persists exactly the
// canonical stages (metadata only), scrubs secret-bearing stage detail
// (AC-047-02), and fans out one metadata frame to subscribers.
func TestPipelineCanonicalWaterfallPersistAndFanout(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "otel_0075.db")})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fanout := otel.NewLocalTraceFanout()
	pipe, err := otel.NewPipeline(otel.PipelineConfig{DB: st.RawDB(), TraceFanout: fanout})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()
	sub := fanout.Subscribe("org_0075")
	defer sub.Close()

	vendorKey := "sk-" + "liveVendorKey0123456789abcdef"
	email := "vendor-support@example.com"
	ttft := int64(7)
	stages := make([]otel.WaterfallStage, 0, 12)
	for i, name := range otel.CanonicalStageNames() {
		stages = append(stages, otel.WaterfallStage{
			Stage: name, OffsetUs: int64(i * 100), DurationUs: int64(100 + i), Status: "ok",
		})
	}
	stages[0].Detail = "rejected " + vendorKey + " contact " + email
	rec := otel.RequestTraceRecord{
		RequestID: "trc_0075ac04701", CreatedAtMs: 1700000000000, StartedAtMs: 1700000000000,
		OrgID: "org_0075", ProjectID: "prj_0075", EnvID: "env_0075",
		EntryPoint: "mcp_http", HTTPStatus: 200, TTFTMs: &ttft,
		TotalDurationMs: 99, WaterfallStages: stages,
	}
	if err := pipe.RecordRequestTrace(ctx, rec); err != nil {
		t.Fatalf("RecordRequestTrace: %v", err)
	}
	var stagesJSON string
	if err := st.RawDB().QueryRowContext(ctx,
		`SELECT waterfall_stages_json FROM request_traces_meta WHERE org_id='org_0075' AND request_id='trc_0075ac04701'`).Scan(&stagesJSON); err != nil {
		t.Fatalf("read persisted stages: %v", err)
	}
	for _, leak := range []string{vendorKey, email, "@example.com"} {
		if strings.Contains(stagesJSON, leak) {
			t.Fatalf("persisted stages leaked %q: %s", leak, stagesJSON)
		}
	}
	var persisted []otel.WaterfallStage
	if err := json.Unmarshal([]byte(stagesJSON), &persisted); err != nil {
		t.Fatalf("unmarshal persisted stages: %v", err)
	}
	if len(persisted) != 12 {
		t.Fatalf("expected canonical 12 stages persisted, got %d", len(persisted))
	}
	for i, name := range otel.CanonicalStageNames() {
		if persisted[i].Stage != name {
			t.Fatalf("persisted stage %d = %q, want %q", i, persisted[i].Stage, name)
		}
	}
	select {
	case ev := <-sub.Events:
		if ev.Frame == nil || ev.Frame.RequestID != "trc_0075ac04701" || ev.Frame.ProjectID != "prj_0075" {
			t.Fatalf("unexpected fanout frame: %+v", ev.Frame)
		}
		if len(ev.Frame.WaterfallStages) != 12 {
			t.Fatalf("fanout frame must carry canonical stages, got %d", len(ev.Frame.WaterfallStages))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected fanout frame after RecordRequestTrace")
	}
}

// TP-IMP-0075 FEAT-053: local fanout is org-scoped and coalesces drops
// instead of blocking the publisher.
func TestLocalTraceFanoutOrgScopeAndCoalescedDrops(t *testing.T) {
	t.Parallel()
	fanout := otel.NewLocalTraceFanout()
	sub := fanout.Subscribe("org_a")
	defer sub.Close()
	fanout.PublishTrace(context.Background(), otel.TraceFrame{OrgID: "org_b", RequestID: "other"})
	fanout.PublishTrace(context.Background(), otel.TraceFrame{OrgID: "org_a", RequestID: "mine"})
	select {
	case ev := <-sub.Events:
		if ev.Frame.RequestID != "mine" {
			t.Fatalf("org-scoped delivery expected mine, got %q", ev.Frame.RequestID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected org_a frame")
	}
	for i := 0; i < 200; i++ {
		fanout.PublishTrace(context.Background(), otel.TraceFrame{OrgID: "org_a", RequestID: fmt.Sprintf("flood_%d", i)})
	}
	if dropped := sub.Dropped(); dropped == 0 {
		t.Fatalf("expected coalesced drops under flood, got 0")
	}
}

type fakeRelay struct {
	mu           sync.Mutex
	handlers     map[string][]func(string)
	dropCh       chan struct{}
	publishDelay time.Duration
}

func (r *fakeRelay) Publish(ctx context.Context, channel, payload string) error {
	if r.publishDelay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.publishDelay):
		}
	}
	r.mu.Lock()
	handlers := append([]func(string){}, r.handlers[channel]...)
	r.mu.Unlock()
	for _, h := range handlers {
		h(payload)
	}
	return nil
}

func (r *fakeRelay) Subscribe(ctx context.Context, channel string, handler func(string)) error {
	r.mu.Lock()
	r.handlers[channel] = append(r.handlers[channel], handler)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		list := r.handlers[channel]
		for i, h := range list {
			if fmt.Sprintf("%p", h) == fmt.Sprintf("%p", handler) {
				r.handlers[channel] = append(list[:i], list[i+1:]...)
				break
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.dropCh:
		return errors.New("relay dropped")
	}
}

// TP-IMP-0075 FEAT-053: Valkey relay delivers cross-node frames exactly
// once (own echo suppressed).
func TestValkeyTraceFanoutRelayExactlyOnce(t *testing.T) {
	t.Parallel()
	relay := &fakeRelay{handlers: make(map[string][]func(string))}
	nodeA := otel.NewValkeyTraceFanout(relay)
	defer nodeA.Close()
	nodeB := otel.NewValkeyTraceFanout(relay)
	defer nodeB.Close()
	subA := nodeA.Subscribe("org_x")
	defer subA.Close()
	subB := nodeB.Subscribe("org_x")
	defer subB.Close()
	// Relay subscription registers asynchronously (Pub/Sub semantics):
	// wait until both nodes' loops are attached before publishing.
	channel, _ := otel.TraceFanoutChannel("org_x")
	deadline := time.Now().Add(2 * time.Second)
	for {
		relay.mu.Lock()
		n := len(relay.handlers[channel])
		relay.mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay loops did not attach, handlers=%d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	nodeA.PublishTrace(context.Background(), otel.TraceFrame{OrgID: "org_x", RequestID: "cross1"})
	for name, sub := range map[string]*otel.TraceSubscription{"A": subA, "B": subB} {
		select {
		case ev := <-sub.Events:
			if ev.Frame.RequestID != "cross1" {
				t.Fatalf("node %s got wrong frame %q", name, ev.Frame.RequestID)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("node %s missing relayed frame", name)
		}
		select {
		case ev := <-sub.Events:
			t.Fatalf("node %s got duplicate frame %q", name, ev.Frame.RequestID)
		default:
		}
	}
}

func scrape(t *testing.T, reg *otel.MetricsRegistry, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	reg.ServeHTTP(rec, req)
	return rec
}

// TP-IMP-0075 FEAT-049: 401 metrics_unauthorized for bad/absent bearer
// (incl. vk_tp_* probes), 403 metrics_token_unconfigured when unset,
// token-file hot rotation without restart (AC-049-01/02).
func TestMetricsAuthCodesAndTokenHotReload(t *testing.T) {
	t.Parallel()
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{ScrapeBearerToken: "tok-alpha"})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}
	if rec := scrape(t, reg, "tok-wrong"); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "metrics_unauthorized") {
		t.Fatalf("bad token must be 401 metrics_unauthorized, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := scrape(t, reg, "vk_tp_someVirtualKey123"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("vk_tp_* probe must be rejected 401, got %d", rec.Code)
	}
	if rec := scrape(t, reg, "tok-alpha"); rec.Code != http.StatusOK {
		t.Fatalf("good token must be 200, got %d", rec.Code)
	}
	path := filepath.Join(t.TempDir(), "scrape-token")
	if err := os.WriteFile(path, []byte("tok-from-file-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reloader := otel.NewScrapeTokenFileReloader(reg, path)
	if err := reloader.LoadInitial(); err != nil {
		t.Fatalf("LoadInitial: %v", err)
	}
	if rec := scrape(t, reg, "tok-from-file-1"); rec.Code != http.StatusOK {
		t.Fatalf("file token must authenticate, got %d", rec.Code)
	}
	if err := os.WriteFile(path, []byte("tok-from-file-2-longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := reloader.ReloadIfChanged()
	if err != nil || !changed {
		t.Fatalf("expected rotation changed=true err=nil, got %v %v", changed, err)
	}
	if rec := scrape(t, reg, "tok-from-file-1"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("rotated-out token must be 401, got %d", rec.Code)
	}
	if rec := scrape(t, reg, "tok-from-file-2-longer"); rec.Code != http.StatusOK {
		t.Fatalf("rotated-in token must be 200, got %d", rec.Code)
	}
	reg.SetScrapeBearerToken("")
	if rec := scrape(t, reg, "tok-from-file-2-longer"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "metrics_token_unconfigured") {
		t.Fatalf("cleared token must fail closed 403 metrics_token_unconfigured, got %d %s", rec.Code, rec.Body.String())
	}
}

// TP-IMP-0075 FEAT-049 BR-049-02: label values past the per-label cap
// bucket into _other instead of minting unbounded series.
func TestMetricsLabelOverflowBucketsOther(t *testing.T) {
	t.Parallel()
	cap2 := 2
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{
		AllowUnauthenticatedScrape: true,
		MaxLabelValuesPerLabel:     &cap2,
	})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}
	reg.RecordHTTPRequest("unified_http", "orgalpha", "prj1", "gpt-a", 200, "")
	reg.RecordHTTPRequest("unified_http", "orgbravo", "prj1", "gpt-a", 200, "")
	reg.RecordHTTPRequest("unified_http", "orgcharlie", "prj1", "gpt-a", 200, "")
	body := scrape(t, reg, "").Body.String()
	if !strings.Contains(body, `org_id="orgalpha"`) {
		t.Fatalf("expected orgalpha series retained:\n%s", body)
	}
	if strings.Contains(body, `org_id="orgcharlie"`) {
		t.Fatalf("orgcharlie must bucket into _other:\n%s", body)
	}
	if !strings.Contains(body, `org_id="_other"`) {
		t.Fatalf("expected _other overflow series:\n%s", body)
	}
}

// TP-IMP-0075 FEAT-049 AC-049-03: SSRF blocks increment
// tanpopo_egress_ssrf_blocked_total{stage,surface,reason} with zero
// URL/IP labels.
func TestEgressSSRFBlockedMetricBoundedLabels(t *testing.T) {
	t.Parallel()
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{AllowUnauthenticatedScrape: true})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}
	reg.RecordEgressSSRFBlocked("dial_control")
	reg.RecordEgressSSRFBlocked("unknown_stage")
	body := scrape(t, reg, "").Body.String()
	if !strings.Contains(body, otel.MetricEgressSSRFBlockedTotal) {
		t.Fatalf("expected %s series:\n%s", otel.MetricEgressSSRFBlockedTotal, body)
	}
	if !strings.Contains(body, `stage="dial_control"`) {
		t.Fatalf("expected bounded stage label:\n%s", body)
	}
	for _, banned := range []string{"169.254", "url=", "ip=", "host="} {
		if strings.Contains(body, banned) {
			t.Fatalf("blocked metric leaked high-cardinality label %q:\n%s", banned, body)
		}
	}
}

// SA Low (FEAT-049): deleting a previously loaded token file fails
// closed (token cleared -> 403), never keeps the stale token valid.
func TestScrapeTokenFileDeleteClearsToken(t *testing.T) {
	t.Parallel()
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{ScrapeBearerToken: "tok-alpha"})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}
	path := filepath.Join(t.TempDir(), "scrape-token-del")
	if err := os.WriteFile(path, []byte("tok-from-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	reloader := otel.NewScrapeTokenFileReloader(reg, path)
	if err := reloader.LoadInitial(); err != nil {
		t.Fatalf("LoadInitial: %v", err)
	}
	if rec := scrape(t, reg, "tok-from-file"); rec.Code != http.StatusOK {
		t.Fatalf("file token must authenticate before delete, got %d", rec.Code)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := reloader.ReloadIfChanged(); err == nil {
		t.Fatalf("expected error after token file deletion")
	}
	if rec := scrape(t, reg, "tok-from-file"); rec.Code != http.StatusForbidden {
		t.Fatalf("stale token must fail closed 403 after file deletion, got %d", rec.Code)
	}
}

// CR Required: relay loss emits a Degraded event to subscribers (the
// SSE layer surfaces degraded_local_node_only) instead of silently
// continuing local-only.
func TestValkeyFanoutRelayLossEmitsDegraded(t *testing.T) {
	t.Parallel()
	relay := &fakeRelay{handlers: make(map[string][]func(string)), dropCh: make(chan struct{})}
	fanout := otel.NewValkeyTraceFanout(relay)
	defer fanout.Close()
	sub := fanout.Subscribe("org_loss")
	defer sub.Close()

	// Wait until the relay loop attached, then kill the relay.
	channel, _ := otel.TraceFanoutChannel("org_loss")
	deadline := time.Now().Add(2 * time.Second)
	for {
		relay.mu.Lock()
		n := len(relay.handlers[channel])
		relay.mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay loop did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(relay.dropCh)
	select {
	case ev := <-sub.Events:
		if !ev.Degraded {
			t.Fatalf("expected Degraded event after relay loss, got %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("expected Degraded event after relay loss")
	}
}

// CR Required: relay publishing is bounded-async; a slow relay never
// stalls PublishTrace (the recording hot path), and overflow drops are
// counted.
func TestValkeyFanoutSlowPublishNonBlockingAndDrops(t *testing.T) {
	t.Parallel()
	relay := &fakeRelay{handlers: make(map[string][]func(string)), publishDelay: 300 * time.Millisecond}
	fanout := otel.NewValkeyTraceFanout(relay)
	defer fanout.Close()

	start := time.Now()
	fanout.PublishTrace(context.Background(), otel.TraceFrame{OrgID: "org_slow", RequestID: "first"})
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("PublishTrace blocked on slow relay: %v", elapsed)
	}
	for i := 0; i < 300; i++ {
		fanout.PublishTrace(context.Background(), otel.TraceFrame{OrgID: "org_slow", RequestID: fmt.Sprintf("flood_%d", i)})
	}
	if dropped := fanout.DroppedPublishes(); dropped == 0 {
		t.Fatalf("expected counted drops when the publish queue overflows behind a slow relay")
	}
}
