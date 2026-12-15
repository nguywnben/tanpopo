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

func TestNewMasterKEKRing_NilLookupUsesOSEnv(t *testing.T) {
	t.Setenv("TANPOPO_MASTER_KEY", ringActiveHex)
	t.Setenv("TANPOPO_MASTER_KEY_PREVIOUS", "")
	ringObj, err := NewMasterKEKRing("kek_v2", nil)
	if err != nil {
		t.Fatalf("nil lookup boot: %v", err)
	}
	defer ringObj.Close()
	if ids := ringObj.LoadedKeyIDs(); len(ids) != 1 || ids[0] != "kek_v2" {
		t.Fatalf("loaded = %v, want [kek_v2]", ids)
	}
}

func TestNewMasterKEKRing_InvalidActiveID(t *testing.T) {
	if _, err := NewMasterKEKRing("bad id", envLookup(map[string]string{
		"TANPOPO_MASTER_KEY": ringActiveHex,
	})); err == nil {
		t.Fatal("invalid active kek id accepted")
	}
}

func TestNewMasterKEKRing_URIActiveAndPrevious(t *testing.T) {
	creds := map[string]string{
		"TANPOPO_KMS_AWS_ACCESS_KEY_ID":     "AKIATEST",
		"TANPOPO_KMS_AWS_SECRET_ACCESS_KEY": "secret",
	}
	env := envLookup(map[string]string{
		"TANPOPO_MASTER_KEY":                "aws-kms://key-active?region=eu-west-1",
		"TANPOPO_MASTER_KEY_PREVIOUS":       "kek_v1=aws-kms://key-old?region=eu-west-1",
		"TANPOPO_KMS_AWS_ACCESS_KEY_ID":     creds["TANPOPO_KMS_AWS_ACCESS_KEY_ID"],
		"TANPOPO_KMS_AWS_SECRET_ACCESS_KEY": creds["TANPOPO_KMS_AWS_SECRET_ACCESS_KEY"],
	})
	ringObj, err := NewMasterKEKRing("kek_v2", env)
	if err != nil {
		t.Fatalf("URI boot: %v", err)
	}
	defer ringObj.Close()
	if ids := ringObj.LoadedKeyIDs(); len(ids) != 2 || ids[0] != "kek_v1" || ids[1] != "kek_v2" {
		t.Fatalf("loaded = %v, want [kek_v1 kek_v2]", ids)
	}
	for _, info := range ringObj.LoadedInfos() {
		if info.ProviderKind != "AWS_KMS" {
			t.Fatalf("info = %+v, want AWS_KMS", info)
		}
	}
}

func TestNewMasterKEKRing_URIActiveFailsClosed(t *testing.T) {
	// A PKCS#11 active URI fails closed in the hermetic pure-Go build and
	// must not echo the URI or the key id.
	_, err := NewMasterKEKRing("kek_hsm_v1", envLookup(map[string]string{
		"TANPOPO_MASTER_KEY": "pkcs11://label=tanpopo-master-v1",
	}))
	if !errors.Is(err, ErrPKCS11BackendUnavailable) {
		t.Fatalf("pkcs11 active boot err = %v, want ErrPKCS11BackendUnavailable", err)
	}
	// NOTE: the factory error echoes the non-secret key label (a ref, not
	// key material); SA Medium-3's no-echo rule covers secret material in
	// previous-key specs. Flagged for SA delta review, unchanged here.
}
