// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/ingress/blob"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// ScanViolation is a staged-file inspector verdict that blocks
// egress (mime mismatch 415, DLP hit 422).
type ScanViolation struct {
	Kind    string
	Message string
}

// StagedScanResult is a clean inspector verdict.
type StagedScanResult struct {
	MIMEType  string
	SHA256Hex string
}

// StagedFileScanner inspects one finished staged upload in place
// (production wiring adapts the TP-IMP-0081 files inspector).
type StagedFileScanner interface {
	ScanStaged(ctx context.Context, scope Scope, rec *staging.FileRecord) (*StagedScanResult, *ScanViolation)
}

// Handler serves the FEAT-128/129 routes. Binary inputs stream
// into the encrypted StagingStore (constant RAM) and must pass the
// staged-file inspector before any service dispatch; text inputs
// pass the BRULE-026 scanner inside the service.
type Handler struct {
	Svc     *Service
	Auth    Authenticator
	Guard   *idempotency.Guard
	Staging *staging.Store
	Scanner StagedFileScanner
	// RemotePolicy configures SSRF-guarded OCR document_url fetch;
	// disabled unless the trust policy also allows remote URLs.
	RemotePolicy    blob.RemoteMediaPolicy
	MaxRequestBytes int64
	MaxMediaBytes   int64
}

func NewHandler(h Handler) (*Handler, error) {
	if h.Svc == nil || h.Auth == nil || h.Staging == nil {
		return nil, fmt.Errorf("%w: Svc, Auth and Staging are required", ErrInvalidInput)
	}
	if h.Scanner == nil {
		return nil, fmt.Errorf("%w: staged-file Scanner is required (fail-closed)", ErrInvalidInput)
	}
	if h.MaxRequestBytes <= 0 {
		h.MaxRequestBytes = 40 << 20
	}
	if h.MaxMediaBytes <= 0 {
		h.MaxMediaBytes = blob.DefaultMaxBlobBytes
	}
	return &h, nil
}

func provenanceEnabled(r *http.Request) bool {
	v := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Tanpopo-Synthetic-Provenance")))
	return v == "true" || v == "1"
}

func applyProvenanceHeader(w http.ResponseWriter, enabled bool) {
	if enabled {
		w.Header().Set("X-Tanpopo-Synthetic-Provenance", "true")
	}
}

func requestID(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Tanpopo-Request-Id")); v != "" && len(v) <= 64 {
		return v
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_unknown"
	}
	return "req_" + hex.EncodeToString(b[:])
}

// writeError mirrors the batch/files envelope: request_id is
// populated by the outer ingress middleware in production; these
// handlers keep the field present and empty-safe like siblings.
func writeError(w http.ResponseWriter, status int, code, errType, message string, retryable bool) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":      code,
			"type":      errType,
			"message":   message,
			"retryable": retryable,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// fail maps service errors to the canonical wire codes.
func fail(w http.ResponseWriter, err error) {
	var blobErr *blob.Error
	if errors.As(err, &blobErr) && blobErr.HTTPStatus != 0 {
		writeError(w, blobErr.HTTPStatus, blobErr.Code, blobErr.ErrType, blobErr.Message, blobErr.HTTPStatus >= 500)
		return
	}
	switch {
	case errors.Is(err, ErrModalityForbidden):
		writeError(w, http.StatusForbidden, "modality_forbidden", "permission_error", "Virtual Key lacks the required modality grant.", false)
	case errors.Is(err, ErrPreEgressDLPBlocked):
		writeError(w, http.StatusUnprocessableEntity, "pre_egress_dlp_blocked", "security_dlp_error", "Pre-egress DLP blocked this content.", false)
	case errors.Is(err, ErrAudioTrustGate):
		writeError(w, http.StatusUnprocessableEntity, "binary_audio_pre_egress_inspection_unsupported", "security_dlp_error", "Raw audio cannot be inspected in-boundary for this endpoint; blocked fail-closed with zero outbound bytes.", false)
	case errors.Is(err, ErrOCRTrustGate):
		writeError(w, http.StatusUnprocessableEntity, "ocr_pre_egress_dlp_unavailable", "security_dlp_error", "No in-boundary OCR DLP engine is available for this endpoint; blocked fail-closed with zero outbound bytes.", false)
	case errors.Is(err, ErrPageLimit):
		writeError(w, http.StatusUnprocessableEntity, "ocr_page_limit_exceeded", "invalid_request_error", "Document page count exceeds the per-request policy ceiling.", false)
	case errors.Is(err, ErrRemoteDocumentURL):
		writeError(w, http.StatusBadRequest, "remote_document_url_disabled", "invalid_request_error", "Fetching remote document URLs is disabled by gateway policy.", false)
	case errors.Is(err, ErrAudioDurationUnresolved):
		writeError(w, http.StatusUnprocessableEntity, "audio_duration_unresolved", "invalid_request_error", "Audio duration could not be resolved from the payload; supply duration_ms or a WAV container.", false)
	case errors.Is(err, staging.ErrQuarantinedUnusable):
		writeError(w, http.StatusUnprocessableEntity, "quarantined_file_unusable", "security_dlp_error", "Staged file was quarantined by DLP inspection.", false)
	case errors.Is(err, ErrFileNotReady):
		writeError(w, http.StatusUnprocessableEntity, "dlp_unscanned_file_egress_blocked", "security_dlp_error", "Staged file has not completed inspection.", false)
	case errors.Is(err, ErrNotFound), errors.Is(err, staging.ErrNotFound):
		writeError(w, http.StatusNotFound, "resource_not_found", "not_found_error", "Resource not found.", false)
	case errors.Is(err, ErrRateCardUnresolved):
		writeError(w, http.StatusUnprocessableEntity, "rate_card_unresolved", "invalid_request_error", "No effective rate card resolves this model.", false)
	case errors.Is(err, ErrEscrowBudgetExceeded):
		writeError(w, http.StatusTooManyRequests, "budget_exceeded", "quota_error", "Media escrow exceeds budget headroom.", true)
	case errors.Is(err, ErrLedgerUnresolved):
		writeError(w, http.StatusServiceUnavailable, "media_ledger_unresolved", "api_error", "No active budget ledger resolves this scope.", true)
	case errors.Is(err, ErrUpstreamUnwired):
		writeError(w, http.StatusServiceUnavailable, "media_upstream_unwired", "api_error", "Upstream media dispatch is not wired on this deployment.", true)
	case errors.Is(err, ErrUpstreamFailed):
		writeError(w, http.StatusBadGateway, "media_upstream_failed", "api_error", "Upstream media dispatch failed.", true)
	case errors.Is(err, ErrInvalidTransition):
		writeError(w, http.StatusConflict, "invalid_state_conflict", "conflict_error", "Resource state does not permit this operation.", false)
	case errors.Is(err, ErrInvalidInput), errors.Is(err, blob.ErrInvalidPayload):
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Request is invalid.", false)
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "api_error", "Internal media error.", true)
	}
}

func (h *Handler) beginIdempotency(w http.ResponseWriter, r *http.Request, scope Scope, routePath, digest string) (*idempotency.Claim, bool) {
	if h.Guard == nil {
		return nil, false
	}
	rawKeys := r.Header.Values("Idempotency-Key")
	if len(rawKeys) == 0 {
		return nil, false
	}
	if len(rawKeys) > 1 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Multiple Idempotency-Key headers are prohibited.", false)
		return nil, true
	}
	key, err := idempotency.ValidateKey(rawKeys[0])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Idempotency-Key must be 1..128 printable non-whitespace ASCII characters.", false)
		return nil, true
	}
	res, berr := h.Guard.Begin(r.Context(), idempotency.ScopeKey{
		OrgID: scope.OrgID, ProjectID: scope.ProjectID, VirtualKeyID: scope.VirtualKeyID, IdempotencyKey: key,
	}, digest)
	if berr != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "api_error", "Failed to claim idempotency key.", true)
		return nil, true
	}
	switch res.Outcome {
	case idempotency.OutcomeAcquired:
		return res.Claim, false
	case idempotency.OutcomeReplay:
		for k, v := range res.Replay.Headers {
			if k != "" {
				w.Header().Set(k, v)
			}
		}
		w.Header().Set("X-Tanpopo-Request-Id", requestID(r))
		w.Header().Set("X-Tanpopo-Idempotent-Replay", "true")
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(res.Replay.StatusCode)
		_, _ = w.Write(res.Replay.Body)
		return nil, true
	case idempotency.OutcomeInFlight:
		writeError(w, http.StatusConflict, "idempotency_in_flight", "conflict_error", "A request with this Idempotency-Key is currently in progress.", true)
	case idempotency.OutcomeIndeterminate:
		writeError(w, http.StatusConflict, "idempotency_indeterminate_conflict", "conflict_error", "A prior request with this Idempotency-Key ended with an indeterminate outcome; retrying is blocked to prevent duplicate dispatch.", false)
	case idempotency.OutcomeMismatch:
		writeError(w, http.StatusUnprocessableEntity, "payload_mismatch", "invalid_request_error", "Idempotency-Key was reused with a modified request payload.", false)
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "api_error", "Unexpected idempotency state.", true)
	}
	return nil, true
}
func readJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Cannot read request body.", false)
		return nil, false
	}
	if int64(len(body)) > maxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "invalid_request_error", "Request body exceeds the media size ceiling.", false)
		return nil, false
	}
	return body, true
}

func decodeJSON(w http.ResponseWriter, body []byte, dst any) bool {
	if err := json.Unmarshal(body, dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON body.", false)
		return false
	}
	return true
}

// stageStream streams src into the StagingStore under purpose,
// inspects it, and marks it READY. The returned record is
// caller-owned; failures shred any partial upload.
func (h *Handler) stageStream(ctx context.Context, scope Scope, src io.Reader, purpose staging.Purpose, filename string) (*staging.FileRecord, *streamStageError) {
	if h.Scanner == nil {
		return nil, &streamStageError{status: http.StatusServiceUnavailable, code: "media_scanner_unwired", errType: "api_error", msg: "Staged-file inspection is not wired.", retryable: true}
	}
	sess, _, err := h.Staging.BeginUpload(ctx, scope.stagingScope(), staging.UploadMeta{
		Filename: filename, Purpose: purpose,
		CreatedByVKeyID: scope.VirtualKeyID, DeclaredSize: -1,
	})
	if err != nil {
		return nil, &streamStageError{status: http.StatusInternalServerError, code: "internal_error", errType: "api_error", msg: "Cannot stage media input.", retryable: true, err: err}
	}
	copied, cerr := io.CopyBuffer(sess, io.LimitReader(src, h.MaxMediaBytes+1), make([]byte, 32*1024))
	if cerr != nil {
		_ = sess.Abort(ctx)
		return nil, &streamStageError{status: http.StatusInternalServerError, code: "internal_error", errType: "api_error", msg: "Cannot stage media input.", retryable: true, err: cerr}
	}
	if copied > h.MaxMediaBytes {
		_ = sess.Abort(ctx)
		return nil, &streamStageError{status: http.StatusRequestEntityTooLarge, code: "media_input_too_large", errType: "invalid_request_error", msg: "Media input exceeds the staged size ceiling.", retryable: false}
	}
	if err := sess.Finish(ctx); err != nil {
		_ = sess.Abort(ctx)
		return nil, &streamStageError{status: http.StatusInternalServerError, code: "internal_error", errType: "api_error", msg: "Cannot finish staged media input.", retryable: true, err: err}
	}
	rec, err := h.Staging.Get(ctx, scope.stagingScope(), sess.FileID())
	if err != nil {
		return nil, &streamStageError{status: http.StatusInternalServerError, code: "internal_error", errType: "api_error", msg: "Cannot load staged media input.", retryable: true, err: err}
	}
	result, violation := h.Scanner.ScanStaged(ctx, scope, rec)
	if violation != nil {
		_ = h.Staging.Quarantine(ctx, scope.stagingScope(), rec.ID)
		status := http.StatusUnprocessableEntity
		code := "dlp_unscanned_file_egress_blocked"
		if violation.Kind == "mime" {
			status = http.StatusUnsupportedMediaType
			code = "unsupported_media_type"
		}
		return nil, &streamStageError{status: status, code: code, errType: "security_dlp_error", msg: violation.Message, retryable: false}
	}
	mimeType, shaHex := "", rec.PlaintextSHA256
	if result != nil {
		mimeType, shaHex = result.MIMEType, result.SHA256Hex
	}
	if err := h.Staging.MarkReady(ctx, scope.stagingScope(), rec.ID, mimeType, shaHex); err != nil {
		return nil, &streamStageError{status: http.StatusInternalServerError, code: "internal_error", errType: "api_error", msg: "Cannot ready staged media input.", retryable: true, err: err}
	}
	ready, err := h.Staging.Get(ctx, scope.stagingScope(), rec.ID)
	if err != nil {
		return nil, &streamStageError{status: http.StatusInternalServerError, code: "internal_error", errType: "api_error", msg: "Cannot load staged media input.", retryable: true, err: err}
	}
	return ready, nil
}

type streamStageError struct {
	status    int
	code      string
	errType   string
	msg       string
	retryable bool
	err       error
}

func (h *Handler) writeStageError(w http.ResponseWriter, e *streamStageError) {
	writeError(w, e.status, e.code, e.errType, e.msg, e.retryable)
}

// discardStaged shreds handler-staged inputs from a failed request
// (best effort; caller-owned file_id inputs are never discarded).
func (h *Handler) discardStaged(ctx context.Context, scope Scope, fileIDs ...string) {
	for _, id := range fileIDs {
		if id == "" {
			continue
		}
		if _, err := h.Staging.BeginExpiring(ctx, scope.stagingScope(), id); err != nil {
			continue
		}
		_ = h.Staging.Shred(ctx, scope.stagingScope(), id)
	}
}

func readScalarField(part io.Reader, maxBytes int64) (string, bool) {
	data, err := io.ReadAll(io.LimitReader(part, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return "", false
	}
	return string(data), true
}

// --- Images ---

type generateImageBody struct {
	Model   string `json:"model"`
	Prompt  string `json:"prompt"`
	Size    string `json:"size"`
	Quality string `json:"quality"`
	N       int64  `json:"n"`
}

// GenerateImages handles POST /v1/images/generations.
func (h *Handler) GenerateImages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/images/generations")
	if !ok {
		return
	}
	defer done()
	body, okRead := readJSONBody(w, r, 1<<20)
	if !okRead {
		return
	}
	var req generateImageBody
	if !decodeJSON(w, body, &req) {
		return
	}
	digest := idempotency.ComputePayloadSHA256WithQuery(r.Method, "/v1/images/generations", r.URL.RawQuery, body)
	claim, handled := h.beginIdempotency(w, r, scope, "/v1/images/generations", digest)
	if handled {
		return
	}
	resp, err := h.Svc.GenerateImage(r.Context(), scope, GenerateImageRequest{
		Model: req.Model, Prompt: req.Prompt, Size: req.Size, Quality: req.Quality, N: req.N,
		Provenance: provenanceEnabled(r),
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		fail(w, err)
		return
	}
	out, _ := json.Marshal(resp)
	applyProvenanceHeader(w, resp.Provenance)
	if claim != nil {
		headers := map[string]string{"Content-Type": "application/json"}
		if resp.Provenance {
			headers["X-Tanpopo-Synthetic-Provenance"] = "true"
		}
		claim.Complete(r.Context(), http.StatusOK, headers, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// EditImages handles POST /v1/images/edits (multipart).
func (h *Handler) EditImages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/images/edits")
	if !ok {
		return
	}
	defer done()
	r.Body = http.MaxBytesReader(w, r.Body, h.MaxRequestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "multipart/form-data required.", false)
		return
	}
	var (
		imageRec, maskRec   *staging.FileRecord
		imageName, maskName string
		fields              = map[string]string{}
	)
	discard := func() {
		var ids []string
		if imageRec != nil {
			ids = append(ids, imageRec.ID)
		}
		if maskRec != nil {
			ids = append(ids, maskRec.ID)
		}
		h.discardStaged(r.Context(), scope, ids...)
	}
	for {
		part, nerr := mr.NextPart()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			discard()
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed multipart body.", false)
			return
		}
		name := part.FormName()
		switch name {
		case "image", "mask":
			isImage := name == "image"
			if (isImage && imageRec != nil) || (!isImage && maskRec != nil) {
				discard()
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Duplicate file part.", false)
				return
			}
			filename := part.FileName()
			if filename == "" {
				filename = name
			}
			rec, serr := h.stageStream(r.Context(), scope, part, staging.PurposeVision, filename)
			if serr != nil {
				discard()
				h.writeStageError(w, serr)
				return
			}
			if isImage {
				imageRec, imageName = rec, filename
			} else {
				maskRec, maskName = rec, filename
			}
		case "prompt", "model", "size", "quality", "n":
			limit := int64(4096)
			if name == "prompt" {
				limit = MaxPromptBytes
			}
			v, okScalar := readScalarField(part, limit)
			if !okScalar {
				discard()
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Multipart field out of bounds.", false)
				return
			}
			fields[name] = v
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 64*1024))
		}
		_ = part.Close()
	}
	if imageRec == nil {
		discard()
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "image file part is required.", false)
		return
	}
	nVal, _ := strconv.ParseInt(strings.TrimSpace(fields["n"]), 10, 64)
	maskID, maskSize, maskTok := "", int64(0), ""
	if maskRec != nil {
		maskID, maskSize, maskTok = maskRec.ID, maskRec.PlaintextSizeBytes, maskName
	}
	digestMaterial := strings.Join([]string{
		fields["model"], fields["prompt"], fields["size"], fields["quality"],
		strconv.FormatInt(nVal, 10), imageName, strconv.FormatInt(imageRec.PlaintextSizeBytes, 10),
		maskTok, strconv.FormatInt(maskSize, 10),
	}, "\x00")
	digest := idempotency.ComputePayloadSHA256(r.Method, "/v1/images/edits", []byte(digestMaterial))
	claim, handled := h.beginIdempotency(w, r, scope, "/v1/images/edits", digest)
	if handled {
		discard()
		return
	}
	resp, err := h.Svc.EditImage(r.Context(), scope, EditImageRequest{
		Model: fields["model"], Prompt: fields["prompt"], Size: fields["size"], Quality: fields["quality"], N: nVal,
		ImageFileID: imageRec.ID, MaskFileID: maskID, Provenance: provenanceEnabled(r),
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		discard()
		fail(w, err)
		return
	}
	out, _ := json.Marshal(resp)
	applyProvenanceHeader(w, resp.Provenance)
	if claim != nil {
		headers := map[string]string{"Content-Type": "application/json"}
		if resp.Provenance {
			headers["X-Tanpopo-Synthetic-Provenance"] = "true"
		}
		claim.Complete(r.Context(), http.StatusOK, headers, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// --- Async video ---

type createVideoBody struct {
	Model           string `json:"model"`
	Prompt          string `json:"prompt"`
	DurationMs      int64  `json:"duration_ms"`
	Resolution      string `json:"resolution"`
	ResolutionTier  string `json:"resolution_tier"`
	ReferenceFileID string `json:"reference_file_id"`
}

func videoJobJSON(rec *JobRecord) map[string]any {
	m := map[string]any{
		"id":                   rec.ID,
		"object":               "video",
		"model":                rec.Model,
		"connection_id":        rec.ConnectionID,
		"modality":             rec.Modality,
		"escrow_id":            rec.EscrowID,
		"state":                rec.State,
		"resolution_tier":      rec.ResolutionTier,
		"rendered_duration_ms": rec.RenderedDurationMs,
		"asset_expires_at_ms":  rec.AssetExpiresAtMs,
		"created_at_ms":        rec.CreatedAtMs,
		"escrow_pico_str":      rec.EscrowedPicos.String(),
		"settled_pico_str":     rec.SettledPicos.String(),
		"settled_micros":       microsOf(rec.SettledPicos),
	}
	if rec.SettlementState != "" {
		m["settlement_state"] = rec.SettlementState
	}
	if rec.StagedOutputFileID != "" {
		m["staged_output_file_id"] = rec.StagedOutputFileID
		m["content_url"] = "/v1/videos/" + rec.ID + "/content"
	}
	return m
}

// CreateVideo handles POST /v1/videos.
func (h *Handler) CreateVideo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/videos")
	if !ok {
		return
	}
	defer done()
	body, okRead := readJSONBody(w, r, 1<<20)
	if !okRead {
		return
	}
	var req createVideoBody
	if !decodeJSON(w, body, &req) {
		return
	}
	resolution := req.ResolutionTier
	if resolution == "" {
		resolution = req.Resolution
	}
	digest := idempotency.ComputePayloadSHA256WithQuery(r.Method, "/v1/videos", r.URL.RawQuery, body)
	claim, handled := h.beginIdempotency(w, r, scope, "/v1/videos", digest)
	if handled {
		return
	}
	job, err := h.Svc.CreateVideoJob(r.Context(), scope, CreateVideoRequest{
		Model: req.Model, Prompt: req.Prompt, DurationMs: req.DurationMs,
		ResolutionTier: resolution, ReferenceFileID: req.ReferenceFileID,
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		fail(w, err)
		return
	}
	out, _ := json.Marshal(videoJobJSON(job))
	if claim != nil {
		claim.Complete(r.Context(), http.StatusAccepted, map[string]string{"Content-Type": "application/json"}, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write(out)
}

// GetVideo handles GET /v1/videos/{videoId}.
func (h *Handler) GetVideo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/videos/{videoId}")
	if !ok {
		return
	}
	defer done()
	job, err := h.Svc.GetVideoJob(r.Context(), scope, r.PathValue("videoId"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, videoJobJSON(job))
}

// CancelVideo handles POST /v1/videos/{videoId}/cancel and
// DELETE /v1/videos/{videoId}.
func (h *Handler) CancelVideo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	routePath := "/v1/videos/{videoId}/cancel"
	if r.Method == http.MethodDelete {
		routePath = "/v1/videos/{videoId}"
	}
	scope, done, ok := h.Auth.Authenticate(w, r, routePath)
	if !ok {
		return
	}
	defer done()
	videoID := r.PathValue("videoId")
	digest := idempotency.ComputePayloadSHA256(r.Method, routePath, []byte(videoID))
	claim, handled := h.beginIdempotency(w, r, scope, routePath, digest)
	if handled {
		return
	}
	job, err := h.Svc.CancelVideoJob(r.Context(), scope, videoID)
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		fail(w, err)
		return
	}
	out, _ := json.Marshal(videoJobJSON(job))
	if claim != nil {
		claim.Complete(r.Context(), http.StatusOK, map[string]string{"Content-Type": "application/json"}, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// VideoContent handles GET /v1/videos/{videoId}/content.
func (h *Handler) VideoContent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/videos/{videoId}/content")
	if !ok {
		return
	}
	defer done()
	rc, job, err := h.Svc.OpenVideoContent(r.Context(), scope, r.PathValue("videoId"))
	if err != nil {
		fail(w, err)
		return
	}
	defer func() { _ = rc.Close() }()
	// Synthetic provenance attaches on retrieval (AC-128-02).
	w.Header().Set("X-Tanpopo-Synthetic-Provenance", "true")
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("X-Tanpopo-Video-State", job.State)
	buf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(w, rc, buf); err != nil {
		return
	}
}

// --- Speech (TTS) ---

type speechBody struct {
	Model          string `json:"model"`
	Input          string `json:"input"`
	Voice          string `json:"voice"`
	ResponseFormat string `json:"response_format"`
	Stream         bool   `json:"stream"`
}

// Speech handles POST /v1/audio/speech. The synthesized audio body
// streams to the client with settlement metering headers; the
// idempotency claim stores the same bytes for exact replay.
func (h *Handler) Speech(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/audio/speech")
	if !ok {
		return
	}
	defer done()
	body, okRead := readJSONBody(w, r, 1<<20)
	if !okRead {
		return
	}
	var req speechBody
	if !decodeJSON(w, body, &req) {
		return
	}
	digest := idempotency.ComputePayloadSHA256WithQuery(r.Method, "/v1/audio/speech", r.URL.RawQuery, body)
	claim, handled := h.beginIdempotency(w, r, scope, "/v1/audio/speech", digest)
	if handled {
		return
	}
	resp, err := h.Svc.SynthesizeSpeech(r.Context(), scope, SpeechRequest{
		Model: req.Model, Input: req.Input, Voice: req.Voice, ResponseFormat: req.ResponseFormat,
		Provenance: provenanceEnabled(r),
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		fail(w, err)
		return
	}
	headers := map[string]string{
		"Content-Type":               resp.ContentType,
		"X-Tanpopo-TTS-Utf8-Chars":   strconv.FormatInt(resp.UTF8Chars, 10),
		"X-Tanpopo-Settled-Pico-Str": resp.Settlement.SettledPicoStr,
		"X-Tanpopo-Settled-Micros":   strconv.FormatInt(resp.Settlement.SettledMicros, 10),
		"X-Tanpopo-Settlement-State": resp.Settlement.SettlementState,
		"X-Tanpopo-Escrow-Pico-Str":  resp.Settlement.EscrowPicoStr,
	}
	if resp.Provenance {
		headers["X-Tanpopo-Synthetic-Provenance"] = "true"
	}
	if claim != nil {
		claim.Complete(r.Context(), http.StatusOK, headers, resp.Audio)
	}
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, bytes.NewReader(resp.Audio))
}

// --- Transcription / translation (STT) ---

type transcribeJSONBody struct {
	Model      string `json:"model"`
	FileID     string `json:"file_id"`
	DurationMs int64  `json:"duration_ms"`
	Language   string `json:"language"`
}

// Transcriptions handles POST /v1/audio/transcriptions.
func (h *Handler) Transcriptions(w http.ResponseWriter, r *http.Request) {
	h.transcribe(w, r, false)
}

// Translations handles POST /v1/audio/translations.
func (h *Handler) Translations(w http.ResponseWriter, r *http.Request) {
	h.transcribe(w, r, true)
}

func (h *Handler) transcribe(w http.ResponseWriter, r *http.Request, translate bool) {
	routePath := "/v1/audio/transcriptions"
	if translate {
		routePath = "/v1/audio/translations"
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, routePath)
	if !ok {
		return
	}
	defer done()
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "application/json" {
		h.transcribeJSON(w, r, scope, routePath, translate)
		return
	}
	h.transcribeMultipart(w, r, scope, routePath, translate)
}

func (h *Handler) transcribeJSON(w http.ResponseWriter, r *http.Request, scope Scope, routePath string, translate bool) {
	body, okRead := readJSONBody(w, r, 1<<20)
	if !okRead {
		return
	}
	var req transcribeJSONBody
	if !decodeJSON(w, body, &req) {
		return
	}
	digest := idempotency.ComputePayloadSHA256WithQuery(r.Method, routePath, r.URL.RawQuery, body)
	claim, handled := h.beginIdempotency(w, r, scope, routePath, digest)
	if handled {
		return
	}
	resp, err := h.Svc.TranscribeAudio(r.Context(), scope, TranscribeRequest{
		Model: req.Model, AudioFileID: req.FileID, DurationMs: req.DurationMs,
		Language: req.Language, Translate: translate,
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		fail(w, err)
		return
	}
	out, _ := json.Marshal(resp)
	if claim != nil {
		claim.Complete(r.Context(), http.StatusOK, map[string]string{"Content-Type": "application/json"}, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (h *Handler) transcribeMultipart(w http.ResponseWriter, r *http.Request, scope Scope, routePath string, translate bool) {
	r.Body = http.MaxBytesReader(w, r.Body, h.MaxRequestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "multipart/form-data or JSON file_id required.", false)
		return
	}
	var (
		audioRec  *staging.FileRecord
		audioName string
		fields    = map[string]string{}
	)
	discard := func() {
		if audioRec != nil {
			h.discardStaged(r.Context(), scope, audioRec.ID)
		}
	}
	for {
		part, nerr := mr.NextPart()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			discard()
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed multipart body.", false)
			return
		}
		name := part.FormName()
		switch name {
		case "file":
			if audioRec != nil {
				discard()
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Duplicate file part.", false)
				return
			}
			filename := part.FileName()
			if filename == "" {
				filename = "audio"
			}
			rec, serr := h.stageStream(r.Context(), scope, part, staging.PurposeAudio, filename)
			if serr != nil {
				discard()
				h.writeStageError(w, serr)
				return
			}
			audioRec, audioName = rec, filename
		case "model", "language", "duration_ms":
			v, okScalar := readScalarField(part, 4096)
			if !okScalar {
				discard()
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Multipart field out of bounds.", false)
				return
			}
			fields[name] = v
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 64*1024))
		}
		_ = part.Close()
	}
	if audioRec == nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "file part is required.", false)
		return
	}
	durationMs, _ := strconv.ParseInt(strings.TrimSpace(fields["duration_ms"]), 10, 64)
	digestMaterial := strings.Join([]string{
		fields["model"], fields["language"], strconv.FormatInt(durationMs, 10),
		audioName, strconv.FormatInt(audioRec.PlaintextSizeBytes, 10),
	}, "\x00")
	digest := idempotency.ComputePayloadSHA256(r.Method, routePath, []byte(digestMaterial))
	claim, handled := h.beginIdempotency(w, r, scope, routePath, digest)
	if handled {
		discard()
		return
	}
	resp, err := h.Svc.TranscribeAudio(r.Context(), scope, TranscribeRequest{
		Model: fields["model"], AudioFileID: audioRec.ID, DurationMs: durationMs,
		Language: fields["language"], Translate: translate,
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		discard()
		fail(w, err)
		return
	}
	out, _ := json.Marshal(resp)
	if claim != nil {
		claim.Complete(r.Context(), http.StatusOK, map[string]string{"Content-Type": "application/json"}, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// --- Document OCR ---

type ocrBody struct {
	Model                string          `json:"model"`
	FileID               string          `json:"file_id"`
	DocumentURL          string          `json:"document_url"`
	DocumentBase64       string          `json:"document_base64"`
	StructuredAnnotation bool            `json:"structured_annotation"`
	AnnotationSchema     json.RawMessage `json:"annotation_schema"`
}

// OCR handles POST /v1/ocr. Exactly one document source is
// accepted: a READY staged file_id (purpose ocr), inline
// document_base64 staged in-boundary, or a document_url fetched
// only when policy explicitly allows it (fail-closed default).
func (h *Handler) OCR(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/ocr")
	if !ok {
		return
	}
	defer done()
	// Inline base64 documents ride the JSON body within the staged cap.
	bodyCap := h.MaxMediaBytes + (1 << 20)
	body, okRead := readJSONBody(w, r, bodyCap)
	if !okRead {
		return
	}
	var req ocrBody
	if !decodeJSON(w, body, &req) {
		return
	}
	sources := 0
	if req.FileID != "" {
		sources++
	}
	if req.DocumentURL != "" {
		sources++
	}
	if req.DocumentBase64 != "" {
		sources++
	}
	if sources != 1 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Exactly one of file_id, document_url, document_base64 is required.", false)
		return
	}
	var (
		fileID        string
		sourceToken   string
		stagedThisReq string
	)
	switch {
	case req.FileID != "":
		fileID = req.FileID
		sourceToken = "file:" + req.FileID
	case req.DocumentURL != "":
		if !h.Svc.RemoteDocumentAllowed(r.Context(), scope, req.Model) {
			writeError(w, http.StatusBadRequest, "remote_document_url_disabled", "invalid_request_error", "Fetching remote document URLs is disabled by gateway policy.", false)
			return
		}
		data, _, ferr := blob.FetchBoundedRemoteDocument(r.Context(), req.DocumentURL, h.RemotePolicy, h.MaxMediaBytes)
		if ferr != nil {
			fail(w, ferr)
			return
		}
		rec, serr := h.stageStream(r.Context(), scope, bytes.NewReader(data), staging.PurposeOCR, documentFilename(data))
		if serr != nil {
			h.writeStageError(w, serr)
			return
		}
		fileID = rec.ID
		stagedThisReq = rec.ID
		sourceToken = "url:" + req.DocumentURL
	case req.DocumentBase64 != "":
		data, derr := decodeDocumentBase64(req.DocumentBase64, h.MaxMediaBytes)
		if derr != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "document_base64 is invalid or exceeds the size ceiling.", false)
			return
		}
		rec, serr := h.stageStream(r.Context(), scope, bytes.NewReader(data), staging.PurposeOCR, documentFilename(data))
		if serr != nil {
			h.writeStageError(w, serr)
			return
		}
		fileID = rec.ID
		stagedThisReq = rec.ID
		sourceToken = "sha256:" + rec.PlaintextSHA256
	}
	discard := func() {
		if stagedThisReq != "" {
			h.discardStaged(r.Context(), scope, stagedThisReq)
		}
	}
	schemaTok := string(req.AnnotationSchema)
	digestMaterial := strings.Join([]string{
		req.Model, strconv.FormatBool(req.StructuredAnnotation), schemaTok, sourceToken,
	}, "\x00")
	digest := idempotency.ComputePayloadSHA256(r.Method, "/v1/ocr", []byte(digestMaterial))
	claim, handled := h.beginIdempotency(w, r, scope, "/v1/ocr", digest)
	if handled {
		discard()
		return
	}
	resp, err := h.Svc.ExtractOCR(r.Context(), scope, OCRRequest{
		Model: req.Model, FileID: fileID,
		StructuredAnnotation: req.StructuredAnnotation, AnnotationSchema: req.AnnotationSchema,
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		discard()
		fail(w, err)
		return
	}
	out, _ := json.Marshal(resp)
	if claim != nil {
		claim.Complete(r.Context(), http.StatusOK, map[string]string{"Content-Type": "application/json"}, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func documentFilename(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "document.pdf"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "document.png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "document.jpg"
	default:
		return "document"
	}
}

func decodeDocumentBase64(s string, maxBytes int64) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "data:") {
		if idx := strings.Index(s, ","); idx >= 0 {
			s = s[idx+1:]
		}
	}
	dec := base64.NewDecoder(base64.StdEncoding, strings.NewReader(s))
	data, err := io.ReadAll(io.LimitReader(dec, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("document exceeds size ceiling")
	}
	return data, nil
}
