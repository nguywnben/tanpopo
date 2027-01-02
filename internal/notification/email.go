// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/smtp"
	"strings"
)

var (
	// ErrNoDialer fails closed when no injected dialer is wired.
	ErrNoDialer = errors.New("notification: no SMTP dialer configured")
	// ErrSTARTTLSRequired aborts before AUTH when the server does not
	// advertise STARTTLS while REQUIRE_STARTTLS is set (AC-113-02).
	ErrSTARTTLSRequired = errors.New("notification: STARTTLS required but not advertised by server")
	// ErrInvalidEmail marks malformed email input.
	ErrInvalidEmail = errors.New("notification: invalid email")
)

// StripHeaderCRLF removes every CR and LF from a header value so a
// crafted display name such as "x\r\nBcc: attacker@evil.test" can
// never inject headers (AC-113-02).
func StripHeaderCRLF(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return strings.TrimSpace(s)
}

// EmailMessage is one outbound transactional email.
type EmailMessage struct {
	From     string
	FromName string
	To       []string
	Subject  string
	TextBody string
	HTMLBody string
}

func (m EmailMessage) sanitized() EmailMessage {
	out := m
	out.From = StripHeaderCRLF(m.From)
	out.FromName = StripHeaderCRLF(m.FromName)
	out.Subject = StripHeaderCRLF(m.Subject)
	out.To = make([]string, len(m.To))
	for i, to := range m.To {
		out.To[i] = StripHeaderCRLF(to)
	}
	return out
}

func validateMessage(m EmailMessage) error {
	if m.From == "" || !strings.Contains(m.From, "@") {
		return fmt.Errorf("%w: from address required", ErrInvalidEmail)
	}
	if len(m.To) == 0 {
		return fmt.Errorf("%w: at least one recipient required", ErrInvalidEmail)
	}
	for _, to := range m.To {
		if !strings.Contains(to, "@") {
			return fmt.Errorf("%w: recipient %q is not an address", ErrInvalidEmail, to)
		}
	}
	return nil
}

// RenderHTML builds the zero-external-asset HTML part: no tracking
// pixels, images, stylesheet links, or external URLs (AC-113-01).
func RenderHTML(title, bodyText string) string {
	return "<!DOCTYPE html><html><head><meta charset=\"utf-8\">" +
		"<title>" + html.EscapeString(StripHeaderCRLF(title)) + "</title></head><body>" +
		"<h1>" + html.EscapeString(StripHeaderCRLF(title)) + "</h1>" +
		"<p>" + html.EscapeString(bodyText) + "</p>" +
		"</body></html>"
}

// BuildMIME renders a multipart/alternative message with sanitized
// headers. The HTML part must carry no external URLs; a body that
// still references http(s) assets is rejected fail-closed.
func BuildMIME(m EmailMessage) ([]byte, error) {
	msg := m.sanitized()
	if err := validateMessage(msg); err != nil {
		return nil, err
	}
	if strings.Contains(msg.HTMLBody, "http://") || strings.Contains(msg.HTMLBody, "https://") {
		return nil, fmt.Errorf("%w: html body must not reference external URLs", ErrInvalidEmail)
	}
	var boundaryBytes [16]byte
	if _, err := rand.Read(boundaryBytes[:]); err != nil {
		return nil, fmt.Errorf("notification: generate MIME boundary: %w", err)
	}
	boundary := "tanpopo-" + hex.EncodeToString(boundaryBytes[:])
	var b strings.Builder
	from := msg.From
	if msg.FromName != "" {
		from = msg.FromName + " <" + msg.From + ">"
	}
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + strings.Join(msg.To, ", ") + "\r\n")
	b.WriteString("Subject: " + msg.Subject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=\"utf-8\"\r\n\r\n")
	b.WriteString(msg.TextBody + "\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/html; charset=\"utf-8\"\r\n\r\n")
	b.WriteString(msg.HTMLBody + "\r\n")
	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String()), nil
}

// SMTPDialFunc opens a connection to addr. Production wiring injects
// an SSRF-guarded dialer; nil fails closed (ErrNoDialer) rather than
// falling back to a bare dial (CONSTRAINTS floor).
type SMTPDialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// SMTPConfig configures one SMTP sink.
type SMTPConfig struct {
	Host            string
	Port            int // 0 => 587, or 465 when SMTPS
	Username        string
	PasswordFunc    func(ctx context.Context) (string, func(), error)
	SMTPS           bool // implicit TLS (port 465 style)
	RequireSTARTTLS bool
	TLSConfig       *tls.Config
	Dial            SMTPDialFunc
}

// SendSMTP delivers msg over SMTP/STARTTLS or SMTPS. With
// RequireSTARTTLS set, a server that does not advertise STARTTLS
// aborts before AUTH (AC-113-02).
func SendSMTP(ctx context.Context, cfg SMTPConfig, msg EmailMessage) error {
	if cfg.Dial == nil {
		return ErrNoDialer
	}
	if strings.TrimSpace(cfg.Host) == "" {
		return fmt.Errorf("%w: smtp host required", ErrInvalidEmail)
	}
	sanitized := msg.sanitized()
	if err := validateMessage(sanitized); err != nil {
		return err
	}
	port := cfg.Port
	if port == 0 {
		if cfg.SMTPS {
			port = 465
		} else {
			port = 587
		}
	}
	addr := net.JoinHostPort(cfg.Host, fmt.Sprint(port))
	conn, err := cfg.Dial(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("notification: smtp dial: %w", err)
	}
	if cfg.SMTPS {
		tlsCfg := cfg.TLSConfig
		if tlsCfg == nil {
			tlsCfg = &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
		} else if tlsCfg.ServerName == "" {
			clone := tlsCfg.Clone()
			clone.ServerName = cfg.Host
			tlsCfg = clone
		}
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return fmt.Errorf("notification: smtp implicit TLS handshake: %w", err)
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("notification: smtp client: %w", err)
	}
	defer func() { _ = client.Close() }()
	if err := client.Hello("localhost"); err != nil {
		return fmt.Errorf("notification: smtp hello: %w", err)
	}
	if !cfg.SMTPS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			tlsCfg := cfg.TLSConfig
			if tlsCfg == nil {
				tlsCfg = &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
			}
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("notification: smtp starttls: %w", err)
			}
		} else if cfg.RequireSTARTTLS {
			return ErrSTARTTLSRequired
		}
	}
	if cfg.Username != "" {
		if cfg.PasswordFunc == nil {
			return fmt.Errorf("%w: smtp password source required", ErrInvalidEmail)
		}
		password, zeroize, err := cfg.PasswordFunc(ctx)
		if err != nil {
			return fmt.Errorf("notification: smtp credential unavailable: %w", err)
		}
		if zeroize == nil {
			zeroize = func() {}
		}
		authErr := client.Auth(smtp.PlainAuth("", cfg.Username, password, cfg.Host))
		zeroize()
		clearString(&password)
		if authErr != nil {
			return fmt.Errorf("notification: smtp auth: %w", authErr)
		}
	}
	if err := client.Mail(sanitized.From); err != nil {
		return fmt.Errorf("notification: smtp mail: %w", err)
	}
	for _, to := range sanitized.To {
		if err := client.Rcpt(to); err != nil {
			return fmt.Errorf("notification: smtp recipient: %w", err)
		}
	}
	raw, err := BuildMIME(sanitized)
	if err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("notification: smtp data: %w", err)
	}
	if _, err := writer.Write(raw); err != nil {
		_ = writer.Close()
		return fmt.Errorf("notification: smtp write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("notification: smtp close data: %w", err)
	}
	return client.Quit()
}

// clearString overwrites s with zero bytes of equal length. The
// caller never reuses the value after clearing.
func clearString(s *string) {
	if s == nil {
		return
	}
	*s = strings.Repeat("\x00", len(*s))
}
