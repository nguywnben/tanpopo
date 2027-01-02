// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

type fileResource struct {
	ID                   string   `json:"id"`
	Object               string   `json:"object"`
	Bytes                int64    `json:"bytes"`
	Filename             string   `json:"filename"`
	Purpose              string   `json:"purpose"`
	Status               string   `json:"status"`
	CreatedAt            int64    `json:"created_at"`
	MimeType             string   `json:"mime_type,omitempty"`
	SHA256               string   `json:"sha256,omitempty"`
	PinnedConnectionID   string   `json:"pinned_connection_id,omitempty"`
	DLPVerdict           string   `json:"dlp_verdict,omitempty"`
	UpstreamProviderRefs []string `json:"upstream_provider_refs,omitempty"`
}

func toResource(rec *staging.FileRecord) fileResource {
	out := fileResource{
		ID: rec.ID, Object: "file", Bytes: rec.PlaintextSizeBytes,
		Filename: rec.FilenameSanitized, Purpose: string(rec.Purpose),
		Status: string(rec.State), CreatedAt: rec.CreatedAtMs / 1000,
		MimeType: rec.DetectedMimeType, SHA256: rec.PlaintextSHA256,
		DLPVerdict: string(rec.Verdict),
	}
	if rec.HasPinnedConnection {
		out.PinnedConnectionID = rec.PinnedConnectionID
	}
	if len(rec.UpstreamProviderRefs) > 0 {
		out.UpstreamProviderRefs = rec.UpstreamProviderRefs
	}
	return out
}

func (h *Handler) failStore(w http.ResponseWriter, reqID string, err error) {
	switch {
	case errors.Is(err, staging.ErrNotFound):
		writeError(w, reqID, http.StatusNotFound, "resource_not_found", "not_found_error", "The requested staged file does not exist.", false)
	case errors.Is(err, staging.ErrQuotaExceeded):
		// ADR-CAND-25/§2.1: quota shedding is HTTP 507 so SQLite WAL
		// commits are never starved by uploads.
		writeError(w, reqID, http.StatusInsufficientStorage, "staging_quota_exceeded", "quota_error", "Staging quota or disk headroom exceeded.", true)
	case errors.Is(err, staging.ErrFileTooLarge):
		writeError(w, reqID, http.StatusRequestEntityTooLarge, "payload_too_large", "invalid_request_error", "Staged file exceeds the maximum size.", false)
	case errors.Is(err, staging.ErrOffsetMismatch):
		writeError(w, reqID, http.StatusConflict, "chunk_offset_mismatch", "conflict_error", "Chunk index does not match the current staged offset.", false)
	case errors.Is(err, staging.ErrQuarantinedUnusable):
		writeError(w, reqID, http.StatusUnprocessableEntity, "quarantined_file_unusable", "security_dlp_error", "Quarantined staged file is unusable.", false)
	case errors.Is(err, staging.ErrFileReferenced):
		writeError(w, reqID, http.StatusConflict, "file_referenced_by_active_batch", "conflict_error", "Staged file is referenced by an active batch.", false)
	case errors.Is(err, staging.ErrInvalidState):
		writeError(w, reqID, http.StatusConflict, "invalid_state_conflict", "conflict_error", "Staged file state does not permit this operation.", false)
	case errors.Is(err, staging.ErrIntegrity):
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Staged content integrity check failed.", true)
	default:
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Staged file operation failed.", true)
	}
}

// Upload handles POST /v1/files (multipart staged upload + scan).
// The file part is streamed into the StagingStore in place (multipart
// readers discard unread part remainders), so form fields arriving
// after the file part are reconciled via UpdateUploadMeta pre-scan.
func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/files")
	if !ok {
		return
	}
	defer done()
	if r.Method != http.MethodPost {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "multipart/form-data body required.", false)
		return
	}
	var (
		purpose  string
		pinned   string
		filename string
		seenFile bool
		sess     *staging.UploadSession
		recID    string
		claim    *idempotency.Claim
	)
	abortClaim := func() {
		if claim != nil {
			claim.Abort(r.Context())
		}
	}
	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			if sess != nil {
				_ = sess.Abort(r.Context())
			}
			abortClaim()
			writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed multipart body.", false)
			return
		}
		name := part.FormName()
		if name == "file" {
			if seenFile {
				if sess != nil {
					_ = sess.Abort(r.Context())
				}
				abortClaim()
				writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Duplicate file part.", false)
				return
			}
			seenFile = true
			filename = part.FileName()
			// Claim idempotency from metadata known so far, then stream
			// the part immediately (NextPart would discard it unread).
			// Idempotency digest covers filename+purpose+pinned only:
			// the streaming upload cannot hash content before Begin,
			// so a replay with identical fields returns the original
			// record even if the bytes differ (recorded residual).
			digest := idempotency.ComputePayloadSHA256(r.Method, "/v1/files", []byte(filename+"\x00"+purpose+"\x00"+pinned))
			var handled bool
			claim, handled = h.beginIdempotency(w, r, reqID, scope, "/v1/files", digest)
			if handled {
				return
			}
			beginPurpose := staging.Purpose(purpose)
			if !beginPurpose.Valid() {
				beginPurpose = staging.PurposeBatch
			}
			var berr error
			sess, _, berr = h.Store.BeginUpload(r.Context(), scope.stagingScope(), staging.UploadMeta{
				Filename: filename, Purpose: beginPurpose,
				PinnedConnectionID: pinned, CreatedByVKeyID: scope.VirtualKeyID,
				DeclaredSize: r.ContentLength,
			})
			if berr != nil {
				abortClaim()
				h.failStore(w, reqID, berr)
				return
			}
			recID = sess.FileID()
			if _, cerr := io.CopyBuffer(sess, io.LimitReader(part, staging.MaxFileBytesDefault+1), make([]byte, 64*1024)); cerr != nil {
				_ = sess.Abort(r.Context())
				abortClaim()
				h.failStore(w, reqID, cerr)
				return
			}
			if ferr := sess.Finish(r.Context()); ferr != nil {
				abortClaim()
				h.failStore(w, reqID, ferr)
				return
			}
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(part, 4096))
		if rerr != nil {
			if sess != nil {
				_ = sess.Abort(r.Context())
			}
			abortClaim()
			writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed form field.", false)
			return
		}
		switch name {
		case "purpose":
			purpose = strings.TrimSpace(string(raw))
		case "pinned_connection_id", "connection_id":
			pinned = strings.TrimSpace(string(raw))
		}
	}
	if !seenFile || purpose == "" {
		if sess != nil {
			_ = sess.Abort(r.Context())
		}
		abortClaim()
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Multipart fields file and purpose are required.", false)
		return
	}
	if !staging.Purpose(purpose).Valid() {
		if recID != "" {
			// Upload already Finished: Abort cannot unwind sealed
			// segments, so fence the strand via quarantine-by-ID.
			_ = h.Store.Quarantine(r.Context(), scope.stagingScope(), recID)
		} else {
			_ = sess.Abort(r.Context())
		}
		abortClaim()
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Unsupported purpose.", false)
		return
	}
	// Reconcile metadata that arrived after the file part.
	if uerr := h.Store.UpdateUploadMeta(r.Context(), scope.stagingScope(), recID, staging.Purpose(purpose), pinned); uerr != nil {
		// The upload already Finished (segments sealed, quota held):
		// quarantine by ID so the strand is fenced from use and
		// visible to the cleaner instead of silently orphaned.
		_ = h.Store.Quarantine(r.Context(), scope.stagingScope(), recID)
		abortClaim()
		h.failStore(w, reqID, uerr)
		return
	}
	h.scanAndReady(w, r, reqID, scope, claim, recID)
}

// scanAndReady inspects a DLP_SCANNING file and transitions it to READY
// or QUARANTINED_DLP, writing the terminal resource/error response.
func (h *Handler) scanAndReady(w http.ResponseWriter, r *http.Request, reqID string, scope Scope, claim *idempotency.Claim, fileID string) {
	rec, err := h.Store.Get(r.Context(), scope.stagingScope(), fileID)
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		h.failStore(w, reqID, err)
		return
	}
	result, viol := h.ScanStaged(r.Context(), scope, rec)
	if viol != nil {
		if qerr := h.Store.Quarantine(r.Context(), scope.stagingScope(), fileID); qerr != nil {
			// Surface the fence failure: the file stays DLP_SCANNING
			// (never READY) and the caller sees the store error.
			if claim != nil {
				claim.Abort(r.Context())
			}
			h.failStore(w, reqID, qerr)
			return
		}
		if claim != nil {
			claim.Abort(r.Context())
		}
		if viol.Kind == "mime" {
			writeError(w, reqID, http.StatusUnsupportedMediaType, "unsupported_media_type", "invalid_request_error", viol.Message, false)
			return
		}
		writeError(w, reqID, http.StatusUnprocessableEntity, "staged_file_dlp_quarantined", "security_dlp_error", viol.Message, false)
		return
	}
	if merr := h.Store.MarkReady(r.Context(), scope.stagingScope(), fileID, result.MIMEType, result.SHA256Hex); merr != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		h.failStore(w, reqID, merr)
		return
	}
	ready, err := h.Store.Get(r.Context(), scope.stagingScope(), fileID)
	if err != nil {
		h.failStore(w, reqID, err)
		return
	}
	body := writeJSON(w, reqID, http.StatusOK, toResource(ready))
	completeIdempotency(r.Context(), claim, http.StatusOK, body)
}

// List handles GET /v1/files.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodGet {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/files")
	if !ok {
		return
	}
	defer done()
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "limit must be 1..100.", false)
			return
		}
		limit = n
	}
	recs, next, hasMore, err := h.Store.List(r.Context(), scope.stagingScope(), r.URL.Query().Get("cursor"), limit)
	if err != nil {
		h.failStore(w, reqID, err)
		return
	}
	data := make([]fileResource, 0, len(recs))
	for _, rec := range recs {
		data = append(data, toResource(rec))
	}
	var nextCursor any
	if hasMore {
		nextCursor = next
	} else {
		nextCursor = nil
	}
	writeJSON(w, reqID, http.StatusOK, map[string]any{
		"object": "list", "data": data, "next_cursor": nextCursor, "has_more": hasMore,
	})
}

// GetFile handles GET /v1/files/{fileId}.
func (h *Handler) GetFile(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodGet {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/files/{fileId}")
	if !ok {
		return
	}
	defer done()
	rec, err := h.Store.Get(r.Context(), scope.stagingScope(), r.PathValue("fileId"))
	if err != nil {
		h.failStore(w, reqID, err)
		return
	}
	writeJSON(w, reqID, http.StatusOK, toResource(rec))
}

// Content handles GET /v1/files/{fileId}/content.
func (h *Handler) Content(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodGet {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/files/{fileId}/content")
	if !ok {
		return
	}
	defer done()
	rc, rec, err := h.Store.OpenPlaintext(r.Context(), scope.stagingScope(), r.PathValue("fileId"))
	if err != nil {
		if errors.Is(err, staging.ErrInvalidState) && rec != nil && rec.State != staging.StateShreddedDeleted && rec.State != staging.StateExpiring {
			writeError(w, reqID, http.StatusUnprocessableEntity, "dlp_unscanned_file_egress_blocked", "security_dlp_error", "Staged file has not completed in-boundary DLP inspection.", false)
			return
		}
		if errors.Is(err, staging.ErrInvalidState) {
			writeError(w, reqID, http.StatusNotFound, "resource_not_found", "not_found_error", "The requested staged file does not exist.", false)
			return
		}
		h.failStore(w, reqID, err)
		return
	}
	defer func() { _ = rc.Close() }()
	if rec.DetectedMimeType != "" {
		w.Header().Set("Content-Type", rec.DetectedMimeType)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Length", strconv.FormatInt(rec.PlaintextSizeBytes, 10))
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.Header().Set("Cache-Control", "no-store")
	filename := rec.FilenameSanitized
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyBuffer(w, rc, make([]byte, 64*1024))
}

// Delete handles DELETE /v1/files/{fileId}: fence, purge upstream, shred.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodDelete {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "DELETE required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/files/{fileId}")
	if !ok {
		return
	}
	defer done()
	fileID := r.PathValue("fileId")
	digest := idempotency.ComputePayloadSHA256(r.Method, "/v1/files/{fileId}", []byte(fileID))
	claim, handled := h.beginIdempotency(w, r, reqID, scope, "/v1/files/{fileId}", digest)
	if handled {
		return
	}
	rec, err := h.Store.BeginExpiring(r.Context(), scope.stagingScope(), fileID)
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		h.failStore(w, reqID, err)
		return
	}
	if h.Purger != nil && len(rec.UpstreamProviderRefs) > 0 {
		if perr := h.Purger.Purge(r.Context(), scope.OrgID, scope.ProjectID, fileID, rec.UpstreamProviderRefs); perr != nil {
			if claim != nil {
				claim.Abort(r.Context())
			}
			writeError(w, reqID, http.StatusBadGateway, "upstream_purge_failed", "api_error", "Upstream copy purge failed; deletion will retry.", true)
			return
		}
	}
	if serr := h.Store.Shred(r.Context(), scope.stagingScope(), fileID); serr != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		h.failStore(w, reqID, serr)
		return
	}
	body := writeJSON(w, reqID, http.StatusOK, map[string]any{
		"id": fileID, "object": "file", "deleted": true,
	})
	completeIdempotency(r.Context(), claim, http.StatusOK, body)
}

type createUploadRequest struct {
	Filename           string `json:"filename"`
	Purpose            string `json:"purpose"`
	PinnedConnectionID string `json:"pinned_connection_id"`
	DeclaredSizeBytes  *int64 `json:"declared_size_bytes"`
	TTLSeconds         *int64 `json:"ttl_seconds"`
}

// CreateUpload handles POST /v1/uploads (resumable session create).
func (h *Handler) CreateUpload(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodPost {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/uploads")
	if !ok {
		return
	}
	defer done()
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var req createUploadRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed create-upload body.", false)
		return
	}
	if req.Filename == "" || !staging.Purpose(req.Purpose).Valid() {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "filename and a supported purpose are required.", false)
		return
	}
	declared := int64(-1)
	if req.DeclaredSizeBytes != nil {
		declared = *req.DeclaredSizeBytes
	}
	meta := staging.UploadMeta{
		Filename: req.Filename, Purpose: staging.Purpose(req.Purpose),
		PinnedConnectionID: req.PinnedConnectionID, CreatedByVKeyID: scope.VirtualKeyID,
		DeclaredSize: declared,
	}
	if req.TTLSeconds != nil && *req.TTLSeconds > 0 {
		meta.TTLMs = *req.TTLSeconds * 1000
	}
	sess, rec, err := h.Store.BeginUpload(r.Context(), scope.stagingScope(), meta)
	if err != nil {
		h.failStore(w, reqID, err)
		return
	}
	// Release the session fd/DEK/reservation without finishing: the
	// row stays UPLOADING_STAGED and each append unwraps per call
	// (CR R6 — discarding the handle leaked all three).
	_ = sess.Close()
	writeJSON(w, reqID, http.StatusOK, toResource(rec))
}

// AppendChunk handles PUT /v1/uploads/{fileId}/chunks with
// X-Tanpopo-Chunk-Index and X-Tanpopo-Chunk-Final headers.
func (h *Handler) AppendChunk(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodPut {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "PUT required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/uploads/{fileId}/chunks")
	if !ok {
		return
	}
	defer done()
	idx, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Tanpopo-Chunk-Index")), 10, 64)
	if err != nil || idx < 0 {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "X-Tanpopo-Chunk-Index must be a non-negative integer.", false)
		return
	}
	finalRaw := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Tanpopo-Chunk-Final")))
	final := finalRaw == "true" || finalRaw == "1"
	r.Body = http.MaxBytesReader(w, r.Body, (4<<20)+1)
	segment, rerr := io.ReadAll(r.Body)
	if rerr != nil {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed chunk body.", false)
		return
	}
	rec, err := h.Store.AppendSegment(r.Context(), scope.stagingScope(), r.PathValue("fileId"), idx, segment, final)
	if err != nil {
		h.failStore(w, reqID, err)
		return
	}
	writeJSON(w, reqID, http.StatusOK, toResource(rec))
}

// CompleteUpload handles POST /v1/uploads/{fileId}/complete: seals the
// final frame (when still UPLOADING_STAGED) then scans to READY.
func (h *Handler) CompleteUpload(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	if r.Method != http.MethodPost {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/uploads/{fileId}/complete")
	if !ok {
		return
	}
	defer done()
	fileID := r.PathValue("fileId")
	scoped := scope.stagingScope()
	rec, err := h.Store.Get(r.Context(), scoped, fileID)
	if err != nil {
		h.failStore(w, reqID, err)
		return
	}
	if rec.State == staging.StateUploadingStaged {
		if _, aerr := h.Store.AppendSegment(r.Context(), scoped, fileID, rec.ChunkCount, nil, true); aerr != nil {
			h.failStore(w, reqID, aerr)
			return
		}
		rec, err = h.Store.Get(r.Context(), scoped, fileID)
		if err != nil {
			h.failStore(w, reqID, err)
			return
		}
	}
	if rec.State != staging.StateDLPScanning {
		writeError(w, reqID, http.StatusConflict, "invalid_state_conflict", "conflict_error", "Staged file is not awaiting inspection.", false)
		return
	}
	h.scanAndReady(w, r, reqID, scope, nil, fileID)
}
