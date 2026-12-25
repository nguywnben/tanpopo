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
// object: messages[]/input[] items (string content, content parts,
// tool output fields), plus top-level system/instructions strings.
func guardrailSegments(obj map[string]any) []guardrailSegment {
	var segs []guardrailSegment
	for _, key := range []string{"system", "instructions"} {
		if v, ok := obj[key].(string); ok && v != "" {
			segs = append(segs, guardrailSegment{role: "system", text: v})
		}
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

func guardrailSegmentsFromContent(role string, item map[string]any) []guardrailSegment {
	var segs []guardrailSegment
	add := func(v any) {
		if s, ok := v.(string); ok && s != "" {
			segs = append(segs, guardrailSegment{role: role, text: s})
		}
	}
	add(item["content"])
	add(item["output"])
	if parts, ok := item["content"].([]any); ok {
		for _, p := range parts {
			if m, ok := p.(map[string]any); ok {
				add(m["text"])
			}
		}
	}
	if calls, ok := item["tool_calls"].([]any); ok {
		for _, c := range calls {
			if m, ok := c.(map[string]any); ok {
				if fn, ok := m["function"].(map[string]any); ok {
					add(fn["arguments"])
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

// checkGuardrailPreEgress runs the full stage-1 pipeline over rawBody.
// It returns nil when egress may proceed. Findings carry digests
// only; matched plaintext never leaves this function.
func (s *Server) checkGuardrailPreEgress(rawBody []byte, key *snapshot.VirtualKeyView) *guardrail.BlockError {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil || obj == nil {
		// Uninspectable payloads fail closed at strict-parse time in
		// the handlers before this point; reaching here with invalid
		// JSON means scan the raw bytes as one segment.
		obj = map[string]any{}
	}
	if denied := deniedAnthropicMCPServerURL(obj, key); denied != "" {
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
			// TOOL_OUTPUT_ONLY shield; system/user text is never
			// injection-scanned (AC-057-03 role separation).
			findings = append(findings, guardrail.ScanToolOutput(seg.text, scanner)...)
			continue
		}
		findings = append(findings, scanner.Scan(seg.text)...)
	}
	if len(findings) == 0 {
		return nil
	}
	return guardrail.BlockForFindings(findings)
}

// enforceGuardrailPreEgress writes the canonical block response and
// a redacted audit event (digests/categories only) when blocked.
// Returns true when egress may proceed.
func (s *Server) enforceGuardrailPreEgress(w http.ResponseWriter, r *http.Request, reqID string, key *snapshot.VirtualKeyView, rawBody []byte) bool {
	block := s.checkGuardrailPreEgress(rawBody, key)
	if block == nil {
		return true
	}
	s.recordGuardrailDenial(r.Context(), key, reqID, block)
	// dlp_pre_egress_blocked (422, unit-owned catalog code) remains
	// the audit event identity; the wire code is the category code
	// asserted by AC-054-01/055-01/057-03.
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
