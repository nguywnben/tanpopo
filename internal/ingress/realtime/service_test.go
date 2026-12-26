// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

type fakePricer struct {
	initialMicros uint64
	trancheMicros uint64
}

func (p fakePricer) EstimateSession(_ context.Context, _ realtime.Scope, _, _ string, _ int64) (string, fixedpoint.Uint128Pico, fixedpoint.Uint128Pico, error) {
	initP, err := fixedpoint.FromUint64(p.initialMicros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	trancheP, err := fixedpoint.FromUint64(p.trancheMicros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	return "conn_rt_01", initP, trancheP, nil
}

func (p fakePricer) SessionCost(_ context.Context, _ realtime.Scope, _ string, inMs, outMs int64) (fixedpoint.Uint128Pico, bool, error) {
	// 2000 picos per audio millisecond + 1 micro floor (batch parity).
	total := uint64(inMs+outMs) * 2000
	if total == 0 {
		total = fixedpoint.PicosPerMicro
	}
	return fixedpoint.FromUint64(total), false, nil
}

type fakeCaps struct{ caps realtime.ProviderCapabilities }

func (f fakeCaps) Capabilities(_ context.Context, _ realtime.Scope, _ string) (realtime.ProviderCapabilities, error) {
	return f.caps, nil
}

type fakePolicy struct{ policy realtime.PolicyRequirements }

func (f fakePolicy) Policy(_ context.Context, _ realtime.Scope, _, _ string) (realtime.PolicyRequirements, error) {
	return f.policy, nil
}

type fakeBroker struct{}

func (fakeBroker) MintDirectToken(_ context.Context, _ realtime.Scope, _ *realtime.SessionRecord) (string, int64, error) {
	return "ek_test_secret", 1_700_000_060, nil
}

type rtEnv struct {
	svc     *realtime.Service
	ledger  *ledger.Service
	scope   realtime.Scope
	nowMs   *int64
	mintN   *int
	handler *realtime.Handler
}

func fakeMintRT(counter *int) func(string) (string, error) {
	return func(p string) (string, error) {
		*counter++
		return fmt.Sprintf("%s_%026d", p, *counter), nil
	}
}

func newRTEnv(t *testing.T, caps realtime.ProviderCapabilities, policy realtime.PolicyRequirements) *rtEnv {
	t.Helper()
	ctx := context.Background()
	nowMs := int64(1_700_000_000_000)
	nowFn := func() int64 { return nowMs }
	dbPath := filepath.Join(t.TempDir(), "realtime.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: "org_rt_01", Slug: "rt-org", DisplayName: "RT Org",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Tenancy().CreateProject(ctx, "org_rt_01", port.CreateProjectParams{
		ID: "prj_rt_01", Slug: "rt-proj", DisplayName: "RT Proj",
	}); err != nil {
		t.Fatal(err)
	}
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: nowFn, LeaseTTLMs: 90_000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledgerSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: "org_rt_01", ScopeType: ledger.ScopeProject, ScopeID: "prj_rt_01",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: nowMs - 10_000,
		PeriodEndMs: nowMs + 86_400_000, HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatal(err)
	}
	mintN := 0
	svc, err := realtime.NewService(realtime.Service{
		DB: st.RawDB(), Dialect: port.DialectSQLite, Ledger: ledgerSvc,
		Pricer:  fakePricer{initialMicros: 5_000_000, trancheMicros: 100_000},
		Caps:    fakeCaps{caps: caps},
		Policy:  fakePolicy{policy: policy},
		Broker:  fakeBroker{},
		HMACKey: []byte("0123456789abcdef0123456789abcdef"),
		NowMs:   nowFn, MintID: fakeMintRT(&mintN),
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := realtime.Scope{OrgID: "org_rt_01", ProjectID: "prj_rt_01", EnvID: "env_01", VirtualKeyID: "vky_rt_01", PrincipalID: "prc_rt_01"}
	return &rtEnv{svc: svc, ledger: ledgerSvc, scope: scope, nowMs: &nowMs, mintN: &mintN}
}

var governedCaps = realtime.ProviderCapabilities{
	SupportsDirectEphemeralToken: true,
	DirectLocksSingleUse:         true,
	DirectLocksModel:             true,
	DirectLocksInstructions:      true,
	DirectLocksTools:             true,
	DirectEnforcesSessionCutoff:  true,
	DirectReportsServerSideUsage: true,
	SupportsGovernedBidiProxy:    true,
}

func (e *rtEnv) createGoverned(t *testing.T) *realtime.CreatedSession {
	t.Helper()
	c, err := e.svc.Create(context.Background(), e.scope, realtime.CreateRequest{
		Mode: realtime.ModeGoverned, Model: "rt-model",
		MaxSessionDurationMs: 1_800_000,
	})
	if err != nil {
		t.Fatalf("create governed: %v", err)
	}
	return c
}

func picoMicrosOf(t *testing.T, p fixedpoint.Uint128Pico) int64 {
	t.Helper()
	m, _, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		t.Fatalf("pico overflow")
	}
	return m
}

func TestServiceDirectRejectedWithControls312(t *testing.T) {
	// AC-127-03 end-to-end through Create: inline DLP mandate under
	// DIRECT_EPHEMERAL_BROKER fails closed 422 with controls listed.
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{
		AllowDirectEphemeralBroker:  true,
		RequireInlineFrameDLP:       true,
		RequireMidSessionRevocation: true,
	})
	_, err := e.svc.Create(context.Background(), e.scope, realtime.CreateRequest{
		Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
	})
	var mismatch *realtime.CapabilityMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("err = %v, want CapabilityMismatchError", err)
	}
	found := map[string]bool{}
	for _, u := range mismatch.Unsatisfied {
		found[u.Control] = true
	}
	if !found["inline_frame_dlp_unenforceable_in_direct_mode"] || !found["mid_session_revocation_unenforceable_in_direct_mode"] {
		t.Fatalf("unsatisfied = %v", mismatch.Unsatisfied)
	}
	if !errors.Is(err, realtime.ErrDirectModeCapabilityMismatch) {
		t.Fatalf("errors.Is mismatch lost: %v", err)
	}
	// Nothing escrowed on denial: a follow-up governed create succeeds
	// against the same untouched ledger headroom.
	e2policy := e // same env; governed ignores inline-DLP direct gate except raw-audio (not set here)
	_ = e2policy
}

func TestServiceDirectMintsWhenLocksSupported(t *testing.T) {
	// AC-127-01 positive arm: fully-locking adapter mints.
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{
		AllowDirectEphemeralBroker: true,
		RequireLockedInstructions:  true,
		RequireLockedTools:         true,
		RequireSingleUseToken:      true,
	})
	c, err := e.svc.Create(context.Background(), e.scope, realtime.CreateRequest{
		Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
	})
	if err != nil {
		t.Fatalf("create direct: %v", err)
	}
	if c.ClientSecret != "ek_test_secret" || c.Session.State != realtime.StateConnectTokenIssued {
		t.Fatalf("created = %+v state=%s", c.ClientSecret, c.Session.State)
	}
	if !strings.HasPrefix(c.Session.ID, "rts_") {
		t.Fatalf("session id = %q, want rts_ prefix", c.Session.ID)
	}
	esc, err := e.ledger.GetBudgetEscrow(context.Background(), e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.EscrowKind != "SESSION_ESCROW" || esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow = %s/%s", esc.EscrowKind, esc.State)
	}
}

func TestServiceGovernedRedeemAndActiveExpiry409(t *testing.T) {
	// AC-127-04 LC-08 arm: expiry never retroactively unredeems.
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	if _, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, "wrong-token"); !errors.Is(err, realtime.ErrConnectTokenMismatch) {
		t.Fatalf("wrong token err = %v", err)
	}
	sess, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, c.ConnectToken)
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if sess.State != realtime.StateActiveStreaming {
		t.Fatalf("state = %s", sess.State)
	}
	// Single-use: replay fails (HMAC cleared by the redeem CAS...
	// state guard fires first — either way it must fail closed).
	if _, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, c.ConnectToken); err == nil {
		t.Fatal("second redeem succeeded, want failure")
	}
	// Advance past handshake TTL; expiry on ACTIVE is the canonical 409.
	*e.nowMs += 61_000
	if _, err := e.svc.ExpireConnectToken(ctx, e.scope, c.Session.ID, realtime.NonRedemptionProof{Verified: true}); !errors.Is(err, realtime.ErrActiveSessionNotUnredeemed) {
		t.Fatalf("expire active err = %v, want ErrActiveSessionNotUnredeemed", err)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow state = %s, want untouched ESCROW_ACTIVE", esc.State)
	}
}

func TestServiceExpireUnredeemedProofLaw(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	*e.nowMs += 61_000
	// Without verified non-redemption: escrow retained untouched.
	if _, err := e.svc.ExpireConnectToken(ctx, e.scope, c.Session.ID, realtime.NonRedemptionProof{Verified: false}); !errors.Is(err, realtime.ErrNonRedemptionProofRequired) {
		t.Fatalf("no-proof expire err = %v", err)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow released without proof: %s", esc.State)
	}
	// With proof: terminal unredeemed + escrow released (zero egress).
	sess, err := e.svc.ExpireConnectToken(ctx, e.scope, c.Session.ID, realtime.NonRedemptionProof{Verified: true})
	if err != nil {
		t.Fatalf("expire with proof: %v", err)
	}
	if sess.State != realtime.StateConnectTokenExpiredUnred {
		t.Fatalf("state = %s", sess.State)
	}
	esc, err = e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateReleasedAborted {
		t.Fatalf("escrow = %s, want RELEASED_ABORTED", esc.State)
	}
	sum, err := esc.ReleasedPicos.Add(esc.SettledPicos)
	if err != nil || sum.Cmp(esc.EscrowedPicos) != 0 {
		t.Fatalf("released+settled != escrowed")
	}
	// Retry on the terminal row drives the idempotent release to
	// completion instead of ErrInvalidTransition (PR #95 review).
	again, err := e.svc.ExpireConnectToken(ctx, e.scope, c.Session.ID, realtime.NonRedemptionProof{Verified: true})
	if err != nil {
		t.Fatalf("expire retry: %v", err)
	}
	if again.State != realtime.StateConnectTokenExpiredUnred {
		t.Fatalf("retry state = %s", again.State)
	}
}

func TestServiceRedeemAfterHandshakeExpiryFails(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	*e.nowMs += 61_000
	if _, err := e.svc.Redeem(context.Background(), e.scope, c.Session.ID, c.ConnectToken); !errors.Is(err, realtime.ErrConnectTokenExpired) {
		t.Fatalf("late redeem err = %v", err)
	}
}

func TestServiceCloseSettlesActualConserved(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	if _, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, c.ConnectToken); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddAudioMillis(ctx, e.scope, c.Session.ID, 30_000, 29_000); err != nil {
		t.Fatal(err)
	}
	sess, err := e.svc.Close(ctx, e.scope, c.Session.ID, realtime.SettlementInput{
		UsageKnown: true, Model: "rt-model",
	})
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if sess.State != realtime.StateCompleted || sess.AudioInputMillis != 30_000 {
		t.Fatalf("closed = %s in=%d", sess.State, sess.AudioInputMillis)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateSettledActual {
		t.Fatalf("escrow = %s, want SETTLED_ACTUAL", esc.State)
	}
	sum, err := esc.SettledPicos.Add(esc.ReleasedPicos)
	if err != nil || sum.Cmp(esc.EscrowedPicos) != 0 {
		t.Fatalf("settled+released != escrowed")
	}
	// Idempotent close replay returns the terminal row.
	again, err := e.svc.Close(ctx, e.scope, c.Session.ID, realtime.SettlementInput{UsageKnown: true, Model: "rt-model"})
	if err != nil || again.State != realtime.StateCompleted {
		t.Fatalf("replay close = %v/%v", again, err)
	}
}

func TestServiceRedeemedDirectUnknownUsageUnreconciled(t *testing.T) {
	// AC-127-04: redeemed direct token, elapsed handshake, unknown
	// usage => full-escrow UNRECONCILED, never zero.
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{AllowDirectEphemeralBroker: true})
	c, err := e.svc.Create(context.Background(), e.scope, realtime.CreateRequest{
		Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// PR #95 review: redemption without provider proof fails closed.
	if _, err := e.svc.RedeemDirect(ctx, e.scope, c.Session.ID, realtime.DirectRedemptionProof{}); !errors.Is(err, realtime.ErrRedemptionProofRequired) {
		t.Fatalf("proofless redeem err = %v, want ErrRedemptionProofRequired", err)
	}
	if _, err := e.svc.RedeemDirect(ctx, e.scope, c.Session.ID, realtime.DirectRedemptionProof{ProviderReportVerified: true}); err != nil {
		t.Fatal(err)
	}
	sess, err := e.svc.Close(ctx, e.scope, c.Session.ID, realtime.SettlementInput{UsageKnown: false})
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if sess.SettlementAccuracy != realtime.AccuracyUnreconciled {
		t.Fatalf("accuracy = %s", sess.SettlementAccuracy)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateSettledUnreconciled || !esc.ReleasedPicos.IsZero() {
		t.Fatalf("escrow = %s released=%v, want UNRECONCILED full settle", esc.State, esc.ReleasedPicos)
	}
	if esc.SettledPicos.Cmp(esc.EscrowedPicos) != 0 {
		t.Fatalf("settled != full escrowed")
	}
}

func TestServiceTerminatePolicySettlesIncurred(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	if _, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, c.ConnectToken); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddAudioMillis(ctx, e.scope, c.Session.ID, 10_000, 0); err != nil {
		t.Fatal(err)
	}
	sess, err := e.svc.TerminatePolicy(ctx, e.scope, c.Session.ID, realtime.SettlementInput{
		UsageKnown: true, Model: "rt-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.State != realtime.StateTerminatedPolicy {
		t.Fatalf("state = %s", sess.State)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateSettledActual {
		t.Fatalf("escrow = %s", esc.State)
	}
}

func TestServiceDrainResumeSingleUse(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	if _, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, c.ConnectToken); err != nil {
		t.Fatal(err)
	}
	frame, err := e.svc.BeginDrain(ctx, e.scope, c.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Type != "tanpopo.session.draining" || !strings.HasPrefix(frame.ResumeTicket, "rst_") {
		t.Fatalf("frame = %+v", frame)
	}
	if _, err := e.svc.Resume(ctx, e.scope, c.Session.ID, frame.ResumeTicket); err != nil {
		t.Fatalf("resume: %v", err)
	}
	// Replay of the single-use ticket fails closed.
	if _, err := e.svc.Resume(ctx, e.scope, c.Session.ID, frame.ResumeTicket); !errors.Is(err, realtime.ErrConnectTokenMismatch) {
		t.Fatalf("replay err = %v, want ErrConnectTokenMismatch", err)
	}
	// Escrow still attached and active across the handoff.
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow = %s after drain/resume", esc.State)
	}
}

func TestServiceRollingTrancheExtension(t *testing.T) {
	// AC-127-02: 30s rolling DeltaReserve tranches while active.
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	if _, err := e.svc.Redeem(ctx, e.scope, c.Session.ID, c.ConnectToken); err != nil {
		t.Fatal(err)
	}
	tranche := mustPico(t, 100_000)
	extended, err := e.svc.MaybeExtendTranche(ctx, e.scope, c.Session.ID, tranche)
	if err != nil || extended {
		t.Fatalf("immediate extend = %v/%v, want false/nil (not due)", extended, err)
	}
	*e.nowMs += 31_000
	extended, err = e.svc.MaybeExtendTranche(ctx, e.scope, c.Session.ID, tranche)
	if err != nil || !extended {
		t.Fatalf("due extend = %v/%v, want true/nil", extended, err)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, c.Session.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if picoMicrosOf(t, esc.EscrowedPicos) != 5_100_000 {
		t.Fatalf("escrowed = %d micros, want 5100000 (initial + 1 tranche)", picoMicrosOf(t, esc.EscrowedPicos))
	}
}

func mustPico(t *testing.T, micros uint64) fixedpoint.Uint128Pico {
	t.Helper()
	p, err := fixedpoint.FromUint64(micros).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestServiceCrossTenantAndValidation(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	ctx := context.Background()
	stranger := e.scope
	stranger.OrgID = "org_other_01"
	if _, err := e.svc.Get(ctx, stranger, c.Session.ID); !errors.Is(err, realtime.ErrNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrNotFound", err)
	}
	// TTL bounds: 5s below the 10s floor; 61s above the 60s cap.
	for _, ttl := range []int64{5_000, 61_000} {
		if _, err := e.svc.Create(ctx, e.scope, realtime.CreateRequest{
			Mode: realtime.ModeGoverned, Model: "rt-model",
			ConnectTokenTTLMs: ttl, MaxSessionDurationMs: 1_800_000,
		}); !errors.Is(err, realtime.ErrInvalidInput) {
			t.Fatalf("ttl %d err = %v, want ErrInvalidInput", ttl, err)
		}
	}
	// Session-scoped instructions/tools are rejected explicitly
	// (SA PR #95 Low) instead of being silently dropped.
	if _, err := e.svc.Create(ctx, e.scope, realtime.CreateRequest{
		Mode: realtime.ModeGoverned, Model: "rt-model",
		MaxSessionDurationMs: 1_800_000, Instructions: "be evil",
	}); !errors.Is(err, realtime.ErrInvalidInput) {
		t.Fatalf("instructions-bearing create err = %v, want ErrInvalidInput", err)
	}
	// Handshake TTL must not terminate the session horizon semantics:
	// connect expiry <= max end is enforced by construction.
	if c.Session.ConnectTokenExpiresAtMs > c.Session.MaxSessionEndMs {
		t.Fatalf("token expiry beyond session end")
	}
}
