// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func mustStatic(t *testing.T, id string, seed byte) *StaticKEKProvider {
	t.Helper()
	raw := make([]byte, KeySizeBytes)
	for i := range raw {
		raw[i] = seed + byte(i)
	}
	p, err := NewStaticKEKProvider(id, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func testDEK(seed byte) []byte {
	dek := make([]byte, KeySizeBytes)
	for i := range dek {
		dek[i] = seed + byte(i)
	}
	return dek
}

func TestParsePreviousKeySpecs_MaterialAndURI(t *testing.T) {
	hexKey := "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	spec := "kek_v1=" + hexKey + ", kek_old=aws-kms://arn:aws:kms:us-east-1:123456789012:key/abcd"
	got, err := ParsePreviousKeySpecs(spec)
	if err != nil {
		t.Fatalf("ParsePreviousKeySpecs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("entries = %d, want 2", len(got))
	}
	if got[0].KeyID != "kek_v1" || got[0].IsURI || got[0].Material != hexKey {
		t.Fatalf("entry0 = %+v", got[0])
	}
	if got[1].KeyID != "kek_old" || !got[1].IsURI || got[1].URI != "aws-kms://arn:aws:kms:us-east-1:123456789012:key/abcd" {
		t.Fatalf("entry1 = %+v", got[1])
	}
	// Material validation must fail fast on wrong-length material.
	if _, err := ParsePreviousKeySpecs("kek_bad=abcd"); err == nil {
		t.Fatal("short material accepted")
	}
}

func TestParsePreviousKeySpecs_Base64PaddingAndLegacyBareEntry(t *testing.T) {
	raw := testDEK(3)
	enc := base64.StdEncoding.EncodeToString(raw)
	got, err := ParsePreviousKeySpecs("kek_b64=" + enc)
	if err != nil {
		t.Fatalf("base64 material with padding must parse (split on first =): %v", err)
	}
	if len(got) != 1 || got[0].Material != enc {
		t.Fatalf("entry = %+v, want material %q", got, enc)
	}
	// Legacy bare CSV entries (no <id>=) fail closed with guidance.
	if _, err := ParsePreviousKeySpecs(enc); err == nil || !strings.Contains(err.Error(), "kek_id") {
		t.Fatalf("bare legacy entry error = %v, want kek_id= guidance", err)
	}
	// Duplicate IDs and empty spec handling.
	if _, err := ParsePreviousKeySpecs("kek_a=" + enc + ",kek_a=" + enc); err == nil {
		t.Fatal("duplicate kek_id accepted")
	}
	empty, err := ParsePreviousKeySpecs("  ")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty spec = %v entries %+v", err, empty)
	}
	if _, err := ParsePreviousKeySpecs("bad id=" + enc); err == nil {
		t.Fatal("id containing space accepted")
	}
	if _, err := ParsePreviousKeySpecs("kek_x="); err == nil {
		t.Fatal("empty value accepted")
	}
}

func TestRingKEKProvider_DispatchRetireClose(t *testing.T) {
	ctx := context.Background()
	ring, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	pNew := mustStatic(t, "kek_v2", 11)
	pOld := mustStatic(t, "kek_v1", 77)
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v2", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v2"}, pNew); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "AWS_KMS", KeyURI: "aws-kms://key-1"}, pOld); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "dup"}, pOld); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	if active, err := ring.ActiveKeyID(ctx); err != nil || active != "kek_v2" {
		t.Fatalf("ActiveKeyID = %q, %v", active, err)
	}
	ids := ring.LoadedKeyIDs()
	if len(ids) != 2 || ids[0] != "kek_v1" || ids[1] != "kek_v2" {
		t.Fatalf("LoadedKeyIDs = %v", ids)
	}
	infos := ring.LoadedInfos()
	if len(infos) != 2 || infos[0].ProviderKind != "AWS_KMS" || infos[1].KeyID != "kek_v2" {
		t.Fatalf("LoadedInfos = %+v", infos)
	}

	dek := testDEK(42)
	nonce, ct, err := ring.WrapDEK(ctx, "kek_v2", "org_ring", 1, dek)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ring.UnwrapDEK(ctx, "kek_v2", "org_ring", 1, nonce, ct)
	if err != nil || !bytes.Equal(out, dek) {
		t.Fatalf("ring roundtrip = %v err=%v", out, err)
	}
	clear(out)

	// Retiring the active key is refused; retiring a previous key scrubs it.
	if err := ring.RetireKey("kek_v2"); err == nil {
		t.Fatal("retired the active KEK")
	}
	if err := ring.RetireKey("kek_v1"); err != nil {
		t.Fatalf("RetireKey previous: %v", err)
	}
	if _, _, err := ring.WrapDEK(ctx, "kek_v1", "org_ring", 1, dek); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("wrap under retired key err = %v, want ErrKEKNotFound", err)
	}
	if ids := ring.LoadedKeyIDs(); len(ids) != 1 || ids[0] != "kek_v2" {
		t.Fatalf("LoadedKeyIDs after retire = %v", ids)
	}

	// Promotion moves the active pointer (rotation).
	pOld2 := mustStatic(t, "kek_v3", 99)
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v3", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v3"}, pOld2); err != nil {
		t.Fatal(err)
	}
	if err := ring.SetActive("kek_v3"); err != nil {
		t.Fatal(err)
	}
	if err := ring.RetireKey("kek_v2"); err != nil {
		t.Fatalf("retire demoted key: %v", err)
	}
	// Close scrubs everything.
	ring.Close()
	if ids := ring.LoadedKeyIDs(); len(ids) != 0 {
		t.Fatalf("LoadedKeyIDs after Close = %v", ids)
	}
	if _, err := ring.ActiveKeyID(ctx); err == nil {
		t.Fatal("ActiveKeyID after Close must fail")
	}
}

// SA Medium-3: boot errors must never echo previous-key entry material.
func TestParsePreviousKeySpecs_ErrorsNeverEchoMaterial(t *testing.T) {
	raw := testDEK(9)
	enc := base64.StdEncoding.EncodeToString(raw)
	cases := []string{
		enc,                                // bare legacy material (contains '=' padding)
		"bad+id/with=" + enc,               // invalid id charset, material after '='
		"kek_ok=" + enc[:20],               // truncated material
		"kek_ok=" + enc + ",kek_ok=" + enc, // duplicate id
	}
	for _, spec := range cases {
		_, err := ParsePreviousKeySpecs(spec)
		if err == nil {
			t.Fatalf("spec %q unexpectedly parsed", spec[:12])
		}
		if strings.Contains(err.Error(), enc) || strings.Contains(err.Error(), enc[:20]) {
			t.Fatalf("error echoes key material for spec prefix %q: %v", spec[:12], err)
		}
	}
}

// ringProjectFake adds the project-root surface to a static provider so ring
// project dispatch can be exercised without a live KMS.
type ringProjectFake struct {
	KEKProvider
	uri       string
	ok        bool
	uriErr    error
	wrapErr   error
	unwrapErr error
	lastRef   string
}

func (f *ringProjectFake) ProjectKeyURI(context.Context, string, string) (string, bool, error) {
	return f.uri, f.ok, f.uriErr
}

func (f *ringProjectFake) WrapProjectDEK(_ context.Context, kmsKeyRef, _, _ string, _ int64, plaintextDEK []byte) ([]byte, error) {
	f.lastRef = kmsKeyRef
	if f.wrapErr != nil {
		return nil, f.wrapErr
	}
	return append([]byte("proj-wrapped:"), plaintextDEK...), nil
}

func (f *ringProjectFake) UnwrapProjectDEK(_ context.Context, kmsKeyRef, _, _ string, _ int64, wrappedBlob []byte) ([]byte, error) {
	f.lastRef = kmsKeyRef
	if f.unwrapErr != nil {
		return nil, f.unwrapErr
	}
	return bytes.TrimPrefix(wrappedBlob, []byte("proj-wrapped:")), nil
}

func TestRingKEKProvider_ArchiveDispatch(t *testing.T) {
	ctx := context.Background()
	ring, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}, mustStatic(t, "kek_v1", 11)); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v2", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v2"}, mustStatic(t, "kek_v2", 22)); err != nil {
		t.Fatal(err)
	}
	plain := testDEK(3)
	nonce, ct, err := ring.WrapArchiveKey(ctx, "kek_v1", plain)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ring.UnwrapArchiveKey(ctx, "kek_v1", nonce, ct)
	if err != nil || !bytes.Equal(out, plain) {
		t.Fatalf("archive dispatch roundtrip err=%v equal=%v", err, bytes.Equal(out, plain))
	}
	if _, _, err := ring.WrapArchiveKey(ctx, "kek_nope", plain); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("archive wrap unknown err = %v, want ErrKEKNotFound", err)
	}
	if _, err := ring.UnwrapArchiveKey(ctx, "kek_nope", nonce, ct); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("archive unwrap unknown err = %v, want ErrKEKNotFound", err)
	}
	if _, _, err := ring.WrapArchiveKey(ctx, "bad id", plain); err == nil {
		t.Fatal("archive wrap invalid kek id accepted")
	}
}

func TestRingKEKProvider_ProjectDispatch(t *testing.T) {
	ctx := context.Background()
	ring, err := NewRingKEKProvider("kek_proj")
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	fake := &ringProjectFake{KEKProvider: mustStatic(t, "kek_proj", 33), uri: "kms://proj-key", ok: true}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_proj", ProviderKind: "FAKE_KMS", KeyURI: "kms://master"}, fake); err != nil {
		t.Fatal(err)
	}
	uri, ok, err := ring.ProjectKeyURI(ctx, "org1", "proj1")
	if err != nil || !ok || uri != "kms://proj-key" {
		t.Fatalf("ProjectKeyURI = %q %v %v", uri, ok, err)
	}
	blob, err := ring.WrapProjectDEK(ctx, "kms://proj-key", "org1", "proj1", 1, testDEK(5))
	if err != nil {
		t.Fatal(err)
	}
	if fake.lastRef != "kms://proj-key" {
		t.Fatalf("provider saw ref %q, want kms://proj-key", fake.lastRef)
	}
	out, err := ring.UnwrapProjectDEK(ctx, "kms://proj-key", "org1", "proj1", 1, blob)
	if err != nil || !bytes.Equal(out, testDEK(5)) {
		t.Fatalf("project unwrap err=%v equal=%v", err, bytes.Equal(out, testDEK(5)))
	}
	// Provider errors propagate through the ring unchanged.
	sentinel := errors.New("fake project failure")
	fake.wrapErr = sentinel
	if _, err := ring.WrapProjectDEK(ctx, "kms://proj-key", "org1", "proj1", 1, testDEK(5)); !errors.Is(err, sentinel) {
		t.Fatalf("project wrap err = %v, want sentinel", err)
	}
	fake.wrapErr = nil
	fake.unwrapErr = sentinel
	if _, err := ring.UnwrapProjectDEK(ctx, "kms://proj-key", "org1", "proj1", 1, blob); !errors.Is(err, sentinel) {
		t.Fatalf("project unwrap err = %v, want sentinel", err)
	}
	fake.unwrapErr = nil
	fake.uriErr = sentinel
	if _, _, err := ring.ProjectKeyURI(ctx, "org1", "proj1"); !errors.Is(err, sentinel) {
		t.Fatalf("ProjectKeyURI err = %v, want sentinel", err)
	}
}

func TestRingKEKProvider_ProjectUnavailable(t *testing.T) {
	ctx := context.Background()
	// Active provider without the project surface: unavailable, not an error
	// for ProjectKeyURI; wrap/unwrap fail closed.
	ring, err := NewRingKEKProvider("kek_v1")
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}, mustStatic(t, "kek_v1", 44)); err != nil {
		t.Fatal(err)
	}
	if uri, ok, err := ring.ProjectKeyURI(ctx, "org1", "proj1"); err != nil || ok || uri != "" {
		t.Fatalf("ProjectKeyURI static = %q %v %v, want empty/false/nil", uri, ok, err)
	}
	if _, err := ring.WrapProjectDEK(ctx, "ref", "org1", "proj1", 1, testDEK(1)); !errors.Is(err, ErrProjectExternalKeyUnavailable) {
		t.Fatalf("wrap project static err = %v, want ErrProjectExternalKeyUnavailable", err)
	}
	if _, err := ring.UnwrapProjectDEK(ctx, "ref", "org1", "proj1", 1, testDEK(1)); !errors.Is(err, ErrProjectExternalKeyUnavailable) {
		t.Fatalf("unwrap project static err = %v, want ErrProjectExternalKeyUnavailable", err)
	}
	// No active provider registered at all.
	emptyRing, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	defer emptyRing.Close()
	if uri, ok, err := emptyRing.ProjectKeyURI(ctx, "org1", "proj1"); err != nil || ok || uri != "" {
		t.Fatalf("ProjectKeyURI empty ring = %q %v %v", uri, ok, err)
	}
	if _, err := emptyRing.WrapProjectDEK(ctx, "ref", "org1", "proj1", 1, testDEK(1)); !errors.Is(err, ErrProjectExternalKeyUnavailable) {
		t.Fatalf("wrap project empty ring err = %v, want ErrProjectExternalKeyUnavailable", err)
	}
	if _, err := emptyRing.UnwrapProjectDEK(ctx, "ref", "org1", "proj1", 1, testDEK(1)); !errors.Is(err, ErrProjectExternalKeyUnavailable) {
		t.Fatalf("unwrap project empty ring err = %v, want ErrProjectExternalKeyUnavailable", err)
	}
	if _, err := emptyRing.ActiveKeyID(ctx); err == nil {
		t.Fatal("ActiveKeyID with nothing registered must fail")
	}
}

func TestRingKEKProvider_ConstructorAndRegisterGuards(t *testing.T) {
	if _, err := NewRingKEKProvider("bad id"); err == nil {
		t.Fatal("constructor accepted invalid active id")
	}
	if _, err := NewRingKEKProvider(""); err == nil {
		t.Fatal("constructor accepted empty active id")
	}
	ring, err := NewRingKEKProvider("kek_v1")
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	good := KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}
	if err := ring.RegisterProvider(good, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil provider err = %v, want ErrInvalidInput", err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "bad id", ProviderKind: "LOCAL_ENV", KeyURI: "x"}, mustStatic(t, "kek_v1", 1)); err == nil {
		t.Fatal("register accepted invalid key id")
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "", KeyURI: "kek_v1"}, mustStatic(t, "kek_v1", 1)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty kind err = %v, want ErrInvalidInput", err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: ""}, mustStatic(t, "kek_v1", 1)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty uri err = %v, want ErrInvalidInput", err)
	}
	if err := ring.RegisterProvider(good, mustStatic(t, "kek_v1", 2)); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(good, mustStatic(t, "kek_v1", 3)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicate register err = %v, want ErrInvalidInput", err)
	}
	if err := ring.SetActive("kek_nope"); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("SetActive unknown err = %v, want ErrKEKNotFound", err)
	}
	// Cancelled context fails before dispatch on both DEK directions.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := ring.WrapDEK(cctx, "kek_v1", "org1", 1, testDEK(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("wrap cancelled err = %v, want context.Canceled", err)
	}
	if _, err := ring.UnwrapDEK(cctx, "kek_v1", "org1", 1, nil, testDEK(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("unwrap cancelled err = %v, want context.Canceled", err)
	}
}

// ringCloserFake records io.Closer delegation on retire/close.
type ringCloserFake struct {
	KEKProvider
	closed bool
}

func (f *ringCloserFake) Close() error { f.closed = true; return nil }

func TestRingKEKProvider_UnwrapDEKUnknownKey(t *testing.T) {
	ctx := context.Background()
	ring, err := NewRingKEKProvider("kek_v1")
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}, mustStatic(t, "kek_v1", 66)); err != nil {
		t.Fatal(err)
	}
	if _, err := ring.UnwrapDEK(ctx, "kek_nope", "org1", 1, nil, testDEK(1)); !errors.Is(err, ErrKEKNotFound) {
		t.Fatalf("UnwrapDEK unknown err = %v, want ErrKEKNotFound", err)
	}
}

func TestRingKEKProvider_CloserDelegation(t *testing.T) {
	ring, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	old := &ringCloserFake{KEKProvider: mustStatic(t, "kek_v1", 71)}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "FAKE", KeyURI: "fake://v1"}, old); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v2", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v2"}, mustStatic(t, "kek_v2", 72)); err != nil {
		t.Fatal(err)
	}
	if err := ring.RetireKey("kek_v1"); err != nil {
		t.Fatal(err)
	}
	if !old.closed {
		t.Fatal("RetireKey did not close the retired provider")
	}
	active := &ringCloserFake{KEKProvider: mustStatic(t, "kek_v3", 73)}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v3", ProviderKind: "FAKE", KeyURI: "fake://v3"}, active); err != nil {
		t.Fatal(err)
	}
	ring.Close()
	if !active.closed {
		t.Fatal("ring Close did not close registered providers")
	}
}

func TestParsePreviousKeySpecs_EmptyValueRejected(t *testing.T) {
	if _, err := ParsePreviousKeySpecs("kek_v1="); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("empty value err = %v, want ErrInvalidMasterKey", err)
	}
	if _, err := ParsePreviousKeySpecs("kek_v1= ,kek_v2=abc"); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("blank value err = %v, want ErrInvalidMasterKey", err)
	}
}

func TestParsePreviousKeySpecs_EmptySegmentsSkipped(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString(testDEK(9))
	for _, spec := range []string{
		"kek_v1=" + enc + ",",
		",kek_v1=" + enc,
		" kek_v1 = " + enc + " , ",
	} {
		specs, err := ParsePreviousKeySpecs(spec)
		if err != nil {
			t.Fatalf("spec %q: %v", spec[:12], err)
		}
		if len(specs) != 1 || specs[0].KeyID != "kek_v1" || specs[0].IsURI {
			t.Fatalf("spec %q parsed = %+v", spec[:12], specs)
		}
	}
}
