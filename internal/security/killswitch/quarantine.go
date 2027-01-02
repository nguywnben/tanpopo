// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package killswitch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// EmergencyEvent is the post-commit cluster broadcast payload
// (TP-IMP-0053/FND-008). Delivery is best-effort by design: peers that
// miss the broadcast converge via the DB-epoch fallback (snapshot
// watcher -> RefreshFromDB), so a publish failure never fails the
// already-committed containment transaction.
type EmergencyEvent struct {
	Action        string // "TRIGGER" or "CLEAR"
	KillSwitchID  string
	Level         Level
	TargetID      string
	OrgID         string
	TriggeredAtMs int64
}

// quarantineTxState mirrors the installer SM-01 states that may enter
// QUARANTINED; terminal states (UNINSTALLED, REJECTED_INVALID,
// CANCELLED) cannot be quarantined.
var quarantinableStates = map[string]bool{
	"DISCOVERED":                  true,
	"VERIFYING":                   true,
	"STAGED_PENDING_CONSENT":      true,
	"PENDING_PERMISSION_APPROVAL": true,
	"INSTALLED_DISABLED":          true,
	"ENABLED_ACTIVE":              true,
	"UPDATING_PENDING_RECONSENT":  true,
	"DRAINING":                    true,
	"ROLLED_BACK":                 true,
}

// ErrInstallationNotQuarantinable reports a terminal installation state
// that cannot enter QUARANTINED.
var ErrInstallationNotQuarantinable = errors.New("killswitch: extension installation cannot be quarantined from its current state")

func (r *Registry) broadcastLocked(ev EmergencyEvent) {
	if r.emergencyBroadcast == nil {
		return
	}
	// Best-effort post-commit publish: the DB-epoch fallback bounds the
	// damage of a lost broadcast to one poll interval.
	_ = r.emergencyBroadcast(context.Background(), ev)
}

// TriggerExtensionQuarantine atomically quarantines a global extension
// installation inside the SAME transaction as the emergency kill-switch
// barrier (TP-IMP-0053/FND-008): installation state flip (+version),
// emergency_kill_switches row, config_changelog rows, SYSTEM audit
// events, and exactly one deduplicated webhook fanout (the serve-side
// recorder expands it to one outbox row per affected org) commit or roll
// back together. Post-commit, matching local streams are severed and
// the emergency is broadcast to cluster peers via Valkey.
//
// Version semantics mirror the legacy two-transaction handler: a stale
// expectedInstallationVersion rolls everything back with
// port.ErrVersionConflict (no orphan barrier). When a barrier already
// exists and the installation is already QUARANTINED, the transaction
// rolls back with ErrAlreadyActive so the caller can run
// EnsureActiveAbortBarrier; when a barrier exists but the installation
// is not yet quarantined, the quarantine commits and ErrAlreadyActive
// is returned with the existing switch.
func (r *Registry) TriggerExtensionQuarantine(ctx context.Context, p TriggerParams, expectedInstallationVersion int64) (ks *KillSwitch, severed int, err error) {
	targetID := strings.TrimSpace(p.TargetID)
	reason := strings.TrimSpace(p.Reason)
	principalID := strings.TrimSpace(p.TriggeredByPrincipalID)
	if p.Level != LevelExtensionInstallation || targetID == "" || principalID == "" {
		return nil, 0, fmt.Errorf("%w: extension quarantine requires EXTENSION_INSTALLATION level, target_id, and triggered_by_principal_id", port.ErrInvalidInput)
	}
	if utf8.RuneCountInString(reason) < 5 {
		return nil, 0, fmt.Errorf("%w: kill-switch reason must be at least 5 characters", port.ErrInvalidInput)
	}
	if expectedInstallationVersion < 1 {
		return nil, 0, fmt.Errorf("%w: expected installation version must be positive", port.ErrInvalidInput)
	}
	entryPoint := strings.TrimSpace(p.EntryPoint)
	if entryPoint == "" {
		entryPoint = port.AuditEntryPointAdminAPI
	}
	abortStreams := true
	if p.AbortActiveStreams != nil {
		abortStreams = *p.AbortActiveStreams
	}
	now := r.nowMs()

	r.syncMu.Lock()
	syncLocked := true
	defer func() {
		if syncLocked {
			r.syncMu.Unlock()
		}
	}()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("killswitch: begin quarantine tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := verifyPrincipalAndTargetTx(ctx, tx, r.dialect, "", p.Level, targetID, principalID); err != nil {
		return nil, 0, err
	}
	if err := setScopeRLSTx(ctx, tx, r.dialect, ""); err != nil {
		return nil, 0, err
	}

	// Lock the installation row first (canonical lock order:
	// extension_installations -> ... -> audit_chain_heads inside the
	// audit append below, all within this one transaction).
	instQuery := `SELECT state, version FROM extension_installations WHERE id = ?`
	if r.dialect == port.DialectPostgres {
		instQuery += ` FOR UPDATE`
	}
	var instState string
	var instVersion int64
	if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, instQuery), targetID).Scan(&instState, &instVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, port.ErrNotFound
		}
		return nil, 0, fmt.Errorf("killswitch: lock installation for quarantine: %w", err)
	}
	if instVersion != expectedInstallationVersion {
		return nil, 0, port.ErrVersionConflict
	}
	alreadyQuarantined := instState == "QUARANTINED"
	if !alreadyQuarantined && !quarantinableStates[instState] {
		return nil, 0, fmt.Errorf("%w: cannot quarantine installation in state %s", ErrInstallationNotQuarantinable, instState)
	}

	// Existing barrier?
	var existingID string
	var existingVersion int64
	var existingReason string
	var existingBy string
	var existingAt int64
	existErr := tx.QueryRowContext(ctx, port.Rebind(r.dialect, fmt.Sprintf(`
		SELECT id, version, reason, triggered_by_principal_id, triggered_at_ms
		FROM emergency_kill_switches
		WHERE active = %s AND level = ? AND target_id = ? AND org_id IS NULL
		ORDER BY triggered_at_ms DESC LIMIT 1`, port.BoolExpr(r.dialect, true))),
		string(p.Level), targetID,
	).Scan(&existingID, &existingVersion, &existingReason, &existingBy, &existingAt)
	if existErr != nil && !errors.Is(existErr, sql.ErrNoRows) {
		return nil, 0, fmt.Errorf("killswitch: check active quarantine barrier: %w", existErr)
	}
	hasExisting := existErr == nil

	if hasExisting && alreadyQuarantined {
		// Legacy handler semantics: caller runs EnsureActiveAbortBarrier.
		return nil, 0, ErrAlreadyActive
	}

	// 1. Installation state flip (same TX as the barrier).
	if !alreadyQuarantined {
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE extension_installations
			SET state = 'QUARANTINED', quarantine_reason = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ? AND version = ?`), reason, now, targetID, instVersion)
		if err != nil {
			return nil, 0, fmt.Errorf("killswitch: quarantine installation: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, 0, port.ErrVersionConflict
		}
		if _, err := port.AppendConfigChangelogTx(ctx, tx, r.dialect, "", "extension_installation", targetID, port.MutationQuarantine, true, now); err != nil {
			return nil, 0, fmt.Errorf("killswitch: append extension changelog: %w", err)
		}
		{
			rawMeta, merr := json.Marshal(map[string]any{"previous_state": instState, "quarantine_reason": reason})
			if merr != nil {
				return nil, 0, fmt.Errorf("killswitch: marshal quarantine audit: %w", merr)
			}
			if err := r.appendAuditTypedTx(ctx, tx, nil, principalID, entryPoint, p.RequestID, "extension.quarantined", "extension_installation", targetID, rawMeta, now); err != nil {
				return nil, 0, err
			}
		}
	}

	if hasExisting {
		// Quarantine committed above; barrier outage path keeps legacy
		// ErrAlreadyActive contract so the caller re-asserts the abort
		// barrier instead of creating a duplicate switch/outbox row.
		if err := tx.Commit(); err != nil {
			return nil, 0, fmt.Errorf("killswitch: commit quarantine: %w", err)
		}
		existing := KillSwitch{
			ID: existingID, Level: p.Level, TargetID: targetID, Active: true,
			AbortActiveStreams: abortStreams, Reason: existingReason,
			TriggeredByPrincipalID: existingBy, Version: existingVersion, TriggeredAtMs: existingAt,
		}
		r.mu.Lock()
		r.active[existing.ID] = existing
		r.mu.Unlock()
		syncLocked = false
		r.syncMu.Unlock()
		aborted := 0
		if abortStreams {
			aborted = r.streams.AbortMatching(p.Level, "", targetID)
			if r.onAbort != nil {
				r.onAbort(p.Level, "", targetID)
			}
		}
		r.broadcastLocked(EmergencyEvent{Action: "TRIGGER", KillSwitchID: existing.ID, Level: p.Level, TargetID: targetID, TriggeredAtMs: existingAt})
		return &existing, aborted, ErrAlreadyActive
	}

	// 2. Emergency barrier row + changelog + SYSTEM audit (same TX).
	ksID, err := idgen.New(idgen.PrefixKillSwitch)
	if err != nil {
		return nil, 0, fmt.Errorf("killswitch: generate id: %w", err)
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
		INSERT INTO emergency_kill_switches (
			id, org_id, level, target_id, active, abort_active_streams, reason,
			triggered_by_principal_id, cleared_by_principal_id, clear_reason, version,
			triggered_at_ms, cleared_at_ms
		) VALUES (?, NULL, ?, ?, ?, ?, ?, ?, NULL, NULL, 1, ?, NULL)`),
		ksID, string(p.Level), targetID, port.BoolVal(r.dialect, true), port.BoolVal(r.dialect, abortStreams), reason, principalID, now,
	); err != nil {
		return nil, 0, fmt.Errorf("killswitch: insert quarantine kill switch: %w", err)
	}
	if _, err := port.AppendConfigChangelogTx(ctx, tx, r.dialect, "", "emergency_kill_switch", ksID, port.MutationQuarantine, true, now); err != nil {
		return nil, 0, fmt.Errorf("killswitch: append config_changelog: %w", err)
	}
	if err := r.emitAuditTx(ctx, tx, nil, principalID, entryPoint, p.RequestID, "kill_switch.triggered", ksID, map[string]any{
		"level":                string(p.Level),
		"target_id":            targetID,
		"reason":               reason,
		"abort_active_streams": abortStreams,
	}, now); err != nil {
		return nil, 0, err
	}

	// 3. Exactly one deduplicated webhook fanout for this containment
	// (serve-side recorder expands to one outbox row per affected org
	// with a stable per-org event ID inside this same TX).
	if r.recordWebhookTx != nil {
		payload, marshalErr := json.Marshal(map[string]any{
			"kill_switch_id": ksID, "target_level": string(p.Level), "target_id": targetID,
			"abort_active_streams": abortStreams,
		})
		if marshalErr != nil {
			return nil, 0, fmt.Errorf("killswitch: marshal webhook event: %w", marshalErr)
		}
		if err := r.recordWebhookTx(ctx, tx, "", p.ProjectID, ksID, "kill_switch.triggered", payload); err != nil {
			return nil, 0, fmt.Errorf("killswitch: record webhook event: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, 0, fmt.Errorf("killswitch: commit quarantine: %w", err)
	}
	created := KillSwitch{
		ID: ksID, Level: p.Level, TargetID: targetID, Active: true,
		AbortActiveStreams: abortStreams, Reason: reason,
		TriggeredByPrincipalID: principalID, Version: 1, TriggeredAtMs: now,
	}
	r.mu.Lock()
	r.active[created.ID] = created
	r.mu.Unlock()
	syncLocked = false
	r.syncMu.Unlock()

	aborted := 0
	if abortStreams {
		aborted = r.streams.AbortMatching(p.Level, "", targetID)
		if r.onAbort != nil {
			r.onAbort(p.Level, "", targetID)
		}
	}
	r.broadcastLocked(EmergencyEvent{Action: "TRIGGER", KillSwitchID: ksID, Level: p.Level, TargetID: targetID, TriggeredAtMs: now})
	return &created, aborted, nil
}
