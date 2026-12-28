// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/nguywnben/tanpopo/internal/ingress/blob"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Synchronous media flows (FEAT-128/129): grant gate → input
// validation → pre-egress DLP → trust gate → frozen estimate →
// MEDIA_ESCROW hold → upstream dispatch → exact settlement. The
// upstream-nil check sits before escrow creation so an unwired
// deployment fails closed with zero escrow rows (DEV-0083-A);
// post-dispatch failures settle the full hold UNRECONCILED
// (BRULE-018) except ErrUpstreamPreDispatch rejections, which
// release with zero-egress proof asserted by the port.

func (s *Service) dispatchGuard() error {
	if s.Upstream == nil {
		return ErrUpstreamUnwired
	}
	return nil
}

// settleAfterDispatch settles incurred (or the full hold on
// post-dispatch unknown usage) and returns the ledger row.
func (s *Service) settleAfterDispatch(ctx context.Context, scope Scope, escrowID string, incurred fixedpoint.Uint128Pico, accuracy string, hold fixedpoint.Uint128Pico) settlementFields {
	esc, err := s.settleEscrow(ctx, scope, escrowID, incurred, accuracy)
	if err != nil {
		// Settlement persistence failure after dispatch: book the
		// full hold — billing correctness outranks response loss,
		// and a failed full-hold settle leaves the row ACTIVE for
		// the reaper rather than silently releasing dispatched work.
		if esc2, err2 := s.settleEscrow(ctx, scope, escrowID, hold, AccuracyUnreconciled); err2 == nil {
			return settlementOf(esc2)
		}
		return settlementFields{EscrowID: escrowID, EscrowPicoStr: hold.String(), SettledPicoStr: hold.String(), SettledMicros: microsOf(hold), SettlementState: "SETTLE_PENDING_UNRECONCILED"}
	}
	return settlementOf(esc)
}

func (s *Service) handleDispatchError(ctx context.Context, scope Scope, escrowID string, hold fixedpoint.Uint128Pico, err error) error {
	if errors.Is(err, ErrUpstreamPreDispatch) {
		if rerr := s.releasePreDispatch(ctx, scope, escrowID); rerr != nil {
			return fmt.Errorf("%w (release: %v)", ErrUpstreamFailed, rerr)
		}
		return fmt.Errorf("%w: %w", ErrUpstreamFailed, err)
	}
	// Post-dispatch failure, usage unknown: settle the full hold
	// UNRECONCILED (BRULE-018) before surfacing the failure.
	_ = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
	return fmt.Errorf("%w: %v", ErrUpstreamFailed, err)
}

// --- Images (generations + edits) ---

type GenerateImageRequest struct {
	Model      string
	Prompt     string
	Size       string
	Quality    string
	N          int64
	Provenance bool
}

type EditImageRequest struct {
	Model       string
	Prompt      string
	Size        string
	Quality     string
	N           int64
	ImageFileID string
	MaskFileID  string
	Provenance  bool
}

type ImageResponse struct {
	Created     int64            `json:"created"`
	Data        []UpstreamImage  `json:"data"`
	ImageCount  int64            `json:"image_count"`
	ImagePixels int64            `json:"image_pixels"`
	Provenance  bool             `json:"provenance_headers_attached,omitempty"`
	Settlement  settlementFields `json:"settlement"`
}

func (s *Service) GenerateImage(ctx context.Context, scope Scope, req GenerateImageRequest) (*ImageResponse, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantImageGeneration); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > MaxPromptBytes {
		return nil, fmt.Errorf("%w: prompt required and bounded", ErrInvalidInput)
	}
	width, height, err := parseImageSize(req.Size)
	if err != nil {
		return nil, err
	}
	n := req.N
	if n == 0 {
		n = 1
	}
	if n < 1 || n > 10 {
		return nil, fmt.Errorf("%w: n must be between 1 and 10", ErrInvalidInput)
	}
	if err := s.scanText(ctx, []byte(req.Prompt)); err != nil {
		return nil, err
	}
	pixels := uint64(n) * uint64(width*height) // total pixels across requested images
	versionID, connID, hold, err := s.Pricer.EstimateImage(ctx, scope, req.Model, uint64(n), pixels)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	if err := s.dispatchGuard(); err != nil {
		return nil, err
	}
	escrowID, err := s.acquireEscrow(ctx, scope, "", hold, s.now()+syncEscrowTTLMs)
	if err != nil {
		return nil, err
	}
	result, derr := s.Upstream.GenerateImage(ctx, scope, connID, req.Model, req.Prompt, req.Size, req.Quality, width, height, n)
	if derr != nil {
		return nil, s.handleDispatchError(ctx, scope, escrowID, hold, derr)
	}
	return s.finishImage(ctx, scope, escrowID, versionID, hold, req.Provenance, width, height, n, result)
}

func (s *Service) finishImage(ctx context.Context, scope Scope, escrowID, versionID string, hold fixedpoint.Uint128Pico, provenance bool, reqWidth, reqHeight int64, requestedN int64, result ImageUpstreamResult) (*ImageResponse, error) {
	if int64(len(result.Images)) > requestedN {
		// Bound delivery to the requested count: excess renders are
		// never delivered unbilled beyond the capped hold.
		result.Images = result.Images[:requestedN]
	}
	if len(result.Images) == 0 {
		_ = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return nil, fmt.Errorf("%w: upstream returned no images", ErrUpstreamFailed)
	}
	var pixels int64
	for _, img := range result.Images {
		w, h := img.Width, img.Height
		if w <= 0 || h <= 0 {
			w, h = reqWidth, reqHeight
		}
		pixels += w * h
	}
	cost, cerr := s.Pricer.ImageCost(ctx, scope, versionID, uint64(len(result.Images)), uint64(pixels))
	resp := &ImageResponse{
		Created:     s.now() / 1000,
		Data:        result.Images,
		ImageCount:  int64(len(result.Images)),
		ImagePixels: pixels,
		Provenance:  provenance,
	}
	if cerr != nil {
		resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return resp, nil
	}
	resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, cost, AccuracyActual, hold)
	return resp, nil
}

func (s *Service) EditImage(ctx context.Context, scope Scope, req EditImageRequest) (*ImageResponse, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantImageEdit); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > MaxPromptBytes {
		return nil, fmt.Errorf("%w: prompt required and bounded", ErrInvalidInput)
	}
	width, height, err := parseImageSize(req.Size)
	if err != nil {
		return nil, err
	}
	n := req.N
	if n == 0 {
		n = 1
	}
	if n < 1 || n > 10 {
		return nil, fmt.Errorf("%w: n must be between 1 and 10", ErrInvalidInput)
	}
	imageRec, err := s.stagedReadyFile(ctx, scope, req.ImageFileID, staging.PurposeVision)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(imageRec.DetectedMimeType, "image/") {
		return nil, fmt.Errorf("%w: edit image must be an image/* staged file", ErrInvalidInput)
	}
	var maskRec *staging.FileRecord
	if req.MaskFileID != "" {
		maskRec, err = s.stagedReadyFile(ctx, scope, req.MaskFileID, staging.PurposeVision)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(maskRec.DetectedMimeType, "image/") {
			return nil, fmt.Errorf("%w: edit mask must be an image/* staged file", ErrInvalidInput)
		}
	}
	if err := s.scanText(ctx, []byte(req.Prompt)); err != nil {
		return nil, err
	}
	// Dimension probe: mask must match source dimensions when both
	// probe (zero upstream bytes on mismatch).
	if err := s.checkEditDimensions(ctx, scope, imageRec, maskRec); err != nil {
		return nil, err
	}
	pixels := uint64(n) * uint64(width*height) // total pixels across requested images
	versionID, connID, hold, err := s.Pricer.EstimateImage(ctx, scope, req.Model, uint64(n), pixels)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	if err := s.dispatchGuard(); err != nil {
		return nil, err
	}
	escrowID, err := s.acquireEscrow(ctx, scope, "", hold, s.now()+syncEscrowTTLMs)
	if err != nil {
		return nil, err
	}
	imageAt, size, _, err := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), imageRec.ID)
	if err != nil {
		_ = s.releasePreDispatch(ctx, scope, escrowID)
		return nil, err
	}
	defer func() { _ = imageAt.Close() }()
	var maskAt io.ReaderAt
	var maskSize int64
	if maskRec != nil {
		mrc, _, _, merr := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), maskRec.ID)
		if merr != nil {
			_ = s.releasePreDispatch(ctx, scope, escrowID)
			return nil, merr
		}
		defer func() { _ = mrc.Close() }()
		maskAt = mrc
		maskSize = maskRec.PlaintextSizeBytes
	}
	result, derr := s.Upstream.EditImage(ctx, scope, connID, req.Model, req.Prompt, req.Size, req.Quality, width, height, n, imageAt, maskAt, size, maskSize)
	if derr != nil {
		return nil, s.handleDispatchError(ctx, scope, escrowID, hold, derr)
	}
	return s.finishImage(ctx, scope, escrowID, versionID, hold, req.Provenance, width, height, n, result)
}

func (s *Service) checkEditDimensions(ctx context.Context, scope Scope, imageRec, maskRec *staging.FileRecord) error {
	if maskRec == nil {
		return nil
	}
	probe := func(rec *staging.FileRecord) (int64, int64, bool) {
		at, _, _, err := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), rec.ID)
		if err != nil {
			return 0, 0, false
		}
		defer func() { _ = at.Close() }()
		head := make([]byte, 64*1024)
		n, _ := at.ReadAt(head, 0)
		return blob.ImageDimensions(head[:n])
	}
	iw, ih, iok := probe(imageRec)
	mw, mh, mok := probe(maskRec)
	if iok && mok && (iw != mw || ih != mh) {
		return fmt.Errorf("%w: mask dimensions must match image dimensions", ErrInvalidInput)
	}
	return nil
}

// --- Speech (TTS) ---

var speechCodecs = map[string]bool{
	"mp3": true, "opus": true, "aac": true, "flac": true, "wav": true, "pcm": true,
}

type SpeechRequest struct {
	Model          string
	Input          string
	Voice          string
	ResponseFormat string
	Provenance     bool
}

type SpeechResponse struct {
	Audio       []byte
	ContentType string
	UTF8Chars   int64
	Provenance  bool
	Settlement  settlementFields
}

func (s *Service) SynthesizeSpeech(ctx context.Context, scope Scope, req SpeechRequest) (*SpeechResponse, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantAudioSpeechTTS); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if !utf8.ValidString(req.Input) {
		return nil, fmt.Errorf("%w: input must be valid UTF-8", ErrInvalidInput)
	}
	chars := int64(utf8.RuneCountInString(req.Input))
	if chars == 0 || chars > MaxTTSChars {
		return nil, fmt.Errorf("%w: input text required and bounded", ErrInvalidInput)
	}
	codec := strings.ToLower(strings.TrimSpace(req.ResponseFormat))
	if codec == "" {
		codec = "mp3"
	}
	if !speechCodecs[codec] {
		return nil, fmt.Errorf("%w: unsupported response_format codec", ErrInvalidInput)
	}
	if len(req.Voice) > 128 {
		return nil, fmt.Errorf("%w: voice out of bounds", ErrInvalidInput)
	}
	if err := s.scanText(ctx, []byte(req.Input)); err != nil {
		return nil, err
	}
	versionID, connID, hold, err := s.Pricer.EstimateTTS(ctx, scope, req.Model, uint64(chars))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	if err := s.dispatchGuard(); err != nil {
		return nil, err
	}
	escrowID, err := s.acquireEscrow(ctx, scope, "", hold, s.now()+syncEscrowTTLMs)
	if err != nil {
		return nil, err
	}
	result, derr := s.Upstream.SynthesizeSpeech(ctx, scope, connID, req.Model, req.Voice, codec, req.Input)
	if derr != nil {
		return nil, s.handleDispatchError(ctx, scope, escrowID, hold, derr)
	}
	if len(result.Audio) == 0 || int64(len(result.Audio)) > blob.DefaultMaxBlobBytes {
		_ = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return nil, fmt.Errorf("%w: upstream returned out-of-bounds audio", ErrUpstreamFailed)
	}
	contentType := result.ContentType
	if contentType == "" {
		contentType = "audio/" + codec
	}
	resp := &SpeechResponse{Audio: result.Audio, ContentType: contentType, UTF8Chars: chars, Provenance: req.Provenance}
	cost, cerr := s.Pricer.TTSCost(ctx, scope, versionID, uint64(chars))
	if cerr != nil {
		resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return resp, nil
	}
	resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, cost, AccuracyActual, hold)
	return resp, nil
}

// --- Transcription / translation (STT) ---

type TranscribeRequest struct {
	Model       string
	AudioFileID string
	// DurationMs is the client-declared duration; zero probes the
	// WAV header in-boundary.
	DurationMs int64
	Language   string
	Translate  bool
}

type TranscribeResponse struct {
	Text       string           `json:"text"`
	Language   string           `json:"language,omitempty"`
	DurationMs int64            `json:"duration_ms"`
	Redactions int              `json:"pii_redactions_applied_count"`
	Settlement settlementFields `json:"settlement"`
}

func (s *Service) TranscribeAudio(ctx context.Context, scope Scope, req TranscribeRequest) (*TranscribeResponse, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantAudioTranscription); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	rec, err := s.stagedReadyFile(ctx, scope, req.AudioFileID, staging.PurposeAudio)
	if err != nil {
		return nil, err
	}
	mime := rec.DetectedMimeType
	if !strings.HasPrefix(mime, "audio/") && mime != "application/octet-stream" {
		return nil, fmt.Errorf("%w: transcription input must be an audio staged file", ErrInvalidInput)
	}
	durationMs := req.DurationMs
	if probed, ok := s.probeWAVDuration(ctx, scope, rec); ok && probed > durationMs {
		// An in-boundary probe floors the hold: a client-declared
		// duration below the container truth can never shrink the
		// escrow cap the upstream settlement is bounded by.
		durationMs = probed
	}
	if durationMs <= 0 {
		return nil, ErrAudioDurationUnresolved
	}
	if durationMs > MaxAudioDurationMs {
		return nil, fmt.Errorf("%w: audio duration exceeds ceiling", ErrInvalidInput)
	}
	versionID, connID, hold, err := s.Pricer.EstimateAudio(ctx, scope, req.Model, durationMs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	// Binary trust-boundary gate (AC-128-04) before escrow/upstream:
	// raw caller audio never crosses to an untrusted external
	// endpoint under a blocking mandate without an in-boundary
	// inspector.
	policy, _ := s.trustPolicy(ctx, scope, connID, req.Model)
	if policy.ConfidentialityBlocking && !policy.EndpointTrusted && !policy.InBoundaryAudioDLPCapable {
		return nil, fmt.Errorf("%w: raw audio pre-egress inspection unavailable for this endpoint", ErrAudioTrustGate)
	}
	if err := s.dispatchGuard(); err != nil {
		return nil, err
	}
	escrowID, err := s.acquireEscrow(ctx, scope, "", hold, s.now()+syncEscrowTTLMs)
	if err != nil {
		return nil, err
	}
	audioAt, size, _, oerr := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), rec.ID)
	if oerr != nil {
		_ = s.releasePreDispatch(ctx, scope, escrowID)
		return nil, oerr
	}
	defer func() { _ = audioAt.Close() }()
	result, derr := s.Upstream.TranscribeAudio(ctx, scope, connID, req.Model, req.Language, req.Translate, audioAt, size)
	if derr != nil {
		return nil, s.handleDispatchError(ctx, scope, escrowID, hold, derr)
	}
	redacted, nRedact, _ := s.Redactor.RedactText(ctx, result.Text)
	resp := &TranscribeResponse{
		Text:       redacted,
		Language:   result.Language,
		DurationMs: result.DurationMs,
		Redactions: nRedact,
	}
	if result.DurationMs <= 0 {
		resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return resp, nil
	}
	cost, cerr := s.Pricer.AudioCost(ctx, scope, versionID, result.DurationMs)
	if cerr != nil {
		resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return resp, nil
	}
	accuracy := AccuracyActual
	if result.DurationEstimated {
		accuracy = AccuracyEstimated
	}
	resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, cost, accuracy, hold)
	return resp, nil
}

func (s *Service) probeWAVDuration(ctx context.Context, scope Scope, rec *staging.FileRecord) (int64, bool) {
	at, size, _, err := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), rec.ID)
	if err != nil {
		return 0, false
	}
	defer func() { _ = at.Close() }()
	return blob.WAVDurationMillis(at, size)
}

// --- Document OCR ---

type OCRRequest struct {
	Model                string
	FileID               string
	StructuredAnnotation bool
	AnnotationSchema     json.RawMessage
}

type OCRPageResponse struct {
	Page        int64           `json:"page"`
	Markdown    string          `json:"markdown"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

type OCRResponse struct {
	Pages           []OCRPageResponse `json:"pages"`
	PagesProcessed  int64             `json:"pages_processed"`
	AnnotatedPages  int64             `json:"annotated_pages"`
	PageCountSource int64             `json:"page_count_pre_dispatch"`
	Redactions      int               `json:"pii_redactions_applied_count"`
	Settlement      settlementFields  `json:"settlement"`
}

func (s *Service) ExtractOCR(ctx context.Context, scope Scope, req OCRRequest) (*OCRResponse, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if err := requireGrant(scope, GrantDocumentOCR); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if len(req.AnnotationSchema) > 0 && !json.Valid(req.AnnotationSchema) {
		return nil, fmt.Errorf("%w: annotation_schema must be valid JSON", ErrInvalidInput)
	}
	rec, err := s.stagedReadyFile(ctx, scope, req.FileID, staging.PurposeOCR)
	if err != nil {
		return nil, err
	}
	pages, err := s.countDocumentPages(ctx, scope, rec)
	if err != nil {
		return nil, err
	}
	if pages > s.MaxOCRPages {
		return nil, fmt.Errorf("%w: %d pages exceed policy ceiling %d", ErrPageLimit, pages, s.MaxOCRPages)
	}
	var annotated uint64
	if req.StructuredAnnotation {
		annotated = uint64(pages)
	}
	versionID, connID, hold, err := s.Pricer.EstimateOCR(ctx, scope, req.Model, uint64(pages), annotated)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	// Confidentiality gate (AC-129-04) before escrow/upstream.
	policy, _ := s.trustPolicy(ctx, scope, connID, req.Model)
	if policy.ConfidentialityBlocking && !policy.EndpointTrusted && !policy.LocalOCREngineAvailable {
		return nil, fmt.Errorf("%w: no in-boundary OCR DLP engine for this endpoint", ErrOCRTrustGate)
	}
	if err := s.dispatchGuard(); err != nil {
		return nil, err
	}
	escrowID, err := s.acquireEscrow(ctx, scope, "", hold, s.now()+syncEscrowTTLMs)
	if err != nil {
		return nil, err
	}
	docAt, size, _, oerr := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), rec.ID)
	if oerr != nil {
		_ = s.releasePreDispatch(ctx, scope, escrowID)
		return nil, oerr
	}
	defer func() { _ = docAt.Close() }()
	result, derr := s.Upstream.ExtractOCR(ctx, scope, connID, req.Model, req.StructuredAnnotation, req.AnnotationSchema, docAt, size)
	if derr != nil {
		return nil, s.handleDispatchError(ctx, scope, escrowID, hold, derr)
	}
	return s.finishOCR(ctx, scope, escrowID, versionID, hold, pages, req.StructuredAnnotation, result)
}

func (s *Service) countDocumentPages(ctx context.Context, scope Scope, rec *staging.FileRecord) (int64, error) {
	mime := rec.DetectedMimeType
	if strings.HasPrefix(mime, "image/") {
		return 1, nil
	}
	if mime != "application/pdf" {
		return 0, fmt.Errorf("%w: OCR document must be PDF or image media", ErrInvalidInput)
	}
	at, size, _, err := s.Staging.OpenPlaintextAt(ctx, scope.stagingScope(), rec.ID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = at.Close() }()
	pages, err := blob.CountPDFPages(at, size)
	if err != nil {
		return 0, fmt.Errorf("%w: unreadable PDF document: %v", ErrInvalidInput, err)
	}
	return pages, nil
}

func (s *Service) finishOCR(ctx context.Context, scope Scope, escrowID, versionID string, hold fixedpoint.Uint128Pico, countedPages int64, structured bool, result OCRUpstreamResult) (*OCRResponse, error) {
	resp := &OCRResponse{PageCountSource: countedPages}
	annotatedSeen := int64(0)
	totalRedactions := 0
	for _, pg := range result.Pages {
		redacted, n, _ := s.Redactor.RedactText(ctx, pg.Markdown)
		totalRedactions += n
		annotations := pg.Annotations
		if len(annotations) > 0 {
			redAnn, nAnn := s.redactAnnotationJSON(ctx, annotations)
			totalRedactions += nAnn
			annotations = redAnn
			if redAnn != nil {
				annotatedSeen++
			}
		}
		resp.Pages = append(resp.Pages, OCRPageResponse{Page: pg.Page, Markdown: redacted, Annotations: annotations})
	}
	resp.Redactions = totalRedactions
	processed := result.PagesProcessed
	if processed <= 0 {
		processed = int64(len(result.Pages))
	}
	resp.PagesProcessed = processed
	annotatedUsed := result.AnnotationPages
	if annotatedSeen > annotatedUsed {
		annotatedUsed = annotatedSeen
	}
	if structured && annotatedUsed == 0 && processed > 0 {
		// Upstream omitted the breakdown but annotation was
		// requested for every processed page.
		annotatedUsed = processed
	}
	if annotatedUsed > processed {
		annotatedUsed = processed
	}
	resp.AnnotatedPages = annotatedUsed
	if processed <= 0 {
		resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return resp, nil
	}
	cost, cerr := s.Pricer.OCRCost(ctx, scope, versionID, uint64(processed), uint64(annotatedUsed))
	if cerr != nil {
		resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, hold, AccuracyUnreconciled, hold)
		return resp, nil
	}
	accuracy := AccuracyActual
	if result.Estimated {
		accuracy = AccuracyEstimated
	}
	resp.Settlement = s.settleAfterDispatch(ctx, scope, escrowID, cost, accuracy, hold)
	return resp, nil
}

// redactAnnotationJSON walks parsed JSON and redacts every string
// value; malformed upstream JSON passes through untouched only when
// it carries no string content (counted as-is).
func (s *Service) redactAnnotationJSON(ctx context.Context, raw json.RawMessage) (json.RawMessage, int) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		// Fail closed: unparseable upstream annotations may carry
		// PII spans we cannot redact, so they never reach the caller.
		return nil, 0
	}
	total := 0
	var walk func(x any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			r, n, _ := s.Redactor.RedactText(ctx, t)
			total += n
			return r
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
			return t
		case map[string]any:
			for k := range t {
				t[k] = walk(t[k])
			}
			return t
		default:
			return x
		}
	}
	out, err := json.Marshal(walk(v))
	if err != nil {
		return nil, 0
	}
	return out, total
}
