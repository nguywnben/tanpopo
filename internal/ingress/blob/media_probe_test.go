// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package blob_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/blob"
)

func makePDF(pages int) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.7\n")
	b.WriteString("1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	b.WriteString("2 0 obj << /Type /Pages /Kids [")
	for i := 0; i < pages; i++ {
		b.WriteString("3 0 R ")
	}
	b.WriteString("] /Count ")
	b.WriteString(strings.Repeat("x", 0))
	b.WriteString(itoa(pages))
	b.WriteString(" >> endobj\n")
	for i := 0; i < pages; i++ {
		b.WriteString("3 0 obj << /Type /Page /Contents <</Length 4>> >> endobj\n")
	}
	b.WriteString("trailer << /Root 1 0 R >>\n%%EOF\n")
	return []byte(b.String())
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var digits []byte
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

func TestCountPDFPagesMarkers(t *testing.T) {
	for _, n := range []int{1, 3, 12} {
		got, err := blob.CountPDFPagesBytes(makePDF(n))
		if err != nil {
			t.Fatalf("pages=%d err=%v", n, err)
		}
		if got != int64(n) {
			t.Fatalf("pages=%d got %d", n, got)
		}
	}
	// 500-page document (AC-129-02 shape) counts exactly.
	got, err := blob.CountPDFPagesBytes(makePDF(500))
	if err != nil || got != 500 {
		t.Fatalf("500-page got=%d err=%v", got, err)
	}
}

func TestCountPDFPagesRejectsNonPDFAndEncrypted(t *testing.T) {
	if _, err := blob.CountPDFPagesBytes([]byte("not a pdf at all")); err == nil {
		t.Fatal("non-PDF must fail")
	}
	enc := append(makePDF(2), []byte("\ntrailer << /Encrypt 9 0 R >>")...)
	if _, err := blob.CountPDFPagesBytes(enc); err == nil {
		t.Fatal("encrypted PDF must fail closed")
	}
	empty := []byte("%PDF-1.7\ntrailer <<>> %%EOF")
	if _, err := blob.CountPDFPagesBytes(empty); err == nil {
		t.Fatal("pageless PDF must fail")
	}
}

func TestCountPDFPagesCountFallback(t *testing.T) {
	// Object-stream-shaped input: no /Type/Page markers, only /Count.
	data := []byte("%PDF-1.7\n2 0 obj << /Type /Pages /Count 42 >> endobj\n%%EOF")
	got, err := blob.CountPDFPagesBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if got != 42 {
		t.Fatalf("fallback count = %d, want 42", got)
	}
}

func TestImageDimensionsProbes(t *testing.T) {
	// PNG 1024x1024 IHDR header.
	png := make([]byte, 24)
	copy(png, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(png[8:12], 13)
	copy(png[12:16], "IHDR")
	binary.BigEndian.PutUint32(png[16:20], 1024)
	binary.BigEndian.PutUint32(png[20:24], 768)
	w, h, ok := blob.ImageDimensions(png)
	if !ok || w != 1024 || h != 768 {
		t.Fatalf("png dims = %dx%d ok=%v", w, h, ok)
	}
	// GIF 320x200.
	gif := make([]byte, 10)
	copy(gif, "GIF89a")
	binary.LittleEndian.PutUint16(gif[6:8], 320)
	binary.LittleEndian.PutUint16(gif[8:10], 200)
	w, h, ok = blob.ImageDimensions(gif)
	if !ok || w != 320 || h != 200 {
		t.Fatalf("gif dims = %dx%d ok=%v", w, h, ok)
	}
	// JPEG SOF0 640x480 after a DQT segment.
	var jpg []byte
	jpg = append(jpg, 0xff, 0xd8)
	jpg = append(jpg, 0xff, 0xdb, 0x00, 0x04, 0x00, 0x01) // DQT len 4
	jpg = append(jpg, 0xff, 0xc0, 0x00, 0x11, 0x08)       // SOF0 len 17, precision 8
	jpg = append(jpg, 0x01, 0xe0)                         // height 480
	jpg = append(jpg, 0x02, 0x80)                         // width 640
	jpg = append(jpg, make([]byte, 8)...)
	w, h, ok = blob.ImageDimensions(jpg)
	if !ok || w != 640 || h != 480 {
		t.Fatalf("jpeg dims = %dx%d ok=%v", w, h, ok)
	}
	if _, _, ok := blob.ImageDimensions([]byte("not an image")); ok {
		t.Fatal("garbage must not probe")
	}
}

func makeWAV(sampleRate, channels, bits, millis int) []byte {
	byteRate := sampleRate * channels * bits / 8
	dataBytes := byteRate * millis / 1000
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataBytes))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(byteRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels*bits/8))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(bits))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataBytes))
	buf.Write(make([]byte, dataBytes))
	return buf.Bytes()
}

func TestWAVDurationMillisFromHeaders(t *testing.T) {
	data := makeWAV(8000, 1, 16, 900_000)
	ms, ok := blob.WAVDurationMillis(bytes.NewReader(data), int64(len(data)))
	if !ok || ms != 900_000 {
		t.Fatalf("wav 900s = %d ok=%v", ms, ok)
	}
	data = makeWAV(44100, 2, 16, 2500)
	ms, ok = blob.WAVDurationMillis(bytes.NewReader(data), int64(len(data)))
	if !ok || ms != 2500 {
		t.Fatalf("wav 2.5s = %d ok=%v", ms, ok)
	}
	if _, ok := blob.WAVDurationMillis(bytes.NewReader([]byte("RIFFxxxxWAVEfmt ")), 16); ok {
		t.Fatal("truncated wav must not probe")
	}
}

func TestFetchBoundedRemoteDocumentDisabledByDefault(t *testing.T) {
	_, _, err := blob.FetchBoundedRemoteDocument(context.Background(), "http://169.254.169.254/latest/meta-data/", blob.RemoteMediaPolicy{}, 1<<20)
	if err == nil {
		t.Fatal("disabled policy must fail before dial")
	}
	var mErr *blob.Error
	if !errors.As(err, &mErr) || mErr.Code != "remote_document_url_disabled" || mErr.HTTPStatus != 400 {
		t.Fatalf("err = %v, want 400 remote_document_url_disabled", err)
	}
	if !errors.Is(err, blob.ErrRemoteMediaDisabled) {
		t.Fatalf("err chain missing ErrRemoteMediaDisabled: %v", err)
	}
}

func TestCountPDFPagesMaxOfMarkersAndCount(t *testing.T) {
	// Mixed fixture: 2 visible /Type/Page markers but page-tree
	// /Count 42 (remaining pages hidden in compressed objects).
	// Metering must never undershoot the declared total.
	data := []byte("%PDF-1.7\n2 0 obj << /Type /Pages /Count 42 >> endobj\n" +
		"3 0 obj << /Type /Page >> endobj\n4 0 obj << /Type /Page >> endobj\n%%EOF")
	got, err := blob.CountPDFPagesBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if got != 42 {
		t.Fatalf("mixed count = %d, want max(markers=2, Count=42) = 42", got)
	}
}
