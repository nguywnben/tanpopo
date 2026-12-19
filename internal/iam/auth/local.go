// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package auth implements Argon2id local administrator password hashing,
// brute-force login rate limiting, cluster-persistent admin_sessions-backed
// HttpOnly/SameSite=Strict/Secure session cookies with double-submit
// X-CSRF-Token verification, O(1) principal_login_directory login, local
// WebAuthn/TOTP MFA with <= 900s step-up, and strict Control/Data
// credential-plane isolation (AUTH-02, AUTH-03, AUTH-07 / TP-IMP-0009,
// FEAT-060/065/066 / TP-IMP-0059).
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Canonical HTTP cookie, header, and principal constants (SPEC-API-01 / openapi/admin-v1.yaml).
const (
	// SessionCookieName is the canonical AdminSessionCookie (renamed from
	// __Host-tanpopo_admin_session by TP-IMP-0059 per the frozen target
	// contract; the lifecycle-gated rename lands with this unit).
	SessionCookieName = "__Host-tanpopo_session"
	// LegacySessionCookieName is accepted read-only during the transition so
	// in-flight browsers keep working until their cookies expire (<= 24h).
	LegacySessionCookieName = "__Host-tanpopo_admin_session"
	CSRFHeaderName          = "X-CSRF-Token"

	PrincipalKindHumanLocal        = "HUMAN_LOCAL"
	PrincipalKindHumanOIDC         = "HUMAN_OIDC"
	PrincipalKindAdminServiceToken = "ADMIN_SERVICE_TOKEN"

	PrincipalStatusActive    = "ACTIVE"
	PrincipalStatusSuspended = "SUSPENDED"
	PrincipalStatusDisabled  = "DISABLED"

	MinOwnerPasswordLength = 12
	MinCSRFTokenLength     = 32

	DefaultSessionTTL          = 12 * time.Hour
	DefaultRateLimitMaxFails   = 10
	DefaultRateLimitWindow     = 5 * time.Minute
	DefaultRateLimitLockWindow = 5 * time.Minute

	defaultMaxFailureBuckets       = 10_000
	defaultMaxActiveSessions       = 50_000
	defaultMaxSessionsPerPrincipal = 32
	defaultMaxConcurrentArgon2     = 16
	globalAcctLimitMult            = 3
	maxCandidatePrincipals         = 50
)

// Canonical authentication error sentinels.
var (
	ErrInvalidCredentials     = errors.New("auth: invalid credentials")
	ErrAmbiguousTenantLogin   = errors.New("auth: ambiguous email across organizations; org_id required")
	ErrPrincipalInactive      = errors.New("auth: principal suspended or disabled")
	ErrAuthRateLimited        = errors.New("auth: auth_rate_limited")
	ErrUnauthenticated        = errors.New("auth: unauthenticated")
	ErrInvalidCredentialPlane = errors.New("auth: invalid_credential_plane")
	ErrCSRFValidationFailed   = errors.New("auth: csrf_validation_failed")
	ErrSSOOnlyEnforced        = errors.New("auth: sso_only_enforced")
	ErrInvalidPasswordHash    = errors.New("auth: invalid argon2id hash encoding")
)

// RateLimitError wraps ErrAuthRateLimited with deterministic Retry-After backoff metadata.
type RateLimitError struct {
	RetryAfterSeconds int
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%s (retry after %ds)", ErrAuthRateLimited.Error(), e.RetryAfterSeconds)
}

func (e *RateLimitError) Unwrap() error {
	return ErrAuthRateLimited
}

// Argon2Params configures Argon2id password key derivation work factors.
type Argon2Params struct {
	Time      uint32
	MemoryKiB uint32
	Threads   uint8
	KeyLen    uint32
}

// DefaultArgon2Params returns production OWASP-aligned Argon2id work factors (64 MiB, t=3, p=2).
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		Time:      3,
		MemoryKiB: 64 * 1024,
		Threads:   2,
		KeyLen:    32,
	}
}

// ValidateArgon2Params verifies Argon2id parameters meet minimum OWASP safety floors.
func ValidateArgon2Params(p Argon2Params) error {
	if p.Time < 1 || p.MemoryKiB < 1024 || p.Threads < 1 || p.KeyLen < 16 {
		return fmt.Errorf("%w: argon2id parameters below minimum safe bounds", port.ErrInvalidInput)
	}
	return nil
}

// HashPassword derives a PHC-formatted Argon2id password digest using production default parameters.
func HashPassword(password string) (string, error) {
	return HashPasswordWithParams(password, DefaultArgon2Params())
}

// HashPasswordWithParams derives a PHC-formatted Argon2id password digest with caller-validated parameters.
func HashPasswordWithParams(password string, params Argon2Params) (string, error) {
	if err := ValidateArgon2Params(params); err != nil {
		return "", err
	}
	if password == "" || strings.ContainsRune(password, '\x00') {
		return "", fmt.Errorf("%w: invalid password input", port.ErrInvalidInput)
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generate salt: %w", err)
	}

	pwBytes := []byte(password)
	defer clear(pwBytes)
	hash := argon2.IDKey(pwBytes, salt, params.Time, params.MemoryKiB, params.Threads, params.KeyLen)
	defer clear(hash)

	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Hash := base64.RawStdEncoding.EncodeToString(hash)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.MemoryKiB, params.Time, params.Threads, b64Salt, b64Hash), nil
}

// VerifyPassword verifies a plaintext password against a PHC-encoded Argon2id hash in constant time.
func VerifyPassword(password, encodedHash string) (bool, error) {
	if password == "" || strings.ContainsRune(password, '\x00') {
		return false, nil
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, ErrInvalidPasswordHash
	}
	var ver int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &ver); err != nil || ver != argon2.Version {
		return false, ErrInvalidPasswordHash
	}
	var memKiB, timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memKiB, &timeCost, &threads); err != nil {
		return false, ErrInvalidPasswordHash
	}
	if memKiB < 1024 || timeCost < 1 || threads < 1 || memKiB > 1024*1024 || timeCost > 32 {
		return false, ErrInvalidPasswordHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return false, ErrInvalidPasswordHash
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedHash) < 16 {
		return false, ErrInvalidPasswordHash
	}

	pwBytes := []byte(password)
	defer clear(pwBytes)
	computed := argon2.IDKey(pwBytes, salt, timeCost, memKiB, threads, uint32(len(expectedHash)))
	defer clear(computed)

	return subtle.ConstantTimeCompare(computed, expectedHash) == 1, nil
}

// SessionInfo exposes read-safe authenticated session metadata matching AdminSessionResponse.
type SessionInfo struct {
	PrincipalID string             `json:"principal_id"`
	Email       string             `json:"email"`
	OrgID       *string            `json:"org_id"`
	Roles       []string           `json:"roles"`
	Bindings    []rbac.RoleBinding `json:"-"`
	CSRFToken   string             `json:"csrf_token"`
	ExpiresAtMs int64              `json:"expires_at_ms"`

	// FEAT-060 cluster-persistent session projections.
	SessionID                string `json:"session_id,omitempty"`
	IdleExpiresAtMs          int64  `json:"idle_expires_at_ms,omitempty"`
	MFAVerified              bool   `json:"mfa_verified"`
	MFAVerifiedAtMs          *int64 `json:"mfa_verified_at_ms,omitempty"`
	StepUpExpiresAtMs        *int64 `json:"step_up_expires_at_ms,omitempty"`
	PasswordRotationRequired bool   `json:"password_rotation_required"`
	MFAEnrollmentRequired    bool   `json:"mfa_enrollment_required"`
}

// PrincipalRecord represents a persisted principal row in SQLite.
type PrincipalRecord struct {
	ID            string
	OrgID         *string
	Kind          string
	EmailOrSub    string
	Status        string
	Version       int64
	LastLoginAtMs *int64
	CreatedAtMs   int64
	UpdatedAtMs   int64
}

// CreatePrincipalParams specifies fields for persisting a local or service principal.
type CreatePrincipalParams struct {
	ID         string
	OrgID      *string
	Kind       string
	EmailOrSub string
	Password   string
}

// BindRoleParams specifies fields for creating an RBAC binding matching CHECK constraints.
type BindRoleParams struct {
	OrgID       *string
	PrincipalID string
	ScopeType   string
	ScopeID     string
	RoleName    string
}

// RateLimitConfig controls brute-force login throttling (AUTH-02 / TP-AC-F0502).
type RateLimitConfig struct {
	MaxFailures       int
	Window            time.Duration
	BlockDuration     time.Duration
	MaxFailureBuckets int
}

// ServiceConfig configures LocalService.
type ServiceConfig struct {
	DB                      *sql.DB
	NowMs                   func() int64
	Argon2                  Argon2Params
	SessionTTL              time.Duration
	MaxActiveSessions       int
	MaxSessionsPerPrincipal int
	RateLimit               RateLimitConfig
	AuditSink               port.AuditSink
	AllowedOrigins          []string

	// LoginHMACKey (>= 32 bytes) keys the principal_login_directory blind
	// HMAC locator and derives MFA sealing/challenge subkeys. Empty disables
	// the directory + MFA (legacy scan login remains); short keys fail closed.
	LoginHMACKey []byte
	// WitnessJournal/WitnessSigner optionally record CREDENTIAL_REVOKED
	// tombstone entries for PAT/SAK revocations (LC-04). Nil disables.
	WitnessJournal tombstone.Journal
	WitnessSigner  *tombstone.Signer
}

// ExternalSessionParams specifies validated external federated principal details for session minting.
type ExternalSessionParams struct {
	PrincipalID     string
	Email           string
	OrgID           *string
	CredentialPlane string
	AuditEventType  string
}

type failureBucket struct {
	windowStartMs int64
	failures      int
	blockedUntil  int64
}

// LocalService handles local Argon2id authentication, session/CSRF enforcement,
// brute-force throttling, and Control/Data credential-plane separation.
type LocalService struct {
	db                      *sql.DB
	dialect                 port.Dialect
	nowMs                   func() int64
	argon2                  Argon2Params
	sessionTTL              time.Duration
	maxActiveSessions       int
	maxSessionsPerPrincipal int
	rateCfg                 RateLimitConfig
	auditSink               port.TxAuditSink
	allowedOrigins          map[string]bool
	dummyHash               string
	argonSem                chan struct{}
	loginHMACKey            []byte
	csrfKey                 []byte
	witnessJournal          tombstone.Journal
	witnessSigner           *tombstone.Signer

	rlMu     sync.Mutex
	failures map[string]*failureBucket

	// Single-use WebAuthn challenge nonces (replay fence for stateless
	// MAC-bound challenges within their TTL window).
	challengeMu    sync.Mutex
	usedChallenges map[[32]byte]int64

	// Serializes witness-journal seq assignment across concurrent
	// credential revocations.
	witnessMu sync.Mutex

	// Cached organization ID list bounding the Mode-A fallback scans in
	// the session/token digest resolvers (definer path unaffected).
	orgListMu         sync.Mutex
	orgListCache      []string
	orgListCachedAtMs int64
}

// NewLocalService validates dependencies and constructs a fail-closed LocalService.
func NewLocalService(cfg ServiceConfig) (*LocalService, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	if cfg.AuditSink == nil {
		return nil, fmt.Errorf("%w: non-nil port.TxAuditSink is required", port.ErrInvalidInput)
	}
	txAudit, ok := cfg.AuditSink.(port.TxAuditSink)
	if !ok {
		return nil, fmt.Errorf("%w: AuditSink must implement port.TxAuditSink", port.ErrInvalidInput)
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	a2 := cfg.Argon2
	if a2 == (Argon2Params{}) {
		a2 = DefaultArgon2Params()
	}
	if err := ValidateArgon2Params(a2); err != nil {
		return nil, err
	}
	sessTTL := cfg.SessionTTL
	if sessTTL <= 0 {
		sessTTL = DefaultSessionTTL
	}
	maxSessions := cfg.MaxActiveSessions
	if maxSessions <= 0 {
		maxSessions = defaultMaxActiveSessions
	}
	maxPerPrincipal := cfg.MaxSessionsPerPrincipal
	if maxPerPrincipal <= 0 {
		maxPerPrincipal = defaultMaxSessionsPerPrincipal
	}
	rl := cfg.RateLimit
	if rl.MaxFailures <= 0 {
		rl.MaxFailures = DefaultRateLimitMaxFails
	}
	if rl.Window <= 0 {
		rl.Window = DefaultRateLimitWindow
	}
	if rl.BlockDuration <= 0 {
		rl.BlockDuration = DefaultRateLimitLockWindow
	}
	if rl.MaxFailureBuckets <= 0 {
		rl.MaxFailureBuckets = defaultMaxFailureBuckets
	}

	dummy, err := HashPasswordWithParams("tanpopo-dummy-timing-equalizer-secret", a2)
	if err != nil {
		return nil, err
	}

	origins := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/"))
		if norm != "" {
			origins[norm] = true
		}
	}

	var loginKey []byte
	if len(cfg.LoginHMACKey) > 0 {
		if len(cfg.LoginHMACKey) < 32 {
			return nil, fmt.Errorf("%w: LoginHMACKey must be at least 32 bytes", port.ErrInvalidInput)
		}
		loginKey = append([]byte(nil), cfg.LoginHMACKey...)
	}
	// CSRF seal key: stable when LoginHMACKey is configured; otherwise an
	// ephemeral per-process key (CSRF plaintext becomes unrecoverable across
	// restarts, at which point GET /auth/session rotates a fresh token).
	csrfKey := make([]byte, 32)
	if len(loginKey) >= 32 {
		mac := hmac.New(sha256.New, loginKey)
		mac.Write([]byte("tanpopo-csrf-seal-v1\x00"))
		csrfKey = mac.Sum(nil)
	} else if _, err := rand.Read(csrfKey); err != nil {
		return nil, fmt.Errorf("auth: generate CSRF seal key: %w", err)
	}

	return &LocalService{
		db:                      cfg.DB,
		dialect:                 port.DetectDialect(context.Background(), cfg.DB),
		nowMs:                   nowFn,
		argon2:                  a2,
		sessionTTL:              sessTTL,
		maxActiveSessions:       maxSessions,
		maxSessionsPerPrincipal: maxPerPrincipal,
		rateCfg:                 rl,
		auditSink:               txAudit,
		allowedOrigins:          origins,
		dummyHash:               dummy,
		argonSem:                make(chan struct{}, defaultMaxConcurrentArgon2),
		loginHMACKey:            loginKey,
		csrfKey:                 csrfKey,
		witnessJournal:          cfg.WitnessJournal,
		witnessSigner:           cfg.WitnessSigner,
		failures:                make(map[string]*failureBucket),
	}, nil
}

// CreatePrincipal hashes the local password with Argon2id and persists a new principal
// with an atomic transactional audit event.
func (s *LocalService) CreatePrincipal(ctx context.Context, params CreatePrincipalParams) (*PrincipalRecord, error) {
	email := strings.ToLower(strings.TrimSpace(params.EmailOrSub))
	if email == "" || strings.ContainsAny(email, " \t\r\n") {
		return nil, fmt.Errorf("%w: valid email_or_sub required", port.ErrInvalidInput)
	}
	kind := params.Kind
	if kind == "" {
		kind = PrincipalKindHumanLocal
	}
	var pwHash sql.NullString
	if kind == PrincipalKindHumanLocal {
		if len(params.Password) < MinOwnerPasswordLength {
			return nil, fmt.Errorf("%w: password must be at least %d characters", port.ErrInvalidInput, MinOwnerPasswordLength)
		}
		h, err := HashPasswordWithParams(params.Password, s.argon2)
		if err != nil {
			return nil, err
		}
		pwHash = sql.NullString{String: h, Valid: true}
	}

	id := params.ID
	if id == "" {
		var err error
		id, err = idgen.New(idgen.PrefixPrincipal)
		if err != nil {
			return nil, err
		}
	}
	now := s.nowMs()

	var orgVal any
	var outOrg *string
	if params.OrgID != nil && strings.TrimSpace(*params.OrgID) != "" {
		v := strings.TrimSpace(*params.OrgID)
		orgVal = v
		outOrg = &v
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("auth: begin CreatePrincipal tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if outOrg != nil {
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, *outOrg); err != nil {
			return nil, err
		}
	} else {
		if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
			return nil, err
		}
	}

	scopeKind, orgKey := scopeForOrg(outOrg)
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO principals (
			id, org_id, org_key, scope_kind, kind, email_or_sub, password_argon2id, oidc_issuer,
			status, version, last_login_at_ms, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, 'ACTIVE', 1, NULL, ?, ?)`),
		id, orgVal, orgKey, scopeKind, kind, email, pwHash, now, now,
	); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: principal already exists", port.ErrAlreadyExists)
		}
		return nil, err
	}

	// FEAT-060: register the blind login-directory locator in the same tx so
	// org-disambiguated login stays O(1) from the first sign-in.
	if kind == PrincipalKindHumanLocal {
		if err := s.upsertLoginDirectoryTx(ctx, tx, id, email, outOrg, now); err != nil {
			return nil, err
		}
	}

	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return nil, err
	}
	metaBytes, err := json.Marshal(map[string]string{
		"kind": kind,
	})
	if err != nil {
		return nil, err
	}
	if err := s.auditSink.AppendTx(ctx, tx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  now,
		OrgID:        outOrg,
		ActorKind:    "SYSTEM",
		ActorID:      "auth_local",
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    "principal.created",
		TargetType:   "principal",
		TargetID:     id,
		MetadataJSON: string(metaBytes),
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: principal already exists", port.ErrAlreadyExists)
		}
		return nil, err
	}

	return &PrincipalRecord{
		ID:          id,
		OrgID:       outOrg,
		Kind:        kind,
		EmailOrSub:  email,
		Status:      PrincipalStatusActive,
		Version:     1,
		CreatedAtMs: now,
		UpdatedAtMs: now,
	}, nil
}

// BindRole assigns one of the 6 canonical RBAC roles to a principal inside a strictly validated scope
// enforcing canonical CR-04 role-to-scope invariants (OPERATOR<->INSTANCE, ORG_OWNER<->ORG, TEAM_ADMIN<->PROJECT),
// atomically recording an audit event.
func (s *LocalService) BindRole(ctx context.Context, params BindRoleParams) (*rbac.RoleBinding, error) {
	if strings.TrimSpace(params.PrincipalID) == "" || !rbac.IsValidRole(params.RoleName) {
		return nil, fmt.Errorf("%w: valid principal_id and canonical role_name required", port.ErrInvalidInput)
	}
	params.PrincipalID = strings.TrimSpace(params.PrincipalID)
	params.ScopeID = strings.TrimSpace(params.ScopeID)

	var expectedOrg string
	switch params.ScopeType {
	case rbac.ScopeInstance:
		if params.OrgID != nil || params.RoleName != rbac.RoleOperator {
			return nil, fmt.Errorf("%w: INSTANCE binding requires RoleOperator and nil org_id", port.ErrInvalidInput)
		}
		if params.ScopeID == "" {
			params.ScopeID = "instance"
		} else if params.ScopeID != "instance" {
			return nil, fmt.Errorf("%w: INSTANCE binding requires scope_id 'instance'", port.ErrInvalidInput)
		}
	case rbac.ScopeOrg:
		if params.RoleName == rbac.RoleOperator {
			return nil, fmt.Errorf("%w: OPERATOR cannot be bound to ORG scope", port.ErrInvalidInput)
		}
		if params.OrgID == nil || strings.TrimSpace(*params.OrgID) == "" || params.ScopeID == "" {
			return nil, fmt.Errorf("%w: ORG binding requires non-empty org_id and scope_id", port.ErrInvalidInput)
		}
		expectedOrg = strings.TrimSpace(*params.OrgID)
		if params.ScopeID != expectedOrg {
			return nil, fmt.Errorf("%w: ORG binding requires scope_id equal to org_id", port.ErrInvalidInput)
		}
	case rbac.ScopeProject:
		if params.RoleName == rbac.RoleOperator || params.RoleName == rbac.RoleOrgOwner {
			return nil, fmt.Errorf("%w: %s cannot be bound at PROJECT scope", port.ErrInvalidInput, params.RoleName)
		}
		if params.OrgID == nil || strings.TrimSpace(*params.OrgID) == "" || params.ScopeID == "" {
			return nil, fmt.Errorf("%w: PROJECT binding requires non-empty org_id and scope_id", port.ErrInvalidInput)
		}
		expectedOrg = strings.TrimSpace(*params.OrgID)
	default:
		return nil, fmt.Errorf("%w: invalid scope_type %q", port.ErrInvalidInput, params.ScopeType)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("auth: begin BindRole tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if params.ScopeType == rbac.ScopeInstance {
		if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
			return nil, err
		}
	} else {
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, expectedOrg); err != nil {
			return nil, err
		}
	}

	var prcOrg sql.NullString
	err = tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT org_id FROM principals WHERE id = ?`), params.PrincipalID).Scan(&prcOrg)
	if errors.Is(err, sql.ErrNoRows) && s.dialect == port.DialectPostgres && params.ScopeType == rbac.ScopeInstance {
		orgIDs, listErr := port.ListOrgIDsTx(ctx, tx, s.dialect)
		if listErr != nil {
			return nil, listErr
		}
		foundInOrg := false
		for _, oid := range orgIDs {
			if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
				return nil, err
			}
			var tmp sql.NullString
			qerr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT org_id FROM principals WHERE id = ?`), params.PrincipalID).Scan(&tmp)
			if qerr == nil {
				foundInOrg = true
				break
			}
			if !errors.Is(qerr, sql.ErrNoRows) {
				return nil, fmt.Errorf("auth: lookup principal: %w", qerr)
			}
		}
		if foundInOrg {
			return nil, fmt.Errorf("%w: INSTANCE role cannot be bound to org-scoped principal", port.ErrInvalidInput)
		}
		return nil, port.ErrNotFound
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, port.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("auth: lookup principal: %w", err)
	}
	switch params.ScopeType {
	case rbac.ScopeInstance:
		if prcOrg.Valid {
			return nil, fmt.Errorf("%w: INSTANCE role cannot be bound to org-scoped principal", port.ErrInvalidInput)
		}
	case rbac.ScopeOrg, rbac.ScopeProject:
		if !prcOrg.Valid || prcOrg.String != expectedOrg {
			return nil, port.ErrNotFound
		}
		if params.ScopeType == rbac.ScopeProject {
			var one int
			pErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT 1 FROM projects WHERE org_id = ? AND id = ?`), expectedOrg, params.ScopeID).Scan(&one)
			if errors.Is(pErr, sql.ErrNoRows) {
				return nil, port.ErrNotFound
			}
			if pErr != nil {
				return nil, fmt.Errorf("auth: lookup project: %w", pErr)
			}
		}
	}

	rawID, err := idgen.New(idgen.PrefixPrincipal)
	if err != nil {
		return nil, err
	}
	rbID := "rbd_" + rawID[len(idgen.PrefixPrincipal)+1:]
	now := s.nowMs()

	var orgVal any
	var orgCopy *string
	if params.OrgID != nil {
		v := expectedOrg
		orgVal = v
		orgCopy = &v
	}

	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?)`),
		rbID, orgVal, params.PrincipalID, params.ScopeType, params.ScopeID, params.RoleName, now,
	); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: role binding already exists", port.ErrAlreadyExists)
		}
		return nil, err
	}

	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return nil, err
	}
	metaBytes, err := json.Marshal(map[string]string{
		"principal_id": params.PrincipalID,
		"scope_type":   params.ScopeType,
		"scope_id":     params.ScopeID,
		"role_name":    params.RoleName,
	})
	if err != nil {
		return nil, err
	}
	if err := s.auditSink.AppendTx(ctx, tx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  now,
		OrgID:        orgCopy,
		ActorKind:    "SYSTEM",
		ActorID:      "auth_local",
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    "role_binding.created",
		TargetType:   "role_binding",
		TargetID:     rbID,
		MetadataJSON: string(metaBytes),
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: role binding already exists", port.ErrAlreadyExists)
		}
		return nil, err
	}

	return &rbac.RoleBinding{
		ID:          rbID,
		OrgID:       orgCopy,
		PrincipalID: params.PrincipalID,
		ScopeType:   params.ScopeType,
		ScopeID:     params.ScopeID,
		RoleName:    params.RoleName,
	}, nil
}

// Login authenticates local email/password credentials across the instance (or disambiguates by
// verifying against matching tenant candidates without cross-tenant email shadowing), enforces
// multi-bucket brute-force throttling (AUTH-02), and mints an HttpOnly; SameSite=Lax; Secure
// session cookie alongside a random double-submit X-CSRF-Token.
func (s *LocalService) Login(ctx context.Context, clientIP, email, password string) (*SessionInfo, *http.Cookie, error) {
	return s.LoginForOrg(ctx, clientIP, "", email, password)
}

// LoginForOrg authenticates local email/password credentials optionally scoped to a target orgID.
func (s *LocalService) LoginForOrg(ctx context.Context, clientIP, orgID, email, password string) (*SessionInfo, *http.Cookie, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	normIP := strings.TrimSpace(clientIP)
	if normIP == "" {
		normIP = "unknown"
	}
	normOrg := strings.TrimSpace(orgID)

	now := s.nowMs()
	ipKey := "ip:" + normIP
	acctIPKey := "acct:" + normIP + ":" + normEmail
	globalAcctKey := "gacct:" + normEmail
	checks := []rateBucketCheck{
		{key: ipKey, limit: s.rateCfg.MaxFailures},
		{key: acctIPKey, limit: s.rateCfg.MaxFailures},
		{key: globalAcctKey, limit: s.globalAcctMaxFailures()},
	}
	if retryAfter, limited := s.checkRateLimits(checks, now); limited {
		s.emitAudit(ctx, nil, "SYSTEM", normIP, "auth.login_rate_limited", "principal", normEmail, `{"reason":"brute_force_throttled"}`)
		return nil, nil, &RateLimitError{RetryAfterSeconds: retryAfter}
	}

	if normEmail == "" || password == "" {
		if retryAfter, saturated := s.recordFailure(ctx, checks, normIP, normEmail, now); saturated {
			return nil, nil, &RateLimitError{RetryAfterSeconds: retryAfter}
		}
		return nil, nil, ErrInvalidCredentials
	}

	type principalCandidate struct {
		id                 string
		orgID              *string
		status             string
		version            int64
		pwHash             string
		mfaRequired        bool
		passwordMustRotate bool
	}
	scanCandidateRows := func(rows *sql.Rows, target *[]principalCandidate) error {
		for rows.Next() {
			var c principalCandidate
			var orgNS sql.NullString
			var mfaFlex, rotFlex port.FlexBool
			if scanErr := rows.Scan(&c.id, &orgNS, &c.status, &c.version, &c.pwHash, &mfaFlex, &rotFlex); scanErr != nil {
				return fmt.Errorf("auth: scan principal: %w", scanErr)
			}
			c.mfaRequired = bool(mfaFlex)
			c.passwordMustRotate = bool(rotFlex)
			if orgNS.Valid {
				v := orgNS.String
				c.orgID = &v
			}
			*target = append(*target, c)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return fmt.Errorf("auth: iterate principals: %w", rowsErr)
		}
		return nil
	}

	var candidates []principalCandidate
	// FEAT-060: O(1) directory-first resolution. A directory hit (by HMAC
	// locator) loads only the candidate principals; a miss transparently
	// falls back to the legacy principals scan (+ lazy backfill on success).
	directoryLoaded := false
	if s.loginHMACEnabled() {
		if dcands, derr := s.directoryCandidates(ctx, normEmail, normOrg); derr == nil && len(dcands) > 0 {
			loadOne := func(dc directoryCandidate) error {
				q := `SELECT id, org_id, status, version, COALESCE(password_argon2id, ''), mfa_required, password_must_rotate
					FROM principals WHERE kind = ? AND id = ?`
				args := []any{PrincipalKindHumanLocal, dc.PrincipalID}
				if dc.OrgID != nil {
					q += ` AND org_id = ?`
					args = append(args, *dc.OrgID)
				}
				if s.dialect != port.DialectPostgres {
					rows, err := s.db.QueryContext(ctx, q, args...)
					if err != nil {
						return fmt.Errorf("auth: load directory principal: %w", err)
					}
					defer func() { _ = rows.Close() }()
					return scanCandidateRows(rows, &candidates)
				}
				tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
				if txErr != nil {
					return fmt.Errorf("auth: begin directory principal tx: %w", txErr)
				}
				defer func() { _ = tx.Rollback() }()
				if err := s.setSessionRLSTx(ctx, tx, dc.OrgID); err != nil {
					return err
				}
				rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, q), args...)
				if err != nil {
					return fmt.Errorf("auth: load directory principal: %w", err)
				}
				defer func() { _ = rows.Close() }()
				return scanCandidateRows(rows, &candidates)
			}
			for _, dc := range dcands {
				if err := loadOne(dc); err != nil {
					return nil, nil, err
				}
			}
			directoryLoaded = len(candidates) > 0
		}
	}
	if !directoryLoaded {
		if s.dialect != port.DialectPostgres {
			var (
				rows *sql.Rows
				err  error
			)
			if normOrg != "" {
				rows, err = s.db.QueryContext(ctx, `
				SELECT id, org_id, status, version, COALESCE(password_argon2id, ''), mfa_required, password_must_rotate
				FROM principals
				WHERE kind = ? AND email_or_sub = ? AND org_id = ?
				LIMIT 2`,
					PrincipalKindHumanLocal, normEmail, normOrg,
				)
			} else {
				rows, err = s.db.QueryContext(ctx, `
				SELECT id, org_id, status, version, COALESCE(password_argon2id, ''), mfa_required, password_must_rotate
				FROM principals
				WHERE kind = ? AND email_or_sub = ?
				ORDER BY (org_id IS NULL) DESC, created_at_ms ASC, id ASC
				LIMIT ?`,
					PrincipalKindHumanLocal, normEmail, maxCandidatePrincipals,
				)
			}
			if err != nil {
				return nil, nil, fmt.Errorf("auth: query principals: %w", err)
			}
			scanErr := scanCandidateRows(rows, &candidates)
			_ = rows.Close()
			if scanErr != nil {
				return nil, nil, scanErr
			}
		} else {
			tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if txErr != nil {
				return nil, nil, fmt.Errorf("auth: begin query principals tx: %w", txErr)
			}
			defer func() { _ = tx.Rollback() }()

			if normOrg != "" {
				if err := port.SetOrgRLSTx(ctx, tx, s.dialect, normOrg); err != nil {
					return nil, nil, err
				}
				rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
				SELECT id, org_id, status, version, COALESCE(password_argon2id, ''), mfa_required, password_must_rotate
				FROM principals
				WHERE kind = ? AND email_or_sub = ? AND org_id = ?
				LIMIT 2`),
					PrincipalKindHumanLocal, normEmail, normOrg,
				)
				if err != nil {
					return nil, nil, fmt.Errorf("auth: query principals: %w", err)
				}
				scanErr := scanCandidateRows(rows, &candidates)
				_ = rows.Close()
				if scanErr != nil {
					return nil, nil, scanErr
				}
			} else {
				if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
					return nil, nil, err
				}
				opRows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
				SELECT id, org_id, status, version, COALESCE(password_argon2id, ''), mfa_required, password_must_rotate
				FROM principals
				WHERE kind = ? AND email_or_sub = ? AND org_id IS NULL
				ORDER BY created_at_ms ASC, id ASC
				LIMIT ?`),
					PrincipalKindHumanLocal, normEmail, maxCandidatePrincipals,
				)
				if err != nil {
					return nil, nil, fmt.Errorf("auth: query principals: %w", err)
				}
				scanErr := scanCandidateRows(opRows, &candidates)
				_ = opRows.Close()
				if scanErr != nil {
					return nil, nil, scanErr
				}
				if len(candidates) < maxCandidatePrincipals {
					orgIDs, err := port.ListOrgIDsTx(ctx, tx, s.dialect)
					if err != nil {
						return nil, nil, err
					}
					for _, oid := range orgIDs {
						rem := maxCandidatePrincipals - len(candidates)
						if rem <= 0 {
							break
						}
						if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
							return nil, nil, err
						}
						orgRows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
						SELECT id, org_id, status, version, COALESCE(password_argon2id, ''), mfa_required, password_must_rotate
						FROM principals
						WHERE kind = ? AND email_or_sub = ? AND org_id = ?
						ORDER BY created_at_ms ASC, id ASC
						LIMIT ?`),
							PrincipalKindHumanLocal, normEmail, oid, rem,
						)
						if err != nil {
							return nil, nil, fmt.Errorf("auth: query org principals: %w", err)
						}
						scanErr := scanCandidateRows(orgRows, &candidates)
						_ = orgRows.Close()
						if scanErr != nil {
							return nil, nil, scanErr
						}
					}
				}
			}
			_ = tx.Rollback()
		}

	}

	if len(candidates) == 0 {
		if err := s.verifyPasswordBounded(ctx, password, s.dummyHash); err != nil {
			return nil, nil, err
		}
		if retryAfter, saturated := s.recordFailure(ctx, checks, normIP, normEmail, now); saturated {
			return nil, nil, &RateLimitError{RetryAfterSeconds: retryAfter}
		}
		return nil, nil, ErrInvalidCredentials
	}

	var verified []principalCandidate
	for _, c := range candidates {
		if c.pwHash == "" {
			continue
		}
		ok, verifyErr := s.verifyPasswordWithSemaphore(ctx, password, c.pwHash)
		if errors.Is(verifyErr, context.Canceled) || errors.Is(verifyErr, context.DeadlineExceeded) {
			return nil, nil, verifyErr
		}
		if verifyErr == nil && ok {
			verified = append(verified, c)
		}
	}

	if len(verified) == 0 {
		if retryAfter, saturated := s.recordFailure(ctx, checks, normIP, normEmail, now); saturated {
			return nil, nil, &RateLimitError{RetryAfterSeconds: retryAfter}
		}
		return nil, nil, ErrInvalidCredentials
	}
	if len(verified) > 1 {
		s.emitAudit(ctx, nil, "SYSTEM", normIP, "auth.login_ambiguous_tenant", "principal", normEmail, `{"reason":"duplicate_password_across_orgs"}`)
		return nil, nil, ErrAmbiguousTenantLogin
	}

	matched := verified[0]
	if matched.status != PrincipalStatusActive {
		s.emitAudit(ctx, matched.orgID, "PRINCIPAL", matched.id, "auth.login_rejected_inactive", "principal", matched.id, `{}`)
		return nil, nil, ErrPrincipalInactive
	}

	bindings, roles, err := s.loadBindings(ctx, matched.id, matched.orgID)
	if err != nil {
		return nil, nil, err
	}

	if s.dialect != port.DialectPostgres {
		if _, err := s.db.ExecContext(ctx, `UPDATE principals SET last_login_at_ms = ? WHERE id = ?`, now, matched.id); err != nil {
			return nil, nil, err
		}
	} else {
		updTx, txErr := s.db.BeginTx(ctx, nil)
		if txErr != nil {
			return nil, nil, txErr
		}
		if matched.orgID != nil && strings.TrimSpace(*matched.orgID) != "" {
			err = port.SetOrgRLSTx(ctx, updTx, s.dialect, strings.TrimSpace(*matched.orgID))
		} else {
			err = port.SetOperatorRLSTx(ctx, updTx, s.dialect)
		}
		if err == nil {
			_, err = updTx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE principals SET last_login_at_ms = ? WHERE id = ?`), now, matched.id)
		}
		if err == nil {
			err = updTx.Commit()
		} else {
			_ = updTx.Rollback()
		}
		if err != nil {
			return nil, nil, err
		}
	}

	// Never clear ipKey on single-account success so valid low-priv logins cannot reset IP throttling.
	s.clearFailures([]string{acctIPKey, globalAcctKey})

	// FEAT-060: lazily backfill the login directory for principals created
	// before directory keying (best-effort; directory miss already fell back
	// to the principals scan above).
	s.backfillLoginDirectory(ctx, matched.id, normEmail, matched.orgID, now)

	// TP-IMP-0060 (BR-061-03): password login fails closed when the org
	// has an enabled enforce_sso_only federation. SSO planes unaffected.
	enforcedOrgID := ""
	if matched.orgID != nil {
		enforcedOrgID = *matched.orgID
	}
	if enforced, ferr := s.orgSSOOnlyEnforced(ctx, enforcedOrgID); ferr != nil {
		return nil, nil, ferr
	} else if enforced {
		return nil, nil, ErrSSOOnlyEnforced
	}

	info, cookie, err := s.mintSessionForPrincipal(ctx, matched.id, normEmail, matched.orgID, rbac.CredentialPlaneAdminSession, roles, bindings, "auth.login_succeeded", now, normIP, "")
	if err != nil {
		return nil, nil, err
	}
	// Lifecycle interstitial gates (BR-060-02): the session cookie is set so
	// the client can complete rotation / MFA enrollment, but general API use
	// stays gated per-request in AuthenticateAdminHTTPRequest.
	if info.PasswordRotationRequired {
		return info, cookie, ErrPasswordRotationRequired
	}
	if info.MFAEnrollmentRequired {
		return info, cookie, ErrMFAEnrollmentRequired
	}
	return info, cookie, nil
}

// IssueExternalSession mints a bounded Admin session cookie and CSRF token for an already
// authenticated and verified federated principal (for example, OIDC HUMAN_OIDC SSO).
func (s *LocalService) IssueExternalSession(ctx context.Context, params ExternalSessionParams) (*SessionInfo, *http.Cookie, error) {
	pid := strings.TrimSpace(params.PrincipalID)
	if pid == "" {
		return nil, nil, fmt.Errorf("%w: principal_id required", port.ErrInvalidInput)
	}
	var dbStatus string
	var dbVersion int64
	var dbEmail string
	statusQuery := port.Rebind(s.dialect, `SELECT status, version, email_or_sub FROM principals WHERE id = ?`)
	var scanErr error
	if s.dialect != port.DialectPostgres {
		scanErr = s.db.QueryRowContext(ctx, statusQuery, pid).Scan(&dbStatus, &dbVersion, &dbEmail)
	} else {
		tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if txErr != nil {
			scanErr = txErr
		} else {
			if params.OrgID != nil && strings.TrimSpace(*params.OrgID) != "" {
				scanErr = port.SetOrgRLSTx(ctx, tx, s.dialect, strings.TrimSpace(*params.OrgID))
			} else {
				scanErr = port.SetOperatorRLSTx(ctx, tx, s.dialect)
			}
			if scanErr == nil {
				scanErr = tx.QueryRowContext(ctx, statusQuery, pid).Scan(&dbStatus, &dbVersion, &dbEmail)
			}
			_ = tx.Rollback()
		}
	}
	if scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, nil, ErrUnauthenticated
		}
		return nil, nil, scanErr
	}
	if dbStatus != PrincipalStatusActive {
		return nil, nil, ErrPrincipalInactive
	}
	var orgCopy *string
	if params.OrgID != nil && strings.TrimSpace(*params.OrgID) != "" {
		v := strings.TrimSpace(*params.OrgID)
		orgCopy = &v
	}
	bindings, roles, err := s.loadBindings(ctx, pid, orgCopy)
	if err != nil {
		return nil, nil, err
	}
	now := s.nowMs()
	updTx, txErr := s.db.BeginTx(ctx, nil)
	if txErr != nil {
		return nil, nil, txErr
	}
	if orgCopy != nil {
		txErr = port.SetOrgRLSTx(ctx, updTx, s.dialect, *orgCopy)
	} else {
		txErr = port.SetOperatorRLSTx(ctx, updTx, s.dialect)
	}
	if txErr == nil {
		_, txErr = updTx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE principals SET last_login_at_ms = ? WHERE id = ?`), now, pid)
	}
	if txErr == nil {
		txErr = updTx.Commit()
	} else {
		_ = updTx.Rollback()
	}
	if txErr != nil {
		return nil, nil, txErr
	}
	plane := strings.TrimSpace(params.CredentialPlane)
	if plane == "" {
		plane = rbac.CredentialPlaneAdminOIDC
	}
	email := strings.TrimSpace(params.Email)
	if email == "" {
		email = dbEmail
	}
	evType := strings.TrimSpace(params.AuditEventType)
	if evType == "" {
		evType = "auth.oidc_login_succeeded"
	}
	_ = dbVersion // live version scope is enforced via explicit revocations (DB sessions)
	return s.mintSessionForPrincipal(ctx, pid, email, orgCopy, plane, roles, bindings, evType, now, "", "")
}


// orgSSOOnlyEnforced reports whether any enabled federation in the org
// enforces SSO-only authentication. Executed inside an org-scoped tx so
// PostgreSQL tenant RLS (cp_tenant_app) is honored.
func (s *LocalService) orgSSOOnlyEnforced(ctx context.Context, orgID string) (bool, error) {
	if strings.TrimSpace(orgID) == "" {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return false, err
	}
	var count int
	err = tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT COUNT(*) FROM idp_federations
		WHERE org_id = ? AND enabled = ? AND enforce_sso_only = ?`),
		orgID, port.BoolVal(s.dialect, true), port.BoolVal(s.dialect, true)).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// mintSessionForPrincipal persists a cluster-persistent admin_sessions row
// (FEAT-060 / BR-060-01) and issues the __Host-tanpopo_session cookie. The
// raw session token and CSRF token are returned exactly once (cookie +
// SessionInfo); only SHA-256 digests persist. Lifecycle gate flags are
// projected onto SessionInfo for login-time interstitial mapping; the
// per-request authentication path enforces them on every call.
func (s *LocalService) mintSessionForPrincipal(
	ctx context.Context,
	principalID string,
	normEmail string,
	orgID *string,
	credentialPlane string,
	roles []string,
	bindings []rbac.RoleBinding,
	auditEventType string,
	now int64,
	clientIP string,
	userAgent string,
) (*SessionInfo, *http.Cookie, error) {
	sessionToken, err := randomURLToken(32)
	if err != nil {
		return nil, nil, err
	}
	csrfToken, err := randomURLToken(32)
	if err != nil {
		return nil, nil, err
	}
	sidRand, err := randomURLToken(20)
	if err != nil {
		return nil, nil, err
	}
	sessionID := "ses_" + sidRand
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}

	scopeKind, _ := scopeForOrg(orgID)
	ttlMs := s.sessionTTLForScope(scopeKind)
	expiresAtMs := now + ttlMs
	idleExpiresAtMs := now + SessionIdleTTLMs
	if idleExpiresAtMs > expiresAtMs {
		idleExpiresAtMs = expiresAtMs
	}
	digest := sha256.Sum256([]byte(sessionToken))
	sealedCSRF, sealNonce, serr := sealMFA(s.csrfKey, []byte(csrfToken))
	if serr != nil {
		return nil, nil, fmt.Errorf("auth: seal CSRF token: %w", serr)
	}
	nonce = sealNonce

	var orgCopy *string
	if orgID != nil {
		v := *orgID
		orgCopy = &v
	}
	sess := &dbSession{
		ID: sessionID, PrincipalID: principalID, ScopeKind: scopeKind, OrgID: orgCopy,
		IdleExpiresAtMs: idleExpiresAtMs, ExpiresAtMs: expiresAtMs, CreatedAtMs: now,
		tokenDigest: digest[:],
	}
	uaHash := ""
	if strings.TrimSpace(userAgent) != "" {
		sum := sha256.Sum256([]byte(userAgent))
		uaHash = hex.EncodeToString(sum[:])
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: begin mint session tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		if err := s.setSessionRLSTx(ctx, tx, orgCopy); err != nil {
			return nil, nil, err
		}
	}
	if err := s.enforceSessionCapsTx(ctx, tx, principalID, orgCopy, now); err != nil {
		return nil, nil, err
	}
	if err := s.insertSessionTx(ctx, tx, sess, sealedCSRF, nonce, strings.TrimSpace(clientIP), uaHash); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("auth: commit mint session tx: %w", err)
	}

	s.emitAudit(ctx, orgCopy, "PRINCIPAL", principalID, auditEventType, "principal", principalID, `{}`)

	cookie := &http.Cookie{
		Name:     SessionCookieName,
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(ttlMs / 1000),
	}

	info := &SessionInfo{
		PrincipalID:     principalID,
		Email:           normEmail,
		OrgID:           orgCopy,
		Roles:           append([]string(nil), roles...),
		Bindings:        append([]rbac.RoleBinding(nil), bindings...),
		CSRFToken:       csrfToken,
		ExpiresAtMs:     expiresAtMs,
		SessionID:       sessionID,
		IdleExpiresAtMs: idleExpiresAtMs,
	}
	// Lifecycle gate projection (advisory here; enforced per-request).
	if flags, ferr := s.loadPrincipalFlags(ctx, principalID, orgCopy); ferr == nil && flags != nil {
		info.PasswordRotationRequired = flags.PasswordMustRotate
		if credentialPlane != rbac.CredentialPlaneAdminOIDC && s.mfaGateRequired(flags) {
			if verified, verr := s.hasVerifiedMFA(ctx, principalID, orgCopy); verr == nil && !verified {
				info.MFAEnrollmentRequired = true
			}
		}
	}
	return info, cookie, nil
}

// RotateSessionCSRF replaces the double-submit CSRF token for one session
// and returns the new plaintext exactly once. Digest-only storage means the
// plaintext cannot be recovered later, so GET /auth/session rotates.
func (s *LocalService) RotateSessionCSRF(ctx context.Context, sessionID string, orgID *string) (string, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", fmt.Errorf("%w: session_id required", port.ErrInvalidInput)
	}
	csrfToken, err := randomURLToken(32)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed, sealNonce, serr := sealMFA(s.csrfKey, []byte(csrfToken))
	if serr != nil {
		return "", fmt.Errorf("auth: seal rotated CSRF token: %w", serr)
	}
	nonce = sealNonce
	err = s.withSessionTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_sessions SET csrf_secret_sealed = ?, csrf_nonce = ?
			WHERE id = ? AND revoked_at_ms IS NULL AND expires_at_ms > ?`),
			sealed, nonce, sessionID, s.nowMs()); err != nil {
			return fmt.Errorf("auth: rotate session CSRF: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return csrfToken, nil
}

func (s *LocalService) AuthenticateAdminHTTPRequest(r *http.Request) (*rbac.Actor, *SessionInfo, error) {
	if r == nil {
		return nil, nil, ErrUnauthenticated
	}

	// AUTH-07: Data Plane Virtual Keys (vk_tp_*) must never touch /admin/v1/*.
	if hasVirtualKeyHeader(r) {
		return nil, nil, ErrInvalidCredentialPlane
	}

	token := sessionCookieValue(r)
	if strings.TrimSpace(token) == "" {
		return nil, nil, ErrUnauthenticated
	}
	digest := sha256.Sum256([]byte(token))
	now := s.nowMs()

	sess, err := s.resolveSessionByDigest(r.Context(), digest[:])
	if err != nil || sess == nil || sess.Revoked {
		return nil, nil, ErrUnauthenticated
	}
	if now >= sess.ExpiresAtMs || now >= sess.IdleExpiresAtMs {
		s.revokeSessionBestEffort(r.Context(), sess)
		return nil, nil, ErrUnauthenticated
	}

	flags, err := s.loadPrincipalFlags(r.Context(), sess.PrincipalID, sess.OrgID)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			s.RevokePrincipalSessions(sess.PrincipalID)
			return nil, nil, ErrUnauthenticated
		}
		return nil, nil, fmt.Errorf("auth: verify principal status: %w", err)
	}
	if flags.Status != PrincipalStatusActive {
		s.RevokePrincipalSessions(sess.PrincipalID)
		return nil, nil, ErrPrincipalInactive
	}
	// Break-glass / credential mutation guard (DB-session equivalent of the
	// former in-memory principal-version check): a principals.updated_at bump
	// after this session was minted (e.g. reset-local-owner) revokes it here.
	if flags.UpdatedAtMs > sess.CreatedAtMs {
		s.revokeSessionBestEffort(r.Context(), sess)
		return nil, nil, ErrUnauthenticated
	}

	// Reload live RBAC bindings from DB so role downgrades or removals take effect immediately.
	liveBindings, liveRoles, bindErr := s.loadBindings(r.Context(), sess.PrincipalID, sess.OrgID)
	if bindErr != nil {
		return nil, nil, fmt.Errorf("auth: reload principal bindings: %w", bindErr)
	}

	// FEAT-060 lifecycle gates (BR-060-02): rotation and mandatory-MFA
	// interstitials confine the session to remediation flows until cleared.
	path := ""
	if r.URL != nil {
		path = r.URL.Path
	}
	if flags.PasswordMustRotate && !sessionGateAllows(path) {
		return nil, nil, ErrPasswordRotationRequired
	}
	if s.mfaGateRequired(flags) && !sess.MFAVerified && !sessionGateAllows(path) {
		verified, verr := s.hasVerifiedMFA(r.Context(), sess.PrincipalID, sess.OrgID)
		if verr != nil {
			return nil, nil, fmt.Errorf("auth: verify MFA enrollment: %w", verr)
		}
		if !verified {
			return nil, nil, ErrMFAEnrollmentRequired
		}
		return nil, nil, ErrMFAStepUpRequired
	}

	// AUTH-03: Enforce Origin and X-CSRF-Token on all non-safe (state-mutating) Admin API calls.
	if isMutatingMethod(r.Method) {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if !s.isAllowedOrigin(origin, r.Host) {
				return nil, nil, ErrCSRFValidationFailed
			}
		}
		csrf := strings.TrimSpace(r.Header.Get(CSRFHeaderName))
		if !s.csrfMatches(csrf, sess) {
			return nil, nil, ErrCSRFValidationFailed
		}
	}

	// Slide the idle deadline (best-effort; failure only shortens this session).
	s.slideIdleBestEffort(r.Context(), sess, now)
	if now+SessionIdleTTLMs < sess.IdleExpiresAtMs {
		// unchanged
	} else if next := min(now+SessionIdleTTLMs, sess.ExpiresAtMs); next > sess.IdleExpiresAtMs {
		sess.IdleExpiresAtMs = next
	}

	plane := rbac.CredentialPlaneAdminSession
	if flags.Kind == PrincipalKindHumanOIDC {
		plane = rbac.CredentialPlaneAdminOIDC
	}
	actor := &rbac.Actor{
		PrincipalID:     sess.PrincipalID,
		SessionOrgID:    sess.OrgID,
		CredentialPlane: plane,
		Bindings:        liveBindings,
	}
	info := &SessionInfo{
		PrincipalID:              sess.PrincipalID,
		Email:                    flags.Email,
		OrgID:                    sess.OrgID,
		Roles:                    liveRoles,
		Bindings:                 append([]rbac.RoleBinding(nil), liveBindings...),
		CSRFToken:                s.csrfPlaintext(sess),
		ExpiresAtMs:              sess.ExpiresAtMs,
		SessionID:                sess.ID,
		IdleExpiresAtMs:          sess.IdleExpiresAtMs,
		MFAVerified:              sess.MFAVerified,
		MFAVerifiedAtMs:          sess.MFAVerifiedAtMs,
		PasswordRotationRequired: flags.PasswordMustRotate,
	}
	if sess.MFAVerified && sess.MFAVerifiedAtMs != nil {
		exp := *sess.MFAVerifiedAtMs + StepUpWindowMs
		info.StepUpExpiresAtMs = &exp
	}
	if s.mfaGateRequired(flags) {
		if verified, verr := s.hasVerifiedMFA(r.Context(), sess.PrincipalID, sess.OrgID); verr == nil && !verified {
			info.MFAEnrollmentRequired = true
		}
	}
	return actor, info, nil
}

// sessionCookieValue reads the canonical session cookie, accepting the legacy
// pre-rename name read-only during the transition window.
func sessionCookieValue(r *http.Request) string {
	if c, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return c.Value
	}
	if c, err := r.Cookie(LegacySessionCookieName); err == nil {
		return c.Value
	}
	return ""
}

// sessionGateAllows reports whether path may proceed while a rotation/MFA
// interstitial gate is pending (remediation flows only).
func sessionGateAllows(path string) bool {
	switch {
	case path == "/admin/v1/auth/session",
		path == "/admin/v1/auth/logout",
		path == "/admin/v1/auth/password",
		path == "/admin/v1/auth/enroll":
		return true
	case strings.HasPrefix(path, "/admin/v1/auth/mfa/"):
		return true
	}
	return false
}

func (s *LocalService) revokeSessionBestEffort(ctx context.Context, sess *dbSession) {
	_ = s.withSessionTx(ctx, sess.OrgID, func(tx *sql.Tx) error {
		return s.revokeSessionByIDTx(ctx, tx, sess.ID, s.nowMs())
	})
}

func (s *LocalService) slideIdleBestEffort(ctx context.Context, sess *dbSession, now int64) {
	next := now + SessionIdleTTLMs
	if next >= sess.ExpiresAtMs {
		next = sess.ExpiresAtMs
	}
	if sess.IdleExpiresAtMs >= next || sess.IdleExpiresAtMs-now > SessionIdleTTLMs/2 {
		return
	}
	_ = s.withSessionTx(ctx, sess.OrgID, func(tx *sql.Tx) error {
		return s.slideSessionIdleTx(ctx, tx, sess, now)
	})
}

// ExtractDataPlaneVirtualKey enforces AUTH-07 on Data Plane requests (/v1/*, /native/*, /mcp, /a2a/*):
// rejects direct Admin session cookies or non-vk_tp_ credentials with ErrInvalidCredentialPlane (401).
func ExtractDataPlaneVirtualKey(r *http.Request) (string, error) {
	if r == nil {
		return "", ErrUnauthenticated
	}

	rawKey, sawAnyHeaderCredential := extractCandidateDataPlaneKey(r)
	if _, cookieErr := r.Cookie(SessionCookieName); cookieErr == nil && !sawAnyHeaderCredential {
		return "", ErrInvalidCredentialPlane
	}
	if _, cookieErr := r.Cookie(LegacySessionCookieName); cookieErr == nil && !sawAnyHeaderCredential {
		return "", ErrInvalidCredentialPlane
	}
	if !sawAnyHeaderCredential {
		return "", ErrUnauthenticated
	}
	if rawKey == "" || !strings.HasPrefix(rawKey, "vk_tp_") {
		return "", ErrInvalidCredentialPlane
	}
	return rawKey, nil
}

// Logout terminates an active Admin session by raw cookie token.
func (s *LocalService) Logout(sessionToken string) {
	if strings.TrimSpace(sessionToken) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	digest := sha256.Sum256([]byte(sessionToken))
	sess, err := s.resolveSessionByDigest(ctx, digest[:])
	if err != nil || sess == nil {
		return
	}
	s.revokeSessionBestEffort(ctx, sess)
}

// RevokePrincipalSessions terminates all active Admin sessions held by principalID.
func (s *LocalService) RevokePrincipalSessions(principalID string) {
	if strings.TrimSpace(principalID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	now := s.nowMs()
	revokeInScope := func(orgID *string) {
		_ = s.withSessionTx(ctx, orgID, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
				UPDATE admin_sessions SET revoked_at_ms = ?
				WHERE principal_id = ? AND revoked_at_ms IS NULL`), now, principalID); err != nil {
				return fmt.Errorf("auth: revoke principal sessions: %w", err)
			}
			return nil
		})
	}
	// SYSTEM principals live in the ops plane; tenant principals in their org.
	revokeInScope(nil)
	if orgIDs, err := s.listAllOrgIDs(ctx); err == nil {
		for _, oid := range orgIDs {
			orgCopy := oid
			revokeInScope(&orgCopy)
		}
	}
}

// RevokeAllSessions terminates all active Admin sessions (e.g. during break-glass owner reset).
func (s *LocalService) RevokeAllSessions() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now := s.nowMs()
	revokeAllInScope := func(orgID *string) {
		_ = s.withSessionTx(ctx, orgID, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
				UPDATE admin_sessions SET revoked_at_ms = ? WHERE revoked_at_ms IS NULL`), now); err != nil {
				return fmt.Errorf("auth: revoke all sessions: %w", err)
			}
			return nil
		})
	}
	revokeAllInScope(nil)
	if orgIDs, err := s.listAllOrgIDs(ctx); err == nil {
		for _, oid := range orgIDs {
			orgCopy := oid
			revokeAllInScope(&orgCopy)
		}
	}
}

// DisablePrincipal marks a principal DISABLED (sign-in and token verify
// both reject non-ACTIVE principals). Used as compensation when a
// multi-step provisioning flow (e.g. service-account create + role bind)
// fails midway, so no orphaned ACTIVE principal remains.
func (s *LocalService) DisablePrincipal(ctx context.Context, orgID, principalID string) error {
	orgID = strings.TrimSpace(orgID)
	principalID = strings.TrimSpace(principalID)
	if orgID == "" || principalID == "" {
		return fmt.Errorf("%w: org_id and principal_id required", port.ErrInvalidInput)
	}
	now := s.nowMs()
	return s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE principals SET status = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ? AND org_id = ?`), PrincipalStatusDisabled, now, principalID, orgID)
		if err != nil {
			return fmt.Errorf("auth: disable principal: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return port.ErrNotFound
		}
		return nil
	})
}

func (s *LocalService) loadBindings(ctx context.Context, principalID string, orgID *string) ([]rbac.RoleBinding, []string, error) {
	query := port.Rebind(s.dialect, `
		SELECT id, org_id, principal_id, scope_type, scope_id, role_name
		FROM role_bindings
		WHERE principal_id = ?
		ORDER BY created_at_ms ASC, id ASC`)

	scanRows := func(rows *sql.Rows, seenID map[string]bool, seenRoles map[string]bool, bindings *[]rbac.RoleBinding, roles *[]string) error {
		for rows.Next() {
			var b rbac.RoleBinding
			var orgNS sql.NullString
			if scanErr := rows.Scan(&b.ID, &orgNS, &b.PrincipalID, &b.ScopeType, &b.ScopeID, &b.RoleName); scanErr != nil {
				return scanErr
			}
			if seenID[b.ID] {
				continue
			}
			seenID[b.ID] = true
			if orgNS.Valid {
				v := orgNS.String
				b.OrgID = &v
			}
			*bindings = append(*bindings, b)
			if !seenRoles[b.RoleName] {
				seenRoles[b.RoleName] = true
				*roles = append(*roles, b.RoleName)
			}
		}
		return rows.Err()
	}

	var bindings []rbac.RoleBinding
	seenID := make(map[string]bool)
	seenRoles := make(map[string]bool)
	var roles []string

	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, query, principalID)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		if err := scanRows(rows, seenID, seenRoles, &bindings, &roles); err != nil {
			return nil, nil, err
		}
		return bindings, roles, nil
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, nil, err
	}
	opRows, err := tx.QueryContext(ctx, query, principalID)
	if err != nil {
		return nil, nil, err
	}
	scanErr := scanRows(opRows, seenID, seenRoles, &bindings, &roles)
	_ = opRows.Close()
	if scanErr != nil {
		return nil, nil, scanErr
	}

	var orgIDs []string
	if orgID != nil && strings.TrimSpace(*orgID) != "" {
		orgIDs = []string{strings.TrimSpace(*orgID)}
	} else {
		orgIDs, err = port.ListOrgIDsTx(ctx, tx, s.dialect)
		if err != nil {
			return nil, nil, err
		}
	}
	for _, oid := range orgIDs {
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
			return nil, nil, err
		}
		orgRows, err := tx.QueryContext(ctx, query, principalID)
		if err != nil {
			return nil, nil, err
		}
		scanErr := scanRows(orgRows, seenID, seenRoles, &bindings, &roles)
		_ = orgRows.Close()
		if scanErr != nil {
			return nil, nil, scanErr
		}
	}
	return bindings, roles, nil
}

type rateBucketCheck struct {
	key   string
	limit int
}

func (s *LocalService) verifyPasswordBounded(ctx context.Context, password, encodedHash string) error {
	_, err := s.verifyPasswordWithSemaphore(ctx, password, encodedHash)
	return err
}

func (s *LocalService) verifyPasswordWithSemaphore(ctx context.Context, password, encodedHash string) (bool, error) {
	select {
	case s.argonSem <- struct{}{}:
		defer func() { <-s.argonSem }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return VerifyPassword(password, encodedHash)
}

func (s *LocalService) globalAcctMaxFailures() int {
	g := s.rateCfg.MaxFailures * globalAcctLimitMult
	if g < 15 {
		g = 15
	}
	return g
}

func (s *LocalService) checkRateLimits(checks []rateBucketCheck, now int64) (int, bool) {
	windowMs := s.rateCfg.Window.Milliseconds()

	s.rlMu.Lock()
	defer s.rlMu.Unlock()

	maxRetry := 0
	missingCount := 0
	for _, c := range checks {
		b := s.failures[c.key]
		if b == nil {
			missingCount++
			continue
		}
		if b.blockedUntil > now {
			rem := int((b.blockedUntil - now + 999) / 1000)
			if rem < 1 {
				rem = 1
			}
			if rem > maxRetry {
				maxRetry = rem
			}
		}
	}
	if maxRetry > 0 {
		return maxRetry, true
	}
	if missingCount > 0 && len(s.failures) >= s.rateCfg.MaxFailureBuckets {
		s.purgeExpiredBucketsLocked(now, windowMs)
		if len(s.failures)+missingCount > s.rateCfg.MaxFailureBuckets {
			if !s.hasEvictableUnblockedLocked(checks, now) {
				// 100% of failure buckets are actively locked out: fail closed instead of bypassing limits.
				return s.minRetryAfterSecondsLocked(now), true
			}
		}
	}
	return 0, false
}

func (s *LocalService) recordFailure(ctx context.Context, checks []rateBucketCheck, normIP, normEmail string, now int64) (int, bool) {
	windowMs := s.rateCfg.Window.Milliseconds()
	blockMs := s.rateCfg.BlockDuration.Milliseconds()
	tripped := false
	saturatedRetryAfter := 0

	s.rlMu.Lock()
	if len(s.failures) >= s.rateCfg.MaxFailureBuckets {
		s.purgeExpiredBucketsLocked(now, windowMs)
	}
	for _, c := range checks {
		b := s.failures[c.key]
		if b == nil || (b.blockedUntil == 0 && now-b.windowStartMs >= windowMs) {
			if b == nil && len(s.failures) >= s.rateCfg.MaxFailureBuckets {
				if !s.evictUnblockedBucketLocked(checks, now) {
					// Fail closed: all failure slots are actively locked out; never allow un-tracked brute force.
					tripped = true
					saturatedRetryAfter = s.minRetryAfterSecondsLocked(now)
					continue
				}
			}
			b = &failureBucket{windowStartMs: now}
			s.failures[c.key] = b
		} else if b.blockedUntil > 0 && now >= b.blockedUntil {
			b.windowStartMs = now
			b.failures = 0
			b.blockedUntil = 0
		}
		b.failures++
		if b.failures >= c.limit {
			b.blockedUntil = now + blockMs
			tripped = true
		}
	}
	s.rlMu.Unlock()

	if tripped {
		s.emitAudit(ctx, nil, "SYSTEM", normIP, "auth.login_rate_limited", "principal", normEmail, `{"reason":"max_failures_exceeded"}`)
	} else {
		s.emitAudit(ctx, nil, "SYSTEM", normIP, "auth.login_failed", "principal", normEmail, `{}`)
	}
	if saturatedRetryAfter > 0 {
		return saturatedRetryAfter, true
	}
	return 0, false
}

func (s *LocalService) purgeExpiredBucketsLocked(now, windowMs int64) {
	for k, b := range s.failures {
		if b.blockedUntil == 0 && now-b.windowStartMs >= windowMs {
			delete(s.failures, k)
		} else if b.blockedUntil > 0 && now >= b.blockedUntil {
			delete(s.failures, k)
		}
	}
}

func (s *LocalService) hasEvictableUnblockedLocked(activeChecks []rateBucketCheck, now int64) bool {
	k, ok := s.pickUnblockedEvictionCandidateLocked(activeChecks, now)
	return ok && k != ""
}

func (s *LocalService) evictUnblockedBucketLocked(activeChecks []rateBucketCheck, now int64) bool {
	victimKey, ok := s.pickUnblockedEvictionCandidateLocked(activeChecks, now)
	if !ok {
		return false
	}
	delete(s.failures, victimKey)
	return true
}

func (s *LocalService) pickUnblockedEvictionCandidateLocked(activeChecks []rateBucketCheck, now int64) (string, bool) {
	inUse := make(map[string]bool, len(activeChecks))
	for _, c := range activeChecks {
		inUse[c.key] = true
	}
	var (
		victimKey    string
		victimGacct  bool
		victimFails  int
		victimWindow int64
		found        bool
	)
	for k, b := range s.failures {
		if inUse[k] || b.blockedUntil > now {
			continue
		}
		isGacct := strings.HasPrefix(k, "gacct:")
		if !found ||
			(!isGacct && victimGacct) ||
			(isGacct == victimGacct && (b.failures < victimFails || (b.failures == victimFails && b.windowStartMs < victimWindow))) {
			victimKey = k
			victimGacct = isGacct
			victimFails = b.failures
			victimWindow = b.windowStartMs
			found = true
		}
	}
	return victimKey, found
}

func (s *LocalService) minRetryAfterSecondsLocked(now int64) int {
	minRem := int(s.rateCfg.BlockDuration.Seconds())
	if minRem < 1 {
		minRem = 1
	}
	found := false
	for _, b := range s.failures {
		if b.blockedUntil > now {
			rem := int((b.blockedUntil - now + 999) / 1000)
			if rem < 1 {
				rem = 1
			}
			if !found || rem < minRem {
				minRem = rem
				found = true
			}
		}
	}
	return minRem
}

func (s *LocalService) clearFailures(keys []string) {
	s.rlMu.Lock()
	for _, k := range keys {
		delete(s.failures, k)
	}
	s.rlMu.Unlock()
}

func (s *LocalService) emitAudit(ctx context.Context, orgID *string, actorKind, actorID, eventType, targetType, targetID, meta string) {
	if s.auditSink == nil {
		return
	}
	id, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return
	}
	_ = s.auditSink.Append(ctx, port.AuditEvent{
		ID:           id,
		CreatedAtMs:  s.nowMs(),
		OrgID:        orgID,
		ActorKind:    actorKind,
		ActorID:      actorID,
		EntryPoint:   "admin_api",
		EventType:    eventType,
		TargetType:   targetType,
		TargetID:     targetID,
		MetadataJSON: meta,
	})
}

func (s *LocalService) isAllowedOrigin(origin, reqHost string) bool {
	norm := strings.ToLower(strings.TrimRight(origin, "/"))
	if len(s.allowedOrigins) > 0 {
		return s.allowedOrigins[norm]
	}
	parsed, err := url.Parse(norm)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return false
	}
	if parsed.Scheme != "https" {
		return false
	}
	if reqHost != "" && strings.EqualFold(parsed.Host, reqHost) {
		return true
	}
	return false
}

func isMutatingMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func hasVirtualKeyHeader(r *http.Request) bool {
	for _, rawAuth := range r.Header.Values("Authorization") {
		if tok := extractBearerToken(rawAuth); strings.HasPrefix(tok, "vk_tp_") {
			return true
		}
	}
	for _, h := range []string{"X-Tanpopo-Virtual-Key", "x-api-key", "x-goog-api-key"} {
		for _, v := range r.Header.Values(h) {
			if strings.HasPrefix(strings.TrimSpace(v), "vk_tp_") {
				return true
			}
		}
	}
	return false
}

func extractCandidateDataPlaneKey(r *http.Request) (key string, sawAnyCredential bool) {
	var firstVK string
	for _, rawAuth := range r.Header.Values("Authorization") {
		trimmed := strings.TrimSpace(rawAuth)
		if trimmed == "" {
			continue
		}
		sawAnyCredential = true
		tok := extractBearerToken(trimmed)
		if tok == "" || !strings.HasPrefix(tok, "vk_tp_") {
			return "", true
		}
		if firstVK == "" {
			firstVK = tok
		} else if tok != firstVK {
			return "", true
		}
	}
	for _, h := range []string{"X-Tanpopo-Virtual-Key", "x-api-key", "x-goog-api-key"} {
		for _, rawV := range r.Header.Values(h) {
			trimmed := strings.TrimSpace(rawV)
			if trimmed == "" {
				continue
			}
			sawAnyCredential = true
			if !strings.HasPrefix(trimmed, "vk_tp_") {
				return "", true
			}
			if firstVK == "" {
				firstVK = trimmed
			} else if trimmed != firstVK {
				return "", true
			}
		}
	}
	return firstVK, sawAnyCredential
}

func extractBearerToken(authHeader string) string {
	fields := strings.Fields(authHeader)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		return strings.TrimSpace(fields[1])
	}
	return ""
}

func randomURLToken(numBytes int) (string, error) {
	if numBytes < 24 {
		numBytes = 24
	}
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: rand read: %w", err)
	}
	defer clear(buf)
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// ParseRetryAfter parses an HTTP Retry-After integer header value cleanly.
func ParseRetryAfter(headerVal string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(headerVal))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
