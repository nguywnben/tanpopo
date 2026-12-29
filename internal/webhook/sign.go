// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// SignatureHeader is the outbound signature header name.
const SignatureHeader = "X-Tanpopo-Signature-256"

// SignatureTimestampHeader carries the signing unix timestamp.
const SignatureTimestampHeader = "X-Tanpopo-Timestamp"

// SignHMACSHA256 returns hex(HMAC-SHA256(secret, "<unix>.<body>")) —
// the signed payload construction shared with the legacy receiver
// contract (timestamp + "." + body).
func SignHMACSHA256(secret []byte, unixSeconds int64, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(strconv.FormatInt(unixSeconds, 10) + "."))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// FormatSignatureHeader renders the frozen dual-secret header value
// (FEAT-114): "t=<unix>,v1=<hex>" plus ",v2=<hex>" when a secondary
// (rotation) secret is active, enabling zero-downtime rotation where
// receivers validate either signature during the grace window.
func FormatSignatureHeader(unixSeconds int64, v1Hex string, v2Hex string) string {
	var b strings.Builder
	b.WriteString("t=")
	b.WriteString(strconv.FormatInt(unixSeconds, 10))
	b.WriteString(",v1=")
	b.WriteString(v1Hex)
	if v2Hex != "" {
		b.WriteString(",v2=")
		b.WriteString(v2Hex)
	}
	return b.String()
}

// SignDualHeader signs body with the primary secret (v1) and, when
// secondary is non-empty, also with the rotation secret (v2).
func SignDualHeader(primary, secondary []byte, unixSeconds int64, body []byte) string {
	v1 := SignHMACSHA256(primary, unixSeconds, body)
	v2 := ""
	if len(secondary) > 0 {
		v2 = SignHMACSHA256(secondary, unixSeconds, body)
	}
	return FormatSignatureHeader(unixSeconds, v1, v2)
}

// VerifySignatureHeader reports whether any vN signature in header
// matches body at unixSeconds under secret (constant-time compare).
// Receivers supporting rotation call it once per candidate secret.
func VerifySignatureHeader(header string, secret []byte, unixSeconds int64, body []byte) bool {
	want := SignHMACSHA256(secret, unixSeconds, body)
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "v1=") || strings.HasPrefix(part, "v2=") {
			got := strings.TrimPrefix(strings.TrimPrefix(part, "v1="), "v2=")
			if hmac.Equal([]byte(got), []byte(want)) {
				return true
			}
		}
	}
	return false
}
