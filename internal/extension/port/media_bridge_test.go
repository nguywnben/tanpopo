// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"errors"
	"math"
	"testing"
)

// CTV-ABI-01: legacy ABI v1.0 finite audio_input_seconds=1.2355 converts
// once at the host boundary to HalfEven 1,236 ms with a deprecation signal.
func TestNormalizeMediaUsageCTVABI01LegacyHalfEvenUp(t *testing.T) {
	out, err := NormalizeMediaUsageAtHostBoundary("1.0", MediaUsage{AudioInputSeconds: 1.2355}, false)
	if err != nil {
		t.Fatalf("NormalizeMediaUsageAtHostBoundary: %v", err)
	}
	if out.AudioInputMillis != 1236 {
		t.Fatalf("expected 1236 ms, got %d", out.AudioInputMillis)
	}
	if !out.LegacyFloatConverted {
		t.Fatal("expected LegacyFloatConverted=true for seconds->millis bridge")
	}
	if out.TelemetryWarning() != DeprecatedFloatMediaUsageTelemetry {
		t.Fatalf("expected telemetry %q, got %q", DeprecatedFloatMediaUsageTelemetry, out.TelemetryWarning())
	}
}

// HalfEven tie rounds to even: 1.2345 s -> 1,234,500 us -> 1,234 ms (even).
func TestNormalizeMediaUsageLegacyHalfEvenTieToEven(t *testing.T) {
	out, err := NormalizeMediaUsageAtHostBoundary("1.0", MediaUsage{AudioInputSeconds: 1.2345, AudioOutputSeconds: 2.5}, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.AudioInputMillis != 1234 {
		t.Fatalf("expected 1234 ms (tie to even), got %d", out.AudioInputMillis)
	}
	if out.AudioOutputMillis != 2500 {
		t.Fatalf("expected 2500 ms, got %d", out.AudioOutputMillis)
	}
}

// CTV-ABI-02: ABI v1.1 guest setting audio_input_seconds=0.5 fails closed.
func TestNormalizeMediaUsageCTVABI02V11FloatRejected(t *testing.T) {
	_, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{AudioInputSeconds: 0.5}, false)
	if !errors.Is(err, ErrDeprecatedFloatMediaUsage) {
		t.Fatalf("expected ErrDeprecatedFloatMediaUsage, got %v", err)
	}
	if code := CanonicalErrorCode(err); code != "deprecated_float_media_usage" {
		t.Fatalf("expected canonical code deprecated_float_media_usage, got %q", code)
	}
	if status := CanonicalHTTPStatus(err); status != 502 {
		t.Fatalf("expected HTTP 502, got %d", status)
	}
}

// CTV-ABI-03: ABI v1.1 negative zero (-0.0) fails closed via raw bits.
func TestNormalizeMediaUsageCTVABI03NegativeZeroRejected(t *testing.T) {
	negZero := math.Float64frombits(0x8000000000000000)
	_, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{AudioInputSeconds: negZero}, false)
	if !errors.Is(err, ErrDeprecatedFloatMediaUsage) {
		t.Fatalf("expected ErrDeprecatedFloatMediaUsage for -0.0, got %v", err)
	}
	// NaN and +Inf bit patterns must also fail closed on ABI v1.1.
	for _, bits := range []uint64{0x7ff8000000000000, 0x7ff0000000000000, 0xfff0000000000000} {
		v := math.Float64frombits(bits)
		if _, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{AudioOutputSeconds: v}, false); !errors.Is(err, ErrDeprecatedFloatMediaUsage) {
			t.Fatalf("bits %#x: expected ErrDeprecatedFloatMediaUsage, got %v", bits, err)
		}
	}
}

// CTV-ABI-04: legacy out-of-range / non-finite durations fail closed.
func TestNormalizeMediaUsageCTVABI04InvalidLegacyDurations(t *testing.T) {
	cases := map[string]float64{
		"over 24h":   90000.0,
		"just over":  86400.001,
		"negative":   -0.5,
		"nan":        math.NaN(),
		"+Inf":       math.Inf(1),
		"-Inf":       math.Inf(-1),
		"negative0":  math.Float64frombits(0x8000000000000000),
		"tiny neg":   -0.000001,
	}
	for name, sec := range cases {
		_, err := NormalizeMediaUsageAtHostBoundary("1.0", MediaUsage{AudioOutputSeconds: sec}, false)
		if !errors.Is(err, ErrInvalidLegacyAudioDuration) {
			t.Fatalf("%s: expected ErrInvalidLegacyAudioDuration, got %v", name, err)
		}
		if code := CanonicalErrorCode(err); code != "invalid_legacy_audio_duration" {
			t.Fatalf("%s: expected invalid_legacy_audio_duration, got %q", name, code)
		}
	}
	// Exactly 24h is the inclusive ceiling and must convert.
	out, err := NormalizeMediaUsageAtHostBoundary("1.0", MediaUsage{AudioInputSeconds: 86400.0}, false)
	if err != nil {
		t.Fatalf("86400s ceiling must be accepted: %v", err)
	}
	if out.AudioInputMillis != 86400000 {
		t.Fatalf("expected 86400000 ms, got %d", out.AudioInputMillis)
	}
}

// CTV-ABI-05: legacy guest populating both seconds and millis is ambiguous.
func TestNormalizeMediaUsageCTVABI05AmbiguousDualFields(t *testing.T) {
	_, err := NormalizeMediaUsageAtHostBoundary("1.0", MediaUsage{AudioInputSeconds: 1.0, AudioInputMillis: 1000}, false)
	if !errors.Is(err, ErrAmbiguousDualAudioFields) {
		t.Fatalf("expected ErrAmbiguousDualAudioFields, got %v", err)
	}
	if code := CanonicalErrorCode(err); code != "ambiguous_dual_audio_fields" {
		t.Fatalf("expected ambiguous_dual_audio_fields, got %q", code)
	}
	_, err = NormalizeMediaUsageAtHostBoundary("1.0", MediaUsage{AudioOutputSeconds: 0.25, AudioOutputMillis: 250}, false)
	if !errors.Is(err, ErrAmbiguousDualAudioFields) {
		t.Fatalf("output channel: expected ErrAmbiguousDualAudioFields, got %v", err)
	}
}

func TestNormalizeMediaUsageCostOverrideGuard(t *testing.T) {
	mu := MediaUsage{RawCostOverridePicoStr: "5000"}
	if _, err := NormalizeMediaUsageAtHostBoundary("1.1", mu, false); !errors.Is(err, ErrUnauthorizedCostOverride) {
		t.Fatalf("expected ErrUnauthorizedCostOverride when policy disallows, got %v", err)
	}
	if _, err := NormalizeMediaUsageAtHostBoundary("1.1", mu, true); err != nil {
		t.Fatalf("authorized override must pass: %v", err)
	}
	if status := CanonicalHTTPStatus(ErrUnauthorizedCostOverride); status != 403 {
		t.Fatalf("expected HTTP 403 for unauthorized_cost_override, got %d", status)
	}
	// Malformed, over-bound, and leading-zero forms fail closed even when allowed.
	for _, bad := range []string{"01", "-5", "1.5", "1000000000000000001", "9999999999999999999999999999999999999999", " 5", "5 "} {
		if _, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{RawCostOverridePicoStr: bad}, true); !errors.Is(err, ErrUnauthorizedCostOverride) {
			t.Fatalf("override %q: expected ErrUnauthorizedCostOverride, got %v", bad, err)
		}
	}
	// Exactly MaxSingleCallPicos (10^18) is permitted; zero is permitted.
	for _, ok := range []string{"0", "1000000000000000000"} {
		if _, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{RawCostOverridePicoStr: ok}, true); err != nil {
			t.Fatalf("override %q must pass: %v", ok, err)
		}
	}
}

func TestNormalizeMediaUsageV11IntegersPassThrough(t *testing.T) {
	in := MediaUsage{
		ImageCount: 2, ImagePixels: 1024, DocumentPages: 3, RerankSearchUnits: 4,
		AudioInputMillis: 1500, AudioOutputMillis: 2500,
		VideoDurationMillis: 9000, TTSUTF8Chars: 42, SearchGroundingQueries: 7,
	}
	out, err := NormalizeMediaUsageAtHostBoundary("1.1", in, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.AudioInputMillis != 1500 || out.AudioOutputMillis != 2500 || out.VideoDurationMillis != 9000 || out.TTSUTF8Chars != 42 || out.SearchGroundingQueries != 7 {
		t.Fatalf("v1.1 integer fields must pass through verbatim: %+v", out)
	}
	if out.LegacyFloatConverted || out.TelemetryWarning() != "" {
		t.Fatalf("no legacy conversion expected: %+v", out)
	}
}

func TestNormalizeMediaUsageRejectsNegativeCountsAndBadABI(t *testing.T) {
	if _, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{ImageCount: -1}, false); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("negative image_count must fail closed, got %v", err)
	}
	if _, err := NormalizeMediaUsageAtHostBoundary("1.1", MediaUsage{AudioInputMillis: 0, ImagePixels: -5}, false); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("negative image_pixels must fail closed, got %v", err)
	}
	for _, abi := range []string{"", "1.2", "2.0", "v1.1"} {
		if _, err := NormalizeMediaUsageAtHostBoundary(abi, MediaUsage{}, false); !errors.Is(err, ErrInvalidSpec) {
			t.Fatalf("abi_version %q must be rejected, got %v", abi, err)
		}
	}
}

func TestNormalizeMediaUsageInPlaceZeroesLegacyFloats(t *testing.T) {
	mu := MediaUsage{ImageCount: 1, AudioInputSeconds: 1.2355}
	converted, err := NormalizeMediaUsageInPlace("1.0", &mu, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !converted {
		t.Fatal("expected converted=true")
	}
	if mu.AudioInputSeconds != 0 || math.Signbit(mu.AudioInputSeconds) {
		t.Fatalf("legacy float must be zeroed with positive zero, got %v (signbit=%v)", mu.AudioInputSeconds, math.Signbit(mu.AudioInputSeconds))
	}
	if mu.AudioInputMillis != 1236 {
		t.Fatalf("expected bridged 1236 ms, got %d", mu.AudioInputMillis)
	}
	// ABI v1.1 float must fail closed without mutating the input into finops shape.
	mu11 := MediaUsage{AudioInputSeconds: 0.5}
	if _, err := NormalizeMediaUsageInPlace("1.1", &mu11, false); !errors.Is(err, ErrDeprecatedFloatMediaUsage) {
		t.Fatalf("expected ErrDeprecatedFloatMediaUsage, got %v", err)
	}
}
