// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package fixedpoint

import (
	"fmt"
	"math"
	"math/bits"
)

// mulU128ByU64 returns the exact 192-bit product a*m as three
// little-endian words [lo, mid, hi], stack allocated.
func mulU128ByU64(a Uint128Pico, m uint64) [3]uint64 {
	hiLo, lo := bits.Mul64(a.Lo, m)   // high/low words of Lo*m
	hiHi, loHi := bits.Mul64(a.Hi, m) // high/low words of Hi*m
	mid, carry := bits.Add64(hiLo, loHi, 0)
	return [3]uint64{lo, mid, hiHi + carry}
}

// div192ByU64 divides a 192-bit word triple by a single word.
// Precondition: d != 0 (callers validate).
func div192ByU64(w [3]uint64, d uint64) (q [3]uint64, rem uint64) {
	q[2], rem = bits.Div64(0, w[2], d)
	q[1], rem = bits.Div64(rem, w[1], d)
	q[0], rem = bits.Div64(rem, w[0], d)
	return q, rem
}

// addSmall192 adds a single word into a 192-bit triple in place.
func addSmall192(w *[3]uint64, small uint64) {
	var carry uint64
	w[0], carry = bits.Add64(w[0], small, 0)
	if carry != 0 {
		w[1], carry = bits.Add64(w[1], 1, 0)
		if carry != 0 {
			w[2]++
		}
	}
}

func inc192(w *[3]uint64) bool {
	w[0]++
	if w[0] == 0 {
		w[1]++
		if w[1] == 0 {
			w[2]++
			return w[2] == 0
		}
	}
	return false
}

func toUint128(w [3]uint64) (Uint128Pico, bool) {
	if w[2] != 0 {
		return ZeroPico, false
	}
	return Uint128Pico{Hi: w[1], Lo: w[0]}, true
}

// roundHalfEvenQuotient increments q when rem/denom rounds up:
// rem > denom/2, or exact tie (2*rem == denom) with odd q.
// The comparison rem vs denom-rem avoids overflowing 2*rem.
func roundHalfEvenQuotient(q *[3]uint64, rem, denom uint64) bool {
	switch other := denom - rem; {
	case rem > other:
		return inc192(q)
	case rem == other:
		if q[0]%2 == 1 {
			return inc192(q)
		}
	}
	return false
}

// MulDivU128ByU64HalfEven computes round-half-to-even(rate * units /
// denom) exactly via a 192-bit intermediate product. Settlement
// authority: applies HalfEven once to the exact rational value.
// Fails closed on zero denominator or 128-bit quotient overflow.
func MulDivU128ByU64HalfEven(rate Uint128Pico, units, denom uint64) (Uint128Pico, error) {
	if denom == 0 {
		return ZeroPico, ErrZeroDenominator
	}
	prod := mulU128ByU64(rate, units)
	q, rem := div192ByU64(prod, denom)
	if roundHalfEvenQuotient(&q, rem, denom) {
		return ZeroPico, fmt.Errorf("%w: MulDivU128ByU64HalfEven overflows uint128", ErrMonetaryBoundExceeded)
	}
	out, ok := toUint128(q)
	if !ok {
		return ZeroPico, fmt.Errorf("%w: MulDivU128ByU64HalfEven overflows uint128", ErrMonetaryBoundExceeded)
	}
	return out, nil
}

// MulDivCeilMicros computes ceil(rate * units / (denom * 10^6)) —
// the rational pre-dispatch hold in micro-USD (BRULE-019), computed
// from the exact numerator before any HalfEven rounding. Any
// positive numerator yields at least 1. Fails closed on zero
// denominator or when the hold exceeds the signed 64-bit micros
// projection range.
func MulDivCeilMicros(rate Uint128Pico, units, denom uint64) (uint64, error) {
	if denom == 0 {
		return 0, ErrZeroDenominator
	}
	prod := mulU128ByU64(rate, units)
	q1, r1 := div192ByU64(prod, denom)
	q2, r2 := div192ByU64(q1, PicosPerMicro)
	var ceil [3]uint64
	copy(ceil[:], q2[:])
	if r1 != 0 || r2 != 0 {
		if inc192(&ceil) {
			return 0, fmt.Errorf("%w: MulDivCeilMicros overflows micros projection", ErrMonetaryBoundExceeded)
		}
	}
	out, ok := toUint128(ceil)
	if !ok || out.Hi != 0 || out.Lo > math.MaxInt64 {
		return 0, fmt.Errorf("%w: MulDivCeilMicros exceeds int64 micros projection", ErrMonetaryBoundExceeded)
	}
	return out.Lo, nil
}

// SubPicoAccumulator folds exact per-chunk rationals
// (units_k * rate_k / denom) across a streaming session or batch
// job without losing sub-pico fractions: it keeps
// (WholePicos, RemNumerator < denom) and applies HalfEven once at
// settlement. One accumulator per rate dimension (fixed denom).
type SubPicoAccumulator struct {
	denom uint64
	whole Uint128Pico
	rem   uint64
}

// NewSubPicoAccumulator creates an accumulator for one rate
// dimension with the given unit denominator (must be > 0).
func NewSubPicoAccumulator(denom uint64) (*SubPicoAccumulator, error) {
	if denom == 0 {
		return nil, ErrZeroDenominator
	}
	return &SubPicoAccumulator{denom: denom}, nil
}

// Denom returns the fixed rate denominator.
func (a *SubPicoAccumulator) Denom() uint64 { return a.denom }

// WholePicos returns the accumulated whole-pico floor.
func (a *SubPicoAccumulator) WholePicos() Uint128Pico { return a.whole }

// RemNumerator returns the carried exact remainder numerator
// (< Denom), representing RemNumerator/Denom fractional picos.
func (a *SubPicoAccumulator) RemNumerator() uint64 { return a.rem }

// Reset clears the accumulated state for reuse.
func (a *SubPicoAccumulator) Reset() {
	a.whole = ZeroPico
	a.rem = 0
}

// Add folds one chunk (units at rate) into the exact rational sum.
// On error the accumulator state is unchanged.
func (a *SubPicoAccumulator) Add(units uint64, rate Uint128Pico) error {
	prod := mulU128ByU64(rate, units)
	addSmall192(&prod, a.rem)
	q, rem := div192ByU64(prod, a.denom)
	addWhole, ok := toUint128(q)
	if !ok {
		return fmt.Errorf("%w: SubPicoAccumulator chunk overflows uint128", ErrMonetaryBoundExceeded)
	}
	newWhole, err := a.whole.Add(addWhole)
	if err != nil {
		return err
	}
	a.whole = newWhole
	a.rem = rem
	return nil
}

// SettleHalfEven returns the accumulated rational rounded
// half-to-even to whole picos, without mutating the accumulator.
func (a *SubPicoAccumulator) SettleHalfEven() (Uint128Pico, error) {
	q := [3]uint64{a.whole.Lo, a.whole.Hi, 0}
	if roundHalfEvenQuotient(&q, a.rem, a.denom) {
		return ZeroPico, fmt.Errorf("%w: SubPicoAccumulator settlement overflows uint128", ErrMonetaryBoundExceeded)
	}
	out, ok := toUint128(q)
	if !ok {
		return ZeroPico, fmt.Errorf("%w: SubPicoAccumulator settlement overflows uint128", ErrMonetaryBoundExceeded)
	}
	return out, nil
}

// CeilMicros returns the rational pre-hold ceiling in micros for
// the accumulated value: ceil((whole + rem/denom) / 10^6). Any
// positive accumulated value yields at least 1 micro.
func (a *SubPicoAccumulator) CeilMicros() (uint64, error) {
	q, r := DivModU64(a.whole, PicosPerMicro)
	ceil := q
	if r != 0 || a.rem != 0 {
		var err error
		ceil, err = q.Add(FromUint64(1))
		if err != nil {
			return 0, err
		}
	}
	if ceil.Hi != 0 || ceil.Lo > math.MaxInt64 {
		return 0, fmt.Errorf("%w: SubPicoAccumulator CeilMicros exceeds int64 micros projection", ErrMonetaryBoundExceeded)
	}
	return ceil.Lo, nil
}
