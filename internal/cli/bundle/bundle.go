// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package bundle implements Tanpopo's zero-egress Air-Gap Offline Bundle
// toolchain (`tanpopo bundle export|verify|import`) with deterministic .tar.zst
// packaging, Ed25519 signature verification, constant-time SHA-256 validation,
// signed revocation freshness checks, and atomic rollback-safe import (TP-IMP-0045 / CT-31).
//
// TP-IMP-0089: signature/serial verification core lives in
// internal/extension/registry (tier 5) so the admin tier can import
// the bundle courier without a cli-tier dependency; this package
// keeps export/publish/import-orchestration and delegates via aliases.
package bundle

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nguywnben/tanpopo/internal/extension/registry"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

const (
	// FormatVersion is the canonical .tpbundle schema version.
	FormatVersion = registry.FormatVersion

	manifestFileName  = "bundle-manifest.json"
	signatureFileName = "bundle-manifest.sig"
	lockfileEntryName = "tanpopo.lock"
	indexEntryName    = "feeds/index.json"
	revocEntryName    = "feeds/revocations.json"
	trustRootName     = "trust/trust-root.pub"

	bundleSigningDomainPrefix = registry.BundleSigningDomainPrefix

	MaxBundleCompressedBytes   = registry.MaxBundleCompressedBytes
	MaxBundleUncompressedBytes = registry.MaxBundleUncompressedBytes
	MaxBundleEntryBytes        = registry.MaxBundleEntryBytes
	MaxBundleEntries           = registry.MaxBundleEntries
	MaxBundleRatio             = registry.MaxBundleRatio
	minRatioCheckBytes         = registry.BundleMinRatioCheckBytes
	maxKeyFileBytes            = registry.BundleMaxKeyFileBytes
	maxLockOrFeedBytes         = registry.BundleMaxLockOrFeedBytes
)

// ManifestFileRef records the exact archive path, lowercase 64-hex SHA-256, and byte size.
type ManifestFileRef = registry.ManifestFileRef

// ArtifactEntry describes one extension package, SBOM, binary, or OCI artifact inside .tpbundle.
type ArtifactEntry = registry.ArtifactEntry

// BundleManifest is the signed inventory of every file permitted inside a .tpbundle archive.
type BundleManifest = registry.BundleManifest

// BundleSignature stores the detached Ed25519 signature over domain-separated manifest bytes.
type BundleSignature = registry.BundleSignature

// ErrArchivePathTraversal is the canonical archive_path_traversal (422) condition.
var ErrArchivePathTraversal = registry.ErrArchivePathTraversal

func contractFail(msg string, cause error) error {
	return &testharness.ExitError{
		Code:    testharness.ExitContract,
		Message: msg,
		Cause:   cause,
	}
}

func validationFail(msg string, cause error) error {
	return &testharness.ExitError{
		Code:    testharness.ExitValidation,
		Message: msg,
		Cause:   cause,
	}
}

func sha256HexBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func equalDigestHex(a, b string) bool {
	ab, aerr := hex.DecodeString(strings.ToLower(strings.TrimSpace(a)))
	bb, berr := hex.DecodeString(strings.ToLower(strings.TrimSpace(b)))
	if aerr != nil || berr != nil || len(ab) != sha256.Size || len(bb) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(ab, bb) == 1
}

func readRegularFileBounded(filePath string, maxBytes int64) ([]byte, error) {
	return registry.ReadBoundedRegularFile(filePath, maxBytes)
}

// LoadPublicKey parses a trusted Ed25519 public key from PEM, 64-hex, or base64.
func LoadPublicKey(filePath string) (ed25519.PublicKey, string, error) {
	return registry.LoadPublicKey(filePath)
}

// LoadPrivateKey parses an Ed25519 signing private key from PKCS#8 PEM, hex seed/key, or base64.
func LoadPrivateKey(filePath string) (ed25519.PrivateKey, error) {
	raw, err := registry.ReadBoundedRegularFile(filePath, maxKeyFileBytes)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if block, _ := pem.Decode([]byte(trimmed)); block != nil {
		parsed, perr := x509.ParsePKCS8PrivateKey(block.Bytes)
		if perr != nil {
			return nil, fmt.Errorf("parse private key %q: %w", filePath, perr)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("private key %q is not Ed25519", filePath)
		}
		return append(ed25519.PrivateKey(nil), priv...), nil
	}
	if dec, herr := hex.DecodeString(trimmed); herr == nil {
		switch len(dec) {
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(dec), nil
		case ed25519.PrivateKeySize:
			return ed25519.PrivateKey(dec), nil
		}
	}
	if dec, berr := base64.StdEncoding.DecodeString(trimmed); berr == nil {
		switch len(dec) {
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(dec), nil
		case ed25519.PrivateKeySize:
			return ed25519.PrivateKey(dec), nil
		}
	}
	return nil, fmt.Errorf("parse private key %q: unsupported Ed25519 private key format", filePath)
}

func encodePublicKeyPEM(pub ed25519.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ResolveTrustRootKey resolves the pinned external Ed25519 public key strictly from
// explicit CLI flags or host configuration, refusing unpinned self-signed bundle keys.
func ResolveTrustRootKey(explicitPath, dataDir string, lookupEnv func(string) (string, bool)) (ed25519.PublicKey, string, error) {
	return registry.ResolveTrustRootKey(explicitPath, dataDir, lookupEnv)
}

func cleanArchivePath(raw string) (string, error) {
	return registry.CleanArchivePath(raw)
}

func safePackageSlug(pkgID string) string {
	var b strings.Builder
	for _, r := range pkgID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "extension"
	}
	return out
}

func writeFileAtomic(destPath string, data []byte, mode os.FileMode) error {
	parent := filepath.Dir(destPath)
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".tanpopo-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, destPath); err != nil {
		return err
	}
	keep = true
	return nil
}
