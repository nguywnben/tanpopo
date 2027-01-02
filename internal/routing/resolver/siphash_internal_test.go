// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver

import "testing"

// SipHash-2-4 reference vector: key bytes 0x00..0x0f, empty input.
func TestSipHash24ReferenceVector(t *testing.T) {
	t.Parallel()
	var key [16]byte
	for i := range key {
		key[i] = byte(i)
	}
	if got := sipHash24(key, nil); got != 0x726fdb47dd0e0e31 {
		t.Fatalf("sipHash24 empty vector = %#x, want 0x726fdb47dd0e0e31", got)
	}
	// One-byte input 0x00 vector (key 0x00..0x0f).
	if got := sipHash24(key, []byte{0x00}); got != 0x74f839c593dc67fd {
		t.Fatalf("sipHash24 [0x00] vector = %#x, want 0x74f839c593dc67fd", got)
	}
}
