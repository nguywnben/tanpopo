// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm

import (
	"bytes"
	"errors"
	"testing"
)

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

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("entropy unavailable") }

// SA M2: broken entropy must fail closed — never a predictable
// time-derived ChaCha8 seed. Seeding retries lazily per call.
func TestWasiRandomSeedFailsClosed(t *testing.T) {
	s := &wasiStubState{}
	if s.ensureSeeded(errReader{}) {
		t.Fatal("failing entropy must not seed")
	}
	if s.rng != nil {
		t.Fatal("rng must stay nil on seed failure (fail-closed, no substitute seed)")
	}
	if !s.ensureSeeded(bytes.NewReader(make([]byte, 32))) {
		t.Fatal("good entropy must seed")
	}
	if s.rng == nil {
		t.Fatal("rng must be seeded after successful read")
	}
	if !s.ensureSeeded(errReader{}) {
		t.Fatal("already-seeded state must stay seeded")
	}
}
