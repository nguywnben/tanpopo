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

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

type credentialTestServer struct {
	srv          *httptest.Server
	summaryHits  int
	lastAuth     string
	sessionCalls int
}

func newCredentialTestServer(t *testing.T) *credentialTestServer {
	t.Helper()
	ct := &credentialTestServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/v1/auth/session", func(w http.ResponseWriter, r *http.Request) {
		ct.sessionCalls++
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "Bearer pat_tp_good" {
			_, _ = io.WriteString(w, `{"principal":"owner@example.test","org_id":"org_1"}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated"}}`)
	})
	mux.HandleFunc("/admin/v1/overview/summary", func(w http.ResponseWriter, r *http.Request) {
		ct.summaryHits++
		ct.lastAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[]}`)
	})
	mux.HandleFunc("/admin/v1/auth/device/authorize", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"device_code":"dc1","user_code":"UC-1","verification_uri":"https://example.test/device","expires_in":60,"interval":1}`)
	})
	mux.HandleFunc("/admin/v1/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"pat_tp_good"}`)
	})
	ct.srv = httptest.NewServer(mux)
	t.Cleanup(ct.srv.Close)
	return ct
}

func credentialTestOptions(ct *credentialTestServer, configDir, stdin string, stdout *bytes.Buffer) Options {
	format := "json"
	return Options{
		OutputFormat: &format,
		Stdout:       stdout,
		Stderr:       &bytes.Buffer{},
		Stdin:        strings.NewReader(stdin),
		Client:       ct.srv.Client(),
		ConfigDir:    configDir,
		LookupEnv: func(key string) (string, bool) {
			return "", false
		},
	}
}

func runCredentialRoot(t *testing.T, opts Options, args ...string) error {
	t.Helper()
	root := rootForTest(t, opts)
	root.SetArgs(args)
	return root.Execute()
}

func TestPatLoginSaves0600ProfileAndRemoteCommandsUseIt(t *testing.T) {
	ct := newCredentialTestServer(t)
	configDir := t.TempDir()
	var out bytes.Buffer
	opts := credentialTestOptions(ct, configDir, "pat_tp_good\n", &out)
	if err := runCredentialRoot(t, opts, "login", "--method", "pat", "--token-stdin",
		"--admin-url", ct.srv.URL, "--profile", "work", "--org", "org_1"); err != nil {
		t.Fatalf("pat login failed: %v", err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("credential file perm = %v, want 0600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(configPath)
	if !strings.Contains(string(raw), "pat_tp_good") || !strings.Contains(string(raw), "work") {
		t.Fatalf("credential file missing profile/token: %s", raw)
	}
	if strings.Contains(out.String(), "pat_tp_good") {
		t.Fatal("login output leaked token")
	}

	var out2 bytes.Buffer
	opts2 := credentialTestOptions(ct, configDir, "", &out2)
	opts2.Profile = "work"
	if err := runCredentialRoot(t, opts2, "config", "show"); err != nil {
		t.Fatalf("config show via profile failed: %v", err)
	}
	if ct.lastAuth != "Bearer pat_tp_good" {
		t.Fatalf("profile auth = %q, want Bearer pat_tp_good", ct.lastAuth)
	}
}

func TestInsecure0644CredentialFileRefusedBeforeRequest(t *testing.T) {
	ct := newCredentialTestServer(t)
	configDir := t.TempDir()
	var out bytes.Buffer
	opts := credentialTestOptions(ct, configDir, "pat_tp_good\n", &out)
	if err := runCredentialRoot(t, opts, "login", "--method", "pat", "--token-stdin",
		"--admin-url", ct.srv.URL, "--profile", "work"); err != nil {
		t.Fatalf("pat login failed: %v", err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	if runtime.GOOS == "windows" {
		// POSIX mode bits are not meaningful on Windows; the profile
		// path must still resolve (the 0600 refusal is POSIX-only).
		var outW bytes.Buffer
		optsW := credentialTestOptions(ct, configDir, "", &outW)
		optsW.Profile = "work"
		if err := runCredentialRoot(t, optsW, "config", "show"); err != nil {
			t.Fatalf("windows profile resolution failed: %v", err)
		}
		return
	}
	if err := os.Chmod(configPath, 0o644); err != nil {
		t.Fatal(err)
	}
	hitsBefore := ct.summaryHits
	var out2 bytes.Buffer
	opts2 := credentialTestOptions(ct, configDir, "", &out2)
	opts2.Profile = "work"
	err := runCredentialRoot(t, opts2, "config", "show")
	if err == nil {
		t.Fatal("config show succeeded against 0644 credential file")
	}
	if code := testharness.CodeOf(err); code != testharness.ExitSecurity {
		t.Fatalf("0644 refusal exit = %d, want %d (security): %v", code, testharness.ExitSecurity, err)
	}
	if ct.summaryHits != hitsBefore {
		t.Fatal("server received request despite insecure credential file")
	}
}

func TestLoginTokenOnArgvAbortsWithSecurityExit(t *testing.T) {
	ct := newCredentialTestServer(t)
	configDir := t.TempDir()
	var out bytes.Buffer
	opts := credentialTestOptions(ct, configDir, "", &out)
	err := runCredentialRoot(t, opts, "login", "--method", "pat", "--token", "pat_tp_good",
		"--admin-url", ct.srv.URL, "--profile", "work")
	if err == nil {
		t.Fatal("login with argv token succeeded")
	}
	if code := testharness.CodeOf(err); code != testharness.ExitSecurity {
		t.Fatalf("argv token exit = %d, want %d (security): %v", code, testharness.ExitSecurity, err)
	}
	if _, serr := os.Stat(filepath.Join(configDir, "config.yaml")); !os.IsNotExist(serr) {
		t.Fatalf("credential file written despite argv refusal (stat err=%v)", serr)
	}
}

func TestLogoutRemovesProfileAndWhoamiUsesRemaining(t *testing.T) {
	ct := newCredentialTestServer(t)
	configDir := t.TempDir()
	var out bytes.Buffer
	opts := credentialTestOptions(ct, configDir, "pat_tp_good\n", &out)
	if err := runCredentialRoot(t, opts, "login", "--method", "pat", "--token-stdin",
		"--admin-url", ct.srv.URL, "--profile", "work"); err != nil {
		t.Fatalf("pat login (work) failed: %v", err)
	}
	var outDef bytes.Buffer
	optsDef := credentialTestOptions(ct, configDir, "pat_tp_good\n", &outDef)
	if err := runCredentialRoot(t, optsDef, "login", "--method", "pat", "--token-stdin",
		"--admin-url", ct.srv.URL, "--profile", "default"); err != nil {
		t.Fatalf("pat login (default) failed: %v", err)
	}

	var outLogout bytes.Buffer
	optsLogout := credentialTestOptions(ct, configDir, "", &outLogout)
	if err := runCredentialRoot(t, optsLogout, "logout", "--profile", "work"); err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if strings.Contains(string(raw), "work:") {
		t.Fatalf("work profile still present after logout: %s", raw)
	}

	var outWho bytes.Buffer
	optsWho := credentialTestOptions(ct, configDir, "", &outWho)
	if err := runCredentialRoot(t, optsWho, "whoami", "--profile", "default"); err != nil {
		t.Fatalf("whoami failed: %v", err)
	}
	var who map[string]any
	if err := json.Unmarshal(outWho.Bytes(), &who); err != nil {
		t.Fatalf("whoami output invalid JSON: %v (%s)", err, outWho.String())
	}
	if who["principal"] != "owner@example.test" {
		t.Fatalf("whoami principal = %v", who["principal"])
	}

	var outGone bytes.Buffer
	optsGone := credentialTestOptions(ct, configDir, "", &outGone)
	err := runCredentialRoot(t, optsGone, "whoami", "--profile", "work")
	if err == nil {
		t.Fatal("whoami with logged-out profile succeeded")
	}
	if code := testharness.CodeOf(err); code != testharness.ExitSecurity {
		t.Fatalf("whoami logged-out exit = %d, want %d (security)", code, testharness.ExitSecurity)
	}
}

func TestOIDCDeviceLoginMintsAndStoresPAT(t *testing.T) {
	ct := newCredentialTestServer(t)
	configDir := t.TempDir()
	var out, errBuf bytes.Buffer
	opts := credentialTestOptions(ct, configDir, "", &out)
	opts.Stderr = &errBuf
	if err := runCredentialRoot(t, opts, "login", "--method", "oidc-device",
		"--admin-url", ct.srv.URL, "--profile", "dev"); err != nil {
		t.Fatalf("oidc-device login failed: %v (stderr: %s)", err, errBuf.String())
	}
	raw, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "pat_tp_good") || !strings.Contains(string(raw), "dev") {
		t.Fatalf("device login did not store minted PAT: %s", raw)
	}
	if strings.Contains(out.String(), "pat_tp_good") {
		t.Fatal("device login output leaked token")
	}
}

func TestSaveOverInsecureFileDropsUncheckedProfiles(t *testing.T) {
	ct := newCredentialTestServer(t)
	configDir := t.TempDir()
	planted := "current_profile: old\nprofiles:\n  old:\n    admin_url: " + ct.srv.URL + "\n    token: planted-token\n"
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte(planted), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	opts := credentialTestOptions(ct, configDir, "pat_tp_good\n", &out)
	if err := runCredentialRoot(t, opts, "login", "--method", "pat", "--token-stdin",
		"--admin-url", ct.srv.URL, "--profile", "fresh"); err != nil {
		t.Fatalf("login over insecure file failed: %v", err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "fresh") {
		t.Fatalf("repaired config missing fresh profile: %s", raw)
	}
	if runtime.GOOS != "windows" && strings.Contains(string(raw), "planted-token") {
		t.Fatal("unchecked profile from insecure file carried into repaired config")
	}
}
