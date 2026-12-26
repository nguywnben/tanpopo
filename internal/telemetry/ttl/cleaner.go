// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package ttl implements Tanpopo's background retention cleaner for expired
// Project-DEK-encrypted debug_payload_blobs (strict <= 72h TTL) and historical
// request_traces_meta metadata records (SPEC-OPS-02 Section 2 / TP-IMP-0022).
package ttl

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const (
	// DefaultSweepInterval controls background purge cadence (SPEC-OPS-02: 10 minutes).
	DefaultSweepInterval = 10 * time.Minute
	// DefaultBatchSize bounds each SQLite micro-batch purge to prevent WAL writer stalls.
	DefaultBatchSize = 500
	// DefaultTraceRetentionDays retains metadata-only trace rows for 30 days (configurable 7..90 days).
	DefaultTraceRetentionDays = 30
	// MinTraceRetentionDays enforces minimum trace metadata retention (SPEC-OPS-02).
	MinTraceRetentionDays = 7
	// MaxTraceRetentionDays enforces maximum trace metadata retention (SPEC-OPS-02).
	MaxTraceRetentionDays = 90
	// MaxDebugBlobTTLMillis enforces the strict 72-hour maximum on debug_payload_blobs.
	MaxDebugBlobTTLMillis int64 = 72 * 60 * 60 * 1000
)

// Config configures the telemetry retention cleaner.
type Config struct {
	DB                 *sql.DB
	SweepInterval      time.Duration
	TraceRetentionDays int
	BatchSize          int
	NowMs              func() int64
	OnError            func(error)
}

// PurgeSummary reports deleted row counts from a single purge cycle.
// HeldDebugBlobs/HeldTracesMeta count expired records preserved by active
// LC-12 legal holds (TP-IMP-0076 FEAT-051) during the same cycle.
type PurgeSummary struct {
	DeletedDebugBlobs int64
	DeletedTracesMeta int64
	HeldDebugBlobs    int64
	HeldTracesMeta    int64
}

// Cleaner reaps expired debug_payload_blobs and aged request_traces_meta rows in yielded micro-batches.
type Cleaner struct {
	db             *sql.DB
	dialect        port.Dialect
	sweepInterval  time.Duration
	traceRetention time.Duration
	batchSize      int
	nowMs          func() int64
	onError        func(error)
}

// NewCleaner validates configuration and constructs a telemetry TTL Cleaner.
func NewCleaner(cfg Config) (*Cleaner, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("ttl: non-nil *sql.DB is required")
	}
	interval := cfg.SweepInterval
	if interval <= 0 {
		interval = DefaultSweepInterval
	}
	retDays := cfg.TraceRetentionDays
	if retDays <= 0 {
		retDays = DefaultTraceRetentionDays
	}
	if retDays < MinTraceRetentionDays || retDays > MaxTraceRetentionDays {
		return nil, fmt.Errorf("ttl: trace retention days %d must be between %d and %d", retDays, MinTraceRetentionDays, MaxTraceRetentionDays)
	}
	batch := cfg.BatchSize
	if batch <= 0 {
		batch = DefaultBatchSize
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Cleaner{
		db:             cfg.DB,
		dialect:        port.DetectDialect(context.Background(), cfg.DB),
		sweepInterval:  interval,
		traceRetention: time.Duration(retDays) * 24 * time.Hour,
		batchSize:      batch,
		nowMs:          nowFn,
		onError:        cfg.OnError,
	}, nil
}

// PurgeOnce executes yielded micro-batch deletions of expired debug_payload_blobs
// (expires_at_ms <= nowMs) and aged request_traces_meta rows (created_at_ms <= cutoffMs).
// Records preserved by an active LC-12 legal hold (TP-IMP-0076 FEAT-051) are
// never deleted; hold-load failures abort the purge fail-closed.
func (c *Cleaner) PurgeOnce(ctx context.Context) (PurgeSummary, error) {
	return c.purge(ctx, false)
}

// PurgeDryRun counts the expired, non-held records PurgeOnce would delete
// without deleting anything (POST /admin/v1/ops/retention/run --dry-run).
func (c *Cleaner) PurgeDryRun(ctx context.Context) (PurgeSummary, error) {
	return c.purge(ctx, true)
}

func (c *Cleaner) purge(ctx context.Context, dryRun bool) (PurgeSummary, error) {
	if c == nil || c.db == nil {
		return PurgeSummary{}, fmt.Errorf("ttl: cleaner not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	holds, err := c.loadLegalHolds(ctx)
	if err != nil {
		return PurgeSummary{}, err
	}
	nowMs := c.nowMs()
	traceCutoffMs := nowMs - c.traceRetention.Milliseconds()
	var sum PurgeSummary

	if c.dialect == port.DialectPostgres {
		return c.purgeOncePostgres(ctx, nowMs, traceCutoffMs, holds, dryRun)
	}

	// SQLite: rowid-cursor candidate scan, Go-side hold filter, batched delete.
	var blobCursor int64 = 0
	for {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		rows, err := c.db.QueryContext(ctx, `
			SELECT rowid, org_id, project_id, created_at_ms FROM debug_payload_blobs
			WHERE expires_at_ms <= ? AND rowid > ?
			ORDER BY rowid LIMIT ?`, nowMs, blobCursor, c.batchSize)
		if err != nil {
			return sum, fmt.Errorf("ttl: scan expired debug_payload_blobs: %w", err)
		}
		var ids []int64
		n := 0
		for rows.Next() {
			var rid int64
			var orgID, projectID string
			var createdMs int64
			if err := rows.Scan(&rid, &orgID, &projectID, &createdMs); err != nil {
				_ = rows.Close()
				return sum, fmt.Errorf("ttl: scan debug_payload_blobs row: %w", err)
			}
			n++
			blobCursor = rid
			if holds.blobHeld(orgID, projectID, createdMs) {
				sum.HeldDebugBlobs++
				continue
			}
			ids = append(ids, rid)
		}
		scanErr := rows.Err()
		_ = rows.Close()
		if scanErr != nil {
			return sum, fmt.Errorf("ttl: iterate debug_payload_blobs: %w", scanErr)
		}
		if dryRun {
			sum.DeletedDebugBlobs += int64(len(ids))
		} else if len(ids) > 0 {
			nDel, derr := c.execRowidDelete(ctx, "debug_payload_blobs", ids)
			if derr != nil {
				return sum, fmt.Errorf("ttl: purge expired debug_payload_blobs: %w", derr)
			}
			sum.DeletedDebugBlobs += nDel
		}
		if n < c.batchSize {
			break
		}
	}

	var traceCursor int64 = 0
	for {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		rows, err := c.db.QueryContext(ctx, `
			SELECT rowid, org_id, project_id, COALESCE(subject_pseudonym,''), created_at_ms
			FROM request_traces_meta
			WHERE created_at_ms <= ? AND rowid > ?
			ORDER BY rowid LIMIT ?`, traceCutoffMs, traceCursor, c.batchSize)
		if err != nil {
			return sum, fmt.Errorf("ttl: scan aged request_traces_meta: %w", err)
		}
		var ids []int64
		n := 0
		for rows.Next() {
			var rid int64
			var orgID, projectID, subject string
			var createdMs int64
			if err := rows.Scan(&rid, &orgID, &projectID, &subject, &createdMs); err != nil {
				_ = rows.Close()
				return sum, fmt.Errorf("ttl: scan request_traces_meta row: %w", err)
			}
			n++
			traceCursor = rid
			if holds.traceHeld(orgID, projectID, subject, createdMs) {
				sum.HeldTracesMeta++
				continue
			}
			ids = append(ids, rid)
		}
		scanErr := rows.Err()
		_ = rows.Close()
		if scanErr != nil {
			return sum, fmt.Errorf("ttl: iterate request_traces_meta: %w", scanErr)
		}
		if dryRun {
			sum.DeletedTracesMeta += int64(len(ids))
		} else if len(ids) > 0 {
			nDel, derr := c.execRowidDelete(ctx, "request_traces_meta", ids)
			if derr != nil {
				return sum, fmt.Errorf("ttl: purge aged request_traces_meta: %w", derr)
			}
			sum.DeletedTracesMeta += nDel
		}
		if n < c.batchSize {
			break
		}
	}

	return sum, nil
}

func (c *Cleaner) execRowidDelete(ctx context.Context, table string, ids []int64) (int64, error) {
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	res, err := c.db.ExecContext(ctx, "DELETE FROM "+table+" WHERE rowid IN ("+joinComma(ph)+")", args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func joinComma(parts []string) string {
	out := ""
	for i, part := range parts {
		if i > 0 {
			out += ","
		}
		out += part
	}
	return out
}

func (c *Cleaner) purgeOncePostgres(ctx context.Context, nowMs, traceCutoffMs int64, holds *legalHolds, dryRun bool) (PurgeSummary, error) {
	var sum PurgeSummary
	listTx, err := c.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return sum, fmt.Errorf("ttl: begin list orgs tx: %w", err)
	}
	orgIDs, listErr := port.ListOrgIDsTx(ctx, listTx, c.dialect)
	_ = listTx.Rollback()
	if listErr != nil {
		return sum, listErr
	}

	for _, orgID := range orgIDs {
		// Debug payload blobs for this org (cursor over expires_at_ms, request_id).
		lastExpires := int64(-1)
		lastReq := ""
		for {
			if err := ctx.Err(); err != nil {
				return sum, err
			}
			n, held, err := c.pgPurgeBlobsBatch(ctx, orgID, nowMs, lastExpires, lastReq, holds, dryRun, &lastExpires, &lastReq)
			if err != nil {
				return sum, fmt.Errorf("ttl: purge expired debug_payload_blobs: %w", err)
			}
			sum.DeletedDebugBlobs += n
			sum.HeldDebugBlobs += held
			if n+held < int64(c.batchSize) {
				break
			}
		}
		// Trace metadata for this org (cursor over created_at_ms, request_id).
		lastCreated := int64(-1)
		lastReq = ""
		for {
			if err := ctx.Err(); err != nil {
				return sum, err
			}
			n, held, err := c.pgPurgeTracesBatch(ctx, orgID, traceCutoffMs, lastCreated, lastReq, holds, dryRun, &lastCreated, &lastReq)
			if err != nil {
				return sum, fmt.Errorf("ttl: purge aged request_traces_meta: %w", err)
			}
			sum.DeletedTracesMeta += n
			sum.HeldTracesMeta += held
			if n+held < int64(c.batchSize) {
				break
			}
		}
	}
	return sum, nil
}

func (c *Cleaner) pgPurgeBlobsBatch(ctx context.Context, orgID string, nowMs, lastExpires int64, lastReq string, holds *legalHolds, dryRun bool, outExpires *int64, outReq *string) (deleted, held int64, err error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, c.dialect, orgID); err != nil {
		return 0, 0, err
	}
	q := port.Rebind(c.dialect, `
		SELECT request_id, project_id, created_at_ms, expires_at_ms
		FROM debug_payload_blobs
		WHERE org_id = ? AND expires_at_ms <= ?
		  AND (expires_at_ms > ? OR (expires_at_ms = ? AND request_id > ?))
		ORDER BY expires_at_ms, request_id LIMIT ?`)
	rows, err := tx.QueryContext(ctx, q, orgID, nowMs, lastExpires, lastExpires, lastReq, c.batchSize)
	if err != nil {
		return 0, 0, err
	}
	type cand struct{ reqID, projectID string }
	var del []cand
	n := 0
	for rows.Next() {
		var reqID, projectID string
		var createdMs, expiresMs int64
		if err := rows.Scan(&reqID, &projectID, &createdMs, &expiresMs); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		n++
		*outExpires, *outReq = expiresMs, reqID
		if holds.blobHeld(orgID, projectID, createdMs) {
			held++
			continue
		}
		del = append(del, cand{reqID, projectID})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, err
	}
	_ = rows.Close()
	if dryRun {
		return int64(len(del)), held, nil
	}
	if len(del) > 0 {
		var sb strings.Builder
		args := []any{orgID}
		sb.WriteString("DELETE FROM debug_payload_blobs WHERE org_id = ? AND (project_id, request_id) IN (")
		for i, d := range del {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString("(?,?)")
			args = append(args, d.projectID, d.reqID)
		}
		sb.WriteString(")")
		res, err := tx.ExecContext(ctx, port.Rebind(c.dialect, sb.String()), args...)
		if err != nil {
			return 0, 0, err
		}
		cnt, err := res.RowsAffected()
		if err != nil {
			return 0, 0, err
		}
		deleted = cnt
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	_ = n
	return deleted, held, nil
}

func (c *Cleaner) pgPurgeTracesBatch(ctx context.Context, orgID string, cutoffMs, lastCreated int64, lastReq string, holds *legalHolds, dryRun bool, outCreated *int64, outReq *string) (deleted, held int64, err error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, c.dialect, orgID); err != nil {
		return 0, 0, err
	}
	q := port.Rebind(c.dialect, `
		SELECT request_id, project_id, COALESCE(subject_pseudonym,''), created_at_ms
		FROM request_traces_meta
		WHERE org_id = ? AND created_at_ms <= ?
		  AND (created_at_ms > ? OR (created_at_ms = ? AND request_id > ?))
		ORDER BY created_at_ms, request_id LIMIT ?`)
	rows, err := tx.QueryContext(ctx, q, orgID, cutoffMs, lastCreated, lastCreated, lastReq, c.batchSize)
	if err != nil {
		return 0, 0, err
	}
	type cand struct {
		reqID     string
		createdMs int64
	}
	var del []cand
	for rows.Next() {
		var reqID, projectID, subject string
		var createdMs int64
		if err := rows.Scan(&reqID, &projectID, &subject, &createdMs); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		*outCreated, *outReq = createdMs, reqID
		if holds.traceHeld(orgID, projectID, subject, createdMs) {
			held++
			continue
		}
		del = append(del, cand{reqID, createdMs})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, err
	}
	_ = rows.Close()
	if dryRun {
		return int64(len(del)), held, nil
	}
	if len(del) > 0 {
		var sb strings.Builder
		args := []any{orgID}
		sb.WriteString("DELETE FROM request_traces_meta WHERE org_id = ? AND (request_id, created_at_ms) IN (")
		for i, d := range del {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString("(?,?)")
			args = append(args, d.reqID, d.createdMs)
		}
		sb.WriteString(")")
		res, err := tx.ExecContext(ctx, port.Rebind(c.dialect, sb.String()), args...)
		if err != nil {
			return 0, 0, err
		}
		cnt, err := res.RowsAffected()
		if err != nil {
			return 0, 0, err
		}
		deleted = cnt
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return deleted, held, nil
}

// Start launches the background purge loop until ctx is canceled and returns a stop
// waiter function that blocks until the background goroutine exits cleanly (goleak-safe).
func (c *Cleaner) Start(ctx context.Context) (stop func()) {
	if c == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(c.sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if _, err := c.PurgeOnce(loopCtx); err != nil && loopCtx.Err() == nil && c.onError != nil {
					c.onError(err)
				}
			}
		}
	}()
	return func() {
		cancel()
		wg.Wait()
	}
}
