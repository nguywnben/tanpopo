// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package batch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Get returns one job in scope (cross-project probes are ErrNotFound).
// A non-empty dialect fences cross-dialect reads to ErrNotFound.
func (s *Service) Get(ctx context.Context, scope Scope, dialect, batchID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	j, err := s.loadJob(ctx, scope, batchID)
	if err != nil {
		return nil, err
	}
	if dialect != "" && j.Dialect != dialect {
		return nil, ErrNotFound
	}
	return j, nil
}

// HasActiveReferences implements staging.ReferenceChecker: reports
// whether a non-terminal batch still pins the file as its input, so
// staging expiry/deletion fences it until settlement (LC-06).
func (s *Service) HasActiveReferences(ctx context.Context, scope staging.Scope, fileID string) (bool, error) {
	var n int64
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM batch_jobs WHERE org_id = ? AND project_id = ? AND input_file_id = ? AND state IN (?, ?, ?, ?)`),
			scope.OrgID, scope.ProjectID, fileID, StateQueued, StateInProgress, StateCancelling, StateFinalizing).Scan(&n)
	})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// List returns one keyset page ordered by (created_at_ms, id).
func (s *Service) List(ctx context.Context, scope Scope, dialect, cursor string, limit int) ([]*JobRecord, string, bool, error) {
	if err := validateScope(scope); err != nil {
		return nil, "", false, err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	var cursorMs int64
	var cursorID string
	if cursor != "" {
		parts := strings.SplitN(cursor, "|", 2)
		if len(parts) != 2 {
			return nil, "", false, fmt.Errorf("%w: malformed cursor", ErrInvalidInput)
		}
		if _, err := fmt.Sscan(parts[0], &cursorMs); err != nil {
			return nil, "", false, fmt.Errorf("%w: malformed cursor", ErrInvalidInput)
		}
		cursorID = parts[1]
	}
	var out []*JobRecord
	var next string
	var hasMore bool
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`SELECT ` + s.jobSelectCols() + ` FROM batch_jobs
			WHERE org_id = ? AND project_id = ? AND (? = '' OR dialect = ?) AND (? = 0 OR created_at_ms > ? OR (created_at_ms = ? AND id > ?))
			ORDER BY created_at_ms ASC, id ASC LIMIT ?`)
		rows, qerr := tx.QueryContext(ctx, q, scope.OrgID, scope.ProjectID, dialect, dialect, cursorMs, cursorMs, cursorMs, cursorID, limit+1)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			j, serr := s.scanJobRowPicos(rows)
			if serr != nil {
				return serr
			}
			out = append(out, j)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out) > limit {
			hasMore = true
			last := out[limit-1]
			next = fmt.Sprintf("%d|%s", last.CreatedAtMs, last.ID)
			out = out[:limit]
		}
		return nil
	})
	if err != nil {
		return nil, "", false, err
	}
	return out, next, hasMore, nil
}

// Cancel fences a job from new dispatch. QUEUED jobs cancel outright and
// release the escrow with zero-egress proof; IN_PROGRESS jobs enter
// CANCELLING with the escrow retained until Finalize settles executed
// and CONTINUED_POST_CANCEL items (LC-06).
func (s *Service) Cancel(ctx context.Context, scope Scope, dialect, batchID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	var (
		out           *JobRecord
		releaseEscrow string
	)
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		j, lerr := s.loadJobTx(ctx, tx, scope, batchID)
		if lerr != nil {
			return lerr
		}
		if dialect != "" && j.Dialect != dialect {
			return ErrNotFound
		}
		switch j.State {
		case StateCompleted, StateFailed, StateCancelled, StateExpired:
			out = j // idempotent terminal cancel
			if j.State == StateCancelled && j.SettlementState == "RELEASED_ABORTED" {
				// Terminal replay retries the escrow release: a
				// release failure on the first cancel must not be
				// masked by later idempotent replays.
				releaseEscrow = j.EscrowID
			}
			return nil
		case StateCancelling:
			out = j
			return nil
		case StateFinalizing:
			return ErrInvalidState
		}
		now := s.now()
		if j.State == StateQueued {
			q := s.q(`UPDATE batch_jobs SET state = ?, settled_at_ms = ?, settlement_state = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ? AND settled_at_ms IS NULL`)
			res, uerr := tx.ExecContext(ctx, q, StateCancelled, now, "RELEASED_ABORTED", scope.OrgID, scope.ProjectID, batchID, StateQueued)
			if uerr != nil {
				return uerr
			}
			n, _ := res.RowsAffected()
			if n != 1 {
				return ErrInvalidState
			}
			releaseEscrow = j.EscrowID
		} else if j.State == StateInProgress {
			q := s.q(`UPDATE batch_jobs SET state = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`)
			res, uerr := tx.ExecContext(ctx, q, StateCancelling, scope.OrgID, scope.ProjectID, batchID, StateInProgress)
			if uerr != nil {
				return uerr
			}
			n, _ := res.RowsAffected()
			if n != 1 {
				return ErrInvalidState
			}
		} else {
			return ErrInvalidState
		}
		loaded, lerr := s.loadJobTx(ctx, tx, scope, batchID)
		if lerr != nil {
			return lerr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	if releaseEscrow != "" {
		// Nothing dispatched (QUEUED CAS won): verifiable zero egress.
		if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, releaseEscrow, true); rerr != nil {
			return out, rerr
		}
	}
	return out, nil
}

// ClaimNext atomically moves the oldest QUEUED job in scope to
// IN_PROGRESS (single-winner CAS; VALIDATING -> IN_PROGRESS is
// forbidden by LC-06 and never taken).
func (s *Service) ClaimNext(ctx context.Context, scope Scope) (*JobSnapshot, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	var snap *JobSnapshot
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		lock := ""
		if s.dialect() == port.DialectPostgres {
			lock = " FOR UPDATE SKIP LOCKED"
		}
		q := s.q(`SELECT ` + s.jobSelectCols() + ` FROM batch_jobs WHERE org_id = ? AND project_id = ? AND state = ? ORDER BY created_at_ms ASC, id ASC LIMIT 1` + lock)
		j, lerr := s.scanJobRowPicos(tx.QueryRowContext(ctx, q, scope.OrgID, scope.ProjectID, StateQueued))
		if lerr != nil {
			if errors.Is(lerr, ErrNotFound) {
				return ErrNoJobAvailable
			}
			return lerr
		}
		uq := s.q(`UPDATE batch_jobs SET state = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, uq, StateInProgress, scope.OrgID, scope.ProjectID, j.ID, StateQueued)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrNoJobAvailable
		}
		j.State = StateInProgress
		items, ierr := s.loadItemsTx(ctx, tx, scope, j.ID)
		if ierr != nil {
			return ierr
		}
		snap = &JobSnapshot{Job: j, Items: items}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

// DispatchClaimed submits an IN_PROGRESS job via the injected
// Dispatcher and pins the upstream id + staged-file provider ref.
func (s *Service) DispatchClaimed(ctx context.Context, scope Scope, dispatcher Dispatcher, batchID string) (*JobRecord, error) {
	if dispatcher == nil {
		return nil, ErrNoDispatcher
	}
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	var snap *JobSnapshot
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		j, lerr := s.loadJobTx(ctx, tx, scope, batchID)
		if lerr != nil {
			return lerr
		}
		if j.State != StateInProgress && j.State != StateCancelling {
			return ErrInvalidState
		}
		items, ierr := s.loadItemsTx(ctx, tx, scope, batchID)
		if ierr != nil {
			return ierr
		}
		snap = &JobSnapshot{Job: j, Items: items}
		return nil
	})
	if err != nil {
		return nil, err
	}
	upstreamRef, derr := dispatcher.Dispatch(ctx, *snap)
	if derr != nil {
		return nil, derr
	}
	if upstreamRef == "" {
		return nil, fmt.Errorf("%w: dispatcher returned empty upstream id", ErrInvalidInput)
	}
	var updated *JobRecord
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`UPDATE batch_jobs SET upstream_batch_id = ? WHERE org_id = ? AND project_id = ? AND id = ? AND upstream_batch_id IS NULL`)
		res, uerr := tx.ExecContext(ctx, q, upstreamRef, scope.OrgID, scope.ProjectID, batchID)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			// Already pinned by a concurrent dispatch: idempotent.
			j, lerr := s.loadJobTx(ctx, tx, scope, batchID)
			if lerr != nil {
				return lerr
			}
			updated = j
			return nil
		}
		j, lerr := s.loadJobTx(ctx, tx, scope, batchID)
		if lerr != nil {
			return lerr
		}
		updated = j
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Record the provider ref on the staged input (post-READY only) so
	// delete/expiry purge covers the upstream copy (AC-126-03 chain).
	_ = s.Staging.RecordUpstreamRefs(ctx, scope.stagingScope(), snap.Job.InputFileID, []string{upstreamRef})
	return updated, nil
}

// Finalize settles a job exactly once (BRULE-018). Outcomes must cover
// every item exactly once. See package doc for the settlement law.
func (s *Service) Finalize(ctx context.Context, scope Scope, batchID, terminalState string, outcomes []ItemOutcome) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	switch terminalState {
	case StateCompleted, StateFailed, StateCancelled, StateExpired:
	default:
		return nil, fmt.Errorf("%w: invalid terminal state %q", ErrInvalidInput, terminalState)
	}
	existing, err := s.loadJob(ctx, scope, batchID)
	if err != nil {
		return nil, err
	}
	if existing.HasSettledAt {
		return existing, nil // idempotent replay: 0 duplicate bookings
	}
	if len(outcomes) != int(existing.TotalItems) {
		return nil, ErrIncompleteOutcomes
	}
	byLine := make(map[int64]ItemOutcome, len(outcomes))
	for _, o := range outcomes {
		if o.LineIndex < 0 || o.LineIndex >= existing.TotalItems {
			return nil, ErrIncompleteOutcomes
		}
		if _, dup := byLine[o.LineIndex]; dup {
			return nil, ErrIncompleteOutcomes
		}
		switch o.Outcome {
		case OutcomeSucceeded, OutcomeFailedBilled, OutcomeFailedUnexecuted, OutcomeCancelledUnexecuted, OutcomeContinuedPostCancel:
		default:
			return nil, fmt.Errorf("%w: invalid outcome %q", ErrInvalidInput, o.Outcome)
		}
		if o.InputTokens < 0 || o.OutputTokens < 0 || o.ReasoningTokens < 0 {
			return nil, fmt.Errorf("%w: negative token counts", ErrInvalidInput)
		}
		byLine[o.LineIndex] = o
	}
	// Legal terminal map by source state (LC-06; CR R1). VALIDATING is
	// never persisted by Create (validation is pre-escrow), so it is
	// unreachable here; terminal states replay above via HasSettledAt.
	preDispatch := existing.State == StateQueued
	resumeFinalizing := existing.State == StateFinalizing
	switch existing.State {
	case StateQueued:
		if terminalState == StateCompleted {
			return nil, ErrInvalidState
		}
		for _, o := range outcomes {
			if o.Outcome == OutcomeSucceeded || o.Outcome == OutcomeFailedBilled || o.Outcome == OutcomeContinuedPostCancel {
				return nil, fmt.Errorf("%w: QUEUED job cannot have billed outcomes without dispatch", ErrInvalidInput)
			}
		}
	case StateInProgress:
		if terminalState == StateCancelled {
			return nil, ErrInvalidState
		}
	case StateCancelling:
		if terminalState != StateCancelled {
			return nil, ErrInvalidState
		}
	case StateFinalizing:
		// Resume path: FINALIZING was persisted by an earlier
		// Finalize attempt that crashed before the terminal CAS.
	default:
		return nil, ErrInvalidState
	}
	continuedAllowed := existing.State == StateCancelling || (resumeFinalizing && terminalState == StateCancelled)
	if !continuedAllowed {
		for _, o := range outcomes {
			if o.Outcome == OutcomeContinuedPostCancel {
				return nil, fmt.Errorf("%w: CONTINUED_POST_CANCEL requires CANCELLING", ErrInvalidInput)
			}
		}
	}

	// Resolve per-item models from the staged file for frozen pricing.
	models := make(map[int64]string, existing.TotalItems)
	if !preDispatch {
		if _, rerr := s.readItems(ctx, scope, existing.InputFileID, func(it parsedItem) error {
			models[it.LineIndex] = it.Model
			return nil
		}); rerr != nil {
			return nil, rerr
		}
	}

	var (
		incurred      fixedpoint.Uint128Pico
		unexecuted    int64
		succeeded     int64
		billedFailed  int64
		billedCount   int64
		unknownUsage  bool
		estimatedFlag bool
		perItemCost   = make(map[int64]fixedpoint.Uint128Pico, len(outcomes))
	)
	for idx := int64(0); idx < existing.TotalItems; idx++ {
		o := byLine[idx]
		switch o.Outcome {
		case OutcomeFailedUnexecuted, OutcomeCancelledUnexecuted:
			unexecuted++
			estimates, ierr := s.itemEstimatePicos(ctx, scope, existing, idx)
			if ierr != nil {
				return nil, ierr
			}
			perItemCost[idx] = estimates
		case OutcomeSucceeded, OutcomeFailedBilled, OutcomeContinuedPostCancel:
			billedCount++
			if o.Outcome == OutcomeSucceeded || o.Outcome == OutcomeContinuedPostCancel {
				succeeded++
			} else {
				billedFailed++
			}
			if !o.UsageKnown {
				// CR R3: unknown-usage billed items book their
				// conservative estimate (not zero, not the whole
				// escrow when other items are known/unexecuted).
				unknownUsage = true
				est, ierr := s.itemEstimatePicos(ctx, scope, existing, idx)
				if ierr != nil {
					return nil, ierr
				}
				perItemCost[idx] = est
				incurred, err = incurred.Add(est)
				if err != nil {
					return nil, err
				}
				continue
			}
			if o.UsageEstimated {
				estimatedFlag = true
			}
			cost, fellBack, cerr := s.Pricer.ItemCost(ctx, scope, existing.RateCardVersionID, models[idx], Usage{
				InputTokens: o.InputTokens, OutputTokens: o.OutputTokens, ReasoningTokens: o.ReasoningTokens,
			})
			if cerr != nil {
				return nil, fmt.Errorf("%w: item %d cost: %v", ErrRateCardUnresolved, idx, cerr)
			}
			if fellBack {
				estimatedFlag = true
			}
			perItemCost[idx] = cost
			incurred, err = incurred.Add(cost)
			if err != nil {
				return nil, err
			}
		}
	}

	// Accuracy + over-escrow policy (documented): settled books the
	// metered incurred capped at the escrowed amount; any excess over
	// escrow is unbilled pending reconciliation (per-item costs keep
	// the metered actuals). Unknown usage forces UNRECONCILED. A
	// billed job with positive escrow never settles to zero (a truly
	// zero-cost deployment holds a zero escrow, so escrowed==0 keeps
	// the legitimate ACTUAL zero).
	accuracyShort := "ACTUAL"
	switch {
	case unknownUsage:
		accuracyShort = "UNRECONCILED"
	case estimatedFlag:
		accuracyShort = "ESTIMATED"
	}
	if incurred.Cmp(existing.EscrowedPicos) > 0 {
		incurred = existing.EscrowedPicos
		accuracyShort = "UNRECONCILED"
	}
	if accuracyShort == "ACTUAL" && billedCount > 0 && incurred.IsZero() && !existing.EscrowedPicos.IsZero() {
		accuracyShort = "UNRECONCILED"
		incurred = existing.EscrowedPicos
	}

	now := s.now()

	// Persist FINALIZING before touching the ledger (LC-06:
	// IN_PROGRESS/CANCELLING -> FINALIZING on escrow reconciliation
	// attempt). A crash after this CAS resumes here on retry instead
	// of stranding the job in its pre-finalize state.
	if !preDispatch && !resumeFinalizing {
		casErr := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
			q := s.q(`UPDATE batch_jobs SET state = ? WHERE org_id = ? AND project_id = ? AND id = ? AND state IN (?, ?)`)
			res, uerr := tx.ExecContext(ctx, q, StateFinalizing, scope.OrgID, scope.ProjectID, batchID, StateInProgress, StateCancelling)
			if uerr != nil {
				return uerr
			}
			n, _ := res.RowsAffected()
			if n != 1 {
				return ErrFinalizeConflict
			}
			return nil
		})
		if casErr != nil {
			if errors.Is(casErr, ErrFinalizeConflict) {
				if cur, lerr := s.loadJob(ctx, scope, batchID); lerr == nil && cur.HasSettledAt {
					return cur, nil
				}
			}
			return nil, casErr
		}
	}

	// Ledger settle + VERIFY the booked row matches our intent
	// exactly (CR C3): a divergent concurrent winner settles the
	// escrow first; we then either replay its job row (already
	// settled) or conflict retryably WITHOUT writing our amounts.
	var (
		accuracy      string
		settledBooked fixedpoint.Uint128Pico
		conflictCheck func() (*JobRecord, error)
	)
	conflictCheck = func() (*JobRecord, error) {
		cur, lerr := s.loadJob(ctx, scope, batchID)
		if lerr == nil && cur.HasSettledAt {
			return cur, nil
		}
		return nil, ErrFinalizeConflict
	}
	if preDispatch {
		esc, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, existing.EscrowID, true)
		if rerr != nil {
			return nil, rerr
		}
		if esc.State != ledger.EscrowStateReleasedAborted || esc.ReleasedPicos.Cmp(existing.EscrowedPicos) != 0 {
			return conflictCheck()
		}
		accuracy = "RELEASED_ABORTED"
	} else {
		esc, serr := s.Ledger.SettleBatchEscrow(ctx, scope.OrgID, existing.EscrowID, incurred, accuracyShort)
		if serr != nil {
			return nil, serr
		}
		wantReleased, rerr := existing.EscrowedPicos.Sub(incurred)
		if rerr != nil {
			return nil, rerr
		}
		if esc.SettledPicos.Cmp(incurred) != 0 || esc.ReleasedPicos.Cmp(wantReleased) != 0 || esc.State != "SETTLED_"+accuracyShort {
			return conflictCheck()
		}
		accuracy = "SETTLED_" + accuracyShort
		settledBooked = esc.SettledPicos
	}
	settledText, settledMicros, settledRem, serr := picoSplitOf(settledBooked)
	if serr != nil {
		return nil, serr
	}
	fromState := StateFinalizing
	if preDispatch {
		fromState = StateQueued
	}

	var out *JobRecord
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`UPDATE batch_jobs SET state = ?, settlement_state = ?, settled_picos = ` + s.picoArg() + `, settled_micros = ?, settled_pico_rem = ?, succeeded_items = ?, billed_failed_items = ?, unexecuted_items = ?, settled_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND settled_at_ms IS NULL AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q,
			terminalState, accuracy, settledText, settledMicros, settledRem,
			succeeded, billedFailed, unexecuted, now,
			scope.OrgID, scope.ProjectID, batchID, fromState)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			// Lost the finalize CAS: replay the winner.
			j, lerr := s.loadJobTx(ctx, tx, scope, batchID)
			if lerr != nil {
				return lerr
			}
			out = j
			return nil
		}
		iq := s.q(`UPDATE batch_job_items SET execution_outcome = ?, input_tokens = ?, output_tokens = ?, reasoning_tokens = ?, item_cost_picos = ` + s.picoArg() + ` WHERE org_id = ? AND project_id = ? AND batch_id = ? AND line_index = ?`)
		for idx, o := range byLine {
			ctext, _, _, cerr := picoSplitOf(perItemCost[idx])
			if cerr != nil {
				return cerr
			}
			if _, ierr := tx.ExecContext(ctx, iq, o.Outcome, o.InputTokens, o.OutputTokens, o.ReasoningTokens, ctext, scope.OrgID, scope.ProjectID, batchID, idx); ierr != nil {
				return ierr
			}
		}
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

func (s *Service) itemEstimatePicos(ctx context.Context, scope Scope, job *JobRecord, lineIndex int64) (fixedpoint.Uint128Pico, error) {
	var out fixedpoint.Uint128Pico
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`SELECT ` + s.picoText("item_cost_picos") + ` FROM batch_job_items WHERE org_id = ? AND project_id = ? AND batch_id = ? AND line_index = ?`)
		var txt string
		if serr := tx.QueryRowContext(ctx, q, scope.OrgID, scope.ProjectID, job.ID, lineIndex).Scan(&txt); serr != nil {
			return serr
		}
		p, perr := s.parsePicoText(txt)
		if perr != nil {
			return perr
		}
		out = p
		return nil
	})
	return out, err
}
