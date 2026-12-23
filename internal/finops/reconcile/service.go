// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package reconcile implements DOM-06 Part 2 out-of-band vendor invoice
// reconciliation (FEAT-043, TP-IMP-0072): offline CSV/CUR/FOCUS imports
// produce signed Int128Pico variance lines against gateway settlements
// without ever mutating usage_settlements (BRULE-017).
package reconcile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/rollup"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Reconciliation states (invoice_reconciliation_imports.state and
// invoice_variance_lines.reconciliation_state CHECK constraints).
const (
	StateProvisional            = "PROVISIONAL"
	StateInvoiceReconciled      = "INVOICE_RECONCILED"
	StateInvoiceVarianceFlagged = "INVOICE_VARIANCE_FLAGGED"

	MaturityProvisional24H = "PROVISIONAL_24H"
	MaturityFinalMature    = "FINAL_MATURE"
)

var (
	// ErrMalformedInvoice rejects unparseable vendor files (HTTP 400
	// malformed_invoice_file at the admin surface).
	ErrMalformedInvoice = errors.New("reconcile: malformed invoice file")
	// ErrInvalidInput rejects invalid import/seal arguments.
	ErrInvalidInput = errors.New("reconcile: invalid input")
	// ErrNotFound indicates the requested row does not exist in the org.
	ErrNotFound = errors.New("reconcile: not found")
	// ErrInvoiceImportConflict rejects re-declaring identical source
	// bytes under a different vendor kind or invoice period (SA-L3).
	ErrInvoiceImportConflict = errors.New("reconcile: invoice_import_conflict")
)

// Service computes invoice variance over an org-scoped DB handle.
type Service struct {
	db      *sql.DB
	dialect port.Dialect
	nowMs   func() int64
}

// NewServiceWithDialect constructs a Service on a caller-detected
// dialect (admin server reuse; avoids a per-request DetectDialect probe).
func NewServiceWithDialect(db *sql.DB, dialect port.Dialect, nowMsFn func() int64) (*Service, error) {
	svc, err := NewService(db, nowMsFn)
	if err != nil {
		return nil, err
	}
	svc.dialect = dialect
	return svc, nil
}

// NewService constructs a reconciliation Service.
func NewService(db *sql.DB, nowMsFn func() int64) (*Service, error) {
	if db == nil {
		return nil, errors.New("reconcile: nil *sql.DB")
	}
	if nowMsFn == nil {
		nowMsFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{db: db, dialect: port.DetectDialect(context.Background(), db), nowMs: nowMsFn}, nil
}

// leafPredicate is the dialect-correct is_leaf_execution filter: the
// column is BOOLEAN on PostgreSQL and INTEGER on SQLite (C2).
func leafPredicate(dialect port.Dialect) string {
	if dialect == port.DialectPostgres {
		return "is_leaf_execution = TRUE"
	}
	return "is_leaf_execution = 1"
}

// VendorLine is one parsed vendor invoice row (per model and UTC date).
type VendorLine struct {
	ModelSlug         string
	DateUTC           string
	VendorBilledPicos fixedpoint.Uint128Pico
}

// ParseVendorCSV parses the offline vendor invoice CSV profile:
//
//	logical_model_slug,usage_date_utc,vendor_billed_picos   (38-digit or decimal picos)
//	logical_model_slug,usage_date_utc,vendor_billed_micros  (integer micros, x1e6)
//
// Exactly one billed column must be present. Rows are validated strictly:
// non-empty model, YYYY-MM-DD date, non-negative amounts.
func ParseVendorCSV(src []byte) ([]VendorLine, error) {
	if len(src) == 0 {
		return nil, fmt.Errorf("%w: empty source", ErrMalformedInvoice)
	}
	r := csv.NewReader(strings.NewReader(string(src)))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedInvoice, err)
	}
	if len(records) < 1 {
		return nil, fmt.Errorf("%w: missing header", ErrMalformedInvoice)
	}
	header := records[0]
	col := map[string]int{}
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	modelIdx, okModel := col["logical_model_slug"]
	dateIdx, okDate := col["usage_date_utc"]
	picosIdx, hasPicos := col["vendor_billed_picos"]
	microsIdx, hasMicros := col["vendor_billed_micros"]
	if !okModel || !okDate || hasPicos == hasMicros {
		return nil, fmt.Errorf("%w: header must carry logical_model_slug, usage_date_utc and exactly one of vendor_billed_picos/vendor_billed_micros", ErrMalformedInvoice)
	}
	var out []VendorLine
	for rowNo, rec := range records[1:] {
		if len(rec) == 0 || (len(rec) == 1 && strings.TrimSpace(rec[0]) == "") {
			continue
		}
		get := func(idx int) string {
			if idx >= len(rec) {
				return ""
			}
			return strings.TrimSpace(rec[idx])
		}
		model := get(modelIdx)
		date := get(dateIdx)
		if model == "" || len(model) > 128 {
			return nil, fmt.Errorf("%w: row %d: logical_model_slug required (<=128)", ErrMalformedInvoice, rowNo+2)
		}
		if _, derr := time.Parse("2006-01-02", date); derr != nil || len(date) != 10 {
			return nil, fmt.Errorf("%w: row %d: usage_date_utc must be YYYY-MM-DD", ErrMalformedInvoice, rowNo+2)
		}
		var picos fixedpoint.Uint128Pico
		if hasPicos {
			raw := get(picosIdx)
			parse := fixedpoint.ParseDecimalStr
			if len(raw) == 38 {
				parse = fixedpoint.ParseZeroPadded38
			}
			p, perr := parse(raw)
			if perr != nil {
				return nil, fmt.Errorf("%w: row %d: vendor_billed_picos invalid: %v", ErrMalformedInvoice, rowNo+2, perr)
			}
			picos = p
		} else {
			micros, merr := strconv.ParseInt(get(microsIdx), 10, 64)
			if merr != nil || micros < 0 {
				return nil, fmt.Errorf("%w: row %d: vendor_billed_micros must be a non-negative integer", ErrMalformedInvoice, rowNo+2)
			}
			p, perr := fixedpoint.FromUint64(uint64(micros)).MulU64(fixedpoint.PicosPerMicro)
			if perr != nil {
				return nil, fmt.Errorf("%w: row %d: %v", ErrMalformedInvoice, rowNo+2, perr)
			}
			picos = p
		}
		out = append(out, VendorLine{ModelSlug: model, DateUTC: date, VendorBilledPicos: picos})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no data rows", ErrMalformedInvoice)
	}
	return out, nil
}

// ComputeVariance returns the signed vendor-minus-gateway variance and its
// basis-point magnitude relative to gateway spend (truncated toward zero).
// Zero gateway with zero vendor is canonical +0; zero gateway with vendor
// spend reports +10000 bps (100% unproxied).
func ComputeVariance(gateway, vendor fixedpoint.Uint128Pico) (fixedpoint.Int128Pico, int64) {
	variance := fixedpoint.NewInt128Pico(false, fixedpoint.Uint128Pico{})
	if vendor.Cmp(gateway) >= 0 {
		diff, err := vendor.Sub(gateway)
		if err == nil {
			variance = fixedpoint.NewInt128Pico(false, diff)
		}
	} else {
		diff, err := gateway.Sub(vendor)
		if err == nil {
			variance = fixedpoint.NewInt128Pico(true, diff)
		}
	}
	if variance.Mag.IsZero() {
		variance = fixedpoint.NewInt128Pico(false, fixedpoint.Uint128Pico{})
		return variance, 0
	}
	if gateway.IsZero() {
		return variance, 10000
	}
	// bps via big integers on the pico magnitudes (ratio only; money
	// stays in fixedpoint). Truncation toward zero matches int64 division.
	mag := new(big.Int)
	mag.SetString(variance.Mag.String(), 10)
	gw := new(big.Int)
	gw.SetString(gateway.String(), 10)
	mag.Mul(mag, big.NewInt(10000))
	bps := new(big.Int).Quo(mag, gw).Int64()
	if variance.Neg {
		bps = -bps
	}
	return variance, bps
}

// ImportRequest specifies one offline vendor invoice import.
type ImportRequest struct {
	OrgID         string
	VendorKind    string
	PeriodStartMs int64
	PeriodEndMs   int64
	// MaturityWindow is PROVISIONAL_24H or FINAL_MATURE. FINAL_MATURE
	// imports still keep per-line PROVISIONAL state for dates inside
	// the T+24h lag window (AC-043-02).
	MaturityWindow string
	SourceCSV      []byte
	PrincipalID    string
}

// Import is one invoice_reconciliation_imports row plus line counts.
type Import struct {
	ID                         string
	OrgID                      string
	VendorKind                 string
	PeriodStartMs              int64
	PeriodEndMs                int64
	MaturityWindow             string
	SourceSHA256               string
	VendorTotalPicos           string
	VendorTotalFloorMicros     *int64
	GatewayTotalPicos          string
	GatewayTotalFloorMicros    *int64
	MicrosProjectionOverflowed bool
	VarianceLineCount          int
	FlaggedLineCount           int
	State                      string
	ImportedByPrincipalID      string
	CreatedAtMs                int64
}

// VarianceLine is one invoice_variance_lines row.
type VarianceLine struct {
	ID                  string
	OrgID               string
	ImportID            string
	ConnectionID        string
	ModelSlug           string
	DateUTC             string
	GatewaySettledPicos string
	VendorBilledPicos   string
	VarianceIsNegative  bool
	VariancePicosMag    string
	VariancePicos       fixedpoint.Int128Pico
	VarianceBps         int64
	State               string
	CreatedAtMs         int64
}

func pad38(p fixedpoint.Uint128Pico) string {
	s, err := p.FormatZeroPadded38()
	if err != nil {
		return p.String()
	}
	return s
}

func floorMicros(p fixedpoint.Uint128Pico) (*int64, bool) {
	m, _, ov := fixedpoint.SplitBigIntMicrosAndRem(p)
	if ov {
		return nil, true
	}
	return &m, false
}

func deterministicID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return prefix + hex.EncodeToString(sum[:])[:24]
}

type modelDateKey struct{ model, date string }

// ImportInvoice parses the vendor source, computes per-model/date signed
// variance against gateway settlements (leaf executions only, never
// mutating them), and persists the import plus variance lines atomically.
// Re-uploading the identical source for the org returns the existing
// import (dedupe on source_sha256).
func (s *Service) ImportInvoice(ctx context.Context, req ImportRequest) (*Import, error) {
	if strings.TrimSpace(req.OrgID) == "" || strings.TrimSpace(req.VendorKind) == "" ||
		strings.TrimSpace(req.PrincipalID) == "" || req.PeriodEndMs <= req.PeriodStartMs ||
		req.PeriodStartMs < 0 {
		return nil, ErrInvalidInput
	}
	maturity := strings.ToUpper(strings.TrimSpace(req.MaturityWindow))
	if maturity != MaturityProvisional24H && maturity != MaturityFinalMature {
		return nil, fmt.Errorf("%w: maturity_window must be PROVISIONAL_24H or FINAL_MATURE", ErrInvalidInput)
	}
	vendorLines, err := ParseVendorCSV(req.SourceCSV)
	if err != nil {
		return nil, err
	}
	// R2: vendor rows dated outside the declared invoice period would
	// inflate vendor totals against a windowed gateway total; reject.
	for _, l := range vendorLines {
		dayStart, _ := time.Parse("2006-01-02", l.DateUTC)
		dayMs := dayStart.UnixMilli()
		if dayMs < req.PeriodStartMs || dayMs >= req.PeriodEndMs {
			return nil, fmt.Errorf("%w: usage_date_utc %s outside invoice period", ErrMalformedInvoice, l.DateUTC)
		}
	}
	sourceSum := sha256.Sum256(req.SourceCSV)
	sourceSHA := hex.EncodeToString(sourceSum[:])
	now := s.nowMs()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, req.OrgID); err != nil {
		return nil, err
	}
	// Dedupe on (org, source_sha256).
	var existingID string
	dErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT id FROM invoice_reconciliation_imports WHERE org_id = ? AND source_sha256 = ?`),
		req.OrgID, sourceSHA).Scan(&existingID)
	if dErr == nil {
		imp, lErr := s.loadImportTx(ctx, tx, req.OrgID, existingID)
		if lErr != nil {
			return nil, lErr
		}
		if imp.VendorKind != req.VendorKind || imp.PeriodStartMs != req.PeriodStartMs || imp.PeriodEndMs != req.PeriodEndMs {
			return nil, ErrInvoiceImportConflict
		}
		if cErr := tx.Commit(); cErr != nil {
			return nil, cErr
		}
		return imp, nil
	}
	if !errors.Is(dErr, sql.ErrNoRows) {
		return nil, dErr
	}

	// Gateway settled per model/UTC-date over leaf executions.
	gatewayByKey := map[modelDateKey]fixedpoint.Uint128Pico{}
	rows, qErr := tx.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT COALESCE(NULLIF(TRIM(logical_model_slug), ''), 'unknown'), settled_at_ms, total_cost_picos, total_cost_micros
		FROM usage_settlements
		WHERE org_id = ? AND settled_at_ms >= ? AND settled_at_ms < ? AND `+leafPredicate(s.dialect)+`
		ORDER BY settled_at_ms ASC`), req.OrgID, req.PeriodStartMs, req.PeriodEndMs)
	if qErr != nil {
		return nil, qErr
	}
	for rows.Next() {
		var model string
		var settledAt, micros int64
		var rawPicos any
		if sErr := rows.Scan(&model, &settledAt, &rawPicos, &micros); sErr != nil {
			_ = rows.Close()
			return nil, sErr
		}
		picos, pErr := rollup.SettlementPicos(rawPicos, micros)
		if pErr != nil {
			_ = rows.Close()
			return nil, pErr
		}
		date := time.UnixMilli(settledAt).UTC().Format("2006-01-02")
		key := modelDateKey{model, date}
		sum, aErr := gatewayByKey[key].AddPersistable(picos)
		if aErr != nil {
			_ = rows.Close()
			return nil, aErr
		}
		gatewayByKey[key] = sum
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, rErr
	}
	_ = rows.Close()

	vendorByKey := map[modelDateKey]fixedpoint.Uint128Pico{}
	vendorTotal := fixedpoint.Uint128Pico{}
	for _, l := range vendorLines {
		key := modelDateKey{l.ModelSlug, l.DateUTC}
		sum, aErr := vendorByKey[key].AddPersistable(l.VendorBilledPicos)
		if aErr != nil {
			return nil, aErr
		}
		vendorByKey[key] = sum
		sumTotal, tErr := vendorTotal.AddPersistable(l.VendorBilledPicos)
		if tErr != nil {
			return nil, tErr
		}
		vendorTotal = sumTotal
	}
	keysSet := map[modelDateKey]bool{}
	for k := range gatewayByKey {
		keysSet[k] = true
	}
	for k := range vendorByKey {
		keysSet[k] = true
	}
	keys := make([]modelDateKey, 0, len(keysSet))
	for k := range keysSet {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].date != keys[j].date {
			return keys[i].date < keys[j].date
		}
		return keys[i].model < keys[j].model
	})

	gatewayTotal := fixedpoint.Uint128Pico{}
	for _, gw := range gatewayByKey {
		sum, aErr := gatewayTotal.AddPersistable(gw)
		if aErr != nil {
			return nil, aErr
		}
		gatewayTotal = sum
	}

	importID := deterministicID("ire_", req.OrgID, sourceSHA)
	type lineVal struct {
		key      modelDateKey
		gateway  fixedpoint.Uint128Pico
		vendor   fixedpoint.Uint128Pico
		variance fixedpoint.Int128Pico
		bps      int64
		state    string
	}
	var lines []lineVal
	flagged := 0
	anyProvisional := false
	for _, key := range keys {
		gw := gatewayByKey[key]
		ven := vendorByKey[key]
		variance, bps := ComputeVariance(gw, ven)
		// Provisional lag window: the usage date has not yet had its
		// full T+24h to mature (AC-043-02), or the import itself is a
		// provisional-window import whose period has not reached T+48h.
		dateStart, _ := time.Parse("2006-01-02", key.date)
		provisional := now < dateStart.AddDate(0, 0, 1).UnixMilli()+24*time.Hour.Milliseconds()
		if maturity == MaturityProvisional24H && now < req.PeriodEndMs+48*time.Hour.Milliseconds() {
			// Whole-import provisional window: still mature individual
			// dates older than 24h when the vendor declared FINAL is
			// false; a PROVISIONAL_24H declaration keeps every line
			// provisional until final maturity.
			provisional = true
		}
		state := ""
		switch {
		case provisional:
			state = StateProvisional
			anyProvisional = true
		case variance.Mag.IsZero():
			state = StateInvoiceReconciled
		default:
			state = StateInvoiceVarianceFlagged
			flagged++
		}
		lines = append(lines, lineVal{key: key, gateway: gw, vendor: ven, variance: variance, bps: bps, state: state})
	}
	importState := StateInvoiceReconciled
	switch {
	case flagged > 0:
		importState = StateInvoiceVarianceFlagged
	case anyProvisional:
		importState = StateProvisional
	}
	vendorFloor, vOv := floorMicros(vendorTotal)
	gatewayFloor, gOv := floorMicros(gatewayTotal)
	overflowed := vOv || gOv

	if _, iErr := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO invoice_reconciliation_imports (
			id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window,
			source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos,
			gateway_total_floor_micros, micros_projection_overflowed, variance_line_count, flagged_line_count,
			state, imported_by_principal_id, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		importID, req.OrgID, req.VendorKind, req.PeriodStartMs, req.PeriodEndMs, maturity,
		sourceSHA, pad38(vendorTotal), vendorFloor, pad38(gatewayTotal), gatewayFloor,
		boolArg(s.dialect, overflowed), len(lines), flagged, importState, req.PrincipalID, now); iErr != nil {
		return nil, iErr
	}
	for _, l := range lines {
		lineID := deterministicID("ivr_", importID, l.key.model, l.key.date)
		if _, iErr := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO invoice_variance_lines (
				id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc,
				gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag,
				variance_bps, reconciliation_state, created_at_ms
			) VALUES (?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			lineID, req.OrgID, importID, l.key.model, l.key.date,
			pad38(l.gateway), pad38(l.vendor), boolArg(s.dialect, l.variance.Neg), pad38(l.variance.Mag),
			l.bps, l.state, now); iErr != nil {
			return nil, iErr
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Import{
		ID: importID, OrgID: req.OrgID, VendorKind: req.VendorKind,
		PeriodStartMs: req.PeriodStartMs, PeriodEndMs: req.PeriodEndMs, MaturityWindow: maturity,
		SourceSHA256: sourceSHA, VendorTotalPicos: pad38(vendorTotal), VendorTotalFloorMicros: vendorFloor,
		GatewayTotalPicos: pad38(gatewayTotal), GatewayTotalFloorMicros: gatewayFloor,
		MicrosProjectionOverflowed: overflowed, VarianceLineCount: len(lines), FlaggedLineCount: flagged,
		State: importState, ImportedByPrincipalID: req.PrincipalID, CreatedAtMs: now,
	}, nil
}

func boolArg(dialect port.Dialect, b bool) any {
	if dialect == port.DialectPostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

func (s *Service) loadImportTx(ctx context.Context, tx *sql.Tx, orgID, importID string) (*Import, error) {
	var imp Import
	var vFloor, gFloor sql.NullInt64
	var ov any
	err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window,
		       source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos,
		       gateway_total_floor_micros, micros_projection_overflowed, variance_line_count, flagged_line_count,
		       state, imported_by_principal_id, created_at_ms
		FROM invoice_reconciliation_imports WHERE org_id = ? AND id = ?`), orgID, importID).
		Scan(&imp.ID, &imp.OrgID, &imp.VendorKind, &imp.PeriodStartMs, &imp.PeriodEndMs, &imp.MaturityWindow,
			&imp.SourceSHA256, &imp.VendorTotalPicos, &vFloor, &imp.GatewayTotalPicos,
			&gFloor, &ov, &imp.VarianceLineCount, &imp.FlaggedLineCount,
			&imp.State, &imp.ImportedByPrincipalID, &imp.CreatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	imp.VendorTotalPicos = normalizePicoString(imp.VendorTotalPicos)
	imp.GatewayTotalPicos = normalizePicoString(imp.GatewayTotalPicos)
	if vFloor.Valid {
		v := vFloor.Int64
		imp.VendorTotalFloorMicros = &v
	}
	if gFloor.Valid {
		v := gFloor.Int64
		imp.GatewayTotalFloorMicros = &v
	}
	imp.MicrosProjectionOverflowed = truthy(ov)
	return &imp, nil
}

func normalizePicoString(s string) string {
	s = strings.TrimSpace(s)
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

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case []byte:
		return string(x) == "t" || string(x) == "true" || string(x) == "1"
	case string:
		return x == "t" || x == "true" || x == "1"
	default:
		return false
	}
}

// ListVariances returns variance lines for an import (optionally filtered
// by reconciliation state), newest date first capped by limit/offset.
func (s *Service) ListVariances(ctx context.Context, orgID, importID, state string, limit, offset int) ([]VarianceLine, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, ErrInvalidInput
	}
	if limit < 1 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	q := `
		SELECT id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc,
		       gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag,
		       variance_bps, reconciliation_state, created_at_ms
		FROM invoice_variance_lines WHERE org_id = ?`
	args := []any{orgID}
	if strings.TrimSpace(importID) != "" {
		q += ` AND import_id = ?`
		args = append(args, importID)
	}
	if strings.TrimSpace(state) != "" {
		q += ` AND reconciliation_state = ?`
		args = append(args, state)
	}
	q += ` ORDER BY usage_date_utc DESC, logical_model_slug ASC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, qErr := tx.QueryContext(ctx, port.Rebind(s.dialect, q), args...)
	if qErr != nil {
		return nil, qErr
	}
	defer rows.Close()
	out := []VarianceLine{}
	for rows.Next() {
		var l VarianceLine
		var neg any
		if sErr := rows.Scan(&l.ID, &l.OrgID, &l.ImportID, &l.ConnectionID, &l.ModelSlug, &l.DateUTC,
			&l.GatewaySettledPicos, &l.VendorBilledPicos, &neg, &l.VariancePicosMag,
			&l.VarianceBps, &l.State, &l.CreatedAtMs); sErr != nil {
			return nil, sErr
		}
		l.GatewaySettledPicos = normalizePicoString(l.GatewaySettledPicos)
		l.VendorBilledPicos = normalizePicoString(l.VendorBilledPicos)
		l.VariancePicosMag = normalizePicoString(l.VariancePicosMag)
		l.VarianceIsNegative = truthy(neg)
		if mag, pErr := fixedpoint.ParseZeroPadded38(l.VariancePicosMag); pErr == nil {
			l.VariancePicos = fixedpoint.NewInt128Pico(l.VarianceIsNegative, mag)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
