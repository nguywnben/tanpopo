// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package fixedpoint

import (
	"errors"
	"math/big"
	"math/rand"
	"strings"
	"testing"
)

// CTV-FIN-01..08 single-shot vectors (docs/teep/04-specifications
// conformance-test-vectors.json, FINOPS_UINT128_PICO suite).
var ctvSingleShot = []struct {
	id             string
	units          uint64
	rate           uint64
	denom          uint64
	settled        string
	floorMicros    int64
	picoRem        int64
	ceilHoldMicros uint64
	displayMicros  uint64
}{
	{"CTV-FIN-01", 1, 7500000000, 1000000, "7500", 0, 7500, 1, 0},
	{"CTV-FIN-02", 1000, 7500000000, 1000000, "7500000", 7, 500000, 8, 8},
	{"CTV-FIN-03", 1000, 6500000000, 1000000, "6500000", 6, 500000, 7, 6},
	{"CTV-FIN-04", 1000000, 7500000000, 1000000, "7500000000", 7500, 0, 7500, 7500},
	{"CTV-FIN-05", 1, 500000, 1000000, "0", 0, 0, 1, 0},
	{"CTV-FIN-07", 3, 500000, 1000000, "2", 0, 2, 1, 0},
	{"CTV-FIN-08", 123456789, 3750000000, 1000000, "462962958750", 462962, 958750, 462963, 462963},
}

func pad38(s string) string {
	return strings.Repeat("0", 38-len(s)) + s
}

func TestCTVSingleShotVectors(t *testing.T) {
	t.Parallel()
	for _, v := range ctvSingleShot {
		rate := FromUint64(v.rate)
		settled, err := MulDivU128ByU64HalfEven(rate, v.units, v.denom)
		if err != nil {
			t.Fatalf("%s: MulDivU128ByU64HalfEven error: %v", v.id, err)
		}
		if settled.String() != v.settled {
			t.Errorf("%s: settled = %s, want %s", v.id, settled.String(), v.settled)
		}
		pad, err := settled.FormatZeroPadded38()
		if err != nil {
			t.Fatalf("%s: FormatZeroPadded38: %v", v.id, err)
		}
		if pad != pad38(v.settled) || len(pad) != 38 {
			t.Errorf("%s: pad38 = %q, want %q", v.id, pad, pad38(v.settled))
		}
		micros, rem, overflowed := SplitBigIntMicrosAndRem(settled)
		if overflowed || micros != v.floorMicros || rem != v.picoRem {
			t.Errorf("%s: split = (%d,%d,%v), want (%d,%d,false)",
				v.id, micros, rem, overflowed, v.floorMicros, v.picoRem)
		}
		ceil, err := MulDivCeilMicros(rate, v.units, v.denom)
		if err != nil {
			t.Fatalf("%s: MulDivCeilMicros: %v", v.id, err)
		}
		if ceil != v.ceilHoldMicros {
			t.Errorf("%s: ceilHold = %d, want %d", v.id, ceil, v.ceilHoldMicros)
		}
		display, ok := HalfEvenMicros(settled).Uint64()
		if !ok || display != v.displayMicros {
			t.Errorf("%s: displayMicros = %d (ok=%v), want %d", v.id, display, ok, v.displayMicros)
		}
		// Exact rational cross-check with an independent big.Rat oracle:
		// settled must be the HalfEven rounding of units*rate/denom.
		num := new(big.Int).Mul(new(big.Int).SetUint64(v.units), new(big.Int).SetUint64(v.rate))
		den := new(big.Int).SetUint64(v.denom)
		rat := new(big.Rat).SetFrac(num, den)
		want := ratHalfEvenPicos(rat)
		if settled.String() != want {
			t.Errorf("%s: oracle settled = %s, kernel = %s", v.id, want, settled.String())
		}
	}
}

func ratHalfEvenPicos(rat *big.Rat) string {
	num := new(big.Int).Set(rat.Num())
	den := new(big.Int).Set(rat.Denom())
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	twoR := new(big.Int).Lsh(r, 1)
	cmp := twoR.Cmp(den)
	if cmp > 0 || (cmp == 0 && q.Bit(0) == 1) {
		q.Add(q, big.NewInt(1))
	}
	return q.String()
}

func TestCTVFIN06SubPicoAccumulator(t *testing.T) {
	t.Parallel()
	acc, err := NewSubPicoAccumulator(1000000)
	if err != nil {
		t.Fatal(err)
	}
	rate := FromUint64(500000)
	for i := 0; i < 1000; i++ {
		if err := acc.Add(1, rate); err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
	}
	if acc.WholePicos().String() != "500" || acc.RemNumerator() != 0 {
		t.Fatalf("accumulated = (%s, rem %d), want (500, 0)",
			acc.WholePicos().String(), acc.RemNumerator())
	}
	settled, err := acc.SettleHalfEven()
	if err != nil {
		t.Fatal(err)
	}
	if settled.String() != "500" {
		t.Fatalf("settled = %s, want 500", settled.String())
	}
	pad, err := settled.FormatZeroPadded38()
	if err != nil || pad != pad38("500") {
		t.Fatalf("pad38 = %q err=%v, want %q", pad, err, pad38("500"))
	}
	micros, rem, overflowed := SplitBigIntMicrosAndRem(settled)
	if overflowed || micros != 0 || rem != 500 {
		t.Fatalf("split = (%d,%d,%v), want (0,500,false)", micros, rem, overflowed)
	}
}

func TestCTVFIN09MicrosProjectionOverflow(t *testing.T) {
	t.Parallel()
	const sumStr = "9223372036854775808000000"
	total, err := ParseDecimalStr(sumStr)
	if err != nil {
		t.Fatalf("ParseDecimalStr(%q): %v", sumStr, err)
	}
	if total.String() != sumStr {
		t.Fatalf("roundtrip = %s, want %s", total.String(), sumStr)
	}
	micros, rem, overflowed := SplitBigIntMicrosAndRem(total)
	if !overflowed {
		t.Fatalf("overflowed = false (micros=%d rem=%d), want true with null micros", micros, rem)
	}
	if rem != 0 {
		t.Fatalf("rem = %d, want 0 per CTV-FIN-09", rem)
	}
	// Boundary: MaxRowMicrosBackedPicos itself must NOT overflow.
	micros, rem, overflowed = SplitBigIntMicrosAndRem(MaxRowMicrosBackedPicos)
	if overflowed || micros != 9223372036854775807 || rem != 999999 {
		t.Fatalf("boundary split = (%d,%d,%v), want (MaxInt64,999999,false)", micros, rem, overflowed)
	}
}

func TestCTVFIN10OverflowAndSignedZero(t *testing.T) {
	t.Parallel()
	_, err := ParseDecimalStr("100000000000000000000000000000000000000")
	if !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("overflow candidate error = %v, want ErrMonetaryBoundExceeded (CTV-FIN-10 overflow_error)", err)
	}
	if _, serr := ParseInt128PicoStr("-100000000000000000000000000000000000000"); !errors.Is(serr, ErrMonetaryBoundExceeded) {
		t.Fatalf("signed overflow candidate error = %v, want ErrMonetaryBoundExceeded", serr)
	}
	plus, err := ParseInt128PicoStr("+500")
	if err != nil {
		t.Fatal(err)
	}
	minus, err := ParseInt128PicoStr("-500")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := plus.Add(minus)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Sign() != 0 || sum.Neg || sum.String() != "0" {
		t.Fatalf("cancelled pair = %+v (%q), want canonical +0", sum, sum.String())
	}
	if _, err := ParseInt128PicoStr("-0"); err == nil {
		t.Fatal(`ParseInt128PicoStr("-0") must be rejected`)
	}
	if _, err := ParseInt128PicoStr("+0"); err == nil {
		t.Fatal(`ParseInt128PicoStr("+0") must be rejected`)
	}
	// Variance shape from CTV-FIN-10: (+500) - (+500) keeps Neg=false.
	diff, err := plus.Sub(plus)
	if err != nil || diff.Neg || diff.Sign() != 0 {
		t.Fatalf("self-variance = %+v err=%v, want canonical +0", diff, err)
	}
}

func TestAddHighWordCarryOut(t *testing.T) {
	t.Parallel()
	const maxU64 = ^uint64(0)
	// Reviewer probe cases: b.Hi == MaxUint64 with a low-word carry
	// wraps the high word back to a.Hi, defeating any hi<a.Hi
	// heuristic. Only the discarded carryOut detects these.
	probes := []struct {
		name string
		a, b Uint128Pico
	}{
		{"probe-zero-hi", Uint128Pico{Hi: 0, Lo: maxU64}, Uint128Pico{Hi: maxU64, Lo: 1}},
		{"probe-five-hi", Uint128Pico{Hi: 5, Lo: maxU64}, Uint128Pico{Hi: maxU64, Lo: 1}},
		{"max-plus-one", Uint128Pico{Hi: maxU64, Lo: maxU64}, Uint128Pico{Hi: 0, Lo: 1}},
	}
	for _, p := range probes {
		if _, err := p.a.Add(p.b); !errors.Is(err, ErrMonetaryBoundExceeded) {
			t.Errorf("%s: Add err = %v, want ErrMonetaryBoundExceeded", p.name, err)
		}
	}
	// Near-boundary success: carry into a non-wrapping high word.
	got, err := Uint128Pico{Hi: maxU64 - 1, Lo: maxU64}.Add(Uint128Pico{Hi: 0, Lo: 1})
	if err != nil || got != (Uint128Pico{Hi: maxU64, Lo: 0}) {
		t.Fatalf("near-boundary Add = (%v,%v), want ({MaxUint64 0}, nil)", got, err)
	}
}

func TestBoundsThreeTier(t *testing.T) {
	t.Parallel()
	if err := MaxSingleCallPicos.ValidateSingleCall(); err != nil {
		t.Fatalf("MaxSingleCallPicos must validate: %v", err)
	}
	over, _ := MaxSingleCallPicos.Add(FromUint64(1))
	if err := over.ValidateSingleCall(); !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("MaxSingleCall+1 ValidateSingleCall = %v, want bound error", err)
	}
	if err := MaxRowMicrosBackedPicos.ValidateRowMicrosBacked(); err != nil {
		t.Fatalf("MaxRowMicrosBackedPicos must validate: %v", err)
	}
	overRow, _ := MaxRowMicrosBackedPicos.Add(FromUint64(1))
	if err := overRow.ValidateRowMicrosBacked(); !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("MaxRow+1 ValidateRowMicrosBacked = %v, want bound error", err)
	}
	if err := MaxDecimal38Picos.ValidatePersistable(); err != nil {
		t.Fatalf("MaxDecimal38Picos must validate: %v", err)
	}
	if _, err := MaxDecimal38Picos.AddPersistable(FromUint64(1)); !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("AddPersistable past 10^38-1 = %v, want bound error", err)
	}
	// Raw 128-bit overflow and unsigned underflow fail closed.
	max128 := Uint128Pico{Hi: ^uint64(0), Lo: ^uint64(0)}
	if _, err := max128.Add(FromUint64(1)); !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("uint128 overflow Add = %v, want bound error", err)
	}
	if _, err := ZeroPico.Sub(FromUint64(1)); !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("unsigned underflow Sub = %v, want bound error", err)
	}
	// FormatZeroPadded38 rejects > 10^38-1 (10^38 itself).
	ten38, err := FromUint64(10_000_000_000_000_000_000).MulU64(10_000_000_000_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ten38.FormatZeroPadded38(); !errors.Is(err, ErrMonetaryBoundExceeded) {
		t.Fatalf("FormatZeroPadded38(10^38) = %v, want bound error", err)
	}
}

func TestDivModU64TwoStepNoPanic(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() != nil {
			t.Fatal("DivModU64 panicked on Hi >= d")
		}
	}()
	q, rem := DivModU64(MaxRowMicrosBackedPicos, PicosPerMicro)
	if q.String() != "9223372036854775807" || rem != 999999 {
		t.Fatalf("DivMod(MaxRow,1e6) = (%s,%d)", q.String(), rem)
	}
	// Cross-check against big.Int oracle for Hi-heavy values.
	a, _ := ParseDecimalStr("340282366920938463463374607431768211455") // 2^128-1 has 39 digits: must fail
	_ = a
	bigA := new(big.Int).Lsh(big.NewInt(1), 128)
	bigA.Sub(bigA, big.NewInt(1))
	hiHeavy := Uint128Pico{Hi: 1 << 62, Lo: 5}
	q, rem = DivModU64(hiHeavy, 1000000)
	wantQ, wantR := new(big.Int).QuoRem(
		new(big.Int).Add(new(big.Int).Lsh(new(big.Int).SetUint64(hiHeavy.Hi), 64),
			new(big.Int).SetUint64(hiHeavy.Lo)),
		big.NewInt(1000000), new(big.Int))
	if q.String() != wantQ.String() || rem != wantR.Uint64() {
		t.Fatalf("hi-heavy div = (%s,%d), want (%s,%d)", q.String(), rem, wantQ.String(), wantR.Uint64())
	}
}

func TestParseDecimalStrCanonical(t *testing.T) {
	t.Parallel()
	// 2^128-1 (39 digits) is outside the canonical grammar entirely.
	if _, err := ParseDecimalStr("340282366920938463463374607431768211455"); err == nil {
		t.Fatal("39-digit value must be rejected by canonical grammar")
	}
	for _, bad := range []string{"", "00", "01", "-1", "+1", " 1", "1 ", "1a", "1.5"} {
		if _, err := ParseDecimalStr(bad); err == nil {
			t.Errorf("ParseDecimalStr(%q) must fail", bad)
		}
	}
	v, err := ParseDecimalStr("99999999999999999999999999999999999999")
	if err != nil || v.Cmp(MaxDecimal38Picos) != 0 {
		t.Fatalf("38 nines = (%v,%v), want MaxDecimal38Picos", v, err)
	}
	z, err := ParseZeroPadded38(pad38("7500"))
	if err != nil || z.String() != "7500" {
		t.Fatalf("ParseZeroPadded38 = (%v,%v)", z, err)
	}
	if _, err := ParseZeroPadded38("7500"); err == nil {
		t.Fatal("short pad38 must fail")
	}
	round, err := ParseZeroPadded38(pad38("0"))
	if err != nil || !round.IsZero() {
		t.Fatalf("zero pad38 = (%v,%v)", round, err)
	}
}

func TestHalfEvenTiesAndZeroDenominator(t *testing.T) {
	t.Parallel()
	one := FromUint64(1)
	cases := []struct {
		units uint64
		denom uint64
		want  string
	}{
		{1, 2, "0"}, // 0.5 -> 0 (even)
		{3, 2, "2"}, // 1.5 -> 2 (even)
		{5, 2, "2"}, // 2.5 -> 2 (even)
		{7, 2, "4"}, // 3.5 -> 4 (even)
		{1, 4, "0"}, // 0.25 -> 0
		{3, 4, "1"}, // 0.75 -> 1
	}
	for _, c := range cases {
		got, err := MulDivU128ByU64HalfEven(one, c.units, c.denom)
		if err != nil || got.String() != c.want {
			t.Errorf("MulDiv(1,%d,%d) = (%s,%v), want %s", c.units, c.denom, got.String(), err, c.want)
		}
	}
	if _, err := MulDivU128ByU64HalfEven(one, 1, 0); !errors.Is(err, ErrZeroDenominator) {
		t.Fatalf("denom 0 MulDiv = %v, want ErrZeroDenominator", err)
	}
	if _, err := MulDivCeilMicros(one, 1, 0); !errors.Is(err, ErrZeroDenominator) {
		t.Fatalf("denom 0 CeilMicros = %v, want ErrZeroDenominator", err)
	}
	if _, err := NewSubPicoAccumulator(0); !errors.Is(err, ErrZeroDenominator) {
		t.Fatalf("accumulator denom 0 = %v, want ErrZeroDenominator", err)
	}
	// Ceil hold for any positive numerator is >= 1 micro (BRULE-019).
	hold, err := MulDivCeilMicros(FromUint64(1), 1, 1000000)
	if err != nil || hold != 1 {
		t.Fatalf("tiny positive hold = (%d,%v), want (1,nil)", hold, err)
	}
	zero, err := MulDivCeilMicros(FromUint64(0), 5, 1000000)
	if err != nil || zero != 0 {
		t.Fatalf("zero-rate hold = (%d,%v), want (0,nil)", zero, err)
	}
}

func TestInt128SignedArithmetic(t *testing.T) {
	t.Parallel()
	if got := NewInt128Pico(true, ZeroPico); got.Neg {
		t.Fatal("NewInt128Pico(true, 0) must canonicalize Neg=false")
	}
	cases := []struct{ a, b, want string }{
		{"500", "-500", "0"},
		{"-500", "500", "0"},
		{"-3", "-4", "-7"},
		{"3", "-4", "-1"},
		{"-3", "4", "1"},
	}
	for _, c := range cases {
		a, err1 := ParseInt128PicoStr(c.a)
		b, err2 := ParseInt128PicoStr(c.b)
		if err1 != nil || err2 != nil {
			t.Fatalf("parse %q/%q: %v %v", c.a, c.b, err1, err2)
		}
		sum, err := a.Add(b)
		if err != nil || sum.String() != c.want {
			t.Errorf("%s + %s = (%q,%v), want %q", c.a, c.b, sum.String(), err, c.want)
		}
	}
	if NewInt128Pico(true, FromUint64(5)).Sign() != -1 {
		t.Fatal("Sign of -5 must be -1")
	}
}

func TestMulDivOracleRandomized(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(42))
	denoms := []uint64{1, 1000, 1000000, 7, 999983}
	for i := 0; i < 200; i++ {
		rateHi := rng.Uint64() % (1 << 20)
		rateLo := rng.Uint64()
		rate := Uint128Pico{Hi: rateHi, Lo: rateLo}
		units := rng.Uint64() % 1000000
		denom := denoms[rng.Intn(len(denoms))]
		got, err := MulDivU128ByU64HalfEven(rate, units, denom)
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		rateBig := new(big.Int).Add(new(big.Int).Lsh(new(big.Int).SetUint64(rateHi), 64),
			new(big.Int).SetUint64(rateLo))
		num := new(big.Int).Mul(rateBig, new(big.Int).SetUint64(units))
		rat := new(big.Rat).SetFrac(num, new(big.Int).SetUint64(denom))
		if got.String() != ratHalfEvenPicos(rat) {
			t.Fatalf("iter %d: kernel %s != oracle %s (rate=%s units=%d denom=%d)",
				i, got.String(), ratHalfEvenPicos(rat), rate.String(), units, denom)
		}
		// Accumulator equivalence: same total via two chunks.
		acc, _ := NewSubPicoAccumulator(denom)
		half := units / 2
		if err := acc.Add(half, rate); err != nil {
			t.Fatal(err)
		}
		if err := acc.Add(units-half, rate); err != nil {
			t.Fatal(err)
		}
		settled, err := acc.SettleHalfEven()
		if err != nil || settled.Cmp(got) != 0 {
			t.Fatalf("iter %d: accumulator %s != single-shot %s (err=%v)", i, settled.String(), got.String(), err)
		}
	}
}

func TestDivModU64ZeroPanics(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Fatal("DivModU64(a, 0) must panic (documented contract)")
		}
	}()
	_, _ = DivModU64(FromUint64(1), 0)
}
