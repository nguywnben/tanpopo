// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

func tracesTestOptions(server *httptest.Server, stdout *bytes.Buffer) Options {
	format := "json"
	return Options{
		OutputFormat: &format,
		Stdout:       stdout,
		Client:       server.Client(),
		LookupEnv: func(key string) (string, bool) {
			values := map[string]string{
				"TANPOPO_URL":         server.URL,
				"TANPOPO_ADMIN_TOKEN": "test-token",
				"TANPOPO_ORG":         "org_test",
			}
			value, ok := values[key]
			return value, ok
		},
	}
}

// TP-IMP-0075 FEAT-047/048: traces list/get/export hit the Admin API
// surfaces with filters and stream export bytes to stdout.
func TestTracesListGetExportCommands(t *testing.T) {
	var gotPaths []string
	var gotQueries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		gotQueries = append(gotQueries, r.URL.RawQuery)
		switch r.URL.Path {
		case "/admin/v1/traces":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"request_id":"trc_1","status_code":502}],"has_more":false,"facets":{"status_counts":{"502":1},"error_code_counts":{},"plane_counts":{"PROVIDER":1}}}`))
		case "/admin/v1/traces/trc_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"request_id":"trc_1","waterfall_stages":[{"stage":"auth","duration_ms":1.5,"outcome":"ok"}]}`))
		case "/admin/v1/traces/export":
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			_, _ = w.Write([]byte("request_id,status_code\ntrc_1,502\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	var stdout bytes.Buffer
	cmd := rootForTest(t, tracesTestOptions(server, &stdout))
	cmd.SetArgs([]string{"traces", "list", "--status", "502", "--error-code", "upstream_unavailable"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("traces list: %v", err)
	}
	if !strings.Contains(stdout.String(), "trc_1") {
		t.Fatalf("list output missing row: %q", stdout.String())
	}
	if len(gotQueries) == 0 || !strings.Contains(gotQueries[0], "status=502") || !strings.Contains(gotQueries[0], "error_code=upstream_unavailable") {
		t.Fatalf("list filters not forwarded: %v", gotQueries)
	}

	stdout.Reset()
	cmd = rootForTest(t, tracesTestOptions(server, &stdout))
	cmd.SetArgs([]string{"traces", "get", "trc_1"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("traces get: %v", err)
	}
	if !strings.Contains(stdout.String(), "waterfall_stages") {
		t.Fatalf("get output missing waterfall: %q", stdout.String())
	}

	stdout.Reset()
	cmd = rootForTest(t, tracesTestOptions(server, &stdout))
	cmd.SetArgs([]string{"traces", "export", "--format", "csv", "--status", "error"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("traces export: %v", err)
	}
	if stdout.String() != "request_id,status_code\ntrc_1,502\n" {
		t.Fatalf("export must stream bytes verbatim, got %q", stdout.String())
	}
	found := false
	for _, p := range gotPaths {
		if strings.HasSuffix(p, "/export") {
			found = true
		}
	}
	if !found {
		t.Fatalf("export path not called: %v", gotPaths)
	}
}

func TestTracesExportRejectsBadFormatBeforeRequest(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer server.Close()
	var stdout bytes.Buffer
	cmd := rootForTest(t, tracesTestOptions(server, &stdout))
	cmd.SetArgs([]string{"traces", "export", "--format", "xml"})
	err := cmd.Execute()
	if err == nil || testharness.CodeOf(err) != testharness.ExitValidation {
		t.Fatalf("expected validation exit, got %v", err)
	}
	if called {
		t.Fatalf("server must not be called for invalid format")
	}
}

// TP-IMP-0075 FEAT-053: tail consumes SSE frames until EOF; jsonl mode
// passes server JSON through verbatim.
func TestTracesTailConsumesSSE(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/v1/traces/stream" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.Contains(r.URL.RawQuery, "errors_only=true") {
			t.Errorf("tail must forward errors_only, query=%s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		frames := []string{
			"event: degraded\ndata: {\"mode\":\"degraded_local_node_only\"}\n\n",
			"event: trace\ndata: {\"request_id\":\"trc_live1\",\"project_id\":\"prj_1\",\"route_slug\":\"gpt-a\",\"status_code\":502,\"error_code\":\"upstream_unavailable\",\"duration_ms\":33}\n\n",
			": heartbeat\n\n",
		}
		for _, frame := range frames {
			fmt.Fprint(w, frame)
			flusher.Flush()
		}
	}))
	defer server.Close()

	format := "jsonl"
	var stdout bytes.Buffer
	opts := tracesTestOptions(server, &stdout)
	opts.OutputFormat = &format
	cmd := rootForTest(t, opts)
	cmd.SetArgs([]string{"traces", "tail", "--errors-only"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("traces tail: %v", err)
	}
	out := stdout.String()
	if !strings.Contains(out, "trc_live1") || !strings.Contains(out, "degraded_local_node_only") {
		t.Fatalf("tail jsonl output missing frames: %q", out)
	}
	if strings.Contains(out, "heartbeat") {
		t.Fatalf("tail must not render heartbeat comments: %q", out)
	}
}

func TestTracesTailTableRendersFrames(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "event: trace\ndata: {\"request_id\":\"trc_live2\",\"project_id\":\"prj_9\",\"route_slug\":\"gpt-b\",\"status_code\":200,\"duration_ms\":12.5}\n\n")
		flusher.Flush()
	}))
	defer server.Close()

	format := "table"
	var stdout bytes.Buffer
	opts := tracesTestOptions(server, &stdout)
	opts.OutputFormat = &format
	cmd := rootForTest(t, opts)
	cmd.SetArgs([]string{"traces", "tail"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("traces tail table: %v", err)
	}
	out := stdout.String()
	if !strings.Contains(out, "trc_live2") || !strings.Contains(out, "prj_9") || !strings.Contains(out, "REQUEST_ID") {
		t.Fatalf("table output missing frame/header: %q", out)
	}
}
