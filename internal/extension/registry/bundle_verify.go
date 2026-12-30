// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

// Bundle verification core (moved from internal/cli/bundle by
// TP-IMP-0089: the admin tier may not import the CLI tier, so the
// tier-5 registry owns signature/serial verification; the CLI bundle
// package keeps export/import publishing and delegates here).

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/klauspost/compress/zstd"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/security/trust"
)

const (
	// FormatVersion is the canonical .tpbundle schema version.
	FormatVersion = "1"

	manifestFileName  = "bundle-manifest.json"
	signatureFileName = "bundle-manifest.sig"
	lockfileEntryName = "tanpopo.lock"
	indexEntryName    = "feeds/index.json"
	revocEntryName    = "feeds/revocations.json"
	trustRootName     = "trust/trust-root.pub"

	bundleSigningDomainPrefix = "tanpopo:airgap-bundle:v1\x00"

	MaxBundleCompressedBytes   int64 = 512 << 20  // 512 MiB
	MaxBundleUncompressedBytes int64 = 1024 << 20 // 1 GiB
	MaxBundleEntryBytes        int64 = 256 << 20  // 256 MiB per file entry
	MaxBundleEntries           int   = 512
	MaxBundleRatio             int64 = 60
	minRatioCheckBytes         int64 = 4096
	maxKeyFileBytes            int64 = 64 << 10
	maxLockOrFeedBytes         int64 = 8 << 20
)

// Exported bound aliases for CLI-tier delegation (TP-IMP-0089).
const (
	BundleMinRatioCheckBytes = minRatioCheckBytes
	BundleMaxKeyFileBytes    = maxKeyFileBytes
	BundleMaxLockOrFeedBytes = maxLockOrFeedBytes
)

// ManifestFileRef records the exact archive path, lowercase 64-hex SHA-256, and byte size.
type ManifestFileRef struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// ArtifactEntry describes one extension package, SBOM, binary, or OCI artifact inside .tpbundle.
type ArtifactEntry struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"` // extension | sbom | artifact
	PackageID string `json:"package_id,omitempty"`
	Version   string `json:"version,omitempty"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// BundleManifest is the signed inventory of every file permitted inside a .tpbundle archive.
type BundleManifest struct {
	SchemaVersion  string           `json:"schema_version"`
	CreatedAt      string           `json:"created_at"`
	TanpopoVersion string           `json:"tanpopo_version,omitempty"`
	KeyID          string           `json:"key_id"`
	Lockfile       *ManifestFileRef `json:"lockfile,omitempty"`
	IndexFeed      *ManifestFileRef `json:"index_feed,omitempty"`
	RevocationFeed *ManifestFileRef `json:"revocation_feed,omitempty"`
	TrustRootPub   *ManifestFileRef `json:"trust_root_pub,omitempty"`
	Artifacts      []ArtifactEntry  `json:"artifacts"`
}

// BundleSignature stores the detached Ed25519 signature over domain-separated manifest bytes.
type BundleSignature struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"`
}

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

// readRegularFileBounded reads filePath via non-symlink os.Lstat + os.OpenRoot confinement.
func ReadBoundedRegularFile(filePath string, maxBytes int64) ([]byte, error) {
	cleaned := strings.TrimSpace(filePath)
	if cleaned == "" {
		return nil, errors.New("file path is required")
	}
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(absPath)
	base := filepath.Base(absPath)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	fi, err := root.Lstat(base)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("path %q must be a regular non-symlink file", filePath)
	}
	if fi.Size() < 0 || fi.Size() > maxBytes {
		return nil, fmt.Errorf("file %q size %d exceeds %d byte limit", filePath, fi.Size(), maxBytes)
	}
	f, err := root.Open(base)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %q exceeded %d byte read limit", filePath, maxBytes)
	}
	return data, nil
}

// LoadPublicKey parses a trusted Ed25519 public key from PEM, 64-hex, or base64.
func LoadPublicKey(filePath string) (ed25519.PublicKey, string, error) {
	raw, err := ReadBoundedRegularFile(filePath, maxKeyFileBytes)
	if err != nil {
		return nil, "", err
	}
	pub, err := parsePublicKeyBytes(raw)
	if err != nil {
		return nil, "", fmt.Errorf("parse public key %q: %w", filePath, err)
	}
	return pub, trust.PublicKeyFingerprint(pub), nil
}

func parsePublicKeyBytes(raw []byte) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(string(raw))
	if block, _ := pem.Decode([]byte(trimmed)); block != nil {
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errors.New("PEM block does not contain an Ed25519 public key")
		}
		return append(ed25519.PublicKey(nil), pub...), nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj struct {
			PublicKey string `json:"public_key"`
		}
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil && strings.TrimSpace(obj.PublicKey) != "" {
			trimmed = strings.TrimSpace(obj.PublicKey)
		}
	}
	if len(trimmed) == ed25519.PublicKeySize*2 {
		if dec, err := hex.DecodeString(trimmed); err == nil && len(dec) == ed25519.PublicKeySize {
			return ed25519.PublicKey(dec), nil
		}
	}
	if dec, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(dec) == ed25519.PublicKeySize {
		return ed25519.PublicKey(dec), nil
	}
	return nil, errors.New("unsupported Ed25519 public key encoding (expected PEM, 64-hex, or base64)")
}

// LoadPrivateKey parses an Ed25519 signing private key from PKCS#8 PEM, hex seed/key, or base64.
func LoadPrivateKey(filePath string) (ed25519.PrivateKey, error) {
	raw, err := ReadBoundedRegularFile(filePath, maxKeyFileBytes)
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
	if p := strings.TrimSpace(explicitPath); p != "" {
		pub, fp, err := LoadPublicKey(p)
		if err != nil {
			return nil, "", contractFail(fmt.Sprintf("failed loading trusted public key %q", p), err)
		}
		return pub, fp, nil
	}
	if lookupEnv != nil {
		if envPath, ok := lookupEnv("TANPOPO_TRUST_ROOT_PUB"); ok && strings.TrimSpace(envPath) != "" {
			pub, fp, err := LoadPublicKey(strings.TrimSpace(envPath))
			if err != nil {
				return nil, "", contractFail(fmt.Sprintf("failed loading TANPOPO_TRUST_ROOT_PUB %q", envPath), err)
			}
			return pub, fp, nil
		}
	}
	candidates := []string{"/etc/tanpopo/trust-root.pub"}
	if d := strings.TrimSpace(dataDir); d != "" {
		candidates = append(candidates, filepath.Join(d, "trust-root.pub"))
	}
	for _, cand := range candidates {
		if _, err := os.Lstat(cand); err == nil {
			pub, fp, lerr := LoadPublicKey(cand)
			if lerr != nil {
				return nil, "", contractFail(fmt.Sprintf("failed loading pinned trust root %q", cand), lerr)
			}
			return pub, fp, nil
		}
	}
	return nil, "", contractFail("trusted Ed25519 public key required (--public-key, TANPOPO_TRUST_ROOT_PUB, or /etc/tanpopo/trust-root.pub)", nil)
}

// ErrArchivePathTraversal is the canonical archive_path_traversal
// (422) condition (TP-IMP-0089/AC-111-02): a tar/manifest entry path
// escapes the bundle root (e.g. ../../etc/passwd).
var ErrArchivePathTraversal = errors.New("bundle: archive_path_traversal")

func cleanArchivePath(raw string) (string, error) { return CleanArchivePath(raw) }

func CleanArchivePath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", errors.New("invalid archive entry path")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", errors.New("control character in archive entry path")
		}
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("absolute archive entry path %q forbidden", raw)
	}
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return "", fmt.Errorf("drive-prefixed archive entry path %q forbidden", raw)
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", fmt.Errorf("%w: path traversal entry %q forbidden", ErrArchivePathTraversal, raw)
	}
	return cleaned, nil
}

// VerifyOptions configures offline cryptographic validation of a .tpbundle archive.
type VerifyOptions struct {
	BundlePath           string
	PublicKeyPath        string
	DataDir              string
	LastIndexSerial      int64
	LastRevocationSerial int64
	Now                  func() time.Time
	LookupEnv            func(string) (string, bool)
}

// VerifyResult reports verified bundle metadata, digests, and extension packages.
type VerifyResult struct {
	Status              string   `json:"status" yaml:"status"`
	BundlePath          string   `json:"bundle_path" yaml:"bundle_path"`
	BundleSHA256        string   `json:"bundle_sha256" yaml:"bundle_sha256"`
	KeyID               string   `json:"key_id" yaml:"key_id"`
	VerifiedEntries     int      `json:"verified_entries" yaml:"verified_entries"`
	ExtensionSlugs      []string `json:"extension_slugs" yaml:"extension_slugs"`
	IndexSerial         int64    `json:"index_serial,omitempty" yaml:"index_serial,omitempty"`
	RevocationSerial    int64    `json:"revocation_serial,omitempty" yaml:"revocation_serial,omitempty"`
	RevocationExpiresAt string   `json:"revocation_expires_at,omitempty" yaml:"revocation_expires_at,omitempty"`
}

type VerifiedBundleContents struct {
	Result       *VerifyResult
	Manifest     BundleManifest
	Files        map[string][]byte
	IndexEntries []IndexEntry
	IndexFeed    *VerifiedFeed
	RevEntries   []RevocationEntry
	RevFeed      *VerifiedFeed
}

// VerifyBundle executes strict zero-network signature, digest, .tpkg safety, and feed
// freshness verification on a .tpbundle archive, returning ExitContract (22) on failure.
func VerifyBundle(ctx context.Context, opts VerifyOptions) (*VerifyResult, error) {
	verified, err := ReadVerifiedBundle(ctx, opts)
	if err != nil {
		return nil, err
	}
	return verified.Result, nil
}

func ReadVerifiedBundle(ctx context.Context, opts VerifyOptions) (*VerifiedBundleContents, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundlePath := strings.TrimSpace(opts.BundlePath)
	if bundlePath == "" {
		return nil, validationFail("bundle path is required", nil)
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	pubKey, keyFP, err := ResolveTrustRootKey(opts.PublicKeyPath, opts.DataDir, lookupEnv)
	if err != nil {
		return nil, err
	}

	rawBundle, err := ReadBoundedRegularFile(bundlePath, MaxBundleCompressedBytes)
	if err != nil {
		return nil, contractFail(fmt.Sprintf("failed reading bundle %q", bundlePath), err)
	}
	bundleSHA256 := sha256HexBytes(rawBundle)

	zr, err := zstd.NewReader(bytes.NewReader(rawBundle), zstd.WithDecoderMaxMemory(128<<20))
	if err != nil {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: invalid zstd stream", bundlePath), err)
	}
	defer zr.Close()

	limitedTar := io.LimitReader(zr, MaxBundleUncompressedBytes+1)
	tr := tar.NewReader(limitedTar)
	files := make(map[string][]byte)
	var totalUncompressed int64

	for {
		hdr, herr := tr.Next()
		if errors.Is(herr, io.EOF) {
			break
		}
		if herr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: corrupt tar framing", bundlePath), herr)
		}
		if len(files) >= MaxBundleEntries {
			return nil, contractFail(fmt.Sprintf("bundle exceeds maximum %d entries", MaxBundleEntries), nil)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: prohibited non-regular tar entry (type %d)", hdr.Name, hdr.Typeflag), nil)
		}
		cleanName, cerr := cleanArchivePath(hdr.Name)
		if cerr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: invalid archive path", hdr.Name), cerr)
		}
		if _, dup := files[cleanName]; dup {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: duplicate archive entry", cleanName), nil)
		}
		if hdr.Size < 0 || hdr.Size > MaxBundleEntryBytes {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: entry size %d outside bounds", cleanName, hdr.Size), nil)
		}
		data, rerr := io.ReadAll(io.LimitReader(tr, MaxBundleEntryBytes+1))
		if rerr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: failed reading entry", cleanName), rerr)
		}
		if int64(len(data)) != hdr.Size || int64(len(data)) > MaxBundleEntryBytes {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: truncated or oversized entry", cleanName), nil)
		}
		totalUncompressed += int64(len(data))
		if totalUncompressed > MaxBundleUncompressedBytes {
			return nil, contractFail("bundle exceeds maximum uncompressed size limit", nil)
		}
		if totalUncompressed > minRatioCheckBytes && int64(len(rawBundle)) > 0 && (totalUncompressed/int64(len(rawBundle))) > MaxBundleRatio {
			return nil, contractFail("bundle decompression ratio exceeds bomb guard threshold", nil)
		}
		files[cleanName] = data
	}

	manifestBytes, ok := files[manifestFileName]
	if !ok {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: missing manifest", manifestFileName), nil)
	}
	sigBytes, ok := files[signatureFileName]
	if !ok {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: missing detached signature", signatureFileName), nil)
	}

	var sigDoc BundleSignature
	if err := decodeStrictJSON(sigBytes, &sigDoc); err != nil {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: malformed signature envelope", signatureFileName), err)
	}
	if strings.ToLower(strings.TrimSpace(sigDoc.Algorithm)) != "ed25519" {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: unsupported signature algorithm %q", signatureFileName, sigDoc.Algorithm), nil)
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(sigDoc.KeyID))), []byte(strings.ToLower(keyFP))) != 1 {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: signing key fingerprint %q does not match pinned trust root %q", signatureFileName, sigDoc.KeyID, keyFP), nil)
	}
	sigRaw, err := base64.StdEncoding.DecodeString(sigDoc.Signature)
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: malformed Ed25519 signature bytes", signatureFileName), err)
	}
	signedPayload := append([]byte(bundleSigningDomainPrefix), manifestBytes...)
	if !ed25519.Verify(pubKey, signedPayload, sigRaw) {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: Ed25519 bundle signature verification failed", signatureFileName), nil)
	}

	var manifest BundleManifest
	if err := decodeStrictJSON(manifestBytes, &manifest); err != nil {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: malformed bundle manifest", manifestFileName), err)
	}
	if manifest.SchemaVersion != FormatVersion {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: unsupported schema_version %q", manifestFileName, manifest.SchemaVersion), nil)
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(manifest.KeyID))), []byte(strings.ToLower(keyFP))) != 1 {
		return nil, contractFail(fmt.Sprintf("offending artifact %q: manifest key_id mismatch", manifestFileName), nil)
	}

	expectedPaths := map[string]struct{}{
		manifestFileName:  {},
		signatureFileName: {},
	}
	verifyFileRef := func(ref *ManifestFileRef, expectedName string) error {
		if ref == nil {
			return nil
		}
		if ref.Path != expectedName {
			return contractFail(fmt.Sprintf("offending artifact %q: unexpected manifest reference path", ref.Path), nil)
		}
		raw, exists := files[ref.Path]
		if !exists {
			return contractFail(fmt.Sprintf("offending artifact %q: missing from archive", ref.Path), nil)
		}
		if int64(len(raw)) != ref.SizeBytes || !equalDigestHex(sha256HexBytes(raw), ref.SHA256) {
			return contractFail(fmt.Sprintf("offending artifact %q: sha256 digest mismatch", ref.Path), nil)
		}
		expectedPaths[ref.Path] = struct{}{}
		return nil
	}

	if err := verifyFileRef(manifest.Lockfile, lockfileEntryName); err != nil {
		return nil, err
	}
	if err := verifyFileRef(manifest.IndexFeed, indexEntryName); err != nil {
		return nil, err
	}
	if err := verifyFileRef(manifest.RevocationFeed, revocEntryName); err != nil {
		return nil, err
	}
	if err := verifyFileRef(manifest.TrustRootPub, trustRootName); err != nil {
		return nil, err
	}

	var extByPkg = make(map[string]ArtifactEntry)
	for _, art := range manifest.Artifacts {
		cleanArtPath, cerr := cleanArchivePath(art.Path)
		if cerr != nil || cleanArtPath != art.Path {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: invalid artifact path", art.Path), cerr)
		}
		raw, exists := files[art.Path]
		if !exists {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: missing from archive", art.Path), nil)
		}
		if int64(len(raw)) != art.SizeBytes || !equalDigestHex(sha256HexBytes(raw), art.SHA256) {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: sha256 digest mismatch", art.Path), nil)
		}
		expectedPaths[art.Path] = struct{}{}
		if art.Kind == "extension" {
			tmpStage, serr := os.MkdirTemp("", "tanpopo-verify-tpkg-*")
			if serr != nil {
				return nil, serr
			}
			extracted, xerr := installer.ExtractSafeArchive(bytes.NewReader(raw), tmpStage)
			_ = os.RemoveAll(tmpStage)
			if xerr != nil {
				return nil, contractFail(fmt.Sprintf("offending artifact %q: inner .tpkg failed archive integrity check", art.Path), xerr)
			}
			if !equalDigestHex(extracted.BundleSHA256, art.SHA256) {
				return nil, contractFail(fmt.Sprintf("offending artifact %q: inner .tpkg digest mismatch", art.Path), nil)
			}
			extByPkg[art.PackageID] = art
		}
	}

	// Refuse any unmanifested file inside .tpbundle (fail-closed anti-smuggling).
	for name := range files {
		if _, known := expectedPaths[name]; !known {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: unmanifested entry forbidden inside bundle", name), nil)
		}
	}

	var extSlugs []string
	if manifest.Lockfile != nil {
		lf, lerr := lockfile.ParseBytes(files[lockfileEntryName])
		if lerr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: invalid lockfile", lockfileEntryName), lerr)
		}
		for pkgID, le := range lf.Extensions {
			art, ok := extByPkg[pkgID]
			if !ok {
				return nil, contractFail(fmt.Sprintf("offending artifact %q: extension missing from bundle", pkgID), nil)
			}
			if !equalDigestHex(art.SHA256, le.ArtifactSHA256) || art.Version != le.Version {
				return nil, contractFail(fmt.Sprintf("offending artifact %q: extension does not match tanpopo.lock", art.Path), nil)
			}
			extSlugs = append(extSlugs, pkgID)
		}
		sort.Strings(extSlugs)
	}

	nowFn := time.Now
	if opts.Now != nil {
		nowFn = opts.Now
	}
	now := nowFn().UTC()
	keyring := Keyring{keyFP: pubKey}

	res := &VerifyResult{
		Status:          "VERIFIED",
		BundlePath:      bundlePath,
		BundleSHA256:    bundleSHA256,
		KeyID:           keyFP,
		VerifiedEntries: len(expectedPaths),
		ExtensionSlugs:  extSlugs,
	}

	var idxFeed *VerifiedFeed
	var idxEntries []IndexEntry
	if manifest.IndexFeed != nil {
		var verr error
		idxFeed, verr = VerifyFeed(FeedIndex, files[indexEntryName], keyring, opts.LastIndexSerial, now)
		if verr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: index feed verification failed (%v)", indexEntryName, verr), verr)
		}
		idxEntries, verr = DecodeIndexEntries(idxFeed)
		if verr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: invalid index feed entries", indexEntryName), verr)
		}
		res.IndexSerial = idxFeed.VersionSerial
	}

	var revFeed *VerifiedFeed
	var revEntries []RevocationEntry
	if manifest.RevocationFeed != nil {
		var verr error
		revFeed, verr = VerifyFeed(FeedRevocation, files[revocEntryName], keyring, opts.LastRevocationSerial, now)
		if verr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: revocation feed verification failed (%v)", revocEntryName, verr), verr)
		}
		revEntries, verr = DecodeRevocationEntries(revFeed)
		if verr != nil {
			return nil, contractFail(fmt.Sprintf("offending artifact %q: invalid revocation feed entries", revocEntryName), verr)
		}
		res.RevocationSerial = revFeed.VersionSerial
		res.RevocationExpiresAt = revFeed.ExpiresAt.UTC().Format(time.RFC3339)
	}

	return &VerifiedBundleContents{
		Result:       res,
		Manifest:     manifest,
		Files:        files,
		IndexEntries: idxEntries,
		IndexFeed:    idxFeed,
		RevEntries:   revEntries,
		RevFeed:      revFeed,
	}, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data forbidden")
	}
	return nil
}
