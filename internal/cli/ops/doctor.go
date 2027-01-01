// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/cli/sanitize"
	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	doctorpkg "github.com/nguywnben/tanpopo/internal/ops/doctor"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// TP-IMP-0093 (FEAT-119/BR-119-02, AC-119-03): `tanpopo doctor` — 100%
// offline deterministic 48-code evaluation with localized remediation
// hints. Read-only: doctor never mutates files or configuration; hints
// carry the operator-applied remedy. The legacy 8-check support doctor
// (internal/cli/support) remains untouched.

type doctorFlags struct {
	root         string
	pgDSNFile    string
	expectedTime string
	liveProbe    bool
	checkFIPS    bool
	jsonOutput   bool
	outputFmt    string
}

type doctorDocCheck struct {
	Code   string `json:"code" yaml:"code"`
	Domain string `json:"domain" yaml:"domain"`
	Status string `json:"status" yaml:"status"`
	Hint   string `json:"hint" yaml:"hint"`
	Action string `json:"action,omitempty" yaml:"action,omitempty"`
}

type doctorDocument struct {
	SchemaVersion string                    `json:"schema_version" yaml:"schema_version"`
	Lang          string                    `json:"lang" yaml:"lang"`
	Summary       doctorpkg.ExtendedSummary `json:"summary" yaml:"summary"`
	GhostEnv      []string                  `json:"ghost_env" yaml:"ghost_env"`
	Checks        []doctorDocCheck          `json:"checks" yaml:"checks"`
}

func newDoctorCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	fl := doctorFlags{root: opts.DataRoot, outputFmt: outputFormat(opts.OutputFormat)}
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: i18n.T(loc, "cli.ops.doctor.short"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runOpsDoctor(cmd, opts, fl)
		},
	}
	cmd.Flags().StringVar(&fl.root, "root", fl.root, i18n.T(loc, "cli.ops.doctor.flag.root"))
	cmd.Flags().StringVar(&fl.pgDSNFile, "pg-dsn-file", "", i18n.T(loc, "cli.ops.doctor.flag.pg_dsn_file"))
	cmd.Flags().StringVar(&fl.expectedTime, "expected-time", "", i18n.T(loc, "cli.ops.doctor.flag.expected_time"))
	cmd.Flags().BoolVar(&fl.liveProbe, "live-probe", false, i18n.T(loc, "cli.ops.doctor.flag.live_probe"))
	cmd.Flags().BoolVar(&fl.checkFIPS, "check-fips-readiness", false, i18n.T(loc, "cli.ops.doctor.flag.check_fips"))
	cmd.Flags().BoolVar(&fl.jsonOutput, "json", false, i18n.T(loc, "cli.ops.doctor.flag.json"))
	return cmd
}

func runOpsDoctor(cmd *cobra.Command, opts Options, fl doctorFlags) error {
	loc := resolveLocale(opts)
	format := strings.ToLower(strings.TrimSpace(fl.outputFmt))
	if fl.jsonOutput {
		format = "json"
	}
	if !validOutputFormat(format) {
		return cliError(testharness.ExitValidation, i18n.T(loc, "cli.err.output_format"), nil)
	}
	if strings.TrimSpace(fl.root) == "" {
		fl.root = env("TANPOPO_DATA_DIR")
	}
	if strings.TrimSpace(fl.root) == "" {
		fl.root = "data"
	}
	snap := collectDoctorSnapshot(cmd.Context(), opts, fl, format, loc)
	report := doctorpkg.RunExtended(cmd.Context(), snap)
	doc := renderDoctorDocument(report, loc)
	out := opts.Stdout
	if out == nil {
		out = io.Discard
	}
	switch format {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(true)
		if err := enc.Encode(doc); err != nil {
			return cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.doctor.err.write"), err)
		}
	case "yaml":
		enc := yaml.NewEncoder(out)
		enc.SetIndent(2)
		if err := enc.Encode(doc); err != nil {
			return cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.doctor.err.write"), err)
		}
		_ = enc.Close()
	default:
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
			sanitize.Terminal(i18n.T(loc, "cli.ops.doctor.col.code")),
			sanitize.Terminal(i18n.T(loc, "cli.ops.doctor.col.domain")),
			sanitize.Terminal(i18n.T(loc, "cli.ops.doctor.col.status")),
			sanitize.Terminal(i18n.T(loc, "cli.ops.doctor.col.hint"))); err != nil {
			return cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.doctor.err.write"), err)
		}
		for _, check := range doc.Checks {
			row := strings.Join([]string{
				sanitize.Terminal(check.Code),
				sanitize.Terminal(check.Domain),
				sanitize.Terminal(check.Status),
				sanitize.Terminal(check.Hint),
			}, "\t")
			if _, err := fmt.Fprintln(w, row); err != nil {
				return cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.doctor.err.write"), err)
			}
		}
		if err := w.Flush(); err != nil {
			return cliError(testharness.ExitInternal, i18n.T(loc, "cli.ops.doctor.err.write"), err)
		}
	}
	if report.HasFailures() {
		return cliError(testharness.ExitContract, i18n.T(loc, "cli.support.doctor.err.failed"), nil)
	}
	return nil
}

func renderDoctorDocument(report doctorpkg.ExtendedReport, loc i18n.Locale) doctorDocument {
	checks := make([]doctorDocCheck, 0, len(report.Checks))
	for _, check := range report.Checks {
		hint := i18n.T(loc, check.HintKey)
		if check.Action != "" {
			hint += " — " + check.Action
		}
		checks = append(checks, doctorDocCheck{
			Code:   check.Code,
			Domain: string(check.Domain),
			Status: strings.ToLower(string(check.Status)),
			Hint:   hint,
			Action: check.Action,
		})
	}
	ghosts := report.GhostEnv
	if ghosts == nil {
		ghosts = []string{}
	}
	return doctorDocument{
		SchemaVersion: "2",
		Lang:          string(loc),
		Summary:       report.Summary(),
		GhostEnv:      ghosts,
		Checks:        checks,
	}
}

func envVal(name string) string {
	value, _ := os.LookupEnv(name)
	return strings.TrimSpace(value)
}

func statFact(path string) *doctorpkg.FileFact {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return nil
	}
	return &doctorpkg.FileFact{Exists: true, IsDir: info.IsDir(), Perm: uint32(info.Mode().Perm())}
}

func credentialConfigPath() string {
	if xdg := envVal("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "tanpopo", "config.yaml")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "tanpopo", "config.yaml")
}

func splitCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func sslModeOf(dsn string) string {
	idx := strings.Index(dsn, "sslmode=")
	if idx < 0 {
		return ""
	}
	rest := dsn[idx+len("sslmode="):]
	if end := strings.IndexAny(rest, "& \t"); end >= 0 {
		rest = rest[:end]
	}
	return strings.ToLower(strings.TrimSpace(rest))
}

func collectDoctorSnapshot(ctx context.Context, opts Options, fl doctorFlags, format string, loc i18n.Locale) doctorpkg.Snapshot {
	root := fl.root
	dbPath := envVal("TANPOPO_DB_PATH")
	if dbPath == "" {
		dbPath = filepath.Join(root, "tanpopo.db")
	}
	lockPath := envVal("TANPOPO_LOCK_FILE")
	if lockPath == "" {
		lockPath = filepath.Join(root, "tanpopo.lock")
	}
	lockPresent := false
	lockParseable := false
	if data, err := os.ReadFile(lockPath); err == nil {
		lockPresent = true
		if _, perr := lockfile.ParseBytes(data); perr == nil {
			lockParseable = true
		}
	}
	_, tzPresent := os.LookupEnv("TZ")
	masterKeyID := envVal("TANPOPO_MASTER_KEY_ID")
	if masterKeyID == "" {
		masterKeyID = "kek_v1"
	}
	masterPresent := false
	if kek, err := vault.LoadStaticKEKFromEnv(masterKeyID, os.LookupEnv); err == nil {
		masterPresent = true
		kek.Close()
	}
	pgDSN := envVal("TANPOPO_PG_DSN")
	pgDSNFilePath := strings.TrimSpace(fl.pgDSNFile)
	if pgDSNFilePath == "" {
		pgDSNFilePath = envVal("TANPOPO_PG_DSN_FILE")
	}
	present := map[string]bool{}
	for _, entry := range os.Environ() {
		name, _, found := strings.Cut(entry, "=")
		if found && strings.HasPrefix(name, "TANPOPO_") {
			present[name] = true
		}
	}
	registered := opts.DoctorRegisteredEnvs
	adminURLValue := envVal("TANPOPO_URL")
	if opts.AdminURLFlag != nil && strings.TrimSpace(*opts.AdminURLFlag) != "" {
		adminURLValue = strings.TrimSpace(*opts.AdminURLFlag)
	}
	urls := make([]string, 0, 8)
	for _, name := range []string{"TANPOPO_URL", "TANPOPO_OTLP_ENDPOINT", "TANPOPO_OTLP_TRACES_ENDPOINT",
		"TANPOPO_OTLP_METRICS_ENDPOINT", "TANPOPO_OTLP_LOGS_ENDPOINT",
		"TANPOPO_MARKETPLACE_INDEX_URL", "TANPOPO_MARKETPLACE_REVOCATIONS_URL"} {
		if value := envVal(name); value != "" {
			urls = append(urls, value)
		}
	}
	if adminURLValue != "" {
		urls = append(urls, adminURLValue)
	}
	bootstrapPath := envVal("TANPOPO_BOOTSTRAP_TOKEN_FILE")
	if bootstrapPath == "" {
		bootstrapPath = filepath.Join(root, "bootstrap.token")
	}
	dbParentPresent := false
	if info, err := os.Stat(filepath.Dir(dbPath)); err == nil && info.IsDir() {
		dbParentPresent = true
	}
	dataFact := statFact(root)
	fileFacts := map[string]doctorpkg.FileFact{}
	if dataFact != nil {
		fileFacts[root] = *dataFact
	}
	snap := doctorpkg.Snapshot{
		Now:                 time.Now().UTC(),
		ExpectedTime:        expectedTimeValue(fl),
		ListenAddr:          envOrDefault("TANPOPO_LISTEN_ADDR", "127.0.0.1:8080"),
		AdminListenAddr:     envVal("TANPOPO_ADMIN_LISTEN_ADDR"),
		MetricsListen:       envOrDefault("TANPOPO_METRICS_LISTEN", "127.0.0.1:9090"),
		StorageEngine:       envVal("TANPOPO_STORAGE_ENGINE"),
		DBPath:              dbPath,
		DataDir:             root,
		LockfilePath:        lockPath,
		PgDSNPresent:        pgDSN != "",
		PgDSNFile:           statFact(pgDSNFilePath),
		PgSSLMode:           sslModeOf(pgDSN),
		MasterKeyID:         masterKeyID,
		MasterKeyPresent:    masterPresent,
		MasterKeyFile:       statFact(envVal("TANPOPO_MASTER_KEY_FILE")),
		KMSURI:              envVal("TANPOPO_KMS_URI"),
		WitnessURI:          envOrDefault("TANPOPO_TOMBSTONE_WITNESS_URI", "file://data/witness"),
		AnchorURI:           envOrDefault("TANPOPO_WITNESS_ANCHOR_URI", "file://data/witness.anchor"),
		WitnessGenesisKeys:  len(splitCSV(envVal("TANPOPO_WITNESS_GENESIS_PUBKEYS"))),
		ValkeyAddrs:         splitCSV(envVal("TANPOPO_VALKEY_ADDRS")),
		ValkeyTLS:           envVal("TANPOPO_VALKEY_REQUIRE_TLS") == "true",
		ValkeyPasswordFile:  statFact(envVal("TANPOPO_VALKEY_PASSWORD_FILE")),
		DisableValkeyPubsub: envVal("TANPOPO_DISABLE_VALKEY_PUBSUB") == "true",
		LockfilePresent:     lockPresent,
		LockfileParseable:   lockParseable,
		PluginsDir:          envOrDefault("TANPOPO_PLUGINS_DIR", filepath.Join(root, "plugins")),
		MaxRelaxedTrust:     envVal("TANPOPO_MAX_RELAXED_PLUGIN_TRUST"),
		SidecarEnabled:      envVal("TANPOPO_RUNTIME_SIDECAR_ENABLED") == "true",
		SidecarSocketDir:    envVal("TANPOPO_SIDECAR_SOCKET_DIR"),
		Offline:             envVal("TANPOPO_OFFLINE") == "true",
		MarketplaceIndexURL: envVal("TANPOPO_MARKETPLACE_INDEX_URL"),
		FIPSCheckRequested:  fl.checkFIPS,
		FIPS140Env:          envVal("GOFIPS140"),
		URLs:                urls,
		AdminURL:            adminURLValue,
		RegisteredEnvs:      registered,
		PresentEnvs:         present,
		OutputFormat:        format,
		Lang:                string(loc),
		ProfileSelected:     envVal("TANPOPO_PROFILE") != "",
		CredentialFile:      statFact(credentialConfigPath()),
		BootstrapTokenFile:  statFact(bootstrapPath),
		FileFacts:           fileFacts,
		DBParentPresent:     dbParentPresent,
	}
	if tzPresent {
		snap.TimeZone = envVal("TZ")
	}
	if fl.liveProbe {
		snap.LiveProbe = probeLiveDoctor(ctx, opts)
	}
	return snap
}

func expectedTimeValue(fl doctorFlags) string {
	if value := strings.TrimSpace(fl.expectedTime); value != "" {
		return value
	}
	return envVal("TANPOPO_EXPECTED_TIME")
}

func envOrDefault(name, fallback string) string {
	if value := envVal(name); value != "" {
		return value
	}
	return fallback
}

func probeLiveDoctor(ctx context.Context, opts Options) *doctorpkg.LiveFacts {
	base := envVal("TANPOPO_URL")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	facts := &doctorpkg.LiveFacts{Liveness: "unavailable", Readiness: "unavailable"}
	target, err := url.Parse(base)
	if err != nil || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" ||
		(target.Scheme != "http" && target.Scheme != "https") || !liveLoopbackHost(target.Hostname()) {
		facts.Liveness = "not_probed_nonlocal"
		facts.Readiness = "not_probed_nonlocal"
		return facts
	}
	client := opts.HTTPClient
	if client == nil {
		port := target.Port()
		if port == "" {
			if target.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		portNumber, perr := strconv.Atoi(port)
		if perr != nil {
			return facts
		}
		policy := egress.Policy{AllowedHosts: []string{target.Host}, AllowedPorts: []int{portNumber}, RequireTLS: target.Scheme == "https"}
		host := target.Hostname()
		if strings.EqualFold(host, "localhost") {
			policy.AllowPrivateIP = true
			policy.AllowedCIDRs = []string{"127.0.0.0/8", "::1/128"}
		} else if ip, perr := netip.ParseAddr(host); perr == nil && ip.IsLoopback() {
			policy.AllowPrivateIP = true
			if ip.Is4() {
				policy.AllowedCIDRs = []string{netip.PrefixFrom(ip, 32).String()}
			} else {
				policy.AllowedCIDRs = []string{netip.PrefixFrom(ip, 128).String()}
			}
		}
		guarded, gerr := egress.NewGuardedHTTPClient(egress.ClientConfig{Policy: policy, Timeout: time.Second, MaxRedirects: -1, DenyCrossOriginRedirects: true})
		if gerr != nil {
			return facts
		}
		client = guarded
	}
	for _, probe := range []struct {
		name string
		path string
	}{
		{"liveness", "/healthz"},
		{"readiness", "/readyz"},
	} {
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		req, rerr := http.NewRequestWithContext(probeCtx, http.MethodGet, strings.TrimRight(base, "/")+probe.path, nil)
		status := "unavailable"
		if rerr == nil {
			if resp, derr := client.Do(req); derr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					status = "ok"
				} else if resp.StatusCode == http.StatusServiceUnavailable && probe.name == "readiness" {
					status = "not_ready"
				}
			}
		}
		cancel()
		if probe.name == "liveness" {
			facts.Liveness = status
		} else {
			facts.Readiness = status
		}
	}
	return facts
}

func liveLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
