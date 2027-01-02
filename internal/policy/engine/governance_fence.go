// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package engine

import (
	"fmt"
	"net/url"
	"strings"
)

// TP-IMP-0079 governance fences (FEAT-069 / FEAT-073, LC-03): pure,
// deterministic evaluation of sovereign data-residency, HIPAA BAA and
// upstream zero-data-retention (ZDR) routing fences plus the DEC-004
// commercial-ToS / model-license gate. The data-plane enforcement points
// landed in TP-IMP-0061 (broker traps), TP-IMP-0064 (catalog license
// verdicts) and TP-IMP-0073 (resolver residency/ZDR); this evaluator is
// the governance surface those clauses share — fail-closed, first
// denial wins, exact clause diagnostics (BR-073-03).
const (
	DenialCodeResidencyHeaderExceeds = "residency_header_exceeds_policy"
	DenialCodeResidencyUnsatisfied   = "residency_or_compliance_unsatisfied"
	DenialCodeModelLicenseDenied     = "model_license_denied"
	DenialCodeDEC004Prohibited       = "dec004_consumer_endpoint_prohibited"
)

// GovernanceFenceInput carries the target facts a fence decision needs.
// Zero values mean "not required / not present" and never widen a fence:
// a requirement flag only bites when set, and an attestation only counts
// when true.
type GovernanceFenceInput struct {
	// RequestedDataRegion is the client-supplied X-Tanpopo-Data-Region
	// value (monotonic BR-069-03 header); empty when absent.
	RequestedDataRegion string
	// DataRegion is the resolved deployment region token (e.g.
	// "EU_CENTRAL_1", "US_EAST_1", "ON_PREM").
	DataRegion string
	// BAACovered / ZDRVerified are the connection attestations
	// (provider_connections.baa_covered / upstream_zdr_verified).
	BAACovered      bool
	RequireBAA      bool
	ZDRVerified     bool
	RequireZDR      bool
	ModelName       string
	TargetURL       string
	HasCookieHeader bool
	// DomicileJurisdiction vs RestrictedJurisdictions (BR-073-02).
	DomicileJurisdiction    string
	RestrictedJurisdictions []string
	// LicenseClass vs AllowedLicenseClasses (BR-073-02/03). An empty
	// allowed list means unrestricted except the hard non-commercial
	// production fence.
	LicenseClass          string
	AllowedLicenseClasses []string
	// Environment is the environment slug ("env_prod", "env_research", ...).
	Environment string
}

// GovernanceFenceDecision is the deterministic fence verdict. HTTPStatus
// is the canonical status for the denial code (200 when allowed); Code
// is the canonical error code (empty when allowed); Clause names the
// exact governing clause for diagnostics (BR-073-03).
type GovernanceFenceDecision struct {
	Allowed            bool
	Code               string
	HTTPStatus         int
	Clause             string
	Reason             string
	ResolvedDataRegion string
	// InjectStoreFalse is set only for an allowed, ZDR-verified target
	// (AC-069-03).
	InjectStoreFalse bool
}

func governanceDeny(code string, status int, clause, reason string) GovernanceFenceDecision {
	return GovernanceFenceDecision{
		Allowed: false, Code: code, HTTPStatus: status, Clause: clause, Reason: reason,
	}
}

// regionFamily normalizes a region token to its sovereign family:
// EU_CENTRAL_1 / eu-central-1 -> EU, US_EAST_1 -> US, ON_PREM stays
// ON_PREM (on-premises is its own fence, never a cloud family).
func regionFamily(region string) string {
	r := strings.ToUpper(strings.TrimSpace(region))
	r = strings.ReplaceAll(r, "-", "_")
	if r == "" {
		return ""
	}
	if strings.HasPrefix(r, "ON_PREM") || strings.HasPrefix(r, "ONPREM") {
		return "ON_PREM"
	}
	if idx := strings.Index(r, "_"); idx > 0 {
		return r[:idx]
	}
	return r
}

func fenceEUOrOnPrem(region string) bool {
	fam := regionFamily(region)
	return fam == "EU" || fam == "ON_PREM"
}

// fenceTrapModel reports whether the model identifier is a residency
// trap under an EU/ON_PREM fence (BR-069-02): Bedrock "global.*"
// inference profiles and Ollama "*:cloud" relays. Matching is
// case-insensitive and percent-decode tolerant, mirroring the broker.
func fenceTrapModel(model, region string) bool {
	if !fenceEUOrOnPrem(region) {
		return false
	}
	m := strings.ToLower(strings.TrimSpace(model))
	if un, err := url.PathUnescape(m); err == nil {
		m = un
	}
	if strings.HasPrefix(m, "global.") || strings.Contains(m, "/global.") {
		return true
	}
	return strings.HasSuffix(m, ":cloud")
}

func fenceDEC004Target(rawURL string) bool {
	if strings.TrimSpace(rawURL) == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "chatgpt.com" && !strings.HasSuffix(host, ".chatgpt.com") {
		return false
	}
	path := strings.ToLower(u.Path)
	return path == "/backend-api" || strings.HasPrefix(path, "/backend-api/")
}

func fenceNonCommercialLicense(class string) bool {
	for _, tok := range strings.FieldsFunc(strings.ToUpper(strings.TrimSpace(class)), func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == ' '
	}) {
		if tok == "NC" {
			return true
		}
	}
	return false
}

func fenceProdEnv(env string) bool {
	for _, tok := range strings.FieldsFunc(strings.ToLower(strings.TrimSpace(env)), func(r rune) bool {
		return r == '_' || r == '-' || r == '/' || r == ' ' || r == '.'
	}) {
		if tok == "prod" || tok == "production" {
			return true
		}
	}
	return false
}

func fenceLicenseAllowed(class string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	want := strings.TrimSpace(class)
	for _, a := range allowed {
		if strings.EqualFold(strings.TrimSpace(a), want) {
			return true
		}
	}
	return false
}

// EvaluateGovernanceFence decides the DOM-11 governance fences for one
// target. Denial order is deterministic: DEC-004 consumer-endpoint ban,
// model-license gate, residency-header monotonicity, then the combined
// residency/compliance satisfaction check.
func EvaluateGovernanceFence(in GovernanceFenceInput) GovernanceFenceDecision {
	// 1. DEC-004 non-overridable consumer web-backend & Cookie ban
	// (BR-073-01): never satisfiable by policy or attestation.
	if in.HasCookieHeader {
		return governanceDeny(DenialCodeDEC004Prohibited, 422, "DEC-004",
			"DEC-004 clause: Cookie headers are prohibited on upstream targets (BR-073-01).")
	}
	if fenceDEC004Target(in.TargetURL) {
		return governanceDeny(DenialCodeDEC004Prohibited, 422, "DEC-004",
			"DEC-004 clause: consumer web-backend endpoints (chatgpt.com/backend-api/*) are prohibited (BR-073-01).")
	}

	// 2. Model license gate (BR-073-02): domicile restrictions and
	// license-class pruning, with the hard non-commercial production
	// fence (AC-073-02/03).
	domicile := strings.ToUpper(strings.TrimSpace(in.DomicileJurisdiction))
	for _, restricted := range in.RestrictedJurisdictions {
		if domicile != "" && strings.EqualFold(strings.TrimSpace(restricted), domicile) {
			return governanceDeny(DenialCodeModelLicenseDenied, 403, "BR-073-02",
				fmt.Sprintf("BR-073-02 clause: domicile_jurisdiction %q is restricted by policy (model_license_denied).", domicile))
		}
	}
	licenseClass := strings.TrimSpace(in.LicenseClass)
	if licenseClass != "" {
		if fenceNonCommercialLicense(licenseClass) && fenceProdEnv(in.Environment) {
			return governanceDeny(DenialCodeModelLicenseDenied, 403, "BR-073-02",
				fmt.Sprintf("BR-073-02 clause: non-commercial license class %q is denied in production environments (model_license_denied).", licenseClass))
		}
		if !fenceLicenseAllowed(licenseClass, in.AllowedLicenseClasses) {
			return governanceDeny(DenialCodeModelLicenseDenied, 403, "BR-073-02",
				fmt.Sprintf("BR-073-02 clause: license class %q is outside allowed_model_license_classes (model_license_denied).", licenseClass))
		}
	}

	// 2b. Fail-closed on an unresolved deployment region (BR-069-01):
	// an empty DataRegion can never widen the fence — trap models and
	// header checks below key off it, so omission denies outright
	// (Code Reviewer probe, PR #93).
	depFamily := regionFamily(in.DataRegion)
	if depFamily == "" {
		return governanceDeny(DenialCodeResidencyUnsatisfied, 503, "BR-069-01",
			"BR-069-01 clause: deployment data region is unresolved; residency fence cannot be satisfied (residency_or_compliance_unsatisfied).")
	}

	// 3. Monotonic residency header (BR-069-03): a requested region
	// outside the resolved deployment fence is denied outright.
	reqFamily := regionFamily(in.RequestedDataRegion)
	if reqFamily != "" && depFamily != "" && reqFamily != depFamily {
		return governanceDeny(DenialCodeResidencyHeaderExceeds, 403, "BR-069-03",
			fmt.Sprintf("BR-069-03 clause: requested data region %q exceeds deployment residency fence %q (residency_header_exceeds_policy).", strings.TrimSpace(in.RequestedDataRegion), strings.TrimSpace(in.DataRegion)))
	}

	// 4. Hard compliance satisfaction (BR-069-01/02): trap models and
	// unsatisfied BAA/ZDR requirements prune the target before any
	// credential unwrap or socket dial.
	if fenceTrapModel(in.ModelName, in.DataRegion) {
		return governanceDeny(DenialCodeResidencyUnsatisfied, 503, "BR-069-01",
			fmt.Sprintf("BR-069-01 clause: model %q is a residency trap (global.*/:cloud) under fence %q (residency_or_compliance_unsatisfied).", strings.TrimSpace(in.ModelName), strings.TrimSpace(in.DataRegion)))
	}
	if in.RequireBAA && !in.BAACovered {
		return governanceDeny(DenialCodeResidencyUnsatisfied, 503, "BR-069-01",
			"BR-069-01 clause: HIPAA BAA coverage is required but the connection is not baa_covered (residency_or_compliance_unsatisfied).")
	}
	if in.RequireZDR && !in.ZDRVerified {
		return governanceDeny(DenialCodeResidencyUnsatisfied, 503, "BR-069-01",
			"BR-069-01 clause: upstream zero-data-retention is required but not verified for this connection (residency_or_compliance_unsatisfied).")
	}

	return GovernanceFenceDecision{
		Allowed:            true,
		HTTPStatus:         200,
		ResolvedDataRegion: depFamily,
		InjectStoreFalse:   in.ZDRVerified,
	}
}
