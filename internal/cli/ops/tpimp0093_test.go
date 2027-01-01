// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ops

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

const tpimp0093TestKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func runOpsRoot(t *testing.T, opts Options, args ...string) (int, string) {
	t.Helper()
	root := &cobra.Command{Use: "tanpopo", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(NewCommands(opts)...)
	root.SetArgs(args)
	var stderr bytes.Buffer
	root.SetErr(&stderr)
	err := root.Execute()
	code := testharness.ExitOK
	if err != nil {
		code = testharness.CodeOf(err)
	}
	return code, stderr.String()
}

func cleanDoctorEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"TANPOPO_URL", "TANPOPO_PG_DSN", "TANPOPO_PG_DSN_FILE", "TANPOPO_EXPECTED_TIME",
		"TANPOPO_ADMIN_LISTEN_ADDR", "TANPOPO_STORAGE_ENGINE", "TANPOPO_KMS_URI",
		"TANPOPO_VALKEY_ADDRS", "TANPOPO_MARKETPLACE_INDEX_URL", "TANPOPO_OTLP_ENDPOINT",
		"TANPOPO_BOOTSTRAP_TOKEN_FILE", "TANPOPO_PROFILE", "TANPOPO_SNEAKY_GHOST",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("TZ", "UTC")
	t.Setenv("TANPOPO_MASTER_KEY", tpimp0093TestKey)
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func writeDoctorLockfile(t *testing.T, root string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "tanpopo.lock"), []byte("lockfileVersion: 1\nextensions: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOpsDoctorJSONEvaluates45PlusCodesOffline(t *testing.T) {
	cleanDoctorEnv(t)
	root := t.TempDir()
	writeDoctorLockfile(t, root)
	format := "table"
	var out bytes.Buffer
	opts := Options{OutputFormat: &format, Stdout: &out, DataRoot: root}
	code, _ := runOpsRoot(t, opts, "doctor", "--json", "--root", root)
	var doc struct {
		SchemaVersion string `json:"schema_version"`
		Summary       struct {
			Total int `json:"total"`
			Fail  int `json:"fail"`
		} `json:"summary"`
		Checks []struct {
			Code   string `json:"code"`
			Status string `json:"status"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("doctor --json emitted invalid JSON (%v): %s", err, out.String())
	}
	if doc.SchemaVersion != "2" {
		t.Fatalf("schema_version = %q, want 2", doc.SchemaVersion)
	}
	if doc.Summary.Total < 45 || len(doc.Checks) != doc.Summary.Total {
		t.Fatalf("doctor evaluated %d checks (summary %d), want >= 45", len(doc.Checks), doc.Summary.Total)
	}
	statuses := map[string]string{}
	for _, check := range doc.Checks {
		statuses[check.Code] = check.Status
	}
	if statuses["DOC-CFG-02"] != "pass" {
		t.Fatalf("DOC-CFG-02 = %q, want pass on clean URLs", statuses["DOC-CFG-02"])
	}
	if statuses["DOC-KMS-02"] != "pass" {
		t.Fatalf("DOC-KMS-02 = %q, want pass with master key env set", statuses["DOC-KMS-02"])
	}
	if code != testharness.ExitOK && doc.Summary.Fail == 0 {
		t.Fatalf("doctor exit = %d with zero failures reported", code)
	}
}

func TestOpsDoctorFlagsV1V1TypoLangAndGhostEnv(t *testing.T) {
	cleanDoctorEnv(t)
	root := t.TempDir()
	writeDoctorLockfile(t, root)
	t.Setenv("TANPOPO_URL", "http://127.0.0.1:11434/v1/v1")
	t.Setenv("TANPOPO_SNEAKY_GHOST", "leakme-value")
	format := "json"
	var out bytes.Buffer
	opts := Options{
		OutputFormat:         &format,
		Stdout:               &out,
		DataRoot:             root,
		DoctorRegisteredEnvs: map[string]bool{"TANPOPO_URL": true},
	}
	code, _ := runOpsRoot(t, opts, "doctor", "--json", "--root", root)
	if code != testharness.ExitContract {
		t.Fatalf("doctor exit = %d, want %d (contract) on FAIL codes", code, testharness.ExitContract)
	}
	raw := out.String()
	if !strings.Contains(raw, "DOC-CFG-01") || !strings.Contains(raw, "DOC-CFG-02") {
		t.Fatalf("doctor JSON missing CFG codes: %s", raw)
	}
	if !strings.Contains(raw, "TANPOPO_SNEAKY_GHOST") {
		t.Fatalf("doctor JSON missing ghost env name: %s", raw)
	}
	if strings.Contains(raw, "leakme-value") {
		t.Fatal("doctor JSON leaked ghost env value")
	}
	var doc struct {
		Checks []struct {
			Code   string `json:"code"`
			Status string `json:"status"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, check := range doc.Checks {
		statuses[check.Code] = check.Status
	}
	if statuses["DOC-CFG-01"] != "fail" || statuses["DOC-CFG-02"] != "fail" {
		t.Fatalf("CFG-01=%q CFG-02=%q, want fail/fail", statuses["DOC-CFG-01"], statuses["DOC-CFG-02"])
	}
}

type initCapture struct {
	payload map[string]any
	posts   int
}

func initTestServer(t *testing.T, initialized bool, capture *initCapture) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/v1/bootstrap/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"initialized":`+map[bool]string{true: "true", false: "false"}[initialized]+`}`)
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[]}`)
	})
	mux.HandleFunc("/admin/v1/bootstrap/complete", func(w http.ResponseWriter, r *http.Request) {
		capture.posts++
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
			capture.payload = payload
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"initial_virtual_key":{"name":"init-key","key_prefix":"vk_tp_","last_four":"wxyz","secret_key":"vk_tp_TESTSECRET1234567890wxyz"}}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func writeInitToken(t *testing.T, perm os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bootstrap.token")
	if err := os.WriteFile(path, []byte("tok-test-0123456789"), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInitOllamaHeadlessCompletesAtomicBootstrap(t *testing.T) {
	capture := &initCapture{}
	srv := initTestServer(t, false, capture)
	tokenPath := writeInitToken(t, 0o600)
	format := "json"
	var out bytes.Buffer
	opts := Options{
		OutputFormat: &format,
		Stdout:       &out,
		Stdin:        strings.NewReader("owner-password-123\n"),
		Stderr:       io.Discard,
		DataRoot:     t.TempDir(),
	}
	code, stderrText := runOpsRoot(t, opts,
		"init", "--non-interactive", "--provider", "ollama",
		"--ollama-url", srv.URL, "--owner-email", "owner@example.test",
		"--org", "Acme", "--project", "default", "--password-stdin",
		"--custody-acknowledged", "--bootstrap-token-file", tokenPath,
		"--admin-url", srv.URL)
	if code != testharness.ExitOK {
		t.Fatalf("init exit = %d, want 0 (stderr: %s)", code, stderrText)
	}
	if capture.posts != 1 {
		t.Fatalf("bootstrap complete posts = %d, want 1", capture.posts)
	}
	conn, _ := capture.payload["initial_connection"].(map[string]any)
	if conn["billing_mode"] != "SELF_HOSTED_INFRA" || conn["allow_private_ip"] != true {
		t.Fatalf("initial_connection = %v, want SELF_HOSTED_INFRA + allow_private_ip", conn)
	}
	if cidrs, _ := conn["allowed_cidrs"].([]any); len(cidrs) == 0 {
		t.Fatalf("allowed_cidrs missing in payload: %v", conn)
	}
	if capture.payload["master_kek_backup_acknowledged"] != true {
		t.Fatalf("custody acknowledgement not sent: %v", capture.payload)
	}
	var receipt map[string]any
	if err := json.Unmarshal(out.Bytes(), &receipt); err != nil {
		t.Fatalf("init receipt invalid JSON: %v (%s)", err, out.String())
	}
	if receipt["status"] != "INITIALIZED" || receipt["probe"] != "ok" {
		t.Fatalf("receipt = %v, want INITIALIZED + probe ok", receipt)
	}
	if !strings.Contains(out.String(), "vk_tp_TESTSECRET") {
		t.Fatal("init receipt missing one-time virtual key")
	}
}

func TestInitRefusesIMDSBeforeAnyPost(t *testing.T) {
	capture := &initCapture{}
	srv := initTestServer(t, false, capture)
	format := "json"
	var out bytes.Buffer
	opts := Options{OutputFormat: &format, Stdout: &out, Stdin: strings.NewReader("owner-password-123\n"), Stderr: io.Discard, DataRoot: t.TempDir()}
	code, _ := runOpsRoot(t, opts,
		"init", "--non-interactive", "--provider", "ollama",
		"--ollama-url", "http://169.254.169.254", "--owner-email", "owner@example.test",
		"--password-stdin", "--custody-acknowledged",
		"--bootstrap-token-file", writeInitToken(t, 0o600), "--admin-url", srv.URL)
	if code != testharness.ExitSecurity {
		t.Fatalf("init IMDS exit = %d, want %d (security)", code, testharness.ExitSecurity)
	}
	if capture.posts != 0 {
		t.Fatalf("bootstrap complete posts = %d, want 0 (refused before POST)", capture.posts)
	}
}

func TestInitRefusesNonLoopbackHTTPBeforeAnyRequest(t *testing.T) {
	// SA High-1: plaintext HTTP off-loopback must be refused locally
	// (exit 14) before any dial, for both the admin URL and the
	// provider endpoint URL. Literal TEST-NET hosts are never dialed.
	format := "json"
	run := func(t *testing.T, args ...string) (int, *initCapture) {
		t.Helper()
		capture := &initCapture{}
		srv := initTestServer(t, false, capture)
		var out bytes.Buffer
		opts := Options{OutputFormat: &format, Stdout: &out, Stdin: strings.NewReader("owner-password-123\n"), Stderr: io.Discard, DataRoot: t.TempDir()}
		full := append([]string{"init", "--non-interactive", "--owner-email", "owner@example.test",
			"--password-stdin", "--custody-acknowledged",
			"--bootstrap-token-file", writeInitToken(t, 0o600)}, args...)
		_ = srv
		code, _ := runOpsRoot(t, opts, full...)
		return code, capture
	}
	code, capture := run(t, "--provider", "ollama", "--ollama-url", "http://127.0.0.1:11434",
		"--admin-url", "http://203.0.113.10:8080")
	if code != testharness.ExitSecurity {
		t.Fatalf("init non-loopback http admin exit = %d, want %d (security)", code, testharness.ExitSecurity)
	}
	if capture.posts != 0 {
		t.Fatalf("bootstrap posts = %d, want 0 (refused before any request)", capture.posts)
	}

	code, capture = run(t, "--provider", "openai-compatible", "--endpoint-url", "http://203.0.113.10/v1",
		"--admin-url", "http://127.0.0.1:8080")
	if code != testharness.ExitSecurity {
		t.Fatalf("init non-loopback http endpoint exit = %d, want %d (security)", code, testharness.ExitSecurity)
	}
	if capture.posts != 0 {
		t.Fatalf("bootstrap posts = %d, want 0 (refused before any request)", capture.posts)
	}
}

func TestInitAlreadyInitializedFailsClosed(t *testing.T) {
	capture := &initCapture{}
	srv := initTestServer(t, true, capture)
	format := "json"
	var out bytes.Buffer
	opts := Options{OutputFormat: &format, Stdout: &out, Stdin: strings.NewReader("owner-password-123\n"), Stderr: io.Discard, DataRoot: t.TempDir()}
	code, _ := runOpsRoot(t, opts,
		"init", "--non-interactive", "--provider", "ollama",
		"--ollama-url", srv.URL, "--owner-email", "owner@example.test",
		"--password-stdin", "--custody-acknowledged",
		"--bootstrap-token-file", writeInitToken(t, 0o600), "--admin-url", srv.URL)
	if code != testharness.ExitContract {
		t.Fatalf("init already-initialized exit = %d, want %d (contract)", code, testharness.ExitContract)
	}
	if capture.posts != 0 {
		t.Fatalf("bootstrap complete posts = %d, want 0", capture.posts)
	}
}

func TestInitSecretStdinFeedsCommercialSecretAndRejectsLooseToken(t *testing.T) {
	capture := &initCapture{}
	srv := initTestServer(t, false, capture)
	format := "json"
	var out bytes.Buffer
	opts := Options{OutputFormat: &format, Stdout: &out, Stdin: strings.NewReader("owner-password-123\nsk-secret-value-999\n"), Stderr: io.Discard, DataRoot: t.TempDir()}
	code, _ := runOpsRoot(t, opts,
		"init", "--non-interactive", "--provider", "openai",
		"--owner-email", "owner@example.test", "--secret-stdin",
		"--custody-acknowledged", "--bootstrap-token-file", writeInitToken(t, 0o600),
		"--admin-url", srv.URL)
	if code != testharness.ExitOK {
		t.Fatalf("init commercial exit = %d, want 0", code)
	}
	conn, _ := capture.payload["initial_connection"].(map[string]any)
	if conn["secret_value"] != "sk-secret-value-999" {
		t.Fatalf("secret_value = %v, want stdin-fed secret", conn["secret_value"])
	}
	if strings.Contains(out.String(), "sk-secret-value-999") {
		t.Fatal("init receipt leaked provider secret")
	}

	if runtime.GOOS == "windows" {
		return
	}
	capture2 := &initCapture{}
	srv2 := initTestServer(t, false, capture2)
	var out2 bytes.Buffer
	opts2 := Options{OutputFormat: &format, Stdout: &out2, Stdin: strings.NewReader("owner-password-123\n"), Stderr: io.Discard, DataRoot: t.TempDir()}
	code2, _ := runOpsRoot(t, opts2,
		"init", "--non-interactive", "--provider", "ollama",
		"--ollama-url", srv2.URL, "--owner-email", "owner@example.test",
		"--password-stdin", "--custody-acknowledged",
		"--bootstrap-token-file", writeInitToken(t, 0o644), "--admin-url", srv2.URL)
	if code2 != testharness.ExitSecurity {
		t.Fatalf("init loose-token exit = %d, want %d (security)", code2, testharness.ExitSecurity)
	}
}
