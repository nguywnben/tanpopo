// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package http implements Tanpopo's Data Plane HTTP server under internal/ingress
// (ADR-0001 / TP-IMP-0015 / SPEC-EXT-06).
//
// Invariants:
//   - Every request receives a validated or freshly minted x-tanpopo-request-id
//     (req_<26_crockford_base32>) and W3C traceparent header (CT-06).
//   - WebSocket / WebRTC Upgrade handshakes fail immediately with 400
//     unsupported_protocol_upgrade (TP-FR-0106).
//   - Virtual Key authentication routes strictly through snapshot.Manager APIs
//     enforcing CheckServingReady() (DEC-019), rejecting admin session cookies
//     on /v1/* with 401 invalid_credential_plane (AUTH-07).
//   - Outbound provider egress runs exclusively through BlindHostCredentialBroker
//     wired with explicit PolicyResolver (DEC-020) and Host narrowing constraints.
//   - All errors emit CanonicalErrorEnvelope with x-tanpopo-request-id and never
//     leak raw secrets or unnormalized upstream payloads.
package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"runtime/metrics"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/extension/declarative"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/sidecar"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/ingress/batch"
	"github.com/nguywnben/tanpopo/internal/ingress/blob"
	"github.com/nguywnben/tanpopo/internal/ingress/cache"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/ingress/native"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/ingress/sse"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/ratelimit"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

const (
	// DefaultMaxRequestBodyBytes enforces the 32 MiB Data Plane ingress cap (SPEC-EXT-06).
	DefaultMaxRequestBodyBytes int64 = 32 << 20
	// DefaultFirstByteTimeout bounds upstream response-header waiting when deployment omits it.
	DefaultFirstByteTimeout = 30 * time.Second
	// MaxTraceHeaderLength bounds client-supplied correlation headers to match audit_events.request_id VARCHAR(40).
	MaxTraceHeaderLength = 40
)

var (
	// ErrInvalidServerConfig indicates missing required Data Plane server dependencies.
	ErrInvalidServerConfig = errors.New("ingress: invalid server configuration")
)

// ServerConfig configures the Data Plane HTTP server fail-closed.
type ServerConfig struct {
	Snapshots                *snapshot.Manager
	Broker                   *broker.BlindHostCredentialBroker
	FaultGuard               *wasm.FaultGuard
	ExtensionQuarantine      wasm.QuarantineFunc
	KillSwitch               *killswitch.Registry
	PluginsDir               string
	Audit                    storageport.AuditSink
	NowMs                    func() int64
	MaxRequestBodyBytes      int64
	WasmPoolSize             int
	DefaultFirstByteTimeout  time.Duration
	SSEHeartbeatInterval     time.Duration
	IdempotencyDB            *sql.DB
	IdempotencyTTL           time.Duration
	RemoteMediaPolicy        blob.RemoteMediaPolicy
	DisableResponses         bool
	DisableEmbeddings        bool
	DisableModels            bool
	DisableNativePassthrough bool
	PolicyEvaluator          *policyengine.Evaluator
	// WSTVerifier, when set, live-verifies wst_tp_* workload tokens on the
	// data plane (signature + trust-policy enabled state) at admission.
	WSTVerifier func(ctx context.Context, raw string) (*wif.WSTIdentity, error)
	RateLimiter ratelimit.RateLimiterPort
	Breaker     *breaker.CircuitBreaker
	// ClusterBreaker (TP-IMP-0070/FEAT-032): when set, its Local breaker
	// replaces Breaker and trips/probes coordinate cluster-wide.
	ClusterBreaker *breaker.ClusterCircuitBreaker
	// RetryBudget (TP-IMP-0070/FEAT-032): optional cluster retry-storm
	// ceiling consulted before retry hops; nil disables the gate.
	RetryBudget             breaker.RetryBudget
	RouteResolver           *resolver.Resolver
	BudgetLedger            *ledger.Service
	DefaultHoldOutputTokens int64
	UsageObserver           func(UsageRecord)
	NativeUsageObserver     func(native.UsageRecord)
	Telemetry               *otel.Pipeline
	ResponseCache           *cache.ExactCache
	// ConversationStore, when wired, enables opt-in Project-DEK
	// encrypted gateway threads (TP-IMP-0067, DEC-CAND-06=A). Nil
	// means STATELESS_DEFAULT posture for every project.
	ConversationStore *conversation.Store
	// FilesHandler / BatchHandler, when wired, enable the TP-IMP-0081
	// /v1/files* + /v1/uploads* broker and /v1/batches* +
	// /v1/messages/batches* asynchronous batch surface. Nil handlers
	// keep those routes absent (DEC-106 refinement 1, PAND-119).
	FilesHandler *files.Handler
	BatchHandler *batch.Handler
	// RealtimeHandler, when wired, enables the TP-IMP-0082
	// capability-gated /v1/realtime surface. Nil keeps those routes
	// absent (DEC-106 refinement 2, PAND-120).
	RealtimeHandler *realtime.Handler
	// MediaHandler, when wired, enables the TP-IMP-0083 multimodal
	// media + OCR surface (/v1/images*, /v1/audio*, /v1/videos*,
	// /v1/ocr). Nil keeps those routes absent (DEC-106 refinement 3,
	// PAND-121).
	MediaHandler             *media.Handler
	MaxNodeConcurrentStreams int64
	MaxHeapLimitRatio        float64
	HeapUsageRatioFunc       func() float64
	SidecarEnabled           bool
	SidecarSocketDir         string
	SidecarRuntimeFactory    func(ctx context.Context, adp *snapshot.ProviderAdapterView, perms installer.PermissionSet) (port.ProviderRuntime, io.Closer, error)
}

// UsageRecord captures normalized usage telemetry from Data Plane inference endpoints.
type UsageRecord struct {
	RequestID string
	Route     string
	Model     string
	Stream    bool
	Usage     *port.NormalizedUsage
}

type runtimeCacheKey struct {
	InstallationID  string
	ConnectionID    string
	ActiveVersionID string
	BundleSHA256    string
	PermissionsSHA  [32]byte
	ScopeKey        string
}

type cachedAdapterEntry struct {
	installationID string
	rt             port.ProviderRuntime
	wasmRT         *wasm.Runtime
	sidecarCloser  io.Closer
	tier           string
	perms          installer.PermissionSet
	compiledAt     int64
	inFlight       atomic.Int64
	retired        atomic.Bool
	closeOnce      sync.Once
}

func (e *cachedAdapterEntry) retain() {
	if e != nil {
		e.inFlight.Add(1)
	}
}

func (e *cachedAdapterEntry) closeRuntime(ctx context.Context) error {
	if e == nil {
		return nil
	}
	var err error
	e.closeOnce.Do(func() {
		if e.wasmRT != nil {
			err = e.wasmRT.Close(ctx)
		}
		if e.sidecarCloser != nil {
			if cerr := e.sidecarCloser.Close(); cerr != nil && err == nil {
				err = cerr
			}
		}
	})
	return err
}

func (e *cachedAdapterEntry) release() {
	if e == nil {
		return
	}
	if e.inFlight.Add(-1) == 0 && e.retired.Load() {
		_ = e.closeRuntime(context.Background())
	}
}

// Server serves Data Plane HTTP inference routes (/v1/chat/completions, /v1/responses, /v1/embeddings, /v1/models, /native/*).
type Server struct {
	snapshots                *snapshot.Manager
	broker                   *broker.BlindHostCredentialBroker
	faultGuard               *wasm.FaultGuard
	killSwitch               *killswitch.Registry
	pluginsDir               string
	audit                    storageport.AuditSink
	nowMs                    func() int64
	maxReqBodyBytes          int64
	wasmPoolSize             int
	firstByteTimeout         time.Duration
	heartbeatInterval        time.Duration
	idempotency              *idempotency.Guard
	remoteMediaPolicy        blob.RemoteMediaPolicy
	policyEval               *policyengine.Evaluator
	wstVerifier              func(ctx context.Context, raw string) (*wif.WSTIdentity, error)
	rateLimiter              ratelimit.RateLimiterPort
	breaker                  *breaker.CircuitBreaker
	clusterBreaker           *breaker.ClusterCircuitBreaker
	retryBudget              breaker.RetryBudget
	hedgeGatesMu             sync.Mutex
	hedgeGates               map[int]*failover.HedgeRateGate
	stallDone                chan struct{}
	stallOnce                sync.Once
	stallWG                  sync.WaitGroup
	routeResolver            *resolver.Resolver
	budgetLedger             *ledger.Service
	defaultHoldOutputTokens  int64
	usageObserver            func(UsageRecord)
	nativeHandler            *native.Handler
	telemetry                *otel.Pipeline
	responseCache            *cache.ExactCache
	maxNodeConcurrentStreams int64
	maxHeapLimitRatio        float64
	heapUsageRatioFunc       func() float64
	activeStreams            atomic.Int64
	lastMemSampleUnixMs      atomic.Int64
	cachedHeapRatioBits      atomic.Uint64
	sidecarEnabled           bool
	sidecarSocketDir         string
	sidecarFactory           func(ctx context.Context, adp *snapshot.ProviderAdapterView, perms installer.PermissionSet) (port.ProviderRuntime, io.Closer, error)
	signatureBridge          *signatureBridge
	conversationStore        *conversation.Store
	filesHandler             *files.Handler
	batchHandler             *batch.Handler
	realtimeHandler          *realtime.Handler
	mediaHandler             *media.Handler
	bridgeOnce               sync.Once
	guardrailPipe            *guardrail.Pipeline

	wasmCache wazero.CompilationCache

	rtMu              sync.Mutex
	rtLoadWG          sync.WaitGroup
	closed            atomic.Bool
	runtimes          map[runtimeCacheKey]*cachedAdapterEntry
	trippedMu         *sync.Mutex
	trippedExtVersion map[string]int64
	mux               *http.ServeMux
	rootRouter        http.Handler
}

// NewServer constructs a fail-closed Data Plane HTTP Server.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Snapshots == nil {
		return nil, fmt.Errorf("%w: non-nil snapshot.Manager is required", ErrInvalidServerConfig)
	}
	if cfg.Broker == nil {
		return nil, fmt.Errorf("%w: non-nil broker.BlindHostCredentialBroker is required", ErrInvalidServerConfig)
	}
	if cfg.MaxRequestBodyBytes < 0 {
		return nil, fmt.Errorf("%w: max request body bytes cannot be negative", ErrInvalidServerConfig)
	}

	var resolvedPluginsDir string
	if strings.TrimSpace(cfg.PluginsDir) != "" {
		absDir, err := filepath.Abs(strings.TrimSpace(cfg.PluginsDir))
		if err != nil {
			return nil, fmt.Errorf("%w: resolve plugins dir: %v", ErrInvalidServerConfig, err)
		}
		if evalDir, err := filepath.EvalSymlinks(absDir); err == nil {
			resolvedPluginsDir = evalDir
		} else {
			resolvedPluginsDir = absDir
		}
	}

	maxBody := cfg.MaxRequestBodyBytes
	if maxBody == 0 {
		maxBody = DefaultMaxRequestBodyBytes
	}
	poolSize := cfg.WasmPoolSize
	if poolSize <= 0 {
		poolSize = wasm.DefaultPoolSize
	}
	firstByteTimeout := cfg.DefaultFirstByteTimeout
	if firstByteTimeout <= 0 {
		firstByteTimeout = DefaultFirstByteTimeout
	}
	hbInterval := cfg.SSEHeartbeatInterval
	if hbInterval == 0 {
		hbInterval = sse.DefaultHeartbeatInterval
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	trippedExtVersion := make(map[string]int64)
	var trippedMu sync.Mutex
	recordTrippedExt := func(installationID string) {
		var extVer int64
		if snap := cfg.Snapshots.Current(); snap != nil {
			if adp, ok := snap.LookupProviderAdapterByInstallationID(installationID); ok {
				extVer = adp.ExtensionVersion
			}
		}
		trippedMu.Lock()
		trippedExtVersion[installationID] = extVer
		trippedMu.Unlock()
	}

	faultGuard := cfg.FaultGuard
	if faultGuard == nil {
		var onTrap func(installationID string, kind wasm.FaultKind)
		if cfg.Telemetry != nil && cfg.Telemetry.Metrics != nil {
			tel := cfg.Telemetry
			onTrap = func(installationID string, kind wasm.FaultKind) {
				tel.Metrics.RecordSandboxTrap(installationID, mapFaultKindToTrapReason(kind))
			}
		}
		origQuarantine := cfg.ExtensionQuarantine
		var quarantineHook wasm.QuarantineFunc
		quarantineHook = func(ctx context.Context, installationID, reason, actorID string) error {
			recordTrippedExt(installationID)
			if origQuarantine != nil {
				return origQuarantine(ctx, installationID, reason, actorID)
			}
			return nil
		}
		faultGuard = wasm.NewFaultGuard(wasm.FaultGuardConfig{
			Quarantine: quarantineHook,
			AuditSink:  cfg.Audit,
			EntryPoint: wasm.DefaultAuditEntryPoint,
			OnTrap:     onTrap,
		})
	}

	idemGuard := idempotency.NewGuard(idempotency.Config{
		DB:    cfg.IdempotencyDB,
		TTL:   cfg.IdempotencyTTL,
		NowMs: nowFn,
	})

	policyEval := cfg.PolicyEvaluator
	if policyEval == nil {
		policyEval = policyengine.NewEvaluator()
	}
	rateLimiter := cfg.RateLimiter
	if rateLimiter == nil {
		rateLimiter = ratelimit.NewMemoryLimiter(ratelimit.Config{
			Now: func() time.Time { return time.UnixMilli(nowFn()).UTC() },
		})
	}
	cb := cfg.Breaker
	if cfg.ClusterBreaker != nil && cfg.ClusterBreaker.Local() != nil {
		cb = cfg.ClusterBreaker.Local()
	}
	if cb == nil {
		var onTransition func(deploymentID, prevState, newState string)
		if cfg.Telemetry != nil && cfg.Telemetry.Metrics != nil {
			tel := cfg.Telemetry
			snaps := cfg.Snapshots
			onTransition = func(deploymentID, _, newState string) {
				adapterID, region := "unknown", "UNSPECIFIED"
				if snaps != nil {
					if snap := snaps.Current(); snap != nil {
						if a, reg, ok := snap.LookupDeploymentTelemetryLabels(deploymentID); ok {
							adapterID, region = a, reg
						}
					}
				}
				tel.Metrics.SetDeploymentCircuitState(adapterID, region, newState)
			}
		}
		cb = breaker.New(breaker.Config{
			Now:          func() time.Time { return time.UnixMilli(nowFn()).UTC() },
			OnTransition: onTransition,
		})
	}
	if cfg.ClusterBreaker != nil && cfg.Breaker == nil && cb != nil && cfg.Telemetry != nil && cfg.Telemetry.Metrics != nil {
		tel := cfg.Telemetry
		snaps := cfg.Snapshots
		cb.SetOnTransition(func(deploymentID, _, newState string) {
			adapterID, region := "unknown", "UNSPECIFIED"
			if snaps != nil {
				if snap := snaps.Current(); snap != nil {
					if a, reg, ok := snap.LookupDeploymentTelemetryLabels(deploymentID); ok {
						adapterID, region = a, reg
					}
				}
			}
			tel.Metrics.SetDeploymentCircuitState(adapterID, region, newState)
		})
	}
	routeRes := cfg.RouteResolver
	if routeRes == nil {
		routeRes = resolver.New()
	}

	heapRatio := cfg.MaxHeapLimitRatio
	if heapRatio == 0 {
		heapRatio = 0.85
	}
	s := &Server{
		snapshots:                cfg.Snapshots,
		broker:                   cfg.Broker,
		faultGuard:               faultGuard,
		killSwitch:               cfg.KillSwitch,
		pluginsDir:               resolvedPluginsDir,
		audit:                    cfg.Audit,
		nowMs:                    nowFn,
		maxReqBodyBytes:          maxBody,
		wasmPoolSize:             poolSize,
		firstByteTimeout:         firstByteTimeout,
		heartbeatInterval:        hbInterval,
		idempotency:              idemGuard,
		remoteMediaPolicy:        cfg.RemoteMediaPolicy,
		policyEval:               policyEval,
		wstVerifier:              cfg.WSTVerifier,
		rateLimiter:              rateLimiter,
		breaker:                  cb,
		clusterBreaker:           cfg.ClusterBreaker,
		retryBudget:              cfg.RetryBudget,
		routeResolver:            routeRes,
		budgetLedger:             cfg.BudgetLedger,
		defaultHoldOutputTokens:  cfg.DefaultHoldOutputTokens,
		usageObserver:            cfg.UsageObserver,
		telemetry:                cfg.Telemetry,
		responseCache:            cfg.ResponseCache,
		conversationStore:        cfg.ConversationStore,
		filesHandler:             cfg.FilesHandler,
		batchHandler:             cfg.BatchHandler,
		realtimeHandler:          cfg.RealtimeHandler,
		mediaHandler:             cfg.MediaHandler,
		maxNodeConcurrentStreams: cfg.MaxNodeConcurrentStreams,
		maxHeapLimitRatio:        heapRatio,
		heapUsageRatioFunc:       cfg.HeapUsageRatioFunc,
		sidecarEnabled:           cfg.SidecarEnabled,
		sidecarSocketDir:         strings.TrimSpace(cfg.SidecarSocketDir),
		sidecarFactory:           cfg.SidecarRuntimeFactory,
		wasmCache:                wazero.NewCompilationCache(),
		runtimes:                 make(map[runtimeCacheKey]*cachedAdapterEntry),
		trippedMu:                &trippedMu,
		trippedExtVersion:        trippedExtVersion,
		mux:                      http.NewServeMux(),
	}
	if cfg.Telemetry != nil && cfg.Telemetry.Metrics != nil && cfg.Snapshots != nil {
		snaps := cfg.Snapshots
		if age, ok := snaps.SnapshotAge(); ok {
			cfg.Telemetry.Metrics.SetConfigSnapshotAge("db_poll", age)
		}
		cfg.Telemetry.Metrics.SetConfigSnapshotAgeProvider(func() (string, time.Duration, bool) {
			age, ok := snaps.SnapshotAge()
			return "db_poll", age, ok
		})
	}

	if !cfg.DisableNativePassthrough {
		nh, nhErr := native.NewHandler(native.Config{
			Snapshots:               s.snapshots,
			Broker:                  s.broker,
			KillSwitch:              s.killSwitch,
			Audit:                   s.audit,
			Idempotency:             s.idempotency,
			PolicyEvaluator:         s.policyEval,
			RateLimiter:             s.rateLimiter,
			Breaker:                 s.breaker,
			RouteResolver:           s.routeResolver,
			BudgetLedger:            s.budgetLedger,
			DefaultHoldOutputTokens: s.defaultHoldOutputTokens,
			MaxRequestBodyBytes:     s.maxReqBodyBytes,
			FirstByteTimeout:        s.firstByteTimeout,
			HeartbeatInterval:       s.heartbeatInterval,
			NowMs:                   s.nowMs,
			OnUsage:                 cfg.NativeUsageObserver,
			Telemetry:               s.telemetry,
			AcquireRuntime: func(ctx context.Context, target *snapshot.ResolvedTarget) (port.ProviderRuntime, func(), error) {
				entry, err := s.getOrLoadAdapterRuntime(ctx, target)
				if err != nil {
					return nil, nil, err
				}
				return entry.rt, entry.release, nil
			},
		})
		if nhErr != nil {
			return nil, nhErr
		}
		s.nativeHandler = nh
	}

	if s.killSwitch != nil && s.snapshots != nil {
		s.snapshots.RegisterKillSwitchSync(s.killSwitch.RefreshFromDB)
	}

	s.mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	s.mux.HandleFunc("/v1/rerank", s.handleRerank)
	// FEAT-002 top-level vendor SDK endpoints + FEAT-008 specialized endpoints
	// (TP-IMP-0066). Top-level handlers fail closed with vendor envelopes when
	// native passthrough is disabled instead of falling through to 404.
	s.mux.HandleFunc("/v1/messages", s.handleTopLevelMessages)
	s.mux.HandleFunc("/v1/messages/count_tokens", s.handleTopLevelMessages)
	s.mux.HandleFunc("/v1beta/models/", s.handleTopLevelGemini)
	s.mux.HandleFunc("/v1beta/interactions", s.handleTopLevelGemini)
	s.mux.HandleFunc("/v1/fim/completions", s.handleFIMCompletions)
	s.mux.HandleFunc("/v1/decisions", s.handleDecisions)
	s.mux.HandleFunc("/v1/moderations", s.handleModerations)
	if !cfg.DisableResponses {
		s.mux.HandleFunc("/v1/responses", s.handleResponses)
		s.mux.HandleFunc("/v1/conversations", s.handleCreateConversation)
		s.mux.HandleFunc("/v1/conversations/{conversationId}", s.handleGetConversation)
		s.mux.HandleFunc("/v1/conversations/{conversationId}/items", s.handleConversationItems)
	}
	if !cfg.DisableEmbeddings {
		s.mux.HandleFunc("/v1/embeddings", s.handleEmbeddings)
	}
	if !cfg.DisableModels {
		s.mux.HandleFunc("/v1/models", s.handleModels)
	}
	// TP-IMP-0081 staged files/uploads + durable batches (DEC-106
	// refinement 1): routes exist only when the owned handlers are
	// wired; method enforcement lives in the owned handlers.
	if s.filesHandler != nil {
		s.mux.HandleFunc("/v1/files", stagedMethodRoute("/v1/files", map[string]http.HandlerFunc{
			http.MethodPost: s.filesHandler.Upload,
			http.MethodGet:  s.filesHandler.List,
		}))
		s.mux.HandleFunc("/v1/files/{fileId}", stagedMethodRoute("/v1/files/{fileId}", map[string]http.HandlerFunc{
			http.MethodGet:    s.filesHandler.GetFile,
			http.MethodDelete: s.filesHandler.Delete,
		}))
		s.mux.HandleFunc("/v1/files/{fileId}/content", stagedMethodRoute("/v1/files/{fileId}/content", map[string]http.HandlerFunc{
			http.MethodGet: s.filesHandler.Content,
		}))
		s.mux.HandleFunc("/v1/uploads", stagedMethodRoute("/v1/uploads", map[string]http.HandlerFunc{
			http.MethodPost: s.filesHandler.CreateUpload,
		}))
		s.mux.HandleFunc("/v1/uploads/{fileId}/chunks", stagedMethodRoute("/v1/uploads/{fileId}/chunks", map[string]http.HandlerFunc{
			http.MethodPut: s.filesHandler.AppendChunk,
		}))
		s.mux.HandleFunc("/v1/uploads/{fileId}/complete", stagedMethodRoute("/v1/uploads/{fileId}/complete", map[string]http.HandlerFunc{
			http.MethodPost: s.filesHandler.CompleteUpload,
		}))
	}
	if s.batchHandler != nil {
		s.mux.HandleFunc("/v1/batches", stagedMethodRoute("/v1/batches", map[string]http.HandlerFunc{
			http.MethodPost: s.batchHandler.CreateOpenAI,
			http.MethodGet:  s.batchHandler.ListOpenAI,
		}))
		s.mux.HandleFunc("/v1/batches/{batchId}", stagedMethodRoute("/v1/batches/{batchId}", map[string]http.HandlerFunc{
			http.MethodGet: s.batchHandler.GetOpenAI,
		}))
		s.mux.HandleFunc("/v1/batches/{batchId}/cancel", stagedMethodRoute("/v1/batches/{batchId}/cancel", map[string]http.HandlerFunc{
			http.MethodPost: s.batchHandler.CancelOpenAI,
		}))
		s.mux.HandleFunc("/v1/messages/batches", stagedMethodRoute("/v1/messages/batches", map[string]http.HandlerFunc{
			http.MethodPost: s.batchHandler.CreateMessages,
			http.MethodGet:  s.batchHandler.ListMessages,
		}))
		s.mux.HandleFunc("/v1/messages/batches/{batchId}", stagedMethodRoute("/v1/messages/batches/{batchId}", map[string]http.HandlerFunc{
			http.MethodGet: s.batchHandler.GetMessages,
		}))
		s.mux.HandleFunc("/v1/messages/batches/{batchId}/cancel", stagedMethodRoute("/v1/messages/batches/{batchId}/cancel", map[string]http.HandlerFunc{
			http.MethodPost: s.batchHandler.CancelMessages,
		}))
	}
	if s.realtimeHandler != nil {
		// TP-IMP-0082 realtime (DEC-106 refinement 2): routes exist
		// only when the owned handler is wired; method enforcement
		// lives in the owned handler.
		s.mux.HandleFunc("/v1/realtime/sessions", stagedMethodRoute("/v1/realtime/sessions", map[string]http.HandlerFunc{
			http.MethodPost: s.realtimeHandler.CreateSession,
		}))
		s.mux.HandleFunc("/v1/realtime", stagedMethodRoute("/v1/realtime", map[string]http.HandlerFunc{
			http.MethodGet: s.realtimeHandler.Upgrade,
		}))
	}
	if s.mediaHandler != nil {
		// TP-IMP-0083 media/OCR (DEC-106 refinement 3): routes exist
		// only when the owned handler is wired; method enforcement
		// lives in the owned handler.
		s.mux.HandleFunc("/v1/images/generations", stagedMethodRoute("/v1/images/generations", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.GenerateImages,
		}))
		s.mux.HandleFunc("/v1/images/edits", stagedMethodRoute("/v1/images/edits", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.EditImages,
		}))
		s.mux.HandleFunc("/v1/videos", stagedMethodRoute("/v1/videos", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.CreateVideo,
		}))
		s.mux.HandleFunc("/v1/videos/{videoId}", stagedMethodRoute("/v1/videos/{videoId}", map[string]http.HandlerFunc{
			http.MethodGet:    s.mediaHandler.GetVideo,
			http.MethodDelete: s.mediaHandler.CancelVideo,
		}))
		s.mux.HandleFunc("/v1/videos/{videoId}/cancel", stagedMethodRoute("/v1/videos/{videoId}/cancel", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.CancelVideo,
		}))
		s.mux.HandleFunc("/v1/videos/{videoId}/content", stagedMethodRoute("/v1/videos/{videoId}/content", map[string]http.HandlerFunc{
			http.MethodGet: s.mediaHandler.VideoContent,
		}))
		s.mux.HandleFunc("/v1/audio/speech", stagedMethodRoute("/v1/audio/speech", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.Speech,
		}))
		s.mux.HandleFunc("/v1/audio/transcriptions", stagedMethodRoute("/v1/audio/transcriptions", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.Transcriptions,
		}))
		s.mux.HandleFunc("/v1/audio/translations", stagedMethodRoute("/v1/audio/translations", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.Translations,
		}))
		s.mux.HandleFunc("/v1/ocr", stagedMethodRoute("/v1/ocr", map[string]http.HandlerFunc{
			http.MethodPost: s.mediaHandler.OCR,
		}))
	}
	if s.nativeHandler != nil {
		// TP-IMP-0077: native passthrough is guardrail-wrapped (AC-054-04).
		s.mux.Handle("/native", http.HandlerFunc(s.serveNativeGuarded))
		s.mux.Handle("/native/", http.HandlerFunc(s.serveNativeGuarded))
	}
	if s.telemetry != nil && s.telemetry.Metrics != nil && s.telemetry.Metrics.HasScrapeToken() {
		s.mux.Handle("/metrics", s.MetricsHandler())
	}
	s.mux.HandleFunc("/", s.handleNotFound)
	s.rootRouter = s.withIngressEnvelope(s.mux)
	s.startStallProbeWorker()
	return s, nil
}

// MetricsHandler returns the Prometheus /metrics exposition handler when telemetry is configured.
func (s *Server) MetricsHandler() http.Handler {
	if s == nil || s.telemetry == nil || s.telemetry.Metrics == nil {
		return http.NotFoundHandler()
	}
	return s.telemetry.Metrics
}

// FaultGuard returns the Server's active Wasm FaultGuard instance.
func (s *Server) FaultGuard() *wasm.FaultGuard {
	if s == nil {
		return nil
	}
	return s.faultGuard
}

// Breaker returns the Data Plane SM-04 circuit breaker shared across HTTP and native handlers.
func (s *Server) Breaker() *breaker.CircuitBreaker {
	if s == nil {
		return nil
	}
	return s.breaker
}

// ClusterBreaker returns the cluster-coordinated breaker when wired
// (TP-IMP-0070/FEAT-032), else nil (node-local only).
func (s *Server) ClusterBreaker() *breaker.ClusterCircuitBreaker {
	if s == nil {
		return nil
	}
	return s.clusterBreaker
}

// RouteResolver returns the Data Plane 6-step route resolver shared across handlers.
func (s *Server) RouteResolver() *resolver.Resolver {
	if s == nil {
		return nil
	}
	return s.routeResolver
}

// ServeHTTP dispatches Data Plane HTTP requests through protocol/correlation guards.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.rootRouter.ServeHTTP(w, r)
}

// CheckServingReady reports whether the Data Plane's plugin runtime and plugin storage are available.
func (s *Server) CheckServingReady(ctx context.Context) error {
	if s == nil || s.closed.Load() {
		return fmt.Errorf("plugin engine is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.wasmCache == nil || strings.TrimSpace(s.pluginsDir) == "" {
		return fmt.Errorf("plugin engine is not initialized")
	}
	info, err := os.Stat(s.pluginsDir)
	if err != nil {
		return fmt.Errorf("plugin storage is unavailable: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("plugin storage is unavailable")
	}
	if _, err := os.ReadDir(s.pluginsDir); err != nil {
		return fmt.Errorf("plugin storage is unavailable: %w", err)
	}
	return nil
}

// Close releases all cached Wasm runtimes and shared wazero compilation caches.
func (s *Server) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.rtMu.Lock()
	s.closed.Store(true)
	s.rtMu.Unlock()
	if s.stallDone != nil {
		s.stallOnce.Do(func() { close(s.stallDone) })
		s.stallWG.Wait()
	}
	s.rtLoadWG.Wait()

	s.rtMu.Lock()
	entries := make([]*cachedAdapterEntry, 0, len(s.runtimes))
	for _, entry := range s.runtimes {
		if entry != nil {
			entry.retired.Store(true)
			entries = append(entries, entry)
		}
	}
	s.runtimes = make(map[runtimeCacheKey]*cachedAdapterEntry)
	s.rtMu.Unlock()

	var firstErr error
	for _, entry := range entries {
		if err := entry.closeRuntime(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.wasmCache != nil {
		if err := s.wasmCache.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type requestContextKey struct{}

type ingressContext struct {
	RequestID   string
	Traceparent string
}

func isNativeRequestPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	for _, p := range []string{r.URL.EscapedPath(), r.URL.Path} {
		if p == "/native" || strings.HasPrefix(p, "/native/") {
			return true
		}
	}
	if r.RequestURI != "" {
		rawPath := r.RequestURI
		if q := strings.IndexByte(rawPath, '?'); q >= 0 {
			rawPath = rawPath[:q]
		}
		if rawPath == "/native" || strings.HasPrefix(rawPath, "/native/") {
			return true
		}
	}
	return false
}

// ActiveStreamCount returns the count of active in-flight SSE streams currently handled by this node.
func (s *Server) ActiveStreamCount() int64 {
	if s == nil {
		return 0
	}
	return s.activeStreams.Load()
}

func (s *Server) currentHeapRatio() float64 {
	if s.heapUsageRatioFunc != nil {
		return s.heapUsageRatioFunc()
	}
	limit := debug.SetMemoryLimit(-1)
	if limit <= 0 || limit == math.MaxInt64 {
		return 0
	}
	nowMs := time.Now().UnixMilli()
	prevMs := s.lastMemSampleUnixMs.Load()
	if nowMs-prevMs >= 200 && s.lastMemSampleUnixMs.CompareAndSwap(prevMs, nowMs) {
		samples := []metrics.Sample{
			{Name: "/memory/classes/heap/objects:bytes"},
			{Name: "/memory/classes/heap/stacks:bytes"},
		}
		metrics.Read(samples)
		var used uint64
		for _, sample := range samples {
			if sample.Value.Kind() == metrics.KindUint64 {
				used += sample.Value.Uint64()
			}
		}
		ratio := float64(used) / float64(limit)
		s.cachedHeapRatioBits.Store(math.Float64bits(ratio))
		return ratio
	}
	return math.Float64frombits(s.cachedHeapRatioBits.Load())
}

func (s *Server) shouldShedOverload() bool {
	if s == nil {
		return false
	}
	if s.maxNodeConcurrentStreams > 0 {
		threshold := (s.maxNodeConcurrentStreams*90 + 99) / 100
		if threshold < 1 {
			threshold = 1
		}
		if s.activeStreams.Load() >= threshold {
			return true
		}
	}
	if s.maxHeapLimitRatio > 0 && s.currentHeapRatio() >= s.maxHeapLimitRatio {
		return true
	}
	return false
}

func writeOverloadSheddingError(w http.ResponseWriter, reqID string) {
	w.Header().Set("Retry-After", "2")
	writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "gateway_overloaded", "api_error", "Gateway capacity ceiling reached; shedding load to protect active streams.", true)
}

func (s *Server) withIngressEnvelope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL != nil && r.URL.Path == "/metrics" && s.telemetry != nil && s.telemetry.Metrics != nil && s.telemetry.Metrics.HasScrapeToken() {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			s.MetricsHandler().ServeHTTP(w, r)
			return
		}

		reqID := sanitizeOrMintRequestID(r.Header.Get("X-Tanpopo-Request-Id"))
		tp := sanitizeOrMintTraceparent(r.Header.Get("Traceparent"))

		w.Header().Set("X-Tanpopo-Request-Id", reqID)
		w.Header().Set("Traceparent", tp)
		w.Header().Set("X-Content-Type-Options", "nosniff")

		ctx := context.WithValue(r.Context(), requestContextKey{}, ingressContext{
			RequestID:   reqID,
			Traceparent: tp,
		})
		rCtx := r.WithContext(ctx)

		if isNativeRequestPath(rCtx) {
			if isProtocolUpgradeRequest(rCtx) {
				writeCanonicalError(w, reqID, http.StatusBadRequest, "unsupported_protocol_upgrade", "invalid_request_error", "WebSocket and WebRTC protocol upgrades are not supported on this gateway endpoint.", false)
				return
			}
			if s.shouldShedOverload() {
				writeOverloadSheddingError(w, reqID)
				return
			}
			if s.nativeHandler == nil {
				s.handleNotFound(w, rCtx)
				return
			}
			s.serveNativeGuarded(w, rCtx)
			return
		}

		if s.telemetry == nil {
			if isProtocolUpgradeRequest(rCtx) {
				writeCanonicalError(w, reqID, http.StatusBadRequest, "unsupported_protocol_upgrade", "invalid_request_error", "WebSocket and WebRTC protocol upgrades are not supported on this gateway endpoint.", false)
				return
			}
			if s.shouldShedOverload() {
				writeOverloadSheddingError(w, reqID)
				return
			}
			next.ServeHTTP(w, rCtx)
			return
		}

		spanCtx, rootSpan, traceID := s.telemetry.StartRequestSpan(rCtx.Context(), tp, reqID, "unified_http")
		reqTel := &requestTelemetry{
			pipeline:      s.telemetry,
			reqID:         reqID,
			traceRecordID: idgen.MustNew(idgen.PrefixTrace),
			traceID:       traceID,
			entryPoint:    "unified_http",
			startedAt:     time.Now(),
			startedAtMs:   s.nowMs(),
			rootSpan:      rootSpan,
		}
		w.Header().Set("X-Tanpopo-Trace-Id", reqTel.traceRecordID)
		rCtx = rCtx.WithContext(withRequestTelemetry(spanCtx, reqTel))
		scw := &statusCaptureWriter{ResponseWriter: w}
		defer reqTel.finish(rCtx.Context(), scw, rCtx)

		if isProtocolUpgradeRequest(rCtx) {
			writeCanonicalError(scw, reqID, http.StatusBadRequest, "unsupported_protocol_upgrade", "invalid_request_error", "WebSocket and WebRTC protocol upgrades are not supported on this gateway endpoint.", false)
			return
		}
		if s.shouldShedOverload() {
			writeOverloadSheddingError(scw, reqID)
			return
		}
		next.ServeHTTP(scw, rCtx)
	})
}

func ingressFromContext(ctx context.Context) ingressContext {
	if ctx != nil {
		if v, ok := ctx.Value(requestContextKey{}).(ingressContext); ok && v.RequestID != "" {
			return v
		}
	}
	return ingressContext{
		RequestID:   mintRequestID(),
		Traceparent: mintTraceparent(),
	}
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("not_found")
	meta := ingressFromContext(r.Context())
	writeCanonicalError(w, meta.RequestID, http.StatusNotFound, "resource_not_found", "not_found_error", "The requested Data Plane endpoint does not exist.", false)
}

func isProtocolUpgradeRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("Upgrade")) != "" {
		return true
	}
	for _, connVal := range r.Header.Values("Connection") {
		for _, part := range strings.Split(connVal, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
				return true
			}
		}
	}
	return false
}

func sanitizeOrMintRequestID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 0 && len(trimmed) <= MaxTraceHeaderLength && isSafeTraceToken(trimmed) {
		return trimmed
	}
	return mintRequestID()
}

func mintRequestID() string {
	trc := idgen.MustNew(idgen.PrefixTrace)
	return "req_" + strings.TrimPrefix(trc, idgen.PrefixTrace+"_")
}

func sanitizeOrMintTraceparent(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if isValidW3CTraceparent(trimmed) {
		return strings.ToLower(trimmed)
	}
	return mintTraceparent()
}

func mintTraceparent() string {
	var traceID [16]byte
	var spanID [8]byte
	_, _ = rand.Read(traceID[:])
	_, _ = rand.Read(spanID[:])
	traceID[0] |= 0x01
	spanID[0] |= 0x01
	return "00-" + hex.EncodeToString(traceID[:]) + "-" + hex.EncodeToString(spanID[:]) + "-01"
}

func isSafeTraceToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func isValidW3CTraceparent(s string) bool {
	// W3C Trace Context: 00-<32hex>-<16hex>-<2hex> (55 chars total)
	if len(s) != 55 || s[2] != '-' || s[35] != '-' || s[52] != '-' {
		return false
	}
	if s[0] != '0' || s[1] != '0' {
		return false
	}
	if !isHexNonZero(s[3:35]) || !isHexNonZero(s[36:52]) || !isHexString(s[53:55]) {
		return false
	}
	return true
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func isHexNonZero(s string) bool {
	nonZero := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
		if c != '0' {
			nonZero = true
		}
	}
	return nonZero
}

type canonicalErrorBody struct {
	Error canonicalErrorDetail `json:"error"`
}

type canonicalErrorDetail struct {
	Code      string `json:"code"`
	Type      string `json:"type"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	Retryable bool   `json:"retryable"`
}

func writeCanonicalError(w http.ResponseWriter, reqID string, status int, code, errType, message string, retryable bool) {
	if ec, ok := w.(interface{ SetCanonicalErrorCode(string) }); ok {
		ec.SetCanonicalErrorCode(code)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(canonicalErrorBody{
		Error: canonicalErrorDetail{
			Code:      code,
			Type:      errType,
			Message:   message,
			RequestID: reqID,
			Retryable: retryable,
		},
	})
}

func (s *Server) getOrLoadAdapterRuntime(ctx context.Context, target *snapshot.ResolvedTarget) (*cachedAdapterEntry, error) {
	if target == nil || target.Adapter == nil {
		return nil, fmt.Errorf("%w: missing adapter metadata", ErrInvalidServerConfig)
	}
	adp := target.Adapter
	if strings.TrimSpace(adp.ActiveVersionID) == "" {
		return nil, fmt.Errorf("%w: adapter %q has no active_version_id", port.ErrExecutionFault, adp.AdapterSlug)
	}
	if strings.EqualFold(adp.ExtensionState, installer.StateQuarantined) {
		return nil, &wasm.ExecutionFaultError{
			Kind:   wasm.FaultKindQuarantined,
			Reason: fmt.Sprintf("adapter %q quarantined", adp.AdapterSlug),
		}
	}
	if s.faultGuard.IsQuarantined(adp.InstallationID) {
		if strings.EqualFold(adp.ExtensionState, installer.StateEnabledActive) {
			s.trippedMu.Lock()
			trippedVer, tracked := s.trippedExtVersion[adp.InstallationID]
			recovered := tracked && adp.ExtensionVersion > trippedVer
			if recovered {
				delete(s.trippedExtVersion, adp.InstallationID)
			}
			s.trippedMu.Unlock()
			if recovered {
				s.faultGuard.Reset(adp.InstallationID)
			}
		}
		if s.faultGuard.IsQuarantined(adp.InstallationID) {
			return nil, &wasm.ExecutionFaultError{
				Kind:   wasm.FaultKindQuarantined,
				Reason: fmt.Sprintf("adapter %q quarantined", adp.AdapterSlug),
			}
		}
	}

	var connID string
	if target.Connection != nil {
		connID = target.Connection.ID
	}
	key := runtimeCacheKey{
		InstallationID:  adp.InstallationID,
		ConnectionID:    connID,
		ActiveVersionID: adp.ActiveVersionID,
		BundleSHA256:    adp.BundleSHA256,
		PermissionsSHA:  sha256.Sum256([]byte(adp.ApprovedPermissionsJSON)),
		ScopeKey:        adapterRuntimeScopeKey(adp.ExecutionTier, adp, target.Connection),
	}

	s.rtMu.Lock()
	if s.closed.Load() {
		s.rtMu.Unlock()
		return nil, http.ErrServerClosed
	}
	if cached, ok := s.runtimes[key]; ok {
		cached.retain()
		s.rtMu.Unlock()
		return cached, nil
	}
	s.rtLoadWG.Add(1)
	defer s.rtLoadWG.Done()
	s.rtMu.Unlock()

	entry, err := s.loadAdapterRuntimeUncached(ctx, adp, target.Connection)
	if err != nil {
		return nil, err
	}

	var toClose []*cachedAdapterEntry
	s.rtMu.Lock()
	if s.closed.Load() {
		s.rtMu.Unlock()
		_ = entry.closeRuntime(ctx)
		return nil, http.ErrServerClosed
	}
	if existing, ok := s.runtimes[key]; ok {
		existing.retain()
		s.rtMu.Unlock()
		_ = entry.closeRuntime(ctx)
		return existing, nil
	}
	// Evict stale cached runtimes superseded by a version upgrade, permission re-consent,
	// or connection scope change without interrupting in-flight calls on sibling connections.
	for k, old := range s.runtimes {
		if k.InstallationID != adp.InstallationID {
			continue
		}
		versionOrPermChanged := k.ActiveVersionID != adp.ActiveVersionID || k.BundleSHA256 != adp.BundleSHA256 || k.PermissionsSHA != key.PermissionsSHA
		scopeChanged := k.ConnectionID == key.ConnectionID && k.ScopeKey != key.ScopeKey
		if versionOrPermChanged || scopeChanged {
			delete(s.runtimes, k)
			old.retired.Store(true)
			if old.inFlight.Load() == 0 {
				toClose = append(toClose, old)
			}
		}
	}
	entry.retain()
	s.runtimes[key] = entry
	s.rtMu.Unlock()

	for _, old := range toClose {
		_ = old.closeRuntime(ctx)
	}
	return entry, nil
}

// AcquireProviderRuntime returns the approved runtime for a tenant-scoped connection.
// The caller must invoke the returned release function after completing the operation.
func (s *Server) AcquireProviderRuntime(ctx context.Context, orgID, connectionID string) (port.ProviderRuntime, func(), error) {
	if s == nil || s.snapshots == nil {
		return nil, nil, fmt.Errorf("%w: runtime server unavailable", ErrInvalidServerConfig)
	}
	snap := s.snapshots.Current()
	if snap == nil {
		return nil, nil, fmt.Errorf("%w: configuration snapshot unavailable", port.ErrExecutionFault)
	}
	conn, ok := snap.LookupProviderConnection(orgID, connectionID)
	if !ok {
		return nil, nil, fmt.Errorf("provider connection %q is not present in the active snapshot", connectionID)
	}
	adapter, ok := snap.LookupProviderAdapter(conn.AdapterID)
	if !ok {
		return nil, nil, fmt.Errorf("provider adapter %q is not present in the active snapshot", conn.AdapterID)
	}
	entry, err := s.getOrLoadAdapterRuntime(ctx, &snapshot.ResolvedTarget{Connection: conn, Adapter: adapter})
	if err != nil {
		return nil, nil, err
	}
	return entry.rt, entry.release, nil
}

func adapterRuntimeScopeKey(tier string, adp *snapshot.ProviderAdapterView, conn *snapshot.ProviderConnectionView) string {
	var adpHosts []string
	if adp != nil {
		adpHosts = append([]string(nil), adp.AllowedHosts...)
		sort.Strings(adpHosts)
	}
	if tier != installer.ExecutionTierWasmSandboxT2 || conn == nil {
		return strings.Join(adpHosts, ",")
	}
	cidrs := append([]string(nil), conn.AllowedCIDRs...)
	sort.Strings(cidrs)
	port := endpointEffectivePort(conn.EndpointBaseURL)
	var scheme, host string
	if u, err := url.Parse(strings.TrimSpace(conn.EndpointBaseURL)); err == nil {
		scheme = strings.ToLower(u.Scheme)
		host = strings.ToLower(u.Hostname())
	}
	return scheme + "|" + host + "|" + strconv.Itoa(port) + "|" + strconv.FormatBool(conn.AllowPrivateIP) + "|" + strings.Join(cidrs, ",") + "|" + strings.Join(adpHosts, ",")
}

func (s *Server) loadAdapterRuntimeUncached(ctx context.Context, adp *snapshot.ProviderAdapterView, conn *snapshot.ProviderConnectionView) (*cachedAdapterEntry, error) {
	trimmedPerms := strings.TrimSpace(adp.ApprovedPermissionsJSON)
	if trimmedPerms == "" || trimmedPerms == "{}" {
		return nil, fmt.Errorf("%w: adapter %q has missing approved_permissions_json", port.ErrExecutionFault, adp.AdapterSlug)
	}
	var perms installer.PermissionSet
	if err := json.Unmarshal([]byte(trimmedPerms), &perms); err != nil {
		return nil, fmt.Errorf("%w: decode approved permissions: %v", port.ErrInvalidSpec, err)
	}

	manifestBytes, versionDir, err := s.readAdapterManifestBytes(adp)
	if err != nil {
		return nil, err
	}

	trimmedManifestJSON := strings.TrimSpace(adp.ManifestJSON)
	hasDBManifest := trimmedManifestJSON != "" && trimmedManifestJSON != "{}"
	var dbManifest installer.ExtensionManifest
	if hasDBManifest {
		if merr := json.Unmarshal([]byte(trimmedManifestJSON), &dbManifest); merr != nil {
			return nil, fmt.Errorf("%w: corrupt stored manifest_json: %v", port.ErrExecutionFault, merr)
		}
	}

	tier := strings.TrimSpace(adp.ExecutionTier)
	switch tier {
	case installer.ExecutionTierDeclarativeT1:
		authoritativeBytes := manifestBytes
		if versionDir != "" && hasDBManifest {
			diskManifest, derr := decodeBoundedManifestYAML(manifestBytes)
			if derr != nil {
				return nil, derr
			}
			if perr := verifyManifestParity(diskManifest, dbManifest); perr != nil {
				return nil, perr
			}
			authoritativeBytes = []byte(trimmedManifestJSON)
		} else if hasDBManifest {
			authoritativeBytes = []byte(trimmedManifestJSON)
		}
		eng, err := declarative.ParseDeclarativeManifestYAML(authoritativeBytes)
		if err != nil {
			return nil, err
		}
		return &cachedAdapterEntry{
			installationID: adp.InstallationID,
			rt:             eng,
			tier:           tier,
			perms:          perms,
			compiledAt:     s.nowMs(),
		}, nil

	case installer.ExecutionTierWasmSandboxT2:
		if versionDir == "" {
			return nil, fmt.Errorf("%w: plugins directory required for tier-2 wasm adapter %q", port.ErrExecutionFault, adp.AdapterSlug)
		}
		manifest, err := decodeBoundedManifestYAML(manifestBytes)
		if err != nil {
			return nil, err
		}
		if manifest.Runtime == nil || strings.TrimSpace(manifest.Runtime.Entrypoint) == "" {
			return nil, fmt.Errorf("%w: missing wasm runtime.entrypoint", port.ErrInvalidSpec)
		}
		expectedSHA := strings.TrimSpace(manifest.Runtime.SHA256)
		if expectedSHA == "" {
			return nil, fmt.Errorf("%w: missing required wasm runtime.sha256", port.ErrExecutionFault)
		}
		if hasDBManifest {
			if perr := verifyManifestParity(manifest, dbManifest); perr != nil {
				return nil, perr
			}
		}

		wasmBytes, err := readConfinedRegularFile(versionDir, manifest.Runtime.Entrypoint, wasm.MaxWasmBinaryBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: read wasm entrypoint %q: %v", port.ErrExecutionFault, manifest.Runtime.Entrypoint, err)
		}
		sum := sha256.Sum256(wasmBytes)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), expectedSHA) {
			return nil, fmt.Errorf("%w: wasm entrypoint digest mismatch against manifest", port.ErrExecutionFault)
		}

		memPages := wasm.DefaultMemoryLimitPages
		if perms.MaxMemoryMib > 0 {
			memPages = uint32(perms.MaxMemoryMib) * 16
		}
		var callTimeout, chunkTimeout time.Duration
		if manifest.Runtime.Quotas != nil {
			if manifest.Runtime.Quotas.MaxCpuMsPerCall > installer.MaxAllowedCpuMsPerCall {
				return nil, fmt.Errorf("%w: runtime.quotas.maxCpuMsPerCall %d exceeds %d ms cap", port.ErrInvalidSpec, manifest.Runtime.Quotas.MaxCpuMsPerCall, installer.MaxAllowedCpuMsPerCall)
			}
			if manifest.Runtime.Quotas.MaxStreamChunkCpuMs > installer.MaxAllowedStreamChunkCpuMs {
				return nil, fmt.Errorf("%w: runtime.quotas.maxStreamChunkCpuMs %d exceeds %d ms cap", port.ErrInvalidSpec, manifest.Runtime.Quotas.MaxStreamChunkCpuMs, installer.MaxAllowedStreamChunkCpuMs)
			}
			if manifest.Runtime.Quotas.MaxCpuMsPerCall > 0 {
				callTimeout = time.Duration(manifest.Runtime.Quotas.MaxCpuMsPerCall) * time.Millisecond
			}
			if manifest.Runtime.Quotas.MaxStreamChunkCpuMs > 0 {
				chunkTimeout = time.Duration(manifest.Runtime.Quotas.MaxStreamChunkCpuMs) * time.Millisecond
			}
		}

		var narrowHosts []string
		var narrowPorts []int
		var narrowAllowPriv bool
		var narrowCIDRs []string
		requireTLS := perms.RequireTLS
		if conn != nil {
			narrow := buildHostNarrowPolicy(perms, adp, conn)
			narrowHosts = narrow.AllowedHosts
			narrowPorts = narrow.AllowedPorts
			narrowAllowPriv = narrow.AllowPrivateIP
			narrowCIDRs = narrow.AllowedCIDRs
			requireTLS = narrow.RequireTLS
		} else {
			narrowHosts = intersectAllowedHosts(perms.AllowedHosts, adp.AllowedHosts)
			narrowAllowPriv = perms.AllowPrivateIP
		}

		wasmRT, err := wasm.NewRuntime(ctx, wasm.RuntimeConfig{
			WasmBytes:            wasmBytes,
			InstallationID:       adp.InstallationID,
			PoolSize:             s.wasmPoolSize,
			MemoryLimitPages:     memPages,
			AllowExtendedMemory:  perms.MaxMemoryMib > 16,
			CallTimeout:          callTimeout,
			StreamChunkTimeout:   chunkTimeout,
			ABIMode:              wasm.ABIModeCanonicalEnvelope,
			AllowedHosts:         narrowHosts,
			AllowedPorts:         narrowPorts,
			AllowPrivateIP:       narrowAllowPriv,
			AllowedCIDRs:         narrowCIDRs,
			AllowInsecureHTTP:    !requireTLS,
			ApprovedSecretSlots:  append([]string(nil), perms.SecretSlots...),
			AllowHostBlindEgress: len(narrowHosts) > 0 && s.broker != nil,
			BlindBroker:          s.broker,
			CompilationCache:     s.wasmCache,
			FaultGuard:           s.faultGuard,
			// DEV-0085-D production wiring: propagate the manifest's
			// declared guest ABI so ABI v1.1 import/media enforcement
			// and the v1.0 float bridge run at this host boundary
			// instead of the legacy "" pass-through posture. An
			// unsupported declared value fails closed in NewRuntime.
			ABIVersion: strings.TrimSpace(manifest.Compatibility.ABIVersion),
			// DEV-0085-D production wiring: enable per-tenant deficit
			// round-robin fair queuing at this pool site with spec
			// defaults (5000us quantum, 128 waiters per org). The
			// scheduler is per-runtime because each Tier-2 pool admits
			// independently; pool slot saturation sheds load with
			// ErrDRRQueueSaturated instead of unbounded queueing.
			DRR: wasm.NewDRRScheduler(wasm.DRRConfig{}),
		})
		if err != nil {
			return nil, err
		}
		return &cachedAdapterEntry{
			installationID: adp.InstallationID,
			rt:             wasmRT,
			wasmRT:         wasmRT,
			tier:           tier,
			perms:          perms,
			compiledAt:     s.nowMs(),
		}, nil

	case installer.ExecutionTierIsolatedSidecarT3:
		if !s.sidecarEnabled {
			return nil, sidecar.ErrSidecarDisabled
		}
		if versionDir != "" && hasDBManifest {
			diskManifest, derr := decodeBoundedManifestYAML(manifestBytes)
			if derr != nil {
				return nil, derr
			}
			if perr := verifyManifestParity(diskManifest, dbManifest); perr != nil {
				return nil, perr
			}
		}
		var (
			rt     port.ProviderRuntime
			closer io.Closer
		)
		if s.sidecarFactory != nil {
			rt, closer, err = s.sidecarFactory(ctx, adp, perms)
			if err != nil {
				return nil, err
			}
		} else {
			manifest, derr := decodeBoundedManifestYAML(manifestBytes)
			if derr != nil {
				return nil, derr
			}
			if manifest.Runtime == nil || strings.TrimSpace(manifest.Runtime.Entrypoint) == "" {
				return nil, fmt.Errorf("%w: missing sidecar runtime.entrypoint", port.ErrInvalidSpec)
			}
			ep := strings.TrimSpace(manifest.Runtime.Entrypoint)
			scCfg := sidecar.Config{
				Enabled:        true,
				InstallationID: adp.InstallationID,
				AuditSink:      s.audit,
				// DEV-0085-D production wiring: propagate the manifest's
				// declared guest ABI so host-boundary MediaUsage
				// normalization runs for this sidecar; unsupported
				// values fail closed in sidecar.NewClient.
				ABIVersion: strings.TrimSpace(manifest.Compatibility.ABIVersion),
			}
			if strings.HasPrefix(ep, "unix://") {
				confinedSock, cerr := sidecar.ConfineSocketPath(s.sidecarSocketDir, strings.TrimPrefix(ep, "unix://"))
				if cerr != nil {
					return nil, fmt.Errorf("%w: %v", port.ErrInvalidSpec, cerr)
				}
				scCfg.UDSPath = confinedSock
			} else if strings.HasPrefix(ep, "https://") {
				return nil, fmt.Errorf("%w: mTLS TCP sidecar requires SidecarRuntimeFactory", port.ErrExecutionFault)
			} else if !strings.ContainsAny(ep, `/\`) && !strings.Contains(ep, "..") {
				confinedSock, cerr := sidecar.ConfineSocketPath(s.sidecarSocketDir, filepath.Join(s.sidecarSocketDir, ep+".sock"))
				if cerr != nil {
					return nil, fmt.Errorf("%w: %v", port.ErrInvalidSpec, cerr)
				}
				scCfg.UDSPath = confinedSock
			} else {
				return nil, fmt.Errorf("%w: invalid sidecar endpoint %q", port.ErrInvalidSpec, ep)
			}
			sc, serr := sidecar.NewClient(scCfg)
			if serr != nil {
				return nil, serr
			}
			rt = sc
			closer = sc
		}
		return &cachedAdapterEntry{
			installationID: adp.InstallationID,
			rt:             rt,
			sidecarCloser:  closer,
			tier:           tier,
			perms:          perms,
			compiledAt:     s.nowMs(),
		}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported execution_tier %q in M1 data plane", port.ErrExecutionFault, tier)
	}
}

func verifyManifestParity(diskRaw, db installer.ExtensionManifest) error {
	normDisk, err := canonicalizeManifestViaJSON(diskRaw)
	if err != nil {
		return err
	}
	normDB, err := canonicalizeManifestViaJSON(db)
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(normDB.Metadata.ID), strings.TrimSpace(normDisk.Metadata.ID)) {
		return fmt.Errorf("%w: on-disk manifest id mismatch against database record", port.ErrExecutionFault)
	}
	if strings.TrimSpace(normDB.Metadata.Version) != strings.TrimSpace(normDisk.Metadata.Version) {
		return fmt.Errorf("%w: on-disk manifest version mismatch against database record", port.ErrExecutionFault)
	}
	if !reflect.DeepEqual(normDB.Runtime, normDisk.Runtime) {
		return fmt.Errorf("%w: on-disk manifest runtime mismatch against database record", port.ErrExecutionFault)
	}
	if !reflect.DeepEqual(normDB.Permissions, normDisk.Permissions) {
		return fmt.Errorf("%w: on-disk manifest permissions mismatch against database record", port.ErrExecutionFault)
	}
	if !reflect.DeepEqual(normDB.Adapter, normDisk.Adapter) {
		return fmt.Errorf("%w: on-disk manifest adapter rules mismatch against database record", port.ErrExecutionFault)
	}
	if !reflect.DeepEqual(normDB.SecretSlots, normDisk.SecretSlots) {
		return fmt.Errorf("%w: on-disk manifest secret slots mismatch against database record", port.ErrExecutionFault)
	}
	if !reflect.DeepEqual(normDB.Capabilities, normDisk.Capabilities) {
		return fmt.Errorf("%w: on-disk manifest capabilities mismatch against database record", port.ErrExecutionFault)
	}
	// DEV-0085-D: the declared guest ABI selects the runtime import/media
	// enforcement posture, so disk/DB disagreement is a tamper signal.
	if strings.TrimSpace(normDB.Compatibility.ABIVersion) != strings.TrimSpace(normDisk.Compatibility.ABIVersion) {
		return fmt.Errorf("%w: on-disk manifest compatibility.abiVersion %q mismatch against database record %q", port.ErrExecutionFault, strings.TrimSpace(normDisk.Compatibility.ABIVersion), strings.TrimSpace(normDB.Compatibility.ABIVersion))
	}
	return nil
}

func canonicalizeManifestViaJSON(m installer.ExtensionManifest) (installer.ExtensionManifest, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return installer.ExtensionManifest{}, fmt.Errorf("%w: canonicalize manifest: %v", port.ErrExecutionFault, err)
	}
	var out installer.ExtensionManifest
	if err := json.Unmarshal(b, &out); err != nil {
		return installer.ExtensionManifest{}, fmt.Errorf("%w: canonicalize manifest: %v", port.ErrExecutionFault, err)
	}
	return out, nil
}

func decodeBoundedManifestYAML(raw []byte) (installer.ExtensionManifest, error) {
	var root yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&root); err != nil {
		return installer.ExtensionManifest{}, fmt.Errorf("%w: decode extension manifest: %v", port.ErrInvalidSpec, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return installer.ExtensionManifest{}, fmt.Errorf("%w: multi-document manifest YAML is prohibited", port.ErrInvalidSpec)
	}
	aliases, nodes := 0, 0
	if err := checkIngressYAMLNodeBounds(&root, 0, &aliases, &nodes, make(map[*yaml.Node]bool)); err != nil {
		return installer.ExtensionManifest{}, err
	}
	var manifest installer.ExtensionManifest
	if err := root.Decode(&manifest); err != nil {
		return installer.ExtensionManifest{}, fmt.Errorf("%w: decode extension manifest: %v", port.ErrInvalidSpec, err)
	}
	return manifest, nil
}

func checkIngressYAMLNodeBounds(n *yaml.Node, depth int, aliases, expanded *int, visiting map[*yaml.Node]bool) error {
	if n == nil {
		return nil
	}
	*expanded++
	if *expanded > declarative.MaxExpandedYAMLNodes {
		return fmt.Errorf("%w: manifest YAML expanded nodes exceed limit", port.ErrInvalidSpec)
	}
	if depth > declarative.MaxJSONDepth {
		return fmt.Errorf("%w: manifest YAML nesting depth exceeds limit", port.ErrInvalidSpec)
	}
	if visiting[n] {
		return fmt.Errorf("%w: recursive YAML alias cycle prohibited", port.ErrInvalidSpec)
	}
	if n.Kind == yaml.AliasNode {
		*aliases++
		if *aliases > 64 {
			return fmt.Errorf("%w: too many YAML aliases in manifest", port.ErrInvalidSpec)
		}
		if n.Alias == nil {
			return nil
		}
		visiting[n] = true
		err := checkIngressYAMLNodeBounds(n.Alias, depth, aliases, expanded, visiting)
		delete(visiting, n)
		return err
	}
	visiting[n] = true
	defer delete(visiting, n)
	for _, c := range n.Content {
		if err := checkIngressYAMLNodeBounds(c, depth+1, aliases, expanded, visiting); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) readAdapterManifestBytes(adp *snapshot.ProviderAdapterView) ([]byte, string, error) {
	if s.pluginsDir != "" {
		verID := strings.TrimSpace(adp.ActiveVersionID)
		if verID == "" || verID == "." || strings.ContainsAny(verID, `/\`) || strings.Contains(verID, "..") {
			return nil, "", fmt.Errorf("%w: unsafe active_version_id %q", port.ErrExecutionFault, verID)
		}
		verDir := filepath.Join(s.pluginsDir, verID)
		evalVerDir, err := filepath.EvalSymlinks(verDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, "", fmt.Errorf("%w: inspect adapter version directory: %v", port.ErrExecutionFault, err)
			}
		} else {
			rel, rerr := filepath.Rel(s.pluginsDir, evalVerDir)
			if rerr != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				return nil, "", fmt.Errorf("%w: adapter version directory escaped plugins root", port.ErrExecutionFault)
			}
			raw, rerr := readConfinedRegularFile(evalVerDir, "manifest.yaml", declarative.MaxManifestBytes)
			if rerr == nil {
				return raw, evalVerDir, nil
			}
			if !errors.Is(rerr, os.ErrNotExist) {
				return nil, "", fmt.Errorf("%w: invalid on-disk adapter manifest: %v", port.ErrExecutionFault, rerr)
			}
		}
	}
	if strings.TrimSpace(adp.ManifestJSON) != "" && strings.TrimSpace(adp.ManifestJSON) != "{}" {
		return []byte(adp.ManifestJSON), "", nil
	}
	return nil, "", fmt.Errorf("%w: adapter manifest unavailable for version %q", port.ErrExecutionFault, adp.ActiveVersionID)
}

func readConfinedRegularFile(rootDir, relPath string, maxBytes int64) ([]byte, error) {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if cleaned == "." || cleaned == "" || filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return nil, fmt.Errorf("unsafe relative path %q", relPath)
	}
	candidate := filepath.Join(rootDir, cleaned)
	info, err := os.Lstat(candidate)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("path %q is not a regular file", relPath)
	}
	evalPath, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(rootDir, evalPath)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("resolved path %q escaped confinement root", relPath)
	}
	f, err := os.Open(evalPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %q exceeds %d byte cap", relPath, maxBytes)
	}
	return data, nil
}

// --- TP-IMP-0070 stall-probe worker (FEAT-032, BR-032-03) ---
//
// Opt-in max_tokens:1 canaries per deployment, ticking on the breaker
// config cadence. Egress goes only through the injected blind broker
// via the same transform path as request hops. The loop is bound to
// Close: closing stallDone stops the ticker and Close waits for any
// in-flight probe (bounded by the probe timeout). No probing runs when
// stall probing is disabled in breaker config, and only timeout
// evidence trips the circuit (transport/config errors never do).

func (s *Server) startStallProbeWorker() {
	if s == nil || s.breaker == nil || !s.breaker.StallProbeEnabled() || s.snapshots == nil || s.broker == nil {
		return
	}
	s.stallDone = make(chan struct{})
	s.stallWG.Add(1)
	go s.stallProbeLoop()
}

func (s *Server) stallProbeLoop() {
	defer s.stallWG.Done()
	ticker := time.NewTicker(s.breaker.StallProbeInterval())
	defer ticker.Stop()
	for {
		select {
		case <-s.stallDone:
			return
		case <-ticker.C:
			s.probeAllStalledDeployments()
		}
	}
}

func (s *Server) probeAllStalledDeployments() {
	snap := s.snapshots.Current()
	if snap == nil {
		return
	}
	seen := make(map[string]bool)
	for _, rp := range snap.ListRoutePolicies() {
		for _, tgt := range rp.Targets {
			if seen[tgt.DeploymentID] || s.closed.Load() {
				continue
			}
			seen[tgt.DeploymentID] = true
			target, ok := snap.LookupResolvedTarget(rp.OrgID, tgt.DeploymentID)
			if !ok || target == nil || target.Deployment == nil {
				continue
			}
			s.probeDeploymentStall(rp, target)
		}
	}
}

func (s *Server) probeDeploymentStall(rp *snapshot.RoutePolicyView, target *snapshot.ResolvedTarget) {
	if s.closed.Load() || s.broker == nil {
		return
	}
	dep := target.Deployment
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()

	rt, err := s.getOrLoadAdapterRuntime(ctx, target)
	if err != nil {
		return // unprobeable deployment: config faults never trip SM-04
	}
	defer rt.release()

	body, mErr := json.Marshal(struct {
		Model     string `json:"model"`
		Messages  []any  `json:"messages"`
		MaxTokens int    `json:"max_tokens"`
		Stream    bool   `json:"stream"`
	}{Model: dep.UpstreamModelName, Messages: []any{map[string]string{"role": "user", "content": "ping"}}, MaxTokens: 1, Stream: true})
	if mErr != nil {
		return // unmarshalable probe body: config faults never trip SM-04
	}
	key := &snapshot.VirtualKeyView{ID: "stall-probe", OrgID: rp.OrgID, ProjectID: rp.ProjectID, EnvID: rp.EnvID}
	meta := ingressContext{RequestID: "stall-probe:" + dep.ID}
	_, egressReq, constraint, err := s.transformAndBuildEgress(ctx, meta, key, target, rt, body, nil, nil, "chat")
	if err != nil {
		return
	}
	defer clear(egressReq.BodyBytes)

	streamResp, err := s.broker.ExecuteStreamWithHostConstraint(ctx, egressReq, constraint)
	if err != nil {
		if ctx.Err() != nil {
			s.recordStallProbe(ctx, dep, time.Since(start), true)
		}
		return
	}
	defer streamResp.Body.Close()
	buf := make([]byte, 1)
	_, rerr := io.ReadFull(streamResp.Body, buf)
	if rerr != nil {
		if ctx.Err() != nil || errors.Is(rerr, context.DeadlineExceeded) {
			s.recordStallProbe(ctx, dep, time.Since(start), true)
		}
		return // transport errors are not stall evidence
	}
	s.recordStallProbe(ctx, dep, time.Since(start), false)
}

// recordStallProbe mirrors stall trips cluster-wide when a cluster
// breaker is wired (QA observation: pod-local stall trips bypassed
// the shared store); node-local otherwise.
func (s *Server) recordStallProbe(ctx context.Context, dep *snapshot.ModelDeploymentView, latency time.Duration, timedOut bool) {
	if s.clusterBreaker != nil {
		s.clusterBreaker.RecordStallProbe(ctx, dep.OrgID, dep.ID, latency, timedOut)
		return
	}
	s.breaker.RecordStallProbe(dep.ID, latency, timedOut)
}

// stagedMethodRoute dispatches one mux template to the owned
// TP-IMP-0081 handler method registered for the request method
// (TP-IMP-0081, DEC-106 refinement 1).
func stagedMethodRoute(pattern string, methods map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		telemetryFromContext(r.Context()).setRoutePattern(pattern)
		h, ok := methods[r.Method]
		if !ok {
			meta := ingressFromContext(r.Context())
			writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "Method not allowed on "+pattern+".", false)
			return
		}
		h(w, r)
	}
}

// authenticateStagedScope is the thin TP-IMP-0081 auth adapter over the
// unchanged authenticateProviderRequest: it owns the returned
// cancel/handle lifecycle on every exit path (DEC-106 refinement 1).
func (s *Server) authenticateStagedScope(w http.ResponseWriter, r *http.Request, routePath string) (orgID, projectID, envID, vkeyID string, done func(), ok bool) {
	meta := ingressFromContext(r.Context())
	streamCtx, cancelStream, match, handleID, admitted := s.authenticateProviderRequest(w, r, meta.RequestID, routePath)
	if !admitted {
		return "", "", "", "", func() {}, false
	}
	// Thread the admission stream context (kill-switch/armable
	// cancellation) into the caller's request so staged handlers
	// running on r.Context() abort with it (SA L4); done() cancels
	// it on handler exit.
	*r = *r.WithContext(streamCtx)
	done = func() {
		cancelStream()
		s.snapshots.Streams().Unregister(match.Key.ID, handleID)
	}
	return match.Key.OrgID, match.Key.ProjectID, match.Key.EnvID, match.Key.ID, done, true
}

// StagedFilesAuthenticator adapts a Server to files.Authenticator.
// Construct before NewServer (the handler needs the port at wiring
// time) and Bind the server right after construction, before serving.
type StagedFilesAuthenticator struct{ srv *Server }

func NewStagedFilesAuthenticator() *StagedFilesAuthenticator { return &StagedFilesAuthenticator{} }

func (a *StagedFilesAuthenticator) Bind(s *Server) { a.srv = s }

func (a *StagedFilesAuthenticator) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (files.Scope, func(), bool) {
	if a.srv == nil {
		meta := ingressFromContext(r.Context())
		writeCanonicalError(w, meta.RequestID, http.StatusInternalServerError, "internal_error", "api_error", "Staged files authentication is not bound.", true)
		return files.Scope{}, func() {}, false
	}
	orgID, projectID, envID, vkeyID, done, ok := a.srv.authenticateStagedScope(w, r, routePath)
	return files.Scope{OrgID: orgID, ProjectID: projectID, EnvID: envID, VirtualKeyID: vkeyID}, done, ok
}

// StagedBatchAuthenticator adapts a Server to batch.Authenticator.
type StagedBatchAuthenticator struct{ srv *Server }

func NewStagedBatchAuthenticator() *StagedBatchAuthenticator { return &StagedBatchAuthenticator{} }

func (a *StagedBatchAuthenticator) Bind(s *Server) { a.srv = s }

func (a *StagedBatchAuthenticator) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (batch.Scope, func(), bool) {
	if a.srv == nil {
		meta := ingressFromContext(r.Context())
		writeCanonicalError(w, meta.RequestID, http.StatusInternalServerError, "internal_error", "api_error", "Staged batch authentication is not bound.", true)
		return batch.Scope{}, func() {}, false
	}
	orgID, projectID, envID, vkeyID, done, ok := a.srv.authenticateStagedScope(w, r, routePath)
	return batch.Scope{OrgID: orgID, ProjectID: projectID, EnvID: envID, VirtualKeyID: vkeyID}, done, ok
}

// authenticateMediaScope is the TP-IMP-0083 auth adapter over the
// unchanged authenticateProviderRequest: like authenticateStagedScope
// it owns the stream lifecycle on every exit path, and additionally
// derives the Virtual Key's independent modality grants from its
// route allowlist (BRULE-009). The route allowlist check inside
// authenticateProviderRequest remains the first gate; the derived
// grants are the handler-level defense-in-depth record.
func (s *Server) authenticateMediaScope(w http.ResponseWriter, r *http.Request, routePath string) (media.Scope, func(), bool) {
	meta := ingressFromContext(r.Context())
	streamCtx, cancelStream, match, handleID, admitted := s.authenticateProviderRequest(w, r, meta.RequestID, routePath)
	if !admitted {
		return media.Scope{}, func() {}, false
	}
	*r = *r.WithContext(streamCtx)
	done := func() {
		cancelStream()
		s.snapshots.Streams().Unregister(match.Key.ID, handleID)
	}
	scope := media.Scope{
		OrgID:          match.Key.OrgID,
		ProjectID:      match.Key.ProjectID,
		EnvID:          match.Key.EnvID,
		VirtualKeyID:   match.Key.ID,
		ModalityGrants: modalityGrantsForRoutes(match.Key.AllowedRoutes),
	}
	return scope, done, true
}

// modalityGrantsForRoutes derives the six independent media grants
// from a Virtual Key route allowlist (exact-route or wildcard
// entries via routeAllowlistPermits).
func modalityGrantsForRoutes(allowedRoutes []string) map[string]bool {
	grants := map[string]bool{}
	checks := []struct{ grant, route string }{
		{media.GrantImageGeneration, "/v1/images/generations"},
		{media.GrantImageEdit, "/v1/images/edits"},
		{media.GrantVideoGeneration, "/v1/videos"},
		{media.GrantAudioSpeechTTS, "/v1/audio/speech"},
		{media.GrantAudioTranscription, "/v1/audio/transcriptions"},
		{media.GrantDocumentOCR, "/v1/ocr"},
	}
	for _, c := range checks {
		if routeAllowlistPermits(allowedRoutes, c.route) {
			grants[c.grant] = true
		}
	}
	if routeAllowlistPermits(allowedRoutes, "/v1/audio/translations") {
		grants[media.GrantAudioTranscription] = true
	}
	return grants
}

// MediaAuthenticator adapts a Server to media.Authenticator.
type MediaAuthenticator struct{ srv *Server }

func NewMediaAuthenticator() *MediaAuthenticator { return &MediaAuthenticator{} }

func (a *MediaAuthenticator) Bind(s *Server) { a.srv = s }

func (a *MediaAuthenticator) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (media.Scope, func(), bool) {
	if a.srv == nil {
		meta := ingressFromContext(r.Context())
		writeCanonicalError(w, meta.RequestID, http.StatusInternalServerError, "internal_error", "api_error", "Media authentication is not bound.", true)
		return media.Scope{}, func() {}, false
	}
	return a.srv.authenticateMediaScope(w, r, routePath)
}
