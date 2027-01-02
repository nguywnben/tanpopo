// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package http implements Tanpopo's Control Plane Administration REST API
// (/admin/v1/*) matching openapi/admin-v1.yaml (SPEC-API-01 / TP-IMP-0024 / TP-IMP-0025).
//
// Security & Concurrency Invariants:
//   - Fail-closed startup via rbac.ValidateRoutePermissions on the single
//     canonical route table backing both HTTP dispatch and introspection (AUTH-11).
//   - Strict plane isolation rejecting Data Plane Virtual Keys (vk_tp_*) on
//     every /admin/v1/* endpoint with 401 invalid_credential_plane (AUTH-07).
//   - Session cookie + double-submit X-CSRF-Token & Origin enforcement on
//     state-mutating browser requests (AUTH-03), alongside pluggable Bearer auth.
//   - Top-level JSON body org_id anti-spoofing rejection (403) prioritizing
//     authenticated session org context via rbac.ResolveSessionOrgID (AUTH-13).
//   - Uniform 404 resource_not_found across tenants (AUTH-15), ETag/"vN"
//   - If-Match 428/409 optimistic locking with current_resource reconciliation,
//     and HMAC-SHA256 org-bound keyset cursor pagination (GAP-11).
package http

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	extport "github.com/nguywnben/tanpopo/internal/extension/port"
	extensionui "github.com/nguywnben/tanpopo/internal/extension/ui"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/bootstrap"
	"github.com/nguywnben/tanpopo/internal/iam/oidc"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/saml"
	"github.com/nguywnben/tanpopo/internal/iam/scim"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/ingress/a2a"
	"github.com/nguywnben/tanpopo/internal/notification"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/foureyes"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"github.com/nguywnben/tanpopo/internal/security/oauth"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
	"github.com/nguywnben/tanpopo/internal/telemetry/ttl"
	"github.com/nguywnben/tanpopo/internal/telemetry/warehouse"
)

const (
	// RequestIDHeader carries the Control Plane request correlation ID.
	RequestIDHeader = "X-Tanpopo-Request-Id"
	// DefaultMaxRequestBodyBytes caps Control Plane JSON bodies at 2 MiB.
	DefaultMaxRequestBodyBytes int64 = 2 << 20
	// DefaultServerVersion reports the server build identifier when unconfigured.
	DefaultServerVersion = "0.1.0"
	// DefaultProbeRateLimitPerMinute caps POST /connections/{id}/test per (org, principal) per minute.
	DefaultProbeRateLimitPerMinute = 20
)

// ErrInvalidServerConfig indicates missing or invalid Admin Server configuration.
var ErrInvalidServerConfig = errors.New("admin: invalid server configuration")

// BearerTokenVerifier validates AdminBearerToken credentials (ADMIN_SERVICE_TOKEN / ADMIN_OIDC).
type BearerTokenVerifier func(ctx context.Context, rawToken string) (*rbac.Actor, *SessionMetadata, error)

// SessionMetadata describes non-cookie Admin session metadata resolved by BearerTokenVerifier.
type SessionMetadata struct {
	Email       string
	ExpiresAtMs int64
}

// MarketplaceCatalogEntry describes an available marketplace extension package for GET /marketplace/catalog.
type MarketplaceCatalogEntry struct {
	PackageID             string   `json:"package_id"`
	CanonicalName         string   `json:"canonical_name"`
	Version               string   `json:"version"`
	ExecutionTier         string   `json:"execution_tier"`
	OriginTrustTier       string   `json:"origin_trust_tier"`
	SignatureVerified     bool     `json:"signature_verified"`
	EnterpriseSigned      bool     `json:"enterprise_signed"`
	SigningKeyFingerprint string   `json:"signing_key_fingerprint,omitempty"`
	SourceURI             string   `json:"source_uri"`
	ExpectedSHA256        string   `json:"expected_sha256"`
	Summary               string   `json:"summary,omitempty"`
	Capabilities          []string `json:"capabilities,omitempty"`
	// TP-IMP-0088/FEAT-105: Security Nutrition Label + compatibility +
	// promotion channel + yank state (all optional, additive).
	Nutrition        *installer.NutritionLabel `json:"nutrition,omitempty"`
	ContractVersion  string                    `json:"contract_version,omitempty"`
	CoreVersionRange string                    `json:"core_version_range,omitempty"`
	Channel          string                    `json:"channel,omitempty"`
	Yanked           bool                      `json:"yanked,omitempty"`
}

// ExtensionArchiveResolver resolves an organization-scoped staged archive and provenance metadata.
type ExtensionArchiveResolver func(ctx context.Context, orgID, sourceURI, expectedSHA256 string) (*installer.StageInstallRequest, func(), error)

// WebhookEnqueue persists a redacted organization-scoped event for outbound delivery.
type WebhookEnqueue func(ctx context.Context, orgID, projectID, eventType string, payload json.RawMessage) error

type rawDBProvider interface {
	RawDB() *sql.DB
}

// ServerConfig configures the Control Plane Admin HTTP server fail-closed.
type ServerConfig struct {
	Store         port.Store
	DB            *sql.DB
	Bootstrap     *bootstrap.Manager
	Auth          *auth.LocalService
	OIDC          *oidc.Provider
	FourEyes      *foureyes.Service
	VKeys         *vkey.Service
	Vault         *vault.Store
	Witness       *tombstone.Verifier
	WitnessSigner *tombstone.Signer
	Ledgers       *ledger.Service
	Snapshots     *snapshot.Manager
	KillSwitch    *killswitch.Registry
	Catalog       *catalog.Repository
	// PackPublicKeys holds trusted .tpmpack Ed25519 verification keys
	// for the default-constructed catalog repository (TP-IMP-0063).
	PackPublicKeys           map[string]ed25519.PublicKey
	Installer                *installer.LifecycleService
	Policies                 *policyengine.Store
	RouteResolver            *resolver.Resolver
	Broker                   *broker.BlindHostCredentialBroker
	OAuth                    *oauth.Service
	A2ACoordinator           *a2a.TaskCoordinator
	ProviderRuntime          extport.ProviderRuntime
	ProviderRuntimeFactory   func(context.Context, string, string) (extport.ProviderRuntime, func(), error)
	MarketplaceCatalog       []MarketplaceCatalogEntry
	ArchiveResolver          ExtensionArchiveResolver
	WebhookEnqueue           WebhookEnqueue
	OnConfigChange           func(context.Context, snapshot.ChangeEvent)
	OnExtensionUnquarantined func(installationID string)
	LockfilePath             string
	ConfigPath               string
	ProbeRateLimitPerMinute  int
	Audit                    port.AuditSink
	NowMs                    func() int64
	MaxRequestBodyBytes      int64
	PaginationSecret         []byte
	TokenVerifier            BearerTokenVerifier
	// TraceFanout delivers recorded trace frames to the live tail
	// (FEAT-053). Nil fails the stream closed with 503.
	TraceFanout otel.TraceFanout
	// ExtensionUIDataProvider resolves declared tanpopo.ui.v1 data
	// sources (TP-IMP-0087/FEAT-104). Nil fails ui-data closed (503).
	ExtensionUIDataProvider extensionui.DataProvider
	// ExtensionUIActionExecutor executes declared tanpopo.ui.v1 actions
	// host-side. Nil fails ui-actions closed (503).
	ExtensionUIActionExecutor extensionui.ActionExecutor
	// MinDataPlaneNodes is the configured Data Plane quorum floor for
	// cluster-status rollup (TP-IMP-0056/FND-014); values < 1 clamp to 1.
	MinDataPlaneNodes int
	// ValkeyPinger optionally probes Valkey reachability for the smoke
	// diagnostic; nil reports the valkey_ping check as SKIPPED.
	ValkeyPinger func(ctx context.Context) error
	// Breaker (TP-IMP-0070/FEAT-032) backs deployment breaker
	// status/trip/reset; nil fails those endpoints closed (503).
	Breaker ReliabilityBreaker
	// DataPlaneHandler, when wired, backs the same-origin Playground
	// dispatch bridge (POST /admin/v1/playground/dispatch); nil yields 503.
	DataPlaneHandler  http.Handler
	HostResolver      egress.HostResolver
	BlockedAdminPorts []int
	OfflineMode       bool
	MultiOrgDisabled  bool
	TrustedProxyCIDRs []string
	// WebAuthnRPID pins the WebAuthn relying-party ID (empty = derive
	// from request host, dev fallback). WebAuthnOrigins, when non-empty,
	// is the exact origin allowlist for passkey ceremonies.
	WebAuthnRPID    string
	WebAuthnOrigins []string
	Version         string
	// TP-IMP-0060 federation wiring (all optional, fail-closed):
	// FederationEgressPolicy overrides the per-issuer SSRF guard policy
	// (tests/loopback issuers); FederationSecretLookup resolves OIDC
	// client secrets by secret_credential_id (nil = secret-backed
	// federations fail closed); WIFSigningKey signs wst_tp_* tokens
	// (nil falls back to WitnessSigner lineage when present).
	FederationEgressPolicy *egress.Policy
	FederationSecretLookup func(ctx context.Context, credentialID string) (string, error)
	WIFSigningKey          ed25519.PrivateKey
	// RetentionLifecycle (TP-IMP-0076) backs POST /ops/retention/run
	// partition passes with a seal signer wired by serve; nil falls back
	// to a signerless lifecycle (seals skipped, fail-closed).
	RetentionLifecycle *ttl.PartitionLifecycle
	// WarehouseStats optionally surfaces warehouse dispatcher counters
	// on GET /settings/telemetry-sampling (TP-IMP-0076).
	WarehouseStats func() warehouse.Stats
	// WarehouseSamplingApply optionally pushes validated admin sampling
	// settings into the live dispatcher (TP-IMP-0076 SA M4, Tech Lead
	// ruling 01a2abe7-7cb1-73b2-8a75-8c5aaa2cea1d). Nil leaves the boot
	// env configuration unchanged.
	WarehouseSamplingApply func(cfg warehouse.SamplingConfig)
}

type routeEntry struct {
	Method  string
	Path    string
	Public  bool
	Action  rbac.Action
	Handler func(w http.ResponseWriter, r *http.Request)
}

const (
	maxProbeLimiterBuckets     = 4096
	probeLimiterSweepThreshold = 256
)

type slidingWindowLimiter struct {
	mu      sync.Mutex
	limit   int
	window  int64
	buckets map[string][]int64
}

func newSlidingWindowLimiter(limit int, window time.Duration) *slidingWindowLimiter {
	if limit <= 0 {
		limit = DefaultProbeRateLimitPerMinute
	}
	return &slidingWindowLimiter{
		limit:   limit,
		window:  window.Milliseconds(),
		buckets: make(map[string][]int64),
	}
}

func (l *slidingWindowLimiter) Allow(key string, nowMs int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := nowMs - l.window
	if len(l.buckets) > probeLimiterSweepThreshold {
		for k, times := range l.buckets {
			kept := times[:0]
			for _, ts := range times {
				if ts > cutoff {
					kept = append(kept, ts)
				}
			}
			if len(kept) == 0 {
				delete(l.buckets, k)
			} else {
				l.buckets[k] = kept
			}
		}
	}
	prev := l.buckets[key]
	kept := prev[:0]
	for _, ts := range prev {
		if ts > cutoff {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.limit {
		l.buckets[key] = kept
		return false
	}
	if _, exists := l.buckets[key]; !exists && len(l.buckets) >= maxProbeLimiterBuckets {
		var oldestKey string
		var oldestTS int64 = nowMs + 1
		for k, times := range l.buckets {
			last := int64(0)
			if len(times) > 0 {
				last = times[len(times)-1]
			}
			if oldestKey == "" || last < oldestTS {
				oldestKey = k
				oldestTS = last
			}
		}
		if oldestKey != "" {
			delete(l.buckets, oldestKey)
		}
	}
	kept = append(kept, nowMs)
	l.buckets[key] = kept
	return true
}

// Server serves /admin/v1/* Control Plane REST endpoints.
type Server struct {
	db                        *sql.DB
	dialect                   port.Dialect
	storage                   port.Store
	bootstrap                 *bootstrap.Manager
	auth                      *auth.LocalService
	oidc                      *oidc.Provider
	fedRegistry               *oidc.Registry
	scimSvc                   *scim.Service
	wifSvc                    *wif.Service
	samlMu                    sync.Mutex
	samlSvcs                  map[string]*saml.Service
	federationEgressPolicy    *egress.Policy
	fourEyes                  *foureyes.Service
	vkeys                     *vkey.Service
	vault                     *vault.Store
	witnessVerifier           *tombstone.Verifier
	witnessSigner             *tombstone.Signer
	ledgers                   *ledger.Service
	snapshots                 *snapshot.Manager
	killSwitch                *killswitch.Registry
	catalog                   *catalog.Repository
	installer                 *installer.LifecycleService
	policies                  *policyengine.Store
	routeResolver             *resolver.Resolver
	broker                    *broker.BlindHostCredentialBroker
	oauth                     *oauth.Service
	a2aCoordinator            *a2a.TaskCoordinator
	providerRuntime           extport.ProviderRuntime
	providerRuntimeFactory    func(context.Context, string, string) (extport.ProviderRuntime, func(), error)
	marketplace               []MarketplaceCatalogEntry
	archiveResolver           ExtensionArchiveResolver
	webhookEnqueue            WebhookEnqueue
	onConfigChange            func(context.Context, snapshot.ChangeEvent)
	onExtensionUnquarantined  func(installationID string)
	lockfilePath              string
	configPath                string
	probeLimiter              *slidingWindowLimiter
	audit                     port.AuditSink
	txAudit                   port.TxAuditSink
	nowMs                     func() int64
	maxBodyBytes              int64
	cursorSecret              []byte
	tokenVerifier             BearerTokenVerifier
	minDataPlaneNodes         int
	valkeyPinger              func(ctx context.Context) error
	traceFanout               otel.TraceFanout
	extensionUIDataProvider   extensionui.DataProvider
	extensionUIActionExecutor extensionui.ActionExecutor
	extensionUI               *extensionui.Service
	traceStreamMu             sync.Mutex
	traceStreamCounts         map[string]int
	breaker                   ReliabilityBreaker
	dataPlaneHandler          http.Handler
	retentionMu               sync.Mutex
	retentionLifecycle        *ttl.PartitionLifecycle
	warehouseStats            func() warehouse.Stats
	warehouseSamplingApply    func(cfg warehouse.SamplingConfig)
	bearerFailMu              sync.Mutex
	bearerFailures            map[string]*bearerFailBucket
	hostResolver              egress.HostResolver
	blockedPorts              map[int]bool
	offlineMode               bool
	multiOrgDisabled          bool
	trustedProxyCIDRs         []netip.Prefix
	webauthnRPID              string
	webauthnOrigins           []string
	version                   string
	quarantineMu              sync.Mutex
	orgErasureMu              sync.Mutex
	// PAND-179 SA-7: in-flight ide-key mints keyed by
	// (org, principal, project, Idempotency-Key) so concurrent
	// retries singleflight onto one mint; durable replay records
	// live in idempotency_records after the mint commits.
	ideIdemMu      sync.Mutex
	ideIdemFlights map[string]*ideIdemFlight
	// PAND-179 D-C: lazily built Teams JWKS verifier (deployment
	// env is fixed at process start; nil means unwired fail-closed).
	teamsVerifierOnce sync.Once
	teamsVerifier     notification.TeamsTokenVerifier
	// PAND-179 D-B: bounded in-memory RFC 8628 device grants
	// (hashed codes only; see pand179_device_handlers.go).
	deviceMu         sync.Mutex
	deviceGrants     map[string]*deviceGrant
	deviceByUserCode map[string]string

	routes  []routeEntry
	handler http.Handler
}

// NewServer validates Control Plane dependencies, enforces explicit RBAC route
// metadata via rbac.ValidateRoutePermissions, and constructs the HTTP handler.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: non-nil port.Store is required", ErrInvalidServerConfig)
	}
	db := cfg.DB
	if db == nil {
		if provider, ok := cfg.Store.(rawDBProvider); ok {
			db = provider.RawDB()
		}
	}
	if db == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB (or RawDB provider) is required", ErrInvalidServerConfig)
	}
	if cfg.Bootstrap == nil {
		return nil, fmt.Errorf("%w: non-nil *bootstrap.Manager is required", ErrInvalidServerConfig)
	}
	if cfg.Auth == nil {
		return nil, fmt.Errorf("%w: non-nil *auth.LocalService is required", ErrInvalidServerConfig)
	}
	if cfg.VKeys == nil {
		return nil, fmt.Errorf("%w: non-nil *vkey.Service is required", ErrInvalidServerConfig)
	}
	auditSink := cfg.Audit
	if auditSink == nil {
		auditSink = cfg.Store.Audit()
	}
	if auditSink == nil {
		return nil, fmt.Errorf("%w: non-nil port.TxAuditSink is required", ErrInvalidServerConfig)
	}
	txAudit, ok := auditSink.(port.TxAuditSink)
	if !ok {
		return nil, fmt.Errorf("%w: Audit must implement port.TxAuditSink", ErrInvalidServerConfig)
	}

	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	maxBody := cfg.MaxRequestBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxRequestBodyBytes
	}

	if len(cfg.PaginationSecret) > 0 && len(cfg.PaginationSecret) < 32 {
		return nil, fmt.Errorf("%w: PaginationSecret must be at least 32 bytes when provided", ErrInvalidServerConfig)
	}
	var cursorSecret []byte
	if len(cfg.PaginationSecret) == 0 {
		cursorSecret = make([]byte, 32)
		if _, err := rand.Read(cursorSecret); err != nil {
			return nil, fmt.Errorf("%w: mint pagination HMAC secret: %w", ErrInvalidServerConfig, err)
		}
	} else {
		cursorSecret = make([]byte, len(cfg.PaginationSecret))
		copy(cursorSecret, cfg.PaginationSecret)
	}

	ledgerSvc := cfg.Ledgers
	if ledgerSvc == nil {
		var lerr error
		ledgerSvc, lerr = ledger.NewService(ledger.Config{
			DB:    db,
			Audit: auditSink,
			NowMs: nowFn,
		})
		if lerr != nil {
			return nil, fmt.Errorf("%w: initialize ledger service: %w", ErrInvalidServerConfig, lerr)
		}
	}

	catalogRepo := cfg.Catalog
	if catalogRepo == nil {
		var cerr error
		catalogRepo, cerr = catalog.NewRepository(catalog.Config{
			DB:                        db,
			NowMs:                     nowFn,
			Snapshots:                 cfg.Snapshots,
			AllowDetachedControlPlane: cfg.Snapshots == nil,
			Audit:                     auditSink,
			PackPublicKeys:            cfg.PackPublicKeys,
		})
		if cerr != nil {
			return nil, fmt.Errorf("%w: initialize catalog repository: %w", ErrInvalidServerConfig, cerr)
		}
	}

	policyStore := cfg.Policies
	if policyStore == nil {
		var perr error
		policyStore, perr = policyengine.NewStore(policyengine.StoreConfig{
			DB:    db,
			Audit: auditSink,
			NowMs: nowFn,
		})
		if perr != nil {
			return nil, fmt.Errorf("%w: initialize policy store: %w", ErrInvalidServerConfig, perr)
		}
	}

	routeResolver := cfg.RouteResolver
	if routeResolver == nil {
		routeResolver = resolver.New()
	}

	hostResolver := cfg.HostResolver
	if hostResolver == nil {
		hostResolver = egress.NewStdHostResolver()
	}

	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = DefaultServerVersion
	}

	blockedPorts := make(map[int]bool, len(cfg.BlockedAdminPorts))
	for _, p := range cfg.BlockedAdminPorts {
		if p > 0 && p <= 65535 {
			blockedPorts[p] = true
		}
	}

	minDataPlaneNodes := cfg.MinDataPlaneNodes
	if minDataPlaneNodes < 1 {
		minDataPlaneNodes = 1
	}

	marketplace := append([]MarketplaceCatalogEntry(nil), cfg.MarketplaceCatalog...)

	fourEyesSvc := cfg.FourEyes
	if fourEyesSvc == nil && txAudit != nil {
		var feErr error
		fourEyesSvc, feErr = foureyes.NewService(foureyes.Config{
			DB:        db,
			AuditSink: txAudit,
			NowMs:     nowFn,
		})
		if feErr != nil {
			return nil, fmt.Errorf("%w: initialize four-eyes service: %w", ErrInvalidServerConfig, feErr)
		}
	}

	trustedProxies, tpErr := parseTrustedProxyCIDRs(cfg.TrustedProxyCIDRs)
	if tpErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidServerConfig, tpErr)
	}

	s := &Server{
		db:                        db,
		dialect:                   port.DetectDialect(context.Background(), db),
		storage:                   cfg.Store,
		bootstrap:                 cfg.Bootstrap,
		auth:                      cfg.Auth,
		oidc:                      cfg.OIDC,
		fourEyes:                  fourEyesSvc,
		vkeys:                     cfg.VKeys,
		vault:                     cfg.Vault,
		witnessVerifier:           cfg.Witness,
		witnessSigner:             cfg.WitnessSigner,
		ledgers:                   ledgerSvc,
		snapshots:                 cfg.Snapshots,
		killSwitch:                cfg.KillSwitch,
		catalog:                   catalogRepo,
		installer:                 cfg.Installer,
		policies:                  policyStore,
		routeResolver:             routeResolver,
		broker:                    cfg.Broker,
		oauth:                     cfg.OAuth,
		a2aCoordinator:            cfg.A2ACoordinator,
		providerRuntime:           cfg.ProviderRuntime,
		providerRuntimeFactory:    cfg.ProviderRuntimeFactory,
		marketplace:               marketplace,
		archiveResolver:           cfg.ArchiveResolver,
		webhookEnqueue:            cfg.WebhookEnqueue,
		onConfigChange:            cfg.OnConfigChange,
		onExtensionUnquarantined:  cfg.OnExtensionUnquarantined,
		lockfilePath:              strings.TrimSpace(cfg.LockfilePath),
		configPath:                strings.TrimSpace(cfg.ConfigPath),
		probeLimiter:              newSlidingWindowLimiter(cfg.ProbeRateLimitPerMinute, time.Minute),
		audit:                     auditSink,
		txAudit:                   txAudit,
		nowMs:                     nowFn,
		maxBodyBytes:              maxBody,
		cursorSecret:              cursorSecret,
		tokenVerifier:             cfg.TokenVerifier,
		traceFanout:               cfg.TraceFanout,
		extensionUIDataProvider:   cfg.ExtensionUIDataProvider,
		extensionUIActionExecutor: cfg.ExtensionUIActionExecutor,
		retentionLifecycle:        cfg.RetentionLifecycle,
		warehouseStats:            cfg.WarehouseStats,
		warehouseSamplingApply:    cfg.WarehouseSamplingApply,
		federationEgressPolicy:    cfg.FederationEgressPolicy,
		minDataPlaneNodes:         minDataPlaneNodes,
		valkeyPinger:              cfg.ValkeyPinger,
		breaker:                   cfg.Breaker,
		dataPlaneHandler:          cfg.DataPlaneHandler,
		hostResolver:              hostResolver,
		blockedPorts:              blockedPorts,
		offlineMode:               cfg.OfflineMode,
		multiOrgDisabled:          cfg.MultiOrgDisabled,
		trustedProxyCIDRs:         trustedProxies,
		webauthnRPID:              strings.TrimSpace(cfg.WebAuthnRPID),
		webauthnOrigins:           cfg.WebAuthnOrigins,
		version:                   version,
	}
	if s.installer != nil && s.catalog != nil {
		s.installer.SetSyncAdaptersTx(s.catalog.SyncExtensionProviderAdaptersTx)
	}
	// TP-IMP-0087 declarative extension UI engine: construct when a DB is
	// wired; nil provider ports keep ui-data/ui-actions fail-closed (503).
	if s.db != nil {
		if uiStore, storeErr := extensionui.NewSQLStore(s.db); storeErr == nil {
			if uiSvc, svcErr := extensionui.NewService(uiStore, s.extensionUIDataProvider, s.extensionUIActionExecutor); svcErr == nil {
				s.extensionUI = uiSvc
			}
		}
	}

	// TP-IMP-0060 federation services (fail-closed construction).
	fedRegistry, fedErr := oidc.NewRegistry(oidc.RegistryConfig{
		DB: db, Auth: cfg.Auth, Audit: txAudit, SecretLookup: cfg.FederationSecretLookup,
		EgressPolicy: cfg.FederationEgressPolicy, HostResolver: hostResolver, Now: func() time.Time { return time.UnixMilli(nowFn()).UTC() },
	})
	if fedErr != nil {
		return nil, fmt.Errorf("%w: initialize OIDC federation registry: %w", ErrInvalidServerConfig, fedErr)
	}
	s.fedRegistry = fedRegistry
	s.samlSvcs = map[string]*saml.Service{}
	scimSvc, scimErr := scim.NewService(scim.Config{DB: db, Audit: txAudit, NowMs: nowFn})
	if scimErr != nil {
		return nil, fmt.Errorf("%w: initialize SCIM service: %w", ErrInvalidServerConfig, scimErr)
	}
	if s.snapshots != nil {
		scimSvc.SeverVirtualKey = func(keyID string) { s.snapshots.Streams().AbortKey(keyID) }
	}
	scimSvc.SeverPrincipalSessions = cfg.Auth.RevokePrincipalSessions
	s.scimSvc = scimSvc
	wifKey := cfg.WIFSigningKey
	// Witness-key fallback retained only for tests/dev wiring that does
	// not supply a dedicated key; production serve wiring always passes
	// an HKDF-derived dedicated WIF key (SA-03).
	if len(wifKey) == 0 && cfg.WitnessSigner != nil && len(cfg.WitnessSigner.PrivateKey) == ed25519.PrivateKeySize {
		wifKey = cfg.WitnessSigner.PrivateKey
	}
	if len(wifKey) == ed25519.PrivateKeySize {
		wifSvc, wifErr := wif.NewService(wif.Config{
			DB: db, SigningKey: wifKey, EgressPolicy: cfg.FederationEgressPolicy,
			HostResolver: hostResolver, Audit: txAudit, Now: func() time.Time { return time.UnixMilli(nowFn()).UTC() },
		})
		if wifErr != nil {
			return nil, fmt.Errorf("%w: initialize WIF service: %w", ErrInvalidServerConfig, wifErr)
		}
		s.wifSvc = wifSvc
	}

	s.routes = []routeEntry{
		// Group A: Bootstrap & Session/CSRF
		{Method: http.MethodGet, Path: "/admin/v1/bootstrap/status", Public: true, Handler: s.handleBootstrapStatus},
		{Method: http.MethodPost, Path: "/admin/v1/bootstrap/complete", Public: true, Handler: s.handleBootstrapComplete},
		{Method: http.MethodPost, Path: "/admin/v1/auth/login", Public: true, Handler: s.handleAuthLogin},
		{Method: http.MethodPost, Path: "/admin/v1/auth/enroll", Public: true, Handler: s.handleAuthEnroll},
		{Method: http.MethodGet, Path: "/admin/v1/auth/oidc/start", Public: true, Handler: s.handleAuthOIDCStart},
		{Method: http.MethodGet, Path: "/admin/v1/auth/oidc/callback", Public: true, Handler: s.handleAuthOIDCCallback},
		{Method: http.MethodPost, Path: "/admin/v1/auth/oidc/refresh", Action: rbac.ActionSessionSelf, Handler: s.handleAuthOIDCRefresh},
		{Method: http.MethodGet, Path: "/admin/v1/auth/session", Action: rbac.ActionSessionSelf, Handler: s.handleAuthSession},
		{Method: http.MethodPost, Path: "/admin/v1/auth/logout", Action: rbac.ActionSessionSelf, Handler: s.handleAuthLogout},
		// TP-IMP-0059 Group A2: Local MFA (FEAT-060)
		{Method: http.MethodPost, Path: "/admin/v1/auth/mfa/enroll", Action: rbac.ActionSessionSelf, Handler: s.handleMFAEnroll},
		{Method: http.MethodGet, Path: "/admin/v1/auth/mfa/enrollments", Action: rbac.ActionSessionSelf, Handler: s.handleMFAListEnrollments},
		{Method: http.MethodDelete, Path: "/admin/v1/auth/mfa/enrollments/{enrollmentId}", Action: rbac.ActionSessionSelf, Handler: s.handleMFARevokeEnrollment},
		{Method: http.MethodPost, Path: "/admin/v1/auth/mfa/verify", Action: rbac.ActionSessionSelf, Handler: s.handleMFAVerify},
		{Method: http.MethodPost, Path: "/admin/v1/auth/mfa/webauthn/register/options", Action: rbac.ActionSessionSelf, Handler: s.handleWebAuthnRegisterOptions},
		{Method: http.MethodPost, Path: "/admin/v1/auth/mfa/webauthn/register/verify", Action: rbac.ActionSessionSelf, Handler: s.handleWebAuthnRegisterVerify},
		{Method: http.MethodPost, Path: "/admin/v1/auth/mfa/webauthn/assert/options", Action: rbac.ActionSessionSelf, Handler: s.handleWebAuthnAssertOptions},
		{Method: http.MethodPost, Path: "/admin/v1/auth/mfa/webauthn/assert/verify", Action: rbac.ActionSessionSelf, Handler: s.handleWebAuthnAssertVerify},
		// TP-IMP-0059 Group A3: Scoped tokens & service accounts (FEAT-065)
		{Method: http.MethodGet, Path: "/admin/v1/tokens", Action: rbac.ActionTokenRead, Handler: s.handleListTokens},
		{Method: http.MethodPost, Path: "/admin/v1/tokens", Action: rbac.ActionTokenWrite, Handler: s.handleCreateToken},
		{Method: http.MethodPost, Path: "/admin/v1/tokens/{tokenId}/rotate", Action: rbac.ActionTokenWrite, Handler: s.handleRotateToken},
		{Method: http.MethodDelete, Path: "/admin/v1/tokens/{tokenId}", Action: rbac.ActionTokenWrite, Handler: s.handleRevokeToken},
		{Method: http.MethodGet, Path: "/admin/v1/service-accounts", Action: rbac.ActionServiceAccountRead, Handler: s.handleListServiceAccounts},
		{Method: http.MethodPost, Path: "/admin/v1/service-accounts", Action: rbac.ActionServiceAccountWrite, Handler: s.handleCreateServiceAccount},
		{Method: http.MethodGet, Path: "/admin/v1/service-accounts/{accountId}", Action: rbac.ActionServiceAccountRead, Handler: s.handleGetServiceAccount},
		{Method: http.MethodPatch, Path: "/admin/v1/service-accounts/{accountId}", Action: rbac.ActionServiceAccountWrite, Handler: s.handlePatchServiceAccount},
		{Method: http.MethodDelete, Path: "/admin/v1/service-accounts/{accountId}", Action: rbac.ActionServiceAccountWrite, Handler: s.handleDeleteServiceAccount},
		{Method: http.MethodPost, Path: "/admin/v1/service-accounts/{accountId}/keys", Action: rbac.ActionServiceAccountWrite, Handler: s.handleCreateServiceAccountKey},
		{Method: http.MethodDelete, Path: "/admin/v1/service-accounts/{accountId}/keys/{keyId}", Action: rbac.ActionServiceAccountWrite, Handler: s.handleDeleteServiceAccountKey},
		// TP-IMP-0059 Group A4: Enterprises, org units, org patch/suspend, roles (FEAT-066)
		{Method: http.MethodGet, Path: "/admin/v1/enterprises", Action: rbac.ActionEnterpriseRead, Handler: s.handleListEnterprises},
		{Method: http.MethodPost, Path: "/admin/v1/enterprises", Action: rbac.ActionEnterpriseWrite, Handler: s.handleCreateEnterprise},
		{Method: http.MethodGet, Path: "/admin/v1/enterprises/{enterpriseId}", Action: rbac.ActionEnterpriseRead, Handler: s.handleGetEnterprise},
		{Method: http.MethodPatch, Path: "/admin/v1/enterprises/{enterpriseId}", Action: rbac.ActionEnterpriseWrite, Handler: s.handlePatchEnterprise},
		{Method: http.MethodDelete, Path: "/admin/v1/enterprises/{enterpriseId}", Action: rbac.ActionEnterpriseWrite, Handler: s.handleDeleteEnterprise},
		{Method: http.MethodGet, Path: "/admin/v1/org-units", Action: rbac.ActionOrgUnitRead, Handler: s.handleListOrgUnits},
		{Method: http.MethodPost, Path: "/admin/v1/org-units", Action: rbac.ActionOrgUnitWrite, Handler: s.handleCreateOrgUnit},
		{Method: http.MethodGet, Path: "/admin/v1/org-units/{orgUnitId}", Action: rbac.ActionOrgUnitRead, Handler: s.handleGetOrgUnit},
		{Method: http.MethodPatch, Path: "/admin/v1/org-units/{orgUnitId}", Action: rbac.ActionOrgUnitWrite, Handler: s.handlePatchOrgUnit},
		{Method: http.MethodDelete, Path: "/admin/v1/org-units/{orgUnitId}", Action: rbac.ActionOrgUnitWrite, Handler: s.handleDeleteOrgUnit},
		{Method: http.MethodPatch, Path: "/admin/v1/organizations/{orgId}", Action: rbac.ActionOrgDelete, Handler: s.handlePatchOrganization},
		{Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/suspend", Action: rbac.ActionOrgDelete, Handler: s.handleSuspendOrganization},
		{Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/resume", Action: rbac.ActionOrgDelete, Handler: s.handleResumeOrganization},

		// TP-IMP-0060 Group A5: Workforce federation (FEAT-061..064)
		{Method: http.MethodGet, Path: "/admin/v1/identity-providers", Action: rbac.ActionIdPRead, Handler: s.handleListIdPs},
		{Method: http.MethodPost, Path: "/admin/v1/identity-providers", Action: rbac.ActionIdPWrite, Handler: s.handleCreateIdP},
		{Method: http.MethodGet, Path: "/admin/v1/identity-providers/{idpId}", Action: rbac.ActionIdPRead, Handler: s.handleGetIdP},
		{Method: http.MethodPatch, Path: "/admin/v1/identity-providers/{idpId}", Action: rbac.ActionIdPWrite, Handler: s.handleUpdateIdP},
		{Method: http.MethodDelete, Path: "/admin/v1/identity-providers/{idpId}", Action: rbac.ActionIdPWrite, Handler: s.handleDeleteIdP},
		{Method: http.MethodGet, Path: "/admin/v1/auth/saml/{orgSlug}/{idpSlug}/login", Public: true, Handler: s.handleSAMLLogin},
		{Method: http.MethodPost, Path: "/admin/v1/auth/saml/{orgSlug}/{idpSlug}/acs", Public: true, Handler: s.handleSAMLACS},
		{Method: http.MethodGet, Path: "/admin/v1/auth/saml/{orgSlug}/{idpSlug}/metadata", Public: true, Handler: s.handleSAMLMetadata},
		{Method: http.MethodGet, Path: "/admin/v1/scim/tokens", Action: rbac.ActionSCIMTokenRead, Handler: s.handleListSCIMTokens},
		{Method: http.MethodPost, Path: "/admin/v1/scim/tokens", Action: rbac.ActionSCIMTokenWrite, Handler: s.handleCreateSCIMToken},
		{Method: http.MethodDelete, Path: "/admin/v1/scim/tokens/{tokenId}", Action: rbac.ActionSCIMTokenWrite, Handler: s.handleRevokeSCIMToken},
		{Method: http.MethodGet, Path: "/admin/v1/wif/trust-policies", Action: rbac.ActionWIFPolicyRead, Handler: s.handleListWIFPolicies},
		{Method: http.MethodPost, Path: "/admin/v1/wif/trust-policies", Action: rbac.ActionWIFPolicyWrite, Handler: s.handleCreateWIFPolicy},
		{Method: http.MethodGet, Path: "/admin/v1/wif/trust-policies/{policyId}", Action: rbac.ActionWIFPolicyRead, Handler: s.handleGetWIFPolicy},
		{Method: http.MethodPatch, Path: "/admin/v1/wif/trust-policies/{policyId}", Action: rbac.ActionWIFPolicyWrite, Handler: s.handleUpdateWIFPolicy},
		{Method: http.MethodDelete, Path: "/admin/v1/wif/trust-policies/{policyId}", Action: rbac.ActionWIFPolicyWrite, Handler: s.handleDeleteWIFPolicy},
		{Method: http.MethodPost, Path: "/admin/v1/policies/validate", Action: rbac.ActionPolicyRead, Handler: s.handleValidatePolicyExpression},
		{Method: http.MethodGet, Path: "/admin/v1/policies", Action: rbac.ActionPolicyRead, Handler: s.handleListPolicies},
		{Method: http.MethodDelete, Path: "/admin/v1/policies/{policyId}", Action: rbac.ActionPolicyProjectWrite, Handler: s.handleDeletePolicyReset},

		// Group B: Organizations, Projects & Environments
		{Method: http.MethodGet, Path: "/admin/v1/organizations", Action: rbac.ActionOrgRead, Handler: s.handleListOrganizations},
		{Method: http.MethodPost, Path: "/admin/v1/organizations", Action: rbac.ActionOrgCreate, Handler: s.handleCreateOrganization},
		{Method: http.MethodDelete, Path: "/admin/v1/organizations/{orgId}", Action: rbac.ActionOrgDelete, Handler: s.handleDeleteOrganization},
		{Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/finalize-erasure", Action: rbac.ActionOrgDelete, Handler: s.handleFinalizeOrganizationErasure},
		{Method: http.MethodGet, Path: "/admin/v1/projects", Action: rbac.ActionProjectRead, Handler: s.handleListProjects},
		{Method: http.MethodPost, Path: "/admin/v1/projects", Action: rbac.ActionProjectWrite, Handler: s.handleCreateProject},
		{Method: http.MethodDelete, Path: "/admin/v1/projects/{projectId}", Action: rbac.ActionProjectWrite, Handler: s.handleDeleteProject},
		{Method: http.MethodGet, Path: "/admin/v1/projects/{projectId}/environments", Action: rbac.ActionProjectRead, Handler: s.handleListProjectEnvironments},
		{Method: http.MethodPost, Path: "/admin/v1/projects/{projectId}/environments", Action: rbac.ActionEnvironmentWrite, Handler: s.handleCreateProjectEnvironment},

		// Group C: RBAC Members & Virtual Keys
		{Method: http.MethodGet, Path: "/admin/v1/members", Action: rbac.ActionMemberRead, Handler: s.handleListMembers},
		{Method: http.MethodPost, Path: "/admin/v1/members", Action: rbac.ActionMemberWrite, Handler: s.handleCreateMember},
		{Method: http.MethodPatch, Path: "/admin/v1/members/{memberId}/roles", Action: rbac.ActionMemberWrite, Handler: s.handleUpdateMemberRoles},
		{Method: http.MethodPost, Path: "/admin/v1/members/{memberId}/enrollment-token", Action: rbac.ActionMemberWrite, Handler: s.handleIssueMemberEnrollmentToken},
		{Method: http.MethodGet, Path: "/admin/v1/virtual-keys", Action: rbac.ActionVKeyRead, Handler: s.handleListVirtualKeys},
		{Method: http.MethodPost, Path: "/admin/v1/virtual-keys", Action: rbac.ActionVKeyCreate, Handler: s.handleCreateVirtualKey},
		{Method: http.MethodPost, Path: "/admin/v1/projects/{projectId}/virtual-keys", Action: rbac.ActionVKeyCreate, Handler: s.handleCreateProjectVirtualKey},
		{Method: http.MethodPatch, Path: "/admin/v1/virtual-keys/{keyId}", Action: rbac.ActionVKeyCreate, Handler: s.handleUpdateVirtualKey},
		{Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/rotate", Action: rbac.ActionVKeyRotate, Handler: s.handleRotateVirtualKey},
		{Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/revoke", Action: rbac.ActionVKeyRevoke, Handler: s.handleRevokeVirtualKey},
		{Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/suspend", Action: rbac.ActionVKeyRevoke, Handler: s.handleSuspendVirtualKey},
		{Method: http.MethodDelete, Path: "/admin/v1/virtual-keys/{keyId}", Action: rbac.ActionVKeyRevoke, Handler: s.handleDeleteVirtualKey},

		// Group E: Provider Adapters, Write-Only Secrets & Connections
		{Method: http.MethodGet, Path: "/admin/v1/provider-adapters", Action: rbac.ActionConnectionRead, Handler: s.handleListProviderAdapters},
		{Method: http.MethodPost, Path: "/admin/v1/provider-adapters", Action: rbac.ActionConnectionWrite, Handler: s.handleCreateProviderAdapter},
		{Method: http.MethodGet, Path: "/admin/v1/provider-adapters/{adapterId}", Action: rbac.ActionConnectionRead, Handler: s.handleGetProviderAdapter},
		{Method: http.MethodGet, Path: "/admin/v1/secrets", Action: rbac.ActionSecretReadMeta, Handler: s.handleListSecrets},
		{Method: http.MethodPost, Path: "/admin/v1/secrets", Action: rbac.ActionSecretWrite, Handler: s.handleCreateSecret},
		{Method: http.MethodDelete, Path: "/admin/v1/secrets/{credentialId}", Action: rbac.ActionSecretWrite, Handler: s.handleDeleteSecret},
		{Method: http.MethodPut, Path: "/admin/v1/secrets/{credentialId}", Action: rbac.ActionSecretWrite, Handler: s.handleRotateSecret},
		{Method: http.MethodGet, Path: "/admin/v1/connections", Action: rbac.ActionConnectionRead, Handler: s.handleListConnections},
		{Method: http.MethodPost, Path: "/admin/v1/connections", Action: rbac.ActionConnectionWrite, Handler: s.handleCreateConnection},
		{Method: http.MethodPatch, Path: "/admin/v1/connections/{connectionId}", Action: rbac.ActionConnectionWrite, Handler: s.handleUpdateConnection},
		{Method: http.MethodDelete, Path: "/admin/v1/connections/{connectionId}", Action: rbac.ActionConnectionWrite, Handler: s.handleDeleteConnection},
		{Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/lifecycle", Action: rbac.ActionConnectionWrite, Handler: s.handleConnectionLifecycle},
		{Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/test", Action: rbac.ActionConnectionWrite, Handler: s.handleTestConnection},
		{Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/oauth/start", Action: rbac.ActionConnectionWrite, Handler: s.handleStartConnectionOAuth},
		{Method: http.MethodGet, Path: "/admin/v1/oauth/callback", Action: rbac.ActionConnectionWrite, Handler: s.handleOAuthCallback},
		{Method: http.MethodPost, Path: "/admin/v1/oauth/device/poll", Action: rbac.ActionConnectionWrite, Handler: s.handleOAuthDevicePoll},

		// Group F: Logical Models & Model Deployments
		{Method: http.MethodGet, Path: "/admin/v1/models", Action: rbac.ActionModelRead, Handler: s.handleListAdminModels},
		{Method: http.MethodPost, Path: "/admin/v1/models", Action: rbac.ActionModelWrite, Handler: s.handleCreateAdminModel},
		// TP-IMP-0064: static deprecations radar before {modelId} routes.
		{Method: http.MethodGet, Path: "/admin/v1/models/deprecations", Action: rbac.ActionModelRead, Handler: s.handleListModelDeprecations},
		{Method: http.MethodGet, Path: "/admin/v1/models/{modelId}", Action: rbac.ActionModelRead, Handler: s.handleGetAdminModel},
		{Method: http.MethodPatch, Path: "/admin/v1/models/{modelId}", Action: rbac.ActionModelWrite, Handler: s.handlePatchAdminModel},
		{Method: http.MethodDelete, Path: "/admin/v1/models/{modelId}", Action: rbac.ActionModelWrite, Handler: s.handleDeleteAdminModel},
		{Method: http.MethodPost, Path: "/admin/v1/models/{modelId}/lifecycle", Action: rbac.ActionModelWrite, Handler: s.handleModelLifecycle},
		{Method: http.MethodPost, Path: "/admin/v1/models/{modelId}/advise-migration", Action: rbac.ActionModelWrite, Handler: s.handleAdviseMigration},
		{Method: http.MethodPost, Path: "/admin/v1/models/{modelId}/license-waivers", Action: rbac.ActionModelWrite, Handler: s.handleGrantLicenseWaiver},
		{Method: http.MethodGet, Path: "/admin/v1/deployments", Action: rbac.ActionModelRead, Handler: s.handleListDeployments},
		{Method: http.MethodPost, Path: "/admin/v1/deployments", Action: rbac.ActionModelWrite, Handler: s.handleCreateDeployment},
		{Method: http.MethodPost, Path: "/admin/v1/deployments/bulk-onboard", Action: rbac.ActionModelWrite, Handler: s.handleBulkOnboard},
		{Method: http.MethodPatch, Path: "/admin/v1/deployments/{deploymentId}", Action: rbac.ActionModelWrite, Handler: s.handleUpdateDeploymentWithPTU},
		{Method: http.MethodDelete, Path: "/admin/v1/deployments/{deploymentId}", Action: rbac.ActionModelWrite, Handler: s.handleDeleteDeployment},
		{Method: http.MethodPost, Path: "/admin/v1/deployments/{deploymentId}/lifecycle", Action: rbac.ActionModelWrite, Handler: s.handleDeploymentLifecycle},
		// TP-IMP-0070: SM-04 breaker ops (FEAT-032). Colon actions ride
		// the deploymentId segment, parsed in-handler (canary precedent).
		{Method: http.MethodPost, Path: "/admin/v1/deployments/{deploymentId}", Action: rbac.ActionModelWrite, Handler: s.handleDeploymentBreakerAction},
		{Method: http.MethodGet, Path: "/admin/v1/deployments/{deploymentId}/breaker-status", Action: rbac.ActionModelRead, Handler: s.handleDeploymentBreakerStatus},
		// TP-IMP-0064: BlindBroker account discovery (FEAT-019).
		{Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/discover-models", Action: rbac.ActionConnectionWrite, Handler: s.handleDiscoverConnectionModels},
		{Method: http.MethodGet, Path: "/admin/v1/connections/{connectionId}/discovered-models", Action: rbac.ActionConnectionRead, Handler: s.handleListDiscoveredModels},

		// Group G: Marketplace, Extensions & Lockfile (static paths before {installationId})
		{Method: http.MethodGet, Path: "/admin/v1/marketplace/catalog", Action: rbac.ActionExtensionRead, Handler: s.handleListMarketplaceCatalog},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/install", Action: rbac.ActionExtensionStage, Handler: s.handleStageExtensionInstall},
		{Method: http.MethodGet, Path: "/admin/v1/extensions/installations", Action: rbac.ActionExtensionRead, Handler: s.handleListExtensionInstallations},
		{Method: http.MethodGet, Path: "/admin/v1/extensions/lockfile", Action: rbac.ActionExtensionRead, Handler: s.handleGetExtensionLockfile},
		{Method: http.MethodGet, Path: "/admin/v1/extensions/{installationId}/permission-diff", Action: rbac.ActionExtensionRead, Handler: s.handleGetExtensionPermissionDiff},
		// TP-IMP-0087: host-rendered declarative extension UI (tanpopo.ui.v1).
		{Method: http.MethodGet, Path: "/admin/v1/ui-descriptors", Action: rbac.ActionExtensionRead, Handler: s.handleListExtensionUIDescriptors},
		{Method: http.MethodGet, Path: "/admin/v1/extensions/{installationId}/ui-data/{sourceId}", Action: rbac.ActionExtensionRead, Handler: s.handleFetchExtensionUIData},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/ui-actions/{actionId}", Action: rbac.ActionExtensionRead, Handler: s.handleInvokeExtensionUIAction},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/approve-permissions", Action: rbac.ActionExtensionApprove, Handler: s.handleApproveExtensionPermissions},
		// TP-IMP-0088: marketplace lifecycle (calm disable, canary promote),
		// publisher validation portal, review requests, and catalog yank.
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/disable", Action: rbac.ActionExtensionApprove, Handler: s.handleDisableExtension},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/canary/promote", Action: rbac.ActionExtensionApprove, Handler: s.handlePromoteCanaryExtension},
		{Method: http.MethodPost, Path: "/admin/v1/marketplace/publisher/validate", Action: rbac.ActionExtensionStage, Handler: s.handleValidatePublisherSubmission},
		{Method: http.MethodPost, Path: "/admin/v1/marketplace/review-requests", Action: rbac.ActionExtensionRead, Handler: s.handleRequestMarketplaceReview},
		{Method: http.MethodPost, Path: "/admin/v1/marketplace/catalog/{packageId}/versions/{version}/yank", Action: rbac.ActionExtensionApprove, Handler: s.handleYankMarketplaceVersion},
		// TP-IMP-0089 governed private sources + bundle courier import
		// (FEAT-109/110/111; wiring sanction granted on PAND-127 ruling
		// 01a2c43b-028f-7d1a-a98d-990601bd0559).
		{Method: http.MethodPost, Path: "/admin/v1/extension-sources", Action: rbac.ActionExtensionStage, Handler: s.handleRegisterExtensionSource},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/bundles/import", Action: rbac.ActionExtensionStage, Handler: s.handleImportExtensionBundle},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/quarantine", Action: rbac.ActionExtensionQuarantine, Handler: s.handleQuarantineExtension},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/unquarantine", Action: rbac.ActionExtensionQuarantine, Handler: s.handleUnquarantineExtension},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/upgrade", Action: rbac.ActionExtensionStage, Handler: s.handleUpgradeExtension},
		{Method: http.MethodPost, Path: "/admin/v1/extensions/{installationId}/rollback", Action: rbac.ActionExtensionApprove, Handler: s.handleRollbackExtension},
		{Method: http.MethodDelete, Path: "/admin/v1/extensions/{installationId}", Action: rbac.ActionExtensionApprove, Handler: s.handleUninstallOrDiscardExtension},
		{Method: http.MethodPut, Path: "/admin/v1/organizations/{orgId}/extension-policies", Action: rbac.ActionExtensionOrgPolicy, Handler: s.handlePutOrgExtensionPolicies},

		// Group H: Routing Rules, Dry-Run Explain & Hierarchical Policies (static paths before params)
		{Method: http.MethodPost, Path: "/admin/v1/routes/explain", Action: rbac.ActionRouteExplain, Handler: s.handleExplainRoute},
		{Method: http.MethodGet, Path: "/admin/v1/routes", Action: rbac.ActionRouteRead, Handler: s.handleListRoutes},
		{Method: http.MethodPost, Path: "/admin/v1/routes", Action: rbac.ActionRouteWrite, Handler: s.handleCreateRoute},
		{Method: http.MethodPut, Path: "/admin/v1/routes/{routeId}", Action: rbac.ActionRouteWrite, Handler: s.handleUpdateRoute},
		{Method: http.MethodDelete, Path: "/admin/v1/routes/{routeId}", Action: rbac.ActionRouteWrite, Handler: s.handleDeleteRoute},
		// TP-IMP-0069: POST /admin/v1/routes/{routeId}:promote-canary|abort-canary
		// (colon action rides the routeId segment; parsed in-handler).
		{Method: http.MethodPost, Path: "/admin/v1/routes/{routeId}", Action: rbac.ActionRouteWrite, Handler: s.handleRouteCanaryAction},
		{Method: http.MethodGet, Path: "/admin/v1/policies/effective", Action: rbac.ActionPolicyRead, Handler: s.handleGetEffectivePolicy},
		// TP-IMP-0060: after /policies/effective so the literal segment wins over {policyId}.
		{Method: http.MethodGet, Path: "/admin/v1/policies/{policyId}", Action: rbac.ActionPolicyRead, Handler: s.handleGetPolicy},
		{Method: http.MethodPut, Path: "/admin/v1/policies/{policyId}", Action: rbac.ActionPolicyProjectWrite, Handler: s.handleUpdatePolicy},

		// Group I: MCP Governance Hub & A2A Federation
		{Method: http.MethodGet, Path: "/admin/v1/mcp/servers", Action: rbac.ActionMCPRead, Handler: s.handleListMCPServers},
		{Method: http.MethodPost, Path: "/admin/v1/mcp/servers", Action: rbac.ActionMCPWrite, Handler: s.handleRegisterMCPServer},
		{Method: http.MethodPost, Path: "/admin/v1/mcp/servers/{serverId}/sync-tools", Action: rbac.ActionMCPWrite, Handler: s.handleSyncMCPTools},
		{Method: http.MethodPost, Path: "/admin/v1/mcp/tools/{toolId}/approve-schema", Action: rbac.ActionMCPSchemaApprove, Handler: s.handleApproveMCPSchema},
		{Method: http.MethodGet, Path: "/admin/v1/mcp/tools/{toolId}/grants", Action: rbac.ActionMCPRead, Handler: s.handleListMCPToolGrants},
		{Method: http.MethodPost, Path: "/admin/v1/mcp/tools/{toolId}/grants", Action: rbac.ActionMCPWrite, Handler: s.handleCreateMCPToolGrant},
		{Method: http.MethodDelete, Path: "/admin/v1/mcp/grants/{grantId}", Action: rbac.ActionMCPWrite, Handler: s.handleDeleteMCPToolGrant},
		{Method: http.MethodGet, Path: "/admin/v1/a2a/agents", Action: rbac.ActionMCPRead, Handler: s.handleListA2AAgents},
		{Method: http.MethodPost, Path: "/admin/v1/a2a/agents", Action: rbac.ActionMCPWrite, Handler: s.handleRegisterA2AAgent},
		{Method: http.MethodGet, Path: "/admin/v1/a2a/tasks", Action: rbac.ActionMCPRead, Handler: s.handleListA2ATasks},
		{Method: http.MethodPost, Path: "/admin/v1/a2a/tasks/{taskId}/resume", Action: rbac.ActionMCPWrite, Handler: s.handleResumeA2ATask},
		{Method: http.MethodPost, Path: "/admin/v1/a2a/tasks/{taskId}/cancel", Action: rbac.ActionMCPWrite, Handler: s.handleCancelA2ATask},

		// Group D: Control Plane Overview & Active Alerts
		{Method: http.MethodGet, Path: "/admin/v1/overview/summary", Action: rbac.ActionBudgetRead, Handler: s.handleGetOverviewSummary},
		{Method: http.MethodGet, Path: "/admin/v1/alerts/active", Action: rbac.ActionBudgetRead, Handler: s.handleListActiveAlerts},

		// Group J: Observability Traces, Debug Payloads, Budgets & FinOps Usage
		{Method: http.MethodGet, Path: "/admin/v1/traces", Action: rbac.ActionTraceReadMeta, Handler: s.handleListTraces},
		{Method: http.MethodGet, Path: "/admin/v1/traces/export", Action: rbac.ActionTraceReadMeta, Handler: s.handleExportTraces},
		{Method: http.MethodGet, Path: "/admin/v1/traces/stream", Action: rbac.ActionTraceReadMeta, Handler: s.handleStreamTraces},
		{Method: http.MethodGet, Path: "/admin/v1/traces/{requestId}", Action: rbac.ActionTraceReadMeta, Handler: s.handleGetTraceWaterfall},
		{Method: http.MethodGet, Path: "/admin/v1/traces/{requestId}/debug-payload", Action: rbac.ActionTraceReadDebugBlob, Handler: s.handleGetTraceDebugPayload},
		{Method: http.MethodGet, Path: "/admin/v1/budgets", Action: rbac.ActionBudgetRead, Handler: s.handleListBudgets},
		{Method: http.MethodPost, Path: "/admin/v1/budgets", Action: rbac.ActionBudgetWrite, Handler: s.handleCreateBudget},
		{Method: http.MethodGet, Path: "/admin/v1/budgets/{budgetId}", Action: rbac.ActionBudgetRead, Handler: s.handleGetBudget},
		{Method: http.MethodPut, Path: "/admin/v1/budgets/{budgetId}", Action: rbac.ActionBudgetWrite, Handler: s.handleUpdateBudget},
		{Method: http.MethodDelete, Path: "/admin/v1/budgets/{budgetId}", Action: rbac.ActionBudgetWrite, Handler: s.handleDeleteBudget},
		{Method: http.MethodGet, Path: "/admin/v1/budgets/{budgetId}/leases", Action: rbac.ActionBudgetRead, Handler: s.handleListBudgetLeases},
		{Method: http.MethodPost, Path: "/admin/v1/finops:calc-preview", Action: rbac.ActionBudgetRead, Handler: s.handleFinOpsCalcPreview},
		{Method: http.MethodGet, Path: "/admin/v1/usage/summary", Action: rbac.ActionBudgetRead, Handler: s.handleGetUsageSummary},
		{Method: http.MethodGet, Path: "/admin/v1/usage/export", Action: rbac.ActionBudgetRead, Handler: s.handleExportUsage},
		{Method: http.MethodGet, Path: "/admin/v1/usage/rollups", Action: rbac.ActionBudgetRead, Handler: s.handleListUsageRollups},
		{Method: http.MethodPost, Path: "/admin/v1/usage/rollups:aggregate", Action: rbac.ActionBudgetWrite, Handler: s.handleAggregateUsageRollups},
		{Method: http.MethodGet, Path: "/admin/v1/usage/receipts", Action: rbac.ActionBudgetRead, Handler: s.handleListUsageReceipts},
		{Method: http.MethodPost, Path: "/admin/v1/usage/receipts:generate", Action: rbac.ActionBudgetWrite, Handler: s.handleGenerateUsageReceipt},
		{Method: http.MethodPost, Path: "/admin/v1/usage/receipts:verify", Action: rbac.ActionBudgetRead, Handler: s.handleVerifyUsageReceipt},
		{Method: http.MethodPost, Path: "/admin/v1/usage/reconcile", Action: rbac.ActionBudgetWrite, Handler: s.handleReconcileInvoice},
		{Method: http.MethodGet, Path: "/admin/v1/usage/variances", Action: rbac.ActionBudgetRead, Handler: s.handleListUsageVariances},
		// Group J2: DOM-07 multi-tier caching (TP-IMP-0073, FEAT-044..046).
		{Method: http.MethodPost, Path: "/admin/v1/cache:invalidate", Action: rbac.ActionRouteWrite, Handler: s.handleInvalidateCache},
		{Method: http.MethodGet, Path: "/admin/v1/cache/analytics", Action: rbac.ActionRouteRead, Handler: s.handleCacheAnalytics},
		{Method: http.MethodPost, Path: "/admin/v1/cache/semantic/namespaces", Action: rbac.ActionRouteWrite, Handler: s.handleUpsertSemanticNamespace},
		{Method: http.MethodGet, Path: "/admin/v1/cache/semantic/namespaces", Action: rbac.ActionRouteRead, Handler: s.handleListSemanticNamespaces},

		{Method: http.MethodGet, Path: "/admin/v1/webhooks", Action: rbac.ActionWebhookRead, Handler: s.handleListWebhooks},
		{Method: http.MethodPost, Path: "/admin/v1/webhooks", Action: rbac.ActionWebhookWrite, Handler: s.handleCreateWebhook},
		{Method: http.MethodPatch, Path: "/admin/v1/webhooks/{subscriptionId}", Action: rbac.ActionWebhookWrite, Handler: s.handleUpdateWebhook},
		{Method: http.MethodDelete, Path: "/admin/v1/webhooks/{subscriptionId}", Action: rbac.ActionWebhookWrite, Handler: s.handleDeleteWebhook},

		// TP-IMP-0090: notification center, preferences, channels,
		// delivery inspector, DLQ replay, test ping, and dual-secret
		// rotation (FEAT-112..114, LC-19; wiring sanction on PAND-128
		// ruling 01a2bf67-6ced-71cf-a2c8-55c62ab04256).
		{Method: http.MethodGet, Path: "/admin/v1/notifications/inbox", Action: rbac.ActionSessionSelf, Handler: s.handleListNotificationInbox},
		{Method: http.MethodPatch, Path: "/admin/v1/notifications/inbox/{notificationId}", Action: rbac.ActionSessionSelf, Handler: s.handleUpdateNotificationInboxState},
		{Method: http.MethodGet, Path: "/admin/v1/notifications/preferences", Action: rbac.ActionSessionSelf, Handler: s.handleGetNotificationPreferences},
		{Method: http.MethodPut, Path: "/admin/v1/notifications/preferences", Action: rbac.ActionSessionSelf, Handler: s.handlePutNotificationPreferences},
		{Method: http.MethodGet, Path: "/admin/v1/notification-channels", Action: rbac.ActionSessionSelf, Handler: s.handleListNotificationChannels},
		// TP-IMP-0091: ChatOps HITL callbacks (Public per target
		// security: []) + self-service IDE keys (FEAT-115/118;
		// wiring sanction granted on PAND-129 ruling
		// 01a2c432-365b-77b7-8a3c-f2ea7bffddba).
		{Method: http.MethodPost, Path: "/admin/v1/callbacks/notifications/{orgSlug}/{provider}", Public: true, Handler: s.handleInteractiveChatOpsCallback},
		{Method: http.MethodPost, Path: "/admin/v1/users/me/ide-keys", Action: rbac.ActionSessionSelf, Handler: s.handleIssueSelfServiceIdeVirtualKey},
		// PAND-179 D-B: RFC 8628 device-code server endpoints
		// (authorize/token public per target security: [];
		// approve is the one sanctioned beyond-target op, Tech
		// Lead ruling 01a2d112-8c80-7634-8eb1-ad81607d50a3).
		{Method: http.MethodPost, Path: "/admin/v1/auth/device/authorize", Public: true, Handler: s.handleStartCliDeviceAuthorization},
		{Method: http.MethodPost, Path: "/admin/v1/auth/device/token", Public: true, Handler: s.handlePollCliDeviceToken},
		{Method: http.MethodPost, Path: "/admin/v1/auth/device/approve", Action: rbac.ActionTokenWrite, Handler: s.handleApproveCliDevice},
		{Method: http.MethodGet, Path: "/admin/v1/webhooks/{subscriptionId}/deliveries", Action: rbac.ActionWebhookRead, Handler: s.handleListWebhookDeliveries},
		{Method: http.MethodPost, Path: "/admin/v1/webhooks/{subscriptionId}/deliveries/{deliveryId}/replay", Action: rbac.ActionWebhookWrite, Handler: s.handleReplayWebhookDelivery},
		{Method: http.MethodPost, Path: "/admin/v1/webhooks/{subscriptionId}/test-ping", Action: rbac.ActionWebhookWrite, Handler: s.handleTestWebhookPing},
		{Method: http.MethodPost, Path: "/admin/v1/webhooks/{subscriptionId}/signing-secret/rotate", Action: rbac.ActionWebhookWrite, Handler: s.handleRotateWebhookSigningSecret},
		{Method: http.MethodPost, Path: "/admin/v1/webhooks/{subscriptionId}/signing-secret/promote", Action: rbac.ActionWebhookWrite, Handler: s.handlePromoteWebhookSigningSecret},

		// Group F2: Rate Cards v3, signed packs & price quarantine (TP-IMP-0063, DOM-03).
		{Method: http.MethodGet, Path: "/admin/v1/rate-cards", Action: rbac.ActionModelRead, Handler: s.handleListRateCardVersions},
		{Method: http.MethodPost, Path: "/admin/v1/rate-cards", Action: rbac.ActionModelWrite, Handler: s.handleCreateRateCardOverride},
		{Method: http.MethodGet, Path: "/admin/v1/rate-cards/{rateCardId}", Action: rbac.ActionModelRead, Handler: s.handleGetRateCardVersion},
		{Method: http.MethodPatch, Path: "/admin/v1/rate-cards/{rateCardId}", Action: rbac.ActionModelWrite, Handler: s.handlePatchRateCardOverride},
		{Method: http.MethodDelete, Path: "/admin/v1/rate-cards/{rateCardId}", Action: rbac.ActionModelWrite, Handler: s.handleDeleteRateCardOverride},
		{Method: http.MethodGet, Path: "/admin/v1/model-packs", Action: rbac.ActionModelRead, Handler: s.handleListModelPacks},
		{Method: http.MethodPost, Path: "/admin/v1/model-packs", Action: rbac.ActionModelWrite, Handler: s.handleImportModelPack},
		{Method: http.MethodGet, Path: "/admin/v1/model-packs/{packId}", Action: rbac.ActionModelRead, Handler: s.handleGetModelPack},
		{Method: http.MethodGet, Path: "/admin/v1/price-quarantines", Action: rbac.ActionModelRead, Handler: s.handleListPriceQuarantines},
		{Method: http.MethodPost, Path: "/admin/v1/price-quarantines/{quarantineId}/decide", Action: rbac.ActionModelWrite, Handler: s.handleDecidePriceQuarantine},

		// Group K: Approvals, Audit Log, Hash-Chain Verification, Kill Switch & Blast Radius
		{Method: http.MethodGet, Path: "/admin/v1/approvals", Action: rbac.ActionApprovalRead, Handler: s.handleListApprovals},
		{Method: http.MethodPost, Path: "/admin/v1/approvals/{approvalId}/decide", Action: rbac.ActionApprovalDecide, Handler: s.handleDecideApproval},
		{Method: http.MethodGet, Path: "/admin/v1/change-requests", Action: rbac.ActionApprovalRead, Handler: s.handleListChangeRequests},
		{Method: http.MethodPost, Path: "/admin/v1/change-requests", Action: rbac.ActionApprovalDecide, Handler: s.handleInitiateChangeRequest},
		{Method: http.MethodPost, Path: "/admin/v1/change-requests/{requestId}/decide", Action: rbac.ActionApprovalDecide, Handler: s.handleDecideChangeRequest},
		// TP-IMP-0079 governance queue + fence surface (Group K cont.).
		{Method: http.MethodGet, Path: "/admin/v1/change-requests/{requestId}", Action: rbac.ActionApprovalRead, Handler: s.handleGetChangeRequest},
		{Method: http.MethodPost, Path: "/admin/v1/change-requests/{requestId}/diff-preview", Action: rbac.ActionApprovalRead, Handler: s.handleDiffPreviewChangeRequest},
		{Method: http.MethodPost, Path: "/admin/v1/change-requests/{requestId}/cancel", Action: rbac.ActionApprovalDecide, Handler: s.handleCancelChangeRequest},
		{Method: http.MethodGet, Path: "/admin/v1/governance/status", Action: rbac.ActionApprovalRead, Handler: s.handleGovernanceStatus},
		{Method: http.MethodPost, Path: "/admin/v1/governance/fence-evaluate", Action: rbac.ActionPolicyRead, Handler: s.handleEvaluateGovernanceFence},
		{Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/compliance-attestation", Action: rbac.ActionConnectionWrite, Handler: s.handleComplianceAttestation},
		{Method: http.MethodPost, Path: "/admin/v1/audit-events/verify", Action: rbac.ActionAuditReadVerify, Handler: s.handleVerifyAuditHashChain},
		{Method: http.MethodGet, Path: "/admin/v1/audit-events", Action: rbac.ActionAuditReadVerify, Handler: s.handleListAuditEvents},
		// TP-IMP-0080 audit evidence, compliance bundles & EU AI Act profile (Group K cont.).
		{Method: http.MethodGet, Path: "/admin/v1/audit-events/export", Action: rbac.ActionAuditReadVerify, Handler: s.handleExportAuditEvents},
		{Method: http.MethodGet, Path: "/admin/v1/audit-events/seals", Action: rbac.ActionAuditReadVerify, Handler: s.handleListAuditPartitionSeals},
		{Method: http.MethodPost, Path: "/admin/v1/compliance/evidence-packs", Action: rbac.ActionAuditReadVerify, Handler: s.handleCreateComplianceEvidencePack},
		{Method: http.MethodPost, Path: "/admin/v1/compliance/evidence-packs/verify", Action: rbac.ActionAuditReadVerify, Handler: s.handleVerifyComplianceEvidencePack},
		{Method: http.MethodGet, Path: "/admin/v1/organizations/{orgId}/compliance-profile", Action: rbac.ActionOrgRead, Handler: s.handleGetComplianceProfile},
		{Method: http.MethodPatch, Path: "/admin/v1/organizations/{orgId}/compliance-profile", Action: rbac.ActionPolicyProjectWrite, Handler: s.handlePatchComplianceProfile},
		{Method: http.MethodGet, Path: "/admin/v1/ops/erasure-certificates/{orgId}", Action: rbac.ActionAuditReadVerify, Handler: s.handleGetErasureCertificate},
		{Method: http.MethodGet, Path: "/admin/v1/conversations", Action: rbac.ActionOpsRead, Handler: s.handleListAdminConversations},
		{Method: http.MethodGet, Path: "/admin/v1/conversations/{threadId}", Action: rbac.ActionOpsRead, Handler: s.handleGetAdminConversation},
		{Method: http.MethodDelete, Path: "/admin/v1/conversations/{threadId}", Action: rbac.ActionOpsWrite, Handler: s.handleDeleteAdminConversation},
		{Method: http.MethodGet, Path: "/admin/v1/kill-switches", Action: rbac.ActionKillSwitchTrigger, Handler: s.handleListKillSwitches},
		{Method: http.MethodPost, Path: "/admin/v1/kill-switches", Action: rbac.ActionKillSwitchTrigger, Handler: s.handleTriggerKillSwitch},
		{Method: http.MethodDelete, Path: "/admin/v1/kill-switches/{switchId}", Action: rbac.ActionKillSwitchTrigger, Handler: s.handleClearKillSwitch},
		{Method: http.MethodGet, Path: "/admin/v1/blast-radius", Action: rbac.ActionAuditReadVerify, Handler: s.handleQueryBlastRadius},

		// Group L: Minimum reusable Unit 32 lifecycle core required by Unit 30 Operations.
		{Method: http.MethodGet, Path: "/admin/v1/ops/cluster-status", Action: rbac.ActionOpsRead, Handler: s.handleGetClusterOpsStatus},
		{Method: http.MethodPost, Path: "/admin/v1/ops/backups", Action: rbac.ActionOpsWrite, Handler: s.handleCreateEncryptedBackup},
		{Method: http.MethodPost, Path: "/admin/v1/ops/keys/retire", Action: rbac.ActionOpsWrite, Handler: s.handleRetireMasterKEK},
		{Method: http.MethodGet, Path: "/admin/v1/vault/keks", Action: rbac.ActionOpsRead, Handler: s.handleListVaultKEKs},
		{Method: http.MethodPost, Path: "/admin/v1/vault/keks/{kekId}/rewrap", Action: rbac.ActionOpsWrite, Handler: s.handleVaultKEKRewrap},
		{Method: http.MethodPost, Path: "/admin/v1/vault/keks/{kekId}/retire", Action: rbac.ActionOpsWrite, Handler: s.handleRetireVaultKEK},
		{Method: http.MethodPost, Path: "/admin/v1/ops/upgrades/preflight", Action: rbac.ActionOpsWrite, Handler: s.handleRunUpgradePreflight},
		{Method: http.MethodPost, Path: "/admin/v1/playground/sessions", Action: rbac.ActionPlaygroundCreate, Handler: s.handleCreatePlaygroundSession},
		{Method: http.MethodPost, Path: "/admin/v1/playground/sessions/{sessionId}/revoke", Action: rbac.ActionPlaygroundCreate, Handler: s.handleRevokePlaygroundSession},
		// Group M: TP-IMP-0056 diagnostics, retention & cluster-node maintenance (FND-006/FND-014).
		{Method: http.MethodGet, Path: "/admin/v1/openapi.json", Action: rbac.ActionOpsRead, Handler: s.handleGetOpenAPIJSON},
		{Method: http.MethodPost, Path: "/admin/v1/diagnostics/smoke-test", Action: rbac.ActionOpsRead, Handler: s.handleRunSmokeTest},
		{Method: http.MethodPost, Path: "/admin/v1/diagnostics/support-bundle", Action: rbac.ActionSupportBundleExport, Handler: s.handleCreateSupportBundle},
		{Method: http.MethodPut, Path: "/admin/v1/settings/retention", Action: rbac.ActionRetentionWrite, Handler: s.handleUpdateRetentionSettings},
		// Group N: TP-IMP-0076 telemetry exporters, retention run & sampling (FEAT-050/051/052).
		{Method: http.MethodGet, Path: "/admin/v1/settings/retention", Action: rbac.ActionOpsRead, Handler: s.handleGetRetentionSettings},
		{Method: http.MethodPost, Path: "/admin/v1/ops/retention/run", Action: rbac.ActionRetentionWrite, Handler: s.handleRunRetention},
		{Method: http.MethodGet, Path: "/admin/v1/settings/telemetry-exporters", Action: rbac.ActionOpsRead, Handler: s.handleGetTelemetryExporters},
		{Method: http.MethodPut, Path: "/admin/v1/settings/telemetry-exporters", Action: rbac.ActionRetentionWrite, Handler: s.handleUpdateTelemetryExporters},
		{Method: http.MethodDelete, Path: "/admin/v1/settings/telemetry-exporters", Action: rbac.ActionRetentionWrite, Handler: s.handleDeleteTelemetryExporters},
		{Method: http.MethodPost, Path: "/admin/v1/settings/telemetry-exporters/test", Action: rbac.ActionRetentionWrite, Handler: s.handleTestTelemetryExporter},
		{Method: http.MethodGet, Path: "/admin/v1/settings/telemetry-sampling", Action: rbac.ActionOpsRead, Handler: s.handleGetTelemetrySampling},
		{Method: http.MethodPut, Path: "/admin/v1/settings/telemetry-sampling", Action: rbac.ActionRetentionWrite, Handler: s.handleUpdateTelemetrySampling},
		{Method: http.MethodPost, Path: "/admin/v1/ops/cluster-nodes/{nodeId}/maintenance", Action: rbac.ActionOpsWrite, Handler: s.handleSetClusterNodeMaintenance},
		// Group O: TP-IMP-0077 pre-egress guardrails (FEAT-054..057/136).
		{Method: http.MethodGet, Path: "/admin/v1/guardrails/templates", Action: rbac.ActionOpsRead, Handler: s.handleListGuardrailTemplates},
		{Method: http.MethodPost, Path: "/admin/v1/guardrails/test", Action: rbac.ActionOpsRead, Handler: s.handleGuardrailTest},
		{Method: http.MethodPost, Path: "/admin/v1/guardrails/classification/validate", Action: rbac.ActionOpsRead, Handler: s.handleValidateGuardrailClassification},
		{Method: http.MethodGet, Path: "/admin/v1/guardrails/connectors", Action: rbac.ActionOpsRead, Handler: s.handleListGuardrailConnectors},
		{Method: http.MethodPost, Path: "/admin/v1/guardrails/connectors", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleCreateGuardrailConnector},
		{Method: http.MethodPatch, Path: "/admin/v1/guardrails/connectors/{connectorId}", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleUpdateGuardrailConnector},
		{Method: http.MethodDelete, Path: "/admin/v1/guardrails/connectors/{connectorId}", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleDeleteGuardrailConnector},
		{Method: http.MethodPost, Path: "/admin/v1/guardrails/connectors/{connectorId}/probe", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleProbeGuardrailConnector},
		{Method: http.MethodGet, Path: "/admin/v1/security/incidents", Action: rbac.ActionOpsRead, Handler: s.handleListSecurityIncidents},
		// Group P: TP-IMP-0078 cryptographic custody & privacy (FEAT-134/135/137).
		{Method: http.MethodPost, Path: "/admin/v1/debug-capsules/recipient-key", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleRegisterCapsuleRecipientKey},
		{Method: http.MethodPost, Path: "/admin/v1/debug-capsules", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleCaptureDebugCapsule},
		{Method: http.MethodGet, Path: "/admin/v1/debug-capsules", Action: rbac.ActionOpsRead, Handler: s.handleListDebugCapsules},
		{Method: http.MethodPost, Path: "/admin/v1/debug-capsules/{capsuleId}/export", Action: rbac.ActionOpsRead, Handler: s.handleExportDebugCapsule},
		{Method: http.MethodDelete, Path: "/admin/v1/debug-capsules/{capsuleId}", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleShredDebugCapsule},
		{Method: http.MethodPost, Path: "/admin/v1/privacy/subjects/{subjectRef}/erase", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleErasePrivacySubject},
		{Method: http.MethodDelete, Path: "/admin/v1/privacy/subjects/{subjectRef}", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleErasePrivacySubject},
		{Method: http.MethodPost, Path: "/admin/v1/legal-holds", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleCreateLegalHold},
		{Method: http.MethodGet, Path: "/admin/v1/legal-holds", Action: rbac.ActionOpsRead, Handler: s.handleListLegalHolds},
		{Method: http.MethodGet, Path: "/admin/v1/legal-holds/{matterId}", Action: rbac.ActionOpsRead, Handler: s.handleGetLegalHold},
		{Method: http.MethodPost, Path: "/admin/v1/legal-holds/{matterId}/approve", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleApproveLegalHold},
		{Method: http.MethodPatch, Path: "/admin/v1/legal-holds/{matterId}", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleRenewLegalHoldReview},
		{Method: http.MethodPost, Path: "/admin/v1/legal-holds/{matterId}/release", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleInitiateLegalHoldRelease},
		{Method: http.MethodPost, Path: "/admin/v1/legal-holds/{matterId}/release/approve", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleApproveLegalHoldRelease},
		{Method: http.MethodPost, Path: "/admin/v1/legal-holds/{matterId}/archive", Action: rbac.ActionPolicyInstanceWrite, Handler: s.handleArchiveLegalHoldRecord},
		// NOTE: POST /admin/v1/playground/dispatch is intentionally NOT
		// a registered route (see buildHandler intercept comment).
	}

	if err := rbac.ValidateRoutePermissions(s.Routes()); err != nil {
		return nil, err
	}

	s.handler = s.buildHandler()
	return s, nil
}

// Routes returns the complete explicit RBAC permission table backing all registered routes (AUTH-11).
func (s *Server) Routes() []rbac.RoutePermissionSpec {
	out := make([]rbac.RoutePermissionSpec, len(s.routes))
	for i, r := range s.routes {
		out[i] = rbac.RoutePermissionSpec{
			Method: r.Method,
			Path:   r.Path,
			Public: r.Public,
			Action: r.Action,
		}
	}
	return out
}

// ServeHTTP dispatches Control Plane HTTP requests through outer request ID,
// panic recovery, body-cap, credential-plane isolation, and route guards.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) buildHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := resolveOrMintRequestID(r.Header.Get(RequestIDHeader))
		w.Header().Set(RequestIDHeader, reqID)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if s.oidcRequestIsHTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		r = r.WithContext(contextWithRequestID(r.Context(), reqID))

		defer func() {
			if rec := recover(); rec != nil {
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "internal server error", false, nil)
			}
		}()

		// AUTH-07: Data Plane Virtual Keys (vk_tp_*) must NEVER be accepted on /admin/v1/*.
		if hasDataPlaneCredential(r) {
			writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "data plane virtual key is not accepted on control plane endpoints", false, nil)
			return
		}

		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, s.maxBodyBytes)
		}

		// TP-IMP-0056 internal bridge (not a registered route): the
		// frozen-target governance (CONTRACT-COMPAT) forbids adding
		// POST /admin/v1/playground/dispatch to openapi/admin-v1.yaml
		// because the operation is absent from the RC9 frozen target,
		// even though DOM-16 §1.4 mandates the same-origin dispatch
		// for AC-098-02. The bridge therefore intercepts the exact
		// path here, outside s.routes/OpenAPI parity, until the
		// frozen target ratifies the operation. It still requires
		// full Admin authentication + Playground authorization +
		// cookie CSRF inside handlePlaygroundDispatch.
		if r.Method == http.MethodPost && strings.TrimSuffix(r.URL.Path, "/") == "/admin/v1/playground/dispatch" {
			s.handlePlaygroundDispatch(w, r)
			return
		}

		// TP-IMP-0060 frozen-target governance (CONTRACT-COMPAT): the
		// operations below are mandated by DOM-10 (FEAT-061..064) but
		// absent from the RC9 frozen OpenAPI target, so they intercept
		// here outside s.routes/OpenAPI parity like the playground
		// bridge. Admin-session intercepts still run full
		// authentication + authorization + cookie CSRF inside their
		// handlers (s.authenticate); SCIM/STS intercepts authenticate
		// on their own provisioning/workload planes.
		if s.tryFederationIntercept(w, r) {
			return
		}

		matched, allowedMethods := s.matchRoute(r.Method, r.URL.Path, r)
		if matched == nil {
			if len(allowedMethods) > 0 {
				w.Header().Set("Allow", strings.Join(allowedMethods, ", "))
				writeErrorEnvelope(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "method not allowed", false, nil)
				return
			}
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
			return
		}

		matched.Handler(w, r)
	})
}

func (s *Server) matchRoute(method, reqPath string, r *http.Request) (*routeEntry, []string) {
	normPath := strings.TrimSuffix(reqPath, "/")
	if normPath == "" {
		normPath = "/"
	}
	reqSegs := splitPathSegments(normPath)
	var allowed []string

	for i := range s.routes {
		rt := &s.routes[i]
		patSegs := splitPathSegments(rt.Path)
		if len(patSegs) != len(reqSegs) {
			continue
		}
		matched := true
		var params []struct{ key, val string }
		for j := range patSegs {
			p := patSegs[j]
			if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") && len(p) > 2 {
				val := reqSegs[j]
				if strings.TrimSpace(val) == "" {
					matched = false
					break
				}
				params = append(params, struct{ key, val string }{key: p[1 : len(p)-1], val: val})
				continue
			}
			if p != reqSegs[j] {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		allowed = append(allowed, rt.Method)
		if rt.Method == method {
			for _, kv := range params {
				r.SetPathValue(kv.key, kv.val)
			}
			return rt, nil
		}
	}
	return nil, allowed
}

func splitPathSegments(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

type reqIDCtxKey struct{}

func contextWithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, reqIDCtxKey{}, id)
}

func requestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(reqIDCtxKey{}).(string); ok && v != "" {
		return v
	}
	return ""
}

func resolveOrMintRequestID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && len(trimmed) <= 40 && isSafeTokenChars(trimmed) {
		return trimmed
	}
	if id, err := idgen.New(idgen.PrefixAudit); err == nil {
		return "req_" + id[len(idgen.PrefixAudit)+1:]
	}
	return "req_fallback"
}

func isSafeTokenChars(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

func hasDataPlaneCredential(r *http.Request) bool {
	for _, hdr := range []string{"X-Tanpopo-Virtual-Key", "x-api-key", "x-goog-api-key"} {
		for _, val := range r.Header.Values(hdr) {
			if strings.HasPrefix(strings.TrimSpace(val), "vk_tp_") {
				return true
			}
		}
	}
	for _, rawAuth := range r.Header.Values("Authorization") {
		authz := strings.TrimSpace(rawAuth)
		if strings.HasPrefix(authz, "vk_tp_") {
			return true
		}
		if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
			token := strings.TrimSpace(authz[7:])
			if strings.HasPrefix(token, "vk_tp_") {
				return true
			}
		}
	}
	return false
}

// CanonicalError matches components.schemas.CanonicalError in openapi/admin-v1.yaml.
type CanonicalError struct {
	Code            string `json:"code"`
	Type            string `json:"type"`
	Message         string `json:"message"`
	RequestID       string `json:"request_id"`
	Retryable       bool   `json:"retryable"`
	CurrentResource any    `json:"current_resource,omitempty"`
}

// CanonicalErrorEnvelope wraps CanonicalError matching components.schemas.CanonicalErrorEnvelope.
type CanonicalErrorEnvelope struct {
	Error CanonicalError `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		http.Error(w, `{"error":{"code":"internal_error","type":"upstream_error","message":"encode error","retryable":false}}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeErrorEnvelope(w http.ResponseWriter, r *http.Request, status int, code, errType, message string, retryable bool, currentResource any) {
	reqID := requestIDFromContext(r.Context())
	if reqID == "" {
		reqID = resolveOrMintRequestID(r.Header.Get(RequestIDHeader))
		w.Header().Set(RequestIDHeader, reqID)
	}
	loc := i18n.ResolveAcceptLanguage(r.Header.Get("Accept-Language"))
	w.Header().Set("Content-Language", string(loc))
	w.Header().Add("Vary", "Accept-Language")
	localizedMessage := i18n.AdminErrorMessage(loc, code, message)
	writeJSON(w, status, CanonicalErrorEnvelope{
		Error: CanonicalError{
			Code:            code,
			Type:            errType,
			Message:         localizedMessage,
			RequestID:       reqID,
			Retryable:       retryable,
			CurrentResource: currentResource,
		},
	})
}

// SA Medium-1: failed bearer attempts are throttled per client IP so
// the static Admin service token cannot be brute-forced online.
const (
	bearerMaxFailures   = 10
	bearerFailureWindow = time.Minute
)

type bearerFailBucket struct {
	count     int
	resetAtMs int64
}

func bearerClientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) bearerThrottled(r *http.Request) bool {
	s.bearerFailMu.Lock()
	defer s.bearerFailMu.Unlock()
	if s.bearerFailures == nil {
		return false
	}
	win, ok := s.bearerFailures[bearerClientIP(r)]
	if !ok {
		return false
	}
	if s.nowMs() >= win.resetAtMs {
		delete(s.bearerFailures, bearerClientIP(r))
		return false
	}
	return win.count >= bearerMaxFailures
}

func (s *Server) recordBearerFailure(r *http.Request) {
	s.bearerFailMu.Lock()
	defer s.bearerFailMu.Unlock()
	if s.bearerFailures == nil {
		s.bearerFailures = map[string]*bearerFailBucket{}
	}
	if len(s.bearerFailures) > 10000 {
		s.bearerFailures = map[string]*bearerFailBucket{}
	}
	now := s.nowMs()
	key := bearerClientIP(r)
	win, ok := s.bearerFailures[key]
	if !ok || now >= win.resetAtMs {
		win = &bearerFailBucket{resetAtMs: now + bearerFailureWindow.Milliseconds()}
		s.bearerFailures[key] = win
	}
	win.count++
}

func (s *Server) clearBearerFailures(r *http.Request) {
	s.bearerFailMu.Lock()
	defer s.bearerFailMu.Unlock()
	if s.bearerFailures != nil {
		delete(s.bearerFailures, bearerClientIP(r))
	}
}

type authSessionContext struct {
	Actor       *rbac.Actor
	Email       string
	ExpiresAtMs int64
	CSRFToken   string
	OrgID       string
	IsOperator  bool
	// FEAT-060 session projections (empty/false for bearer token actors).
	SessionID       string
	MFAVerified     bool
	MFAVerifiedAtMs *int64
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (*authSessionContext, bool) {
	if hasDataPlaneCredential(r) {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "data plane virtual key is not accepted on control plane endpoints", false, nil)
		return nil, false
	}
	if len(r.Header.Values("Authorization")) > 1 {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "unauthenticated", "authentication_error", "multiple Authorization headers are not permitted", false, nil)
		return nil, false
	}

	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		rawToken := strings.TrimSpace(authz[7:])
		if rawToken == "" || s.tokenVerifier == nil {
			writeErrorEnvelope(w, r, http.StatusUnauthorized, "unauthenticated", "authentication_error", "invalid or unsupported bearer token", false, nil)
			return nil, false
		}
		if s.bearerThrottled(r) {
			writeErrorEnvelope(w, r, http.StatusTooManyRequests, "rate_limit_exceeded", "rate_limit_error", "too many failed bearer authentication attempts", true, nil)
			return nil, false
		}
		// Trusted-proxy-aware client IP so token CIDR fences bind the real
		// client behind a load balancer (throttle buckets stay peer-keyed).
		actor, meta, err := s.tokenVerifier(auth.WithClientIP(r.Context(), s.extractClientIP(r)), rawToken)
		if err != nil || actor == nil {
			s.recordBearerFailure(r)
			s.writeAuthError(w, r, err)
			return nil, false
		}
		s.clearBearerFailures(r)
		email := "service-account"
		expMs := s.nowMs() + int64(time.Hour/time.Millisecond)
		if meta != nil {
			if strings.TrimSpace(meta.Email) != "" {
				email = meta.Email
			}
			if meta.ExpiresAtMs > 0 {
				expMs = meta.ExpiresAtMs
			}
		}
		return s.buildSessionContext(actor, email, "", expMs), true
	}

	actor, sess, err := s.auth.AuthenticateAdminHTTPRequest(r)
	if err != nil {
		s.writeAuthError(w, r, err)
		return nil, false
	}
	return s.buildSessionContextForSession(actor, sess), true
}

func (s *Server) buildSessionContext(actor *rbac.Actor, email, csrf string, expiresAtMs int64) *authSessionContext {
	orgID, _ := rbac.ResolveSessionOrgID(actor, "")
	return &authSessionContext{
		Actor:       actor,
		Email:       email,
		ExpiresAtMs: expiresAtMs,
		CSRFToken:   csrf,
		OrgID:       orgID,
		IsOperator:  actorHasOperator(actor),
	}
}

// buildSessionContextForSession projects the full FEAT-060 session state
// (session id, MFA step-up freshness) onto the request context.
func (s *Server) buildSessionContextForSession(actor *rbac.Actor, sess *auth.SessionInfo) *authSessionContext {
	if sess == nil {
		return s.buildSessionContext(actor, "", "", 0)
	}
	sc := s.buildSessionContext(actor, sess.Email, sess.CSRFToken, sess.ExpiresAtMs)
	sc.SessionID = sess.SessionID
	sc.MFAVerified = sess.MFAVerified
	sc.MFAVerifiedAtMs = sess.MFAVerifiedAtMs
	return sc
}

func actorHasOperator(actor *rbac.Actor) bool {
	if actor == nil {
		return false
	}
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeInstance && b.RoleName == rbac.RoleOperator && b.OrgID == nil {
			return true
		}
	}
	return false
}

func actorHasOrgScopeBinding(actor *rbac.Actor, orgID string) bool {
	if actorHasOperator(actor) {
		return true
	}
	if actor == nil || orgID == "" {
		return false
	}
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeOrg && b.OrgID != nil && *b.OrgID == orgID {
			return true
		}
	}
	return false
}

func actorIsOrgOwnerOrOperator(actor *rbac.Actor, orgID string) bool {
	if actorHasOperator(actor) {
		return true
	}
	if actor == nil || orgID == "" {
		return false
	}
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeOrg && b.OrgID != nil && *b.OrgID == orgID && b.RoleName == rbac.RoleOrgOwner {
			return true
		}
	}
	return false
}

func requestedTargetOrgID(r *http.Request) string {
	if r == nil {
		return ""
	}
	if hOrg := strings.TrimSpace(r.Header.Get("X-Tanpopo-Org-ID")); hOrg != "" {
		return hOrg
	}
	return strings.TrimSpace(r.URL.Query().Get("org_id"))
}

func actorHasAnyBindingInOrg(actor *rbac.Actor, orgID string) bool {
	if actorHasOperator(actor) {
		return true
	}
	if actor == nil || orgID == "" {
		return false
	}
	for _, b := range actor.Bindings {
		if b.RoleName == rbac.RoleOperator {
			continue
		}
		if (b.ScopeType == rbac.ScopeOrg || b.ScopeType == rbac.ScopeProject) && b.OrgID != nil && *b.OrgID == orgID {
			return true
		}
	}
	return false
}

func collectReadableActorOrgIDs(actor *rbac.Actor, primaryOrgID string) []string {
	seen := make(map[string]struct{})
	var out []string
	addIfPermitted := func(orgID string) {
		orgID = strings.TrimSpace(orgID)
		if orgID == "" {
			return
		}
		if _, exists := seen[orgID]; exists {
			return
		}
		if err := rbac.Authorize(actor, rbac.ActionOrgRead, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}); err == nil {
			seen[orgID] = struct{}{}
			out = append(out, orgID)
		}
	}
	if primaryOrgID != "" {
		addIfPermitted(primaryOrgID)
	}
	if actor != nil {
		for _, b := range actor.Bindings {
			if b.RoleName == rbac.RoleOperator {
				continue
			}
			if b.OrgID != nil {
				addIfPermitted(*b.OrgID)
			}
		}
	}
	return out
}

func (s *Server) resolveTargetOrgID(w http.ResponseWriter, r *http.Request, sc *authSessionContext) (string, bool) {
	orgID := sc.OrgID
	if reqOrg := requestedTargetOrgID(r); reqOrg != "" {
		if !sc.IsOperator && !actorHasAnyBindingInOrg(sc.Actor, reqOrg) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "the requested resource was not found", false, nil)
			return "", false
		}
		if s.multiOrgDisabled && sc.OrgID != "" && reqOrg != sc.OrgID {
			writeErrorEnvelope(w, r, http.StatusForbidden, "multi_org_disabled", "permission_error", "multi-organization switching is disabled on this cluster", false, nil)
			return "", false
		}
		orgID = reqOrg
	}
	if orgID == "" {
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "organization scope required", false, nil)
		return "", false
	}
	return orgID, true
}

func actorProjectIDs(actor *rbac.Actor, orgID string) []string {
	if actor == nil || orgID == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeProject && b.OrgID != nil && *b.OrgID == orgID && b.ScopeID != "" {
			if _, ok := seen[b.ScopeID]; !ok {
				seen[b.ScopeID] = struct{}{}
				out = append(out, b.ScopeID)
			}
		}
	}
	return out
}

func (s *Server) writeAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentialPlane), errors.Is(err, rbac.ErrInvalidCredentialPlane):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "credential belongs to wrong plane", false, nil)
	case errors.Is(err, auth.ErrCSRFValidationFailed):
		writeErrorEnvelope(w, r, http.StatusForbidden, "csrf_validation_failed", "permission_error", "CSRF token or origin validation failed", false, nil)
	case errors.Is(err, auth.ErrPrincipalInactive):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "principal_inactive", "authentication_error", "administrator principal is suspended or disabled", false, nil)
	case errors.Is(err, auth.ErrPasswordRotationRequired):
		writeErrorEnvelope(w, r, http.StatusForbidden, "password_rotation_required", "permission_error", "password rotation is required before general API use", false, nil)
	case errors.Is(err, auth.ErrMFAEnrollmentRequired):
		writeErrorEnvelope(w, r, http.StatusForbidden, "mfa_enrollment_required", "permission_error", "MFA enrollment is required before general API use", false, nil)
	case errors.Is(err, auth.ErrMFAStepUpRequired):
		writeErrorEnvelope(w, r, http.StatusForbidden, "mfa_step_up_required", "permission_error", "fresh MFA step-up proof is required", false, nil)
	case errors.Is(err, rbac.ErrPermissionDenied):
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "insufficient role permission", false, nil)
	case errors.Is(err, rbac.ErrResourceNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "unauthenticated", "authentication_error", "authentication required", false, nil)
	}
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request, sc *authSessionContext, action rbac.Action, target rbac.TargetScope) bool {
	err := rbac.Authorize(sc.Actor, action, target)
	if err == nil {
		return true
	}
	switch {
	case errors.Is(err, rbac.ErrInvalidCredentialPlane):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "invalid credential plane", false, nil)
	case errors.Is(err, rbac.ErrUnauthenticated):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "unauthenticated", "authentication_error", "authentication required", false, nil)
	case errors.Is(err, rbac.ErrResourceNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "insufficient role permission", false, nil)
	}
	return false
}

func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" {
		writeErrorEnvelope(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "invalid_request_error", "Content-Type header must be application/json", false, nil)
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeErrorEnvelope(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "invalid_request_error", "Content-Type must be application/json", false, nil)
		return false
	}
	return true
}

// decodeJSONAndCheckOrgSpoofing decodes the request body into dst while enforcing
// AUTH-13 anti-spoofing: if top-level JSON contains "org_id" differing from the
// caller's authenticated organization, immediately fail with 403 and emit a security audit event.
func (s *Server) decodeJSONAndCheckOrgSpoofing(w http.ResponseWriter, r *http.Request, sc *authSessionContext, dst any) bool {
	if !requireJSONContentType(w, r) {
		return false
	}
	if r.Body == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request body is required", false, nil)
		return false
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErrorEnvelope(w, r, http.StatusRequestEntityTooLarge, "request_body_too_large", "invalid_request_error", "request body exceeds maximum allowed size", false, nil)
			return false
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading request body", false, nil)
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request body cannot be empty", false, nil)
		return false
	}

	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &topLevel); err != nil || topLevel == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_json", "invalid_request_error", "request body must be a JSON object", false, nil)
		return false
	}

	if sc != nil {
		var matchedKeys []string
		for k := range topLevel {
			if strings.EqualFold(k, "org_id") {
				matchedKeys = append(matchedKeys, k)
			}
		}
		if len(matchedKeys) > 1 {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "duplicate org_id fields in request payload", false, nil)
			return false
		}
		if len(matchedKeys) == 1 {
			rawOrg := topLevel[matchedKeys[0]]
			if !bytes.Equal(bytes.TrimSpace(rawOrg), []byte("null")) {
				var bodyOrg string
				if err := json.Unmarshal(rawOrg, &bodyOrg); err != nil {
					writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "org_id must be a string", false, nil)
					return false
				}
				bodyOrg = strings.TrimSpace(bodyOrg)
				expectedOrg := sc.OrgID
				if reqOrg := requestedTargetOrgID(r); reqOrg != "" && (sc.IsOperator || actorHasAnyBindingInOrg(sc.Actor, reqOrg)) && (!s.multiOrgDisabled || sc.OrgID == "" || reqOrg == sc.OrgID) {
					expectedOrg = reqOrg
				}
				if bodyOrg != "" && (!sc.IsOperator || expectedOrg != "") && bodyOrg != expectedOrg {
					s.emitSecurityAudit(r.Context(), sc, "security.org_id_spoofing_blocked", map[string]any{
						"spoofed_org_id": bodyOrg,
						"session_org_id": expectedOrg,
						"path":           r.URL.Path,
					})
					writeErrorEnvelope(w, r, http.StatusForbidden, "org_id_spoofing_forbidden", "permission_error", "request body org_id cannot override authenticated session organization", false, nil)
					return false
				}
			}
		}
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_json", "invalid_request_error", "malformed JSON request payload", false, nil)
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_json", "invalid_request_error", "trailing data after JSON object is forbidden", false, nil)
		return false
	}
	return true
}

func decodePublicJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !requireJSONContentType(w, r) {
		return false
	}
	if r.Body == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request body is required", false, nil)
		return false
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErrorEnvelope(w, r, http.StatusRequestEntityTooLarge, "request_body_too_large", "invalid_request_error", "request body exceeds maximum allowed size", false, nil)
			return false
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading request body", false, nil)
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "request body cannot be empty", false, nil)
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_json", "invalid_request_error", "request body must be a JSON object", false, nil)
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_json", "invalid_request_error", "malformed JSON request payload", false, nil)
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_json", "invalid_request_error", "trailing data after JSON object is forbidden", false, nil)
		return false
	}
	return true
}

func (s *Server) emitSecurityAudit(ctx context.Context, sc *authSessionContext, eventType string, meta map[string]any) {
	if s.audit == nil {
		return
	}
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return
	}
	var orgPtr *string
	actorKind := "SYSTEM"
	actorID := "admin_http"
	if sc != nil {
		if sc.OrgID != "" {
			v := sc.OrgID
			orgPtr = &v
		}
		if sc.Actor != nil && sc.Actor.PrincipalID != "" {
			actorKind = "PRINCIPAL"
			actorID = sc.Actor.PrincipalID
		}
	}
	rawMeta, _ := json.Marshal(meta)
	_ = s.audit.Append(ctx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  s.nowMs(),
		OrgID:        orgPtr,
		ActorKind:    actorKind,
		ActorID:      actorID,
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    eventType,
		TargetType:   "control_plane",
		TargetID:     actorID,
		RequestID:    ptrOrNil(requestIDFromContext(ctx)),
		MetadataJSON: string(rawMeta),
	})
}

func ptrOrNil(v string) *string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	c := v
	return &c
}

func formatTimeRFC3339Ms(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func validateEndpointSSRF(ctx context.Context, rawURL string, allowPrivateIP bool, resolver egress.HostResolver, blockedPorts map[int]bool) error {
	return egress.ValidateStaticEndpointURL(ctx, rawURL, allowPrivateIP, resolver, blockedPorts)
}

type adminDBQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Server) rebind(query string) string {
	return port.Rebind(s.dialect, query)
}

func (s *Server) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) withOrgReadTx(ctx context.Context, orgID string, fn func(q adminDBQuerier) error) error {
	if s.dialect != port.DialectPostgres {
		return fn(s.db)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	return fn(tx)
}

func (s *Server) withOperatorTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) withOperatorReadTx(ctx context.Context, fn func(q adminDBQuerier) error) error {
	if s.dialect != port.DialectPostgres {
		return fn(s.db)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return err
	}
	return fn(tx)
}

func (s *Server) appendChangelogTx(ctx context.Context, tx *sql.Tx, orgID, entityKind, entityID, mutationType string, emergency bool, nowMs int64) (int64, error) {
	return port.AppendConfigChangelogTx(ctx, tx, s.dialect, orgID, entityKind, entityID, mutationType, emergency, nowMs)
}

func (s *Server) publishChange(ctx context.Context, ev snapshot.ChangeEvent) {
	if s != nil && s.onConfigChange != nil {
		s.onConfigChange(ctx, ev)
	}
}

func (s *Server) requireActiveOrg(w http.ResponseWriter, r *http.Request, orgID string) bool {
	var status string
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`SELECT status FROM organizations WHERE id = ?`), orgID).Scan(&status)
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
		return false
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying organization status", true, nil)
		return false
	}
	if status != port.OrgStatusActive {
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_deleting", "conflict_error", "organization is not active", false, nil)
		return false
	}
	return true
}

func (s *Server) requireActiveOrgAndProject(w http.ResponseWriter, r *http.Request, orgID, projectID string) bool {
	if strings.TrimSpace(projectID) == "" {
		return s.requireActiveOrg(w, r, orgID)
	}
	var orgStatus, projStatus string
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`
			SELECT o.status, p.status
			FROM projects p
			JOIN organizations o ON o.id = p.org_id
			WHERE p.org_id = ? AND p.id = ?`),
			orgID, projectID,
		).Scan(&orgStatus, &projStatus)
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "project not found", false, nil)
		return false
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed verifying project status", true, nil)
		return false
	}
	if orgStatus != port.OrgStatusActive || projStatus != port.ProjectStatusActive {
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_deleting", "conflict_error", "organization or project is not active", false, nil)
		return false
	}
	return true
}

func parseTrustedProxyCIDRs(raw []string) ([]netip.Prefix, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if pfx, err := netip.ParsePrefix(entry); err == nil {
			out = append(out, pfx.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(entry); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		return nil, fmt.Errorf("invalid trusted proxy CIDR/IP %q", entry)
	}
	return out, nil
}

func (s *Server) isTrustedProxy(remoteAddr string) bool {
	if s == nil || len(s.trustedProxyCIDRs) == 0 {
		return false
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := netSplitHostPortSafe(host); err == nil && h != "" {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pfx := range s.trustedProxyCIDRs {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func netSplitHostPortSafe(hostPort string) (string, string, error) {
	if idx := strings.LastIndex(hostPort, ":"); idx > 0 {
		if strings.HasPrefix(hostPort, "[") {
			if closeIdx := strings.Index(hostPort, "]"); closeIdx > 0 && idx > closeIdx {
				return hostPort[1:closeIdx], hostPort[idx+1:], nil
			}
			return "", "", fmt.Errorf("invalid bracketed addr")
		}
		if strings.Count(hostPort, ":") == 1 {
			return hostPort[:idx], hostPort[idx+1:], nil
		}
	}
	return "", "", fmt.Errorf("no port")
}
