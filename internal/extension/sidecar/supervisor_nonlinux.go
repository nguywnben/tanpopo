// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build !linux

package sidecar

import (
	"fmt"
	"os/exec"
	"runtime"
)

// Non-Linux hosts cannot provide namespace/cgroup confinement for
// host-spawned sidecars. Preflight fails closed (AC-101-02) unless the
// operator explicitly opts into unisolated dev mode or connects to an
// externally isolated mTLS endpoint — both handled before this point.

func preflightOS(cfg SupervisorConfig) error {
	return fmt.Errorf("%w: supervised subprocess isolation unavailable on %s", ErrSidecarOSConfinementUnavailable, runtime.GOOS)
}

func applyOSConfinement(cmd *exec.Cmd, cfg SupervisorConfig) (func(), func(pid int) error, error) {
	return nil, nil, fmt.Errorf("%w: supervised subprocess isolation unavailable on %s", ErrSidecarOSConfinementUnavailable, runtime.GOOS)
}
