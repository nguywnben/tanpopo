// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

// Severity is the notification severity floor from the frozen schema
// (notifications_inbox.severity CHECK).
type Severity string

const (
	SeverityInfo     Severity = "INFO"
	SeverityWarning  Severity = "WARNING"
	SeverityHigh     Severity = "HIGH"
	SeverityCritical Severity = "CRITICAL"
)

func (s Severity) Valid() bool {
	switch s {
	case SeverityInfo, SeverityWarning, SeverityHigh, SeverityCritical:
		return true
	}
	return false
}

// Channel names a delivery sink. The in-app inbox is always recorded;
// email/telegram/webhook describe external fan-out.
type Channel string

const (
	ChannelInApp    Channel = "in_app"
	ChannelEmail    Channel = "email"
	ChannelTelegram Channel = "telegram"
	ChannelWebhook  Channel = "webhook"
)

func (c Channel) Valid() bool {
	switch c {
	case ChannelInApp, ChannelEmail, ChannelTelegram, ChannelWebhook:
		return true
	}
	return false
}

// DigestCadence controls held external notifications outside quiet hours.
type DigestCadence string

const (
	DigestImmediate DigestCadence = "IMMEDIATE"
	DigestHourly    DigestCadence = "HOURLY"
	DigestDaily     DigestCadence = "DAILY"
)

func (d DigestCadence) Valid() bool {
	switch d {
	case DigestImmediate, DigestHourly, DigestDaily:
		return true
	}
	return false
}

// InboxState is the notifications_inbox.state CHECK vocabulary.
type InboxState string

const (
	InboxUnread       InboxState = "UNREAD"
	InboxRead         InboxState = "READ"
	InboxAcknowledged InboxState = "ACKNOWLEDGED"
	InboxSnoozed      InboxState = "SNOOZED"
)

func (s InboxState) Valid() bool {
	switch s {
	case InboxUnread, InboxRead, InboxAcknowledged, InboxSnoozed:
		return true
	}
	return false
}

// CanTransition reports whether an inbox row may move from -> to.
// ACKNOWLEDGED is terminal; SNOOZED rows may still be read or
// acknowledged explicitly. No-op transitions are denied so callers
// cannot resurrect acknowledged rows.
func CanTransition(from, to InboxState) bool {
	if !from.Valid() || !to.Valid() || from == to {
		return false
	}
	switch from {
	case InboxUnread:
		return to == InboxRead || to == InboxAcknowledged || to == InboxSnoozed
	case InboxRead:
		return to == InboxAcknowledged || to == InboxSnoozed
	case InboxSnoozed:
		return to == InboxRead || to == InboxAcknowledged
	}
	return false
}

// ErrorCodeCriticalQuietHoldForbidden is the canonical error owned by
// TP-IMP-0090 (canonical-error-catalog.json, BRULE-048 / LC-19).
const ErrorCodeCriticalQuietHoldForbidden = "critical_alert_quiet_hold_forbidden"

// HTTPStatusCriticalQuietHoldForbidden is the frozen HTTP mapping.
const HTTPStatusCriticalQuietHoldForbidden = 422

var (
	// ErrCriticalQuietHoldForbidden rejects any attempt to hold, mute,
	// or snooze a CRITICAL security/budget/kill-switch alert
	// (BRULE-048 immutable floor, LC-19 forbidden transition).
	ErrCriticalQuietHoldForbidden = errors.New("notification: critical alert quiet hold forbidden")
	// ErrInvalidNotification marks malformed notification input.
	ErrInvalidNotification = errors.New("notification: invalid notification")
	// ErrInvalidTransition marks an illegal inbox state transition.
	ErrInvalidTransition = errors.New("notification: invalid inbox state transition")
	// ErrNotificationNotFound marks a missing inbox row in scope.
	ErrNotificationNotFound = errors.New("notification: inbox item not found")
)

// Preferences is one notification_preferences row. ChannelsMatrix maps
// channel -> severity -> enabled; an absent entry means enabled.
type Preferences struct {
	OrgID           string                        `json:"org_id"`
	PrincipalID     string                        `json:"principal_id"`
	ChannelsMatrix  map[Channel]map[Severity]bool `json:"channels_matrix"`
	QuietHoursStart *string                       `json:"quiet_hours_start"`
	QuietHoursEnd   *string                       `json:"quiet_hours_end"`
	TimezoneIANA    string                        `json:"timezone_iana"`
	DigestCadence   DigestCadence                 `json:"digest_cadence"`
	UpdatedAtMs     int64                         `json:"updated_at_ms"`
}

// ChannelEnabled reports matrix enablement for (channel, severity).
// Absent entries default to enabled. The CRITICAL floor is enforced
// at preference-write time by ValidatePreferences and again at
// dispatch time by Dispatch (CRITICAL bypasses the matrix), so a
// stored matrix disabling CRITICAL can never suppress delivery.
func (p Preferences) ChannelEnabled(channel Channel, severity Severity) bool {
	if p.ChannelsMatrix == nil {
		return true
	}
	bySeverity, ok := p.ChannelsMatrix[channel]
	if !ok {
		return true
	}
	enabled, ok := bySeverity[severity]
	if !ok {
		return true
	}
	return enabled
}

// ValidatePreferences enforces shape and the BRULE-048 CRITICAL floor:
// no channel matrix entry may disable CRITICAL delivery.
func ValidatePreferences(p Preferences) error {
	if strings.TrimSpace(p.OrgID) == "" || len(p.OrgID) > 40 {
		return fmt.Errorf("%w: org_id required and <= 40 chars", ErrInvalidNotification)
	}
	if strings.TrimSpace(p.PrincipalID) == "" || len(p.PrincipalID) > 40 {
		return fmt.Errorf("%w: principal_id required and <= 40 chars", ErrInvalidNotification)
	}
	if p.TimezoneIANA != "" {
		if len(p.TimezoneIANA) > 64 {
			return fmt.Errorf("%w: timezone_iana <= 64 chars", ErrInvalidNotification)
		}
		if _, err := time.LoadLocation(p.TimezoneIANA); err != nil {
			return fmt.Errorf("%w: unknown timezone_iana %q", ErrInvalidNotification, p.TimezoneIANA)
		}
	}
	if p.DigestCadence != "" && !p.DigestCadence.Valid() {
		return fmt.Errorf("%w: digest_cadence must be IMMEDIATE, HOURLY, or DAILY", ErrInvalidNotification)
	}
	if (p.QuietHoursStart == nil) != (p.QuietHoursEnd == nil) {
		return fmt.Errorf("%w: quiet_hours_start and quiet_hours_end must be set together", ErrInvalidNotification)
	}
	if p.QuietHoursStart != nil {
		if _, err := ParseHHMM(*p.QuietHoursStart); err != nil {
			return err
		}
		if _, err := ParseHHMM(*p.QuietHoursEnd); err != nil {
			return err
		}
	}
	for channel, bySeverity := range p.ChannelsMatrix {
		if !channel.Valid() {
			return fmt.Errorf("%w: unknown channel %q", ErrInvalidNotification, channel)
		}
		for severity, enabled := range bySeverity {
			if !severity.Valid() {
				return fmt.Errorf("%w: unknown severity %q", ErrInvalidNotification, severity)
			}
			if severity == SeverityCritical && !enabled {
				return ErrCriticalQuietHoldForbidden
			}
		}
	}
	return nil
}

// InboxItem is one notifications_inbox row.
type InboxItem struct {
	ID                 string     `json:"id"`
	OrgID              string     `json:"org_id"`
	ProjectID          *string    `json:"project_id"`
	DomainEventID      string     `json:"domain_event_id"`
	CorrelationKey     string     `json:"correlation_key"`
	Severity           Severity   `json:"severity"`
	Category           string     `json:"category"`
	RequiredPermission string     `json:"required_permission"`
	TitleKey           string     `json:"i18n_title_key"`
	BodyKey            string     `json:"i18n_body_key"`
	RedactedParamsJCS  string     `json:"redacted_params_jcs"`
	DeepLinkPath       string     `json:"deep_link_path"`
	OccurrenceCount    int64      `json:"occurrence_count"`
	State              InboxState `json:"state"`
	SnoozedUntilMs     *int64     `json:"snoozed_until_ms"`
	FirstSeenAtMs      int64      `json:"first_seen_at_ms"`
	LastSeenAtMs       int64      `json:"last_seen_at_ms"`
}

// Event is the Record input. PrincipalID optionally names the
// recipient whose preferences govern the external-delivery
// disposition; empty means in-app recording only (DeliverNow).
type Event struct {
	OrgID              string
	ProjectID          string
	DomainEventID      string
	CorrelationKey     string
	Severity           Severity
	Category           string
	RequiredPermission string
	TitleKey           string
	BodyKey            string
	RedactedParamsJCS  string
	DeepLinkPath       string
	PrincipalID        string
}

// Disposition is the LC-19 external-delivery decision for an event.
type Disposition string

const (
	// DispositionDeliverNow dispatches externally immediately
	// (always the case for CRITICAL, BRULE-048).
	DispositionDeliverNow Disposition = "DELIVER_NOW"
	// DispositionHoldQuiet holds until the quiet window ends.
	DispositionHoldQuiet Disposition = "HOLD_QUIET"
	// DispositionHoldDigest holds for the next digest (window end).
	DispositionHoldDigest Disposition = "HOLD_DIGEST"
)

// RecordResult is the outcome of Store.RecordTx.
type RecordResult struct {
	Item        InboxItem
	Coalesced   bool
	Disposition Disposition
	HeldUntilMs int64
	PrincipalID string
	Severity    Severity
}
