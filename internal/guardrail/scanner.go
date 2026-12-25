// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package guardrail

import (
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"
)

// span is an internal detector hit carrying matched plaintext for
// tokenization; it never escapes the package in public findings.
type span struct {
	category Category
	start    int
	end      int
	text     string
}

var (
	rePEM           = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	reAWSKey        = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reGitHubToken   = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{30,}\b`)
	reSlackToken    = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	reOpenAIKey     = regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{20,}\b`)
	reCardCandidate = regexp.MustCompile(`\b(?:\d[ -]?){12,18}\d\b`)
	reIBANCandidate = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){1,7}(?: ?[A-Z0-9]{1,3})?\b`)
	reSSN           = regexp.MustCompile(`\b(\d{3})-(\d{2})-(\d{4})\b`)
	reEmail         = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
	rePhoneIntl     = regexp.MustCompile(`\+\d{1,3}[ -]\d[\d -]{7,}\d`)
	rePhoneNANP     = regexp.MustCompile(`\b\d{3}[-.]\d{3}[-.]\d{4}\b`)
)

// CustomRule is an operator RE2 rule (linear-time; PCRE constructs
// such as lookahead/backreferences are rejected at compile time).
type CustomRule struct {
	Name    string
	Pattern string
	re      *regexp.Regexp
}

const (
	maxCustomPatternBytes = 4096
	maxCustomProgInsts    = 10000
)

// CompileCustomRule compiles an RE2 pattern or returns a 422
// invalid_or_oversized_re2_pattern BlockError (BR-055-02).
func CompileCustomRule(name, pattern string) (*CustomRule, *BlockError) {
	bad := &BlockError{Code: CodeInvalidRE2Pattern, Status: 422}
	if strings.TrimSpace(name) == "" || len(pattern) == 0 || len(pattern) > maxCustomPatternBytes {
		return nil, bad
	}
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, bad
	}
	prog, err := syntax.Compile(re.Simplify())
	if err != nil || len(prog.Inst) > maxCustomProgInsts {
		return nil, bad
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, bad
	}
	return &CustomRule{Name: name, Pattern: pattern, re: compiled}, nil
}

// Scanner runs the built-in deterministic detectors plus optional
// custom RE2 rules over one text in O(N) per detector.
type Scanner struct {
	Custom []*CustomRule
}

// scanSpans returns internal spans (with plaintext) sorted by start.
func (s *Scanner) scanSpans(text string) []span {
	var out []span
	collect := func(cat Category, re *regexp.Regexp, filter func(string) bool) {
		for _, loc := range re.FindAllStringIndex(text, -1) {
			matched := text[loc[0]:loc[1]]
			if filter != nil && !filter(matched) {
				continue
			}
			out = append(out, span{cat, loc[0], loc[1], matched})
		}
	}
	collect(CatSecretPEM, rePEM, nil)
	collect(CatSecretAWSKey, reAWSKey, nil)
	collect(CatSecretGitHubToken, reGitHubToken, nil)
	collect(CatSecretSlackToken, reSlackToken, nil)
	collect(CatSecretAPIKey, reOpenAIKey, func(m string) bool {
		// Tanpopo's own internal key formats are not third-party secrets.
		return !strings.HasPrefix(m, "sk-tp-")
	})
	collect(CatPIICardLuhn, reCardCandidate, func(m string) bool { return luhnValid(m) })
	collect(CatPIIIBAN, reIBANCandidate, func(m string) bool { return ibanValid(m) })
	collect(CatPIISSN, reSSN, func(m string) bool { return ssnValid(m) })
	collect(CatPIIEmail, reEmail, nil)
	collect(CatPIIPhone, rePhoneIntl, nil)
	collect(CatPIIPhone, rePhoneNANP, func(m string) bool { return !ssnValid(m) })
	out = append(out, glassWormSpans(text)...)
	for _, rule := range s.Custom {
		if rule == nil || rule.re == nil {
			continue
		}
		for _, loc := range rule.re.FindAllStringIndex(text, -1) {
			out = append(out, span{CatCustomRule, loc[0], loc[1], text[loc[0]:loc[1]]})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].start != out[j].start {
			return out[i].start < out[j].start
		}
		return out[i].end > out[j].end
	})
	// Drop spans fully contained in an earlier kept span.
	kept := out[:0]
	for _, sp := range out {
		contained := false
		for _, k := range kept {
			if sp.start >= k.start && sp.end <= k.end {
				contained = true
				break
			}
		}
		if !contained {
			kept = append(kept, sp)
		}
	}
	return kept
}

// Scan returns redacted findings for text (never plaintext).
func (s *Scanner) Scan(text string) []Finding {
	spans := s.scanSpans(text)
	findings := make([]Finding, 0, len(spans))
	for _, sp := range spans {
		findings = append(findings, Finding{
			Category:     sp.category,
			Class:        sp.category.ClassificationOf(),
			ByteStart:    sp.start,
			ByteEnd:      sp.end,
			DigestSHA256: digestOf(sp.text),
		})
	}
	return findings
}

func glassWormSpans(text string) []span {
	var out []span
	runStart := -1
	runCat := CatGlassWormTags
	flush := func(end int) {
		if runStart >= 0 {
			out = append(out, span{runCat, runStart, end, text[runStart:end]})
		}
		runStart = -1
	}
	for i, r := range text {
		var cat Category
		isWorm := r >= 0xE0000 && r <= 0xE007F
		isBidi := (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) ||
			r == 0x200E || r == 0x200F || r == 0xFEFF
		switch {
		case isWorm:
			cat = CatGlassWormTags
		case isBidi:
			cat = CatBidiControls
		}
		if cat == "" {
			flush(i)
			continue
		}
		if runStart < 0 || runCat != cat {
			flush(i)
			runStart = i
			runCat = cat
		}
	}
	flush(len(text))
	return out
}

func luhnValid(candidate string) bool {
	digits := make([]byte, 0, len(candidate))
	for i := 0; i < len(candidate); i++ {
		c := candidate[i]
		if c >= '0' && c <= '9' {
			digits = append(digits, c)
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	allSame := true
	for _, d := range digits {
		if d != digits[0] {
			allSame = false
			break
		}
	}
	if allSame {
		return false
	}
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

var ibanLengths = map[string]int{
	"DE": 22, "GB": 22, "FR": 27, "IT": 27, "ES": 24, "NL": 18, "CH": 21,
	"BE": 16, "AT": 20, "PL": 28, "SE": 24, "NO": 15, "DK": 18, "FI": 18,
	"IE": 22, "PT": 25, "GR": 27, "CZ": 24, "HU": 28, "JP": 26, "US": 22,
}

func ibanValid(candidate string) bool {
	compact := strings.ReplaceAll(candidate, " ", "")
	if len(compact) < 15 || len(compact) > 34 {
		return false
	}
	if want, ok := ibanLengths[compact[:2]]; ok && len(compact) != want {
		return false
	}
	// mod-97 over rearranged IBAN (first 4 chars moved to end).
	rearranged := compact[4:] + compact[:4]
	rem := 0
	for i := 0; i < len(rearranged); i++ {
		c := rearranged[i]
		var digits string
		switch {
		case c >= '0' && c <= '9':
			digits = string(c)
		case c >= 'A' && c <= 'Z':
			v := int(c-'A') + 10
			digits = string([]byte{byte('0' + v/10), byte('0' + v%10)})
		default:
			return false
		}
		for j := 0; j < len(digits); j++ {
			rem = (rem*10 + int(digits[j]-'0')) % 97
		}
	}
	return rem == 1
}

func ssnValid(candidate string) bool {
	m := reSSN.FindStringSubmatch(candidate)
	if m == nil {
		return false
	}
	area, group, serial := m[1], m[2], m[3]
	if area == "000" || area == "666" || strings.HasPrefix(area, "9") {
		return false
	}
	if group == "00" || serial == "0000" {
		return false
	}
	return true
}
