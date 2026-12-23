// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package rollup aggregates immutable usage_settlements records into idempotent
// hourly buckets in usage_rollups_hourly, maintaining segregated exact,
// estimated, and unreconciled pico totals (TP-IMP-0021, TP-IMP-0072).
//
// TP-IMP-0072 (FEAT-039) makes the aggregator watermarked: every fold
// advances rollup_watermarks per dirty org to the folded-through hour
// boundary, and QueryUnion unions folded buckets with the post-watermark
// live tail so summary queries have zero pico drift at any instant.
package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const (
	// HourMs is the fixed 1-hour bucket duration in milliseconds.
	HourMs int64 = 3_600_000

	// WatermarkPipeline is the rollup_watermarks pipeline_name owned here.
	WatermarkPipeline = "HOURLY_FINOPS"
)

// HourlyRow represents one bucket in usage_rollups_hourly.
type HourlyRow struct {
	OrgID                 string
	ProjectID             string
	EnvID                 string
	VirtualKeyID          string
	LogicalModelSlug      string
	BucketStartMs         int64
	RequestCount          int64
	ExactMicroUSD         int64
	ExactPicos            string
	EstimatedMicroUSD     int64
	EstimatedPicos        string
	UnreconciledMicroUSD  int64
	UnreconciledPicos     string
	TotalPicos            string
	UnmeteredRequestCount int64
	InputTokensSum        int64
	OutputTokensSum       int64
	UpdatedAtMs           int64
	// BillingPeriodRefMs is populated by QueryUnion (the effective
	// reservation-stamped attribution, or the period derived from the
	// bucket in the query timezone when unstamped).
	BillingPeriodRefMs int64
}

// WatermarkRow represents one rollup_watermarks cursor.
type WatermarkRow struct {
	OrgID            string
	PipelineName     string
	LastSettledAtMs  int64
	LastSettlementID string
	DirtySinceMs     *int64
	UpdatedAtMs      int64
}

// Aggregator computes deterministic hourly usage rollups from usage_settlements.
type Aggregator struct {
	db      *sql.DB
	dialect port.Dialect
	nowMs   func() int64
}

// NewAggregator constructs an hourly usage rollup Aggregator.
func NewAggregator(db *sql.DB, nowMsFn func() int64) (*Aggregator, error) {
	if db == nil {
		return nil, errors.New("rollup: nil *sql.DB")
	}
	if nowMsFn == nil {
		nowMsFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Aggregator{
		db:      db,
		dialect: port.DetectDialect(context.Background(), db),
		nowMs:   nowMsFn,
	}, nil
}

// SettlementPicos resolves one settlement's pico total. The persisted
// 38-digit total_cost_picos is authoritative; legacy rows written before
// pico persistence carry micros only and fall back to exact micros*1e6.
func SettlementPicos(raw any, micros int64) (fixedpoint.Uint128Pico, error) {
	var s string
	switch v := raw.(type) {
	case nil:
		s = ""
	case string:
		s = strings.TrimSpace(v)
	case []byte:
		s = strings.TrimSpace(string(v))
	default:
		s = strings.TrimSpace(fmt.Sprint(v))
	}
	if s != "" {
		parse := fixedpoint.ParseDecimalStr
		if len(s) == 38 {
			parse = fixedpoint.ParseZeroPadded38
		}
		if p, err := parse(s); err == nil {
			if !p.IsZero() || micros == 0 {
				return p, nil
			}
		} else {
			return fixedpoint.Uint128Pico{}, fmt.Errorf("rollup: parse total_cost_picos %q: %w", s, err)
		}
	}
	if micros < 0 {
		return fixedpoint.Uint128Pico{}, errors.New("rollup: negative total_cost_micros")
	}
	return fixedpoint.FromUint64(uint64(micros)).MulU64(fixedpoint.PicosPerMicro)
}

type bucketKey struct {
	orgID, projectID, envID, vkeyID, model string
	bucketStart                            int64
	refMs                                  int64 // QueryUnion live-tail grouping only
}

type bucketAcc struct {
	key        bucketKey
	requests   int64
	exact      fixedpoint.Uint128Pico
	estimated  fixedpoint.Uint128Pico
	unrec      fixedpoint.Uint128Pico
	unmetered  int64
	inTok      int64
	outTok     int64
	maxSettled int64
	maxID      string
}

func (b *bucketAcc) add(accuracy string, picos fixedpoint.Uint128Pico, inTok, outTok, settledAt int64, id string) error {
	b.requests++
	b.inTok += inTok
	b.outTok += outTok
	if settledAt > b.maxSettled || (settledAt == b.maxSettled && id > b.maxID) {
		b.maxSettled = settledAt
		b.maxID = id
	}
	var err error
	switch accuracy {
	case "EXACT", "ACTUAL":
		b.exact, err = b.exact.AddPersistable(picos)
	case "ESTIMATED":
		b.estimated, err = b.estimated.AddPersistable(picos)
	case "UNRECONCILED":
		b.unrec, err = b.unrec.AddPersistable(picos)
	case "UNMETERED_FLAGGED":
		b.unmetered++
	default:
		err = fmt.Errorf("rollup: unknown usage_accuracy %q", accuracy)
	}
	return err
}

func picoParts(p fixedpoint.Uint128Pico) (micros *int64, rem int64, overflowed bool) {
	m, r, ov := fixedpoint.SplitBigIntMicrosAndRem(p)
	if ov {
		return nil, 0, true
	}
	return &m, r, false
}

func (b *bucketAcc) toHourlyRow(now int64) HourlyRow {
	exactMicros, exactRem, ov1 := picoParts(b.exact)
	estMicros, estRem, ov2 := picoParts(b.estimated)
	unrecMicros, unrecRem, ov3 := picoParts(b.unrec)
	total, _ := b.exact.AddPersistable(b.estimated)
	total, _ = total.AddPersistable(b.unrec)
	totalMicros, _, ov4 := picoParts(total)
	row := HourlyRow{
		OrgID: b.key.orgID, ProjectID: b.key.projectID, EnvID: b.key.envID,
		VirtualKeyID: b.key.vkeyID, LogicalModelSlug: b.key.model,
		BucketStartMs: b.key.bucketStart, RequestCount: b.requests,
		UnmeteredRequestCount: b.unmetered, InputTokensSum: b.inTok, OutputTokensSum: b.outTok,
		UpdatedAtMs: now, BillingPeriodRefMs: b.key.refMs,
	}
	if exactMicros != nil {
		row.ExactMicroUSD = *exactMicros
	}
	if estMicros != nil {
		row.EstimatedMicroUSD = *estMicros
	}
	if unrecMicros != nil {
		row.UnreconciledMicroUSD = *unrecMicros
	}
	_ = exactRem
	_ = estRem
	_ = unrecRem
	_ = ov1
	_ = ov2
	_ = ov3
	_ = ov4
	_ = totalMicros
	row.ExactPicos = pad38(b.exact)
	row.EstimatedPicos = pad38(b.estimated)
	row.UnreconciledPicos = pad38(b.unrec)
	row.TotalPicos = pad38(total)
	return row
}

func pad38(p fixedpoint.Uint128Pico) string {
	s, err := p.FormatZeroPadded38()
	if err != nil {
		return p.String()
	}
	return s
}

// NewAggregatorWithDialect constructs an Aggregator on a
// caller-detected dialect (admin server reuse).
func NewAggregatorWithDialect(db *sql.DB, dialect port.Dialect, nowMsFn func() int64) (*Aggregator, error) {
	agg, err := NewAggregator(db, nowMsFn)
	if err != nil {
		return nil, err
	}
	agg.dialect = dialect
	return agg, nil
}

// AggregateHour idempotently recomputes all rollup buckets for the hour containing anyTimestampMs.
func (a *Aggregator) AggregateHour(ctx context.Context, anyTimestampMs int64) (int, error) {
	start := FloorHourMs(anyTimestampMs)
	return a.AggregateRange(ctx, start, start+HourMs)
}

// AggregateRange idempotently computes and upserts all hourly buckets intersecting [fromMs, toMs),
// advancing each processed org's watermark to the folded-through hour boundary.
func (a *Aggregator) AggregateRange(ctx context.Context, fromMs, toMs int64) (int, error) {
	return a.aggregateRange(ctx, fromMs, toMs, "")
}

// AggregateRangeForOrg folds only the authorized org (admin surface,
// SA-L2): a single-org BudgetWrite grant must not fold or advance
// watermarks for every tenant.
func (a *Aggregator) AggregateRangeForOrg(ctx context.Context, orgID string, fromMs, toMs int64) (int, error) {
	if strings.TrimSpace(orgID) == "" {
		return 0, errors.New("rollup: org_id required")
	}
	return a.aggregateRange(ctx, fromMs, toMs, orgID)
}

func (a *Aggregator) aggregateRange(ctx context.Context, fromMs, toMs int64, orgScope string) (int, error) {
	if fromMs < 0 || toMs <= fromMs {
		return 0, errors.New("rollup: invalid time window")
	}
	startBucket := FloorHourMs(fromMs)
	endExclusive := FloorHourMs(toMs-1) + HourMs
	now := a.nowMs()

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	foldScope := func(orgScope string) (int, string, int64, string, error) {
		if a.dialect == port.DialectPostgres {
			if err := port.SetOrgRLSTx(ctx, tx, a.dialect, orgScope); err != nil {
				return 0, "", 0, "", err
			}
		}
		var filterSQL string
		args := []any{startBucket, endExclusive}
		if orgScope != "" {
			filterSQL = ` AND org_id = ?`
			args = append(args, orgScope)
		}
		rows, qerr := tx.QueryContext(ctx, port.Rebind(a.dialect, `
			SELECT id, org_id, project_id, env_id, virtual_key_id,
			       COALESCE(NULLIF(TRIM(logical_model_slug), ''), 'unknown'),
			       settled_at_ms, usage_accuracy, total_cost_picos, total_cost_micros,
			       input_tokens, output_tokens
			FROM usage_settlements
			WHERE settled_at_ms >= ? AND settled_at_ms < ?`+filterSQL+`
			ORDER BY settled_at_ms ASC, id ASC`), args...)
		if qerr != nil {
			return 0, "", 0, "", qerr
		}
		buckets := map[bucketKey]*bucketAcc{}
		var order []bucketKey
		maxSettled := int64(0)
		maxID := ""
		for rows.Next() {
			var id, orgID, proj, env, vkey, model, accuracy string
			var settledAt, micros, inTok, outTok int64
			var rawPicos any
			if sErr := rows.Scan(&id, &orgID, &proj, &env, &vkey, &model, &settledAt, &accuracy, &rawPicos, &micros, &inTok, &outTok); sErr != nil {
				_ = rows.Close()
				return 0, "", 0, "", sErr
			}
			picos, pErr := SettlementPicos(rawPicos, micros)
			if pErr != nil {
				_ = rows.Close()
				return 0, "", 0, "", pErr
			}
			key := bucketKey{orgID: orgID, projectID: proj, envID: env, vkeyID: vkey, model: model, bucketStart: FloorHourMs(settledAt)}
			acc, ok := buckets[key]
			if !ok {
				acc = &bucketAcc{key: key}
				buckets[key] = acc
				order = append(order, key)
			}
			if aErr := acc.add(accuracy, picos, inTok, outTok, settledAt, id); aErr != nil {
				_ = rows.Close()
				return 0, "", 0, "", aErr
			}
			if settledAt > maxSettled || (settledAt == maxSettled && id > maxID) {
				maxSettled, maxID = settledAt, id
			}
		}
		if rerr := rows.Err(); rerr != nil {
			_ = rows.Close()
			return 0, "", 0, "", rerr
		}
		_ = rows.Close()
		sort.Slice(order, func(i, j int) bool {
			x, y := order[i], order[j]
			if x.bucketStart != y.bucketStart {
				return x.bucketStart < y.bucketStart
			}
			if x.orgID != y.orgID {
				return x.orgID < y.orgID
			}
			if x.projectID != y.projectID {
				return x.projectID < y.projectID
			}
			if x.envID != y.envID {
				return x.envID < y.envID
			}
			if x.vkeyID != y.vkeyID {
				return x.vkeyID < y.vkeyID
			}
			return x.model < y.model
		})
		upsertSQL := port.Rebind(a.dialect, `
			INSERT INTO usage_rollups_hourly (
				org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms,
				request_count, exact_picos, exact_micro_usd, exact_pico_rem,
				estimated_picos, estimated_micro_usd, estimated_pico_rem,
				unreconciled_picos, unreconciled_micro_usd, unreconciled_pico_rem,
				total_cost_picos, total_floor_micros, total_pico_rem, micros_projection_overflowed,
				unmetered_request_count, input_tokens_sum, output_tokens_sum, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms)
			DO UPDATE SET
				request_count = excluded.request_count,
				exact_picos = excluded.exact_picos, exact_micro_usd = excluded.exact_micro_usd, exact_pico_rem = excluded.exact_pico_rem,
				estimated_picos = excluded.estimated_picos, estimated_micro_usd = excluded.estimated_micro_usd, estimated_pico_rem = excluded.estimated_pico_rem,
				unreconciled_picos = excluded.unreconciled_picos, unreconciled_micro_usd = excluded.unreconciled_micro_usd, unreconciled_pico_rem = excluded.unreconciled_pico_rem,
				total_cost_picos = excluded.total_cost_picos, total_floor_micros = excluded.total_floor_micros,
				total_pico_rem = excluded.total_pico_rem, micros_projection_overflowed = excluded.micros_projection_overflowed,
				unmetered_request_count = excluded.unmetered_request_count,
				input_tokens_sum = excluded.input_tokens_sum, output_tokens_sum = excluded.output_tokens_sum,
				updated_at_ms = excluded.updated_at_ms`)
		for _, key := range order {
			r := buckets[key].toHourlyRow(now)
			if _, uErr := tx.ExecContext(ctx, upsertSQL,
				r.OrgID, r.ProjectID, r.EnvID, r.VirtualKeyID, r.LogicalModelSlug, r.BucketStartMs,
				r.RequestCount,
				r.ExactPicos, microArg(r.ExactPicos), picoRemArg(r.ExactPicos),
				r.EstimatedPicos, microArg(r.EstimatedPicos), picoRemArg(r.EstimatedPicos),
				r.UnreconciledPicos, microArg(r.UnreconciledPicos), picoRemArg(r.UnreconciledPicos),
				r.TotalPicos, microArg(r.TotalPicos), picoRemArg(r.TotalPicos), overflowArg(a.dialect, r.TotalPicos),
				r.UnmeteredRequestCount, r.InputTokensSum, r.OutputTokensSum, r.UpdatedAtMs,
			); uErr != nil {
				return 0, "", 0, "", uErr
			}
		}
		orgForWatermark := orgScope
		if orgForWatermark == "" && len(order) > 0 {
			orgForWatermark = order[0].orgID
		}
		return len(order), orgForWatermark, maxSettled, maxID, nil
	}

	// On SQLite one scope folds every org; watermarks are advanced per
	// org below from the folded buckets. On PostgreSQL FORCE RLS forces
	// a per-org fold (existing aggregator pattern).
	total := 0
	var foldedOrgs []string
	if orgScope != "" {
		n, _, _, _, aerr := foldScope(orgScope)
		if aerr != nil {
			return 0, aerr
		}
		total = n
		foldedOrgs = []string{orgScope}
	} else if a.dialect == port.DialectPostgres {
		orgIDs, lerr := port.ListOrgIDsTx(ctx, tx, a.dialect)
		if lerr != nil {
			return 0, lerr
		}
		for _, orgID := range orgIDs {
			n, _, _, _, aerr := foldScope(orgID)
			if aerr != nil {
				return 0, aerr
			}
			total += n
			foldedOrgs = append(foldedOrgs, orgID)
		}
	} else {
		n, orgID, _, _, aerr := foldScope("")
		if aerr != nil {
			return 0, aerr
		}
		total = n
		// Distinct orgs present in the folded buckets.
		seen := map[string]bool{}
		rows, qerr := tx.QueryContext(ctx, port.Rebind(a.dialect, `
			SELECT DISTINCT org_id FROM usage_rollups_hourly
			WHERE bucket_start_ms >= ? AND bucket_start_ms < ?`), startBucket, endExclusive)
		if qerr != nil {
			return 0, qerr
		}
		for rows.Next() {
			var o string
			if sErr := rows.Scan(&o); sErr != nil {
				_ = rows.Close()
				return 0, sErr
			}
			if !seen[o] {
				seen[o] = true
				foldedOrgs = append(foldedOrgs, o)
			}
		}
		if rerr := rows.Err(); rerr != nil {
			_ = rows.Close()
			return 0, rerr
		}
		_ = rows.Close()
		_ = orgID
	}
	// Role gate (recovery A): read current_user once per fold; only
	// policy-audience roles attempt watermark writes.
	watermarkWrites := true
	if a.dialect == port.DialectPostgres {
		cu, cuErr := currentUserTx(ctx, tx)
		if cuErr != nil {
			return 0, cuErr
		}
		watermarkWrites = watermarkRoleAllowed(cu)
	}
	for _, orgID := range foldedOrgs {
		if !watermarkWrites {
			break
		}
		// PG FORCE RLS: rollup_watermarks WITH CHECK requires
		// app.current_org_id = org_id per row; the fold loop leaves
		// the setting on the last org, so reset it per watermark.
		if err := port.SetOrgRLSTx(ctx, tx, a.dialect, orgID); err != nil {
			return 0, err
		}
		if err := enableWatermarkRLSContextTx(ctx, tx, a.dialect); err != nil {
			return 0, err
		}
		if err := upsertWatermarkTx(ctx, tx, a.dialect, orgID, endExclusive, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

func microArg(picos38 string) any {
	p, err := fixedpoint.ParseZeroPadded38(picos38)
	if err != nil {
		return nil
	}
	m, _, ov := fixedpoint.SplitBigIntMicrosAndRem(p)
	if ov {
		return nil
	}
	return m
}

func picoRemArg(picos38 string) int64 {
	p, err := fixedpoint.ParseZeroPadded38(picos38)
	if err != nil {
		return 0
	}
	_, r, ov := fixedpoint.SplitBigIntMicrosAndRem(p)
	if ov {
		return 0
	}
	return r
}

func overflowArg(dialect port.Dialect, picos38 string) any {
	p, err := fixedpoint.ParseZeroPadded38(picos38)
	if err != nil {
		if dialect == port.DialectPostgres {
			return true
		}
		return 1
	}
	_, _, ov := fixedpoint.SplitBigIntMicrosAndRem(p)
	if dialect == port.DialectPostgres {
		return ov
	}
	if ov {
		return 1
	}
	return 0
}

// watermarkUpsertSQL is dialect-branched: PostgreSQL has no
// two-argument MAX() (that is GREATEST); SQLite accepts MAX(a, b) (C1).
func watermarkUpsertSQL(dialect port.Dialect) string {
	fn := "MAX"
	if dialect == port.DialectPostgres {
		fn = "GREATEST"
	}
	return `
		INSERT INTO rollup_watermarks (org_id, pipeline_name, last_settled_at_ms, last_settlement_id, dirty_since_ms, updated_at_ms)
		VALUES (?, ?, ?, '', NULL, ?)
		ON CONFLICT (org_id, pipeline_name) DO UPDATE SET
			last_settled_at_ms = ` + fn + `(rollup_watermarks.last_settled_at_ms, excluded.last_settled_at_ms),
			dirty_since_ms = NULL,
			updated_at_ms = excluded.updated_at_ms`
}

// watermarkRLSContextSQL grants watermark access to both policy
// audiences (Stage 2 PG16 FORCE RLS proof on the final head).
// audiences on PostgreSQL: tenant_isolation (TO cp/dp app roles,
// org_id = app.current_org_id) and migrator_maintenance (TO
// tanpopo_migrator, app.migration_tx = 'on'). Unlike
// usage_rollups_hourly (PUBLIC tenant policy), rollup_watermarks has
// no PUBLIC policy, so a migrator-role connection (PG16 e2e direct
// exercises) needs the tx-local migration flag while tenant-role
// production connections are governed by the org setting alone.
// Permissive policies OR together; setting both is safe for either role.
func watermarkRLSContextSQL(dialect port.Dialect) string {
	if dialect == port.DialectPostgres {
		return "SELECT set_config('app.migration_tx', 'on', true)"
	}
	return ""
}

// watermarkRoleAllowed reports whether the PostgreSQL current_user
// is in a rollup_watermarks policy audience (0011: tenant_isolation TO
// tanpopo_dp_app/tanpopo_cp_tenant_app, migrator_maintenance TO
// tanpopo_migrator). The legacy tanpopo_app role (Stage 2 test DSN)
// is in neither audience and holds no grant, so watermark writes are
// skipped for it (Tech Lead ruling 01a2a45a, recovery A): QueryUnion
// then falls back to the full live settlement tail with zero drift.
// Authorized-role failures still propagate fail-closed — this gate
// never swallows a write error. Residual:
// TPIMP0072-RES-WATERMARK-LEGACY-ROLE.
func watermarkRoleAllowed(currentUser string) bool {
	switch currentUser {
	case "tanpopo_dp_app", "tanpopo_cp_tenant_app", "tanpopo_migrator":
		return true
	}
	return false
}

func currentUserTx(ctx context.Context, tx *sql.Tx) (string, error) {
	var user string
	if err := tx.QueryRowContext(ctx, "SELECT current_user").Scan(&user); err != nil {
		return "", err
	}
	return user, nil
}

func enableWatermarkRLSContextTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect) error {
	q := watermarkRLSContextSQL(dialect)
	if q == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, q)
	return err
}

func upsertWatermarkTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, orgID string, foldedThroughMs, now int64) error {
	_, err := tx.ExecContext(ctx, port.Rebind(dialect, watermarkUpsertSQL(dialect)),
		orgID, WatermarkPipeline, foldedThroughMs, now)
	return err
}

// Watermark returns the org's rollup watermark, if one exists.
func (a *Aggregator) Watermark(ctx context.Context, orgID string) (WatermarkRow, bool, error) {
	if strings.TrimSpace(orgID) == "" {
		return WatermarkRow{}, false, errors.New("rollup: org_id required")
	}
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return WatermarkRow{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, a.dialect, orgID); err != nil {
		return WatermarkRow{}, false, err
	}
	if err := enableWatermarkRLSContextTx(ctx, tx, a.dialect); err != nil {
		return WatermarkRow{}, false, err
	}
	var wm WatermarkRow
	var dirty sql.NullInt64
	err = tx.QueryRowContext(ctx, port.Rebind(a.dialect, `
		SELECT org_id, pipeline_name, last_settled_at_ms, last_settlement_id, dirty_since_ms, updated_at_ms
		FROM rollup_watermarks WHERE org_id = ? AND pipeline_name = ?`), orgID, WatermarkPipeline).
		Scan(&wm.OrgID, &wm.PipelineName, &wm.LastSettledAtMs, &wm.LastSettlementID, &dirty, &wm.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return WatermarkRow{}, false, nil
	}
	if err != nil {
		return WatermarkRow{}, false, err
	}
	if dirty.Valid {
		v := dirty.Int64
		wm.DirtySinceMs = &v
	}
	return wm, true, nil
}

// QueryOrgRollups lists aggregated hourly rollups for orgID over [fromMs, toMs).
func (a *Aggregator) QueryOrgRollups(ctx context.Context, orgID string, fromMs, toMs int64) ([]HourlyRow, error) {
	if strings.TrimSpace(orgID) == "" || fromMs < 0 || toMs <= fromMs {
		return nil, errors.New("rollup: invalid query arguments")
	}
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, a.dialect, orgID); err != nil {
		return nil, err
	}
	rows, err := a.queryRollupRowsTx(ctx, tx, orgID, FloorHourMs(fromMs), toMs, 0, false)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (a *Aggregator) queryRollupRowsTx(ctx context.Context, tx *sql.Tx, orgID string, fromBucket, toMs, beforeBucket int64, hasBefore bool) ([]HourlyRow, error) {
	q := `
		SELECT org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms,
		       request_count, exact_micro_usd, estimated_micro_usd, unmetered_request_count,
		       input_tokens_sum, output_tokens_sum, updated_at_ms,
		       exact_picos, estimated_picos, unreconciled_picos, unreconciled_micro_usd, total_cost_picos
		FROM usage_rollups_hourly
		WHERE org_id = ? AND bucket_start_ms >= ? AND bucket_start_ms < ?`
	args := []any{orgID, fromBucket, toMs}
	if hasBefore {
		q += ` AND bucket_start_ms < ?`
		args = append(args, beforeBucket)
	}
	q += ` ORDER BY bucket_start_ms ASC, project_id ASC, virtual_key_id ASC, logical_model_slug ASC`
	rows, err := tx.QueryContext(ctx, port.Rebind(a.dialect, q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HourlyRow
	for rows.Next() {
		var r HourlyRow
		var exactP, estP, unrecP, totalP any
		var unrecMicros sql.NullInt64
		if sErr := rows.Scan(
			&r.OrgID, &r.ProjectID, &r.EnvID, &r.VirtualKeyID, &r.LogicalModelSlug, &r.BucketStartMs,
			&r.RequestCount, &r.ExactMicroUSD, &r.EstimatedMicroUSD, &r.UnmeteredRequestCount,
			&r.InputTokensSum, &r.OutputTokensSum, &r.UpdatedAtMs,
			&exactP, &estP, &unrecP, &unrecMicros, &totalP,
		); sErr != nil {
			return nil, sErr
		}
		r.ExactPicos = picoString(exactP, r.ExactMicroUSD)
		r.EstimatedPicos = picoString(estP, r.EstimatedMicroUSD)
		if unrecMicros.Valid {
			r.UnreconciledMicroUSD = unrecMicros.Int64
		}
		r.UnreconciledPicos = picoString(unrecP, r.UnreconciledMicroUSD)
		r.TotalPicos = picoString(totalP, r.ExactMicroUSD+r.EstimatedMicroUSD+r.UnreconciledMicroUSD)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func picoString(raw any, microsFallback int64) string {
	var s string
	switch v := raw.(type) {
	case nil:
		s = ""
	case string:
		s = strings.TrimSpace(v)
	case []byte:
		s = strings.TrimSpace(string(v))
	default:
		s = strings.TrimSpace(fmt.Sprint(v))
	}
	if s == "" {
		p, err := fixedpoint.FromUint64(uint64(max64(microsFallback, 0))).MulU64(fixedpoint.PicosPerMicro)
		if err != nil {
			return pad38(fixedpoint.Uint128Pico{})
		}
		return pad38(p)
	}
	parse := fixedpoint.ParseDecimalStr
	if len(s) == 38 {
		parse = fixedpoint.ParseZeroPadded38
	}
	p, err := parse(s)
	if err != nil {
		return s
	}
	return pad38(p)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// QueryUnion returns hourly rows for [fromMs, toMs) as the union of folded
// usage_rollups_hourly buckets (fully below the org watermark) and the
// post-watermark live settlement tail, grouped identically so totals have
// zero pico drift. tzName resolves each row's effective
// billing_period_ref_ms (monthly period of the bucket/reservation stamp).
func (a *Aggregator) QueryUnion(ctx context.Context, orgID string, fromMs, toMs int64, tzName string) ([]HourlyRow, error) {
	if strings.TrimSpace(orgID) == "" || fromMs < 0 || toMs <= fromMs {
		return nil, errors.New("rollup: invalid query arguments")
	}
	loc, err := LoadBillingTimezone(tzName)
	if err != nil {
		return nil, err
	}
	_ = loc
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, a.dialect, orgID); err != nil {
		return nil, err
	}
	if err := enableWatermarkRLSContextTx(ctx, tx, a.dialect); err != nil {
		return nil, err
	}
	var boundary int64
	var wmVal int64
	werr := tx.QueryRowContext(ctx, port.Rebind(a.dialect, `
		SELECT last_settled_at_ms FROM rollup_watermarks WHERE org_id = ? AND pipeline_name = ?`),
		orgID, WatermarkPipeline).Scan(&wmVal)
	if werr == nil {
		boundary = wmVal
	} else if !errors.Is(werr, sql.ErrNoRows) {
		return nil, werr
	}
	fromBucket := FloorHourMs(fromMs)
	var out []HourlyRow
	if boundary > fromBucket {
		folded, ferr := a.queryRollupRowsTx(ctx, tx, orgID, fromBucket, toMs, boundary, true)
		if ferr != nil {
			return nil, ferr
		}
		for i := range folded {
			ref, rerr := BillingPeriodRefMs(tzName, 0, folded[i].BucketStartMs, PeriodMonthly)
			if rerr != nil {
				return nil, rerr
			}
			folded[i].BillingPeriodRefMs = ref
			out = append(out, folded[i])
		}
	}
	liveFrom := fromMs
	if boundary > liveFrom {
		liveFrom = boundary
	}
	if liveFrom < toMs {
		live, lerr := a.liveTailTx(ctx, tx, orgID, liveFrom, toMs, tzName)
		if lerr != nil {
			return nil, lerr
		}
		out = append(out, live...)
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.BucketStartMs != y.BucketStartMs {
			return x.BucketStartMs < y.BucketStartMs
		}
		if x.ProjectID != y.ProjectID {
			return x.ProjectID < y.ProjectID
		}
		if x.VirtualKeyID != y.VirtualKeyID {
			return x.VirtualKeyID < y.VirtualKeyID
		}
		if x.LogicalModelSlug != y.LogicalModelSlug {
			return x.LogicalModelSlug < y.LogicalModelSlug
		}
		return x.BillingPeriodRefMs < y.BillingPeriodRefMs
	})
	return out, nil
}

func (a *Aggregator) liveTailTx(ctx context.Context, tx *sql.Tx, orgID string, fromMs, toMs int64, tzName string) ([]HourlyRow, error) {
	rows, err := tx.QueryContext(ctx, port.Rebind(a.dialect, `
		SELECT id, project_id, env_id, virtual_key_id,
		       COALESCE(NULLIF(TRIM(logical_model_slug), ''), 'unknown'),
		       settled_at_ms, billing_period_ref_ms, usage_accuracy,
		       total_cost_picos, total_cost_micros, input_tokens, output_tokens
		FROM usage_settlements
		WHERE org_id = ? AND settled_at_ms >= ? AND settled_at_ms < ?
		ORDER BY settled_at_ms ASC, id ASC`), orgID, fromMs, toMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	buckets := map[bucketKey]*bucketAcc{}
	var order []bucketKey
	for rows.Next() {
		var id, proj, env, vkey, model, accuracy string
		var settledAt, stampRef, micros, inTok, outTok int64
		var rawPicos any
		if sErr := rows.Scan(&id, &proj, &env, &vkey, &model, &settledAt, &stampRef, &accuracy, &rawPicos, &micros, &inTok, &outTok); sErr != nil {
			return nil, sErr
		}
		picos, pErr := SettlementPicos(rawPicos, micros)
		if pErr != nil {
			return nil, pErr
		}
		ref := stampRef
		if ref == 0 {
			derived, dErr := BillingPeriodRefMs(tzName, 0, settledAt, PeriodMonthly)
			if dErr != nil {
				return nil, dErr
			}
			ref = derived
		}
		key := bucketKey{orgID: orgID, projectID: proj, envID: env, vkeyID: vkey, model: model, bucketStart: FloorHourMs(settledAt), refMs: ref}
		acc, ok := buckets[key]
		if !ok {
			acc = &bucketAcc{key: key}
			buckets[key] = acc
			order = append(order, key)
		}
		if aErr := acc.add(accuracy, picos, inTok, outTok, settledAt, id); aErr != nil {
			return nil, aErr
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]HourlyRow, 0, len(order))
	for _, key := range order {
		out = append(out, buckets[key].toHourlyRow(0))
	}
	return out, nil
}

// FloorHourMs truncates tsMs down to the containing UTC hour boundary.
func FloorHourMs(tsMs int64) int64 {
	if tsMs <= 0 {
		return 0
	}
	return (tsMs / HourMs) * HourMs
}
