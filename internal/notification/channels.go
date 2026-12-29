// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"fmt"
	"time"
)

// Sink is one external notification channel implementation.
type Sink interface {
	Channel() Channel
	Deliver(ctx context.Context, n Outbound) error
}

// Outbound is the rendered notification handed to external sinks.
// Text is plain text (sinks escape/format per channel rules).
type Outbound struct {
	Severity Severity
	TitleKey string
	BodyKey  string
	Title    string
	Text     string
	DeepLink string
}

// DispatchResult reports the LC-19 disposition applied by Dispatch.
type DispatchResult struct {
	Disposition Disposition
	HeldUntilMs int64
	Delivered   []Channel
}

// EmailSink delivers via SMTPConfig to fixed recipients.
type EmailSink struct {
	Config SMTPConfig
	From   string
	To     []string
}

// Channel implements Sink.
func (s EmailSink) Channel() Channel { return ChannelEmail }

// Deliver implements Sink.
func (s EmailSink) Deliver(ctx context.Context, n Outbound) error {
	return SendSMTP(ctx, s.Config, EmailMessage{
		From:     s.From,
		To:       s.To,
		Subject:  n.Title,
		TextBody: n.Text,
		HTMLBody: RenderHTML(n.Title, n.Text),
	})
}

// TelegramSink delivers via TelegramClient to one chat/topic.
type TelegramSink struct {
	Client   *TelegramClient
	ChatID   string
	ThreadID int64
}

// Channel implements Sink.
func (s TelegramSink) Channel() Channel { return ChannelTelegram }

// Deliver implements Sink.
func (s TelegramSink) Deliver(ctx context.Context, n Outbound) error {
	if s.Client == nil {
		return ErrNoTelegramClient
	}
	return s.Client.SendMessage(ctx, s.ChatID, s.ThreadID, n.Text)
}

// Dispatch applies BRULE-048 and the per-principal channel matrix:
// CRITICAL bypasses quiet hours and digest holding unconditionally;
// other severities inside quiet hours are held (no sink is invoked)
// and reported via the result so the outbox worker can stamp
// quiet_held_until_ms (LC-19 ENQUEUED_TX -> DEDUPLICATED_OR_QUIET_HELD).
// A *RateLimitError from any sink aborts the remaining fan-out so the
// caller can reschedule without loss.
func Dispatch(ctx context.Context, sinks []Sink, n Outbound, prefs *Preferences, at time.Time) (DispatchResult, error) {
	disposition, until := DispositionFor(n.Severity, prefs, at)
	result := DispatchResult{Disposition: disposition}
	if !until.IsZero() {
		result.HeldUntilMs = until.UnixMilli()
	}
	if disposition != DispositionDeliverNow {
		return result, nil
	}
	for _, sink := range sinks {
		if sink == nil {
			continue
		}
		channel := sink.Channel()
		// Defense-in-depth (SA Low, PR #110): CRITICAL bypasses the
		// channel matrix at dispatch time too, so a stored matrix
		// that disables CRITICAL (however it got there) can never
		// suppress a CRITICAL delivery. Write-time validation in
		// ValidatePreferences remains the primary floor.
		if prefs != nil && n.Severity != SeverityCritical && !prefs.ChannelEnabled(channel, n.Severity) {
			continue
		}
		if err := sink.Deliver(ctx, n); err != nil {
			return result, fmt.Errorf("notification: deliver via %s: %w", channel, err)
		}
		result.Delivered = append(result.Delivered, channel)
	}
	return result, nil
}
