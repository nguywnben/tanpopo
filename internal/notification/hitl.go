// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CallbackMaxBodyBytes is the frozen interactive-callback cap
// (DOM-19 §4.2.3: body <= 64 KiB).
const CallbackMaxBodyBytes = 64 << 10

// CallbackClockSkewSeconds is the frozen replay window: vendor
// timestamps further than 300s from server time are rejected.
const CallbackClockSkewSeconds int64 = 300

var (
	// ErrCallbackTooLarge rejects bodies over the frozen cap.
	ErrCallbackTooLarge = errors.New("notification: callback body too large")
	// ErrCallbackInvalid marks malformed callback payloads.
	ErrCallbackInvalid = errors.New("notification: invalid callback payload")
	// ErrCallbackBadSignature rejects failed vendor verification.
	ErrCallbackBadSignature = errors.New("notification: callback signature verification failed")
	// ErrCallbackStaleTimestamp rejects timestamps outside the
	// 300s replay window.
	ErrCallbackStaleTimestamp = errors.New("notification: callback timestamp outside replay window")
	// ErrCallbackUnlinked rejects chat identities with no verified
	// Tanpopo principal link (guests never approve).
	ErrCallbackUnlinked = errors.New("notification: chat identity not linked to a tanpopo principal")
	// ErrCallbackOrgNotFound hides unknown tenant slugs behind a
	// uniform not-found (no tenant enumeration on public routes).
	ErrCallbackOrgNotFound = errors.New("notification: callback organization not found")
	// ErrCallbackNotConfigured fails closed when a provider
	// verifier is unwired.
	ErrCallbackNotConfigured = errors.New("notification: callback verifier not configured")
	// ErrHITLNotFound marks a missing approval in org scope.
	ErrHITLNotFound = errors.New("notification: approval not found")
	// ErrHITLBindingMismatch rejects stale/tampered binding digests.
	ErrHITLBindingMismatch = errors.New("notification: approval binding hash mismatch")
	// ErrHITLSelfApproval enforces proposer != approver.
	ErrHITLSelfApproval = errors.New("notification: requester cannot decide their own approval")
	// ErrHITLStale covers decided/expired/cancelled approvals.
	ErrHITLStale = errors.New("notification: approval is no longer pending")
	// ErrHITLForbidden rejects linked principals without an
	// approval-decider role binding in the approval's scope.
	ErrHITLForbidden = errors.New("notification: principal lacks approval-decider role in scope")
)

// CallbackHTTPStatus maps callback/HITL errors to HTTP statuses for
// the admin handler (AC-115-02: 403 for authority/binding denials,
// 409 for stale/consumed holds).
func CallbackHTTPStatus(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, ErrCallbackTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrCallbackNotConfigured):
		return http.StatusServiceUnavailable
	case errors.Is(err, ErrCallbackOrgNotFound), errors.Is(err, ErrHITLNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrHITLStale):
		return http.StatusConflict
	case errors.Is(err, ErrCallbackInvalid):
		return http.StatusBadRequest
	case errors.Is(err, ErrCallbackBadSignature),
		errors.Is(err, ErrCallbackStaleTimestamp),
		errors.Is(err, ErrCallbackUnlinked),
		errors.Is(err, ErrHITLBindingMismatch),
		errors.Is(err, ErrHITLForbidden),
		errors.Is(err, ErrHITLSelfApproval):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

// CallbackRequest is the transport-neutral HITL callback input. The
// admin handler maps vendor headers onto Signature/Timestamp/
// Authorization per the target contract.
type CallbackRequest struct {
	Provider      ChatOpsProvider
	OrgSlug       string
	Signature     string
	Timestamp     string
	Authorization string
	Body          []byte
}

// CallbackAction is the parsed interactive decision.
type CallbackAction struct {
	ApprovalRequestID string
	VirtualKeyID      string
	BindingHash       string
	Decision          string // APPROVE | DENY
	ExternalActorID   string
	ResponseURL       string
}

// HITLBinding is the stored approval state the callback decides
// against. ParamsHash is the authoritative 5-tuple digest
// (org, virtual key, server, tool, canonical arguments).
type HITLBinding struct {
	ProposerPrincipalID string
	ParamsHash          string
	Version             int64
	ExpiresAtMs         int64
	State               string
	ProjectID           string
}

// HITLDecision is the narrow decide port the admin adapter maps to
// the approval store's transactional decision.
type HITLDecision struct {
	OrgID            string
	ApprovalID       string
	ExpectedHash     string
	Version          int64
	ActorPrincipalID string
	Decision         string
	Reason           string
}

// HITLPort is the approval persistence port for callbacks.
type HITLPort interface {
	LookupBinding(ctx context.Context, orgID, approvalID string) (HITLBinding, error)
	DecideBinding(ctx context.Context, in HITLDecision) error
}

// PrincipalLinkResolver maps a verified chat identity to a Tanpopo
// principal. Empty principal with nil error means unlinked.
type PrincipalLinkResolver interface {
	ResolveChatPrincipal(ctx context.Context, orgID string, provider ChatOpsProvider, externalID string) (string, error)
}

// TeamsTokenVerifier verifies MS Teams JWS tokens. Implementations
// validate issuer/audience/signature/expiry; nil fails closed.
type TeamsTokenVerifier interface {
	VerifyTeamsToken(ctx context.Context, authorization string, body []byte) error
}

// CallbackDeps wires ProcessCallback collaborators. Nil members fail
// closed per provider.
type CallbackDeps struct {
	Now             func() time.Time
	SlackSecretFunc func(ctx context.Context) ([]byte, func(), error)
	DiscordKeyFunc  func(ctx context.Context) (ed25519.PublicKey, error)
	TeamsVerifier   TeamsTokenVerifier
	LinkResolver    PrincipalLinkResolver
	Port            HITLPort
	OrgResolver     func(ctx context.Context, orgSlug string) (string, error)
}

// CallbackOutcome is the processed decision plus, for Slack, the
// in-place card-update payload to POST to ResponseURL.
type CallbackOutcome struct {
	OrgID             string
	ApprovalRequestID string
	Decision          string
	ActorPrincipalID  string
	ResponseURL       string
	CardUpdate        []byte
}

func (d CallbackDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func checkTimestampWindow(header string, now time.Time) error {
	ts, err := strconv.ParseInt(strings.TrimSpace(header), 10, 64)
	if err != nil {
		return fmt.Errorf("%w: timestamp header must be unix seconds", ErrCallbackStaleTimestamp)
	}
	diff := now.Unix() - ts
	if diff < 0 {
		diff = -diff
	}
	if diff > CallbackClockSkewSeconds {
		return ErrCallbackStaleTimestamp
	}
	return nil
}

// VerifySlackSignature verifies Slack's v0 HMAC-SHA256 scheme over
// "v0:<timestamp>:<body>" with constant-time comparison.
func VerifySlackSignature(secret []byte, timestampHeader, signatureHeader string, body []byte, now time.Time) error {
	if len(secret) == 0 {
		return ErrCallbackNotConfigured
	}
	if err := checkTimestampWindow(timestampHeader, now); err != nil {
		return err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("v0:" + strings.TrimSpace(timestampHeader) + ":"))
	mac.Write(body)
	expected := "v0=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(strings.TrimSpace(signatureHeader))) {
		return ErrCallbackBadSignature
	}
	return nil
}

// VerifyDiscordSignature verifies Discord's Ed25519 scheme over
// "<timestamp><raw body>".
func VerifyDiscordSignature(pub ed25519.PublicKey, signatureHex, timestampHeader string, body []byte, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrCallbackNotConfigured
	}
	if err := checkTimestampWindow(timestampHeader, now); err != nil {
		return err
	}
	sig, err := hex.DecodeString(strings.TrimSpace(signatureHex))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrCallbackBadSignature
	}
	msg := append([]byte(strings.TrimSpace(timestampHeader)), body...)
	if !ed25519.Verify(pub, msg, sig) {
		return ErrCallbackBadSignature
	}
	return nil
}

// ParseCallbackAction decodes one provider's interactive payload.
func ParseCallbackAction(provider ChatOpsProvider, body []byte) (CallbackAction, error) {
	switch provider {
	case ChatOpsSlack:
		return parseSlackAction(body)
	case ChatOpsTeams:
		return parseTeamsAction(body)
	case ChatOpsDiscord:
		return parseDiscordAction(body)
	}
	return CallbackAction{}, fmt.Errorf("%w: provider %q has no interactive callbacks", ErrCallbackInvalid, provider)
}

func normalizeDecision(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "APPROVE", "APPROVED", "approve":
		return "APPROVE", nil
	case "DENY", "DENIED", "REJECT", "deny":
		return "DENY", nil
	}
	return "", fmt.Errorf("%w: unknown callback action %q", ErrCallbackInvalid, raw)
}

func parseSlackAction(body []byte) (CallbackAction, error) {
	rawJSON := body
	if form, err := url.ParseQuery(string(body)); err == nil && form.Get("payload") != "" {
		rawJSON = []byte(form.Get("payload"))
	}
	var payload struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		ResponseURL string `json:"response_url"`
		Actions     []struct {
			Value string `json:"value"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return CallbackAction{}, fmt.Errorf("%w: slack payload: %v", ErrCallbackInvalid, err)
	}
	if len(payload.Actions) == 0 || payload.Actions[0].Value == "" {
		return CallbackAction{}, fmt.Errorf("%w: slack action value missing", ErrCallbackInvalid)
	}
	var value callbackValue
	if err := json.Unmarshal([]byte(payload.Actions[0].Value), &value); err != nil {
		return CallbackAction{}, fmt.Errorf("%w: slack action value: %v", ErrCallbackInvalid, err)
	}
	decision, err := normalizeDecision(value.Action)
	if err != nil {
		return CallbackAction{}, err
	}
	if strings.TrimSpace(value.ApprovalRequestID) == "" {
		return CallbackAction{}, fmt.Errorf("%w: approval_request_id required", ErrCallbackInvalid)
	}
	return CallbackAction{
		ApprovalRequestID: value.ApprovalRequestID,
		VirtualKeyID:      value.VirtualKeyID,
		BindingHash:       value.BindingHash,
		Decision:          decision,
		ExternalActorID:   payload.User.ID,
		ResponseURL:       payload.ResponseURL,
	}, nil
}

func parseTeamsAction(body []byte) (CallbackAction, error) {
	var payload struct {
		Data map[string]any `json:"data"`
		From struct {
			ID string `json:"id"`
		} `json:"from"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return CallbackAction{}, fmt.Errorf("%w: teams payload: %v", ErrCallbackInvalid, err)
	}
	get := func(k string) string {
		if v, ok := payload.Data[k].(string); ok {
			return v
		}
		return ""
	}
	decision, err := normalizeDecision(get("action"))
	if err != nil {
		return CallbackAction{}, err
	}
	if strings.TrimSpace(get("approval_request_id")) == "" {
		return CallbackAction{}, fmt.Errorf("%w: approval_request_id required", ErrCallbackInvalid)
	}
	return CallbackAction{
		ApprovalRequestID: get("approval_request_id"),
		VirtualKeyID:      get("virtual_key_id"),
		BindingHash:       get("binding_hash"),
		Decision:          decision,
		ExternalActorID:   payload.From.ID,
	}, nil
}

func parseDiscordAction(body []byte) (CallbackAction, error) {
	var payload struct {
		Data struct {
			CustomID string `json:"custom_id"`
		} `json:"data"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Member struct {
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"member"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return CallbackAction{}, fmt.Errorf("%w: discord payload: %v", ErrCallbackInvalid, err)
	}
	// custom_id shape: tp_hitl:<approve|deny>:<approval_request_id>[:<hash32>]
	parts := strings.SplitN(payload.Data.CustomID, ":", 4)
	if len(parts) < 3 || parts[0] != "tp_hitl" {
		return CallbackAction{}, fmt.Errorf("%w: discord custom_id malformed", ErrCallbackInvalid)
	}
	decision, err := normalizeDecision(parts[1])
	if err != nil {
		return CallbackAction{}, err
	}
	actor := payload.Member.User.ID
	if actor == "" {
		actor = payload.User.ID
	}
	if strings.TrimSpace(parts[2]) == "" || actor == "" {
		return CallbackAction{}, fmt.Errorf("%w: discord approval id and actor required", ErrCallbackInvalid)
	}
	action := CallbackAction{
		ApprovalRequestID: parts[2],
		Decision:          decision,
		ExternalActorID:   actor,
	}
	if len(parts) == 4 {
		action.BindingHash = parts[3]
	}
	return action, nil
}

// ProcessCallback runs the four mandatory FEAT-115 checks in order:
// (a) vendor signature + 300s replay window, (org resolution),
// (b) OIDC-linked principal, (c) proposer != approver, (d) exact
// binding digest, then commits via the HITLPort. Denials never
// reach DecideBinding; the handler audit-logs them (AC-115-02).
func ProcessCallback(ctx context.Context, deps CallbackDeps, req CallbackRequest) (CallbackOutcome, error) {
	var out CallbackOutcome
	if !req.Provider.ValidHITL() {
		return out, fmt.Errorf("%w: provider %q cannot carry HITL callbacks", ErrCallbackInvalid, req.Provider)
	}
	if len(req.Body) > CallbackMaxBodyBytes {
		return out, ErrCallbackTooLarge
	}
	if deps.Port == nil || deps.LinkResolver == nil || deps.OrgResolver == nil {
		return out, ErrCallbackNotConfigured
	}
	now := deps.now()
	switch req.Provider {
	case ChatOpsSlack:
		if deps.SlackSecretFunc == nil {
			return out, ErrCallbackNotConfigured
		}
		secret, zero, err := deps.SlackSecretFunc(ctx)
		if err != nil || len(secret) == 0 {
			if zero != nil {
				zero()
			}
			return out, ErrCallbackNotConfigured
		}
		err = VerifySlackSignature(secret, req.Timestamp, req.Signature, req.Body, now)
		if zero != nil {
			zero()
		}
		if err != nil {
			return out, err
		}
	case ChatOpsDiscord:
		if deps.DiscordKeyFunc == nil {
			return out, ErrCallbackNotConfigured
		}
		pub, err := deps.DiscordKeyFunc(ctx)
		if err != nil {
			return out, ErrCallbackNotConfigured
		}
		if err := VerifyDiscordSignature(pub, req.Signature, req.Timestamp, req.Body, now); err != nil {
			return out, err
		}
	case ChatOpsTeams:
		if deps.TeamsVerifier == nil {
			return out, ErrCallbackNotConfigured
		}
		// Teams/Bot Framework callbacks authenticate with a bearer
		// JWT whose exp the verifier enforces (PAND-179 D-C); they
		// do not carry a webhook timestamp header. Enforce the
		// 300s window only when a timestamp was actually sent.
		if strings.TrimSpace(req.Timestamp) != "" {
			if err := checkTimestampWindow(req.Timestamp, now); err != nil {
				return out, err
			}
		}
		if err := deps.TeamsVerifier.VerifyTeamsToken(ctx, req.Authorization, req.Body); err != nil {
			return out, ErrCallbackBadSignature
		}
	}
	orgID, err := deps.OrgResolver(ctx, req.OrgSlug)
	if err != nil || strings.TrimSpace(orgID) == "" {
		return out, ErrCallbackOrgNotFound
	}
	action, err := ParseCallbackAction(req.Provider, req.Body)
	if err != nil {
		return out, err
	}
	principalID, err := deps.LinkResolver.ResolveChatPrincipal(ctx, orgID, req.Provider, action.ExternalActorID)
	if err != nil {
		return out, fmt.Errorf("notification: resolve chat principal: %w", err)
	}
	if strings.TrimSpace(principalID) == "" {
		return out, ErrCallbackUnlinked
	}
	binding, err := deps.Port.LookupBinding(ctx, orgID, action.ApprovalRequestID)
	if err != nil {
		return out, err
	}
	if binding.State != "PENDING" || binding.ExpiresAtMs <= now.UnixMilli() {
		return out, ErrHITLStale
	}
	if binding.ProposerPrincipalID != "" && binding.ProposerPrincipalID == principalID {
		return out, ErrHITLSelfApproval
	}
	// Binding digest is mandatory (SA/CR remediation): Slack/Teams
	// must carry the full 64-hex digest; Discord carries the
	// truncated 32-hex prefix bound in custom_id. Empty or short
	// digests fail closed as mismatch — never skipped.
	storedHash := strings.ToLower(binding.ParamsHash)
	carried := strings.ToLower(action.BindingHash)
	switch {
	case len(carried) == 64:
		if !hmac.Equal([]byte(carried), []byte(storedHash)) {
			return out, ErrHITLBindingMismatch
		}
	case req.Provider == ChatOpsDiscord && len(carried) == 32 && len(storedHash) >= 32:
		if !hmac.Equal([]byte(carried), []byte(storedHash[:32])) {
			return out, ErrHITLBindingMismatch
		}
	default:
		return out, ErrHITLBindingMismatch
	}
	decision := "APPROVE"
	if action.Decision == "DENY" {
		decision = "DENY"
	}
	if err := deps.Port.DecideBinding(ctx, HITLDecision{
		OrgID:            orgID,
		ApprovalID:       action.ApprovalRequestID,
		ExpectedHash:     binding.ParamsHash,
		Version:          binding.Version,
		ActorPrincipalID: principalID,
		Decision:         decision,
		Reason:           "chatops:" + string(req.Provider),
	}); err != nil {
		return out, err
	}
	out = CallbackOutcome{
		OrgID:             orgID,
		ApprovalRequestID: action.ApprovalRequestID,
		Decision:          decision,
		ActorPrincipalID:  principalID,
		ResponseURL:       action.ResponseURL,
	}
	if req.Provider == ChatOpsSlack {
		card, err := SlackBlockKitDecidedMessage(ChatOpsEvent{
			OrgID:    orgID,
			Severity: SeverityInfo,
			Title:    "Approval " + strings.ToLower(decision),
		}, decision, principalID)
		if err == nil {
			out.CardUpdate = card
		}
	}
	return out, nil
}
