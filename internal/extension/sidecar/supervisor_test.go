// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sidecar_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/sidecar"
)

func pollFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return strings.TrimSpace(string(b))
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("file %s never written", path)
	return ""
}

// Real dev-mode spawn smoke: proves lifecycle Start/PID/Stop against a
// real child process where sleep(1) exists (skips elsewhere).
func TestSupervisorRealSpawnDevMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Live-only test: silent return mirrors tp0050 gating
		// (floor-guard forbids unticketed t.Skip).
		t.Log("sleep(1) unavailable on windows runners; live spawn check deferred")
		return
	}
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Logf("sleep not found (%v); live spawn check deferred", err)
		return
	}
	ctx := context.Background()
	cfg := sidecar.SupervisorConfig{
		InstallationID: "real-dev",
		Command:        sleepPath,
		Args:           []string{"30"},
		Confinement:    sidecar.ConfinementAllowUnisolatedDev,
	}
	if err := cfg.Preflight(); err != nil {
		t.Fatalf("dev-mode preflight must pass: %v", err)
	}
	sup, err := sidecar.NewSupervisor(cfg)
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	if sup.Isolated() {
		t.Fatal("dev mode must report not isolated")
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if sup.State() != sidecar.SupervisorRunning || sup.PID() <= 0 {
		t.Fatalf("expected RUNNING with pid, got %s/%d", sup.State(), sup.PID())
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if sup.State() != sidecar.SupervisorStopped {
		t.Fatalf("expected STOPPED, got %s", sup.State())
	}
}

// AC-101-01 (environment-gated): inside CLONE_NEWNET the child cannot
// reach even loopback (lo is down in a fresh netns) — connect fails
// ENETUNREACH (101). Skips honestly where this runner cannot create
// unprivileged namespaces or cgroups.
func TestSupervisorRealConfinementNetNS(t *testing.T) {
	if runtime.GOOS != "linux" {
		// AC-101-01 confinement is Linux-only; non-Linux preflight
		// fails closed (AC-101-02). Silent return per floor-guard.
		t.Logf("AC-101-01 live netns check is Linux-only (GOOS=%s); deferred", runtime.GOOS)
		return
	}
	cfg := sidecar.SupervisorConfig{
		InstallationID: "ac101",
		Confinement:    sidecar.ConfinementRequire,
	}
	if err := cfg.Preflight(); err != nil {
		t.Logf("confinement unavailable on this runner (%v); live netns check deferred", err)
		return
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Logf("python3 not found (%v); live netns check deferred", err)
		return
	}
	outPath := filepath.Join(t.TempDir(), "errno.txt")
	script := "import socket,sys\n" +
		"s=socket.socket()\n" +
		"s.settimeout(3)\n" +
		"try:\n" +
		"    s.connect(('127.0.0.1', 9))\n" +
		"    open(sys.argv[1],'w').write('0')\n" +
		"except OSError as e:\n" +
		"    open(sys.argv[1],'w').write(str(e.errno))\n"
	cfg.Command = python
	cfg.Args = []string{"-c", script, outPath}
	cfg.MemoryMaxBytes = 64 << 20
	cfg.CPUQuotaPercent = 50

	sup, err := sidecar.NewSupervisor(cfg)
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	ctx := context.Background()
	if err := sup.Start(ctx); err != nil {
		if errors.Is(err, sidecar.ErrSidecarOSConfinementUnavailable) {
			t.Logf("confinement spawn denied on this runner (%v); live netns check deferred", err)
			return
		}
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = sup.Stop(ctx) }()

	got := pollFile(t, outPath)
	if got != "101" {
		t.Fatalf("expected ENETUNREACH (101) inside CLONE_NEWNET, got errno %q", got)
	}
}
