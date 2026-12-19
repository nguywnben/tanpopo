// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/oidc"
	"github.com/nguywnben/tanpopo/internal/iam/saml"
	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/egress"
)

func fedBootstrap(t *testing.T, h *adminTestHarness, orgName, projSlug string) (bootstrapCompleteResponse, *http.Cookie) {
	t.Helper()
	token := h.readBootstrapToken(t)
	rec := h.doPublic(t, http.MethodPost, "/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                token,
		"owner_email":                    "owner-fed@example.test",
		"owner_password":                 "StrongBootstrapPass#2026!",
		"org_name":                       orgName,
		"project_name":                   projSlug,
		"master_kek_backup_acknowledged": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap complete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot bootstrapCompleteResponse
	mustDecodeJSON(t, rec.Body.Bytes(), &boot)
	cookie := findCookie(t, rec.Result().Cookies(), "__Host-tanpopo_session")
	return boot, cookie
}

func fedOrgSlug(t *testing.T, h *adminTestHarness, orgID string) string {
	t.Helper()
	var slug string
	if err := h.st.RawDB().QueryRowContext(context.Background(), `SELECT slug FROM organizations WHERE id = ?`, orgID).Scan(&slug); err != nil {
		t.Fatal(err)
	}
	return slug
}

func TestFederationIdPCrudCeilingAndSSOGate(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed IdP Org", "fed-proj")

	create := func(body map[string]any) *httptest.ResponseRecorder {
		return h.doAuthedCookie(t, http.MethodPost, "/admin/v1/identity-providers", cookie, boot.CSRFToken, "", body)
	}
	// OPERATOR mapping must be rejected at write time (422 role_ceiling_exceeded).
	rec := create(map[string]any{
		"protocol_kind": "OIDC_PKCE", "slug": "corp", "display_name": "Corp",
		"issuer_url": "https://idp.example.com", "sso_url": "https://idp.example.com/auth",
		"client_id":           "tanpopo-console",
		"group_role_mappings": []map[string]any{{"group": "admins", "scope_type": "INSTANCE", "scope_id": "", "role_name": "OPERATOR"}},
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "role_ceiling_exceeded") {
		t.Fatalf("operator mapping status=%d body=%s, want 422 role_ceiling_exceeded", rec.Code, rec.Body.String())
	}
	// enforce_sso_only before handshake must be rejected (422).
	rec = create(map[string]any{
		"protocol_kind": "OIDC_PKCE", "slug": "corp", "display_name": "Corp",
		"issuer_url": "https://idp.example.com", "client_id": "tanpopo-console",
		"enforce_sso_only": true,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "sso_handshake_not_verified") {
		t.Fatalf("enforce-without-handshake status=%d body=%s, want 422 sso_handshake_not_verified", rec.Code, rec.Body.String())
	}
	// Happy path create + read + patch + delete.
	rec = create(map[string]any{
		"protocol_kind": "OIDC_PKCE", "slug": "corp", "display_name": "Corp",
		"issuer_url": "https://idp.example.com", "client_id": "tanpopo-console",
		"group_role_mappings": []map[string]any{{"group": "eng", "scope_type": "ORG", "scope_id": boot.OrgID, "role_name": "DEVELOPER"}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created idpDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &created)
	if created.ID == "" || created.Version != 1 {
		t.Fatalf("created = %+v", created)
	}
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/identity-providers/"+created.ID, cookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	if etag := rec.Result().Header.Get("ETag"); etag != `"v1"` {
		t.Fatalf("ETag = %q, want \"v1\"", etag)
	}
	rec = h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/identity-providers/"+created.ID, cookie, boot.CSRFToken, `"v1"`, map[string]any{
		"display_name": "Corp IdP",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/identity-providers/"+created.ID, cookie, boot.CSRFToken, `"v2"`, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/identity-providers/"+created.ID, cookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get-after-delete status=%d, want 404", rec.Code)
	}
}

func TestFederationOIDCLoginRedirect(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed OIDC Org", "fed-oidc-proj")
	var issuerURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuerURL, "authorization_endpoint": issuerURL + "/authorize",
			"token_endpoint": issuerURL + "/token", "jwks_uri": issuerURL + "/jwks",
		})
	})
	issuer := httptest.NewServer(mux)
	t.Cleanup(issuer.Close)
	issuerURL = issuer.URL
	u, _ := url.Parse(issuerURL)
	loopbackPol := &egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false}
	reg, err := oidc.NewRegistry(oidc.RegistryConfig{
		DB: h.st.RawDB(), Auth: h.authSvc, Audit: h.auditLog, EgressPolicy: loopbackPol,
		Now: func() time.Time { return h.fk.Now().UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.srv.fedRegistry = reg
	h.srv.federationEgressPolicy = loopbackPol

	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/identity-providers", cookie, boot.CSRFToken, "", map[string]any{
		"protocol_kind": "OIDC_PKCE", "slug": "corp", "display_name": "Corp",
		"issuer_url": issuerURL, "client_id": "tanpopo-console",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	orgSlug := fedOrgSlug(t, h, boot.OrgID)
	rec = h.doPublic(t, http.MethodGet, "/admin/v1/auth/oidc/"+orgSlug+"/corp/login", nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("oidc login status=%d body=%s, want 302", rec.Code, rec.Body.String())
	}
	loc := rec.Result().Header.Get("Location")
	if !strings.Contains(loc, "/authorize") || !strings.Contains(loc, "code_challenge=") {
		t.Fatalf("oidc login Location = %q, want PKCE authorize redirect", loc)
	}
	// Callback without state cookie must fail closed.
	rec = h.doPublic(t, http.MethodGet, "/admin/v1/auth/oidc/"+orgSlug+"/corp/callback?code=x&state=y", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("callback-without-state status=%d, want 401", rec.Code)
	}
}

func TestFederationSAMLLoginMetadataAndBadACS(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed SAML Org", "fed-saml-proj")
	// Fake IdP metadata server with a real signing cert.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "fake-idp"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	var metaURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/metadata.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example.com/entity"><md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"><md:KeyDescriptor use="signing"><ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><ds:X509Data><ds:X509Certificate>%s</ds:X509Certificate></ds:X509Data></ds:KeyInfo></md:KeyDescriptor><md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="https://idp.example.com/sso"/></md:IDPSSODescriptor></md:EntityDescriptor>`, base64.StdEncoding.EncodeToString(der))
	})
	metaSrv := httptest.NewServer(mux)
	t.Cleanup(metaSrv.Close)
	metaURL = metaSrv.URL + "/metadata.xml"
	mu, _ := url.Parse(metaSrv.URL)
	h.srv.federationEgressPolicy = &egress.Policy{AllowedHosts: []string{mu.Host}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false}

	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/identity-providers", cookie, boot.CSRFToken, "", map[string]any{
		"protocol_kind": "SAML_2_0", "slug": "okta", "display_name": "Okta",
		"issuer_url": "https://idp.example.com/entity", "sso_url": "https://idp.example.com/sso",
		"metadata_url":        metaURL,
		"group_role_mappings": []map[string]any{{"group": "eng", "scope_type": "ORG", "scope_id": boot.OrgID, "role_name": "DEVELOPER"}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create SAML IdP status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created idpDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &created)
	// Handshake test pins the metadata cert + verifies.
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/identity-providers/"+created.ID+"/test", cookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "handshake_verified") {
		t.Fatalf("handshake test status=%d body=%s", rec.Code, rec.Body.String())
	}
	orgSlug := fedOrgSlug(t, h, boot.OrgID)
	// Metadata endpoint.
	rec = h.doPublic(t, http.MethodGet, "/admin/v1/auth/saml/"+orgSlug+"/okta/metadata", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "WantAssertionsSigned") {
		t.Fatalf("metadata status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Login redirect sets state cookie + SAMLRequest.
	rec = h.doPublic(t, http.MethodGet, "/admin/v1/auth/saml/"+orgSlug+"/okta/login", nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("saml login status=%d body=%s, want 302", rec.Code, rec.Body.String())
	}
	loc := rec.Result().Header.Get("Location")
	if !strings.Contains(loc, "SAMLRequest=") || !strings.Contains(loc, "RelayState=") {
		t.Fatalf("saml login Location = %q", loc)
	}
	stateCookie := findCookie(t, rec.Result().Cookies(), "__Host-tanpopo_saml_state")
	// ACS with garbage response must be 401 saml_assertion_invalid.
	form := url.Values{}
	form.Set("SAMLResponse", base64.StdEncoding.EncodeToString([]byte("<not-xml/>")))
	form.Set("RelayState", stateCookie.Value)
	req := httptest.NewRequest(http.MethodPost, "https://control.tanpopo.local/admin/v1/auth/saml/"+orgSlug+"/okta/acs", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(stateCookie)
	recACS := httptest.NewRecorder()
	h.srv.ServeHTTP(recACS, req)
	if recACS.Code != http.StatusUnauthorized || !strings.Contains(recACS.Body.String(), "saml_assertion_invalid") {
		t.Fatalf("garbage ACS status=%d body=%s, want 401 saml_assertion_invalid", recACS.Code, recACS.Body.String())
	}
	_ = saml.CertFingerprintSHA256
}

func TestFederationSCIMFlowAndPlaneIsolation(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed SCIM Org", "fed-scim-proj")

	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/scim/tokens", cookie, boot.CSRFToken, "", map[string]any{"name": "okta-sync"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create scim token status=%d body=%s", rec.Code, rec.Body.String())
	}
	var tok scimTokenDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &tok)
	if !strings.HasPrefix(tok.Token, "scim_tp_") {
		t.Fatalf("token = %q, want scim_tp_ prefix", tok.Token)
	}
	scimDo := func(method, path string, body any) *httptest.ResponseRecorder {
		hdr := map[string]string{"Authorization": "Bearer " + tok.Token}
		return h.doRaw(t, method, path, body, hdr, nil)
	}
	// ServiceProviderConfig discovery.
	rec = scimDo(http.MethodGet, "/scim/v2/ServiceProviderConfig", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ServiceProviderConfig") {
		t.Fatalf("SP config status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Create user (Okta shape).
	rec = scimDo(http.MethodPost, "/scim/v2/Users", map[string]any{
		"userName": "ada@example.com", "externalId": "00u123", "displayName": "Ada",
		"emails": []map[string]any{{"value": "ada@example.com", "type": "work", "primary": true}},
		"active": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("SCIM create user status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdUser struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &createdUser)
	// Create group + add member via PATCH.
	rec = scimDo(http.MethodPost, "/scim/v2/Groups", map[string]any{"displayName": "eng", "externalId": "00g1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("SCIM create group status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdGroup struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &createdGroup)
	rec = scimDo(http.MethodPatch, "/scim/v2/Groups/"+createdGroup.ID, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{{
			"op": "add", "path": "members",
			"value": []map[string]any{{"value": createdUser.ID}},
		}},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), createdUser.ID) {
		t.Fatalf("SCIM patch group status=%d body=%s", rec.Code, rec.Body.String())
	}
	// SCIM token must NOT authenticate on the admin plane.
	rec = h.doBearer(t, http.MethodGet, "/admin/v1/identity-providers", tok.Token, "", nil)
	if rec.Code == http.StatusOK {
		t.Fatalf("scim token accepted on admin plane: %d %s", rec.Code, rec.Body.String())
	}
	// Deprovision via PATCH active=false.
	rec = scimDo(http.MethodPatch, "/scim/v2/Users/"+createdUser.ID, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{{
			"op": "replace", "path": "active", "value": false,
		}},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":false`) {
		t.Fatalf("SCIM deactivate status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Unauthenticated SCIM call rejected.
	rec = h.doPublic(t, http.MethodGet, "/scim/v2/Users", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated SCIM status=%d, want 401", rec.Code)
	}
	// Alias path works with the same token.
	rec = scimDo(http.MethodGet, "/admin/v1/scim/v2/Users", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("SCIM alias status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Rotate via intercept (admin session).
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/scim/tokens/"+tok.ID+"/rotate", cookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFederationWIFSTSFlow(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed WIF Org", "fed-wif-proj")
	// Fake workload issuer (discovery + JWKS).
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var issuerURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuerURL, "jwks_uri": issuerURL + "/jwks.json"})
	})
	mux.HandleFunc("/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		eBytes := big.NewInt(int64(key.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "iss-1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(eBytes),
		}}})
	})
	issuer := httptest.NewServer(mux)
	t.Cleanup(issuer.Close)
	issuerURL = issuer.URL
	u, _ := url.Parse(issuerURL)
	loopbackPol := &egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wifSvc, err := wif.NewService(wif.Config{DB: h.st.RawDB(), SigningKey: priv, EgressPolicy: loopbackPol, Now: func() time.Time { return h.fk.Now().UTC() }})
	if err != nil {
		t.Fatal(err)
	}
	h.srv.wifSvc = wifSvc

	// Create trust policy via admin API (wildcard subject pin rejected for
	// the fake private issuer? pin is prefix-concrete, accepted).
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/wif/trust-policies", cookie, boot.CSRFToken, "", map[string]any{
		"project_id": boot.ProjectID, "env_id": boot.EnvID, "name": "k8s",
		"issuer_url": issuerURL, "audience": "tanpopo-data",
		"subject_pin_expr": "subject:system:serviceaccount:prod:*",
		"allowed_planes":   "PROVIDER",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create WIF policy status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pol wifPolicyDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &pol)
	// Mint workload JWT + exchange (public STS, JSON body).
	now := h.fk.Now().UTC()
	hRaw, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "iss-1", "typ": "JWT"})
	cRaw, _ := json.Marshal(map[string]any{
		"iss": issuerURL, "sub": "system:serviceaccount:prod:api", "aud": "tanpopo-data",
		"exp": now.Add(10 * time.Minute).Unix(), "nbf": now.Add(-time.Minute).Unix(),
	})
	input := base64.RawURLEncoding.EncodeToString(hRaw) + "." + base64.RawURLEncoding.EncodeToString(cRaw)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, 5, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	workloadJWT := input + "." + base64.RawURLEncoding.EncodeToString(sig)
	rec = h.doPublic(t, http.MethodPost, "/v1/sts/token", map[string]any{
		"grant_type":    "urn:ietf:params:oauth:grant-type:token-exchange",
		"subject_token": workloadJWT, "audience": "tanpopo-data",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("STS exchange status=%d body=%s", rec.Code, rec.Body.String())
	}
	var stsResp struct {
		AccessToken  string `json:"access_token"`
		VirtualKeyID string `json:"virtual_key_id"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &stsResp)
	if !strings.HasPrefix(stsResp.AccessToken, "wst_tp_") || stsResp.VirtualKeyID == "" {
		t.Fatalf("STS response = %+v", stsResp)
	}
	// Ephemeral VK row exists and is snapshot-visible.
	var vkState string
	if err := h.st.RawDB().QueryRowContext(context.Background(), `SELECT state FROM virtual_keys WHERE id = ?`, stsResp.VirtualKeyID).Scan(&vkState); err != nil || vkState != "ISSUED_ACTIVE" {
		t.Fatalf("ephemeral VK state = %q err=%v, want ISSUED_ACTIVE", vkState, err)
	}
	if err := h.snapshots.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := h.snapshots.Current().LookupVirtualKey(stsResp.AccessToken); !ok {
		t.Fatal("wst token not resolvable via snapshot after refresh")
	}
	// Suspend policy -> ephemeral row revoked + VerifyWST revoked.
	rec = h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/wif/trust-policies/"+pol.ID, cookie, boot.CSRFToken, fmt.Sprintf(`"v%d"`, pol.Version), map[string]any{"enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("suspend policy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := h.st.RawDB().QueryRowContext(context.Background(), `SELECT state FROM virtual_keys WHERE id = ?`, stsResp.VirtualKeyID).Scan(&vkState); err != nil || vkState != "REVOKED" {
		t.Fatalf("ephemeral VK state after suspension = %q err=%v, want REVOKED", vkState, err)
	}
	if _, err := wifSvc.VerifyWST(context.Background(), stsResp.AccessToken); err == nil {
		t.Fatal("VerifyWST after suspension accepted, want revoked")
	}
	// WIF token must not authenticate on admin plane.
	rec = h.doBearer(t, http.MethodGet, "/admin/v1/identity-providers", stsResp.AccessToken, "", nil)
	if rec.Code == http.StatusOK {
		t.Fatalf("wst accepted on admin plane: %d", rec.Code)
	}
}

func TestFederationPolicyValidateAndReset(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed Policy Org", "fed-pol-proj")

	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/policies/validate", cookie, boot.CSRFToken, "", map[string]any{
		"expression": `target.region == "EU" && principal.mfa_verified`,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("validate status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doAuthedCookie(t, http.MethodPost, "/admin/v1/policies/validate", cookie, boot.CSRFToken, "", map[string]any{
		"expression": "request.nonexistent_field == \"x\"",
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_policy_expression") {
		t.Fatalf("validate-bad status=%d body=%s, want 422 invalid_policy_expression", rec.Code, rec.Body.String())
	}
	// reset-to-parent: create ORG ABAC policy via PUT then DELETE it.
	polID := idgen.MustNew(idgen.PrefixPolicy)
	rec = h.doAuthedCookie(t, http.MethodPut, "/admin/v1/policies/"+polID, cookie, boot.CSRFToken, `"v1"`, map[string]any{
		"scope_tier":  "ORGANIZATION",
		"scope_id":    boot.OrgID,
		"policy_type": "ABAC_EXPRESSION",
		"abac_rules": []map[string]any{
			{"effect": "FORBID", "when": `target.region != "EU"`},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT ABAC policy status=%d body=%s", rec.Code, rec.Body.String())
	}
	var doc policyDocumentDTO
	mustDecodeJSON(t, rec.Body.Bytes(), &doc)
	if doc.ID == "" || len(doc.AbacRules) != 1 {
		t.Fatalf("created policy doc = %+v", doc)
	}
	rec = h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/policies/"+doc.ID, cookie, boot.CSRFToken, fmt.Sprintf(`"v%d"`, doc.Version), nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("reset-to-parent status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.doAuthedCookie(t, http.MethodGet, "/admin/v1/policies/"+doc.ID, cookie, boot.CSRFToken, "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get-after-reset status=%d, want 404", rec.Code)
	}
}

// TestFederationRejectsPlainHTTPURLs pins SA-01: public http federation
// URLs are rejected at create; loopback http remains allowed.
func TestFederationRejectsPlainHTTPURLs(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed URL Org", "fed-url-proj")
	create := func(body map[string]any) *httptest.ResponseRecorder {
		return h.doAuthedCookie(t, http.MethodPost, "/admin/v1/identity-providers", cookie, boot.CSRFToken, "", body)
	}
	rec := create(map[string]any{
		"protocol_kind": "SAML_2_0", "slug": "plain-http", "display_name": "Plain",
		"issuer_url": "http://idp.example.com/entity", "sso_url": "https://idp.example.com/sso",
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "https") {
		t.Fatalf("plain-http issuer status=%d body=%s, want 400 https required", rec.Code, rec.Body.String())
	}
	rec = create(map[string]any{
		"protocol_kind": "SAML_2_0", "slug": "plain-meta", "display_name": "Plain Meta",
		"issuer_url": "https://idp.example.com/entity", "sso_url": "https://idp.example.com/sso",
		"metadata_url": "http://metadata.example.com/meta.xml",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("plain-http metadata status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	rec = create(map[string]any{
		"protocol_kind": "SAML_2_0", "slug": "loopback", "display_name": "Loopback",
		"issuer_url": "http://127.0.0.1:18080/entity", "sso_url": "http://localhost:18080/sso",
		"metadata_url": "http://127.0.0.1:18080/metadata.xml",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("loopback create status=%d body=%s, want 201", rec.Code, rec.Body.String())
	}
}

// TestFederationSAMLLoginRequiresPins pins SA-01: with no pinned
// fingerprints, SAML login fails closed instead of trusting live metadata.
func TestFederationSAMLLoginRequiresPins(t *testing.T) {
	h := newAdminTestHarness(t)
	boot, cookie := fedBootstrap(t, h, "Fed Pin Org", "fed-pin-proj")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "fake-idp"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/metadata.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example.com/entity"><md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"><md:KeyDescriptor use="signing"><ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><ds:X509Data><ds:X509Certificate>%s</ds:X509Certificate></ds:X509Data></ds:KeyInfo></md:KeyDescriptor><md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="https://idp.example.com/sso"/></md:IDPSSODescriptor></md:EntityDescriptor>`, base64.StdEncoding.EncodeToString(der))
	})
	metaSrv := httptest.NewServer(mux)
	t.Cleanup(metaSrv.Close)
	mu, _ := url.Parse(metaSrv.URL)
	h.srv.federationEgressPolicy = &egress.Policy{AllowedHosts: []string{mu.Host}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false}
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/identity-providers", cookie, boot.CSRFToken, "", map[string]any{
		"protocol_kind": "SAML_2_0", "slug": "nopins", "display_name": "No Pins",
		"issuer_url": "https://idp.example.com/entity", "sso_url": "https://idp.example.com/sso",
		"metadata_url": metaSrv.URL + "/metadata.xml",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	orgSlug := fedOrgSlug(t, h, boot.OrgID)
	rec = h.doPublic(t, http.MethodGet, "/admin/v1/auth/saml/"+orgSlug+"/nopins/login", nil)
	if rec.Code == http.StatusFound {
		t.Fatalf("unpinned SAML login redirected to IdP (status=%d loc=%q), want fail-closed denial", rec.Code, rec.Result().Header.Get("Location"))
	}
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "saml_not_configured") {
		t.Fatalf("unpinned SAML login status=%d body=%s, want 503 saml_not_configured fail-closed", rec.Code, rec.Body.String())
	}
}
