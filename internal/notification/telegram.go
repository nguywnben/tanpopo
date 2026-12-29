// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var (
	// ErrNoTelegramClient fails closed when no HTTP client or token
	// source is wired.
	ErrNoTelegramClient = errors.New("notification: telegram client not configured")
	// ErrInvalidTelegram marks malformed telegram input.
	ErrInvalidTelegram = errors.New("notification: invalid telegram message")
)

// RateLimitError carries Telegram's retry_after so the outbox worker
// pauses dispatch instead of dropping the item (AC-113-03).
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("notification: telegram rate limited, retry after %s", e.RetryAfter)
}

// EscapeMarkdownV2 escapes every Telegram MarkdownV2 reserved
// character with a backslash (deterministic, spec section 4.2.1).
func EscapeMarkdownV2(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '\\', '_', '*', '[', ']', '(', ')', '~', '`', '>', '#', '+', '-', '=', '|', '{', '}', '.', '!':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// HTTPDoer is the injected HTTP transport surface (production wiring
// supplies an SSRF-guarded client; nil fails closed).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// TelegramTokenFunc resolves the vault-sealed bot token plus its
// zeroizer. The token is never logged or returned in errors (its
// API URL path must therefore never be formatted into an error).
type TelegramTokenFunc func(ctx context.Context) (string, func(), error)

// TelegramClient sends Bot API messages.
type TelegramClient struct {
	BaseURL   string // default https://api.telegram.org
	TokenFunc TelegramTokenFunc
	HTTP      HTTPDoer
}

// telegramSendPayload is the Bot API sendMessage body.
type telegramSendPayload struct {
	ChatID          string `json:"chat_id"`
	Text            string `json:"text"`
	ParseMode       string `json:"parse_mode"`
	MessageThreadID int64  `json:"message_thread_id,omitempty"`
}

// truncateRunes caps text at maxRunes runes (Telegram message limit).
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}

// SendMessage delivers text (escaped to MarkdownV2) to chatID,
// optionally into a Supergroup Forum topic (messageThreadID > 0).
// Plain text input is escaped here; callers must not pre-escape.
// A Telegram 429 yields *RateLimitError carrying retry_after.
func (c *TelegramClient) SendMessage(ctx context.Context, chatID string, messageThreadID int64, text string) error {
	if c == nil || c.TokenFunc == nil || c.HTTP == nil {
		return ErrNoTelegramClient
	}
	if strings.TrimSpace(chatID) == "" {
		return fmt.Errorf("%w: chat_id required", ErrInvalidTelegram)
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: text required", ErrInvalidTelegram)
	}
	token, zeroize, err := c.TokenFunc(ctx)
	if err != nil {
		return fmt.Errorf("notification: telegram credential unavailable: %w", err)
	}
	if zeroize == nil {
		zeroize = func() {}
	}
	defer func() {
		zeroize()
		clearString(&token)
	}()
	if token == "" {
		return fmt.Errorf("%w: empty bot token", ErrInvalidTelegram)
	}
	base := c.BaseURL
	if base == "" {
		base = "https://api.telegram.org"
	}
	payload := telegramSendPayload{
		ChatID:          chatID,
		Text:            truncateRunes(EscapeMarkdownV2(text), 4096),
		ParseMode:       "MarkdownV2",
		MessageThreadID: messageThreadID,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("notification: telegram encode payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/bot"+token+"/sendMessage", bytes.NewReader(raw))
	if err != nil {
		return sanitizeTransportError("notification: telegram build request failed", err, token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return sanitizeTransportError("notification: telegram transport failure", err, token)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusTooManyRequests {
		var envelope struct {
			Parameters struct {
				RetryAfter int64 `json:"retry_after"`
			} `json:"parameters"`
		}
		retryAfter := time.Second
		if json.Unmarshal(body, &envelope) == nil && envelope.Parameters.RetryAfter > 0 {
			retryAfter = time.Duration(envelope.Parameters.RetryAfter) * time.Second
		}
		return &RateLimitError{RetryAfter: retryAfter}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notification: telegram returned status %d", resp.StatusCode)
	}
	var okEnvelope struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(body, &okEnvelope); err != nil || !okEnvelope.OK {
		return fmt.Errorf("notification: telegram rejected message")
	}
	return nil
}

// sanitizeTransportError renders a transport/request failure without
// ever formatting the bot token. The underlying *url.Error embeds
// the full request URL (…/bot<token>/sendMessage), so wrapping it
// with %w would leak the credential into any log that records the
// error (SA full-slice finding, PR #110). The returned error is a
// fresh errors.New value: no unwrap chain reaches the URL-bearing
// error, and the token string is additionally redacted defensively
// in case a transport formats it elsewhere.
func sanitizeTransportError(prefix string, err error, token string) error {
	msg := err.Error()
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "[redacted]")
	}
	return errors.New(prefix + ": " + msg)
}
