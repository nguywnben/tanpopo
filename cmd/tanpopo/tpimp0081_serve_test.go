// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TP-IMP-0081 (Tech Lead ruling refinement 2 as amended): the staging
// root is TANPOPO_STAGING_DIR when set, otherwise dataDir/staging —
// never a per-process temp dir (which would orphan DB-referenced fil_
// chunks across restart).
func TestTP0081StagedDataDirResolution(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	t.Setenv("TANPOPO_STAGING_DIR", "")
	if got, want := stagedDataDir(dataDir), filepath.Join(dataDir, "staging"); got != want {
		t.Fatalf("default staged dir = %q, want %q", got, want)
	}
	custom := filepath.Join(t.TempDir(), "custom-stage")
	t.Setenv("TANPOPO_STAGING_DIR", custom)
	if got := stagedDataDir(dataDir); got != custom {
		t.Fatalf("env staged dir = %q, want %q", got, custom)
	}
	// The serve wiring creates the resolved dir 0700 before opening
	// the store (pluginsDir pattern); mirror that contract here.
	if err := os.MkdirAll(stagedDataDir(dataDir), 0o700); err != nil {
		t.Fatal(err)
	}
}
