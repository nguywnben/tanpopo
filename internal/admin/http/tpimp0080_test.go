// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/ops/compliance"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0080 sibling tests (PAND-118 ruling
// 01a2b43a-83b2-7268-97cf-ef117544a6b5 item 2b proof obligations):
// audit export/seals + SYSTEM gate, signed compliance bundles,
// EU AI Act profile ceilings, legal-hold offboarding gate, and
// signed erasure certificates.

type tp0080Env struct {
	h           *adminTestHarness
	orgID       string
	orgSlug     string
	projID      string
	ownerTok    string
	reviewerTok string
	teamTok     string
	operatorTok string
}

func (e *tp0080Env) orgPath(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "org_id=" + e.orgID
}

func etagV(v int64) string { return fmt.Sprintf("%q", fmt.Sprintf("v%d", v)) }

func newTP0080Env(t *testing.T) *tp0080Env {
	t.Helper()
	ctx := context.Background()
	h := newAdminTestHarness(t)
	// Witness signer (bundle + certificate signing), 0078 pattern.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := tombstone.Signer{KeyID: "witness_v1", PrivateKey: priv}
	h.srv.witnessSigner = &signer
	h.srv.witnessVerifier = &tombstone.Verifier{
		Journal: tombstone.NewMemoryJournal(), Anchor: tombstone.NewMemoryAnchor(),
		InstanceID: "tp0080-test", GenesisKeys: map[string]ed25519.PublicKey{"witness_v1": pub},
		NowMs: h.srv.nowMs,
	}
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "audit80-org", DisplayName: "Audit80"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := h.st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "audit80-proj", DisplayName: "Audit80 Proj"})
	if err != nil {
		t.Fatal(err)
	}
	e := &tp0080Env{h: h, orgID: org.ID, orgSlug: org.Slug, projID: proj.ID}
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
	e.ownerTok, e.reviewerTok, e.teamTok = "tok80_owner", "tok80_reviewer", "tok80_team"
	mk("prc_80_owner", "owner80@example.test", rbac.RoleOrgOwner, e.ownerTok)
	mk("prc_80_reviewer", "reviewer80@example.test", rbac.RoleSecurityReviewer, e.reviewerTok)
	mk("prc_80_team", "team80@example.test", rbac.RoleTeamAdmin, e.teamTok)
	registerDiagnosticsOperator(t, h)
	e.operatorTok = "tok_diag_operator"
	// Seed org-chain audit events through the real logger.
	for i := 0; i < 3; i++ {
		if err := h.auditLog.Append(ctx, port.AuditEvent{
			ID: fmt.Sprintf("aud_80_%d", i), CreatedAtMs: 1700000000000 + int64(i),
			OrgID: &org.ID, ActorKind: "PRINCIPAL", ActorID: "prc_80_owner",
			EntryPoint: port.AuditEntryPointAdminAPI, EventType: "test.seeded",
			TargetType: "widget", TargetID: "w1", MetadataJSON: `{"i":1}`,
		}); err != nil {
			t.Fatalf("seed audit event: %v", err)
		}
	}
	return e
}

func TestTP0080AuditExportSealsAndSystemGate(t *testing.T) {
	e := newTP0080Env(t)
	h := e.h
	ctx := context.Background()

	// AC-070-02: tenant owner gets 403 on SYSTEM chain export.
	rec := h.doBearer(t, http.MethodGet, e.orgPath("/admin/v1/audit-events/export?chain_partition=SYSTEM"), e.ownerTok, "", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("SYSTEM export as owner: got %d body=%s", rec.Code, rec.Body.String())
	}

	// AC-070-01/03: ORG export downloads; offline verify passes and
	// the terminal anchor headers pin the tail.
	rec = h.doBearer(t, http.MethodGet, e.orgPath("/admin/v1/audit-events/export"), e.ownerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ORG export: got %d body=%s", rec.Code, rec.Body.String())
	}
	termSeq, err := strconv.ParseInt(rec.Header().Get("X-Tanpopo-Audit-Terminal-Seq"), 10, 64)
	if err != nil || termSeq <= 0 {
		t.Fatalf("terminal seq header=%q err=%v", rec.Header().Get("X-Tanpopo-Audit-Terminal-Seq"), err)
	}
	anchor := &audit.ChainAnchor{
		ChainKey: e.orgID, TerminalSeqNo: termSeq,
		TerminalHash: rec.Header().Get("X-Tanpopo-Audit-Terminal-Hash"),
	}
	report, err := audit.VerifyExportedChain(strings.NewReader(rec.Body.String()), anchor)
	if err != nil || !report.Valid {
		t.Fatalf("offline verify of export: report=%+v err=%v", report, err)
	}
	// Truncated download fails closed against the anchor.
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if _, err := audit.VerifyExportedChain(strings.NewReader(lines[0]+"\n"), anchor); err == nil {
		t.Fatal("truncated export must fail anchor verification")
	}
	// Export is audit-recorded.
	var exportAudits int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE chain_key = ? AND event_type = 'audit.exported'`, e.orgID).Scan(&exportAudits); err != nil || exportAudits != 1 {
		t.Fatalf("audit.exported rows=%d err=%v", exportAudits, err)
	}

	// Seals explorer: insert one seal row, read back with anchor.
	nowMs := h.fk.Now().UnixMilli()
	sealSQL := fmt.Sprintf(`
		INSERT INTO audit_partition_seals (partition_name, chain_key, org_id, window_from_ms, window_to_ms, first_seq_no, terminal_seq_no, prev_partition_terminal_hash, terminal_entry_hash, event_count, ed25519_key_id, ed25519_seal_sig_b64, sealed_at_ms)
		VALUES ('audit_events_2026_01', ?, ?, 1767225600000, 1769904000000, 1, 3, '%s', '%s', 3, 'kek_v1', '%s', ?)`,
		strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("A", 86)+"==")
	if _, err := h.st.RawDB().ExecContext(ctx, sealSQL, e.orgID, e.orgID, nowMs); err != nil {
		t.Fatalf("insert seal: %v", err)
	}
	rec = h.doBearer(t, http.MethodGet, e.orgPath("/admin/v1/audit-events/seals"), e.reviewerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("seals list: got %d body=%s", rec.Code, rec.Body.String())
	}
	var sealsResp struct {
		Data []struct {
			PartitionName string `json:"partition_name"`
			ChainKey      string `json:"chain_key"`
		} `json:"data"`
		Anchor struct {
			ChainKey string `json:"chain_key"`
		} `json:"anchor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sealsResp); err != nil {
		t.Fatal(err)
	}
	if len(sealsResp.Data) != 1 || sealsResp.Data[0].PartitionName != "audit_events_2026_01" || sealsResp.Anchor.ChainKey != e.orgID {
		t.Fatalf("unexpected seals response: %s", rec.Body.String())
	}
}

func TestTP0080ComplianceBundleOverHTTP(t *testing.T) {
	e := newTP0080Env(t)
	h := e.h
	ctx := context.Background()

	rec := h.doBearer(t, http.MethodPost, e.orgPath("/admin/v1/compliance/evidence-packs"), e.reviewerTok, "", map[string]any{
		"frameworks": []string{"soc2", "hipaa"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create bundle: got %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("bundle content-type=%q", ct)
	}
	if st := rec.Header().Get("X-Tanpopo-Overall-Technical-Status"); st != compliance.StatusPass {
		t.Fatalf("bundle status header=%q want PASS", st)
	}
	zipBytes := rec.Body.Bytes()
	manifest, _, err := compliance.VerifyBundle(zipBytes, compliance.VerifyOptions{})
	if err != nil {
		t.Fatalf("VerifyBundle over HTTP-exported zip: %v", err)
	}
	if manifest.OrgID != e.orgID || len(manifest.Frameworks) != 2 {
		t.Fatalf("unexpected manifest %+v", manifest)
	}
	var packAudits int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE chain_key = ? AND event_type = 'compliance.pack.exported'`, e.orgID).Scan(&packAudits); err != nil || packAudits != 1 {
		t.Fatalf("compliance.pack.exported rows=%d err=%v", packAudits, err)
	}

	// Verify endpoint accepts the zip and reports PASS.
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/compliance/evidence-packs/verify", e.reviewerTok, "", zipBytes)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"overall_technical_status":"PASS"`) {
		t.Fatalf("verify bundle: got %d body=%s", rec.Code, rec.Body.String())
	}

	// One-byte tamper inside a listing-visible payload fails 422.
	tampered := append([]byte{}, zipBytes...)
	tampered[len(tampered)/2] ^= 0xFF
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/compliance/evidence-packs/verify", e.reviewerTok, "", tampered)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("tampered bundle verify: got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTP0080ComplianceProfileCeilingFloor(t *testing.T) {
	e := newTP0080Env(t)
	h := e.h
	ctx := context.Background()
	orgVersion := func() int64 {
		org, err := h.st.Tenancy().GetOrganization(ctx, e.orgID)
		if err != nil {
			t.Fatal(err)
		}
		return org.Version
	}
	profilePath := "/admin/v1/organizations/" + e.orgID + "/compliance-profile"

	// Enabling EU profile with sub-floor retention -> 422 floor.
	rec := h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "EU_AI_ACT_HIGH_RISK", "audit_retention_days": 30,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "retention_below_compliance_floor") {
		t.Fatalf("enable with 30d: got %d body=%s", rec.Code, rec.Body.String())
	}

	// Enabling with retention omitted auto-elevates to the 180d floor.
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "EU_AI_ACT_HIGH_RISK",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("enable EU profile: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"audit_retention_days":180`) || !strings.Contains(rec.Body.String(), `"retention_floor_days":180`) {
		t.Fatalf("auto-elevation missing: %s", rec.Body.String())
	}

	// AC-071-02: TEAM_ADMIN disabling the mandated profile -> 422 ceiling.
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.teamTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "STANDARD",
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "policy_ceiling_violation") {
		t.Fatalf("team-admin disable: got %d body=%s", rec.Code, rec.Body.String())
	}

	// AC-071-02: owner setting 90d retention under EU profile -> 422 floor.
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"audit_retention_days": 90,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "retention_below_compliance_floor") {
		t.Fatalf("owner 90d retention: got %d body=%s", rec.Code, rec.Body.String())
	}

	// CR Required regression (PR #97): profile-only re-PATCH must
	// preserve an above-floor retention (365), never lower it to 180.
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"audit_retention_days": 365,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"audit_retention_days":365`) {
		t.Fatalf("owner set retention 365 under EU: got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "EU_AI_ACT_HIGH_RISK",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"audit_retention_days":365`) {
		t.Fatalf("profile-only re-PATCH lowered retention: got %d body=%s", rec.Code, rec.Body.String())
	}

	// Low-fix regression (SA PR #97): with stored retention at 30d
	// under STANDARD, enabling EU with the retention field omitted
	// auto-elevates to the 180d floor instead of 422ing.
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "STANDARD", "audit_retention_days": 30,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reset to STANDARD/30d: got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "EU_AI_ACT_HIGH_RISK",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"audit_retention_days":180`) {
		t.Fatalf("enable EU from stored 30d (omitted retention): got %d body=%s", rec.Code, rec.Body.String())
	}

	// Owner may disable the mandate (with compliant retention retained).
	rec = h.doBearer(t, http.MethodPatch, profilePath, e.ownerTok, etagV(orgVersion()), map[string]any{
		"compliance_profile": "STANDARD", "audit_retention_days": 365,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner disable: got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doBearer(t, http.MethodGet, profilePath, e.reviewerTok, "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"compliance_profile":"STANDARD"`) {
		t.Fatalf("get profile: got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTP0080ErasureCertificateOverHTTP(t *testing.T) {
	e := newTP0080Env(t)
	h := e.h
	ctx := context.Background()

	// Not shredded yet -> 404.
	rec := h.doBearer(t, http.MethodGet, "/admin/v1/ops/erasure-certificates/"+e.orgID, e.operatorTok, "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("certificate before shred: got %d body=%s", rec.Code, rec.Body.String())
	}

	org, err := h.st.Tenancy().GetOrganization(ctx, e.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rec = h.doBearer(t, http.MethodDelete, "/admin/v1/organizations/"+e.orgID, e.ownerTok, etagV(org.Version), map[string]any{
		"confirm_slug": e.orgSlug, "reason": "tp0080 certificate test offboarding",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete org: got %d body=%s", rec.Code, rec.Body.String())
	}

	rec = h.doBearer(t, http.MethodGet, "/admin/v1/ops/erasure-certificates/"+e.orgID, e.operatorTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("certificate after shred: got %d body=%s", rec.Code, rec.Body.String())
	}
	cert, err := compliance.ParseErasureCertificateJSON(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if cert.OrgID != e.orgID || cert.TerminalStatus != compliance.TerminalStatusCryptoShredded {
		t.Fatalf("unexpected certificate %+v", cert)
	}
	if err := compliance.VerifyErasureCertificate(cert, ""); err != nil {
		t.Fatalf("certificate signature verify: %v", err)
	}
}

// TestTP0080LegalHoldGateOverHTTP proves the three AC-074-02 halves
// under ruling item 2b: SUSPEND succeeds, non-held project deletion
// succeeds, and full org deletion returns 409 legal_hold_active with
// the org CAS-transitioned to OFFBOARDING_SCOPED_HOLD_RETAINED.
func TestTP0080LegalHoldGateOverHTTP(t *testing.T) {
	t.Setenv("TANPOPO_WORM_DIR", t.TempDir())
	ctx := context.Background()
	h := newAdminTestHarnessKeyed(t, []byte("01234567890123456789012345678901"))
	registerDiagnosticsOperator(t, h)
	operatorTok := "tok_diag_operator"
	secondTok := registerSecondOperator0078(t, h)

	// Bootstrap owner (cookie session) for suspend/project/org calls.
	token := h.readBootstrapToken(t)
	rec := h.doPublic(t, http.MethodPost, "/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                token,
		"owner_email":                    "owner80hold@example.test",
		"owner_password":                 "StrongBootstrapPass#2026!",
		"org_name":                       "Hold Gate Org",
		"project_name":                   "regulated-proj",
		"master_kek_backup_acknowledged": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap complete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot bootstrapCompleteResponse
	mustDecodeJSON(t, rec.Body.Bytes(), &boot)
	cookie := findCookie(t, rec.Result().Cookies(), "__Host-tanpopo_session")
	orgID, regulatedID := boot.OrgID, boot.ProjectID

	// Witness signer + project DEK (hold creation prerequisites).
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := tombstone.Signer{KeyID: "witness_v1", PrivateKey: priv}
	h.srv.witnessVerifier = &tombstone.Verifier{
		Journal: tombstone.NewMemoryJournal(), Anchor: tombstone.NewMemoryAnchor(),
		InstanceID: "tp0080-hold-test", GenesisKeys: map[string]ed25519.PublicKey{"witness_v1": pub},
		NowMs: h.srv.nowMs,
	}
	h.srv.witnessSigner = &signer
	if _, err := h.vault.EnsureProjectDEK(ctx, orgID, regulatedID); err != nil {
		t.Fatalf("EnsureProjectDEK: %v", err)
	}
	sandbox, err := h.st.Tenancy().CreateProject(ctx, orgID, port.CreateProjectParams{Slug: "sandbox-proj", DisplayName: "Sandbox"})
	if err != nil {
		t.Fatal(err)
	}

	// Active dual-custody matter scoped to the regulated project.
	subjects := h.srv.privacySubjects(h.srv.privacyHolds())
	bobPSU, err := subjects.Pseudonymize(ctx, orgID, regulatedID, "bob@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	matterPubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	now := h.srv.nowMs()
	dayMs := int64(24 * 3600 * 1000)
	createBody, _ := json.Marshal(map[string]any{
		"matter_external_ref":        "MATTER-80-HOLD",
		"legal_citation_note":        "tp0080 test citation",
		"custodian_pseudonyms":       []string{bobPSU},
		"scoped_project_ids":         []string{regulatedID},
		"scoped_record_classes":      []string{"DEBUG_CAPSULES", "TRACE_METADATA"},
		"window_from_ms":             now - dayMs,
		"window_to_ms":               now + 30*dayMs,
		"periodic_review_due_at_ms":  now + 7*dayMs,
		"enforcement_mode":           "FAIL_CLOSED_STRICT",
		"worm_backend_mode":          "LOCAL_SEALED_HASH_CHAIN",
		"hpke_kem_suite":             "DHKEM_P256_HKDF_SHA256",
		"matter_hpke_public_key_b64": matterPubB64,
		"matter_hpke_key_id":         "matter_v1",
	})
	orgQ := "?org_id=" + orgID
	rec = tpimp0078Call(t, h, operatorTok, h.srv.handleCreateLegalHold, http.MethodPost,
		"/admin/v1/legal-holds"+orgQ, string(createBody), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create hold: got %d body=%s", rec.Code, rec.Body.String())
	}
	var matter struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &matter); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/legal-holds/"+matter.ID+"/approve"+orgQ, strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+secondTok)
	req.Header.Set("If-Match", "PROPOSED_SCOPED")
	req.SetPathValue("matterId", matter.ID)
	rec2 := httptest.NewRecorder()
	h.srv.handleApproveLegalHold(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("approve hold: got %d body=%s", rec2.Code, rec2.Body.String())
	}

	// Step-up proof for the bootstrap owner session.
	recEnroll := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/enroll", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET",
	})
	if recEnroll.Code != http.StatusCreated {
		t.Fatalf("recovery enroll status=%d body=%s", recEnroll.Code, recEnroll.Body.String())
	}
	var issue struct {
		Codes []string `json:"codes"`
	}
	mustDecodeJSON(t, recEnroll.Body.Bytes(), &issue)
	recVerify := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/verify", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET", "code": issue.Codes[0],
	})
	if recVerify.Code != http.StatusOK {
		t.Fatalf("mfa verify status=%d body=%s", recVerify.Code, recVerify.Body.String())
	}

	// Half 1: SUSPEND succeeds immediately under the active matter.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/organizations/"+orgID+"/suspend", cookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("suspend under hold: got %d body=%s", rec.Code, rec.Body.String())
	}

	// Half 2: non-held project deletion succeeds under the matter.
	// (Suspend revoked the owner's cookie sessions by design; the
	// operator bearer drives the remaining offboarding steps.)
	rec = h.doBearer(t, http.MethodDelete, "/admin/v1/projects/"+sandbox.ID+orgQ, operatorTok, etagV(sandbox.Version), map[string]any{
		"confirm_slug": sandbox.Slug, "reason": "tp0080 sandbox deletion under hold",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("sandbox project deletion under hold: got %d body=%s", rec.Code, rec.Body.String())
	}

	// Half 3: full org shred is denied 409 legal_hold_active and the
	// org CAS-transitions to OFFBOARDING_SCOPED_HOLD_RETAINED.
	orgNow, err := h.st.Tenancy().GetOrganization(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	rec = h.doBearer(t, http.MethodDelete, "/admin/v1/organizations/"+orgID, operatorTok, etagV(orgNow.Version), map[string]any{
		"confirm_slug": orgNow.Slug, "reason": "tp0080 full org offboarding under hold",
	})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "legal_hold_active") {
		t.Fatalf("org deletion under hold: got %d body=%s", rec.Code, rec.Body.String())
	}
	orgAfter, err := h.st.Tenancy().GetOrganization(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	if orgAfter.Status != "OFFBOARDING_SCOPED_HOLD_RETAINED" {
		t.Fatalf("org status=%q want OFFBOARDING_SCOPED_HOLD_RETAINED", orgAfter.Status)
	}
	var denialAudits int
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE org_id = ? AND event_type = 'organization.deletion_blocked_legal_hold'`, orgID).Scan(&denialAudits); err != nil || denialAudits != 1 {
		t.Fatalf("denial audit rows=%d err=%v", denialAudits, err)
	}
}

// TestTP0080HoldGateSweepAndFinalize proves the Security Auditor
// High-fix choke point (PR #97): an org fenced to DELETING_FENCED
// whose matter becomes DUAL_CUSTODY_ACTIVE afterwards must survive
// both the startup resume sweep and the operator finalize-erasure
// retry with its DEK and org row intact.
func TestTP0080HoldGateSweepAndFinalize(t *testing.T) {
	t.Setenv("TANPOPO_WORM_DIR", t.TempDir())
	ctx := context.Background()
	h := newAdminTestHarnessKeyed(t, []byte("01234567890123456789012345678901"))
	registerDiagnosticsOperator(t, h)
	operatorTok := "tok_diag_operator"
	secondTok := registerSecondOperator0078(t, h)

	token := h.readBootstrapToken(t)
	rec := h.doPublic(t, http.MethodPost, "/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                token,
		"owner_email":                    "owner80sweep@example.test",
		"owner_password":                 "StrongBootstrapPass#2026!",
		"org_name":                       "Sweep Gate Org",
		"project_name":                   "regulated-proj",
		"master_kek_backup_acknowledged": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap complete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot bootstrapCompleteResponse
	mustDecodeJSON(t, rec.Body.Bytes(), &boot)
	orgID, projID := boot.OrgID, boot.ProjectID

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := tombstone.Signer{KeyID: "witness_v1", PrivateKey: priv}
	h.srv.witnessVerifier = &tombstone.Verifier{
		Journal: tombstone.NewMemoryJournal(), Anchor: tombstone.NewMemoryAnchor(),
		InstanceID: "tp0080-sweep-test", GenesisKeys: map[string]ed25519.PublicKey{"witness_v1": pub},
		NowMs: h.srv.nowMs,
	}
	h.srv.witnessSigner = &signer
	if _, err := h.vault.EnsureOrgDEK(ctx, orgID); err != nil {
		t.Fatalf("EnsureOrgDEK: %v", err)
	}
	if _, err := h.vault.EnsureProjectDEK(ctx, orgID, projID); err != nil {
		t.Fatalf("EnsureProjectDEK: %v", err)
	}

	// Phase-1 fence commits BEFORE the matter exists/becomes active.
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE organizations SET status = 'DELETING_FENCED', version = version + 1, updated_at_ms = ? WHERE id = ?`, h.srv.nowMs(), orgID); err != nil {
		t.Fatalf("fence org: %v", err)
	}

	// Matter proposed + approved after the fence -> DUAL_CUSTODY_ACTIVE.
	subjects := h.srv.privacySubjects(h.srv.privacyHolds())
	bobPSU, err := subjects.Pseudonymize(ctx, orgID, projID, "bob@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	matterPubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	now := h.srv.nowMs()
	dayMs := int64(24 * 3600 * 1000)
	createBody, _ := json.Marshal(map[string]any{
		"matter_external_ref":        "MATTER-80-SWEEP",
		"legal_citation_note":        "tp0080 sweep test citation",
		"custodian_pseudonyms":       []string{bobPSU},
		"scoped_project_ids":         []string{projID},
		"scoped_record_classes":      []string{"DEBUG_CAPSULES", "TRACE_METADATA"},
		"window_from_ms":             now - dayMs,
		"window_to_ms":               now + 30*dayMs,
		"periodic_review_due_at_ms":  now + 7*dayMs,
		"enforcement_mode":           "FAIL_CLOSED_STRICT",
		"worm_backend_mode":          "LOCAL_SEALED_HASH_CHAIN",
		"hpke_kem_suite":             "DHKEM_P256_HKDF_SHA256",
		"matter_hpke_public_key_b64": matterPubB64,
		"matter_hpke_key_id":         "matter_v1",
	})
	orgQ := "?org_id=" + orgID
	rec = tpimp0078Call(t, h, operatorTok, h.srv.handleCreateLegalHold, http.MethodPost,
		"/admin/v1/legal-holds"+orgQ, string(createBody), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create hold: got %d body=%s", rec.Code, rec.Body.String())
	}
	var matter struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &matter); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/legal-holds/"+matter.ID+"/approve"+orgQ, strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+secondTok)
	req.Header.Set("If-Match", "PROPOSED_SCOPED")
	req.SetPathValue("matterId", matter.ID)
	rec2 := httptest.NewRecorder()
	h.srv.handleApproveLegalHold(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("approve hold: got %d body=%s", rec2.Code, rec2.Body.String())
	}

	assertHeldIntact := func(stage string) {
		orgAfter, err := h.st.Tenancy().GetOrganization(ctx, orgID)
		if err != nil {
			t.Fatalf("%s: org row must survive: %v", stage, err)
		}
		if orgAfter.Status != "OFFBOARDING_SCOPED_HOLD_RETAINED" {
			t.Fatalf("%s: org status=%q want OFFBOARDING_SCOPED_HOLD_RETAINED", stage, orgAfter.Status)
		}
		if _, err := h.vault.GetOrgKeyMetadata(ctx, orgID); err != nil {
			t.Fatalf("%s: org DEK must be intact: %v", stage, err)
		}
	}

	// Startup sweep must re-check the gate and leave the org held.
	_ = h.srv.ResumePendingOrgDeletions(ctx)
	assertHeldIntact("sweep")

	// Finalize-erasure retry must also be denied 409 (re-fence first,
	// as an operator retry after a fresh fence would present).
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE organizations SET status = 'DELETING_FENCED', version = version + 1, updated_at_ms = ? WHERE id = ?`, h.srv.nowMs(), orgID); err != nil {
		t.Fatalf("re-fence org: %v", err)
	}
	rec = h.doBearer(t, http.MethodPost, "/admin/v1/organizations/"+orgID+"/finalize-erasure", operatorTok, "", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "legal_hold_active") {
		t.Fatalf("finalize-erasure under hold: got %d body=%s", rec.Code, rec.Body.String())
	}
	assertHeldIntact("finalize")
}
