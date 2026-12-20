// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// TP-IMP-0062 / FEAT-015: pre-commit rotation verification injects a RAM-only
// candidate secret through the broker without unsealing (or mutating) the
// stored credential; unknown-kind slots fail closed.
func TestTPIMP0062CandidateSecretVerificationProbe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newBrokerHarness(t, nil)

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		if gotAuth == "Bearer candidate-good" {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key via ` + gotAuth + `"}`))
	}))
	defer srv.Close()

	const storedKey = "stored-old-key-value"
	aud := srv.URL
	meta := h.sealCanarySecret(t, "rotate-me", &aud, []byte(storedKey))
	slot := &ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key",
		SecretID: meta.ID, SecretKind: vault.SecretKindAPIKey, SecretVersion: 3,
		BoundAudience: &aud, AllowedHosts: []string{srv.Listener.Addr().String()},
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"},
	}
	h.resolver.put(slot)

	execute := func(candidates map[string][]byte) (*EgressResponse, error) {
		return h.broker.Execute(ctx, EgressRequest{
			OrgID: h.orgID, ConnectionID: h.connID, Method: http.MethodGet,
			TargetURL: srv.URL + "/v1/models",
			CredentialInjections: []CredentialInjection{{
				SecretSlotName: "api_key", Location: TargetBearer,
				FieldName: "Authorization", ValuePrefix: "Bearer ",
			}},
			CandidateSecrets: candidates,
			RequestID:        "req_tp62_candidate",
		})
	}

	// Good candidate: upstream accepts, vault never unsealed, candidate
	// never echoed into the response or audit trail.
	before := h.counted.unsealCalls.Load()
	resp, err := execute(map[string][]byte{meta.ID: []byte("candidate-good")})
	if err != nil {
		t.Fatalf("candidate-good execute: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("candidate-good status=%d body=%s", resp.StatusCode, resp.Body)
	}
	if gotAuth != "Bearer candidate-good" {
		t.Fatalf("upstream Authorization = %q, want candidate", gotAuth)
	}
	if calls := h.counted.unsealCalls.Load(); calls != before {
		t.Fatalf("candidate probe must not unseal stored secret (calls %d -> %d)", before, calls)
	}
	if strings.Contains(string(resp.Body), "candidate-good") {
		t.Fatalf("candidate leaked into response body: %s", resp.Body)
	}
	events := h.audit.snapshot()
	assertNoCanaryInEvents(t, h.scanner, events)

	// Bad candidate: 401 propagates with the candidate scrubbed from body.
	resp, err = execute(map[string][]byte{meta.ID: []byte("candidate-bad-canary")})
	if err != nil {
		t.Fatalf("candidate-bad execute: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("candidate-bad status=%d, want 401", resp.StatusCode)
	}
	if strings.Contains(string(resp.Body), "candidate-bad-canary") {
		t.Fatalf("candidate leaked into 401 body: %s", resp.Body)
	}

	// No candidate: stored secret path unchanged (unseal happens).
	resp, err = execute(nil)
	if err != nil {
		t.Fatalf("stored execute: %v", err)
	}
	if gotAuth != "Bearer "+storedKey {
		t.Fatalf("stored upstream Authorization = %q", gotAuth)
	}
	if calls := h.counted.unsealCalls.Load(); calls != before+1 {
		t.Fatalf("stored path must unseal exactly once (calls=%d want %d)", calls, before+1)
	}

	// Present-but-empty candidate: presence alone selects the candidate
	// path, so it must fail closed instead of silently unsealing the
	// stored secret (SA F-survivor: empty candidate fall-through).
	gotAuth = ""
	beforeEmpty := h.counted.unsealCalls.Load()
	if _, err := execute(map[string][]byte{meta.ID: []byte{}}); err == nil {
		t.Fatal("present-but-empty candidate must fail closed")
	}
	if calls := h.counted.unsealCalls.Load(); calls != beforeEmpty {
		t.Fatalf("empty candidate must not unseal stored secret (calls %d -> %d)", beforeEmpty, calls)
	}
	if gotAuth != "" {
		t.Fatalf("empty candidate must not reach upstream, Authorization=%q", gotAuth)
	}

	// Unknown secret kind on the slot: candidate path fails closed.
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key",
		SecretID: meta.ID, SecretKind: "",
		BoundAudience: &aud, AllowedHosts: []string{srv.Listener.Addr().String()},
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"},
	})
	if _, err := execute(map[string][]byte{meta.ID: []byte("candidate-good")}); err == nil {
		t.Fatal("candidate with unknown slot kind must fail closed")
	}

	// OAuth token-set candidates are unsupported (token minting reads the
	// stored set); fail closed rather than silently using stored material.
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key",
		SecretID: meta.ID, SecretKind: vault.SecretKindOAuth2TokenSet, SecretVersion: 3,
		BoundAudience: &aud, AllowedHosts: []string{srv.Listener.Addr().String()},
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"},
	})
	if _, err := execute(map[string][]byte{meta.ID: []byte("candidate-good")}); err == nil {
		t.Fatal("OAuth token-set candidate must fail closed")
	}

	// WORKLOAD_IDENTITY slots never test a candidate (keyless minting
	// happens instead), so a supplied candidate must fail closed rather
	// than let the probe "verify" a minted token (SA should-fix).
	h.resolver.put(&ResolvedSlot{
		OrgID: h.orgID, ConnectionID: h.connID, SlotName: "api_key",
		SecretID: meta.ID, SecretKind: vault.SecretKindOAuth2TokenSet, SecretVersion: 3,
		BoundAudience: &aud, AllowedHosts: []string{srv.Listener.Addr().String()},
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"},
		AuthMode: "WORKLOAD_IDENTITY", WorkloadIdentityMode: "AZURE_ENTRA_ID",
		TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		AdapterSlug: "microsoft-foundry",
	})
	_, wifErr := execute(map[string][]byte{meta.ID: []byte("candidate-good")})
	if !errors.Is(wifErr, ErrInvalidEgressRequest) {
		t.Fatalf("candidate on WORKLOAD_IDENTITY slot must fail closed with ErrInvalidEgressRequest, got %v", wifErr)
	}
}
