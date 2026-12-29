// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// RestrictedJsonPath is the deterministic Turing-incomplete JSONPath subset
// of the frozen schema: `$` followed by 1..8 segments of the form
// `.name` or `.name[index]` (index 0..999). Recursive descent (`..`),
// filters (`?(...)`), scripts and wildcards cannot match the grammar, and
// the prototype-pollution denylist (`__proto__`, `constructor`,
// `prototype` as any segment) is rejected again after parsing so the fence
// does not depend on the regex alone (CTV-SEC-06).
var restrictedPathRe = regexp.MustCompile(`^\$(?:\.[a-zA-Z][a-zA-Z0-9_]{0,63}(?:\[[0-9]{1,3}\])?){1,8}$`)

// deniedPathSegments are never valid binding segments, in any position.
var deniedPathSegments = map[string]bool{
	"__proto__":   true,
	"constructor": true,
	"prototype":   true,
}

// PathSegment is one `.name[index]` step of a RestrictedJsonPath.
type PathSegment struct {
	Name  string
	Index *int
}

// RestrictedPath is a parsed, fence-checked RestrictedJsonPath.
type RestrictedPath struct {
	Raw      string
	Segments []PathSegment
}

// ParseRestrictedPath validates and parses one RestrictedJsonPath.
func ParseRestrictedPath(raw string) (*RestrictedPath, error) {
	if len(raw) > 160 || !restrictedPathRe.MatchString(raw) {
		return nil, fmt.Errorf("%w: invalid restricted json path %q", ErrInvalidDescriptor, raw)
	}
	if strings.Contains(raw, "..") || strings.Contains(raw, "?") {
		return nil, fmt.Errorf("%w: recursive descent and filters are forbidden in %q", ErrInvalidDescriptor, raw)
	}
	rest := raw[1:]
	parts := strings.Split(rest[1:], ".")
	if len(parts) < 1 || len(parts) > MaxRestrictedPathDepth {
		return nil, fmt.Errorf("%w: restricted json path depth must be 1..%d: %q", ErrInvalidDescriptor, MaxRestrictedPathDepth, raw)
	}
	segments := make([]PathSegment, 0, len(parts))
	for _, part := range parts {
		name := part
		var index *int
		if open := strings.Index(part, "["); open >= 0 {
			if !strings.HasSuffix(part, "]") {
				return nil, fmt.Errorf("%w: malformed array index in %q", ErrInvalidDescriptor, raw)
			}
			name = part[:open]
			n, err := strconv.Atoi(part[open+1 : len(part)-1])
			if err != nil || n < 0 || n > MaxRestrictedPathIndex {
				return nil, fmt.Errorf("%w: array index out of bounds in %q", ErrInvalidDescriptor, raw)
			}
			index = &n
		}
		if deniedPathSegments[name] {
			return nil, fmt.Errorf("%w: prototype-pollution segment %q is forbidden", ErrInvalidDescriptor, name)
		}
		segments = append(segments, PathSegment{Name: name, Index: index})
	}
	return &RestrictedPath{Raw: raw, Segments: segments}, nil
}

// ValidateRestrictedPath reports whether raw is a fence-clean
// RestrictedJsonPath.
func ValidateRestrictedPath(raw string) bool {
	_, err := ParseRestrictedPath(raw)
	return err == nil
}

// Evaluate resolves the path against decoded JSON data (map[string]any /
// []any trees). Lookup uses own-key semantics only: inherited prototype
// members are never visible, and denied segments can never be produced by
// ParseRestrictedPath. The second result is false when any step is absent
// or has the wrong container type (fail-closed, no partial values).
func (p *RestrictedPath) Evaluate(data any) (any, bool) {
	current := data
	for _, seg := range p.Segments {
		obj, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		next, ok := obj[seg.Name]
		if !ok {
			return nil, false
		}
		current = next
		if seg.Index != nil {
			arr, ok := current.([]any)
			if !ok || *seg.Index >= len(arr) {
				return nil, false
			}
			current = arr[*seg.Index]
		}
	}
	return current, true
}

// EvaluateBinding is the convenience form of Parse+Evaluate for callers
// that hold an unvalidated path string. Invalid paths never resolve.
func EvaluateBinding(path string, data any) (any, bool) {
	parsed, err := ParseRestrictedPath(path)
	if err != nil {
		return nil, false
	}
	return parsed.Evaluate(data)
}

// EvaluateVisibility evaluates a VisibilityCondition against bound data.
// A missing binding resolves to false for eq and true for neq.
func EvaluateVisibility(cond *VisibilityCondition, data any) bool {
	if cond == nil {
		return true
	}
	value, found := EvaluateBinding(cond.BindPath, data)
	if !found {
		return cond.Operator == "neq"
	}
	eq := primitiveEqual(value, cond.EqualsValue)
	if cond.Operator == "neq" {
		return !eq
	}
	return eq
}

// primitiveEqual compares JSON primitives (string/number/bool) across the
// numeric representations produced by encoding/json (float64) and Go
// callers (int kinds). Non-primitives are never equal.
func primitiveEqual(a, b any) bool {
	if af, ok := toFloat64(a); ok {
		bf, bok := toFloat64(b)
		return bok && af == bf
	}
	switch av := a.(type) {
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	}
	return false
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case uint:
		return float64(n), true
	}
	return 0, false
}
