// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	extensionui "github.com/nguywnben/tanpopo/internal/extension/ui"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0087 sibling tests (PAND-125 ruling
// 01a2be8a-8428-7734-8713-647f84cad42e item 4): declarative UI descriptor
// list, ui-data secret stripping, ui-actions secret channel + four-eyes
// fail-closed, and optimistic-concurrency enforcement.

const tp0087Descriptor = `{
  "schema_version": "tanpopo.ui.v1",
  "package_id": "acme.ext-settings",
  "data_sources": [
    {"source_id": "overview_data", "required_permission": "extensions:ui_data:read", "max_payload_bytes": 65536}
  ],
  "actions": [
    {"action_id": "save_settings", "risk_class": "MUTATING", "required_permission": "extensions:settings:write", "requires_if_match": true, "requires_csrf": true, "confirm_dialog_i18n_key": "ext.confirm_save"},
    {"action_id": "danger_reset", "risk_class": "HIGH_RISK_FOUR_EYES", "required_permission": "extensions:settings:write", "requires_if_match": true, "requires_csrf": true, "confirm_dialog_i18n_key": "ext.confirm_reset"}
  ],
  "contributions": [
    {
      "contribution_id": "settings_main",
      "slot": "settings_form",
      "title_i18n_key": "ext.settings_title",
      "data_source_id": "overview_data",
      "submit_action_id": "save_settings",
      "required_permission": "extensions:ui_data:read",
      "root_nodes": [
        {"id": "sec_main", "node_type": "section", "i18n_key": "ext.section_main", "children": [
          {"id": "f_name", "node_type": "field.text", "i18n_key": "ext.field_name", "bind_path": "$.settings.name"},
          {"id": "f_secret", "node_type": "field.secret_slot", "i18n_key": "ext.field_secret", "x-tanpopo-secret-slot": "api_token", "write_only": true}
        ]}
      ]
    }
  ]
}`

type tp0087Provider struct {
	payload []byte
}

func (p *tp0087Provider) FetchDataSource(_ context.Context, _ extensionui.DataRequest) ([]byte, error) {
	return p.payload, nil
}

type tp0087Executor struct {
	out  []byte
	last extensionui.ActionInvocation
	ran  bool
}

func (e *tp0087Executor) ExecuteAction(_ context.Context, inv extensionui.ActionInvocation) ([]byte, error) {
	e.ran = true
	e.last = inv
	return e.out, nil
}

type tp0087Env struct {
	h        *adminTestHarness
	orgID    string
	insID    string
	exvID    string
	token    string
	provider *tp0087Provider
	executor *tp0087Executor
}

func newTP0087Env(t *testing.T) *tp0087Env {
	t.Helper()
	ctx := context.Background()
	h := newAdminTestHarness(t)
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "ui87-org", DisplayName: "UI87"})
	if err != nil {
		t.Fatal(err)
	}
	now := h.fk.Now().UTC().UnixMilli()
	pkgID := "pkg_ui87_test"
	exvID := "exv_ui87_test"
	insID := "ins_ui87_test"
	db := h.st.RawDB()
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query[:60], err)
		}
	}
	seed(`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms)
		VALUES (?, '@acme/ext-settings', 'PROVIDER_ADAPTER', 'acme', 'verified', ?)`, pkgID, now)
	seed(`INSERT INTO extension_versions (id, package_id, semver, contract_version, core_version_range, execution_tier, bundle_sha256, signature_verified, enterprise_signed, source_uri, manifest_json, created_at_ms)
		VALUES (?, ?, '1.0.0', '0.2', '>=0.1.0', 'DECLARATIVE_T1', ?, 1, 0, 'builtin://local', '{}', ?)`,
		exvID, pkgID, strings.Repeat("a", 64), now)
	seed(`INSERT INTO extension_installations (id, package_id, active_version_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'ENABLED_ACTIVE', '{}', 1, ?, ?)`, insID, pkgID, exvID, now, now)
	seed(`INSERT INTO org_extension_policies (org_id, package_id, enabled, org_owner_opt_in, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, 1, 0, 1, ?, ?)`, org.ID, pkgID, now, now)

	env := &tp0087Env{
		h:        h,
		orgID:    org.ID,
		insID:    insID,
		exvID:    exvID,
		token:    "tok_ui87_op",
		provider: &tp0087Provider{payload: []byte(`{"settings":{"name":"Acme"},"api_token":"must-not-leak"}`)},
		executor: &tp0087Executor{out: []byte(`{"saved":true}`)},
	}
	h.registerBearerToken(env.token, &rbac.Actor{
		PrincipalID:     "prc_ui87_operator",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	})
	env.installService(t, env.provider, env.executor)
	return env
}

func (e *tp0087Env) installService(t *testing.T, provider extensionui.DataProvider, executor extensionui.ActionExecutor) {
	t.Helper()
	store, err := extensionui.NewSQLStore(e.h.st.RawDB())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := extensionui.NewService(store, provider, executor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.ValidateAndPersist(context.Background(), e.exvID, []byte(tp0087Descriptor)); err != nil {
		t.Fatalf("ValidateAndPersist: %v", err)
	}
	e.h.srv.extensionUI = svc
}

func (e *tp0087Env) do(t *testing.T, method, path, ifMatch string, body any) (int, []byte) {
	t.Helper()
	headers := map[string]string{
		"Authorization":    "Bearer " + e.token,
		"X-Tanpopo-Org-ID": e.orgID,
	}
	if ifMatch != "" {
		headers["If-Match"] = ifMatch
	}
	rec := e.h.doRaw(t, method, path, body, headers, nil)
	return rec.Code, rec.Body.Bytes()
}

func TestTP0087ListDescriptorsAndUIData(t *testing.T) {
	env := newTP0087Env(t)

	code, body := env.do(t, http.MethodGet, "/admin/v1/ui-descriptors", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", code, body)
	}
	var list struct {
		Items []struct {
			InstallationID string          `json:"installation_id"`
			PackageID      string          `json:"package_id"`
			SchemaVersion  string          `json:"schema_version"`
			Descriptor     json.RawMessage `json:"descriptor"`
		} `json:"items"`
		Page struct {
			HasMore bool `json:"has_more"`
		} `json:"page"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].InstallationID != env.insID || list.Items[0].SchemaVersion != "tanpopo.ui.v1" {
		t.Fatalf("unexpected list: %s", body)
	}
	if !strings.Contains(string(list.Items[0].Descriptor), `"package_id":"acme.ext-settings"`) {
		t.Fatalf("descriptor payload missing: %s", list.Items[0].Descriptor)
	}

	code, body = env.do(t, http.MethodGet, "/admin/v1/extensions/"+env.insID+"/ui-data/overview_data", "", nil)
	if code != http.StatusOK {
		t.Fatalf("ui-data status=%d body=%s", code, body)
	}
	if strings.Contains(string(body), "api_token") || strings.Contains(string(body), "must-not-leak") {
		t.Fatalf("secret material leaked in ui-data: %s", body)
	}
	if !strings.Contains(string(body), `"Acme"`) {
		t.Fatalf("ui-data payload missing bound value: %s", body)
	}

	code, _ = env.do(t, http.MethodGet, "/admin/v1/extensions/"+env.insID+"/ui-data/ghost_source", "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("unknown source status=%d, want 404", code)
	}

	// Unwired provider fails closed.
	env.installService(t, nil, env.executor)
	code, body = env.do(t, http.MethodGet, "/admin/v1/extensions/"+env.insID+"/ui-data/overview_data", "", nil)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("unwired provider status=%d body=%s, want 503", code, body)
	}
}

func TestTP0087UIActions(t *testing.T) {
	env := newTP0087Env(t)
	actionPath := func(id string) string {
		return fmt.Sprintf("/admin/v1/extensions/%s/ui-actions/%s", env.insID, id)
	}

	// Happy path: secret travels only via secret_slots to the executor.
	code, body := env.do(t, http.MethodPost, actionPath("save_settings"), `"v1"`, map[string]any{
		"values":       map[string]any{"settings": map[string]any{"name": "Beta"}},
		"secret_slots": map[string]string{"api_token": "tok-123"},
	})
	if code != http.StatusOK {
		t.Fatalf("invoke status=%d body=%s", code, body)
	}
	if !env.executor.ran || env.executor.last.Secrets["api_token"] != "tok-123" {
		t.Fatalf("executor did not receive secret channel: %+v", env.executor.last)
	}
	if strings.Contains(string(body), "tok-123") {
		t.Fatalf("secret echoed in response: %s", body)
	}

	// Secret smuggled in public values is rejected 422.
	env.executor.ran = false
	code, body = env.do(t, http.MethodPost, actionPath("save_settings"), `"v1"`, map[string]any{
		"values": map[string]any{"settings": map[string]any{"api_token": "tok-123"}},
	})
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(body), "invalid_declarative_ui_schema") {
		t.Fatalf("secret leak status=%d body=%s, want 422 invalid_declarative_ui_schema", code, body)
	}
	if env.executor.ran {
		t.Fatal("executor ran for a secret-fence violation")
	}

	// HIGH_RISK_FOUR_EYES fails closed; executor never runs.
	code, body = env.do(t, http.MethodPost, actionPath("danger_reset"), `"v1"`, map[string]any{
		"values": map[string]any{},
	})
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(body), "four_eyes_approval_required") {
		t.Fatalf("high-risk status=%d body=%s, want 422 four_eyes_approval_required", code, body)
	}
	if env.executor.ran {
		t.Fatal("executor ran for HIGH_RISK_FOUR_EYES action")
	}

	// Unknown action -> 404; stale If-Match -> 409.
	code, _ = env.do(t, http.MethodPost, actionPath("ghost_action"), `"v1"`, map[string]any{"values": map[string]any{}})
	if code != http.StatusNotFound {
		t.Fatalf("unknown action status=%d, want 404", code)
	}
	code, _ = env.do(t, http.MethodPost, actionPath("save_settings"), `"v99"`, map[string]any{"values": map[string]any{}})
	if code != http.StatusConflict {
		t.Fatalf("stale If-Match status=%d, want 409", code)
	}
}
