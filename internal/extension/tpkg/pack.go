// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"sort"
	"time"
)

// PackResult is the outcome of packing a canonical tree.
type PackResult struct {
	Manifest      *Manifest
	ManifestJCS   []byte
	ArchiveBytes  []byte
	ArchiveSHA256 string
	Files         []FileEntry
}

// PackTree builds the signed envelope for files and writes the
// deterministic .tar.gz transport: manifest.sig.jcs.json at index
// 0, then payload files in bytewise path order with epoch-0
// timestamps. Transport bytes are cache-validated only; the tree
// root is the cryptographic identity.
func PackTree(files []FileEntry, meta PackageMeta, signers []Signer) (*PackResult, error) {
	manifest, err := BuildManifest(files, meta, signers)
	if err != nil {
		return nil, err
	}
	jcsBytes, err := manifest.MarshalJCS()
	if err != nil {
		return nil, err
	}
	sorted := append([]FileEntry(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })

	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gw.Header.ModTime = time.Unix(0, 0).UTC()
	gw.Header.OS = 255
	tw := tar.NewWriter(gw)
	epoch := time.Unix(0, 0).UTC()
	writeEntry := func(name string, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR, Uid: 0, Gid: 0}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := writeEntry(ManifestFileName, jcsBytes); err != nil {
		return nil, err
	}
	for _, f := range sorted {
		if err := writeEntry(f.Path, f.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	archive := buf.Bytes()
	sum := sha256Hex(archive)
	return &PackResult{Manifest: manifest, ManifestJCS: jcsBytes, ArchiveBytes: archive, ArchiveSHA256: sum, Files: sorted}, nil
}

// PackFS collects the canonical tree from fsys/root and packs it.
func PackFS(fsys fs.FS, root string, meta PackageMeta, signers []Signer) (*PackResult, error) {
	files, err := CollectCanonicalTree(fsys, root)
	if err != nil {
		return nil, err
	}
	return PackTree(files, meta, signers)
}
