// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sidecar

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/port"
)

// TP-IMP-0085 / FEAT-101 supervised Tier-3 sidecar lifecycle (RR-023):
// OS-isolated subprocess spawning with per-OS confinement preflight,
// deterministic resource quotas (cgroup v2 on Linux), exponential-
// backoff restart (100ms..30s), and a 2-consecutive-crash circuit
// signal. Confinement is fail-closed by default: macOS/Windows hosts
// refuse to spawn unisolated binaries unless the operator explicitly
// opts into unisolated dev mode or connects to an externally isolated
// mTLS endpoint (AC-101-01..03).

// ErrSidecarOSConfinementUnavailable fails preflight/spawn closed when
// the host cannot provide OS isolation for a supervised subprocess.
var ErrSidecarOSConfinementUnavailable = fmt.Errorf("%w: sidecar OS confinement unavailable", port.ErrExecutionFault)

// Supervisor states.
const (
	SupervisorStopped  = "STOPPED"
	SupervisorRunning  = "RUNNING"
	SupervisorExternal = "EXTERNAL"
	SupervisorFailed   = "FAILED"
)

// ConfinementMode selects spawn isolation posture.
type ConfinementMode int

const (
	// ConfinementRequire (default) demands OS isolation; preflight and
	// spawn fail closed with ErrSidecarOSConfinementUnavailable when
	// the host cannot provide it.
	ConfinementRequire ConfinementMode = iota
	// ConfinementAllowUnisolatedDev spawns without OS isolation.
	// Non-production only; the supervisor reports Isolated() == false.
	ConfinementAllowUnisolatedDev
)

// Supervisor defaults (DOM-17 §2.3: backoff 100ms..30s, trip at 2).
const (
	DefaultSupervisorMaxRestarts    = 5
	DefaultSupervisorBackoffBase    = 100 * time.Millisecond
	DefaultSupervisorBackoffMax     = 30 * time.Second
	DefaultSupervisorCircuitTrip    = 2
	DefaultSupervisorReadyWindow    = 2 * time.Second
	supervisorDefaultMemoryMaxBytes = 256 << 20
)

// BackoffFor returns the deterministic restart delay for a consecutive
// failure count: 100ms, 200ms, 400ms, ... capped at 30s (no jitter, so
// operators and tests observe identical retry schedules).
func BackoffFor(consecutiveFailures int) time.Duration {
	if consecutiveFailures < 1 {
		consecutiveFailures = 1
	}
	d := DefaultSupervisorBackoffBase << (consecutiveFailures - 1)
	if d < DefaultSupervisorBackoffBase || d > DefaultSupervisorBackoffMax {
		return DefaultSupervisorBackoffMax
	}
	return d
}

// SupervisorConfig configures one supervised Tier-3 sidecar process.
type SupervisorConfig struct {
	InstallationID string
	// Command + Args identify the binary to spawn. Ignored when
	// EndpointURL names an externally isolated sidecar.
	Command string
	Args    []string
	Env     []string
	// InheritHostEnv, when true, layers cfg.Env over the host process
	// environment. Default false: the child receives exactly cfg.Env
	// (non-nil empty when unset) so gateway host secrets never leak
	// into a Tier-3 sidecar by default (CR R4).
	InheritHostEnv bool
	// WorkingDir defaults to the supervisor process directory.
	WorkingDir string
	// EndpointURL selects external-endpoint mode (no spawn): the
	// operator's container/pod provides isolation, accepted on every OS.
	EndpointURL string
	// UDSPath is the supervised socket the child is expected to serve.
	UDSPath string
	// MemoryMaxBytes sets cgroup v2 memory.max (0 = supervisor default).
	MemoryMaxBytes uint64
	// CPUQuotaPercent sets cgroup v2 cpu.max (100 = one core; 0 = unset).
	CPUQuotaPercent int
	Confinement     ConfinementMode
	// MaxRestarts bounds monitor respawns (0 = default 5; negative = 0 restarts).
	MaxRestarts int
	// ReadyWindow: exits younger than this count as consecutive
	// failures toward the circuit trip (0 = default 2s).
	ReadyWindow time.Duration

	// Test hooks (same-package tests only).
	launchProcess  func(cfg SupervisorConfig) (supervisedProcess, error)
	preflightCheck func() error
}

type supervisedProcess interface {
	Pid() int
	Wait() error
	Kill() error
}

type execProcess struct{ cmd *exec.Cmd }

func (p *execProcess) Pid() int    { return p.cmd.Process.Pid }
func (p *execProcess) Wait() error { return p.cmd.Wait() }
func (p *execProcess) Kill() error { return p.cmd.Process.Kill() }

// Supervisor owns one sidecar child lifecycle end to end.
type Supervisor struct {
	cfg            SupervisorConfig
	startMu        sync.Mutex
	monitorRunning bool
	mu             sync.Mutex
	state          string
	proc           supervisedProcess
	cleanup        func()
	startedAt      time.Time
	restarts       int
	consecutive    int
	maxRestarts    int
	readyWindow    time.Duration
	stopCh         chan struct{}
	stopping       bool
	doneCh         chan struct{}
}

// NewSupervisor validates cfg and applies defaults. It does not spawn.
func NewSupervisor(cfg SupervisorConfig) (*Supervisor, error) {
	if cfg.EndpointURL == "" && strings.TrimSpace(cfg.Command) == "" && cfg.launchProcess == nil {
		return nil, fmt.Errorf("%w: sidecar command is required unless EndpointURL is set", port.ErrInvalidSpec)
	}
	if cfg.MemoryMaxBytes != 0 && cfg.MemoryMaxBytes < (1<<20) {
		return nil, fmt.Errorf("%w: sidecar MemoryMaxBytes %d below 1MiB floor", port.ErrInvalidSpec, cfg.MemoryMaxBytes)
	}
	if cfg.CPUQuotaPercent < 0 || cfg.CPUQuotaPercent > 10000 {
		return nil, fmt.Errorf("%w: sidecar CPUQuotaPercent %d out of range [0..10000]", port.ErrInvalidSpec, cfg.CPUQuotaPercent)
	}
	maxRestarts := cfg.MaxRestarts
	switch {
	case maxRestarts == 0:
		maxRestarts = DefaultSupervisorMaxRestarts
	case maxRestarts < 0:
		maxRestarts = 0
	}
	readyWindow := cfg.ReadyWindow
	if readyWindow <= 0 {
		readyWindow = DefaultSupervisorReadyWindow
	}
	return &Supervisor{
		cfg:         cfg,
		state:       SupervisorStopped,
		maxRestarts: maxRestarts,
		readyWindow: readyWindow,
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
	}, nil
}

// Preflight reports whether this config may spawn on this host right
// now. External-endpoint and explicit dev modes always pass.
func (cfg SupervisorConfig) Preflight() error {
	if cfg.EndpointURL != "" || cfg.Confinement == ConfinementAllowUnisolatedDev {
		return nil
	}
	return preflightOS(cfg)
}

func (s *Supervisor) preflight() error {
	if s.cfg.preflightCheck != nil {
		return s.cfg.preflightCheck()
	}
	return s.cfg.Preflight()
}

// envList builds the child environment. exec.Cmd treats a nil Env as
// "inherit", so the default (no-inherit) path always returns non-nil.
func (cfg SupervisorConfig) envList() []string {
	if cfg.InheritHostEnv {
		return append(os.Environ(), cfg.Env...)
	}
	if cfg.Env == nil {
		return []string{}
	}
	return append([]string(nil), cfg.Env...)
}

// Endpoint returns the effective client endpoint (external URL wins,
// then the supervised UDS path).
func (s *Supervisor) Endpoint() string {
	if s.cfg.EndpointURL != "" {
		return s.cfg.EndpointURL
	}
	return s.cfg.UDSPath
}

// State returns the current lifecycle state.
func (s *Supervisor) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Restarts returns the number of monitor respawns so far.
func (s *Supervisor) Restarts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restarts
}

// ConsecutiveFailures returns crash exits inside the ready window.
func (s *Supervisor) ConsecutiveFailures() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.consecutive
}

// CircuitOpen reports whether >= 2 consecutive crashes tripped the
// supervisor circuit (clients must fail closed with HTTP 503 while open).
func (s *Supervisor) CircuitOpen() bool {
	return s.ConsecutiveFailures() >= DefaultSupervisorCircuitTrip
}

// PID returns the current child pid, or 0 when nothing is spawned.
func (s *Supervisor) PID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil {
		return 0
	}
	return s.proc.Pid()
}

// Isolated reports whether the running child is OS-confined. External
// endpoints are operator-isolated by definition.
func (s *Supervisor) Isolated() bool {
	if s.cfg.EndpointURL != "" {
		return true
	}
	return s.cfg.Confinement == ConfinementRequire
}

// Start spawns the child (or adopts the external endpoint) and starts
// the restart monitor. Idempotent while running.
func (s *Supervisor) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Serialize lifecycle transitions: concurrent Start calls observe
	// exactly one spawn (CR R2). Launch runs under startMu (spawns are
	// infrequent); state readers use mu only.
	s.startMu.Lock()
	defer s.startMu.Unlock()

	s.mu.Lock()
	if s.state == SupervisorRunning || s.state == SupervisorExternal {
		s.mu.Unlock()
		return nil
	}
	// Fresh lifecycle (initial start, after Stop, or after FAILED):
	// reinitialize channels and counters so the monitor's doneCh
	// close can never fire twice across lifecycles.
	s.stopCh = make(chan struct{})
	s.doneCh = make(chan struct{})
	s.stopping = false
	s.restarts = 0
	s.consecutive = 0
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.mu.Unlock()

	if s.cfg.EndpointURL != "" {
		s.mu.Lock()
		s.state = SupervisorExternal
		s.mu.Unlock()
		return nil
	}
	if err := s.preflight(); err != nil {
		return err
	}
	proc, cleanup, err := s.launch()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.proc = proc
	s.cleanup = cleanup
	s.startedAt = time.Now()
	s.state = SupervisorRunning
	s.monitorRunning = true
	s.mu.Unlock()
	go s.monitor(proc, stopCh, doneCh)
	return nil
}

// launch builds and starts one child, applying OS confinement in
// require mode. Injected launchProcess hooks bypass confinement so
// same-package tests stay deterministic.
func (s *Supervisor) launch() (supervisedProcess, func(), error) {
	if s.cfg.launchProcess != nil {
		proc, err := s.cfg.launchProcess(s.cfg)
		return proc, nil, err
	}
	cmd := exec.Command(s.cfg.Command, s.cfg.Args...)
	cmd.Env = s.cfg.envList()
	if s.cfg.WorkingDir != "" {
		cmd.Dir = s.cfg.WorkingDir
	}
	var cleanup func()
	var joinGroup func(pid int) error
	if s.cfg.Confinement == ConfinementRequire {
		c, j, err := applyOSConfinement(cmd, s.cfg)
		if err != nil {
			return nil, nil, err
		}
		cleanup, joinGroup = c, j
	}
	if err := cmd.Start(); err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, nil, fmt.Errorf("sidecar supervisor: spawn %q: %w", s.cfg.Command, err)
	}
	if joinGroup != nil {
		if err := joinGroup(cmd.Process.Pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if cleanup != nil {
				cleanup()
			}
			return nil, nil, err
		}
	}
	return &execProcess{cmd: cmd}, cleanup, nil
}

func (s *Supervisor) monitor(first supervisedProcess, stopCh <-chan struct{}, doneCh chan struct{}) {
	proc := first
	for {
		_ = proc.Wait()
		lived := time.Since(s.startedAt)

		s.mu.Lock()
		if s.stopping {
			s.state = SupervisorStopped
			s.proc = nil
			s.mu.Unlock()
			s.finishMonitor(doneCh)
			return
		}
		if lived >= s.readyWindow {
			s.consecutive = 0
		} else {
			s.consecutive++
		}
		s.restarts++
		exhausted := s.restarts > s.maxRestarts
		s.mu.Unlock()

		if exhausted {
			s.mu.Lock()
			s.state = SupervisorFailed
			s.proc = nil
			s.mu.Unlock()
			s.finishMonitor(doneCh)
			return
		}

		backoff := BackoffFor(s.ConsecutiveFailures())
		select {
		case <-stopCh:
			s.mu.Lock()
			s.state = SupervisorStopped
			s.proc = nil
			s.mu.Unlock()
			s.finishMonitor(doneCh)
			return
		case <-time.After(backoff):
		}

		next, cleanup, err := s.launch()
		if err != nil {
			// Respawn failure counts as another failure; loop via a
			// synthetic immediate-exit wait on the backoff path.
			s.mu.Lock()
			s.consecutive++
			s.restarts++
			exhausted := s.restarts > s.maxRestarts
			s.mu.Unlock()
			if exhausted {
				s.mu.Lock()
				s.state = SupervisorFailed
				s.mu.Unlock()
				s.finishMonitor(doneCh)
				return
			}
			select {
			case <-stopCh:
				s.mu.Lock()
				s.state = SupervisorStopped
				s.mu.Unlock()
				s.finishMonitor(doneCh)
				return
			case <-time.After(BackoffFor(s.ConsecutiveFailures())):
			}
			next, cleanup, err = s.launch()
			if err != nil {
				s.mu.Lock()
				s.state = SupervisorFailed
				s.mu.Unlock()
				s.finishMonitor(doneCh)
				return
			}
		}
		s.mu.Lock()
		s.proc = next
		s.cleanup = cleanup
		s.startedAt = time.Now()
		s.state = SupervisorRunning
		stopping := s.stopping
		s.mu.Unlock()
		if stopping {
			// Stop raced the respawn: kill the fresh child; the loop
			// head observes stopping and exits cleanly.
			_ = next.Kill()
		}
		proc = next
	}
}

// finishMonitor runs exactly once per monitor goroutine exit. The
// generation guard (doneCh identity) prevents a superseded monitor
// from clobbering a newer lifecycle's monitorRunning/cleanup when a
// Start lands between this monitor's state write and its exit.
func (s *Supervisor) finishMonitor(doneCh chan struct{}) {
	s.mu.Lock()
	current := s.doneCh == doneCh
	if current {
		s.monitorRunning = false
	}
	s.mu.Unlock()
	if current {
		s.finishCleanup()
	}
	close(doneCh)
}

func (s *Supervisor) finishCleanup() {
	s.mu.Lock()
	cleanup := s.cleanup
	s.cleanup = nil
	s.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
}

// Stop terminates the child (if any) and waits for the monitor to
// observe the shutdown. Idempotent; safe before Start and after
// FAILED. Serialized with Start via startMu (CR R2).
func (s *Supervisor) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()

	s.mu.Lock()
	if s.state == SupervisorExternal {
		s.state = SupervisorStopped
		s.stopping = true
		s.mu.Unlock()
		s.finishCleanup()
		return nil
	}
	if !s.monitorRunning {
		s.state = SupervisorStopped
		s.mu.Unlock()
		return nil
	}
	if !s.stopping {
		s.stopping = true
		close(s.stopCh)
	}
	proc := s.proc
	done := s.doneCh
	s.mu.Unlock()

	if proc != nil {
		_ = proc.Kill()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// cgroupSlug sanitizes an installation ID for a cgroup directory name.
func cgroupSlug(installationID string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(installationID) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "sidecar"
	}
	return slug
}

// cgroupDirFor returns the cgroup v2 directory for an installation.
func cgroupDirFor(installationID string) string {
	return filepath.Join("/sys/fs/cgroup", "tanpopo-sidecar-"+cgroupSlug(installationID))
}
