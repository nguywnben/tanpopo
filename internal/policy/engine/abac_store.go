// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Store integration for ABAC_EXPRESSION policy rows: rules live in the
// policies.expression_ast_jcs column as a tanpopo.expr.v1 document while
// rules_json stays the strict structural document ({} for ABAC rows).
package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ABACExpressionDoc is the canonical expression_ast_jcs payload.
type ABACExpressionDoc struct {
	Dialect string     `json:"dialect"`
	Rules   []ABACRule `json:"rules"`
}

// ParseABACExpressionDoc decodes expression_ast_jcs. "{}" yields no rules.
func ParseABACExpressionDoc(jcs string) ([]ABACRule, error) {
	trimmed := strings.TrimSpace(jcs)
	if trimmed == "" || trimmed == "{}" {
		return nil, nil
	}
	var doc ABACExpressionDoc
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return nil, fmt.Errorf("%w: invalid expression_ast_jcs: %v", ErrInvalidPolicyInput, err)
	}
	if doc.Dialect != "" && doc.Dialect != ExprDialect {
		return nil, fmt.Errorf("%w: unsupported expression dialect %q (want %s)", ErrInvalidPolicyInput, doc.Dialect, ExprDialect)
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

// EncodeABACExpressionDoc renders canonical expression_ast_jcs.
func EncodeABACExpressionDoc(rules []ABACRule) (string, error) {
	b, err := json.Marshal(ABACExpressionDoc{Dialect: ExprDialect, Rules: rules})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// validateABACRulesTx compiles child rules and enforces write-time
// monotonic relaxation rules against enabled ancestor ABAC rows.
func (s *Store) validateABACRulesTx(ctx context.Context, tx *sql.Tx, orgID, scopeType, scopeID, excludePolicyID string, rules []ABACRule) error {
	for _, r := range rules {
		if _, err := CompileExpr(r.When); err != nil {
			return fmt.Errorf("%w: %s rule: %w", ErrInvalidPolicyInput, r.Effect, err)
		}
	}
	ancestors, err := s.loadABACLayersTx(ctx, tx, orgID, excludePolicyID)
	if err != nil {
		return err
	}
	childRank := ScopeHierarchyRank(scopeType)
	var strict []ABACLayer
	for _, a := range ancestors {
		if ScopeHierarchyRank(a.ScopeType) < childRank {
			strict = append(strict, a)
		}
	}
	child := ABACLayer{ScopeType: scopeType, ScopeID: scopeID, Rules: rules}
	if err := ValidateABACChildWithinAncestors(strict, child); err != nil {
		return err
	}
	return nil
}

func (s *Store) loadABACLayersTx(ctx context.Context, tx *sql.Tx, orgID, excludePolicyID string) ([]ABACLayer, error) {
	rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT id, scope_type, scope_id, expression_ast_jcs
		FROM policies
		WHERE org_id = ? AND policy_type = 'ABAC_EXPRESSION' AND enabled = ?
		ORDER BY scope_type, scope_id, id`), orgID, port.BoolVal(s.dialect, true))
	if err != nil {
		return nil, fmt.Errorf("policy: load ABAC layers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ABACLayer
	for rows.Next() {
		var id, scopeType, scopeID, jcs string
		var jcsNull sql.NullString
		if err := rows.Scan(&id, &scopeType, &scopeID, &jcsNull); err != nil {
			return nil, fmt.Errorf("policy: scan ABAC layer: %w", err)
		}
		jcs = jcsNull.String
		if id == excludePolicyID {
			continue
		}
		rules, perr := ParseABACExpressionDoc(jcs)
		if perr != nil {
			return nil, perr
		}
		if len(rules) == 0 {
			continue
		}
		out = append(out, ABACLayer{ScopeType: scopeType, ScopeID: scopeID, Rules: rules})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("policy: iterate ABAC layers: %w", err)
	}
	return out, nil
}

// LoadCompiledABACChain loads and compiles every enabled ABAC_EXPRESSION
// layer for an org, ordered ancestor-first by scope hierarchy rank.
// Used by policy preview/validation surfaces; runtime data-plane chains
// are compiled from ConfigSnapshot by downstream units.
func (s *Store) LoadCompiledABACChain(ctx context.Context, orgID string) ([]*CompiledABACLayer, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("policy: begin ABAC chain tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	layers, err := s.loadABACLayersTx(ctx, tx, orgID, "")
	if err != nil {
		return nil, err
	}
	compiled := make([]*CompiledABACLayer, 0, len(layers))
	for _, l := range layers {
		c, err := CompileABACLayer(l)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, c)
	}
	// Stable ancestor-first ordering by scope rank.
	for i := 1; i < len(compiled); i++ {
		for j := i; j > 0 && ScopeHierarchyRank(compiled[j].ScopeType) < ScopeHierarchyRank(compiled[j-1].ScopeType); j-- {
			compiled[j], compiled[j-1] = compiled[j-1], compiled[j]
		}
	}
	return compiled, nil
}
