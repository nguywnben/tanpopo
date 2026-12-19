// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Inbound Workload Identity Federation (FEAT-064, DOM-10): secretless
// RFC 8693 token exchange at POST /v1/sts/token for Kubernetes service
// accounts, SPIFFE/SPIRE identities, and cloud/CI OIDC tokens. Trust
// policies pin issuer+audience+subject claims; public shared issuers
// require concrete repo/owner pins. Exchanged wst_tp_* tokens are
// short-lived (<=15m) Ed25519-signed JWTs whose live policy row must
// remain enabled at verification time (instant suspension severing).
package wif

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Canonical WIF error sentinels (FEAT-064 catalogue).
var (
	ErrInvalidWorkloadToken  = errors.New("wif: invalid_workload_token")
	ErrUnpinnedPublicIssuer  = errors.New("wif: unpinned_public_issuer_claim")
	ErrPlaneNotAuthorized    = errors.New("wif: plane_not_authorized")
	ErrAllowedPlanesRequired = errors.New("wif: allowed_planes_required")
	ErrNotFound              = errors.New("wif: not found")
	ErrConflict              = errors.New("wif: conflict")
	ErrInvalidInput          = errors.New("wif: invalid input")
	ErrRevoked               = errors.New("wif: trust policy disabled or token revoked")
	ErrExchangeUnavailable   = errors.New("wif: issuer unavailable and no fresh cached JWKS")
)

const (
	TokenPrefix       = "wst_tp_"
	DefaultTTLms      = 5 * 60 * 1000
	MinTTLms          = 60 * 1000
	MaxTTLms          = 900 * 1000
	jwksFreshWindowMs = 60 * 60 * 1000
	jwksStaleWindowMs = 24 * 60 * 60 * 1000
	wstIssuer         = "tanpopo"
	wstTokenType      = "wst+jwt"
)

// Canonical plane names accepted in trust policies.
var knownPlanes = map[string]bool{
	"PROVIDER": true, "MCP": true, "A2A": true, "REALTIME": true,
	"NATIVE": true, "DATA": true, "ALL": true,
}

// Policy is a wif_trust_policies row projection.
type Policy struct {
	ID             string
	OrgID          string
	ProjectID      string
	EnvID          string
	Name           string
	IssuerURL      string
	Audience       string
	SubjectPinExpr string
	ClaimFilterJCS string
	AllowedPlanes  string
	AllowedModels  []string
	AllowedRoutes  []string
	MaxTTLms       int64
	JWKSCacheJSON  string
	JWKSCachedAtMs *int64
	Enabled        bool
	Version        int64
	CreatedAtMs    int64
	UpdatedAtMs    int64
}

// Planes returns the parsed allowed planes.
func (p *Policy) Planes() []string { return parsePlanes(p.AllowedPlanes) }

func parsePlanes(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		v := strings.ToUpper(strings.TrimSpace(part))
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// ValidatePlanes normalizes + validates a plane list.
func ValidatePlanes(in string) (string, error) {
	parts := parsePlanes(in)
	if len(parts) == 0 {
		return "", ErrAllowedPlanesRequired
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		if !knownPlanes[p] {
			return "", fmt.Errorf("%w: unknown plane %q", ErrInvalidInput, p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	joined := strings.Join(out, ",")
	if len(joined) > 64 {
		return "", fmt.Errorf("%w: allowed_planes exceeds 64 chars", ErrInvalidInput)
	}
	return joined, nil
}

// Config configures the federation service.
type Config struct {
	DB           *sql.DB
	SigningKey   ed25519.PrivateKey
	SigningKeyID string
	HTTPClient   *http.Client
	EgressPolicy *egress.Policy
	HostResolver egress.HostResolver
	Audit        port.AuditSink
	Now          func() time.Time
}

// Service exchanges workload tokens and verifies wst_tp_* tokens.
type Service struct {
	db         *sql.DB
	dialect    port.Dialect
	signingKey ed25519.PrivateKey
	keyID      string
	client     *http.Client // injected override (tests); nil => per-issuer guarded clients
	egressPol  *egress.Policy
	hostRes    egress.HostResolver
	clientMu   sync.Mutex
	clients    map[string]*http.Client
	audit      port.TxAuditSink
	now        func() time.Time
}

// clientForURL returns a guarded client pinned to the URL host (the
// issuer host is admin-pinned in wif_trust_policies, so discovery/JWKS
// fetches can never be steered to arbitrary origins by workload input).
func (s *Service) clientForURL(rawURL string) (*http.Client, error) {
	if s.client != nil {
		return s.client, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid issuer endpoint URL", ErrInvalidInput)
	}
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if s.clients == nil {
		s.clients = map[string]*http.Client{}
	}
	if c, ok := s.clients[u.Host]; ok {
		return c, nil
	}
	var pol egress.Policy
	if s.egressPol != nil {
		pol = *s.egressPol
	} else {
		pol = egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: false, RequireTLS: u.Scheme == "https"}
	}
	c, err := egress.NewGuardedHTTPClient(egress.ClientConfig{
		Policy: pol, Timeout: 10 * time.Second, Resolver: s.hostRes, DenyCrossOriginRedirects: true,
	})
	if err != nil {
		return nil, err
	}
	s.clients[u.Host] = c
	return c, nil
}

// NewService constructs a fail-closed WIF service (signing key required).
func NewService(cfg Config) (*Service, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	if len(cfg.SigningKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: Ed25519 signing key (64 bytes) is required", port.ErrInvalidInput)
	}
	client := cfg.HTTPClient
	if client != nil && client.Transport == nil {
		return nil, fmt.Errorf("%w: custom HTTPClient requires non-nil Transport", port.ErrInvalidInput)
	}
	keyID := strings.TrimSpace(cfg.SigningKeyID)
	if keyID == "" {
		pub := cfg.SigningKey.Public().(ed25519.PublicKey)
		h := sha256.Sum256(pub)
		keyID = fmt.Sprintf("%x", h[:8])
	}
	var txAudit port.TxAuditSink
	if cfg.Audit != nil {
		var ok bool
		txAudit, ok = cfg.Audit.(port.TxAuditSink)
		if !ok {
			return nil, fmt.Errorf("%w: Audit must implement port.TxAuditSink", port.ErrInvalidInput)
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		db: cfg.DB, dialect: port.DetectDialect(context.Background(), cfg.DB),
		signingKey: cfg.SigningKey, keyID: keyID, client: client, egressPol: cfg.EgressPolicy,
		hostRes: cfg.HostResolver, audit: txAudit, now: nowFn,
	}, nil
}

// PublicKey returns the wst verification key.
func (s *Service) PublicKey() ed25519.PublicKey {
	return s.signingKey.Public().(ed25519.PublicKey)
}

// KeyID returns the wst signing key id.
func (s *Service) KeyID() string { return s.keyID }

// --- Subject pin grammar ----------------------------------------------------

// ParseSubjectPin parses `key:value;key:value` pin expressions.
func ParseSubjectPin(expr string) (map[string]string, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, ErrUnpinnedPublicIssuer
	}
	segs := map[string]string{}
	for _, part := range strings.Split(expr, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, ":")
		if !ok {
			// Bare glob shorthand treated as subject pin.
			if existing, dup := segs["subject"]; dup {
				_ = existing
				return nil, fmt.Errorf("%w: duplicate subject pin segment", ErrInvalidInput)
			}
			segs["subject"] = part
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		// Re-join values containing ':' (e.g. ref:refs/heads/main loses
		// nothing: Cut splits on first colon only, value keeps the rest).
		switch key {
		case "subject", "sub", "repo", "repository", "owner", "ref", "environment", "env", "workflow", "audience":
		default:
			return nil, fmt.Errorf("%w: unknown pin segment %q", ErrInvalidInput, key)
		}
		if key == "repository" {
			key = "repo"
		}
		if key == "env" {
			key = "environment"
		}
		if _, dup := segs[key]; dup {
			return nil, fmt.Errorf("%w: duplicate pin segment %q", ErrInvalidInput, key)
		}
		segs[key] = val
	}
	if len(segs) == 0 {
		return nil, ErrUnpinnedPublicIssuer
	}
	return segs, nil
}

// IsPublicIssuer reports whether an issuer is a shared public IdP whose
// subjects span many tenants (repo/owner pins mandatory).
func IsPublicIssuer(issuerURL string) bool {
	u, err := url.Parse(strings.TrimSpace(issuerURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "token.actions.githubusercontent.com",
		"gitlab.com",
		"bitbucket.org":
		return true
	}
	return strings.HasSuffix(host, ".githubusercontent.com") ||
		strings.HasSuffix(host, ".amazonaws.com") && strings.Contains(host, "oidc")
}

// ValidateSubjectPinForIssuer enforces pin concreteness (+ repo pin on
// public issuers). Returns ErrUnpinnedPublicIssuer (422) on failure.
func ValidateSubjectPinForIssuer(issuerURL, pinExpr string) error {
	segs, err := ParseSubjectPin(pinExpr)
	if err != nil {
		return err
	}
	concrete := false
	for _, v := range segs {
		if v == "" || v == "*" {
			return ErrUnpinnedPublicIssuer
		}
		if idx := strings.Index(v, "*"); idx >= 0 {
			// Wildcard pins need a meaningful concrete literal prefix.
			if idx >= 2 {
				concrete = true
			}
		} else {
			concrete = true
		}
	}
	if !concrete {
		return ErrUnpinnedPublicIssuer
	}
	if IsPublicIssuer(issuerURL) {
		repo, ok := segs["repo"]
		if !ok || strings.Contains(repo, "*") {
			return ErrUnpinnedPublicIssuer
		}
		parts := strings.Split(repo, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return ErrUnpinnedPublicIssuer
		}
	}
	return nil
}

// globMatch matches a pattern with '*' wildcards only (no regex).
func globMatch(pattern, value string) bool {
	px, vx := 0, 0
	starP, starV := -1, -1
	for vx < len(value) {
		if px < len(pattern) && pattern[px] == value[vx] {
			px++
			vx++
			continue
		}
		if px < len(pattern) && pattern[px] == '*' {
			starP, starV = px, vx
			px++
			continue
		}
		if starP >= 0 {
			px = starP + 1
			starV++
			vx = starV
			continue
		}
		return false
	}
	for px < len(pattern) && pattern[px] == '*' {
		px++
	}
	return px == len(pattern)
}

// pinClaimValue resolves a pin segment key to workload claim names.
func pinClaimNames(key string) []string {
	switch key {
	case "subject", "sub":
		return []string{"sub"}
	case "repo":
		return []string{"repository", "repo"}
	case "owner":
		return []string{"repository_owner", "owner"}
	case "ref":
		return []string{"ref"}
	case "environment":
		return []string{"environment"}
	case "workflow":
		return []string{"workflow"}
	case "audience":
		return []string{"aud"}
	}
	return []string{key}
}

func compileClaimFilter(jcs string) (*policyengine.Program, error) {
	trimmed := strings.TrimSpace(jcs)
	if trimmed == "" || trimmed == "{}" {
		return nil, nil
	}
	var doc struct {
		Expr string `json:"expr"`
	}
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return nil, fmt.Errorf("%w: invalid claim_filter_ast_jcs: %v", ErrInvalidInput, err)
	}
	if doc.Expr == "" {
		return nil, fmt.Errorf("%w: claim_filter_ast_jcs requires an expr", ErrInvalidInput)
	}
	prog, err := policyengine.CompileExpr(doc.Expr)
	if err != nil {
		return nil, err
	}
	return prog, nil
}
