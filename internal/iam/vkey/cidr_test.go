// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vkey

import (
	"context"
	"crypto/ed25519"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
)

type fakeWitnessJournal struct {
	mu      sync.Mutex
	entries []tombstone.Entry
}

func (j *fakeWitnessJournal) Entries(_ context.Context) ([]tombstone.Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]tombstone.Entry(nil), j.entries...), nil
}

func (j *fakeWitnessJournal) Append(_ context.Context, e tombstone.Entry) error {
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

// FEAT-067 / PG-012: explicit plane selection is mandatory at create.
func TestPlanesRequiredAtCreate(t *testing.T) {
	t.Parallel()
	h := newVKeyTestHarness(t)
	ctx := context.Background()
	if _, err := h.svc.Create(ctx, CreateParams{
		OrgID: h.orgAID, ProjectID: h.projAID, EnvID: h.envStg, Name: "no-planes",
	}); !errors.Is(err, ErrAllowedPlanesRequired) {
		t.Fatalf("expected ErrAllowedPlanesRequired, got %v", err)
	}
}

// FEAT-067: CIDR allowlist + attribution tags persist and patch.
func TestCIDRAndAttributionTagsRoundTrip(t *testing.T) {
	t.Parallel()
	h := newVKeyTestHarness(t)
	ctx := context.Background()
	created, err := h.svc.Create(ctx, CreateParams{
		OrgID: h.orgAID, ProjectID: h.projAID, EnvID: h.envStg, Name: "cidr-key",
		AllowedPlanes:   "PROVIDER",
		CIDRAllowlist:   []string{"198.51.100.0/24", "2001:db8::/32"},
		AttributionTags: map[string]string{"team": "payments", "env": "staging"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(created.Summary.CIDRAllowlist) != 2 || created.Summary.AttributionTags["team"] != "payments" {
		t.Fatalf("bad created summary: %+v", created.Summary)
	}
	got, err := h.svc.Get(ctx, h.orgAID, created.Summary.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(got.CIDRAllowlist) != 2 || got.AttributionTags["env"] != "staging" {
		t.Fatalf("bad fetched summary: %+v", got)
	}
	if !IPAllowedByCIDRs("198.51.100.7", got.CIDRAllowlist) {
		t.Fatalf("expected in-CIDR allow")
	}
	if IPAllowedByCIDRs("203.0.113.7", got.CIDRAllowlist) {
		t.Fatalf("expected out-of-CIDR deny")
	}
	// Invalid CIDR rejected fail-closed.
	if _, err := h.svc.Create(ctx, CreateParams{
		OrgID: h.orgAID, ProjectID: h.projAID, EnvID: h.envStg, Name: "bad-cidr",
		AllowedPlanes: "PROVIDER", CIDRAllowlist: []string{"10.0.0.0/33"},
	}); err == nil {
		t.Fatalf("expected invalid CIDR rejection")
	}
	// PATCH updates both fields under optimistic locking.
	updated, err := h.svc.Update(ctx, UpdateParams{
		OrgID: h.orgAID, KeyID: created.Summary.ID, ExpectedVersion: created.Summary.Version,
		HasCIDRAllowlist: true, CIDRAllowlist: []string{"203.0.113.0/24"},
		HasAttributionTags: true, AttributionTags: map[string]string{"team": "risk"},
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(updated.CIDRAllowlist) != 1 || updated.CIDRAllowlist[0] != "203.0.113.0/24" || updated.AttributionTags["team"] != "risk" {
		t.Fatalf("bad updated summary: %+v", updated)
	}
	// Snapshot view carries the allowlist (data-plane enforcement surface).
	view, ok := h.mgr.Current().LookupVirtualKeyByID(created.Summary.ID)
	if !ok {
		t.Fatalf("snapshot view missing")
	}
	if !view.CIDRAllows("203.0.113.9") || view.CIDRAllows("198.51.100.9") {
		t.Fatalf("snapshot CIDRAllows wrong for %+v", view.CIDRAllowlist)
	}
}

// PG-002: elapsed keys project EXPIRED at read; reaper persists convergence.
func TestExpiredProjectionAndReaper(t *testing.T) {
	t.Parallel()
	h := newVKeyTestHarness(t)
	ctx := context.Background()
	expMs := h.fk.Now().UTC().UnixMilli() + 60_000
	created, err := h.svc.Create(ctx, CreateParams{
		OrgID: h.orgAID, ProjectID: h.projAID, EnvID: h.envStg, Name: "short-lived",
		AllowedPlanes: "PROVIDER", ExpiresAtMs: &expMs,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h.fk.Advance(2 * time.Minute)
	got, err := h.svc.Get(ctx, h.orgAID, created.Summary.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.State != snapshot.KeyStateExpired {
		t.Fatalf("expected read-time EXPIRED projection, got %s", got.State)
	}
	n, err := h.svc.ReapExpiredKeys(ctx, h.orgAID)
	if err != nil {
		t.Fatalf("ReapExpiredKeys: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected reaper to converge 1 key, got %d", n)
	}
}

// FEAT-067 / LC-04: revocation records a CREDENTIAL_REVOKED witness entry.
func TestRevokeRecordsWitness(t *testing.T) {
	t.Parallel()
	h := newVKeyTestHarness(t)
	ctx := context.Background()
	journal := &fakeWitnessJournal{}
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	svc, err := NewService(ServiceConfig{
		DB: h.st.RawDB(), NowMs: func() int64 { return h.fk.Now().UTC().UnixMilli() },
		Snapshots: h.mgr, AuditSink: &syncedAuditRecorder{},
		WitnessJournal: journal,
		WitnessSigner:  &tombstone.Signer{KeyID: "test-key-1", PrivateKey: priv},
	})
	if err != nil {
		t.Fatalf("NewService witness: %v", err)
	}
	created, err := svc.Create(ctx, CreateParams{
		OrgID: h.orgAID, ProjectID: h.projAID, EnvID: h.envStg, Name: "witnessed",
		AllowedPlanes: "PROVIDER",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := svc.Revoke(ctx, RevokeParams{
		OrgID: h.orgAID, KeyID: created.Summary.ID, ExpectedVersion: created.Summary.Version,
		Mode: RevokeModeStandard, ActorID: "tester",
	}); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	entries, err := journal.Entries(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 witness entry, got err=%v n=%d", err, len(entries))
	}
	if entries[0].Kind != tombstone.KindCredentialRevoked {
		t.Fatalf("expected CREDENTIAL_REVOKED, got %s", entries[0].Kind)
	}
}
