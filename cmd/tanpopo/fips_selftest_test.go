// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build tanpopo_fips

package main

import (
	"crypto/fips140"
	"strings"
	"testing"
)

// TestFIPSStartupSelfTestMatchesBuildFacts is the deterministic oracle
// for the tanpopo_fips profile: a binary built with GOFIPS140=v1.0.0
// passes the startup self-test, and a binary built with the tag but
// without the module fails closed naming the missing build setting.
// Run with: go test -tags=tanpopo_fips ./cmd/tanpopo
func TestFIPSStartupSelfTestMatchesBuildFacts(t *testing.T) {
	err := verifyFIPSStartupSelfTest()
	if fips140.Enabled() {
		if err != nil {
			t.Fatalf("enabled FIPS module must pass self-test, got: %v", err)
		}
		if fips140.Version() == "" {
			t.Fatal("enabled FIPS module must report a non-empty module version")
		}
		return
	}
	if err == nil {
		t.Fatal("tanpopo_fips build without GOFIPS140 must fail the startup self-test (fail-closed)")
	}
	if !strings.Contains(err.Error(), "GOFIPS140=v1.0.0") {
		t.Fatalf("failure must name the missing build setting, got: %v", err)
	}
}
