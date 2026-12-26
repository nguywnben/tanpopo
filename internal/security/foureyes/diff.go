// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package foureyes

import (
	"bytes"
	"encoding/json"
	"fmt"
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

func decodeDiffValue(raw []byte, label string) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("foureyes: %s payload invalid JSON: %v", label, err)
	}
	return v, nil
}

func compactDiffValue(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(raw)
}

func diffWalk(path string, before, after any, rows *[]DiffRow) {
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
				diffWalk(childPath, bv, av, rows)
			}
		}
		return
	}
	beforeJSON := compactDiffValue(before)
	afterJSON := compactDiffValue(after)
	if beforeJSON != afterJSON {
		*rows = append(*rows, DiffRow{Path: path, Kind: DiffKindChanged, Before: beforeJSON, After: afterJSON})
	}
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
	var rows []DiffRow
	diffWalk("", before, after, &rows)
	if rows == nil {
		rows = []DiffRow{}
	}
	return rows, nil
}
