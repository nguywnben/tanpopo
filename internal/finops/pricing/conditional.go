// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package pricing

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// TP-IMP-0071 (FEAT-040, BR-040-01..03, AC-040-01..03): conditional
// multi-tier pricing evaluation — context cliffs (brackets), 5m/1h cache
// write TTL routing, service tiers (standard/priority/flex/batch), the
// conservative upper-cliff Phase-1 reservation, and hourly GPU/PTU pool
// amortization. All arithmetic is exact integer pico-USD (zero floats).

// ErrOverlappingPricingTiers is the FEAT-040 canonical overlap rejection
// (HTTP 422 overlapping_pricing_tiers, AC-040-03).
var ErrOverlappingPricingTiers = errors.New("422 overlapping_pricing_tiers")

// CacheWriteTTLMode selects the conditional cache-write meter.
type CacheWriteTTLMode string

const (
	// CacheWriteTTL5M is the AUTO_5M_DEFAULT 5-minute cache write bracket.
	CacheWriteTTL5M CacheWriteTTLMode = "5M"
	// CacheWriteTTL1H is the EXTENDED_1H_OPT_IN 1-hour cache write bracket.
	CacheWriteTTL1H CacheWriteTTLMode = "1H"
)

// CacheWriteUnitKind routes cache-write units to the conditional meter for
// the requested TTL mode. Empty mode defaults to the 5m bracket.
func CacheWriteUnitKind(mode CacheWriteTTLMode) (UnitKind, error) {
	switch mode {
	case "", CacheWriteTTL5M:
		return UnitCacheWrite5M, nil
	case CacheWriteTTL1H:
		return UnitCacheWrite1H, nil
	default:
		return "", fmt.Errorf("%w: invalid cache_write_ttl %q", ErrInvalidRateCard, mode)
	}
}

// OverlappingPair names two tiers whose context brackets intersect.
type OverlappingPair struct {
	UnitKind    UnitKind
	ServiceTier ServiceTier
	FirstMin    int64
	SecondMin   int64
}

// FindOverlappingTiers returns every same-(unit, service) bracket pair that
// intersects (AC-040-03: [0..200k] + [150k..400k]).
func FindOverlappingTiers(tiers []RateTierV3) []OverlappingPair {
	var out []OverlappingPair
	for i := 0; i < len(tiers); i++ {
		for j := i + 1; j < len(tiers); j++ {
			a, b := tiers[i], tiers[j]
			if a.UnitKind != b.UnitKind || a.ServiceTier != b.ServiceTier {
				continue
			}
			if a.MinContextTokens <= b.BracketMax() && b.MinContextTokens <= a.BracketMax() {
				out = append(out, OverlappingPair{
					UnitKind: a.UnitKind, ServiceTier: a.ServiceTier,
					FirstMin: a.MinContextTokens, SecondMin: b.MinContextTokens,
				})
			}
		}
	}
	return out
}

// ValidateConditionalTiers runs the v3 tier validation and reports bracket
// overlaps with the canonical overlapping_pricing_tiers sentinel.
func ValidateConditionalTiers(tiers []RateTierV3, posture ZeroCostPosture) error {
	if pairs := FindOverlappingTiers(tiers); len(pairs) > 0 {
		p := pairs[0]
		return fmt.Errorf("%w: %s/%s brackets starting at %d and %d intersect", ErrOverlappingPricingTiers, p.UnitKind, p.ServiceTier, p.FirstMin, p.SecondMin)
	}
	return ValidateRateTiers(tiers, posture)
}

// ConditionalCostRequest is one FEAT-040 conditional evaluation.
type ConditionalCostRequest struct {
	ServiceTier      ServiceTier
	ContextTokens    int64
	InputTokens      uint64
	OutputTokens     uint64
	CacheReadTokens  uint64
	CacheRead1H      bool // route cache reads to the 1h meter when true
	CacheWriteTokens uint64
	CacheWriteTTL    CacheWriteTTLMode
	ReasoningTokens  uint64
}

// ConditionalCostLine is one metered dimension of a conditional evaluation.
type ConditionalCostLine struct {
	UnitKind   UnitKind
	Units      uint64
	RatePicos  fixedpoint.Uint128Pico
	CostPicos  fixedpoint.Uint128Pico
	ContextMin int64
}

// ConditionalCost is the exact zero-float evaluation result.
type ConditionalCost struct {
	Lines      []ConditionalCostLine
	TotalPicos fixedpoint.Uint128Pico
}

func (r ConditionalCostRequest) usageLines() ([]TierUsage, error) {
	writeUnit, err := CacheWriteUnitKind(r.CacheWriteTTL)
	if err != nil {
		return nil, err
	}
	readUnit := UnitCacheRead5M
	if r.CacheRead1H {
		readUnit = UnitCacheRead1H
	}
	var usage []TierUsage
	add := func(unit UnitKind, units uint64) {
		if units > 0 {
			usage = append(usage, TierUsage{UnitKind: unit, ServiceTier: r.ServiceTier, ContextTokens: r.ContextTokens, Units: units})
		}
	}
	add(UnitInputToken, r.InputTokens)
	add(UnitOutputToken, r.OutputTokens)
	add(readUnit, r.CacheReadTokens)
	add(writeUnit, r.CacheWriteTokens)
	add(UnitReasoningToken, r.ReasoningTokens)
	return usage, nil
}

// EvaluateConditionalCost settles a conditional request against the tier
// set at its exact (service tier, context cliff, cache TTL) bracket.
// Unpriced versions fail closed per BRULE-007 (CostForVersion semantics).
func EvaluateConditionalCost(tiers []RateTierV3, posture ZeroCostPosture, req ConditionalCostRequest) (*ConditionalCost, error) {
	if !ValidServiceTier(req.ServiceTier) {
		return nil, fmt.Errorf("%w: invalid service_tier %q", ErrInvalidRateCard, req.ServiceTier)
	}
	if req.ContextTokens < 0 {
		return nil, fmt.Errorf("%w: context tokens cannot be negative", ErrInvalidRateCard)
	}
	if IsUnpriced(tiers, posture) {
		return nil, ErrModelPricingUnconfigured
	}
	usage, err := req.usageLines()
	if err != nil {
		return nil, err
	}
	if IsZeroCostAttested(tiers, posture) {
		return &ConditionalCost{}, nil
	}
	out := &ConditionalCost{}
	for _, u := range usage {
		tier, sErr := SelectTier(tiers, u.UnitKind, u.ServiceTier, u.ContextTokens)
		if sErr != nil {
			return nil, sErr
		}
		cost, cErr := TierCostPicos(tier, u.Units)
		if cErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidRateCard, cErr)
		}
		out.Lines = append(out.Lines, ConditionalCostLine{
			UnitKind: u.UnitKind, Units: u.Units, RatePicos: tier.RatePicos,
			CostPicos: cost, ContextMin: tier.MinContextTokens,
		})
		out.TotalPicos, cErr = out.TotalPicos.Add(cost)
		if cErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidRateCard, cErr)
		}
	}
	if err := out.TotalPicos.ValidatePersistable(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	return out, nil
}

// ConservativeHoldMicros computes the BR-040-02 Phase-1 reservation: every
// dimension is priced at the UPPER context cliff (contextTokensCeiling),
// ceiling-rounded per dimension (BRULE-019: any positive estimate holds at
// least 1 micro). Returns micro-USD fitting the int64 ledger.
func ConservativeHoldMicros(tiers []RateTierV3, posture ZeroCostPosture, req ConditionalCostRequest, contextTokensCeiling int64) (int64, error) {
	if contextTokensCeiling < req.ContextTokens {
		return 0, fmt.Errorf("%w: context ceiling below estimate", ErrInvalidRateCard)
	}
	if IsUnpriced(tiers, posture) {
		return 0, ErrModelPricingUnconfigured
	}
	atCeiling := req
	atCeiling.ContextTokens = contextTokensCeiling
	usage, err := atCeiling.usageLines()
	if err != nil {
		return 0, err
	}
	if IsZeroCostAttested(tiers, posture) {
		return 0, nil
	}
	var total uint64
	for _, u := range usage {
		tier, sErr := SelectTier(tiers, u.UnitKind, u.ServiceTier, u.ContextTokens)
		if sErr != nil {
			return 0, sErr
		}
		micros, cErr := fixedpoint.MulDivCeilMicros(tier.RatePicos, u.Units, tier.Denominator)
		if cErr != nil {
			return 0, fmt.Errorf("%w: %w", ErrInvalidRateCard, cErr)
		}
		total += micros
		if total > math.MaxInt64 {
			return 0, fixedpoint.ErrMonetaryBoundExceeded
		}
	}
	return int64(total), nil
}

// AllocateGPUAmortization splits an hourly GPU/PTU pool across consumers by
// basis-point weights summing to exactly 10000. Largest-remainder rounding
// keeps the allocation sum exactly equal to the pool (AC-040-02: $20.00/h at
// 75%/25% = 15,000,000 / 5,000,000 micro-USD).
func AllocateGPUAmortization(poolPicos fixedpoint.Uint128Pico, weightsBps []int64) ([]fixedpoint.Uint128Pico, error) {
	if len(weightsBps) == 0 {
		return nil, fmt.Errorf("%w: at least one amortization weight is required", ErrInvalidRateCard)
	}
	var sum int64
	for _, w := range weightsBps {
		if w < 0 {
			return nil, fmt.Errorf("%w: amortization weights cannot be negative", ErrInvalidRateCard)
		}
		sum += w
		if sum > 10000 {
			return nil, fmt.Errorf("%w: amortization weights exceed 10000 bps", ErrInvalidRateCard)
		}
	}
	if sum != 10000 {
		return nil, fmt.Errorf("%w: amortization weights must sum to 10000 bps, got %d", ErrInvalidRateCard, sum)
	}
	pool := picoToBig(poolPicos)
	shares := make([]*big.Int, len(weightsBps))
	remainders := make([]*big.Int, len(weightsBps))
	allocated := new(big.Int)
	denom := big.NewInt(10000)
	for i, w := range weightsBps {
		num := new(big.Int).Mul(pool, big.NewInt(w))
		q := new(big.Int)
		r := new(big.Int)
		q.QuoRem(num, denom, r)
		shares[i] = q
		remainders[i] = r
		allocated.Add(allocated, q)
	}
	leftover := new(big.Int).Sub(pool, allocated)
	// Largest remainder first; deterministic index order breaks ties.
	order := make([]int, len(weightsBps))
	for i := range order {
		order[i] = i
	}
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			if remainders[order[j]].Cmp(remainders[order[i]]) > 0 {
				order[i], order[j] = order[j], order[i]
			}
		}
	}
	one := big.NewInt(1)
	for _, idx := range order {
		if leftover.Sign() <= 0 {
			break
		}
		shares[idx].Add(shares[idx], one)
		leftover.Sub(leftover, one)
	}
	out := make([]fixedpoint.Uint128Pico, len(weightsBps))
	for i, share := range shares {
		p, err := fixedpoint.ParseDecimalStr(share.String())
		if err != nil {
			return nil, fmt.Errorf("%w: amortization share out of range", ErrInvalidRateCard)
		}
		out[i] = p
	}
	return out, nil
}
