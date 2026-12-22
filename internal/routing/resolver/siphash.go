// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math/bits"
	"strings"
)

// SipHash-2-4 (Aumasson & Bernstein) with compression 2 rounds and
// finalization 4 rounds. Implemented locally so affinity digests are stable
// across processes and restarts (hash/maphash is process-randomized).

func sipRound(v0, v1, v2, v3 uint64) (uint64, uint64, uint64, uint64) {
	v0 += v1
	v1 = bits.RotateLeft64(v1, 13)
	v1 ^= v0
	v0 = bits.RotateLeft64(v0, 32)
	v2 += v3
	v3 = bits.RotateLeft64(v3, 16)
	v3 ^= v2
	v0 += v3
	v3 = bits.RotateLeft64(v3, 21)
	v3 ^= v0
	v2 += v1
	v1 = bits.RotateLeft64(v1, 17)
	v1 ^= v2
	v2 = bits.RotateLeft64(v2, 32)
	return v0, v1, v2, v3
}

// sipHash24 computes SipHash-2-4 of data under the 128-bit key.
func sipHash24(key [16]byte, data []byte) uint64 {
	k0 := binary.LittleEndian.Uint64(key[0:8])
	k1 := binary.LittleEndian.Uint64(key[8:16])
	v0 := uint64(0x736f6d6570736575) ^ k0
	v1 := uint64(0x646f72616e646f6d) ^ k1
	v2 := uint64(0x6c7967656e657261) ^ k0
	v3 := uint64(0x7465646279746573) ^ k1

	n := len(data)
	i := 0
	for ; i+8 <= n; i += 8 {
		m := binary.LittleEndian.Uint64(data[i : i+8])
		v3 ^= m
		v0, v1, v2, v3 = sipRound(v0, v1, v2, v3)
		v0, v1, v2, v3 = sipRound(v0, v1, v2, v3)
		v0 ^= m
	}
	// Last block: remaining bytes little-endian with total length in the
	// most-significant byte (SipHash reference framing).
	var last uint64 = uint64(n) << 56
	for j := i; j < n; j++ {
		last |= uint64(data[j]) << (8 * uint(j-i))
	}
	v3 ^= last
	v0, v1, v2, v3 = sipRound(v0, v1, v2, v3)
	v0, v1, v2, v3 = sipRound(v0, v1, v2, v3)
	v0 ^= last
	v2 ^= 0xff
	for r := 0; r < 4; r++ {
		v0, v1, v2, v3 = sipRound(v0, v1, v2, v3)
	}
	return v0 ^ v1 ^ v2 ^ v3
}

// affinityKeyForProject derives the in-RAM SipHash key for a project. The
// key never leaves process memory and no prompt bytes are persisted
// (BR-025-01).
func affinityKeyForProject(projectID string) [16]byte {
	sum := sha256.Sum256([]byte("tanpopo/affinity/v1\x00" + projectID))
	var key [16]byte
	copy(key[:], sum[:16])
	return key
}

const (
	maxAffinityTexts     = 32
	maxAffinityTextBytes = 8192
	maxAffinityTotal     = 65536
)

// NormalizeAffinityTexts canonicalizes prefix texts for hashing: whitespace
// collapsed, empties dropped, counts and total bytes bounded. Order is
// preserved (system, tools, leading turns as supplied by the caller).
func NormalizeAffinityTexts(texts []string) []string {
	if len(texts) == 0 {
		return nil
	}
	out := make([]string, 0, len(texts))
	total := 0
	for _, t := range texts {
		norm := strings.Join(strings.Fields(t), " ")
		if norm == "" {
			continue
		}
		if len(norm) > maxAffinityTextBytes {
			norm = norm[:maxAffinityTextBytes]
		}
		if total+len(norm) > maxAffinityTotal {
			break
		}
		total += len(norm)
		out = append(out, norm)
		if len(out) >= maxAffinityTexts {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ComputeAffinityDigest returns the project-keyed SipHash-2-4 hex digest of
// the normalized prefix texts, or "" when no usable prefix text remains.
// The digest contains zero plaintext prompt substrings.
func ComputeAffinityDigest(projectID string, texts []string) string {
	norm := NormalizeAffinityTexts(texts)
	if len(norm) == 0 {
		return ""
	}
	return affinityDigestNormalized(projectID, norm)
}

func affinityDigestNormalized(projectID string, norm []string) string {
	var framed []byte
	var lb [8]byte
	for _, t := range norm {
		binary.LittleEndian.PutUint64(lb[:], uint64(len(t)))
		framed = append(framed, lb[:]...)
		framed = append(framed, t...)
	}
	d := sipHash24(affinityKeyForProject(projectID), framed)
	return hex.EncodeToString(digestBytes(d))
}

func digestBytes(d uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, d)
	return b
}

func digestToUint64(hexDigest string) (uint64, bool) {
	b, err := hex.DecodeString(hexDigest)
	if err != nil || len(b) != 8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(b), true
}
