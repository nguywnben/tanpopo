// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// tpimp0083Pricer is a deterministic fake pricer for adapter
// coverage (production pricing math is covered in
// internal/ingress/media + internal/finops/pricing).
type tpimp0083Pricer struct{}

func tpimp0083Pico(micros uint64) fixedpoint.Uint128Pico {
	p, _ := fixedpoint.FromUint64(micros).MulU64(fixedpoint.PicosPerMicro)
	return p
}

func (tpimp0083Pricer) EstimateImage(context.Context, media.Scope, string, uint64, uint64) (string, string, fixedpoint.Uint128Pico, error) {
	return "rcv_test000000000000000001", "conn_media_01", tpimp0083Pico(1000), nil
}
func (tpimp0083Pricer) ImageCost(context.Context, media.Scope, string, uint64, uint64) (fixedpoint.Uint128Pico, error) {
	return tpimp0083Pico(500), nil
}
func (tpimp0083Pricer) EstimateVideo(context.Context, media.Scope, string, int64) (string, string, fixedpoint.Uint128Pico, error) {
	return "rcv_test000000000000000001", "conn_media_01", tpimp0083Pico(1000), nil
}
func (tpimp0083Pricer) VideoCost(context.Context, media.Scope, string, string, int64) (fixedpoint.Uint128Pico, error) {
	return tpimp0083Pico(500), nil
}
func (tpimp0083Pricer) EstimateTTS(context.Context, media.Scope, string, uint64) (string, string, fixedpoint.Uint128Pico, error) {
	return "rcv_test000000000000000001", "conn_media_01", tpimp0083Pico(1000), nil
}
func (tpimp0083Pricer) TTSCost(context.Context, media.Scope, string, uint64) (fixedpoint.Uint128Pico, error) {
	return tpimp0083Pico(500), nil
}
func (tpimp0083Pricer) EstimateAudio(context.Context, media.Scope, string, int64) (string, string, fixedpoint.Uint128Pico, error) {
	return "rcv_test000000000000000001", "conn_media_01", tpimp0083Pico(1000), nil
}
func (tpimp0083Pricer) AudioCost(context.Context, media.Scope, string, int64) (fixedpoint.Uint128Pico, error) {
	return tpimp0083Pico(500), nil
}
func (tpimp0083Pricer) EstimateOCR(context.Context, media.Scope, string, uint64, uint64) (string, string, fixedpoint.Uint128Pico, error) {
	return "rcv_test000000000000000001", "conn_media_01", tpimp0083Pico(1000), nil
}
func (tpimp0083Pricer) OCRCost(context.Context, media.Scope, string, uint64, uint64) (fixedpoint.Uint128Pico, error) {
	return tpimp0083Pico(500), nil
}

// tpimp0083ScannerAdapter mirrors the cmd/tanpopo wiring adapter.
type tpimp0083ScannerAdapter struct{ inner *files.Handler }

func (a tpimp0083ScannerAdapter) ScanStaged(ctx context.Context, scope media.Scope, rec *staging.FileRecord) (*media.StagedScanResult, *media.ScanViolation) {
	res, viol := a.inner.ScanStaged(ctx, files.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, rec)
	if viol != nil {
		return nil, &media.ScanViolation{Kind: viol.Kind, Message: viol.Message}
	}
	return &media.StagedScanResult{MIMEType: res.MIMEType, SHA256Hex: res.SHA256Hex}, nil
}

func tpimp0083Server(t *testing.T, h *ingressHarness, wireMedia bool) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	nowFn := func() int64 { return h.clk.Now().UnixMilli() }
	stagingStore, err := staging.NewStore(staging.Config{
		DB: h.store.RawDB(), RootDir: filepath.Join(t.TempDir(), "staged"),
		Wrapper: files.VaultDEKWrapper{Vault: h.vault},
		Audit:   h.audit, NowMs: nowFn,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stagingStore.Close() })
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
	guard := idempotency.NewGuard(idempotency.Config{DB: h.store.RawDB(), NowMs: nowFn})
	filesAuth := ingresshttp.NewStagedFilesAuthenticator()
	filesHandler, err := files.NewHandler(files.Handler{Store: stagingStore, Auth: filesAuth, Guard: guard})
	if err != nil {
		t.Fatal(err)
	}
	var mediaHandler *media.Handler
	mediaAuth := ingresshttp.NewMediaAuthenticator()
	if wireMedia {
		mediaSvc, err := media.NewService(media.Service{
			DB: h.store.RawDB(), Ledger: ledgerSvc, Staging: stagingStore,
			Pricer: tpimp0083Pricer{}, Scanner: files.GuardrailTextScanner{},
			// Upstream intentionally nil (DEV-0083-A): sync dispatch
			// fails closed 503 pre-escrow.
		})
		if err != nil {
			t.Fatal(err)
		}
		mediaHandler, err = media.NewHandler(media.Handler{
			Svc: mediaSvc, Auth: mediaAuth, Guard: guard,
			Staging: stagingStore,
			Scanner: tpimp0083ScannerAdapter{inner: filesHandler},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots: h.snapshots, Broker: h.broker, PluginsDir: h.pluginsD,
		Audit: h.audit, NowMs: nowFn,
		MediaHandler: mediaHandler,
	})
	if err != nil {
		t.Fatal(err)
	}
	if wireMedia {
		mediaAuth.Bind(srv)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(func() { _ = srv.Close(context.Background()); ts.Close() })
	return ts
}

var tpimp0083Routes = []struct{ method, path string }{
	{http.MethodPost, "/v1/images/generations"},
	{http.MethodPost, "/v1/images/edits"},
	{http.MethodPost, "/v1/videos"},
	{http.MethodGet, "/v1/videos/tpv_01J9V00000000000000000000"},
	{http.MethodPost, "/v1/videos/tpv_01J9V00000000000000000000/cancel"},
	{http.MethodGet, "/v1/videos/tpv_01J9V00000000000000000000/content"},
	{http.MethodPost, "/v1/audio/speech"},
	{http.MethodPost, "/v1/audio/transcriptions"},
	{http.MethodPost, "/v1/audio/translations"},
	{http.MethodPost, "/v1/ocr"},
}

func TestTPIMP0083RoutesAbsentWhenUnwired(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0083Server(t, h, false)
	for _, route := range tpimp0083Routes {
		req, err := http.NewRequest(route.method, ts.URL+route.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s unwired = %d, want 404 route absent", route.method, route.path, resp.StatusCode)
		}
	}
}

func TestTPIMP0083GenerationsThroughServerFailsClosedUnwired(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0083Server(t, h, true)
	code, body, _ := tp0081Do(t, h, http.MethodPost, ts.URL+"/v1/images/generations", h.vkeyRaw,
		[]byte(`{"model":"img-model","prompt":"a fox","size":"1024x1024","n":1}`), "application/json")
	if code == http.StatusNotFound {
		t.Fatalf("generations route absent when wired (404): %v", body)
	}
	// With the harness key's route allowlist the request either
	// passes auth+grants and fails closed at the unwired upstream
	// (503 media_upstream_unwired, DEV-0083-A), or is denied earlier
	// by the pre-existing route allowlist (403). Both are fail-closed
	// before any escrow/upstream byte; the precise grant derivation
	// is covered by the internal grants test + media handler tests.
	if code != http.StatusServiceUnavailable && code != http.StatusForbidden {
		t.Fatalf("generations = %d body=%v, want fail-closed 503/403", code, body)
	}
}

func TestTPIMP0083MediaAuthenticatorUnboundFailsClosed(t *testing.T) {
	auth := ingresshttp.NewMediaAuthenticator()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	_, _, ok := auth.Authenticate(rec, req, "/v1/images/generations")
	if ok {
		t.Fatal("unbound authenticator must fail closed")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unbound status = %d, want 500 fail-closed", rec.Code)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "internal_error" {
		t.Fatalf("code = %s, want internal_error", body.Error.Code)
	}
}
