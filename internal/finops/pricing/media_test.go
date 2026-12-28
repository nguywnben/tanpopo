// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package pricing

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

func pico(u uint64) fixedpoint.Uint128Pico { return fixedpoint.FromUint64(u) }

func stdTier(unit UnitKind, rate uint64, denom uint64) RateTierV3 {
	return RateTierV3{UnitKind: unit, ServiceTier: TierStandard, RatePicos: pico(rate), Denominator: denom}
}

func TestMediaImageCostCountPlusPixels(t *testing.T) {
	tiers := []RateTierV3{
		stdTier(UnitImageCount, 40_000_000, 1),        // 40_000 micro per image
		stdTier(UnitImageMPx, 4_000_000, 1_000_000),   // 4 micro per megapixel
		stdTier(UnitInputToken, 1_000_000, 1_000_000), // posture helper tier
	}
	// 2 images: 2*40_000_000 = 80_000_000 picos.
	// 1024*1024 px *2 = 2_097_152 px at 4_000_000/1e6 = 4 picos/px -> 8_388_608.
	got, err := ImageCostPicos(tiers, PostureNone, 2, 2_097_152)
	if err != nil {
		t.Fatal(err)
	}
	want := pico(80_000_000 + 8_388_608)
	if got.Cmp(want) != 0 {
		t.Fatalf("ImageCostPicos = %s, want %s", got, want)
	}
}

func TestMediaVideoTTSMAudioCosts(t *testing.T) {
	tiers := []RateTierV3{
		stdTier(UnitVideoMs, 100_000, 1_000),      // 100 micro per second
		stdTier(UnitTTSChar, 15, 1),               // 15 picos per char
		stdTier(UnitAudioInMs, 6_000_000, 60_000), // 100 micro per minute
	}
	video, err := VideoCostPicos(tiers, PostureNone, 8_000)
	if err != nil {
		t.Fatal(err)
	}
	if video.Cmp(pico(800_000)) != 0 {
		t.Fatalf("video 8s = %s, want 800000", video)
	}
	tts, err := TTSCostPicos(tiers, PostureNone, 2_400)
	if err != nil {
		t.Fatal(err)
	}
	if tts.Cmp(pico(36_000)) != 0 {
		t.Fatalf("tts 2400 chars = %s, want 36000", tts)
	}
	audio, err := AudioInCostPicos(tiers, PostureNone, 900_000)
	if err != nil {
		t.Fatal(err)
	}
	// 900_000 ms * 6_000_000 / 60_000 = 90_000_000 picos.
	if audio.Cmp(pico(90_000_000)) != 0 {
		t.Fatalf("audio 900s = %s, want 90000000", audio)
	}
}

func TestMediaOCRFormulaDistinctRates(t *testing.T) {
	base := stdTier(UnitOCRPage, 1_500_000, 1)  // 1.5 micro/page... (picos)
	ann := stdTier(UnitOCRPage, 500_000, 1)     // 0.5 micro/page
	got, err := OCRCostPicos(base, ann, 12, 12) // AC-129-01: 12 * (base+ann)
	if err != nil {
		t.Fatal(err)
	}
	want := pico(12 * (1_500_000 + 500_000))
	if got.Cmp(want) != 0 {
		t.Fatalf("OCR 12p annotated = %s, want %s", got, want)
	}
	got, err = OCRCostPicos(base, ann, 12, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cmp(pico(18_000_000)) != 0 {
		t.Fatalf("OCR 12p plain = %s, want 18000000", got)
	}
	if _, err := OCRCostPicos(base, ann, 12, 13); err == nil {
		t.Fatal("annotated > pages must fail")
	}
}

func TestMediaHoldCeilFloorAndFailClosed(t *testing.T) {
	tiers := []RateTierV3{
		stdTier(UnitVideoMs, 100_000, 1_000),
	}
	// 8s hold: ceil to micros per dimension, then picos = micros * 1e6.
	hold, err := MediaHoldPicos(tiers, PostureNone, []TierUsage{
		{UnitKind: UnitVideoMs, ServiceTier: TierStandard, ContextTokens: 8_000, Units: 8_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hold.IsZero() {
		t.Fatal("hold must be positive for positively priced units")
	}
	// Unpriced fails closed.
	if _, err := MediaHoldPicos([]RateTierV3{stdTier(UnitVideoMs, 0, 1_000)}, PostureNone, []TierUsage{
		{UnitKind: UnitVideoMs, ServiceTier: TierStandard, Units: 8_000},
	}); !errors.Is(err, ErrModelPricingUnconfigured) {
		t.Fatalf("unpriced hold err = %v, want ErrModelPricingUnconfigured", err)
	}
	// Zero-cost attested holds exactly zero.
	zhold, err := MediaHoldPicos([]RateTierV3{stdTier(UnitVideoMs, 0, 1_000)}, PostureSelfHostedZero, []TierUsage{
		{UnitKind: UnitVideoMs, ServiceTier: TierStandard, Units: 8_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !zhold.IsZero() {
		t.Fatalf("zero-cost hold = %s, want 0", zhold)
	}
	// Missing tier fails closed.
	if _, err := MediaHoldPicos(tiers, PostureNone, []TierUsage{
		{UnitKind: UnitOCRPage, ServiceTier: TierStandard, Units: 3},
	}); !errors.Is(err, ErrModalityRateMissing) {
		t.Fatalf("missing tier err = %v, want ErrModalityRateMissing", err)
	}
}

func TestMediaMissingTierFailsClosed(t *testing.T) {
	tiers := []RateTierV3{stdTier(UnitInputToken, 1_000_000, 1_000_000)}
	if _, err := VideoCostPicos(tiers, PostureNone, 1_000); !errors.Is(err, ErrModalityRateMissing) {
		t.Fatalf("err = %v, want ErrModalityRateMissing", err)
	}
}
