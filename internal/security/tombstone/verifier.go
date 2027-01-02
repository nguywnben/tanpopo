// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tombstone

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"strings"
)

// Verifier enforces the six fail-closed CheckServingReady invariants
// (ADR-CAND-27 §4.2) over a Journal + TipAnchorPort pair and replays any
// crash-window entries (applied+1..head) idempotently before readiness.
type Verifier struct {
	Journal    Journal
	Anchor     TipAnchorPort
	InstanceID string
	// GenesisKeys pins genesis signer pubkeys by key ID (provisioned out
	// of band, mirroring the SQL genesis pin). Journal entries can never
	// extend this set; rotation/recovery lineage derives from it.
	GenesisKeys map[string]ed25519.PublicKey
	// AppliedSeq reports the DB-side applied watermark
	// (tombstone_witness_entries APPLIED_AND_SYNCED max). Nil means 0.
	AppliedSeq func(ctx context.Context) (int64, error)
	// Replay idempotently applies one journal entry past the watermark
	// (finalize sync). Required whenever head > applied.
	Replay func(ctx context.Context, e Entry) error
	// NowMs supplies occurrence timestamps for Publish. Nil uses wall clock.
	NowMs func() int64
}

func (v *Verifier) nowMs() int64 {
	if v.NowMs != nil {
		return v.NowMs()
	}
	return DefaultNowMs()
}

func (v *Verifier) appliedSeq(ctx context.Context) (int64, error) {
	if v.AppliedSeq == nil {
		return 0, nil
	}
	return v.AppliedSeq(ctx)
}

// Publish appends the next journal entry (Step 2 of the 3-step witness
// commit): seq = head+1, prev = head hash (genesis zeros at seq 1),
// signer + optional new-key PoP + quorum cosignatures over the core bytes,
// then advances the tip anchor to the new entry. Rotation and recovery
// kinds require payload new_ed25519_key_id/new_ed25519_pubkey_b64.
func (v *Verifier) Publish(ctx context.Context, kind EntryKind, payload map[string]any, signer Signer, pop *Signer, quorum []Signer) (Entry, error) {
	if v.Journal == nil {
		return Entry{}, fmt.Errorf("%w: witness journal port is not configured", ErrInvalidWitnessSignature)
	}
	if !validKind(kind) {
		return Entry{}, fmt.Errorf("%w: unknown witness kind %q", ErrInvalidWitnessSignature, kind)
	}
	if len(signer.PrivateKey) != ed25519.PrivateKeySize || strings.TrimSpace(signer.KeyID) == "" {
		return Entry{}, fmt.Errorf("%w: witness signer requires key id and private key", ErrInvalidWitnessSignature)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	if kind == KindWitnessKeyRotated || kind == KindWitnessKeyEmergencyRecovery {
		if payloadString(payload, "new_ed25519_key_id") == "" || payloadString(payload, "new_ed25519_pubkey_b64") == "" {
			return Entry{}, fmt.Errorf("%w: %s payload requires new_ed25519_key_id and new_ed25519_pubkey_b64", ErrInvalidWitnessSignature, kind)
		}
		if pop == nil || len(pop.PrivateKey) != ed25519.PrivateKeySize {
			return Entry{}, fmt.Errorf("%w: %s requires a new-key proof-of-possession signer", ErrInvalidWitnessSignature, kind)
		}
	}
	entries, err := v.Journal.Entries(ctx)
	if err != nil {
		return Entry{}, fmt.Errorf("read witness journal: %w", err)
	}
	SortEntries(entries)
	var headSeq, lastOccurred int64
	prevSHA := GenesisPrevSHA256
	instanceID := v.InstanceID
	for _, e := range entries {
		if e.Seq > headSeq {
			headSeq = e.Seq
			prevSHA = e.EntrySHA256
			lastOccurred = e.OccurredAtMs
		}
		if headSeq == e.Seq && instanceID == "" {
			instanceID = e.InstanceID
		}
	}
	if instanceID == "" {
		return Entry{}, fmt.Errorf("%w: witness instance id is not configured", ErrInvalidWitnessSignature)
	}
	occurred := v.nowMs()
	if headSeq > 0 && occurred < lastOccurred {
		occurred = lastOccurred
	}
	e := Entry{
		Seq:             headSeq + 1,
		Kind:            kind,
		InstanceID:      instanceID,
		OccurredAtMs:    occurred,
		Payload:         payload,
		SignerKeyID:     signer.KeyID,
		PrevEntrySHA256: prevSHA,
	}
	// Cosigner identities are part of the signed core, so they must be
	// populated (pubkey-only) before any signature is computed.
	for _, q := range quorum {
		if len(q.PrivateKey) != ed25519.PrivateKeySize {
			return Entry{}, fmt.Errorf("%w: quorum cosigner %q has no private key", ErrInvalidWitnessSignature, q.KeyID)
		}
		pub := q.PrivateKey.Public().(ed25519.PublicKey)
		e.Cosigners = append(e.Cosigners, Cosignature{KeyID: q.KeyID, PubKeyB64: encodePub(pub)})
	}
	core, err := SigningBytes(e)
	if err != nil {
		return Entry{}, fmt.Errorf("canonicalize witness entry: %w", err)
	}
	e.SignatureB64 = signB64(signer.PrivateKey, core)
	if pop != nil {
		e.NewKeyPoPSigB64 = signB64(pop.PrivateKey, core)
	}
	for i, q := range quorum {
		e.Cosigners[i].SigB64 = signB64(q.PrivateKey, core)
	}
	sha, err := ComputeEntrySHA256(e)
	if err != nil {
		return Entry{}, fmt.Errorf("hash witness entry: %w", err)
	}
	e.EntrySHA256 = sha
	if err := v.Journal.Append(ctx, e); err != nil {
		return Entry{}, fmt.Errorf("append witness journal: %w", err)
	}
	if v.Anchor != nil {
		if err := v.Anchor.Advance(ctx, e.Seq, e.EntrySHA256); err != nil {
			return e, fmt.Errorf("advance witness tip anchor: %w", err)
		}
	}
	return e, nil
}

func validKind(kind EntryKind) bool {
	switch kind {
	case KindGenesisAnchor, KindCredentialRevoked, KindProjectCryptoShredded, KindSubjectSaltErased, KindMasterKEKRetired, KindWitnessKeyRotated, KindOrgCryptoShredded, KindWitnessKeyEmergencyRecovery:
		return true
	}
	return false
}

func encodePub(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString([]byte(pub))
}

// VerifyResult summarizes a successful VerifyAndReplay.
type VerifyResult struct {
	ActiveKeyID  string
	HeadSeq      int64
	AppliedSeq   int64
	ReplayedSeqs []int64
}

// CheckServingReady runs VerifyAndReplay and reports only the error: the
// /readyz gate. Any invariant failure fails closed (503 upstream).
func (v *Verifier) CheckServingReady(ctx context.Context) error {
	_, err := v.VerifyAndReplay(ctx)
	return err
}

// VerifyAndReplay enforces, in order: (1) freshness-anchor presence,
// (2) anti-rollback high-water mark + anchor hash, (3) gap-free contiguity
// 1..head, (4) hash-chain fork freedom, (5) Ed25519 key lineage
// (genesis pin, co-signed rotation, quorum recovery), then (6) idempotent
// replay of applied+1..head.
func (v *Verifier) VerifyAndReplay(ctx context.Context) (VerifyResult, error) {
	if v.Journal == nil {
		return VerifyResult{}, fmt.Errorf("%w: witness journal port is not configured", ErrMissingWitnessFreshnessAnchor)
	}
	entries, err := v.Journal.Entries(ctx)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("read witness journal: %w", err)
	}
	SortEntries(entries)
	applied, err := v.appliedSeq(ctx)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("read witness applied watermark: %w", err)
	}
	var anchor *Anchor
	if v.Anchor != nil {
		anchor, err = v.Anchor.Load(ctx)
		if err != nil {
			return VerifyResult{}, fmt.Errorf("load witness tip anchor: %w", err)
		}
	}
	// Invariant 1: missing anchor (no silent seq=0 downgrade on a
	// non-genesis instance). A truly fresh instance (empty journal,
	// nothing applied) is the only anchorless-ready state.
	if anchor == nil {
		if len(entries) > 0 || applied > 0 {
			return VerifyResult{}, ErrMissingWitnessFreshnessAnchor
		}
		return VerifyResult{AppliedSeq: applied}, nil
	}
	var headSeq int64
	for _, e := range entries {
		if e.Seq > headSeq {
			headSeq = e.Seq
		}
	}
	// Invariant 2: journal head must reach both the anchor watermark and
	// the DB applied watermark (valid-but-stale prefix rejection).
	if headSeq < anchor.MinRequiredSeq || headSeq < applied {
		return VerifyResult{}, fmt.Errorf("%w: journal head %d below anchor %d / applied %d",
			ErrWitnessTruncatedBelowFreshnessAnchor, headSeq, anchor.MinRequiredSeq, applied)
	}
	bySeq := make(map[int64]Entry, len(entries))
	for _, e := range entries {
		if _, dup := bySeq[e.Seq]; dup {
			return VerifyResult{}, fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, e.Seq)
		}
		bySeq[e.Seq] = e
	}
	if anchorEntry, ok := bySeq[anchor.MinRequiredSeq]; ok && anchorEntry.EntrySHA256 != anchor.HeadSHA256 {
		return VerifyResult{}, fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, anchor.MinRequiredSeq)
	}
	// Invariant 3: contiguity 1..head with no gaps or duplicates.
	for i := range entries {
		want := int64(i + 1)
		if entries[i].Seq != want {
			return VerifyResult{}, fmt.Errorf("%w: want %d got %d", ErrWitnessSequenceGap, want, entries[i].Seq)
		}
	}
	// Invariants 4+5: hash chain, instance/monotonicity, and key lineage.
	activeKeyID, err := v.verifyChainAndLineage(entries)
	if err != nil {
		return VerifyResult{}, err
	}
	// Invariant 6: replay the crash window before readiness.
	result := VerifyResult{ActiveKeyID: activeKeyID, HeadSeq: headSeq, AppliedSeq: applied}
	for seq := applied + 1; seq <= headSeq; seq++ {
		if v.Replay == nil {
			return VerifyResult{}, fmt.Errorf("%w: seq %d unreplayed and no replay hook configured", ErrWitnessReplayIncomplete, seq)
		}
		if err := v.Replay(ctx, bySeq[seq]); err != nil {
			return VerifyResult{}, fmt.Errorf("%w: replay seq %d: %w", ErrWitnessReplayIncomplete, seq, err)
		}
		result.ReplayedSeqs = append(result.ReplayedSeqs, seq)
	}
	if len(result.ReplayedSeqs) > 0 {
		nowApplied, err := v.appliedSeq(ctx)
		if err != nil {
			return VerifyResult{}, fmt.Errorf("re-read witness applied watermark: %w", err)
		}
		if nowApplied != headSeq {
			return VerifyResult{}, fmt.Errorf("%w: applied %d after replay, want head %d", ErrWitnessReplayIncomplete, nowApplied, headSeq)
		}
		result.AppliedSeq = nowApplied
	}
	return result, nil
}

func (v *Verifier) verifyChainAndLineage(entries []Entry) (string, error) {
	var activeKeyID string
	var activePub ed25519.PublicKey
	var quorumPubs map[string]struct{}
	var instanceID string
	for i, e := range entries {
		seq := e.Seq
		// Hash-chain fork freedom.
		wantPrev := GenesisPrevSHA256
		if i > 0 {
			wantPrev = entries[i-1].EntrySHA256
		}
		if e.PrevEntrySHA256 != wantPrev {
			return "", fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, seq)
		}
		if computed, err := ComputeEntrySHA256(e); err != nil || computed != e.EntrySHA256 {
			return "", fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, seq)
		}
		if i == 0 {
			instanceID = e.InstanceID
		} else {
			if e.InstanceID != instanceID {
				return "", fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, seq)
			}
			if e.OccurredAtMs < entries[i-1].OccurredAtMs {
				return "", fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, seq)
			}
		}
		core, err := SigningBytes(e)
		if err != nil {
			return "", fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, seq)
		}
		if seq == 1 {
			if e.Kind != KindGenesisAnchor {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			pinnedPub, ok := v.GenesisKeys[e.SignerKeyID]
			if !ok || !verifyB64(pinnedPub, core, e.SignatureB64) {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			if declared := payloadString(e.Payload, "ed25519_pubkey_b64"); declared != "" && declared != encodePub(pinnedPub) {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			quorum, qerr := genesisQuorumPubs(e.Payload, encodePub(pinnedPub))
			if qerr != nil {
				return "", fmt.Errorf("%w at seq %d: %v", ErrInvalidWitnessSignature, seq, qerr)
			}
			quorumPubs = quorum
			activeKeyID = e.SignerKeyID
			activePub = pinnedPub
			continue
		}
		if e.Kind == KindGenesisAnchor {
			return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
		}
		switch e.Kind {
		case KindWitnessKeyRotated:
			newID, newPub, err := rotationPayload(e, seq)
			if err != nil {
				return "", err
			}
			if e.SignerKeyID != activeKeyID || newID == activeKeyID {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			if !verifyB64(activePub, core, e.SignatureB64) || !verifyB64(newPub, core, e.NewKeyPoPSigB64) {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			activeKeyID, activePub = newID, newPub
		case KindWitnessKeyEmergencyRecovery:
			newID, newPub, err := rotationPayload(e, seq)
			if err != nil {
				return "", err
			}
			if e.SignerKeyID != newID {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			if !verifyB64(newPub, core, e.SignatureB64) || !verifyB64(newPub, core, e.NewKeyPoPSigB64) {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			if err := verifyQuorumCosigners(e, core, quorumPubs, seq); err != nil {
				return "", err
			}
			activeKeyID, activePub = newID, newPub
		default:
			if e.SignerKeyID != activeKeyID || e.NewKeyPoPSigB64 != "" {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
			if !verifyB64(activePub, core, e.SignatureB64) {
				return "", fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
			}
		}
	}
	return activeKeyID, nil
}

func rotationPayload(e Entry, seq int64) (string, ed25519.PublicKey, error) {
	newID := payloadString(e.Payload, "new_ed25519_key_id")
	newPubB64 := payloadString(e.Payload, "new_ed25519_pubkey_b64")
	if newID == "" || newPubB64 == "" || e.NewKeyPoPSigB64 == "" {
		return "", nil, fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
	}
	pub, err := decodePubB64(newPubB64)
	if err != nil {
		return "", nil, fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
	}
	return newID, pub, nil
}

func verifyQuorumCosigners(e Entry, core []byte, quorumPubs map[string]struct{}, seq int64) error {
	seen := make(map[string]struct{})
	valid := 0
	for _, c := range e.Cosigners {
		if _, ok := quorumPubs[c.PubKeyB64]; !ok {
			return fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
		}
		if _, dup := seen[c.PubKeyB64]; dup {
			continue
		}
		seen[c.PubKeyB64] = struct{}{}
		pub, err := decodePubB64(c.PubKeyB64)
		if err != nil || !verifyB64(pub, core, c.SigB64) {
			return fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
		}
		valid++
	}
	if valid < 2 {
		return fmt.Errorf("%w at seq %d", ErrInvalidWitnessSignature, seq)
	}
	return nil
}

// genesisQuorumPubs validates the genesis recovery quorum set exactly as
// the SQL trigger does: 2..8 strictly ascending (bytewise) base64 pubkeys,
// disjoint from the genesis signer pubkey.
func genesisQuorumPubs(payload map[string]any, signerPubB64 string) (map[string]struct{}, error) {
	raw, ok := payload["root_recovery_quorum_pubkeys"].([]any)
	if !ok || len(raw) < 2 || len(raw) > 8 {
		return nil, fmt.Errorf("root_recovery_quorum_pubkeys must hold 2..8 keys")
	}
	set := make(map[string]struct{}, len(raw))
	prev := ""
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("quorum pubkey is not a string")
		}
		if _, err := decodePubB64(s); err != nil {
			return nil, err
		}
		if s <= prev {
			return nil, fmt.Errorf("quorum pubkeys must be strictly ascending")
		}
		if s == signerPubB64 {
			return nil, fmt.Errorf("quorum pubkey duplicates genesis signer key")
		}
		prev = s
		set[s] = struct{}{}
	}
	return set, nil
}
