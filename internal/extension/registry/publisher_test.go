// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"strings"
	"testing"
)

func validPublisherSubmission() PublisherSubmission {
	merkle := strings.Repeat("a", 64)
	return PublisherSubmission{
		PackageSlug:              "@vendor/exporter",
		Version:                  "1.0.1",
		Channel:                  "stable",
		IsPatchRelease:           true,
		DeltaPEmpty:              true,
		OIDCIssuer:               "https://token.actions.githubusercontent.com",
		OIDCSubject:              "repo:vendor/exporter:ref:refs/tags/v1.0.1",
		FulcioCertRef:            "fulcio:cert:123",
		RekorLogIndex:            42,
		ManifestValid:            true,
		SPDXLicense:              "Apache-2.0",
		BuiltTreeMerkleSHA256:    merkle,
		ExpectedTreeMerkleSHA256: merkle,
		CassetteCategories:       append([]string(nil), RequiredConformanceCategories...),
		FuzzSeconds:              45,
		SBOMFormat:               "CycloneDX-1.6",
	}
}

func stageStatus(t *testing.T, rep PublisherValidationReport, stage int) PublisherStageResult {
	t.Helper()
	for _, s := range rep.Stages {
		if s.Stage == stage {
			return s
		}
	}
	t.Fatalf("stage %d missing in %+v", stage, rep.Stages)
	return PublisherStageResult{}
}

func TestPublisherPositiveAutoPromotesPatch(t *testing.T) {
	t.Parallel()
	rep := RunPublisherValidation(validPublisherSubmission())
	if rep.Verdict != "APPROVED" {
		t.Fatalf("expected APPROVED, got %+v", rep.Stages)
	}
	if !rep.AutoPromote || rep.RequiresHumanReview {
		t.Fatalf("patch with empty Delta-P must auto-promote: %+v", rep)
	}
}

func TestPublisherStage1RejectsPATAndReservedSpoof(t *testing.T) {
	t.Parallel()
	sub := validPublisherSubmission()
	sub.StaticPATPresent = true
	rep := RunPublisherValidation(sub)
	if rep.Verdict != "BLOCKED" || stageStatus(t, rep, 1).Status != "BLOCKED" {
		t.Fatalf("static PAT must block stage 1: %+v", rep.Stages[0])
	}
	sub = validPublisherSubmission()
	sub.PackageSlug = "@tanpopo/custom"
	sub.OfflineRootAttested = false
	rep = RunPublisherValidation(sub)
	if stageStatus(t, rep, 1).Status != "BLOCKED" {
		t.Fatalf("@tanpopo spoof without root keys must block stage 1: %+v", rep.Stages[0])
	}
	sub = validPublisherSubmission()
	sub.OIDCIssuer, sub.OIDCSubject, sub.FulcioCertRef, sub.RekorLogIndex = "", "", "", 0
	rep = RunPublisherValidation(sub)
	if stageStatus(t, rep, 1).Status != "BLOCKED" {
		t.Fatalf("missing OIDC bundle must block stage 1: %+v", rep.Stages[0])
	}
}

func TestPublisherStage2BlocksSockOpenAndCookieScraping(t *testing.T) {
	t.Parallel()
	sub := validPublisherSubmission()
	sub.WasmImportSymbols = []string{"fd_write", "sock_open"}
	rep := RunPublisherValidation(sub)
	if stageStatus(t, rep, 2).Status != "BLOCKED" {
		t.Fatalf("sock_open must block stage 2: %+v", rep.Stages[1])
	}
	if len(rep.ReproductionCommands) == 0 {
		t.Fatal("blocked reports must carry reproduction commands")
	}
	sub = validPublisherSubmission()
	sub.EgressHosts = []string{"chatgpt.com"}
	sub.LintNotes = []string{"collect session cookie from chatgpt.com/backend-api"}
	rep = RunPublisherValidation(sub)
	if stageStatus(t, rep, 2).Status != "BLOCKED" {
		t.Fatalf("DEC-004 cookie scraping must block stage 2: %+v", rep.Stages[1])
	}
}

func TestPublisherStage4BlocksNonReproducibleBuild(t *testing.T) {
	t.Parallel()
	sub := validPublisherSubmission()
	sub.BuiltTreeMerkleSHA256 = strings.Repeat("b", 64)
	rep := RunPublisherValidation(sub)
	if rep.Verdict != "BLOCKED" || stageStatus(t, rep, 4).Status != "BLOCKED" {
		t.Fatalf("non-reproducible build must block stage 4: %+v", rep.Stages)
	}
}

func TestPublisherStage6BlocksCriticalCVEAndShortFuzz(t *testing.T) {
	t.Parallel()
	sub := validPublisherSubmission()
	sub.CriticalCVEs = 1
	rep := RunPublisherValidation(sub)
	if stageStatus(t, rep, 6).Status != "BLOCKED" {
		t.Fatalf("unwaived Critical CVE must block stage 6: %+v", rep.Stages[5])
	}
	sub = validPublisherSubmission()
	sub.FuzzSeconds = 10
	rep = RunPublisherValidation(sub)
	if stageStatus(t, rep, 6).Status != "BLOCKED" {
		t.Fatalf("short fuzz must block stage 6: %+v", rep.Stages[5])
	}
	sub = validPublisherSubmission()
	sub.WaivedCVEs = sub.CriticalCVEs
	sub.CriticalCVEs = 0
	sub.HighCVEs = 2
	sub.WaivedCVEs = 2
	rep = RunPublisherValidation(sub)
	if rep.Verdict != "APPROVED" {
		t.Fatalf("fully waived CVEs must not block: %+v", rep.Stages[5])
	}
}

func TestYankKeepsPinnedDigestResolvable(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("c", 64)
	entries := []IndexEntry{
		{PackageSlug: "@vendor/exporter", Version: "1.0.0", Digest: strings.Repeat("b", 64), OCIURI: "oci://reg/exporter@sha256:" + strings.Repeat("b", 64)},
		{PackageSlug: "@vendor/exporter", Version: "1.0.1", Digest: digest, OCIURI: "oci://reg/exporter@sha256:" + digest},
	}
	entries[0] = YankIndexEntry(entries[0])
	if _, ok := LatestResolvable(entries, "@vendor/exporter"); !ok {
		t.Fatal("latest non-yanked must resolve")
	}
	latest, _ := LatestResolvable(entries, "@vendor/exporter")
	if latest.Version != "1.0.1" {
		t.Fatalf("yanked 1.0.0 must not be latest, got %s", latest.Version)
	}
	pinned, ok := LookupPinnedArtifact(entries, "@vendor/exporter", "1.0.0", strings.Repeat("b", 64))
	if !ok || !pinned.Yanked {
		t.Fatalf("yanked pin must remain fetchable: %+v ok=%v", pinned, ok)
	}
}
