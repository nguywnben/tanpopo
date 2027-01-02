// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"

	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TP-IMP-0093 AC-123-01 real-binary leg: compiled `tanpopo serve` (SQLite
// always; PostgreSQL when TANPOPO_TEST_PG_DSN is set), PAT login via
// --token-stdin, profile-driven remote read/write/killswitch execution in
// JSON output, and PAT rejection on the data plane (401).

const e2eMasterKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func e2eRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root %s not found: %v", root, err)
	}
	return root
}

func e2eFreePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return fmt.Sprintf("%d", ln.Addr().(*net.TCPAddr).Port)
}

func TestTPIMP0093RealBinaryRemoteParity(t *testing.T) {
	root := e2eRepoRoot(t)
	binName := "tanpopo"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	bin := filepath.Join(t.TempDir(), binName)
	build := exec.Command("go", "build", "-o", bin, "./cmd/tanpopo")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/tanpopo failed: %v\n%s", err, tailString(string(out), 4000))
	}

	t.Run("sqlite", func(t *testing.T) {
		runE2EBinarySuite(t, bin, "")
	})

	pgDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_DSN"))
	if pgDSN == "" {
		if os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatalf("TANPOPO_TEST_PG_DSN is required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		t.Log("postgres leg skipped: TANPOPO_TEST_PG_DSN unset")
		return
	}
	t.Run("postgres", func(t *testing.T) {
		runE2EBinarySuite(t, bin, pgDSN)
	})
}

func tailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func runE2EBinarySuite(t *testing.T, bin, pgDSN string) {
	t.Helper()
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	cfgHome := filepath.Join(tmp, "cfg")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgHome, 0o755); err != nil {
		t.Fatal(err)
	}
	base := "http://127.0.0.1:" + e2eFreePort(t)
	engine := "sqlite"
	if pgDSN != "" {
		engine = "postgres"
	}
	serveEnv := append(filteredE2EEnv(),
		"TANPOPO_DATA_DIR="+dataDir,
		"TANPOPO_MASTER_KEY="+e2eMasterKey,
		// MFA sealing requires the login HMAC key (mfaConfigured gate).
		"TANPOPO_LOGIN_HMAC_KEY=fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		"TANPOPO_LISTEN_ADDR="+strings.TrimPrefix(base, "http://"),
		"TANPOPO_STORAGE_ENGINE="+engine,
		"TANPOPO_OFFLINE=true",
	)
	if pgDSN != "" {
		serveEnv = append(serveEnv, "TANPOPO_PG_DSN="+pgDSN)
	}
	var serveLog bytes.Buffer
	serve := exec.Command(bin, "serve")
	serve.Env = serveEnv
	serve.Stdout = &serveLog
	serve.Stderr = &serveLog
	if err := serve.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	defer func() {
		_ = serve.Process.Kill()
		_ = serve.Wait()
	}()
	client := netguard.NewHTTPClient()
	client.Timeout = 10 * time.Second
	waitE2EHealth(t, client, base, &serveLog)

	tokenPath := filepath.Join(dataDir, "bootstrap.token")
	var bootstrapToken string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(tokenPath)
		if err == nil && strings.TrimSpace(string(raw)) != "" {
			bootstrapToken = strings.TrimSpace(string(raw))
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if bootstrapToken == "" {
		t.Fatalf("bootstrap.token never appeared in %s; serve log:\n%s", dataDir, tailString(serveLog.String(), 4000))
	}
	complete := e2ePostJSON(t, client, base+"/admin/v1/bootstrap/complete", map[string]any{
		"bootstrap_token":                bootstrapToken,
		"owner_email":                    "owner@e2e.test",
		"owner_password":                 "e2e-owner-password-123",
		"org_name":                       "E2EOrg",
		"project_name":                   "default",
		"master_kek_backup_acknowledged": true,
	}, nil)
	orgID, _ := complete["org_id"].(string)
	projectID, _ := complete["project_id"].(string)
	envID, _ := complete["env_id"].(string)
	if orgID == "" || projectID == "" || envID == "" {
		t.Fatalf("bootstrap complete response missing ids: %v", complete)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	sessionClient := netguard.NewHTTPClient()
	sessionClient.Timeout = 10 * time.Second
	sessionClient.Jar = jar
	loginResp := e2ePostJSON(t, sessionClient, base+"/admin/v1/auth/login", map[string]any{
		"email":    "owner@e2e.test",
		"password": "e2e-owner-password-123",
	}, nil)
	csrfToken, _ := loginResp["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("login response missing csrf_token: %v", loginResp)
	}
	// Token minting requires a fresh MFA step-up: enroll TOTP (first
	// enrollment is allowed), verify a live code, then mint.
	enroll := e2ePostJSON(t, sessionClient, base+"/admin/v1/auth/mfa/enroll", map[string]any{
		"factor_kind": "TOTP_SHA1",
		"label":       "e2e",
	}, map[string]string{"X-CSRF-Token": csrfToken})
	secretBase32, _ := enroll["secret_base32"].(string)
	if secretBase32 == "" {
		t.Fatalf("mfa enroll response missing secret_base32: %v", enroll)
	}
	stepUp := e2ePostJSON(t, sessionClient, base+"/admin/v1/auth/mfa/verify", map[string]any{
		"factor_kind": "TOTP_SHA1",
		"code":        e2eTOTPCode(t, secretBase32, time.Now()),
	}, map[string]string{"X-CSRF-Token": csrfToken})
	if _, ok := stepUp["step_up_expires_at_ms"]; !ok {
		t.Fatalf("mfa verify response missing step_up_expires_at_ms: %v", stepUp)
	}
	scopedRoles := []any{}
	if roles, ok := loginResp["roles"].([]any); ok {
		scopedRoles = roles
	}
	if len(scopedRoles) == 0 {
		t.Fatalf("login response carries no roles to scope the PAT: %v", loginResp)
	}
	tokenResp := e2ePostJSON(t, sessionClient, base+"/admin/v1/tokens", map[string]any{
		"token_kind":   "PAT",
		"name":         "e2e-pat",
		"scoped_roles": scopedRoles,
	}, map[string]string{"X-CSRF-Token": csrfToken})
	pat, _ := tokenResp["plaintext_token_once"].(string)
	if pat == "" {
		t.Fatalf("token create response missing plaintext_token_once: %v", tokenResp)
	}

	runTanpopo := func(stdin string, args ...string) (string, string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(filteredE2EEnv(), "XDG_CONFIG_HOME="+cfgHome)
		cmd.Stdin = strings.NewReader(stdin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		return stdout.String(), stderr.String(), code
	}
	mustRun := func(stdin string, args ...string) string {
		stdout, stderrText, code := runTanpopo(stdin, args...)
		if code != 0 {
			t.Fatalf("tanpopo %s exit=%d stdout=%q stderr=%q serveLog=%s", strings.Join(args, " "), code, tailString(stdout, 1000), tailString(stderrText, 1000), tailString(serveLog.String(), 2000))
		}
		return stdout
	}

	mustRun(pat+"\n", "--admin-url", base, "login", "--method", "pat", "--token-stdin", "--profile", "e2e", "--org", orgID)
	whoami := mustRun("", "--profile", "e2e", "whoami", "--output", "json")
	if !strings.Contains(whoami, "service-account") {
		t.Fatalf("whoami output missing PAT principal: %s", whoami)
	}
	createdOrg := mustRun("", "--profile", "e2e", "org", "create", "--set", "name=E2EChild", "--set", "slug=e2echild", "--output", "json")
	if !strings.Contains(createdOrg, "E2EChild") {
		t.Fatalf("org create output missing name: %s", createdOrg)
	}
	createdKey := mustRun("", "--profile", "e2e", "vkey", "create", "--set", "name=e2e-key", "--set", "project_id="+projectID, "--set", "env_id="+envID, "--set", `allowed_planes=["PROVIDER"]`, "--output", "json")
	if !strings.Contains(createdKey, "e2e-key") {
		t.Fatalf("vkey create output missing name: %s", createdKey)
	}
	mustRun("", "--profile", "e2e", "killswitch", "trigger",
		"--set", "target_level=PROJECT", "--set", "target_id="+projectID,
		"--set", "confirm_slug=default",
		"--set", "abort_active_streams=false", "--set", "reason=e2e-ac12301", "--output", "json")

	// PAT must be rejected on the data plane (AC-123-01).
	req, err := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(
		`{"model":"e2e","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+pat)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("data-plane probe failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("PAT on /v1/chat/completions status=%d, want 401", resp.StatusCode)
	}
}

func filteredE2EEnv() []string {
	drop := map[string]bool{
		"TANPOPO_URL": true, "TANPOPO_ADMIN_TOKEN": true, "TANPOPO_ORG": true,
		"TANPOPO_PROFILE": true, "TANPOPO_PROJECT": true, "TANPOPO_ENV": true,
		"TANPOPO_CONFIG_DIR": true,
	}
	out := []string{}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !drop[name] {
			out = append(out, entry)
		}
	}
	return out
}

func waitE2EHealth(t *testing.T, client *http.Client, base string, serveLog *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("serve never became healthy at %s; log:\n%s", base, tailString(serveLog.String(), 6000))
}

func e2eTOTPCode(t *testing.T, secretBase32 string, now time.Time) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secretBase32)))
	if err != nil {
		// Retry with standard padding tolerance.
		secret, err = base32.StdEncoding.DecodeString(strings.ToUpper(strings.TrimSpace(secretBase32)))
		if err != nil {
			t.Fatalf("decode totp secret: %v", err)
		}
	}
	counter := uint64(now.Unix() / 30)
	var counterBytes [8]byte
	binary.BigEndian.PutUint64(counterBytes[:], counter)
	mac := hmac.New(sha1.New, secret)
	_, _ = mac.Write(counterBytes[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset])&0x7f)<<24 | (uint32(sum[offset+1])&0xff)<<16 |
		(uint32(sum[offset+2])&0xff)<<8 | (uint32(sum[offset+3]) & 0xff)
	return fmt.Sprintf("%06d", value%1000000)
}

func e2ePostJSON(t *testing.T, client *http.Client, target string, payload any, headers map[string]string) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("POST %s status=%d body=%s", target, resp.StatusCode, string(body))
	}
	decoded := map[string]any{}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("POST %s invalid JSON: %v body=%s", target, err, string(body))
	}
	return decoded
}
