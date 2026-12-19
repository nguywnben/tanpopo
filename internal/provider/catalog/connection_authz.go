// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ErrCookieHeaderForbidden rejects connection configurations that attempt to
// bind a consumer session Cookie as an outbound credential (TP-IMP-0061,
// AC-013-03 / BRULE-003). Broker-side injection bans remain as defense in
// depth, but the write must fail before persistence.
var ErrCookieHeaderForbidden = errors.New("catalog: Cookie headers are forbidden in connection config")

// ErrAmbientWIFNotAllowlisted rejects WORKLOAD_IDENTITY bindings whose
// explicit role ARN is not on the operator-managed ambient role allowlist
// (TP-IMP-0061, AC-013-02). Admin handlers map it to HTTP 403
// ambient_wif_not_allowlisted.
var ErrAmbientWIFNotAllowlisted = errors.New("catalog: ambient workload identity role is not allowlisted")

// EnvWIFAllowedRoleARNs names the comma-separated operator-managed allowlist
// of role ARNs a tenant may bind for outbound workload identity. The empty
// allowlist fails closed for every explicit role ARN.
const EnvWIFAllowedRoleARNs = "TANPOPO_WIF_ALLOWED_ROLE_ARNS"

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

// validateConnectionConfigOnWrite enforces TP-IMP-0061 write-time rules on
// the connection config before persistence: no Cookie material anywhere in
// the config tree, workload-identity mode sanity plus the ambient role
// allowlist, and OAuth grant sanity.
func validateConnectionConfigOnWrite(authMode, cfgJSON string) error {
	resolvedMode := strings.TrimSpace(authMode)
	if resolvedMode == "" {
		resolvedMode = AuthModeAPIKey
	}
	trimmed := strings.TrimSpace(cfgJSON)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil || cfg == nil {
		return fmt.Errorf("%w: config_json must be a valid JSON object", port.ErrInvalidInput)
	}
	if containsCookieKey(cfg, 0) {
		return fmt.Errorf("%w: %w", port.ErrInvalidInput, ErrCookieHeaderForbidden)
	}
	if resolvedMode == AuthModeWorkloadIdentity {
		if mode, ok := cfg["workload_identity_mode"].(string); ok && strings.TrimSpace(mode) != "" {
			if !workloadIdentityModes[strings.TrimSpace(mode)] {
				return fmt.Errorf("%w: invalid workload_identity_mode %q", port.ErrInvalidInput, mode)
			}
		}
		roleARN := firstString(cfg, "role_arn", "aws_role_arn", "workload_identity_role_arn")
		if roleARN != "" && !ambientRoleAllowlisted(roleARN) {
			return ErrAmbientWIFNotAllowlisted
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

// containsCookieKey walks the config tree (bounded depth) looking for any
// Cookie / Set-Cookie object key, case-insensitively.
func containsCookieKey(v any, depth int) bool {
	if depth > 8 {
		return false
	}
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if strings.EqualFold(k, "cookie") || strings.EqualFold(k, "set-cookie") {
				return true
			}
			if containsCookieKey(val, depth+1) {
				return true
			}
		}
	case []any:
		for _, item := range t {
			if containsCookieKey(item, depth+1) {
				return true
			}
		}
	}
	return false
}

func firstString(cfg map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := cfg[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// ambientRoleAllowlisted reports whether roleARN appears on the
// operator-managed TANPOPO_WIF_ALLOWED_ROLE_ARNS allowlist.
func ambientRoleAllowlisted(roleARN string) bool {
	for _, raw := range strings.Split(os.Getenv(EnvWIFAllowedRoleARNs), ",") {
		if strings.TrimSpace(raw) == roleARN {
			return true
		}
	}
	return false
}
