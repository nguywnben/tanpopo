// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package reconcile

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/nguywnben/tanpopo/internal/finops/rollup"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ErrMissingCostCenter rejects FOCUS exports whose rows lack the
// mandatory cost_center tag (HTTP 400 missing_cost_center_tag, AC-041-03).
var ErrMissingCostCenter = errors.New("reconcile: missing_cost_center_tag")

// FocusQuery scopes one FOCUS 1.1 chargeback export. ProjectIDs, when
// non-empty, restricts rows to the actor's authorized projects (the
// handler enforces this from the session binding, mirroring the legacy
// chargeback query). Zero From/To bounds mean unbounded.
type FocusQuery struct {
	OrgID                  string
	FromMs                 int64
	ToMs                   int64
	ProjectIDs             []string
	CostCenter             string
	PlatformFeeBps         *int64
	AllowMissingCostCenter bool
	BillingTimezone        string
}

// FocusRow is one FOCUS 1.1 export row. Rows are keyed by
// virtual_key_id (never collapsed on a shared display name, DEF-077)
// and include leaf executions only (BRULE-020). The money identity
// provider_cost + platform_fee == total_billed holds in picos by
// construction: provider = total - fee per settlement, summed per row.
type FocusRow struct {
	DateUTC            string
	ProjectID          string
	EnvID              string
	VirtualKeyID       string
	VirtualKeyName     string
	VirtualKeyPrefix   string
	ModelSlug          string
	CostCenter         string
	BillingPeriodRefMs int64
	RequestCount       int64
	PlatformFeeBps     int64
	ProviderCostPicos  string
	PlatformFeePicos   string
	TotalBilledPicos   string
}

type focusKey struct {
	date    string
	project string
	env     string
	vkey    string
	model   string
	costCtr string
	refMs   int64
	feeBps  int64
}

type focusAcc struct {
	key      focusKey
	requests int64
	provider fixedpoint.Uint128Pico
	fee      fixedpoint.Uint128Pico
	total    fixedpoint.Uint128Pico
}

// FocusRows aggregates leaf settlements in scope into FOCUS rows grouped
// by (UTC date, project, env, virtual key, model, cost center, effective
// billing period ref, effective fee bps). Effective billing ref is the
// reservation stamp when present, else the monthly period start of the
// settled instant in BillingTimezone (default UTC).
func (s *Service) FocusRows(ctx context.Context, q FocusQuery) ([]FocusRow, error) {
	if strings.TrimSpace(q.OrgID) == "" {
		return nil, ErrInvalidInput
	}
	if q.PlatformFeeBps != nil && (*q.PlatformFeeBps < 0 || *q.PlatformFeeBps > 10000) {
		return nil, fmt.Errorf("%w: platform_fee_bps must be 0..10000", ErrInvalidInput)
	}
	tzName := q.BillingTimezone
	if strings.TrimSpace(tzName) == "" {
		tzName = "UTC"
	}
	if _, err := rollup.LoadBillingTimezone(tzName); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, q.OrgID); err != nil {
		return nil, err
	}
	where := []string{`org_id = ?`, leafPredicate(s.dialect)}
	args := []any{q.OrgID}
	if q.FromMs > 0 {
		where = append(where, `settled_at_ms >= ?`)
		args = append(args, q.FromMs)
	}
	if q.ToMs > 0 {
		where = append(where, `settled_at_ms < ?`)
		args = append(args, q.ToMs)
	}
	if len(q.ProjectIDs) > 0 {
		where = append(where, `project_id IN (`+strings.Repeat("?,", len(q.ProjectIDs)-1)+`?)`)
		for _, pid := range q.ProjectIDs {
			args = append(args, pid)
		}
	}
	if strings.TrimSpace(q.CostCenter) != "" {
		where = append(where, `cost_center = ?`)
		args = append(args, q.CostCenter)
	}
	query := `
		SELECT project_id, env_id, virtual_key_id,
		       COALESCE(NULLIF(TRIM(logical_model_slug), ''), 'unknown'),
		       COALESCE(cost_center, ''), billing_period_ref_ms, settled_at_ms,
		       platform_fee_bps, total_cost_picos, total_cost_micros
		FROM usage_settlements
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY settled_at_ms ASC, id ASC`
	rows, qErr := tx.QueryContext(ctx, port.Rebind(s.dialect, query), args...)
	if qErr != nil {
		return nil, qErr
	}
	defer rows.Close()
	accs := map[focusKey]*focusAcc{}
	var order []focusKey
	for rows.Next() {
		var proj, env, vkey, model, costCenter string
		var stampRef, settledAt, feeBps, micros int64
		var rawPicos any
		if sErr := rows.Scan(&proj, &env, &vkey, &model, &costCenter, &stampRef, &settledAt, &feeBps, &rawPicos, &micros); sErr != nil {
			return nil, sErr
		}
		if !q.AllowMissingCostCenter && strings.TrimSpace(costCenter) == "" {
			return nil, ErrMissingCostCenter
		}
		picos, pErr := rollup.SettlementPicos(rawPicos, micros)
		if pErr != nil {
			return nil, pErr
		}
		effectiveBps := feeBps
		if q.PlatformFeeBps != nil {
			effectiveBps = *q.PlatformFeeBps
		}
		if effectiveBps < 0 || effectiveBps > 10000 {
			return nil, fmt.Errorf("%w: stored platform_fee_bps out of range", ErrInvalidInput)
		}
		fee, fErr := fixedpoint.MulDivU128ByU64HalfEven(picos, uint64(effectiveBps), 10000)
		if fErr != nil {
			return nil, fErr
		}
		provider, sErr := picos.Sub(fee)
		if sErr != nil {
			return nil, sErr
		}
		ref := stampRef
		if ref == 0 {
			derived, dErr := rollup.BillingPeriodRefMs(tzName, 0, settledAt, rollup.PeriodMonthly)
			if dErr != nil {
				return nil, dErr
			}
			ref = derived
		}
		key := focusKey{
			date:    time.UnixMilli(settledAt).UTC().Format("2006-01-02"),
			project: proj, env: env, vkey: vkey, model: model,
			costCtr: costCenter, refMs: ref, feeBps: effectiveBps,
		}
		acc, ok := accs[key]
		if !ok {
			acc = &focusAcc{key: key}
			accs[key] = acc
			order = append(order, key)
		}
		acc.requests++
		var aErr error
		acc.provider, aErr = acc.provider.AddPersistable(provider)
		if aErr != nil {
			return nil, aErr
		}
		acc.fee, aErr = acc.fee.AddPersistable(fee)
		if aErr != nil {
			return nil, aErr
		}
		acc.total, aErr = acc.total.AddPersistable(picos)
		if aErr != nil {
			return nil, aErr
		}
	}
	if rErr := rows.Err(); rErr != nil {
		return nil, rErr
	}
	_ = rows.Close()

	// Resolve virtual-key display names/prefixes in one pass. Rows stay
	// keyed by virtual_key_id even when names collide (DEF-077).
	names := map[string]string{}
	prefixes := map[string]string{}
	if len(accs) > 0 {
		vrows, vErr := tx.QueryContext(ctx, port.Rebind(s.dialect, `
			SELECT id, COALESCE(name, ''), COALESCE(key_prefix, '')
			FROM virtual_keys WHERE org_id = ?`), q.OrgID)
		if vErr != nil {
			return nil, vErr
		}
		defer vrows.Close()
		for vrows.Next() {
			var id, name, prefix string
			if sErr := vrows.Scan(&id, &name, &prefix); sErr != nil {
				return nil, sErr
			}
			names[id] = name
			prefixes[id] = prefix
		}
		if vErr := vrows.Err(); vErr != nil {
			return nil, vErr
		}
		_ = vrows.Close()
	}

	sort.Slice(order, func(i, j int) bool {
		x, y := order[i], order[j]
		if x.date != y.date {
			return x.date < y.date
		}
		if x.project != y.project {
			return x.project < y.project
		}
		if x.vkey != y.vkey {
			return x.vkey < y.vkey
		}
		if x.model != y.model {
			return x.model < y.model
		}
		if x.costCtr != y.costCtr {
			return x.costCtr < y.costCtr
		}
		if x.refMs != y.refMs {
			return x.refMs < y.refMs
		}
		return x.feeBps < y.feeBps
	})
	out := make([]FocusRow, 0, len(order))
	for _, key := range order {
		acc := accs[key]
		out = append(out, FocusRow{
			DateUTC: key.date, ProjectID: key.project, EnvID: key.env,
			VirtualKeyID: key.vkey, VirtualKeyName: names[key.vkey], VirtualKeyPrefix: prefixes[key.vkey],
			ModelSlug: key.model, CostCenter: key.costCtr, BillingPeriodRefMs: key.refMs,
			RequestCount: acc.requests, PlatformFeeBps: key.feeBps,
			ProviderCostPicos: pad38(acc.provider), PlatformFeePicos: pad38(acc.fee),
			TotalBilledPicos: pad38(acc.total),
		})
	}
	return out, nil
}

// FocusCSVHeader is the Tanpopo FOCUS 1.1 export column profile.
var FocusCSVHeader = []string{
	"x_TanpopoVirtualKeyId", "x_TanpopoVirtualKeyPrefix", "x_TanpopoVirtualKeyName",
	"ProjectId", "EnvId", "LogicalModelSlug", "CostCenter", "BillingPeriodRefMs",
	"UsageDateUtc", "RequestCount", "PlatformFeeBps",
	"ProviderCostPicos", "PlatformFeePicos", "TotalBilledPicos",
}

// SanitizeFocusCell neutralizes spreadsheet formula injection in string
// cells (leading =, +, -, @, tab, CR, including after whitespace).
func SanitizeFocusCell(raw string) string {
	if raw == "" {
		return ""
	}
	trimmed := strings.TrimLeftFunc(raw, unicode.IsSpace)
	check := raw
	if len(trimmed) > 0 {
		if isFormulaLead(trimmed[0]) || isFormulaLead(raw[0]) {
			return "'" + check
		}
		return raw
	}
	if isFormulaLead(raw[0]) {
		return "'" + raw
	}
	return raw
}

func isFormulaLead(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	}
	return false
}

// WriteFocusCSV streams rows as FOCUS 1.1 CSV with formula neutralization.
func WriteFocusCSV(rows []FocusRow, w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(FocusCSVHeader); err != nil {
		return err
	}
	for _, r := range rows {
		rec := []string{
			SanitizeFocusCell(r.VirtualKeyID), SanitizeFocusCell(r.VirtualKeyPrefix),
			SanitizeFocusCell(r.VirtualKeyName), SanitizeFocusCell(r.ProjectID),
			SanitizeFocusCell(r.EnvID), SanitizeFocusCell(r.ModelSlug),
			SanitizeFocusCell(r.CostCenter), fmt.Sprint(r.BillingPeriodRefMs),
			r.DateUTC, fmt.Sprint(r.RequestCount), fmt.Sprint(r.PlatformFeeBps),
			r.ProviderCostPicos, r.PlatformFeePicos, r.TotalBilledPicos,
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

type focusJSONLRow struct {
	VirtualKeyID       string `json:"x_TanpopoVirtualKeyId"`
	VirtualKeyPrefix   string `json:"x_TanpopoVirtualKeyPrefix"`
	VirtualKeyName     string `json:"x_TanpopoVirtualKeyName"`
	ProjectID          string `json:"ProjectId"`
	EnvID              string `json:"EnvId"`
	ModelSlug          string `json:"LogicalModelSlug"`
	CostCenter         string `json:"CostCenter"`
	BillingPeriodRefMs int64  `json:"BillingPeriodRefMs"`
	UsageDateUTC       string `json:"UsageDateUtc"`
	RequestCount       int64  `json:"RequestCount"`
	PlatformFeeBps     int64  `json:"PlatformFeeBps"`
	ProviderCostPicos  string `json:"ProviderCostPicos"`
	PlatformFeePicos   string `json:"PlatformFeePicos"`
	TotalBilledPicos   string `json:"TotalBilledPicos"`
}

// WriteFocusJSONL streams rows as FOCUS 1.1 JSON Lines.
func WriteFocusJSONL(rows []FocusRow, w io.Writer) error {
	enc := json.NewEncoder(w)
	for _, r := range rows {
		if err := enc.Encode(focusJSONLRow{
			VirtualKeyID: r.VirtualKeyID, VirtualKeyPrefix: r.VirtualKeyPrefix,
			VirtualKeyName: r.VirtualKeyName, ProjectID: r.ProjectID, EnvID: r.EnvID,
			ModelSlug: r.ModelSlug, CostCenter: r.CostCenter,
			BillingPeriodRefMs: r.BillingPeriodRefMs, UsageDateUTC: r.DateUTC,
			RequestCount: r.RequestCount, PlatformFeeBps: r.PlatformFeeBps,
			ProviderCostPicos: r.ProviderCostPicos, PlatformFeePicos: r.PlatformFeePicos,
			TotalBilledPicos: r.TotalBilledPicos,
		}); err != nil {
			return err
		}
	}
	return nil
}
