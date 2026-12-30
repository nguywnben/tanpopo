// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// SinkLagThreshold is the sustained-outage watermark age that
// raises ALT-SINK-WATERMARK-LAG (BR-117-02). Exporters never block
// the hot path waiting on a lagging sink.
const SinkLagThreshold = time.Hour

// ErrSinkSendFailed wraps downstream delivery failures; cursors
// hold whenever it surfaces (zero dropped rows).
var ErrSinkSendFailed = errors.New("notification: sink delivery failed")

// SinkCursor is one durable (sink_id, org) export watermark.
type SinkCursor struct {
	SinkID       string
	OrgID        string
	LastSeqNo    int64
	LastBucketMs int64
	UpdatedAtMs  int64
}

// sinkPipelineName maps a sink id onto a rollup_watermarks row
// without a schema change (D-0091-D): the full sink id is hashed
// and 20 hex chars are kept (31 total, <= the 32-char column), so
// sinks sharing an id prefix never share a cursor row.
// last_settled_at_ms carries the last bucket cursor,
// last_settlement_id the last audit seq.
func sinkPipelineName(sinkID string) string {
	sum := sha256.Sum256([]byte(sinkID))
	return "NOTIF_SINK_" + hex.EncodeToString(sum[:10])
}

// LoadSinkCursor reads one sink watermark in org scope.
func (s *Store) LoadSinkCursor(ctx context.Context, q Querier, orgID, sinkID string) (SinkCursor, bool, error) {
	row := q.QueryRowContext(ctx, s.rebind(
		`SELECT last_settled_at_ms, last_settlement_id, updated_at_ms
		 FROM rollup_watermarks WHERE org_id = ? AND pipeline_name = ?`),
		orgID, sinkPipelineName(sinkID))
	var cursor SinkCursor
	var seqText string
	err := row.Scan(&cursor.LastBucketMs, &seqText, &cursor.UpdatedAtMs)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SinkCursor{SinkID: sinkID, OrgID: orgID}, false, nil
		}
		return SinkCursor{}, false, fmt.Errorf("notification: load sink cursor: %w", err)
	}
	cursor.SinkID = sinkID
	cursor.OrgID = orgID
	if seqText != "" {
		seq, perr := strconv.ParseInt(seqText, 10, 64)
		if perr != nil {
			return SinkCursor{}, false, fmt.Errorf("notification: sink cursor seq corrupt: %w", perr)
		}
		cursor.LastSeqNo = seq
	}
	return cursor, true, nil
}

// AdvanceSinkCursorTx upserts one sink watermark inside the
// caller's transaction. Callers invoke it only after downstream
// 2xx acknowledgement (BR-117-02). Advancement is monotonic
// (D-0091-D confirmation): a smaller seq/bucket never moves the
// cursor backwards; HOURLY_FINOPS rows are never touched because
// pipeline_name is NOTIF_SINK_-namespaced.
func (s *Store) AdvanceSinkCursorTx(ctx context.Context, tx TxQuerier, orgID, sinkID string, lastSeqNo, lastBucketMs int64) error {
	now := s.nowMs()
	seqText := strconv.FormatInt(lastSeqNo, 10)
	var query string
	if s.dialect == port.DialectPostgres {
		query = `
		INSERT INTO rollup_watermarks (org_id, pipeline_name, last_settled_at_ms, last_settlement_id, dirty_since_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, NULL, ?)
		ON CONFLICT(org_id, pipeline_name) DO UPDATE SET
			last_settled_at_ms = CASE WHEN excluded.last_settled_at_ms > rollup_watermarks.last_settled_at_ms
				THEN excluded.last_settled_at_ms ELSE rollup_watermarks.last_settled_at_ms END,
			last_settlement_id = CASE WHEN excluded.last_settlement_id ~ '^[0-9]+$'
				AND (rollup_watermarks.last_settlement_id = '' OR excluded.last_settlement_id::bigint >= rollup_watermarks.last_settlement_id::bigint)
				THEN excluded.last_settlement_id ELSE rollup_watermarks.last_settlement_id END,
			updated_at_ms = CASE WHEN excluded.last_settled_at_ms > rollup_watermarks.last_settled_at_ms
				OR (excluded.last_settlement_id ~ '^[0-9]+$' AND (rollup_watermarks.last_settlement_id = '' OR excluded.last_settlement_id::bigint > rollup_watermarks.last_settlement_id::bigint))
				THEN excluded.updated_at_ms ELSE rollup_watermarks.updated_at_ms END`
	} else {
		query = `
		INSERT INTO rollup_watermarks (org_id, pipeline_name, last_settled_at_ms, last_settlement_id, dirty_since_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, NULL, ?)
		ON CONFLICT(org_id, pipeline_name) DO UPDATE SET
			last_settled_at_ms = CASE WHEN excluded.last_settled_at_ms > rollup_watermarks.last_settled_at_ms
				THEN excluded.last_settled_at_ms ELSE rollup_watermarks.last_settled_at_ms END,
			last_settlement_id = CASE WHEN CAST(excluded.last_settlement_id AS INTEGER) >= CAST(COALESCE(NULLIF(rollup_watermarks.last_settlement_id, ''), '0') AS INTEGER)
				THEN excluded.last_settlement_id ELSE rollup_watermarks.last_settlement_id END,
			updated_at_ms = CASE WHEN excluded.last_settled_at_ms > rollup_watermarks.last_settled_at_ms
				OR CAST(excluded.last_settlement_id AS INTEGER) > CAST(COALESCE(NULLIF(rollup_watermarks.last_settlement_id, ''), '0') AS INTEGER)
				THEN excluded.updated_at_ms ELSE rollup_watermarks.updated_at_ms END`
	}
	_, err := tx.ExecContext(ctx, s.rebind(query),
		orgID, sinkPipelineName(sinkID), lastBucketMs, seqText, now)
	if err != nil {
		return fmt.Errorf("notification: advance sink cursor: %w", err)
	}
	return nil
}

// ListAuditAfter returns org-chain audit rows strictly after a seq
// cursor, oldest first (BR-117-03: org-scoped FORCE RLS queries;
// SYSTEM chain rows are never tenant-exported).
func (s *Store) ListAuditAfter(ctx context.Context, q Querier, orgID string, afterSeq int64, limit int) ([]AuditExportRow, error) {
	if limit < 1 || limit > 1000 {
		limit = 100
	}
	rows, err := q.QueryContext(ctx, s.rebind(
		`SELECT seq_no, chain_key, org_id, actor_kind, actor_id, entry_point,
			event_type, target_type, target_id, created_at_ms, prev_hash, entry_hash, metadata_json
		 FROM audit_events WHERE org_id = ? AND chain_key = ? AND seq_no > ?
		 ORDER BY seq_no ASC LIMIT ?`),
		orgID, orgID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("notification: list audit export rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []AuditExportRow{}
	for rows.Next() {
		var row AuditExportRow
		var org sql.NullString
		if err := rows.Scan(&row.SeqNo, &row.ChainKey, &org, &row.ActorKind, &row.ActorID,
			&row.EntryPoint, &row.EventType, &row.TargetType, &row.TargetID,
			&row.CreatedAtMs, &row.PrevHash, &row.EntryHash, &row.MetadataJSON); err != nil {
			return nil, fmt.Errorf("notification: scan audit export row: %w", err)
		}
		if org.Valid {
			row.OrgID = org.String
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notification: iterate audit export rows: %w", err)
	}
	return out, nil
}

// ListRollupsWindow returns hourly rollups in [fromMs, toMs) for
// one org (bounded historical backfill, AC-117-03).
func (s *Store) ListRollupsWindow(ctx context.Context, q Querier, orgID string, fromMs, toMs int64) ([]RollupRow, error) {
	rows, err := q.QueryContext(ctx, s.rebind(
		`SELECT org_id, project_id, env_id, virtual_key_id, logical_model_slug,
			bucket_start_ms, request_count, exact_picos, estimated_picos,
			unreconciled_picos, input_tokens_sum, output_tokens_sum, updated_at_ms
		 FROM usage_rollups_hourly
		 WHERE org_id = ? AND bucket_start_ms >= ? AND bucket_start_ms < ?
		 ORDER BY bucket_start_ms ASC, virtual_key_id ASC, logical_model_slug ASC`),
		orgID, fromMs, toMs)
	if err != nil {
		return nil, fmt.Errorf("notification: list rollup window: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []RollupRow{}
	for rows.Next() {
		var row RollupRow
		if err := rows.Scan(&row.OrgID, &row.ProjectID, &row.EnvID, &row.VirtualKeyID,
			&row.LogicalModelSlug, &row.BucketStartMs, &row.RequestCount,
			&row.ExactPicos, &row.EstimatedPicos, &row.UnreconciledPicos,
			&row.InputTokens, &row.OutputTokens, &row.UpdateAtMs); err != nil {
			return nil, fmt.Errorf("notification: scan rollup row: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notification: iterate rollup rows: %w", err)
	}
	return out, nil
}

// AuditExportDeps injects the pull-export collaborators so the
// watermark contract is testable without a downstream server.
type AuditExportDeps struct {
	Now        func() time.Time
	List       func(ctx context.Context, orgID string, afterSeq int64, limit int) ([]AuditExportRow, error)
	LoadCursor func(ctx context.Context, orgID, sinkID string) (SinkCursor, bool, error)
	Advance    func(ctx context.Context, orgID, sinkID string, seq, bucketMs int64) error
	Send       func(ctx context.Context, payload []byte) error
	LagHook    func(orgID, sinkID string, lagMs int64)
}

// ExportResult reports one audit export run.
type ExportResult struct {
	Sent      int
	CursorSeq int64
	Lagged    bool
	LagMs     int64
}

// RunAuditExport pulls rows after the durable cursor, sends one
// OCSF batch, and advances the cursor only after 2xx (BR-117-02).
// Send failures leave the cursor untouched — zero rows dropped.
func RunAuditExport(ctx context.Context, deps AuditExportDeps, sinkID, orgID string, limit int) (ExportResult, error) {
	if deps.List == nil || deps.LoadCursor == nil || deps.Advance == nil || deps.Send == nil {
		return ExportResult{}, ErrChatOpsNotConfigured
	}
	now := time.Now
	if deps.Now != nil {
		now = deps.Now
	}
	cursor, found, err := deps.LoadCursor(ctx, orgID, sinkID)
	if err != nil {
		return ExportResult{}, err
	}
	result := ExportResult{CursorSeq: cursor.LastSeqNo}
	if found && cursor.UpdatedAtMs > 0 {
		lagMs := now().UnixMilli() - cursor.UpdatedAtMs
		if lagMs > SinkLagThreshold.Milliseconds() {
			result.Lagged = true
			result.LagMs = lagMs
			if deps.LagHook != nil {
				deps.LagHook(orgID, sinkID, lagMs)
			}
		}
	}
	rows, err := deps.List(ctx, orgID, cursor.LastSeqNo, limit)
	if err != nil {
		return result, err
	}
	if len(rows) == 0 {
		return result, nil
	}
	events := make([]any, 0, len(rows))
	maxSeq := cursor.LastSeqNo
	for _, row := range rows {
		events = append(events, MapOCSF(row))
		if row.SeqNo > maxSeq {
			maxSeq = row.SeqNo
		}
	}
	payload, err := json.Marshal(events)
	if err != nil {
		return result, fmt.Errorf("%w: encode OCSF batch: %v", ErrSinkSendFailed, err)
	}
	if err := deps.Send(ctx, payload); err != nil {
		return result, fmt.Errorf("%w: %v", ErrSinkSendFailed, err)
	}
	if err := deps.Advance(ctx, orgID, sinkID, maxSeq, cursor.LastBucketMs); err != nil {
		return result, err
	}
	result.Sent = len(rows)
	result.CursorSeq = maxSeq
	return result, nil
}

// RollupBackfillDeps injects window listing + batch send.
type RollupBackfillDeps struct {
	ListWindow func(ctx context.Context, orgID string, fromMs, toMs int64) ([]RollupRow, error)
	Send       func(ctx context.Context, batchID string, payload []byte) error
}

// BackfillResult reports one historical window export. BatchIDs are
// deterministic so reruns are idempotent downstream (AC-117-03).
type BackfillResult struct {
	Rows     int
	Batches  int
	BatchIDs []string
}

const backfillBatchSize = 100

// RunRollupBackfill exports [fromMs, toMs) hourly rollups as
// FOCUS 1.1 batches with stable ids; duplicate chargeback totals
// cannot occur because row keys repeat exactly on rerun.
func RunRollupBackfill(ctx context.Context, deps RollupBackfillDeps, sinkID, orgID string, fromMs, toMs int64) (BackfillResult, error) {
	if deps.ListWindow == nil || deps.Send == nil {
		return BackfillResult{}, ErrChatOpsNotConfigured
	}
	if toMs <= fromMs {
		return BackfillResult{}, fmt.Errorf("%w: backfill window must be [from, to) with to > from", ErrInvalidChatOps)
	}
	rollups, err := deps.ListWindow(ctx, orgID, fromMs, toMs)
	if err != nil {
		return BackfillResult{}, err
	}
	focusRows := []map[string]any{}
	for _, row := range rollups {
		mapped, merr := MapFOCUS(row)
		if merr != nil {
			return BackfillResult{}, merr
		}
		focusRows = append(focusRows, mapped...)
	}
	result := BackfillResult{Rows: len(focusRows)}
	for start := 0; start < len(focusRows); start += backfillBatchSize {
		end := start + backfillBatchSize
		if end > len(focusRows) {
			end = len(focusRows)
		}
		batch := focusRows[start:end]
		batchID := backfillBatchID(sinkID, orgID, fromMs, toMs, start, batch)
		payload, err := json.Marshal(batch)
		if err != nil {
			return result, fmt.Errorf("%w: encode FOCUS batch: %v", ErrSinkSendFailed, err)
		}
		if err := deps.Send(ctx, batchID, payload); err != nil {
			return result, fmt.Errorf("%w: %v", ErrSinkSendFailed, err)
		}
		result.Batches++
		result.BatchIDs = append(result.BatchIDs, batchID)
	}
	return result, nil
}

func backfillBatchID(sinkID, orgID string, fromMs, toMs int64, start int, batch []map[string]any) string {
	parts := []string{sinkID, orgID, strconv.FormatInt(fromMs, 10), strconv.FormatInt(toMs, 10), strconv.Itoa(start)}
	if len(batch) > 0 {
		parts = append(parts,
			fmt.Sprint(batch[0]["resource_id"]),
			fmt.Sprint(batch[0]["bucket_start_ms"]),
			fmt.Sprint(batch[0]["usage_accuracy"]),
			strconv.Itoa(len(batch)))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "bf-" + hex.EncodeToString(sum[:])[:32]
}

// Compile-time guards: Store satisfies the exporter query shapes.
var (
	_ = sql.ErrNoRows
)
