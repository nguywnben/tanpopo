// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package batch

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Handler serves /v1/batches* and /v1/messages/batches* routes.
type Handler struct {
	Svc   *Service
	Auth  Authenticator
	Guard *idempotency.Guard
}

func NewHandler(h Handler) (*Handler, error) {
	if h.Svc == nil {
		return nil, ErrInvalidInput
	}
	if h.Auth == nil {
		return nil, ErrInvalidInput
	}
	return &h, nil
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

type errorDetail struct {
	Code      string `json:"code"`
	Type      string `json:"type"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	Retryable bool   `json:"retryable"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

func writeError(w http.ResponseWriter, reqID string, status int, code, errType, message string, retryable bool) {
	if ec, ok := w.(interface{ SetCanonicalErrorCode(string) }); ok {
		ec.SetCanonicalErrorCode(code)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: errorDetail{
		Code: code, Type: errType, Message: message, RequestID: reqID, Retryable: retryable,
	}})
}

func writeJSON(w http.ResponseWriter, reqID string, status int, body any) []byte {
	raw, err := json.Marshal(body)
	if err != nil {
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Failed to encode response.", true)
		return nil
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
	return raw
}

func (h *Handler) fail(w http.ResponseWriter, reqID string, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, reqID, http.StatusNotFound, "resource_not_found", "not_found_error", "The requested batch job does not exist.", false)
	case errors.Is(err, staging.ErrNotFound):
		writeError(w, reqID, http.StatusNotFound, "resource_not_found", "not_found_error", "The requested staged file does not exist.", false)
	case errors.Is(err, staging.ErrQuarantinedUnusable):
		writeError(w, reqID, http.StatusUnprocessableEntity, "quarantined_file_unusable", "security_dlp_error", "Input file was quarantined by in-boundary DLP inspection.", false)
	case errors.Is(err, ErrFileNotReady):
		writeError(w, reqID, http.StatusUnprocessableEntity, "dlp_unscanned_file_egress_blocked", "security_dlp_error", "Input file has not completed in-boundary DLP inspection.", false)
	case errors.Is(err, ErrItemDLPBlocked):
		writeError(w, reqID, http.StatusUnprocessableEntity, "dlp_unscanned_file_egress_blocked", "security_dlp_error", "Pre-dispatch DLP re-validation blocked a batch item; nothing was dispatched.", false)
	case errors.Is(err, ErrRateCardUnresolved):
		writeError(w, reqID, http.StatusUnprocessableEntity, "rate_card_unresolved", "invalid_request_error", "No effective rate card version covers the requested model.", false)
	case errors.Is(err, ErrLedgerUnresolved):
		writeError(w, reqID, http.StatusServiceUnavailable, "batch_ledger_unresolved", "api_error", "No active budget ledger covers this scope.", true)
	case errors.Is(err, ErrEscrowBudgetExceeded):
		writeError(w, reqID, http.StatusTooManyRequests, "budget_exceeded", "quota_error", "Batch escrow exceeds available budget headroom.", true)
	case errors.Is(err, ErrConnectionUnresolved):
		writeError(w, reqID, http.StatusUnprocessableEntity, "connection_unresolved", "invalid_request_error", "No pinned provider connection could be resolved for this batch.", false)
	case errors.Is(err, ErrIncompleteOutcomes):
		writeError(w, reqID, http.StatusUnprocessableEntity, "incomplete_batch_outcomes", "invalid_request_error", "Outcomes must cover every batch item exactly once.", false)
	case errors.Is(err, ErrInvalidState):
		writeError(w, reqID, http.StatusConflict, "invalid_state_conflict", "conflict_error", "Batch state does not permit this operation.", false)
	case errors.Is(err, ErrInvalidInput):
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Batch request is invalid.", false)
	default:
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Batch operation failed.", true)
	}
}

func picoStr(p fixedpoint.Uint128Pico) string { return p.String() }

func jobResource(j *JobRecord) map[string]any {
	out := map[string]any{
		"id":                   j.ID,
		"object":               "batch",
		"endpoint":             endpointOf(j),
		"status":               j.State,
		"dialect":              j.Dialect,
		"input_file_id":        j.InputFileID,
		"escrow_micros":        microsOf(j.EscrowedPicos),
		"escrow_pico_str":      picoStr(j.EscrowedPicos),
		"created_at":           j.CreatedAtMs / 1000,
		"settlement_state":     j.SettlementState,
		"total_items":          j.TotalItems,
		"succeeded_items":      j.SucceededItems,
		"billed_failed_items":  j.BilledFailedItems,
		"unexecuted_items":     j.UnexecutedItems,
		"pinned_connection_id": j.PinnedConnectionID,
	}
	if j.OutputFileID != "" {
		out["output_file_id"] = j.OutputFileID
	} else {
		out["output_file_id"] = nil
	}
	if j.ErrorFileID != "" {
		out["error_file_id"] = j.ErrorFileID
	} else {
		out["error_file_id"] = nil
	}
	if j.HasSettledAt {
		out["settled_micros"] = microsOf(j.SettledPicos)
		out["settled_pico_str"] = picoStr(j.SettledPicos)
		out["settled_at"] = j.SettledAtMs / 1000
	}
	return out
}

func endpointOf(j *JobRecord) string {
	if j.Endpoint != "" {
		return j.Endpoint
	}
	switch j.Dialect {
	case DialectAnthropic:
		return "/v1/messages"
	case DialectResponses:
		return "/v1/responses"
	default:
		return "/v1/chat/completions"
	}
}

func microsOf(p fixedpoint.Uint128Pico) int64 {
	micros, _, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return 0
	}
	return micros
}

func (h *Handler) beginIdempotency(w http.ResponseWriter, r *http.Request, reqID string, scope Scope, routePattern, digest string) (*idempotency.Claim, bool) {
	if h.Guard == nil {
		return nil, false
	}
	rawKeys := r.Header.Values("Idempotency-Key")
	if len(rawKeys) == 0 {
		return nil, false
	}
	if len(rawKeys) > 1 {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Multiple Idempotency-Key headers are prohibited.", false)
		return nil, true
	}
	key, err := idempotency.ValidateKey(rawKeys[0])
	if err != nil {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Idempotency-Key must be 1..128 printable non-whitespace ASCII characters.", false)
		return nil, true
	}
	res, berr := h.Guard.Begin(r.Context(), idempotency.ScopeKey{
		OrgID: scope.OrgID, ProjectID: scope.ProjectID, VirtualKeyID: scope.VirtualKeyID, IdempotencyKey: key,
	}, digest)
	if berr != nil {
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Failed to claim idempotency key.", true)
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
		w.Header().Set("X-Tanpopo-Request-Id", reqID)
		w.Header().Set("X-Tanpopo-Idempotent-Replay", "true")
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(res.Replay.StatusCode)
		_, _ = w.Write(res.Replay.Body)
		return nil, true
	case idempotency.OutcomeInFlight:
		writeError(w, reqID, http.StatusConflict, "idempotency_in_flight", "conflict_error", "A request with this Idempotency-Key is currently in progress.", true)
	case idempotency.OutcomeIndeterminate:
		writeError(w, reqID, http.StatusConflict, "idempotency_indeterminate_conflict", "conflict_error", "A prior request with this Idempotency-Key ended with an indeterminate outcome; retrying is blocked to prevent duplicate dispatch.", false)
	case idempotency.OutcomeMismatch:
		writeError(w, reqID, http.StatusUnprocessableEntity, "payload_mismatch", "invalid_request_error", "Idempotency-Key was reused with a modified request payload.", false)
	default:
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Unexpected idempotency state.", true)
	}
	return nil, true
}

type createBatchRequest struct {
	InputFileID        string `json:"input_file_id"`
	Endpoint           string `json:"endpoint"`
	CompletionWindow   string `json:"completion_window"`
	PinnedConnectionID string `json:"pinned_connection_id"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, routePath, dialect, forcedEndpoint string) {
	reqID := requestID(r)
	if r.Method != http.MethodPost {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, routePath)
	if !ok {
		return
	}
	defer done()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, rerr := io.ReadAll(r.Body)
	if rerr != nil {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed batch create body.", false)
		return
	}
	var req createBatchRequest
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed batch create body.", false)
		return
	}
	if forcedEndpoint != "" && req.Endpoint != forcedEndpoint {
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "endpoint must be "+forcedEndpoint+" on this route.", false)
		return
	}
	digest := idempotency.ComputePayloadSHA256WithQuery(r.Method, routePath, r.URL.RawQuery, body)
	claim, handled := h.beginIdempotency(w, r, reqID, scope, routePath, digest)
	if handled {
		return
	}
	job, err := h.Svc.Create(r.Context(), scope, dialect, CreateRequest{
		InputFileID: req.InputFileID, Endpoint: req.Endpoint,
		CompletionWindow: req.CompletionWindow, PinnedConnectionID: req.PinnedConnectionID,
	})
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		h.fail(w, reqID, err)
		return
	}
	raw := writeJSON(w, reqID, http.StatusOK, jobResource(job))
	if claim != nil {
		_ = claim.Complete(r.Context(), http.StatusOK, map[string]string{
			"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store",
		}, raw)
	}
}

// CreateOpenAI handles POST /v1/batches.
func (h *Handler) CreateOpenAI(w http.ResponseWriter, r *http.Request) {
	h.create(w, r, "/v1/batches", DialectOpenAI, "")
}

// CreateMessages handles POST /v1/messages/batches.
func (h *Handler) CreateMessages(w http.ResponseWriter, r *http.Request) {
	h.create(w, r, "/v1/messages/batches", DialectAnthropic, "/v1/messages")
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, routePath, dialect string) {
	reqID := requestID(r)
	if r.Method != http.MethodGet {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, routePath)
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
	jobs, next, hasMore, err := h.Svc.List(r.Context(), scope, dialect, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		h.fail(w, reqID, err)
		return
	}
	data := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		data = append(data, jobResource(j))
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

// ListOpenAI handles GET /v1/batches.
func (h *Handler) ListOpenAI(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, "/v1/batches", DialectOpenAI)
}

// ListMessages handles GET /v1/messages/batches.
func (h *Handler) ListMessages(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, "/v1/messages/batches", DialectAnthropic)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, routePath, dialect string) {
	reqID := requestID(r)
	if r.Method != http.MethodGet {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, routePath)
	if !ok {
		return
	}
	defer done()
	job, err := h.Svc.Get(r.Context(), scope, dialect, r.PathValue("batchId"))
	if err != nil {
		h.fail(w, reqID, err)
		return
	}
	writeJSON(w, reqID, http.StatusOK, jobResource(job))
}

// GetOpenAI handles GET /v1/batches/{batchId}.
func (h *Handler) GetOpenAI(w http.ResponseWriter, r *http.Request) {
	h.get(w, r, "/v1/batches/{batchId}", DialectOpenAI)
}

// GetMessages handles GET /v1/messages/batches/{batchId}.
func (h *Handler) GetMessages(w http.ResponseWriter, r *http.Request) {
	h.get(w, r, "/v1/messages/batches/{batchId}", DialectAnthropic)
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request, routePath, dialect string) {
	reqID := requestID(r)
	if r.Method != http.MethodPost {
		writeError(w, reqID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST required.", false)
		return
	}
	scope, done, ok := h.Auth.Authenticate(w, r, routePath)
	if !ok {
		return
	}
	defer done()
	batchID := r.PathValue("batchId")
	digest := idempotency.ComputePayloadSHA256(r.Method, routePath, []byte(batchID))
	claim, handled := h.beginIdempotency(w, r, reqID, scope, routePath, digest)
	if handled {
		return
	}
	job, err := h.Svc.Cancel(r.Context(), scope, dialect, batchID)
	if err != nil {
		if claim != nil {
			claim.Abort(r.Context())
		}
		h.fail(w, reqID, err)
		return
	}
	raw := writeJSON(w, reqID, http.StatusOK, jobResource(job))
	if claim != nil {
		_ = claim.Complete(r.Context(), http.StatusOK, map[string]string{
			"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store",
		}, raw)
	}
}

// CancelOpenAI handles POST /v1/batches/{batchId}/cancel.
func (h *Handler) CancelOpenAI(w http.ResponseWriter, r *http.Request) {
	h.cancel(w, r, "/v1/batches/{batchId}/cancel", DialectOpenAI)
}

// CancelMessages handles POST /v1/messages/batches/{batchId}/cancel.
func (h *Handler) CancelMessages(w http.ResponseWriter, r *http.Request) {
	h.cancel(w, r, "/v1/messages/batches/{batchId}/cancel", DialectAnthropic)
}
