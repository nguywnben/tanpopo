// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package media implements the multimodal media and document OCR
// plane (TP-IMP-0083, FEAT-128/129, DOM-21 Part 3, LC-05/LC-08,
// ADR-CAND-08/25).
//
// Modality law (BRULE-009, AC-128-05): image_generation, image_edit,
// video_generation, audio_speech_tts, audio_transcription_stt and
// document_ocr are granted independently per Virtual Key; a missing
// grant fails closed pre-egress with 403 modality_forbidden and zero
// spend. Sync modalities acquire a MEDIA_ESCROW hold priced from the
// requested units (BRULE-019), dispatch through the injected
// upstream port, and settle exact metered units; async video jobs
// persist in media_async_jobs under a durable MEDIA_ESCROW (LC-08).
//
// Pre-egress law (BRULE-010/026): prompt/TTS text passes the
// BRULE-026 scanner before any upstream byte; binary inputs are
// staged into the encrypted StagingStore and must reach READY
// (five-stage inspector, TP-IMP-0081) before dispatch; STT audio and
// OCR documents additionally pass the binary trust-boundary gate —
// CONFIDENTIALITY_BLOCKING routes targeting untrusted external
// endpoints without an in-boundary inspector fail closed with zero
// outbound bytes (AC-128-04, AC-129-04). Post-STT and post-OCR text
// is redacted before it leaves the boundary.
//
// Settlement law (BRULE-018): post-dispatch failures with unknown
// usage book the full escrow UNRECONCILED — never zero (AC-128-06);
// only verifiably pre-dispatch rejections release the escrow.
package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// Scope is the authenticated tenant context for one request,
// carrying the Virtual Key's independent modality grants derived
// from its route allowlist by the ingress authenticator.
type Scope struct {
	OrgID        string
	ProjectID    string
	EnvID        string
	VirtualKeyID string
	// ModalityGrants holds the six sub-modality grant flags
	// (BRULE-009). A nil map grants nothing (fail closed).
	ModalityGrants map[string]bool
}

// Grant reports whether the key holds the named modality grant.
func (s Scope) Grant(modality string) bool {
	return s.ModalityGrants[modality]
}

func (s Scope) stagingScope() staging.Scope {
	return staging.Scope{OrgID: s.OrgID, ProjectID: s.ProjectID}
}

// Independent modality grants (AC-128-05).
const (
	GrantImageGeneration    = "image_generation"
	GrantImageEdit          = "image_edit"
	GrantVideoGeneration    = "video_generation"
	GrantAudioSpeechTTS     = "audio_speech_tts"
	GrantAudioTranscription = "audio_transcription_stt"
	GrantDocumentOCR        = "document_ocr"
)

// AllGrants lists the six independent sub-modality grants.
var AllGrants = []string{
	GrantImageGeneration, GrantImageEdit, GrantVideoGeneration,
	GrantAudioSpeechTTS, GrantAudioTranscription, GrantDocumentOCR,
}

// Authenticator authenticates one request for routePath.
type Authenticator interface {
	Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool)

func (f AuthenticatorFunc) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (Scope, func(), bool) {
	return f(w, r, routePath)
}

var (
	ErrInvalidInput = errors.New("media: invalid input")
	ErrNotFound     = errors.New("media: resource not found")
	// ErrModalityForbidden is the canonical 403 modality_forbidden
	// denial (AC-128-05): missing independent sub-modality grant.
	ErrModalityForbidden = errors.New("403 modality_forbidden")
	// ErrPreEgressDLPBlocked is the canonical 422 pre-egress DLP
	// denial for text inputs (BRULE-026).
	ErrPreEgressDLPBlocked = errors.New("422 pre_egress_dlp_blocked")
	// ErrAudioTrustGate fails STT closed when a
	// CONFIDENTIALITY_BLOCKING route targets an untrusted external
	// endpoint without in-boundary audio DLP (AC-128-04).
	ErrAudioTrustGate = errors.New("422 binary_audio_pre_egress_inspection_unsupported")
	// ErrOCRTrustGate fails OCR closed on the same posting
	// (AC-129-04).
	ErrOCRTrustGate = errors.New("422 ocr_pre_egress_dlp_unavailable")
	// ErrPageLimit is the canonical 422 ocr_page_limit_exceeded
	// pre-dispatch ceiling (AC-129-02).
	ErrPageLimit = errors.New("422 ocr_page_limit_exceeded")
	// ErrRemoteDocumentURL is the canonical 400
	// remote_document_url_disabled SSRF block (AC-129-03).
	ErrRemoteDocumentURL = errors.New("400 remote_document_url_disabled")
	// ErrAudioDurationUnresolved fails STT admission when neither a
	// client duration nor a WAV header probe yields meterable millis.
	ErrAudioDurationUnresolved = errors.New("422 audio_duration_unresolved")
	ErrFileNotReady            = errors.New("media: staged input not ready")
	ErrLedgerUnresolved        = errors.New("media: no active budget ledger in scope")
	ErrEscrowBudgetExceeded    = errors.New("media: escrow exceeds budget headroom")
	ErrRateCardUnresolved      = errors.New("media: rate card version unresolved")
	ErrConnectionUnresolved    = errors.New("media: provider connection unresolved")
	ErrInvalidTransition       = errors.New("media: invalid state transition")
	// ErrUpstreamUnwired fails dispatch closed when no provider
	// media client is injected (never fake success).
	ErrUpstreamUnwired = errors.New("media: upstream media client not wired")
	// ErrUpstreamFailed wraps a dispatched upstream failure whose
	// billable usage is unknown (escrow settles UNRECONCILED).
	ErrUpstreamFailed = errors.New("media: upstream dispatch failed")
	// ErrUpstreamPreDispatch is returned by Upstream implementations
	// that failed before transmitting any billable byte (connection
	// refused pre-send); the escrow releases with zero-egress proof.
	ErrUpstreamPreDispatch = errors.New("media: upstream pre-dispatch failure")
)

// Settlement accuracies (budget_escrows.state suffixes).
const (
	AccuracyActual       = "ACTUAL"
	AccuracyEstimated    = "ESTIMATED"
	AccuracyUnreconciled = "UNRECONCILED"
)

// Media job modalities (media_async_jobs.modality CHECK).
const (
	ModalityVideoGeneration     = "VIDEO_GENERATION"
	ModalityAudioBatchSynthesis = "AUDIO_BATCH_SYNTHESIS"
)

// LC-08 states (media_async_jobs.state CHECK).
const (
	StateConnectTokenIssued       = "CONNECT_TOKEN_ISSUED"
	StateActiveRendering          = "ACTIVE_STREAMING_OR_RENDERING"
	StateClosingSettling          = "CLOSING_SETTLING"
	StateCompleted                = "COMPLETED"
	StateTerminatedPolicy         = "TERMINATED_POLICY"
	StateFailed                   = "FAILED"
	StateConnectTokenExpiredUnred = "CONNECT_TOKEN_EXPIRED_UNREDEEMED"
	StateAssetTTLExpired          = "ASSET_TTL_EXPIRED"
)

const (
	// DefaultMaxOCRPagesPerRequest bounds one /v1/ocr call when the
	// deployment does not configure a tighter ceiling (AC-129-02
	// shape: policy cap enforced pre-dispatch).
	DefaultMaxOCRPagesPerRequest = 100
	// DefaultAssetTTLMs is the async video output retention window
	// (7 days); expiry purges the staged asset (AC-128-02).
	DefaultAssetTTLMs = 7 * 24 * 60 * 60 * 1000
	// syncEscrowTTLMs bounds a synchronous MEDIA_ESCROW hold.
	syncEscrowTTLMs = 60 * 60 * 1000
	// MaxVideoDurationMs caps one async video request at 60s.
	MaxVideoDurationMs = 60_000
	// MaxAudioDurationMs caps one STT request at 4 hours.
	MaxAudioDurationMs = 4 * 60 * 60 * 1000
	// MaxImagePixels bounds one requested image at 4096x4096.
	MaxImagePixels = 4096 * 4096
	// MaxPromptBytes bounds prompt/TTS text inputs.
	MaxPromptBytes = 64 * 1024
	// MaxTTSChars bounds one synthesis script (code points).
	MaxTTSChars = 100_000
)

// Pricer freezes media pricing at the effective rate-card version
// and prices exact metered units at settlement. Production wiring
// uses SnapshotPricer (internal/finops/pricing media composition).
type Pricer interface {
	EstimateImage(ctx context.Context, scope Scope, model string, count, pixels uint64) (versionID, connectionID string, hold fixedpoint.Uint128Pico, err error)
	ImageCost(ctx context.Context, scope Scope, versionID string, count, pixels uint64) (fixedpoint.Uint128Pico, error)
	EstimateVideo(ctx context.Context, scope Scope, model string, durationMs int64) (versionID, connectionID string, hold fixedpoint.Uint128Pico, err error)
	// VideoCost prices rendered millis for the job's model on its
	// pinned connection at the effective version (media_async_jobs
	// carries no frozen rate-card column; see DEV-0083-C).
	VideoCost(ctx context.Context, scope Scope, model, connectionID string, renderedMs int64) (fixedpoint.Uint128Pico, error)
	EstimateTTS(ctx context.Context, scope Scope, model string, chars uint64) (versionID, connectionID string, hold fixedpoint.Uint128Pico, err error)
	TTSCost(ctx context.Context, scope Scope, versionID string, chars uint64) (fixedpoint.Uint128Pico, error)
	EstimateAudio(ctx context.Context, scope Scope, model string, durationMs int64) (versionID, connectionID string, hold fixedpoint.Uint128Pico, err error)
	AudioCost(ctx context.Context, scope Scope, versionID string, durationMs int64) (fixedpoint.Uint128Pico, error)
	EstimateOCR(ctx context.Context, scope Scope, model string, pages, annotatedPages uint64) (versionID, connectionID string, hold fixedpoint.Uint128Pico, err error)
	OCRCost(ctx context.Context, scope Scope, versionID string, pages, annotatedPages uint64) (fixedpoint.Uint128Pico, error)
}

// TextScanner re-validates text inputs pre-egress (BRULE-026).
type TextScanner interface {
	ScanText(ctx context.Context, data []byte) error
}

// TextRedactor masks detector spans in upstream-produced text
// (post-STT transcripts, OCR extraction) before it leaves the
// boundary. Returns the redacted text and the span count.
type TextRedactor interface {
	RedactText(ctx context.Context, text string) (string, int, error)
}

// TrustPolicy is the binary trust-boundary classification for one
// resolved connection/model pair (AC-128-04, AC-129-04).
type TrustPolicy struct {
	// EndpointTrusted: on-prem / attested BAA+ZDR / residency-pinned
	// endpoint authorized to receive raw audio/documents.
	EndpointTrusted bool
	// ConfidentialityBlocking: the route mandates pre-egress PII
	// inspection (BRULE-026 CONFIDENTIALITY_BLOCKING).
	ConfidentialityBlocking bool
	// InBoundaryAudioDLPCapable: an in-boundary STT gate can inspect
	// raw audio pre-egress (false in-tree today).
	InBoundaryAudioDLPCapable bool
	// LocalOCREngineAvailable: an in-boundary OCR engine is
	// configured (false in-tree today).
	LocalOCREngineAvailable bool
	// AllowRemoteDocumentURLs permits caller-supplied OCR
	// document_url fetches under SSRF policy (default false).
	AllowRemoteDocumentURLs bool
}

// TrustPolicyResolver returns the trust classification for a
// connection/model. Nil on the Service resolves to the fail-closed
// default (blocking mandated, nothing trusted, no local engines).
type TrustPolicyResolver interface {
	TrustPolicy(ctx context.Context, scope Scope, connectionID, model string) (TrustPolicy, error)
}

// ImageUpstreamResult is one dispatched image generation/edit.
type ImageUpstreamResult struct {
	Images []UpstreamImage
}

// UpstreamImage is one rendered image as reported upstream.
type UpstreamImage struct {
	URL     string `json:"url,omitempty"`
	B64JSON string `json:"b64_json,omitempty"`
	// Width/Height are upstream-reported pixels; zero falls back to
	// the requested dimensions for metering.
	Width  int64 `json:"width,omitempty"`
	Height int64 `json:"height,omitempty"`
}

// SpeechUpstreamResult is synthesized audio bytes.
type SpeechUpstreamResult struct {
	Audio       []byte
	ContentType string
}

// TranscribeUpstreamResult is a reported transcription.
type TranscribeUpstreamResult struct {
	Text     string
	Language string
	// DurationMs is the upstream-reported audio duration; zero or
	// negative means unknown (settles UNRECONCILED).
	DurationMs        int64
	DurationEstimated bool
}

// OCRUpstreamResult is reported per-page extraction.
type OCRUpstreamResult struct {
	Pages           []OCRPageUpstream
	PagesProcessed  int64
	AnnotationPages int64
	Estimated       bool
}

// OCRPageUpstream is one extracted page.
type OCRPageUpstream struct {
	Page        int64
	Markdown    string
	Annotations json.RawMessage
}

// Upstream dispatches media work to a provider through injected
// transports. Implementations must return ErrUpstreamPreDispatch
// (wrapped) only when no billable byte was transmitted; any other
// error is treated as post-dispatch with unknown usage.
type Upstream interface {
	GenerateImage(ctx context.Context, scope Scope, connectionID, model, prompt, size, quality string, width, height, count int64) (ImageUpstreamResult, error)
	EditImage(ctx context.Context, scope Scope, connectionID, model, prompt, size, quality string, width, height, count int64, image, mask io.ReaderAt, imageSize, maskSize int64) (ImageUpstreamResult, error)
	SynthesizeSpeech(ctx context.Context, scope Scope, connectionID, model, voice, codec, text string) (SpeechUpstreamResult, error)
	TranscribeAudio(ctx context.Context, scope Scope, connectionID, model, language string, translate bool, audio io.ReaderAt, audioSize int64) (TranscribeUpstreamResult, error)
	ExtractOCR(ctx context.Context, scope Scope, connectionID, model string, structuredAnnotation bool, annotationSchema json.RawMessage, document io.ReaderAt, documentSize int64) (OCRUpstreamResult, error)
	SubmitVideo(ctx context.Context, scope Scope, job *JobRecord) error
}

// failClosedTrustPolicy is the nil-resolver default: blocking
// mandated, no endpoint trusted, no in-boundary engines.
func failClosedTrustPolicy() TrustPolicy {
	return TrustPolicy{ConfidentialityBlocking: true}
}

// Service owns sync media invocations and the media_async_jobs
// LC-08 lifecycle over the same dual-engine DB as the ledger and
// staging stores.
type Service struct {
	DB       *sql.DB
	Dialect  port.Dialect
	Ledger   *ledger.Service
	Staging  *staging.Store
	Pricer   Pricer
	Scanner  TextScanner
	Redactor TextRedactor
	Trust    TrustPolicyResolver
	// Upstream may be nil (no provider media client wired): sync
	// dispatch then fails closed pre-escrow and video jobs persist
	// pre-render (DEV-0083-A).
	Upstream    Upstream
	NowMs       func() int64
	MintID      func(prefix string) (string, error)
	MaxOCRPages int64
	AssetTTLMs  int64
}

func NewService(svc Service) (*Service, error) {
	if svc.DB == nil || svc.Ledger == nil || svc.Staging == nil {
		return nil, fmt.Errorf("%w: DB, Ledger and Staging are required", ErrInvalidInput)
	}
	if svc.Pricer == nil {
		return nil, fmt.Errorf("%w: Pricer is required", ErrInvalidInput)
	}
	if svc.Scanner == nil {
		return nil, fmt.Errorf("%w: pre-egress TextScanner is required (fail-closed)", ErrInvalidInput)
	}
	if svc.Dialect == "" {
		svc.Dialect = port.DetectDialect(context.Background(), svc.DB)
	}
	if svc.NowMs == nil {
		svc.NowMs = func() int64 { return time.Now().UnixMilli() }
	}
	if svc.MintID == nil {
		svc.MintID = idgen.New
	}
	if svc.Redactor == nil {
		svc.Redactor = SpanRedactor{}
	}
	if svc.MaxOCRPages <= 0 {
		svc.MaxOCRPages = DefaultMaxOCRPagesPerRequest
	}
	if svc.AssetTTLMs <= 0 {
		svc.AssetTTLMs = DefaultAssetTTLMs
	}
	return &svc, nil
}

func (s *Service) now() int64 { return s.NowMs() }

func (s *Service) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("media: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect(), orgID); err != nil {
		return fmt.Errorf("media: set org RLS context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("media: commit tx: %w", err)
	}
	return nil
}

func (s *Service) dialect() port.Dialect {
	if s.Dialect == "" {
		return port.DialectSQLite
	}
	return s.Dialect
}

func (s *Service) q(text string) string { return port.Rebind(s.dialect(), text) }

func (s *Service) picoArg() string {
	if s.dialect() == port.DialectPostgres {
		return "?::numeric"
	}
	return "?"
}

func picoSplitOf(p fixedpoint.Uint128Pico) (string, int64, int64, error) {
	if err := p.ValidateRowMicrosBacked(); err != nil {
		return "", 0, 0, err
	}
	text, err := p.FormatZeroPadded38()
	if err != nil {
		return "", 0, 0, err
	}
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return "", 0, 0, fmt.Errorf("%w: pico value exceeds micros backing", ErrInvalidInput)
	}
	return text, micros, rem, nil
}

func validateScope(scope Scope) error {
	if !staging.ValidScopeID(scope.OrgID) || !staging.ValidScopeID(scope.ProjectID) || !staging.ValidScopeID(scope.EnvID) {
		return fmt.Errorf("%w: invalid tenant scope", ErrInvalidInput)
	}
	if scope.VirtualKeyID != "" && !staging.ValidScopeID(scope.VirtualKeyID) {
		return fmt.Errorf("%w: invalid virtual key id", ErrInvalidInput)
	}
	return nil
}

// requireGrant is the BRULE-009 first gate on every modality entry
// point: evaluated before pricing, escrow, or any upstream byte.
func requireGrant(scope Scope, grant string) error {
	if !scope.Grant(grant) {
		return fmt.Errorf("%w: %s not granted to this Virtual Key", ErrModalityForbidden, grant)
	}
	return nil
}

func (s *Service) scanText(ctx context.Context, data []byte) error {
	if err := s.Scanner.ScanText(ctx, data); err != nil {
		return fmt.Errorf("%w: %v", ErrPreEgressDLPBlocked, err)
	}
	return nil
}

func (s *Service) trustPolicy(ctx context.Context, scope Scope, connectionID, model string) (TrustPolicy, error) {
	if s.Trust == nil {
		return failClosedTrustPolicy(), nil
	}
	p, err := s.Trust.TrustPolicy(ctx, scope, connectionID, model)
	if err != nil {
		// An unresolved trust classification fails closed: treat as
		// blocking mandated against an untrusted endpoint.
		return failClosedTrustPolicy(), nil
	}
	return p, nil
}

// RemoteDocumentAllowed reports the OCR remote-URL policy for a
// model (used pre-dial by the handler; AC-129-03).
func (s *Service) RemoteDocumentAllowed(ctx context.Context, scope Scope, model string) bool {
	p, _ := s.trustPolicy(ctx, scope, "", model)
	return p.AllowRemoteDocumentURLs
}

// acquireEscrow creates the durable MEDIA_ESCROW hold, walking the
// active ledgers in deterministic order like batch/realtime.
func (s *Service) acquireEscrow(ctx context.Context, scope Scope, ownerID string, hold fixedpoint.Uint128Pico, expiresAtMs int64) (string, error) {
	ledgerIDs, err := s.Ledger.ResolveActiveLedgers(ctx, scope.OrgID, scope.ProjectID, scope.EnvID, scope.VirtualKeyID)
	if err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			return "", ErrLedgerUnresolved
		}
		return "", err
	}
	escrowID, err := s.MintID(idgen.PrefixEscrow)
	if err != nil {
		return "", err
	}
	if ownerID == "" {
		// Synchronous invocations own their escrow row.
		ownerID = escrowID
	}
	now := s.now()
	var lastBudgetErr error
	for _, ledgerID := range ledgerIDs {
		esc, cerr := s.Ledger.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
			ID: escrowID, OrgID: scope.OrgID,
			ProjectID: scope.ProjectID, EnvID: scope.EnvID, VirtualKeyID: scope.VirtualKeyID,
			LedgerID: ledgerID, EscrowKind: "MEDIA_ESCROW", OwnerResourceID: ownerID,
			BillingPeriodRefMs: now, EscrowedPicos: hold,
			ExpiresAtMs: expiresAtMs,
		})
		if cerr == nil {
			_ = esc
			return escrowID, nil
		}
		var budgetErr *ledger.BudgetExceededError
		if errors.As(cerr, &budgetErr) {
			lastBudgetErr = cerr
			continue
		}
		return "", cerr
	}
	if lastBudgetErr != nil {
		return "", fmt.Errorf("%w: %v", ErrEscrowBudgetExceeded, lastBudgetErr)
	}
	return "", ErrLedgerUnresolved
}

func (s *Service) releasePreDispatch(ctx context.Context, scope Scope, escrowID string) error {
	_, err := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true)
	return err
}

func (s *Service) settleEscrow(ctx context.Context, scope Scope, escrowID string, incurred fixedpoint.Uint128Pico, accuracy string) (*ledger.BudgetEscrow, error) {
	return s.Ledger.SettleMediaEscrow(ctx, scope.OrgID, escrowID, incurred, accuracy)
}

func microsOf(p fixedpoint.Uint128Pico) int64 {
	micros, _, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return 0
	}
	return micros
}

// settlementFields is the metering block shared by sync responses.
type settlementFields struct {
	EscrowID        string `json:"escrow_id"`
	EscrowPicoStr   string `json:"escrow_pico_str"`
	SettledPicoStr  string `json:"settled_pico_str"`
	SettledMicros   int64  `json:"settled_micros"`
	SettlementState string `json:"settlement_state"`
}

func settlementOf(esc *ledger.BudgetEscrow) settlementFields {
	return settlementFields{
		EscrowID:        esc.ID,
		EscrowPicoStr:   esc.EscrowedPicos.String(),
		SettledPicoStr:  esc.SettledPicos.String(),
		SettledMicros:   microsOf(esc.SettledPicos),
		SettlementState: esc.State,
	}
}

// parseImageSize parses "WIDTHxHEIGHT" with bounded dimensions.
func parseImageSize(size string) (width, height int64, err error) {
	wStr, hStr, ok := strings.Cut(strings.TrimSpace(size), "x")
	if !ok {
		return 0, 0, fmt.Errorf("%w: size must be WIDTHxHEIGHT", ErrInvalidInput)
	}
	width, err = strconv.ParseInt(strings.TrimSpace(wStr), 10, 64)
	if err != nil || width < 64 || width > 4096 {
		return 0, 0, fmt.Errorf("%w: image width out of bounds", ErrInvalidInput)
	}
	height, err = strconv.ParseInt(strings.TrimSpace(hStr), 10, 64)
	if err != nil || height < 64 || height > 4096 {
		return 0, 0, fmt.Errorf("%w: image height out of bounds", ErrInvalidInput)
	}
	if width*height > MaxImagePixels {
		return 0, 0, fmt.Errorf("%w: image pixels exceed ceiling", ErrInvalidInput)
	}
	return width, height, nil
}

func validModel(model string) bool {
	m := strings.TrimSpace(model)
	return m != "" && len(m) <= 128
}

// stagedReadyFile loads a READY staged input with the expected
// purpose, mapping quarantine/not-ready to the canonical denials.
func (s *Service) stagedReadyFile(ctx context.Context, scope Scope, fileID string, purpose staging.Purpose) (*staging.FileRecord, error) {
	rec, err := s.Staging.Get(ctx, scope.stagingScope(), fileID)
	if err != nil {
		return nil, err
	}
	if rec.Purpose != purpose {
		return nil, fmt.Errorf("%w: staged file purpose must be %s", ErrInvalidInput, purpose)
	}
	switch rec.State {
	case staging.StateReady:
		return rec, nil
	case staging.StateQuarantinedDLP:
		return nil, staging.ErrQuarantinedUnusable
	default:
		return nil, ErrFileNotReady
	}
}
