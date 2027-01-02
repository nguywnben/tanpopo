// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package rollup

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Billing period kinds recognised by the rollover/attribution helpers.
// Values mirror the budget_ledgers period_kind CHECK constraint.
const (
	PeriodDaily         = "DAILY"
	PeriodWeekly        = "WEEKLY"
	PeriodMonthly       = "MONTHLY"
	PeriodQuarterly     = "QUARTERLY"
	PeriodTotalLifetime = "TOTAL_LIFETIME"
)

// ErrInvalidTimezone rejects a non-IANA billing_timezone (HTTP 422
// invalid_iana_timezone at the admin surface).
var ErrInvalidTimezone = errors.New("rollup: invalid IANA billing_timezone")

// ErrInvalidPeriodKind rejects an unknown billing period kind.
var ErrInvalidPeriodKind = errors.New("rollup: invalid billing period kind")

// LoadBillingTimezone validates tzName as an IANA location. An empty
// name means UTC, matching the organizations.billing_timezone default.
func LoadBillingTimezone(tzName string) (*time.Location, error) {
	name := strings.TrimSpace(tzName)
	if name == "" {
		name = "UTC"
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", ErrInvalidTimezone, name)
	}
	return loc, nil
}

// PeriodWindowInTZ returns the half-open [startMs, endMs) billing period
// containing atMs in the IANA location tzName. Boundaries are local
// midnights, so DST transition days are 23h/25h long.
func PeriodWindowInTZ(tzName string, atMs int64, kind string) (int64, int64, error) {
	loc, err := LoadBillingTimezone(tzName)
	if err != nil {
		return 0, 0, err
	}
	if atMs < 0 {
		return 0, 0, errors.New("rollup: negative timestamp")
	}
	t := time.UnixMilli(atMs).In(loc)
	switch strings.ToUpper(strings.TrimSpace(kind)) {
	case PeriodDaily:
		start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
		return start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli(), nil
	case PeriodWeekly:
		// Monday-start weeks in the billing timezone.
		offset := (int(t.Weekday()) + 6) % 7
		start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -offset)
		return start.UnixMilli(), start.AddDate(0, 0, 7).UnixMilli(), nil
	case PeriodMonthly:
		start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
		return start.UnixMilli(), start.AddDate(0, 1, 0).UnixMilli(), nil
	case PeriodQuarterly:
		firstMonth := time.Month(((int(t.Month())-1)/3)*3 + 1)
		start := time.Date(t.Year(), firstMonth, 1, 0, 0, 0, 0, loc)
		return start.UnixMilli(), start.AddDate(0, 3, 0).UnixMilli(), nil
	case PeriodTotalLifetime:
		start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
		// A ten-year horizon mirrors the legacy TOTAL_LIFETIME window.
		return 0, start.AddDate(10, 0, 0).UnixMilli(), nil
	default:
		return 0, 0, fmt.Errorf("%w: %q", ErrInvalidPeriodKind, kind)
	}
}

// BillingPeriodRefMs resolves the billing_period_ref_ms attribution for a
// settlement. A positive reservationMs (the Phase-1 stamp) pins the
// settlement to the period containing the reservation, so cross-midnight
// streams settle into the stamped ledger with zero skew (FND-005,
// AC-039-01); otherwise the settled instant's own period is used.
func BillingPeriodRefMs(tzName string, reservationMs, settledMs int64, kind string) (int64, error) {
	anchor := settledMs
	if reservationMs > 0 {
		anchor = reservationMs
	}
	start, _, err := PeriodWindowInTZ(tzName, anchor, kind)
	if err != nil {
		return 0, err
	}
	return start, nil
}
