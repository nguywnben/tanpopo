// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package declarative

import (
	"errors"
	"fmt"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

func validSolutionPack() SolutionPackSpec {
	return SolutionPackSpec{
		ID:      "acme.finance-pack",
		Name:    "Finance Pack",
		Version: "1.2.3",
		Bindings: []SolutionBinding{
			{Slot: "erp_key", Ref: "slot_ref_erp01"},
			{Slot: "crm_key", Ref: "handle_crm02"},
		},
		Steps: []SolutionStep{
			{ID: "configure_erp", Action: "configure_provider"},
			{ID: "enable_guardrail", Action: "enable_extension"},
		},
	}
}

func TestSolutionPackPlanDeterministicDiff(t *testing.T) {
	plan, err := PlanSolutionPack(validSolutionPack())
	if err != nil {
		t.Fatalf("PlanSolutionPack valid pack: %v", err)
	}
	if plan.PackID != "acme.finance-pack" || plan.BindingCount != 2 || plan.StepCount != 2 {
		t.Fatalf("unexpected plan shape: %+v", plan)
	}
	want := []string{
		"bind crm_key -> handle_crm02",
		"bind erp_key -> slot_ref_erp01",
		"step configure_erp: configure_provider",
		"step enable_guardrail: enable_extension",
	}
	if len(plan.DryRunDiff) != len(want) {
		t.Fatalf("diff lines = %v, want %v", plan.DryRunDiff, want)
	}
	for i := range want {
		if plan.DryRunDiff[i] != want[i] {
			t.Fatalf("diff[%d] = %q, want %q (full: %v)", i, plan.DryRunDiff[i], want[i], plan.DryRunDiff)
		}
	}
	if got := validSolutionPack().Category(); got != port.CategorySolutionPack {
		t.Fatalf("Category() = %q, want SOLUTION_PACK", got)
	}
}

func TestSolutionPackRejectsPlaintextSecrets(t *testing.T) {
	for _, badRef := range []string{
		"sk-live-abcdef",
		"https://vault.example.com/secret",
		"AKIAIOSFODNN7EXAMPLE",
		"slot_ref_",
		"slot_ref_has space",
		"Bearer abc123",
	} {
		spec := validSolutionPack()
		spec.Bindings[0].Ref = badRef
		if _, err := PlanSolutionPack(spec); !errors.Is(err, ErrInvalidDeclarativeSpec) {
			t.Fatalf("ref %q must fail closed, got %v", badRef, err)
		}
	}
}

func TestSolutionPackValidationFailClosed(t *testing.T) {
	cases := map[string]func(*SolutionPackSpec){
		"wrong category": func(s *SolutionPackSpec) { s.DeclaredCategory = port.CategoryProviderAdapter },
		"bad id":         func(s *SolutionPackSpec) { s.ID = "Bad ID!" },
		"empty name":     func(s *SolutionPackSpec) { s.Name = " " },
		"bad version":    func(s *SolutionPackSpec) { s.Version = "1.2" },
		"dup slot":       func(s *SolutionPackSpec) { s.Bindings[1].Slot = s.Bindings[0].Slot },
		"bad slot":       func(s *SolutionPackSpec) { s.Bindings[0].Slot = "0slot" },
		"dup step":       func(s *SolutionPackSpec) { s.Steps[1].ID = s.Steps[0].ID },
		"bad action":     func(s *SolutionPackSpec) { s.Steps[0].Action = "Run Shell; rm -rf" },
		"too many steps": func(s *SolutionPackSpec) {
			s.Steps = nil
			for i := 0; i <= MaxSolutionSteps; i++ {
				s.Steps = append(s.Steps, SolutionStep{ID: fmt.Sprintf("s%d", i), Action: "noop_step"})
			}
		},
	}
	for name, mutate := range cases {
		spec := validSolutionPack()
		mutate(&spec)
		if _, err := PlanSolutionPack(spec); !errors.Is(err, ErrInvalidDeclarativeSpec) {
			t.Fatalf("%s: expected ErrInvalidDeclarativeSpec, got %v", name, err)
		}
	}
	// Explicit SOLUTION_PACK category is accepted.
	spec := validSolutionPack()
	spec.DeclaredCategory = port.CategorySolutionPack
	if _, err := PlanSolutionPack(spec); err != nil {
		t.Fatalf("explicit SOLUTION_PACK must pass: %v", err)
	}
}
