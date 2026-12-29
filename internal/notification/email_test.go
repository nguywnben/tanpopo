// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestBuildMIMEStripsCRLFHeaderInjection(t *testing.T) {
	raw, err := BuildMIME(EmailMessage{
		From:     "alerts@tanpopo.test",
		FromName: "Tanpopo\r\nBcc: attacker@evil.test",
		To:       []string{"sre@tanpopo.test\r\nBcc: attacker@evil.test"},
		Subject:  "Budget\r\nBcc: attacker@evil.test",
		TextBody: "hello",
		HTMLBody: RenderHTML("Budget", "hello"),
	})
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	if strings.Contains(out, "\r\nBcc:") {
		t.Fatalf("CRLF injection survived into headers:\n%s", out)
	}
	if !strings.Contains(out, "Subject: BudgetBcc: attacker@evil.test") {
		t.Fatalf("subject was not CRLF-stripped onto one line:\n%s", out)
	}
	if strings.Contains(out, "http://") || strings.Contains(out, "https://") {
		t.Fatalf("MIME body must carry zero external URLs:\n%s", out)
	}
	if !strings.Contains(out, "multipart/alternative") || !strings.Contains(out, "text/plain") || !strings.Contains(out, "text/html") {
		t.Fatalf("expected multipart text+html:\n%s", out)
	}
}

func TestBuildMIMERejectsExternalHTML(t *testing.T) {
	_, err := BuildMIME(EmailMessage{
		From: "a@tanpopo.test", To: []string{"b@tanpopo.test"}, Subject: "x",
		TextBody: "x", HTMLBody: `<img src="https://tracker.example.test/pixel.gif">`,
	})
	if !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("external-tracking HTML error = %v; want ErrInvalidEmail", err)
	}
}

// AC-113-02: without a STARTTLS advertisement and REQUIRE_STARTTLS
// set, delivery aborts before AUTH / MAIL.
func TestSendSMTPAbortsBeforeAuthWithoutSTARTTLS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var mu sync.Mutex
	var commands []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		_, _ = conn.Write([]byte("220 fake ESMTP\r\n"))
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			trimmed := strings.TrimSpace(line)
			mu.Lock()
			commands = append(commands, trimmed)
			mu.Unlock()
			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO"):
				_, _ = conn.Write([]byte("250 fake\r\n"))
			case strings.HasPrefix(upper, "HELO"):
				_, _ = conn.Write([]byte("250 fake\r\n"))
			default:
				_, _ = conn.Write([]byte("502 not implemented\r\n"))
			}
		}
	}()
	host, portStr, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	realDialer := &net.Dialer{Control: func(network, address string, c syscall.RawConn) error { return nil }}
	err = SendSMTP(context.Background(), SMTPConfig{
		Host: host, Port: port, RequireSTARTTLS: true,
		Username: "alerts@tanpopo.test",
		PasswordFunc: func(context.Context) (string, func(), error) {
			return "secret", func() {}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return realDialer.DialContext(ctx, network, addr)
		},
	}, EmailMessage{
		From: "alerts@tanpopo.test", To: []string{"sre@tanpopo.test"},
		Subject: "x", TextBody: "x", HTMLBody: RenderHTML("x", "x"),
	})
	if !errors.Is(err, ErrSTARTTLSRequired) {
		t.Fatalf("SendSMTP error = %v; want ErrSTARTTLSRequired", err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("fake SMTP server did not observe EOF after abort")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, cmd := range commands {
		upper := strings.ToUpper(cmd)
		if strings.HasPrefix(upper, "AUTH") || strings.HasPrefix(upper, "MAIL") {
			t.Fatalf("client must abort before AUTH/MAIL, saw %q (all: %v)", cmd, commands)
		}
	}
}
