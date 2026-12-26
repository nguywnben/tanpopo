// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tpkg

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// rawTarHeader writes one 512-byte ustar header block.
func rawTarHeader(w io.Writer, name string, size int64, typeflag byte) {
	hdr := make([]byte, 512)
	copy(hdr[0:], name)
	putOctal := func(dst []byte, val int64) {
		s := fmt.Sprintf("%0*o\x00", len(dst)-1, val)
		copy(dst, s)
	}
	putOctal(hdr[100:108], 0o644)
	putOctal(hdr[108:116], 0)
	putOctal(hdr[116:124], 0)
	putOctal(hdr[124:136], size)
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
	_, _ = w.Write(hdr)
}

func rawPad512(w io.Writer, n int64) {
	if rem := n % 512; rem != 0 {
		_, _ = w.Write(make([]byte, 512-rem))
	}
}

func rawWriteEntry(w io.Writer, name string, data []byte, typeflag byte) {
	rawTarHeader(w, name, int64(len(data)), typeflag)
	_, _ = w.Write(data)
	rawPad512(w, int64(len(data)))
}

func paxRecord(key, val string) []byte {
	body := key + "=" + val + "\n"
	length := len(body) + 1
	for {
		s := strconv.Itoa(length) + " " + body
		if len(s) == length {
			return []byte(s)
		}
		length = len(s)
	}
}

// SA re-audit regression: PAX header flood (consumed inside
// tar.Reader.Next, never returned as entries) must hit the
// decompressed-stream quota instead of being accepted.
func TestPAXHeaderFloodQuota(t *testing.T) {
	res, err := PackFS(fixtureFS([]byte{0x00, 0x61}, "hi\n"), ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	var buf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	gw.Header.ModTime = time.Unix(0, 0).UTC()
	gw.Header.OS = 255
	rawWriteEntry(gw, ManifestFileName, res.ManifestJCS, tarTypeReg)
	record := paxRecord("path", "dist/adapter.wasm")
	for i := 0; i < 140000; i++ {
		rawWriteEntry(gw, "PaxHeaders.0/x", record, 'x')
	}
	for _, f := range res.Files {
		rawWriteEntry(gw, f.Path, f.Data, tarTypeReg)
	}
	_, _ = gw.Write(make([]byte, 1024))
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	_, verr := VerifyArchive(bytes.NewReader(buf.Bytes()), VerifyOptions{})
	if verr == nil {
		t.Fatalf("expected PAX flood quota rejection")
	}
	if !strings.Contains(verr.Error(), ErrArchiveQuotaExceeded.Error()) {
		t.Fatalf("expected quota error, got %v", verr)
	}
}

const tarTypeReg = '0'

// Boundary: a 256-file tree (manifest files[] max) packs and
// verifies (manifest tar entry + 256 files = 257 entries).
func TestEntryCapBoundary256Files(t *testing.T) {
	fsys := fstestMapFull()
	res, err := PackFS(fsys, ".", testMeta(), nil)
	if err != nil {
		t.Fatalf("pack 256 files: %v", err)
	}
	if len(res.Manifest.Files) != 256 {
		t.Fatalf("expected 256 manifest files, got %d", len(res.Manifest.Files))
	}
	if _, verr := VerifyArchive(bytes.NewReader(res.ArchiveBytes), VerifyOptions{}); verr != nil {
		t.Fatalf("256-file archive should verify: %v", verr)
	}
}

func fstestMapFull() fstest.MapFS {
	m := fstest.MapFS{
		"manifest.yaml": {Data: []byte("apiVersion: x\n")},
	}
	for i := 0; i < 255; i++ {
		m[fmt.Sprintf("dist/f%03d.wasm", i)] = &fstest.MapFile{Data: []byte{0x00, 0x61}}
	}
	return m
}
