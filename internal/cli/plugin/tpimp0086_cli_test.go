// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package plugin_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	plugin "github.com/nguywnben/tanpopo/internal/cli/plugin"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
)

func TestPluginInitLangCategoryProfileAndDev(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "rust-tool-cli")
	out, stderr, code := runPluginCLI(t, "--output", "json", "init", "rust-tool-cli",
		"--tier", "wasm", "--dir", workDir, "--sdk-lang", "rust", "--category", "TOOL_CONNECTOR")
	if code != 0 {
		t.Fatalf("init --lang rust failed: code=%d stderr=%s out=%s", code, stderr, out)
	}
	var initRes testharness.ScaffoldResult
	if err := json.Unmarshal([]byte(out), &initRes); err != nil {
		t.Fatalf("decode init json: %v", err)
	}
	if initRes.Lang != "rust" || initRes.Category != "TOOL_CONNECTOR" {
		t.Fatalf("unexpected init result: %+v", initRes)
	}
	for _, rel := range []string{"tanpopo.sdk.json", filepath.Join("src", "lib.rs")} {
		if _, err := os.Stat(filepath.Join(workDir, rel)); err != nil {
			t.Fatalf("expected %s: %v", rel, err)
		}
	}

	out, stderr, code = runPluginCLI(t, "--output", "json", "profile", workDir, "--iterations", "2")
	if code != 0 {
		t.Fatalf("profile failed: code=%d stderr=%s out=%s", code, stderr, out)
	}
	var prof testharness.ProfileReport
	if err := json.Unmarshal([]byte(out), &prof); err != nil {
		t.Fatalf("decode profile json: %v", err)
	}
	if len(prof.Operations) == 0 || prof.MemoryCeilingBytes <= 0 {
		t.Fatalf("unexpected profile report: %+v", prof)
	}

	out, stderr, code = runPluginCLI(t, "dev", workDir, "--once")
	if code != 0 {
		t.Fatalf("dev --once failed: code=%d stderr=%s out=%s", code, stderr, out)
	}
	if !strings.Contains(out, "LOCALES") {
		t.Fatalf("dev output missing locale lint:\n%s", out)
	}
}

func TestPluginPackStampsSDKProfileIntoEnvelope(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "rust-tool-pack")
	if _, stderr, code := runPluginCLI(t, "init", "rust-tool-pack",
		"--tier", "wasm", "--dir", workDir, "--sdk-lang", "rust", "--category", "TOOL_CONNECTOR"); code != 0 {
		t.Fatalf("init failed: code=%d stderr=%s", code, stderr)
	}
	tpkgPath := filepath.Join(t.TempDir(), "bundle.tpkg")
	if _, stderr, code := runPluginCLI(t, "pack", workDir, "-o", tpkgPath); code != 0 {
		t.Fatalf("pack failed: code=%d stderr=%s", code, stderr)
	}
	raw, err := os.ReadFile(tpkgPath)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := tpkg.VerifyArchive(bytes.NewReader(raw), tpkg.VerifyOptions{SkipSignatureVerification: true})
	if err != nil {
		t.Fatalf("verify packed: %v", err)
	}
	// SEC-0086-M2: pack must not overwrite the manifest-derived envelope
	// category with the self-declared sdk.json category.
	if verified.Manifest.Category != "PROVIDER_ADAPTER" {
		t.Fatalf("envelope category = %q, want manifest-derived PROVIDER_ADAPTER", verified.Manifest.Category)
	}
	if !strings.Contains(verified.Manifest.SDKProfile, "rust") {
		t.Fatalf("envelope sdk_profile = %q, want rust stamp", verified.Manifest.SDKProfile)
	}
	if verified.Manifest.ABIVersion != "1.1" {
		t.Fatalf("envelope abi_version = %q, want 1.1", verified.Manifest.ABIVersion)
	}
}

func TestPluginTestFuzzDurationCapped(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "fuzz-cap")
	if _, stderr, code := runPluginCLI(t, "init", "fuzz-cap", "--tier", "wasm", "--dir", workDir); code != 0 {
		t.Fatalf("init failed: code=%d stderr=%s", code, stderr)
	}
	_, _, code := runPluginCLI(t, "test", workDir, "--fuzz", "999h")
	if code != testharness.ExitValidation {
		t.Fatalf("expected validation exit for over-cap --fuzz, got %d", code)
	}
}

// CR C1 regression: the real binary mounts plugin under a root carrying
// the persistent --lang locale flag (cmd/tanpopo/main.go). The SDK
// language flag must not collide with it.
func TestPluginInitSdkLangUnderLocaleRoot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var outFmt, locale string
	root := &cobra.Command{Use: "tanpopo", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().StringVar(&outFmt, "output", "table", "")
	root.PersistentFlags().StringVar(&locale, "lang", "auto", "locale")
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.AddCommand(plugin.NewCommand(plugin.Options{
		OutputFormat: &outFmt,
		Stdout:       &stdout,
		Stderr:       &stderr,
	}))
	workDir := filepath.Join(t.TempDir(), "sdk-lang-root")
	root.SetArgs([]string{"plugin", "init", "sdk-lang-root", "--tier", "wasm", "--dir", workDir, "--sdk-lang", "rust", "--category", "TOOL_CONNECTOR"})
	if err := root.Execute(); err != nil {
		t.Fatalf("init --sdk-lang under locale root failed: %v stderr=%s", err, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(workDir, "src", "lib.rs")); err != nil {
		t.Fatalf("expected rust starter: %v", err)
	}
}
