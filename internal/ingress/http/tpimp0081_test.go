// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/batch"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// tpimp0081Pricer is a deterministic fake pricer for adapter coverage
// (production pricing math is covered in internal/ingress/batch).
type tpimp0081Pricer struct{}

func (tpimp0081Pricer) EstimateItem(context.Context, batch.Scope, string, []byte) (string, string, fixedpoint.Uint128Pico, error) {
	p, err := fixedpoint.FromUint64(2_000_000).Add(fixedpoint.FromUint64(fixedpoint.PicosPerMicro))
	return "rcv_test000000000000000001", "conn_batch_01", p, err
}

func (tpimp0081Pricer) ItemCost(context.Context, batch.Scope, string, string, batch.Usage) (fixedpoint.Uint128Pico, bool, error) {
	return fixedpoint.FromUint64(1_000_000), false, nil
}

func tpimp0081Server(t *testing.T, h *ingressHarness) *httptest.Server {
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
	batchSvc, err := batch.NewService(batch.Service{
		DB: h.store.RawDB(), Ledger: ledgerSvc, Staging: stagingStore,
		Pricer: tpimp0081Pricer{}, Scanner: files.GuardrailTextScanner{},
		Audit: h.audit, NowMs: nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := idempotency.NewGuard(idempotency.Config{DB: h.store.RawDB(), NowMs: nowFn})
	filesAuth := ingresshttp.NewStagedFilesAuthenticator()
	batchAuth := ingresshttp.NewStagedBatchAuthenticator()
	filesHandler, err := files.NewHandler(files.Handler{Store: stagingStore, Auth: filesAuth, Guard: guard})
	if err != nil {
		t.Fatal(err)
	}
	batchHandler, err := batch.NewHandler(batch.Handler{Svc: batchSvc, Auth: batchAuth, Guard: guard})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots: h.snapshots, Broker: h.broker, PluginsDir: h.pluginsD,
		Audit: h.audit, NowMs: nowFn,
		FilesHandler: filesHandler, BatchHandler: batchHandler,
	})
	if err != nil {
		t.Fatal(err)
	}
	filesAuth.Bind(srv)
	batchAuth.Bind(srv)
	ts := httptest.NewServer(srv)
	t.Cleanup(func() { _ = srv.Close(context.Background()); ts.Close() })
	return ts
}

func tpimp0081Upload(t *testing.T, h *ingressHarness, baseURL string, data []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("purpose", "batch"); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", "in.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	code, body, _ := tp0081Do(t, h, http.MethodPost, baseURL+"/v1/files", h.vkeyRaw, buf.Bytes(), mw.FormDataContentType())
	return code, body
}

func tp0081Do(t *testing.T, h *ingressHarness, method, url, rawKey string, body []byte, contentType string) (int, map[string]any, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if rawKey != "" {
		req.Header.Set("Authorization", "Bearer "+rawKey)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, out, raw
}

func TestTPIMP0081UnauthenticatedFilesRejected401(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0081Server(t, h)
	code, body, _ := tp0081Do(t, h, http.MethodGet, ts.URL+"/v1/files", "", nil, "")
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /v1/files = %d body=%v, want 401", code, body)
	}
}

// End-to-end through the real auth adapter + vault FileDEK wrap:
// multipart upload seals + scans to READY, content round-trips, and a
// batch over the file queues with a durable escrow.
func TestTPIMP0081FilesAndBatchEndToEnd(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0081Server(t, h)
	data := []byte("{\"custom_id\":\"a\",\"body\":{\"model\":\"acme/chat-1\",\"messages\":[]}}\n")
	code, body := tpimp0081Upload(t, h, ts.URL, data)
	if code != http.StatusOK {
		t.Fatalf("upload = %d body=%v", code, body)
	}
	fileID, _ := body["id"].(string)
	if !strings.HasPrefix(fileID, "fil_") || body["status"] != "READY" {
		t.Fatalf("upload resource = %v", body)
	}

	_, _, rawContent := tp0081Do(t, h, http.MethodGet, ts.URL+"/v1/files/"+fileID+"/content", h.vkeyRaw, nil, "")
	if string(rawContent) != string(data) {
		t.Fatalf("content = %q, want %q", string(rawContent), string(data))
	}

	batchBody := []byte(`{"input_file_id":"` + fileID + `","endpoint":"/v1/chat/completions","completion_window":"24h"}`)
	code2, batchBodyResp, _ := tp0081Do(t, h, http.MethodPost, ts.URL+"/v1/batches", h.vkeyRaw, batchBody, "application/json")
	if code2 != http.StatusOK {
		t.Fatalf("batch create = %d body=%v", code2, batchBodyResp)
	}
	batchID, _ := batchBodyResp["id"].(string)
	if !strings.HasPrefix(batchID, "bat_") || batchBodyResp["status"] != "QUEUED" {
		t.Fatalf("batch resource = %v", batchBodyResp)
	}
}

func TestTPIMP0081NilHandlersRoutesAbsent(t *testing.T) {
	h := setupIngressHarness(t, 0)
	resp := doIngressReq(t, h, http.MethodGet, "/v1/files", h.vkeyRaw, nil, nil)
	code, _, body := readJSONResp(t, resp)
	if code != http.StatusNotFound {
		t.Fatalf("unwired /v1/files = %d body=%v, want 404 route absent", code, body)
	}
}
