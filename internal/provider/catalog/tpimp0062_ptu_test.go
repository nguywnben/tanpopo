// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/declarative"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/testkit/fakellm"
)

// TP-IMP-0062 / FEAT-016 AC-016-01..03: PTU spillover planning is pure
// integer math over the commitment; excess spills only to residency-
// compliant PAYG fallbacks, or sheds (429 semantics) when disallowed.
func TestTPIMP0062PTUPlannerACs(t *testing.T) {
	base := catalog.PTUCommitment{
		CommittedTPM: 100_000, CommittedRPM: 10_000,
		SoftSpilloverPct: 90, PriorityHeadroomPct: 0,
	}
	euFallback := []catalog.PTUFallbackCandidate{{DeploymentID: "dpl_eu_payg", DataRegion: "EU", Routable: true}}

	// AC-016-01: 150k TPM demand on 100k EU PTU @90% soft -> 90k PROVISIONED,
	// 60k PAYG_SPILLOVER to the EU fallback, zero shed.
	plan := catalog.PlanPTUCapacity(catalog.PTUPlanInput{
		Commitment: base, HomeRegion: "EU",
		RequestTPM: 150_000, RequestRPM: 1_000, Fallbacks: euFallback,
	})
	if plan.Tier != catalog.PTUTierPaygSpillover || plan.ProvisionedTPM != 90_000 || plan.SpilloverTPM != 60_000 || plan.ShedTPM != 0 {
		t.Fatalf("AC-016-01 plan = %+v", plan)
	}
	if plan.FallbackDeploymentID != "dpl_eu_payg" {
		t.Fatalf("AC-016-01 fallback = %q, want dpl_eu_payg", plan.FallbackDeploymentID)
	}

	// AC-016-02: EU-fenced saturated PTU prunes the US_EAST_1 PAYG candidate
	// 100% at the residency step; excess sheds instead of crossing regions.
	plan = catalog.PlanPTUCapacity(catalog.PTUPlanInput{
		Commitment: base, HomeRegion: "EU",
		RequestTPM: 150_000, RequestRPM: 1_000,
		Fallbacks: []catalog.PTUFallbackCandidate{{DeploymentID: "dpl_us_payg", DataRegion: "US_EAST_1", Routable: true}},
	})
	if plan.SpilloverTPM != 0 || plan.ShedTPM != 60_000 || plan.Tier != catalog.PTUTierShed {
		t.Fatalf("AC-016-02 plan = %+v", plan)
	}

	// AC-016-03: disallow_payg_spillover -> excess shed with Retry-After,
	// 0 PAYG_SPILLOVER spend even when a compliant fallback exists.
	noSpill := base
	noSpill.DisallowPaygSpillover = true
	plan = catalog.PlanPTUCapacity(catalog.PTUPlanInput{
		Commitment: noSpill, HomeRegion: "EU",
		RequestTPM: 150_000, RequestRPM: 1_000, Fallbacks: euFallback,
	})
	if plan.SpilloverTPM != 0 || plan.ShedTPM != 60_000 || plan.RetryAfterSeconds <= 0 {
		t.Fatalf("AC-016-03 plan = %+v", plan)
	}

	// Within soft quota: fully PROVISIONED.
	plan = catalog.PlanPTUCapacity(catalog.PTUPlanInput{
		Commitment: base, HomeRegion: "EU",
		RequestTPM: 50_000, RequestRPM: 5_000, Fallbacks: euFallback,
	})
	if plan.Tier != catalog.PTUTierProvisioned || plan.ProvisionedTPM != 50_000 || plan.SpilloverTPM != 0 {
		t.Fatalf("within-quota plan = %+v", plan)
	}

	// Priority headroom: committed 100k, soft 100%, headroom 10% reserves
	// 10k TPM for priority traffic; non-priority demand beyond 90k spills.
	headroom := base
	headroom.SoftSpilloverPct = 100
	headroom.PriorityHeadroomPct = 10
	plan = catalog.PlanPTUCapacity(catalog.PTUPlanInput{
		Commitment: headroom, HomeRegion: "EU", WindowTPMUsed: 85_000,
		RequestTPM: 10_000, RequestRPM: 0, Fallbacks: euFallback,
	})
	if plan.ProvisionedTPM != 5_000 || plan.SpilloverTPM != 5_000 {
		t.Fatalf("headroom non-priority plan = %+v", plan)
	}
	plan = catalog.PlanPTUCapacity(catalog.PTUPlanInput{
		Commitment: headroom, HomeRegion: "EU", WindowTPMUsed: 85_000, Priority: true,
		RequestTPM: 10_000, RequestRPM: 0, Fallbacks: euFallback,
	})
	if plan.ProvisionedTPM != 10_000 || plan.SpilloverTPM != 0 {
		t.Fatalf("headroom priority plan = %+v", plan)
	}
}

func TestTPIMP0062PTUValidation(t *testing.T) {
	valid := catalog.UpsertPTUCommitmentParams{
		OrgID: "org_x", DeploymentID: "dpl_x",
		CommittedTPM: 1000, CommittedRPM: 100,
		HourlyMicros: 2500, HourlyPicoRem: 123456,
		SoftSpilloverPct: 90, PriorityHeadroomPct: 10,
	}
	if err := catalog.ValidatePTUCommitmentParams(valid); err != nil {
		t.Fatalf("valid params rejected: %v", err)
	}
	bads := []catalog.UpsertPTUCommitmentParams{
		{OrgID: "", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 90},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 0, CommittedRPM: 0, SoftSpilloverPct: 90},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: -1, SoftSpilloverPct: 90},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 0},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 101},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 90, PriorityHeadroomPct: 51},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 90, HourlyMicros: -1},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 90, HourlyPicoRem: 1_000_000},
		{OrgID: "org_x", DeploymentID: "dpl_x", CommittedTPM: 1, SoftSpilloverPct: 90, HourlyPicoRem: -1},
	}
	for i, bad := range bads {
		if err := catalog.ValidatePTUCommitmentParams(bad); err == nil {
			t.Fatalf("bad[%d] accepted: %+v", i, bad)
		}
	}
}

// seedTPIMP0062Deployment builds org->adapter->connection->model->deployment
// through the catalog harness (mirrors the catalog_test.go chain setup).
func seedTPIMP0062Deployment(t *testing.T, h *testHarness) (orgID, deploymentID string) {
	t.Helper()
	orgID, projID, approverID := h.createOrgProjectApprover(t, "tp62-ptu")
	llm := fakellm.NewServer(t)
	t.Cleanup(llm.Close)
	u, err := url.Parse(llm.URL())
	if err != nil {
		t.Fatal(err)
	}
	const manifestYAMLFmt = `
apiVersion: tanpopo.dev/extension/v1alpha1
kind: DeclarativeProviderAdapter
metadata:
  id: "@tanpopo/adapter-openai-test"
  name: OpenAI Declarative Test Adapter
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "declarative"
secretSlots:
  - slot: "api_key"
    requiredForAuthMethods: ["api_key"]
permissions:
  networkEgress:
    allowedHosts: ["%s"]
    allowPrivateIp: true
    requireTls: false
adapter:
  slug: openai
  baseUrl: %q
  supportedDialects: ["openai_chat"]
  endpoints:
    models: "/v1/models"
    chat: "/v1/chat/completions"
  auth:
    - slot: "api_key"
      mode: "host_blind_inject"
      location: "header"
      headerName: "Authorization"
      prefix: "Bearer "
  requestMapping:
    injectStreamUsage: true
`
	manifestYAML := fmt.Sprintf(manifestYAMLFmt, u.Hostname(), llm.URL())
	installID := h.installDeclarativePackage(t, "@tanpopo/adapter-openai-test", approverID, manifestYAML)
	if parsed, perr := declarative.ParseDeclarativeManifestYAML([]byte(manifestYAML)); perr != nil || parsed == nil {
		t.Fatalf("manifest parse: %v", perr)
	}
	adp, err := h.repo.CreateProviderAdapter(h.ctx, catalog.CreateProviderAdapterParams{
		InstallationID: installID, AdapterSlug: "openai",
		SupportedDialects: []string{"openai_chat"}, AllowedHosts: []string{u.Hostname()},
	})
	if err != nil {
		t.Fatalf("CreateProviderAdapter failed: %v", err)
	}
	conn, err := h.repo.CreateProviderConnection(h.ctx, catalog.CreateProviderConnectionParams{
		OrgID: orgID, OwnerProjectID: &projID, AdapterID: adp.ID,
		Name: "TP62 Main", EndpointBaseURL: llm.URL(), AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.1/32"}, DataRegion: "EU",
		BillingMode: catalog.BillingModeCommercialAPI, AuthMode: catalog.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("CreateProviderConnection failed: %v", err)
	}
	lmodel, err := h.repo.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		CanonicalSlug: "tp62-model", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 16384,
		BaseCapabilities: map[string]string{"streaming": catalog.AssuranceDeclared},
	})
	if err != nil {
		t.Fatalf("CreateLogicalModel failed: %v", err)
	}
	depl, err := h.repo.CreateModelDeployment(h.ctx, catalog.CreateModelDeploymentParams{
		OrgID: orgID, ConnectionID: conn.ID, LogicalModelID: lmodel.ID,
		UpstreamModelName: "tp62-upstream", AssuranceLevel: catalog.AssuranceDeclared,
		Pricing: snapshot.PricingNanoUSD{InputPer1MNanoUSD: 1000, OutputPer1MNanoUSD: 2000},
	})
	if err != nil {
		t.Fatalf("CreateModelDeployment failed: %v", err)
	}
	return orgID, depl.ID
}

func TestTPIMP0062PTURepositoryCRUD(t *testing.T) {
	h := newTestHarness(t)
	orgID, depID := seedTPIMP0062Deployment(t, h)
	ctx := context.Background()

	created, err := h.repo.UpsertPTUCommitment(ctx, catalog.UpsertPTUCommitmentParams{
		OrgID: orgID, DeploymentID: depID,
		CommittedTPM: 100_000, CommittedRPM: 10_000,
		HourlyMicros: 2500, HourlyPicoRem: 123456,
		SoftSpilloverPct: 90, PriorityHeadroomPct: 10,
	})
	if err != nil {
		t.Fatalf("Upsert create: %v", err)
	}
	if created.Version != 1 || !strings.HasPrefix(created.ID, "ptu_") {
		t.Fatalf("created = %+v", created)
	}
	if got := created.HourlyCommitment.String(); got != "2500123456" {
		t.Fatalf("hourly picos = %q, want 2500123456", got)
	}

	updated, err := h.repo.UpsertPTUCommitment(ctx, catalog.UpsertPTUCommitmentParams{
		OrgID: orgID, DeploymentID: depID, ExpectedVersion: 1,
		CommittedTPM: 150_000, CommittedRPM: 12_000,
		HourlyMicros: 2500, HourlyPicoRem: 0,
		SoftSpilloverPct: 85, DisallowPaygSpillover: true,
	})
	if err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	if updated.Version != 2 || updated.CommittedTPM != 150_000 || !updated.DisallowPaygSpillover {
		t.Fatalf("updated = %+v", updated)
	}

	// Stale CAS fails closed.
	if _, err := h.repo.UpsertPTUCommitment(ctx, catalog.UpsertPTUCommitmentParams{
		OrgID: orgID, DeploymentID: depID, ExpectedVersion: 1,
		CommittedTPM: 1, SoftSpilloverPct: 90,
	}); err == nil {
		t.Fatal("stale ExpectedVersion must conflict")
	}

	got, err := h.repo.GetPTUCommitment(ctx, orgID, depID)
	if err != nil || got.Version != 2 || got.SoftSpilloverPct != 85 {
		t.Fatalf("Get = %+v err=%v", got, err)
	}
	if _, err := h.repo.GetPTUCommitment(ctx, "org_other", depID); err == nil {
		t.Fatal("cross-org Get must miss (tenant isolation)")
	}
	if err := h.repo.DeletePTUCommitment(ctx, orgID, depID, 1); err == nil {
		t.Fatal("stale delete must conflict")
	}
	if err := h.repo.DeletePTUCommitment(ctx, orgID, depID, 2); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := h.repo.GetPTUCommitment(ctx, orgID, depID); err == nil {
		t.Fatal("Get after delete must miss")
	}
}
