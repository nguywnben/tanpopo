// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// tpimp0061Upstream starts a loopback upstream and registers the standard
// broker slot for it with the given residency facts.
func tpimp0061Upstream(t *testing.T, h *brokerHarness, handler http.HandlerFunc, region, slug string) (string, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	aud := srv.URL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key",
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
		BoundAudience: &aud, DataRegion: region, AdapterSlug: slug,
	})
	return srv.URL, &hits
}

func tpimp0061DNS() *mockHostResolver {
	return &mockHostResolver{fn: func(_ int64, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}}
}

// AC-009-02: Ollama *:cloud under ON_PREM is rejected pre-egress with
// residency_violation and zero upstream bytes; Bedrock global.* under an EU
// fence likewise.
func TestTPIMP0061ResidencyFenceRejectsCloudAndGlobalPreEgress(t *testing.T) {
	h := newBrokerHarness(t, tpimp0061DNS())
	ctx := context.Background()
	meta := h.sealCanarySecret(t, "residency-key", nil, []byte("sk-residency-test"))
	// Rebind slot to the sealed secret.
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key", SecretID: meta.ID,
	})

	upstreamURL, hits := tpimp0061Upstream(t, h, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, "ON_PREM", "ollama")
	// tpimp0061Upstream registered its own slot without SecretID; fix it up.
	u, _ := url.Parse(upstreamURL)
	aud := upstreamURL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key", SecretID: meta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
		BoundAudience: &aud, DataRegion: "ON_PREM", AdapterSlug: "ollama",
	})

	_, err := h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/v1/chat/completions",
		BodyBytes:            []byte(`{"model":"qwen3:cloud","messages":[{"role":"user","content":"hi"}]}`),
		CredentialInjections: []CredentialInjection{{SecretSlotName: "api_key", Location: TargetBearer}},
	})
	if !errors.Is(err, ErrResidencyViolation) {
		t.Fatalf("expected ErrResidencyViolation for :cloud under ON_PREM, got %v", err)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("expected 0 upstream hits, got %d", got)
	}
	if got := h.counted.unsealCalls.Load(); got != 0 {
		t.Fatalf("expected 0 unseals before residency denial, got %d", got)
	}

	// Local (non-cloud) model passes the fence.
	resp, err := h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/v1/chat/completions",
		BodyBytes:            []byte(`{"model":"qwen3:8b","messages":[{"role":"user","content":"hi"}]}`),
		CredentialInjections: []CredentialInjection{{SecretSlotName: "api_key", Location: TargetBearer}},
	})
	if err != nil {
		t.Fatalf("local model unexpectedly blocked: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for local model, got %d", resp.StatusCode)
	}

	// Bedrock global.* profile under EU host fence (URL-path model).
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key", SecretID: meta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
		BoundAudience: &aud, DataRegion: "EU", AdapterSlug: "aws-bedrock",
	})
	_, err = h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/model/global.anthropic.claude-sonnet-4-20250514-v1:0/converse",
		BodyBytes:            []byte(`{"messages":[]}`),
		CredentialInjections: []CredentialInjection{{SecretSlotName: "api_key", Location: TargetBearer}},
	})
	if !errors.Is(err, ErrResidencyViolation) {
		t.Fatalf("expected ErrResidencyViolation for global.* under EU, got %v", err)
	}
}

// AC-010-02: vllm-llmd prefix affinity emits a tenant-keyed hash header with
// zero plaintext prompt substrings.
func TestTPIMP0061PrefixAffinityHashHeader(t *testing.T) {
	h := newBrokerHarness(t, tpimp0061DNS())
	ctx := context.Background()
	meta := h.sealCanarySecret(t, "affinity-key", nil, []byte("sk-affinity-test"))
	const systemPrompt = "You are a helpful assistant. Shared eight-thousand-token system prompt prefix for affinity."
	var gotHash string
	upstreamURL, _ := tpimp0061Upstream(t, h, func(w http.ResponseWriter, r *http.Request) {
		gotHash = r.Header.Get(PrefixAffinityHeader)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, "ON_PREM", "vllm-llmd")
	u, _ := url.Parse(upstreamURL)
	aud := upstreamURL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key", SecretID: meta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
		BoundAudience: &aud, DataRegion: "ON_PREM", AdapterSlug: "vllm-llmd",
	})

	body, _ := json.Marshal(map[string]any{
		"model": "meta-llama/Llama-3.3-70B-Instruct",
		"messages": []map[string]any{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": "hello"},
		},
	})
	_, err := h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/v1/chat/completions",
		SafeHeaders:          map[string]string{PrefixAffinityHeader: prefixAffinityPlaceholder},
		BodyBytes:            body,
		CredentialInjections: []CredentialInjection{{SecretSlotName: "api_key", Location: TargetBearer}},
	})
	if err != nil {
		t.Fatalf("affinity execute: %v", err)
	}
	sum := sha256.Sum256([]byte(h.orgID + "\x00" + systemPrompt))
	want := hex.EncodeToString(sum[:])
	if gotHash != want {
		t.Fatalf("prefix hash = %q, want %q", gotHash, want)
	}
	if strings.Contains(gotHash, "Shared") || strings.Contains(gotHash, "assistant") {
		t.Fatalf("prefix hash leaks plaintext prompt material: %q", gotHash)
	}
}

// AC-013-01 (Entra ID leg): AZURE_ENTRA_ID federated exchange mints a bearer
// token from the ambient JWT with no client secret.
func TestTPIMP0061AzureEntraIDFederatedExchange(t *testing.T) {
	ctx := context.Background()
	var tokenHits int32
	mockEntra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokenHits, 1)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" ||
			r.Form.Get("client_assertion") == "" || r.Form.Get("client_assertion") != r.Form.Get("assertion") ||
			r.Form.Get("client_id") != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
			http.Error(w, "bad entra request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"entra-ephemeral-token","expires_in":3600,"token_type":"Bearer"}`))
	}))
	defer mockEntra.Close()
	u, _ := url.Parse(mockEntra.URL)
	localPol := &egress.Policy{
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
	}
	// L-3: endpoint overrides require the exact URL on the operator allowlist.
	t.Setenv(EnvEntraAllowedTokenEndpoints, mockEntra.URL+"/token")
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	exchanger := NewWorkloadIdentityExchanger(func() time.Time { return now })
	defer exchanger.Close()
	binding := WorkloadIdentityBinding{
		BindingID: "wif_foundry", OrgID: "org_1", Mode: WorkloadIdentityAzureEntraID,
		AllowedHosts: []string{"tanpopo-resource.services.ai.azure.com"},
		TokenSource: func(context.Context) ([]byte, error) {
			return []byte("ambient-entra-jwt"), nil
		},
		TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		STSEndpoint:  mockEntra.URL + "/token",
		EgressPolicy: localPol,
	}
	creds, err := exchanger.ExchangeHostCredentials(ctx, binding, "tanpopo-resource.services.ai.azure.com")
	if err != nil {
		t.Fatalf("Entra exchange: %v", err)
	}
	if string(creds.BearerToken) != "entra-ephemeral-token" || creds.Mode != WorkloadIdentityAzureEntraID {
		t.Fatalf("unexpected creds: %+v", creds)
	}
	// Cached: second exchange must not re-hit the token endpoint.
	if _, err := exchanger.ExchangeHostCredentials(ctx, binding, "tanpopo-resource.services.ai.azure.com"); err != nil {
		t.Fatalf("Entra cached exchange: %v", err)
	}
	if got := atomic.LoadInt32(&tokenHits); got != 1 {
		t.Fatalf("expected 1 token call (cached second), got %d", got)
	}
	// Missing client_id fails closed before any token call.
	bad := binding
	bad.ClientID = ""
	bad.BindingID = "wif_foundry_bad"
	if _, err := exchanger.ExchangeHostCredentials(ctx, bad, "tanpopo-resource.services.ai.azure.com"); !errors.Is(err, ErrWorkloadIdentityConfig) {
		t.Fatalf("expected ErrWorkloadIdentityConfig for missing client_id, got %v", err)
	}
}

func tpimp0061MakeCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "tpimp0061-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return ca, key
}

func tpimp0061MakeLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, serial int64, server bool) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "tpimp0061-leaf"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature,
	}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	} else {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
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

// AC-013-01/03 (mTLS leg): a paired MTLS_CLIENT_CERT completes a real mTLS
// handshake; an unpaired pair is rejected.
func TestTPIMP0061MTLSHandshakeAndPairValidation(t *testing.T) {
	ca, caKey := tpimp0061MakeCA(t)
	serverCertPEM, serverKeyPEM := tpimp0061MakeLeaf(t, ca, caKey, 2, true)
	clientCertPEM, clientKeyPEM := tpimp0061MakeLeaf(t, ca, caKey, 3, false)
	otherKeyPEM, _ := tpimp0061MakeLeaf(t, ca, caKey, 4, false)

	serverCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	clientCA := x509.NewCertPool()
	clientCA.AddCert(ca)
	serverRoots := x509.NewCertPool()
	serverRoots.AddCert(ca)

	var sawClientCert atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) > 0 {
			sawClientCert.Store(true)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCA,
		MinVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	defer srv.Close()
	u, _ := url.Parse(srv.URL)

	h := newBrokerHarness(t, tpimp0061DNS())
	// Rebuild broker with CA roots trusting the test server cert.
	rawBroker, err := NewBlindBroker(Config{
		Resolver: h.resolver, Vault: h.counted, UnsealCap: vault.MintUnsealCapabilityForBroker(),
		Audit: h.audit, HostResolver: tpimp0061DNS(), TLSRootCAs: serverRoots,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.broker = rawBroker

	payload, _ := json.Marshal(map[string]string{
		"certificate_pem": string(clientCertPEM), "private_key_pem": string(clientKeyPEM),
	})
	meta, err := h.vs.SealSecret(context.Background(), vault.SealSecretParams{
		OrgID: h.orgID, Name: "mtls-client", SecretKind: vault.SecretKindMTLSClientCert, Plaintext: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	aud := srv.URL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "mtls_cert", SecretID: meta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: true, BoundAudience: &aud,
	})
	resp, err := h.broker.Execute(context.Background(), EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodGet, TargetURL: srv.URL + "/v1/models",
		CredentialInjections: []CredentialInjection{{SecretSlotName: "mtls_cert", Location: TargetMTLSHandshake}},
	})
	if err != nil {
		t.Fatalf("mTLS execute: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !sawClientCert.Load() {
		t.Fatalf("expected mTLS-authenticated 200, status=%d sawCert=%v", resp.StatusCode, sawClientCert.Load())
	}

	// Unpaired material fails validation both at parse and at the broker.
	if _, _, err := ParseMTLSClientCert([]byte(fmt.Sprintf(`{"certificate_pem":%q,"private_key_pem":%q}`, clientCertPEM, otherKeyPEM))); !errors.Is(err, ErrInvalidMTLSClientCert) {
		t.Fatalf("expected ErrInvalidMTLSClientCert for mismatched pair, got %v", err)
	}
	badPayload, _ := json.Marshal(map[string]string{
		"certificate_pem": string(clientCertPEM), "private_key_pem": string(otherKeyPEM),
	})
	badMeta, err := h.vs.SealSecret(context.Background(), vault.SealSecretParams{
		OrgID: h.orgID, Name: "mtls-bad", SecretKind: vault.SecretKindMTLSClientCert, Plaintext: badPayload,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "mtls_cert", SecretID: badMeta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: true, BoundAudience: &aud,
	})
	// Pool fence must not reuse the good-cert transport for the bad secret:
	// fresh broker instance has an empty pool.
	freshBroker, err := NewBlindBroker(Config{
		Resolver: h.resolver, Vault: h.counted, UnsealCap: vault.MintUnsealCapabilityForBroker(),
		Audit: h.audit, HostResolver: tpimp0061DNS(), TLSRootCAs: serverRoots,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := freshBroker.Execute(context.Background(), EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodGet, TargetURL: srv.URL + "/v1/models",
		CredentialInjections: []CredentialInjection{{SecretSlotName: "mtls_cert", Location: TargetMTLSHandshake}},
	}); err == nil {
		t.Fatal("expected unpaired mTLS secret to fail at the broker")
	}
}

// M-2: WORKLOAD_IDENTITY dispatch exchanges via the wired exchanger and never
// unseals a stored secret; unwired dispatch fails closed.
func TestTPIMP0061WorkloadIdentityDispatch(t *testing.T) {
	ctx := context.Background()
	var tokenHits int32
	mockEntra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokenHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"entra-dispatch-token","expires_in":3600,"token_type":"Bearer"}`))
	}))
	defer mockEntra.Close()
	t.Setenv(EnvEntraAllowedTokenEndpoints, mockEntra.URL+"/token")

	h := newBrokerHarness(t, tpimp0061DNS())
	var gotAuth string
	upstreamURL, _ := tpimp0061Upstream(t, h, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, "US", "microsoft-foundry")
	u, _ := url.Parse(upstreamURL)
	aud := upstreamURL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "oauth_token",
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false, BoundAudience: &aud,
		AuthMode: "WORKLOAD_IDENTITY", WorkloadIdentityMode: "AZURE_ENTRA_ID",
		TenantID:    "11111111-2222-3333-4444-555555555555",
		ClientID:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		AdapterSlug: "microsoft-foundry",
	})

	// Unwired broker (default harness) fails closed without unsealing.
	_, err := h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/openai/v1/chat/completions",
		BodyBytes:            []byte(`{"model":"gpt-4o","messages":[]}`),
		CredentialInjections: []CredentialInjection{{SecretSlotName: "oauth_token", Location: TargetBearer}},
	})
	if !errors.Is(err, ErrWorkloadIdentityNotWired) {
		t.Fatalf("expected ErrWorkloadIdentityNotWired for unwired WI dispatch, got %v", err)
	}
	if got := h.counted.unsealCalls.Load(); got != 0 {
		t.Fatalf("WI dispatch must never unseal stored secrets, unseals=%d", got)
	}

	// Wired broker exchanges and injects the ephemeral bearer.
	wired, err := NewBlindBroker(Config{
		Resolver: h.resolver, Vault: h.counted, UnsealCap: vault.MintUnsealCapabilityForBroker(),
		Audit: h.audit, HostResolver: tpimp0061DNS(),
		AmbientTokenSource: func(context.Context) ([]byte, error) { return []byte("ambient-jwt"), nil },
		EntraTokenEndpoint: mockEntra.URL + "/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := wired.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/openai/v1/chat/completions",
		BodyBytes:            []byte(`{"model":"gpt-4o","messages":[]}`),
		CredentialInjections: []CredentialInjection{{SecretSlotName: "oauth_token", Location: TargetBearer}},
	})
	if err != nil {
		t.Fatalf("wired WI dispatch: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if gotAuth != "Bearer entra-dispatch-token" {
		t.Fatalf("upstream Authorization = %q, want federated bearer", gotAuth)
	}
	if got := h.counted.unsealCalls.Load(); got != 0 {
		t.Fatalf("wired WI dispatch unsealed a stored secret (%d calls)", got)
	}
	if atomic.LoadInt32(&tokenHits) == 0 {
		t.Fatal("expected Entra token endpoint to be called")
	}
}

// mTLS residual: MTLS-kind secret in a header slot is an explicit mismatch
// error, never a silent conversion to a header credential.
func TestTPIMP0061MTLSHeaderSlotExplicitMismatch(t *testing.T) {
	h := newBrokerHarness(t, tpimp0061DNS())
	ctx := context.Background()
	meta, err := h.vs.SealSecret(ctx, vault.SealSecretParams{
		OrgID: h.orgID, Name: "mtls-header", SecretKind: vault.SecretKindMTLSClientCert,
		Plaintext: []byte("-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----"),
	})
	if err != nil {
		t.Fatal(err)
	}
	upstreamURL, _ := tpimp0061Upstream(t, h, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, "US", "custom")
	u, _ := url.Parse(upstreamURL)
	aud := upstreamURL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "mtls_cert", SecretID: meta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false, BoundAudience: &aud,
	})
	_, err = h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodGet,
		TargetURL:            upstreamURL + "/v1/models",
		CredentialInjections: []CredentialInjection{{SecretSlotName: "mtls_cert", Location: TargetHeader, FieldName: "Authorization"}},
	})
	if err == nil {
		t.Fatal("expected explicit mTLS mismatch error for header slot")
	}
	if !errors.Is(err, ErrInvalidMTLSClientCert) {
		t.Fatalf("expected ErrInvalidMTLSClientCert mismatch, got %v", err)
	}
}

// L-2: residency matching is case/encoding-insensitive.
func TestTPIMP0061ResidencyNormalization(t *testing.T) {
	u, _ := url.Parse("https://bedrock-runtime.eu-central-1.amazonaws.com/model/GLOBAL.anthropic.claude-sonnet-4/converse")
	if err := enforceResidency("EU", u, []byte(`{"messages":[]}`)); !errors.Is(err, ErrResidencyViolation) {
		t.Fatalf("uppercase GLOBAL. must be denied, got %v", err)
	}
	body := []byte(`{"model":" QWEN3:CLOUD ","messages":[]}`)
	if err := enforceResidency("ON_PREM", nil, body); !errors.Is(err, ErrResidencyViolation) {
		t.Fatalf("uppercase :CLOUD with padding must be denied, got %v", err)
	}
	enc, _ := url.Parse("https://bedrock-runtime.eu-central-1.amazonaws.com/model/global%2Eanthropic.claude/converse")
	if err := enforceResidency("EU_CENTRAL_1", enc, nil); !errors.Is(err, ErrResidencyViolation) {
		t.Fatalf("percent-encoded global. must be denied, got %v", err)
	}
}

// R1: EU_CENTRAL_1 region token fences global.* even on a non-EU host.
func TestTPIMP0061ResidencyEUCentralToken(t *testing.T) {
	u, _ := url.Parse("https://bedrock-runtime.us-east-1.amazonaws.com/model/global.anthropic.claude-sonnet-4/converse")
	if err := enforceResidency("EU_CENTRAL_1", u, nil); !errors.Is(err, ErrResidencyViolation) {
		t.Fatalf("EU_CENTRAL_1 + global.* on US host must be denied, got %v", err)
	}
	if err := enforceResidency("US", u, nil); err != nil {
		t.Fatalf("US region control unexpectedly denied: %v", err)
	}
}

// O9: same-broker mTLS pool fence — rotating the client certificate must not
// reuse a transport that handshook with the previous certificate.
func TestTPIMP0061MTLSSameBrokerPoolFenceOnCertRotation(t *testing.T) {
	ca, caKey := tpimp0061MakeCA(t)
	serverCertPEM, serverKeyPEM := tpimp0061MakeLeaf(t, ca, caKey, 21, true)
	certAPEM, keyAPEM := tpimp0061MakeLeaf(t, ca, caKey, 22, false)
	certBPEM, keyBPEM := tpimp0061MakeLeaf(t, ca, caKey, 23, false)
	serverCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	clientCA := x509.NewCertPool()
	clientCA.AddCert(ca)
	serverRoots := x509.NewCertPool()
	serverRoots.AddCert(ca)
	var peerSerials []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) > 0 {
			peerSerials = append(peerSerials, r.TLS.PeerCertificates[0].SerialNumber.String())
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCA,
		MinVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	defer srv.Close()
	u, _ := url.Parse(srv.URL)

	h := newBrokerHarness(t, tpimp0061DNS())
	rawBroker, err := NewBlindBroker(Config{
		Resolver: h.resolver, Vault: h.counted, UnsealCap: vault.MintUnsealCapabilityForBroker(),
		Audit: h.audit, HostResolver: tpimp0061DNS(), TLSRootCAs: serverRoots,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.broker = rawBroker
	aud := srv.URL
	seal := func(name string, certPEM, keyPEM []byte) string {
		payload, _ := json.Marshal(map[string]string{
			"certificate_pem": string(certPEM), "private_key_pem": string(keyPEM),
		})
		meta, err := h.vs.SealSecret(context.Background(), vault.SealSecretParams{
			OrgID: h.orgID, Name: name, SecretKind: vault.SecretKindMTLSClientCert, Plaintext: payload,
		})
		if err != nil {
			t.Fatal(err)
		}
		return meta.ID
	}
	putSlot := func(secretID string) {
		h.resolver.put(&ResolvedSlot{
			OrgID: h.orgID, ConnectionID: h.connID, SlotName: "mtls_cert", SecretID: secretID,
			AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
			AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: true, BoundAudience: &aud,
		})
	}
	exec := func() {
		t.Helper()
		resp, err := h.broker.Execute(context.Background(), EgressRequest{
			OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodGet, TargetURL: srv.URL + "/v1/models",
			CredentialInjections: []CredentialInjection{{SecretSlotName: "mtls_cert", Location: TargetMTLSHandshake}},
		})
		if err != nil {
			t.Fatalf("mTLS execute: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
	}
	putSlot(seal("mtls-a", certAPEM, keyAPEM))
	exec()
	putSlot(seal("mtls-b", certBPEM, keyBPEM))
	exec()
	if len(peerSerials) != 2 || peerSerials[0] == peerSerials[1] {
		t.Fatalf("expected cert rotation to present different client certs, saw %v", peerSerials)
	}
}

// O9: prefix-affinity placeholder is removed (never sent) when no prompt
// prefix can be extracted from the request body.
func TestTPIMP0061PrefixAffinityPlaceholderRemovedWithoutPrefix(t *testing.T) {
	h := newBrokerHarness(t, tpimp0061DNS())
	ctx := context.Background()
	meta := h.sealCanarySecret(t, "affinity-noprefix-key", nil, []byte("sk-noprefix"))
	var gotHash string
	var sawHash bool
	upstreamURL, _ := tpimp0061Upstream(t, h, func(w http.ResponseWriter, r *http.Request) {
		gotHash = r.Header.Get(PrefixAffinityHeader)
		_, sawHash = r.Header[http.CanonicalHeaderKey(PrefixAffinityHeader)]
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, "ON_PREM", "vllm-llmd")
	u, _ := url.Parse(upstreamURL)
	aud := upstreamURL
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key", SecretID: meta.ID,
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
		BoundAudience: &aud, DataRegion: "ON_PREM", AdapterSlug: "vllm-llmd",
	})
	_, err := h.broker.Execute(ctx, EgressRequest{
		OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodPost,
		TargetURL:            upstreamURL + "/v1/chat/completions",
		SafeHeaders:          map[string]string{PrefixAffinityHeader: prefixAffinityPlaceholder},
		BodyBytes:            []byte(`{"model":"meta-llama/Llama-3.3-70B-Instruct"}`),
		CredentialInjections: []CredentialInjection{{SecretSlotName: "api_key", Location: TargetBearer}},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if sawHash || gotHash == prefixAffinityPlaceholder {
		t.Fatalf("placeholder affinity header must be removed when no prefix exists, saw=%v value=%q", sawHash, gotHash)
	}
}

// N-3: WI cache is fenced by tenant/client/role/audience — same BindingID
// with a different tenant must not collide with the cached entry.
func TestTPIMP0061WorkloadCacheKeyIncludesBindingFacets(t *testing.T) {
	ctx := context.Background()
	var hits int32
	mockEntra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"access_token":"tok-%s","expires_in":3600,"token_type":"Bearer"}`, r.Form.Get("client_id"))))
	}))
	defer mockEntra.Close()
	u, _ := url.Parse(mockEntra.URL)
	t.Setenv(EnvEntraAllowedTokenEndpoints, mockEntra.URL+"/token")
	localPol := &egress.Policy{
		AllowedHosts: []string{u.Host}, AllowPrivateIP: true,
		AllowedCIDRs: []string{"127.0.0.0/8"}, RequireTLS: false,
	}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	exchanger := NewWorkloadIdentityExchanger(func() time.Time { return now })
	defer exchanger.Close()
	mkBinding := func(clientID string) WorkloadIdentityBinding {
		return WorkloadIdentityBinding{
			BindingID: "wif-shared", OrgID: "org_1", Mode: WorkloadIdentityAzureEntraID,
			AllowedHosts: []string{"tanpopo-resource.services.ai.azure.com"},
			TokenSource: func(context.Context) ([]byte, error) {
				return []byte("ambient-jwt"), nil
			},
			TenantID:     "11111111-2222-3333-4444-555555555555",
			ClientID:     clientID,
			STSEndpoint:  mockEntra.URL + "/token",
			EgressPolicy: localPol,
		}
	}
	c1, err := exchanger.ExchangeHostCredentials(ctx, mkBinding("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"), "tanpopo-resource.services.ai.azure.com")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := exchanger.ExchangeHostCredentials(ctx, mkBinding("bbbbbbbb-cccc-dddd-eeee-ffffffffffff"), "tanpopo-resource.services.ai.azure.com")
	if err != nil {
		t.Fatal(err)
	}
	if string(c1.BearerToken) == string(c2.BearerToken) {
		t.Fatalf("cache collision across client facet: both got %q", c1.BearerToken)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("expected 2 token calls (no cross-binding cache hit), got %d", got)
	}
	// Same binding facets again hits cache.
	if _, err := exchanger.ExchangeHostCredentials(ctx, mkBinding("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"), "tanpopo-resource.services.ai.azure.com"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("expected cached third call to stay at 2 hits, got %d", got)
	}
}
