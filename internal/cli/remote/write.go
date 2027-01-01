// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// TP-IMP-0093 (FEAT-123/BR-123-01/03, AC-123-01/02): generic authenticated
// remote write engine. Every DOC-12 §1.3 remote noun-verb with a real
// Admin API operation binds here as data (verbSpec table in verbs.go);
// execution enforces credential resolution, HTTPS-or-loopback targeting,
// SSRF-guarded transport, If-Match on updates, zero-argv secret hygiene,
// and table/json/yaml output parity.

type bodyMode int

const (
	bodyNone bodyMode = iota
	bodyPayload
	bodyAction
	bodySecret
)

type verbSpec struct {
	Use         string
	ShortKey    string
	Aliases     []string
	Method      string
	Path        string
	Body        bodyMode
	IfMatch     bool
	List        bool
	Secret      bool
	ActionField string
	ActionValue string
	SecretField string
	ExpiredOK   bool
}

type verbFlags struct {
	payload        string
	file           string
	set            []string
	ifMatch        string
	fromStdin      bool
	fromFile       string
	limit          int
	cursor         string
	includeExpired bool
}

var secretFlagNames = map[string]bool{
	"token": true, "password": true, "secret": true, "api-key": true,
	"apikey": true, "secret-value": true, "authorization": true,
}

var secretBodyKeys = map[string]bool{
	"secret_value": true, "secret": true, "password": true, "token": true,
}

func validateRemoteBase(base string, loc i18n.Locale) (*url.URL, error) {
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.url_invalid"), err)
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.https_required"), nil)
	}
	return parsed, nil
}

func checkSecretArgv(cmd *cobra.Command, loc i18n.Locale) error {
	var bad string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if secretFlagNames[strings.ToLower(f.Name)] && strings.TrimSpace(f.Value.String()) != "" {
			bad = f.Name
		}
	})
	if bad != "" {
		return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.argv_secret"), nil)
	}
	return nil
}

func decodeBodyFile(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	var generic any
	if json.Valid(trimmed) {
		if err := json.Unmarshal(trimmed, &generic); err != nil {
			return nil, err
		}
	} else if err := yaml.Unmarshal(trimmed, &generic); err != nil {
		return nil, err
	}
	object, _ := generic.(map[string]any)
	if object == nil {
		return nil, fmt.Errorf("body must be a JSON/YAML object")
	}
	return normalizeValue(object).(map[string]any), nil
}

func normalizeValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = normalizeValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = normalizeValue(item)
		}
		return out
	default:
		return value
	}
}

func applySetPairs(body map[string]any, pairs []string) error {
	for _, pair := range pairs {
		key, valueText, ok := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return fmt.Errorf("invalid --set %q, want key=value", pair)
		}
		var value any = valueText
		var decoded any
		if err := json.Unmarshal([]byte(valueText), &decoded); err == nil {
			value = decoded
		}
		body[key] = value
	}
	return nil
}

func scanSecretBodyKeys(body map[string]any) bool {
	return scanSecretValue(body)
}

// scanSecretValue walks nested objects/arrays after normalizeValue so a
// secret key buried in a --payload/--set JSON value is refused like a
// top-level one (argv exposure is the threat, at any depth).
func scanSecretValue(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if secretBodyKeys[strings.ToLower(key)] || scanSecretValue(item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if scanSecretValue(item) {
				return true
			}
		}
	}
	return false
}

func buildVerbBody(cmd *cobra.Command, opts Options, spec verbSpec, fl verbFlags, loc i18n.Locale) ([]byte, error) {
	if spec.Body == bodyNone {
		return nil, nil
	}
	body := map[string]any{}
	if spec.Body == bodySecret {
		field := spec.SecretField
		if field == "" {
			field = "secret_value"
		}
		if err := applySetPairs(body, fl.set); err != nil {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.set_invalid"), err)
		}
		if _, exists := body[field]; exists {
			// Secret supplied via --set/argv instead of stdin/file.
			return nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.argv_secret"), nil)
		}
		if scanSecretBodyKeys(body) {
			// Nested secret key supplied via --set JSON on argv.
			return nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.argv_secret"), nil)
		}
		if fl.fromStdin && strings.TrimSpace(fl.fromFile) != "" {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.secret_source_conflict"), nil)
		}
		if !fl.fromStdin && strings.TrimSpace(fl.fromFile) == "" {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.secret_source_required"), nil)
		}
		if strings.TrimSpace(fl.payload) != "" || strings.TrimSpace(fl.file) != "" {
			return nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.argv_secret"), nil)
		}
		var raw []byte
		var err error
		if fl.fromStdin {
			stdin := opts.Stdin
			if stdin == nil {
				stdin = os.Stdin
			}
			raw, err = io.ReadAll(io.LimitReader(stdin, (1<<20)+1))
		} else {
			info, serr := os.Stat(fl.fromFile)
			if serr != nil {
				return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.secret_read_failed"), serr)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
				return nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.file_insecure"), nil)
			}
			raw, err = os.ReadFile(fl.fromFile)
		}
		if err != nil || len(raw) > 1<<20 {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.secret_read_failed"), err)
		}
		value := strings.TrimRight(string(raw), "\r\n")
		if strings.TrimSpace(value) == "" {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.secret_read_failed"), nil)
		}
		body[field] = value
		out, err := json.Marshal(body)
		if err != nil {
			return nil, cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.err.format_failed"), err)
		}
		return out, nil
	}
	if strings.TrimSpace(fl.file) != "" {
		raw, err := os.ReadFile(fl.file)
		if err != nil {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.file_read_failed"), err)
		}
		if len(raw) > 1<<20 {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.payload_size"), nil)
		}
		decoded, err := decodeBodyFile(raw)
		if err != nil {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.payload_invalid"), err)
		}
		body = decoded
	}
	if strings.TrimSpace(fl.payload) != "" {
		text := fl.payload
		if strings.HasPrefix(text, "@") {
			raw, err := os.ReadFile(strings.TrimPrefix(text, "@"))
			if err != nil {
				return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.file_read_failed"), err)
			}
			text = string(raw)
		}
		if len(text) > 1<<20 {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.payload_size"), nil)
		}
		decoded, err := decodeBodyFile([]byte(text))
		if err != nil {
			return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.payload_invalid"), err)
		}
		for key, value := range decoded {
			body[key] = value
		}
	}
	if err := applySetPairs(body, fl.set); err != nil {
		return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.set_invalid"), err)
	}
	if scanSecretBodyKeys(body) {
		return nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.argv_secret"), nil)
	}
	if spec.Body == bodyAction && spec.ActionField != "" {
		body[spec.ActionField] = spec.ActionValue
	}
	out, err := json.Marshal(body)
	if err != nil {
		return nil, cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.err.format_failed"), err)
	}
	if len(out) > 1<<20 {
		return nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.payload_size"), nil)
	}
	return out, nil
}

func buildVerbCommand(opts Options, spec verbSpec) *cobra.Command {
	loc := resolveLocale(opts)
	fl := verbFlags{}
	cmd := &cobra.Command{
		Use:   spec.Use,
		Short: i18n.T(loc, spec.ShortKey),
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVerb(cmd, opts, spec, fl, args)
		},
	}
	if len(spec.Aliases) > 0 {
		cmd.Aliases = spec.Aliases
	}
	if spec.Body == bodySecret {
		cmd.Flags().BoolVar(&fl.fromStdin, "from-stdin", false, i18n.T(loc, "cli.remote.write.flag.from_stdin"))
		cmd.Flags().StringVar(&fl.fromFile, "from-file", "", i18n.T(loc, "cli.remote.write.flag.from_file"))
	}
	if spec.Body != bodyNone {
		cmd.Flags().StringVar(&fl.payload, "payload", "", i18n.T(loc, "cli.remote.write.flag.payload"))
		cmd.Flags().StringVar(&fl.file, "file", "", i18n.T(loc, "cli.remote.write.flag.file"))
		cmd.Flags().StringArrayVar(&fl.set, "set", nil, i18n.T(loc, "cli.remote.write.flag.set"))
	}
	if spec.IfMatch {
		cmd.Flags().StringVar(&fl.ifMatch, "if-match", "", i18n.T(loc, "cli.remote.write.flag.if_match"))
	}
	if spec.List {
		cmd.Flags().IntVar(&fl.limit, "limit", 0, i18n.T(loc, "cli.remote.write.flag.limit"))
		cmd.Flags().StringVar(&fl.cursor, "cursor", "", i18n.T(loc, "cli.remote.write.flag.cursor"))
		if spec.ExpiredOK {
			cmd.Flags().BoolVar(&fl.includeExpired, "include-expired", false, i18n.T(loc, "cli.remote.write.flag.include_expired"))
		}
	}
	return cmd
}

func runVerb(cmd *cobra.Command, opts Options, spec verbSpec, fl verbFlags, args []string) error {
	loc := resolveLocale(opts)
	if err := checkSecretArgv(cmd, loc); err != nil {
		return err
	}
	format := strings.ToLower(strings.TrimSpace(outputFormat(opts)))
	if format != "json" && format != "yaml" && format != "table" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.err.output_format"), nil)
	}
	placeholders := strings.Count(spec.Path, "{")
	if len(args) != placeholders {
		if spec.Secret {
			return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.argv_secret"), nil)
		}
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.arg_count", "use", spec.Use, "want", strconv.Itoa(placeholders), "got", strconv.Itoa(len(args))), nil)
	}
	if spec.IfMatch && strings.TrimSpace(fl.ifMatch) == "" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.if_match_required"), nil)
	}
	target, terr := resolveRemoteTarget(opts)
	if terr != nil {
		return terr
	}
	if target.Token == "" {
		return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.token_required"), nil)
	}
	parsed, err := validateRemoteBase(target.Base, loc)
	if err != nil {
		return err
	}
	path := spec.Path
	for _, arg := range args {
		idx := strings.Index(path, "{")
		end := strings.Index(path[idx:], "}")
		if idx < 0 || end < 0 {
			break
		}
		path = path[:idx] + url.PathEscape(arg) + path[idx+end+1:]
	}
	payload, err := buildVerbBody(cmd, opts, spec, fl, loc)
	if err != nil {
		return err
	}
	apiURL := strings.TrimRight(target.Base, "/") + path
	if spec.List && (fl.limit > 0 || strings.TrimSpace(fl.cursor) != "" || fl.includeExpired) {
		query := url.Values{}
		if fl.limit > 0 {
			query.Set("limit", strconv.Itoa(fl.limit))
		}
		if strings.TrimSpace(fl.cursor) != "" {
			query.Set("cursor", strings.TrimSpace(fl.cursor))
		}
		if fl.includeExpired {
			query.Set("include_expired", "true")
		}
		apiURL += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(cmd.Context(), spec.Method, apiURL, bytes.NewReader(payload))
	if err != nil {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.request_invalid"), err)
	}
	req.Header.Set("Authorization", "Bearer "+target.Token)
	req.Header.Set("Accept-Language", string(loc))
	if target.Org != "" {
		req.Header.Set("X-Tanpopo-Org-Id", target.Org)
	}
	if strings.TrimSpace(fl.ifMatch) != "" {
		req.Header.Set("If-Match", strings.TrimSpace(fl.ifMatch))
	}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	client := opts.Client
	if client == nil {
		client, err = adminClient(parsed)
		if err != nil {
			return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.client_config"), err)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.request_failed"), err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.read_failed"), err)
	}
	if len(body) > maxResponseBytes {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.err.response_size"), nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return statusError(loc, resp.StatusCode)
	}
	var value any
	if len(bytes.TrimSpace(body)) == 0 {
		value = map[string]any{"status": resp.StatusCode}
	} else if err := json.Unmarshal(body, &value); err != nil {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.err.invalid_json"), err)
	}
	if err := writeValue(opts.Stdout, format, value); err != nil {
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.err.format_failed"), err)
	}
	return nil
}
