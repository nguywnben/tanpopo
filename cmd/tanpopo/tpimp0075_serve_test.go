// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// TP-IMP-0075 ruling item 5: /metrics scrape token source precedence
// file (flag, then env) > flag token > env token; empty counts as unset.
func TestTP0075ResolveMetricsScrapeSourcePrecedence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		flagToken string
		flagFile  string
		envToken  string
		envFile   string
		wantToken string
		wantFile  string
	}{
		{name: "flag file wins over all", flagToken: "flagtok", flagFile: "/run/token", envToken: "envtok", envFile: "/run/envtoken", wantFile: "/run/token"},
		{name: "env file wins over flag token", flagToken: "flagtok", envToken: "envtok", envFile: "/run/envtoken", wantFile: "/run/envtoken"},
		{name: "flag token wins over env token", flagToken: "flagtok", envToken: "envtok", wantToken: "flagtok"},
		{name: "env token fallback", envToken: "envtok", wantToken: "envtok"},
		{name: "empty is unset", flagToken: "  ", flagFile: " ", envToken: "\tenvtok\n", wantToken: "envtok"},
		{name: "all unset", wantToken: ""},
		{name: "file trimmed", flagFile: "  /run/token  ", wantFile: "/run/token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			token, file := resolveMetricsScrapeSource(tc.flagToken, tc.flagFile, tc.envToken, tc.envFile)
			if token != tc.wantToken || file != tc.wantFile {
				t.Fatalf("resolve = (%q, %q), want (%q, %q)", token, file, tc.wantToken, tc.wantFile)
			}
		})
	}
}

// TP-IMP-0075 ruling item 5: an unreadable token file fails closed at
// LoadInitial (startup), and the resolved config carries no plaintext
// token when a file source is selected.
func TestTP0075MetricsTokenFileFailClosedAndConfig(t *testing.T) {
	t.Parallel()
	reg, err := otel.NewMetricsRegistry(otel.MetricsConfig{AllowUnauthenticatedScrape: false})
	if err != nil {
		t.Fatalf("NewMetricsRegistry: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist-token")
	reloader := otel.NewScrapeTokenFileReloader(reg, missing)
	if err := reloader.LoadInitial(); err == nil {
		t.Fatalf("LoadInitial on missing file must fail closed")
	}

	path := filepath.Join(t.TempDir(), "scrape-token")
	if err := os.WriteFile(path, []byte("  file-token-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token, file := resolveMetricsScrapeSource("flag-token", path, "", "")
	if token != "" || file != path {
		t.Fatalf("file source must suppress plaintext token, got token=%q file=%q", token, file)
	}
	reloader2 := otel.NewScrapeTokenFileReloader(reg, path)
	if err := reloader2.LoadInitial(); err != nil {
		t.Fatalf("LoadInitial: %v", err)
	}
	if !reg.HasScrapeToken() {
		t.Fatalf("file token must install as scrape token")
	}
}
