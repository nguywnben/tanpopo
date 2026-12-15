// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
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
