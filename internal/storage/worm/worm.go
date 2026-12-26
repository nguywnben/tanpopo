// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package worm implements the WormArchivePort (ADR-CAND-24,
// TP-IMP-0078/FEAT-137): append-only, sequence-continuous archival of
// matter-HPKE-sealed legal-hold records.
//
// Tier note: this package lives in the storage tier and therefore
// cannot import the security tier. HPKE sealing happens in the caller
// (telemetry/privacy via security/vault); the port archives opaque
// sealed bytes plus the caller-canonicalised manifest JSON and chains
// manifest SHA-256 values so sequence gaps or tampering are detected
// by VerifyContinuity (AC-137-01).
//
// Backends: LocalHashChainSink (Mode A/D .tpworm directory) and
// CloudObjectLockSink (S3-compatible Object Lock PUT/HEAD/LIST over an
// injected, SSRF-guarded transport; authentication headers are
// injected by the wiring layer). Live cloud evidence requires
// operator credentials and is not claimed by unit tests.
package worm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrInvalidWormInput indicates malformed archive arguments.
	ErrInvalidWormInput = errors.New("worm: invalid input")
	// ErrSequenceGap indicates a non-continuous archive sequence.
	ErrSequenceGap = errors.New("worm: sequence gap detected")
	// ErrWormTampered indicates a manifest hash-chain mismatch.
	ErrWormTampered = errors.New("worm: manifest chain mismatch")
	// ErrWormSinkUnavailable indicates the sink could not accept or
	// serve an object (upstream 5xx, transport failure, missing head).
	ErrWormSinkUnavailable = errors.New("worm: sink unavailable")
	// ErrComplianceArchiveUnavailable is the canonical fail-closed
	// delivery-gate error (HTTP 503 compliance_archive_unavailable).
	ErrComplianceArchiveUnavailable = errors.New("compliance_archive_unavailable")
)

var wormIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidID reports whether id is safe as a single archive path segment.
func ValidID(id string) bool { return wormIDRe.MatchString(id) }

// Object is one sealed archive record. Ciphertext and EncBlob are the
// HPKE outputs (EncBlob is empty for non-HPKE payloads); ManifestJSON
// is the caller-canonicalised (RFC 8785 JCS) manifest bytes.
type Object struct {
	OrgID        string
	MatterID     string
	Seq          int64
	Ciphertext   []byte
	EncBlob      []byte
	KEMSuite     string
	ManifestJSON []byte
	CreatedAtMs  int64
}

// Meta is the chain metadata stored beside each object.
type Meta struct {
	OrgID           string
	MatterID        string
	Seq             int64
	ManifestSHA256  string
	PrevManifestSHA string
	StorageURI      string
	ETag            string
	KEMSuite        string
	CreatedAtMs     int64
}

// Receipt is the Put acknowledgement.
type Receipt struct {
	Meta
	ManifestSHA256  string
	PrevManifestSHA string
}

// Port is the WormArchivePort.
type Port interface {
	Put(ctx context.Context, obj Object) (Receipt, error)
	List(ctx context.Context, orgID, matterID string) ([]Meta, error)
	Get(ctx context.Context, orgID, matterID string, seq int64) (Object, Meta, error)
}

func validateObject(obj Object) error {
	if !ValidID(obj.OrgID) || !ValidID(obj.MatterID) {
		return fmt.Errorf("%w: org_id and matter_id must be single path segments", ErrInvalidWormInput)
	}
	if obj.Seq < 1 {
		return fmt.Errorf("%w: seq must be >= 1", ErrInvalidWormInput)
	}
	if len(obj.Ciphertext) == 0 {
		return fmt.Errorf("%w: ciphertext must not be empty", ErrInvalidWormInput)
	}
	if len(obj.ManifestJSON) == 0 {
		return fmt.Errorf("%w: manifest_json must not be empty", ErrInvalidWormInput)
	}
	return nil
}

func manifestSHA(manifestJSON []byte) string {
	sum := sha256.Sum256(manifestJSON)
	return hex.EncodeToString(sum[:])
}

// NextSeq returns head+1 for an ordered meta list (1 when empty).
func NextSeq(metas []Meta) int64 {
	var head int64
	for _, m := range metas {
		if m.Seq > head {
			head = m.Seq
		}
	}
	return head + 1
}

// VerifyContinuity checks sequence contiguity 1..N and the manifest
// hash chain (AC-137-01 "0 sequence gaps").
func VerifyContinuity(metas []Meta) error {
	if len(metas) == 0 {
		return nil
	}
	bySeq := make(map[int64]Meta, len(metas))
	for _, m := range metas {
		if _, dup := bySeq[m.Seq]; dup {
			return fmt.Errorf("%w: duplicate seq %d", ErrSequenceGap, m.Seq)
		}
		bySeq[m.Seq] = m
	}
	prevSHA := ""
	for seq := int64(1); seq <= int64(len(metas)); seq++ {
		m, ok := bySeq[seq]
		if !ok {
			return fmt.Errorf("%w: missing seq %d", ErrSequenceGap, seq)
		}
		if m.PrevManifestSHA != prevSHA {
			return fmt.Errorf("%w: seq %d prev %q, want %q", ErrWormTampered, seq, m.PrevManifestSHA, prevSHA)
		}
		if len(m.ManifestSHA256) != 64 {
			return fmt.Errorf("%w: seq %d manifest sha malformed", ErrWormTampered, seq)
		}
		prevSHA = m.ManifestSHA256
	}
	return nil
}

// NowMsDefault is the wall-clock source for stored timestamps.
func NowMsDefault() int64 { return time.Now().UTC().UnixMilli() }

// TrimETag normalises provider ETag headers for storage.
func TrimETag(etag string) string {
	return strings.Trim(strings.TrimSpace(etag), `"`)
}
