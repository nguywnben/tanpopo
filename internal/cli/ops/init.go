// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// TP-IMP-0093 (FEAT-119/BR-119-01, AC-119-01/02): headless `tanpopo init`
// Day-0 quickstart. Mirrors the Console /setup atomic bootstrap contract:
// status probe, optional local-preset probe, single POST
// /admin/v1/bootstrap/complete (410 on replay; preset IMDS literal-host
// pre-check plus the egress metadata-address backstop),
// one-time virtual key receipt. Secrets are read only from stdin/files,
// never from argv literals.

type initPreset struct {
	Adapter  string
	Billing  string
	Endpoint string
	Model    string
	Local    bool
}

// Commercial preset endpoints resolve from the curated provider catalog
// (internal/provider/catalog/templates.go, the NEG-1-exempt registry);
// Core files must not embed vendor hostnames directly. Local presets
// keep loopback literals, which also satisfy the HTTPS-off-loopback rule.
var initPresets = map[string]initPreset{
	"openai":            {Adapter: "openai", Billing: "COMMERCIAL_API", Model: "gpt-4o-mini"},
	"anthropic":         {Adapter: "anthropic", Billing: "COMMERCIAL_API", Model: "claude-3-5-sonnet-latest"},
	"gemini":            {Adapter: "gemini", Billing: "COMMERCIAL_API", Model: "gemini-2.0-flash"},
	"openai-compatible": {Adapter: "openai-compatible", Billing: "COMMERCIAL_API", Endpoint: "https://api.example.com", Model: "gpt-4o-mini"},
	"vllm":              {Adapter: "openai-compatible", Billing: "SELF_HOSTED_INFRA", Endpoint: "http://127.0.0.1:8000", Model: "llama3.2", Local: true},
	"ollama":            {Adapter: "ollama", Billing: "SELF_HOSTED_INFRA", Endpoint: "http://127.0.0.1:11434", Model: "llama3.2", Local: true},
}

func initPresetEndpoint(slug string, preset initPreset) string {
	if !preset.Local {
		if tmpl, ok := catalog.TemplateBySlug(slug); ok {
			return tmpl.EndpointURL
		}
	}
	return preset.Endpoint
}

type initFlags struct {
	nonInteractive bool
	provider       string
	endpointURL    string
	ollamaURL      string
	model          string
	secretStdin    bool
	passwordStdin  bool
	adminURL       string
	tokenFile      string
	ownerEmail     string
	orgName        string
	projectName    string
	connName       string
	custodyAck     bool
}

func newInitCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	fl := initFlags{orgName: "Default Organization", projectName: "default"}
	cmd := &cobra.Command{
		Use:   "init",
		Short: i18n.T(loc, "cli.ops.init.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runInit(cmd, opts, fl)
		},
	}
	cmd.Flags().BoolVar(&fl.nonInteractive, "non-interactive", false, i18n.T(loc, "cli.ops.init.flag.non_interactive"))
	cmd.Flags().StringVar(&fl.provider, "provider", "", i18n.T(loc, "cli.ops.init.flag.provider"))
	cmd.Flags().StringVar(&fl.endpointURL, "endpoint-url", "", i18n.T(loc, "cli.ops.init.flag.endpoint_url"))
	cmd.Flags().StringVar(&fl.ollamaURL, "ollama-url", "", i18n.T(loc, "cli.ops.init.flag.ollama_url"))
	cmd.Flags().StringVar(&fl.model, "model", "", i18n.T(loc, "cli.ops.init.flag.model"))
	cmd.Flags().BoolVar(&fl.secretStdin, "secret-stdin", false, i18n.T(loc, "cli.ops.init.flag.secret_stdin"))
	cmd.Flags().BoolVar(&fl.passwordStdin, "password-stdin", false, i18n.T(loc, "cli.ops.init.flag.password_stdin"))
	cmd.Flags().StringVar(&fl.adminURL, "admin-url", "", i18n.T(loc, "cli.ops.init.flag.admin_url"))
	cmd.Flags().StringVar(&fl.tokenFile, "bootstrap-token-file", "", i18n.T(loc, "cli.ops.init.flag.token_file"))
	cmd.Flags().StringVar(&fl.ownerEmail, "owner-email", "", i18n.T(loc, "cli.ops.init.flag.owner_email"))
	cmd.Flags().StringVar(&fl.orgName, "org", fl.orgName, i18n.T(loc, "cli.ops.init.flag.org"))
	cmd.Flags().StringVar(&fl.projectName, "project", fl.projectName, i18n.T(loc, "cli.ops.init.flag.project"))
	cmd.Flags().StringVar(&fl.connName, "connection-name", "", i18n.T(loc, "cli.ops.init.flag.connection_name"))
	cmd.Flags().BoolVar(&fl.custodyAck, "custody-acknowledged", false, i18n.T(loc, "cli.ops.init.flag.custody"))
	return cmd
}

func initStdin(opts Options) io.Reader {
	if opts.Stdin != nil {
		return opts.Stdin
	}
	return os.Stdin
}

func initStderr(opts Options) io.Writer {
	if opts.Stderr != nil {
		return opts.Stderr
	}
	return os.Stderr
}

type initSecrets struct {
	password string
	secret   string
}

func readInitSecrets(loc i18n.Locale, opts Options, fl initFlags, reader *bufio.Reader) (initSecrets, error) {
	var out initSecrets
	if fl.secretStdin && fl.passwordStdin {
		return out, cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.stdin_conflict"), nil)
	}
	readLine := func() (string, error) {
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if fl.secretStdin {
		first, err := readLine()
		if err != nil {
			return out, cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.stdin_empty"), err)
		}
		out.password = first
		second, _ := readLine()
		out.secret = strings.TrimSpace(second)
		return out, nil
	}
	if fl.passwordStdin {
		raw, err := io.ReadAll(reader)
		if err != nil {
			return out, cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.stdin_empty"), err)
		}
		out.password = strings.TrimSpace(string(raw))
		return out, nil
	}
	if fl.nonInteractive {
		return out, cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.password_required"), nil)
	}
	// Interactive: prompt on stderr. On a TTY the password is read with
	// echo disabled (fail closed where no-echo is unavailable); piped
	// stdin keeps the scripted line read.
	if _, err := fmt.Fprint(initStderr(opts), i18n.T(loc, "cli.ops.init.prompt.password")); err != nil {
		return out, cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.init.err.prompt"), err)
	}
	if stdinIsTerminal(opts) {
		password, nerr := readPasswordNoEcho(opts)
		if nerr != nil {
			return out, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.ops.init.err.password_tty_unavailable"), nerr)
		}
		_, _ = fmt.Fprintln(initStderr(opts))
		out.password = password
		return out, nil
	}
	line, err := readLine()
	if err != nil && strings.TrimSpace(line) == "" {
		return out, cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.stdin_empty"), err)
	}
	out.password = strings.TrimRight(line, "\r\n")
	return out, nil
}

func promptInitValue(opts Options, reader *bufio.Reader, label string) (string, error) {
	if _, err := fmt.Fprint(initStderr(opts), label); err != nil {
		return "", err
	}
	line, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return "", err
	}
	return strings.TrimSpace(strings.TrimRight(line, "\r\n")), nil
}

func isIMDSHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	return lower == "169.254.169.254" || lower == "fd00:ec2::254" || lower == "[fd00:ec2::254]"
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func stdinIsTerminal(opts Options) bool {
	file, ok := initStdin(opts).(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func initGuardedClient(opts Options, rawURL string) (*http.Client, *url.URL, string, error) {
	if opts.HTTPClient != nil {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return nil, nil, "", err
		}
		return opts.HTTPClient, parsed, strings.TrimRight(rawURL, "/"), nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, nil, "", errors.New("invalid URL")
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil {
		return nil, nil, "", errors.New("invalid port")
	}
	policy := egress.Policy{AllowedHosts: []string{parsed.Host}, AllowedPorts: []int{portNumber}, RequireTLS: parsed.Scheme == "https"}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		policy.AllowPrivateIP = true
		policy.AllowedCIDRs = []string{"127.0.0.0/8", "::1/128"}
	} else if ip, perr := netip.ParseAddr(host); perr == nil && (ip.IsPrivate() || ip.IsLoopback()) {
		policy.AllowPrivateIP = true
		if ip.Is4() {
			policy.AllowedCIDRs = []string{netip.PrefixFrom(ip, 32).String()}
		} else {
			policy.AllowedCIDRs = []string{netip.PrefixFrom(ip, 128).String()}
		}
	}
	client, err := egress.NewGuardedHTTPClient(egress.ClientConfig{Policy: policy, Timeout: 15 * time.Second, MaxRedirects: -1, DenyCrossOriginRedirects: true})
	if err != nil {
		return nil, nil, "", err
	}
	return client, parsed, strings.TrimRight(rawURL, "/"), nil
}

func initDoJSON(ctx context.Context, client *http.Client, method, target string, payload any) (map[string]any, int, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	decoded := map[string]any{}
	_ = json.Unmarshal(raw, &decoded)
	return decoded, resp.StatusCode, nil
}

func initStatusError(loc i18n.Locale, status int) error {
	switch {
	case status == http.StatusGone:
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.ops.init.err.already_initialized"), nil)
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.ops.init.err.http_status", "status", strconv.Itoa(status)), nil)
	case status >= 500:
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.init.err.http_status", "status", strconv.Itoa(status)), nil)
	default:
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.ops.init.err.http_status", "status", strconv.Itoa(status)), nil)
	}
}

func readBootstrapToken(opts Options, fl initFlags, loc i18n.Locale) (string, error) {
	path := strings.TrimSpace(fl.tokenFile)
	if path == "" {
		path = envVal("TANPOPO_BOOTSTRAP_TOKEN_FILE")
	}
	if path == "" {
		path = filepath.Join(opts.DataRoot, "bootstrap.token")
	}
	if path == "" {
		path = filepath.Join("data", "bootstrap.token")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.token_missing"), err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", cliError(testharness.ExitSecurity, i18n.T(loc, "cli.ops.init.err.token_insecure"), nil)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.token_missing"), err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.token_missing"), nil)
	}
	return token, nil
}

func localAllowedCIDRs(endpoint string) []string {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return []string{"127.0.0.1/32"}
	}
	host := parsed.Hostname()
	if ip, perr := netip.ParseAddr(host); perr == nil && ip.Is4() {
		return []string{netip.PrefixFrom(ip, 32).String()}
	}
	return []string{"127.0.0.1/32"}
}

func runInit(cmd *cobra.Command, opts Options, fl initFlags) error {
	loc := resolveLocale(opts)
	format := outputFormat(opts.OutputFormat)
	if !validOutputFormat(format) {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.err.output_format"), nil)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	reader := bufio.NewReader(initStdin(opts))

	// Resolve provider preset + endpoint before any network call so IMDS
	// refusal happens locally with zero requests (AC-119-02).
	var preset *initPreset
	endpoint := strings.TrimSpace(fl.endpointURL)
	if strings.TrimSpace(fl.ollamaURL) != "" {
		endpoint = strings.TrimSpace(fl.ollamaURL)
		if strings.TrimSpace(fl.provider) == "" {
			fl.provider = "ollama"
		}
	}
	if slug := strings.TrimSpace(fl.provider); slug != "" {
		p, ok := initPresets[strings.ToLower(slug)]
		if !ok {
			return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.provider_unknown", "provider", slug), nil)
		}
		preset = &p
		if endpoint == "" {
			endpoint = initPresetEndpoint(strings.ToLower(slug), p)
		}
	}
	model := strings.TrimSpace(fl.model)
	if preset != nil && model == "" {
		model = preset.Model
	}
	if preset != nil {
		if parsed, perr := url.Parse(endpoint); perr != nil || parsed.Host == "" {
			return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.endpoint_invalid"), perr)
		} else if isIMDSHost(parsed.Hostname()) {
			return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.ops.init.err.imds_blocked"), nil)
		} else if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
			// Day-0 secrets must never traverse plaintext HTTP off-loopback.
			return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.ops.init.err.insecure_url"), nil)
		}
	}

	adminURL := strings.TrimSpace(fl.adminURL)
	if adminURL == "" {
		adminURL = envVal("TANPOPO_URL")
	}
	if adminURL == "" {
		adminURL = "http://127.0.0.1:8080"
	}
	if parsed, perr := url.Parse(adminURL); perr == nil && parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		// The bootstrap token and owner password must never traverse
		// plaintext HTTP off-loopback (same rule as the remote client).
		return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.ops.init.err.insecure_url"), nil)
	}
	adminClient, _, adminBase, err := initGuardedClient(opts, adminURL)
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.admin_url_invalid"), err)
	}
	statusResp, statusCode, serr := initDoJSON(ctx, adminClient, http.MethodGet, adminBase+"/admin/v1/bootstrap/status", nil)
	if serr != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.ops.init.err.status_failed"), serr)
	}
	if statusCode < 200 || statusCode >= 300 {
		return initStatusError(loc, statusCode)
	}
	if initialized, _ := statusResp["initialized"].(bool); initialized {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.ops.init.err.already_initialized"), nil)
	}

	secrets, err := readInitSecrets(loc, opts, fl, reader)
	if err != nil {
		return err
	}
	defer func() {
		clearStringLocal(&secrets.password)
		clearStringLocal(&secrets.secret)
	}()
	if len(secrets.password) < 12 {
		// Interactive prompts already read a line; server enforces the
		// same floor. Fail locally without echoing the value.
		if fl.nonInteractive || fl.passwordStdin || fl.secretStdin {
			return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.password_short"), nil)
		}
	}
	ownerEmail := strings.TrimSpace(fl.ownerEmail)
	orgName := strings.TrimSpace(fl.orgName)
	projectName := strings.TrimSpace(fl.projectName)
	if !fl.nonInteractive && ownerEmail == "" {
		value, perr := promptInitValue(opts, reader, i18n.T(loc, "cli.ops.init.prompt.owner_email"))
		if perr != nil {
			return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.stdin_empty"), perr)
		}
		ownerEmail = value
	}
	if ownerEmail == "" || !strings.Contains(ownerEmail, "@") {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.owner_email"), nil)
	}
	if orgName == "" || projectName == "" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.org_project"), nil)
	}
	custody := fl.custodyAck
	if !custody && !fl.nonInteractive {
		answer, perr := promptInitValue(opts, reader, i18n.T(loc, "cli.ops.init.prompt.custody"))
		if perr != nil {
			return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.stdin_empty"), perr)
		}
		custody = strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes")
	}
	if !custody {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.custody_required"), nil)
	}
	token, err := readBootstrapToken(opts, fl, loc)
	if err != nil {
		return err
	}
	defer clearStringLocal(&token)

	probe := "skipped"
	if preset != nil && preset.Local {
		probe = probeLocalEndpoint(ctx, opts, endpoint)
	}
	payload := map[string]any{
		"bootstrap_token":                token,
		"owner_email":                    ownerEmail,
		"owner_password":                 secrets.password,
		"org_name":                       orgName,
		"project_name":                   projectName,
		"master_kek_backup_acknowledged": true,
	}
	if preset != nil {
		region := "US"
		if preset.Local {
			region = "ON_PREM"
		}
		connName := strings.TrimSpace(fl.connName)
		if connName == "" {
			connName = "Primary connection"
		}
		conn := map[string]any{
			"adapter_id":       preset.Adapter,
			"name":             connName,
			"billing_mode":     preset.Billing,
			"endpoint_url":     endpoint,
			"allow_private_ip": preset.Local,
			"model_id":         model,
			"data_region":      region,
		}
		if preset.Local {
			conn["allowed_cidrs"] = localAllowedCIDRs(endpoint)
		} else {
			if strings.TrimSpace(secrets.secret) == "" {
				return cliError(testharness.ExitValidation, i18n.T(loc, "cli.ops.init.err.provider_secret_required"), nil)
			}
			conn["secret_value"] = secrets.secret
		}
		payload["initial_connection"] = conn
	}
	respBody, code, perr := initDoJSON(ctx, adminClient, http.MethodPost, adminBase+"/admin/v1/bootstrap/complete", payload)
	if perr != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.ops.init.err.complete_failed"), perr)
	}
	if code < 200 || code >= 300 {
		return initStatusError(loc, code)
	}
	receipt := map[string]any{
		"status":       "INITIALIZED",
		"org_name":     orgName,
		"project_name": projectName,
		"owner_email":  ownerEmail,
		"probe":        probe,
	}
	if preset != nil {
		receipt["provider"] = map[string]any{
			"preset":       strings.ToLower(strings.TrimSpace(fl.provider)),
			"adapter_id":   preset.Adapter,
			"endpoint_url": endpoint,
			"model_id":     model,
			"billing_mode": preset.Billing,
		}
	}
	if vk, ok := respBody["initial_virtual_key"].(map[string]any); ok && len(vk) > 0 {
		receipt["initial_virtual_key"] = vk
	}
	out := opts.Stdout
	if out == nil {
		out = io.Discard
	}
	return writeResult(out, format, receipt)
}

func probeLocalEndpoint(ctx context.Context, opts Options, endpoint string) string {
	client, _, base, err := initGuardedClient(opts, endpoint)
	if err != nil {
		return "unreachable"
	}
	probeURL := strings.TrimRight(base, "/") + "/v1/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return "unreachable"
	}
	resp, err := client.Do(req)
	if err != nil {
		return "unreachable"
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return "ok"
}

func clearStringLocal(s *string) {
	if s == nil {
		return
	}
	for i := range *s {
		(*s) = (*s)[:i] + "\x00" + (*s)[i+1:]
	}
	*s = ""
}
