// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Hardened SAML 2.0 response verification (SEC-T04-03, FEAT-061):
// single-assertion XSW defense, enveloped Exclusive-C14N XML-DSig
// verification against pinned IdP certificates only, bearer
// SubjectConfirmation correlation (Recipient + InResponseTo + window),
// Conditions/Audience enforcement, and AssertionID replay cache.
// Every failure wraps ErrSAMLInvalid (HTTP 401 saml_assertion_invalid)
// and fails closed with no raw parser detail leaked to clients.
package saml

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"strings"
	"time"
)

// ErrSAMLInvalid is the canonical 401 saml_assertion_invalid sentinel.
var ErrSAMLInvalid = errors.New("saml: saml_assertion_invalid")

const (
	maxSAMLResponseBytes  = 256 * 1024
	maxSAMLGroups         = 256
	maxSAMLGroupLen       = 256
	c14nExcURI            = "http://www.w3.org/2001/10/xml-exc-c14n#"
	transformEnvelopedURI = "http://www.w3.org/2000/09/xmldsig#enveloped-signature"
	bearerMethodURI       = "urn:oasis:names:tc:SAML:2.0:cm:bearer"
	nowSkewDefault        = 5 * time.Minute
)

// Assertion is a verified SAML assertion projection.
type Assertion struct {
	AssertionID  string
	Issuer       string
	NameID       string
	NameIDFormat string
	SessionIndex string
	AuthnInstant time.Time
	NotOnOrAfter time.Time
	InResponseTo string
	Attributes   map[string][]string
	Groups       []string
}

// VerifyConfig pins the SP-side expectations and trusted IdP certs.
// PinnedCerts must already be filtered by the caller to certificates
// whose SHA-256 fingerprints are pinned for this federation.
type VerifyConfig struct {
	SPEntityID           string
	ACSURL               string
	IssuerEntityID       string // expected Assertion Issuer (may be "" to skip)
	PinnedCerts          []*x509.Certificate
	ExpectedInResponseTo string
	GroupsClaimNames     []string
	ClockSkew            time.Duration
	Now                  func() time.Time
}

var digestAlgorithms = map[string]func() hash.Hash{
	"http://www.w3.org/2001/04/xmlenc#sha256": sha256.New,
	"http://www.w3.org/2001/04/xmlenc#sha384": sha512.New384,
	"http://www.w3.org/2001/04/xmlenc#sha512": sha512.New,
}

var signatureAlgorithms = map[string]struct {
	hash crypto.Hash
	typ  string // rsa | ecdsa
}{
	"http://www.w3.org/2001/04/xmldsig-more#rsa-sha256":   {crypto.SHA256, "rsa"},
	"http://www.w3.org/2001/04/xmldsig-more#rsa-sha384":   {crypto.SHA384, "rsa"},
	"http://www.w3.org/2001/04/xmldsig-more#rsa-sha512":   {crypto.SHA512, "rsa"},
	"http://www.w3.org/2001/04/xmldsig-more#ecdsa-sha256": {crypto.SHA256, "ecdsa"},
	"http://www.w3.org/2001/04/xmldsig-more#ecdsa-sha384": {crypto.SHA384, "ecdsa"},
	"http://www.w3.org/2001/04/xmldsig-more#ecdsa-sha512": {crypto.SHA512, "ecdsa"},
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrSAMLInvalid, fmt.Sprintf(format, args...))
}

// CertFingerprintSHA256 renders the pinned-cert fingerprint form
// (lowercase hex of DER SHA-256) stored in idp_federations.
func CertFingerprintSHA256(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.Raw)
	return fmt.Sprintf("%x", h)
}

// FingerprintPinnedCerts filters certs to those with pinned fingerprints.
func FingerprintPinnedCerts(certs []*x509.Certificate, pinnedHex []string) []*x509.Certificate {
	if len(pinnedHex) == 0 {
		return nil
	}
	set := map[string]bool{}
	for _, p := range pinnedHex {
		set[strings.ToLower(strings.TrimSpace(p))] = true
	}
	var out []*x509.Certificate
	for _, c := range certs {
		if set[CertFingerprintSHA256(c)] {
			out = append(out, c)
		}
	}
	return out
}

// VerifyResponseXML verifies a decoded SAML Response document.
func VerifyResponseXML(xmlBytes []byte, cfg VerifyConfig) (*Assertion, error) {
	if len(xmlBytes) > maxSAMLResponseBytes {
		return nil, invalidf("response exceeds 256KiB bound")
	}
	if len(cfg.PinnedCerts) == 0 {
		return nil, invalidf("no pinned IdP signing certificates configured")
	}
	root, err := parseXMLDocument(xmlBytes)
	if err != nil {
		return nil, invalidf("malformed response document")
	}
	if root.local != "Response" || root.nsURI != nsSAMLProtocol {
		return nil, invalidf("document root is not a SAML Response")
	}
	assertions := root.elementsByLocal("Assertion", nsSAMLAssertion)
	if len(assertions) != 1 {
		return nil, invalidf("response must contain exactly one assertion")
	}
	assertion := assertions[0]
	if assertion.parent != root {
		return nil, invalidf("assertion is not a direct Response child")
	}
	// XSW defenses: no second signature anywhere, no Advice smuggling,
	// no encrypted assertions.
	allSigs := root.elementsByLocal("Signature", nsXMLDSig)
	if len(allSigs) != 1 {
		return nil, invalidf("response must contain exactly one ds:Signature")
	}
	if len(root.elementsByLocal("EncryptedAssertion", nsSAMLAssertion)) > 0 {
		return nil, invalidf("encrypted assertions are not accepted")
	}
	for _, advice := range root.elementsByLocal("Advice", nsSAMLAssertion) {
		if len(advice.elementsByLocal("Assertion", nsSAMLAssertion)) > 0 ||
			len(advice.elementsByLocal("Signature", nsXMLDSig)) > 0 ||
			len(advice.elementsByLocal("EncryptedAssertion", nsSAMLAssertion)) > 0 {
			return nil, invalidf("assertion advice smuggling rejected")
		}
	}
	sig := allSigs[0]
	if sig.parent != assertion {
		return nil, invalidf("signature is not an assertion child")
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn()
	skew := cfg.ClockSkew
	if skew <= 0 {
		skew = nowSkewDefault
	}
	assertionID, _ := assertion.attr("ID")
	if assertionID == "" {
		return nil, invalidf("assertion missing ID")
	}
	if err := verifyAssertionSignature(assertion, sig, assertionID, cfg.PinnedCerts); err != nil {
		return nil, err
	}
	return extractAssertion(assertion, cfg, now, skew)
}

func verifyAssertionSignature(assertion, sig *xmlNode, assertionID string, pinned []*x509.Certificate) error {
	signedInfos := sig.elementsByLocal("SignedInfo", nsXMLDSig)
	if len(signedInfos) != 1 || signedInfos[0].parent != sig {
		return invalidf("signature must contain exactly one SignedInfo")
	}
	signedInfo := signedInfos[0]
	cm := signedInfo.elementsByLocal("CanonicalizationMethod", nsXMLDSig)
	if len(cm) != 1 {
		return invalidf("SignedInfo must contain exactly one CanonicalizationMethod")
	}
	if v, _ := cm[0].attr("Algorithm"); v != c14nExcURI {
		return invalidf("unsupported CanonicalizationMethod (exclusive C14N required)")
	}
	refs := signedInfo.elementsByLocal("Reference", nsXMLDSig)
	if len(refs) != 1 {
		return invalidf("SignedInfo must contain exactly one Reference")
	}
	ref := refs[0]
	if uri, _ := ref.attr("URI"); uri != "#"+assertionID {
		return invalidf("reference URI does not target the assertion")
	}
	transforms := ref.elementsByLocal("Transform", nsXMLDSig)
	if len(transforms) != 2 {
		return invalidf("reference must use exactly the enveloped + exclusive-C14N transforms")
	}
	t0, _ := transforms[0].attr("Algorithm")
	t1, _ := transforms[1].attr("Algorithm")
	if t0 != transformEnvelopedURI || t1 != c14nExcURI {
		return invalidf("unsupported transform set")
	}
	digestMethod := ref.elementsByLocal("DigestMethod", nsXMLDSig)
	digestValues := ref.elementsByLocal("DigestValue", nsXMLDSig)
	if len(digestMethod) != 1 || len(digestValues) != 1 {
		return invalidf("reference must contain exactly one DigestMethod and DigestValue")
	}
	algURI, _ := digestMethod[0].attr("Algorithm")
	hashFn, ok := digestAlgorithms[algURI]
	if !ok {
		return invalidf("unsupported digest algorithm")
	}
	expectedDigest, err := base64.StdEncoding.DecodeString(strings.TrimSpace(digestValues[0].textContent()))
	if err != nil {
		return invalidf("invalid DigestValue encoding")
	}
	canonicalAssertion := canonicalize(assertion, nsContextFor(assertion), true)
	h := hashFn()
	h.Write(canonicalAssertion)
	if subtle.ConstantTimeCompare(h.Sum(nil), expectedDigest) != 1 {
		return invalidf("assertion digest mismatch")
	}
	sigMethods := signedInfo.elementsByLocal("SignatureMethod", nsXMLDSig)
	sigValues := sig.elementsByLocal("SignatureValue", nsXMLDSig)
	if len(sigMethods) != 1 || len(sigValues) != 1 {
		return invalidf("signature must contain exactly one SignatureMethod and SignatureValue")
	}
	sigAlgURI, _ := sigMethods[0].attr("Algorithm")
	sigAlg, ok := signatureAlgorithms[sigAlgURI]
	if !ok {
		return invalidf("unsupported signature algorithm")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(sigValues[0].textContent()), ""))
	if err != nil {
		return invalidf("invalid SignatureValue encoding")
	}
	canonicalSignedInfo := canonicalize(signedInfo, nsContextFor(signedInfo), false)
	digest := hashDigest(sigAlg.hash, canonicalSignedInfo)
	// Any KeyInfo present must match a pinned cert exactly; a present but
	// unpinned KeyInfo certificate is an explicit rejection (never a
	// silent fall-through to trying every pinned cert).
	if cert, reject := pinnedCertFromKeyInfo(sig, pinned); reject {
		return invalidf("KeyInfo certificate is not pinned for this federation")
	} else if cert != nil {
		return verifyWithCert(cert, sigAlg.typ, sigAlg.hash, digest, sigBytes)
	}
	for _, cert := range pinned {
		if verifyWithCert(cert, sigAlg.typ, sigAlg.hash, digest, sigBytes) == nil {
			return nil
		}
	}
	return invalidf("signature verification failed against pinned certificates")
}

func hashDigest(h crypto.Hash, data []byte) []byte {
	var hh hash.Hash
	switch h {
	case crypto.SHA256:
		sum := sha256.Sum256(data)
		return sum[:]
	case crypto.SHA384:
		sum := sha512.Sum384(data)
		return sum[:]
	case crypto.SHA512:
		sum := sha512.Sum512(data)
		return sum[:]
	}
	hh.Write(data)
	return hh.Sum(nil)
}

func verifyWithCert(cert *x509.Certificate, typ string, h crypto.Hash, digest, sig []byte) error {
	switch pub := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		if typ != "rsa" {
			return invalidf("key/algorithm type mismatch")
		}
		if err := rsa.VerifyPKCS1v15(pub, h, digest, sig); err != nil {
			return invalidf("RSA signature invalid")
		}
		return nil
	case *ecdsa.PublicKey:
		if typ != "ecdsa" {
			return invalidf("key/algorithm type mismatch")
		}
		if !ecdsa.VerifyASN1(pub, digest, sig) {
			return invalidf("ECDSA signature invalid")
		}
		return nil
	case ed25519.PublicKey:
		return invalidf("EdDSA signature method not accepted")
	default:
		return invalidf("unsupported pinned key type")
	}
}

// pinnedCertFromKeyInfo returns the pinned cert byte-identical to the
// first KeyInfo X509Certificate. The second result is true when a KeyInfo
// certificate is present but unpinned/undecodable (explicit rejection).
// (nil, false) means no KeyInfo certificate was presented; the caller may
// then try each pinned cert directly.
func pinnedCertFromKeyInfo(sig *xmlNode, pinned []*x509.Certificate) (*x509.Certificate, bool) {
	for _, xc := range sig.elementsByLocal("X509Certificate", nsXMLDSig) {
		b64 := strings.Join(strings.Fields(xc.textContent()), "")
		der, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, true
		}
		for _, cert := range pinned {
			if subtle.ConstantTimeCompare(cert.Raw, der) == 1 {
				return cert, false
			}
		}
		return nil, true
	}
	return nil, false
}
