// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	adminhttp "github.com/nguywnben/tanpopo/internal/admin/http"
	vkcluster "github.com/nguywnben/tanpopo/internal/cluster/valkey"
	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/extension/builtin"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	lockfilepkg "github.com/nguywnben/tanpopo/internal/extension/lockfile"
	extport "github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/registry"
	"github.com/nguywnben/tanpopo/internal/extension/sidecar"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/bootstrap"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/ingress/a2a"
	"github.com/nguywnben/tanpopo/internal/ingress/batch"
	"github.com/nguywnben/tanpopo/internal/ingress/cache"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	ingresshttp "github.com/nguywnben/tanpopo/internal/ingress/http"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/mcp/approval"
	mcphub "github.com/nguywnben/tanpopo/internal/ingress/mcp/hub"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/ratelimit"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"github.com/nguywnben/tanpopo/internal/security/oauth"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	vaultkms "github.com/nguywnben/tanpopo/internal/security/vault/kms"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
	telemetry "github.com/nguywnben/tanpopo/internal/telemetry/otel"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
	"github.com/nguywnben/tanpopo/internal/telemetry/ttl"
	"github.com/nguywnben/tanpopo/internal/telemetry/warehouse"
	"github.com/nguywnben/tanpopo/internal/webhook"
	"github.com/nguywnben/tanpopo/internal/webui"
)

type serveRuntimeConfig struct {
	OfflineMode      bool
	MultiOrgDisabled bool
	// RevocationFeedPoll enables background marketplace feed polling
	// (TP-IMP-0089/AC-109-01): default boot opens zero outbound feed
	// sockets unless --revocation-feed-poll is set.
	RevocationFeedPoll     bool
	HasOfflineOverride     bool
	HasMultiOrgOverride    bool
	MetricsListen          string
	HasMetricsListen       bool
	MetricsScrapeToken     string
	MetricsScrapeTokenFile string
	AdminListen            string
	HasAdminListen         bool
	OnAdminListen          func(adminAddr string)
	OTLPEndpoint           string
	OTLPAllowPrivateIP     bool
	HasOTLPAllowPrivate    bool
	OTLPAllowedCIDRs       string
	HasOTLPAllowedCIDRs    bool
	OnListen               func(mainAddr, metricsAddr string)
	// TP-IMP-0070/FEAT-036: explicit --drain-timeout / --prestop-wait
	// flag overrides (flag > env > default).
	DrainTimeout    time.Duration
	HasDrainTimeout bool
	PreStopWait     time.Duration
	HasPreStopWait  bool
	// TP-IMP-0093 R6: --storage-engine / --data-dir flag overrides
	// (flag > env > default), defaults identical to env defaults.
	StorageEngine    string
	HasStorageEngine bool
	DataDir          string
	HasDataDir       bool
}

func newServeCommand(loc i18n.Locale) *cobra.Command {
	role := "all"
	listen := envOr("TANPOPO_LISTEN_ADDR", "127.0.0.1:8080")
	adminListen := envOr("TANPOPO_ADMIN_LISTEN_ADDR", "")
	metricsListen := envOr("TANPOPO_METRICS_LISTEN", "127.0.0.1:9090")
	metricsScrapeToken := ""
	metricsScrapeTokenFile := ""
	otlpEndpoint := envOr("TANPOPO_OTLP_ENDPOINT", os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	otlpAllowPrivateIP := parseEnvBool("TANPOPO_OTLP_ALLOW_PRIVATE_IP", false)
	otlpAllowedCIDRs := os.Getenv("TANPOPO_OTLP_ALLOWED_CIDRS")
	offlineFlag := false
	multiOrgFlag := true
	revocationFeedPollFlag := false
	drainTimeoutFlag := ""
	preStopWaitFlag := ""
	storageEngineFlag := envOr("TANPOPO_STORAGE_ENGINE", "")
	dataDirFlag := envOr("TANPOPO_DATA_DIR", "data")
	cmd := &cobra.Command{
		Use:   "serve",
		Short: i18n.T(loc, "cli.serve.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if role != "all" && role != "data-plane" && role != "control-plane" {
				return &testharness.ExitError{Code: testharness.ExitValidation, Message: i18n.T(loc, "cli.serve.err.invalid_role", "role", fmt.Sprintf("%q", role))}
			}
			if _, err := drainTimeoutFromEnv(os.LookupEnv); err != nil {
				return &testharness.ExitError{Code: testharness.ExitValidation, Message: i18n.T(loc, "cli.serve.err.invalid_drain"), Cause: err}
			}
			if _, err := preStopWaitFromEnv(os.LookupEnv); err != nil {
				return &testharness.ExitError{Code: testharness.ExitValidation, Message: i18n.T(loc, "cli.serve.err.invalid_drain"), Cause: err}
			}
			drainTimeoutOverride, hasDrainOverride, err := drainTimeoutFromFlag(drainTimeoutFlag)
			if err != nil {
				return &testharness.ExitError{Code: testharness.ExitValidation, Message: i18n.T(loc, "cli.serve.err.invalid_drain"), Cause: err}
			}
			preStopWaitOverride, hasPreStopOverride, err := preStopWaitFromFlag(preStopWaitFlag)
			if err != nil {
				return &testharness.ExitError{Code: testharness.ExitValidation, Message: i18n.T(loc, "cli.serve.err.invalid_drain"), Cause: err}
			}
			cfg := serveRuntimeConfig{
				OfflineMode:            offlineFlag,
				MultiOrgDisabled:       !multiOrgFlag,
				RevocationFeedPoll:     revocationFeedPollFlag,
				HasOfflineOverride:     cmd.Flags().Changed("offline"),
				HasMultiOrgOverride:    cmd.Flags().Changed("multi-org"),
				MetricsListen:          metricsListen,
				HasMetricsListen:       cmd.Flags().Changed("metrics-listen"),
				MetricsScrapeToken:     metricsScrapeToken,
				MetricsScrapeTokenFile: metricsScrapeTokenFile,
				AdminListen:            adminListen,
				HasAdminListen:         cmd.Flags().Changed("admin-listen"),
				OTLPEndpoint:           otlpEndpoint,
				OTLPAllowPrivateIP:     otlpAllowPrivateIP,
				HasOTLPAllowPrivate:    cmd.Flags().Changed("otlp-allow-private-ip"),
				OTLPAllowedCIDRs:       otlpAllowedCIDRs,
				HasOTLPAllowedCIDRs:    cmd.Flags().Changed("otlp-allowed-cidrs"),
				DrainTimeout:           drainTimeoutOverride,
				HasDrainTimeout:        hasDrainOverride,
				PreStopWait:            preStopWaitOverride,
				HasPreStopWait:         hasPreStopOverride,
				StorageEngine:          storageEngineFlag,
				HasStorageEngine:       cmd.Flags().Changed("storage-engine"),
				DataDir:                dataDirFlag,
				HasDataDir:             cmd.Flags().Changed("data-dir"),
			}
			if err := serveWithConfig(cmd.Context(), role, listen, cfg); err != nil {
				return &testharness.ExitError{Code: testharness.ExitInternal, Message: i18n.T(loc, "cli.serve.err.failed"), Cause: err}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&role, "role", role, i18n.T(loc, "cli.serve.flag.role"))
	cmd.Flags().StringVar(&listen, "listen", listen, i18n.T(loc, "cli.serve.flag.listen"))
	cmd.Flags().StringVar(&adminListen, "admin-listen", adminListen, i18n.T(loc, "cli.serve.flag.admin_listen"))
	cmd.Flags().StringVar(&metricsListen, "metrics-listen", metricsListen, i18n.T(loc, "cli.serve.flag.metrics_listen"))
	cmd.Flags().StringVar(&metricsScrapeToken, "metrics-scrape-token", metricsScrapeToken, i18n.T(loc, "cli.serve.flag.metrics_scrape_token"))
	cmd.Flags().StringVar(&metricsScrapeTokenFile, "metrics-scrape-token-file", metricsScrapeTokenFile, i18n.T(loc, "cli.serve.flag.metrics_scrape_token_file"))
	cmd.Flags().StringVar(&otlpEndpoint, "otlp-endpoint", otlpEndpoint, i18n.T(loc, "cli.serve.flag.otlp_endpoint"))
	cmd.Flags().BoolVar(&otlpAllowPrivateIP, "otlp-allow-private-ip", otlpAllowPrivateIP, i18n.T(loc, "cli.serve.flag.otlp_allow_private_ip"))
	cmd.Flags().StringVar(&otlpAllowedCIDRs, "otlp-allowed-cidrs", otlpAllowedCIDRs, i18n.T(loc, "cli.serve.flag.otlp_allowed_cidrs"))
	cmd.Flags().BoolVar(&offlineFlag, "offline", false, i18n.T(loc, "cli.serve.flag.offline"))
	cmd.Flags().BoolVar(&multiOrgFlag, "multi-org", true, i18n.T(loc, "cli.serve.flag.multi_org"))
	cmd.Flags().BoolVar(&revocationFeedPollFlag, "revocation-feed-poll", false, "Enable background marketplace index/revocation feed polling (default off: zero outbound feed sockets at boot)")
	cmd.Flags().StringVar(&storageEngineFlag, "storage-engine", storageEngineFlag, "Storage engine: sqlite or postgres (overrides TANPOPO_STORAGE_ENGINE)")
	cmd.Flags().StringVar(&dataDirFlag, "data-dir", dataDirFlag, "Runtime data directory (overrides TANPOPO_DATA_DIR)")
	cmd.Flags().StringVar(&drainTimeoutFlag, "drain-timeout", "", "Graceful drain timeout on shutdown, e.g. 120s (overrides TANPOPO_DRAIN_TIMEOUT)")
	cmd.Flags().StringVar(&preStopWaitFlag, "prestop-wait", "", "Readiness-fence grace window before drain on shutdown, e.g. 5s (overrides TANPOPO_PRESTOP_WAIT)")
	return cmd
}

func serve(ctx context.Context, role, listen string) error {
	return serveWithConfig(ctx, role, listen, serveRuntimeConfig{})
}

func serveWithConfig(ctx context.Context, role, listen string, cfg serveRuntimeConfig) (serveErr error) {
	drainTimeout, err := drainTimeoutFromEnv(os.LookupEnv)
	if err != nil {
		return err
	}
	if cfg.HasDrainTimeout {
		if cfg.DrainTimeout < 0 || cfg.DrainTimeout > maxDrainTimeout {
			return fmt.Errorf("--drain-timeout must be between 0s and %s", maxDrainTimeout)
		}
		drainTimeout = cfg.DrainTimeout
	}
	preStopWait, err := preStopWaitFromEnv(os.LookupEnv)
	if err != nil {
		return err
	}
	if cfg.HasPreStopWait {
		if cfg.PreStopWait < 0 || cfg.PreStopWait > maxPreStopWait {
			return fmt.Errorf("--prestop-wait must be between 0s and %s", maxPreStopWait)
		}
		preStopWait = cfg.PreStopWait
	}
	var draining atomic.Bool
	handler, metricsHandler, closeRuntime, err := buildRuntimeDetailed(ctx, role, listen, nil, &draining, cfg)
	if err != nil {
		return err
	}
	defer func() { serveErr = errors.Join(serveErr, closeRuntime()) }()
	// PAND-182: runtime construction (migrations, seeds, one-time catalog
	// builds) allocates a large transient peak that is mostly unreachable
	// once the runtime is built. Return it to the OS here, before any
	// listener serves traffic, so idle RSS reflects the live working set
	// instead of the boot peak. One-time cost only; the heap re-acquires
	// pages on demand under load.
	debug.FreeOSMemory()
	// TP-IMP-0056/FEAT-098: physical --admin-listen isolation. The admin
	// listener binds BEFORE the workload listener serves anything; a
	// bind failure exits non-zero with zero workload packets accepted
	// and never falls back to single-socket Admin exposure (AC-098-03).
	adminListenAddr := resolvedAdminListen(cfg)
	splitPlanes := adminListenAddr != ""
	var adminListener net.Listener
	if splitPlanes {
		adminListener, err = net.Listen("tcp", adminListenAddr)
		if err != nil {
			return fmt.Errorf("listen admin on %s: %w", adminListenAddr, err)
		}
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		if adminListener != nil {
			_ = adminListener.Close()
		}
		return fmt.Errorf("listen on %s: %w", listen, err)
	}
	metricsListen := strings.TrimSpace(cfg.MetricsListen)
	if !cfg.HasMetricsListen {
		metricsListen = envOr("TANPOPO_METRICS_LISTEN", "127.0.0.1:9090")
	}
	var (
		metricsListener net.Listener
		metricsServer   *http.Server
		metricsAddr     string
	)
	if metricsHandler != nil && metricsListen != "" && !strings.EqualFold(metricsListen, "disabled") && !strings.EqualFold(metricsListen, "off") && !strings.EqualFold(metricsListen, "none") && (metricsListen != listen || strings.HasSuffix(metricsListen, ":0")) {
		metricsListener, err = net.Listen("tcp", metricsListen)
		if err != nil {
			_ = listener.Close()
			if adminListener != nil {
				_ = adminListener.Close()
			}
			return fmt.Errorf("listen internal metrics on %s: %w", metricsListen, err)
		}
		metricsAddr = metricsListener.Addr().String()
		metricsMux := http.NewServeMux()
		metricsMux.Handle("/metrics", metricsHandler)
		metricsServer = &http.Server{
			Handler:           metricsMux,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       90 * time.Second,
		}
	}
	mainHandler := handler
	var adminServer *http.Server
	if splitPlanes {
		mainHandler = workloadPlaneGuard(handler)
		adminServer = &http.Server{
			Handler:           adminPlaneGuard(handler),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       90 * time.Second,
		}
	}
	server := &http.Server{
		Handler:           mainHandler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	if cfg.OnListen != nil {
		cfg.OnListen(listener.Addr().String(), metricsAddr)
	}
	if cfg.OnAdminListen != nil && adminListener != nil {
		cfg.OnAdminListen(adminListener.Addr().String())
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	var adminDone chan error
	if adminServer != nil {
		adminDone = make(chan error, 1)
		go func() { adminDone <- adminServer.Serve(adminListener) }()
	}
	if metricsServer != nil {
		go func() {
			if mErr := metricsServer.Serve(metricsListener); mErr != nil && !errors.Is(mErr, http.ErrServerClosed) {
				slog.Warn("internal metrics listener exited", "addr", metricsAddr, "error", mErr)
			}
		}()
	}
	select {
	case <-ctx.Done():
		// Mark /readyz as 503 immediately on shutdown signal while draining in-flight SSE streams (OPS-AC-06).
		draining.Store(true)
		if preStopWait > 0 {
			timer := time.NewTimer(preStopWait)
			<-timer.C
		}
		var shutdownErr error
		// Ordered multi-listener drain (BR-098-02): workload listener
		// completes first, then --admin-listen, then --metrics-listen,
		// each with its own fresh drain budget so the first server
		// cannot starve the rest of the shutdown window.
		// The STOPPED_TOMBSTONED row write happens in runtime cleanup.
		shutdownOne := func(srv *http.Server) {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
			defer cancel()
			if err := srv.Shutdown(shutdownCtx); err != nil {
				_ = srv.Close()
				shutdownErr = errors.Join(shutdownErr, err)
			}
		}
		shutdownOne(server)
		if adminServer != nil {
			shutdownOne(adminServer)
			if aErr := <-adminDone; aErr != nil && !errors.Is(aErr, http.ErrServerClosed) {
				shutdownErr = errors.Join(shutdownErr, aErr)
			}
		}
		if metricsServer != nil {
			shutdownOne(metricsServer)
		}
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return shutdownErr
		}
		return errors.Join(shutdownErr, err)
	case err := <-done:
		if adminServer != nil {
			_ = adminServer.Close()
		}
		if metricsServer != nil {
			_ = metricsServer.Close()
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// resolvedAdminListen applies flag-over-env precedence identically in
// serve and in the cluster heartbeat inventory (doctor parity, FND-019).
func resolvedAdminListen(cfg serveRuntimeConfig) string {
	if cfg.HasAdminListen {
		return strings.TrimSpace(cfg.AdminListen)
	}
	return envOr("TANPOPO_ADMIN_LISTEN_ADDR", "")
}

// isWorkloadPlanePath reports Data Plane / workload mounts. In split
// mode these paths are unmounted (bare 404) on --admin-listen.
func isWorkloadPlanePath(p string) bool {
	if p == "/metrics" || p == "/native" || p == "/mcp" || p == "/v1" || p == "/a2a" {
		return true
	}
	for _, prefix := range []string{"/v1/", "/native/", "/a2a/", "/.well-known/"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// isSharedPlanePath reports liveness mounts served on both planes.
func isSharedPlanePath(p string) bool {
	return p == "/healthz" || p == "/readyz"
}

// workloadPlaneGuard mounts only workload + shared paths on --listen;
// Admin plane paths and the Web Console SPA return bare 404 with zero
// disclosure headers (BR-098-01 zero-disclosure boundary).
func workloadPlaneGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isWorkloadPlanePath(r.URL.Path) || isSharedPlanePath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

// adminPlaneGuard mounts only Plane 4 (Admin API, console, shared
// liveness) on --admin-listen; workload paths return bare 404.
func adminPlaneGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isWorkloadPlanePath(r.URL.Path) && !isSharedPlanePath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

const defaultDrainTimeout = 90 * time.Second
const maxDrainTimeout = 300 * time.Second
const maxPreStopWait = 30 * time.Second

func drainTimeoutFromEnv(lookup func(string) (string, bool)) (time.Duration, error) {
	raw, ok := lookup("TANPOPO_DRAIN_TIMEOUT")
	if !ok || strings.TrimSpace(raw) == "" {
		return defaultDrainTimeout, nil
	}
	timeout, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || timeout < 0 || timeout > maxDrainTimeout {
		return 0, fmt.Errorf("TANPOPO_DRAIN_TIMEOUT must be between 0s and %s", maxDrainTimeout)
	}
	return timeout, nil
}

func preStopWaitFromEnv(lookup func(string) (string, bool)) (time.Duration, error) {
	raw, ok := lookup("TANPOPO_PRESTOP_WAIT")
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	wait, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || wait < 0 || wait > maxPreStopWait {
		return 0, fmt.Errorf("TANPOPO_PRESTOP_WAIT must be between 0s and %s", maxPreStopWait)
	}
	return wait, nil
}

// drainTimeoutFromFlag parses --drain-timeout. Empty means unset
// (env/default resolution applies); set=false reports that case.
func drainTimeoutFromFlag(raw string) (time.Duration, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 || d > maxDrainTimeout {
		return 0, false, fmt.Errorf("--drain-timeout must be between 0s and %s", maxDrainTimeout)
	}
	return d, true, nil
}

// preStopWaitFromFlag parses --prestop-wait with the same bounds as
// TANPOPO_PRESTOP_WAIT.
func preStopWaitFromFlag(raw string) (time.Duration, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 || d > maxPreStopWait {
		return 0, false, fmt.Errorf("--prestop-wait must be between 0s and %s", maxPreStopWait)
	}
	return d, true, nil
}

func buildRuntime(ctx context.Context, role, listen string) (http.Handler, func() error, error) {
	return buildRuntimeWithBeforeSQLiteClose(ctx, role, listen, nil)
}

// buildRuntimeWithBeforeSQLiteClose exposes the last quiescent SQLite state to
// shutdown tests. Production callers use buildRuntime and install no observer.
func buildRuntimeWithBeforeSQLiteClose(ctx context.Context, role, listen string, beforeSQLiteClose func(*sql.DB)) (http.Handler, func() error, error) {
	return buildRuntimeWithConfig(ctx, role, listen, beforeSQLiteClose, nil, serveRuntimeConfig{})
}

type runtimeStore interface {
	port.Store
	RawDB() *sql.DB
}

func buildRuntimeInternal(ctx context.Context, role, listen string, beforeSQLiteClose func(*sql.DB), draining *atomic.Bool) (http.Handler, func() error, error) {
	return buildRuntimeWithConfig(ctx, role, listen, beforeSQLiteClose, draining, serveRuntimeConfig{})
}

func buildRuntimeWithConfig(ctx context.Context, role, listen string, beforeSQLiteClose func(*sql.DB), draining *atomic.Bool, runtimeCfg serveRuntimeConfig) (http.Handler, func() error, error) {
	handler, _, closeRuntime, err := buildRuntimeDetailed(ctx, role, listen, beforeSQLiteClose, draining, runtimeCfg)
	return handler, closeRuntime, err
}

func buildRuntimeDetailed(ctx context.Context, role, listen string, beforeSQLiteClose func(*sql.DB), draining *atomic.Bool, runtimeCfg serveRuntimeConfig) (http.Handler, http.Handler, func() error, error) {
	if role != "all" && role != "data-plane" && role != "control-plane" {
		return nil, nil, nil, fmt.Errorf("invalid service role %q", role)
	}
	dataDir := envOr("TANPOPO_DATA_DIR", "data")
	if runtimeCfg.HasDataDir {
		dataDir = runtimeCfg.DataDir
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, nil, nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return nil, nil, nil, fmt.Errorf("secure data directory: %w", err)
	}
	pluginsDir := envOr("TANPOPO_PLUGINS_DIR", filepath.Join(dataDir, "plugins"))
	if err := os.MkdirAll(pluginsDir, 0o700); err != nil {
		return nil, nil, nil, fmt.Errorf("create plugins directory: %w", err)
	}
	pgDSN := strings.TrimSpace(os.Getenv("TANPOPO_PG_DSN"))
	storageEngine := strings.ToLower(strings.TrimSpace(os.Getenv("TANPOPO_STORAGE_ENGINE")))
	if runtimeCfg.HasStorageEngine {
		storageEngine = strings.ToLower(strings.TrimSpace(runtimeCfg.StorageEngine))
	}
	switch storageEngine {
	case "", "sqlite", "postgres":
	default:
		return nil, nil, nil, fmt.Errorf("unsupported TANPOPO_STORAGE_ENGINE %q: expected sqlite or postgres", storageEngine)
	}
	var (
		store         runtimeStore
		isPostgres    bool
		dialect       = port.DialectSQLite
		sqliteDBPath  string
		postShredHook func(context.Context) error
	)
	if storageEngine == "postgres" || (storageEngine == "" && pgDSN != "") {
		if pgDSN == "" {
			return nil, nil, nil, errors.New("TANPOPO_PG_DSN is required when TANPOPO_STORAGE_ENGINE=postgres")
		}
		pgStore, openErr := postgres.Open(ctx, postgres.Options{DSN: pgDSN})
		if openErr != nil {
			return nil, nil, nil, fmt.Errorf("open PostgreSQL store: %w", openErr)
		}
		store = pgStore
		isPostgres = true
		dialect = port.DialectPostgres
		postShredHook = pgStore.Ping
	} else {
		sqliteDBPath = envOr("TANPOPO_DB_PATH", filepath.Join(dataDir, "tanpopo.db"))
		sqliteStore, openErr := sqlite.Open(ctx, sqlite.Config{DBPath: sqliteDBPath})
		if openErr != nil {
			return nil, nil, nil, fmt.Errorf("open local SQLite store: %w", openErr)
		}
		store = sqliteStore
		postShredHook = sqliteStore.CheckpointWAL
	}
	closeStore := func() { _ = store.Close() }
	db := store.RawDB()
	auditLog, err := audit.NewLogger(audit.LoggerConfig{DB: db})
	if err != nil {
		closeStore()
		return nil, nil, nil, fmt.Errorf("initialize audit logger: %w", err)
	}
	if sinkSetter, ok := store.(interface{ SetAuditSink(port.AuditSink) error }); ok {
		if setErr := sinkSetter.SetAuditSink(auditLog); setErr != nil {
			closeStore()
			return nil, nil, nil, fmt.Errorf("wire audit sink to store: %w", setErr)
		}
	}
	var ledgerService *ledger.Service
	activeKEKID := envOr("TANPOPO_MASTER_KEY_ID", "kek_v1")
	// TP-IMP-0052 (BR-059-02): boot the multi-key ring — active primary
	// from static material/file or a KMS/Vault URI, plus every previous
	// <kek_id>=<material_or_uri> decryption-only key. Fail-closed: any
	// malformed or unavailable ring entry aborts boot before serving.
	kek, err := vaultkms.NewMasterKEKRing(activeKEKID, os.LookupEnv)
	if err != nil {
		closeStore()
		return nil, nil, nil, fmt.Errorf("load Master KEK ring: %w", err)
	}
	closeKeys := func() { kek.Close() }
	vaultStore, err := vault.NewStore(vault.Config{DB: db, KEK: kek, PostShredHook: postShredHook})
	if err != nil {
		closeKeys()
		closeStore()
		return nil, nil, nil, fmt.Errorf("initialize vault: %w", err)
	}
	// TP-IMP-0052 witness readiness (opt-in Mode A): TANPOPO_WITNESS_DIR
	// enables the file journal + tip-anchor verifier in the /readyz chain
	// (ADR-CAND-27 six invariants + crash-window replay). Unset keeps the
	// legacy readiness chain untouched. The applied watermark for the Go
	// journal lives beside the journal; per-kind replay effects (SQL
	// staging/finalize) are owned by FEAT-074 — here replay advances the
	// watermark idempotently after full journal verification.
	// Witness pairing (CR optional hardening): journal directory and
	// signing seed must be configured together — a half-configured posture
	// would either verify a journal nobody can append to or retire KEKs
	// silently unwitnessed. Fail boot closed on exactly-one configuration.
	witnessDirSet := strings.TrimSpace(os.Getenv("TANPOPO_WITNESS_DIR")) != ""
	witnessSeedSet := strings.TrimSpace(os.Getenv("TANPOPO_WITNESS_SIGNING_SEED")) != ""
	if witnessDirSet != witnessSeedSet {
		closeKeys()
		closeStore()
		return nil, nil, nil, fmt.Errorf("witness pairing: TANPOPO_WITNESS_DIR and TANPOPO_WITNESS_SIGNING_SEED must be set together (both or neither)")
	}
	var witnessVerifier *tombstone.Verifier
	if witnessDir := strings.TrimSpace(os.Getenv("TANPOPO_WITNESS_DIR")); witnessDir != "" {
		genesisKeys, gerr := tombstone.ParseGenesisPubkeys(os.Getenv("TANPOPO_WITNESS_GENESIS_PUBKEYS"))
		if gerr != nil {
			closeKeys()
			closeStore()
			return nil, nil, nil, fmt.Errorf("parse witness genesis pubkeys: %w", gerr)
		}
		appliedPath := filepath.Join(witnessDir, "witness-applied.json")
		witnessVerifier = &tombstone.Verifier{
			Journal:     tombstone.NewFileJournal(witnessDir),
			Anchor:      tombstone.NewFileAnchor(filepath.Join(witnessDir, "witness-tip-anchor.json")),
			InstanceID:  envOr("TANPOPO_WITNESS_INSTANCE_ID", "standalone"),
			GenesisKeys: genesisKeys,
			AppliedSeq: func(context.Context) (int64, error) {
				return readWitnessAppliedSeq(appliedPath)
			},
			Replay: func(ctx context.Context, e tombstone.Entry) error {
				current, rerr := readWitnessAppliedSeq(appliedPath)
				if rerr != nil {
					return rerr
				}
				if e.Seq != current+1 {
					return fmt.Errorf("witness replay out of order: applied %d, entry seq %d", current, e.Seq)
				}
				slog.Info("replaying witness journal entry", "seq", e.Seq, "kind", e.Kind)
				return writeWitnessAppliedSeq(appliedPath, e.Seq)
			},
		}
	}
	// TP-IMP-0052: bootstrap vault_kek_registry rows for the loaded ring
	// (fail-soft at boot: handlers re-sync idempotently and retire/promote
	// fail closed without rows, so a transient registry write error must
	// not brick an otherwise serving node).
	if err := vaultStore.SyncLoadedKEKRegistry(ctx); err != nil {
		slog.Error("vault kek registry boot sync failed; lifecycle handlers will retry", "error", err)
	}
	// Optional witness signing identity for MASTER_KEK_RETIRED journal
	// publication: TANPOPO_WITNESS_SIGNING_SEED (32-byte ed25519 seed,
	// hex64/base64) + TANPOPO_WITNESS_KEY_ID (default wit_v1). Malformed
	// seed material fails boot closed; unset disables publication.
	var witnessSigner *tombstone.Signer
	if rawSeed := strings.TrimSpace(os.Getenv("TANPOPO_WITNESS_SIGNING_SEED")); rawSeed != "" {
		seed, serr := vault.ParseMasterKeyString(rawSeed)
		if serr != nil {
			closeKeys()
			closeStore()
			return nil, nil, nil, fmt.Errorf("parse TANPOPO_WITNESS_SIGNING_SEED: %w", serr)
		}
		witnessSigner = &tombstone.Signer{
			KeyID:      envOr("TANPOPO_WITNESS_KEY_ID", "wit_v1"),
			PrivateKey: ed25519.NewKeyFromSeed(seed),
		}
		clear(seed)
	}
	// SA-03: dedicated WIF signing key derived from the witness seed via
	// HKDF domain separation — one seed, two cryptographically separate
	// signing keys (witness journal vs wst_tp_* JWTs), rotatable
	// independently of purpose. Production wiring never signs WIF tokens
	// with the raw witness key.
	var wifSigningKey ed25519.PrivateKey
	if witnessSigner != nil {
		wifSeed, derr := hkdf.Key(sha256.New, witnessSigner.PrivateKey.Seed(), nil, "tanpopo-wif-signing-v1", ed25519.SeedSize)
		if derr != nil {
			closeKeys()
			closeStore()
			return nil, nil, nil, fmt.Errorf("derive WIF signing key: %w", derr)
		}
		wifSigningKey = ed25519.NewKeyFromSeed(wifSeed)
		clear(wifSeed)
	}
	builtinCatalog, err := builtin.NewCatalog()
	if err != nil {
		closeKeys()
		closeStore()
		return nil, nil, nil, fmt.Errorf("initialize built-in official catalog: %w", err)
	}
	releaseRootPubs, err := builtin.LoadReleaseRootPublicKeys(os.LookupEnv, dataDir)
	if err != nil {
		closeKeys()
		closeStore()
		return nil, nil, nil, fmt.Errorf("load extension release root public keys: %w", err)
	}
	if err := builtinCatalog.LoadOperatorReleaseSignatures(os.LookupEnv, dataDir); err != nil {
		closeKeys()
		closeStore()
		return nil, nil, nil, fmt.Errorf("load extension release signatures: %w", err)
	}
	trustedKeyring := trust.TrustedKeyring{RootPublicKeys: releaseRootPubs}
	var builtinSigner builtin.SignerFunc
	snaps, err := snapshot.NewManager(ctx, snapshot.ManagerConfig{DB: db, Keyring: trustedKeyring})
	if err != nil {
		closeKeys()
		closeStore()
		return nil, nil, nil, fmt.Errorf("initialize configuration snapshot: %w", err)
	}

	var (
		vkClient       *vkcluster.Client
		vkRateLimiter  ratelimit.RateLimiterPort
		vkBudgetCoord  *vkcluster.BudgetCoordinator
		clusterSync    *snapshot.ClusterSync
		clusterDone    chan struct{}
		budgetLoopDone chan struct{}
	)
	if rawValkeyAddrs := strings.TrimSpace(os.Getenv("TANPOPO_VALKEY_ADDRS")); rawValkeyAddrs != "" {
		requireTLS := strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_VALKEY_REQUIRE_TLS")), "1") ||
			strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_VALKEY_REQUIRE_TLS")), "true")
		vkClient, err = vkcluster.Dial(vkcluster.Config{
			Addrs:      strings.Split(rawValkeyAddrs, ","),
			Username:   strings.TrimSpace(os.Getenv("TANPOPO_VALKEY_USERNAME")),
			Password:   os.Getenv("TANPOPO_VALKEY_PASSWORD"),
			RequireTLS: requireTLS,
		})
		if err != nil {
			vaultStore.Close()
			closeKeys()
			closeStore()
			return nil, nil, nil, fmt.Errorf("dial Valkey Cluster: %w", err)
		}
		replicas := int64(1)
		if rawReps := strings.TrimSpace(os.Getenv("TANPOPO_VALKEY_REPLICAS")); rawReps != "" {
			if parsed, perr := strconv.ParseInt(rawReps, 10, 64); perr == nil && parsed > 0 {
				replicas = parsed
			}
		}
		vkRateLimiter, err = vkcluster.NewRateLimiter(vkcluster.RateLimiterConfig{
			Client:                vkClient,
			EstimatedReplicaCount: replicas,
		})
		if err != nil {
			vkClient.Close()
			vaultStore.Close()
			closeKeys()
			closeStore()
			return nil, nil, nil, fmt.Errorf("initialize Valkey rate limiter: %w", err)
		}
	}

	// Decouple background runtimeCtx from listen ctx so SIGTERM drains active SSE streams cleanly
	// while /readyz immediately returns 503 via draining.Store(true).
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	watcherDone := make(chan struct{})
	var webhookDone chan struct{}
	var vkeyReaperDone chan struct{}
	var closeWebhookDispatcher func() error
	var webhookDispatcher *webhook.Dispatcher
	var approvalMaintenanceDone chan struct{}
	var marketplaceDone <-chan struct{}
	var clusterNodesDone chan struct{}
	var bgStops []func()
	nodeID := resolveRuntimeNodeID()
	// TP-IMP-0070/FEAT-032: cluster-coordinated SM-04 breaker shared by
	// Data Plane (acquire/record) and Admin (trip/reset/status). The
	// shared Valkey store is wired only when a Valkey client exists;
	// otherwise the node-local RAM breaker is the sole authority.
	var breakerStore breaker.SharedBreakerStore
	if vkClient != nil {
		breakerStore = vkcluster.NewBreakerStore(vkClient)
	}
	// Stall-probe worker is opt-in (BR-032-03 default-off).
	stallProbeEnabled := strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_STALL_PROBE_ENABLED")), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_STALL_PROBE_ENABLED")), "true")
	stallProbeInterval := 30 * time.Second
	if rawStall := strings.TrimSpace(os.Getenv("TANPOPO_STALL_PROBE_INTERVAL")); rawStall != "" {
		parsedStall, serr := time.ParseDuration(rawStall)
		if serr != nil || parsedStall <= 0 {
			vaultStore.Close()
			closeKeys()
			closeStore()
			cancelRuntime()
			return nil, nil, nil, fmt.Errorf("invalid TANPOPO_STALL_PROBE_INTERVAL %q: must be a positive duration", rawStall)
		}
		stallProbeInterval = parsedStall
	}
	localBreaker := breaker.New(breaker.Config{Now: func() time.Time { return time.Now().UTC() }, StallProbeEnabled: stallProbeEnabled, StallProbeInterval: stallProbeInterval})
	clusterBreaker := breaker.NewClusterCircuitBreaker(breaker.ClusterConfig{Local: localBreaker, Store: breakerStore, NodeID: nodeID})
	// Retry-storm budget (BR-032-02) is env-gated: unset keeps legacy
	// unbounded retries; set N>0 caps retries at N per minute cluster-wide.
	var retryBudget breaker.RetryBudget
	if rawRB := strings.TrimSpace(os.Getenv("TANPOPO_RETRY_BUDGET_MAX_PER_WINDOW")); rawRB != "" {
		parsedRB, perr := strconv.ParseInt(rawRB, 10, 64)
		if perr != nil || parsedRB <= 0 {
			vaultStore.Close()
			closeKeys()
			closeStore()
			cancelRuntime()
			return nil, nil, nil, fmt.Errorf("invalid TANPOPO_RETRY_BUDGET_MAX_PER_WINDOW %q: must be an integer > 0", rawRB)
		}
		reps := int64(1)
		if rawReps := strings.TrimSpace(os.Getenv("TANPOPO_VALKEY_REPLICAS")); rawReps != "" {
			if parsedReps, rerr := strconv.ParseInt(rawReps, 10, 64); rerr == nil && parsedReps > 0 {
				reps = parsedReps
			}
		}
		retryBudget = vkcluster.NewRetryBudget(vkClient, parsedRB, time.Minute, reps)
	}
	if isPostgres || vkClient != nil {
		var pubsubBus snapshot.PubSubBus
		if vkClient != nil {
			pubsubBus = vkClient
		}
		disableValkeySub := strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_DISABLE_VALKEY_PUBSUB")), "1") ||
			strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_DISABLE_VALKEY_PUBSUB")), "true")
		clusterSync, err = snapshot.NewClusterSync(snapshot.ClusterSyncConfig{
			Manager:             snaps,
			DB:                  db,
			PGListenDSN:         pgDSN,
			Bus:                 pubsubBus,
			DisableValkeyPubSub: disableValkeySub,
		})
		if err != nil {
			if vkClient != nil {
				vkClient.Close()
			}
			vaultStore.Close()
			closeKeys()
			closeStore()
			cancelRuntime()
			return nil, nil, nil, fmt.Errorf("initialize cluster snapshot sync: %w", err)
		}
		clusterDone = make(chan struct{})
		go func() {
			defer close(clusterDone)
			clusterSync.Start(runtimeCtx)
		}()
	} else {
		go func() {
			defer close(watcherDone)
			snaps.StartWatcher(runtimeCtx, time.Second)
		}()
	}
	if clusterSync != nil {
		close(watcherDone)
	}
	publishChangeFn := func(pubCtx context.Context, ev snapshot.ChangeEvent) {
		if clusterSync != nil {
			_ = clusterSync.PublishChange(pubCtx, ev)
		}
	}
	var closeDataServer func() error
	var stagingStoreHandle *staging.Store
	var stopStagingCleaner func()
	var dataServerReady func(context.Context) error
	var telemetryPipeline *telemetry.Pipeline
	var cleanupOnce sync.Once
	var shutdownErr error
	cleanup := func() error {
		cleanupOnce.Do(func() {
			lastActiveDBStage := ""
			lastActiveDBConnections := 0
			recordActiveDBConnections := func(stage string) {
				if inUse := db.Stats().InUse; inUse > 0 {
					lastActiveDBStage = stage
					lastActiveDBConnections = inUse
				}
			}
			recordActiveDBConnections("shutdown start")
			if stopStagingCleaner != nil {
				stopStagingCleaner()
			}
			if stagingStoreHandle != nil {
				shutdownErr = errors.Join(shutdownErr, stagingStoreHandle.Close())
			}
			if closeDataServer != nil {
				shutdownErr = errors.Join(shutdownErr, closeDataServer())
				recordActiveDBConnections("after data server close")
			}
			if telemetryPipeline != nil {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				shutdownErr = errors.Join(shutdownErr, telemetryPipeline.Shutdown(shutdownCtx))
				cancel()
				recordActiveDBConnections("after telemetry shutdown")
			}
			if webhookDispatcher != nil {
				webhookDispatcher.StopClaiming()
			}
			cancelRuntime()
			for _, stop := range bgStops {
				stop()
			}
			if webhookDone != nil {
				<-webhookDone
			}
			if closeWebhookDispatcher != nil {
				shutdownErr = errors.Join(shutdownErr, closeWebhookDispatcher())
			}
			if approvalMaintenanceDone != nil {
				<-approvalMaintenanceDone
			}
			if vkeyReaperDone != nil {
				<-vkeyReaperDone
			}
			if budgetLoopDone != nil {
				<-budgetLoopDone
			}
			if clusterDone != nil {
				<-clusterDone
			}
			if clusterNodesDone != nil {
				<-clusterNodesDone
				// TP-IMP-0056/FND-014: graceful exit tombstones the row
				// (LC-21 MAINTENANCE_DRAINING -> STOPPED_TOMBSTONED);
				// the row is retained for truthful topology history
				// and is never deleted on shutdown.
				delCtx, delCancel := context.WithTimeout(context.Background(), 2*time.Second)
				_, _ = db.ExecContext(delCtx, port.Rebind(dialect, `UPDATE cluster_nodes SET state = 'STOPPED_TOMBSTONED', active_streams = 0, stopped_at_ms = ? WHERE node_id = ?`), time.Now().UTC().UnixMilli(), nodeID)
				delCancel()
			}
			<-watcherDone
			recordActiveDBConnections("after snapshot watcher shutdown")
			if marketplaceDone != nil {
				<-marketplaceDone
				recordActiveDBConnections("after marketplace watcher shutdown")
			}
			if vkClient != nil {
				vkClient.Close()
			}
			vaultStore.Close()
			closeKeys()
			recordActiveDBConnections("before storage close")
			if beforeSQLiteClose != nil {
				beforeSQLiteClose(db)
			}
			if err := store.Close(); err != nil {
				if lastActiveDBStage != "" {
					shutdownErr = errors.Join(shutdownErr, fmt.Errorf("storage: last observed %d active connection(s) at %s", lastActiveDBConnections, lastActiveDBStage))
				}
				shutdownErr = errors.Join(shutdownErr, err)
			}
		})
		return shutdownErr
	}
	packKeys, perr := catalog.ParsePackPublicKeysJSON(os.Getenv("TANPOPO_TPMPACK_PUBLIC_KEYS_JSON"))
	if perr != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize .tpmpack verification keys: %w", perr)
	}
	catalogRepo, err := catalog.NewRepository(catalog.Config{DB: db, Snapshots: snaps, Keyring: trustedKeyring, Audit: auditLog, PackPublicKeys: packKeys})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize provider catalog: %w", err)
	}
	redirectURI := strings.TrimSpace(os.Getenv("TANPOPO_OAUTH_REDIRECT_URI"))
	allowHermeticHTTP := strings.TrimSpace(os.Getenv("TANPOPO_TEST_HERMETIC")) == "1"
	if redirectURI == "" && allowHermeticHTTP {
		host, port, splitErr := net.SplitHostPort(listen)
		if splitErr == nil {
			host = strings.Trim(host, "[]")
			ip := net.ParseIP(host)
			if host == "localhost" || (ip != nil && ip.IsLoopback()) {
				redirectURI = "http://" + net.JoinHostPort(host, port) + "/admin/v1/oauth/callback"
			}
		}
	}
	brokerUnsealCap := vault.MintUnsealCapabilityForBroker()
	webhookDispatcher, err = webhook.New(webhook.Config{
		DB: db, Postgres: isPostgres, Resolver: egress.NewStdHostResolver(),
		Unseal: func(ctx context.Context, orgID, credentialID string) ([]byte, func(), error) {
			secret, unsealErr := vaultStore.UnsealWithCapability(ctx, brokerUnsealCap, orgID, credentialID)
			if unsealErr != nil {
				return nil, nil, unsealErr
			}
			if secret.SecretKind != vault.SecretKindWebhookHMAC {
				secret.Zeroize()
				return nil, nil, errors.New("webhook signing credential has an invalid kind")
			}
			return secret.Plaintext, secret.Zeroize, nil
		},
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize webhook dispatcher: %w", err)
	}
	closeWebhookDispatcher = webhookDispatcher.Close
	killSwitch, err := killswitch.NewRegistry(ctx, killswitch.RegistryConfig{
		DB: db, Audit: auditLog, Streams: killswitch.NewStreamRegistry(),
		// TP-IMP-0053/FND-008: immediate post-commit Valkey emergency
		// broadcast; nil without Valkey (DB-epoch fallback still severs).
		EmergencyBroadcast: func(pubCtx context.Context, ev killswitch.EmergencyEvent) error {
			if vkClient == nil {
				return nil
			}
			bg, cancel := context.WithTimeout(context.WithoutCancel(pubCtx), 2*time.Second)
			defer cancel()
			return vkcluster.PublishEmergency(bg, vkClient, vkcluster.EmergencyMessage{
				Action: ev.Action, KillSwitchID: ev.KillSwitchID, Level: string(ev.Level),
				TargetID: ev.TargetID, OrgID: ev.OrgID, TriggeredAtMs: ev.TriggeredAtMs,
			})
		},
		RecordWebhookTx: func(ctx context.Context, tx *sql.Tx, orgID, projectID, eventKey, eventType string, payload []byte) error {
			if orgID == "" {
				var body struct {
					TargetID string `json:"target_id"`
				}
				if err := json.Unmarshal(payload, &body); err != nil || body.TargetID == "" {
					return fmt.Errorf("resolve extension kill-switch target")
				}
				return recordExtensionWebhookOutbox(ctx, tx, dialect, webhookDispatcher, body.TargetID, "kill_switch:"+eventKey, eventType, payload)
			}
			return webhookDispatcher.RecordPriorityEventTx(ctx, tx, webhook.Event{
				ID: webhook.StableEventID("kill_switch:" + eventKey), OrgID: orgID,
				ProjectID: projectID, Type: eventType, Payload: payload,
			})
		},
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize kill switches: %w", err)
	}
	snaps.RegisterKillSwitchSync(killSwitch.RefreshFromDB)
	// TP-IMP-0053/FND-008: peer pods sever streams on Valkey emergency
	// broadcast without waiting for the DB poll; refresh is idempotent
	// and the DB-epoch fallback covers missed broadcasts.
	if vkClient != nil && !parseEnvBool("TANPOPO_DISABLE_VALKEY_PUBSUB", false) {
		go func() {
			_ = vkcluster.SubscribeEmergency(runtimeCtx, vkClient, func(vkcluster.EmergencyMessage) {
				refreshCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = killSwitch.RefreshFromDB(refreshCtx)
				snaps.Notify()
			})
		}()
	}
	ledgerService, err = ledger.NewService(ledger.Config{
		DB: db, Audit: auditLog,
		AlertOutbox: func(ctx context.Context, tx *sql.Tx, ev ledger.AlertEvent) error {
			var scopeType, scopeID string
			var projectID string
			if err := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT scope_type,scope_id FROM budget_ledgers WHERE org_id=? AND id=?`), ev.OrgID, ev.LedgerID).Scan(&scopeType, &scopeID); err != nil {
				return err
			}
			switch scopeType {
			case "PROJECT":
				projectID = scopeID
			case "ENV":
				if err := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT project_id FROM environments WHERE org_id=? AND id=?`), ev.OrgID, scopeID).Scan(&projectID); err != nil {
					return err
				}
			case "VIRTUAL_KEY":
				if err := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT project_id FROM virtual_keys WHERE org_id=? AND id=?`), ev.OrgID, scopeID).Scan(&projectID); err != nil {
					return err
				}
			}
			payload, marshalErr := json.Marshal(map[string]any{
				"code": ev.Code, "ledger_id": ev.LedgerID, "scope_type": ev.ScopeType,
				"scope_id": ev.ScopeID, "threshold_pct": ev.ThresholdPct,
				"utilization_pct": ev.UtilizationPct, "request_id": ev.RequestID,
				"occurred_at_ms": ev.OccurredAtMs,
			})
			if marshalErr != nil {
				return marshalErr
			}
			if scopeType != "ORG" && projectID == "" {
				return fmt.Errorf("resolve project for budget alert scope %s", scopeType)
			}
			return webhookDispatcher.RecordEventTx(ctx, tx, webhook.Event{ID: webhook.StableEventID("budget:" + ev.LedgerID + ":" + ev.Code), OrgID: ev.OrgID, ProjectID: projectID, Type: "budget.threshold", Payload: payload})
		},
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize usage ledger: %w", err)
	}
	if vkClient != nil && (role == "all" || role == "data-plane") {
		vkBudgetCoord, err = vkcluster.NewBudgetCoordinator(vkcluster.BudgetCoordinatorConfig{
			Client: vkClient,
			DB:     db,
			Ledger: ledgerService,
			NodeID: nodeID,
		})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize Valkey budget coordinator: %w", err)
		}
		budgetLoopDone = make(chan struct{})
		go func() {
			defer close(budgetLoopDone)
			vkBudgetCoord.StartCheckpointLoop(runtimeCtx)
		}()
	}
	webhookDone = make(chan struct{})
	go func() {
		defer close(webhookDone)
		_ = webhookDispatcher.Run(runtimeCtx)
	}()
	var oauthService *oauth.Service
	if redirectURI != "" {
		oauthService, err = oauth.NewService(oauth.ServiceConfig{DB: db, Vault: vaultStore, UnsealCapability: brokerUnsealCap, Audit: auditLog, HostResolver: egress.NewStdHostResolver(), RedirectURI: redirectURI, AllowLoopbackHTTP: allowHermeticHTTP})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize OAuth coordinator: %w", err)
		}
	}
	lockfile := envOr("TANPOPO_LOCK_FILE", filepath.Join(dataDir, "tanpopo.lock"))
	installerService, err := installer.NewLifecycleService(installer.ServiceConfig{
		DB: db, Audit: auditLog, AuditEntryPoint: "admin_api", PluginsDir: pluginsDir, LockfilePath: lockfile,
		Keyring: trustedKeyring,
		RecordQuarantineEventTx: func(ctx context.Context, tx *sql.Tx, installationID, packageID, state string) error {
			payload, err := json.Marshal(map[string]any{"installation_id": installationID, "package_id": packageID, "state": state})
			if err != nil {
				return err
			}
			eventKey := fmt.Sprintf("extension.quarantined:%s:%d", installationID, time.Now().UnixNano())
			return recordExtensionWebhookOutbox(ctx, tx, dialect, webhookDispatcher, installationID, eventKey, "extension.quarantined", payload)
		},
		SyncAdaptersTx: catalogRepo.SyncExtensionProviderAdaptersTx,
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize extension installer: %w", err)
	}
	if _, recErr := catalogRepo.ReconcileMissingProviderAdapters(runtimeCtx); recErr != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("reconcile provider adapters: %w", recErr)
	}
	registryStore, err := registry.NewSQLStore(db, time.Now)
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize marketplace registry store: %w", err)
	}
	// TP-IMP-0089/AC-109-01: background feed polling stays OFF unless
	// --revocation-feed-poll was passed (explicit manual syncs and the
	// offline bundle courier are unaffected).
	marketplaceDone = startMarketplaceRuntime(runtimeCtx, registryStore, installerService, snaps, auditLog, runtimeCfg.RevocationFeedPoll)
	brokerResolver := planeBrokerResolver{provider: catalogRepo, mcp: mcphub.BrokerResolver{DB: db}, a2a: a2a.BrokerResolver{DB: db}}
	blindBroker, err := broker.NewBlindBroker(broker.Config{
		Resolver: brokerResolver, PolicyResolver: brokerResolver, Vault: vaultStore,
		UnsealCap: brokerUnsealCap, Audit: auditLog, OAuthTokens: oauthService,
		// TP-IMP-0061 M-2/N-2: keyless federation for WORKLOAD_IDENTITY
		// connections. The ambient JWT file comes from the operator env
		// (TANPOPO_WIF_AMBIENT_TOKEN_FILE, falling back to
		// AWS_WEB_IDENTITY_TOKEN_FILE) and is read through the broker's
		// guarded reader confined by TANPOPO_WIF_TOKEN_ROOTS. With no token
		// file configured, WI dispatch fails closed as not-configured —
		// stored secrets are never substituted.
		AmbientTokenFilePath:       envOr("TANPOPO_WIF_AMBIENT_TOKEN_FILE", strings.TrimSpace(os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE"))),
		WorkloadIdentityTokenRoots: splitCSVEnv("TANPOPO_WIF_TOKEN_ROOTS"),
		EntraTokenEndpoint:         strings.TrimSpace(os.Getenv("TANPOPO_ENTRA_TOKEN_ENDPOINT")),
		// TP-IMP-0053/ARCH-004: pooled transports fence on snapshot epoch.
		EpochProvider: func() int64 {
			if cur := snaps.Current(); cur != nil {
				return cur.Epoch
			}
			return 0
		},
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize credential broker: %w", err)
	}
	a2aEnabled := strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_A2A_ENABLED")), "true")
	sidecarEnabled := strings.EqualFold(strings.TrimSpace(os.Getenv("TANPOPO_RUNTIME_SIDECAR_ENABLED")), "true")
	sidecarSocketDir := strings.TrimSpace(os.Getenv("TANPOPO_SIDECAR_SOCKET_DIR"))
	var sidecarFactory func(context.Context, *snapshot.ProviderAdapterView, installer.PermissionSet) (extport.ProviderRuntime, io.Closer, error)
	if sidecarEnabled {
		sidecarCA, caErr := sidecar.NewEphemeralCA(sidecar.DefaultCACertTTL, nil)
		if caErr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize sidecar ephemeral CA: %w", caErr)
		}
		sidecarClientCert, certErr := sidecar.NewRotatingCertSource(sidecarCA, "spiffe://"+sidecar.SPIFFETenantDomain+"/core/gateway", false, sidecar.DefaultLeafCertTTL)
		if certErr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize sidecar client certificate: %w", certErr)
		}
		sidecarFactory = newProductionSidecarFactory(sidecarSocketDir, sidecarCA, sidecarClientCert, auditLog)
	}
	mux := http.NewServeMux()
	var traceFanout telemetry.TraceFanout
	if vkClient != nil {
		traceFanout = telemetry.NewValkeyTraceFanout(vkClient)
	}
	if traceFanout == nil {
		traceFanout = telemetry.NewLocalTraceFanout()
	}
	telemetryCfg, cfgErr := buildTelemetryPipelineConfig(runtimeCfg, version, db, vaultStore, traceFanout)
	if cfgErr != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize telemetry pipeline config: %w", cfgErr)
	}
	telemetryPipeline, err = telemetry.NewPipeline(telemetryCfg)
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("initialize telemetry pipeline: %w", err)
	}
	if _, tokenFile := resolveMetricsScrapeSource(runtimeCfg.MetricsScrapeToken, runtimeCfg.MetricsScrapeTokenFile, os.Getenv("TANPOPO_METRICS_SCRAPE_TOKEN"), os.Getenv("TANPOPO_METRICS_SCRAPE_TOKEN_FILE")); tokenFile != "" {
		reloader := telemetry.NewScrapeTokenFileReloader(telemetryPipeline.Metrics, tokenFile)
		if err := reloader.LoadInitial(); err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("load metrics scrape token file: %w", err)
		}
		telemetryPipeline.Metrics.SetScrapeTokenReloader(reloader)
	}
	mux.Handle("/metrics", telemetryPipeline.Metrics)
	var a2aCoordinator *a2a.TaskCoordinator
	var mcpHandler http.Handler
	if role == "all" || role == "data-plane" {
		mcpServer, serverErr := mcphub.NewServer(mcphub.Config{
			DB: db, Snapshots: snaps, Broker: blindBroker, KillSwitch: killSwitch, Audit: auditLog,
			Upstream: &mcphub.BrokerClient{Broker: blindBroker},
			RecordApprovalPendingTx: func(ctx context.Context, tx *sql.Tx, requestID string, binding approval.Binding) error {
				payload, marshalErr := json.Marshal(map[string]string{"approval_request_id": requestID})
				if marshalErr != nil {
					return marshalErr
				}
				return webhookDispatcher.RecordEventTx(ctx, tx, webhook.Event{ID: webhook.StableEventID("mcp.approval.pending:" + requestID), OrgID: binding.OrgID, ProjectID: binding.ProjectID,
					Type: "mcp.approval.pending", Payload: payload})
			},
		})
		if serverErr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize MCP Governance Hub: %w", serverErr)
		}
		mcpHandler = mcpServer
		approvalMaintenanceDone = make(chan struct{})
		go func() {
			defer close(approvalMaintenanceDone)
			mcpServer.RunApprovalMaintenance(runtimeCtx)
		}()
		mux.Handle("/mcp", mcpServer)

		var a2aErr error
		a2aCoordinator, a2aErr = a2a.NewTaskCoordinator(a2a.CoordinatorConfig{
			Enabled:    a2aEnabled,
			DB:         db,
			Snapshots:  snaps,
			Broker:     blindBroker,
			Ledger:     ledgerService,
			Audit:      auditLog,
			KillSwitch: killSwitch,
		})
		if a2aErr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize A2A Task Coordinator: %w", a2aErr)
		}
		a2aHandler := a2aCoordinator.Handler()
		if role != "data-plane" {
			consoleHandler := webui.Handler()
			mux.HandleFunc("/a2a/", func(w http.ResponseWriter, r *http.Request) {
				cleanPath := path.Clean("/" + r.URL.Path)
				if cleanPath == "/a2a/agents" && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
					strings.TrimSpace(r.Header.Get("Authorization")) == "" &&
					strings.TrimSpace(r.Header.Get("X-Tanpopo-Virtual-Key")) == "" &&
					strings.TrimSpace(r.Header.Get("x-api-key")) == "" &&
					strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") {
					consoleHandler.ServeHTTP(w, r)
					return
				}
				a2aHandler.ServeHTTP(w, r)
			})
		} else {
			mux.Handle("/a2a/", a2aHandler)
		}
		mux.Handle("/.well-known/agent.json", a2aHandler)
	}
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		checkCtx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		isDraining := draining != nil && draining.Load()
		if isDraining || ctx.Err() != nil || store.Ping(checkCtx) != nil || vaultStore.CheckServingReady(checkCtx) != nil || (witnessVerifier != nil && witnessVerifier.CheckServingReady(checkCtx) != nil) || snaps.CheckServingReady() != nil || (clusterSync != nil && clusterSync.CheckServingReady() != nil) || (dataServerReady != nil && dataServerReady(checkCtx) != nil) {
			status := "not_ready"
			if isDraining {
				// Stage-1 drain fence (LC-21/RR-020): readiness flips to
				// draining immediately while the workload listener
				// stays open through the preStop wait.
				status = "draining"
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	})
	var dataServer *ingresshttp.Server
	if role == "all" || role == "data-plane" {
		responseCache, err := cache.NewExactCache(cache.Config{DB: db, Vault: vaultStore})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize response cache: %w", err)
		}
		var maxNodeStreams int64
		if rawMax := strings.TrimSpace(os.Getenv("TANPOPO_MAX_CONCURRENT_STREAMS")); rawMax != "" {
			parsedMax, parseErr := strconv.ParseInt(rawMax, 10, 64)
			if parseErr != nil || parsedMax < 0 {
				cleanup()
				return nil, nil, nil, fmt.Errorf("invalid TANPOPO_MAX_CONCURRENT_STREAMS %q", rawMax)
			}
			maxNodeStreams = parsedMax
		}
		// TP-IMP-0060: data-plane request path enforces the stored ABAC
		// scope chain (cached loader over the policy store) and live-
		// verifies wst_tp_* workload tokens against their trust policy.
		// ABAC enforcement is constructed unconditionally (store needs
		// only DB + audit): enforcement must never silently downgrade
		// when the witness signer is absent. Construction failure fails
		// startup closed. The WST live verifier additionally needs the
		// dedicated signing key; without it, ingress admits vk_tp_* only
		// and denies every wst_tp_* credential at admission.
		abacStore, serr := policyengine.NewStore(policyengine.StoreConfig{DB: db, Audit: auditLog})
		if serr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize ABAC policy store: %w", serr)
		}
		ingressPolicyEval := policyengine.NewEvaluatorWithABAC(policyengine.CachedABACLoader(abacStore, 0))
		var wstVerifier func(ctx context.Context, raw string) (*wif.WSTIdentity, error)
		if len(wifSigningKey) == ed25519.PrivateKeySize {
			wifVerifierSvc, werr := wif.NewService(wif.Config{DB: db, SigningKey: wifSigningKey, Audit: auditLog})
			if werr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize WIF verifier: %w", werr)
			}
			wstVerifier = wifVerifierSvc.VerifyWST
		}
		conversationStore, cerr := conversation.NewStore(conversation.Config{DB: db, Sealer: vaultStore})
		if cerr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize conversation store: %w", cerr)
		}
		// TP-IMP-0081 (Tech Lead ruling refinement 2 as amended):
		// encrypted staging store + files/batch handlers at this
		// existing construction site. Staging root is
		// TANPOPO_STAGING_DIR or dataDir/staging (0700, pluginsDir
		// pattern) so DB-referenced fil_ chunks survive restart.
		// Construction failure fails startup closed. No upstream
		// batch dispatcher is wired (no provider Batch client exists
		// in-tree): jobs remain QUEUED and settlement is exercised by
		// tests with fakes — recorded residual, no fake success.
		stagingDir := stagedDataDir(dataDir)
		if err := os.MkdirAll(stagingDir, 0o700); err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize staging dir: %w", err)
		}
		stagingStore, serr := staging.NewStore(staging.Config{
			DB: db, RootDir: stagingDir, Audit: auditLog,
			Wrapper: files.VaultDEKWrapper{Vault: vaultStore},
		})
		if serr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize staging store: %w", serr)
		}
		stagingStoreHandle = stagingStore
		stagedPricer, serr := batch.NewSnapshotPricer(snaps, catalogRepo)
		if serr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize batch pricer: %w", serr)
		}
		batchSvc, serr := batch.NewService(batch.Service{
			DB: db, Ledger: ledgerService, Staging: stagingStore,
			Pricer: stagedPricer, Scanner: files.GuardrailTextScanner{},
			Audit: auditLog,
		})
		if serr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize batch service: %w", serr)
		}
		// Reference fence (CR R8): staging expiry/deletion refuses
		// files a non-terminal batch still pins as input.
		stagingStore.SetReferenceChecker(batchSvc)
		stagedGuard := idempotency.NewGuard(idempotency.Config{DB: db})
		stagedFilesAuth := ingresshttp.NewStagedFilesAuthenticator()
		stagedBatchAuth := ingresshttp.NewStagedBatchAuthenticator()
		stagedFilesHandler, serr := files.NewHandler(files.Handler{
			Store: stagingStore, Auth: stagedFilesAuth, Guard: stagedGuard,
		})
		if serr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize staged files handler: %w", serr)
		}
		stagedBatchHandler, serr := batch.NewHandler(batch.Handler{
			Svc: batchSvc, Auth: stagedBatchAuth, Guard: stagedGuard,
		})
		if serr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize batch handler: %w", serr)
		}
		// TP-IMP-0082 realtime (Tech Lead ruling
		// 01a2b252-d452-7455-abdf-5300ad6328e2 item 3, bounded to
		// this existing construction site): wired only when
		// handshake HMAC keying is configured (key material is
		// domain-separated from login keying by the realtime
		// package's context string). The governed upstream dialer
		// and direct token broker stay unwired until a provider
		// realtime client exists in-tree: governed upgrades and
		// direct mints then fail closed (503), never direct-dial.
		var stagedRealtimeHandler *realtime.Handler
		if realtimeHMACKey := loginHMACKeyFromEnv(); len(realtimeHMACKey) >= 16 {
			realtimePricer, rerr := realtime.NewSnapshotPricer(snaps, catalogRepo)
			if rerr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize realtime pricer: %w", rerr)
			}
			realtimeSvc, rerr := realtime.NewService(realtime.Service{
				DB: db, Ledger: ledgerService, Pricer: realtimePricer,
				Caps:    manifestRealtimeCapabilities{snaps: snaps},
				Policy:  failClosedRealtimePolicy{},
				HMACKey: realtimeHMACKey,
			})
			if rerr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize realtime service: %w", rerr)
			}
			// LockedModel/Instructions/Tools stay unset while the
			// upstream dialer is unwired (DEV-0082-A): the pump's
			// locked-mutation gate must be derived from route
			// policy before any dialer ships, never inherited open.
			stagedRealtimeHandler, rerr = realtime.NewHandler(realtime.Handler{
				Svc:     realtimeSvc,
				Auth:    realtimeBatchAuthAdapter{inner: stagedBatchAuth},
				Scanner: files.GuardrailTextScanner{},
			})
			if rerr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize realtime handler: %w", rerr)
			}
		}
		// TP-IMP-0083 media/OCR (Tech Lead ruling requested on
		// PAND-121, bounded to this existing construction site):
		// wired alongside the staged files/batch surface. The
		// provider media upstream stays unwired until a provider
		// media client exists in-tree (DEV-0083-A): sync dispatch
		// fails closed 503 pre-escrow and async video jobs persist
		// pre-render, never fake success. Trust classification
		// stays fail-closed (DEV-0083-D) until a snapshot trust
		// source lands: STT/OCR to external endpoints block
		// pre-dispatch with zero outbound bytes.
		mediaPricer, merr := media.NewSnapshotPricer(snaps, catalogRepo)
		if merr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize media pricer: %w", merr)
		}
		mediaSvc, merr := media.NewService(media.Service{
			DB: db, Ledger: ledgerService, Staging: stagingStore,
			Pricer:   mediaPricer,
			Scanner:  files.GuardrailTextScanner{},
			Redactor: media.SpanRedactor{},
			Trust:    failClosedMediaTrust{},
		})
		if merr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize media service: %w", merr)
		}
		stagedMediaAuth := ingresshttp.NewMediaAuthenticator()
		stagedMediaHandler, merr := media.NewHandler(media.Handler{
			Svc: mediaSvc, Auth: stagedMediaAuth, Guard: stagedGuard,
			Staging: stagingStore,
			Scanner: stagedMediaScannerAdapter{inner: stagedFilesHandler},
		})
		if merr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize media handler: %w", merr)
		}
		stopStagingCleaner = stagingStore.StartCleaner(runtimeCtx, time.Minute, nil)
		// TP-IMP-0077 (Tech Lead ruling 01a2ad85 item 3, bounded to
		// this existing construction site): provision SSRF-guarded
		// detector clients for enabled HTTP guardrail connectors
		// from stored endpoint config. Unprovisionable connectors
		// remain fail-closed at the ingress pipeline.
		guardrail.DefaultRegistry.ProvisionHTTPConnectors(func(cfg guardrail.ConnectorConfig) (guardrail.HTTPDoer, error) {
			endpoint, perr := url.Parse(cfg.Endpoint)
			if perr != nil || endpoint.Host == "" {
				return nil, fmt.Errorf("guardrail connector %s: invalid endpoint", cfg.ID)
			}
			return egress.NewGuardedHTTPClient(egress.ClientConfig{
				Policy:                   egress.Policy{AllowedHosts: []string{endpoint.Hostname()}, RequireTLS: endpoint.Scheme == "https"},
				Timeout:                  20 * time.Second,
				MaxRedirects:             -1,
				DenyCrossOriginRedirects: true,
				Resolver:                 egress.NewStdHostResolver(),
			})
		})
		dataServer, err = ingresshttp.NewServer(ingresshttp.ServerConfig{
			Snapshots: snaps, Broker: blindBroker, KillSwitch: killSwitch, PluginsDir: pluginsDir, Audit: auditLog, IdempotencyDB: db, ConversationStore: conversationStore,
			FilesHandler: stagedFilesHandler, BatchHandler: stagedBatchHandler, RealtimeHandler: stagedRealtimeHandler, MediaHandler: stagedMediaHandler,
			PolicyEvaluator: ingressPolicyEval, WSTVerifier: wstVerifier,
			ExtensionQuarantine:      installerService.QuarantineInstallation,
			RateLimiter:              vkRateLimiter,
			ClusterBreaker:           clusterBreaker,
			RetryBudget:              retryBudget,
			BudgetLedger:             ledgerService,
			Telemetry:                telemetryPipeline,
			ResponseCache:            responseCache,
			MaxNodeConcurrentStreams: maxNodeStreams,
			SidecarEnabled:           sidecarEnabled,
			SidecarSocketDir:         sidecarSocketDir,
			SidecarRuntimeFactory:    sidecarFactory,
		})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize Data Plane: %w", err)
		}
		stagedFilesAuth.Bind(dataServer)
		stagedBatchAuth.Bind(dataServer)
		stagedMediaAuth.Bind(dataServer)
		closeDataServer = func() error {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return dataServer.Close(shutdownCtx)
		}
		dataServerReady = dataServer.CheckServingReady
		mux.Handle("/v1/", dataServer)
		mux.Handle("/native", dataServer)
		mux.Handle("/native/", dataServer)
	}
	if telemetryPipeline != nil && telemetryPipeline.Metrics != nil {
		snapSource := "db_poll"
		if clusterSync != nil {
			if vkClient != nil && !parseEnvBool("TANPOPO_DISABLE_VALKEY_PUBSUB", false) {
				snapSource = "valkey_pubsub"
			} else if isPostgres {
				snapSource = "pg_notify"
			}
		}
		egress.OnSSRFRejection = func(stage string) {
			telemetryPipeline.Metrics.RecordEgressSSRFRejection(stage)
			telemetryPipeline.Metrics.RecordEgressSSRFBlocked(stage)
		}
		telemetryPipeline.Metrics.SetConfigSnapshotAgeProvider(func() (string, time.Duration, bool) {
			age, ok := snaps.SnapshotAge()
			return snapSource, age, ok
		})
	}
	if role == "all" || role == "control-plane" {
		bootstrapManager, err := bootstrap.NewManager(bootstrap.ManagerConfig{
			DB: db, TokenPath: envOr("TANPOPO_BOOTSTRAP_TOKEN_FILE", filepath.Join(dataDir, "bootstrap.token")), AuditSink: auditLog,
		})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize bootstrap service: %w", err)
		}
		if _, err := bootstrapManager.EnsureToken(ctx); err != nil && !errors.Is(err, bootstrap.ErrBootstrapAlreadyCompleted) {
			cleanup()
			return nil, nil, nil, fmt.Errorf("ensure bootstrap token: %w", err)
		}
		// TP-IMP-0059 keying: login-directory HMAC / MFA sealing key from a
		// 0600 file (preferred) or direct env; witness journal mirrors
		// CREDENTIAL_REVOKED revocations when the witness pairing is set.
		loginHMACKey := loginHMACKeyFromEnv()
		if len(loginHMACKey) == 0 {
			// Production profiles can fail closed instead of running with
			// the MFA gate silently disabled.
			if required, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("TANPOPO_REQUIRE_LOGIN_HMAC_KEY"))); required {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize auth service: TANPOPO_REQUIRE_LOGIN_HMAC_KEY is set but no login HMAC key is configured (set TANPOPO_LOGIN_HMAC_KEY_FILE)")
			}
			slog.Warn("login directory/MFA keying disabled: set TANPOPO_LOGIN_HMAC_KEY_FILE (>= 32 bytes) to enable O(1) login + MFA")
		}
		var witnessJournal *tombstone.FileJournal
		if witnessDir := strings.TrimSpace(os.Getenv("TANPOPO_WITNESS_DIR")); witnessDir != "" {
			witnessJournal = tombstone.NewFileJournal(witnessDir)
		}
		authService, err := auth.NewLocalService(auth.ServiceConfig{
			DB: db, AuditSink: auditLog, AllowedOrigins: allowedOrigins(listen),
			LoginHMACKey: loginHMACKey, WitnessJournal: witnessJournal, WitnessSigner: witnessSigner,
		})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize local authentication: %w", err)
		}
		vkeys, err := vkey.NewService(vkey.ServiceConfig{
			DB: db, Snapshots: snaps, AuditSink: auditLog, OnChange: publishChangeFn,
			WitnessJournal: witnessJournal, WitnessSigner: witnessSigner,
		})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize virtual keys: %w", err)
		}
		vkeyReapInterval := 1 * time.Second
		if rawInterval := strings.TrimSpace(os.Getenv("TANPOPO_VKEY_ROTATION_REAP_INTERVAL")); rawInterval != "" {
			if parsedInterval, pErr := time.ParseDuration(rawInterval); pErr == nil && parsedInterval > 0 {
				vkeyReapInterval = parsedInterval
			}
		}
		vkeyReaperDone = make(chan struct{})
		go func() {
			defer close(vkeyReaperDone)
			ticker := time.NewTicker(vkeyReapInterval)
			defer ticker.Stop()
			for {
				select {
				case <-runtimeCtx.Done():
					return
				case <-ticker.C:
					if _, rErr := vkeys.FinalizeExpiredRotations(runtimeCtx); rErr != nil && !errors.Is(rErr, context.Canceled) {
						slog.Warn("virtual key expired rotation sweep failed", "error", rErr)
					}
					if _, rErr := vkeys.ReapExpiredKeys(runtimeCtx, ""); rErr != nil && !errors.Is(rErr, context.Canceled) {
						slog.Warn("virtual key expiry reap failed", "error", rErr)
					}
				}
			}
		}()
		var providerRuntimeFactory func(context.Context, string, string) (extport.ProviderRuntime, func(), error)
		if dataServer != nil {
			providerRuntimeFactory = dataServer.AcquireProviderRuntime
		}
		offlineMode := parseEnvBool("TANPOPO_OFFLINE_MODE", false)
		if runtimeCfg.HasOfflineOverride {
			offlineMode = runtimeCfg.OfflineMode
		}
		multiOrgDisabled := false
		if rawMulti := strings.TrimSpace(os.Getenv("TANPOPO_MULTI_ORG_ENABLED")); rawMulti != "" {
			multiOrgDisabled = !parseEnvBool("TANPOPO_MULTI_ORG_ENABLED", true)
		}
		if runtimeCfg.HasMultiOrgOverride {
			multiOrgDisabled = runtimeCfg.MultiOrgDisabled
		}
		archiveRoot := strings.TrimSpace(os.Getenv(installer.LocalMarketplaceArchiveRootEnv))
		if archiveRoot == "" && offlineMode {
			airgapPackages := filepath.Join(dataDir, "airgap", "packages")
			if fi, statErr := os.Stat(airgapPackages); statErr == nil && fi.IsDir() {
				archiveRoot = airgapPackages
			}
		}
		builtinPackages := builtinCatalog.Packages()
		marketplaceCatalog := make([]adminhttp.MarketplaceCatalogEntry, 0, len(builtinPackages))
		for _, pkg := range builtinPackages {
			prov := builtinCatalog.EvaluateProvenance(pkg, releaseRootPubs)
			marketplaceCatalog = append(marketplaceCatalog, adminhttp.MarketplaceCatalogEntry{
				PackageID:             pkg.PackageID,
				CanonicalName:         pkg.DisplayName,
				Version:               pkg.Version,
				ExecutionTier:         pkg.ExecutionTier,
				OriginTrustTier:       prov.OriginTrustTier,
				SignatureVerified:     prov.SignatureVerified,
				EnterpriseSigned:      false,
				SigningKeyFingerprint: prov.SigningKeyFingerprint,
				SourceURI:             pkg.SourceURI,
				ExpectedSHA256:        pkg.ArchiveSHA256,
				Summary:               pkg.Summary,
				Capabilities:          pkg.Capabilities,
			})
		}
		configFileEnv := strings.TrimSpace(os.Getenv("TANPOPO_CONFIG"))
		if configFileEnv == "" {
			configFileEnv = strings.TrimSpace(os.Getenv("TANPOPO_CONFIG_FILE"))
		}
		configPath := configFileEnv
		if configPath == "" {
			configPath = filepath.Join(dataDir, "tanpopo.yaml")
		}
		if !isPostgres {
			if configFileEnv == "" {
				if _, lerr := os.Lstat(configPath); os.IsNotExist(lerr) {
					if f, oerr := os.OpenFile(configPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); oerr == nil {
						_, _ = f.WriteString("{}\n")
						_ = f.Close()
					}
				}
			}
			if strings.TrimSpace(os.Getenv("TANPOPO_LOCK_FILE")) == "" {
				if _, lerr := os.Lstat(lockfile); os.IsNotExist(lerr) {
					_ = lockfilepkg.WriteAtomic(lockfile, lockfilepkg.NewEmpty(time.Now().UTC()))
				}
			}
		}
		var valkeyPinger func(context.Context) error
		if vkClient != nil {
			valkeyPinger = vkClient.Ping
		}
		if err := validateAdminServiceToken(os.Getenv("TANPOPO_ADMIN_TOKEN")); err != nil {
			cleanup()
			return nil, nil, nil, err
		}
		minDataPlaneNodes := 1
		if rawMinDP := strings.TrimSpace(os.Getenv("TANPOPO_MIN_DATAPLANE_NODES")); rawMinDP != "" {
			parsedMinDP, perr := strconv.Atoi(rawMinDP)
			if perr != nil || parsedMinDP < 1 {
				cleanup()
				return nil, nil, nil, fmt.Errorf("invalid TANPOPO_MIN_DATAPLANE_NODES %q: must be an integer >= 1", rawMinDP)
			}
			minDataPlaneNodes = parsedMinDP
		}
		// TP-IMP-0076 (FEAT-050/051/052): wired ttl.Cleaner, seal-gated
		// audit partition lifecycle (PostgreSQL), and async warehouse
		// offload. Unset warehouse env keeps offload disabled; invalid
		// retention/sampling env fails boot closed.
		traceRetentionDays := ttl.DefaultTraceRetentionDays
		if rawDays := strings.TrimSpace(os.Getenv("TANPOPO_TRACE_RETENTION_DAYS")); rawDays != "" {
			parsedDays, perr := strconv.Atoi(rawDays)
			if perr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("invalid TANPOPO_TRACE_RETENTION_DAYS %q: must be an integer", rawDays)
			}
			traceRetentionDays = parsedDays
		}
		telemetryCleaner, cerr := ttl.NewCleaner(ttl.Config{
			DB: db, TraceRetentionDays: traceRetentionDays,
			OnError: func(err error) { slog.Warn("telemetry TTL purge failed", "error", err) },
		})
		if cerr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize telemetry TTL cleaner: %w", cerr)
		}
		bgStops = append(bgStops, telemetryCleaner.Start(runtimeCtx))
		var retentionLifecycle *ttl.PartitionLifecycle
		if isPostgres {
			if provider, ok := store.(interface {
				Partitions() *postgres.PartitionManager
			}); ok && provider.Partitions() != nil {
				var sealSigner ttl.SealSigner
				if sp, ok := any(kek).(interface {
					SignDomainEd25519(domain string, message []byte) (string, []byte, error)
				}); ok {
					sealSigner = func(payload []byte) (string, string, error) {
						keyID, sig, serr := sp.SignDomainEd25519("audit-partition-seal", payload)
						if serr != nil {
							return "", "", serr
						}
						return keyID, base64.StdEncoding.EncodeToString(sig), nil
					}
				}
				auditDays := ttl.DefaultAuditRetentionDays
				if rawAudit := strings.TrimSpace(os.Getenv("TANPOPO_AUDIT_RETENTION_DAYS")); rawAudit != "" {
					parsedAudit, perr := strconv.Atoi(rawAudit)
					if perr != nil {
						cleanup()
						return nil, nil, nil, fmt.Errorf("invalid TANPOPO_AUDIT_RETENTION_DAYS %q: must be an integer", rawAudit)
					}
					auditDays = parsedAudit
				}
				lc, lerr := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{
					DB: db, Partitions: provider.Partitions(), Signer: sealSigner,
					AuditRetentionDays: auditDays,
					OnError:            func(err error) { slog.Warn("audit partition lifecycle failed", "error", err) },
				})
				if lerr != nil {
					cleanup()
					return nil, nil, nil, fmt.Errorf("initialize audit partition lifecycle: %w", lerr)
				}
				retentionLifecycle = lc
				bgStops = append(bgStops, lc.Start(runtimeCtx))
			}
		}
		var warehouseStatsFn func() warehouse.Stats
		var warehouseSamplingApplyFn func(cfg warehouse.SamplingConfig)
		// SA M4: sampling policy is validated at boot even when no
		// warehouse endpoint is configured — EU high-risk sampled mode
		// without an archive sink fails closed instead of silently
		// running with no offload. A configured endpoint IS the
		// unsampled archive sink (100% metadata offload path).
		whEndpoint := strings.TrimSpace(os.Getenv("TANPOPO_WAREHOUSE_ENDPOINT"))
		whBps := 10000
		if rawBps := strings.TrimSpace(os.Getenv("TANPOPO_TELEMETRY_SAMPLE_RATE_BPS")); rawBps != "" {
			parsedBps, perr := strconv.Atoi(rawBps)
			if perr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("invalid TANPOPO_TELEMETRY_SAMPLE_RATE_BPS %q: must be an integer", rawBps)
			}
			whBps = parsedBps
		}
		whSampling := warehouse.SamplingConfig{
			HealthySampleRateBps:  whBps,
			ArchiveSinkConfigured: whEndpoint != "",
			EUAIACTHighRiskMode:   parseEnvBool("TANPOPO_EU_AI_ACT_HIGH_RISK", false),
		}
		if verr := warehouse.ValidateSamplingConfig(whSampling); verr != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("invalid warehouse sampling config: %w", verr)
		}
		if whEndpoint != "" {
			whKind := warehouse.SinkKind(strings.TrimSpace(os.Getenv("TANPOPO_WAREHOUSE_KIND")))
			if whKind == "" {
				whKind = warehouse.SinkClickHouse
			}
			whSink, serr := warehouse.NewHTTPSink(runtimeCtx, warehouse.SinkConfig{
				Kind: whKind, Endpoint: whEndpoint,
				AllowPrivateIP: parseEnvBool("TANPOPO_WAREHOUSE_ALLOW_PRIVATE_IP", false),
				AllowedCIDRs:   parseEnvCSV("TANPOPO_WAREHOUSE_ALLOWED_CIDRS"),
				SplunkToken:    strings.TrimSpace(os.Getenv("TANPOPO_SPLUNK_HEC_TOKEN")),
				S3AccessKey:    strings.TrimSpace(os.Getenv("TANPOPO_S3_ACCESS_KEY")),
				S3SecretKey:    strings.TrimSpace(os.Getenv("TANPOPO_S3_SECRET_KEY")),
				S3Region:       strings.TrimSpace(os.Getenv("TANPOPO_S3_REGION")),
				S3KeyPrefix:    strings.TrimSpace(os.Getenv("TANPOPO_WAREHOUSE_S3_PREFIX")),
			})
			if serr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize warehouse sink: %w", serr)
			}
			whDispatcher, derr := warehouse.NewDispatcher(warehouse.DispatcherConfig{
				Sink: whSink, Sample: whSampling,
				OnError: func(err error) { slog.Warn("warehouse offload batch failed", "error", err) },
			})
			if derr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize warehouse dispatcher: %w", derr)
			}
			whPoller, perr := warehouse.NewPoller(warehouse.PollerConfig{
				DB: db, Dispatcher: whDispatcher,
				OnError: func(err error) { slog.Warn("warehouse poll failed", "error", err) },
			})
			if perr != nil {
				cleanup()
				return nil, nil, nil, fmt.Errorf("initialize warehouse poller: %w", perr)
			}
			warehouseSamplingApplyFn = func(cfg warehouse.SamplingConfig) {
				if err := whDispatcher.SetSamplingConfig(cfg); err != nil {
					slog.Warn("admin warehouse sampling apply rejected", "error", err)
				}
			}
			whDispatcher.Start(runtimeCtx)
			whStopPoller := whPoller.Start(runtimeCtx)
			warehouseStatsFn = whDispatcher.Stats
			bgStops = append(bgStops, func() {
				whStopPoller()
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer stopCancel()
				_ = whDispatcher.Stop(stopCtx)
			})
		}
		adminServer, err := adminhttp.NewServer(adminhttp.ServerConfig{
			Store: store, DB: db, Bootstrap: bootstrapManager, Auth: authService, VKeys: vkeys, Ledgers: ledgerService,
			Vault: vaultStore, Witness: witnessVerifier, WitnessSigner: witnessSigner, WIFSigningKey: wifSigningKey, Snapshots: snaps, KillSwitch: killSwitch, Catalog: catalogRepo,
			Installer: installerService, MarketplaceCatalog: marketplaceCatalog,
			LockfilePath: lockfile, ConfigPath: configPath,
			ArchiveResolver: newRuntimeArchiveResolverWithBuiltins(archiveRoot, offlineMode, registryStore, vaultOCIRegistryCredentialResolver{db: db, vault: vaultStore, cap: brokerUnsealCap}, vaultGitCredentialResolver{db: db, vault: vaultStore, cap: brokerUnsealCap}, builtinCatalog, builtinSigner),
			WebhookEnqueue: func(ctx context.Context, orgID, projectID, eventType string, payload json.RawMessage) error {
				_, enqueueErr := webhookDispatcher.Enqueue(ctx, webhook.Event{OrgID: orgID, ProjectID: projectID, Type: eventType, Payload: payload})
				return enqueueErr
			},
			OnConfigChange: publishChangeFn,
			OnExtensionUnquarantined: func(installationID string) {
				if dataServer != nil {
					dataServer.FaultGuard().Reset(installationID)
				}
			},
			Broker: blindBroker, OAuth: oauthService, A2ACoordinator: a2aCoordinator, ProviderRuntimeFactory: providerRuntimeFactory, Audit: auditLog, Breaker: clusterBreaker,
			OfflineMode: offlineMode, MultiOrgDisabled: multiOrgDisabled,
			TrustedProxyCIDRs: parseEnvCSV("TANPOPO_TRUSTED_PROXY_CIDRS"),
			WebAuthnRPID:      strings.TrimSpace(os.Getenv("TANPOPO_WEBAUTHN_RP_ID")),
			WebAuthnOrigins:   parseEnvCSV("TANPOPO_WEBAUTHN_ORIGINS"),
			Version:           version,
			// TP-IMP-0056/FND-012: wire the static Admin service token
			// verifier so remote CLI (TANPOPO_ADMIN_TOKEN) bearer calls
			// authenticate against a real server; unset fails closed.
			TokenVerifier:          composedAdminTokenVerifier(strings.TrimSpace(os.Getenv("TANPOPO_ADMIN_TOKEN")), authService),
			MinDataPlaneNodes:      minDataPlaneNodes,
			ValkeyPinger:           valkeyPinger,
			TraceFanout:            traceFanout,
			RetentionLifecycle:     retentionLifecycle,
			WarehouseStats:         warehouseStatsFn,
			WarehouseSamplingApply: warehouseSamplingApplyFn,
			DataPlaneHandler:       dataPlaneHandlerForRole(role, dataServer, mcpHandler),
		})
		if err != nil {
			cleanup()
			return nil, nil, nil, fmt.Errorf("initialize Admin API: %w", err)
		}
		if recErr := adminServer.ResumePendingOrgDeletions(ctx); recErr != nil {
			fmt.Fprintf(os.Stderr, "tanpopo: warning: pending organization erasure recovery incomplete: %v\n", recErr)
		}
		mux.Handle("/admin/v1/", withTelemetryRequestLogger(adminServer, telemetryPipeline, "admin_api", "admin_request"))
		// TP-IMP-0060: RFC 8693 STS exchange is workload-facing (CI/k8s
		// runners hold no admin session) but serviced by the admin plane
		// federation intercept; exact-pattern mount beats the /v1/ data
		// plane subtree. SCIM 2.0 (/scim/v2/*) likewise mounts on the
		// admin handler via its own prefix.
		mux.Handle("/v1/sts/token", withTelemetryRequestLogger(adminServer, telemetryPipeline, "admin_api", "admin_request"))
		mux.Handle("/scim/v2/", withTelemetryRequestLogger(adminServer, telemetryPipeline, "admin_api", "admin_request"))
		mux.Handle("/", webui.Handler())
	}
	clusterNodesDone = startClusterNodeHeartbeat(runtimeCtx, db, dialect, nodeID, role, listen, isPostgres, sqliteDBPath, snaps, clusterSync, vaultStore, dataServerReady, resolvedAdminListen(runtimeCfg), vkClient, auditLog, draining, func() int64 {
		if telemetryPipeline == nil || telemetryPipeline.Ring == nil {
			return 0
		}
		_, _, dropped := telemetryPipeline.Ring.BufferStats()
		return dropped
	})
	var metricsHandler http.Handler
	if telemetryPipeline != nil && telemetryPipeline.Metrics != nil {
		metricsHandler = telemetryPipeline.Metrics
	}
	return mux, metricsHandler, cleanup, nil
}

func recordExtensionWebhookOutbox(ctx context.Context, tx *sql.Tx, dialect port.Dialect, dispatcher *webhook.Dispatcher, installationID, eventKey, eventType string, payload []byte) error {
	if dialect == port.DialectPostgres {
		orgIDs, err := port.ListOrgIDsTx(ctx, tx, dialect)
		if err != nil {
			return err
		}
		var matchedOrgs []string
		for _, orgID := range orgIDs {
			if err := port.SetOrgRLSTx(ctx, tx, dialect, orgID); err != nil {
				return err
			}
			var matched int
			qerr := tx.QueryRowContext(ctx, port.Rebind(dialect, `
				SELECT 1
				WHERE EXISTS (
					SELECT 1 FROM org_extension_policies
					WHERE org_id = ? AND package_id = (SELECT package_id FROM extension_installations WHERE id = ?) AND enabled = TRUE
				) OR EXISTS (
					SELECT 1 FROM provider_connections pc
					JOIN provider_adapters pa ON pa.id = pc.adapter_id
					WHERE pc.org_id = ? AND pa.installation_id = ?
				)`),
				orgID, installationID, orgID, installationID,
			).Scan(&matched)
			if qerr == nil && matched == 1 {
				matchedOrgs = append(matchedOrgs, orgID)
			} else if qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
				return qerr
			}
		}
		for _, orgID := range matchedOrgs {
			if err := port.SetOrgRLSTx(ctx, tx, dialect, orgID); err != nil {
				return err
			}
			if err := dispatcher.RecordPriorityEventTx(ctx, tx, webhook.Event{ID: webhook.StableEventID(eventKey + ":" + orgID), OrgID: orgID, Type: eventType, Payload: payload}); err != nil {
				return err
			}
		}
		return port.SetOperatorRLSTx(ctx, tx, dialect)
	}
	rows, err := tx.QueryContext(ctx, port.Rebind(dialect, `SELECT org_id FROM org_extension_policies WHERE package_id=(SELECT package_id FROM extension_installations WHERE id=?) AND enabled=`+port.BoolExpr(dialect, true)+`
		UNION SELECT pc.org_id FROM provider_connections pc JOIN provider_adapters pa ON pa.id=pc.adapter_id WHERE pa.installation_id=? ORDER BY 1`), installationID, installationID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var orgIDs []string
	for rows.Next() {
		var orgID string
		if err := rows.Scan(&orgID); err != nil {
			return err
		}
		orgIDs = append(orgIDs, orgID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, orgID := range orgIDs {
		if err := dispatcher.RecordPriorityEventTx(ctx, tx, webhook.Event{ID: webhook.StableEventID(eventKey + ":" + orgID), OrgID: orgID, Type: eventType, Payload: payload}); err != nil {
			return err
		}
	}
	return nil
}

func newServeArchiveResolver(root string) adminhttp.ExtensionArchiveResolver {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	resolver, err := installer.NewLocalMarketplaceArchiveResolver(root)
	if err != nil {
		return func(context.Context, string, string, string) (*installer.StageInstallRequest, func(), error) {
			return nil, nil, err
		}
	}
	return func(ctx context.Context, _ string, sourceURI, expectedSHA256 string) (*installer.StageInstallRequest, func(), error) {
		return resolver.Resolve(ctx, sourceURI, expectedSHA256)
	}
}

func newRuntimeArchiveResolver(root string, offlineMode bool, index registry.IndexStore, credentials registry.RegistryCredentialResolver) adminhttp.ExtensionArchiveResolver {
	return newRuntimeArchiveResolverWithBuiltins(root, offlineMode, index, credentials, nil, nil, nil)
}

func newRuntimeArchiveResolverWithBuiltins(root string, offlineMode bool, index registry.IndexStore, credentials registry.RegistryCredentialResolver, gitCredentials registry.GitCredentialResolver, builtinCatalog *builtin.Catalog, builtinSigner builtin.SignerFunc) adminhttp.ExtensionArchiveResolver {
	local := newServeArchiveResolver(root)
	oci := registry.NewOCIArchiveResolver(index, credentials, egress.NewStdHostResolver())
	// TP-IMP-0089/FEAT-110: commit-pinned git sources fetch same-host
	// archives through the SSRF-guarded resolver; host allowlist comes
	// from TANPOPO_EXTENSION_SOURCE_HOSTS (exact or *.suffix entries).
	gitSourceHosts := parseEnvCSV("TANPOPO_EXTENSION_SOURCE_HOSTS")
	if len(gitSourceHosts) == 0 {
		// SA-L1: git staging is fail-closed until operators allowlist hosts.
		slog.Warn("extension git sources disabled: TANPOPO_EXTENSION_SOURCE_HOSTS is unset (fail-closed)")
	}
	gitResolver := registry.NewGitArchiveResolver(gitCredentials, gitSourceHosts)
	return func(ctx context.Context, orgID, sourceURI, expectedSHA256 string) (*installer.StageInstallRequest, func(), error) {
		trimmedURI := strings.TrimSpace(sourceURI)
		if strings.HasPrefix(strings.ToLower(trimmedURI), builtin.SourceScheme) {
			if builtinCatalog == nil {
				return nil, nil, installer.ErrMarketplaceArchiveResolverUnavailable
			}
			return builtinCatalog.ResolveStageRequest(trimmedURI, expectedSHA256, builtinSigner)
		}
		if strings.HasPrefix(strings.ToLower(trimmedURI), "oci://") {
			if offlineMode {
				return nil, nil, installer.ErrMarketplaceArchiveResolverUnavailable
			}
			return oci.Resolve(ctx, orgID, trimmedURI, expectedSHA256)
		}
		if strings.HasPrefix(strings.ToLower(trimmedURI), "git+") {
			if offlineMode {
				return nil, nil, installer.ErrMarketplaceArchiveResolverUnavailable
			}
			return gitResolver.Resolve(ctx, orgID, trimmedURI, expectedSHA256)
		}
		if local == nil {
			return nil, nil, installer.ErrMarketplaceArchiveResolverUnavailable
		}
		return local(ctx, orgID, trimmedURI, expectedSHA256)
	}
}

// vaultGitCredentialResolver resolves org-scoped Vault-sealed
// GIT_SOURCE_AUTH credentials for exact git source hosts
// (TP-IMP-0089/FEAT-110). It mirrors the OCI registry credential
// resolver in marketplace_runtime.go: bound audience must equal the
// requested host, plaintext is the same strict JSON credential shape,
// and buffers are zeroized by callers after use.
type vaultGitCredentialResolver struct {
	db    *sql.DB
	vault *vault.Store
	cap   vault.UnsealCapability
}

func (r vaultGitCredentialResolver) CredentialsForGit(ctx context.Context, orgID, sourceHost string) (*registry.GitCredentials, error) {
	if r.db == nil || r.vault == nil || strings.TrimSpace(orgID) == "" || strings.TrimSpace(sourceHost) == "" {
		return nil, errors.New("organization-scoped git credential lookup is unavailable")
	}
	dialect := port.DetectDialect(ctx, r.db)
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin git credential tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, dialect, orgID); err != nil {
		return nil, fmt.Errorf("scope git credential tx: %w", err)
	}
	rows, err := tx.QueryContext(ctx, port.Rebind(dialect, `
		SELECT id FROM secret_credentials
		WHERE org_id = ? AND owner_project_id IS NULL AND secret_kind = ? AND bound_audience = ?
		ORDER BY id LIMIT 2`), orgID, vault.SecretKindGitSourceAuth, sourceHost)
	if err != nil {
		return nil, fmt.Errorf("query organization git credentials: %w", err)
	}
	defer rows.Close()
	var secretID string
	if rows.Next() {
		if err := rows.Scan(&secretID); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if secretID == "" {
		return nil, nil
	}
	if rows.Next() {
		return nil, errors.New("multiple organization git credentials match the same source authority")
	}
	_ = rows.Close()
	_ = tx.Rollback()
	secret, err := r.vault.UnsealWithCapability(ctx, r.cap, orgID, secretID)
	if err != nil {
		return nil, fmt.Errorf("unseal organization git credentials: %w", err)
	}
	defer secret.Zeroize()
	if secret.OrgID != orgID || secret.OwnerProjectID != nil || secret.SecretKind != vault.SecretKindGitSourceAuth || secret.BoundAudience == nil || *secret.BoundAudience != sourceHost {
		return nil, errors.New("unsealed git credential metadata does not match its organization and source authority")
	}
	username, password, _, err := parseOCIRegistryAuth(secret.Plaintext)
	if err != nil {
		return nil, errors.New("stored git source credentials are malformed")
	}
	return &registry.GitCredentials{Host: sourceHost, Username: username, Password: password}, nil
}

func parseEnvBool(name string, defaultVal bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return defaultVal
	}
}

func parseEnvCSV(name string) []string {
	return parseEnvCSVValue(os.Getenv(name))
}

func parseEnvCSVValue(rawValue string) []string {
	raw := strings.TrimSpace(rawValue)
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if item := strings.TrimSpace(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func validateOriginEntry(raw string) (string, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" || trimmed == "*" || strings.EqualFold(trimmed, "null") {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.User != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	host := u.Hostname()
	if host == "" || host == "*" || strings.Contains(host, "*") {
		return "", false
	}
	port := u.Port()
	normHost := strings.ToLower(host)
	hostPort := normHost
	if port != "" {
		hostPort = net.JoinHostPort(normHost, port)
	} else if strings.Contains(normHost, ":") {
		hostPort = "[" + normHost + "]"
	}
	return scheme + "://" + hostPort, true
}

func allowedOrigins(addr string) []string {
	if raw := strings.TrimSpace(os.Getenv("TANPOPO_ALLOWED_ORIGINS")); raw != "" {
		out := make([]string, 0)
		for _, part := range strings.Split(raw, ",") {
			if norm, ok := validateOriginEntry(part); ok {
				out = append(out, norm)
			}
		}
		return out
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || strings.TrimSpace(host) == "" {
		return nil
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return nil
		}
		hostPort := net.JoinHostPort(host, port)
		if ip.IsLoopback() {
			return []string{"http://" + hostPort, "https://" + hostPort}
		}
		return []string{"https://" + hostPort}
	}
	hostPort := net.JoinHostPort(host, port)
	if strings.EqualFold(host, "localhost") {
		return []string{"http://" + hostPort, "https://" + hostPort}
	}
	return []string{"https://" + hostPort}
}

func newProductionSidecarFactory(
	socketDir string,
	ca *sidecar.EphemeralCA,
	clientCert *sidecar.RotatingCertSource,
	auditLog port.AuditSink,
) func(context.Context, *snapshot.ProviderAdapterView, installer.PermissionSet) (extport.ProviderRuntime, io.Closer, error) {
	return func(_ context.Context, adp *snapshot.ProviderAdapterView, _ installer.PermissionSet) (extport.ProviderRuntime, io.Closer, error) {
		if adp == nil {
			return nil, nil, fmt.Errorf("%w: adapter snapshot view missing", extport.ErrInvalidSpec)
		}
		var manifest installer.ExtensionManifest
		if err := json.Unmarshal([]byte(adp.ManifestJSON), &manifest); err != nil {
			return nil, nil, fmt.Errorf("%w: parse sidecar manifest_json: %v", extport.ErrInvalidSpec, err)
		}
		if manifest.Runtime == nil || strings.TrimSpace(manifest.Runtime.Entrypoint) == "" {
			return nil, nil, fmt.Errorf("%w: missing sidecar runtime.entrypoint", extport.ErrInvalidSpec)
		}
		ep := strings.TrimSpace(manifest.Runtime.Entrypoint)
		scCfg := sidecar.Config{
			Enabled:        true,
			InstallationID: adp.InstallationID,
			AuditSink:      auditLog,
			// DEV-0085-D production wiring: propagate the stored
			// manifest's declared guest ABI so host-boundary
			// MediaUsage normalization runs for this sidecar;
			// unsupported values fail closed in sidecar.NewClient.
			ABIVersion: strings.TrimSpace(manifest.Compatibility.ABIVersion),
		}
		switch {
		case strings.HasPrefix(ep, "unix://"):
			confined, cerr := sidecar.ConfineSocketPath(socketDir, strings.TrimPrefix(ep, "unix://"))
			if cerr != nil {
				return nil, nil, fmt.Errorf("%w: %v", extport.ErrInvalidSpec, cerr)
			}
			scCfg.UDSPath = confined
		case strings.HasPrefix(ep, "https://"):
			scCfg.EndpointURL = ep
			scCfg.CA = ca
			scCfg.ClientCertSource = clientCert
			scCfg.ExpectedServerSPIFFE = "spiffe://" + sidecar.SPIFFETenantDomain + "/ext/" + adp.InstallationID
		case !strings.ContainsAny(ep, `/\`) && !strings.Contains(ep, ".."):
			confined, cerr := sidecar.ConfineSocketPath(socketDir, filepath.Join(socketDir, ep+".sock"))
			if cerr != nil {
				return nil, nil, fmt.Errorf("%w: %v", extport.ErrInvalidSpec, cerr)
			}
			scCfg.UDSPath = confined
		default:
			return nil, nil, fmt.Errorf("%w: invalid sidecar endpoint %q", extport.ErrInvalidSpec, ep)
		}
		sc, serr := sidecar.NewClient(scCfg)
		if serr != nil {
			return nil, nil, serr
		}
		return sc, sc, nil
	}
}

// splitCSVEnv parses a comma-separated operator env list.
func splitCSVEnv(name string) []string {
	var out []string
	for _, part := range strings.Split(os.Getenv(name), ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// stagedDataDir resolves the TP-IMP-0081 staging root:
// TANPOPO_STAGING_DIR when set, otherwise dataDir/staging so
// DB-referenced fil_ chunks survive restart (Tech Lead ruling
// refinement 2 as amended, PAND-119).
func stagedDataDir(dataDir string) string {
	return envOr("TANPOPO_STAGING_DIR", filepath.Join(dataDir, "staging"))
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func optionalBoolEnv(name string) *bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch raw {
	case "1", "true", "yes", "on":
		v := true
		return &v
	case "0", "false", "no", "off":
		v := false
		return &v
	default:
		return nil
	}
}

// readWitnessAppliedSeq reads the Go witness journal applied watermark
// (absent file = 0, fresh instance).
func readWitnessAppliedSeq(path string) (int64, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var doc struct {
		AppliedSeq int64 `json:"applied_seq"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, fmt.Errorf("parse witness applied watermark: %w", err)
	}
	if doc.AppliedSeq < 0 {
		return 0, fmt.Errorf("parse witness applied watermark: negative seq %d", doc.AppliedSeq)
	}
	return doc.AppliedSeq, nil
}

// writeWitnessAppliedSeq atomically persists the witness applied watermark.
func writeWitnessAppliedSeq(path string, seq int64) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(map[string]any{"applied_seq": seq})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// minAdminServiceTokenLen is the startup strength floor for the static
// Admin service token (SA Medium-1): a set-but-short operator token
// fails boot instead of offering a brute-forceable OPERATOR credential.
const minAdminServiceTokenLen = 32

func validateAdminServiceToken(raw string) error {
	token := strings.TrimSpace(raw)
	if token == "" {
		return nil
	}
	if len(token) < minAdminServiceTokenLen {
		return fmt.Errorf("TANPOPO_ADMIN_TOKEN must be at least %d characters when set", minAdminServiceTokenLen)
	}
	return nil
}

// staticAdminTokenVerifier wires ServerConfig.TokenVerifier for the
// documented TANPOPO_ADMIN_TOKEN remote-CLI credential (FND-012/DEF-004).
// Unset token disables bearer auth entirely (fail-closed: the Admin
// server rejects every bearer attempt). Comparison runs over SHA-256
// digests in constant time; the raw token is never logged. Scoped
// service accounts / PATs (FEAT-065) supersede this static verifier.
func staticAdminTokenVerifier(configured string) adminhttp.BearerTokenVerifier {
	if configured == "" {
		return nil
	}
	configuredDigest := sha256.Sum256([]byte(configured))
	return func(_ context.Context, rawToken string) (*rbac.Actor, *adminhttp.SessionMetadata, error) {
		candidate := sha256.Sum256([]byte(rawToken))
		if subtle.ConstantTimeCompare(candidate[:], configuredDigest[:]) != 1 {
			return nil, nil, rbac.ErrUnauthenticated
		}
		return &rbac.Actor{
			PrincipalID:     "svc_admin_token",
			CredentialPlane: rbac.CredentialPlaneAdminService,
			Bindings: []rbac.RoleBinding{{
				ScopeType: rbac.ScopeInstance,
				RoleName:  rbac.RoleOperator,
			}},
		}, nil, nil
	}
}

// dataPlaneHandlerForRole exposes the in-process Data Plane handler to
// the Playground dispatch bridge only on nodes that serve data plane
// traffic; control-plane-only nodes answer dispatch with 503.
func dataPlaneHandlerForRole(role string, dataServer http.Handler, mcpHandler http.Handler) http.Handler {
	if dataServer == nil || role == "control-plane" {
		return nil
	}
	// TP-IMP-0092 ruling (PAND-130): the ingress mux has no /mcp route
	// (the hub lives on the top-level mux only), so playground bridge
	// dispatch of governed /mcp targets composes the hub here — exact
	// /mcp only, everything else delegates to the ingress server.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" && mcpHandler != nil {
			mcpHandler.ServeHTTP(w, r)
			return
		}
		dataServer.ServeHTTP(w, r)
	})
}

func resolveRuntimeNodeID() string {
	if nodeID := strings.TrimSpace(os.Getenv("TANPOPO_NODE_ID")); nodeID != "" {
		return nodeID
	}
	if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		return fmt.Sprintf("%s-%d", strings.TrimSpace(hn), os.Getpid())
	}
	return fmt.Sprintf("tanpopo-%d", os.Getpid())
}

// resolveMetricsScrapeSource picks the /metrics scrape token source with
// precedence token-file (flag, then env) > flag token > env token. Empty
// values count as unset and are trimmed. The returned token is empty
// when a token file was selected; the file is loaded (and lazily
// re-read on scrape) at pipeline construction.
func resolveMetricsScrapeSource(flagToken, flagFile, envToken, envFile string) (token string, tokenFile string) {
	if f := strings.TrimSpace(flagFile); f != "" {
		return "", f
	}
	if f := strings.TrimSpace(envFile); f != "" {
		return "", f
	}
	if t := strings.TrimSpace(flagToken); t != "" {
		return t, ""
	}
	return strings.TrimSpace(envToken), ""
}

func buildTelemetryPipelineConfig(runtimeCfg serveRuntimeConfig, svcVersion string, db *sql.DB, vaultStore *vault.Store, traceFanout telemetry.TraceFanout) (telemetry.PipelineConfig, error) {
	metricsScrapeToken, _ := resolveMetricsScrapeSource(runtimeCfg.MetricsScrapeToken, runtimeCfg.MetricsScrapeTokenFile, os.Getenv("TANPOPO_METRICS_SCRAPE_TOKEN"), os.Getenv("TANPOPO_METRICS_SCRAPE_TOKEN_FILE"))
	var logOut io.Writer = os.Stdout
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TANPOPO_LOG_OUT"))) {
	case "discard", "none", "off":
		logOut = io.Discard
	case "stderr":
		logOut = os.Stderr
	}
	otlpEndpoint := strings.TrimSpace(runtimeCfg.OTLPEndpoint)
	if otlpEndpoint == "" {
		otlpEndpoint = envOr("TANPOPO_OTLP_ENDPOINT", strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")))
	}
	otlpAllowPrivate := parseEnvBool("TANPOPO_OTLP_ALLOW_PRIVATE_IP", false)
	if runtimeCfg.HasOTLPAllowPrivate {
		otlpAllowPrivate = runtimeCfg.OTLPAllowPrivateIP
	}
	var metricsInterval time.Duration
	if rawInt := strings.TrimSpace(os.Getenv("TANPOPO_OTLP_METRICS_EXPORT_INTERVAL")); rawInt != "" {
		if d, err := time.ParseDuration(rawInt); err == nil && d > 0 {
			metricsInterval = d
		}
	}
	capsuleHook, chErr := capsuleHookFromEnv(db)
	if chErr != nil {
		return telemetry.PipelineConfig{}, chErr
	}
	return telemetry.PipelineConfig{
		ServiceName:                "tanpopo",
		ServiceVersion:             svcVersion,
		IncludeTenantLabels:        optionalBoolEnv("TANPOPO_METRICS_INCLUDE_TENANT_LABELS"),
		MetricsScrapeToken:         metricsScrapeToken,
		TraceFanout:                traceFanout,
		AllowUnauthenticatedScrape: parseEnvBool("TANPOPO_METRICS_ALLOW_UNAUTHENTICATED", false),
		OTLPEndpoint:               otlpEndpoint,
		OTLPTracesEndpoint:         envOr("TANPOPO_OTLP_TRACES_ENDPOINT", strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))),
		OTLPMetricsEndpoint:        envOr("TANPOPO_OTLP_METRICS_ENDPOINT", strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"))),
		OTLPLogsEndpoint:           envOr("TANPOPO_OTLP_LOGS_ENDPOINT", strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"))),
		OTLPAllowPrivateIP:         otlpAllowPrivate,
		OTLPAllowedCIDRs: func() []string {
			if runtimeCfg.HasOTLPAllowedCIDRs {
				return parseEnvCSVValue(runtimeCfg.OTLPAllowedCIDRs)
			}
			return parseEnvCSV("TANPOPO_OTLP_ALLOWED_CIDRS")
		}(),
		MetricsExportInterval: metricsInterval,
		CapturePayloads:       false,
		DB:                    db,
		Vault:                 vaultStore,
		LogOut:                logOut,
		CapsuleHook:           capsuleHook,
	}, nil
}

// capsuleHookFromEnv builds the TP-IMP-0078 HPKE flight-recorder hook
// when all TANPOPO_CAPSULE_RECIPIENT_* values are set. Unset env
// leaves capture disabled (BRULE-025); partial or invalid values
// fail closed at startup. The recorder applies tokenize->scrub->HPKE
// seal; subject pseudonyms are unknown at the pipeline layer, so
// live capsules are subject-less and purge by TTL (<=72h) or shred.
func capsuleHookFromEnv(db *sql.DB) (telemetry.CapsuleHookFunc, error) {
	keyID := strings.TrimSpace(os.Getenv("TANPOPO_CAPSULE_RECIPIENT_KEY_ID"))
	suite := strings.TrimSpace(os.Getenv("TANPOPO_CAPSULE_RECIPIENT_KEM_SUITE"))
	pubB64 := strings.TrimSpace(os.Getenv("TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64"))
	if keyID == "" && suite == "" && pubB64 == "" {
		return nil, nil
	}
	if keyID == "" || suite == "" || pubB64 == "" {
		return nil, fmt.Errorf("capsule recipient env incomplete: TANPOPO_CAPSULE_RECIPIENT_KEY_ID, _KEM_SUITE, and _PUBLIC_KEY_B64 must all be set")
	}
	if _, err := vault.ParseRecipientPublicKey(suite, pubB64); err != nil {
		return nil, fmt.Errorf("capsule recipient env invalid: %w", err)
	}
	recipient := privacy.RecipientKey{KeyID: keyID, KEMSuite: suite, PubKeyB64: pubB64}
	nowFn := func() int64 { return time.Now().UTC().UnixMilli() }
	recorder := &privacy.CapsuleRecorder{
		DB: db, Dialect: port.DetectDialect(context.Background(), db), NowMs: nowFn,
		Tokenize: func(text string) string {
			tok := guardrail.NewTokenizer(&guardrail.Scanner{})
			defer tok.Close()
			return tok.Tokenize(text)
		},
	}
	return func(ctx context.Context, orgID, projectID, requestID string, scrubbed []byte, expiresAtMs int64) error {
		ttlHours := int((expiresAtMs - nowFn() + int64(time.Hour/time.Millisecond) - 1) / int64(time.Hour/time.Millisecond))
		if ttlHours < 1 {
			ttlHours = 1
		}
		if ttlHours > privacy.MaxCapsuleTTLHours {
			ttlHours = privacy.MaxCapsuleTTLHours
		}
		_, err := recorder.Capture(ctx, recipient, privacy.CaptureInput{
			OrgID: orgID, ProjectID: projectID, RequestID: requestID,
			Payload: scrubbed, TTLHours: ttlHours,
		})
		return err
	}, nil
}

type statusResponseRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusResponseRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusResponseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}

func (r *statusResponseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func withTelemetryRequestLogger(next http.Handler, pipeline *telemetry.Pipeline, entryPoint, event string) http.Handler {
	if next == nil || pipeline == nil || pipeline.Logger == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusResponseRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		level := "INFO"
		if status >= 500 {
			level = "ERROR"
		} else if status >= 400 {
			level = "WARN"
		}
		reqID := strings.TrimSpace(rec.Header().Get("X-Tanpopo-Request-Id"))
		if reqID == "" {
			reqID = strings.TrimSpace(r.Header.Get("X-Tanpopo-Request-Id"))
		}
		pathOnly := ""
		if r.URL != nil {
			pathOnly = r.URL.Path
		}
		_ = pipeline.Logger.Log(privacy.LogRecord{
			Level:      level,
			Event:      event,
			EntryPoint: entryPoint,
			RequestID:  reqID,
			Fields: map[string]any{
				"method":            r.Method,
				"path":              pathOnly,
				"http_status":       status,
				"total_duration_ms": time.Since(start).Milliseconds(),
			},
		})
	})
}

func startClusterNodeHeartbeat(
	runtimeCtx context.Context,
	db *sql.DB,
	dialect port.Dialect,
	nodeID, role, listen string,
	isPostgres bool,
	sqliteDBPath string,
	snaps *snapshot.Manager,
	clusterSync *snapshot.ClusterSync,
	vaultStore *vault.Store,
	dataServerReady func(context.Context) error,
	adminListen string,
	vkClient *vkcluster.Client,
	auditLog port.AuditSink,
	draining *atomic.Bool,
	droppedSpans func() int64,
) chan struct{} {
	done := make(chan struct{})
	if db == nil {
		close(done)
		return done
	}
	startedAtMs := time.Now().UTC().UnixMilli()
	storageEngine := "sqlite_wal"
	if isPostgres {
		storageEngine = "postgres"
	}
	interval := 2 * time.Second
	if rawInt := strings.TrimSpace(os.Getenv("TANPOPO_NODE_HEARTBEAT_INTERVAL")); rawInt != "" {
		if d, err := time.ParseDuration(rawInt); err == nil && d > 0 {
			interval = d
		}
	}
	var lastValkeyOKMs int64
	prevValkeyStatus := ""
	prevDraining := false
	emitValkeyTransition := func(ctx context.Context, from, to string) {
		if auditLog == nil || from == "" || from == to {
			return
		}
		eventType := "cluster.valkey_recovered"
		if to == "DEGRADED_LOCAL_FALLBACK" || to == "DEGRADED_SQL_FALLBACK" || to == "DISCONNECTED" {
			eventType = "cluster.valkey_fallback"
		}
		metadata, _ := json.Marshal(map[string]any{"node_id": nodeID, "from_status": from, "to_status": to})
		auditCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = auditLog.Append(auditCtx, port.AuditEvent{
			ID: idgenAuditID(), CreatedAtMs: time.Now().UTC().UnixMilli(),
			ActorKind: "SYSTEM", ActorID: nodeID,
			EntryPoint: port.AuditEntryPointSystemReaper,
			EventType:  eventType, TargetType: "cluster_node", TargetID: nodeID,
			MetadataJSON: string(metadata),
		})
	}
	upsert := func(opCtx context.Context) {
		hbCtx, cancel := context.WithTimeout(opCtx, 2*time.Second)
		defer cancel()
		var configEpoch int64
		if snaps != nil {
			if cur := snaps.Current(); cur != nil {
				configEpoch = cur.Epoch
			}
		}
		var snapAgeMs int64
		if snaps != nil {
			if age, ok := snaps.SnapshotAge(); ok && age > 0 {
				snapAgeMs = age.Milliseconds()
			}
		}
		serving := true
		if snaps == nil || snaps.CheckServingReady() != nil {
			serving = false
		} else if clusterSync != nil && clusterSync.CheckServingReady() != nil {
			serving = false
		} else if vaultStore == nil || vaultStore.CheckServingReady(hbCtx) != nil {
			serving = false
		} else if dataServerReady != nil && dataServerReady(hbCtx) != nil {
			serving = false
		}
		health := "ok"
		state := "READY_SERVING"
		if !serving {
			health = "unhealthy"
			state = "DEGRADED"
		}
		// Valkey posture (FND-014/PG-007): ping each tick; failure
		// engages the node-local memory fallback, surfaced truthfully
		// instead of false-green. Checkpoint lag is time since the
		// last successful ping (0 while healthy).
		valkeyStatus := "DISABLED_STANDALONE"
		var valkeyLagMs int64
		if vkClient != nil {
			pingCtx, pingCancel := context.WithTimeout(opCtx, time.Second)
			pingErr := vkClient.Ping(pingCtx)
			pingCancel()
			if pingErr == nil {
				valkeyStatus = "HEALTHY"
				lastValkeyOKMs = time.Now().UTC().UnixMilli()
			} else {
				valkeyStatus = "DEGRADED_LOCAL_FALLBACK"
				if lastValkeyOKMs > 0 {
					valkeyLagMs = time.Now().UTC().UnixMilli() - lastValkeyOKMs
				}
				emitValkeyTransition(opCtx, prevValkeyStatus, valkeyStatus)
			}
			if valkeyStatus == "HEALTHY" && prevValkeyStatus != "" && prevValkeyStatus != "HEALTHY" {
				emitValkeyTransition(opCtx, prevValkeyStatus, valkeyStatus)
			}
			prevValkeyStatus = valkeyStatus
		}
		nowDraining := draining != nil && draining.Load()
		if nowDraining && !prevDraining {
			// Stage-1 drain fence (LC-21): flip to
			// MAINTENANCE_DRAINING while workload streams finish;
			// cleanup writes the terminal tombstone afterwards.
			_, _ = db.ExecContext(hbCtx, port.Rebind(dialect, `UPDATE cluster_nodes SET state = 'MAINTENANCE_DRAINING' WHERE node_id = ? AND state IN ('READY_SERVING', 'DEGRADED')`), nodeID)
		}
		prevDraining = nowDraining
		if nowDraining {
			state = "MAINTENANCE_DRAINING"
		}
		var otlpDropped int64
		if droppedSpans != nil {
			otlpDropped = droppedSpans()
		}
		var walBytes int64
		if !isPostgres && sqliteDBPath != "" {
			if fi, err := os.Stat(sqliteDBPath + "-wal"); err == nil && fi.Size() >= 0 {
				walBytes = fi.Size()
			}
		}
		kekIDsJSON := "[]"
		if vaultStore != nil {
			if ids := vaultStore.LoadedKeyIDs(hbCtx); len(ids) > 0 {
				if raw, merr := json.Marshal(ids); merr == nil {
					kekIDsJSON = string(raw)
				}
			}
		}
		nowMs := time.Now().UTC().UnixMilli()
		var adminListenArg any
		if strings.TrimSpace(adminListen) != "" {
			adminListenArg = strings.TrimSpace(adminListen)
		}
		// State precedence (CR Critical): a locally signaled drain
		// (excluded.state = MAINTENANCE_DRAINING) always wins; an
		// externally set MAINTENANCE_DRAINING (Admin maintenance API)
		// is preserved across heartbeat ticks until cleared through
		// the API, which writes READY_SERVING back. STOPPED_TOMBSTONED
		// stays terminal within the same incarnation (started_at_ms).
		query := port.Rebind(dialect, `
			INSERT INTO cluster_nodes (
				node_id, role, state, listen_addr, admin_listen_addr, config_epoch, snapshot_age_ms,
				health, storage_engine, wal_bytes, loaded_kek_ids_json, valkey_status,
				valkey_checkpoint_lag_ms, otlp_dropped_spans, last_heartbeat_ms, started_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(node_id) DO UPDATE SET
				role = excluded.role,
				state = CASE
					WHEN cluster_nodes.state = 'STOPPED_TOMBSTONED' AND cluster_nodes.started_at_ms = excluded.started_at_ms
					THEN cluster_nodes.state
					WHEN cluster_nodes.state = 'MAINTENANCE_DRAINING' AND excluded.state <> 'MAINTENANCE_DRAINING'
					THEN 'MAINTENANCE_DRAINING'
					ELSE excluded.state
				END,
				listen_addr = excluded.listen_addr,
				admin_listen_addr = excluded.admin_listen_addr,
				config_epoch = excluded.config_epoch,
				snapshot_age_ms = excluded.snapshot_age_ms,
				health = excluded.health,
				storage_engine = excluded.storage_engine,
				wal_bytes = excluded.wal_bytes,
				loaded_kek_ids_json = excluded.loaded_kek_ids_json,
				valkey_status = excluded.valkey_status,
				valkey_checkpoint_lag_ms = excluded.valkey_checkpoint_lag_ms,
				otlp_dropped_spans = excluded.otlp_dropped_spans,
				last_heartbeat_ms = excluded.last_heartbeat_ms,
				stopped_at_ms = CASE
					WHEN cluster_nodes.state = 'STOPPED_TOMBSTONED' AND cluster_nodes.started_at_ms = excluded.started_at_ms
					THEN cluster_nodes.stopped_at_ms
					ELSE NULL
				END
		`)
		if _, err := db.ExecContext(hbCtx, query,
			nodeID, role, state, listen, adminListenArg, configEpoch, snapAgeMs,
			health, storageEngine, walBytes, kekIDsJSON, valkeyStatus,
			valkeyLagMs, otlpDropped, nowMs, startedAtMs,
		); err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("cluster_nodes heartbeat upsert failed", "node_id", nodeID, "error", err)
		}
	}
	if runtimeCtx.Err() == nil {
		upsert(runtimeCtx)
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runtimeCtx.Done():
				return
			case <-ticker.C:
				upsert(runtimeCtx)
			}
		}
	}()
	return done
}

func idgenAuditID() string {
	id, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return "audit_cluster_node"
	}
	return id
}

// loginHMACKeyFromEnv loads the login-directory/MFA master key (FEAT-060):
// TANPOPO_LOGIN_HMAC_KEY_FILE (0600 file, preferred) else
// TANPOPO_LOGIN_HMAC_KEY. Values shorter than 32 bytes are rejected (nil =
// directory/MFA disabled, legacy scan login remains).
func loginHMACKeyFromEnv() []byte {
	raw := ""
	if filePath := strings.TrimSpace(os.Getenv("TANPOPO_LOGIN_HMAC_KEY_FILE")); filePath != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			slog.Warn("login HMAC key file unreadable; directory/MFA disabled", "error", err)
			return nil
		}
		raw = strings.TrimSpace(string(data))
	} else {
		raw = strings.TrimSpace(os.Getenv("TANPOPO_LOGIN_HMAC_KEY"))
	}
	if len(raw) < 32 {
		if raw != "" {
			slog.Warn("login HMAC key shorter than 32 bytes; directory/MFA disabled")
		}
		return nil
	}
	return []byte(raw)
}

// composedAdminTokenVerifier tries the legacy static TANPOPO_ADMIN_TOKEN
// first (back-compat), then scoped PAT/SAK verification (FEAT-065) with the
// TCP-peer CIDR fence stamped into the request context by the admin server.
func composedAdminTokenVerifier(staticToken string, authService *auth.LocalService) adminhttp.BearerTokenVerifier {
	staticVerifier := staticAdminTokenVerifier(staticToken)
	return func(ctx context.Context, rawToken string) (*rbac.Actor, *adminhttp.SessionMetadata, error) {
		if staticVerifier != nil {
			if actor, meta, err := staticVerifier(ctx, rawToken); err == nil {
				return actor, meta, nil
			}
		}
		if authService == nil {
			return nil, nil, rbac.ErrUnauthenticated
		}
		actor, rec, err := authService.VerifyToken(ctx, rawToken, auth.ClientIPFromContext(ctx))
		if err != nil {
			return nil, nil, err
		}
		meta := &adminhttp.SessionMetadata{Email: "service-account"}
		if rec != nil {
			meta.ExpiresAtMs = rec.ExpiresAtMs
		}
		return actor, meta, nil
	}
}

// realtimeBatchAuthAdapter adapts the staged-batch authenticator
// (TP-IMP-0081) to the realtime handler port (TP-IMP-0082).
type realtimeBatchAuthAdapter struct {
	inner *ingresshttp.StagedBatchAuthenticator
}

func (a realtimeBatchAuthAdapter) Authenticate(w http.ResponseWriter, r *http.Request, routePath string) (realtime.Scope, func(), bool) {
	bs, done, ok := a.inner.Authenticate(w, r, routePath)
	if !ok {
		return realtime.Scope{}, done, false
	}
	return realtime.Scope{
		OrgID: bs.OrgID, ProjectID: bs.ProjectID,
		EnvID: bs.EnvID, VirtualKeyID: bs.VirtualKeyID,
	}, done, true
}

// manifestRealtimeCapabilities resolves host-verified realtime
// capabilities from the adapter manifest's realtime_capabilities
// descriptor (ADR-CAND-23 §4.1) via connection -> adapter lookup.
// Absent or malformed descriptors resolve to zero capabilities:
// direct brokering is rejected and governed proxying fails closed.
type manifestRealtimeCapabilities struct {
	snaps *snapshot.Manager
}

type manifestRealtimeCapsJSON struct {
	SupportsDirectEphemeralToken bool   `json:"supports_direct_ephemeral_token"`
	DirectLocksSingleUse         bool   `json:"direct_locks_single_use"`
	DirectLocksModel             bool   `json:"direct_locks_model"`
	DirectLocksInstructions      bool   `json:"direct_locks_instructions"`
	DirectLocksTools             bool   `json:"direct_locks_tools"`
	DirectEnforcesSessionCutoff  bool   `json:"direct_enforces_session_cutoff"`
	DirectReportsServerSideUsage bool   `json:"direct_reports_server_side_usage"`
	SupportsGovernedBidiProxy    bool   `json:"supports_governed_bidi_proxy"`
	UpstreamTransport            string `json:"upstream_transport"`
}

func (m manifestRealtimeCapabilities) Capabilities(_ context.Context, scope realtime.Scope, connectionID string) (realtime.ProviderCapabilities, error) {
	snap := m.snaps.Current()
	if snap == nil {
		return realtime.ProviderCapabilities{}, fmt.Errorf("config snapshot unavailable")
	}
	conn, ok := snap.LookupProviderConnection(scope.OrgID, connectionID)
	if !ok {
		return realtime.ProviderCapabilities{}, fmt.Errorf("provider connection not found in snapshot")
	}
	adapter, ok := snap.LookupProviderAdapter(conn.AdapterID)
	if !ok || strings.TrimSpace(adapter.ManifestJSON) == "" {
		return realtime.ProviderCapabilities{}, nil
	}
	var manifest struct {
		RealtimeCapabilities *manifestRealtimeCapsJSON `json:"realtime_capabilities"`
	}
	if err := json.Unmarshal([]byte(adapter.ManifestJSON), &manifest); err != nil {
		return realtime.ProviderCapabilities{}, fmt.Errorf("parse adapter realtime_capabilities: %w", err)
	}
	if manifest.RealtimeCapabilities == nil {
		return realtime.ProviderCapabilities{}, nil
	}
	c := manifest.RealtimeCapabilities
	return realtime.ProviderCapabilities{
		SupportsDirectEphemeralToken: c.SupportsDirectEphemeralToken,
		DirectLocksSingleUse:         c.DirectLocksSingleUse,
		DirectLocksModel:             c.DirectLocksModel,
		DirectLocksInstructions:      c.DirectLocksInstructions,
		DirectLocksTools:             c.DirectLocksTools,
		DirectEnforcesSessionCutoff:  c.DirectEnforcesSessionCutoff,
		DirectReportsServerSideUsage: c.DirectReportsServerSideUsage,
		SupportsGovernedBidiProxy:    c.SupportsGovernedBidiProxy,
	}, nil
}

// failClosedRealtimePolicy is the production policy posture until
// route-policy realtime fields land in the snapshot: direct
// brokering stays disabled (the BRULE-008 default) with revocation,
// metering, and inline-DLP requirements asserted, so every direct
// admission fails closed at the capability gate. Governed proxying
// enforces the handler-wired BRULE-026 text scanner in-boundary.
type failClosedRealtimePolicy struct{}

func (failClosedRealtimePolicy) Policy(_ context.Context, _ realtime.Scope, _, _ string) (realtime.PolicyRequirements, error) {
	return realtime.PolicyRequirements{
		AllowDirectEphemeralBroker:   false,
		RequireInlineFrameDLP:        true,
		RequireMidSessionRevocation:  true,
		RequireAuthoritativeMetering: true,
	}, nil
}

// failClosedMediaTrust is the production trust posture until a
// snapshot trust-classification source lands (DEV-0083-D):
// confidentiality blocking is mandated, no endpoint is trusted,
// no in-boundary audio/OCR engine is claimed, and remote OCR
// document URLs stay disabled. STT/OCR therefore fail closed
// pre-dispatch in production today (zero outbound bytes).
type failClosedMediaTrust struct{}

func (failClosedMediaTrust) TrustPolicy(_ context.Context, _ media.Scope, _, _ string) (media.TrustPolicy, error) {
	return media.TrustPolicy{ConfidentialityBlocking: true}, nil
}

// stagedMediaScannerAdapter adapts the TP-IMP-0081 files inspector
// to the media staged-file scanner port.
type stagedMediaScannerAdapter struct {
	inner *files.Handler
}

func (a stagedMediaScannerAdapter) ScanStaged(ctx context.Context, scope media.Scope, rec *staging.FileRecord) (*media.StagedScanResult, *media.ScanViolation) {
	res, viol := a.inner.ScanStaged(ctx, files.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, rec)
	if viol != nil {
		return nil, &media.ScanViolation{Kind: viol.Kind, Message: viol.Message}
	}
	return &media.StagedScanResult{MIMEType: res.MIMEType, SHA256Hex: res.SHA256Hex}, nil
}
