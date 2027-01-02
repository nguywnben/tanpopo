// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
)

// dev0085dPollGuestWASM is a minimal canonical-envelope guest that imports
// wasi_snapshot_preview1.poll_oneoff (an ABI v1.1-only symbol). It only
// constructs under a runtime configured with ABIVersion "1.1"; the legacy
// "" posture rejects the import wholesale.
func dev0085dPollGuestWASM() []byte {
	uleb := func(v uint64) []byte { return binary.AppendUvarint(nil, v) }
	str := func(s string) []byte { return append(uleb(uint64(len(s))), s...) }
	section := func(id byte, payload []byte) []byte {
		return append(append([]byte{id}, uleb(uint64(len(payload)))...), payload...)
	}
	typeSec := []byte{0x02}
	typeSec = append(typeSec, 0x60, 0x04, 0x7f, 0x7f, 0x7f, 0x7f, 0x01, 0x7f)
	typeSec = append(typeSec, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e)
	imp := []byte{0x01}
	imp = append(imp, str("wasi_snapshot_preview1")...)
	imp = append(imp, str("poll_oneoff")...)
	imp = append(imp, 0x00, 0x00)
	exp := []byte{0x02}
	exp = append(exp, str("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, str("transform")...)
	exp = append(exp, 0x00, 0x01)
	body := []byte{0x00, 0x42, 0x00, 0x0b}
	code := []byte{0x01}
	code = append(code, uleb(uint64(len(body)))...)
	code = append(code, body...)

	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	out = append(out, section(1, typeSec)...)
	out = append(out, section(2, imp)...)
	out = append(out, section(3, []byte{0x01, 0x01})...)
	out = append(out, section(5, []byte{0x01, 0x01, 0x01, 0x80, 0x02})...)
	out = append(out, section(7, exp)...)
	out = append(out, section(10, code)...)
	return out
}

func dev0085dPermsJSON(t *testing.T, tier string) string {
	t.Helper()
	raw, err := json.Marshal(installer.PermissionSet{
		ExecutionTier: tier,
		Hooks:         []string{"provider:transform_request"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func dev0085dWriteVersionDir(t *testing.T, pluginsDir, verID, manifestYAML string, files map[string][]byte) {
	t.Helper()
	dir := filepath.Join(pluginsDir, verID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func dev0085dTier2ManifestYAML(t *testing.T, abiVersion string, wasmBytes []byte) string {
	t.Helper()
	sum := sha256.Sum256(wasmBytes)
	return `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/dev0085d"
  name: "DEV-0085-D Probe"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
  abiVersion: "` + abiVersion + `"
runtime:
  tier: "sandboxed_wasm"
  entrypoint: "adapter.wasm"
  sha256: "` + hex.EncodeToString(sum[:]) + `"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "acme-dev0085d"
    supportedDialects: ["openai_compatible"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:transform_request"
`
}

// dev0085dPluginsDir returns the symlink-resolved temp dir, mirroring
// NewServer's pluginsDir canonicalization (server.go EvalSymlinks).
// readAdapterManifestBytes EvalSymlinks the version dir and Rel()s it
// against s.pluginsDir; on systems where the temp root traverses a
// symlink (macOS /var -> /private/var, Windows temp variants) an
// unresolved pluginsDir makes that Rel report an escape.
func dev0085dPluginsDir(t *testing.T) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp plugins dir: %v", err)
	}
	return resolved
}

func dev0085dTier2Server(t *testing.T, abiVersion string) (*Server, *snapshot.ProviderAdapterView) {
	t.Helper()
	pluginsDir := dev0085dPluginsDir(t)
	wasmBytes := dev0085dPollGuestWASM()
	manifestYAML := dev0085dTier2ManifestYAML(t, abiVersion, wasmBytes)
	dev0085dWriteVersionDir(t, pluginsDir, "ver-dev0085d", manifestYAML, map[string][]byte{"adapter.wasm": wasmBytes})
	s := &Server{
		pluginsDir:   pluginsDir,
		wasmPoolSize: 2,
		nowMs:        func() int64 { return 1000 },
	}
	adp := &snapshot.ProviderAdapterView{
		InstallationID:          "inst-dev0085d",
		AdapterSlug:             "acme-dev0085d",
		ExecutionTier:           installer.ExecutionTierWasmSandboxT2,
		ActiveVersionID:         "ver-dev0085d",
		ApprovedPermissionsJSON: dev0085dPermsJSON(t, installer.ExecutionTierWasmSandboxT2),
	}
	return s, adp
}

// DEV-0085-D item 1 (Tier-2): manifest abiVersion 1.1 must reach the wasm
// runtime builder, so a guest importing the 1.1-only poll_oneoff symbol
// loads in production wiring instead of being rejected wholesale.
func TestDEV0085DTier2BuilderPropagatesABIVersion11(t *testing.T) {
	s, adp := dev0085dTier2Server(t, "1.1")
	entry, err := s.loadAdapterRuntimeUncached(context.Background(), adp, nil)
	if err != nil {
		t.Fatalf("Tier-2 builder must load ABI 1.1 guest with manifest abiVersion 1.1, got %v", err)
	}
	defer func() { _ = entry.wasmRT.Close(context.Background()) }()
	if entry.wasmRT == nil {
		t.Fatal("Tier-2 entry must carry a wasm runtime")
	}
}

// DEV-0085-D item 1 (Tier-2 fail-closed): an unsupported declared
// abiVersion must surface as an abi_version rejection from the builder,
// never silently degrade to legacy pass-through.
func TestDEV0085DTier2BuilderUnsupportedABIFailsClosed(t *testing.T) {
	s, adp := dev0085dTier2Server(t, "9.9")
	_, err := s.loadAdapterRuntimeUncached(context.Background(), adp, nil)
	if err == nil {
		t.Fatal("Tier-2 builder must reject unsupported manifest abiVersion 9.9")
	}
	if !strings.Contains(err.Error(), "unsupported abi_version") {
		t.Fatalf("expected unsupported abi_version rejection, got %v", err)
	}
}

// DEV-0085-D parity: disk manifest abiVersion vs stored DB manifest
// abiVersion disagreement is a tamper signal and must fail closed.
func TestDEV0085DManifestParityABIVersion(t *testing.T) {
	diskYAML := dev0085dTier2ManifestYAML(t, "1.1", dev0085dPollGuestWASM())
	disk, err := decodeBoundedManifestYAML([]byte(diskYAML))
	if err != nil {
		t.Fatal(err)
	}
	match := disk
	if err := verifyManifestParity(disk, match); err != nil {
		t.Fatalf("matching abiVersion must pass parity, got %v", err)
	}
	mismatch := disk
	mismatch.Compatibility.ABIVersion = "1.0"
	err = verifyManifestParity(disk, mismatch)
	if err == nil {
		t.Fatal("abiVersion disk/DB mismatch must fail parity")
	}
	if !strings.Contains(err.Error(), "abiVersion") {
		t.Fatalf("expected abiVersion parity error, got %v", err)
	}
}

func dev0085dTier3ManifestYAML(abiVersion string) string {
	return `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/dev0085d"
  name: "DEV-0085-D Probe"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
  abiVersion: "` + abiVersion + `"
runtime:
  tier: "isolated_sidecar"
  entrypoint: "dev0085d-sidecar"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "acme-dev0085d"
    supportedDialects: ["openai_compatible"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:transform_request"
`
}

func dev0085dTier3Server(t *testing.T, abiVersion string) (*Server, *snapshot.ProviderAdapterView) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return nil, nil
	}
	pluginsDir := dev0085dPluginsDir(t)
	dev0085dWriteVersionDir(t, pluginsDir, "ver-dev0085d", dev0085dTier3ManifestYAML(abiVersion), nil)
	sockDir, err := os.MkdirTemp("/tmp", "d85d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "dev0085d-sidecar.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if err := os.Chmod(sockPath, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		pluginsDir:       pluginsDir,
		nowMs:            func() int64 { return 1000 },
		sidecarEnabled:   true,
		sidecarSocketDir: sockDir,
	}
	adp := &snapshot.ProviderAdapterView{
		InstallationID:          "inst-dev0085d",
		AdapterSlug:             "acme-dev0085d",
		ExecutionTier:           installer.ExecutionTierIsolatedSidecarT3,
		ActiveVersionID:         "ver-dev0085d",
		ApprovedPermissionsJSON: dev0085dPermsJSON(t, installer.ExecutionTierIsolatedSidecarT3),
	}
	return s, adp
}

// DEV-0085-D item 1 (Tier-3): manifest abiVersion must reach the sidecar
// client builder. An unsupported value fails closed with an abi_version
// rejection instead of silently loading with legacy pass-through.
func TestDEV0085DTier3BuilderPropagatesABIVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	s, adp := dev0085dTier3Server(t, "1.1")
	if s == nil {
		return
	}
	entry, err := s.loadAdapterRuntimeUncached(context.Background(), adp, nil)
	if err != nil {
		t.Fatalf("Tier-3 builder must load sidecar with manifest abiVersion 1.1, got %v", err)
	}
	if entry.sidecarCloser != nil {
		defer func() { _ = entry.sidecarCloser.Close() }()
	}

	s2, adp2 := dev0085dTier3Server(t, "9.9")
	if s2 == nil {
		return
	}
	_, err = s2.loadAdapterRuntimeUncached(context.Background(), adp2, nil)
	if err == nil {
		t.Fatal("Tier-3 builder must reject unsupported manifest abiVersion 9.9")
	}
	if !strings.Contains(err.Error(), "abi_version") {
		t.Fatalf("expected abi_version rejection, got %v", err)
	}
}

// DEV-0085-D item 3: the ingress budget reader consumes the integer-millis
// channel. Guest float seconds are deprecated wire fields that the host
// boundary bridge already converted (ABI 1.0) or rejected (ABI 1.1); the
// reader must not re-derive millis from floats.
func TestDEV0085DConvertPortUsageToPricingUsesIntegerMillis(t *testing.T) {
	u := &port.NormalizedUsage{
		MediaUsage: &port.MediaUsage{
			AudioInputMillis:   1500,
			AudioOutputMillis:  2500,
			AudioInputSeconds:  99.0,
			AudioOutputSeconds: 88.0,
		},
	}
	in := convertPortUsageToPricing(u, pricing.MediaUsage{}, 0, 0, false)
	if in.Media.AudioInputMillis != 1500 {
		t.Fatalf("integer AudioInputMillis must win over float seconds, got %d", in.Media.AudioInputMillis)
	}
	if in.Media.AudioOutputMillis != 2500 {
		t.Fatalf("integer AudioOutputMillis must win over float seconds, got %d", in.Media.AudioOutputMillis)
	}
}

func TestDEV0085DConvertPortUsageToPricingFloatOnlyIgnored(t *testing.T) {
	u := &port.NormalizedUsage{
		MediaUsage: &port.MediaUsage{
			AudioInputSeconds:  1.5,
			AudioOutputSeconds: 2.5,
		},
	}
	reqMedia := pricing.MediaUsage{AudioInputMillis: 777, AudioOutputMillis: 444}
	in := convertPortUsageToPricing(u, reqMedia, 0, 0, false)
	if in.Media.AudioInputMillis != 777 {
		t.Fatalf("float-only input millis must fall back to request-declared media, got %d", in.Media.AudioInputMillis)
	}
	if in.Media.AudioOutputMillis != 444 {
		t.Fatalf("float-only output millis must fall back to request-declared media (symmetric fallback), got %d", in.Media.AudioOutputMillis)
	}
}

func TestDEV0085DConvertPortUsageToPricingSaturatesMillis(t *testing.T) {
	u := &port.NormalizedUsage{
		MediaUsage: &port.MediaUsage{AudioInputMillis: math.MaxUint64},
	}
	in := convertPortUsageToPricing(u, pricing.MediaUsage{}, 0, 0, false)
	if in.Media.AudioInputMillis != math.MaxInt64 {
		t.Fatalf("uint64 millis must saturate to MaxInt64, got %d", in.Media.AudioInputMillis)
	}
}

// dev0085dBlockingPollGuestWASM: envelope guest whose transform stores a
// 20s clock timeout into subscription[0] and waits in poll_oneoff,
// holding its pool slot until the caller context cancels.
func dev0085dBlockingPollGuestWASM() []byte {
	uleb := func(v uint64) []byte { return binary.AppendUvarint(nil, v) }
	sleb := func(v int64) []byte {
		var out []byte
		for {
			b := byte(v & 0x7f)
			v >>= 7
			if (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0) {
				return append(out, b)
			}
			out = append(out, b|0x80)
		}
	}
	str := func(s string) []byte { return append(uleb(uint64(len(s))), s...) }
	section := func(id byte, payload []byte) []byte {
		return append(append([]byte{id}, uleb(uint64(len(payload)))...), payload...)
	}
	iconst := func(v int64) []byte { return append([]byte{0x41}, sleb(v)...) }
	lconst := func(v int64) []byte { return append([]byte{0x42}, sleb(v)...) }

	typeSec := []byte{0x02}
	typeSec = append(typeSec, 0x60, 0x04, 0x7f, 0x7f, 0x7f, 0x7f, 0x01, 0x7f)
	typeSec = append(typeSec, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e)
	imp := []byte{0x01}
	imp = append(imp, str("wasi_snapshot_preview1")...)
	imp = append(imp, str("poll_oneoff")...)
	imp = append(imp, 0x00, 0x00)
	exp := []byte{0x02}
	exp = append(exp, str("memory")...)
	exp = append(exp, 0x02, 0x00)
	exp = append(exp, str("transform")...)
	exp = append(exp, 0x00, 0x01)

	var body []byte
	// The envelope payload is written at memory offset 0 before the call,
	// so the guest must initialize every subscription field it relies on:
	// userdata+type (bytes 0..8; type byte 8 must be 0), timeout @24,
	// flags @40 (relative). The stub caps one poll sleep at 5s.
	body = append(body, iconst(0)...)
	body = append(body, lconst(0)...)
	body = append(body, 0x37, 0x03, 0x00) // i64.store userdata = 0
	body = append(body, iconst(8)...)
	body = append(body, lconst(0)...)
	body = append(body, 0x37, 0x03, 0x00)         // i64.store type byte (offset 8) = 0 (clock)
	body = append(body, iconst(24)...)            // addr = subscription clock.timeout field
	body = append(body, lconst(3_000_000_000)...) // 3s timeout ns (stub caps at 5s)
	body = append(body, 0x37, 0x03, 0x00)         // i64.store align=8 offset=0
	body = append(body, iconst(40)...)
	body = append(body, iconst(0)...)
	body = append(body, 0x36, 0x02, 0x00) // i32.store flags = 0 (relative)
	body = append(body, iconst(0)...)
	body = append(body, iconst(64)...)
	body = append(body, iconst(1)...)
	body = append(body, iconst(256)...)
	body = append(body, 0x10, 0x00)             // call poll_oneoff
	body = append(body, 0x1a)                   // drop errno
	body = append(body, lconst((256<<32)|4)...) // packed return (ptr=256,len=4)
	fullBody := append([]byte{0x00}, body...)
	fullBody = append(fullBody, 0x0b)
	code := []byte{0x01}
	code = append(code, uleb(uint64(len(fullBody)))...)
	code = append(code, fullBody...)

	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	out = append(out, section(1, typeSec)...)
	out = append(out, section(2, imp)...)
	out = append(out, section(3, []byte{0x01, 0x01})...)
	out = append(out, section(5, []byte{0x01, 0x01, 0x01, 0x80, 0x02})...)
	out = append(out, section(7, exp)...)
	out = append(out, section(10, code)...)
	return out
}

// TestDEV0085DTier2BuilderDRRSaturation is the builder-level behavioral
// probe: deleting the DRR wiring from the Tier-2 builder must turn this
// test red (the probe call would then block on the slot channel until
// its context deadline instead of shedding fast with
// ErrDRRQueueSaturated).
func TestDEV0085DTier2BuilderDRRSaturation(t *testing.T) {
	pluginsDir := dev0085dPluginsDir(t)
	wasmBytes := dev0085dBlockingPollGuestWASM()
	// Quota lifts the builder call timeout to 5s so the holder's 3s poll
	// blocks instead of dying at the 50ms default watchdog.
	manifestYAML := strings.Replace(dev0085dTier2ManifestYAML(t, "1.1", wasmBytes),
		"entrypoint: \"adapter.wasm\"\n", "entrypoint: \"adapter.wasm\"\n  quotas:\n    maxCpuMsPerCall: 5000\n", 1)
	dev0085dWriteVersionDir(t, pluginsDir, "ver-dev0085d", manifestYAML, map[string][]byte{"adapter.wasm": wasmBytes})
	s := &Server{
		pluginsDir:   pluginsDir,
		wasmPoolSize: 1,
		nowMs:        func() int64 { return 1000 },
	}
	adp := &snapshot.ProviderAdapterView{
		InstallationID:          "inst-dev0085d",
		AdapterSlug:             "acme-dev0085d",
		ExecutionTier:           installer.ExecutionTierWasmSandboxT2,
		ActiveVersionID:         "ver-dev0085d",
		ApprovedPermissionsJSON: dev0085dPermsJSON(t, installer.ExecutionTierWasmSandboxT2),
	}
	entry, err := s.loadAdapterRuntimeUncached(context.Background(), adp, nil)
	if err != nil {
		t.Fatalf("load blocking Tier-2 runtime: %v", err)
	}
	defer func() { _ = entry.wasmRT.Close(context.Background()) }()

	scopeCtx := wasm.WithEgressScope(context.Background(), wasm.EgressScope{OrgID: "org-dev0085d", RequestID: "dev0085d-drr"})
	call := func(ctx context.Context, id string) chan error {
		ch := make(chan error, 1)
		go func() {
			_, err := entry.wasmRT.TransformRequest(ctx, port.TransformRequestInput{RequestID: id, NormalizedRequestJSON: []byte(`{}`)})
			ch <- err
		}()
		return ch
	}

	holderCtx, holderCancel := context.WithCancel(scopeCtx)
	defer holderCancel()
	holder := call(holderCtx, "dev0085d-holder")

	const waiters = 128 // spec-default MaxWaitingPerOrg
	waiterCancels := make([]context.CancelFunc, 0, waiters)
	waiterErrs := make([]chan error, 0, waiters)
	for i := 0; i < waiters; i++ {
		wCtx, cancel := context.WithCancel(scopeCtx)
		waiterCancels = append(waiterCancels, cancel)
		waiterErrs = append(waiterErrs, call(wCtx, "dev0085d-waiter"))
	}
	defer func() {
		for _, cancel := range waiterCancels {
			cancel()
		}
	}()

	// Give every waiter time to enqueue behind the holder inside DRR.
	time.Sleep(2 * time.Second)

	probeCtx, probeCancel := context.WithTimeout(scopeCtx, 10*time.Second)
	defer probeCancel()
	_, err = entry.wasmRT.TransformRequest(probeCtx, port.TransformRequestInput{RequestID: "dev0085d-probe", NormalizedRequestJSON: []byte(`{}`)})
	if !errors.Is(err, wasm.ErrDRRQueueSaturated) {
		t.Fatalf("saturated org probe must shed fast with ErrDRRQueueSaturated, got %v", err)
	}

	holderCancel()
	for _, cancel := range waiterCancels {
		cancel()
	}
	select {
	case <-holder:
	case <-time.After(10 * time.Second):
		t.Fatal("holder call did not drain after cancel")
	}
	for i, ch := range waiterErrs {
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("waiter %d did not drain after cancel", i)
		}
	}
}
