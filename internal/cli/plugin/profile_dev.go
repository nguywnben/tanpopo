// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package plugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

// newProfileCmd implements `tanpopo plugin profile` (TP-IMP-0086,
// FEAT-103): offline p50/p95/p99 + memory high-water sandbox profiler.
func newProfileCmd(opts Options) *cobra.Command {
	var iterations int
	cmd := &cobra.Command{
		Use:   "profile [dir]",
		Short: "Profile sandboxed guest latency percentiles and memory high-water (TP-IMP-0086)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(resolveLocale(opts), outputFormat(opts)); err != nil {
				return err
			}
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			report, err := testharness.ProfileExtension(ctx, testharness.ProfileOptions{
				Dir: target, Iterations: iterations,
			})
			if report != nil {
				_ = renderProfileReport(cmd, opts, report)
			}
			return err
		},
	}
	cmd.Flags().IntVar(&iterations, "iterations", 5, "Cassette replay count per capability (1..200)")
	return cmd
}

func renderProfileReport(cmd *cobra.Command, opts Options, r *testharness.ProfileReport) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "EXTENSION\t%s\nTIER\t%s\nSTATUS\t%s\nITERATIONS\t%d\nMEMORY_HIGH_WATER_ESTIMATE_BYTES\t%d\nMEMORY_CEILING_BYTES\t%d\n",
		testharness.SanitizeTerminalText(r.ExtensionID), r.ExecutionTier, r.Status, r.Iterations,
		r.MemoryHighWaterBytesEstimate, r.MemoryCeilingBytes)
	_, _ = fmt.Fprintf(w, "OPERATION\tSAMPLES\tERRORS\tP50_US\tP95_US\tP99_US\tMAX_US\n")
	for _, op := range r.Operations {
		_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\n",
			op.Operation, op.Samples, op.Errors, op.P50US, op.P95US, op.P99US, op.MaxUS)
	}
	return nil
}

func renderFuzzReport(cmd *cobra.Command, opts Options, r *testharness.FuzzReport) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "FUZZ\t%s\tITERATIONS\t%d\tFINDINGS\t%d\n",
		r.Status, r.Iterations, len(r.Findings))
	for _, f := range r.Findings {
		_, _ = fmt.Fprintf(w, "FINDING\t%s\t%s\t%s\t%s\n",
			f.Kind, f.Operation,
			testharness.SanitizeTerminalText(f.Reproducer),
			testharness.SanitizeTerminalText(f.Detail))
	}
	return nil
}

// newDevCmd implements `tanpopo plugin dev` (TP-IMP-0086, AC-103-03):
// validate + 15-locale lint on demand (--once) or on a polling watch
// loop. The live preview server itself is FEAT-104 (TP-IMP-0087); this
// command provides the deterministic pre-flight half of dev mode.
func newDevCmd(opts Options) *cobra.Command {
	var once bool
	var interval string
	cmd := &cobra.Command{
		Use:   "dev [dir]",
		Short: "Validate and lint extension locales locally, optionally watching for changes (TP-IMP-0086)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(resolveLocale(opts), outputFormat(opts)); err != nil {
				return err
			}
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if once {
				return runDevOnce(cmd, opts, ctx, target)
			}
			poll := 500 * time.Millisecond
			if strings.TrimSpace(interval) != "" {
				d, derr := time.ParseDuration(strings.TrimSpace(interval))
				// SEC-0086-L2: floor the poll interval so --watch
				// cannot busy-spin the host (min 50ms).
				if derr != nil || d < 50*time.Millisecond {
					return &testharness.ExitError{Code: testharness.ExitValidation, Message: fmt.Sprintf("--interval %q must be a duration >= 50ms, like 500ms", interval), Cause: derr}
				}
				poll = d
			}
			return runDevWatch(cmd, opts, ctx, target, poll)
		},
	}
	cmd.Flags().BoolVar(&once, "once", false, "Validate and lint once, then exit")
	cmd.Flags().StringVar(&interval, "interval", "", "Watch poll interval, e.g. 500ms (default 500ms)")
	return cmd
}

func runDevOnce(cmd *cobra.Command, opts Options, ctx context.Context, target string) error {
	report, _, _, err := testharness.ValidateExtensionDir(ctx, target)
	if err != nil {
		return err
	}
	lint, lerr := testharness.LintExtensionLocales(target)
	if lerr != nil {
		return lerr
	}
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, struct {
			Validation testharness.ValidationReport `json:"validation" yaml:"validation"`
			Locales    testharness.LocaleLintReport `json:"locales" yaml:"locales"`
		}{Validation: *report, Locales: *lint})
	}
	_, _ = fmt.Fprintf(w, "EXTENSION\t%s\nSTATUS\t%s\nLOCALES\t%s\tPRESENT\t%s\tMISSING\t%s\tINVALID\t%s\n",
		testharness.SanitizeTerminalText(report.ExtensionID), report.Status, lint.Status,
		strings.Join(lint.Present, ","),
		strings.Join(lint.Missing, ","),
		strings.Join(lint.Invalid, ","))
	if lint.Status == "INVALID" {
		return &testharness.ExitError{Code: testharness.ExitValidation, Message: "invalid locale catalogs: " + strings.Join(lint.Invalid, ",")}
	}
	return nil
}

func dirFingerprint(dir string) string {
	var b strings.Builder
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			fmt.Fprintf(&b, "%s:%d:%d;", path, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return b.String()
}

func runDevWatch(cmd *cobra.Command, opts Options, ctx context.Context, target string, poll time.Duration) error {
	last := ""
	for {
		fp := dirFingerprint(target)
		if fp != last {
			last = fp
			if werr := runDevOnce(cmd, opts, ctx, target); werr != nil {
				// CR optional: never swallow watch failures silently.
				_, _ = fmt.Fprintf(outWriter(cmd, opts), "DEV_INVALID\t%s\n", testharness.SanitizeTerminalText(werr.Error()))
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}
