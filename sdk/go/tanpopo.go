// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package tanpopo is the official Go guest SDK for Tanpopo extensions
// (FEAT-102, TP-IMP-0086). It is a standalone module outside the root
// go.mod so guests build with GOOS=wasip1 GOARCH=wasm without dragging
// Core internals into the sandbox. Message types mirror
// internal/extension/port JSON 1:1; no raw secret value can enter guest
// memory through this API (HostSecretRef carries slot names only).
package tanpopo

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// SDKVersion is the authoring SDK release stamped into tanpopo.sdk.json
// and the .tpkg envelope sdk_profile at pack time.
const SDKVersion = "1.1.0"

// ABIVersionCurrent is the canonical guest ABI implemented by this SDK.
const ABIVersionCurrent = "1.1"

// ABIVersionLegacy is the legacy ABI bridged at the host boundary.
const ABIVersionLegacy = "1.0"

// Canonical errors mirrored from the host contract.
var (
	ErrInvalidSpec      = errors.New("extension: invalid runtime specification")
	ErrUnsupportedOp    = errors.New("tanpopo-sdk: unsupported operation")
	ErrProhibitedCookie = errors.New("extension: cookie and set-cookie injection prohibited")
)

// Execution tiers (manifest execution_tier strings).
const (
	Tier1Declarative = "TIER_1_DECLARATIVE"
	Tier2Wasm        = "TIER_2_WASM"
	Tier3Sidecar     = "TIER_3_SIDECAR"
)

// The 12 canonical extension categories (REC-02B-04).
const (
	CategoryProviderAdapter    = "PROVIDER_ADAPTER"
	CategoryAuthProvider       = "AUTH_PROVIDER"
	CategoryRoutingStrategy    = "ROUTING_STRATEGY"
	CategoryGuardrailProcessor = "GUARDRAIL_PROCESSOR"
	CategoryCacheStrategy      = "CACHE_STRATEGY"
	CategoryContextTransformer = "CONTEXT_TRANSFORMER"
	CategoryTelemetryExporter  = "TELEMETRY_EXPORTER"
	CategoryNotificationSink   = "NOTIFICATION_SINK"
	CategoryCatalogFeed        = "CATALOG_FEED"
	CategoryToolConnector      = "TOOL_CONNECTOR"
	CategoryAgentMiddleware    = "AGENT_MIDDLEWARE"
	CategorySolutionPack       = "SOLUTION_PACK"
)

// UsageAccuracy classifies FinOps settlement precision.
type UsageAccuracy string

const (
	UsageAccuracyExact            = "USAGE_ACCURACY_EXACT"
	UsageAccuracyEstimated        = "USAGE_ACCURACY_ESTIMATED"
	UsageAccuracyUnmeteredFlagged = "USAGE_ACCURACY_UNMETERED_FLAGGED"
)

// BlobRef is an out-of-band multimodal payload handle held by the host.
type BlobRef struct {
	BlobID     string `json:"blob_id"`
	URI        string `json:"uri"`
	MimeType   string `json:"mime_type"`
	ByteLength int64  `json:"byte_length"`
	SHA256Hex  string `json:"sha256_hex"`
}

// SigningAlgorithm enumerates host-executed signing primitives.
type SigningAlgorithm string

const (
	SigningHMACSHA256 = "SIGNING_ALGORITHM_HMAC_SHA256"
	SigningAWSSigV4   = "SIGNING_ALGORITHM_AWS_SIGV4"
	SigningRSASHA256  = "SIGNING_ALGORITHM_RSA_SHA256"
)

// SignatureEncoding controls host-side signature formatting.
type SignatureEncoding string

const (
	SignatureEncodingHexLower  = "SIGNATURE_ENCODING_HEX_LOWER"
	SignatureEncodingBase64    = "SIGNATURE_ENCODING_BASE64"
	SignatureEncodingBase64URL = "SIGNATURE_ENCODING_BASE64URL"
)

// CredentialTargetLocation specifies where the host broker injects.
type CredentialTargetLocation string

const (
	TargetHeader         = "CREDENTIAL_TARGET_LOCATION_HEADER"
	TargetQueryParam     = "CREDENTIAL_TARGET_LOCATION_QUERY_PARAM"
	TargetHostCryptoSign = "CREDENTIAL_TARGET_LOCATION_HOST_CRYPTO_SIGN"
)

// HostCryptoSignSpec instructs the host broker to sign with a
// vault-sealed secret slot. Guests never see key material.
type HostCryptoSignSpec struct {
	Algorithm                SigningAlgorithm  `json:"algorithm"`
	CanonicalPayload         []byte            `json:"canonical_payload,omitempty"`
	OutputEncoding           SignatureEncoding `json:"output_encoding"`
	AWSRegion                string            `json:"aws_region,omitempty"`
	AWSService               string            `json:"aws_service,omitempty"`
	SigningTimestampEpochSec int64             `json:"signing_timestamp_epoch_sec,omitempty"`
	SignedHeaders            []string          `json:"signed_headers,omitempty"`
}

// CredentialInjectInstruction binds an approved secret slot to an
// outbound header, query parameter, or host signature.
type CredentialInjectInstruction struct {
	SecretSlotName string                   `json:"secret_slot_name"`
	TargetLocation CredentialTargetLocation `json:"target_location"`
	FieldName      string                   `json:"field_name"`
	ValuePrefix    string                   `json:"value_prefix,omitempty"`
	CryptoSign     *HostCryptoSignSpec      `json:"crypto_sign,omitempty"`
}

func isValidHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func isProhibitedFramingHeader(name string) bool {
	switch strings.ToLower(name) {
	case "host", "connection", "transfer-encoding", "te", "trailer", "upgrade",
		"content-length", "keep-alive", "proxy-connection", "proxy-authorization":
		return true
	default:
		return false
	}
}

// Validate mirrors the host DEC-004 cookie ban and framing rules.
func (c CredentialInjectInstruction) Validate() error {
	if strings.TrimSpace(c.SecretSlotName) == "" {
		return fmt.Errorf("%w: secret_slot_name is required", ErrInvalidSpec)
	}
	field := strings.TrimSpace(c.FieldName)
	if field == "" {
		return fmt.Errorf("%w: field_name is required", ErrInvalidSpec)
	}
	if strings.EqualFold(field, "cookie") || strings.EqualFold(field, "set-cookie") {
		return fmt.Errorf("%w: header %q is forbidden by DEC-004", ErrProhibitedCookie, c.FieldName)
	}
	if strings.ContainsAny(c.FieldName, "\r\n\x00") || strings.ContainsAny(c.ValuePrefix, "\r\n\x00") {
		return fmt.Errorf("%w: control characters are forbidden in credential instruction", ErrInvalidSpec)
	}
	switch c.TargetLocation {
	case TargetHeader, TargetHostCryptoSign:
		if !isValidHTTPToken(field) || isProhibitedFramingHeader(field) {
			return fmt.Errorf("%w: invalid or prohibited HTTP header field_name %q", ErrInvalidSpec, c.FieldName)
		}
		if c.TargetLocation == TargetHostCryptoSign && c.CryptoSign == nil {
			return fmt.Errorf("%w: crypto_sign is required when target_location is HOST_CRYPTO_SIGN", ErrInvalidSpec)
		}
		return nil
	case TargetQueryParam:
		if strings.ContainsAny(field, "=&?# \t") || field != c.FieldName {
			return fmt.Errorf("%w: invalid query param field_name %q", ErrInvalidSpec, c.FieldName)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported credential target_location %q", ErrInvalidSpec, c.TargetLocation)
	}
}

// UpstreamHttpSpec describes the outbound request executed by the host
// through SSRFGuard + BlindBroker. Guests never send directly.
type UpstreamHttpSpec struct {
	Method               string                        `json:"method"`
	TargetURL            string                        `json:"target_url"`
	SafeHeaders          map[string]string             `json:"safe_headers,omitempty"`
	BodyBytes            []byte                        `json:"body_bytes,omitempty"`
	OutboundBlobSplices  []BlobRef                     `json:"outbound_blob_splices,omitempty"`
	CredentialInjections []CredentialInjectInstruction `json:"credential_injections,omitempty"`
	TimeoutOverrideMs    int32                         `json:"timeout_override_ms,omitempty"`
}

// Validate enforces the same syntactic/security invariants as the host.
func (s UpstreamHttpSpec) Validate() error {
	if !isValidHTTPToken(strings.TrimSpace(s.Method)) {
		return fmt.Errorf("%w: valid HTTP method is required", ErrInvalidSpec)
	}
	u, err := url.Parse(s.TargetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("%w: invalid target_url %q", ErrInvalidSpec, s.TargetURL)
	}
	if s.TimeoutOverrideMs < 0 {
		return fmt.Errorf("%w: timeout_override_ms cannot be negative", ErrInvalidSpec)
	}
	for k, v := range s.SafeHeaders {
		tk := strings.TrimSpace(k)
		if !isValidHTTPToken(tk) || strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("%w: invalid header %q", ErrInvalidSpec, k)
		}
		if strings.EqualFold(tk, "cookie") || strings.EqualFold(tk, "set-cookie") {
			return fmt.Errorf("%w: header %q is forbidden in safe_headers by DEC-004", ErrProhibitedCookie, k)
		}
		if isProhibitedFramingHeader(tk) || strings.EqualFold(tk, "authorization") {
			return fmt.Errorf("%w: header %q is forbidden in safe_headers", ErrInvalidSpec, k)
		}
	}
	for _, inj := range s.CredentialInjections {
		if err := inj.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// MediaUsage tracks non-text billing units. ABI >= 1.1 guests must use
// the integer millis fields and leave the deprecated float seconds at
// zero; the host bridge rejects non-zero float bits on ABI 1.1.
type MediaUsage struct {
	AudioInputMillis       uint64 `json:"audio_input_millis,omitempty"`
	AudioOutputMillis      uint64 `json:"audio_output_millis,omitempty"`
	VideoDurationMillis    uint64 `json:"video_duration_millis,omitempty"`
	TTSUTF8Chars           uint64 `json:"tts_utf8_chars,omitempty"`
	SearchGroundingQueries uint64 `json:"search_grounding_queries,omitempty"`
	RawCostOverridePicoStr string `json:"raw_cost_override_pico_str,omitempty"`
	ImageCount             int32  `json:"image_count,omitempty"`
	ImagePixels            int64  `json:"image_pixels,omitempty"`
	DocumentPages          int32  `json:"document_pages,omitempty"`
	RerankSearchUnits      int32  `json:"rerank_search_units,omitempty"`
}

// NormalizedUsage standardizes token accounting plus media units.
type NormalizedUsage struct {
	InputTokens      int64         `json:"input_tokens"`
	OutputTokens     int64         `json:"output_tokens"`
	CacheReadTokens  int64         `json:"cache_read_tokens"`
	CacheWriteTokens int64         `json:"cache_write_tokens"`
	ReasoningTokens  int64         `json:"reasoning_tokens"`
	Accuracy         UsageAccuracy `json:"accuracy"`
	MediaUsage       *MediaUsage   `json:"media_usage,omitempty"`
}

// HostSecretRef references a vault secret slot by name only. There is
// deliberately no value field: raw secret extraction is unrepresentable
// through the safe SDK API (BRULE-044/054).
type HostSecretRef struct {
	SlotName string `json:"slot_name"`
}

// NewHostSecretRef builds a slot reference for broker injection.
func NewHostSecretRef(slotName string) HostSecretRef {
	return HostSecretRef{SlotName: slotName}
}

// HeaderInjection builds a header credential injection for ref.
func (r HostSecretRef) HeaderInjection(fieldName, valuePrefix string) CredentialInjectInstruction {
	return CredentialInjectInstruction{
		SecretSlotName: r.SlotName,
		TargetLocation: TargetHeader,
		FieldName:      fieldName,
		ValuePrefix:    valuePrefix,
	}
}

// CryptoSignInjection builds a host-crypto-sign injection for ref.
func (r HostSecretRef) CryptoSignInjection(fieldName string, spec HostCryptoSignSpec) CredentialInjectInstruction {
	specCopy := spec
	return CredentialInjectInstruction{
		SecretSlotName: r.SlotName,
		TargetLocation: TargetHostCryptoSign,
		FieldName:      fieldName,
		CryptoSign:     &specCopy,
	}
}
