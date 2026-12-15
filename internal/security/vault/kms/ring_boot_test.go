// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package kms

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

const (
	ringActiveHex   = "101112131415161718191a1b1c1d1e1f202122232425262728292a2b2c2d2e2f"
	ringPreviousHex = "f0e1d2c3b4a5968778695a4b3c2d1e0ff0e1d2c3b4a5968778695a4b3c2d1e0f"
)

func TestNewMasterKEKRing_StaticMaterialRing(t *testing.T) {
	ctx := context.Background()
	ring, err := NewMasterKEKRing("kek_v2", envLookup(map[string]string{
		"TANPOPO_MASTER_KEY":          ringActiveHex,
		"TANPOPO_MASTER_KEY_PREVIOUS": "kek_v1=" + ringPreviousHex,
	}))
	if err != nil {
		t.Fatalf("NewMasterKEKRing: %v", err)
	}
	t.Cleanup(ring.Close)
	if active, err := ring.ActiveKeyID(ctx); err != nil || active != "kek_v2" {
		t.Fatalf("ActiveKeyID = %q, %v", active, err)
	}
	ids := ring.LoadedKeyIDs()
	if len(ids) != 2 || ids[0] != "kek_v1" || ids[1] != "kek_v2" {
		t.Fatalf("LoadedKeyIDs = %v", ids)
	}
	infos := ring.LoadedInfos()
	if len(infos) != 2 || infos[0].ProviderKind != "LOCAL_ENV" || infos[1].ProviderKind != "LOCAL_ENV" {
		t.Fatalf("infos = %+v", infos)
	}
	// Previous-ring key still unwraps (decryption-only after rotation).
	dek := make([]byte, vault.KeySizeBytes)
	for i := range dek {
		dek[i] = byte(i + 3)
	}
	nonce, ct, err := ring.WrapDEK(ctx, "kek_v1", "org_boot", 1, dek)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ring.UnwrapDEK(ctx, "kek_v1", "org_boot", 1, nonce, ct)
	if err != nil || string(out) != string(dek) {
		t.Fatalf("previous-key unwrap err=%v", err)
	}
	clear(out)
}

func TestNewMasterKEKRing_FailClosedMatrix(t *testing.T) {
	// Duplicate active id in previous ring.
	if _, err := NewMasterKEKRing("kek_v2", envLookup(map[string]string{
		"TANPOPO_MASTER_KEY":          ringActiveHex,
		"TANPOPO_MASTER_KEY_PREVIOUS": "kek_v2=" + ringPreviousHex,
	})); err == nil {
		t.Fatal("previous entry duplicating active id accepted")
	}
	// Legacy bare previous entry (no kek_id=) fails closed.
	if _, err := NewMasterKEKRing("kek_v2", envLookup(map[string]string{
		"TANPOPO_MASTER_KEY":          ringActiveHex,
		"TANPOPO_MASTER_KEY_PREVIOUS": ringPreviousHex,
	})); err == nil {
		t.Fatal("bare legacy previous entry accepted")
	}
	// PKCS#11 URI previous entry fails closed in the hermetic build.
	if _, err := NewMasterKEKRing("kek_v2", envLookup(map[string]string{
		"TANPOPO_MASTER_KEY":          ringActiveHex,
		"TANPOPO_MASTER_KEY_PREVIOUS": "kek_hsm=pkcs11://label=tanpopo-v0",
	})); !errors.Is(err, ErrPKCS11BackendUnavailable) {
		t.Fatalf("pkcs11 previous error = %v, want ErrPKCS11BackendUnavailable", err)
	}
	// Missing master key entirely.
	if _, err := NewMasterKEKRing("kek_v2", envLookup(map[string]string{})); err == nil {
		t.Fatal("missing master key accepted")
	}
}
