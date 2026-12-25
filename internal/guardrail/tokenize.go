// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package guardrail

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Tokenizer implements FEAT-136 ephemeral RAM-only reversible PII
// tokenization: detected spans map (request-scoped, coreference
// preserving) to <CATEGORY_NN> tokens before any egress. The map
// lives only in memory; Close clears it (0 SQL/Valkey/disk writes).
type Tokenizer struct {
	forward  map[string]string // original -> token
	reverse  map[string]string // token -> original
	counters map[Category]int
	scanner  *Scanner
}

func NewTokenizer(s *Scanner) *Tokenizer {
	if s == nil {
		s = &Scanner{}
	}
	return &Tokenizer{
		forward:  make(map[string]string),
		reverse:  make(map[string]string),
		counters: make(map[Category]int),
		scanner:  s,
	}
}

func tokenPrefix(cat Category) string {
	switch {
	case strings.HasPrefix(string(cat), "pii_"):
		return strings.ToUpper(strings.TrimPrefix(string(cat), "pii_"))
	case cat == CatNeuralNE:
		return "PERSON"
	default:
		return strings.ToUpper(string(cat))
	}
}

// Tokenize replaces deterministic PII spans (email, phone, IBAN,
// SSN, Luhn card) in text with coreference-preserving tokens.
// Secret/GlassWorm spans are NOT tokenized: callers must block on
// them first (Pipeline.ScanWithConnectors enforces this order).
func (t *Tokenizer) Tokenize(text string) string {
	spans := t.scanner.scanSpans(text)
	var b strings.Builder
	pos := 0
	for _, sp := range spans {
		if !strings.HasPrefix(string(sp.category), "pii_") {
			continue
		}
		if sp.start < pos {
			continue
		}
		b.WriteString(text[pos:sp.start])
		b.WriteString(t.tokenFor(sp))
		pos = sp.end
	}
	b.WriteString(text[pos:])
	return b.String()
}

// TokenizeSpan tokenizes one already-detected span text (used for
// neural connector entity spans supplied by sidecars).
func (t *Tokenizer) TokenizeSpan(cat Category, original string) string {
	return t.tokenFor(span{category: cat, text: original})
}

func (t *Tokenizer) tokenFor(sp span) string {
	if tok, ok := t.forward[sp.text]; ok {
		return tok
	}
	prefix := tokenPrefix(sp.category)
	t.counters[sp.category]++
	tok := fmt.Sprintf("<%s_%02d>", prefix, t.counters[sp.category])
	t.forward[sp.text] = tok
	t.reverse[tok] = sp.text
	return tok
}

// Lookup returns the original for a token (Rehydrator source).
func (t *Tokenizer) Lookup(token string) (string, bool) {
	v, ok := t.reverse[token]
	return v, ok
}

// Close clears the token map (request defer semantics, AC-136-01).
func (t *Tokenizer) Close() {
	clear(t.forward)
	clear(t.reverse)
	clear(t.counters)
}

// RenderEscapedEvidence renders invisible-run detections as visible
// [U+XXXX] tokens for console evidence views (never raw HTML).
func RenderEscapedEvidence(text string) string {
	var b strings.Builder
	for _, r := range text {
		if (r >= 0xE0000 && r <= 0xE007F) ||
			(r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) ||
			r == 0x200E || r == 0x200F || r == 0xFEFF {
			fmt.Fprintf(&b, "[U+%04X]", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Rehydrator is the FEAT-136 streaming response rehydration state
// machine: tokens split across 1-byte SSE chunks ("<", "PER",
// "SON_01>") are reassembled up to a 32-byte lookahead, while
// unknown/hallucinated tokens pass through untouched.
type Rehydrator struct {
	lookup *Tokenizer
	buf    []byte
}

var reTokenShape = regexp.MustCompile(`^<[A-Z0-9_]+>$`)

// tokenMaxBytes bounds a held partial token (longest legitimate
// token is well under this; 32 bytes per FEAT-136).
const tokenMaxBytes = 32

func NewRehydrator(t *Tokenizer) *Rehydrator {
	return &Rehydrator{lookup: t}
}

// Feed consumes a chunk and returns flushable rehydrated text.
func (r *Rehydrator) Feed(chunk []byte) string {
	r.buf = append(r.buf, chunk...)
	return r.drain(false)
}

// Flush returns any held tail (partial unknown tokens pass through).
func (r *Rehydrator) Flush() string {
	return r.drain(true)
}

// escapedTokenLen bounds a JSON-escaped token form
// (\u003cTOKEN\u003e) including both 6-byte escapes.
const escapedTokenMaxBytes = tokenMaxBytes + 12

// matchEscapedToken reports whether buf starts with a potential
// JSON-escaped token "\u003c<INTERIOR>\u003e". It returns the
// total byte length and the literal "<INTERIOR>" candidate when
// the terminator is present; undecidable (buffer too short to
// rule out) while more input may arrive.
func matchEscapedToken(buf []byte) (total int, cand string, complete, possible bool) {
	const openEsc = `\u003c`
	if len(buf) == 0 {
		return 0, "", false, true
	}
	// Prefix check against "\u003c" (hex letter case-insensitive).
	n := len(buf)
	if n > 6 {
		n = 6
	}
	for i := 0; i < n; i++ {
		want := openEsc[i]
		got := buf[i]
		if want == 'c' && (got == 'C' || got == 'c') {
			continue
		}
		if got != want {
			return 0, "", false, false
		}
	}
	if len(buf) < 6 {
		return 0, "", false, true // possible prefix, need more bytes
	}
	limit := len(buf)
	if limit > escapedTokenMaxBytes {
		limit = escapedTokenMaxBytes
	}
	for i := 6; i+6 <= limit; i++ {
		if buf[i] == '\\' && i+6 <= len(buf) &&
			buf[i+1] == 'u' && buf[i+2] == '0' && buf[i+3] == '0' && buf[i+4] == '3' &&
			(buf[i+5] == 'e' || buf[i+5] == 'E') {
			interior := string(buf[6:i])
			return i + 6, "<" + interior + ">", true, true
		}
		c := buf[i]
		if !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return 0, "", false, false
		}
	}
	if len(buf) > escapedTokenMaxBytes {
		return 0, "", false, false
	}
	return 0, "", false, true
}

func (r *Rehydrator) drain(final bool) string {
	var b strings.Builder
	for len(r.buf) > 0 {
		if r.buf[0] == '\\' {
			// JSON-escaped token form "\u003cTOKEN\u003e" (Go
			// json.Marshal HTML-escapes '<'/'>'): QA R1 follow-up.
			total, cand, complete, possible := matchEscapedToken(r.buf)
			if possible && !complete && !final {
				break // hold partial escape for the next chunk
			}
			if complete && reTokenShape.MatchString(cand) {
				if orig, ok := r.lookup.Lookup(cand); ok {
					b.WriteString(orig)
				} else {
					b.Write(r.buf[:total])
				}
				r.buf = r.buf[total:]
				continue
			}
			if complete {
				b.Write(r.buf[:total])
				r.buf = r.buf[total:]
				continue
			}
			// Not an escaped token: fall through to rune emit.
		}
		if r.buf[0] != '<' {
			// Emit one complete rune.
			_, size := utf8.DecodeRune(r.buf)
			if size <= 0 {
				size = 1
			}
			if !final && len(r.buf) < size {
				break
			}
			if !final && !utf8.FullRune(r.buf) {
				break
			}
			b.Write(r.buf[:size])
			r.buf = r.buf[size:]
			continue
		}
		// Potential token: find '>' within tokenMaxBytes.
		limit := len(r.buf)
		if limit > tokenMaxBytes {
			limit = tokenMaxBytes
		}
		end := -1
		for i := 0; i < limit; i++ {
			if r.buf[i] == '>' {
				end = i
				break
			}
			if !(r.buf[i] == '<' || r.buf[i] == '_' ||
				(r.buf[i] >= 'A' && r.buf[i] <= 'Z') ||
				(r.buf[i] >= '0' && r.buf[i] <= '9')) {
				break
			}
		}
		if end >= 0 {
			cand := string(r.buf[:end+1])
			if reTokenShape.MatchString(cand) {
				if orig, ok := r.lookup.Lookup(cand); ok {
					b.WriteString(orig)
				} else {
					b.WriteString(cand)
				}
				r.buf = r.buf[end+1:]
				continue
			}
			b.WriteByte(r.buf[0])
			r.buf = r.buf[1:]
			continue
		}
		if final || len(r.buf) > tokenMaxBytes {
			b.WriteByte(r.buf[0])
			r.buf = r.buf[1:]
			continue
		}
		break // hold partial token for the next chunk
	}
	return b.String()
}
