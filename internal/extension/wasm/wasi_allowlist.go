// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	"io"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// TP-IMP-0085 / ADR-CAND-11 §4.2 + DOC-11 §3: the exact 13-symbol
// AllowedWASISymbolsV1_1 zero-ambient-authority stub plus the extended
// tanpopo_host_v1 capability surface (blind_http_egress, blob_read_range,
// emit_diagnostic_metric). Modules declaring abi_version "1.1" may import
// only these symbols with these exact signatures; every other import
// (path_open, fd_prestat_*, sock_*, ...) fails closed with
// ErrUnapprovedWASIImport. ABI "1.0" and unset-ABI modules keep the frozen
// RC9 posture: no WASI imports at all.

// WASIModuleName is the WASI preview1 import namespace.
const WASIModuleName = "wasi_snapshot_preview1"

// Additional tanpopo_host_v1 capability symbols (ABI v1.1).
const (
	// HostFuncBlobReadRange streams bounded <= 64 KiB windows of staged
	// BlobRef payloads without copying them into guest linear memory.
	HostFuncBlobReadRange = "blob_read_range"
	// HostFuncEmitDiagnosticMetric emits sanitized numeric health counters.
	HostFuncEmitDiagnosticMetric = "emit_diagnostic_metric"
)

// WASI errno values used by the zero-authority stubs.
const (
	wasiErrnoSuccess = 0
	wasiErrnoBadf    = 8
	wasiErrnoFault   = 21
	wasiErrnoInval   = 28
)

const (
	// wasiMaxRandomBytesPerCall caps random_get fills (ADR-CAND-11 §4.2).
	wasiMaxRandomBytesPerCall = 4096
	// wasiMaxStderrCapturePerCall caps fd_write stderr capture per call.
	wasiMaxStderrCapturePerCall = 4096
	// wasiStderrRingBytes caps the retained stderr diagnostic ring.
	wasiStderrRingBytes = 64 * 1024
	// wasiMaxIovs caps fd_write iovec counts per call.
	wasiMaxIovs = 1024
	// wasiSubscriptionBytes is sizeof(__wasi_subscription_t).
	wasiSubscriptionBytes = 48
	// wasiEventBytes is sizeof(__wasi_event_t).
	wasiEventBytes = 32
	// wasiMaxBlobHandleBytes caps blob_read_range handle strings.
	wasiMaxBlobHandleBytes = 1024
	// wasiMaxPollWait caps a single poll_oneoff clock sleep.
	wasiMaxPollWait = 5 * time.Second
)

// AllowedWASISymbolsV1_1 is the canonical 13-symbol allowlist in
// ADR-CAND-11 §4.2 order. Zero filesystem, zero sockets, zero host env.
var AllowedWASISymbolsV1_1 = []string{
	"args_get", "args_sizes_get", "clock_time_get", "environ_get",
	"environ_sizes_get", "fd_close", "fd_fdstat_get", "fd_read", "fd_write",
	"poll_oneoff", "proc_exit", "random_get", "sched_yield",
}

type wasiSignature struct {
	params  []api.ValueType
	results []api.ValueType
}

var wasiSignatures = map[string]wasiSignature{
	"args_get":          {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"args_sizes_get":    {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"clock_time_get":    {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI64, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"environ_get":       {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"environ_sizes_get": {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"fd_close":          {params: []api.ValueType{api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"fd_fdstat_get":     {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"fd_read":           {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"fd_write":          {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"poll_oneoff":       {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"proc_exit":         {params: []api.ValueType{api.ValueTypeI32}, results: []api.ValueType{}},
	"random_get":        {params: []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, results: []api.ValueType{api.ValueTypeI32}},
	"sched_yield":       {params: []api.ValueType{}, results: []api.ValueType{api.ValueTypeI32}},
}

// IsAllowedWASISymbol reports whether name is in AllowedWASISymbolsV1_1.
func IsAllowedWASISymbol(name string) bool {
	_, ok := wasiSignatures[name]
	return ok
}

// IsAllowedImport reports whether (module, name) may be imported under
// abiVersion. Blind egress additionally requires allowBlind (broker
// wiring). Used by the binary inspector before compilation; compiled
// module validation re-checks names and exact signatures.
func IsAllowedImport(module, name, abiVersion string, allowBlind bool) bool {
	switch module {
	case HostModuleName:
		switch name {
		case HostFuncBlindHTTPEgress:
			return allowBlind
		case HostFuncBlobReadRange, HostFuncEmitDiagnosticMetric:
			return abiVersion == "1.1"
		default:
			return false
		}
	case WASIModuleName:
		return abiVersion == "1.1" && IsAllowedWASISymbol(name)
	default:
		return false
	}
}

func signatureMatches(params, results []api.ValueType, want wasiSignature) bool {
	if len(params) != len(want.params) || len(results) != len(want.results) {
		return false
	}
	for i := range params {
		if params[i] != want.params[i] {
			return false
		}
	}
	for i := range results {
		if results[i] != want.results[i] {
			return false
		}
	}
	return true
}

// wasiStubState holds per-Runtime deterministic stub state: a monotonic
// anchor with millisecond steps (no sub-microsecond timing oracle), a
// ChaCha8 stream seeded once at construction, and the stderr capture ring.
type wasiStubState struct {
	mu       sync.Mutex
	anchorNs int64
	step     uint64
	rng      *rand.ChaCha8
	stderr   []byte
}

func newWasiStubState() *wasiStubState {
	rng, _ := seedChaCha8From(crand.Reader)
	return &wasiStubState{
		anchorNs: time.Now().UnixNano(),
		rng:      rng,
	}
}

// seedChaCha8From seeds ChaCha8 exclusively from CSPRNG bytes. On any
// read failure it returns ok=false with NO substitute seed: callers
// fail closed (random_get FAULT) until entropy is available (SA M2).
func seedChaCha8From(r io.Reader) (*rand.ChaCha8, bool) {
	var seed [32]byte
	if _, err := io.ReadFull(r, seed[:]); err != nil {
		return nil, false
	}
	return rand.NewChaCha8(seed), true
}

// ensureSeeded lazily (re)seeds from r when unseeded. Caller must NOT
// hold s.mu; ensureSeeded acquires it. Returns true when seeded.
func (s *wasiStubState) ensureSeeded(r io.Reader) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rng != nil {
		return true
	}
	rng, ok := seedChaCha8From(r)
	if !ok {
		return false
	}
	s.rng = rng
	return true
}

func (s *wasiStubState) nowMonotonicNs() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.step++
	return uint64(s.anchorNs + int64(s.step)*1_000_000)
}

// anchoredNowNs returns the current anchored timeline value WITHOUT
// consuming a step and without reading the wall clock, so poll_oneoff
// abstime deadlines compare against exactly the timeline guests
// observe via clock_time_get (CR R3).
func (s *wasiStubState) anchoredNowNs() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return uint64(s.anchorNs + int64(s.step)*1_000_000)
}

func (s *wasiStubState) stderrSnapshot() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.stderr...)
}

func (s *wasiStubState) captureStderr(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stderr = append(s.stderr, b...)
	if len(s.stderr) > wasiStderrRingBytes {
		s.stderr = append([]byte(nil), s.stderr[len(s.stderr)-wasiStderrRingBytes:]...)
	}
}

// register installs the wasi_snapshot_preview1 stub module on wrt.
func (s *wasiStubState) register(ctx context.Context, wrt wazero.Runtime) error {
	b := wrt.NewHostModuleBuilder(WASIModuleName)
	export := func(name string, fn api.GoModuleFunc) {
		sig := wasiSignatures[name]
		b.NewFunctionBuilder().
			WithGoModuleFunction(fn, sig.params, sig.results).
			Export(name)
	}
	export("args_get", s.argsGet)
	export("args_sizes_get", s.argsSizesGet)
	export("clock_time_get", s.clockTimeGet)
	export("environ_get", s.environGet)
	export("environ_sizes_get", s.environSizesGet)
	export("fd_close", s.fdClose)
	export("fd_fdstat_get", s.fdFdstatGet)
	export("fd_read", s.fdRead)
	export("fd_write", s.fdWrite)
	export("poll_oneoff", s.pollOneoff)
	export("random_get", s.randomGet)
	export("sched_yield", s.schedYield)
	b.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(ctx context.Context, mod api.Module, stack []uint64) {
			_ = mod.CloseWithExitCode(ctx, uint32(stack[0]))
		}), wasiSignatures["proc_exit"].params, wasiSignatures["proc_exit"].results).
		Export("proc_exit")
	_, err := b.Instantiate(ctx)
	return err
}

func writeU32LE(mod api.Module, ptr uint32, v uint32) bool {
	mem := mod.Memory()
	if mem == nil {
		return false
	}
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], v)
	return mem.Write(ptr, buf[:])
}

func writeU64LE(mod api.Module, ptr uint32, v uint64) bool {
	mem := mod.Memory()
	if mem == nil {
		return false
	}
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], v)
	return mem.Write(ptr, buf[:])
}

func readU32LE(mod api.Module, ptr uint32) (uint32, bool) {
	mem := mod.Memory()
	if mem == nil {
		return 0, false
	}
	b, ok := mem.Read(ptr, 4)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b), true
}

func readU64LE(mod api.Module, ptr uint32) (uint64, bool) {
	mem := mod.Memory()
	if mem == nil {
		return 0, false
	}
	b, ok := mem.Read(ptr, 8)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint64(b), true
}

func (s *wasiStubState) argsGet(_ context.Context, _ api.Module, stack []uint64) {
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) argsSizesGet(_ context.Context, mod api.Module, stack []uint64) {
	if !writeU32LE(mod, uint32(stack[0]), 0) || !writeU32LE(mod, uint32(stack[1]), 0) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) environGet(_ context.Context, _ api.Module, stack []uint64) {
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) environSizesGet(_ context.Context, mod api.Module, stack []uint64) {
	if !writeU32LE(mod, uint32(stack[0]), 0) || !writeU32LE(mod, uint32(stack[1]), 0) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) clockTimeGet(_ context.Context, mod api.Module, stack []uint64) {
	// stack[0]=clock id, stack[1]=precision (ignored: 1ms quantization),
	// stack[2]=result ptr. All clock ids report the same anchored
	// monotonic timeline; no wall-clock or sub-microsecond oracle exists.
	if !writeU64LE(mod, uint32(stack[2]), s.nowMonotonicNs()) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) fdClose(_ context.Context, _ api.Module, stack []uint64) {
	stack[0] = wasiErrnoBadf
}

func (s *wasiStubState) fdFdstatGet(_ context.Context, mod api.Module, stack []uint64) {
	fd, ptr := uint32(stack[0]), uint32(stack[1])
	if fd != 1 && fd != 2 {
		stack[0] = wasiErrnoBadf
		return
	}
	mem := mod.Memory()
	if mem == nil {
		stack[0] = wasiErrnoFault
		return
	}
	// __wasi_fdstat_t is 24 bytes; expose a character device with no rights.
	buf := make([]byte, 24)
	buf[0] = 2 // __WASI_FILETYPE_CHARACTER_DEVICE
	if !mem.Write(ptr, buf) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) fdRead(_ context.Context, mod api.Module, stack []uint64) {
	fd := uint32(stack[0])
	if fd != 0 {
		stack[0] = wasiErrnoBadf
		return
	}
	// stdin is always EOF for guests.
	if !writeU32LE(mod, uint32(stack[3]), 0) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) fdWrite(_ context.Context, mod api.Module, stack []uint64) {
	fd := uint32(stack[0])
	iovsPtr, iovsLen, nwrittenPtr := uint32(stack[1]), uint32(stack[2]), uint32(stack[3])
	if fd != 1 && fd != 2 {
		stack[0] = wasiErrnoBadf
		return
	}
	if iovsLen > wasiMaxIovs {
		stack[0] = wasiErrnoInval
		return
	}
	mem := mod.Memory()
	if mem == nil {
		stack[0] = wasiErrnoFault
		return
	}
	var total uint64
	captured := 0
	for i := uint32(0); i < iovsLen; i++ {
		base := iovsPtr + i*8
		bufPtr, ok1 := readU32LE(mod, base)
		bufLen, ok2 := readU32LE(mod, base+4)
		if !ok1 || !ok2 {
			stack[0] = wasiErrnoFault
			return
		}
		total += uint64(bufLen)
		if fd == 2 && captured < wasiMaxStderrCapturePerCall {
			want := int(bufLen)
			if rem := wasiMaxStderrCapturePerCall - captured; want > rem {
				want = rem
			}
			if want > 0 {
				chunk, ok := mem.Read(bufPtr, uint32(want))
				if !ok {
					stack[0] = wasiErrnoFault
					return
				}
				s.captureStderr(append([]byte(nil), chunk...))
				captured += want
			}
		}
	}
	if total > 0xffffffff {
		stack[0] = wasiErrnoInval
		return
	}
	if !writeU32LE(mod, nwrittenPtr, uint32(total)) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) pollOneoff(ctx context.Context, mod api.Module, stack []uint64) {
	inPtr, outPtr, nsubs, neventsPtr := uint32(stack[0]), uint32(stack[1]), uint32(stack[2]), uint32(stack[3])
	if nsubs == 0 {
		if !writeU32LE(mod, neventsPtr, 0) {
			stack[0] = wasiErrnoFault
			return
		}
		stack[0] = wasiErrnoSuccess
		return
	}
	mem := mod.Memory()
	if mem == nil {
		stack[0] = wasiErrnoFault
		return
	}
	var waitNs uint64
	var userdata uint64
	for i := uint32(0); i < nsubs; i++ {
		base := inPtr + i*wasiSubscriptionBytes
		sub, ok := mem.Read(base, wasiSubscriptionBytes)
		if !ok {
			stack[0] = wasiErrnoFault
			return
		}
		if sub[8] != 0 { // only clock subscriptions (type 0) are permitted
			stack[0] = wasiErrnoBadf
			return
		}
		if i == 0 {
			userdata = binary.LittleEndian.Uint64(sub[0:8])
			timeout := binary.LittleEndian.Uint64(sub[24:32])
			flags := binary.LittleEndian.Uint16(sub[40:42])
			if flags&0x01 != 0 { // abstime
				now := s.anchoredNowNs()
				if timeout > now {
					waitNs = timeout - now
				}
			} else {
				waitNs = timeout
			}
		}
	}
	wait := time.Duration(waitNs)
	if wait > wasiMaxPollWait {
		wait = wasiMaxPollWait
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			// Cancellation is a fault, never a silent zero-event success.
			stack[0] = wasiErrnoFault
			return
		}
	}
	// Write one clock event (32 bytes): userdata, error=0, type=0.
	ev := make([]byte, wasiEventBytes)
	binary.LittleEndian.PutUint64(ev[0:8], userdata)
	if !mem.Write(outPtr, ev) {
		stack[0] = wasiErrnoFault
		return
	}
	if !writeU32LE(mod, neventsPtr, 1) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) randomGet(_ context.Context, mod api.Module, stack []uint64) {
	bufPtr, bufLen := uint32(stack[0]), uint32(stack[1])
	if bufLen > wasiMaxRandomBytesPerCall {
		stack[0] = wasiErrnoInval
		return
	}
	if bufLen == 0 {
		stack[0] = wasiErrnoSuccess
		return
	}
	mem := mod.Memory()
	if mem == nil {
		stack[0] = wasiErrnoFault
		return
	}
	if !s.ensureSeeded(crand.Reader) {
		stack[0] = wasiErrnoFault
		return
	}
	buf := make([]byte, bufLen)
	s.mu.Lock()
	_, _ = s.rng.Read(buf)
	s.mu.Unlock()
	if !mem.Write(bufPtr, buf) {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

func (s *wasiStubState) schedYield(ctx context.Context, _ api.Module, stack []uint64) {
	if ctx.Err() != nil {
		stack[0] = wasiErrnoFault
		return
	}
	stack[0] = wasiErrnoSuccess
}

// BlobReader serves bounded blob_read_range windows for staged BlobRef
// payloads. Implementations must return at most maxBytes bytes.
type BlobReader func(ctx context.Context, handle string, offset uint64, maxBytes uint32) ([]byte, error)

// hostBlobReadRange implements tanpopo_host_v1.blob_read_range:
// (handlePtr, handleLen, offsetU64, maxBytes, dstPtr) -> bytesWritten|
// -1. Without a wired BlobReader every call fails closed with -1.
func (r *Runtime) hostBlobReadRange(ctx context.Context, mod api.Module, stack []uint64) {
	const fail = uint64(0xFFFFFFFF) // -1 as i32
	if r.blobReader == nil {
		stack[0] = fail
		return
	}
	handleLen := uint32(stack[1])
	if handleLen == 0 || handleLen > wasiMaxBlobHandleBytes {
		stack[0] = fail
		return
	}
	mem := mod.Memory()
	if mem == nil {
		stack[0] = fail
		return
	}
	handleBytes, ok := mem.Read(uint32(stack[0]), handleLen)
	if !ok {
		stack[0] = fail
		return
	}
	maxBytes := uint32(stack[3])
	if maxBytes > 64*1024 {
		maxBytes = 64 * 1024
	}
	data, err := r.blobReader(ctx, string(handleBytes), stack[2], maxBytes)
	if err != nil || uint32(len(data)) > maxBytes {
		stack[0] = fail
		return
	}
	if len(data) == 0 {
		stack[0] = 0
		return
	}
	if !mem.Write(uint32(stack[4]), data) {
		stack[0] = fail
		return
	}
	stack[0] = uint64(uint32(len(data)))
}

// hostEmitDiagnosticMetric implements tanpopo_host_v1.emit_diagnostic_metric:
// (codeU32, valueI64) -> (). Counters only; no string/PII channel exists.
func (r *Runtime) hostEmitDiagnosticMetric(_ context.Context, _ api.Module, stack []uint64) {
	r.metricCount.Add(1)
	r.metricLastCode.Store(uint64(uint32(stack[0])))
	r.metricLastVal.Store(int64(stack[1]))
}

// MetricCount returns the number of emit_diagnostic_metric calls.
func (r *Runtime) MetricCount() uint64 {
	if r == nil {
		return 0
	}
	return r.metricCount.Load()
}

// LastDiagnosticMetric returns the most recent (code, value) metric.
func (r *Runtime) LastDiagnosticMetric() (uint32, int64, bool) {
	if r == nil || r.metricCount.Load() == 0 {
		return 0, 0, false
	}
	return uint32(r.metricLastCode.Load()), r.metricLastVal.Load(), true
}

// StderrDiagnostics returns a copy of guest stderr captured by the
// fd_write stub (secret-scrubbing remains the caller's duty; the ring
// holds only bytes the guest itself wrote to fd 2).
func (r *Runtime) StderrDiagnostics() []byte {
	if r == nil || r.wasi == nil {
		return nil
	}
	return r.wasi.stderrSnapshot()
}
