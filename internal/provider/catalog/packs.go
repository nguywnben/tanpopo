// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0063 / FEAT-018 signed offline model intelligence packs
// (.tpmpack) over model_intelligence_packs + catalog_price_quarantines.
// Verification is fully offline: the envelope payload JCS digest and
// the detached Ed25519 signature under domain
// "tanpopo:tpmpack:v1\x00" are checked against provisioned trusted
// public keys before any row is written; tampering fails closed
// with zero partial catalog writes (AC-018-03).

// PackSignatureDomain domain-separates .tpmpack signatures.
const PackSignatureDomain = "tanpopo:tpmpack:v1\x00"

// Pack envelope kind (contracts/schemas/rate-card-v3-and-courier-v1).
const PackEnvelopeKind = "tanpopo.tpmpack.rate_card.v3"

// Canonical pack source kinds (model_intelligence_packs.source_kind).
const (
	PackSourceEmbeddedBaseline    = "EMBEDDED_BASELINE"
	PackSourceSignedCourierImport = "SIGNED_COURIER_IMPORT"
	PackSourceScheduledFeed       = "SCHEDULED_FEED"
)

var (
	// ErrInvalidPack is a structurally invalid .tpmpack envelope.
	ErrInvalidPack = errors.New("catalog: invalid_tpmpack")
	// ErrInvalidPackSignature is the FEAT-018 tamper failure
	// (HTTP 400 invalid_tpmpack_signature; CLI exit 22 upstream).
	ErrInvalidPackSignature = errors.New("catalog: invalid_tpmpack_signature")
	// ErrPackExpired rejects envelopes past expires_at_ms.
	ErrPackExpired = errors.New("catalog: tpmpack_expired")
	// ErrPackVersionConflict: pack_version already stored with a
	// different manifest digest.
	ErrPackVersionConflict = errors.New("catalog: pack_version_conflict")
	// ErrScientificNotationForbidden classifies float/scientific
	// literals inside pack payloads.
	ErrScientificNotationForbidden = pricing.ErrScientificNotation
	// ErrQuarantineAlreadyResolved: decide on a decided row
	// (HTTP 409 quarantine_already_resolved).
	ErrQuarantineAlreadyResolved = errors.New("catalog: quarantine_already_resolved")
	// ErrQuarantineNotFound wraps the not-found barrier.
	ErrQuarantineNotFound = fmt.Errorf("%w: catalog_price_quarantine", port.ErrNotFound)
)

var (
	packVersionPattern = regexp.MustCompile(`^[0-9]{4}\.[0-9]{2}\.[0-9]{1,3}$`)
	packDigestPattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	packIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)
)

// PackTierWire is the on-wire .tpmpack tier (rate_pico_usd string).
type PackTierWire struct {
	UnitKind         pricing.UnitKind    `json:"unit_kind"`
	ServiceTier      pricing.ServiceTier `json:"service_tier"`
	RatePicoRaw      json.RawMessage     `json:"rate_pico_usd"`
	UnitDenominator  uint64              `json:"unit_denominator"`
	MinContextTokens int64               `json:"min_context_tokens"`
	MaxContextTokens *int64              `json:"max_context_tokens"`
}

// PackModelEntry is one validated models[] entry.
type PackModelEntry struct {
	CanonicalModelID              string
	ProviderFamily                string
	EffectiveFromMs               int64
	DeprecatedSunsetMs            *int64
	RecommendedReplacementModelID *string
	RateTiers                     []pricing.RateTierV3
}

// PackEnvelope is the validated unsigned content plus provenance.
type PackEnvelope struct {
	PackID           string
	PackVersion      string
	IssuedAtMs       int64
	ExpiresAtMs      int64
	Models           []PackModelEntry
	PayloadJCSDigest string
	Ed25519KeyID     string
	Ed25519SigB64    string
	// RawManifestJCS is the canonical JCS of the full envelope as
	// received (audit copy persisted in manifest_jcs_json).
	RawManifestJCS []byte
}

type packEnvelopeWire struct {
	EnvelopeKind     string          `json:"envelope_kind"`
	PackID           string          `json:"pack_id"`
	PackVersion      string          `json:"pack_version"`
	IssuedAtMs       int64           `json:"issued_at_ms"`
	ExpiresAtMs      int64           `json:"expires_at_ms"`
	Models           []packModelWire `json:"models"`
	PayloadJCSDigest string          `json:"payload_jcs_sha256"`
	Ed25519KeyID     string          `json:"ed25519_key_id"`
	Ed25519SigB64    string          `json:"ed25519_sig_b64"`
}

type packModelWire struct {
	CanonicalModelID              string         `json:"canonical_model_id"`
	ProviderFamily                string         `json:"provider_family"`
	EffectiveFromMs               int64          `json:"effective_from_ms"`
	DeprecatedSunsetMs            *int64         `json:"deprecated_sunset_ms"`
	RecommendedReplacementModelID *string        `json:"recommended_replacement_model_id"`
	RateTiers                     []PackTierWire `json:"rate_tiers"`
}

// scanScientificNotation tokenizes raw JSON and rejects any numeric
// literal in scientific notation (AC-018-03: 1e-6 literal), before
// structural decoding.
func scanScientificNotation(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: malformed JSON: %v", ErrInvalidPack, err)
		}
		if num, ok := tok.(json.Number); ok && strings.ContainsAny(num.String(), "eE") {
			return fmt.Errorf("%w: %w: numeric literal %s", ErrInvalidPack, ErrScientificNotationForbidden, num.String())
		}
	}
}

// ParsePackEnvelope strictly decodes and validates a .tpmpack
// envelope. Tier rate strings must be canonical pico integers;
// structural tier validation permits all-zero sets so zero-flip
// candidates reach quarantine staging instead of failing the pack.
func ParsePackEnvelope(raw []byte) (*PackEnvelope, error) {
	if err := scanScientificNotation(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var wire packEnvelopeWire
	if err := dec.Decode(&wire); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPack, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing JSON data", ErrInvalidPack)
	}
	if wire.EnvelopeKind != PackEnvelopeKind {
		return nil, fmt.Errorf("%w: envelope_kind must be %q", ErrInvalidPack, PackEnvelopeKind)
	}
	if !packIDPattern.MatchString(wire.PackID) {
		return nil, fmt.Errorf("%w: invalid pack_id %q", ErrInvalidPack, wire.PackID)
	}
	if !packVersionPattern.MatchString(wire.PackVersion) {
		return nil, fmt.Errorf("%w: invalid pack_version %q (want YYYY.MM.n)", ErrInvalidPack, wire.PackVersion)
	}
	if wire.IssuedAtMs < 1 || wire.ExpiresAtMs <= wire.IssuedAtMs {
		return nil, fmt.Errorf("%w: expires_at_ms must exceed issued_at_ms >= 1", ErrInvalidPack)
	}
	if len(wire.Ed25519KeyID) < 3 || len(wire.Ed25519KeyID) > 64 {
		return nil, fmt.Errorf("%w: invalid ed25519_key_id", ErrInvalidPack)
	}
	if !packDigestPattern.MatchString(wire.PayloadJCSDigest) {
		return nil, fmt.Errorf("%w: payload_jcs_sha256 must be 64 lowercase hex chars", ErrInvalidPack)
	}
	if len(wire.Models) < 1 || len(wire.Models) > 2048 {
		return nil, fmt.Errorf("%w: models count must be in [1,2048]", ErrInvalidPack)
	}
	env := &PackEnvelope{
		PackID: wire.PackID, PackVersion: wire.PackVersion,
		IssuedAtMs: wire.IssuedAtMs, ExpiresAtMs: wire.ExpiresAtMs,
		PayloadJCSDigest: wire.PayloadJCSDigest,
		Ed25519KeyID:     wire.Ed25519KeyID, Ed25519SigB64: wire.Ed25519SigB64,
	}
	seenSlugs := make(map[string]struct{}, len(wire.Models))
	for mi, m := range wire.Models {
		if len(m.CanonicalModelID) < 1 || len(m.CanonicalModelID) > 128 {
			return nil, fmt.Errorf("%w: models[%d] canonical_model_id length", ErrInvalidPack, mi)
		}
		if _, dup := seenSlugs[m.CanonicalModelID]; dup {
			return nil, fmt.Errorf("%w: duplicate canonical_model_id %q", ErrInvalidPack, m.CanonicalModelID)
		}
		seenSlugs[m.CanonicalModelID] = struct{}{}
		if len(m.ProviderFamily) < 1 || len(m.ProviderFamily) > 64 {
			return nil, fmt.Errorf("%w: models[%d] provider_family length", ErrInvalidPack, mi)
		}
		if m.EffectiveFromMs < 0 {
			return nil, fmt.Errorf("%w: models[%d] effective_from_ms must be >= 0", ErrInvalidPack, mi)
		}
		if len(m.RateTiers) < 1 || len(m.RateTiers) > 36 {
			return nil, fmt.Errorf("%w: models[%d] rate_tiers count must be in [1,36]", ErrInvalidPack, mi)
		}
		tiers := make([]pricing.RateTierV3, len(m.RateTiers))
		for ti, wt := range m.RateTiers {
			rate, rerr := pricing.ParsePicoStrRaw(wt.RatePicoRaw)
			if rerr != nil {
				return nil, fmt.Errorf("%w: models[%d] tiers[%d]: %w", ErrInvalidPack, mi, ti, rerr)
			}
			tiers[ti] = pricing.RateTierV3{
				UnitKind: wt.UnitKind, ServiceTier: wt.ServiceTier,
				RatePicos: rate, Denominator: wt.UnitDenominator,
				MinContextTokens: wt.MinContextTokens, MaxContextTokens: wt.MaxContextTokens,
			}
		}
		// Structural validation only: all-zero candidate sets are
		// permitted here so BRULE-007 zero-flip staging can
		// quarantine them per deployment (posture stays NONE).
		if err := pricing.ValidateRateTiers(tiers, pricing.PostureCommercialZero); err != nil {
			return nil, fmt.Errorf("%w: models[%d]: %w", ErrInvalidPack, mi, err)
		}
		env.Models = append(env.Models, PackModelEntry{
			CanonicalModelID: m.CanonicalModelID, ProviderFamily: m.ProviderFamily,
			EffectiveFromMs: m.EffectiveFromMs, DeprecatedSunsetMs: m.DeprecatedSunsetMs,
			RecommendedReplacementModelID: m.RecommendedReplacementModelID, RateTiers: tiers,
		})
	}
	canon, err := jcs.CanonicalizeJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPack, err)
	}
	env.RawManifestJCS = canon
	return env, nil
}

// PackPayloadJCS computes the signed payload document: the envelope
// identity and model entries (tiers in rate_pico_usd string form).
// Preimage contract (external producers must match byte-for-byte
// after JCS canonicalization): fields are envelope_kind, pack_id,
// pack_version, issued_at_ms, expires_at_ms, models; the digest
// (payload_jcs_sha256), signature (ed25519_sig_b64) and key id
// (ed25519_key_id) fields are excluded. Null optionals
// (deprecated_sunset_ms, recommended_replacement_model_id,
// max_context_tokens) are omitted entirely; min_context_tokens is
// always emitted (0 when the wire omits it). Rate tiers are sorted
// by (unit_kind, service_tier, min_context_tokens, max) before
// hashing, and object key order is canonicalized by JCS.
func PackPayloadJCS(env *PackEnvelope) ([]byte, error) {
	models := make([]any, len(env.Models))
	for i, m := range env.Models {
		tiers := make([]any, len(m.RateTiers))
		for j, t := range pricing.SortedTiers(m.RateTiers) {
			entry := map[string]any{
				"unit_kind":          string(t.UnitKind),
				"rate_pico_usd":      t.RatePicos.String(),
				"unit_denominator":   int64(t.Denominator),
				"service_tier":       string(t.ServiceTier),
				"min_context_tokens": t.MinContextTokens,
			}
			if t.MaxContextTokens != nil {
				entry["max_context_tokens"] = *t.MaxContextTokens
			}
			tiers[j] = entry
		}
		entry := map[string]any{
			"canonical_model_id": m.CanonicalModelID,
			"provider_family":    m.ProviderFamily,
			"effective_from_ms":  m.EffectiveFromMs,
			"rate_tiers":         tiers,
		}
		if m.DeprecatedSunsetMs != nil {
			entry["deprecated_sunset_ms"] = *m.DeprecatedSunsetMs
		}
		if m.RecommendedReplacementModelID != nil {
			entry["recommended_replacement_model_id"] = *m.RecommendedReplacementModelID
		}
		models[i] = entry
	}
	return jcs.CanonicalizeValue(map[string]any{
		"envelope_kind": PackEnvelopeKind,
		"pack_id":       env.PackID,
		"pack_version":  env.PackVersion,
		"issued_at_ms":  env.IssuedAtMs,
		"expires_at_ms": env.ExpiresAtMs,
		"models":        models,
	})
}

// VerifyPackSignature checks payload digest binding and the
// detached Ed25519 signature under PackSignatureDomain. Any
// mismatch (including an unprovisioned key) fails closed.
func VerifyPackSignature(env *PackEnvelope, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: unprovisioned signing key %q", ErrInvalidPackSignature, env.Ed25519KeyID)
	}
	payload, err := PackPayloadJCS(env)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidPackSignature, err)
	}
	sum := sha256.Sum256(payload)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), env.PayloadJCSDigest) {
		return fmt.Errorf("%w: payload_jcs_sha256 mismatch", ErrInvalidPackSignature)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Ed25519SigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed ed25519_sig_b64", ErrInvalidPackSignature)
	}
	msg := make([]byte, 0, len(PackSignatureDomain)+len(payload))
	msg = append(msg, PackSignatureDomain...)
	msg = append(msg, payload...)
	if !ed25519.Verify(pub, msg, sig) {
		return fmt.Errorf("%w: signature verification failed", ErrInvalidPackSignature)
	}
	return nil
}

// SignPackPayloadForTest signs an envelope payload with priv; it is
// the canonical producer-side construction (pack tooling/tests).
func SignPackPayloadForTest(payload []byte, priv ed25519.PrivateKey) (digest string, sigB64 string) {
	sum := sha256.Sum256(payload)
	msg := make([]byte, 0, len(PackSignatureDomain)+len(payload))
	msg = append(msg, PackSignatureDomain...)
	msg = append(msg, payload...)
	sig := ed25519.Sign(priv, msg)
	return hex.EncodeToString(sum[:]), base64.StdEncoding.EncodeToString(sig)
}

// ModelPack is one stored model_intelligence_packs row.
type ModelPack struct {
	ID                    string
	PackVersion           string
	SourceKind            string
	ManifestJCSJSON       string
	ManifestSHA256        string
	Ed25519KeyID          string
	Ed25519SigB64         string
	ModelCount            int64
	ImportedByPrincipalID *string
	ImportedAtMs          int64
}

// ModelPackImportResult summarizes one import activation pass.
type ModelPackImportResult struct {
	Pack             *ModelPack
	ActivatedSlugs   []string
	QuarantinedIDs   []string
	UnresolvedSlugs  []string
	DriftDeployments int
}

// SetPackPublicKeys replaces the trusted .tpmpack verification keys
// (key_id -> Ed25519 public key). Keys must be 32 bytes; invalid
// entries fail closed at configuration time.
func (r *Repository) SetPackPublicKeys(keys map[string]ed25519.PublicKey) error {
	parsed := make(map[string]ed25519.PublicKey, len(keys))
	for id, pub := range keys {
		if len(pub) != ed25519.PublicKeySize {
			return fmt.Errorf("%w: pack public key %q must be %d bytes", ErrInvalidPack, id, ed25519.PublicKeySize)
		}
		cp := make(ed25519.PublicKey, len(pub))
		copy(cp, pub)
		parsed[id] = cp
	}
	r.packKeys = parsed
	return nil
}

// ParsePackPublicKeysJSON decodes the TANPOPO_TPMPACK_PUBLIC_KEYS_JSON
// provisioning form: {"key_id": "<base64 Ed25519 public key>"}.
func ParsePackPublicKeysJSON(raw string) (map[string]ed25519.PublicKey, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var wire map[string]string
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		return nil, fmt.Errorf("%w: TANPOPO_TPMPACK_PUBLIC_KEYS_JSON malformed: %v", ErrInvalidPack, err)
	}
	out := make(map[string]ed25519.PublicKey, len(wire))
	for id, b64 := range wire {
		if len(id) < 3 || len(id) > 64 {
			return nil, fmt.Errorf("%w: pack key id %q length invalid", ErrInvalidPack, id)
		}
		pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%w: pack public key %q must decode to %d bytes", ErrInvalidPack, id, ed25519.PublicKeySize)
		}
		out[id] = ed25519.PublicKey(pub)
	}
	return out, nil
}

func scanModelPackRow(row versionScanner) (*ModelPack, error) {
	var (
		p          ModelPack
		importedBy any
	)
	if err := row.Scan(
		&p.ID, &p.PackVersion, &p.SourceKind, &p.ManifestJCSJSON,
		&p.ManifestSHA256, &p.Ed25519KeyID, &p.Ed25519SigB64,
		&p.ModelCount, &importedBy, &p.ImportedAtMs,
	); err != nil {
		return nil, err
	}
	p.ImportedByPrincipalID = strPtrAny(importedBy)
	return &p, nil
}

const modelPackColumns = `id, pack_version, source_kind, manifest_jcs_json,
	manifest_sha256, ed25519_key_id, ed25519_sig_b64, model_count,
	imported_by_principal_id, imported_at_ms`

// GetModelPack loads a pack by row ID or pack_version.
func (r *Repository) GetModelPack(ctx context.Context, idOrVersion string) (*ModelPack, error) {
	var out *ModelPack
	err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
		p, serr := scanModelPackRow(tx.QueryRowContext(ctx, port.Rebind(r.dialect,
			`SELECT `+modelPackColumns+` FROM model_intelligence_packs WHERE id = ? OR pack_version = ? LIMIT 1`),
			idOrVersion, idOrVersion))
		if errors.Is(serr, sql.ErrNoRows) {
			return fmt.Errorf("%w: model_pack %q", port.ErrNotFound, idOrVersion)
		}
		if serr != nil {
			return mapDBError(serr)
		}
		out = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListModelPacks returns one keyset page newest-first plus
// whether more rows exist (cursor over imported_at_ms DESC, id DESC).
func (r *Repository) ListModelPacks(ctx context.Context, limit int, afterImportedMs int64, afterID string) ([]*ModelPack, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var out []*ModelPack
	var hasMore bool
	err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
		query := `SELECT ` + modelPackColumns + ` FROM model_intelligence_packs`
		args := []any{}
		if afterID != "" {
			query += ` WHERE imported_at_ms < ? OR (imported_at_ms = ? AND id < ?)`
			args = append(args, afterImportedMs, afterImportedMs, afterID)
		}
		query += ` ORDER BY imported_at_ms DESC, id DESC LIMIT ?`
		args = append(args, limit+1)
		rows, qerr := tx.QueryContext(ctx, port.Rebind(r.dialect, query), args...)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			p, serr := scanModelPackRow(rows)
			if serr != nil {
				return mapDBError(serr)
			}
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			return mapDBError(err)
		}
		if len(out) > limit {
			hasMore = true
			out = out[:limit]
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, hasMore, nil
}

// resolvePackLogicalTx finds the logical model for a pack slug
// with global rows preferred (operator visibility).
func (r *Repository) resolvePackLogicalTx(ctx context.Context, q dbQuerier, slug string) (*LogicalModelRef, bool, error) {
	var (
		ref    LogicalModelRef
		orgAny any
		sunset sql.NullInt64
	)
	qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT id, org_id, canonical_slug, sunset_at_ms FROM logical_models
		 WHERE canonical_slug = ? ORDER BY (org_id IS NOT NULL) ASC, created_at_ms ASC LIMIT 1`),
		slug).Scan(&ref.ID, &orgAny, &ref.CanonicalSlug, &sunset)
	if errors.Is(qerr, sql.ErrNoRows) {
		return nil, false, nil
	}
	if qerr != nil {
		return nil, false, mapDBError(qerr)
	}
	ref.OrgID = strPtrAny(orgAny)
	if sunset.Valid {
		sv := sunset.Int64
		ref.SunsetAtMs = &sv
	}
	return &ref, true, nil
}

// latestPackSunsetTx returns the deprecated_sunset_ms for a
// logical model from the newest imported pack entry naming its
// slug, or nil when the newest entry carries no sunset.
func (r *Repository) latestPackSunsetTx(ctx context.Context, q dbQuerier, logicalID string) (*int64, error) {
	var slug string
	if err := q.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT canonical_slug FROM logical_models WHERE id = ?`), logicalID).Scan(&slug); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, mapDBError(err)
	}
	// Bounded newest-N window (CR R4): drift advisory only needs
	// the newest manifest naming the slug; older packs are ignored
	// by design rather than scanned per DTO forever.
	rows, err := q.QueryContext(ctx, port.Rebind(r.dialect,
		`SELECT CAST(manifest_jcs_json AS TEXT) FROM model_intelligence_packs ORDER BY imported_at_ms DESC, id DESC LIMIT 25`))
	if err != nil {
		return nil, mapDBError(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var manifest string
		if err := rows.Scan(&manifest); err != nil {
			return nil, mapDBError(err)
		}
		var doc struct {
			Models []struct {
				CanonicalModelID   string `json:"canonical_model_id"`
				DeprecatedSunsetMs *int64 `json:"deprecated_sunset_ms"`
			} `json:"models"`
		}
		if err := json.Unmarshal([]byte(manifest), &doc); err != nil {
			continue
		}
		for _, m := range doc.Models {
			if m.CanonicalModelID == slug {
				return m.DeprecatedSunsetMs, nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError(err)
	}
	return nil, nil
}

// ImportModelPack verifies and activates a signed .tpmpack bundle.
// Verification (structure, digest, signature, expiry) completes
// before any write, so failures leave zero catalog rows changed.
// Activation is resumable: re-importing the same pack version with
// the same manifest re-runs staging idempotently.
func (r *Repository) ImportModelPack(ctx context.Context, raw []byte, sourceKind string, importedBy *string) (*ModelPackImportResult, error) {
	if sourceKind == "" {
		sourceKind = PackSourceSignedCourierImport
	}
	switch sourceKind {
	case PackSourceEmbeddedBaseline, PackSourceSignedCourierImport, PackSourceScheduledFeed:
	default:
		return nil, fmt.Errorf("%w: invalid source_kind %q", ErrInvalidPack, sourceKind)
	}
	env, err := ParsePackEnvelope(raw)
	if err != nil {
		return nil, err
	}
	now := r.nowMs()
	if now > env.ExpiresAtMs {
		return nil, fmt.Errorf("%w: pack %s expired at %d", ErrPackExpired, env.PackVersion, env.ExpiresAtMs)
	}
	pub := r.packKeys[env.Ed25519KeyID]
	if err := VerifyPackSignature(env, pub); err != nil {
		return nil, err
	}
	manifestSum := sha256.Sum256(env.RawManifestJCS)
	manifestSHA := hex.EncodeToString(manifestSum[:])

	var packRow *ModelPack
	if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
		existing, serr := scanModelPackRow(tx.QueryRowContext(ctx, port.Rebind(r.dialect,
			`SELECT `+modelPackColumns+` FROM model_intelligence_packs WHERE pack_version = ?`), env.PackVersion))
		if serr == nil {
			if existing.ManifestSHA256 != manifestSHA {
				return fmt.Errorf("%w: pack_version %s already imported with a different manifest", ErrPackVersionConflict, env.PackVersion)
			}
			packRow = existing
			return nil
		}
		if !errors.Is(serr, sql.ErrNoRows) {
			return mapDBError(serr)
		}
		id, ierr := idgen.New(idgen.PrefixModelPack)
		if ierr != nil {
			return ierr
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			INSERT INTO model_intelligence_packs (
				id, pack_version, source_kind, manifest_jcs_json, manifest_sha256,
				ed25519_key_id, ed25519_sig_b64, model_count, imported_by_principal_id, imported_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			id, env.PackVersion, sourceKind, string(env.RawManifestJCS), manifestSHA,
			env.Ed25519KeyID, env.Ed25519SigB64, len(env.Models), nullAnyString(importedBy), now,
		); err != nil {
			return mapWriteDBError(err)
		}
		if err := r.appendChangelogTx(ctx, tx, nil, "model_pack", id, port.MutationUpsert, false, now); err != nil {
			return err
		}
		if err := r.emitAuditTx(ctx, tx, nil, "catalog.pack_imported", "model_pack", id, map[string]any{
			"pack_version": env.PackVersion, "pack_id": env.PackID,
			"source_kind": sourceKind, "model_count": len(env.Models),
		}, now); err != nil {
			return err
		}
		packRow = &ModelPack{
			ID: id, PackVersion: env.PackVersion, SourceKind: sourceKind,
			ManifestJCSJSON: string(env.RawManifestJCS), ManifestSHA256: manifestSHA,
			Ed25519KeyID: env.Ed25519KeyID, Ed25519SigB64: env.Ed25519SigB64,
			ModelCount: int64(len(env.Models)), ImportedByPrincipalID: importedBy, ImportedAtMs: now,
		}
		return nil
	}); err != nil {
		return nil, err
	}

	result := &ModelPackImportResult{Pack: packRow}
	for _, entry := range env.Models {
		activated, quarantinedIDs, drift, unresolved, err := r.activatePackEntry(ctx, packRow, entry, now)
		if err != nil {
			return nil, err
		}
		if unresolved {
			result.UnresolvedSlugs = append(result.UnresolvedSlugs, entry.CanonicalModelID)
			continue
		}
		if activated {
			result.ActivatedSlugs = append(result.ActivatedSlugs, entry.CanonicalModelID)
		}
		result.QuarantinedIDs = append(result.QuarantinedIDs, quarantinedIDs...)
		result.DriftDeployments += drift
	}
	return result, nil
}

// activatePackEntry ensures the global Layer-3 version for one
// pack entry, applies pack sunset to global logical models, and
// evaluates every inheriting deployment for quarantine.
func (r *Repository) activatePackEntry(ctx context.Context, packRow *ModelPack, entry PackModelEntry, now int64) (activated bool, quarantinedIDs []string, drift int, unresolved bool, err error) {
	var ref *LogicalModelRef
	found := false
	if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
		var rerr error
		ref, found, rerr = r.resolvePackLogicalTx(ctx, tx, entry.CanonicalModelID)
		return rerr
	}); err != nil {
		return false, nil, 0, false, err
	}
	if !found {
		return false, nil, 0, true, nil
	}
	logicalID := ref.ID
	effectiveFrom := entry.EffectiveFromMs
	if effectiveFrom == 0 {
		effectiveFrom = now
	}

	// Pack sunset updates global logical models only; tenant rows
	// surface sunset drift at read time instead (BR-020-02).
	if ref.OrgID == nil && entry.DeprecatedSunsetMs != nil &&
		(ref.SunsetAtMs == nil || *ref.SunsetAtMs != *entry.DeprecatedSunsetMs) {
		if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
				`UPDATE logical_models SET sunset_at_ms = ?, version = version + 1, updated_at_ms = ? WHERE id = ?`),
				*entry.DeprecatedSunsetMs, now, logicalID); err != nil {
				return mapWriteDBError(err)
			}
			if err := r.appendChangelogTx(ctx, tx, nil, "logical_model", logicalID, port.MutationUpsert, false, now); err != nil {
				return err
			}
			return r.emitAuditTx(ctx, tx, nil, "catalog.pack_sunset_applied", "logical_model", logicalID, map[string]any{
				"canonical_model_id": entry.CanonicalModelID,
				"sunset_at_ms":       *entry.DeprecatedSunsetMs,
			}, now)
		}); err != nil {
			return false, nil, 0, false, err
		}
	}

	entryDigest, err := ratesDigest(entry.RateTiers)
	if err != nil {
		return false, nil, 0, false, err
	}
	// SA F2 staging: ensure the candidate global Layer-3 version in
	// staged (never-effective) form first; it becomes resolvable
	// only through the promotion gate below or FinOps approval.
	// Classification on resume uses the JCS digest: staged rows were
	// digested with until = from, effective rows with until = NULL.
	var targetVersionID string
	var targetEffective bool
	var targetVersion *RateCardVersion
	if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
		ids, qerr := queryGlobalPackVersionIDsTx(ctx, tx, r.dialect, logicalID, effectiveFrom)
		if qerr != nil {
			return qerr
		}
		for _, candidateID := range ids {
			v, lerr := r.loadVersionTx(ctx, tx, "", candidateID)
			if lerr != nil {
				return lerr
			}
			d, derr := ratesDigest(v.PricingTiers())
			if derr != nil {
				return derr
			}
			if d != entryDigest {
				continue
			}
			stagedDigest, derr := pricing.ComputeVersionJCSDigest(pricing.RateCardVersionDoc{
				OrgID: v.OrgID, DeploymentID: v.DeploymentID, LogicalModelID: v.LogicalModelID,
				VersionNum: v.VersionNum, PrecedenceLayer: v.PrecedenceLayer,
				ZeroCostPosture: pricing.ZeroCostPosture(v.ZeroCostPosture),
				ContractRefMemo: v.ContractRefMemo, EffectiveFromMs: v.EffectiveFromMs,
				EffectiveUntilMs: &effectiveFrom, Tiers: v.PricingTiers(),
			})
			if derr != nil {
				return derr
			}
			targetVersionID = candidateID
			targetVersion = v
			targetEffective = v.JCSDigest != stagedDigest
			return nil
		}
		id, ierr := r.insertStagedVersionTx(ctx, tx, nil, nil, &logicalID,
			pricing.LayerSignedModelPack, pricing.PostureNone, nil, effectiveFrom, nil, entry.RateTiers, now)
		if ierr != nil {
			return ierr
		}
		targetVersionID = id
		targetEffective = false
		if err := r.appendChangelogTx(ctx, tx, nil, "rate_card_version", id, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, nil, "rate_card_version.staged", "rate_card_version", id, map[string]any{
			"precedence_layer": pricing.LayerSignedModelPack,
			"logical_model_id": logicalID, "pack_version": packRow.PackVersion,
		}, now)
	}); err != nil {
		return false, nil, 0, false, err
	}
	if targetVersion == nil {
		loaded, lerr := r.GetRateCardVersion(ctx, "", targetVersionID)
		if lerr != nil {
			return false, nil, 0, false, lerr
		}
		targetVersion = loaded
	}

	// Global predecessor for the promotion gate: latest effective
	// global Layer-3 version for this logical model at activation.
	var globalPrev *RateCardVersion
	{
		evalMs := effectiveFrom
		if now > evalMs {
			evalMs = now
		}
		if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
			rows, qerr := tx.QueryContext(ctx, port.Rebind(r.dialect,
				`SELECT `+rateCardVersionColumns+` FROM rate_card_versions
				 WHERE org_id IS NULL AND deployment_id IS NULL AND logical_model_id = ?
				   AND precedence_layer = 3 AND id <> ?
				   AND effective_from_ms <= ? AND (effective_until_ms IS NULL OR effective_until_ms > ?)
				 ORDER BY effective_from_ms DESC, version_num DESC LIMIT 1`),
				logicalID, targetVersionID, evalMs, evalMs)
			if qerr != nil {
				return mapDBError(qerr)
			}
			defer func() { _ = rows.Close() }()
			if rows.Next() {
				v, serr := scanRateCardVersion(rows)
				if serr != nil {
					return mapDBError(serr)
				}
				globalPrev = v
			}
			if err := rows.Err(); err != nil {
				return mapDBError(err)
			}
			if globalPrev != nil {
				return r.attachTiersTx(ctx, tx, []*RateCardVersion{globalPrev})
			}
			return nil
		}); err != nil {
			return false, nil, 0, false, err
		}
	}

	var deployments []packDeploymentRef
	if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
		rows, qerr := tx.QueryContext(ctx, port.Rebind(r.dialect,
			`SELECT org_id, id FROM model_deployments WHERE logical_model_id = ? ORDER BY org_id, id`), logicalID)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var d packDeploymentRef
			if err := rows.Scan(&d.OrgID, &d.ID); err != nil {
				return mapDBError(err)
			}
			deployments = append(deployments, d)
		}
		return rows.Err()
	}); err != nil {
		return false, nil, 0, false, err
	}

	promotedCount := 0
	for _, dep := range deployments {
		outcome, qid, derr := r.processDeploymentPackEntry(ctx, dep.OrgID, dep.ID, logicalID, entry.CanonicalModelID, targetVersionID, targetEffective, entry, packRow.ID, effectiveFrom, now)
		if derr != nil {
			return false, nil, 0, false, derr
		}
		switch outcome {
		case "drift":
			drift++
		case "quarantined":
			quarantinedIDs = append(quarantinedIDs, qid)
		case "promoted", "activated":
			promotedCount++
		}
	}

	// Promotion gate (SA F2): activate the staged global candidate
	// only when no deployment quarantined and it is clean against
	// the global predecessor. Sticky/live deployments outrank the
	// global row by precedence, so drift/beneath_live do not block.
	globalPromoted := targetEffective
	if !targetEffective && len(quarantinedIDs) == 0 {
		poisonedVsGlobal := false
		if globalPrev != nil {
			_, exceeded, zeroFlip := evaluatePriceSwing(globalPrev.PricingTiers(), entry.RateTiers)
			poisonedVsGlobal = exceeded || zeroFlip
		}
		if !poisonedVsGlobal {
			if err := r.withOperatorTx(ctx, func(tx *sql.Tx) error {
				if err := r.activateStagedVersionTx(ctx, tx, targetVersion, now); err != nil {
					return err
				}
				if err := r.appendChangelogTx(ctx, tx, nil, "rate_card_version", targetVersionID, port.MutationUpsert, false, now); err != nil {
					return err
				}
				return r.emitAuditTx(ctx, tx, nil, "rate_card_version.activated", "rate_card_version", targetVersionID, map[string]any{
					"precedence_layer": pricing.LayerSignedModelPack,
					"logical_model_id": logicalID, "pack_version": packRow.PackVersion,
				}, now)
			}); err != nil {
				return false, nil, 0, false, err
			}
			globalPromoted = true
		}
	}
	return globalPromoted || promotedCount > 0, quarantinedIDs, drift, false, nil
}

type packDeploymentRef struct {
	OrgID string
	ID    string
}

func queryGlobalPackVersionIDsTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, logicalID string, effectiveFrom int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, port.Rebind(dialect,
		`SELECT id FROM rate_card_versions WHERE org_id IS NULL AND deployment_id IS NULL
		   AND logical_model_id = ? AND precedence_layer = 3 AND effective_from_ms = ?`),
		logicalID, effectiveFrom)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapDBError(err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
