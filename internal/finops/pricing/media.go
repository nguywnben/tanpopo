// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package pricing

import (
	"fmt"
	"math"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

// TP-IMP-0083 / FEAT-128+129 multimodal media composition over the
// rate-card v3 meters (ADR-CAND-08): image count + megapixels,
// video milliseconds, TTS UTF-8 characters, audio input millis, and
// OCR pages. All arithmetic is integer Uint128Pico (HalfEven exact
// settlement, ceiling-micro holds); no floating point ever enters a
// media pricing path (--finops-no-float).
//
// Context-bracket selection keys each dimension on its primary
// metered quantity (image pixels, video millis, TTS chars, audio
// millis, OCR pages), mirroring the batch/realtime pricers keying
// brackets on input tokens. Rate cards bracketed only at [0,inf)
// resolve identically under any key.

// CeilMicros returns ceil(rate * units / denominator) in micros.
func CeilMicros(tier RateTierV3, units uint64) (int64, error) {
	micros, err := fixedpoint.MulDivCeilMicros(tier.RatePicos, units, tier.Denominator)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	if micros > uint64(math.MaxInt64) {
		return 0, fmt.Errorf("%w: media hold exceeds micros backing", ErrInvalidRateCard)
	}
	return int64(micros), nil
}

// MediaHoldPicos computes the conservative BRULE-019 pre-dispatch
// hold for a media invocation: per-dimension ceiling micros summed
// and converted to picos, floored at one micro when any positively
// priced dimension carries units. Zero-cost-attested versions hold
// exactly zero; unpriced versions fail closed.
func MediaHoldPicos(tiers []RateTierV3, posture ZeroCostPosture, usage []TierUsage) (fixedpoint.Uint128Pico, error) {
	if IsUnpriced(tiers, posture) {
		return fixedpoint.ZeroPico, ErrModelPricingUnconfigured
	}
	if IsZeroCostAttested(tiers, posture) {
		return fixedpoint.ZeroPico, nil
	}
	var totalMicros uint64
	anyPositive := false
	for _, u := range usage {
		if u.Units == 0 {
			continue
		}
		tier, err := SelectTier(tiers, u.UnitKind, u.ServiceTier, u.ContextTokens)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		micros, cerr := CeilMicros(tier, u.Units)
		if cerr != nil {
			return fixedpoint.ZeroPico, cerr
		}
		if !tier.RatePicos.IsZero() {
			anyPositive = true
		}
		totalMicros += uint64(micros)
		if totalMicros > uint64(math.MaxInt64) {
			return fixedpoint.ZeroPico, fmt.Errorf("%w: media hold overflow", ErrInvalidRateCard)
		}
	}
	if totalMicros == 0 && anyPositive {
		totalMicros = 1
	}
	return fixedpoint.FromUint64(totalMicros).MulU64(fixedpoint.PicosPerMicro)
}

// ImageCostPicos settles image_count at IMAGE_COUNT plus image
// pixels at IMAGE_MPX (units are raw pixels; the tier denominator
// -- typically 1,000,000 -- converts to megapixels).
func ImageCostPicos(tiers []RateTierV3, posture ZeroCostPosture, imageCount, imagePixels uint64) (fixedpoint.Uint128Pico, error) {
	return CostForVersion(tiers, posture, []TierUsage{
		{UnitKind: UnitImageCount, ServiceTier: TierStandard, ContextTokens: int64(imagePixels), Units: imageCount},
		{UnitKind: UnitImageMPx, ServiceTier: TierStandard, ContextTokens: int64(imagePixels), Units: imagePixels},
	})
}

// VideoCostPicos settles rendered video duration at VIDEO_MS.
func VideoCostPicos(tiers []RateTierV3, posture ZeroCostPosture, durationMs uint64) (fixedpoint.Uint128Pico, error) {
	return CostForVersion(tiers, posture, []TierUsage{
		{UnitKind: UnitVideoMs, ServiceTier: TierStandard, ContextTokens: int64(durationMs), Units: durationMs},
	})
}

// TTSCostPicos settles synthesized text at TTS_UTF8_CHAR per
// Unicode code point of the UTF-8 input script.
func TTSCostPicos(tiers []RateTierV3, posture ZeroCostPosture, utf8Chars uint64) (fixedpoint.Uint128Pico, error) {
	return CostForVersion(tiers, posture, []TierUsage{
		{UnitKind: UnitTTSChar, ServiceTier: TierStandard, ContextTokens: int64(utf8Chars), Units: utf8Chars},
	})
}

// AudioInCostPicos settles transcribed/translated audio input at
// AUDIO_IN_MS per millisecond.
func AudioInCostPicos(tiers []RateTierV3, posture ZeroCostPosture, audioInputMs uint64) (fixedpoint.Uint128Pico, error) {
	return CostForVersion(tiers, posture, []TierUsage{
		{UnitKind: UnitAudioInMs, ServiceTier: TierStandard, ContextTokens: int64(audioInputMs), Units: audioInputMs},
	})
}

// OCRCostPicos settles per-page document extraction plus the
// structured-annotation surcharge with the exact FEAT-129 formula:
//
//	pages * basePageRate + annotatedPages * annotationRate
//
// (AC-129-01: document_pages * (base_page_rate_picos +
// schema_annotation_rate_picos) when every processed page is
// annotated). annotatedPages must not exceed pages.
func OCRCostPicos(baseTier, annotationTier RateTierV3, pages, annotatedPages uint64) (fixedpoint.Uint128Pico, error) {
	if annotatedPages > pages {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: annotated pages exceed processed pages", ErrInvalidRateCard)
	}
	base, err := TierCostPicos(baseTier, pages)
	if err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	ann, err := TierCostPicos(annotationTier, annotatedPages)
	if err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	total, err := base.Add(ann)
	if err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	if err := total.ValidatePersistable(); err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	return total, nil
}
