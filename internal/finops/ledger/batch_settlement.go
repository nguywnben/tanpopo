// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger

import (
	"context"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// SettleBatchEscrow terminally settles a durable BATCH_ESCROW with the
// incurred-usage law (BRULE-018, AC-125-02/05/06):
//
//   - settled books the incurred picos actually consumed upstream work
//     (succeeded + billed-failed + continued-post-cancel items), capped
//     at the escrowed amount so settled+released == escrowed always;
//   - released returns exactly the verifiably unexecuted remainder to
//     the unallocated pool accounting — never the whole escrow on mere
//     failure (callers pass the full escrowed amount as incurred with
//     accuracy UNRECONCILED/ESTIMATED when post-dispatch usage is
//     unknown, so escrow is never released to zero spend).
//
// The transition CASes on state='ESCROW_ACTIVE': concurrent webhook /
// poller / restart finalizers lose cleanly and observe the winner's
// terminal row, guaranteeing 0 duplicate ledger bookings (AC-125-05).
func (s *Service) SettleBatchEscrow(ctx context.Context, orgID, escrowID string, incurredPicos fixedpoint.Uint128Pico, accuracy string) (*BudgetEscrow, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(escrowID) == "" {
		return nil, ErrInvalidInput
	}
	if err := incurredPicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	var state string
	switch strings.ToUpper(strings.TrimSpace(accuracy)) {
	case "ACTUAL":
		state = EscrowStateSettledActual
	case "ESTIMATED":
		state = EscrowStateSettledEstimated
	case "UNRECONCILED":
		state = EscrowStateSettledUnreconciled
	default:
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	var out *BudgetEscrow
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		e, lerr := scanEscrowTx(ctx, tx, orgID, escrowID)
		if lerr != nil {
			return lerr
		}
		if e.State != EscrowStateActive {
			// Idempotent replay: another finalizer already settled.
			out = e
			return nil
		}
		settled := incurredPicos
		if settled.Cmp(e.EscrowedPicos) > 0 {
			settled = e.EscrowedPicos
		}
		released, serr := e.EscrowedPicos.Sub(settled)
		if serr != nil {
			return serr
		}
		sText, sMicros, sRem, pErr := picoSplit(settled)
		if pErr != nil {
			return pErr
		}
		rText, rMicros, rRem, pErr := picoSplit(released)
		if pErr != nil {
			return pErr
		}
		res, uerr := tx.ExecContext(ctx, `
			UPDATE budget_escrows
			SET state = ?, settled_picos = `+tx.picoArgExpr()+`, settled_micros = ?, settled_pico_rem = ?,
				released_picos = `+tx.picoArgExpr()+`, released_micros = ?, released_pico_rem = ?,
				updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`,
			state, sText, sMicros, sRem, rText, rMicros, rRem, now, orgID, escrowID, EscrowStateActive)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			// Lost the CAS race after our read (PostgreSQL row-lock
			// recheck): observe the winner's terminal row verbatim.
			winner, werr := scanEscrowTx(ctx, tx, orgID, escrowID)
			if werr != nil {
				return werr
			}
			if winner.State == EscrowStateActive {
				return fmt.Errorf("%w: batch escrow settlement race unresolved", ErrInvalidStateTransition)
			}
			out = winner
			return nil
		}
		loaded, lerr := scanEscrowTx(ctx, tx, orgID, escrowID)
		if lerr != nil {
			return lerr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ResolveActiveLedgers returns the active budget ledger ids covering the
// caller scope at now, in the same deterministic order Reserve walks
// (ORDER BY id ASC over the ORG/PROJECT/ENV/VIRTUAL_KEY chain). Batch
// escrow creation tries them in order.
func (s *Service) ResolveActiveLedgers(ctx context.Context, orgID, projectID, envID, virtualKeyID string) ([]string, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	var ids []string
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		ledgers, lerr := findActiveLedgersTx(ctx, tx, orgID, projectID, envID, virtualKeyID, now)
		if lerr != nil {
			return lerr
		}
		for _, l := range ledgers {
			ids = append(ids, l.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, ErrNotFound
	}
	return ids, nil
}
