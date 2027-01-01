// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/cli/sanitize"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// TP-IMP-0075 (FEAT-047/048/053): `tanpopo traces list|get|export|tail`
// backed by the Admin API metadata surfaces. All requests reuse the
// remote command guardrails (SSRF-guarded client, bearer admin token,
// HTTPS-or-loopback base URL) from commands.go.

type traceFilterFlags struct {
	envID     string
	projectID string
	status    string
	model     string
	errorCode string
	plane     string
	from      string
	to        string
	limit     int
}

func (f traceFilterFlags) query() url.Values {
	q := url.Values{}
	set := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			q.Set(key, strings.TrimSpace(value))
		}
	}
	set("env_id", f.envID)
	set("project_id", f.projectID)
	set("status", f.status)
	set("model", f.model)
	set("error_code", f.errorCode)
	set("plane", f.plane)
	set("from", f.from)
	set("to", f.to)
	if f.limit > 0 {
		q.Set("limit", strconv.Itoa(f.limit))
	}
	return q
}

func addTraceFilterFlags(cmd *cobra.Command, loc i18n.Locale, f *traceFilterFlags) {
	flags := cmd.Flags()
	flags.StringVar(&f.envID, "env", f.envID, i18n.T(loc, "cli.remote.traces.flag.env"))
	flags.StringVar(&f.projectID, "project", f.projectID, i18n.T(loc, "cli.remote.traces.flag.project"))
	flags.StringVar(&f.status, "status", f.status, i18n.T(loc, "cli.remote.traces.flag.status"))
	flags.StringVar(&f.model, "model", f.model, i18n.T(loc, "cli.remote.traces.flag.model"))
	flags.StringVar(&f.errorCode, "error-code", f.errorCode, i18n.T(loc, "cli.remote.traces.flag.error_code"))
	flags.StringVar(&f.plane, "plane", f.plane, i18n.T(loc, "cli.remote.traces.flag.plane"))
	flags.StringVar(&f.from, "from", f.from, i18n.T(loc, "cli.remote.traces.flag.from"))
	flags.StringVar(&f.to, "to", f.to, i18n.T(loc, "cli.remote.traces.flag.to"))
	flags.IntVar(&f.limit, "limit", f.limit, i18n.T(loc, "cli.remote.traces.flag.limit"))
}

func tracesCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	cmd := group("traces", i18n.T(loc, "cli.remote.traces.short"))
	list := &traceFilterFlags{}
	listCmd := &cobra.Command{
		Use:   "list",
		Short: i18n.T(loc, "cli.remote.traces.list.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTracesJSON(cmd, opts, "/admin/v1/traces", list.query())
		},
	}
	addTraceFilterFlags(listCmd, loc, list)
	cmd.AddCommand(listCmd)

	getCmd := &cobra.Command{
		Use:   "get <request-id>",
		Short: i18n.T(loc, "cli.remote.traces.get.short"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTracesJSON(cmd, opts, "/admin/v1/traces/"+url.PathEscape(args[0]), nil)
		},
	}
	cmd.AddCommand(getCmd)

	exportFlags := &traceFilterFlags{}
	exportFormat := "jsonl"
	exportCmd := &cobra.Command{
		Use:   "export",
		Short: i18n.T(loc, "cli.remote.traces.export.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTracesExport(cmd, opts, exportFormat, exportFlags)
		},
	}
	addTraceFilterFlags(exportCmd, loc, exportFlags)
	exportCmd.Flags().StringVar(&exportFormat, "format", exportFormat, i18n.T(loc, "cli.remote.traces.flag.format"))
	cmd.AddCommand(exportCmd)

	tailFlags := &traceFilterFlags{}
	errorsOnly := false
	tailCmd := &cobra.Command{
		Use:   "tail",
		Short: i18n.T(loc, "cli.remote.traces.tail.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTracesTail(cmd, opts, tailFlags, errorsOnly)
		},
	}
	tailCmd.Flags().StringVar(&tailFlags.projectID, "project", tailFlags.projectID, i18n.T(loc, "cli.remote.traces.flag.project"))
	tailCmd.Flags().StringVar(&tailFlags.model, "route", tailFlags.model, i18n.T(loc, "cli.remote.traces.flag.route"))
	tailCmd.Flags().BoolVar(&errorsOnly, "errors-only", errorsOnly, i18n.T(loc, "cli.remote.traces.flag.errors_only"))
	cmd.AddCommand(tailCmd)
	return cmd
}

func tracesStdout(cmd *cobra.Command, opts Options) io.Writer {
	if opts.Stdout != nil {
		return opts.Stdout
	}
	return cmd.OutOrStdout()
}

// tracesAdminRequest builds a guarded Admin API request with the same
// validation posture as runRequest (commands.go).
func tracesAdminRequest(cmd *cobra.Command, opts Options, method, path string, query url.Values) (*http.Request, *http.Client, error) {
	loc := resolveLocale(opts)
	target, terr := resolveRemoteTarget(opts)
	if terr != nil {
		return nil, nil, terr
	}
	base, token, org := target.Base, target.Token, target.Org
	if token == "" {
		return nil, nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.token_required"), nil)
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.url_invalid"), err)
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return nil, nil, cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.err.https_required"), nil)
	}
	apiURL := strings.TrimRight(base, "/") + path
	if len(query) > 0 {
		apiURL += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(cmd.Context(), method, apiURL, nil)
	if err != nil {
		return nil, nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.request_invalid"), err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept-Language", string(loc))
	if org != "" {
		req.Header.Set("X-Tanpopo-Org-Id", org)
	}
	client := opts.Client
	if client == nil {
		client, err = adminClient(parsed)
		if err != nil {
			return nil, nil, cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.err.client_config"), err)
		}
	}
	return req, client, nil
}

func runTracesJSON(cmd *cobra.Command, opts Options, path string, query url.Values) error {
	loc := resolveLocale(opts)
	format := strings.ToLower(strings.TrimSpace(outputFormat(opts)))
	if format != "json" && format != "yaml" && format != "table" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.err.output_format"), nil)
	}
	req, client, err := tracesAdminRequest(cmd, opts, http.MethodGet, path, query)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.request_failed"), err)
	}
	defer resp.Body.Close()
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
	if err := json.Unmarshal(body, &value); err != nil {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.err.invalid_json"), err)
	}
	if err := writeValue(tracesStdout(cmd, opts), format, value); err != nil {
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.err.format_failed"), err)
	}
	return nil
}

// runTracesExport streams the metadata export to stdout in constant
// memory (FEAT-048). The server-side filters bound the result set; the
// CLI adds no row cap of its own.
func runTracesExport(cmd *cobra.Command, opts Options, format string, flags *traceFilterFlags) error {
	loc := resolveLocale(opts)
	normalized := strings.ToLower(strings.TrimSpace(format))
	if normalized != "csv" && normalized != "jsonl" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.traces.err.format"), nil)
	}
	query := flags.query()
	query.Set("format", normalized)
	req, client, err := tracesAdminRequest(cmd, opts, http.MethodGet, "/admin/v1/traces/export", query)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.request_failed"), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		return statusError(loc, resp.StatusCode)
	}
	if _, err := io.Copy(tracesStdout(cmd, opts), resp.Body); err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.read_failed"), err)
	}
	return nil
}

type traceTailFrame struct {
	RequestID  string  `json:"request_id"`
	ProjectID  string  `json:"project_id"`
	RouteSlug  string  `json:"route_slug"`
	Plane      string  `json:"plane"`
	StatusCode int     `json:"status_code"`
	ErrorCode  *string `json:"error_code"`
	DurationMs float64 `json:"duration_ms"`
	CreatedAt  string  `json:"created_at"`
}

// runTracesTail consumes the SSE live tail (FEAT-053) until the server
// closes the stream or the command context is canceled. Non-trace events
// (degraded/coalesced/spike) render as their raw JSON data in jsonl mode
// and as one-line notices in table mode.
func runTracesTail(cmd *cobra.Command, opts Options, flags *traceFilterFlags, errorsOnly bool) error {
	loc := resolveLocale(opts)
	format := strings.ToLower(strings.TrimSpace(outputFormat(opts)))
	if format != "table" && format != "jsonl" && format != "json" {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.remote.traces.err.tail_format"), nil)
	}
	if format == "json" {
		format = "jsonl"
	}
	query := url.Values{}
	if strings.TrimSpace(flags.projectID) != "" {
		query.Set("project_id", strings.TrimSpace(flags.projectID))
	}
	if strings.TrimSpace(flags.model) != "" {
		query.Set("model", strings.TrimSpace(flags.model))
	}
	if errorsOnly {
		query.Set("errors_only", "true")
	}
	req, client, err := tracesAdminRequest(cmd, opts, http.MethodGet, "/admin/v1/traces/stream", query)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.request_failed"), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		return statusError(loc, resp.StatusCode)
	}
	out := tracesStdout(cmd, opts)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if format == "table" {
		_, _ = fmt.Fprintln(table, "REQUEST_ID\tPROJECT\tROUTE\tSTATUS\tERROR\tDURATION_MS")
		_ = table.Flush()
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	eventName := "message"
	var dataLines []string
	flushFrame := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		raw := strings.Join(dataLines, "\n")
		defer func() { dataLines = dataLines[:0] }()
		if format == "jsonl" {
			_, err := fmt.Fprintln(out, raw)
			return err
		}
		if eventName != "trace" {
			_, err := fmt.Fprintf(table, "[%s] %s\n", sanitize.Terminal(eventName), sanitize.Terminal(raw))
			return err
		}
		var frame traceTailFrame
		if err := json.Unmarshal([]byte(raw), &frame); err != nil {
			return cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.err.invalid_json"), err)
		}
		errCode := ""
		if frame.ErrorCode != nil {
			errCode = *frame.ErrorCode
		}
		_, err := fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\t%s\n",
			sanitize.Terminal(frame.RequestID),
			sanitize.Terminal(frame.ProjectID),
			sanitize.Terminal(frame.RouteSlug),
			frame.StatusCode,
			sanitize.Terminal(errCode),
			strconv.FormatFloat(frame.DurationMs, 'f', -1, 64))
		if err == nil {
			err = table.Flush()
		}
		return err
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := flushFrame(); err != nil {
				return err
			}
			eventName = "message"
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		default:
			// Heartbeat comments and other SSE lines are ignored.
		}
	}
	if err := scanner.Err(); err != nil {
		if cmd.Context() != nil && cmd.Context().Err() != nil {
			return nil
		}
		return cliError(testharness.ExitNetwork, i18n.T(loc, "cli.remote.err.read_failed"), err)
	}
	return flushFrame()
}
