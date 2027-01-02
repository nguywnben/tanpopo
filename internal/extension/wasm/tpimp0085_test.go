// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm_test

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
)

// ---- Minimal guest builders for TP-IMP-0085 probes ----

func iconst(v int64) []byte { return append([]byte{0x41}, sleb128Int64(v)...) }
func lconst(v int64) []byte { return append([]byte{0x42}, sleb128Int64(v)...) }
func callIdx(idx uint32) []byte {
	return append([]byte{0x10}, uleb128(idx)...)
}
func store32() []byte { return []byte{0x36, 0x02, 0x00} } // i32.store align=4 offset=0

func packedRet(ptr, length uint32) []byte {
	return lconst(int64((uint64(ptr) << 32) | uint64(length)))
}

// buildCallProbeWASM builds a slice-transform guest whose transform
// imports (modName.fnName) as func 0 and executes body (which must end
// with a packed i64 return), then 0x0b end appended by caller body.
func buildCallProbeWASM(modName, fnName string, importSig []byte, body []byte) []byte {
	typeSec := []byte{0x02}
	typeSec = append(typeSec, importSig...)
	typeSec = append(typeSec, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e) // (i32,i32)->i64

	var imp []byte
	imp = append(imp, 0x01)
	imp = append(imp, wasmString(modName)...)
	imp = append(imp, wasmString(fnName)...)
	imp = append(imp, 0x00, 0x00)

	var exp []byte
	exp = append(exp, 0x02)
	exp = append(exp, wasmString("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, wasmString("transform")...)
	exp = append(exp, 0x00, 0x01)

	fullBody := append([]byte{0x00}, body...)
	fullBody = append(fullBody, 0x0b)
	var code []byte
	code = append(code, 0x01)
	code = append(code, uleb128(uint32(len(fullBody)))...)
	code = append(code, fullBody...)

	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	out = append(out, wasmSection(1, typeSec)...)
	out = append(out, wasmSection(2, imp)...)
	out = append(out, wasmSection(3, []byte{0x01, 0x01})...)
	out = append(out, wasmSection(5, []byte{0x01, 0x01, 0x01, 0x80, 0x02})...)
	out = append(out, wasmSection(7, exp)...)
	out = append(out, wasmSection(10, code)...)
	return out
}

// buildImportOnlyWASM builds a canonical-mode guest importing one func
// (index 0) plus a defined transform entrypoint (index 1).
func buildImportOnlyWASM(modName, fnName string, sig []byte) []byte {
	var imp []byte
	imp = append(imp, 0x01)
	imp = append(imp, wasmString(modName)...)
	imp = append(imp, wasmString(fnName)...)
	imp = append(imp, 0x00, 0x00)
	var exp []byte
	exp = append(exp, 0x02)
	exp = append(exp, wasmString("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, wasmString("transform")...)
	exp = append(exp, 0x00, 0x01)
	// transform body: 0 locals; i64.const 0; end
	body := []byte{0x00, 0x42, 0x00, 0x0b}
	var code []byte
	code = append(code, 0x01)
	code = append(code, uleb128(uint32(len(body)))...)
	code = append(code, body...)

	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	typeSec := append([]byte{0x02}, sig...)
	typeSec = append(typeSec, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e) // (i32,i32)->i64
	out = append(out, wasmSection(1, typeSec)...)
	out = append(out, wasmSection(2, imp)...)
	out = append(out, wasmSection(3, []byte{0x01, 0x01})...)
	out = append(out, wasmSection(5, []byte{0x01, 0x01, 0x01, 0x80, 0x02})...)
	out = append(out, wasmSection(7, exp)...)
	out = append(out, wasmSection(10, code)...)
	return out
}

var (
	sigVoidI32  = []byte{0x60, 0x00, 0x01, 0x7f}                         // ()->i32
	sig2I32     = []byte{0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7f}             // (i32,i32)->i32
	sig1I32     = []byte{0x60, 0x01, 0x7f, 0x01, 0x7f}                   // (i32)->i32
	sigClock    = []byte{0x60, 0x03, 0x7f, 0x7e, 0x7f, 0x01, 0x7f}       // (i32,i64,i32)->i32
	sig4I32     = []byte{0x60, 0x04, 0x7f, 0x7f, 0x7f, 0x7f, 0x01, 0x7f} // (i32,i32,i32,i32)->i32
	sigProcExit = []byte{0x60, 0x01, 0x7f, 0x00}                         // (i32)->()
	sigBlobRead = []byte{0x60, 0x05, 0x7f, 0x7f, 0x7e, 0x7f, 0x7f, 0x01, 0x7f}
	sigMetric   = []byte{0x60, 0x02, 0x7f, 0x7e, 0x00}
	sigVoid     = []byte{0x60, 0x00, 0x00}
)

func TestTP0085WasiAllowlistValidationMatrix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	type tc struct {
		name string
		wasm []byte
		abi  string
		ok   bool
	}
	cases := []tc{
		{"v11_sched_yield_ok", buildImportOnlyWASM("wasi_snapshot_preview1", "sched_yield", sigVoidI32), "1.1", true},
		{"v11_environ_get_ok", buildImportOnlyWASM("wasi_snapshot_preview1", "environ_get", sig2I32), "1.1", true},
		{"v11_sock_recv_rejected", buildImportOnlyWASM("wasi_snapshot_preview1", "sock_recv", sig4I32), "1.1", false},
		{"v11_path_open_rejected", buildImportOnlyWASM("wasi_snapshot_preview1", "path_open", sig2I32), "1.1", false},
		{"v11_wrong_sig_rejected", buildImportOnlyWASM("wasi_snapshot_preview1", "environ_get", sigVoid), "1.1", false},
		{"v10_sched_yield_rejected", buildImportOnlyWASM("wasi_snapshot_preview1", "sched_yield", sigVoidI32), "1.0", false},
		{"raw_environ_get_rejected", buildImportOnlyWASM("wasi_snapshot_preview1", "environ_get", sig2I32), "", false},
		{"v11_blob_read_ok", buildImportOnlyWASM(wasm.HostModuleName, wasm.HostFuncBlobReadRange, sigBlobRead), "1.1", true},
		{"v11_metric_ok", buildImportOnlyWASM(wasm.HostModuleName, wasm.HostFuncEmitDiagnosticMetric, sigMetric), "1.1", true},
		{"v10_blob_read_rejected", buildImportOnlyWASM(wasm.HostModuleName, wasm.HostFuncBlobReadRange, sigBlobRead), "1.0", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{WasmBytes: tc.wasm, ABIVersion: tc.abi})
			if tc.ok {
				if err != nil {
					t.Fatalf("expected acceptance, got %v", err)
				}
				_ = rt.Close(ctx)
				return
			}
			if !errors.Is(err, wasm.ErrUnapprovedWASIImport) {
				t.Fatalf("expected ErrUnapprovedWASIImport, got %v", err)
			}
		})
	}
	if _, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{WasmBytes: buildImportOnlyWASM("wasi_snapshot_preview1", "sched_yield", sigVoidI32), ABIVersion: "9.9"}); !errors.Is(err, wasm.ErrInvalidRuntimeConfig) {
		t.Fatalf("unsupported ABIVersion must fail with ErrInvalidRuntimeConfig, got %v", err)
	}
}

func newSliceProbeRuntime(t *testing.T, guest []byte) *wasm.Runtime {
	t.Helper()
	rt, err := wasm.NewRuntime(context.Background(), wasm.RuntimeConfig{
		WasmBytes:      guest,
		PoolSize:       1,
		AllowedHosts:   []string{"api.example.com"},
		ABIVersion:     "1.1",
		ABIMode:        wasm.ABIModeSliceTransform,
		SliceTransform: &wasm.SliceTransformConfig{Method: http.MethodPost, TargetURL: "https://api.example.com/v1/chat"},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	return rt
}

func TestTP0085WasiStubProbes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// args_sizes_get: argc/bufsize zeroed at [0],[4]; errno==0 stored at [8].
	{
		body := append([]byte{}, iconst(8)...)
		body = append(body, iconst(0)...)
		body = append(body, iconst(4)...)
		body = append(body, callIdx(0)...)
		body = append(body, store32()...)
		body = append(body, packedRet(0, 12)...)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "args_sizes_get", sig2I32, body))
		out, err := rt.TransformRawSlice(ctx, "probe-args", []byte("x"))
		if err != nil {
			t.Fatalf("args_sizes_get probe: %v", err)
		}
		if len(out) != 12 || binary.LittleEndian.Uint32(out[0:4]) != 0 || binary.LittleEndian.Uint32(out[4:8]) != 0 || binary.LittleEndian.Uint32(out[8:12]) != 0 {
			t.Fatalf("args_sizes_get must write argc=0 bufsize=0 errno=0, got %x", out)
		}
	}
	// sched_yield -> errno 0 at [0].
	{
		body := append([]byte{}, iconst(0)...)
		body = append(body, callIdx(0)...)
		body = append(body, store32()...)
		body = append(body, packedRet(0, 4)...)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "sched_yield", sigVoidI32, body))
		out, err := rt.TransformRawSlice(ctx, "probe-yield", []byte("x"))
		if err != nil {
			t.Fatalf("sched_yield probe: %v", err)
		}
		if len(out) != 4 || binary.LittleEndian.Uint32(out) != 0 {
			t.Fatalf("sched_yield must return errno 0, got %x", out)
		}
	}
	// fd_close(0) -> ERRNO_BADF (8).
	{
		body := append([]byte{}, iconst(0)...)
		body = append(body, iconst(0)...)
		body = append(body, callIdx(0)...)
		body = append(body, store32()...)
		body = append(body, packedRet(0, 4)...)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "fd_close", sig1I32, body))
		out, err := rt.TransformRawSlice(ctx, "probe-fdclose", []byte("x"))
		if err != nil {
			t.Fatalf("fd_close probe: %v", err)
		}
		if len(out) != 4 || binary.LittleEndian.Uint32(out) != 8 {
			t.Fatalf("fd_close must return BADF=8, got %x", out)
		}
	}
	// clock_time_get(1, 0, 0): timestamp u64 at [0] non-zero; errno 0 at [8].
	{
		body := append([]byte{}, iconst(8)...)
		body = append(body, iconst(1)...)
		body = append(body, lconst(0)...)
		body = append(body, iconst(0)...)
		body = append(body, callIdx(0)...)
		body = append(body, store32()...)
		body = append(body, packedRet(0, 12)...)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "clock_time_get", sigClock, body))
		out, err := rt.TransformRawSlice(ctx, "probe-clock", []byte("x"))
		if err != nil {
			t.Fatalf("clock_time_get probe: %v", err)
		}
		if len(out) != 12 || binary.LittleEndian.Uint64(out[0:8]) == 0 || binary.LittleEndian.Uint32(out[8:12]) != 0 {
			t.Fatalf("clock_time_get must write monotonic ts + errno 0, got %x", out)
		}
	}
	// random_get(16, 4): errno 0 at [8]; bytes at [16..20) returned packed.
	{
		body := append([]byte{}, iconst(8)...)
		body = append(body, iconst(16)...)
		body = append(body, iconst(4)...)
		body = append(body, callIdx(0)...)
		body = append(body, store32()...)
		body = append(body, packedRet(16, 4)...)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "random_get", sig2I32, body))
		out, err := rt.TransformRawSlice(ctx, "probe-random", []byte("x"))
		if err != nil {
			t.Fatalf("random_get probe: %v", err)
		}
		if len(out) != 4 || (out[0] == 0 && out[1] == 0 && out[2] == 0 && out[3] == 0) {
			t.Fatalf("random_get must fill non-zero bytes, got %x", out)
		}
	}
	// poll_oneoff clock-only with zero timeout: nevents u32 == 1 at [256].
	{
		body := append([]byte{}, iconst(2)...)
		body = append(body, iconst(0)...)
		body = append(body, iconst(64)...)
		body = append(body, iconst(1)...)
		body = append(body, iconst(256)...)
		body = append(body, callIdx(0)...)
		body = append(body, store32()...)
		body = append(body, packedRet(256, 4)...)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "poll_oneoff", sig4I32, body))
		out, err := rt.TransformRawSlice(ctx, "probe-poll", []byte("x"))
		if err != nil {
			t.Fatalf("poll_oneoff probe: %v", err)
		}
		if len(out) != 4 || binary.LittleEndian.Uint32(out) != 1 {
			t.Fatalf("poll_oneoff clock must report 1 event, got %x", out)
		}
	}
	// proc_exit(0) aborts the call as a trap.
	{
		body := append([]byte{}, iconst(0)...)
		body = append(body, callIdx(0)...)
		body = append(body, 0x00) // unreachable (unreached on correct trap)
		rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "proc_exit", sigProcExit, body))
		if _, err := rt.TransformRawSlice(ctx, "probe-exit", []byte("x")); err == nil {
			t.Fatal("proc_exit must abort the call with an error")
		}
	}
}

func TestTP0085WasiStderrCapture(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// iovec at [64]: ptr=200 len=3; payload "hi\n" written via i32.store8 x3 at 200.
	var body []byte
	store8 := func(addr, val int64) {
		body = append(body, iconst(addr)...)
		body = append(body, iconst(val)...)
		body = append(body, 0x3a, 0x00, 0x00) // i32.store8 align=0 offset=0
	}
	body = append(body, iconst(64)...)
	body = append(body, iconst(200)...)
	body = append(body, store32()...)
	body = append(body, iconst(68)...)
	body = append(body, iconst(3)...)
	body = append(body, store32()...)
	store8(200, 'h')
	store8(201, 'i')
	store8(202, '\n')
	body = append(body, iconst(2)...)   // fd=stderr
	body = append(body, iconst(64)...)  // ciovs
	body = append(body, iconst(1)...)   // ciovs_len
	body = append(body, iconst(128)...) // nwritten_ptr
	body = append(body, callIdx(0)...)
	body = append(body, store32()...) // errno at [2] would corrupt; use packed instead below
	// NOTE: errno on stack after call; store32 consumed addr pushed before call args? Rebuild correctly:
	body = nil
	body = append(body, iconst(64)...)
	body = append(body, iconst(200)...)
	body = append(body, store32()...)
	body = append(body, iconst(68)...)
	body = append(body, iconst(3)...)
	body = append(body, store32()...)
	store8(200, 'h')
	store8(201, 'i')
	store8(202, '\n')
	body = append(body, iconst(300)...) // result addr pre-pushed
	body = append(body, iconst(2)...)
	body = append(body, iconst(64)...)
	body = append(body, iconst(1)...)
	body = append(body, iconst(128)...)
	body = append(body, callIdx(0)...)
	body = append(body, store32()...) // errno -> [300]
	body = append(body, packedRet(128, 4)...)

	rt := newSliceProbeRuntime(t, buildCallProbeWASM("wasi_snapshot_preview1", "fd_write", sig4I32, body))
	out, err := rt.TransformRawSlice(ctx, "probe-stderr", []byte("x"))
	if err != nil {
		t.Fatalf("fd_write probe: %v", err)
	}
	if len(out) != 4 || binary.LittleEndian.Uint32(out) != 3 {
		t.Fatalf("fd_write must report nwritten=3 at [128], got %x", out)
	}
	if diag := string(rt.StderrDiagnostics()); !strings.Contains(diag, "hi\n") {
		t.Fatalf("stderr diagnostics must capture guest stderr, got %q", diag)
	}
}

func TestTP0085MediaBridgeWiring(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	extractGuest := func(payload string) []byte {
		return buildMultiMethodCanonicalWASM(map[string][]byte{
			"extract_usage": []byte(payload),
		})
	}
	newCanon := func(t *testing.T, guest []byte, abi string) *wasm.Runtime {
		t.Helper()
		rt, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{WasmBytes: guest, PoolSize: 1, ABIVersion: abi})
		if err != nil {
			t.Fatalf("NewRuntime(abi=%s): %v", abi, err)
		}
		t.Cleanup(func() { _ = rt.Close(ctx) })
		return rt
	}
	in := port.ExtractUsageInput{RequestID: "r1", RawResponseOrTrailerBytes: []byte(`{}`)}

	// ABI v1.1 float must fail closed as ABIViolation at the host boundary.
	{
		rt := newCanon(t, extractGuest(`{"input_tokens":1,"accuracy":"USAGE_ACCURACY_EXACT","media_usage":{"audio_input_seconds":0.5}}`), "1.1")
		_, err := rt.ExtractUsage(ctx, in)
		var fe *wasm.ExecutionFaultError
		if !errors.As(err, &fe) || fe.Kind != wasm.FaultKindABIViolation {
			t.Fatalf("v1.1 float must surface ABIViolation, got %v", err)
		}
		if !errors.Is(err, port.ErrDeprecatedFloatMediaUsage) {
			t.Fatalf("v1.1 float must wrap ErrDeprecatedFloatMediaUsage, got %v", err)
		}
	}
	// Legacy ABI v1.0 converts once and zeroes the float.
	{
		rt := newCanon(t, extractGuest(`{"input_tokens":1,"accuracy":"USAGE_ACCURACY_EXACT","media_usage":{"audio_input_seconds":1.2355}}`), "1.0")
		usage, err := rt.ExtractUsage(ctx, in)
		if err != nil {
			t.Fatalf("legacy bridge must succeed: %v", err)
		}
		if usage.MediaUsage == nil || usage.MediaUsage.AudioInputMillis != 1236 || usage.MediaUsage.AudioInputSeconds != 0 {
			t.Fatalf("legacy bridge must yield 1236ms and zero float, got %+v", usage.MediaUsage)
		}
	}
	// Unset ABIVersion preserves legacy pass-through behavior.
	{
		rt := newCanon(t, extractGuest(`{"input_tokens":1,"accuracy":"USAGE_ACCURACY_EXACT","media_usage":{"audio_input_seconds":0.5}}`), "")
		usage, err := rt.ExtractUsage(ctx, in)
		if err != nil {
			t.Fatalf("unset ABIVersion must preserve pass-through: %v", err)
		}
		if usage.MediaUsage == nil || usage.MediaUsage.AudioInputSeconds != 0.5 {
			t.Fatalf("unset ABIVersion must not rewrite guest usage, got %+v", usage.MediaUsage)
		}
	}
}

func TestTP0085CategoryBindings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	guest := buildMultiMethodCanonicalWASM(map[string][]byte{
		"discover_models": []byte(`{"discovered_models":[{"vendor_model_id":"m1","entitled_for_connection":true}]}`),
		"evaluate_auth":   []byte(`{"authenticated":true,"external_subject_id":"sub1","mapped_groups":["eng"]}`),
	})
	rt, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{WasmBytes: guest, PoolSize: 1, ABIVersion: "1.1"})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close(ctx) }()

	out, err := rt.DiscoverModels(ctx, port.DiscoverModelsInput{RequestID: "r1", StepIndex: 1})
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(out.DiscoveredModels) != 1 || out.DiscoveredModels[0].VendorModelID != "m1" {
		t.Fatalf("unexpected discovered models: %+v", out)
	}
	auth, err := rt.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r2", AssertionKind: "OIDC_JWT"})
	if err != nil {
		t.Fatalf("EvaluateAuth: %v", err)
	}
	if !auth.Authenticated || auth.ExternalSubjectID != "sub1" {
		t.Fatalf("unexpected auth output: %+v", auth)
	}
	if _, err := rt.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r3", AssertionKind: "BOGUS"}); !errors.Is(err, port.ErrInvalidSpec) {
		t.Fatalf("invalid assertion_kind must fail closed pre-dispatch, got %v", err)
	}
}

// SA M3: category RPCs returning outbound specs must pass the same
// validateOutboundSpec gate as TransformRequest/BuildValidationProbe
// (SM-01 allowed-hosts + TLS + approved secret slots) before the host
// acts on them.
func TestTP0085CategoryOutboundSpecValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	newCanon := func(t *testing.T, resp map[string]string) *wasm.Runtime {
		t.Helper()
		guest := buildMultiMethodCanonicalWASM(map[string][]byte{
			"discover_models": []byte(resp["discover_models"]),
			"evaluate_auth":   []byte(resp["evaluate_auth"]),
		})
		rt, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{
			WasmBytes:    guest,
			PoolSize:     1,
			AllowedHosts: []string{"api.example.com"},
			ABIVersion:   "1.1",
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		t.Cleanup(func() { _ = rt.Close(ctx) })
		return rt
	}

	// Control: probe to an allowed host passes validation.
	{
		rt := newCanon(t, map[string]string{
			"discover_models": `{"has_next_probe":true,"next_probe":{"method":"GET","target_url":"https://api.example.com/probe"}}`,
			"evaluate_auth":   `{"authenticated":true,"external_subject_id":"s"}`,
		})
		out, err := rt.DiscoverModels(ctx, port.DiscoverModelsInput{RequestID: "r-ok", StepIndex: 0})
		if err != nil {
			t.Fatalf("allowed-host probe must pass: %v", err)
		}
		if !out.HasNextProbe || out.NextProbe == nil {
			t.Fatalf("expected next probe, got %+v", out)
		}
	}
	// SSRF-shaped probe to a disallowed host must fail closed.
	{
		rt := newCanon(t, map[string]string{
			"discover_models": `{"has_next_probe":true,"next_probe":{"method":"GET","target_url":"https://169.254.169.254/latest-meta-data"}}`,
			"evaluate_auth":   `{"authenticated":true,"external_subject_id":"s"}`,
		})
		if _, err := rt.DiscoverModels(ctx, port.DiscoverModelsInput{RequestID: "r-evil", StepIndex: 0}); !errors.Is(err, port.ErrInvalidSpec) {
			t.Fatalf("disallowed-host probe must fail closed with ErrInvalidSpec, got %v", err)
		}
	}
	// Auth token-exchange probe to a disallowed host must fail closed.
	{
		rt := newCanon(t, map[string]string{
			"discover_models": `{"discovered_models":[]}`,
			"evaluate_auth":   `{"authenticated":false,"token_exchange_probe":{"method":"POST","target_url":"https://169.254.169.254/token"}}`,
		})
		if _, err := rt.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r-evil2", AssertionKind: "OUTBOUND_GRANT_RESOLVE"}); !errors.Is(err, port.ErrInvalidSpec) {
			t.Fatalf("disallowed exchange probe must fail closed with ErrInvalidSpec, got %v", err)
		}
	}
	// Unapproved secret slot in an auth injection must fail closed.
	{
		rt := newCanon(t, map[string]string{
			"discover_models": `{"discovered_models":[]}`,
			"evaluate_auth":   `{"authenticated":true,"external_subject_id":"s","outbound_credential_injections":[{"secret_slot_name":"slot_ref_unapproved","field_name":"Authorization","target_location":"CREDENTIAL_TARGET_LOCATION_HEADER"}]}`,
		})
		if _, err := rt.EvaluateAuth(ctx, port.EvaluateAuthInput{RequestID: "r-evil3", AssertionKind: "OIDC_JWT"}); !errors.Is(err, port.ErrInvalidSpec) {
			t.Fatalf("unapproved secret slot must fail closed with ErrInvalidSpec, got %v", err)
		}
	}
}
