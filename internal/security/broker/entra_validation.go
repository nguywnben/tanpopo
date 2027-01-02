// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"os"
	"regexp"
	"strings"
	"unicode"
)

// L-3 hardening (TP-IMP-0061 security remediation): Entra tenant, client and
// scope formats are validated identically at connection write time (catalog)
// and at exchange time (broker), and the token endpoint is pinned to the
// tenant-derived login.microsoftonline.com URL unless the exact override URL
// appears on the operator allowlist.

var (
	entraGUIDPattern  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	entraDomainLabel  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	azureScopePattern = regexp.MustCompile(`^(https|api)://[^\s]+$`)
)

// EnvEntraAllowedTokenEndpoints names the comma-separated operator allowlist
// of exact Entra token endpoint URLs permitted to override the pinned
// tenant-derived endpoint (test tenants and sovereign clouds only).
const EnvEntraAllowedTokenEndpoints = "TANPOPO_ENTRA_ALLOWED_TOKEN_ENDPOINTS"

// EnvWIFAllowedRoleARNs names the operator-managed allowlist of role ARNs a
// tenant may bind for outbound workload identity. Read at exchange time so
// revocation takes effect without redeploying connection rows.
const EnvWIFAllowedRoleARNs = "TANPOPO_WIF_ALLOWED_ROLE_ARNS"

// ValidateEntraTenantID accepts an Entra tenant GUID or a DNS domain tenant
// (for example contoso.onmicrosoft.com).
func ValidateEntraTenantID(tenant string) bool {
	t := strings.TrimSpace(tenant)
	if t == "" || len(t) > 253 {
		return false
	}
	if entraGUIDPattern.MatchString(t) {
		return true
	}
	if !strings.Contains(t, ".") {
		return false
	}
	for _, label := range strings.Split(t, ".") {
		if !entraDomainLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// ValidateEntraClientID accepts only an app-registration GUID.
func ValidateEntraClientID(clientID string) bool {
	return entraGUIDPattern.MatchString(strings.TrimSpace(clientID))
}

// ValidateAzureScope accepts a single AAD scope URI with no whitespace or
// control characters and bounded length.
func ValidateAzureScope(scope string) bool {
	s := strings.TrimSpace(scope)
	if s == "" || len(s) > 512 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return azureScopePattern.MatchString(s)
}

// EntraTokenEndpointAllowed reports whether an exact endpoint override URL
// is on the operator allowlist.
func EntraTokenEndpointAllowed(endpoint string) bool {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		return false
	}
	for _, raw := range strings.Split(os.Getenv(EnvEntraAllowedTokenEndpoints), ",") {
		if strings.TrimSpace(raw) == ep {
			return true
		}
	}
	return false
}

// AmbientRoleAllowlisted reports whether roleARN currently appears on the
// operator-managed ambient role allowlist (evaluated fresh on every call).
func AmbientRoleAllowlisted(roleARN string) bool {
	arn := strings.TrimSpace(roleARN)
	if arn == "" {
		return false
	}
	for _, raw := range strings.Split(os.Getenv(EnvWIFAllowedRoleARNs), ",") {
		if strings.TrimSpace(raw) == arn {
			return true
		}
	}
	return false
}
