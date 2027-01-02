// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"testing/fstest"
	"time"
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
	tamperedFiles := append([]FileEntry(nil), res.Files...)
	for i := range tamperedFiles {
		if tamperedFiles[i].Path == "dist/adapter.wasm" {
			tamperedFiles[i].Data = tampered
			tamperedFiles[i].Size = int64(len(tampered))
			tamperedFiles[i].SHA256 = sha256Hex(tampered)
		}
	}
	archive, terr := packWithManifest(tamperedFiles, res.Manifest)
	if terr != nil {
		t.Fatalf("packWithManifest: %v", terr)
	}
	if _, verr := VerifyArchive(bytes.NewReader(archive), VerifyOptions{}); verr == nil {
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

// Key-ID binding: a signature verifies only under the key enrolled
// for its exact key_id (cross-key confusion must fail closed).
func TestKeyIDBindingConfusion(t *testing.T) {
	_, privA, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("keygen A: %v", err)
	}
	pubB, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("keygen B: %v", err)
	}
	// Signed by A but labeled victim-key; victim-key enrolls B.
	signer := Signer{KeyID: "victim-key", Role: RoleEnterpriseSigner, Key: privA, SignedAtUTC: "2026-12-01T00:00:00Z"}
	res, err := PackFS(fixtureFS([]byte{0x00, 0x61}, "hi\n"), ".", testMeta(), []Signer{signer})
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	if _, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{
		TrustedKeys: map[string]TrustedKey{"victim-key": {Role: RoleEnterpriseSigner, PublicKey: pubB}},
	}); verr == nil {
		t.Fatalf("expected cross-key confusion rejection")
	}
	// Correct key enrolled under a different key_id must also fail.
	pubA := privA.Public().(ed25519.PublicKey)
	if _, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{
		TrustedKeys: map[string]TrustedKey{"other-key": {Role: RoleEnterpriseSigner, PublicKey: pubA}},
	}); verr == nil {
		t.Fatalf("expected wrong key_id enrollment rejection")
	}
	// Exact enrollment passes.
	if _, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{
		TrustedKeys: map[string]TrustedKey{"victim-key": {Role: RoleEnterpriseSigner, PublicKey: pubA}},
	}); verr != nil {
		t.Fatalf("exact enrollment should pass: %v", verr)
	}
}

// Directory flood must hit the entry quota fence, not spin.
func TestDirFloodQuota(t *testing.T) {
	res, err := PackFS(fixtureFS([]byte{0x00, 0x61}, "hi\n"), ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	var buf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	gw.Header.ModTime = time.Unix(0, 0).UTC()
	gw.Header.OS = 255
	tw := tar.NewWriter(gw)
	epoch := time.Unix(0, 0).UTC()
	hdr := &tar.Header{Name: ManifestFileName, Mode: 0o644, Size: int64(len(res.ManifestJCS)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("manifest header: %v", err)
	}
	if _, err := tw.Write(res.ManifestJCS); err != nil {
		t.Fatalf("manifest write: %v", err)
	}
	for i := 0; i < 300; i++ {
		dhdr := &tar.Header{Name: ".", Mode: 0o755, ModTime: epoch, Typeflag: tar.TypeDir, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(dhdr); err != nil {
			t.Fatalf("dir header %d: %v", i, err)
		}
	}
	_ = tw.Close()
	_ = gw.Close()
	_, verr := VerifyArchive(bytes.NewReader(buf.Bytes()), VerifyOptions{})
	if verr == nil {
		t.Fatalf("expected dir-flood rejection")
	}
	// Duplicate-dir rejection fires first for repeated "." entries;
	// distinct-name floods hit the entry-count quota. Either way the
	// archive must fail closed long before processing all entries.
	if !strings.Contains(verr.Error(), ErrArchiveQuotaExceeded.Error()) && !strings.Contains(verr.Error(), ErrMerkleOrSignatureInvalid.Error()) {
		t.Fatalf("expected quota/merkle rejection, got %v", verr)
	}
}

// host:port allowed endpoints (local dev adapters) pack cleanly.
func TestHostPortAllowedHosts(t *testing.T) {
	meta := testMeta()
	meta.AllowedHosts = []string{"127.0.0.1:40581", "localhost:11434"}
	files, err := CollectCanonicalTree(fixtureFS([]byte{0x00}, "hi\n"), ".")
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if _, err := BuildManifest(files, meta, nil); err != nil {
		t.Fatalf("host:port hosts should validate: %v", err)
	}
	for _, bad := range []string{"127.0.0.1:99999", "127.0.0.1:0", "127.0.0.1:abc", "127.0.0.1:"} {
		metaBad := testMeta()
		metaBad.AllowedHosts = []string{bad}
		if _, err := BuildManifest(files, metaBad, nil); err == nil {
			t.Fatalf("host %q should be rejected", bad)
		}
	}
}
