// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package pricing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
)

// TP-IMP-0063 / FEAT-017 rate-card v3 core (ADR-CAND-08): zero-float
// Uint128Pico tiered pricing over the 18 canonical unit kinds and 5
// service tiers, with the exact USD-per-1M decimal parser, context
// bracket selection, HalfEven settlement via fixedpoint.MulDiv, and
// the BRULE-007 >25% price-swing measurement. This file is the pure
// domain kernel; persistence lives in internal/provider/catalog.

// PicosPerUSDv3 is 1 USD in pico-USD (10^12).
const PicosPerUSDv3 int64 = 1_000_000_000_000

// DefaultQuarantineThresholdBps is the BRULE-007 anti-poisoning
// threshold: 2,500 bps = 25%.
const DefaultQuarantineThresholdBps int64 = 2_500

// MaxSwingBps caps stored basis points at the PostgreSQL INTEGER
// (int32) bound shared by both engines.
const MaxSwingBps int64 = math.MaxInt32

var (
	// ErrInvalidRateCard is the FEAT-017 canonical validation failure
	// (HTTP 400 invalid_rate_card at the admin surface).
	ErrInvalidRateCard = errors.New("pricing: invalid_rate_card")
	// ErrScientificNotation marks float/scientific literals forbidden
	// in rate inputs (HTTP 400 scientific_notation_forbidden).
	ErrScientificNotation = errors.New("pricing: scientific_notation_forbidden")
	// ErrModelPricingUnconfigured fails closed when a deployment
	// resolves to no priced tiers without a zero-cost attestation
	// (HTTP 422 model_pricing_unconfigured, BRULE-007).
	ErrModelPricingUnconfigured = errors.New("pricing: model_pricing_unconfigured")
	// ErrModalityRateMissing fails when metered usage has no tier for
	// its (unit_kind, service_tier, context bracket)
	// (HTTP 422 modality_rate_missing).
	ErrModalityRateMissing = errors.New("pricing: modality_rate_missing")
)

// UnitKind is one of the 18 canonical rate_card_tiers meters.
type UnitKind string

const (
	UnitInputToken      UnitKind = "INPUT_TOKEN"
	UnitOutputToken     UnitKind = "OUTPUT_TOKEN"
	UnitCacheRead5M     UnitKind = "CACHE_READ_5M"
	UnitCacheRead1H     UnitKind = "CACHE_READ_1H"
	UnitCacheWrite      UnitKind = "CACHE_WRITE"
	UnitCacheWrite5M    UnitKind = "CACHE_WRITE_5M"
	UnitCacheWrite1H    UnitKind = "CACHE_WRITE_1H"
	UnitReasoningToken  UnitKind = "REASONING_TOKEN"
	UnitAudioInMs       UnitKind = "AUDIO_IN_MS"
	UnitAudioOutMs      UnitKind = "AUDIO_OUT_MS"
	UnitImageCount      UnitKind = "IMAGE_COUNT"
	UnitImageMPx        UnitKind = "IMAGE_MPX"
	UnitVideoMs         UnitKind = "VIDEO_MS"
	UnitOCRPage         UnitKind = "OCR_PAGE"
	UnitTTSChar         UnitKind = "TTS_UTF8_CHAR"
	UnitSearchGrounding UnitKind = "SEARCH_GROUNDING_QUERY"
	UnitRerankSearch    UnitKind = "RERANK_SEARCH"
	UnitMCPToolCall     UnitKind = "MCP_TOOL_CALL"
)

// AllUnitKinds lists the 18 canonical meters in DDL order.
var AllUnitKinds = []UnitKind{
	UnitInputToken, UnitOutputToken, UnitCacheRead5M, UnitCacheRead1H,
	UnitCacheWrite, UnitCacheWrite5M, UnitCacheWrite1H, UnitReasoningToken,
	UnitAudioInMs, UnitAudioOutMs, UnitImageCount, UnitImageMPx, UnitVideoMs,
	UnitOCRPage, UnitTTSChar, UnitSearchGrounding, UnitRerankSearch, UnitMCPToolCall,
}

// ValidUnitKind reports whether k is a canonical meter.
func ValidUnitKind(k UnitKind) bool {
	for _, v := range AllUnitKinds {
		if v == k {
			return true
		}
	}
	return false
}

// ServiceTier is one of the 5 canonical service classes.
type ServiceTier string

const (
	TierStandard       ServiceTier = "STANDARD"
	TierBatch          ServiceTier = "BATCH"
	TierPriority       ServiceTier = "PRIORITY"
	TierFlex           ServiceTier = "FLEX"
	TierProvisionedPTU ServiceTier = "PROVISIONED_PTU"
)

// AllServiceTiers lists the 5 canonical classes in DDL order.
var AllServiceTiers = []ServiceTier{TierStandard, TierBatch, TierPriority, TierFlex, TierProvisionedPTU}

// ValidServiceTier reports whether t is a canonical class.
func ValidServiceTier(t ServiceTier) bool {
	for _, v := range AllServiceTiers {
		if v == t {
			return true
		}
	}
	return false
}

// ZeroCostPosture is the explicit zero-rate attestation (BR-017-02).
type ZeroCostPosture string

const (
	PostureNone           ZeroCostPosture = "NONE"
	PostureSelfHostedZero ZeroCostPosture = "SELF_HOSTED_ZERO_COST"
	PostureCommercialZero ZeroCostPosture = "COMMERCIAL_ZERO_RATE"
)

// ValidZeroCostPosture reports whether p is a canonical posture.
func ValidZeroCostPosture(p ZeroCostPosture) bool {
	return p == PostureNone || p == PostureSelfHostedZero || p == PostureCommercialZero
}

// Precedence layers (BRULE-006): lower number wins.
const (
	LayerStickyEnterpriseOverride = 1
	LayerLiveProviderDiscovery    = 2
	LayerSignedModelPack          = 3
	LayerCustomAdminBaseline      = 4
)

// LayerName returns the frozen wire name for a precedence layer.
func LayerName(layer int) string {
	switch layer {
	case LayerStickyEnterpriseOverride:
		return "STICKY_ENTERPRISE_OVERRIDE"
	case LayerLiveProviderDiscovery:
		return "LIVE_PROVIDER_DISCOVERY"
	case LayerSignedModelPack:
		return "SIGNED_MODEL_PACK"
	case LayerCustomAdminBaseline:
		return "CUSTOM_ADMIN_BASELINE"
	default:
		return ""
	}
}

// ParseLayerName maps a frozen wire name back to its layer number.
func ParseLayerName(name string) (int, bool) {
	switch strings.TrimSpace(name) {
	case "STICKY_ENTERPRISE_OVERRIDE":
		return LayerStickyEnterpriseOverride, true
	case "LIVE_PROVIDER_DISCOVERY":
		return LayerLiveProviderDiscovery, true
	case "SIGNED_MODEL_PACK":
		return LayerSignedModelPack, true
	case "CUSTOM_ADMIN_BASELINE":
		return LayerCustomAdminBaseline, true
	default:
		return 0, false
	}
}

// RateTierV3 is one rate_card_tiers meter at a service tier and
// context bracket. RatePicos is pico-USD per Denominator units;
// JSON encodes it as the canonical rate_pico_str integer string.
type RateTierV3 struct {
	UnitKind         UnitKind               `json:"unit_kind"`
	ServiceTier      ServiceTier            `json:"service_tier"`
	RatePicos        fixedpoint.Uint128Pico `json:"-"`
	Denominator      uint64                 `json:"unit_denominator"`
	MinContextTokens int64                  `json:"min_context_tokens,omitempty"`
	MaxContextTokens *int64                 `json:"max_context_tokens,omitempty"`
}

// MarshalJSON encodes the tier with rate_pico_str (never a number).
func (t RateTierV3) MarshalJSON() ([]byte, error) {
	type wire struct {
		UnitKind         UnitKind    `json:"unit_kind"`
		ServiceTier      ServiceTier `json:"service_tier"`
		RatePicoStr      string      `json:"rate_pico_str"`
		UnitDenominator  uint64      `json:"unit_denominator"`
		MinContextTokens int64       `json:"min_context_tokens,omitempty"`
		MaxContextTokens *int64      `json:"max_context_tokens,omitempty"`
	}
	return json.Marshal(wire{
		UnitKind: t.UnitKind, ServiceTier: t.ServiceTier,
		RatePicoStr: t.RatePicos.String(), UnitDenominator: t.Denominator,
		MinContextTokens: t.MinContextTokens, MaxContextTokens: t.MaxContextTokens,
	})
}

// UnmarshalJSON strictly parses rate_pico_str as a canonical
// non-negative pico integer string; numeric or float literals fail.
func (t *RateTierV3) UnmarshalJSON(raw []byte) error {
	var w struct {
		UnitKind         UnitKind        `json:"unit_kind"`
		ServiceTier      ServiceTier     `json:"service_tier"`
		RatePicoStr      json.RawMessage `json:"rate_pico_str"`
		UnitDenominator  uint64          `json:"unit_denominator"`
		MinContextTokens int64           `json:"min_context_tokens"`
		MaxContextTokens *int64          `json:"max_context_tokens"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRateCard, err)
	}
	rate, err := ParsePicoStrRaw(w.RatePicoStr)
	if err != nil {
		return err
	}
	t.UnitKind = w.UnitKind
	t.ServiceTier = w.ServiceTier
	t.RatePicos = rate
	t.Denominator = w.UnitDenominator
	t.MinContextTokens = w.MinContextTokens
	t.MaxContextTokens = w.MaxContextTokens
	return nil
}

// ParsePicoStrRaw parses a raw JSON value that must be a canonical
// pico string. Scientific-notation numbers classify as
// ErrScientificNotation; every other non-canonical form is
// ErrInvalidRateCard.
func ParsePicoStrRaw(raw json.RawMessage) (fixedpoint.Uint128Pico, error) {
	s := strings.TrimSpace(string(raw))
	if strings.ContainsAny(s, "eE") && !strings.HasPrefix(s, "\"") {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w: rate must be an exact decimal string, not %s", ErrInvalidRateCard, ErrScientificNotation, s)
	}
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: rate_pico_str must be a string", ErrInvalidRateCard)
	}
	return ParsePicoStr(str)
}

// ParsePicoStr parses a canonical non-negative pico string
// (^(0|[1-9][0-9]{0,37})$) bounded by MaxDecimal38Picos.
func ParsePicoStr(s string) (fixedpoint.Uint128Pico, error) {
	if strings.ContainsAny(s, "eE") {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w: %q", ErrInvalidRateCard, ErrScientificNotation, s)
	}
	v, err := fixedpoint.ParseDecimalStr(s)
	if err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	return v, nil
}

// ParseUSDDecimalToPicos parses an exact USD decimal string matching
// ^(0|[1-9][0-9]{0,18})(\.[0-9]{1,12})?$ into pico-USD. Scientific
// notation, signs, leading zeros, and >12 fractional digits are
// rejected: 12 fractional digits map exactly onto pico precision,
// so no rounding ever occurs.
func ParseUSDDecimalToPicos(s string) (fixedpoint.Uint128Pico, error) {
	if strings.ContainsAny(s, "eE") {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w: %q", ErrInvalidRateCard, ErrScientificNotation, s)
	}
	wholeStr, fracStr, hasDot := strings.Cut(s, ".")
	if wholeStr == "" || len(wholeStr) > 19 {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: invalid USD decimal %q", ErrInvalidRateCard, s)
	}
	if wholeStr != "0" && wholeStr[0] == '0' {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: invalid USD decimal %q (leading zero)", ErrInvalidRateCard, s)
	}
	if hasDot && (len(fracStr) == 0 || len(fracStr) > 12) {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: invalid USD decimal %q (fraction must be 1..12 digits)", ErrInvalidRateCard, s)
	}
	whole, err := parseDecimalDigitsBounded(wholeStr)
	if err != nil {
		return fixedpoint.ZeroPico, err
	}
	picos, err := whole.MulU64(uint64(PicosPerUSDv3))
	if err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	if hasDot {
		fracPadded := fracStr + strings.Repeat("0", 12-len(fracStr))
		frac, ferr := parseDecimalDigitsBounded(fracPadded)
		if ferr != nil {
			return fixedpoint.ZeroPico, ferr
		}
		picos, err = picos.Add(frac)
		if err != nil {
			return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
		}
	}
	if err := picos.ValidatePersistable(); err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	return picos, nil
}

func parseDecimalDigitsBounded(s string) (fixedpoint.Uint128Pico, error) {
	v := fixedpoint.ZeroPico
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return fixedpoint.ZeroPico, fmt.Errorf("%w: invalid digit in %q", ErrInvalidRateCard, s)
		}
		var err error
		v, err = v.MulU64(10)
		if err != nil {
			return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
		}
		v, _ = v.Add(fixedpoint.FromUint64(uint64(c - '0')))
	}
	return v, nil
}

// FormatPicosToUSDDecimal renders pico-USD as an exact decimal USD
// string (trailing fractional zeros trimmed, never scientific).
func FormatPicosToUSDDecimal(p fixedpoint.Uint128Pico) string {
	q, rem := fixedpoint.DivModU64(p, uint64(PicosPerUSDv3))
	whole := q.String()
	if rem == 0 {
		return whole
	}
	frac := fmt.Sprintf("%012d", rem)
	frac = strings.TrimRight(frac, "0")
	return whole + "." + frac
}

// FormatPicosPer1MUSD renders a per-1M-denominator rate in the
// dual-unit USD/1M form (rate picos per 1M units, in USD).
func FormatPicosPer1MUSD(ratePerUnitDenominator fixedpoint.Uint128Pico, denominator uint64) (string, error) {
	if denominator == 0 {
		return "", fmt.Errorf("%w: zero unit denominator", ErrInvalidRateCard)
	}
	per1M, err := fixedpoint.MulDivU128ByU64HalfEven(ratePerUnitDenominator, 1_000_000, denominator)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	return FormatPicosToUSDDecimal(per1M), nil
}

// BracketMax returns the inclusive upper context bound, or MaxInt64
// when the bracket is open-ended.
func (t RateTierV3) BracketMax() int64 {
	if t.MaxContextTokens == nil {
		return math.MaxInt64
	}
	return *t.MaxContextTokens
}

// TierKey identifies a tier slot independent of rate: meter, class,
// and context bracket. Brackets are inclusive on both ends.
func TierKey(t RateTierV3) string {
	max := "inf"
	if t.MaxContextTokens != nil {
		max = fmt.Sprintf("%d", *t.MaxContextTokens)
	}
	return fmt.Sprintf("%s|%s|%d|%s", t.UnitKind, t.ServiceTier, t.MinContextTokens, max)
}

// ValidateRateTiers enforces the FEAT-017 tier domains: canonical
// meters/classes, denominators in {1,1000,1000000}, persistable
// rates, non-overlapping inclusive context brackets per
// (unit_kind, service_tier), and the zero-cost attestation rule
// (posture NONE requires at least one positive rate).
func ValidateRateTiers(tiers []RateTierV3, posture ZeroCostPosture) error {
	if !ValidZeroCostPosture(posture) {
		return fmt.Errorf("%w: invalid zero_cost_posture %q", ErrInvalidRateCard, posture)
	}
	if len(tiers) == 0 {
		return fmt.Errorf("%w: at least one rate tier is required", ErrInvalidRateCard)
	}
	seen := make(map[string]struct{}, len(tiers))
	anyPositive := false
	for i, t := range tiers {
		if !ValidUnitKind(t.UnitKind) {
			return fmt.Errorf("%w: tier %d invalid unit_kind %q", ErrInvalidRateCard, i, t.UnitKind)
		}
		if !ValidServiceTier(t.ServiceTier) {
			return fmt.Errorf("%w: tier %d invalid service_tier %q", ErrInvalidRateCard, i, t.ServiceTier)
		}
		if t.Denominator != 1 && t.Denominator != 1000 && t.Denominator != 1_000_000 {
			return fmt.Errorf("%w: tier %d unit_denominator must be 1, 1000, or 1000000", ErrInvalidRateCard, i)
		}
		if err := t.RatePicos.ValidatePersistable(); err != nil {
			return fmt.Errorf("%w: tier %d rate exceeds persistable bound: %w", ErrInvalidRateCard, i, err)
		}
		if t.MinContextTokens < 0 {
			return fmt.Errorf("%w: tier %d min_context_tokens must be >= 0", ErrInvalidRateCard, i)
		}
		if t.MaxContextTokens != nil && (*t.MaxContextTokens < 1 || *t.MaxContextTokens <= t.MinContextTokens) {
			return fmt.Errorf("%w: tier %d max_context_tokens must exceed min_context_tokens", ErrInvalidRateCard, i)
		}
		key := TierKey(t)
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%w: duplicate tier for %s", ErrInvalidRateCard, key)
		}
		seen[key] = struct{}{}
		if !t.RatePicos.IsZero() {
			anyPositive = true
		}
	}
	if posture == PostureNone && !anyPositive {
		return fmt.Errorf("%w: zero rates require an explicit SELF_HOSTED_ZERO_COST or COMMERCIAL_ZERO_RATE attestation", ErrInvalidRateCard)
	}
	sorted := make([]RateTierV3, len(tiers))
	copy(sorted, tiers)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].UnitKind != sorted[j].UnitKind {
			return sorted[i].UnitKind < sorted[j].UnitKind
		}
		if sorted[i].ServiceTier != sorted[j].ServiceTier {
			return sorted[i].ServiceTier < sorted[j].ServiceTier
		}
		return sorted[i].MinContextTokens < sorted[j].MinContextTokens
	})
	for i := 1; i < len(sorted); i++ {
		prev, cur := sorted[i-1], sorted[i]
		if prev.UnitKind == cur.UnitKind && prev.ServiceTier == cur.ServiceTier &&
			cur.MinContextTokens <= prev.BracketMax() {
			return fmt.Errorf("%w: overlapping context brackets for %s/%s", ErrInvalidRateCard, cur.UnitKind, cur.ServiceTier)
		}
	}
	return nil
}

// IsUnpriced reports whether the tier set carries no positive rate
// under posture NONE (the BRULE-007 fail-closed state).
func IsUnpriced(tiers []RateTierV3, posture ZeroCostPosture) bool {
	if posture != PostureNone {
		return false
	}
	for _, t := range tiers {
		if !t.RatePicos.IsZero() {
			return false
		}
	}
	return true
}

// IsZeroCostAttested reports whether every rate is zero under an
// explicit attestation posture.
func IsZeroCostAttested(tiers []RateTierV3, posture ZeroCostPosture) bool {
	if posture == PostureNone {
		return false
	}
	for _, t := range tiers {
		if !t.RatePicos.IsZero() {
			return false
		}
	}
	return len(tiers) > 0
}

// SelectTier returns the tier for (unit, service) whose inclusive
// context bracket contains contextTokens. With validated
// non-overlapping brackets at most one tier matches; on corrupt
// overlapping input the tier with the largest min bound (most
// specific cliff) wins deterministically.
func SelectTier(tiers []RateTierV3, unit UnitKind, service ServiceTier, contextTokens int64) (RateTierV3, error) {
	if contextTokens < 0 {
		return RateTierV3{}, fmt.Errorf("%w: context tokens cannot be negative", ErrInvalidRateCard)
	}
	var best *RateTierV3
	for i := range tiers {
		t := tiers[i]
		if t.UnitKind != unit || t.ServiceTier != service {
			continue
		}
		if contextTokens < t.MinContextTokens || contextTokens > t.BracketMax() {
			continue
		}
		if best == nil || t.MinContextTokens > best.MinContextTokens {
			copied := t
			best = &copied
		}
	}
	if best == nil {
		return RateTierV3{}, fmt.Errorf("%w: no %s/%s tier for context %d", ErrModalityRateMissing, unit, service, contextTokens)
	}
	return *best, nil
}

// TierCostPicos computes HalfEven(rate * units / denominator).
func TierCostPicos(tier RateTierV3, units uint64) (fixedpoint.Uint128Pico, error) {
	return fixedpoint.MulDivU128ByU64HalfEven(tier.RatePicos, units, tier.Denominator)
}

// TierUsage is one metered dimension of a cost evaluation.
type TierUsage struct {
	UnitKind      UnitKind
	ServiceTier   ServiceTier
	ContextTokens int64
	Units         uint64
}

// VersionCostPicos settles every usage dimension against the tier
// set and sums exact HalfEven per-tier costs. A usage dimension
// with no matching tier fails closed with
// ErrModalityRateMissing.
func VersionCostPicos(tiers []RateTierV3, usage []TierUsage) (fixedpoint.Uint128Pico, error) {
	total := fixedpoint.ZeroPico
	for _, u := range usage {
		tier, err := SelectTier(tiers, u.UnitKind, u.ServiceTier, u.ContextTokens)
		if err != nil {
			return fixedpoint.ZeroPico, err
		}
		cost, err := TierCostPicos(tier, u.Units)
		if err != nil {
			return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
		}
		total, err = total.Add(cost)
		if err != nil {
			return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
		}
	}
	if err := total.ValidatePersistable(); err != nil {
		return fixedpoint.ZeroPico, fmt.Errorf("%w: %w", ErrInvalidRateCard, err)
	}
	return total, nil
}

// CostForVersion applies the BRULE-007 admission invariant before
// pricing: an unpriced version (no positive rate, posture NONE)
// fails closed with ErrModelPricingUnconfigured, while an attested
// all-zero version settles at exactly zero.
func CostForVersion(tiers []RateTierV3, posture ZeroCostPosture, usage []TierUsage) (fixedpoint.Uint128Pico, error) {
	if IsUnpriced(tiers, posture) {
		return fixedpoint.ZeroPico, ErrModelPricingUnconfigured
	}
	if IsZeroCostAttested(tiers, posture) {
		return fixedpoint.ZeroPico, nil
	}
	return VersionCostPicos(tiers, usage)
}

// SwingBps measures |candidate-active| in basis points of active
// (floor) at equal denominators and reports whether the BRULE-007
// threshold is exceeded. Prefer SwingBpsPerUnit for tier pairs,
// which normalizes differing unit denominators.
func SwingBps(active, candidate fixedpoint.Uint128Pico, thresholdBps int64) (bps int64, exceeded bool) {
	return SwingBpsPerUnit(active, 1, candidate, 1, thresholdBps)
}

// SwingBpsPerUnit compares per-unit prices active/activeDenom vs
// candidate/candidateDenom with exact rational arithmetic: it flags
// when |c*d_a - a*d_c| * 10000 > thresholdBps * a * d_c (big.Int,
// no uint128 overflow) and returns floor bps of the normalized
// difference, capped at MaxSwingBps. A zero active rate with a
// positive candidate is an unbounded swing. Zero denominators fail
// closed (quarantine) rather than dividing by zero.
func SwingBpsPerUnit(active fixedpoint.Uint128Pico, activeDenom uint64, candidate fixedpoint.Uint128Pico, candidateDenom uint64, thresholdBps int64) (bps int64, exceeded bool) {
	if activeDenom == 0 || candidateDenom == 0 {
		return MaxSwingBps, true
	}
	if active.IsZero() {
		if candidate.IsZero() {
			return 0, false
		}
		return MaxSwingBps, true
	}
	a := picoToBig(active)
	c := picoToBig(candidate)
	da := new(big.Int).SetUint64(activeDenom)
	dc := new(big.Int).SetUint64(candidateDenom)
	left := new(big.Int).Mul(c, da)
	right := new(big.Int).Mul(a, dc)
	diff := new(big.Int).Sub(left, right)
	diff.Abs(diff)
	lhs := new(big.Int).Mul(diff, big.NewInt(10_000))
	denom := new(big.Int).Mul(a, dc)
	rhs := new(big.Int).Mul(denom, big.NewInt(thresholdBps))
	exceeded = lhs.Cmp(rhs) > 0
	bpsBig := new(big.Int).Quo(lhs, denom)
	if !bpsBig.IsInt64() || bpsBig.Int64() > MaxSwingBps {
		return MaxSwingBps, exceeded
	}
	return bpsBig.Int64(), exceeded
}

func picoToBig(p fixedpoint.Uint128Pico) *big.Int {
	hi := new(big.Int).SetUint64(p.Hi)
	hi.Lsh(hi, 64)
	return hi.Add(hi, new(big.Int).SetUint64(p.Lo))
}

// IsZeroFlip reports the BRULE-007 zero-flip: a previously positive
// commercial rate drops to zero without an explicit
// COMMERCIAL_ZERO_RATE attestation on the candidate.
func IsZeroFlip(active, candidate fixedpoint.Uint128Pico, candidatePosture ZeroCostPosture) bool {
	return !active.IsZero() && candidate.IsZero() && candidatePosture != PostureCommercialZero
}

// SortedTiers returns a copy sorted by (unit, service, min, max)
// for canonical digest computation.
func SortedTiers(tiers []RateTierV3) []RateTierV3 {
	out := make([]RateTierV3, len(tiers))
	copy(out, tiers)
	sort.Slice(out, func(i, j int) bool {
		if out[i].UnitKind != out[j].UnitKind {
			return out[i].UnitKind < out[j].UnitKind
		}
		if out[i].ServiceTier != out[j].ServiceTier {
			return out[i].ServiceTier < out[j].ServiceTier
		}
		if out[i].MinContextTokens != out[j].MinContextTokens {
			return out[i].MinContextTokens < out[j].MinContextTokens
		}
		return out[i].BracketMax() < out[j].BracketMax()
	})
	return out
}

// RateCardVersionDoc is the canonical JCS document hashed into
// rate_card_versions.jcs_sha256. Tier order is normalized so equal
// tier sets digest equally regardless of input order.
type RateCardVersionDoc struct {
	OrgID            *string         `json:"org_id"`
	DeploymentID     *string         `json:"deployment_id"`
	LogicalModelID   *string         `json:"logical_model_id"`
	VersionNum       int64           `json:"version_num"`
	PrecedenceLayer  int             `json:"precedence_layer"`
	ZeroCostPosture  ZeroCostPosture `json:"zero_cost_posture"`
	ContractRefMemo  *string         `json:"contract_ref_memo"`
	EffectiveFromMs  int64           `json:"effective_from_ms"`
	EffectiveUntilMs *int64          `json:"effective_until_ms"`
	Tiers            []RateTierV3    `json:"tiers"`
}

// ComputeVersionJCSDigest hashes the canonical version document.
func ComputeVersionJCSDigest(doc RateCardVersionDoc) (string, error) {
	doc.Tiers = SortedTiers(doc.Tiers)
	canon, err := jcs.CanonicalizeValue(doc)
	if err != nil {
		return "", fmt.Errorf("%w: canonicalize rate card version: %v", ErrInvalidRateCard, err)
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}
