// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger

import (
	"context"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// ExtendSessionEscrow grows an active SESSION_ESCROW by one rolling
// tranche (TP-IMP-0082, AC-127-02): the governed BiDi proxy reserves a
// fresh 30s audio/token tranche ahead of consumption so budget
// exhaustion severs the socket (close 4429) instead of overrunning the
// hard cap. The extension commits against the same ledger hard cap as
// holds, leases, and escrow creation; a tranche that would over-commit
// fails closed with BudgetExceededError and leaves the escrow untouched.
// settled+released accounting is unaffected (both stay zero while
// active), so terminal settlement conservation is preserved.
func (s *Service) ExtendSessionEscrow(ctx context.Context, orgID, escrowID string, tranchePicos fixedpoint.Uint128Pico, newExpiresAtMs int64) (*BudgetEscrow, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(escrowID) == "" || tranchePicos.IsZero() {
		return nil, ErrInvalidInput
	}
	if err := tranchePicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	if newExpiresAtMs <= 0 {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	var out *BudgetEscrow
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		e, lerr := scanEscrowTx(ctx, tx, orgID, escrowID)
		if lerr != nil {
			return lerr
		}
		if e.EscrowKind != "SESSION_ESCROW" {
			return fmt.Errorf("%w: escrow kind %q is not SESSION_ESCROW", ErrInvalidInput, e.EscrowKind)
		}
		if e.State != EscrowStateActive {
			return ErrInvalidStateTransition
		}
		if newExpiresAtMs < e.ExpiresAtMs {
			return ErrInvalidInput
		}
		led, lerr := scanLedgerByIDTx(ctx, tx, orgID, e.LedgerID)
		if lerr != nil {
			return lerr
		}
		hardCap, cerr := microsToPicos(led.HardLimitMicros)
		if cerr != nil {
			return cerr
		}
		// Committed already includes this escrow's current remainder
		// (ledgerCommittedPicosTx sums active escrows), so the
		// tranche check is incremental.
		committed, cerr := ledgerCommittedPicosTx(ctx, tx, led)
		if cerr != nil {
			return cerr
		}
		leases, cerr := listLeasesTx(ctx, tx, orgID, led.ID)
		if cerr != nil {
			return cerr
		}
		leaseCommitted, cerr := leaseCommittedPicosTx(leases)
		if cerr != nil {
			return cerr
		}
		used := committed
		if used, cerr = used.Add(leaseCommitted); cerr != nil {
			return cerr
		}
		if used, cerr = used.Add(tranchePicos); cerr != nil {
			return cerr
		}
		if used.Cmp(hardCap) > 0 {
			return &BudgetExceededError{LedgerID: led.ID, ScopeType: led.ScopeType, ScopeID: led.ScopeID}
		}
		newEscrowed, aerr := e.EscrowedPicos.Add(tranchePicos)
		if aerr != nil {
			return aerr
		}
		eText, eMicros, eRem, perr := picoSplit(newEscrowed)
		if perr != nil {
			return perr
		}
		res, uerr := tx.ExecContext(ctx, `
			UPDATE budget_escrows
			SET escrowed_picos = `+tx.picoArgExpr()+`, escrowed_micros = ?, escrowed_pico_rem = ?,
				expires_at_ms = ?, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ? AND escrow_kind = ?`,
			eText, eMicros, eRem, newExpiresAtMs, now, orgID, escrowID, EscrowStateActive, "SESSION_ESCROW")
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrInvalidStateTransition
		}
		e.EscrowedPicos = newEscrowed
		e.ExpiresAtMs = newExpiresAtMs
		e.UpdatedAtMs = now
		out = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SettleSessionEscrow terminally settles a SESSION_ESCROW with the
// incurred-usage law (BRULE-018, AC-127-02/04): settled books incurred
// picos capped at the escrowed amount so settled+released == escrowed
// always; callers pass the full escrowed amount with accuracy
// UNRECONCILED/ESTIMATED when a redeemed direct-broker session's usage
// is unknown, so a redeemed token never settles to zero spend. The
// transition CASes on state='ESCROW_ACTIVE' with idempotent replay of
// the winner's terminal row (mirrors SettleBatchEscrow).
func (s *Service) SettleSessionEscrow(ctx context.Context, orgID, escrowID string, incurredPicos fixedpoint.Uint128Pico, accuracy string) (*BudgetEscrow, error) {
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
		if e.EscrowKind != "SESSION_ESCROW" {
			return fmt.Errorf("%w: escrow kind %q is not SESSION_ESCROW", ErrInvalidInput, e.EscrowKind)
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
			winner, werr := scanEscrowTx(ctx, tx, orgID, escrowID)
			if werr != nil {
				return werr
			}
			if winner.State == EscrowStateActive {
				return fmt.Errorf("%w: session escrow settlement race unresolved", ErrInvalidStateTransition)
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
