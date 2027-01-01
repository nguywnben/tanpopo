// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
)

// PAND-179 D-B: RFC 8628 device flow server endpoints.
// authorize (public) -> approve (cookie session + step-up) ->
// token poll exchanges exactly once for a scoped PAT. Negatives:
// PAT-bearer approval, missing step-up, deny, demoted approver,
// poll pacing (slow_down), expiry, already-decided, closed schema.

type pand179DeviceFlow struct {
	h           *adminTestHarness
	boot        bootstrapCompleteResponse
	cookie      *http.Cookie
	device      string
	userCode    string
	authorize   string
	tokenPath   string
	approvePath string
}

// pand179BootstrapOwner mirrors part2Harness.bootstrapOwner for
// the MFA-keyed harness (step-up fences need the login HMAC key).
func pand179BootstrapOwner(t *testing.T, h *adminTestHarness, orgName, projectSlug string) (bootstrapCompleteResponse, *http.Cookie) {
	t.Helper()
	tok := h.readBootstrapToken(t)
	rec := h.doPublic(t, http.MethodPost, "/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                tok,
		"owner_email":                    "owner@example.test",
		"owner_password":                 "StrongPassPart2#2026!",
		"org_name":                       orgName,
		"project_name":                   projectSlug,
		"master_kek_backup_acknowledged": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap/complete failed status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp bootstrapCompleteResponse
	mustDecodeJSON(t, rec.Body.Bytes(), &resp)
	cookie := findCookie(t, rec.Result().Cookies(), "__Host-tanpopo_session")
	return resp, cookie
}

func pand179NewDeviceFlow(t *testing.T, orgName, projectSlug string) *pand179DeviceFlow {
	t.Helper()
	h := newAdminTestHarnessKeyed(t, []byte("01234567890123456789012345678901"))
	boot, cookie := pand179BootstrapOwner(t, h, orgName, projectSlug)
	f := &pand179DeviceFlow{
		h: h, boot: boot, cookie: cookie,
		authorize:   "/admin/v1/auth/device/authorize",
		tokenPath:   "/admin/v1/auth/device/token",
		approvePath: "/admin/v1/auth/device/approve",
	}
	rec := h.doRaw(t, http.MethodPost, f.authorize, map[string]any{
		"agent_profile": "claude-code", "client": "tanpopo-cli",
	}, map[string]string{"Content-Type": "application/json"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorize status=%d body=%s", rec.Code, rec.Body.String())
	}
	var started struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		Interval   int    `json:"interval"`
		ExpiresIn  int    `json:"expires_in"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &started)
	if started.DeviceCode == "" || started.UserCode == "" || started.Interval != 5 || started.ExpiresIn != 600 {
		t.Fatalf("unexpected authorize response: %+v body=%s", started, rec.Body.String())
	}
	f.device, f.userCode = started.DeviceCode, started.UserCode
	return f
}

func (f *pand179DeviceFlow) poll(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return f.h.doRaw(t, http.MethodPost, f.tokenPath, map[string]any{
		"device_code": f.device,
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
	}, map[string]string{"Content-Type": "application/json"}, nil)
}

func (f *pand179DeviceFlow) pollError(t *testing.T, want string) {
	t.Helper()
	rec := f.poll(t)
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("poll decode: %v body=%s", err, rec.Body.String())
	}
	if rec.Code != http.StatusBadRequest || body.Error != want {
		t.Fatalf("poll want %s, got %d %s", want, rec.Code, rec.Body.String())
	}
}

func pand179StepUp(t *testing.T, f *pand179DeviceFlow) {
	t.Helper()
	recEnroll := f.h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/enroll", f.cookie, f.boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET",
	})
	if recEnroll.Code != http.StatusCreated {
		t.Fatalf("mfa enroll status=%d body=%s", recEnroll.Code, recEnroll.Body.String())
	}
	var issue struct {
		Codes []string `json:"codes"`
	}
	mustDecodeJSON(t, recEnroll.Body.Bytes(), &issue)
	if len(issue.Codes) == 0 {
		t.Fatal("expected recovery codes")
	}
	recVerify := f.h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/verify", f.cookie, f.boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET", "code": issue.Codes[0],
	})
	if recVerify.Code != http.StatusOK {
		t.Fatalf("mfa verify status=%d body=%s", recVerify.Code, recVerify.Body.String())
	}
}

func (f *pand179DeviceFlow) approve(t *testing.T, userCode, decision string) *httptest.ResponseRecorder {
	t.Helper()
	return f.h.doAuthedCookie(t, http.MethodPost, f.approvePath, f.cookie, f.boot.CSRFToken, "", map[string]any{
		"user_code": userCode, "decision": decision,
	})
}

func TestPand179DeviceFlowHappyPathExchangesOnce(t *testing.T) {
	f := pand179NewDeviceFlow(t, "Device179 Org", "device179-project")

	// Poll before approval (after interval elapsed): pending.
	f.h.fk.Advance(6 * time.Second)
	f.pollError(t, "authorization_pending")

	pand179StepUp(t, f)
	recApprove := f.approve(t, f.userCode, "approve")
	if recApprove.Code != http.StatusOK || !strings.Contains(recApprove.Body.String(), `"status":"approved"`) {
		t.Fatalf("approve status=%d body=%s", recApprove.Code, recApprove.Body.String())
	}

	// Exchange: target AdminApiTokenResource shape, PAT plaintext once.
	rec := f.poll(t)
	if rec.Code != http.StatusOK {
		t.Fatalf("exchange poll status=%d body=%s", rec.Code, rec.Body.String())
	}
	var issued struct {
		ID                 string `json:"id"`
		TokenKind          string `json:"token_kind"`
		Prefix             string `json:"prefix"`
		PlaintextTokenOnce string `json:"plaintext_token_once"`
		Status             string `json:"status"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &issued)
	if issued.ID == "" || issued.TokenKind != "PAT" || !strings.HasPrefix(issued.Prefix, "pat_tp_") ||
		!strings.HasPrefix(issued.PlaintextTokenOnce, "pat_tp_") || issued.Status != "ISSUED_ACTIVE" {
		t.Fatalf("unexpected issued token: %+v body=%s", issued, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("server must not emit access_token alias: %s", rec.Body.String())
	}
	// Device-flow label on the minted token (distinguishable/revocable).
	var tokenName string
	if err := f.h.st.RawDB().QueryRowContext(context.Background(),
		`SELECT name FROM admin_api_tokens WHERE id=?`, issued.ID).Scan(&tokenName); err != nil {
		t.Fatal(err)
	}
	if tokenName != "device-code:claude-code:tanpopo-cli" {
		t.Fatalf("token name=%q want device-code label", tokenName)
	}

	// Single-use: second poll never re-mints.
	f.pollError(t, "expired_token")

	// Already-decided approve is a conflict.
	if rec := f.approve(t, f.userCode, "approve"); rec.Code != http.StatusConflict {
		t.Fatalf("re-approve must 409, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPand179DeviceApproveFences(t *testing.T) {
	f := pand179NewDeviceFlow(t, "DeviceFence179 Org", "devicefence-project")

	// No step-up yet (no MFA factor verified): approval fenced.
	if rec := f.approve(t, f.userCode, "approve"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "mfa_step_up_required") {
		t.Fatalf("approve without step-up must 403, got %d body=%s", rec.Code, rec.Body.String())
	}

	pand179StepUp(t, f)

	// Bearer PAT approval must fail the cookie-plane fence.
	f.h.registerBearerToken("tok_device_leaked", &rbac.Actor{
		PrincipalID:     f.boot.OwnerPrincipalID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeOrg, ScopeID: f.boot.OrgID, RoleName: rbac.RoleOrgOwner}},
	})
	recPAT := f.h.doBearer(t, http.MethodPost, f.approvePath, "tok_device_leaked", "", map[string]any{
		"user_code": f.userCode, "decision": "approve",
	})
	if recPAT.Code != http.StatusUnauthorized || !strings.Contains(recPAT.Body.String(), "invalid_credential_plane") {
		t.Fatalf("PAT bearer approve must 401 cookie-plane, got %d body=%s", recPAT.Code, recPAT.Body.String())
	}

	// Closed schema: unknown field rejected.
	recExtra := f.h.doAuthedCookie(t, http.MethodPost, f.approvePath, f.cookie, f.boot.CSRFToken, "", map[string]any{
		"user_code": f.userCode, "decision": "approve", "org_id": f.boot.OrgID,
	})
	if recExtra.Code != http.StatusBadRequest {
		t.Fatalf("approve with extra field must 400, got %d body=%s", recExtra.Code, recExtra.Body.String())
	}
	// Invalid decision enum.
	if rec := f.approve(t, f.userCode, "maybe"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid decision must 400, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Unknown user code: non-disclosing 400.
	if rec := f.approve(t, "ZZZZ-9999", "approve"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "user code invalid or expired") {
		t.Fatalf("unknown code must 400 non-disclosing, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Grant still pending and approvable after all rejections.
	if rec := f.approve(t, f.userCode, "approve"); rec.Code != http.StatusOK {
		t.Fatalf("approve after rejections must succeed, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPand179DeviceDenyAndDemotedApprover(t *testing.T) {
	// Deny terminates the grant; polling returns access_denied.
	f := pand179NewDeviceFlow(t, "DeviceDeny179 Org", "devicedeny-project")
	pand179StepUp(t, f)
	if rec := f.approve(t, f.userCode, "deny"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"denied"`) {
		t.Fatalf("deny status=%d body=%s", rec.Code, rec.Body.String())
	}
	f.pollError(t, "access_denied")

	// Demoted approver: approval recorded, roles revoked before
	// exchange -> mint fence fails, nothing minted.
	g := pand179NewDeviceFlow(t, "DeviceDemote179 Org", "devicedemote-project")
	pand179StepUp(t, g)
	if rec := g.approve(t, g.userCode, "approve"); rec.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	if _, err := g.h.st.RawDB().ExecContext(ctx,
		`DELETE FROM role_bindings WHERE principal_id=?`, g.boot.OwnerPrincipalID); err != nil {
		t.Fatal(err)
	}
	g.pollError(t, "access_denied")
	var minted int
	if err := g.h.st.RawDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_api_tokens WHERE principal_id=? AND name LIKE 'device-code%'`,
		g.boot.OwnerPrincipalID).Scan(&minted); err != nil {
		t.Fatal(err)
	}
	if minted != 0 {
		t.Fatalf("demoted approver exchange must mint nothing, got %d tokens", minted)
	}
}

func TestPand179DevicePollPacingAndExpiry(t *testing.T) {
	f := pand179NewDeviceFlow(t, "DevicePace179 Org", "devicepace-project")

	// First poll pends and stamps lastPoll.
	f.pollError(t, "authorization_pending")
	// Immediate re-poll violates pacing -> slow_down (interval grows).
	f.pollError(t, "slow_down")
	// Still inside the grown interval (10s) at +6s -> slow_down again.
	f.h.fk.Advance(6 * time.Second)
	f.pollError(t, "slow_down")
	// Past the grown interval (15s from last poll at +6s -> +21s): pending.
	f.h.fk.Advance(16 * time.Second)
	f.pollError(t, "authorization_pending")

	// Expiry: 10-minute TTL lapses; approve and poll both fail.
	f.h.fk.Advance(11 * time.Minute)
	f.pollError(t, "expired_token")
	pand179StepUp(t, f)
	if rec := f.approve(t, f.userCode, "approve"); rec.Code != http.StatusBadRequest {
		t.Fatalf("approve after expiry must 400, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPand179DeviceAuthorizeValidation(t *testing.T) {
	h := newAdminTestHarnessKeyed(t, []byte("01234567890123456789012345678901"))
	pand179BootstrapOwner(t, h, "DeviceVal179 Org", "deviceval-project")
	authorize := "/admin/v1/auth/device/authorize"

	rec := h.doRaw(t, http.MethodPost, authorize, map[string]any{"agent_profile": "no-such-agent"},
		map[string]string{"Content-Type": "application/json"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown agent_profile must 400, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Unknown device_code poll: non-disclosing expired_token.
	rec = h.doRaw(t, http.MethodPost, "/admin/v1/auth/device/token", map[string]any{
		"device_code": "unknown-device-code",
	}, map[string]string{"Content-Type": "application/json"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "expired_token") {
		t.Fatalf("unknown device_code must expired_token, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Wrong grant_type.
	rec = h.doRaw(t, http.MethodPost, "/admin/v1/auth/device/token", map[string]any{
		"device_code": "x", "grant_type": "authorization_code",
	}, map[string]string{"Content-Type": "application/json"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unsupported_grant_type") {
		t.Fatalf("wrong grant_type must unsupported_grant_type, got %d body=%s", rec.Code, rec.Body.String())
	}
}

// SA medium remediation: unauthenticated poll floods are rate
// limited per IP before any audit write (probeLimiter default
// 20/min; harness clock is frozen so the window never slides).
func TestPand179DeviceTokenPollRateLimited(t *testing.T) {
	h := newAdminTestHarnessKeyed(t, []byte("01234567890123456789012345678901"))
	pand179BootstrapOwner(t, h, "DevicePoll179 Org", "devicepoll-project")
	saw429 := false
	for i := 0; i < 30; i++ {
		rec := h.doRaw(t, http.MethodPost, "/admin/v1/auth/device/token", map[string]any{
			"device_code": "garbage-code",
		}, map[string]string{"Content-Type": "application/json"}, nil)
		if rec.Code == http.StatusTooManyRequests {
			if !strings.Contains(rec.Body.String(), "temporarily_unavailable") {
				t.Fatalf("429 body must carry temporarily_unavailable, got %s", rec.Body.String())
			}
			saw429 = true
			break
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("poll %d unexpected status %d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	if !saw429 {
		t.Fatal("poll flood from one IP must hit the per-IP limiter within 30 attempts")
	}
}
