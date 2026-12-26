// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
)

// TP-IMP-0078 sibling tests (ruling item 5, PAND-116
// 01a2af85-b427-7a81-9673-7e44b3b42969): handler-level custody,
// erasure, and dual-custody flows through the registered handlers.

func tpimp0078Call(t *testing.T, h *adminTestHarness, token string, handler func(http.ResponseWriter, *http.Request), method, path, body string, pathValues map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader *strings.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	} else {
		bodyReader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, bodyReader)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range pathValues {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func registerSecondOperator0078(t *testing.T, h *adminTestHarness) string {
	t.Helper()
	const token = "tp0078-second-operator-token"
	h.registerBearerToken(token, &rbac.Actor{
		PrincipalID:     "prc_0078_second",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	})
	return token
}

type privacy0078HTTPEnv struct {
	h         *adminTestHarness
	orgID     string
	projectID string
	token1    string
	token2    string
	privRaw   []byte
}

func newPrivacy0078HTTPEnv(t *testing.T) *privacy0078HTTPEnv {
	t.Helper()
	t.Setenv("TANPOPO_WORM_DIR", t.TempDir())
	h := newAdminTestHarness(t)
	registerDiagnosticsOperator(t, h)
	token1 := "tok_diag_operator"
	token2 := registerSecondOperator0078(t, h)
	ctx := context.Background()
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "privacy78-org", DisplayName: "Privacy78"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := h.st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "privacy78-proj", DisplayName: "Privacy78 Proj"})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := tombstone.Signer{KeyID: "witness_v1", PrivateKey: priv}
	journal := tombstone.NewMemoryJournal()
	h.srv.witnessVerifier = &tombstone.Verifier{
		Journal: journal, Anchor: tombstone.NewMemoryAnchor(), InstanceID: "tp0078-test",
		GenesisKeys: map[string]ed25519.PublicKey{"witness_v1": pub},
		NowMs:       h.srv.nowMs,
	}
	h.srv.witnessSigner = &signer
	if _, err := h.vault.EnsureProjectDEK(ctx, org.ID, proj.ID); err != nil {
		t.Fatalf("EnsureProjectDEK: %v", err)
	}
	return &privacy0078HTTPEnv{h: h, orgID: org.ID, projectID: proj.ID, token1: token1, token2: token2}
}

func (e *privacy0078HTTPEnv) orgPath(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "org_id=" + e.orgID
}

func (e *privacy0078HTTPEnv) subjects() *privacy.SubjectService {
	holds := e.h.srv.privacyHolds()
	return e.h.srv.privacySubjects(holds)
}

func TestTP0078CapsuleFlowOverHTTP(t *testing.T) {
	env := newPrivacy0078HTTPEnv(t)
	h := env.h
	pubB64, privRaw, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	env.privRaw = privRaw
	rec := tpimp0078Call(t, h, env.token1, h.srv.handleRegisterCapsuleRecipientKey, http.MethodPost,
		env.orgPath("/admin/v1/debug-capsules/recipient-key"),
		`{"key_id":"triage_v1","kem_suite":"DHKEM_X25519_HKDF_SHA256","public_key_b64":"`+pubB64+`"}`, nil)
	// (Intentionally invalid suite string above must be rejected.)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid suite must 422, got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleRegisterCapsuleRecipientKey, http.MethodPost,
		env.orgPath("/admin/v1/debug-capsules/recipient-key"),
		`{"key_id":"triage_v1","kem_suite":"DHKEM_P256_HKDF_SHA256","public_key_b64":"`+pubB64+`"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("register recipient: got %d body=%s", rec.Code, rec.Body.String())
	}
	secretCanary := strings.Join([]string{"Bearer ", "CANARY", "TOKEN", "xyz"}, "")
	payloadJSON := `{"request_id":"req_http_502","contact":"alice@corp.eu","auth":"` + secretCanary + `","error":"bad gateway"}`
	bodyJSON, _ := json.Marshal(map[string]any{
		"project_id": env.projectID, "request_id": "req_http_502",
		"payload_json": payloadJSON, "capsule_ttl_hours": 24,
	})
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleCaptureDebugCapsule, http.MethodPost,
		env.orgPath("/admin/v1/debug-capsules"), string(bodyJSON), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("capture: got %d body=%s", rec.Code, rec.Body.String())
	}
	var cap createdCapsule
	if err := json.Unmarshal(rec.Body.Bytes(), &cap); err != nil {
		t.Fatalf("decode capture response: %v", err)
	}
	if cap.ID == "" || cap.State != privacy.CapsuleStateSealedStored {
		t.Fatalf("capture response malformed: %+v", cap)
	}
	// TTL hard cap over HTTP (AC-134-02).
	bodyJSON, _ = json.Marshal(map[string]any{
		"project_id": env.projectID, "request_id": "req_http_502",
		"payload_json": payloadJSON, "capsule_ttl_hours": 168,
	})
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleCaptureDebugCapsule, http.MethodPost,
		env.orgPath("/admin/v1/debug-capsules"), string(bodyJSON), nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "capsule_ttl_exceeds_hard_cap") {
		t.Fatalf("168h TTL must 422 capsule_ttl_exceeds_hard_cap, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Export returns ciphertext only; offline recovery proves
	// tokenize-before-capsule (AC-136-03 / DEV-0077-A exit evidence).
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleExportDebugCapsule, http.MethodPost,
		env.orgPath("/admin/v1/debug-capsules/"+cap.ID+"/export")+"&project_id="+env.projectID, ``,
		map[string]string{"capsuleId": cap.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("export: got %d body=%s", rec.Code, rec.Body.String())
	}
	var exported struct {
		State     string `json:"state"`
		EncB64    string `json:"hpke_enc_b64"`
		SealedB64 string `json:"sealed_payload_b64"`
		KEMSuite  string `json:"kem_suite"`
		OrgID     string `json:"org_id"`
		ProjectID string `json:"project_id"`
		RequestID string `json:"request_id"`
		ID        string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &exported); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	if exported.State != privacy.CapsuleStateExportedAudited {
		t.Fatalf("export state: %q", exported.State)
	}
	enc, _ := base64.StdEncoding.DecodeString(exported.EncB64)
	sealed, _ := base64.StdEncoding.DecodeString(exported.SealedB64)
	capsule := privacy.Capsule{ID: exported.ID, OrgID: exported.OrgID, ProjectID: exported.ProjectID, RequestID: exported.RequestID, KEMSuite: exported.KEMSuite}
	pt, err := privacy.DecryptCapsuleBytes(capsule, enc, sealed, privRaw)
	if err != nil {
		t.Fatalf("offline decrypt: %v", err)
	}
	defer clear(pt)
	if strings.Contains(string(pt), "alice@corp.eu") || strings.Contains(string(pt), "CANARY") {
		t.Fatalf("capsule plaintext leaks raw PII/secret: %s", pt)
	}
	if !strings.Contains(string(pt), "EMAIL_01") && !strings.Contains(string(pt), "PERSON_") {
		t.Fatalf("capsule plaintext must carry tokenized placeholders: %s", pt)
	}
	// Shred then export must 410 debug_capsule_shredded.
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleShredDebugCapsule, http.MethodDelete,
		env.orgPath("/admin/v1/debug-capsules/"+cap.ID)+"&project_id="+env.projectID, ``,
		map[string]string{"capsuleId": cap.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("shred: got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleExportDebugCapsule, http.MethodPost,
		env.orgPath("/admin/v1/debug-capsules/"+cap.ID+"/export")+"&project_id="+env.projectID, ``,
		map[string]string{"capsuleId": cap.ID})
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "debug_capsule_shredded") {
		t.Fatalf("shredded export must 410 debug_capsule_shredded, got %d body=%s", rec.Code, rec.Body.String())
	}
}

type createdCapsule struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	ProjectID string `json:"project_id"`
}

// TP-IMP-0078: dual-custody hold lifecycle + scoped erasure deferral
// over HTTP (AC-137-03, AC-135-02, AC-137-01 archive).
func TestTP0078LegalHoldAndErasureOverHTTP(t *testing.T) {
	env := newPrivacy0078HTTPEnv(t)
	h := env.h
	ctx := context.Background()
	subjects := env.subjects()
	bobPSU, err := subjects.Pseudonymize(ctx, env.orgID, env.projectID, "bob@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := subjects.Pseudonymize(ctx, env.orgID, env.projectID, "carol@corp.eu"); err != nil {
		t.Fatal(err)
	}
	matterPubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	now := h.srv.nowMs()
	dayMs := int64(24 * 3600 * 1000)
	createBody, _ := json.Marshal(map[string]any{
		"matter_external_ref":        "MATTER-78-HTTP",
		"legal_citation_note":        "test citation",
		"custodian_pseudonyms":       []string{bobPSU},
		"scoped_project_ids":         []string{env.projectID},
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
	rec := tpimp0078Call(t, h, env.token1, h.srv.handleCreateLegalHold, http.MethodPost,
		env.orgPath("/admin/v1/legal-holds"), string(createBody), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create hold: got %d body=%s", rec.Code, rec.Body.String())
	}
	var matter struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &matter); err != nil {
		t.Fatal(err)
	}
	if matter.State != privacy.HoldStateProposed {
		t.Fatalf("created state: %q", matter.State)
	}
	// Single-actor approve (same principal as proposer) -> 403 canonical.
	req := httptest.NewRequest(http.MethodPost, env.orgPath("/admin/v1/legal-holds/"+matter.ID+"/approve"), strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+env.token1)
	req.Header.Set("If-Match", privacy.HoldStateProposed)
	req.SetPathValue("matterId", matter.ID)
	rec2 := httptest.NewRecorder()
	h.srv.handleApproveLegalHold(rec2, req)
	if rec2.Code != http.StatusForbidden || !strings.Contains(rec2.Body.String(), "legal_hold_single_actor_release_forbidden") {
		t.Fatalf("single-actor approve must 403, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	// Second principal approves.
	req = httptest.NewRequest(http.MethodPost, env.orgPath("/admin/v1/legal-holds/"+matter.ID+"/approve"), strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+env.token2)
	req.Header.Set("If-Match", privacy.HoldStateProposed)
	req.SetPathValue("matterId", matter.ID)
	rec2 = httptest.NewRecorder()
	h.srv.handleApproveLegalHold(rec2, req)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), privacy.HoldStateActive) {
		t.Fatalf("second-principal approve: got %d body=%s", rec2.Code, rec2.Body.String())
	}
	// AC-135-02: Bob (custodian) erasure defers 409; Carol shreds.
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleErasePrivacySubject, http.MethodPost,
		env.orgPath("/admin/v1/privacy/subjects/bob@corp.eu/erase"), ``,
		map[string]string{"subjectRef": "bob@corp.eu"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "legal_hold_scoped_retention_active") {
		t.Fatalf("held erasure must 409 legal_hold_scoped_retention_active, got %d body=%s", rec.Code, rec.Body.String())
	}
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleErasePrivacySubject, http.MethodPost,
		env.orgPath("/admin/v1/privacy/subjects/carol@corp.eu/erase"), ``,
		map[string]string{"subjectRef": "carol@corp.eu"})
	if rec.Code != http.StatusOK {
		t.Fatalf("unrelated erasure must 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	// SA M1: canonical erasure must never persist the raw identifier
	// in immutable audit_events (target_id or metadata).
	for _, canonical := range []string{"bob@corp.eu", "carol@corp.eu"} {
		var leaks int
		if err := h.st.RawDB().QueryRowContext(ctx, `
			SELECT count(*) FROM audit_events
			WHERE org_id = ? AND (target_id LIKE ? OR metadata_json LIKE ?)`,
			env.orgID, "%"+canonical+"%", "%"+canonical+"%").Scan(&leaks); err != nil {
			t.Fatalf("query audit leaks for %s: %v", canonical, err)
		}
		if leaks != 0 {
			t.Fatalf("canonical identifier %s persisted in audit_events (%d rows)", canonical, leaks)
		}
	}
	// AC-137-01: archive seals + WORM-appends with manifest head.
	rec = tpimp0078Call(t, h, env.token1, h.srv.handleArchiveLegalHoldRecord, http.MethodPost,
		env.orgPath("/admin/v1/legal-holds/"+matter.ID+"/archive"),
		`{"record":"held-http-record-1"}`, map[string]string{"matterId": matter.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("archive: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"seq":1`) {
		t.Fatalf("archive receipt must carry seq 1, body=%s", rec.Body.String())
	}
	// AC-137-03: direct release approve on active hold -> 403.
	req = httptest.NewRequest(http.MethodPost, env.orgPath("/admin/v1/legal-holds/"+matter.ID+"/release/approve"), strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+env.token2)
	req.Header.Set("If-Match", privacy.HoldStateReleasePend)
	req.SetPathValue("matterId", matter.ID)
	rec2 = httptest.NewRecorder()
	h.srv.handleApproveLegalHoldRelease(rec2, req)
	if rec2.Code != http.StatusForbidden || !strings.Contains(rec2.Body.String(), "legal_hold_single_actor_release_forbidden") {
		t.Fatalf("direct release must 403 single-actor, got %d body=%s", rec2.Code, rec2.Body.String())
	}
}
