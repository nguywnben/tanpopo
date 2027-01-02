// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

type filesScannerAdapter struct{ inner *files.Handler }

func (a filesScannerAdapter) ScanStaged(ctx context.Context, scope media.Scope, rec *staging.FileRecord) (*media.StagedScanResult, *media.ScanViolation) {
	res, viol := a.inner.ScanStaged(ctx, files.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, rec)
	if viol != nil {
		return nil, &media.ScanViolation{Kind: viol.Kind, Message: viol.Message}
	}
	return &media.StagedScanResult{MIMEType: res.MIMEType, SHA256Hex: res.SHA256Hex}, nil
}

type fakeStagedScanner struct{ calls int }

func (f *fakeStagedScanner) ScanStaged(_ context.Context, _ media.Scope, rec *staging.FileRecord) (*media.StagedScanResult, *media.ScanViolation) {
	f.calls++
	mime := "application/octet-stream"
	switch {
	case strings.HasSuffix(rec.FilenameSanitized, ".png"):
		mime = "image/png"
	case strings.HasSuffix(rec.FilenameSanitized, ".wav"):
		mime = "audio/wav"
	case strings.HasSuffix(rec.FilenameSanitized, ".pdf"):
		mime = "application/pdf"
	case strings.HasSuffix(rec.FilenameSanitized, ".mp4"):
		mime = "video/mp4"
	}
	sha := rec.PlaintextSHA256
	if sha == "" {
		sha = strings.Repeat("0", 64)
	}
	return &media.StagedScanResult{MIMEType: mime, SHA256Hex: sha}, nil
}

type fixedAuth struct{ scope media.Scope }

func (a fixedAuth) Authenticate(_ http.ResponseWriter, _ *http.Request, _ string) (media.Scope, func(), bool) {
	return a.scope, func() {}, true
}

type fixedFilesAuth struct{}

func (fixedFilesAuth) Authenticate(_ http.ResponseWriter, _ *http.Request, _ string) (files.Scope, func(), bool) {
	return files.Scope{}, func() {}, true
}

func mediaHandler(t *testing.T, env *mediaEnv, scope media.Scope) *media.Handler {
	return mediaHandlerWithScanner(t, env, scope, &fakeStagedScanner{})
}

func mediaHandlerWithScanner(t *testing.T, env *mediaEnv, scope media.Scope, scanner media.StagedFileScanner) *media.Handler {
	t.Helper()
	h, err := media.NewHandler(media.Handler{
		Svc: env.svc, Auth: fixedAuth{scope: scope},
		Guard:   idempotency.NewGuard(idempotency.Config{NowMs: func() int64 { return env.nowMs }}),
		Staging: env.store, Scanner: scanner,
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func mediaMux(h *media.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", h.GenerateImages)
	mux.HandleFunc("POST /v1/images/edits", h.EditImages)
	mux.HandleFunc("POST /v1/videos", h.CreateVideo)
	mux.HandleFunc("GET /v1/videos/{videoId}", h.GetVideo)
	mux.HandleFunc("POST /v1/videos/{videoId}/cancel", h.CancelVideo)
	mux.HandleFunc("GET /v1/videos/{videoId}/content", h.VideoContent)
	mux.HandleFunc("POST /v1/audio/speech", h.Speech)
	mux.HandleFunc("POST /v1/audio/transcriptions", h.Transcriptions)
	mux.HandleFunc("POST /v1/audio/translations", h.Translations)
	mux.HandleFunc("POST /v1/ocr", h.OCR)
	return mux
}

func decodeBodyErr(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body: %v (%s)", err, rec.Body.String())
	}
	return body.Error.Code, body.Error.Message
}

func TestHandlerEditMultipartStreamsAndProvenance(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	h := mediaHandler(t, env, scope)
	mux := mediaMux(h)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	// AC-128-01: 12 MiB PNG streams through the host staging store.
	image := pngBytes(1024, 1024, 12<<20)
	pw, _ := mw.CreateFormFile("image", "source.png")
	if _, err := pw.Write(image); err != nil {
		t.Fatal(err)
	}
	mask := pngBytes(1024, 1024, 4096)
	pw, _ = mw.CreateFormFile("mask", "mask.png")
	if _, err := pw.Write(mask); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"prompt": "make it night", "model": "img-model", "size": "1024x1024", "n": "1",
	} {
		_ = mw.WriteField(k, v)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Tanpopo-Synthetic-Provenance", "true")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		code, msg := decodeBodyErr(t, rec)
		t.Fatalf("edit = %d code=%s msg=%s body=%s", rec.Code, code, msg, rec.Body.String())
	}
	if got := rec.Header().Get("X-Tanpopo-Synthetic-Provenance"); got != "true" {
		t.Fatalf("provenance header = %q, want true (opt-in attached)", got)
	}
	if env.upstream.editedCalls != 1 || env.upstream.editImageSize != 12<<20 {
		t.Fatalf("upstream edit calls=%d size=%d, want 1 call with 12MiB staged image", env.upstream.editedCalls, env.upstream.editImageSize)
	}
}

func TestHandlerTTSBinaryHeaders(t *testing.T) {
	env := newMediaEnv(t)
	env.upstream.speechAudio = []byte("opus-stream-bytes")
	h := mediaHandler(t, env, fullScope())
	mux := mediaMux(h)
	text := strings.Repeat("é", 1200) + strings.Repeat("a", 1200)
	body, _ := json.Marshal(map[string]any{
		"model": "tts-model", "input": text, "voice": "alloy", "response_format": "opus", "stream": true,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/speech", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		code, msg := decodeBodyErr(t, rec)
		t.Fatalf("speech = %d code=%s msg=%s", rec.Code, code, msg)
	}
	if rec.Body.String() != "opus-stream-bytes" {
		t.Fatalf("audio body = %q", rec.Body.String())
	}
	if got := rec.Header().Get("X-Tanpopo-TTS-Utf8-Chars"); got != "2400" {
		t.Fatalf("tts chars header = %q, want 2400", got)
	}
	if got := rec.Header().Get("X-Tanpopo-Settled-Pico-Str"); got != "36000" {
		t.Fatalf("settled header = %q, want 36000", got)
	}
}

func TestHandlerModalityForbidden403(t *testing.T) {
	env := newMediaEnv(t)
	scope := scopeWithGrants(media.GrantAudioTranscription) // transcription-only (AC-128-05)
	h := mediaHandler(t, env, scope)
	mux := mediaMux(h)
	body, _ := json.Marshal(map[string]any{"model": "img-model", "prompt": "fox", "size": "1024x1024", "n": 1})
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if code, _ := decodeBodyErr(t, rec); code != "modality_forbidden" {
		t.Fatalf("code = %s, want modality_forbidden", code)
	}
	if n := env.escrowCount(t); n != 0 {
		t.Fatalf("escrow rows = %d, want 0 (zero spend)", n)
	}
}

func TestHandlerOCRRemoteURLDisabled(t *testing.T) {
	env := newMediaEnv(t)
	h := mediaHandler(t, env, fullScope())
	mux := mediaMux(h)
	body, _ := json.Marshal(map[string]any{
		"model": "ocr-model", "document_url": "http://169.254.169.254/latest/meta-data/",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/ocr", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if code, _ := decodeBodyErr(t, rec); code != "remote_document_url_disabled" {
		t.Fatalf("code = %s, want remote_document_url_disabled (AC-129-03)", code)
	}
	if env.upstream.ocrCalls != 0 || env.escrowCount(t) != 0 {
		t.Fatal("remote URL rejection must precede fetch/dispatch/spend")
	}
}

func TestHandlerOCRInlineBase64(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	env.upstream.ocrResult = media.OCRUpstreamResult{
		Pages: []media.OCRPageUpstream{
			{Page: 1, Markdown: "first"},
			{Page: 2, Markdown: "second"},
		},
		PagesProcessed: 2,
	}
	filesH, ferr := files.NewHandler(files.Handler{Store: env.store, Auth: fixedFilesAuth{}})
	if ferr != nil {
		t.Fatal(ferr)
	}
	h := mediaHandlerWithScanner(t, env, scope, filesScannerAdapter{inner: filesH})
	mux := mediaMux(h)
	body, _ := json.Marshal(map[string]any{
		"model":           "ocr-model",
		"document_base64": base64.StdEncoding.EncodeToString(pdfBytes(2)),
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/ocr", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		code, msg := decodeBodyErr(t, rec)
		t.Fatalf("ocr = %d code=%s msg=%s body=%s", rec.Code, code, msg, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"pages_processed":2`) {
		t.Fatalf("body = %s, want pages_processed 2", rec.Body.String())
	}
}

func TestHandlerVideoCreatePollContent(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	h := mediaHandler(t, env, scope)
	mux := mediaMux(h)
	body, _ := json.Marshal(map[string]any{
		"model": "vid-model", "prompt": "waves", "duration_ms": 8000, "resolution": "1080p",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		code, msg := decodeBodyErr(t, rec)
		t.Fatalf("create video = %d code=%s msg=%s body=%s", rec.Code, code, msg, rec.Body.String())
	}
	var created struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "tpv_") {
		t.Fatalf("id = %q, want tpv_ handle", created.ID)
	}
	if _, err := env.svc.BeginVideoRender(context.Background(), scope, created.ID); err != nil {
		t.Fatal(err)
	}
	out := stageReady(t, env, scope, staging.PurposeVision, "render.mp4", "video/mp4", []byte("fake-mp4-bytes"))
	if _, err := env.svc.FinalizeVideoJob(context.Background(), scope, created.ID, media.FinalizeVideoRequest{
		Model: "vid-model", Outcome: media.StateCompleted,
		RenderedDurationMs: 8000, UsageKnown: true, StagedOutputFileID: out.ID,
	}); err != nil {
		t.Fatal(err)
	}
	getReq := httptest.NewRequest(http.MethodGet, "/v1/videos/"+created.ID, nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"state":"COMPLETED"`) {
		t.Fatalf("poll = %d body=%s", getRec.Code, getRec.Body.String())
	}
	contentReq := httptest.NewRequest(http.MethodGet, "/v1/videos/"+created.ID+"/content", nil)
	contentRec := httptest.NewRecorder()
	mux.ServeHTTP(contentRec, contentReq)
	if contentRec.Code != http.StatusOK || contentRec.Body.String() != "fake-mp4-bytes" {
		t.Fatalf("content = %d body=%q", contentRec.Code, contentRec.Body.String())
	}
	if got := contentRec.Header().Get("X-Tanpopo-Synthetic-Provenance"); got != "true" {
		t.Fatalf("content provenance header = %q, want true on retrieval", got)
	}
}

func TestHandlerTranscriptionMultipartWAVProbe(t *testing.T) {
	env := newMediaEnv(t)
	h := mediaHandler(t, env, fullScope())
	mux := mediaMux(h)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	pw, _ := mw.CreateFormFile("file", "call.wav")
	if _, err := pw.Write(wavBytes(8000, 1, 16, 900_000)); err != nil {
		t.Fatal(err)
	}
	_ = mw.WriteField("model", "whisper-model")
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		code, msg := decodeBodyErr(t, rec)
		t.Fatalf("transcribe = %d code=%s msg=%s body=%s", rec.Code, code, msg, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"duration_ms":900000`) {
		t.Fatalf("body = %s, want WAV-probed duration 900000 on hold+settle", rec.Body.String())
	}
	_ = io.Discard
}
