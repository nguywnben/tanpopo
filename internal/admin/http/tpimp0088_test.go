// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0088 sibling tests (PAND-126 ruling
// 01a2bf5b-46a2-722c-b696-10821654129d item 5): calm disable 409/calm,
// canary promote consent gate, publisher validation portal, developer
// catalog browsing + review requests, and catalog yank.

type tp0088Env struct {
	h      *adminTestHarness
	orgID  string
	opTok  string
	devTok string
}

func newTP0088Env(t *testing.T) *tp0088Env {
	t.Helper()
	ctx := context.Background()
	h := newAdminTestHarness(t)
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "mkt88-org", DisplayName: "Mkt88"})
	if err != nil {
		t.Fatal(err)
	}
	now := h.fk.Now().UTC().UnixMilli()
	db := h.st.RawDB()
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query[:60], err)
		}
	}
	// Approver principal with INSTANCE OPERATOR binding (installer role gate).
	seed(`INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		VALUES ('prc_mkt88_op', NULL, 'HUMAN_LOCAL', 'mkt88-op@example.com', 'ACTIVE', 1, ?, ?)`, now, now)
	seed(`INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_mkt88_op', NULL, 'prc_mkt88_op', 'INSTANCE', 'instance', 'OPERATOR', 1, ?)`, now)

	env := &tp0088Env{h: h, orgID: org.ID, opTok: "tok_mkt88_op", devTok: "tok_mkt88_dev"}
	h.registerBearerToken(env.opTok, &rbac.Actor{
		PrincipalID:     "prc_mkt88_op",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	})
	h.registerBearerToken(env.devTok, &rbac.Actor{
		PrincipalID:     "prc_mkt88_dev",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &org.ID, ScopeType: rbac.ScopeOrg, ScopeID: org.ID, RoleName: rbac.RoleDeveloper}},
	})
	return env
}

func (e *tp0088Env) seedInstallation(t *testing.T, insID, pkgID, exvID, slug, state string, version int64) {
	t.Helper()
	ctx := context.Background()
	now := e.h.fk.Now().UTC().UnixMilli()
	db := e.h.st.RawDB()
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query[:60], err)
		}
	}
	seed(`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms)
		VALUES (?, ?, 'PROVIDER_ADAPTER', 'acme', 'verified', ?)`, pkgID, slug, now)
	seed(`INSERT INTO extension_versions (id, package_id, semver, contract_version, core_version_range, execution_tier, bundle_sha256, signature_verified, enterprise_signed, source_uri, manifest_json, created_at_ms)
		VALUES (?, ?, '1.0.0', '0.2', '>=0.1.0', 'DECLARATIVE_T1', ?, 1, 0, 'builtin://local', '{}', ?)`,
		exvID, pkgID, strings.Repeat("a", 64), now)
	seed(`INSERT INTO extension_installations (id, package_id, active_version_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, '{}', ?, ?, ?)`, insID, pkgID, exvID, state, version, now, now)
}

func (e *tp0088Env) do(t *testing.T, tok, method, path, ifMatch string, body any) (int, []byte) {
	t.Helper()
	headers := map[string]string{
		"Authorization":    "Bearer " + tok,
		"X-Tanpopo-Org-ID": e.orgID,
	}
	if ifMatch != "" {
		headers["If-Match"] = ifMatch
	}
	rec := e.h.doRaw(t, method, path, body, headers, nil)
	return rec.Code, rec.Body.Bytes()
}

// TestTP0088NutritionMismatchOverHTTP proves AC-105-02 is reachable over
// HTTP (SA blocking finding, item-9 ruling): a catalog label contradicting
// the package manifest fails staging 422; a matching label stages.
func TestTP0088NutritionMismatchOverHTTP(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "Nut Org", "nut-proj")

	badURI := "https://marketplace.tanpopo.dev/nut-bad-1.0.0.tpkg"
	badSHA := registerCustomSignedProviderTPKG(t, h, badURI, "@tanpopo/nut-bad", "1.0.0", "nut-bad", []string{"api.nut.test"}, false, true)
	h.srv.marketplace = []MarketplaceCatalogEntry{{
		PackageID: "pkg_nut_bad", CanonicalName: "@tanpopo/nut-bad", Version: "1.0.0", ExpectedSHA256: badSHA,
		Nutrition: &installer.NutritionLabel{
			ExecutionTier:      installer.ExecutionTierDeclarativeT1,
			AllowedEgressHosts: []string{"api.nut.test", "evil.example.net"},
		},
	}}
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/extensions/install", ownerCookie, boot.CSRFToken, "", map[string]any{
		"source_uri": badURI, "expected_sha256": badSHA,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "provenance_nutrition_mismatch") {
		t.Fatalf("mismatched label stage status=%d body=%s, want 422 provenance_nutrition_mismatch", rec.Code, rec.Body.String())
	}

	goodURI := "https://marketplace.tanpopo.dev/nut-good-1.0.0.tpkg"
	goodSHA := registerCustomSignedProviderTPKG(t, h, goodURI, "@tanpopo/nut-good", "1.0.0", "nut-good", []string{"api.nut.test"}, false, true)
	h.srv.marketplace = []MarketplaceCatalogEntry{{
		PackageID: "pkg_nut_good", CanonicalName: "@tanpopo/nut-good", Version: "1.0.0", ExpectedSHA256: goodSHA,
		Nutrition: &installer.NutritionLabel{
			ExecutionTier:      installer.ExecutionTierDeclarativeT1,
			AllowedEgressHosts: []string{"api.nut.test"},
		},
	}}
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/extensions/install", ownerCookie, boot.CSRFToken, "", map[string]any{
		"source_uri": goodURI, "expected_sha256": goodSHA,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("matching label stage status=%d body=%s, want 202", rec.Code, rec.Body.String())
	}
}

func TestTP0088DisableBlockedThenCalm(t *testing.T) {
	env := newTP0088Env(t)
	env.seedInstallation(t, "ins_mkt88_a", "pkg_mkt88_a", "exv_mkt88_a", "@acme/mkt88-a", "ENABLED_ACTIVE", 1)
	ctx := context.Background()
	now := env.h.fk.Now().UTC().UnixMilli()

	// Stale If-Match -> 409 optimistic_lock_conflict with current resource.
	code, body := env.do(t, env.opTok, http.MethodPost, "/admin/v1/extensions/ins_mkt88_a/disable", `"v99"`, map[string]any{})
	if code != http.StatusConflict || !strings.Contains(string(body), "optimistic_lock_conflict") {
		t.Fatalf("stale disable status=%d body=%s, want 409 optimistic_lock_conflict", code, body)
	}

	// Enabled org policy pin blocks disable -> 409 with blocking ids.
	if _, err := env.h.st.RawDB().ExecContext(ctx, `
		INSERT INTO org_extension_policies (org_id, package_id, enabled, org_owner_opt_in, pinned_installation_id, version, created_at_ms, updated_at_ms)
		VALUES (?, 'pkg_mkt88_a', 1, 1, 'ins_mkt88_a', 1, ?, ?)`, env.orgID, now, now); err != nil {
		t.Fatal(err)
	}
	code, body = env.do(t, env.opTok, http.MethodPost, "/admin/v1/extensions/ins_mkt88_a/disable", `"v1"`, map[string]any{})
	if code != http.StatusConflict || !strings.Contains(string(body), "extension_in_use_by_active_resources") || !strings.Contains(string(body), "pkg_mkt88_a") {
		t.Fatalf("blocked disable status=%d body=%s", code, body)
	}

	// Unpin -> calm disable succeeds.
	if _, err := env.h.st.RawDB().ExecContext(ctx, `DELETE FROM org_extension_policies WHERE org_id = ? AND package_id = 'pkg_mkt88_a'`, env.orgID); err != nil {
		t.Fatal(err)
	}
	code, body = env.do(t, env.opTok, http.MethodPost, "/admin/v1/extensions/ins_mkt88_a/disable", `"v1"`, map[string]any{})
	if code != http.StatusOK || !strings.Contains(string(body), `"state":"INSTALLED_DISABLED"`) {
		t.Fatalf("calm disable status=%d body=%s", code, body)
	}
}

func TestTP0088CanaryConsentGateAndPromote(t *testing.T) {
	env := newTP0088Env(t)
	ctx := context.Background()
	now := env.h.fk.Now().UTC().UnixMilli()
	db := env.h.st.RawDB()

	permsJSON, _ := json.Marshal(installer.PermissionSet{})
	sum := sha256.Sum256(permsJSON)
	stamp := hex.EncodeToString(sum[:])

	env.seedInstallation(t, "ins_mkt88_b", "pkg_mkt88_b", "exv_mkt88_b", "@acme/mkt88-b", "CANARY_ACTIVE", 3)
	// seedInstallation's fixed VALUES lacks the extra columns; update directly.
	if _, err := db.ExecContext(ctx, `UPDATE extension_installations SET canary_weight_bps = 500, approved_permissions_sha256 = ? WHERE id = 'ins_mkt88_b'`, stamp); err != nil {
		t.Fatal(err)
	}
	_ = now

	code, body := env.do(t, env.opTok, http.MethodPost, "/admin/v1/extensions/ins_mkt88_b/canary/promote", `"v3"`, map[string]any{})
	if code != http.StatusOK || !strings.Contains(string(body), `"state":"ENABLED_ACTIVE"`) || !strings.Contains(string(body), `"canary_weight_bps":10000`) {
		t.Fatalf("promote status=%d body=%s", code, body)
	}

	// Staged escalation awaiting consent: promote must fail 409 delta_p_consent_required.
	env.seedInstallation(t, "ins_mkt88_c", "pkg_mkt88_c", "exv_mkt88_c", "@acme/mkt88-c", "UPDATING_PENDING_RECONSENT", 2)
	code, body = env.do(t, env.opTok, http.MethodPost, "/admin/v1/extensions/ins_mkt88_c/canary/promote", `"v2"`, map[string]any{})
	if code != http.StatusConflict || !strings.Contains(string(body), "delta_p_consent_required") {
		t.Fatalf("consent gate status=%d body=%s, want 409 delta_p_consent_required", code, body)
	}
}

func TestTP0088PublisherValidateEndpoint(t *testing.T) {
	env := newTP0088Env(t)
	merkle := strings.Repeat("a", 64)
	manifestYAML := "apiVersion: tanpopo.dev/extension/v1alpha1\nkind: ExtensionManifest\nmetadata:\n  id: \"@vendor/exporter\"\n  name: \"Exporter\"\n  version: \"1.0.1\"\n  license: \"Apache-2.0\"\ncompatibility:\n  contractVersion: \"0.1\"\n  coreVersionRange: \">=0.1.0\"\nruntime:\n  tier: \"declarative\"\n"
	valid := map[string]any{
		"manifest_yaml": manifestYAML,
		"submission": map[string]any{
			"package_slug": "@vendor/exporter", "version": "1.0.1", "channel": "stable",
			"is_patch_release": true, "delta_p_empty": true,
			"oidc_issuer": "https://token.actions.githubusercontent.com", "oidc_subject": "repo:vendor/exporter",
			"fulcio_cert_ref": "fulcio:cert:1", "rekor_log_index": 7,
			"manifest_valid": true, "spdx_license": "Apache-2.0",
			"built_tree_merkle_sha256": merkle, "expected_tree_merkle_sha256": merkle,
			"cassette_categories": []string{"PROVIDER_ADAPTER", "AUTH_PROVIDER", "ROUTING_STRATEGY", "GUARDRAIL_PROCESSOR", "CACHE_STRATEGY", "CONTEXT_TRANSFORMER", "TELEMETRY_EXPORTER", "NOTIFICATION_SINK", "CATALOG_FEED", "TOOL_CONNECTOR", "AGENT_MIDDLEWARE", "SOLUTION_PACK"},
			"fuzz_seconds":        30, "sbom_format": "CycloneDX-1.6",
		},
	}
	code, body := env.do(t, env.opTok, http.MethodPost, "/admin/v1/marketplace/publisher/validate", "", valid)
	if code != http.StatusOK || !strings.Contains(string(body), `"verdict":"APPROVED"`) || !strings.Contains(string(body), `"auto_promote":true`) {
		t.Fatalf("valid submission status=%d body=%s", code, body)
	}

	blocked := map[string]any{
		"submission": map[string]any{
			"package_slug": "@vendor/exporter", "version": "9.9.9", "channel": "stable",
			"manifest_valid": true, "wasm_import_symbols": []string{"sock_open"},
		},
	}
	// R1 fail-closed: valid evidence but NO manifest_yaml -> host evidence
	// absent -> stage 2 BLOCKED (publisher booleans never stand alone).
	noManifest := map[string]any{
		"submission": map[string]any{
			"package_slug": "@vendor/exporter", "version": "1.0.1", "channel": "stable",
			"is_patch_release": true, "delta_p_empty": true,
			"oidc_issuer": "https://token.actions.githubusercontent.com", "oidc_subject": "repo:vendor/exporter",
			"fulcio_cert_ref": "fulcio:cert:1", "rekor_log_index": 7,
			"manifest_valid": true, "spdx_license": "Apache-2.0",
			"built_tree_merkle_sha256": merkle, "expected_tree_merkle_sha256": merkle,
			"cassette_categories": []string{"PROVIDER_ADAPTER", "AUTH_PROVIDER", "ROUTING_STRATEGY", "GUARDRAIL_PROCESSOR", "CACHE_STRATEGY", "CONTEXT_TRANSFORMER", "TELEMETRY_EXPORTER", "NOTIFICATION_SINK", "CATALOG_FEED", "TOOL_CONNECTOR", "AGENT_MIDDLEWARE", "SOLUTION_PACK"},
			"fuzz_seconds":        30, "sbom_format": "CycloneDX-1.6",
		},
	}
	code, body = env.do(t, env.opTok, http.MethodPost, "/admin/v1/marketplace/publisher/validate", "", noManifest)
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"verdict":"BLOCKED"`) || !strings.Contains(string(body), `"stage":2`) {
		t.Fatalf("missing host manifest evidence status=%d body=%s, want 422 BLOCKED at stage 2", code, body)
	}

	// Stage 1 also blocks (no OIDC evidence); stage-2 sock_open case is
	// covered deterministically in registry tests. Endpoint must be 422.
	code, body = env.do(t, env.opTok, http.MethodPost, "/admin/v1/marketplace/publisher/validate", "", blocked)
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(body), `"verdict":"BLOCKED"`) {
		t.Fatalf("blocked submission status=%d body=%s, want 422 BLOCKED", code, body)
	}
}

func TestTP0088DeveloperCatalogReviewAndYank(t *testing.T) {
	env := newTP0088Env(t)
	env.h.srv.marketplace = []MarketplaceCatalogEntry{
		{PackageID: "pkg_cat_1", CanonicalName: "@vendor/exporter", Version: "1.0.1", ExecutionTier: "declarative", OriginTrustTier: "VERIFIED_PARTNER", SignatureVerified: true, SourceURI: "oci://reg/exporter", ExpectedSHA256: strings.Repeat("d", 64), Capabilities: []string{"export"}},
		{PackageID: "pkg_cat_2", CanonicalName: "@vendor/legacy", Version: "0.9.0", ExecutionTier: "declarative", OriginTrustTier: "UNVERIFIED", SourceURI: "oci://reg/legacy", ExpectedSHA256: strings.Repeat("e", 64)},
	}

	// DEVELOPER browses without 403 (AC-105-03).
	code, body := env.do(t, env.devTok, http.MethodGet, "/admin/v1/marketplace/catalog", "", nil)
	if code != http.StatusOK || !strings.Contains(string(body), "@vendor/exporter") {
		t.Fatalf("developer catalog status=%d body=%s", code, body)
	}
	// q + trust filters narrow results.
	code, body = env.do(t, env.devTok, http.MethodGet, "/admin/v1/marketplace/catalog?q=legacy", "", nil)
	if code != http.StatusOK || strings.Contains(string(body), "@vendor/exporter") || !strings.Contains(string(body), "@vendor/legacy") {
		t.Fatalf("q filter status=%d body=%s", code, body)
	}
	code, body = env.do(t, env.devTok, http.MethodGet, "/admin/v1/marketplace/catalog?trust_tier=UNVERIFIED", "", nil)
	if code != http.StatusOK || strings.Contains(string(body), "@vendor/exporter") {
		t.Fatalf("trust filter status=%d body=%s", code, body)
	}

	// Review request creates a deduplicated inbox row.
	reviewBody := map[string]any{"package_id": "pkg_cat_1", "canonical_name": "@vendor/exporter", "version": "1.0.1"}
	code, body = env.do(t, env.devTok, http.MethodPost, "/admin/v1/marketplace/review-requests", "", reviewBody)
	if code != http.StatusAccepted {
		t.Fatalf("review request status=%d body=%s, want 202", code, body)
	}
	code, _ = env.do(t, env.devTok, http.MethodPost, "/admin/v1/marketplace/review-requests", "", reviewBody)
	if code != http.StatusAccepted {
		t.Fatalf("duplicate review request status=%d, want 202", code)
	}
	var count, occ int
	if err := env.h.st.RawDB().QueryRowContext(context.Background(),
		`SELECT COUNT(*), COALESCE(MAX(occurrence_count), 0) FROM notifications_inbox WHERE org_id = ?`, env.orgID).Scan(&count, &occ); err != nil {
		t.Fatal(err)
	}
	if count != 1 || occ != 2 {
		t.Fatalf("expected 1 deduplicated row occ=2, got count=%d occ=%d", count, occ)
	}

	// Yank flips discovery state but keeps the version listed as yanked.
	code, body = env.do(t, env.opTok, http.MethodPost, fmt.Sprintf("/admin/v1/marketplace/catalog/%s/versions/%s/yank", "pkg_cat_2", "0.9.0"), "", map[string]any{})
	if code != http.StatusOK || !strings.Contains(string(body), `"yanked":true`) {
		t.Fatalf("yank status=%d body=%s", code, body)
	}
	code, body = env.do(t, env.devTok, http.MethodGet, "/admin/v1/marketplace/catalog?q=legacy", "", nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"yanked":true`) {
		t.Fatalf("catalog after yank status=%d body=%s", code, body)
	}
}
