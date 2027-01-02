// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// WIF trust-policy CRUD over wif_trust_policies with fail-closed
// validation (issuer shape, pin concreteness, plane catalogue, TTL
// bounds, claim-filter compilation).
package wif

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// CreatePolicyParams specifies a new trust policy.
type CreatePolicyParams struct {
	OrgID          string
	ProjectID      string
	EnvID          string
	Name           string
	IssuerURL      string
	Audience       string
	SubjectPinExpr string
	ClaimFilterJCS string
	AllowedPlanes  string
	AllowedModels  []string
	AllowedRoutes  []string
	MaxTTLms       int64
}

// UpdatePolicyParams optionally replaces mutable policy fields.
type UpdatePolicyParams struct {
	Name           *string
	SubjectPinExpr *string
	ClaimFilterJCS *string
	AllowedPlanes  *string
	AllowedModels  *[]string
	AllowedRoutes  *[]string
	MaxTTLms       *int64
	Enabled        *bool
}

func validateIssuerURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%w: issuer_url must be an absolute http(s) URL", ErrInvalidInput)
	}
	host := strings.ToLower(u.Hostname())
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme == "http" && !loopback {
		return fmt.Errorf("%w: issuer_url must use https (http permitted only for loopback)", ErrInvalidInput)
	}
	return nil
}

func validateStringList(name string, vals []string) error {
	if len(vals) > 128 {
		return fmt.Errorf("%w: %s exceeds 128 entries", ErrInvalidInput, name)
	}
	for _, v := range vals {
		if strings.TrimSpace(v) == "" || len(v) > 255 {
			return fmt.Errorf("%w: %s contains an empty or oversized entry", ErrInvalidInput, name)
		}
	}
	return nil
}

func encodeStringList(vals []string) string {
	if vals == nil {
		vals = []string{}
	}
	b, _ := json.Marshal(vals)
	return string(b)
}

func decodeStringList(raw string) []string {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return []string{}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// CreatePolicy inserts a trust policy after full validation.
func (s *Service) CreatePolicy(ctx context.Context, p CreatePolicyParams) (*Policy, error) {
	orgID := strings.TrimSpace(p.OrgID)
	projectID := strings.TrimSpace(p.ProjectID)
	envID := strings.TrimSpace(p.EnvID)
	name := strings.TrimSpace(p.Name)
	if orgID == "" || projectID == "" || envID == "" || name == "" || len(name) > 128 {
		return nil, fmt.Errorf("%w: org_id, project_id, env_id and name (<=128) are required", ErrInvalidInput)
	}
	if err := validateIssuerURL(p.IssuerURL); err != nil {
		return nil, err
	}
	audience := strings.TrimSpace(p.Audience)
	if audience == "" || len(audience) > 255 {
		return nil, fmt.Errorf("%w: audience (<=255) is required", ErrInvalidInput)
	}
	if err := ValidateSubjectPinForIssuer(p.IssuerURL, p.SubjectPinExpr); err != nil {
		return nil, err
	}
	if _, err := compileClaimFilter(p.ClaimFilterJCS); err != nil {
		return nil, err
	}
	planes, err := ValidatePlanes(p.AllowedPlanes)
	if err != nil {
		return nil, err
	}
	if err := validateStringList("allowed_models", p.AllowedModels); err != nil {
		return nil, err
	}
	if err := validateStringList("allowed_routes", p.AllowedRoutes); err != nil {
		return nil, err
	}
	maxTTL := p.MaxTTLms
	if maxTTL == 0 {
		maxTTL = MaxTTLms
	}
	if maxTTL < MinTTLms || maxTTL > MaxTTLms {
		return nil, fmt.Errorf("%w: max_ttl_ms must be within [%d,%d]", ErrInvalidInput, MinTTLms, MaxTTLms)
	}
	claimFilter := strings.TrimSpace(p.ClaimFilterJCS)
	if claimFilter == "" {
		claimFilter = "{}"
	}
	id, err := randomID("wif_")
	if err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	_, err = s.db.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO wif_trust_policies (
			id, org_id, project_id, env_id, name, issuer_url, audience, subject_pin_expr,
			claim_filter_ast_jcs, allowed_planes, allowed_models_json, allowed_routes_json,
			max_ttl_ms, jwks_cache_json, enabled, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, 1, ?, ?)`),
		id, orgID, projectID, envID, name, strings.TrimSpace(p.IssuerURL), audience,
		strings.TrimSpace(p.SubjectPinExpr), claimFilter, planes,
		encodeStringList(p.AllowedModels), encodeStringList(p.AllowedRoutes),
		maxTTL, port.BoolVal(s.dialect, true), now, now)
	if err != nil {
		return nil, fmt.Errorf("wif: create trust policy: %w", err)
	}
	return s.GetPolicy(ctx, orgID, id)
}

const policyColumns = `id, org_id, project_id, env_id, name, issuer_url, audience, subject_pin_expr,
	claim_filter_ast_jcs, allowed_planes, allowed_models_json, allowed_routes_json, max_ttl_ms,
	jwks_cache_json, jwks_cached_at_ms, enabled, version, created_at_ms, updated_at_ms`

func scanPolicy(row interface {
	Scan(dest ...any) error
}) (*Policy, error) {
	var p Policy
	var modelsJSON, routesJSON string
	var enabled port.FlexBool
	var cachedAt sql.NullInt64
	err := row.Scan(&p.ID, &p.OrgID, &p.ProjectID, &p.EnvID, &p.Name, &p.IssuerURL, &p.Audience,
		&p.SubjectPinExpr, &p.ClaimFilterJCS, &p.AllowedPlanes, &modelsJSON, &routesJSON, &p.MaxTTLms,
		&p.JWKSCacheJSON, &cachedAt, &enabled, &p.Version, &p.CreatedAtMs, &p.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.AllowedModels = decodeStringList(modelsJSON)
	p.AllowedRoutes = decodeStringList(routesJSON)
	p.Enabled = bool(enabled)
	if cachedAt.Valid {
		v := cachedAt.Int64
		p.JWKSCachedAtMs = &v
	}
	return &p, nil
}

// GetPolicy loads one trust policy (404 cross-org).
func (s *Service) GetPolicy(ctx context.Context, orgID, policyID string) (*Policy, error) {
	return scanPolicy(s.db.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT `+policyColumns+` FROM wif_trust_policies WHERE org_id = ? AND id = ?`), orgID, policyID))
}

// ListPolicies returns org trust policies.
func (s *Service) ListPolicies(ctx context.Context, orgID string) ([]*Policy, error) {
	rows, err := s.db.QueryContext(ctx, port.Rebind(s.dialect,
		`SELECT `+policyColumns+` FROM wif_trust_policies WHERE org_id = ? ORDER BY created_at_ms, id`), orgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*Policy{}
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdatePolicy applies an optimistic-locked partial update.
func (s *Service) UpdatePolicy(ctx context.Context, orgID, policyID string, expectedVersion int64, u UpdatePolicyParams) (*Policy, error) {
	cur, err := s.GetPolicy(ctx, orgID, policyID)
	if err != nil {
		return nil, err
	}
	if expectedVersion < 1 || cur.Version != expectedVersion {
		return nil, port.ErrVersionConflict
	}
	next := *cur
	if u.Name != nil {
		name := strings.TrimSpace(*u.Name)
		if name == "" || len(name) > 128 {
			return nil, fmt.Errorf("%w: name (<=128) required", ErrInvalidInput)
		}
		next.Name = name
	}
	if u.SubjectPinExpr != nil {
		if err := ValidateSubjectPinForIssuer(cur.IssuerURL, *u.SubjectPinExpr); err != nil {
			return nil, err
		}
		next.SubjectPinExpr = strings.TrimSpace(*u.SubjectPinExpr)
	}
	if u.ClaimFilterJCS != nil {
		if _, err := compileClaimFilter(*u.ClaimFilterJCS); err != nil {
			return nil, err
		}
		next.ClaimFilterJCS = strings.Trim(*u.ClaimFilterJCS, " ")
		if next.ClaimFilterJCS == "" {
			next.ClaimFilterJCS = "{}"
		}
	}
	if u.AllowedPlanes != nil {
		planes, err := ValidatePlanes(*u.AllowedPlanes)
		if err != nil {
			return nil, err
		}
		next.AllowedPlanes = planes
	}
	if u.AllowedModels != nil {
		if err := validateStringList("allowed_models", *u.AllowedModels); err != nil {
			return nil, err
		}
		next.AllowedModels = *u.AllowedModels
	}
	if u.AllowedRoutes != nil {
		if err := validateStringList("allowed_routes", *u.AllowedRoutes); err != nil {
			return nil, err
		}
		next.AllowedRoutes = *u.AllowedRoutes
	}
	if u.MaxTTLms != nil {
		if *u.MaxTTLms < MinTTLms || *u.MaxTTLms > MaxTTLms {
			return nil, fmt.Errorf("%w: max_ttl_ms must be within [%d,%d]", ErrInvalidInput, MinTTLms, MaxTTLms)
		}
		next.MaxTTLms = *u.MaxTTLms
	}
	if u.Enabled != nil {
		next.Enabled = *u.Enabled
	}
	now := s.now().UnixMilli()
	res, err := s.db.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE wif_trust_policies SET name = ?, subject_pin_expr = ?, claim_filter_ast_jcs = ?,
			allowed_planes = ?, allowed_models_json = ?, allowed_routes_json = ?, max_ttl_ms = ?,
			enabled = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		next.Name, next.SubjectPinExpr, next.ClaimFilterJCS, next.AllowedPlanes,
		encodeStringList(next.AllowedModels), encodeStringList(next.AllowedRoutes), next.MaxTTLms,
		port.BoolVal(s.dialect, next.Enabled), now, orgID, policyID, expectedVersion)
	if err != nil {
		return nil, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return nil, port.ErrVersionConflict
	}
	// Suspension severs live ephemeral data-plane credentials immediately.
	// A revoke failure fails the update: reporting success while minted
	// tokens remain usable would silently break the severing contract.
	// Revoke runs for every update leaving the policy disabled (not only
	// on transition) so a failed sever can be retried idempotently; the
	// disable itself commits first, so retries skip the transition.
	if !next.Enabled {
		if err := s.revokeEphemeralForPolicy(ctx, orgID, policyID); err != nil {
			return nil, fmt.Errorf("wif: suspend policy ephemeral revocation: %w", err)
		}
	}
	return s.GetPolicy(ctx, orgID, policyID)
}

// DeletePolicy hard-deletes a trust policy (suspension = enabled=false
// via UpdatePolicy; delete removes the binding entirely).
func (s *Service) DeletePolicy(ctx context.Context, orgID, policyID string) error {
	if err := s.revokeEphemeralForPolicy(ctx, orgID, policyID); err != nil {
		return fmt.Errorf("wif: delete policy ephemeral revocation: %w", err)
	}
	res, err := s.db.ExecContext(ctx, port.Rebind(s.dialect,
		`DELETE FROM wif_trust_policies WHERE org_id = ? AND id = ?`), orgID, policyID)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// resolveCandidates locates enabled policies for (issuer, audience)
// pre-auth: PG uses the tanpopo_resolve_wif_policy definer (no tenant
// GUC); SQLite uses a direct scoped query.
func (s *Service) resolveCandidates(ctx context.Context, issuer, audience string) ([]*Policy, error) {
	if s.dialect == port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, `SELECT policy_id, org_id, project_id FROM tanpopo.tanpopo_resolve_wif_policy($1, $2)`, issuer, audience)
		if err != nil {
			return nil, fmt.Errorf("wif: resolve policies: %w", err)
		}
		defer func() { _ = rows.Close() }()
		type cand struct{ id, orgID string }
		var cands []cand
		for rows.Next() {
			var c cand
			var proj string
			if err := rows.Scan(&c.id, &c.orgID, &proj); err != nil {
				return nil, err
			}
			cands = append(cands, c)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		var out []*Policy
		for _, cand := range cands {
			p, err := s.getPolicyByID(ctx, cand.id)
			if err != nil {
				continue
			}
			if p.OrgID != cand.orgID || !p.Enabled {
				continue
			}
			out = append(out, p)
		}
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, port.Rebind(s.dialect,
		`SELECT `+policyColumns+` FROM wif_trust_policies WHERE issuer_url = ? AND audience = ? AND enabled = ? ORDER BY id LIMIT 32`),
		issuer, audience, port.BoolVal(s.dialect, true))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*Policy
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) getPolicyByID(ctx context.Context, policyID string) (*Policy, error) {
	return scanPolicy(s.db.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT `+policyColumns+` FROM wif_trust_policies WHERE id = ?`), policyID))
}

func (s *Service) persistJWKS(ctx context.Context, p *Policy, cacheJSON string, cachedAtMs int64) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, p.OrgID); err != nil {
		return
	}
	_, _ = tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE wif_trust_policies SET jwks_cache_json = ?, jwks_cached_at_ms = ?
		WHERE org_id = ? AND id = ?`), cacheJSON, cachedAtMs, p.OrgID, p.ID)
	_ = tx.Commit()
}
