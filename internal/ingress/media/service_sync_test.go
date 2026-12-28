// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

func TestGenerateImageSettlesCountAndPixels(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	resp, err := env.svc.GenerateImage(context.Background(), scope, media.GenerateImageRequest{
		Model: "img-model", Prompt: "a red fox in snow", Size: "1024x1024", Quality: "hd", N: 2, Provenance: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.ImageCount != 2 || resp.ImagePixels != 2_097_152 {
		t.Fatalf("count/pixels = %d/%d", resp.ImageCount, resp.ImagePixels)
	}
	if !resp.Provenance {
		t.Fatal("provenance opt-in must be carried to the response")
	}
	// 2 * 40_000_000 picos + 2_097_152 px * 4 picos = 88_388_608 picos = 88 micros remainder 388608.
	if resp.Settlement.SettledPicoStr != "88388608" {
		t.Fatalf("settled pico str = %s, want 88388608", resp.Settlement.SettledPicoStr)
	}
	esc := env.getEscrow(t, resp.Settlement.EscrowID)
	if esc.EscrowKind != "MEDIA_ESCROW" || esc.State != ledger.EscrowStateSettledActual {
		t.Fatalf("escrow = %s/%s, want MEDIA_ESCROW/SETTLED_ACTUAL", esc.EscrowKind, esc.State)
	}
	if esc.SettledPicos.String() != "88388608" {
		t.Fatalf("escrow settled = %s, want 88388608", esc.SettledPicos)
	}
}

func TestEditImageStagesAndSettles(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	image := stageReady(t, env, scope, staging.PurposeVision, "source.png", "image/png", pngBytes(1024, 1024, 4096))
	mask := stageReady(t, env, scope, staging.PurposeVision, "mask.png", "image/png", pngBytes(1024, 1024, 2048))
	resp, err := env.svc.EditImage(context.Background(), scope, media.EditImageRequest{
		Model: "img-model", Prompt: "make it night", Size: "1024x1024", N: 1,
		ImageFileID: image.ID, MaskFileID: mask.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if env.upstream.editedCalls != 1 || env.upstream.editImageSize != 4096 || env.upstream.editMaskSize != 2048 {
		t.Fatalf("upstream edit calls=%d image=%d mask=%d", env.upstream.editedCalls, env.upstream.editImageSize, env.upstream.editMaskSize)
	}
	// Fake upstream returns 2 images regardless of n=1: delivery is
	// bounded to the requested count and settles on that count.
	if resp.ImageCount != 1 {
		t.Fatalf("image count = %d, want requested-bounded count 1", resp.ImageCount)
	}
}

func TestModalityGrantForbiddenZeroSpend(t *testing.T) {
	env := newMediaEnv(t)
	// Transcription-only key (AC-128-05 shape).
	scope := scopeWithGrants(media.GrantAudioTranscription)
	_, err := env.svc.GenerateImage(context.Background(), scope, media.GenerateImageRequest{
		Model: "img-model", Prompt: "x", Size: "1024x1024", N: 1,
	})
	if !errors.Is(err, media.ErrModalityForbidden) {
		t.Fatalf("err = %v, want ErrModalityForbidden", err)
	}
	_, err = env.svc.SynthesizeSpeech(context.Background(), scope, media.SpeechRequest{Model: "tts", Input: "hello"})
	if !errors.Is(err, media.ErrModalityForbidden) {
		t.Fatalf("tts err = %v, want ErrModalityForbidden", err)
	}
	_, err = env.svc.CreateVideoJob(context.Background(), scope, media.CreateVideoRequest{
		Model: "vid", Prompt: "waves", DurationMs: 8000,
	})
	if !errors.Is(err, media.ErrModalityForbidden) {
		t.Fatalf("video err = %v, want ErrModalityForbidden", err)
	}
	if env.upstream.generatedCalls != 0 || env.upstream.speechCalls != 0 || len(env.upstream.submitted) != 0 {
		t.Fatal("forbidden modalities must not dispatch")
	}
	if n := env.escrowCount(t); n != 0 {
		t.Fatalf("escrow rows = %d, want 0 (zero spend)", n)
	}
}

func TestTTSSetsUTF8Chars(t *testing.T) {
	env := newMediaEnv(t)
	env.upstream.speechAudio = []byte("opus-bytes")
	text := strings.Repeat("é", 1200) + strings.Repeat("a", 1200) // 2400 code points, 3600 bytes
	resp, err := env.svc.SynthesizeSpeech(context.Background(), fullScope(), media.SpeechRequest{
		Model: "tts-model", Input: text, Voice: "alloy", ResponseFormat: "opus",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.UTF8Chars != 2400 {
		t.Fatalf("utf8 chars = %d, want 2400", resp.UTF8Chars)
	}
	// 2400 * 15 picos = 36_000 picos.
	if resp.Settlement.SettledPicoStr != "36000" {
		t.Fatalf("settled = %s, want 36000", resp.Settlement.SettledPicoStr)
	}
	if string(resp.Audio) != "opus-bytes" {
		t.Fatalf("audio = %q", resp.Audio)
	}
}

func TestSTTTrustGateBlocksUntrustedExternal(t *testing.T) {
	env := newMediaEnv(t)
	env.setTrust(media.TrustPolicy{ConfidentialityBlocking: true, EndpointTrusted: false})
	scope := fullScope()
	audio := stageReady(t, env, scope, staging.PurposeAudio, "call.wav", "audio/wav", wavBytes(8000, 1, 16, 60_000))
	_, err := env.svc.TranscribeAudio(context.Background(), scope, media.TranscribeRequest{
		Model: "whisper-model", AudioFileID: audio.ID,
	})
	if !errors.Is(err, media.ErrAudioTrustGate) {
		t.Fatalf("err = %v, want ErrAudioTrustGate", err)
	}
	if env.upstream.transcribeCalls != 0 {
		t.Fatal("blocked audio must not dispatch (0 outbound bytes)")
	}
	if n := env.escrowCount(t); n != 0 {
		t.Fatalf("escrow rows = %d, want 0", n)
	}
}

func TestSTTSettlesUpstreamDurationAndRedacts(t *testing.T) {
	env := newMediaEnv(t)
	env.upstream.transcribe = media.TranscribeUpstreamResult{
		Text: "call me at AKIAIOSFODNN7EXAMPLE tomorrow", Language: "en", DurationMs: 900_000,
	}
	scope := fullScope()
	audio := stageReady(t, env, scope, staging.PurposeAudio, "call.wav", "audio/wav", wavBytes(8000, 1, 16, 900_000))
	resp, err := env.svc.TranscribeAudio(context.Background(), scope, media.TranscribeRequest{
		Model: "whisper-model", AudioFileID: audio.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.DurationMs != 900_000 {
		t.Fatalf("duration = %d, want 900000", resp.DurationMs)
	}
	// 900_000 ms * 100 picos = 90_000_000 picos.
	if resp.Settlement.SettledPicoStr != "90000000" {
		t.Fatalf("settled = %s, want 90000000", resp.Settlement.SettledPicoStr)
	}
	if strings.Contains(resp.Text, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("transcript leaked secret: %q", resp.Text)
	}
	if resp.Redactions != 1 {
		t.Fatalf("redactions = %d, want 1", resp.Redactions)
	}
}

func TestOCRPerPageFormulaSettles(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	doc := stageReady(t, env, scope, staging.PurposeOCR, "invoice.pdf", "application/pdf", pdfBytes(12))
	pages := make([]media.OCRPageUpstream, 0, 12)
	for i := 1; i <= 12; i++ {
		pages = append(pages, media.OCRPageUpstream{
			Page: int64(i), Markdown: "page text",
			Annotations: json.RawMessage(`{"total": 42}`),
		})
	}
	env.upstream.ocrResult = media.OCRUpstreamResult{Pages: pages, PagesProcessed: 12, AnnotationPages: 12}
	resp, err := env.svc.ExtractOCR(context.Background(), scope, media.OCRRequest{
		Model: "ocr-model", FileID: doc.ID, StructuredAnnotation: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.PagesProcessed != 12 || resp.AnnotatedPages != 12 {
		t.Fatalf("processed/annotated = %d/%d", resp.PagesProcessed, resp.AnnotatedPages)
	}
	// 12 * (1_500_000 + 500_000) = 24_000_000 picos (AC-129-01).
	if resp.Settlement.SettledPicoStr != "24000000" {
		t.Fatalf("settled = %s, want 24000000", resp.Settlement.SettledPicoStr)
	}
}

func TestOCRPageLimitPreDispatch(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	doc := stageReady(t, env, scope, staging.PurposeOCR, "big.pdf", "application/pdf", pdfBytes(500))
	_, err := env.svc.ExtractOCR(context.Background(), scope, media.OCRRequest{
		Model: "ocr-model", FileID: doc.ID,
	})
	if !errors.Is(err, media.ErrPageLimit) {
		t.Fatalf("err = %v, want ErrPageLimit (AC-129-02)", err)
	}
	if env.upstream.ocrCalls != 0 {
		t.Fatal("page-limit rejection must precede dispatch")
	}
	if n := env.escrowCount(t); n != 0 {
		t.Fatalf("escrow rows = %d, want 0", n)
	}
}

func TestOCRConfidentialityGateBlocksExternal(t *testing.T) {
	env := newMediaEnv(t)
	env.setTrust(media.TrustPolicy{ConfidentialityBlocking: true, EndpointTrusted: false})
	scope := fullScope()
	doc := stageReady(t, env, scope, staging.PurposeOCR, "scan.pdf", "application/pdf", pdfBytes(3))
	_, err := env.svc.ExtractOCR(context.Background(), scope, media.OCRRequest{
		Model: "ocr-model", FileID: doc.ID,
	})
	if !errors.Is(err, media.ErrOCRTrustGate) {
		t.Fatalf("err = %v, want ErrOCRTrustGate (AC-129-04)", err)
	}
	if env.upstream.ocrCalls != 0 || env.escrowCount(t) != 0 {
		t.Fatal("confidentiality gate must block pre-dispatch with zero spend")
	}
}

func TestOCRRedactsSecretsInMarkdown(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	doc := stageReady(t, env, scope, staging.PurposeOCR, "doc.pdf", "application/pdf", pdfBytes(1))
	env.upstream.ocrResult = media.OCRUpstreamResult{
		Pages:          []media.OCRPageUpstream{{Page: 1, Markdown: "key AKIAIOSFODNN7EXAMPLE end"}},
		PagesProcessed: 1,
	}
	resp, err := env.svc.ExtractOCR(context.Background(), scope, media.OCRRequest{Model: "ocr-model", FileID: doc.ID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(resp.Pages[0].Markdown, "AKIA") {
		t.Fatalf("OCR markdown leaked secret: %q", resp.Pages[0].Markdown)
	}
	if resp.Redactions < 1 {
		t.Fatalf("redactions = %d, want >=1", resp.Redactions)
	}
}

func TestUpstreamUnwiredFailsClosedNoEscrow(t *testing.T) {
	env := newMediaEnv(t)
	env.svc.Upstream = nil
	_, err := env.svc.GenerateImage(context.Background(), fullScope(), media.GenerateImageRequest{
		Model: "img-model", Prompt: "fox", Size: "1024x1024", N: 1,
	})
	if !errors.Is(err, media.ErrUpstreamUnwired) {
		t.Fatalf("err = %v, want ErrUpstreamUnwired", err)
	}
	if n := env.escrowCount(t); n != 0 {
		t.Fatalf("escrow rows = %d, want 0 pre-dispatch", n)
	}
}

func TestUpstreamPostDispatchFailureSettlesFullUnreconciled(t *testing.T) {
	env := newMediaEnv(t)
	env.upstream.imageErr = errors.New("provider 500 after accepting request")
	_, err := env.svc.GenerateImage(context.Background(), fullScope(), media.GenerateImageRequest{
		Model: "img-model", Prompt: "fox", Size: "1024x1024", N: 1,
	})
	if !errors.Is(err, media.ErrUpstreamFailed) {
		t.Fatalf("err = %v, want ErrUpstreamFailed", err)
	}
	if n := env.escrowCount(t); n != 1 {
		t.Fatalf("escrow rows = %d, want 1 settled UNRECONCILED", n)
	}
	var state string
	var settledPico, escrowedPico string
	if err := env.db.QueryRowContext(context.Background(),
		`SELECT state, settled_picos, escrowed_picos FROM budget_escrows WHERE org_id = ?`, testOrgID).
		Scan(&state, &settledPico, &escrowedPico); err != nil {
		t.Fatal(err)
	}
	if state != ledger.EscrowStateSettledUnreconciled {
		t.Fatalf("state = %s, want SETTLED_UNRECONCILED (never zero post-dispatch)", state)
	}
	if settledPico != escrowedPico {
		t.Fatalf("settled %s != escrowed %s on unknown usage", settledPico, escrowedPico)
	}
}

func TestUpstreamPreDispatchRejectionReleasesEscrow(t *testing.T) {
	env := newMediaEnv(t)
	env.upstream.imageErr = fmt.Errorf("dial failed before send: %w", media.ErrUpstreamPreDispatch)
	_, err := env.svc.GenerateImage(context.Background(), fullScope(), media.GenerateImageRequest{
		Model: "img-model", Prompt: "fox", Size: "1024x1024", N: 1,
	})
	if !errors.Is(err, media.ErrUpstreamFailed) {
		t.Fatalf("err = %v, want ErrUpstreamFailed wrapping pre-dispatch", err)
	}
	var state string
	if err := env.db.QueryRowContext(context.Background(),
		`SELECT state FROM budget_escrows WHERE org_id = ?`, testOrgID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != ledger.EscrowStateReleasedAborted {
		t.Fatalf("state = %s, want RELEASED_ABORTED", state)
	}
}

func TestPromptDLPBlocksPreEgress(t *testing.T) {
	env := newMediaEnv(t)
	_, err := env.svc.GenerateImage(context.Background(), fullScope(), media.GenerateImageRequest{
		Model: "img-model", Prompt: "my key is AKIAIOSFODNN7EXAMPLE draw a fox", Size: "1024x1024", N: 1,
	})
	if !errors.Is(err, media.ErrPreEgressDLPBlocked) {
		t.Fatalf("err = %v, want ErrPreEgressDLPBlocked", err)
	}
	if env.upstream.generatedCalls != 0 || env.escrowCount(t) != 0 {
		t.Fatal("DLP-blocked prompt must not dispatch or spend")
	}
}

func TestSTTUnderDeclaredDurationFlooredByProbe(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	// 900s WAV, client under-declares 1000ms: the in-boundary probe
	// floors the hold at the container truth (SA finding), so the
	// 900s settlement is not capped down to a 1s hold.
	audio := stageReady(t, env, scope, staging.PurposeAudio, "call.wav", "audio/wav", wavBytes(8000, 1, 16, 900_000))
	env.upstream.transcribe = media.TranscribeUpstreamResult{Text: "hello", Language: "en", DurationMs: 900_000}
	resp, err := env.svc.TranscribeAudio(context.Background(), scope, media.TranscribeRequest{
		Model: "whisper-model", AudioFileID: audio.ID, DurationMs: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Settlement.SettledPicoStr != "90000000" {
		t.Fatalf("settled = %s, want full 900s settlement 90000000 (probe-floored hold)", resp.Settlement.SettledPicoStr)
	}
}

func TestOCRMalformedAnnotationJSONDropped(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	doc := stageReady(t, env, scope, staging.PurposeOCR, "doc.pdf", "application/pdf", pdfBytes(1))
	env.upstream.ocrResult = media.OCRUpstreamResult{
		Pages: []media.OCRPageUpstream{{
			Page: 1, Markdown: "clean page",
			Annotations: json.RawMessage(`{"note":"AKIAIOSFODNN7EXAMPLE",`),
		}},
		PagesProcessed: 1,
	}
	resp, err := env.svc.ExtractOCR(context.Background(), scope, media.OCRRequest{
		Model: "ocr-model", FileID: doc.ID, StructuredAnnotation: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Pages[0].Annotations) != 0 {
		t.Fatalf("malformed annotations must be dropped fail-closed, got %s", resp.Pages[0].Annotations)
	}
}
