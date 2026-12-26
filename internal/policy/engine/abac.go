// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Compiled monotonic ABAC chain evaluation (ADR-CAND-09 §4.1, FEAT-063):
// Enterprise -> Org -> OrgUnit -> Project -> Env -> Credential. An
// unconditional FORBID match at any scope denies; otherwise every scope
// that declares PERMIT rules requires at least one true PERMIT. Scopes
// declaring only FORBID rules pass when no FORBID matches. When no
// PERMIT rules exist anywhere, structural ceilings govern (pass).
package engine

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// PolicyTypeABACExpression is the canonical policies.policy_type for
// compiled ABAC rows (rules in expression_ast_jcs, rules_json = {}).
const PolicyTypeABACExpression = "ABAC_EXPRESSION"

// ABAC effects.
const (
	ABACEffectPermit = "PERMIT"
	ABACEffectForbid = "FORBID"
)

// ABACRule is one compiled-able policy-as-code rule row.
type ABACRule struct {
	Effect string `json:"effect"`
	When   string `json:"when"`
}

// ABACLayer binds rules to one hierarchy scope.
type ABACLayer struct {
	ScopeType string     `json:"scope_type"`
	ScopeID   string     `json:"scope_id"`
	Rules     []ABACRule `json:"rules"`
}

// CompiledABACLayer holds pre-compiled programs for one scope.
type CompiledABACLayer struct {
	ScopeType string
	ScopeID   string
	forbids   []*Program
	permits   []*Program
}

// ABACDecision is the chain verdict with non-disclosing deny attribution
// for internal audit/trace metadata (BRULE-030).
type ABACDecision struct {
	Allowed     bool   `json:"allowed"`
	Code        string `json:"code,omitempty"`
	DenyScope   string `json:"deny_scope,omitempty"`
	DenyScopeID string `json:"deny_scope_id,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// ParseABACRules parses a rules_json document of the form
// {"rules":[{"effect":"FORBID","when":"..."}]} for ABAC_EXPRESSION rows.
func ParseABACRules(rulesJSON string) ([]ABACRule, error) {
	var doc struct {
		Rules []ABACRule `json:"rules"`
	}
	if err := json.Unmarshal([]byte(rulesJSON), &doc); err != nil {
		return nil, fmt.Errorf("%w: invalid ABAC rules_json: %v", ErrInvalidPolicyInput, err)
	}
	for i, r := range doc.Rules {
		eff := strings.ToUpper(strings.TrimSpace(r.Effect))
		if eff != ABACEffectPermit && eff != ABACEffectForbid {
			return nil, fmt.Errorf("%w: ABAC rule %d has invalid effect %q (PERMIT|FORBID)", ErrInvalidPolicyInput, i, r.Effect)
		}
		if strings.TrimSpace(r.When) == "" {
			return nil, fmt.Errorf("%w: ABAC rule %d has empty when expression", ErrInvalidPolicyInput, i)
		}
		doc.Rules[i].Effect = eff
	}
	return doc.Rules, nil
}

// EncodeABACRules renders rules back to canonical rules_json.
func EncodeABACRules(rules []ABACRule) (string, error) {
	b, err := json.Marshal(struct {
		Rules []ABACRule `json:"rules"`
	}{Rules: rules})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CompileABACLayer compiles every rule When expression. Any
// *ParseError is wrapped so callers map it to
// 422 invalid_policy_expression with line/column retained.
func CompileABACLayer(layer ABACLayer) (*CompiledABACLayer, error) {
	out := &CompiledABACLayer{ScopeType: layer.ScopeType, ScopeID: layer.ScopeID}
	for _, r := range layer.Rules {
		prog, err := CompileExpr(r.When)
		if err != nil {
			return nil, fmt.Errorf("%w: %s rule in scope %s/%s: %w", ErrInvalidPolicyInput, r.Effect, layer.ScopeType, layer.ScopeID, err)
		}
		switch r.Effect {
		case ABACEffectForbid:
			out.forbids = append(out.forbids, prog)
		case ABACEffectPermit:
			out.permits = append(out.permits, prog)
		}
	}
	return out, nil
}

// CompileABACRules compiles standalone rules (no scope).
func CompileABACRules(rules []ABACRule) ([]*Program, error) {
	progs := make([]*Program, 0, len(rules))
	for _, r := range rules {
		prog, err := CompileExpr(r.When)
		if err != nil {
			return nil, err
		}
		progs = append(progs, prog)
	}
	return progs, nil
}

// EvaluateABAC evaluates the scope chain ancestor-first. FORBID > PERMIT
// is unconditional (BRULE-029).
func EvaluateABAC(layers []*CompiledABACLayer, ctx *EvalContext) ABACDecision {
	anyPermit := false
	for _, l := range layers {
		if l == nil {
			continue
		}
		for _, f := range l.forbids {
			fv, bad := f.EvalE(ctx)
			if bad {
				return ABACDecision{
					Allowed:     false,
					Code:        ErrCodePolicyDenied,
					DenyScope:   l.ScopeType,
					DenyScopeID: l.ScopeID,
					Reason:      "forbid_rule_eval_error",
				}
			}
			if fv {
				return ABACDecision{
					Allowed:     false,
					Code:        ErrCodePolicyDenied,
					DenyScope:   l.ScopeType,
					DenyScopeID: l.ScopeID,
					Reason:      "forbid_rule_matched",
				}
			}
		}
		if len(l.permits) > 0 {
			anyPermit = true
		}
	}
	if !anyPermit {
		return ABACDecision{Allowed: true, Code: "allowed_structural_only"}
	}
	for _, l := range layers {
		if l == nil || len(l.permits) == 0 {
			continue
		}
		ok := false
		for _, pm := range l.permits {
			pv, bad := pm.EvalE(ctx)
			if bad {
				return ABACDecision{
					Allowed:     false,
					Code:        ErrCodePermissionDeniedABAC,
					DenyScope:   l.ScopeType,
					DenyScopeID: l.ScopeID,
					Reason:      "permit_rule_eval_error",
				}
			}
			if pv {
				ok = true
				break
			}
		}
		if !ok {
			return ABACDecision{
				Allowed:     false,
				Code:        ErrCodePermissionDeniedABAC,
				DenyScope:   l.ScopeType,
				DenyScopeID: l.ScopeID,
				Reason:      "permit_rule_not_satisfied",
			}
		}
	}
	return ABACDecision{Allowed: true, Code: "allowed"}
}

// ReferencedFields returns the sorted union of dictionary fields the
// layer's rules reference (request-path population gate input).
func (l *CompiledABACLayer) ReferencedFields() []string {
	if l == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, prog := range append(append([]*Program{}, l.forbids...), l.permits...) {
		for _, f := range prog.ReferencedFields() {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	sort.Strings(out)
	return out
}

// ValidateABACChildWithinAncestors is the write-time expression guard:
// a child PERMIT whose normalized expression is identical to an ancestor
// FORBID is a relaxation attempt (422 policy_relaxation_forbidden). All
// other combinations remain safe by construction because runtime
// evaluation always re-checks the full ancestor chain (ADR-CAND-09 §4.1.3).
func ValidateABACChildWithinAncestors(ancestors []ABACLayer, child ABACLayer) error {
	type ruleKey struct{ effect, normalized string }
	ancestorForbids := map[string]bool{}
	for _, a := range ancestors {
		for _, r := range a.Rules {
			if !strings.EqualFold(strings.TrimSpace(r.Effect), ABACEffectForbid) {
				continue
			}
			prog, err := CompileExpr(r.When)
			if err != nil {
				continue // stored rules were validated at write time; corrupt rows fail closed at runtime compile elsewhere
			}
			ancestorForbids[prog.Normalized] = true
		}
	}
	for _, r := range child.Rules {
		if !strings.EqualFold(strings.TrimSpace(r.Effect), ABACEffectPermit) {
			continue
		}
		prog, err := CompileExpr(r.When)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidPolicyInput, err)
		}
		if ancestorForbids[prog.Normalized] {
			return fmt.Errorf("%w: child PERMIT expression is identical to an ancestor FORBID in scope %s/%s", ErrPolicyRelaxationForbidden, child.ScopeType, child.ScopeID)
		}
	}
	return nil
}
