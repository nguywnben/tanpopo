// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"sort"
	"strings"
)

// DeltaP is the full LC-18 upgrade-escalation diff (FEAT-107):
// ComputeDeltaP(prevManifest, nextManifest) over categories,
// allowed_egress_hosts, inspect_request_body, max_memory_mib, secret_slots,
// execution_tier, and ui_contributions. Permission-level escalation reuses
// the CT-18 PermissionDelta algebra; categories and UI slots extend it.
type DeltaP struct {
	Permission        PermissionDelta `json:"permission"`
	AddedCategories   []string        `json:"added_categories,omitempty"`
	RemovedCategories []string        `json:"removed_categories,omitempty"`
	AddedUISlots      []string        `json:"added_ui_slots,omitempty"`
	RemovedUISlots    []string        `json:"removed_ui_slots,omitempty"`
}

// IsEmpty reports whether DeltaP == empty (no consent required).
func (d DeltaP) IsEmpty() bool {
	return !d.Permission.HasEscalation() &&
		len(d.AddedCategories) == 0 && len(d.AddedUISlots) == 0
}

// HasEscalation mirrors IsEmpty's negation for handler convenience.
func (d DeltaP) HasEscalation() bool { return !d.IsEmpty() }

// ComputeDeltaP diffs approved vs candidate permission sets plus category
// and UI-slot sets deterministically. Category/slot comparisons are
// case-insensitive for categories and exact for UI slots (host-rendered
// slot ids are canonical lowercase tokens).
func ComputeDeltaP(prevPerms, nextPerms PermissionSet, prevCategories, nextCategories, prevUISlots, nextUISlots []string) DeltaP {
	out := DeltaP{Permission: ComputePermissionDelta(prevPerms, nextPerms)}
	out.AddedCategories, out.RemovedCategories = diffStringSets(normalizeCategories(prevCategories), normalizeCategories(nextCategories))
	out.AddedUISlots, out.RemovedUISlots = diffStringSets(normalizeSlots(prevUISlots), normalizeSlots(nextUISlots))
	return out
}

// ManifestCategories extracts canonical category ids from a validated
// manifest's capability declarations.
func ManifestCategories(m ExtensionManifest) []string {
	out := make([]string, 0, len(m.Capabilities))
	for _, c := range m.Capabilities {
		if t := strings.TrimSpace(strings.ToUpper(c.Type)); t != "" {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// ManifestUISlots extracts declared tanpopo.ui.v1 contribution slots from
// the manifest adapter block (`adapter.uiContributions[].slot`). Absent
// adapter UI contributions yield an empty set.
func ManifestUISlots(m ExtensionManifest) []string {
	if m.Adapter == nil {
		return nil
	}
	raw, ok := m.Adapter["uiContributions"]
	if !ok {
		return nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		obj, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if slot, ok := obj["slot"].(string); ok && strings.TrimSpace(slot) != "" {
			out = append(out, strings.TrimSpace(slot))
		}
	}
	sort.Strings(out)
	return out
}

// ManifestRequiredCompanions extracts integrator-declared companion
// extension requirements from `adapter.requires[]` (canonical package ids
// that must have an enabled installation before staging completes).
func ManifestRequiredCompanions(m ExtensionManifest) []string {
	if m.Adapter == nil {
		return nil
	}
	raw, ok := m.Adapter["requires"]
	if !ok {
		return nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	sort.Strings(out)
	return out
}

func normalizeCategories(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, c := range in {
		tr := strings.TrimSpace(strings.ToUpper(c))
		if tr != "" && !seen[tr] {
			seen[tr] = true
			out = append(out, tr)
		}
	}
	sort.Strings(out)
	return out
}

func normalizeSlots(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, c := range in {
		tr := strings.TrimSpace(c)
		if tr != "" && !seen[tr] {
			seen[tr] = true
			out = append(out, tr)
		}
	}
	sort.Strings(out)
	return out
}

func diffStringSets(prev, next []string) (added, removed []string) {
	prevSet := make(map[string]bool, len(prev))
	for _, p := range prev {
		prevSet[p] = true
	}
	nextSet := make(map[string]bool, len(next))
	for _, n := range next {
		nextSet[n] = true
		if !prevSet[n] {
			added = append(added, n)
		}
	}
	for _, p := range prev {
		if !nextSet[p] {
			removed = append(removed, p)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}
