// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// DefaultCoalesceWindowMs is the frozen storm-coalescing cooldown
// (DOM-19 section 4.1: default 300,000 ms = 5m).
const DefaultCoalesceWindowMs int64 = 300_000

// listScanCap bounds the in-memory RBAC-filtered inbox scan so a
// hostile org cannot force unbounded row materialization.
const listScanCap = 1000

// Querier is the read surface shared by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// TxQuerier adds ExecContext for transactional writes.
type TxQuerier interface {
	Querier
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Store provides tenant-scoped persistence for notification
// preferences and inbox rows over the frozen 129-table schema.
// All queries are org-scoped; PostgreSQL FORCE RLS remains the
// second line of defense under the 5-role model.
type Store struct {
	db               *sql.DB
	dialect          port.Dialect
	now              func() time.Time
	coalesceWindowMs int64
}

type storeOption func(*Store)

// WithClock overrides the store clock (tests).
func WithClock(now func() time.Time) storeOption {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// WithCoalesceWindowMs overrides the storm-coalescing window.
func WithCoalesceWindowMs(ms int64) storeOption {
	return func(s *Store) {
		if ms > 0 {
			s.coalesceWindowMs = ms
		}
	}
}

// NewStore binds a Store to a database handle and dialect.
func NewStore(db *sql.DB, dialect port.Dialect, opts ...storeOption) *Store {
	s := &Store{db: db, dialect: dialect, now: time.Now, coalesceWindowMs: DefaultCoalesceWindowMs}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Store) rebind(query string) string {
	return port.Rebind(s.dialect, query)
}

func (s *Store) nowMs() int64 {
	return s.now().UnixMilli()
}

func validateEvent(ev Event) error {
	switch {
	case strings.TrimSpace(ev.OrgID) == "" || len(ev.OrgID) > 40:
		return fmt.Errorf("%w: org_id required and <= 40 chars", ErrInvalidNotification)
	case len(ev.ProjectID) > 40:
		return fmt.Errorf("%w: project_id <= 40 chars", ErrInvalidNotification)
	case strings.TrimSpace(ev.DomainEventID) == "" || len(ev.DomainEventID) > 64:
		return fmt.Errorf("%w: domain_event_id required and <= 64 chars", ErrInvalidNotification)
	case len(ev.CorrelationKey) > 128:
		return fmt.Errorf("%w: correlation_key <= 128 chars", ErrInvalidNotification)
	case !ev.Severity.Valid():
		return fmt.Errorf("%w: severity must be INFO, WARNING, HIGH, or CRITICAL", ErrInvalidNotification)
	case strings.TrimSpace(ev.Category) == "" || len(ev.Category) > 48:
		return fmt.Errorf("%w: category required and <= 48 chars", ErrInvalidNotification)
	case len(ev.RequiredPermission) > 64:
		return fmt.Errorf("%w: required_permission <= 64 chars", ErrInvalidNotification)
	case strings.TrimSpace(ev.TitleKey) == "" || len(ev.TitleKey) > 128:
		return fmt.Errorf("%w: i18n_title_key required and <= 128 chars", ErrInvalidNotification)
	case len(ev.BodyKey) > 128:
		return fmt.Errorf("%w: i18n_body_key <= 128 chars", ErrInvalidNotification)
	case len(ev.DeepLinkPath) > 256:
		return fmt.Errorf("%w: deep_link_path <= 256 chars", ErrInvalidNotification)
	case !validDeepLinkPath(ev.DeepLinkPath):
		return fmt.Errorf("%w: deep_link_path must be a relative path starting with /", ErrInvalidNotification)
	case len(ev.PrincipalID) > 40:
		return fmt.Errorf("%w: principal_id <= 40 chars", ErrInvalidNotification)
	}
	params := ev.RedactedParamsJCS
	if params == "" {
		params = "{}"
	}
	if !json.Valid([]byte(params)) {
		return fmt.Errorf("%w: redacted_params_jcs must be valid JSON", ErrInvalidNotification)
	}
	return nil
}

// validDeepLinkPath is the server-side relative-path allowlist for
// inbox deep links (SA Low, PR #110): the console renders the value
// as an href, so schemes (javascript:, https:) and protocol-relative
// or backslash-smuggled URLs must never be stored. Empty means no
// link. Query/fragment suffixes on a leading-slash path are allowed.
func validDeepLinkPath(p string) bool {
	if p == "" {
		return true
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return false
	}
	if strings.Contains(p, "://") || strings.ContainsAny(p, "\\ \t\r\n") {
		return false
	}
	return true
}

func nullableStringValue(v string) any {
	if v == "" {
		return nil
	}
	return v
}

const inboxColumns = `id, org_id, project_id, domain_event_id, correlation_key, severity,
	category, required_permission, i18n_title_key, i18n_body_key, redacted_params_jcs,
	deep_link_path, occurrence_count, state, snoozed_until_ms, first_seen_at_ms, last_seen_at_ms`

func scanInboxRow(rows *sql.Rows) (InboxItem, error) {
	var item InboxItem
	var project sql.NullString
	var snoozed sql.NullInt64
	var severity, state string
	err := rows.Scan(&item.ID, &item.OrgID, &project, &item.DomainEventID, &item.CorrelationKey,
		&severity, &item.Category, &item.RequiredPermission, &item.TitleKey, &item.BodyKey,
		&item.RedactedParamsJCS, &item.DeepLinkPath, &item.OccurrenceCount, &state,
		&snoozed, &item.FirstSeenAtMs, &item.LastSeenAtMs)
	if err != nil {
		return item, err
	}
	if project.Valid {
		item.ProjectID = &project.String
	}
	if snoozed.Valid {
		item.SnoozedUntilMs = &snoozed.Int64
	}
	item.Severity = Severity(severity)
	item.State = InboxState(state)
	return item, nil
}

func (s *Store) loadInboxByIDTx(ctx context.Context, q Querier, orgID, id string) (InboxItem, error) {
	row := q.QueryRowContext(ctx, s.rebind(`SELECT `+inboxColumns+`
		FROM notifications_inbox WHERE org_id = ? AND id = ?`), orgID, id)
	var item InboxItem
	var project sql.NullString
	var snoozed sql.NullInt64
	var severity, state string
	err := row.Scan(&item.ID, &item.OrgID, &project, &item.DomainEventID, &item.CorrelationKey,
		&severity, &item.Category, &item.RequiredPermission, &item.TitleKey, &item.BodyKey,
		&item.RedactedParamsJCS, &item.DeepLinkPath, &item.OccurrenceCount, &state,
		&snoozed, &item.FirstSeenAtMs, &item.LastSeenAtMs)
	if err != nil {
		return item, err
	}
	if project.Valid {
		item.ProjectID = &project.String
	}
	if snoozed.Valid {
		item.SnoozedUntilMs = &snoozed.Int64
	}
	item.Severity = Severity(severity)
	item.State = InboxState(state)
	return item, nil
}

// RecordTx deduplicates and storm-coalesces ev inside the caller's
// transaction (BRULE-048, AC-112-01):
//   - same (org_id, domain_event_id): occurrence++ (idempotent producer)
//   - same (org_id, correlation_key) inside the cooldown window:
//     occurrence++ on the open thread instead of a new row
//   - otherwise: insert a new UNREAD row
//
// The returned disposition applies the recipient's quiet-hours and
// digest preferences; CRITICAL bypasses unconditionally.
func (s *Store) RecordTx(ctx context.Context, tx TxQuerier, ev Event) (RecordResult, error) {
	if err := validateEvent(ev); err != nil {
		return RecordResult{}, err
	}
	now := s.now()
	nowMs := now.UnixMilli()
	result := RecordResult{PrincipalID: ev.PrincipalID, Severity: ev.Severity}

	var existingID string
	err := tx.QueryRowContext(ctx, s.rebind(
		`SELECT id FROM notifications_inbox WHERE org_id = ? AND domain_event_id = ?`),
		ev.OrgID, ev.DomainEventID).Scan(&existingID)
	if err == nil {
		if _, err := tx.ExecContext(ctx, s.rebind(
			`UPDATE notifications_inbox SET occurrence_count = occurrence_count + 1, last_seen_at_ms = ?
			 WHERE org_id = ? AND id = ?`), nowMs, ev.OrgID, existingID); err != nil {
			return RecordResult{}, fmt.Errorf("notification: coalesce duplicate event: %w", err)
		}
		item, err := s.loadInboxByIDTx(ctx, tx, ev.OrgID, existingID)
		if err != nil {
			return RecordResult{}, fmt.Errorf("notification: reload coalesced item: %w", err)
		}
		result.Item = item
		result.Coalesced = true
		s.applyDisposition(ctx, tx, ev, now, &result)
		return result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RecordResult{}, fmt.Errorf("notification: check duplicate event: %w", err)
	}

	if ev.CorrelationKey != "" {
		var threadID string
		var lastSeen int64
		// Threads are severity-scoped: a CRITICAL event must never
		// coalesce into a lower-severity thread where its floor
		// protections (quiet bypass, snooze refusal) would be lost.
		err := tx.QueryRowContext(ctx, s.rebind(
			`SELECT id, last_seen_at_ms FROM notifications_inbox
			 WHERE org_id = ? AND correlation_key = ? AND severity = ? AND state <> ?
			 ORDER BY last_seen_at_ms DESC LIMIT 1`),
			ev.OrgID, ev.CorrelationKey, string(ev.Severity), string(InboxAcknowledged)).Scan(&threadID, &lastSeen)
		if err == nil && nowMs-lastSeen <= s.coalesceWindowMs && lastSeen <= nowMs {
			if _, err := tx.ExecContext(ctx, s.rebind(
				`UPDATE notifications_inbox SET occurrence_count = occurrence_count + 1, last_seen_at_ms = ?
				 WHERE org_id = ? AND id = ?`), nowMs, ev.OrgID, threadID); err != nil {
				return RecordResult{}, fmt.Errorf("notification: coalesce storm event: %w", err)
			}
			item, err := s.loadInboxByIDTx(ctx, tx, ev.OrgID, threadID)
			if err != nil {
				return RecordResult{}, fmt.Errorf("notification: reload coalesced thread: %w", err)
			}
			result.Item = item
			result.Coalesced = true
			s.applyDisposition(ctx, tx, ev, now, &result)
			return result, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return RecordResult{}, fmt.Errorf("notification: check storm thread: %w", err)
		}
	}

	id, err := idgen.New(idgen.PrefixNotification)
	if err != nil {
		return RecordResult{}, fmt.Errorf("notification: generate inbox id: %w", err)
	}
	params := ev.RedactedParamsJCS
	if params == "" {
		params = "{}"
	}
	if _, err := tx.ExecContext(ctx, s.rebind(`
		INSERT INTO notifications_inbox (
			id, org_id, project_id, domain_event_id, correlation_key, severity,
			category, required_permission, i18n_title_key, i18n_body_key,
			redacted_params_jcs, deep_link_path, occurrence_count, state,
			snoozed_until_ms, first_seen_at_ms, last_seen_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, NULL, ?, ?)`),
		id, ev.OrgID, nullableStringValue(ev.ProjectID), ev.DomainEventID, ev.CorrelationKey,
		string(ev.Severity), ev.Category, ev.RequiredPermission, ev.TitleKey, ev.BodyKey,
		params, ev.DeepLinkPath, string(InboxUnread), nowMs, nowMs); err != nil {
		return RecordResult{}, fmt.Errorf("notification: insert inbox item: %w", err)
	}
	item, err := s.loadInboxByIDTx(ctx, tx, ev.OrgID, id)
	if err != nil {
		return RecordResult{}, fmt.Errorf("notification: reload inserted item: %w", err)
	}
	result.Item = item
	s.applyDisposition(ctx, tx, ev, now, &result)
	return result, nil
}

func (s *Store) applyDisposition(ctx context.Context, q Querier, ev Event, now time.Time, result *RecordResult) {
	result.Disposition = DispositionDeliverNow
	if ev.Severity == SeverityCritical || ev.PrincipalID == "" {
		return
	}
	prefs, found, err := s.getPreferences(ctx, q, ev.OrgID, ev.PrincipalID)
	if err != nil || !found {
		return
	}
	disposition, until := DispositionFor(ev.Severity, &prefs, now)
	result.Disposition = disposition
	if !until.IsZero() {
		result.HeldUntilMs = until.UnixMilli()
	}
}

func (s *Store) getPreferences(ctx context.Context, q Querier, orgID, principalID string) (Preferences, bool, error) {
	row := q.QueryRowContext(ctx, s.rebind(
		`SELECT org_id, principal_id, channels_matrix_jcs, quiet_hours_start, quiet_hours_end,
			timezone_iana, digest_cadence, updated_at_ms
		 FROM notification_preferences WHERE org_id = ? AND principal_id = ?`),
		orgID, principalID)
	var prefs Preferences
	var matrix string
	var start, end sql.NullString
	if err := row.Scan(&prefs.OrgID, &prefs.PrincipalID, &matrix, &start, &end,
		&prefs.TimezoneIANA, &prefs.DigestCadence, &prefs.UpdatedAtMs); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return prefs, false, nil
		}
		return prefs, false, fmt.Errorf("notification: load preferences: %w", err)
	}
	if start.Valid {
		prefs.QuietHoursStart = &start.String
	}
	if end.Valid {
		prefs.QuietHoursEnd = &end.String
	}
	if matrix != "" && matrix != "{}" {
		var decoded map[Channel]map[Severity]bool
		if err := json.Unmarshal([]byte(matrix), &decoded); err != nil {
			return prefs, false, fmt.Errorf("notification: decode channels matrix: %w", err)
		}
		prefs.ChannelsMatrix = decoded
	}
	return prefs, true, nil
}

// GetPreferences loads one principal's preferences.
func (s *Store) GetPreferences(ctx context.Context, q Querier, orgID, principalID string) (Preferences, bool, error) {
	return s.getPreferences(ctx, q, orgID, principalID)
}

// DefaultPreferences returns the no-row defaults (IMMEDIATE, UTC).
func DefaultPreferences(orgID, principalID string) Preferences {
	return Preferences{
		OrgID: orgID, PrincipalID: principalID,
		ChannelsMatrix: map[Channel]map[Severity]bool{},
		TimezoneIANA:   "UTC", DigestCadence: DigestImmediate,
	}
}

// PutPreferencesTx validates (including the BRULE-048 floor) and
// upserts preferences inside the caller's transaction.
func (s *Store) PutPreferencesTx(ctx context.Context, tx TxQuerier, prefs Preferences) (Preferences, error) {
	if err := ValidatePreferences(prefs); err != nil {
		return Preferences{}, err
	}
	if prefs.TimezoneIANA == "" {
		prefs.TimezoneIANA = "UTC"
	}
	if prefs.DigestCadence == "" {
		prefs.DigestCadence = DigestImmediate
	}
	matrix := prefs.ChannelsMatrix
	if matrix == nil {
		matrix = map[Channel]map[Severity]bool{}
	}
	canonical, err := jcs.CanonicalizeValue(matrix)
	if err != nil {
		return Preferences{}, fmt.Errorf("notification: canonicalize channels matrix: %w", err)
	}
	prefs.UpdatedAtMs = s.nowMs()
	if _, err := tx.ExecContext(ctx, s.rebind(`
		INSERT INTO notification_preferences (
			org_id, principal_id, channels_matrix_jcs, quiet_hours_start, quiet_hours_end,
			timezone_iana, digest_cadence, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(org_id, principal_id) DO UPDATE SET
			channels_matrix_jcs = excluded.channels_matrix_jcs,
			quiet_hours_start = excluded.quiet_hours_start,
			quiet_hours_end = excluded.quiet_hours_end,
			timezone_iana = excluded.timezone_iana,
			digest_cadence = excluded.digest_cadence,
			updated_at_ms = excluded.updated_at_ms`),
		prefs.OrgID, prefs.PrincipalID, string(canonical),
		nullableStringPtr(prefs.QuietHoursStart), nullableStringPtr(prefs.QuietHoursEnd),
		prefs.TimezoneIANA, string(prefs.DigestCadence), prefs.UpdatedAtMs); err != nil {
		return Preferences{}, fmt.Errorf("notification: store preferences: %w", err)
	}
	prefs.ChannelsMatrix = matrix
	return prefs, nil
}

func nullableStringPtr(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

// GetInboxItem loads one inbox row in org scope.
func (s *Store) GetInboxItem(ctx context.Context, q Querier, orgID, id string) (InboxItem, error) {
	return s.loadInboxByIDTx(ctx, q, orgID, id)
}

// ListInbox returns org-scoped inbox items visible to the caller.
// filter (may be nil) applies the required_permission RBAC gate per
// row; projectID = "" lists the whole organization scope. The scan
// is bounded by listScanCap after filtering by limit.
func (s *Store) ListInbox(ctx context.Context, q Querier, orgID, projectID string, limit int, filter func(InboxItem) bool) ([]InboxItem, error) {
	return s.listInbox(ctx, q, orgID, projectID, 0, "", limit, filter)
}

// ListInboxAfter returns the next page strictly after the
// (afterMs, afterID) keyset cursor in last_seen order.
func (s *Store) ListInboxAfter(ctx context.Context, q Querier, orgID, projectID string, afterMs int64, afterID string, limit int, filter func(InboxItem) bool) ([]InboxItem, error) {
	return s.listInbox(ctx, q, orgID, projectID, afterMs, afterID, limit, filter)
}

func (s *Store) listInbox(ctx context.Context, q Querier, orgID, projectID string, afterMs int64, afterID string, limit int, filter func(InboxItem) bool) ([]InboxItem, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	query := `SELECT ` + inboxColumns + ` FROM notifications_inbox WHERE org_id = ?`
	args := []any{orgID}
	if projectID != "" {
		query += ` AND (project_id IS NULL OR project_id = ?)`
		args = append(args, projectID)
	}
	if afterID != "" {
		query += ` AND (last_seen_at_ms < ? OR (last_seen_at_ms = ? AND id < ?))`
		args = append(args, afterMs, afterMs, afterID)
	}
	query += ` ORDER BY last_seen_at_ms DESC, id DESC LIMIT ?`
	args = append(args, listScanCap)
	rows, err := q.QueryContext(ctx, s.rebind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("notification: list inbox: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := []InboxItem{}
	for rows.Next() {
		item, err := scanInboxRow(rows)
		if err != nil {
			return nil, fmt.Errorf("notification: scan inbox: %w", err)
		}
		if filter != nil && !filter(item) {
			continue
		}
		items = append(items, item)
		if len(items) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notification: list inbox rows: %w", err)
	}
	return items, nil
}

// UnreadCount counts UNREAD items visible under filter (badge sync).
func (s *Store) UnreadCount(ctx context.Context, q Querier, orgID, projectID string, filter func(InboxItem) bool) (int64, error) {
	items, err := s.ListInbox(ctx, q, orgID, projectID, 200, filter)
	if err != nil {
		return 0, err
	}
	var count int64
	for _, item := range items {
		if item.State == InboxUnread {
			count++
		}
	}
	return count, nil
}

// UpdateStateTx applies a lifecycle transition. Snoozing a CRITICAL
// item is a mute attempt and fails closed with
// ErrCriticalQuietHoldForbidden (BRULE-048, AC-112-03).
func (s *Store) UpdateStateTx(ctx context.Context, tx TxQuerier, orgID, id string, to InboxState, snoozedUntilMs int64) (InboxItem, error) {
	if !to.Valid() {
		return InboxItem{}, fmt.Errorf("%w: unknown target state %q", ErrInvalidNotification, to)
	}
	item, err := s.loadInboxByIDTx(ctx, tx, orgID, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return InboxItem{}, ErrNotificationNotFound
		}
		return InboxItem{}, fmt.Errorf("notification: load inbox item: %w", err)
	}
	if to == InboxSnoozed {
		if err := CheckHoldAllowed(item.Severity); err != nil {
			return InboxItem{}, err
		}
		if snoozedUntilMs <= s.nowMs() {
			return InboxItem{}, fmt.Errorf("%w: snoozed_until_ms must be in the future", ErrInvalidNotification)
		}
	}
	if !CanTransition(item.State, to) {
		return InboxItem{}, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, item.State, to)
	}
	var snoozeArg any
	if to == InboxSnoozed {
		snoozeArg = snoozedUntilMs
	}
	if _, err := tx.ExecContext(ctx, s.rebind(
		`UPDATE notifications_inbox SET state = ?, snoozed_until_ms = ? WHERE org_id = ? AND id = ?`),
		string(to), snoozeArg, orgID, id); err != nil {
		return InboxItem{}, fmt.Errorf("notification: update inbox state: %w", err)
	}
	return s.loadInboxByIDTx(ctx, tx, orgID, id)
}
