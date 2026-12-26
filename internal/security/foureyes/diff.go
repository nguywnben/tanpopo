// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package foureyes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// JCS diff preview (BR-068-01, TP-IMP-0079): side-by-side row diff of the
// live target state against the proposed change-request payload. Objects
// recurse by sorted key path; arrays and scalars compare as canonical
// JSON values at their path. Rows carry compact JSON renderings of the
// before/after values for the console WhatIfDiffViewer; the viewer owns
// text escaping.
const (
	DiffKindAdded   = "added"
	DiffKindRemoved = "removed"
	DiffKindChanged = "changed"
)

// DiffRow is one changed leaf or subtree in a payload diff.
type DiffRow struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Diff bounds (defense-in-depth; callers also sit behind the global
// body cap): payloads nested deeper than maxDiffDepth or producing
// more than maxDiffRows rows are rejected fail-closed.
const (
	maxDiffDepth = 64
	maxDiffRows  = 1024
)

var errDiffTooDeep = errors.New("foureyes: diff payload nesting exceeds depth cap")
var errDiffTooManyRows = errors.New("foureyes: diff row cap exceeded")

func decodeDiffValue(raw []byte, label string) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("foureyes: %s payload invalid JSON: %v", label, err)
	}
	// Reject trailing data: exactly one JSON value per payload.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("foureyes: %s payload invalid JSON: trailing data", label)
		}
		return nil, fmt.Errorf("foureyes: %s payload invalid JSON: %v", label, err)
	}
	return v, nil
}

// valueDepth returns the nesting depth of a decoded JSON value
// (scalars/arrays/objects); used to enforce maxDiffDepth at decode
// time regardless of which side of the diff carries the deep value.
func valueDepth(v any) int {
	switch t := v.(type) {
	case map[string]any:
		max := 0
		for _, c := range t {
			if d := valueDepth(c); d > max {
				max = d
			}
		}
		return max + 1
	case []any:
		max := 0
		for _, c := range t {
			if d := valueDepth(c); d > max {
				max = d
			}
		}
		return max + 1
	default:
		return 0
	}
}

func compactDiffValue(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(raw)
}

func diffWalk(path string, before, after any, rows *[]DiffRow, depth int) error {
	if depth > maxDiffDepth {
		return errDiffTooDeep
	}
	beforeObj, beforeIsObj := before.(map[string]any)
	afterObj, afterIsObj := after.(map[string]any)
	if beforeIsObj && afterIsObj {
		keys := map[string]struct{}{}
		for k := range beforeObj {
			keys[k] = struct{}{}
		}
		for k := range afterObj {
			keys[k] = struct{}{}
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			if len(*rows) >= maxDiffRows {
				return errDiffTooManyRows
			}
			childPath := k
			if path != "" {
				childPath = path + "." + k
			}
			bv, inBefore := beforeObj[k]
			av, inAfter := afterObj[k]
			switch {
			case inBefore && !inAfter:
				*rows = append(*rows, DiffRow{Path: childPath, Kind: DiffKindRemoved, Before: compactDiffValue(bv)})
			case !inBefore && inAfter:
				*rows = append(*rows, DiffRow{Path: childPath, Kind: DiffKindAdded, After: compactDiffValue(av)})
			default:
				if err := diffWalk(childPath, bv, av, rows, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	beforeJSON := compactDiffValue(before)
	afterJSON := compactDiffValue(after)
	if beforeJSON != afterJSON {
		if len(*rows) >= maxDiffRows {
			return errDiffTooManyRows
		}
		*rows = append(*rows, DiffRow{Path: path, Kind: DiffKindChanged, Before: beforeJSON, After: afterJSON})
	}
	return nil
}

// DiffPayload compares the live target state (currentJSON) against the
// proposed payload (proposedJSON) and returns the changed rows in
// deterministic path order. Identical payloads yield zero rows.
func DiffPayload(currentJSON, proposedJSON []byte) ([]DiffRow, error) {
	before, err := decodeDiffValue(currentJSON, "current")
	if err != nil {
		return nil, err
	}
	after, err := decodeDiffValue(proposedJSON, "proposed")
	if err != nil {
		return nil, err
	}
	if valueDepth(before) > maxDiffDepth || valueDepth(after) > maxDiffDepth {
		return nil, errDiffTooDeep
	}
	var rows []DiffRow
	if err := diffWalk("", before, after, &rows, 0); err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []DiffRow{}
	}
	return rows, nil
}
