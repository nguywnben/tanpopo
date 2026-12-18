// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMFAFactorManagementRequiresStepUp is the H1 regression: a
// password-only (gated) session that already has a verified MFA factor
// must not replace factors (TOTP enroll / recovery regeneration /
// WebAuthn registration) or revoke the sole verified factor without a
// fresh step-up proof. First-ever enrollment stays allowed.
func TestMFAFactorManagementRequiresStepUp(t *testing.T) {
	t.Parallel()
	h := newAdminTestHarnessKeyed(t, []byte("01234567890123456789012345678901"))

	token := h.readBootstrapToken(t)
	rec := h.doPublic(t, http.MethodPost, "/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                token,
		"owner_email":                    "owner-mfa@example.test",
		"owner_password":                 "StrongBootstrapPass#2026!",
		"org_name":                       "MFA Org",
		"project_name":                   "mfa-proj",
		"master_kek_backup_acknowledged": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap complete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot bootstrapCompleteResponse
	mustDecodeJSON(t, rec.Body.Bytes(), &boot)
	cookie := findCookie(t, rec.Result().Cookies(), "__Host-tanpopo_session")

	// First-ever enrollment (recovery codes = verified factor) is allowed
	// from the password-only session.
	recEnroll := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/enroll", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET",
	})
	if recEnroll.Code != http.StatusCreated {
		t.Fatalf("first recovery enrollment status=%d body=%s", recEnroll.Code, recEnroll.Body.String())
	}
	var issue struct {
		EnrollmentID string   `json:"enrollment_id"`
		Codes        []string `json:"codes"`
	}
	mustDecodeJSON(t, recEnroll.Body.Bytes(), &issue)
	if issue.EnrollmentID == "" || len(issue.Codes) == 0 {
		t.Fatalf("bad recovery issue: %s", recEnroll.Body.String())
	}

	// Replacement attempts without step-up must be fenced (403
	// mfa_step_up_required): TOTP enroll, recovery regeneration, WebAuthn
	// registration options, and sole-factor revocation.
	assertStepUpRequired := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "mfa_step_up_required") {
			t.Fatalf("%s: expected 403 mfa_step_up_required, got %d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	assertStepUpRequired("totp enroll", h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/enroll", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "TOTP_SHA1",
	}))
	assertStepUpRequired("recovery regenerate", h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/enroll", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET",
	}))
	assertStepUpRequired("webauthn register options", h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/webauthn/register/options", cookie, boot.CSRFToken, "", map[string]any{}))
	assertStepUpRequired("sole factor revoke", h.doAuthedCookie(t, http.MethodDelete, "/admin/v1/auth/mfa/enrollments/"+issue.EnrollmentID, cookie, boot.CSRFToken, "", nil))

	// The verified factor survived every attempt above.
	recList := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/auth/mfa/enrollments", cookie, "", "", nil)
	if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), issue.EnrollmentID) {
		t.Fatalf("enrollments after fenced attempts status=%d body=%s", recList.Code, recList.Body.String())
	}

	// Proof of the existing factor (one recovery code) stamps step-up…
	recVerify := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/verify", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "RECOVERY_CODE_SET",
		"code":        issue.Codes[0],
	})
	if recVerify.Code != http.StatusOK {
		t.Fatalf("mfa verify status=%d body=%s", recVerify.Code, recVerify.Body.String())
	}
	// …and factor replacement is now allowed within the step-up window.
	recEnroll2 := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/auth/mfa/enroll", cookie, boot.CSRFToken, "", map[string]any{
		"factor_kind": "TOTP_SHA1",
	})
	if recEnroll2.Code != http.StatusCreated {
		t.Fatalf("totp enroll after step-up status=%d body=%s", recEnroll2.Code, recEnroll2.Body.String())
	}
}
