// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEscapeMarkdownV2(t *testing.T) {
	if got, want := EscapeMarkdownV2("a_b *c* [d](e) 1. hi!"), `a\_b \*c\* \[d\]\(e\) 1\. hi\!`; got != want {
		t.Fatalf("EscapeMarkdownV2 = %q; want %q", got, want)
	}
}

func loopbackHTTPClient() *http.Client {
	dialer := &net.Dialer{Control: func(network, address string, c syscall.RawConn) error { return nil }}
	return &http.Client{Transport: &http.Transport{DialContext: dialer.DialContext}}
}

func testTelegramClient(base string) *TelegramClient {
	return &TelegramClient{
		BaseURL: base,
		TokenFunc: func(context.Context) (string, func(), error) {
			return "test-bot-token", func() {}, nil
		},
		HTTP: loopbackHTTPClient(),
	}
}

// AC-113-03: Forum topic routing + MarkdownV2 delivery.
func TestTelegramSendMessageForumTopic(t *testing.T) {
	var gotPath string
	var got telegramSendPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
	}))
	defer srv.Close()
	client := testTelegramClient(srv.URL)
	if err := client.SendMessage(context.Background(), "-100123456", 42, "budget at 80%!"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(gotPath, "/sendMessage") {
		t.Fatalf("path = %q; want sendMessage suffix", gotPath)
	}
	if got.ChatID != "-100123456" || got.MessageThreadID != 42 || got.ParseMode != "MarkdownV2" {
		t.Fatalf("payload = %+v; want chat/topic/markdownv2", got)
	}
	// '!' is a MarkdownV2 reserved char and must be escaped.
	if got.Text != `budget at 80%\!` {
		t.Fatalf("text = %q; want MarkdownV2-escaped", got.Text)
	}
}

// AC-113-03: upstream 429 pauses via typed retry_after, no loss.
func TestTelegramRateLimitSurfacesRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"parameters":{"retry_after":3}}`))
	}))
	defer srv.Close()
	client := testTelegramClient(srv.URL)
	err := client.SendMessage(context.Background(), "123", 0, "hello")
	var rateLimit *RateLimitError
	if !errors.As(err, &rateLimit) {
		t.Fatalf("error = %v; want *RateLimitError", err)
	}
	if rateLimit.RetryAfter != 3*time.Second {
		t.Fatalf("RetryAfter = %v; want 3s", rateLimit.RetryAfter)
	}
	if strings.Contains(err.Error(), "test-bot-token") {
		t.Fatalf("error must never contain the bot token: %v", err)
	}
}

func TestTelegramFailsClosedWithoutClient(t *testing.T) {
	var nilClient *TelegramClient
	if err := nilClient.SendMessage(context.Background(), "123", 0, "x"); !errors.Is(err, ErrNoTelegramClient) {
		t.Fatalf("nil client error = %v; want ErrNoTelegramClient", err)
	}
	empty := &TelegramClient{}
	if err := empty.SendMessage(context.Background(), "123", 0, "x"); !errors.Is(err, ErrNoTelegramClient) {
		t.Fatalf("unwired client error = %v; want ErrNoTelegramClient", err)
	}
}

type failingDoer struct{ err error }

func (f failingDoer) Do(*http.Request) (*http.Response, error) { return nil, f.err }

// SA Medium regression (PR #110): a transport failure surfaces as
// *url.Error embedding the full …/bot<token>/sendMessage URL; the
// returned error must never contain the bot token.
func TestTelegramTransportErrorDoesNotLeakToken(t *testing.T) {
	const token = "SECRETTOKEN123"
	transportErr := &url.Error{
		Op:  "Post",
		URL: "http://127.0.0.1:1/bot" + token + "/sendMessage",
		Err: errors.New("dial tcp 127.0.0.1:1: connect: connection refused"),
	}
	client := &TelegramClient{
		BaseURL: "http://127.0.0.1:1",
		TokenFunc: func(context.Context) (string, func(), error) {
			return token, func() {}, nil
		},
		HTTP: failingDoer{err: transportErr},
	}
	err := client.SendMessage(context.Background(), "123", 0, "hello")
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("transport error leaks bot token: %v", err)
	}
	if !strings.Contains(err.Error(), "telegram transport failure") {
		t.Fatalf("error = %v; want transport failure context preserved", err)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		t.Fatalf("returned error must not unwrap to the URL-bearing *url.Error: %v", err)
	}
}
