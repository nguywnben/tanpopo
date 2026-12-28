// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package blob

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// TP-IMP-0083 media probes (FEAT-128/129): bounded, allocation-light
// inspectors over host-resident media so metering inputs (PDF page
// counts, image dimensions, WAV durations) are derived in-boundary
// before any pricing hold or upstream byte moves. All helpers stream
// or slice bounded prefixes; none loads an unbounded payload.

// maxPDFScanBytes caps the PDF structure scan at 64 MiB of document
// prefix. Page-tree markers live in the document body; pathological
// multi-hundred-MiB files still meter by the scanned prefix count,
// which the OCR page ceiling then bounds pre-dispatch.
const maxPDFScanBytes int64 = 64 << 20

var errEncryptedPDF = fmt.Errorf("%w: encrypted PDF documents are not readable", ErrInvalidPayload)

// CountPDFPagesBytes counts pages in an in-memory PDF document.
func CountPDFPagesBytes(data []byte) (int64, error) {
	return CountPDFPages(bytes.NewReader(data), int64(len(data)))
}

// CountPDFPages counts page objects in a PDF stream without parsing
// full xref/trailer structures: it counts `/Type/Page` markers
// (excluding the `/Type/Pages` root) across a bounded streaming scan,
// falling back to the largest `/Count N` page-tree total when object
// streams compress the markers away. Encrypted documents (a
// `/Encrypt` marker) and non-PDF payloads fail closed.
func CountPDFPages(r io.ReaderAt, size int64) (int64, error) {
	if size < 5 {
		return 0, fmt.Errorf("%w: document too small to be a PDF", ErrInvalidPayload)
	}
	head := make([]byte, 5)
	if _, err := r.ReadAt(head, 0); err != nil {
		return 0, fmt.Errorf("%w: cannot read document header", ErrInvalidPayload)
	}
	if string(head) != "%PDF-" {
		return 0, fmt.Errorf("%w: document is not a PDF", ErrInvalidPayload)
	}
	limit := size
	if limit > maxPDFScanBytes {
		limit = maxPDFScanBytes
	}
	const overlap = 128
	var (
		tail    []byte
		pages   int64
		maxCnt  int64
		scanned int64
	)
	buf := make([]byte, 32*1024)
	for scanned < limit {
		want := int64(len(buf))
		if rem := limit - scanned; rem < want {
			want = rem
		}
		n, err := r.ReadAt(buf[:want], scanned)
		if n <= 0 {
			if err != nil && err != io.EOF {
				return 0, fmt.Errorf("%w: cannot scan document", ErrInvalidPayload)
			}
			break
		}
		chunk := buf[:n]
		window := chunk
		if len(tail) > 0 {
			window = make([]byte, 0, len(tail)+n)
			window = append(window, tail...)
			window = append(window, chunk...)
		}
		if bytes.Contains(window, []byte("/Encrypt")) {
			return 0, errEncryptedPDF
		}
		c, m := scanPDFMarkers(window)
		// The trailing overlap region is rescanned with the next
		// chunk; only count markers fully before it, except on the
		// final chunk where everything counts.
		final := scanned+int64(n) >= limit
		if !final && len(window) > overlap {
			c, m = scanPDFMarkers(window[:len(window)-overlap])
		}
		pages += c
		if m > maxCnt {
			maxCnt = m
		}
		if final {
			break
		}
		keep := overlap
		if keep > len(window) {
			keep = len(window)
		}
		tail = append([]byte(nil), window[len(window)-keep:]...)
		scanned += int64(n)
		if err == io.EOF {
			break
		}
	}
	if pages == 0 && maxCnt == 0 {
		return 0, fmt.Errorf("%w: no PDF pages found", ErrInvalidPayload)
	}
	// Never meter below the largest declared page-tree total:
	// pages hidden in compressed object streams still count toward
	// the pre-dispatch ceiling and hold (a spoof-high /Count only
	// over-holds, the safe direction).
	if maxCnt > pages {
		return maxCnt, nil
	}
	return pages, nil
}

// scanPDFMarkers counts /Type/Page markers (excluding /Pages) and the
// largest /Count N total in one window.
func scanPDFMarkers(window []byte) (pageMarkers, maxCount int64) {
	s := string(window)
	for from := 0; ; {
		i := strings.Index(s[from:], "/Type")
		if i < 0 {
			break
		}
		i += from
		j := i + len("/Type")
		for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
			j++
		}
		if strings.HasPrefix(s[j:], "/Page") {
			after := j + len("/Page")
			if after >= len(s) || s[after] != 's' {
				pageMarkers++
			}
			from = after
		} else {
			from = i + len("/Type")
		}
	}
	for from := 0; ; {
		i := strings.Index(s[from:], "/Count")
		if i < 0 {
			break
		}
		i += from
		j := i + len("/Count")
		for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
			j++
		}
		start := j
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > start {
			if v, err := strconv.ParseInt(s[start:j], 10, 64); err == nil && v > maxCount {
				maxCount = v
			}
		}
		from = i + len("/Count")
	}
	return pageMarkers, maxCount
}

// ImageDimensions probes pixel dimensions from leading image bytes
// (PNG IHDR, GIF logical screen, JPEG SOF segment). ok=false means
// the container is unsupported or the header is truncated; callers
// meter such inputs by requested dimensions instead.
func ImageDimensions(head []byte) (width, height int64, ok bool) {
	switch {
	case len(head) >= 24 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		if string(head[12:16]) != "IHDR" {
			return 0, 0, false
		}
		width = int64(binary.BigEndian.Uint32(head[16:20]))
		height = int64(binary.BigEndian.Uint32(head[20:24]))
		return width, height, width > 0 && height > 0
	case len(head) >= 10 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a"):
		width = int64(binary.LittleEndian.Uint16(head[6:8]))
		height = int64(binary.LittleEndian.Uint16(head[8:10]))
		return width, height, width > 0 && height > 0
	case len(head) >= 4 && head[0] == 0xff && head[1] == 0xd8:
		return probeJPEGDimensions(head)
	default:
		return 0, 0, false
	}
}

func probeJPEGDimensions(head []byte) (int64, int64, bool) {
	i := 2
	for i+4 <= len(head) {
		if head[i] != 0xff {
			return 0, 0, false
		}
		marker := head[i+1]
		// Standalone markers carry no segment length.
		if marker == 0xd8 || marker == 0xd9 || (marker >= 0xd0 && marker <= 0xd7) {
			i += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(head[i+2 : i+4]))
		if segLen < 2 {
			return 0, 0, false
		}
		isSOF := marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc
		if isSOF {
			// precision(1) height(2) width(2) after the length field.
			if i+9 > len(head) {
				return 0, 0, false
			}
			height := int64(binary.BigEndian.Uint16(head[i+5 : i+7]))
			width := int64(binary.BigEndian.Uint16(head[i+7 : i+9]))
			return width, height, width > 0 && height > 0
		}
		i += 2 + segLen
	}
	return 0, 0, false
}

// WAVDurationMillis derives duration from RIFF chunk headers:
// dataBytes * 1000 / byteRate (integer, no floats). ok=false when
// the stream is not RIFF/WAVE, lacks fmt/data chunks within the
// bounded header walk, or uses the streaming 0xFFFFFFFF data size.
func WAVDurationMillis(r io.ReaderAt, size int64) (int64, bool) {
	if size < 44 {
		return 0, false
	}
	head := make([]byte, 12)
	if _, err := r.ReadAt(head, 0); err != nil {
		return 0, false
	}
	if string(head[:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		return 0, false
	}
	var byteRate uint64
	var dataBytes uint64
	haveFmt, haveData := false, false
	const maxWalkBytes = 1 << 20
	off := int64(12)
	var hdr [8]byte
	for off+8 <= size && off <= maxWalkBytes {
		if _, err := r.ReadAt(hdr[:], off); err != nil {
			return 0, false
		}
		chunkID := string(hdr[:4])
		chunkSize := uint64(binary.LittleEndian.Uint32(hdr[4:8]))
		bodyOff := off + 8
		switch chunkID {
		case "fmt ":
			if chunkSize < 16 || bodyOff+16 > size {
				return 0, false
			}
			var fmtBuf [16]byte
			if _, err := r.ReadAt(fmtBuf[:], bodyOff); err != nil {
				return 0, false
			}
			byteRate = uint64(binary.LittleEndian.Uint32(fmtBuf[8:12]))
			haveFmt = true
		case "data":
			if chunkSize == 0xffffffff {
				return 0, false
			}
			dataBytes = chunkSize
			haveData = true
		}
		if haveFmt && haveData {
			break
		}
		adv := int64(chunkSize)
		if chunkSize%2 == 1 {
			adv++
		}
		off = bodyOff + adv
	}
	if !haveFmt || !haveData || byteRate == 0 {
		return 0, false
	}
	return int64(dataBytes * 1000 / byteRate), true
}

// FetchBoundedRemoteDocument fetches one remote OCR document under
// the SSRF-guarded media policy (TP-IMP-0083). Disabled policy fails
// closed with remote_document_url_disabled before any dial.
func FetchBoundedRemoteDocument(ctx context.Context, rawURL string, policy RemoteMediaPolicy, maxBytes int64) ([]byte, string, error) {
	if !policy.Enabled {
		return nil, "", &Error{
			HTTPStatus: http.StatusBadRequest,
			Code:       "remote_document_url_disabled",
			ErrType:    "invalid_request_error",
			Message:    "Fetching remote document URLs is disabled by gateway policy.",
			Err:        ErrRemoteMediaDisabled,
		}
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBlobBytes
	}
	return fetchBoundedRemoteMedia(ctx, rawURL, maxBytes, policy, "application/pdf")
}
