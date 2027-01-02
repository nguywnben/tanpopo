// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package killswitch

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0053/FND-008: global extension quarantine commits installation
// state + kill-switch barrier + changelog + audit + one webhook fanout
// in a single TX; a stale version or webhook failure rolls ALL of it
// back; clearing the switch keeps QUARANTINED (DEF-082); the emergency
// broadcast fires post-commit.
func TestTriggerExtensionQuarantineAtomic(t *testing.T) {
	ctx := context.Background()
	h := newKillSwitchHarness(t)

	var mu sync.Mutex
	var fanoutCalls int
	var broadcasts []EmergencyEvent
	reg, err := NewRegistry(ctx, RegistryConfig{
		DB: h.st.RawDB(), Audit: h.logger,
		NowMs: func() int64 { return h.fk.Now().UTC().UnixMilli() },
		RecordWebhookTx: func(_ context.Context, _ *sql.Tx, orgID, _, eventKey, eventType string, payload []byte) error {
			mu.Lock()
			defer mu.Unlock()
			fanoutCalls++
			if orgID != "" || eventKey == "" || eventType != "kill_switch.triggered" || len(payload) == 0 {
				t.Fatalf("unexpected fanout args org=%q key=%q type=%q", orgID, eventKey, eventType)
			}
			return nil
		},
		EmergencyBroadcast: func(_ context.Context, ev EmergencyEvent) error {
			mu.Lock()
			defer mu.Unlock()
			broadcasts = append(broadcasts, ev)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	trigger := TriggerParams{
		Level:                  LevelExtensionInstallation,
		TargetID:               h.inst1ID,
		Reason:                 "compromised bundle suspected",
		TriggeredByPrincipalID: h.prnInstID,
	}

	// Stale version: everything rolls back (no orphan barrier).
	if _, _, err := reg.TriggerExtensionQuarantine(ctx, trigger, 99); !errors.Is(err, port.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	assertQuarantineState(t, h, h.inst1ID, "ENABLED_ACTIVE", 1)
	assertNoActiveSwitch(t, h, h.inst1ID)

	ks, _, err := reg.TriggerExtensionQuarantine(ctx, trigger, 1)
	if err != nil {
		t.Fatalf("TriggerExtensionQuarantine: %v", err)
	}
	assertQuarantineState(t, h, h.inst1ID, "QUARANTINED", 2)
	var auditCount, changelogCount, switchCount int
	db := h.st.RawDB()
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE event_type IN ('extension.quarantined','kill_switch.triggered')`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 {
		t.Fatalf("expected 2 audit events in quarantine TX, got %d", auditCount)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM config_changelog WHERE entity_id = ? OR entity_id = ?`, h.inst1ID, ks.ID).Scan(&changelogCount); err != nil {
		t.Fatal(err)
	}
	if changelogCount != 2 {
		t.Fatalf("expected 2 changelog rows in quarantine TX, got %d", changelogCount)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM emergency_kill_switches WHERE id = ? AND active = 1 AND org_id IS NULL`, ks.ID).Scan(&switchCount); err != nil {
		t.Fatal(err)
	}
	if switchCount != 1 {
		t.Fatalf("expected 1 active instance switch, got %d", switchCount)
	}
	mu.Lock()
	if fanoutCalls != 1 {
		t.Fatalf("expected exactly 1 webhook fanout, got %d", fanoutCalls)
	}
	if len(broadcasts) != 1 || broadcasts[0].Action != "TRIGGER" || broadcasts[0].KillSwitchID != ks.ID {
		t.Fatalf("expected 1 TRIGGER broadcast for %s, got %+v", ks.ID, broadcasts)
	}
	mu.Unlock()

	// Repeat: ErrAlreadyActive (legacy barrier contract), no dup fanout.
	if _, _, err := reg.TriggerExtensionQuarantine(ctx, trigger, 2); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("expected ErrAlreadyActive on repeat, got %v", err)
	}
	mu.Lock()
	if fanoutCalls != 1 {
		t.Fatalf("repeat must not fan out again, got %d", fanoutCalls)
	}
	mu.Unlock()

	// DEF-082: clear keeps QUARANTINED.
	cleared, err := reg.Clear(ctx, ClearParams{
		KillSwitchID:         ks.ID,
		ExpectedVersion:      ks.Version,
		ClearedByPrincipalID: h.prnInstID,
		ClearReason:          "bundle cleared by vendor advisory",
	})
	if err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if cleared.Active {
		t.Fatal("cleared switch must be inactive")
	}
	assertQuarantineState(t, h, h.inst1ID, "QUARANTINED", 2)
	mu.Lock()
	if len(broadcasts) != 2 || broadcasts[1].Action != "CLEAR" {
		t.Fatalf("expected CLEAR broadcast, got %+v", broadcasts)
	}
	mu.Unlock()
}

func TestTriggerExtensionQuarantineWebhookFailureRollsBackAll(t *testing.T) {
	ctx := context.Background()
	h := newKillSwitchHarness(t)
	reg, err := NewRegistry(ctx, RegistryConfig{
		DB: h.st.RawDB(), Audit: h.logger,
		RecordWebhookTx: func(_ context.Context, _ *sql.Tx, _, _, _, _ string, _ []byte) error {
			return errors.New("outbox unavailable")
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	_, _, err = reg.TriggerExtensionQuarantine(ctx, TriggerParams{
		Level: LevelExtensionInstallation, TargetID: h.inst1ID,
		Reason: "compromised bundle suspected", TriggeredByPrincipalID: h.prnInstID,
	}, 1)
	if err == nil {
		t.Fatal("expected webhook failure to abort quarantine")
	}
	assertQuarantineState(t, h, h.inst1ID, "ENABLED_ACTIVE", 1)
	assertNoActiveSwitch(t, h, h.inst1ID)
	var auditCount int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE event_type IN ('extension.quarantined','kill_switch.triggered')`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 0 {
		t.Fatalf("audit must roll back with TX, got %d events", auditCount)
	}
}

func assertQuarantineState(t *testing.T, h *ksHarness, instID, wantState string, wantVersion int64) {
	t.Helper()
	var state string
	var version int64
	var reason interface{}
	if err := h.st.RawDB().QueryRowContext(context.Background(),
		`SELECT state, version, quarantine_reason FROM extension_installations WHERE id = ?`, instID,
	).Scan(&state, &version, &reason); err != nil {
		t.Fatalf("load installation: %v", err)
	}
	if state != wantState || version != wantVersion {
		t.Fatalf("installation = (%s, v%d), want (%s, v%d)", state, version, wantState, wantVersion)
	}
}

func assertNoActiveSwitch(t *testing.T, h *ksHarness, instID string) {
	t.Helper()
	var n int
	if err := h.st.RawDB().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM emergency_kill_switches WHERE target_id = ? AND active = 1`, instID,
	).Scan(&n); err != nil {
		t.Fatalf("count switches: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected no active switch for %s, got %d", instID, n)
	}
}
