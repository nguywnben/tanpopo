// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package reconcile

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/nguywnben/tanpopo/internal/finops/rollup"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"golang.org/x/crypto/hkdf"
)

// Period seal states (finops_period_seals.state CHECK constraint).
const StatePeriodSealedGatewayMetered = "PERIOD_SEALED_GATEWAY_METERED"

var (
	// ErrPendingFinalSettlements fences sealing while active holds or
	// escrows carry the period (HTTP 409 pending_final_settlements).
	ErrPendingFinalSettlements = errors.New("reconcile: pending_final_settlements")
	// ErrUnreviewedUnreconciledSpend fences sealing while unreconciled
	// settlements remain in the period (HTTP 409
	// unreviewed_unreconciled_spend).
	ErrUnreviewedUnreconciledSpend = errors.New("reconcile: unreviewed_unreconciled_spend")
	// ErrSealImmutable rejects re-sealing or mutating a sealed period
	// (canonical error period_seal_immutable).
	ErrSealImmutable = errors.New("reconcile: period_seal_immutable")
	// ErrInvalidSignature rejects receipt verification failures
	// (offline verifier exit-22 class).
	ErrInvalidSignature = errors.New("reconcile: INVALID_SIGNATURE")
	// ErrMerkleMismatch rejects stored seals whose recomputed period
	// totals diverge from the signed receipt (SA-M2 recompute prong).
	ErrMerkleMismatch = errors.New("reconcile: merkle_root_mismatch")
)

// SealRequest specifies one period seal.
type SealRequest struct {
	OrgID       string
	LedgerID    string
	PrincipalID string
	KeyID       string
	PrivateKey  ed25519.PrivateKey
}

// PeriodSeal is one finops_period_seals row.
type PeriodSeal struct {
	ID                          string
	OrgID                       string
	LedgerID                    string
	PeriodStartMs               int64
	PeriodEndMs                 int64
	BillingTimezone             string
	SettledActualPicos          string
	SettledActualFloorMicros    *int64
	SettledEstimatedPicos       string
	SettledEstimatedFloorMicros *int64
	SettledUnreconciledPicos    string
	TotalCostPicos              string
	TotalFloorMicros            *int64
	TotalPicoRem                int64
	MicrosProjectionOverflowed  bool
	SettlementRowCount          int64
	State                       string
	ReceiptJCSJSON              string
	ReceiptJCSHA256             string
	KeyID                       string
	SignatureB64                string
	SealedByPrincipalID         string
	SealedAtMs                  int64
}

// VerifyReceipt verifies an Ed25519 signature over the RFC 8785 JCS
// canonicalization of receiptJCS. Any mismatch is ErrInvalidSignature.
func VerifyReceipt(receiptJCS []byte, sigB64 string, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: bad public key", ErrInvalidSignature)
	}
	canonical, err := jcs.CanonicalizeJSON(receiptJCS)
	if err != nil {
		return fmt.Errorf("%w: uncanonical receipt: %v", ErrInvalidSignature, err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: bad signature encoding", ErrInvalidSignature)
	}
	if !ed25519.Verify(pub, append([]byte(sealDomainPrefix), canonical...), sig) {
		return ErrInvalidSignature
	}
	return nil
}

// sealDomainPrefix domain-separates seal signatures from every other
// signer in the binary (SA-L1): the witness key never signs raw JCS
// receipts directly.
const sealDomainPrefix = "tanpopo-finops-period-seal-v1\n"

// sealSubkey derives the dedicated FinOps seal signing key from the
// witness key seed via HKDF (same pattern as the WIF key separation).
func sealSubkey(priv ed25519.PrivateKey) (ed25519.PrivateKey, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, ErrInvalidInput
	}
	r := hkdf.New(sha256.New, priv.Seed(), nil, []byte("tanpopo-finops-period-seal-v1"))
	seed := make([]byte, ed25519.SeedSize)
	if _, err := io.ReadFull(r, seed); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// SealPublicKey returns the public half of the derived seal subkey for
// a witness private key. VerifyReceipt expects this key, not the raw
// witness public key.
func SealPublicKey(priv ed25519.PrivateKey) ed25519.PublicKey {
	sub, err := sealSubkey(priv)
	if err != nil {
		return nil
	}
	pub, _ := sub.Public().(ed25519.PublicKey)
	return pub
}

// SignReceiptJCS signs canonical receipt bytes with the derived seal
// subkey and domain prefix, returning standard base64 (88 chars).
// Shared by SealPeriod and offline tooling/tests.
func SignReceiptJCS(priv ed25519.PrivateKey, canonical []byte) (string, error) {
	subkey, err := sealSubkey(priv)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(subkey, append([]byte(sealDomainPrefix), canonical...))
	return base64.StdEncoding.EncodeToString(sig), nil
}

func hourlyMerkleRoot(leaves []string) string {
	if len(leaves) == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	level := make([][]byte, len(leaves))
	for i, h := range leaves {
		b, err := hex.DecodeString(h)
		if err != nil {
			sum := sha256.Sum256([]byte(h))
			level[i] = sum[:]
			continue
		}
		level[i] = b
	}
	for len(level) > 1 {
		var next [][]byte
		for i := 0; i < len(level); i += 2 {
			r := level[i]
			if i+1 < len(level) {
				r = level[i+1]
			}
			h := sha256.New()
			h.Write([]byte{0x01})
			h.Write(level[i])
			h.Write(r)
			next = append(next, h.Sum(nil))
		}
		level = next
	}
	return hex.EncodeToString(level[0])
}

type sealTotals struct {
	actual     fixedpoint.Uint128Pico
	estimated  fixedpoint.Uint128Pico
	unrec      fixedpoint.Uint128Pico
	rowCount   int64
	leaves     []string
	merkleRoot string
}

// computeSealTotalsTx aggregates leaf settlements attributed to the
// period (stamped ref, else settled-in-window), segregated by accuracy,
// with hourly Merkle leaves. Shared by SealPeriod and the
// recompute-on-verify path (SA-M2/R1).
func (s *Service) computeSealTotalsTx(ctx context.Context, tx *sql.Tx, orgID string, periodStart, periodEnd int64) (sealTotals, error) {
	rows, qErr := tx.QueryContext(ctx, port.Rebind(s.dialect, `
	SELECT id, settled_at_ms, usage_accuracy, total_cost_picos, total_cost_micros
	FROM usage_settlements
	WHERE org_id = ?
	  AND `+leafPredicate(s.dialect)+` AND (billing_period_ref_ms = ? OR (billing_period_ref_ms = 0 AND settled_at_ms >= ? AND settled_at_ms < ?))
	ORDER BY settled_at_ms ASC, id ASC`), orgID, periodStart, periodStart, periodEnd)
	if qErr != nil {
		return sealTotals{}, qErr
	}
	type hourAgg struct {
		actual, estimated, unrec fixedpoint.Uint128Pico
		count                    int64
	}
	hours := map[int64]*hourAgg{}
	var hourStarts []int64
	var actual, estimated, unrec fixedpoint.Uint128Pico
	var rowCount int64
	for rows.Next() {
		var id, accuracy string
		var settledAt, micros int64
		var rawPicos any
		if sErr := rows.Scan(&id, &settledAt, &accuracy, &rawPicos, &micros); sErr != nil {
			_ = rows.Close()
			return sealTotals{}, sErr
		}
		picos, pErr := rollup.SettlementPicos(rawPicos, micros)
		if pErr != nil {
			_ = rows.Close()
			return sealTotals{}, pErr
		}
		hour := rollup.FloorHourMs(settledAt)
		ha, ok := hours[hour]
		if !ok {
			ha = &hourAgg{}
			hours[hour] = ha
			hourStarts = append(hourStarts, hour)
		}
		ha.count++
		rowCount++
		switch accuracy {
		case "EXACT", "ACTUAL":
			v, aErr := actual.AddPersistable(picos)
			if aErr != nil {
				_ = rows.Close()
				return sealTotals{}, aErr
			}
			actual = v
			v2, aErr := ha.actual.AddPersistable(picos)
			if aErr != nil {
				_ = rows.Close()
				return sealTotals{}, aErr
			}
			ha.actual = v2
		case "ESTIMATED":
			v, aErr := estimated.AddPersistable(picos)
			if aErr != nil {
				_ = rows.Close()
				return sealTotals{}, aErr
			}
			estimated = v
			v2, aErr := ha.estimated.AddPersistable(picos)
			if aErr != nil {
				_ = rows.Close()
				return sealTotals{}, aErr
			}
			ha.estimated = v2
		case "UNRECONCILED":
			v, aErr := unrec.AddPersistable(picos)
			if aErr != nil {
				_ = rows.Close()
				return sealTotals{}, aErr
			}
			unrec = v
			v2, aErr := ha.unrec.AddPersistable(picos)
			if aErr != nil {
				_ = rows.Close()
				return sealTotals{}, aErr
			}
			ha.unrec = v2
		case "UNMETERED_FLAGGED":
			// Counted in row_count; carries no money by definition.
		default:
			_ = rows.Close()
			return sealTotals{}, fmt.Errorf("reconcile: unknown usage_accuracy %q", accuracy)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return sealTotals{}, rErr
	}
	_ = rows.Close()
	sort.Slice(hourStarts, func(i, j int) bool { return hourStarts[i] < hourStarts[j] })
	var leaves []string
	for _, h := range hourStarts {
		ha := hours[h]
		leafDoc := map[string]any{
			"actual_picos":       pad38(ha.actual),
			"bucket_start_ms":    h,
			"estimated_picos":    pad38(ha.estimated),
			"row_count":          ha.count,
			"unreconciled_picos": pad38(ha.unrec),
		}
		canonical, cErr := jcs.CanonicalizeValue(leafDoc)
		if cErr != nil {
			return sealTotals{}, cErr
		}
		sum := sha256.Sum256(canonical)
		leaves = append(leaves, hex.EncodeToString(sum[:]))
	}
	merkleRoot := hourlyMerkleRoot(leaves)
	return sealTotals{
		actual: actual, estimated: estimated, unrec: unrec,
		rowCount: rowCount, leaves: leaves, merkleRoot: merkleRoot,
	}, nil
}

// SealPeriod signs the gateway-metered receipt for one budget ledger's
// period (LC-05): RFC 8785 JCS + Ed25519 over segregated pico totals and
// hourly Merkle roots. Sealing fails closed while active holds/escrows
// carry the period (409 pending_final_settlements) or unreviewed
// unreconciled settlements remain (409 unreviewed_unreconciled_spend).
// The receipt carries zero PII/prompts and the BRULE-035 scope notice:
// gateway-metered figures are never vendor-invoiced figures.
func (s *Service) SealPeriod(ctx context.Context, req SealRequest) (*PeriodSeal, error) {
	if strings.TrimSpace(req.OrgID) == "" || strings.TrimSpace(req.LedgerID) == "" ||
		strings.TrimSpace(req.PrincipalID) == "" || len(req.PrivateKey) != ed25519.PrivateKeySize ||
		strings.TrimSpace(req.KeyID) == "" {
		return nil, ErrInvalidInput
	}
	now := s.nowMs()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, req.OrgID); err != nil {
		return nil, err
	}
	var periodStart, periodEnd int64
	var tzName string
	// SA-M2 atomicity: lock the ledger row first so settlement writers
	// (which lock the same row in the ledger service) cannot commit
	// after the fence reads but before the seal commits. SQLite takes
	// the equivalent serialization via the writer DSN _txlock=immediate.
	lockSuffix := ""
	if s.dialect == port.DialectPostgres {
		lockSuffix = " FOR UPDATE"
	}
	lErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT period_start_ms, period_end_ms, billing_timezone
		FROM budget_ledgers WHERE org_id = ? AND id = ?`+lockSuffix), req.OrgID, req.LedgerID).
		Scan(&periodStart, &periodEnd, &tzName)
	if errors.Is(lErr, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if lErr != nil {
		return nil, lErr
	}
	if strings.TrimSpace(tzName) == "" {
		tzName = "UTC"
	}
	// Already sealed?
	var existingID string
	eErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT id FROM finops_period_seals WHERE org_id = ? AND ledger_id = ? AND period_start_ms = ?`),
		req.OrgID, req.LedgerID, periodStart).Scan(&existingID)
	if eErr == nil {
		return nil, ErrSealImmutable
	}
	if !errors.Is(eErr, sql.ErrNoRows) {
		return nil, eErr
	}
	// Attribution predicate: reservation-stamped rows pin to their
	// billing_period_ref_ms; unstamped legacy rows attribute by
	// settled/created instant inside the window (half-open).
	var pending int64
	pErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT
		  (SELECT COUNT(*) FROM budget_reservations
		    WHERE org_id = ? AND state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING', 'ESCROW_ACTIVE')
		      AND (billing_period_ref_ms = ? OR (billing_period_ref_ms = 0 AND created_at_ms >= ? AND created_at_ms < ?)))
		  + (SELECT COUNT(*) FROM budget_escrows
		    WHERE org_id = ? AND state = 'ESCROW_ACTIVE'
		      AND (billing_period_ref_ms = ? OR (billing_period_ref_ms = 0 AND ledger_id = ?)))`),
		req.OrgID, periodStart, periodStart, periodEnd, req.OrgID, periodStart, req.LedgerID).Scan(&pending)
	if pErr != nil {
		return nil, pErr
	}
	if pending > 0 {
		return nil, ErrPendingFinalSettlements
	}
	var unreviewed int64
	uErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT COUNT(*) FROM usage_settlements
		WHERE org_id = ? AND usage_accuracy = 'UNRECONCILED'
		  AND (billing_period_ref_ms = ? OR (billing_period_ref_ms = 0 AND settled_at_ms >= ? AND settled_at_ms < ?))`),
		req.OrgID, periodStart, periodStart, periodEnd).Scan(&unreviewed)
	if uErr != nil {
		return nil, uErr
	}
	if unreviewed > 0 {
		return nil, ErrUnreviewedUnreconciledSpend
	}

	totals, tErr2 := s.computeSealTotalsTx(ctx, tx, req.OrgID, periodStart, periodEnd)
	if tErr2 != nil {
		return nil, tErr2
	}
	actual, estimated, unrec := totals.actual, totals.estimated, totals.unrec
	rowCount := totals.rowCount
	leaves := totals.leaves
	merkleRoot := totals.merkleRoot
	total, tErr := actual.AddPersistable(estimated)
	if tErr != nil {
		return nil, tErr
	}
	total, tErr = total.AddPersistable(unrec)
	if tErr != nil {
		return nil, tErr
	}
	actualFloor, aOv := floorMicros(actual)
	estFloor, eOv := floorMicros(estimated)
	totalFloor, tOv := floorMicros(total)
	_, totalRem, _ := fixedpoint.SplitBigIntMicrosAndRem(total)
	overflowed := aOv || eOv || tOv

	receipt := map[string]any{
		"billing_timezone":           tzName,
		"hourly_leaf_count":          int64(len(leaves)),
		"hourly_merkle_root":         merkleRoot,
		"ledger_id":                  req.LedgerID,
		"org_id":                     req.OrgID,
		"period_end_ms":              periodEnd,
		"period_start_ms":            periodStart,
		"scope_notice":               "gateway-metered only; not a vendor invoice (BRULE-035)",
		"sealed_at_ms":               now,
		"sealed_by_principal_id":     req.PrincipalID,
		"settled_actual_picos":       pad38(actual),
		"settled_estimated_picos":    pad38(estimated),
		"settlement_row_count":       rowCount,
		"settled_unreconciled_picos": pad38(unrec),
		"state":                      StatePeriodSealedGatewayMetered,
		"total_cost_picos":           pad38(total),
	}
	canonical, cErr := jcs.CanonicalizeValue(receipt)
	if cErr != nil {
		return nil, cErr
	}
	receiptSum := sha256.Sum256(canonical)
	sigB64, sigErr := SignReceiptJCS(req.PrivateKey, canonical)
	if sigErr != nil {
		return nil, sigErr
	}
	sealID := deterministicID("fse_", req.OrgID, req.LedgerID, fmt.Sprint(periodStart))

	if _, iErr := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO finops_period_seals (
			id, org_id, ledger_id, period_start_ms, period_end_ms, billing_timezone,
			settled_actual_picos, settled_actual_floor_micros, settled_estimated_picos, settled_estimated_floor_micros,
			settled_unreconciled_picos, total_cost_picos, total_floor_micros, total_pico_rem,
			micros_projection_overflowed, settlement_row_count, state, receipt_jcs_json, receipt_jcs_sha256,
			ed25519_key_id, ed25519_sig_b64, sealed_by_principal_id, sealed_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		sealID, req.OrgID, req.LedgerID, periodStart, periodEnd, tzName,
		pad38(actual), actualFloor, pad38(estimated), estFloor,
		pad38(unrec), pad38(total), totalFloor, totalRem,
		boolArg(s.dialect, overflowed), rowCount, StatePeriodSealedGatewayMetered,
		string(canonical), hex.EncodeToString(receiptSum[:]),
		req.KeyID, sigB64, req.PrincipalID, now); iErr != nil {
		if strings.Contains(iErr.Error(), "finops_period_seals_immutable") || strings.Contains(strings.ToLower(iErr.Error()), "unique") || strings.Contains(iErr.Error(), "23505") {
			return nil, ErrSealImmutable
		}
		return nil, iErr
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PeriodSeal{
		ID: sealID, OrgID: req.OrgID, LedgerID: req.LedgerID,
		PeriodStartMs: periodStart, PeriodEndMs: periodEnd, BillingTimezone: tzName,
		SettledActualPicos: pad38(actual), SettledActualFloorMicros: actualFloor,
		SettledEstimatedPicos: pad38(estimated), SettledEstimatedFloorMicros: estFloor,
		SettledUnreconciledPicos: pad38(unrec), TotalCostPicos: pad38(total),
		TotalFloorMicros: totalFloor, TotalPicoRem: totalRem,
		MicrosProjectionOverflowed: overflowed, SettlementRowCount: rowCount,
		State: StatePeriodSealedGatewayMetered, ReceiptJCSJSON: string(canonical),
		ReceiptJCSHA256: hex.EncodeToString(receiptSum[:]), KeyID: req.KeyID,
		SignatureB64: sigB64, SealedByPrincipalID: req.PrincipalID, SealedAtMs: now,
	}, nil
}

const sealColumns = `
	id, org_id, ledger_id, period_start_ms, period_end_ms, billing_timezone,
	settled_actual_picos, settled_actual_floor_micros, settled_estimated_picos, settled_estimated_floor_micros,
	settled_unreconciled_picos, total_cost_picos, total_floor_micros, total_pico_rem,
	micros_projection_overflowed, settlement_row_count, state, receipt_jcs_json, receipt_jcs_sha256,
	ed25519_key_id, ed25519_sig_b64, sealed_by_principal_id, sealed_at_ms`

func scanSealRow(row interface{ Scan(...any) error }) (*PeriodSeal, error) {
	var seal PeriodSeal
	var aF, eF, tF sql.NullInt64
	var ov any
	var receiptRaw any
	err := row.Scan(&seal.ID, &seal.OrgID, &seal.LedgerID, &seal.PeriodStartMs, &seal.PeriodEndMs, &seal.BillingTimezone,
		&seal.SettledActualPicos, &aF, &seal.SettledEstimatedPicos, &eF,
		&seal.SettledUnreconciledPicos, &seal.TotalCostPicos, &tF, &seal.TotalPicoRem,
		&ov, &seal.SettlementRowCount, &seal.State, &receiptRaw, &seal.ReceiptJCSHA256,
		&seal.KeyID, &seal.SignatureB64, &seal.SealedByPrincipalID, &seal.SealedAtMs)
	if err != nil {
		return nil, err
	}
	switch v := receiptRaw.(type) {
	case string:
		seal.ReceiptJCSJSON = v
	case []byte:
		seal.ReceiptJCSJSON = string(v)
	default:
		seal.ReceiptJCSJSON = fmt.Sprint(v)
	}
	seal.SettledActualPicos = normalizePicoString(seal.SettledActualPicos)
	seal.SettledEstimatedPicos = normalizePicoString(seal.SettledEstimatedPicos)
	seal.SettledUnreconciledPicos = normalizePicoString(seal.SettledUnreconciledPicos)
	seal.TotalCostPicos = normalizePicoString(seal.TotalCostPicos)
	if aF.Valid {
		v := aF.Int64
		seal.SettledActualFloorMicros = &v
	}
	if eF.Valid {
		v := eF.Int64
		seal.SettledEstimatedFloorMicros = &v
	}
	if tF.Valid {
		v := tF.Int64
		seal.TotalFloorMicros = &v
	}
	seal.MicrosProjectionOverflowed = truthy(ov)
	return &seal, nil
}

// GetSeal returns one seal by id within the org.
func (s *Service) GetSeal(ctx context.Context, orgID, sealID string) (*PeriodSeal, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	row := tx.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT `+sealColumns+` FROM finops_period_seals WHERE org_id = ? AND id = ?`), orgID, sealID)
	seal, sErr := scanSealRow(row)
	if errors.Is(sErr, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if sErr != nil {
		return nil, sErr
	}
	return seal, nil
}

// ListSeals returns seals for the org, optionally filtered by ledger.
func (s *Service) ListSeals(ctx context.Context, orgID, ledgerID string) ([]PeriodSeal, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	q := `SELECT ` + sealColumns + ` FROM finops_period_seals WHERE org_id = ?`
	args := []any{orgID}
	if strings.TrimSpace(ledgerID) != "" {
		q += ` AND ledger_id = ?`
		args = append(args, ledgerID)
	}
	q += ` ORDER BY period_start_ms DESC, sealed_at_ms DESC`
	rows, qErr := tx.QueryContext(ctx, port.Rebind(s.dialect, q), args...)
	if qErr != nil {
		return nil, qErr
	}
	defer rows.Close()
	out := []PeriodSeal{}
	for rows.Next() {
		seal, sErr := scanSealRow(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, *seal)
	}
	return out, rows.Err()
}

// VerifyStoredSeal verifies a stored seal end-to-end (SA-M2 recompute
// prong): signature over the JCS receipt, then fresh recomputation of
// the period's leaf totals and hourly Merkle root compared against the
// signed receipt. Divergence after sealing (e.g. a settlement inserted
// into a sealed period) fails with ErrMerkleMismatch instead of
// reporting a stale-but-valid signature.
func (s *Service) VerifyStoredSeal(ctx context.Context, orgID, sealID string, pub ed25519.PublicKey) error {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(sealID) == "" {
		return ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	row := tx.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT `+sealColumns+` FROM finops_period_seals WHERE org_id = ? AND id = ?`), orgID, sealID)
	seal, sErr := scanSealRow(row)
	if errors.Is(sErr, sql.ErrNoRows) {
		return ErrNotFound
	}
	if sErr != nil {
		return sErr
	}
	if vErr := VerifyReceipt([]byte(seal.ReceiptJCSJSON), seal.SignatureB64, pub); vErr != nil {
		return vErr
	}
	totals, tErr := s.computeSealTotalsTx(ctx, tx, orgID, seal.PeriodStartMs, seal.PeriodEndMs)
	if tErr != nil {
		return tErr
	}
	var receiptDoc map[string]any
	if jErr := json.Unmarshal([]byte(seal.ReceiptJCSJSON), &receiptDoc); jErr != nil {
		return fmt.Errorf("%w: unreadable receipt", ErrMerkleMismatch)
	}
	receiptRoot, _ := receiptDoc["hourly_merkle_root"].(string)
	if pad38(totals.actual) != seal.SettledActualPicos ||
		pad38(totals.estimated) != seal.SettledEstimatedPicos ||
		pad38(totals.unrec) != seal.SettledUnreconciledPicos ||
		totals.rowCount != seal.SettlementRowCount ||
		totals.merkleRoot != receiptRoot {
		return ErrMerkleMismatch
	}
	return nil
}
