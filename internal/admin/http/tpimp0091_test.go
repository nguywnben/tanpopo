// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/ingress/mcp/approval"
)

// TP-IMP-0091 sibling tests (PAND-129 ruling
// 01a2c432-365b-77b7-8a3c-f2ea7bffddba item 2): ChatOps HITL
// callback happy path + negatives (proposer-as-approver, unlinked
// guest, stale digest, unwired verifier) and self-service ide-keys
// policy/ceiling matrix (disabled, over-budget, TTL >30d, model).

func tp0091SlackSign(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	return "v0=" + hex.EncodeToString(mac.Sum(nil))
}

func tp0091SlackBody(action, approvalID, bindingHash, slackUser string) []byte {
	value, _ := json.Marshal(map[string]string{
		"approval_request_id": approvalID,
		"binding_hash":        bindingHash,
		"action":              action,
	})
	payload := map[string]any{
		"type":         "block_actions",
		"user":         map[string]any{"id": slackUser},
		"response_url": "https://hooks.slack.com/actions/T00000000/0000000000000/abcdefghijklmnopqrstuvwx",
		"actions":      []map[string]any{{"action_id": "tp_hitl_approve", "value": string(value)}},
	}
	raw, _ := json.Marshal(payload)
	return []byte(url.Values{"payload": {string(raw)}}.Encode())
}

func TestTPIMP0091ChatOpsCallback(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, _ := h.bootstrapOwner(t, "ChatOps0091 Org", "chatops-project")
	ctx := t.Context()

	var orgSlug string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT slug FROM organizations WHERE id=?`, boot.OrgID).Scan(&orgSlug); err != nil {
		t.Fatal(err)
	}
	// Linked SECURITY_REVIEWER principal (scim_external_id carries
	// the Slack user id per the D-C resolver contract).
	reviewer, err := h.authSvc.CreatePrincipal(ctx, auth.CreatePrincipalParams{
		OrgID: &boot.OrgID, Kind: auth.PrincipalKindHumanLocal,
		EmailOrSub: "reviewer@example.test", Password: "StrongReviewerPass#2026!",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx,
		`UPDATE principals SET scim_external_id='slack:U-REVIEWER' WHERE id=?`, reviewer.ID); err != nil {
		t.Fatal(err)
	}
	nowMs := h.fk.Now().UnixMilli()
	if _, err := h.st.RawDB().ExecContext(ctx,
		`INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		 VALUES ('rb_chatops_rev', ?, ?, 'TENANT', ?, 'PROJECT', ?, 'SECURITY_REVIEWER', 1, ?)`,
		boot.OrgID, boot.OrgID, reviewer.ID, boot.ProjectID, nowMs); err != nil {
		t.Fatal(err)
	}
	key, err := h.vkeys.Create(ctx, mustVKeyCreateParams(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, "hitl-key"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := approval.NewStore(approval.Config{DB: h.st.RawDB(), Audit: h.auditLog, Now: h.fk.Now})
	if err != nil {
		t.Fatal(err)
	}
	binding := approval.Binding{OrgID: boot.OrgID, VirtualKeyID: key.Summary.ID, ServerSlug: "docs", ToolName: "execute", Arguments: json.RawMessage(`{"sql":"drop"}`)}
	created, err := store.Create(ctx, binding, boot.OwnerPrincipalID, h.fk.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var bindingHash string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT params_jcs_sha256 FROM approval_requests WHERE id=?`, created.ID).Scan(&bindingHash); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TANPOPO_CHATOPS_SLACK_SIGNING_SECRET", "test-slack-signing-secret")
	path := "/admin/v1/callbacks/notifications/" + orgSlug + "/slack"
	doSlack := func(body []byte, ts string, signWith string) *httptest.ResponseRecorder {
		headers := map[string]string{
			"Content-Type":              "application/x-www-form-urlencoded",
			"X-Slack-Signature":         tp0091SlackSign(signWith, ts, body),
			"X-Slack-Request-Timestamp": ts,
		}
		return h.doRaw(t, http.MethodPost, path, body, headers, nil)
	}
	tsNow := strconv.FormatInt(h.fk.Now().Unix(), 10)

	// Happy path: linked independent reviewer approves (AC-115-03).
	body := tp0091SlackBody("APPROVE", created.ID, bindingHash, "U-REVIEWER")
	expectAdminStatus(t, doSlack(body, tsNow, "test-slack-signing-secret"), 200, "")
	var state string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT state FROM approval_requests WHERE id=?`, created.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "APPROVED" {
		t.Fatalf("approval state = %q, want APPROVED", state)
	}
	// Replay of the same callback now conflicts (409, hold decided).
	expectAdminStatus(t, doSlack(body, tsNow, "test-slack-signing-secret"), 409, "approval_already_decided_or_expired")

	// Proposer-as-approver: reviewer proposes, reviewer clicks.
	selfReq, err := store.Create(ctx, binding, reviewer.ID, h.fk.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var selfHash string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT params_jcs_sha256 FROM approval_requests WHERE id=?`, selfReq.ID).Scan(&selfHash); err != nil {
		t.Fatal(err)
	}
	selfBody := tp0091SlackBody("APPROVE", selfReq.ID, selfHash, "U-REVIEWER")
	expectAdminStatus(t, doSlack(selfBody, tsNow, "test-slack-signing-secret"), 403, "chatops_self_approval_forbidden")

	// Unlinked guest identity.
	gustBody := tp0091SlackBody("APPROVE", selfReq.ID, selfHash, "U-GUEST")
	expectAdminStatus(t, doSlack(gustBody, tsNow, "test-slack-signing-secret"), 403, "chatops_identity_unlinked")

	// Stale card digest on a fresh owner-proposed approval.
	digestReq, err := store.Create(ctx, binding, boot.OwnerPrincipalID, h.fk.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	staleBody := tp0091SlackBody("APPROVE", digestReq.ID, strings.Repeat("b", 64), "U-REVIEWER")
	expectAdminStatus(t, doSlack(staleBody, tsNow, "test-slack-signing-secret"), 403, "chatops_binding_mismatch")

	// Bad signature.
	expectAdminStatus(t, doSlack(body, tsNow, "wrong-secret"), 403, "chatops_signature_failed")

	// Unwired verifier (Teams) fails closed 503.
	teamsBody := []byte(fmt.Sprintf(`{"data":{"approval_request_id":%q,"binding_hash":%q,"action":"APPROVE"},"from":{"id":"U-REVIEWER"}}`, digestReq.ID, bindingHash))
	teamsHeaders := map[string]string{
		"Content-Type":        "application/json",
		"X-Webhook-Signature": "unused-but-present-signature",
		"X-Webhook-Timestamp": tsNow,
		"Authorization":       "Bearer unused",
	}
	teamsPath := "/admin/v1/callbacks/notifications/" + orgSlug + "/teams"
	expectAdminStatus(t, h.doRaw(t, http.MethodPost, teamsPath, teamsBody, teamsHeaders, nil), 503, "chatops_not_configured")

	// Denials are audit-logged (AC-115-02).
	var denials int
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE org_id=? AND event_type='chatops.callback_denied'`, boot.OrgID).Scan(&denials); err != nil {
		t.Fatal(err)
	}
	if denials < 3 {
		t.Fatalf("expected >=3 denial audit rows, got %d", denials)
	}
	// Holds remain pending after denials.
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT state FROM approval_requests WHERE id=?`, selfReq.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "PENDING" {
		t.Fatalf("denied approvals must stay pending, got %q", state)
	}
}

func tp0091SetIdePolicy(t *testing.T, h *part2Harness, orgID, retention string) {
	t.Helper()
	if _, err := h.st.RawDB().Exec(`UPDATE organizations SET retention_config_json=? WHERE id=?`, retention, orgID); err != nil {
		t.Fatal(err)
	}
}

func tp0091InsertBudget(t *testing.T, h *part2Harness, orgID, scopeType, scopeID string, micros int64) {
	t.Helper()
	_, err := h.st.RawDB().Exec(`
		INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, 'TOTAL_LIFETIME', 0, 9999999999999, ?, 0, 0)`,
		"bl_"+scopeType+"_"+scopeID, orgID, scopeType, scopeID, micros)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTPIMP0091IdeKeysPolicyMatrix(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "IdeKeys0091 Org", "ide-project")
	ctx := context.Background()
	idePath := "/admin/v1/users/me/ide-keys"
	post := func(body map[string]any) *httptest.ResponseRecorder {
		return h.doAuthedCookie(t, http.MethodPost, idePath, cookie, boot.CSRFToken, "", body)
	}
	base := map[string]any{
		"project_id": boot.ProjectID, "env_id": boot.EnvID, "agent_profile": "claude-code",
	}

	// Disabled by default (no ide_key_policy): fail closed.
	expectAdminStatus(t, post(base), 403, "ide_keys_disabled")

	tp0091SetIdePolicy(t, h, boot.OrgID, `{"ide_key_policy":{"enabled":true,"max_budget_ceiling_micros":1000000,"max_ttl_days":30,"allowed_models":["gpt-5"]}}`)
	// Parent ceilings: PRINCIPAL 500k (binding), PROJECT 2_000_000.
	tp0091InsertBudget(t, h, boot.OrgID, "PRINCIPAL", boot.OwnerPrincipalID, 500_000)
	tp0091InsertBudget(t, h, boot.OrgID, "PROJECT", boot.ProjectID, 2_000_000)

	// Over parent ceiling.
	over := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "budget_ceiling_micros": 600_000}
	expectAdminStatus(t, post(over), 403, "ide_key_ceiling_exceeded")
	// TTL > 30d rejected (no clamping).
	ttl := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID,
		"expires_at": time.UnixMilli(h.fk.Now().UnixMilli()).Add(31 * 24 * time.Hour).UTC().Format(time.RFC3339)}
	expectAdminStatus(t, post(ttl), 403, "ide_key_ceiling_exceeded")
	// Model outside policy.
	models := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "allowed_models": []string{"other-model"}}
	expectAdminStatus(t, post(models), 403, "ide_key_ceiling_exceeded")
	// Principal mismatch (never mint for others).
	mismatch := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "principal_id": "prc_someone_else"}
	expectAdminStatus(t, post(mismatch), 403, "ide_key_principal_mismatch")
	// SA finding 1 regression: empty allowed_models under a
	// restrictive policy inherits the policy list (never "*").
	emptyModels := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID}
	recEmpty := post(emptyModels)
	expectAdminStatus(t, recEmpty, 201, "")
	var createdEmpty struct {
		ID string `json:"id"`
	}
	mustDecodeJSON(t, recEmpty.Body.Bytes(), &createdEmpty)
	var storedModels string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT allowed_models_json FROM virtual_keys WHERE id=?`, createdEmpty.ID).Scan(&storedModels); err != nil {
		t.Fatal(err)
	}
	if storedModels != `["gpt-5"]` {
		t.Fatalf("empty-models mint must inherit policy list, stored %q", storedModels)
	}
	// Happy path within all ceilings.
	good := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "agent_profile": "claude-code",
		"budget_ceiling_micros": 100_000, "allowed_models": []string{"gpt-5"}}
	rec := post(good)
	expectAdminStatus(t, rec, 201, "")
	var created struct {
		ID        string `json:"id"`
		SecretKey string `json:"secret_key"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &created)
	if created.ID == "" || !strings.HasPrefix(created.SecretKey, "vk_tp_") {
		t.Fatalf("expected minted ide key, got %+v body=%s", created, rec.Body.String())
	}
	_ = ctx
}
