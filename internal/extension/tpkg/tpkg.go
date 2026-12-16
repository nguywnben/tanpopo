// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package tpkg is the unified canonical .tpkg packer/verifier
// (ADR-CAND-04, FEAT-108): one deterministic RFC 8785 JCS
// file-tree Merkle manifest (manifest.sig.jcs.json, tar index 0)
// shared by builtin.NewCatalog and `tanpopo plugin pack`, with
// TEXT_UTF8_LF vs BINARY_VERBATIM content classes and a bounded
// pre-extraction verifier (0 bytes to disk before full tree
// verification). The tree root, not outer .tar.gz bytes, is the
// cross-transport cryptographic identity (FND-003/RR-001).
package tpkg

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Canonical .tpkg limits (ADR-CAND-04 §4.3, DOC-06 §3.2).
const (
	MaxCompressedArchiveBytes = 32 << 20 // 32 MiB transport cap
	MaxTotalUncompressedBytes = 64 << 20 // 64 MiB payload cap
	MaxManifestBytes          = 128 << 10
	MaxEntries                = 256
	MaxPathBytes              = 240
	MaxCompressionRatio       = 25
	ManifestFileName          = "manifest.sig.jcs.json"
	EnvelopeVersionV1         = "tanpopo.tpkg.manifest.v1"
	EnvelopeVersionV11        = "tanpopo.tpkg.manifest.v1.1"
	TreeDomainPrefix          = "tanpopo:tpkg-tree:v1\x00"
	SignatureDomainPrefix     = "tanpopo:tpkg-sig:v1\x00"
	defaultMaxMemoryPages     = 256
	defaultMaxCallTimeoutMs   = 50000
)

// Content classes for MerkleFileEntry.mode.
const (
	ModeTextUTF8LF     = "TEXT_UTF8_LF"
	ModeBinaryVerbatim = "BINARY_VERBATIM"
)

// Signature roles (tpkg-merkle-manifest schema).
const (
	RoleOfficialRoot      = "OFFICIAL_ROOT"
	RoleVerifiedPublisher = "VERIFIED_PUBLISHER"
	RoleEnterpriseSigner  = "ENTERPRISE_SIGNER"
)

// Canonical errors owned by TP-IMP-0054.
var (
	ErrMerkleOrSignatureInvalid = errors.New("tpkg_merkle_or_signature_invalid")
	ErrArchiveQuotaExceeded     = errors.New("archive_quota_exceeded")
)

var (
	safePathRe   = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	sha256HexRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	excludedDirs = map[string]bool{".git": true, "src": true, "node_modules": true, "target": true}
	textSuffixes = []string{".yaml", ".yml", ".json", ".md"}
)

// FileEntry is one canonical tree file with normalized content.
type FileEntry struct {
	Path   string
	Mode   string
	Data   []byte // canonical bytes (LF-normalized for TEXT, verbatim for BINARY)
	Size   int64
	SHA256 string
}

// SecretSlotMeta mirrors the envelope permissions.secret_slots entries.
type SecretSlotMeta struct {
	SlotName          string
	TargetLocation    string // HEADER | QUERY_PARAM | HOST_CRYPTO_SIGN
	HeaderOrParamName string
}

// PackageMeta carries envelope fields populated by pack callers from
// the validated extension manifest.
type PackageMeta struct {
	EnvelopeVersion   string // empty -> EnvelopeVersionV1
	PackageID         string
	Version           string
	Category          string // 12-category enum (REC-02B-04)
	ExecutionTier     string // TIER_1_DECLARATIVE | TIER_2_WASM | TIER_3_SIDECAR
	SDKProfile        string // optional
	ABIVersion        string // "1.0" | "1.1"
	MinGatewayVersion string
	License           string
	AllowedHosts      []string
	SecretSlots       []SecretSlotMeta
	MaxMemoryPages    int // 0 -> default 256 (16 MiB)
	MaxCallTimeoutMs  int // 0 -> default 50000
}

// Signer produces one Ed25519 envelope signature.
type Signer struct {
	KeyID       string
	Role        string
	Key         ed25519.PrivateKey
	SignedAtUTC string // RFC3339 UTC, bound into the signing input
}

// ManifestFileEntry is the serialized files[] element.
type ManifestFileEntry struct {
	Path      string `json:"path"`
	Mode      string `json:"mode"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

// ManifestSignature is the serialized signatures[] element.
type ManifestSignature struct {
	KeyID       string `json:"key_id"`
	Role        string `json:"role"`
	Alg         string `json:"alg"`
	SignedAtUTC string `json:"signed_at_utc"`
	SigBase64   string `json:"sig_base64"`
}

// Manifest is the parsed manifest.sig.jcs.json envelope.
type Manifest struct {
	EnvelopeVersion        string              `json:"envelope_version"`
	PackageID              string              `json:"package_id"`
	Version                string              `json:"version"`
	Category               string              `json:"category"`
	ExecutionTier          string              `json:"execution_tier"`
	SDKProfile             string              `json:"sdk_profile,omitempty"`
	ABIVersion             string              `json:"abi_version"`
	MinGatewayVersion      string              `json:"min_gateway_version"`
	License                string              `json:"license"`
	Files                  []ManifestFileEntry `json:"files"`
	TotalUncompressedBytes int64               `json:"total_uncompressed_bytes"`
	AllowedHosts           []string            `json:"-"`
	SecretSlots            []SecretSlotMeta    `json:"-"`
	MaxMemoryPages         int                 `json:"-"`
	MaxCallTimeoutMs       int                 `json:"-"`
	TreeMerkleSHA256       string              `json:"tree_merkle_sha256"`
	Signatures             []ManifestSignature `json:"signatures"`
}

// CollectCanonicalTree walks root in fsys, applies the single
// distributable allowlist (ADR-CAND-04 §4.1), canonicalizes content
// per class, and returns files sorted bytewise by path. Backslash
// separators are normalized to '/' before classification so Windows
// workspace fixtures collect identically to POSIX trees.
func CollectCanonicalTree(fsys fs.FS, root string) ([]FileEntry, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: nil filesystem", ErrMerkleOrSignatureInvalid)
	}
	root = strings.Trim(strings.ReplaceAll(root, "\\", "/"), "/")
	if root == "" {
		root = "."
	}
	var files []FileEntry
	seenLower := map[string]string{}
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := p
		if root != "." {
			rel = strings.TrimPrefix(p, root+"/")
		}
		rel = strings.ReplaceAll(rel, "\\", "/")
		if rel == "." || rel == "" {
			return nil
		}
		if d.IsDir() {
			first := strings.Split(rel, "/")[0]
			if excludedDirs[first] {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("%w: non-regular file %q prohibited in .tpkg tree", ErrMerkleOrSignatureInvalid, rel)
		}
		mode, ok := AllowlistMode(rel)
		if !ok {
			return nil
		}
		data, rerr := fs.ReadFile(fsys, p)
		if rerr != nil {
			return rerr
		}
		entry, cerr := CanonicalizeFile(rel, mode, data)
		if cerr != nil {
			return cerr
		}
		files = append(files, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := validateTreePaths(files); err != nil {
		return nil, err
	}
	_ = seenLower
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func validateTreePaths(files []FileEntry) error {
	if len(files) == 0 {
		return fmt.Errorf("%w: canonical tree is empty (manifest.yaml required)", ErrMerkleOrSignatureInvalid)
	}
	if len(files) > MaxEntries {
		return fmt.Errorf("%w: %d files exceed %d entry limit", ErrArchiveQuotaExceeded, len(files), MaxEntries)
	}
	seenLower := map[string]string{}
	var total int64
	hasManifest := false
	for _, f := range files {
		if err := ValidateManifestPath(f.Path); err != nil {
			return err
		}
		lower := strings.ToLower(f.Path)
		if prev, dup := seenLower[lower]; dup {
			return fmt.Errorf("%w: case-colliding paths %q and %q", ErrMerkleOrSignatureInvalid, prev, f.Path)
		}
		seenLower[lower] = f.Path
		total += f.Size
		if f.Path == "manifest.yaml" || f.Path == "manifest.yml" {
			hasManifest = true
		}
	}
	if total > MaxTotalUncompressedBytes {
		return fmt.Errorf("%w: total %d exceeds %d byte cap", ErrArchiveQuotaExceeded, total, MaxTotalUncompressedBytes)
	}
	if !hasManifest {
		return fmt.Errorf("%w: manifest.yaml missing from canonical tree", ErrMerkleOrSignatureInvalid)
	}
	return nil
}

// AllowlistMode reports the content class for a distributable path,
// or ok=false when the path is excluded from .tpkg packages.
func AllowlistMode(relSlash string) (string, bool) {
	rel := strings.ReplaceAll(relSlash, "\\", "/")
	if rel == ManifestFileName {
		return "", false
	}
	switch rel {
	case "manifest.yaml", "manifest.yml", "README.md", "CHANGELOG.md", "LICENSE", "NOTICE":
		return ModeTextUTF8LF, true
	case "plugin.wasm":
		return ModeBinaryVerbatim, true
	}
	dir, base := path.Split(rel)
	dir = strings.TrimSuffix(dir, "/")
	lowerBase := strings.ToLower(base)
	switch dir {
	case "dist":
		if strings.HasSuffix(lowerBase, ".wasm") {
			return ModeBinaryVerbatim, true
		}
	case "declarative":
		if hasAnySuffix(lowerBase, ".yaml", ".yml", ".json") {
			return ModeTextUTF8LF, true
		}
	case "ui", "locales", "schemas":
		if strings.HasSuffix(lowerBase, ".json") {
			return ModeTextUTF8LF, true
		}
	}
	return "", false
}

func hasAnySuffix(s string, suffixes ...string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

// ValidateManifestPath enforces the MerkleFileEntry.path contract:
// safe relative POSIX path, no dot segments, no '//', <=240 bytes.
func ValidateManifestPath(p string) error {
	if p == "" || len(p) > MaxPathBytes {
		return fmt.Errorf("%w: path %q length out of bounds", ErrMerkleOrSignatureInvalid, p)
	}
	if strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || strings.Contains(p, "//") {
		return fmt.Errorf("%w: unsafe path %q", ErrMerkleOrSignatureInvalid, p)
	}
	if !safePathRe.MatchString(p) {
		return fmt.Errorf("%w: path %q fails safe-path pattern", ErrMerkleOrSignatureInvalid, p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." || seg == "" {
			return fmt.Errorf("%w: path %q contains dot/empty segment", ErrMerkleOrSignatureInvalid, p)
		}
	}
	if _, ok := AllowlistMode(p); !ok {
		return fmt.Errorf("%w: path %q is not in the distributable allowlist", ErrMerkleOrSignatureInvalid, p)
	}
	return nil
}

// CanonicalizeFile applies the per-class content rules and hashes
// the canonical bytes.
func CanonicalizeFile(relPath, mode string, raw []byte) (FileEntry, error) {
	rel := strings.ReplaceAll(relPath, "\\", "/")
	var canon []byte
	switch mode {
	case ModeTextUTF8LF:
		out, err := CanonicalizeTextLF(raw)
		if err != nil {
			return FileEntry{}, fmt.Errorf("%w: %s: %v", ErrMerkleOrSignatureInvalid, rel, err)
		}
		canon = out
	case ModeBinaryVerbatim:
		canon = append([]byte(nil), raw...)
	default:
		return FileEntry{}, fmt.Errorf("%w: %s: unknown mode %q", ErrMerkleOrSignatureInvalid, rel, mode)
	}
	sum := sha256.Sum256(canon)
	return FileEntry{Path: rel, Mode: mode, Data: canon, Size: int64(len(canon)), SHA256: hex.EncodeToString(sum[:])}, nil
}

// CanonicalizeTextLF strips an optional UTF-8 BOM, converts
// CRLF -> LF (rejecting bare CR and invalid UTF-8), and ensures a
// single trailing LF.
func CanonicalizeTextLF(raw []byte) ([]byte, error) {
	b := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(b) {
		return nil, errors.New("invalid UTF-8 in TEXT_UTF8_LF file")
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	if strings.ContainsRune(s, '\r') {
		return nil, errors.New("bare CR forbidden in TEXT_UTF8_LF file")
	}
	s = strings.TrimRight(s, "\n") + "\n"
	return []byte(s), nil
}

// ClassModeForPath classifies a declared archive path by suffix.
func ClassModeForPath(relSlash string) (string, bool) {
	rel := strings.ReplaceAll(relSlash, "\\", "/")
	lower := strings.ToLower(rel)
	if strings.HasSuffix(lower, ".wasm") || strings.HasSuffix(lower, ".bin") {
		return ModeBinaryVerbatim, true
	}
	base := path.Base(lower)
	if hasAnySuffix(lower, textSuffixes...) || base == "license" || base == "notice" {
		return ModeTextUTF8LF, true
	}
	return "", false
}
