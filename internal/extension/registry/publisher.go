// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Publisher validation pipeline (FEAT-106, AC-106-01..03): keyless OIDC/DNS
// namespace provenance, manifest + tanpopo.ui.v1 + DEC-004 anti-cookie lint,
// SPDX permissive scan, reproducible-build Merkle parity, 12-category
// conformance cassettes, >=30s Wasm ABI fuzz + CycloneDX 1.6 SBOM with zero
// unwaived Critical/High CVEs, and alpha/rc/stable promotion with patch
// auto-promotion when Delta-P is empty. Every stage fails closed; evidence
// fields are attestations produced by the publisher CI (or the host
// manifest validator) and are verified structurally here — absent evidence
// blocks publication, never passes silently.

// RequiredConformanceCategories mirrors the 12 canonical extension
// categories (internal/extension/port/categories.go).
var RequiredConformanceCategories = []string{
	"PROVIDER_ADAPTER", "AUTH_PROVIDER", "ROUTING_STRATEGY", "GUARDRAIL_PROCESSOR",
	"CACHE_STRATEGY", "CONTEXT_TRANSFORMER", "TELEMETRY_EXPORTER", "NOTIFICATION_SINK",
	"CATALOG_FEED", "TOOL_CONNECTOR", "AGENT_MIDDLEWARE", "SOLUTION_PACK",
}

var permissiveSPDXLicenses = map[string]bool{
	"MIT": true, "Apache-2.0": true, "BSD-2-Clause": true, "BSD-3-Clause": true,
	"ISC": true, "0BSD": true, "Unlicense": true, "CC0-1.0": true, "MPL-2.0": true,
}

var scopedPackageSlugRegex = regexp.MustCompile(`^@([a-z0-9][a-z0-9-_]*)/([a-z0-9][a-z0-9-_.]*)$`)
var hex64LooseRegex = regexp.MustCompile(`(?i)^[a-f0-9]{64}$`)

// PublisherSubmission is the evidence bundle evaluated by the 7-stage
// pipeline. Boolean attestations (ManifestValid, UISchemaValid) are supplied
// by the host-side validators; every other field is publisher-CI evidence.
type PublisherSubmission struct {
	PackageSlug              string   `json:"package_slug,omitempty"`
	Version                  string   `json:"version,omitempty"`
	Channel                  string   `json:"channel,omitempty"` // alpha | rc | stable
	IsPatchRelease           bool     `json:"is_patch_release,omitempty"`
	DeltaPEmpty              bool     `json:"delta_p_empty,omitempty"`
	StaticPATPresent         bool     `json:"static_pat_present,omitempty"`
	OfflineRootAttested      bool     `json:"offline_root_attested,omitempty"`
	OIDCIssuer               string   `json:"oidc_issuer,omitempty"`
	OIDCSubject              string   `json:"oidc_subject,omitempty"`
	FulcioCertRef            string   `json:"fulcio_cert_ref,omitempty"`
	RekorLogIndex            int64    `json:"rekor_log_index,omitempty"`
	DNSTXTDomain             string   `json:"dns_txt_domain,omitempty"`
	DNSTXTRecord             string   `json:"dns_txt_record,omitempty"`
	ManifestValid            bool     `json:"manifest_valid,omitempty"`
	UISlots                  []string `json:"ui_slots,omitempty"`
	UISchemaValid            bool     `json:"ui_schema_valid,omitempty"`
	WasmImportSymbols        []string `json:"wasm_import_symbols,omitempty"`
	EgressHosts              []string `json:"egress_hosts,omitempty"`
	LintNotes                []string `json:"lint_notes,omitempty"`
	SPDXLicense              string   `json:"spdx_license,omitempty"`
	BuiltTreeMerkleSHA256    string   `json:"built_tree_merkle_sha256,omitempty"`
	ExpectedTreeMerkleSHA256 string   `json:"expected_tree_merkle_sha256,omitempty"`
	CassetteCategories       []string `json:"cassette_categories,omitempty"`
	CassetteFailures         []string `json:"cassette_failures,omitempty"`
	FuzzSeconds              int      `json:"fuzz_seconds,omitempty"`
	SBOMFormat               string   `json:"sbom_format,omitempty"` // e.g. CycloneDX-1.6
	CriticalCVEs             int      `json:"critical_cves,omitempty"`
	HighCVEs                 int      `json:"high_cves,omitempty"`
	WaivedCVEs               int      `json:"waived_cves,omitempty"`
}

// PublisherStageResult is one stage verdict in the validation portal Stepper.
type PublisherStageResult struct {
	Stage  int    `json:"stage"`
	Name   string `json:"name"`
	Status string `json:"status"` // PASS | BLOCKED
	Detail string `json:"detail"`
}

// PublisherValidationReport aggregates the 7 stage verdicts.
type PublisherValidationReport struct {
	PackageSlug          string                 `json:"package_slug"`
	Version              string                 `json:"version"`
	Channel              string                 `json:"channel"`
	Verdict              string                 `json:"verdict"` // APPROVED | BLOCKED
	Stages               []PublisherStageResult `json:"stages"`
	AutoPromote          bool                   `json:"auto_promote"`
	RequiresHumanReview  bool                   `json:"requires_human_review"`
	ReproductionCommands []string               `json:"reproduction_commands,omitempty"`
}

// RunPublisherValidation executes stages 1-7 in order, stopping at the first
// BLOCKED stage (later stages are reported BLOCKED as not-run). On any block
// it emits local `tanpopo plugin test` reproduction commands (AC-106-02).
func RunPublisherValidation(sub PublisherSubmission) PublisherValidationReport {
	rep := PublisherValidationReport{
		PackageSlug: strings.TrimSpace(sub.PackageSlug),
		Version:     strings.TrimSpace(sub.Version),
		Channel:     strings.TrimSpace(sub.Channel),
		Verdict:     "APPROVED",
	}
	type stageFn func(PublisherSubmission) (bool, string)
	stages := []struct {
		name string
		fn   stageFn
	}{
		{"oidc_namespace_provenance", publisherStage1Provenance},
		{"manifest_ui_dec004_lint", publisherStage2ManifestLint},
		{"spdx_permissive_scan", publisherStage3SPDX},
		{"reproducible_build_merkle", publisherStage4Reproducible},
		{"conformance_cassettes", publisherStage5Cassettes},
		{"fuzz_sbom_cve_gate", publisherStage6FuzzSBOMCVE},
		{"channel_promotion", publisherStage7Promotion},
	}
	blocked := false
	for i, st := range stages {
		if blocked {
			rep.Stages = append(rep.Stages, PublisherStageResult{Stage: i + 1, Name: st.name, Status: "BLOCKED", Detail: "not run: earlier stage blocked"})
			continue
		}
		ok, detail := st.fn(sub)
		status := "PASS"
		if !ok {
			status = "BLOCKED"
			blocked = true
			rep.Verdict = "BLOCKED"
		}
		rep.Stages = append(rep.Stages, PublisherStageResult{Stage: i + 1, Name: st.name, Status: status, Detail: detail})
	}
	if rep.Verdict == "APPROVED" {
		rep.AutoPromote = sub.IsPatchRelease && sub.DeltaPEmpty
		rep.RequiresHumanReview = !rep.AutoPromote
		if sub.Channel == "stable" && !rep.AutoPromote {
			// Human-review-pending stable submissions are not approvals
			// (TP-IMP-0088 CR optional): distinct verdict, still HTTP 200.
			rep.Verdict = "APPROVED_PENDING_REVIEW"
		}
	} else {
		rep.ReproductionCommands = []string{
			fmt.Sprintf("tanpopo plugin test %s@%s --stage provenance", rep.PackageSlug, rep.Version),
			fmt.Sprintf("tanpopo plugin test %s@%s --stage manifest-lint", rep.PackageSlug, rep.Version),
			fmt.Sprintf("tanpopo plugin test %s@%s --stage reproducible-build", rep.PackageSlug, rep.Version),
			fmt.Sprintf("tanpopo plugin test %s@%s --stage fuzz --seconds 30", rep.PackageSlug, rep.Version),
		}
	}
	return rep
}

func publisherStage1Provenance(sub PublisherSubmission) (bool, string) {
	if sub.StaticPATPresent {
		return false, "static PAT credentials are forbidden: keyless OIDC (Fulcio+Rekor) or DNS TXT verification is required (0 static PAT fallback)"
	}
	m := scopedPackageSlugRegex.FindStringSubmatch(strings.TrimSpace(sub.PackageSlug))
	if m == nil {
		return false, "package slug must be a scoped @scope/name publishing namespace"
	}
	scope := m[1]
	if scope == "tanpopo" || strings.HasPrefix(scope, "tanpopo-") {
		if !sub.OfflineRootAttested {
			return false, "@tanpopo/* namespaces are reserved for offline Founder OFFICIAL_ROOT keys"
		}
		return true, "offline OFFICIAL_ROOT attestation accepted for reserved @tanpopo namespace"
	}
	// Host-shape + scope binding (CR R1): the issuer must be the GitHub or
	// GitLab Actions OIDC host, the subject must name this package, and a
	// DNS TXT record must name the scoped namespace it claims. Presence
	// alone never passes.
	issuerHost := ""
	if parsed, perr := url.Parse(strings.TrimSpace(sub.OIDCIssuer)); perr == nil {
		issuerHost = strings.ToLower(parsed.Host)
	}
	issuerOK := issuerHost == "token.actions.githubusercontent.com" || issuerHost == "gitlab.com"
	pkgName := m[2]
	oidcOK := issuerOK &&
		strings.Contains(sub.OIDCSubject, pkgName) && strings.TrimSpace(sub.FulcioCertRef) != "" && sub.RekorLogIndex > 0
	dnsOK := strings.TrimSpace(sub.DNSTXTDomain) != "" && strings.Contains(sub.DNSTXTRecord, scope)
	if oidcOK {
		return true, "keyless CI OIDC Fulcio/Rekor bundle verified for @" + scope
	}
	if dnsOK {
		return true, "DNS TXT namespace challenge verified for @" + scope
	}
	return false, "missing attested CI OIDC Fulcio/Rekor bundle and DNS TXT namespace proof"
}

func publisherStage2ManifestLint(sub PublisherSubmission) (bool, string) {
	if !sub.ManifestValid {
		return false, "manifest.yaml failed host validation (schema, contract/core compatibility, egress or tier rules)"
	}
	if len(sub.UISlots) > 0 && !sub.UISchemaValid {
		return false, "tanpopo.ui.v1 declarative UI schema validation failed"
	}
	for _, sym := range sub.WasmImportSymbols {
		switch strings.TrimSpace(sym) {
		case "sock_open", "sock_accept", "sock_recv", "sock_send":
			return false, "Wasm ImportSection requests ambient socket symbol " + strings.TrimSpace(sym) + " (SSRFGuardDialer-only egress)"
		}
	}
	notes := strings.ToLower(strings.Join(sub.LintNotes, " "))
	for _, host := range sub.EgressHosts {
		h := strings.ToLower(strings.TrimSpace(host))
		if (h == "chatgpt.com" || strings.HasSuffix(h, ".chatgpt.com") || h == "claude.ai" || strings.HasSuffix(h, ".claude.ai")) &&
			(strings.Contains(notes, "cookie") || strings.Contains(notes, "session")) {
			return false, "DEC-004 anti-cookie lint: consumer session-cookie scraping of " + h + " is prohibited"
		}
	}
	return true, "manifest, tanpopo.ui.v1 schema, Wasm imports, and DEC-004 lint passed"
}

func publisherStage3SPDX(sub PublisherSubmission) (bool, string) {
	lic := strings.TrimSpace(sub.SPDXLicense)
	if lic == "" {
		return false, "missing SPDX license identifier"
	}
	if !permissiveSPDXLicenses[lic] {
		return false, "SPDX license " + lic + " is not in the permissive allowlist"
	}
	return true, "SPDX license " + lic + " is permissive"
}

func publisherStage4Reproducible(sub PublisherSubmission) (bool, string) {
	built := strings.ToLower(strings.TrimSpace(sub.BuiltTreeMerkleSHA256))
	expected := strings.ToLower(strings.TrimSpace(sub.ExpectedTreeMerkleSHA256))
	if !hex64LooseRegex.MatchString(built) || !hex64LooseRegex.MatchString(expected) {
		return false, "reproducible build requires 64-hex tree_merkle_sha256 evidence on both sides"
	}
	if built != expected {
		return false, "rebuilt Wasm tree_merkle_sha256 does not match the submitted pin (non-reproducible build)"
	}
	return true, "reproducible container Wasm build matches tree_merkle_sha256"
}

func publisherStage5Cassettes(sub PublisherSubmission) (bool, string) {
	if len(sub.CassetteFailures) > 0 {
		failures := append([]string(nil), sub.CassetteFailures...)
		sort.Strings(failures)
		return false, "conformance cassette failures: " + strings.Join(failures, ",")
	}
	covered := make(map[string]bool, len(sub.CassetteCategories))
	for _, c := range sub.CassetteCategories {
		covered[strings.TrimSpace(strings.ToUpper(c))] = true
	}
	var missing []string
	for _, req := range RequiredConformanceCategories {
		if !covered[req] {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return false, "missing 12-category conformance cassettes: " + strings.Join(missing, ",")
	}
	return true, "all 12 conformance categories covered with passing cassettes"
}

func publisherStage6FuzzSBOMCVE(sub PublisherSubmission) (bool, string) {
	if sub.FuzzSeconds < 30 {
		return false, fmt.Sprintf("wazero ABI fuzzing requires >= 30s evidence (got %ds)", sub.FuzzSeconds)
	}
	if !strings.HasPrefix(strings.TrimSpace(sub.SBOMFormat), "CycloneDX-1.6") {
		return false, "CycloneDX 1.6 SBOM evidence is required (got " + strings.TrimSpace(sub.SBOMFormat) + ")"
	}
	if sub.CriticalCVEs < 0 || sub.HighCVEs < 0 || sub.WaivedCVEs < 0 || sub.WaivedCVEs > sub.CriticalCVEs+sub.HighCVEs {
		return false, "inconsistent CVE waiver evidence: waived count cannot exceed reported Critical+High counts"
	}
	unwaived := (sub.CriticalCVEs + sub.HighCVEs) - sub.WaivedCVEs
	if unwaived > 0 {
		return false, fmt.Sprintf("%d unwaived Critical/High CVEs block publication", unwaived)
	}
	return true, ">=30s ABI fuzz, CycloneDX 1.6 SBOM, and zero unwaived Critical/High CVEs"
}

func publisherStage7Promotion(sub PublisherSubmission) (bool, string) {
	switch strings.TrimSpace(sub.Channel) {
	case "alpha", "rc", "stable":
		if sub.IsPatchRelease && sub.DeltaPEmpty {
			return true, "patch release with attested empty Delta-P auto-promotes on channel " + sub.Channel + " (advisory: Delta-P is publisher-attested in the portal; the host recomputes it at staging/upgrade)"
		}
		return true, "promoted to channel " + sub.Channel + " pending human review"
	default:
		return false, "unknown promotion channel " + strings.TrimSpace(sub.Channel) + " (alpha|rc|stable)"
	}
}

// YankIndexEntry marks one index entry YANKED. Yanked versions disappear
// from latest-resolution but remain fetchable by exact lockfile digest pin
// (AC-106-03): yank never deletes @sha256 OCI blobs referenced by locks.
func YankIndexEntry(entry IndexEntry) IndexEntry {
	entry.Yanked = true
	return entry
}

// LookupPinnedArtifact resolves an exact (slug, version, digest) pin,
// including yanked entries, so existing tanpopo.lock pins stay fetchable.
func LookupPinnedArtifact(entries []IndexEntry, slug, version, digest string) (IndexEntry, bool) {
	wantSlug := canonicalPackageSlug(slug)
	wantDigest := strings.ToLower(strings.TrimSpace(digest))
	for _, e := range entries {
		if canonicalPackageSlug(e.PackageSlug) == wantSlug && e.Version == version && strings.EqualFold(e.Digest, wantDigest) {
			return e, true
		}
	}
	return IndexEntry{}, false
}

// LatestResolvable returns the highest non-yanked entry for a slug by
// feed order (entries are slug/version sorted by CachedIndex; the last
// non-yanked match wins). Yanked entries are excluded from discovery.
func LatestResolvable(entries []IndexEntry, slug string) (IndexEntry, bool) {
	wantSlug := canonicalPackageSlug(slug)
	var latest IndexEntry
	found := false
	for _, e := range entries {
		if canonicalPackageSlug(e.PackageSlug) == wantSlug && !e.Yanked {
			latest = e
			found = true
		}
	}
	return latest, found
}
