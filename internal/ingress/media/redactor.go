// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media

import (
	"context"
	"sort"

	"github.com/nguywnben/tanpopo/internal/guardrail"
)

// SpanRedactor masks every deterministic detector span (secrets,
// PII, glass-worm) in upstream-produced text with [REDACTED].
// Unlike the guardrail Tokenizer (which deliberately leaves secret
// spans untouched for caller-side blocking), post-STT/post-OCR
// output must never re-emit a matched secret toward the caller, so
// all finding categories redact here. Overlapping spans merge.
type SpanRedactor struct {
	Scanner *guardrail.Scanner
}

// RedactText implements TextRedactor.
func (r SpanRedactor) RedactText(_ context.Context, text string) (string, int, error) {
	if text == "" {
		return text, 0, nil
	}
	s := r.Scanner
	if s == nil {
		s = &guardrail.Scanner{}
	}
	findings := s.Scan(text)
	if len(findings) == 0 {
		return text, 0, nil
	}
	type span struct{ start, end int }
	spans := make([]span, 0, len(findings))
	for _, f := range findings {
		if f.ByteStart < 0 || f.ByteEnd > len(text) || f.ByteEnd <= f.ByteStart {
			continue
		}
		spans = append(spans, span{f.ByteStart, f.ByteEnd})
	}
	if len(spans) == 0 {
		return text, 0, nil
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end < spans[j].end
	})
	// Merge overlaps, then replace back-to-front so offsets stay valid.
	merged := spans[:1]
	for _, sp := range spans[1:] {
		last := &merged[len(merged)-1]
		if sp.start <= last.end {
			if sp.end > last.end {
				last.end = sp.end
			}
			continue
		}
		merged = append(merged, sp)
	}
	out := text
	for i := len(merged) - 1; i >= 0; i-- {
		sp := merged[i]
		out = out[:sp.start] + "[REDACTED]" + out[sp.end:]
	}
	return out, len(merged), nil
}
