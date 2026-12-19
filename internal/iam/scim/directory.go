// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// SCIM user/group directory operations: provisioning onto principals,
// group membership materialization into role_bindings, and atomic
// cascading offboarding revocation.
package scim

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// SCIMEmail is one normalized email entry.
type SCIMEmail struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

// User is a provisioned SCIM user projection.
type User struct {
	ID          string
	OrgID       string
	ExternalID  string
	UserName    string
	DisplayName string
	GivenName   string
	FamilyName  string
	Email       string
	Active      bool
	Version     int64
	CreatedAtMs int64
	UpdatedAtMs int64
	Groups      []GroupRef
	_status     string
}

// GroupRef is a user-side group membership reference.
type GroupRef struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Ref     string `json:"$ref,omitempty"`
}

// Group is a SCIM group projection.
type Group struct {
	ID          string
	OrgID       string
	ExternalID  string
	DisplayName string
	Members     []string // principal IDs
	Version     int64
	CreatedAtMs int64
	UpdatedAtMs int64
}

// UserInput is a normalized provisioning request (IdP-shape agnostic).
type UserInput struct {
	UserName    string
	ExternalID  string
	DisplayName string
	GivenName   string
	FamilyName  string
	Emails      []SCIMEmail
	Active      *bool
}

// GroupInput is a normalized group provisioning request.
type GroupInput struct {
	DisplayName string
	ExternalID  string
	Members     []string // principal IDs (resolved by handler for SCIM refs)
}

// PrimaryEmail picks the work/primary email, else first, else userName.
func (in UserInput) PrimaryEmail() string {
	for _, e := range in.Emails {
		if e.Primary && strings.EqualFold(e.Type, "work") {
			return strings.ToLower(strings.TrimSpace(e.Value))
		}
	}
	for _, e := range in.Emails {
		if e.Primary {
			return strings.ToLower(strings.TrimSpace(e.Value))
		}
	}
	for _, e := range in.Emails {
		if e.Value != "" {
			return strings.ToLower(strings.TrimSpace(e.Value))
		}
	}
	return strings.ToLower(strings.TrimSpace(in.UserName))
}

func (in UserInput) displayName() string {
	if strings.TrimSpace(in.DisplayName) != "" {
		return strings.TrimSpace(in.DisplayName)
	}
	parts := []string{strings.TrimSpace(in.GivenName), strings.TrimSpace(in.FamilyName)}
	joined := strings.TrimSpace(strings.Join(parts, " "))
	if joined != "" {
		return joined
	}
	return in.PrimaryEmail()
}

// CreateUser provisions a principal. Kind is HUMAN_LOCAL with no
// password (SSO/local enrollment completes authentication separately);
// scim_external_id correlates re-syncs.
func (s *Service) CreateUser(ctx context.Context, orgID string, in UserInput) (*User, error) {
	email := in.PrimaryEmail()
	if email == "" || len(email) > 255 {
		return nil, fmt.Errorf("%w: userName or a primary email is required", ErrInvalidInput)
	}
	userName := strings.TrimSpace(in.UserName)
	if userName == "" {
		userName = email
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	id, err := idgen.New(idgen.PrefixPrincipal)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	status := "ACTIVE"
	if !active {
		status = "DISABLED"
	}
	var extVal any
	if strings.TrimSpace(in.ExternalID) != "" {
		extVal = strings.TrimSpace(in.ExternalID)
	}
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		// External-ID correlation: re-POST with same externalId updates.
		if extVal != nil {
			if existing, found, ferr := s.findUserByExternalIDTx(ctx, tx, orgID, in.ExternalID); ferr != nil {
				return ferr
			} else if found {
				return fmt.Errorf("%w: externalId %q already provisioned as user %s", ErrConflict, strings.TrimSpace(in.ExternalID), existing.ID)
			}
		}
		_, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO principals (
				id, org_id, org_key, scope_kind, kind, email_or_sub, display_name,
				password_argon2id, oidc_issuer, idp_federation_id, scim_external_id,
				mfa_required, password_must_rotate, status, version, last_login_at_ms,
				created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, 'TENANT', 'HUMAN_LOCAL', ?, ?, NULL, NULL, NULL, ?, 0, 0, ?, 1, NULL, ?, ?)`),
			id, orgID, orgID, email, truncate(in.displayName(), 128), extVal, status, now, now)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: userName/email already exists in organization", ErrConflict)
			}
			return fmt.Errorf("scim: create user: %w", err)
		}
		return s.auditTx(ctx, tx, orgID, "scim.user.created", "PRINCIPAL", id, in)
	})
	if err != nil {
		return nil, err
	}
	return s.GetUser(ctx, orgID, id)
}

// findUserByExternalIDTx locates a principal by SCIM external ID in-org.
func (s *Service) findUserByExternalIDTx(ctx context.Context, tx *sql.Tx, orgID, externalID string) (*User, bool, error) {
	var u User
	err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, COALESCE(scim_external_id,''), email_or_sub, display_name, status, version, created_at_ms, updated_at_ms
		FROM principals WHERE org_id = ? AND scim_external_id = ? LIMIT 1`), orgID, strings.TrimSpace(externalID),
	).Scan(&u.ID, &u.OrgID, &u.ExternalID, &u.Email, &u.DisplayName, &u._status, &u.Version, &u.CreatedAtMs, &u.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	u.UserName = u.Email
	u.Active = u.statusStrVal() == "ACTIVE"
	return &u, true, nil
}

func (u *User) statusStr() *string   { return &u._status }
func (u *User) statusStrVal() string { return u._status }

// GetUser loads one user by principal ID (404 cross-org non-disclosing).
func (s *Service) GetUser(ctx context.Context, orgID, userID string) (*User, error) {
	u, err := s.scanUser(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, COALESCE(scim_external_id,''), email_or_sub, display_name, status, version, created_at_ms, updated_at_ms
		FROM principals WHERE org_id = ? AND id = ?`), orgID, userID)
	if err != nil {
		return nil, err
	}
	groups, err := s.groupsForUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	u.Groups = groups
	return u, nil
}

// GetUserByExternalID resolves IdP-supplied externalId → user.
func (s *Service) GetUserByExternalID(ctx context.Context, orgID, externalID string) (*User, error) {
	u, err := s.scanUser(ctx, port.Rebind(s.dialect, `
		SELECT id, org_id, COALESCE(scim_external_id,''), email_or_sub, display_name, status, version, created_at_ms, updated_at_ms
		FROM principals WHERE org_id = ? AND scim_external_id = ? LIMIT 1`), orgID, strings.TrimSpace(externalID))
	if err != nil {
		return nil, err
	}
	groups, err := s.groupsForUser(ctx, orgID, u.ID)
	if err != nil {
		return nil, err
	}
	u.Groups = groups
	return u, nil
}

func (s *Service) scanUser(ctx context.Context, query string, args ...any) (*User, error) {
	var u User
	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&u.ID, &u.OrgID, &u.ExternalID, &u.Email, &u.DisplayName, &u._status, &u.Version, &u.CreatedAtMs, &u.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scim: load user: %w", err)
	}
	u.UserName = u.Email
	u.Active = u._status == "ACTIVE"
	return &u, nil
}

// ListUsers returns a page of users with optional exact userName filter.
func (s *Service) ListUsers(ctx context.Context, orgID, userNameFilter, displayNameFilter string, startIndex, count int) ([]*User, int, error) {
	where := `org_id = ?`
	args := []any{orgID}
	if userNameFilter != "" {
		where += ` AND email_or_sub = ?`
		args = append(args, strings.ToLower(userNameFilter))
	}
	if displayNameFilter != "" {
		where += ` AND display_name = ?`
		args = append(args, displayNameFilter)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT COUNT(*) FROM principals WHERE `+where), args...).Scan(&total); err != nil {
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
	q := `SELECT id, org_id, COALESCE(scim_external_id,''), email_or_sub, display_name, status, version, created_at_ms, updated_at_ms
		FROM principals WHERE ` + where + ` ORDER BY created_at_ms, id LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, port.Rebind(s.dialect, q), args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []*User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.OrgID, &u.ExternalID, &u.Email, &u.DisplayName, &u._status, &u.Version, &u.CreatedAtMs, &u.UpdatedAtMs); err != nil {
			return nil, 0, err
		}
		u.UserName = u.Email
		u.Active = u._status == "ACTIVE"
		out = append(out, &u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	for _, u := range out {
		groups, err := s.groupsForUser(ctx, orgID, u.ID)
		if err != nil {
			return nil, 0, err
		}
		u.Groups = groups
	}
	return out, total, nil
}

// guardSCIMMutable refuses SCIM mutation of principals SCIM does not own:
// SSO principals (HUMAN_OIDC/HUMAN_SAML — SCIM PUT must never rewrite
// their email_or_sub login key) and service principals. SCIM-provisioned
// and local human principals (HUMAN_LOCAL) remain mutable.
func (s *Service) guardSCIMMutable(ctx context.Context, orgID, userID string) (status string, err error) {
	var kind string
	err = s.db.QueryRowContext(ctx, port.Rebind(s.dialect,
		`SELECT kind, status FROM principals WHERE org_id = ? AND id = ?`), orgID, userID).Scan(&kind, &status)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	switch kind {
	case "HUMAN_LOCAL", "HUMAN_OIDC", "HUMAN_SAML", "SERVICE_ACCOUNT", "ADMIN_SERVICE_TOKEN":
	default:
		return "", fmt.Errorf("%w: unknown principal kind %q", ErrForbidden, kind)
	}
	if kind != "HUMAN_LOCAL" {
		return status, fmt.Errorf("%w: SCIM cannot mutate %s principal %s", ErrForbidden, kind, userID)
	}
	return status, nil
}

// UpdateUser applies a SCIM PUT-equivalent replacement. active=false (or
// a status transition away from ACTIVE) triggers the cascade.
func (s *Service) UpdateUser(ctx context.Context, orgID, userID string, in UserInput) (*User, error) {
	current, err := s.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	principalStatus, err := s.guardSCIMMutable(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	email := in.PrimaryEmail()
	if email == "" {
		email = current.Email
	}
	wantActive := current.Active
	if in.Active != nil {
		wantActive = *in.Active
	}
	// An admin-SUSPENDED principal is never reactivated or rewritten by
	// SCIM; only an explicit SCIM deprovision (active=false) may proceed.
	if principalStatus == "SUSPENDED" && !(in.Active != nil && !wantActive) {
		return nil, fmt.Errorf("%w: principal is suspended; SCIM cannot reactivate or modify it", ErrForbidden)
	}
	if !wantActive && current.Active {
		return s.cascadeDeprovision(ctx, orgID, userID)
	}
	now := s.nowMs()
	status := "ACTIVE"
	if !wantActive {
		status = "DISABLED"
	}
	display := in.displayName()
	if len(in.Emails) == 0 && strings.TrimSpace(in.UserName) == "" && strings.TrimSpace(in.DisplayName) == "" {
		display = current.DisplayName
	} else if display == "" {
		display = current.DisplayName
	}
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE principals SET email_or_sub = ?, display_name = ?, status = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ?`), email, truncate(display, 128), status, now, orgID, userID)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: userName/email already exists in organization", ErrConflict)
			}
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return ErrNotFound
		}
		if strings.TrimSpace(in.GivenName) != "" || strings.TrimSpace(in.FamilyName) != "" {
			// Given/family names ride in display_name only (no columns);
			// name parts are preserved via SCIM name projection fallback.
			_ = in
		}
		return s.auditTx(ctx, tx, orgID, "scim.user.updated", "PRINCIPAL", userID, in)
	})
	if err != nil {
		return nil, err
	}
	return s.GetUser(ctx, orgID, userID)
}

// SetUserActive toggles active state; deactivation cascades.
func (s *Service) SetUserActive(ctx context.Context, orgID, userID string, active bool) (*User, error) {
	current, err := s.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	status, err := s.guardSCIMMutable(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if active && status == "SUSPENDED" {
		return nil, fmt.Errorf("%w: principal is suspended; SCIM cannot reactivate it", ErrForbidden)
	}
	if active == current.Active {
		return current, nil
	}
	if !active {
		return s.cascadeDeprovision(ctx, orgID, userID)
	}
	now := s.nowMs()
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE principals SET status = 'ACTIVE', version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ?`), now, orgID, userID)
		if err != nil {
			return err
		}
		return s.auditTx(ctx, tx, orgID, "scim.user.reactivated", "PRINCIPAL", userID, nil)
	})
	if err != nil {
		return nil, err
	}
	return s.GetUser(ctx, orgID, userID)
}

// DeprovisionUser runs the atomic cascading revocation (BR-062-02).
func (s *Service) DeprovisionUser(ctx context.Context, orgID, userID string) (*User, error) {
	return s.cascadeDeprovision(ctx, orgID, userID)
}

// CascadeResult reports revocation counts + measured elapsed (evidence
// for the <5s p99 requirement at in-process TX scope).
type CascadeResult struct {
	User            *User
	revokedKeyIDs   []string
	Elapsed         time.Duration
	SessionsRevoked int64
	TokensRevoked   int64
	VKeysRevoked    int64
	OAuthRevoked    int64
}

func (s *Service) cascadeDeprovision(ctx context.Context, orgID, userID string) (*User, error) {
	start := time.Now()
	if _, err := s.guardSCIMMutable(ctx, orgID, userID); err != nil {
		return nil, err
	}
	current, err := s.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	_ = current
	now := s.nowMs()
	var result CascadeResult
	err = s.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		// Last-owner protection (BR-062-03): never strand an org.
		var ownerCount int
		err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
			SELECT COUNT(*) FROM role_bindings
			WHERE org_id = ? AND scope_type = 'ORG' AND scope_id = ? AND role_name = ?`), orgID, orgID, rbac.RoleOrgOwner).Scan(&ownerCount)
		if err != nil {
			return err
		}
		if ownerCount <= 1 {
			var isOwner int
			err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
				SELECT COUNT(*) FROM role_bindings
				WHERE org_id = ? AND principal_id = ? AND scope_type = 'ORG' AND scope_id = ? AND role_name = ?`), orgID, userID, orgID, rbac.RoleOrgOwner).Scan(&isOwner)
			if err != nil {
				return err
			}
			if isOwner > 0 {
				return ErrLastOrgOwner
			}
		}
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE principals SET status = 'DISABLED', version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND status = 'ACTIVE'`), now, orgID, userID)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			// Already disabled: still ensure credential planes revoked below.
		}
		r1, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_sessions SET revoked_at_ms = ? WHERE org_id = ? AND principal_id = ? AND revoked_at_ms IS NULL`), now, orgID, userID)
		if err != nil {
			return err
		}
		result.SessionsRevoked, _ = r1.RowsAffected()
		r2, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_api_tokens SET state = 'REVOKED', revoked_at_ms = ?, version = version + 1
			WHERE org_id = ? AND principal_id = ? AND state NOT IN ('REVOKED','EXPIRED')`), now, orgID, userID)
		if err != nil {
			return err
		}
		result.TokensRevoked, _ = r2.RowsAffected()
		r3, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE oauth_token_states SET state = 'REVOKED', version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND bound_principal_id = ? AND state NOT IN ('REVOKED','INVALIDATED_HOST_CHANGE')`), now, orgID, userID)
		if err != nil {
			return err
		}
		result.OAuthRevoked, _ = r3.RowsAffected()
		// Personal virtual keys only (owner_principal_id set); PROJECT-owned
		// keys (owner NULL) continue (AC-062-01).
		vkRows, verr := tx.QueryContext(ctx, port.Rebind(s.dialect, `
			SELECT id FROM virtual_keys WHERE org_id = ? AND owner_principal_id = ? AND state NOT IN ('REVOKED','EXPIRED','PURGED_METADATA_RETAINED')`), orgID, userID)
		if verr != nil {
			return verr
		}
		for vkRows.Next() {
			var vid string
			if err := vkRows.Scan(&vid); err != nil {
				_ = vkRows.Close()
				return err
			}
			result.revokedKeyIDs = append(result.revokedKeyIDs, vid)
		}
		if err := vkRows.Err(); err != nil {
			_ = vkRows.Close()
			return err
		}
		if err := vkRows.Close(); err != nil {
			return err
		}
		r4, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE virtual_keys SET state = 'REVOKED', revoked_at_ms = ?, version = version + 1
			WHERE org_id = ? AND owner_principal_id = ? AND state NOT IN ('REVOKED','EXPIRED','PURGED_METADATA_RETAINED')`), now, orgID, userID)
		if err != nil {
			return err
		}
		result.VKeysRevoked, _ = r4.RowsAffected()
		result.Elapsed = time.Since(start)
		meta := map[string]any{
			"sessions_revoked": result.SessionsRevoked, "tokens_revoked": result.TokensRevoked,
			"oauth_revoked": result.OAuthRevoked, "vkeys_revoked": result.VKeysRevoked,
			"elapsed_ms": result.Elapsed.Milliseconds(),
		}
		return s.auditTx(ctx, tx, orgID, "scim.user.deprovisioned", "PRINCIPAL", userID, meta)
	})
	if err != nil {
		return nil, err
	}
	if s.SeverPrincipalSessions != nil {
		s.SeverPrincipalSessions(userID)
	}
	if s.SeverVirtualKey != nil {
		for _, kid := range result.revokedKeyIDs {
			s.SeverVirtualKey(kid)
		}
	}
	updated, err := s.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	result.User = updated
	_ = result
	return updated, nil
}

func (s *Service) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) auditTx(ctx context.Context, tx *sql.Tx, orgID, eventType, targetType, targetID string, meta any) error {
	if s.audit == nil {
		return nil
	}
	metaJSON := "{}"
	if meta != nil {
		b, err := json.Marshal(meta)
		if err == nil {
			metaJSON = string(b)
		}
	}
	oid := orgID
	return s.audit.AppendTx(ctx, tx, port.AuditEvent{
		ID: idgen.MustNew(idgen.PrefixAudit), CreatedAtMs: s.nowMs(), OrgID: &oid,
		ActorKind: "SYSTEM", ActorID: "scim", EntryPoint: port.AuditEntryPointAdminAPI,
		EventType: eventType, TargetType: targetType, TargetID: targetID, MetadataJSON: metaJSON,
	})
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
