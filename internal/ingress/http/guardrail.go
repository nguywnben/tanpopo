// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0077 (FEAT-054..057, BRULE-026/027): pre-egress guardrail
// enforcement for the unified HTTP data plane. Stage-1 deterministic
// scanning (secret/PII/GlassWorm), TOOL_OUTPUT_ONLY indirect
// injection scanning, and the Anthropic mcp_servers remote-MCP
// firewall all run in-boundary before admission/upstream egress, so
// a block sends 0 bytes upstream (AC-054-01). The hosted tools[]
// remote-MCP firewall already runs in the handlers
// (deniedRemoteMCPServerURL, TP-IMP-0067); this adds the
// mcp_servers shape and the content pipeline.

package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
)

func (s *Server) guardrailPipeline() *guardrail.Pipeline {
	if s != nil && s.guardrailPipe != nil {
		return s.guardrailPipe
	}
	return guardrail.DefaultPipeline()
}

// guardrailSegment is one scannable text with its role context.
type guardrailSegment struct {
	role string
	text string
}

// guardrailSegments extracts scannable texts from a decoded request
// object across live shapes (QA F1): messages[]/input[] items with
// string content, string-form input, Anthropic system block arrays,
// content parts (text/input_text/output_text), Anthropic tool_result
// nested content (mapped to the tool role), and tool output fields.
func guardrailSegments(obj map[string]any) []guardrailSegment {
	var segs []guardrailSegment
	for _, key := range []string{"system", "instructions"} {
		segs = append(segs, contentSegments("system", obj[key])...)
	}
	if v, ok := obj["input"].(string); ok && v != "" {
		segs = append(segs, guardrailSegment{role: "user", text: v})
	}
	for _, key := range []string{"messages", "input"} {
		items, ok := obj[key].([]any)
		if !ok {
			continue
		}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			role, _ := item["role"].(string)
			typ, _ := item["type"].(string)
			if role == "" {
				// Responses input items: function_call_output etc.
				if strings.Contains(typ, "function_call_output") || strings.Contains(typ, "tool") {
					role = "tool"
				}
			}
			segs = append(segs, guardrailSegmentsFromContent(role, item)...)
		}
	}
	return segs
}

// contentSegments extracts texts from a content value that is a
// string, a part map, or an array of parts. Anthropic tool_result
// parts (surface and nested) map to the tool role; text-bearing
// parts contribute their text/content strings.
func contentSegments(role string, content any) []guardrailSegment {
	var segs []guardrailSegment
	switch c := content.(type) {
	case string:
		if c != "" {
			segs = append(segs, guardrailSegment{role: role, text: c})
		}
	case []any:
		for _, p := range c {
			m, ok := p.(map[string]any)
			if !ok {
				continue
			}
			partRole := role
			if typ, _ := m["type"].(string); typ == "tool_result" {
				partRole = "tool"
			}
			segs = append(segs, contentSegments(partRole, m["text"])...)
			segs = append(segs, contentSegments(partRole, m["content"])...)
			segs = append(segs, contentSegments(partRole, m["output"])...)
		}
	case map[string]any:
		if typ, _ := c["type"].(string); typ == "tool_result" {
			role = "tool"
		}
		segs = append(segs, contentSegments(role, c["text"])...)
		segs = append(segs, contentSegments(role, c["content"])...)
		segs = append(segs, contentSegments(role, c["output"])...)
	}
	return segs
}

func guardrailSegmentsFromContent(role string, item map[string]any) []guardrailSegment {
	var segs []guardrailSegment
	segs = append(segs, contentSegments(role, item["content"])...)
	segs = append(segs, contentSegments(role, item["output"])...)
	if calls, ok := item["tool_calls"].([]any); ok {
		for _, c := range calls {
			if m, ok := c.(map[string]any); ok {
				if fn, ok := m["function"].(map[string]any); ok {
					segs = append(segs, contentSegments(role, fn["arguments"])...)
				}
			}
		}
	}
	return segs
}

// deniedAnthropicMCPServerURL returns the first mcp_servers[].server_url
// not allowlisted on the Virtual Key (AC-057-01 Anthropic shape).
func deniedAnthropicMCPServerURL(obj map[string]any, key *snapshot.VirtualKeyView) string {
	raw, ok := obj["mcp_servers"].([]any)
	if !ok {
		return ""
	}
	var urls []string
	for _, e := range raw {
		if m, ok := e.(map[string]any); ok {
			urls = append(urls, guardrail.RemoteMCPURL(m))
		}
	}
	var allow []string
	if key != nil {
		allow = key.AllowedMCPTools
	}
	return guardrail.DeniedRemoteMCP(urls, allow)
}

// guardrailClassification resolves the org/project classification
// policy from the snapshot catalog (TP-IMP-0077 ruling item 2a).
// Absent rows mean the default BLOCK posture.
func (s *Server) guardrailClassification(key *snapshot.VirtualKeyView) (guardrail.ClassificationPolicy, bool) {
	if s == nil || s.snapshots == nil || key == nil {
		return guardrail.ClassificationPolicy{}, false
	}
	view, ok := s.snapshots.ClassificationPolicyFor(key.OrgID, key.ProjectID)
	if !ok {
		return guardrail.ClassificationPolicy{}, false
	}
	pol := guardrail.ClassificationPolicy{
		Class: guardrail.ClassPIIDetection,
		Mode:  guardrail.ModeFailClosed,
	}
	switch view.PIIAction {
	case "REVERSIBLE_TOKENIZE_RAM":
		pol.Tokenization = guardrail.TokenizeReversible
	case "REDACT_IRREVERSIBLE":
		pol.Tokenization = guardrail.TokenizeRedact
	default:
		pol.Tokenization = guardrail.TokenizeBlock
	}
	return pol, true
}

// checkGuardrailPreEgress runs the full stage-1 pipeline over rawBody.
// It returns nil when egress may proceed. Findings carry digests
// only; matched plaintext never leaves this function. When the
// classification policy activates REVERSIBLE_TOKENIZE_RAM and the
// findings are PII-only, it returns a request-scoped tokenizer and
// the tokenized body (secrets/GlassWorm/injection still BLOCK).
func (s *Server) checkGuardrailPreEgress(ctx context.Context, rawBody []byte, key *snapshot.VirtualKeyView) (*guardrail.BlockError, *guardrail.Tokenizer, []byte) {
	var obj map[string]any
	// UseNumber (QA R6): tokenize-and-forward re-marshals this
	// object, so numbers must survive verbatim (9007199254740993
	// must not degrade through float64).
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		// Fail closed on uninspectable payloads (SA Low): handlers
		// strict-parse before this gate today, but a future caller
		// must not inherit a fail-open empty-object fallback.
		return &guardrail.BlockError{Code: guardrail.DLPCode, Status: http.StatusUnprocessableEntity}, nil, nil
	}
	if denied := deniedAnthropicMCPServerURL(obj, key); denied != "" {
		return &guardrail.BlockError{Code: guardrail.CodeRemoteMCPBypass, Status: http.StatusForbidden}, nil, nil
	}
	pipe := s.guardrailPipeline()
	scanner := pipe.Scanner
	if scanner == nil {
		scanner = &guardrail.Scanner{}
	}
	segs := guardrailSegments(obj)
	var findings []guardrail.Finding
	var texts []string
	for _, seg := range segs {
		texts = append(texts, seg.text)
		if seg.role == "tool" || seg.role == "function" {
			// TOOL_OUTPUT_ONLY shield; system/user text is never
			// injection-scanned (AC-057-03 role separation).
			findings = append(findings, guardrail.ScanToolOutput(seg.text, scanner)...)
			continue
		}
		findings = append(findings, scanner.Scan(seg.text)...)
	}
	if len(findings) > 0 {
		// Tokenize-and-forward (ruling item 2c): under
		// REVERSIBLE_TOKENIZE_RAM, PII-only findings tokenize
		// instead of blocking; secret/GlassWorm/injection/custom
		// findings still BLOCK with precedence codes.
		if pol, ok := s.guardrailClassification(key); ok && pol.Tokenization == guardrail.TokenizeReversible && piiOnlyFindings(findings) {
			// SA Medium (R7): connector consultation must also
			// run on the tokenize branch — an enabled but
			// unprovisioned connector fails closed 503 here too,
			// and a provisioned detector's neural findings block
			// before any tokenized egress. Never silently skip a
			// mandatory detector when deterministic PII is present.
			if berr := consultGuardrailConnectors(ctx, pipe, texts); berr != nil {
				return berr, nil, nil
			}
			tok := guardrail.NewTokenizer(scanner)
			transformed, terr := tokenizeRequestBody(obj, tok)
			if terr != nil {
				tok.Close()
				return &guardrail.BlockError{Code: guardrail.CodeGuardrailUnavailable, Status: http.StatusServiceUnavailable}, nil, nil
			}
			return nil, tok, transformed
		}
		return guardrail.BlockForFindings(findings), nil, nil
	}
	// Live connector consultation (FEAT-056, QA F4): enabled
	// declarations from the shared registry run after stage-1
	// completes clean, sequentially and fail-closed. A connector
	// whose detector/client is not provisioned in this process
	// fails closed with 503 guardrail_unavailable (AC-136-02)
	// rather than silently passing egress.
	if berr := consultGuardrailConnectors(ctx, pipe, texts); berr != nil {
		return berr, nil, nil
	}
	return nil, nil, nil
}

// consultGuardrailConnectors runs live connector consultation
// (FEAT-056) over the joined segment texts, sequentially and
// fail-closed: an enabled connector whose detector/client is not
// provisioned in this process fails closed with 503
// guardrail_unavailable (AC-136-02) rather than silently passing
// egress. Shared by the clean path and the tokenize branch (SA
// Medium R7) so neither egress route can skip a mandatory detector.
func consultGuardrailConnectors(ctx context.Context, pipe *guardrail.Pipeline, texts []string) *guardrail.BlockError {
	conns := guardrail.DefaultRegistry.EnabledConnectors()
	if len(conns) == 0 {
		return nil
	}
	joined := strings.Join(texts, "\n")
	stage := &guardrail.Pipeline{Scanner: pipe.Scanner, Mode: pipe.Mode, Class: pipe.Class}
	_, _, berr := stage.WithConnectors(conns...).ScanWithConnectors(ctx, joined)
	return berr
}

func piiOnlyFindings(findings []guardrail.Finding) bool {
	for _, f := range findings {
		if !strings.HasPrefix(string(f.Category), "pii_") {
			return false
		}
	}
	return len(findings) > 0
}

// tokenizeRequestBody rewrites scanned string leaves (system,
// instructions, messages/input subtrees) with tokenizer
// placeholders and re-marshals with numbers preserved.
func tokenizeRequestBody(obj map[string]any, tok *guardrail.Tokenizer) ([]byte, error) {
	var walk func(v any) any
	var walkScoped func(v any) any
	walkScoped = func(v any) any {
		switch t := v.(type) {
		case string:
			return tok.Tokenize(t)
		case []any:
			for i, e := range t {
				t[i] = walkScoped(e)
			}
			return t
		case map[string]any:
			for k, e := range t {
				t[k] = walkScoped(e)
			}
			return t
		default:
			return v
		}
	}
	walk = walkScoped
	for _, key := range []string{"system", "instructions", "messages", "input"} {
		if v, ok := obj[key]; ok {
			obj[key] = walk(v)
		}
	}
	return json.Marshal(obj)
}

// checkGuardrailAllStrings is the aux-surface variant (QA F3):
// FIM prompt/suffix, rerank query/documents, embeddings input,
// decisions/moderations input, and conversation items carry free
// text outside messages/input shapes, so every string leaf is
// deterministic-scanned (model/id routing fields excluded).
func (s *Server) checkGuardrailAllStrings(ctx context.Context, rawBody []byte, key *snapshot.VirtualKeyView) *guardrail.BlockError {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil || obj == nil {
		return &guardrail.BlockError{Code: guardrail.DLPCode, Status: http.StatusUnprocessableEntity}
	}
	if denied := deniedAnthropicMCPServerURL(obj, key); denied != "" {
		return &guardrail.BlockError{Code: guardrail.CodeRemoteMCPBypass, Status: http.StatusForbidden}
	}
	pipe := s.guardrailPipeline()
	scanner := pipe.Scanner
	if scanner == nil {
		scanner = &guardrail.Scanner{}
	}
	var texts []string
	var findings []guardrail.Finding
	var walk func(v any, keyHint string)
	walk = func(v any, keyHint string) {
		switch t := v.(type) {
		case string:
			switch keyHint {
			case "model", "encoding_format", "id", "type":
				return
			}
			if t == "" {
				return
			}
			texts = append(texts, t)
			findings = append(findings, scanner.Scan(t)...)
		case []any:
			for _, e := range t {
				walk(e, keyHint)
			}
		case map[string]any:
			for k, e := range t {
				walk(e, k)
			}
		}
	}
	walk(obj, "")
	if len(findings) > 0 {
		return guardrail.BlockForFindings(findings)
	}
	if conns := guardrail.DefaultRegistry.EnabledConnectors(); len(conns) > 0 {
		stage := &guardrail.Pipeline{Scanner: pipe.Scanner, Mode: pipe.Mode, Class: pipe.Class}
		_, _, berr := stage.WithConnectors(conns...).ScanWithConnectors(ctx, strings.Join(texts, "\n"))
		if berr != nil {
			return berr
		}
	}
	return nil
}

// enforceGuardrailPreEgress writes the canonical block response and
// a redacted audit event (digests/categories only) when blocked.
// On success it returns the (possibly tokenized) egress body and
// the request-scoped tokenizer (nil unless tokenize-and-forward
// activated; caller owns Close).
func (s *Server) enforceGuardrailPreEgress(w http.ResponseWriter, r *http.Request, reqID string, key *snapshot.VirtualKeyView, rawBody []byte) ([]byte, *guardrail.Tokenizer, bool) {
	block, tok, transformed := s.checkGuardrailPreEgress(r.Context(), rawBody, key)
	if block == nil {
		if transformed != nil {
			return transformed, tok, true
		}
		return rawBody, nil, true
	}
	s.recordGuardrailDenial(r.Context(), key, reqID, block)
	// dlp_pre_egress_blocked (422, unit-owned catalog code) remains
	// the audit event identity; the wire code is the category code
	// asserted by AC-054-01/055-01/057-03.
	writeCanonicalError(w, reqID, block.Status, block.Code, "invalid_request_error", "Request blocked by pre-egress guardrail policy.", false)
	return nil, nil, false
}

// --- Streaming guardrail state (ruling items 1+2d) ---

type guardrailTokenizerCtxKey struct{}

// withGuardrailTokenizer threads the request-scoped tokenizer into
// downstream attempt contexts (sync rehydration + streaming).
func withGuardrailTokenizer(ctx context.Context, tok *guardrail.Tokenizer) context.Context {
	if tok == nil {
		return ctx
	}
	return context.WithValue(ctx, guardrailTokenizerCtxKey{}, tok)
}

func guardrailTokenizerFromCtx(ctx context.Context) *guardrail.Tokenizer {
	if ctx == nil {
		return nil
	}
	if tok, ok := ctx.Value(guardrailTokenizerCtxKey{}).(*guardrail.Tokenizer); ok {
		return tok
	}
	return nil
}

// rehydrateGuardrailBytes applies token rehydration to a complete
// sync response body when a tokenizer is active.
func rehydrateGuardrailBytes(ctx context.Context, body []byte) []byte {
	tok := guardrailTokenizerFromCtx(ctx)
	if tok == nil || len(body) == 0 {
		return body
	}
	r := guardrail.NewRehydrator(tok)
	out := r.Feed(body)
	out += r.Flush()
	return []byte(out)
}

// streamGuardState is the per-stream SSE frame transform: outgoing
// frame bytes pass through the rune-safe holdback scanner (split
// secrets/PII/GlassWorm across frames are intercepted pre-client)
// and, when tokenization is active, the rehydrator.
type streamGuardState struct {
	hold *guardrail.RuneSafeHoldbackScanner
	rehy *guardrail.Rehydrator
}

func (s *Server) newStreamGuardState(ctx context.Context) *streamGuardState {
	pipe := s.guardrailPipeline()
	scanner := pipe.Scanner
	if scanner == nil {
		scanner = &guardrail.Scanner{}
	}
	st := &streamGuardState{hold: guardrail.NewRuneSafeHoldbackScanner(scanner, 512)}
	if tok := guardrailTokenizerFromCtx(ctx); tok != nil {
		st.rehy = guardrail.NewRehydrator(tok)
	}
	return st
}

func (g *streamGuardState) transform(frame []byte) ([]byte, error) {
	flushed, berr := g.hold.Write(frame)
	if berr != nil {
		return nil, berr
	}
	if g.rehy != nil {
		return []byte(g.rehy.Feed(flushed)), nil
	}
	return flushed, nil
}

func (g *streamGuardState) flush() ([]byte, error) {
	tail, berr := g.hold.Flush()
	if berr != nil {
		return nil, berr
	}
	if g.rehy != nil {
		out := g.rehy.Feed(tail)
		out += g.rehy.Flush()
		return []byte(out), nil
	}
	return tail, nil
}

// enforceGuardrailAllStrings is the aux-surface egress gate (QA F3).
func (s *Server) enforceGuardrailAllStrings(w http.ResponseWriter, r *http.Request, reqID string, key *snapshot.VirtualKeyView, rawBody []byte) bool {
	block := s.checkGuardrailAllStrings(r.Context(), rawBody, key)
	if block == nil {
		return true
	}
	s.recordGuardrailDenial(r.Context(), key, reqID, block)
	writeCanonicalError(w, reqID, block.Status, block.Code, "invalid_request_error", "Request blocked by pre-egress guardrail policy.", false)
	return false
}

func (s *Server) recordGuardrailDenial(ctx context.Context, key *snapshot.VirtualKeyView, reqID string, block *guardrail.BlockError) {
	if s == nil || s.audit == nil || key == nil {
		return
	}
	cats := make([]string, 0, len(block.Findings))
	for _, f := range block.Findings {
		cats = append(cats, fmt.Sprintf("%s:%s", f.Category, f.DigestSHA256))
	}
	orgID := key.OrgID
	_ = s.audit.Append(ctx, storageport.AuditEvent{
		ID: idgen.MustNew(idgen.PrefixAudit), CreatedAtMs: s.nowMs(), OrgID: &orgID,
		ActorKind: "virtual_key", ActorID: key.ID, EntryPoint: storageport.AuditEntryPointDataPlaneGuard,
		EventType: guardrail.DLPCode, TargetType: "guardrail_block", TargetID: block.Code,
		RequestID:    &reqID,
		MetadataJSON: fmt.Sprintf(`{"code":%q,"findings":%q}`, block.Code, strings.Join(cats, ",")),
	})
}
