// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0063 (FEAT-017/018/020) admin HTTP surface: rate-card CRUD
// with If-Match supersession, signed pack import, quarantine
// decide, and the deployment rate_card_v3 embed.

type tp63Seed63 struct {
	adpID  string
	connID string
}

func tp63SeedDeployment(t *testing.T, h *part2Harness, boot bootstrapCompleteResponse, cookie *http.Cookie, seed *tp63Seed63, slug string) (depID string, logicalID string) {
	t.Helper()
	if seed.connID == "" {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"` + slug + `"}]}`))
		}))
		t.Cleanup(upstream.Close)
		upURL, _ := url.Parse(upstream.URL)
		seed.adpID = seedLocalOpenAIAdapter(t, h, upURL.Hostname())
		recSec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", cookie, boot.CSRFToken, "", map[string]any{
			"name": "tp63-key", "secret_kind": "API_KEY", "secret_value": "sk-tp63-test",
		})
		if recSec.Code != http.StatusCreated {
			t.Fatalf("seed secret status=%d body=%s", recSec.Code, recSec.Body.String())
		}
		var secMeta secretMetadataDTO
		mustDecodeJSON(t, recSec.Body.Bytes(), &secMeta)
		recConn := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", cookie, boot.CSRFToken, "", map[string]any{
			"name": "tp63-conn", "adapter_id": seed.adpID, "billing_mode": "SELF_HOSTED_INFRA",
			"endpoint_url": upstream.URL, "data_region": "US",
			"allow_private_ip": true, "allowed_cidrs": []string{"127.0.0.1/32"},
			"secret_bindings": map[string]string{"api_key": secMeta.CredentialID},
		})
		if recConn.Code != http.StatusCreated {
			t.Fatalf("seed connection status=%d body=%s", recConn.Code, recConn.Body.String())
		}
		var conn providerConnectionDTO
		mustDecodeJSON(t, recConn.Body.Bytes(), &conn)
		recTest := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", cookie, boot.CSRFToken, "", nil)
		if recTest.Code != http.StatusOK {
			t.Fatalf("seed connection test status=%d body=%s", recTest.Code, recTest.Body.String())
		}
		seed.connID = conn.ID
	}
	recMod := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/models", cookie, boot.CSRFToken, "", map[string]any{
		"slug": slug, "display_name": slug, "context_window": 128000,
		"max_output_tokens": 16384, "assurance_tier": "VERIFIED",
		"capabilities": map[string]any{"streaming": true},
	})
	if recMod.Code != http.StatusCreated {
		t.Fatalf("seed model status=%d body=%s", recMod.Code, recMod.Body.String())
	}
	var mod logicalModelDTO
	mustDecodeJSON(t, recMod.Body.Bytes(), &mod)
	recDep := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments", cookie, boot.CSRFToken, "", map[string]any{
		"env_id": boot.EnvID, "logical_model_id": mod.ID, "connection_id": seed.connID,
		"upstream_model_name": slug, "data_region": "US",
		"rate_card": map[string]any{"input_token_nano_usd": 150, "output_token_nano_usd": 600},
	})
	if recDep.Code != http.StatusCreated {
		t.Fatalf("seed deployment status=%d body=%s", recDep.Code, recDep.Body.String())
	}
	var dep modelDeploymentDTO
	mustDecodeJSON(t, recDep.Body.Bytes(), &dep)
	return dep.ID, mod.ID
}

func tp63TierBody(rate string) map[string]any {
	return map[string]any{
		"dimension": "INPUT_TOKEN", "modality_tier": "STANDARD",
		"rate_pico_str": rate, "unit_denominator": 1000000,
	}
}

func TestTPIMP0063RateCardHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP63 HTTP Org", "tp63-http-proj")
	seed := &tp63Seed63{}
	depID, _ := tp63SeedDeployment(t, h, boot, ownerCookie, seed, "tp63-http-model")

	// Sticky without memo fails closed (BR-020-01).
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/rate-cards", ownerCookie, boot.CSRFToken, "", map[string]any{
		"deployment_id": depID, "precedence_layer": "STICKY_ENTERPRISE_OVERRIDE",
		"tiers": []any{tp63TierBody("2460000")},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_rate_card") {
		t.Fatalf("sticky no-memo status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Scientific notation in a pico string is rejected.
	recSci := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/rate-cards", ownerCookie, boot.CSRFToken, "", map[string]any{
		"deployment_id": depID, "precedence_layer": "CUSTOM_ADMIN_BASELINE",
		"tiers": []any{tp63TierBody("1e-6")},
	})
	if recSci.Code != http.StatusBadRequest {
		t.Fatalf("sci rate status=%d body=%s", recSci.Code, recSci.Body.String())
	}
	// Create sticky override.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/rate-cards", ownerCookie, boot.CSRFToken, "", map[string]any{
		"deployment_id": depID, "precedence_layer": "STICKY_ENTERPRISE_OVERRIDE",
		"contract_ref_memo": "EDP-2026-HTTP",
		"tiers": []any{
			tp63TierBody("2460000"),
			map[string]any{"dimension": "OUTPUT_TOKEN", "modality_tier": "STANDARD", "rate_pico_str": "12300000", "unit_denominator": 1000000},
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sticky status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created rateCardVersionDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &created)
	if created.PrecedenceLayer != "STICKY_ENTERPRISE_OVERRIDE" || created.Version != 1 || created.CanonicalModelID != "tp63-http-model" {
		t.Fatalf("created = %+v", created)
	}
	if !strings.HasPrefix(created.ID, "rcv_") {
		t.Fatalf("created id=%q, want rcv_ prefix", created.ID)
	}
	// FINOPS_VIEWER (read-only) cannot write.
	h.registerBearerToken("tok_tp63_finops", &rbac.Actor{
		PrincipalID: "prc_tp63_finops", SessionOrgID: &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeOrg, ScopeID: boot.OrgID, RoleName: rbac.RoleFinOpsViewer}},
	})
	recViewer := h.doBearer(t, http.MethodPost, "/admin/v1/rate-cards", "tok_tp63_finops", "", map[string]any{
		"deployment_id": depID, "precedence_layer": "CUSTOM_ADMIN_BASELINE",
		"tiers": []any{tp63TierBody("1000000")},
	})
	if recViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer create status=%d body=%s, want 403", recViewer.Code, recViewer.Body.String())
	}
	// Deployment list embeds the v3 resolution.
	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/deployments", ownerCookie, "", "", nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("list deployments status=%d body=%s", recList.Code, recList.Body.String())
	}
	var depList struct {
		Data []modelDeploymentDTO `json:"data"`
	}
	mustDecodeJSON(t, recList.Body.Bytes(), &depList)
	foundEmbed := false
	for _, d := range depList.Data {
		if d.ID == depID && d.RateCardV3 != nil && d.RateCardV3.PrecedenceLayer != nil && *d.RateCardV3.PrecedenceLayer == "STICKY_ENTERPRISE_OVERRIDE" {
			foundEmbed = true
		}
	}
	if !foundEmbed {
		t.Fatalf("deployment list missing sticky rate_card_v3 embed: %s", recList.Body.String())
	}
	// PATCH supersedes with If-Match CAS; stale ETag conflicts.
	recPatch := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/rate-cards/"+created.ID, ownerCookie, boot.CSRFToken, FormatETag(1), map[string]any{
		"tiers": []any{tp63TierBody("2400000")},
	})
	if recPatch.Code != http.StatusOK {
		t.Fatalf("patch sticky status=%d body=%s", recPatch.Code, recPatch.Body.String())
	}
	var patched rateCardVersionDTO
	mustDecodeJSON(t, recPatch.Body.Bytes(), &patched)
	if patched.Version != 2 {
		t.Fatalf("patched version=%d, want 2", patched.Version)
	}
	recStale := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/rate-cards/"+created.ID, ownerCookie, boot.CSRFToken, FormatETag(1), map[string]any{
		"tiers": []any{tp63TierBody("2300000")},
	})
	if recStale.Code != http.StatusConflict || !strings.Contains(recStale.Body.String(), "optimistic_lock_conflict") {
		t.Fatalf("stale patch status=%d body=%s, want 409", recStale.Code, recStale.Body.String())
	}
	// GET one + list filter.
	recGet := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/rate-cards/"+patched.ID, ownerCookie, "", "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("get rate card status=%d body=%s", recGet.Code, recGet.Body.String())
	}
	recFilter := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/rate-cards?deployment_id="+depID, ownerCookie, "", "", nil)
	if recFilter.Code != http.StatusOK {
		t.Fatalf("list rate cards status=%d body=%s", recFilter.Code, recFilter.Body.String())
	}
	// DELETE (reset-override) ends effectiveness.
	recDel := h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/rate-cards/"+patched.ID, ownerCookie, boot.CSRFToken, FormatETag(2), nil)
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete rate card status=%d body=%s", recDel.Code, recDel.Body.String())
	}
	// Unknown ID is a non-disclosing 404.
	rec404 := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/rate-cards/rcv_00000000000000000000000000", ownerCookie, "", "", nil)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unknown rate card status=%d body=%s, want 404", rec404.Code, rec404.Body.String())
	}
}

func tp63BuildPack(t *testing.T, priv ed25519.PrivateKey, keyID string, packVersion string, slug string, pico string, effMs int64, issuedMs int64, expiresMs int64) []byte {
	t.Helper()
	rate, err := pricing.ParsePicoStr(pico)
	if err != nil {
		t.Fatal(err)
	}
	env := &catalog.PackEnvelope{
		PackID: "tp63-http", PackVersion: packVersion,
		IssuedAtMs: issuedMs, ExpiresAtMs: expiresMs, Ed25519KeyID: keyID,
		Models: []catalog.PackModelEntry{{
			CanonicalModelID: slug, ProviderFamily: "test", EffectiveFromMs: effMs,
			RateTiers: []pricing.RateTierV3{{UnitKind: pricing.UnitInputToken, ServiceTier: pricing.TierStandard, RatePicos: rate, Denominator: 1}},
		}},
	}
	payload, err := catalog.PackPayloadJCS(env)
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	digest, sigB64 := catalog.SignPackPayloadForTest(payload, priv)
	raw, err := json.Marshal(map[string]any{
		"envelope_kind": catalog.PackEnvelopeKind, "pack_id": env.PackID,
		"pack_version": env.PackVersion, "issued_at_ms": env.IssuedAtMs, "expires_at_ms": env.ExpiresAtMs,
		"models": []any{map[string]any{
			"canonical_model_id": slug, "provider_family": "test",
			"effective_from_ms": effMs,
			"rate_tiers": []any{map[string]any{
				"unit_kind": "INPUT_TOKEN", "service_tier": "STANDARD",
				"rate_pico_usd": pico, "unit_denominator": 1, "min_context_tokens": 0,
			}},
		}},
		"payload_jcs_sha256": digest, "ed25519_key_id": keyID, "ed25519_sig_b64": sigB64,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTPIMP0063PackAndQuarantineHTTP(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP63 Pack Org", "tp63-pack-proj")
	seed := &tp63Seed63{}
	tp63SeedDeployment(t, h, boot, ownerCookie, seed, "tp63-pack-model")
	if err := h.catalog.SetPackPublicKeys(map[string]ed25519.PublicKey{h.rootKeyID: h.rootPub}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	now := h.fk.Now().UnixMilli()
	slug := "tp63-pack-model"

	raw1 := tp63BuildPack(t, h.rootPriv, h.rootKeyID, "2026.04.1", slug, "10000", now-10000, now-20000, now+10_000_000)
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/model-packs", ownerCookie, boot.CSRFToken, "", raw1)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import pack1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res1 modelPackImportResultDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &res1)
	if res1.Pack.PackVersion != "2026.04.1" || len(res1.ActivatedModels) != 1 {
		t.Fatalf("pack1 result=%+v", res1)
	}
	// Pack 2: -50% swing quarantines.
	raw2 := tp63BuildPack(t, h.rootPriv, h.rootKeyID, "2026.04.2", slug, "5000", now-5000, now-4000, now+10_000_000)
	rec2 := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/model-packs", ownerCookie, boot.CSRFToken, "", raw2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("import pack2 status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var res2 modelPackImportResultDTO
	mustDecodeJSON(t, rec2.Body.Bytes(), &res2)
	if len(res2.QuarantinedIDs) != 1 {
		t.Fatalf("pack2 result=%+v, want 1 quarantine", res2)
	}
	qid := res2.QuarantinedIDs[0]
	// Tampered pack fails closed with zero new pack rows.
	tampered := strings.Replace(string(raw2), `"5000"`, `"5001"`, 1)
	raw3 := tp63BuildPack(t, h.rootPriv, h.rootKeyID, "2026.04.3", slug, "5000", now-4000, now-3000, now+10_000_000)
	tampered3 := strings.Replace(string(raw3), `"5000"`, `"9999"`, 1)
	_ = tampered
	recBad := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/model-packs", ownerCookie, boot.CSRFToken, "", []byte(tampered3))
	if recBad.Code != http.StatusBadRequest || !strings.Contains(recBad.Body.String(), "invalid_tpmpack_signature") {
		t.Fatalf("tampered import status=%d body=%s, want 400 invalid_tpmpack_signature", recBad.Code, recBad.Body.String())
	}
	// List packs + get by version.
	recPacks := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/model-packs", ownerCookie, "", "", nil)
	if recPacks.Code != http.StatusOK {
		t.Fatalf("list packs status=%d body=%s", recPacks.Code, recPacks.Body.String())
	}
	var packList struct {
		Data []modelPackDTO `json:"data"`
	}
	mustDecodeJSON(t, recPacks.Body.Bytes(), &packList)
	if len(packList.Data) != 2 {
		t.Fatalf("packs=%d, want 2 (tamper wrote none)", len(packList.Data))
	}
	recPackGet := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/model-packs/2026.04.1", ownerCookie, "", "", nil)
	if recPackGet.Code != http.StatusOK {
		t.Fatalf("get pack status=%d body=%s", recPackGet.Code, recPackGet.Body.String())
	}
	// List quarantines and decide.
	recQ := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/price-quarantines?state=PENDING_FINOPS_REVIEW", ownerCookie, "", "", nil)
	if recQ.Code != http.StatusOK {
		t.Fatalf("list quarantines status=%d body=%s", recQ.Code, recQ.Body.String())
	}
	var qList struct {
		Data []priceQuarantineDTO `json:"data"`
	}
	mustDecodeJSON(t, recQ.Body.Bytes(), &qList)
	if len(qList.Data) != 1 || qList.Data[0].SwingBps != 5000 || qList.Data[0].PreviousRatePicoStr != "10000" {
		t.Fatalf("quarantines=%+v", qList.Data)
	}
	decideETag := FormatETag(qList.Data[0].Version)
	recNoMatch := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/price-quarantines/"+qid+"/decide", ownerCookie, boot.CSRFToken, "", map[string]any{"decision": "approve"})
	if recNoMatch.Code != http.StatusPreconditionRequired {
		t.Fatalf("decide without If-Match status=%d body=%s, want 428", recNoMatch.Code, recNoMatch.Body.String())
	}
	recBadDecision := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/price-quarantines/"+qid+"/decide", ownerCookie, boot.CSRFToken, decideETag, map[string]any{"decision": "maybe"})
	if recBadDecision.Code != http.StatusBadRequest {
		t.Fatalf("bad decision status=%d body=%s", recBadDecision.Code, recBadDecision.Body.String())
	}
	recDecide := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/price-quarantines/"+qid+"/decide", ownerCookie, boot.CSRFToken, decideETag, map[string]any{"decision": "approve"})
	if recDecide.Code != http.StatusOK {
		t.Fatalf("decide status=%d body=%s", recDecide.Code, recDecide.Body.String())
	}
	var decided priceQuarantineDTO
	mustDecodeJSON(t, recDecide.Body.Bytes(), &decided)
	if decided.State != "APPROVED_PROMOTED" {
		t.Fatalf("decided=%+v", decided)
	}
	recAgain := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/price-quarantines/"+qid+"/decide", ownerCookie, boot.CSRFToken, decideETag, map[string]any{"decision": "reject"})
	if recAgain.Code != http.StatusConflict || !strings.Contains(recAgain.Body.String(), "quarantine_already_resolved") {
		t.Fatalf("second decide status=%d body=%s, want 409", recAgain.Code, recAgain.Body.String())
	}
}

// SA F3 / CR R1: pack import is cluster-global and requires the
// operator gate in multi-tenant mode. CR R2: rate-card and
// quarantine reads are project-scoped for project-bound actors.
func TestTPIMP0063OperatorGateAndProjectScope(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP63 Gate Org", "tp63-gate-proj")
	seed := &tp63Seed63{}
	depA, logicalID := tp63SeedDeployment(t, h, boot, ownerCookie, seed, "tp63-gate-model")

	// Project B + env B + deployment B on the same logical model.
	recProjB := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/projects", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "tp63-gate-proj-b", "name": "TP63 Gate Proj B",
	})
	if recProjB.Code != http.StatusCreated {
		t.Fatalf("create project B status=%d body=%s", recProjB.Code, recProjB.Body.String())
	}
	var projB struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, recProjB.Body.Bytes(), &projB)
	recEnvB := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/projects/"+projB.ID+"/environments", ownerCookie, boot.CSRFToken, "", map[string]any{
		"slug": "staging", "name": "Staging",
	})
	if recEnvB.Code != http.StatusCreated {
		t.Fatalf("create env B status=%d body=%s", recEnvB.Code, recEnvB.Body.String())
	}
	var envB struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, recEnvB.Body.Bytes(), &envB)
	recDepB := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/deployments", ownerCookie, boot.CSRFToken, "", map[string]any{
		"env_id": envB.ID, "logical_model_id": logicalID, "connection_id": seed.connID,
		"upstream_model_name": "tp63-gate-model-b", "data_region": "US",
		"rate_card": map[string]any{"input_token_nano_usd": 150, "output_token_nano_usd": 600},
	})
	if recDepB.Code != http.StatusCreated {
		t.Fatalf("create deployment B status=%d body=%s", recDepB.Code, recDepB.Body.String())
	}
	var depBRow modelDeploymentDTO
	mustDecodeJSON(t, recDepB.Body.Bytes(), &depBRow)
	depB := depBRow.ID

	mkSticky := func(depID string, memo string) rateCardVersionDTO {
		rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/rate-cards", ownerCookie, boot.CSRFToken, "", map[string]any{
			"deployment_id": depID, "precedence_layer": "STICKY_ENTERPRISE_OVERRIDE",
			"contract_ref_memo": memo, "tiers": []any{tp63TierBody("2460000")},
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create sticky %s status=%d body=%s", memo, rec.Code, rec.Body.String())
		}
		var dto rateCardVersionDTO
		mustDecodeJSON(t, rec.Body.Bytes(), &dto)
		return dto
	}
	if err := h.catalog.SetPackPublicKeys(map[string]ed25519.PublicKey{h.rootKeyID: h.rootPub}); err != nil {
		t.Fatalf("set pack keys: %v", err)
	}
	now := h.fk.Now().UnixMilli()
	slug := "tp63-gate-model"
	raw1 := tp63BuildPack(t, h.rootPriv, h.rootKeyID, "2026.04.1", slug, "10000", now-10000, now-20000, now+10_000_000)
	if rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/model-packs", ownerCookie, boot.CSRFToken, "", raw1); rec.Code != http.StatusCreated {
		t.Fatalf("import pack1 (single-org owner) status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw2 := tp63BuildPack(t, h.rootPriv, h.rootKeyID, "2026.04.2", slug, "5000", now-5000, now-4000, now+10_000_000)
	rec2 := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/model-packs", ownerCookie, boot.CSRFToken, "", raw2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("import pack2 status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var res2 modelPackImportResultDTO
	mustDecodeJSON(t, rec2.Body.Bytes(), &res2)
	if len(res2.QuarantinedIDs) != 2 {
		t.Fatalf("pack2 quarantined=%d, want 2 (both deployments)", len(res2.QuarantinedIDs))
	}

	// Stickies created after the poisoned import (a sticky winner
	// suppresses per-deployment quarantine creation by design).
	cardA := mkSticky(depA, "EDP-2026-A")
	cardB := mkSticky(depB, "EDP-2026-B-SECRET")

	// Project-A team admin: reads are restricted to project A.
	teamATok := "tok_tp63_team_a"
	h.registerBearerToken(teamATok, &rbac.Actor{
		PrincipalID:     "pri_tp63_team_a",
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeProject, ScopeID: boot.ProjectID, RoleName: rbac.RoleTeamAdmin}},
	})
	recListB := h.doBearer(t, http.MethodGet, "/admin/v1/rate-cards?deployment_id="+depB, teamATok, "", nil)
	if recListB.Code != http.StatusOK {
		t.Fatalf("teamA list depB cards status=%d body=%s", recListB.Code, recListB.Body.String())
	}
	var listB struct {
		Data []rateCardVersionDTO `json:"data"`
	}
	mustDecodeJSON(t, recListB.Body.Bytes(), &listB)
	for _, row := range listB.Data {
		if row.ID == cardB.ID {
			t.Fatalf("cross-project rate card %s leaked to project-A admin", cardB.ID)
		}
	}
	recGetB := h.doBearer(t, http.MethodGet, "/admin/v1/rate-cards/"+cardB.ID, teamATok, "", nil)
	if recGetB.Code != http.StatusForbidden {
		t.Fatalf("teamA get cardB status=%d body=%s, want 403", recGetB.Code, recGetB.Body.String())
	}
	recGetA := h.doBearer(t, http.MethodGet, "/admin/v1/rate-cards/"+cardA.ID, teamATok, "", nil)
	if recGetA.Code != http.StatusOK {
		t.Fatalf("teamA get cardA status=%d body=%s, want 200", recGetA.Code, recGetA.Body.String())
	}
	recQ := h.doBearer(t, http.MethodGet, "/admin/v1/price-quarantines?state=PENDING_FINOPS_REVIEW", teamATok, "", nil)
	if recQ.Code != http.StatusOK {
		t.Fatalf("teamA list quarantines status=%d body=%s", recQ.Code, recQ.Body.String())
	}
	var qList struct {
		Data []priceQuarantineDTO `json:"data"`
	}
	mustDecodeJSON(t, recQ.Body.Bytes(), &qList)
	if len(qList.Data) != 1 || qList.Data[0].DeploymentID == nil || *qList.Data[0].DeploymentID != depA {
		t.Fatalf("teamA quarantines=%+v, want only depA row", qList.Data)
	}

	// Multi-tenant: tenant owner import forbidden, operator succeeds.
	if _, err := h.st.Tenancy().CreateOrganization(context.Background(), port.CreateOrgParams{Slug: "tp63-gate-org2", DisplayName: "TP63 Gate Org 2"}); err != nil {
		t.Fatalf("create org2: %v", err)
	}
	raw3 := tp63BuildPack(t, h.rootPriv, h.rootKeyID, "2026.04.3", slug, "5000", now-4000, now-3000, now+10_000_000)
	// Tenant ORG_OWNER without INSTANCE OPERATOR (the bootstrap
	// cookie actor also holds OPERATOR, so use a bearer mirror).
	tenantTok := "tok_tp63_tenant_owner"
	h.registerBearerToken(tenantTok, &rbac.Actor{
		PrincipalID:     "pri_tp63_tenant_owner",
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeOrg, ScopeID: boot.OrgID, RoleName: rbac.RoleOrgOwner}},
	})
	recTenant := h.doBearer(t, http.MethodPost, "/admin/v1/model-packs", tenantTok, "", raw3)
	if recTenant.Code != http.StatusForbidden {
		t.Fatalf("tenant import in multi-tenant status=%d body=%s, want 403", recTenant.Code, recTenant.Body.String())
	}

	opID := idgen.MustNew(idgen.PrefixPrincipal)
	if _, err := h.st.RawDB().ExecContext(context.Background(), `
		INSERT INTO principals (id, org_id, kind, email_or_sub, status, created_at_ms, updated_at_ms)
		VALUES (?, NULL, 'ADMIN_SERVICE_TOKEN', 'tp63-operator@example.test', 'ACTIVE', 1000, 1000)`, opID); err != nil {
		t.Fatalf("insert operator principal: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(context.Background(), `
		INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_tp63_op', NULL, ?, 'INSTANCE', 'instance', 'OPERATOR', 1, 1000)`, opID); err != nil {
		t.Fatalf("insert operator binding: %v", err)
	}
	opTok := "tok_tp63_operator"
	h.registerBearerToken(opTok, &rbac.Actor{
		PrincipalID:     opID,
		SessionOrgID:    &boot.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	})
	recOp := h.doBearer(t, http.MethodPost, "/admin/v1/model-packs", opTok, "", raw3)
	if recOp.Code != http.StatusCreated {
		t.Fatalf("operator import status=%d body=%s, want 201", recOp.Code, recOp.Body.String())
	}
}
