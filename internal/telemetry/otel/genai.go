// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 (FEAT-050, PG-008): OpenTelemetry GenAI semantic-convention
// attributes (gen_ai.*) derived at export time from the already-scrubbed
// metadata-only span attributes. Derivation happens after privacy scrubbing
// in RingBufferSpanProcessor.scrubSpan, so exported gen_ai.* values can
// never carry payload bytes: only bounded, sanitized model/provider
// identifiers and the operation name are mapped.
package otel

import (
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// GenAI attribute keys (semantic-conventions-genai, NO_CONTENT profile).
const (
	GenAIAttrOperationName = "gen_ai.operation.name"
	GenAIAttrRequestModel  = "gen_ai.request.model"
	GenAIAttrProviderName  = "gen_ai.provider.name"
	GenAIAttrErrorType     = "error.type"
)

// genAIAttributes derives gen_ai.* attributes from scrubbed span attributes.
// Existing gen_ai.* keys always win (no duplicates). Values are bounded;
// unknown operations fall back to the sanitized span name.
func genAIAttributes(spanName string, status codes.Code, attrs []attribute.KeyValue) []attribute.KeyValue {
	present := make(map[string]bool, len(attrs))
	byKey := make(map[string]string, len(attrs))
	for _, kv := range attrs {
		present[string(kv.Key)] = true
		if kv.Value.Type() == attribute.STRING {
			byKey[string(kv.Key)] = kv.Value.AsString()
		}
	}
	var out []attribute.KeyValue
	add := func(key, val string) {
		val = strings.TrimSpace(val)
		// Bound every derived value here (not just via the upstream
		// scrubber): model/provider identifiers never exceed 128 bytes.
		if len(val) > 128 {
			val = val[:128]
		}
		if val == "" || present[key] {
			return
		}
		present[key] = true
		out = append(out, attribute.String(key, val))
	}
	add(GenAIAttrOperationName, genAIOperationName(spanName))
	model := firstAttr(byKey, "logical_model", "request.model", "model", "gen_ai.request.model")
	add(GenAIAttrRequestModel, model)
	provider := firstAttr(byKey, "adapter_id", "provider.name", "provider", "gen_ai.provider.name")
	add(GenAIAttrProviderName, provider)
	if status == codes.Error {
		add(GenAIAttrErrorType, firstAttr(byKey, "canonical_error_code", "error_code"))
	}
	return out
}

func genAIOperationName(spanName string) string {
	name := strings.TrimSpace(spanName)
	lower := strings.ToLower(name)
	switch {
	case lower == "ingress" || strings.Contains(lower, "chat"):
		return "chat"
	case strings.Contains(lower, "embedding"):
		return "embeddings"
	case strings.Contains(lower, "rerank"):
		return "rerank"
	case strings.Contains(lower, "image") || strings.Contains(lower, "vision"):
		return "image"
	}
	// Bounded sanitized fallback: letters/digits/underscore kept, max 64.
	var b strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return "chat"
	}
	return b.String()
}

func firstAttr(byKey map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(byKey[k]); v != "" {
			return v
		}
	}
	return ""
}
