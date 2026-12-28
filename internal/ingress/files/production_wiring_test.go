// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package files_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// TP-IMP-0084-FINDING-001 regression (PAND-177): the files broker
// wired to the production DB audit logger (serve.go) must answer
// DLP-denied uploads with canonical 422 staged_file_dlp_quarantined
// and clean uploads with READY — never HTTP 500 from an empty
// staging audit ActorID. The validation-free fixtures in
// files_test.go masked this defect.

func newDBLoggerEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	nowMs := int64(1_700_000_000_000)
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "files-prod.db"),
		NowMs:  func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "files-prod-org", DisplayName: "Files Prod Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "files-prod-proj", DisplayName: "Files Prod Proj"})
	if err != nil {
		t.Fatal(err)
	}
	logger, err := audit.NewLogger(audit.LoggerConfig{DB: st.RawDB(), NowMs: func() int64 { return nowMs }})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		RootDir:       filepath.Join(t.TempDir(), "staged"),
		Wrapper:       &fakeWrapper{db: st.RawDB(), key: key},
		Audit:         logger,
		NowMs:         func() int64 { return nowMs },
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e := &env{store: store, orgID: org.ID, projID: proj.ID}
	e.auth = &fakeAuth{scope: files.Scope{OrgID: org.ID, ProjectID: proj.ID, EnvID: "env_01", VirtualKeyID: "vky_01"}}
	e.handler, err = files.NewHandler(files.Handler{
		Store: store, Auth: e.auth,
		Guard: idempotency.NewGuard(idempotency.Config{NowMs: func() int64 { return nowMs }}),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.mux = http.NewServeMux()
	e.mux.HandleFunc("POST /v1/files", e.handler.Upload)
	return e
}

func TestUploadSecretQuarantined422UnderDBLogger(t *testing.T) {
	e := newDBLoggerEnv(t)
	payload := strings.Repeat("a", 10) + " sk-" + strings.Repeat("b", 24) + "\n" + strings.Repeat("c", 3000)
	rec := e.upload(t, "head.jsonl", "batch", []byte(payload), "")
	if rec.Code != http.StatusUnprocessableEntity || decodeErrCode(t, rec) != "staged_file_dlp_quarantined" {
		t.Fatalf("secret upload under DB logger = %d code=%s body=%s, want 422 staged_file_dlp_quarantined",
			rec.Code, decodeErrCode(t, rec), rec.Body.String())
	}
}

func TestUploadCleanReadyUnderDBLogger(t *testing.T) {
	e := newDBLoggerEnv(t)
	data := []byte("{\"custom_id\":\"a\",\"body\":{}}\n")
	rec := e.upload(t, "in.jsonl", "batch", data, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("clean upload under DB logger = %d body=%s, want 200 READY", rec.Code, rec.Body.String())
	}
	var body struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body.ID, "fil_") || body.Status != "READY" {
		t.Fatalf("clean upload resource = %+v, want fil_ READY", body)
	}
}
