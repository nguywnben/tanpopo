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

// packWithManifest writes files under an existing manifest (used to
// simulate tampered/bomb payloads against a declared tree).
func packWithManifest(files []FileEntry, m *Manifest) ([]byte, error) {
	jcsBytes, err := m.MarshalJCS()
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
	write := func(name string, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := write(ManifestFileName, jcsBytes); err != nil {
		return nil, err
	}
	for _, f := range sorted {
		if err := write(f.Path, f.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func packWithoutManifest(fsys fs.FS) ([]byte, error) {
	files, err := CollectCanonicalTree(fsys, ".")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gw.Header.ModTime = time.Unix(0, 0).UTC()
	gw.Header.OS = 255
	tw := tar.NewWriter(gw)
	epoch := time.Unix(0, 0).UTC()
	for _, f := range files {
		hdr := &tar.Header{Name: f.Path, Mode: 0o644, Size: int64(len(f.Data)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
