// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package envregistry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root %s not found: %v", root, err)
	}
	return root
}

func TestParityHoldsOnRepoTree(t *testing.T) {
	root := repoRoot(t)
	if findings := CheckParity(root); len(findings) != 0 {
		t.Fatalf("env parity findings on repo tree:\n%s", strings.Join(findings, "\n"))
	}
	if findings := CheckDocs(root, "docs/reference/cli-and-env.md"); len(findings) != 0 {
		t.Fatalf("env docs findings:\n%s", strings.Join(findings, "\n"))
	}
}

func syntheticTree(t *testing.T, source string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "cmd", "synth")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func findingsContaining(findings []string, needle string) []string {
	out := []string{}
	for _, finding := range findings {
		if strings.Contains(finding, needle) {
			out = append(out, finding)
		}
	}
	return out
}

func TestSyntheticDirectGetenvFailsParity(t *testing.T) {
	root := syntheticTree(t, "package synth\n\nimport \"os\"\n\nvar _ = os.Getenv(\"TANPOPO_SYNTHETIC_DIRECT\")\n")
	findings := CheckParity(root)
	if hits := findingsContaining(findings, "TANPOPO_SYNTHETIC_DIRECT"); len(hits) == 0 {
		t.Fatalf("direct synthetic Getenv not flagged; findings=%v", findings)
	}
}

func TestSyntheticHelperMediatedReadFailsParity(t *testing.T) {
	root := syntheticTree(t, "package synth\n\nfunc envOr(name, fallback string) string { return fallback }\n\nvar _ = envOr(\"TANPOPO_SYNTHETIC_HELPER\", \"\")\n")
	findings := CheckParity(root)
	if hits := findingsContaining(findings, "TANPOPO_SYNTHETIC_HELPER"); len(hits) == 0 {
		t.Fatalf("helper-mediated synthetic read not flagged; findings=%v", findings)
	}
}

func TestSyntheticAllowlistedTestEnvPasses(t *testing.T) {
	root := syntheticTree(t, "package synth\n\nimport \"os\"\n\nvar _ = os.Getenv(\"TANPOPO_TEST_SYNTHETIC\")\n")
	findings := CheckParity(root)
	if hits := findingsContaining(findings, "TANPOPO_TEST_SYNTHETIC"); len(hits) != 0 {
		t.Fatalf("allowlisted TANPOPO_TEST_* flagged: %v", hits)
	}
}

func TestRegistryEntriesWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, entry := range Entries {
		if seen[entry.Env] {
			t.Fatalf("duplicate registry env %s", entry.Env)
		}
		seen[entry.Env] = true
		if entry.Class != ClassCLI && entry.Class != ClassInternal {
			t.Fatalf("env %s class %q invalid", entry.Env, entry.Class)
		}
		if entry.Class == ClassCLI && entry.Flag == "" {
			t.Fatalf("CLI env %s missing flag", entry.Env)
		}
		if entry.Secret && entry.Class == ClassCLI {
			t.Fatalf("secret env %s classified CLI (bare argv flag forbidden)", entry.Env)
		}
		if strings.TrimSpace(entry.Reason) == "" {
			t.Fatalf("env %s missing reason", entry.Env)
		}
	}
	if len(Entries) < 100 {
		t.Fatalf("registry entries = %d, want >= 100 (full census)", len(Entries))
	}
}
