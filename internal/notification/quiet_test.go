// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"errors"
	"testing"
	"time"
)

func quietPrefs(start, end, tz string, cadence DigestCadence) Preferences {
	return Preferences{
		OrgID: "org_test", PrincipalID: "prc_test",
		ChannelsMatrix:  map[Channel]map[Severity]bool{},
		QuietHoursStart: &start, QuietHoursEnd: &end,
		TimezoneIANA: tz, DigestCadence: cadence,
	}
}

func TestParseHHMM(t *testing.T) {
	for input, want := range map[string]int{"00:00": 0, "07:00": 420, "22:30": 1350, "23:59": 1439} {
		got, err := ParseHHMM(input)
		if err != nil || got != want {
			t.Fatalf("ParseHHMM(%q) = %d, %v; want %d", input, got, err, want)
		}
	}
	for _, input := range []string{"7:00", "24:00", "22:60", "2200", "22:0", "ab:cd", ""} {
		if _, err := ParseHHMM(input); !errors.Is(err, ErrInvalidNotification) {
			t.Fatalf("ParseHHMM(%q) error = %v; want ErrInvalidNotification", input, err)
		}
	}
}

func TestInQuietWindow(t *testing.T) {
	cases := []struct {
		start, end, at int
		want           bool
	}{
		{22 * 60, 7 * 60, 2 * 60, true},   // overnight wrap
		{22 * 60, 7 * 60, 22 * 60, true},  // inclusive start
		{22 * 60, 7 * 60, 7 * 60, false},  // exclusive end
		{22 * 60, 7 * 60, 12 * 60, false}, // midday
		{13 * 60, 14 * 60, 13*60 + 30, true},
		{13 * 60, 14 * 60, 14 * 60, false},
		{0, 0, 0, false}, // equal bounds disable
		{60, 60, 60, false},
	}
	for _, c := range cases {
		if got := InQuietWindow(c.start, c.end, c.at); got != c.want {
			t.Fatalf("InQuietWindow(%d,%d,%d) = %v; want %v", c.start, c.end, c.at, got, c.want)
		}
	}
}

// AC-112-02: WARNING holds during 22:00-07:00 quiet hours while
// CRITICAL bypasses immediately.
func TestDispositionCriticalBypassesQuietHours(t *testing.T) {
	prefs := quietPrefs("22:00", "07:00", "UTC", DigestDaily)
	at := time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)
	if disp, until := DispositionFor(SeverityCritical, &prefs, at); disp != DispositionDeliverNow || !until.IsZero() {
		t.Fatalf("CRITICAL disposition = %s until=%v; want DELIVER_NOW zero", disp, until)
	}
	disp, until := DispositionFor(SeverityWarning, &prefs, at)
	if disp != DispositionHoldDigest {
		t.Fatalf("WARNING disposition = %s; want HOLD_DIGEST", disp)
	}
	if want := time.Date(2026, 1, 15, 7, 0, 0, 0, time.UTC); !until.Equal(want) {
		t.Fatalf("WARNING held until = %v; want %v", until, want)
	}
	// Outside the window everything delivers now.
	midday := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	if disp, _ := DispositionFor(SeverityWarning, &prefs, midday); disp != DispositionDeliverNow {
		t.Fatalf("midday WARNING disposition = %s; want DELIVER_NOW", disp)
	}
	// IMMEDIATE cadence inside quiet hours is a quiet hold.
	immediate := quietPrefs("22:00", "07:00", "UTC", DigestImmediate)
	if disp, _ := DispositionFor(SeverityHigh, &immediate, at); disp != DispositionHoldQuiet {
		t.Fatalf("IMMEDIATE HIGH disposition = %s; want HOLD_QUIET", disp)
	}
}

func TestDispositionHonorsTimezone(t *testing.T) {
	prefs := quietPrefs("22:00", "07:00", "America/New_York", DigestImmediate)
	// 07:30 UTC = 02:30 EST (January) -> inside quiet window.
	at := time.Date(2026, 1, 15, 7, 30, 0, 0, time.UTC)
	if !prefs.InQuietHoursAt(at) {
		t.Fatal("02:30 EST must be inside 22:00-07:00 quiet hours")
	}
	until := prefs.QuietHeldUntil(at)
	if want := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC); !until.Equal(want) {
		t.Fatalf("held until = %v; want %v (07:00 EST)", until, want)
	}
	// 13:00 UTC = 08:00 EST -> outside.
	if prefs.InQuietHoursAt(time.Date(2026, 1, 15, 13, 0, 0, 0, time.UTC)) {
		t.Fatal("08:00 EST must be outside quiet hours")
	}
}

func TestValidatePreferencesCriticalFloor(t *testing.T) {
	prefs := quietPrefs("22:00", "07:00", "UTC", DigestImmediate)
	prefs.ChannelsMatrix[ChannelEmail] = map[Severity]bool{SeverityCritical: false}
	if err := ValidatePreferences(prefs); !errors.Is(err, ErrCriticalQuietHoldForbidden) {
		t.Fatalf("disabling CRITICAL email error = %v; want ErrCriticalQuietHoldForbidden", err)
	}
	prefs.ChannelsMatrix[ChannelEmail][SeverityCritical] = true
	prefs.ChannelsMatrix[ChannelEmail][SeverityWarning] = false
	if err := ValidatePreferences(prefs); err != nil {
		t.Fatalf("disabling WARNING must be allowed, got %v", err)
	}
	bad := quietPrefs("22:00", "07:00", "Not/AZone", DigestImmediate)
	if err := ValidatePreferences(bad); !errors.Is(err, ErrInvalidNotification) {
		t.Fatalf("unknown timezone error = %v; want ErrInvalidNotification", err)
	}
	half := Preferences{OrgID: "org_test", PrincipalID: "prc_test", TimezoneIANA: "UTC",
		DigestCadence: DigestImmediate, QuietHoursStart: strPtr("22:00")}
	if err := ValidatePreferences(half); !errors.Is(err, ErrInvalidNotification) {
		t.Fatalf("half-open quiet window error = %v; want ErrInvalidNotification", err)
	}
}

func strPtr(s string) *string { return &s }

func TestCanTransition(t *testing.T) {
	allowed := [][2]InboxState{
		{InboxUnread, InboxRead}, {InboxUnread, InboxAcknowledged}, {InboxUnread, InboxSnoozed},
		{InboxRead, InboxAcknowledged}, {InboxRead, InboxSnoozed},
		{InboxSnoozed, InboxRead}, {InboxSnoozed, InboxAcknowledged},
	}
	for _, pair := range allowed {
		if !CanTransition(pair[0], pair[1]) {
			t.Fatalf("CanTransition(%s,%s) = false; want true", pair[0], pair[1])
		}
	}
	denied := [][2]InboxState{
		{InboxAcknowledged, InboxRead}, {InboxAcknowledged, InboxSnoozed},
		{InboxRead, InboxUnread}, {InboxSnoozed, InboxUnread}, {InboxUnread, InboxUnread},
	}
	for _, pair := range denied {
		if CanTransition(pair[0], pair[1]) {
			t.Fatalf("CanTransition(%s,%s) = true; want false", pair[0], pair[1])
		}
	}
}

type fakeSink struct {
	channel Channel
	err     error
	calls   int
}

func (f *fakeSink) Channel() Channel { return f.channel }
func (f *fakeSink) Deliver(context.Context, Outbound) error {
	f.calls++
	return f.err
}

func TestDispatchCriticalBypassAndHold(t *testing.T) {
	prefs := quietPrefs("22:00", "07:00", "UTC", DigestDaily)
	at := time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)
	email := &fakeSink{channel: ChannelEmail}
	result, err := Dispatch(context.Background(), []Sink{email},
		Outbound{Severity: SeverityWarning, Text: "budget"}, &prefs, at)
	if err != nil || result.Disposition != DispositionHoldDigest || email.calls != 0 {
		t.Fatalf("WARNING dispatch = %+v, %v calls=%d; want hold, 0 calls", result, err, email.calls)
	}
	result, err = Dispatch(context.Background(), []Sink{email},
		Outbound{Severity: SeverityCritical, Text: "quarantine"}, &prefs, at)
	if err != nil || result.Disposition != DispositionDeliverNow || email.calls != 1 {
		t.Fatalf("CRITICAL dispatch = %+v, %v calls=%d; want deliver, 1 call", result, err, email.calls)
	}
	// Matrix-disabled channel is skipped outside quiet hours.
	prefs.ChannelsMatrix[ChannelEmail] = map[Severity]bool{SeverityWarning: false}
	midday := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	result, err = Dispatch(context.Background(), []Sink{email},
		Outbound{Severity: SeverityWarning, Text: "budget"}, &prefs, midday)
	if err != nil || len(result.Delivered) != 0 || email.calls != 1 {
		t.Fatalf("disabled-channel dispatch = %+v, %v calls=%d; want skipped", result, err, email.calls)
	}
}

// SA Low regression (PR #110): even a stored matrix that disables
// CRITICAL (bypassing write-time validation) must not suppress a
// CRITICAL dispatch — Dispatch bypasses the matrix for CRITICAL.
func TestDispatchCriticalBypassesDisabledMatrix(t *testing.T) {
	prefs := quietPrefs("22:00", "07:00", "UTC", DigestDaily)
	prefs.ChannelsMatrix[ChannelEmail] = map[Severity]bool{SeverityCritical: false, SeverityWarning: false}
	email := &fakeSink{channel: ChannelEmail}
	at := time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)
	result, err := Dispatch(context.Background(), []Sink{email},
		Outbound{Severity: SeverityCritical, Text: "quarantine"}, &prefs, at)
	if err != nil || len(result.Delivered) != 1 || email.calls != 1 {
		t.Fatalf("CRITICAL dispatch with disabled matrix = %+v, %v calls=%d; want delivered despite matrix", result, err, email.calls)
	}
}
