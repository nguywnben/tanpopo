// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0064 (DOM-03 Part 2): LC-02 model lifecycle (PG-004),
// BlindBroker discovery persistence + atomic bulk onboarding
// (FEAT-019), weights-license gate (FEAT-023), deprecation radar
// and migration advisor (FEAT-022 / INN-02).

type seed64 struct {
	orgID, projID, connID, onPremConnID string
}

func setupSeed64(t *testing.T, h *testHarness, orgSlug string) *seed64 {
	t.Helper()
	s63 := setupSeed63(t, h, orgSlug)
	conn, err := h.repo.GetProviderConnection(h.ctx, s63.orgID, s63.connID)
	if err != nil {
		t.Fatalf("get seed connection: %v", err)
	}
	onPrem, err := h.repo.CreateProviderConnection(h.ctx, catalog.CreateProviderConnectionParams{
		OrgID: s63.orgID, OwnerProjectID: &s63.projID, AdapterID: conn.AdapterID,
		Name: "TP64 OnPrem", EndpointBaseURL: conn.EndpointBaseURL, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.1/32"}, DataRegion: "ON_PREM",
		BillingMode: catalog.BillingModeSelfHostedInfra, AuthMode: catalog.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("create ON_PREM connection: %v", err)
	}
	return &seed64{orgID: s63.orgID, projID: s63.projID, connID: s63.connID, onPremConnID: onPrem.ID}
}

func (s *seed64) addModel(t *testing.T, h *testHarness, slug string, caps map[string]string) *catalog.LogicalModel {
	t.Helper()
	m, err := h.repo.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		OrgID: &s.orgID, CanonicalSlug: slug, ModalityKind: catalog.ModalityChat,
		ContextWindow: 200000, MaxOutputTokens: 16384, BaseCapabilities: caps,
	})
	if err != nil {
		t.Fatalf("CreateLogicalModel(%s): %v", slug, err)
	}
	return m
}

func (s *seed64) addDeployment(t *testing.T, h *testHarness, modelID, upstream string) *catalog.ModelDeployment {
	t.Helper()
	d, err := h.repo.CreateModelDeployment(h.ctx, catalog.CreateModelDeploymentParams{
		OrgID: s.orgID, ConnectionID: s.connID, LogicalModelID: modelID,
		UpstreamModelName: upstream, State: catalog.DeployStateActiveHealthy,
		AvailabilityScope: catalog.AvailabilityAccountEntitled,
	})
	if err != nil {
		t.Fatalf("CreateModelDeployment(%s): %v", upstream, err)
	}
	return d
}

func TestTPIMP0064ModelLifecycleChain(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-lifecycle")
	m := seed.addModel(t, h, "tp64-lifecycle-model", map[string]string{"streaming": catalog.AssuranceVerified})
	orgPtr := &seed.orgID
	ctx := h.ctx

	// Illegal: retire directly from ACTIVE.
	if _, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "retire", ExpectedVersion: m.Version,
	}); !errors.Is(err, catalog.ErrInvalidStateTransition) {
		t.Fatalf("retire from ACTIVE err=%v, want invalid transition", err)
	}
	// Deprecate with sunset + replacement.
	sunset := int64(1760000000000 + 30*24*60*60*1000)
	replacement := "tp64-lifecycle-successor"
	dep, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "deprecate", ExpectedVersion: m.Version,
		SunsetAtMs: &sunset, ReplacementSlug: &replacement,
	})
	if err != nil {
		t.Fatalf("deprecate: %v", err)
	}
	if dep.State != catalog.ModelStateDeprecated || dep.SunsetAtMs == nil || *dep.SunsetAtMs != sunset ||
		dep.ReplacementModelSlug == nil || *dep.ReplacementModelSlug != replacement {
		t.Fatalf("deprecated = %+v", dep)
	}
	// Stale CAS fails.
	if _, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "drain", ExpectedVersion: m.Version,
	}); !errors.Is(err, port.ErrVersionConflict) {
		t.Fatalf("stale drain err=%v, want version conflict", err)
	}
	dr, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "drain", ExpectedVersion: dep.Version,
	})
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	dis, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "disable", ExpectedVersion: dr.Version,
	})
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	// DISABLED is reversible (BR-021-02).
	en, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "enable", ExpectedVersion: dis.Version,
	})
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	if en.State != catalog.ModelStateActive {
		t.Fatalf("enable state=%s, want ACTIVE", en.State)
	}
	dis2, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "disable", ExpectedVersion: en.Version,
	})
	if err != nil {
		t.Fatalf("disable2: %v", err)
	}
	ret, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "retire", ExpectedVersion: dis2.Version,
	})
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	del, err := h.repo.DeleteLogicalModelLifecycle(ctx, orgPtr, m.ID, ret.Version)
	if err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if del.State != catalog.ModelStateDeleted {
		t.Fatalf("deleted state=%s", del.State)
	}
	// Tombstoned models reject further transitions.
	if _, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "enable", ExpectedVersion: del.Version,
	}); !errors.Is(err, catalog.ErrTombstonedResource) {
		t.Fatalf("tombstone transition err=%v, want tombstoned", err)
	}
	// Row remains resolvable for settlement lineage (soft tombstone).
	if _, err := h.repo.GetLogicalModel(ctx, orgPtr, m.ID); err != nil {
		t.Fatalf("get tombstoned model: %v", err)
	}
}

func TestTPIMP0064UpdatePreservesIdentity(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-update")
	m := seed.addModel(t, h, "tp64-update-model", map[string]string{"streaming": catalog.AssuranceDeclared})
	depl := seed.addDeployment(t, h, m.ID, "tp64-update-upstream")
	ctxWin := int64(262144)
	updated, err := h.repo.UpdateLogicalModel(h.ctx, catalog.UpdateLogicalModelParams{
		OrgID: &seed.orgID, ModelID: m.ID, ExpectedVersion: m.Version,
		ContextWindow: &ctxWin,
		BaseCapabilities: map[string]string{
			"streaming":          catalog.AssuranceVerified,
			"strict_json_schema": catalog.AssuranceVerified,
		},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.ID != m.ID || updated.Version != m.Version+1 || updated.ContextWindow != 262144 ||
		updated.BaseCapabilities["strict_json_schema"] != catalog.AssuranceVerified {
		t.Fatalf("updated = %+v", updated)
	}
	after, err := h.repo.GetModelDeployment(h.ctx, seed.orgID, depl.ID)
	if err != nil {
		t.Fatalf("get deployment after model update: %v", err)
	}
	if after.LogicalModelID != m.ID {
		t.Fatalf("deployment rebound to %s", after.LogicalModelID)
	}
}

// seedRouteForModel inserts a route + target for blast-radius tests.
// Returns the route ID.
func seedRouteForModel(t *testing.T, h *testHarness, seed *seed64, deploymentID, slug string) string {
	t.Helper()
	now := int64(1760000000000)
	routeID := "rte_tp64testroute0000000001"
	envID := "env_tp64test000000000000000001"
	if _, err := h.store.RawDB().ExecContext(h.ctx, `
		INSERT OR IGNORE INTO environments (id, org_id, project_id, slug, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'prod', 1, ?, ?)`, envID, seed.orgID, seed.projID, now, now); err != nil {
		t.Fatalf("insert env fixture: %v", err)
	}
	if _, err := h.store.RawDB().ExecContext(h.ctx, `
		INSERT INTO route_policies (id, org_id, project_id, env_id, route_slug, strategy, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, 'PRIORITY_FAILOVER', 1, ?, ?)`,
		routeID, seed.orgID, seed.projID, envID, slug, now, now); err != nil {
		t.Fatalf("insert route: %v", err)
	}
	if _, err := h.store.RawDB().ExecContext(h.ctx, `
		INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight)
		VALUES (?, ?, ?, 1, 100)`, seed.orgID, routeID, deploymentID); err != nil {
		t.Fatalf("insert route target: %v", err)
	}
	return routeID
}

func TestTPIMP0064DeleteGuardListsDependents(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-blast")
	m := seed.addModel(t, h, "tp64-blast-model", map[string]string{"streaming": catalog.AssuranceDeclared})
	depl := seed.addDeployment(t, h, m.ID, "tp64-blast-upstream")
	routeID := seedRouteForModel(t, h, seed, depl.ID, "route_support_eu")
	orgPtr := &seed.orgID

	deps, err := h.repo.ListLogicalModelDependents(h.ctx, orgPtr, m.ID)
	if err != nil {
		t.Fatalf("dependents: %v", err)
	}
	if len(deps.DeploymentIDs) != 1 || deps.DeploymentIDs[0] != depl.ID ||
		len(deps.RouteIDs) != 1 || deps.RouteIDs[0] != routeID ||
		len(deps.RouteSlugs) != 1 || deps.RouteSlugs[0] != "route_support_eu" {
		t.Fatalf("dependents = %+v", deps)
	}
	// DELETE on a routed model fails closed listing the route (AC-021-03).
	if _, err := h.repo.DeleteLogicalModelLifecycle(h.ctx, orgPtr, m.ID, m.Version); !errors.Is(err, port.ErrResourceInUse) {
		t.Fatalf("delete routed err=%v, want resource in use", err)
	}
	// Retire is likewise guarded (disable first, then retire still blocked by route).
	dis, err := h.repo.TransitionLogicalModelLifecycle(h.ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "disable", ExpectedVersion: m.Version,
	})
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	if _, err := h.repo.TransitionLogicalModelLifecycle(h.ctx, catalog.ModelLifecycleParams{
		OrgID: orgPtr, ModelID: m.ID, Action: "retire", ExpectedVersion: dis.Version,
	}); !errors.Is(err, port.ErrResourceInUse) {
		t.Fatalf("retire routed err=%v, want resource in use", err)
	}
}

func TestTPIMP0064LicenseGate(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-license")
	ctx := h.ctx

	// Org domicile EU via license policy document.
	if _, err := h.store.RawDB().ExecContext(ctx, `
		UPDATE organizations SET license_policy_json = ? WHERE id = ?`,
		`{"domicile_jurisdiction":"EU"}`, seed.orgID); err != nil {
		t.Fatalf("set license policy: %v", err)
	}
	restricted, lrErr := h.repo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &seed.orgID, CanonicalSlug: "tp64-llama-eu", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 8192,
		LicenseClass:            catalog.LicenseClassOpenRestrictedJurisdiction,
		RestrictedJurisdictions: []string{"EU"},
	})
	if lrErr != nil {
		t.Fatalf("create restricted model: %v", lrErr)
	}
	// No waiver: deployment creation fails closed (AC-023-01).
	if _, err := h.repo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: seed.orgID, ConnectionID: seed.connID, LogicalModelID: restricted.ID,
		UpstreamModelName: "llama-4-eu", State: catalog.DeployStateActiveHealthy,
	}); !errors.Is(err, catalog.ErrModelLicenseDenied) {
		t.Fatalf("restricted deployment err=%v, want license denied", err)
	}
	// Active waiver admits (AC-023-03 first limb).
	expires := int64(1760000000000 + 90*24*60*60*1000)
	waiver, err := h.repo.GrantLicenseWaiver(ctx, seed.orgID, restricted.ID, "LEGAL-2026-091", expires, "prc_sec_rev")
	if err != nil {
		t.Fatalf("grant waiver: %v", err)
	}
	if waiver.Ref != "LEGAL-2026-091" {
		t.Fatalf("waiver = %+v", waiver)
	}
	if _, err := h.repo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: seed.orgID, ConnectionID: seed.connID, LogicalModelID: restricted.ID,
		UpstreamModelName: "llama-4-eu", State: catalog.DeployStateActiveHealthy,
	}); err != nil {
		t.Fatalf("waived deployment: %v", err)
	}
	// Expired waiver no longer admits (evaluate at a later clock via
	// the pure evaluator with the stored expiry).
	active, err := h.repo.ActiveLicenseWaiver(ctx, seed.orgID, restricted.ID)
	if err != nil || active == nil {
		t.Fatalf("active waiver = %+v err=%v", active, err)
	}
	policy, err := h.repo.LoadOrgLicensePolicy(ctx, seed.orgID)
	if err != nil {
		t.Fatalf("load policy: %v", err)
	}
	modelRow, err := h.repo.GetLogicalModel(ctx, &seed.orgID, restricted.ID)
	if err != nil {
		t.Fatalf("get restricted model: %v", err)
	}
	after := catalog.EvaluateLicenseGate(policy, "", modelRow, active, expires+1)
	if after.Allowed || after.Reason != "domicile_restricted" {
		t.Fatalf("post-expiry verdict = %+v", after)
	}
}

func TestTPIMP0064LicenseGateClassAndEnv(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-license-class")
	ctx := h.ctx
	if _, err := h.store.RawDB().ExecContext(ctx, `
		UPDATE organizations SET license_policy_json = ? WHERE id = ?`,
		`{"allowed_license_classes":["OPEN_PERMISSIVE","NON_COMMERCIAL_RESEARCH"],"env_allowed_license_classes":{"prod":["OPEN_PERMISSIVE"]}}`,
		seed.orgID); err != nil {
		t.Fatalf("set license policy: %v", err)
	}
	nc, err := h.repo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &seed.orgID, CanonicalSlug: "tp64-cc-by-nc", ModalityKind: catalog.ModalityChat,
		ContextWindow: 8192, MaxOutputTokens: 1024,
		LicenseClass: catalog.LicenseClassNonCommercialResearch, SPDXLicenseID: strPtr63("CC-BY-NC-4.0"),
	})
	if err != nil {
		t.Fatalf("create NC model: %v", err)
	}
	// Sandbox (no env narrowing entry): org list admits NC research.
	if _, err := h.repo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: seed.orgID, ConnectionID: seed.connID, LogicalModelID: nc.ID,
		UpstreamModelName: "cc-by-nc-test", State: catalog.DeployStateActiveHealthy, LicenseEnv: "sandbox",
	}); err != nil {
		t.Fatalf("sandbox NC deployment: %v", err)
	}
	// Prod narrows the class away: fail closed (AC-023-02).
	if _, err := h.repo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: seed.orgID, ConnectionID: seed.connID, LogicalModelID: nc.ID,
		UpstreamModelName: "cc-by-nc-prod", State: catalog.DeployStateActiveHealthy, LicenseEnv: "prod",
	}); !errors.Is(err, catalog.ErrModelLicenseDenied) {
		t.Fatalf("prod NC err=%v, want license denied", err)
	}
}

func TestEvaluateLicenseGateTable(t *testing.T) {
	class := func(c string, restricted ...string) *catalog.LogicalModel {
		return &catalog.LogicalModel{LicenseClass: c, RestrictedJurisdictions: restricted}
	}
	cases := []struct {
		name   string
		policy catalog.OrgLicensePolicy
		env    string
		model  *catalog.LogicalModel
		wantOK bool
	}{
		{"no policy admits", catalog.OrgLicensePolicy{}, "", class("NON_COMMERCIAL_RESEARCH"), true},
		{"domicile restricted denies", catalog.OrgLicensePolicy{DomicileJurisdiction: "EU"}, "", class("OPEN_RESTRICTED_JURISDICTION", "EU"), false},
		{"domicile other admits", catalog.OrgLicensePolicy{DomicileJurisdiction: "US"}, "", class("OPEN_RESTRICTED_JURISDICTION", "EU"), true},
		{"class outside allowed denies", catalog.OrgLicensePolicy{AllowedLicenseClasses: []string{"OPEN_PERMISSIVE"}}, "", class("NON_COMMERCIAL_RESEARCH"), false},
		{"env narrowing denies", catalog.OrgLicensePolicy{
			AllowedLicenseClasses:    []string{"OPEN_PERMISSIVE", "NON_COMMERCIAL_RESEARCH"},
			EnvAllowedLicenseClasses: map[string][]string{"prod": {"OPEN_PERMISSIVE"}},
		}, "prod", class("NON_COMMERCIAL_RESEARCH"), false},
		{"env present empty denies", catalog.OrgLicensePolicy{
			AllowedLicenseClasses:    []string{"OPEN_PERMISSIVE", "NON_COMMERCIAL_RESEARCH"},
			EnvAllowedLicenseClasses: map[string][]string{"prod": {}},
		}, "prod", class("NON_COMMERCIAL_RESEARCH"), false},
		{"env absent admits org list", catalog.OrgLicensePolicy{
			AllowedLicenseClasses:    []string{"OPEN_PERMISSIVE", "NON_COMMERCIAL_RESEARCH"},
			EnvAllowedLicenseClasses: map[string][]string{"prod": {"OPEN_PERMISSIVE"}},
		}, "sandbox", class("NON_COMMERCIAL_RESEARCH"), true},
	}
	for _, tc := range cases {
		got := catalog.EvaluateLicenseGate(tc.policy, tc.env, tc.model, nil, 1000)
		if got.Allowed != tc.wantOK {
			t.Fatalf("%s: allowed=%v reason=%s, want %v", tc.name, got.Allowed, got.Reason, tc.wantOK)
		}
	}
}

func TestTPIMP0064DiscoveryPersistAndBulkOnboard(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-discover")
	ctx := h.ctx

	// Reference catalog entry (global) matched at 100% confidence.
	ref, err := h.repo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		CanonicalSlug: "ref-model-a", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{"streaming": catalog.AssuranceVerified},
	})
	if err != nil {
		t.Fatalf("create reference model: %v", err)
	}
	_ = ref

	rows, err := h.repo.PersistDiscoveredModels(ctx, seed.orgID, seed.connID, []string{"ref-model-a", "corp-bot-v2", "ref-model-a"})
	if err != nil {
		t.Fatalf("persist discovered: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows=%d, want deduped 2: %+v", len(rows), rows)
	}
	byName := map[string]catalog.DiscoveredModel{}
	for _, r := range rows {
		byName[r.UpstreamName] = r
	}
	if byName["ref-model-a"].MatchConfidencePct != 100 || byName["ref-model-a"].MatchedSlug != "ref-model-a" {
		t.Fatalf("ref row = %+v", byName["ref-model-a"])
	}
	if byName["corp-bot-v2"].MatchConfidencePct != 0 || !byName["corp-bot-v2"].Entitled {
		t.Fatalf("custom row = %+v", byName["corp-bot-v2"])
	}
	// Re-discovery is idempotent: same deployment IDs.
	rows2, err := h.repo.PersistDiscoveredModels(ctx, seed.orgID, seed.connID, []string{"corp-bot-v2"})
	if err != nil {
		t.Fatalf("re-persist: %v", err)
	}
	if len(rows2) != 1 || rows2[0].DeploymentID != byName["corp-bot-v2"].DeploymentID {
		t.Fatalf("re-discovery not idempotent: %+v vs %+v", rows2, byName["corp-bot-v2"])
	}

	// Bulk onboard: ref at 100% needs no confirmation; mixing in the
	// unconfirmed custom model rolls the whole batch back.
	if _, err := h.repo.BulkOnboard(ctx, catalog.BulkOnboardParams{
		OrgID: seed.orgID, ConnectionID: seed.connID,
		Items: []catalog.BulkOnboardItem{
			{UpstreamModelName: "ref-model-a"},
			{UpstreamModelName: "corp-bot-v2"},
		},
	}); !errors.Is(err, catalog.ErrAmbiguousRateConfirmation) {
		t.Fatalf("mixed batch err=%v, want ambiguous confirmation", err)
	}
	listed, err := h.repo.ListDiscoveredModels(ctx, seed.orgID, seed.connID)
	if err != nil {
		t.Fatalf("list discovered: %v", err)
	}
	for _, r := range listed {
		if r.LifecycleState != catalog.ModelStateDiscovered {
			t.Fatalf("batch rollback failed: %s still %s", r.UpstreamName, r.LifecycleState)
		}
	}
	// Ref alone onboards; custom with confirm_rate onboards.
	onboarded, err := h.repo.BulkOnboard(ctx, catalog.BulkOnboardParams{
		OrgID: seed.orgID, ConnectionID: seed.connID,
		Items: []catalog.BulkOnboardItem{
			{UpstreamModelName: "ref-model-a"},
			{UpstreamModelName: "corp-bot-v2", ConfirmRate: true},
		},
	})
	if err != nil {
		t.Fatalf("bulk onboard: %v", err)
	}
	if len(onboarded) != 2 {
		t.Fatalf("onboarded=%d", len(onboarded))
	}
	for _, d := range onboarded {
		if d.State != catalog.DeployStateActiveHealthy || d.LifecycleState != catalog.ModelStateActive ||
			d.AvailabilityScope != catalog.AvailabilityAccountEntitled {
			t.Fatalf("onboarded deployment = %+v", d)
		}
	}
	// Placeholder logical model flipped DISCOVERED -> ACTIVE.
	customModel, err := h.repo.GetLogicalModel(ctx, &seed.orgID, byName["corp-bot-v2"].LogicalModelID)
	if err != nil {
		t.Fatalf("get custom model: %v", err)
	}
	if customModel.State != catalog.ModelStateActive {
		t.Fatalf("custom model state=%s", customModel.State)
	}
}

func TestTPIMP0064OnPremCloudRelayBlocked(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-onprem")
	ctx := h.ctx
	rows, err := h.repo.PersistDiscoveredModels(ctx, seed.orgID, seed.onPremConnID, []string{"qwen3:32b", "deepseek-v3.1:cloud"})
	if err != nil {
		t.Fatalf("persist onprem: %v", err)
	}
	byName := map[string]catalog.DiscoveredModel{}
	for _, r := range rows {
		byName[r.UpstreamName] = r
	}
	if !byName["deepseek-v3.1:cloud"].ResidencyBlocked {
		t.Fatalf("cloud relay not flagged: %+v", byName["deepseek-v3.1:cloud"])
	}
	if byName["qwen3:32b"].ResidencyBlocked {
		t.Fatalf("local model wrongly flagged: %+v", byName["qwen3:32b"])
	}
	if _, err := h.repo.BulkOnboard(ctx, catalog.BulkOnboardParams{
		OrgID: seed.orgID, ConnectionID: seed.onPremConnID,
		Items: []catalog.BulkOnboardItem{{UpstreamModelName: "deepseek-v3.1:cloud", ConfirmRate: true}},
	}); !errors.Is(err, catalog.ErrResidencyViolation) {
		t.Fatalf("cloud onboard err=%v, want residency violation", err)
	}
	if _, err := h.repo.BulkOnboard(ctx, catalog.BulkOnboardParams{
		OrgID: seed.orgID, ConnectionID: seed.onPremConnID,
		Items: []catalog.BulkOnboardItem{{UpstreamModelName: "qwen3:32b", ConfirmRate: true}},
	}); err != nil {
		t.Fatalf("local onboard: %v", err)
	}
	// Not-entitled names (never discovered) fail 422-class errors.
	if _, err := h.repo.BulkOnboard(ctx, catalog.BulkOnboardParams{
		OrgID: seed.orgID, ConnectionID: seed.onPremConnID,
		Items: []catalog.BulkOnboardItem{{UpstreamModelName: "never-discovered", ConfirmRate: true}},
	}); !errors.Is(err, catalog.ErrModelNotEntitled) {
		t.Fatalf("undiscovered onboard err=%v, want not entitled", err)
	}
}

func TestTPIMP0064DeprecationsRadar(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-radar")
	ctx := h.ctx
	now := int64(1760000000000)
	m := seed.addModel(t, h, "tp64-radar-model", map[string]string{"streaming": catalog.AssuranceDeclared})
	sunset := now + 30*24*60*60*1000
	if _, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: &seed.orgID, ModelID: m.ID, Action: "deprecate", ExpectedVersion: m.Version,
		SunsetAtMs: &sunset,
	}); err != nil {
		t.Fatalf("deprecate: %v", err)
	}
	rows, err := h.repo.ListModelDeprecations(ctx, seed.orgID)
	if err != nil {
		t.Fatalf("radar: %v", err)
	}
	found := false
	for _, r := range rows {
		if r.LogicalModelID == m.ID {
			found = true
			if r.Horizon != "30d" || r.State != catalog.ModelStateDeprecated {
				t.Fatalf("radar row = %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("radar missing deprecated model: %+v", rows)
	}
	if got := catalog.DeprecationHorizon(now-1, now); got != "past_eol" {
		t.Fatalf("past horizon=%s", got)
	}
	if got := catalog.DeprecationHorizon(now+7*24*60*60*1000, now); got != "7d" {
		t.Fatalf("7d horizon=%s", got)
	}
	if got := catalog.DeprecationHorizon(now+90*24*60*60*1000, now); got != "90d" {
		t.Fatalf("90d horizon=%s", got)
	}
}

// insertSettlement64 writes one usage_settlements row for advisor tests.
func insertSettlement64(t *testing.T, h *testHarness, seed *seed64, deploymentID, suffix string, inputTokens, outputTokens, costMicros int64) {
	t.Helper()
	now := int64(1760000000000)
	_, err := h.store.RawDB().ExecContext(h.ctx, `
		INSERT INTO usage_settlements (
			id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id,
			plane, deployment_id, logical_model_slug, billing_mode, usage_accuracy,
			input_tokens, output_tokens, total_cost_micros
		) VALUES (?, ?, ?, ?, ?, 'env_unused', 'vk_tp64', 'PROVIDER', ?, 'tp64-advisor-current', 'COMMERCIAL_API', 'EXACT', ?, ?, ?)`,
		"stl_tp64"+suffix, now, "req_tp64"+suffix, seed.orgID, seed.projID, deploymentID, inputTokens, outputTokens, costMicros)
	if err != nil {
		t.Fatalf("insert settlement %s: %v", suffix, err)
	}
}

func TestTPIMP0064MigrationAdvisor(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-advisor")
	ctx := h.ctx

	current := seed.addModel(t, h, "tp64-advisor-current", map[string]string{
		"streaming": catalog.AssuranceVerified, "strict_json_schema": catalog.AssuranceVerified,
	})
	currentDepl := seed.addDeployment(t, h, current.ID, "current-upstream")
	// Deprecate with sunset at T-30d.
	sunset := int64(1760000000000 + 30*24*60*60*1000)
	if _, err := h.repo.TransitionLogicalModelLifecycle(ctx, catalog.ModelLifecycleParams{
		OrgID: &seed.orgID, ModelID: current.ID, Action: "deprecate", ExpectedVersion: current.Version,
		SunsetAtMs: &sunset,
	}); err != nil {
		t.Fatalf("deprecate current: %v", err)
	}
	current, _ = h.repo.GetLogicalModel(ctx, &seed.orgID, current.ID)

	// Candidate: 128k context, streaming only, entitled + active on
	// the connection with a priced rate card (per-1M nano-USD).
	candidate, err := h.repo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &seed.orgID, CanonicalSlug: "tp64-advisor-successor", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 8192,
		BaseCapabilities: map[string]string{"streaming": catalog.AssuranceVerified},
	})
	if err != nil {
		t.Fatalf("create candidate: %v", err)
	}
	candDepl, err := h.repo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: seed.orgID, ConnectionID: seed.connID, LogicalModelID: candidate.ID,
		UpstreamModelName: "successor-upstream", State: catalog.DeployStateActiveHealthy,
		AvailabilityScope: catalog.AvailabilityAccountEntitled,
		Pricing: snapshot.PricingNanoUSD{
			InputPer1MNanoUSD: 3000000, OutputPer1MNanoUSD: 15000000,
		},
	})
	if err != nil {
		t.Fatalf("create candidate deployment: %v", err)
	}
	_ = candDepl

	// Insufficient history before any settlements.
	early, err := h.repo.AdviseMigration(ctx, catalog.MigrationAdviceParams{
		OrgID: seed.orgID, ModelID: current.ID, CandidateModelID: candidate.ID, ConnectionID: seed.connID,
	})
	if err != nil {
		t.Fatalf("advise (no history): %v", err)
	}
	if !early.InsufficientHistory {
		t.Fatalf("expected insufficient history, got %+v", early)
	}

	// 10 settlements: 9 at 50k input, 1 at 150k (over the 128k
	// candidate window) = 10% regression (AC-022-02).
	for i := 0; i < 9; i++ {
		insertSettlement64(t, h, seed, currentDepl.ID, fmt.Sprintf("_%d", i), 50000, 1000, 100)
	}
	insertSettlement64(t, h, seed, currentDepl.ID, "_over", 150000, 1000, 100)

	advice, err := h.repo.AdviseMigration(ctx, catalog.MigrationAdviceParams{
		OrgID: seed.orgID, ModelID: current.ID, CandidateModelID: candidate.ID, ConnectionID: seed.connID,
	})
	if err != nil {
		t.Fatalf("advise: %v", err)
	}
	if advice.TraceCount30d != 10 || advice.PeakInputTokens != 150000 {
		t.Fatalf("advice traces = %+v", advice)
	}
	if advice.CapabilityParityPct != 50 || len(advice.MissingCapabilities) != 1 {
		t.Fatalf("parity = %+v", advice)
	}
	if !advice.Blocking {
		t.Fatalf("expected blocking advice: %+v", advice)
	}
	hasFlag := func(want string) bool {
		for _, f := range advice.Flags {
			if f == want {
				return true
			}
		}
		return false
	}
	if !hasFlag("CONTEXT_WINDOW_REGRESSION") || advice.ContextRegressionPct != 10 {
		t.Fatalf("context flag missing: %+v", advice)
	}
	if !hasFlag("CAPABILITY_GAP") {
		t.Fatalf("capability flag missing: %+v", advice)
	}
	if advice.UncertaintyNotice == "" {
		t.Fatalf("missing BRULE-052 uncertainty notice")
	}
	// Cost projection: input tokens = 9*50k+150k=600k, output=10k.
	// Candidate: 600k*3_000_000/1M + 10k*15_000_000/1M nano
	// = 1_800_000 + 150_000 = 1_950_000 nano = 1950 micros.
	// Current recorded: 10*100 = 1000 micros. Delta = +950.
	if advice.CandidateCostMicros30d == nil || *advice.CandidateCostMicros30d != 1950 {
		t.Fatalf("candidate projection = %v, want 1950", advice.CandidateCostMicros30d)
	}
	if advice.CostDeltaMicros30d == nil || *advice.CostDeltaMicros30d != 950 {
		t.Fatalf("delta = %v, want 950", advice.CostDeltaMicros30d)
	}
	if advice.Horizon != "30d" {
		t.Fatalf("horizon=%s", advice.Horizon)
	}

	// Candidate not entitled on a different connection blocks cutover.
	stranger, err := h.repo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &seed.orgID, CanonicalSlug: "tp64-advisor-stranger", ModalityKind: catalog.ModalityChat,
		ContextWindow: 262144, MaxOutputTokens: 8192,
		BaseCapabilities: map[string]string{"streaming": catalog.AssuranceVerified, "strict_json_schema": catalog.AssuranceVerified},
	})
	if err != nil {
		t.Fatalf("create stranger: %v", err)
	}
	blocked, err := h.repo.AdviseMigration(ctx, catalog.MigrationAdviceParams{
		OrgID: seed.orgID, ModelID: current.ID, CandidateModelID: stranger.ID, ConnectionID: seed.connID,
	})
	if err != nil {
		t.Fatalf("advise stranger: %v", err)
	}
	foundEntitlement := false
	for _, f := range blocked.Flags {
		if f == "REQUIRES_PROVIDER_ENTITLEMENT" {
			foundEntitlement = true
		}
	}
	if !foundEntitlement || !blocked.Blocking {
		t.Fatalf("stranger advice = %+v", blocked)
	}
}

// CR Optional regression: capability parity is assurance-tier
// aware — a DECLARED candidate capability does not cover a VERIFIED
// current capability.
func TestTPIMP0064MigrationAdvisorTierParity(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-tierparity")
	ctx := h.ctx
	current := seed.addModel(t, h, "tp64-tier-current", map[string]string{
		"streaming": catalog.AssuranceVerified,
	})
	candidate := seed.addModel(t, h, "tp64-tier-candidate", map[string]string{
		"streaming": catalog.AssuranceDeclared,
	})
	advice, err := h.repo.AdviseMigration(ctx, catalog.MigrationAdviceParams{
		OrgID: seed.orgID, ModelID: current.ID, CandidateModelID: candidate.ID,
	})
	if err != nil {
		t.Fatalf("advise: %v", err)
	}
	if !advice.Blocking || advice.CapabilityParityPct != 0 {
		t.Fatalf("tier-downgrade advice = %+v, want blocking at 0%% parity", advice)
	}
	foundGap := false
	for _, f := range advice.Flags {
		if f == "CAPABILITY_GAP" {
			foundGap = true
		}
	}
	if !foundGap || len(advice.MissingCapabilities) != 1 || advice.MissingCapabilities[0] != "streaming" {
		t.Fatalf("tier-downgrade advice flags=%v missing=%v", advice.Flags, advice.MissingCapabilities)
	}
}

func TestTPIMP0064MigrationCutover(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed64(t, h, "tp64-cutover")
	ctx := h.ctx
	current := seed.addModel(t, h, "tp64-cutover-current", map[string]string{"streaming": catalog.AssuranceVerified})
	fromDepl := seed.addDeployment(t, h, current.ID, "cutover-from")
	candidate := seed.addModel(t, h, "tp64-cutover-next", map[string]string{"streaming": catalog.AssuranceVerified})
	toDepl := seed.addDeployment(t, h, candidate.ID, "cutover-to")
	routeID := seedRouteForModel(t, h, seed, fromDepl.ID, "route_claims")

	newVersion, err := h.repo.ApplyMigrationCutover(ctx, catalog.MigrationCutoverParams{
		OrgID: seed.orgID, RouteID: routeID, ExpectedRouteVersion: 1,
		FromDeploymentID: fromDepl.ID, ToDeploymentID: toDepl.ID,
		FromModelID: current.ID, CandidateModelID: candidate.ID,
	})
	if err != nil {
		t.Fatalf("cutover: %v", err)
	}
	if newVersion != 2 {
		t.Fatalf("route version=%d, want 2", newVersion)
	}
	// Stale route version now conflicts.
	if _, err := h.repo.ApplyMigrationCutover(ctx, catalog.MigrationCutoverParams{
		OrgID: seed.orgID, RouteID: routeID, ExpectedRouteVersion: 1,
		FromDeploymentID: toDepl.ID, ToDeploymentID: fromDepl.ID,
		FromModelID: candidate.ID, CandidateModelID: current.ID,
	}); !errors.Is(err, port.ErrVersionConflict) {
		t.Fatalf("stale cutover err=%v, want version conflict", err)
	}
	// Route target now points at the candidate deployment.
	var target string
	if err := h.store.RawDB().QueryRowContext(ctx,
		`SELECT deployment_id FROM route_targets WHERE org_id = ? AND route_id = ?`, seed.orgID, routeID).Scan(&target); err != nil {
		t.Fatalf("read route target: %v", err)
	}
	if target != toDepl.ID {
		t.Fatalf("route target=%s, want %s", target, toDepl.ID)
	}
}
