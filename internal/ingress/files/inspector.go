// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package files

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path"
	"strings"

	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

const (
	maxMIMagicBytes     = 512
	maxArchiveEntries   = 1000
	maxCompressionRatio = 60
	maxJSONLLineBytes   = 1 << 20
	maxGzipExpandedByte = 2 << 30
	// scanChunkBytes bounds the streaming inspector read size (<=256 KiB
	// total resident per active scan including the holdback window).
	scanChunkBytes = 32 * 1024
)

// ScanViolation is a fail-closed inspector rejection. KindMime maps to
// HTTP 415; every other kind quarantines with HTTP 422.
type ScanViolation struct {
	Kind    string // "mime" | "dlp" | "bomb" | "jsonl_line"
	Message string
}

func (e *ScanViolation) Error() string { return e.Message }

// ScanResult is the clean verdict material persisted by MarkReady.
type ScanResult struct {
	MIMEType  string
	SHA256Hex string
	SizeBytes int64
}

// ScanStaged runs the five-stage in-boundary inspector over staged
// plaintext (ADR-CAND-25 §4.3). Stage 4/5 hooks run only when wired.
func (h *Handler) ScanStaged(ctx context.Context, scope Scope, rec *staging.FileRecord) (*ScanResult, *ScanViolation) {
	ra, _, err := h.Store.OpenScanHandle(ctx, scope.stagingScope(), rec.ID)
	if err != nil {
		return nil, &ScanViolation{Kind: "dlp", Message: "staged plaintext unavailable for inspection"}
	}
	defer func() { _ = ra.Close() }()

	// Stage 1 — MIME magic + declared-purpose alignment.
	head := make([]byte, maxMIMagicBytes)
	n, _ := ra.ReadAt(head, 0)
	head = head[:n]
	mime, verr := sniffMIME(head, rec)
	if verr != nil {
		return nil, verr
	}

	// Stage 2 — structural bomb guards (zip directory, gzip ratio).
	if verr := structuralGuard(ra, rec, mime); verr != nil {
		return nil, verr
	}

	// Stage 3 — sliding-window BRULE-026 scan with 4 KiB overlap +
	// SHA-256 + JSONL line-length accounting in one streaming pass.
	section := io.NewSectionReader(ra, 0, rec.PlaintextSizeBytes)
	hash := sha256.New()
	hold := guardrail.NewRuneSafeHoldbackScanner(h.Scanner, staging.OverlapWindowBytes)
	buf := make([]byte, scanChunkBytes)
	var lineLen int64
	var total int64
	for {
		m, rerr := section.Read(buf)
		if m > 0 {
			chunk := buf[:m]
			hash.Write(chunk)
			total += int64(m)
			if rec.Purpose == staging.PurposeBatch {
				for _, b := range chunk {
					if b == '\n' {
						if lineLen > maxJSONLLineBytes {
							return nil, &ScanViolation{Kind: "jsonl_line", Message: "JSONL line exceeds 1 MiB cap"}
						}
						lineLen = 0
					} else {
						lineLen++
					}
				}
			}
			if _, berr := hold.Write(chunk); berr != nil {
				return nil, &ScanViolation{Kind: "dlp", Message: "pre-egress DLP scan blocked staged content"}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, &ScanViolation{Kind: "dlp", Message: "staged plaintext read failed during inspection"}
		}
	}
	if rec.Purpose == staging.PurposeBatch && lineLen > maxJSONLLineBytes {
		return nil, &ScanViolation{Kind: "jsonl_line", Message: "JSONL line exceeds 1 MiB cap"}
	}
	if _, berr := hold.Flush(); berr != nil {
		return nil, &ScanViolation{Kind: "dlp", Message: "pre-egress DLP scan blocked staged content"}
	}

	// Stage 4/5 — optional operator hooks (malware / Wasm guardrail).
	if h.MalwareHook != nil {
		if herr := h.MalwareHook(ctx, scope, rec, ra, total); herr != nil {
			return nil, &ScanViolation{Kind: "dlp", Message: "malware scan hook rejected staged content"}
		}
	}
	if h.GuardrailHook != nil {
		if herr := h.GuardrailHook(ctx, scope, rec, ra, total); herr != nil {
			return nil, &ScanViolation{Kind: "dlp", Message: "guardrail hook rejected staged content"}
		}
	}

	sum := hash.Sum(nil)
	return &ScanResult{MIMEType: mime, SHA256Hex: hex.EncodeToString(sum), SizeBytes: total}, nil
}

// sniffMIME detects the true media type from leading magic bytes and
// rejects disguised executables and declared/detected mismatches.
func sniffMIME(head []byte, rec *staging.FileRecord) (string, *ScanViolation) {
	mime := detectMagic(head)
	ext := strings.ToLower(path.Ext(rec.FilenameSanitized))
	if isExecutableMagic(head) {
		return "", &ScanViolation{Kind: "mime", Message: "executable content rejected at pre-egress inspection"}
	}
	// Declared-type alignment for extensions with known magic.
	if declared := mimeForExt(ext); declared != "" {
		if mime == "" {
			// Text fallback only acceptable for text/purpose-batch files.
			if !isTextLike(head) {
				return "", &ScanViolation{Kind: "mime", Message: "content does not match declared media type"}
			}
			if declared != "text/plain" && declared != "application/x-ndjson" {
				return "", &ScanViolation{Kind: "mime", Message: "content does not match declared media type"}
			}
			return declared, nil
		}
		if mime != declared {
			return "", &ScanViolation{Kind: "mime", Message: "content does not match declared media type"}
		}
		return mime, nil
	}
	// No declared expectation: purpose=batch must look like JSONL/text.
	if rec.Purpose == staging.PurposeBatch {
		if mime != "" && mime != "application/x-ndjson" {
			return "", &ScanViolation{Kind: "mime", Message: "batch input must be JSONL text"}
		}
		if !isTextLike(head) {
			return "", &ScanViolation{Kind: "mime", Message: "batch input must be JSONL text"}
		}
		return "application/x-ndjson", nil
	}
	if mime != "" {
		return mime, nil
	}
	if isTextLike(head) {
		return "text/plain", nil
	}
	return "application/octet-stream", nil
}

func isExecutableMagic(head []byte) bool {
	if len(head) >= 2 && head[0] == 'M' && head[1] == 'Z' {
		return true
	}
	if len(head) >= 4 && head[0] == 0x7f && head[1] == 'E' && head[2] == 'L' && head[3] == 'F' {
		return true
	}
	// Mach-O magics (32/64-bit, both byte orders) + fat binaries.
	for _, m := range [][4]byte{
		{0xFE, 0xED, 0xFA, 0xCE}, {0xFE, 0xED, 0xFA, 0xCF},
		{0xCE, 0xFA, 0xED, 0xFE}, {0xCF, 0xFA, 0xED, 0xFE},
		{0xCA, 0xFE, 0xBA, 0xBE}, {0xBE, 0xBA, 0xFE, 0xCA},
	} {
		if len(head) >= 4 && bytes.Equal(head[:4], m[:]) {
			return true
		}
	}
	return false
}

func detectMagic(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "image/png"
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "image/gif"
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "image/webp"
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE":
		return "audio/wav"
	case bytes.HasPrefix(head, []byte("ID3")), len(head) >= 2 && head[0] == 0xFF && (head[1]&0xE0) == 0xE0:
		return "audio/mpeg"
	case bytes.HasPrefix(head, []byte{'P', 'K', 0x03, 0x04}), bytes.HasPrefix(head, []byte{'P', 'K', 0x05, 0x06}):
		return "application/zip"
	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return "application/gzip"
	}
	return ""
}

func mimeForExt(ext string) string {
	switch ext {
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".zip":
		return "application/zip"
	case ".gz", ".gzip":
		return "application/gzip"
	case ".jsonl", ".ndjson":
		return "application/x-ndjson"
	case ".txt", ".md", ".csv":
		return "text/plain"
	}
	return ""
}

func isTextLike(head []byte) bool {
	if len(head) == 0 {
		return true
	}
	// NUL bytes or heavy control density indicate binary content.
	nul := bytes.IndexByte(head, 0)
	if nul >= 0 {
		return false
	}
	ctrl := 0
	for _, b := range head {
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			ctrl++
		}
	}
	return ctrl*4 < len(head) // <25% control bytes
}

// structuralGuard enforces Stage-2 archive bounds without extracting to
// disk: zip entry count + header compression ratio, gzip streamed
// expansion ratio.
func structuralGuard(ra io.ReaderAt, rec *staging.FileRecord, mime string) *ScanViolation {
	switch mime {
	case "application/zip":
		zr, err := zip.NewReader(io.NewSectionReader(ra, 0, rec.PlaintextSizeBytes), rec.PlaintextSizeBytes)
		if err != nil {
			return &ScanViolation{Kind: "bomb", Message: "malformed archive rejected at pre-egress inspection"}
		}
		if len(zr.File) > maxArchiveEntries {
			return &ScanViolation{Kind: "bomb", Message: "archive entry count exceeds cap"}
		}
		var unc, comp uint64
		for _, f := range zr.File {
			unc += f.UncompressedSize64
			comp += f.CompressedSize64
		}
		if comp == 0 && unc > 0 {
			return &ScanViolation{Kind: "bomb", Message: "archive compression ratio exceeds cap"}
		}
		if comp > 0 && unc/comp > maxCompressionRatio {
			return &ScanViolation{Kind: "bomb", Message: "archive compression ratio exceeds cap"}
		}
	case "application/gzip":
		gr, err := gzip.NewReader(io.NewSectionReader(ra, 0, rec.PlaintextSizeBytes))
		if err != nil {
			return &ScanViolation{Kind: "bomb", Message: "malformed gzip stream rejected at pre-egress inspection"}
		}
		defer func() { _ = gr.Close() }()
		var out int64
		buf := make([]byte, scanChunkBytes)
		for {
			n, rerr := gr.Read(buf)
			out += int64(n)
			if out > maxGzipExpandedByte {
				return &ScanViolation{Kind: "bomb", Message: "gzip expansion exceeds cap"}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return &ScanViolation{Kind: "bomb", Message: "malformed gzip stream rejected at pre-egress inspection"}
			}
		}
		if rec.PlaintextSizeBytes > 0 && out/rec.PlaintextSizeBytes > maxCompressionRatio {
			return &ScanViolation{Kind: "bomb", Message: "gzip compression ratio exceeds cap"}
		}
	}
	return nil
}
