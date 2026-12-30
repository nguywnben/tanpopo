// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// AgentProfile is one verified coding-agent onboarding profile
// (FEAT-118). Snippets route exclusively to Tanpopo governed
// endpoints with vk_tp_* virtual keys or secretless WIF exchange —
// consumer subscription cookies are rejected by ValidateDEC004.
type AgentProfile struct {
	ID            string `json:"id"`
	NameKey       string `json:"name_key"`
	EnvVar        string `json:"env_var,omitempty"`
	AuthEnvVar    string `json:"auth_env_var,omitempty"`
	BaseURLSuffix string `json:"base_url_suffix,omitempty"`
	ConfigRelPath string `json:"config_rel_path"`
	MCPSupported  bool   `json:"mcp_supported"`
	WIF           bool   `json:"wif,omitempty"`
	Format        string `json:"format"` // env|zed-settings|github-actions|gitlab-ci
}

// DefaultAgentProfiles returns the verified profile catalog.
func DefaultAgentProfiles() []AgentProfile {
	return []AgentProfile{
		{ID: "claude-code", NameKey: "notifications.agents.claudeCode", EnvVar: "ANTHROPIC_BASE_URL", AuthEnvVar: "ANTHROPIC_AUTH_TOKEN", ConfigRelPath: ".claude/settings.json", MCPSupported: true, Format: "env"},
		{ID: "cursor", NameKey: "notifications.agents.cursor", EnvVar: "OPENAI_BASE_URL", AuthEnvVar: "OPENAI_API_KEY", BaseURLSuffix: "/v1", ConfigRelPath: ".cursor/mcp.json", MCPSupported: true, Format: "env"},
		{ID: "windsurf", NameKey: "notifications.agents.windsurf", EnvVar: "OPENAI_BASE_URL", AuthEnvVar: "OPENAI_API_KEY", BaseURLSuffix: "/v1", ConfigRelPath: ".windsurf/mcp_config.json", MCPSupported: true, Format: "env"},
		{ID: "cline", NameKey: "notifications.agents.cline", EnvVar: "OPENAI_BASE_URL", AuthEnvVar: "OPENAI_API_KEY", BaseURLSuffix: "/v1", ConfigRelPath: "Documents/Cline/Rules", MCPSupported: true, Format: "env"},
		{ID: "zed", NameKey: "notifications.agents.zed", EnvVar: "OPENAI_BASE_URL", AuthEnvVar: "OPENAI_API_KEY", BaseURLSuffix: "/v1", ConfigRelPath: ".config/zed/settings.json", MCPSupported: true, Format: "zed-settings"},
		{ID: "codex", NameKey: "notifications.agents.codex", EnvVar: "OPENAI_BASE_URL", AuthEnvVar: "OPENAI_API_KEY", BaseURLSuffix: "/v1", ConfigRelPath: ".codex/config.toml", MCPSupported: true, Format: "env"},
		{ID: "github-actions", NameKey: "notifications.agents.githubActions", ConfigRelPath: ".github/workflows/tanpopo.yml", WIF: true, Format: "github-actions"},
		{ID: "gitlab-ci", NameKey: "notifications.agents.gitlabCi", ConfigRelPath: ".gitlab-ci.yml", WIF: true, Format: "gitlab-ci"},
	}
}

// AgentProfileByID returns one verified profile, if any.
func AgentProfileByID(id string) (AgentProfile, bool) {
	for _, p := range DefaultAgentProfiles() {
		if p.ID == id {
			return p, true
		}
	}
	return AgentProfile{}, false
}

var consumerAuthMarkers = []string{
	"cookie:", "session_key", "sessionid", "consumer subscription",
	"chatgpt.com", "__secure-next-auth", "scoped web token",
}

// ErrConsumerAuthForbidden is the BRULE-003 / DEC-004 denial.
var ErrConsumerAuthForbidden = errors.New("notification: consumer subscription auth is forbidden (DEC-004)")

// ValidateDEC004 rejects snippets that carry consumer-subscription
// authentication material of any spelling.
func ValidateDEC004(snippet string) error {
	lower := strings.ToLower(snippet)
	for _, marker := range consumerAuthMarkers {
		if strings.Contains(lower, marker) {
			return fmt.Errorf("%w: found %q", ErrConsumerAuthForbidden, marker)
		}
	}
	return nil
}

// RenderAgentSnippet renders one profile's copyable setup snippet.
// apiKey is written only by the CLI into local files; WIF profiles
// ignore it (secretless by construction). The result is re-checked
// against DEC-004 before return.
func RenderAgentSnippet(profile AgentProfile, baseURL, apiKey string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" || !strings.Contains(base, "://") {
		return "", fmt.Errorf("%w: base URL must be an absolute URL", ErrInvalidChatOps)
	}
	var b strings.Builder
	switch profile.Format {
	case "github-actions":
		fmt.Fprintf(&b, "# %s — secretless OIDC WIF (no long-lived keys in repo secrets)\n", profile.ID)
		b.WriteString("name: tanpopo\non: [push]\njobs:\n  ai:\n    runs-on: ubuntu-latest\n    permissions:\n      id-token: write\n      contents: read\n    steps:\n")
		b.WriteString("      - uses: actions/checkout@v4\n")
		b.WriteString("      - name: Exchange OIDC for Tanpopo virtual key\n")
		b.WriteString("        run: |\n")
		fmt.Fprintf(&b, "          TANPOPO_TOKEN=$(curl -fsS -X POST %s/v1/sts/token -H \"Authorization: Bearer $ACTIONS_OIDC_TOKEN\")\n", base)
		b.WriteString("          echo \"::add-mask::$TANPOPO_TOKEN\"\n")
	case "gitlab-ci":
		fmt.Fprintf(&b, "# %s — secretless OIDC WIF (id_tokens, no CI variables with keys)\n", profile.ID)
		b.WriteString("tanpopo:\n  id_tokens:\n    TANPOPO_ID_TOKEN:\n      aud: tanpopo\n  script:\n")
		fmt.Fprintf(&b, "    - TANPOPO_TOKEN=$(curl -fsS -X POST %s/v1/sts/token -H \"Authorization: Bearer $TANPOPO_ID_TOKEN\")\n", base)
	case "zed-settings":
		fmt.Fprintf(&b, "# %s settings.json — language_models.openai.api_url\n", profile.ID)
		fmt.Fprintf(&b, "{ \"api_url\": \"%s%s\", \"api_key\": \"%s\" }\n", base, profile.BaseURLSuffix, apiKey)
		if profile.MCPSupported {
			b.WriteString("# context_servers: add Tanpopo /mcp HTTP server with Authorization: Bearer <vk_tp_*>\n")
		}
	case "env", "":
		fmt.Fprintf(&b, "export %s=%s%s\n", profile.EnvVar, base, profile.BaseURLSuffix)
		if profile.AuthEnvVar != "" && apiKey != "" {
			fmt.Fprintf(&b, "export %s=%s\n", profile.AuthEnvVar, apiKey)
		}
		if profile.MCPSupported {
			b.WriteString("# MCP: point the tool at " + base + "/mcp with Authorization: Bearer <your vk_tp_*>\n")
		}
	default:
		return "", fmt.Errorf("%w: unknown agent profile format %q", ErrInvalidChatOps, profile.Format)
	}
	snippet := b.String()
	if err := ValidateDEC004(snippet); err != nil {
		return "", err
	}
	return snippet, nil
}

// DoctorFinding is one agent-config doctor result.
type DoctorFinding struct {
	Code           string `json:"code"`
	Severity       string `json:"severity"` // error|warn|ok
	RemediationKey string `json:"remediation_key"`
}

// DoctorInput is the local-state snapshot the doctor inspects.
type DoctorInput struct {
	BaseURL         string
	Files           map[string]string
	HasAPIKey       bool
	KeyExpired      bool
	ExpectPrivateCA bool
	HasCustomCA     bool
}

// DoctorConfig checks a local agent configuration without network
// access (BR-118-01 recovery flow): trailing /v1/v1 base URLs,
// expired/missing keys, consumer-cookie auth, and missing
// corporate root CAs are reported with remediation keys.
func DoctorConfig(in DoctorInput) []DoctorFinding {
	findings := []DoctorFinding{}
	base := strings.TrimSpace(in.BaseURL)
	if base != "" {
		if parsed, err := url.Parse(base); err == nil {
			if strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/v1/v1") {
				findings = append(findings, DoctorFinding{Code: "trailing_v1v1", Severity: "error", RemediationKey: "notifications.agents.doctor.trailingV1v1"})
			}
			if parsed.Scheme == "http" && !isLoopbackOrPrivateHost(parsed.Hostname()) {
				findings = append(findings, DoctorFinding{Code: "insecure_base_url", Severity: "error", RemediationKey: "notifications.agents.doctor.httpsRequired"})
			}
		}
	}
	hasTrailingV1 := false
	for _, f := range findings {
		if f.Code == "trailing_v1v1" {
			hasTrailingV1 = true
		}
	}
	for path, content := range in.Files {
		_ = path
		if err := ValidateDEC004(content); err != nil {
			findings = append(findings, DoctorFinding{Code: "consumer_auth", Severity: "error", RemediationKey: "notifications.agents.doctor.consumerAuth"})
			break
		}
		if !hasTrailingV1 && strings.Contains(content, "/v1/v1") {
			findings = append(findings, DoctorFinding{Code: "trailing_v1v1", Severity: "error", RemediationKey: "notifications.agents.doctor.trailingV1v1"})
			break
		}
	}
	if in.KeyExpired {
		findings = append(findings, DoctorFinding{Code: "expired_key", Severity: "error", RemediationKey: "notifications.agents.doctor.expiredKey"})
	} else if !in.HasAPIKey {
		findings = append(findings, DoctorFinding{Code: "missing_key", Severity: "error", RemediationKey: "notifications.agents.doctor.missingKey"})
	}
	if in.ExpectPrivateCA && !in.HasCustomCA {
		findings = append(findings, DoctorFinding{Code: "missing_ca", Severity: "warn", RemediationKey: "notifications.agents.doctor.missingCa"})
	}
	if len(findings) == 0 {
		findings = append(findings, DoctorFinding{Code: "ok", Severity: "ok", RemediationKey: "notifications.agents.doctor.ok"})
	}
	return findings
}

func isLoopbackOrPrivateHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	return strings.HasPrefix(host, "127.") || strings.HasPrefix(host, "10.") ||
		strings.HasPrefix(host, "192.168.") || strings.HasPrefix(host, "::1")
}
