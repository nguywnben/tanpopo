// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	vkcluster "github.com/nguywnben/tanpopo/internal/cluster/valkey"
	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/ratelimit"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// tp70HedgeBarrierGuard is an anti-hang guard for the barrier
// leg in TestTP70HedgedRaceWinnerOnlyBytes (PAND-173); the
// success path releases via claim-time cancellation.
const tp70HedgeBarrierGuard = 30 * time.Second

func tp70Int64(v int64) *int64 { return &v }

func tp70Match(vkID, projectID string) snapshot.KeyMatchResult {
	return snapshot.KeyMatchResult{Key: &snapshot.VirtualKeyView{
		ID:        vkID,
		OrgID:     "org_70",
		ProjectID: projectID,
		EnvID:     "env_70",
	}}
}

func tp70Server(maxStreams int64) *Server {
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	return &Server{
		rateLimiter: ratelimit.NewMemoryLimiter(ratelimit.Config{Now: func() time.Time { return clk.Now() }}),
	}
}

func tp70Pre(maxStreams int64, priority ratelimit.Priority) *preAdmissionDecision {
	return &preAdmissionDecision{
		effPolicy: policyengine.EffectivePolicy{
			MaxConcurrentStreams: tp70Int64(maxStreams),
		},
		priority: priority,
	}
}

// AC-034-01 adoption: a second Virtual Key in the same project is
// bulkhead-denied while the first key holds the project streams.
func TestTP70HierarchyStreamBulkheadAcrossKeys(t *testing.T) {
	t.Parallel()
	s := tp70Server(2)
	ctx := context.Background()

	matchA := tp70Match("vk_a", "prj_70")
	matchB := tp70Match("vk_b", "prj_70")

	acquire := func(match snapshot.KeyMatchResult) (*admissionLease, *httptest.ResponseRecorder, bool) {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`))
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		adm, ok := s.acquireRateLimits(rec, req, "req_70", match, tp70Pre(2, ratelimit.PriorityMissionCritical), true)
		return adm, rec, ok
	}

	admA1, _, ok := acquire(matchA)
	if !ok {
		t.Fatal("first stream must admit")
	}
	admB1, _, ok := acquire(matchB)
	if !ok {
		t.Fatal("second stream (other key, same project) must admit up to cap")
	}
	admB2, recB2, ok := acquire(matchB)
	if ok {
		admB2.Release()
		t.Fatal("third stream must bulkhead-deny at the shared cap")
	}
	if !strings.Contains(recB2.Body.String(), "concurrency_limit_exceeded") {
		t.Fatalf("denial must carry concurrency_limit_exceeded, got %s", recB2.Body.String())
	}
	if recB2.Header().Get("X-Tanpopo-RateLimit-Scope") == "" {
		t.Fatal("denial must carry X-Tanpopo-RateLimit-Scope")
	}
	admA1.Release()
	admB1.Release()
	if adm, _, ok := acquire(matchB); !ok || adm == nil {
		t.Fatal("released bulkhead capacity must admit again")
	} else {
		adm.Release()
	}
}

// AC-034-02 adoption: BATCH_BACKFILL sheds at 80% stream utilization
// while MISSION_CRITICAL proceeds.
func TestTP70PrioritySheddingAtAdmission(t *testing.T) {
	t.Parallel()
	s := tp70Server(10)
	ctx := context.Background()
	match := tp70Match("vk_a", "prj_70")
	pre := tp70Pre(10, ratelimit.PriorityMissionCritical)

	levels := hierarchyLevelsForRequest(match, pre)
	projectScope := levels[1].Scope
	var held []*ratelimit.StreamLease
	for i := 0; i < 8; i++ {
		lease, _, err := s.rateLimiter.AcquireStreamSlot(ctx, projectScope, 10)
		if err != nil {
			t.Fatalf("setup hold %d: %v", i+1, err)
		}
		held = append(held, lease)
	}
	defer func() {
		for _, l := range held {
			l.Release()
		}
	}()

	// BATCH_BACKFILL sheds with 503 priority_load_shed.
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	batchPre := tp70Pre(10, ratelimit.PriorityBatchBackfill)
	if _, ok := s.acquireRateLimits(rec, req, "req_batch", match, batchPre, false); ok {
		t.Fatal("batch request must shed at 80% utilization")
	}
	if !strings.Contains(rec.Body.String(), "priority_load_shed") {
		t.Fatalf("batch denial must be priority_load_shed, got %s", rec.Body.String())
	}

	// MISSION_CRITICAL is admitted.
	req2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`)).WithContext(ctx)
	rec2 := httptest.NewRecorder()
	adm, ok := s.acquireRateLimits(rec2, req2, "req_mc", match, pre, false)
	if !ok {
		t.Fatalf("mission-critical must survive shedding, got %s", rec2.Body.String())
	}
	adm.Release()
}

// AC-036-02/03 adoption (pre-stream half): with the server draining,
// pump errors classify as server_draining_abort and never penalize SM-04.
func TestTP70DrainingAbortClassification(t *testing.T) {
	t.Parallel()
	s := &Server{}
	s.closed.Store(true)
	rec := httptest.NewRecorder()
	ctx := context.Background()
	res := s.classifyPreStreamPumpAttemptError(rec, ctx, ctx, "req_drain", errors.New("stream closed"))
	if res.Outcome != breaker.OutcomeClientCanceled {
		t.Fatalf("drain abort must not penalize SM-04, got outcome %v", res.Outcome)
	}
	if res.Retryable {
		t.Fatal("drain abort must not retry onto another deployment")
	}
	if res.FlushFinal == nil {
		t.Fatal("drain abort must flush a terminal error")
	}
	res.FlushFinal()
	if !strings.Contains(rec.Body.String(), "server_draining_abort") {
		t.Fatalf("drain abort body must carry server_draining_abort, got %s", rec.Body.String())
	}
	if rec.Code != 503 {
		t.Fatalf("drain abort status=%d, want 503", rec.Code)
	}
}

// AC-035-01 adoption: the hedged race commits only the winner's bytes
// (headers + body) to the client writer; loser chunks are discarded.
func TestTP70HedgedRaceWinnerOnlyBytes(t *testing.T) {
	t.Parallel()
	s := &Server{breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }})}

	mkCand := func(id string, hedging *snapshot.HedgingRoutingConfig) *resolver.RankedTarget {
		return &resolver.RankedTarget{
			Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
				ID: id, OrgID: "org_70", State: breaker.StateActiveHealthy, UpstreamModelName: "m",
			}},
			Hedging: hedging,
		}
	}
	policy := &snapshot.HedgingRoutingConfig{Enabled: true, HedgeAfterMs: 10, MaxHedgeRatePct: 100}
	candidates := []*resolver.RankedTarget{mkCand("dep_p", policy), mkCand("dep_h", nil)}

	attemptFn := func(ctx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		w, ok := legWriterFromContext(ctx)
		if !ok {
			t.Error("leg writer missing from hop context")
			return failover.AttemptResult{Succeeded: false, Outcome: breaker.OutcomeCallerError}
		}
		tag := "P"
		if cand.Target.Deployment.ID == "dep_h" {
			tag = "H"
		} else {
			// Barrier (PAND-173): the primary blocks
			// pre-first-token until the coordinator cancels
			// this leg at the hedge claim, so completion
			// order is causal, not a 120ms-vs-10ms wall-clock
			// race that loaded windows runners can invert.
			// Late primary bytes below must be discarded.
			// The timer is an anti-hang guard only.
			select {
			case <-ctx.Done():
			case <-time.After(tp70HedgeBarrierGuard):
			}
		}
		w.Header().Set("X-Leg", tag)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(tag + "-tok1"))
		_, _ = w.Write([]byte(tag + "-tok2"))
		if ctx.Err() != nil {
			return failover.AttemptResult{Succeeded: false, Outcome: breaker.OutcomeClientCanceled, StreamStarted: true}
		}
		return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: 200}
	}

	streamCtx := context.WithValue(context.Background(), hedgeBudgetContextKey{}, hedgeBudgetContext{
		primaryHold: 2000, hedgeHold: 2000,
		covers: func(a, b int64) bool { return a+b <= 10_000 },
	})
	if !s.hedgeEligible(streamCtx, candidates) {
		t.Fatal("hedge must be eligible with policy + budget context")
	}

	rec := httptest.NewRecorder()
	execRes := s.executeHedgedPreStreamFailover(rec, context.Background(), streamCtx, "req_hedge", "m", candidates, attemptFn, ingressRequestContext{})
	body := rec.Body.String()
	if !strings.Contains(body, "H-tok1") || !strings.Contains(body, "H-tok2") {
		t.Fatalf("winner (hedge) bytes must reach the client, got %q", body)
	}
	if strings.Contains(body, "P-tok") {
		t.Fatalf("loser bytes must never reach the client, got %q", body)
	}
	if rec.Header().Get("X-Leg") != "H" {
		t.Fatalf("winner headers must commit, got X-Leg=%q", rec.Header().Get("X-Leg"))
	}
	if execRes.Winner == nil || execRes.Winner.Target.Deployment.ID != "dep_h" {
		t.Fatalf("winner must be the hedge candidate, got %+v", execRes.Winner)
	}
}

// AC-035-03 adoption: mutating requests never dispatch the hedge leg.
func TestTP70HedgedMutatingSkipsHedge(t *testing.T) {
	t.Parallel()
	s := &Server{breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }})}
	policy := &snapshot.HedgingRoutingConfig{Enabled: true, HedgeAfterMs: 0, MaxHedgeRatePct: 100}
	mkCand := func(id string) *resolver.RankedTarget {
		return &resolver.RankedTarget{Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
			ID: id, OrgID: "org_70", State: breaker.StateActiveHealthy, UpstreamModelName: "m",
		}}}
	}
	candidates := []*resolver.RankedTarget{mkCand("dep_p"), mkCand("dep_h")}
	candidates[0].Hedging = policy

	hedgeRan := false
	attemptFn := func(ctx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		w, _ := legWriterFromContext(ctx)
		if cand.Target.Deployment.ID == "dep_h" {
			hedgeRan = true
		}
		if w != nil {
			_, _ = w.Write([]byte("tok"))
		}
		return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: 200}
	}
	streamCtx := context.WithValue(context.Background(), hedgeBudgetContextKey{}, hedgeBudgetContext{
		primaryHold: 1, hedgeHold: 1, covers: func(a, b int64) bool { return true },
	})
	rec := httptest.NewRecorder()
	execRes := s.executeHedgedPreStreamFailover(rec, context.Background(), streamCtx, "req_mut", "m", candidates, attemptFn, ingressRequestContext{Mutating: true})
	if hedgeRan {
		t.Fatal("mutating request must dispatch zero hedge legs")
	}
	if execRes.Winner == nil || execRes.Winner.Target.Deployment.ID != "dep_p" {
		t.Fatalf("primary must win mutating requests, got %+v", execRes.Winner)
	}
}

// QA defect 1 fix: route request_timeout_ms ceiling re-clamps the
// admission client clamp at failover time (monotonic: never extends).
func TestTP70EffectiveRequestTimeoutRouteCeiling(t *testing.T) {
	t.Parallel()
	route30s := int64(30_000)
	cases := []struct {
		name string
		in   time.Duration
		head *int64
		want time.Duration
	}{
		{"header 999999 clamped to route 30s", 300 * time.Second, &route30s, 30 * time.Second},
		{"small client timeout wins", 25 * time.Millisecond, &route30s, 25 * time.Millisecond},
		{"no route bound keeps client clamp", 45 * time.Second, nil, 45 * time.Second},
		{"no client timeout defers to route", 0, &route30s, 30 * time.Second},
		{"both absent stays zero", 0, nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := effectiveRequestTimeout(tc.in, tc.head); got != tc.want {
				t.Fatalf("effectiveRequestTimeout(%v, %v) = %v, want %v", tc.in, tc.head, got, tc.want)
			}
		})
	}
	// End-to-end clamp: admission parse (999999 -> 300s default) then
	// route ceiling (30000ms) yields exactly 30s (AC-033-02).
	parsed, err := failover.ParseClientTimeoutMs("999999", failover.DeadlinePolicy{})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := effectiveRequestTimeout(parsed, &route30s); got != 30*time.Second {
		t.Fatalf("AC-033-02 chain: got %v, want 30s", got)
	}
}

// QA defect 2 fix (hedged path): a pre-stream leg that overruns its
// deployment first-byte bound records OutcomeSystemFault even when
// the attempt function returns a throttle outcome.
func TestTP70HedgedLegTTFTClassification(t *testing.T) {
	t.Parallel()
	s := &Server{breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }})}
	policy := &snapshot.HedgingRoutingConfig{Enabled: true, HedgeAfterMs: 0, MaxHedgeRatePct: 100}
	mkCand := func(id string, fbMs int64) *resolver.RankedTarget {
		return &resolver.RankedTarget{Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
			ID: id, OrgID: "org_70", State: breaker.StateActiveHealthy, UpstreamModelName: "m", FirstByteTimeoutMs: fbMs,
		}}}
	}
	candidates := []*resolver.RankedTarget{mkCand("dep_slow", 40), mkCand("dep_fast", 0)}
	candidates[0].Hedging = policy

	attemptFn := func(ctx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		w, _ := legWriterFromContext(ctx)
		if cand.Target.Deployment.ID == "dep_slow" {
			// Overrun the 40ms TTFT bound, then fail with a throttle
			// outcome: classification must upgrade to system fault.
			time.Sleep(90 * time.Millisecond)
			return failover.AttemptResult{Succeeded: false, Retryable: true, Outcome: breaker.OutcomeThrottle429, HTTPStatus: 429}
		}
		if w != nil {
			_, _ = w.Write([]byte("fast-tok"))
		}
		return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: 200}
	}
	streamCtx := context.WithValue(context.Background(), hedgeBudgetContextKey{}, hedgeBudgetContext{
		primaryHold: 1, hedgeHold: 1, covers: func(a, b int64) bool { return true },
	})
	rec := httptest.NewRecorder()
	execRes := s.executeHedgedPreStreamFailover(rec, context.Background(), streamCtx, "req_ttft", "m", candidates, attemptFn, ingressRequestContext{})
	if execRes.Winner == nil || execRes.Winner.Target.Deployment.ID != "dep_fast" {
		t.Fatalf("fast hedge leg must win, got %+v", execRes.Winner)
	}
	var slowTrace *failover.RouteAttemptTrace
	for i := range execRes.Traces {
		if execRes.Traces[i].DeploymentID == "dep_slow" {
			slowTrace = &execRes.Traces[i]
		}
	}
	if slowTrace == nil {
		t.Fatal("slow leg trace missing")
	}
	if slowTrace.Outcome != breaker.OutcomeSystemFault {
		t.Fatalf("TTFT overrun leg must record system fault, got %v", slowTrace.Outcome)
	}
}

// tp70CaptureWriter is a thread-safe ResponseWriter for the
// mid-stream drain test: the handler writes from its own goroutine
// while the test polls the body for the first token.
type tp70CaptureWriter struct {
	mu     sync.Mutex
	header http.Header
	body   strings.Builder
	code   int
}

func (w *tp70CaptureWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *tp70CaptureWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.code == 0 {
		w.code = code
	}
}

func (w *tp70CaptureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *tp70CaptureWriter) Flush() {}

func (w *tp70CaptureWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

// tp70StallUpstream emits one chat chunk, then stalls until the
// request context dies (client cancel on server close).
func tp70StallUpstream() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_drain\",\"object\":\"chat.completion.chunk\",\"model\":\"acme-gpt-upstream\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"drain-token-1\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
}

// tp70SetupDrainServer builds a minimal real ingress Server (real
// store, vault, catalog, blind broker, snapshot manager) wired to
// the given upstream URL, following the rerank internal-test
// pattern. Returns the server and a live virtual key secret.
func tp70SetupDrainServer(t *testing.T, upstreamURL string) (*Server, string) {
	t.Helper()
	ctx := context.Background()
	nowMs := func() int64 { return time.Now().UnixMilli() }
	workDir := t.TempDir()
	store, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(workDir, "tanpopo.db"), NowMs: nowMs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.RawDB()
	auditLog, err := audit.NewLogger(audit.LoggerConfig{DB: db, NowMs: nowMs})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyring := trust.TrustedKeyring{PublisherPublicKeys: map[string]ed25519.PublicKey{"acme": pub}}
	manager, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: db, NowMs: nowMs, Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	kek, err := vault.NewStaticKEKProvider("tp70-drain-kek", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(kek.Close)
	vaultStore, err := vault.NewStore(vault.Config{DB: db, KEK: kek, NowMs: nowMs, PostShredHook: store.CheckpointWAL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vaultStore.Close)
	catRepo, err := catalog.NewRepository(catalog.Config{DB: db, NowMs: nowMs, Snapshots: manager, Keyring: installer.TrustedKeyring{PublisherPublicKeys: keyring.PublisherPublicKeys}, Audit: auditLog})
	if err != nil {
		t.Fatal(err)
	}
	blindBroker, err := broker.NewBlindBroker(broker.Config{
		Resolver: catRepo, PolicyResolver: catRepo, Vault: vaultStore,
		UnsealCap: vault.MintUnsealCapabilityForBroker(), Audit: auditLog, NowMs: nowMs,
	})
	if err != nil {
		t.Fatal(err)
	}
	org, err := store.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{Slug: "tp70-drain-org", DisplayName: "TP70 Drain Org", MinPluginTrust: storageport.MinTrustVerifiedOnly})
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.Tenancy().CreateProject(ctx, org.ID, storageport.CreateProjectParams{Slug: "tp70-drain-proj", DisplayName: "TP70 Drain Proj"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.Tenancy().CreateEnvironment(ctx, org.ID, project.ID, storageport.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES ('prc_tp70_op', NULL, 'HUMAN_LOCAL', 'op@acme.test', 'ACTIVE', 1, ?, ?)`, nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms) VALUES ('rb_tp70_op', NULL, 'prc_tp70_op', 'INSTANCE', 'instance', 'OPERATOR', 1, ?)`, nowMs()); err != nil {
		t.Fatal(err)
	}

	pluginsDir := filepath.Join(workDir, "plugins")
	lifecycle, err := installer.NewLifecycleService(installer.ServiceConfig{
		DB: db, Audit: auditLog, PluginsDir: pluginsDir, LockfilePath: filepath.Join(workDir, "tanpopo.lock"),
		Keyring: installer.TrustedKeyring{PublisherPublicKeys: keyring.PublisherPublicKeys}, NowMs: nowMs,
	})
	if err != nil {
		t.Fatal(err)
	}
	extDir := filepath.Join(workDir, "acme-decl-src")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const declManifest = `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/acme-decl"
  name: "AcmeAI Declarative Adapter"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
runtime:
  tier: "declarative"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "acme-decl"
    supportedDialects: ["openai_compatible"]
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
  slug: "acme-decl"
  wireProtocol: "openai_chat_v1"
  auth:
    - id: "bearer"
      mode: "host_blind_inject"
      secretSlot: "api_key"
      headerName: "Authorization"
      valuePrefix: "Bearer "
`
	if err := os.WriteFile(filepath.Join(extDir, "manifest.yaml"), []byte(declManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	pkgPath := filepath.Join(workDir, "acme-decl-1.0.0.tpkg")
	packed, err := testharness.PackExtension(ctx, extDir, pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := lifecycle.StageFreshInstall(ctx, installer.StageInstallRequest{
		ArchivePath: pkgPath,
		Source:      installer.SourceSpec{Kind: installer.SourceKindLocalArchive, URI: "./acme-decl-1.0.0.tpkg", ExpectedSHA256: packed.SHA256},
		Signature:   installer.ProvenanceSignature{PublisherOrRootSig: ed25519.Sign(priv, installer.SignatureSigningPayload("@acme/acme-decl", "1.0.0", packed.SHA256))},
		ActorID:     "prc_tp70_op", TargetOrgID: org.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	active, err := lifecycle.ApproveAndActivate(ctx, installer.ApproveInstallRequest{
		InstallationID: staged.Installation.InstallationID, ExpectedVersion: staged.Installation.Version,
		ApproverPrincipalID: "prc_tp70_op", ActivateImmediately: true, OrgID: org.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := catRepo.CreateProviderAdapter(ctx, catalog.CreateProviderAdapterParams{
		InstallationID: active.InstallationID, AdapterSlug: "acme-decl",
		SupportedDialects: []string{"openai"}, AllowedHosts: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := vaultStore.SealSecret(ctx, vault.SealSecretParams{OrgID: org.ID, Name: "tp70-drain-key", SecretKind: vault.SecretKindAPIKey, Plaintext: []byte("tp70-drain-provider-secret")})
	if err != nil {
		t.Fatal(err)
	}
	connection, err := catRepo.CreateProviderConnection(ctx, catalog.CreateProviderConnectionParams{
		OrgID: org.ID, AdapterID: adapter.ID, Name: "tp70-drain-conn", EndpointBaseURL: upstreamURL,
		AllowPrivateIP: true, AllowedCIDRs: []string{"127.0.0.1/32"}, DataRegion: "us",
		BillingMode: catalog.BillingModeCommercialAPI, AuthMode: catalog.AuthModeAPIKey,
		SecretBindings: []catalog.SecretBindingInput{{SlotName: "api_key", CredentialID: secret.ID, InjectMode: catalog.InjectModeHostBlind}},
	})
	if err != nil {
		t.Fatal(err)
	}
	connection, err = catRepo.TransitionConnectionState(ctx, org.ID, connection.ID, catalog.ConnStateValidating, connection.Version, "start validation")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catRepo.TransitionConnectionState(ctx, org.ID, connection.ID, catalog.ConnStateActive, connection.Version, "test activation"); err != nil {
		t.Fatal(err)
	}

	logicalModel, err := catRepo.CreateLogicalModel(ctx, catalog.CreateLogicalModelParams{
		OrgID: &org.ID, CanonicalSlug: "acme/chat-1", ModalityKind: catalog.ModalityChat,
		ContextWindow: 128000, MaxOutputTokens: 4096,
		BaseCapabilities: map[string]string{"streaming": "VERIFIED", "tool_calling": "VERIFIED"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catRepo.CreateModelDeployment(ctx, catalog.CreateModelDeploymentParams{
		OrgID: org.ID, ConnectionID: connection.ID, LogicalModelID: logicalModel.ID,
		UpstreamModelName: "acme-gpt-upstream", AssuranceLevel: catalog.AssuranceTested,
		State:            catalog.DeployStateActiveHealthy,
		ConnectTimeoutMs: 5000, FirstByteTimeoutMs: 5000, IdleChunkTimeoutMs: 5000,
	}); err != nil {
		t.Fatal(err)
	}
	keySvc, err := vkey.NewService(vkey.ServiceConfig{DB: db, NowMs: nowMs, Snapshots: manager, AuditSink: auditLog})
	if err != nil {
		t.Fatal(err)
	}
	createdVK, err := keySvc.Create(ctx, vkey.CreateParams{
		OrgID: org.ID, ProjectID: project.ID, EnvID: env.ID,
		Name: "tp70-drain-vk", AllowedPlanes: "PROVIDER", MaxConcurrentStreams: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(ServerConfig{Snapshots: manager, Broker: blindBroker, PluginsDir: pluginsDir, Audit: auditLog, NowMs: nowMs})
	if err != nil {
		t.Fatal(err)
	}
	return server, createdVK.SecretKey
}

// AC-036-03 permanent adoption (QA observation on d881395f): a
// stream that already emitted a token, then stalls, must receive
// exactly one server_draining_abort frame when the server closes,
// and never a [DONE] sentinel after it.
func TestTP70MidStreamDrainAbortFrame(t *testing.T) {
	upstream := tp70StallUpstream()
	defer upstream.Close()
	server, vkSecret := tp70SetupDrainServer(t, upstream.URL)

	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()
	body := `{"model":"acme/chat-1","stream":true,"messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(reqCtx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+vkSecret)
	cw := &tp70CaptureWriter{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.ServeHTTP(cw, req)
	}()

	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(cw.String(), "drain-token-1") {
		if time.Now().After(deadline) {
			cancelReq()
			t.Fatalf("first token never arrived; body=%q", cw.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		_ = server.Close(context.Background())
	}()
	for !server.closed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("server never marked closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelReq()

	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatalf("handler never returned after drain; body=%q", cw.String())
	}
	select {
	case <-closeDone:
	case <-time.After(15 * time.Second):
		t.Fatal("server Close never returned")
	}

	framed := cw.String()
	if n := strings.Count(framed, "server_draining_abort"); n != 1 {
		t.Fatalf("drain abort frame count=%d, want exactly 1; body=%q", n, framed)
	}
	if strings.Contains(framed, "[DONE]") {
		t.Fatalf("drained stream must not carry [DONE] after abort; body=%q", framed)
	}
	if !strings.Contains(framed, "drain-token-1") {
		t.Fatalf("emitted token lost before abort frame; body=%q", framed)
	}
}

// QA defect 2 remedy (parse + precedence): the route
// ttft_timeout_ms key parses through the strict routing-config
// parser (no migration, hedging_policy precedent), negatives are
// rejected fail-closed, and the route bound wins over the
// deployment first-byte fallback.
func TestTP70RouteTTFTKeyParseAndPrecedence(t *testing.T) {
	t.Parallel()
	cfg, err := snapshot.ParseRoutingConfigJSONStrict(`{"ttft_timeout_ms":2000}`)
	if err != nil {
		t.Fatalf("parse ttft key: %v", err)
	}
	if cfg.TTFTTimeoutMs == nil || *cfg.TTFTTimeoutMs != 2000 {
		t.Fatalf("route ttft = %v, want 2000", cfg.TTFTTimeoutMs)
	}
	if _, err := snapshot.ParseRoutingConfigJSONStrict(`{"ttft_timeout_ms":-1}`); err == nil {
		t.Fatal("negative ttft_timeout_ms must be rejected")
	}
	route2000 := int64(2000)
	mkCand := func(route *int64, fbMs int64) *resolver.RankedTarget {
		return &resolver.RankedTarget{
			TTFTTimeoutMs: route,
			Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
				ID: "dep_x", OrgID: "org_70", FirstByteTimeoutMs: fbMs,
			}},
		}
	}
	cases := []struct {
		name string
		cand *resolver.RankedTarget
		want time.Duration
	}{
		{"route wins over deployment", mkCand(&route2000, 5000), 2000 * time.Millisecond},
		{"absent route falls back to deployment", mkCand(nil, 5000), 5000 * time.Millisecond},
		{"zero route falls back to deployment", mkCand(tp70Int64(0), 5000), 5000 * time.Millisecond},
		{"neither set is unbounded", mkCand(nil, 0), 0},
		{"nil candidate is unbounded", nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ttftBoundForCandidate(tc.cand); got != tc.want {
				t.Fatalf("ttftBoundForCandidate = %v, want %v", got, tc.want)
			}
		})
	}
}

// QA defect 2 remedy (hedged adoption at the route bound): a leg
// whose deployment sets no first-byte bound still classifies as a
// stall when it overruns the route ttft_timeout_ms.
func TestTP70HedgedLegRouteTTFTClassification(t *testing.T) {
	t.Parallel()
	s := &Server{breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }})}
	policy := &snapshot.HedgingRoutingConfig{Enabled: true, HedgeAfterMs: 0, MaxHedgeRatePct: 100}
	routeTTFT := int64(40)
	mkCand := func(id string, route *int64, fbMs int64) *resolver.RankedTarget {
		return &resolver.RankedTarget{
			TTFTTimeoutMs: route,
			Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
				ID: id, OrgID: "org_70", State: breaker.StateActiveHealthy, UpstreamModelName: "m", FirstByteTimeoutMs: fbMs,
			}},
		}
	}
	// Slow leg: deployment bound absent (0), route bound 40ms.
	// Fast leg: no route bound needed, wins immediately.
	candidates := []*resolver.RankedTarget{mkCand("dep_slow", &routeTTFT, 0), mkCand("dep_fast", &routeTTFT, 0)}
	candidates[0].Hedging = policy

	attemptFn := func(ctx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		w, _ := legWriterFromContext(ctx)
		if cand.Target.Deployment.ID == "dep_slow" {
			time.Sleep(90 * time.Millisecond)
			return failover.AttemptResult{Succeeded: false, Retryable: true, Outcome: breaker.OutcomeThrottle429, HTTPStatus: 429}
		}
		if w != nil {
			_, _ = w.Write([]byte("fast-tok"))
		}
		return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: 200}
	}
	streamCtx := context.WithValue(context.Background(), hedgeBudgetContextKey{}, hedgeBudgetContext{
		primaryHold: 1, hedgeHold: 1, covers: func(a, b int64) bool { return true },
	})
	rec := httptest.NewRecorder()
	execRes := s.executeHedgedPreStreamFailover(rec, context.Background(), streamCtx, "req_rttft", "m", candidates, attemptFn, ingressRequestContext{})
	if execRes.Winner == nil || execRes.Winner.Target.Deployment.ID != "dep_fast" {
		t.Fatalf("fast hedge leg must win, got %+v", execRes.Winner)
	}
	var slowTrace *failover.RouteAttemptTrace
	for i := range execRes.Traces {
		if execRes.Traces[i].DeploymentID == "dep_slow" {
			slowTrace = &execRes.Traces[i]
		}
	}
	if slowTrace == nil {
		t.Fatal("slow leg trace missing")
	}
	if slowTrace.Outcome != breaker.OutcomeSystemFault {
		t.Fatalf("route TTFT overrun leg must record system fault, got %v", slowTrace.Outcome)
	}
}

// R-1 regression (Code Reviewer cycle 1): the SEQUENTIAL closure
// must resolve the TTFT bound through ttftBoundForCandidate —
// route value primary — not the deployment bound alone.
func TestTP70SequentialTTFTRoutePrecedence(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, routeMs, depMs, advanceMs int64) breaker.OutcomeKind {
		t.Helper()
		now := int64(1760000000000)
		s := &Server{
			breaker: breaker.New(breaker.Config{Now: func() time.Time { return time.UnixMilli(now).UTC() }}),
			nowMs:   func() int64 { return now },
		}
		cand := &resolver.RankedTarget{
			TTFTTimeoutMs: tp70Int64(routeMs),
			Target: &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
				ID: "dep_seq", OrgID: "org_70", State: breaker.StateActiveHealthy,
				UpstreamModelName: "m", FirstByteTimeoutMs: depMs,
			}},
		}
		attemptFn := func(_ context.Context, _ int, _ *resolver.RankedTarget) failover.AttemptResult {
			now += advanceMs
			return failover.AttemptResult{Succeeded: false, Retryable: false, Outcome: breaker.OutcomeThrottle429, HTTPStatus: 429}
		}
		rec := httptest.NewRecorder()
		execRes := s.executeRoutedPreStreamFailover(rec, context.Background(), context.Background(), "req_seq", "m", []*resolver.RankedTarget{cand}, attemptFn)
		if len(execRes.Traces) != 1 {
			t.Fatalf("traces=%d, want 1 (%+v)", len(execRes.Traces), execRes)
		}
		return execRes.Traces[0].Outcome
	}

	// Route 500ms / deployment 100ms / elapsed 300ms: route bound
	// governs, outcome stays throttle (pre-R-1 closure upgraded).
	if got := run(t, 500, 100, 300); got != breaker.OutcomeThrottle429 {
		t.Fatalf("route-looser sequential hop must keep throttle outcome, got %v", got)
	}
	// Route 100ms / deployment 500ms / elapsed 300ms: route bound
	// governs the other way, outcome upgrades to system fault.
	if got := run(t, 100, 500, 300); got != breaker.OutcomeSystemFault {
		t.Fatalf("route-tighter sequential hop must upgrade to system fault, got %v", got)
	}
}

// R-2 regression (Code Reviewer cycle 1): the FEAT-034 byte
// bulkhead must enforce through the Valkey-typed limiter, not only
// the memory limiter. A nil-client Valkey limiter delegates to its
// scaled fallback; byte denial must still fire at admission.
func TestTP70ByteBulkheadThroughValkeyLimiter(t *testing.T) {
	t.Parallel()
	clk := clock.NewFakeClock(time.Unix(1760000000, 0).UTC())
	vkRL, err := vkcluster.NewRateLimiter(vkcluster.RateLimiterConfig{Now: func() time.Time { return clk.Now() }})
	if err != nil {
		t.Fatal(err)
	}
	// The ingress type assertion is the seam under test: the
	// Valkey-typed limiter must satisfy the byte-lease interface.
	if _, ok := any(vkRL).(interface {
		AcquireBytes(ratelimit.LimitScope, int64, int64) (*ratelimit.StreamLease, ratelimit.CheckResult, error)
	}); !ok {
		t.Fatal("vkcluster.RateLimiter must implement AcquireBytes")
	}
	s := &Server{rateLimiter: vkRL}
	ctx := context.Background()
	match := tp70Match("vk_a", "prj_70")

	pre := &preAdmissionDecision{
		effPolicy: policyengine.EffectivePolicy{
			MaxConcurrentStreams: tp70Int64(100),
			MaxRequestBodyBytes:  tp70Int64(1000),
		},
		priority:  ratelimit.PriorityMissionCritical,
		bodyBytes: 600,
	}
	acquire := func() (*admissionLease, *httptest.ResponseRecorder, bool) {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`)).WithContext(ctx)
		rec := httptest.NewRecorder()
		adm, ok := s.acquireRateLimits(rec, req, "req_bytes", match, pre, true)
		return adm, rec, ok
	}

	adm1, _, ok := acquire()
	if !ok {
		t.Fatal("first 600-byte request must admit under the 1000-byte bulkhead")
	}
	adm2, rec2, ok := acquire()
	if ok {
		adm2.Release()
		t.Fatal("second 600-byte request must byte-bulkhead-deny through the Valkey-typed limiter")
	}
	if !strings.Contains(rec2.Body.String(), "tenant_bulkhead_exceeded") {
		t.Fatalf("denial must carry tenant_bulkhead_exceeded, got %s", rec2.Body.String())
	}
	adm1.Release()
	adm3, _, ok := acquire()
	if !ok || adm3 == nil {
		t.Fatal("released byte bulkhead capacity must admit again")
	}
	adm3.Release()
}
