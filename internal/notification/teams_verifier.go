// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// PAND-179 D-C: production MS Teams JWS verifier. Teams/Bot
// Framework callbacks carry an RS256 JWT in the Authorization
// bearer header; validation is signature (JWKS), issuer, audience
// (the bot app id), and exp/nbf. Unwired (no app id configured)
// the admin adapter leaves TeamsVerifier nil and ProcessCallback
// fails closed 503 — this verifier never weakens that default.

const (
	teamsDefaultJWKSURI     = "https://login.microsoftonline.com/common/discovery/v2.0/keys"
	teamsBotFrameworkIssuer = "https://api.botframework.com"
	teamsJWKSMaxBodyBytes   = 256 << 10
	teamsJWKSDefaultMaxAge  = 300 * time.Second
	teamsJWKSMinMaxAge      = 60 * time.Second
	teamsJWKSMaxMaxAge      = time.Hour
	// teamsClockSkewTolerance bounds nbf/exp comparisons; the
	// callback timestamp window (when present) is stricter.
	teamsClockSkewTolerance = 60 * time.Second
)

var (
	ErrTeamsTokenInvalid  = errors.New("notification: teams token invalid")
	ErrTeamsNotConfigured = errors.New("notification: teams verifier not configured")
)

// TeamsVerifierConfig provisions the JWKS verifier from deployment
// configuration. AppID (audience) is required; JWKSURI defaults to
// the Microsoft common discovery document when TenantID is empty.
type TeamsVerifierConfig struct {
	AppID    string
	TenantID string
	JWKSURI  string
	// HTTPClient overrides the egress-guarded JWKS client (tests).
	HTTPClient HTTPDoer
	Now        func() time.Time
}

// TeamsJWKSVerifier verifies Teams bearer JWTs against a cached
// Microsoft JWKS document fetched over an SSRF-guarded client
// pinned to the JWKS host.
type TeamsJWKSVerifier struct {
	appID          string
	issuers        []string
	jwksURI        string
	client         HTTPDoer
	now            func() time.Time
	mu             sync.Mutex
	keys           map[string]*rsa.PublicKey
	fetched        time.Time
	maxAge         time.Duration
	lastKidRefetch time.Time
}

// NewTeamsJWKSVerifier validates config and builds the verifier.
// A nil HTTPClient selects the egress-guarded production client.
func NewTeamsJWKSVerifier(cfg TeamsVerifierConfig) (*TeamsJWKSVerifier, error) {
	appID := strings.TrimSpace(cfg.AppID)
	if appID == "" {
		return nil, ErrTeamsNotConfigured
	}
	jwksURI := strings.TrimSpace(cfg.JWKSURI)
	tenantID := strings.TrimSpace(cfg.TenantID)
	issuers := []string{teamsBotFrameworkIssuer}
	if jwksURI == "" {
		if tenantID != "" {
			jwksURI = "https://login.microsoftonline.com/" + url.PathEscape(tenantID) + "/discovery/v2.0/keys"
			issuers = append(issuers, "https://login.microsoftonline.com/"+tenantID+"/v2.0")
		} else {
			jwksURI = teamsDefaultJWKSURI
		}
	}
	parsed, err := url.Parse(jwksURI)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("%w: jwks uri invalid", ErrTeamsTokenInvalid)
	}
	if parsed.Scheme != "https" {
		// Production (guarded client) is https-only. Plain http is
		// accepted solely for loopback JWKS endpoints when the
		// caller injects a custom client (hermetic tests).
		host := parsed.Hostname()
		loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
		if cfg.HTTPClient == nil || !loopback {
			return nil, fmt.Errorf("%w: jwks uri must be https", ErrTeamsTokenInvalid)
		}
	}
	client := cfg.HTTPClient
	if client == nil {
		host := parsed.Host
		port := 443
		if p := parsed.Port(); p != "" {
			n, perr := strconv.Atoi(p)
			if perr != nil || n < 1 || n > 65535 {
				return nil, fmt.Errorf("%w: jwks uri port invalid", ErrTeamsTokenInvalid)
			}
			port = n
		} else {
			host = host + ":443"
		}
		guarded, gerr := egress.NewGuardedHTTPClient(egress.ClientConfig{
			Policy: egress.Policy{
				AllowedHosts: []string{host},
				AllowedPorts: []int{port},
				RequireTLS:   true,
			},
			Timeout:                  5 * time.Second,
			MaxRedirects:             0,
			DenyCrossOriginRedirects: true,
		})
		if gerr != nil {
			return nil, fmt.Errorf("%w: guarded jwks client: %v", ErrTeamsTokenInvalid, gerr)
		}
		client = guarded
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &TeamsJWKSVerifier{
		appID: appID, issuers: issuers, jwksURI: jwksURI,
		client: client, now: nowFn, maxAge: teamsJWKSDefaultMaxAge,
	}, nil
}

// TeamsVerifierFromEnv builds the production verifier from
// TANPOPO_CHATOPS_TEAMS_* environment configuration. Unset app id
// returns (nil, nil): the caller leaves the verifier unwired and
// Teams callbacks fail closed, exactly as before D-C.
func TeamsVerifierFromEnv(getenv func(string) string) (TeamsTokenVerifier, error) {
	if getenv == nil {
		return nil, nil
	}
	appID := strings.TrimSpace(getenv("TANPOPO_CHATOPS_TEAMS_APP_ID"))
	if appID == "" {
		return nil, nil
	}
	return NewTeamsJWKSVerifier(TeamsVerifierConfig{
		AppID:    appID,
		TenantID: strings.TrimSpace(getenv("TANPOPO_CHATOPS_TEAMS_TENANT_ID")),
		JWKSURI:  strings.TrimSpace(getenv("TANPOPO_CHATOPS_TEAMS_JWKS_URI")),
	})
}

type teamsJWTHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type teamsJWTClaims struct {
	Iss string          `json:"iss"`
	Aud json.RawMessage `json:"aud"`
	Exp int64           `json:"exp"`
	Nbf int64           `json:"nbf,omitempty"`
}

func (c teamsJWTClaims) audienceMatches(appID string) bool {
	var single string
	if err := json.Unmarshal(c.Aud, &single); err == nil {
		return single == appID
	}
	var multi []string
	if err := json.Unmarshal(c.Aud, &multi); err == nil {
		for _, aud := range multi {
			if aud == appID {
				return true
			}
		}
	}
	return false
}

// VerifyTeamsToken implements TeamsTokenVerifier. The JWT is a
// bearer authenticator for the callback request (Bot Framework
// scheme); body integrity rides on TLS, so body is not consulted.
func (v *TeamsJWKSVerifier) VerifyTeamsToken(ctx context.Context, authorization string, body []byte) error {
	token := extractBearerToken(authorization)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return fmt.Errorf("%w: malformed JWT segments", ErrTeamsTokenInvalid)
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return fmt.Errorf("%w: header encoding", ErrTeamsTokenInvalid)
	}
	var rawHdr map[string]json.RawMessage
	if err := json.Unmarshal(hdrBytes, &rawHdr); err != nil {
		return fmt.Errorf("%w: header JSON", ErrTeamsTokenInvalid)
	}
	for _, forbidden := range []string{"jwk", "jku", "x5u", "crit"} {
		if _, exists := rawHdr[forbidden]; exists {
			return fmt.Errorf("%w: forbidden header %q", ErrTeamsTokenInvalid, forbidden)
		}
	}
	var hdr teamsJWTHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "RS256" {
		return fmt.Errorf("%w: unsupported alg", ErrTeamsTokenInvalid)
	}
	kid := strings.TrimSpace(hdr.Kid)
	if kid == "" {
		return fmt.Errorf("%w: missing kid", ErrTeamsTokenInvalid)
	}
	pub, err := v.resolveKey(ctx, kid)
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("%w: signature encoding", ErrTeamsTokenInvalid)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return fmt.Errorf("%w: signature verification failed", ErrTeamsTokenInvalid)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("%w: payload encoding", ErrTeamsTokenInvalid)
	}
	var claims teamsJWTClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return fmt.Errorf("%w: payload JSON", ErrTeamsTokenInvalid)
	}
	issOK := false
	for _, iss := range v.issuers {
		if claims.Iss == iss {
			issOK = true
			break
		}
	}
	if !issOK {
		return fmt.Errorf("%w: untrusted issuer", ErrTeamsTokenInvalid)
	}
	if !claims.audienceMatches(v.appID) {
		return fmt.Errorf("%w: audience mismatch", ErrTeamsTokenInvalid)
	}
	now := v.now()
	nowUnix := now.Unix()
	if claims.Exp == 0 || nowUnix > claims.Exp+int64(teamsClockSkewTolerance/time.Second) {
		return fmt.Errorf("%w: token expired", ErrTeamsTokenInvalid)
	}
	if claims.Nbf != 0 && nowUnix+int64(teamsClockSkewTolerance/time.Second) < claims.Nbf {
		return fmt.Errorf("%w: token not yet valid", ErrTeamsTokenInvalid)
	}
	return nil
}

func extractBearerToken(authorization string) string {
	token := strings.TrimSpace(authorization)
	if len(token) >= 7 && strings.EqualFold(token[:7], "Bearer ") {
		return strings.TrimSpace(token[7:])
	}
	return token
}

func (v *TeamsJWKSVerifier) resolveKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	fresh := v.keys != nil && now.Sub(v.fetched) < v.maxAge
	if fresh {
		if pub, ok := v.keys[kid]; ok {
			return pub, nil
		}
		// Kid miss inside a fresh cache window: refetch at most
		// once per minimum-age interval (SA medium remediation —
		// bogus-kid floods must not force an outbound JWKS fetch
		// per request). Known kids keep verifying from cache.
		if now.Sub(v.lastKidRefetch) < teamsJWKSMinMaxAge {
			return nil, fmt.Errorf("%w: unknown kid", ErrTeamsTokenInvalid)
		}
		v.lastKidRefetch = now
	} else {
		v.lastKidRefetch = now
	}
	keys, maxAge, err := v.fetchJWKS(ctx)
	if err != nil {
		return nil, err
	}
	v.keys, v.fetched, v.maxAge = keys, now, maxAge
	pub, ok := v.keys[kid]
	if !ok {
		return nil, fmt.Errorf("%w: unknown kid", ErrTeamsTokenInvalid)
	}
	return pub, nil
}

func (v *TeamsJWKSVerifier) fetchJWKS(ctx context.Context) (map[string]*rsa.PublicKey, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURI, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: jwks request", ErrTeamsTokenInvalid)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: jwks fetch failed", ErrTeamsTokenInvalid)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0, fmt.Errorf("%w: jwks http %d", ErrTeamsTokenInvalid, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, teamsJWKSMaxBodyBytes+1))
	if err != nil || len(body) > teamsJWKSMaxBodyBytes {
		return nil, 0, fmt.Errorf("%w: jwks body", ErrTeamsTokenInvalid)
	}
	var doc struct {
		Keys []struct {
			Kty string `json:"kty"`
			Use string `json:"use"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, 0, fmt.Errorf("%w: jwks JSON", ErrTeamsTokenInvalid)
	}
	out := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		kid := strings.TrimSpace(k.Kid)
		if kid == "" {
			continue
		}
		pub, perr := parseTeamsRSAJWK(k.N, k.E)
		if perr != nil {
			continue
		}
		out[kid] = pub
	}
	if len(out) == 0 {
		return nil, 0, fmt.Errorf("%w: jwks contains no usable RSA keys", ErrTeamsTokenInvalid)
	}
	return out, parseCacheMaxAge(resp.Header.Get("Cache-Control")), nil
}

func parseCacheMaxAge(cacheControl string) time.Duration {
	for _, part := range strings.Split(cacheControl, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "max-age") {
			if secs, err := strconv.Atoi(strings.TrimSpace(kv[1])); err == nil && secs > 0 {
				age := time.Duration(secs) * time.Second
				if age < teamsJWKSMinMaxAge {
					return teamsJWKSMinMaxAge
				}
				if age > teamsJWKSMaxMaxAge {
					return teamsJWKSMaxMaxAge
				}
				return age
			}
		}
	}
	return teamsJWKSDefaultMaxAge
}

func parseTeamsRSAJWK(nB64, eB64 string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil || len(nBytes) < 256 {
		return nil, errors.New("invalid RSA modulus")
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil || len(eBytes) == 0 || len(eBytes) > 4 {
		return nil, errors.New("invalid RSA exponent")
	}
	eInt := new(big.Int).SetBytes(eBytes).Int64()
	if eInt < 3 || eInt > 1<<31-1 {
		return nil, errors.New("insecure RSA exponent")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(eInt)}, nil
}
