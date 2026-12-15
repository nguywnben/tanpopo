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
