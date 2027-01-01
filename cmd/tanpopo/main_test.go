// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTanpopoRootCLIPluginFlow(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--version"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "tanpopo version") {
		t.Fatalf("--version unexpected: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	if code := run([]string{"--version", "--output", "json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("JSON version output failed: code=%d out=%q", code, stdout.String())
	}
	var versionResult map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &versionResult); err != nil || versionResult["version"] == "" {
		t.Fatalf("version JSON contract failed: %q err=%v", stdout.String(), err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"unknown-cmd"}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit code 2 on unknown command, got %d", code)
	}

	workDir := filepath.Join(t.TempDir(), "e2e-plugin")
	for _, args := range [][]string{
		{"plugin", "init", "e2e-plugin", "--tier", "declarative", "--dir", workDir},
		{"plugin", "validate", workDir},
		{"plugin", "test", workDir},
		{"plugin", "pack", workDir},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("command %v failed with code=%d: out=%q err=%q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestTanpopoRootSupportBundleCommand(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join(t.TempDir(), "diagnostic.tar.gz")
	var stdout, stderr bytes.Buffer
	code := run([]string{"support-bundle", "--root", root, "-o", output, "--output", "json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("support-bundle failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("bundle missing: %v", err)
	}
	var result map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result["archive"] != output {
		t.Fatalf("support-bundle JSON contract failed: output=%q err=%v", stdout.String(), err)
	}
}

// TP-IMP-0093 R1 (A2 test sibling): DOC-12 §1.1 targeting globals are
// persistent on the root command and the registered doctor is the owned
// 48-code ops doctor.
func TestTanpopoRootTargetingGlobalsAndOpsDoctor(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("root --help failed: code=%d err=%q", code, stderr.String())
	}
	for _, flag := range []string{"--profile", "--admin-url", "--org", "--project", "--env", "--output", "--lang"} {
		if !strings.Contains(stdout.String(), flag) {
			t.Fatalf("root help missing global flag %s: %q", flag, stdout.String())
		}
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"doctor", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("doctor --help failed: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}
	for _, flag := range []string{"--live-probe", "--check-fips-readiness", "--pg-dsn-file", "--json"} {
		if !strings.Contains(stdout.String(), flag) {
			t.Fatalf("doctor help missing ops-doctor flag %s: %q", flag, stdout.String())
		}
	}
}

// TP-IMP-0093 R6 (A2 test sibling): serve exposes --storage-engine and
// --data-dir with env-seeded defaults identical to effective env defaults.
func TestServeFlagsStorageEngineAndDataDirDefaults(t *testing.T) {
	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgres")
	t.Setenv("TANPOPO_DATA_DIR", "/tmp/tanpopo-0093-data")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"serve", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve --help failed: code=%d err=%q", code, stderr.String())
	}
	for _, want := range []string{"--storage-engine", "--data-dir", `default "postgres"`, "/tmp/tanpopo-0093-data"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("serve help missing %q: %q", want, stdout.String())
		}
	}
}
