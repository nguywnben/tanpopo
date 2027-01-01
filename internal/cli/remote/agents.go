// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/notification"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// loginCmd implements `tanpopo login`: DOC-12 §3.1 multi-method custody
// flows (--method oidc-device|pat|sak, --token-stdin, --profile) plus the
// preserved FEAT-118 `--agent <profile>` IDE device flow. Bare tokens on
// argv abort immediately with exit 14 (zero-argv secret hygiene).
func loginCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var agent, projectID, envID, name string
	var configDir string
	var method, adminURL, profileName, orgID, tokenTrap string
	var tokenStdin bool
	var budgetMicros int64
	var ttlDays int
	var yes, noWrite, showKey bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: i18n.T(loc, "cli.remote.login.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(tokenTrap) != "" {
				return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.login.err.argv_token"), nil)
			}
			fl := loginFlags{
				agent: agent, projectID: projectID, envID: envID, name: name,
				configDir: configDir, budgetMicros: budgetMicros, ttlDays: ttlDays,
				yes: yes, noWrite: noWrite, showKey: showKey,
				method: method, tokenStdin: tokenStdin, adminURL: adminURL,
				profileName: profileName, orgID: orgID,
			}
			switch strings.ToLower(strings.TrimSpace(fl.method)) {
			case "pat", "sak":
				return runTokenLogin(cmd, opts, fl)
			case "oidc-device":
				if strings.TrimSpace(fl.agent) == "" {
					return runOIDCDeviceLogin(cmd, opts, fl)
				}
			case "":
				if strings.TrimSpace(fl.agent) == "" {
					return runOIDCDeviceLogin(cmd, opts, fl)
				}
			default:
				return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.method_unknown", "method", fl.method), nil)
			}
			return runLogin(cmd, opts, fl)
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "", i18n.T(loc, "cli.remote.login.agent.flag"))
	cmd.Flags().StringVar(&projectID, "project-id", "", i18n.T(loc, "cli.remote.login.project.flag"))
	cmd.Flags().StringVar(&envID, "env-id", "", i18n.T(loc, "cli.remote.login.env.flag"))
	cmd.Flags().StringVar(&name, "name", "", i18n.T(loc, "cli.remote.login.name.flag"))
	cmd.Flags().StringVar(&configDir, "config-dir", "", i18n.T(loc, "cli.remote.login.configdir.flag"))
	cmd.Flags().Int64Var(&budgetMicros, "budget-ceiling-micros", 0, i18n.T(loc, "cli.remote.login.budget.flag"))
	cmd.Flags().IntVar(&ttlDays, "ttl-days", 0, i18n.T(loc, "cli.remote.login.ttl.flag"))
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T(loc, "cli.remote.login.yes.flag"))
	cmd.Flags().BoolVar(&noWrite, "no-write", false, i18n.T(loc, "cli.remote.login.nowrite.flag"))
	cmd.Flags().BoolVar(&showKey, "show-key", false, i18n.T(loc, "cli.remote.login.showkey.flag"))
	cmd.Flags().StringVar(&method, "method", "", i18n.T(loc, "cli.remote.login.method.flag"))
	cmd.Flags().BoolVar(&tokenStdin, "token-stdin", false, i18n.T(loc, "cli.remote.login.token_stdin.flag"))
	cmd.Flags().StringVar(&adminURL, "admin-url", "", i18n.T(loc, "cli.remote.login.admin_url.flag"))
	cmd.Flags().StringVar(&profileName, "profile", "", i18n.T(loc, "cli.remote.login.profile.flag"))
	cmd.Flags().StringVar(&orgID, "org", "", i18n.T(loc, "cli.remote.login.org.flag"))
	cmd.Flags().StringVar(&tokenTrap, "token", "", i18n.T(loc, "cli.remote.login.token_trap.flag"))
	_ = cmd.Flags().MarkHidden("token")
	return cmd
}

type loginFlags struct {
	agent, projectID, envID, name, configDir string
	budgetMicros                             int64
	ttlDays                                  int
	yes, noWrite, showKey                    bool
	method, adminURL, profileName, orgID     string
	tokenStdin                               bool
}

type deviceAuthorizeResp struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

func agentBaseURL(opts Options) (*url.URL, string, error) {
	loc := resolveLocale(opts)
	target, terr := resolveRemoteTarget(opts)
	if terr != nil {
		return nil, "", terr
	}
	base := target.Base
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, "", cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.url_invalid"), err)
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return nil, "", cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.https_required"), nil)
	}
	return parsed, strings.TrimRight(base, "/"), nil
}

func agentHTTPClient(opts Options, parsed *url.URL) (*http.Client, error) {
	if opts.Client != nil {
		return opts.Client, nil
	}
	return adminClient(parsed)
}

func doJSON(ctx context.Context, client *http.Client, method, url string, bearer string, payload any, allowErrStatus bool) (map[string]any, int, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	if decoded == nil {
		decoded = map[string]any{}
	}
	if !allowErrStatus && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return decoded, resp.StatusCode, fmt.Errorf("http status %d", resp.StatusCode)
	}
	return decoded, resp.StatusCode, nil
}

func runLogin(cmd *cobra.Command, opts Options, flags loginFlags) error {
	loc := resolveLocale(opts)
	profile, ok := notification.AgentProfileByID(strings.TrimSpace(flags.agent))
	if strings.TrimSpace(flags.agent) == "" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.agent_required"), nil)
	}
	if !ok {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.profile_unknown", "agent", flags.agent), nil)
	}
	if strings.TrimSpace(flags.projectID) == "" || strings.TrimSpace(flags.envID) == "" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.project_env_required"), nil)
	}
	parsed, base, err := agentBaseURL(opts)
	if err != nil {
		return err
	}
	client, err := agentHTTPClient(opts, parsed)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.client_config"), err)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	authResp, status, err := doJSON(ctx, client, http.MethodPost, base+"/admin/v1/auth/device/authorize", "", map[string]any{
		"agent_profile": profile.ID,
		"client":        "tanpopo-cli",
	}, false)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.login.err.device_failed", "status", strconv.Itoa(status)), err)
	}
	deviceCode, _ := authResp["device_code"].(string)
	userCode, _ := authResp["user_code"].(string)
	verificationURI, _ := authResp["verification_uri"].(string)
	expiresIn := intFromAny(authResp["expires_in"], 300)
	interval := intFromAny(authResp["interval"], 5)
	if deviceCode == "" || userCode == "" {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.login.err.device_failed", "status", "200"), nil)
	}
	// CR remediation: show the activation prompt BEFORE polling —
	// the user must authorize while the CLI waits. Progress goes
	// to stderr so stdout stays exactly one JSON value.
	if opts.Stderr != nil {
		fmt.Fprintf(opts.Stderr, "Open %s and enter code %s\n", verificationURI, userCode)
	}
	pat, err := pollDeviceToken(ctx, client, base, deviceCode, interval, expiresIn)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.device_expired"), err)
	}
	defer clearString(&pat)

	keyName := strings.TrimSpace(flags.name)
	if keyName == "" {
		keyName = "ide-" + profile.ID
	}
	ideBody := map[string]any{
		"project_id":    flags.projectID,
		"env_id":        flags.envID,
		"name":          keyName,
		"agent_profile": profile.ID,
	}
	if flags.budgetMicros > 0 {
		ideBody["budget_ceiling_micros"] = flags.budgetMicros
	}
	if flags.ttlDays > 0 {
		ideBody["expires_at"] = time.Now().Add(time.Duration(flags.ttlDays) * 24 * time.Hour).UTC().Format(time.RFC3339)
	}
	keyResp, status, err := doJSON(ctx, client, http.MethodPost, base+"/admin/v1/users/me/ide-keys", pat, ideBody, false)
	if err != nil {
		code := testharness.ExitNetwork
		if status == http.StatusForbidden || status == http.StatusUnauthorized {
			code = testharness.ExitSecurity
		}
		return cliError(code, i18n.T(loc, "cli.remote.login.err.ide_denied", "status", strconv.Itoa(status)), err)
	}
	secretKey, _ := keyResp["secret_key"].(string)
	if secretKey == "" {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.login.err.ide_denied", "status", "201"), nil)
	}
	defer clearString(&secretKey)

	snippet, err := notification.RenderAgentSnippet(profile, base, secretKey)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.snippet"), err)
	}
	configDir := flags.configDir
	if strings.TrimSpace(configDir) == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.login.err.home"), herr)
		}
		configDir = home
	}
	targetPath := filepath.Join(configDir, filepath.FromSlash(profile.ConfigRelPath))
	masked := maskKey(secretKey)
	previewSnippet := snippet
	if !flags.showKey {
		previewSnippet = strings.ReplaceAll(snippet, secretKey, masked)
	}
	result := map[string]any{
		"agent":            profile.ID,
		"user_code":        userCode,
		"verification_uri": verificationURI,
		"key_id":           keyResp["id"],
		"key_masked":       masked,
		"config_path":      targetPath,
		"snippet_preview":  previewSnippet,
		"written":          false,
	}
	if flags.noWrite || !flags.yes {
		// Safe default: diff preview only; rerun with --yes to write.
		return writeValue(opts.Stdout, outputFormat(opts), result)
	}
	if err := writeAgentConfig(targetPath, profile, snippet); err != nil {
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.login.err.write_failed"), err)
	}
	result["written"] = true
	// When the host wires a credential dir, also persist the minted PAT as
	// a named profile so ordinary remote commands work without env tokens.
	if strings.TrimSpace(opts.ConfigDir) != "" {
		org := strings.TrimSpace(flags.orgID)
		if org == "" {
			org = rawEnv(opts, "TANPOPO_ORG")
		}
		profileName := strings.TrimSpace(flags.profileName)
		if profileName == "" {
			profileName = "default"
		}
		if err := saveLoginProfile(opts, profileName, credentialProfile{
			AdminURL: base, Token: pat, Org: org,
			Project: strings.TrimSpace(flags.projectID), Env: strings.TrimSpace(flags.envID),
		}); err != nil {
			return err
		}
		result["profile"] = profileName
	}
	return writeValue(opts.Stdout, outputFormat(opts), result)
}

func pollDeviceToken(ctx context.Context, client *http.Client, base, deviceCode string, intervalSec, expiresInSec int) (string, error) {
	if intervalSec <= 0 {
		intervalSec = 1
	}
	if intervalSec > 30 {
		intervalSec = 30
	}
	maxPolls := 120
	if expiresInSec > 0 && intervalSec > 0 {
		maxPolls = expiresInSec/intervalSec + 2
		if maxPolls > 300 {
			maxPolls = 300
		}
	}
	for i := 0; i < maxPolls; i++ {
		if intervalSec > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(intervalSec) * time.Second):
			}
		}
		resp, _, _ := doJSON(ctx, client, http.MethodPost, base+"/admin/v1/auth/device/token", "", map[string]any{
			"device_code": deviceCode,
			"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		}, true)
		// Server returns the target AdminApiTokenResource shape
		// (plaintext_token_once, PAND-179 D-B); access_token stays
		// as client-side tolerance for older/self-hosted mocks.
		token, _ := resp["plaintext_token_once"].(string)
		if token == "" {
			token, _ = resp["access_token"].(string)
		}
		if token != "" {
			return token, nil
		}
		if code, _ := resp["error"].(string); code == "access_denied" || code == "expired_token" {
			return "", fmt.Errorf("device flow %s", code)
		}
	}
	return "", fmt.Errorf("device flow timed out")
}

func intFromAny(v any, fallback int) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	}
	return fallback
}

func maskKey(key string) string {
	if len(key) <= 8 {
		return "vk_tp_…"
	}
	return key[:6] + "…" + key[len(key)-4:]
}

func writeAgentConfig(targetPath string, profile notification.AgentProfile, snippet string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	if existing, err := os.ReadFile(targetPath); err == nil {
		backup := targetPath + ".tanpopo.bak"
		if werr := os.WriteFile(backup, existing, 0o600); werr != nil {
			return werr
		}
	}
	merged := mergeAgentSnippet(targetPath, profile, snippet)
	return os.WriteFile(targetPath, []byte(merged), 0o600)
}

func mergeAgentSnippet(targetPath string, profile notification.AgentProfile, snippet string) string {
	if !strings.HasSuffix(targetPath, ".json") {
		return snippet
	}
	// JSON targets (claude-code settings, cursor mcp): env-format
	// snippets merge under the "env" object; zed JSON merges at
	// top level. Existing unrelated keys are preserved.
	envUpdates := map[string]any{}
	topUpdates := map[string]any{}
	if profile.Format == "zed-settings" {
		var incoming map[string]any
		if json.Unmarshal([]byte(snippet), &incoming) == nil {
			for k, v := range incoming {
				topUpdates[k] = v
			}
		}
	} else {
		for _, line := range strings.Split(snippet, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "export ") {
				continue
			}
			kv := strings.TrimPrefix(line, "export ")
			key, value, found := strings.Cut(kv, "=")
			if found && key != "" {
				envUpdates[key] = value
			}
		}
	}
	if len(envUpdates) == 0 && len(topUpdates) == 0 {
		return snippet
	}
	obj := map[string]any{}
	if existing, err := os.ReadFile(targetPath); err == nil {
		_ = json.Unmarshal(existing, &obj)
	}
	if len(envUpdates) > 0 {
		envObj, _ := obj["env"].(map[string]any)
		if envObj == nil {
			envObj = map[string]any{}
		}
		for k, v := range envUpdates {
			envObj[k] = v
		}
		obj["env"] = envObj
	}
	for k, v := range topUpdates {
		obj[k] = v
	}
	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return snippet
	}
	return string(out) + "\n"
}

// agentConfigCommand groups `tanpopo agent-config doctor`.
func agentConfigCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	groupCmd := group("agent-config", i18n.T(loc, "cli.remote.agentconfig.short"))
	var agent, configPath, configDir, baseURL string
	doctor := &cobra.Command{
		Use:   "doctor",
		Short: i18n.T(loc, "cli.remote.agentconfig.doctor.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDoctor(opts, agent, configPath, configDir, baseURL)
		},
	}
	doctor.Flags().StringVar(&agent, "agent", "", i18n.T(loc, "cli.remote.login.agent.flag"))
	doctor.Flags().StringVar(&configPath, "config", "", i18n.T(loc, "cli.remote.agentconfig.config.flag"))
	doctor.Flags().StringVar(&configDir, "config-dir", "", i18n.T(loc, "cli.remote.login.configdir.flag"))
	doctor.Flags().StringVar(&baseURL, "base-url", "", i18n.T(loc, "cli.remote.agentconfig.baseurl.flag"))
	groupCmd.AddCommand(doctor)
	return groupCmd
}

func runDoctor(opts Options, agentID, configPath, configDir, baseURLFlag string) error {
	loc := resolveLocale(opts)
	files := map[string]string{}
	resolved := strings.TrimSpace(configPath)
	if resolved == "" && strings.TrimSpace(agentID) != "" {
		if profile, ok := notification.AgentProfileByID(strings.TrimSpace(agentID)); ok {
			dir := strings.TrimSpace(configDir)
			if dir == "" {
				home, _ := os.UserHomeDir()
				dir = home
			}
			resolved = filepath.Join(dir, filepath.FromSlash(profile.ConfigRelPath))
		}
	}
	if resolved != "" {
		if raw, err := os.ReadFile(resolved); err == nil {
			files[resolved] = string(raw)
		}
	}
	base := strings.TrimSpace(baseURLFlag)
	if base == "" {
		base = lookup(opts, "TANPOPO_URL")
	}
	if base == "" {
		for _, content := range files {
			for _, line := range strings.Split(content, "\n") {
				if strings.Contains(line, "://") {
					fields := strings.Fields(line)
					base = strings.Trim(fields[len(fields)-1], `", `)
					break
				}
			}
			if base != "" {
				break
			}
		}
	}
	hasKey := false
	for _, content := range files {
		if strings.Contains(content, "vk_tp_") {
			hasKey = true
		}
	}
	findings := notification.DoctorConfig(notification.DoctorInput{
		BaseURL:   base,
		Files:     files,
		HasAPIKey: hasKey,
	})
	rows := make([]map[string]any, 0, len(findings))
	hasError := false
	for _, f := range findings {
		if f.Severity == "error" {
			hasError = true
		}
		rows = append(rows, map[string]any{
			"code": f.Code, "severity": f.Severity, "remediation_key": f.RemediationKey,
		})
	}
	if err := writeValue(opts.Stdout, outputFormat(opts), map[string]any{"findings": rows}); err != nil {
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.err.format_failed"), err)
	}
	if hasError {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.agentconfig.doctor.err.findings"), nil)
	}
	return nil
}

func clearString(s *string) {
	if s == nil {
		return
	}
	*s = strings.Repeat("\x00", len(*s))
}

func loginStdin(opts Options) io.Reader {
	if opts.Stdin != nil {
		return opts.Stdin
	}
	return os.Stdin
}

func loginBaseURL(opts Options, adminURLFlag string) (string, *url.URL, error) {
	loc := resolveLocale(opts)
	base := strings.TrimSpace(adminURLFlag)
	if base == "" {
		target, terr := resolveRemoteTarget(opts)
		if terr != nil {
			return "", nil, terr
		}
		base = target.Base
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.url_invalid"), err)
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return "", nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.https_required"), nil)
	}
	return strings.TrimRight(base, "/"), parsed, nil
}

func validateLoginToken(ctx context.Context, client *http.Client, base, token string, loc i18n.Locale) error {
	_, status, err := doJSON(ctx, client, http.MethodGet, base+"/admin/v1/auth/session", token, nil, true)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.login.err.validate_failed"), err)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.login.err.token_rejected"), nil)
	}
	if status < 200 || status >= 300 {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.login.err.validate_failed", "status", strconv.Itoa(status)), nil)
	}
	return nil
}

func loginProfileValue(opts Options, fl loginFlags, base, token string) credentialProfile {
	org := strings.TrimSpace(fl.orgID)
	if org == "" {
		org = rawEnv(opts, "TANPOPO_ORG")
	}
	project := strings.TrimSpace(fl.projectID)
	if project == "" {
		project = rawEnv(opts, "TANPOPO_PROJECT")
	}
	envID := strings.TrimSpace(fl.envID)
	if envID == "" {
		envID = rawEnv(opts, "TANPOPO_ENV")
	}
	return credentialProfile{AdminURL: base, Token: token, Org: org, Project: project, Env: envID}
}

func runTokenLogin(cmd *cobra.Command, opts Options, fl loginFlags) error {
	loc := resolveLocale(opts)
	if !fl.tokenStdin {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.token_stdin_required"), nil)
	}
	base, parsed, err := loginBaseURL(opts, fl.adminURL)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(loginStdin(opts), 8192))
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.token_stdin_required"), err)
	}
	token := strings.TrimSpace(string(raw))
	defer clearString(&token)
	if token == "" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.token_stdin_required"), nil)
	}
	client, err := agentHTTPClient(opts, parsed)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.client_config"), err)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := validateLoginToken(ctx, client, base, token, loc); err != nil {
		return err
	}
	profileName := strings.TrimSpace(fl.profileName)
	if profileName == "" {
		profileName = "default"
	}
	if err := saveLoginProfile(opts, profileName, loginProfileValue(opts, fl, base, token)); err != nil {
		return err
	}
	return writeValue(opts.Stdout, outputFormat(opts), map[string]any{
		"profile":   profileName,
		"admin_url": base,
		"method":    strings.ToLower(strings.TrimSpace(fl.method)),
		"written":   true,
	})
}

func runOIDCDeviceLogin(cmd *cobra.Command, opts Options, fl loginFlags) error {
	loc := resolveLocale(opts)
	base, parsed, err := loginBaseURL(opts, fl.adminURL)
	if err != nil {
		return err
	}
	client, err := agentHTTPClient(opts, parsed)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.client_config"), err)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	authResp, status, err := doJSON(ctx, client, http.MethodPost, base+"/admin/v1/auth/device/authorize", "", map[string]any{
		"client": "tanpopo-cli",
	}, false)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.login.err.device_failed", "status", strconv.Itoa(status)), err)
	}
	deviceCode, _ := authResp["device_code"].(string)
	userCode, _ := authResp["user_code"].(string)
	verificationURI, _ := authResp["verification_uri"].(string)
	expiresIn := intFromAny(authResp["expires_in"], 300)
	interval := intFromAny(authResp["interval"], 5)
	if deviceCode == "" || userCode == "" {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.login.err.device_failed", "status", "200"), nil)
	}
	if opts.Stderr != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "Open %s and enter code %s\n", verificationURI, userCode)
	}
	token, err := pollDeviceToken(ctx, client, base, deviceCode, interval, expiresIn)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.login.err.device_expired"), err)
	}
	defer clearString(&token)
	if err := validateLoginToken(ctx, client, base, token, loc); err != nil {
		return err
	}
	profileName := strings.TrimSpace(fl.profileName)
	if profileName == "" {
		profileName = "default"
	}
	if err := saveLoginProfile(opts, profileName, loginProfileValue(opts, fl, base, token)); err != nil {
		return err
	}
	return writeValue(opts.Stdout, outputFormat(opts), map[string]any{
		"profile":   profileName,
		"admin_url": base,
		"method":    "oidc-device",
		"written":   true,
	})
}

// logoutCmd removes one named credential profile (`tanpopo logout`).
func logoutCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var profileName string
	cmd := &cobra.Command{
		Use:   "logout",
		Short: i18n.T(loc, "cli.remote.logout.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			name := strings.TrimSpace(profileName)
			if name == "" {
				name = strings.TrimSpace(opts.Profile)
			}
			if name == "" {
				name = "default"
			}
			store := newFileCredentialStore(opts)
			found, err := store.Delete(name)
			if errors.Is(err, errInsecureCredential) {
				return insecureCredentialError(loc)
			}
			if err != nil {
				return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.logout.err.failed"), err)
			}
			if !found {
				return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.logout.err.not_found", "profile", name), nil)
			}
			return writeValue(opts.Stdout, outputFormat(opts), map[string]any{
				"profile":    name,
				"logged_out": true,
			})
		},
	}
	cmd.Flags().StringVar(&profileName, "profile", "", i18n.T(loc, "cli.remote.login.profile.flag"))
	return cmd
}

// whoamiCmd prints the current session principal (`tanpopo whoami`).
func whoamiCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var profileName string
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: i18n.T(loc, "cli.remote.whoami.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			effective := opts
			if strings.TrimSpace(profileName) != "" {
				effective.Profile = strings.TrimSpace(profileName)
			}
			return runRequest(cmd, effective, endpoint{"whoami", i18n.T(loc, "cli.remote.whoami.short"), "/admin/v1/auth/session"}, http.MethodGet, nil)
		},
	}
	cmd.Flags().StringVar(&profileName, "profile", "", i18n.T(loc, "cli.remote.login.profile.flag"))
	return cmd
}
