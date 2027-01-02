// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package snapshot maintains an immutable, lock-free Copy-on-Write ConfigSnapshot
// backed by atomic.Pointer[ConfigSnapshot] and an ActiveStreamRegistry for
// sub-second emergency revocation enforcement (ADR-0006 / TP-IMP-0009).
package snapshot

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Default staleness and polling bounds per ADR-0006.
const (
	DefaultPollInterval   = 250 * time.Millisecond
	DefaultMaxStaleMs     = int64(10_000)
	maxRawKeyStackBytes   = 256
	watcherRefreshTimeout = 10 * time.Second
)

// Canonical Virtual Key states matching SM-05 and SQLite/PostgreSQL CHECK constraints.
const (
	KeyStateCreatedActive          = "CREATED_ACTIVE"
	KeyStateRotatingDualValid      = "ROTATING_DUAL_VALID"
	KeyStateQuotaPaused            = "QUOTA_PAUSED"
	KeyStateSuspended              = "SUSPENDED"
	KeyStateRevoked                = "REVOKED"
	KeyStateExpired                = "EXPIRED"
	KeyStatePurgedMetadataRetained = "PURGED_METADATA_RETAINED"
)

// Hot-path Virtual Key authentication error sentinels mapped to canonical HTTP codes.
var (
	ErrSnapshotNotLoaded      = errors.New("snapshot: configuration snapshot not yet initialized")
	ErrSnapshotStale          = errors.New("snapshot: configuration snapshot is stale")
	ErrSnapshotWatcherStopped = errors.New("snapshot: configuration snapshot watcher stopped")
	ErrKeyNotFound            = errors.New("snapshot: invalid virtual key")
	ErrKeyRevoked             = errors.New("snapshot: virtual_key_revoked")
	ErrKeyExpired             = errors.New("snapshot: virtual_key_expired")
	ErrKeySuspended           = errors.New("snapshot: virtual_key_suspended")
	ErrKeyQuotaPaused         = errors.New("snapshot: virtual_key_quota_paused")
	ErrEnvironmentScopeDenied = errors.New("snapshot: environment_scope_denied")
	ErrTenantSuspended        = errors.New("snapshot: tenant_or_project_inactive")
)

// ScopeKey uniquely identifies an (OrgID, ProjectID, EnvID) execution tuple.
type ScopeKey struct {
	OrgID     string
	ProjectID string
	EnvID     string
}

// VirtualKeyView is an immutable, hash-only Data Plane view of a Virtual Key.
// It contains zero plaintext key material.
type VirtualKeyView struct {
	ID                              string
	OrgID                           string
	ProjectID                       string
	EnvID                           string
	OwnerPrincipalID                *string
	ActiveKeyRecipientPrincipalID   *string
	PreviousKeyRecipientPrincipalID *string
	Name                            string
	KeyPrefix                       string
	LastFour                        string
	ActiveKeyHash                   [32]byte
	PreviousKeyHash                 [32]byte
	HasPreviousKeyHash              bool
	GraceExpiresAtMs                *int64
	State                           string
	AllowedPlanes                   string
	AllowedModels                   []string
	AllowedRoutes                   []string
	AllowedMCPTools                 []string
	CIDRAllowlist                   []string
	RPMLimit                        *int64
	TPMLimit                        *int64
	MaxConcurrentStreams            int64
	IsEphemeralPlayground           bool
	ExpiresAtMs                     *int64
	RevokedAtMs                     *int64
	RevocationMode                  *string
	Version                         int64
}

// CIDRAllows reports whether clientIP is permitted by the key's CIDR
// allowlist (FEAT-067; empty allowlist = unrestricted). Untrusted
// X-Forwarded-For is never consulted by callers: the IP is the TCP peer.
func (v *VirtualKeyView) CIDRAllows(clientIP string) bool {
	if v == nil || len(v.CIDRAllowlist) == 0 {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return false
	}
	for _, c := range v.CIDRAllowlist {
		_, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			continue
		}
		if ipnet.Contains(ip) {
			return true
		}
		if ip4 := ip.To4(); ip4 != nil && ipnet.Contains(ip4) {
			return true
		}
	}
	return false
}

// ClientIPFromRequest extracts the TCP peer IP (host part of RemoteAddr).
// Forwarded headers are deliberately ignored here: CIDR enforcement must
// not trust spoofable X-Forwarded-For from untrusted proxies (FEAT-067).
func ClientIPFromRequest(remoteAddr string) string {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil && h != "" {
		return h
	}
	return host
}

// EffectiveConfig captures immutable read-only tenant/project/environment settings
// hydrated into a ConfigSnapshot for lock-free hot-path evaluation.
type EffectiveConfig struct {
	OrgID                   string
	OrgSlug                 string
	OrgStatus               string
	DefaultDataRegion       *string
	MinPluginTrust          string
	RequireFourEyesApproval bool
	ProjectID               string
	ProjectSlug             string
	ProjectStatus           string
	EnforcedRegion          *string
	EnvID                   string
	EnvSlug                 string
	RequireTestedCaps       bool
}

// IsOperational reports whether the Organization and Project are ACTIVE for inference.
func (e *EffectiveConfig) IsOperational() bool {
	if e == nil {
		return false
	}
	return e.OrgStatus == port.OrgStatusActive && e.ProjectStatus == port.ProjectStatusActive
}

// ConfigSnapshot is an immutable point-in-time read-only view of all active
// Virtual Keys and tenant EffectiveConfig entries.
type ConfigSnapshot struct {
	Epoch            int64
	LoadedAtMs       int64
	byActiveHash     map[[32]byte]*VirtualKeyView
	byPrevHash       map[[32]byte]*VirtualKeyView
	byKeyID          map[string]*VirtualKeyView
	effectiveConfigs map[ScopeKey]*EffectiveConfig
	providers        *ProviderCatalogView
	policies         *PolicyCatalogView
	routes           *RouteCatalogView
	classifications  *classificationCatalogView
}

// KeyMatchResult returns the resolved immutable VirtualKeyView and whether authentication
// matched the previous grace-window key digest.
type KeyMatchResult struct {
	Key             *VirtualKeyView
	Config          *EffectiveConfig
	MatchedPrevious bool
}

// HashRawVirtualKey computes the canonical 32-byte SHA-256 digest of a raw Virtual Key
// using a fixed stack buffer so short keys incur 0 heap allocations.
func HashRawVirtualKey(rawKey string) ([32]byte, bool) {
	if len(rawKey) == 0 || len(rawKey) > maxRawKeyStackBytes {
		if len(rawKey) == 0 {
			return [32]byte{}, false
		}
		return sha256.Sum256([]byte(rawKey)), true
	}
	var stackBuf [maxRawKeyStackBytes]byte
	n := copy(stackBuf[:], rawKey)
	sum := sha256.Sum256(stackBuf[:n])
	clear(stackBuf[:n])
	return sum, true
}

// LookupVirtualKeyDigest performs an O(1), zero-allocation lookup of a SHA-256 Virtual Key digest.
func (s *ConfigSnapshot) LookupVirtualKeyDigest(digest [32]byte) (*VirtualKeyView, bool, bool) {
	if s == nil {
		return nil, false, false
	}
	if v, ok := s.byActiveHash[digest]; ok {
		if subtle.ConstantTimeCompare(v.ActiveKeyHash[:], digest[:]) == 1 {
			return v, false, true
		}
	}
	if v, ok := s.byPrevHash[digest]; ok {
		if v.HasPreviousKeyHash && subtle.ConstantTimeCompare(v.PreviousKeyHash[:], digest[:]) == 1 {
			return v, true, true
		}
	}
	return nil, false, false
}

// LookupVirtualKey hashes rawKey on the stack and looks up the immutable VirtualKeyView with 0 allocs/op.
func (s *ConfigSnapshot) LookupVirtualKey(rawKey string) (*VirtualKeyView, bool, bool) {
	if s == nil || rawKey == "" {
		return nil, false, false
	}
	digest, ok := HashRawVirtualKey(rawKey)
	if !ok {
		return nil, false, false
	}
	return s.LookupVirtualKeyDigest(digest)
}

// LookupEffectiveConfig performs an O(1), zero-allocation lookup by (orgID, projectID, envID).
func (s *ConfigSnapshot) LookupEffectiveConfig(orgID, projectID, envID string) (*EffectiveConfig, bool) {
	if s == nil {
		return nil, false
	}
	cfg, ok := s.effectiveConfigs[ScopeKey{
		OrgID:     orgID,
		ProjectID: projectID,
		EnvID:     envID,
	}]
	return cfg, ok
}

// LookupVirtualKeyByID returns a key's snapshot view by keyID in O(1).
func (s *ConfigSnapshot) LookupVirtualKeyByID(keyID string) (*VirtualKeyView, bool) {
	if s == nil || keyID == "" {
		return nil, false
	}
	v, ok := s.byKeyID[keyID]
	return v, ok
}

// AuthenticateKey validates rawKey against SM-05 lifecycle rules, grace expiry,
// key TTL expiration, tenant operational status, and optional targetEnvID scope.
func (s *ConfigSnapshot) AuthenticateKey(rawKey, targetEnvID string, nowMs int64) (KeyMatchResult, error) {
	if s == nil {
		return KeyMatchResult{}, ErrSnapshotNotLoaded
	}
	view, matchedPrev, ok := s.LookupVirtualKey(rawKey)
	if !ok {
		return KeyMatchResult{}, ErrKeyNotFound
	}
	return s.evaluateView(view, matchedPrev, targetEnvID, nowMs)
}

// AuthenticateDigest validates a precomputed SHA-256 digest against SM-05 rules.
func (s *ConfigSnapshot) AuthenticateDigest(digest [32]byte, targetEnvID string, nowMs int64) (KeyMatchResult, error) {
	if s == nil {
		return KeyMatchResult{}, ErrSnapshotNotLoaded
	}
	view, matchedPrev, ok := s.LookupVirtualKeyDigest(digest)
	if !ok {
		return KeyMatchResult{}, ErrKeyNotFound
	}
	return s.evaluateView(view, matchedPrev, targetEnvID, nowMs)
}

func (s *ConfigSnapshot) evaluateView(view *VirtualKeyView, matchedPrev bool, targetEnvID string, nowMs int64) (KeyMatchResult, error) {
	switch view.State {
	case KeyStateRevoked, KeyStatePurgedMetadataRetained:
		return KeyMatchResult{}, ErrKeyRevoked
	case KeyStateExpired:
		return KeyMatchResult{}, ErrKeyExpired
	}

	if view.ExpiresAtMs != nil && nowMs >= *view.ExpiresAtMs {
		return KeyMatchResult{}, ErrKeyExpired
	}

	switch view.State {
	case KeyStateSuspended:
		return KeyMatchResult{}, ErrKeySuspended
	case KeyStateQuotaPaused:
		return KeyMatchResult{}, ErrKeyQuotaPaused
	case KeyStateCreatedActive:
		if matchedPrev {
			return KeyMatchResult{}, ErrKeyExpired
		}
	case KeyStateRotatingDualValid:
		if matchedPrev {
			if view.GraceExpiresAtMs == nil || nowMs >= *view.GraceExpiresAtMs {
				return KeyMatchResult{}, ErrKeyExpired
			}
		}
	default:
		return KeyMatchResult{}, ErrKeyRevoked
	}

	cfg, cfgOK := s.LookupEffectiveConfig(view.OrgID, view.ProjectID, view.EnvID)
	if !cfgOK || !cfg.IsOperational() {
		return KeyMatchResult{}, ErrTenantSuspended
	}

	if targetEnvID != "" && view.EnvID != targetEnvID {
		return KeyMatchResult{}, ErrEnvironmentScopeDenied
	}

	return KeyMatchResult{
		Key:             view,
		Config:          cfg,
		MatchedPrevious: matchedPrev,
	}, nil
}

// ActiveStreamRegistry tracks in-flight SSE/request cancellation handles keyed by
// virtual_key_id so emergency revocation or org/project erasure aborts active streams immediately.
type ActiveStreamRegistry struct {
	mu      sync.Mutex
	nextID  uint64
	streams map[string]map[uint64]streamHandle
}

type streamHandle struct {
	orgID           string
	projectID       string
	connectionID    string
	pluginInstallID string
	cancel          context.CancelFunc
}

// NewActiveStreamRegistry constructs an empty ActiveStreamRegistry.
func NewActiveStreamRegistry() *ActiveStreamRegistry {
	return &ActiveStreamRegistry{
		streams: make(map[string]map[uint64]streamHandle),
	}
}

// Register binds a stream cancellation function to (keyID, orgID, projectID) and returns its handle ID.
func (r *ActiveStreamRegistry) Register(orgID, projectID, keyID string, cancel context.CancelFunc) uint64 {
	if r == nil || keyID == "" || cancel == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	id := r.nextID
	byStream := r.streams[keyID]
	if byStream == nil {
		byStream = make(map[uint64]streamHandle)
		r.streams[keyID] = byStream
	}
	byStream[id] = streamHandle{
		orgID:     orgID,
		projectID: projectID,
		cancel:    cancel,
	}
	return id
}

// BindTarget attaches the active connectionID and extension installationID to an existing stream handle.
func (r *ActiveStreamRegistry) BindTarget(keyID string, handleID uint64, connectionID, pluginInstallID string) {
	if r == nil || keyID == "" || handleID == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if byStream := r.streams[keyID]; byStream != nil {
		if h, ok := byStream[handleID]; ok {
			h.connectionID = connectionID
			h.pluginInstallID = pluginInstallID
			byStream[handleID] = h
		}
	}
}

// Unregister removes a finished stream handle cleanly without leaking memory.
func (r *ActiveStreamRegistry) Unregister(keyID string, handleID uint64) {
	if r == nil || keyID == "" || handleID == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	byStream := r.streams[keyID]
	if byStream == nil {
		return
	}
	delete(byStream, handleID)
	if len(byStream) == 0 {
		delete(r.streams, keyID)
	}
}

// AbortKey cancels all registered active streams for keyID and returns the aborted count.
func (r *ActiveStreamRegistry) AbortKey(keyID string) int {
	if r == nil || keyID == "" {
		return 0
	}
	r.mu.Lock()
	byStream := r.streams[keyID]
	if len(byStream) == 0 {
		r.mu.Unlock()
		return 0
	}
	cancels := make([]context.CancelFunc, 0, len(byStream))
	for _, h := range byStream {
		cancels = append(cancels, h.cancel)
	}
	delete(r.streams, keyID)
	r.mu.Unlock()

	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// AbortScope cancels all registered active streams matching orgID (and optional projectID).
func (r *ActiveStreamRegistry) AbortScope(orgID, projectID string) int {
	if r == nil || orgID == "" {
		return 0
	}
	r.mu.Lock()
	var cancels []context.CancelFunc
	for keyID, byStream := range r.streams {
		for handleID, h := range byStream {
			if h.orgID == orgID && (projectID == "" || h.projectID == projectID) {
				cancels = append(cancels, h.cancel)
				delete(byStream, handleID)
			}
		}
		if len(byStream) == 0 {
			delete(r.streams, keyID)
		}
	}
	r.mu.Unlock()

	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// AbortConnection cancels all registered active streams bound to connectionID and returns the aborted count.
func (r *ActiveStreamRegistry) AbortConnection(connectionID string) int {
	if r == nil || connectionID == "" {
		return 0
	}
	r.mu.Lock()
	var cancels []context.CancelFunc
	for keyID, byStream := range r.streams {
		for handleID, h := range byStream {
			if h.connectionID == connectionID {
				cancels = append(cancels, h.cancel)
				delete(byStream, handleID)
			}
		}
		if len(byStream) == 0 {
			delete(r.streams, keyID)
		}
	}
	r.mu.Unlock()

	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// AbortExtension cancels all registered active streams bound to pluginInstallID and returns the aborted count.
func (r *ActiveStreamRegistry) AbortExtension(pluginInstallID string) int {
	if r == nil || pluginInstallID == "" {
		return 0
	}
	r.mu.Lock()
	var cancels []context.CancelFunc
	for keyID, byStream := range r.streams {
		for handleID, h := range byStream {
			if h.pluginInstallID == pluginInstallID {
				cancels = append(cancels, h.cancel)
				delete(byStream, handleID)
			}
		}
		if len(byStream) == 0 {
			delete(r.streams, keyID)
		}
	}
	r.mu.Unlock()

	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// ActiveCount returns the total number of currently tracked active streams.
func (r *ActiveStreamRegistry) ActiveCount() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, m := range r.streams {
		total += len(m)
	}
	return total
}

// ManagerConfig configures the Copy-on-Write ConfigSnapshot Manager.
type ManagerConfig struct {
	DB               *sql.DB
	NowMs            func() int64
	MaxStaleMs       int64
	Streams          *ActiveStreamRegistry
	Keyring          trust.TrustedKeyring
	OnKillSwitchSync func(context.Context) error
}

type fenceAction uint8

const (
	fenceRestrictState fenceAction = iota + 1
	fenceInvalidateDigest
	fenceExpirePrevGrace
)

type localKeyFence struct {
	action         fenceAction
	state          string
	revocationMode *string
	updatedAtMs    int64
	minEpoch       int64
}

// Manager atomically publishes immutable ConfigSnapshot updates by tailing config_changelog
// and aborts active SSE streams immediately on emergency revocations/shreds.
type Manager struct {
	db                  *sql.DB
	dialect             port.Dialect
	nowMs               func() int64
	maxStaleMs          int64
	streams             *ActiveStreamRegistry
	snap                atomic.Pointer[ConfigSnapshot]
	lastPollSuccessMs   atomic.Int64
	watcherStarted      atomic.Bool
	watcherStopped      atomic.Bool
	lastRefreshErrMu    sync.Mutex
	lastRefreshErr      error
	refreshMu           sync.Mutex
	keyring             trust.TrustedKeyring
	keyringDirty        bool
	pendingFences       map[string]localKeyFence
	wakeCh              chan struct{}
	killSwitchSyncMu    sync.RWMutex
	killSwitchSync      func(context.Context) error
	killSwitchSyncDirty atomic.Bool
	clusterReadyGate    atomic.Pointer[func() error]
}

// NewManager initializes a ConfigSnapshot Manager and loads an initial snapshot if ctx is ready.
func NewManager(ctx context.Context, cfg ManagerConfig) (*Manager, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	maxStale := cfg.MaxStaleMs
	if maxStale <= 0 {
		maxStale = DefaultMaxStaleMs
	}
	streams := cfg.Streams
	if streams == nil {
		streams = NewActiveStreamRegistry()
	}
	m := &Manager{
		db:             cfg.DB,
		dialect:        port.DetectDialect(ctx, cfg.DB),
		nowMs:          nowFn,
		maxStaleMs:     maxStale,
		streams:        streams,
		keyring:        cfg.Keyring.Clone(),
		pendingFences:  make(map[string]localKeyFence),
		wakeCh:         make(chan struct{}, 1),
		killSwitchSync: cfg.OnKillSwitchSync,
	}
	if err := m.Refresh(ctx); err != nil {
		return nil, err
	}
	return m, nil
}

// SetClusterReadyGate installs an optional distributed readiness/circuit-breaker check
// enforced inside CheckServingReady (FMEA-07 > 10s stale-node shedding).
func (m *Manager) SetClusterReadyGate(fn func() error) {
	if m == nil {
		return
	}
	if fn == nil {
		m.clusterReadyGate.Store(nil)
		return
	}
	m.clusterReadyGate.Store(&fn)
}

// RegisterKillSwitchSync registers a callback invoked during Refresh whenever emergency_kill_switch
// changelog deltas are observed so sibling processes remain synchronized with kill-switch changes.
func (m *Manager) RegisterKillSwitchSync(fn func(context.Context) error) {
	if m == nil {
		return
	}
	m.refreshMu.Lock()
	m.killSwitchSyncMu.Lock()
	m.killSwitchSync = fn
	m.killSwitchSyncDirty.Store(fn != nil)
	m.killSwitchSyncMu.Unlock()
	m.refreshMu.Unlock()
	if fn != nil {
		m.Notify()
	}
}

// Current returns the active immutable ConfigSnapshot via a single lock-free atomic load.
func (m *Manager) Current() *ConfigSnapshot {
	if m == nil {
		return nil
	}
	return m.snap.Load()
}

// Streams returns the ActiveStreamRegistry wired to this snapshot Manager.
func (m *Manager) Streams() *ActiveStreamRegistry {
	if m == nil {
		return nil
	}
	return m.streams
}

// SetKeyring updates the trusted extension verification keyring used on subsequent Refresh builds
// so keyring rotations take effect on the next Refresh even if config_changelog has not advanced.
func (m *Manager) SetKeyring(keyring trust.TrustedKeyring) {
	if m == nil {
		return
	}
	m.refreshMu.Lock()
	m.keyring = keyring.Clone()
	m.keyringDirty = true
	m.refreshMu.Unlock()
}

// Notify triggers an immediate non-blocking wakeup for StartWatcher.
func (m *Manager) Notify() {
	if m == nil {
		return
	}
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

// IsStale reports whether the snapshot manager has exceeded MaxStaleMs without a successful sync.
func (m *Manager) IsStale() bool {
	if m == nil {
		return true
	}
	last := m.lastPollSuccessMs.Load()
	if last == 0 {
		return true
	}
	return (m.nowMs() - last) > m.maxStaleMs
}

// IsWatcherStopped reports whether a previously started background watcher has exited.
func (m *Manager) IsWatcherStopped() bool {
	if m == nil {
		return false
	}
	return m.watcherStarted.Load() && m.watcherStopped.Load()
}

// CheckServingReady enforces ADR-0006 fail-closed circuit-breaker invariants for Data Plane traffic:
// fails closed when no snapshot is loaded, an active watcher has stopped, or staleness exceeds MaxStaleMs.
func (m *Manager) CheckServingReady() error {
	if m == nil || m.snap.Load() == nil {
		return ErrSnapshotNotLoaded
	}
	if m.IsWatcherStopped() {
		return ErrSnapshotWatcherStopped
	}
	if m.IsStale() {
		return ErrSnapshotStale
	}
	if gate := m.clusterReadyGate.Load(); gate != nil && *gate != nil {
		if err := (*gate)(); err != nil {
			return err
		}
	}
	return nil
}

// AuthenticateKey validates rawKey using the latest snapshot after enforcing fail-closed readiness/staleness checks.
func (m *Manager) AuthenticateKey(rawKey, targetEnvID string) (KeyMatchResult, error) {
	if err := m.CheckServingReady(); err != nil {
		return KeyMatchResult{}, err
	}
	return m.snap.Load().AuthenticateKey(rawKey, targetEnvID, m.nowMs())
}

// AuthenticateDigest validates digest using the latest snapshot after enforcing fail-closed readiness/staleness checks.
func (m *Manager) AuthenticateDigest(digest [32]byte, targetEnvID string) (KeyMatchResult, error) {
	if err := m.CheckServingReady(); err != nil {
		return KeyMatchResult{}, err
	}
	return m.snap.Load().AuthenticateDigest(digest, targetEnvID, m.nowMs())
}

// LastError returns the most recent poll/refresh error, if any.
func (m *Manager) LastError() error {
	if m == nil {
		return ErrSnapshotNotLoaded
	}
	m.lastRefreshErrMu.Lock()
	defer m.lastRefreshErrMu.Unlock()
	return m.lastRefreshErr
}

// LastSuccessMs returns the timestamp in milliseconds of the most recent successful snapshot refresh.
func (m *Manager) LastSuccessMs() int64 {
	if m == nil {
		return 0
	}
	return m.lastPollSuccessMs.Load()
}

// SnapshotAge returns the elapsed duration since the last successful snapshot sync, or false if none loaded yet.
func (m *Manager) SnapshotAge() (time.Duration, bool) {
	if m == nil {
		return 0, false
	}
	last := m.lastPollSuccessMs.Load()
	if last <= 0 {
		return 0, false
	}
	delta := m.nowMs() - last
	if delta < 0 {
		delta = 0
	}
	return time.Duration(delta) * time.Millisecond, true
}

// StartWatcher tails config_changelog on interval (plus immediate wakeups from Notify) until ctx is canceled.
func (m *Manager) StartWatcher(ctx context.Context, interval time.Duration) {
	if m == nil {
		return
	}
	m.watcherStopped.Store(false)
	m.watcherStarted.Store(true)
	defer m.watcherStopped.Store(true)

	if interval <= 0 {
		interval = DefaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	refresh := func() {
		if ctx.Err() != nil {
			return
		}
		refreshParent := context.WithoutCancel(ctx)
		refreshCtx, cancel := context.WithTimeout(refreshParent, watcherRefreshTimeout)
		defer cancel()
		_ = m.Refresh(refreshCtx)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-m.wakeCh:
			refresh()
		case <-ticker.C:
			refresh()
		}
	}
}

// RegisterAuthenticatedStream enforces staleness/watcher circuit breaking, atomically authenticates rawKey,
// registers cancel in ActiveStreamRegistry, and re-verifies readiness and the latest snapshot post-registration
// so a concurrent emergency revocation or staleness rollover can never admit a new stream (zero TOCTOU — AUTH-06).
func (m *Manager) RegisterAuthenticatedStream(rawKey, targetEnvID string, cancel context.CancelFunc) (KeyMatchResult, uint64, error) {
	if cancel == nil {
		return KeyMatchResult{}, 0, fmt.Errorf("%w: non-nil cancel function required", port.ErrInvalidInput)
	}
	if err := m.CheckServingReady(); err != nil {
		return KeyMatchResult{}, 0, err
	}
	nowMs := m.nowMs()
	res, err := m.snap.Load().AuthenticateKey(rawKey, targetEnvID, nowMs)
	if err != nil {
		return KeyMatchResult{}, 0, err
	}

	handleID := m.streams.Register(res.Key.OrgID, res.Key.ProjectID, res.Key.ID, cancel)

	// Re-check readiness and the latest atomic snapshot after Register() so if Refresh()/FenceKey* stored
	// a revoked snapshot or the manager went stale concurrently, we still unregister and fail closed.
	if err := m.CheckServingReady(); err != nil {
		m.streams.Unregister(res.Key.ID, handleID)
		return KeyMatchResult{}, 0, err
	}
	res2, err2 := m.snap.Load().AuthenticateKey(rawKey, targetEnvID, m.nowMs())
	if err2 != nil {
		m.streams.Unregister(res.Key.ID, handleID)
		return KeyMatchResult{}, 0, err2
	}
	return res2, handleID, nil
}

// Refresh checks config_changelog for epochs newer than the current snapshot (or loads initial state)
// within a single read-only transaction, swaps in an immutable ConfigSnapshot, and cancels streams
// targeted by emergency revocations/shreds.
func (m *Manager) Refresh(ctx context.Context) error {
	if m == nil {
		return ErrSnapshotNotLoaded
	}
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	cur := m.snap.Load()
	var prevEpoch int64
	if cur != nil {
		prevEpoch = cur.Epoch
	}

	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		m.setLastErr(err)
		return fmt.Errorf("snapshot: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := setOperatorRLSTx(ctx, tx, m.dialect); err != nil {
		m.setLastErr(err)
		return err
	}

	var latestEpoch sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(config_epoch) FROM config_changelog`).Scan(&latestEpoch); err != nil {
		m.setLastErr(err)
		return fmt.Errorf("snapshot: query latest config_epoch: %w", err)
	}
	targetEpoch := int64(0)
	if latestEpoch.Valid {
		targetEpoch = latestEpoch.Int64
	}

	// Fast-path heartbeat when config_changelog has not advanced since last snapshot build,
	// unless a local fence requires a newer minEpoch or a pending kill-switch sync retry remains.
	if cur != nil && targetEpoch == prevEpoch && !m.keyringDirty && !m.killSwitchSyncDirty.Load() && !m.hasPendingFenceAheadOfLocked(targetEpoch) {
		_ = tx.Commit()
		m.lastPollSuccessMs.Store(m.nowMs())
		m.setLastErr(nil)
		return nil
	}

	var emergencies []changelogEmergency
	var deltaRows []deltaRow
	if cur != nil && targetEpoch > prevEpoch {
		emergencies, err = readEmergencyEventsSinceSQL(ctx, tx, m.dialect, prevEpoch)
		if err != nil {
			m.setLastErr(err)
			return err
		}
		deltaRows, err = readDeltaSinceSQL(ctx, tx, m.dialect, prevEpoch, targetEpoch)
		if err != nil {
			m.setLastErr(err)
			return err
		}
	}

	var (
		effective       map[ScopeKey]*EffectiveConfig
		byActive        map[[32]byte]*VirtualKeyView
		byPrev          map[[32]byte]*VirtualKeyView
		byID            map[string]*VirtualKeyView
		providers       *ProviderCatalogView
		policies        *PolicyCatalogView
		routes          *RouteCatalogView
		classifications *classificationCatalogView
	)
	// ARCH-006 epoch-delta hydration (TP-IMP-0053): when a previous snapshot
	// exists and the changelog delta classifies cleanly, reload only the
	// affected organizations instead of the legacy O(N_orgs) full reload.
	// Keyring rotation and unclassified/global deltas keep the full path.
	delta := classifyDelta(deltaRows)
	useDelta := cur != nil && targetEpoch > prevEpoch && !m.keyringDirty && !delta.fullReload &&
		cur.policies != nil && cur.routes != nil && cur.policies.corruptErr == nil && cur.routes.corruptErr == nil
	if useDelta {
		effective, byActive, byPrev, byID, providers, policies, routes, err = m.loadDeltaCatalogs(ctx, tx, cur, delta)
		if err != nil {
			m.setLastErr(err)
			return err
		}
		classifications = cur.classifications
		if classifications == nil {
			classifications = loadClassificationSQL(ctx, tx, m.dialect)
		}
	} else if m.dialect == port.DialectPostgres {
		orgIDs, lerr := listOrgIDsTx(ctx, tx)
		if lerr != nil {
			m.setLastErr(lerr)
			return lerr
		}
		effective = make(map[ScopeKey]*EffectiveConfig)
		byActive = make(map[[32]byte]*VirtualKeyView)
		byPrev = make(map[[32]byte]*VirtualKeyView)
		byID = make(map[string]*VirtualKeyView)
		providers = newProviderCatalogView()
		if err := loadAdaptersSQL(ctx, tx, providers); err != nil {
			m.setLastErr(err)
			return err
		}
		if err := loadLogicalModelsSQL(ctx, tx, providers); err != nil {
			m.setLastErr(err)
			return err
		}
		policies = &PolicyCatalogView{byScope: make(map[PolicyScopeKey][]*PolicyRecordView)}
		routes = &RouteCatalogView{byID: make(map[string]*RoutePolicyView), byKey: make(map[RouteLookupKey]*RoutePolicyView)}
		classifications = &classificationCatalogView{byOrg: make(map[string][]*ClassificationPolicyView)}

		for _, oid := range orgIDs {
			if serr := setOrgRLSTx(ctx, tx, m.dialect, oid); serr != nil {
				m.setLastErr(serr)
				return serr
			}
			if eerr := loadEffectiveConfigsIntoSQL(ctx, tx, effective); eerr != nil {
				m.setLastErr(eerr)
				return eerr
			}
			if verr := loadVirtualKeysIntoSQL(ctx, tx, byActive, byPrev, byID); verr != nil {
				m.setLastErr(verr)
				return verr
			}
			if perr := loadProviderCatalogScopedSQL(ctx, tx, m.dialect, providers, m.keyring); perr != nil {
				m.setLastErr(perr)
				return perr
			}
			loadPoliciesIntoSQL(ctx, tx, m.dialect, policies)
			loadRoutesIntoSQL(ctx, tx, routes)
			loadClassificationForOrgSQL(ctx, tx, m.dialect, oid, classifications)
		}
	} else {
		effective, err = loadEffectiveConfigsSQL(ctx, tx)
		if err != nil {
			m.setLastErr(err)
			return err
		}
		byActive, byPrev, byID, err = loadVirtualKeysSQL(ctx, tx)
		if err != nil {
			m.setLastErr(err)
			return err
		}
		providers, err = loadProviderCatalogSQL(ctx, tx, m.keyring)
		if err != nil {
			m.setLastErr(err)
			return err
		}
		policies = loadPoliciesSQL(ctx, tx)
		routes = loadRoutesSQL(ctx, tx)
		classifications = loadClassificationSQL(ctx, tx, m.dialect)
	}
	if err := tx.Commit(); err != nil {
		m.setLastErr(err)
		return fmt.Errorf("snapshot: commit read tx: %w", err)
	}

	next := &ConfigSnapshot{
		Epoch:            targetEpoch,
		LoadedAtMs:       m.nowMs(),
		byActiveHash:     byActive,
		byPrevHash:       byPrev,
		byKeyID:          byID,
		effectiveConfigs: effective,
		providers:        providers,
		policies:         policies,
		routes:           routes,
		classifications:  classifications,
	}

	m.applyAndPruneFencesLocked(next, targetEpoch)

	m.keyringDirty = false
	m.snap.Store(next)

	hasKillSwitchEvent := false
	for _, ev := range emergencies {
		if ev.EntityKind == "emergency_kill_switch" {
			hasKillSwitchEvent = true
			continue
		}
		switch {
		case ev.EntityKind == "virtual_key" && (ev.MutationType == port.MutationRevoke || ev.Emergency):
			m.streams.AbortKey(ev.EntityID)
		case ev.MutationType == port.MutationShred && ev.EntityKind == "project" && ev.OrgID != "":
			m.streams.AbortScope(ev.OrgID, ev.EntityID)
		case ev.MutationType == port.MutationShred && ev.EntityKind == "organization":
			m.streams.AbortScope(ev.EntityID, "")
		}
	}

	if hasKillSwitchEvent || cur == nil {
		m.killSwitchSyncDirty.Store(true)
	}
	if m.killSwitchSyncDirty.Load() {
		m.killSwitchSyncMu.RLock()
		ksSync := m.killSwitchSync
		m.killSwitchSyncMu.RUnlock()
		if ksSync != nil {
			m.killSwitchSyncDirty.Store(false)
			if err := ksSync(ctx); err != nil {
				m.killSwitchSyncDirty.Store(true)
				m.setLastErr(err)
				return err
			}
		}
	}

	m.lastPollSuccessMs.Store(next.LoadedAtMs)
	m.setLastErr(nil)
	return nil
}

// FenceKeyRevocation immediately applies a local Copy-on-Write REVOKED state fence in RAM
// and aborts matching active streams when DB revocation committed but Refresh failed.
// It preserves current Epoch, staleness tracking, and LastError so background polling must still catch up.
func (m *Manager) FenceKeyRevocation(keyID, mode string, nowMs, minEpoch int64) {
	if m == nil || strings.TrimSpace(keyID) == "" {
		return
	}
	var modeCopy *string
	if strings.TrimSpace(mode) != "" {
		v := mode
		modeCopy = &v
	}
	f := localKeyFence{
		action:         fenceRestrictState,
		state:          KeyStateRevoked,
		revocationMode: modeCopy,
		updatedAtMs:    nowMs,
		minEpoch:       minEpoch,
	}
	m.applyLocalFence(keyID, f, true)
}

// FenceKeyRestrictiveState immediately applies a local CoW restrictive state (SUSPENDED or QUOTA_PAUSED)
// in RAM when a DB state transition committed cleanly but snapshot Refresh failed.
func (m *Manager) FenceKeyRestrictiveState(keyID, state string, nowMs, minEpoch int64) {
	if m == nil || strings.TrimSpace(keyID) == "" {
		return
	}
	if state != KeyStateSuspended && state != KeyStateQuotaPaused && state != KeyStateRevoked {
		return
	}
	f := localKeyFence{
		action:      fenceRestrictState,
		state:       state,
		updatedAtMs: nowMs,
		minEpoch:    minEpoch,
	}
	m.applyLocalFence(keyID, f, state == KeyStateRevoked)
}

// FenceInvalidateKeyDigest immediately removes key digests for keyID from the live in-RAM snapshot
// when a zero-grace rotation committed in DB but Refresh failed, preventing old-secret reuse.
func (m *Manager) FenceInvalidateKeyDigest(keyID string, nowMs, minEpoch int64) {
	if m == nil || strings.TrimSpace(keyID) == "" {
		return
	}
	f := localKeyFence{
		action:      fenceInvalidateDigest,
		updatedAtMs: nowMs,
		minEpoch:    minEpoch,
	}
	m.applyLocalFence(keyID, f, false)
}

// FenceExpirePreviousKeyGrace immediately strips the previous grace key digest for keyID from
// the live in-RAM snapshot when grace finalization committed in DB but Refresh failed.
func (m *Manager) FenceExpirePreviousKeyGrace(keyID string, nowMs, minEpoch int64) {
	if m == nil || strings.TrimSpace(keyID) == "" {
		return
	}
	f := localKeyFence{
		action:      fenceExpirePrevGrace,
		updatedAtMs: nowMs,
		minEpoch:    minEpoch,
	}
	m.applyLocalFence(keyID, f, false)
}

func (m *Manager) applyLocalFence(keyID string, f localKeyFence, abortStreams bool) {
	m.refreshMu.Lock()
	if m.pendingFences == nil {
		m.pendingFences = make(map[string]localKeyFence)
	}
	// Never downgrade an already-committed local REVOKED fence (SM-05 terminal invariant).
	if prev, ok := m.pendingFences[keyID]; ok && prev.state == KeyStateRevoked && f.state != KeyStateRevoked {
		m.refreshMu.Unlock()
		return
	}
	if prev, ok := m.pendingFences[keyID]; ok && prev.minEpoch > f.minEpoch {
		f.minEpoch = prev.minEpoch
	}
	m.pendingFences[keyID] = f

	if cur := m.snap.Load(); cur != nil {
		patched := cloneSnapshotWithSingleFence(cur, keyID, f)
		m.snap.Store(patched)
	}
	m.refreshMu.Unlock()

	if abortStreams && m.streams != nil {
		m.streams.AbortKey(keyID)
	}
}

func (m *Manager) hasPendingFenceAheadOfLocked(targetEpoch int64) bool {
	for _, f := range m.pendingFences {
		if f.minEpoch > 0 && targetEpoch < f.minEpoch {
			return true
		}
	}
	return false
}

func (m *Manager) applyAndPruneFencesLocked(next *ConfigSnapshot, targetEpoch int64) {
	for keyID, f := range m.pendingFences {
		caughtUp := f.minEpoch == 0 || targetEpoch >= f.minEpoch
		if caughtUp {
			if f.action == fenceRestrictState && f.state == KeyStateRevoked {
				if v, ok := next.byKeyID[keyID]; ok && v.State != KeyStateRevoked && v.State != KeyStatePurgedMetadataRetained {
					// Defensive monotonicity: never un-revoke even if a stale read snapshot lagged behind commit.
					applyFenceToSnapshotMaps(next, keyID, f)
					continue
				}
			}
			delete(m.pendingFences, keyID)
			continue
		}
		applyFenceToSnapshotMaps(next, keyID, f)
	}
}

func cloneSnapshotWithSingleFence(src *ConfigSnapshot, keyID string, f localKeyFence) *ConfigSnapshot {
	dst := &ConfigSnapshot{
		Epoch:            src.Epoch,
		LoadedAtMs:       src.LoadedAtMs,
		byActiveHash:     make(map[[32]byte]*VirtualKeyView, len(src.byActiveHash)),
		byPrevHash:       make(map[[32]byte]*VirtualKeyView, len(src.byPrevHash)),
		byKeyID:          make(map[string]*VirtualKeyView, len(src.byKeyID)),
		effectiveConfigs: src.effectiveConfigs,
		providers:        src.providers,
		policies:         src.policies,
		routes:           src.routes,
	}
	for k, v := range src.byActiveHash {
		dst.byActiveHash[k] = v
	}
	for k, v := range src.byPrevHash {
		dst.byPrevHash[k] = v
	}
	for k, v := range src.byKeyID {
		dst.byKeyID[k] = v
	}
	applyFenceToSnapshotMaps(dst, keyID, f)
	return dst
}

func applyFenceToSnapshotMaps(snap *ConfigSnapshot, keyID string, f localKeyFence) {
	orig, ok := snap.byKeyID[keyID]
	if !ok || orig == nil {
		return
	}
	switch f.action {
	case fenceRestrictState:
		if orig.State == KeyStateRevoked || orig.State == KeyStatePurgedMetadataRetained {
			return
		}
		cloned := *orig
		cloned.State = f.state
		if f.state == KeyStateRevoked {
			now := f.updatedAtMs
			cloned.RevokedAtMs = &now
			cloned.RevocationMode = f.revocationMode
			cloned.GraceExpiresAtMs = nil
		}
		snap.byKeyID[keyID] = &cloned
		if cur := snap.byActiveHash[cloned.ActiveKeyHash]; cur != nil && cur.ID == keyID {
			snap.byActiveHash[cloned.ActiveKeyHash] = &cloned
		}
		if cloned.HasPreviousKeyHash {
			if cur := snap.byPrevHash[cloned.PreviousKeyHash]; cur != nil && cur.ID == keyID {
				snap.byPrevHash[cloned.PreviousKeyHash] = &cloned
			}
		}
	case fenceInvalidateDigest:
		if cur := snap.byActiveHash[orig.ActiveKeyHash]; cur != nil && cur.ID == keyID {
			delete(snap.byActiveHash, orig.ActiveKeyHash)
		}
		if orig.HasPreviousKeyHash {
			if cur := snap.byPrevHash[orig.PreviousKeyHash]; cur != nil && cur.ID == keyID {
				delete(snap.byPrevHash, orig.PreviousKeyHash)
			}
		}
	case fenceExpirePrevGrace:
		cloned := *orig
		if cloned.HasPreviousKeyHash {
			if cur := snap.byPrevHash[cloned.PreviousKeyHash]; cur != nil && cur.ID == keyID {
				delete(snap.byPrevHash, cloned.PreviousKeyHash)
			}
			cloned.HasPreviousKeyHash = false
			cloned.PreviousKeyHash = [32]byte{}
			cloned.GraceExpiresAtMs = nil
			if cloned.State == KeyStateRotatingDualValid {
				cloned.State = KeyStateCreatedActive
			}
			snap.byKeyID[keyID] = &cloned
			if cur := snap.byActiveHash[cloned.ActiveKeyHash]; cur != nil && cur.ID == keyID {
				snap.byActiveHash[cloned.ActiveKeyHash] = &cloned
			}
		}
	}
}

func (m *Manager) setLastErr(err error) {
	m.lastRefreshErrMu.Lock()
	m.lastRefreshErr = err
	m.lastRefreshErrMu.Unlock()
}

type changelogEmergency struct {
	OrgID        string
	EntityKind   string
	EntityID     string
	MutationType string
	Emergency    bool
}

func readEmergencyEventsSinceSQL(ctx context.Context, tx *sql.Tx, d port.Dialect, afterEpoch int64) ([]changelogEmergency, error) {
	query := fmt.Sprintf(`
		SELECT COALESCE(org_id, ''), entity_kind, entity_id, mutation_type, emergency
		FROM config_changelog
		WHERE config_epoch > ? AND (emergency = %s OR mutation_type IN ('REVOKE', 'SHRED') OR entity_kind = 'emergency_kill_switch')
		ORDER BY config_epoch ASC`, sqlBoolExpr(d, true))
	rows, err := tx.QueryContext(ctx, port.Rebind(d, query), afterEpoch)
	if err != nil {
		return nil, fmt.Errorf("snapshot: query emergency changelog deltas: %w", err)
	}
	defer rows.Close()

	var events []changelogEmergency
	for rows.Next() {
		var ev changelogEmergency
		var emBool flexBool
		if scanErr := rows.Scan(&ev.OrgID, &ev.EntityKind, &ev.EntityID, &ev.MutationType, &emBool); scanErr != nil {
			return nil, fmt.Errorf("snapshot: scan emergency changelog delta: %w", scanErr)
		}
		ev.Emergency = bool(emBool)
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("snapshot: iterate emergency changelog deltas: %w", err)
	}
	return events, nil
}

func loadEffectiveConfigsSQL(ctx context.Context, tx *sql.Tx) (map[ScopeKey]*EffectiveConfig, error) {
	out := make(map[ScopeKey]*EffectiveConfig)
	if err := loadEffectiveConfigsIntoSQL(ctx, tx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func loadEffectiveConfigsIntoSQL(ctx context.Context, tx *sql.Tx, out map[ScopeKey]*EffectiveConfig) error {
	return loadEffectiveConfigsFilteredSQL(ctx, tx, out, "", false)
}

func loadEffectiveConfigsForOrgSQL(ctx context.Context, tx *sql.Tx, orgID string, out map[ScopeKey]*EffectiveConfig) error {
	return loadEffectiveConfigsFilteredSQL(ctx, tx, out, orgID, true)
}

func loadEffectiveConfigsFilteredSQL(ctx context.Context, tx *sql.Tx, out map[ScopeKey]*EffectiveConfig, orgID string, filterOrg bool) error {
	query := `
		SELECT
			o.id, o.slug, o.status, o.default_data_region, o.min_plugin_trust, o.require_four_eyes_approval,
			p.id, p.slug, p.status, p.enforced_region,
			e.id, e.slug, e.require_tested_caps
		FROM environments e
		JOIN projects p ON p.org_id = e.org_id AND p.id = e.project_id
		JOIN organizations o ON o.id = e.org_id`
	var rows *sql.Rows
	var err error
	if filterOrg {
		rows, err = tx.QueryContext(ctx, query+` WHERE e.org_id = ?`, orgID)
	} else {
		rows, err = tx.QueryContext(ctx, query)
	}
	if err != nil {
		return fmt.Errorf("snapshot: query effective configs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var cfg EffectiveConfig
		var defaultReg, enforcedReg sql.NullString
		var fourEyesBool, testedCapsBool flexBool
		if scanErr := rows.Scan(
			&cfg.OrgID, &cfg.OrgSlug, &cfg.OrgStatus, &defaultReg, &cfg.MinPluginTrust, &fourEyesBool,
			&cfg.ProjectID, &cfg.ProjectSlug, &cfg.ProjectStatus, &enforcedReg,
			&cfg.EnvID, &cfg.EnvSlug, &testedCapsBool,
		); scanErr != nil {
			return fmt.Errorf("snapshot: scan effective config: %w", scanErr)
		}
		if defaultReg.Valid {
			v := defaultReg.String
			cfg.DefaultDataRegion = &v
		}
		if enforcedReg.Valid {
			v := enforcedReg.String
			cfg.EnforcedRegion = &v
		}
		cfg.RequireFourEyesApproval = bool(fourEyesBool)
		cfg.RequireTestedCaps = bool(testedCapsBool)
		out[ScopeKey{
			OrgID:     cfg.OrgID,
			ProjectID: cfg.ProjectID,
			EnvID:     cfg.EnvID,
		}] = &cfg
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("snapshot: iterate effective configs: %w", err)
	}
	return nil
}

func loadVirtualKeysSQL(ctx context.Context, tx *sql.Tx) (
	byActive map[[32]byte]*VirtualKeyView,
	byPrev map[[32]byte]*VirtualKeyView,
	byID map[string]*VirtualKeyView,
	err error,
) {
	byActive = make(map[[32]byte]*VirtualKeyView)
	byPrev = make(map[[32]byte]*VirtualKeyView)
	byID = make(map[string]*VirtualKeyView)
	err = loadVirtualKeysIntoSQL(ctx, tx, byActive, byPrev, byID)
	return byActive, byPrev, byID, err
}

func loadVirtualKeysIntoSQL(
	ctx context.Context,
	tx *sql.Tx,
	byActive map[[32]byte]*VirtualKeyView,
	byPrev map[[32]byte]*VirtualKeyView,
	byID map[string]*VirtualKeyView,
) error {
	return loadVirtualKeysFilteredSQL(ctx, tx, byActive, byPrev, byID, "", false)
}

func loadVirtualKeysForOrgSQL(
	ctx context.Context,
	tx *sql.Tx,
	orgID string,
	byActive map[[32]byte]*VirtualKeyView,
	byPrev map[[32]byte]*VirtualKeyView,
	byID map[string]*VirtualKeyView,
) error {
	return loadVirtualKeysFilteredSQL(ctx, tx, byActive, byPrev, byID, orgID, true)
}

func loadVirtualKeysFilteredSQL(
	ctx context.Context,
	tx *sql.Tx,
	byActive map[[32]byte]*VirtualKeyView,
	byPrev map[[32]byte]*VirtualKeyView,
	byID map[string]*VirtualKeyView,
	orgID string,
	filterOrg bool,
) error {
	query := `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, active_key_recipient_principal_id, previous_key_recipient_principal_id, name,
			key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
			state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			expires_at_ms, revoked_at_ms, revocation_mode, version, cidr_allowlist_json
		FROM virtual_keys`
	var rows *sql.Rows
	var err error
	if filterOrg {
		rows, err = tx.QueryContext(ctx, query+` WHERE org_id = ?`, orgID)
	} else {
		rows, err = tx.QueryContext(ctx, query)
	}
	if err != nil {
		return fmt.Errorf("snapshot: query virtual keys: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var v VirtualKeyView
		var ownerID, activeRecipient, previousRecipient, revMode sql.NullString
		var activeBytes, prevBytes []byte
		var graceMs, rpmLim, tpmLim, expMs, revMs sql.NullInt64
		var ephBool flexBool
		var modelsJSON, routesJSON, mcpJSON string

		var cidrsJSON string
		if scanErr := rows.Scan(
			&v.ID, &v.OrgID, &v.ProjectID, &v.EnvID, &ownerID, &activeRecipient, &previousRecipient, &v.Name,
			&v.KeyPrefix, &v.LastFour, &activeBytes, &prevBytes, &graceMs,
			&v.State, &v.AllowedPlanes, &modelsJSON, &routesJSON, &mcpJSON,
			&rpmLim, &tpmLim, &v.MaxConcurrentStreams, &ephBool,
			&expMs, &revMs, &revMode, &v.Version, &cidrsJSON,
		); scanErr != nil {
			return fmt.Errorf("snapshot: scan virtual key: %w", scanErr)
		}

		if ownerID.Valid {
			s := ownerID.String
			v.OwnerPrincipalID = &s
		}
		if activeRecipient.Valid {
			s := activeRecipient.String
			v.ActiveKeyRecipientPrincipalID = &s
		}
		if previousRecipient.Valid {
			s := previousRecipient.String
			v.PreviousKeyRecipientPrincipalID = &s
		}
		if revMode.Valid {
			s := revMode.String
			v.RevocationMode = &s
		}
		if graceMs.Valid {
			n := graceMs.Int64
			v.GraceExpiresAtMs = &n
		}
		if rpmLim.Valid {
			n := rpmLim.Int64
			v.RPMLimit = &n
		}
		if tpmLim.Valid {
			n := tpmLim.Int64
			v.TPMLimit = &n
		}
		if expMs.Valid {
			n := expMs.Int64
			v.ExpiresAtMs = &n
		}
		if revMs.Valid {
			n := revMs.Int64
			v.RevokedAtMs = &n
		}
		v.IsEphemeralPlayground = bool(ephBool)
		if v.AllowedModels, err = parseJSONStringSliceStrict(modelsJSON); err != nil {
			return fmt.Errorf("snapshot: decode virtual_key %q allowed_models_json: %w", v.ID, err)
		}
		if v.AllowedRoutes, err = parseJSONStringSliceStrict(routesJSON); err != nil {
			return fmt.Errorf("snapshot: decode virtual_key %q allowed_routes_json: %w", v.ID, err)
		}
		if v.AllowedMCPTools, err = parseJSONStringSliceStrict(mcpJSON); err != nil {
			return fmt.Errorf("snapshot: decode virtual_key %q allowed_mcp_tools_json: %w", v.ID, err)
		}
		if v.CIDRAllowlist, err = parseJSONStringSliceStrict(cidrsJSON); err != nil {
			return fmt.Errorf("snapshot: decode virtual_key %q cidr_allowlist_json: %w", v.ID, err)
		}

		if len(activeBytes) == 32 {
			copy(v.ActiveKeyHash[:], activeBytes)
			byActive[v.ActiveKeyHash] = &v
		}
		if len(prevBytes) == 32 {
			copy(v.PreviousKeyHash[:], prevBytes)
			v.HasPreviousKeyHash = true
			byPrev[v.PreviousKeyHash] = &v
		}
		byID[v.ID] = &v
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("snapshot: iterate virtual keys: %w", err)
	}
	return nil
}
