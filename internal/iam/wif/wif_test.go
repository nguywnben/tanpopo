// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wif_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) { netguard.MustRunHermeticMain(m) }

type fakeIssuer struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	broken atomic.Bool
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		if f.broken.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   f.srv.URL,
			"jwks_uri": f.srv.URL + "/jwks.json",
		})
	})
	mux.HandleFunc("/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		if f.broken.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		eBytes := big.NewInt(int64(f.key.E)).Bytes()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "iss-key-1",
				"n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(eBytes),
			}},
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	hRaw, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "iss-key-1", "typ": "JWT"})
	cRaw, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hRaw) + "." + base64.RawURLEncoding.EncodeToString(cRaw)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, 5, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// setupWIF returns the frozen instant injected as the service clock and
// the SQLite NowMs. Tests must mint exp/nbf claims from this instant, not
// a fresh wall-clock read: under -race load the gap between setup and
// minting can exceed the 1m nbf lookback, which would put nbf after the
// frozen service Now and Exchange would reject the token as not yet valid.
func setupWIF(t *testing.T, issuerURL string) (context.Context, *wif.Service, string, string, string, time.Time) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "wif.db"), NowMs: func() int64 { return now.UnixMilli() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "wif-org", DisplayName: "WIF Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(issuerURL)
	var pol *egress.Policy
	if u != nil && u.Host != "" {
		pol = &egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := wif.NewService(wif.Config{DB: st.RawDB(), SigningKey: priv, EgressPolicy: pol, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, svc, org.ID, proj.ID, env.ID, now
}

func TestWIFExchangeHappyPathAndSWR(t *testing.T) {
	issuer := newFakeIssuer(t)
	ctx, svc, orgID, projID, envID, now := setupWIF(t, issuer.srv.URL)
	policy, err := svc.CreatePolicy(ctx, wif.CreatePolicyParams{
		OrgID: orgID, ProjectID: projID, EnvID: envID, Name: "k8s",
		IssuerURL: issuer.srv.URL, Audience: "tanpopo-data",
		SubjectPinExpr: "subject:system:serviceaccount:prod:*",
		AllowedPlanes:  "PROVIDER", MaxTTLms: 900000,
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}
	token := issuer.sign(t, map[string]any{
		"iss": issuer.srv.URL, "sub": "system:serviceaccount:prod:api", "aud": "tanpopo-data",
		"exp": now.Add(10 * time.Minute).Unix(), "nbf": now.Add(-time.Minute).Unix(),
	})
	res, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: token, Audience: "tanpopo-data"})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if !strings.HasPrefix(res.Token, "wst_tp_") || res.ExpiresInS != 300 {
		t.Fatalf("result = %+v", res)
	}
	identity, err := svc.VerifyWST(ctx, res.Token)
	if err != nil {
		t.Fatalf("VerifyWST: %v", err)
	}
	if !identity.AllowsPlane("PROVIDER") || identity.AllowsPlane("MCP") {
		t.Fatalf("identity planes wrong: %+v", identity.Policy.AllowedPlanes)
	}
	// JWKS outage: cached kid still verifies (24h SWR).
	issuer.broken.Store(true)
	token2 := issuer.sign(t, map[string]any{
		"iss": issuer.srv.URL, "sub": "system:serviceaccount:prod:api", "aud": "tanpopo-data",
		"exp": now.Add(10 * time.Minute).Unix(),
	})
	if _, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: token2, Audience: "tanpopo-data"}); err != nil {
		t.Fatalf("SWR exchange after outage: %v", err)
	}
	// Suspension severs live verification immediately.
	if _, err := svc.UpdatePolicy(ctx, orgID, policy.ID, policy.Version, wif.UpdatePolicyParams{Enabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VerifyWST(ctx, res.Token); !errors.Is(err, wif.ErrRevoked) {
		t.Fatalf("VerifyWST after suspension err = %v, want ErrRevoked", err)
	}
}

func boolPtr(b bool) *bool { return &b }

func TestWIFRejects(t *testing.T) {
	issuer := newFakeIssuer(t)
	ctx, svc, orgID, projID, envID, now := setupWIF(t, issuer.srv.URL)
	if _, err := svc.CreatePolicy(ctx, wif.CreatePolicyParams{
		OrgID: orgID, ProjectID: projID, EnvID: envID, Name: "k8s",
		IssuerURL: issuer.srv.URL, Audience: "tanpopo-data",
		SubjectPinExpr: "subject:system:serviceaccount:prod:*", AllowedPlanes: "PROVIDER",
	}); err != nil {
		t.Fatal(err)
	}
	base := func() map[string]any {
		return map[string]any{
			"iss": issuer.srv.URL, "sub": "system:serviceaccount:prod:api", "aud": "tanpopo-data",
			"exp": now.Add(10 * time.Minute).Unix(),
		}
	}
	cases := []struct {
		name   string
		mutate func(c map[string]any)
	}{
		{"wrong subject pin", func(c map[string]any) { c["sub"] = "system:serviceaccount:dev:api" }},
		{"wrong audience", func(c map[string]any) { c["aud"] = "other" }},
		{"expired", func(c map[string]any) { c["exp"] = now.Add(-time.Hour).Unix() }},
		{"unknown issuer", func(c map[string]any) { c["iss"] = "https://unknown.example.com" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claims := base()
			tc.mutate(claims)
			tok := issuer.sign(t, claims)
			if _, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: tok, Audience: "tanpopo-data"}); err == nil {
				t.Fatalf("%s: exchange accepted, want rejection", tc.name)
			}
		})
	}
	// Tampered signature.
	tok := issuer.sign(t, base())
	if _, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: tok + "x", Audience: "tanpopo-data"}); err == nil {
		t.Fatal("tampered token accepted")
	}
}

func TestWIFPublicIssuerPinRules(t *testing.T) {
	gh := "https://token.actions.githubusercontent.com"
	if err := wif.ValidateSubjectPinForIssuer(gh, "subject:*"); !errors.Is(err, wif.ErrUnpinnedPublicIssuer) {
		t.Fatalf("wildcard pin err = %v, want unpinned", err)
	}
	if err := wif.ValidateSubjectPinForIssuer(gh, "subject:repo:myorg/*:ref:refs/heads/main"); !errors.Is(err, wif.ErrUnpinnedPublicIssuer) {
		t.Fatalf("wildcard repo err = %v, want unpinned", err)
	}
	if err := wif.ValidateSubjectPinForIssuer(gh, "subject:repo:myorg/myrepo:*;repo:myorg/myrepo"); err != nil {
		t.Fatalf("concrete repo pin err = %v, want nil", err)
	}
	if err := wif.ValidateSubjectPinForIssuer("https://login.microsoftonline.com/tenant/v2.0", "subject:ci-*"); err != nil {
		t.Fatalf("private issuer prefix pin err = %v, want nil", err)
	}
	if err := wif.ValidateSubjectPinForIssuer("https://login.microsoftonline.com/tenant/v2.0", "*"); !errors.Is(err, wif.ErrUnpinnedPublicIssuer) {
		t.Fatalf("bare wildcard err = %v, want unpinned", err)
	}
}

// TestWIFJWKSStaleWindow pins the stale-while-revalidate remediation: a
// cached kid older than the 1h fresh window but within 24h is served when
// the issuer is down; beyond 24h the exchange fails unavailable.
func TestWIFJWKSStaleWindow(t *testing.T) {
	issuer := newFakeIssuer(t)
	ctx := context.Background()
	cur := time.Now().UTC()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "wif_swr.db"), NowMs: func() int64 { return cur.UnixMilli() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "wif-swr", DisplayName: "SWR"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(issuer.srv.URL)
	pol := &egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := wif.NewService(wif.Config{DB: st.RawDB(), SigningKey: priv, EgressPolicy: pol, Now: func() time.Time { return cur }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreatePolicy(ctx, wif.CreatePolicyParams{
		OrgID: org.ID, ProjectID: proj.ID, EnvID: env.ID, Name: "swr",
		IssuerURL: issuer.srv.URL, Audience: "tanpopo-data",
		SubjectPinExpr: "subject:system:serviceaccount:prod:*",
		AllowedPlanes:  "PROVIDER", MaxTTLms: 900000,
	}); err != nil {
		t.Fatal(err)
	}
	mkToken := func() string {
		return issuer.sign(t, map[string]any{
			"iss": issuer.srv.URL, "sub": "system:serviceaccount:prod:api", "aud": "tanpopo-data",
			"exp": cur.Add(10 * time.Minute).Unix(), "nbf": cur.Add(-time.Minute).Unix(),
		})
	}
	if _, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: mkToken(), Audience: "tanpopo-data"}); err != nil {
		t.Fatalf("prime cache exchange: %v", err)
	}
	issuer.broken.Store(true)
	// Age cache to 2h: past fresh window, within stale window -> served.
	cur = cur.Add(2 * time.Hour)
	if _, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: mkToken(), Audience: "tanpopo-data"}); err != nil {
		t.Fatalf("stale-window (2h) exchange during outage: %v, want success", err)
	}
	// Age cache to 25h: beyond stale window -> unavailable.
	cur = cur.Add(23 * time.Hour)
	if _, err := svc.Exchange(ctx, wif.ExchangeRequest{SubjectToken: mkToken(), Audience: "tanpopo-data"}); !errors.Is(err, wif.ErrExchangeUnavailable) {
		t.Fatalf("25h-stale exchange err = %v, want ErrExchangeUnavailable", err)
	}
}
