// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// tpimp0082Pricer is a deterministic fake pricer for adapter coverage
// (production pricing math is covered in internal/ingress/realtime).
type tpimp0082Pricer struct{ connID string }

func (p tpimp0082Pricer) EstimateSession(context.Context, realtime.Scope, string, string, int64) (string, fixedpoint.Uint128Pico, fixedpoint.Uint128Pico, error) {
	initP, err := fixedpoint.FromUint64(5_000_000).MulU64(fixedpoint.PicosPerMicro)
	trancheP, err2 := fixedpoint.FromUint64(100_000).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	if err2 != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err2
	}
	return p.connID, initP, trancheP, nil
}

func (tpimp0082Pricer) SessionCost(context.Context, realtime.Scope, string, int64, int64) (fixedpoint.Uint128Pico, bool, error) {
	return fixedpoint.FromUint64(fixedpoint.PicosPerMicro), false, nil
}

type tpimp0082Caps struct{}

func (tpimp0082Caps) Capabilities(context.Context, realtime.Scope, string) (realtime.ProviderCapabilities, error) {
	return realtime.ProviderCapabilities{SupportsGovernedBidiProxy: true}, nil
}

type tpimp0082Policy struct{ policy realtime.PolicyRequirements }

func (p tpimp0082Policy) Policy(context.Context, realtime.Scope, string, string) (realtime.PolicyRequirements, error) {
	return p.policy, nil
}

// tpimp0082AuthAdapter mirrors the cmd/tanpopo wiring adapter.
type tpimp0082AuthAdapter struct {
	inner *ingresshttp.StagedBatchAuthenticator
}

func (a tpimp0082AuthAdapter) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (realtime.Scope, func(), bool) {
	bs, done, ok := a.inner.Authenticate(w, r, routePath)
	if !ok {
		return realtime.Scope{}, done, false
	}
	return realtime.Scope{OrgID: bs.OrgID, ProjectID: bs.ProjectID, EnvID: bs.EnvID, VirtualKeyID: bs.VirtualKeyID}, done, true
}

func tpimp0082Server(t *testing.T, h *ingressHarness, policy realtime.PolicyRequirements) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	nowFn := func() int64 { return h.clk.Now().UnixMilli() }
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: h.store.RawDB(), Audit: h.audit, NowMs: nowFn, LeaseTTLMs: 90_000})
	if err != nil {
		t.Fatal(err)
	}
	now := nowFn()
	if _, err := ledgerSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: h.org.ID, ScopeType: ledger.ScopeProject, ScopeID: h.project.ID,
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: now - 10_000,
		PeriodEndMs: now + 86_400_000, HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatalf("seed ledger: %v", err)
	}
	svc, err := realtime.NewService(realtime.Service{
		DB: h.store.RawDB(), Ledger: ledgerSvc,
		Pricer:  tpimp0082Pricer{connID: h.connID},
		Caps:    tpimp0082Caps{},
		Policy:  tpimp0082Policy{policy: policy},
		HMACKey: []byte("0123456789abcdef0123456789abcdef"),
		NowMs:   nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	batchAuth := ingresshttp.NewStagedBatchAuthenticator()
	handler, err := realtime.NewHandler(realtime.Handler{
		Svc: svc, Auth: tpimp0082AuthAdapter{inner: batchAuth},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots: h.snapshots, Broker: h.broker, PluginsDir: h.pluginsD,
		Audit: h.audit, NowMs: nowFn,
		RealtimeHandler: handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	batchAuth.Bind(srv)
	ts := httptest.NewServer(srv)
	t.Cleanup(func() { _ = srv.Close(context.Background()); ts.Close() })
	return ts
}

func TestTPIMP0082GovernedCreateThroughServer(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0082Server(t, h, realtime.PolicyRequirements{})
	code, body, _ := tp0081Do(t, h, http.MethodPost, ts.URL+"/v1/realtime/sessions", h.vkeyRaw,
		[]byte(`{"mode":"GOVERNED_BIDI_PROXY","model":"rt-model","max_session_duration_ms":1800000}`), "application/json")
	if code != http.StatusOK {
		t.Fatalf("create = %d body=%v", code, body)
	}
	id, _ := body["id"].(string)
	if !strings.HasPrefix(id, "rts_") {
		t.Fatalf("id = %q, want rts_ prefix", id)
	}
	if body["mode"] != realtime.ModeGoverned || body["state"] != realtime.StateConnectTokenIssued {
		t.Fatalf("body = %v", body)
	}
	if tok, _ := body["connect_token"].(string); tok == "" {
		t.Fatalf("governed create must return single-use connect_token: %v", body)
	}
	if esc, _ := body["escrow_id"].(string); !strings.HasPrefix(esc, "esc_") {
		t.Fatalf("escrow_id = %q", esc)
	}
	// Non-upgrade GET is rejected by the owned handler (400), proving
	// the route is registered only when wired.
	code, _, _ = tp0081Do(t, h, http.MethodGet, ts.URL+"/v1/realtime?session_id="+id, h.vkeyRaw, nil, "")
	if code != http.StatusBadRequest {
		t.Fatalf("plain GET = %d, want 400", code)
	}
}

func TestTPIMP0082DirectDenied422ThroughServer(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0082Server(t, h, realtime.PolicyRequirements{
		AllowDirectEphemeralBroker:  true,
		RequireInlineFrameDLP:       true,
		RequireMidSessionRevocation: true,
	})
	code, _, raw := tp0081Do(t, h, http.MethodPost, ts.URL+"/v1/realtime/sessions", h.vkeyRaw,
		[]byte(`{"mode":"DIRECT_EPHEMERAL_BROKER","model":"rt-model","max_session_duration_ms":1800000}`), "application/json")
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("direct create = %d body=%s", code, raw)
	}
	if !strings.Contains(string(raw), "realtime_direct_mode_capability_mismatch") {
		t.Fatalf("body = %s, want canonical mismatch code", raw)
	}
	if !strings.Contains(string(raw), "inline_frame_dlp_unenforceable_in_direct_mode") {
		t.Fatalf("body = %s, want unsatisfied controls listed", raw)
	}
}
