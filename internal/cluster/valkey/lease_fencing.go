// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package valkey

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
)

// TP-IMP-0071 (FEAT-037, ADR-CAND-22, COND-PO-03): valkey_run_id failover
// fencing. A VALKEY_LWM_POOL slice is granted bound to the immutable pair
// (fencing_epoch, valkey_run_id). On async replica promotion the new
// primary reports a different run id; Lua admissions bound to the old run
// are rejected immediately (ERR_VALKEY_RUN_ID_CHANGED_FENCED), the
// coordinator degrades to SQL holds (DEGRADED_SQL_FALLBACK, PG-007), and
// the lost slice is quarantined by the ledger coordinator — never silently
// re-admitted against the new primary (CTV-LSE-03).

// ErrValkeyRunIDChangedFenced is the canonical valkey_run_id_changed_fenced
// rejection (HTTP 409), shared with the ledger sentinel.
var ErrValkeyRunIDChangedFenced = ledger.ErrValkeyRunIDChangedFenced

// ErrStaleFencingEpoch mirrors ledger.ErrStaleFencingEpoch for cluster callers.
var ErrStaleFencingEpoch = ledger.ErrStaleFencingEpoch

// ValkeyStatus values reported by the budget coordinator.
const (
	ValkeyStatusHealthy             = "HEALTHY"
	ValkeyStatusDegradedSQLFallback = "DEGRADED_SQL_FALLBACK"
)

// BindLeaseFencing binds the coordinator to the (fencing_epoch,
// valkey_run_id) pair of a freshly granted VALKEY_LWM_POOL slice. Binding a
// new pair clears a prior fenced state only when the run id also changed
// (a new primary with a new grant).
func (b *BudgetCoordinator) BindLeaseFencing(fencingEpoch int64, valkeyRunID string) error {
	if b == nil {
		return fmt.Errorf("valkey: nil budget coordinator")
	}
	valkeyRunID = strings.TrimSpace(valkeyRunID)
	if fencingEpoch < 1 || valkeyRunID == "" || len(valkeyRunID) > 64 {
		return fmt.Errorf("%w: fencing epoch >= 1 and valkey_run_id (<=64) required", ErrInvalidKeyComponent)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.boundRunID != "" && b.boundRunID != valkeyRunID && b.lwmFenced.Load() {
		// New primary + new grant: accept the new binding and unfence.
		b.lwmFenced.Store(false)
		b.degraded.Store(false)
	}
	b.boundRunID = valkeyRunID
	b.boundEpoch = fencingEpoch
	// O-3: a same-run rebind while fenced must not report HEALTHY; status
	// and fence state always agree.
	if b.lwmFenced.Load() {
		b.setValkeyStatusLocked(ValkeyStatusDegradedSQLFallback)
	} else {
		b.setValkeyStatusLocked(ValkeyStatusHealthy)
	}
	return nil
}

// BoundLeaseFencing returns the currently bound (epoch, run id).
func (b *BudgetCoordinator) BoundLeaseFencing() (int64, string) {
	if b == nil {
		return 0, ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.boundEpoch, b.boundRunID
}

// ValkeyStatus reports HEALTHY or DEGRADED_SQL_FALLBACK for PG-007 surfacing.
func (b *BudgetCoordinator) ValkeyStatus() string {
	if b == nil {
		return ValkeyStatusDegradedSQLFallback
	}
	b.valkeyStatusMu.RLock()
	defer b.valkeyStatusMu.RUnlock()
	if b.valkeyStatus == "" {
		if b.IsDegraded() {
			return ValkeyStatusDegradedSQLFallback
		}
		return ValkeyStatusHealthy
	}
	return b.valkeyStatus
}

func (b *BudgetCoordinator) setValkeyStatusLocked(status string) {
	b.valkeyStatusMu.Lock()
	defer b.valkeyStatusMu.Unlock()
	b.valkeyStatus = status
}

// FenceOnRunIDChange is the Go-side guard evaluated before every LWM pool
// admission. mismatched or missing current run id against a bound slice
// fences the pool: degraded SQL fallback engages and
// ErrValkeyRunIDChangedFenced is returned so the caller quarantines the
// lost slice through the ledger coordinator (CTV-LSE-03). A stale epoch
// presentation yields ErrStaleFencingEpoch.
func (b *BudgetCoordinator) FenceOnRunIDChange(currentRunID string, presentedEpoch int64) error {
	if b == nil {
		return fmt.Errorf("%w: nil budget coordinator", ErrValkeyRunIDChangedFenced)
	}
	b.mu.Lock()
	boundRunID, boundEpoch := b.boundRunID, b.boundEpoch
	b.mu.Unlock()
	if boundRunID == "" {
		return nil // unbound legacy hold path
	}
	currentRunID = strings.TrimSpace(currentRunID)
	if currentRunID == "" || currentRunID != boundRunID {
		b.lwmFenced.Store(true)
		b.degraded.Store(true)
		b.setValkeyStatusLocked(ValkeyStatusDegradedSQLFallback)
		return fmt.Errorf("%w: valkey_run_id changed since lease grant", ErrValkeyRunIDChangedFenced)
	}
	if presentedEpoch != 0 && presentedEpoch < boundEpoch {
		return fmt.Errorf("%w: presented=%d bound=%d", ErrStaleFencingEpoch, presentedEpoch, boundEpoch)
	}
	return nil
}

// IsLWMFenced reports whether the bound LWM slice has been fenced.
func (b *BudgetCoordinator) IsLWMFenced() bool {
	return b != nil && b.lwmFenced.Load()
}

// luaLWMAdmitScript admits a hold against the VALKEY_LWM_POOL slice only
// when the server-side run id and fencing epoch still match the grant.
// KEYS: [1] run_key (tp:v1:{org}:budget:lwm_run:<ledger>),
//
//	[2] hold_key (tp:v1:{org}:budget:hold:<ledger>),
//	[3] req_key (tp:v1:{org}:budget:req:<reservation>)
//
// ARGV: [1] expected_run_id, [2] fencing_epoch, [3] ceiling, [4] persisted,
//
//	[5] est_micro, [6] ttl_ms
//
// Returns: {code, active_hold} code 1 admitted, 0 ceiling, -2 run fenced, -3 stale epoch.
const luaLWMAdmitScript = `
local runKey = KEYS[1]
local holdKey = KEYS[2]
local reqKey = KEYS[3]
local expectedRun = ARGV[1]
local epoch = tonumber(ARGV[2])
local ceiling = tonumber(ARGV[3])
local persisted = tonumber(ARGV[4])
local est = tonumber(ARGV[5])
local ttlMs = tonumber(ARGV[6])
local curHold = tonumber(redis.call('HGET', holdKey, 'active_micro_usd')) or 0
-- O-4 decision: idempotency replay precedes fencing checks. A retry of an
-- already-admitted reservation returns its original admission outcome
-- instead of a fence error; fencing gates only NEW admissions.
local existing = tonumber(redis.call('GET', reqKey))
if existing then
	return {1, curHold}
end
local boundRun = redis.call('GET', runKey)
if not boundRun or boundRun ~= expectedRun then
	return {-2, curHold}
end
local boundEpoch = tonumber(redis.call('HGET', holdKey, 'fencing_epoch')) or 0
if boundEpoch > 0 and epoch < boundEpoch then
	return {-3, curHold}
end
if persisted + curHold + est > ceiling then
	return {0, curHold}
end
local nextHold = redis.call('HINCRBY', holdKey, 'active_micro_usd', est)
redis.call('HSET', holdKey, 'fencing_epoch', tostring(epoch))
redis.call('SET', reqKey, tostring(est), 'PX', ttlMs)
redis.call('PEXPIRE', holdKey, ttlMs * 2)
return {1, nextHold}
`

// LWMAdmitRequest is one VALKEY_LWM_POOL admission attempt bound to a lease.
type LWMAdmitRequest struct {
	OrgID               string
	LedgerID            string
	ReservationID       string
	FencingEpoch        int64
	ExpectedValkeyRunID string
	CeilingMicroUSD     int64
	PersistedSpentMicro int64
	EstimatedMicroUSD   int64
	HoldTTLMs           int64
}

// AcquireLWMSlice attempts a fenced LWM-pool admission. The Go-side
// IsLWMFenced pre-check is intentionally stricter than the Lua script's
// replay-first decision: a coordinator that observed a run-id change
// rejects everything until rebind, while the script's replay path covers
// server-side races where the coordinator has not yet observed the change.
// NOTE: no
// production gateway caller is wired yet (downstream slice); CTV-LSE-03
// proves coordinator+ledger fencing semantics, not hot-path admission. Run-id mismatch
// returns ErrValkeyRunIDChangedFenced and degrades the coordinator to SQL
// fallback; the caller must then quarantine the lost slice via the ledger
// (ledger.Service.FenceBudgetLease) — this method never falls back silently
// for a fenced slice, because silent fallback would double-spend the lost
// RAM holds (CTV-LSE-03: unauthorized_overrun_micros = 0).
func (b *BudgetCoordinator) AcquireLWMSlice(ctx context.Context, req LWMAdmitRequest) (HoldOutcome, error) {
	if req.OrgID == "" || req.LedgerID == "" || req.ReservationID == "" || req.FencingEpoch < 1 ||
		strings.TrimSpace(req.ExpectedValkeyRunID) == "" {
		return HoldOutcome{}, fmt.Errorf("%w: org, ledger, reservation, epoch and valkey_run_id required", ErrInvalidKeyComponent)
	}
	if b.IsLWMFenced() {
		return HoldOutcome{}, fmt.Errorf("%w: LWM slice fenced until rebind", ErrValkeyRunIDChangedFenced)
	}
	if err := b.FenceOnRunIDChange(req.ExpectedValkeyRunID, req.FencingEpoch); err != nil {
		// Go-side guard already knows the presented run id differs from the
		// bound one only when bound; when unbound, trust the Lua result below.
		if b.IsLWMFenced() {
			return HoldOutcome{}, err
		}
		if errors.Is(err, ErrStaleFencingEpoch) {
			return HoldOutcome{}, err
		}
	}
	ttlMs := req.HoldTTLMs
	if ttlMs <= 0 {
		ttlMs = defaultBudgetHoldTTLMs
	}
	runKey, err := Key(req.OrgID, "budget", "lwm_run:"+req.LedgerID)
	if err != nil {
		return HoldOutcome{}, err
	}
	holdKey, err := Key(req.OrgID, "budget", "hold:"+req.LedgerID)
	if err != nil {
		return HoldOutcome{}, err
	}
	reqKey, err := Key(req.OrgID, "budget", "req:"+req.ReservationID)
	if err != nil {
		return HoldOutcome{}, err
	}
	if b.client != nil && b.client.raw != nil {
		res, lerr := b.client.EvalLua(ctx, luaLWMAdmitScript, []string{runKey, holdKey, reqKey},
			req.ExpectedValkeyRunID,
			strconv.FormatInt(req.FencingEpoch, 10),
			strconv.FormatInt(req.CeilingMicroUSD, 10),
			strconv.FormatInt(req.PersistedSpentMicro, 10),
			strconv.FormatInt(req.EstimatedMicroUSD, 10),
			strconv.FormatInt(ttlMs, 10),
		)
		if lerr != nil {
			if IsCrossSlotError(lerr) {
				return HoldOutcome{}, fmt.Errorf("%w: %v", ErrCrossOrgKeyViolation, lerr)
			}
			b.degraded.Store(true)
			b.setValkeyStatusLocked(ValkeyStatusDegradedSQLFallback)
			return b.acquireHoldPostgresFallback(ctx, HoldRequest{
				OrgID: req.OrgID, LedgerID: req.LedgerID, ReservationID: req.ReservationID,
				CeilingMicroUSD: req.CeilingMicroUSD, PersistedSpentMicro: req.PersistedSpentMicro,
				EstimatedMicroUSD: req.EstimatedMicroUSD, HoldTTLMs: ttlMs,
			})
		}
		arr, perr := res.AsIntSlice()
		if perr != nil || len(arr) < 2 {
			return HoldOutcome{}, fmt.Errorf("valkey: unexpected LWM admit reply: %w", perr)
		}
		switch arr[0] {
		case -2:
			b.lwmFenced.Store(true)
			b.degraded.Store(true)
			b.setValkeyStatusLocked(ValkeyStatusDegradedSQLFallback)
			return HoldOutcome{ActiveHoldMicroUSD: arr[1]}, fmt.Errorf("%w: server run id changed", ErrValkeyRunIDChangedFenced)
		case -3:
			return HoldOutcome{ActiveHoldMicroUSD: arr[1]}, fmt.Errorf("%w: server epoch advanced", ErrStaleFencingEpoch)
		case 0:
			return HoldOutcome{Allowed: false, ActiveHoldMicroUSD: arr[1]}, ErrBudgetCeilingExceeded
		case 1:
			b.degraded.Store(false)
			b.adjustLocalHold(req.OrgID, req.LedgerID, req.EstimatedMicroUSD, 1)
			return HoldOutcome{Allowed: true, ActiveHoldMicroUSD: arr[1]}, nil
		default:
			return HoldOutcome{}, fmt.Errorf("valkey: unexpected LWM admit code %d", arr[0])
		}
	}
	// No Valkey client: SQL fallback is the documented degraded path.
	b.degraded.Store(true)
	b.setValkeyStatusLocked(ValkeyStatusDegradedSQLFallback)
	return b.acquireHoldPostgresFallback(ctx, HoldRequest{
		OrgID: req.OrgID, LedgerID: req.LedgerID, ReservationID: req.ReservationID,
		CeilingMicroUSD: req.CeilingMicroUSD, PersistedSpentMicro: req.PersistedSpentMicro,
		EstimatedMicroUSD: req.EstimatedMicroUSD, HoldTTLMs: ttlMs,
	})
}
