// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Canonical ABI v1.1 media-bridge errors (CONF-T03-03, DOC-11 §2.2).
// HTTP status and wire codes follow the frozen canonical-error catalog:
// deprecated_float_media_usage and its alias extension_abi_float_prohibited,
// invalid_legacy_audio_duration, and ambiguous_dual_audio_fields are 502;
// unauthorized_cost_override is 403.
var (
	// ErrDeprecatedFloatMediaUsage rejects an ABI >= 1.1 guest that left
	// non-zero IEEE-754 bits (including -0.0, NaN, or Inf) in the
	// deprecated float tags 3..4.
	ErrDeprecatedFloatMediaUsage = errors.New("extension: deprecated float media usage on ABI >= 1.1")
	// ErrExtensionABIFloatProhibited is the catalog alias subtype surfaced
	// for the same ABI >= 1.1 float condition; it matches
	// ErrDeprecatedFloatMediaUsage via errors.Is.
	ErrExtensionABIFloatProhibited = ErrDeprecatedFloatMediaUsage
	// ErrInvalidLegacyAudioDuration rejects a legacy ABI v1.0 duration that
	// is NaN, infinite, negative (including -0.0), or over the 24h ceiling.
	ErrInvalidLegacyAudioDuration = errors.New("extension: invalid legacy audio duration")
	// ErrAmbiguousDualAudioFields rejects a legacy guest that populated
	// both audio_*_seconds and audio_*_millis for the same channel.
	ErrAmbiguousDualAudioFields = errors.New("extension: ambiguous dual audio fields")
	// ErrUnauthorizedCostOverride rejects a raw_cost_override_pico_str
	// that is policy-unauthorized, malformed, or over MaxSingleCallPicos.
	ErrUnauthorizedCostOverride = errors.New("extension: unauthorized cost override")
)

// Canonical ABI version strings accepted by the host boundary.
const (
	ABIVersion10 = "1.0"
	ABIVersion11 = "1.1"

	// LegacyAudioMaxSeconds is the inclusive 24h ceiling for legacy
	// ABI v1.0 float audio durations (DOC-11 §2.2 Case B).
	LegacyAudioMaxSeconds = 86400.0

	// DeprecatedFloatMediaUsageTelemetry is the counter emitted once per
	// legacy float->millis conversion (CTV-ABI-01).
	DeprecatedFloatMediaUsageTelemetry = "DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE"

	// MaxSingleCallPicosStr bounds raw_cost_override_pico_str (10^18 picos).
	MaxSingleCallPicosStr = "1000000000000000000"
)

// CanonicalErrorCode maps a media-bridge error to its frozen catalog code.
func CanonicalErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrUnauthorizedCostOverride):
		return "unauthorized_cost_override"
	case errors.Is(err, ErrInvalidLegacyAudioDuration):
		return "invalid_legacy_audio_duration"
	case errors.Is(err, ErrAmbiguousDualAudioFields):
		return "ambiguous_dual_audio_fields"
	case errors.Is(err, ErrDeprecatedFloatMediaUsage):
		return "deprecated_float_media_usage"
	default:
		return ""
	}
}

// CanonicalHTTPStatus maps a media-bridge error to its catalog HTTP status.
func CanonicalHTTPStatus(err error) int {
	switch CanonicalErrorCode(err) {
	case "unauthorized_cost_override":
		return 403
	case "deprecated_float_media_usage", "invalid_legacy_audio_duration", "ambiguous_dual_audio_fields":
		return 502
	default:
		return 0
	}
}

// NormalizedMediaUsage is the host-boundary output: exact integer billing
// dimensions only. No floating-point value ever crosses into finops.
type NormalizedMediaUsage struct {
	ImageCount             int32
	ImagePixels            int64
	AudioInputMillis       uint64
	AudioOutputMillis      uint64
	DocumentPages          int32
	RerankSearchUnits      int32
	VideoDurationMillis    uint64
	TTSUTF8Chars           uint64
	SearchGroundingQueries uint64
	RawCostOverridePicoStr string
	// LegacyFloatConverted reports that at least one deprecated float
	// seconds field was bridged to integer millis via the ABI v1.0 path.
	LegacyFloatConverted bool
}

// TelemetryWarning returns the deprecation telemetry name when a legacy
// float conversion occurred, or "" when no conversion happened.
func (n NormalizedMediaUsage) TelemetryWarning() string {
	if n.LegacyFloatConverted {
		return DeprecatedFloatMediaUsageTelemetry
	}
	return ""
}

// NormalizeMediaUsageAtHostBoundary implements DOC-11 §2.2 exactly:
//
//   - ABI >= 1.1: any non-zero float bits in tags 3..4 (including -0.0,
//     NaN, Inf) fail closed with ErrDeprecatedFloatMediaUsage.
//   - ABI == 1.0: NaN/Inf/negative/-0.0/over-24h seconds fail closed with
//     ErrInvalidLegacyAudioDuration; seconds+millis on one channel fails
//     closed with ErrAmbiguousDualAudioFields; finite positive seconds
//     convert once via FormatFloat('f', 6) -> microseconds -> HalfEven ms.
//
// raw_cost_override_pico_str requires allowCostOverride, must match
// ^(0|[1-9][0-9]{0,37})$, and must not exceed MaxSingleCallPicos; any
// violation fails closed with ErrUnauthorizedCostOverride.
func NormalizeMediaUsageAtHostBoundary(abiVersion string, in MediaUsage, allowCostOverride bool) (NormalizedMediaUsage, error) {
	if abiVersion != ABIVersion10 && abiVersion != ABIVersion11 {
		return NormalizedMediaUsage{}, fmt.Errorf("%w: unsupported abi_version %q", ErrInvalidSpec, abiVersion)
	}
	if in.ImageCount < 0 || in.ImagePixels < 0 || in.DocumentPages < 0 || in.RerankSearchUnits < 0 {
		return NormalizedMediaUsage{}, fmt.Errorf("%w: media counts cannot be negative", ErrInvalidSpec)
	}
	if err := validateCostOverride(in.RawCostOverridePicoStr, allowCostOverride); err != nil {
		return NormalizedMediaUsage{}, err
	}

	out := NormalizedMediaUsage{
		ImageCount:             in.ImageCount,
		ImagePixels:            in.ImagePixels,
		AudioInputMillis:       in.AudioInputMillis,
		AudioOutputMillis:      in.AudioOutputMillis,
		DocumentPages:          in.DocumentPages,
		RerankSearchUnits:      in.RerankSearchUnits,
		VideoDurationMillis:    in.VideoDurationMillis,
		TTSUTF8Chars:           in.TTSUTF8Chars,
		SearchGroundingQueries: in.SearchGroundingQueries,
		RawCostOverridePicoStr: in.RawCostOverridePicoStr,
	}

	if abiVersion == ABIVersion11 {
		if math.Float64bits(in.AudioInputSeconds) != 0 || math.Float64bits(in.AudioOutputSeconds) != 0 {
			return NormalizedMediaUsage{}, fmt.Errorf("%w: ABI %s guest populated deprecated float audio seconds", ErrDeprecatedFloatMediaUsage, abiVersion)
		}
		return out, nil
	}

	// Legacy ABI v1.0 bridge (Case B).
	inMs, convertedIn, err := bridgeLegacyChannel(in.AudioInputSeconds, in.AudioInputMillis)
	if err != nil {
		return NormalizedMediaUsage{}, err
	}
	outMs, convertedOut, err := bridgeLegacyChannel(in.AudioOutputSeconds, in.AudioOutputMillis)
	if err != nil {
		return NormalizedMediaUsage{}, err
	}
	out.AudioInputMillis = inMs
	out.AudioOutputMillis = outMs
	out.LegacyFloatConverted = convertedIn || convertedOut
	return out, nil
}

// NormalizeMediaUsageInPlace normalizes m in place: bridged millis are
// written back and the deprecated float fields are zeroed (+0.0). It
// returns whether any legacy float conversion occurred. On error m is
// left unmodified so callers fail closed without partial state.
func NormalizeMediaUsageInPlace(abiVersion string, m *MediaUsage, allowCostOverride bool) (bool, error) {
	if m == nil {
		return false, fmt.Errorf("%w: nil media usage", ErrInvalidSpec)
	}
	out, err := NormalizeMediaUsageAtHostBoundary(abiVersion, *m, allowCostOverride)
	if err != nil {
		return false, err
	}
	m.AudioInputMillis = out.AudioInputMillis
	m.AudioOutputMillis = out.AudioOutputMillis
	m.VideoDurationMillis = out.VideoDurationMillis
	m.TTSUTF8Chars = out.TTSUTF8Chars
	m.SearchGroundingQueries = out.SearchGroundingQueries
	m.RawCostOverridePicoStr = out.RawCostOverridePicoStr
	m.AudioInputSeconds = 0
	m.AudioOutputSeconds = 0
	return out.LegacyFloatConverted, nil
}

// bridgeLegacyChannel validates one legacy channel and converts finite
// positive seconds to HalfEven milliseconds. Zero seconds (+0.0) pass
// through with the caller-supplied millis unchanged.
func bridgeLegacyChannel(sec float64, millis uint64) (uint64, bool, error) {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || math.Signbit(sec) || sec > LegacyAudioMaxSeconds {
		return 0, false, fmt.Errorf("%w: audio seconds %v out of range", ErrInvalidLegacyAudioDuration, sec)
	}
	if sec > 0 && millis > 0 {
		return 0, false, fmt.Errorf("%w: seconds and millis both populated", ErrAmbiguousDualAudioFields)
	}
	if sec == 0 {
		return millis, false, nil
	}
	return legacySecondsToMillisHalfEven(sec), true, nil
}

// legacySecondsToMillisHalfEven converts via the canonical decimal form
// strconv.FormatFloat(sec, 'f', 6, 64) -> integer microseconds ->
// round-half-to-even milliseconds (DOC-11 §2.2; SPIKE-T03-04).
func legacySecondsToMillisHalfEven(sec float64) uint64 {
	s := strconv.FormatFloat(sec, 'f', 6, 64) // e.g. "1.235500"
	intPart, fracPart, _ := strings.Cut(s, ".")
	whole, _ := strconv.ParseInt(intPart, 10, 64)
	frac := int64(0)
	if len(fracPart) > 0 {
		frac, _ = strconv.ParseInt(fracPart, 10, 64)
	}
	us := whole*1_000_000 + frac
	q, r := us/1000, us%1000
	switch {
	case r > 500:
		q++
	case r == 500 && q%2 == 1:
		q++
	}
	return uint64(q)
}

func validateCostOverride(raw string, allow bool) error {
	if raw == "" {
		return nil
	}
	if !allow {
		return fmt.Errorf("%w: raw_cost_override_pico_str requires manifest authorization", ErrUnauthorizedCostOverride)
	}
	if !isCanonicalPicoStr(raw) || picoStrGreater(raw, MaxSingleCallPicosStr) {
		return fmt.Errorf("%w: malformed or over-bound raw_cost_override_pico_str", ErrUnauthorizedCostOverride)
	}
	return nil
}

// isCanonicalPicoStr reports whether s matches ^(0|[1-9][0-9]{0,37})$.
func isCanonicalPicoStr(s string) bool {
	if s == "" || len(s) > 38 {
		return false
	}
	if s[0] == '0' {
		return len(s) == 1
	}
	if s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// picoStrGreater compares two canonical decimal strings numerically:
// longer wins; equal lengths compare lexicographically.
func picoStrGreater(a, b string) bool {
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a > b
}
