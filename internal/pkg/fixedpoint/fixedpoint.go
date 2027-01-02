// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package fixedpoint is the Tier-0 zero-float monetary kernel
// (ADR-CAND-08, SPEC-RECON-01..03): Uint128Pico / Int128Pico amounts
// in pico-USD (1 USD = 10^6 micro-USD = 10^12 pico-USD), exact
// 192-bit MulDiv rounding (HalfEven settlement, rational CeilMicros
// pre-hold), and the SubPicoAccumulator streaming fold. All money
// arithmetic in Tanpopo executes exclusively here; no floating-point
// type appears anywhere in this package.
//
// Overflow policy (SPEC-RECON-03 three-tier bounds): raw 128-bit
// overflow, persistable-bound (MaxDecimal38Picos = 10^38 - 1)
// violations, single-call bound (MaxSingleCallPicos = 10^18), and
// row-micros-backed bound (MaxRowMicrosBackedPicos) violations all
// fail closed with ErrMonetaryBoundExceeded — the kernel-level
// sentinel for canonical error `monetary_bound_exceeded` (HTTP 422,
// catalogued in docs/teep/04-specifications). Values are stack
// allocated ({Hi, Lo uint64}); operations perform 0 heap allocations.
package fixedpoint

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strings"
)

// PicosPerMicro is the number of pico-USD in one micro-USD.
const PicosPerMicro = 1_000_000

// PicosPerUSD is the number of pico-USD in one US dollar (10^12).
const PicosPerUSD = 1_000_000_000_000

var (
	// ErrMonetaryBoundExceeded is returned when a monetary value or
	// operation result exceeds its SPEC-RECON-03 bound (or the raw
	// unsigned 128-bit range). Canonical code: monetary_bound_exceeded.
	ErrMonetaryBoundExceeded = errors.New("fixedpoint: monetary_bound_exceeded")
	// ErrInvalidPicoString is returned for non-canonical decimal input.
	ErrInvalidPicoString = errors.New("fixedpoint: invalid canonical pico string")
	// ErrZeroDenominator is returned when a rate denominator is zero.
	ErrZeroDenominator = errors.New("fixedpoint: zero unit denominator")
)

// Uint128Pico is an unsigned 128-bit monetary amount in pico-USD.
type Uint128Pico struct {
	Hi uint64
	Lo uint64
}

// Int128Pico is a signed 128-bit monetary amount in pico-USD.
// Canonical zero invariant: Mag.IsZero() implies Neg == false.
type Int128Pico struct {
	Neg bool
	Mag Uint128Pico
}

// ZeroPico is the canonical unsigned zero amount.
var ZeroPico = Uint128Pico{}

// MaxSingleCallPicos = 10^18 picos ($1,000,000.00 per-call sanity ceiling).
var MaxSingleCallPicos = Uint128Pico{Lo: 1_000_000_000_000_000_000}

// MaxRowMicrosBackedPicos = MaxInt64 * 10^6 + 999999 (~$9.223T): the
// largest pico amount whose floor-micro projection fits a signed
// 64-bit *_micros column.
var MaxRowMicrosBackedPicos = maxRowMicrosBackedPicos()

// MaxDecimal38Picos = 10^38 - 1 (38 nines): the largest amount that
// fits PostgreSQL NUMERIC(38,0) and SQLite STRICT TEXT(38) storage.
var MaxDecimal38Picos = parseDecimal38("99999999999999999999999999999999999999")

func maxRowMicrosBackedPicos() Uint128Pico {
	v, _ := FromUint64(math.MaxInt64).MulU64(PicosPerMicro)
	v, _ = v.Add(FromUint64(PicosPerMicro - 1))
	return v
}

// parseDecimalDigits folds a pre-validated all-digit string without
// any bound check (used for the MaxDecimal38Picos constant itself,
// before that variable exists).
func parseDecimalDigits(s string) Uint128Pico {
	v := ZeroPico
	for i := 0; i < len(s); i++ {
		v, _ = v.MulU64(10)
		v, _ = v.Add(FromUint64(uint64(s[i] - '0')))
	}
	return v
}

func parseDecimal38(s string) Uint128Pico {
	return parseDecimalDigits(s)
}

// FromUint64 lifts a 64-bit amount into pico units.
func FromUint64(u uint64) Uint128Pico { return Uint128Pico{Lo: u} }

// IsZero reports whether a == 0.
func (a Uint128Pico) IsZero() bool { return a.Hi == 0 && a.Lo == 0 }

// Cmp compares a and b: -1, 0, +1.
func (a Uint128Pico) Cmp(b Uint128Pico) int {
	if a.Hi != b.Hi {
		if a.Hi < b.Hi {
			return -1
		}
		return 1
	}
	if a.Lo != b.Lo {
		if a.Lo < b.Lo {
			return -1
		}
		return 1
	}
	return 0
}

// CmpUint64 compares a against a single-word bound without
// materializing the bound's high word.
func (a Uint128Pico) CmpUint64(b uint64) int {
	return a.Cmp(Uint128Pico{Lo: b})
}

// Uint64 returns the low word and whether a fits in 64 bits (Hi == 0).
func (a Uint128Pico) Uint64() (uint64, bool) {
	return a.Lo, a.Hi == 0
}

// String renders the canonical unpadded decimal string ("0" for zero).
func (a Uint128Pico) String() string {
	if a.IsZero() {
		return "0"
	}
	var chunks [5]uint64 // 128 bits < 10^39, at most five 9-digit chunks
	n := 0
	v := a
	for !v.IsZero() {
		var rem uint64
		v, rem = DivModU64(v, 1_000_000_000)
		chunks[n] = rem
		n++
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d", chunks[n-1])
	for i := n - 2; i >= 0; i-- {
		fmt.Fprintf(&sb, "%09d", chunks[i])
	}
	return sb.String()
}

// Add returns a+b, failing on raw unsigned 128-bit overflow.
func (a Uint128Pico) Add(b Uint128Pico) (Uint128Pico, error) {
	lo, carry := bits.Add64(a.Lo, b.Lo, 0)
	hi, carryOut := bits.Add64(a.Hi, b.Hi, carry)
	if carryOut != 0 { // high-word addition carried past 2^64
		return ZeroPico, fmt.Errorf("%w: addition overflows uint128", ErrMonetaryBoundExceeded)
	}
	return Uint128Pico{Hi: hi, Lo: lo}, nil
}

// AddPersistable returns a+b bounded by MaxDecimal38Picos so no
// result can ever reach storage outside NUMERIC(38,0)/TEXT(38).
func (a Uint128Pico) AddPersistable(b Uint128Pico) (Uint128Pico, error) {
	s, err := a.Add(b)
	if err != nil {
		return ZeroPico, err
	}
	if err := s.ValidatePersistable(); err != nil {
		return ZeroPico, err
	}
	return s, nil
}

// Sub returns a-b, failing when b > a (unsigned underflow).
func (a Uint128Pico) Sub(b Uint128Pico) (Uint128Pico, error) {
	if a.Cmp(b) < 0 {
		return ZeroPico, fmt.Errorf("%w: subtraction underflows uint128", ErrMonetaryBoundExceeded)
	}
	lo, borrow := bits.Sub64(a.Lo, b.Lo, 0)
	hi, _ := bits.Sub64(a.Hi, b.Hi, borrow)
	return Uint128Pico{Hi: hi, Lo: lo}, nil
}

// MulU64 returns a*m, failing on raw unsigned 128-bit overflow.
func (a Uint128Pico) MulU64(m uint64) (Uint128Pico, error) {
	words := mulU128ByU64(a, m)
	out, ok := toUint128(words)
	if !ok {
		return ZeroPico, fmt.Errorf("%w: multiplication overflows uint128", ErrMonetaryBoundExceeded)
	}
	return out, nil
}

// DivModU64 divides a by a single word in two steps (Hi first), so
// bits.Div64 never panics on quotient overflow when a.Hi >= d.
// It panics when d == 0, mirroring math/bits and math/big semantics;
// callers handling untrusted denominators must validate first
// (MulDiv* entry points return ErrZeroDenominator instead).
func DivModU64(a Uint128Pico, d uint64) (q Uint128Pico, rem uint64) {
	qHi, remHi := bits.Div64(0, a.Hi, d)
	qLo, r := bits.Div64(remHi, a.Lo, d)
	return Uint128Pico{Hi: qHi, Lo: qLo}, r
}

// ValidateSingleCall enforces the SPEC-RECON-03 Tier-B0 per-call
// sanity ceiling (MaxSingleCallPicos = 10^18).
func (a Uint128Pico) ValidateSingleCall() error {
	if a.Cmp(MaxSingleCallPicos) > 0 {
		return fmt.Errorf("%w: value %s exceeds MaxSingleCallPicos (10^18)", ErrMonetaryBoundExceeded, a.String())
	}
	return nil
}

// ValidateRowMicrosBacked enforces the Tier-B1 ceiling: amounts whose
// floor-micro projection must fit a signed 64-bit *_micros column.
func (a Uint128Pico) ValidateRowMicrosBacked() error {
	if a.Cmp(MaxRowMicrosBackedPicos) > 0 {
		return fmt.Errorf("%w: value %s exceeds MaxRowMicrosBackedPicos (~9.223T USD)", ErrMonetaryBoundExceeded, a.String())
	}
	return nil
}

// ValidatePersistable enforces the Tier-B2 ceiling
// (MaxDecimal38Picos = 10^38 - 1) for NUMERIC(38,0)/TEXT(38) storage.
func (a Uint128Pico) ValidatePersistable() error {
	if a.Cmp(MaxDecimal38Picos) > 0 {
		return fmt.Errorf("%w: value %s exceeds MaxDecimal38Picos (10^38 - 1)", ErrMonetaryBoundExceeded, a.String())
	}
	return nil
}

// ParseDecimalStr parses the canonical unpadded decimal form
// ^(0|[1-9][0-9]{0,37})$ (DOC-01 §3.3 *_pico_str wire convention).
// All-digit canonical-form values above MaxDecimal38Picos (39+
// digits) fail with ErrMonetaryBoundExceeded; malformed forms
// (non-digits, leading zeros) fail with ErrInvalidPicoString.
func ParseDecimalStr(s string) (Uint128Pico, error) {
	if s == "0" {
		return ZeroPico, nil
	}
	if len(s) == 0 {
		return ZeroPico, fmt.Errorf("%w: %q", ErrInvalidPicoString, s)
	}
	// Classification (CTV-FIN-10): malformed canonical form (non-digit
	// bytes, leading zeros) is ErrInvalidPicoString; an all-digit
	// canonical-form value above MaxDecimal38Picos (>= 10^38, i.e.
	// 39+ digits with a non-zero first digit) is
	// ErrMonetaryBoundExceeded - the frozen overflow_error identity.
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ZeroPico, fmt.Errorf("%w: %q", ErrInvalidPicoString, s)
		}
	}
	if s[0] == '0' {
		return ZeroPico, fmt.Errorf("%w: %q (leading zero)", ErrInvalidPicoString, s)
	}
	if len(s) > 38 {
		return ZeroPico, fmt.Errorf("%w: %q exceeds MaxDecimal38Picos", ErrMonetaryBoundExceeded, s)
	}
	v := ZeroPico
	for i := 0; i < len(s); i++ {
		c := s[i]
		var err error
		v, err = v.MulU64(10)
		if err != nil {
			return ZeroPico, err
		}
		v, _ = v.Add(FromUint64(uint64(c - '0')))
	}
	if v.Cmp(MaxDecimal38Picos) > 0 {
		return ZeroPico, fmt.Errorf("%w: %q exceeds MaxDecimal38Picos", ErrMonetaryBoundExceeded, s)
	}
	return v, nil
}

// FormatZeroPadded38 renders the SQLite STRICT TEXT(38) storage form:
// exactly 38 ASCII digits, zero-padded. Fails above MaxDecimal38Picos.
func (a Uint128Pico) FormatZeroPadded38() (string, error) {
	if err := a.ValidatePersistable(); err != nil {
		return "", err
	}
	s := a.String()
	if len(s) == 38 {
		return s, nil
	}
	return strings.Repeat("0", 38-len(s)) + s, nil
}

// ParseZeroPadded38 parses exactly 38 ASCII digits (storage form).
func ParseZeroPadded38(s string) (Uint128Pico, error) {
	if len(s) != 38 {
		return ZeroPico, fmt.Errorf("%w: %q (expected exactly 38 digits)", ErrInvalidPicoString, s)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ZeroPico, fmt.Errorf("%w: %q (non-digit byte)", ErrInvalidPicoString, s)
		}
	}
	trimmed := strings.TrimLeft(s, "0")
	if trimmed == "" {
		return ZeroPico, nil
	}
	return ParseDecimalStr(trimmed)
}

// SplitBigIntMicrosAndRem decomposes picos into floor micros plus
// pico remainder for signed 64-bit *_micros projections. When picos
// exceed MaxRowMicrosBackedPicos the projection overflows: it
// returns (0, picoRem, true) so callers persist NULL micros with
// micros_projection_overflowed=true (SPEC-RECON-02/03).
func SplitBigIntMicrosAndRem(p Uint128Pico) (micros int64, rem int64, overflowed bool) {
	q, r := DivModU64(p, PicosPerMicro)
	if p.Cmp(MaxRowMicrosBackedPicos) > 0 {
		return 0, int64(r), true
	}
	return int64(q.Lo), int64(r), false
}

// HalfEvenMicros returns round-half-to-even(picos / 10^6) as a
// pico-denominated micros count (display rounding only; settlement
// authority stays in exact picos).
func HalfEvenMicros(p Uint128Pico) Uint128Pico {
	q, r := DivModU64(p, PicosPerMicro)
	half := uint64(PicosPerMicro / 2)
	if r > half || (r == half && q.Lo%2 == 1) {
		q, _ = q.Add(FromUint64(1))
	}
	return q
}

// NewInt128Pico constructs a signed amount, enforcing canonical +0.
func NewInt128Pico(neg bool, mag Uint128Pico) Int128Pico {
	if mag.IsZero() {
		neg = false
	}
	return Int128Pico{Neg: neg, Mag: mag}
}

// ZeroInt128 is the canonical signed zero.
var ZeroInt128 = Int128Pico{}

// IsZero reports whether v == 0.
func (v Int128Pico) IsZero() bool { return v.Mag.IsZero() }

// Sign returns -1, 0, or +1.
func (v Int128Pico) Sign() int {
	if v.IsZero() {
		return 0
	}
	if v.Neg {
		return -1
	}
	return 1
}

// Cmp compares signed values: -1, 0, +1.
func (v Int128Pico) Cmp(o Int128Pico) int {
	if v.Sign() != o.Sign() {
		if v.Sign() < o.Sign() {
			return -1
		}
		return 1
	}
	c := v.Mag.Cmp(o.Mag)
	if v.Neg {
		return -c
	}
	return c
}

// Negated returns -v with canonical zero. (Named Negated because
// the Neg field occupies the obvious method name.)
func (v Int128Pico) Negated() Int128Pico { return NewInt128Pico(!v.Neg, v.Mag) }

// Add returns v+o with signed magnitude arithmetic.
func (v Int128Pico) Add(o Int128Pico) (Int128Pico, error) {
	if v.Neg == o.Neg {
		mag, err := v.Mag.Add(o.Mag)
		if err != nil {
			return ZeroInt128, err
		}
		return NewInt128Pico(v.Neg, mag), nil
	}
	if v.Mag.Cmp(o.Mag) >= 0 {
		mag, err := v.Mag.Sub(o.Mag)
		if err != nil {
			return ZeroInt128, err
		}
		return NewInt128Pico(v.Neg, mag), nil
	}
	mag, err := o.Mag.Sub(v.Mag)
	if err != nil {
		return ZeroInt128, err
	}
	return NewInt128Pico(o.Neg, mag), nil
}

// Sub returns v-o.
func (v Int128Pico) Sub(o Int128Pico) (Int128Pico, error) {
	return v.Add(o.Negated())
}

// String renders the canonical signed decimal ("0", "-500", "500").
func (v Int128Pico) String() string {
	if v.IsZero() {
		return "0"
	}
	if v.Neg {
		return "-" + v.Mag.String()
	}
	return v.Mag.String()
}

// ParseInt128PicoStr parses an optionally signed canonical decimal.
// "-0" and "+0" are rejected (canonical signed zero is "0"); a
// leading "+" is accepted for non-zero magnitudes. Magnitudes must
// fit MaxDecimal38Picos.
func ParseInt128PicoStr(s string) (Int128Pico, error) {
	if s == "" {
		return ZeroInt128, fmt.Errorf("%w: empty signed pico string", ErrInvalidPicoString)
	}
	neg := false
	body := s
	switch body[0] {
	case '-':
		neg = true
		body = body[1:]
	case '+':
		body = body[1:]
	}
	mag, err := ParseDecimalStr(body)
	if err != nil {
		return ZeroInt128, err
	}
	if mag.IsZero() && (neg || s[0] == '+') {
		return ZeroInt128, fmt.Errorf("%w: %q (signed zero is not canonical)", ErrInvalidPicoString, s)
	}
	return NewInt128Pico(neg, mag), nil
}
