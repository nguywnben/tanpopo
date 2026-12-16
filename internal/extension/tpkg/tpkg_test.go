// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tpkg

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"testing/fstest"
)

func testMeta() PackageMeta {
	return PackageMeta{
		PackageID: "@example/demo", Version: "1.0.0", Category: "PROVIDER_ADAPTER",
		ExecutionTier: "TIER_2_WASM", ABIVersion: "1.1", MinGatewayVersion: "1.0.0",
		License: "Apache-2.0", AllowedHosts: []string{"api.example.com"},
	}
}

func fixtureFS(wasm []byte, readme string) fstest.MapFS {
	return fstest.MapFS{
		"manifest.yaml":     {Data: []byte("apiVersion: tanpopo.dev/extension/v1alpha1\n")},
		"README.md":         {Data: []byte(readme)},
		"dist/adapter.wasm": {Data: wasm},
		".DS_Store":         {Data: []byte("junk")},
		"src/adapter.c":     {Data: []byte("int x;")},
	}
}

// CTV-TPKG-01: identical tree root across LF / CRLF+backslash /
// reordered+noise workspaces (behavioral parity under ADR-CAND-04).
func TestCTVTPKG01CrossWorkspaceParity(t *testing.T) {
	wasm := []byte{0x00, 0x61, 0x73, 0x6d, 0x0d, 0x0a, 0x01, 0x00}
	linux, err := PackFS(fixtureFS(wasm, "hello\nworld\n"), ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack linux: %v", err)
	}
	winFS := fstest.MapFS{
		"manifest.yaml":     {Data: []byte("apiVersion: tanpopo.dev/extension/v1alpha1\r\n")},
		"README.md":         {Data: []byte("hello\r\nworld\r\n")},
		`dist\adapter.wasm`: {Data: wasm},
	}
	win, err := PackFS(winFS, ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack windows fixture: %v", err)
	}
	if linux.Manifest.TreeMerkleSHA256 != win.Manifest.TreeMerkleSHA256 {
		t.Fatalf("tree mismatch linux=%s windows=%s", linux.Manifest.TreeMerkleSHA256, win.Manifest.TreeMerkleSHA256)
	}
	// Noise excluded: exactly 3 canonical files.
	if len(linux.Manifest.Files) != 3 {
		t.Fatalf("expected 3 canonical files, got %+v", linux.Manifest.Files)
	}
	// Wasm CRLF bytes preserved verbatim.
	for _, f := range linux.Files {
		if f.Path == "dist/adapter.wasm" && !bytes.Equal(f.Data, wasm) {
			t.Fatalf("wasm mutated: %x", f.Data)
		}
	}
	// Both archives verify (unsigned tree integrity).
	for name, res := range map[string]*PackResult{"linux": linux, "windows": win} {
		v, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{})
		if verr != nil {
			t.Fatalf("verify %s: %v", name, verr)
		}
		if v.TreeMerkleSHA256 != linux.Manifest.TreeMerkleSHA256 || !v.Unsigned {
			t.Fatalf("verify %s verdict mismatch: %+v", name, v)
		}
	}
}

// CTV-TPKG-02: 1-bit wasm tamper rejected, BINARY_VERBATIM preserved.
func TestCTVTPKG02TamperRejected(t *testing.T) {
	wasm := []byte{0x00, 0x61, 0x73, 0x6d, 0x0d, 0x0a, 0x01, 0x00}
	res, err := PackFS(fixtureFS(wasm, "hello\nworld\n"), ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	tampered := append([]byte(nil), wasm...)
	tampered[4] ^= 0x01
	files, err := CollectCanonicalTree(fixtureFS(tampered, "hello\nworld\n"), ".")
	if err != nil {
		t.Fatalf("collect tampered: %v", err)
	}
	// Rebuild archive with tampered wasm but original manifest by
	// packing with original files then swapping data via PackTree
	// on mismatched set is impossible; instead corrupt the tar
	// payload: pack tampered tree signed with original manifest tree.
	_ = files
	// Direct approach: verify archive whose wasm entry was flipped
	// by re-packing tampered files under the original manifest.
	orig := res.Manifest
	tamperedFiles := append([]FileEntry(nil), res.Files...)
	for i := range tamperedFiles {
		if tamperedFiles[i].Path == "dist/adapter.wasm" {
			tamperedFiles[i].Data = tampered
			tamperedFiles[i].Size = int64(len(tampered))
			tamperedFiles[i].SHA256 = sha256Hex(tampered)
		}
	}
	_ = orig
	// The tampered tree has a different root; the original signed
	// archive with one flipped byte must fail Merkle verification.
	archive := res.ArchiveBytes
	// Flip a byte inside the compressed stream is unreliable; use
	// structural tamper: pack original, then verify tamperedFiles
	// against original manifest via a hand-built archive.
	tamperedArchive, terr := packWithManifest(tamperedFiles, orig)
	if terr != nil {
		t.Fatalf("packWithManifest: %v", terr)
	}
	_ = archive
	if _, verr := VerifyArchive(bytes.NewReader(tamperedArchive), VerifyOptions{}); verr == nil {
		t.Fatalf("expected tamper rejection")
	} else if !strings.Contains(verr.Error(), ErrMerkleOrSignatureInvalid.Error()) {
		t.Fatalf("expected merkle error, got %v", verr)
	}
}

// CTV-TPKG-03: oversized binary stream vs declared size is a quota
// breach (archive_quota_exceeded), detected pre-write.
func TestCTVTPKG03BombQuota(t *testing.T) {
	wasm := []byte{0x00, 0x61, 0x73, 0x6d}
	big := make([]byte, 700*1024)
	copy(big, wasm)
	res, err := PackFS(fixtureFS(wasm, "hello\nworld\n"), ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	bombFiles := append([]FileEntry(nil), res.Files...)
	for i := range bombFiles {
		if bombFiles[i].Path == "dist/adapter.wasm" {
			bombFiles[i].Data = big
		}
	}
	archive, aerr := packWithManifest(bombFiles, res.Manifest)
	if aerr != nil {
		t.Fatalf("packWithManifest: %v", aerr)
	}
	_, verr := VerifyArchive(bytes.NewReader(archive), VerifyOptions{})
	if verr == nil {
		t.Fatalf("expected quota rejection")
	}
	if !strings.Contains(verr.Error(), ErrArchiveQuotaExceeded.Error()) {
		t.Fatalf("expected quota error, got %v", verr)
	}
}

// CTV-TPKG-04: missing manifest.sig.jcs.json at entry 0 rejected.
func TestCTVTPKG04MissingIndex0(t *testing.T) {
	wasm := []byte{0x00, 0x61, 0x73, 0x6d}
	archive, err := packWithoutManifest(fixtureFS(wasm, "hello\nworld\n"))
	if err != nil {
		t.Fatalf("packWithoutManifest: %v", err)
	}
	_, verr := VerifyArchive(bytes.NewReader(archive), VerifyOptions{})
	if verr == nil {
		t.Fatalf("expected index-0 rejection")
	}
	if !strings.Contains(verr.Error(), ErrMerkleOrSignatureInvalid.Error()) {
		t.Fatalf("expected merkle error, got %v", verr)
	}
}

// CTV-SEC-05 (path/schema slice): dot-segment paths, Host secret
// header, and ROUTING_STRATEGY egress are rejected.
func TestCTVSEC05SchemaRejections(t *testing.T) {
	for _, bad := range []string{"./plugin.wasm", "dist/./adapter.wasm", "../escape.wasm"} {
		if err := ValidateManifestPath(bad); err == nil {
			t.Fatalf("expected rejection of %q", bad)
		}
	}
	meta := testMeta()
	meta.SecretSlots = []SecretSlotMeta{{SlotName: "api_key", TargetLocation: "HEADER", HeaderOrParamName: "Host"}}
	files, err := CollectCanonicalTree(fixtureFS([]byte{0x00}, "hi\n"), ".")
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if _, err := BuildManifest(files, meta, nil); err == nil {
		t.Fatalf("expected Host header rejection")
	}
	meta2 := testMeta()
	meta2.Category = "ROUTING_STRATEGY"
	meta2.ExecutionTier = "TIER_2_WASM"
	if _, err := BuildManifest(files, meta2, nil); err == nil {
		t.Fatalf("expected ROUTING_STRATEGY egress rejection")
	}
}

// Signed round-trip: enterprise signer verifies; wrong key fails.
func TestSignedRoundTrip(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	signer := Signer{KeyID: "key_bank_1", Role: RoleEnterpriseSigner, Key: priv, SignedAtUTC: "2026-12-01T00:00:00Z"}
	res, err := PackFS(fixtureFS([]byte{0x00, 0x61}, "hi\n"), ".", testMeta(), []Signer{signer})
	if err != nil {
		t.Fatalf("pack signed: %v", err)
	}
	v, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{
		TrustedKeys: map[string]TrustedKey{"key_bank_1": {Role: RoleEnterpriseSigner, PublicKey: pub}},
	})
	if verr != nil {
		t.Fatalf("verify signed: %v", verr)
	}
	if v.Unsigned || !v.HasVerifiedRole(RoleEnterpriseSigner) {
		t.Fatalf("expected verified enterprise signature: %+v", v.Signatures)
	}
	// No enrolled key -> fail closed.
	if _, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{}); verr == nil {
		t.Fatalf("expected failure with no trusted keys")
	}
	// Wrong-role enrollment -> fail closed.
	if _, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{
		TrustedKeys: map[string]TrustedKey{"key_bank_1": {Role: RoleOfficialRoot, PublicKey: pub}},
	}); verr == nil {
		t.Fatalf("expected failure with wrong-role key")
	}
}
