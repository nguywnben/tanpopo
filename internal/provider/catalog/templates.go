// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0062 / FEAT-011 curated provider & self-hosted setup templates.
//
// Templates are offline, code-defined starting points (16+): each carries a
// deterministic canonical endpoint plus the billing/auth/region posture the
// connection form should start from. Canonicalization strips a trailing
// "/v1" path segment (repeatedly) and trailing slashes and lower-cases the
// scheme/host, so "https://api.groq.com/openai/v1/" normalizes to
// "https://api.groq.com/openai" with a visible diff for the UI.

// ProviderTemplate is one curated setup template (FEAT-011 / BR-011-01).
type ProviderTemplate struct {
	Slug                       string
	AdapterSlug                string
	EndpointURL                string
	DataRegion                 string
	BillingMode                string
	AuthMode                   string
	SecretKind                 string
	SecretSlot                 string
	RequiresPrivateIPConsent   bool
	SelfHostedZeroCost         bool
	AllowedCIDRsHint           []string
	EndpointEditable           bool
}

// providerTemplates is the frozen curated registry. EndpointURL values are
// canonical (CanonicalizeEndpointURL is a no-op on them; enforced by tests).
var providerTemplates = []ProviderTemplate{
	{Slug: "openai", AdapterSlug: "openai", EndpointURL: "https://api.openai.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "anthropic", AdapterSlug: "anthropic", EndpointURL: "https://api.anthropic.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "gemini", AdapterSlug: "gemini", EndpointURL: "https://generativelanguage.googleapis.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "groq", AdapterSlug: "groq", EndpointURL: "https://api.groq.com/openai", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "mistral", AdapterSlug: "mistral", EndpointURL: "https://api.mistral.ai", DataRegion: "EU", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "deepseek", AdapterSlug: "deepseek", EndpointURL: "https://api.deepseek.com", DataRegion: "APAC", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "fireworks", AdapterSlug: "fireworks", EndpointURL: "https://api.fireworks.ai", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "together", AdapterSlug: "together", EndpointURL: "https://api.together.xyz", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "xai", AdapterSlug: "xai", EndpointURL: "https://api.x.ai", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "openrouter", AdapterSlug: "openrouter", EndpointURL: "https://openrouter.ai/api", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "cohere", AdapterSlug: "cohere", EndpointURL: "https://api.cohere.com/compatibility", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key"},
	{Slug: "aws-bedrock", AdapterSlug: "aws-bedrock", EndpointURL: "https://bedrock-runtime.us-east-1.amazonaws.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAWSSigV4, SecretKind: vault.SecretKindAWSSigV4Key, SecretSlot: "aws_sigv4", EndpointEditable: true},
	{Slug: "azure-openai", AdapterSlug: "azure-openai", EndpointURL: "https://example.openai.azure.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key", EndpointEditable: true},
	{Slug: "microsoft-foundry", AdapterSlug: "microsoft-foundry", EndpointURL: "https://tanpopo-resource.services.ai.azure.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeWorkloadIdentity, SecretKind: vault.SecretKindOAuth2TokenSet, SecretSlot: "oauth_token", EndpointEditable: true},
	{Slug: "google-vertex-ai", AdapterSlug: "google-vertex-ai", EndpointURL: "https://europe-west4-aiplatform.googleapis.com", DataRegion: "EU", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeWorkloadIdentity, SecretKind: vault.SecretKindOAuth2TokenSet, SecretSlot: "oauth_token", EndpointEditable: true},
	{Slug: "databricks", AdapterSlug: "databricks", EndpointURL: "https://dbc-example.cloud.databricks.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key", EndpointEditable: true},
	{Slug: "ollama", AdapterSlug: "ollama", EndpointURL: "http://host.docker.internal:11434", DataRegion: "ON_PREM", BillingMode: BillingModeSelfHostedInfra, AuthMode: AuthModeNone, SecretSlot: "api_key", RequiresPrivateIPConsent: true, SelfHostedZeroCost: true, EndpointEditable: true},
	{Slug: "vllm-llmd", AdapterSlug: "vllm-llmd", EndpointURL: "http://localhost:8000", DataRegion: "ON_PREM", BillingMode: BillingModeSelfHostedInfra, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key", RequiresPrivateIPConsent: true, SelfHostedZeroCost: true, EndpointEditable: true},
	{Slug: "openai-compatible", AdapterSlug: "openai-compatible", EndpointURL: "https://api.example.com", DataRegion: "US", BillingMode: BillingModeCommercialAPI, AuthMode: AuthModeAPIKey, SecretKind: vault.SecretKindAPIKey, SecretSlot: "api_key", EndpointEditable: true},
}

// ListProviderTemplates returns a copy of the curated template registry.
func ListProviderTemplates() []ProviderTemplate {
	out := make([]ProviderTemplate, len(providerTemplates))
	for i, tmpl := range providerTemplates {
		copied := tmpl
		if tmpl.AllowedCIDRsHint != nil {
			copied.AllowedCIDRsHint = append([]string(nil), tmpl.AllowedCIDRsHint...)
		}
		out[i] = copied
	}
	return out
}

// TemplateBySlug resolves one curated template by slug.
func TemplateBySlug(slug string) (ProviderTemplate, bool) {
	want := strings.TrimSpace(slug)
	for _, tmpl := range providerTemplates {
		if tmpl.Slug == want {
			copied := tmpl
			if tmpl.AllowedCIDRsHint != nil {
				copied.AllowedCIDRsHint = append([]string(nil), tmpl.AllowedCIDRsHint...)
			}
			return copied, true
		}
	}
	return ProviderTemplate{}, false
}

// CanonicalizeEndpointURL deterministically normalizes a provider endpoint:
// lowercase scheme/host, no userinfo/query/fragment, trailing slashes and
// trailing "/v1" path segments stripped. The second result reports whether
// the canonical form differs from the trimmed input (the visible UI diff).
func CanonicalizeEndpointURL(raw string) (string, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, fmt.Errorf("%w: endpoint_url is required", port.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false, fmt.Errorf("%w: invalid endpoint_url %q", port.ErrInvalidInput, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false, fmt.Errorf("%w: invalid endpoint_url %q", port.ErrInvalidInput, raw)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false, fmt.Errorf("%w: invalid endpoint_url %q", port.ErrInvalidInput, raw)
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	for strings.HasSuffix(path, "/v1") {
		path = strings.TrimSuffix(path, "/v1")
	}
	// Re-bracket IPv6 literals (Hostname strips them) so the canonical
	// form stays a valid URL authority.
	hostForURL := host
	if strings.Contains(host, ":") {
		hostForURL = "[" + host + "]"
	}
	canonical := scheme + "://" + hostForURL
	if port := u.Port(); port != "" && !((scheme == "https" && port == "443") || (scheme == "http" && port == "80")) {
		canonical += ":" + port
	}
	canonical += path
	return canonical, canonical != trimmed, nil
}
