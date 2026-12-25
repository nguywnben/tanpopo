// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"crypto/ed25519"
	"testing"
)

// TP-IMP-0076: RingKEKProvider delegates domain Ed25519 signing to the
// active static provider (backs audit partition seals in serve wiring).
func TestTP0076RingSignDomainEd25519Delegation(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	static, err := NewStaticKEKProvider("kek_v1", raw)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := NewRingKEKProvider("kek_v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}, static); err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	keyID, sig, err := ring.SignDomainEd25519("audit-partition-seal", []byte("payload"))
	if err != nil {
		t.Fatalf("SignDomainEd25519: %v", err)
	}
	if len(sig) != ed25519.SignatureSize {
		t.Fatalf("sig len=%d want %d", len(sig), ed25519.SignatureSize)
	}
	if keyID == "" {
		t.Fatal("empty signing key ID")
	}
	// Empty ring (no active provider) fails closed.
	empty, err := NewRingKEKProvider("kek_v9")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	if _, _, err := empty.SignDomainEd25519("audit-partition-seal", []byte("x")); err == nil {
		t.Fatal("expected fail-closed error with no active signing provider")
	}
}
