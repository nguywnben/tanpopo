// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 FEAT-052: request_traces_meta poller feeding the async
// warehouse dispatcher. The poller selects metadata columns only and
// advances a (created_at_ms, request_id) cursor per org, so records are
// offloaded exactly once per process lifetime without blocking producers.
package warehouse

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// PollerConfig configures the warehouse poller.
type PollerConfig struct {
	DB          *sql.DB
	Dispatcher  *Dispatcher
	Interval    time.Duration
	BatchSize   int
	PollAllOrgs bool // PG: iterate orgs under RLS; SQLite: single scan
	OnError     func(error)
	nowMs       func() int64
}

// Poller tails request_traces_meta into the Dispatcher.
type Poller struct {
	db         *sql.DB
	dialect    port.Dialect
	dispatcher *Dispatcher
	interval   time.Duration
	batchSize  int
	onError    func(error)

	mu      sync.Mutex
	cursors map[string]pollCursor // orgID -> cursor ("" = all-orgs cursor)
}

type pollCursor struct {
	createdAtMs int64
	requestID   string
	hasCursor   bool
}

// NewPoller validates and constructs a Poller.
func NewPoller(cfg PollerConfig) (*Poller, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: poller requires non-nil *sql.DB", ErrInvalidWarehouseConfig)
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("%w: poller requires non-nil Dispatcher", ErrInvalidWarehouseConfig)
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	batch := cfg.BatchSize
	if batch <= 0 {
		batch = 500
	}
	return &Poller{
		db: cfg.DB, dialect: port.DetectDialect(context.Background(), cfg.DB),
		dispatcher: cfg.Dispatcher, interval: interval, batchSize: batch,
		onError: cfg.OnError, cursors: map[string]pollCursor{},
	}, nil
}

// Start launches the polling loop until ctx is canceled.
func (p *Poller) Start(ctx context.Context) (stop func()) {
	if p == nil {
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
		ticker := time.NewTicker(p.interval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if _, err := p.PollOnce(loopCtx); err != nil && loopCtx.Err() == nil && p.onError != nil {
					p.onError(err)
				}
			}
		}
	}()
	return func() {
		cancel()
		wg.Wait()
	}
}

// PollOnce drains currently-available rows once. Returns records read.
func (p *Poller) PollOnce(ctx context.Context) (int, error) {
	if p.dialect == port.DialectPostgres {
		return p.pollPostgres(ctx)
	}
	return p.pollSQLite(ctx)
}

func (r *Record) scanRow(rows *sql.Rows) error {
	var subject, routeSlug, errCode sql.NullString
	if err := rows.Scan(&r.RequestID, &r.OrgID, &r.ProjectID, &subject, &routeSlug, &r.HTTPStatus, &errCode, &r.CreatedAtMs); err != nil {
		return err
	}
	r.Kind = RecordKindTrace
	r.SubjectPseudonym = subject.String
	r.RouteSlug = routeSlug.String
	r.ErrorCode = errCode.String
	return nil
}

func (p *Poller) pollSQLite(ctx context.Context) (int, error) {
	p.mu.Lock()
	cur := p.cursors[""]
	p.mu.Unlock()
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var rows *sql.Rows
		var err error
		if cur.hasCursor {
			rows, err = p.db.QueryContext(ctx, `
				SELECT request_id, org_id, project_id, COALESCE(subject_pseudonym,''), COALESCE(route_slug,''), http_status, canonical_error_code, created_at_ms
				FROM request_traces_meta
				WHERE (created_at_ms > ? OR (created_at_ms = ? AND request_id > ?))
				ORDER BY created_at_ms, request_id LIMIT ?`, cur.createdAtMs, cur.createdAtMs, cur.requestID, p.batchSize)
		} else {
			rows, err = p.db.QueryContext(ctx, `
				SELECT request_id, org_id, project_id, COALESCE(subject_pseudonym,''), COALESCE(route_slug,''), http_status, canonical_error_code, created_at_ms
				FROM request_traces_meta
				ORDER BY created_at_ms, request_id LIMIT ?`, p.batchSize)
		}
		if err != nil {
			return total, fmt.Errorf("warehouse: poll traces: %w", err)
		}
		n := 0
		for rows.Next() {
			var rec Record
			if err := rec.scanRow(rows); err != nil {
				_ = rows.Close()
				return total, fmt.Errorf("warehouse: scan trace row: %w", err)
			}
			n++
			cur = pollCursor{createdAtMs: rec.CreatedAtMs, requestID: rec.RequestID, hasCursor: true}
			p.dispatcher.Enqueue(rec)
		}
		scanErr := rows.Err()
		_ = rows.Close()
		p.mu.Lock()
		p.cursors[""] = cur
		p.mu.Unlock()
		if scanErr != nil {
			return total, fmt.Errorf("warehouse: iterate traces: %w", scanErr)
		}
		total += n
		if n < p.batchSize {
			return total, nil
		}
	}
}

func (p *Poller) pollPostgres(ctx context.Context) (int, error) {
	listTx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, fmt.Errorf("warehouse: begin list orgs tx: %w", err)
	}
	orgIDs, listErr := port.ListOrgIDsTx(ctx, listTx, p.dialect)
	_ = listTx.Rollback()
	if listErr != nil {
		return 0, listErr
	}
	total := 0
	for _, orgID := range orgIDs {
		n, err := p.pollPostgresOrg(ctx, orgID)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (p *Poller) pollPostgresOrg(ctx context.Context, orgID string) (int, error) {
	p.mu.Lock()
	cur := p.cursors[orgID]
	p.mu.Unlock()
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		tx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return total, err
		}
		if err := port.SetOrgRLSTx(ctx, tx, p.dialect, orgID); err != nil {
			_ = tx.Rollback()
			return total, err
		}
		var rows *sql.Rows
		if cur.hasCursor {
			q := port.Rebind(p.dialect, `
				SELECT request_id, org_id, project_id, COALESCE(subject_pseudonym,''), COALESCE(route_slug,''), http_status, canonical_error_code, created_at_ms
				FROM request_traces_meta
				WHERE org_id = ? AND (created_at_ms > ? OR (created_at_ms = ? AND request_id > ?))
				ORDER BY created_at_ms, request_id LIMIT ?`)
			rows, err = tx.QueryContext(ctx, q, orgID, cur.createdAtMs, cur.createdAtMs, cur.requestID, p.batchSize)
		} else {
			q := port.Rebind(p.dialect, `
				SELECT request_id, org_id, project_id, COALESCE(subject_pseudonym,''), COALESCE(route_slug,''), http_status, canonical_error_code, created_at_ms
				FROM request_traces_meta
				WHERE org_id = ?
				ORDER BY created_at_ms, request_id LIMIT ?`)
			rows, err = tx.QueryContext(ctx, q, orgID, p.batchSize)
		}
		if err != nil {
			_ = tx.Rollback()
			return total, fmt.Errorf("warehouse: poll traces org %s: %w", orgID, err)
		}
		n := 0
		for rows.Next() {
			var rec Record
			if err := rec.scanRow(rows); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				return total, fmt.Errorf("warehouse: scan trace row: %w", err)
			}
			n++
			cur = pollCursor{createdAtMs: rec.CreatedAtMs, requestID: rec.RequestID, hasCursor: true}
			p.dispatcher.Enqueue(rec)
		}
		scanErr := rows.Err()
		_ = rows.Close()
		_ = tx.Rollback()
		p.mu.Lock()
		p.cursors[orgID] = cur
		p.mu.Unlock()
		if scanErr != nil {
			return total, fmt.Errorf("warehouse: iterate traces org %s: %w", orgID, scanErr)
		}
		total += n
		if n < p.batchSize {
			return total, nil
		}
	}
}
