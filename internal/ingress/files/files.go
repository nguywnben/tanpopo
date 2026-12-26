// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package files implements the DLP-scanned /v1/files broker and resumable
// /v1/uploads session surface (TP-IMP-0081, FEAT-126, DOM-21,
// ADR-CAND-25, LC-07).
//
// Zero-outbound-bytes law (BRULE-010/BRULE-026): every upload is sealed
// into the encrypted StagingStore first, then the five-stage in-boundary
// inspector runs over the staged plaintext (MIME magic, archive-bomb
// structure, 64 KiB-window + 4 KiB-overlap BRULE-026 secret/PII scan).
// Only a CLEAN_READY verdict transitions the file to READY; violations
// quarantine and wipe the chunks with 0 bytes ever sent upstream. This
// package performs no upstream calls at all — upstream purge on
// delete/expiry goes through the injected BlindHostCredentialBroker
// port (staging.UpstreamPurger) supplied by serve wiring.
package files

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Scope is the authenticated tenant context for one request. The serve
// wiring adapter fills it from the snapshot VirtualKey match (the same
// authentication contract as the inference handlers).
type Scope struct {
	OrgID        string
	ProjectID    string
	EnvID        string
	VirtualKeyID string
}

func (s Scope) stagingScope() staging.Scope {
	return staging.Scope{OrgID: s.OrgID, ProjectID: s.ProjectID}
}

// Authenticator authenticates one request for routePath. When it returns
// ok=false it has already written the canonical error response; the
// returned done func releases the stream registration.
type Authenticator interface {
	Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)

func (f AuthenticatorFunc) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool) {
	return f(w, r, routePath)
}

// Handler serves /v1/files* and /v1/uploads* routes. Route registration
// lives in the ingress server (DEC-106 refinement); each method here is
// one operation.
type Handler struct {
	Store  *staging.Store
	Auth   Authenticator
	Guard  *idempotency.Guard
	Purger staging.UpstreamPurger
	// Scanner supplies custom guardrail rules; nil uses built-in
	// deterministic detectors only.
	Scanner *guardrail.Scanner
	// MalwareHook and GuardrailHook are the optional Stage-4/Stage-5
	// inspector hooks (ADR-CAND-25 §4.3). Nil skips the stage.
	MalwareHook func(ctx context.Context, scope Scope, rec *staging.FileRecord, plaintext interface {
		ReadAt([]byte, int64) (int, error)
	}, size int64) error
	GuardrailHook func(ctx context.Context, scope Scope, rec *staging.FileRecord, plaintext interface {
		ReadAt([]byte, int64) (int, error)
	}, size int64) error
	NowMs func() int64
}

func NewHandler(h Handler) (*Handler, error) {
	if h.Store == nil {
		return nil, fmt.Errorf("files: non-nil staging.Store is required")
	}
	if h.Auth == nil {
		return nil, fmt.Errorf("files: non-nil Authenticator is required")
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

// beginIdempotency mirrors the inference handlers' claim contract:
// replay short-circuits with the cached response, in-flight conflicts
// 409, payload mismatch 422. digest is the payload hash for this route.
func (h *Handler) beginIdempotency(w http.ResponseWriter, r *http.Request, reqID string, scope Scope, routePath, digest string) (*idempotency.Claim, bool) {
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

func completeIdempotency(ctx context.Context, claim *idempotency.Claim, status int, body []byte) {
	if claim == nil {
		return
	}
	_ = claim.Complete(ctx, status, map[string]string{
		"Content-Type":  "application/json; charset=utf-8",
		"Cache-Control": "no-store",
	}, body)
}

// VaultDEKWrapper adapts the vault Project DEK seal to staging.DEKWrapper
// (TP-IMP-0081 refinement: RecordKindStagedFileDEK). Wrapped form is
// nonce(12) || ciphertext+tag, matching vault SealProjectBlob output.
type VaultDEKWrapper struct {
	Vault *vault.Store
	DB    *sql.DB // retained for future generation reads; unused today
	NowMs func() int64
	Kind  string
}

const RecordKindStagedFileDEK = vault.RecordKindStagedFileDEK

func (w VaultDEKWrapper) kind() string {
	if w.Kind != "" {
		return w.Kind
	}
	return RecordKindStagedFileDEK
}

func (w VaultDEKWrapper) WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) ([]byte, int64, error) {
	meta, err := w.Vault.EnsureProjectDEK(ctx, orgID, projectID)
	if err != nil {
		return nil, 0, err
	}
	nonce, ct, err := w.Vault.SealProjectBlob(ctx, orgID, projectID, w.kind(), fileID, fileDEK)
	if err != nil {
		return nil, 0, err
	}
	gen := meta.KeyGeneration
	if gen < 1 {
		gen = 1
	}
	return append(append([]byte(nil), nonce...), ct...), gen, nil
}

func (w VaultDEKWrapper) UnwrapFileDEK(ctx context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error) {
	if len(wrapped) <= vault.NonceSizeBytes {
		return nil, fmt.Errorf("files: wrapped file DEK too short")
	}
	return w.Vault.UnsealProjectBlob(ctx, orgID, projectID, w.kind(), fileID, wrapped[:vault.NonceSizeBytes], wrapped[vault.NonceSizeBytes:])
}

// GuardrailTextScanner adapts guardrail.Scanner to the batch package's
// per-item DLP re-validation port (batch re-validates every JSONL item
// pre-dispatch, BRULE-026). Findings never expose matched plaintext.
type GuardrailTextScanner struct {
	Scanner *guardrail.Scanner
}

func (g GuardrailTextScanner) ScanText(_ context.Context, data []byte) error {
	s := g.Scanner
	if s == nil {
		s = &guardrail.Scanner{}
	}
	if findings := s.Scan(string(data)); len(findings) > 0 {
		return fmt.Errorf("files: DLP scan blocked item content (%d findings)", len(findings))
	}
	return nil
}
