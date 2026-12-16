// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestStaticAdminTokenVerifier(t *testing.T) {
	if got := staticAdminTokenVerifier(""); got != nil {
		t.Fatalf("unset token must disable the verifier (fail-closed), got %T", got)
	}
	verifier := staticAdminTokenVerifier("test-admin-token-56-0123456789abcdef")
	actor, _, err := verifier(context.Background(), "test-admin-token-56-0123456789abcdef")
	if err != nil {
		t.Fatalf("matching token rejected: %v", err)
	}
	if actor.PrincipalID != "svc_admin_token" || actor.CredentialPlane != rbac.CredentialPlaneAdminService {
		t.Fatalf("unexpected service actor: %+v", actor)
	}
	if len(actor.Bindings) != 1 || actor.Bindings[0].ScopeType != rbac.ScopeInstance || actor.Bindings[0].RoleName != rbac.RoleOperator || actor.Bindings[0].OrgID != nil {
		t.Fatalf("service actor must hold exactly one instance OPERATOR binding: %+v", actor.Bindings)
	}
	if _, _, err := verifier(context.Background(), "test-admin-token-57"); err == nil {
		t.Fatalf("wrong token accepted")
	}
	if _, _, err := verifier(context.Background(), ""); err == nil {
		t.Fatalf("empty token accepted")
	}
}

func TestResolvedAdminListenPrecedence(t *testing.T) {
	t.Setenv("TANPOPO_ADMIN_LISTEN_ADDR", "127.0.0.1:18081")
	if got := resolvedAdminListen(serveRuntimeConfig{}); got != "127.0.0.1:18081" {
		t.Fatalf("env fallback = %q want 127.0.0.1:18081", got)
	}
	if got := resolvedAdminListen(serveRuntimeConfig{HasAdminListen: true, AdminListen: "127.0.0.1:18082"}); got != "127.0.0.1:18082" {
		t.Fatalf("flag override = %q want 127.0.0.1:18082", got)
	}
	if got := resolvedAdminListen(serveRuntimeConfig{HasAdminListen: true, AdminListen: "  "}); got != "" {
		t.Fatalf("explicit empty flag must disable split, got %q", got)
	}
}

func serveAdminListenTestEnv(t *testing.T, suffix string) {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), suffix+"-data")
	t.Setenv("TANPOPO_DATA_DIR", dataDir)
	t.Setenv("TANPOPO_PLUGINS_DIR", filepath.Join(dataDir, "plugins"))
	t.Setenv("TANPOPO_DB_PATH", filepath.Join(dataDir, "tanpopo.db"))
	t.Setenv("TANPOPO_LOCK_FILE", filepath.Join(dataDir, "tanpopo.lock"))
	t.Setenv("TANPOPO_BOOTSTRAP_TOKEN_FILE", filepath.Join(dataDir, "bootstrap.token"))
	t.Setenv("TANPOPO_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("TANPOPO_LOG_OUT", "discard")
	t.Setenv("TANPOPO_NODE_ID", "node-adminlisten-"+suffix)
	t.Setenv("TANPOPO_ADMIN_TOKEN", "test-admin-token-56-0123456789abcdef")
	t.Setenv("TANPOPO_MIN_DATAPLANE_NODES", "2")
	t.Setenv("TANPOPO_VAULT_PERSISTENT_KEK", "tanpopo-test-kek-v1")
	t.Setenv("TANPOPO_NODE_HEARTBEAT_INTERVAL", "200ms")
	t.Setenv("TANPOPO_OTLP_ENDPOINT", "")
	t.Setenv("TANPOPO_CORS_ORIGINS", "")
	t.Setenv("TANPOPO_AUTH_HMAC_SECRET", "")
	t.Setenv("TANPOPO_BOOTSTRAP_OWNER_EMAIL", "")
	t.Setenv("TANPOPO_BOOTSTRAP_OWNER_PASSWORD", "")
	t.Setenv("TANPOPO_BOOTSTRAP_NAME", "")
	t.Setenv("TANPOPO_BOOTSTRAP_SLUG", "")
}

func httpPostForAdminListen(t *testing.T, url, bearer, body string) (int, string) {
	t.Helper()
	client := netguard.NewHTTPClient()
	client.Timeout = 10 * time.Second
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build maintenance POST: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func httpGetForAdminListen(t *testing.T, url, bearer string) (int, string) {
	t.Helper()
	client := netguard.NewHTTPClient()
	client.Timeout = 3 * time.Second
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request %s: %v", url, err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestServeAdminListenPlaneIsolation(t *testing.T) {
	serveAdminListenTestEnv(t, "iso")
	// Env path proves doctor parity: TANPOPO_ADMIN_LISTEN_ADDR is the
	// same variable doctor probes (FND-019).
	t.Setenv("TANPOPO_ADMIN_LISTEN_ADDR", "127.0.0.1:0")

	srvCtx, cancelSrv := context.WithCancel(context.Background())
	defer cancelSrv()
	workloadAddrCh := make(chan string, 1)
	adminAddrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveWithConfig(srvCtx, "all", "127.0.0.1:0", serveRuntimeConfig{
			MetricsListen:    "127.0.0.1:0",
			HasMetricsListen: true,
			OnListen: func(mainAddr, _ string) {
				select {
				case workloadAddrCh <- mainAddr:
				default:
				}
			},
			OnAdminListen: func(adminAddr string) {
				select {
				case adminAddrCh <- adminAddr:
				default:
				}
			},
		})
	}()
	var workloadAddr, adminAddr string
	// OnListen fires only after buildRuntimeDetailed finishes, so the
	// deadline guards liveness, not startup latency: under -race on
	// throttled CI runners a healthy startup can exceed 20s (Stage 1
	// ubuntu/macos FAIL at 20.03s on 711836a1 while the non-race run
	// passed in 3.26s; serve never errored, errCh stayed silent).
	// Real startup failures still fail fast via errCh above.
	select {
	case workloadAddr = <-workloadAddrCh:
	case err := <-errCh:
		t.Fatalf("serve failed before workload listen: %v", err)
	case <-time.After(120 * time.Second):
		t.Fatal("workload OnListen never fired")
	}
	select {
	case adminAddr = <-adminAddrCh:
	case err := <-errCh:
		t.Fatalf("serve failed before admin listen: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("admin OnListen never fired in split mode")
	}
	if workloadAddr == adminAddr {
		t.Fatalf("split listeners must differ, both %s", workloadAddr)
	}
	workloadBase := "http://" + workloadAddr
	adminBase := "http://" + adminAddr

	// Workload port: Admin plane + console are bare 404 (zero
	// disclosure); health + data plane stay mounted.
	if code, body := httpGetForAdminListen(t, workloadBase+"/admin/v1/ops/cluster-status", "test-admin-token-56-0123456789abcdef"); code != http.StatusNotFound || !strings.Contains(body, "404 page not found") {
		t.Fatalf("workload admin path code=%d body=%q want bare 404", code, body)
	}
	if code, _ := httpGetForAdminListen(t, workloadBase+"/login", ""); code != http.StatusNotFound {
		t.Fatalf("workload /login code=%d want 404", code)
	}
	if code, _ := httpGetForAdminListen(t, workloadBase+"/", ""); code != http.StatusNotFound {
		t.Fatalf("workload console root code=%d want 404", code)
	}
	if code, _ := httpGetForAdminListen(t, workloadBase+"/healthz", ""); code != http.StatusOK {
		t.Fatalf("workload /healthz code=%d want 200", code)
	}
	if code, _ := httpGetForAdminListen(t, workloadBase+"/v1/models", ""); code == http.StatusNotFound {
		t.Fatalf("workload /v1/models must stay mounted on --listen (got 404)")
	}

	// Admin port: workload unmounted (bare 404); Admin + console +
	// shared liveness mounted; static token verifier wired (FND-012).
	if code, body := httpGetForAdminListen(t, adminBase+"/v1/models", ""); code != http.StatusNotFound || !strings.Contains(body, "404 page not found") {
		t.Fatalf("admin /v1/models code=%d body=%q want bare 404", code, body)
	}
	if code, _ := httpGetForAdminListen(t, adminBase+"/healthz", ""); code != http.StatusOK {
		t.Fatalf("admin /healthz code=%d want 200", code)
	}
	if code, _ := httpGetForAdminListen(t, adminBase+"/login", ""); code != http.StatusOK {
		t.Fatalf("admin /login console code=%d want 200", code)
	}
	if code, body := httpGetForAdminListen(t, adminBase+"/admin/v1/ops/cluster-status", "test-admin-token-56-0123456789abcdef"); code != http.StatusOK || !strings.Contains(body, `"min_dataplane_nodes":2`) {
		t.Fatalf("admin cluster-status code=%d body=%s want 200 with min_dataplane_nodes=2", code, body)
	}
	if code, _ := httpGetForAdminListen(t, adminBase+"/admin/v1/ops/cluster-status", "wrong-token"); code != http.StatusUnauthorized {
		t.Fatalf("wrong service token code=%d want 401 (TokenVerifier wired)", code)
	}
	if code, _ := httpGetForAdminListen(t, adminBase+"/admin/v1/openapi.json", "test-admin-token-56-0123456789abcdef"); code != http.StatusOK {
		t.Fatalf("admin openapi.json code=%d want 200", code)
	}

	// CR Critical: an API-driven maintenance drain must stick across
	// heartbeat ticks (the heartbeat must not clobber the externally
	// set MAINTENANCE_DRAINING back to READY_SERVING), and an API
	// clear must restore READY_SERVING across ticks.
	selfNodeID := "node-adminlisten-iso"
	selfState := func() string {
		_, body := httpGetForAdminListen(t, adminBase+"/admin/v1/ops/cluster-status", "test-admin-token-56-0123456789abcdef")
		var doc struct {
			Nodes []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatalf("decode cluster-status: %v body=%s", err, body)
		}
		for _, n := range doc.Nodes {
			if n.ID == selfNodeID {
				return n.State
			}
		}
		return ""
	}
	if code, body := httpPostForAdminListen(t, adminBase+"/admin/v1/ops/cluster-nodes/"+selfNodeID+"/maintenance", "test-admin-token-56-0123456789abcdef", `{"draining":true,"force_maintenance_outage":true}`); code != http.StatusOK {
		t.Fatalf("forced self drain code=%d body=%s", code, body)
	}
	time.Sleep(900 * time.Millisecond)
	if got := selfState(); got != "MAINTENANCE_DRAINING" {
		t.Fatalf("heartbeat clobbered API drain: self state=%q want MAINTENANCE_DRAINING", got)
	}
	if code, body := httpPostForAdminListen(t, adminBase+"/admin/v1/ops/cluster-nodes/"+selfNodeID+"/maintenance", "test-admin-token-56-0123456789abcdef", `{"draining":false}`); code != http.StatusOK {
		t.Fatalf("clear self drain code=%d body=%s", code, body)
	}
	time.Sleep(900 * time.Millisecond)
	if got := selfState(); got != "READY_SERVING" {
		t.Fatalf("heartbeat did not adopt API clear: self state=%q want READY_SERVING", got)
	}

	cancelSrv()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serve shutdown error: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not shut down after cancel")
	}
}

func TestServeAdminListenBindFailureFailsClosed(t *testing.T) {
	serveAdminListenTestEnv(t, "bindfail")
	// Occupy the admin port so the split bind must fail.
	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy admin port: %v", err)
	}
	defer occupier.Close()
	adminAddr := occupier.Addr().String()

	// Reserve-then-release a workload port to probe post-failure.
	probeListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve workload port: %v", err)
	}
	workloadAddr := probeListener.Addr().String()
	_ = probeListener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveWithConfig(ctx, "all", workloadAddr, serveRuntimeConfig{
			AdminListen:      adminAddr,
			HasAdminListen:   true,
			MetricsListen:    "127.0.0.1:0",
			HasMetricsListen: true,
		})
	}()
	select {
	case serveErr := <-errCh:
		if serveErr == nil {
			t.Fatal("serve with occupied admin port must fail closed, got nil error")
		}
		if !strings.Contains(serveErr.Error(), "listen admin") {
			t.Fatalf("error should name the admin bind failure, got: %v", serveErr)
		}
	case <-time.After(75 * time.Second):
		t.Fatal("serveWithConfig did not fail after admin bind collision")
	}
	// Zero workload packets accepted: nothing listens on --listen.
	// (HTTP probe via the netguard client; a dial refusal surfaces as
	// a transport error, while any live listener would answer.)
	probeClient := netguard.NewHTTPClient()
	probeClient.Timeout = 2 * time.Second
	probeResp, perr := probeClient.Get("http://" + workloadAddr + "/healthz")
	if perr == nil {
		_ = probeResp.Body.Close()
		t.Fatalf("workload port %s answers HTTP after admin bind failure (must fail closed)", workloadAddr)
	}
}

// TestValidateAdminServiceTokenFloor covers the SA Medium-1 startup
// strength floor: a set admin token shorter than the minimum fails
// configuration validation; unset (fail-closed arm) and compliant
// tokens pass.
func TestValidateAdminServiceTokenFloor(t *testing.T) {
	if err := validateAdminServiceToken(""); err != nil {
		t.Fatalf("unset token must validate (fail-closed arm): %v", err)
	}
	if err := validateAdminServiceToken("short-token"); err == nil {
		t.Fatalf("short admin token must fail the strength floor")
	}
	if err := validateAdminServiceToken(strings.Repeat("a", minAdminServiceTokenLen)); err != nil {
		t.Fatalf("floor-length token must validate: %v", err)
	}
}
