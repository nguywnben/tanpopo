// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package doctor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func healthySnapshot() Snapshot {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	return Snapshot{
		Now:                now,
		ExpectedTime:       now.Add(-time.Second).Format(time.RFC3339),
		TimeZone:           "UTC",
		ListenAddr:         "127.0.0.1:8080",
		AdminListenAddr:    "127.0.0.1:9090",
		MetricsListen:      "127.0.0.1:9091",
		StorageEngine:      "sqlite",
		DBPath:             "data/tanpopo.db",
		DataDir:            "data",
		LockfilePresent:    true,
		LockfileParseable:  true,
		MasterKeyID:        "kek_v1",
		MasterKeyPresent:   true,
		KMSURI:             "",
		WitnessURI:         "file://data/witness",
		AnchorURI:          "file://data/witness.anchor",
		WitnessGenesisKeys: 2,
		ValkeyAddrs:        []string{"127.0.0.1:6379"},
		PluginsDir:         "data/plugins",
		MaxRelaxedTrust:    "UNVERIFIED",
		URLs:               []string{"https://gateway.example.test/v1"},
		AdminURL:           "https://gateway.example.test",
		RegisteredEnvs:     map[string]bool{"TANPOPO_LISTEN_ADDR": true},
		PresentEnvs:        map[string]bool{"TANPOPO_LISTEN_ADDR": true},
		OutputFormat:       "json",
		Lang:               "ja",
		FileFacts:          map[string]FileFact{"data": {Exists: true, IsDir: true, Perm: 0o755}},
		DBParentPresent:    true,
	}
}

func extendedStatus(t *testing.T, report ExtendedReport, code string) Status {
	t.Helper()
	for _, check := range report.Checks {
		if check.Code == code {
			return check.Status
		}
	}
	t.Fatalf("extended report missing code %s", code)
	return ""
}

func TestExtendedDoctorCoversAtLeast45CodesAcrossEightDomains(t *testing.T) {
	report := RunExtended(context.Background(), healthySnapshot())
	if len(report.Checks) < 45 {
		t.Fatalf("extended doctor evaluated %d codes, want >= 45", len(report.Checks))
	}
	seen := map[string]bool{}
	domains := map[Domain]bool{}
	for _, check := range report.Checks {
		if seen[check.Code] {
			t.Fatalf("duplicate doctor code %s", check.Code)
		}
		seen[check.Code] = true
		domains[check.Domain] = true
		if check.HintKey == "" {
			t.Fatalf("doctor code %s has no hint key", check.Code)
		}
	}
	for _, domain := range []Domain{DomainCLK, DomainNET, DomainDB, DomainKMS, DomainWIT, DomainVK, DomainEXT, DomainCFG} {
		if !domains[domain] {
			t.Fatalf("extended doctor missing domain %s", domain)
		}
	}
	if report.HasFailures() {
		t.Fatalf("healthy snapshot reported failures: %+v", report.Checks)
	}
	// Deterministic domain order: CLK first, CFG last.
	if report.Checks[0].Domain != DomainCLK || report.Checks[len(report.Checks)-1].Domain != DomainCFG {
		t.Fatalf("domain order = %s..%s, want CLK..CFG", report.Checks[0].Domain, report.Checks[len(report.Checks)-1].Domain)
	}
}

func TestExtendedDoctorFlagsV1V1TypoAndGhostEnvWithoutLeakingValues(t *testing.T) {
	snap := healthySnapshot()
	snap.URLs = []string{"http://127.0.0.1:11434/v1/v1"}
	snap.PresentEnvs = map[string]bool{
		"TANPOPO_LISTEN_ADDR":    true,
		"TANPOPO_UNDOCUMENTED_X": true,
	}
	snap.EnvValues = map[string]string{"TANPOPO_UNDOCUMENTED_X": "super-secret-value-must-not-leak"}
	report := RunExtended(context.Background(), snap)
	if got := extendedStatus(t, report, "DOC-CFG-02"); got != StatusFail {
		t.Fatalf("DOC-CFG-02 = %s, want FAIL for /v1/v1 typo", got)
	}
	if got := extendedStatus(t, report, "DOC-CFG-01"); got != StatusFail {
		t.Fatalf("DOC-CFG-01 = %s, want FAIL for ghost env var", got)
	}
	if len(report.GhostEnv) != 1 || report.GhostEnv[0] != "TANPOPO_UNDOCUMENTED_X" {
		t.Fatalf("ghost env = %v, want [TANPOPO_UNDOCUMENTED_X]", report.GhostEnv)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "super-secret-value-must-not-leak") {
		t.Fatal("doctor report leaked an env value")
	}
}

func TestExtendedDoctorAdminListenParity(t *testing.T) {
	snap := healthySnapshot()
	snap.AdminListenAddr = snap.ListenAddr
	report := RunExtended(context.Background(), snap)
	if got := extendedStatus(t, report, "DOC-NET-04"); got != StatusFail {
		t.Fatalf("DOC-NET-04 = %s, want FAIL when admin-listen equals listen", got)
	}

	snap = healthySnapshot()
	snap.AdminListenAddr = "0.0.0.0:9090"
	report = RunExtended(context.Background(), snap)
	if got := extendedStatus(t, report, "DOC-NET-05"); got != StatusWarn {
		t.Fatalf("DOC-NET-05 = %s, want WARN for unspecified admin bind", got)
	}

	snap = healthySnapshot()
	snap.AdminListenAddr = ""
	report = RunExtended(context.Background(), snap)
	if got := extendedStatus(t, report, "DOC-NET-03"); got != StatusWarn {
		t.Fatalf("DOC-NET-03 = %s, want WARN when admin-listen unset (shared plane)", got)
	}
	if got := extendedStatus(t, report, "DOC-NET-04"); got != StatusSkipped {
		t.Fatalf("DOC-NET-04 = %s, want SKIPPED when admin-listen unset", got)
	}
}

func TestExtendedDoctorClockAndFileModeChecks(t *testing.T) {
	snap := healthySnapshot()
	snap.ExpectedTime = snap.Now.Add(-time.Hour).Format(time.RFC3339)
	report := RunExtended(context.Background(), snap)
	if got := extendedStatus(t, report, "DOC-CLK-03"); got != StatusFail {
		t.Fatalf("DOC-CLK-03 = %s, want FAIL for 1h skew", got)
	}

	snap = healthySnapshot()
	snap.CredentialFile = &FileFact{Exists: true, Perm: 0o644}
	snap.BootstrapTokenFile = &FileFact{Exists: true, Perm: 0o600}
	report = RunExtended(context.Background(), snap)
	if got := extendedStatus(t, report, "DOC-CFG-04"); got != StatusFail {
		t.Fatalf("DOC-CFG-04 = %s, want FAIL for 0644 credential file", got)
	}
	if got := extendedStatus(t, report, "DOC-CFG-05"); got != StatusPass {
		t.Fatalf("DOC-CFG-05 = %s, want PASS for 0600 bootstrap token", got)
	}
}

func TestExtendedDoctorSkipsLiveProbesOfflineAndHonorsCancel(t *testing.T) {
	report := RunExtended(context.Background(), healthySnapshot())
	if got := extendedStatus(t, report, "DOC-NET-08"); got != StatusSkipped {
		t.Fatalf("DOC-NET-08 = %s, want SKIPPED without live probe facts", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report = RunExtended(ctx, healthySnapshot())
	for _, check := range report.Checks {
		if check.Status != StatusSkipped {
			t.Fatalf("canceled extended doctor code %s = %s, want SKIPPED", check.Code, check.Status)
		}
	}
}

func TestExtendedDoctorSummaryCounts(t *testing.T) {
	snap := healthySnapshot()
	snap.ExpectedTime = ""
	report := RunExtended(context.Background(), snap)
	summary := report.Summary()
	if summary.Total != len(report.Checks) || summary.Total < 45 {
		t.Fatalf("summary total = %d, checks = %d", summary.Total, len(report.Checks))
	}
	if summary.Fail != 0 {
		t.Fatalf("summary failures = %d, want 0 (unset clock is WARN)", summary.Fail)
	}
	if summary.Warn < 1 {
		t.Fatalf("summary warnings = %d, want >= 1 for unset expected time", summary.Warn)
	}
}
