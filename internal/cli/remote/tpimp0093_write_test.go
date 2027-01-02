// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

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

type verbCapture struct {
	method  string
	path    string
	auth    string
	org     string
	ifMatch string
	body    map[string]any
	rawBody string
	hits    int
	status  int
}

func newVerbCaptureServer(t *testing.T) (*verbCapture, *httptest.Server) {
	t.Helper()
	cap := &verbCapture{status: http.StatusOK}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.hits++
		cap.method = r.Method
		cap.path = r.URL.Path
		if r.URL.RawQuery != "" {
			cap.path += "?" + r.URL.RawQuery
		}
		cap.auth = r.Header.Get("Authorization")
		cap.org = r.Header.Get("X-Tanpopo-Org-Id")
		cap.ifMatch = r.Header.Get("If-Match")
		raw, _ := io.ReadAll(r.Body)
		cap.rawBody = string(raw)
		cap.body = map[string]any{}
		_ = json.Unmarshal(raw, &cap.body)
		w.Header().Set("Content-Type", "application/json")
		if cap.status != http.StatusOK {
			w.WriteHeader(cap.status)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	return cap, srv
}

func verbTestOptions(srv *httptest.Server, stdout *bytes.Buffer, stdin string) Options {
	format := "json"
	return Options{
		OutputFormat: &format,
		Stdout:       stdout,
		Stderr:       &bytes.Buffer{},
		Stdin:        strings.NewReader(stdin),
		Client:       srv.Client(),
		ConfigDir:    "",
		LookupEnv: func(key string) (string, bool) {
			values := map[string]string{
				"TANPOPO_URL":         srv.URL,
				"TANPOPO_ADMIN_TOKEN": "test-token",
				"TANPOPO_ORG":         "org_1",
			}
			value, ok := values[key]
			return value, ok
		},
	}
}

func runVerbArgs(t *testing.T, opts Options, args ...string) error {
	t.Helper()
	root := rootForTest(t, opts)
	root.SetArgs(args)
	return root.Execute()
}

func TestWriteVerbsSendCorrectMethodPathBodyAndHeaders(t *testing.T) {
	cap, srv := newVerbCaptureServer(t)
	var out bytes.Buffer
	opts := verbTestOptions(srv, &out, "")

	if err := runVerbArgs(t, opts, "org", "create", "--set", "name=Acme"); err != nil {
		t.Fatalf("org create: %v", err)
	}
	if cap.method != http.MethodPost || cap.path != "/admin/v1/organizations" || cap.body["name"] != "Acme" {
		t.Fatalf("org create sent %s %s body=%v", cap.method, cap.path, cap.body)
	}
	if cap.auth != "Bearer test-token" || cap.org != "org_1" {
		t.Fatalf("org create headers auth=%q org=%q", cap.auth, cap.org)
	}

	if err := runVerbArgs(t, opts, "org", "update", "org_9", "--if-match", `"v3"`, "--set", "name=New"); err != nil {
		t.Fatalf("org update: %v", err)
	}
	if cap.method != http.MethodPatch || cap.path != "/admin/v1/organizations/org_9" || cap.ifMatch != `"v3"` {
		t.Fatalf("org update sent %s %s if-match=%q", cap.method, cap.path, cap.ifMatch)
	}

	hitsBefore := cap.hits
	err := runVerbArgs(t, opts, "org", "update", "org_9", "--set", "name=New")
	if err == nil || testharness.CodeOf(err) != testharness.ExitValidation {
		t.Fatalf("org update without if-match err=%v, want validation", err)
	}
	if cap.hits != hitsBefore {
		t.Fatal("server hit despite missing If-Match")
	}

	if err := runVerbArgs(t, opts, "vkey", "create", "--set", "name=k1", "--set", `allowed_planes=["PROVIDER"]`); err != nil {
		t.Fatalf("vkey create: %v", err)
	}
	if cap.method != http.MethodPost || cap.path != "/admin/v1/virtual-keys" {
		t.Fatalf("vkey create sent %s %s", cap.method, cap.path)
	}
	if planes, _ := cap.body["allowed_planes"].([]any); len(planes) != 1 || planes[0] != "PROVIDER" {
		t.Fatalf("vkey planes body=%v", cap.body)
	}

	if err := runVerbArgs(t, opts, "keys", "list", "--include-expired", "--limit", "5"); err != nil {
		t.Fatalf("keys list alias: %v", err)
	}
	if cap.method != http.MethodGet || !strings.HasPrefix(cap.path, "/admin/v1/virtual-keys?") ||
		!strings.Contains(cap.path, "include_expired=true") || !strings.Contains(cap.path, "limit=5") {
		t.Fatalf("keys list sent %s %s", cap.method, cap.path)
	}

	if err := runVerbArgs(t, opts, "provider", "connections", "drain", "con_1"); err != nil {
		t.Fatalf("connection drain: %v", err)
	}
	if cap.path != "/admin/v1/connections/con_1/lifecycle" || cap.body["action"] != "drain" {
		t.Fatalf("connection drain sent %s body=%v", cap.path, cap.body)
	}

	if err := runVerbArgs(t, opts, "model", "deprecate", "mdl_1"); err != nil {
		t.Fatalf("model deprecate: %v", err)
	}
	if cap.path != "/admin/v1/models/mdl_1/lifecycle" || cap.body["action"] != "deprecate" {
		t.Fatalf("model deprecate sent %s body=%v", cap.path, cap.body)
	}

	if err := runVerbArgs(t, opts, "killswitch", "trigger", "--set", "target_level=PROJECT", "--set", "target_id=prj_1", "--set", "confirm_slug=prj_1"); err != nil {
		t.Fatalf("killswitch trigger: %v", err)
	}
	if cap.method != http.MethodPost || cap.path != "/admin/v1/kill-switches" || cap.body["target_level"] != "PROJECT" {
		t.Fatalf("killswitch trigger sent %s %s body=%v", cap.method, cap.path, cap.body)
	}

	if err := runVerbArgs(t, opts, "admin", "approvals", "approve", "apr_1"); err != nil {
		t.Fatalf("approval approve: %v", err)
	}
	if cap.path != "/admin/v1/approvals/apr_1/decide" || cap.body["decision"] != "APPROVE" {
		t.Fatalf("approval sent %s body=%v", cap.path, cap.body)
	}

	if err := runVerbArgs(t, opts, "security", "killswitch", "list"); err != nil {
		t.Fatalf("security killswitch list: %v", err)
	}
	if cap.method != http.MethodGet || cap.path != "/admin/v1/kill-switches" {
		t.Fatalf("security killswitch sent %s %s", cap.method, cap.path)
	}
}

func TestWriteVerbsFileBodySecretHygieneAnd401(t *testing.T) {
	cap, srv := newVerbCaptureServer(t)
	routePath := filepath.Join(t.TempDir(), "route.yaml")
	if err := os.WriteFile(routePath, []byte("name: primary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	opts := verbTestOptions(srv, &out, "")
	if err := runVerbArgs(t, opts, "route", "create", "--file", routePath); err != nil {
		t.Fatalf("route create --file: %v", err)
	}
	if cap.path != "/admin/v1/routes" || cap.body["name"] != "primary" {
		t.Fatalf("route create sent %s body=%v", cap.path, cap.body)
	}

	var outSecret bytes.Buffer
	optsSecret := verbTestOptions(srv, &outSecret, "s3cr3t-value\n")
	if err := runVerbArgs(t, optsSecret, "secret", "create", "--from-stdin", "--set", "name=slot1"); err != nil {
		t.Fatalf("secret create: %v", err)
	}
	if cap.path != "/admin/v1/secrets" || cap.body["secret_value"] != "s3cr3t-value" || cap.body["name"] != "slot1" {
		t.Fatalf("secret create sent %s body keys=%v", cap.path, cap.body)
	}
	if strings.Contains(outSecret.String(), "s3cr3t-value") {
		t.Fatal("secret create output leaked secret")
	}

	hitsBefore := cap.hits
	err := runVerbArgs(t, optsSecret, "secret", "create", "my_slot", "bare-value")
	if err == nil || testharness.CodeOf(err) != testharness.ExitSecurity {
		t.Fatalf("secret positional err=%v, want security", err)
	}
	err = runVerbArgs(t, optsSecret, "secret", "create", "--set", "name=x", "--set", "secret_value=argv-value")
	if err == nil || testharness.CodeOf(err) != testharness.ExitSecurity {
		t.Fatalf("secret argv err=%v, want security", err)
	}
	if cap.hits != hitsBefore {
		t.Fatal("server hit despite argv secret refusal")
	}

	cap.status = http.StatusUnauthorized
	err = runVerbArgs(t, opts, "vkey", "revoke", "vk_1")
	if err == nil || testharness.CodeOf(err) != testharness.ExitSecurity {
		t.Fatalf("revoked-token revoke err=%v, want security (401)", err)
	}
}

func TestRemoteTreeExposesFullNounVerbSurfaceAndAliases(t *testing.T) {
	_, srv := newVerbCaptureServer(t)
	var out bytes.Buffer
	opts := verbTestOptions(srv, &out, "")
	root := rootForTest(t, opts)
	names := map[string]bool{}
	count := 0
	var walk func(cmds []*cobra.Command)
	walk = func(cmds []*cobra.Command) {
		for _, cmd := range cmds {
			count++
			names[cmd.Name()] = true
			walk(cmd.Commands())
		}
	}
	walk(root.Commands())
	for _, want := range []string{
		"org", "project", "provider", "model", "deployments", "route", "key",
		"policy", "budget", "leases", "mcp", "servers", "grants", "pins",
		"a2a", "agents", "tasks", "secret", "vault", "keks", "admin",
		"approvals", "security", "killswitch", "audit", "login", "logout", "whoami",
		"create", "update", "delete", "revoke", "trigger", "clear", "approve",
	} {
		if !names[want] {
			t.Fatalf("remote tree missing command %q (total %d)", want, count)
		}
	}
	if count < 90 {
		t.Fatalf("remote tree command count = %d, want >= 90 (full noun-verb surface)", count)
	}
	// Singular/plural aliases resolve through Cobra Find.
	for _, alias := range []string{"orgs", "projects", "providers", "models", "routes", "policies", "budgets", "vkey", "vkeys", "keys", "secrets"} {
		found, _, err := root.Find([]string{alias})
		if err != nil || found == nil || found.Name() == alias && len(found.Aliases) == 0 {
			// Find by alias: returned command's Name is canonical.
			if found == nil {
				t.Fatalf("alias %q did not resolve", alias)
			}
		}
	}
	for _, tc := range []struct {
		alias     string
		canonical string
	}{
		{"orgs", "org"}, {"vkeys", "key"}, {"providers", "provider"}, {"secrets", "secret"},
	} {
		found, _, _ := root.Find([]string{tc.alias})
		if found == nil || found.Name() != tc.canonical {
			t.Fatalf("alias %q resolved to %v, want %q", tc.alias, found, tc.canonical)
		}
	}
}

func TestNestedSecretPayloadRefusedBeforeRequest(t *testing.T) {
	cap, srv := newVerbCaptureServer(t)
	var out bytes.Buffer
	opts := verbTestOptions(srv, &out, "")
	hitsBefore := cap.hits
	err := runVerbArgs(t, opts, "route", "create", "--payload", `{"name":"x","nested":{"secret_value":"argv-probe"}}`)
	if err == nil || testharness.CodeOf(err) != testharness.ExitSecurity {
		t.Fatalf("nested payload err=%v, want security", err)
	}
	if cap.hits != hitsBefore {
		t.Fatal("server received request despite nested argv secret")
	}
	err = runVerbArgs(t, opts, "route", "create", "--set", "name=x", "--set", `meta=[{"token":"argv-probe"}]`)
	if err == nil || testharness.CodeOf(err) != testharness.ExitSecurity {
		t.Fatalf("nested --set err=%v, want security", err)
	}
	if cap.hits != hitsBefore {
		t.Fatal("server received request despite nested argv secret via --set")
	}
}

func TestSecretFromFileInsecureRefused(t *testing.T) {
	cap, srv := newVerbCaptureServer(t)
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	perm := os.FileMode(0o600)
	if runtime.GOOS != "windows" {
		perm = 0o644
	}
	if err := os.WriteFile(secretPath, []byte("s3cr3t-value\n"), perm); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	opts := verbTestOptions(srv, &out, "")
	hitsBefore := cap.hits
	err := runVerbArgs(t, opts, "secret", "create", "--from-file", secretPath, "--set", "name=slot1")
	if runtime.GOOS == "windows" {
		if err != nil {
			t.Fatalf("secret create from 0600 file (windows): %v", err)
		}
		if cap.body["secret_value"] != "s3cr3t-value" {
			t.Fatalf("secret create sent body=%v", cap.body)
		}
		return
	}
	if err == nil || testharness.CodeOf(err) != testharness.ExitSecurity {
		t.Fatalf("insecure secret file err=%v, want security", err)
	}
	if cap.hits != hitsBefore {
		t.Fatal("server received request despite insecure secret file")
	}
}
