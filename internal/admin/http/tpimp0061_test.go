// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TP-IMP-0061 AC-012-01/02/03 + AC-013-02/03 admin-plane behavior:
// blind two-phase probing, ambient WIF denial, Cookie write rejection,
// unpaired mTLS rejection, and zero secret echo on failed probes.
func TestTPIMP0061TwoPhaseProbeAndWriteGuards(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP61 Org", "tp61-proj")

	const apiKeyCanary = "sk-tp61-echo-canary-12345"
	var upstreamHits int
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			// Echo the inbound Authorization header (and bare key) inside a
			// 401 body: the probe verdict must contain zero secret substrings.
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key ` + apiKeyCanary + ` via ` + r.Header.Get("Authorization") + `","code":"invalid_api_key"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"llama3"}]}`))
	}))
	defer probeSrv.Close()
	probeURL, _ := url.Parse(probeSrv.URL)
	adpID := seedLocalOpenAIAdapter(t, h, probeURL.Hostname())

	create := func(body map[string]any) *httptest.ResponseRecorder {
		return h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", body)
	}
	baseBody := map[string]any{
		"name":             "tp61-conn",
		"adapter_id":       adpID,
		"billing_mode":     "SELF_HOSTED_INFRA",
		"endpoint_url":     probeSrv.URL,
		"data_region":      "ON_PREM",
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
	}

	// AC-013-03: Cookie material in config is rejected at write time (400).
	cookieBody := map[string]any{}
	for k, v := range baseBody {
		cookieBody[k] = v
	}
	cookieBody["config"] = map[string]any{"headers": map[string]any{"Cookie": "session=abc"}}
	recCookie := create(cookieBody)
	if recCookie.Code != http.StatusBadRequest || !strings.Contains(recCookie.Body.String(), "Cookie") {
		t.Fatalf("expected 400 Cookie write rejection, got %d body=%s", recCookie.Code, recCookie.Body.String())
	}

	// AC-013-02: ambient pod role binding without operator allowlist -> 403.
	ambientBody := map[string]any{}
	for k, v := range baseBody {
		ambientBody[k] = v
	}
	ambientBody["auth_mode"] = "WORKLOAD_IDENTITY"
	ambientBody["config"] = map[string]any{"role_arn": "arn:aws:iam::999988887777:role/pod-ambient"}
	recAmbient := create(ambientBody)
	if recAmbient.Code != http.StatusForbidden || !strings.Contains(recAmbient.Body.String(), "ambient_wif_not_allowlisted") {
		t.Fatalf("expected 403 ambient_wif_not_allowlisted, got %d body=%s", recAmbient.Code, recAmbient.Body.String())
	}

	// Valid connection with a real API-key secret for the echo probe.
	recSecret := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":         "tp61-key",
		"secret_kind":  "API_KEY",
		"secret_value": apiKeyCanary,
	})
	if recSecret.Code != http.StatusCreated && recSecret.Code != http.StatusOK {
		t.Fatalf("create secret expected 200/201, got %d body=%s", recSecret.Code, recSecret.Body.String())
	}
	var secretDTO secretMetadataDTO
	mustDecodeJSON(t, recSecret.Body.Bytes(), &secretDTO)
	if secretDTO.CredentialID == "" {
		t.Fatalf("secret response missing credential_id: %s", recSecret.Body.String())
	}

	connBody := map[string]any{}
	for k, v := range baseBody {
		connBody[k] = v
	}
	connBody["secret_bindings"] = map[string]any{"/api_key": secretDTO.CredentialID}
	// Catalog slot names are bare ("api_key"); the map key above is replaced below.
	connBody["secret_bindings"] = map[string]any{"api_key": secretDTO.CredentialID}
	recConn := create(connBody)
	if recConn.Code != http.StatusCreated {
		t.Fatalf("create connection expected 201, got %d body=%s", recConn.Code, recConn.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, recConn.Body.Bytes(), &conn)

	// Phase 1: reachability only — zero upstream hits, zero secrets.
	hitsBefore := upstreamHits
	recPhase1 := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", map[string]any{"phase": "reachability"})
	if recPhase1.Code != http.StatusOK {
		t.Fatalf("phase1 expected 200, got %d body=%s", recPhase1.Code, recPhase1.Body.String())
	}
	var phase1 connectionTestResponseDTO
	mustDecodeJSON(t, recPhase1.Body.Bytes(), &phase1)
	if !phase1.Valid || phase1.Phase != "reachability" {
		t.Fatalf("expected valid reachability verdict, got %+v", phase1)
	}
	if upstreamHits != hitsBefore {
		t.Fatalf("phase 1 must not hit upstream, hits %d -> %d", hitsBefore, upstreamHits)
	}
	if strings.Contains(recPhase1.Body.String(), apiKeyCanary) {
		t.Fatalf("phase 1 leaked secret: %s", recPhase1.Body.String())
	}

	// Bogus phase is rejected.
	recBogus := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", map[string]any{"phase": "bogus"})
	if recBogus.Code != http.StatusBadRequest {
		t.Fatalf("bogus phase expected 400, got %d body=%s", recBogus.Code, recBogus.Body.String())
	}

	// Full probe against the echoing upstream: HTTP 200 valid:false with a
	// canonical failure code and zero secret substrings anywhere (AC-012-01).
	recFull := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections/"+conn.ID+"/test", ownerCookie, boot.CSRFToken, "", nil)
	if recFull.Code != http.StatusOK {
		t.Fatalf("full probe expected 200 verdict, got %d body=%s", recFull.Code, recFull.Body.String())
	}
	if strings.Contains(recFull.Body.String(), apiKeyCanary) {
		t.Fatalf("probe response leaked secret: %s", recFull.Body.String())
	}
	var full connectionTestResponseDTO
	mustDecodeJSON(t, recFull.Body.Bytes(), &full)
	if full.Valid {
		t.Fatalf("expected valid:false against 401 upstream, got %+v", full)
	}
	if full.Phase != "complete" {
		t.Fatalf("expected complete phase, got %+v", full)
	}
	if full.FailureCode == nil || *full.FailureCode != "AUTH_INVALID_401" {
		fc := "<nil>"
		if full.FailureCode != nil {
			fc = *full.FailureCode
		}
		t.Fatalf("expected canonical AUTH_INVALID_401, got %q body=%s", fc, recFull.Body.String())
	}
}

// AC-013-03: unpaired mTLS material is rejected at secret write time (400).
func TestTPIMP0061MTLSUnpairedRejectedAtWrite(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP61 MTLS Org", "tp61-mtls-proj")

	// Garbage payload.
	recBad := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":         "bad-mtls",
		"secret_kind":  "MTLS_CLIENT_CERT",
		"secret_value": "not-a-pem-bundle",
	})
	if recBad.Code != http.StatusBadRequest || !strings.Contains(recBad.Body.String(), "mtls_client_cert_invalid") {
		t.Fatalf("expected 400 mtls_client_cert_invalid, got %d body=%s", recBad.Code, recBad.Body.String())
	}

	// Mismatched cert/key pair.
	certPEM, _ := tpimp0061LeafPEM(t, 11)
	_, otherKeyPEM := tpimp0061LeafPEM(t, 12)
	payload, _ := json.Marshal(map[string]string{
		"certificate_pem": string(certPEM), "private_key_pem": string(otherKeyPEM),
	})
	recMismatch := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":         "mismatch-mtls",
		"secret_kind":  "MTLS_CLIENT_CERT",
		"secret_value": string(payload),
	})
	if recMismatch.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for mismatched pair, got %d body=%s", recMismatch.Code, recMismatch.Body.String())
	}

	// Matching pair is accepted.
	goodCert, goodKey := tpimp0061LeafPEM(t, 13)
	goodPayload, _ := json.Marshal(map[string]string{
		"certificate_pem": string(goodCert), "private_key_pem": string(goodKey),
	})
	recGood := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/secrets", ownerCookie, boot.CSRFToken, "", map[string]any{
		"name":         "good-mtls",
		"secret_kind":  "MTLS_CLIENT_CERT",
		"secret_value": string(goodPayload),
	})
	if recGood.Code != http.StatusCreated && recGood.Code != http.StatusOK {
		t.Fatalf("expected paired mTLS secret accepted, got %d body=%s", recGood.Code, recGood.Body.String())
	}
}

func tpimp0061LeafPEM(t *testing.T, serial int64) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "tp61-mtls"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// M-1 PoC: a connection persisted as API_KEY with an ambient role_arn cannot
// be transitioned to WORKLOAD_IDENTITY via UPDATE; the nested create form is
// likewise rejected. Both must now fail closed.
func TestTPIMP0061AmbientWIFUpdateTransitionPoC(t *testing.T) {
	t.Parallel()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "TP61 WIF Org", "tp61-wif-proj")
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer probeSrv.Close()
	probeURL, _ := url.Parse(probeSrv.URL)
	adpID := seedLocalOpenAIAdapter(t, h, probeURL.Hostname())
	const evilRole = "arn:aws:iam::999988887777:role/pod-ambient"

	baseBody := map[string]any{
		"name":             "tp61-wif-conn",
		"adapter_id":       adpID,
		"billing_mode":     "SELF_HOSTED_INFRA",
		"endpoint_url":     probeSrv.URL,
		"data_region":      "ON_PREM",
		"allow_private_ip": true,
		"allowed_cidrs":    []string{"127.0.0.1/32"},
		"auth_mode":        "API_KEY",
		"config":           map[string]any{"role_arn": evilRole},
	}
	recCreate := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", baseBody)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create as API_KEY expected 201, got %d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var conn providerConnectionDTO
	mustDecodeJSON(t, recCreate.Body.Bytes(), &conn)

	// Transition to WORKLOAD_IDENTITY re-validates stored config -> 403.
	recPatch := h.doAuthedCookie(t, http.MethodPatch, "/admin/v1/connections/"+conn.ID, ownerCookie, boot.CSRFToken, "\"v1\"", map[string]any{
		"auth_mode": "WORKLOAD_IDENTITY",
	})
	if recPatch.Code != http.StatusForbidden || !strings.Contains(recPatch.Body.String(), "ambient_wif_not_allowlisted") {
		t.Fatalf("expected 403 ambient_wif_not_allowlisted on WI transition, got %d body=%s", recPatch.Code, recPatch.Body.String())
	}

	// Nested-form create directly as WORKLOAD_IDENTITY is rejected too.
	nestedBody := map[string]any{}
	for k, v := range baseBody {
		nestedBody[k] = v
	}
	nestedBody["auth_mode"] = "WORKLOAD_IDENTITY"
	nestedBody["config"] = map[string]any{"workload_identity": map[string]any{"role_arn": evilRole}}
	recNested := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/connections", ownerCookie, boot.CSRFToken, "", nestedBody)
	if recNested.Code != http.StatusForbidden || !strings.Contains(recNested.Body.String(), "ambient_wif_not_allowlisted") {
		t.Fatalf("expected 403 ambient_wif_not_allowlisted for nested role, got %d body=%s", recNested.Code, recNested.Body.String())
	}
}

// M-3: upstream-controlled probe failure codes collapse to the closed enum.
func TestTPIMP0061ProbeFailureCodeClosedEnum(t *testing.T) {
	t.Parallel()
	if got := canonicalProbeFailureCode("mtls_injection_mismatch"); got != "MTLS_CLIENT_CERT_MISMATCH" {
		t.Fatalf("mtls mismatch must surface explicitly, got %q", got)
	}
	if got := canonicalProbeFailureCode("upstream_auth_failed"); got != "AUTH_INVALID_401" {
		t.Fatalf("auth mapping lost: %q", got)
	}
	long := strings.Repeat("A", 500)
	if got := canonicalProbeFailureCode(long); got != "UPSTREAM_ERROR" {
		t.Fatalf("long code must collapse to UPSTREAM_ERROR, got %q", got)
	}
	ctrl := "bad\tcode\nwith<script>"
	if got := canonicalProbeFailureCode(ctrl); got != "UPSTREAM_ERROR" {
		t.Fatalf("control-char code must collapse to UPSTREAM_ERROR, got %q", got)
	}
	if got := canonicalProbeFailureCode("totally_new_upstream_code"); got != "UPSTREAM_ERROR" {
		t.Fatalf("unknown well-formed code must collapse to UPSTREAM_ERROR, got %q", got)
	}
	msg := boundSanitizedMessage("hello\x00world\t" + strings.Repeat("x", 500))
	if strings.Contains(msg, "\x00") || strings.Contains(msg, "\t") {
		t.Fatalf("control characters survived boundSanitizedMessage: %q", msg)
	}
	if len([]rune(msg)) > 256 {
		t.Fatalf("sanitized message exceeds bound: %d runes", len([]rune(msg)))
	}
}
