// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package guardrail

import (
	"unicode/utf8"
)

// RuneSafeHoldbackScanner (BRULE-027) buffers a sliding window
// W = maxDetLookbehind + utf8.UTFMax (clamped 128..4096 bytes) and
// only flushes complete UTF-8 rune sequences that are guaranteed
// free of split secrets/PII/GlassWorm tags. The retained window is
// re-scanned with lookahead context on every Write, so a token split
// across chunks (e.g. SSN "123-45" + "-6789", or a multi-byte rune
// split by a 1-byte chunk) is intercepted before any byte egresses.
type RuneSafeHoldbackScanner struct {
	scanner *Scanner
	window  int
	buf     []byte
	flushed int
	blocked *BlockError
}

const (
	minHoldbackWindow = 128
	maxHoldbackWindow = 4096
)

// NewRuneSafeHoldbackScanner builds a scanner with the given scanner
// (built-in deterministic when nil) and detector lookbehind bytes.
func NewRuneSafeHoldbackScanner(s *Scanner, maxDetectorLookbehind int) *RuneSafeHoldbackScanner {
	if s == nil {
		s = &Scanner{}
	}
	w := maxDetectorLookbehind + utf8.UTFMax
	if w < minHoldbackWindow {
		w = minHoldbackWindow
	}
	if w > maxHoldbackWindow {
		w = maxHoldbackWindow
	}
	return &RuneSafeHoldbackScanner{scanner: s, window: w}
}

// WindowBytes returns the effective holdback window W.
func (h *RuneSafeHoldbackScanner) WindowBytes() int { return h.window }

// Write appends a chunk and returns the newly flushable prefix
// (complete runes, scanned clean with window lookahead). On a
// finding it returns a *BlockError and flushes nothing further.
func (h *RuneSafeHoldbackScanner) Write(chunk []byte) ([]byte, *BlockError) {
	if h.blocked != nil {
		return nil, h.blocked
	}
	h.buf = append(h.buf, chunk...)
	if berr := h.scanRetained(); berr != nil {
		h.blocked = berr
		return nil, berr
	}
	boundary := len(h.buf) - h.window
	if boundary <= h.flushed {
		return nil, nil
	}
	boundary = h.retreatBoundary(boundary)
	if boundary <= h.flushed {
		return nil, nil
	}
	out := append([]byte(nil), h.buf[h.flushed:boundary]...)
	h.flushed = boundary
	h.compact()
	return out, nil
}

// Flush scans and returns the retained tail. A finding blocks the
// tail (and, by construction, everything after it).
func (h *RuneSafeHoldbackScanner) Flush() ([]byte, *BlockError) {
	if h.blocked != nil {
		return nil, h.blocked
	}
	if berr := h.scanRetained(); berr != nil {
		h.blocked = berr
		return nil, berr
	}
	out := append([]byte(nil), h.buf[h.flushed:]...)
	h.flushed = len(h.buf)
	h.compact()
	return out, nil
}

func (h *RuneSafeHoldbackScanner) scanRetained() *BlockError {
	// Scan from the flush cursor so already-egressed clean prefix is
	// not re-reported, while the window after the cursor provides
	// lookahead for tokens crossing the flush boundary.
	text := string(h.buf[h.flushed:])
	if findings := h.scanner.Scan(text); len(findings) > 0 {
		return BlockForFindings(findings)
	}
	return nil
}

// retreatBoundary moves boundary back while the byte at boundary is
// a UTF-8 continuation byte or the prefix ends mid-rune.
func (h *RuneSafeHoldbackScanner) retreatBoundary(boundary int) int {
	for boundary > h.flushed {
		if h.buf[boundary]&0xC0 == 0x80 {
			boundary--
			continue
		}
		if !utf8.Valid(h.buf[h.flushed:boundary]) {
			boundary--
			continue
		}
		break
	}
	return boundary
}

func (h *RuneSafeHoldbackScanner) compact() {
	if h.flushed == 0 {
		return
	}
	h.buf = append([]byte(nil), h.buf[h.flushed:]...)
	h.flushed = 0
}
