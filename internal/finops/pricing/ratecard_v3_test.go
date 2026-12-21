// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package pricing

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

func mustPico(t *testing.T, s string) fixedpoint.Uint128Pico {
	t.Helper()
	v, err := ParsePicoStr(s)
	if err != nil {
		t.Fatalf("ParsePicoStr(%q): %v", s, err)
	}
	return v
}

// AC-017-01: $0.0875 per 1M cached input round-trips exactly.
func TestRateCardV3USDPer1MRoundTripAC01701(t *testing.T) {
	picos, err := ParseUSDDecimalToPicos("0.0875")
	if err != nil {
		t.Fatalf("ParseUSDDecimalToPicos: %v", err)
	}
	if got := picos.String(); got != "87500000000" {
		t.Fatalf("0.0875 USD in picos = %s, want 87500000000", got)
	}
	if got := FormatPicosToUSDDecimal(picos); got != "0.0875" {
		t.Fatalf("format = %s, want 0.0875", got)
	}
	tier := RateTierV3{UnitKind: UnitCacheRead5M, ServiceTier: TierStandard, RatePicos: picos, Denominator: 1_000_000}
	cost, err := TierCostPicos(tier, 1_000_000)
	if err != nil || cost.Cmp(picos) != 0 {
		t.Fatalf("cost of 1M cached tokens = %s err=%v, want %s", cost.String(), err, picos.String())
	}
	dual, err := FormatPicosPer1MUSD(picos, 1_000_000)
	if err != nil || dual != "0.0875" {
		t.Fatalf("dual-unit = %q err=%v, want 0.0875", dual, err)
	}
	// Per-token conversion stays exact for the canonical $3.00/1M example.
	perToken, err := ParseUSDDecimalToPicos("3")
	if err != nil {
		t.Fatalf("parse 3: %v", err)
	}
	if got := FormatPicosToUSDDecimal(perToken); got != "3" {
		t.Fatalf("format 3 USD = %s", got)
	}
}

// AC-017-03: scientific notation, negatives, and malformed decimals
// are rejected; scientific forms classify distinctly.
func TestRateCardV3DecimalRejectionsAC01703(t *testing.T) {
	for _, s := range []string{"1.4000000000000001e-7", "-0.50", "1e-6", "01.5", "1.", ".5", "", "1.1234567890123", "abc", "1,000"} {
		if _, err := ParseUSDDecimalToPicos(s); !errors.Is(err, ErrInvalidRateCard) {
			t.Fatalf("ParseUSDDecimalToPicos(%q) err=%v, want invalid_rate_card", s, err)
		}
	}
	_, sciErr := ParseUSDDecimalToPicos("1e-6")
	if !errors.Is(sciErr, ErrScientificNotation) {
		t.Fatalf("scientific err = %v, want scientific_notation_forbidden", sciErr)
	}
	for _, s := range []string{"1e-6", "-5", "007", "1.5", ""} {
		if _, err := ParsePicoStr(s); !errors.Is(err, ErrInvalidRateCard) {
			t.Fatalf("ParsePicoStr(%q) err=%v, want invalid_rate_card", s, err)
		}
	}
	if _, err := ParsePicoStrRaw([]byte("1e-6")); !errors.Is(err, ErrScientificNotation) {
		t.Fatalf("raw sci err = %v, want scientific_notation_forbidden", err)
	}
	if _, err := ParsePicoStrRaw([]byte("123")); !errors.Is(err, ErrInvalidRateCard) {
		t.Fatalf("raw numeric err = %v, want invalid_rate_card", err)
	}
}

func TestRateCardV3TierValidation(t *testing.T) {
	good := RateTierV3{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "3000000000000"), Denominator: 1_000_000}
	if err := ValidateRateTiers([]RateTierV3{good}, PostureNone); err != nil {
		t.Fatalf("valid tiers rejected: %v", err)
	}
	cases := []struct {
		name    string
		tiers   []RateTierV3
		posture ZeroCostPosture
	}{
		{"empty", nil, PostureNone},
		{"bad unit", []RateTierV3{{UnitKind: "NOPE", ServiceTier: TierStandard, RatePicos: mustPico(t, "1"), Denominator: 1}}, PostureNone},
		{"bad tier", []RateTierV3{{UnitKind: UnitInputToken, ServiceTier: "NOPE", RatePicos: mustPico(t, "1"), Denominator: 1}}, PostureNone},
		{"bad denom", []RateTierV3{{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "1"), Denominator: 100}}, PostureNone},
		{"zero none", []RateTierV3{{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: fixedpoint.ZeroPico, Denominator: 1_000_000}}, PostureNone},
		{"duplicate", []RateTierV3{good, good}, PostureNone},
	}
	for _, tc := range cases {
		if err := ValidateRateTiers(tc.tiers, tc.posture); !errors.Is(err, ErrInvalidRateCard) {
			t.Fatalf("%s: err=%v, want invalid_rate_card", tc.name, err)
		}
	}
	// Overlapping inclusive brackets fail; adjacent cliffs pass.
	max200k := int64(200_000)
	lo := RateTierV3{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "100"), Denominator: 1_000_000, MaxContextTokens: &max200k}
	hiOverlap := RateTierV3{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "200"), Denominator: 1_000_000, MinContextTokens: 200_000}
	if err := ValidateRateTiers([]RateTierV3{lo, hiOverlap}, PostureNone); !errors.Is(err, ErrInvalidRateCard) {
		t.Fatalf("overlap err=%v, want invalid_rate_card", err)
	}
	hiAdjacent := hiOverlap
	hiAdjacent.MinContextTokens = 200_001
	if err := ValidateRateTiers([]RateTierV3{lo, hiAdjacent}, PostureNone); err != nil {
		t.Fatalf("adjacent cliffs rejected: %v", err)
	}
	// Attested all-zero passes.
	zero := RateTierV3{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: fixedpoint.ZeroPico, Denominator: 1_000_000}
	if err := ValidateRateTiers([]RateTierV3{zero}, PostureSelfHostedZero); err != nil {
		t.Fatalf("attested zero rejected: %v", err)
	}
}

// AC-017-02 pricing limbs: unpriced fails closed; attested zero
// settles at zero; missing modality fails closed.
func TestRateCardV3CostFailClosedAC01702(t *testing.T) {
	usage := []TierUsage{{UnitKind: UnitInputToken, ServiceTier: TierStandard, Units: 1000}}
	zeroTier := []RateTierV3{{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: fixedpoint.ZeroPico, Denominator: 1_000_000}}
	if _, err := CostForVersion(zeroTier, PostureNone, usage); !errors.Is(err, ErrModelPricingUnconfigured) {
		t.Fatalf("unpriced cost err=%v, want model_pricing_unconfigured", err)
	}
	got, err := CostForVersion(zeroTier, PostureCommercialZero, usage)
	if err != nil || !got.IsZero() {
		t.Fatalf("attested zero cost = %s err=%v, want 0", got.String(), err)
	}
	missing := []TierUsage{{UnitKind: UnitAudioInMs, ServiceTier: TierStandard, Units: 1000}}
	priced := []RateTierV3{{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "1000"), Denominator: 1_000_000}}
	if _, err := CostForVersion(priced, PostureNone, missing); !errors.Is(err, ErrModalityRateMissing) {
		t.Fatalf("missing modality err=%v, want modality_rate_missing", err)
	}
	// Context cliff selection at the inclusive boundary.
	max200k := int64(200_000)
	tiers := []RateTierV3{
		{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "100"), Denominator: 1, MaxContextTokens: &max200k},
		{UnitKind: UnitInputToken, ServiceTier: TierStandard, RatePicos: mustPico(t, "200"), Denominator: 1, MinContextTokens: 200_001},
	}
	at, err := SelectTier(tiers, UnitInputToken, TierStandard, 200_000)
	if err != nil || at.RatePicos.String() != "100" {
		t.Fatalf("at cliff = %+v err=%v", at, err)
	}
	above, err := SelectTier(tiers, UnitInputToken, TierStandard, 200_001)
	if err != nil || above.RatePicos.String() != "200" {
		t.Fatalf("above cliff = %+v err=%v", above, err)
	}
}

// BRULE-007 swing measurement: exactly 25% does not exceed; 25%+
// does; zero flips need attestation.
func TestRateCardV3SwingBps(t *testing.T) {
	active := mustPico(t, "10000")
	cases := []struct {
		candidate string
		wantBps   int64
		wantEx    bool
	}{
		{"10000", 0, false},
		{"12500", 2500, false},
		{"12501", 2501, true},
		{"7500", 2500, false},
		{"7499", 2501, true},
		{"5000", 5000, true},
		{"20000", 10000, true},
	}
	for _, tc := range cases {
		bps, ex := SwingBps(active, mustPico(t, tc.candidate), DefaultQuarantineThresholdBps)
		if bps != tc.wantBps || ex != tc.wantEx {
			t.Fatalf("swing(%s) = %d/%v, want %d/%v", tc.candidate, bps, ex, tc.wantBps, tc.wantEx)
		}
	}
	if !IsZeroFlip(active, fixedpoint.ZeroPico, PostureNone) {
		t.Fatal("zero flip without attestation not detected")
	}
	if IsZeroFlip(active, fixedpoint.ZeroPico, PostureCommercialZero) {
		t.Fatal("attested commercial zero flagged as flip")
	}
	if IsZeroFlip(fixedpoint.ZeroPico, mustPico(t, "5"), PostureNone) {
		t.Fatal("zero-to-positive flagged as flip")
	}
}

func TestRateCardV3JSONRoundTrip(t *testing.T) {
	tier := RateTierV3{UnitKind: UnitInputToken, ServiceTier: TierBatch, RatePicos: mustPico(t, "87500000000"), Denominator: 1_000_000}
	raw, err := tier.MarshalJSON()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back RateTierV3
	if err := back.UnmarshalJSON(raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.RatePicos.Cmp(tier.RatePicos) != 0 || back.UnitKind != tier.UnitKind || back.ServiceTier != tier.ServiceTier {
		t.Fatalf("round trip mismatch: %+v vs %+v", back, tier)
	}
	var bad RateTierV3
	if err := bad.UnmarshalJSON([]byte(`{"unit_kind":"INPUT_TOKEN","service_tier":"STANDARD","rate_pico_str":1e-6,"unit_denominator":1000000}`)); !errors.Is(err, ErrScientificNotation) {
		t.Fatalf("sci tier err=%v, want scientific_notation_forbidden", err)
	}
}

// SA F1 / CR C1: swing compares per-unit prices; denominator-only
// changes must not bypass (or falsely trigger) the gate.
func TestRateCardV3SwingPerUnitDenominators(t *testing.T) {
	cases := []struct {
		name      string
		active    string
		activeDen uint64
		candidate string
		candDen   uint64
		wantEx    bool
	}{
		{"unit price divided by 1e6", "10000", 1, "10000", 1_000_000, true},
		{"unit price multiplied by 1e6", "10000", 1_000_000, "10000", 1, true},
		{"equivalent per-unit rates", "10000", 1_000_000, "10", 1000, false},
		{"equivalent reversed", "10", 1000, "10000", 1_000_000, false},
		{"exact 25 percent per-unit", "10000", 1000, "12500", 1000, false},
		{"25 percent plus epsilon per-unit", "10000", 1000, "12501", 1000, true},
		{"cross-denom exact 25 percent", "10000", 1_000_000, "12500", 1_000_000, false},
		{"zero to positive via denom", "0", 1, "5", 1000, true},
		{"zero to zero via denom", "0", 1, "0", 1000, false},
	}
	for _, tc := range cases {
		bps, ex := SwingBpsPerUnit(mustPico(t, tc.active), tc.activeDen, mustPico(t, tc.candidate), tc.candDen, DefaultQuarantineThresholdBps)
		if ex != tc.wantEx {
			t.Fatalf("%s: exceeded=%v bps=%d, want %v", tc.name, ex, bps, tc.wantEx)
		}
	}
	// Equivalent rates measure exactly 0 bps.
	if bps, _ := SwingBpsPerUnit(mustPico(t, "10000"), 1_000_000, mustPico(t, "10"), 1000, DefaultQuarantineThresholdBps); bps != 0 {
		t.Fatalf("equivalent bps=%d, want 0", bps)
	}
	// Overbilling flip caps at MaxSwingBps (PG INTEGER bound).
	if bps, ex := SwingBpsPerUnit(mustPico(t, "10000"), 1_000_000, mustPico(t, "10000"), 1, DefaultQuarantineThresholdBps); !ex || bps != MaxSwingBps {
		t.Fatalf("1e6x flip bps=%d ex=%v, want capped exceeded", bps, ex)
	}
}
