// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package kms

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// fakePKCS11Backend is an in-memory test double for the PKCS#11 session
// boundary: AES-256-GCM keyed by sha256(keyRef) with AAD binding, standing
// in for a C_Encrypt/C_Decrypt token session. It proves provider dispatch
// and AAD binding without hardware.
type fakePKCS11Backend struct {
	calls int
}

func (f *fakePKCS11Backend) key(keyRef string) []byte {
	sum := sha256.Sum256([]byte("fake-pkcs11:" + keyRef))
	return sum[:]
}

func (f *fakePKCS11Backend) Encrypt(_ context.Context, keyRef string, aad, plaintext []byte) ([]byte, error) {
	f.calls++
	block, err := aes.NewCipher(f.key(keyRef))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, plaintext, aad), nil
}

func (f *fakePKCS11Backend) Decrypt(_ context.Context, keyRef string, aad, ciphertext []byte) ([]byte, error) {
	f.calls++
	block, err := aes.NewCipher(f.key(keyRef))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nil, ciphertext, aad)
}

func pkcs11TestDEK(seed byte) []byte {
	dek := make([]byte, vault.KeySizeBytes)
	for i := range dek {
		dek[i] = seed + byte(i)
	}
	return dek
}

func TestPKCS11Provider_RoundtripAndAADBinding(t *testing.T) {
	ctx := context.Background()
	backend := &fakePKCS11Backend{}
	prov, err := NewPKCS11Provider(PKCS11Config{
		ActiveKeyID:  "kek_hsm_v1",
		ActiveKeyRef: "label=tanpopo-master-v1",
		KeyRefs:      map[string]string{"kek_hsm_old": "label=tanpopo-master-v0"},
		ProjectKeys:  map[string]string{"org_pkcs11:proj_a": "label=tanpopo-proj-a"},
		Backend:      backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	if active, err := prov.ActiveKeyID(ctx); err != nil || active != "kek_hsm_v1" {
		t.Fatalf("ActiveKeyID = %q, %v", active, err)
	}
	dek := pkcs11TestDEK(5)
	nonce, ct, err := prov.WrapDEK(ctx, "kek_hsm_v1", "org_pkcs11", 2, dek)
	if err != nil {
		t.Fatal(err)
	}
	out, err := prov.UnwrapDEK(ctx, "kek_hsm_v1", "org_pkcs11", 2, nonce, ct)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(dek) {
		t.Fatal("PKCS#11 org DEK roundtrip mismatch")
	}
	// AAD binding: wrong org must fail authentication in the backend.
	if _, err := prov.UnwrapDEK(ctx, "kek_hsm_v1", "org_other", 2, nonce, ct); err == nil {
		t.Fatal("unwrap under wrong org AAD succeeded")
	}
	// Previous ring key resolves through KeyRefs.
	nonceOld, ctOld, err := prov.WrapDEK(ctx, "kek_hsm_old", "org_pkcs11", 1, dek)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prov.UnwrapDEK(ctx, "kek_hsm_old", "org_pkcs11", 1, nonceOld, ctOld); err != nil {
		t.Fatal(err)
	}
	// Unknown kek_id fails closed.
	if _, _, err := prov.WrapDEK(ctx, "kek_nope", "org_pkcs11", 1, dek); err == nil {
		t.Fatal("wrap under unknown kek_id succeeded")
	}
	// Project BYOK surface.
	uri, ok, err := prov.ProjectKeyURI(ctx, "org_pkcs11", "proj_a")
	if err != nil || !ok || uri != "pkcs11://label=tanpopo-proj-a" {
		t.Fatalf("ProjectKeyURI = %q %v %v", uri, ok, err)
	}
	pblob, err := prov.WrapProjectDEK(ctx, "", "org_pkcs11", "proj_a", 1, dek)
	if err != nil {
		t.Fatal(err)
	}
	pout, err := prov.UnwrapProjectDEK(ctx, "", "org_pkcs11", "proj_a", 1, pblob)
	if err != nil || string(pout) != string(dek) {
		t.Fatalf("project roundtrip err=%v", err)
	}
	if backend.calls == 0 {
		t.Fatal("backend never called")
	}
}

func TestPKCS11Provider_NilBackendFailsClosed(t *testing.T) {
	_, err := NewPKCS11Provider(PKCS11Config{ActiveKeyID: "kek_hsm_v1", ActiveKeyRef: "label=x"})
	if !errors.Is(err, ErrPKCS11BackendUnavailable) {
		t.Fatalf("nil backend error = %v, want ErrPKCS11BackendUnavailable", err)
	}
	// rand sanity for fake backend determinism guard.
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
}
