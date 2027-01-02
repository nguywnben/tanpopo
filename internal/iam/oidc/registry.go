// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Multi-tenant OIDC federation registry (FEAT-061): resolves
// idp_federations rows by org/idp slug (PG definer locator), builds
// per-federation PKCE providers from discovery documents, enforces
// the OPERATOR role ceiling on group mappings, and gates
// enforce_sso_only behind a verified handshake (anti-lockout).
package oidc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Canonical federation errors (FEAT-061 catalogue).
var (
	ErrFederationNotFound          = errors.New("oidc: federation not found")
	ErrFederationDisabled          = errors.New("oidc: federation disabled")
	ErrRoleCeilingExceeded         = errors.New("oidc: role_ceiling_exceeded")
	ErrSSOHandshakeNotVerified     = errors.New("oidc: sso_handshake_not_verified")
	ErrHandshakeFailed             = errors.New("oidc: sso handshake failed")
	ErrSecretResolutionUnavailable = errors.New("oidc: federation secret resolution unavailable")
)

// Federation is an idp_federations row projection.
type Federation struct {
	ID                 string
	OrgID              string
	ProtocolKind       string
	Slug               string
	DisplayName        string
	IssuerURL          string
	SSOURL             string
	ACSURL             string
	ClientID           *string
	SecretCredentialID *string
	MetadataURL        *string
	PinnedCertSHA256s  []string
	GroupMappings      []GroupRoleMapping
	EnforceSSOOnly     bool
	HandshakeVerified  bool
	Enabled            bool
	Version            int64
	CreatedAtMs        int64
	UpdatedAtMs        int64
}

// ValidateFederationMappings enforces the tenant role ceiling: IdP
// mappings may never grant OPERATOR or INSTANCE/SYSTEM scope.
func ValidateFederationMappings(mappings []GroupRoleMapping) error {
	for _, m := range mappings {
		role := strings.ToUpper(strings.TrimSpace(m.RoleName))
		scopeType := strings.ToUpper(strings.TrimSpace(m.ScopeType))
		if role == rbac.RoleOperator || scopeType == rbac.ScopeInstance || scopeType == "SYSTEM" {
			return fmt.Errorf("%w: group %q maps to %s/%s", ErrRoleCeilingExceeded, m.Group, scopeType, role)
		}
		if !isValidCanonicalRole(role) {
			return fmt.Errorf("%w: invalid role %q for group %q", ErrInvalidOIDCConfig, m.RoleName, m.Group)
		}
	}
	return nil
}

// Registry resolves federations and builds providers.
type Registry struct {
	db           *sql.DB
	dialect      port.Dialect
	auth         *auth.LocalService
	audit        port.TxAuditSink
	secretLookup func(ctx context.Context, credentialID string) (string, error)
	egressPol    *egress.Policy
	hostResolver egress.HostResolver
	httpClient   *http.Client
	now          func() time.Time

	mu        sync.Mutex
	providers map[string]*Provider
}

// RegistryConfig configures the federation registry.
type RegistryConfig struct {
	DB           *sql.DB
	Auth         *auth.LocalService
	Audit        port.AuditSink
	SecretLookup func(ctx context.Context, credentialID string) (string, error)
	EgressPolicy *egress.Policy
	HostResolver egress.HostResolver
	HTTPClient   *http.Client
	Now          func() time.Time
}

// NewRegistry constructs a fail-closed registry.
func NewRegistry(cfg RegistryConfig) (*Registry, error) {
	if cfg.DB == nil || cfg.Auth == nil {
		return nil, fmt.Errorf("%w: DB and Auth service required", ErrInvalidOIDCConfig)
	}
	if cfg.HTTPClient != nil && cfg.HTTPClient.Transport == nil {
		return nil, fmt.Errorf("%w: custom HTTPClient requires non-nil Transport", ErrInvalidOIDCConfig)
	}
	var txAudit port.TxAuditSink
	if cfg.Audit != nil {
		var ok bool
		txAudit, ok = cfg.Audit.(port.TxAuditSink)
		if !ok {
			return nil, fmt.Errorf("%w: Audit must implement port.TxAuditSink", ErrInvalidOIDCConfig)
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Registry{
		db: cfg.DB, dialect: port.DetectDialect(context.Background(), cfg.DB),
		auth: cfg.Auth, audit: txAudit, secretLookup: cfg.SecretLookup,
		egressPol: cfg.EgressPolicy, hostResolver: cfg.HostResolver,
		httpClient: cfg.HTTPClient, now: nowFn, providers: map[string]*Provider{},
	}, nil
}

const federationColumns = `id, org_id, protocol_kind, slug, display_name, issuer_url, sso_url, acs_url,
	client_id, secret_credential_id, metadata_url, pinned_cert_sha256s_json, group_role_mappings_json,
	enforce_sso_only, handshake_verified, enabled, version, created_at_ms, updated_at_ms`

func scanFederation(row interface {
	Scan(dest ...any) error
}) (*Federation, error) {
	var f Federation
	var clientID, secretID, metadataURL sql.NullString
	var pinnedJSON, mappingsJSON string
	var enforce, handshake, enabled port.FlexBool
	err := row.Scan(&f.ID, &f.OrgID, &f.ProtocolKind, &f.Slug, &f.DisplayName, &f.IssuerURL, &f.SSOURL, &f.ACSURL,
		&clientID, &secretID, &metadataURL, &pinnedJSON, &mappingsJSON, &enforce, &handshake, &enabled, &f.Version, &f.CreatedAtMs, &f.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrFederationNotFound
	}
	if err != nil {
		return nil, err
	}
	if clientID.Valid {
		v := clientID.String
		f.ClientID = &v
	}
	if secretID.Valid {
		v := secretID.String
		f.SecretCredentialID = &v
	}
	if metadataURL.Valid {
		v := metadataURL.String
		f.MetadataURL = &v
	}
	_ = json.Unmarshal([]byte(pinnedJSON), &f.PinnedCertSHA256s)
	if f.PinnedCertSHA256s == nil {
		f.PinnedCertSHA256s = []string{}
	}
	_ = json.Unmarshal([]byte(mappingsJSON), &f.GroupMappings)
	if f.GroupMappings == nil {
		f.GroupMappings = []GroupRoleMapping{}
	}
	f.EnforceSSOOnly = bool(enforce)
	f.HandshakeVerified = bool(handshake)
	f.Enabled = bool(enabled)
	return &f, nil
}

// GetByID loads one federation (404 cross-org).
func (r *Registry) GetByID(ctx context.Context, orgID, id string) (*Federation, error) {
	return scanFederation(r.db.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT `+federationColumns+` FROM idp_federations WHERE org_id = ? AND id = ?`), orgID, id))
}

// List returns org federations.
func (r *Registry) List(ctx context.Context, orgID string) ([]*Federation, error) {
	rows, err := r.db.QueryContext(ctx, port.Rebind(r.dialect,
		`SELECT `+federationColumns+` FROM idp_federations WHERE org_id = ? ORDER BY created_at_ms, id`), orgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*Federation{}
	for rows.Next() {
		f, err := scanFederation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ResolveBySlug locates a federation pre-auth by org/idp slug. PG uses
// the tanpopo_resolve_saml_idp definer (no tenant GUC); SQLite uses a
// scoped join. Disabled federations fail closed.
func (r *Registry) ResolveBySlug(ctx context.Context, orgSlug, idpSlug string) (*Federation, error) {
	orgSlug = strings.TrimSpace(orgSlug)
	idpSlug = strings.TrimSpace(idpSlug)
	if orgSlug == "" || idpSlug == "" {
		return nil, ErrFederationNotFound
	}
	var orgID, idpID string
	if r.dialect == port.DialectPostgres {
		err := r.db.QueryRowContext(ctx,
			`SELECT org_id, idp_id FROM tanpopo.tanpopo_resolve_saml_idp($1, $2)`, orgSlug, idpSlug,
		).Scan(&orgID, &idpID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFederationNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("oidc: resolve federation: %w", err)
		}
	} else {
		err := r.db.QueryRowContext(ctx, `
			SELECT f.org_id, f.id FROM idp_federations f
			JOIN organizations o ON o.id = f.org_id
			WHERE o.slug = ? AND f.slug = ? AND o.status = 'ACTIVE' LIMIT 1`, orgSlug, idpSlug,
		).Scan(&orgID, &idpID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFederationNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("oidc: resolve federation: %w", err)
		}
	}
	fed, err := r.GetByID(ctx, orgID, idpID)
	if err != nil {
		return nil, err
	}
	if !fed.Enabled {
		return nil, ErrFederationDisabled
	}
	return fed, nil
}

// ResolveOrgBySlug locates an org id pre-auth (login disambiguation).
func (r *Registry) ResolveOrgBySlug(ctx context.Context, orgSlug string) (string, error) {
	orgSlug = strings.TrimSpace(orgSlug)
	if orgSlug == "" {
		return "", ErrFederationNotFound
	}
	if r.dialect == port.DialectPostgres {
		var orgID, idpID string
		err := r.db.QueryRowContext(ctx,
			`SELECT org_id, idp_id FROM tanpopo.tanpopo_resolve_saml_idp($1, $2)`, orgSlug, "",
		).Scan(&orgID, &idpID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrFederationNotFound
		}
		if err != nil {
			return "", err
		}
		return orgID, nil
	}
	var orgID string
	err := r.db.QueryRowContext(ctx,
		`SELECT id FROM organizations WHERE slug = ? AND status = 'ACTIVE' LIMIT 1`, orgSlug).Scan(&orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrFederationNotFound
	}
	return orgID, err
}

type discoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
}

// isLoopbackHost reports whether the URL host is localhost/loopback-IP.
func isLoopbackHost(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (r *Registry) guardedClientFor(rawURL string) (*http.Client, error) {
	if r.httpClient != nil {
		return r.httpClient, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid issuer URL %q", ErrInvalidOIDCConfig, rawURL)
	}
	var pol egress.Policy
	if r.egressPol != nil {
		pol = *r.egressPol
	} else {
		pol = egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: false, RequireTLS: !isLoopbackHost(u)}
	}
	return egress.NewGuardedHTTPClient(egress.ClientConfig{
		Policy: pol, Timeout: 10 * time.Second, Resolver: r.hostResolver, DenyCrossOriginRedirects: true,
	})
}

func (r *Registry) fetchJSON(ctx context.Context, rawURL string, limit int64, dest any) error {
	client, err := r.guardedClientFor(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("issuer endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(body)) > limit {
		return fmt.Errorf("issuer response exceeds size bound")
	}
	return json.Unmarshal(body, dest)
}

func (r *Registry) discover(ctx context.Context, fed *Federation) (*discoveryDoc, error) {
	issuer := strings.TrimRight(strings.TrimSpace(fed.IssuerURL), "/")
	var doc discoveryDoc
	if err := r.fetchJSON(ctx, issuer+"/.well-known/openid-configuration", 64*1024, &doc); err != nil {
		return nil, fmt.Errorf("%w: discovery fetch failed: %v", ErrHandshakeFailed, err)
	}
	if strings.TrimRight(doc.Issuer, "/") != issuer {
		return nil, fmt.Errorf("%w: discovery issuer mismatch", ErrHandshakeFailed)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return nil, fmt.Errorf("%w: discovery document incomplete", ErrHandshakeFailed)
	}
	return &doc, nil
}

// VerifyHandshake probes discovery + JWKS reachability. Success means
// the admin may mark handshake_verified (and only then enforce SSO).
func (r *Registry) VerifyHandshake(ctx context.Context, fed *Federation) error {
	doc, err := r.discover(ctx, fed)
	if err != nil {
		return err
	}
	var jwks struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := r.fetchJSON(ctx, doc.JWKSURI, 1<<20, &jwks); err != nil {
		return fmt.Errorf("%w: JWKS fetch failed: %v", ErrHandshakeFailed, err)
	}
	if len(jwks.Keys) == 0 {
		return fmt.Errorf("%w: JWKS contains no keys", ErrHandshakeFailed)
	}
	return nil
}

// CheckSSOGate blocks SSO login attempts on unverified enforce-sso-only
// federations (422 sso_handshake_not_verified).
func CheckSSOGate(fed *Federation) error {
	if fed != nil && fed.EnforceSSOOnly && !fed.HandshakeVerified {
		return ErrSSOHandshakeNotVerified
	}
	return nil
}

// ProviderFor builds (or reuses) the PKCE provider for a federation.
func (r *Registry) ProviderFor(ctx context.Context, fed *Federation, redirectURI string) (*Provider, error) {
	if fed == nil {
		return nil, ErrFederationNotFound
	}
	if !fed.Enabled {
		return nil, ErrFederationDisabled
	}
	if fed.ProtocolKind != "" && fed.ProtocolKind != "OIDC_PKCE" {
		return nil, fmt.Errorf("%w: federation protocol %q is not OIDC", ErrInvalidOIDCConfig, fed.ProtocolKind)
	}
	if err := ValidateFederationMappings(fed.GroupMappings); err != nil {
		return nil, err
	}
	cacheKey := fed.ID + "|" + fmt.Sprint(fed.Version) + "|" + redirectURI
	r.mu.Lock()
	if p, ok := r.providers[cacheKey]; ok {
		r.mu.Unlock()
		return p, nil
	}
	r.mu.Unlock()

	doc, err := r.discover(ctx, fed)
	if err != nil {
		return nil, err
	}
	clientID := ""
	if fed.ClientID != nil {
		clientID = *fed.ClientID
	}
	if clientID == "" {
		return nil, fmt.Errorf("%w: federation client_id is required for OIDC", ErrInvalidOIDCConfig)
	}
	secret := ""
	if fed.SecretCredentialID != nil && strings.TrimSpace(*fed.SecretCredentialID) != "" {
		if r.secretLookup == nil {
			return nil, ErrSecretResolutionUnavailable
		}
		secret, err = r.secretLookup(ctx, *fed.SecretCredentialID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSecretResolutionUnavailable, err)
		}
	}
	provider, err := NewProvider(Config{
		OrgID: fed.OrgID, Issuer: fed.IssuerURL, ClientID: clientID, ClientSecret: secret,
		RedirectURI: redirectURI, AuthorizationEndpoint: doc.AuthorizationEndpoint,
		TokenEndpoint: doc.TokenEndpoint, JWKSURI: doc.JWKSURI, UserInfoEndpoint: doc.UserInfoEndpoint,
		Scopes: []string{"openid", "email", "profile"}, GroupsClaim: "groups",
		GroupMappings: fed.GroupMappings, AllowOperatorRole: false, RequireGroupsMatch: false,
		DB: r.db, Auth: r.auth, AuditSink: r.audit, HTTPClient: r.httpClient,
		EgressPolicy: r.egressPol, HostResolver: r.hostResolver, Now: r.now,
	})
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.providers[cacheKey] = provider
	r.mu.Unlock()
	return provider, nil
}
