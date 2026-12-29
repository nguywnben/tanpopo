// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func openNotificationDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ddl := []string{
		`CREATE TABLE notifications_inbox (
			id TEXT NOT NULL, org_id TEXT NOT NULL, project_id TEXT,
			domain_event_id TEXT NOT NULL, correlation_key TEXT NOT NULL DEFAULT '',
			severity TEXT NOT NULL, category TEXT NOT NULL, required_permission TEXT NOT NULL,
			i18n_title_key TEXT NOT NULL, i18n_body_key TEXT NOT NULL,
			redacted_params_jcs TEXT NOT NULL DEFAULT '{}', deep_link_path TEXT NOT NULL,
			occurrence_count INTEGER NOT NULL DEFAULT 1, state TEXT NOT NULL DEFAULT 'UNREAD',
			snoozed_until_ms INTEGER, first_seen_at_ms INTEGER NOT NULL, last_seen_at_ms INTEGER NOT NULL,
			PRIMARY KEY (org_id, id))`,
		`CREATE UNIQUE INDEX idx_notifications_inbox_event ON notifications_inbox (org_id, domain_event_id)`,
		`CREATE TABLE notification_preferences (
			org_id TEXT NOT NULL, principal_id TEXT NOT NULL,
			channels_matrix_jcs TEXT NOT NULL DEFAULT '{}',
			quiet_hours_start TEXT, quiet_hours_end TEXT,
			timezone_iana TEXT NOT NULL DEFAULT 'UTC', digest_cadence TEXT NOT NULL DEFAULT 'IMMEDIATE',
			updated_at_ms INTEGER NOT NULL, PRIMARY KEY (org_id, principal_id))`,
	}
	for _, stmt := range ddl {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func baseEvent() Event {
	return Event{
		OrgID: "org_test", DomainEventID: "evt-1", CorrelationKey: "circuit:prj-a",
		Severity: SeverityWarning, Category: "budget",
		RequiredPermission: "budget:write",
		TitleKey:           "budget.title", BodyKey: "budget.body",
		RedactedParamsJCS: `{}`, DeepLinkPath: "/finops/budgets",
	}
}

func recordOne(t *testing.T, store *Store, db *sql.DB, ev Event) RecordResult {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := store.RecordTx(context.Background(), tx, ev)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return result
}

// AC-112-01: 50 identical flap events coalesce into one thread.
func TestRecordStormCoalescing(t *testing.T) {
	db := openNotificationDB(t)
	clock := &fakeClock{now: time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)}
	store := NewStore(db, port.DialectSQLite, WithClock(clock.Now))
	for i := 0; i < 50; i++ {
		ev := baseEvent()
		ev.DomainEventID = "flap-" + strconv.Itoa(i)
		result := recordOne(t, store, db, ev)
		if i == 0 && result.Coalesced {
			t.Fatal("first event must not be coalesced")
		}
		if i > 0 && !result.Coalesced {
			t.Fatalf("event %d must coalesce into the open thread", i)
		}
		if result.Item.OccurrenceCount != int64(i+1) {
			t.Fatalf("occurrence_count = %d; want %d", result.Item.OccurrenceCount, i+1)
		}
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notifications_inbox`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("inbox rows = %d, %v; want 1 coalesced thread", rows, err)
	}
	// After the cooldown window a fresh thread starts.
	clock.now = clock.now.Add(6 * time.Minute)
	ev := baseEvent()
	ev.DomainEventID = "flap-after-window"
	result := recordOne(t, store, db, ev)
	if result.Coalesced {
		t.Fatal("event after cooldown window must start a new thread")
	}
}

func TestRecordDuplicateDomainEventCoalesces(t *testing.T) {
	db := openNotificationDB(t)
	store := NewStore(db, port.DialectSQLite)
	result := recordOne(t, store, db, baseEvent())
	again := recordOne(t, store, db, baseEvent())
	if !again.Coalesced || again.Item.ID != result.Item.ID || again.Item.OccurrenceCount != 2 {
		t.Fatalf("duplicate = %+v; want coalesced same id occurrence 2", again)
	}
}

func TestRecordDispositionUsesRecipientPreferences(t *testing.T) {
	db := openNotificationDB(t)
	clock := &fakeClock{now: time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)}
	store := NewStore(db, port.DialectSQLite, WithClock(clock.Now))
	prefs := quietPrefs("22:00", "07:00", "UTC", DigestImmediate)
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutPreferencesTx(context.Background(), tx, prefs); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	ev := baseEvent()
	ev.PrincipalID = "prc_test"
	result := recordOne(t, store, db, ev)
	if result.Disposition != DispositionHoldQuiet {
		t.Fatalf("WARNING at 02:00 disposition = %s; want HOLD_QUIET", result.Disposition)
	}
	critical := baseEvent()
	critical.DomainEventID = "evt-critical"
	critical.Severity = SeverityCritical
	critical.PrincipalID = "prc_test"
	result = recordOne(t, store, db, critical)
	if result.Disposition != DispositionDeliverNow {
		t.Fatalf("CRITICAL at 02:00 disposition = %s; want DELIVER_NOW", result.Disposition)
	}
}

func TestPutPreferencesRejectsCriticalMute(t *testing.T) {
	db := openNotificationDB(t)
	store := NewStore(db, port.DialectSQLite)
	prefs := quietPrefs("22:00", "07:00", "UTC", DigestImmediate)
	prefs.ChannelsMatrix[ChannelTelegram] = map[Severity]bool{SeverityCritical: false}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := store.PutPreferencesTx(context.Background(), tx, prefs); !errors.Is(err, ErrCriticalQuietHoldForbidden) {
		t.Fatalf("PutPreferencesTx error = %v; want ErrCriticalQuietHoldForbidden", err)
	}
}

func TestUpdateStateTransitionsAndCriticalSnoozeFloor(t *testing.T) {
	db := openNotificationDB(t)
	clock := &fakeClock{now: time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)}
	store := NewStore(db, port.DialectSQLite, WithClock(clock.Now))
	warning := recordOne(t, store, db, baseEvent())
	critical := baseEvent()
	critical.DomainEventID = "evt-critical"
	critical.Severity = SeverityCritical
	criticalItem := recordOne(t, store, db, critical)

	update := func(id string, to InboxState, snooze int64) (InboxItem, error) {
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		item, err := store.UpdateStateTx(context.Background(), tx, "org_test", id, to, snooze)
		if err != nil {
			return item, err
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return item, nil
	}
	future := clock.now.Add(time.Hour).UnixMilli()
	if _, err := update(warning.Item.ID, InboxRead, 0); err != nil {
		t.Fatalf("UNREAD->READ: %v", err)
	}
	if _, err := update(warning.Item.ID, InboxSnoozed, future); err != nil {
		t.Fatalf("READ->SNOOZED: %v", err)
	}
	if _, err := update(criticalItem.Item.ID, InboxSnoozed, future); !errors.Is(err, ErrCriticalQuietHoldForbidden) {
		t.Fatalf("CRITICAL snooze error = %v; want ErrCriticalQuietHoldForbidden", err)
	}
	if _, err := update(warning.Item.ID, InboxAcknowledged, 0); err != nil {
		t.Fatalf("SNOOZED->ACKNOWLEDGED: %v", err)
	}
	if _, err := update(warning.Item.ID, InboxRead, 0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("ACKNOWLEDGED->READ error = %v; want ErrInvalidTransition", err)
	}
}

func TestListInboxPermissionFilter(t *testing.T) {
	db := openNotificationDB(t)
	store := NewStore(db, port.DialectSQLite)
	recordOne(t, store, db, baseEvent())
	other := baseEvent()
	other.DomainEventID = "evt-2"
	other.CorrelationKey = "other-key"
	other.RequiredPermission = "secret:write"
	recordOne(t, store, db, other)
	items, err := store.ListInbox(context.Background(), db, "org_test", "", 50, func(item InboxItem) bool {
		return item.RequiredPermission == "budget:write"
	})
	if err != nil || len(items) != 1 || items[0].DomainEventID != "evt-1" {
		t.Fatalf("filtered list = %+v, %v; want only evt-1", items, err)
	}
	count, err := store.UnreadCount(context.Background(), db, "org_test", "", nil)
	if err != nil || count != 2 {
		t.Fatalf("unread count = %d, %v; want 2", count, err)
	}
}

// SA Low regression (PR #110): deep links must be relative paths;
// scheme/protocol-relative/backslash values are rejected so the
// console can never render a stored javascript: or external href.
func TestValidateEventDeepLinkAllowlist(t *testing.T) {
	for _, ok := range []string{"", "/finops/budgets", "/catalog/models?tab=prices#tiers", "/a-b_c.d~e"} {
		ev := baseEvent()
		ev.DeepLinkPath = ok
		if err := validateEvent(ev); err != nil {
			t.Fatalf("deep_link_path %q rejected: %v; want accepted", ok, err)
		}
	}
	for _, bad := range []string{
		"javascript:alert(1)", "https://evil.test/x", "//evil.test/x",
		"/\\evil.test", "relative/path", "/path with space", "/a://b",
	} {
		ev := baseEvent()
		ev.DeepLinkPath = bad
		if err := validateEvent(ev); !errors.Is(err, ErrInvalidNotification) {
			t.Fatalf("deep_link_path %q error = %v; want ErrInvalidNotification", bad, err)
		}
	}
}
