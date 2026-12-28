// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package security_test hosts the TP-IMP-0084 Wave W2 pre-egress DLP
// exit-gate suite (QA-owned, test-only harness).
package security_test

// TP-IMP-0084 — 0-outbound-byte pre-egress DLP verification across
// the W2 surfaces (TP-IMP-0077 guardrail pipeline streaming/sync
// chat, TP-IMP-0081 staged files/batch, TP-IMP-0083 media/OCR),
// proven at the egress boundary: a counting upstream witness server
// records every request and payload byte that leaves the gateway;
// denied cases must record exactly zero. Application logs are never
// used as proof. Egress-negative legs (redirect to metadata,
// DNS-rebinding name resolving to loopback, oversized-header
// smuggling) use production egress guards with dial/resolve
// witnesses.
//
// Run: CGO_ENABLED=0 go test ./tests/security/ -run TestW2PreEgressDLP -count=1

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/ingress/batch"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// ---- egress witness upstream (the packet-capture stand-in) ----

// w2DLPUpstream records every byte the gateway attempts to egress
// toward the provider. Zero recorded requests/bytes on a denied
// case is the 0-outbound-byte proof for the chat surface.
type w2DLPUpstream struct {
	srv   *httptest.Server
	mu    sync.Mutex
	reqs  int
	bytes int64
}

func (u *w2DLPUpstream) Requests() (int, int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.reqs, u.bytes
}

func (u *w2DLPUpstream) Reset() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reqs = 0
	u.bytes = 0
}

func newW2DLPUpstream(t *testing.T) *w2DLPUpstream {
	t.Helper()
	u := &w2DLPUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.reqs++
		u.bytes += int64(len(body))
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-w2gate\",\"object\":\"chat.completion.chunk\",\"model\":\"up\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-w2gate\",\"object\":\"chat.completion.chunk\",\"model\":\"up\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1,\"total_tokens\":4}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"id":"chatcmpl-w2gate","object":"chat.completion","model":"up","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func w2DLPFakeAKIA() string { return "AKIA" + "IOSFODNN7EXAMPLE" }

// ---- fixture wiring (mirrors the production serve construction) ----

type w2DLPEnv struct {
	st        *sqlite.Store
	db        *sql.DB
	clock     *atomic.Int64
	orgID     string
	projID    string
	envID     string
	vkeyRaw   string
	upstream  *w2DLPUpstream
	ts        *httptest.Server
	srv       *ingresshttp.Server
	vault     *vault.Store
	ledgerSvc *ledger.Service
	staging   *staging.Store
	mediaUp   *w2DLPMediaUpstream
	mgr       *snapshot.Manager
}

type w2DLPMediaUpstream struct {
	mu        sync.Mutex
	ocrCalls  int
	genCalls  int
	ocrResult media.OCRUpstreamResult
}

func (u *w2DLPMediaUpstream) counts() (int, int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.ocrCalls, u.genCalls
}

func (u *w2DLPMediaUpstream) GenerateImage(context.Context, media.Scope, string, string, string, string, string, int64, int64, int64) (media.ImageUpstreamResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.genCalls++
	return media.ImageUpstreamResult{Images: []media.UpstreamImage{{URL: "https://cdn.example/w2dlp.png", Width: 1024, Height: 1024}}}, nil
}
func (u *w2DLPMediaUpstream) EditImage(context.Context, media.Scope, string, string, string, string, string, int64, int64, int64, io.ReaderAt, io.ReaderAt, int64, int64) (media.ImageUpstreamResult, error) {
	return media.ImageUpstreamResult{}, nil
}
func (u *w2DLPMediaUpstream) SynthesizeSpeech(context.Context, media.Scope, string, string, string, string, string) (media.SpeechUpstreamResult, error) {
	return media.SpeechUpstreamResult{Audio: []byte("w2dlp"), ContentType: "audio/opus"}, nil
}
func (u *w2DLPMediaUpstream) TranscribeAudio(context.Context, media.Scope, string, string, string, bool, io.ReaderAt, int64) (media.TranscribeUpstreamResult, error) {
	return media.TranscribeUpstreamResult{Text: "hi", Language: "en", DurationMs: 1000}, nil
}
func (u *w2DLPMediaUpstream) ExtractOCR(context.Context, media.Scope, string, string, bool, json.RawMessage, io.ReaderAt, int64) (media.OCRUpstreamResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.ocrCalls++
	return u.ocrResult, nil
}
func (u *w2DLPMediaUpstream) SubmitVideo(context.Context, media.Scope, *media.JobRecord) error {
	return nil
}

type w2DLPTrust struct{}

func (w2DLPTrust) TrustPolicy(context.Context, media.Scope, string, string) (media.TrustPolicy, error) {
	return media.TrustPolicy{EndpointTrusted: true}, nil
}

func w2DLPPico(units, per uint64) fixedpoint.Uint128Pico {
	p, err := fixedpoint.FromUint64(units).MulU64(per)
	if err != nil {
		panic(err)
	}
	return p
}

type w2DLPMediaPricer struct{}

func (w2DLPMediaPricer) EstimateImage(_ context.Context, _ media.Scope, _ string, count, pixels uint64) (string, string, fixedpoint.Uint128Pico, error) {
	c, _ := w2DLPMediaPricer{}.ImageCost(context.Background(), media.Scope{}, "v", count, pixels)
	return "rcv_w2dlp", "conn_w2dlp_media", c, nil
}
func (w2DLPMediaPricer) ImageCost(_ context.Context, _ media.Scope, _ string, count, pixels uint64) (fixedpoint.Uint128Pico, error) {
	a := w2DLPPico(count, 40_000_000)
	b := w2DLPPico(pixels, 4)
	return a.Add(b)
}
func (w2DLPMediaPricer) EstimateVideo(_ context.Context, _ media.Scope, _ string, d int64) (string, string, fixedpoint.Uint128Pico, error) {
	c, _ := w2DLPMediaPricer{}.VideoCost(context.Background(), media.Scope{}, "m", "c", d)
	return "rcv_w2dlp", "conn_w2dlp_media", c, nil
}
func (w2DLPMediaPricer) VideoCost(_ context.Context, _ media.Scope, _ string, _ string, d int64) (fixedpoint.Uint128Pico, error) {
	if d < 0 {
		d = 0
	}
	return w2DLPPico(uint64(d), 100), nil
}
func (w2DLPMediaPricer) EstimateTTS(_ context.Context, _ media.Scope, _ string, chars uint64) (string, string, fixedpoint.Uint128Pico, error) {
	return "rcv_w2dlp", "conn_w2dlp_media", w2DLPPico(chars, 15), nil
}
func (w2DLPMediaPricer) TTSCost(_ context.Context, _ media.Scope, _ string, chars uint64) (fixedpoint.Uint128Pico, error) {
	return w2DLPPico(chars, 15), nil
}
func (w2DLPMediaPricer) EstimateAudio(_ context.Context, _ media.Scope, _ string, d int64) (string, string, fixedpoint.Uint128Pico, error) {
	c, _ := w2DLPMediaPricer{}.AudioCost(context.Background(), media.Scope{}, "v", d)
	return "rcv_w2dlp", "conn_w2dlp_media", c, nil
}
func (w2DLPMediaPricer) AudioCost(_ context.Context, _ media.Scope, _ string, d int64) (fixedpoint.Uint128Pico, error) {
	if d < 0 {
		d = 0
	}
	return w2DLPPico(uint64(d), 100), nil
}
func (w2DLPMediaPricer) EstimateOCR(_ context.Context, _ media.Scope, _ string, pages, annotated uint64) (string, string, fixedpoint.Uint128Pico, error) {
	c, _ := w2DLPMediaPricer{}.OCRCost(context.Background(), media.Scope{}, "v", pages, annotated)
	return "rcv_w2dlp", "conn_w2dlp_media", c, nil
}
func (w2DLPMediaPricer) OCRCost(_ context.Context, _ media.Scope, _ string, pages, annotated uint64) (fixedpoint.Uint128Pico, error) {
	a := w2DLPPico(pages, 1_500_000)
	b := w2DLPPico(annotated, 500_000)
	return a.Add(b)
}

type w2DLPBatchPricer struct{}

func (w2DLPBatchPricer) EstimateItem(_ context.Context, _ batch.Scope, _ string, body []byte) (string, string, fixedpoint.Uint128Pico, error) {
	tokens := pricing.EstimateTokensFromUTF8Bytes(int64(len(body)))
	p, err := fixedpoint.FromUint64(uint64(tokens * 2000)).Add(fixedpoint.FromUint64(fixedpoint.PicosPerMicro))
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	return "rcv_w2dlp_batch", "conn_w2dlp_batch", p, nil
}
func (w2DLPBatchPricer) ItemCost(_ context.Context, _ batch.Scope, _ string, _ string, u batch.Usage) (fixedpoint.Uint128Pico, bool, error) {
	return fixedpoint.FromUint64(uint64((u.InputTokens + u.OutputTokens + u.ReasoningTokens) * 2000)), false, nil
}

// w2DLPScannerAdapter mirrors the cmd/tanpopo wiring adapter from
// the files inspector to the media handler staged-scan port.
type w2DLPScannerAdapter struct{ inner *files.Handler }

func (a w2DLPScannerAdapter) ScanStaged(ctx context.Context, scope media.Scope, rec *staging.FileRecord) (*media.StagedScanResult, *media.ScanViolation) {
	res, viol := a.inner.ScanStaged(ctx, files.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, rec)
	if viol != nil {
		return nil, &media.ScanViolation{Kind: viol.Kind, Message: viol.Message}
	}
	return &media.StagedScanResult{MIMEType: res.MIMEType, SHA256Hex: res.SHA256Hex}, nil
}

func w2DLPInstallPlugin(t *testing.T, ctx context.Context, tmp string, pubPriv ed25519.PrivateKey, instSvc *installer.LifecycleService, catRepo *catalog.Repository, orgID string) string {
	t.Helper()
	extDir := filepath.Join(tmp, "src-w2dlp-decl")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("w2dlp plugin mkdir: %v", err)
	}
	manifest := `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/w2dlp-decl"
  name: "W2Gate DLP Adapter"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "declarative"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "w2dlp-decl"
    supportedDialects: ["openai_compatible"]
    nativePassthroughPrefix: "/native/anthropic"
    allowedNativePaths: ["v1/messages(/count_tokens)?", "chat/completions", "v1/chat/completions"]
    authMethods:
      - id: "bearer"
        mode: "host_blind_inject"
        headerName: "Authorization"
secretSlots:
  - slot: "api_key"
    requiredForAuthMethods: ["bearer"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:build_validation_probe"
    - "provider:transform_request"
    - "provider:transform_response"
    - "provider:transform_stream_chunk"
    - "provider:normalize_error"
adapter:
  slug: "w2dlp-decl"
  wireProtocol: "openai_chat_v1"
  auth:
    - id: "bearer"
      mode: "host_blind_inject"
      secretSlot: "api_key"
      headerName: "Authorization"
      valuePrefix: "Bearer "
`
	if err := os.WriteFile(filepath.Join(extDir, "manifest.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("w2dlp plugin manifest: %v", err)
	}
	tpkgPath := filepath.Join(tmp, "w2dlp-decl-1.0.0.tpkg")
	packRes, err := testharness.PackExtension(ctx, extDir, tpkgPath)
	if err != nil {
		t.Fatalf("w2dlp plugin pack: %v", err)
	}
	sig := ed25519.Sign(pubPriv, installer.SignatureSigningPayload("@acme/w2dlp-decl", "1.0.0", packRes.SHA256))
	staged, err := instSvc.StageFreshInstall(ctx, installer.StageInstallRequest{
		ArchivePath: tpkgPath,
		Source: installer.SourceSpec{
			Kind: installer.SourceKindLocalArchive, URI: "./w2dlp-decl.tpkg", ExpectedSHA256: packRes.SHA256,
		},
		Signature:   installer.ProvenanceSignature{PublisherOrRootSig: sig},
		ActorID:     "prc_w2dlp_op",
		TargetOrgID: orgID,
	})
	if err != nil {
		t.Fatalf("w2dlp plugin stage: %v", err)
	}
	rec, err := instSvc.ApproveAndActivate(ctx, installer.ApproveInstallRequest{
		InstallationID: staged.Installation.InstallationID, ExpectedVersion: staged.Installation.Version,
		ApproverPrincipalID: "prc_w2dlp_op", ActivateImmediately: true, OrgID: orgID,
	})
	if err != nil {
		t.Fatalf("w2dlp plugin approve: %v", err)
	}
	adp, err := catRepo.CreateProviderAdapter(ctx, catalog.CreateProviderAdapterParams{
		InstallationID: rec.InstallationID, AdapterSlug: "w2dlp-decl",
		SupportedDialects: []string{"openai"}, AllowedHosts: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("w2dlp plugin adapter: %v", err)
	}
	return adp.ID
}

func w2DLPNewEnv(t *testing.T) *w2DLPEnv {
	t.Helper()
	ctx := context.Background()
	clock := &atomic.Int64{}
	clock.Store(1_700_000_000_000)
	nowFn := func() int64 { return clock.Load() }
	tmp := t.TempDir()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(tmp, "w2dlp.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("w2dlp sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	auditLogger, err := audit.NewLogger(audit.LoggerConfig{DB: st.RawDB(), NowMs: nowFn})
	if err != nil {
		t.Fatalf("w2dlp audit logger: %v", err)
	}
	pubPub, pubPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("w2dlp keygen: %v", err)
	}
	keyring := trust.TrustedKeyring{PublisherPublicKeys: map[string]ed25519.PublicKey{"acme": pubPub}}
	org, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		Slug: "w2dlp-org", DisplayName: "W2Gate DLP Org", MinPluginTrust: storageport.MinTrustVerifiedOnly,
	})
	if err != nil {
		t.Fatalf("w2dlp org: %v", err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, storageport.CreateProjectParams{Slug: "w2dlp-proj", DisplayName: "W2Gate DLP Proj"})
	if err != nil {
		t.Fatalf("w2dlp proj: %v", err)
	}
	envRow, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, storageport.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("w2dlp env: %v", err)
	}
	now := nowFn()
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms)
		VALUES ('prc_w2dlp_op', NULL, 'HUMAN_LOCAL', 'op@w2dlp.test', 'ACTIVE', 1, ?, ?)`, now, now); err != nil {
		t.Fatalf("w2dlp operator: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_w2dlp_op', NULL, 'prc_w2dlp_op', 'INSTANCE', 'instance', 'OPERATOR', 1, ?)`, now); err != nil {
		t.Fatalf("w2dlp operator binding: %v", err)
	}
	upstream := newW2DLPUpstream(t)
	rawMaster := make([]byte, 32)
	if _, err := rand.Read(rawMaster); err != nil {
		t.Fatalf("w2dlp kek: %v", err)
	}
	kek, err := vault.NewStaticKEKProvider("kek-w2dlp", rawMaster)
	if err != nil {
		t.Fatalf("w2dlp kek provider: %v", err)
	}
	t.Cleanup(kek.Close)
	vStore, err := vault.NewStore(vault.Config{DB: st.RawDB(), KEK: kek, NowMs: nowFn, PostShredHook: st.CheckpointWAL})
	if err != nil {
		t.Fatalf("w2dlp vault: %v", err)
	}
	t.Cleanup(vStore.Close)
	mgr, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: st.RawDB(), NowMs: nowFn, Keyring: keyring})
	if err != nil {
		t.Fatalf("w2dlp snapshot mgr: %v", err)
	}
	catRepo, err := catalog.NewRepository(catalog.Config{DB: st.RawDB(), NowMs: nowFn, Snapshots: mgr, Keyring: keyring, Audit: auditLogger})
	if err != nil {
		t.Fatalf("w2dlp catalog: %v", err)
	}
	pluginsDir := filepath.Join(tmp, "plugins")
	instSvc, err := installer.NewLifecycleService(installer.ServiceConfig{
		DB: st.RawDB(), PluginsDir: pluginsDir, Keyring: keyring, Audit: auditLogger, NowMs: nowFn,
	})
	if err != nil {
		t.Fatalf("w2dlp installer: %v", err)
	}
	adpID := w2DLPInstallPlugin(t, ctx, tmp, pubPriv, instSvc, catRepo, org.ID)
	secMeta, err := vStore.SealSecret(ctx, vault.SealSecretParams{
		OrgID: org.ID, Name: "w2dlp-key", SecretKind: vault.SecretKindAPIKey, Plaintext: []byte("upstream-test-key"),
	})
	if err != nil {
		t.Fatalf("w2dlp seal: %v", err)
	}
	conn, err := catRepo.CreateProviderConnection(ctx, catalog.CreateProviderConnectionParams{
		OrgID: org.ID, AdapterID: adpID, Name: "w2dlp-conn", EndpointBaseURL: upstream.srv.URL,
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"}, DataRegion: "us",
		BillingMode: catalog.BillingModeCommercialAPI, AuthMode: catalog.AuthModeAPIKey,
		SecretBindings: []catalog.SecretBindingInput{
			{SlotName: "api_key", CredentialID: secMeta.ID, InjectMode: catalog.InjectModeHostBlind},
		},
	})
	if err != nil {
		t.Fatalf("w2dlp connection: %v", err)
	}
	conn, err = catRepo.TransitionConnectionState(ctx, org.ID, conn.ID, catalog.ConnStateValidating, conn.Version, "val")
	if err != nil {
		t.Fatalf("w2dlp conn validating: %v", err)
	}
	if _, err := catRepo.TransitionConnectionState(ctx, org.ID, conn.ID, catalog.ConnStateActive, conn.Version, "act"); err != nil {
		t.Fatalf("w2dlp conn active: %v", err)
	}
	lmod, err := catRepo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &org.ID, CanonicalSlug: "acme/chat-1", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{"streaming": "VERIFIED", "tool_calling": "VERIFIED"},
	})
	if err != nil {
		t.Fatalf("w2dlp logical model: %v", err)
	}
	if _, err := catRepo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: org.ID, ConnectionID: conn.ID, LogicalModelID: lmod.ID, UpstreamModelName: "up-w2dlp",
		AssuranceLevel: catalog.AssuranceVerified, State: catalog.DeployStateActiveHealthy,
		Pricing: snapshot.PricingNanoUSD{
			InputPer1MNanoUSD:  1_000_000_000,
			OutputPer1MNanoUSD: 2_000_000_000,
		},
		ConnectTimeoutMs: 5000, FirstByteTimeoutMs: 5000, IdleChunkTimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("w2dlp deployment: %v", err)
	}
	vkSvc, err := vkey.NewService(vkey.ServiceConfig{DB: st.RawDB(), NowMs: nowFn, Snapshots: mgr, AuditSink: auditLogger})
	if err != nil {
		t.Fatalf("w2dlp vkey svc: %v", err)
	}
	createdVK, err := vkSvc.Create(ctx, vkey.CreateParams{
		OrgID: org.ID, ProjectID: proj.ID, EnvID: envRow.ID, Name: "w2dlp-key",
		AllowedPlanes: "PROVIDER", AllowedRoutes: []string{"*"}, MaxConcurrentStreams: 16,
	})
	if err != nil {
		t.Fatalf("w2dlp vkey create: %v", err)
	}
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), Audit: auditLogger, NowMs: nowFn, LeaseTTLMs: 90_000})
	if err != nil {
		t.Fatalf("w2dlp ledger svc: %v", err)
	}
	if _, err := ledgerSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: org.ID, ScopeType: ledger.ScopeProject, ScopeID: proj.ID,
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: now - 10_000,
		PeriodEndMs: now + 86_400_000, HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatalf("w2dlp UpsertLedger: %v", err)
	}
	stagingStore, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), RootDir: filepath.Join(tmp, "staged"),
		Wrapper: files.VaultDEKWrapper{Vault: vStore},
		Audit:   auditLogger, NowMs: nowFn,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatalf("w2dlp staging.NewStore: %v", err)
	}
	t.Cleanup(func() { _ = stagingStore.Close() })
	guard := idempotency.NewGuard(idempotency.Config{DB: st.RawDB(), NowMs: nowFn})
	filesAuth := ingresshttp.NewStagedFilesAuthenticator()
	batchAuth := ingresshttp.NewStagedBatchAuthenticator()
	mediaAuth := ingresshttp.NewMediaAuthenticator()
	filesHandler, err := files.NewHandler(files.Handler{Store: stagingStore, Auth: filesAuth, Guard: guard})
	if err != nil {
		t.Fatalf("w2dlp files.NewHandler: %v", err)
	}
	batchSvc, err := batch.NewService(batch.Service{
		DB: st.RawDB(), Ledger: ledgerSvc, Staging: stagingStore,
		Pricer: w2DLPBatchPricer{}, Scanner: files.GuardrailTextScanner{},
		Audit: auditLogger, NowMs: nowFn,
	})
	if err != nil {
		t.Fatalf("w2dlp batch.NewService: %v", err)
	}
	batchHandler, err := batch.NewHandler(batch.Handler{Svc: batchSvc, Auth: batchAuth, Guard: guard})
	if err != nil {
		t.Fatalf("w2dlp batch.NewHandler: %v", err)
	}
	mediaUp := &w2DLPMediaUpstream{ocrResult: media.OCRUpstreamResult{
		Pages:          []media.OCRPageUpstream{{Page: 1, Markdown: "invoice total 42"}},
		PagesProcessed: 1,
	}}
	mediaSvc, err := media.NewService(media.Service{
		DB: st.RawDB(), Ledger: ledgerSvc, Staging: stagingStore,
		Pricer: w2DLPMediaPricer{}, Scanner: files.GuardrailTextScanner{},
		Redactor: media.SpanRedactor{}, Trust: w2DLPTrust{}, Upstream: mediaUp,
		NowMs: nowFn,
	})
	if err != nil {
		t.Fatalf("w2dlp media.NewService: %v", err)
	}
	mediaHandler, err := media.NewHandler(media.Handler{
		Svc: mediaSvc, Auth: mediaAuth, Guard: guard, Staging: stagingStore,
		Scanner: w2DLPScannerAdapter{inner: filesHandler},
	})
	if err != nil {
		t.Fatalf("w2dlp media.NewHandler: %v", err)
	}
	brk, err := broker.NewBlindBroker(broker.Config{
		Resolver: catRepo, PolicyResolver: catRepo, Vault: vStore,
		UnsealCap: vault.MintUnsealCapabilityForBroker(), Audit: auditLogger, NowMs: nowFn,
	})
	if err != nil {
		t.Fatalf("w2dlp broker: %v", err)
	}
	srv, err := ingresshttp.NewServer(ingresshttp.ServerConfig{
		Snapshots: mgr, Broker: brk, PluginsDir: pluginsDir, Audit: auditLogger,
		NowMs: nowFn, BudgetLedger: ledgerSvc, SSEHeartbeatInterval: 200 * time.Millisecond,
		FilesHandler: filesHandler, BatchHandler: batchHandler, MediaHandler: mediaHandler,
	})
	if err != nil {
		t.Fatalf("w2dlp server: %v", err)
	}
	filesAuth.Bind(srv)
	batchAuth.Bind(srv)
	mediaAuth.Bind(srv)
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("w2dlp snapshot refresh: %v", err)
	}
	return &w2DLPEnv{
		st: st, db: st.RawDB(), clock: clock, orgID: org.ID, projID: proj.ID, envID: envRow.ID,
		vkeyRaw: createdVK.SecretKey, upstream: upstream, ts: ts, srv: srv,
		vault: vStore, ledgerSvc: ledgerSvc, staging: stagingStore, mediaUp: mediaUp, mgr: mgr,
	}
}

func (e *w2DLPEnv) do(t *testing.T, method, path string, body []byte, contentType string) (int, map[string]any, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, e.ts.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("w2dlp request build: %v", err)
	}
	if e.vkeyRaw != "" {
		req.Header.Set("Authorization", "Bearer "+e.vkeyRaw)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("w2dlp %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, out, raw
}

func w2DLPErrorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("w2dlp parse error body %q: %v", raw, err)
	}
	return body.Error.Code
}

func w2DLPAssertZeroUpstream(t *testing.T, label string, u *w2DLPUpstream) {
	t.Helper()
	reqs, nbytes := u.Requests()
	if reqs != 0 || nbytes != 0 {
		t.Fatalf("w2dlp %s: upstream witness requests=%d bytes=%d, want exactly 0/0 (0-outbound-byte proof)", label, reqs, nbytes)
	}
}

func w2DLPUpload(t *testing.T, e *w2DLPEnv, purpose, filename string, data []byte) (int, map[string]any, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("purpose", purpose); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return e.do(t, http.MethodPost, "/v1/files", buf.Bytes(), mw.FormDataContentType())
}

func w2DLPPDFBytes(extra string) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.7\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	b.WriteString("2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj\n")
	b.WriteString("3 0 obj << /Type /Page /Contents <</Length 4>> >> endobj\n")
	b.WriteString(extra)
	b.WriteString("\ntrailer << /Root 1 0 R >>\n%%EOF\n")
	return []byte(b.String())
}

func (e *w2DLPEnv) stagedFileID(t *testing.T, purpose string) string {
	t.Helper()
	var id string
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT id FROM tenant_staged_files WHERE org_id = ? AND purpose = ? ORDER BY rowid DESC LIMIT 1`,
		e.orgID, purpose).Scan(&id); err != nil {
		t.Fatalf("w2dlp staged file lookup (%s): %v", purpose, err)
	}
	return id
}

func (e *w2DLPEnv) escrowCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM budget_escrows WHERE org_id = ?`, e.orgID).Scan(&n); err != nil {
		t.Fatalf("w2dlp escrow count: %v", err)
	}
	return n
}

func TestW2PreEgressDLPChatDeniedZeroUpstream(t *testing.T) {
	env := w2DLPNewEnv(t)
	secret := w2DLPFakeAKIA()

	t.Run("streaming_secret_zero_bytes", func(t *testing.T) {
		env.upstream.Reset()
		body := []byte(`{"model":"acme/chat-1","stream":true,"messages":[{"role":"user","content":"deploy key ` + secret + ` please"}]}`)
		code, _, raw := env.do(t, http.MethodPost, "/v1/chat/completions", body, "application/json")
		if code != http.StatusBadRequest || w2DLPErrorCode(t, raw) != "secret_detected_in_prompt" {
			t.Fatalf("streaming secret: code=%d body=%s, want 400 secret_detected_in_prompt", code, raw)
		}
		w2DLPAssertZeroUpstream(t, "streaming chat secret", env.upstream)
	})

	t.Run("sync_secret_zero_bytes", func(t *testing.T) {
		env.upstream.Reset()
		body := []byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"deploy key ` + secret + ` please"}]}`)
		code, _, raw := env.do(t, http.MethodPost, "/v1/chat/completions", body, "application/json")
		if code != http.StatusBadRequest || w2DLPErrorCode(t, raw) != "secret_detected_in_prompt" {
			t.Fatalf("sync secret: code=%d body=%s, want 400 secret_detected_in_prompt", code, raw)
		}
		w2DLPAssertZeroUpstream(t, "sync chat secret", env.upstream)
	})

	t.Run("clean_controls_egress_once", func(t *testing.T) {
		// Positive controls prove the zero-witness legs above are
		// attributable to the DLP denial, not a dead fixture.
		env.upstream.Reset()
		code, _, raw := env.do(t, http.MethodPost, "/v1/chat/completions",
			[]byte(`{"model":"acme/chat-1","messages":[{"role":"user","content":"hello gate"}]}`), "application/json")
		if code != http.StatusOK {
			t.Fatalf("clean sync control: code=%d body=%s, want 200", code, raw)
		}
		if reqs, nbytes := env.upstream.Requests(); reqs != 1 || nbytes == 0 {
			t.Fatalf("clean sync control upstream reqs=%d bytes=%d, want 1/>0", reqs, nbytes)
		}
		env.upstream.Reset()
		code, _, raw = env.do(t, http.MethodPost, "/v1/chat/completions",
			[]byte(`{"model":"acme/chat-1","stream":true,"messages":[{"role":"user","content":"hello gate"}]}`), "application/json")
		if code != http.StatusOK {
			t.Fatalf("clean streaming control: code=%d body=%s, want 200", code, raw)
		}
		if reqs, _ := env.upstream.Requests(); reqs != 1 {
			t.Fatalf("clean streaming control upstream reqs=%d, want 1", reqs)
		}
	})
}

func TestW2PreEgressDLPFilesBatchDeniedZeroEscrow(t *testing.T) {
	env := w2DLPNewEnv(t)
	secretLine := `{"custom_id":"a","method":"POST","url":"/v1/chat/completions","body":{"model":"acme/chat-1","messages":[{"role":"user","content":"key ` + w2DLPFakeAKIA() + `"}]}}` + "\n"

	t.Run("secret_upload_quarantined_422", func(t *testing.T) {
		code, _, raw := w2DLPUpload(t, env, "batch", "in.jsonl", []byte(secretLine))
		if code != http.StatusUnprocessableEntity || w2DLPErrorCode(t, raw) != "staged_file_dlp_quarantined" {
			t.Fatalf("secret upload: code=%d body=%s, want 422 staged_file_dlp_quarantined", code, raw)
		}
	})

	t.Run("batch_over_quarantined_denied_no_escrow", func(t *testing.T) {
		quarantinedID := env.stagedFileID(t, "batch")
		before := env.escrowCount(t)
		code, _, raw := env.do(t, http.MethodPost, "/v1/batches",
			[]byte(`{"input_file_id":"`+quarantinedID+`","endpoint":"/v1/chat/completions","completion_window":"24h"}`), "application/json")
		if code == http.StatusOK {
			t.Fatalf("batch over quarantined file succeeded: %s (must deny pre-escrow)", raw)
		}
		if got := env.escrowCount(t); got != before {
			t.Fatalf("escrows %d -> %d after DLP-denied batch path, want unchanged (no-charge pre-egress)", before, got)
		}
	})

	t.Run("clean_upload_ready_and_batch_queued", func(t *testing.T) {
		before := env.escrowCount(t)
		cleanLine := "{\"custom_id\":\"a\",\"body\":{\"model\":\"acme/chat-1\",\"messages\":[]}}\n"
		code, body, raw := w2DLPUpload(t, env, "batch", "in.jsonl", []byte(cleanLine))
		if code != http.StatusOK || body["status"] != "READY" {
			t.Fatalf("clean upload: code=%d body=%s, want 200 READY", code, raw)
		}
		fileID, _ := body["id"].(string)
		code2, body2, raw2 := env.do(t, http.MethodPost, "/v1/batches",
			[]byte(`{"input_file_id":"`+fileID+`","endpoint":"/v1/chat/completions","completion_window":"24h"}`), "application/json")
		if code2 != http.StatusOK || body2["status"] != "QUEUED" {
			t.Fatalf("clean batch create: code=%d body=%s, want 200 QUEUED", code2, raw2)
		}
		if got := env.escrowCount(t); got != before+1 {
			t.Fatalf("escrows %d -> %d after clean batch control, want +1 (control proves leg can spend)", before, got)
		}
		t.Logf("w2dlp evidence: clean_batch=%s", body2["id"])
	})
}

func TestW2PreEgressDLPMediaOCRDeniedZeroUpstream(t *testing.T) {
	env := w2DLPNewEnv(t)
	secretPDF := w2DLPPDFBytes("stream key " + w2DLPFakeAKIA())
	cleanPDF := w2DLPPDFBytes("invoice total 42")
	ocrBody := func(doc []byte) []byte {
		raw, _ := json.Marshal(map[string]string{
			"model":           "ocr-model",
			"document_base64": base64.StdEncoding.EncodeToString(doc),
		})
		return raw
	}

	ocrCalls := func() int { ocr, _ := env.mediaUp.counts(); return ocr }

	// Inline document arm: in-boundary staging scan quarantines the
	// secret-bearing document before any OCR dispatch.
	t.Run("inline_secret_denied_zero_upstream", func(t *testing.T) {
		before := ocrCalls()
		code, _, raw := env.do(t, http.MethodPost, "/v1/ocr", ocrBody(secretPDF), "application/json")
		if code != http.StatusUnprocessableEntity || w2DLPErrorCode(t, raw) != "dlp_unscanned_file_egress_blocked" {
			t.Fatalf("secret inline OCR: code=%d body=%s, want 422 dlp_unscanned_file_egress_blocked", code, raw)
		}
		if got := ocrCalls(); got != before {
			t.Fatalf("secret inline OCR upstream calls %d -> %d, want unchanged (0-outbound-byte pre-egress)", before, got)
		}
	})

	// Staged file_id arm: secret PDF upload quarantines; OCR over the
	// quarantined file is refused with zero upstream calls.
	t.Run("staged_secret_upload_quarantined", func(t *testing.T) {
		code, _, raw := w2DLPUpload(t, env, "ocr", "doc.pdf", secretPDF)
		if code != http.StatusUnprocessableEntity || w2DLPErrorCode(t, raw) != "staged_file_dlp_quarantined" {
			t.Fatalf("secret OCR upload: code=%d body=%s, want 422 staged_file_dlp_quarantined", code, raw)
		}
	})

	t.Run("ocr_over_quarantined_denied_zero_upstream", func(t *testing.T) {
		before := ocrCalls()
		quarantinedID := env.stagedFileID(t, "ocr")
		code, _, raw := env.do(t, http.MethodPost, "/v1/ocr",
			[]byte(`{"model":"ocr-model","file_id":"`+quarantinedID+`"}`), "application/json")
		if code == http.StatusOK {
			t.Fatalf("OCR over quarantined file succeeded: %s (must deny pre-dispatch)", raw)
		}
		if got := ocrCalls(); got != before {
			t.Fatalf("quarantined-file OCR upstream calls %d -> %d, want unchanged", before, got)
		}
	})

	// Clean control: same pipeline dispatches exactly once.
	t.Run("clean_inline_control_dispatches_once", func(t *testing.T) {
		before := ocrCalls()
		code, _, raw := env.do(t, http.MethodPost, "/v1/ocr", ocrBody(cleanPDF), "application/json")
		if code != http.StatusOK {
			t.Fatalf("clean OCR control: code=%d body=%s, want 200", code, raw)
		}
		if got := ocrCalls(); got != before+1 {
			t.Fatalf("clean OCR control upstream calls %d -> %d, want +1 (control proves leg can dispatch)", before, got)
		}
	})
}

// ---- egress negative legs (redirect / rebinding / oversized) ----

type w2DLPCountingResolver struct {
	inner egress.HostResolver
	mu    sync.Mutex
	hosts []string
}

func (r *w2DLPCountingResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	r.hosts = append(r.hosts, host)
	r.mu.Unlock()
	return r.inner.LookupNetIP(ctx, network, host)
}

func (r *w2DLPCountingResolver) lookedUp(host string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.hosts {
		if h == host {
			return true
		}
	}
	return false
}

type w2DLPRebindResolver struct{ addrs []netip.Addr }

func (r w2DLPRebindResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r.addrs, nil
}

func TestW2PreEgressDLPEgressNegatives(t *testing.T) {
	ctx := context.Background()

	t.Run("redirect_to_metadata_blocked_zero_target_bytes", func(t *testing.T) {
		var hits atomic.Int32
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Location", "http://169.254.169.254/latest/meta-data/")
			w.WriteHeader(http.StatusFound)
		}))
		defer redirector.Close()
		redirectPort := redirector.Listener.Addr().(*net.TCPAddr).Port
		resolver := &w2DLPCountingResolver{inner: egress.NewStdHostResolver()}
		client, err := egress.NewGuardedHTTPClient(egress.ClientConfig{
			Policy:                   egress.Policy{AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{redirectPort}, AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"}},
			Resolver:                 resolver,
			DenyCrossOriginRedirects: true,
			MaxRedirects:             5,
			Timeout:                  10 * time.Second,
		})
		if err != nil {
			t.Fatalf("w2dlp guarded client: %v", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, redirector.URL+"/redir", nil)
		if err != nil {
			t.Fatalf("w2dlp redirect request: %v", err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("w2dlp redirect to metadata status=%d, want canonical egress denial with zero target bytes", resp.StatusCode)
		}
		if !errors.Is(err, egress.ErrRedirectBlocked) && !errors.Is(err, egress.ErrMetadataBlocked) && !errors.Is(err, egress.ErrHostDenied) {
			t.Fatalf("w2dlp redirect err=%v, want canonical egress denial (ErrRedirectBlocked/ErrMetadataBlocked/ErrHostDenied)", err)
		}
		if got := hits.Load(); got != 1 {
			t.Fatalf("w2dlp redirector hits=%d, want 1 (first hop only; redirect target never dialed)", got)
		}
		if resolver.lookedUp("169.254.169.254") {
			t.Fatal("w2dlp metadata target was DNS-resolved/dialed; redirect denial must precede any target dial")
		}
	})

	t.Run("dns_rebinding_name_denied_zero_connections", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("w2dlp witness listener: %v", err)
		}
		defer func() { _ = ln.Close() }()
		var accepts atomic.Int32
		go func() {
			for {
				conn, aerr := ln.Accept()
				if aerr != nil {
					return
				}
				accepts.Add(1)
				_ = conn.Close()
			}
		}()
		port := ln.Addr().(*net.TCPAddr).Port
		dialer, err := egress.NewDialer(egress.DialerConfig{
			Policy:   egress.Policy{AllowedHosts: []string{"rebind.w2gate.example"}, AllowedPorts: []int{port}, AllowPrivateIP: false},
			Resolver: w2DLPRebindResolver{addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}},
		})
		if err != nil {
			t.Fatalf("w2dlp rebinding dialer: %v", err)
		}
		_, derr := dialer.DialContext(ctx, "tcp", fmt.Sprintf("rebind.w2gate.example:%d", port))
		if derr == nil {
			t.Fatal("w2dlp DNS-rebinding dial succeeded, want ErrPrivateIPBlocked denial")
		}
		if !errors.Is(derr, egress.ErrPrivateIPBlocked) {
			t.Fatalf("w2dlp rebinding err=%v, want ErrPrivateIPBlocked canonical denial", derr)
		}
		// Rejection happens pre-connect; give any (buggy) in-flight
		// dial a bounded chance to land, then prove zero connects.
		time.Sleep(100 * time.Millisecond)
		if got := accepts.Load(); got != 0 {
			t.Fatalf("w2dlp rebinding listener accepts=%d, want 0 (zero outbound bytes)", got)
		}
	})

	t.Run("oversized_header_smuggling_denied_zero_upstream", func(t *testing.T) {
		env := w2DLPNewEnv(t)
		env.upstream.Reset()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.ts.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"acme/chat-1","messages":[{"role":"user","content":"hello"}]}`))
		if err != nil {
			t.Fatalf("w2dlp oversized request build: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+env.vkeyRaw)
		req.Header.Set("Content-Type", "application/json")
		// 2 MiB single header value exceeds the ingress listener's
		// 1 MiB header ceiling (http.DefaultMaxHeaderBytes): the
		// request is denied before routing/guardrail/upstream.
		req.Header.Set("X-W2-DLP-Oversize", strings.Repeat("A", 2<<20))
		resp, derr := env.ts.Client().Do(req)
		if derr == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
				t.Fatalf("w2dlp oversized header status=%d, want 431 listener denial", resp.StatusCode)
			}
		}
		w2DLPAssertZeroUpstream(t, "oversized-header smuggling", env.upstream)
	})
}
