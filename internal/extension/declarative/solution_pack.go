// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package declarative

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

// TP-IMP-0085 Category #12 SOLUTION_PACK (DOC-11 §1.1, FEAT-147,
// BRULE-054): a pure-declarative Tier-1 blueprint with zero runtime
// code. Packs bind logical secret slots to opaque SecretSlotRef
// handles only — plaintext secret material in a pack fails validation
// closed — and produce a deterministic dry-run diff before any host
// mutation is attempted.

var (
	solutionIDRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	solutionSlotRe   = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	solutionActionRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	solutionRefRe    = regexp.MustCompile(`^(slot_ref_|handle_)[A-Za-z0-9_-]{1,80}$`)
	solutionSemverRe = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
)

const (
	// MaxSolutionBindings bounds blueprint secret-slot bindings.
	MaxSolutionBindings = 64
	// MaxSolutionSteps bounds blueprint steps (aligned with the
	// declarative operator budget).
	MaxSolutionSteps = MaxOperatorSteps
)

// SolutionBinding binds one logical slot to an opaque secret ref.
type SolutionBinding struct {
	Slot string `yaml:"slot" json:"slot"`
	Ref  string `yaml:"ref" json:"ref"`
}

// SolutionStep is one ordered blueprint action.
type SolutionStep struct {
	ID     string `yaml:"id" json:"id"`
	Action string `yaml:"action" json:"action"`
}

// SolutionPackSpec is the validated Category #12 blueprint shape.
type SolutionPackSpec struct {
	// DeclaredCategory, when set, must be SOLUTION_PACK; Tier-2/Tier-3
	// values fail closed because packs execute zero runtime code.
	DeclaredCategory port.ExtensionCategory `yaml:"category" json:"category"`
	ID               string                 `yaml:"id" json:"id"`
	Name             string                 `yaml:"name" json:"name"`
	Version          string                 `yaml:"version" json:"version"`
	Bindings         []SolutionBinding      `yaml:"bindings" json:"bindings"`
	Steps            []SolutionStep         `yaml:"steps" json:"steps"`
}

// Category returns the canonical pack category.
func (s SolutionPackSpec) Category() port.ExtensionCategory {
	return port.CategorySolutionPack
}

// SolutionPlan is the deterministic dry-run result for a valid pack.
type SolutionPlan struct {
	PackID       string
	BindingCount int
	StepCount    int
	// DryRunDiff lists bindings (sorted by slot) then steps (in
	// blueprint order) as "bind <slot> -> <ref>" / "step <id>: <action>".
	DryRunDiff []string
}

// Validate checks the blueprint structurally without building a plan.
func (s SolutionPackSpec) Validate() error {
	_, err := PlanSolutionPack(s)
	return err
}

// PlanSolutionPack validates the blueprint and returns its dry-run
// plan. Any plaintext-secret-looking ref, duplicate slot/step ID,
// malformed version, or non-declarative category fails closed.
func PlanSolutionPack(spec SolutionPackSpec) (SolutionPlan, error) {
	if spec.DeclaredCategory != "" && spec.DeclaredCategory != port.CategorySolutionPack {
		return SolutionPlan{}, fmt.Errorf("%w: SOLUTION_PACK is pure-declarative Tier-1 only, got category %q", ErrInvalidDeclarativeSpec, spec.DeclaredCategory)
	}
	if !solutionIDRe.MatchString(spec.ID) {
		return SolutionPlan{}, fmt.Errorf("%w: solution pack id %q is malformed", ErrInvalidDeclarativeSpec, spec.ID)
	}
	if strings.TrimSpace(spec.Name) == "" {
		return SolutionPlan{}, fmt.Errorf("%w: solution pack name is required", ErrInvalidDeclarativeSpec)
	}
	if !solutionSemverRe.MatchString(spec.Version) {
		return SolutionPlan{}, fmt.Errorf("%w: solution pack version %q must be a bare semver", ErrInvalidDeclarativeSpec, spec.Version)
	}
	if len(spec.Bindings) > MaxSolutionBindings {
		return SolutionPlan{}, fmt.Errorf("%w: solution pack bindings %d exceed max %d", ErrInvalidDeclarativeSpec, len(spec.Bindings), MaxSolutionBindings)
	}
	if len(spec.Steps) > MaxSolutionSteps {
		return SolutionPlan{}, fmt.Errorf("%w: solution pack steps %d exceed max %d", ErrInvalidDeclarativeSpec, len(spec.Steps), MaxSolutionSteps)
	}

	seenSlots := make(map[string]struct{}, len(spec.Bindings))
	for _, b := range spec.Bindings {
		if !solutionSlotRe.MatchString(b.Slot) {
			return SolutionPlan{}, fmt.Errorf("%w: solution binding slot %q is malformed", ErrInvalidDeclarativeSpec, b.Slot)
		}
		if _, dup := seenSlots[b.Slot]; dup {
			return SolutionPlan{}, fmt.Errorf("%w: duplicate solution binding slot %q", ErrInvalidDeclarativeSpec, b.Slot)
		}
		seenSlots[b.Slot] = struct{}{}
		if !solutionRefRe.MatchString(b.Ref) {
			return SolutionPlan{}, fmt.Errorf("%w: solution binding %q must reference an opaque slot_ref_/handle_ (plaintext secrets prohibited)", ErrInvalidDeclarativeSpec, b.Slot)
		}
	}

	seenSteps := make(map[string]struct{}, len(spec.Steps))
	for _, st := range spec.Steps {
		if !solutionSlotRe.MatchString(st.ID) {
			return SolutionPlan{}, fmt.Errorf("%w: solution step id %q is malformed", ErrInvalidDeclarativeSpec, st.ID)
		}
		if _, dup := seenSteps[st.ID]; dup {
			return SolutionPlan{}, fmt.Errorf("%w: duplicate solution step id %q", ErrInvalidDeclarativeSpec, st.ID)
		}
		seenSteps[st.ID] = struct{}{}
		if !solutionActionRe.MatchString(st.Action) {
			return SolutionPlan{}, fmt.Errorf("%w: solution step %q action %q is malformed", ErrInvalidDeclarativeSpec, st.ID, st.Action)
		}
	}

	sortedBindings := append([]SolutionBinding(nil), spec.Bindings...)
	sort.Slice(sortedBindings, func(i, j int) bool { return sortedBindings[i].Slot < sortedBindings[j].Slot })
	plan := SolutionPlan{
		PackID:       spec.ID,
		BindingCount: len(spec.Bindings),
		StepCount:    len(spec.Steps),
	}
	for _, b := range sortedBindings {
		plan.DryRunDiff = append(plan.DryRunDiff, fmt.Sprintf("bind %s -> %s", b.Slot, b.Ref))
	}
	for _, st := range spec.Steps {
		plan.DryRunDiff = append(plan.DryRunDiff, fmt.Sprintf("step %s: %s", st.ID, st.Action))
	}
	return plan, nil
}
