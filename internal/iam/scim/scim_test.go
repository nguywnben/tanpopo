// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package scim_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/scim"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

func setup(t *testing.T) (context.Context, *sqlite.Store, *scim.Service, string, string, string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "scim_test.db"),
		NowMs:  func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db := st.RawDB()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "scim-org", DisplayName: "SCIM Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := scim.NewService(scim.Config{DB: db, NowMs: func() int64 { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, st, svc, org.ID, proj.ID, env.ID
}

func insertFederation(t *testing.T, ctx context.Context, db *sql.DB, orgID, mappings string) {
	t.Helper()
	now := time.Now().UnixMilli()
	_, err := db.ExecContext(ctx, `
		INSERT INTO idp_federations (id, org_id, protocol_kind, slug, display_name, issuer_url, sso_url, acs_url,
			group_role_mappings_json, enforce_sso_only, handshake_verified, enabled, version, created_at_ms, updated_at_ms)
		VALUES ('idp_scim1', ?, 'OIDC_PKCE', 'main', 'Main IdP', 'https://idp.example.com', 'https://idp.example.com/auth', 'https://tanpopo.example.com/acs',
			?, 0, 0, 1, 1, ?, ?)`, orgID, mappings, now, now)
	if err != nil {
		t.Fatalf("insert federation: %v", err)
	}
}

func TestSCIMProvisionGroupBindingAndRevokeStrip(t *testing.T) {
	ctx, st, svc, orgID, _, _ := setup(t)
	db := st.RawDB()
	insertFederation(t, ctx, db, orgID, `[{"group":"eng","scope_type":"ORG","scope_id":"`+orgID+`","role_name":"DEVELOPER"},{"group":"eng","scope_type":"INSTANCE","scope_id":"","role_name":"OPERATOR"}]`)

	user, err := svc.CreateUser(ctx, orgID, scim.UserInput{
		UserName: "ada@example.com", ExternalID: "okta-123",
		DisplayName: "Ada Lovelace",
		Emails:      []scim.SCIMEmail{{Value: "ada@example.com", Type: "work", Primary: true}},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.Email != "ada@example.com" || !user.Active {
		t.Fatalf("user = %+v", user)
	}
	group, err := svc.CreateGroup(ctx, orgID, scim.GroupInput{DisplayName: "eng", ExternalID: "okta-grp-1", Members: []string{user.ID}})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	countBindings := func() (dev, op int) {
		var d, o int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND role_name = 'DEVELOPER'`, user.ID).Scan(&d)
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND role_name = 'OPERATOR'`, user.ID).Scan(&o)
		return d, o
	}
	dev, op := countBindings()
	if dev != 1 {
		t.Fatalf("DEVELOPER bindings = %d, want 1 (group materialized)", dev)
	}
	if op != 0 {
		t.Fatalf("OPERATOR bindings = %d, want 0 (role ceiling fail-closed)", op)
	}
	// Revoked group membership strips derived bindings on re-sync.
	if _, err := svc.ReplaceGroupMembers(ctx, orgID, group.ID, nil); err != nil {
		t.Fatal(err)
	}
	if dev, _ := countBindings(); dev != 0 {
		t.Fatalf("DEVELOPER bindings after removal = %d, want 0", dev)
	}
	// Cross-org reads are non-disclosing 404s.
	if _, err := svc.GetUser(ctx, "org_other", user.ID); !errors.Is(err, scim.ErrNotFound) {
		t.Fatalf("cross-org GetUser err = %v, want ErrNotFound", err)
	}
}

func TestSCIMCascadeOffboarding(t *testing.T) {
	ctx, st, svc, orgID, projID, envID := setup(t)
	db := st.RawDB()
	now := time.Now().UnixMilli()

	user, err := svc.CreateUser(ctx, orgID, scim.UserInput{UserName: "grace@example.com", ExternalID: "entra-9"})
	if err != nil {
		t.Fatal(err)
	}
	// Personal + project virtual keys.
	personalVK, projectVK := "vky_personal1", "vky_project1"
	for _, vk := range []struct {
		id, owner any
	}{{personalVK, user.ID}, {projectVK, nil}} {
		h := sha256.Sum256([]byte(vk.id.(string)))
		_, err := db.ExecContext(ctx, `
			INSERT INTO virtual_keys (id, org_id, project_id, env_id, owner_principal_id, name, key_prefix, last_four,
				active_key_hash, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
				cidr_allowlist_json, attribution_tags_json, max_concurrent_streams, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 'k', 'vk_tp_testprefix', 'abcd', ?, 'ISSUED_ACTIVE', 'bigPROVIDER', '[]', '[]', '[]', '[]', '{}', 50, ?, ?)`,
			vk.id, orgID, projID, envID, vk.owner, h[:], now, now)
		if err != nil {
			t.Fatalf("insert vk %v: %v", vk.id, err)
		}
	}
	// allowed_planes needs valid-ish value; fix via update if check passed with bigPROVIDER? Planes column is free text <=64.
	// Admin session.
	sessHash := sha256.Sum256([]byte("session-secret"))
	if _, err := db.ExecContext(ctx, `
		INSERT INTO admin_sessions (id, session_token_sha256, principal_id, scope_kind, org_id, org_key,
			csrf_secret_sealed, csrf_nonce, mfa_verified, idle_expires_at_ms, expires_at_ms, created_at_ms)
		VALUES ('ses_1', ?, ?, 'TENANT', ?, ?, ?, ?, 0, ?, ?, ?)`,
		sessHash[:], user.ID, orgID, orgID, []byte("sealed"), []byte("nonce"), now+100000, now+200000, now); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	// PAT.
	patHash := sha256.Sum256([]byte("pat-secret"))
	if _, err := db.ExecContext(ctx, `
		INSERT INTO admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix,
			last_four, token_sha256, state, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES ('tok_1', ?, ?, ?, 'TENANT', 'PAT', 'cli', 'pat_tp_x', 'wxyz', ?, 'ISSUED_ACTIVE', ?, ?, ?)`,
		orgID, orgID, user.ID, patHash[:], now+86400000, now, now); err != nil {
		t.Fatalf("insert pat: %v", err)
	}
	// Secret credential + oauth token state.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO secret_credentials (id, org_id, owner_project_id, name, secret_kind, nonce, ciphertext, key_fingerprint, created_at_ms, updated_at_ms)
		VALUES ('sec_1', ?, ?, 'oauth', 'OAUTH2_TOKEN_SET', ?, ?, 'fp', ?, ?)`,
		orgID, projID, []byte("nonce"), []byte("cipher"), now, now); err != nil {
		t.Fatalf("insert secret: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO oauth_token_states (org_id, credential_id, bound_principal_id, state, granted_scopes, version, updated_at_ms)
		VALUES (?, 'sec_1', ?, 'TOKEN_VALID', 'openid', 1, ?)`, orgID, user.ID, now); err != nil {
		t.Fatalf("insert oauth state: %v", err)
	}
	// Legal-hold orthogonality fixture: subject salt must survive.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO subject_privacy_salts (org_id, project_id, subject_pseudonym, subject_lookup_hmac, wrapped_subject_salt, created_at_ms)
		VALUES (?, ?, 'psu_held', ?, ?, ?)`, orgID, projID, string(make([]byte, 64)), []byte("salt"), now); err != nil {
		// hmac column is TEXT length 64; retry with text fixture.
		hmac64 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		if _, err2 := db.ExecContext(ctx, `
			INSERT INTO subject_privacy_salts (org_id, project_id, subject_pseudonym, subject_lookup_hmac, wrapped_subject_salt, created_at_ms)
			VALUES (?, ?, 'psu_held', ?, ?, ?)`, orgID, projID, hmac64, []byte("salt"), now); err2 != nil {
			t.Fatalf("insert salt: %v / %v", err, err2)
		}
	}

	severed := map[string]bool{}
	svc.SeverVirtualKey = func(keyID string) { severed[keyID] = true }
	sessionsSevered := false
	svc.SeverPrincipalSessions = func(string) { sessionsSevered = true }

	start := time.Now()
	_, err = svc.DeprovisionUser(ctx, orgID, user.ID)
	if err != nil {
		t.Fatalf("DeprovisionUser: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cascade elapsed %v exceeds 5s bound", elapsed)
	}
	check := func(query, want string, args ...any) {
		var got string
		if err := db.QueryRowContext(ctx, query, args...).Scan(&got); err != nil {
			t.Fatalf("check %q: %v", query, err)
		}
		if got != want {
			t.Fatalf("check %q = %q, want %q", query, got, want)
		}
	}
	check(`SELECT status FROM principals WHERE id = ?`, "DISABLED", user.ID)
	var revokedAt *int64
	if err := db.QueryRowContext(ctx, `SELECT revoked_at_ms FROM admin_sessions WHERE id = 'ses_1'`).Scan(&revokedAt); err != nil || revokedAt == nil {
		t.Fatalf("session revoked_at_ms = %v err=%v, want set", revokedAt, err)
	}
	check(`SELECT state FROM admin_api_tokens WHERE id = 'tok_1'`, "REVOKED")
	check(`SELECT state FROM virtual_keys WHERE id = ?`, "REVOKED", personalVK)
	check(`SELECT state FROM virtual_keys WHERE id = ?`, "ISSUED_ACTIVE", projectVK)
	check(`SELECT state FROM oauth_token_states WHERE credential_id = 'sec_1'`, "REVOKED")
	var saltCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subject_privacy_salts WHERE subject_pseudonym = 'psu_held'`).Scan(&saltCount); err != nil || saltCount != 1 {
		t.Fatalf("held salt count = %d err=%v, want 1 preserved", saltCount, err)
	}
	if !severed[personalVK] || severed[projectVK] {
		t.Fatalf("stream sever map = %v, want personal severed only", severed)
	}
	if !sessionsSevered {
		t.Fatal("principal session sever hook not called")
	}
}

func TestSCIMLastOrgOwnerProtected(t *testing.T) {
	ctx, st, svc, orgID, _, _ := setup(t)
	db := st.RawDB()
	now := time.Now().UnixMilli()
	owner, err := svc.CreateUser(ctx, orgID, scim.UserInput{UserName: "owner@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_owner', ?, ?, 'TENANT', ?, 'ORG', ?, 'ORG_OWNER', 1, ?)`, orgID, orgID, owner.ID, orgID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeprovisionUser(ctx, orgID, owner.ID); !errors.Is(err, scim.ErrLastOrgOwner) {
		t.Fatalf("deprovision sole owner err = %v, want ErrLastOrgOwner (409)", err)
	}
	got, err := svc.GetUser(ctx, orgID, owner.ID)
	if err != nil || !got.Active {
		t.Fatalf("owner after blocked deprovision = %+v err=%v, want still ACTIVE", got, err)
	}
}

func TestSCIMTokensLifecycle(t *testing.T) {
	ctx, _, svc, orgID, _, _ := setup(t)
	raw, rec, err := svc.CreateToken(ctx, orgID, "okta-sync", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Prefix == "" || len(rec.Prefix) > 24 {
		t.Fatalf("token prefix = %q", rec.Prefix)
	}
	got, err := svc.Authenticate(ctx, raw)
	if err != nil || got.OrgID != orgID {
		t.Fatalf("Authenticate = %+v err=%v", got, err)
	}
	if _, err := svc.Authenticate(ctx, "vk_tp_whatever"); !errors.Is(err, scim.ErrUnauthorized) {
		t.Fatalf("vk on SCIM plane err = %v, want ErrUnauthorized", err)
	}
	raw2, _, err := svc.RotateToken(ctx, orgID, rec.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, raw); err != nil {
		t.Fatalf("grace token rejected: %v", err)
	}
	if err := svc.RevokeToken(ctx, orgID, rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, raw); !errors.Is(err, scim.ErrUnauthorized) {
		t.Fatalf("revoked token err = %v, want ErrUnauthorized", err)
	}
	if _, err := svc.Authenticate(ctx, raw2); err != nil {
		t.Fatalf("rotated token rejected: %v", err)
	}
}

// TestSCIMReconcilePreservesManualBindings: sync-owned (srb_) bindings are
// stripped on group removal, but manually granted bindings — including a
// manual OPERATOR binding whose key sits in a ceiling-rejected mapping —
// are never deleted by reconcile.
func TestSCIMReconcilePreservesManualBindings(t *testing.T) {
	ctx, st, svc, orgID, _, _ := setup(t)
	db := st.RawDB()
	insertFederation(t, ctx, db, orgID, `[{"group":"eng","scope_type":"ORG","scope_id":"`+orgID+`","role_name":"DEVELOPER"},{"group":"eng","scope_type":"INSTANCE","scope_id":"","role_name":"OPERATOR"}]`)
	user, err := svc.CreateUser(ctx, orgID, scim.UserInput{
		UserName: "max@example.com", ExternalID: "okta-max",
		Emails: []scim.SCIMEmail{{Value: "max@example.com", Type: "work", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	for _, b := range []struct{ id, scopeType, scopeID, role string }{
		{"manual_dev", "ORG", orgID, "DEVELOPER"},
		{"manual_op", "INSTANCE", "", "OPERATOR"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms) VALUES (?, ?, ?, 'TENANT', ?, ?, ?, ?, 1, ?)`,
			b.id, orgID, orgID, user.ID, b.scopeType, b.scopeID, b.role, now); err != nil {
			t.Fatalf("insert manual binding %s: %v", b.id, err)
		}
	}
	group, err := svc.CreateGroup(ctx, orgID, scim.GroupInput{DisplayName: "eng", Members: []string{user.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplaceGroupMembers(ctx, orgID, group.ID, nil); err != nil {
		t.Fatal(err)
	}
	var dev, op, manualDev, manualOp int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND role_name = 'DEVELOPER'`, user.ID).Scan(&dev)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND role_name = 'OPERATOR'`, user.ID).Scan(&op)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND id = 'manual_dev'`, user.ID).Scan(&manualDev)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND id = 'manual_op'`, user.ID).Scan(&manualOp)
	if manualDev != 1 || manualOp != 1 {
		t.Fatalf("manual bindings stripped by reconcile: manual_dev=%d manual_op=%d, want 1/1", manualDev, manualOp)
	}
	if dev != 1 {
		t.Fatalf("DEVELOPER bindings = %d, want 1 (manual only; srb_ stripped)", dev)
	}
	if op != 1 {
		t.Fatalf("OPERATOR bindings = %d, want 1 (manual only)", op)
	}
}

// TestSCIMMutationGuards: SCIM cannot mutate SSO principals, and cannot
// reactivate admin-suspended principals.
func TestSCIMMutationGuards(t *testing.T) {
	ctx, st, svc, orgID, _, _ := setup(t)
	db := st.RawDB()
	now := time.Now().UnixMilli()
	if _, err := db.ExecContext(ctx, `INSERT INTO principals (id, org_id, org_key, scope_kind, kind, email_or_sub, display_name, oidc_issuer, status, version, created_at_ms, updated_at_ms) VALUES ('prn_sso1', ?, ?, 'TENANT', 'HUMAN_OIDC', 'sso@example.com', 'SSO User', 'https://idp.example.com', 'ACTIVE', 1, ?, ?)`,
		orgID, orgID, now, now); err != nil {
		t.Fatalf("insert SSO principal: %v", err)
	}
	if _, err := svc.UpdateUser(ctx, orgID, "prn_sso1", scim.UserInput{UserName: "hijack@example.com"}); !errors.Is(err, scim.ErrForbidden) {
		t.Fatalf("UpdateUser on HUMAN_OIDC err = %v, want ErrForbidden", err)
	}
	if _, err := svc.SetUserActive(ctx, orgID, "prn_sso1", false); !errors.Is(err, scim.ErrForbidden) {
		t.Fatalf("SetUserActive on HUMAN_OIDC err = %v, want ErrForbidden", err)
	}
	if _, err := svc.DeprovisionUser(ctx, orgID, "prn_sso1"); !errors.Is(err, scim.ErrForbidden) {
		t.Fatalf("DeprovisionUser on HUMAN_OIDC err = %v, want ErrForbidden", err)
	}
	// Admin-suspended SCIM user: reactivation refused.
	user, err := svc.CreateUser(ctx, orgID, scim.UserInput{
		UserName: "sam@example.com", ExternalID: "okta-sam",
		Emails: []scim.SCIMEmail{{Value: "sam@example.com", Type: "work", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE principals SET status = 'SUSPENDED' WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetUserActive(ctx, orgID, user.ID, true); !errors.Is(err, scim.ErrForbidden) {
		t.Fatalf("reactivate SUSPENDED err = %v, want ErrForbidden", err)
	}
	tru := true
	if _, err := svc.UpdateUser(ctx, orgID, user.ID, scim.UserInput{UserName: "sam@example.com", Active: &tru}); !errors.Is(err, scim.ErrForbidden) {
		t.Fatalf("UpdateUser reactivate SUSPENDED err = %v, want ErrForbidden", err)
	}
}
