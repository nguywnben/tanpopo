// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sidecar

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

type fakeProcess struct {
	pid     int
	waitCh  chan struct{}
	waitErr error
	once    sync.Once
}

func newFakeProcess(pid int) *fakeProcess {
	return &fakeProcess{pid: pid, waitCh: make(chan struct{})}
}

func (p *fakeProcess) Pid() int { return p.pid }
func (p *fakeProcess) Wait() error {
	<-p.waitCh
	return p.waitErr
}
func (p *fakeProcess) Kill() error {
	p.once.Do(func() { close(p.waitCh) })
	return nil
}
func (p *fakeProcess) crash(err error) {
	p.waitErr = err
	p.once.Do(func() { close(p.waitCh) })
}

type fakeLauncher struct {
	mu        sync.Mutex
	procs     []*fakeProcess
	crashMode bool
}

func (l *fakeLauncher) launch(cfg SupervisorConfig) (supervisedProcess, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	proc := newFakeProcess(1000 + len(l.procs))
	l.procs = append(l.procs, proc)
	if l.crashMode {
		proc.crash(errors.New("fake crash"))
	}
	return proc, nil
}

func (l *fakeLauncher) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.procs)
}

func (l *fakeLauncher) at(i int) *fakeProcess {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.procs[i]
}

func waitForSupervisor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("condition never met: %s", what)
}

func TestSupervisorBackoffTable(t *testing.T) {
	cases := map[int]time.Duration{
		0:  100 * time.Millisecond,
		1:  100 * time.Millisecond,
		2:  200 * time.Millisecond,
		3:  400 * time.Millisecond,
		4:  800 * time.Millisecond,
		9:  25600 * time.Millisecond,
		10: 30 * time.Second,
		30: 30 * time.Second,
	}
	for attempt, want := range cases {
		if got := BackoffFor(attempt); got != want {
			t.Fatalf("BackoffFor(%d) = %v, want %v", attempt, got, want)
		}
	}
}

func TestSupervisorRestartOnCrashAndCircuit(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeLauncher{}
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-1",
		launchProcess:  launcher.launch,
		preflightCheck: func() error { return nil }, // fake launcher: bypass OS preflight on every CI OS
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if sup.State() != SupervisorRunning || sup.PID() != 1000 {
		t.Fatalf("expected RUNNING pid 1000, got %s/%d", sup.State(), sup.PID())
	}

	launcher.at(0).crash(errors.New("boom"))
	waitForSupervisor(t, "first restart", func() bool { return sup.Restarts() == 1 && launcher.count() == 2 })
	if sup.CircuitOpen() {
		t.Fatal("circuit must stay closed after a single crash")
	}

	launcher.at(1).crash(errors.New("boom"))
	waitForSupervisor(t, "circuit trip", func() bool { return sup.ConsecutiveFailures() >= 2 })
	if !sup.CircuitOpen() {
		t.Fatal("circuit must open after 2 consecutive crashes")
	}

	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if sup.State() != SupervisorStopped {
		t.Fatalf("expected STOPPED, got %s", sup.State())
	}
	restarts := sup.Restarts()
	time.Sleep(250 * time.Millisecond)
	if sup.Restarts() != restarts {
		t.Fatal("monitor must not restart after Stop")
	}
}

func TestSupervisorMaxRestartsExhaustionFails(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeLauncher{crashMode: true}
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-2",
		launchProcess:  launcher.launch,
		preflightCheck: func() error { return nil }, // fake launcher: bypass OS preflight on every CI OS
		MaxRestarts:    1,
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForSupervisor(t, "FAILED state", func() bool { return sup.State() == SupervisorFailed })
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop after FAILED must succeed: %v", err)
	}
}

func TestSupervisorPreflightFailsClosed(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeLauncher{}
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-3",
		launchProcess:  launcher.launch,
		preflightCheck: func() error {
			return ErrSidecarOSConfinementUnavailable
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	err = sup.Start(ctx)
	if !errors.Is(err, ErrSidecarOSConfinementUnavailable) {
		t.Fatalf("Start must fail closed with confinement error, got %v", err)
	}
	if launcher.count() != 0 {
		t.Fatal("launcher must never run when preflight fails")
	}
	if sup.State() != SupervisorStopped {
		t.Fatalf("state must stay STOPPED, got %s", sup.State())
	}
}

func TestSupervisorExternalEndpointMode(t *testing.T) {
	ctx := context.Background()
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-4",
		EndpointURL:    "https://127.0.0.1:9443",
		UDSPath:        "/tmp/ignored.sock",
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	if sup.Endpoint() != "https://127.0.0.1:9443" {
		t.Fatalf("Endpoint() = %q, want external URL", sup.Endpoint())
	}
	if !sup.Isolated() {
		t.Fatal("external endpoint counts as isolated")
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("Start external: %v", err)
	}
	if sup.State() != SupervisorExternal || sup.PID() != 0 {
		t.Fatalf("expected EXTERNAL/no pid, got %s/%d", sup.State(), sup.PID())
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if sup.State() != SupervisorStopped {
		t.Fatalf("expected STOPPED, got %s", sup.State())
	}
}

func TestSupervisorConfigValidation(t *testing.T) {
	if _, err := NewSupervisor(SupervisorConfig{InstallationID: "x"}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("missing command must fail validation, got %v", err)
	}
	if _, err := NewSupervisor(SupervisorConfig{Command: "/bin/true", MemoryMaxBytes: 10}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("tiny memory quota must fail validation, got %v", err)
	}
	if _, err := NewSupervisor(SupervisorConfig{Command: "/bin/true", CPUQuotaPercent: -1}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("negative CPU quota must fail validation, got %v", err)
	}
}

func TestCgroupSlug(t *testing.T) {
	if got := cgroupSlug("install_01"); got != "install-01" {
		t.Fatalf("slug(install_01) = %q", got)
	}
	if got := cgroupSlug(""); got != "sidecar" {
		t.Fatalf("slug(empty) = %q", got)
	}
	if got := cgroupSlug("a/b/../../etc"); got == "" || got != "a-b-------etc" {
		t.Fatalf("slug must neutralize traversal, got %q", got)
	}
}

func TestSupervisorConcurrentStartSingleSpawn(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeLauncher{}
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-conc",
		launchProcess:  launcher.launch,
		preflightCheck: func() error { return nil }, // fake launcher: bypass OS preflight on every CI OS
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	const callers = 10
	start := make(chan struct{})
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			<-start
			errs <- sup.Start(ctx)
		}()
	}
	close(start)
	for i := 0; i < callers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Start failed: %v", err)
		}
	}
	if got := launcher.count(); got != 1 {
		t.Fatalf("concurrent Start spawned %d processes, want exactly 1", got)
	}
	if sup.State() != SupervisorRunning {
		t.Fatalf("expected RUNNING, got %s", sup.State())
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestSupervisorRestartAfterStop(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeLauncher{}
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-re",
		launchProcess:  launcher.launch,
		preflightCheck: func() error { return nil }, // fake launcher: bypass OS preflight on every CI OS
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatalf("second Start after Stop: %v", err)
	}
	if launcher.count() != 2 {
		t.Fatalf("restart after Stop spawned %d processes, want 2", launcher.count())
	}
	if sup.State() != SupervisorRunning {
		t.Fatalf("expected RUNNING after restart, got %s", sup.State())
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if sup.State() != SupervisorStopped {
		t.Fatalf("expected STOPPED, got %s", sup.State())
	}
}

func TestSupervisorEnvDefaultNoInherit(t *testing.T) {
	t.Setenv("TP0085_HOST_SECRET", "hunter2")
	def := SupervisorConfig{Env: []string{"APP_MODE=test"}}
	env := def.envList()
	for _, kv := range env {
		if kv == "TP0085_HOST_SECRET=hunter2" {
			t.Fatal("default env must NOT inherit host environment secrets")
		}
	}
	found := false
	for _, kv := range env {
		if kv == "APP_MODE=test" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cfg.Env entries must be present by default, got %v", env)
	}
	empty := SupervisorConfig{}.envList()
	if empty == nil {
		t.Fatal("default env with no cfg.Env must be non-nil empty (exec.Cmd nil inherits)")
	}
	optIn := SupervisorConfig{Env: []string{"APP_MODE=test"}, InheritHostEnv: true}
	envOpt := optIn.envList()
	secretFound, appFound := false, false
	for _, kv := range envOpt {
		if kv == "TP0085_HOST_SECRET=hunter2" {
			secretFound = true
		}
		if kv == "APP_MODE=test" {
			appFound = true
		}
	}
	if !secretFound || !appFound {
		t.Fatalf("opt-in inherit must include host env + cfg overrides, got secret=%v app=%v (%v)", secretFound, appFound, envOpt)
	}
}

// SA Low residual: a superseded monitor's finishMonitor must not
// clobber the new lifecycle's monitorRunning/cleanup (generation guard).
func TestSupervisorFinishMonitorGenerationGuard(t *testing.T) {
	sup, err := NewSupervisor(SupervisorConfig{
		InstallationID: "inst-gen",
		launchProcess:  (&fakeLauncher{}).launch,
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	current := make(chan struct{})
	stale := make(chan struct{})
	cleanupCalled := false
	sup.mu.Lock()
	sup.doneCh = current
	sup.monitorRunning = true
	sup.cleanup = func() { cleanupCalled = true }
	sup.mu.Unlock()

	sup.finishMonitor(stale)
	sup.mu.Lock()
	stillRunning := sup.monitorRunning
	sup.mu.Unlock()
	if !stillRunning {
		t.Fatal("stale finishMonitor must not clear monitorRunning of the current lifecycle")
	}
	if cleanupCalled {
		t.Fatal("stale finishMonitor must not run the current lifecycle cleanup")
	}
	select {
	case <-stale:
	default:
		t.Fatal("stale doneCh must still be closed")
	}

	sup.finishMonitor(current)
	sup.mu.Lock()
	running := sup.monitorRunning
	sup.mu.Unlock()
	if running {
		t.Fatal("current finishMonitor must clear monitorRunning")
	}
	if !cleanupCalled {
		t.Fatal("current finishMonitor must run cleanup")
	}
}
