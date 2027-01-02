// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package rollup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// preMintHorizonMs is the T-1h pre-mint window: upcoming period ledgers
// are minted when the current period ends within one hour (FEAT-039).
const preMintHorizonMs int64 = 3_600_000

type ledgerRow0072 struct {
	id            string
	billingTZ     string
	scopeType     string
	scopeID       string
	periodKind    string
	periodStartMs int64
	periodEndMs   int64
	hardLimit     int64
	settledExact  int64
	settledEst    int64
	thresholds    string
}

// EnsureNextPeriodLedgers pre-mints the upcoming period ledger for every
// org ledger whose period ends within the T-1h horizon (and kinds that
// roll over), propagating negative carryover: the source period's excess
// settled spend over its hard limit opens the next period as
// negative_carryover_micros. Idempotent under concurrent HA workers via
// the (org_id, scope_type, scope_id, period_kind, period_start_ms)
// unique constraint — exactly one row is minted (AC-039-03).
func (a *Aggregator) EnsureNextPeriodLedgers(ctx context.Context, orgID, tzName string, nowMs int64) (int, error) {
	if strings.TrimSpace(orgID) == "" || nowMs < 0 {
		return 0, errors.New("rollup: invalid rollover arguments")
	}
	if _, err := LoadBillingTimezone(tzName); err != nil {
		return 0, err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, a.dialect, orgID); err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, port.Rebind(a.dialect, `
		SELECT id, COALESCE(billing_timezone, ''), scope_type, scope_id, period_kind, period_start_ms, period_end_ms,
		       hard_limit_micros, settled_exact_micros, settled_estimated_micros,
		       soft_alert_thresholds_pct_json
		FROM budget_ledgers
		WHERE org_id = ? AND period_end_ms > period_start_ms
		  AND period_end_ms <= ? AND period_kind IN (?, ?, ?, ?)
		ORDER BY period_end_ms ASC, id ASC`),
		orgID, nowMs+preMintHorizonMs,
		PeriodDaily, PeriodWeekly, PeriodMonthly, PeriodQuarterly)
	if err != nil {
		return 0, err
	}
	var sources []ledgerRow0072
	for rows.Next() {
		var l ledgerRow0072
		if sErr := rows.Scan(&l.id, &l.billingTZ, &l.scopeType, &l.scopeID, &l.periodKind, &l.periodStartMs, &l.periodEndMs,
			&l.hardLimit, &l.settledExact, &l.settledEst, &l.thresholds); sErr != nil {
			_ = rows.Close()
			return 0, sErr
		}
		sources = append(sources, l)
	}
	if rerr := rows.Err(); rerr != nil {
		_ = rows.Close()
		return 0, rerr
	}
	_ = rows.Close()

	minted := 0
	for _, src := range sources {
		// Prefer the ledger's own stored billing timezone; the caller
		// parameter is only a fallback for legacy rows.
		ledgerTZ := tzName
		if strings.TrimSpace(src.billingTZ) != "" {
			ledgerTZ = src.billingTZ
		}
		nextStart := src.periodEndMs
		_, nextEnd, wErr := PeriodWindowInTZ(ledgerTZ, nextStart+1, src.periodKind)
		if wErr != nil {
			return 0, wErr
		}
		if nextEnd <= nextStart {
			return 0, fmt.Errorf("rollup: next period window [%d,%d) is empty", nextStart, nextEnd)
		}
		// Align the minted window to the source boundary: the next
		// period starts exactly when the source ends.
		carryover := int64(0)
		if total := src.settledExact + src.settledEst; total > src.hardLimit {
			carryover = total - src.hardLimit
		}
		hardPicos, pErr := fixedpoint.FromUint64(uint64(src.hardLimit)).MulU64(fixedpoint.PicosPerMicro)
		if pErr != nil {
			return 0, pErr
		}
		carryPicos, cErr := fixedpoint.FromUint64(uint64(carryover)).MulU64(fixedpoint.PicosPerMicro)
		if cErr != nil {
			return 0, cErr
		}
		thresholds := src.thresholds
		if strings.TrimSpace(thresholds) == "" {
			thresholds = "[50,80,100]"
		}
		var raw []int
		if jErr := json.Unmarshal([]byte(thresholds), &raw); jErr != nil {
			thresholds = "[50,80,100]"
		}
		idSum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%d", orgID, src.scopeType, src.scopeID, src.periodKind, nextStart)))
		newID := "bdg_" + hex.EncodeToString(idSum[:])[:24]
		var insertSQL string
		if a.dialect == port.DialectPostgres {
			insertSQL = `
				INSERT INTO budget_ledgers (
					id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms,
					billing_timezone, hard_limit_picos, hard_limit_micros, negative_carryover_picos,
					negative_carryover_micros, soft_alert_thresholds_pct_json, created_at_ms, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (org_id, scope_type, scope_id, period_kind, period_start_ms) DO NOTHING`
		} else {
			insertSQL = `
				INSERT OR IGNORE INTO budget_ledgers (
					id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms,
					billing_timezone, hard_limit_picos, hard_limit_micros, negative_carryover_picos,
					negative_carryover_micros, soft_alert_thresholds_pct_json, created_at_ms, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		}
		res, iErr := tx.ExecContext(ctx, port.Rebind(a.dialect, insertSQL),
			newID, orgID, src.scopeType, src.scopeID, src.periodKind, nextStart, nextEnd,
			ledgerTZ, pad38(hardPicos), src.hardLimit, pad38(carryPicos),
			carryover, thresholds, nowMs, nowMs)
		if iErr != nil {
			return 0, fmt.Errorf("rollup: mint next period ledger: %w", iErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			minted++
		}
	}
	if err := tx.Commit(); err != nil {
		// A concurrent worker may have committed the same mint between
		// our SELECT and INSERT on PostgreSQL; the unique constraint
		// keeps the outcome idempotent, but a serialization failure
		// still surfaces so the caller can retry the sweep.
		if errors.Is(err, sql.ErrTxDone) {
			return minted, nil
		}
		return 0, err
	}
	return minted, nil
}
