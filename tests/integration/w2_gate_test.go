// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package integration_test

// TP-IMP-0084 — Wave W2 exit gate integration suite (QA-owned,
// test-only harness). Re-executes the W2 settlement and capability
// legs against the implementing units' production services
// (TP-IMP-0081 batch/files, TP-IMP-0082 realtime, TP-IMP-0083 media)
// over one real SQLite ledger; it implements no production behavior.
// A red case names the owning unit/rule and fails the gate:
//
//   - TestW2GateIncurredUsageSettlementE2E (BRULE-018): metered ==
//     settled == rolled-up conservation for every terminated
//     session/job/ invocation — governed realtime close (cancel
//     arm), policy timeout termination, redeemed-direct unknown
//     usage (failure arm: full-escrow UNRECONCILED, never zero),
//     media post-dispatch failure vs pre-dispatch rejection,
//     batch cancel-before-dispatch vs partial finalize, and the
//     no-charge-on-denied-pre-egress case (DLP denial creates no
//     escrow and settles nothing).
//   - TestW2GateRealtimeCapabilityNegatives (BRULE-008): a
//     DIRECT_EPHEMERAL_BROKER create under mandates the provider
//     cannot satisfy (inline DLP, VPC pinning, mid-session
//     revocation, authoritative metering) denies with the full
//     unsatisfiable-control list, zero broker mints, zero sessions
//     and zero escrows; a revoked broker credential denies with
//     zero sessions and zero settled picos; redemption without a
//     verified provider report is refused; the governed control
//     succeeds in the same environment (negatives are
//     capability-attributable, not fixture breakage).
//
// Run: CGO_ENABLED=0 go test ./tests/integration/ -run TestW2Gate -count=1

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/ingress/batch"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// ---- shared W2 gate fixture ----

const (
	w2GateOrgID     = "org_w2gate_01"
	w2GateProjectID = "prj_w2gate_01"
	w2GateEnvID     = "env_w2gate_01"
	w2GateBaseMs    = int64(1_700_000_000_000)
	// Deterministic injected-pricer constants (test config, not
	// production pricing): oracles below restate the arithmetic
	// from metered quantities only.
	w2GateRTPicoPerMs    = uint64(2000)
	w2GateBatchPicoPerTx = uint64(2000)
)

type w2GateWrapper struct {
	db  *sql.DB
	key []byte
}

func (w *w2GateWrapper) ensurePEK(ctx context.Context, orgID, projectID string, now int64) error {
	if _, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, created_at_ms, rotated_at_ms) VALUES (?, 'kek-test', X'00', X'00', ?, ?)`, orgID, now, now); err != nil {
		return err
	}
	_, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, created_at_ms, rotated_at_ms) VALUES (?, ?, X'00', X'00', ?, ?)`, orgID, projectID, now, now)
	return err
}

func (w *w2GateWrapper) WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) ([]byte, int64, error) {
	if err := w.ensurePEK(ctx, orgID, projectID, w2GateBaseMs); err != nil {
		return nil, 0, err
	}
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, 0, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, 0, err
	}
	return gcm.Seal(nil, nil, fileDEK, []byte("w2gate-wrap:"+orgID+":"+projectID+":"+fileID)), 1, nil
}

func (w *w2GateWrapper) UnwrapFileDEK(_ context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, wrapped, []byte("w2gate-wrap:"+orgID+":"+projectID+":"+fileID))
}

// w2GateRTPricer: linear per-audio-ms pricing with the production
// 1-micro floor for a zero-usage session.
type w2GateRTPricer struct{}

func (w2GateRTPricer) EstimateSession(context.Context, realtime.Scope, string, string, int64) (string, fixedpoint.Uint128Pico, fixedpoint.Uint128Pico, error) {
	initP, err := fixedpoint.FromUint64(5_000_000).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	trancheP, err := fixedpoint.FromUint64(100_000).MulU64(fixedpoint.PicosPerMicro)
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	return "conn_w2gate_rt", initP, trancheP, nil
}

func (w2GateRTPricer) SessionCost(_ context.Context, _ realtime.Scope, _ string, inMs, outMs int64) (fixedpoint.Uint128Pico, bool, error) {
	total := uint64(inMs+outMs) * w2GateRTPicoPerMs
	if total == 0 {
		total = fixedpoint.PicosPerMicro
	}
	return fixedpoint.FromUint64(total), false, nil
}

func w2GateRTOraclePicos(inMs, outMs int64) uint64 {
	total := uint64(inMs+outMs) * w2GateRTPicoPerMs
	if total == 0 {
		return fixedpoint.PicosPerMicro
	}
	return total
}

type w2GateRTCaps struct{ caps realtime.ProviderCapabilities }

func (c w2GateRTCaps) Capabilities(context.Context, realtime.Scope, string) (realtime.ProviderCapabilities, error) {
	return c.caps, nil
}

type w2GateRTPolicy struct{ policy *realtime.PolicyRequirements }

func (p w2GateRTPolicy) Policy(context.Context, realtime.Scope, string, string) (realtime.PolicyRequirements, error) {
	return *p.policy, nil
}

// w2GateRTBroker is a counting DirectTokenBroker: the mint call is
// the egress witness for direct-mode credential issuance.
type w2GateRTBroker struct {
	calls int
	err   error
	token string
}

func (b *w2GateRTBroker) MintDirectToken(context.Context, realtime.Scope, *realtime.SessionRecord) (string, int64, error) {
	b.calls++
	if b.err != nil {
		return "", 0, b.err
	}
	if b.token == "" {
		return "ek_w2gate_secret", 1_700_000_600, nil
	}
	return b.token, 1_700_000_600, nil
}

var w2GateFullCaps = realtime.ProviderCapabilities{
	SupportsDirectEphemeralToken: true,
	DirectLocksSingleUse:         true,
	DirectLocksModel:             true,
	DirectLocksInstructions:      true,
	DirectLocksTools:             true,
	DirectEnforcesSessionCutoff:  true,
	DirectReportsServerSideUsage: true,
	SupportsGovernedBidiProxy:    true,
}

// openAI-like caps (ADR-CAND-23 §3.1 audit): direct tokens lock
// nothing, enforce no cutoff, report no server-side usage.
var w2GateOpenAILikeCaps = realtime.ProviderCapabilities{
	SupportsDirectEphemeralToken: true,
	SupportsGovernedBidiProxy:    true,
}

func w2GatePico(units, per uint64) fixedpoint.Uint128Pico {
	p, err := fixedpoint.FromUint64(units).MulU64(per)
	if err != nil {
		panic(err)
	}
	return p
}

type w2GateMediaPricer struct{}

func (w2GateMediaPricer) EstimateImage(_ context.Context, _ media.Scope, _ string, count, pixels uint64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := w2GateMediaPricer{}.ImageCost(context.Background(), media.Scope{}, "v", count, pixels)
	return "rcv_w2gate_img", "conn_w2gate_media", cost, nil
}
func (w2GateMediaPricer) ImageCost(_ context.Context, _ media.Scope, _ string, count, pixels uint64) (fixedpoint.Uint128Pico, error) {
	a := w2GatePico(count, 40_000_000)
	b := w2GatePico(pixels, 4)
	return a.Add(b)
}
func (w2GateMediaPricer) EstimateVideo(_ context.Context, _ media.Scope, _ string, durationMs int64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := w2GateMediaPricer{}.VideoCost(context.Background(), media.Scope{}, "m", "c", durationMs)
	return "rcv_w2gate_vid", "conn_w2gate_media", cost, nil
}
func (w2GateMediaPricer) VideoCost(_ context.Context, _ media.Scope, _ string, _ string, renderedMs int64) (fixedpoint.Uint128Pico, error) {
	if renderedMs < 0 {
		renderedMs = 0
	}
	return w2GatePico(uint64(renderedMs), 100), nil
}
func (w2GateMediaPricer) EstimateTTS(_ context.Context, _ media.Scope, _ string, chars uint64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := w2GateMediaPricer{}.TTSCost(context.Background(), media.Scope{}, "v", chars)
	return "rcv_w2gate_tts", "conn_w2gate_media", cost, nil
}
func (w2GateMediaPricer) TTSCost(_ context.Context, _ media.Scope, _ string, chars uint64) (fixedpoint.Uint128Pico, error) {
	return w2GatePico(chars, 15), nil
}
func (w2GateMediaPricer) EstimateAudio(_ context.Context, _ media.Scope, _ string, durationMs int64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := w2GateMediaPricer{}.AudioCost(context.Background(), media.Scope{}, "v", durationMs)
	return "rcv_w2gate_stt", "conn_w2gate_media", cost, nil
}
func (w2GateMediaPricer) AudioCost(_ context.Context, _ media.Scope, _ string, durationMs int64) (fixedpoint.Uint128Pico, error) {
	if durationMs < 0 {
		durationMs = 0
	}
	return w2GatePico(uint64(durationMs), 100), nil
}
func (w2GateMediaPricer) EstimateOCR(_ context.Context, _ media.Scope, _ string, pages, annotated uint64) (string, string, fixedpoint.Uint128Pico, error) {
	cost, _ := w2GateMediaPricer{}.OCRCost(context.Background(), media.Scope{}, "v", pages, annotated)
	return "rcv_w2gate_ocr", "conn_w2gate_media", cost, nil
}
func (w2GateMediaPricer) OCRCost(_ context.Context, _ media.Scope, _ string, pages, annotated uint64) (fixedpoint.Uint128Pico, error) {
	a := w2GatePico(pages, 1_500_000)
	b := w2GatePico(annotated, 500_000)
	return a.Add(b)
}

// w2GateMediaUpstream is a counting media.Upstream: every dispatch
// attempt is recorded before any programmed result/error.
type w2GateMediaUpstream struct {
	images      media.ImageUpstreamResult
	imageErr    error
	ocrResult   media.OCRUpstreamResult
	ocrErr      error
	generated   int
	edited      int
	speech      int
	transcribed int
	ocr         int
	submitted   int
	lastPrompt  string
}

func (u *w2GateMediaUpstream) GenerateImage(_ context.Context, _ media.Scope, _, _, prompt, _, _ string, _, _, _ int64) (media.ImageUpstreamResult, error) {
	u.generated++
	u.lastPrompt = prompt
	if u.imageErr != nil {
		return media.ImageUpstreamResult{}, u.imageErr
	}
	return u.images, nil
}
func (u *w2GateMediaUpstream) EditImage(_ context.Context, _ media.Scope, _, _, prompt, _, _ string, _, _, _ int64, image, mask io.ReaderAt, imageSize, maskSize int64) (media.ImageUpstreamResult, error) {
	u.edited++
	u.lastPrompt = prompt
	if u.imageErr != nil {
		return media.ImageUpstreamResult{}, u.imageErr
	}
	return u.images, nil
}
func (u *w2GateMediaUpstream) SynthesizeSpeech(_ context.Context, _ media.Scope, _, _, _, _, _ string) (media.SpeechUpstreamResult, error) {
	u.speech++
	return media.SpeechUpstreamResult{Audio: []byte("w2gate-opus"), ContentType: "audio/opus"}, nil
}
func (u *w2GateMediaUpstream) TranscribeAudio(_ context.Context, _ media.Scope, _, _, _ string, _ bool, audio io.ReaderAt, audioSize int64) (media.TranscribeUpstreamResult, error) {
	u.transcribed++
	return media.TranscribeUpstreamResult{Text: "hello", Language: "en", DurationMs: 1000}, nil
}
func (u *w2GateMediaUpstream) ExtractOCR(_ context.Context, _ media.Scope, _, _ string, _ bool, _ json.RawMessage, _ io.ReaderAt, _ int64) (media.OCRUpstreamResult, error) {
	u.ocr++
	if u.ocrErr != nil {
		return media.OCRUpstreamResult{}, u.ocrErr
	}
	return u.ocrResult, nil
}
func (u *w2GateMediaUpstream) SubmitVideo(_ context.Context, _ media.Scope, _ *media.JobRecord) error {
	u.submitted++
	return nil
}

type w2GateTrust struct{ policy media.TrustPolicy }

func (w2GateTrust) TrustPolicy(context.Context, media.Scope, string, string) (media.TrustPolicy, error) {
	return media.TrustPolicy{EndpointTrusted: true}, nil
}

type w2GateBatchPricer struct{}

func (w2GateBatchPricer) EstimateItem(_ context.Context, _ batch.Scope, _ string, itemBody []byte) (string, string, fixedpoint.Uint128Pico, error) {
	tokens := pricing.EstimateTokensFromUTF8Bytes(int64(len(itemBody)))
	p, err := fixedpoint.FromUint64(uint64(tokens * int64(w2GateBatchPicoPerTx))).Add(fixedpoint.FromUint64(fixedpoint.PicosPerMicro))
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	return "rcv_w2gate_batch", "conn_w2gate_batch", p, nil
}

func (w2GateBatchPricer) ItemCost(_ context.Context, _ batch.Scope, _ string, _ string, usage batch.Usage) (fixedpoint.Uint128Pico, bool, error) {
	total := usage.InputTokens + usage.OutputTokens + usage.ReasoningTokens
	return fixedpoint.FromUint64(uint64(total * int64(w2GateBatchPicoPerTx))), false, nil
}

type w2GateDispatcher struct{ calls int }

func (d *w2GateDispatcher) Dispatch(context.Context, batch.JobSnapshot) (string, error) {
	d.calls++
	return "w2gate_upstream_batch_1", nil
}

type w2GateEnv struct {
	db         *sql.DB
	ledger     *ledger.Service
	store      *staging.Store
	rtSvc      *realtime.Service
	rtBroker   *w2GateRTBroker
	rtPolicy   *realtime.PolicyRequirements
	rtCaps     *w2GateRTCaps
	rtScope    realtime.Scope
	mediaSvc   *media.Service
	mediaUp    *w2GateMediaUpstream
	mediaScope media.Scope
	batchSvc   *batch.Service
	batchScope batch.Scope
	nowMs      int64
	mintN      int
}

func w2GateFullMediaScope() media.Scope {
	grants := map[string]bool{}
	for _, g := range media.AllGrants {
		grants[g] = true
	}
	return media.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID, EnvID: w2GateEnvID, VirtualKeyID: "vky_w2gate_01", ModalityGrants: grants}
}

func w2GateNewEnv(t *testing.T) *w2GateEnv {
	t.Helper()
	ctx := context.Background()
	env := &w2GateEnv{nowMs: w2GateBaseMs, rtPolicy: &realtime.PolicyRequirements{}, rtBroker: &w2GateRTBroker{}}
	env.rtCaps = &w2GateRTCaps{caps: w2GateFullCaps}
	nowFn := func() int64 { return env.nowMs }
	dbPath := filepath.Join(t.TempDir(), "w2gate.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: nowFn})
	if err != nil {
		t.Fatalf("w2gate sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	env.db = st.RawDB()
	if _, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: w2GateOrgID, Slug: "w2gate-org", DisplayName: "W2Gate Org",
	}); err != nil {
		t.Fatalf("w2gate org: %v", err)
	}
	if _, err := st.Tenancy().CreateProject(ctx, w2GateOrgID, port.CreateProjectParams{
		ID: w2GateProjectID, Slug: "w2gate-proj", DisplayName: "W2Gate Proj",
	}); err != nil {
		t.Fatalf("w2gate proj: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("w2gate wrapper key: %v", err)
	}
	// Store-level legs isolate ledger/service semantics, so the
	// staging audit sink is deliberately nil here (appendAudit is a
	// no-op). The production-wiring audit path (DB audit logger, as
	// in cmd/tanpopo serve.go) is exercised by tests/security.
	store, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		RootDir:       filepath.Join(t.TempDir(), "staged"),
		Wrapper:       &w2GateWrapper{db: st.RawDB(), key: key},
		NowMs:         nowFn,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatalf("w2gate staging.NewStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	env.store = store
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: nowFn, LeaseTTLMs: 90_000})
	if err != nil {
		t.Fatalf("w2gate ledger.NewService: %v", err)
	}
	env.ledger = ledgerSvc
	if _, err := ledgerSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: w2GateOrgID, ScopeType: ledger.ScopeProject, ScopeID: w2GateProjectID,
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: env.nowMs - 10_000,
		PeriodEndMs: env.nowMs + 86_400_000, HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatalf("w2gate UpsertLedger: %v", err)
	}
	mintFn := func(prefix string) (string, error) {
		env.mintN++
		return fmt.Sprintf("%s_%026d", prefix, env.mintN), nil
	}
	env.rtScope = realtime.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID, EnvID: w2GateEnvID, VirtualKeyID: "vky_w2gate_01", PrincipalID: "prc_w2gate_01"}
	rtSvc, err := realtime.NewService(realtime.Service{
		DB: st.RawDB(), Dialect: port.DialectSQLite, Ledger: ledgerSvc,
		Pricer: w2GateRTPricer{}, Caps: env.rtCaps, Policy: w2GateRTPolicy{policy: env.rtPolicy},
		Broker: env.rtBroker, HMACKey: []byte("0123456789abcdef0123456789abcdef"),
		NowMs: nowFn, MintID: mintFn,
	})
	if err != nil {
		t.Fatalf("w2gate realtime.NewService: %v", err)
	}
	env.rtSvc = rtSvc
	env.mediaUp = &w2GateMediaUpstream{images: media.ImageUpstreamResult{
		Images: []media.UpstreamImage{{URL: "https://cdn.example/w2gate.png", Width: 1024, Height: 1024}},
	}}
	env.mediaScope = w2GateFullMediaScope()
	mediaSvc, err := media.NewService(media.Service{
		DB: st.RawDB(), Dialect: port.DialectSQLite, Ledger: ledgerSvc, Staging: store,
		Pricer: w2GateMediaPricer{}, Scanner: files.GuardrailTextScanner{},
		Redactor: media.SpanRedactor{}, Trust: w2GateTrust{}, Upstream: env.mediaUp,
		NowMs: nowFn, MintID: mintFn,
	})
	if err != nil {
		t.Fatalf("w2gate media.NewService: %v", err)
	}
	env.mediaSvc = mediaSvc
	env.batchScope = batch.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID, EnvID: w2GateEnvID, VirtualKeyID: "vky_w2gate_01"}
	batchSvc, err := batch.NewService(batch.Service{
		DB: st.RawDB(), Dialect: port.DialectSQLite, Ledger: ledgerSvc, Staging: store,
		Pricer: w2GateBatchPricer{}, Scanner: files.GuardrailTextScanner{}, NowMs: nowFn, MintID: mintFn,
	})
	if err != nil {
		t.Fatalf("w2gate batch.NewService: %v", err)
	}
	env.batchSvc = batchSvc
	return env
}

func (e *w2GateEnv) escrowCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM budget_escrows WHERE org_id = ?`, w2GateOrgID).Scan(&n); err != nil {
		t.Fatalf("w2gate escrow count: %v", err)
	}
	return n
}

func (e *w2GateEnv) settledPicosTotal(t *testing.T) string {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(),
		`SELECT settled_picos FROM budget_escrows WHERE org_id = ?`, w2GateOrgID)
	if err != nil {
		t.Fatalf("w2gate settled total: %v", err)
	}
	defer func() { _ = rows.Close() }()
	sum := fixedpoint.ZeroPico
	for rows.Next() {
		var s string
		if serr := rows.Scan(&s); serr != nil {
			t.Fatalf("w2gate settled scan: %v", serr)
		}
		p, perr := w2GateParsePicoCol(s)
		if perr != nil {
			t.Fatalf("w2gate settled parse %q: %v", s, perr)
		}
		if sum, perr = sum.Add(p); perr != nil {
			t.Fatalf("w2gate settled sum: %v", perr)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("w2gate settled rows: %v", err)
	}
	return sum.String()
}

func w2GateAssertConservation(t *testing.T, label string, esc *ledger.BudgetEscrow) {
	t.Helper()
	sum, err := esc.SettledPicos.Add(esc.ReleasedPicos)
	if err != nil {
		t.Fatalf("w2gate %s conservation add: %v", label, err)
	}
	if sum.Cmp(esc.EscrowedPicos) != 0 {
		t.Fatalf("w2gate %s conservation broken: settled %s + released %s != escrowed %s (state %s)",
			label, esc.SettledPicos, esc.ReleasedPicos, esc.EscrowedPicos, esc.State)
	}
}

func w2GateFakeAKIA() string { return "AKIA" + "IOSFODNN7EXAMPLE" }

// w2GateParsePicoCol parses a budget_escrows pico column (SQLite
// STRICT stores zero-padded 38-char text; PG-derived rows are plain
// decimal). Mirrors the W1 gate pad38 handling.
func w2GateParsePicoCol(s string) (fixedpoint.Uint128Pico, error) {
	s = strings.TrimSpace(s)
	if len(s) == 38 {
		return fixedpoint.ParseZeroPadded38(s)
	}
	return fixedpoint.ParseDecimalStr(s)
}

func (e *w2GateEnv) stageBatchReady(t *testing.T, lines []string) string {
	t.Helper()
	ctx := context.Background()
	data := []byte(strings.Join(lines, "\n") + "\n")
	scoped := staging.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID}
	sess, rec, err := e.store.BeginUpload(ctx, scoped, staging.UploadMeta{
		Filename: "in.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: int64(len(data)),
	})
	if err != nil {
		t.Fatalf("w2gate stage BeginUpload: %v", err)
	}
	if _, err := sess.Write(data); err != nil {
		t.Fatalf("w2gate stage Write: %v", err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatalf("w2gate stage Finish: %v", err)
	}
	sum := sha256.Sum256(data)
	if err := e.store.MarkReady(ctx, scoped, rec.ID, "application/x-ndjson", hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("w2gate stage MarkReady: %v", err)
	}
	return rec.ID
}

func w2GateJSONLItem(id, model string) string {
	return fmt.Sprintf(`{"custom_id":%q,"method":"POST","url":"/v1/chat/completions","body":{"model":%q,"messages":[{"role":"user","content":"hi"}]}}`, id, model)
}

func TestW2GateIncurredUsageSettlementE2E(t *testing.T) {
	ctx := context.Background()
	env := w2GateNewEnv(t)

	t.Run("realtime_close_settles_incurred_conserved", func(t *testing.T) {
		*env.rtPolicy = realtime.PolicyRequirements{}
		env.rtCaps.caps = w2GateFullCaps
		created, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeGoverned, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		if err != nil {
			t.Fatalf("w2gate governed create: %v", err)
		}
		if _, err := env.rtSvc.Redeem(ctx, env.rtScope, created.Session.ID, created.ConnectToken); err != nil {
			t.Fatalf("w2gate governed redeem: %v", err)
		}
		if err := env.rtSvc.AddAudioMillis(ctx, env.rtScope, created.Session.ID, 30_000, 29_000); err != nil {
			t.Fatalf("w2gate AddAudioMillis: %v", err)
		}
		sess, err := env.rtSvc.Close(ctx, env.rtScope, created.Session.ID, realtime.SettlementInput{
			UsageKnown: true, Model: "rt-model",
		})
		if err != nil {
			t.Fatalf("w2gate close: %v", err)
		}
		if sess.State != realtime.StateCompleted {
			t.Fatalf("w2gate closed state=%s, want COMPLETED", sess.State)
		}
		esc, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, created.Session.EscrowID)
		if err != nil {
			t.Fatalf("w2gate escrow: %v", err)
		}
		// Oracle: (30000+29000)ms * 2000 picos/ms, independent of pricer call.
		wantSettled := fixedpoint.FromUint64(w2GateRTOraclePicos(30_000, 29_000))
		if esc.SettledPicos.Cmp(wantSettled) != 0 {
			t.Fatalf("w2gate settled=%s, want incurred oracle %s (BRULE-018 metered==settled)", esc.SettledPicos, wantSettled)
		}
		if esc.State != ledger.EscrowStateSettledActual {
			t.Fatalf("w2gate escrow state=%s, want SETTLED_ACTUAL", esc.State)
		}
		w2GateAssertConservation(t, "realtime-close", esc)
		// Idempotent replay: settled_at/conservation unchanged, no double-book.
		again, err := env.rtSvc.Close(ctx, env.rtScope, created.Session.ID, realtime.SettlementInput{
			UsageKnown: true, Model: "rt-model",
		})
		if err != nil || again.State != realtime.StateCompleted {
			t.Fatalf("w2gate close replay=%+v err=%v", again, err)
		}
		esc2, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, created.Session.EscrowID)
		if err != nil {
			t.Fatalf("w2gate escrow replay: %v", err)
		}
		if esc2.SettledPicos.Cmp(esc.SettledPicos) != 0 {
			t.Fatalf("w2gate replay double-booked: %s -> %s", esc.SettledPicos, esc2.SettledPicos)
		}
		t.Logf("w2gate evidence: realtime_close settled_picos=%s escrowed_picos=%s", esc.SettledPicos, esc.EscrowedPicos)
	})

	t.Run("realtime_policy_timeout_settles_incurred", func(t *testing.T) {
		created, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeGoverned, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		if err != nil {
			t.Fatalf("w2gate timeout create: %v", err)
		}
		if _, err := env.rtSvc.Redeem(ctx, env.rtScope, created.Session.ID, created.ConnectToken); err != nil {
			t.Fatalf("w2gate timeout redeem: %v", err)
		}
		if err := env.rtSvc.AddAudioMillis(ctx, env.rtScope, created.Session.ID, 10_000, 0); err != nil {
			t.Fatalf("w2gate timeout AddAudioMillis: %v", err)
		}
		sess, err := env.rtSvc.TerminatePolicy(ctx, env.rtScope, created.Session.ID, realtime.SettlementInput{
			UsageKnown: true, Model: "rt-model",
		})
		if err != nil {
			t.Fatalf("w2gate TerminatePolicy: %v", err)
		}
		if sess.State != realtime.StateTerminatedPolicy {
			t.Fatalf("w2gate state=%s, want TERMINATED_POLICY", sess.State)
		}
		esc, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, created.Session.EscrowID)
		if err != nil {
			t.Fatalf("w2gate timeout escrow: %v", err)
		}
		wantSettled := fixedpoint.FromUint64(w2GateRTOraclePicos(10_000, 0))
		if esc.SettledPicos.Cmp(wantSettled) != 0 {
			t.Fatalf("w2gate timeout settled=%s, want incurred-so-far oracle %s (client never observes response; settlement still books)",
				esc.SettledPicos, wantSettled)
		}
		w2GateAssertConservation(t, "realtime-timeout", esc)
	})

	t.Run("realtime_unknown_usage_never_zero", func(t *testing.T) {
		*env.rtPolicy = realtime.PolicyRequirements{AllowDirectEphemeralBroker: true}
		created, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		if err != nil {
			t.Fatalf("w2gate direct create: %v", err)
		}
		if _, err := env.rtSvc.RedeemDirect(ctx, env.rtScope, created.Session.ID, realtime.DirectRedemptionProof{ProviderReportVerified: true}); err != nil {
			t.Fatalf("w2gate RedeemDirect: %v", err)
		}
		sess, err := env.rtSvc.Close(ctx, env.rtScope, created.Session.ID, realtime.SettlementInput{UsageKnown: false})
		if err != nil {
			t.Fatalf("w2gate unknown-usage close: %v", err)
		}
		if sess.SettlementAccuracy != realtime.AccuracyUnreconciled {
			t.Fatalf("w2gate accuracy=%s, want UNRECONCILED", sess.SettlementAccuracy)
		}
		esc, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, created.Session.EscrowID)
		if err != nil {
			t.Fatalf("w2gate unknown-usage escrow: %v", err)
		}
		if esc.State != ledger.EscrowStateSettledUnreconciled {
			t.Fatalf("w2gate escrow state=%s, want SETTLED_UNRECONCILED (failure arm never settles zero post-dispatch)", esc.State)
		}
		if esc.SettledPicos.Cmp(esc.EscrowedPicos) != 0 || esc.SettledPicos.IsZero() {
			t.Fatalf("w2gate settled=%s escrowed=%s, want full-hold settle", esc.SettledPicos, esc.EscrowedPicos)
		}
		if !esc.ReleasedPicos.IsZero() {
			t.Fatalf("w2gate released=%s, want 0 on UNRECONCILED full settle", esc.ReleasedPicos)
		}
		*env.rtPolicy = realtime.PolicyRequirements{}
	})

	t.Run("media_postdispatch_failure_full_hold_and_predispatch_release", func(t *testing.T) {
		// Hold oracle for 1024x1024 n=1 under the injected pricer:
		// 1*40_000_000 + (1024*1024)*4 = 44_194_304 picos.
		const wantHold = uint64(44_194_304)
		env.mediaUp.imageErr = errors.New("provider 500 after accepting request")
		_, err := env.mediaSvc.GenerateImage(ctx, env.mediaScope, media.GenerateImageRequest{
			Model: "img-model", Prompt: "a fox", Size: "1024x1024", N: 1,
		})
		if !errors.Is(err, media.ErrUpstreamFailed) {
			t.Fatalf("w2gate media post-dispatch err=%v, want ErrUpstreamFailed", err)
		}
		var state, settledStr, escrowedStr string
		if err := env.db.QueryRowContext(ctx,
			`SELECT state, settled_picos, escrowed_picos FROM budget_escrows WHERE org_id = ? AND escrow_kind = 'MEDIA_ESCROW' ORDER BY rowid DESC LIMIT 1`,
			w2GateOrgID).Scan(&state, &settledStr, &escrowedStr); err != nil {
			t.Fatalf("w2gate media escrow read: %v", err)
		}
		settledPico, perr := w2GateParsePicoCol(settledStr)
		if perr != nil {
			t.Fatalf("w2gate media settled parse %q: %v", settledStr, perr)
		}
		escrowedPico, perr := w2GateParsePicoCol(escrowedStr)
		if perr != nil {
			t.Fatalf("w2gate media escrowed parse %q: %v", escrowedStr, perr)
		}
		wantPico := fixedpoint.FromUint64(wantHold)
		if state != ledger.EscrowStateSettledUnreconciled || settledPico.Cmp(wantPico) != 0 || escrowedPico.Cmp(wantPico) != 0 {
			t.Fatalf("w2gate media failure escrow state=%s settled=%s escrowed=%s, want SETTLED_UNRECONCILED %d/%d",
				state, settledStr, escrowedStr, wantHold, wantHold)
		}
		env.mediaUp.imageErr = fmt.Errorf("dial failed before send: %w", media.ErrUpstreamPreDispatch)
		_, err = env.mediaSvc.GenerateImage(ctx, env.mediaScope, media.GenerateImageRequest{
			Model: "img-model", Prompt: "a fox", Size: "1024x1024", N: 1,
		})
		env.mediaUp.imageErr = nil
		if !errors.Is(err, media.ErrUpstreamFailed) {
			t.Fatalf("w2gate media pre-dispatch err=%v, want ErrUpstreamFailed", err)
		}
		var state2, settled2 string
		if err := env.db.QueryRowContext(ctx,
			`SELECT state, settled_picos FROM budget_escrows WHERE org_id = ? AND escrow_kind = 'MEDIA_ESCROW' ORDER BY rowid DESC LIMIT 1`,
			w2GateOrgID).Scan(&state2, &settled2); err != nil {
			t.Fatalf("w2gate media pre-dispatch escrow read: %v", err)
		}
		settled2Pico, perr := w2GateParsePicoCol(settled2)
		if perr != nil {
			t.Fatalf("w2gate media settled2 parse %q: %v", settled2, perr)
		}
		if state2 != ledger.EscrowStateReleasedAborted || !settled2Pico.IsZero() {
			t.Fatalf("w2gate media pre-dispatch state=%s settled=%s, want RELEASED_ABORTED/0 (verifiably unexecuted releases in full)",
				state2, settled2)
		}
	})

	t.Run("batch_cancel_predispatch_and_partial_finalize", func(t *testing.T) {
		cancelFile := env.stageBatchReady(t, []string{w2GateJSONLItem("a", "m1")})
		job, err := env.batchSvc.Create(ctx, env.batchScope, batch.DialectOpenAI, batch.CreateRequest{
			InputFileID: cancelFile, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
		})
		if err != nil {
			t.Fatalf("w2gate batch create (cancel arm): %v", err)
		}
		cancelled, err := env.batchSvc.Cancel(ctx, env.batchScope, batch.DialectOpenAI, job.ID)
		if err != nil {
			t.Fatalf("w2gate batch Cancel: %v", err)
		}
		if cancelled.State != batch.StateCancelled {
			t.Fatalf("w2gate batch state=%s, want CANCELLED", cancelled.State)
		}
		esc, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, job.EscrowID)
		if err != nil {
			t.Fatalf("w2gate batch cancel escrow: %v", err)
		}
		if esc.State != ledger.EscrowStateReleasedAborted || !esc.SettledPicos.IsZero() {
			t.Fatalf("w2gate batch cancel escrow state=%s settled=%s, want RELEASED_ABORTED/0", esc.State, esc.SettledPicos)
		}
		w2GateAssertConservation(t, "batch-cancel", esc)

		fileID := env.stageBatchReady(t, []string{
			w2GateJSONLItem("a", "m1"), w2GateJSONLItem("b", "m1"), w2GateJSONLItem("c", "m1"),
		})
		job2, err := env.batchSvc.Create(ctx, env.batchScope, batch.DialectOpenAI, batch.CreateRequest{
			InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
		})
		if err != nil {
			t.Fatalf("w2gate batch create (finalize arm): %v", err)
		}
		if _, err := env.batchSvc.ClaimNext(ctx, env.batchScope); err != nil {
			t.Fatalf("w2gate batch ClaimNext: %v", err)
		}
		dispatcher := &w2GateDispatcher{}
		if _, err := env.batchSvc.DispatchClaimed(ctx, env.batchScope, dispatcher, job2.ID); err != nil {
			t.Fatalf("w2gate batch DispatchClaimed: %v", err)
		}
		if dispatcher.calls != 1 {
			t.Fatalf("w2gate batch dispatcher calls=%d, want 1", dispatcher.calls)
		}
		outcomes := []batch.ItemOutcome{
			{LineIndex: 0, CustomID: "a", Outcome: batch.OutcomeSucceeded, InputTokens: 100, OutputTokens: 50, UsageKnown: true},
			{LineIndex: 1, CustomID: "b", Outcome: batch.OutcomeFailedBilled, InputTokens: 10, OutputTokens: 5, UsageKnown: true},
			{LineIndex: 2, CustomID: "c", Outcome: batch.OutcomeFailedUnexecuted, UsageKnown: true},
		}
		done, err := env.batchSvc.Finalize(ctx, env.batchScope, job2.ID, batch.StateCompleted, outcomes)
		if err != nil {
			t.Fatalf("w2gate batch Finalize: %v", err)
		}
		// Oracle: (100+50 + 10+5) tokens * 2000 picos; unexecuted item settles 0.
		wantSettled := fixedpoint.FromUint64((150 + 15) * w2GateBatchPicoPerTx)
		if done.State != batch.StateCompleted || done.SettledPicos.Cmp(wantSettled) != 0 {
			t.Fatalf("w2gate batch done state/settled=%s/%s, want COMPLETED/%s", done.State, done.SettledPicos, wantSettled)
		}
		esc2, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, job2.EscrowID)
		if err != nil {
			t.Fatalf("w2gate batch finalize escrow: %v", err)
		}
		if esc2.State != ledger.EscrowStateSettledActual || esc2.SettledPicos.Cmp(wantSettled) != 0 {
			t.Fatalf("w2gate batch escrow state/settled=%s/%s, want SETTLED_ACTUAL/%s", esc2.State, esc2.SettledPicos, wantSettled)
		}
		w2GateAssertConservation(t, "batch-finalize", esc2)
		again, err := env.batchSvc.Finalize(ctx, env.batchScope, job2.ID, batch.StateCompleted, outcomes)
		if err != nil {
			t.Fatalf("w2gate batch Finalize replay: %v", err)
		}
		if again.SettledAtMs != done.SettledAtMs || again.SettledPicos.Cmp(wantSettled) != 0 {
			t.Fatalf("w2gate batch replay double-booked: settled_at %d->%d settled %s->%s",
				done.SettledAtMs, again.SettledAtMs, done.SettledPicos, again.SettledPicos)
		}
	})

	t.Run("denied_pre_egress_no_charge", func(t *testing.T) {
		escrowsBefore := env.escrowCount(t)
		settledBefore := env.settledPicosTotal(t)
		generatedBefore := env.mediaUp.generated
		_, err := env.mediaSvc.GenerateImage(ctx, env.mediaScope, media.GenerateImageRequest{
			Model: "img-model", Prompt: "draw with key " + w2GateFakeAKIA(), Size: "1024x1024", N: 1,
		})
		if !errors.Is(err, media.ErrPreEgressDLPBlocked) {
			t.Fatalf("w2gate DLP-denied media err=%v, want ErrPreEgressDLPBlocked", err)
		}
		if env.mediaUp.generated != generatedBefore {
			t.Fatalf("w2gate DLP denial dispatched upstream (%d calls)", env.mediaUp.generated-generatedBefore)
		}
		if got := env.escrowCount(t); got != escrowsBefore {
			t.Fatalf("w2gate DLP denial created escrows: %d -> %d, want no-charge pre-egress", escrowsBefore, got)
		}
		if got := env.settledPicosTotal(t); got != settledBefore {
			t.Fatalf("w2gate DLP denial settled picos drifted: %s -> %s, want no-charge", settledBefore, got)
		}
		// Staged-content arm: secret-bearing batch JSONL is denied by
		// the files inspector (BRULE-026) before any batch escrow.
		scoped := staging.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID}
		secretLine := `{"custom_id":"x","method":"POST","url":"/v1/chat/completions","body":{"model":"m1","messages":[{"role":"user","content":"key ` + w2GateFakeAKIA() + `"}]}}` + "\n"
		sess, rec, err := env.store.BeginUpload(ctx, scoped, staging.UploadMeta{
			Filename: "secret.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: int64(len(secretLine)),
		})
		if err != nil {
			t.Fatalf("w2gate secret stage BeginUpload: %v", err)
		}
		if _, err := sess.Write([]byte(secretLine)); err != nil {
			t.Fatalf("w2gate secret stage Write: %v", err)
		}
		if err := sess.Finish(ctx); err != nil {
			t.Fatalf("w2gate secret stage Finish: %v", err)
		}
		handler, err := files.NewHandler(files.Handler{
			Store: env.store,
			Auth: files.AuthenticatorFunc(func(http.ResponseWriter, *http.Request, string) (files.Scope, func(), bool) {
				return files.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID}, func() {}, true
			}),
		})
		if err != nil {
			t.Fatalf("w2gate files.NewHandler: %v", err)
		}
		staged, err := env.store.Get(ctx, scoped, rec.ID)
		if err != nil {
			t.Fatalf("w2gate secret stage Get: %v", err)
		}
		_, viol := handler.ScanStaged(ctx, files.Scope{OrgID: w2GateOrgID, ProjectID: w2GateProjectID}, staged)
		if viol == nil || viol.Kind != "dlp" {
			t.Fatalf("w2gate secret staged scan viol=%+v, want dlp violation (BRULE-026 pre-egress)", viol)
		}
		if got := env.escrowCount(t); got != escrowsBefore {
			t.Fatalf("w2gate staged DLP denial created escrows: %d -> %d, want no-charge pre-egress", escrowsBefore, got)
		}
		if got := env.settledPicosTotal(t); got != settledBefore {
			t.Fatalf("w2gate staged DLP denial settled drifted: %s -> %s, want no-charge", settledBefore, got)
		}
	})
}

func TestW2GateRealtimeCapabilityNegatives(t *testing.T) {
	ctx := context.Background()
	env := w2GateNewEnv(t)

	sessionCount := func(st *testing.T) int {
		st.Helper()
		var n int
		if err := env.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM realtime_sessions WHERE org_id = ?`, w2GateOrgID).Scan(&n); err != nil {
			st.Fatalf("w2gate session count: %v", err)
		}
		return n
	}
	assertZeroSessionsAndSettled := func(st *testing.T, label string) {
		st.Helper()
		if got := sessionCount(st); got != 0 {
			st.Fatalf("w2gate %s: sessions=%d, want 0 (denied create must persist nothing)", label, got)
		}
		if got := env.settledPicosTotal(st); got != "0" {
			st.Fatalf("w2gate %s: settled picos=%s, want 0 (zero bytes delivered, zero charged)", label, got)
		}
	}

	t.Run("direct_mandates_unsatisfiable_denies_zero_mint", func(t *testing.T) {
		*env.rtPolicy = realtime.PolicyRequirements{
			AllowDirectEphemeralBroker:   true,
			RequireInlineFrameDLP:        true,
			RequireVPCEgressPinning:      true,
			RequireMidSessionRevocation:  true,
			RequireAuthoritativeMetering: true,
		}
		env.rtCaps.caps = w2GateOpenAILikeCaps
		env.rtBroker.calls = 0
		_, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		var mismatch *realtime.CapabilityMismatchError
		if !errors.As(err, &mismatch) {
			t.Fatalf("w2gate direct err=%v, want CapabilityMismatchError (BRULE-008)", err)
		}
		if !errors.Is(err, realtime.ErrDirectModeCapabilityMismatch) {
			t.Fatalf("w2gate direct err=%v, want errors.Is ErrDirectModeCapabilityMismatch", err)
		}
		found := map[string]bool{}
		for _, u := range mismatch.Unsatisfied {
			found[u.Control] = true
		}
		for _, want := range []string{
			"inline_frame_dlp_unenforceable_in_direct_mode",
			"vpc_egress_pinning_unenforceable_in_direct_mode",
			"mid_session_revocation_unenforceable_in_direct_mode",
			"authoritative_metering_unavailable_in_direct_mode",
		} {
			if !found[want] {
				t.Fatalf("w2gate unsatisfied=%v, missing %q (mismatched broker must deny with controls listed)", mismatch.Unsatisfied, want)
			}
		}
		if env.rtBroker.calls != 0 {
			t.Fatalf("w2gate broker mints=%d, want 0 (zero bytes/credentials delivered on capability denial)", env.rtBroker.calls)
		}
		assertZeroSessionsAndSettled(t, "capability-denied direct")
		if got := env.escrowCount(t); got != 0 {
			t.Fatalf("w2gate capability-denied escrows=%d, want 0", got)
		}
	})

	t.Run("revoked_broker_credential_denies", func(t *testing.T) {
		*env.rtPolicy = realtime.PolicyRequirements{AllowDirectEphemeralBroker: true}
		env.rtCaps.caps = w2GateFullCaps
		env.rtBroker.calls = 0
		env.rtBroker.err = errors.New("broker credential revoked")
		_, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		env.rtBroker.err = nil
		if err == nil {
			t.Fatal("w2gate revoked-broker create succeeded, want fail-closed denial")
		}
		if env.rtBroker.calls != 1 {
			t.Fatalf("w2gate broker mints=%d, want exactly 1 attempted mint (the revoked credential)", env.rtBroker.calls)
		}
		assertZeroSessionsAndSettled(t, "revoked-broker direct")
	})

	t.Run("redeem_without_provider_proof_denies", func(t *testing.T) {
		*env.rtPolicy = realtime.PolicyRequirements{AllowDirectEphemeralBroker: true}
		env.rtCaps.caps = w2GateFullCaps
		created, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeDirect, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		if err != nil {
			t.Fatalf("w2gate proof-leg direct create: %v", err)
		}
		if _, err := env.rtSvc.RedeemDirect(ctx, env.rtScope, created.Session.ID, realtime.DirectRedemptionProof{}); !errors.Is(err, realtime.ErrRedemptionProofRequired) {
			t.Fatalf("w2gate proofless redeem err=%v, want ErrRedemptionProofRequired", err)
		}
		sess, err := env.rtSvc.Get(ctx, env.rtScope, created.Session.ID)
		if err != nil {
			t.Fatalf("w2gate Get after denied redeem: %v", err)
		}
		if sess.State != realtime.StateConnectTokenIssued {
			t.Fatalf("w2gate state=%s after proofless redeem, want CONNECT_TOKEN_ISSUED (zero media delivered)", sess.State)
		}
		esc, err := env.ledger.GetBudgetEscrow(ctx, w2GateOrgID, created.Session.EscrowID)
		if err != nil {
			t.Fatalf("w2gate proof-leg escrow: %v", err)
		}
		if esc.State != ledger.EscrowStateActive || !esc.SettledPicos.IsZero() {
			t.Fatalf("w2gate escrow state=%s settled=%s after denied redeem, want ACTIVE/0 (nothing delivered, nothing charged)", esc.State, esc.SettledPicos)
		}
	})

	t.Run("governed_control_succeeds", func(t *testing.T) {
		*env.rtPolicy = realtime.PolicyRequirements{}
		created, err := env.rtSvc.Create(ctx, env.rtScope, realtime.CreateRequest{
			Mode: realtime.ModeGoverned, Model: "rt-model", MaxSessionDurationMs: 1_800_000,
		})
		if err != nil {
			t.Fatalf("w2gate governed control create: %v", err)
		}
		sess, err := env.rtSvc.Redeem(ctx, env.rtScope, created.Session.ID, created.ConnectToken)
		if err != nil {
			t.Fatalf("w2gate governed control redeem: %v", err)
		}
		if sess.State != realtime.StateActiveStreaming {
			t.Fatalf("w2gate governed control state=%s, want ACTIVE_STREAMING", sess.State)
		}
	})
}
