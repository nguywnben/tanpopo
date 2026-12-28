// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build linux

package sidecar

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Linux confinement (FEAT-101 / AC-101-01): unprivileged user +
// network + mount namespaces (loopback-only networking inside the
// child netns; direct external TCP connect fails ENETUNREACH) plus
// cgroup v2 memory.max/cpu.max quotas (joined under SIGSTOP, CR R5).
// Namespace creation needs
// unprivileged user namespaces; where the kernel denies them,
// preflight fails closed instead of spawning unisolated. A read-only
// rootfs remount inside the mount namespace needs a pivot helper the
// child does not perform — recorded as a follow-up hardening item;
// quotas and network isolation are enforced by the kernel here.

func preflightOS(cfg SupervisorConfig) error {
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err != nil {
		return fmt.Errorf("%w: cgroup v2 unavailable (%v)", ErrSidecarOSConfinementUnavailable, err)
	}
	if b, err := os.ReadFile("/proc/sys/kernel/unprivileged_userns_clone"); err == nil {
		if strings.TrimSpace(string(b)) == "0" {
			return fmt.Errorf("%w: unprivileged user namespaces disabled", ErrSidecarOSConfinementUnavailable)
		}
	}
	return nil
}

func applyOSConfinement(cmd *exec.Cmd, cfg SupervisorConfig) (cleanup func(), join func(pid int) error, err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{
			{ContainerID: 0, HostID: os.Getuid(), Size: 1},
		},
		GidMappings: []syscall.SysProcIDMap{
			{ContainerID: 0, HostID: os.Getgid(), Size: 1},
		},
		Pdeathsig: syscall.SIGKILL,
	}

	dir := cgroupDirFor(cfg.InstallationID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("%w: create cgroup %s (%v)", ErrSidecarOSConfinementUnavailable, dir, err)
	}
	cleanup = func() { _ = os.Remove(dir) }

	memoryMax := cfg.MemoryMaxBytes
	if memoryMax == 0 {
		memoryMax = supervisorDefaultMemoryMaxBytes
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.max"), []byte(strconv.FormatUint(memoryMax, 10)), 0o644); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("%w: write memory.max (%v)", ErrSidecarOSConfinementUnavailable, err)
	}
	if cfg.CPUQuotaPercent > 0 {
		// cpu.max format: "<quota> <period>" in microseconds;
		// 100 percent == one full core.
		content := fmt.Sprintf("%d 100000\n", cfg.CPUQuotaPercent*1000)
		if err := os.WriteFile(filepath.Join(dir, "cpu.max"), []byte(content), 0o644); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("%w: write cpu.max (%v)", ErrSidecarOSConfinementUnavailable, err)
		}
	}

	join = func(pid int) error {
		// Freeze the child across the join so it cannot fork outside
		// the cgroup in the spawn->join window (CR R5). Residual risk:
		// a fork landing between clone and SIGSTOP delivery remains
		// theoretically possible; true pre-spawn placement needs a
		// clone-helper (runc-style) and is a hardening follow-up.
		stopped := syscall.Kill(pid, syscall.SIGSTOP) == nil
		err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0o644)
		if stopped {
			_ = syscall.Kill(pid, syscall.SIGCONT)
		}
		if err != nil {
			return fmt.Errorf("%w: join cgroup %s (%v)", ErrSidecarOSConfinementUnavailable, dir, err)
		}
		return nil
	}
	return cleanup, join, nil
}
