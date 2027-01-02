// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package files_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

type fakeWrapper struct {
	db  *sql.DB
	key []byte
}

func (w *fakeWrapper) ensurePEK(ctx context.Context, orgID, projectID string, now int64) error {
	if _, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, created_at_ms, rotated_at_ms) VALUES (?, 'kek-test', X'00', X'00', ?, ?)`, orgID, now, now); err != nil {
		return err
	}
	_, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, created_at_ms, rotated_at_ms) VALUES (?, ?, X'00', X'00', ?, ?)`, orgID, projectID, now, now)
	return err
}

func (w *fakeWrapper) WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) ([]byte, int64, error) {
	if err := w.ensurePEK(ctx, orgID, projectID, 1_700_000_000_000); err != nil {
		return nil, 0, err
	}
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, 0, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, 0, err
	}
	return gcm.Seal(nil, nil, fileDEK, []byte("test-wrap:"+orgID+":"+projectID+":"+fileID)), 1, nil
}

func (w *fakeWrapper) UnwrapFileDEK(_ context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, wrapped, []byte("test-wrap:"+orgID+":"+projectID+":"+fileID))
}

type fakeAuth struct{ scope files.Scope }

func (a *fakeAuth) Authenticate(_ http.ResponseWriter, _ *http.Request, _ string) (files.Scope, func(), bool) {
	return a.scope, func() {}, true
}

type env struct {
	handler *files.Handler
	store   *staging.Store
	auth    *fakeAuth
	orgID   string
	projID  string
	projB   string
	purged  []string
	mux     *http.ServeMux
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	nowMs := int64(1_700_000_000_000)
	dbPath := filepath.Join(t.TempDir(), "files.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: func() int64 { return nowMs }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "files-org", DisplayName: "Files Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "files-proj", DisplayName: "Files Proj"})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "files-proj-b", DisplayName: "Files Proj B"})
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
		NowMs:         func() int64 { return nowMs },
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e := &env{store: store, orgID: org.ID, projID: proj.ID, projB: projB.ID}
	e.auth = &fakeAuth{scope: files.Scope{OrgID: org.ID, ProjectID: proj.ID, EnvID: "env_01", VirtualKeyID: "vky_01"}}
	e.handler, err = files.NewHandler(files.Handler{
		Store: store, Auth: e.auth,
		Guard: idempotency.NewGuard(idempotency.Config{NowMs: func() int64 { return nowMs }}),
		Purger: staging.PurgerFunc(func(_ context.Context, _, _, _ string, refs []string) error {
			e.purged = append(e.purged, refs...)
			return nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.mux = http.NewServeMux()
	e.mux.HandleFunc("POST /v1/files", e.handler.Upload)
	e.mux.HandleFunc("GET /v1/files", e.handler.List)
	e.mux.HandleFunc("GET /v1/files/{fileId}", e.handler.GetFile)
	e.mux.HandleFunc("DELETE /v1/files/{fileId}", e.handler.Delete)
	e.mux.HandleFunc("GET /v1/files/{fileId}/content", e.handler.Content)
	e.mux.HandleFunc("POST /v1/uploads", e.handler.CreateUpload)
	e.mux.HandleFunc("PUT /v1/uploads/{fileId}/chunks", e.handler.AppendChunk)
	e.mux.HandleFunc("POST /v1/uploads/{fileId}/complete", e.handler.CompleteUpload)
	return e
}

func (e *env) do(t *testing.T, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *env) upload(t *testing.T, filename, purpose string, data []byte, idemKey string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("purpose", purpose); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": mw.FormDataContentType()}
	if idemKey != "" {
		headers["Idempotency-Key"] = idemKey
	}
	return e.do(t, http.MethodPost, "/v1/files", &buf, headers)
}

func decodeErrCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Error.Code
}

func decodeFile(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode file body %q: %v", rec.Body.String(), err)
	}
	return body
}

func TestUploadCleanJSONLReadyAndContentRoundTrip(t *testing.T) {
	e := newEnv(t)
	data := []byte("{\"custom_id\":\"a\",\"body\":{\"model\":\"m\"}}\n{\"custom_id\":\"b\",\"body\":{\"model\":\"m\"}}\n")
	rec := e.upload(t, "in.jsonl", "batch", data, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeFile(t, rec)
	id, _ := body["id"].(string)
	if !strings.HasPrefix(id, "fil_") || body["status"] != "READY" {
		t.Fatalf("resource = %v, want fil_ READY", body)
	}
	content := e.do(t, http.MethodGet, "/v1/files/"+id+"/content", nil, nil)
	if content.Code != http.StatusOK || !bytes.Equal(content.Body.Bytes(), data) {
		t.Fatalf("content = %d %q", content.Code, content.Body.String())
	}
}

func TestUploadHeadSecretBeyond512BQuarantined(t *testing.T) {
	e := newEnv(t)
	// SA C1 regression: secret at offset 10 in a >512 B file must
	// quarantine (the decryptReaderAt cache corruption blinded the
	// first 512 B to Stage-3 scanning on the pre-remediation head).
	payload := strings.Repeat("a", 10) + " sk-" + strings.Repeat("b", 24) + "\n" + strings.Repeat("c", 3000)
	rec := e.upload(t, "head.jsonl", "batch", []byte(payload), "")
	if rec.Code != http.StatusUnprocessableEntity || decodeErrCode(t, rec) != "staged_file_dlp_quarantined" {
		t.Fatalf("head-secret upload = %d code=%s body=%s", rec.Code, decodeErrCode(t, rec), rec.Body.String())
	}
	if len(e.purged) != 0 {
		t.Fatalf("upstream purge called with %v; quarantined upload must never egress", e.purged)
	}
}

func TestUploadSecretSplitAcrossChunkBoundaryQuarantined(t *testing.T) {
	e := newEnv(t)
	// Secret straddles the 65,536-byte frame boundary: 4 KiB overlap must catch it.
	payload := strings.Repeat("a", 65529) + " sk-" + strings.Repeat("b", 24) + "\n" + strings.Repeat("c", 1000)
	rec := e.upload(t, "in.jsonl", "batch", []byte(payload), "")
	if rec.Code != http.StatusUnprocessableEntity || decodeErrCode(t, rec) != "staged_file_dlp_quarantined" {
		t.Fatalf("split-secret upload = %d code=%s body=%s", rec.Code, decodeErrCode(t, rec), rec.Body.String())
	}
	if len(e.purged) != 0 {
		t.Fatalf("upstream purge called with %v; quarantined upload must never egress", e.purged)
	}
	// PEM private key also quarantines.
	pem := []byte("{\"k\":\"-----BEGIN RSA PRIVATE " + "KEY-----\\nMIIEowIBAAKCAQEA\"}\n")
	rec2 := e.upload(t, "key.jsonl", "batch", pem, "")
	if rec2.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pem upload = %d body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestUploadDisguisedExecutableAndBombsRejected(t *testing.T) {
	e := newEnv(t)
	exe := append([]byte("MZ\x90\x00"), bytes.Repeat([]byte{0x01}, 512)...)
	rec := e.upload(t, "innocent.pdf", "vision", exe, "")
	if rec.Code != http.StatusUnsupportedMediaType || decodeErrCode(t, rec) != "unsupported_media_type" {
		t.Fatalf("exe upload = %d code=%s body=%s", rec.Code, decodeErrCode(t, rec), rec.Body.String())
	}
	// Zip bomb: 1001 entries exceeds the 1,000 entry cap.
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	for i := 0; i < 1001; i++ {
		w, err := zw.Create("f.txt")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("x"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	rec2 := e.upload(t, "a.zip", "assistants", zb.Bytes(), "")
	if rec2.Code != http.StatusUnprocessableEntity {
		t.Fatalf("zip bomb = %d body=%s", rec2.Code, rec2.Body.String())
	}
	// Gzip ratio bomb: 1 MiB of zeros compresses ~1000:1.
	var gb bytes.Buffer
	gw := gzip.NewWriter(&gb)
	if _, err := gw.Write(bytes.Repeat([]byte{0}, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	rec3 := e.upload(t, "a.gz", "assistants", gb.Bytes(), "")
	if rec3.Code != http.StatusUnprocessableEntity {
		t.Fatalf("gzip bomb = %d body=%s", rec3.Code, rec3.Body.String())
	}
}

func TestCrossProjectProbeAndQuarantinedContentErrors(t *testing.T) {
	e := newEnv(t)
	data := []byte("{\"a\":1}\n")
	rec := e.upload(t, "in.jsonl", "batch", data, "")
	id, _ := decodeFile(t, rec)["id"].(string)
	e.auth.scope.ProjectID = e.projB
	probe := e.do(t, http.MethodGet, "/v1/files/"+id, nil, nil)
	if probe.Code != http.StatusNotFound {
		t.Fatalf("cross-project get = %d, want 404", probe.Code)
	}
	e.auth.scope.ProjectID = e.projID
	// Quarantine the file via a fresh DLP hit, then content is unusable.
	bad := e.upload(t, "bad.jsonl", "batch", []byte("{\"k\":\"-----BEGIN PRIVATE "+"KEY-----\"}\n"), "")
	if bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad upload = %d", bad.Code)
	}
	// Find quarantined id via list.
	list := e.do(t, http.MethodGet, "/v1/files", nil, nil)
	var listBody struct {
		Data []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	var qid string
	for _, row := range listBody.Data {
		if row.Status == "QUARANTINED_DLP" {
			qid = row.ID
		}
	}
	if qid == "" {
		t.Fatalf("no quarantined file in list: %s", list.Body.String())
	}
	content := e.do(t, http.MethodGet, "/v1/files/"+qid+"/content", nil, nil)
	if content.Code != http.StatusUnprocessableEntity || decodeErrCode(t, content) != "quarantined_file_unusable" {
		t.Fatalf("quarantined content = %d code=%s", content.Code, decodeErrCode(t, content))
	}
}

func TestResumableUploadSessionAndOffsetGuard(t *testing.T) {
	e := newEnv(t)
	create := e.do(t, http.MethodPost, "/v1/uploads", strings.NewReader(`{"filename":"r.jsonl","purpose":"batch"}`), map[string]string{"Content-Type": "application/json"})
	if create.Code != http.StatusOK {
		t.Fatalf("create upload = %d body=%s", create.Code, create.Body.String())
	}
	id, _ := decodeFile(t, create)["id"].(string)
	bad := e.do(t, http.MethodPut, "/v1/uploads/"+id+"/chunks", strings.NewReader("x"), map[string]string{"X-Tanpopo-Chunk-Index": "5"})
	if bad.Code != http.StatusConflict {
		t.Fatalf("bad offset = %d body=%s", bad.Code, bad.Body.String())
	}
	c0 := e.do(t, http.MethodPut, "/v1/uploads/"+id+"/chunks", strings.NewReader("part-one-"), map[string]string{"X-Tanpopo-Chunk-Index": "0"})
	if c0.Code != http.StatusOK {
		t.Fatalf("chunk0 = %d body=%s", c0.Code, c0.Body.String())
	}
	c1 := e.do(t, http.MethodPut, "/v1/uploads/"+id+"/chunks", strings.NewReader("part-two"), map[string]string{"X-Tanpopo-Chunk-Index": "1", "X-Tanpopo-Chunk-Final": "true"})
	if c1.Code != http.StatusOK {
		t.Fatalf("chunk1 = %d body=%s", c1.Code, c1.Body.String())
	}
	complete := e.do(t, http.MethodPost, "/v1/uploads/"+id+"/complete", nil, nil)
	if complete.Code != http.StatusOK || decodeFile(t, complete)["status"] != "READY" {
		t.Fatalf("complete = %d body=%s", complete.Code, complete.Body.String())
	}
	content := e.do(t, http.MethodGet, "/v1/files/"+id+"/content", nil, nil)
	if content.Body.String() != "part-one-part-two" {
		t.Fatalf("resumed content = %q", content.Body.String())
	}
}

type alwaysReferenced struct{}

func (alwaysReferenced) HasActiveReferences(context.Context, staging.Scope, string) (bool, error) {
	return true, nil
}

// CR N1: DELETE of a file pinned by an active batch maps the
// reference fence to 409 (not 500) and leaves the file intact.
func TestDeleteReferencedFileReturns409(t *testing.T) {
	e := newEnv(t)
	e.store.SetReferenceChecker(alwaysReferenced{})
	rec := e.upload(t, "in.jsonl", "batch", []byte("{\"a\":1}\n"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("upload = %d body=%s", rec.Code, rec.Body.String())
	}
	id, _ := decodeFile(t, rec)["id"].(string)
	del := e.do(t, http.MethodDelete, "/v1/files/"+id, nil, nil)
	if del.Code != http.StatusConflict || decodeErrCode(t, del) != "file_referenced_by_active_batch" {
		t.Fatalf("delete referenced = %d code=%s body=%s", del.Code, decodeErrCode(t, del), del.Body.String())
	}
	got := e.do(t, http.MethodGet, "/v1/files/"+id, nil, nil)
	if got.Code != http.StatusOK || decodeFile(t, got)["status"] != "READY" {
		t.Fatalf("referenced file after delete = %d body=%s", got.Code, got.Body.String())
	}
}

func TestDeletePurgesUpstreamAndShreds(t *testing.T) {
	e := newEnv(t)
	rec := e.upload(t, "in.jsonl", "batch", []byte("{\"a\":1}\n"), "")
	id, _ := decodeFile(t, rec)["id"].(string)
	scope := staging.Scope{OrgID: e.orgID, ProjectID: e.projID}
	if err := e.store.RecordUpstreamRefs(context.Background(), scope, id, []string{"file-up-1"}); err != nil {
		t.Fatal(err)
	}
	del := e.do(t, http.MethodDelete, "/v1/files/"+id, nil, nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete = %d body=%s", del.Code, del.Body.String())
	}
	if len(e.purged) != 1 || e.purged[0] != "file-up-1" {
		t.Fatalf("purged = %v, want [file-up-1]", e.purged)
	}
	got := e.do(t, http.MethodGet, "/v1/files/"+id, nil, nil)
	if decodeFile(t, got)["status"] != "SHREDDED_DELETED" {
		t.Fatalf("post-delete status = %s", got.Body.String())
	}
}

func TestUploadIdempotencyReplayAndMismatch(t *testing.T) {
	e := newEnv(t)
	data := []byte("{\"a\":1}\n")
	first := e.upload(t, "in.jsonl", "batch", data, "idem-files-1")
	if first.Code != http.StatusOK {
		t.Fatalf("first = %d body=%s", first.Code, first.Body.String())
	}
	second := e.upload(t, "in.jsonl", "batch", data, "idem-files-1")
	if second.Code != http.StatusOK || decodeFile(t, second)["id"] != decodeFile(t, first)["id"] {
		t.Fatalf("replay = %d body=%s", second.Code, second.Body.String())
	}
	mismatch := e.upload(t, "other.jsonl", "batch", data, "idem-files-1")
	if mismatch.Code != http.StatusUnprocessableEntity || decodeErrCode(t, mismatch) != "payload_mismatch" {
		t.Fatalf("mismatch = %d code=%s body=%s", mismatch.Code, decodeErrCode(t, mismatch), mismatch.Body.String())
	}
}
