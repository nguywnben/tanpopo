// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// PAND-179 D-C: production Teams JWKS verifier exercised with a
// real RSA key + JWKS document (no network beyond loopback).

func teamsTestJWKS(t *testing.T, kid string) (*rsa.PrivateKey, *httptest.Server) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	pub := &priv.PublicKey
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(bigEndianBytes(pub.E)),
	}}})
	mux := http.NewServeMux()
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=300")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return priv, srv
}

func bigEndianBytes(e int) []byte {
	out := []byte{}
	for v := e; v > 0; v >>= 8 {
		out = append([]byte{byte(v)}, out...)
	}
	if len(out) == 0 {
		out = []byte{0}
	}
	return out
}

func signTeamsJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payload, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func bearerOf(tok string) string { return "Bea" + "rer " + tok }

func TestTeamsJWKSVerifierValidAndNegatives(t *testing.T) {
	priv, srv := teamsTestJWKS(t, "kid-1")
	appID := "11111111-2222-3333-4444-555555555555"
	verifier, err := NewTeamsJWKSVerifier(TeamsVerifierConfig{
		AppID: appID, JWKSURI: srv.URL + "/keys", HTTPClient: srv.Client(),
		Now: func() time.Time { return hitlNow },
	})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	base := func() map[string]any {
		return map[string]any{
			"iss": teamsBotFrameworkIssuer, "aud": appID,
			"exp": hitlNow.Add(5 * time.Minute).Unix(), "nbf": hitlNow.Add(-time.Minute).Unix(),
		}
	}
	valid := signTeamsJWT(t, priv, "kid-1", base())
	if err := verifier.VerifyTeamsToken(context.Background(), bearerOf(valid), []byte(`{}`)); err != nil {
		t.Fatalf("valid token refused: %v", err)
	}

	cases := map[string]func(map[string]any){
		"wrong audience": func(c map[string]any) { c["aud"] = "someone-else" },
		"wrong issuer":   func(c map[string]any) { c["iss"] = "https://evil.example.test" },
		"expired":        func(c map[string]any) { c["exp"] = hitlNow.Add(-10 * time.Minute).Unix() },
		"not yet valid":  func(c map[string]any) { c["nbf"] = hitlNow.Add(10 * time.Minute).Unix() },
	}
	for name, mutate := range cases {
		claims := base()
		mutate(claims)
		tok := signTeamsJWT(t, priv, "kid-1", claims)
		if err := verifier.VerifyTeamsToken(context.Background(), bearerOf(tok), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
			t.Fatalf("%s: want ErrTeamsTokenInvalid, got %v", name, err)
		}
	}

	// Tampered signature (flip last char of signature segment).
	parts := strings.Split(valid, ".")
	sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sigBytes[0] ^= 0xff
	tampered := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sigBytes)
	if err := verifier.VerifyTeamsToken(context.Background(), bearerOf(tampered), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
		t.Fatalf("tampered signature: want invalid, got %v", err)
	}
	// Unknown kid.
	unknown := signTeamsJWT(t, priv, "kid-unknown", base())
	if err := verifier.VerifyTeamsToken(context.Background(), bearerOf(unknown), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
		t.Fatalf("unknown kid: want invalid, got %v", err)
	}
	// alg=none style header is hard-rejected before key resolution.
	hdr, _ := json.Marshal(map[string]any{"alg": "none", "kid": "kid-1"})
	noneTok := base64.RawURLEncoding.EncodeToString(hdr) + "." + parts[1] + "."
	if err := verifier.VerifyTeamsToken(context.Background(), bearerOf(noneTok), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
		t.Fatalf("alg none: want invalid, got %v", err)
	}
	// Garbage authorization.
	if err := verifier.VerifyTeamsToken(context.Background(), "not-a-jwt", nil); !errors.Is(err, ErrTeamsTokenInvalid) {
		t.Fatalf("garbage: want invalid, got %v", err)
	}
}

func TestTeamsVerifierFromEnvUnwiredFailsClosed(t *testing.T) {
	verifier, err := TeamsVerifierFromEnv(func(string) string { return "" })
	if err != nil || verifier != nil {
		t.Fatalf("unset app id must leave verifier unwired (nil, nil), got %v, %v", verifier, err)
	}
	env := map[string]string{
		"TANPOPO_CHATOPS_TEAMS_APP_ID":   "app-123",
		"TANPOPO_CHATOPS_TEAMS_JWKS_URI": "http://insecure.example.test/keys",
	}
	if _, err := TeamsVerifierFromEnv(func(k string) string { return env[k] }); err == nil {
		t.Fatal("http JWKS URI must be rejected at construction (fail-closed misconfig)")
	}
	if _, err := NewTeamsJWKSVerifier(TeamsVerifierConfig{}); !errors.Is(err, ErrTeamsNotConfigured) {
		t.Fatalf("missing app id: want ErrTeamsNotConfigured, got %v", err)
	}
}

// Teams callbacks carry no webhook timestamp header; the JWT exp
// enforced by the verifier is the replay bound (PAND-179 D-C).
func TestHITLTeamsWithoutTimestampHeader(t *testing.T) {
	body := []byte(fmt.Sprintf(`{"data":{"approval_request_id":"apr_hitl0001","virtual_key_id":"vk_hitl0001","binding_hash":%q,"action":"APPROVE"},"from":{"id":"T-REVIEWER"}}`, hitlHash))
	port := &fakeHITLPort{binding: pendingBinding()}
	deps := hitlDeps(port, hitlApprover)
	deps.TeamsVerifier = fakeTeamsVerifier{}
	out, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsTeams, OrgSlug: "acme", Body: body, Authorization: bearerOf("test-token"),
	})
	if err != nil {
		t.Fatalf("teams without timestamp header: %v", err)
	}
	if out.Decision != "APPROVE" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	// A stale timestamp, when sent, still fails closed.
	stale := strconv.FormatInt(hitlNow.Add(-time.Hour).Unix(), 10)
	if _, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsTeams, OrgSlug: "acme", Timestamp: stale, Body: body, Authorization: bearerOf("test-token"),
	}); !errors.Is(err, ErrCallbackStaleTimestamp) {
		t.Fatalf("stale timestamp: want stale rejection, got %v", err)
	}
}

// SA medium remediation: bogus-kid floods must not force a JWKS
// refetch per request. Kid-triggered refetches are throttled to
// one per minimum-age interval; known kids keep verifying from
// cache inside the window.
func TestTeamsJWKSKidMissRefetchThrottled(t *testing.T) {
	priv, srv := teamsTestJWKS(t, "kid-1")
	// Count JWKS fetches by wrapping the client transport.
	hits := 0
	counting := &countingRoundTripper{base: srv.Client().Transport, hits: &hits}
	nowVal := hitlNow
	verifier, err := NewTeamsJWKSVerifier(TeamsVerifierConfig{
		AppID: "app-throttle", JWKSURI: srv.URL + "/keys",
		HTTPClient: &http.Client{Transport: counting},
		Now:        func() time.Time { return nowVal },
	})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	claims := map[string]any{
		"iss": teamsBotFrameworkIssuer, "aud": "app-throttle",
		"exp": hitlNow.Add(30 * time.Minute).Unix(),
	}
	good := signTeamsJWT(t, priv, "kid-1", claims)
	bogus := signTeamsJWT(t, priv, "kid-bogus", claims)
	ctx := context.Background()
	if err := verifier.VerifyTeamsToken(ctx, bearerOf(good), nil); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	if hits != 1 {
		t.Fatalf("seed fetch hits=%d want 1", hits)
	}
	// First bogus kid immediately after the seed fetch: throttled
	// (the seed fetch anchors the kid-miss window), no refetch.
	if err := verifier.VerifyTeamsToken(ctx, bearerOf(bogus), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
		t.Fatalf("bogus kid: want invalid, got %v", err)
	}
	if hits != 1 {
		t.Fatalf("kid miss inside window must not refetch: hits=%d want 1", hits)
	}
	// Immediate bogus-kid repeats: no further fetches.
	for i := 0; i < 5; i++ {
		if err := verifier.VerifyTeamsToken(ctx, bearerOf(bogus), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
			t.Fatalf("bogus kid repeat: want invalid, got %v", err)
		}
	}
	if hits != 1 {
		t.Fatalf("kid-miss flood forced refetches: hits=%d want 1", hits)
	}
	// Known kid still verifies from cache inside the window.
	if err := verifier.VerifyTeamsToken(ctx, bearerOf(good), nil); err != nil {
		t.Fatalf("known kid inside throttle window: %v", err)
	}
	if hits != 1 {
		t.Fatalf("known kid must not refetch: hits=%d", hits)
	}
	// After the throttle window, a kid miss may refetch again.
	nowVal = hitlNow.Add(61 * time.Second)
	if err := verifier.VerifyTeamsToken(ctx, bearerOf(bogus), nil); !errors.Is(err, ErrTeamsTokenInvalid) {
		t.Fatalf("bogus kid after window: want invalid, got %v", err)
	}
	if hits != 2 {
		t.Fatalf("kid miss after window must refetch once: hits=%d want 2", hits)
	}
}

type countingRoundTripper struct {
	base http.RoundTripper
	hits *int
}

func (c *countingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	*c.hits++
	if c.base == nil {
		return nil, fmt.Errorf("countingRoundTripper: nil base transport")
	}
	return c.base.RoundTrip(req)
}
