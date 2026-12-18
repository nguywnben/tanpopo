// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"sync"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

type fakeJournal struct {
	mu      sync.Mutex
	entries []tombstone.Entry
}

func (j *fakeJournal) Entries(_ context.Context) ([]tombstone.Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]tombstone.Entry(nil), j.entries...), nil
}

func (j *fakeJournal) Append(_ context.Context, e tombstone.Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	var want int64 = 1
	if len(j.entries) > 0 {
		want = j.entries[len(j.entries)-1].Seq + 1
	}
	if e.Seq != want {
		return errors.New("fake journal sequence gap")
	}
	j.entries = append(j.entries, e)
	return nil
}

func TestPATLifecycleCIDRPrivilegeTTLAndRotation(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	svc, _, orgID, prcID := newMFAService(t, fk)
	ctx := context.Background()

	ownerActor := &rbac.Actor{
		PrincipalID: prcID, SessionOrgID: &orgID, CredentialPlane: rbac.CredentialPlaneAdminSession,
		Bindings: []rbac.RoleBinding{{OrgID: &orgID, PrincipalID: prcID, ScopeType: rbac.ScopeOrg, ScopeID: orgID, RoleName: rbac.RoleOrgOwner}},
	}

	// Privilege escalation: ORG_OWNER cannot mint OPERATOR-scoped roles.
	if _, err := svc.CreateToken(ctx, CreateTokenParams{
		Actor: ownerActor, Kind: TokenKindPAT, Name: "evil", ScopedRoles: []string{rbac.RoleOperator},
	}); !errors.Is(err, ErrPrivilegeEscalationDenied) {
		t.Fatalf("expected ErrPrivilegeEscalationDenied, got %v", err)
	}
	// TTL ceiling: > 365d rejected.
	if _, err := svc.CreateToken(ctx, CreateTokenParams{
		Actor: ownerActor, Kind: TokenKindPAT, Name: "long", TTLMs: maxTokenTTLMs + 1,
	}); !errors.Is(err, ErrTTLExceedsCeiling) {
		t.Fatalf("expected ErrTTLExceedsCeiling, got %v", err)
	}
	// Invalid CIDR rejected.
	if _, err := svc.CreateToken(ctx, CreateTokenParams{
		Actor: ownerActor, Kind: TokenKindPAT, Name: "badcidr", CIDRs: []string{"10.0.0.0/33"},
	}); err == nil {
		t.Fatalf("expected invalid CIDR rejection")
	}

	created, err := svc.CreateToken(ctx, CreateTokenParams{
		Actor: ownerActor, Kind: TokenKindPAT, Name: "cli",
		ScopedRoles: []string{rbac.RoleOrgOwner}, CIDRs: []string{"198.51.100.0/24"},
	})
	if err != nil {
		t.Fatalf("CreateToken PAT: %v", err)
	}
	if created.Plaintext == "" {
		t.Fatalf("expected plaintext token once")
	}
	// Verify inside allowlist succeeds with intersected bindings.
	actor, rec, err := svc.VerifyToken(ctx, created.Plaintext, "198.51.100.44")
	if err != nil {
		t.Fatalf("VerifyToken in-CIDR: %v", err)
	}
	if actor.CredentialPlane != rbac.CredentialPlaneAdminService || len(actor.Bindings) != 1 {
		t.Fatalf("unexpected verified actor: %+v", actor)
	}
	if rec.State != "ISSUED_ACTIVE" {
		t.Fatalf("unexpected state %s", rec.State)
	}
	// Outside allowlist denied.
	if _, _, err := svc.VerifyToken(ctx, created.Plaintext, "203.0.113.9"); !errors.Is(err, ErrTokenCIDRDenied) {
		t.Fatalf("expected ErrTokenCIDRDenied, got %v", err)
	}
	// vk_tp_* rejected on the control-plane token verifier (AUTH-07).
	if _, _, err := svc.VerifyToken(ctx, "vk_tp_whatever", "198.51.100.44"); !errors.Is(err, ErrInvalidCredentialPlane) {
		t.Fatalf("expected ErrInvalidCredentialPlane, got %v", err)
	}

	// Rotation: predecessor stays valid during grace, new token works.
	rotated, err := svc.RotateToken(ctx, ownerActor, created.Record.ID, 10*60*1000, 0)
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if _, _, err := svc.VerifyToken(ctx, created.Plaintext, "198.51.100.44"); err != nil {
		t.Fatalf("grace predecessor should verify: %v", err)
	}
	if _, _, err := svc.VerifyToken(ctx, rotated.Plaintext, "198.51.100.44"); err != nil {
		t.Fatalf("rotated token should verify: %v", err)
	}

	// Revoke: irreversible + witness recording (fresh service w/ journal).
	if _, err := svc.RevokeToken(ctx, ownerActor, rotated.Record.ID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, _, err := svc.VerifyToken(ctx, rotated.Plaintext, "198.51.100.44"); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked after revoke, got %v", err)
	}
	// Predecessor (still in grace window) unaffected by successor revoke.
	if _, _, err := svc.VerifyToken(ctx, created.Plaintext, "198.51.100.44"); err != nil {
		t.Fatalf("grace predecessor after successor revoke: %v", err)
	}
}

func TestTokenRevokeRecordsWitnessAndSAKFlow(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openAuthTestDB(t, fk)
	journal := &fakeJournal{}
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	sink := &recordingAuditSink{}
	ctx := context.Background()
	svc, err := NewLocalService(ServiceConfig{
		DB: st.RawDB(), NowMs: func() int64 { return fk.Now().UTC().UnixMilli() },
		Argon2:    Argon2Params{Time: 1, MemoryKiB: 1024, Threads: 1, KeyLen: 32},
		AuditSink: sink, LoginHMACKey: testLoginHMACKey,
		WitnessJournal: journal,
		WitnessSigner:  &tombstone.Signer{KeyID: "test-key-1", PrivateKey: priv},
	})
	if err != nil {
		t.Fatalf("NewLocalService: %v", err)
	}
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "tok-org", DisplayName: "Tok Org"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	// Service principal (SAK owner) + operator actor.
	saPrincipal, err := svc.CreatePrincipal(ctx, CreatePrincipalParams{
		OrgID: &org.ID, Kind: PrincipalKindAdminServiceToken, EmailOrSub: "ci-runner",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal service: %v", err)
	}
	if _, err := svc.BindRole(ctx, BindRoleParams{
		OrgID: &org.ID, PrincipalID: saPrincipal.ID, ScopeType: rbac.ScopeOrg, ScopeID: org.ID, RoleName: rbac.RoleDeveloper,
	}); err != nil {
		t.Fatalf("BindRole service: %v", err)
	}
	opActor := &rbac.Actor{
		PrincipalID: "prc_operator", CredentialPlane: rbac.CredentialPlaneAdminSession,
		Bindings: []rbac.RoleBinding{{PrincipalID: "prc_operator", ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	}
	created, err := svc.CreateToken(ctx, CreateTokenParams{
		Actor: opActor, OwnerPrincipalID: saPrincipal.ID, Kind: TokenKindSAK, Name: "ci",
		ScopedRoles: []string{rbac.RoleDeveloper},
	})
	if err != nil {
		t.Fatalf("CreateToken SAK: %v", err)
	}
	actor, _, err := svc.VerifyToken(ctx, created.Plaintext, "198.51.100.1")
	if err != nil {
		t.Fatalf("VerifyToken SAK: %v", err)
	}
	if actor.PrincipalID != saPrincipal.ID || len(actor.Bindings) != 1 {
		t.Fatalf("unexpected SAK actor: %+v", actor)
	}
	if _, err := svc.RevokeToken(ctx, opActor, created.Record.ID); err != nil {
		t.Fatalf("RevokeToken SAK: %v", err)
	}
	entries, err := journal.Entries(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 witness entry, got %v entries=%d", err, len(entries))
	}
	if entries[0].Kind != tombstone.KindCredentialRevoked {
		t.Fatalf("expected CREDENTIAL_REVOKED, got %s", entries[0].Kind)
	}
}

func TestHierarchyDepthCycleAndMemberLifecycle(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	svc, _, orgID, prcID := newMFAService(t, fk)
	ctx := context.Background()

	ent, err := svc.CreateEnterprise(ctx, "acme-group", "Acme Group", "EU")
	if err != nil {
		t.Fatalf("CreateEnterprise: %v", err)
	}
	if err := svc.LinkOrganizationEnterprise(ctx, orgID, &ent.ID); err != nil {
		t.Fatalf("LinkOrganizationEnterprise: %v", err)
	}
	if err := svc.DeleteEnterprise(ctx, ent.ID); !errors.Is(err, ErrOrgResourceInUse) {
		t.Fatalf("expected ErrOrgResourceInUse deleting linked enterprise, got %v", err)
	}

	root, err := svc.CreateOrgUnit(ctx, orgID, nil, "cards", "Cards")
	if err != nil {
		t.Fatalf("CreateOrgUnit root: %v", err)
	}
	child, err := svc.CreateOrgUnit(ctx, orgID, &root.ID, "fraud", "Fraud")
	if err != nil {
		t.Fatalf("CreateOrgUnit child: %v", err)
	}
	if child.Depth != 2 || child.MaterializedPath != "cards/fraud" {
		t.Fatalf("bad child: %+v", child)
	}
	// Cycle: reparent root under its own child.
	childIDPtr := &child.ID
	if _, err := svc.UpdateOrgUnit(ctx, orgID, root.ID, nil, nil, &childIDPtr, nil); !errors.Is(err, ErrHierarchyCycle) {
		t.Fatalf("expected ErrHierarchyCycle, got %v", err)
	}
	// Depth: build chain to depth 6 then fail at 7.
	parent := child
	for d := 3; d <= 6; d++ {
		next, err := svc.CreateOrgUnit(ctx, orgID, &parent.ID, "lvl"+string(rune('0'+d)), "Level")
		if err != nil {
			t.Fatalf("CreateOrgUnit depth %d: %v", d, err)
		}
		parent = next
	}
	slug7 := "too-deep"
	if _, err := svc.CreateOrgUnit(ctx, orgID, &parent.ID, slug7, "Too deep"); !errors.Is(err, ErrMaxHierarchyDepth) {
		t.Fatalf("expected ErrMaxHierarchyDepth, got %v", err)
	}
	// Delete parent with children fenced.
	if err := svc.DeleteOrgUnit(ctx, orgID, root.ID); !errors.Is(err, ErrOrgResourceInUse) {
		t.Fatalf("expected ErrOrgResourceInUse, got %v", err)
	}

	// Last-owner protection: prcID is the sole ORG_OWNER from newMFAService.
	if err := svc.DeleteMember(ctx, orgID, prcID); !errors.Is(err, ErrLastOrgOwnerProtected) {
		t.Fatalf("expected ErrLastOrgOwnerProtected, got %v", err)
	}
	// Add second owner, then suspend/delete becomes allowed.
	second, err := svc.CreatePrincipal(ctx, CreatePrincipalParams{
		OrgID: &orgID, Kind: PrincipalKindHumanLocal, EmailOrSub: "second@example.test", Password: "second-password-123",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal second: %v", err)
	}
	if _, err := svc.BindRole(ctx, BindRoleParams{
		OrgID: &orgID, PrincipalID: second.ID, ScopeType: rbac.ScopeOrg, ScopeID: orgID, RoleName: rbac.RoleOrgOwner,
	}); err != nil {
		t.Fatalf("BindRole second: %v", err)
	}
	if err := svc.SuspendMember(ctx, orgID, second.ID); err != nil {
		t.Fatalf("SuspendMember: %v", err)
	}
	if _, _, err := svc.LoginForOrg(ctx, "198.51.100.9", orgID, "second@example.test", "second-password-123"); err == nil {
		t.Fatalf("suspended member login must fail")
	}
	if err := svc.DeleteMember(ctx, orgID, second.ID); err != nil {
		t.Fatalf("DeleteMember after second owner exists: %v", err)
	}
}
