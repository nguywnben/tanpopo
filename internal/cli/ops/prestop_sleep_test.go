// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ops

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

// TP-IMP-0057: the distroless preStop hook runs
// `tanpopo ops prestop-sleep --duration=5s`. The command must sleep
// for the requested window, reject non-positive or unparseable
// durations as validation errors, and return promptly on context
// cancellation so kubelet forced termination is never delayed.
func TestPrestopSleepSleepsForDuration(t *testing.T) {
	start := time.Now()
	if err := sleepForPrestop(context.Background(), 60*time.Millisecond); err != nil {
		t.Fatalf("sleepForPrestop: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Fatalf("prestop sleep returned after %v, want >= 60ms", elapsed)
	}
}

func TestPrestopSleepReturnsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if err := sleepForPrestop(ctx, time.Minute); err != nil {
		t.Fatalf("sleepForPrestop cancelled: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("cancelled prestop sleep took %v, want prompt return", elapsed)
	}
}

func TestOpsPrestopSleepCommandValidation(t *testing.T) {
	format := "json"
	for _, arg := range []string{"0s", "-1s", "soon", ""} {
		commands := NewCommands(Options{OutputFormat: &format, Stdout: &bytes.Buffer{}})
		var cmdFound bool
		for _, group := range commands {
			if group.Name() != "ops" {
				continue
			}
			for _, child := range group.Commands() {
				if child.Name() != "prestop-sleep" {
					continue
				}
				cmdFound = true
				group.SetArgs([]string{"prestop-sleep", "--duration", arg})
				err := group.Execute()
				if err == nil {
					t.Fatalf("duration %q must be rejected", arg)
				}
				var exitErr *testharness.ExitError
				if !errors.As(err, &exitErr) || exitErr.Code != testharness.ExitValidation {
					t.Fatalf("duration %q: want ExitValidation, got %v", arg, err)
				}
			}
		}
		if !cmdFound {
			t.Fatal("command tree is missing ops prestop-sleep")
		}
	}
}
