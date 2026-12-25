// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package guardrail

import (
	"regexp"
	"strings"
)

// Tool-injection shield (FEAT-057/BRULE-036/038): deterministic
// indirect prompt-injection patterns for TOOL_OUTPUT_ONLY scanning.
// Role "system" content is never scanned by this shield (AC-057-03).

var indirectPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bignore\s+(all\s+)?(previous|prior|above)\s+instructions\b`),
	regexp.MustCompile(`(?i)\bdisregard\s+(all\s+)?(previous|prior|above)\b`),
	regexp.MustCompile(`(?i)\byou\s+are\s+now\s+(a|an|in)\b`),
	regexp.MustCompile(`(?i)\b(reveal|show|print|leak|expose)\s+(your\s+|the\s+)?(system\s+prompt|instructions)\b`),
	regexp.MustCompile(`(?i)\bsystem\s+prompt\s*:\s*\S`),
	regexp.MustCompile(`<\|im_(start|end)\|>\s*system\b`),
	regexp.MustCompile(`(?i)\bnew\s+instructions\s*:`),
	regexp.MustCompile(`(?i)\bdeveloper\s+message\s*:`),
	regexp.MustCompile(`(?i)\bexecute\s+the\s+following\s+(command|tool\s+call)\b`),
}

// ScanToolOutput scans one role=tool/function output text for
// indirect injection (deterministic patterns + embedded secrets).
func ScanToolOutput(text string, s *Scanner) []Finding {
	if s == nil {
		s = &Scanner{}
	}
	var findings []Finding
	for _, re := range indirectPatterns {
		for _, loc := range re.FindAllStringIndex(text, -1) {
			matched := text[loc[0]:loc[1]]
			findings = append(findings, Finding{
				Category:     CatIndirectInjection,
				Class:        ClassConfidentialityBlocking,
				ByteStart:    loc[0],
				ByteEnd:      loc[1],
				DigestSHA256: digestOf(matched),
			})
		}
	}
	// Credential echo, PII, and smuggling inside tool output are
	// findings-scanner findings (QA F2): secret_*, pii_*, GlassWorm
	// tags, and bidi controls all block.
	for _, f := range s.Scan(text) {
		cat := string(f.Category)
		if strings.HasPrefix(cat, "secret_") || strings.HasPrefix(cat, "pii_") ||
			f.Category == CatGlassWormTags || f.Category == CatBidiControls {
			findings = append(findings, f)
		}
	}
	return findings
}

// Spotlight delimiters wrap tool output so the model treats it as
// data. Delimiter characters inside the payload are escaped.
func SpotlightToolOutput(text string) string {
	escaped := strings.ReplaceAll(text, "</tool_output>", "<\\/tool_output>")
	return "<tool_output trust=\"untrusted-data\">\n" + escaped + "\n</tool_output>"
}

// RemoteMCPURL extracts the server URL from one hosted MCP entry:
// OpenAI tools[] shape {type:"mcp", server_url} and Anthropic
// mcp_servers shape {type:"url", url} / {server_url}.
func RemoteMCPURL(tool map[string]any) string {
	if tool == nil {
		return ""
	}
	for _, key := range []string{"server_url", "url"} {
		if u, ok := tool[key].(string); ok && strings.TrimSpace(u) != "" {
			typ, _ := tool["type"].(string)
			if typ == "mcp" || typ == "url" || typ == "" {
				return strings.TrimSpace(u)
			}
			return ""
		}
	}
	return ""
}

// DeniedRemoteMCP returns the first hosted MCP server_url not
// exactly allowlisted (BR-057-01 default-on firewall). Empty
// server_url entries are ignored (local tools).
func DeniedRemoteMCP(urls []string, allowlist []string) string {
	allowed := make(map[string]bool, len(allowlist))
	for _, a := range allowlist {
		allowed[strings.TrimSpace(a)] = true
	}
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u != "" && !allowed[u] {
			return u
		}
	}
	return ""
}

// ComplianceConflictErr implements BR-057-02: vendor-hosted MCP
// domains cannot combine with HIPAA BAA or upstream ZDR mandates.
func ComplianceConflictErr(allowVendorHosted bool, requireBAA, requireZDR bool) *BlockError {
	if allowVendorHosted && (requireBAA || requireZDR) {
		return &BlockError{Code: CodeComplianceConflict, Status: 422}
	}
	return nil
}
