// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package testharness

import (
	"context"
	"net/http"
	"path/filepath"
	"sort"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/wasm"
)

// ProfileOptions configures ProfileExtension (FEAT-103 sandbox profiler).
type ProfileOptions struct {
	Dir        string
	Iterations int
}

// OpProfile carries per-capability latency percentiles in microseconds.
type OpProfile struct {
	Operation string `json:"operation" yaml:"operation"`
	Samples   int    `json:"samples" yaml:"samples"`
	Errors    int    `json:"errors" yaml:"errors"`
	P50US     int64  `json:"p50_us" yaml:"p50_us"`
	P95US     int64  `json:"p95_us" yaml:"p95_us"`
	P99US     int64  `json:"p99_us" yaml:"p99_us"`
	MaxUS     int64  `json:"max_us" yaml:"max_us"`
}

// ProfileReport summarizes offline sandbox profiling over cassette replay.
type ProfileReport struct {
	ExtensionID                     string      `json:"extension_id" yaml:"extension_id"`
	ExecutionTier                   string      `json:"execution_tier" yaml:"execution_tier"`
	Status                          string      `json:"status" yaml:"status"`
	Iterations                      int         `json:"iterations" yaml:"iterations"`
	Operations                      []OpProfile `json:"operations" yaml:"operations"`
	MemoryHighWaterBytesEstimate    int64       `json:"memory_high_water_bytes_estimate" yaml:"memory_high_water_bytes_estimate"`
	MemoryCeilingBytes              int64       `json:"memory_ceiling_bytes" yaml:"memory_ceiling_bytes"`
	MemoryHighWaterEstimateExplicit bool        `json:"memory_high_water_estimate_explicit" yaml:"memory_high_water_estimate_explicit"`
}

func percentileUS(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(p*float64(len(sorted)) + 0.5)
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// ProfileExtension validates dir, builds the same isolated runtime as
// `plugin test`, replays every cassette Iterations times, and reports
// p50/p95/p99 invocation microseconds per cassette capability plus a
// linear-memory high-water estimate (last non-zero byte across idle
// pooled instances) against the manifest memory ceiling. Fully offline:
// cassette egress stays on the hermetic loopback client.
func ProfileExtension(ctx context.Context, opts ProfileOptions) (*ProfileReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	iterations := opts.Iterations
	if iterations == 0 {
		iterations = 5
	}
	if iterations < 1 || iterations > 200 {
		return nil, validationErr("profile iterations must be within [1,200]", nil)
	}
	valReport, vm, wasmBytes, err := ValidateExtensionDir(ctx, opts.Dir)
	if err != nil {
		return nil, err
	}
	absDir, err := filepath.EvalSymlinks(opts.Dir)
	if err != nil {
		return nil, validationErr("resolve extension directory", err)
	}
	rt, closeRT, err := buildIsolatedRuntime(ctx, absDir, vm, wasmBytes, 0)
	if err != nil {
		return nil, err
	}
	defer closeRT()

	cassettePaths, err := discoverCassettes(absDir, "")
	if err != nil {
		return nil, err
	}
	cassettes := make([]Cassette, 0, len(cassettePaths))
	for _, p := range cassettePaths {
		c, cerr := loadAndValidateCassette(p)
		if cerr != nil {
			return nil, cerr
		}
		cassettes = append(cassettes, c)
	}

	client := newHermeticLoopbackClient()
	if tr, ok := client.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}

	samples := map[string][]int64{}
	errCounts := map[string]int{}
	status := "PROFILED"
	for _, cas := range cassettes {
		for i := 0; i < iterations; i++ {
			start := time.Now()
			cerr := runCassetteCase(ctx, vm, rt, client, cas)
			elapsed := time.Since(start).Microseconds()
			samples[cas.Capability] = append(samples[cas.Capability], elapsed)
			if cerr != nil {
				errCounts[cas.Capability]++
			}
		}
	}

	ops := make([]OpProfile, 0, len(samples))
	for name, vals := range samples {
		sorted := append([]int64(nil), vals...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		op := OpProfile{
			Operation: name,
			Samples:   len(vals),
			Errors:    errCounts[name],
			P50US:     percentileUS(sorted, 0.50),
			P95US:     percentileUS(sorted, 0.95),
			P99US:     percentileUS(sorted, 0.99),
		}
		if len(sorted) > 0 {
			op.MaxUS = sorted[len(sorted)-1]
		}
		ops = append(ops, op)
		if op.Errors == op.Samples && op.Samples > 0 {
			status = "FAILED"
		}
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].Operation < ops[j].Operation })

	ceilingPages := uint32(wasm.DefaultMemoryLimitPages)
	if vm.Manifest.Runtime != nil && vm.Manifest.Runtime.Quotas != nil && vm.Manifest.Runtime.Quotas.MaxMemoryMib > 0 {
		ceilingPages = uint32(vm.Manifest.Runtime.Quotas.MaxMemoryMib) * 16
	}
	var hwm int64
	explicit := false
	if inspector, ok := rt.(interface {
		InspectLinearMemory(func([]byte) bool) error
	}); ok {
		explicit = true
		_ = inspector.InspectLinearMemory(func(mem []byte) bool {
			last := int64(-1)
			for i := len(mem) - 1; i >= 0; i-- {
				if mem[i] != 0 {
					last = int64(i)
					break
				}
			}
			if last+1 > hwm {
				hwm = last + 1
			}
			return true
		})
	}

	report := &ProfileReport{
		ExtensionID:                     valReport.ExtensionID,
		ExecutionTier:                   valReport.ExecutionTier,
		Status:                          status,
		Iterations:                      iterations,
		Operations:                      ops,
		MemoryHighWaterBytesEstimate:    hwm,
		MemoryCeilingBytes:              int64(ceilingPages) * 64 * 1024,
		MemoryHighWaterEstimateExplicit: explicit,
	}
	// CR R3: a fully-failing guest must not profile with exit 0 —
	// mirror the fuzz path (report rendered, then contract error).
	if status == "FAILED" {
		return report, contractErr("profile run failed: every sample for at least one operation errored", nil)
	}
	return report, nil
}
