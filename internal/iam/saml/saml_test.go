// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package saml

import (
	"compress/flate"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	testSPEntity = "tanpopo-sp"
	testACSURL   = "https://tanpopo.example.com/admin/v1/auth/saml/org1/idp1/acs"
	testIssuer   = "https://idp.example.com/entity"
	testSSOURL   = "https://idp.example.com/sso"
)

func testCert(t *testing.T, key *rsa.PrivateKey) *x509.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-idp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

type respOpts struct {
	audience    string
	recipient   string
	issuer      string
	nameID      string
	state       string
	notAfter    string
	extraAssert string
}

func buildSignedResponse(t *testing.T, key *rsa.PrivateKey, o respOpts) string {
	t.Helper()
	if o.audience == "" {
		o.audience = testSPEntity
	}
	if o.recipient == "" {
		o.recipient = testACSURL
	}
	if o.issuer == "" {
		o.issuer = testIssuer
	}
	if o.nameID == "" {
		o.nameID = "user@example.com"
	}
	if o.notAfter == "" {
		o.notAfter = time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339)
	}
	assertion := `<saml:Assertion xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion" ID="_assert1" Version="2.0" IssueInstant="` +
		time.Now().UTC().Format(time.RFC3339) + `">` +
		`<saml:Issuer>` + o.issuer + `</saml:Issuer>` +
		`<ds:Signature xmlns:ds="http://www.w3.org/2000/09/xmldsig#">` +
		`<ds:SignedInfo>` +
		`<ds:CanonicalizationMethod Algorithm="http://www.w3.org/2001/10/xml-exc-c14n#"/>` +
		`<ds:SignatureMethod Algorithm="http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"/>` +
		`<ds:Reference URI="#_assert1">` +
		`<ds:Transforms>` +
		`<ds:Transform Algorithm="http://www.w3.org/2000/09/xmldsig#enveloped-signature"/>` +
		`<ds:Transform Algorithm="http://www.w3.org/2001/10/xml-exc-c14n#"/>` +
		`</ds:Transforms>` +
		`<ds:DigestMethod Algorithm="http://www.w3.org/2001/04/xmlenc#sha256"/>` +
		`<ds:DigestValue>__DIGEST__</ds:DigestValue>` +
		`</ds:Reference></ds:SignedInfo>` +
		`<ds:SignatureValue>__SIG__</ds:SignatureValue>` +
		`</ds:Signature>` +
		`<saml:Subject><saml:NameID Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress">` + o.nameID + `</saml:NameID>` +
		`<saml:SubjectConfirmation Method="urn:oasis:names:tc:SAML:2.0:cm:bearer">` +
		`<saml:SubjectConfirmationData InResponseTo="` + o.state + `" Recipient="` + o.recipient + `" NotOnOrAfter="` + o.notAfter + `"/>` +
		`</saml:SubjectConfirmation></saml:Subject>` +
		`<saml:Conditions NotBefore="` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + `" NotOnOrAfter="` + o.notAfter + `">` +
		`<saml:AudienceRestriction><saml:Audience>` + o.audience + `</saml:Audience></saml:AudienceRestriction></saml:Conditions>` +
		`<saml:AuthnStatement AuthnInstant="` + time.Now().UTC().Format(time.RFC3339) + `" SessionIndex="_sess1">` +
		`<saml:AuthnContext><saml:AuthnContextClassRef>urn:oasis:names:tc:SAML:2.0:ac:classes:Password</saml:AuthnContextClassRef></saml:AuthnContext></saml:AuthnStatement>` +
		`<saml:AttributeStatement>` +
		`<saml:Attribute Name="groups"><saml:AttributeValue>eng</saml:AttributeValue><saml:AttributeValue>bu-eu-fraud</saml:AttributeValue></saml:Attribute>` +
		`</saml:AttributeStatement>` +
		`</saml:Assertion>`
	doc := `<samlp:Response xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="_resp1" Version="2.0" IssueInstant="` +
		time.Now().UTC().Format(time.RFC3339) + `">` + assertion + o.extraAssert + `</samlp:Response>`
	// Digest over assertion-minus-signature.
	root, err := parseXMLDocument([]byte(doc))
	if err != nil {
		t.Fatalf("parse unsigned fixture: %v", err)
	}
	as := root.elementsByLocal("Assertion", nsSAMLAssertion)[0]
	canon := canonicalize(as, nsContextFor(as), true)
	sum := sha256.Sum256(canon)
	doc = strings.Replace(doc, "__DIGEST__", base64.StdEncoding.EncodeToString(sum[:]), 1)
	// Signature over SignedInfo.
	root2, err := parseXMLDocument([]byte(doc))
	if err != nil {
		t.Fatalf("parse digest fixture: %v", err)
	}
	si := root2.elementsByLocal("SignedInfo", nsXMLDSig)[0]
	canonSI := canonicalize(si, nsContextFor(si), false)
	digest := sha256.Sum256(canonSI)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, 5, digest[:]) // crypto.SHA256 == 5
	if err != nil {
		t.Fatal(err)
	}
	doc = strings.Replace(doc, "__SIG__", base64.StdEncoding.EncodeToString(sig), 1)
	return doc
}

func newTestService(t *testing.T, key *rsa.PrivateKey) (*Service, *x509.Certificate) {
	t.Helper()
	cert := testCert(t, key)
	svc, err := NewService(Config{
		SPEntityID: testSPEntity, ACSURL: testACSURL, SSOURL: testSSOURL,
		IssuerEntityID: testIssuer, PinnedCerts: []*x509.Certificate{cert},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, cert
}

func TestSAMLHappyPathAndReplay(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	svc, _ := newTestService(t, key)
	_, reqID, state, err := svc.BeginAuthn()
	if err != nil {
		t.Fatal(err)
	}
	if reqID == state || reqID == "" {
		t.Fatalf("request ID must differ from RelayState: reqID=%q relay=%q", reqID, state)
	}
	// Conforming IdP: InResponseTo echoes the AuthnRequest ID, RelayState
	// is a separate form field (cookie correlation value here).
	doc := buildSignedResponse(t, key, respOpts{state: reqID})
	b64 := base64.StdEncoding.EncodeToString([]byte(doc))
	assertion, err := svc.VerifyACS(b64, state)
	if err != nil {
		t.Fatalf("VerifyACS: %v", err)
	}
	if assertion.NameID != "user@example.com" || len(assertion.Groups) != 2 {
		t.Fatalf("assertion = %+v", assertion)
	}
	// Replay: state consumed + AssertionID recorded.
	if _, err := svc.VerifyACS(b64, state); err == nil {
		t.Fatal("replayed ACS accepted, want rejection")
	}
}

func TestSAMLBeginAuthnRedirectDecodable(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	svc, _ := newTestService(t, key)
	redirect, _, state, err := svc.BeginAuthn()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(redirect, "SAMLRequest=") || !strings.Contains(redirect, "RelayState="+state) {
		t.Fatalf("redirect = %s", redirect)
	}
	u, _ := parseURL(redirect)
	raw, _ := base64.StdEncoding.DecodeString(u)
	r := flate.NewReader(strings.NewReader(string(raw)))
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "AuthnRequest") || !strings.Contains(string(out), testSPEntity) {
		t.Fatalf("authn request = %s", out)
	}
}

func parseURL(s string) (string, error) {
	// Extract SAMLRequest query value without net/url import cycle noise.
	i := strings.Index(s, "SAMLRequest=")
	rest := s[i+len("SAMLRequest="):]
	if j := strings.Index(rest, "&"); j >= 0 {
		rest = rest[:j]
	}
	// Query escapes '+' as %2B etc; decode percent minimally for '+'/'/'/'='.
	rest = strings.ReplaceAll(rest, "%2B", "+")
	rest = strings.ReplaceAll(rest, "%2F", "/")
	rest = strings.ReplaceAll(rest, "%3D", "=")
	return rest, nil
}

func TestSAMLRejectsAttacks(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	cases := []struct {
		name   string
		mutate func(doc string) (respOpts, string)
	}{
		{"tampered nameid", func(doc string) (respOpts, string) {
			return respOpts{}, strings.Replace(doc, "user@example.com", "admin@example.com", 1)
		}},
		{"doctype", func(doc string) (respOpts, string) {
			return respOpts{}, `<!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]>` + doc
		}},
		{"comment injection", func(doc string) (respOpts, string) {
			return respOpts{}, strings.Replace(doc, "user@example.com", "user<!--x-->@example.com", 1)
		}},
		{"wrong audience", func(doc string) (respOpts, string) {
			return respOpts{audience: "evil-sp"}, doc
		}},
		{"wrong recipient", func(doc string) (respOpts, string) {
			return respOpts{recipient: "https://evil.example.com/acs"}, doc
		}},
		{"wrong issuer", func(doc string) (respOpts, string) {
			return respOpts{issuer: "https://evil.example.com"}, doc
		}},
		{"expired", func(doc string) (respOpts, string) {
			return respOpts{notAfter: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, doc
		}},
		{"second assertion XSW", func(doc string) (respOpts, string) {
			extra := `<saml:Assertion xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion" ID="_evil" Version="2.0"><saml:Issuer>x</saml:Issuer></saml:Assertion>`
			return respOpts{extraAssert: extra}, doc
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newTestService(t, key)
			_, reqID, state, _ := svc.BeginAuthn()
			opts, _ := tc.mutate("")
			opts.state = reqID
			doc := buildSignedResponse(t, key, opts)
			_, mutated := tc.mutate(doc)
			if mutated != "" {
				doc = mutated
			}
			b64 := base64.StdEncoding.EncodeToString([]byte(doc))
			if _, err := svc.VerifyACS(b64, state); err == nil {
				t.Fatalf("%s: accepted, want rejection", tc.name)
			}
		})
	}
	// Unpinned signer.
	t.Run("unpinned signer", func(t *testing.T) {
		svc, _ := newTestService(t, key)
		_, reqID, state, _ := svc.BeginAuthn()
		doc := buildSignedResponse(t, otherKey, respOpts{state: reqID})
		b64 := base64.StdEncoding.EncodeToString([]byte(doc))
		if _, err := svc.VerifyACS(b64, state); err == nil {
			t.Fatal("unpinned signer accepted, want rejection")
		}
	})
	// Wrong state (Login CSRF).
	t.Run("wrong state", func(t *testing.T) {
		svc, _ := newTestService(t, key)
		_, reqID, _, _ := svc.BeginAuthn()
		doc := buildSignedResponse(t, key, respOpts{state: reqID})
		b64 := base64.StdEncoding.EncodeToString([]byte(doc))
		if _, err := svc.VerifyACS(b64, "attacker-state"); err == nil {
			t.Fatal("wrong-state ACS accepted, want rejection")
		}
	})
	// Unknown InResponseTo (no pending login for that request ID).
	t.Run("unknown request id", func(t *testing.T) {
		svc, _ := newTestService(t, key)
		_, _, state, _ := svc.BeginAuthn()
		doc := buildSignedResponse(t, key, respOpts{state: "_never-issued"})
		b64 := base64.StdEncoding.EncodeToString([]byte(doc))
		if _, err := svc.VerifyACS(b64, state); err == nil {
			t.Fatal("unknown-InResponseTo ACS accepted, want rejection")
		}
	})
}

func TestSAMLMetadata(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	svc, _ := newTestService(t, key)
	md := svc.Metadata()
	for _, want := range []string{"WantAssertionsSigned=\"true\"", testSPEntity, testACSURL} {
		if !strings.Contains(md, want) {
			t.Errorf("metadata missing %q: %s", want, md)
		}
	}
}

// TestSAMLExternalVector verifies a response signed by an INDEPENDENT
// implementation (Python/minidom exclusive-c14n generator, see
// testdata/external_saml_response.xml provenance) — not by this package's
// own canonicalizer. The vector intentionally carries a &#xD; character
// reference in an attribute value and out-of-order attributes.
func TestSAMLExternalVector(t *testing.T) {
	certPEM, err := os.ReadFile("testdata/external_saml_cert.pem")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("bad cert pem")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	cfg := VerifyConfig{
		SPEntityID:           testSPEntity,
		ACSURL:               testACSURL,
		IssuerEntityID:       testIssuer,
		PinnedCerts:          []*x509.Certificate{cert},
		ExpectedInResponseTo: "_ext-req-1",
		GroupsClaimNames:     []string{"groups"},
	}
	raw, err := os.ReadFile("testdata/external_saml_response.xml")
	if err != nil {
		t.Fatal(err)
	}
	assertion, err := VerifyResponseXML(raw, cfg)
	if err != nil {
		t.Fatalf("external vector rejected: %v", err)
	}
	if assertion.NameID != "user@example.com" {
		t.Fatalf("NameID = %q", assertion.NameID)
	}
	foundCR := false
	for _, g := range assertion.Groups {
		if g == "ops\rlead" {
			foundCR = true
		}
	}
	if !foundCR {
		t.Fatalf("CR character reference not preserved in groups: %q", assertion.Groups)
	}
	tampered := strings.Replace(string(raw), "user@example.com", "attacker@example.com", 1)
	if _, err := VerifyResponseXML([]byte(tampered), cfg); err == nil {
		t.Fatal("tampered external vector accepted, want rejection")
	}
}

// TestSAMLParserDepthAndCR pins the two parser hardening fixes: nesting
// depth bound and CR preservation (&#xD; must not become LF).
func TestSAMLParserDepthAndCR(t *testing.T) {
	deep := strings.Repeat("<a>", 200) + strings.Repeat("</a>", 200)
	if _, err := parseXMLDocument([]byte(deep)); err == nil {
		t.Fatal("200-deep document accepted, want depth rejection")
	}
	root, err := parseXMLDocument([]byte(`<r xmlns:saml="urn:x">a&#xD;b</r>`))
	if err != nil {
		t.Fatal(err)
	}
	if got := root.textContent(); got != "a\rb" {
		t.Fatalf("textContent = %q, want %q (CR preserved)", got, "a\rb")
	}
	if canon := string(canonicalize(root, map[string]string{}, false)); !strings.Contains(canon, "a&#xD;b") {
		t.Fatalf("canonical form = %q, want CR re-escaped as &#xD;", canon)
	}
}
