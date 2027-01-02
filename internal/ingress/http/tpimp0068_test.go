// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"strings"
	"testing"
)

// TP-IMP-0068: admission prefix extraction feeds SipHash affinity with
// system + tool signatures + leading turns, fail-soft on malformed bodies.
func TestTPIMP0068ExtractAffinityPrefixTexts(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"messages": [
			{"role":"system","content":"You are helpful."},
			{"role":"user","content":[{"type":"text","text":"hello"}]},
			{"role":"assistant","content":"hi there"},
			{"role":"tool","content":"SECRET-TOOL-RESULT"},
			{"role":"user","content":"second turn"}
		],
		"tools": [{"type":"function","function":{"name":"web_search","description":"Search the web"}}]
	}`)
	got := extractAffinityPrefixTexts(raw)
	joined := strings.Join(got, "\n")
	for _, want := range []string{"You are helpful.", "tool:web_search:Search the web", "hello", "hi there", "second turn"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("prefix texts missing %q: %v", want, got)
		}
	}
	if strings.Contains(joined, "SECRET-TOOL-RESULT") {
		t.Fatalf("tool-result turns must not enter the affinity prefix: %v", got)
	}
	// System must precede leading turns (prefix stability).
	if idxSys := strings.Index(joined, "You are helpful."); idxSys != 0 {
		t.Fatalf("system text must lead the prefix, got order %v", got)
	}

	if got := extractAffinityPrefixTexts([]byte(`{not json`)); got != nil {
		t.Fatalf("malformed body = %v, want nil (fail-soft)", got)
	}
	if got := extractAffinityPrefixTexts(nil); got != nil {
		t.Fatalf("empty body = %v, want nil", got)
	}
	if got := extractAffinityPrefixTexts([]byte(`{"messages":[{"role":"tool","content":"x"}]}`)); got != nil {
		t.Fatalf("tool-only body = %v, want nil", got)
	}
}

func TestTPIMP0068ExtractResponsesPrefixTexts(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"instructions": "Responses system instructions",
		"input": [
			{"role":"user","content":[{"type":"input_text","text":"responses hello"}]},
			{"role":"assistant","content":"responses reply"}
		]
	}`)
	got := extractAffinityPrefixTexts(raw)
	joined := strings.Join(got, "\n")
	for _, want := range []string{"Responses system instructions", "responses hello", "responses reply"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("responses prefix missing %q: %v", want, got)
		}
	}
	rawStr := []byte(`{"instructions":"sys","input":"plain string input"}`)
	gotStr := extractAffinityPrefixTexts(rawStr)
	joinedStr := strings.Join(gotStr, "\n")
	if !strings.Contains(joinedStr, "plain string input") {
		t.Fatalf("string input prefix missing: %v", gotStr)
	}
}
