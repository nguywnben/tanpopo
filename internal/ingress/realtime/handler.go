// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Handler serves POST /v1/realtime/sessions and GET /v1/realtime
// (governed WebSocket upgrade). Routes exist only when the handler
// is wired into the ingress server (nil keeps them absent).
type Handler struct {
	Svc       *Service
	Auth      Authenticator
	Dialer    UpstreamDialer
	Scanner   TextScanner
	Estimator AudioEstimator
	// STTGateAvailable reports an in-boundary STT gate for raw-audio
	// DLP-mandated routes; false fails such admission closed.
	STTGateAvailable bool
	// LockedInstructions/LockedTools/LockedModel optionally pin
	// governed control-frame fields for the deployment's routes.
	LockedModel        string
	LockedInstructions string
	LockedTools        []string
}

func NewHandler(h Handler) (*Handler, error) {
	if h.Svc == nil || h.Auth == nil {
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
	Error           errorDetail          `json:"error"`
	Unsatisfied     []UnsatisfiedControl `json:"unsatisfied_controls,omitempty"`
	RecommendedMode string               `json:"recommended_mode,omitempty"`
}

func writeError(w http.ResponseWriter, reqID string, status int, code, errType, message string, retryable bool) {
	writeErrorBody(w, reqID, status, errorBody{Error: errorDetail{
		Code: code, Type: errType, Message: message, RequestID: reqID, Retryable: retryable,
	}})
}

func writeErrorBody(w http.ResponseWriter, reqID string, status int, body errorBody) {
	if ec, ok := w.(interface{ SetCanonicalErrorCode(string) }); ok {
		ec.SetCanonicalErrorCode(body.Error.Code)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeJSON(w http.ResponseWriter, reqID string, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Failed to encode response.", true)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (h *Handler) fail(w http.ResponseWriter, reqID string, err error) {
	var mismatch *CapabilityMismatchError
	switch {
	case errors.As(err, &mismatch):
		writeErrorBody(w, reqID, http.StatusUnprocessableEntity, errorBody{
			Error: errorDetail{
				Code: "realtime_direct_mode_capability_mismatch", Type: "invalid_request_error",
				Message:   "DIRECT_EPHEMERAL_BROKER cannot enforce one or more policy-mandated controls; use GOVERNED_BIDI_PROXY.",
				RequestID: reqID, Retryable: false,
			},
			Unsatisfied:     mismatch.Unsatisfied,
			RecommendedMode: ModeGoverned,
		})
	case errors.Is(err, ErrActiveSessionNotUnredeemed):
		writeError(w, reqID, http.StatusConflict, "active_session_not_unredeemed", "conflict_error", "An established realtime session cannot be marked unredeemed by handshake-token expiry.", false)
	case errors.Is(err, ErrRawAudioDLPUnsupported):
		writeError(w, reqID, http.StatusUnprocessableEntity, "binary_audio_pre_egress_inspection_unsupported", "security_dlp_error", "Raw audio pre-egress inspection is mandated but no in-boundary STT gate is available.", false)
	case errors.Is(err, ErrConnectTokenExpired):
		writeError(w, reqID, http.StatusUnauthorized, "connect_token_expired", "authentication_error", "The realtime connect token expired before redemption.", false)
	case errors.Is(err, ErrConnectTokenMismatch):
		writeError(w, reqID, http.StatusUnauthorized, "connect_token_invalid", "authentication_error", "The realtime connect/resume token does not match this session.", false)
	case errors.Is(err, ErrNotFound):
		writeError(w, reqID, http.StatusNotFound, "resource_not_found", "not_found_error", "The requested realtime session does not exist.", false)
	case errors.Is(err, ErrEscrowBudgetExceeded):
		writeError(w, reqID, http.StatusTooManyRequests, "budget_exceeded", "quota_error", "Session escrow exceeds available budget headroom.", true)
	case errors.Is(err, ErrLedgerUnresolved):
		writeError(w, reqID, http.StatusServiceUnavailable, "realtime_ledger_unresolved", "api_error", "No active budget ledger covers this scope.", true)
	case errors.Is(err, ErrDirectBrokerUnwired), errors.Is(err, ErrUpstreamUnwired):
		writeError(w, reqID, http.StatusServiceUnavailable, "realtime_transport_unwired", "api_error", "The realtime provider transport is not wired on this deployment.", true)
	case errors.Is(err, ErrInvalidTransition):
		writeError(w, reqID, http.StatusConflict, "invalid_state_conflict", "conflict_error", "Realtime session state does not permit this operation.", false)
	case errors.Is(err, ErrInvalidInput):
		writeError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Realtime request is invalid.", false)
	default:
		writeError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Realtime operation failed.", true)
	}
}

type createRequestJSON struct {
	Mode                 string   `json:"mode"`
	Model                string   `json:"model"`
	ConnectTokenTTLMs    int64    `json:"connect_token_ttl_ms"`
	MaxSessionDurationMs int64    `json:"max_session_duration_ms"`
	Instructions         string   `json:"instructions"`
	Tools                []string `json:"tools"`
}

// CreateSession handles POST /v1/realtime/sessions.
func (h *Handler) CreateSession(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/realtime/sessions")
	if !ok {
		return
	}
	defer done()
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		h.fail(w, reqID, ErrInvalidInput)
		return
	}
	var req createRequestJSON
	if err := json.Unmarshal(body, &req); err != nil {
		h.fail(w, reqID, ErrInvalidInput)
		return
	}
	created, err := h.Svc.Create(r.Context(), scope, CreateRequest{
		Mode: req.Mode, Model: req.Model,
		ConnectTokenTTLMs:    req.ConnectTokenTTLMs,
		MaxSessionDurationMs: req.MaxSessionDurationMs,
		Instructions:         req.Instructions, Tools: req.Tools,
		// AcceptCeilingSettlement is deliberately NOT taken from the
		// client (SA PR #95): ceiling settlement acceptance is
		// route/org policy, resolved by PolicyResolver only.
	})
	if err != nil {
		h.fail(w, reqID, err)
		return
	}
	sess := created.Session
	enforcedBy := "PROVIDER_HARD_CAP_ONLY"
	if sess.Mode == ModeGoverned {
		enforcedBy = "TANPOPO_HOST"
	}
	out := map[string]any{
		"id":                          sess.ID,
		"object":                      "realtime.session",
		"mode":                        sess.Mode,
		"state":                       sess.State,
		"connect_token_expires_at_ms": sess.ConnectTokenExpiresAtMs,
		"max_session_end_ms":          sess.MaxSessionEndMs,
		"max_session_end_enforced_by": enforcedBy,
		"escrow_id":                   sess.EscrowID,
		"settlement_accuracy":         sess.SettlementAccuracy,
	}
	if created.ConnectToken != "" {
		out["connect_token"] = created.ConnectToken
	}
	if created.ClientSecret != "" {
		out["client_secret"] = map[string]any{
			"value":      created.ClientSecret,
			"expires_at": created.ClientSecretExpiresAtSec,
		}
	}
	writeJSON(w, reqID, http.StatusOK, out)
}

// Upgrade handles GET /v1/realtime (governed WSS). Query parameters:
// session_id (required), connect_token (handshake) or
// resume_ticket (post-drain resume), model (pricing selection).
func (h *Handler) Upgrade(w http.ResponseWriter, r *http.Request) {
	reqID := requestID(r)
	scope, done, ok := h.Auth.Authenticate(w, r, "/v1/realtime")
	if !ok {
		return
	}
	defer done()
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		h.fail(w, reqID, ErrInvalidInput)
		return
	}
	q := r.URL.Query()
	sessionID := strings.TrimSpace(q.Get("session_id"))
	if sessionID == "" {
		h.fail(w, reqID, ErrInvalidInput)
		return
	}
	ctx := r.Context()
	// Fail-closed pre-checks run BEFORE the single-use token/resume
	// ticket is consumed (CRITICAL, PR #95 review): redeeming first
	// would burn the client's only credential on a 503/422 the
	// production wiring (unwired dialer, DEV-0082-A) returns for
	// every upgrade, stranding the escrow with no recovery path.
	loaded, err := h.Svc.Get(ctx, scope, sessionID)
	if err != nil {
		h.fail(w, reqID, err)
		return
	}
	if loaded.Mode != ModeGoverned {
		h.fail(w, reqID, ErrInvalidTransition)
		return
	}
	policy, perr := h.Svc.Policy.Policy(ctx, scope, loaded.ConnectionID, q.Get("model"))
	if perr != nil {
		// A security gate that cannot load its policy fails closed.
		h.fail(w, reqID, ErrUpstreamUnwired)
		return
	}
	if policy.RequireRawAudioDLP && !h.STTGateAvailable {
		h.fail(w, reqID, ErrRawAudioDLPUnsupported)
		return
	}
	if policy.RequireInlineFrameDLP && h.Scanner == nil {
		// Admission assertion (SA PR #95): a scanner-mandated route
		// without a wired scanner must never forward unscanned text.
		h.fail(w, reqID, ErrUpstreamUnwired)
		return
	}
	if h.Dialer == nil {
		h.fail(w, reqID, ErrUpstreamUnwired)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		h.fail(w, reqID, ErrUpstreamUnwired)
		return
	}
	// Dial the upstream leg BEFORE consuming the single-use token
	// (SA PR #95 binding item 1): if the leg cannot be served, the
	// token stays redeemable; if redemption then fails, the dialed
	// leg is closed and nothing was forwarded.
	upstream, err := h.Dialer.DialUpstream(ctx, scope, loaded)
	if err != nil {
		h.fail(w, reqID, err)
		return
	}
	var sess *SessionRecord
	if ticket := strings.TrimSpace(q.Get("resume_ticket")); ticket != "" {
		sess, err = h.Svc.Resume(ctx, scope, sessionID, ticket)
	} else {
		token := strings.TrimSpace(q.Get("connect_token"))
		if token == "" {
			_ = upstream.Close()
			h.fail(w, reqID, ErrInvalidInput)
			return
		}
		sess, err = h.Svc.Redeem(ctx, scope, sessionID, token)
	}
	if err != nil {
		_ = upstream.Close()
		h.fail(w, reqID, err)
		return
	}
	rawConn, brw, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	defer func() { _ = brw.Flush() }()
	// net/http already parsed the upgrade request headers; answer
	// 101 from the parsed Sec-WebSocket-Key (never re-read headers
	// from the hijacked conn).
	if err := WriteHandshake101(rawConn, r.Header.Get("Sec-WebSocket-Key")); err != nil {
		_ = rawConn.Close()
		_ = upstream.Close()
		return
	}
	br := brw.Reader
	if br == nil {
		br = bufio.NewReaderSize(rawConn, 4096)
	}
	downstream := NewConnWithReader(rawConn, false, br)
	// Registry sever hook: revocation/budget closes this socket.
	if _, registered := h.Svc.Registry.Get(sess.ID); registered {
		captured := downstream
		h.Svc.Registry.SetSever(sess.ID, func(code int, reason string) {
			_ = captured.WriteClose(code, reason)
		})
	}
	model := strings.TrimSpace(q.Get("model"))
	// Host enforcement of max_session_end_ms (SA binding item 3):
	// the pump context expires at the session horizon; expiry
	// terminates via TerminatePolicy below with incurred settlement.
	// Remaining time derives from the service clock so fake-clock
	// deployments stay consistent.
	remainingMs := sess.MaxSessionEndMs - h.Svc.now()
	if remainingMs < 0 {
		remainingMs = 0
	}
	pumpCtx, cancelPump := context.WithTimeout(ctx, time.Duration(remainingMs)*time.Millisecond)
	defer cancelPump()
	stats, _ := Pump(pumpCtx, ProxyConfig{
		Downstream: downstream, Upstream: upstream,
		Scanner: h.Scanner, Estimator: h.Estimator,
		LockedModel: h.LockedModel, LockedInstructions: h.LockedInstructions, LockedTools: h.LockedTools,
		OnAudio: func(inMs, outMs int64) {
			_ = h.Svc.AddAudioMillis(ctx, scope, sess.ID, inMs, outMs)
			h.maybeExtend(ctx, scope, sess, model)
		},
	})
	// Terminal settlement: severed by policy codes terminate; normal
	// client close completes. Usage is "known" only when metering
	// produced millis or no binary audio flowed at all.
	known := stats.AudioInputMillis+stats.AudioOutputMillis > 0 ||
		(stats.BinaryFramesIn == 0 && stats.BinaryFramesOut == 0)
	if known && !h.modelMatchesConnection(ctx, scope, sess, model) {
		// SA binding item 4 mitigation: never price settlement from
		// a client-named model resolving elsewhere than the
		// session's pinned connection — book conservative
		// UNRECONCILED full-escrow exposure instead.
		known = false
	}
	in := SettlementInput{
		UsageKnown: known,
		Model:      model,
	}
	// Terminal settlement must not inherit pump/request cancellation:
	// closing the hijacked conn cancels the request context, which
	// would abort the settlement tx and strand the session ACTIVE.
	settleCtx := context.WithoutCancel(ctx)
	if errors.Is(pumpCtx.Err(), context.DeadlineExceeded) {
		if _, serr := h.Svc.TerminatePolicy(settleCtx, scope, sess.ID, in); serr != nil {
			slog.Error("realtime: max-duration termination settlement failed", "session_id", sess.ID, "error", serr)
		}
	} else if stats.CloseCode == CloseSessionRevoked || stats.CloseCode == CloseBudgetExhausted {
		if _, serr := h.Svc.TerminatePolicy(settleCtx, scope, sess.ID, in); serr != nil {
			slog.Error("realtime: terminal policy settlement failed", "session_id", sess.ID, "error", serr)
		}
	} else if _, serr := h.Svc.Close(settleCtx, scope, sess.ID, in); serr != nil {
		slog.Error("realtime: terminal settlement failed", "session_id", sess.ID, "error", serr)
	}
}

// maybeExtend renews the rolling tranche when due; budget exhaustion
// severs the socket with close 4429 (AC-127-02).
func (h *Handler) maybeExtend(ctx context.Context, scope Scope, sess *SessionRecord, model string) {
	// Tranche size is resolved lazily by the pricer on each due check;
	// MaybeExtendTranche itself is cheap when not due (registry clock).
	if model == "" {
		return
	}
	connID, initial, tranche, err := h.Svc.Pricer.EstimateSession(ctx, scope, model, ModeGoverned, 0)
	if err != nil || tranche.IsZero() || connID != sess.ConnectionID {
		// Never extend from another connection's pricing (SA item 4).
		return
	}
	_ = initial
	if _, err := h.Svc.MaybeExtendTranche(ctx, scope, sess.ID, tranche); err != nil {
		if errors.Is(err, ErrEscrowBudgetExceeded) {
			h.Svc.Registry.SeverSession(sess.ID, CloseBudgetExhausted, "budget_exhausted")
		}
	}
}

// modelMatchesConnection reports whether the client-supplied model
// resolves (via the pricer) to the session's pinned connection. An
// empty model cannot be verified and returns false, which settles
// conservatively UNRECONCILED rather than trusting pricing inputs.
func (h *Handler) modelMatchesConnection(ctx context.Context, scope Scope, sess *SessionRecord, model string) bool {
	if strings.TrimSpace(model) == "" {
		return false
	}
	connID, _, _, err := h.Svc.Pricer.EstimateSession(ctx, scope, model, sess.Mode, 0)
	return err == nil && connID == sess.ConnectionID
}
