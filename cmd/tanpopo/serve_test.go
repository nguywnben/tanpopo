// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestDrainTimeoutFromEnvIsBounded(t *testing.T) {
	tests := []struct {
		name  string
		value string
		ok    bool
		want  time.Duration
	}{
		{name: "default", want: defaultDrainTimeout, ok: true},
		{name: "zero disables wait", value: "0s", want: 0, ok: true},
		{name: "configured", value: "2m", want: 2 * time.Minute, ok: true},
		{name: "maximum", value: "300s", want: maxDrainTimeout, ok: true},
		{name: "above maximum", value: "301s"},
		{name: "negative", value: "-1s"},
		{name: "invalid", value: "later"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(string) (string, bool) {
				if tt.name == "default" {
					return "", false
				}
				return tt.value, true
			}
			got, err := drainTimeoutFromEnv(lookup)
			if (err == nil) != tt.ok {
				t.Fatalf("drainTimeoutFromEnv() err=%v, want success=%t", err, tt.ok)
			}
			if err == nil && got != tt.want {
				t.Fatalf("drainTimeoutFromEnv()=%s, want %s", got, tt.want)
			}
		})
	}
}

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

func TestUnifiedRuntimeRoutesDataPlaneAdminAndEmbeddedConsole(t *testing.T) {
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	handler, closeRuntime, err := buildRuntime(context.Background(), "all", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("build unified runtime: %v", err)
	}
	defer closeRuntime()

	ui := httptest.NewRecorder()
	handler.ServeHTTP(ui, httptest.NewRequest(http.MethodGet, "/", nil))
	if ui.Code != http.StatusOK || ui.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("embedded console unavailable: status=%d headers=%v", ui.Code, ui.Header())
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("health probe %s returned %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/admin/v1/overview/summary", "/v1/models"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Header().Get("Content-Type") == "text/html" {
			t.Fatalf("API path %s fell through to SPA: status=%d", path, rec.Code)
		}
		if rec.Code == http.StatusNotFound {
			t.Fatalf("API surface %s was not mounted: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
	unknown := httptest.NewRecorder()
	handler.ServeHTTP(unknown, httptest.NewRequest(http.MethodGet, "/admin/v1/not-a-route", nil))
	if unknown.Header().Get("Content-Type") == "text/html" {
		t.Fatal("unknown Admin API path fell through to the console")
	}
}

func TestRuntimeWithoutPublicOAuthRedirectStillServesAndFailsOAuthClosed(t *testing.T) {
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	t.Setenv("TANPOPO_TEST_HERMETIC", "0")
	t.Setenv("TANPOPO_OAUTH_REDIRECT_URI", "")

	handler, closeRuntime, err := buildRuntime(context.Background(), "all", "0.0.0.0:8080")
	if err != nil {
		t.Fatalf("build public runtime without OAuth callback configuration: %v", err)
	}
	defer closeRuntime()

	ready := httptest.NewRecorder()
	handler.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if ready.Code != http.StatusOK {
		t.Fatalf("public runtime readiness returned %d: %s", ready.Code, ready.Body.String())
	}

	callback := httptest.NewRecorder()
	handler.ServeHTTP(callback, httptest.NewRequest(http.MethodGet, "/admin/v1/oauth/callback", nil))
	if callback.Code != http.StatusServiceUnavailable || !strings.Contains(callback.Body.String(), "oauth_unavailable") {
		t.Fatalf("OAuth callback without explicit HTTPS URI returned %d: %s", callback.Code, callback.Body.String())
	}
}

func TestReadinessFailsImmediatelyAfterDrainStartsButLivenessStaysHealthy(t *testing.T) {
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	ctx, cancel := context.WithCancel(context.Background())
	handler, closeRuntime, err := buildRuntime(ctx, "all", "127.0.0.1:8080")
	if err != nil {
		cancel()
		t.Fatalf("build runtime: %v", err)
	}
	defer closeRuntime()
	cancel()

	ready := httptest.NewRecorder()
	handler.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if ready.Code != http.StatusServiceUnavailable {
		t.Fatalf("readiness returned %d after drain began", ready.Code)
	}
	live := httptest.NewRecorder()
	handler.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if live.Code != http.StatusOK {
		t.Fatalf("liveness returned %d while process was draining", live.Code)
	}
}

func TestGracefulShutdownLetsActiveSSEStreamFinish(t *testing.T) {
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	appHandler, closeRuntime, err := buildRuntime(runtimeCtx, "all", "127.0.0.1:8080")
	if err != nil {
		cancelRuntime()
		t.Fatalf("build runtime: %v", err)
	}
	t.Cleanup(func() {
		cancelRuntime()
		closeRuntime()
	})

	streamStarted := make(chan struct{})
	finishStream := make(chan struct{})
	handler := http.NewServeMux()
	handler.HandleFunc("/test/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if _, writeErr := io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"in progress\"}}]}\n\n"); writeErr != nil {
			return
		}
		w.(http.Flusher).Flush()
		close(streamStarted)
		<-finishStream
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	handler.Handle("/", appHandler)
	server := httptest.NewUnstartedServer(handler)
	server.Start()
	t.Cleanup(server.Close)

	client := netguard.NewHTTPClient()
	client.Timeout = 5 * time.Second
	t.Cleanup(client.CloseIdleConnections)
	streamResult := make(chan struct {
		body string
		err  error
	}, 1)
	go func() {
		resp, getErr := client.Get(server.URL + "/test/stream")
		if getErr != nil {
			streamResult <- struct {
				body string
				err  error
			}{err: getErr}
			return
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		streamResult <- struct {
			body string
			err  error
		}{body: string(body), err: readErr}
	}()
	select {
	case <-streamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE handler did not emit its first frame")
	}

	cancelRuntime()
	ready, err := client.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatalf("request readiness while draining: %v", err)
	}
	_ = ready.Body.Close()
	if ready.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readiness during drain=%d, want %d", ready.StatusCode, http.StatusServiceUnavailable)
	}

	shutdownDone := make(chan error, 1)
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelShutdown()
	go func() { shutdownDone <- server.Config.Shutdown(shutdownCtx) }()
	select {
	case err := <-shutdownDone:
		t.Fatalf("graceful shutdown returned before active SSE stream finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(finishStream)
	select {
	case result := <-streamResult:
		if result.err != nil {
			t.Fatalf("read drained SSE stream: %v", result.err)
		}
		if !strings.Contains(result.body, "in progress") || !strings.Contains(result.body, "data: [DONE]") {
			t.Fatalf("graceful drain did not preserve stream frames and terminal marker: %q", result.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SSE stream did not finish after release")
	}
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("graceful shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("graceful shutdown did not complete after the SSE stream finished")
	}
}

func TestControlPlaneRoleDoesNotMountDataPlane(t *testing.T) {
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	handler, closeRuntime, err := buildRuntime(context.Background(), "control-plane", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("build control-plane runtime: %v", err)
	}
	defer closeRuntime()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Type") == "text/html" {
		t.Fatalf("control-plane role exposed a Data Plane handler: status=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestReadinessFailsWhenVaultOrPluginStorageIsUnavailable(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	t.Setenv("TANPOPO_DATA_DIR", dataDir)
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	handler, closeRuntime, err := buildRuntime(context.Background(), "all", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("build runtime: %v", err)
	}
	pluginsDir := filepath.Join(dataDir, "plugins")
	if err := os.Remove(pluginsDir); err != nil {
		closeRuntime()
		t.Fatalf("remove plugin storage: %v", err)
	}
	probe := httptest.NewRecorder()
	handler.ServeHTTP(probe, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	closeRuntime()
	if probe.Code != http.StatusServiceUnavailable {
		t.Fatalf("readiness returned %d while plugin storage was missing", probe.Code)
	}
}

func TestReadinessRejectsWrongButValidMasterKEK(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dataDir, "tanpopo.db")
	ctx := context.Background()
	store, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath})
	if err != nil {
		t.Fatalf("open setup database: %v", err)
	}
	org, err := store.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "readiness-org", DisplayName: "Readiness Org"})
	if err != nil {
		_ = store.Close()
		t.Fatalf("create organization: %v", err)
	}
	correctKey, err := vault.ParseMasterKeyString("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		_ = store.Close()
		t.Fatalf("parse setup key: %v", err)
	}
	kek, err := vault.NewStaticKEKProvider("kek_v1", correctKey)
	clear(correctKey)
	if err != nil {
		_ = store.Close()
		t.Fatalf("create setup KEK: %v", err)
	}
	keyVault, err := vault.NewStore(vault.Config{DB: store.RawDB(), KEK: kek, PostShredHook: store.CheckpointWAL})
	if err != nil {
		kek.Close()
		_ = store.Close()
		t.Fatalf("create setup vault: %v", err)
	}
	if _, err := keyVault.EnsureOrgDEK(ctx, org.ID); err != nil {
		keyVault.Close()
		kek.Close()
		_ = store.Close()
		t.Fatalf("persist Org DEK: %v", err)
	}
	keyVault.Close()
	kek.Close()
	if err := store.Close(); err != nil {
		t.Fatalf("close setup database: %v", err)
	}

	t.Setenv("TANPOPO_DATA_DIR", dataDir)
	t.Setenv("TANPOPO_MASTER_KEY", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	handler, closeRuntime, err := buildRuntime(ctx, "all", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("build runtime with syntactically valid wrong key: %v", err)
	}
	defer closeRuntime()
	probe := httptest.NewRecorder()
	handler.ServeHTTP(probe, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if probe.Code != http.StatusServiceUnavailable {
		t.Fatalf("readiness returned %d with wrong Master KEK", probe.Code)
	}
}

func TestServeRefusesInsecureMasterKEKFileBeforeListening(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // Windows uses ACL-based key-file checks, covered by platform-specific tests.
	}
	root := t.TempDir()
	keyPath := filepath.Join(root, "master.key")
	if err := os.WriteFile(keyPath, []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", keyPath)
	if err := serve(context.Background(), "all", "127.0.0.1:0"); !errors.Is(err, vault.ErrInsecureKeyfilePermissions) {
		t.Fatalf("serve should reject insecure Master KEK permissions before binding a listener, got %v", err)
	}
}

func TestDataPlaneRoleDoesNotMountControlPlaneOrMintBootstrapToken(t *testing.T) {
	const parentDirEnv = "TANPOPO_TEST_DATA_PLANE_PARENT_DIR"
	const nonceEnv = "TANPOPO_TEST_DATA_PLANE_NONCE"
	if isDataPlaneRuntimeChildInvocation() {
		if nonce := os.Getenv(nonceEnv); nonce != "" {
			testDataPlaneRoleRuntimeChild(t, os.Getenv("TANPOPO_DATA_DIR"), os.Getenv(parentDirEnv), nonce)
			return
		}
	}
	parentDir := t.TempDir()
	dataDir := filepath.Join(parentDir, "data")
	readyPath := filepath.Join(parentDir, "shutdown.ready")
	releasePath := filepath.Join(parentDir, "shutdown.release")
	logPath := filepath.Join(parentDir, "child.log")
	challengePath := filepath.Join(parentDir, "shutdown.challenge")
	nonceBytes := make([]byte, 32)
	if _, err := rand.Read(nonceBytes); err != nil {
		t.Fatalf("generate child handshake: %v", err)
	}
	nonce := hex.EncodeToString(nonceBytes)
	if err := os.WriteFile(challengePath, []byte(nonce), 0o600); err != nil {
		t.Fatalf("write child handshake: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDataPlaneRoleDoesNotMountControlPlaneOrMintBootstrapToken$")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("create child log: %v", err)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = testEnvWithOverrides(os.Environ(), map[string]string{
		parentDirEnv:                   parentDir,
		nonceEnv:                       nonce,
		"TANPOPO_DATA_DIR":             dataDir,
		"TANPOPO_PLUGINS_DIR":          filepath.Join(dataDir, "plugins"),
		"TANPOPO_DB_PATH":              filepath.Join(dataDir, "tanpopo.db"),
		"TANPOPO_LOCK_FILE":            filepath.Join(dataDir, "tanpopo.lock"),
		"TANPOPO_BOOTSTRAP_TOKEN_FILE": filepath.Join(dataDir, "bootstrap.token"),
		"TANPOPO_MASTER_KEY":           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"TANPOPO_MASTER_KEY_FILE":      "",
		"TANPOPO_TEST_HERMETIC":        "1",
	})
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start data-plane runtime child: %v", err)
	}
	_ = logFile.Close()
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	waited := false
	defer func() {
		if waited {
			return
		}
		_ = os.WriteFile(releasePath, []byte("release"), 0o600)
		select {
		case <-waitDone:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-waitDone
		}
	}()

	deadline := time.Now().Add(110 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyPath); err == nil {
			ready = true
			break
		} else if !os.IsNotExist(err) {
			t.Fatalf("check child shutdown marker: %v", err)
		}
		select {
		case err := <-waitDone:
			waited = true
			t.Fatalf("data-plane runtime child exited before shutdown check: %v\n%s", err, readTestLog(logPath))
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		_ = os.WriteFile(releasePath, []byte("release"), 0o600)
		select {
		case err := <-waitDone:
			waited = true
			t.Fatalf("data-plane runtime child did not reach shutdown check: %v\n%s", err, readTestLog(logPath))
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-waitDone
			waited = true
			t.Fatalf("data-plane runtime child did not reach shutdown check\n%s", readTestLog(logPath))
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "tanpopo.db")); err != nil {
		_ = os.WriteFile(releasePath, []byte("release"), 0o600)
		<-waitDone
		waited = true
		t.Fatalf("child did not create its SQLite database: %v\n%s", err, readTestLog(logPath))
	}
	// The child has shut down the runtime and dropped its local references but
	// remains alive. Deletion here verifies SQLite released the file handles
	// before process exit; subprocess isolation keeps repeated runs independent.
	var removeErr error
	for attempt := 0; attempt < 600; attempt++ {
		removeErr = os.RemoveAll(dataDir)
		if removeErr == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	owners := "not captured"
	if removeErr != nil {
		if discovered, ownerErr := fileLockOwners(filepath.Join(dataDir, "tanpopo.db")); ownerErr != nil {
			owners = fmt.Sprintf("lookup failed: %v", ownerErr)
		} else {
			owners = discovered
		}
		if child, childErr := os.ReadFile(readyPath); childErr == nil {
			owners += fmt.Sprintf("; child process %s", strings.TrimSpace(string(child)))
		} else {
			owners += fmt.Sprintf("; child identity unavailable: %v", childErr)
		}
	}
	_ = os.WriteFile(releasePath, []byte("release"), 0o600)
	childErr := <-waitDone
	waited = true
	t.Logf("data-plane runtime child diagnostics:\n%s", readTestLog(logPath))
	if childErr != nil {
		t.Fatalf("data-plane runtime child failed: %v\n%s", childErr, readTestLog(logPath))
	}
	if removeErr != nil {
		// Distinguish a handle tied to the still-running child from a transient
		// or external Windows sharing violation. A post-exit success is diagnostic
		// only: the runtime must release its files before the process exits.
		var postExitErr error
		for attempt := 0; attempt < 40; attempt++ {
			postExitErr = os.RemoveAll(dataDir)
			if postExitErr == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if postExitErr == nil {
			t.Fatalf("runtime left data directory locked until child process exit: before exit: %v; removal succeeded after exit; Windows file-lock owners: %s\n%s", removeErr, owners, readTestLog(logPath))
		}
		t.Fatalf("runtime left data directory locked after shutdown: before exit: %v; after exit: %v; Windows file-lock owners: %s\n%s", removeErr, postExitErr, owners, readTestLog(logPath))
	}
}

func isDataPlaneRuntimeChildInvocation() bool {
	const selector = "^TestDataPlaneRoleDoesNotMountControlPlaneOrMintBootstrapToken$"
	for i, arg := range os.Args {
		if arg == "-test.run="+selector || (arg == "-test.run" && i+1 < len(os.Args) && os.Args[i+1] == selector) {
			return true
		}
	}
	return false
}

func testDataPlaneRoleRuntimeChild(t *testing.T, dataDir, parentDir, nonce string) {
	parentAbs, err := filepath.Abs(parentDir)
	tempAbs, tempErr := filepath.Abs(os.TempDir())
	if err != nil || tempErr != nil || !filepath.IsAbs(parentDir) || filepath.Clean(dataDir) != filepath.Join(parentAbs, "data") {
		t.Fatalf("child data directory is outside its temporary parent: parent=%q data=%q", parentDir, dataDir)
	}
	rel, err := filepath.Rel(tempAbs, parentAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("child parent directory is outside the system temp root: parent=%q temp=%q", parentAbs, tempAbs)
	}
	challenge, err := os.ReadFile(filepath.Join(parentDir, "shutdown.challenge"))
	if err != nil || string(challenge) != nonce {
		t.Fatalf("child handshake is invalid: %v", err)
	}
	if filepath.Clean(os.Getenv("TANPOPO_DB_PATH")) != filepath.Join(parentAbs, "data", "tanpopo.db") ||
		filepath.Clean(os.Getenv("TANPOPO_PLUGINS_DIR")) != filepath.Join(parentAbs, "data", "plugins") ||
		filepath.Clean(os.Getenv("TANPOPO_LOCK_FILE")) != filepath.Join(parentAbs, "data", "tanpopo.lock") ||
		filepath.Clean(os.Getenv("TANPOPO_BOOTSTRAP_TOKEN_FILE")) != filepath.Join(parentAbs, "data", "bootstrap.token") {
		t.Fatal("child runtime paths are not confined to the temporary data directory")
	}
	var runtimeDB *sql.DB
	handler, closeRuntime, err := buildRuntimeWithBeforeSQLiteClose(context.Background(), "data-plane", "127.0.0.1:8080", func(db *sql.DB) {
		runtimeDB = db
		stats := db.Stats()
		fmt.Fprintf(os.Stderr, "pre-close SQLite pool: open=%d in_use=%d idle=%d\n", stats.OpenConnections, stats.InUse, stats.Idle)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		conn, inspectErr := db.Conn(ctx)
		if inspectErr != nil {
			fmt.Fprintf(os.Stderr, "pre-close SQLite connection inspection failed: %v\n", inspectErr)
			return
		}
		defer conn.Close()
		statements, inspectErr := sqliteOpenStatements(conn)
		if inspectErr != nil {
			fmt.Fprintf(os.Stderr, "pre-close SQLite statement inspection failed: %v\n", inspectErr)
			return
		}
		statementIDs := make([]string, 0, len(statements))
		for _, statement := range statements {
			digest := sha256.Sum256([]byte(statement))
			statementIDs = append(statementIDs, hex.EncodeToString(digest[:8]))
		}
		sort.Strings(statementIDs)
		fmt.Fprintf(os.Stderr, "pre-close SQLite statement IDs (%d): %v\n", len(statementIDs), statementIDs)
	})
	if err != nil {
		t.Fatalf("build data-plane runtime: %v", err)
	}
	for _, path := range []string{"/admin/v1/unknown", "/"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Type") == "text/html" {
			t.Fatalf("data-plane role exposed control-plane route %s: status=%d type=%q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "bootstrap.token")); !os.IsNotExist(err) {
		t.Fatalf("data-plane role created an unused bootstrap token: err=%v", err)
	}
	if err := closeRuntime(); err != nil {
		t.Fatalf("runtime shutdown returned error: %v\nactive goroutine functions:\n%s", err, runtimeGoroutineFunctionNames())
	}
	stats := runtimeDB.Stats()
	fmt.Fprintf(os.Stderr, "post-close SQLite pool: open=%d in_use=%d idle=%d\n", stats.OpenConnections, stats.InUse, stats.Idle)
	handler = nil
	closeRuntime = nil
	runtime.GC()
	runtime.Gosched()
	runtime.GC()
	fmt.Fprintf(os.Stderr, "post-shutdown goroutine functions:\n%s", runtimeGoroutineFunctionNames())
	if err := os.WriteFile(filepath.Join(parentDir, "shutdown.ready"), []byte(fmt.Sprintf("pid=%d", os.Getpid())), 0o600); err != nil {
		t.Fatalf("write child shutdown marker: %v", err)
	}
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(parentDir, "shutdown.release")); err == nil {
			return
		} else if !os.IsNotExist(err) {
			t.Fatalf("check parent release marker: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for parent cleanup assertion")
}

func testEnvWithOverrides(env []string, overrides map[string]string) []string {
	result := make([]string, 0, len(env)+len(overrides))
	allowed := map[string]struct{}{
		"PATH": {}, "SYSTEMROOT": {}, "WINDIR": {}, "TEMP": {}, "TMP": {}, "TMPDIR": {},
		"TANPOPO_TEST_HERMETIC": {},
	}
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if _, replace := overrides[name]; replace {
			continue
		}
		if _, keep := allowed[name]; keep {
			result = append(result, entry)
		}
	}
	for name, value := range overrides {
		result = append(result, name+"="+value)
	}
	return result
}

func readTestLog(path string) string {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(could not read child log: %v)", err)
	}
	return string(content)
}

func runtimeGoroutineFunctionNames() string {
	stacks := make([]byte, 64<<10)
	n := runtime.Stack(stacks, true)
	var out strings.Builder
	for _, line := range strings.Split(string(stacks[:n]), "\n") {
		if strings.HasPrefix(line, "goroutine ") {
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		if strings.HasPrefix(line, "\t") || line == "" {
			continue
		}
		if name := runtimeFunctionName(line); name != "" {
			out.WriteString(name)
			out.WriteString("()\n")
		}
	}
	return out.String()
}

func runtimeFunctionName(frame string) string {
	if open := strings.LastIndexByte(frame, '('); open > 0 {
		return frame[:open]
	}
	return ""
}

func TestRuntimeFunctionNameKeepsMethodAndReceiver(t *testing.T) {
	got := runtimeFunctionName("database/sql.(*DB).connection(0xc000, 0x1)")
	if want := "database/sql.(*DB).connection"; got != want {
		t.Fatalf("runtimeFunctionName() = %q, want %q", got, want)
	}
}

func TestStandaloneBinaryServesWithoutSourceAssets(t *testing.T) {
	buildDir := t.TempDir()
	binaryName := "tanpopo"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(buildDir, binaryName)
	build := exec.Command("go", "build", "-o", binaryPath, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build standalone binary: %v\n%s", err, output)
	}
	emptyDir := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(emptyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	standalone := filepath.Join(emptyDir, binaryName)
	if err := copyFile(binaryPath, standalone); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(emptyDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != binaryName {
		t.Fatalf("standalone directory has extra files: %v err=%v", entries, err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dataDir := filepath.Join(t.TempDir(), "instance")
	t.Setenv("TANPOPO_DATA_DIR", dataDir)
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")
	t.Setenv("TANPOPO_METRICS_LISTEN", "127.0.0.1:0")
	command := exec.CommandContext(ctx, standalone, "serve", "--listen", address)
	command.Dir = emptyDir
	command.Env = os.Environ()
	var logs strings.Builder
	command.Stdout = io.Discard
	command.Stderr = &logs
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
	})
	client := netguard.NewHTTPClient()
	baseURL := "http://" + address
	var ready bool
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		resp, requestErr := client.Get(baseURL + "/")
		if requestErr == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("standalone server did not start: %v; logs=%s", ctx.Err(), logs.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !ready {
		t.Fatalf("standalone server did not become ready; logs=%s", logs.String())
	}
	for _, path := range []string{"/admin/v1/unknown", "/v1/models"} {
		resp, err := client.Get(baseURL + path)
		if err != nil {
			t.Fatalf("request %s: %v", path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("standalone API path %s fell through to embedded UI", path)
		}
	}
}

func copyFile(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func TestServeFailsClosedOnPostgresAndInvalidStorageEngine(t *testing.T) {
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_MASTER_KEY_FILE", "")

	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgresql")
	if _, _, err := buildRuntime(context.Background(), "all", "127.0.0.1:8080"); err == nil {
		t.Fatalf("expected error for invalid TANPOPO_STORAGE_ENGINE")
	}

	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgres")
	t.Setenv("TANPOPO_PG_DSN", "")
	if _, _, err := buildRuntime(context.Background(), "all", "127.0.0.1:8080"); err == nil {
		t.Fatalf("expected fail-closed error when postgres runtime is selected without DSN")
	}
}

func TestAllowedOriginsEnvAndLoopbackFallback(t *testing.T) {
	t.Setenv("TANPOPO_ALLOWED_ORIGINS", "")
	def := allowedOrigins("127.0.0.1:8080")
	if len(def) != 2 || def[0] != "http://127.0.0.1:8080" || def[1] != "https://127.0.0.1:8080" {
		t.Fatalf("unexpected default allowedOrigins: %v", def)
	}
	if wild := allowedOrigins("0.0.0.0:8080"); wild != nil {
		t.Fatalf("expected nil allowedOrigins for unspecified listen addr 0.0.0.0:8080, got %v", wild)
	}
	if nonLoop := allowedOrigins("10.0.1.5:8080"); len(nonLoop) != 1 || nonLoop[0] != "https://10.0.1.5:8080" {
		t.Fatalf("expected https-only origin for non-loopback listen addr, got %v", nonLoop)
	}

	t.Setenv("TANPOPO_ALLOWED_ORIGINS", " https://Console.Example.COM/ , , *, null, ftp://bad.example, https://user:pass@evil.example, https://evil.example/path, https://127.0.0.1:8443 ")
	custom := allowedOrigins("127.0.0.1:8080")
	if len(custom) != 2 || custom[0] != "https://console.example.com" || custom[1] != "https://127.0.0.1:8443" {
		t.Fatalf("unexpected custom allowedOrigins: %v", custom)
	}

	t.Setenv("TANPOPO_ALLOWED_ORIGINS", "*,null,invalid-origin")
	if badOnly := allowedOrigins("127.0.0.1:8080"); len(badOnly) != 0 {
		t.Fatalf("expected all invalid TANPOPO_ALLOWED_ORIGINS entries to fail closed, got %v", badOnly)
	}
}

func TestA2AAndMCPSPADispatch(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("TANPOPO_DATA_DIR", dataDir)
	t.Setenv("TANPOPO_PLUGINS_DIR", filepath.Join(dataDir, "plugins"))
	t.Setenv("TANPOPO_DB_PATH", filepath.Join(dataDir, "tanpopo.db"))
	t.Setenv("TANPOPO_LOCK_FILE", filepath.Join(dataDir, "tanpopo.lock"))
	t.Setenv("TANPOPO_BOOTSTRAP_TOKEN_FILE", filepath.Join(dataDir, "bootstrap.token"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_TEST_HERMETIC", "1")
	t.Setenv("TANPOPO_A2A_ENABLED", "true")

	handler, closeRuntime, err := buildRuntime(context.Background(), "all", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("buildRuntime: %v", err)
	}
	defer func() { _ = closeRuntime() }()

	// Browser navigation to /a2a/agents or /mcp/servers serves Web Console HTML; uncleaned /a2a//agents canonicalizes with 307.
	for _, route := range []string{"/a2a/agents", "/mcp/servers"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(strings.ToLower(rec.Header().Get("Content-Type")), "text/html") {
			t.Fatalf("GET %s text/html expected 200 text/html, got %d type=%q", route, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	reqUnclean := httptest.NewRequest(http.MethodGet, "/a2a//agents", nil)
	reqUnclean.Header.Set("Accept", "text/html")
	recUnclean := httptest.NewRecorder()
	handler.ServeHTTP(recUnclean, reqUnclean)
	if recUnclean.Code != http.StatusTemporaryRedirect || recUnclean.Header().Get("Location") != "/a2a/agents" {
		t.Fatalf("GET /a2a//agents expected 307 -> /a2a/agents, got %d Location=%q", recUnclean.Code, recUnclean.Header().Get("Location"))
	}

	// API requests with Authorization or X-Tanpopo-Virtual-Key stay on A2A handler (never SPA HTML).
	reqAPI := httptest.NewRequest(http.MethodGet, "/a2a/agents", nil)
	reqAPI.Header.Set("Accept", "text/html")
	reqAPI.Header.Set("Authorization", "Bearer vk_tp_test_00000000000000000000000000000000")
	recAPI := httptest.NewRecorder()
	handler.ServeHTTP(recAPI, reqAPI)
	if strings.Contains(strings.ToLower(recAPI.Header().Get("Content-Type")), "text/html") {
		t.Fatalf("authenticated A2A API call unexpectedly returned SPA HTML")
	}
}

func TestPreStopWaitFromEnv(t *testing.T) {
	t.Setenv("TANPOPO_PRESTOP_WAIT", "")
	d, err := preStopWaitFromEnv(os.LookupEnv)
	if err != nil || d != 0 {
		t.Fatalf("expected 0s default preStop wait, got %v err=%v", d, err)
	}
	t.Setenv("TANPOPO_PRESTOP_WAIT", "750ms")
	d, err = preStopWaitFromEnv(os.LookupEnv)
	if err != nil || d != 750*time.Millisecond {
		t.Fatalf("expected 750ms preStop wait, got %v err=%v", d, err)
	}
	t.Setenv("TANPOPO_PRESTOP_WAIT", "45s")
	if _, err := preStopWaitFromEnv(os.LookupEnv); err == nil {
		t.Fatal("expected >30s TANPOPO_PRESTOP_WAIT to fail validation")
	}
}

// TP-IMP-0070/FEAT-036: --prestop-wait / --drain-timeout flag parsing.
func TestDrainFlagParsingTPIMP0070(t *testing.T) {
	t.Parallel()
	if _, set, err := drainTimeoutFromFlag(""); err != nil || set {
		t.Fatalf("empty drain flag must be unset, got set=%v err=%v", set, err)
	}
	if d, set, err := drainTimeoutFromFlag("120s"); err != nil || !set || d != 120*time.Second {
		t.Fatalf("120s drain flag: d=%v set=%v err=%v", d, set, err)
	}
	if _, _, err := drainTimeoutFromFlag("301s"); err == nil {
		t.Fatal("drain flag over 300s must fail validation")
	}
	if _, _, err := drainTimeoutFromFlag("-1s"); err == nil {
		t.Fatal("negative drain flag must fail validation")
	}
	if _, set, err := preStopWaitFromFlag(""); err != nil || set {
		t.Fatalf("empty prestop flag must be unset, got set=%v err=%v", set, err)
	}
	if d, set, err := preStopWaitFromFlag("5s"); err != nil || !set || d != 5*time.Second {
		t.Fatalf("5s prestop flag: d=%v set=%v err=%v", d, set, err)
	}
	if _, _, err := preStopWaitFromFlag("45s"); err == nil {
		t.Fatal("prestop flag over 30s must fail validation")
	}
	// The registered command exposes both flags (AC-036 CLI surface).
	cmd := newServeCommand(i18n.Locale("en"))
	for _, name := range []string{"drain-timeout", "prestop-wait"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Fatalf("serve command must register --%s", name)
		}
	}
}

func TestDEF063_064_065_072_InternalMetricsListenerOTLPAndClusterNodes(t *testing.T) {
	var (
		mu       sync.Mutex
		gotPaths = map[string]int{}
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		gotPaths[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "tanpopo.db")
	t.Setenv("TANPOPO_DATA_DIR", dataDir)
	t.Setenv("TANPOPO_PLUGINS_DIR", filepath.Join(dataDir, "plugins"))
	t.Setenv("TANPOPO_DB_PATH", dbPath)
	t.Setenv("TANPOPO_LOCK_FILE", filepath.Join(dataDir, "tanpopo.lock"))
	t.Setenv("TANPOPO_BOOTSTRAP_TOKEN_FILE", filepath.Join(dataDir, "bootstrap.token"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_TEST_HERMETIC", "1")
	t.Setenv("TANPOPO_METRICS_SCRAPE_TOKEN", "scrape-secret-r4")
	t.Setenv("TANPOPO_METRICS_INCLUDE_TENANT_LABELS", "false")
	t.Setenv("TANPOPO_OTLP_ENDPOINT", collector.URL)
	t.Setenv("TANPOPO_OTLP_ALLOW_PRIVATE_IP", "true")
	t.Setenv("TANPOPO_OTLP_ALLOWED_CIDRS", "127.0.0.1/32")
	t.Setenv("TANPOPO_OTLP_METRICS_EXPORT_INTERVAL", "25ms")
	t.Setenv("TANPOPO_NODE_ID", "node-r4-all")
	t.Setenv("TANPOPO_LOG_OUT", "discard")

	srvCtx, cancelSrv := context.WithCancel(context.Background())
	listenCh := make(chan struct {
		main    string
		metrics string
	}, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveWithConfig(srvCtx, "all", "127.0.0.1:0", serveRuntimeConfig{
			MetricsListen:    "127.0.0.1:0",
			HasMetricsListen: true,
			OnListen: func(mainAddr, metricsAddr string) {
				listenCh <- struct {
					main    string
					metrics string
				}{main: mainAddr, metrics: metricsAddr}
			},
		})
	}()

	addrs := <-listenCh
	if addrs.main == "" || addrs.metrics == "" {
		cancelSrv()
		t.Fatalf("expected non-empty main and internal metrics listeners, got %+v", addrs)
	}

	client := collector.Client()
	client.Timeout = 3 * time.Second

	// 1. DEF-064: Unauthenticated or invalid Bearer on internal /metrics returns 401; valid Bearer returns 200 without tenant labels.
	respUnauth, err := client.Get("http://" + addrs.metrics + "/metrics")
	if err != nil {
		cancelSrv()
		t.Fatalf("GET unauth metrics: %v", err)
	}
	_ = respUnauth.Body.Close()
	if respUnauth.StatusCode != http.StatusUnauthorized {
		cancelSrv()
		t.Fatalf("DEF-064 expected 401 on unauthenticated /metrics, got %d", respUnauth.StatusCode)
	}

	reqBad, _ := http.NewRequest(http.MethodGet, "http://"+addrs.metrics+"/metrics", nil)
	reqBad.Header.Set("Authorization", "Bearer wrong-token")
	respBad, err := client.Do(reqBad)
	if err != nil {
		cancelSrv()
		t.Fatalf("GET wrong token metrics: %v", err)
	}
	_ = respBad.Body.Close()
	if respBad.StatusCode != http.StatusUnauthorized {
		cancelSrv()
		t.Fatalf("DEF-064 expected 401 on invalid token /metrics, got %d", respBad.StatusCode)
	}

	reqOK, _ := http.NewRequest(http.MethodGet, "http://"+addrs.metrics+"/metrics", nil)
	reqOK.Header.Set("Authorization", "Bearer scrape-secret-r4")
	respOK, err := client.Do(reqOK)
	if err != nil {
		cancelSrv()
		t.Fatalf("GET authed metrics: %v", err)
	}
	metricsBody, _ := io.ReadAll(respOK.Body)
	_ = respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		cancelSrv()
		t.Fatalf("DEF-064 expected 200 on authenticated internal /metrics, got %d body=%s", respOK.StatusCode, string(metricsBody))
	}
	if !strings.Contains(string(metricsBody), "tanpopo_config_snapshot_age_seconds") {
		cancelSrv()
		t.Fatalf("expected tanpopo_config_snapshot_age_seconds in /metrics output, got:\n%s", string(metricsBody))
	}

	// 2. DEF-063/065: Exercise admin API + data plane to produce logs, spans, and metrics exported via OTLP.
	respAdmin, err := client.Get("http://" + addrs.main + "/admin/v1/auth/session")
	if err == nil {
		_ = respAdmin.Body.Close()
	}
	respDP, err := client.Get("http://" + addrs.main + "/v1/models")
	if err == nil {
		_ = respDP.Body.Close()
	}

	// 3. DEF-072: Verify node registered itself in cluster_nodes while alive.
	roDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		cancelSrv()
		t.Fatalf("open sqlite db read: %v", err)
	}
	var nodeRole string
	if err := roDB.QueryRow(`SELECT role FROM cluster_nodes WHERE node_id = ?`, "node-r4-all").Scan(&nodeRole); err != nil || nodeRole != "all" {
		_ = roDB.Close()
		cancelSrv()
		t.Fatalf("DEF-072 expected node-r4-all in cluster_nodes with role=all, got role=%q err=%v", nodeRole, err)
	}

	// Wait briefly for periodic /v1/metrics tick, then cleanly cancel and await flush on shutdown.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		hasMetrics := gotPaths["/v1/metrics"] > 0
		hasLogs := gotPaths["/v1/logs"] > 0
		mu.Unlock()
		if hasMetrics && hasLogs {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancelSrv()
	if sErr := <-errCh; sErr != nil {
		_ = roDB.Close()
		t.Fatalf("serveWithConfig shutdown error: %v", sErr)
	}

	// TP-IMP-0056/FND-014: graceful shutdown tombstones the self row
	// (LC-21 STOPPED_TOMBSTONED, retained with stopped_at_ms) instead
	// of deleting it; OTLP signals still export on shutdown.
	var remaining int
	var tombstoneState string
	var stoppedAtMs sql.NullInt64
	if err := roDB.QueryRow(`SELECT COUNT(*), COALESCE(MAX(state), ''), MAX(stopped_at_ms) FROM cluster_nodes WHERE node_id = ?`, "node-r4-all").Scan(&remaining, &tombstoneState, &stoppedAtMs); err != nil {
		_ = roDB.Close()
		t.Fatalf("count cluster_nodes post-shutdown: %v", err)
	}
	_ = roDB.Close()
	if remaining != 1 || tombstoneState != "STOPPED_TOMBSTONED" || !stoppedAtMs.Valid {
		t.Fatalf("DEF-072/FND-014 expected retained STOPPED_TOMBSTONED self row with stopped_at_ms, remaining=%d state=%q stopped_valid=%t", remaining, tombstoneState, stoppedAtMs.Valid)
	}

	mu.Lock()
	logsHits := gotPaths["/v1/logs"]
	metricsHits := gotPaths["/v1/metrics"]
	mu.Unlock()
	if logsHits == 0 {
		t.Fatalf("DEF-063/065 expected OTLP /v1/logs export hits, got 0 (paths=%v)", gotPaths)
	}
	if metricsHits == 0 {
		t.Fatalf("DEF-065 expected OTLP /v1/metrics export hits, got 0 (paths=%v)", gotPaths)
	}

	// 4. Split-role control-plane runtime also exposes /metrics on control-plane mux.
	t.Setenv("TANPOPO_DATA_DIR", filepath.Join(t.TempDir(), "cp-data"))
	t.Setenv("TANPOPO_DB_PATH", "")
	t.Setenv("TANPOPO_LOCK_FILE", "")
	t.Setenv("TANPOPO_BOOTSTRAP_TOKEN_FILE", "")
	t.Setenv("TANPOPO_NODE_ID", "cp-role-only")
	cpHandler, closeCP, err := buildRuntime(context.Background(), "control-plane", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("buildRuntime control-plane: %v", err)
	}
	defer func() { _ = closeCP() }()
	cpRec := httptest.NewRecorder()
	cpReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	cpReq.Header.Set("Authorization", "Bearer scrape-secret-r4")
	cpHandler.ServeHTTP(cpRec, cpReq)
	if cpRec.Code != http.StatusOK || !strings.Contains(cpRec.Body.String(), "tanpopo_config_snapshot_age_seconds") {
		t.Fatalf("expected control-plane /metrics 200, got %d body=%s", cpRec.Code, cpRec.Body.String())
	}
}

// TP-IMP-0093 R6 (A2 test sibling): --storage-engine/--data-dir register
// with env-seeded defaults and report Changed() for flag>env precedence.
func TestServeCommandStorageEngineDataDirFlags(t *testing.T) {
	t.Setenv("TANPOPO_STORAGE_ENGINE", "postgres")
	t.Setenv("TANPOPO_DATA_DIR", "/tmp/tanpopo-0093-serve-data")
	cmd := newServeCommand(i18n.LocaleEn)
	storage := cmd.Flags().Lookup("storage-engine")
	if storage == nil || storage.DefValue != "postgres" {
		t.Fatalf("storage-engine flag = %v, want default postgres from env", storage)
	}
	dataDir := cmd.Flags().Lookup("data-dir")
	if dataDir == nil || dataDir.DefValue != "/tmp/tanpopo-0093-serve-data" {
		t.Fatalf("data-dir flag = %v, want default from TANPOPO_DATA_DIR", dataDir)
	}
	if cmd.Flags().Changed("storage-engine") {
		t.Fatal("storage-engine reported Changed before parsing")
	}
	if err := cmd.Flags().Set("storage-engine", "sqlite"); err != nil {
		t.Fatal(err)
	}
	if !cmd.Flags().Changed("storage-engine") {
		t.Fatal("storage-engine not Changed after Set; flag>env wiring broken")
	}
}
