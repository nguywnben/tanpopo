// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Scoped admin API tokens (FEAT-065 / BR-065-01..03, ADR-CAND-27): personal
// access tokens (pat_tp_*) and service-account keys (sak_tp_*) over
// admin_api_tokens SHA-256 hashes, with CIDR allowlists, <= 365d TTL,
// dual-valid grace rotation, live owner-RBAC intersection at verify time,
// AUTH-07 plane exclusion vs vk_tp_*/scim_tp_*, and TombstoneWitness
// CREDENTIAL_REVOKED recording on revocation (LC-04).

// Client-IP context plumbing for bearer verification: the admin server's
// authenticate path stamps the TCP peer IP so CIDR allowlists can be
// enforced inside VerifyToken without changing the verifier signature.
type clientIPCtxKey struct{}

// WithClientIP returns a context carrying the verified client IP.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPCtxKey{}, ip)
}

// ClientIPFromContext extracts the stamped client IP ("" when absent).
func ClientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(clientIPCtxKey{}).(string); ok {
		return v
	}
	return ""
}

const (
	TokenKindPAT = "PAT"
	TokenKindSAK = "SAK"

	TokenStateIssuedActive  = "ISSUED_ACTIVE"
	TokenStateRotatingGrace = "ROTATING_GRACE"
	TokenStateSuspended     = "SUSPENDED"
	TokenStateExpired       = "EXPIRED"
	TokenStateRevoked       = "REVOKED"

	defaultTokenTTLMs      = 90 * 24 * 60 * 60 * 1000
	maxTokenTTLMs          = 365 * 24 * 60 * 60 * 1000
	defaultRotationGraceMs = 10 * 60 * 1000
	minRotationGraceMs     = 60 * 1000
	maxRotationGraceMs     = 72 * 60 * 60 * 1000
)

var (
	ErrPrivilegeEscalationDenied = errors.New("auth: privilege_escalation_denied")
	ErrTokenCIDRDenied           = errors.New("auth: token_cidr_denied")
	ErrTokenExpired              = errors.New("auth: credential_expired_non_renewable")
	ErrTokenRevoked              = errors.New("auth: credential_revoked_irreversible")
	ErrTokenNotFound             = errors.New("auth: admin_api_token_not_found")
	ErrTTLExceedsCeiling         = errors.New("auth: ttl_exceeds_ceiling")
)

// TokenRecord is the safe projection of one admin_api_tokens row.
type TokenRecord struct {
	ID               string   `json:"id"`
	OrgID            *string  `json:"org_id"`
	PrincipalID      string   `json:"principal_id"`
	ScopeKind        string   `json:"scope_kind"`
	Kind             string   `json:"token_kind"`
	Name             string   `json:"name"`
	Prefix           string   `json:"prefix"`
	LastFour         string   `json:"last_four"`
	State            string   `json:"state"`
	ScopedRoles      []string `json:"scoped_roles"`
	ScopedProjectIDs []string `json:"scoped_project_ids"`
	CIDRs            []string `json:"cidr_allowlist"`
	ExpiresAtMs      int64    `json:"expires_at_ms"`
	LastUsedAtMs     *int64   `json:"last_used_at_ms,omitempty"`
	RevokedAtMs      *int64   `json:"revoked_at_ms,omitempty"`
	CreatedAtMs      int64    `json:"created_at_ms"`
	Version          int64    `json:"version"`
}

// CreatedToken returns the record plus the one-time plaintext secret.
type CreatedToken struct {
	Record    TokenRecord `json:"record"`
	Plaintext string      `json:"plaintext_token_once"`
}

// CreateTokenParams configures PAT/SAK minting. Actor is the authenticated
// caller; OwnerPrincipalID is forced to the actor for PATs.
type CreateTokenParams struct {
	Actor            *rbac.Actor
	OwnerPrincipalID string
	Kind             string
	Name             string
	ScopedRoles      []string
	ScopedProjectIDs []string
	CIDRs            []string
	TTLMs            int64
}

type tokenRow struct {
	TokenRecord
	digest     []byte
	ownerKind  string
	ownerOrgID *string
}

const tokenColumns = `t.id, t.org_id, t.principal_id, t.scope_kind, t.token_kind, t.name, t.token_prefix, t.last_four, t.token_sha256, t.scoped_roles_json, t.scoped_project_ids_json, t.cidr_allowlist_json, t.state, t.expires_at_ms, t.last_used_at_ms, t.revoked_at_ms, t.created_at_ms, t.version, p.kind, p.org_id`

func scanTokenRow(row interface{ Scan(...any) error }) (*tokenRow, error) {
	var (
		r            tokenRow
		orgNS        sql.NullString
		ownerOrgNS   sql.NullString
		rolesJSON    string
		projectsJSON string
		cidrsJSON    string
		lastUsed     sql.NullInt64
		revokedAt    sql.NullInt64
	)
	if err := row.Scan(&r.ID, &orgNS, &r.PrincipalID, &r.ScopeKind, &r.Kind, &r.Name, &r.Prefix, &r.LastFour, &r.digest, &rolesJSON, &projectsJSON, &cidrsJSON, &r.State, &r.ExpiresAtMs, &lastUsed, &revokedAt, &r.CreatedAtMs, &r.Version, &r.ownerKind, &ownerOrgNS); err != nil {
		return nil, err
	}
	if orgNS.Valid {
		v := orgNS.String
		r.OrgID = &v
	}
	if ownerOrgNS.Valid {
		v := ownerOrgNS.String
		r.ownerOrgID = &v
	}
	if lastUsed.Valid {
		v := lastUsed.Int64
		r.LastUsedAtMs = &v
	}
	if revokedAt.Valid {
		v := revokedAt.Int64
		r.RevokedAtMs = &v
	}
	r.ScopedRoles = decodeJSONStringSlice(rolesJSON)
	r.ScopedProjectIDs = decodeJSONStringSlice(projectsJSON)
	r.CIDRs = decodeJSONStringSlice(cidrsJSON)
	return &r, nil
}

func decodeJSONStringSlice(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func encodeJSONStringSlice(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func canonicalCIDRs(cidrs []string) ([]string, error) {
	out := make([]string, 0, len(cidrs))
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		_, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid CIDR %q", port.ErrInvalidInput, c)
		}
		out = append(out, ipnet.String())
	}
	return out, nil
}

func ipAllowedByCIDRs(clientIP string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return false
	}
	for _, c := range cidrs {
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

func actorRoleNames(actor *rbac.Actor) map[string]bool {
	out := map[string]bool{}
	if actor == nil {
		return out
	}
	for _, b := range actor.Bindings {
		out[b.RoleName] = true
	}
	return out
}

func actorProjectScopeIDs(actor *rbac.Actor) (map[string]bool, bool) {
	// Returns (project ids, restrictedToProjects).
	ids := map[string]bool{}
	restricted := false
	hasBroader := false
	if actor == nil {
		return ids, true
	}
	for _, b := range actor.Bindings {
		switch b.ScopeType {
		case rbac.ScopeProject:
			ids[b.ScopeID] = true
		case rbac.ScopeOrg, rbac.ScopeInstance:
			hasBroader = true
		}
	}
	restricted = !hasBroader && len(ids) > 0
	return ids, restricted
}

// CreateToken mints a scoped PAT/SAK. Privilege escalation (scopes beyond the
// actor's live roles/projects) fails closed with
// ErrPrivilegeEscalationDenied (BR-065-02).
func (s *LocalService) CreateToken(ctx context.Context, params CreateTokenParams) (*CreatedToken, error) {
	if params.Actor == nil || strings.TrimSpace(params.Actor.PrincipalID) == "" {
		return nil, ErrUnauthenticated
	}
	if params.Actor.CredentialPlane == rbac.CredentialPlaneDataVirtual {
		return nil, ErrInvalidCredentialPlane
	}
	kind := strings.ToUpper(strings.TrimSpace(params.Kind))
	if kind != TokenKindPAT && kind != TokenKindSAK {
		return nil, fmt.Errorf("%w: token_kind must be PAT or SAK", port.ErrInvalidInput)
	}
	name := strings.TrimSpace(params.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: token name required", port.ErrInvalidInput)
	}
	ttlMs := params.TTLMs
	if ttlMs <= 0 {
		ttlMs = defaultTokenTTLMs
	}
	if ttlMs > maxTokenTTLMs {
		return nil, ErrTTLExceedsCeiling
	}
	cidrs, err := canonicalCIDRs(params.CIDRs)
	if err != nil {
		return nil, err
	}
	if len(params.ScopedRoles) == 0 {
		// An empty scope would verify with zero bindings (fail-closed but
		// a dead credential); reject at mint instead of issuing it.
		return nil, fmt.Errorf("%w: scoped_roles must name at least one role", port.ErrInvalidInput)
	}
	// Privilege fence (BR-065-02): requested scopes must live inside the
	// token OWNER's live roles (for PATs owner == actor; for SAKs the
	// service principal's bindings cap the token, intersected again at
	// verify time). Roles outside the owner's live set are escalation.
	// Resolved after owner identification below via ownerRoleNames.
	for _, role := range params.ScopedRoles {
		if !rbac.IsValidRole(role) {
			return nil, fmt.Errorf("%w: unknown scoped role %q", port.ErrInvalidInput, role)
		}
	}
	if projectIDs, restricted := actorProjectScopeIDs(params.Actor); restricted && kind == TokenKindPAT {
		for _, pid := range params.ScopedProjectIDs {
			if !projectIDs[pid] {
				return nil, ErrPrivilegeEscalationDenied
			}
		}
	}

	ownerID := strings.TrimSpace(params.OwnerPrincipalID)
	if kind == TokenKindPAT {
		ownerID = params.Actor.PrincipalID
	}
	if ownerID == "" {
		return nil, fmt.Errorf("%w: owner principal required", port.ErrInvalidInput)
	}

	// Owner-role fence: scoped roles must exist in the owner's live bindings.
	if len(params.ScopedRoles) > 0 {
		ownerOrg, oerr := s.resolveOwnerOrgID(ctx, ownerID)
		if oerr != nil {
			return nil, oerr
		}
		ownerBindings, _, berr := s.loadBindings(ctx, ownerID, ownerOrg)
		if berr != nil {
			return nil, fmt.Errorf("auth: load owner bindings for token fence: %w", berr)
		}
		ownerRoles := map[string]bool{}
		for _, b := range ownerBindings {
			ownerRoles[b.RoleName] = true
		}
		for _, role := range params.ScopedRoles {
			if !ownerRoles[role] {
				return nil, ErrPrivilegeEscalationDenied
			}
		}
	}

	// Org fence: non-operator actors mint only for owners in their own org
	// (SYSTEM owners are operator-only). Prevents cross-tenant token plants.
	{
		ownerOrg, oerr := s.resolveOwnerOrgID(ctx, ownerID)
		if oerr != nil {
			return nil, oerr
		}
		isOperator := false
		for _, b := range params.Actor.Bindings {
			if b.RoleName == rbac.RoleOperator && b.ScopeType == rbac.ScopeInstance {
				isOperator = true
			}
		}
		if !isOperator {
			actorOrg := tokenScopeOrgForActor(params.Actor)
			mismatch := (ownerOrg == nil) != (actorOrg == nil) ||
				(ownerOrg != nil && actorOrg != nil && *ownerOrg != *actorOrg)
			if mismatch {
				return nil, ErrTokenNotFound
			}
		}
	}

	now := s.nowMs()
	created, err := s.mintTokenRow(ctx, mintTokenSpec{
		OwnerPrincipalID: ownerID, Kind: kind, Name: name,
		ScopedRoles: params.ScopedRoles, ScopedProjectIDs: params.ScopedProjectIDs,
		CIDRs: cidrs, ExpiresAtMs: now + ttlMs, Now: now,
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, created.Record.OrgID, "PRINCIPAL", params.Actor.PrincipalID, "auth.token_created", "admin_api_token", created.Record.ID,
		fmt.Sprintf(`{"token_kind":%q}`, kind))
	return created, nil
}

type mintTokenSpec struct {
	OwnerPrincipalID string
	Kind             string
	Name             string
	ScopedRoles      []string
	ScopedProjectIDs []string
	CIDRs            []string
	ExpiresAtMs      int64
	Now              int64
}

func (s *LocalService) mintTokenRow(ctx context.Context, spec mintTokenSpec) (*CreatedToken, error) {
	// Resolve the owner plane first (org + live flags), then mint inside it.
	orgID, err := s.resolveOwnerOrgID(ctx, spec.OwnerPrincipalID)
	if err != nil {
		return nil, err
	}
	ownerFlags, err := s.loadPrincipalFlags(ctx, spec.OwnerPrincipalID, orgID)
	if err != nil {
		return nil, err
	}
	if ownerFlags.Status != PrincipalStatusActive {
		return nil, ErrPrincipalInactive
	}
	if spec.Kind == TokenKindSAK && ownerFlags.Kind != PrincipalKindAdminServiceToken {
		return nil, fmt.Errorf("%w: SAK owner must be an ADMIN_SERVICE_TOKEN principal", port.ErrInvalidInput)
	}
	if spec.Kind == TokenKindPAT && ownerFlags.Kind == PrincipalKindAdminServiceToken {
		return nil, fmt.Errorf("%w: PAT owner cannot be a service principal", port.ErrInvalidInput)
	}
	scopeKind, orgKey := scopeForOrg(orgID)

	rawRand, err := randomURLToken(32)
	if err != nil {
		return nil, err
	}
	prefixScheme := "pat_tp_"
	if spec.Kind == TokenKindSAK {
		prefixScheme = "sak_tp_"
	}
	plaintext := prefixScheme + rawRand
	tokenPrefix := plaintext
	if len(tokenPrefix) > 24 {
		tokenPrefix = plaintext[:24]
	}
	lastFour := plaintext[len(plaintext)-4:]
	digest := sha256.Sum256([]byte(plaintext))

	rawID, err := idgen.New(idgen.PrefixPrincipal)
	if err != nil {
		return nil, err
	}
	tokenID := "tok_" + rawID[len(idgen.PrefixPrincipal)+1:]

	err = s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		var orgVal any
		if orgID != nil {
			orgVal = *orgID
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO admin_api_tokens (
				id, org_id, org_key, principal_id, scope_kind, token_kind, name,
				token_prefix, last_four, token_sha256,
				scoped_roles_json, scoped_project_ids_json, cidr_allowlist_json,
				state, expires_at_ms, last_used_at_ms, revoked_at_ms, version, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, 1, ?, ?)`),
			tokenID, orgVal, orgKey, spec.OwnerPrincipalID, scopeKind, spec.Kind, spec.Name,
			tokenPrefix, lastFour, digest[:],
			encodeJSONStringSlice(spec.ScopedRoles), encodeJSONStringSlice(spec.ScopedProjectIDs), encodeJSONStringSlice(spec.CIDRs),
			TokenStateIssuedActive, spec.ExpiresAtMs, spec.Now, spec.Now,
		); err != nil {
			return fmt.Errorf("auth: insert admin API token: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rec := TokenRecord{
		ID: tokenID, OrgID: orgID, PrincipalID: spec.OwnerPrincipalID, ScopeKind: scopeKind,
		Kind: spec.Kind, Name: spec.Name, Prefix: tokenPrefix, LastFour: lastFour,
		State: TokenStateIssuedActive, ScopedRoles: orEmptyStrings(spec.ScopedRoles),
		ScopedProjectIDs: orEmptyStrings(spec.ScopedProjectIDs), CIDRs: orEmptyStrings(spec.CIDRs),
		ExpiresAtMs: spec.ExpiresAtMs, CreatedAtMs: spec.Now, Version: 1,
	}
	return &CreatedToken{Record: rec, Plaintext: plaintext}, nil
}

func orEmptyStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// resolveOwnerOrgID finds a principal's org (nil for SYSTEM) across planes.
func (s *LocalService) resolveOwnerOrgID(ctx context.Context, principalID string) (*string, error) {
	probe := func(orgID *string) (string, bool, error) {
		q := port.Rebind(s.dialect, `SELECT COALESCE(org_id,'') FROM principals WHERE id = ?`)
		var orgNS sql.NullString
		var err error
		if s.dialect != port.DialectPostgres {
			err = s.db.QueryRowContext(ctx, q, principalID).Scan(&orgNS)
		} else {
			tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if txErr != nil {
				return "", false, txErr
			}
			defer func() { _ = tx.Rollback() }()
			if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
				return "", false, err
			}
			err = tx.QueryRowContext(ctx, q, principalID).Scan(&orgNS)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return orgNS.String, true, nil
	}
	orgStr, found, err := probe(nil)
	if err != nil {
		return nil, err
	}
	if found {
		if orgStr == "" {
			return nil, nil
		}
		return &orgStr, nil
	}
	orgIDs, err := s.listAllOrgIDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, oid := range orgIDs {
		orgCopy := oid
		orgStr, found, err := probe(&orgCopy)
		if err != nil {
			return nil, err
		}
		if found {
			if orgStr == "" {
				return nil, nil
			}
			return &orgStr, nil
		}
	}
	return nil, ErrTokenNotFound
}

// loadPrincipalFlagsAnywhere scans SYSTEM then each org plane for flags.
func (s *LocalService) loadPrincipalFlagsAnywhere(ctx context.Context, principalID string) (*principalFlags, error) {
	if flags, err := s.loadPrincipalFlags(ctx, principalID, nil); err == nil {
		return flags, nil
	}
	orgIDs, err := s.listAllOrgIDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, oid := range orgIDs {
		orgCopy := oid
		if flags, err := s.loadPrincipalFlags(ctx, principalID, &orgCopy); err == nil {
			return flags, nil
		}
	}
	return nil, ErrTokenNotFound
}

const tokenJoinSelect = `SELECT ` + tokenColumns + ` FROM admin_api_tokens t JOIN principals p ON p.id = t.principal_id WHERE t.token_sha256 = ?`

// VerifyToken authenticates a pat_tp_*/sak_tp_* bearer token (BR-065-01):
// hash lookup, state/expiry/CIDR fencing, live owner status, and live RBAC
// intersection. Returns the intersected actor (ADMIN_SERVICE_TOKEN plane).
func (s *LocalService) VerifyToken(ctx context.Context, rawToken, clientIP string) (*rbac.Actor, *TokenRecord, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, "pat_tp_") && !strings.HasPrefix(rawToken, "sak_tp_") {
		return nil, nil, ErrInvalidCredentialPlane
	}
	digest := sha256.Sum256([]byte(rawToken))
	row, err := s.loadTokenByDigest(ctx, digest[:])
	if err != nil {
		return nil, nil, err
	}
	now := s.nowMs()
	if row.State == TokenStateRevoked || row.RevokedAtMs != nil {
		return nil, nil, ErrTokenRevoked
	}
	if row.State == TokenStateSuspended {
		return nil, nil, ErrTokenRevoked
	}
	if row.State == TokenStateExpired || now >= row.ExpiresAtMs {
		s.markTokenExpiredBestEffort(ctx, row, now)
		return nil, nil, ErrTokenExpired
	}
	if !ipAllowedByCIDRs(clientIP, row.CIDRs) {
		return nil, nil, ErrTokenCIDRDenied
	}
	// Live owner status + bindings intersection (BR-065-02).
	flags, err := s.loadPrincipalFlags(ctx, row.PrincipalID, row.OrgID)
	if err != nil {
		return nil, nil, ErrTokenRevoked
	}
	if flags.Status != PrincipalStatusActive {
		return nil, nil, ErrPrincipalInactive
	}
	liveBindings, _, err := s.loadBindings(ctx, row.PrincipalID, row.OrgID)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: reload token owner bindings: %w", err)
	}
	allowedRoles := map[string]bool{}
	for _, r := range row.ScopedRoles {
		allowedRoles[r] = true
	}
	allowedProjects := map[string]bool{}
	for _, p := range row.ScopedProjectIDs {
		allowedProjects[p] = true
	}
	var intersected []rbac.RoleBinding
	for _, b := range liveBindings {
		if !allowedRoles[b.RoleName] {
			continue
		}
		if len(allowedProjects) > 0 {
			// Project-scoped token: bindings broader than PROJECT scope
			// (ORG / INSTANCE) never pass through — the token's declared
			// scope is the intersection, not the union (BR-065-02).
			if b.ScopeType != rbac.ScopeProject || !allowedProjects[b.ScopeID] {
				continue
			}
		}
		intersected = append(intersected, b)
	}
	s.touchTokenLastUsedBestEffort(ctx, row, now)
	actor := &rbac.Actor{
		PrincipalID:     row.PrincipalID,
		SessionOrgID:    row.OrgID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        intersected,
	}
	rec := row.TokenRecord
	return actor, &rec, nil
}

func (s *LocalService) loadTokenByDigest(ctx context.Context, digest []byte) (*tokenRow, error) {
	loadInTx := func(tx *sql.Tx) (*tokenRow, error) {
		row, err := scanTokenRow(tx.QueryRowContext(ctx, port.Rebind(s.dialect, tokenJoinSelect), digest))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTokenNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("auth: load admin API token: %w", err)
		}
		return row, nil
	}
	if s.dialect != port.DialectPostgres {
		return s.loadTokenByDigestSQLite(ctx, digest)
	}
	// PG definer path first: plain tx, deliberately no org GUC (the
	// function rejects tenant-scoped txs and branches on pool identity),
	// mirroring resolveSessionByDigest. The locator is a pure identity
	// map; the full row loads through the scoped loader below.
	{
		tx, txErr := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if txErr == nil {
			var tokenID, scopeKind, principalID string
			var orgNS sql.NullString
			err := tx.QueryRowContext(ctx, `SELECT token_id, scope_kind, org_id, principal_id FROM tanpopo_resolve_admin_token($1) LIMIT 1`, digest).
				Scan(&tokenID, &scopeKind, &orgNS, &principalID)
			_ = tx.Rollback()
			if err == nil {
				var orgCopy *string
				if orgNS.Valid {
					v := orgNS.String
					orgCopy = &v
				}
				if row, lerr := s.loadTokenByID(ctx, orgCopy, tokenID); lerr == nil {
					return row, nil
				}
			}
		}
	}
	// Fallback (single-pool Mode A): SYSTEM (ops) plane first, then each
	// org plane over a cached org list.
	tryScope := func(orgID *string) (*tokenRow, error) {
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
		if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
			return nil, err
		}
		return loadInTx(tx)
	}
	if row, err := tryScope(nil); err == nil {
		return row, nil
	}
	orgIDs, err := s.listAllOrgIDsCached(ctx)
	if err != nil {
		return nil, ErrTokenNotFound
	}
	for _, oid := range orgIDs {
		orgCopy := oid
		if row, err := tryScope(&orgCopy); err == nil {
			return row, nil
		}
	}
	return nil, ErrTokenNotFound
}

func (s *LocalService) loadTokenByDigestSQLite(ctx context.Context, digest []byte) (*tokenRow, error) {
	row, err := scanTokenRow(s.db.QueryRowContext(ctx, tokenJoinSelect, digest))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTokenNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load admin API token: %w", err)
	}
	return row, nil
}

func (s *LocalService) markTokenExpiredBestEffort(ctx context.Context, row *tokenRow, now int64) {
	_ = s.withMFATx(ctx, row.OrgID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_api_tokens SET state = ?, updated_at_ms = ? WHERE id = ? AND state IN (?, ?)`),
			TokenStateExpired, now, row.ID, TokenStateIssuedActive, TokenStateRotatingGrace)
		return err
	})
}

func (s *LocalService) touchTokenLastUsedBestEffort(ctx context.Context, row *tokenRow, now int64) {
	_ = s.withMFATx(ctx, row.OrgID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_api_tokens SET last_used_at_ms = ?, updated_at_ms = ? WHERE id = ?`), now, now, row.ID)
		return err
	})
}

// loadTokenByIDScoped loads one token inside the actor's plane scope.
func (s *LocalService) loadTokenByID(ctx context.Context, orgID *string, tokenID string) (*tokenRow, error) {
	q := port.Rebind(s.dialect, strings.Replace(tokenJoinSelect, "t.token_sha256 = ?", "t.id = ?", 1))
	if s.dialect != port.DialectPostgres {
		row, err := scanTokenRow(s.db.QueryRowContext(ctx, q, tokenID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTokenNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("auth: load admin API token: %w", err)
		}
		return row, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	row, serr := scanTokenRow(tx.QueryRowContext(ctx, q, tokenID))
	if errors.Is(serr, sql.ErrNoRows) {
		return nil, ErrTokenNotFound
	}
	if serr != nil {
		return nil, fmt.Errorf("auth: load admin API token: %w", serr)
	}
	return row, nil
}

func tokenScopeOrgForActor(actor *rbac.Actor) *string {
	if actor == nil {
		return nil
	}
	if actor.SessionOrgID != nil {
		v := *actor.SessionOrgID
		return &v
	}
	for _, b := range actor.Bindings {
		if b.OrgID != nil {
			v := *b.OrgID
			return &v
		}
	}
	return nil
}

func actorMayManageToken(actor *rbac.Actor, row *tokenRow) bool {
	if actor == nil || row == nil {
		return false
	}
	for _, b := range actor.Bindings {
		if b.ScopeType == rbac.ScopeInstance && b.RoleName == rbac.RoleOperator {
			return true
		}
	}
	if row.PrincipalID == actor.PrincipalID {
		return true // own PAT lifecycle
	}
	// Org admins manage tokens in their org (handler RBAC action also gates).
	if row.OrgID != nil && actor.SessionOrgID != nil && *row.OrgID == *actor.SessionOrgID {
		for _, b := range actor.Bindings {
			if b.RoleName == rbac.RoleOrgOwner && b.ScopeType == rbac.ScopeOrg {
				return true
			}
		}
	}
	return false
}

// RotateToken mints a replacement token and places the predecessor into
// ROTATING_GRACE dual-validity until now+grace (clamped 60s..72h, default
// 10m). The predecessor row's expiry becomes the grace end.
func (s *LocalService) RotateToken(ctx context.Context, actor *rbac.Actor, tokenID string, graceMs int64, ttlMs int64) (*CreatedToken, error) {
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return nil, fmt.Errorf("%w: token_id required", port.ErrInvalidInput)
	}
	orgID := tokenScopeOrgForActor(actor)
	row, err := s.loadTokenByID(ctx, orgID, tokenID)
	if err != nil {
		// OPERATOR cross-plane retry.
		if orgID != nil {
			row, err = s.loadTokenByID(ctx, nil, tokenID)
		}
		if err != nil {
			return nil, err
		}
	}
	if !actorMayManageToken(actor, row) {
		return nil, ErrTokenNotFound
	}
	now := s.nowMs()
	if row.State == TokenStateRevoked {
		return nil, ErrTokenRevoked
	}
	if row.State == TokenStateExpired || now >= row.ExpiresAtMs {
		return nil, ErrTokenExpired
	}
	if graceMs <= 0 {
		graceMs = defaultRotationGraceMs
	}
	if graceMs < minRotationGraceMs {
		graceMs = minRotationGraceMs
	}
	if graceMs > maxRotationGraceMs {
		graceMs = maxRotationGraceMs
	}
	newTTL := ttlMs
	if newTTL <= 0 {
		newTTL = row.ExpiresAtMs - now
		if newTTL <= 0 {
			newTTL = defaultTokenTTLMs
		}
	}
	if newTTL > maxTokenTTLMs {
		return nil, ErrTTLExceedsCeiling
	}
	created, err := s.mintTokenRow(ctx, mintTokenSpec{
		OwnerPrincipalID: row.PrincipalID, Kind: row.Kind, Name: row.Name,
		ScopedRoles: row.ScopedRoles, ScopedProjectIDs: row.ScopedProjectIDs,
		CIDRs: row.CIDRs, ExpiresAtMs: now + newTTL, Now: now,
	})
	if err != nil {
		return nil, err
	}
	graceEnd := now + graceMs
	err = s.withMFATx(ctx, row.OrgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_api_tokens SET state = ?, expires_at_ms = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ? AND state IN (?, ?)`),
			TokenStateRotatingGrace, graceEnd, now, row.ID, TokenStateIssuedActive, TokenStateRotatingGrace); err != nil {
			return fmt.Errorf("auth: place predecessor into rotation grace: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, row.OrgID, "PRINCIPAL", actor.PrincipalID, "auth.token_rotated", "admin_api_token", row.ID, `{}`)
	return created, nil
}

// RevokeToken permanently revokes one token and records a
// TombstoneWitness CREDENTIAL_REVOKED entry when witness keying is set.
func (s *LocalService) RevokeToken(ctx context.Context, actor *rbac.Actor, tokenID string) (*TokenRecord, error) {
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return nil, fmt.Errorf("%w: token_id required", port.ErrInvalidInput)
	}
	orgID := tokenScopeOrgForActor(actor)
	row, err := s.loadTokenByID(ctx, orgID, tokenID)
	if err != nil && orgID != nil {
		row, err = s.loadTokenByID(ctx, nil, tokenID)
	}
	if err != nil {
		return nil, err
	}
	if !actorMayManageToken(actor, row) {
		return nil, ErrTokenNotFound
	}
	if row.State == TokenStateRevoked {
		return nil, ErrTokenRevoked
	}
	now := s.nowMs()
	err = s.withMFATx(ctx, row.OrgID, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_api_tokens SET state = ?, revoked_at_ms = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ? AND state <> ?`),
			TokenStateRevoked, now, now, row.ID, TokenStateRevoked); err != nil {
			return fmt.Errorf("auth: revoke admin API token: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.recordCredentialRevoked(ctx, row.Kind, row.ID, row.PrincipalID, row.OrgID, now); err != nil {
		return nil, err
	}
	out := row.TokenRecord
	out.State = TokenStateRevoked
	out.RevokedAtMs = &now
	s.emitAudit(ctx, row.OrgID, "PRINCIPAL", actor.PrincipalID, "auth.token_revoked", "admin_api_token", row.ID, `{}`)
	return &out, nil
}

// ListTokens returns tokens in the actor's scope: own tokens for PAT holders,
// org-wide for org admins/operators. ownerFilter "" means actor-visible set.
func (s *LocalService) ListTokens(ctx context.Context, actor *rbac.Actor, ownerFilter string) ([]TokenRecord, error) {
	if actor == nil {
		return nil, ErrUnauthenticated
	}
	orgID := tokenScopeOrgForActor(actor)
	ownerFilter = strings.TrimSpace(ownerFilter)
	isOperator := false
	isOrgAdmin := false
	for _, b := range actor.Bindings {
		if b.RoleName == rbac.RoleOperator && b.ScopeType == rbac.ScopeInstance {
			isOperator = true
		}
		if b.RoleName == rbac.RoleOrgOwner && b.ScopeType == rbac.ScopeOrg {
			isOrgAdmin = true
		}
	}
	ownerID := actor.PrincipalID
	if (isOperator || isOrgAdmin) && ownerFilter != "" {
		ownerID = ownerFilter
	} else if isOperator || isOrgAdmin {
		ownerID = "" // org-wide listing
	}
	q := port.Rebind(s.dialect, `SELECT `+tokenColumns+` FROM admin_api_tokens t JOIN principals p ON p.id = t.principal_id
		WHERE 1=1`)
	args := []any{}
	if orgID != nil {
		q += ` AND t.org_id = ?`
		args = append(args, *orgID)
	} else if !isOperator {
		q += ` AND t.org_id IS NULL`
	}
	if ownerID != "" {
		q += ` AND t.principal_id = ?`
		args = append(args, ownerID)
	}
	q += ` ORDER BY t.created_at_ms DESC, t.id DESC LIMIT 200`
	collect := func(rows *sql.Rows) ([]TokenRecord, error) {
		defer func() { _ = rows.Close() }()
		out := []TokenRecord{}
		for rows.Next() {
			row, err := scanTokenRow(rows)
			if err != nil {
				return nil, fmt.Errorf("auth: scan token list: %w", err)
			}
			out = append(out, row.TokenRecord)
		}
		return out, rows.Err()
	}
	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("auth: list tokens: %w", err)
		}
		return collect(rows)
	}
	if isOperator {
		// Cross-org operator listing: ops plane sees SYSTEM; tenant rows need
		// per-org reads. Merge best-effort per org (bounded list endpoint).
		var merged []TokenRecord
		seen := map[string]bool{}
		scopes := []*string{nil}
		if orgIDs, err := s.listAllOrgIDs(ctx); err == nil {
			for _, oid := range orgIDs {
				v := oid
				scopes = append(scopes, &v)
			}
		}
		for _, sc := range scopes {
			tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				continue
			}
			if err := s.setSessionRLSTx(ctx, tx, sc); err != nil {
				_ = tx.Rollback()
				continue
			}
			rows, err := tx.QueryContext(ctx, q, args...)
			if err != nil {
				_ = tx.Rollback()
				continue
			}
			list, err := collect(rows)
			_ = tx.Rollback()
			if err != nil {
				continue
			}
			for _, rec := range list {
				if !seen[rec.ID] {
					seen[rec.ID] = true
					merged = append(merged, rec)
				}
			}
		}
		if merged == nil {
			merged = []TokenRecord{}
		}
		return merged, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("auth: list tokens: %w", err)
	}
	return collect(rows)
}

// recordCredentialRevoked appends a signed CREDENTIAL_REVOKED tombstone
// entry when witness journal+signer are configured (LC-04). The DB-side
// witness staging (definer gates) is owned by FEAT-074; this records the
// external journal mirror through TombstoneWitnessPort.
func (s *LocalService) recordCredentialRevoked(ctx context.Context, credentialKind, credentialID, principalID string, orgID *string, now int64) error {
	if s.witnessJournal == nil || s.witnessSigner == nil || len(s.witnessSigner.PrivateKey) == 0 {
		// Never silently skip witness recording: revocation tombstones
		// are an audit obligation (LC-04), so the gap stays visible.
		slog.Warn("credential revocation witness recording skipped: witness journal/signer not configured",
			"credential_kind", credentialKind, "credential_id", credentialID, "principal_id", principalID)
		return nil
	}
	// Serialize seq assignment (read-head-then-append) so concurrent
	// revocations cannot mint duplicate sequence numbers.
	s.witnessMu.Lock()
	defer s.witnessMu.Unlock()
	entries, err := s.witnessJournal.Entries(ctx)
	if err != nil {
		return fmt.Errorf("auth: read witness journal: %w", err)
	}
	var seq int64 = 1
	prev := tombstone.GenesisPrevSHA256
	if len(entries) > 0 {
		head := entries[len(entries)-1]
		seq = head.Seq + 1
		prev = head.EntrySHA256
	}
	payload := map[string]any{
		"credential_kind": credentialKind,
		"credential_id":   credentialID,
		"principal_id":    principalID,
	}
	if orgID != nil {
		payload["org_id"] = *orgID
	}
	entry := tombstone.Entry{
		Seq: seq, Kind: tombstone.KindCredentialRevoked,
		InstanceID: "tanpopo-control-plane", OccurredAtMs: now,
		Payload: payload, SignerKeyID: s.witnessSigner.KeyID,
		PrevEntrySHA256: prev,
	}
	signingBytes, err := tombstone.SigningBytes(entry)
	if err != nil {
		return fmt.Errorf("auth: witness signing bytes: %w", err)
	}
	entry.SignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(s.witnessSigner.PrivateKey, signingBytes))
	hash, err := tombstone.ComputeEntrySHA256(entry)
	if err != nil {
		return fmt.Errorf("auth: witness entry hash: %w", err)
	}
	entry.EntrySHA256 = hash
	if err := s.witnessJournal.Append(ctx, entry); err != nil {
		return fmt.Errorf("auth: append witness entry: %w", err)
	}
	return nil
}
