// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ErrCookieHeaderForbidden rejects connection configurations that attempt to
// bind a consumer session Cookie as an outbound credential (TP-IMP-0061,
// AC-013-03 / BRULE-003). Broker-side injection bans remain as defense in
// depth, but the write must fail before persistence.
var ErrCookieHeaderForbidden = errors.New("catalog: Cookie headers are forbidden in connection config")

// ErrAmbientWIFNotAllowlisted rejects workload-identity bindings whose role
// ARN is not on the operator-managed ambient role allowlist (TP-IMP-0061,
// AC-013-02, remediation M-1). Admin handlers map it to HTTP 403
// ambient_wif_not_allowlisted.
var ErrAmbientWIFNotAllowlisted = errors.New("catalog: ambient workload identity role is not allowlisted")

// EnvWIFAllowedRoleARNs names the comma-separated operator-managed allowlist
// of role ARNs a tenant may bind for outbound workload identity. The empty
// allowlist fails closed for every explicit role ARN.
const EnvWIFAllowedRoleARNs = "TANPOPO_WIF_ALLOWED_ROLE_ARNS"

const (
	maxConnectionConfigBytes = 1 << 20
	maxConnectionConfigDepth = 16
)

// workloadIdentityModes are the outbound federation exchange modes accepted
// in connection config_json (AWS IRSA, GCP WIF, Azure Entra ID).
var workloadIdentityModes = map[string]bool{
	"AWS_IRSA":              true,
	"GCP_WORKLOAD_IDENTITY": true,
	"AZURE_ENTRA_ID":        true,
}

// oauthGrantValues are the outbound OAuth 2.1 grant values accepted in
// connection config_json, covering both API spellings and the canonical
// oauth service constants.
var oauthGrantValues = map[string]bool{
	"AUTHORIZATION_CODE_PKCE": true,
	"authorization_code_pkce": true,
	"CLIENT_CREDENTIALS":      true,
	"client_credentials":      true,
	"DEVICE_CODE":             true,
	"device_code":             true,
}

var roleARNKeys = map[string]bool{
	"role_arn":                   true,
	"aws_role_arn":               true,
	"workload_identity_role_arn": true,
	"federated_role_arn":         true,
	"assumed_role_arn":           true,
}

var entraEndpointKeys = map[string]bool{
	"entra_token_endpoint": true,
	"token_endpoint":       true,
	"sts_endpoint":         true,
	"token_url":            true,
	"entra_endpoint":       true,
}

// normalizeConfigKey trims and lowercases a config object key (L-1).
func normalizeConfigKey(k string) string {
	return strings.ToLower(strings.TrimSpace(k))
}

// walkConfigValues invokes fn for every scalar string value stored under a
// key whose normalized form is in keys, at any depth. It fails closed when
// depth or shape limits are exceeded (L-1) instead of silently skipping the
// subtree where a forbidden key could hide.
func walkConfigValues(v any, keys map[string]bool, depth int, fn func(string)) error {
	if depth > maxConnectionConfigDepth {
		return fmt.Errorf("%w: config_json exceeds maximum nesting depth", port.ErrInvalidInput)
	}
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if keys[normalizeConfigKey(k)] {
				if s, ok := val.(string); ok {
					fn(s)
				} else {
					return fmt.Errorf("%w: config key %q must be a string", port.ErrInvalidInput, k)
				}
				continue
			}
			if err := walkConfigValues(val, keys, depth+1, fn); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range t {
			if err := walkConfigValues(item, keys, depth+1, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// configHasKey reports whether any key (normalized) exists at any depth.
func configHasKey(v any, normalizedKey string, depth int) (bool, error) {
	if depth > maxConnectionConfigDepth {
		return false, fmt.Errorf("%w: config_json exceeds maximum nesting depth", port.ErrInvalidInput)
	}
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if normalizeConfigKey(k) == normalizedKey {
				return true, nil
			}
			found, err := configHasKey(val, normalizedKey, depth+1)
			if err != nil {
				return false, err
			}
			if found {
				return true, nil
			}
		}
	case []any:
		for _, item := range t {
			found, err := configHasKey(item, normalizedKey, depth+1)
			if err != nil {
				return false, err
			}
			if found {
				return true, nil
			}
		}
	}
	return false, nil
}

// workloadIdentityConfig carries the federation parameters parsed from a
// connection's config_json for broker dispatch (M-2).
type workloadIdentityConfig struct {
	Mode     string
	RoleARN  string
	TenantID string
	ClientID string
	Scopes   []string
	Audience string
}

// parseWorkloadIdentityConfig extracts federation parameters recursively and
// case-insensitively from config_json. First occurrence wins per field.
func parseWorkloadIdentityConfig(cfgJSON string) workloadIdentityConfig {
	var out workloadIdentityConfig
	trimmed := strings.TrimSpace(cfgJSON)
	if trimmed == "" || trimmed == "{}" {
		return out
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return out
	}
	pick := func(keys map[string]bool) string {
		var val string
		_ = walkConfigValues(cfg, keys, 0, func(s string) {
			if val == "" {
				val = strings.TrimSpace(s)
			}
		})
		return val
	}
	out.Mode = pick(map[string]bool{"workload_identity_mode": true, "federation_mode": true, "wif_mode": true})
	out.RoleARN = pick(roleARNKeys)
	out.TenantID = pick(map[string]bool{"tenant_id": true, "entra_tenant_id": true, "tenant": true})
	out.ClientID = pick(map[string]bool{"client_id": true, "entra_client_id": true, "app_id": true})
	out.Audience = pick(map[string]bool{"audience": true, "token_audience": true, "resource": true})
	out.Scopes = pickScopes(cfg)
	return out
}

func pickScopes(cfg map[string]any) []string {
	var scopes []string
	_ = walkConfigValues(cfg, map[string]bool{"scopes": true, "scope": true}, 0, func(s string) {
		if len(scopes) == 0 {
			for _, part := range strings.Fields(s) {
				scopes = append(scopes, part)
			}
		}
	})
	if len(scopes) > 0 {
		return scopes
	}
	// Array form: "scopes": ["...", "..."]
	var walk func(v any) bool
	walk = func(v any) bool {
		switch t := v.(type) {
		case map[string]any:
			for k, val := range t {
				if normalizeConfigKey(k) == "scopes" {
					if arr, ok := val.([]any); ok {
						for _, item := range arr {
							if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
								scopes = append(scopes, strings.TrimSpace(s))
							}
						}
						return true
					}
				}
				if walk(val) {
					return true
				}
			}
		case []any:
			for _, item := range t {
				if walk(item) {
					return true
				}
			}
		}
		return false
	}
	_ = walk(cfg)
	return scopes
}

// validateConnectionConfigOnWrite enforces TP-IMP-0061 write-time rules on
// the connection config before persistence (remediation M-1/L-1/L-3):
//   - no Cookie material anywhere in the config tree (trimmed keys,
//     fail-closed past depth/size limits);
//   - workload-identity enforcement whenever workload_identity_mode is
//     present in ANY mode, and for every WORKLOAD_IDENTITY binding: mode
//     sanity, recursive case-insensitive role_arn allowlist (fail-closed);
//   - Entra tenant/client/scope format validation and pinned token endpoint
//     (override keys rejected unless the exact URL is operator-allowlisted);
//   - OAuth grant sanity for OAUTH2 mode.
func validateConnectionConfigOnWrite(authMode, cfgJSON string) error {
	resolvedMode := strings.TrimSpace(authMode)
	if resolvedMode == "" {
		resolvedMode = AuthModeAPIKey
	}
	trimmed := strings.TrimSpace(cfgJSON)
	if len(trimmed) > maxConnectionConfigBytes {
		return fmt.Errorf("%w: config_json exceeds maximum size", port.ErrInvalidInput)
	}
	if trimmed == "" || trimmed == "{}" {
		// O2 applies to empty configs too: a WORKLOAD_IDENTITY connection
		// must declare an explicit federation mode (QA bypass on 8173ac2e).
		// An empty config carries no role ARN, so the ambient-role 403
		// precedence is unaffected.
		if resolvedMode == AuthModeWorkloadIdentity {
			return fmt.Errorf("%w: WORKLOAD_IDENTITY requires workload_identity_mode", port.ErrInvalidInput)
		}
		return nil
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil || cfg == nil {
		return fmt.Errorf("%w: config_json must be a valid JSON object", port.ErrInvalidInput)
	}
	// L-1: Cookie keys trimmed + case-insensitive; depth failure is a
	// rejection, never a pass.
	for _, cookieKey := range []string{"cookie", "set-cookie"} {
		found, err := configHasKey(cfg, cookieKey, 0)
		if err != nil {
			return err
		}
		if found {
			return fmt.Errorf("%w: %w", port.ErrInvalidInput, ErrCookieHeaderForbidden)
		}
	}

	wi := parseWorkloadIdentityConfig(trimmed)
	hasWIModeKey, err := configHasKey(cfg, "workload_identity_mode", 0)
	if err != nil {
		return err
	}
	enforceWI := resolvedMode == AuthModeWorkloadIdentity || hasWIModeKey || wi.Mode != ""
	if enforceWI {
		if wi.Mode != "" && !workloadIdentityModes[strings.ToUpper(strings.TrimSpace(wi.Mode))] {
			return fmt.Errorf("%w: invalid workload_identity_mode %q", port.ErrInvalidInput, wi.Mode)
		}
		// Every role ARN anywhere in the tree must be allowlisted (M-1).
		var roleErr error
		walkErr := walkConfigValues(cfg, roleARNKeys, 0, func(s string) {
			arn := strings.TrimSpace(s)
			if arn != "" && !ambientRoleAllowlisted(arn) {
				roleErr = ErrAmbientWIFNotAllowlisted
			}
		})
		if walkErr != nil {
			return walkErr
		}
		if roleErr != nil {
			return roleErr
		}
		// O2: WORKLOAD_IDENTITY connections must declare an explicit
		// federation mode; dispatch never guesses from the adapter slug.
		if resolvedMode == AuthModeWorkloadIdentity && wi.Mode == "" {
			return fmt.Errorf("%w: WORKLOAD_IDENTITY requires workload_identity_mode", port.ErrInvalidInput)
		}
		// L-3: Entra tenant/client/scope formats whenever federation fields
		// are present; endpoint overrides pinned/rejected.
		if strings.EqualFold(wi.Mode, "AZURE_ENTRA_ID") || wi.TenantID != "" || wi.ClientID != "" {
			if wi.TenantID != "" && !broker.ValidateEntraTenantID(wi.TenantID) {
				return fmt.Errorf("%w: tenant_id must be an Entra GUID or domain tenant", port.ErrInvalidInput)
			}
			if wi.ClientID != "" && !broker.ValidateEntraClientID(wi.ClientID) {
				return fmt.Errorf("%w: client_id must be an Entra app-registration GUID", port.ErrInvalidInput)
			}
			if strings.EqualFold(wi.Mode, "AZURE_ENTRA_ID") {
				if wi.TenantID == "" || wi.ClientID == "" {
					return fmt.Errorf("%w: AZURE_ENTRA_ID requires tenant_id and client_id", port.ErrInvalidInput)
				}
			}
			for _, scope := range wi.Scopes {
				if !broker.ValidateAzureScope(scope) {
					return fmt.Errorf("%w: invalid Azure scope %q", port.ErrInvalidInput, scope)
				}
			}
			var epErr error
			walkErr := walkConfigValues(cfg, entraEndpointKeys, 0, func(s string) {
				if ep := strings.TrimSpace(s); ep != "" && !broker.EntraTokenEndpointAllowed(ep) {
					epErr = fmt.Errorf("%w: Entra token endpoint override is pinned to the tenant-derived URL", port.ErrInvalidInput)
				}
			})
			if walkErr != nil {
				return walkErr
			}
			if epErr != nil {
				return epErr
			}
		}
	}
	if resolvedMode == AuthModeOAuth2 {
		if grant, ok := cfg["oauth_grant"].(string); ok && strings.TrimSpace(grant) != "" {
			if !oauthGrantValues[strings.TrimSpace(grant)] {
				return fmt.Errorf("%w: invalid oauth_grant %q", port.ErrInvalidInput, grant)
			}
		}
		if flow, ok := cfg["flow"].(string); ok && strings.TrimSpace(flow) != "" {
			if !oauthGrantValues[strings.TrimSpace(flow)] {
				return fmt.Errorf("%w: invalid flow %q", port.ErrInvalidInput, flow)
			}
		}
	}
	return nil
}

// ambientRoleAllowlisted reports whether roleARN appears on the
// operator-managed TANPOPO_WIF_ALLOWED_ROLE_ARNS allowlist.
func ambientRoleAllowlisted(roleARN string) bool {
	return broker.AmbientRoleAllowlisted(roleARN)
}
