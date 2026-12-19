// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ErrBatchSaturated is returned by WriteBatcher.Submit when the bounded
// submission queue is full. Callers shed admission (HTTP 503
// storage_backpressure per ARCH-005) instead of dropping committed work.
var ErrBatchSaturated = errors.New("sqlite: write batcher queue saturated")

// ErrBatcherClosed is returned by WriteBatcher.Submit after Close.
var ErrBatcherClosed = errors.New("sqlite: write batcher closed")

// BatcherConfig configures a WriteBatcher. Zero values select the ARCH-005
// defaults: capacity 4096, flush interval 5ms, max batch 256 rows.
type BatcherConfig struct {
	// Capacity bounds queued submissions awaiting group commit.
	Capacity int
	// FlushInterval is the maximum time a submission waits before flush.
	FlushInterval time.Duration
	// MaxBatch flushes early once this many submissions are pending.
	MaxBatch int
}

// batchItem is one queued submission plus its durability acknowledgement.
type batchItem struct {
	args []any
	done chan error
}

// WriteBatcher is the SQLite reader/writer micro-batcher (ARCH-005): queued
// single-row INSERT submissions are group-committed inside one BEGIN
// IMMEDIATE transaction using one prepared statement. Durability-before-
// release: Submit returns only after its batch COMMIT succeeds (or the
// batch fails, in which case every pending submission receives that error).
type WriteBatcher struct {
	db       *sql.DB
	insert   string
	argCount int

	capacity int
	interval time.Duration
	maxBatch int

	mu     sync.RWMutex
	queue  chan batchItem
	slots  chan struct{}
	done   chan struct{}
	closed chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
}

// NewWriteBatcher validates insert as a single-row INSERT with exactly
// argCount '?' placeholders and starts the flush loop. The caller owns
// Close: background flushing stops and queued items are drained.
func NewWriteBatcher(db *sql.DB, insert string, argCount int, cfg BatcherConfig) (*WriteBatcher, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", port.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(insert)
	if argCount < 0 {
		return nil, fmt.Errorf("%w: argCount must be >= 0", port.ErrInvalidInput)
	}
	if strings.Count(trimmed, "?") != argCount {
		return nil, fmt.Errorf("%w: insert placeholder count %d != argCount %d", port.ErrInvalidInput, strings.Count(trimmed, "?"), argCount)
	}
	upper := strings.ToUpper(trimmed)
	if !strings.HasPrefix(upper, "INSERT INTO") {
		return nil, fmt.Errorf("%w: batcher requires a single-row INSERT statement", port.ErrInvalidInput)
	}
	if cfg.Capacity <= 0 {
		cfg.Capacity = 4096
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 5 * time.Millisecond
	}
	if cfg.MaxBatch <= 0 {
		cfg.MaxBatch = 256
	}
	b := &WriteBatcher{
		db: db, insert: trimmed, argCount: argCount,
		capacity: cfg.Capacity, interval: cfg.FlushInterval, maxBatch: cfg.MaxBatch,
		queue: make(chan batchItem, cfg.Capacity),
		slots: make(chan struct{}, cfg.Capacity),
		done:  make(chan struct{}), closed: make(chan struct{}),
	}
	b.wg.Add(1)
	go b.loop()
	return b, nil
}

// Submit queues one row for group commit and blocks until its batch COMMIT
// succeeds, the batch fails, ctx is done, the queue saturates
// (ErrBatchSaturated), or the batcher is closed (ErrBatcherClosed).
// Cancellation after enqueue is at-least-once: ctx.Err() is returned to the
// caller, but the queued row still commits on the next flush (the slot is
// held until the batch ack). Callers needing exactly-once must use
// idempotent row keys and reconcile on ctx cancellation.
func (b *WriteBatcher) Submit(ctx context.Context, args ...any) error {
	if b == nil {
		return fmt.Errorf("%w: nil WriteBatcher", port.ErrInvalidInput)
	}
	if len(args) != b.argCount {
		return fmt.Errorf("%w: batcher submission has %d args, want %d", port.ErrInvalidInput, len(args), b.argCount)
	}
	item := batchItem{args: append([]any(nil), args...), done: make(chan error, 1)}
	// Acquire an outstanding-work slot first: the bound covers queued AND
	// pending items, so a fast-draining loop cannot defeat saturation.
	select {
	case b.slots <- struct{}{}:
	case <-b.closed:
		return ErrBatcherClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
		return ErrBatchSaturated
	}
	// Enqueue under the read lock so Close (write lock) cannot interleave
	// with the drain loop: every enqueued item is guaranteed an ack.
	b.mu.RLock()
	select {
	case <-b.closed:
		b.mu.RUnlock()
		<-b.slots
		return ErrBatcherClosed
	default:
	}
	select {
	case b.queue <- item:
		b.mu.RUnlock()
	case <-ctx.Done():
		b.mu.RUnlock()
		<-b.slots
		return ctx.Err()
	}
	// The flush loop acks every enqueued item, including during Close drain.
	select {
	case err := <-item.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops submissions, flushes every queued item, and waits for the
// flush loop to exit. Idempotent.
func (b *WriteBatcher) Close() error {
	if b == nil {
		return nil
	}
	b.once.Do(func() {
		b.mu.Lock()
		close(b.closed)
		b.mu.Unlock()
	})
	b.wg.Wait()
	return nil
}

// loop is the single-goroutine flush loop: it owns pending accumulation so
// no additional synchronisation is needed around the batch slice.
func (b *WriteBatcher) loop() {
	defer b.wg.Done()
	defer close(b.done)
	var pending []batchItem
	var timer *time.Timer
	var timerC <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
			timerC = nil
		}
	}
	flush := func() {
		stopTimer()
		if len(pending) == 0 {
			return
		}
		batch := pending
		pending = nil
		err := b.execBatch(batch)
		for _, it := range batch {
			it.done <- err
			<-b.slots
		}
	}
	for {
		select {
		case <-b.closed:
			// Drain everything already queued, then exit.
			for {
				select {
				case it := <-b.queue:
					pending = append(pending, it)
					if len(pending) >= b.maxBatch {
						flush()
					}
				default:
					flush()
					return
				}
			}
		case it := <-b.queue:
			pending = append(pending, it)
			if len(pending) >= b.maxBatch {
				flush()
				continue
			}
			if timer == nil {
				timer = time.NewTimer(b.interval)
				timerC = timer.C
			}
		case <-timerC:
			flush()
		}
	}
}

// execBatch commits all items in one BEGIN IMMEDIATE transaction with one
// prepared statement. The writer DSN carries _txlock=immediate, so BeginTx
// acquires the WAL write lock as BEGIN IMMEDIATE.
func (b *WriteBatcher) execBatch(items []batchItem) error {
	ctx := context.Background()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlite: batcher begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, b.insert)
	if err != nil {
		return fmt.Errorf("sqlite: batcher prepare: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, it := range items {
		if _, err := stmt.ExecContext(ctx, it.args...); err != nil {
			return fmt.Errorf("sqlite: batcher exec: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite: batcher commit: %w", err)
	}
	return nil
}
