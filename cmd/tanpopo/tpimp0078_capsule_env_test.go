// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// TP-IMP-0078 CR R1: serve capsule env gate evidence — disabled by
// default, partial/invalid env fails closed, valid env wires a hook.
func TestTP0078CapsuleHookFromEnv(t *testing.T) {
	clearCapsuleEnv := func(t *testing.T) {
		t.Helper()
		t.Setenv("TANPOPO_CAPSULE_RECIPIENT_KEY_ID", "")
		t.Setenv("TANPOPO_CAPSULE_RECIPIENT_KEM_SUITE", "")
		t.Setenv("TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64", "")
	}
	clearCapsuleEnv(t)
	hook, err := capsuleHookFromEnv(nil)
	if err != nil || hook != nil {
		t.Fatalf("unset env must disable hook: hook=%v err=%v", hook != nil, err)
	}
	// Partial env fails closed.
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_KEY_ID", "triage_v1")
	if _, err := capsuleHookFromEnv(nil); err == nil {
		t.Fatal("partial capsule env must fail closed")
	}
	// Invalid suite/pubkey fails closed.
	clearCapsuleEnv(t)
	pubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_KEY_ID", "triage_v1")
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_KEM_SUITE", "DHKEM_X25519_HKDF_SHA256")
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64", pubB64)
	if _, err := capsuleHookFromEnv(nil); err == nil {
		t.Fatal("invalid suite must fail closed")
	}
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_KEM_SUITE", vault.HKPESuiteDHKEMP256)
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64", "not-base64!!")
	if _, err := capsuleHookFromEnv(nil); err == nil {
		t.Fatal("invalid pubkey must fail closed")
	}
	// Valid env wires a hook (construction only; DB-backed capture is
	// exercised in the otel/privacy suites).
	t.Setenv("TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64", pubB64)
	hook, err = capsuleHookFromEnv(nil)
	if err != nil || hook == nil {
		t.Fatalf("valid env must wire hook: hook=%v err=%v", hook != nil, err)
	}
}
