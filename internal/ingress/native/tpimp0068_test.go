// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package native

import (
	"strings"
	"testing"
)

// TP-IMP-0068: native prefix extraction covers OpenAI-style messages,
// Anthropic system fields, and Gemini contents.
func TestTPIMP0068ExtractNativeAffinityPrefixTexts(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"system": "Anthropic system prompt",
		"messages": [
			{"role":"user","content":[{"type":"text","text":"first turn"}]},
			{"role":"assistant","content":"reply"}
		]
	}`)
	got := extractNativeAffinityPrefixTexts(raw)
	joined := strings.Join(got, "\n")
	for _, want := range []string{"Anthropic system prompt", "first turn", "reply"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("native prefix missing %q: %v", want, got)
		}
	}

	gemini := []byte(`{"contents":[{"role":"user","parts":[{"text":"gemini hello"}]}]}`)
	gotG := extractNativeAffinityPrefixTexts(gemini)
	if len(gotG) != 1 || gotG[0] != "gemini hello" {
		t.Fatalf("gemini prefix = %v", gotG)
	}

	if got := extractNativeAffinityPrefixTexts([]byte(`{broken`)); got != nil {
		t.Fatalf("malformed = %v, want nil", got)
	}
}
