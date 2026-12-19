// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// ErrResidencyViolation indicates the resolved model target violates the
// host-authoritative data-residency fence of the connection (TP-IMP-0061,
// AC-009-02).
var ErrResidencyViolation = errors.New("broker: model target violates data residency policy")

// PrefixAffinityHeader is the declarative static header a prefix-affinity
// adapter (e.g. @tanpopo/vllm-llmd) sets to request host-side tenant-keyed
// prefix hashing. The broker replaces the placeholder value with the hash
// before dialing; the placeholder itself is never sent upstream.
const PrefixAffinityHeader = "X-Tanpopo-Prefix-Hash"

const prefixAffinityPlaceholder = "tenant-hash-v1"

// extractModelID resolves the upstream model identifier from the target URL
// path (Bedrock /model/{id}/converse, Vertex /models/{id}:verb) or from the
// top-level JSON body "model" field. It returns "" when neither is present.
// normalizeModelID canonicalizes a model identifier for fence matching
// (L-2): percent-unescape, trim, and lowercase so encoded or mixed-case
// forms (GLOBAL., :CLOUD, %2E-prefixed ids) cannot bypass the fence.
func normalizeModelID(m string) string {
	if un, err := url.PathUnescape(m); err == nil {
		m = un
	}
	return strings.ToLower(strings.TrimSpace(m))
}

func extractModelID(parsedURL *url.URL, body []byte) string {
	if parsedURL != nil {
		parts := strings.Split(strings.Trim(parsedURL.Path, "/"), "/")
		for i, seg := range parts {
			if (seg == "model" || seg == "models") && i+1 < len(parts) {
				m := parts[i+1]
				if idx := strings.IndexByte(m, ':'); idx >= 0 {
					m = m[:idx]
				}
				if m != "" {
					return normalizeModelID(m)
				}
			}
		}
	}
	if len(body) == 0 {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil {
		return ""
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return ""
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return ""
		}
		key, _ := keyTok.(string)
		if key == "model" {
			var m string
			if err := dec.Decode(&m); err == nil {
				return normalizeModelID(m)
			}
			return ""
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return ""
		}
	}
	return ""
}

// enforceResidency fails closed before any credential unsealing or socket
// activity when the model target crosses the connection residency fence:
// Ollama "*:cloud" models under ON_PREM connections, and Bedrock "global.*"
// inference profiles under EU-fenced connections (region or endpoint host).
//
// Unknown-model residual (documented, L-2): when neither the target URL nor
// the JSON body carries a model identifier, enforcement cannot fire. Every
// supported chat/embeddings dialect carries a top-level "model" field (or a
// Bedrock/Vertex model path segment), and ingress normalization rejects
// requests without one before dispatch, so an empty extraction means the
// request shape fell outside the supported dialects; SSRF host gating and
// credential audience checks still apply on that path.
// euFencedRegion reports whether a connection data-region token fences the
// connection to the EU (R1: EU, EU_* and EU-* tokens such as EU_CENTRAL_1).
func euFencedRegion(region string) bool {
	r := strings.ToUpper(strings.TrimSpace(region))
	return r == "EU" || strings.HasPrefix(r, "EU_") || strings.HasPrefix(r, "EU-")
}

func hostHasEULabel(parsedURL *url.URL) bool {
	if parsedURL == nil {
		return false
	}
	for _, label := range strings.Split(strings.ToLower(parsedURL.Hostname()), ".") {
		if strings.HasPrefix(label, "eu-") {
			return true
		}
	}
	return false
}

func enforceResidency(dataRegion string, parsedURL *url.URL, body []byte) error {
	region := strings.ToUpper(strings.TrimSpace(dataRegion))
	euRegion := euFencedRegion(region)
	euHost := hostHasEULabel(parsedURL)
	// Fast path: when the connection region is neither ON_PREM nor
	// EU-fenced and the endpoint host carries no EU label, neither fence
	// can fire, so skip model extraction entirely. This keeps large-body
	// requests (e.g. 20 MiB multimodal payloads) off an unconditional
	// body scan on the hot path; semantics are unchanged.
	if region != "ON_PREM" && !euRegion && !euHost {
		return nil
	}
	model := extractModelID(parsedURL, body)
	if model == "" {
		return nil
	}
	cloudViolation := strings.HasSuffix(model, ":cloud") && region == "ON_PREM"
	globalViolation := strings.HasPrefix(model, "global.") && (euRegion || euHost)
	if !cloudViolation && !globalViolation {
		return nil
	}
	class := "global_profile"
	if cloudViolation {
		class = "cloud_tag"
	}
	return &egress.Error{
		HTTPStatus: http.StatusForbidden,
		Code:       "residency_violation",
		Message:    "model target violates connection data residency policy (" + class + ")",
		Err:        ErrResidencyViolation,
	}
}

// extractPrefixText returns the stable prompt prefix used for affinity
// routing: the system prompt when present, otherwise the first message text.
func extractPrefixText(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var doc struct {
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		SystemInstruction struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return ""
	}
	if len(doc.SystemInstruction.Parts) > 0 && doc.SystemInstruction.Parts[0].Text != "" {
		return doc.SystemInstruction.Parts[0].Text
	}
	if len(doc.System) > 0 {
		if s := messageText(doc.System); s != "" {
			return s
		}
	}
	for _, m := range doc.Messages {
		if strings.EqualFold(m.Role, "system") || strings.EqualFold(m.Role, "developer") {
			if s := messageText(m.Content); s != "" {
				return s
			}
		}
	}
	for _, m := range doc.Messages {
		if s := messageText(m.Content); s != "" {
			return s
		}
	}
	return ""
}

func messageText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		for _, p := range parts {
			if p.Text != "" {
				return p.Text
			}
		}
	}
	return ""
}

// applyPrefixAffinity replaces the placeholder affinity header with a
// tenant-keyed SHA-256 hash of the prompt prefix. The hash contains zero
// plaintext prompt substrings (AC-010-02). When no prefix can be extracted
// the header is removed rather than sending the placeholder upstream.
func applyPrefixAffinity(orgID string, req EgressRequest, gated *http.Request) {
	if gated == nil {
		return
	}
	placeholder := false
	for k, v := range req.SafeHeaders {
		if strings.EqualFold(strings.TrimSpace(k), PrefixAffinityHeader) && strings.TrimSpace(v) == prefixAffinityPlaceholder {
			placeholder = true
			break
		}
	}
	if !placeholder {
		return
	}
	prefix := extractPrefixText(req.BodyBytes)
	if prefix == "" {
		gated.Header.Del(PrefixAffinityHeader)
		return
	}
	sum := sha256.Sum256([]byte(orgID + "\x00" + prefix))
	gated.Header.Set(PrefixAffinityHeader, hex.EncodeToString(sum[:]))
}
