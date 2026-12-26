// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package pricing_test

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

func picoStr(t *testing.T, s string) fixedpoint.Uint128Pico {
	t.Helper()
	p, err := fixedpoint.ParseDecimalStr(s)
	if err != nil {
		t.Fatalf("ParseDecimalStr(%q): %v", s, err)
	}
	return p
}

func wholeMicros(t *testing.T, p fixedpoint.Uint128Pico) int64 {
	t.Helper()
	m, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed || rem != 0 {
		t.Fatalf("not whole micros: rem=%d overflowed=%v", rem, overflowed)
	}
	return m
}

// TestAC04001Priority1HCacheWriteExactBracket proves AC-040-01: a 240k-token
// priority request with 1h cache write settles the exact conditional
// (service-tier x context-cliff x TTL) bracket.
func TestAC04001Priority1HCacheWriteExactBracket(t *testing.T) {
	// Rates per 1M units in picos: $3.00 input, $6.00 output,
	// $3.75 cache-write-1h (1.25x of $3.00), all priority tier at >=200k cliff.
	tier := func(unit pricing.UnitKind, rateUSD string, minCtx int64) pricing.RateTierV3 {
		var maxCtx *int64
		return pricing.RateTierV3{
			UnitKind: unit, ServiceTier: pricing.TierPriority,
			RatePicos:        picoStr(t, usdToPicoStr(t, rateUSD)),
			Denominator:      1_000_000,
			MinContextTokens: minCtx, MaxContextTokens: maxCtx,
		}
	}
	tiers := []pricing.RateTierV3{
		tier(pricing.UnitInputToken, "3.00", 200_000),
		tier(pricing.UnitOutputToken, "6.00", 200_000),
		tier(pricing.UnitCacheWrite1H, "3.75", 200_000),
		tier(pricing.UnitInputToken, "3.00", 0), // lower cliff, same rate
	}
	// Lower-cliff input tier must not shadow the 240k cliff selection.
	cost, err := pricing.EvaluateConditionalCost(tiers, pricing.PostureNone, pricing.ConditionalCostRequest{
		ServiceTier:      pricing.TierPriority,
		ContextTokens:    240_000,
		InputTokens:      240_000,
		OutputTokens:     1_000,
		CacheWriteTokens: 240_000,
		CacheWriteTTL:    pricing.CacheWriteTTL1H,
	})
	if err != nil {
		t.Fatalf("EvaluateConditionalCost: %v", err)
	}
	// input: 240k * $3/1M = $0.72 = 720,000 micros
	// output: 1k * $6/1M = $0.006 = 6,000 micros
	// cache write 1h: 240k * $3.75/1M = $0.90 = 900,000 micros
	if got := wholeMicros(t, cost.TotalPicos); got != 1_626_000 {
		t.Fatalf("total micros = %d, want 1626000", got)
	}
	foundWrite := false
	for _, line := range cost.Lines {
		if line.UnitKind == pricing.UnitCacheWrite1H {
			foundWrite = true
			if line.ContextMin != 200_000 {
				t.Fatalf("cache write bracket min = %d, want 200000 cliff", line.ContextMin)
			}
		}
	}
	if !foundWrite {
		t.Fatalf("no CACHE_WRITE_1H line in %+v", cost.Lines)
	}
}

func usdToPicoStr(t *testing.T, usd string) string {
	t.Helper()
	// Only whole-dollar .00 /.75 style fixtures used here: parse via picos.
	p, err := pricing.ParseUSDDecimalToPicos(usd)
	if err != nil {
		t.Fatalf("ParseUSDDecimalToPicos(%q): %v", usd, err)
	}
	return p.String()
}

// TestAC04002GPUAmortization proves AC-040-02: $20.00/h pool at 75%/25%
// allocates exactly 15,000,000 and 5,000,000 micro-USD.
func TestAC04002GPUAmortization(t *testing.T) {
	pool := picoStr(t, usdToPicoStr(t, "20.00"))
	shares, err := pricing.AllocateGPUAmortization(pool, []int64{7500, 2500})
	if err != nil {
		t.Fatalf("AllocateGPUAmortization: %v", err)
	}
	if len(shares) != 2 {
		t.Fatalf("shares = %d, want 2", len(shares))
	}
	if got := wholeMicros(t, shares[0]); got != 15_000_000 {
		t.Fatalf("75%% share = %d micros, want 15000000", got)
	}
	if got := wholeMicros(t, shares[1]); got != 5_000_000 {
		t.Fatalf("25%% share = %d micros, want 5000000", got)
	}
	sum, err := shares[0].Add(shares[1])
	if err != nil {
		t.Fatalf("sum: %v", err)
	}
	if sum.Cmp(pool) != 0 {
		t.Fatalf("allocation sum != pool")
	}
	// Weights must sum to 10000.
	if _, err := pricing.AllocateGPUAmortization(pool, []int64{5000, 4000}); err == nil {
		t.Fatalf("weights summing to 9000 must fail")
	}
}

// TestAC04003OverlappingTiers proves AC-040-03: [0..200k] + [150k..400k]
// brackets fail with overlapping_pricing_tiers (422).
func TestAC04003OverlappingTiers(t *testing.T) {
	max1 := int64(200_000)
	tiers := []pricing.RateTierV3{
		{UnitKind: pricing.UnitInputToken, ServiceTier: pricing.TierStandard,
			RatePicos: picoStr(t, "3000000000000"), Denominator: 1_000_000,
			MinContextTokens: 0, MaxContextTokens: &max1},
		{UnitKind: pricing.UnitInputToken, ServiceTier: pricing.TierStandard,
			RatePicos: picoStr(t, "4000000000000"), Denominator: 1_000_000,
			MinContextTokens: 150_000},
	}
	err := pricing.ValidateConditionalTiers(tiers, pricing.PostureNone)
	if !errors.Is(err, pricing.ErrOverlappingPricingTiers) {
		t.Fatalf("overlap err = %v, want overlapping_pricing_tiers", err)
	}
	// Adjacent (non-overlapping) brackets validate clean.
	max2 := int64(199_999)
	tiers[1].MinContextTokens = 200_000
	tiers[0].MaxContextTokens = &max2
	if err := pricing.ValidateConditionalTiers(tiers, pricing.PostureNone); err != nil {
		t.Fatalf("adjacent brackets must validate: %v", err)
	}
}

// TestConservativeUpperCliffHold proves BR-040-02: the Phase-1 hold prices
// at the upper context cliff and never rounds a positive estimate to zero.
func TestConservativeUpperCliffHold(t *testing.T) {
	max1 := int64(199_999)
	tiers := []pricing.RateTierV3{
		{UnitKind: pricing.UnitInputToken, ServiceTier: pricing.TierStandard,
			RatePicos: picoStr(t, "1000000000000"), Denominator: 1_000_000,
			MinContextTokens: 0, MaxContextTokens: &max1},
		{UnitKind: pricing.UnitInputToken, ServiceTier: pricing.TierStandard,
			RatePicos: picoStr(t, "2000000000000"), Denominator: 1_000_000,
			MinContextTokens: 200_000},
	}
	req := pricing.ConditionalCostRequest{
		ServiceTier: pricing.TierStandard, ContextTokens: 10,
		InputTokens: 1_000_000,
	}
	hold, err := pricing.ConservativeHoldMicros(tiers, pricing.PostureNone, req, 250_000)
	if err != nil {
		t.Fatalf("ConservativeHoldMicros: %v", err)
	}
	// Upper cliff $2.00/1M * 1M tokens = 2,000,000 micros.
	if hold != 2_000_000 {
		t.Fatalf("upper-cliff hold = %d, want 2000000", hold)
	}
	// Sub-micro positive estimate still holds >= 1 micro (BRULE-019).
	tiny := req
	tiny.InputTokens = 1
	holdTiny, err := pricing.ConservativeHoldMicros(tiers, pricing.PostureNone, tiny, 250_000)
	if err != nil {
		t.Fatalf("tiny hold: %v", err)
	}
	if holdTiny < 1 {
		t.Fatalf("tiny positive estimate must hold >= 1 micro, got %d", holdTiny)
	}
}
