// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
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

func TestPublisherStage1BindingAndPendingReview(t *testing.T) {
	t.Parallel()
	// Wrong issuer host shape blocks even with all fields present.
	sub := validPublisherSubmission()
	sub.OIDCIssuer = "https://github.example.com"
	if stageStatus(t, RunPublisherValidation(sub), 1).Status != "BLOCKED" {
		t.Fatal("lookalike issuer host must block stage 1")
	}
	// Subject not naming the package blocks.
	sub = validPublisherSubmission()
	sub.OIDCSubject = "repo:vendor/other:ref:refs/tags/v1"
	if stageStatus(t, RunPublisherValidation(sub), 1).Status != "BLOCKED" {
		t.Fatal("subject without package binding must block stage 1")
	}
	// DNS TXT must name the scoped namespace.
	sub = validPublisherSubmission()
	sub.OIDCIssuer, sub.OIDCSubject, sub.FulcioCertRef, sub.RekorLogIndex = "", "", "", 0
	sub.DNSTXTDomain = "vendor.example.com"
	sub.DNSTXTRecord = "tanpopo-challenge=other-namespace"
	if stageStatus(t, RunPublisherValidation(sub), 1).Status != "BLOCKED" {
		t.Fatal("DNS record without scope must block stage 1")
	}
	sub.DNSTXTRecord = "_tanpopo-challenge.vendor.example.com tanpopo-verify=@vendor"
	if stageStatus(t, RunPublisherValidation(sub), 1).Status != "PASS" {
		t.Fatalf("DNS record naming scope must pass stage 1: %+v", RunPublisherValidation(sub).Stages[0])
	}
	// Stable non-patch verdict is pending human review, not approval.
	sub = validPublisherSubmission()
	sub.IsPatchRelease = false
	sub.DeltaPEmpty = false
	rep := RunPublisherValidation(sub)
	if rep.Verdict != "APPROVED_PENDING_REVIEW" || !rep.RequiresHumanReview || rep.AutoPromote {
		t.Fatalf("expected APPROVED_PENDING_REVIEW, got verdict=%s auto=%v review=%v", rep.Verdict, rep.AutoPromote, rep.RequiresHumanReview)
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
	// Waivers exceeding reported counts are inconsistent evidence -> block.
	sub = validPublisherSubmission()
	sub.CriticalCVEs = 1
	sub.WaivedCVEs = 5
	rep = RunPublisherValidation(sub)
	if stageStatus(t, rep, 6).Status != "BLOCKED" {
		t.Fatalf("over-waived CVE evidence must block stage 6: %+v", rep.Stages[5])
	}
	sub = validPublisherSubmission()
	sub.CriticalCVEs = 0
	sub.HighCVEs = 2
	sub.WaivedCVEs = 2
	rep = RunPublisherValidation(sub)
	if rep.Verdict != "APPROVED" {
		t.Fatalf("fully waived CVEs must not block: %+v", rep.Stages[5])
	}
}

// TestYankDialectLiterals pins the C1 fix: yank SQL must use dialect
// boolean literals (TRUE on PG, 1 on SQLite), never hard-coded integers.
func TestYankDialectLiterals(t *testing.T) {
	t.Parallel()
	if got := port.BoolExpr(port.DialectPostgres, true); got != "TRUE" {
		t.Fatalf("PG yank literal = %q, want TRUE", got)
	}
	if got := port.BoolExpr(port.DialectSQLite, true); got != "1" {
		t.Fatalf("SQLite yank literal = %q, want 1", got)
	}
	if v := port.BoolVal(port.DialectPostgres, true); v != true {
		t.Fatalf("PG BoolVal(true) = %v (%T), want bool true", v, v)
	}
	if v := port.BoolVal(port.DialectSQLite, true); v != 1 {
		t.Fatalf("SQLite BoolVal(true) = %v, want 1", v)
	}
}

func TestSQLStoreYankRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	store, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "registry_yank.db"), NowMs: func() int64 { return now.UnixMilli() }})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := NewSQLStore(store.RawDB(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("c", 64)
	entries := []IndexEntry{{PackageSlug: "@vendor/exporter", Version: "1.0.1", Digest: digest, OCIURI: "oci://reg/exporter@sha256:" + digest, TrustTier: "VERIFIED_PARTNER"}}
	if err := reg.ApplyIndexFeed(ctx, 1, now.Add(time.Hour), entries); err != nil {
		t.Fatal(err)
	}
	if err := reg.MarkYanked(ctx, "@vendor/exporter", "1.0.1"); err != nil {
		t.Fatalf("MarkYanked: %v", err)
	}
	cached, _, err := reg.CachedIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cached) != 1 || !cached[0].Yanked {
		t.Fatalf("expected durable yanked row, got %+v", cached)
	}
	if err := reg.MarkYanked(ctx, "@vendor/missing", "9.9.9"); !errors.Is(err, ErrIndexEntryNotFound) {
		t.Fatalf("expected ErrIndexEntryNotFound, got %v", err)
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
