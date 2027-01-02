// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseHHMM parses a strict 24h "HH:MM" wall-clock time into minutes
// since midnight. Single-digit or out-of-range values are rejected so
// stored preferences stay canonical (schema CHECK length = 5).
func ParseHHMM(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, fmt.Errorf("%w: quiet hour %q must be HH:MM", ErrInvalidNotification, s)
	}
	hour, err := strconv.Atoi(s[:2])
	if err != nil || hour < 0 || hour > 23 {
		return 0, fmt.Errorf("%w: quiet hour %q has invalid hour", ErrInvalidNotification, s)
	}
	minute, err := strconv.Atoi(s[3:])
	if err != nil || minute < 0 || minute > 59 {
		return 0, fmt.Errorf("%w: quiet hour %q has invalid minute", ErrInvalidNotification, s)
	}
	return hour*60 + minute, nil
}

// location resolves the preferences timezone, defaulting to UTC.
func (p Preferences) location() *time.Location {
	if strings.TrimSpace(p.TimezoneIANA) == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(p.TimezoneIANA)
	if err != nil {
		return time.UTC
	}
	return loc
}

// quietWindow returns (startMin, endMin, configured).
func (p Preferences) quietWindow() (int, int, bool) {
	if p.QuietHoursStart == nil || p.QuietHoursEnd == nil {
		return 0, 0, false
	}
	start, err1 := ParseHHMM(*p.QuietHoursStart)
	end, err2 := ParseHHMM(*p.QuietHoursEnd)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return start, end, true
}

// InQuietWindow reports whether localMinutes falls inside
// [start, end). Equal bounds mean no quiet window. Windows with
// start > end wrap past midnight (e.g. 22:00-07:00).
func InQuietWindow(startMin, endMin, localMinutes int) bool {
	if startMin == endMin {
		return false
	}
	if startMin < endMin {
		return localMinutes >= startMin && localMinutes < endMin
	}
	return localMinutes >= startMin || localMinutes < endMin
}

// InQuietHoursAt reports whether instant at is inside the
// preferences quiet window in the preferences timezone.
func (p Preferences) InQuietHoursAt(at time.Time) bool {
	start, end, configured := p.quietWindow()
	if !configured {
		return false
	}
	local := at.In(p.location())
	return InQuietWindow(start, end, local.Hour()*60+local.Minute())
}

// QuietHeldUntil returns the instant the current quiet window ends
// (the next occurrence of the end time strictly after at). The zero
// time is returned when at is outside a configured window.
func (p Preferences) QuietHeldUntil(at time.Time) time.Time {
	start, end, configured := p.quietWindow()
	if !configured || end == start {
		return time.Time{}
	}
	local := at.In(p.location())
	localMinutes := local.Hour()*60 + local.Minute()
	if !InQuietWindow(start, end, localMinutes) {
		return time.Time{}
	}
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, p.location())
	until := midnight.Add(time.Duration(end) * time.Minute)
	if !until.After(local) {
		until = until.Add(24 * time.Hour)
	}
	return until
}

// DispositionFor applies BRULE-048: CRITICAL always delivers now,
// bypassing quiet hours and digest holding. Non-CRITICAL events
// inside quiet hours are held until the window ends; the disposition
// distinguishes an IMMEDIATE-cadence quiet hold from a HOURLY/DAILY
// digest hold, both releasable at window end in this slice.
func DispositionFor(severity Severity, prefs *Preferences, at time.Time) (Disposition, time.Time) {
	if severity == SeverityCritical {
		return DispositionDeliverNow, time.Time{}
	}
	if prefs == nil {
		return DispositionDeliverNow, time.Time{}
	}
	if !prefs.InQuietHoursAt(at) {
		return DispositionDeliverNow, time.Time{}
	}
	until := prefs.QuietHeldUntil(at)
	if prefs.DigestCadence == DigestHourly || prefs.DigestCadence == DigestDaily {
		return DispositionHoldDigest, until
	}
	return DispositionHoldQuiet, until
}

// CheckHoldAllowed is the fail-closed guard for callers that would
// explicitly hold/mute an alert (LC-19 forbidden transition). It
// returns ErrCriticalQuietHoldForbidden for CRITICAL severity.
func CheckHoldAllowed(severity Severity) error {
	if severity == SeverityCritical {
		return ErrCriticalQuietHoldForbidden
	}
	return nil
}
