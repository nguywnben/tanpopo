// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
)

func fakeDeviceServer(t *testing.T) *httptest.Server {
	t.Helper()
	var polls int
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/v1/auth/device/authorize", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"device_code":"dev-code-1","user_code":"ABCD-1234","verification_uri":"https://tanpopo.example.test/activate","expires_in":300,"interval":0}`))
	})
	mux.HandleFunc("/admin/v1/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		polls++
		w.Header().Set("Content-Type", "application/json")
		if polls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"pat_tp_DEVICE","token_type":"Bearer"}`))
	})
	mux.HandleFunc("/admin/v1/users/me/ide-keys", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pat_tp_DEVICE" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"vk_ide1","secret_key":"vk_tp_TESTSECRETKEY1234","project_id":"prj_1","env_id":"env_1"}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// TestLoginAgentDeviceFlowWritesConfigWithBackup covers AC-118-02
// client side: device authorize→poll→ide-keys→config write with
// .tanpopo.bak backup and masked stdout (key never printed whole).
func TestLoginAgentDeviceFlowWritesConfigWithBackup(t *testing.T) {
	server := fakeDeviceServer(t)
	dir := t.TempDir()
	// Pre-existing config proves the .bak backup path.
	cfgPath := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"env":{"OLD":"1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	format := "json"
	var stdout, stderr bytes.Buffer
	cmd := rootForTest(t, Options{
		OutputFormat: &format,
		Stdout:       &stdout,
		Stderr:       &stderr,
		Client:       server.Client(),
		LookupEnv: func(key string) (string, bool) {
			if key == "TANPOPO_URL" {
				return server.URL, true
			}
			return "", false
		},
	})
	cmd.SetArgs([]string{"login", "--agent", "claude-code", "--project-id", "prj_1", "--env-id", "env_1", "--config-dir", dir, "--yes"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("login: %v stdout=%s stderr=%s", err, stdout.String(), stderr.String())
	}
	content, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "ANTHROPIC_BASE_URL") || !strings.Contains(string(content), server.URL) {
		t.Fatalf("config must carry governed base URL:\n%s", content)
	}
	if !strings.Contains(string(content), "vk_tp_TESTSECRETKEY1234") {
		t.Fatalf("config must carry the minted key locally:\n%s", content)
	}
	backup, err := os.ReadFile(cfgPath + ".tanpopo.bak")
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if !strings.Contains(string(backup), `"OLD":"1"`) {
		t.Fatalf("backup must preserve prior config:\n%s", backup)
	}
	if strings.Contains(stdout.String(), "vk_tp_TESTSECRETKEY1234") {
		t.Fatalf("stdout must never print the full key: %s", stdout.String())
	}
	// CR remediation: the device prompt reaches stderr before polling.
	if !strings.Contains(stderr.String(), "ABCD-1234") {
		t.Fatalf("stderr must carry the device user_code prompt: %s", stderr.String())
	}
}

func TestLoginWithoutYesPreviewsOnly(t *testing.T) {
	server := fakeDeviceServer(t)
	dir := t.TempDir()
	format := "json"
	var stdout, stderr bytes.Buffer
	cmd := rootForTest(t, Options{
		OutputFormat: &format,
		Stdout:       &stdout,
		Stderr:       &stderr,
		Client:       server.Client(),
		LookupEnv: func(key string) (string, bool) {
			if key == "TANPOPO_URL" {
				return server.URL, true
			}
			return "", false
		},
	})
	cmd.SetArgs([]string{"login", "--agent", "cursor", "--project-id", "prj_1", "--env-id", "env_1", "--config-dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("login preview: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cursor", "mcp.json")); err == nil {
		t.Fatalf("preview without --yes must not write config")
	}
	var decoded map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("preview output is not one JSON value: %v (%s)", err, stdout.String())
	}
}

func TestAgentConfigDoctorFlagsBadConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(cfgPath, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://ai.example.test/v1/v1","ANTHROPIC_AUTH_TOKEN":"vk_tp_X"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	format := "json"
	var stdout, stderr bytes.Buffer
	cmd := rootForTest(t, Options{
		OutputFormat: &format,
		Stdout:       &stdout,
		Stderr:       &stderr,
		LookupEnv: func(key string) (string, bool) {
			if key == "TANPOPO_URL" {
				return "https://ai.example.test", true
			}
			return "", false
		},
	})
	cmd.SetArgs([]string{"agent-config", "doctor", "--agent", "claude-code", "--config", cfgPath})
	err := cmd.Execute()
	if err == nil {
		t.Fatalf("doctor must fail on trailing /v1/v1")
	}
	if testharness.CodeOf(err) != testharness.ExitValidation {
		t.Fatalf("doctor exit code = %v, want validation", testharness.CodeOf(err))
	}
	if !strings.Contains(stdout.String(), "trailing_v1v1") {
		t.Fatalf("findings must name trailing_v1v1: %s", stdout.String())
	}
}

// PAND-179 D-B: the real device/token endpoint returns the target
// AdminApiTokenResource shape (plaintext_token_once, no
// access_token alias); the CLI poll must accept it end-to-end.
func TestLoginAgentDeviceFlowPlaintextTokenShape(t *testing.T) {
	var polls int
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/v1/auth/device/authorize", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"device_code":"dev-code-179","user_code":"WXYZ-2345","verification_uri":"https://tanpopo.example.test/activate","expires_in":600,"interval":0}`))
	})
	mux.HandleFunc("/admin/v1/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		polls++
		w.Header().Set("Content-Type", "application/json")
		if polls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"pending"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"tok_device179","token_kind":"PAT","prefix":"pat_tp_dev179","plaintext_token_once":"pat_tp_DEVICE179SECRET","status":"ISSUED_ACTIVE","expires_at":"2027-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("/admin/v1/users/me/ide-keys", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bea"+"rer "+"pat_tp_DEVICE179SECRET" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"vk_ide179","secret_key":"vk_tp_IDE179SECRET","project_id":"prj_1","env_id":"env_1"}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	format := "json"
	var stdout, stderr bytes.Buffer
	cmd := rootForTest(t, Options{
		OutputFormat: &format,
		Stdout:       &stdout,
		Stderr:       &stderr,
		Client:       server.Client(),
		LookupEnv: func(key string) (string, bool) {
			if key == "TANPOPO_URL" {
				return server.URL, true
			}
			return "", false
		},
	})
	cmd.SetArgs([]string{"login", "--agent", "claude-code", "--project-id", "prj_1", "--env-id", "env_1", "--config-dir", t.TempDir()})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("login with plaintext_token_once shape: %v stdout=%s stderr=%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "vk_ide179") {
		t.Fatalf("stdout must carry minted key id: %s", stdout.String())
	}
}
