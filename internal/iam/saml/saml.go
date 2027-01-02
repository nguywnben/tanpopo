// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// SAML 2.0 Service Provider service: AuthnRequest generation with
// single-use InResponseTo state correlation (Login CSRF defense),
// ACS verification, replay cache, and SP metadata publication.
// Pending states are bounded in-memory records (10m TTL, single-use),
// mirroring the OIDC provider precedent; assertion replay cache is
// likewise bounded and fail-closed when saturated with live entries.
package saml

import (
	"compress/flate"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultStateTTL   = 10 * time.Minute
	maxPendingStates  = 4096
	maxReplayEntries  = 100000
	httpPostBinding   = "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST"
	httpRedirectBind  = "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect"
	nameIDEmailFormat = "urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"
	nameIDPersistent  = "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent"
)

// Config configures a tenant-namespaced SAML SP.
type Config struct {
	SPEntityID       string
	ACSURL           string
	SSOURL           string // IdP SSO endpoint (HTTP-Redirect)
	IssuerEntityID   string
	PinnedCerts      []*x509.Certificate
	SPCertDER        []byte // optional SP signing cert for metadata (unsigned AuthnRequests)
	GroupsClaimNames []string
	StateTTL         time.Duration
	Now              func() time.Time
}

type pendingState struct {
	expiresAt  time.Time
	relayState string
}

// Service is a SAML SP for one federation.
type Service struct {
	cfg      Config
	now      func() time.Time
	stateMu  sync.Mutex
	states   map[string]pendingState
	replayMu sync.Mutex
	replay   map[string]time.Time
}

// NewService validates SP configuration fail-closed.
func NewService(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.SPEntityID) == "" || strings.TrimSpace(cfg.ACSURL) == "" || strings.TrimSpace(cfg.SSOURL) == "" {
		return nil, fmt.Errorf("%w: sp entity ID, ACS URL and SSO URL are required", ErrSAMLInvalid)
	}
	if _, err := url.Parse(cfg.ACSURL); err != nil {
		return nil, fmt.Errorf("%w: invalid ACS URL", ErrSAMLInvalid)
	}
	if _, err := url.Parse(cfg.SSOURL); err != nil {
		return nil, fmt.Errorf("%w: invalid SSO URL", ErrSAMLInvalid)
	}
	if cfg.StateTTL <= 0 {
		cfg.StateTTL = defaultStateTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Service{cfg: cfg, now: nowFn, states: map[string]pendingState{}, replay: map[string]time.Time{}}, nil
}

func randomHexID(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// BeginAuthn creates a single-use pending login keyed by the AuthnRequest
// ID (the value a conforming IdP echoes in SubjectConfirmationData
// InResponseTo) plus a separate RelayState cookie correlation value.
// The caller sets the __Host-tanpopo_saml_state cookie to the returned
// RelayState; the request ID never leaves this service except inside the
// AuthnRequest XML itself.
func (s *Service) BeginAuthn() (redirectURL, requestID, relayState string, err error) {
	id, err := randomHexID("_")
	if err != nil {
		return "", "", "", err
	}
	relayState, err = randomHexID("")
	if err != nil {
		return "", "", "", err
	}
	now := s.now()
	s.stateMu.Lock()
	s.purgeStatesLocked(now)
	if len(s.states) >= maxPendingStates {
		s.stateMu.Unlock()
		return "", "", "", invalidf("too many concurrent SAML login attempts")
	}
	s.states[id] = pendingState{expiresAt: now.Add(s.cfg.StateTTL), relayState: relayState}
	s.stateMu.Unlock()

	req := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?>`+
			`<samlp:AuthnRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="%s" Version="2.0" IssueInstant="%s" Destination="%s" ProtocolBinding="%s" AssertionConsumerServiceURL="%s">`+
			`<saml:Issuer xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion">%s</saml:Issuer>`+
			`<samlp:NameIDPolicy Format="%s" AllowCreate="true"/>`+
			`</samlp:AuthnRequest>`,
		xmlEscapeAttr(id), now.UTC().Format(time.RFC3339),
		xmlEscapeAttr(s.cfg.SSOURL), httpPostBinding,
		xmlEscapeAttr(s.cfg.ACSURL), xmlEscapeText(s.cfg.SPEntityID),
		nameIDEmailFormat)
	compressed, err := deflateXML([]byte(req))
	if err != nil {
		return "", "", "", err
	}
	u, err := url.Parse(s.cfg.SSOURL)
	if err != nil {
		return "", "", "", err
	}
	q := u.Query()
	q.Set("SAMLRequest", base64.StdEncoding.EncodeToString(compressed))
	q.Set("RelayState", relayState)
	u.RawQuery = q.Encode()
	return u.String(), id, relayState, nil
}

func deflateXML(data []byte) ([]byte, error) {
	var sb strings.Builder
	w, err := flate.NewWriter(&sb, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return []byte(sb.String()), nil
}

func (s *Service) purgeStatesLocked(now time.Time) {
	for k, v := range s.states {
		if now.After(v.expiresAt) {
			delete(s.states, k)
		}
	}
}

// consumeState atomically validates + consumes a pending InResponseTo.
func (s *Service) consumeState(state string) bool {
	if state == "" {
		return false
	}
	now := s.now()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st, ok := s.states[state]
	if !ok {
		return false
	}
	delete(s.states, state)
	return !now.After(st.expiresAt)
}

// peekState returns the pending login for a request ID without consuming
// it (used to correlate the RelayState cookie before consumption).
func (s *Service) peekState(requestID string) (pendingState, bool) {
	if requestID == "" {
		return pendingState{}, false
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st, ok := s.states[requestID]
	if !ok || s.now().After(st.expiresAt) {
		return pendingState{}, false
	}
	return st, true
}

// checkAndMarkReplay records an AssertionID until its expiry. Returns
// false when the ID was already seen or the cache is saturated.
func (s *Service) checkAndMarkReplay(assertionID string, expiry time.Time) bool {
	now := s.now()
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	if exp, seen := s.replay[assertionID]; seen && now.Before(exp) {
		return false
	}
	if len(s.replay) >= maxReplayEntries {
		for k, v := range s.replay {
			if !now.Before(v) {
				delete(s.replay, k)
			}
		}
		if len(s.replay) >= maxReplayEntries {
			return false
		}
	}
	s.replay[assertionID] = expiry
	return true
}

// VerifyACS verifies a base64 SAMLResponse form value. The response's
// InResponseTo must equal the AuthnRequest ID of a pending login whose
// RelayState matches the cookie value presented by the caller. On success
// the pending login is consumed and the AssertionID is recorded in the
// replay cache.
func (s *Service) VerifyACS(samlResponseB64, relayState string) (*Assertion, error) {
	xmlBytes, err := decodeSAMLFormValue(samlResponseB64)
	if err != nil {
		return nil, err
	}
	assertion, err := VerifyResponseXML(xmlBytes, VerifyConfig{
		SPEntityID:       s.cfg.SPEntityID,
		ACSURL:           s.cfg.ACSURL,
		IssuerEntityID:   s.cfg.IssuerEntityID,
		PinnedCerts:      s.cfg.PinnedCerts,
		GroupsClaimNames: s.cfg.GroupsClaimNames,
		Now:              s.now,
	})
	if err != nil {
		return nil, err
	}
	if assertion.InResponseTo == "" {
		return nil, invalidf("missing InResponseTo login correlation")
	}
	pending, ok := s.peekState(assertion.InResponseTo)
	if !ok {
		return nil, invalidf("login state unknown, expired, or already consumed")
	}
	if pending.relayState != relayState {
		return nil, invalidf("RelayState does not match login state")
	}
	if !s.consumeState(assertion.InResponseTo) {
		return nil, invalidf("login state unknown, expired, or already consumed")
	}
	if !s.checkAndMarkReplay(assertion.AssertionID, assertion.NotOnOrAfter) {
		return nil, invalidf("assertion replay detected")
	}
	return assertion, nil
}

func decodeSAMLFormValue(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, invalidf("missing SAMLResponse")
	}
	// Bound the encoded size before decoding (256KiB decoded cap implies
	// ~341KiB encoded; allow slack for whitespace).
	if len(v) > 400*1024 {
		return nil, invalidf("SAMLResponse exceeds size bound")
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		// Tolerate URL-safe alphabet from non-conforming relays.
		raw, err = base64.RawURLEncoding.DecodeString(v)
		if err != nil {
			return nil, invalidf("SAMLResponse is not valid base64")
		}
	}
	if len(raw) > maxSAMLResponseBytes {
		return nil, invalidf("SAMLResponse exceeds 256KiB bound")
	}
	return raw, nil
}

// Metadata renders SP metadata (WantAssertionsSigned=true).
func (s *Service) Metadata() string {
	var certXML string
	if len(s.cfg.SPCertDER) > 0 {
		b64 := xmlEscapeText(base64.StdEncoding.EncodeToString(s.cfg.SPCertDER))
		certXML = `<ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><ds:X509Data><ds:X509Certificate>` + b64 + `</ds:X509Certificate></ds:X509Data></ds:KeyInfo>`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="` + xmlEscapeAttr(s.cfg.SPEntityID) + `">` +
		`<md:SPSSODescriptor AuthnRequestsSigned="false" WantAssertionsSigned="true" protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">` +
		certXML +
		`<md:NameIDFormat>` + nameIDEmailFormat + `</md:NameIDFormat>` +
		`<md:NameIDFormat>` + nameIDPersistent + `</md:NameIDFormat>` +
		`<md:AssertionConsumerService Binding="` + httpPostBinding + `" Location="` + xmlEscapeAttr(s.cfg.ACSURL) + `" index="0" isDefault="true"/>` +
		`</md:SPSSODescriptor></md:EntityDescriptor>`
}

func xmlEscapeText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
func xmlEscapeAttr(s string) string { return xmlEscapeText(s) }

// StateCookieHash is exported for handler-side constant-time correlation
// helpers (cookie holds the raw RelayState; compare with subtle).
func StateCookieHash(state string) string {
	h := sha256.Sum256([]byte(state))
	return hex.EncodeToString(h[:])
}

// DefaultGroupsClaimNames are the attribute names treated as group
// membership across common IdPs (Okta, Entra, Google, Keycloak).
func DefaultGroupsClaimNames() []string {
	return []string{
		"groups",
		"http://schemas.microsoft.com/ws/2008/06/identity/claims/groups",
		"http://schemas.xmlsoap.org/claims/Group",
		"urn:oid:1.3.6.1.4.1.5923.1.1.1.1",
	}
}
