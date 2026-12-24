// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0073 (FEAT-046 / DOM-07): automated upstream prompt-cache
// breakpoint injection and prefix canonicalization. The optimizer
// (1) canonicalizes tools[].function.parameters JSON object keys
// deterministically so permuted tool schemas across turns produce
// byte-identical prefixes (AC-046-01), (2) injects cache_control
// breakpoints within the vendor limit of 4 slots while preserving
// every caller-supplied block (AC-046-02), and (3) refuses to inject
// for short prompts or non-caching targets (AC-046-03). Write-hold
// posture is AUTO_5M_DEFAULT (1.25x) unless the route explicitly opts
// into EXTENDED_1H_OPT_IN (2.0x).

package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/audit"
)

// PromptCachePolicy is the route upstream_prompt_cache_policy posture.
type PromptCachePolicy string

const (
	// PromptCacheOff disables injection (canonicalization also skipped).
	PromptCacheOff PromptCachePolicy = "OFF"
	// PromptCacheAuto5MDefault is the ratified default: ephemeral
	// breakpoints without an explicit ttl (vendor 5-minute write hold).
	PromptCacheAuto5MDefault PromptCachePolicy = "AUTO_5M_DEFAULT"
	// PromptCacheExtended1HOptIn explicitly opts into 1-hour write
	// holds (ttl:"1h" on injected breakpoints).
	PromptCacheExtended1HOptIn PromptCachePolicy = "EXTENDED_1H_OPT_IN"
)

// Valid reports whether p is a recognized prompt-cache policy.
func (p PromptCachePolicy) Valid() bool {
	switch p {
	case PromptCacheOff, PromptCacheAuto5MDefault, PromptCacheExtended1HOptIn:
		return true
	default:
		return false
	}
}

// Enabled reports whether injection runs under this policy.
func (p PromptCachePolicy) Enabled() bool {
	return p == PromptCacheAuto5MDefault || p == PromptCacheExtended1HOptIn
}

var (
	// ErrInvalidPromptCachePolicy maps to 422
	// invalid_prompt_cache_policy (FEAT-046).
	ErrInvalidPromptCachePolicy = errors.New("cache: invalid upstream prompt cache policy")
)

// MaxPromptCacheBreakpoints is the vendor breakpoint ceiling
// (Anthropic/Bedrock <= 4, BR-046-02).
const MaxPromptCacheBreakpoints = 4

// MinPromptCacheTokens is the estimated-token floor below which no
// breakpoint is injected (AC-046-03: a 250-token prompt injects 0).
const MinPromptCacheTokens int64 = 1024

// ValidatePromptCachePolicy checks a policy token fail-closed. Empty
// means the AUTO_5M_DEFAULT route default and is accepted.
func ValidatePromptCachePolicy(p string) (PromptCachePolicy, error) {
	s := strings.ToUpper(strings.TrimSpace(p))
	if s == "" {
		return PromptCacheAuto5MDefault, nil
	}
	pol := PromptCachePolicy(s)
	if !pol.Valid() {
		// Accept the short wire spellings used by CLI/docs examples.
		switch s {
		case "AUTO_5M", "AUTO":
			return PromptCacheAuto5MDefault, nil
		case "EXTENDED_1H", "1H":
			return PromptCacheExtended1HOptIn, nil
		}
		return "", fmt.Errorf("%w: %q", ErrInvalidPromptCachePolicy, p)
	}
	return pol, nil
}

// PromptCacheResult reports one optimizer pass.
type PromptCacheResult struct {
	Body            []byte `json:"-"`
	Injected        int    `json:"injected"`
	ExistingCaller  int    `json:"existing_caller_blocks"`
	EstimatedTokens int64  `json:"estimated_tokens"`
	Canonicalized   bool   `json:"canonicalized"`
}

// EstimatePromptTokens is a deterministic coarse estimator (~4 chars
// per token over message text plus tool definitions) used only for
// the injection threshold; it never feeds billing.
func EstimatePromptTokens(body []byte) int64 {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return int64(len(body)) / 4
	}
	var chars int64
	var walkText func(v any)
	walkText = func(v any) {
		switch t := v.(type) {
		case string:
			chars += int64(len(t))
		case []any:
			for _, e := range t {
				walkText(e)
			}
		case map[string]any:
			for k, e := range t {
				if k == "text" || k == "content" || k == "parameters" || k == "input_schema" {
					walkText(e)
				}
			}
		}
	}
	walkText(doc["messages"])
	walkText(doc["system"])
	walkText(doc["tools"])
	walkText(doc["instructions"])
	return chars / 4
}

func decodeRequestObject(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, fmt.Errorf("cache: decode prompt-cache request object: %w", err)
	}
	return doc, nil
}

func canonicalizeValue(v any) (any, error) {
	jcs, err := audit.CanonicalizeValue(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(jcs))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// CanonicalizeToolParameters rewrites ONLY the parameter subtrees —
// tools[].function.parameters (OpenAI chat), tools[].parameters
// (Responses), tools[].input_schema (Anthropic messages) — in RFC 8785
// canonical form, so key permutation across turns cannot change the
// request prefix bytes (BR-046-01 / AC-046-01). Every other byte of
// the document is preserved verbatim via json.RawMessage splicing
// (CR/SA remediation: no whole-document JCS rewrite).
func CanonicalizeToolParameters(body []byte) ([]byte, bool, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return body, false, fmt.Errorf("cache: decode prompt-cache request object: %w", err)
	}
	toolsRaw, ok := top["tools"]
	if !ok {
		return body, false, nil
	}
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(toolsRaw, &tools); err != nil || len(tools) == 0 {
		return body, false, nil
	}
	canonParams := func(raw json.RawMessage) (json.RawMessage, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		canon, err := canonicalizeValue(v)
		if err != nil {
			return nil, err
		}
		return json.Marshal(canon)
	}
	changed := false
	for _, tool := range tools {
		if fnRaw, has := tool["function"]; has {
			var fn map[string]json.RawMessage
			if err := json.Unmarshal(fnRaw, &fn); err == nil {
				if pRaw, hasP := fn["parameters"]; hasP && string(pRaw) != "null" {
					canon, err := canonParams(pRaw)
					if err != nil {
						return body, false, err
					}
					fn["parameters"] = canon
					fnBytes, err := json.Marshal(fn)
					if err != nil {
						return body, false, err
					}
					tool["function"] = fnBytes
					changed = true
				}
				continue
			}
		}
		for _, key := range []string{"parameters", "input_schema"} {
			if pRaw, has := tool[key]; has && string(pRaw) != "null" {
				canon, err := canonParams(pRaw)
				if err != nil {
					return body, false, err
				}
				tool[key] = canon
				changed = true
			}
		}
	}
	if !changed {
		return body, false, nil
	}
	toolsBytes, err := json.Marshal(tools)
	if err != nil {
		return body, false, err
	}
	top["tools"] = toolsBytes
	out, err := json.Marshal(top)
	if err != nil {
		return body, false, err
	}
	return out, true, nil
}

func countCacheControlBlocks(doc map[string]any) int {
	count := 0
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if _, has := t["cache_control"]; has {
				count++
			}
			for _, e := range t {
				walk(e)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(doc["messages"])
	walk(doc["system"])
	walk(doc["tools"])
	return count
}

func injectedCacheControl(policy PromptCachePolicy) map[string]any {
	cc := map[string]any{"type": "ephemeral"}
	if policy == PromptCacheExtended1HOptIn {
		cc["ttl"] = "1h"
	}
	return cc
}

// injectIntoContentBlocks adds cache_control to the last block of a
// content value (string content is promoted to a single text block).
// Returns false when no injectable block exists.
func injectIntoContentBlocks(content any, cc map[string]any) (any, bool) {
	switch c := content.(type) {
	case string:
		if strings.TrimSpace(c) == "" {
			return content, false
		}
		return []any{map[string]any{"type": "text", "text": c, "cache_control": cc}}, true
	case []any:
		for i := len(c) - 1; i >= 0; i-- {
			block, ok := c[i].(map[string]any)
			if !ok {
				continue
			}
			if _, has := block["cache_control"]; has {
				continue
			}
			block["cache_control"] = cc
			return c, true
		}
	}
	return content, false
}

// InjectPromptCacheBreakpoints canonicalizes tool parameters and
// injects cache_control breakpoints under one route policy. Caller
// blocks are always preserved verbatim; when the caller already uses
// all 4 vendor slots nothing is injected (AC-046-02). Non-caching
// targets and sub-threshold prompts inject zero markers (AC-046-03).
func InjectPromptCacheBreakpoints(body []byte, policy PromptCachePolicy, cachingTarget bool) (PromptCacheResult, error) {
	res := PromptCacheResult{Body: body, EstimatedTokens: EstimatePromptTokens(body)}
	if policy == "" {
		policy = PromptCacheAuto5MDefault
	}
	if !policy.Valid() {
		return res, fmt.Errorf("%w: %q", ErrInvalidPromptCachePolicy, string(policy))
	}
	if !policy.Enabled() || !cachingTarget {
		return res, nil
	}
	if res.EstimatedTokens < MinPromptCacheTokens {
		return res, nil
	}
	doc, err := decodeRequestObject(body)
	if err != nil {
		return res, err
	}
	res.ExistingCaller = countCacheControlBlocks(doc)
	remaining := MaxPromptCacheBreakpoints - res.ExistingCaller
	if remaining <= 0 {
		return res, nil
	}

	canonBody, canonChanged, err := CanonicalizeToolParameters(body)
	if err != nil {
		return res, err
	}
	if canonChanged {
		doc, err = decodeRequestObject(canonBody)
		if err != nil {
			return res, err
		}
		res.Canonicalized = true
		res.ExistingCaller = countCacheControlBlocks(doc)
		remaining = MaxPromptCacheBreakpoints - res.ExistingCaller
		if remaining <= 0 {
			res.Body = canonBody
			return res, nil
		}
	}

	cc := injectedCacheControl(policy)
	injected := 0

	// Candidate 1: last system block.
	if sys, has := doc["system"]; has && injected < remaining {
		if updated, ok := injectIntoContentBlocks(sys, cc); ok {
			doc["system"] = updated
			injected++
		}
	}
	// Candidate 2: last message block.
	if msgsRaw, ok := doc["messages"].([]any); ok && len(msgsRaw) > 0 && injected < remaining {
		lastI := len(msgsRaw) - 1
		if lastMsg, ok := msgsRaw[lastI].(map[string]any); ok {
			if content, has := lastMsg["content"]; has {
				if updated, ok := injectIntoContentBlocks(content, cc); ok {
					lastMsg["content"] = updated
					injected++
				}
			}
		}
	}
	// Candidate 3: last tool definition.
	if injected < remaining {
		if toolsRaw, ok := doc["tools"].([]any); ok && len(toolsRaw) > 0 {
			lastTool, ok := toolsRaw[len(toolsRaw)-1].(map[string]any)
			if ok {
				if _, has := lastTool["cache_control"]; !has {
					lastTool["cache_control"] = cc
					injected++
				}
			}
		}
	}

	res.Injected = injected
	if !res.Canonicalized && injected == 0 {
		return res, nil
	}
	// Deterministic marshal without whole-document JCS number
	// normalization: map keys sort, json.Number lexemes are preserved
	// verbatim (CR/SA remediation — injection adds cache_control only).
	out, err := json.Marshal(doc)
	if err != nil {
		return res, err
	}
	res.Body = out
	return res, nil
}

// PromptCacheSavings carries integer-pico cache economics
// (BR-046-03): net = read savings - write surcharge, computed with
// math/big over decimal pico strings (0 floats on money paths).
type PromptCacheSavings struct {
	CacheReadSavingsPicos    string `json:"cache_read_savings_picos"`
	CacheWriteSurchargePicos string `json:"cache_write_surcharge_picos"`
	NetSavingsPicos          string `json:"net_savings_picos"`
}

// ComputeNetSavingsPicos returns readSavings - writeSurcharge in
// decimal pico string form (may be negative).
func ComputeNetSavingsPicos(readSavingsPicoStr, writeSurchargePicoStr string) (string, error) {
	read, ok := new(big.Int).SetString(strings.TrimSpace(readSavingsPicoStr), 10)
	if !ok {
		return "", fmt.Errorf("cache: invalid cache_read_savings_picos %q", readSavingsPicoStr)
	}
	write, ok := new(big.Int).SetString(strings.TrimSpace(writeSurchargePicoStr), 10)
	if !ok {
		return "", fmt.Errorf("cache: invalid cache_write_surcharge_picos %q", writeSurchargePicoStr)
	}
	return new(big.Int).Sub(read, write).String(), nil
}

// NewPromptCacheSavings builds the savings triple with a computed net.
func NewPromptCacheSavings(readSavingsPicoStr, writeSurchargePicoStr string) (PromptCacheSavings, error) {
	net, err := ComputeNetSavingsPicos(readSavingsPicoStr, writeSurchargePicoStr)
	if err != nil {
		return PromptCacheSavings{}, err
	}
	return PromptCacheSavings{
		CacheReadSavingsPicos:    strings.TrimSpace(readSavingsPicoStr),
		CacheWriteSurchargePicos: strings.TrimSpace(writeSurchargePicoStr),
		NetSavingsPicos:          net,
	}, nil
}
