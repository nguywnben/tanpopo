// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package support

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/spf13/cobra"
)

func TestDoctorCommandReportsEightEnvironmentalChecksAsJSON(t *testing.T) {
	t.Setenv("TANPOPO_LISTEN_ADDR", "127.0.0.1:0")
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	rootDir := t.TempDir()
	store, err := sqlite.Open(t.Context(), sqlite.Config{DBPath: filepath.Join(rootDir, "tanpopo.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := lockfile.WriteAtomic(filepath.Join(rootDir, "tanpopo.lock"), lockfile.NewEmpty(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	format := "json"
	root := &cobra.Command{Use: "tanpopo"}
	root.AddCommand(NewDoctorCommand(Options{RootDir: rootDir, OutputFormat: &format, Stdout: &output}))
	root.SetArgs([]string{"doctor"})
	t.Setenv("TANPOPO_EXPECTED_TIME", time.Now().UTC().Format(time.RFC3339))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var report doctorReportDocument
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("doctor did not emit one JSON report: %v (%q)", err, output.String())
	}
	statuses := make(map[string]string, len(report.Checks))
	for _, check := range report.Checks {
		statuses[check.Name] = check.Status
	}
	if len(report.Checks) != 8 {
		t.Fatalf("doctor returned %d checks; want the eight SPEC-OPS-01 checks: %#v", len(report.Checks), statuses)
	}
	if statuses["egress-dns-ssrf"] != "pass" || statuses["tls-posture"] != "warn" || statuses["master-kek-ready"] != "pass" {
		t.Fatalf("unexpected environmental doctor results: %#v", statuses)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "tanpopo.yaml")); !os.IsNotExist(err) {
		t.Fatalf("doctor mutated its data root: %v", err)
	}
}

func TestDoctorRejectsInsecureMasterKEKFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // Windows uses ACL-based key-file checks, covered by the Windows keyfile tests.
	}
	rootDir := t.TempDir()
	keyPath := filepath.Join(rootDir, "master.key")
	if err := os.WriteFile(keyPath, []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TANPOPO_MASTER_KEY", "")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", keyPath)
	checks := make(map[string]string)
	for _, check := range mustCollectDoctorReport(t, rootDir).Checks {
		checks[check.Name] = check.Status
	}
	if checks["master-kek-ready"] != "fail" {
		t.Fatalf("doctor accepted insecure Master KEK permissions: %#v", checks)
	}
}

func mustCollectDoctorReport(t *testing.T, root string) doctorReportDocument {
	t.Helper()
	report, err := collectDoctorReport(t.Context(), root, nil)
	if err != nil {
		t.Fatalf("collect doctor report: %v", err)
	}
	return report
}

func TestDoctorDoesNotProbeNonLoopbackTANPOPOURL(t *testing.T) {
	t.Setenv("TANPOPO_URL", "https://admin.example.test")
	checks := probeLocalHealth(t.Context())
	if len(checks) != 2 || checks[0].Status != "not_probed_nonlocal" || checks[1].Status != "not_probed_nonlocal" {
		t.Fatalf("non-loopback URL was not excluded from probes: %#v", checks)
	}
}

func TestDoctorPostgresStorageRoleCheck(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgresql")
	badChecks := make(map[string]string)
	for _, check := range mustCollectDoctorReport(t, rootDir).Checks {
		badChecks[check.Name] = check.Status
	}
	if badChecks["storage-fs-lock"] != "fail" {
		t.Fatalf("expected invalid TANPOPO_STORAGE_ENGINE to fail storage-fs-lock, got %#v", badChecks)
	}

	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgres")
	t.Setenv("TANPOPO_PG_DSN", "")

	checks := make(map[string]string)
	for _, check := range mustCollectDoctorReport(t, rootDir).Checks {
		checks[check.Name] = check.Status
	}
	if checks["storage-fs-lock"] != "fail" {
		t.Fatalf("expected empty PG DSN to fail storage-fs-lock, got %#v", checks)
	}

	adminDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_ADMIN_DSN"))
	if adminDSN != "" {
		t.Setenv("TANPOPO_PG_DSN", adminDSN)
		adminChecks := make(map[string]string)
		for _, check := range mustCollectDoctorReport(t, rootDir).Checks {
			adminChecks[check.Name] = check.Status
		}
		if adminChecks["storage-fs-lock"] != "fail" {
			t.Fatalf("expected SUPERUSER PG DSN to fail storage-fs-lock, got %#v", adminChecks)
		}
	}

	appDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_DSN"))
	if appDSN != "" {
		t.Setenv("TANPOPO_PG_DSN", appDSN)
		appChecks := make(map[string]string)
		for _, check := range mustCollectDoctorReport(t, rootDir).Checks {
			appChecks[check.Name] = check.Status
		}
		if appChecks["storage-fs-lock"] != "pass" {
			t.Fatalf("expected non-SUPERUSER non-BYPASSRLS PG DSN to pass storage-fs-lock, got %#v", appChecks)
		}
	}
}

// TestDoctorProbesAdminListenAddrParity proves the FND-019 doctor<->serve
// parity: doctor.ports-available is the ghost env probe that TP-IMP-0056
// made real by wiring TANPOPO_ADMIN_LISTEN_ADDR into the serve lifecycle.
func TestDoctorProbesAdminListenAddrParity(t *testing.T) {
	rootDir := t.TempDir()
	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy admin port: %v", err)
	}
	adminAddr := occupier.Addr().String()
	freeProbe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve main port: %v", err)
	}
	mainAddr := freeProbe.Addr().String()
	_ = freeProbe.Close()

	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgres")
	t.Setenv("TANPOPO_PG_DSN", "")
	t.Setenv("TANPOPO_LISTEN_ADDR", mainAddr)
	t.Setenv("TANPOPO_ADMIN_LISTEN_ADDR", adminAddr)
	t.Setenv("TANPOPO_METRICS_LISTEN", "disabled")

	portsStatus := func() string {
		for _, check := range mustCollectDoctorReport(t, rootDir).Checks {
			if check.Name == "ports-available" {
				return check.Status
			}
		}
		return ""
	}
	if got := portsStatus(); got != "fail" {
		t.Fatalf("occupied TANPOPO_ADMIN_LISTEN_ADDR must fail ports-available, got %q", got)
	}
	_ = occupier.Close()
	if got := portsStatus(); got != "pass" {
		t.Fatalf("freed TANPOPO_ADMIN_LISTEN_ADDR must pass ports-available, got %q", got)
	}
}
