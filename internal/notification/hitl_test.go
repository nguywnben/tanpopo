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
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	hitlOrgID     = "org_hitl0001"
	hitlApprover  = "prc_reviewer01"
	hitlProposer  = "prc_proposer01"
	hitlHash      = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	hitlSlackSign = "slack-signing-secret-for-tests"
)

var hitlNow = time.Unix(1_700_000_000, 0).UTC()

type fakeHITLPort struct {
	binding   HITLBinding
	lookupErr error
	decideErr error
	decided   *HITLDecision
}

func (f *fakeHITLPort) LookupBinding(ctx context.Context, orgID, approvalID string) (HITLBinding, error) {
	if f.lookupErr != nil {
		return HITLBinding{}, f.lookupErr
	}
	return f.binding, nil
}

func (f *fakeHITLPort) DecideBinding(ctx context.Context, in HITLDecision) error {
	copied := in
	f.decided = &copied
	return f.decideErr
}

type fakeLinkResolver struct {
	principal string
	err       error
}

func (f fakeLinkResolver) ResolveChatPrincipal(ctx context.Context, orgID string, provider ChatOpsProvider, externalID string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.principal, nil
}

func slackSign(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	return "v0=" + hex.EncodeToString(mac.Sum(nil))
}

func slackCallbackBody(action, approvalID, bindingHash string) []byte {
	value, _ := json.Marshal(map[string]string{
		"approval_request_id": approvalID,
		"virtual_key_id":      "vk_hitl0001",
		"binding_hash":        bindingHash,
		"action":              action,
	})
	payload := map[string]any{
		"type":         "block_actions",
		"user":         map[string]any{"id": "U-REVIEWER"},
		"response_url": "https://hooks.example.test/response",
		"actions": []map[string]any{
			{"action_id": "tp_hitl_approve", "value": string(value)},
		},
	}
	raw, _ := json.Marshal(payload)
	form := url.Values{"payload": {string(raw)}}
	return []byte(form.Encode())
}

func hitlDeps(port *fakeHITLPort, link string) CallbackDeps {
	return CallbackDeps{
		Now: func() time.Time { return hitlNow },
		SlackSecretFunc: func(ctx context.Context) ([]byte, func(), error) {
			return []byte(hitlSlackSign), func() {}, nil
		},
		LinkResolver: fakeLinkResolver{principal: link},
		Port:         port,
		OrgResolver: func(ctx context.Context, slug string) (string, error) {
			if slug == "acme" {
				return hitlOrgID, nil
			}
			return "", errors.New("unknown slug")
		},
	}
}

func pendingBinding() HITLBinding {
	return HITLBinding{
		ProposerPrincipalID: hitlProposer,
		ParamsHash:          hitlHash,
		Version:             3,
		ExpiresAtMs:         hitlNow.Add(10 * time.Minute).UnixMilli(),
		State:               "PENDING",
	}
}

func TestHITLSlackApproveHappyPath(t *testing.T) {
	port := &fakeHITLPort{binding: pendingBinding()}
	body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
	ts := strconv.FormatInt(hitlNow.Unix(), 10)
	out, err := ProcessCallback(context.Background(), hitlDeps(port, hitlApprover), CallbackRequest{
		Provider:  ChatOpsSlack,
		OrgSlug:   "acme",
		Signature: slackSign(hitlSlackSign, ts, body),
		Timestamp: ts,
		Body:      body,
	})
	if err != nil {
		t.Fatalf("process: %v", err)
	}
	if out.Decision != "APPROVE" || out.ActorPrincipalID != hitlApprover || out.OrgID != hitlOrgID {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if port.decided == nil || port.decided.ActorPrincipalID != hitlApprover || port.decided.ExpectedHash != hitlHash {
		t.Fatalf("decide not called correctly: %+v", port.decided)
	}
	if len(out.CardUpdate) == 0 || !strings.Contains(string(out.CardUpdate), "Approved") {
		t.Fatalf("slack in-place update missing: %s", out.CardUpdate)
	}
	if out.ResponseURL == "" {
		t.Fatalf("response_url must be captured for card update")
	}
}

func TestHITLDenials(t *testing.T) {
	ts := strconv.FormatInt(hitlNow.Unix(), 10)
	staleTS := strconv.FormatInt(hitlNow.Add(-10*time.Minute).Unix(), 10)
	tests := []struct {
		name  string
		setup func(port *fakeHITLPort) CallbackDeps
		req   func() CallbackRequest
		want  error
		code  int
	}{
		{
			name:  "self approval",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, hitlProposer) },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: slackSign(hitlSlackSign, ts, body), Timestamp: ts, Body: body}
			},
			want: ErrHITLSelfApproval, code: 403,
		},
		{
			name:  "unlinked guest",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, "") },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: slackSign(hitlSlackSign, ts, body), Timestamp: ts, Body: body}
			},
			want: ErrCallbackUnlinked, code: 403,
		},
		{
			name:  "stale timestamp",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, hitlApprover) },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: slackSign(hitlSlackSign, staleTS, body), Timestamp: staleTS, Body: body}
			},
			want: ErrCallbackStaleTimestamp, code: 403,
		},
		{
			name:  "bad signature",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, hitlApprover) },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: "v0=" + strings.Repeat("0", 64), Timestamp: ts, Body: body}
			},
			want: ErrCallbackBadSignature, code: 403,
		},
		{
			name:  "hash mismatch",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, hitlApprover) },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", strings.Repeat("b", 64))
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: slackSign(hitlSlackSign, ts, body), Timestamp: ts, Body: body}
			},
			want: ErrHITLBindingMismatch, code: 403,
		},
		{
			name:  "omitted binding hash",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, hitlApprover) },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", "")
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: slackSign(hitlSlackSign, ts, body), Timestamp: ts, Body: body}
			},
			want: ErrHITLBindingMismatch, code: 403,
		},
		{
			name: "expired pending",
			setup: func(p *fakeHITLPort) CallbackDeps {
				p.binding.ExpiresAtMs = hitlNow.Add(-time.Minute).UnixMilli()
				return hitlDeps(p, hitlApprover)
			},
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "acme", Signature: slackSign(hitlSlackSign, ts, body), Timestamp: ts, Body: body}
			},
			want: ErrHITLStale, code: 409,
		},
		{
			name:  "unknown org",
			setup: func(p *fakeHITLPort) CallbackDeps { return hitlDeps(p, hitlApprover) },
			req: func() CallbackRequest {
				body := slackCallbackBody("APPROVE", "apr_hitl0001", hitlHash)
				return CallbackRequest{Provider: ChatOpsSlack, OrgSlug: "nope", Signature: slackSign(hitlSlackSign, ts, body), Timestamp: ts, Body: body}
			},
			want: ErrCallbackOrgNotFound, code: 404,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			port := &fakeHITLPort{binding: pendingBinding()}
			deps := tc.setup(port)
			_, err := ProcessCallback(context.Background(), deps, tc.req())
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v got %v", tc.want, err)
			}
			if got := CallbackHTTPStatus(err); got != tc.code {
				t.Fatalf("status want %d got %d", tc.code, got)
			}
			if port.decided != nil {
				t.Fatalf("denied callback must not decide: %+v", port.decided)
			}
		})
	}
}

func TestHITLDiscordEd25519(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	body, _ := json.Marshal(map[string]any{
		"type":   3,
		"data":   map[string]any{"custom_id": "tp_hitl:approve:apr_hitl0001:" + hitlHash[:32]},
		"member": map[string]any{"user": map[string]any{"id": "D-REVIEWER"}},
	})
	ts := strconv.FormatInt(hitlNow.Unix(), 10)
	sig := hex.EncodeToString(ed25519.Sign(priv, []byte(ts+string(body))))
	port := &fakeHITLPort{binding: pendingBinding()}
	deps := hitlDeps(port, hitlApprover)
	deps.DiscordKeyFunc = func(ctx context.Context) (ed25519.PublicKey, error) { return pub, nil }
	out, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsDiscord, OrgSlug: "acme", Signature: sig, Timestamp: ts, Body: body,
	})
	if err != nil {
		t.Fatalf("process: %v", err)
	}
	if out.Decision != "APPROVE" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	// Tampered body must fail signature verification.
	tampered := append([]byte(nil), body...)
	tampered[len(tampered)-2] ^= 0x01
	if _, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsDiscord, OrgSlug: "acme", Signature: sig, Timestamp: ts, Body: tampered,
	}); !errors.Is(err, ErrCallbackBadSignature) {
		t.Fatalf("tampered body want bad signature, got %v", err)
	}
}

func TestHITLTeamsVerifierAndOversize(t *testing.T) {
	body := []byte(fmt.Sprintf(`{"data":{"approval_request_id":"apr_hitl0001","virtual_key_id":"vk_hitl0001","binding_hash":%q,"action":"DENY"},"from":{"id":"T-REVIEWER"}}`, hitlHash))
	ts := strconv.FormatInt(hitlNow.Unix(), 10)
	port := &fakeHITLPort{binding: pendingBinding()}
	deps := hitlDeps(port, hitlApprover)
	if _, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsTeams, OrgSlug: "acme", Timestamp: ts, Body: body,
	}); !errors.Is(err, ErrCallbackNotConfigured) {
		t.Fatalf("unwired teams verifier must fail closed, got %v", err)
	}
	deps.TeamsVerifier = fakeTeamsVerifier{}
	out, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsTeams, OrgSlug: "acme", Timestamp: ts, Body: body, Authorization: "Bearer test-token",
	})
	if err != nil {
		t.Fatalf("teams process: %v", err)
	}
	if out.Decision != "DENY" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	big := make([]byte, CallbackMaxBodyBytes+1)
	if _, err := ProcessCallback(context.Background(), deps, CallbackRequest{
		Provider: ChatOpsTeams, OrgSlug: "acme", Timestamp: ts, Body: big,
	}); !errors.Is(err, ErrCallbackTooLarge) {
		t.Fatalf("oversize want too large, got %v", err)
	}
}

type fakeTeamsVerifier struct{}

func (fakeTeamsVerifier) VerifyTeamsToken(ctx context.Context, authorization string, body []byte) error {
	if authorization == "" {
		return errors.New("missing token")
	}
	return nil
}
