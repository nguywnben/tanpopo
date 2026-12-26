// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0078 (FEAT-134/137): RFC 9180 HPKE recipient sealing across
// all three CHECK-domain suites.
func TestTP0078HPKERoundTripAllSuites(t *testing.T) {
	for _, suite := range []string{HKPESuiteDHKEMP256, HKPESuiteMLKEM768P256, HKPESuiteFIPSOnlyECDH} {
		t.Run(suite, func(t *testing.T) {
			pubB64, privRaw, err := GenerateRecipientKeyPair(suite)
			if err != nil {
				t.Fatalf("GenerateRecipientKeyPair: %v", err)
			}
			info := []byte("tanpopo:test\x00org1\x00prj1")
			pt := []byte(`{"status":502,"note":"capsule round trip"}`)
			enc, sealed, err := SealHPKE(suite, pubB64, info, pt)
			if err != nil {
				t.Fatalf("SealHPKE: %v", err)
			}
			if len(enc) == 0 || len(sealed) == 0 || bytes.Contains(sealed, []byte("capsule round trip")) {
				t.Fatalf("sealed output malformed: enc=%d sealed=%d", len(enc), len(sealed))
			}
			got, err := OpenHPKE(suite, enc, sealed, info, privRaw)
			if err != nil {
				t.Fatalf("OpenHPKE: %v", err)
			}
			if !bytes.Equal(got, pt) {
				t.Fatalf("round trip mismatch: %q", got)
			}
			if _, err := OpenHPKE(suite, enc, sealed, []byte("wrong-info"), privRaw); !errors.Is(err, ErrHPKEOpenFailed) {
				t.Fatalf("wrong info: want ErrHPKEOpenFailed, got %v", err)
			}
			_, otherPriv, err := GenerateRecipientKeyPair(suite)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := OpenHPKE(suite, enc, sealed, info, otherPriv); !errors.Is(err, ErrHPKEOpenFailed) {
				t.Fatalf("wrong recipient key: want ErrHPKEOpenFailed, got %v", err)
			}
			if _, err := ParseRecipientPublicKey(suite, "not-base64!!"); !errors.Is(err, ErrHPKEKeyFormat) {
				t.Fatalf("bad pubkey: want ErrHPKEKeyFormat, got %v", err)
			}
		})
	}
	if _, _, err := GenerateRecipientKeyPair("DHKEM_X25519_HKDF_SHA256"); !errors.Is(err, ErrInvalidHPKESuite) {
		t.Fatalf("X25519 suite must be rejected (FIPS parity), got %v", err)
	}
}

// TP-IMP-0078 (FEAT-135): subject_salt record kind + locator HMAC.
func TestTP0078SubjectSaltKindAndLocator(t *testing.T) {
	env := newVaultTestEnv(t, 5*time.Minute)
	ctx := context.Background()
	org, err := env.sqlite.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "salt-org", DisplayName: "Salt Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := env.sqlite.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "salt-proj", DisplayName: "Salt Proj"})
	if err != nil {
		t.Fatal(err)
	}
	orgID, projectID := org.ID, proj.ID
	if _, err := env.vault.EnsureProjectDEK(ctx, orgID, projectID); err != nil {
		t.Fatalf("EnsureProjectDEK: %v", err)
	}
	salt := bytes.Repeat([]byte{0x42}, 32)
	nonce, ct, err := env.vault.SealProjectBlob(ctx, orgID, projectID, RecordKindSubjectSalt, "psu_0123456789abcdef0123456789abcdef", salt)
	if err != nil {
		t.Fatalf("SealProjectBlob(subject_salt): %v", err)
	}
	got, err := env.vault.UnsealProjectBlob(ctx, orgID, projectID, RecordKindSubjectSalt, "psu_0123456789abcdef0123456789abcdef", nonce, ct)
	if err != nil {
		t.Fatalf("UnsealProjectBlob(subject_salt): %v", err)
	}
	if !bytes.Equal(got, salt) {
		t.Fatalf("salt round trip mismatch")
	}
	h1, err := env.vault.ProjectSubjectLocatorHMAC(ctx, orgID, projectID, "alice@corp.eu")
	if err != nil {
		t.Fatalf("ProjectSubjectLocatorHMAC: %v", err)
	}
	h2, err := env.vault.ProjectSubjectLocatorHMAC(ctx, orgID, projectID, "alice@corp.eu")
	if err != nil || h1 != h2 || len(h1) != 64 {
		t.Fatalf("locator HMAC unstable/malformed: %q %v %q", h1, err, h2)
	}
	h3, err := env.vault.ProjectSubjectLocatorHMAC(ctx, orgID, projectID, "bob@corp.eu")
	if err != nil || h3 == h1 {
		t.Fatalf("locator HMAC must differ per subject: %v", err)
	}
	if _, _, err := env.vault.SealProjectBlob(ctx, orgID, projectID, "bogus_kind", "rec1", salt); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown record kind must fail closed, got %v", err)
	}
}
