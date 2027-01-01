// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package native

import (
	"math"
	"testing"
)

// DEV-0085-D item 3: the native budget reader consumes the integer-millis
// channel with saturation. Deprecated guest float seconds never re-enter
// finops through this reader.
func TestDEV0085DNativeAudioMillisToInt64(t *testing.T) {
	if got := audioMillisToInt64(0); got != 0 {
		t.Fatalf("0 millis must stay 0, got %d", got)
	}
	if got := audioMillisToInt64(42); got != 42 {
		t.Fatalf("42 millis must stay 42, got %d", got)
	}
	if got := audioMillisToInt64(math.MaxUint64); got != math.MaxInt64 {
		t.Fatalf("uint64 millis must saturate to MaxInt64, got %d", got)
	}
}
