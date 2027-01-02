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

// errPKCS11Backend fails every operation with a sentinel error so provider
// error-wrapping branches are exercised against a real backend failure.
type errPKCS11Backend struct{ err error }

func (b errPKCS11Backend) Encrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, b.err
}

func (b errPKCS11Backend) Decrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, b.err
}

// shortPKCS11Backend decrypts to a short plaintext, exercising the
// provider's decoded-length guards.
type shortPKCS11Backend struct{ *fakePKCS11Backend }

func (shortPKCS11Backend) Decrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return []byte("short"), nil
}

// closablePKCS11Backend records Close delegation.
type closablePKCS11Backend struct {
	*fakePKCS11Backend
	closed bool
}

func (c *closablePKCS11Backend) Close() error { c.closed = true; return nil }

var errPKCS11Sentinel = errors.New("pkcs11 fake backend failure")

func pkcs11TestProvider(t *testing.T, backend PKCS11Backend) *PKCS11Provider {
	t.Helper()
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
	return prov
}

func TestPKCS11Provider_ArchiveKeySurface(t *testing.T) {
	ctx := context.Background()
	prov := pkcs11TestProvider(t, &fakePKCS11Backend{})
	plain := pkcs11TestDEK(9)
	nonce, ct, err := prov.WrapArchiveKey(ctx, "kek_hsm_old", plain)
	if err != nil {
		t.Fatal(err)
	}
	if len(nonce) != vault.NonceSizeBytes || nonce[0] != 0x01 {
		t.Fatalf("placeholder nonce = %v, want %d bytes starting 0x01", nonce, vault.NonceSizeBytes)
	}
	out, err := prov.UnwrapArchiveKey(ctx, "kek_hsm_old", nonce, ct)
	if err != nil || string(out) != string(plain) {
		t.Fatalf("archive roundtrip err=%v equal=%v", err, string(out) == string(plain))
	}
	// Wrong AAD context (different kek_id) must fail authentication.
	if _, err := prov.UnwrapArchiveKey(ctx, "kek_hsm_v1", nonce, ct); err == nil {
		t.Fatal("archive unwrap under wrong kek AAD succeeded")
	}
	// Bad plaintext length and unknown kek fail before the backend.
	if _, _, err := prov.WrapArchiveKey(ctx, "kek_hsm_v1", []byte("short")); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("short archive wrap err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := prov.WrapArchiveKey(ctx, "kek_nope", plain); !errors.Is(err, vault.ErrKEKNotFound) {
		t.Fatalf("unknown archive wrap err = %v, want ErrKEKNotFound", err)
	}
	if _, err := prov.UnwrapArchiveKey(ctx, "kek_nope", nonce, ct); !errors.Is(err, vault.ErrKEKNotFound) {
		t.Fatalf("unknown archive unwrap err = %v, want ErrKEKNotFound", err)
	}
	// Backend failures propagate wrapped; short plaintext is rejected.
	errProv := pkcs11TestProvider(t, errPKCS11Backend{err: errPKCS11Sentinel})
	if _, _, err := errProv.WrapArchiveKey(ctx, "kek_hsm_v1", plain); !errors.Is(err, errPKCS11Sentinel) {
		t.Fatalf("archive wrap backend err = %v, want sentinel", err)
	}
	if _, err := errProv.UnwrapArchiveKey(ctx, "kek_hsm_v1", nonce, ct); !errors.Is(err, errPKCS11Sentinel) {
		t.Fatalf("archive unwrap backend err = %v, want sentinel", err)
	}
	shortProv := pkcs11TestProvider(t, shortPKCS11Backend{fakePKCS11Backend: &fakePKCS11Backend{}})
	if _, err := shortProv.UnwrapArchiveKey(ctx, "kek_hsm_v1", nonce, ct); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("short archive unwrap err = %v, want ErrInvalidInput", err)
	}
}

func TestPKCS11Provider_ProjectRefFallbacks(t *testing.T) {
	ctx := context.Background()
	prov := pkcs11TestProvider(t, &fakePKCS11Backend{})
	dek := pkcs11TestDEK(4)
	// Explicit pkcs11:// kmsKeyRef resolves without a ProjectKeys binding.
	blob, err := prov.WrapProjectDEK(ctx, "pkcs11://label=direct-a", "org_direct", "proj_x", 1, dek)
	if err != nil {
		t.Fatal(err)
	}
	out, err := prov.UnwrapProjectDEK(ctx, "pkcs11://label=direct-a", "org_direct", "proj_x", 1, blob)
	if err != nil || string(out) != string(dek) {
		t.Fatalf("direct-ref unwrap err=%v", err)
	}
	// Bare token label (no scheme prefix) resolves the same way.
	blob2, err := prov.WrapProjectDEK(ctx, "label=direct-b", "org_direct", "proj_y", 1, dek)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prov.UnwrapProjectDEK(ctx, "label=direct-b", "org_direct", "proj_y", 1, blob2); err != nil {
		t.Fatal(err)
	}
	// No binding and no explicit ref fails closed unavailable.
	if _, err := prov.WrapProjectDEK(ctx, "", "org_direct", "proj_none", 1, dek); !errors.Is(err, vault.ErrProjectExternalKeyUnavailable) {
		t.Fatalf("unbound project wrap err = %v, want ErrProjectExternalKeyUnavailable", err)
	}
	if _, err := prov.UnwrapProjectDEK(ctx, "pkcs11://", "org_direct", "proj_none", 1, blob2); !errors.Is(err, vault.ErrProjectExternalKeyUnavailable) {
		t.Fatalf("empty-ref project unwrap err = %v, want ErrProjectExternalKeyUnavailable", err)
	}
	// Unknown project URI reports disabled, not an error.
	if uri, ok, err := prov.ProjectKeyURI(ctx, "org_direct", "proj_none"); err != nil || ok || uri != "" {
		t.Fatalf("ProjectKeyURI miss = %q %v %v, want empty/false/nil", uri, ok, err)
	}
}

func TestPKCS11Provider_ArgumentAndBackendErrors(t *testing.T) {
	ctx := context.Background()
	prov := pkcs11TestProvider(t, &fakePKCS11Backend{})
	dek := pkcs11TestDEK(6)
	cases := []struct {
		name string
		call func() error
	}{
		{"wrap empty kek", func() error { _, _, err := prov.WrapDEK(ctx, "", "org", 1, dek); return err }},
		{"wrap empty org", func() error { _, _, err := prov.WrapDEK(ctx, "kek_hsm_v1", " ", 1, dek); return err }},
		{"wrap version zero", func() error { _, _, err := prov.WrapDEK(ctx, "kek_hsm_v1", "org", 0, dek); return err }},
		{"wrap short dek", func() error { _, _, err := prov.WrapDEK(ctx, "kek_hsm_v1", "org", 1, dek[:8]); return err }},
		{"unwrap empty ct", func() error { _, err := prov.UnwrapDEK(ctx, "kek_hsm_v1", "org", 1, nil, nil); return err }},
		{"unwrap version zero", func() error { _, err := prov.UnwrapDEK(ctx, "kek_hsm_v1", "org", 0, nil, dek); return err }},
		{"wrap project invalid", func() error { _, err := prov.WrapProjectDEK(ctx, "", "", "proj", 1, dek); return err }},
		{"unwrap project invalid", func() error { _, err := prov.UnwrapProjectDEK(ctx, "", "org", "", 1, dek); return err }},
		{"unwrap project empty blob", func() error { _, err := prov.UnwrapProjectDEK(ctx, "", "org_pkcs11", "proj_a", 1, nil); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, vault.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
	errProv := pkcs11TestProvider(t, errPKCS11Backend{err: errPKCS11Sentinel})
	if _, _, err := errProv.WrapDEK(ctx, "kek_hsm_v1", "org", 1, dek); !errors.Is(err, errPKCS11Sentinel) {
		t.Fatalf("wrap backend err = %v, want sentinel", err)
	}
	if _, err := errProv.UnwrapDEK(ctx, "kek_hsm_v1", "org", 1, nil, dek); !errors.Is(err, errPKCS11Sentinel) {
		t.Fatalf("unwrap backend err = %v, want sentinel", err)
	}
	if _, err := errProv.WrapProjectDEK(ctx, "", "org_pkcs11", "proj_a", 1, dek); !errors.Is(err, errPKCS11Sentinel) {
		t.Fatalf("project wrap backend err = %v, want sentinel", err)
	}
	if _, err := errProv.UnwrapProjectDEK(ctx, "", "org_pkcs11", "proj_a", 1, dek); !errors.Is(err, errPKCS11Sentinel) {
		t.Fatalf("project unwrap backend err = %v, want sentinel", err)
	}
	shortProv := pkcs11TestProvider(t, shortPKCS11Backend{fakePKCS11Backend: &fakePKCS11Backend{}})
	if _, err := shortProv.UnwrapDEK(ctx, "kek_hsm_v1", "org", 1, nil, dek); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("short unwrap err = %v, want ErrInvalidInput", err)
	}
	if _, err := shortProv.UnwrapProjectDEK(ctx, "", "org_pkcs11", "proj_a", 1, dek); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("short project unwrap err = %v, want ErrInvalidInput", err)
	}
}

func TestPKCS11Provider_CloseAndConfigGuards(t *testing.T) {
	closable := &closablePKCS11Backend{fakePKCS11Backend: &fakePKCS11Backend{}}
	prov := pkcs11TestProvider(t, closable)
	prov.Close()
	if !closable.closed {
		t.Fatal("Close did not delegate to closable backend")
	}
	// Non-closable backend: Close is a no-op, never panics.
	pkcs11TestProvider(t, &fakePKCS11Backend{}).Close()
	// Missing active identity fails closed even with a backend.
	if _, err := NewPKCS11Provider(PKCS11Config{ActiveKeyRef: "label=x", Backend: &fakePKCS11Backend{}}); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("missing active id err = %v, want ErrInvalidInput", err)
	}
	if _, err := NewPKCS11Provider(PKCS11Config{ActiveKeyID: "kek_hsm_v1", Backend: &fakePKCS11Backend{}}); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("missing active ref err = %v, want ErrInvalidInput", err)
	}
	// Blank KeyRefs/ProjectKeys entries are filtered at construction.
	filtered, err := NewPKCS11Provider(PKCS11Config{
		ActiveKeyID:  "kek_hsm_v1",
		ActiveKeyRef: "label=x",
		KeyRefs:      map[string]string{"": "label=blank", "kek_blank": "  "},
		ProjectKeys:  map[string]string{"org:proj": ""},
		Backend:      &fakePKCS11Backend{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := filtered.WrapDEK(context.Background(), "kek_blank", "org", 1, pkcs11TestDEK(1)); !errors.Is(err, vault.ErrKEKNotFound) {
		t.Fatalf("blank-filtered key wrap err = %v, want ErrKEKNotFound", err)
	}
}

func TestPKCS11Provider_UnknownKeyAndAADFailures(t *testing.T) {
	ctx := context.Background()
	prov := pkcs11TestProvider(t, &fakePKCS11Backend{})
	dek := pkcs11TestDEK(2)
	// Unknown kek fails ref resolution on unwrap (wrap path covered by the
	// blank-filtered case above).
	if _, err := prov.UnwrapDEK(ctx, "kek_nope", "org", 1, nil, dek); !errors.Is(err, vault.ErrKEKNotFound) {
		t.Fatalf("unwrap unknown kek err = %v, want ErrKEKNotFound", err)
	}
	// An org ID containing the AAD separator passes the coarse argument
	// check but must fail canonical AAD construction in both directions.
	if _, _, err := prov.WrapDEK(ctx, "kek_hsm_v1", "bad:org", 1, dek); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("wrap bad-org AAD err = %v, want ErrInvalidInput", err)
	}
	if _, err := prov.UnwrapDEK(ctx, "kek_hsm_v1", "bad:org", 1, nil, dek); !errors.Is(err, vault.ErrInvalidInput) {
		t.Fatalf("unwrap bad-org AAD err = %v, want ErrInvalidInput", err)
	}
}
