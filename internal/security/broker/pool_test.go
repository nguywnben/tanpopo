// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nguywnben/tanpopo/internal/testkit/canary"
	"github.com/nguywnben/tanpopo/internal/testkit/fakellm"
)

// TP-IMP-0053/ARCH-004: repeated egress within one
// (org, conn, policy_digest, epoch) fence reuses a single pooled transport;
// an epoch advance fences the old transport out on the next dispatch.
func TestBlindBrokerPooledTransportReuseAndEpochFence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newBrokerHarness(t, nil)
	defer h.broker.ClosePooledTransports()
	srv := fakellm.NewServer(t)

	secretStr := canary.DefaultCanarySecret()
	aud := srv.URL()
	meta := h.sealCanarySecret(t, "pool-secret", &aud, []byte(secretStr))
	h.resolver.put(&ResolvedSlot{
		OrgID:          h.orgID,
		ConnectionID:   h.connID,
		SlotName:       "api_key",
		SecretID:       meta.ID,
		BoundAudience:  &aud,
		AllowedHosts:   []string{srv.Addr()},
		AllowPrivateIP: true,
		AllowedCIDRs:   []string{"127.0.0.1/32"},
	})

	var epoch atomic.Int64
	h.broker.epochProvider = epoch.Load
	execute := func() {
		t.Helper()
		resp, err := h.broker.Execute(ctx, EgressRequest{
			OrgID:        h.orgID,
			ConnectionID: h.connID,
			Method:       http.MethodGet,
			TargetURL:    srv.URL() + "/v1/models",
			CredentialInjections: []CredentialInjection{
				{SecretSlotName: "api_key", Location: TargetBearer, FieldName: "Authorization"},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, resp.Body)
		}
	}

	execute()
	if got := h.broker.PooledTransportCount(); got != 1 {
		t.Fatalf("expected 1 pooled transport after first Execute, got %d", got)
	}
	execute()
	if got := h.broker.PooledTransportCount(); got != 1 {
		t.Fatalf("expected pooled reuse (still 1 transport), got %d", got)
	}

	// Epoch advance (credential rotation / config mutation): next dispatch
	// must fence out the old transport, leaving exactly one live entry.
	epoch.Store(7)
	execute()
	if got := h.broker.PooledTransportCount(); got != 1 {
		t.Fatalf("expected epoch fence to replace transport (1 live), got %d", got)
	}

	// Explicit eviction (kill-switch / connection disable path).
	if n := h.broker.EvictPooledTransports(h.orgID, h.connID); n != 1 {
		t.Fatalf("expected 1 evicted transport, got %d", n)
	}
	if got := h.broker.PooledTransportCount(); got != 0 {
		t.Fatalf("expected empty pool after eviction, got %d", got)
	}
	execute()
	if got := h.broker.PooledTransportCount(); got != 1 {
		t.Fatalf("expected fresh transport after eviction, got %d", got)
	}
}

// Canonical catalog: Proxy-* smuggling headers are forbidden_outbound_header.
func TestBlindBrokerProxyHeaderCanonicalCode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newBrokerHarness(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	_, err := h.broker.Execute(ctx, EgressRequest{
		OrgID:        h.orgID,
		ConnectionID: h.connID,
		Method:       http.MethodGet,
		TargetURL:    srv.URL + "/v1/models",
		SafeHeaders:  map[string]string{"Proxy-Authorization": "Basic abc"},
	})
	var bErr *Error
	if !errors.As(err, &bErr) || bErr.Code != "forbidden_outbound_header" || bErr.HTTPStatus != http.StatusBadRequest {
		t.Fatalf("expected canonical forbidden_outbound_header/400, got %v", err)
	}
	if strings.Contains(err.Error(), "abc") {
		t.Fatal("error must not echo header value")
	}
}
