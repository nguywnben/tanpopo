// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package webhook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
)

var (
	// ErrDeliveryNotFound marks a missing delivery in scope.
	ErrDeliveryNotFound = errors.New("webhook: delivery not found")
	// ErrSubscriptionNotFound marks a missing subscription in scope.
	ErrSubscriptionNotFound = errors.New("webhook: subscription not found")
	// ErrSubscriptionDisabled blocks replay/test-ping (LC-19 guard:
	// "Subscription active").
	ErrSubscriptionDisabled = errors.New("webhook: subscription disabled")
	// ErrTestPingRateLimited enforces the per-subscription ping
	// cooldown (AC-114-02).
	ErrTestPingRateLimited = errors.New("webhook: test ping rate limited")
)

// Delivery statuses (webhook_deliveries.status CHECK vocabulary).
const (
	StatusPending    = "PENDING"
	StatusDelivered  = "DELIVERED"
	StatusRetry      = "RETRY_SCHEDULED"
	StatusDeadLetter = "DEAD_LETTER"
	// StatusReplayed is the LC-19 replay state: a dead-lettered
	// delivery reset for redispatch preserving its event_id.
	StatusReplayed = "REPLAYED"
)

// TxQuerier is the transactional surface shared by *sql.Tx and the
// dispatcher's pinned connection.
type TxQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func rebindFor(postgres bool, query string) string {
	if !postgres {
		return query
	}
	var b strings.Builder
	index := 0
	for _, r := range query {
		if r == '?' {
			index++
			b.WriteByte('$')
			b.WriteString(fmt.Sprint(index))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ReplayDeliveryTx idempotently re-queues a dead-lettered delivery
// inside the caller's transaction (LC-19 DEAD_LETTERED -> REPLAYED,
// AC-114-02): attempt_count resets to 0 and next_attempt_at_ms is
// stamped now, preserving org/subscription/event identity so the
// redispatch carries the identical original event_id. Deliveries in
// any other state are returned unchanged (safe retry of the replay
// call itself). A disabled subscription fails closed.
func ReplayDeliveryTx(ctx context.Context, tx TxQuerier, postgres bool, orgID, subscriptionID, deliveryID string, nowMs int64) (string, error) {
	q := func(query string) string { return rebindFor(postgres, query) }
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(subscriptionID) == "" || strings.TrimSpace(deliveryID) == "" {
		return "", ErrDeliveryNotFound
	}
	var status string
	err := tx.QueryRowContext(ctx, q(
		`SELECT status FROM webhook_deliveries WHERE org_id = ? AND subscription_id = ? AND id = ?`),
		orgID, subscriptionID, deliveryID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDeliveryNotFound
	}
	if err != nil {
		return "", fmt.Errorf("webhook: load delivery for replay: %w", err)
	}
	if status != StatusDeadLetter {
		return status, nil
	}
	var enabled bool
	// enabled is stored as INTEGER on SQLite and BOOLEAN on
	// PostgreSQL; scan via integer-compatible handling.
	var enabledInt int
	err = tx.QueryRowContext(ctx, q(
		`SELECT enabled FROM webhook_subscriptions WHERE org_id = ? AND id = ?`),
		orgID, subscriptionID).Scan(&enabledInt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSubscriptionNotFound
	}
	if err != nil {
		// PostgreSQL boolean columns do not scan into int; retry as bool.
		var enabledBool bool
		errBool := tx.QueryRowContext(ctx, q(
			`SELECT enabled FROM webhook_subscriptions WHERE org_id = ? AND id = ?`),
			orgID, subscriptionID).Scan(&enabledBool)
		if errBool != nil {
			return "", fmt.Errorf("webhook: load subscription for replay: %w", err)
		}
		enabled = enabledBool
	} else {
		enabled = enabledInt != 0
	}
	if !enabled {
		return "", ErrSubscriptionDisabled
	}
	res, err := tx.ExecContext(ctx, q(
		`UPDATE webhook_deliveries
		 SET status = ?, attempt_count = 0, next_attempt_at_ms = ?, terminal_at_ms = NULL, last_error = NULL
		 WHERE org_id = ? AND subscription_id = ? AND id = ? AND status = ?`),
		StatusReplayed, nowMs, orgID, subscriptionID, deliveryID, StatusDeadLetter)
	if err != nil {
		return "", fmt.Errorf("webhook: replay delivery: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		// Concurrent replay won the race; report current state.
		var current string
		if err := tx.QueryRowContext(ctx, q(
			`SELECT status FROM webhook_deliveries WHERE org_id = ? AND subscription_id = ? AND id = ?`),
			orgID, subscriptionID, deliveryID).Scan(&current); err != nil {
			return "", fmt.Errorf("webhook: reload delivery after replay race: %w", err)
		}
		return current, nil
	}
	return StatusReplayed, nil
}

// ReplayDelivery replays one dead-lettered delivery in its own
// transaction against the dispatcher's configured database.
func (d *Dispatcher) ReplayDelivery(ctx context.Context, orgID, subscriptionID, deliveryID string) (string, error) {
	unlock := d.lockDatabase()
	defer unlock()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("webhook: begin replay: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	status, err := ReplayDeliveryTx(ctx, tx, d.cfg.Postgres, orgID, subscriptionID, deliveryID, d.cfg.Now().UnixMilli())
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("webhook: commit replay: %w", err)
	}
	return status, nil
}

// EnqueueTestPingTx records one rate-limited test-ping delivery for
// an enabled subscription inside the caller's transaction. The ping
// counts against the per-subscription cooldown window derived from
// recorded test-ping deliveries (no extra table needed). redactor
// must be the dispatcher's privacy redactor (or an equivalent
// default) and maxBodyBytes the payload bound.
func EnqueueTestPingTx(ctx context.Context, tx TxQuerier, postgres bool, redactor *privacy.Redactor, maxBodyBytes int, orgID, subscriptionID string, nowMs int64) (string, error) {
	q := func(query string) string { return rebindFor(postgres, query) }
	var enabledInt int
	err := tx.QueryRowContext(ctx, q(
		`SELECT enabled FROM webhook_subscriptions WHERE org_id = ? AND id = ?`),
		orgID, subscriptionID).Scan(&enabledInt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSubscriptionNotFound
	}
	if err != nil {
		var enabledBool bool
		if errBool := tx.QueryRowContext(ctx, q(
			`SELECT enabled FROM webhook_subscriptions WHERE org_id = ? AND id = ?`),
			orgID, subscriptionID).Scan(&enabledBool); errBool != nil {
			return "", fmt.Errorf("webhook: load subscription for test ping: %w", err)
		} else if !enabledBool {
			return "", ErrSubscriptionDisabled
		}
	} else if enabledInt == 0 {
		return "", ErrSubscriptionDisabled
	}
	var lastPingMs sql.NullInt64
	err = tx.QueryRowContext(ctx, q(
		`SELECT MAX(created_at_ms) FROM webhook_deliveries
		 WHERE org_id = ? AND subscription_id = ? AND event_type = ?`),
		orgID, subscriptionID, TestPingEventType).Scan(&lastPingMs)
	if err != nil {
		return "", fmt.Errorf("webhook: check test ping cooldown: %w", err)
	}
	if lastPingMs.Valid && nowMs-lastPingMs.Int64 < TestPingCooldownMs {
		return "", ErrTestPingRateLimited
	}
	deliveryID, err := idgen.New(idgen.PrefixWebhook)
	if err != nil {
		return "", fmt.Errorf("webhook: generate test ping delivery id: %w", err)
	}
	payload := redactor.SanitizeDebugPayload([]byte(fmt.Sprintf(
		`{"event_type":%q,"subscription_id":%q,"ping":true}`, TestPingEventType, subscriptionID)), maxBodyBytes)
	if len(payload) == 0 || !json.Valid(payload) {
		return "", ErrInvalidEvent
	}
	if _, err := tx.ExecContext(ctx, q(
		`INSERT INTO webhook_deliveries
			(id, org_id, subscription_id, event_id, event_type, payload_json, attempt_count, status, next_attempt_at_ms, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`),
		deliveryID, orgID, subscriptionID, deliveryID, TestPingEventType, string(payload),
		StatusPending, nowMs, nowMs); err != nil {
		return "", fmt.Errorf("webhook: record test ping delivery: %w", err)
	}
	return deliveryID, nil
}

// EnqueueTestPing records a rate-limited test ping in its own
// transaction against the dispatcher's configured database.
func (d *Dispatcher) EnqueueTestPing(ctx context.Context, orgID, subscriptionID string) (string, error) {
	unlock := d.lockDatabase()
	defer unlock()
	nowMs := d.cfg.Now().UnixMilli()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("webhook: begin test ping: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	deliveryID, err := EnqueueTestPingTx(ctx, tx, d.cfg.Postgres, d.redactor, d.cfg.Limits.MaxBodyBytes, orgID, subscriptionID, nowMs)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("webhook: commit test ping: %w", err)
	}
	return deliveryID, nil
}
