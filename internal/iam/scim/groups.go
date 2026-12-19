// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// SCIM groups: CRUD over scim_groups with membership materialized into
// role_bindings via federation group->role mappings (OPERATOR ceiling
// enforced fail-closed). Revoked memberships strip derived bindings on
// re-sync (BR-061-02 / BR-062-01).
package scim

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/oidc"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// groupMapping is the persisted federation mapping projection.
type groupMapping struct {
	Group     string `json:"group"`
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
	RoleName  string `json:"role_name"`
}

// CreateGroup provisions a SCIM group and materializes member bindings.
func (s *Service) CreateGroup(ctx context.Context, orgID string, in GroupInput) (*Group, error) {
	name := strings.TrimSpace(in.DisplayName)
	if name == "" || len(name) > 128 {
		return nil, fmt.Errorf("%w: displayName (<=128) is required", ErrInvalidInput)
	}
	if len(in.Members) > maxMembersJSON {
		return nil, fmt.Errorf("%w: group exceeds maximum %d members", ErrInvalidInput, maxMembersJSON)
	}
	id, err := scimRandomID("scg_")
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	membersJSON, err := encodeMembers(uniqueStrings(in.Members))
	if err != nil {
		return nil, err
	}
	var extVal any
	if strings.TrimSpace(in.ExternalID) != "" {
		extVal = strings.TrimSpace(in.ExternalID)
	}
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO scim_groups (id, org_id, external_id, display_name, members_json, version, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 1, ?, ?)`), id, orgID, extVal, name, membersJSON, now, now); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: group displayName already exists", ErrConflict)
			}
			return fmt.Errorf("scim: create group: %w", err)
		}
		for _, mid := range uniqueStrings(in.Members) {
			if err := s.reconcileUserBindingsTx(ctx, tx, orgID, mid); err != nil {
				return err
			}
		}
		return s.auditTx(ctx, tx, orgID, "scim.group.created", "SCIM_GROUP", id, in)
	})
	if err != nil {
		return nil, err
	}
	return s.GetGroup(ctx, orgID, id)
}

// GetGroup loads one group by SCIM id (404 cross-org).
func (s *Service) GetGroup(ctx context.Context, orgID, groupID string) (*Group, error) {
	return s.scanGroup(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, COALESCE(external_id,''), display_name, members_json, version, created_at_ms, updated_at_ms
		FROM scim_groups WHERE org_id = ? AND id = ?`), orgID, groupID)
}

// GetGroupByExternalID resolves an IdP group externalId.
func (s *Service) GetGroupByExternalID(ctx context.Context, orgID, externalID string) (*Group, error) {
	return s.scanGroup(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, COALESCE(external_id,''), display_name, members_json, version, created_at_ms, updated_at_ms
		FROM scim_groups WHERE org_id = ? AND external_id = ? LIMIT 1`), orgID, strings.TrimSpace(externalID))
}

// GetGroupByDisplayName resolves a group displayName (Entra sends
// displayName as the durable group key in most flows).
func (s *Service) GetGroupByDisplayName(ctx context.Context, orgID, displayName string) (*Group, error) {
	return s.scanGroup(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, COALESCE(external_id,''), display_name, members_json, version, created_at_ms, updated_at_ms
		FROM scim_groups WHERE org_id = ? AND display_name = ? LIMIT 1`), orgID, strings.TrimSpace(displayName))
}

func (s *Service) scanGroup(ctx context.Context, query string, args ...any) (*Group, error) {
	var g Group
	var membersJSON string
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&g.ID, &g.OrgID, &g.ExternalID, &g.DisplayName, &membersJSON, &g.Version, &g.CreatedAtMs, &g.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scim: load group: %w", err)
	}
	members, err := decodeMembers(membersJSON)
	if err != nil {
		return nil, fmt.Errorf("scim: decode group members: %w", err)
	}
	g.Members = members
	return &g, nil
}

// ListGroups returns a page with optional displayName filter.
func (s *Service) ListGroups(ctx context.Context, orgID, displayNameFilter string, startIndex, count int) ([]*Group, int, error) {
	where := `org_id = ?`
	args := []any{orgID}
	if displayNameFilter != "" {
		where += ` AND display_name = ?`
		args = append(args, displayNameFilter)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT COUNT(*) FROM scim_groups WHERE `+where), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := 0
	if startIndex > 1 {
		offset = startIndex - 1
	}
	limit := count
	if limit <= 0 {
		limit = 100
	}
	q := `SELECT id, org_id, COALESCE(external_id,''), display_name, members_json, version, created_at_ms, updated_at_ms
		FROM scim_groups WHERE ` + where + ` ORDER BY created_at_ms, id LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, port.Rebind(s.dialect, q), args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []*Group
	for rows.Next() {
		var g Group
		var membersJSON string
		if err := rows.Scan(&g.ID, &g.OrgID, &g.ExternalID, &g.DisplayName, &membersJSON, &g.Version, &g.CreatedAtMs, &g.UpdatedAtMs); err != nil {
			return nil, 0, err
		}
		members, err := decodeMembers(membersJSON)
		if err != nil {
			return nil, 0, err
		}
		g.Members = members
		out = append(out, &g)
	}
	return out, total, rows.Err()
}

// ReplaceGroupMembers atomically replaces membership and reconciles
// bindings for added/removed members.
func (s *Service) ReplaceGroupMembers(ctx context.Context, orgID, groupID string, members []string) (*Group, error) {
	members = uniqueStrings(members)
	if len(members) > maxMembersJSON {
		return nil, fmt.Errorf("%w: group exceeds maximum %d members", ErrInvalidInput, maxMembersJSON)
	}
	before, err := s.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	membersJSON, err := encodeMembers(members)
	if err != nil {
		return nil, err
	}
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE scim_groups SET members_json = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ?`), membersJSON, now, orgID, groupID)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return ErrNotFound
		}
		affected := map[string]bool{}
		for _, m := range before.Members {
			affected[m] = true
		}
		for _, m := range members {
			affected[m] = true
		}
		for mid := range affected {
			if err := s.reconcileUserBindingsTx(ctx, tx, orgID, mid); err != nil {
				return err
			}
		}
		return s.auditTx(ctx, tx, orgID, "scim.group.members_replaced", "SCIM_GROUP", groupID, map[string]any{"members": members})
	})
	if err != nil {
		return nil, err
	}
	return s.GetGroup(ctx, orgID, groupID)
}

// DeleteGroup removes the group and strips derived bindings.
func (s *Service) DeleteGroup(ctx context.Context, orgID, groupID string) error {
	before, err := s.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return err
	}
	return s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `DELETE FROM scim_groups WHERE org_id = ? AND id = ?`), orgID, groupID); err != nil {
			return err
		}
		for _, mid := range before.Members {
			if err := s.reconcileUserBindingsTx(ctx, tx, orgID, mid); err != nil {
				return err
			}
		}
		return s.auditTx(ctx, tx, orgID, "scim.group.deleted", "SCIM_GROUP", groupID, nil)
	})
}

func (s *Service) groupsForUser(ctx context.Context, orgID, userID string) ([]GroupRef, error) {
	rows, err := s.db.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT id, display_name FROM scim_groups WHERE org_id = ? ORDER BY display_name, id`), orgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	refs := []GroupRef{}
	for rows.Next() {
		var gid, name string
		if err := rows.Scan(&gid, &name); err != nil {
			return nil, err
		}
		// Membership lives in members_json; filter in Go (bounded groups).
		_ = gid
		_ = name
		// Re-query per group below via full scan is wasteful; instead collect ids.
		refs = append(refs, GroupRef{Value: gid, Display: name})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Filter by actual membership.
	var out []GroupRef
	for _, r := range refs {
		g, err := s.GetGroup(ctx, orgID, r.Value)
		if err != nil {
			continue
		}
		for _, m := range g.Members {
			if m == userID {
				out = append(out, GroupRef{Value: g.ID, Display: g.DisplayName, Ref: "/scim/v2/Groups/" + g.ID})
				break
			}
		}
	}
	if out == nil {
		out = []GroupRef{}
	}
	return out, nil
}

// loadGroupMappingsTx reads every enabled federation mapping in the org.
func (s *Service) loadGroupMappingsTx(ctx context.Context, tx *sql.Tx, orgID string) ([]groupMapping, error) {
	rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT group_role_mappings_json FROM idp_federations
		WHERE org_id = ? AND enabled = ?`), orgID, port.BoolVal(s.dialect, true))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []groupMapping
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var mappings []oidc.GroupRoleMapping
		if err := json.Unmarshal([]byte(raw), &mappings); err != nil {
			continue // corrupt federation row: fail closed by ignoring its grants
		}
		for _, m := range mappings {
			out = append(out, groupMapping{Group: m.Group, ScopeType: m.ScopeType, ScopeID: m.ScopeID, RoleName: m.RoleName})
		}
	}
	return out, rows.Err()
}

// reconcileUserBindingsTx recomputes SCIM-derived role_bindings for one
// user from current group memberships. Bindings outside the mapping
// universe are never touched; OPERATOR/INSTANCE mappings are skipped
// fail-closed (role ceiling).
func (s *Service) reconcileUserBindingsTx(ctx context.Context, tx *sql.Tx, orgID, userID string) error {
	// Load all groups in org (bounded by directory size in-slice).
	rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT id, COALESCE(external_id,''), display_name, members_json FROM scim_groups WHERE org_id = ?`), orgID)
	if err != nil {
		return err
	}
	type grp struct {
		id, externalID, displayName string
		members                     []string
	}
	var groups []grp
	for rows.Next() {
		var g grp
		var membersJSON string
		if err := rows.Scan(&g.id, &g.externalID, &g.displayName, &membersJSON); err != nil {
			_ = rows.Close()
			return err
		}
		members, err := decodeMembers(membersJSON)
		if err != nil {
			_ = rows.Close()
			return err
		}
		g.members = members
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	mappings, err := s.loadGroupMappingsTx(ctx, tx, orgID)
	if err != nil {
		return err
	}
	type bindingKey struct{ scopeType, scopeID, role string }
	universe := map[bindingKey]bool{}
	desired := map[bindingKey]bool{}
	for _, m := range mappings {
		role := strings.ToUpper(strings.TrimSpace(m.RoleName))
		scopeType := strings.ToUpper(strings.TrimSpace(m.ScopeType))
		scopeID := strings.TrimSpace(m.ScopeID)
		if scopeType == "" {
			scopeType = rbac.ScopeOrg
		}
		if scopeID == "" && scopeType == rbac.ScopeOrg {
			scopeID = orgID
		}
		key := bindingKey{scopeType, scopeID, role}
		// Role ceiling first: IdP mappings may never grant
		// OPERATOR/INSTANCE, and ceiling-rejected keys must not enter the
		// reconcile universe (sync may never strip a manual OPERATOR
		// binding either).
		if role == rbac.RoleOperator || scopeType == rbac.ScopeInstance || scopeType == "SYSTEM" {
			continue
		}
		universe[key] = true
		for _, g := range groups {
			if m.Group != g.displayName && m.Group != g.externalID {
				continue
			}
			for _, member := range g.members {
				if member == userID {
					desired[key] = true
				}
			}
		}
	}
	// Current bindings within universe.
	bRows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT id, scope_type, scope_id, role_name FROM role_bindings
		WHERE org_id = ? AND principal_id = ?`), orgID, userID)
	if err != nil {
		return err
	}
	type existing struct {
		id  string
		key bindingKey
	}
	var current []existing
	for bRows.Next() {
		var e existing
		if err := bRows.Scan(&e.id, &e.key.scopeType, &e.key.scopeID, &e.key.role); err != nil {
			_ = bRows.Close()
			return err
		}
		current = append(current, e)
	}
	if err := bRows.Err(); err != nil {
		_ = bRows.Close()
		return err
	}
	if err := bRows.Close(); err != nil {
		return err
	}
	currentKeys := map[bindingKey]bool{}
	now := s.nowMs()
	for _, e := range current {
		currentKeys[e.key] = true
		// Only SCIM/SAML-sync-derived bindings (srb_ IDs) are owned by this
		// reconcile; manually or SSO-granted bindings with the same key are
		// never deleted.
		if universe[e.key] && !desired[e.key] && strings.HasPrefix(e.id, "srb_") {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `DELETE FROM role_bindings WHERE org_id = ? AND id = ?`), orgID, e.id); err != nil {
				return err
			}
		}
	}
	for key := range desired {
		if currentKeys[key] {
			continue
		}
		bid, err := scimRandomID("srb_")
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
			VALUES (?, ?, ?, 'TENANT', ?, ?, ?, ?, 1, ?)`),
			bid, orgID, orgID, userID, key.scopeType, key.scopeID, key.role, now); err != nil {
			return fmt.Errorf("scim: insert role binding: %w", err)
		}
	}
	return nil
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if out == nil {
		out = []string{}
	}
	return out
}
