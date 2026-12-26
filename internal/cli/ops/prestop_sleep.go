// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ops

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// TP-IMP-0057 / FEAT-097: Kubernetes calls lifecycle.preStop before
// SIGTERM. The production image is distroless (no /bin/sh), so the
// chart hook invokes the tanpopo binary itself:
// `tanpopo ops prestop-sleep --duration=5s`. Sleeping here gives the
// Service endpoints time to drain while kubelet still withholds the
// SIGTERM that starts the app's own graceful shutdown.
func newOpsCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	group := &cobra.Command{
		Use:   "ops",
		Short: i18n.T(loc, "cli.ops.short"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	group.AddCommand(newPrestopSleepCommand(opts))
	return group
}

func newPrestopSleepCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var durationText string
	cmd := &cobra.Command{
		Use:   "prestop-sleep",
		Short: i18n.T(loc, "cli.ops.prestop_sleep.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			duration, err := time.ParseDuration(strings.TrimSpace(durationText))
			if err != nil || duration <= 0 {
				return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.prestop_sleep.err.duration"), err)
			}
			return sleepForPrestop(cmd.Context(), duration)
		},
	}
	cmd.Flags().StringVar(&durationText, "duration", "5s", i18n.T(loc, "cli.ops.prestop_sleep.flag.duration"))
	return cmd
}

// sleepForPrestop waits out the drain window or returns promptly when
// the command context is cancelled (for example a forced termination
// racing the hook), so the hook can never outlive its grace budget
// by more than the kubelet terminationGracePeriodSeconds allows.
func sleepForPrestop(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil
	case <-timer.C:
		return nil
	}
}
