// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package warehouse implements TP-IMP-0076 FEAT-052: asynchronous
// analytical warehouse offload of metadata-only telemetry records.
// The dispatcher is non-blocking (bounded queue, drop counter) so sink
// saturation can never stall inference. Sampling keeps 100% of error and
// blocked traces and 100% of FinOps ledger records unsampled; only
// healthy 200 OK traces are subject to healthy_sample_rate_bps.
package warehouse

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"sync/atomic"
	"time"
)

// Canonical sampling errors (422 surface in the admin API).
var (
	ErrInvalidSampleRate      = errors.New("invalid_sample_rate_bps")
	ErrHighRiskUnsampledSink  = errors.New("high_risk_logging_requires_unsampled_sink")
	ErrInvalidWarehouseConfig = errors.New("invalid_warehouse_config")
)

// Record kinds.
const (
	RecordKindTrace  = "trace"
	RecordKindFinOps = "finops_ledger"
)

// Record is a metadata-only telemetry record. It carries no prompt,
// completion, or tool-argument bytes by construction: the poller selects
// only metadata columns from request_traces_meta.
type Record struct {
	Kind             string `json:"kind"`
	RequestID        string `json:"request_id"`
	OrgID            string `json:"org_id"`
	ProjectID        string `json:"project_id"`
	SubjectPseudonym string `json:"subject_pseudonym,omitempty"`
	RouteSlug        string `json:"route_slug,omitempty"`
	HTTPStatus       int    `json:"http_status"`
	ErrorCode        string `json:"error_code,omitempty"`
	Blocked          bool   `json:"blocked,omitempty"`
	CreatedAtMs      int64  `json:"created_at_ms"`
}

// SamplingConfig is the healthy-trace sampling policy.
type SamplingConfig struct {
	HealthySampleRateBps  int  `json:"healthy_sample_rate_bps"`
	ArchiveSinkConfigured bool `json:"archive_sink_configured"`
	EUAIACTHighRiskMode   bool `json:"eu_ai_act_high_risk_mode"`
}

// ValidateSamplingConfig enforces bps range and the EU AI Act high-risk
// rule: under high-risk mode a sampled healthy rate is only allowed when
// an unsampled archive sink is configured (100% offload path).
func ValidateSamplingConfig(cfg SamplingConfig) error {
	if cfg.HealthySampleRateBps < 0 || cfg.HealthySampleRateBps > 10000 {
		return fmt.Errorf("%w: %d outside 0..10000", ErrInvalidSampleRate, cfg.HealthySampleRateBps)
	}
	if cfg.EUAIACTHighRiskMode && cfg.HealthySampleRateBps < 10000 && !cfg.ArchiveSinkConfigured {
		return fmt.Errorf("%w: high-risk mode with %d bps requires an unsampled archive sink", ErrHighRiskUnsampledSink, cfg.HealthySampleRateBps)
	}
	return nil
}

// isUnsampleable reports records that are always kept/offloaded.
func (r Record) isUnsampleable() bool {
	if r.Kind == RecordKindFinOps {
		return true
	}
	if r.Blocked || r.ErrorCode != "" || r.HTTPStatus >= 400 {
		return true
	}
	return false
}

// deterministicSample keeps a healthy record when fnv64(request_id) mod
// 10000 < bps. Deterministic per request ID (stable across restarts).
func deterministicSample(requestID string, bps int) bool {
	if bps >= 10000 {
		return true
	}
	if bps <= 0 {
		return false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(requestID))
	return int(h.Sum64()%10000) < bps
}

// KeepForOLTP is the OLTP (PostgreSQL/SQLite) retention sampling
// predicate: 100% of error/blocked traces and FinOps ledgers are kept;
// healthy 200 OK traces are kept at healthy_sample_rate_bps.
func KeepForOLTP(r Record, cfg SamplingConfig) bool {
	if r.isUnsampleable() {
		return true
	}
	return deterministicSample(r.RequestID, cfg.HealthySampleRateBps)
}

// KeepForOffload is the warehouse offload predicate: with an archive sink
// configured, 100% of metadata offloads; otherwise only sampled healthy
// records offload (errors/finops always do).
func KeepForOffload(r Record, cfg SamplingConfig) bool {
	if r.isUnsampleable() {
		return true
	}
	if cfg.ArchiveSinkConfigured {
		return true
	}
	return deterministicSample(r.RequestID, cfg.HealthySampleRateBps)
}

// Sink receives record batches asynchronously. Implementations must not
// retain credentials in records and must fail soft (return error) so the
// dispatcher drops rather than blocks.
type Sink interface {
	Send(ctx context.Context, batch []Record) error
}

// DispatcherConfig bounds the async offload queue.
type DispatcherConfig struct {
	Sink       Sink
	QueueCap   int           // records buffered; default 10000
	BatchSize  int           // flush batch; default 200
	FlushEvery time.Duration // default 1s
	Sample     SamplingConfig
	OnError    func(error)
}

// Stats is a point-in-time dispatcher snapshot.
type Stats struct {
	Enqueued      int64  `json:"enqueued"`
	Dropped       int64  `json:"dropped"`
	Sent          int64  `json:"sent"`
	FailedBatches int64  `json:"failed_batches"`
	LastError     string `json:"last_error,omitempty"`
}

// Dispatcher is a bounded non-blocking async offload queue.
type Dispatcher struct {
	cfg      DispatcherConfig
	queue    chan Record
	stopCh   chan struct{}
	doneCh   chan struct{}
	started  atomic.Bool
	stopOnce sync.Once

	enqueued atomic.Int64
	dropped  atomic.Int64
	sent     atomic.Int64
	failed   atomic.Int64

	mu        sync.Mutex
	lastError string

	// samplePtr holds the live sampling config (SA M4): serve wires the
	// admin settings apply hook to SetSamplingConfig so persisted admin
	// settings take runtime effect without a restart.
	samplePtr atomic.Pointer[SamplingConfig]
}

// NewDispatcher validates and constructs a Dispatcher.
func NewDispatcher(cfg DispatcherConfig) (*Dispatcher, error) {
	if cfg.Sink == nil {
		return nil, fmt.Errorf("%w: non-nil Sink required", ErrInvalidWarehouseConfig)
	}
	if err := ValidateSamplingConfig(cfg.Sample); err != nil {
		return nil, err
	}
	if cfg.QueueCap <= 0 {
		cfg.QueueCap = 10000
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 200
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = time.Second
	}
	d := &Dispatcher{
		cfg: cfg, queue: make(chan Record, cfg.QueueCap),
		stopCh: make(chan struct{}), doneCh: make(chan struct{}),
	}
	sample := cfg.Sample
	d.samplePtr.Store(&sample)
	return d, nil
}

func (d *Dispatcher) samplingConfig() SamplingConfig {
	if d == nil {
		return SamplingConfig{}
	}
	if p := d.samplePtr.Load(); p != nil {
		return *p
	}
	return d.cfg.Sample
}

// SetSamplingConfig atomically replaces the live sampling policy after
// validation (SA M4 admin-settings wiring). Invalid configs are rejected
// and the previous policy stays in force.
func (d *Dispatcher) SetSamplingConfig(cfg SamplingConfig) error {
	if d == nil {
		return fmt.Errorf("%w: nil dispatcher", ErrInvalidWarehouseConfig)
	}
	if err := ValidateSamplingConfig(cfg); err != nil {
		return err
	}
	c := cfg
	d.samplePtr.Store(&c)
	return nil
}

// Enqueue offers a record without blocking. It returns false (and counts
// a drop) when the queue is full or the dispatcher is stopped — sink
// saturation never propagates back-pressure to the caller.
func (d *Dispatcher) Enqueue(r Record) bool {
	if d == nil {
		return false
	}
	if !d.started.Load() {
		d.dropped.Add(1)
		return false
	}
	if !KeepForOffload(r, d.samplingConfig()) {
		return true // sampled out: accepted-and-discarded by policy, not a drop failure
	}
	select {
	case d.queue <- r:
		d.enqueued.Add(1)
		return true
	default:
		d.dropped.Add(1)
		return false
	}
}

// Start launches the batch worker.
func (d *Dispatcher) Start(_ context.Context) {
	if d == nil || !d.started.CompareAndSwap(false, true) {
		return
	}
	go d.worker()
}

// Stop signals the worker to drain briefly then exit, waiting for it.
// Safe to call concurrently or repeatedly (CR optional): the stop signal
// is sent at most once and repeated calls just wait for the worker.
func (d *Dispatcher) Stop(ctx context.Context) error {
	if d == nil || !d.started.Load() {
		return nil
	}
	d.stopOnce.Do(func() { close(d.stopCh) })
	select {
	case <-d.doneCh:
		d.started.Store(false)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Dispatcher) worker() {
	defer close(d.doneCh)
	batch := make([]Record, 0, d.cfg.BatchSize)
	ticker := time.NewTicker(d.cfg.FlushEvery)
	defer ticker.Stop()
	flush := func() {
		if len(batch) == 0 {
			return
		}
		sendCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := d.cfg.Sink.Send(sendCtx, batch)
		cancel()
		if err != nil {
			d.failed.Add(1)
			d.setLastError(err)
			if d.cfg.OnError != nil {
				d.cfg.OnError(err)
			}
			// Drop the batch: never retry-storm a saturated sink and
			// never block producers (AC-052-02).
		} else {
			d.sent.Add(int64(len(batch)))
		}
		batch = batch[:0]
	}
	for {
		select {
		case <-d.stopCh:
			// Drain what's queued without blocking producers long.
		drain:
			for {
				select {
				case r := <-d.queue:
					batch = append(batch, r)
					if len(batch) >= d.cfg.BatchSize {
						flush()
					}
				default:
					break drain
				}
			}
			flush()
			return
		case r := <-d.queue:
			batch = append(batch, r)
			if len(batch) >= d.cfg.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (d *Dispatcher) setLastError(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	d.lastError = msg
}

// Stats returns the current counters.
func (d *Dispatcher) Stats() Stats {
	if d == nil {
		return Stats{}
	}
	d.mu.Lock()
	le := d.lastError
	d.mu.Unlock()
	return Stats{
		Enqueued: d.enqueued.Load(), Dropped: d.dropped.Load(),
		Sent: d.sent.Load(), FailedBatches: d.failed.Load(), LastError: le,
	}
}
