// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package batch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Get returns one job in scope (cross-project probes are ErrNotFound).
func (s *Service) Get(ctx context.Context, scope Scope, batchID string) (*JobRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	return s.loadJob(ctx, scope, batchID)
}

// List returns one keyset page ordered by (created_at_ms, id).
func (s *Service) List(ctx context.Context, scope Scope, cursor string, limit int) ([]*JobRecord, string, bool, error) {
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
			WHERE org_id = ? AND project_id = ? AND (? = 0 OR created_at_ms > ? OR (created_at_ms = ? AND id > ?))
			ORDER BY created_at_ms ASC, id ASC LIMIT ?`)
		rows, qerr := tx.QueryContext(ctx, q, scope.OrgID, scope.ProjectID, cursorMs, cursorMs, cursorMs, cursorID, limit+1)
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
func (s *Service) Cancel(ctx context.Context, scope Scope, batchID string) (*JobRecord, error) {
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
		switch j.State {
		case StateCompleted, StateFailed, StateCancelled, StateExpired:
			out = j // idempotent terminal cancel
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
	if existing.State == StateCancelling {
		// CONTINUED_POST_CANCEL is only legal here (LC-06 note).
	} else {
		for _, o := range outcomes {
			if o.Outcome == OutcomeContinuedPostCancel {
				return nil, fmt.Errorf("%w: CONTINUED_POST_CANCEL requires CANCELLING", ErrInvalidInput)
			}
		}
	}
	preDispatch := existing.State == StateQueued
	if preDispatch {
		for _, o := range outcomes {
			if o.Outcome == OutcomeSucceeded || o.Outcome == OutcomeFailedBilled || o.Outcome == OutcomeContinuedPostCancel {
				return nil, fmt.Errorf("%w: QUEUED job cannot have billed outcomes without dispatch", ErrInvalidInput)
			}
		}
		if terminalState == StateCompleted {
			return nil, fmt.Errorf("%w: QUEUED job cannot COMPLETE without dispatch", ErrInvalidInput)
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
		accuracy      string
		unexecuted    int64
		succeeded     int64
		billedFailed  int64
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
			if o.Outcome == OutcomeSucceeded || o.Outcome == OutcomeContinuedPostCancel {
				succeeded++
			} else {
				billedFailed++
			}
			if !o.UsageKnown {
				unknownUsage = true
				est, ierr := s.itemEstimatePicos(ctx, scope, existing, idx)
				if ierr != nil {
					return nil, ierr
				}
				perItemCost[idx] = est
				continue
			}
			if o.UsageEstimated {
				estimatedFlag = true
			}
			cost, cerr := s.Pricer.ItemCost(ctx, scope, existing.RateCardVersionID, models[idx], Usage{
				InputTokens: o.InputTokens, OutputTokens: o.OutputTokens, ReasoningTokens: o.ReasoningTokens,
			})
			if cerr != nil {
				return nil, fmt.Errorf("%w: item %d cost: %v", ErrRateCardUnresolved, idx, cerr)
			}
			perItemCost[idx] = cost
			incurred, err = incurred.Add(cost)
			if err != nil {
				return nil, err
			}
		}
	}

	now := s.now()
	settledText, settledMicros, settledRem, serr := picoSplitOf(incurred)
	if serr != nil {
		// Incurred beyond the micros-backed row bound: book the full
		// escrow conservatively rather than failing the settle.
		incurred = existing.EscrowedPicos
		settledText, settledMicros, settledRem, serr = picoSplitOf(incurred)
		if serr != nil {
			return nil, serr
		}
		unknownUsage = true
	}

	// Ledger settle FIRST (idempotent): if the job CAS below loses a
	// concurrent finalize race, the winner's terminal escrow row is
	// observed verbatim and no second booking occurs.
	if preDispatch {
		if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, existing.EscrowID, true); rerr != nil {
			return nil, rerr
		}
		accuracy = "RELEASED_ABORTED"
	} else {
		switch {
		case unknownUsage:
			accuracy = "UNRECONCILED"
			incurred = existing.EscrowedPicos
			settledText, settledMicros, settledRem, serr = picoSplitOf(incurred)
			if serr != nil {
				return nil, serr
			}
		case estimatedFlag:
			accuracy = "ESTIMATED"
		default:
			accuracy = "ACTUAL"
		}
		if _, serr2 := s.Ledger.SettleBatchEscrow(ctx, scope.OrgID, existing.EscrowID, incurred, accuracy); serr2 != nil {
			return nil, serr2
		}
		accuracy = "SETTLED_" + accuracy
	}

	var out *JobRecord
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`UPDATE batch_jobs SET state = ?, settlement_state = ?, settled_picos = ` + s.picoArg() + `, settled_micros = ?, settled_pico_rem = ?, succeeded_items = ?, billed_failed_items = ?, unexecuted_items = ?, settled_at_ms = ? WHERE org_id = ? AND project_id = ? AND id = ? AND settled_at_ms IS NULL`)
		res, uerr := tx.ExecContext(ctx, q,
			terminalState, accuracy, settledText, settledMicros, settledRem,
			succeeded, billedFailed, unexecuted, now,
			scope.OrgID, scope.ProjectID, batchID)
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
