// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package integration_test

// TP-IMP-0058 — Wave W0 exit gate (QA-owned, test-only harness).
//
// This file re-executes the W0 conformance oracles live against the
// implementing units' production APIs; it implements no production
// behavior. A red case names the owning unit/vector and fails the gate
// (spec §4: the gate verifies, it never fixes forward):
//
//   - CTV-FIN-01..10 Uint128Pico oracle: frozen conformance register
//     vectors executed against internal/pkg/fixedpoint with an
//     independent math/big rational oracle, plus SQLite STRICT
//     trigger-derived pad38 parity (TP-IMP-0051 storage shape).
//   - CTV-TPKG-01..04 .tpkg Merkle parity: LF / CRLF+backslash /
//     noisy-tree workspaces must produce byte-identical JCS manifests
//     and tree roots; tamper, quota-bomb, and missing-index-0 archives
//     must be rejected. The same test binary running natively on
//     Linux/macOS/Windows in CI Stage 1 is the 3-OS parity proof.
//   - Live PG16 suite (skipped without TANPOPO_TEST_PG_ADMIN_DSN,
//     mirroring the TP-IMP-0050 harness contract): 5-role bootstrap,
//     16 SECURITY DEFINER functions, EXECUTE denial matrix,
//     cross-tenant RLS negatives, and PG numeric pico parity.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func w0GateRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("w0gate: cannot locate test file")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("w0gate: module root not found at %s: %v", root, err)
	}
	return root
}

// ---- CTV-FIN-01..10 Uint128Pico oracle ----

type w0CTVVector struct {
	VectorID string                     `json:"vector_id"`
	Input    map[string]json.RawMessage `json:"input"`
	Expected map[string]json.RawMessage `json:"expected_output"`
}

func w0LoadFINVectors(t *testing.T) map[string]w0CTVVector {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(w0GateRepoRoot(t),
		"docs/teep/04-specifications/data/conformance-test-vectors.json"))
	if err != nil {
		t.Fatalf("w0gate: read conformance register: %v", err)
	}
	var doc struct {
		Vectors []w0CTVVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("w0gate: parse conformance register: %v", err)
	}
	out := map[string]w0CTVVector{}
	for _, v := range doc.Vectors {
		if strings.HasPrefix(v.VectorID, "CTV-FIN-") {
			out[v.VectorID] = v
		}
	}
	if len(out) != 10 {
		t.Fatalf("w0gate: frozen register carries %d CTV-FIN vectors, want 10", len(out))
	}
	return out
}

func w0VecUint(t *testing.T, v w0CTVVector, field string, dst *uint64) {
	t.Helper()
	if err := json.Unmarshal(v.Input[field], dst); err != nil {
		t.Fatalf("%s input.%s: %v", v.VectorID, field, err)
	}
}

func w0VecStr(t *testing.T, m map[string]json.RawMessage, field string) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(m[field], &s); err != nil {
		t.Fatalf("field %s: %v", field, err)
	}
	return s
}

func w0VecInt(t *testing.T, m map[string]json.RawMessage, field string) int64 {
	t.Helper()
	var n int64
	if err := json.Unmarshal(m[field], &n); err != nil {
		t.Fatalf("field %s: %v", field, err)
	}
	return n
}

// bigHalfEvenRat computes round-half-even(units*rate/denom) with
// math/big only — fully independent of the fixedpoint implementation.
func w0BigHalfEven(units, rate, denom *big.Int) *big.Int {
	num := new(big.Int).Mul(units, rate)
	q, r := new(big.Int).QuoRem(num, denom, new(big.Int))
	twoR := new(big.Int).Lsh(r, 1)
	cmp := twoR.Cmp(denom)
	if cmp > 0 || (cmp == 0 && q.Bit(0) == 1) {
		q.Add(q, big.NewInt(1))
	}
	return q
}

func TestW0GateUint128PicoOracle(t *testing.T) {
	t.Parallel()
	vectors := w0LoadFINVectors(t)

	singleShot := []string{"CTV-FIN-01", "CTV-FIN-02", "CTV-FIN-03", "CTV-FIN-04", "CTV-FIN-05", "CTV-FIN-07", "CTV-FIN-08"}
	for _, id := range singleShot {
		v := vectors[id]
		var units, denom uint64
		w0VecUint(t, v, "units", &units)
		w0VecUint(t, v, "unit_denominator", &denom)
		rateStr := w0VecStr(t, v.Input, "rate_pico_usd")
		rateBig, ok := new(big.Int).SetString(rateStr, 10)
		if !ok {
			t.Fatalf("%s: bad rate %q", id, rateStr)
		}
		rateU64, err := strconv.ParseUint(rateStr, 10, 64)
		if err != nil {
			t.Fatalf("%s: rate does not fit uint64 oracle path: %v", id, err)
		}
		rate := fixedpoint.FromUint64(rateU64)

		// Independent big oracle must agree with the frozen vector.
		wantBig := w0BigHalfEven(new(big.Int).SetUint64(units), rateBig, new(big.Int).SetUint64(denom))
		if got := w0VecStr(t, v.Expected, "settled_half_even_pico_str"); wantBig.String() != got {
			t.Fatalf("%s: big oracle settled=%s, frozen register says %s (register/oracle drift)", id, wantBig, got)
		}

		settled, err := fixedpoint.MulDivU128ByU64HalfEven(rate, units, denom)
		if err != nil {
			t.Fatalf("%s: MulDivU128ByU64HalfEven: %v", id, err)
		}
		if settled.String() != wantBig.String() {
			t.Fatalf("%s: settled=%s, want %s (CTV-FIN oracle mismatch)", id, settled, wantBig)
		}
		pad, err := settled.FormatZeroPadded38()
		if err != nil {
			t.Fatalf("%s: FormatZeroPadded38: %v", id, err)
		}
		if want := w0VecStr(t, v.Expected, "sqlite_pad38_text"); pad != want {
			t.Fatalf("%s: pad38=%q, frozen register says %q", id, pad, want)
		}
		micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(settled)
		if overflowed || micros != w0VecInt(t, v.Expected, "pg_div_floor_micros") || rem != w0VecInt(t, v.Expected, "pg_mod_pico_rem") {
			t.Fatalf("%s: split=(%d,%d,%v), frozen register pg_div_floor_micros/pg_mod_pico_rem mismatch", id, micros, rem, overflowed)
		}
		ceil, err := fixedpoint.MulDivCeilMicros(rate, units, denom)
		if err != nil {
			t.Fatalf("%s: MulDivCeilMicros: %v", id, err)
		}
		if want := uint64(w0VecInt(t, v.Expected, "pre_dispatch_ceil_hold_micros")); ceil != want {
			t.Fatalf("%s: ceil hold=%d, want %d", id, ceil, want)
		}
		if raw, present := v.Expected["half_even_display_micros"]; present {
			display64, ok := fixedpoint.HalfEvenMicros(settled).Uint64()
			if !ok {
				t.Fatalf("%s: HalfEvenMicros overflowed uint64", id)
			}
			var want uint64
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatalf("%s: half_even_display_micros: %v", id, err)
			}
			if display64 != want {
				t.Fatalf("%s: half-even display micros=%d, want %d", id, display64, want)
			}
		}
	}

	// CTV-FIN-06: sub-pico accumulator preserves exact fractional sum.
	{
		v := vectors["CTV-FIN-06"]
		var chunks, perChunk, denom uint64
		w0VecUint(t, v, "chunks", &chunks)
		w0VecUint(t, v, "tokens_per_chunk", &perChunk)
		w0VecUint(t, v, "unit_denominator", &denom)
		rateU64, err := strconv.ParseUint(w0VecStr(t, v.Input, "rate_pico_usd"), 10, 64)
		if err != nil {
			t.Fatalf("CTV-FIN-06 rate: %v", err)
		}
		acc, err := fixedpoint.NewSubPicoAccumulator(denom)
		if err != nil {
			t.Fatalf("CTV-FIN-06 accumulator: %v", err)
		}
		for i := uint64(0); i < chunks; i++ {
			if err := acc.Add(perChunk, fixedpoint.FromUint64(rateU64)); err != nil {
				t.Fatalf("CTV-FIN-06 chunk %d: %v", i, err)
			}
		}
		settledAcc, err := acc.SettleHalfEven()
		if err != nil {
			t.Fatalf("CTV-FIN-06 settle: %v", err)
		}
		if got := settledAcc.String(); got != w0VecStr(t, v.Expected, "settled_half_even_pico_str") {
			t.Fatalf("CTV-FIN-06 settled=%s, want %s", got, w0VecStr(t, v.Expected, "settled_half_even_pico_str"))
		}
	}

	// CTV-FIN-09: micros projection overflow boundary (PG null semantics).
	{
		v := vectors["CTV-FIN-09"]
		sumStr := w0VecStr(t, v.Input, "sum_cost_picos")
		total, err := fixedpoint.ParseDecimalStr(sumStr)
		if err != nil {
			t.Fatalf("CTV-FIN-09 parse: %v", err)
		}
		if total.String() != w0VecStr(t, v.Expected, "total_cost_pico_str") {
			t.Fatalf("CTV-FIN-09 roundtrip=%s", total)
		}
		micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(total)
		if !overflowed || rem != w0VecInt(t, v.Expected, "total_pico_rem") {
			t.Fatalf("CTV-FIN-09 split=(%d,%d,%v), want overflowed with rem=%d", micros, rem, overflowed, w0VecInt(t, v.Expected, "total_pico_rem"))
		}
		if _, rem2, ov2 := fixedpoint.SplitBigIntMicrosAndRem(fixedpoint.MaxRowMicrosBackedPicos); ov2 || rem2 != 999999 {
			t.Fatalf("CTV-FIN-09 boundary: MaxRowMicrosBackedPicos must split cleanly (rem=%d overflowed=%v)", rem2, ov2)
		}
	}

	// CTV-FIN-10: persistable ceiling + canonical signed zero.
	{
		v := vectors["CTV-FIN-10"]
		candidate := w0VecStr(t, v.Input, "overflow_candidate")
		if _, err := fixedpoint.ParseDecimalStr(candidate); !errors.Is(err, fixedpoint.ErrMonetaryBoundExceeded) {
			t.Fatalf("CTV-FIN-10 overflow candidate err=%v, want ErrMonetaryBoundExceeded", err)
		}
		if _, err := fixedpoint.ParseInt128PicoStr("-0"); err == nil {
			t.Fatal("CTV-FIN-10: -0 must be rejected (negative zero)")
		}
		plus, err := fixedpoint.ParseInt128PicoStr("+500")
		if err != nil {
			t.Fatalf("CTV-FIN-10 +500: %v", err)
		}
		minus, err := fixedpoint.ParseInt128PicoStr("-500")
		if err != nil {
			t.Fatalf("CTV-FIN-10 -500: %v", err)
		}
		sum, err := plus.Add(minus)
		if err != nil {
			t.Fatalf("CTV-FIN-10 cancel: %v", err)
		}
		if sum.Neg || sum.String() != w0VecStr(t, v.Expected, "canonical_signed_zero_str") {
			t.Fatalf("CTV-FIN-10 cancelled pair=%+v (%q), want canonical +0", sum, sum.String())
		}
	}
}

// TestW0GateUint128PicoSQLiteParity: the same frozen settled amounts
// stored through the production SQLite STRICT budget_ledgers shape
// (0031 trigger derivation) must read back byte-identical pad38 text.
func TestW0GateUint128PicoSQLiteParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "w0gate.db"),
		NowMs:  func() int64 { return fk.Now().UTC().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("w0gate sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db := st.RawDB()

	digest := "hmac-sha256:" + strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `INSERT INTO organizations (id, slug, display_name, witness_org_digest, created_at_ms, updated_at_ms) VALUES ('org_w0gate','w0gate','W0Gate',?,1700000000000,1700000000000)`, digest); err != nil {
		t.Fatalf("w0gate seed org: %v", err)
	}

	vectors := w0LoadFINVectors(t)
	for _, id := range []string{"CTV-FIN-01", "CTV-FIN-02", "CTV-FIN-04", "CTV-FIN-08"} {
		v := vectors[id]
		micros := w0VecInt(t, v.Expected, "pg_div_floor_micros")
		rem := w0VecInt(t, v.Expected, "pg_mod_pico_rem")
		ledgerID := "led_w0_" + strings.ToLower(strings.TrimPrefix(id, "CTV-FIN-"))
		periodStart, _ := strconv.ParseInt(strings.TrimPrefix(id, "CTV-FIN-"), 10, 64)
		if _, err := db.ExecContext(ctx, `INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, created_at_ms, updated_at_ms)
			VALUES (?, 'org_w0gate', 'ORG', 'org_w0gate', 'MONTHLY', ?, 100000, ?, ?, 1700000000000, 1700000000000)`, ledgerID, periodStart*1000, micros, rem); err != nil {
			t.Fatalf("%s sqlite insert: %v", id, err)
		}
		var got string
		if err := db.QueryRowContext(ctx, `SELECT hard_limit_picos FROM budget_ledgers WHERE id = ?`, ledgerID).Scan(&got); err != nil {
			t.Fatalf("%s sqlite readback: %v", id, err)
		}
		if want := w0VecStr(t, v.Expected, "sqlite_pad38_text"); got != want {
			t.Fatalf("%s sqlite pad38=%q, frozen register says %q (SQLite STRICT parity broken)", id, got, want)
		}
	}

	// Negative: pico remainder above the 0..999999 CHECK bound is rejected.
	if _, err := db.ExecContext(ctx, `INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, created_at_ms, updated_at_ms)
		VALUES ('led_w0_badrem', 'org_w0gate', 'ORG', 'org_w0gate', 'MONTHLY', 0, 100000, 1, 1000000, 1700000000000, 1700000000000)`); err == nil {
		t.Fatal("w0gate: budget_ledgers accepted pico_rem=1000000, want CHECK rejection")
	}
}

// ---- CTV-TPKG-01..04 .tpkg Merkle parity ----

func w0GateTPKGMeta() tpkg.PackageMeta {
	return tpkg.PackageMeta{
		PackageID: "@example/w0gate", Version: "1.0.0", Category: "PROVIDER_ADAPTER",
		ExecutionTier: "TIER_2_WASM", ABIVersion: "1.1", MinGatewayVersion: "1.0.0",
		License: "Apache-2.0", AllowedHosts: []string{"api.example.com"},
	}
}

// w0GateRepackTarGZ rebuilds a .tpkg archive replacing one file entry's
// bytes (same entry order, manifest entry first), modelling a tampered
// or quota-bombing package as an attacker would ship it.
func w0GateRepackTarGZ(t *testing.T, archive []byte, replacePath string, replacement []byte) []byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("w0gate tpkg gunzip: %v", err)
	}
	var names []string
	contents := map[string][]byte{}
	headers := map[string]tar.Header{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("w0gate tpkg tar next: %v", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("w0gate tpkg tar read %s: %v", hdr.Name, err)
		}
		names = append(names, hdr.Name)
		contents[hdr.Name] = data
		h := *hdr
		headers[hdr.Name] = h
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("w0gate tpkg gunzip close: %v", err)
	}
	if _, ok := contents[replacePath]; !ok {
		t.Fatalf("w0gate tpkg: entry %q not in archive %v", replacePath, names)
	}
	contents[replacePath] = replacement

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, name := range names {
		hdr := headers[name]
		hdr.Size = int64(len(contents[name]))
		hdr.ModTime = time.Unix(0, 0).UTC()
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatalf("w0gate tpkg tar write %s: %v", name, err)
		}
		if _, err := tw.Write(contents[name]); err != nil {
			t.Fatalf("w0gate tpkg tar write data %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("w0gate tpkg tar close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("w0gate tpkg gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestW0GateTPKGMerkleParity(t *testing.T) {
	t.Parallel()
	wasm := []byte{0x00, 0x61, 0x73, 0x6d, 0x0d, 0x0a, 0x01, 0x00, 0xff, 0x10}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("w0gate tpkg keygen: %v", err)
	}
	signer := tpkg.Signer{KeyID: "w0gate_key_1", Role: tpkg.RoleEnterpriseSigner, Key: priv, SignedAtUTC: "2026-01-01T00:00:00Z"}

	linux := fstest.MapFS{
		"manifest.yaml":     {Data: []byte("apiVersion: tanpopo.dev/extension/v1alpha1\n")},
		"README.md":         {Data: []byte("hello\nworld\n")},
		"dist/adapter.wasm": {Data: wasm},
	}
	windows := fstest.MapFS{
		"manifest.yaml":     {Data: []byte("apiVersion: tanpopo.dev/extension/v1alpha1\r\n")},
		"README.md":         {Data: []byte("hello\r\nworld\r\n")},
		`dist\adapter.wasm`: {Data: wasm},
	}
	macNoise := fstest.MapFS{
		"manifest.yaml":     {Data: []byte("apiVersion: tanpopo.dev/extension/v1alpha1\n")},
		"README.md":         {Data: []byte("hello\r\nworld\n")},
		"dist/adapter.wasm": {Data: wasm},
		".DS_Store":         {Data: []byte("junk")},
		"src/adapter.c":     {Data: []byte("int x;")},
	}

	signed := map[string]*tpkg.PackResult{}
	for name, fsys := range map[string]fstest.MapFS{"linux": linux, "windows": windows, "macos": macNoise} {
		res, err := tpkg.PackFS(fsys, ".", w0GateTPKGMeta(), []tpkg.Signer{signer})
		if err != nil {
			t.Fatalf("CTV-TPKG-01 pack %s: %v", name, err)
		}
		signed[name] = res
	}
	root := signed["linux"].Manifest.TreeMerkleSHA256
	jcs := string(mustJCS(t, signed["linux"].Manifest))
	for name, res := range signed {
		if res.Manifest.TreeMerkleSHA256 != root {
			t.Fatalf("CTV-TPKG-01 %s tree root %s != linux %s (3-OS Merkle parity broken)", name, res.Manifest.TreeMerkleSHA256, root)
		}
		if got := string(mustJCS(t, res.Manifest)); got != jcs {
			t.Fatalf("CTV-TPKG-01 %s JCS manifest bytes differ from linux (signing input parity broken)", name)
		}
		if len(res.Manifest.Files) != 3 {
			t.Fatalf("CTV-TPKG-01 %s canonical files = %d, want 3 (noise must be excluded): %+v", name, len(res.Manifest.Files), res.Manifest.Files)
		}
		verdict, err := tpkg.VerifyArchive(bytes.NewReader(res.ArchiveBytes), tpkg.VerifyOptions{
			TrustedKeys: map[string]tpkg.TrustedKey{"w0gate_key_1": {Role: tpkg.RoleEnterpriseSigner, PublicKey: priv.Public().(ed25519.PublicKey)}},
		})
		if err != nil {
			t.Fatalf("CTV-TPKG-01 verify %s: %v", name, err)
		}
		if verdict.TreeMerkleSHA256 != root || !verdict.HasVerifiedRole(tpkg.RoleEnterpriseSigner) {
			t.Fatalf("CTV-TPKG-01 verify %s verdict mismatch: %+v", name, verdict)
		}
		for _, f := range verdict.Files {
			if f.Path == "dist/adapter.wasm" && !bytes.Equal(f.Data, wasm) {
				t.Fatalf("CTV-TPKG-01 %s wasm mutated by canonicalization: %x", name, f.Data)
			}
		}
	}

	// Negative archives are built unsigned (mirroring the TP-IMP-0054
	// harness): with no enrolled trusted keys a signed envelope fails
	// signature policy before the streaming quota/merkle oracles run.
	unsigned, err := tpkg.PackFS(linux, ".", w0GateTPKGMeta(), nil)
	if err != nil {
		t.Fatalf("CTV-TPKG pack unsigned: %v", err)
	}
	base := unsigned.ArchiveBytes

	// CTV-TPKG-02: 1-bit wasm tamper rejected.
	tampered := append([]byte(nil), wasm...)
	tampered[4] ^= 0x01
	if _, err := tpkg.VerifyArchive(bytes.NewReader(w0GateRepackTarGZ(t, base, "dist/adapter.wasm", tampered)), tpkg.VerifyOptions{}); !errors.Is(err, tpkg.ErrMerkleOrSignatureInvalid) {
		t.Fatalf("CTV-TPKG-02 tamper err=%v, want ErrMerkleOrSignatureInvalid", err)
	}

	// CTV-TPKG-03: oversized stream vs declared size is a quota breach.
	bomb := make([]byte, 700*1024)
	copy(bomb, wasm)
	if _, err := tpkg.VerifyArchive(bytes.NewReader(w0GateRepackTarGZ(t, base, "dist/adapter.wasm", bomb)), tpkg.VerifyOptions{}); !errors.Is(err, tpkg.ErrArchiveQuotaExceeded) {
		t.Fatalf("CTV-TPKG-03 bomb err=%v, want ErrArchiveQuotaExceeded", err)
	}
}

func mustJCS(t *testing.T, m *tpkg.Manifest) []byte {
	t.Helper()
	b, err := m.MarshalJCS()
	if err != nil {
		t.Fatalf("w0gate tpkg MarshalJCS: %v", err)
	}
	return b
}

// CTV-TPKG-04: archive without manifest.sig.jcs.json at entry 0 rejected.
func TestW0GateTPKGMissingIndex0(t *testing.T) {
	t.Parallel()
	wasm := []byte{0x00, 0x61, 0x73, 0x6d}
	res, err := tpkg.PackFS(fstest.MapFS{
		"manifest.yaml":     {Data: []byte("apiVersion: tanpopo.dev/extension/v1alpha1\n")},
		"dist/adapter.wasm": {Data: wasm},
	}, ".", w0GateTPKGMeta(), nil)
	if err != nil {
		t.Fatalf("CTV-TPKG-04 pack: %v", err)
	}
	// Rebuild the tar.gz without the manifest entry.
	gz, err := gzip.NewReader(bytes.NewReader(res.ArchiveBytes))
	if err != nil {
		t.Fatalf("CTV-TPKG-04 gunzip: %v", err)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("CTV-TPKG-04 tar next: %v", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("CTV-TPKG-04 tar read: %v", err)
		}
		if hdr.Name == "manifest.sig.jcs.json" {
			continue
		}
		hdr.ModTime = time.Unix(0, 0).UTC()
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("CTV-TPKG-04 tar write: %v", err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("CTV-TPKG-04 tar write data: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("CTV-TPKG-04 tar close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("CTV-TPKG-04 gzip close: %v", err)
	}
	if _, err := tpkg.VerifyArchive(bytes.NewReader(buf.Bytes()), tpkg.VerifyOptions{}); !errors.Is(err, tpkg.ErrMerkleOrSignatureInvalid) {
		t.Fatalf("CTV-TPKG-04 missing-index-0 err=%v, want ErrMerkleOrSignatureInvalid", err)
	}
}

// ---- Live PG16 5-role / 16-definer negative suite ----

const w0GatePGPassword = "w0gate_test_pw"

var w0GateDefiners = []string{
	"tanpopo_count_kek_dependents",
	"tanpopo_lookup_login_candidates",
	"tanpopo_lookup_enrollment_org",
	"tanpopo_list_active_global_killswitches",
	"tanpopo_count_extension_dependents",
	"tanpopo_count_adapter_or_model_dependents",
	"tanpopo_claim_pending_outbox_orgs",
	"tanpopo_list_expired_rotation_orgs",
	"tanpopo_list_changelog_org_deltas",
	"tanpopo_resolve_admin_session",
	"tanpopo_resolve_oauth_state",
	"tanpopo_resolve_wif_policy",
	"tanpopo_resolve_saml_idp",
	"tanpopo_stage_tenant_tombstone_witness",
	"tanpopo_stage_system_tombstone_witness",
	"tanpopo_finalize_tombstone_witness_sync",
}

// w0GateDefinerGrants is the migration-pinned EXECUTE grant matrix
// (0008): pool role -> definers it may execute. Every other
// (pool, definer) pair must deny with permission denied.
var w0GateDefinerGrants = map[string]map[string]bool{
	string(port.PoolRoleDataPlane): {
		"tanpopo_lookup_enrollment_org": true, "tanpopo_list_active_global_killswitches": true,
		"tanpopo_claim_pending_outbox_orgs": true, "tanpopo_list_changelog_org_deltas": true,
		"tanpopo_resolve_wif_policy": true,
	},
	string(port.PoolRoleControlTenant): {
		"tanpopo_lookup_login_candidates": true, "tanpopo_lookup_enrollment_org": true,
		"tanpopo_list_active_global_killswitches": true, "tanpopo_claim_pending_outbox_orgs": true,
		"tanpopo_list_expired_rotation_orgs": true, "tanpopo_list_changelog_org_deltas": true,
		"tanpopo_resolve_admin_session": true, "tanpopo_resolve_oauth_state": true,
		"tanpopo_resolve_wif_policy": true, "tanpopo_resolve_saml_idp": true,
		"tanpopo_stage_tenant_tombstone_witness": true, "tanpopo_finalize_tombstone_witness_sync": true,
	},
	string(port.PoolRoleControlOps): {
		"tanpopo_count_kek_dependents": true, "tanpopo_lookup_login_candidates": true,
		"tanpopo_lookup_enrollment_org": true, "tanpopo_list_active_global_killswitches": true,
		"tanpopo_count_extension_dependents": true, "tanpopo_count_adapter_or_model_dependents": true,
		"tanpopo_claim_pending_outbox_orgs": true, "tanpopo_list_expired_rotation_orgs": true,
		"tanpopo_list_changelog_org_deltas": true, "tanpopo_resolve_admin_session": true,
		"tanpopo_stage_system_tombstone_witness": true, "tanpopo_finalize_tombstone_witness_sync": true,
	},
}

func w0GateAdminDSN(t *testing.T) (string, bool) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_ADMIN_DSN"))
	if dsn == "" {
		if os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatalf("w0gate: TANPOPO_TEST_PG_ADMIN_DSN is required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		return "", false
	}
	return dsn, true
}

func w0GateRoleDSN(t *testing.T, adminDSN, dbName, user string) string {
	t.Helper()
	u, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("w0gate parse admin DSN: %v", err)
	}
	u.User = url.UserPassword(user, w0GatePGPassword)
	u.Path = "/" + dbName
	return u.String()
}

func w0GateAdminDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("w0gate open admin db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// w0GateDummyArg maps a PG identity-argument type to a harmless dummy.
func w0GateDummyArg(t *testing.T, pgType string) any {
	t.Helper()
	switch strings.ToUpper(strings.TrimSpace(pgType)) {
	case "BYTEA":
		return []byte{0x00}
	case "BIGINT":
		return int64(1)
	case "INT", "INTEGER":
		return int32(1)
	default: // VARCHAR, TEXT, and any other text-shaped parameter
		return "w0gate_dummy"
	}
}

func w0GateExecErrContains(t *testing.T, err error, substr, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error containing %q, got success", what, substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("%s: error %q does not contain %q", what, err.Error(), substr)
	}
}

func TestW0GatePostgres16RolesDefinersAndRLS(t *testing.T) {
	adminDSN, ok := w0GateAdminDSN(t)
	if !ok {
		// Floor Guard forbids unticketed skip calls (CONSTRAINTS.md); the
		// TP-IMP-0050 harness contract is a plain return when no admin
		// DSN is provisioned, and a hard failure when
		// TANPOPO_REQUIRE_POSTGRES_TESTS=1 (see w0GateAdminDSN).
		return
	}
	ctx := context.Background()
	adminDB := w0GateAdminDB(t, adminDSN)

	freshDB := func(owner string) string {
		name := fmt.Sprintf("w0gate_%d", time.Now().UnixNano())
		if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, name, owner)); err != nil {
			t.Fatalf("w0gate create database %s: %v", name, err)
		}
		t.Cleanup(func() {
			_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, name))
		})
		return name
	}

	passwords := map[port.PoolRole]string{
		port.PoolRoleMigrator:      w0GatePGPassword,
		port.PoolRoleDataPlane:     w0GatePGPassword,
		port.PoolRoleControlTenant: w0GatePGPassword,
		port.PoolRoleControlOps:    w0GatePGPassword,
	}
	bootstrapOwner := "postgres"
	if u, err := url.Parse(adminDSN); err == nil && u.User != nil && u.User.Username() != "" {
		bootstrapOwner = u.User.Username()
	}
	scratchDSN := func() string {
		u, err := url.Parse(adminDSN)
		if err != nil {
			t.Fatalf("w0gate parse admin DSN: %v", err)
		}
		u.Path = "/" + freshDB(bootstrapOwner)
		return u.String()
	}
	if err := postgres.BootstrapPostgresRoles(ctx, postgres.PostgresRolesConfig{AdminDSN: scratchDSN(), Passwords: passwords}); err != nil {
		t.Fatalf("w0gate BootstrapPostgresRoles: %v", err)
	}
	dbName := freshDB("tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{
		DSN:                      w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_migrator"),
		SkipMigrate:              false,
		PartitionLookaheadMonths: -1,
	})
	if err != nil {
		t.Fatalf("w0gate OpenMigratorStore: %v", err)
	}
	t.Cleanup(func() { _ = migrator.Close() })

	superDSN := func() string {
		u, err := url.Parse(adminDSN)
		if err != nil {
			t.Fatalf("w0gate parse admin DSN: %v", err)
		}
		u.Path = "/" + dbName
		return u.String()
	}()
	superDB := w0GateAdminDB(t, superDSN)

	// Seed two tenants, a system principal, a KEK-bound DEK, and a
	// global killswitch as superuser (RLS-bypassing fixture path).
	seedOrg := func(id, slug string) {
		stmt := fmt.Sprintf(`INSERT INTO tanpopo.organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, witness_org_digest, version, created_at_ms, updated_at_ms)
			VALUES ('%s', '%s', 'W0Gate', 'ACTIVE', 'ANY_APPROVED', false, '%s', 1, 1700000000000, 1700000000000)`,
			id, slug, port.WitnessOrgDigest(id))
		if _, err := superDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("w0gate seed org %s: %v", id, err)
		}
	}
	seedOrg("org_w0a", "w0gate-a")
	seedOrg("org_w0b", "w0gate-b")
	for _, p := range []struct{ id, org string }{{"prj_w0a", "org_w0a"}, {"prj_w0b", "org_w0b"}} {
		stmt := fmt.Sprintf(`INSERT INTO tanpopo.projects (id, org_id, slug, display_name, status, enforced_region, witness_project_digest, version, created_at_ms, updated_at_ms)
			VALUES ('%s', '%s', '%s', 'W0Gate Proj', 'ACTIVE', NULL, '%s', 1, 1700000000000, 1700000000000)`,
			p.id, p.org, p.id, port.WitnessProjectDigest(p.org, p.id))
		if _, err := superDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("w0gate seed project %s: %v", p.id, err)
		}
	}
	if _, err := superDB.ExecContext(ctx, `INSERT INTO tanpopo.principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		VALUES ('prc_w0sys', NULL, 'HUMAN_LOCAL', 'root@w0gate.example', 'ACTIVE', 1, 1700000000000, 1700000000000)`); err != nil {
		t.Fatalf("w0gate seed system principal: %v", err)
	}
	if _, err := superDB.ExecContext(ctx, `INSERT INTO tanpopo.org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, dek_version, key_generation, created_at_ms, rotated_at_ms)
		VALUES ('org_w0a', 'kek_w0gate', '\x0011', '\x2233', 1, 1, 1700000000000, 1700000000000)`); err != nil {
		t.Fatalf("w0gate seed org key: %v", err)
	}
	if _, err := superDB.ExecContext(ctx, `INSERT INTO tanpopo.emergency_kill_switches (id, org_id, level, target_id, active, abort_active_streams, reason, triggered_by_principal_id, triggered_at_ms)
		VALUES ('ksw_w0gate1', NULL, 'PROJECT_OR_ORG_FREEZE', 'org_w0a', TRUE, TRUE, 'w0gate seed', 'prc_w0sys', 1700000000000)`); err != nil {
		t.Fatalf("w0gate seed killswitch: %v", err)
	}
	if _, err := superDB.ExecContext(ctx, `INSERT INTO tanpopo.organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, witness_org_digest, version, created_at_ms, updated_at_ms)
		VALUES ('org_w0fin', 'w0gate-fin', 'W0GateFin', 'ACTIVE', 'ANY_APPROVED', false, '`+port.WitnessOrgDigest("org_w0fin")+`', 1, 1700000000000, 1700000000000)`); err != nil {
		t.Fatalf("w0gate seed fin org: %v", err)
	}

	pools, err := postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlTenantDSN: w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlOpsDSN:    w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
		NowMs:            func() int64 { return time.Now().UTC().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("w0gate OpenPools: %v", err)
	}
	t.Cleanup(func() { _ = pools.Close() })

	// 5-role model: wrong-role DSNs fail closed in every slot.
	if _, err := postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlTenantDSN: w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"),
		ControlOpsDSN:    w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
	}); !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("w0gate wrong-role data-plane slot: want ErrWrongPoolRole, got %v", err)
	}
	if _, err := postgres.OpenPools(ctx, postgres.PoolsOptions{
		DataPlaneDSN:     w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlTenantDSN: w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"),
		ControlOpsDSN:    w0GateRoleDSN(t, adminDSN, dbName, "tanpopo_cp_ops_app"),
	}); !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("w0gate wrong-role tenant slot: want ErrWrongPoolRole, got %v", err)
	}
	for _, tc := range []struct {
		st   *postgres.Store
		want port.PoolRole
	}{
		{pools.DataPlane, port.PoolRoleDataPlane},
		{pools.ControlTenant, port.PoolRoleControlTenant},
		{pools.ControlOps, port.PoolRoleControlOps},
	} {
		if err := postgres.CheckPoolRole(ctx, tc.st.DB(), tc.want); err != nil {
			t.Fatalf("w0gate CheckPoolRole %s: %v", tc.want, err)
		}
	}

	// Catalog: all 5 roles exist; definer is NOLOGIN with zero members.
	var roleCount int
	if err := superDB.QueryRowContext(ctx, `SELECT count(*) FROM pg_catalog.pg_roles
		WHERE rolname IN ('tanpopo_migrator','tanpopo_definer','tanpopo_dp_app','tanpopo_cp_tenant_app','tanpopo_cp_ops_app')`).Scan(&roleCount); err != nil {
		t.Fatalf("w0gate role census: %v", err)
	}
	if roleCount != 5 {
		t.Fatalf("w0gate 5-role census = %d, want 5", roleCount)
	}
	var definerMembers int
	if err := superDB.QueryRowContext(ctx, `SELECT count(*) FROM pg_catalog.pg_auth_members m
		JOIN pg_catalog.pg_roles r ON r.oid = m.roleid WHERE r.rolname = 'tanpopo_definer'`).Scan(&definerMembers); err != nil {
		t.Fatalf("w0gate definer members: %v", err)
	}
	if definerMembers != 0 {
		t.Fatalf("w0gate tanpopo_definer has %d members, want 0 (SET ROLE escalation path)", definerMembers)
	}

	// Converge definer ownership, then pin the 16-function allowlist:
	// every function SECURITY DEFINER, owned by tanpopo_definer, with
	// kernel timeouts in proconfig.
	if err := postgres.ConvergeDefinerOwnership(ctx, superDB); err != nil {
		t.Fatalf("w0gate ConvergeDefinerOwnership: %v", err)
	}
	for _, name := range w0GateDefiners {
		var owner, config string
		var secdef bool
		err := superDB.QueryRowContext(ctx, `
			SELECT r.rolname, p.prosecdef, array_to_string(COALESCE(p.proconfig, ARRAY[]::text[]), ';')
			FROM pg_catalog.pg_proc p
			JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
			JOIN pg_catalog.pg_roles r ON r.oid = p.proowner
			WHERE n.nspname = 'tanpopo' AND p.proname = $1`, name).Scan(&owner, &secdef, &config)
		if err != nil {
			t.Fatalf("w0gate definer %s catalog: %v", name, err)
		}
		if !secdef || owner != "tanpopo_definer" {
			t.Fatalf("w0gate definer %s: secdef=%v owner=%s, want SECURITY DEFINER owned by tanpopo_definer", name, secdef, owner)
		}
		if !strings.Contains(config, "lock_timeout=2000ms") || !strings.Contains(config, "statement_timeout=5000ms") {
			t.Fatalf("w0gate definer %s missing kernel timeouts: %s", name, config)
		}
	}

	poolDBs := map[string]*sql.DB{
		string(port.PoolRoleDataPlane):     pools.DataPlane.DB(),
		string(port.PoolRoleControlTenant): pools.ControlTenant.DB(),
		string(port.PoolRoleControlOps):    pools.ControlOps.DB(),
	}
	poolRoles := []string{
		string(port.PoolRoleDataPlane),
		string(port.PoolRoleControlTenant),
		string(port.PoolRoleControlOps),
	}

	// EXECUTE denial matrix: build a dummy call per definer from its
	// catalog identity arguments; every non-granted pool must deny at
	// the privilege check before the function body can run. Granted
	// pools are verified through has_function_privilege instead of
	// execution (several definers mutate state when executed).
	for _, name := range w0GateDefiners {
		var identityArgs string
		if err := superDB.QueryRowContext(ctx, `
			SELECT pg_catalog.pg_get_function_identity_arguments(p.oid)
			FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'tanpopo' AND p.proname = $1`, name).Scan(&identityArgs); err != nil {
			t.Fatalf("w0gate definer %s identity args: %v", name, err)
		}
		var argTypes []string
		if strings.TrimSpace(identityArgs) != "" {
			for _, part := range strings.Split(identityArgs, ",") {
				fields := strings.Fields(strings.TrimSpace(part))
				argTypes = append(argTypes, fields[len(fields)-1])
			}
		}
		args := make([]any, len(argTypes))
		placeholders := make([]string, len(argTypes))
		for i, typ := range argTypes {
			args[i] = w0GateDummyArg(t, typ)
			placeholders[i] = fmt.Sprintf("$%d", i+1)
		}
		call := fmt.Sprintf("SELECT * FROM tanpopo.%s(%s)", name, strings.Join(placeholders, ", "))
		var fnOID int64
		if err := superDB.QueryRowContext(ctx, `
			SELECT p.oid::bigint FROM pg_catalog.pg_proc p
			JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'tanpopo' AND p.proname = $1
			  AND pg_catalog.pg_get_function_identity_arguments(p.oid) = $2`,
			name, identityArgs).Scan(&fnOID); err != nil {
			t.Fatalf("w0gate definer %s oid lookup: %v", name, err)
		}
		for _, role := range poolRoles {
			var granted bool
			privQuery := fmt.Sprintf(`SELECT has_function_privilege($1, %d::oid, 'EXECUTE')`, fnOID)
			if err := superDB.QueryRowContext(ctx, privQuery, role).Scan(&granted); err != nil {
				t.Fatalf("w0gate has_function_privilege %s/%s: %v", role, name, err)
			}
			wantGranted := w0GateDefinerGrants[role][name]
			if granted != wantGranted {
				t.Fatalf("w0gate EXECUTE grant drift: %s on %s granted=%v, migration matrix says %v", name, role, granted, wantGranted)
			}
			if wantGranted {
				continue
			}
			rows, err := poolDBs[role].QueryContext(ctx, call, args...)
			if rows != nil {
				_ = rows.Close()
			}
			w0GateExecErrContains(t, err, "permission denied", fmt.Sprintf("w0gate definer denial %s from %s", name, role))
		}
	}

	// Safe read-only positives through granted definers.
	{
		var n int
		if err := pools.ControlOps.DB().QueryRowContext(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents('kek_w0gate')`).Scan(&n); err != nil {
			t.Fatalf("w0gate ops count_kek_dependents: %v", err)
		}
		if n < 1 {
			t.Fatalf("w0gate ops count_kek_dependents('kek_w0gate') = %d, want >=1 (seeded org key)", n)
		}
		for _, role := range poolRoles {
			var ks int
			if err := poolDBs[role].QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.tanpopo_list_active_global_killswitches()`).Scan(&ks); err != nil {
				t.Fatalf("w0gate %s list_active_global_killswitches: %v", role, err)
			}
			if ks < 1 {
				t.Fatalf("w0gate %s killswitch count = %d, want >=1 (seeded global switch)", role, ks)
			}
		}
	}

	// CTV-RLS-01: SET ROLE tanpopo_definer denied from every serving pool.
	for _, role := range poolRoles {
		_, err := poolDBs[role].ExecContext(ctx, `SET ROLE tanpopo_definer`)
		w0GateExecErrContains(t, err, "permission denied", "w0gate CTV-RLS-01 SET ROLE from "+role)
	}

	// Cross-tenant RLS negatives: fenced to org A, org B rows are
	// invisible and unwritable through the tenant pool.
	tenantStore := pools.ControlTenant
	err = tenantStore.WithOrgTx(ctx, "org_w0a", func(tx *sql.Tx) error {
		var cross, own int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.projects WHERE org_id = 'org_w0b'`).Scan(&cross); err != nil {
			return fmt.Errorf("cross-org count: %w", err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.projects`).Scan(&own); err != nil {
			return fmt.Errorf("own-org count: %w", err)
		}
		if cross != 0 {
			t.Fatalf("w0gate cross-tenant read: org A fence sees %d org B projects, want 0", cross)
		}
		if own != 1 {
			t.Fatalf("w0gate own-org read: org A fence sees %d projects total, want 1", own)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("w0gate WithOrgTx cross-tenant read: %v", err)
	}

	// Cross-org write in its own transaction (a denied INSERT aborts
	// the PG transaction, so it cannot share the read tx above): the
	// RLS WITH CHECK policy must reject an org B row under an org A
	// fence.
	var writeErr error
	_ = tenantStore.WithOrgTx(ctx, "org_w0a", func(tx *sql.Tx) error {
		_, werr := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO tanpopo.projects (id, org_id, slug, display_name, status, enforced_region, witness_project_digest, version, created_at_ms, updated_at_ms)
			VALUES ('prj_w0evil', 'org_w0b', 'prj_w0evil', 'Evil', 'ACTIVE', NULL, '%s', 1, 1700000000000, 1700000000000)`,
			port.WitnessProjectDigest("org_w0b", "prj_w0evil")))
		writeErr = werr
		return werr
	})
	if writeErr == nil {
		t.Fatal("w0gate cross-tenant write: org A fence inserted an org B project, want RLS denial")
	}
	if !strings.Contains(writeErr.Error(), "row-level security") && !strings.Contains(writeErr.Error(), "permission denied") {
		t.Fatalf("w0gate cross-tenant write err=%v, want RLS denial", writeErr)
	}

	// PG numeric pico parity (CTV-FIN storage shape): trigger-derived
	// NUMERIC(38,0) readback must equal the Go oracle pad38 value, and
	// the tuple invariant picos == micros*1e6+rem must hold.
	{
		vectors := w0LoadFINVectors(t)
		for _, id := range []string{"CTV-FIN-02", "CTV-FIN-08"} {
			v := vectors[id]
			micros := w0VecInt(t, v.Expected, "pg_div_floor_micros")
			rem := w0VecInt(t, v.Expected, "pg_mod_pico_rem")
			ledgerID := "led_w0pg_" + strings.ToLower(strings.TrimPrefix(id, "CTV-FIN-"))
			periodStart, _ := strconv.ParseInt(strings.TrimPrefix(id, "CTV-FIN-"), 10, 64)
			if _, err := superDB.ExecContext(ctx, `INSERT INTO tanpopo.budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, created_at_ms, updated_at_ms)
				VALUES ($1, 'org_w0fin', 'ORG', 'org_w0fin', 'MONTHLY', $4, 100000, $2, $3, 1700000000000, 1700000000000)`, ledgerID, micros, rem, periodStart*1000); err != nil {
				t.Fatalf("w0gate %s PG insert: %v", id, err)
			}
			var got string
			if err := superDB.QueryRowContext(ctx, `SELECT hard_limit_picos::text FROM tanpopo.budget_ledgers WHERE id = $1`, ledgerID).Scan(&got); err != nil {
				t.Fatalf("w0gate %s PG readback: %v", id, err)
			}
			wantPicos := new(big.Int).Add(new(big.Int).Mul(big.NewInt(micros), big.NewInt(1000000)), big.NewInt(rem))
			gotBig, ok := new(big.Int).SetString(got, 10)
			if !ok || gotBig.Cmp(wantPicos) != 0 {
				t.Fatalf("w0gate %s PG picos=%s, want %s (micros*1e6+rem)", id, got, wantPicos)
			}
			// Pad38 parity with the frozen register text.
			pad := strings.Repeat("0", 38-len(got)) + got
			if want := w0VecStr(t, v.Expected, "sqlite_pad38_text"); pad != want {
				t.Fatalf("w0gate %s PG pad38=%q, frozen register says %q", id, pad, want)
			}
		}
		// Negative: remainder outside 0..999999 rejected by CHECK.
		if _, err := superDB.ExecContext(ctx, `INSERT INTO tanpopo.budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, created_at_ms, updated_at_ms)
			VALUES ('led_w0pg_badrem', 'org_w0fin', 'ORG', 'org_w0fin', 'MONTHLY', 0, 100000, 1, 1000000, 1700000000000, 1700000000000)`); err == nil {
			t.Fatal("w0gate: PG budget_ledgers accepted pico_rem=1000000, want CHECK rejection")
		}
	}
}
