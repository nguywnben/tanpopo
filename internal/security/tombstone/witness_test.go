// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tombstone

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

func seedKey(seed byte) ed25519.PrivateKey {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = seed
	}
	return ed25519.NewKeyFromSeed(s)
}

func pubB64(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
}

type testRig struct {
	v        *Verifier
	journal  *MemoryJournal
	anchor   *MemoryAnchor
	applied  int64
	replayed []int64
	witV1    ed25519.PrivateKey
	witV2    ed25519.PrivateKey
	witV3    ed25519.PrivateKey
	quorum   []ed25519.PrivateKey
	now      int64
}

func newTestRig(t *testing.T) *testRig {
	t.Helper()
	rig := &testRig{
		journal: NewMemoryJournal(),
		anchor:  NewMemoryAnchor(),
		witV1:   seedKey(0x11),
		witV2:   seedKey(0x22),
		witV3:   seedKey(0x33),
		quorum:  []ed25519.PrivateKey{seedKey(0xa1), seedKey(0xa2), seedKey(0xa3)},
		now:     1_700_000_000_000,
	}
	genesisPubs := map[string]ed25519.PublicKey{"wit_v1": rig.witV1.Public().(ed25519.PublicKey)}
	rig.v = &Verifier{
		Journal:     rig.journal,
		Anchor:      rig.anchor,
		InstanceID:  "inst_test_01",
		GenesisKeys: genesisPubs,
		AppliedSeq: func(context.Context) (int64, error) {
			return rig.applied, nil
		},
		Replay: func(_ context.Context, e Entry) error {
			rig.replayed = append(rig.replayed, e.Seq)
			rig.applied = e.Seq
			return nil
		},
		NowMs: func() int64 {
			rig.now += 1000
			return rig.now
		},
	}
	return rig
}

func (r *testRig) genesisPayload() map[string]any {
	pubs := make([]any, 0, len(r.quorum))
	for _, q := range r.quorum {
		pubs = append(pubs, pubB64(q))
	}
	// CTV-WIT-14 quorum sets are strictly ascending; sort for cleanliness.
	// (Base64 strings sort bytewise here by construction in seed order is
	// not guaranteed, so sort explicitly.)
	for i := 0; i < len(pubs); i++ {
		for j := i + 1; j < len(pubs); j++ {
			if pubs[j].(string) < pubs[i].(string) {
				pubs[i], pubs[j] = pubs[j], pubs[i]
			}
		}
	}
	return map[string]any{
		"ed25519_key_id":               "wit_v1",
		"ed25519_pubkey_b64":           pubB64(r.witV1),
		"root_recovery_quorum_pubkeys": pubs,
	}
}

func (r *testRig) publishGenesis(t *testing.T) Entry {
	t.Helper()
	e, err := r.v.Publish(context.Background(), KindGenesisAnchor, r.genesisPayload(), Signer{KeyID: "wit_v1", PrivateKey: r.witV1}, nil, nil)
	if err != nil {
		t.Fatalf("publish genesis: %v", err)
	}
	return e
}

func (r *testRig) publish(t *testing.T, kind EntryKind, payload map[string]any, signer Signer) Entry {
	t.Helper()
	e, err := r.v.Publish(context.Background(), kind, payload, signer, nil, nil)
	if err != nil {
		t.Fatalf("publish %s: %v", kind, err)
	}
	return e
}

func tenantPayload() map[string]any { return map[string]any{} }

// CTV-WIT-01: valid-but-stale prefix (1..3) rejected when anchor requires 4.
func TestCTV_WIT01_StalePrefixRejected(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	last := rig.publish(t, KindProjectCryptoShredded, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.applied = 3
	if err := rig.anchor.Advance(ctx, 4, last.EntrySHA256); err != nil {
		t.Fatal(err)
	}
	err := rig.v.CheckServingReady(ctx)
	if err == nil || !strings.Contains(err.Error(), "ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR") {
		t.Fatalf("CTV-WIT-01 err = %v", err)
	}
}

// CTV-WIT-02: missing freshness anchor on non-genesis instance rejected.
func TestCTV_WIT02_MissingAnchorRejected(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.publish(t, KindProjectCryptoShredded, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.publish(t, KindSubjectSaltErased, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.applied = 4
	rig.anchor.a = nil // freshness anchor file lost/deleted (CTV-WIT-02 input: tip_anchor=null)
	err := rig.v.CheckServingReady(ctx)
	if err == nil || !strings.Contains(err.Error(), "ERR_MISSING_WITNESS_FRESHNESS_ANCHOR") {
		t.Fatalf("CTV-WIT-02 err = %v", err)
	}
	// Fresh genesis instance (no journal, nothing applied) is ready.
	fresh := newTestRig(t)
	if err := fresh.v.CheckServingReady(ctx); err != nil {
		t.Fatalf("fresh instance must be ready: %v", err)
	}
}

// CTV-WIT-03: mid-journal deletion (1,3,4 missing 2) rejected as gap.
func TestCTV_WIT03_SequenceGapRejected(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.publish(t, KindProjectCryptoShredded, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	e4 := rig.publish(t, KindSubjectSaltErased, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.applied = 1
	if err := rig.anchor.Advance(ctx, 4, e4.EntrySHA256); err != nil {
		t.Fatal(err)
	}
	// Delete seq 2 from the mirror (object deletion attack).
	rig.journal.entries = append(rig.journal.entries[:1], rig.journal.entries[2:]...)
	err := rig.v.CheckServingReady(ctx)
	if err == nil || !strings.Contains(err.Error(), "ERR_WITNESS_SEQUENCE_GAP: want 2 got 3") {
		t.Fatalf("CTV-WIT-03 err = %v", err)
	}
}

// CTV-WIT-04: split-history fork at seq 2 rejected.
func TestCTV_WIT04_ForkDetected(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	e2 := rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.publish(t, KindProjectCryptoShredded, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.applied = 3
	if err := rig.anchor.Advance(ctx, 3, rig.journal.entries[2].EntrySHA256); err != nil {
		t.Fatal(err)
	}
	// Tamper mirror copy of seq 2 without fixing the hash chain.
	rig.journal.entries[1] = e2
	tampered := rig.journal.entries[1]
	tampered.Payload = map[string]any{"evil": "fork"}
	rig.journal.entries[1] = tampered
	err := rig.v.CheckServingReady(ctx)
	if err == nil || !strings.Contains(err.Error(), "ERR_WITNESS_FORK_DETECTED at seq 2") {
		t.Fatalf("CTV-WIT-04 err = %v", err)
	}
}

// CTV-WIT-05: un-co-signed key switch to attacker key rejected.
func TestCTV_WIT05_UncosignedRotationRejected(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	attacker := seedKey(0xee)
	// Attacker forges seq 3 claiming rotation to itself, signed only by
	// itself (self proof-of-possession, never co-signed by wit_v1).
	forged, err := rig.v.Publish(context.Background(), KindWitnessKeyRotated, map[string]any{
		"new_ed25519_key_id":     "wit_attacker",
		"new_ed25519_pubkey_b64": pubB64(attacker),
	}, Signer{KeyID: "wit_attacker", PrivateKey: attacker}, &Signer{KeyID: "wit_attacker", PrivateKey: attacker}, nil)
	if err != nil {
		t.Fatalf("forge publish unexpectedly succeeded in constructing entry: %v", err)
	}
	_ = forged
	rig.applied = 2
	if err := rig.anchor.Advance(ctx, 3, forged.EntrySHA256); err != nil {
		t.Fatal(err)
	}
	err = rig.v.CheckServingReady(ctx)
	if err == nil || !strings.Contains(err.Error(), "ERR_INVALID_WITNESS_SIGNATURE at seq 3") {
		t.Fatalf("CTV-WIT-05 err = %v", err)
	}
}

// CTV-WIT-06: co-signed rotation + 2-of-3 quorum recovery + crash replay.
func TestCTV_WIT06_RotationQuorumAndReplay(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	s1 := Signer{KeyID: "wit_v1", PrivateKey: rig.witV1}
	rig.publish(t, KindCredentialRevoked, tenantPayload(), s1)     // 2
	rig.publish(t, KindProjectCryptoShredded, tenantPayload(), s1) // 3
	rig.publish(t, KindSubjectSaltErased, tenantPayload(), s1)     // 4
	rig.publish(t, KindMasterKEKRetired, tenantPayload(), s1)      // 5
	// 6: co-signed rotation wit_v1 -> wit_v2 (active PoP required).
	if _, err := rig.v.Publish(ctx, KindWitnessKeyRotated, map[string]any{
		"new_ed25519_key_id":     "wit_v2",
		"new_ed25519_pubkey_b64": pubB64(rig.witV2),
	}, s1, &Signer{KeyID: "wit_v2", PrivateKey: rig.witV2}, nil); err != nil {
		t.Fatalf("publish rotation: %v", err)
	}
	s2 := Signer{KeyID: "wit_v2", PrivateKey: rig.witV2}
	rig.publish(t, KindOrgCryptoShredded, tenantPayload(), s2) // 7 (crashed before DB apply)
	// 8: 2-of-3 quorum emergency recovery wit_v2 -> wit_v3_recovered.
	e8, err := rig.v.Publish(ctx, KindWitnessKeyEmergencyRecovery, map[string]any{
		"new_ed25519_key_id":     "wit_v3_recovered",
		"new_ed25519_pubkey_b64": pubB64(rig.witV3),
	}, Signer{KeyID: "wit_v3_recovered", PrivateKey: rig.witV3},
		&Signer{KeyID: "wit_v3_recovered", PrivateKey: rig.witV3},
		[]Signer{{KeyID: "quorum_1", PrivateKey: rig.quorum[0]}, {KeyID: "quorum_2", PrivateKey: rig.quorum[1]}})
	if err != nil {
		t.Fatalf("publish recovery: %v", err)
	}
	rig.applied = 6
	if err := rig.anchor.Advance(ctx, 8, e8.EntrySHA256); err != nil {
		t.Fatal(err)
	}
	res, err := rig.v.VerifyAndReplay(ctx)
	if err != nil {
		t.Fatalf("CTV-WIT-06 verify: %v", err)
	}
	if len(res.ReplayedSeqs) != 2 || res.ReplayedSeqs[0] != 7 || res.ReplayedSeqs[1] != 8 {
		t.Fatalf("replayed = %v, want [7 8]", res.ReplayedSeqs)
	}
	if res.ActiveKeyID != "wit_v3_recovered" {
		t.Fatalf("active after replay = %q, want wit_v3_recovered", res.ActiveKeyID)
	}
	if err := rig.v.CheckServingReady(ctx); err != nil {
		t.Fatalf("ready after replay: %v", err)
	}
}

// Positive control: fully applied valid journal verifies ready with no replay.
func TestWitness_ValidAppliedJournalReady(t *testing.T) {
	rig := newTestRig(t)
	ctx := context.Background()
	rig.publishGenesis(t)
	last := rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})
	rig.applied = 2
	if err := rig.anchor.Advance(ctx, 2, last.EntrySHA256); err != nil {
		t.Fatal(err)
	}
	if err := rig.v.CheckServingReady(ctx); err != nil {
		t.Fatalf("valid journal not ready: %v", err)
	}
	if len(rig.replayed) != 0 {
		t.Fatalf("unexpected replay %v", rig.replayed)
	}
}

// Anchor monotonicity: Advance must never regress or fork the tip.
func TestAnchor_MonotonicAdvanceRules(t *testing.T) {
	ctx := context.Background()
	a := NewMemoryAnchor()
	if err := a.Advance(ctx, 5, "aaaa"); err != nil {
		t.Fatal(err)
	}
	if err := a.Advance(ctx, 4, "aaaa"); err == nil {
		t.Fatal("anchor regressed seq")
	}
	if err := a.Advance(ctx, 5, "bbbb"); err == nil {
		t.Fatal("anchor forked same seq different hash")
	}
	if err := a.Advance(ctx, 5, "aaaa"); err != nil {
		t.Fatalf("idempotent advance failed: %v", err)
	}
	if err := a.Advance(ctx, 6, "cccc"); err != nil {
		t.Fatal(err)
	}
	got, err := a.Load(ctx)
	if err != nil || got == nil || got.MinRequiredSeq != 6 || got.HeadSHA256 != "cccc" {
		t.Fatalf("load = %+v, %v", got, err)
	}
}

func TestParseGenesisPubkeys(t *testing.T) {
	priv := seedKey(0x11)
	spec := "wit_v1=" + pubB64(priv)
	got, err := ParseGenesisPubkeys(spec)
	if err != nil {
		t.Fatal(err)
	}
	if string(got["wit_v1"]) != string(priv.Public().(ed25519.PublicKey)) {
		t.Fatal("genesis pubkey mismatch")
	}
	if _, err := ParseGenesisPubkeys("wit_v1=not-base64!!"); err == nil {
		t.Fatal("bad pubkey accepted")
	}
	if _, err := ParseGenesisPubkeys("wit_v1"); err == nil {
		t.Fatal("missing = accepted")
	}
	empty, err := ParseGenesisPubkeys("")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty spec = %v %v", empty, err)
	}
}
