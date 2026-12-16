// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http"
	"os"
	"strings"
)

// FEAT-108 five-tier extension trust provenance ranks
// (OFFICIAL < VERIFIED_PARTNER < PRIVATE_ENTERPRISE <
// COMMUNITY_REVIEWED < UNVERIFIED) and the instance ceiling
// (--max-relaxed-plugin-trust / TANPOPO_MAX_RELAXED_PLUGIN_TRUST,
// default UNVERIFIED in Mode A). A PUT of min_plugin_trust whose
// rank exceeds the instance ceiling fails closed with
// 403 instance_trust_ceiling_exceeded (BRULE-029, AC-108-02).
// Stored organizations.min_plugin_trust keeps the canonical
// four-value domain; rank 4 (COMMUNITY_REVIEWED) has no stored
// equivalent and persists as ANY_APPROVED, with unverified
// enablement still gated by ORG_OWNER opt-in per package.
const (
	trustRankOfficial          = 1
	trustRankVerifiedPartner   = 2
	trustRankPrivateEnterprise = 3
	trustRankCommunityReviewed = 4
	trustRankUnverified        = 5
)

// extensionTrustTierRank normalizes a requested tier name (either
// vocabulary) to its monotonic rank.
func extensionTrustTierRank(raw string) (int, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "OFFICIAL", "OFFICIAL_ONLY":
		return trustRankOfficial, true
	case "VERIFIED_PARTNER", "VERIFIED_ONLY":
		return trustRankVerifiedPartner, true
	case "PRIVATE_ENTERPRISE", "VERIFIED_OR_ENTERPRISE_SIGNED":
		return trustRankPrivateEnterprise, true
	case "COMMUNITY_REVIEWED":
		return trustRankCommunityReviewed, true
	case "UNVERIFIED", "ANY_APPROVED":
		return trustRankUnverified, true
	default:
		return 0, false
	}
}

// storedMinTrustForRank maps a requested rank onto the persisted
// organizations.min_plugin_trust domain.
func storedMinTrustForRank(rank int) string {
	switch rank {
	case trustRankOfficial:
		return "OFFICIAL_ONLY"
	case trustRankVerifiedPartner:
		return "VERIFIED_ONLY"
	case trustRankPrivateEnterprise:
		return "VERIFIED_OR_ENTERPRISE_SIGNED"
	default:
		return "ANY_APPROVED"
	}
}

// maxRelaxedPluginTrustEnv resolves the instance ceiling tier.
// Tests override it; production reads the environment.
var maxRelaxedPluginTrustEnv = func() string {
	return os.Getenv("TANPOPO_MAX_RELAXED_PLUGIN_TRUST")
}

// instanceTrustCeilingRank returns the configured ceiling rank.
// Unset defaults to UNVERIFIED (rank 5, maximally permissive
// ceiling per Mode A default); an invalid value fails closed to
// OFFICIAL (rank 1) so a misconfigured ceiling never relaxes.
func instanceTrustCeilingRank() int {
	raw := strings.TrimSpace(maxRelaxedPluginTrustEnv())
	if raw == "" {
		return trustRankUnverified
	}
	rank, ok := extensionTrustTierRank(raw)
	if !ok {
		return trustRankOfficial
	}
	return rank
}

// enforceExtensionTrustCeiling validates a requested
// min_plugin_trust value and its instance-ceiling rank. On
// failure it writes the canonical error envelope (400 invalid or
// 403 ceiling) and returns ok=false. On success it returns the
// stored-domain value.
func enforceExtensionTrustCeiling(w http.ResponseWriter, r *http.Request, requested string) (string, bool) {
	rank, ok := extensionTrustTierRank(requested)
	if !ok {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid min_plugin_trust", false, nil)
		return "", false
	}
	if rank > instanceTrustCeilingRank() {
		writeErrorEnvelope(w, r, http.StatusForbidden, "instance_trust_ceiling_exceeded", "permission_error", "requested min_plugin_trust exceeds instance trust ceiling (--max-relaxed-plugin-trust)", false, nil)
		return "", false
	}
	return storedMinTrustForRank(rank), true
}
