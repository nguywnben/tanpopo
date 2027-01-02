// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/declarative"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/fakellm"
)

// TP-IMP-0063 (FEAT-017/018/020): rate-card v3 precedence, signed
// pack import, >25% quarantine, drift advisory, and reset.

type seed63 struct {
	orgID, projID, approverID, connID string
}

func (s *seed63) addDeployment(t *testing.T, h *testHarness, slug string) (logicalID string, deploymentID string) {
	t.Helper()
	lmodel, err := h.repo.CreateLogicalModel(h.ctx, catalog.CreateLogicalModelParams{
		CanonicalSlug: slug, ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 16384,
		BaseCapabilities: map[string]string{"streaming": catalog.AssuranceDeclared},
	})
	if err != nil {
		t.Fatalf("CreateLogicalModel(%s): %v", slug, err)
	}
	depl, err := h.repo.CreateModelDeployment(h.ctx, catalog.CreateModelDeploymentParams{
		OrgID: s.orgID, ConnectionID: s.connID, LogicalModelID: lmodel.ID,
		UpstreamModelName: slug + "-upstream", State: catalog.DeployStateActiveHealthy,
	})
	if err != nil {
		t.Fatalf("CreateModelDeployment(%s): %v", slug, err)
	}
	return lmodel.ID, depl.ID
}

func setupSeed63(t *testing.T, h *testHarness, orgSlug string) *seed63 {
	t.Helper()
	orgID, projID, approverID := h.createOrgProjectApprover(t, orgSlug)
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
		t.Fatalf("CreateProviderAdapter: %v", err)
	}
	conn, err := h.repo.CreateProviderConnection(h.ctx, catalog.CreateProviderConnectionParams{
		OrgID: orgID, OwnerProjectID: &projID, AdapterID: adp.ID,
		Name: "TP63 Main", EndpointBaseURL: llm.URL(), AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.1/32"}, DataRegion: "EU",
		BillingMode: catalog.BillingModeCommercialAPI, AuthMode: catalog.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("CreateProviderConnection: %v", err)
	}
	return &seed63{orgID: orgID, projID: projID, approverID: approverID, connID: conn.ID}
}

func tier63(unit string, pico string) pricing.RateTierV3 {
	v, err := pricing.ParsePicoStr(pico)
	if err != nil {
		panic(err)
	}
	return pricing.RateTierV3{UnitKind: pricing.UnitKind(unit), ServiceTier: pricing.TierStandard, RatePicos: v, Denominator: 1}
}

func strPtr63(s string) *string { return &s }

func TestTPIMP0063RateCardPrecedenceAndCRUD(t *testing.T) {
	h := newTestHarness(t)
	seed := setupSeed63(t, h, "tp63-crud")
	_, depID := seed.addDeployment(t, h, "tp63-crud-model")
	ctx := h.ctx
	tiers := []pricing.RateTierV3{tier63("INPUT_TOKEN", "1000"), tier63("OUTPUT_TOKEN", "2000")}

	// Sticky override requires a contract memo (BR-020-01).
	_, err := h.repo.CreateRateCardVersion(ctx, seed.orgID, catalog.CreateRateCardVersionParams{
		DeploymentID: &depID, PrecedenceLayer: pricing.LayerStickyEnterpriseOverride, Tiers: tiers,
	})
	if !errors.Is(err, pricing.ErrInvalidRateCard) {
		t.Fatalf("sticky without memo err=%v, want invalid_rate_card", err)
	}
	memo := "EDP-2026-001"
	sticky, err := h.repo.CreateRateCardVersion(ctx, seed.orgID, catalog.CreateRateCardVersionParams{
		DeploymentID: &depID, PrecedenceLayer: pricing.LayerStickyEnterpriseOverride,
		ContractRefMemo: &memo, Tiers: tiers,
	})
	if err != nil {
		t.Fatalf("create sticky: %v", err)
	}
	if sticky.VersionNum != 1 || sticky.LayerName() != "STICKY_ENTERPRISE_OVERRIDE" {
		t.Fatalf("sticky = %+v", sticky)
	}
	if !strings.HasPrefix(sticky.ID, "rcv_") {
		t.Fatalf("sticky id prefix = %q, want rcv_", sticky.ID)
	}
	live, err := h.repo.CreateRateCardVersion(ctx, seed.orgID, catalog.CreateRateCardVersionParams{
		DeploymentID: &depID, PrecedenceLayer: pricing.LayerLiveProviderDiscovery,
		Tiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "900")},
	})
	if err != nil {
		t.Fatalf("create live: %v", err)
	}
	_ = live
	resolved, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve sticky: %v", err)
	}
	if resolved.Version.ID != sticky.ID || resolved.Layer != 1 {
		t.Fatalf("resolved = layer %d id %s, want sticky", resolved.Layer, resolved.Version.ID)
	}
	// Supersede sticky: mints v2, end-dates v1, tiers immutable.
	newTiers := []pricing.RateTierV3{tier63("INPUT_TOKEN", "800")}
	succ, err := h.repo.SupersedeRateCardOverride(ctx, seed.orgID, sticky.ID, 1, catalog.UpdateRateCardOverrideParams{Tiers: newTiers})
	if err != nil {
		t.Fatalf("supersede sticky: %v", err)
	}
	if succ.VersionNum != 2 {
		t.Fatalf("successor version_num=%d, want 2", succ.VersionNum)
	}
	oldLoaded, err := h.repo.GetRateCardVersion(ctx, seed.orgID, sticky.ID)
	if err != nil {
		t.Fatalf("reload old sticky: %v", err)
	}
	if oldLoaded.EffectiveUntilMs == nil || len(oldLoaded.Tiers) != 2 || oldLoaded.Tiers[0].RatePicos.String() != "1000" {
		t.Fatalf("superseded version mutated: %+v tiers=%v", oldLoaded, oldLoaded.Tiers)
	}
	// Stale CAS fails.
	if _, err := h.repo.SupersedeRateCardOverride(ctx, seed.orgID, sticky.ID, 1, catalog.UpdateRateCardOverrideParams{Tiers: newTiers}); !errors.Is(err, port.ErrVersionConflict) {
		t.Fatalf("stale supersede err=%v, want version conflict", err)
	}
	// Reset (end-date) falls through to Layer 2.
	if err := h.repo.EndDateRateCardVersion(ctx, seed.orgID, succ.ID, 2, 0); err != nil {
		t.Fatalf("end sticky: %v", err)
	}
	resolved2, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve after reset: %v", err)
	}
	if resolved2.Layer != 2 || resolved2.Version.Tiers[0].RatePicos.String() != "900" {
		t.Fatalf("after reset resolved layer=%d tiers=%v, want live 900", resolved2.Layer, resolved2.Version.Tiers)
	}
	// Cross-tenant invisibility (AC-020-03 at repo scope).
	other := setupSeed63SecondOrg(t, h, seed)
	if _, err := h.repo.GetRateCardVersion(ctx, other.orgID, sticky.ID); !errors.Is(err, catalog.ErrRateCardNotFound) {
		t.Fatalf("cross-org get err=%v, want not found", err)
	}
}

// setupSeed63SecondOrg builds a second org sharing the harness
// adapter install (deployments stay tenant-scoped by org).
func setupSeed63SecondOrg(t *testing.T, h *testHarness, first *seed63) *seed63 {
	t.Helper()
	orgID, projID, approverID := h.createOrgProjectApprover(t, "tp63-crud-other")
	// Reuse connectivity: create a fresh connection under the new
	// org through direct repo calls is heavy; instead assert via
	// a synthetic org ID for read-barrier purposes.
	_ = projID
	_ = approverID
	return &seed63{orgID: orgID, projID: projID, approverID: approverID, connID: first.connID}
}

func buildPack63(t *testing.T, h *testHarness, packVersion string, entries []catalog.PackModelEntry, issuedMs int64, expiresMs int64) []byte {
	t.Helper()
	env := &catalog.PackEnvelope{
		PackID: "test-catalog", PackVersion: packVersion,
		IssuedAtMs: issuedMs, ExpiresAtMs: expiresMs, Models: entries,
		Ed25519KeyID: "test-pack-key-1",
	}
	payload, err := catalog.PackPayloadJCS(env)
	if err != nil {
		t.Fatalf("payload JCS: %v", err)
	}
	digest, sigB64 := catalog.SignPackPayloadForTest(payload, h.privKey)
	env.PayloadJCSDigest = digest
	env.Ed25519SigB64 = sigB64
	models := make([]any, len(entries))
	for i, m := range entries {
		tiers := make([]any, len(m.RateTiers))
		for j, tier := range m.RateTiers {
			tiers[j] = map[string]any{
				"unit_kind": string(tier.UnitKind), "service_tier": string(tier.ServiceTier),
				"rate_pico_usd": tier.RatePicos.String(), "unit_denominator": tier.Denominator,
				"min_context_tokens": tier.MinContextTokens,
			}
		}
		entry := map[string]any{
			"canonical_model_id": m.CanonicalModelID, "provider_family": m.ProviderFamily,
			"effective_from_ms": m.EffectiveFromMs, "rate_tiers": tiers,
		}
		if m.DeprecatedSunsetMs != nil {
			entry["deprecated_sunset_ms"] = *m.DeprecatedSunsetMs
		}
		models[i] = entry
	}
	raw, err := json.Marshal(map[string]any{
		"envelope_kind":      catalog.PackEnvelopeKind,
		"pack_id":            env.PackID,
		"pack_version":       env.PackVersion,
		"issued_at_ms":       env.IssuedAtMs,
		"expires_at_ms":      env.ExpiresAtMs,
		"models":             models,
		"payload_jcs_sha256": env.PayloadJCSDigest,
		"ed25519_key_id":     env.Ed25519KeyID,
		"ed25519_sig_b64":    env.Ed25519SigB64,
	})
	if err != nil {
		t.Fatalf("marshal pack: %v", err)
	}
	return raw
}

func TestTPIMP0063PackQuarantineAC01802(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-quar")
	_, depX := seed.addDeployment(t, h, "tp63-model-x")
	_, depY := seed.addDeployment(t, h, "tp63-model-y")
	_, depZ := seed.addDeployment(t, h, "tp63-model-z")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()

	mkEntry := func(slug string, pico string, eff int64) catalog.PackModelEntry {
		return catalog.PackModelEntry{CanonicalModelID: slug, ProviderFamily: "test", EffectiveFromMs: eff, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", pico)}}
	}
	// Pack 1 activates clean baselines at 10000.
	raw1 := buildPack63(t, h, "2026.01.1", []catalog.PackModelEntry{
		mkEntry("tp63-model-x", "10000", now-10000),
		mkEntry("tp63-model-y", "10000", now-10000),
		mkEntry("tp63-model-z", "10000", now-10000),
	}, now-20000, now+10_000_000)
	res1, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, strPtr63("prc_importer"))
	if err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	if len(res1.ActivatedSlugs) != 3 || len(res1.QuarantinedIDs) != 0 {
		t.Fatalf("pack1 result activated=%v quarantined=%v", res1.ActivatedSlugs, res1.QuarantinedIDs)
	}
	// Pack 2: X -50% (quarantine), Y zero-flip (quarantine), Z -10% (clean).
	raw2 := buildPack63(t, h, "2026.01.2", []catalog.PackModelEntry{
		mkEntry("tp63-model-x", "5000", now-5000),
		mkEntry("tp63-model-y", "0", now-5000),
		mkEntry("tp63-model-z", "9000", now-5000),
	}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, strPtr63("prc_importer"))
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if len(res2.QuarantinedIDs) != 2 {
		t.Fatalf("pack2 quarantined=%v, want 2", res2.QuarantinedIDs)
	}
	resolvedX, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depX, 0)
	if err != nil {
		t.Fatalf("resolve X: %v", err)
	}
	if resolvedX.Version.Tiers[0].RatePicos.String() != "10000" || !resolvedX.QuarantinePending {
		t.Fatalf("X must stay pinned at 10000 pending review, got %+v pending=%v", resolvedX.Version.Tiers, resolvedX.QuarantinePending)
	}
	resolvedZ, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depZ, 0)
	if err != nil {
		t.Fatalf("resolve Z: %v", err)
	}
	if resolvedZ.Version.Tiers[0].RatePicos.String() != "9000" || resolvedZ.QuarantinePending {
		t.Fatalf("Z must activate 9000 clean, got %+v pending=%v", resolvedZ.Version.Tiers, resolvedZ.QuarantinePending)
	}
	// Notifications: one deduplicated row per quarantine.
	var notifCount int
	if err := h.store.RawDB().QueryRowContext(ctx, `SELECT COUNT(1) FROM notifications_inbox WHERE org_id = ?`, seed.orgID).Scan(&notifCount); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if notifCount != 2 {
		t.Fatalf("notifications=%d, want 2", notifCount)
	}
	// Re-import resumes idempotently: same quarantine IDs, no dup rows.
	res2b, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, strPtr63("prc_importer"))
	if err != nil {
		t.Fatalf("re-import pack2: %v", err)
	}
	if len(res2b.QuarantinedIDs) != 2 {
		t.Fatalf("re-import quarantined=%v", res2b.QuarantinedIDs)
	}
	list, _, err := h.repo.ListPriceQuarantines(ctx, seed.orgID, catalog.ListPriceQuarantinesFilter{Limit: 50})
	if err != nil {
		t.Fatalf("list quarantines: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("quarantine rows=%d, want 2 (dedup)", len(list))
	}
	bySlug := map[string]*catalog.PriceQuarantine{}
	for _, q := range list {
		bySlug[q.CanonicalModelID] = q
	}
	qx, okX := bySlug["tp63-model-x"]
	qy, okY := bySlug["tp63-model-y"]
	if !okX || !okY {
		t.Fatalf("quarantines by slug=%v", bySlug)
	}
	if qx.MaxDeltaBps != 5000 || qx.PreviousRatePicoStr != "10000" || qx.CandidateRatePicoStr != "5000" {
		t.Fatalf("X quarantine display wrong: %+v", qx)
	}
	// Approve X promotes; second decide conflicts.
	approved, err := h.repo.DecidePriceQuarantine(ctx, seed.orgID, qx.ID, catalog.QuarantineDecisionApprove, strPtr63("prc_finops"))
	if err != nil {
		t.Fatalf("approve X: %v", err)
	}
	if approved.State != catalog.QuarantineApproved {
		t.Fatalf("approved state=%s", approved.State)
	}
	resolvedX2, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depX, 0)
	if err != nil {
		t.Fatalf("resolve X after approve: %v", err)
	}
	if resolvedX2.Version.Tiers[0].RatePicos.String() != "5000" || resolvedX2.QuarantinePending {
		t.Fatalf("X after approve = %+v pending=%v, want promoted 5000", resolvedX2.Version.Tiers, resolvedX2.QuarantinePending)
	}
	if _, err := h.repo.DecidePriceQuarantine(ctx, seed.orgID, qx.ID, catalog.QuarantineDecisionApprove, strPtr63("prc_finops")); !errors.Is(err, catalog.ErrQuarantineAlreadyResolved) {
		t.Fatalf("second decide err=%v, want already resolved", err)
	}
	// Reject Y pins the active rate; global zero stays excluded.
	if _, err := h.repo.DecidePriceQuarantine(ctx, seed.orgID, qy.ID, catalog.QuarantineDecisionReject, strPtr63("prc_finops")); err != nil {
		t.Fatalf("reject Y: %v", err)
	}
	resolvedY, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depY, 0)
	if err != nil {
		t.Fatalf("resolve Y: %v", err)
	}
	if resolvedY.Version.Tiers[0].RatePicos.String() != "10000" || resolvedY.QuarantinePending {
		t.Fatalf("Y after reject = %+v pending=%v, want pinned 10000", resolvedY.Version.Tiers, resolvedY.QuarantinePending)
	}
	_ = depZ
}

func TestTPIMP0063PackTamperAndScientificAC01803(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-tamper")
	seed.addDeployment(t, h, "tp63-tamper-model")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	raw := buildPack63(t, h, "2026.02.1", []catalog.PackModelEntry{{
		CanonicalModelID: "tp63-tamper-model", ProviderFamily: "test", EffectiveFromMs: now - 1000,
		RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "7777")},
	}}, now-2000, now+10_000_000)
	// Tamper: change a rate digit after signing.
	tampered := strings.Replace(string(raw), `"7777"`, `"7778"`, 1)
	if tampered == string(raw) {
		t.Fatal("tamper did not change raw pack")
	}
	versionsBefore, _, _ := h.repo.ListRateCardVersions(ctx, seed.orgID, catalog.ListRateCardsFilter{Limit: 50})
	if _, err := h.repo.ImportModelPack(ctx, []byte(tampered), catalog.PackSourceSignedCourierImport, nil); !errors.Is(err, catalog.ErrInvalidPackSignature) {
		t.Fatalf("tampered import err=%v, want invalid_tpmpack_signature", err)
	}
	packs, _, err := h.repo.ListModelPacks(ctx, 50, 0, "")
	if err != nil {
		t.Fatalf("list packs: %v", err)
	}
	if len(packs) != 0 {
		t.Fatalf("tampered import wrote %d pack rows, want 0", len(packs))
	}
	versionsAfter, _, _ := h.repo.ListRateCardVersions(ctx, seed.orgID, catalog.ListRateCardsFilter{Limit: 50})
	if len(versionsAfter) != len(versionsBefore) {
		t.Fatalf("tampered import changed versions %d -> %d", len(versionsBefore), len(versionsAfter))
	}
	// Scientific-notation literal inside the payload.
	sci := strings.Replace(string(raw), `"7777"`, `7.777e3`, 1)
	_, err = h.repo.ImportModelPack(ctx, []byte(sci), catalog.PackSourceSignedCourierImport, nil)
	if !errors.Is(err, catalog.ErrScientificNotationForbidden) {
		t.Fatalf("sci import err=%v, want scientific_notation_forbidden", err)
	}
	// Expired pack fails closed before signature trust matters.
	expired := buildPack63(t, h, "2026.02.2", []catalog.PackModelEntry{{
		CanonicalModelID: "tp63-tamper-model", ProviderFamily: "test", EffectiveFromMs: now - 1000,
		RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "7777")},
	}}, now-200000, now-100000)
	if _, err := h.repo.ImportModelPack(ctx, expired, catalog.PackSourceSignedCourierImport, nil); !errors.Is(err, catalog.ErrPackExpired) {
		t.Fatalf("expired import err=%v, want tpmpack_expired", err)
	}
}

func TestTPIMP0063DriftAdvisoryAndResetAC020(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-drift")
	_, depID := seed.addDeployment(t, h, "tp63-drift-model")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	sunset := now + 90*24*3600*1000

	raw1 := buildPack63(t, h, "2026.03.1", []catalog.PackModelEntry{{
		CanonicalModelID: "tp63-drift-model", ProviderFamily: "test", EffectiveFromMs: now - 10000,
		RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "300")},
	}}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	memo := "EDP-2026-246"
	sticky, err := h.repo.CreateRateCardVersion(ctx, seed.orgID, catalog.CreateRateCardVersionParams{
		DeploymentID: &depID, PrecedenceLayer: pricing.LayerStickyEnterpriseOverride,
		ContractRefMemo: &memo, Tiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "246")},
	})
	if err != nil {
		t.Fatalf("create sticky: %v", err)
	}
	// Pack 2 lowers list 300 -> 250 and adds sunset: sticky stays,
	// drift advisory surfaces, sunset applies to the global model.
	raw2 := buildPack63(t, h, "2026.03.2", []catalog.PackModelEntry{{
		CanonicalModelID: "tp63-drift-model", ProviderFamily: "test", EffectiveFromMs: now - 5000,
		DeprecatedSunsetMs: &sunset,
		RateTiers:          []pricing.RateTierV3{tier63("INPUT_TOKEN", "250")},
	}}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if res2.DriftDeployments != 1 {
		t.Fatalf("drift deployments=%d, want 1", res2.DriftDeployments)
	}
	resolved, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve under sticky: %v", err)
	}
	if resolved.Version.ID != sticky.ID || resolved.Version.Tiers[0].RatePicos.String() != "246" {
		t.Fatalf("sticky must stay pinned, got %+v", resolved.Version.Tiers)
	}
	advisory, err := h.repo.ComputeDriftAdvisory(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("drift advisory: %v", err)
	}
	if advisory == nil || advisory.CandidateLayer != pricing.LayerSignedModelPack {
		t.Fatalf("advisory=%+v, want pack candidate", advisory)
	}
	if advisory.MaxDeltaBps != 162 {
		t.Fatalf("advisory bps=%d, want 162 (246->250)", advisory.MaxDeltaBps)
	}
	// Reset mints fall-through: resolution reaches pack Layer 3.
	if err := h.repo.EndDateRateCardVersion(ctx, seed.orgID, sticky.ID, sticky.VersionNum, 0); err != nil {
		t.Fatalf("reset sticky: %v", err)
	}
	afterReset, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve after reset: %v", err)
	}
	if afterReset.Layer != pricing.LayerSignedModelPack || afterReset.Version.Tiers[0].RatePicos.String() != "250" {
		t.Fatalf("after reset = layer %d tiers=%v, want pack 250", afterReset.Layer, afterReset.Version.Tiers)
	}
	_ = fixedpoint.ZeroPico
	_ = errors.Is
	_ = context.Background
}

func tier63Denom(unit string, pico string, denom uint64) pricing.RateTierV3 {
	tier := tier63(unit, pico)
	tier.Denominator = denom
	return tier
}

func mkEntryDenom(slug string, pico string, denom uint64, eff int64) catalog.PackModelEntry {
	return catalog.PackModelEntry{CanonicalModelID: slug, ProviderFamily: "test", EffectiveFromMs: eff, RateTiers: []pricing.RateTierV3{tier63Denom("INPUT_TOKEN", pico, denom)}}
}

func addDeployment63OnLogical(t *testing.T, h *testHarness, seed *seed63, logicalID string, upstream string) string {
	t.Helper()
	depl, err := h.repo.CreateModelDeployment(h.ctx, catalog.CreateModelDeploymentParams{
		OrgID: seed.orgID, ConnectionID: seed.connID, LogicalModelID: logicalID,
		UpstreamModelName: upstream, State: catalog.DeployStateActiveHealthy,
	})
	if err != nil {
		t.Fatalf("CreateModelDeployment(%s): %v", upstream, err)
	}
	return depl.ID
}

// SA F1: denominator-only flips must quarantine in both directions;
// equivalent per-unit rates activate clean.
func TestTPIMP0063DenominatorFlipQuarantine(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-denom")
	_, dep1 := seed.addDeployment(t, h, "tp63-denom-down")
	_, dep2 := seed.addDeployment(t, h, "tp63-denom-up")
	_, dep3 := seed.addDeployment(t, h, "tp63-denom-equiv")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	raw1 := buildPack63(t, h, "2026.05.1", []catalog.PackModelEntry{
		mkEntryDenom("tp63-denom-down", "10000", 1, now-10000),
		mkEntryDenom("tp63-denom-up", "10000", 1_000_000, now-10000),
		mkEntryDenom("tp63-denom-equiv", "10000", 1_000_000, now-10000),
	}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	raw2 := buildPack63(t, h, "2026.05.2", []catalog.PackModelEntry{
		mkEntryDenom("tp63-denom-down", "10000", 1_000_000, now-5000),
		mkEntryDenom("tp63-denom-up", "10000", 1, now-5000),
		mkEntryDenom("tp63-denom-equiv", "10", 1000, now-5000),
	}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if len(res2.QuarantinedIDs) != 2 {
		t.Fatalf("pack2 quarantined=%v, want 2 (both flips)", res2.QuarantinedIDs)
	}
	r1, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep1, 0)
	if err != nil {
		t.Fatalf("resolve down: %v", err)
	}
	if r1.Version.Tiers[0].RatePicos.String() != "10000" || r1.Version.Tiers[0].Denominator != 1 || !r1.QuarantinePending {
		t.Fatalf("down-flip must stay pinned at denom 1, got %+v pending=%v", r1.Version.Tiers, r1.QuarantinePending)
	}
	r2, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep2, 0)
	if err != nil {
		t.Fatalf("resolve up: %v", err)
	}
	if r2.Version.Tiers[0].Denominator != 1_000_000 || !r2.QuarantinePending {
		t.Fatalf("up-flip must stay pinned at denom 1e6, got %+v", r2.Version.Tiers)
	}
	r3, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep3, 0)
	if err != nil {
		t.Fatalf("resolve equiv: %v", err)
	}
	if r3.Version.Tiers[0].RatePicos.String() != "10" || r3.Version.Tiers[0].Denominator != 1000 || r3.QuarantinePending {
		t.Fatalf("equivalent rate must activate clean, got %+v pending=%v", r3.Version.Tiers, r3.QuarantinePending)
	}
}

// SA F2: a candidate quarantined for existing deployments must not
// become resolvable for deployments created after import, even
// after rejection.
func TestTPIMP0063LateDeploymentAfterPoison(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-late")
	logicalID, dep1 := seed.addDeployment(t, h, "tp63-late-model")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	mkEntry := func(pico string, eff int64) catalog.PackModelEntry {
		return catalog.PackModelEntry{CanonicalModelID: "tp63-late-model", ProviderFamily: "test", EffectiveFromMs: eff, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", pico)}}
	}
	raw1 := buildPack63(t, h, "2026.06.1", []catalog.PackModelEntry{mkEntry("10000", now-10000)}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	raw2 := buildPack63(t, h, "2026.06.2", []catalog.PackModelEntry{mkEntry("5000", now-5000)}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if len(res2.QuarantinedIDs) != 1 {
		t.Fatalf("pack2 quarantined=%v, want 1", res2.QuarantinedIDs)
	}
	dep2 := addDeployment63OnLogical(t, h, seed, logicalID, "tp63-late-dep2")
	r2, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep2, 0)
	if err != nil {
		t.Fatalf("resolve late dep2: %v", err)
	}
	if r2.Version.Tiers[0].RatePicos.String() != "10000" || r2.QuarantinePending {
		t.Fatalf("late deployment must resolve predecessor 10000, got %s pending=%v", r2.Version.Tiers[0].RatePicos.String(), r2.QuarantinePending)
	}
	if _, err := h.repo.DecidePriceQuarantine(ctx, seed.orgID, res2.QuarantinedIDs[0], catalog.QuarantineDecisionReject, strPtr63("prc_finops")); err != nil {
		t.Fatalf("reject poison: %v", err)
	}
	dep3 := addDeployment63OnLogical(t, h, seed, logicalID, "tp63-late-dep3")
	r3, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep3, 0)
	if err != nil {
		t.Fatalf("resolve late dep3: %v", err)
	}
	if r3.Version.Tiers[0].RatePicos.String() != "10000" {
		t.Fatalf("post-reject late deployment must resolve 10000, got %s", r3.Version.Tiers[0].RatePicos.String())
	}
	_ = dep1
}

// SA F4: a brand-new positively-priced meter quarantines; a
// zero-rate new meter activates.
func TestTPIMP0063CandidateOnlyMeterPolicy(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-meter")
	_, dep1 := seed.addDeployment(t, h, "tp63-meter-pos")
	_, dep2 := seed.addDeployment(t, h, "tp63-meter-zero")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	raw1 := buildPack63(t, h, "2026.07.1", []catalog.PackModelEntry{
		{CanonicalModelID: "tp63-meter-pos", ProviderFamily: "test", EffectiveFromMs: now - 10000, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "10000")}},
		{CanonicalModelID: "tp63-meter-zero", ProviderFamily: "test", EffectiveFromMs: now - 10000, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "10000")}},
	}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	raw2 := buildPack63(t, h, "2026.07.2", []catalog.PackModelEntry{
		{CanonicalModelID: "tp63-meter-pos", ProviderFamily: "test", EffectiveFromMs: now - 5000, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "10000"), tier63("AUDIO_IN_MS", "5000")}},
		{CanonicalModelID: "tp63-meter-zero", ProviderFamily: "test", EffectiveFromMs: now - 5000, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "10000"), tier63("IMAGE_COUNT", "0")}},
	}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if len(res2.QuarantinedIDs) != 1 {
		t.Fatalf("pack2 quarantined=%v, want 1 (positive new meter only)", res2.QuarantinedIDs)
	}
	r1, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep1, 0)
	if err != nil {
		t.Fatalf("resolve meter-pos: %v", err)
	}
	if len(r1.Version.Tiers) != 1 || !r1.QuarantinePending {
		t.Fatalf("meter-pos must stay on single-tier active, got %d tiers pending=%v", len(r1.Version.Tiers), r1.QuarantinePending)
	}
	r2, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, dep2, 0)
	if err != nil {
		t.Fatalf("resolve meter-zero: %v", err)
	}
	if len(r2.Version.Tiers) != 2 || r2.QuarantinePending {
		t.Fatalf("zero new meter must activate clean, got %d tiers pending=%v", len(r2.Version.Tiers), r2.QuarantinePending)
	}
}

// SA F5: a sticky override created during a pending quarantine
// outranks the pin, and the drift advisory surfaces the candidate.
func TestTPIMP0063StickyOutranksPin(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-pin")
	_, depID := seed.addDeployment(t, h, "tp63-pin-model")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	mkEntry := func(pico string, eff int64) catalog.PackModelEntry {
		return catalog.PackModelEntry{CanonicalModelID: "tp63-pin-model", ProviderFamily: "test", EffectiveFromMs: eff, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", pico)}}
	}
	raw1 := buildPack63(t, h, "2026.08.1", []catalog.PackModelEntry{mkEntry("10000", now-10000)}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	raw2 := buildPack63(t, h, "2026.08.2", []catalog.PackModelEntry{mkEntry("5000", now-5000)}, now-4000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	memo := "EDP-2026-PIN"
	sticky, err := h.repo.CreateRateCardVersion(ctx, seed.orgID, catalog.CreateRateCardVersionParams{
		DeploymentID: &depID, PrecedenceLayer: pricing.LayerStickyEnterpriseOverride,
		ContractRefMemo: &memo, Tiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", "9000")},
	})
	if err != nil {
		t.Fatalf("create sticky during pending: %v", err)
	}
	resolved, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve with sticky over pin: %v", err)
	}
	if resolved.Version.ID != sticky.ID || resolved.Layer != 1 {
		t.Fatalf("sticky must outrank pin, got layer %d id %s", resolved.Layer, resolved.Version.ID)
	}
	advisory, err := h.repo.ComputeDriftAdvisory(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("drift advisory: %v", err)
	}
	if advisory == nil || advisory.CandidateLayer != pricing.LayerSignedModelPack || advisory.MaxDeltaBps != 5000 {
		t.Fatalf("advisory must surface pending candidate at 5000 bps, got %+v", advisory)
	}
	if advisory.CandidateVersionID == "" || advisory.CandidateVersionID == sticky.ID {
		t.Fatalf("advisory candidate id=%q, want staged version", advisory.CandidateVersionID)
	}
}

// CR R3: approving a zero-flip records COMMERCIAL_ZERO_RATE so
// settlement at zero succeeds.
func TestTPIMP0063ApproveZeroFlipSettles(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-zero")
	_, depID := seed.addDeployment(t, h, "tp63-zero-model")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	mkEntry := func(pico string, eff int64) catalog.PackModelEntry {
		return catalog.PackModelEntry{CanonicalModelID: "tp63-zero-model", ProviderFamily: "test", EffectiveFromMs: eff, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", pico)}}
	}
	raw1 := buildPack63(t, h, "2026.09.1", []catalog.PackModelEntry{mkEntry("10000", now-10000)}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	raw2 := buildPack63(t, h, "2026.09.2", []catalog.PackModelEntry{mkEntry("0", now-5000)}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if len(res2.QuarantinedIDs) != 1 {
		t.Fatalf("pack2 quarantined=%v, want 1 zero-flip", res2.QuarantinedIDs)
	}
	if _, err := h.repo.DecidePriceQuarantine(ctx, seed.orgID, res2.QuarantinedIDs[0], catalog.QuarantineDecisionApprove, strPtr63("prc_finops")); err != nil {
		t.Fatalf("approve zero-flip: %v", err)
	}
	resolved, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve after zero approve: %v", err)
	}
	if resolved.Version.ZeroCostPosture != string(pricing.PostureCommercialZero) {
		t.Fatalf("posture=%q, want COMMERCIAL_ZERO_RATE", resolved.Version.ZeroCostPosture)
	}
	cost, err := pricing.CostForVersion(resolved.Version.PricingTiers(), pricing.PostureCommercialZero, []pricing.TierUsage{
		{UnitKind: pricing.UnitInputToken, ServiceTier: pricing.TierStandard, Units: 1000},
	})
	if err != nil || !cost.IsZero() {
		t.Fatalf("settle at zero = %s err=%v, want 0/nil", cost.String(), err)
	}
}

// CR R1: re-importing an identical pack after FinOps rejection
// must not resurrect a pending quarantine for the same candidate.
func TestTPIMP0063ReimportAfterRejectNoResurrect(t *testing.T) {
	h := newTestHarness(t)
	if err := h.repo.SetPackPublicKeys(map[string]ed25519.PublicKey{"test-pack-key-1": h.pubKey}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	seed := setupSeed63(t, h, "tp63-reimport")
	_, depID := seed.addDeployment(t, h, "tp63-reimport-model")
	ctx := h.ctx
	now := h.clk.Now().UnixMilli()
	mkEntry := func(pico string, eff int64) catalog.PackModelEntry {
		return catalog.PackModelEntry{CanonicalModelID: "tp63-reimport-model", ProviderFamily: "test", EffectiveFromMs: eff, RateTiers: []pricing.RateTierV3{tier63("INPUT_TOKEN", pico)}}
	}
	raw1 := buildPack63(t, h, "2026.11.1", []catalog.PackModelEntry{mkEntry("10000", now-10000)}, now-20000, now+10_000_000)
	if _, err := h.repo.ImportModelPack(ctx, raw1, catalog.PackSourceSignedCourierImport, nil); err != nil {
		t.Fatalf("import pack1: %v", err)
	}
	raw2 := buildPack63(t, h, "2026.11.2", []catalog.PackModelEntry{mkEntry("5000", now-5000)}, now-4000, now+10_000_000)
	res2, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("import pack2: %v", err)
	}
	if len(res2.QuarantinedIDs) != 1 {
		t.Fatalf("pack2 quarantined=%v, want 1", res2.QuarantinedIDs)
	}
	if _, err := h.repo.DecidePriceQuarantine(ctx, seed.orgID, res2.QuarantinedIDs[0], catalog.QuarantineDecisionReject, strPtr63("prc_finops")); err != nil {
		t.Fatalf("reject poison: %v", err)
	}
	// Re-import the identical pack bytes: no resurrection.
	res3, err := h.repo.ImportModelPack(ctx, raw2, catalog.PackSourceSignedCourierImport, nil)
	if err != nil {
		t.Fatalf("re-import pack2: %v", err)
	}
	if len(res3.QuarantinedIDs) != 0 {
		t.Fatalf("re-import quarantined=%v, want 0 (rejected candidate stays dead)", res3.QuarantinedIDs)
	}
	all, _, err := h.repo.ListPriceQuarantines(ctx, seed.orgID, catalog.ListPriceQuarantinesFilter{Limit: 100})
	if err != nil {
		t.Fatalf("list quarantines: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("quarantine rows=%d, want exactly 1 (the rejected row)", len(all))
	}
	resolved, err := h.repo.ResolveEffectiveRateCard(ctx, seed.orgID, depID, 0)
	if err != nil {
		t.Fatalf("resolve after re-import: %v", err)
	}
	if resolved.Version.Tiers[0].RatePicos.String() != "10000" || resolved.QuarantinePending {
		t.Fatalf("resolution must stay pinned at 10000 not pending, got %s pending=%v", resolved.Version.Tiers[0].RatePicos.String(), resolved.QuarantinePending)
	}
}
