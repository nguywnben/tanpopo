// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
)

// TP-IMP-0065 / FEAT-005: multi-turn reasoning signature continuity.
//
// OpenAI SDK clients drop unknown assistant fields (Gemini thoughtSignature,
// Anthropic thinking signature) on Turn 2+. The host therefore captures
// opaque signature blobs bound to tool_call_id from upstream responses,
// holds them briefly in a tenant-scoped in-memory bridge, and rehydrates
// them into the next request before egress. Cross-vendor requests carrying
// vendor-bound signatures fail closed (409) unless the target deployment
// speaks the originating vendor, because foreign signature bytes must never
// be transmitted to another vendor (BR-005-02).
//
// Accepted deviations (recorded for Security Auditor re-review): bridge
// entries live only in RAM (never persisted) and are zeroized on
// evict/replace/expire — Project-DEK sealing is not applied because the
// ingress Server has no DEK resolver (conversation/DEK wiring is owned by
// TP-IMP-0067); bridge TTL is a hard 600s bound (see signatureBridgeTTL).

const (
	// maxReasoningSignatureBytes bounds one opaque signature blob (FEAT-005).
	maxReasoningSignatureBytes = 65_536
	// signatureBridgeTTL bounds bridge retention when no route-policy TTL is
	// plumbed into the ingress snapshot (matches the AC-005-01 600s example).
	// Accepted deviation (TP-IMP-0065): tool_signature_bridge_ttl_s is not
	// present on ingress snapshot views, so the bridge is data-driven opt-in
	// (only populated when upstream responses carry signatures) with this
	// hard bound instead of a per-route TTL gate.
	signatureBridgeTTL = 600 * time.Second
	// signatureBridgeMaxEntries bounds bridge memory.
	signatureBridgeMaxEntries = 10_000
)

type reasoningSignatureError struct {
	Code    string
	Message string
}

func (e *reasoningSignatureError) Error() string { return e.Code + ": " + e.Message }

// validReasoningEffort reports whether s is in the FEAT-001 enum
// {none, minimal, low, medium, high, xhigh, max} (empty is handled by callers).
func validReasoningEffort(s string) bool {
	switch s {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// scanReasoningSignatureVendors walks decoded chat messages and returns the
// set of vendors whose opaque signatures are present, validating each blob
// against the 64 KiB ReasoningStateEnvelope bound.
func scanReasoningSignatureVendors(messages []any) (map[string]bool, *reasoningSignatureError) {
	vendors := make(map[string]bool)
	var walkErr *reasoningSignatureError
	var walk func(v any)
	walk = func(v any) {
		if walkErr != nil {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			if ts, ok := node["thoughtSignature"]; ok {
				blob, ok := ts.(string)
				if !ok || blob == "" {
					walkErr = &reasoningSignatureError{Code: "reasoning_signature_invalid", Message: "thoughtSignature must be a non-empty string."}
					return
				}
				if len(blob) > maxReasoningSignatureBytes {
					walkErr = &reasoningSignatureError{Code: "reasoning_signature_oversize", Message: "thoughtSignature exceeds the 65536 byte bound."}
					return
				}
				vendors["gemini"] = true
			}
			if sig, ok := node["signature"]; ok && sig != nil {
				blob, ok := sig.(string)
				if !ok || blob == "" {
					walkErr = &reasoningSignatureError{Code: "reasoning_signature_invalid", Message: "reasoning signature must be a non-empty string."}
					return
				}
				if len(blob) > maxReasoningSignatureBytes {
					walkErr = &reasoningSignatureError{Code: "reasoning_signature_oversize", Message: "Reasoning signature exceeds the 65536 byte bound."}
					return
				}
				vendors["anthropic"] = true
			}
			if ec, ok := node["encrypted_content"]; ok && ec != nil {
				blob, ok := ec.(string)
				if !ok || blob == "" {
					walkErr = &reasoningSignatureError{Code: "reasoning_signature_invalid", Message: "encrypted_content must be a non-empty string."}
					return
				}
				if len(blob) > maxReasoningSignatureBytes {
					walkErr = &reasoningSignatureError{Code: "reasoning_signature_oversize", Message: "encrypted_content exceeds the 65536 byte bound."}
					return
				}
				vendors["openai"] = true
			}
			for _, child := range node {
				walk(child)
				if walkErr != nil {
					return
				}
			}
		case []any:
			for _, child := range node {
				walk(child)
				if walkErr != nil {
					return
				}
			}
		}
	}
	for _, m := range messages {
		walk(m)
	}
	return vendors, walkErr
}

// validateReasoningSignatureEnvelope enforces the per-blob bound and type
// checks for every reasoning signature carried in the request messages.
func validateReasoningSignatureEnvelope(messages []any) *reasoningSignatureError {
	_, sigErr := scanReasoningSignatureVendors(messages)
	return sigErr
}

// targetSignatureVendor maps a target to the signature vendor family it can
// natively consume, preferring the deployment NativeDialect, then the adapter
// slug, and for Bedrock the upstream model family (Bedrock hosts many vendors,
// so a blanket Bedrock→Anthropic mapping would be unsafe). Unknown targets
// return "" and callers must fail closed when signatures are present (M-1).
func targetSignatureVendor(target *snapshot.ResolvedTarget) string {
	if target == nil {
		return ""
	}
	dialect := ""
	upstreamModel := ""
	if target.Deployment != nil {
		dialect = strings.ToLower(strings.TrimSpace(target.Deployment.NativeDialect))
		upstreamModel = strings.ToLower(strings.TrimSpace(target.Deployment.UpstreamModelName))
	}
	slug := ""
	if target.Adapter != nil {
		slug = strings.ToLower(strings.TrimSpace(target.Adapter.AdapterSlug))
	}
	for _, hint := range []string{dialect, slug} {
		switch {
		case strings.Contains(hint, "anthropic"):
			return "anthropic"
		case strings.Contains(hint, "gemini"), strings.Contains(hint, "google-vertex"), strings.Contains(hint, "vertex-ai"):
			return "gemini"
		case strings.Contains(hint, "azure-openai"), hint == "openai", strings.HasPrefix(hint, "openai-"), strings.HasPrefix(hint, "openai_"):
			return "openai"
		}
	}
	if strings.Contains(slug, "bedrock") || strings.Contains(dialect, "bedrock") {
		switch {
		case strings.Contains(upstreamModel, "claude"), strings.Contains(upstreamModel, "anthropic"):
			return "anthropic"
		case strings.Contains(upstreamModel, "titan"), strings.Contains(upstreamModel, "nova"), strings.Contains(upstreamModel, "llama"):
			return ""
		}
		return ""
	}
	return ""
}

// modelFamilyOf derives a coarse model-family token from the upstream model
// name (region prefixes stripped) for bridge (dialect, model_family) binding.
func modelFamilyOf(target *snapshot.ResolvedTarget) string {
	if target == nil || target.Deployment == nil {
		return ""
	}
	name := strings.ToLower(strings.TrimSpace(target.Deployment.UpstreamModelName))
	for _, prefix := range []string{"us.", "eu.", "global.", "anthropic.", "amazon."} {
		name = strings.TrimPrefix(name, prefix)
	}
	if idx := strings.IndexAny(name, ".-_"); idx > 0 {
		name = name[:idx]
	}
	return name
}

// signatureVendorCompatible reports whether a target of the given vendor may
// receive signatures bound to sigVendor. Unclassified vendors ("" on either
// side) are incompatible: signature presence with an unproven target vendor
// fails closed.
func signatureVendorCompatible(sigVendor, targetVendor string) bool {
	if sigVendor == "" || targetVendor == "" {
		return false
	}
	return sigVendor == targetVendor
}

// bridgeEntryCompatible enforces the (provider_dialect/vendor, model_family)
// binding for bridged signatures at rehydration time.
func bridgeEntryCompatible(entryVendor, entryFamily string, target *snapshot.ResolvedTarget) bool {
	targetVendor := targetSignatureVendor(target)
	if !signatureVendorCompatible(entryVendor, targetVendor) {
		return false
	}
	targetFamily := modelFamilyOf(target)
	if entryFamily != "" && targetFamily != "" && entryFamily != targetFamily {
		return false
	}
	return true
}

// --- tenant-scoped signature bridge ---

type signatureBridgeKey struct {
	orgID      string
	projectID  string
	envID      string
	toolCallID string
}

type signatureBridgeEntry struct {
	vendor      string
	modelFamily string
	fields      map[string][]byte
	expiresAt   time.Time
	seq         uint64
}

type signatureBridge struct {
	mu      sync.Mutex
	entries map[signatureBridgeKey]*signatureBridgeEntry
	nextSeq uint64
	now     func() time.Time
}

func newSignatureBridge() *signatureBridge {
	return &signatureBridge{
		entries: make(map[signatureBridgeKey]*signatureBridgeEntry),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (b *signatureBridge) store(orgID, projectID, envID, toolCallID, vendor, modelFamily string, fields map[string]string) {
	if b == nil || orgID == "" || projectID == "" || toolCallID == "" || len(fields) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.evictLocked(now)
	key := signatureBridgeKey{orgID: orgID, projectID: projectID, envID: envID, toolCallID: toolCallID}
	if old, ok := b.entries[key]; ok {
		for _, v := range old.fields {
			clear(v)
		}
	}
	copied := make(map[string][]byte, len(fields))
	for name, value := range fields {
		if len(value) == 0 || len(value) > maxReasoningSignatureBytes {
			continue
		}
		copied[name] = []byte(value)
	}
	if len(copied) == 0 {
		return
	}
	b.nextSeq++
	b.entries[key] = &signatureBridgeEntry{
		vendor:      vendor,
		modelFamily: modelFamily,
		fields:      copied,
		expiresAt:   now.Add(signatureBridgeTTL),
		seq:         b.nextSeq,
	}
	for len(b.entries) > signatureBridgeMaxEntries {
		var oldestKey signatureBridgeKey
		var oldestSeq uint64
		found := false
		for k, e := range b.entries {
			if !found || e.seq < oldestSeq {
				oldestKey, oldestSeq, found = k, e.seq, true
			}
		}
		if !found {
			break
		}
		b.deleteLocked(oldestKey)
	}
}

// lookup returns bridged fields plus the originating (vendor, model_family)
// binding. Returned strings are short-lived caller-owned copies; the bridge
// owned []byte copies are zeroized on evict/replace/expire (see deleteLocked).
func (b *signatureBridge) lookup(orgID, projectID, envID, toolCallID string) (map[string]string, string, string, bool) {
	if b == nil {
		return nil, "", "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.evictLocked(b.now())
	key := signatureBridgeKey{orgID: orgID, projectID: projectID, envID: envID, toolCallID: toolCallID}
	entry, ok := b.entries[key]
	if !ok {
		return nil, "", "", false
	}
	out := make(map[string]string, len(entry.fields))
	for name, value := range entry.fields {
		out[name] = string(value)
	}
	return out, entry.vendor, entry.modelFamily, true
}

func (b *signatureBridge) deleteLocked(key signatureBridgeKey) {
	if entry, ok := b.entries[key]; ok {
		for _, v := range entry.fields {
			clear(v)
		}
		delete(b.entries, key)
	}
}

func (b *signatureBridge) evictLocked(now time.Time) {
	for key, entry := range b.entries {
		if !now.Before(entry.expiresAt) {
			b.deleteLocked(key)
		}
	}
}

func (s *Server) bridge() *signatureBridge {
	if s == nil {
		return nil
	}
	s.bridgeOnce.Do(func() {
		s.signatureBridge = newSignatureBridge()
	})
	return s.signatureBridge
}

// captureReasoningSignaturesFromJSON scans a normalized chat completion body
// (sync) or a single SSE frame payload (stream) for tool-call signature fields
// and stores them in the bridge under the caller's tenant scope.
func (s *Server) captureReasoningSignaturesFromJSON(key *snapshot.VirtualKeyView, target *snapshot.ResolvedTarget, payload []byte) {
	if s == nil || key == nil || len(payload) == 0 {
		return
	}
	if !bytes.Contains(payload, []byte("thoughtSignature")) && !bytes.Contains(payload, []byte("signature")) && !bytes.Contains(payload, []byte("encrypted_content")) {
		return
	}
	vendor := targetSignatureVendor(target)
	modelFamily := modelFamilyOf(target)
	for _, dataPayload := range sseDataPayloads(payload) {
		dec := json.NewDecoder(bytes.NewReader(dataPayload))
		dec.UseNumber()
		var root any
		if err := dec.Decode(&root); err != nil {
			continue
		}
		s.walkCapturedSignatures(key, vendor, modelFamily, root)
	}
}

// sseDataPayloads extracts JSON data payloads from an SSE frame
// (`event:`/`data:` lines) or returns the payload itself when it is a bare
// JSON document (sync capture path). `[DONE]` sentinels are skipped.
func sseDataPayloads(payload []byte) [][]byte {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '{' {
		return [][]byte{trimmed}
	}
	var out [][]byte
	for _, line := range bytes.Split(payload, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(line[len("data:"):])
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		out = append(out, data)
	}
	return out
}

func (s *Server) walkCapturedSignatures(key *snapshot.VirtualKeyView, vendor, modelFamily string, root any) {
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			fields := make(map[string]string)
			for _, name := range []string{"thoughtSignature", "signature", "encrypted_content"} {
				if raw, ok := node[name]; ok {
					if str, ok := raw.(string); ok && str != "" && len(str) <= maxReasoningSignatureBytes {
						fields[name] = str
					}
				}
			}
			if len(fields) > 0 {
				if id := toolCallIDOf(node); id != "" {
					s.bridge().store(key.OrgID, key.ProjectID, key.EnvID, id, vendor, modelFamily, fields)
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(root)
}

func toolCallIDOf(node map[string]any) string {
	for _, name := range []string{"id", "call_id", "tool_call_id"} {
		if raw, ok := node[name]; ok {
			if str, ok := raw.(string); ok && str != "" {
				return str
			}
		}
	}
	return ""
}

// rehydrateReasoningSignatures injects bridged signature fields into assistant
// tool_calls entries whose tool_call_id matches an entry stored under the same
// (org_id, project_id, env_id). Before any injection it enforces the bridged
// (vendor, model_family) binding against the hop target (H-1): an incompatible
// or unclassified binding returns a non-empty conflict vendor and the caller
// must fail the hop closed (409) without transmitting the bridged fields.
// Returns the (possibly rewritten) body; callers own the returned slice and
// must clear it when it differs from the input.
func (s *Server) rehydrateReasoningSignatures(key *snapshot.VirtualKeyView, target *snapshot.ResolvedTarget, rawBody []byte) ([]byte, bool, string) {
	if s == nil || key == nil || s.bridge() == nil {
		return rawBody, false, ""
	}
	if !bytes.Contains(rawBody, []byte("tool_calls")) {
		return rawBody, false, ""
	}
	root, err := decodeJSONObjectLossless(rawBody)
	if err != nil {
		return rawBody, false, ""
	}
	messages, _ := root["messages"].([]any)
	changed := false
	for _, rawMsg := range messages {
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		toolCalls, _ := msg["tool_calls"].([]any)
		for _, rawTC := range toolCalls {
			tc, ok := rawTC.(map[string]any)
			if !ok {
				continue
			}
			id := toolCallIDOf(tc)
			if id == "" {
				continue
			}
			fields, entryVendor, entryFamily, found := s.bridge().lookup(key.OrgID, key.ProjectID, key.EnvID, id)
			if !found {
				continue
			}
			if !bridgeEntryCompatible(entryVendor, entryFamily, target) {
				conflict := entryVendor
				if conflict == "" {
					conflict = "unclassified"
				}
				return rawBody, false, conflict
			}
			for name, value := range fields {
				if _, present := tc[name]; !present {
					tc[name] = value
					changed = true
				}
			}
		}
	}
	if !changed {
		return rawBody, false, ""
	}
	out, err := json.Marshal(root)
	if err != nil {
		return rawBody, false, ""
	}
	return out, true, ""
}

// decodeJSONObjectLossless decodes a JSON object preserving number lexemes.
func decodeJSONObjectLossless(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	return root, nil
}

// injectStreamOptionsIncludeUsage unconditionally sets
// stream_options.include_usage=true on a streaming chat request body so the
// upstream returns usage counters even when legacy SDKs omit stream_options
// (BR-001-02). Downstream elision of the usage chunk remains the caller's
// choice via CallerRequestedUsage.
func injectStreamOptionsIncludeUsage(body []byte) ([]byte, error) {
	root, err := decodeJSONObjectLossless(body)
	if err != nil {
		return nil, fmt.Errorf("decode streaming request: %w", err)
	}
	opts, _ := root["stream_options"].(map[string]any)
	if opts == nil {
		opts = make(map[string]any)
	}
	opts["include_usage"] = true
	root["stream_options"] = opts
	out, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("encode streaming request: %w", err)
	}
	return out, nil
}

// checkCrossVendorReasoningSignature fails the hop pre-egress when the request
// carries vendor-bound reasoning signatures incompatible with the target
// vendor (default stateless_rereason_on_failover=false, BR-005-02). The
// returned attempt is non-retryable so failover never transmits the foreign
// signature bytes to another vendor.
func (s *Server) checkCrossVendorReasoningSignature(
	w http.ResponseWriter,
	reqID string,
	reqEnvelope *chatCompletionIngressRequest,
	target *snapshot.ResolvedTarget,
) (failover.AttemptResult, bool) {
	if reqEnvelope == nil || len(reqEnvelope.Messages) == 0 {
		return failover.AttemptResult{}, true
	}
	vendors, sigErr := scanReasoningSignatureVendors(reqEnvelope.Messages)
	if sigErr != nil || len(vendors) == 0 {
		return failover.AttemptResult{}, true
	}
	targetVendor := targetSignatureVendor(target)
	if targetVendor == "" {
		// Fail closed (M-1): signatures are present but the target vendor cannot
		// be classified, so compatibility cannot be proven.
		return crossVendorSignatureAttempt(w, reqID), false
	}
	for sigVendor := range vendors {
		if !signatureVendorCompatible(sigVendor, targetVendor) {
			return crossVendorSignatureAttempt(w, reqID), false
		}
	}
	return failover.AttemptResult{}, true
}

// crossVendorSignatureAttempt builds the non-retryable 409 attempt shared by
// the client-signature guard and the bridge-rehydration guard.
func crossVendorSignatureAttempt(w http.ResponseWriter, reqID string) failover.AttemptResult {
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  false,
		Outcome:    breaker.OutcomeCallerError,
		HTTPStatus: 409,
		FlushFinal: func() {
			writeCanonicalError(w, reqID, 409, "cross_vendor_reasoning_signature_incompatible", "conflict_error", "Reasoning signatures bound to a different vendor cannot be sent to this deployment.", false)
		},
	}
}
