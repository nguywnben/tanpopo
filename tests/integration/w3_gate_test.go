// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package integration_test

// TP-IMP-0094 — Wave W3 exit gate integration suite (QA-owned,
// test-only harness). Re-executes the W3 certification legs against
// the implementing units' production code (TP-IMP-0085 polyglot
// sandbox host, TP-IMP-0087 declarative UI schema, TP-IMP-0088/0089
// extension installer trust policy, TP-IMP-0091/0093 remote CLI,
// TP-IMP-0092 console bundle/locale artifacts); it implements no
// production behavior. A red case names the owning unit/vector and
// fails the gate (spec §3: the gate verifies, it never patch-fixes).
//
//   - TestW3GateSandboxBenchmarkCeilings (NFR-004, TP-IMP-0085):
//     externally measured echo-slice benchmark with hard ceilings —
//     unapproved WASI import default-deny, code-section 16 MiB cap,
//     16 MiB default memory cap (OOM guest traps; extended-memory
//     approval admits), watchdog timeout (FaultKindTimeout), and
//     FaultGuard quarantine isolation (sibling unaffected).
//   - TestW3GateDRRFairnessAndSaturation (NFR-004, TP-IMP-0085):
//     cross-tenant Deficit Round-Robin grant while tenant A holds
//     its quantum, and pool saturation shedding with the canonical
//     429 extension_sandbox_queue_saturated contract.
//   - TestW3GateMediaBridgeConformance (CTV-ABI-01..05): legacy
//     float bridge and ABI v1.1 fail-closed oracles executed live
//     through Runtime.ExtractUsage, with frozen canonical codes
//     and HTTP statuses from the conformance register.
//   - TestW3GateDeclarativeUIConformance (CTV-SEC-06/10,
//     TP-IMP-0087): prototype-pollution bind path, depth-5 section
//     nesting, host control-plane action endpoint, and MUTATING
//     action without confirm dialog are each rejected.
//   - TestW3GateBundleBudget (NFR-013, TP-IMP-0092): initial-JS
//     gzip measured on the shipped internal/webui/dist artifact
//     (same oracle as scripts/check-bundle-size.mjs) <= 250,000 B.
//   - TestW3GateLocaleCatalogParity (NFR-014/015, TP-IMP-0092):
//     exact 15-locale key/placeholder parity in both shipped
//     catalog sets (the TypeScript AST enum-leak gate runs in the
//     console check:i18n/build leg, see §6).
//   - TestW3GateUnsignedInstallHonesty (TP-IMP-0088/0089,
//     ADR-CAND-04): an unsigned package is denied at stage time
//     under a VERIFIED_ONLY org policy and, when admitted, is
//     labeled unverified_external with signature_verified=false —
//     never upgraded silently to a verified tier.
//   - TestW3GateRealBinaryRemoteCLI (TP-IMP-0093/0091): compiled
//     tanpopo binary serves SQLite, PAT login over --token-stdin,
//     whoami/org reads against the real server, and a forged PAT
//     is denied fail-closed. Mocked-server variants do not count.
//
// Run: CGO_ENABLED=0 go test ./tests/integration/ -run TestW3Gate -count=1

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	cryptorand "crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/ui"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
	"github.com/nguywnben/tanpopo/internal/testkit/wasmfixtures"
)

// ---- shared W3 gate helpers (binary WebAssembly builders) ----

func w3GateULEB(v uint32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			break
		}
	}
	return out
}

func w3GateSLEB(v int64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		more := !((v == 0 && (b&0x40) == 0) || (v == -1 && (b&0x40) != 0))
		if more {
			b |= 0x80
		}
		out = append(out, b)
		if !more {
			break
		}
	}
	return out
}

func w3GateWasmString(s string) []byte {
	return append(w3GateULEB(uint32(len(s))), s...)
}

func w3GateWasmSection(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, w3GateULEB(uint32(len(payload)))...)
	return append(out, payload...)
}

// w3GateCanonicalWASM builds a canonical-envelope guest exporting the
// named entrypoints, each returning its canned JSON payload from
// linear memory (same construction as the TP-IMP-0085 unit probes).
func w3GateCanonicalWASM(responses map[string][]byte) []byte {
	type segment struct {
		name   string
		offset uint32
		data   []byte
	}
	names := make([]string, 0, len(responses))
	for k := range responses {
		names = append(names, k)
	}
	sort.Strings(names)
	cursor := uint32(65536)
	segs := make([]segment, 0, len(names))
	for _, n := range names {
		payload := responses[n]
		segs = append(segs, segment{name: n, offset: cursor, data: payload})
		cursor += uint32(len(payload)) + 16
	}
	minPages := uint32((cursor / wasm.WasmPageBytes) + 1)
	if minPages < 2 {
		minPages = 2
	}
	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	out = append(out, w3GateWasmSection(1, []byte{0x01, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e})...)
	var fnSec []byte
	fnSec = append(fnSec, w3GateULEB(uint32(len(segs)))...)
	for range segs {
		fnSec = append(fnSec, 0x00)
	}
	out = append(out, w3GateWasmSection(3, fnSec)...)
	var memSec []byte
	memSec = append(memSec, 0x01, 0x01)
	memSec = append(memSec, w3GateULEB(minPages)...)
	memSec = append(memSec, w3GateULEB(256)...)
	out = append(out, w3GateWasmSection(5, memSec)...)
	var expSec []byte
	expSec = append(expSec, w3GateULEB(uint32(1+len(segs)))...)
	expSec = append(expSec, w3GateWasmString("memory")...)
	expSec = append(expSec, 0x02, 0x00)
	for i, s := range segs {
		expSec = append(expSec, w3GateWasmString(s.name)...)
		expSec = append(expSec, 0x00)
		expSec = append(expSec, w3GateULEB(uint32(i))...)
	}
	out = append(out, w3GateWasmSection(7, expSec)...)
	var codeSec []byte
	codeSec = append(codeSec, w3GateULEB(uint32(len(segs)))...)
	for _, s := range segs {
		packed := (uint64(s.offset) << 32) | uint64(uint32(len(s.data)))
		var body []byte
		body = append(body, 0x00)
		body = append(body, 0x42)
		body = append(body, w3GateSLEB(int64(packed))...)
		body = append(body, 0x0b)
		codeSec = append(codeSec, w3GateULEB(uint32(len(body)))...)
		codeSec = append(codeSec, body...)
	}
	out = append(out, w3GateWasmSection(10, codeSec)...)
	var dataSec []byte
	dataSec = append(dataSec, w3GateULEB(uint32(len(segs)))...)
	for _, s := range segs {
		dataSec = append(dataSec, 0x00)
		dataSec = append(dataSec, 0x41)
		dataSec = append(dataSec, w3GateSLEB(int64(s.offset))...)
		dataSec = append(dataSec, 0x0b)
		dataSec = append(dataSec, w3GateULEB(uint32(len(s.data)))...)
		dataSec = append(dataSec, s.data...)
	}
	out = append(out, w3GateWasmSection(11, dataSec)...)
	return out
}

// w3GateSlowPollWASM builds a slice guest that parks in poll_oneoff
// for ~300ms per call, holding its pool slot (DRR pool leg).
func w3GateSlowPollWASM() []byte {
	var body []byte
	body = append(body, 0x41)
	body = append(body, w3GateSLEB(24)...)
	body = append(body, 0x42)
	body = append(body, w3GateSLEB(300_000_000)...)
	body = append(body, 0x37, 0x03, 0x00) // i64.store
	body = append(body, 0x41)
	body = append(body, w3GateSLEB(0)...)
	body = append(body, 0x41)
	body = append(body, w3GateSLEB(64)...)
	body = append(body, 0x41)
	body = append(body, w3GateSLEB(1)...)
	body = append(body, 0x41)
	body = append(body, w3GateSLEB(256)...)
	body = append(body, 0x10, 0x00) // call 0 (poll_oneoff import)
	body = append(body, 0x1a)       // drop
	body = append(body, 0x42)
	packed := (uint64(256) << 32) | 4
	body = append(body, w3GateSLEB(int64(packed))...)
	fullBody := append([]byte{0x00}, body...)
	fullBody = append(fullBody, 0x0b)

	typeSec := []byte{0x02}
	typeSec = append(typeSec, 0x60, 0x04, 0x7f, 0x7f, 0x7f, 0x7f, 0x01, 0x7f)
	typeSec = append(typeSec, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e)
	var imp []byte
	imp = append(imp, 0x01)
	imp = append(imp, w3GateWasmString("wasi_snapshot_preview1")...)
	imp = append(imp, w3GateWasmString("poll_oneoff")...)
	imp = append(imp, 0x00, 0x00)
	var exp []byte
	exp = append(exp, 0x02)
	exp = append(exp, w3GateWasmString("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, w3GateWasmString("transform")...)
	exp = append(exp, 0x00, 0x01)
	var code []byte
	code = append(code, 0x01)
	code = append(code, w3GateULEB(uint32(len(fullBody)))...)
	code = append(code, fullBody...)
	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	out = append(out, w3GateWasmSection(1, typeSec)...)
	out = append(out, w3GateWasmSection(2, imp)...)
	out = append(out, w3GateWasmSection(3, []byte{0x01, 0x01})...)
	out = append(out, w3GateWasmSection(5, []byte{0x01, 0x01, 0x01, 0x80, 0x02})...)
	out = append(out, w3GateWasmSection(7, exp)...)
	out = append(out, w3GateWasmSection(10, code)...)
	return out
}

// w3GateOversizedCodeWASM builds a slice guest whose single function
// body alone exceeds the 16 MiB Section-10 ceiling.
func w3GateOversizedCodeWASM() []byte {
	bodyLen := wasm.MaxWasmCodeBytes + 64
	body := make([]byte, 0, bodyLen+2)
	body = append(body, 0x00) // 0 locals
	for range bodyLen {
		body = append(body, 0x01) // nop
	}
	body = append(body, 0x42, 0x00, 0x0b) // i64.const 0; end
	var code []byte
	code = append(code, 0x01)
	code = append(code, w3GateULEB(uint32(len(body)))...)
	code = append(code, body...)
	var exp []byte
	exp = append(exp, 0x02)
	exp = append(exp, w3GateWasmString("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, w3GateWasmString("transform")...)
	exp = append(exp, 0x00, 0x00)
	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	out = append(out, w3GateWasmSection(1, []byte{0x01, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e})...)
	out = append(out, w3GateWasmSection(3, []byte{0x01, 0x00})...)
	out = append(out, w3GateWasmSection(5, []byte{0x01, 0x01, 0x01, 0x80, 0x02})...)
	out = append(out, w3GateWasmSection(7, exp)...)
	out = append(out, w3GateWasmSection(10, code)...)
	return out
}

// w3GateGrowWASM builds a slice guest that grows linear memory by
// the given pages, traps on grow failure (-1), and returns packed
// (0,0) on success.
func w3GateGrowWASM(pages int64) []byte {
	var body []byte
	body = append(body, 0x00) // 0 locals
	body = append(body, 0x41)
	body = append(body, w3GateSLEB(pages)...)
	body = append(body, 0x40, 0x00) // memory.grow 0
	body = append(body, 0x41, 0x7f) // i32.const -1
	body = append(body, 0x46)       // i32.eq
	body = append(body, 0x04, 0x40) // if (result void)
	body = append(body, 0x00)       // unreachable
	body = append(body, 0x0b)       // end if
	body = append(body, 0x42, 0x00) // i64.const 0
	body = append(body, 0x0b)       // end func
	var code []byte
	code = append(code, 0x01)
	code = append(code, w3GateULEB(uint32(len(body)))...)
	code = append(code, body...)
	var exp []byte
	exp = append(exp, 0x02)
	exp = append(exp, w3GateWasmString("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, w3GateWasmString("transform")...)
	exp = append(exp, 0x00, 0x00)
	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	out = append(out, w3GateWasmSection(1, []byte{0x01, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e})...)
	out = append(out, w3GateWasmSection(3, []byte{0x01, 0x00})...)
	// No declared memory maximum: the host RuntimeConfig ceiling is
	// the only cap, so extended-memory approval can admit growth.
	out = append(out, w3GateWasmSection(5, []byte{0x01, 0x00, 0x02})...)
	out = append(out, w3GateWasmSection(7, exp)...)
	out = append(out, w3GateWasmSection(10, code)...)
	return out
}

func w3GateSliceRuntime(t *testing.T, guest []byte, mutate func(*wasm.RuntimeConfig)) *wasm.Runtime {
	t.Helper()
	cfg := wasm.RuntimeConfig{
		WasmBytes:      guest,
		PoolSize:       2,
		AllowedHosts:   []string{"api.example.com"},
		ABIVersion:     "1.1",
		ABIMode:        wasm.ABIModeSliceTransform,
		CallTimeout:    2 * time.Second,
		SliceTransform: &wasm.SliceTransformConfig{Method: http.MethodPost, TargetURL: "https://api.example.com/v1/chat"},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	rt, err := wasm.NewRuntime(context.Background(), cfg)
	if err != nil {
		t.Fatalf("w3gate NewRuntime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	return rt
}

func w3GateFaultKind(t *testing.T, err error) wasm.FaultKind {
	t.Helper()
	var fe *wasm.ExecutionFaultError
	if !errors.As(err, &fe) {
		t.Fatalf("expected *ExecutionFaultError, got %T: %v", err, err)
	}
	return fe.Kind
}

// TestW3GateSandboxBenchmarkCeilings is the NFR-004 native sandbox
// leg: externally timed echo throughput plus hard ceilings (WASI
// default-deny, 16 MiB code cap, 16 MiB memory cap, watchdog,
// FaultGuard quarantine isolation).
func TestW3GateSandboxBenchmarkCeilings(t *testing.T) {
	ctx := context.Background()

	t.Run("benchmark_echo_throughput", func(t *testing.T) {
		rt := w3GateSliceRuntime(t, wasmfixtures.EchoTransformWASM(), nil)
		payload := bytes.Repeat([]byte("w3gate-bench-"), 160) // ~2 KiB
		const calls = 200
		durations := make([]time.Duration, 0, calls)
		for i := 0; i < calls; i++ {
			start := time.Now()
			out, err := rt.TransformRawSlice(ctx, fmt.Sprintf("w3bench-%d", i), payload)
			durations = append(durations, time.Since(start))
			if err != nil {
				t.Fatalf("echo call %d: %v", i, err)
			}
			if !bytes.Equal(out, payload) {
				t.Fatalf("echo call %d: payload mismatch len(out)=%d", i, len(out))
			}
		}
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		p50 := durations[len(durations)/2]
		maximum := durations[len(durations)-1]
		t.Logf("w3gate benchmark: calls=%d p50=%v max=%v pool=%+v", calls, p50, maximum, rt.Stats())
		if p50 > time.Second {
			t.Fatalf("benchmark p50 %v exceeds 1s ceiling", p50)
		}
		if maximum > 2*time.Second {
			t.Fatalf("benchmark max %v exceeds call timeout budget", maximum)
		}
	})

	t.Run("unapproved_wasi_import_default_deny", func(t *testing.T) {
		_, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{WasmBytes: wasmfixtures.UnapprovedWASIImportWASM(), ABIVersion: "1.1"})
		if !errors.Is(err, wasm.ErrUnapprovedWASIImport) {
			t.Fatalf("path_open guest must fail ErrUnapprovedWASIImport, got %v", err)
		}
	})

	t.Run("code_section_16mib_ceiling", func(t *testing.T) {
		_, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{WasmBytes: w3GateOversizedCodeWASM(), ABIVersion: "1.1"})
		if !errors.Is(err, wasm.ErrInvalidRuntimeConfig) {
			t.Fatalf("oversized code guest must fail ErrInvalidRuntimeConfig, got %v", err)
		}
	})

	t.Run("memory16mib_default_cap_traps_oom_guest", func(t *testing.T) {
		rt := w3GateSliceRuntime(t, wasmfixtures.OOM64MiBWASM(), nil)
		_, err := rt.TransformRawSlice(ctx, "w3oom-default", []byte("x"))
		if err == nil {
			t.Fatal("OOM guest under default 16 MiB cap must fault, got success")
		}
		kind := w3GateFaultKind(t, err)
		if kind != wasm.FaultKindTrap && kind != wasm.FaultKindOOM {
			t.Fatalf("OOM guest fault kind=%q, want trap|oom (err=%v)", kind, err)
		}
	})

	t.Run("memory_extended_approval_admits_in_ceiling_growth", func(t *testing.T) {
		// The canonical OOM fixture needs 1+1024 pages, one page
		// past even the absolute 1024-page approval ceiling, so it
		// traps under both caps — asserted here as the hard bound.
		hard := w3GateSliceRuntime(t, wasmfixtures.OOM64MiBWASM(), func(cfg *wasm.RuntimeConfig) {
			cfg.AllowExtendedMemory = true
			cfg.MemoryLimitPages = wasm.AbsoluteMaxMemoryLimitPages
		})
		if _, err := hard.TransformRawSlice(ctx, "w3oom-hard", []byte("x")); err == nil {
			t.Fatal("1025-page growth must trap even under extended approval")
		}
		// A guest growing 512 pages (32 MiB total) is denied by the
		// default 16 MiB cap but admitted by approved extended memory.
		growGuest := w3GateGrowWASM(512)
		def := w3GateSliceRuntime(t, growGuest, nil)
		if _, err := def.TransformRawSlice(ctx, "w3grow-default", []byte("x")); err == nil {
			t.Fatal("512-page growth under default 16 MiB cap must fault")
		}
		ext := w3GateSliceRuntime(t, growGuest, func(cfg *wasm.RuntimeConfig) {
			cfg.AllowExtendedMemory = true
			cfg.MemoryLimitPages = wasm.AbsoluteMaxMemoryLimitPages
		})
		if _, err := ext.TransformRawSlice(ctx, "w3grow-extended", []byte("x")); err != nil {
			t.Fatalf("512-page growth under approved extended memory must succeed, got %v", err)
		}
		// Config-layer ceiling: 1024 pages without extended approval
		// is rejected before any guest code can run.
		if _, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{
			WasmBytes: growGuest, ABIMode: wasm.ABIModeSliceTransform,
			MemoryLimitPages: wasm.AbsoluteMaxMemoryLimitPages,
			SliceTransform:   &wasm.SliceTransformConfig{Method: http.MethodPost, TargetURL: "https://api.example.com/v1/chat"},
		}); !errors.Is(err, wasm.ErrInvalidRuntimeConfig) {
			t.Fatalf("extended pages without approval: expected ErrInvalidRuntimeConfig, got %v", err)
		}
	})

	t.Run("watchdog_timeout_is_externally_bounded", func(t *testing.T) {
		rt := w3GateSliceRuntime(t, wasmfixtures.InfiniteLoopWASM(), func(cfg *wasm.RuntimeConfig) {
			cfg.CallTimeout = 200 * time.Millisecond
		})
		start := time.Now()
		_, err := rt.TransformRawSlice(ctx, "w3loop", []byte("x"))
		elapsed := time.Since(start)
		if w3GateFaultKind(t, err) != wasm.FaultKindTimeout {
			t.Fatalf("infinite loop kind=%q, want timeout (err=%v)", w3GateFaultKind(t, err), err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("watchdog returned after %v, want < 3s", elapsed)
		}
		t.Logf("w3gate watchdog: elapsed=%v", elapsed)
	})

	t.Run("faultguard_quarantine_isolates_installation", func(t *testing.T) {
		var quarantineCalls atomic.Int32
		fg := wasm.NewFaultGuard(wasm.FaultGuardConfig{
			MaxFaultsInWindow: 2,
			Window:            time.Minute,
			Quarantine: func(_ context.Context, id, _reason, _actor string) error {
				if id == "inst-w3gate-bad" {
					quarantineCalls.Add(1)
				}
				return nil
			},
		})
		bad := w3GateSliceRuntime(t, wasmfixtures.UnreachableTrapWASM(), func(cfg *wasm.RuntimeConfig) {
			cfg.InstallationID = "inst-w3gate-bad"
			cfg.FaultGuard = fg
		})
		quarantined := false
		for i := 0; i < 6 && !quarantined; i++ {
			_, err := bad.TransformRawSlice(ctx, fmt.Sprintf("w3fg-%d", i), []byte("x"))
			if err != nil && w3GateFaultKind(t, err) == wasm.FaultKindQuarantined {
				quarantined = true
			}
		}
		if !quarantined {
			t.Fatal("trap guest never reached FaultGuard quarantine within 6 calls")
		}
		if !fg.IsQuarantined("inst-w3gate-bad") {
			t.Fatal("FaultGuard.IsQuarantined(bad)=false after quarantine")
		}
		if quarantineCalls.Load() == 0 {
			t.Fatal("QuarantineFunc never invoked for trapped installation")
		}
		// Sibling installation on the same guard is undisturbed.
		good := w3GateSliceRuntime(t, wasmfixtures.EchoTransformWASM(), func(cfg *wasm.RuntimeConfig) {
			cfg.InstallationID = "inst-w3gate-good"
			cfg.FaultGuard = fg
		})
		out, err := good.TransformRawSlice(ctx, "w3fg-good", []byte("sibling-ok"))
		if err != nil {
			t.Fatalf("sibling echo after quarantine: %v", err)
		}
		if string(out) != "sibling-ok" {
			t.Fatalf("sibling echo mismatch: %q", out)
		}
		if fg.IsQuarantined("inst-w3gate-good") {
			t.Fatal("sibling installation wrongly quarantined")
		}
	})
}

func w3GateWaitWaiting(t *testing.T, s *wasm.DRRScheduler, org string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s.Waiting(org) == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("w3gate Waiting(%q) never reached %d (last=%d)", org, want, s.Waiting(org))
}

// TestW3GateDRRFairnessAndSaturation re-executes the DOM-17 §2.1
// oracles at gate level: tenant B is granted in the first round
// behind tenant A's backlog (scheduler), and pool admission sheds
// the over-cap waiter with the canonical 429 contract (runtime).
func TestW3GateDRRFairnessAndSaturation(t *testing.T) {
	ctx := context.Background()

	t.Run("cross_tenant_grant_behind_backlog", func(t *testing.T) {
		s := wasm.NewDRRScheduler(wasm.DRRConfig{})
		relA1, err := s.Acquire(ctx, "org-w3a")
		if err != nil {
			t.Fatalf("A1 Acquire: %v", err)
		}
		type grant struct {
			release func(time.Duration)
			err     error
		}
		acquireAsync := func(org string) chan grant {
			ch := make(chan grant, 1)
			go func() {
				rel, err := s.Acquire(ctx, org)
				ch <- grant{release: rel, err: err}
			}()
			return ch
		}
		a2 := acquireAsync("org-w3a")
		w3GateWaitWaiting(t, s, "org-w3a", 1)
		a3 := acquireAsync("org-w3a")
		w3GateWaitWaiting(t, s, "org-w3a", 2)

		b1 := acquireAsync("org-w3b")
		select {
		case g := <-b1:
			if g.err != nil {
				t.Fatalf("B1 Acquire: %v", g.err)
			}
			g.release(0)
		case <-time.After(5 * time.Second):
			t.Fatal("w3gate B1 never granted behind A's backlog")
		}
		relA1(0)
		for name, ch := range map[string]chan grant{"A2": a2, "A3": a3} {
			select {
			case g := <-ch:
				if g.err != nil {
					t.Fatalf("%s Acquire: %v", name, g.err)
				}
				g.release(0)
			case <-time.After(5 * time.Second):
				t.Fatalf("w3gate %s never granted after release", name)
			}
		}
	})

	t.Run("pool_saturation_canonical_429", func(t *testing.T) {
		sched := wasm.NewDRRScheduler(wasm.DRRConfig{MaxWaitingPerOrg: 1})
		rt := w3GateSliceRuntime(t, w3GateSlowPollWASM(), func(cfg *wasm.RuntimeConfig) {
			cfg.PoolSize = 1
			cfg.CallTimeout = 3 * time.Second
			cfg.DRR = sched
		})
		scopeCtx := wasm.WithEgressScope(ctx, wasm.EgressScope{OrgID: "org-w3a", RequestID: "w3drr"})
		call := func(id string) chan error {
			ch := make(chan error, 1)
			go func() {
				_, err := rt.TransformRawSlice(scopeCtx, id, []byte("x"))
				ch <- err
			}()
			return ch
		}
		c1 := call("w3drr-1")
		c2 := call("w3drr-2")
		w3GateWaitWaiting(t, sched, "org-w3a", 1)

		_, err := rt.TransformRawSlice(scopeCtx, "w3drr-3", []byte("x"))
		if !errors.Is(err, wasm.ErrDRRQueueSaturated) {
			t.Fatalf("w3gate over-cap waiter: expected ErrDRRQueueSaturated, got %v", err)
		}
		var satErr *wasm.QueueSaturatedError
		if !errors.As(err, &satErr) {
			t.Fatalf("w3gate saturation error type %T, want *QueueSaturatedError", err)
		}
		if satErr.HTTPStatus() != http.StatusTooManyRequests || satErr.CanonicalCode() != "extension_sandbox_queue_saturated" {
			t.Fatalf("w3gate saturation contract = %d/%q, want 429/extension_sandbox_queue_saturated", satErr.HTTPStatus(), satErr.CanonicalCode())
		}
		if err1 := <-c1; err1 != nil {
			t.Fatalf("w3gate first call must succeed: %v", err1)
		}
		if err2 := <-c2; err2 != nil {
			t.Fatalf("w3gate queued call must succeed after release: %v", err2)
		}
	})
}

func w3GateExtractRuntime(t *testing.T, guestPayload, abi string, hook *atomic.Int32) *wasm.Runtime {
	t.Helper()
	guest := w3GateCanonicalWASM(map[string][]byte{"extract_usage": []byte(guestPayload)})
	cfg := wasm.RuntimeConfig{WasmBytes: guest, PoolSize: 1, ABIVersion: abi}
	if hook != nil {
		cfg.OnLegacyMediaBridge = func() { hook.Add(1) }
	}
	rt, err := wasm.NewRuntime(context.Background(), cfg)
	if err != nil {
		t.Fatalf("w3gate NewRuntime(abi=%s): %v", abi, err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	return rt
}

func w3GateExtract(t *testing.T, rt *wasm.Runtime) (port.NormalizedUsage, error) {
	t.Helper()
	return rt.ExtractUsage(context.Background(), port.ExtractUsageInput{
		RequestID: "w3gate-extract", RawResponseOrTrailerBytes: []byte(`{}`),
	})
}

// TestW3GateMediaBridgeConformance executes CTV-ABI-01..05 live
// through the production host boundary and checks the frozen
// canonical error codes/statuses from the conformance register.
func TestW3GateMediaBridgeConformance(t *testing.T) {
	const exact = `"accuracy":"USAGE_ACCURACY_EXACT"`

	assertRejected := func(t *testing.T, err error, wantCode string, wantSentinel error) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected rejection %s, got success", wantCode)
		}
		if w3GateFaultKind(t, err) != wasm.FaultKindABIViolation {
			t.Fatalf("kind=%q, want abi_violation (err=%v)", w3GateFaultKind(t, err), err)
		}
		if !errors.Is(err, wantSentinel) {
			t.Fatalf("expected sentinel %v, got %v", wantSentinel, err)
		}
		if code := port.CanonicalErrorCode(err); code != wantCode {
			t.Fatalf("canonical code=%q, want %q", code, wantCode)
		}
		if status := port.CanonicalHTTPStatus(err); status != http.StatusBadGateway {
			t.Fatalf("canonical status=%d, want 502", status)
		}
	}

	t.Run("CTV-ABI-01_legacy_bridge_half_even", func(t *testing.T) {
		var hook atomic.Int32
		rt := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_input_seconds":1.2355}}`, "1.0", &hook)
		usage, err := w3GateExtract(t, rt)
		if err != nil {
			t.Fatalf("CTV-ABI-01 must accept: %v", err)
		}
		if usage.MediaUsage == nil || usage.MediaUsage.AudioInputMillis != 1236 || usage.MediaUsage.AudioInputSeconds != 0 {
			t.Fatalf("CTV-ABI-01 want 1236ms+zero float, got %+v", usage.MediaUsage)
		}
		if hook.Load() != 1 {
			t.Fatalf("CTV-ABI-01 legacy telemetry hook fired %d times, want 1", hook.Load())
		}
	})

	t.Run("CTV-ABI-02_v11_float_rejected", func(t *testing.T) {
		rt := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_input_seconds":0.5}}`, "1.1", nil)
		_, err := w3GateExtract(t, rt)
		assertRejected(t, err, "deprecated_float_media_usage", port.ErrDeprecatedFloatMediaUsage)
	})

	t.Run("CTV-ABI-03_v11_negative_zero_rejected", func(t *testing.T) {
		rt := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_input_seconds":-0}}`, "1.1", nil)
		_, err := w3GateExtract(t, rt)
		assertRejected(t, err, "deprecated_float_media_usage", port.ErrDeprecatedFloatMediaUsage)
	})

	t.Run("CTV-ABI-04_legacy_over_ceiling_rejected", func(t *testing.T) {
		rt := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_output_seconds":90000}}`, "1.0", nil)
		_, err := w3GateExtract(t, rt)
		assertRejected(t, err, "invalid_legacy_audio_duration", port.ErrInvalidLegacyAudioDuration)
		// NaN/Inf/negative cannot travel in guest JSON; the same
		// production boundary rejects them at the port oracle.
		for name, sec := range map[string]float64{"NaN": math.NaN(), "Inf": math.Inf(1), "neg": -1} {
			_, perr := port.NormalizeMediaUsageAtHostBoundary("1.0", port.MediaUsage{AudioInputSeconds: sec}, false)
			if !errors.Is(perr, port.ErrInvalidLegacyAudioDuration) {
				t.Fatalf("CTV-ABI-04 %s: expected ErrInvalidLegacyAudioDuration, got %v", name, perr)
			}
		}
	})

	t.Run("CTV-ABI-05_ambiguous_dual_fields_rejected", func(t *testing.T) {
		rt := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_input_seconds":1.0,"audio_input_millis":1000}}`, "1.0", nil)
		_, err := w3GateExtract(t, rt)
		assertRejected(t, err, "ambiguous_dual_audio_fields", port.ErrAmbiguousDualAudioFields)
	})

	t.Run("positive_controls", func(t *testing.T) {
		// ABI v1.1 exact integer millis pass through untouched.
		rt11 := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_input_millis":777}}`, "1.1", nil)
		usage, err := w3GateExtract(t, rt11)
		if err != nil {
			t.Fatalf("v1.1 millis control must accept: %v", err)
		}
		if usage.MediaUsage == nil || usage.MediaUsage.AudioInputMillis != 777 {
			t.Fatalf("v1.1 millis control want 777, got %+v", usage.MediaUsage)
		}
		// Legacy zero-seconds with millis is not a conversion.
		var hook atomic.Int32
		rt10 := w3GateExtractRuntime(t, `{"input_tokens":1,`+exact+`,"media_usage":{"audio_input_millis":42}}`, "1.0", &hook)
		usage, err = w3GateExtract(t, rt10)
		if err != nil {
			t.Fatalf("v1.0 millis control must accept: %v", err)
		}
		if usage.MediaUsage == nil || usage.MediaUsage.AudioInputMillis != 42 || hook.Load() != 0 {
			t.Fatalf("v1.0 millis control want 42/no-hook, got %+v hook=%d", usage.MediaUsage, hook.Load())
		}
	})
}

// w3GateValidDescriptor is a minimal valid tanpopo.ui.v1 document
// exercising the CTV-SEC-06/10 mutation points.
const w3GateValidDescriptor = `{
  "schema_version": "tanpopo.ui.v1",
  "package_id": "acme.w3gate-settings",
  "supported_locales": ["en","zh-Hans","zh-Hant","de","es","fr","id","it","ja","ko","pt","ru","th","tr","vi"],
  "data_sources": [
    {"source_id": "overview_data", "required_permission": "extensions:ui_data:read", "max_payload_bytes": 65536}
  ],
  "actions": [
    {"action_id": "save_settings", "risk_class": "MUTATING", "required_permission": "extensions:settings:write", "requires_if_match": true, "requires_csrf": true, "confirm_dialog_i18n_key": "ext.confirm_save"}
  ],
  "contributions": [
    {
      "contribution_id": "settings_main",
      "slot": "settings_form",
      "title_i18n_key": "ext.settings_title",
      "data_source_id": "overview_data",
      "submit_action_id": "save_settings",
      "required_permission": "extensions:ui_data:read",
      "root_nodes": [
        {"id": "sec_main", "node_type": "section", "i18n_key": "ext.section_main", "children": [
          {"id": "f_name", "node_type": "field.text", "i18n_key": "ext.field_name", "bind_path": "$.settings.name", "max_length": 128}
        ]}
      ]
    }
  ]
}`

// TestW3GateDeclarativeUIConformance executes CTV-SEC-06/10 live
// through the production tanpopo.ui.v1 validator (TP-IMP-0087).
func TestW3GateDeclarativeUIConformance(t *testing.T) {
	if _, _, err := ui.Validate([]byte(w3GateValidDescriptor)); err != nil {
		t.Fatalf("w3gate valid control rejected: %v", err)
	}
	reject := func(t *testing.T, name, doc string) {
		t.Helper()
		if doc == w3GateValidDescriptor {
			t.Fatalf("%s: mutation did not change the document", name)
		}
		if _, _, err := ui.Validate([]byte(doc)); !errors.Is(err, ui.ErrInvalidDescriptor) {
			t.Fatalf("%s: expected ErrInvalidDescriptor, got %v", name, err)
		}
	}

	t.Run("CTV-SEC-06_proto_pollution_bind_path", func(t *testing.T) {
		reject(t, "proto", strings.Replace(w3GateValidDescriptor, `$.settings.name`, `$.__proto__.polluted`, 1))
	})

	t.Run("CTV-SEC-06_depth5_section_nesting", func(t *testing.T) {
		deep := strings.Replace(w3GateValidDescriptor,
			`{"id": "f_name", "node_type": "field.text"`,
			`{"id":"d2","node_type":"section","i18n_key":"ext.d2","children":[{"id":"d3","node_type":"section","i18n_key":"ext.d3","children":[{"id":"d4","node_type":"section","i18n_key":"ext.d4","children":[{"id":"d5","node_type":"section","i18n_key":"ext.d5","children":[{"id":"leaf1","node_type":"alert","tone":"info","i18n_key":"ext.a1"}]}]}]},{"id": "f_name", "node_type": "field.text"`, 1)
		reject(t, "depth5", deep)
	})

	t.Run("CTV-SEC-10_host_route_endpoint", func(t *testing.T) {
		doc := strings.Replace(w3GateValidDescriptor,
			`"action_id": "save_settings"`,
			`"action_id": "save_settings", "endpoint_path": "/admin/v1/virtual-keys"`, 1)
		reject(t, "host-route", doc)
	})

	t.Run("CTV-SEC-10_mutating_without_confirm", func(t *testing.T) {
		doc := strings.Replace(w3GateValidDescriptor, `, "confirm_dialog_i18n_key": "ext.confirm_save"`, ``, 1)
		reject(t, "no-confirm", doc)
	})
}

func w3GateRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("w3gate repo root %s not found: %v", root, err)
	}
	return root
}

// w3GateGzipInitialJS mirrors scripts/check-bundle-size.mjs: gzip
// (default level 6) of every <script src> entry in dist/index.html.
func w3GateGzipInitialJS(distDir string) (int64, []string, error) {
	html, err := os.ReadFile(filepath.Join(distDir, "index.html"))
	if err != nil {
		return 0, nil, err
	}
	re := regexp.MustCompile(`<script[^>]+src="([^"]+)"`)
	var paths []string
	var total int64
	for _, m := range re.FindAllStringSubmatch(string(html), -1) {
		rel := strings.TrimPrefix(m[1], "/")
		entry, err := os.ReadFile(filepath.Join(distDir, filepath.FromSlash(rel)))
		if err != nil {
			return 0, nil, err
		}
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		if _, err := gw.Write(entry); err != nil {
			return 0, nil, err
		}
		if err := gw.Close(); err != nil {
			return 0, nil, err
		}
		total += int64(buf.Len())
		paths = append(paths, m[1])
	}
	if len(paths) == 0 {
		return 0, nil, fmt.Errorf("no initial JavaScript entry in dist/index.html")
	}
	return total, paths, nil
}

// TestW3GateBundleBudget is the NFR-013 console budget leg: the
// shipped synced internal/webui/dist artifact (the one go:embed
// serves) must measure <= 250 KB gzip. The synthetic over-budget
// probe proves the oracle can deny.
func TestW3GateBundleBudget(t *testing.T) {
	const maxGzipBytes = 250_000
	distDir := filepath.Join(w3GateRepoRoot(t), "internal", "webui", "dist")
	total, paths, err := w3GateGzipInitialJS(distDir)
	if err != nil {
		t.Fatalf("w3gate bundle source unreadable (dist-less builds prove nothing): %v", err)
	}
	t.Logf("w3gate bundle: initial JS gzip=%d bytes entries=%v limit=%d", total, paths, maxGzipBytes)
	if total > maxGzipBytes {
		t.Fatalf("w3gate initial JS gzip %d exceeds %d by %d bytes", total, maxGzipBytes, total-maxGzipBytes)
	}

	// Denial self-check: the same gzip accounting must flag a
	// synthetic over-budget payload (a case that cannot deny is
	// unevidenced, never passed). Incompressible bytes keep the
	// gzip size honest.
	raw := make([]byte, maxGzipBytes+100_000)
	if _, err := cryptorand.Read(raw); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if int64(buf.Len()) <= maxGzipBytes {
		t.Fatalf("w3gate denial self-check broken: synthetic gzip=%d still under budget", buf.Len())
	}
}

var w3GateLocales = []string{
	"de", "en", "es", "fr", "id", "it", "ja", "ko", "pt", "ru", "th", "tr", "vi", "zh-Hans", "zh-Hant",
}

func w3GatePlaceholders(s string) map[string]bool {
	out := map[string]bool{}
	re := regexp.MustCompile(`\{\{(\w+)\}\}`)
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		out[m[1]] = true
	}
	return out
}

func w3GateCheckCatalogSet(t *testing.T, label, dir string) {
	t.Helper()
	load := func(loc string) map[string]string {
		raw, err := os.ReadFile(filepath.Join(dir, loc+".json"))
		if err != nil {
			t.Fatalf("w3gate [%s] missing %s.json: %v", label, loc, err)
		}
		var data map[string]string
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("w3gate [%s] %s.json invalid: %v", label, loc, err)
		}
		return data
	}
	en := load("en")
	if len(en) == 0 {
		t.Fatalf("w3gate [%s] en.json is empty", label)
	}
	for key, val := range en {
		if strings.TrimSpace(val) == "" {
			t.Fatalf("w3gate [%s] en key %q is empty", label, key)
		}
	}
	for _, loc := range w3GateLocales {
		data := load(loc)
		for key := range en {
			val, ok := data[key]
			if !ok {
				t.Fatalf("w3gate [%s] %s missing key %q", label, loc, key)
			}
			if strings.TrimSpace(val) == "" {
				t.Fatalf("w3gate [%s] %s key %q is empty", label, loc, key)
			}
			want, got := w3GatePlaceholders(en[key]), w3GatePlaceholders(val)
			if len(want) != len(got) {
				t.Fatalf("w3gate [%s] %s key %q placeholder mismatch: en=%v got=%v", label, loc, key, want, got)
			}
			for ph := range want {
				if !got[ph] {
					t.Fatalf("w3gate [%s] %s key %q placeholder mismatch: en=%v got=%v", label, loc, key, want, got)
				}
			}
		}
		for key := range data {
			if _, ok := en[key]; !ok {
				t.Fatalf("w3gate [%s] %s has extra key %q", label, loc, key)
			}
		}
	}
}

// TestW3GateLocaleCatalogParity is the Go-side NFR-014/015 leg:
// exact-set key and placeholder parity across all 15 locales in
// both shipped catalog sets. The TypeScript AST enum-leak sweep
// (PG-003) executes in the console check:i18n leg recorded as
// gate evidence; this leg independently re-checks catalog truth.
func TestW3GateLocaleCatalogParity(t *testing.T) {
	root := w3GateRepoRoot(t)
	w3GateCheckCatalogSet(t, "web", filepath.Join(root, "web", "console", "src", "i18n", "locales"))
	w3GateCheckCatalogSet(t, "go", filepath.Join(root, "internal", "pkg", "i18n", "locales"))
	// The shipped Go catalog set must expose exactly the 15 codes.
	entries, err := os.ReadDir(filepath.Join(root, "internal", "pkg", "i18n", "locales"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			seen[strings.TrimSuffix(e.Name(), ".json")] = true
		}
	}
	if len(seen) != len(w3GateLocales) {
		t.Fatalf("w3gate go catalog locale count=%d, want %d (%v)", len(seen), len(w3GateLocales), seen)
	}
	for _, loc := range w3GateLocales {
		if !seen[loc] {
			t.Fatalf("w3gate go catalog missing locale %q", loc)
		}
	}
}

type w3GateAuditCapture struct{ n atomic.Int32 }

func (a *w3GateAuditCapture) Append(_ context.Context, _ storageport.AuditEvent) error {
	a.n.Add(1)
	return nil
}

func (a *w3GateAuditCapture) AppendTx(ctx context.Context, _ *sql.Tx, ev storageport.AuditEvent) error {
	return a.Append(ctx, ev)
}

func w3GateManifestYAML(pkgID, wasmSHA string) []byte {
	return []byte(fmt.Sprintf(`apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: %q
  name: "W3Gate Test Adapter"
  version: "0.1.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "sandboxed_wasm"
  entrypoint: "dist/adapter.wasm"
  sha256: %q
  quotas:
    maxMemoryMib: 16
    maxCpuMsPerCall: 15
    maxStreamChunkCpuMs: 5
capabilities:
  - type: "provider_adapter"
    adapterSlug: "acme"
    supportedDialects: ["openai_compatible"]
    authMethods:
      - id: "api_key_header"
        mode: "host_blind_inject"
        headerName: "Authorization"
secretSlots:
permissions:
  networkEgress:
    allowedHosts:
      - "api.example.com"
    allowPrivateIp: false
    requireTls: true
  hooks:
    - "provider:transform_request"
`, pkgID, wasmSHA))
}

func w3GateTPKGBytes(t *testing.T, manifest, wasmBytes []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range []struct {
		name string
		body []byte
	}{{"manifest.yaml", manifest}, {"dist/adapter.wasm", wasmBytes}} {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), ModTime: time.Unix(0, 0).UTC()}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestW3GateUnsignedInstallHonesty is the install/upgrade honesty
// leg (TP-IMP-0088/0089, ADR-CAND-04): unsigned packages are denied
// under VERIFIED_ONLY at stage time and at org-policy enablement,
// and when admitted under ANY_APPROVED they carry the honest
// unverified_external tier with signature_verified=false.
func TestW3GateUnsignedInstallHonesty(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(tmp, "w3gate.db")})
	if err != nil {
		t.Fatalf("w3gate sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	nowMs := time.Now().UnixMilli()
	verifiedOrg, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		Slug: "w3gate-verified", DisplayName: "W3Gate Verified Org", MinPluginTrust: storageport.MinTrustVerifiedOnly,
	})
	if err != nil {
		t.Fatalf("w3gate verified org: %v", err)
	}
	anyOrg, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		Slug: "w3gate-any", DisplayName: "W3Gate Any Org", MinPluginTrust: storageport.MinTrustAnyApproved,
	})
	if err != nil {
		t.Fatalf("w3gate any org: %v", err)
	}
	// SECURITY_REVIEWER actor for org-policy enablement checks.
	actorID := "prc_w3gate_sec9"
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, 'HUMAN_LOCAL', 'sec@w3gate.test', 'ACTIVE', 1, ?, ?)`,
		actorID, verifiedOrg.ID, nowMs, nowMs); err != nil {
		t.Fatalf("w3gate actor principal: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_w3gate_sec9', ?, ?, 'ORG', ?, 'SECURITY_REVIEWER', 1, ?)`,
		verifiedOrg.ID, actorID, verifiedOrg.ID, nowMs); err != nil {
		t.Fatalf("w3gate actor binding: %v", err)
	}

	svc, err := installer.NewLifecycleService(installer.ServiceConfig{
		DB:           st.RawDB(),
		Audit:        &w3GateAuditCapture{},
		PluginsDir:   filepath.Join(tmp, "plugins"),
		LockfilePath: filepath.Join(tmp, "tanpopo.lock"),
	})
	if err != nil {
		t.Fatalf("w3gate NewLifecycleService: %v", err)
	}

	wasmBytes := wasmfixtures.EchoTransformWASM()
	sum := sha256.Sum256(wasmBytes)
	// One package ID per leg: the installer permits a single pending
	// registration per package, so legs stage distinct packages.
	stage := func(pkgID, targetOrg, uri string) (*installer.StageInstallResult, error) {
		manifest := w3GateManifestYAML(pkgID, hex.EncodeToString(sum[:]))
		return svc.StageFreshInstall(ctx, installer.StageInstallRequest{
			ArchiveReader: bytes.NewReader(w3GateTPKGBytes(t, manifest, wasmBytes)),
			Source:        installer.SourceSpec{Kind: installer.SourceKindLocalArchive, URI: uri},
			TargetOrgID:   targetOrg,
		})
	}

	t.Run("verified_only_denies_unsigned_at_stage", func(t *testing.T) {
		if _, err := stage("@external/w3gate-unsigned-a", verifiedOrg.ID, "./w3gate-unsigned-a.tpkg"); !errors.Is(err, installer.ErrOrgTrustPolicyDenied) {
			t.Fatalf("w3gate VERIFIED_ONLY stage: expected ErrOrgTrustPolicyDenied, got %v", err)
		}
	})

	t.Run("any_approved_admits_with_honest_unverified_tier", func(t *testing.T) {
		res, err := stage("@external/w3gate-unsigned-b", anyOrg.ID, "./w3gate-unsigned-b.tpkg")
		if err != nil {
			t.Fatalf("w3gate ANY_APPROVED stage must admit: %v", err)
		}
		if res.Provenance.OriginTrustTier != lockfile.TrustTierUnverifiedExternal {
			t.Fatalf("w3gate provenance tier=%q, want %q", res.Provenance.OriginTrustTier, lockfile.TrustTierUnverifiedExternal)
		}
		if res.Provenance.SignatureVerified {
			t.Fatal("w3gate unsigned package claims SignatureVerified=true")
		}
		if res.Installation.OriginTrustTier != lockfile.TrustTierUnverifiedExternal {
			t.Fatalf("w3gate installation tier=%q, want unverified_external (honest label)", res.Installation.OriginTrustTier)
		}
	})

	t.Run("verified_only_denies_at_org_policy_enablement", func(t *testing.T) {
		res, err := stage("@external/w3gate-unsigned-c", "", "./w3gate-unsigned-c.tpkg")
		if err != nil {
			t.Fatalf("w3gate global stage: %v", err)
		}
		if err := svc.SetOrgExtensionPolicy(ctx, verifiedOrg.ID, res.Installation.PackageID, true, nil, actorID); !errors.Is(err, installer.ErrOrgTrustPolicyDenied) {
			t.Fatalf("w3gate VERIFIED_ONLY enablement: expected ErrOrgTrustPolicyDenied, got %v", err)
		}
	})
}

const w3GateMasterKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func w3GateFreePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return fmt.Sprintf("%d", ln.Addr().(*net.TCPAddr).Port)
}

func w3GateFilteredEnv() []string {
	drop := map[string]bool{
		"TANPOPO_URL": true, "TANPOPO_ADMIN_TOKEN": true, "TANPOPO_ORG": true,
		"TANPOPO_PROFILE": true, "TANPOPO_PROJECT": true, "TANPOPO_ENV": true,
		"TANPOPO_CONFIG_DIR": true, "TANPOPO_DATA_DIR": true, "TANPOPO_MASTER_KEY": true,
		"TANPOPO_PG_DSN": true, "TANPOPO_STORAGE_ENGINE": true, "TANPOPO_LISTEN_ADDR": true,
		"TANPOPO_METRICS_LISTEN": true,
	}
	out := []string{}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !drop[name] {
			out = append(out, entry)
		}
	}
	return out
}

func w3GateTailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func w3GateWaitHealth(t *testing.T, client *http.Client, base string, logBuf *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("w3gate serve never healthy; log:\n%s", w3GateTailString(logBuf.String(), 6000))
}

func w3GatePostJSON(t *testing.T, client *http.Client, url string, body map[string]any, headers map[string]string) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("w3gate POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("w3gate POST %s status=%d body=%s", url, resp.StatusCode, w3GateTailString(string(respBody), 2000))
	}
	var out map[string]any
	if err := json.Unmarshal(respBody, &out); err != nil {
		t.Fatalf("w3gate POST %s decode: %v body=%s", url, err, respBody)
	}
	return out
}

func w3GateTOTPCode(t *testing.T, secretBase32 string, now time.Time) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secretBase32)))
	if err != nil {
		secret, err = base32.StdEncoding.DecodeString(strings.ToUpper(strings.TrimSpace(secretBase32)))
		if err != nil {
			t.Fatalf("w3gate TOTP secret decode: %v", err)
		}
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(now.Unix()/30))
	mac := hmac.New(sha1.New, secret)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset]&0x7f) << 24) | (uint32(sum[offset+1]) << 16) | (uint32(sum[offset+2]) << 8) | uint32(sum[offset+3])
	return fmt.Sprintf("%06d", code%1_000_000)
}

// TestW3GateRealBinaryRemoteCLI is the real-binary leg (§1/§6):
// a compiled tanpopo binary serves SQLite, the Remote CLI logs in
// with a PAT over --token-stdin and reads/writes through profiles,
// and forged credentials are denied fail-closed. Mocked-server
// variants do not count toward this gate.
func TestW3GateRealBinaryRemoteCLI(t *testing.T) {
	root := w3GateRepoRoot(t)
	binName := "tanpopo"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	bin := filepath.Join(t.TempDir(), binName)
	build := exec.Command("go", "build", "-o", bin, "./cmd/tanpopo")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("w3gate go build ./cmd/tanpopo: %v\n%s", err, w3GateTailString(string(out), 4000))
	}

	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	cfgHome := filepath.Join(tmp, "cfg")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgHome, 0o755); err != nil {
		t.Fatal(err)
	}
	base := "http://127.0.0.1:" + w3GateFreePort(t)
	serveEnv := append(w3GateFilteredEnv(),
		"TANPOPO_DATA_DIR="+dataDir,
		"TANPOPO_MASTER_KEY="+w3GateMasterKey,
		"TANPOPO_LOGIN_HMAC_KEY=fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		"TANPOPO_LISTEN_ADDR="+strings.TrimPrefix(base, "http://"),
		"TANPOPO_STORAGE_ENGINE=sqlite",
		"TANPOPO_OFFLINE=true",
		// Ephemeral metrics bind: never inherit the fixed default
		// port, which collides on shared hosts (SA Low finding).
		"TANPOPO_METRICS_LISTEN=127.0.0.1:0",
	)
	var serveLog bytes.Buffer
	serve := exec.Command(bin, "serve")
	serve.Env = serveEnv
	serve.Stdout = &serveLog
	serve.Stderr = &serveLog
	serve.Stdin = nil
	if err := serve.Start(); err != nil {
		t.Fatalf("w3gate start serve: %v", err)
	}
	defer func() {
		_ = serve.Process.Kill()
		_ = serve.Wait()
	}()
	client := netguard.NewHTTPClient()
	client.Timeout = 10 * time.Second
	w3GateWaitHealth(t, client, base, &serveLog)

	tokenPath := filepath.Join(dataDir, "bootstrap.token")
	var bootstrapToken string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(tokenPath)
		if err == nil && strings.TrimSpace(string(raw)) != "" {
			bootstrapToken = strings.TrimSpace(string(raw))
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if bootstrapToken == "" {
		t.Fatalf("w3gate bootstrap.token never appeared; serve log:\n%s", w3GateTailString(serveLog.String(), 4000))
	}
	complete := w3GatePostJSON(t, client, base+"/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                bootstrapToken,
		"owner_email":                    "owner@w3gate.test",
		"owner_password":                 "w3gate-owner-password-123",
		"org_name":                       "W3GateOrg",
		"project_name":                   "default",
		"master_kek_backup_acknowledged": true,
	}, nil)
	orgID, _ := complete["org_id"].(string)
	if orgID == "" {
		t.Fatalf("w3gate bootstrap response missing org_id: %v", complete)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	sessionClient := netguard.NewHTTPClient()
	sessionClient.Timeout = 10 * time.Second
	sessionClient.Jar = jar
	loginResp := w3GatePostJSON(t, sessionClient, base+"/admin/v1/auth/login", map[string]any{
		"email":    "owner@w3gate.test",
		"password": "w3gate-owner-password-123",
	}, nil)
	csrfToken, _ := loginResp["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("w3gate login missing csrf_token: %v", loginResp)
	}
	enroll := w3GatePostJSON(t, sessionClient, base+"/admin/v1/auth/mfa/enroll", map[string]any{
		"factor_kind": "TOTP_SHA1", "label": "w3gate",
	}, map[string]string{"X-CSRF-Token": csrfToken})
	secretBase32, _ := enroll["secret_base32"].(string)
	if secretBase32 == "" {
		t.Fatalf("w3gate mfa enroll missing secret: %v", enroll)
	}
	w3GatePostJSON(t, sessionClient, base+"/admin/v1/auth/mfa/verify", map[string]any{
		"factor_kind": "TOTP_SHA1",
		"code":        w3GateTOTPCode(t, secretBase32, time.Now()),
	}, map[string]string{"X-CSRF-Token": csrfToken})
	var scopedRoles []any
	if roles, ok := loginResp["roles"].([]any); ok {
		scopedRoles = roles
	}
	if len(scopedRoles) == 0 {
		t.Fatalf("w3gate login carries no roles: %v", loginResp)
	}
	tokenResp := w3GatePostJSON(t, sessionClient, base+"/admin/v1/tokens", map[string]any{
		"token_kind": "PAT", "name": "w3gate-pat", "scoped_roles": scopedRoles,
	}, map[string]string{"X-CSRF-Token": csrfToken})
	pat, _ := tokenResp["plaintext_token_once"].(string)
	if pat == "" {
		t.Fatalf("w3gate token create missing plaintext: %v", tokenResp)
	}

	runCLI := func(stdin string, args ...string) (string, string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(w3GateFilteredEnv(), "XDG_CONFIG_HOME="+cfgHome)
		cmd.Stdin = strings.NewReader(stdin)
		var stdout, stderrText bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderrText
		err := cmd.Run()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		return stdout.String(), stderrText.String(), code
	}
	mustRun := func(stdin string, args ...string) string {
		stdout, stderrText, code := runCLI(stdin, args...)
		if code != 0 {
			t.Fatalf("w3gate tanpopo %s exit=%d stdout=%q stderr=%q serveLog=%s",
				strings.Join(args, " "), code, stdout, stderrText, w3GateTailString(serveLog.String(), 2000))
		}
		return stdout
	}

	mustRun(pat+"\n", "--admin-url", base, "login", "--method", "pat", "--token-stdin", "--profile", "w3gate", "--org", orgID)
	whoami := mustRun("", "--profile", "w3gate", "whoami", "--output", "json")
	if !strings.Contains(whoami, "service-account") {
		t.Fatalf("w3gate whoami missing PAT principal: %s", whoami)
	}
	createdOrg := mustRun("", "--profile", "w3gate", "org", "create", "--set", "name=W3GateChild", "--set", "slug=w3gatechild", "--output", "json")
	if !strings.Contains(createdOrg, "W3GateChild") {
		t.Fatalf("w3gate org create missing name: %s", createdOrg)
	}

	// Forged PAT: never reaches a successful whoami (fail-closed at
	// login validation or at the first authenticated read).
	_, _, loginCode := runCLI("w3gate-forged-token\n", "--admin-url", base, "login", "--method", "pat", "--token-stdin", "--profile", "w3gate-forged", "--org", orgID)
	forgedOK := false
	if loginCode == 0 {
		fstdout, _, whoamiCode := runCLI("", "--profile", "w3gate-forged", "whoami", "--output", "json")
		forgedOK = whoamiCode == 0 && strings.Contains(fstdout, "service-account")
	}
	if forgedOK {
		t.Fatal("w3gate forged PAT reached authenticated whoami (fail-open)")
	}

	// Plane separation: admin PAT on the data plane is denied.
	req, err := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(
		`{"model":"w3gate","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+pat)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("w3gate data-plane probe: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("w3gate PAT on /v1/chat/completions status=%d, want 401", resp.StatusCode)
	}
}
