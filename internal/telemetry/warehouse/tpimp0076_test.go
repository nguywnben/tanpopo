// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package warehouse_test

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/telemetry/warehouse"
)

type captureSink struct {
	mu      sync.Mutex
	records []warehouse.Record
}

func (s *captureSink) Send(_ context.Context, batch []warehouse.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, batch...)
	return nil
}

func (s *captureSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

type failSink struct{ err error }

func (s failSink) Send(context.Context, []warehouse.Record) error { return s.err }

// AC-052-01: 10,000 healthy + 50 errors at 100 bps with archive sink →
// warehouse receives 10,050; OLTP keeps 50 errors + ~1% healthy (exact
// deterministic count recomputed independently).
func TestTP0076SamplingCountsAC05201(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	cfg := warehouse.SamplingConfig{HealthySampleRateBps: 100, ArchiveSinkConfigured: true}
	var expectedOLTP200 int
	for i := 0; i < 10000; i++ {
		h := fnv.New64a()
		_, _ = h.Write([]byte(fmt.Sprintf("req_ok_%d", i)))
		if int(h.Sum64()%10000) < 100 {
			expectedOLTP200++
		}
	}
	oltpKept200, oltpKeptErr := 0, 0
	for i := 0; i < 10000; i++ {
		r := warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: fmt.Sprintf("req_ok_%d", i), HTTPStatus: 200}
		if warehouse.KeepForOLTP(r, cfg) {
			oltpKept200++
		}
		if !warehouse.KeepForOffload(r, cfg) {
			t.Fatalf("archive-configured offload dropped healthy %s", r.RequestID)
		}
	}
	for i := 0; i < 50; i++ {
		r := warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: fmt.Sprintf("req_err_%d", i), HTTPStatus: 502, ErrorCode: "upstream_error"}
		if warehouse.KeepForOLTP(r, cfg) {
			oltpKeptErr++
		}
	}
	if oltpKeptErr != 50 {
		t.Fatalf("OLTP kept errors=%d want 50", oltpKeptErr)
	}
	if oltpKept200 != expectedOLTP200 {
		t.Fatalf("OLTP kept healthy=%d want deterministic %d (~1%% of 10000)", oltpKept200, expectedOLTP200)
	}
	// FinOps ledgers always kept even at 0 bps.
	fin := warehouse.Record{Kind: warehouse.RecordKindFinOps, RequestID: "led_1", HTTPStatus: 200}
	zero := warehouse.SamplingConfig{HealthySampleRateBps: 0}
	if !warehouse.KeepForOLTP(fin, zero) || !warehouse.KeepForOffload(fin, zero) {
		t.Fatal("finops ledger record must never be sampled out")
	}
	// Blocked records always kept.
	blocked := warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: "blk_1", HTTPStatus: 403, Blocked: true}
	if !warehouse.KeepForOLTP(blocked, zero) {
		t.Fatal("blocked record must never be sampled out")
	}

	// Dispatcher with archive sink receives 10,050 (smaller queue churn:
	// feed all, drain on stop).
	sink := &captureSink{}
	d, err := warehouse.NewDispatcher(warehouse.DispatcherConfig{
		Sink: sink, QueueCap: 20000, BatchSize: 1000, FlushEvery: time.Hour, Sample: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	for i := 0; i < 10000; i++ {
		d.Enqueue(warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: fmt.Sprintf("req_ok_%d", i), HTTPStatus: 200, CreatedAtMs: 1})
	}
	for i := 0; i < 50; i++ {
		d.Enqueue(warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: fmt.Sprintf("req_err_%d", i), HTTPStatus: 502, CreatedAtMs: 1})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := sink.count(); got != 10050 {
		t.Fatalf("warehouse received %d want 10050", got)
	}
	if st := d.Stats(); st.Sent != 10050 || st.Dropped != 0 {
		t.Fatalf("stats=%+v", st)
	}
}

// AC-052-03: EU high-risk sampled config without archive sink is rejected.
func TestTP0076HighRiskSamplingGate(t *testing.T) {
	t.Parallel()
	err := warehouse.ValidateSamplingConfig(warehouse.SamplingConfig{
		HealthySampleRateBps: 500, EUAIACTHighRiskMode: true, ArchiveSinkConfigured: false,
	})
	if !errors.Is(err, warehouse.ErrHighRiskUnsampledSink) {
		t.Fatalf("err=%v want high_risk_logging_requires_unsampled_sink", err)
	}
	if err := warehouse.ValidateSamplingConfig(warehouse.SamplingConfig{
		HealthySampleRateBps: 500, EUAIACTHighRiskMode: true, ArchiveSinkConfigured: true,
	}); err != nil {
		t.Fatalf("with archive sink: %v", err)
	}
	if err := warehouse.ValidateSamplingConfig(warehouse.SamplingConfig{HealthySampleRateBps: 10001}); !errors.Is(err, warehouse.ErrInvalidSampleRate) {
		t.Fatalf("bps>10000 err=%v", err)
	}
	if err := warehouse.ValidateSamplingConfig(warehouse.SamplingConfig{HealthySampleRateBps: -1}); !errors.Is(err, warehouse.ErrInvalidSampleRate) {
		t.Fatalf("bps<0 err=%v", err)
	}
	if _, err := warehouse.NewDispatcher(warehouse.DispatcherConfig{
		Sink: failSink{}, Sample: warehouse.SamplingConfig{HealthySampleRateBps: 500, EUAIACTHighRiskMode: true},
	}); !errors.Is(err, warehouse.ErrHighRiskUnsampledSink) {
		t.Fatalf("dispatcher must reject high-risk sampled config: %v", err)
	}
}

// AC-052-02: saturated/failing sink → producers never block, drops counted.
func TestTP0076SinkSaturationNonBlocking(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	d, err := warehouse.NewDispatcher(warehouse.DispatcherConfig{
		Sink:     failSink{err: errors.New("503 sink saturated")},
		QueueCap: 10, BatchSize: 5, FlushEvery: 5 * time.Millisecond,
		Sample: warehouse.SamplingConfig{HealthySampleRateBps: 10000, ArchiveSinkConfigured: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	start := time.Now()
	accepted := 0
	for i := 0; i < 5000; i++ {
		if d.Enqueue(warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: fmt.Sprintf("r%d", i), HTTPStatus: 200, CreatedAtMs: 1}) {
			accepted++
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Enqueue blocked on saturated sink: %v", elapsed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st := d.Stats()
	if st.FailedBatches == 0 {
		t.Fatalf("expected failed batches, stats=%+v", st)
	}
	if st.Dropped == 0 {
		t.Fatalf("expected drops under saturation, stats=%+v", st)
	}
	if st.Sent != 0 {
		t.Fatalf("failing sink must record 0 sent, got %d", st.Sent)
	}
}

// Sink wire formats + SSRF guard at construction.
func TestTP0076SinkWireFormatsAndGuard(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()

	var chBodies []string
	ch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		chBodies = append(chBodies, string(b))
		w.WriteHeader(http.StatusOK)
	}))
	defer ch.Close()
	chSink, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkClickHouse, Endpoint: ch.URL, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	recs := []warehouse.Record{
		{Kind: warehouse.RecordKindTrace, RequestID: "req_1", OrgID: "org_1", HTTPStatus: 200, CreatedAtMs: 5},
		{Kind: warehouse.RecordKindTrace, RequestID: "req_2", OrgID: "org_1", HTTPStatus: 502, CreatedAtMs: 6},
	}
	if err := chSink.Send(ctx, recs); err != nil {
		t.Fatal(err)
	}
	if len(chBodies) != 1 || strings.Count(chBodies[0], "\n") != 2 || !strings.Contains(chBodies[0], `"request_id":"req_1"`) {
		t.Fatalf("clickhouse body=%q", chBodies)
	}

	var splunkAuth string
	var splunkBody string
	sp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		splunkBody = string(b)
		splunkAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer sp.Close()
	spSink, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkSplunkHEC, Endpoint: sp.URL, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"},
		SplunkToken: "hec-secret-token", HTTPClient: sp.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := spSink.Send(ctx, recs); err != nil {
		t.Fatal(err)
	}
	if splunkAuth != "Splunk hec-secret-token" {
		t.Fatalf("splunk auth=%q", splunkAuth)
	}
	if strings.Contains(splunkBody, "hec-secret-token") {
		t.Fatal("credential leaked into splunk payload body")
	}

	var s3Auth, s3Path string
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3Auth = r.Header.Get("Authorization")
		s3Path = r.URL.Path
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer s3.Close()
	s3Sink, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkS3Iceberg, Endpoint: s3.URL, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, HTTPClient: s3.Client(),
		S3AccessKey: "AKIAEXAMPLE", S3SecretKey: "secret", S3Region: "eu-central-1", S3KeyPrefix: "warehouse/traces",
		NowMs: func() int64 { return 1700000000000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s3Sink.Send(ctx, recs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s3Auth, "AWS4-HMAC-SHA256") || !strings.Contains(s3Auth, "eu-central-1/s3/aws4_request") {
		t.Fatalf("s3 auth=%q", s3Auth)
	}
	if !strings.HasPrefix(s3Path, "/warehouse/traces/part-") {
		t.Fatalf("s3 path=%q", s3Path)
	}

	// Guard: IMDS and out-of-CIDR endpoints fail closed at construction.
	if _, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkClickHouse, Endpoint: "http://169.254.169.254:8123", AllowPrivateIP: true, AllowedCIDRs: []string{"169.254.0.0/16"},
	}); err == nil {
		t.Fatal("IMDS sink endpoint must be rejected")
	}
	if _, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkClickHouse, Endpoint: "https://10.99.0.5:8123", AllowPrivateIP: true, AllowedCIDRs: []string{"10.42.0.0/16"},
	}); err == nil {
		t.Fatal("out-of-CIDR sink endpoint must be rejected")
	}
}

// Poller integration: traces_meta rows offload metadata-only, cursor
// advances exactly-once.
func TestTP0076PollerOffloadsTracesMeta(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "wh0076.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "wh-org", DisplayName: "WH Org"})
	if err != nil {
		t.Fatal(err)
	}
	prj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "wh-prj", DisplayName: "WH Prj"})
	if err != nil {
		t.Fatal(err)
	}
	db := st.RawDB()
	for i := 0; i < 3; i++ {
		ts := int64(1700000000000 + i*1000)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, subject_pseudonym, entry_point, http_status, canonical_error_code, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
			VALUES (?, ?, ?, ?, ?, 'env_1', 'psu_subj', 'unified_http', 200, NULL, 120, 45, '[]')`,
			fmt.Sprintf("req_wh_%d", i), ts, ts, org.ID, prj.ID); err != nil {
			t.Fatalf("seed trace %d: %v", i, err)
		}
	}
	sink := &captureSink{}
	d, err := warehouse.NewDispatcher(warehouse.DispatcherConfig{
		Sink: sink, BatchSize: 2, FlushEvery: time.Hour,
		Sample: warehouse.SamplingConfig{HealthySampleRateBps: 10000, ArchiveSinkConfigured: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	poller, err := warehouse.NewPoller(warehouse.PollerConfig{DB: db, Dispatcher: d, BatchSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx)
	n, err := poller.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if n != 3 {
		t.Fatalf("polled %d want 3", n)
	}
	n2, err := poller.PollOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 0 {
		t.Fatalf("second poll read %d want 0 (cursor advanced)", n2)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if got := sink.count(); got != 3 {
		t.Fatalf("sink received %d want 3", got)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	for _, r := range sink.records {
		if r.SubjectPseudonym != "psu_subj" || r.OrgID != org.ID {
			t.Fatalf("offloaded record = %+v", r)
		}
	}
}

// SA M3/L3/M4: construction-time credential rules, hostname CIDR
// validation via std resolver, and live sampling reconfiguration.
func TestTP0076SinkCredentialRulesAndSamplingSwap(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	ctx := context.Background()
	// Credentialed sink over plain HTTP fails closed (production path).
	if _, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkSplunkHEC, Endpoint: "http://127.0.0.1:8088/services/collector", AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, SplunkToken: "tok",
	}); err == nil {
		t.Fatal("credentialed http splunk sink must be rejected")
	}
	// s3-iceberg without SigV4 keys fails closed.
	if _, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkS3Iceberg, Endpoint: "https://s3.example.com/bucket", AllowedCIDRs: nil,
	}); err == nil {
		t.Fatal("keyless s3-iceberg sink must be rejected")
	}
	// Hostname sink whose resolved IP is outside the CIDR list fails at
	// construction via the std resolver (localhost -> loopback).
	if _, err := warehouse.NewHTTPSink(ctx, warehouse.SinkConfig{
		Kind: warehouse.SinkClickHouse, Endpoint: "http://localhost:8123", AllowPrivateIP: true,
		AllowedCIDRs: []string{"10.42.0.0/16"},
	}); err == nil {
		t.Fatal("hostname sink resolving outside CIDRs must be rejected")
	}

	// SetSamplingConfig swaps live policy; invalid swap keeps old policy.
	sink := &captureSink{}
	d, err := warehouse.NewDispatcher(warehouse.DispatcherConfig{
		Sink: sink, BatchSize: 10, FlushEvery: time.Hour,
		Sample: warehouse.SamplingConfig{HealthySampleRateBps: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx)
	rec := warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: "req_swap_1", HTTPStatus: 200, CreatedAtMs: 1}
	d.Enqueue(rec) // sampled out at 0 bps (no archive sink)
	if err := d.SetSamplingConfig(warehouse.SamplingConfig{HealthySampleRateBps: 10001}); !errors.Is(err, warehouse.ErrInvalidSampleRate) {
		t.Fatalf("invalid swap err=%v", err)
	}
	if err := d.SetSamplingConfig(warehouse.SamplingConfig{HealthySampleRateBps: 10000, ArchiveSinkConfigured: true}); err != nil {
		t.Fatal(err)
	}
	d.Enqueue(rec) // now kept
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if got := sink.count(); got != 1 {
		t.Fatalf("sink received %d want 1 (only post-swap record kept)", got)
	}
}

// CR Required: nil-dispatcher Enqueue must not panic.
func TestTP0076NilDispatcherEnqueue(t *testing.T) {
	var d *warehouse.Dispatcher
	if d.Enqueue(warehouse.Record{Kind: warehouse.RecordKindTrace, RequestID: "r1", HTTPStatus: 200}) {
		t.Fatal("nil dispatcher Enqueue must return false")
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatalf("nil dispatcher Stop err=%v", err)
	}
}

// CR Optional: Stop is idempotent (no double-close panic).
func TestTP0076DispatcherDoubleStop(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	d, err := warehouse.NewDispatcher(warehouse.DispatcherConfig{
		Sink: &captureSink{}, BatchSize: 4, FlushEvery: time.Hour,
		Sample: warehouse.SamplingConfig{HealthySampleRateBps: 10000, ArchiveSinkConfigured: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}
