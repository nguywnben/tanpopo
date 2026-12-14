// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// ErrRestoreTombstoneWitnessInvalid is the canonical storage error for a
// restore whose tombstone witness chain fails validation (TP-IMP-0050 owns
// canonical code restore_tombstone_witness_invalid). Restore paths must fail
// closed with this error instead of resurrecting tombstoned state.
var ErrRestoreTombstoneWitnessInvalid = errors.New("storage: restore tombstone witness invalid")

// Witness digest construction (TP-IMP-0050 Step 3, ADR-CAND-27): immutable
// per-organization / per-project HMAC-SHA256-labelled digests stored as
// "hmac-sha256:" || hex(sha256(domain_separator || ids)). The PostgreSQL
// 0010 backfill computes the identical values in-kernel; SQLite rows are
// backfilled by the Go runner hook (SQLite has no SHA-256 builtin). Any
// change here must change both engines together.
const (
	witnessOrgDigestDomain   = "tanpopo:witness:org:v1:"
	witnessProjectDomain     = "tanpopo:witness:project:v1:"
	witnessDigestPrefix      = "hmac-sha256:"
	witnessDigestHexLen      = 64
	witnessOrgDigestTotalLen = len(witnessDigestPrefix) + witnessDigestHexLen
)

// WitnessOrgDigest returns the immutable witness digest for an organization.
func WitnessOrgDigest(orgID string) string {
	sum := sha256.Sum256([]byte(witnessOrgDigestDomain + orgID))
	return witnessDigestPrefix + hex.EncodeToString(sum[:])
}

// WitnessProjectDigest returns the immutable witness digest for a project.
func WitnessProjectDigest(orgID, projectID string) string {
	sum := sha256.Sum256([]byte(witnessProjectDomain + orgID + ":" + projectID))
	return witnessDigestPrefix + hex.EncodeToString(sum[:])
}

// ValidWitnessOrgDigest reports whether s is a well-formed witness org digest.
func ValidWitnessOrgDigest(s string) bool { return validWitnessDigest(s) }

// ValidWitnessProjectDigest reports whether s is a well-formed witness
// project digest.
func ValidWitnessProjectDigest(s string) bool { return validWitnessDigest(s) }

func validWitnessDigest(s string) bool {
	if len(s) != witnessOrgDigestTotalLen || !strings.HasPrefix(s, witnessDigestPrefix) {
		return false
	}
	for _, c := range s[len(witnessDigestPrefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// PoolRole identifies one least-privilege PostgreSQL login role / connection
// pool in the 5-role topology (TP-IMP-0050, ADR-CAND-12). Serving pools are
// the three application roles; the migrator role runs DDL offline only.
type PoolRole string

const (
	PoolRoleDataPlane     PoolRole = "tanpopo_dp_app"
	PoolRoleControlTenant PoolRole = "tanpopo_cp_tenant_app"
	PoolRoleControlOps    PoolRole = "tanpopo_cp_ops_app"
	PoolRoleMigrator      PoolRole = "tanpopo_migrator"
	PoolRoleDefiner       PoolRole = "tanpopo_definer"
)

// Valid reports whether r is a canonical 5-role topology name.
func (r PoolRole) Valid() bool {
	switch r {
	case PoolRoleDataPlane, PoolRoleControlTenant, PoolRoleControlOps, PoolRoleMigrator, PoolRoleDefiner:
		return true
	default:
		return false
	}
}

// IsServingPool reports whether r is a runtime serving-pool login role
// (excludes the offline migrator and the NOLOGIN definer).
func (r PoolRole) IsServingPool() bool {
	switch r {
	case PoolRoleDataPlane, PoolRoleControlTenant, PoolRoleControlOps:
		return true
	default:
		return false
	}
}

// ErrWrongPoolRole is returned when a pooled connection authenticates as a
// different role than the pool requires (fail-closed 3-pool enforcement).
var ErrWrongPoolRole = errors.New("storage: connection role does not match required pool role")
