// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0071 (DOM-06 Part 1, FEAT-037/038, ADR-CAND-22): epoch-fenced
// hierarchical pod/cell/Valkey budget slice leases over
// budget_lease_allocations (migrations 0011/0031), conserved against the
// parent budget_ledgers hard cap:
//
//	SettledActual + SettledEstimated + SettledUnreconciled + DurableEscrows
//	+ sum(Active SliceRem) + sum(Quarantined UncertainExposure)
//	+ UnallocatedPool - NegativeCarryover = HardCap
//
// Uncheckpointed crashed slices NEVER return to UnallocatedPool: on expiry
// or coordinator fencing they move to EXPIRED_UNCERTAIN_QUARANTINED and age
// to SETTLED_UNRECONCILED_EXPOSURE unless a signed 0-egress surrender proof
// arrives. Zombie holders presenting a superseded fencing_epoch are
// rejected with stale_budget_lease_fencing_epoch (CTV-LSE-02).

// Lease holder kinds (budget_lease_allocations.holder_kind CHECK).
const (
	LeaseHolderPod       = "DP_POD"
	LeaseHolderCell      = "REGIONAL_CELL"
	LeaseHolderValkeyLWM = "VALKEY_LWM_POOL"
)

// Lease states (budget_lease_allocations.state CHECK).
const (
	LeaseStateActive                      = "ACTIVE"
	LeaseStateLWMDraining                 = "LWM_DRAINING"
	LeaseStateSurrendered                 = "SURRENDERED"
	LeaseStateExpiredUncertainQuarantined = "EXPIRED_UNCERTAIN_QUARANTINED"
	LeaseStateSettledUnreconciledExposure = "SETTLED_UNRECONCILED_EXPOSURE"
)

// DefaultQuarantineTTLMs is the aging window before a quarantined slice
// settles as unreconciled exposure when no 0-egress proof arrives.
const DefaultQuarantineTTLMs int64 = 24 * 60 * 60 * 1000

var (
	// ErrStaleFencingEpoch rejects zombie renew/surrender/settle presenting a
	// superseded fencing epoch (canonical stale_budget_lease_fencing_epoch, HTTP 409).
	ErrStaleFencingEpoch = errors.New("409 stale_budget_lease_fencing_epoch")
	// ErrValkeyRunIDChangedFenced rejects Valkey admissions bound to a stale
	// valkey_run_id after async replica promotion (canonical
	// valkey_run_id_changed_fenced, HTTP 409). Emitted by the cluster
	// coordinator; mirrored here so ledger callers share one sentinel.
	ErrValkeyRunIDChangedFenced = errors.New("409 valkey_run_id_changed_fenced")
	// ErrPostDispatchEscrowReleaseForbidden forbids RELEASED_ABORTED unless
	// the escrow is provably pre-dispatch 0-egress (canonical
	// post_dispatch_escrow_release_forbidden, HTTP 409).
	ErrPostDispatchEscrowReleaseForbidden = errors.New("409 post_dispatch_escrow_release_forbidden")
)

// BudgetLease mirrors one budget_lease_allocations row.
type BudgetLease struct {
	OrgID                 string
	LedgerID              string
	HolderKind            string
	HolderID              string
	FencingEpoch          int64
	ValkeyRunID           string
	HasValkeyRunID        bool
	ParentCellID          string
	HasParentCellID       bool
	GrantedPicos          fixedpoint.Uint128Pico
	SettledFromSlicePicos fixedpoint.Uint128Pico
	QuarantinedPicos      fixedpoint.Uint128Pico
	State                 string
	LeaseExpiresAtMs      int64
	QuarantineDeadlineMs  int64 // 0 when NULL
	HasQuarantineDeadline bool
	UpdatedAtMs           int64
}

// SliceRemainder returns granted - settled_from_slice - quarantined.
func (l BudgetLease) SliceRemainder() (fixedpoint.Uint128Pico, error) {
	rem, err := l.GrantedPicos.Sub(l.SettledFromSlicePicos)
	if err != nil {
		return fixedpoint.ZeroPico, err
	}
	return rem.Sub(l.QuarantinedPicos)
}

// GrantLeaseRequest grants one epoch-fenced slice against a ledger.
type GrantLeaseRequest struct {
	OrgID           string
	LedgerID        string
	HolderKind      string
	HolderID        string
	GrantedPicos    fixedpoint.Uint128Pico
	ValkeyRunID     string // VALKEY_LWM_POOL holders only
	ParentCellID    string // DP_POD slices parented under a REGIONAL_CELL
	TTLms           int64  // <=0 falls back to the service reservation TTL
	QuarantineTTLms int64  // <=0 falls back to DefaultQuarantineTTLMs
}

func validHolderKind(k string) bool {
	return k == LeaseHolderPod || k == LeaseHolderCell || k == LeaseHolderValkeyLWM
}

func (s *Service) leaseTTL(reqTTL int64) int64 {
	if reqTTL > 0 {
		return reqTTL
	}
	return s.leaseTTLMs
}

// picoTextExpr renders a picos column for scanning on this dialect.
func (d *dialectTx) picoTextExpr(col string) string {
	if d.dialect == storageport.DialectPostgres {
		return col + "::text"
	}
	return col
}

// picoArgExpr renders a bind placeholder accepting a zero-padded pico string.
func (d *dialectTx) picoArgExpr() string {
	if d.dialect == storageport.DialectPostgres {
		return "?::numeric"
	}
	return "?"
}

func picoSplit(p fixedpoint.Uint128Pico) (text string, micros int64, rem int64, err error) {
	if err := p.ValidateRowMicrosBacked(); err != nil {
		return "", 0, 0, err
	}
	text, err = p.FormatZeroPadded38()
	if err != nil {
		return "", 0, 0, err
	}
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return "", 0, 0, fixedpoint.ErrMonetaryBoundExceeded
	}
	return text, micros, rem, nil
}

func parsePicoText(s string) (fixedpoint.Uint128Pico, error) {
	s = strings.TrimSpace(s)
	if len(s) == 38 {
		return fixedpoint.ParseZeroPadded38(s)
	}
	return fixedpoint.ParseDecimalStr(s)
}

const leaseColumns = `org_id, ledger_id, holder_kind, holder_id, fencing_epoch,
	valkey_run_id, parent_cell_id, %s, granted_micros, granted_pico_rem,
	%s, settled_from_slice_micros, settled_from_slice_rem,
	%s, quarantined_micros, quarantined_pico_rem,
	state, lease_expires_at_ms, quarantine_deadline_ms, updated_at_ms`

func scanLeaseRow(row interface {
	Scan(dest ...any) error
}, l *BudgetLease) error {
	var valkeyRunID, parentCell sql.NullString
	var qDeadline sql.NullInt64
	var grantedTxt, settledTxt, quarantinedTxt string
	var grantedMicros, grantedRem, settledMicros, settledRem, quarMicros, quarRem int64
	err := row.Scan(
		&l.OrgID, &l.LedgerID, &l.HolderKind, &l.HolderID, &l.FencingEpoch,
		&valkeyRunID, &parentCell, &grantedTxt, &grantedMicros, &grantedRem,
		&settledTxt, &settledMicros, &settledRem,
		&quarantinedTxt, &quarMicros, &quarRem,
		&l.State, &l.LeaseExpiresAtMs, &qDeadline, &l.UpdatedAtMs,
	)
	if err != nil {
		return err
	}
	_ = grantedMicros
	_ = grantedRem
	_ = settledMicros
	_ = settledRem
	_ = quarMicros
	_ = quarRem
	if valkeyRunID.Valid {
		l.ValkeyRunID = valkeyRunID.String
		l.HasValkeyRunID = true
	}
	if parentCell.Valid {
		l.ParentCellID = parentCell.String
		l.HasParentCellID = true
	}
	if qDeadline.Valid {
		l.QuarantineDeadlineMs = qDeadline.Int64
		l.HasQuarantineDeadline = true
	}
	if l.GrantedPicos, err = parsePicoText(grantedTxt); err != nil {
		return fmt.Errorf("ledger: parse granted_picos: %w", err)
	}
	if l.SettledFromSlicePicos, err = parsePicoText(settledTxt); err != nil {
		return fmt.Errorf("ledger: parse settled_from_slice_picos: %w", err)
	}
	if l.QuarantinedPicos, err = parsePicoText(quarantinedTxt); err != nil {
		return fmt.Errorf("ledger: parse quarantined_picos: %w", err)
	}
	return nil
}

func scanLeaseTx(ctx context.Context, tx *dialectTx, orgID, ledgerID, holderKind, holderID string, epoch int64) (*BudgetLease, error) {
	cols := fmt.Sprintf(leaseColumns, tx.picoTextExpr("granted_picos"), tx.picoTextExpr("settled_from_slice_picos"), tx.picoTextExpr("quarantined_picos"))
	var l BudgetLease
	err := scanLeaseRow(tx.QueryRowContext(ctx, `
		SELECT `+cols+`
		FROM budget_lease_allocations
		WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
		orgID, ledgerID, holderKind, holderID, epoch), &l)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &l, err
}

func listLeasesTx(ctx context.Context, tx *dialectTx, orgID, ledgerID string) ([]BudgetLease, error) {
	cols := fmt.Sprintf(leaseColumns, tx.picoTextExpr("granted_picos"), tx.picoTextExpr("settled_from_slice_picos"), tx.picoTextExpr("quarantined_picos"))
	rows, err := tx.QueryContext(ctx, `
		SELECT `+cols+`
		FROM budget_lease_allocations
		WHERE org_id = ? AND ledger_id = ?
		ORDER BY holder_kind, holder_id, fencing_epoch`, orgID, ledgerID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []BudgetLease
	for rows.Next() {
		var l BudgetLease
		if err := scanLeaseRow(rows, &l); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// currentEpochTx returns the max fencing_epoch for one holder (0 when none).
func currentEpochTx(ctx context.Context, tx *dialectTx, orgID, ledgerID, holderKind, holderID string) (int64, error) {
	var epoch sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT MAX(fencing_epoch) FROM budget_lease_allocations
		WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ?`,
		orgID, ledgerID, holderKind, holderID).Scan(&epoch)
	if err != nil {
		return 0, err
	}
	if !epoch.Valid {
		return 0, nil
	}
	return epoch.Int64, nil
}

// quarantineLeaseTx moves one ACTIVE/LWM_DRAINING slice into
// EXPIRED_UNCERTAIN_QUARANTINED with exposure = granted - settled_from_slice.
// The slice never returns to the unallocated pool from here (CTV-LSE-01).
func quarantineLeaseTx(ctx context.Context, tx *dialectTx, l *BudgetLease, nowMs, quarantineTTLms int64) error {
	exposure, err := l.GrantedPicos.Sub(l.SettledFromSlicePicos)
	if err != nil {
		return err
	}
	qText, qMicros, qRem, err := picoSplit(exposure)
	if err != nil {
		return err
	}
	deadline := addInt64Saturating(nowMs, quarantineTTLms)
	_, uErr := tx.ExecContext(ctx, `
		UPDATE budget_lease_allocations
		SET state = ?, quarantined_picos = `+tx.picoArgExpr()+`, quarantined_micros = ?, quarantined_pico_rem = ?,
		    quarantine_deadline_ms = ?, updated_at_ms = ?
		WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?
		  AND state IN (?, ?)`,
		LeaseStateExpiredUncertainQuarantined, qText, qMicros, qRem, deadline, nowMs,
		l.OrgID, l.LedgerID, l.HolderKind, l.HolderID, l.FencingEpoch,
		LeaseStateActive, LeaseStateLWMDraining)
	if uErr != nil {
		return uErr
	}
	l.State = LeaseStateExpiredUncertainQuarantined
	l.QuarantinedPicos = exposure
	l.QuarantineDeadlineMs = deadline
	l.HasQuarantineDeadline = true
	l.UpdatedAtMs = nowMs
	return nil
}

// activeEscrowRemainderPicosTx sums (escrowed - settled - released) over
// ESCROW_ACTIVE escrows of one ledger. Errors propagate (fail closed).
func activeEscrowRemainderPicosTx(ctx context.Context, tx *dialectTx, orgID, ledgerID string) (fixedpoint.Uint128Pico, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT `+tx.picoTextExpr("escrowed_picos")+`, `+tx.picoTextExpr("settled_picos")+`, `+tx.picoTextExpr("released_picos")+`
		FROM budget_escrows
		WHERE org_id = ? AND ledger_id = ? AND state = 'ESCROW_ACTIVE'`, orgID, ledgerID)
	if err != nil {
		return fixedpoint.ZeroPico, err
	}
	defer func() { _ = rows.Close() }()
	total := fixedpoint.ZeroPico
	for rows.Next() {
		var escText, setText, relText string
		if err := rows.Scan(&escText, &setText, &relText); err != nil {
			return fixedpoint.ZeroPico, err
		}
		escrowed, err := parsePicoText(escText)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		settled, err := parsePicoText(setText)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		released, err := parsePicoText(relText)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		rem, err := escrowed.Sub(settled)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		rem, err = rem.Sub(released)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		total, err = total.Add(rem)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
	}
	if err := rows.Err(); err != nil {
		return fixedpoint.ZeroPico, err
	}
	return total, nil
}

// leaseEscrowExtraMicrosTx returns lease + active-escrow commitments of one
// ledger ceiling-converted to whole micros, for the Reserve/DeltaReserve
// SQL guard bound (C-1 reverse direction). Errors propagate fail-closed.
func leaseEscrowExtraMicrosTx(ctx context.Context, tx *dialectTx, orgID, ledgerID string) (int64, error) {
	leases, err := listLeasesTx(ctx, tx, orgID, ledgerID)
	if err != nil {
		return 0, err
	}
	leasePicos, err := leaseCommittedPicosTx(leases)
	if err != nil {
		return 0, err
	}
	escrowPicos, err := activeEscrowRemainderPicosTx(ctx, tx, orgID, ledgerID)
	if err != nil {
		return 0, err
	}
	total, err := leasePicos.Add(escrowPicos)
	if err != nil {
		return 0, err
	}
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(total)
	if overflowed {
		return 0, fixedpoint.ErrMonetaryBoundExceeded
	}
	if rem > 0 {
		if micros == 9223372036854775807 {
			return 0, fixedpoint.ErrMonetaryBoundExceeded
		}
		micros++
	}
	return micros, nil
}

// ledgerCommittedPicosTx sums every pico committed against the hard cap
// from non-lease sources: settled + reserved holds + active escrows.
func ledgerCommittedPicosTx(ctx context.Context, tx *dialectTx, led *BudgetLedger) (fixedpoint.Uint128Pico, error) {
	settled, err := microsToPicos(addInt64Saturating(led.SettledExactMicros, led.SettledEstimatedMicros))
	if err != nil {
		return fixedpoint.ZeroPico, err
	}
	holds, err := microsToPicos(led.ReservedHoldMicros)
	if err != nil {
		return fixedpoint.ZeroPico, err
	}
	escrows, err := activeEscrowRemainderPicosTx(ctx, tx, led.OrgID, led.ID)
	if err != nil {
		return fixedpoint.ZeroPico, err
	}
	total := settled
	if total, err = total.Add(holds); err != nil {
		return fixedpoint.ZeroPico, err
	}
	if total, err = total.Add(escrows); err != nil {
		return fixedpoint.ZeroPico, err
	}
	return total, nil
}

func microsToPicos(micros int64) (fixedpoint.Uint128Pico, error) {
	if micros < 0 {
		return fixedpoint.ZeroPico, ErrInvalidInput
	}
	p, err := fixedpoint.FromUint64(uint64(micros)).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		return fixedpoint.ZeroPico, fixedpoint.ErrMonetaryBoundExceeded
	}
	return p, nil
}

// leaseCommittedPicosTx sums picos already committed against the hard cap by
// leases in conserving states (ACTIVE/LWM_DRAINING remainder, quarantined
// exposure, settled-unreconciled exposure).
func leaseCommittedPicosTx(leases []BudgetLease) (fixedpoint.Uint128Pico, error) {
	total := fixedpoint.ZeroPico
	for _, l := range leases {
		switch l.State {
		case LeaseStateActive, LeaseStateLWMDraining:
			rem, err := l.SliceRemainder()
			if err != nil {
				return fixedpoint.ZeroPico, err
			}
			total, err = total.Add(rem)
			if err != nil {
				return fixedpoint.ZeroPico, err
			}
		case LeaseStateExpiredUncertainQuarantined, LeaseStateSettledUnreconciledExposure:
			var aErr error
			total, aErr = total.Add(l.QuarantinedPicos)
			if aErr != nil {
				return fixedpoint.ZeroPico, aErr
			}
		}
	}
	return total, nil
}

// GrantBudgetLease mints the next fencing epoch for a holder against a
// ledger, conserving the parent hard cap: ledger settled + committed lease
// picos + the new grant must not exceed the cap (else ErrBudgetExceeded).
// Note: grants do not spend NegativeCarryover headroom the conservation
// equation allows (fail-safe direction).
// A prior ACTIVE slice of the same holder is fenced into quarantine first,
// so a re-grant never silently returns uncheckpointed exposure to the pool.
func (s *Service) GrantBudgetLease(ctx context.Context, req GrantLeaseRequest) (*BudgetLease, error) {
	req.OrgID = strings.TrimSpace(req.OrgID)
	req.LedgerID = strings.TrimSpace(req.LedgerID)
	req.HolderKind = strings.TrimSpace(req.HolderKind)
	req.HolderID = strings.TrimSpace(req.HolderID)
	if req.OrgID == "" || req.LedgerID == "" || !validHolderKind(req.HolderKind) || req.HolderID == "" {
		return nil, ErrInvalidInput
	}
	if req.HolderKind == LeaseHolderValkeyLWM && strings.TrimSpace(req.ValkeyRunID) == "" {
		return nil, ErrInvalidInput
	}
	if len(req.ValkeyRunID) > 64 || len(req.ParentCellID) > 64 {
		return nil, ErrInvalidInput
	}
	if err := req.GrantedPicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	now := s.nowMs()
	ttl := s.leaseTTL(req.TTLms)
	qtTL := req.QuarantineTTLms
	if qtTL <= 0 {
		qtTL = DefaultQuarantineTTLMs
	}
	var out *BudgetLease
	err := s.withOrgTx(ctx, req.OrgID, func(tx *dialectTx) error {
		led, lErr := scanLedgerByIDTx(ctx, tx, req.OrgID, req.LedgerID)
		if lErr != nil {
			return lErr
		}
		leases, lErr := listLeasesTx(ctx, tx, req.OrgID, req.LedgerID)
		if lErr != nil {
			return lErr
		}
		// Fence any still-ACTIVE slice of this holder into quarantine.
		for i := range leases {
			l := leases[i]
			if l.HolderKind == req.HolderKind && l.HolderID == req.HolderID &&
				(l.State == LeaseStateActive || l.State == LeaseStateLWMDraining) {
				if qErr := quarantineLeaseTx(ctx, tx, &l, now, qtTL); qErr != nil {
					return qErr
				}
				leases[i] = l
			}
		}
		hardCap, cErr := microsToPicos(led.HardLimitMicros)
		if cErr != nil {
			return cErr
		}
		// C-1: every commitment source counts against the cap — settled,
		// interactive reserved holds, active escrow remainders, and other
		// lease slices (CTV-LSE overrun = 0 across all sources).
		settledPicos, cErr := ledgerCommittedPicosTx(ctx, tx, led)
		if cErr != nil {
			return cErr
		}
		committed, cErr := leaseCommittedPicosTx(leases)
		if cErr != nil {
			return cErr
		}
		used := settledPicos
		if used, cErr = used.Add(committed); cErr != nil {
			return cErr
		}
		if used, cErr = used.Add(req.GrantedPicos); cErr != nil {
			return cErr
		}
		if used.Cmp(hardCap) > 0 {
			return &BudgetExceededError{LedgerID: led.ID, ScopeType: led.ScopeType, ScopeID: led.ScopeID}
		}
		epoch, eErr := currentEpochTx(ctx, tx, req.OrgID, req.LedgerID, req.HolderKind, req.HolderID)
		if eErr != nil {
			return eErr
		}
		epoch++
		gText, gMicros, gRem, sErr := picoSplit(req.GrantedPicos)
		if sErr != nil {
			return sErr
		}
		zeroText, _, _, sErr := picoSplit(fixedpoint.ZeroPico)
		if sErr != nil {
			return sErr
		}
		var runIDArg, parentArg any
		if strings.TrimSpace(req.ValkeyRunID) != "" {
			runIDArg = req.ValkeyRunID
		}
		if strings.TrimSpace(req.ParentCellID) != "" {
			parentArg = req.ParentCellID
		}
		if _, iErr := tx.ExecContext(ctx, `
			INSERT INTO budget_lease_allocations (
				org_id, ledger_id, holder_kind, holder_id, fencing_epoch,
				valkey_run_id, parent_cell_id,
				granted_picos, granted_micros, granted_pico_rem,
				settled_from_slice_picos, settled_from_slice_micros, settled_from_slice_rem,
				quarantined_picos, quarantined_micros, quarantined_pico_rem,
				state, lease_expires_at_ms, quarantine_deadline_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, `+tx.picoArgExpr()+`, ?, ?, `+tx.picoArgExpr()+`, ?, ?, `+tx.picoArgExpr()+`, ?, ?, ?, ?, NULL, ?)`,
			req.OrgID, req.LedgerID, req.HolderKind, req.HolderID, epoch,
			runIDArg, parentArg,
			gText, gMicros, gRem,
			zeroText, int64(0), int64(0),
			zeroText, int64(0), int64(0),
			LeaseStateActive, addInt64Saturating(now, ttl), now); iErr != nil {
			return iErr
		}
		loaded, lErr := scanLeaseTx(ctx, tx, req.OrgID, req.LedgerID, req.HolderKind, req.HolderID, epoch)
		if lErr != nil {
			return lErr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetBudgetLease loads one lease by exact fencing epoch.
func (s *Service) GetBudgetLease(ctx context.Context, orgID, ledgerID, holderKind, holderID string, epoch int64) (*BudgetLease, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(ledgerID) == "" || !validHolderKind(holderKind) || strings.TrimSpace(holderID) == "" || epoch < 1 {
		return nil, ErrInvalidInput
	}
	var out *BudgetLease
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		l, lErr := scanLeaseTx(ctx, tx, orgID, ledgerID, holderKind, holderID, epoch)
		if lErr != nil {
			return lErr
		}
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListBudgetLeases returns every lease epoch for a ledger (newest last per holder).
func (s *Service) ListBudgetLeases(ctx context.Context, orgID, ledgerID string) ([]BudgetLease, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(ledgerID) == "" {
		return nil, ErrInvalidInput
	}
	var out []BudgetLease
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		var lErr error
		out, lErr = listLeasesTx(ctx, tx, orgID, ledgerID)
		return lErr
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []BudgetLease{}
	}
	return out, nil
}

// currentLeaseTx loads the holder's current-epoch lease or ErrStaleFencingEpoch
// when the presented epoch has been superseded (CTV-LSE-02).
func currentLeaseTx(ctx context.Context, tx *dialectTx, orgID, ledgerID, holderKind, holderID string, epoch int64) (*BudgetLease, error) {
	cur, err := currentEpochTx(ctx, tx, orgID, ledgerID, holderKind, holderID)
	if err != nil {
		return nil, err
	}
	if cur == 0 {
		return nil, ErrNotFound
	}
	if epoch != cur {
		return nil, ErrStaleFencingEpoch
	}
	return scanLeaseTx(ctx, tx, orgID, ledgerID, holderKind, holderID, epoch)
}

// LeaseKey identifies one fencing epoch of one holder slice.
type LeaseKey struct {
	OrgID      string
	LedgerID   string
	HolderKind string
	HolderID   string
	Epoch      int64
}

func (k LeaseKey) valid() bool {
	return strings.TrimSpace(k.OrgID) != "" && strings.TrimSpace(k.LedgerID) != "" &&
		validHolderKind(k.HolderKind) && strings.TrimSpace(k.HolderID) != "" && k.Epoch >= 1
}

// RenewBudgetLease extends the current epoch's expiry. A superseded epoch
// (zombie holder) is rejected with ErrStaleFencingEpoch; an already-expired
// current slice is fenced into quarantine instead of renewed.
func (s *Service) RenewBudgetLease(ctx context.Context, key LeaseKey, ttlMs int64) (*BudgetLease, error) {
	if !key.valid() {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	expiresAt := addInt64Saturating(now, s.leaseTTL(ttlMs))
	var out *BudgetLease
	err := s.withOrgTx(ctx, key.OrgID, func(tx *dialectTx) error {
		l, lErr := currentLeaseTx(ctx, tx, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch)
		if lErr != nil {
			return lErr
		}
		if l.State != LeaseStateActive && l.State != LeaseStateLWMDraining {
			return ErrInvalidStateTransition
		}
		if l.LeaseExpiresAtMs <= now {
			// O-1: fence the expired slice into quarantine, then reject.
			if qErr := quarantineLeaseTx(ctx, tx, l, now, DefaultQuarantineTTLMs); qErr != nil {
				return qErr
			}
			return ErrStaleFencingEpoch
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_lease_allocations
			SET lease_expires_at_ms = ?, updated_at_ms = ?
			WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
			expiresAt, now, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
			return uErr
		}
		l.LeaseExpiresAtMs = expiresAt
		l.UpdatedAtMs = now
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SurrenderBudgetLease checkpoint-settles a healthy current slice and
// returns its remainder to the pool. An expired slice surrenders into
// quarantine (its uncheckpointed remainder stays uncertain, CTV-LSE-01).
func (s *Service) SurrenderBudgetLease(ctx context.Context, key LeaseKey, settledFromSlicePicos fixedpoint.Uint128Pico) (*BudgetLease, error) {
	if !key.valid() {
		return nil, ErrInvalidInput
	}
	if err := settledFromSlicePicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	now := s.nowMs()
	var out *BudgetLease
	err := s.withOrgTx(ctx, key.OrgID, func(tx *dialectTx) error {
		l, lErr := currentLeaseTx(ctx, tx, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch)
		if lErr != nil {
			return lErr
		}
		if l.State != LeaseStateActive && l.State != LeaseStateLWMDraining {
			return ErrInvalidStateTransition
		}
		if settledFromSlicePicos.Cmp(l.GrantedPicos) > 0 {
			return ErrInvalidInput
		}
		// R-2: settled-from-slice is monotonic; a surrender checkpoint may
		// never move backwards below what RecordSliceSettlement booked.
		if settledFromSlicePicos.Cmp(l.SettledFromSlicePicos) < 0 {
			return ErrInvalidInput
		}
		sText, sMicros, sRem, pErr := picoSplit(settledFromSlicePicos)
		if pErr != nil {
			return pErr
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_lease_allocations
			SET settled_from_slice_picos = `+tx.picoArgExpr()+`, settled_from_slice_micros = ?, settled_from_slice_rem = ?, updated_at_ms = ?
			WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
			sText, sMicros, sRem, now, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
			return uErr
		}
		l.SettledFromSlicePicos = settledFromSlicePicos
		if l.LeaseExpiresAtMs <= now {
			if qErr := quarantineLeaseTx(ctx, tx, l, now, DefaultQuarantineTTLMs); qErr != nil {
				return qErr
			}
			out = l
			return nil
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_lease_allocations
			SET state = ?, updated_at_ms = ?
			WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
			LeaseStateSurrendered, now, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
			return uErr
		}
		l.State = LeaseStateSurrendered
		l.UpdatedAtMs = now
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RecordSliceSettlement adds checkpointed spend drawn from an ACTIVE slice.
// Settled-from-slice may never exceed the granted slice.
func (s *Service) RecordSliceSettlement(ctx context.Context, key LeaseKey, deltaPicos fixedpoint.Uint128Pico) (*BudgetLease, error) {
	if !key.valid() {
		return nil, ErrInvalidInput
	}
	if err := deltaPicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	now := s.nowMs()
	var out *BudgetLease
	err := s.withOrgTx(ctx, key.OrgID, func(tx *dialectTx) error {
		l, lErr := currentLeaseTx(ctx, tx, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch)
		if lErr != nil {
			return lErr
		}
		if l.State != LeaseStateActive && l.State != LeaseStateLWMDraining {
			return ErrInvalidStateTransition
		}
		next, aErr := l.SettledFromSlicePicos.Add(deltaPicos)
		if aErr != nil {
			return aErr
		}
		if next.Cmp(l.GrantedPicos) > 0 {
			return ErrInvalidInput
		}
		sText, sMicros, sRem, pErr := picoSplit(next)
		if pErr != nil {
			return pErr
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_lease_allocations
			SET settled_from_slice_picos = `+tx.picoArgExpr()+`, settled_from_slice_micros = ?, settled_from_slice_rem = ?, updated_at_ms = ?
			WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
			sText, sMicros, sRem, now, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
			return uErr
		}
		l.SettledFromSlicePicos = next
		l.UpdatedAtMs = now
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FenceBudgetLease is the coordinator-driven crash/failover path: the
// holder's current slice moves to EXPIRED_UNCERTAIN_QUARANTINED. The epoch
// is superseded when the next grant mints epoch+1; until then zombie
// operations on the fenced slice fail closed with
// ErrInvalidStateTransition (no spend admitted from a quarantined slice).
func (s *Service) FenceBudgetLease(ctx context.Context, orgID, ledgerID, holderKind, holderID string, quarantineTTLms int64) (*BudgetLease, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(ledgerID) == "" || !validHolderKind(holderKind) || strings.TrimSpace(holderID) == "" {
		return nil, ErrInvalidInput
	}
	if quarantineTTLms <= 0 {
		quarantineTTLms = DefaultQuarantineTTLMs
	}
	now := s.nowMs()
	var out *BudgetLease
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		cur, cErr := currentEpochTx(ctx, tx, orgID, ledgerID, holderKind, holderID)
		if cErr != nil {
			return cErr
		}
		if cur == 0 {
			return ErrNotFound
		}
		l, lErr := scanLeaseTx(ctx, tx, orgID, ledgerID, holderKind, holderID, cur)
		if lErr != nil {
			return lErr
		}
		if l.State != LeaseStateActive && l.State != LeaseStateLWMDraining {
			return ErrInvalidStateTransition
		}
		if qErr := quarantineLeaseTx(ctx, tx, l, now, quarantineTTLms); qErr != nil {
			return qErr
		}
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ExpireOverdueBudgetLeases quarantines every ACTIVE/LWM_DRAINING slice of
// the org whose lease_expires_at_ms has passed (orphan-sweep path). Returns
// the number of slices quarantined; 0 is a clean no-op.
func (s *Service) ExpireOverdueBudgetLeases(ctx context.Context, orgID string, quarantineTTLms int64) (int, error) {
	if strings.TrimSpace(orgID) == "" {
		return 0, ErrInvalidInput
	}
	if quarantineTTLms <= 0 {
		quarantineTTLms = DefaultQuarantineTTLMs
	}
	now := s.nowMs()
	count := 0
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		cols := fmt.Sprintf(leaseColumns, tx.picoTextExpr("granted_picos"), tx.picoTextExpr("settled_from_slice_picos"), tx.picoTextExpr("quarantined_picos"))
		rows, qErr := tx.QueryContext(ctx, `
			SELECT `+cols+`
			FROM budget_lease_allocations
			WHERE org_id = ? AND state IN (?, ?) AND lease_expires_at_ms <= ?`,
			orgID, LeaseStateActive, LeaseStateLWMDraining, now)
		if qErr != nil {
			return qErr
		}
		var overdue []BudgetLease
		for rows.Next() {
			var l BudgetLease
			if sErr := scanLeaseRow(rows, &l); sErr != nil {
				_ = rows.Close()
				return sErr
			}
			overdue = append(overdue, l)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		for i := range overdue {
			l := overdue[i]
			if err := quarantineLeaseTx(ctx, tx, &l, now, quarantineTTLms); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	return count, err
}

// ResolveQuarantinedLease closes a quarantined slice. With a signed
// 0-egress surrender proof the exposure returns to the pool (SURRENDERED,
// quarantined zeroed); without proof the slice may only age past its
// quarantine deadline into SETTLED_UNRECONCILED_EXPOSURE.
func (s *Service) ResolveQuarantinedLease(ctx context.Context, key LeaseKey, zeroEgressProof bool) (*BudgetLease, error) {
	if !key.valid() {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	var out *BudgetLease
	err := s.withOrgTx(ctx, key.OrgID, func(tx *dialectTx) error {
		l, lErr := scanLeaseTx(ctx, tx, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch)
		if lErr != nil {
			return lErr
		}
		if l.State != LeaseStateExpiredUncertainQuarantined {
			return ErrInvalidStateTransition
		}
		if zeroEgressProof {
			zeroText, _, _, pErr := picoSplit(fixedpoint.ZeroPico)
			if pErr != nil {
				return pErr
			}
			if _, uErr := tx.ExecContext(ctx, `
				UPDATE budget_lease_allocations
				SET state = ?, quarantined_picos = `+tx.picoArgExpr()+`, quarantined_micros = 0, quarantined_pico_rem = 0, updated_at_ms = ?
				WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
				LeaseStateSurrendered, zeroText, now, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
				return uErr
			}
			l.State = LeaseStateSurrendered
			l.QuarantinedPicos = fixedpoint.ZeroPico
			l.UpdatedAtMs = now
			out = l
			return nil
		}
		if !l.HasQuarantineDeadline || now < l.QuarantineDeadlineMs {
			return ErrInvalidStateTransition
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_lease_allocations
			SET state = ?, updated_at_ms = ?
			WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
			LeaseStateSettledUnreconciledExposure, now, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
			return uErr
		}
		l.State = LeaseStateSettledUnreconciledExposure
		l.UpdatedAtMs = now
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LateSettlementResult reports how a late post-cancel actual was booked
// against a quarantined slice (CTV-LSE-04).
type LateSettlementResult struct {
	Lease                  *BudgetLease
	AbsorbedPicos          fixedpoint.Uint128Pico
	NegativeCarryoverPicos fixedpoint.Uint128Pico
}

// ApplyLateSettlementToQuarantine books provider spend that landed after
// cancel against the quarantined exposure first; any excess becomes
// NegativeCarryover on the parent ledger (ceiling-rounded to whole micros
// so a sub-micro excess still deducts). The slice settles as unreconciled
// exposure with its remaining quarantined balance intact.
func (s *Service) ApplyLateSettlementToQuarantine(ctx context.Context, key LeaseKey, actualPicos fixedpoint.Uint128Pico) (*LateSettlementResult, error) {
	if !key.valid() {
		return nil, ErrInvalidInput
	}
	if err := actualPicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	now := s.nowMs()
	var out *LateSettlementResult
	err := s.withOrgTx(ctx, key.OrgID, func(tx *dialectTx) error {
		l, lErr := scanLeaseTx(ctx, tx, key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch)
		if lErr != nil {
			return lErr
		}
		if l.State != LeaseStateExpiredUncertainQuarantined && l.State != LeaseStateSettledUnreconciledExposure {
			return ErrInvalidStateTransition
		}
		absorbed := l.QuarantinedPicos
		if actualPicos.Cmp(absorbed) < 0 {
			absorbed = actualPicos
		}
		excess, sErr := actualPicos.Sub(absorbed)
		if sErr != nil {
			return sErr
		}
		remaining, sErr := l.QuarantinedPicos.Sub(absorbed)
		if sErr != nil {
			return sErr
		}
		settledNext, sErr := l.SettledFromSlicePicos.Add(absorbed)
		if sErr != nil {
			return sErr
		}
		carryMicros := int64(0)
		if !excess.IsZero() {
			m, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(excess)
			if overflowed {
				return fixedpoint.ErrMonetaryBoundExceeded
			}
			carryMicros = m
			if rem > 0 {
				if carryMicros == 9223372036854775807 {
					return fixedpoint.ErrMonetaryBoundExceeded
				}
				carryMicros++
			}
		}
		sText, sMicros, sRem, pErr := picoSplit(settledNext)
		if pErr != nil {
			return pErr
		}
		rText, rMicros, rRem, pErr := picoSplit(remaining)
		if pErr != nil {
			return pErr
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_lease_allocations
			SET state = ?, settled_from_slice_picos = `+tx.picoArgExpr()+`, settled_from_slice_micros = ?, settled_from_slice_rem = ?,
			    quarantined_picos = `+tx.picoArgExpr()+`, quarantined_micros = ?, quarantined_pico_rem = ?, updated_at_ms = ?
			WHERE org_id = ? AND ledger_id = ? AND holder_kind = ? AND holder_id = ? AND fencing_epoch = ?`,
			LeaseStateSettledUnreconciledExposure, sText, sMicros, sRem, rText, rMicros, rRem, now,
			key.OrgID, key.LedgerID, key.HolderKind, key.HolderID, key.Epoch); uErr != nil {
			return uErr
		}
		if carryMicros > 0 {
			if _, uErr := tx.ExecContext(ctx, `
				UPDATE budget_ledgers
				SET negative_carryover_micros = negative_carryover_micros + ?, version = version + 1, updated_at_ms = ?
				WHERE org_id = ? AND id = ?`,
				carryMicros, now, key.OrgID, key.LedgerID); uErr != nil {
				return uErr
			}
		}
		l.State = LeaseStateSettledUnreconciledExposure
		l.SettledFromSlicePicos = settledNext
		l.QuarantinedPicos = remaining
		l.UpdatedAtMs = now
		res := &LateSettlementResult{Lease: l, AbsorbedPicos: absorbed}
		if !excess.IsZero() {
			if cp, cErr := microsToPicos(carryMicros); cErr == nil {
				res.NegativeCarryoverPicos = cp
			} else {
				res.NegativeCarryoverPicos = excess
			}
		}
		out = res
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ConservationReport is the FEAT-037 lease conservation equation evaluated
// against one ledger at committed state.
type ConservationReport struct {
	LedgerID               string
	HardCapPicos           fixedpoint.Uint128Pico
	SettledPicos           fixedpoint.Uint128Pico
	ActiveSliceRemPicos    fixedpoint.Uint128Pico
	QuarantinedPicos       fixedpoint.Uint128Pico
	UnreconciledPicos      fixedpoint.Uint128Pico
	EscrowPicos            fixedpoint.Uint128Pico
	NegativeCarryoverPicos fixedpoint.Uint128Pico
	UnallocatedPoolPicos   fixedpoint.Uint128Pico
	ConservationHolds      bool
}

// ConservationReportTx folds ledger + lease + escrow rows into the
// conservation equation. UnallocatedPool is derived so the equation holds
// by construction; callers compare it against grant-time commitments.
func conservationReportTx(ctx context.Context, tx *dialectTx, orgID, ledgerID string) (*ConservationReport, error) {
	led, err := scanLedgerByIDTx(ctx, tx, orgID, ledgerID)
	if err != nil {
		return nil, err
	}
	hardCap, err := microsToPicos(led.HardLimitMicros)
	if err != nil {
		return nil, err
	}
	settledPicos, err := microsToPicos(addInt64Saturating(led.SettledExactMicros, led.SettledEstimatedMicros))
	if err != nil {
		return nil, err
	}
	carryPicos, err := microsToPicos(led.NegativeCarryoverMicros)
	if err != nil {
		return nil, err
	}
	leases, err := listLeasesTx(ctx, tx, orgID, ledgerID)
	if err != nil {
		return nil, err
	}
	rep := &ConservationReport{
		LedgerID:               led.ID,
		HardCapPicos:           hardCap,
		SettledPicos:           settledPicos,
		NegativeCarryoverPicos: carryPicos,
	}
	for _, l := range leases {
		switch l.State {
		case LeaseStateActive, LeaseStateLWMDraining:
			rem, rErr := l.SliceRemainder()
			if rErr != nil {
				return nil, rErr
			}
			if rep.ActiveSliceRemPicos, err = rep.ActiveSliceRemPicos.Add(rem); err != nil {
				return nil, err
			}
		case LeaseStateExpiredUncertainQuarantined:
			if rep.QuarantinedPicos, err = rep.QuarantinedPicos.Add(l.QuarantinedPicos); err != nil {
				return nil, err
			}
		case LeaseStateSettledUnreconciledExposure:
			if rep.UnreconciledPicos, err = rep.UnreconciledPicos.Add(l.QuarantinedPicos); err != nil {
				return nil, err
			}
		}
	}
	// Durable escrows still holding funds count against the cap. Errors
	// propagate: conservation over unknown state must fail closed (R-3).
	escrowPicos, eErr := activeEscrowRemainderPicosTx(ctx, tx, orgID, ledgerID)
	if eErr != nil {
		return nil, eErr
	}
	rep.EscrowPicos = escrowPicos
	// R-3: pool = HardCap + NegativeCarryover - committed, computed
	// directly; holds iff committed does not exceed cap + carryover.
	// UnallocatedPoolPicos saturates at 0 when over-committed (holds=false).
	holdsPicos, hErr2 := microsToPicos(led.ReservedHoldMicros)
	if hErr2 != nil {
		return nil, hErr2
	}
	committed := settledPicos
	if committed, hErr2 = committed.Add(holdsPicos); hErr2 != nil {
		return nil, hErr2
	}
	for _, part := range []fixedpoint.Uint128Pico{rep.ActiveSliceRemPicos, rep.QuarantinedPicos, rep.UnreconciledPicos, escrowPicos} {
		var aErr error
		committed, aErr = committed.Add(part)
		if aErr != nil {
			return nil, aErr
		}
	}
	headroom, hErr := hardCap.Add(carryPicos)
	if hErr != nil {
		return nil, hErr
	}
	rep.ConservationHolds = committed.Cmp(headroom) <= 0
	rep.UnallocatedPoolPicos = subPicoOrZero(headroom, committed)
	return rep, nil
}

func subPicoOrZero(a, b fixedpoint.Uint128Pico) fixedpoint.Uint128Pico {
	d, err := a.Sub(b)
	if err != nil {
		return fixedpoint.ZeroPico
	}
	return d
}

// GetConservationReport evaluates the FEAT-037 conservation equation for one ledger.
func (s *Service) GetConservationReport(ctx context.Context, orgID, ledgerID string) (*ConservationReport, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(ledgerID) == "" {
		return nil, ErrInvalidInput
	}
	var out *ConservationReport
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		rep, rErr := conservationReportTx(ctx, tx, orgID, ledgerID)
		if rErr != nil {
			return rErr
		}
		out = rep
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// --- Durable escrows (BRULE-018, BR-037-03) ---

// BudgetEscrow mirrors one budget_escrows row.
type BudgetEscrow struct {
	ID                 string
	OrgID              string
	ProjectID          string
	EnvID              string
	VirtualKeyID       string
	HasVirtualKeyID    bool
	LedgerID           string
	EscrowKind         string
	OwnerResourceID    string
	BillingPeriodRefMs int64
	EscrowedPicos      fixedpoint.Uint128Pico
	SettledPicos       fixedpoint.Uint128Pico
	ReleasedPicos      fixedpoint.Uint128Pico
	State              string
	ExpiresAtMs        int64
	CreatedAtMs        int64
	UpdatedAtMs        int64
}

// Escrow states (budget_escrows.state CHECK).
const (
	EscrowStateActive              = "ESCROW_ACTIVE"
	EscrowStateReleasedAborted     = "RELEASED_ABORTED"
	EscrowStateSettledActual       = "SETTLED_ACTUAL"
	EscrowStateSettledEstimated    = "SETTLED_ESTIMATED"
	EscrowStateSettledUnreconciled = "SETTLED_UNRECONCILED"
)

func validEscrowKind(k string) bool {
	switch k {
	case "BATCH_ESCROW", "SESSION_ESCROW", "TREE_ESCROW", "MEDIA_ESCROW", "EVAL_ESCROW":
		return true
	}
	return false
}

// CreateBudgetEscrow reserves a durable long-lived escrow. Escrows are
// exempt from the 90s interactive orphan reaper (BRULE-018).
type CreateEscrowRequest struct {
	ID                 string // empty mints an escrow id
	OrgID              string
	ProjectID          string
	EnvID              string
	VirtualKeyID       string
	LedgerID           string
	EscrowKind         string
	OwnerResourceID    string
	BillingPeriodRefMs int64
	EscrowedPicos      fixedpoint.Uint128Pico
	ExpiresAtMs        int64
}

func (s *Service) CreateBudgetEscrow(ctx context.Context, req CreateEscrowRequest) (*BudgetEscrow, error) {
	req.OrgID = strings.TrimSpace(req.OrgID)
	req.LedgerID = strings.TrimSpace(req.LedgerID)
	if req.OrgID == "" || req.LedgerID == "" || strings.TrimSpace(req.ProjectID) == "" ||
		strings.TrimSpace(req.EnvID) == "" || !validEscrowKind(req.EscrowKind) ||
		strings.TrimSpace(req.OwnerResourceID) == "" || req.ExpiresAtMs <= 0 {
		return nil, ErrInvalidInput
	}
	if len(req.OwnerResourceID) > 64 {
		return nil, ErrInvalidInput
	}
	if err := req.EscrowedPicos.ValidateRowMicrosBacked(); err != nil {
		return nil, err
	}
	// Escrow IDs are minted by the owning resource (batch/realtime/tree)
	// through the canonical idgen registry; this package never invents a
	// prefix outside that registry.
	escID := strings.TrimSpace(req.ID)
	if escID == "" {
		return nil, ErrInvalidInput
	}
	if len(escID) > 40 {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	eText, eMicros, eRem, err := picoSplit(req.EscrowedPicos)
	if err != nil {
		return nil, err
	}
	zeroText, _, _, err := picoSplit(fixedpoint.ZeroPico)
	if err != nil {
		return nil, err
	}
	var vkArg any
	if strings.TrimSpace(req.VirtualKeyID) != "" {
		vkArg = req.VirtualKeyID
	}
	var out *BudgetEscrow
	err = s.withOrgTx(ctx, req.OrgID, func(tx *dialectTx) error {
		led, lErr := scanLedgerByIDTx(ctx, tx, req.OrgID, req.LedgerID)
		if lErr != nil {
			return lErr
		}
		// C-1: escrows commit against the same hard cap as holds and
		// leases; an escrow that would over-commit the cap fails closed.
		hardCap, cErr := microsToPicos(led.HardLimitMicros)
		if cErr != nil {
			return cErr
		}
		committed, cErr := ledgerCommittedPicosTx(ctx, tx, led)
		if cErr != nil {
			return cErr
		}
		leases, cErr := listLeasesTx(ctx, tx, req.OrgID, req.LedgerID)
		if cErr != nil {
			return cErr
		}
		leaseCommitted, cErr := leaseCommittedPicosTx(leases)
		if cErr != nil {
			return cErr
		}
		used := committed
		if used, cErr = used.Add(leaseCommitted); cErr != nil {
			return cErr
		}
		if used, cErr = used.Add(req.EscrowedPicos); cErr != nil {
			return cErr
		}
		if used.Cmp(hardCap) > 0 {
			return &BudgetExceededError{LedgerID: led.ID, ScopeType: led.ScopeType, ScopeID: led.ScopeID}
		}
		if _, iErr := tx.ExecContext(ctx, `
			INSERT INTO budget_escrows (
				id, org_id, project_id, env_id, virtual_key_id, ledger_id,
				escrow_kind, owner_resource_id, billing_period_ref_ms,
				escrowed_picos, escrowed_micros, escrowed_pico_rem,
				settled_picos, settled_micros, settled_pico_rem,
				released_picos, released_micros, released_pico_rem,
				state, expires_at_ms, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, `+tx.picoArgExpr()+`, ?, ?, `+tx.picoArgExpr()+`, ?, ?, `+tx.picoArgExpr()+`, ?, ?, ?, ?, ?, ?)`,
			escID, req.OrgID, req.ProjectID, req.EnvID, vkArg, req.LedgerID,
			req.EscrowKind, req.OwnerResourceID, req.BillingPeriodRefMs,
			eText, eMicros, eRem,
			zeroText, int64(0), int64(0),
			zeroText, int64(0), int64(0),
			EscrowStateActive, req.ExpiresAtMs, now, now); iErr != nil {
			return iErr
		}
		loaded, lErr := scanEscrowTx(ctx, tx, req.OrgID, escID)
		if lErr != nil {
			return lErr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func scanEscrowTx(ctx context.Context, tx *dialectTx, orgID, escrowID string) (*BudgetEscrow, error) {
	var e BudgetEscrow
	var vk sql.NullString
	var escText, setText, relText string
	err := tx.QueryRowContext(ctx, `
		SELECT id, org_id, project_id, env_id, virtual_key_id, ledger_id,
			escrow_kind, owner_resource_id, billing_period_ref_ms,
			`+tx.picoTextExpr("escrowed_picos")+`, escrowed_micros, escrowed_pico_rem,
			`+tx.picoTextExpr("settled_picos")+`, settled_micros, settled_pico_rem,
			`+tx.picoTextExpr("released_picos")+`, released_micros, released_pico_rem,
			state, expires_at_ms, created_at_ms, updated_at_ms
		FROM budget_escrows WHERE org_id = ? AND id = ?`, orgID, escrowID).Scan(
		&e.ID, &e.OrgID, &e.ProjectID, &e.EnvID, &vk, &e.LedgerID,
		&e.EscrowKind, &e.OwnerResourceID, &e.BillingPeriodRefMs,
		&escText, new(int64), new(int64),
		&setText, new(int64), new(int64),
		&relText, new(int64), new(int64),
		&e.State, &e.ExpiresAtMs, &e.CreatedAtMs, &e.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if vk.Valid {
		e.VirtualKeyID = vk.String
		e.HasVirtualKeyID = true
	}
	var pErr error
	if e.EscrowedPicos, pErr = parsePicoText(escText); pErr != nil {
		return nil, pErr
	}
	if e.SettledPicos, pErr = parsePicoText(setText); pErr != nil {
		return nil, pErr
	}
	if e.ReleasedPicos, pErr = parsePicoText(relText); pErr != nil {
		return nil, pErr
	}
	return &e, nil
}

// GetBudgetEscrow loads one escrow by id within the tenant org.
func (s *Service) GetBudgetEscrow(ctx context.Context, orgID, escrowID string) (*BudgetEscrow, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(escrowID) == "" {
		return nil, ErrInvalidInput
	}
	var out *BudgetEscrow
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		e, eErr := scanEscrowTx(ctx, tx, orgID, escrowID)
		if eErr != nil {
			return eErr
		}
		out = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReleaseBudgetEscrow returns an untouched escrow as RELEASED_ABORTED.
// RELEASED_ABORTED is restricted strictly to 0-byte pre-dispatch / verified
// 0-execution (BR-037-03): any settled picos, or release without a signed
// 0-egress proof, fails closed with
// ErrPostDispatchEscrowReleaseForbidden.
func (s *Service) ReleaseBudgetEscrow(ctx context.Context, orgID, escrowID string, zeroEgressProof bool) (*BudgetEscrow, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(escrowID) == "" {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	var out *BudgetEscrow
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		e, eErr := scanEscrowTx(ctx, tx, orgID, escrowID)
		if eErr != nil {
			return eErr
		}
		if e.State == EscrowStateReleasedAborted {
			out = e
			return nil
		}
		if e.State != EscrowStateActive {
			return ErrInvalidStateTransition
		}
		if !zeroEgressProof || !e.SettledPicos.IsZero() {
			return ErrPostDispatchEscrowReleaseForbidden
		}
		released := e.EscrowedPicos
		rText, rMicros, rRem, pErr := picoSplit(released)
		if pErr != nil {
			return pErr
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_escrows
			SET state = ?, released_picos = `+tx.picoArgExpr()+`, released_micros = ?, released_pico_rem = ?, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`,
			EscrowStateReleasedAborted, rText, rMicros, rRem, now, orgID, escrowID, EscrowStateActive); uErr != nil {
			return uErr
		}
		e.State = EscrowStateReleasedAborted
		e.ReleasedPicos = released
		e.UpdatedAtMs = now
		out = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SettleBudgetEscrow books settled picos against an active escrow and moves
// it to the accuracy terminal state. Settled may not exceed escrowed.
func (s *Service) SettleBudgetEscrow(ctx context.Context, orgID, escrowID string, settledPicos fixedpoint.Uint128Pico, accuracy string) (*BudgetEscrow, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(escrowID) == "" {
		return nil, ErrInvalidInput
	}
	if err := settledPicos.ValidateRowMicrosBacked(); err != nil {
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
		e, eErr := scanEscrowTx(ctx, tx, orgID, escrowID)
		if eErr != nil {
			return eErr
		}
		if e.State != EscrowStateActive {
			return ErrInvalidStateTransition
		}
		if settledPicos.Cmp(e.EscrowedPicos) > 0 {
			return ErrInvalidInput
		}
		sText, sMicros, sRem, pErr := picoSplit(settledPicos)
		if pErr != nil {
			return pErr
		}
		if _, uErr := tx.ExecContext(ctx, `
			UPDATE budget_escrows
			SET state = ?, settled_picos = `+tx.picoArgExpr()+`, settled_micros = ?, settled_pico_rem = ?, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`,
			state, sText, sMicros, sRem, now, orgID, escrowID, EscrowStateActive); uErr != nil {
			return uErr
		}
		e.State = state
		e.SettledPicos = settledPicos
		e.UpdatedAtMs = now
		out = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// --- Hierarchical budget lifecycle (FEAT-038) ---

// DeleteBudgetLedger retires a budget ledger row. usage_settlements are
// preserved untouched (AC-038-03); deletion is refused while reservations
// still hold funds or any lease slice remains in a conserving state.
func (s *Service) DeleteBudgetLedger(ctx context.Context, orgID, ledgerID string) error {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(ledgerID) == "" {
		return ErrInvalidInput
	}
	return s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		led, lErr := scanLedgerByIDTx(ctx, tx, orgID, ledgerID)
		if lErr != nil {
			return lErr
		}
		if led.ReservedHoldMicros > 0 {
			return ErrInvalidStateTransition
		}
		leases, lErr := listLeasesTx(ctx, tx, orgID, ledgerID)
		if lErr != nil {
			return lErr
		}
		for _, l := range leases {
			// R-4: every conserving state blocks deletion — deleting would
			// cascade-destroy exposure rows (ON DELETE CASCADE).
			if l.State == LeaseStateActive || l.State == LeaseStateLWMDraining ||
				l.State == LeaseStateExpiredUncertainQuarantined ||
				l.State == LeaseStateSettledUnreconciledExposure {
				return ErrInvalidStateTransition
			}
		}
		// R-4: any escrow rows (ON DELETE RESTRICT) also block deletion with
		// a clean conflict instead of an FK 500 at the handler.
		var escrowCount int
		if qErr := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM budget_escrows
			WHERE org_id = ? AND ledger_id = ?`, orgID, ledgerID).Scan(&escrowCount); qErr != nil {
			return qErr
		}
		if escrowCount > 0 {
			return ErrInvalidStateTransition
		}
		_, dErr := tx.ExecContext(ctx, `
			DELETE FROM budget_ledgers WHERE org_id = ? AND id = ?`, orgID, ledgerID)
		if dErr != nil {
			return dErr
		}
		return nil
	})
}

// BurnRateForecast projects ledger exhaustion from settled spend velocity
// over a trailing window (AC-038-02). Velocity is computed from
// usage_settlements total_cost_micros in [windowStartMs, nowMs); the
// projection is pure integer arithmetic (no floats).
type BurnRateForecast struct {
	LedgerID              string
	WindowStartMs         int64
	NowMs                 int64
	WindowSettledMicros   int64
	RemainingMicros       int64 // hard cap - settled (period-born) - carryover
	ProjectedExhaustionMs int64 // 0 when no positive velocity or no remaining budget
	VelocityBps           int64 // window velocity vs prior equal window, bps (10000 = 1x); -1 unknown
}

// ForecastBurnRate evaluates burn velocity and exhaustion projection.
func (s *Service) ForecastBurnRate(ctx context.Context, orgID, ledgerID string, windowMs int64) (*BurnRateForecast, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(ledgerID) == "" || windowMs <= 0 {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	windowStart := now - windowMs
	if windowStart < 0 {
		windowStart = 0
	}
	var out *BurnRateForecast
	err := s.withOrgTx(ctx, orgID, func(tx *dialectTx) error {
		led, lErr := scanLedgerByIDTx(ctx, tx, orgID, ledgerID)
		if lErr != nil {
			return lErr
		}
		var windowSettled, priorSettled int64
		sumIn := func(fromMs, toMs int64) (int64, error) {
			var total sql.NullInt64
			// Scope settlements to the ledger's scope dimension.
			q := `
				SELECT SUM(total_cost_micros) FROM usage_settlements
				WHERE org_id = ? AND settled_at_ms >= ? AND settled_at_ms < ?`
			args := []any{orgID, fromMs, toMs}
			switch led.ScopeType {
			case ScopeProject:
				q += ` AND project_id = ?`
				args = append(args, led.ScopeID)
			case ScopeEnv:
				q += ` AND env_id = ?`
				args = append(args, led.ScopeID)
			case ScopeVirtualKey:
				q += ` AND virtual_key_id = ?`
				args = append(args, led.ScopeID)
			case ScopeOrg:
				// org-wide: no extra predicate.
			}
			if err := tx.QueryRowContext(ctx, q, args...).Scan(&total); err != nil {
				return 0, err
			}
			if !total.Valid {
				return 0, nil
			}
			return total.Int64, nil
		}
		if windowSettled, lErr = sumIn(windowStart, now+1); lErr != nil {
			return lErr
		}
		priorStart := windowStart - windowMs
		if priorStart < 0 {
			priorStart = 0
		}
		if priorSettled, lErr = sumIn(priorStart, windowStart); lErr != nil {
			return lErr
		}
		remaining := led.HardLimitMicros - led.SettledExactMicros - led.SettledEstimatedMicros - led.NegativeCarryoverMicros
		fc := &BurnRateForecast{
			LedgerID:            led.ID,
			WindowStartMs:       windowStart,
			NowMs:               now,
			WindowSettledMicros: windowSettled,
			RemainingMicros:     remaining,
			VelocityBps:         -1,
		}
		if priorSettled > 0 && windowSettled > 0 {
			// bps = window * 10000 / prior, saturating.
			fc.VelocityBps = mulDivInt64Saturating(windowSettled, 10000, priorSettled)
		}
		if windowSettled > 0 && remaining > 0 {
			// ms until exhaustion = remaining * windowMs / windowSettled.
			delta := mulDivInt64Saturating(remaining, windowMs, windowSettled)
			fc.ProjectedExhaustionMs = addInt64Saturating(now, delta)
		}
		out = fc
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// mulDivInt64Saturating computes a*b/c with saturation instead of overflow.
func mulDivInt64Saturating(a, b, c int64) int64 {
	if c <= 0 || a <= 0 || b <= 0 {
		return 0
	}
	hi := a / c
	lo := a % c
	part := hi * b
	if hi > 0 && part/hi != b {
		return 9223372036854775807
	}
	rem := lo * b
	if lo > 0 && rem/lo != b {
		return 9223372036854775807
	}
	return addInt64Saturating(part, rem/c)
}
