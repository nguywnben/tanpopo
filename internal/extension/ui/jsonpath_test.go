// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import "testing"

func TestParseRestrictedPathAcceptsGrammar(t *testing.T) {
	for _, raw := range []string{
		"$.name",
		"$.settings.name",
		"$.rows[0].name",
		"$.a.b.c.d.e.f.g.h",
		"$.items[999]",
	} {
		if _, err := ParseRestrictedPath(raw); err != nil {
			t.Errorf("%q: unexpected rejection: %v", raw, err)
		}
	}
}

func TestParseRestrictedPathRejectsFenceViolations(t *testing.T) {
	for _, raw := range []string{
		"",
		"$",
		"name",
		"$.a..b",
		"$..name",
		"$.settings[?(@.admin)]",
		"$.settings.__proto__",
		"$.settings.__proto__.polluted",
		"$.constructor",
		"$.a.constructor.prototype",
		"$.a.prototype",
		"$.a.b.c.d.e.f.g.h.i",
		"$.items[1000]",
		"$.items[-1]",
		"$.items[*]",
		"$.1abc",
		"$.a b",
		"$.a['b']",
		"$.a[0][1]",
	} {
		if _, err := ParseRestrictedPath(raw); err == nil {
			t.Errorf("%q: expected rejection", raw)
		}
		if ValidateRestrictedPath(raw) {
			t.Errorf("%q: ValidateRestrictedPath = true, want false", raw)
		}
	}
}

func TestEvaluateBindingOwnKeysOnly(t *testing.T) {
	data := map[string]any{
		"settings": map[string]any{"name": "acme", "enabled": true},
		"rows":     []any{map[string]any{"id": "r1"}, map[string]any{"id": "r2"}},
	}
	value, ok := EvaluateBinding("$.settings.name", data)
	if !ok || value != "acme" {
		t.Fatalf("settings.name = %v,%v", value, ok)
	}
	value, ok = EvaluateBinding("$.rows[1].id", data)
	if !ok || value != "r2" {
		t.Fatalf("rows[1].id = %v,%v", value, ok)
	}
	for _, path := range []string{"$.settings.missing", "$.rows[9].id", "$.settings.__proto__", "$.missing.deep", "$.rows.id"} {
		if _, ok := EvaluateBinding(path, data); ok {
			t.Errorf("%q resolved unexpectedly", path)
		}
	}
}

func TestEvaluateVisibility(t *testing.T) {
	data := map[string]any{"settings": map[string]any{"enabled": true, "mode": "auto", "count": float64(3)}}
	cases := []struct {
		cond *VisibilityCondition
		want bool
	}{
		{nil, true},
		{&VisibilityCondition{BindPath: "$.settings.enabled", Operator: "eq", EqualsValue: true}, true},
		{&VisibilityCondition{BindPath: "$.settings.enabled", Operator: "eq", EqualsValue: false}, false},
		{&VisibilityCondition{BindPath: "$.settings.enabled", Operator: "neq", EqualsValue: false}, true},
		{&VisibilityCondition{BindPath: "$.settings.mode", Operator: "eq", EqualsValue: "auto"}, true},
		{&VisibilityCondition{BindPath: "$.settings.count", Operator: "eq", EqualsValue: 3}, true},
		{&VisibilityCondition{BindPath: "$.settings.absent", Operator: "eq", EqualsValue: "x"}, false},
		{&VisibilityCondition{BindPath: "$.settings.absent", Operator: "neq", EqualsValue: "x"}, true},
		{&VisibilityCondition{BindPath: "$.__proto__", Operator: "eq", EqualsValue: "x"}, false},
	}
	for i, tc := range cases {
		if got := EvaluateVisibility(tc.cond, data); got != tc.want {
			t.Errorf("case %d: got %v want %v", i, got, tc.want)
		}
	}
}
