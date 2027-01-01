// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package doctor

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// TP-IMP-0093 (FEAT-119/BR-119-02): deterministic, 100% offline extended
// infrastructure doctor. The 8-check legacy Run contract is preserved
// unchanged for internal/cli/support; RunExtended is additive. All checks
// are pure functions over an injected Snapshot so evaluation is hermetic
// and never emits secret values (env values are never copied to output).

// Domain groups extended diagnostic codes per DOM-20 §5.1.
type Domain string

const (
	DomainCLK Domain = "CLK"
	DomainNET Domain = "NET"
	DomainDB  Domain = "DB"
	DomainKMS Domain = "KMS"
	DomainWIT Domain = "WIT"
	DomainVK  Domain = "VK"
	DomainEXT Domain = "EXT"
	DomainCFG Domain = "CFG"
)

// FileFact is a stat-only snapshot of one configured file. Perm holds
// permission bits (e.g. 0o644) when Exists is true.
type FileFact struct {
	Exists bool   `json:"exists"`
	IsDir  bool   `json:"is_dir,omitempty"`
	Perm   uint32 `json:"perm,omitempty"`
}

// LiveFacts carries optional loopback probe outcomes (only collected when
// the operator passes doctor --live-probe).
type LiveFacts struct {
	Liveness  string
	Readiness string
}

// Snapshot is the complete offline input surface for RunExtended. Secret
// env values may be present in EnvValues for collector convenience but are
// never read into check output; ghost detection uses PresentEnvs keys only.
type Snapshot struct {
	Now          time.Time
	ExpectedTime string
	TimeZone     string

	ListenAddr      string
	AdminListenAddr string
	MetricsListen   string

	StorageEngine string
	DBPath        string
	DataDir       string
	LockfilePath  string

	PgDSNPresent bool
	PgDSNFile    *FileFact
	PgSSLMode    string

	MasterKeyID      string
	MasterKeyPresent bool
	MasterKeyFile    *FileFact
	KMSURI           string

	WitnessURI         string
	AnchorURI          string
	WitnessGenesisKeys int

	ValkeyAddrs         []string
	ValkeyTLS           bool
	ValkeyPasswordFile  *FileFact
	DisableValkeyPubsub bool

	LockfilePresent     bool
	LockfileParseable   bool
	PluginsDir          string
	MaxRelaxedTrust     string
	SidecarEnabled      bool
	SidecarSocketDir    string
	Offline             bool
	MarketplaceIndexURL string

	FIPSCheckRequested bool
	FIPS140Env         string

	URLs               []string
	AdminURL           string
	RegisteredEnvs     map[string]bool
	PresentEnvs        map[string]bool
	EnvValues          map[string]string
	OutputFormat       string
	Lang               string
	ProfileSelected    bool
	CredentialFile     *FileFact
	BootstrapTokenFile *FileFact
	FileFacts          map[string]FileFact
	DBParentPresent    bool
	LiveProbe          *LiveFacts
}

// ExtendedCheck is one diagnostic code outcome. HintKey localizes the
// per-domain remediation guidance at render time (internal/pkg/i18n);
// Action carries the language-neutral operator remedy for this code.
type ExtendedCheck struct {
	Code    string `json:"code"`
	Domain  Domain `json:"domain"`
	Status  Status `json:"status"`
	HintKey string `json:"hint_key"`
	Action  string `json:"action,omitempty"`
}

// ExtendedSummary counts extended check outcomes.
type ExtendedSummary struct {
	Pass    int `json:"pass"`
	Warn    int `json:"warn"`
	Fail    int `json:"fail"`
	Skipped int `json:"skipped"`
	Total   int `json:"total"`
}

// ExtendedReport is the full extended doctor result.
type ExtendedReport struct {
	Checks   []ExtendedCheck `json:"checks"`
	GhostEnv []string        `json:"ghost_env"`
}

// HasFailures reports whether any extended check failed.
func (r ExtendedReport) HasFailures() bool {
	for _, check := range r.Checks {
		if check.Status == StatusFail {
			return true
		}
	}
	return false
}

// Summary tallies check outcomes.
func (r ExtendedReport) Summary() ExtendedSummary {
	summary := ExtendedSummary{Total: len(r.Checks)}
	for _, check := range r.Checks {
		switch check.Status {
		case StatusPass:
			summary.Pass++
		case StatusWarn:
			summary.Warn++
		case StatusFail:
			summary.Fail++
		case StatusSkipped:
			summary.Skipped++
		}
	}
	return summary
}

func extCheck(code string, domain Domain, status Status) ExtendedCheck {
	return ExtendedCheck{
		Code:    code,
		Domain:  domain,
		Status:  status,
		HintKey: "cli.doctor.hint.domain." + strings.ToLower(string(domain)),
		Action:  doctorAction(code),
	}
}

// doctorAction maps each code to its terse operator remedy (commands and
// env assignments are language-neutral and need no translation).
func doctorAction(code string) string {
	if action, ok := doctorActions[code]; ok {
		return action
	}
	return ""
}

var doctorActions = map[string]string{
	"DOC-CLK-01": "export TANPOPO_EXPECTED_TIME=<RFC3339 now>",
	"DOC-CLK-02": "fix TANPOPO_EXPECTED_TIME format (RFC3339)",
	"DOC-CLK-03": "sync system clock (NTP) and re-check",
	"DOC-CLK-04": "export TZ=<IANA zone>",
	"DOC-NET-01": "set TANPOPO_LISTEN_ADDR=host:port",
	"DOC-NET-02": "use port >= 1024 or run privileged",
	"DOC-NET-03": "export TANPOPO_ADMIN_LISTEN_ADDR=127.0.0.1:<port>",
	"DOC-NET-04": "choose a distinct admin-listen port",
	"DOC-NET-05": "bind admin-listen to loopback/private (or restrict by policy)",
	"DOC-NET-06": "set TANPOPO_METRICS_LISTEN=off or host:port",
	"DOC-NET-07": "choose a distinct metrics port",
	"DOC-NET-08": "start the service / check --admin-url",
	"DOC-NET-09": "check dependency readiness (DB, vault)",
	"DOC-DB-01":  "set TANPOPO_STORAGE_ENGINE=sqlite|postgres",
	"DOC-DB-02":  "set TANPOPO_DB_PATH or --data-dir",
	"DOC-DB-03":  "set TANPOPO_PG_DSN_FILE (0600) or TANPOPO_PG_DSN",
	"DOC-DB-04":  "chmod 0600 <pg-dsn-file>",
	"DOC-DB-05":  "set sslmode=require (or verify-full) in TANPOPO_PG_DSN",
	"DOC-DB-06":  "create data dir (serve creates it on boot)",
	"DOC-DB-07":  "create the DB parent directory",
	"DOC-KMS-01": "set TANPOPO_MASTER_KEY_ID (default kek_v1)",
	"DOC-KMS-02": "set TANPOPO_MASTER_KEY_FILE (0600) or TANPOPO_MASTER_KEY",
	"DOC-KMS-03": "chmod 0600 <master-key-file>",
	"DOC-KMS-04": "use a kms://, vault://, or cloud KMS URI",
	"DOC-KMS-05": "rebuild with GOFIPS140=v1.0.0",
	"DOC-WIT-01": "set TANPOPO_TOMBSTONE_WITNESS_URI",
	"DOC-WIT-02": "use a file:// or s3:// witness URI",
	"DOC-WIT-03": "set TANPOPO_WITNESS_ANCHOR_URI",
	"DOC-WIT-04": "choose a distinct anchor URI",
	"DOC-WIT-05": "set TANPOPO_WITNESS_GENESIS_PUBKEYS",
	"DOC-VK-01":  "set TANPOPO_VALKEY_ADDRS (or single-node sqlite mode)",
	"DOC-VK-02":  "set TANPOPO_VALKEY_REQUIRE_TLS=true",
	"DOC-VK-03":  "chmod 0600 <valkey-password-file>",
	"DOC-VK-04":  "unset TANPOPO_DISABLE_VALKEY_PUBSUB (polling only)",
	"DOC-EXT-01": "generate the plugin lockfile",
	"DOC-EXT-02": "regenerate the plugin lockfile",
	"DOC-EXT-03": "set TANPOPO_PLUGINS_DIR",
	"DOC-EXT-04": "set TANPOPO_MAX_RELAXED_PLUGIN_TRUST=OFFICIAL|TRUSTED|VERIFIED|UNVERIFIED",
	"DOC-EXT-05": "set TANPOPO_SIDECAR_SOCKET_DIR",
	"DOC-EXT-06": "unset TANPOPO_MARKETPLACE_INDEX_URL or TANPOPO_OFFLINE=false",
	"DOC-CFG-01": "remove or register ghost env vars (see ghost_env)",
	"DOC-CFG-02": "remove the duplicated /v1/v1 segment from the URL",
	"DOC-CFG-03": "use an https:// admin URL off-loopback",
	"DOC-CFG-04": "chmod 0600 ~/.config/tanpopo/config.yaml",
	"DOC-CFG-05": "chmod 0600 <bootstrap-token-file>",
	"DOC-CFG-06": "use --output table|json|yaml",
	"DOC-CFG-07": "use a supported --lang value",
	"DOC-CFG-08": "run tanpopo login --profile <name>",
}

func permStatus(fact *FileFact) Status {
	if fact == nil || !fact.Exists {
		return StatusSkipped
	}
	if fact.Perm&0o077 != 0 {
		return StatusFail
	}
	return StatusPass
}

func parseHostPort(address string) (string, int, bool) {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(address))
	if err != nil {
		return "", 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 0 || port > 65535 {
		return "", 0, false
	}
	return host, port, true
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func isLoopbackOrPrivateHost(host string) bool {
	if isLoopbackHost(host) {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsPrivate()
}

func isUnspecifiedHost(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}

func hasV1Duplication(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	segments := strings.Split(parsed.EscapedPath(), "/")
	for i := 1; i < len(segments); i++ {
		if segments[i-1] == "v1" && segments[i] == "v1" {
			return true
		}
	}
	return false
}

func clkChecks(snap Snapshot) []ExtendedCheck {
	set := StatusPass
	{
		if strings.TrimSpace(snap.ExpectedTime) == "" {
			set = StatusWarn
		}
	}
	parseable := StatusSkipped
	skew := StatusSkipped
	if strings.TrimSpace(snap.ExpectedTime) != "" {
		if expected, err := time.Parse(time.RFC3339, strings.TrimSpace(snap.ExpectedTime)); err != nil {
			parseable = StatusFail
		} else {
			parseable = StatusPass
			now := snap.Now
			if now.IsZero() {
				now = time.Now()
			}
			delta := now.Sub(expected)
			if delta > 5*time.Second || delta < -5*time.Second {
				skew = StatusFail
			} else {
				skew = StatusPass
			}
		}
	}
	tz := StatusWarn
	if strings.TrimSpace(snap.TimeZone) != "" {
		tz = StatusPass
	}
	return []ExtendedCheck{
		extCheck("DOC-CLK-01", DomainCLK, set),
		extCheck("DOC-CLK-02", DomainCLK, parseable),
		extCheck("DOC-CLK-03", DomainCLK, skew),
		extCheck("DOC-CLK-04", DomainCLK, tz),
	}
}

func netChecks(snap Snapshot) []ExtendedCheck {
	listenStatus := StatusFail
	listenPrivileged := StatusSkipped
	if _, port, ok := parseHostPort(snap.ListenAddr); ok {
		listenStatus = StatusPass
		if port < 1024 {
			listenPrivileged = StatusWarn
		} else {
			listenPrivileged = StatusPass
		}
	}
	adminSet := StatusPass
	if strings.TrimSpace(snap.AdminListenAddr) == "" {
		adminSet = StatusWarn
	}
	adminDistinct := StatusSkipped
	adminBind := StatusSkipped
	if strings.TrimSpace(snap.AdminListenAddr) != "" {
		if strings.TrimSpace(snap.AdminListenAddr) == strings.TrimSpace(snap.ListenAddr) {
			adminDistinct = StatusFail
		} else {
			adminDistinct = StatusPass
		}
		if host, _, ok := parseHostPort(snap.AdminListenAddr); !ok {
			adminBind = StatusFail
		} else if isUnspecifiedHost(host) {
			adminBind = StatusWarn
		} else if isLoopbackOrPrivateHost(host) {
			adminBind = StatusPass
		} else {
			adminBind = StatusFail
		}
	}
	metrics := StatusSkipped
	metricsDistinct := StatusSkipped
	if strings.TrimSpace(snap.MetricsListen) != "" {
		if strings.EqualFold(strings.TrimSpace(snap.MetricsListen), "off") {
			metrics = StatusPass
		} else if _, _, ok := parseHostPort(snap.MetricsListen); !ok {
			metrics = StatusFail
		} else {
			metrics = StatusPass
			_, metricsPort, _ := parseHostPort(snap.MetricsListen)
			if _, adminPort, ok := parseHostPort(snap.AdminListenAddr); ok && adminPort == metricsPort {
				metricsDistinct = StatusFail
			} else {
				metricsDistinct = StatusPass
			}
		}
	}
	liveness := StatusSkipped
	readiness := StatusSkipped
	if snap.LiveProbe != nil {
		if snap.LiveProbe.Liveness == "ok" {
			liveness = StatusPass
		} else {
			liveness = StatusFail
		}
		if snap.LiveProbe.Readiness == "ok" {
			readiness = StatusPass
		} else {
			readiness = StatusFail
		}
	}
	return []ExtendedCheck{
		extCheck("DOC-NET-01", DomainNET, listenStatus),
		extCheck("DOC-NET-02", DomainNET, listenPrivileged),
		extCheck("DOC-NET-03", DomainNET, adminSet),
		extCheck("DOC-NET-04", DomainNET, adminDistinct),
		extCheck("DOC-NET-05", DomainNET, adminBind),
		extCheck("DOC-NET-06", DomainNET, metrics),
		extCheck("DOC-NET-07", DomainNET, metricsDistinct),
		extCheck("DOC-NET-08", DomainNET, liveness),
		extCheck("DOC-NET-09", DomainNET, readiness),
	}
}

func dbChecks(snap Snapshot) []ExtendedCheck {
	engine := strings.ToLower(strings.TrimSpace(snap.StorageEngine))
	engineValid := StatusPass
	if engine != "" && engine != "sqlite" && engine != "postgres" && engine != "auto" {
		engineValid = StatusFail
	}
	sqlitePath := StatusSkipped
	if engine != "postgres" {
		if strings.TrimSpace(snap.DBPath) != "" {
			sqlitePath = StatusPass
		} else {
			sqlitePath = StatusWarn
		}
	}
	pgPresent := StatusSkipped
	switch {
	case engine == "postgres":
		if snap.PgDSNPresent || (snap.PgDSNFile != nil && snap.PgDSNFile.Exists) {
			pgPresent = StatusPass
		} else {
			pgPresent = StatusFail
		}
	case engine == "sqlite":
		pgPresent = StatusSkipped
	default:
		if snap.PgDSNPresent || (snap.PgDSNFile != nil && snap.PgDSNFile.Exists) {
			pgPresent = StatusPass
		}
	}
	sslmode := StatusSkipped
	if snap.PgDSNPresent || (snap.PgDSNFile != nil && snap.PgDSNFile.Exists) {
		switch strings.ToLower(strings.TrimSpace(snap.PgSSLMode)) {
		case "require", "verify-ca", "verify-full":
			sslmode = StatusPass
		default:
			sslmode = StatusWarn
		}
	}
	dataDir := StatusWarn
	if fact, ok := snap.FileFacts[strings.TrimSpace(snap.DataDir)]; ok && fact.Exists && fact.IsDir {
		dataDir = StatusPass
	}
	dbParent := StatusWarn
	if snap.DBParentPresent {
		dbParent = StatusPass
	}
	return []ExtendedCheck{
		extCheck("DOC-DB-01", DomainDB, engineValid),
		extCheck("DOC-DB-02", DomainDB, sqlitePath),
		extCheck("DOC-DB-03", DomainDB, pgPresent),
		extCheck("DOC-DB-04", DomainDB, permStatus(snap.PgDSNFile)),
		extCheck("DOC-DB-05", DomainDB, sslmode),
		extCheck("DOC-DB-06", DomainDB, dataDir),
		extCheck("DOC-DB-07", DomainDB, dbParent),
	}
}

func kmsChecks(snap Snapshot) []ExtendedCheck {
	keyID := StatusWarn
	if strings.TrimSpace(snap.MasterKeyID) != "" {
		keyID = StatusPass
	}
	material := StatusFail
	if snap.MasterKeyPresent {
		material = StatusPass
	}
	kmsScheme := StatusPass
	if uri := strings.TrimSpace(snap.KMSURI); uri != "" {
		lower := strings.ToLower(uri)
		switch {
		case strings.HasPrefix(lower, "kms://"), strings.HasPrefix(lower, "vault://"),
			strings.HasPrefix(lower, "aws-kms://"), strings.HasPrefix(lower, "gcp-kms://"),
			strings.HasPrefix(lower, "azure-kms://"), strings.HasPrefix(lower, "pkcs11:"):
		default:
			kmsScheme = StatusFail
		}
	}
	fips := StatusSkipped
	if snap.FIPSCheckRequested {
		if strings.TrimSpace(snap.FIPS140Env) == "v1.0.0" {
			fips = StatusPass
		} else {
			fips = StatusWarn
		}
	}
	return []ExtendedCheck{
		extCheck("DOC-KMS-01", DomainKMS, keyID),
		extCheck("DOC-KMS-02", DomainKMS, material),
		extCheck("DOC-KMS-03", DomainKMS, permStatus(snap.MasterKeyFile)),
		extCheck("DOC-KMS-04", DomainKMS, kmsScheme),
		extCheck("DOC-KMS-05", DomainKMS, fips),
	}
}

func witChecks(snap Snapshot) []ExtendedCheck {
	witnessSet := StatusWarn
	if strings.TrimSpace(snap.WitnessURI) != "" {
		witnessSet = StatusPass
	}
	witnessScheme := StatusSkipped
	if uri := strings.TrimSpace(snap.WitnessURI); uri != "" {
		lower := strings.ToLower(uri)
		if strings.HasPrefix(lower, "file://") || strings.HasPrefix(lower, "s3://") {
			witnessScheme = StatusPass
		} else {
			witnessScheme = StatusFail
		}
	}
	anchorSet := StatusWarn
	if strings.TrimSpace(snap.AnchorURI) != "" {
		anchorSet = StatusPass
	}
	distinct := StatusSkipped
	if strings.TrimSpace(snap.WitnessURI) != "" && strings.TrimSpace(snap.AnchorURI) != "" {
		if strings.TrimSpace(snap.WitnessURI) == strings.TrimSpace(snap.AnchorURI) {
			distinct = StatusFail
		} else {
			distinct = StatusPass
		}
	}
	genesis := StatusWarn
	if snap.WitnessGenesisKeys > 0 {
		genesis = StatusPass
	}
	return []ExtendedCheck{
		extCheck("DOC-WIT-01", DomainWIT, witnessSet),
		extCheck("DOC-WIT-02", DomainWIT, witnessScheme),
		extCheck("DOC-WIT-03", DomainWIT, anchorSet),
		extCheck("DOC-WIT-04", DomainWIT, distinct),
		extCheck("DOC-WIT-05", DomainWIT, genesis),
	}
}

func vkChecks(snap Snapshot) []ExtendedCheck {
	configured := StatusWarn
	if len(snap.ValkeyAddrs) > 0 {
		configured = StatusPass
	}
	tls := StatusSkipped
	if len(snap.ValkeyAddrs) > 0 {
		tls = StatusPass
		for _, addr := range snap.ValkeyAddrs {
			host, _, ok := parseHostPort(strings.TrimSpace(addr))
			if !ok {
				tls = StatusFail
				break
			}
			if !isLoopbackHost(host) && !snap.ValkeyTLS {
				tls = StatusFail
				break
			}
		}
	}
	pubsub := StatusPass
	if snap.DisableValkeyPubsub {
		pubsub = StatusWarn
	}
	return []ExtendedCheck{
		extCheck("DOC-VK-01", DomainVK, configured),
		extCheck("DOC-VK-02", DomainVK, tls),
		extCheck("DOC-VK-03", DomainVK, permStatus(snap.ValkeyPasswordFile)),
		extCheck("DOC-VK-04", DomainVK, pubsub),
	}
}

func extChecks(snap Snapshot) []ExtendedCheck {
	lockPresent := StatusWarn
	if snap.LockfilePresent {
		lockPresent = StatusPass
	}
	lockParseable := StatusSkipped
	if snap.LockfilePresent {
		if snap.LockfileParseable {
			lockParseable = StatusPass
		} else {
			lockParseable = StatusFail
		}
	}
	pluginsDir := StatusWarn
	if strings.TrimSpace(snap.PluginsDir) != "" {
		pluginsDir = StatusPass
	}
	trust := StatusPass
	switch strings.ToUpper(strings.TrimSpace(snap.MaxRelaxedTrust)) {
	case "", "OFFICIAL", "TRUSTED", "VERIFIED", "UNVERIFIED":
	default:
		trust = StatusFail
	}
	sidecar := StatusSkipped
	if snap.SidecarEnabled {
		if strings.TrimSpace(snap.SidecarSocketDir) != "" {
			sidecar = StatusPass
		} else {
			sidecar = StatusFail
		}
	}
	fence := StatusPass
	if snap.Offline && strings.TrimSpace(snap.MarketplaceIndexURL) != "" {
		fence = StatusFail
	}
	return []ExtendedCheck{
		extCheck("DOC-EXT-01", DomainEXT, lockPresent),
		extCheck("DOC-EXT-02", DomainEXT, lockParseable),
		extCheck("DOC-EXT-03", DomainEXT, pluginsDir),
		extCheck("DOC-EXT-04", DomainEXT, trust),
		extCheck("DOC-EXT-05", DomainEXT, sidecar),
		extCheck("DOC-EXT-06", DomainEXT, fence),
	}
}

var supportedDoctorLangs = map[string]bool{
	"": true, "auto": true, "en": true, "zh-Hans": true, "zh-Hant": true,
	"de": true, "es": true, "fr": true, "id": true, "it": true, "ja": true,
	"ko": true, "pt": true, "ru": true, "th": true, "tr": true, "vi": true,
}

func cfgChecks(snap Snapshot, ghosts []string) []ExtendedCheck {
	ghost := StatusSkipped
	if snap.RegisteredEnvs != nil {
		if len(ghosts) == 0 {
			ghost = StatusPass
		} else {
			ghost = StatusFail
		}
	}
	dup := StatusPass
	for _, raw := range snap.URLs {
		if hasV1Duplication(raw) {
			dup = StatusFail
			break
		}
	}
	adminURL := StatusSkipped
	if target := strings.TrimSpace(snap.AdminURL); target != "" {
		parsed, err := url.Parse(target)
		switch {
		case err != nil || parsed.Host == "":
			adminURL = StatusFail
		case parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()):
			adminURL = StatusFail
		case parsed.Scheme != "http" && parsed.Scheme != "https":
			adminURL = StatusFail
		default:
			adminURL = StatusPass
		}
	}
	output := StatusPass
	switch strings.ToLower(strings.TrimSpace(snap.OutputFormat)) {
	case "", "table", "json", "yaml":
	default:
		output = StatusFail
	}
	lang := StatusPass
	if !supportedDoctorLangs[strings.TrimSpace(snap.Lang)] {
		lang = StatusFail
	}
	profile := StatusSkipped
	if snap.ProfileSelected {
		if snap.CredentialFile != nil && snap.CredentialFile.Exists {
			profile = StatusPass
		} else {
			profile = StatusWarn
		}
	}
	return []ExtendedCheck{
		extCheck("DOC-CFG-01", DomainCFG, ghost),
		extCheck("DOC-CFG-02", DomainCFG, dup),
		extCheck("DOC-CFG-03", DomainCFG, adminURL),
		extCheck("DOC-CFG-04", DomainCFG, permStatus(snap.CredentialFile)),
		extCheck("DOC-CFG-05", DomainCFG, permStatus(snap.BootstrapTokenFile)),
		extCheck("DOC-CFG-06", DomainCFG, output),
		extCheck("DOC-CFG-07", DomainCFG, lang),
		extCheck("DOC-CFG-08", DomainCFG, profile),
	}
}

func ghostEnvs(snap Snapshot) []string {
	if snap.RegisteredEnvs == nil {
		return nil
	}
	ghosts := make([]string, 0)
	for name := range snap.PresentEnvs {
		if !snap.RegisteredEnvs[name] {
			ghosts = append(ghosts, name)
		}
	}
	for i := 1; i < len(ghosts); i++ {
		for j := i; j > 0 && ghosts[j] < ghosts[j-1]; j-- {
			ghosts[j], ghosts[j-1] = ghosts[j-1], ghosts[j]
		}
	}
	return ghosts
}

// RunExtended evaluates all 48 extended diagnostic codes offline in fixed
// domain order. A canceled context marks every check SKIPPED.
func RunExtended(ctx context.Context, snap Snapshot) ExtendedReport {
	ghosts := ghostEnvs(snap)
	checks := make([]ExtendedCheck, 0, 48)
	checks = append(checks, clkChecks(snap)...)
	checks = append(checks, netChecks(snap)...)
	checks = append(checks, dbChecks(snap)...)
	checks = append(checks, kmsChecks(snap)...)
	checks = append(checks, witChecks(snap)...)
	checks = append(checks, vkChecks(snap)...)
	checks = append(checks, extChecks(snap)...)
	checks = append(checks, cfgChecks(snap, ghosts)...)
	if ctx.Err() != nil {
		for i := range checks {
			checks[i].Status = StatusSkipped
		}
	}
	if ghosts == nil {
		ghosts = []string{}
	}
	return ExtendedReport{Checks: checks, GhostEnv: ghosts}
}
