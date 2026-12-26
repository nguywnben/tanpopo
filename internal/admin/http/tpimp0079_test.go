// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/foureyes"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0079 sibling tests (PAND-117 ruling
// 01a2b0fa-781f-7e5f-8e77-d20dd7b78124 item 7): governance queue
// handlers, stale-diff decide mapping, fence evaluation, and the
// BR-069-03 attestation role gate (allow + deny).

type governance79Env struct {
	h           *adminTestHarness
	orgID       string
	projID      string
	ownerTok    string
	reviewerTok string
	teamTok     string
	ownerID     string
	reviewerID  string
	ksID        string
	ksVersion   int64
	connID      string
}

func (e *governance79Env) orgPath(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "org_id=" + e.orgID
}

func newGovernance79Env(t *testing.T) *governance79Env {
	t.Helper()
	ctx := context.Background()
	h := newAdminTestHarness(t)
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "gov79-org", DisplayName: "Gov79"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := h.st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "gov79-proj", DisplayName: "Gov79 Proj"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE organizations SET require_four_eyes_approval = 1 WHERE id = ?`, org.ID); err != nil {
		t.Fatalf("enable four-eyes: %v", err)
	}
	e := &governance79Env{h: h, orgID: org.ID, projID: proj.ID}
	mk := func(id, email, role, token string) {
		if _, err := h.st.RawDB().ExecContext(ctx, `
			INSERT INTO principals (id, org_id, kind, email_or_sub, status, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'HUMAN_LOCAL', ?, 'ACTIVE', 1000, 1000)`, id, org.ID, email); err != nil {
			t.Fatalf("insert principal %s: %v", id, err)
		}
		if _, err := h.st.RawDB().ExecContext(ctx, `
			INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
			VALUES (?, ?, ?, 'ORG', ?, ?, 1, 1000)`, "rb_"+id, org.ID, id, org.ID, role); err != nil {
			t.Fatalf("insert role_binding %s: %v", id, err)
		}
		orgCopy := org.ID
		h.registerBearerToken(token, &rbac.Actor{
			PrincipalID:     id,
			CredentialPlane: rbac.CredentialPlaneAdminService,
			Bindings: []rbac.RoleBinding{{
				ScopeType: rbac.ScopeOrg, ScopeID: org.ID, OrgID: &orgCopy, RoleName: role,
			}},
		})
	}
	e.ownerID, e.reviewerID = "prc_79_owner", "prc_79_reviewer"
	e.ownerTok, e.reviewerTok, e.teamTok = "tok_79_owner", "tok_79_reviewer", "tok_79_team"
	mk(e.ownerID, "owner79@example.test", rbac.RoleOrgOwner, e.ownerTok)
	mk(e.reviewerID, "reviewer79@example.test", rbac.RoleSecurityReviewer, e.reviewerTok)
	mk("prc_79_team", "team79@example.test", rbac.RoleTeamAdmin, e.teamTok)

	ks, err := h.killSwitch.Trigger(ctx, killswitch.TriggerParams{
		OrgID: &org.ID, Level: killswitch.LevelProjectOrOrgFreeze, TargetID: org.ID,
		Reason: "gov79 test freeze", TriggeredByPrincipalID: e.ownerID,
	})
	if err != nil {
		t.Fatalf("trigger kill switch: %v", err)
	}
	e.ksID, e.ksVersion = ks.ID, ks.Version

	adpID := seedGov79Adapter(t, h)
	nowMs := h.fk.Now().UnixMilli()
	e.connID = "conn_gov79"
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO provider_connections (id, org_id, owner_project_id, shared_project_ids_json, adapter_id, name, endpoint_base_url, allow_private_ip, data_region, billing_mode, state, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, '[]', ?, 'Gov79 Conn', 'https://api.openai.com/v1', 0, 'EU', 'COMMERCIAL_API', 'ACTIVE', 1, ?, ?)`,
		e.connID, org.ID, proj.ID, adpID, nowMs, nowMs,
	); err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	return e
}

func seedGov79Adapter(t *testing.T, h *adminTestHarness) string {
	t.Helper()
	ctx := context.Background()
	now := h.fk.Now().UTC().UnixMilli()
	pkgID := "tanpopo.local_openai"
	exvID := idgen.MustNew(idgen.PrefixExtensionVersion)
	insID := idgen.MustNew(idgen.PrefixInstallation)
	adpID := idgen.MustNew(idgen.PrefixAdapter)
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms)
		VALUES (?, ?, 'PROVIDER_ADAPTER', 'tanpopo', 'official', ?)`, pkgID, "tanpopo.local_openai", now); err != nil {
		t.Fatalf("insert extension_packages: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO extension_versions (
			id, package_id, semver, contract_version, core_version_range, execution_tier,
			bundle_sha256, signature_verified, enterprise_signed, source_uri, manifest_json, created_at_ms
		) VALUES (?, ?, '1.0.0', 'v1', '>=0.1.0', 'DECLARATIVE_T1', ?, 1, 0, 'builtin://local', '{}', ?)`,
		exvID, pkgID, strings.Repeat("c", 64), now); err != nil {
		t.Fatalf("insert extension_versions: %v", err)
	}
	permsJSON, _ := json.Marshal(installer.PermissionSet{
		AllowedHosts: []string{"127.0.0.1", "api.openai.com"}, AllowPrivateIP: true, RequireTLS: false, SecretSlots: []string{"api_key"},
	})
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO extension_installations (
			id, package_id, active_version_id, state, approved_permissions_json,
			approved_by_principal_id, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, 'ENABLED_ACTIVE', ?, NULL, 1, ?, ?)`,
		insID, pkgID, exvID, string(permsJSON), now, now); err != nil {
		t.Fatalf("insert extension_installations: %v", err)
	}
	hostsJSON, _ := json.Marshal([]string{"127.0.0.1", "api.openai.com"})
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO provider_adapters (
			id, installation_id, adapter_slug, supported_dialects_json, allowed_hosts_json, version, created_at_ms
		) VALUES (?, ?, 'openai', '["openai_compatible"]', ?, 1, ?)`,
		adpID, insID, string(hostsJSON), now); err != nil {
		t.Fatalf("insert provider_adapters: %v", err)
	}
	return adpID
}

func (e *governance79Env) initiate(t *testing.T, baseETag *string) *foureyes.ChangeRequest {
	t.Helper()
	payload := fmt.Sprintf(`{"clear_reason":"resolved","expected_version":%d}`, e.ksVersion)
	cr, err := e.h.srv.fourEyes.Initiate(context.Background(), foureyes.InitiateParams{
		OrgID:                &e.orgID,
		ActionType:           foureyes.ActionKillSwitchClear,
		TargetType:           "kill_switch",
		TargetID:             e.ksID,
		PayloadJSON:          json.RawMessage(payload),
		InitiatorPrincipalID: e.ownerID,
		BaseETag:             baseETag,
	})
	if err != nil {
		t.Fatalf("seed Initiate: %v", err)
	}
	return cr
}

func decodeErrCode79(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v body=%s", err, rec.Body.String())
	}
	return env.Error.Code
}

func TestTPIMP0079GovernanceQueueHandlers(t *testing.T) {
	e := newGovernance79Env(t)
	bound := `"v7"`
	cr := e.initiate(t, &bound)

	// GET single (reviewer) — 200 with bound base_etag.
	rec := e.h.doBearer(t, http.MethodGet, e.orgPath("/admin/v1/change-requests/"+cr.ID), e.reviewerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET single: got %d body=%s", rec.Code, rec.Body.String())
	}
	var got foureyes.ChangeRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET single: %v", err)
	}
	if got.BaseETag == nil || *got.BaseETag != `"v7"` {
		t.Fatalf("expected base_etag v7, got %+v", got.BaseETag)
	}

	// Diff preview (reviewer) — changed row for clear_reason.
	diffBody := map[string]any{
		"org_id":        e.orgID,
		"current_state": map[string]any{"clear_reason": "old", "expected_version": e.ksVersion},
	}
	rec = e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/change-requests/"+cr.ID+"/diff-preview"), e.reviewerTok, "", diffBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("diff-preview: got %d body=%s", rec.Code, rec.Body.String())
	}
	var diff struct {
		Rows []foureyes.DiffRow `json:"rows"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &diff); err != nil {
		t.Fatalf("decode diff: %v", err)
	}
	found := false
	for _, r := range diff.Rows {
		if r.Path == "clear_reason" && r.Kind == foureyes.DiffKindChanged && r.Before == `"old"` {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected clear_reason changed row, got %+v", diff.Rows)
	}

	// Cancel by non-proposer (reviewer) with valid If-Match — 403.
	rec = e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/change-requests/"+cr.ID+"/cancel"), e.reviewerTok, `"v1"`,
		map[string]any{"org_id": e.orgID, "reason": "no"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cancel by reviewer: got %d body=%s", rec.Code, rec.Body.String())
	}

	// Cancel by proposer (owner) with If-Match — 200 CANCELLED.
	rec = e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/change-requests/"+cr.ID+"/cancel"), e.ownerTok, `"v1"`,
		map[string]any{"org_id": e.orgID, "reason": "withdrew"})
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel by proposer: got %d body=%s", rec.Code, rec.Body.String())
	}
	var cancelled foureyes.ChangeRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &cancelled); err != nil {
		t.Fatalf("decode cancel: %v", err)
	}
	if cancelled.State != foureyes.StateCancelled {
		t.Fatalf("expected CANCELLED, got %s", cancelled.State)
	}

	// Status (owner) — enabled, can_attest true.
	rec = e.h.doBearer(t, http.MethodGet, e.orgPath("/admin/v1/governance/status"), e.ownerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: got %d body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		FourEyesEnabled bool `json:"four_eyes_enabled"`
		PendingCount    int  `json:"pending_count"`
		CanAttest       bool `json:"can_attest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.FourEyesEnabled || !status.CanAttest {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestTPIMP0079DecideStaleDiffConflict(t *testing.T) {
	e := newGovernance79Env(t)
	bound := `"v3"`
	cr := e.initiate(t, &bound)

	// Reviewer approves with drifted current_base_etag -> 409
	// target_etag_conflict (AC-068-03 HTTP mapping).
	rec := e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/change-requests/"+cr.ID+"/decide"), e.reviewerTok, `"v1"`,
		map[string]any{
			"org_id":            e.orgID,
			"decision":          "APPROVE",
			"reason":            "looks good",
			"current_base_etag": `"v4"`,
		})
	if rec.Code != http.StatusConflict {
		t.Fatalf("decide drift: got %d body=%s", rec.Code, rec.Body.String())
	}
	if code := decodeErrCode79(t, rec); code != "target_etag_conflict" {
		t.Fatalf("expected target_etag_conflict, got %q body=%s", code, rec.Body.String())
	}

	after, err := e.h.srv.fourEyes.Get(context.Background(), &e.orgID, cr.ID)
	if err != nil {
		t.Fatalf("Get after drift: %v", err)
	}
	if after.State != foureyes.StateExpiredStaleDiff {
		t.Fatalf("expected EXPIRED_STALE_DIFF, got %s", after.State)
	}
}

func TestTPIMP0079FenceEvaluateAndAttestationGate(t *testing.T) {
	e := newGovernance79Env(t)

	// Fence evaluate: EU trap model + unverified ZDR -> denied decision.
	rec := e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/governance/fence-evaluate"), e.ownerTok, "",
		map[string]any{
			"org_id":       e.orgID,
			"data_region":  "EU_CENTRAL_1",
			"model_name":   "global.anthropic.claude-sonnet-4",
			"require_zdr":  true,
			"zdr_verified": false,
			"environment":  "env_prod",
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("fence-evaluate: got %d body=%s", rec.Code, rec.Body.String())
	}
	var dec struct {
		Allowed    bool   `json:"allowed"`
		Code       string `json:"code"`
		HTTPStatus int    `json:"http_status"`
		Clause     string `json:"clause"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dec); err != nil {
		t.Fatalf("decode fence decision: %v", err)
	}
	if dec.Allowed || dec.Code != "residency_or_compliance_unsatisfied" || dec.HTTPStatus != 503 {
		t.Fatalf("unexpected fence decision: %+v", dec)
	}

	// Attestation by TEAM_ADMIN -> 403 (BR-069-03 server-side gate).
	rec = e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/connections/"+e.connID+"/compliance-attestation"), e.teamTok, "",
		map[string]any{"org_id": e.orgID, "baa_covered": true})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("attestation by TEAM_ADMIN: got %d body=%s", rec.Code, rec.Body.String())
	}

	// Attestation by ORG_OWNER -> 200, persisted.
	rec = e.h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/connections/"+e.connID+"/compliance-attestation"), e.ownerTok, "",
		map[string]any{"org_id": e.orgID, "baa_covered": true, "upstream_zdr_verified": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("attestation by ORG_OWNER: got %d body=%s", rec.Code, rec.Body.String())
	}
	var att struct {
		BAACovered  bool  `json:"baa_covered"`
		ZDRVerified bool  `json:"upstream_zdr_verified"`
		Version     int64 `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &att); err != nil {
		t.Fatalf("decode attestation: %v", err)
	}
	if !att.BAACovered || !att.ZDRVerified || att.Version != 2 {
		t.Fatalf("unexpected attestation result: %+v", att)
	}
	var storedBAA, storedZDR int
	if err := e.h.st.RawDB().QueryRowContext(context.Background(),
		`SELECT baa_covered, upstream_zdr_verified FROM provider_connections WHERE id = ?`, e.connID).
		Scan(&storedBAA, &storedZDR); err != nil {
		t.Fatalf("read stored attestation: %v", err)
	}
	if storedBAA != 1 || storedZDR != 1 {
		t.Fatalf("expected persisted baa/zdr=1/1, got %d/%d", storedBAA, storedZDR)
	}
}

func TestTPIMP0079GovernanceStatusUnavailable503(t *testing.T) {
	e := newGovernance79Env(t)
	saved := e.h.srv.fourEyes
	e.h.srv.fourEyes = nil
	t.Cleanup(func() { e.h.srv.fourEyes = saved })

	rec := e.h.doBearer(t, http.MethodGet, e.orgPath("/admin/v1/governance/status"), e.ownerTok, "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status with nil service: got %d body=%s", rec.Code, rec.Body.String())
	}
	if code := decodeErrCode79(t, rec); code != "foureyes_unavailable" {
		t.Fatalf("expected foureyes_unavailable, got %q", code)
	}
}
