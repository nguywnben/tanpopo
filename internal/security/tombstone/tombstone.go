// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package tombstone implements the hardened TombstoneWitnessPort journal
// and WitnessTipAnchorPort anti-rollback verification (ADR-CAND-27,
// TP-IMP-0052): a hash-chained, Ed25519-signed witness journal mirrored
// outside the primary database plus a monotonic tip anchor pinning the
// minimum acceptable sequence. CheckServingReady fails closed on a missing
// anchor, truncated/stale journal, sequence gaps, forks, invalid key
// lineage signatures, or unreplayed crash-window entries, so a restored
// pre-erasure snapshot can never silently resurrect shredded tenants
// (CTV-WIT-01..06). Mode A local-file journals are explicitly
// non-Byzantine (single-disk rollback remains possible); Mode D deployments
// point the same ports at WORM/HSM-backed storage.
package tombstone

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/audit"
)

// EntryKind is one of the eight tombstone witness kinds (ADR-CAND-27,
// mirrored by the tombstone_witness_entries CHECK domain).
type EntryKind string

const (
	KindGenesisAnchor               EntryKind = "WITNESS_GENESIS_ANCHOR"
	KindCredentialRevoked           EntryKind = "CREDENTIAL_REVOKED"
	KindProjectCryptoShredded       EntryKind = "PROJECT_CRYPTO_SHREDDED"
	KindSubjectSaltErased           EntryKind = "SUBJECT_SALT_ERASED"
	KindMasterKEKRetired            EntryKind = "MASTER_KEK_RETIRED"
	KindWitnessKeyRotated           EntryKind = "WITNESS_KEY_ROTATED"
	KindOrgCryptoShredded           EntryKind = "ORG_CRYPTO_SHREDDED"
	KindWitnessKeyEmergencyRecovery EntryKind = "WITNESS_KEY_EMERGENCY_RECOVERY"
)

// GenesisPrevSHA256 is the prev-entry hash of the genesis entry (SQL CHECK).
const GenesisPrevSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"

// Canonical fail-closed error codes (ADR-CAND-27 §4.2 six invariants).
var (
	ErrMissingWitnessFreshnessAnchor        = errors.New("ERR_MISSING_WITNESS_FRESHNESS_ANCHOR")
	ErrWitnessTruncatedBelowFreshnessAnchor = errors.New("ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR")
	ErrWitnessSequenceGap                   = errors.New("ERR_WITNESS_SEQUENCE_GAP")
	ErrWitnessForkDetected                  = errors.New("ERR_WITNESS_FORK_DETECTED")
	ErrInvalidWitnessSignature              = errors.New("ERR_INVALID_WITNESS_SIGNATURE")
	ErrWitnessReplayIncomplete              = errors.New("ERR_WITNESS_REPLAY_INCOMPLETE")
)

// Cosignature is one additional Ed25519 signature over the entry core
// (quorum recovery cosigners; key ID plus the pubkey it claims).
type Cosignature struct {
	KeyID     string
	PubKeyB64 string
	SigB64    string
}

// Entry is one signed witness journal record. EntrySHA256 commits to the
// full record (core + signatures); signatures commit to the core bytes.
type Entry struct {
	Seq             int64
	Kind            EntryKind
	InstanceID      string
	OccurredAtMs    int64
	Payload         map[string]any
	SignerKeyID     string
	SignatureB64    string
	NewKeyPoPSigB64 string
	Cosigners       []Cosignature
	PrevEntrySHA256 string
	EntrySHA256     string
}

// Signer is an Ed25519 signing identity for Publish (signer, new-key PoP,
// or quorum cosigner). Private key material never leaves the caller process.
type Signer struct {
	KeyID      string
	PrivateKey ed25519.PrivateKey
}

// Journal is the TombstoneWitnessPort: the external (out-of-DB) witness
// mirror. Append is conditional-put: seq must be head+1, or an identical
// retry of the head entry (Step-2 idempotency after a crash between the
// external PUT and the anchor advance).
type Journal interface {
	Entries(ctx context.Context) ([]Entry, error)
	Append(ctx context.Context, e Entry) error
}

// Anchor is the WitnessTipAnchorPort freshness pin: the minimum journal
// sequence (and its hash) this instance must be able to present before it
// may serve. Advance is monotonic and fork-proof.
type Anchor struct {
	MinRequiredSeq int64
	HeadSHA256     string
	UpdatedAtMs    int64
}

// TipAnchorPort stores the monotonic freshness anchor.
type TipAnchorPort interface {
	Load(ctx context.Context) (*Anchor, error)
	Advance(ctx context.Context, minRequiredSeq int64, headSHA256 string) error
}

// signingDomain separates witness signatures from every other Ed25519 use.
const signingDomain = "tanpopo:tombstone-witness:v1:"

func coreMap(e Entry) map[string]any {
	cos := make([]any, 0, len(e.Cosigners))
	for _, c := range e.Cosigners {
		cos = append(cos, map[string]any{"key_id": c.KeyID, "pubkey_b64": c.PubKeyB64})
	}
	payload := e.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return map[string]any{
		"seq":               e.Seq,
		"kind":              string(e.Kind),
		"instance_id":       e.InstanceID,
		"occurred_at_ms":    e.OccurredAtMs,
		"payload":           payload,
		"signer_key_id":     e.SignerKeyID,
		"prev_entry_sha256": e.PrevEntrySHA256,
		"cosigners":         cos,
	}
}

func fullMap(e Entry) map[string]any {
	m := coreMap(e)
	cos := make([]any, 0, len(e.Cosigners))
	for _, c := range e.Cosigners {
		cos = append(cos, map[string]any{"key_id": c.KeyID, "pubkey_b64": c.PubKeyB64, "sig_b64": c.SigB64})
	}
	m["cosigners"] = cos
	m["signature_b64"] = e.SignatureB64
	m["new_key_pop_sig_b64"] = e.NewKeyPoPSigB64
	return m
}

func canonicalBytes(m map[string]any) ([]byte, error) {
	return audit.CanonicalizeValue(m)
}

// SigningBytes returns the domain-separated canonical core bytes every
// witness signature commits to.
func SigningBytes(e Entry) ([]byte, error) {
	b, err := canonicalBytes(coreMap(e))
	if err != nil {
		return nil, err
	}
	return append([]byte(signingDomain), b...), nil
}

// ComputeEntrySHA256 recomputes the full-record commitment.
func ComputeEntrySHA256(e Entry) (string, error) {
	b, err := canonicalBytes(fullMap(e))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func signB64(priv ed25519.PrivateKey, msg []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

func verifyB64(pub ed25519.PublicKey, msg []byte, sigB64 string) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, msg, sig)
}

func decodePubB64(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("witness pubkey is %d bytes, want %d", len(b), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(b), nil
}

func payloadString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	v, ok := payload[key].(string)
	if !ok {
		return ""
	}
	return v
}

// DefaultNowMs is the wall-clock source when Verifier.NowMs is unset.
func DefaultNowMs() int64 { return time.Now().UTC().UnixMilli() }

// SortEntries orders journal entries ascending by sequence (stable).
func SortEntries(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Seq < entries[j].Seq })
}

// ParseGenesisPubkeys parses the operator-provisioned genesis pin list
// TANPOPO_WITNESS_GENESIS_PUBKEYS (<key_id>=<base64-ed25519-pubkey>,...).
// Empty spec yields an empty pin set (fresh-instance readiness only; any
// journal entry then fails lineage verification closed).
func ParseGenesisPubkeys(spec string) (map[string]ed25519.PublicKey, error) {
	out := make(map[string]ed25519.PublicKey)
	if strings.TrimSpace(spec) == "" {
		return out, nil
	}
	for _, part := range strings.Split(spec, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		idx := strings.Index(entry, "=")
		if idx <= 0 {
			return nil, fmt.Errorf("%w: genesis pubkey entry %q must use <key_id>=<base64-pubkey>", ErrInvalidWitnessSignature, entry)
		}
		keyID := strings.TrimSpace(entry[:idx])
		pub, err := decodePubB64(strings.TrimSpace(entry[idx+1:]))
		if err != nil {
			return nil, fmt.Errorf("%w: genesis pubkey %q: %v", ErrInvalidWitnessSignature, keyID, err)
		}
		if _, dup := out[keyID]; dup {
			return nil, fmt.Errorf("%w: duplicate genesis key id %q", ErrInvalidWitnessSignature, keyID)
		}
		out[keyID] = pub
	}
	return out, nil
}
