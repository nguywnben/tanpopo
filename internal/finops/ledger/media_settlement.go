// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger

import (
	"context"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// SettleMediaEscrow terminally settles a MEDIA_ESCROW with the
// incurred-usage law (BRULE-018, TP-IMP-0083): settled books the
// incurred picos for billable media work (image pixels, rendered
// video millis, TTS chars, audio millis, OCR pages) capped at the
// escrowed amount so settled+released == escrowed always; callers
// pass the full escrowed amount with accuracy UNRECONCILED/ESTIMATED
// when post-dispatch usage is unknown, so dispatched media work
// never settles to zero spend (AC-128-06). The transition CASes on
// state='ESCROW_ACTIVE' with idempotent replay of the winner's
// terminal row (mirrors SettleBatchEscrow/SettleSessionEscrow).
func (s *Service) SettleMediaEscrow(ctx context.Context, orgID, escrowID string, incurredPicos fixedpoint.Uint128Pico, accuracy string) (*BudgetEscrow, error) {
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
		if e.EscrowKind != "MEDIA_ESCROW" {
			return fmt.Errorf("%w: escrow kind %q is not MEDIA_ESCROW", ErrInvalidInput, e.EscrowKind)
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
				return fmt.Errorf("%w: media escrow settlement race unresolved", ErrInvalidStateTransition)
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
