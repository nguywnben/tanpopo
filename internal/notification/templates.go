// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// TemplateFamily groups integration presets (FEAT-116).
type TemplateFamily string

const (
	TemplateFamilyEmail         TemplateFamily = "email"
	TemplateFamilyChatOps       TemplateFamily = "chatops"
	TemplateFamilyObservability TemplateFamily = "observability"
	TemplateFamilySIEM          TemplateFamily = "siem"
	TemplateFamilyWarehouse     TemplateFamily = "warehouse"
)

// TemplateAuthKind names how wizard-sealed secrets synthesize into
// vendor auth material inside the credential broker (BR-116-02).
type TemplateAuthKind string

const (
	TemplateAuthNone           TemplateAuthKind = "none"
	TemplateAuthAPIKey         TemplateAuthKind = "api_key"
	TemplateAuthBasic          TemplateAuthKind = "basic"
	TemplateAuthBearer         TemplateAuthKind = "bearer"
	TemplateAuthSplunkToken    TemplateAuthKind = "splunk_token"
	TemplateAuthSigV4          TemplateAuthKind = "sigv4"
	TemplateAuthIntegrationKey TemplateAuthKind = "integration_key"
)

// IntegrationTemplate is one offline-bundled preset descriptor
// (FEAT-116). Templates carry slot names only — raw secret material
// is sealed in Vault by the wizard and synthesized at send time.
type IntegrationTemplate struct {
	ID              string           `json:"id"`
	Family          TemplateFamily   `json:"family"`
	NameKey         string           `json:"name_key"`
	Endpoint        string           `json:"endpoint"`
	Region          string           `json:"region,omitempty"`
	AuthKind        TemplateAuthKind `json:"auth_kind"`
	AuthHeader      string           `json:"auth_header,omitempty"`
	SecretSlots     []string         `json:"secret_slots"`
	DefaultEvents   []string         `json:"default_events,omitempty"`
	AllowPrivateIP  bool             `json:"allow_private_ip"`
	CIDRConsent     bool             `json:"cidr_consent"`
	RequiresFullURL bool             `json:"requires_full_url,omitempty"`
}

// DefaultIntegrationTemplates returns the shipped offline preset
// catalog (18+; zero external requests to render).
func DefaultIntegrationTemplates() []IntegrationTemplate {
	return []IntegrationTemplate{
		{ID: "gmail-smtp", Family: TemplateFamilyEmail, NameKey: "notifications.integrations.gmailSmtp", Endpoint: "smtp.gmail.com:587", AuthKind: TemplateAuthBasic, SecretSlots: []string{"smtp_username", "smtp_app_password"}, DefaultEvents: []string{"notification.created"}},
		{ID: "office365-smtp", Family: TemplateFamilyEmail, NameKey: "notifications.integrations.office365Smtp", Endpoint: "smtp.office365.com:587", AuthKind: TemplateAuthBasic, SecretSlots: []string{"smtp_username", "smtp_password"}, DefaultEvents: []string{"notification.created"}},
		{ID: "amazon-ses-smtp", Family: TemplateFamilyEmail, NameKey: "notifications.integrations.amazonSesSmtp", Endpoint: "email-smtp.us-east-1.amazonaws.com:587", Region: "us-east-1", AuthKind: TemplateAuthSigV4, SecretSlots: []string{"aws_access_key_id", "aws_secret_access_key"}, DefaultEvents: []string{"notification.created"}},
		{ID: "resend-api", Family: TemplateFamilyEmail, NameKey: "notifications.integrations.resendApi", Endpoint: "https://api.resend.com", AuthKind: TemplateAuthBearer, AuthHeader: "Authorization", SecretSlots: []string{"resend_api_key"}, DefaultEvents: []string{"notification.created"}},
		{ID: "postmark-api", Family: TemplateFamilyEmail, NameKey: "notifications.integrations.postmarkApi", Endpoint: "https://api.postmarkapp.com", AuthKind: TemplateAuthAPIKey, AuthHeader: "X-Postmark-Server-Token", SecretSlots: []string{"postmark_server_token"}, DefaultEvents: []string{"notification.created"}},
		{ID: "telegram-bot", Family: TemplateFamilyEmail, NameKey: "notifications.integrations.telegramBot", Endpoint: "https://api.telegram.org", AuthKind: TemplateAuthBearer, SecretSlots: []string{"telegram_bot_token"}, DefaultEvents: []string{"notification.created", "notification.escalated"}},
		{ID: "slack-webhook", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.slackWebhook", Endpoint: "https://hooks.slack.com/services", AuthKind: TemplateAuthNone, SecretSlots: []string{"slack_webhook_url"}, DefaultEvents: []string{"notification.created", "mcp.approval.pending"}, RequiresFullURL: true},
		{ID: "slack-hitl-app", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.slackHitlApp", Endpoint: "https://hooks.slack.com/services", AuthKind: TemplateAuthBearer, AuthHeader: "Authorization", SecretSlots: []string{"slack_signing_secret", "slack_bot_token"}, DefaultEvents: []string{"mcp.approval.pending"}},
		{ID: "teams-workflows", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.teamsWorkflows", Endpoint: "https://teams-workflows.example.invalid", AuthKind: TemplateAuthNone, SecretSlots: []string{"teams_workflow_url"}, DefaultEvents: []string{"notification.created", "mcp.approval.pending"}, RequiresFullURL: true},
		{ID: "discord-webhook", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.discordWebhook", Endpoint: "https://discord.com/api/webhooks", AuthKind: TemplateAuthNone, SecretSlots: []string{"discord_webhook_url"}, DefaultEvents: []string{"notification.created"}, RequiresFullURL: true},
		{ID: "pagerduty-events-us", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.pagerdutyUs", Endpoint: "https://events.pagerduty.com/v2/enqueue", Region: "US", AuthKind: TemplateAuthIntegrationKey, SecretSlots: []string{"pagerduty_routing_key"}, DefaultEvents: []string{"gateway.route_degraded", "kill_switch.triggered"}},
		{ID: "pagerduty-events-eu", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.pagerdutyEu", Endpoint: "https://events.eu.pagerduty.com/v2/enqueue", Region: "EU", AuthKind: TemplateAuthIntegrationKey, SecretSlots: []string{"pagerduty_routing_key"}, DefaultEvents: []string{"gateway.route_degraded", "kill_switch.triggered"}},
		{ID: "opsgenie", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.opsgenie", Endpoint: "https://api.opsgenie.com/v2/alerts", AuthKind: TemplateAuthAPIKey, AuthHeader: "Authorization", SecretSlots: []string{"opsgenie_api_key"}, DefaultEvents: []string{"gateway.route_degraded"}},
		{ID: "jira-cloud", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.jiraCloud", Endpoint: "https://acme.atlassian.net", AuthKind: TemplateAuthBasic, SecretSlots: []string{"jira_email", "jira_api_token"}, DefaultEvents: []string{"policy.violation", "security.quarantine_lifted"}, RequiresFullURL: true},
		{ID: "servicenow", Family: TemplateFamilyChatOps, NameKey: "notifications.integrations.serviceNow", Endpoint: "https://acme.service-now.com", AuthKind: TemplateAuthBasic, SecretSlots: []string{"servicenow_username", "servicenow_password"}, DefaultEvents: []string{"policy.violation"}, RequiresFullURL: true},
		{ID: "langfuse-eu", Family: TemplateFamilyObservability, NameKey: "notifications.integrations.langfuseEu", Endpoint: "https://cloud.langfuse.com/api/public/otel", Region: "EU", AuthKind: TemplateAuthBasic, SecretSlots: []string{"langfuse_public_key", "langfuse_secret_key"}, DefaultEvents: []string{"gen_ai.trace"}},
		{ID: "langfuse-us", Family: TemplateFamilyObservability, NameKey: "notifications.integrations.langfuseUs", Endpoint: "https://us.cloud.langfuse.com/api/public/otel", Region: "US", AuthKind: TemplateAuthBasic, SecretSlots: []string{"langfuse_public_key", "langfuse_secret_key"}, DefaultEvents: []string{"gen_ai.trace"}},
		{ID: "phoenix-local", Family: TemplateFamilyObservability, NameKey: "notifications.integrations.phoenixLocal", Endpoint: "http://172.17.0.2:6006", AuthKind: TemplateAuthNone, SecretSlots: []string{"phoenix_api_key"}, DefaultEvents: []string{"gen_ai.trace"}, AllowPrivateIP: true, CIDRConsent: true},
		{ID: "grafana-cloud-otlp", Family: TemplateFamilyObservability, NameKey: "notifications.integrations.grafanaCloudOtlp", Endpoint: "https://otlp-gateway.example.grafana.net/otlp", AuthKind: TemplateAuthBasic, SecretSlots: []string{"grafana_instance_id", "grafana_api_token"}, DefaultEvents: []string{"gen_ai.trace"}, RequiresFullURL: true},
		{ID: "splunk-hec", Family: TemplateFamilySIEM, NameKey: "notifications.integrations.splunkHec", Endpoint: "https://splunk.example.com:8088/services/collector/event", AuthKind: TemplateAuthSplunkToken, SecretSlots: []string{"splunk_hec_token"}, DefaultEvents: []string{"audit.chain_seal_created", "policy.violation"}, RequiresFullURL: true},
		{ID: "microsoft-sentinel", Family: TemplateFamilySIEM, NameKey: "notifications.integrations.microsoftSentinel", Endpoint: "https://acme.ods.opinsights.azure.com", AuthKind: TemplateAuthBearer, AuthHeader: "Authorization", SecretSlots: []string{"sentinel_dcr_id", "sentinel_stream_name"}, DefaultEvents: []string{"audit.chain_seal_created"}, RequiresFullURL: true},
		{ID: "datadog-us", Family: TemplateFamilySIEM, NameKey: "notifications.integrations.datadogUs", Endpoint: "https://http-intake.logs.datadoghq.com", Region: "us1", AuthKind: TemplateAuthAPIKey, AuthHeader: "DD-API-KEY", SecretSlots: []string{"datadog_api_key"}, DefaultEvents: []string{"audit.chain_seal_created", "budget.exhausted"}},
		{ID: "datadog-eu", Family: TemplateFamilySIEM, NameKey: "notifications.integrations.datadogEu", Endpoint: "https://http-intake.logs.datadoghq.eu", Region: "eu1", AuthKind: TemplateAuthAPIKey, AuthHeader: "DD-API-KEY", SecretSlots: []string{"datadog_api_key"}, DefaultEvents: []string{"audit.chain_seal_created", "budget.exhausted"}},
		{ID: "crowdstrike-falcon", Family: TemplateFamilySIEM, NameKey: "notifications.integrations.crowdstrikeFalcon", Endpoint: "https://falcon-ingest.example.invalid", AuthKind: TemplateAuthAPIKey, AuthHeader: "Authorization", SecretSlots: []string{"crowdstrike_api_key"}, DefaultEvents: []string{"policy.violation"}, RequiresFullURL: true},
		{ID: "snowflake", Family: TemplateFamilyWarehouse, NameKey: "notifications.integrations.snowflake", Endpoint: "https://acme.snowflakecomputing.com", AuthKind: TemplateAuthBearer, AuthHeader: "Authorization", SecretSlots: []string{"snowflake_token"}, DefaultEvents: []string{"budget.threshold"}, RequiresFullURL: true},
		{ID: "s3-parquet", Family: TemplateFamilyWarehouse, NameKey: "notifications.integrations.s3Parquet", Endpoint: "https://s3.amazonaws.com", AuthKind: TemplateAuthSigV4, SecretSlots: []string{"aws_access_key_id", "aws_secret_access_key", "s3_bucket"}, DefaultEvents: []string{"budget.threshold"}, RequiresFullURL: true},
		{ID: "clickhouse", Family: TemplateFamilyWarehouse, NameKey: "notifications.integrations.clickhouse", Endpoint: "https://clickhouse.example.com:8443", AuthKind: TemplateAuthBasic, SecretSlots: []string{"clickhouse_username", "clickhouse_password"}, DefaultEvents: []string{"budget.threshold"}, RequiresFullURL: true},
	}
}

// TemplateByID returns one shipped preset, if any.
func TemplateByID(id string) (IntegrationTemplate, bool) {
	for _, tmpl := range DefaultIntegrationTemplates() {
		if tmpl.ID == id {
			return tmpl, true
		}
	}
	return IntegrationTemplate{}, false
}

// ErrTemplateSSRFBlocked maps to the canonical ssrf_blocked denial.
var ErrTemplateSSRFBlocked = errors.New("ssrf_blocked")

// ConsentCIDRForEndpoint narrows an IP-literal endpoint to its /32
// (or /128) consent CIDR (PG-008 wizard helper, AC-116-02). DNS
// names return "" — consent applies to literal local targets.
func ConsentCIDRForEndpoint(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return ""
	}
	addr, err := netip.ParseAddr(parsed.Hostname())
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if addr.Is4() {
		bits := 32
		return netip.PrefixFrom(addr, bits).String()
	}
	return netip.PrefixFrom(addr, 128).String()
}

// ValidateTemplateEndpoint enforces the SSRF floor for a wizard
// endpoint: metadata/link-local destinations (169.254.169.254
// included) are blocked unconditionally, private targets require
// template allow_private_ip plus explicit CIDR consent membership.
func ValidateTemplateEndpoint(ctx context.Context, tmpl IntegrationTemplate, endpoint string, allowPrivateIP bool, allowedCIDRs []string, resolver egress.HostResolver) error {
	target := strings.TrimSpace(endpoint)
	if target == "" {
		target = tmpl.Endpoint
	}
	return validateEndpointURL(ctx, target, allowPrivateIP && tmpl.AllowPrivateIP, allowedCIDRs, resolver)
}

func validateEndpointURL(ctx context.Context, target string, allowPrivateIP bool, allowedCIDRs []string, resolver egress.HostResolver) error {
	if !strings.Contains(target, "://") {
		// Bare host:port presets (SMTP) get an https:// check URL.
		target = "https://" + target
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil {
		return fmt.Errorf("%w: invalid endpoint %q", ErrTemplateSSRFBlocked, target)
	}
	scheme := strings.ToLower(parsed.Scheme)
	isSMTP := strings.Contains(target, ":587") || strings.Contains(target, ":465") || strings.Contains(target, ":25")
	if scheme != "http" && scheme != "https" && !isSMTP {
		return fmt.Errorf("%w: endpoint %q must use http/https", ErrTemplateSSRFBlocked, target)
	}
	urlForCheck := target
	if scheme != "http" && scheme != "https" {
		urlForCheck = "https://" + strings.TrimPrefix(target, "smtp://")
		if isSMTP && !strings.Contains(parsed.Host, ":") {
			urlForCheck += ":587"
		}
	}
	if err := egress.ValidateStaticEndpointURL(ctx, urlForCheck, allowPrivateIP, resolver, nil); err != nil {
		return fmt.Errorf("%w: %v", ErrTemplateSSRFBlocked, err)
	}
	if len(allowedCIDRs) == 0 {
		// Private targets (literal or DNS-resolved) always need
		// consent CIDRs; allowPrivateIP only lifts the static
		// classify layer. Public DNS targets pass the static check
		// above; with a resolver present they are resolved and
		// classified fail-closed (SA finding 2 remediation).
		if addr, aerr := netip.ParseAddr(parsed.Hostname()); aerr == nil && (addr.IsPrivate() || addr.IsLoopback()) {
			return fmt.Errorf("%w: private endpoint %s requires explicit CIDR consent", ErrTemplateSSRFBlocked, parsed.Hostname())
		}
		if resolver != nil {
			ips, rerr := resolveHostIPs(ctx, parsed.Hostname(), resolver)
			if rerr != nil {
				return fmt.Errorf("%w: %v", ErrTemplateSSRFBlocked, rerr)
			}
			for _, ip := range ips {
				if ip.IsPrivate() || ip.IsLoopback() {
					return fmt.Errorf("%w: private endpoint %s requires explicit CIDR consent", ErrTemplateSSRFBlocked, parsed.Hostname())
				}
			}
		}
		return nil
	}
	if resolver == nil {
		if _, aerr := netip.ParseAddr(parsed.Hostname()); aerr != nil {
			return fmt.Errorf("%w: endpoint resolver is required for CIDR consent checks", ErrTemplateSSRFBlocked)
		}
	}
	prefixes := make([]netip.Prefix, 0, len(allowedCIDRs))
	for _, raw := range allowedCIDRs {
		norm, nerr := normalizeConsentCIDR(raw)
		if nerr != nil {
			return fmt.Errorf("%w: invalid consent CIDR %q", ErrTemplateSSRFBlocked, raw)
		}
		pfx, _ := netip.ParsePrefix(norm)
		prefixes = append(prefixes, pfx)
	}
	ips, ierr := resolveHostIPs(ctx, parsed.Hostname(), resolver)
	if ierr != nil {
		return fmt.Errorf("%w: %v", ErrTemplateSSRFBlocked, ierr)
	}
	if len(ips) == 0 {
		return fmt.Errorf("%w: endpoint %s resolved to no addresses", ErrTemplateSSRFBlocked, parsed.Hostname())
	}
	for _, ip := range ips {
		if err := egress.ClassifyStaticEndpointIP(ip, allowPrivateIP); err != nil {
			return fmt.Errorf("%w: %v", ErrTemplateSSRFBlocked, err)
		}
		inside := false
		for _, pfx := range prefixes {
			if pfx.Contains(ip.Unmap()) || pfx.Contains(ip) {
				inside = true
				break
			}
		}
		if !inside {
			return fmt.Errorf("%w: endpoint IP %s outside consent CIDRs", ErrTemplateSSRFBlocked, ip)
		}
	}
	return nil
}

func normalizeConsentCIDR(raw string) (string, error) {
	if pfx, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil {
		if pfx.Bits() == 0 {
			return "", errors.New("allow-all CIDR not permitted")
		}
		return pfx.Masked().String(), nil
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return netip.PrefixFrom(addr, 32).String(), nil
	}
	return netip.PrefixFrom(addr, 128).String(), nil
}

func resolveHostIPs(ctx context.Context, host string, resolver egress.HostResolver) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	if resolver == nil {
		return nil, errors.New("endpoint resolver is required")
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.Unmap())
	}
	return out, nil
}

// ProbeOutcome is the sanitized Verify Integration result
// (BRULE-004): transport, auth, quota, and path failures are
// distinguished for localized remediation; detail never echoes
// secret material and HTTP 200 is never claimed on failure.
type ProbeOutcome struct {
	OK       bool   `json:"ok"`
	Category string `json:"category"` // ok|auth_failed|quota|path_mismatch|transport|ssrf_blocked|config
	Status   int    `json:"status,omitempty"`
	Detail   string `json:"detail"`
}

// SecretProbeFunc performs the live synthetic probe with the
// wizard-entered secret. Production wiring routes it through the
// SSRF-guarded broker; tests inject hermetic fakes.
type SecretProbeFunc func(ctx context.Context, secret string) (status int, err error)

// ProbeTemplate classifies one verification attempt. Every
// validation failure (including missing CIDR consent) fails
// closed BEFORE the secret is probed — the wizard secret is never
// sent to an unconsented target (SA/CR remediation). A nil probe
// fails closed as config (zero broken rows persisted, BR-116-03).
func ProbeTemplate(ctx context.Context, tmpl IntegrationTemplate, endpoint, secret string, consentCIDRs []string, resolver egress.HostResolver, probe SecretProbeFunc) ProbeOutcome {
	if err := ValidateTemplateEndpoint(ctx, tmpl, endpoint, tmpl.AllowPrivateIP, consentCIDRs, resolver); err != nil {
		return ProbeOutcome{Category: "ssrf_blocked", Detail: "endpoint blocked by egress policy (ssrf_blocked)"}
	}
	if probe == nil {
		return ProbeOutcome{Category: "config", Detail: "verification probe is not configured"}
	}
	status, err := probe(ctx, secret)
	if err != nil {
		return ProbeOutcome{Category: "transport", Detail: "endpoint unreachable: check host, port, and TLS settings"}
	}
	switch {
	case status >= 200 && status < 300:
		return ProbeOutcome{OK: true, Category: "ok", Status: status, Detail: "endpoint verified"}
	case status == 401 || status == 403:
		return ProbeOutcome{Category: "auth_failed", Status: status, Detail: "credentials rejected by the endpoint; re-check the sealed secret"}
	case status == 429:
		return ProbeOutcome{Category: "quota", Status: status, Detail: "endpoint rate-limited the probe; retry shortly"}
	case status == 404:
		return ProbeOutcome{Category: "path_mismatch", Status: status, Detail: "endpoint path not found; check the preset path or use a custom URL"}
	default:
		return ProbeOutcome{Category: "transport", Status: status, Detail: "endpoint returned an unexpected status"}
	}
}

func vaultSlotRef(tmpl IntegrationTemplate, slot string) string {
	return "vault://" + tmpl.ID + "/" + slot
}

// SecretFreeExport renders GitOps YAML with vault slot references
// only (BRULE-054): no plaintext secret ever appears.
func SecretFreeExport(tmpl IntegrationTemplate, endpointOverride string) string {
	endpoint := strings.TrimSpace(endpointOverride)
	if endpoint == "" {
		endpoint = tmpl.Endpoint
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# tanpopo integration: %s (secret-free export)\n", tmpl.ID)
	b.WriteString("integration:\n")
	fmt.Fprintf(&b, "  template: %s\n", tmpl.ID)
	fmt.Fprintf(&b, "  family: %s\n", tmpl.Family)
	fmt.Fprintf(&b, "  endpoint: %q\n", endpoint)
	if len(tmpl.SecretSlots) > 0 {
		b.WriteString("  secret_slots:\n")
		for _, slot := range tmpl.SecretSlots {
			fmt.Fprintf(&b, "    - %s\n", vaultSlotRef(tmpl, slot))
		}
	}
	if len(tmpl.DefaultEvents) > 0 {
		b.WriteString("  events:\n")
		for _, ev := range tmpl.DefaultEvents {
			fmt.Fprintf(&b, "    - %s\n", ev)
		}
	}
	if tmpl.AllowPrivateIP {
		b.WriteString("  allow_private_ip: true\n")
	}
	return b.String()
}

// SecretFreeTerraform renders a Terraform-shaped snippet with slot
// references only (BR-116-03 secret-free IaC export).
func SecretFreeTerraform(tmpl IntegrationTemplate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# tanpopo integration %s (secret-free)\n", tmpl.ID)
	b.WriteString("resource \"tanpopo_integration\" \"this\" {\n")
	fmt.Fprintf(&b, "  template = %q\n", tmpl.ID)
	fmt.Fprintf(&b, "  endpoint = %q\n", tmpl.Endpoint)
	for _, slot := range tmpl.SecretSlots {
		fmt.Fprintf(&b, "  # secret_slot %s = %q\n", slot, vaultSlotRef(tmpl, slot))
	}
	b.WriteString("}\n")
	return b.String()
}

// SynthesizeAuthHeader builds the vendor auth header from sealed
// slot values (BR-116-02 composite synthesis). The returned value
// is secret material: callers must not log it and should zeroize
// the inputs after use. Missing slots error fail-closed.
func SynthesizeAuthHeader(tmpl IntegrationTemplate, secrets map[string]string) (string, string, error) {
	require := func(slots ...string) error {
		if len(slots) == 0 {
			return fmt.Errorf("notification: template %s declares no secret slots", tmpl.ID)
		}
		for _, slot := range slots {
			if strings.TrimSpace(secrets[slot]) == "" {
				return fmt.Errorf("notification: missing secret slot %q for template %s", slot, tmpl.ID)
			}
		}
		return nil
	}
	switch tmpl.AuthKind {
	case TemplateAuthNone:
		return "", "", nil
	case TemplateAuthBasic:
		if len(tmpl.SecretSlots) >= 2 {
			if err := require(tmpl.SecretSlots[0], tmpl.SecretSlots[1]); err != nil {
				return "", "", err
			}
			pair := secrets[tmpl.SecretSlots[0]] + ":" + secrets[tmpl.SecretSlots[1]]
			return "Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(pair)), nil
		}
		if err := require(tmpl.SecretSlots...); err != nil {
			return "", "", err
		}
		slot := tmpl.SecretSlots[0]
		return "Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(secrets[slot])), nil
	case TemplateAuthBearer:
		if err := require(tmpl.SecretSlots...); err != nil {
			return "", "", err
		}
		header := tmpl.AuthHeader
		if header == "" {
			header = "Authorization"
		}
		return header, "Bearer " + secrets[tmpl.SecretSlots[0]], nil
	case TemplateAuthSplunkToken:
		if err := require(tmpl.SecretSlots...); err != nil {
			return "", "", err
		}
		return "Authorization", "Splunk " + secrets[tmpl.SecretSlots[0]], nil
	case TemplateAuthAPIKey, TemplateAuthIntegrationKey:
		if err := require(tmpl.SecretSlots...); err != nil {
			return "", "", err
		}
		header := tmpl.AuthHeader
		if header == "" {
			header = "Authorization"
		}
		return header, secrets[tmpl.SecretSlots[0]], nil
	case TemplateAuthSigV4:
		// SigV4 signing happens at the broker with the request
		// payload; the header synthesis surface stays empty.
		return "", "", nil
	}
	return "", "", fmt.Errorf("notification: unknown auth kind %q for template %s", tmpl.AuthKind, tmpl.ID)
}
