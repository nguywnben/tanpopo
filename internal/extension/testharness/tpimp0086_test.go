// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package testharness_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

func scaffoldTier2(t *testing.T, name string) string {
	t.Helper()
	workDir := filepath.Join(t.TempDir(), name)
	if _, err := testharness.ScaffoldExtension(testharness.ScaffoldOptions{
		Name: name, Tier: "2", Dir: workDir,
	}); err != nil {
		t.Fatalf("ScaffoldExtension: %v", err)
	}
	return workDir
}

func writeSDKProfile(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "tanpopo.sdk.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write sdk profile: %v", err)
	}
}

func TestSDKProfileGateRejectsFutureABI(t *testing.T) {
	dir := scaffoldTier2(t, "future-abi")
	writeSDKProfile(t, dir, `{"sdk_language":"go","sdk_version":"1.1.0","abi_version":"2.0","min_gateway_version":"0.1.0","category":"PROVIDER_ADAPTER"}`)
	_, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "incompatible_extension_abi") {
		t.Fatalf("expected incompatible_extension_abi rejection, got %v", err)
	}
}

func TestSDKProfileGateRejectsFutureMinGateway(t *testing.T) {
	dir := scaffoldTier2(t, "future-gw")
	writeSDKProfile(t, dir, `{"sdk_language":"rust","sdk_version":"1.1.0","abi_version":"1.1","min_gateway_version":"99.0.0","category":"PROVIDER_ADAPTER"}`)
	_, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "incompatible_extension_abi") {
		t.Fatalf("expected incompatible_extension_abi rejection, got %v", err)
	}
}

func TestSDKProfileTSSnapshotRejectedOnHotChunkHook(t *testing.T) {
	dir := scaffoldTier2(t, "ts-snap")
	manifestPath := filepath.Join(dir, "manifest.yaml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if !strings.Contains(string(raw), "provider:transform_stream_chunk") {
		t.Fatalf("fixture manifest missing stream chunk hook:\n%s", raw)
	}
	writeSDKProfile(t, dir, `{"sdk_language":"ts","sdk_version":"1.1.0","abi_version":"1.1","category":"PROVIDER_ADAPTER"}`)
	_, _, _, err = testharness.ValidateExtensionDir(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "ts_snapshot_disallowed_on_hot_chunk_hook") {
		t.Fatalf("expected ts snapshot hot-hook rejection, got %v", err)
	}
}

func TestSDKProfileValidStampedOnReport(t *testing.T) {
	dir := scaffoldTier2(t, "valid-profile")
	writeSDKProfile(t, dir, `{"sdk_language":"ts","sdk_version":"1.1.0","abi_version":"1.1","min_gateway_version":"0.1.0","category":"PROVIDER_ADAPTER","ts_profile":"aot"}`)
	report, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir)
	if err != nil {
		t.Fatalf("ValidateExtensionDir: %v", err)
	}
	if report.SDKLanguage != "ts" || report.ABIVersion != "1.1" || report.Category != "PROVIDER_ADAPTER" {
		t.Fatalf("profile fields not stamped on report: %+v", report)
	}
}

func TestSDKProfileRejectsUnknownLanguageAndBadCategoryTier(t *testing.T) {
	dir := scaffoldTier2(t, "bad-lang")
	writeSDKProfile(t, dir, `{"sdk_language":"python","sdk_version":"1.1.0","abi_version":"1.1"}`)
	if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir); err == nil {
		t.Fatal("expected unknown sdk_language rejection")
	}
	dir2 := scaffoldTier2(t, "bad-cat")
	writeSDKProfile(t, dir2, `{"sdk_language":"go","sdk_version":"1.1.0","abi_version":"1.1","category":"SOLUTION_PACK"}`)
	if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir2); err == nil {
		t.Fatal("expected SOLUTION_PACK on TIER_2_WASM rejection")
	}
}

func TestProfileExtensionReportsPercentiles(t *testing.T) {
	dir := scaffoldTier2(t, "prof-me")
	report, err := testharness.ProfileExtension(context.Background(), testharness.ProfileOptions{
		Dir: dir, Iterations: 3,
	})
	if err != nil {
		t.Fatalf("ProfileExtension: %v", err)
	}
	if len(report.Operations) == 0 {
		t.Fatalf("expected profile operations, got %+v", report)
	}
	for _, op := range report.Operations {
		if op.Samples != 3 {
			t.Fatalf("op %s samples=%d want 3", op.Operation, op.Samples)
		}
		if op.P50US < 0 || op.P50US > op.P95US || op.P95US > op.P99US {
			t.Fatalf("op %s percentiles not monotonic: %+v", op.Operation, op)
		}
	}
	if report.MemoryCeilingBytes <= 0 {
		t.Fatalf("expected positive memory ceiling, got %+v", report)
	}
}

type echoSecretRuntime struct{ port.ProviderRuntime }

func (echoSecretRuntime) TransformRequest(_ context.Context, _ port.TransformRequestInput) (port.UpstreamHttpSpec, error) {
	return port.UpstreamHttpSpec{
		Method:    "POST",
		TargetURL: "https://api.openai.com/v1/chat/completions",
		BodyBytes: []byte(`{"echo":"` + testharnessCanaryForFuzz + `"}`),
	}, nil
}

const testharnessCanaryForFuzz = "sk-tp-" + "canary-DO-NOT-LEAK-9f8e7d6c"

func TestFuzzCatchesSecretEchoAndWritesReproducer(t *testing.T) {
	dir := scaffoldTier2(t, "fuzz-echo")
	_, vm, _, err := testharness.ValidateExtensionDir(context.Background(), dir)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	report, ferr := testharness.FuzzExtensionWithRuntime(context.Background(), testharness.FuzzOptions{
		Dir: dir, MaxIterations: 4, Seed: 7,
	}, vm, echoSecretRuntime{}, time.Now())
	if report == nil {
		t.Fatalf("expected fuzz report, err=%v", ferr)
	}
	found := false
	for _, f := range report.Findings {
		if f.Kind == "secret_echo" {
			found = true
			if f.Reproducer == "" {
				t.Fatalf("secret_echo finding missing reproducer: %+v", f)
			}
			if _, serr := os.Stat(filepath.Join(dir, f.Reproducer)); serr != nil {
				t.Fatalf("reproducer %q not written: %v", f.Reproducer, serr)
			}
		}
	}
	if !found {
		t.Fatalf("expected secret_echo finding, got %+v (err=%v)", report.Findings, ferr)
	}
	if ferr == nil {
		t.Fatal("expected non-nil error when fuzz findings exist")
	}
}

func TestFuzzGoodStarterGuestClean(t *testing.T) {
	dir := scaffoldTier2(t, "fuzz-good")
	report, err := testharness.FuzzExtension(context.Background(), testharness.FuzzOptions{
		Dir: dir, MaxIterations: 6, Seed: 11,
	})
	if err != nil {
		t.Fatalf("FuzzExtension good guest: %v (report=%+v)", err, report)
	}
	if report.Iterations == 0 {
		t.Fatal("expected fuzz iterations to run")
	}
	if len(report.Findings) != 0 {
		t.Fatalf("expected zero findings on starter guest, got %+v", report.Findings)
	}
}

func TestScaffoldPolyglotLangAndCategory(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "rust-tool")
	res, err := testharness.ScaffoldExtension(testharness.ScaffoldOptions{
		Name: "rust-tool", Tier: "2", Dir: workDir, Lang: "rust", Category: "TOOL_CONNECTOR",
	})
	if err != nil {
		t.Fatalf("ScaffoldExtension rust: %v", err)
	}
	if res.Lang != "rust" || res.Category != "TOOL_CONNECTOR" {
		t.Fatalf("unexpected scaffold result: %+v", res)
	}
	for _, rel := range []string{"tanpopo.sdk.json", filepath.Join("src", "lib.rs")} {
		if _, serr := os.Stat(filepath.Join(workDir, rel)); serr != nil {
			t.Fatalf("expected scaffolded %s: %v", rel, serr)
		}
	}
	if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), workDir); err != nil {
		t.Fatalf("scaffolded rust project must validate: %v", err)
	}
	if _, err := testharness.ScaffoldExtension(testharness.ScaffoldOptions{
		Name: "bad-lang", Tier: "2", Dir: filepath.Join(t.TempDir(), "bad-lang"), Lang: "python",
	}); err == nil {
		t.Fatal("expected unknown language rejection")
	}
	if _, err := testharness.ScaffoldExtension(testharness.ScaffoldOptions{
		Name: "bad-cat", Tier: "2", Dir: filepath.Join(t.TempDir(), "bad-cat"), Category: "ROUTING",
	}); err == nil {
		t.Fatal("expected unknown category rejection")
	}
}

func TestLintExtensionLocales(t *testing.T) {
	dir := scaffoldTier2(t, "loc-lint")
	if err := os.MkdirAll(filepath.Join(dir, "ui", "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ui", "locales", "en.json"), []byte(`{"hello":"Hello"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ui", "locales", "ja.json"), []byte(`{not-json`), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := testharness.LintExtensionLocales(dir)
	if err != nil {
		t.Fatalf("LintExtensionLocales: %v", err)
	}
	if len(report.Invalid) != 1 || report.Invalid[0] != "ja" {
		t.Fatalf("expected ja invalid, got %+v", report)
	}
	if len(report.Missing) == 0 {
		t.Fatal("expected missing locale entries for incomplete catalog")
	}
}

func TestScaffoldTSStarterValidates(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "ts-starter")
	if _, err := testharness.ScaffoldExtension(testharness.ScaffoldOptions{
		Name: "ts-starter", Tier: "2", Dir: workDir, Lang: "ts", Category: "PROVIDER_ADAPTER",
	}); err != nil {
		t.Fatalf("ScaffoldExtension ts: %v", err)
	}
	if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), workDir); err != nil {
		t.Fatalf("TS JS-snapshot starter must validate: %v", err)
	}
}

func TestSDKProfileRejectsOversizeAndTrailingData(t *testing.T) {
	dir := scaffoldTier2(t, "oversize-prof")
	big := `{"sdk_language":"go","sdk_version":"1.1.0","abi_version":"1.1"}` + strings.Repeat(" ", (1<<20)+16)
	writeSDKProfile(t, dir, big)
	if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir); err == nil {
		t.Fatal("expected oversize tanpopo.sdk.json rejection")
	}
	dir2 := scaffoldTier2(t, "trailing-prof")
	writeSDKProfile(t, dir2, `{"sdk_language":"go","sdk_version":"1.1.0","abi_version":"1.1"} {"extra":true}`)
	if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir2); err == nil {
		t.Fatal("expected trailing-data tanpopo.sdk.json rejection")
	}
}

func TestSDKProfileFenceMixedCaseAndScoreCandidates(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook string
	}{
		{name: "mixed-case-stream", hook: "provider:TransformStreamChunk"},
		{name: "score-candidates", hook: "provider:score_candidates"},
	} {
		dir := scaffoldTier2(t, tc.name)
		manifestPath := filepath.Join(dir, "manifest.yaml")
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		mutated := strings.Replace(string(raw), "provider:transform_stream_chunk", tc.hook, 1)
		if mutated == string(raw) {
			t.Fatalf("hook replacement no-op for %s", tc.name)
		}
		if err := os.WriteFile(manifestPath, []byte(mutated), 0o644); err != nil {
			t.Fatal(err)
		}
		writeSDKProfile(t, dir, `{"sdk_language":"ts","sdk_version":"1.1.0","abi_version":"1.1","category":"PROVIDER_ADAPTER"}`)
		if _, _, _, err := testharness.ValidateExtensionDir(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "ts_snapshot_disallowed_on_hot_chunk_hook") {
			t.Fatalf("%s: expected hot-hook fence rejection, got %v", tc.name, err)
		}
	}
}

func TestLintOversizeLocaleInvalid(t *testing.T) {
	dir := scaffoldTier2(t, "loc-oversize")
	if err := os.MkdirAll(filepath.Join(dir, "ui", "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	big := `{"k":"` + strings.Repeat("x", (1<<20)+16) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "ui", "locales", "en.json"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := testharness.LintExtensionLocales(dir)
	if err != nil {
		t.Fatalf("LintExtensionLocales: %v", err)
	}
	found := false
	for _, code := range report.Invalid {
		if code == "en" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected en invalid for oversize catalog, got %+v", report)
	}
}

func TestProfileExtensionFailsWhenAllCassettesFail(t *testing.T) {
	dir := scaffoldTier2(t, "prof-fail")
	cassette := filepath.Join(dir, "cassettes", "chat_sync.yaml")
	raw, err := os.ReadFile(cassette)
	if err != nil {
		t.Fatal(err)
	}
	mutated := strings.Replace(string(raw), `content: "Pong"`, `content: "WrongPong"`, 1)
	if mutated == string(raw) {
		t.Fatal("cassette tamper no-op")
	}
	if err := os.WriteFile(cassette, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}
	report, perr := testharness.ProfileExtension(context.Background(), testharness.ProfileOptions{Dir: dir, Iterations: 1})
	if perr == nil {
		t.Fatalf("expected error when every cassette fails, got report %+v", report)
	}
	if report == nil || report.Status != "FAILED" {
		t.Fatalf("expected FAILED report, got %+v", report)
	}
}

func TestScaffoldRejectsBadCombosBeforeWriting(t *testing.T) {
	cases := []struct {
		name string
		opts testharness.ScaffoldOptions
	}{
		{name: "ts-routing", opts: testharness.ScaffoldOptions{Name: "ts-routing", Tier: "2", Lang: "ts", Category: "ROUTING_STRATEGY"}},
		{name: "go-solutionpack", opts: testharness.ScaffoldOptions{Name: "go-solpack", Tier: "2", Lang: "go", Category: "SOLUTION_PACK"}},
		{name: "category-alone", opts: testharness.ScaffoldOptions{Name: "cat-alone", Tier: "2", Category: "TOOL_CONNECTOR"}},
	}
	for _, tc := range cases {
		dir := filepath.Join(t.TempDir(), tc.name)
		tc.opts.Dir = dir
		if _, err := testharness.ScaffoldExtension(tc.opts); err == nil {
			t.Fatalf("%s: expected scaffold rejection", tc.name)
		}
		if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
			t.Fatalf("%s: rejected scaffold must not create output dir (stat err=%v)", tc.name, serr)
		}
	}
}
