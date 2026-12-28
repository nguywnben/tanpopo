// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm

import "testing"

// The abstime "now" must come from the same anchored 1ms-stepped
// timeline clock_time_get reports — without consuming a step and
// without reading the wall clock (CR R3).
func TestWasiAnchoredNowConsistentTimeline(t *testing.T) {
	s := newWasiStubState()
	a := s.anchoredNowNs()
	b := s.anchoredNowNs()
	if a != b {
		t.Fatalf("anchoredNowNs must not consume a step: %d != %d", a, b)
	}
	if got := s.nowMonotonicNs(); got != a+1_000_000 {
		t.Fatalf("nowMonotonicNs after anchoredNowNs = %d, want %d (one 1ms step)", got, a+1_000_000)
	}
	if got := s.anchoredNowNs(); got != a+1_000_000 {
		t.Fatalf("anchoredNowNs must track the stepped timeline: got %d want %d", got, a+1_000_000)
	}
}
