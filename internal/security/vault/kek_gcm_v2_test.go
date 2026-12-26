// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

// TP-IMP-0052 / ADR-CAND-16 §4.2: new seals use cipher.NewGCMWithRandomNonce
// (GOFIPS140-compatible, module-generated nonce prepended to ciphertext).
// The legacy explicit-nonce v1 format must remain readable for RC9 rows.

func TestSealAESGCM_UsesRandomNonceV2Format(t *testing.T) {
	key := make([]byte, KeySizeBytes)
	for i := range key {
		key[i] = byte(i + 1)
	}
	aad := []byte("tanpopo:test:v2")
	pt := []byte("org-dek-plaintext-32-bytes-long!")

	nonce, ct, err := sealAESGCM(key, aad, pt)
	if err != nil {
		t.Fatalf("sealAESGCM: %v", err)
	}
	if len(nonce) != NonceSizeBytes {
		t.Fatalf("v2 nonce column = %d bytes, want %d", len(nonce), NonceSizeBytes)
	}
	if !bytes.Equal(ct[:NonceSizeBytes], nonce) {
		t.Fatalf("v2 ciphertext must begin with the module-generated nonce (ct prefix != nonce column)")
	}
	// Independent oracle: decrypt with a fresh random-nonce AEAD directly.
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	got, err := aead.Open(nil, nil, ct, aad)
	if err != nil {
		t.Fatalf("random-nonce AEAD open of sealAESGCM output: %v", err)
	}
	if !bytes.Equal(got, pt) {
		t.Fatalf("roundtrip mismatch: %q != %q", got, pt)
	}
	// Randomness: two seals of the same plaintext must differ.
	_, ct2, err := sealAESGCM(key, aad, pt)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(ct, ct2) {
		t.Fatal("two v2 seals identical; nonce is not random")
	}
}

func TestOpenAESGCM_LegacyV1StillOpens(t *testing.T) {
	key := make([]byte, KeySizeBytes)
	for i := range key {
		key[i] = byte(200 - i)
	}
	aad := []byte("tanpopo:test:v1")
	pt := []byte("legacy-plaintext-for-v1-compat")

	// Build a genuine v1 blob: explicit nonce + cipher.NewGCM seal.
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	v1Nonce := make([]byte, NonceSizeBytes)
	if _, err := rand.Read(v1Nonce); err != nil {
		t.Fatal(err)
	}
	v1Ct := gcm.Seal(nil, v1Nonce, pt, aad)

	got, err := openAESGCM(key, aad, v1Nonce, v1Ct)
	if err != nil {
		t.Fatalf("openAESGCM must keep reading legacy v1 rows: %v", err)
	}
	if !bytes.Equal(got, pt) {
		t.Fatalf("v1 roundtrip mismatch")
	}
}

func TestStaticKEKProvider_V1WrappedDEKStillUnwraps(t *testing.T) {
	raw := make([]byte, KeySizeBytes)
	for i := range raw {
		raw[i] = byte(i + 7)
	}
	prov, err := NewStaticKEKProvider("kek_v1", raw)
	if err != nil {
		t.Fatal(err)
	}
	dek := make([]byte, KeySizeBytes)
	for i := range dek {
		dek[i] = byte(90 + i)
	}
	aad, err := orgDEKWrapAAD("kek_v1", "org_gcm_v2", 3)
	if err != nil {
		t.Fatal(err)
	}
	// Persist-shape v1 wrap (nonce column separate, ct without prefix).
	block, err := aes.NewCipher(raw)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	v1Nonce := []byte("123456789012")
	v1Ct := gcm.Seal(nil, v1Nonce, dek, aad)

	out, err := prov.UnwrapDEK(context.Background(), "kek_v1", "org_gcm_v2", 3, v1Nonce, v1Ct)
	if err != nil {
		t.Fatalf("v1-wrapped DEK must unwrap after v2 migration: %v", err)
	}
	if !bytes.Equal(out, dek) {
		t.Fatal("v1 DEK roundtrip mismatch")
	}
	clear(out)

	// New wraps must be v2-shaped and readable through the provider.
	nonce, ct, err := prov.WrapDEK(context.Background(), "kek_v1", "org_gcm_v2", 3, dek)
	if err != nil {
		t.Fatal(err)
	}
	if len(nonce) != NonceSizeBytes || !bytes.Equal(ct[:NonceSizeBytes], nonce) {
		t.Fatal("WrapDEK output is not v2 random-nonce shaped")
	}
	if strings.Contains(string(ct), "org_gcm_v2") {
		t.Fatal("ciphertext leaks AAD material")
	}
}

func TestOrgKEKWrapAAD_ExportedWrapper(t *testing.T) {
	aad, err := OrgKEKWrapAAD("kek_v1", "org1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if string(aad) != "tanpopo:v1:org-dek:kek_v1:org1:3" {
		t.Fatalf("AAD = %q, want canonical org-dek formula", aad)
	}
	for _, tc := range []struct {
		kekID   string
		orgID   string
		version int64
	}{
		{"bad id", "org1", 1},
		{"kek_v1", "", 1},
		{"kek_v1", "bad:org", 1},
		{"kek_v1", "org1", 0},
	} {
		if _, err := OrgKEKWrapAAD(tc.kekID, tc.orgID, tc.version); err == nil {
			t.Fatalf("OrgKEKWrapAAD(%q,%q,%d) accepted invalid input", tc.kekID, tc.orgID, tc.version)
		}
	}
}

func TestStaticKEKProvider_DirectErrorBranches(t *testing.T) {
	ctx := context.Background()
	prov := mustStatic(t, "kek_v1", 7)
	// Short plaintext fails validation before any seal.
	if _, _, err := prov.WrapDEK(ctx, "kek_v1", "org1", 1, []byte("short")); err == nil {
		t.Fatal("WrapDEK accepted short plaintext")
	}
	if _, _, err := prov.WrapArchiveKey(ctx, "kek_v1", []byte("short")); err == nil {
		t.Fatal("WrapArchiveKey accepted short plaintext")
	}
	// Unknown kek fails in copyKey on every direction.
	if _, err := prov.UnwrapDEK(ctx, "kek_nope", "org1", 1, nil, testDEK(1)); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("UnwrapDEK unknown kek err = %v, want ErrKEKNotFound", err)
	}
	if _, _, err := prov.WrapDEK(ctx, "kek_nope", "org1", 1, testDEK(1)); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("WrapDEK unknown kek err = %v, want ErrKEKNotFound", err)
	}
	if _, _, err := prov.WrapArchiveKey(ctx, "kek_nope", testDEK(1)); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("WrapArchiveKey unknown kek err = %v, want ErrKEKNotFound", err)
	}
	if _, err := prov.UnwrapArchiveKey(ctx, "kek_nope", nil, testDEK(1)); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("UnwrapArchiveKey unknown kek err = %v, want ErrKEKNotFound", err)
	}
	// A ciphertext that opens to a short plaintext under the archive AAD
	// must fail the post-open length validation, never return short keys.
	raw := make([]byte, KeySizeBytes)
	for i := range raw {
		raw[i] = 7 + byte(i)
	}
	nonce, ct, err := sealAESGCM(raw, []byte("tanpopo:backup-data-key:v1:kek_v1"), []byte("short"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prov.UnwrapArchiveKey(ctx, "kek_v1", nonce, ct); err == nil {
		t.Fatal("UnwrapArchiveKey accepted short plaintext")
	}
}

func TestDomainKeyDerivation_InvalidSeedRejected(t *testing.T) {
	if _, err := deriveDomainEd25519PrivateKey([]byte("short"), "tanpopo.witness.v1"); err == nil {
		t.Fatal("derive accepted short seed")
	}
	if _, err := ParseMasterKeyString(strings.Repeat("zz", 32)); err == nil {
		t.Fatal("ParseMasterKeyString accepted 64-char non-hex input")
	}
	if _, err := ParseMasterKeyString(""); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("empty master key err = %v, want ErrInvalidMasterKey", err)
	}
}
