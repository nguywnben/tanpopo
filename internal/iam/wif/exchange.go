// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// STS exchange + wst_tp_* verification: external JWT verification via
// issuer JWKS (24h stale-while-revalidate persisted cache), subject-pin
// and claim-filter enforcement, and Ed25519 wst issuance/verification
// with live policy-enabled checks.
package wif

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

func randomID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

const maxJWKSBytes = 1 << 20
const maxDiscoveryBytes = 64 * 1024

// ExchangeRequest is an RFC 8693 token exchange request.
type ExchangeRequest struct {
	SubjectToken string
	Audience     string
	TTLms        int64
}

// ExchangeResult is a minted wst_tp_* token + binding summary.
type ExchangeResult struct {
	VirtualKeyID string
	Token        string
	TokenType    string
	ExpiresInS   int64
	PolicyID     string
	OrgID        string
	ProjectID    string
	EnvID        string
	Subject      string
	Planes       []string
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type workloadClaims struct {
	Issuer    string         `json:"iss"`
	Subject   string         `json:"sub"`
	Audience  any            `json:"aud"`
	Expires   int64          `json:"exp"`
	NotBefore int64          `json:"nbf"`
	IssuedAt  int64          `json:"iat"`
	Raw       map[string]any `json:"-"`
}

func (c *workloadClaims) audienceContains(want string) bool {
	switch a := c.Audience.(type) {
	case string:
		return a == want
	case []any:
		for _, v := range a {
			if s, ok := v.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

func parseWorkloadJWT(raw string) (header jwtHeader, claims workloadClaims, signingInput string, sig []byte, err error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return header, claims, "", nil, fmt.Errorf("%w: subject token is not a JWT", ErrInvalidWorkloadToken)
	}
	hRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return header, claims, "", nil, fmt.Errorf("%w: invalid JWT header encoding", ErrInvalidWorkloadToken)
	}
	if err := json.Unmarshal(hRaw, &header); err != nil {
		return header, claims, "", nil, fmt.Errorf("%w: invalid JWT header", ErrInvalidWorkloadToken)
	}
	cRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return header, claims, "", nil, fmt.Errorf("%w: invalid JWT claims encoding", ErrInvalidWorkloadToken)
	}
	if err := json.Unmarshal(cRaw, &claims); err != nil {
		return header, claims, "", nil, fmt.Errorf("%w: invalid JWT claims", ErrInvalidWorkloadToken)
	}
	var rawClaims map[string]any
	_ = json.Unmarshal(cRaw, &rawClaims)
	claims.Raw = rawClaims
	sig, err = base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return header, claims, "", nil, fmt.Errorf("%w: invalid JWT signature encoding", ErrInvalidWorkloadToken)
	}
	return header, claims, parts[0] + "." + parts[1], sig, nil
}

type jwk struct {
	Kty string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	Kid string `json:"kid"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	Crv string `json:"crv,omitempty"`
}

func jwkToPublicKey(k jwk) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			return nil, err
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			return nil, err
		}
		e := 0
		for _, b := range eb {
			e = e<<8 | int(b)
		}
		if e == 0 {
			return nil, fmt.Errorf("zero RSA exponent")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil
	case "EC":
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil {
			return nil, err
		}
		yb, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil {
			return nil, err
		}
		var curve elliptic.Curve
		var size int
		switch k.Crv {
		case "P-256":
			curve, size = elliptic.P256(), 32
		case "P-384":
			curve, size = elliptic.P384(), 48
		default:
			return nil, fmt.Errorf("unsupported EC curve %q", k.Crv)
		}
		if len(xb) > size || len(yb) > size {
			return nil, fmt.Errorf("EC coordinates oversized for %s", k.Crv)
		}
		point := make([]byte, 1+2*size)
		point[0] = 4
		copy(point[1+size-len(xb):1+size], xb)
		copy(point[1+size+size-len(yb):], yb)
		x, y := elliptic.Unmarshal(curve, point)
		if x == nil {
			return nil, fmt.Errorf("EC point not on curve")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
	}
	return nil, fmt.Errorf("unsupported kty %q", k.Kty)
}

func (s *Service) fetchJSON(ctx context.Context, url string, limit int64, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	client, cerr := s.clientForURL(url)
	if cerr != nil {
		return cerr
	}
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

// jwksForPolicy resolves the issuer signing key for kid, using the
// persisted 24h stale-while-revalidate cache on fetch failure.
func (s *Service) jwksForPolicy(ctx context.Context, p *Policy, kid string) (crypto.PublicKey, error) {
	nowMs := s.now().UnixMilli()
	cached := map[string]jwk{}
	cacheFresh := false
	cacheUsable := false
	if strings.TrimSpace(p.JWKSCacheJSON) != "" && p.JWKSCachedAtMs != nil {
		var doc struct {
			Keys []jwk `json:"keys"`
		}
		if err := json.Unmarshal([]byte(p.JWKSCacheJSON), &doc); err == nil {
			for _, k := range doc.Keys {
				cached[k.Kid] = k
			}
			age := nowMs - *p.JWKSCachedAtMs
			// A future cache timestamp is never fresh/usable.
			cacheFresh = age >= 0 && age <= jwksFreshWindowMs
			cacheUsable = age >= 0 && age <= jwksStaleWindowMs
		}
	}
	if key, ok := cached[kid]; ok && cacheFresh {
		return jwkToPublicKey(key)
	}
	// Refresh: discovery -> jwks_uri.
	issuer := strings.TrimRight(p.IssuerURL, "/")
	var discovery struct {
		JWKSURI string `json:"jwks_uri"`
		Issuer  string `json:"issuer"`
	}
	fetchErr := s.fetchJSON(ctx, issuer+"/.well-known/openid-configuration", maxDiscoveryBytes, &discovery)
	var fetched []jwk
	if fetchErr == nil {
		if discovery.JWKSURI == "" {
			fetchErr = fmt.Errorf("discovery document missing jwks_uri")
		} else if strings.TrimRight(discovery.Issuer, "/") != issuer {
			fetchErr = fmt.Errorf("discovery issuer mismatch")
		} else {
			var jwksDoc struct {
				Keys []jwk `json:"keys"`
			}
			fetchErr = s.fetchJSON(ctx, discovery.JWKSURI, maxJWKSBytes, &jwksDoc)
			fetched = jwksDoc.Keys
		}
	}
	if fetchErr != nil {
		// Stale-while-revalidate: a cached kid within the 24h stale window
		// (but older than the 1h fresh window, which returned above)
		// remains servable during issuer outage.
		if key, ok := cached[kid]; ok && cacheUsable {
			return jwkToPublicKey(key)
		}
		return nil, ErrExchangeUnavailable
	}
	nowMs = s.now().UnixMilli()
	cacheDoc, _ := json.Marshal(map[string]any{"keys": fetched})
	s.persistJWKS(ctx, p, string(cacheDoc), nowMs)
	for _, k := range fetched {
		if k.Kid == kid {
			return jwkToPublicKey(k)
		}
	}
	return nil, fmt.Errorf("%w: unknown kid %q", ErrInvalidWorkloadToken, kid)
}

func verifyWorkloadSignature(pub crypto.PublicKey, alg, signingInput string, sig []byte) error {
	sum := sha256.Sum256([]byte(signingInput))
	switch alg {
	case "RS256":
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return fmt.Errorf("%w: RS256 key type mismatch", ErrInvalidWorkloadToken)
		}
		if err := rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, sum[:], sig); err != nil {
			return fmt.Errorf("%w: signature verification failed", ErrInvalidWorkloadToken)
		}
		return nil
	case "ES256":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok || ecPub.Curve != elliptic.P256() {
			return fmt.Errorf("%w: ES256 key type mismatch", ErrInvalidWorkloadToken)
		}
		if len(sig) != 64 {
			return fmt.Errorf("%w: ES256 signature length invalid", ErrInvalidWorkloadToken)
		}
		r := new(big.Int).SetBytes(sig[:32])
		ss := new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(ecPub, sum[:], r, ss) {
			return fmt.Errorf("%w: signature verification failed", ErrInvalidWorkloadToken)
		}
		return nil
	}
	return fmt.Errorf("%w: unsupported alg %q", ErrInvalidWorkloadToken, alg)
}

func claimAsString(raw map[string]any, key string) string {
	if v, ok := raw[key].(string); ok {
		return v
	}
	return ""
}

// Exchange executes an RFC 8693 token exchange.
func (s *Service) Exchange(ctx context.Context, req ExchangeRequest) (*ExchangeResult, error) {
	subjectToken := strings.TrimSpace(req.SubjectToken)
	audience := strings.TrimSpace(req.Audience)
	if subjectToken == "" || audience == "" {
		return nil, fmt.Errorf("%w: subject_token and audience are required", ErrInvalidWorkloadToken)
	}
	header, claims, signingInput, sig, err := parseWorkloadJWT(subjectToken)
	if err != nil {
		return nil, err
	}
	if header.Alg != "RS256" && header.Alg != "ES256" {
		return nil, fmt.Errorf("%w: unsupported alg %q", ErrInvalidWorkloadToken, header.Alg)
	}
	if claims.Issuer == "" || claims.Subject == "" || !claims.audienceContains(audience) {
		return nil, fmt.Errorf("%w: missing iss/sub or audience mismatch", ErrInvalidWorkloadToken)
	}
	candidates, err := s.resolveCandidates(ctx, claims.Issuer, audience)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no trust policy for issuer/audience", ErrInvalidWorkloadToken)
	}
	now := s.now()
	nowSec := now.Unix()
	for _, p := range candidates {
		result, ok, ferr := s.tryExchangeForPolicy(ctx, p, header, claims, signingInput, sig, now, nowSec, req.TTLms)
		if ferr != nil {
			// Unavailable JWKS surfaces immediately (no other policy can help
			// for the same issuer); keep scanning only on pin/filter misses.
			if isUnavailable(ferr) {
				return nil, ferr
			}
		}
		if ok {
			return result, nil
		}
	}
	return nil, fmt.Errorf("%w: no trust policy accepted the workload token", ErrInvalidWorkloadToken)
}

func isUnavailable(err error) bool {
	for err != nil {
		if err == ErrExchangeUnavailable {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func (s *Service) tryExchangeForPolicy(ctx context.Context, p *Policy, header jwtHeader, claims workloadClaims, signingInput string, sig []byte, now time.Time, nowSec, requestedTTLms int64) (*ExchangeResult, bool, error) {
	pub, err := s.jwksForPolicy(ctx, p, header.Kid)
	if err != nil {
		return nil, false, err
	}
	if err := verifyWorkloadSignature(pub, header.Alg, signingInput, sig); err != nil {
		return nil, false, nil // signature miss: another candidate policy may own this issuer key set
	}
	if claims.Expires <= nowSec {
		return nil, false, nil
	}
	if claims.NotBefore > nowSec {
		return nil, false, nil
	}
	// Subject-pin enforcement.
	segs, err := ParseSubjectPin(p.SubjectPinExpr)
	if err != nil {
		return nil, false, nil
	}
	for key, pattern := range segs {
		matched := false
		for _, claimName := range pinClaimNames(key) {
			if globMatch(pattern, claimAsString(claims.Raw, claimName)) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, false, nil
		}
	}
	// Claim filter AST enforcement. A stored filter that fails to compile
	// fails closed (create/update validate, so this is defense-in-depth).
	prog, cerr := compileClaimFilter(p.ClaimFilterJCS)
	if cerr != nil {
		return nil, false, fmt.Errorf("%w: claim filter compile failed: %v", ErrInvalidWorkloadToken, cerr)
	}
	if prog != nil {
		flat := map[string]string{}
		for k, v := range claims.Raw {
			switch t := v.(type) {
			case string:
				flat[k] = t
			default:
				flat[k] = fmt.Sprint(t)
			}
		}
		ectx := &policyengine.EvalContext{Principal: policyengine.PrincipalAttrs{Claims: flat}}
		if !prog.Eval(ectx) {
			return nil, false, nil
		}
	}
	ttlMs := requestedTTLms
	if ttlMs <= 0 {
		ttlMs = DefaultTTLms
	}
	if ttlMs > p.MaxTTLms {
		ttlMs = p.MaxTTLms
	}
	if ttlMs < MinTTLms {
		ttlMs = MinTTLms
		if ttlMs > p.MaxTTLms {
			ttlMs = p.MaxTTLms
		}
	}
	token, expSec, jti, err := s.mintWST(p, claims.Subject, now, ttlMs)
	if err != nil {
		return nil, false, err
	}
	// Materialize the data-plane credential: an ephemeral virtual_keys row
	// whose active_key_hash is SHA-256(wst token), so the snapshot data
	// plane authenticates wst_tp_* through the standard VK path (FK-safe
	// spend attribution, expiry/suspension via row state). Fail closed:
	// never issue a token the data plane cannot resolve.
	vkID, err := s.mintEphemeralVirtualKey(ctx, p, token, jti, claims.Subject, expSec)
	if err != nil {
		return nil, false, fmt.Errorf("wif: materialize ephemeral virtual key: %w", err)
	}
	return &ExchangeResult{
		VirtualKeyID: vkID,
		Token:        token, TokenType: "Bearer", ExpiresInS: ttlMs / 1000,
		PolicyID: p.ID, OrgID: p.OrgID, ProjectID: p.ProjectID, EnvID: p.EnvID,
		Subject: claims.Subject, Planes: p.Planes(),
	}, true, nil
}

type wstClaims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  string   `json:"aud"`
	OrgID     string   `json:"org_id"`
	ProjectID string   `json:"project_id"`
	EnvID     string   `json:"env_id"`
	PolicyID  string   `json:"policy_id"`
	JTI       string   `json:"jti"`
	IssuedAt  int64    `json:"iat"`
	Expires   int64    `json:"exp"`
	Planes    []string `json:"planes"`
	Models    []string `json:"models,omitempty"`
	Routes    []string `json:"routes,omitempty"`
}

func (s *Service) mintWST(p *Policy, subject string, now time.Time, ttlMs int64) (string, int64, string, error) {
	jti, err := randomID("wstj_")
	if err != nil {
		return "", 0, "", err
	}
	exp := now.Unix() + ttlMs/1000
	header := jwtHeader{Alg: "EdDSA", Kid: s.keyID, Typ: wstTokenType}
	claims := wstClaims{
		Issuer: wstIssuer, Subject: subject, Audience: p.Audience,
		OrgID: p.OrgID, ProjectID: p.ProjectID, EnvID: p.EnvID, PolicyID: p.ID,
		JTI: jti, IssuedAt: now.Unix(), Expires: exp,
		Planes: p.Planes(), Models: p.AllowedModels, Routes: p.AllowedRoutes,
	}
	hRaw, _ := json.Marshal(header)
	cRaw, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hRaw) + "." + base64.RawURLEncoding.EncodeToString(cRaw)
	sig := ed25519.Sign(s.signingKey, []byte(input))
	return TokenPrefix + input + "." + base64.RawURLEncoding.EncodeToString(sig), exp, jti, nil
}

const ephemeralVKNamePrefix = "wif-ephemeral:"

// mintEphemeralVirtualKey inserts the short-lived virtual_keys backing row
// for a minted wst token and opportunistically sweeps expired ephemeral
// rows (>1h past expiry, bounded) for the policy's org.
func (s *Service) mintEphemeralVirtualKey(ctx context.Context, p *Policy, token, jti, subject string, expSec int64) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, p.OrgID); err != nil {
		return "", err
	}
	now := s.now().UnixMilli()
	// Bounded sweep of expired ephemeral rows in this org.
	sweepRows, serr := tx.QueryContext(ctx, port.Rebind(s.dialect, `
		SELECT id FROM virtual_keys
		WHERE org_id = ? AND name LIKE ? AND expires_at_ms IS NOT NULL AND expires_at_ms < ? LIMIT 100`),
		p.OrgID, ephemeralVKNamePrefix+"%", now-3600*1000)
	if serr == nil {
		var stale []string
		for sweepRows.Next() {
			var id string
			if err := sweepRows.Scan(&id); err == nil {
				stale = append(stale, id)
			}
		}
		_ = sweepRows.Close()
		for _, id := range stale {
			_, _ = tx.ExecContext(ctx, port.Rebind(s.dialect, `DELETE FROM virtual_keys WHERE org_id = ? AND id = ?`), p.OrgID, id)
		}
	}
	vkID, err := idgen.New(idgen.PrefixVirtualKey)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(token))
	lastFour := token
	if len(lastFour) > 4 {
		lastFour = lastFour[len(lastFour)-4:]
	}
	tagsJSON, _ := json.Marshal(map[string]string{
		"wif_policy_id": p.ID, "wst_jti": jti, "wst_subject": subject,
	})
	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, owner_principal_id, name, key_prefix, last_four,
			active_key_hash, state, allowed_planes, allowed_models_json, allowed_routes_json,
			allowed_mcp_tools_json, cidr_allowlist_json, attribution_tags_json,
			max_concurrent_streams, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, 'ISSUED_ACTIVE', ?, ?, ?, '[]', '[]', ?, 50, ?, ?, ?)`),
		vkID, p.OrgID, p.ProjectID, p.EnvID, ephemeralVKNamePrefix+p.ID,
		"vk_tp_"+hex.EncodeToString(hash[:6]), lastFour, hash[:],
		p.AllowedPlanes, encodeStringList(p.AllowedModels), encodeStringList(p.AllowedRoutes),
		string(tagsJSON), expSec*1000, now, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return vkID, nil
}

// revokeEphemeralForPolicy revokes all live ephemeral VK rows for a policy
// (suspension/deletion severing, AC-064-03).
func (s *Service) revokeEphemeralForPolicy(ctx context.Context, orgID, policyID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	now := s.now().UnixMilli()
	_, err = tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE virtual_keys SET state = 'REVOKED', revoked_at_ms = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND name = ? AND state NOT IN ('REVOKED','EXPIRED','PURGED_METADATA_RETAINED')`),
		now, now, orgID, ephemeralVKNamePrefix+policyID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// WSTIdentity is a verified wst_tp_* token bound to its live policy.
type WSTIdentity struct {
	Subject   string
	OrgID     string
	ProjectID string
	EnvID     string
	PolicyID  string
	JTI       string
	ExpiresAt int64
	Policy    *Policy
}

// AllowsPlane reports whether the live policy permits a plane.
func (id *WSTIdentity) AllowsPlane(plane string) bool {
	plane = strings.ToUpper(strings.TrimSpace(plane))
	for _, p := range id.Policy.Planes() {
		if p == "*" || p == "ALL" || p == plane {
			return true
		}
		if plane == "PROVIDER" && p == "DATA" {
			return true
		}
	}
	return false
}

// ModelAllowed reports whether a model is within the live allowlist.
func (id *WSTIdentity) ModelAllowed(model string) bool {
	for _, m := range id.Policy.AllowedModels {
		if m == "*" || m == model {
			return true
		}
	}
	return len(id.Policy.AllowedModels) == 0
}

// RouteAllowed reports whether a route is within the live allowlist.
func (id *WSTIdentity) RouteAllowed(route string) bool {
	for _, r := range id.Policy.AllowedRoutes {
		if r == "*" || r == route {
			return true
		}
	}
	return len(id.Policy.AllowedRoutes) == 0
}

// VerifyWST verifies a wst_tp_* token signature/expiry and its live
// trust-policy enabled state (instant suspension severing).
func (s *Service) VerifyWST(ctx context.Context, raw string) (*WSTIdentity, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, TokenPrefix) {
		return nil, ErrInvalidWorkloadToken
	}
	jwtPart := strings.TrimPrefix(raw, TokenPrefix)
	parts := strings.Split(jwtPart, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidWorkloadToken
	}
	hRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrInvalidWorkloadToken
	}
	var header jwtHeader
	if err := json.Unmarshal(hRaw, &header); err != nil || header.Alg != "EdDSA" || header.Kid != s.keyID {
		return nil, ErrInvalidWorkloadToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrInvalidWorkloadToken
	}
	if !ed25519.Verify(s.PublicKey(), []byte(parts[0]+"."+parts[1]), sig) {
		return nil, ErrInvalidWorkloadToken
	}
	cRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidWorkloadToken
	}
	var claims wstClaims
	if err := json.Unmarshal(cRaw, &claims); err != nil || claims.Issuer != wstIssuer || claims.PolicyID == "" {
		return nil, ErrInvalidWorkloadToken
	}
	if claims.Expires <= s.now().Unix() {
		return nil, ErrInvalidWorkloadToken
	}
	policy, err := s.getPolicyByID(ctx, claims.PolicyID)
	if err != nil {
		return nil, ErrRevoked
	}
	if !policy.Enabled || policy.OrgID != claims.OrgID {
		return nil, ErrRevoked
	}
	return &WSTIdentity{
		Subject: claims.Subject, OrgID: claims.OrgID, ProjectID: claims.ProjectID,
		EnvID: claims.EnvID, PolicyID: claims.PolicyID, JTI: claims.JTI,
		ExpiresAt: claims.Expires, Policy: policy,
	}, nil
}
