// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// maxDecompressedStreamBytes bounds the whole decompressed tar
// stream (payload + headers + padding + trailer). Go tar Reader
// consumes PAX/GNU-longname blocks inside Next() without
// returning them, so entry/payload accounting alone misses
// header floods; metering the decompressed stream closes that.
const maxDecompressedStreamBytes = MaxTotalUncompressedBytes + (MaxEntries+1)*2048 + 64*1024

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TrustedKey binds an enrolled public key to its authorized role.
type TrustedKey struct {
	Role      string
	PublicKey ed25519.PublicKey
}

// VerifyOptions controls signature policy for VerifyArchive.
type VerifyOptions struct {
	// SkipSignatureVerification verifies tree integrity only and
	// reports signatures as unverified. Extraction layers that
	// verify provenance separately (installer stage flow) use it;
	// standalone verifiers (CLI) must not.
	SkipSignatureVerification bool
	// TrustedKeys enrolls verification keys by key_id. A signature
	// verifies only when an enrolled key with the signature's role
	// validates it. Signatures with no enrolled key fail closed.
	TrustedKeys map[string]TrustedKey
	// RequireSignature rejects unsigned envelopes (signatures==[]).
	RequireSignature bool
}

// SignatureVerdict reports one envelope signature outcome.
type SignatureVerdict struct {
	KeyID          string
	Role           string
	Verified       bool
	KeyFingerprint string
}

// VerifiedArchive is the fully verified in-memory package.
type VerifiedArchive struct {
	Manifest         *Manifest
	TreeMerkleSHA256 string
	Files            []FileEntry
	TotalBytes       int64
	Signatures       []SignatureVerdict
	Unsigned         bool
}

// HasVerifiedRole reports whether any signature verified under role.
func (v *VerifiedArchive) HasVerifiedRole(role string) bool {
	for _, s := range v.Signatures {
		if s.Verified && s.Role == role {
			return true
		}
	}
	return false
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// VerifyArchive performs bounded pre-extraction verification:
// entry 0 must be manifest.sig.jcs.json (<=128 KiB), the tree
// root is recomputed over the unsigned payload, every remaining
// entry must match its declared canonical hash/size, and quota
// fences (32 MiB compressed, 64 MiB uncompressed, 25:1 ratio)
// fail before any caller writes bytes to disk.
func VerifyArchive(r io.Reader, opts VerifyOptions) (*VerifiedArchive, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil archive reader", ErrMerkleOrSignatureInvalid)
	}
	counter := &countingReader{r: io.LimitReader(r, MaxCompressedArchiveBytes+1)}
	gz, err := gzip.NewReader(counter)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid gzip header: %v", ErrMerkleOrSignatureInvalid, err)
	}
	gz.Multistream(false)
	defer func() { _ = gz.Close() }()

	meter := &countingReader{r: io.LimitReader(gz, maxDecompressedStreamBytes+1)}
	tr := tar.NewReader(meter)
	hdr0, err := tr.Next()
	if meter.n > maxDecompressedStreamBytes {
		return nil, fmt.Errorf("%w: decompressed tar stream exceeds %d byte cap", ErrArchiveQuotaExceeded, maxDecompressedStreamBytes)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: missing manifest.sig.jcs.json at entry 0: %v", ErrMerkleOrSignatureInvalid, err)
	}
	if hdr0.Typeflag != tar.TypeReg || hdr0.Name != ManifestFileName {
		return nil, fmt.Errorf("%w: manifest.sig.jcs.json must be tar entry 0 (got %q type=%q)", ErrMerkleOrSignatureInvalid, hdr0.Name, string(hdr0.Typeflag))
	}
	if hdr0.Size < 0 || hdr0.Size > MaxManifestBytes {
		return nil, fmt.Errorf("%w: manifest.sig.jcs.json size %d exceeds %d", ErrArchiveQuotaExceeded, hdr0.Size, MaxManifestBytes)
	}
	manifestRaw, err := io.ReadAll(io.LimitReader(tr, MaxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read manifest entry 0: %v", ErrMerkleOrSignatureInvalid, err)
	}
	if int64(len(manifestRaw)) != hdr0.Size {
		return nil, fmt.Errorf("%w: manifest entry truncated", ErrMerkleOrSignatureInvalid)
	}
	manifest, err := ParseManifest(manifestRaw)
	if err != nil {
		return nil, err
	}
	computed, err := manifest.ComputeTreeMerkleSHA256()
	if err != nil {
		return nil, fmt.Errorf("%w: recompute tree: %v", ErrMerkleOrSignatureInvalid, err)
	}
	if subtle.ConstantTimeCompare([]byte(computed), []byte(manifest.TreeMerkleSHA256)) != 1 {
		return nil, fmt.Errorf("%w: tree_merkle_sha256 mismatch computed=%s declared=%s", ErrMerkleOrSignatureInvalid, computed, manifest.TreeMerkleSHA256)
	}
	sigVerdicts, unsigned, err := verifySignatures(manifest, opts)
	if err != nil {
		return nil, err
	}

	declared := make(map[string]ManifestFileEntry, len(manifest.Files))
	for _, f := range manifest.Files {
		declared[f.Path] = f
	}
	seen := map[string]bool{}
	seenDirs := map[string]bool{}
	entryCount := 1 // manifest.sig.jcs.json at index 0
	var files []FileEntry
	var total int64      // raw transport bytes streamed
	var canonTotal int64 // canonical bytes (manifest accounting)
	buf := make([]byte, 32*1024)
	for {
		hdr, err := tr.Next()
		if meter.n > maxDecompressedStreamBytes {
			return nil, fmt.Errorf("%w: decompressed tar stream exceeds %d byte cap", ErrArchiveQuotaExceeded, maxDecompressedStreamBytes)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: corrupt tar stream: %v", ErrMerkleOrSignatureInvalid, err)
		}
		if counter.n > MaxCompressedArchiveBytes {
			return nil, fmt.Errorf("%w: compressed archive exceeds %d byte cap", ErrArchiveQuotaExceeded, MaxCompressedArchiveBytes)
		}
		// Every tar entry (dirs included) counts against the entry
		// cap: directory floods must not bypass bomb fences. Cap
		// is MaxEntries files + the manifest entry, matching the
		// manifest files[] bound.
		entryCount++
		if entryCount > MaxEntries+1 {
			return nil, fmt.Errorf("%w: tar entries exceed %d cap", ErrArchiveQuotaExceeded, MaxEntries+1)
		}
		name := strings.ReplaceAll(hdr.Name, "\\", "/")
		if hdr.Typeflag == tar.TypeDir {
			dir := strings.TrimSuffix(name, "/")
			if seenDirs[dir] {
				return nil, fmt.Errorf("%w: duplicate directory entry %q", ErrMerkleOrSignatureInvalid, hdr.Name)
			}
			seenDirs[dir] = true
			if !isDeclaredParent(dir, declared) {
				return nil, fmt.Errorf("%w: undeclared directory entry %q", ErrMerkleOrSignatureInvalid, hdr.Name)
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: prohibited non-regular entry %q type=%q", ErrMerkleOrSignatureInvalid, hdr.Name, string(hdr.Typeflag))
		}
		decl, ok := declared[name]
		if !ok {
			return nil, fmt.Errorf("%w: undeclared file %q smuggled in archive", ErrMerkleOrSignatureInvalid, name)
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: duplicate file %q", ErrMerkleOrSignatureInvalid, name)
		}
		seen[name] = true
		if hdr.Size < 0 || hdr.Size > MaxTotalUncompressedBytes {
			return nil, fmt.Errorf("%w: %q size out of bounds", ErrArchiveQuotaExceeded, name)
		}
		var rawBuf bytes.Buffer
		remaining := MaxTotalUncompressedBytes - total
		readLimit := remaining + 1
		if decl.Mode == ModeBinaryVerbatim {
			// Verbatim size is fixed by the manifest: streaming
			// past declared+1 is a quota breach (CTV-TPKG-03),
			// never a partial accept.
			if decl.SizeBytes+1 < readLimit {
				readLimit = decl.SizeBytes + 1
			}
		}
		written, rerr := io.CopyBuffer(&rawBuf, io.LimitReader(tr, readLimit), buf)
		if rerr != nil {
			return nil, fmt.Errorf("%w: read %q: %v", ErrMerkleOrSignatureInvalid, name, rerr)
		}
		if decl.Mode == ModeBinaryVerbatim && written > decl.SizeBytes {
			return nil, fmt.Errorf("%w: %q streamed %d bytes exceeds declared %d", ErrArchiveQuotaExceeded, name, written, decl.SizeBytes)
		}
		if written != hdr.Size {
			return nil, fmt.Errorf("%w: %q truncated (read %d of %d)", ErrMerkleOrSignatureInvalid, name, written, hdr.Size)
		}
		total += written
		if total > MaxTotalUncompressedBytes {
			return nil, fmt.Errorf("%w: uncompressed total exceeds %d", ErrArchiveQuotaExceeded, MaxTotalUncompressedBytes)
		}
		if total > 131072 && counter.n > 0 && total > counter.n*MaxCompressionRatio {
			return nil, fmt.Errorf("%w: compression ratio exceeds %d:1", ErrArchiveQuotaExceeded, MaxCompressionRatio)
		}
		entry, cerr := CanonicalizeFile(name, decl.Mode, rawBuf.Bytes())
		if cerr != nil {
			return nil, cerr
		}
		if entry.Size != decl.SizeBytes || subtle.ConstantTimeCompare([]byte(entry.SHA256), []byte(decl.SHA256)) != 1 {
			return nil, fmt.Errorf("%w: %q canonical hash/size mismatch (computed %s/%d declared %s/%d)", ErrMerkleOrSignatureInvalid, name, entry.SHA256, entry.Size, decl.SHA256, decl.SizeBytes)
		}
		canonTotal += entry.Size
		files = append(files, entry)
	}
	for _, f := range manifest.Files {
		if !seen[f.Path] {
			return nil, fmt.Errorf("%w: declared file %q missing at EOF", ErrMerkleOrSignatureInvalid, f.Path)
		}
	}
	if meter.n > maxDecompressedStreamBytes {
		return nil, fmt.Errorf("%w: decompressed tar stream exceeds %d byte cap", ErrArchiveQuotaExceeded, maxDecompressedStreamBytes)
	}
	if total > 131072 && counter.n > 0 && total > counter.n*MaxCompressionRatio {
		return nil, fmt.Errorf("%w: compression ratio exceeds %d:1", ErrArchiveQuotaExceeded, MaxCompressionRatio)
	}
	if canonTotal != manifest.TotalUncompressedBytes {
		return nil, fmt.Errorf("%w: canonical total %d != manifest total %d", ErrMerkleOrSignatureInvalid, canonTotal, manifest.TotalUncompressedBytes)
	}
	return &VerifiedArchive{
		Manifest: manifest, TreeMerkleSHA256: manifest.TreeMerkleSHA256,
		Files: files, TotalBytes: canonTotal, Signatures: sigVerdicts, Unsigned: unsigned,
	}, nil
}

func isDeclaredParent(dir string, declared map[string]ManifestFileEntry) bool {
	if dir == "." || dir == "" {
		return true
	}
	prefix := dir + "/"
	for p := range declared {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func verifySignatures(m *Manifest, opts VerifyOptions) ([]SignatureVerdict, bool, error) {
	if opts.SkipSignatureVerification && len(m.Signatures) > 0 {
		verdicts := make([]SignatureVerdict, 0, len(m.Signatures))
		for _, s := range m.Signatures {
			verdicts = append(verdicts, SignatureVerdict{KeyID: s.KeyID, Role: s.Role, Verified: false})
		}
		return verdicts, false, nil
	}
	if len(m.Signatures) == 0 {
		if opts.RequireSignature {
			return nil, true, fmt.Errorf("%w: unsigned package rejected (signature required)", ErrMerkleOrSignatureInvalid)
		}
		return nil, true, nil
	}
	var verdicts []SignatureVerdict
	for _, s := range m.Signatures {
		raw, derr := base64.StdEncoding.DecodeString(s.SigBase64)
		if derr != nil || len(raw) != ed25519.SignatureSize {
			return nil, false, fmt.Errorf("%w: signature by %q malformed", ErrMerkleOrSignatureInvalid, s.KeyID)
		}
		input := SigningInput(m.TreeMerkleSHA256, s.Role, s.KeyID, s.SignedAtUTC)
		// Binding: the signature verifies only under the key
		// enrolled for its exact key_id with a matching role.
		tk, enrolled := opts.TrustedKeys[s.KeyID]
		if !enrolled || tk.Role != s.Role || len(tk.PublicKey) != ed25519.PublicKeySize || !ed25519.Verify(tk.PublicKey, input, raw) {
			return nil, false, fmt.Errorf("%w: signature by %q (role %s) failed trusted-key verification", ErrMerkleOrSignatureInvalid, s.KeyID, s.Role)
		}
		sum := sha256.Sum256(tk.PublicKey)
		fingerprint := hex.EncodeToString(sum[:])
		verdicts = append(verdicts, SignatureVerdict{KeyID: s.KeyID, Role: s.Role, Verified: true, KeyFingerprint: fingerprint})
	}
	if isReservedTanpopoPackage(m.PackageID) {
		hasRoot := false
		for _, v := range verdicts {
			if v.Role == RoleOfficialRoot {
				hasRoot = true
			}
		}
		if !hasRoot {
			return nil, false, fmt.Errorf("%w: @tanpopo/* package requires verified OFFICIAL_ROOT signature", ErrMerkleOrSignatureInvalid)
		}
	}
	return verdicts, false, nil
}
