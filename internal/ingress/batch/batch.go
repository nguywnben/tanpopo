// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package batch implements asynchronous /v1/batches and
// /v1/messages/batches with durable BATCH_ESCROW (TP-IMP-0081, FEAT-125,
// DOM-21, LC-06, ADR-CAND-08/22/25).
//
// Creation law: the input file must be READY (in-boundary DLP complete),
// every JSONL item is re-validated pre-dispatch (0 external bytes on
// violation), the rate-card version is frozen (BRULE-006), and a durable
// budget_escrows BATCH_ESCROW row is acquired before the job queues —
// escrows are exempt from the 90s interactive hold reaper so multi-hour
// jobs survive pod restarts (AC-125-01).
//
// Settlement law (BRULE-018): terminal transitions settle 100% of
// incurred billable work (succeeded + billed-failed + continued
// post-cancel items) exactly once via settled_at_ms CAS; escrow returns
// only for verifiably unexecuted items, and post-dispatch unknown usage
// books conservative UNRECONCILED exposure — never zero.
package batch

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Scope is the authenticated tenant context for one request.
type Scope struct {
	OrgID        string
	ProjectID    string
	EnvID        string
	VirtualKeyID string
}

func (s Scope) stagingScope() staging.Scope {
	return staging.Scope{OrgID: s.OrgID, ProjectID: s.ProjectID}
}

// Authenticator mirrors the files-broker auth port.
type Authenticator interface {
	Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)

func (f AuthenticatorFunc) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool) {
	return f(w, r, routePath)
}

// Pricer estimates escrow holds and prices actual usage at a frozen
// rate-card version. Production wiring uses SnapshotPricer.
type Pricer interface {
	EstimateItem(ctx context.Context, scope Scope, model string, itemBody []byte) (rateCardVersionID, connectionID string, picos fixedpoint.Uint128Pico, err error)
	// ItemCost prices actual usage; usedFallback reports any dimension
	// priced at a fallback service tier (Finalize books ESTIMATED).
	ItemCost(ctx context.Context, scope Scope, rateCardVersionID, model string, usage Usage) (fixedpoint.Uint128Pico, bool, error)
}

// Usage is per-item metered token counts reported by the worker.
type Usage struct {
	InputTokens     int64
	OutputTokens    int64
	ReasoningTokens int64
}

// TextScanner re-validates one JSONL item pre-dispatch (BRULE-026).
type TextScanner interface {
	ScanText(ctx context.Context, data []byte) error
}

// Dispatcher submits a claimed job upstream through the blind credential
// broker. Nil means jobs queue durably without dispatch (no provider
// Batch client is wired); settlement APIs remain fully functional.
type Dispatcher interface {
	Dispatch(ctx context.Context, job JobSnapshot) (upstreamBatchID string, err error)
}

// JobSnapshot is the worker-facing view of a claimed job.
type JobSnapshot struct {
	Job   *JobRecord
	Items []*ItemRecord
}

var (
	ErrInvalidInput         = errors.New("batch: invalid input")
	ErrNotFound             = errors.New("batch: batch job not found")
	ErrFileNotReady         = errors.New("batch: input file not ready")
	ErrItemDLPBlocked       = errors.New("batch: item failed pre-dispatch DLP re-validation")
	ErrRateCardUnresolved   = errors.New("batch: rate card version unresolved")
	ErrLedgerUnresolved     = errors.New("batch: no active budget ledger in scope")
	ErrEscrowBudgetExceeded = errors.New("batch: escrow exceeds budget headroom")
	ErrIncompleteOutcomes   = errors.New("batch: outcomes must cover every item exactly once")
	ErrInvalidState         = errors.New("batch: invalid state transition")
	ErrNoDispatcher         = errors.New("batch: no upstream dispatcher wired")
	ErrNoJobAvailable       = errors.New("batch: no queued job available")
	ErrConnectionUnresolved = errors.New("batch: pinned connection unresolved")
	ErrFinalizeConflict     = errors.New("batch: finalize conflict with concurrent settlement")
)

// Dialect values (batch_jobs.dialect CHECK).
const (
	DialectOpenAI    = "OPENAI_BATCH"
	DialectAnthropic = "ANTHROPIC_BATCH"
	DialectGemini    = "GEMINI_BATCH"
	DialectResponses = "RESPONSES_BACKGROUND"
)

// State values (LC-06).
const (
	StateValidating = "VALIDATING"
	StateQueued     = "QUEUED"
	StateInProgress = "IN_PROGRESS"
	StateCancelling = "CANCELLING"
	StateFinalizing = "FINALIZING"
	StateCompleted  = "COMPLETED"
	StateFailed     = "FAILED"
	StateCancelled  = "CANCELLED"
	StateExpired    = "EXPIRED"
)

// Item outcome values (batch_job_items.execution_outcome CHECK).
const (
	OutcomePending             = "PENDING"
	OutcomeSucceeded           = "SUCCEEDED"
	OutcomeFailedBilled        = "FAILED_BILLED"
	OutcomeFailedUnexecuted    = "FAILED_UNEXECUTED"
	OutcomeCancelledUnexecuted = "CANCELLED_UNEXECUTED"
	OutcomeContinuedPostCancel = "CONTINUED_POST_CANCEL"
)

// CompletionWindow24h is the only frozen completion window (target
// BatchCreateRequest enum).
const CompletionWindow24h = "24h"
const completionWindowMs int64 = 24 * 60 * 60 * 1000

const (
	defaultMaxItems   = 100_000
	maxJSONLLineBytes = 1 << 20
)

// JobRecord mirrors one batch_jobs row (tenant-visible fields).
type JobRecord struct {
	ID                 string
	OrgID              string
	ProjectID          string
	Dialect            string
	Endpoint           string // create-time only (no DDL column; reloads derive dialect default)
	PinnedConnectionID string
	InputFileID        string
	OutputFileID       string
	ErrorFileID        string
	UpstreamBatchID    string
	EscrowID           string
	RateCardVersionID  string
	EscrowedPicos      fixedpoint.Uint128Pico
	SettledPicos       fixedpoint.Uint128Pico
	SettlementState    string
	TotalItems         int64
	SucceededItems     int64
	BilledFailedItems  int64
	UnexecutedItems    int64
	State              string
	CompletionWindowMs int64
	ExpiresAtMs        int64
	CreatedAtMs        int64
	SettledAtMs        int64
	HasSettledAt       bool
}

// ItemRecord mirrors one batch_job_items row.
type ItemRecord struct {
	BatchID          string
	CustomID         string
	LineIndex        int64
	ExecutionOutcome string
	InputTokens      int64
	OutputTokens     int64
	ReasoningTokens  int64
	ItemCostPicos    fixedpoint.Uint128Pico
	Model            string // worker-side only (re-read from staged file)
}

// CreateRequest is POST /v1/batches (and /v1/messages/batches) input.
type CreateRequest struct {
	InputFileID        string
	Endpoint           string
	CompletionWindow   string
	PinnedConnectionID string
}

// ItemOutcome is one worker-reported terminal item result.
type ItemOutcome struct {
	LineIndex       int64
	CustomID        string
	Outcome         string
	InputTokens     int64
	OutputTokens    int64
	ReasoningTokens int64
	UsageKnown      bool
	UsageEstimated  bool
}

// Service owns batch_jobs/batch_job_items lifecycle over the same
// dual-engine DB as the ledger and staging stores.
type Service struct {
	DB       *sql.DB
	Dialect  port.Dialect
	Ledger   *ledger.Service
	Staging  *staging.Store
	Pricer   Pricer
	Scanner  TextScanner
	Audit    port.AuditSink
	NowMs    func() int64
	MaxItems int
	MintID   func(prefix string) (string, error)
}

func NewService(svc Service) (*Service, error) {
	if svc.DB == nil || svc.Ledger == nil || svc.Staging == nil {
		return nil, fmt.Errorf("%w: DB, Ledger and Staging are required", ErrInvalidInput)
	}
	if svc.Pricer == nil {
		return nil, fmt.Errorf("%w: Pricer is required", ErrInvalidInput)
	}
	if svc.Dialect == "" {
		svc.Dialect = port.DetectDialect(context.Background(), svc.DB)
	}
	if svc.NowMs == nil {
		svc.NowMs = func() int64 { return time.Now().UnixMilli() }
	}
	if svc.MaxItems <= 0 {
		svc.MaxItems = defaultMaxItems
	}
	if svc.MintID == nil {
		svc.MintID = idgen.New
	}
	return &svc, nil
}

func (s *Service) now() int64 { return s.NowMs() }

func (s *Service) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("batch: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect(), orgID); err != nil {
		return fmt.Errorf("batch: set org RLS context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("batch: commit tx: %w", err)
	}
	return nil
}

func (s *Service) dialect() port.Dialect {
	if s.Dialect == "" {
		return port.DialectSQLite
	}
	return s.Dialect
}

func (s *Service) q(text string) string { return port.Rebind(s.dialect(), text) }

func (s *Service) picoArg() string {
	if s.dialect() == port.DialectPostgres {
		return "?::numeric"
	}
	return "?"
}

func picoSplitOf(p fixedpoint.Uint128Pico) (string, int64, int64, error) {
	if err := p.ValidateRowMicrosBacked(); err != nil {
		return "", 0, 0, err
	}
	text, err := p.FormatZeroPadded38()
	if err != nil {
		return "", 0, 0, err
	}
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return "", 0, 0, fmt.Errorf("%w: pico value exceeds micros backing", ErrInvalidInput)
	}
	return text, micros, rem, nil
}

func validateScope(scope Scope) error {
	if !staging.ValidScopeID(scope.OrgID) || !staging.ValidScopeID(scope.ProjectID) || !staging.ValidScopeID(scope.EnvID) {
		return fmt.Errorf("%w: invalid tenant scope", ErrInvalidInput)
	}
	if scope.VirtualKeyID != "" && !staging.ValidScopeID(scope.VirtualKeyID) {
		return fmt.Errorf("%w: invalid virtual key id", ErrInvalidInput)
	}
	return nil
}

type parsedItem struct {
	LineIndex int64
	CustomID  string
	Model     string
	Raw       []byte
}

// readItems streams the staged JSONL input, extracting (custom_id,
// model) per line under the line/item caps and invoking onItem per item
// (Raw is valid only during the callback, so callers never retain the
// whole file in memory). No item bytes egress here. Returns the item
// count.
func (s *Service) readItems(ctx context.Context, scope Scope, fileID string, onItem func(parsedItem) error) (int64, error) {
	rc, _, err := s.Staging.OpenPlaintext(ctx, scope.stagingScope(), fileID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	br := bufio.NewReaderSize(rc, 64*1024)
	seen := map[string]bool{}
	var idx int64
	for {
		// Bounded line accumulation (SA M2): ReadSlice fragments are
		// accumulated only up to the 1 MiB line cap, so an oversized
		// line fails fast without unbounded allocation.
		var line []byte
		var rerr error
		for {
			frag, ferr := br.ReadSlice('\n')
			// +2 allows the trailing CRLF; the exact 1 MiB cap is
			// enforced on the trimmed line below (inspector parity).
			if int64(len(line)+len(frag)) > maxJSONLLineBytes+2 {
				return 0, fmt.Errorf("%w: JSONL line exceeds 1 MiB cap", ErrInvalidInput)
			}
			line = append(line, frag...)
			rerr = ferr
			if ferr != bufio.ErrBufferFull {
				break
			}
		}
		trimmed := strings.TrimRight(string(line), "\r\n")
		if trimmed != "" {
			if int64(len(trimmed)) > maxJSONLLineBytes {
				return 0, fmt.Errorf("%w: JSONL line exceeds 1 MiB cap", ErrInvalidInput)
			}
			if idx >= int64(s.MaxItems) {
				return 0, fmt.Errorf("%w: batch item count exceeds cap", ErrInvalidInput)
			}
			var obj map[string]json.RawMessage
			if jerr := json.Unmarshal([]byte(trimmed), &obj); jerr != nil {
				return 0, fmt.Errorf("%w: item %d is not a JSON object", ErrInvalidInput, idx)
			}
			var customID, model string
			if raw, ok := obj["custom_id"]; ok {
				_ = json.Unmarshal(raw, &customID)
			}
			customID = strings.TrimSpace(customID)
			if customID == "" || len(customID) > 128 {
				return 0, fmt.Errorf("%w: item %d missing valid custom_id", ErrInvalidInput, idx)
			}
			if seen[customID] {
				return 0, fmt.Errorf("%w: duplicate custom_id %q", ErrInvalidInput, customID)
			}
			seen[customID] = true
			model = extractModel(obj)
			if model == "" {
				return 0, fmt.Errorf("%w: item %d missing model", ErrInvalidInput, idx)
			}
			if onItem != nil {
				if cerr := onItem(parsedItem{LineIndex: idx, CustomID: customID, Model: model, Raw: []byte(trimmed)}); cerr != nil {
					return 0, cerr
				}
			}
			idx++
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return 0, rerr
		}
	}
	if idx == 0 {
		return 0, fmt.Errorf("%w: batch input has no items", ErrInvalidInput)
	}
	return idx, nil
}

func extractModel(obj map[string]json.RawMessage) string {
	getStr := func(m map[string]json.RawMessage, key string) string {
		if raw, ok := m[key]; ok {
			var v string
			if json.Unmarshal(raw, &v) == nil {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if v := getStr(obj, "model"); v != "" {
		return v
	}
	for _, nestedKey := range []string{"body", "params"} {
		raw, ok := obj[nestedKey]
		if !ok {
			continue
		}
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) == nil {
			if v := getStr(nested, "model"); v != "" {
				return v
			}
		}
	}
	return ""
}

const jobCols = `id, org_id, project_id, dialect, pinned_connection_id,
	input_file_id, output_file_id, error_file_id, upstream_batch_id,
	escrow_id, rate_card_version_id, escrowed_picos, escrowed_micros,
	escrowed_pico_rem, settled_picos, settled_micros, settled_pico_rem,
	settlement_state, total_items, succeeded_items, billed_failed_items,
	unexecuted_items, state, completion_window_ms, expires_at_ms,
	created_at_ms, settled_at_ms`

func (s *Service) picoText(col string) string {
	if s.dialect() == port.DialectPostgres {
		return col + "::text"
	}
	return col
}

func (s *Service) parsePicoText(txt string) (fixedpoint.Uint128Pico, error) {
	txt = strings.TrimSpace(txt)
	if len(txt) == 38 {
		return fixedpoint.ParseZeroPadded38(txt)
	}
	return fixedpoint.ParseDecimalStr(txt)
}

// scanJobRowPicos scans one batch_jobs row including pico columns.
func (s *Service) scanJobRowPicos(row interface{ Scan(dest ...any) error }) (*JobRecord, error) {
	var j JobRecord
	var inFile, outFile, errFile, upstream sql.NullString
	var settledAt sql.NullInt64
	var escText, setText string
	err := row.Scan(
		&j.ID, &j.OrgID, &j.ProjectID, &j.Dialect, &j.PinnedConnectionID,
		&inFile, &outFile, &errFile, &upstream,
		&j.EscrowID, &j.RateCardVersionID, &escText, new(int64), new(int64),
		&setText, new(int64), new(int64),
		&j.SettlementState, &j.TotalItems, &j.SucceededItems, &j.BilledFailedItems,
		&j.UnexecutedItems, &j.State, &j.CompletionWindowMs, &j.ExpiresAtMs,
		&j.CreatedAtMs, &settledAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if inFile.Valid {
		j.InputFileID = inFile.String
	}
	if outFile.Valid {
		j.OutputFileID = outFile.String
	}
	if errFile.Valid {
		j.ErrorFileID = errFile.String
	}
	if upstream.Valid {
		j.UpstreamBatchID = upstream.String
	}
	if settledAt.Valid {
		j.SettledAtMs = settledAt.Int64
		j.HasSettledAt = true
	}
	var perr error
	if j.EscrowedPicos, perr = s.parsePicoText(escText); perr != nil {
		return nil, perr
	}
	if j.SettledPicos, perr = s.parsePicoText(setText); perr != nil {
		return nil, perr
	}
	return &j, nil
}

func (s *Service) jobSelectCols() string {
	return strings.Replace(strings.Replace(jobCols, "escrowed_picos", s.picoText("escrowed_picos"), 1), "settled_picos", s.picoText("settled_picos"), 1)
}

func (s *Service) loadJobTx(ctx context.Context, tx *sql.Tx, scope Scope, batchID string) (*JobRecord, error) {
	q := s.q(`SELECT ` + s.jobSelectCols() + ` FROM batch_jobs WHERE org_id = ? AND project_id = ? AND id = ?`)
	return s.scanJobRowPicos(tx.QueryRowContext(ctx, q, scope.OrgID, scope.ProjectID, batchID))
}

func (s *Service) loadJob(ctx context.Context, scope Scope, batchID string) (*JobRecord, error) {
	var out *JobRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		j, lerr := s.loadJobTx(ctx, tx, scope, batchID)
		if lerr != nil {
			return lerr
		}
		out = j
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) loadItemsTx(ctx context.Context, tx *sql.Tx, scope Scope, batchID string) ([]*ItemRecord, error) {
	q := s.q(`SELECT batch_id, custom_id, line_index, execution_outcome, input_tokens, output_tokens, reasoning_tokens, ` + s.picoText("item_cost_picos") + ` FROM batch_job_items WHERE org_id = ? AND project_id = ? AND batch_id = ? ORDER BY line_index ASC`)
	rows, err := tx.QueryContext(ctx, q, scope.OrgID, scope.ProjectID, batchID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*ItemRecord
	for rows.Next() {
		var it ItemRecord
		var costText string
		if serr := rows.Scan(&it.BatchID, &it.CustomID, &it.LineIndex, &it.ExecutionOutcome, &it.InputTokens, &it.OutputTokens, &it.ReasoningTokens, &costText); serr != nil {
			return nil, serr
		}
		cost, cerr := s.parsePicoText(costText)
		if cerr != nil {
			return nil, cerr
		}
		it.ItemCostPicos = cost
		out = append(out, &it)
	}
	return out, rows.Err()
}

// Create validates the staged input, freezes pricing, acquires the
// durable BATCH_ESCROW, and persists job+items as QUEUED in one flow.
func (s *Service) Create(ctx context.Context, scope Scope, dialect string, req CreateRequest) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	switch dialect {
	case DialectOpenAI, DialectAnthropic, DialectGemini, DialectResponses:
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ErrInvalidInput, dialect)
	}
	switch req.Endpoint {
	case "/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/messages":
	default:
		return nil, fmt.Errorf("%w: unsupported endpoint %q", ErrInvalidInput, req.Endpoint)
	}
	if req.CompletionWindow != CompletionWindow24h {
		return nil, fmt.Errorf("%w: completion_window must be %q", ErrInvalidInput, CompletionWindow24h)
	}
	if req.InputFileID == "" {
		return nil, fmt.Errorf("%w: input_file_id is required", ErrInvalidInput)
	}
	scoped := scope.stagingScope()
	fileRec, err := s.Staging.Get(ctx, scoped, req.InputFileID)
	if err != nil {
		return nil, err // ErrNotFound is non-disclosing across projects
	}
	if fileRec.Purpose != staging.PurposeBatch {
		return nil, fmt.Errorf("%w: input file purpose must be batch", ErrInvalidInput)
	}
	switch fileRec.State {
	case staging.StateReady:
	case staging.StateQuarantinedDLP:
		return nil, staging.ErrQuarantinedUnusable
	default:
		return nil, ErrFileNotReady
	}
	// Stream items once: per-item DLP re-validation (BRULE-026, 0
	// egress on violation), frozen-version estimation, and hold
	// accumulation happen inside the callback so item bytes are never
	// all resident.
	var (
		versionID string
		connID    string
		escrowed  fixedpoint.Uint128Pico
		customIDs []string
		estimates []fixedpoint.Uint128Pico
		accumErr  error
	)
	itemCount, err := s.readItems(ctx, scope, req.InputFileID, func(it parsedItem) error {
		if s.Scanner != nil {
			if serr := s.Scanner.ScanText(ctx, it.Raw); serr != nil {
				return fmt.Errorf("%w: item %q: %v", ErrItemDLPBlocked, it.CustomID, serr)
			}
		}
		vID, cID, picos, perr := s.Pricer.EstimateItem(ctx, scope, it.Model, it.Raw)
		if perr != nil {
			return fmt.Errorf("%w: item %q: %v", ErrRateCardUnresolved, it.CustomID, perr)
		}
		if vID == "" {
			return fmt.Errorf("%w: empty rate card version", ErrRateCardUnresolved)
		}
		if versionID == "" {
			versionID, connID = vID, cID
		} else if vID != versionID {
			return fmt.Errorf("%w: items resolve differing rate card versions", ErrInvalidInput)
		} else if cID != connID {
			// R7b: items resolving different connections under one
			// rate-card version must not silently persist pinned to
			// the first item's connection.
			return ErrConnectionUnresolved
		}
		escrowed, accumErr = escrowed.Add(picos)
		if accumErr != nil {
			return fmt.Errorf("%w: escrow accumulation overflow", ErrInvalidInput)
		}
		customIDs = append(customIDs, it.CustomID)
		estimates = append(estimates, picos)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = itemCount
	pin := fileRec.PinnedConnectionID
	if pin == "" {
		pin = req.PinnedConnectionID
	}
	if pin != "" && connID != "" && pin != connID {
		// Reject divergent pins (CR R5): a file/request pin that the
		// deployment resolution does not confirm would dispatch (and
		// price) against an unvalidated connection.
		return nil, ErrConnectionUnresolved
	}
	if pin == "" {
		pin = connID
	}
	if pin == "" || !staging.ValidScopeID(pin) {
		return nil, ErrConnectionUnresolved
	}
	ledgerIDs, err := s.Ledger.ResolveActiveLedgers(ctx, scope.OrgID, scope.ProjectID, scope.EnvID, scope.VirtualKeyID)
	if err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			return nil, ErrLedgerUnresolved
		}
		return nil, err
	}
	batchID, err := s.MintID(idgen.PrefixBatchJob)
	if err != nil {
		return nil, err
	}
	escrowID, err := s.MintID(idgen.PrefixEscrow)
	if err != nil {
		return nil, err
	}
	now := s.now()
	escText, escMicros, escRem, serr := picoSplitOf(escrowed)
	if serr != nil {
		return nil, serr
	}
	var escrow *ledger.BudgetEscrow
	var lastBudgetErr error
	for _, ledgerID := range ledgerIDs {
		esc, cerr := s.Ledger.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
			ID: escrowID, OrgID: scope.OrgID,
			ProjectID: scope.ProjectID, EnvID: scope.EnvID, VirtualKeyID: scope.VirtualKeyID,
			LedgerID: ledgerID, EscrowKind: "BATCH_ESCROW", OwnerResourceID: batchID,
			BillingPeriodRefMs: now, EscrowedPicos: escrowed,
			ExpiresAtMs: now + completionWindowMs,
		})
		if cerr == nil {
			escrow = esc
			break
		}
		var budgetErr *ledger.BudgetExceededError
		if errors.As(cerr, &budgetErr) {
			lastBudgetErr = cerr
			continue
		}
		return nil, cerr
	}
	if escrow == nil {
		if lastBudgetErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrEscrowBudgetExceeded, lastBudgetErr)
		}
		return nil, ErrLedgerUnresolved
	}
	job := &JobRecord{
		ID: batchID, OrgID: scope.OrgID, ProjectID: scope.ProjectID,
		Dialect: dialect, Endpoint: req.Endpoint, PinnedConnectionID: pin,
		InputFileID: req.InputFileID, EscrowID: escrowID,
		RateCardVersionID: versionID, EscrowedPicos: escrowed,
		SettlementState: "ESCROW_ACTIVE", TotalItems: int64(len(customIDs)),
		State: StateQueued, CompletionWindowMs: completionWindowMs,
		ExpiresAtMs: now + completionWindowMs, CreatedAtMs: now,
	}
	insertErr := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`INSERT INTO batch_jobs (
			id, org_id, project_id, dialect, pinned_connection_id,
			input_file_id, output_file_id, error_file_id, upstream_batch_id,
			escrow_id, rate_card_version_id, escrowed_picos, escrowed_micros,
			escrowed_pico_rem, settled_picos, settled_micros, settled_pico_rem,
			settlement_state, total_items, succeeded_items, billed_failed_items,
			unexecuted_items, state, completion_window_ms, expires_at_ms,
			created_at_ms, settled_at_ms) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ` + s.picoArg() + `, ?, ?, ` + s.picoArg() + `, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		zeroText, _, _, zerr := picoSplitOf(fixedpoint.Uint128Pico{})
		if zerr != nil {
			return zerr
		}
		_, ierr := tx.ExecContext(ctx, q,
			job.ID, job.OrgID, job.ProjectID, job.Dialect, job.PinnedConnectionID,
			job.InputFileID, nil, nil, nil,
			job.EscrowID, job.RateCardVersionID, escText, escMicros, escRem,
			zeroText, int64(0), int64(0),
			job.SettlementState, job.TotalItems, int64(0), int64(0), int64(0),
			job.State, job.CompletionWindowMs, job.ExpiresAtMs, now, nil)
		if ierr != nil {
			return ierr
		}
		iq := s.q(`INSERT INTO batch_job_items (
			batch_id, org_id, project_id, custom_id, line_index,
			execution_outcome, input_tokens, output_tokens, reasoning_tokens,
			item_cost_picos) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ` + s.picoArg() + `)`)
		for i := range customIDs {
			ctext, _, _, cerr := picoSplitOf(estimates[i])
			if cerr != nil {
				return cerr
			}
			if _, ierr := tx.ExecContext(ctx, iq,
				job.ID, job.OrgID, job.ProjectID, customIDs[i], int64(i),
				OutcomePending, int64(0), int64(0), int64(0), ctext); ierr != nil {
				return ierr
			}
		}
		return nil
	})
	if insertErr != nil {
		// Compensate: nothing was dispatched, so the escrow releases
		// with verifiable zero-egress proof (RELEASED_ABORTED). A
		// compensation failure joins the insert error instead of
		// being masked (SA/CR remediation).
		if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true); rerr != nil {
			return nil, errors.Join(insertErr, fmt.Errorf("escrow compensation release: %w", rerr))
		}
		return nil, insertErr
	}
	return job, nil
}
