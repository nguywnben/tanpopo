// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/wasmfixtures"
)

// packTreeArchive builds a signed ADR-CAND-04 .tpkg for pkgID using
// the unified packer (manifest.sig.jcs.json at entry 0).
func packTreeArchive(t *testing.T, h *installerHarness, pkgID, version string, signer *tpkg.Signer) ([]byte, string) {
	t.Helper()
	wasmBytes := wasmfixtures.EchoTransformWASM()
	wasmSHA := shaHex(wasmBytes)
	mYaml := makeWasmManifestYAML(pkgID, version, "0.1", ">=0.1.0 <0.3.0", wasmSHA, []string{"api.acme.example"}, []string{"primary_api_key"}, 16)
	fsys := fstest.MapFS{
		"manifest.yaml":     {Data: mYaml},
		"dist/adapter.wasm": {Data: wasmBytes},
		"README.md":         {Data: []byte("# fixture\n")},
		"src/adapter.c":     {Data: []byte("int x;")}, // must be excluded by allowlist
	}
	meta := tpkg.PackageMeta{
		PackageID: pkgID, Version: version, Category: "PROVIDER_ADAPTER",
		ExecutionTier: "TIER_2_WASM", ABIVersion: "1.1", MinGatewayVersion: "0.1.0",
		License: "Apache-2.0", AllowedHosts: []string{"api.acme.example"},
		SecretSlots: []tpkg.SecretSlotMeta{{SlotName: "primary_api_key", TargetLocation: "HEADER", HeaderOrParamName: "Authorization"}},
	}
	var signers []tpkg.Signer
	if signer != nil {
		signers = []tpkg.Signer{*signer}
	}
	packed, err := tpkg.PackFS(fsys, ".", meta, signers)
	if err != nil {
		t.Fatalf("PackFS: %v", err)
	}
	for _, f := range packed.Manifest.Files {
		if strings.HasPrefix(f.Path, "src/") {
			t.Fatalf("source file leaked into canonical tree: %s", f.Path)
		}
	}
	return packed.ArchiveBytes, packed.Manifest.TreeMerkleSHA256
}

// AC-108-03: enterprise-signed (key_bank_1-style) tree package stages
// under VERIFIED_OR_ENTERPRISE_SIGNED, fingerprint + tree persisted,
// lockfile pinned by tree on activation.
func TestTPIMP0054EnterpriseTreeStageAndLockfilePin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustVerifiedOrEnterpriseSigned)

	signer := tpkg.Signer{KeyID: "ent", Role: tpkg.RoleEnterpriseSigner, Key: h.entPriv, SignedAtUTC: "2026-12-01T00:00:00Z"}
	archive, tree := packTreeArchive(t, h, "@acme-cloud/tree-ent", "1.0.0", &signer)

	staged, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader: bytes.NewReader(archive),
		Source:        SourceSpec{Kind: SourceKindLocalArchive, URI: "./tree-ent.tpkg"},
		ActorID:       h.devID,
		TargetOrgID:   h.orgID,
	})
	if err != nil {
		t.Fatalf("StageFreshInstall enterprise tree: %v", err)
	}
	if !staged.Provenance.EnterpriseSigned || staged.Provenance.TreeMerkleSHA256 != tree {
		t.Fatalf("unexpected provenance: %+v (want tree %s)", staged.Provenance, tree)
	}
	entPub := h.entPriv.Public().(ed25519.PublicKey)
	wantFP := PublicKeyFingerprint(entPub)
	if staged.Provenance.EnterpriseKeyFingerprint != wantFP {
		t.Fatalf("enterprise fingerprint = %q want %q", staged.Provenance.EnterpriseKeyFingerprint, wantFP)
	}
	// Tree persisted on extension_versions.
	var dbTree string
	var dbBundle string
	if qerr := h.st.RawDB().QueryRowContext(ctx, `SELECT COALESCE(tree_merkle_sha256,''), bundle_sha256 FROM extension_versions WHERE package_id = ?`, staged.Installation.PackageID).Scan(&dbTree, &dbBundle); qerr != nil {
		t.Fatalf("query version tree: %v", qerr)
	}
	if dbTree != tree {
		t.Fatalf("persisted tree = %q want %q", dbTree, tree)
	}
	// Activate -> lockfile carries tree pin.
	if _, aerr := h.svc.ApproveAndActivate(ctx, ApproveInstallRequest{
		InstallationID: staged.Installation.InstallationID, ExpectedVersion: staged.Installation.Version,
		ApproverPrincipalID: h.orgOwnerID, ActivateImmediately: true, OrgID: h.orgID,
	}); aerr != nil {
		t.Fatalf("ApproveAndActivate: %v", aerr)
	}
	lf, lerr := lockfile.Read(h.lockPath)
	if lerr != nil {
		t.Fatalf("read lockfile: %v", lerr)
	}
	entry, ok := lf.Extensions["@acme-cloud/tree-ent"]
	if !ok {
		t.Fatalf("lockfile missing package; keys=%v", lf.Extensions)
	}
	if entry.TreeMerkleSHA256 != tree {
		t.Fatalf("lockfile tree = %q want %q", entry.TreeMerkleSHA256, tree)
	}
	if verr := lf.VerifyTreeDigest("@acme-cloud/tree-ent", tree); verr != nil {
		t.Fatalf("VerifyTreeDigest: %v", verr)
	}
}

// Tampered wasm under original manifest fails extraction (Merkle).
func TestTPIMP0054TamperedTreeRejected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustAnyApproved)
	signer := tpkg.Signer{KeyID: "ent", Role: tpkg.RoleEnterpriseSigner, Key: h.entPriv, SignedAtUTC: "2026-12-01T00:00:00Z"}
	archive, _ := packTreeArchive(t, h, "@acme-cloud/tree-tamper", "1.0.0", &signer)

	// Rebuild tar: entry0 manifest verbatim, wasm byte flipped.
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("gzip open: %v", err)
	}
	tr := tar.NewReader(gz)
	type ent struct {
		name string
		data []byte
	}
	var entries []ent
	for {
		hdr, nerr := tr.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			t.Fatalf("tar next: %v", nerr)
		}
		data, rerr := io.ReadAll(tr)
		if rerr != nil {
			t.Fatalf("read entry: %v", rerr)
		}
		if hdr.Name == "dist/adapter.wasm" && len(data) > 4 {
			data[4] ^= 0x01
		}
		entries = append(entries, ent{hdr.Name, data})
	}
	_ = gz.Close()
	var buf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.data)), ModTime: time.Unix(0, 0).UTC(), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
		if werr := tw.WriteHeader(hdr); werr != nil {
			t.Fatalf("write header: %v", werr)
		}
		if _, werr := tw.Write(e.data); werr != nil {
			t.Fatalf("write data: %v", werr)
		}
	}
	_ = tw.Close()
	_ = gw.Close()

	if _, serr := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader: bytes.NewReader(buf.Bytes()),
		Source:        SourceSpec{Kind: SourceKindLocalArchive, URI: "./tamper.tpkg"},
		ActorID:       h.devID,
	}); serr == nil {
		t.Fatalf("expected tampered tree rejection")
	} else if !errors.Is(serr, ErrInvalidArchive) {
		t.Fatalf("expected ErrInvalidArchive chain, got %v", serr)
	}
}

// Expected tree pin: mismatch fails closed; correct pin stages.
func TestTPIMP0054TreePinEnforcement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustAnyApproved)
	archive, tree := packTreeArchive(t, h, "@acme-cloud/tree-pin", "1.0.0", nil)

	badPin := strings.Repeat("0", 64)
	if _, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader:            bytes.NewReader(archive),
		Source:                   SourceSpec{Kind: SourceKindLocalArchive, URI: "./pin.tpkg"},
		ActorID:                  h.devID,
		ExpectedTreeMerkleSHA256: badPin,
	}); !errors.Is(err, ErrTreeMerkleMismatch) {
		t.Fatalf("expected ErrTreeMerkleMismatch, got %v", err)
	}
	if _, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader:            bytes.NewReader(archive),
		Source:                   SourceSpec{Kind: SourceKindLocalArchive, URI: "./pin.tpkg"},
		ActorID:                  h.devID,
		ExpectedTreeMerkleSHA256: tree,
	}); err != nil {
		t.Fatalf("correct pin should stage: %v", err)
	}
	// Sanity: tree is sha256 of domain-separated JCS (nonzero, hex).
	if len(tree) != 64 {
		t.Fatalf("tree len %d", len(tree))
	}
	if _, herr := hex.DecodeString(tree); herr != nil {
		t.Fatalf("tree not hex: %v", herr)
	}
}

// FND-010 Day-0: unsigned reserved @tanpopo/* builtin stages via the
// trusted-builtin path when bundle + tree pins match; the same
// archive without the trusted origin is rejected as spoofing.
func TestTPIMP0054Day0UnsignedReservedBuiltinStages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustAnyApproved)
	archive, tree := packTreeArchive(t, h, "@tanpopo/probe", "1.0.0", nil)
	bundleSHA := shaHex(archive)

	staged, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader:            bytes.NewReader(archive),
		Source:                   SourceSpec{Kind: SourceKindLocalArchive, URI: "tanpopo-builtin://probe.tpkg", ExpectedSHA256: bundleSHA},
		ActorID:                  h.devID,
		TrustedBuiltinArchive:    true,
		ExpectedTreeMerkleSHA256: tree,
	})
	if err != nil {
		t.Fatalf("Day-0 unsigned reserved builtin should stage: %v", err)
	}
	if staged.Provenance.SignatureVerified || staged.Provenance.TreeMerkleSHA256 != tree {
		t.Fatalf("unexpected Day-0 provenance: %+v", staged.Provenance)
	}

	h2 := newInstallerHarness(t, port.MinTrustAnyApproved)
	archive2, tree2 := packTreeArchive(t, h2, "@tanpopo/probe", "1.0.0", nil)
	if _, err := h2.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader:            bytes.NewReader(archive2),
		Source:                   SourceSpec{Kind: SourceKindLocalArchive, URI: "./probe.tpkg", ExpectedSHA256: shaHex(archive2)},
		ActorID:                  h2.devID,
		ExpectedTreeMerkleSHA256: tree2,
	}); !errors.Is(err, ErrReservedNamespaceSpoof) {
		t.Fatalf("external reserved package without root sig must be rejected, got %v", err)
	}
}

// Legacy extractor shares the decompressed-stream accounting:
// a PAX header flood (consumed inside tar.Next) must trip the
// bomb fence instead of spinning through header blocks.
func TestLegacyPAXFloodRejected(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	writeRaw := func(name string, data []byte, typeflag byte) {
		hdr := make([]byte, 512)
		copy(hdr[0:], name)
		putOctal := func(dst []byte, val int64) {
			s := fmt.Sprintf("%0*o\x00", len(dst)-1, val)
			copy(dst, s)
		}
		putOctal(hdr[100:108], 0o644)
		putOctal(hdr[108:116], 0)
		putOctal(hdr[116:124], 0)
		putOctal(hdr[124:136], int64(len(data)))
		putOctal(hdr[136:148], 0)
		hdr[156] = typeflag
		copy(hdr[257:263], "ustar\x00")
		copy(hdr[263:265], "00")
		for i := 148; i < 156; i++ {
			hdr[i] = ' '
		}
		sum := 0
		for _, b := range hdr {
			sum += int(b)
		}
		copy(hdr[148:], fmt.Sprintf("%06o\x00 ", sum))
		_, _ = gw.Write(hdr)
		_, _ = gw.Write(data)
		if rem := len(data) % 512; rem != 0 {
			_, _ = gw.Write(make([]byte, 512-rem))
		}
	}
	writeRaw("manifest.yaml", []byte("# legacy\n"), '0')
	record := func() []byte {
		body := "path=dist/adapter.wasm\n"
		length := len(body) + 1
		for {
			str := fmt.Sprintf("%d %s", length, body)
			if len(str) == length {
				return []byte(str)
			}
			length = len(str)
		}
	}()
	for i := 0; i < 70000; i++ {
		writeRaw("PaxHeaders.0/x", record, 'x')
	}
	_, _ = gw.Write(make([]byte, 1024))
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatalf("mkdir plugins: %v", err)
	}
	if _, err := ExtractSafeArchive(bytes.NewReader(buf.Bytes()), pluginsDir); !errors.Is(err, ErrArchiveBomb) {
		t.Fatalf("expected ErrArchiveBomb for legacy PAX flood, got %v", err)
	}
}
