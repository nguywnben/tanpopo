// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/ingress/native"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
)

// FEAT-002 (TP-IMP-0066): top-level native vendor SDK endpoints.
// POST /v1/messages (+ /count_tokens) for Anthropic SDKs and
// POST /v1beta/models/{model}:{action} (+ /v1beta/interactions) for Google
// GenAI SDKs delegate losslessly to the /native/{dialect}/* passthrough
// (zero body rewriting: cache_control, thinking/thoughtSignature and
// grounding metadata pass through byte-identical), while host-generated
// failures are serialized in native vendor error envelopes instead of the
// canonical Data Plane envelope. Split --role=data-plane deployments serve
// these routes identically because both handlers mount on --listen (FND-013).

var geminiTopLevelActions = map[string]struct{}{
	"generateContent":       {},
	"streamGenerateContent": {},
	"countTokens":           {},
	"embedContent":          {},
}

// handleTopLevelMessages serves POST /v1/messages and
// POST /v1/messages/count_tokens (Anthropic dialect).
func (s *Server) handleTopLevelMessages(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern(r.URL.Path)
	meta := ingressFromContext(r.Context())
	if hasQueryKeyParam(r) {
		writeVendorError(w, "anthropic", meta.RequestID, http.StatusBadRequest, "invalid_request_error", "Query-string API keys are not accepted; authenticate with the Authorization or x-api-key header.")
		return
	}
	if r.Method != http.MethodPost {
		writeVendorError(w, "anthropic", meta.RequestID, http.StatusMethodNotAllowed, "invalid_request_error", "POST is required on /v1/messages.")
		return
	}
	s.delegateTopLevel(w, r, "anthropic", r.URL.Path)
}

// handleTopLevelGemini serves POST /v1beta/models/{model}:{action} and
// POST /v1beta/interactions (Gemini dialect).
func (s *Server) handleTopLevelGemini(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1beta/models/{model}:{action}")
	meta := ingressFromContext(r.Context())
	if hasQueryKeyParam(r) {
		// AC-002-03: Google INVALID_ARGUMENT, key value never echoed (BRULE-044).
		writeVendorError(w, "gemini", meta.RequestID, http.StatusBadRequest, "invalid_request_error", "Query-string API keys are not accepted; authenticate with the Authorization or x-goog-api-key header.")
		return
	}
	if r.Method != http.MethodPost {
		writeVendorError(w, "gemini", meta.RequestID, http.StatusMethodNotAllowed, "invalid_request_error", "POST is required on /v1beta/models/*.")
		return
	}
	upstreamPath, ok := parseGeminiTopLevelPath(r.URL.Path)
	if !ok {
		writeVendorError(w, "gemini", meta.RequestID, http.StatusBadRequest, "invalid_request_error", "Path must be /v1beta/models/{model}:{generateContent|streamGenerateContent|countTokens|embedContent} or /v1beta/interactions.")
		return
	}
	s.delegateTopLevel(w, r, "gemini", upstreamPath)
}

// parseGeminiTopLevelPath parses the rightmost ':' after /v1beta/models/
// (spec §2.2) so '/' subpaths inside publisher-style model names survive.
func parseGeminiTopLevelPath(p string) (string, bool) {
	if p == "/v1beta/interactions" {
		return p, true
	}
	rest, found := strings.CutPrefix(p, "/v1beta/models/")
	if !found || rest == "" {
		return "", false
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx == len(rest)-1 {
		return "", false
	}
	model, action := rest[:idx], rest[idx+1:]
	if _, ok := geminiTopLevelActions[action]; !ok {
		return "", false
	}
	// Native path-model extraction cuts at the first ':', so ':' inside the
	// model segment would misroute; reject it host-side (400, 0 egress).
	if strings.Contains(model, ":") {
		return "", false
	}
	for _, seg := range strings.Split(model, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	return "/v1beta/models/" + rest, true
}

func hasQueryKeyParam(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	_, has := r.URL.Query()["key"]
	return has
}

// delegateTopLevel rewrites the public vendor path to its internal
// /native/{dialect}/... form and runs the lossless passthrough handler,
// translating host-generated canonical errors to vendor envelopes.
func (s *Server) delegateTopLevel(w http.ResponseWriter, r *http.Request, vendor, upstreamPath string) {
	meta := ingressFromContext(r.Context())
	if s.nativeHandler == nil {
		writeVendorError(w, vendor, meta.RequestID, http.StatusServiceUnavailable, "api_error", "Native passthrough is not configured on this data plane.")
		return
	}
	r2 := r.Clone(native.WithTopLevelInfo(r.Context(), native.TopLevelInfo{Vendor: vendor, OriginalPath: r.URL.Path}))
	u := *r.URL
	u.Path = "/native/" + vendor + upstreamPath
	u.RawPath = ""
	r2.URL = &u
	r2.RequestURI = u.RequestURI()
	dw := newVendorDelayedWriter(w)
	s.serveNativeGuarded(dw, r2)
	dw.finish(vendor, meta.RequestID)
}

// serveNativeGuarded is the TP-IMP-0077 pre-egress guardrail wrapper
// around the native passthrough handler (AC-054-01 /v1/*, /mcp, /a2a
// surfaces and AC-054-04 uninspectable passthrough). Requests without
// a body pass through untouched. Body-bearing requests are buffered
// under the data-plane body bound, scanned in-boundary (deterministic
// secret/PII/GlassWorm + TOOL_OUTPUT_ONLY shield + default-deny hosted
// remote-MCP), and only then handed to the native handler with the
// body restored byte-identical. Oversized or non-JSON bodies are
// uninspectable and fail closed (422 dlp_pre_egress_blocked, 0 egress).
// The wrapper runs pre-auth (the Virtual Key resolves inside the
// native handler), so hosted-MCP allowlisting is not available here:
// any hosted MCP server_url is denied by default at this boundary.
func (s *Server) serveNativeGuarded(w http.ResponseWriter, r *http.Request) {
	if s.nativeHandler == nil {
		s.handleNotFound(w, r)
		return
	}
	if r.Body == nil || r.ContentLength == 0 {
		s.nativeHandler.ServeHTTP(w, r)
		return
	}
	meta := ingressFromContext(r.Context())
	limit := s.maxReqBodyBytes
	if limit <= 0 {
		limit = 32 << 20
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		uninspectable := &guardrail.BlockError{Code: guardrail.DLPCode, Status: http.StatusUnprocessableEntity}
		s.recordNativeGuardrailDenial(r.Context(), meta.RequestID, uninspectable)
		writeCanonicalError(w, meta.RequestID, http.StatusUnprocessableEntity, guardrail.DLPCode, "invalid_request_error", "Native passthrough request body is uninspectable by the pre-egress guardrail.", false)
		return
	}
	defer clear(raw)
	if block := s.checkNativeGuardrail(raw); block != nil {
		s.recordNativeGuardrailDenial(r.Context(), meta.RequestID, block)
		writeCanonicalError(w, meta.RequestID, block.Status, block.Code, "invalid_request_error", "Request blocked by pre-egress guardrail policy.", false)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	s.nativeHandler.ServeHTTP(w, r)
}

// recordNativeGuardrailDenial audits a native-wrapper block (QA F8).
// The wrapper runs pre-auth, so the event is system-actor redacted
// metadata only (code + category digests, never payloads).
func (s *Server) recordNativeGuardrailDenial(ctx context.Context, reqID string, block *guardrail.BlockError) {
	if s == nil || s.audit == nil || block == nil {
		return
	}
	cats := make([]string, 0, len(block.Findings))
	for _, f := range block.Findings {
		cats = append(cats, fmt.Sprintf("%s:%s", f.Category, f.DigestSHA256))
	}
	_ = s.audit.Append(ctx, storageport.AuditEvent{
		ID: idgen.MustNew(idgen.PrefixAudit), CreatedAtMs: s.nowMs(),
		ActorKind: "system", ActorID: "native-passthrough", EntryPoint: storageport.AuditEntryPointDataPlaneGuard,
		EventType: guardrail.DLPCode, TargetType: "guardrail_block", TargetID: block.Code,
		RequestID:    &reqID,
		MetadataJSON: fmt.Sprintf(`{"code":%q,"findings":%q,"surface":"native"}`, block.Code, strings.Join(cats, ",")),
	})
}

// checkNativeGuardrail scans one native passthrough body. It is the
// pre-auth sibling of checkGuardrailPreEgress (chat/responses).
func (s *Server) checkNativeGuardrail(raw []byte) *guardrail.BlockError {
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return &guardrail.BlockError{Code: guardrail.DLPCode, Status: http.StatusUnprocessableEntity}
	}
	// Default-deny hosted remote MCP (allowlist is key-scoped and
	// unavailable pre-auth at this boundary; see serveNativeGuarded).
	if urls := nativeRemoteMCPURLs(obj); len(urls) > 0 {
		return &guardrail.BlockError{Code: guardrail.CodeRemoteMCPBypass, Status: http.StatusForbidden}
	}
	pipe := s.guardrailPipeline()
	scanner := pipe.Scanner
	if scanner == nil {
		scanner = &guardrail.Scanner{}
	}
	var findings []guardrail.Finding
	for _, seg := range guardrailSegments(obj) {
		if seg.role == "tool" || seg.role == "function" {
			findings = append(findings, guardrail.ScanToolOutput(seg.text, scanner)...)
			continue
		}
		findings = append(findings, scanner.Scan(seg.text)...)
	}
	for _, text := range geminiContentTexts(obj) {
		findings = append(findings, scanner.Scan(text)...)
	}
	if len(findings) == 0 {
		return nil
	}
	return guardrail.BlockForFindings(findings)
}

func nativeRemoteMCPURLs(obj map[string]any) []string {
	var urls []string
	add := func(v any) {
		if m, ok := v.(map[string]any); ok {
			if u := guardrail.RemoteMCPURL(m); u != "" {
				urls = append(urls, u)
			}
		}
	}
	if tools, ok := obj["tools"].([]any); ok {
		for _, t := range tools {
			add(t)
		}
	}
	if servers, ok := obj["mcp_servers"].([]any); ok {
		for _, srv := range servers {
			add(srv)
		}
	}
	return urls
}

// geminiContentTexts extracts Gemini contents[].parts[].text strings.
func geminiContentTexts(obj map[string]any) []string {
	var out []string
	contents, ok := obj["contents"].([]any)
	if !ok {
		return out
	}
	for _, c := range contents {
		item, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if parts, ok := item["parts"].([]any); ok {
			for _, p := range parts {
				if m, ok := p.(map[string]any); ok {
					if txt, ok := m["text"].(string); ok && txt != "" {
						out = append(out, txt)
					}
				}
			}
		}
	}
	return out
}

// writeVendorError serializes a host-generated failure in the vendor-native
// envelope: Anthropic {"type":"error","error":{"type":...,"message":...}} or
// Google {"error":{"code":...,"message":...,"status":...}}.
func writeVendorError(w http.ResponseWriter, vendor, reqID string, status int, errType, message string) {
	body, merr := marshalVendorError(vendor, status, errType, message)
	if merr != nil {
		writeCanonicalError(w, reqID, status, "internal_error", "api_error", "Failed to serialize vendor error.", true)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func marshalVendorError(vendor string, status int, errType, message string) ([]byte, error) {
	message = scrubVendorMessage(message)
	if vendor == "gemini" {
		return json.Marshal(map[string]any{
			"error": map[string]any{
				"code":    status,
				"message": message,
				"status":  googleErrorStatus(status),
			},
		})
	}
	return json.Marshal(map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    anthropicErrorType(status, errType),
			"message": message,
		},
	})
}

func anthropicErrorType(status int, canonicalType string) string {
	switch canonicalType {
	case "invalid_request_error", "authentication_error", "permission_error", "not_found_error", "rate_limit_error", "overloaded_error":
		if status == 529 {
			return "overloaded_error"
		}
		return canonicalType
	}
	switch {
	case status == 529:
		return "overloaded_error"
	case status == 401:
		return "authentication_error"
	case status == 403:
		return "permission_error"
	case status == 404:
		return "not_found_error"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status >= 500:
		return "api_error"
	default:
		return "invalid_request_error"
	}
}

func googleErrorStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "ALREADY_EXISTS"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	default:
		return "INTERNAL"
	}
}

// scrubVendorMessage is defense-in-depth (BRULE-044): vendor envelopes must
// never echo a caller Virtual Key substring even if a canonical message did.
func scrubVendorMessage(message string) string {
	if strings.Contains(message, "vk_tp_") || strings.Contains(message, "wst_tp_") {
		return "Request failed."
	}
	return message
}

// translateCanonicalToVendor converts a buffered canonical error body into
// the vendor envelope. ok=false leaves the canonical bytes untouched.
func translateCanonicalToVendor(vendor string, status int, canonicalBody []byte) ([]byte, bool) {
	var parsed struct {
		Error struct {
			Code      string `json:"code"`
			Type      string `json:"type"`
			Message   string `json:"message"`
			Retryable bool   `json:"retryable"`
		} `json:"error"`
	}
	if err := json.Unmarshal(canonicalBody, &parsed); err != nil || strings.TrimSpace(parsed.Error.Message) == "" {
		return nil, false
	}
	body, err := marshalVendorError(vendor, status, parsed.Error.Type, parsed.Error.Message)
	if err != nil {
		return nil, false
	}
	return body, true
}

const maxBufferedVendorErrorBytes = 1 << 20

// vendorDelayedWriter holds host-generated error responses until the native
// handler returns so they can be translated to vendor envelopes, while
// streaming/success responses commit passthrough on the first body write.
type vendorDelayedWriter struct {
	underlying  http.ResponseWriter
	status      int
	wroteHeader bool
	committed   bool
	buf         bytes.Buffer
}

func newVendorDelayedWriter(w http.ResponseWriter) *vendorDelayedWriter {
	return &vendorDelayedWriter{underlying: w}
}

func (d *vendorDelayedWriter) Header() http.Header { return d.underlying.Header() }

func (d *vendorDelayedWriter) WriteHeader(status int) {
	if d.committed {
		d.underlying.WriteHeader(status)
		return
	}
	if !d.wroteHeader {
		d.status = status
		d.wroteHeader = true
	}
}

func (d *vendorDelayedWriter) Write(p []byte) (int, error) {
	if !d.wroteHeader {
		d.WriteHeader(http.StatusOK)
	}
	if d.committed {
		return d.underlying.Write(p)
	}
	if d.status >= 400 {
		if d.buf.Len()+len(p) > maxBufferedVendorErrorBytes {
			d.commitBufferedRaw()
			return d.underlying.Write(p)
		}
		return d.buf.Write(p)
	}
	d.committed = true
	d.underlying.WriteHeader(d.status)
	return d.underlying.Write(p)
}

// Flush implements http.Flusher for SSE pumps once committed.
func (d *vendorDelayedWriter) Flush() {
	if d.committed {
		if f, ok := d.underlying.(http.Flusher); ok {
			f.Flush()
		}
	}
}

// Unwrap lets http.ResponseController reach the underlying connection
// (deadlines/hijack) through the delay layer.
func (d *vendorDelayedWriter) Unwrap() http.ResponseWriter { return d.underlying }

func (d *vendorDelayedWriter) commitBufferedRaw() {
	d.underlying.WriteHeader(d.status)
	if d.buf.Len() > 0 {
		_, _ = d.underlying.Write(d.buf.Bytes())
		d.buf.Reset()
	}
	d.committed = true
}

// finish flushes a still-buffered response, translating canonical errors.
func (d *vendorDelayedWriter) finish(vendor, reqID string) {
	if d.committed {
		return
	}
	code := d.status
	if !d.wroteHeader {
		code = http.StatusOK
	}
	if code >= 400 {
		if translated, ok := translateCanonicalToVendor(vendor, code, d.buf.Bytes()); ok {
			d.underlying.Header().Set("Content-Type", "application/json; charset=utf-8")
			d.underlying.Header().Set("Cache-Control", "no-store")
			d.underlying.Header().Set("X-Tanpopo-Request-Id", reqID)
			d.underlying.WriteHeader(code)
			_, _ = d.underlying.Write(translated)
			d.committed = true
			return
		}
	}
	d.underlying.WriteHeader(code)
	if d.buf.Len() > 0 {
		_, _ = d.underlying.Write(d.buf.Bytes())
	}
	d.committed = true
}
