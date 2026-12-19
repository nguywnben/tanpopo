// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// PolicyRecord is a persisted row from the policies table.
type PolicyRecord struct {
	ID               string
	OrgID            string
	ScopeType        string
	ScopeID          string
	PolicyType       string
	FailureMode      string
	RulesJSON        string
	ParsedRules      snapshot.PolicyRulesView
	ExpressionASTJCS string
	Enabled          bool
	Version          int64
	CreatedAtMs      int64
	UpdatedAtMs      int64
}

// CreatePolicyParams specifies inputs for creating a scoped policy row.
type CreatePolicyParams struct {
	ID               string
	OrgID            string
	ScopeType        string
	ScopeID          string
	PolicyType       string
	FailureMode      string
	RulesJSON        string
	ExpressionASTJCS string
	Enabled          bool
	ActorKind        string
	ActorID          string
	EntryPoint       string
	RequestID        *string
	AncestorProjID   string
	AncestorEnvID    string
}

// UpdatePolicyParams specifies inputs for optimistic-locked policy updates.
type UpdatePolicyParams struct {
	FailureMode      *string
	RulesJSON        *string
	ExpressionASTJCS *string
	Enabled          *bool
	ActorKind        string
	ActorID          string
	EntryPoint       string
	RequestID        *string
	AncestorProjID   string
	AncestorEnvID    string
}

// Store persists scoped policies in SQLite/PostgreSQL with write-time Monotonic Narrowing,
// optimistic concurrency, config_changelog notifications, and governance audit logging.
type Store struct {
	db      *sql.DB
	dialect port.Dialect
	audit   port.TxAuditSink
	nowMs   func() int64
}

// StoreConfig configures the policy Store.
type StoreConfig struct {
	DB    *sql.DB
	Audit port.AuditSink
	NowMs func() int64
}

// NewStore constructs a transactional dual-DB policy Store.
func NewStore(cfg StoreConfig) (*Store, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	if cfg.Audit == nil {
		return nil, fmt.Errorf("%w: non-nil port.TxAuditSink is required", port.ErrInvalidInput)
	}
	txAudit, ok := cfg.Audit.(port.TxAuditSink)
	if !ok {
		return nil, fmt.Errorf("%w: Audit must implement port.TxAuditSink", port.ErrInvalidInput)
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Store{
		db:      cfg.DB,
		dialect: port.DetectDialect(context.Background(), cfg.DB),
		audit:   txAudit,
		nowMs:   nowFn,
	}, nil
}

// CreatePolicy validates strict ancestor narrowing inside a transaction, rejects child
// relaxations with ErrPolicyRelaxationForbidden (recording a governance AuditEvent),
// inserts the policy row, and bumps config_changelog.
func (s *Store) CreatePolicy(ctx context.Context, p CreatePolicyParams) (*PolicyRecord, error) {
	orgID := strings.TrimSpace(p.OrgID)
	scopeType := strings.ToUpper(strings.TrimSpace(p.ScopeType))
	scopeID := strings.TrimSpace(p.ScopeID)
	policyType := strings.ToUpper(strings.TrimSpace(p.PolicyType))
	failMode := strings.ToUpper(strings.TrimSpace(p.FailureMode))
	if failMode == "" {
		failMode = snapshot.PolicyFailureClosed
	}
	if orgID == "" || scopeID == "" || ScopeHierarchyRank(scopeType) == 0 || !isValidPolicyType(policyType) {
		return nil, fmt.Errorf("%w: missing or invalid org_id, scope_type, scope_id, or policy_type", ErrInvalidPolicyInput)
	}
	parsedRules, err := snapshot.ParsePolicyRulesJSONStrict(p.RulesJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPolicyInput, err)
	}

	policyID := strings.TrimSpace(p.ID)
	if policyID == "" {
		policyID = idgen.MustNew(idgen.PrefixPolicy)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("policy: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}

	ancestors, ancFailClosed, err := loadAncestorLayersTx(ctx, tx, s.dialect, orgID, scopeType, scopeID, p.AncestorProjID, p.AncestorEnvID, "")
	if err != nil {
		return nil, err
	}
	cand := CandidatePolicy{
		ScopeType:   scopeType,
		ScopeID:     scopeID,
		PolicyType:  policyType,
		FailureMode: failMode,
		Rules:       parsedRules,
	}
	if vErr := ValidateChildPolicyWithinAncestors(ancestors, ancFailClosed, cand); vErr != nil {
		_ = tx.Rollback()
		if errors.Is(vErr, ErrPolicyRelaxationForbidden) {
			s.emitViolationAudit(ctx, orgID, policyID, scopeType, scopeID, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, vErr.Error())
		}
		return nil, vErr
	}

	exprJCS := "{}"
	if policyType == PolicyTypeABACExpression {
		rules, perr := ParseABACExpressionDoc(p.ExpressionASTJCS)
		if perr != nil {
			_ = tx.Rollback()
			return nil, perr
		}
		if len(rules) == 0 {
			_ = tx.Rollback()
			return nil, fmt.Errorf("%w: ABAC_EXPRESSION policy requires at least one rule in expression_ast_jcs", ErrInvalidPolicyInput)
		}
		if verr := s.validateABACRulesTx(ctx, tx, orgID, scopeType, scopeID, policyID, rules); verr != nil {
			_ = tx.Rollback()
			if errors.Is(verr, ErrPolicyRelaxationForbidden) {
				s.emitViolationAudit(ctx, orgID, policyID, scopeType, scopeID, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, verr.Error())
			}
			return nil, verr
		}
		encoded, eerr := EncodeABACExpressionDoc(rules)
		if eerr != nil {
			_ = tx.Rollback()
			return nil, eerr
		}
		exprJCS = encoded
	} else if strings.TrimSpace(p.ExpressionASTJCS) != "" && strings.TrimSpace(p.ExpressionASTJCS) != "{}" {
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: expression_ast_jcs is only permitted on ABAC_EXPRESSION policies", ErrInvalidPolicyInput)
	}

	now := s.nowMs()
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO policies (
			id, org_id, scope_type, scope_id, policy_type,
			failure_mode, rules_json, expression_ast_jcs, enabled, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`),
		policyID, orgID, scopeType, scopeID, policyType,
		failMode, p.RulesJSON, exprJCS, port.BoolVal(s.dialect, p.Enabled), now, now,
	); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, port.ErrAlreadyExists
		}
		return nil, fmt.Errorf("policy: insert policy: %w", err)
	}

	if err := appendPolicyChangelogTx(ctx, tx, s.dialect, orgID, policyID, port.MutationUpsert, now); err != nil {
		return nil, err
	}
	if err := s.emitPolicyMutationAuditTx(ctx, tx, orgID, policyID, scopeType, scopeID, policyType, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, "policy.created", now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("policy: commit create: %w", err)
	}

	return &PolicyRecord{
		ID:               policyID,
		OrgID:            orgID,
		ScopeType:        scopeType,
		ScopeID:          scopeID,
		PolicyType:       policyType,
		FailureMode:      failMode,
		RulesJSON:        p.RulesJSON,
		ExpressionASTJCS: exprJCS,
		ParsedRules:      parsedRules,
		Enabled:          p.Enabled,
		Version:          1,
		CreatedAtMs:      now,
		UpdatedAtMs:      now,
	}, nil
}

// UpdatePolicy applies an optimistic-locked policy update with Monotonic Narrowing checks.
func (s *Store) UpdatePolicy(ctx context.Context, orgID, policyID string, expectedVersion int64, p UpdatePolicyParams) (*PolicyRecord, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(policyID) == "" || expectedVersion < 1 {
		return nil, ErrInvalidPolicyInput
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("policy: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}

	cur, err := getPolicyTx(ctx, tx, s.dialect, orgID, policyID)
	if err != nil {
		return nil, err
	}
	if cur.Version != expectedVersion {
		return nil, port.ErrVersionConflict
	}

	nextFailMode := cur.FailureMode
	if p.FailureMode != nil {
		nextFailMode = strings.ToUpper(strings.TrimSpace(*p.FailureMode))
		if nextFailMode != snapshot.PolicyFailureClosed && nextFailMode != snapshot.PolicyFailureOpen {
			return nil, fmt.Errorf("%w: invalid failure_mode %q", ErrInvalidPolicyInput, *p.FailureMode)
		}
	}
	nextRulesJSON := cur.RulesJSON
	nextParsed := cur.ParsedRules
	if p.RulesJSON != nil {
		parsed, perr := snapshot.ParsePolicyRulesJSONStrict(*p.RulesJSON)
		if perr != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPolicyInput, perr)
		}
		nextRulesJSON = *p.RulesJSON
		nextParsed = parsed
	}
	nextEnabled := cur.Enabled
	if p.Enabled != nil {
		nextEnabled = *p.Enabled
	}
	nextExprJCS := cur.ExpressionASTJCS
	if p.ExpressionASTJCS != nil {
		if cur.PolicyType != PolicyTypeABACExpression {
			return nil, fmt.Errorf("%w: expression_ast_jcs is only permitted on ABAC_EXPRESSION policies", ErrInvalidPolicyInput)
		}
		rules, perr := ParseABACExpressionDoc(*p.ExpressionASTJCS)
		if perr != nil {
			return nil, perr
		}
		if len(rules) == 0 {
			return nil, fmt.Errorf("%w: ABAC_EXPRESSION policy requires at least one rule in expression_ast_jcs", ErrInvalidPolicyInput)
		}
		if verr := s.validateABACRulesTx(ctx, tx, orgID, cur.ScopeType, cur.ScopeID, cur.ID, rules); verr != nil {
			_ = tx.Rollback()
			if errors.Is(verr, ErrPolicyRelaxationForbidden) {
				s.emitViolationAudit(ctx, orgID, policyID, cur.ScopeType, cur.ScopeID, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, verr.Error())
			}
			return nil, verr
		}
		encoded, eerr := EncodeABACExpressionDoc(rules)
		if eerr != nil {
			return nil, eerr
		}
		nextExprJCS = encoded
	}

	if nextEnabled {
		ancestors, ancFailClosed, err := loadAncestorLayersTx(ctx, tx, s.dialect, orgID, cur.ScopeType, cur.ScopeID, p.AncestorProjID, p.AncestorEnvID, cur.ID)
		if err != nil {
			return nil, err
		}
		cand := CandidatePolicy{
			ScopeType:   cur.ScopeType,
			ScopeID:     cur.ScopeID,
			PolicyType:  cur.PolicyType,
			FailureMode: nextFailMode,
			Rules:       nextParsed,
		}
		if vErr := ValidateChildPolicyWithinAncestors(ancestors, ancFailClosed, cand); vErr != nil {
			_ = tx.Rollback()
			if errors.Is(vErr, ErrPolicyRelaxationForbidden) {
				s.emitViolationAudit(ctx, orgID, policyID, cur.ScopeType, cur.ScopeID, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, vErr.Error())
			}
			return nil, vErr
		}
	}

	now := s.nowMs()
	res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE policies
		SET failure_mode = ?, rules_json = ?, expression_ast_jcs = ?, enabled = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		nextFailMode, nextRulesJSON, nextExprJCS, port.BoolVal(s.dialect, nextEnabled), now, orgID, policyID, expectedVersion,
	)
	if err != nil {
		return nil, fmt.Errorf("policy: update policy: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return nil, port.ErrVersionConflict
	}

	if err := appendPolicyChangelogTx(ctx, tx, s.dialect, orgID, policyID, port.MutationUpsert, now); err != nil {
		return nil, err
	}
	if err := s.emitPolicyMutationAuditTx(ctx, tx, orgID, policyID, cur.ScopeType, cur.ScopeID, cur.PolicyType, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, "policy.updated", now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("policy: commit update: %w", err)
	}

	cur.FailureMode = nextFailMode
	cur.RulesJSON = nextRulesJSON
	cur.ExpressionASTJCS = nextExprJCS
	cur.ParsedRules = nextParsed
	cur.Enabled = nextEnabled
	cur.Version++
	cur.UpdatedAtMs = now
	return cur, nil
}

// GetPolicy retrieves a tenant-isolated policy by (orgID, policyID).
func (s *Store) GetPolicy(ctx context.Context, orgID, policyID string) (*PolicyRecord, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	return getPolicyTx(ctx, tx, s.dialect, orgID, policyID)
}

func getPolicyTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, orgID, policyID string) (*PolicyRecord, error) {
	var (
		rec         PolicyRecord
		enabledBool port.FlexBool
	)
	var exprJCS sql.NullString
	err := tx.QueryRowContext(ctx, port.Rebind(dialect, `
		SELECT id, org_id, scope_type, scope_id, policy_type,
		       failure_mode, rules_json, expression_ast_jcs, enabled, version, created_at_ms, updated_at_ms
		FROM policies
		WHERE org_id = ? AND id = ?`), orgID, policyID,
	).Scan(
		&rec.ID, &rec.OrgID, &rec.ScopeType, &rec.ScopeID, &rec.PolicyType,
		&rec.FailureMode, &rec.RulesJSON, &exprJCS, &enabledBool, &rec.Version, &rec.CreatedAtMs, &rec.UpdatedAtMs,
	)
	rec.ExpressionASTJCS = exprJCS.String
	if rec.ExpressionASTJCS == "" {
		rec.ExpressionASTJCS = "{}"
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, port.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("policy: query policy: %w", err)
	}
	rec.Enabled = bool(enabledBool)
	rec.ParsedRules, err = snapshot.ParsePolicyRulesJSONStrict(rec.RulesJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPolicyEngineUnavailable, err)
	}
	return &rec, nil
}

// UpdateScopePolicies atomically replaces the rules on every policy row in a scope.
// The Admin effective-policy document is a scope-wide view; updating only one
// row would leave stale same-scope rules active in the other rows.
func (s *Store) UpdateScopePolicies(ctx context.Context, orgID, scopeType, scopeID string, expectedVersion int64, p UpdatePolicyParams) (*PolicyRecord, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(scopeType) == "" || strings.TrimSpace(scopeID) == "" || expectedVersion < 1 || p.RulesJSON == nil {
		return nil, ErrInvalidPolicyInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("policy: begin scope update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}

	type scopeRow struct {
		id, policyType, failureMode string
		enabled                     bool
		version                     int64
	}
	rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `SELECT id, policy_type, failure_mode, enabled, version FROM policies WHERE org_id = ? AND scope_type = ? AND scope_id = ? ORDER BY policy_type, id`), orgID, scopeType, scopeID)
	if err != nil {
		return nil, fmt.Errorf("policy: list scope rows: %w", err)
	}
	var existing []scopeRow
	var scopeVersion int64
	for rows.Next() {
		var row scopeRow
		var enabled port.FlexBool
		if err := rows.Scan(&row.id, &row.policyType, &row.failureMode, &enabled, &row.version); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("policy: scan scope row: %w", err)
		}
		row.enabled = bool(enabled)
		scopeVersion += row.version
		existing = append(existing, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("policy: iterate scope rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(existing) < 2 {
		return nil, ErrInvalidPolicyInput
	}
	if scopeVersion != expectedVersion {
		return nil, port.ErrVersionConflict
	}
	parsed, err := snapshot.ParsePolicyRulesJSONStrict(*p.RulesJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPolicyInput, err)
	}

	targetRows := make([]scopeRow, 0, len(existing))
	for _, row := range existing {
		if row.policyType == snapshot.PolicyTypeResponseCache && !parsed.HasResponseCache {
			continue
		}
		targetRows = append(targetRows, row)
	}
	if len(targetRows) == 0 {
		return nil, ErrInvalidPolicyInput
	}

	if p.ExpressionASTJCS != nil {
		rules, perr := ParseABACExpressionDoc(*p.ExpressionASTJCS)
		if perr != nil {
			return nil, perr
		}
		if len(rules) == 0 {
			return nil, fmt.Errorf("%w: ABAC_EXPRESSION policy requires at least one rule in expression_ast_jcs", ErrInvalidPolicyInput)
		}
		hasABACRow := false
		for _, row := range targetRows {
			if row.policyType == PolicyTypeABACExpression {
				hasABACRow = true
				break
			}
		}
		if !hasABACRow {
			return nil, fmt.Errorf("%w: expression_ast_jcs requires an ABAC_EXPRESSION row in the target scope", ErrInvalidPolicyInput)
		}
		if verr := s.validateABACRulesTx(ctx, tx, orgID, scopeType, scopeID, "", rules); verr != nil {
			_ = tx.Rollback()
			return nil, verr
		}
		encoded, eerr := EncodeABACExpressionDoc(rules)
		if eerr != nil {
			return nil, eerr
		}
		*p.ExpressionASTJCS = encoded
	}

	for _, row := range targetRows {
		if row.enabled {
			ancestors, ancestorFailClosed, err := loadAncestorLayersTx(ctx, tx, s.dialect, orgID, scopeType, scopeID, p.AncestorProjID, p.AncestorEnvID, row.id)
			if err != nil {
				return nil, err
			}
			candidate := CandidatePolicy{ScopeType: scopeType, ScopeID: scopeID, PolicyType: row.policyType, FailureMode: row.failureMode, Rules: parsed}
			if err := ValidateChildPolicyWithinAncestors(ancestors, ancestorFailClosed, candidate); err != nil {
				_ = tx.Rollback()
				if errors.Is(err, ErrPolicyRelaxationForbidden) {
					s.emitViolationAudit(ctx, orgID, row.id, scopeType, scopeID, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, err.Error())
				}
				return nil, err
			}
		}
	}

	now := s.nowMs()
	var result *PolicyRecord
	updSQL := port.Rebind(s.dialect, `UPDATE policies SET rules_json = ?, version = version + 1, updated_at_ms = ? WHERE org_id = ? AND id = ? AND version = ?`)
	for _, row := range targetRows {
		res, err := tx.ExecContext(ctx, updSQL, *p.RulesJSON, now, orgID, row.id, row.version)
		if err != nil {
			return nil, fmt.Errorf("policy: update scope row: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return nil, port.ErrVersionConflict
		}
		if p.ExpressionASTJCS != nil && row.policyType == PolicyTypeABACExpression {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE policies SET expression_ast_jcs = ? WHERE org_id = ? AND id = ?`), *p.ExpressionASTJCS, orgID, row.id); err != nil {
				return nil, fmt.Errorf("policy: update scope ABAC expression: %w", err)
			}
		}
		if err := appendPolicyChangelogTx(ctx, tx, s.dialect, orgID, row.id, port.MutationUpsert, now); err != nil {
			return nil, err
		}
		if err := s.emitPolicyMutationAuditTx(ctx, tx, orgID, row.id, scopeType, scopeID, row.policyType, p.ActorKind, p.ActorID, p.EntryPoint, p.RequestID, "policy.updated", now); err != nil {
			return nil, err
		}
		if result == nil {
			result = &PolicyRecord{ID: row.id, OrgID: orgID, ScopeType: scopeType, ScopeID: scopeID, PolicyType: row.policyType, FailureMode: row.failureMode, RulesJSON: *p.RulesJSON, ParsedRules: parsed, Enabled: row.enabled}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("policy: commit scope update: %w", err)
	}
	if result != nil {
		result.Version = scopeVersion + int64(len(targetRows))
		result.UpdatedAtMs = now
	}
	return result, nil
}

func loadAncestorLayersTx(
	ctx context.Context,
	tx *sql.Tx,
	dialect port.Dialect,
	orgID, childScopeType, childScopeID, hintProjID, hintEnvID, excludePolicyID string,
) ([]ScopedLayer, bool, error) {
	var layers []ScopedLayer
	var ancFailClosed bool

	// Load and validate organization existence and baseline min_plugin_trust.
	var orgMinTrust string
	err := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT min_plugin_trust FROM organizations WHERE id = ?`), orgID).Scan(&orgMinTrust)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, port.ErrNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("policy: load org baseline: %w", err)
	}
	if strings.TrimSpace(orgMinTrust) != "" {
		layers = append(layers, ScopedLayer{
			ScopeType: snapshot.PolicyScopeOrg,
			ScopeID:   orgID,
			Baseline:  true,
			Rules:     snapshot.PolicyRulesView{MinPluginTrust: orgMinTrust},
		})
	}

	hintProj := strings.TrimSpace(hintProjID)
	hintEnv := strings.TrimSpace(hintEnvID)
	var projID, envID string

	// Authoritatively validate target scope existence/ownership within orgID and derive ancestors from relational hierarchy.
	switch childScopeType {
	case snapshot.PolicyScopeOrg:
		if childScopeID != orgID {
			return nil, false, fmt.Errorf("%w: ORG scope_id %q must match org_id %q", ErrInvalidPolicyInput, childScopeID, orgID)
		}
	case snapshot.PolicyScopeProject:
		var exists int
		qerr := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT 1 FROM projects WHERE org_id = ? AND id = ?`), orgID, childScopeID).Scan(&exists)
		if errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, port.ErrNotFound
		}
		if qerr != nil {
			return nil, false, fmt.Errorf("policy: verify project scope: %w", qerr)
		}
		projID = childScopeID
		if hintProj != "" && hintProj != projID {
			return nil, false, fmt.Errorf("%w: conflicting project hint %q", ErrInvalidPolicyInput, hintProj)
		}
	case snapshot.PolicyScopeEnv:
		envID = childScopeID
		var pid string
		qerr := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT project_id FROM environments WHERE org_id = ? AND id = ?`), orgID, envID).Scan(&pid)
		if errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, port.ErrNotFound
		}
		if qerr != nil {
			return nil, false, fmt.Errorf("policy: verify environment scope: %w", qerr)
		}
		projID = pid
		if hintProj != "" && hintProj != projID {
			return nil, false, fmt.Errorf("%w: conflicting project hint %q", ErrInvalidPolicyInput, hintProj)
		}
		if hintEnv != "" && hintEnv != envID {
			return nil, false, fmt.Errorf("%w: conflicting environment hint %q", ErrInvalidPolicyInput, hintEnv)
		}
	case snapshot.PolicyScopeVirtualKey:
		var pid, eid string
		qerr := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT project_id, env_id FROM virtual_keys WHERE org_id = ? AND id = ?`), orgID, childScopeID).Scan(&pid, &eid)
		if errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, port.ErrNotFound
		}
		if qerr != nil {
			return nil, false, fmt.Errorf("policy: verify virtual_key scope: %w", qerr)
		}
		projID = pid
		envID = eid
		if hintProj != "" && hintProj != projID {
			return nil, false, fmt.Errorf("%w: conflicting project hint %q", ErrInvalidPolicyInput, hintProj)
		}
		if hintEnv != "" && hintEnv != envID {
			return nil, false, fmt.Errorf("%w: conflicting environment hint %q", ErrInvalidPolicyInput, hintEnv)
		}
	default:
		return nil, false, fmt.Errorf("%w: unknown scope_type %q", ErrInvalidPolicyInput, childScopeType)
	}

	if projID != "" && ScopeHierarchyRank(childScopeType) >= ScopeHierarchyRank(snapshot.PolicyScopeProject) {
		var enforcedReg sql.NullString
		qerr := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT enforced_region FROM projects WHERE org_id = ? AND id = ?`), orgID, projID).Scan(&enforcedReg)
		if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, fmt.Errorf("policy: load project enforced_region: %w", qerr)
		}
		if qerr == nil && enforcedReg.Valid && strings.TrimSpace(enforcedReg.String) != "" {
			layers = append(layers, ScopedLayer{
				ScopeType: snapshot.PolicyScopeProject,
				ScopeID:   projID,
				Baseline:  true,
				Rules: snapshot.PolicyRulesView{
					HasAllowedDataRegions: true,
					AllowedDataRegions:    []string{strings.ToUpper(strings.TrimSpace(enforcedReg.String))},
				},
			})
		}
	}

	if envID != "" && ScopeHierarchyRank(childScopeType) >= ScopeHierarchyRank(snapshot.PolicyScopeEnv) {
		var reqTested port.FlexBool
		qerr := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT require_tested_caps FROM environments WHERE org_id = ? AND id = ?`), orgID, envID).Scan(&reqTested)
		if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, fmt.Errorf("policy: load environment require_tested_caps: %w", qerr)
		}
		if qerr == nil && bool(reqTested) {
			layers = append(layers, ScopedLayer{
				ScopeType: snapshot.PolicyScopeEnv,
				ScopeID:   envID,
				Baseline:  true,
				Rules:     snapshot.PolicyRulesView{MinCapabilityAssurance: AssuranceTested},
			})
		}
	}

	// Load persisted enabled policies strictly above childScopeType.
	rows, err := tx.QueryContext(ctx, port.Rebind(dialect, `
		SELECT id, scope_type, scope_id, policy_type, failure_mode, rules_json
		FROM policies
		WHERE org_id = ? AND enabled = `+port.BoolExpr(dialect, true)+` AND scope_type IN ('ORG', 'PROJECT', 'ENV')`), orgID)
	if err != nil {
		return nil, false, fmt.Errorf("policy: query ancestor policies: %w", err)
	}
	defer rows.Close()

	childRank := ScopeHierarchyRank(childScopeType)
	for rows.Next() {
		var pid, st, sid, pt, fm, rj string
		if scanErr := rows.Scan(&pid, &st, &sid, &pt, &fm, &rj); scanErr != nil {
			return nil, false, fmt.Errorf("policy: scan ancestor policy: %w", scanErr)
		}
		if pid == excludePolicyID {
			continue
		}
		r := ScopeHierarchyRank(st)
		if r == 0 || r >= childRank {
			continue
		}
		matchesScope := (st == snapshot.PolicyScopeOrg && sid == orgID) ||
			(st == snapshot.PolicyScopeProject && projID != "" && sid == projID) ||
			(st == snapshot.PolicyScopeEnv && envID != "" && sid == envID)
		if !matchesScope {
			continue
		}
		parsed, perr := snapshot.ParsePolicyRulesJSONStrict(rj)
		if perr != nil {
			return nil, false, fmt.Errorf("%w: ancestor policy %q corrupt: %v", ErrPolicyEngineUnavailable, pid, perr)
		}
		if strings.EqualFold(pt, snapshot.PolicyTypeGuardrail) && strings.EqualFold(fm, snapshot.PolicyFailureClosed) {
			ancFailClosed = true
		}
		layers = append(layers, ScopedLayer{
			ScopeType: st,
			ScopeID:   sid,
			Rules:     parsed,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("policy: iterate ancestor policies: %w", err)
	}
	return layers, ancFailClosed, nil
}

func appendPolicyChangelogTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, orgID, policyID, mutation string, nowMs int64) error {
	if _, err := port.AppendConfigChangelogTx(ctx, tx, dialect, orgID, "policy", policyID, mutation, false, nowMs); err != nil {
		return fmt.Errorf("policy: append config_changelog: %w", err)
	}
	return nil
}

func (s *Store) emitViolationAudit(
	ctx context.Context,
	orgID, policyID, scopeType, scopeID, actorKind, actorID, entryPoint string,
	requestID *string,
	reason string,
) {
	if s.audit == nil {
		return
	}
	if strings.TrimSpace(actorKind) == "" {
		actorKind = "principal"
	}
	if strings.TrimSpace(actorID) == "" {
		actorID = "unknown"
	}
	if strings.TrimSpace(entryPoint) == "" {
		entryPoint = "admin_api"
	}
	metaBytes, _ := json.Marshal(map[string]string{
		"scope_type": scopeType,
		"scope_id":   scopeID,
		"code":       "policy_relaxation_forbidden",
		"reason":     reason,
	})
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = s.audit.Append(auditCtx, port.AuditEvent{
		ID:           idgen.MustNew(idgen.PrefixAudit),
		CreatedAtMs:  s.nowMs(),
		OrgID:        &orgID,
		ActorKind:    actorKind,
		ActorID:      actorID,
		EntryPoint:   entryPoint,
		EventType:    "policy.relaxation_blocked",
		TargetType:   "policy",
		TargetID:     policyID,
		RequestID:    requestID,
		MetadataJSON: string(metaBytes),
	})
}

func (s *Store) emitPolicyMutationAuditTx(
	ctx context.Context,
	tx *sql.Tx,
	orgID, policyID, scopeType, scopeID, policyType, actorKind, actorID, entryPoint string,
	requestID *string,
	eventType string,
	nowMs int64,
) error {
	if s.audit == nil {
		return fmt.Errorf("%w: non-nil port.TxAuditSink is required", port.ErrInvalidInput)
	}
	if strings.TrimSpace(actorKind) == "" {
		actorKind = "PRINCIPAL"
	}
	if strings.TrimSpace(actorID) == "" {
		actorID = "system"
	}
	if strings.TrimSpace(entryPoint) == "" {
		entryPoint = port.AuditEntryPointAdminAPI
	}
	audID, idErr := idgen.New(idgen.PrefixAudit)
	if idErr != nil {
		return idErr
	}
	metaBytes, err := json.Marshal(map[string]string{
		"scope_type":  scopeType,
		"scope_id":    scopeID,
		"policy_type": policyType,
	})
	if err != nil {
		return err
	}
	return s.audit.AppendTx(ctx, tx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  nowMs,
		OrgID:        &orgID,
		ActorKind:    actorKind,
		ActorID:      actorID,
		EntryPoint:   entryPoint,
		EventType:    eventType,
		TargetType:   "policy",
		TargetID:     policyID,
		RequestID:    requestID,
		MetadataJSON: string(metaBytes),
	})
}

func isValidPolicyType(t string) bool {
	switch t {
	case PolicyTypeABACExpression,
		snapshot.PolicyTypeModelAllowlist,
		snapshot.PolicyTypeDataResidency,
		snapshot.PolicyTypeRateLimit,
		snapshot.PolicyTypeGuardrail,
		snapshot.PolicyTypeMCPGovernance,
		snapshot.PolicyTypeResponseCache:
		return true
	default:
		return false
	}
}
