// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tombstone

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

// TP-IMP-0078 (FEAT-135): signed erasure receipts + journal scan.
func TestTP0078ErasureReceiptSignVerifyAndScan(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := Signer{KeyID: "witness_v1", PrivateKey: priv}
	r, err := SignErasureReceipt(signer, ErasureReceipt{
		OrgID: "org1", ProjectID: "prj1", SubjectPseudonym: "psu_0123456789abcdef0123456789abcdef",
		WitnessSeq: 7, WitnessEntrySHA: "abc123", OccurredAtMs: 1760000000000,
	})
	if err != nil {
		t.Fatalf("SignErasureReceipt: %v", err)
	}
	if r.SignerKeyID != "witness_v1" || r.SignatureB64 == "" {
		t.Fatalf("signed receipt malformed: %+v", r)
	}
	if err := VerifyErasureReceipt(pub, r); err != nil {
		t.Fatalf("VerifyErasureReceipt: %v", err)
	}
	tampered := r
	tampered.SubjectPseudonym = "psu_ffffffffffffffffffffffffffffffff"
	if err := VerifyErasureReceipt(pub, tampered); err == nil {
		t.Fatal("tampered receipt must fail verification")
	}
	entries := []Entry{
		{Seq: 1, Kind: KindGenesisAnchor},
		{Seq: 7, Kind: KindSubjectSaltErased, Payload: SubjectErasurePayload("org1", "prj1", "psu_0123456789abcdef0123456789abcdef")},
	}
	if _, ok := FindSubjectErasure(entries, "org1", "prj1", "psu_0123456789abcdef0123456789abcdef"); !ok {
		t.Fatal("FindSubjectErasure must locate the entry")
	}
	if _, ok := FindSubjectErasure(entries, "org1", "prj1", "psu_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); ok {
		t.Fatal("FindSubjectErasure must not match another pseudonym")
	}
	if _, ok := FindSubjectErasure(entries, "org2", "prj1", "psu_0123456789abcdef0123456789abcdef"); ok {
		t.Fatal("FindSubjectErasure must not match another org")
	}
}
