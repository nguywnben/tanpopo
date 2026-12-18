// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

var testLoginHMACKey = []byte("0123456789abcdef0123456789abcdef-test-key-material")

func newMFAService(t *testing.T, fk *clock.FakeClock) (*LocalService, *recordingAuditSink, string, string) {
	t.Helper()
	// One shared DB per test via openAuthTestDB would mint a fresh file each
	// call; build directly to keep a single store handle.
	st := openAuthTestDB(t, fk)
	sink := &recordingAuditSink{}
	ctx := context.Background()
	svc, err := NewLocalService(ServiceConfig{
		DB:           st.RawDB(),
		NowMs:        func() int64 { return fk.Now().UTC().UnixMilli() },
		Argon2:       Argon2Params{Time: 1, MemoryKiB: 1024, Threads: 1, KeyLen: 32},
		AuditSink:    sink,
		LoginHMACKey: testLoginHMACKey,
	})
	if err != nil {
		t.Fatalf("NewLocalService: %v", err)
	}
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "mfa-org", DisplayName: "MFA Org"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	prc, err := svc.CreatePrincipal(ctx, CreatePrincipalParams{
		OrgID: &org.ID, Kind: PrincipalKindHumanLocal,
		EmailOrSub: "mfa@example.test", Password: "correct-horse-battery-99",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	if _, err := svc.BindRole(ctx, BindRoleParams{
		OrgID: &org.ID, PrincipalID: prc.ID, ScopeType: rbac.ScopeOrg, ScopeID: org.ID, RoleName: rbac.RoleOrgOwner,
	}); err != nil {
		t.Fatalf("BindRole: %v", err)
	}
	return svc, sink, org.ID, prc.ID
}

func TestTOTPEnrollVerifyStepUpAndReplayFence(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	svc, _, orgID, prcID := newMFAService(t, fk)
	ctx := context.Background()

	start, err := svc.EnrollTOTP(ctx, prcID, &orgID, "work laptop")
	if err != nil {
		t.Fatalf("EnrollTOTP: %v", err)
	}
	if start.SecretBase32 == "" || !strings.HasPrefix(start.OTPAuthURI, "otpauth://totp/") {
		t.Fatalf("bad enroll start: %+v", start)
	}
	secret, err := decodeTOTPBase32(start.SecretBase32)
	if err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	nowMs := fk.Now().UTC().UnixMilli()
	code := totpCode(secret, uint64(nowMs/(totpStepSeconds*1000)))
	if err := svc.VerifyTOTPEnrollment(ctx, prcID, &orgID, code); err != nil {
		t.Fatalf("VerifyTOTPEnrollment: %v", err)
	}
	// Replay: same code again must be fenced by the counter.
	if err := svc.AssertTOTP(ctx, prcID, &orgID, code); !errors.Is(err, ErrMFAInvalidCode) {
		t.Fatalf("replay assert expected ErrMFAInvalidCode, got %v", err)
	}
	// Next window works.
	fk.Advance(31 * time.Second)
	nowMs = fk.Now().UTC().UnixMilli()
	code2 := totpCode(secret, uint64(nowMs/(totpStepSeconds*1000)))
	if err := svc.AssertTOTP(ctx, prcID, &orgID, code2); err != nil {
		t.Fatalf("AssertTOTP next window: %v", err)
	}
	// Wrong code rejected.
	if err := svc.AssertTOTP(ctx, prcID, &orgID, "000000"); !errors.Is(err, ErrMFAInvalidCode) {
		t.Fatalf("wrong code expected ErrMFAInvalidCode, got %v", err)
	}
	// Step-up stamps the session and RequireStepUp honors the 900s window.
	_, cookie, err := svc.LoginForOrg(ctx, "198.51.100.9", orgID, "mfa@example.test", "correct-horse-battery-99")
	if err != nil {
		t.Fatalf("LoginForOrg: %v", err)
	}
	// NOTE: cookie obtained above carries its own session; fetch via ListSessions.
	sessions, err := svc.ListSessions(ctx, prcID, &orgID, cookie.Value)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("ListSessions: %v n=%d", err, len(sessions))
	}
	sessionID := sessions[0].SessionID
	fk.Advance(31 * time.Second)
	nowMs = fk.Now().UTC().UnixMilli()
	code3 := totpCode(secret, uint64(nowMs/(totpStepSeconds*1000)))
	result, err := svc.AssertMFAForStepUp(ctx, prcID, &orgID, sessionID, FactorTOTP, code3)
	if err != nil {
		t.Fatalf("AssertMFAForStepUp: %v", err)
	}
	if result.StepUpToken == "" || !svc.VerifyStepUpToken(result.StepUpToken, prcID, sessionID, nowMs) {
		t.Fatalf("step-up token invalid")
	}
	req := httptest.NewRequest(http.MethodGet, "https://gateway.local/admin/v1/organizations", nil)
	req.AddCookie(cookie)
	_, info, err := svc.AuthenticateAdminHTTPRequest(req)
	if err != nil {
		t.Fatalf("Authenticate after step-up: %v", err)
	}
	if !info.MFAVerified {
		t.Fatalf("expected MFAVerified after step-up")
	}
	if err := RequireStepUp(info, fk.Now().UTC().UnixMilli()); err != nil {
		t.Fatalf("RequireStepUp fresh: %v", err)
	}
	if err := RequireStepUp(info, fk.Now().UTC().UnixMilli()+StepUpWindowMs+1000); !errors.Is(err, ErrMFAStepUpRequired) {
		t.Fatalf("RequireStepUp stale expected ErrMFAStepUpRequired, got %v", err)
	}
}

func decodeTOTPBase32(s string) ([]byte, error) {
	pad := len(s) % 8
	if pad > 0 {
		s += strings.Repeat("=", 8-pad)
	}
	return base32.StdEncoding.DecodeString(s)
}

func TestRecoveryCodesSingleUseAndSessionPersistenceAcrossInstances(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	svc, _, orgID, prcID := newMFAService(t, fk)
	ctx := context.Background()

	issue, err := svc.GenerateRecoveryCodes(ctx, prcID, &orgID)
	if err != nil {
		t.Fatalf("GenerateRecoveryCodes: %v", err)
	}
	if len(issue.Codes) != recoveryCodeCount {
		t.Fatalf("expected %d codes, got %d", recoveryCodeCount, len(issue.Codes))
	}
	if err := svc.AssertRecoveryCode(ctx, prcID, &orgID, issue.Codes[0]); err != nil {
		t.Fatalf("AssertRecoveryCode: %v", err)
	}
	if err := svc.AssertRecoveryCode(ctx, prcID, &orgID, issue.Codes[0]); !errors.Is(err, ErrMFAInvalidCode) {
		t.Fatalf("reused recovery code expected ErrMFAInvalidCode, got %v", err)
	}

	// Cluster persistence: a second service instance over the same DB (new
	// process / replica) authenticates the first instance's session cookie.
	svc2, err := NewLocalService(ServiceConfig{
		DB: svc.db, NowMs: svc.nowMs,
		Argon2:       Argon2Params{Time: 1, MemoryKiB: 1024, Threads: 1, KeyLen: 32},
		AuditSink:    &recordingAuditSink{},
		LoginHMACKey: testLoginHMACKey,
	})
	if err != nil {
		t.Fatalf("NewLocalService #2: %v", err)
	}
	_, cookie, err := svc.LoginForOrg(ctx, "198.51.100.9", orgID, "mfa@example.test", "correct-horse-battery-99")
	if err != nil {
		t.Fatalf("LoginForOrg: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://gateway.local/admin/v1/organizations", nil)
	req.AddCookie(cookie)
	actor, _, err := svc2.AuthenticateAdminHTTPRequest(req)
	if err != nil {
		t.Fatalf("cross-instance Authenticate: %v", err)
	}
	if actor.PrincipalID != prcID {
		t.Fatalf("cross-instance principal mismatch: %s", actor.PrincipalID)
	}
	// Revoke-all-others from the second instance severs the first session.
	_, cookie2, err := svc.LoginForOrg(ctx, "198.51.100.9", orgID, "mfa@example.test", "correct-horse-battery-99")
	if err != nil {
		t.Fatalf("LoginForOrg #2: %v", err)
	}
	if _, err := svc2.RevokeOtherSessions(ctx, prcID, &orgID, cookie2.Value); err != nil {
		t.Fatalf("RevokeOtherSessions: %v", err)
	}
	reqOld := httptest.NewRequest(http.MethodGet, "https://gateway.local/admin/v1/organizations", nil)
	reqOld.AddCookie(cookie)
	if _, _, err := svc.AuthenticateAdminHTTPRequest(reqOld); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("revoked-other session expected ErrUnauthenticated, got %v", err)
	}
}

// --- Minimal software authenticator for WebAuthn ceremony tests ---

type testCBOR struct{ buf []byte }

func (c *testCBOR) wByte(b byte) { c.buf = append(c.buf, b) }
func (c *testCBOR) wHead(major, n int) {
	mt := byte(major << 5)
	switch {
	case n < 24:
		c.wByte(mt | byte(n))
	case n < 256:
		c.wByte(mt | 24)
		c.wByte(byte(n))
	case n < 65536:
		c.wByte(mt | 25)
		c.wByte(byte(n >> 8))
		c.wByte(byte(n))
	default:
		c.wByte(mt | 26)
		c.wByte(byte(n >> 24))
		c.wByte(byte(n >> 16))
		c.wByte(byte(n >> 8))
		c.wByte(byte(n))
	}
}
func (c *testCBOR) wUint(n uint64) { c.wHead(0, int(n)) }
func (c *testCBOR) wInt(n int64) {
	if n >= 0 {
		c.wHead(0, int(n))
	} else {
		c.wHead(1, int(-1-n))
	}
}
func (c *testCBOR) wBytes(b []byte)    { c.wHead(2, len(b)); c.buf = append(c.buf, b...) }
func (c *testCBOR) wText(s string)     { c.wHead(3, len(s)); c.buf = append(c.buf, s...) }
func (c *testCBOR) wArrayHeader(n int) { c.wHead(4, n) }
func (c *testCBOR) wMapHeader(n int)   { c.wHead(5, n) }

func coseES256Key(pub *ecdsa.PublicKey) []byte {
	c := &testCBOR{}
	c.wMapHeader(5)
	c.wInt(1)
	c.wInt(2) // kty EC2
	c.wInt(3)
	c.wInt(-7) // alg ES256
	c.wInt(-1)
	c.wInt(1) // crv P-256
	c.wInt(-2)
	c.wBytes(pub.X.FillBytes(make([]byte, 32)))
	c.wInt(-3)
	c.wBytes(pub.Y.FillBytes(make([]byte, 32)))
	return c.buf
}

func buildAuthData(rpID string, flags byte, signCount uint32, credID, coseKey []byte) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	var buf []byte
	buf = append(buf, rpHash[:]...)
	buf = append(buf, flags)
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	buf = append(buf, sc[:]...)
	if flags&flagAT != 0 {
		buf = append(buf, make([]byte, 16)...) // aaguid
		var cl [2]byte
		binary.BigEndian.PutUint16(cl[:], uint16(len(credID)))
		buf = append(buf, cl[:]...)
		buf = append(buf, credID...)
		buf = append(buf, coseKey...)
	}
	return buf
}

func clientDataJSON(typ, challengeB64, origin string) []byte {
	return []byte(fmt.Sprintf(`{"type":%q,"challenge":%q,"origin":%q,"crossOrigin":false}`, typ, challengeB64, origin))
}

func TestWebAuthnRegisterAndAssertRoundTrip(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	svc, _, orgID, prcID := newMFAService(t, fk)
	ctx := context.Background()
	const rpID = "localhost"
	const origin = "https://localhost"

	_, cookie, err := svc.LoginForOrg(ctx, "198.51.100.9", orgID, "mfa@example.test", "correct-horse-battery-99")
	if err != nil {
		t.Fatalf("LoginForOrg: %v", err)
	}
	sessions, err := svc.ListSessions(ctx, prcID, &orgID, cookie.Value)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("ListSessions: %v", err)
	}
	sessionID := sessions[0].SessionID

	opts, err := svc.WebAuthnRegisterOptionsFor(ctx, prcID, &orgID, sessionID, rpID, "")
	if err != nil {
		t.Fatalf("RegisterOptions: %v", err)
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	credID := []byte("test-credential-id-0123456789")
	coseKey := coseES256Key(&priv.PublicKey)
	authData := buildAuthData(rpID, flagUP|flagUV|flagAT, 7, credID, coseKey)
	cdj := clientDataJSON("webauthn.create", opts.Challenge, origin)
	ac := &testCBOR{}
	ac.wMapHeader(3)
	ac.wText("fmt")
	ac.wText("none")
	ac.wText("attStmt")
	ac.wMapHeader(0)
	ac.wText("authData")
	ac.wBytes(authData)
	view, err := svc.RegisterWebAuthn(ctx, prcID, &orgID, sessionID, rpID, origin, "test key", WebAuthnAttestation{
		AttestationObject: base64.RawURLEncoding.EncodeToString(ac.buf),
		ClientDataJSON:    base64.RawURLEncoding.EncodeToString(cdj),
	})
	if err != nil {
		t.Fatalf("RegisterWebAuthn: %v", err)
	}
	if !view.Verified {
		t.Fatalf("expected verified passkey")
	}

	assertOpts, err := svc.WebAuthnAssertOptionsFor(ctx, prcID, &orgID, sessionID, rpID)
	if err != nil {
		t.Fatalf("AssertOptions: %v", err)
	}
	assertAuthData := buildAuthData(rpID, flagUP|flagUV, 8, nil, nil)
	assertCDJ := clientDataJSON("webauthn.get", assertOpts.Challenge, origin)
	cdHash := sha256.Sum256(assertCDJ)
	signed := append(append([]byte{}, assertAuthData...), cdHash[:]...)
	digest := sha256.Sum256(signed)
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	sigDER, err := asn1.Marshal(struct{ R, S *big.Int }{r, s})
	if err != nil {
		t.Fatalf("Marshal sig: %v", err)
	}
	result, err := svc.AssertWebAuthn(ctx, prcID, &orgID, sessionID, rpID, origin, WebAuthnAssertion{
		CredentialID:      view.CredentialID,
		AuthenticatorData: base64.RawURLEncoding.EncodeToString(assertAuthData),
		ClientDataJSON:    base64.RawURLEncoding.EncodeToString(assertCDJ),
		Signature:         base64.RawURLEncoding.EncodeToString(sigDER),
	})
	if err != nil {
		t.Fatalf("AssertWebAuthn: %v", err)
	}
	if result.StepUpToken == "" {
		t.Fatalf("expected step-up token")
	}
	// Counter rollback (replay count 8 again) must fail.
	r2, s2, _ := ecdsa.Sign(rand.Reader, priv, digest[:])
	sig2, _ := asn1.Marshal(struct{ R, S *big.Int }{r2, s2})
	if _, err := svc.AssertWebAuthn(ctx, prcID, &orgID, sessionID, rpID, origin, WebAuthnAssertion{
		CredentialID:      view.CredentialID,
		AuthenticatorData: base64.RawURLEncoding.EncodeToString(assertAuthData),
		ClientDataJSON:    base64.RawURLEncoding.EncodeToString(assertCDJ),
		Signature:         base64.RawURLEncoding.EncodeToString(sig2),
	}); !errors.Is(err, ErrWebAuthnChallengeInvalid) && !errors.Is(err, ErrWebAuthnVerification) {
		t.Fatalf("replay assert expected failure, got %v", err)
	}
}

// TestTOTPReplacementKeepsVerifiedFactorUntilProven is the service half of
// H1: starting a replacement enrollment never revokes the verified TOTP
// factor; the prior factor is retired only once the replacement is proven.
func TestTOTPReplacementKeepsVerifiedFactorUntilProven(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	svc, _, orgID, prcID := newMFAService(t, fk)
	ctx := context.Background()

	codeFor := func(secretB32 string) string {
		secret, err := decodeTOTPBase32(secretB32)
		if err != nil {
			t.Fatalf("decode secret: %v", err)
		}
		nowMs := fk.Now().UTC().UnixMilli()
		return totpCode(secret, uint64(nowMs/(totpStepSeconds*1000)))
	}
	advanceWindow := func() { fk.Advance(31 * time.Second) }

	start1, err := svc.EnrollTOTP(ctx, prcID, &orgID, "first")
	if err != nil {
		t.Fatalf("EnrollTOTP #1: %v", err)
	}
	if err := svc.VerifyTOTPEnrollment(ctx, prcID, &orgID, codeFor(start1.SecretBase32)); err != nil {
		t.Fatalf("VerifyTOTPEnrollment #1: %v", err)
	}

	// Start replacement: unverified #2 must not kill verified #1.
	start2, err := svc.EnrollTOTP(ctx, prcID, &orgID, "replacement")
	if err != nil {
		t.Fatalf("EnrollTOTP #2: %v", err)
	}
	advanceWindow()
	if err := svc.AssertTOTP(ctx, prcID, &orgID, codeFor(start1.SecretBase32)); err != nil {
		t.Fatalf("prior verified factor must survive pending replacement: %v", err)
	}

	// Prove replacement: prior factor is retired in the same step.
	advanceWindow()
	if err := svc.VerifyTOTPEnrollment(ctx, prcID, &orgID, codeFor(start2.SecretBase32)); err != nil {
		t.Fatalf("VerifyTOTPEnrollment #2: %v", err)
	}
	advanceWindow()
	if err := svc.AssertTOTP(ctx, prcID, &orgID, codeFor(start1.SecretBase32)); !errors.Is(err, ErrMFAInvalidCode) {
		t.Fatalf("replaced factor must be revoked, got %v", err)
	}
	if err := svc.AssertTOTP(ctx, prcID, &orgID, codeFor(start2.SecretBase32)); err != nil {
		t.Fatalf("replacement factor must assert: %v", err)
	}
}
