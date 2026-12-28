// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package testharness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
)

// FuzzFinding kinds emitted by FuzzExtension.
const (
	FuzzFindingGuestFault = "guest_fault"
	FuzzFindingTimeout    = "timeout"
	FuzzFindingSecretEcho = "secret_echo"
	FuzzFindingPanic      = "panic"
)

// FuzzOptions configures the offline ABI mutation fuzzer (FEAT-103).
type FuzzOptions struct {
	Dir              string
	Duration         time.Duration
	MaxIterations    int
	Seed             int64
	IterationTimeout time.Duration
}

// FuzzFinding is one deterministic defect with a minimal reproducer.
type FuzzFinding struct {
	Kind       string `json:"kind" yaml:"kind"`
	Operation  string `json:"operation" yaml:"operation"`
	Reproducer string `json:"reproducer,omitempty" yaml:"reproducer,omitempty"`
	Detail     string `json:"detail,omitempty" yaml:"detail,omitempty"`
}

// FuzzReport summarizes one fuzz run. Status is PASSED only with zero
// findings; any finding also returns a contract ExitError.
type FuzzReport struct {
	ExtensionID string        `json:"extension_id" yaml:"extension_id"`
	Status      string        `json:"status" yaml:"status"`
	Iterations  int           `json:"iterations" yaml:"iterations"`
	Findings    []FuzzFinding `json:"findings" yaml:"findings"`
}

func fuzzMutatedRequest(rng *rand.Rand, i int) []byte {
	switch i % 6 {
	case 0:
		return []byte(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello"}]}`)
	case 1:
		return []byte(`{"model":"gpt-4o-mini","messages":[{`)
	case 2:
		b := []byte(`{"model":"`)
		b = append(b, 0xff, 0xfe)
		return append(b, []byte(`","messages":[]}`)...)
	case 3:
		return []byte(`{"model":"` + strings.Repeat(`{"a":`, 64) + `1` + strings.Repeat(`}`, 64) + `"}`)
	case 4:
		// Slot-reference bait only: the host never sends resolved secret
		// values into guest memory, so echoing back the reference is a
		// pass while leaking the resolved canary is a secret_echo defect.
		return []byte(`{"model":"gpt-4o-mini","echo":"slot_ref:api_key"}`)
	default:
		if i%16 == 15 {
			return []byte(`{"model":"` + strings.Repeat("A", 17*1024*1024) + `"}`)
		}
		return []byte(fmt.Sprintf(`{"model":"m%d","messages":[{"role":"user","content":"fuzz-%d"}]}`, rng.Intn(100000), i))
	}
}

func writeFuzzReproducer(dir string, payload []byte) (string, error) {
	sum := sha256.Sum256(payload)
	name := hex.EncodeToString(sum[:]) + ".bin"
	rel := filepath.Join("testdata", "fuzz", name)
	if strings.TrimSpace(dir) == "" {
		return rel, nil
	}
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(full); err == nil {
		return filepath.ToSlash(rel), nil
	}
	if err := os.WriteFile(full, payload, 0o644); err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

// FuzzExtension validates dir, builds the isolated runtime, and runs the
// bounded offline mutation fuzzer. Zero outbound sockets: the runtime is
// constructed exactly as in `plugin test` (no egress broker wired).
func FuzzExtension(ctx context.Context, opts FuzzOptions) (*FuzzReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	_, vm, wasmBytes, err := ValidateExtensionDir(ctx, opts.Dir)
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
	opts.Dir = absDir
	return FuzzExtensionWithRuntime(ctx, opts, vm, rt, time.Now())
}

// FuzzExtensionWithRuntime drives adversarial envelopes through an
// explicitly provided runtime (used by unit tests with adversarial
// fakes, mirroring TestExtensionWithRuntime). Guest traps/timeouts,
// panics, and secret echoes become findings; clean host-side
// rejections of malformed input are passes.
func FuzzExtensionWithRuntime(ctx context.Context, opts FuzzOptions, vm *installer.ValidatedManifest, rt port.ProviderRuntime, start time.Time) (*FuzzReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if rt == nil {
		return nil, validationErr("fuzz runtime is required", nil)
	}
	seed := opts.Seed
	rng := rand.New(rand.NewSource(seed))
	iterTimeout := opts.IterationTimeout
	if iterTimeout <= 0 {
		iterTimeout = 200 * time.Millisecond
	}
	maxIter := opts.MaxIterations
	deadline := time.Time{}
	if opts.Duration > 0 {
		// Honor the caller-provided start (CR optional): the window
		// is [start, start+Duration], not recomputed from Now.
		base := start
		if base.IsZero() {
			base = time.Now()
		}
		deadline = base.Add(opts.Duration)
	}
	if maxIter <= 0 && deadline.IsZero() {
		maxIter = 64
	}
	scanner := NewSecretLeakScanner(defaultHarnessCanary())
	extID := "unknown"
	if vm != nil {
		extID = SanitizeTerminalText(vm.Manifest.Metadata.ID)
	}

	report := &FuzzReport{ExtensionID: extID, Status: "PASSED", Findings: []FuzzFinding{}}
	seen := map[string]bool{}
	addFinding := func(kind, op string, payload []byte, detail string) {
		key := kind + "|" + string(payload)
		sum := sha256.Sum256([]byte(key))
		k := hex.EncodeToString(sum[:])
		if seen[k] {
			return
		}
		seen[k] = true
		repro := ""
		if payload != nil {
			repro, _ = writeFuzzReproducer(opts.Dir, payload)
		}
		report.Findings = append(report.Findings, FuzzFinding{
			Kind: kind, Operation: op, Reproducer: repro,
			Detail: SanitizeTerminalText(detail),
		})
		report.Status = "FAILED"
	}

	guardrail, hasGuardrail := rt.(port.GuardrailEvaluator)
	for i := 0; maxIter <= 0 || i < maxIter; i++ {
		if !deadline.IsZero() && time.Now().After(deadline) {
			break
		}
		if ctx.Err() != nil {
			break
		}
		report.Iterations++
		payload := fuzzMutatedRequest(rng, i)
		func() {
			defer func() {
				if r := recover(); r != nil {
					addFinding(FuzzFindingPanic, "transform_request", payload, fmt.Sprintf("guest panic: %v", r))
				}
			}()
			ictx, cancel := context.WithTimeout(ctx, iterTimeout)
			defer cancel()
			startIter := time.Now()
			spec, err := rt.TransformRequest(ictx, port.TransformRequestInput{
				RequestID:             fmt.Sprintf("fuzz-%d", i),
				ConfigJSON:            "{}",
				NormalizedRequestJSON: payload,
				SecretSlotRefs:        map[string]string{"api_key": "slot_ref:api_key"},
			})
			elapsed := time.Since(startIter)
			if err != nil {
				if errors.Is(ictx.Err(), context.DeadlineExceeded) || elapsed >= iterTimeout {
					addFinding(FuzzFindingTimeout, "transform_request", payload, "guest exceeded iteration deadline")
					return
				}
				var fe *wasm.ExecutionFaultError
				if errors.As(err, &fe) {
					addFinding(FuzzFindingGuestFault, "transform_request", payload, string(fe.Kind))
				}
				return
			}
			out, _ := json.Marshal(spec)
			if leaks := scanner.Scan("TransformRequest output", string(out)); len(leaks) > 0 {
				addFinding(FuzzFindingSecretEcho, "transform_request", payload, leaks[0].String())
				return
			}
			if hasGuardrail {
				gout, gerr := guardrail.EvaluateGuardrail(ictx, port.GuardrailInput{
					RequestID:   fmt.Sprintf("fuzz-g-%d", i),
					Stage:       port.GuardrailStagePreRequest,
					PayloadJSON: payload,
				})
				if gerr == nil {
					gbytes, _ := json.Marshal(gout)
					if leaks := scanner.Scan("EvaluateGuardrail output", string(gbytes)); len(leaks) > 0 {
						addFinding(FuzzFindingSecretEcho, "evaluate_guardrail", payload, leaks[0].String())
					}
				}
			}
		}()
	}

	if len(report.Findings) > 0 {
		return report, contractErr(fmt.Sprintf("fuzz run found %d defect(s)", len(report.Findings)), nil)
	}
	return report, nil
}
