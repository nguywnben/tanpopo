// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package envregistry

// TP-IMP-0093 (DOC-12 §2, BR-123-02, AC-123-02): single source of truth
// for every TANPOPO_* environment read in cmd/ + internal/. The AST
// walker below fails closed on unregistered reads (direct Getenv and
// helper-mediated alike), unlisted non-read mentions, and CLI entries
// whose flag is not actually wired. Claims are precise per Tech Lead
// ruling Q1: the gate proves registry completeness and argv-secret
// refusal discipline, not completed DOC-12 §2 table flag parity.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Class distinguishes flag-wired envs from env-only internal reads.
type Class string

const (
	ClassCLI      Class = "CLI"
	ClassInternal Class = "INTERNAL-ENVONLY"
)

// Entry is one registered environment variable.
type Entry struct {
	Env           string
	Class         Class
	Flag          string
	Command       string
	Secret        bool
	Reserved      bool
	FileVariantOf string
	Reason        string
}

// Mention records an env name appearing only in non-read literals.
type Mention struct {
	Env    string
	Reason string
}

// Entries is the complete DOC-12 §2 registry (sorted by Env).
var Entries = []Entry{
	{Env: "TANPOPO_A2A_ENABLED", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_ADMIN_LISTEN_ADDR", Class: ClassCLI, Flag: "admin-listen", Command: "serve", Reason: "Flag --admin-listen wired (serve); flag > env > default."},
	{Env: "TANPOPO_ADMIN_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_ALLOWED_ORIGINS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_API_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/cli/bundle: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_AUDIT_RETENTION_DAYS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_BOOTSTRAP_TOKEN_FILE", Class: ClassCLI, Flag: "bootstrap-token-file", Command: "init", Reason: "Flag --bootstrap-token-file wired (init); flag > env > default."},
	{Env: "TANPOPO_BUNDLE_OCI_MIRROR_ROOT", Class: ClassCLI, Flag: "bundle-oci-mirror-root", Command: "serve", Reason: "Flag --bundle-oci-mirror-root wired (serve); flag > env > default."},
	{Env: "TANPOPO_CAPSULE_RECIPIENT_KEM_SUITE", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_CAPSULE_RECIPIENT_KEY_ID", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/admin/http: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_CHATOPS_SLACK_SIGNING_SECRET", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/admin/http: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_CHATOPS_TEAMS_APP_ID", Class: ClassInternal, Reason: "Env-only read by internal/notification (TeamsVerifierFromEnv Bot Framework audience/app id; unset leaves Teams verifier unwired and callbacks fail closed); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed)."},
	{Env: "TANPOPO_CHATOPS_TEAMS_JWKS_URI", Class: ClassInternal, Reason: "Env-only read by internal/notification (TeamsVerifierFromEnv https JWKS override; defaults to Microsoft discovery keys); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed)."},
	{Env: "TANPOPO_CHATOPS_TEAMS_TENANT_ID", Class: ClassInternal, Reason: "Env-only read by internal/notification (TeamsVerifierFromEnv tenant issuer/JWKS derivation when JWKS URI unset); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed)."},
	{Env: "TANPOPO_CONFIG", Class: ClassCLI, Flag: "config", Command: "cli", Reason: "Flag --config wired (cli); flag > env > default."},
	{Env: "TANPOPO_CONFIG_DIR", Class: ClassInternal, Reason: "Env-only read by internal/cli/remote; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_CONFIG_FILE", Class: ClassInternal, FileVariantOf: "TANPOPO_CONFIG", Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_DATA_DIR", Class: ClassCLI, Flag: "data-dir", Command: "serve", Reason: "Flag --data-dir wired (serve); flag > env > default."},
	{Env: "TANPOPO_DB_PATH", Class: ClassCLI, Flag: "db", Command: "serve", Reason: "Flag --db wired (serve); flag > env > default."},
	{Env: "TANPOPO_DISABLE_VALKEY_PUBSUB", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_DRAIN_TIMEOUT", Class: ClassCLI, Flag: "drain-timeout", Command: "serve", Reason: "Flag --drain-timeout wired (serve); flag > env > default."},
	{Env: "TANPOPO_ENTRA_ALLOWED_TOKEN_ENDPOINTS", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/broker: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_ENTRA_TOKEN_ENDPOINT", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_ENV", Class: ClassCLI, Flag: "env", Command: "global", Reason: "Flag --env wired (global); flag > env > default."},
	{Env: "TANPOPO_EU_AI_ACT_HIGH_RISK", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_EXPECTED_TIME", Class: ClassCLI, Flag: "expected-time", Command: "doctor", Reason: "Flag --expected-time wired (doctor); flag > env > default."},
	{Env: "TANPOPO_EXTENSION_SOURCE_HOSTS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_HOST", Class: ClassInternal, Reason: "Env-only read by internal/ingress/realtime; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_KMS_AWS_ACCESS_KEY_ID", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_KMS_AWS_REGION", Class: ClassInternal, Reason: "Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_KMS_AWS_SECRET_ACCESS_KEY", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_KMS_AWS_SESSION_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_KMS_GCP_ACCESS_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_KMS_URI", Class: ClassInternal, Reason: "Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_KMS_VAULT_ADDR", Class: ClassInternal, Reason: "Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_KMS_VAULT_MOUNT", Class: ClassInternal, Reason: "Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_KMS_VAULT_NAMESPACE", Class: ClassInternal, Reason: "Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_KMS_VAULT_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_LANG", Class: ClassCLI, Flag: "lang", Command: "global", Reason: "Flag --lang wired (global); flag > env > default."},
	{Env: "TANPOPO_LISTEN_ADDR", Class: ClassCLI, Flag: "listen", Command: "serve", Reason: "Flag --listen wired (serve); flag > env > default."},
	{Env: "TANPOPO_LOCK_FILE", Class: ClassCLI, Flag: "lockfile", Command: "doctor", Reason: "Flag --lockfile wired (doctor); flag > env > default."},
	{Env: "TANPOPO_LOGIN_HMAC_KEY", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_LOGIN_HMAC_KEY_FILE", Class: ClassInternal, FileVariantOf: "TANPOPO_LOGIN_HMAC_KEY", Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_LOG_OUT", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MARKETPLACE_ARCHIVE_ROOT", Class: ClassInternal, Reason: "Env-only read by internal/extension/installer; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MARKETPLACE_FEED_PUBLIC_KEYS", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_MARKETPLACE_INDEX_URL", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MARKETPLACE_REVOCATIONS_URL", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MASTER_KEY", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/cli/admin: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_MASTER_KEY_FILE", Class: ClassInternal, FileVariantOf: "TANPOPO_MASTER_KEY", Reason: "Env-only read by internal/cli/admin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MASTER_KEY_ID", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_MASTER_KEY_NEXT", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/cli/ops: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_MASTER_KEY_PREVIOUS", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_MAX_CONCURRENT_STREAMS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MAX_RELAXED_PLUGIN_TRUST", Class: ClassInternal, Reason: "Env-only read by internal/admin/http; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_METRICS_ALLOW_UNAUTHENTICATED", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_METRICS_INCLUDE_TENANT_LABELS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_METRICS_LISTEN", Class: ClassCLI, Flag: "metrics-listen", Command: "serve", Reason: "Flag --metrics-listen wired (serve); flag > env > default."},
	{Env: "TANPOPO_METRICS_SCRAPE_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_METRICS_SCRAPE_TOKEN_FILE", Class: ClassCLI, Flag: "metrics-scrape-token-file", Command: "serve", FileVariantOf: "TANPOPO_METRICS_SCRAPE_TOKEN", Reason: "Flag --metrics-scrape-token-file wired (serve); flag > env > default."},
	{Env: "TANPOPO_MIN_DATAPLANE_NODES", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_MULTI_ORG_ENABLED", Class: ClassCLI, Flag: "multi-org", Command: "serve", Reason: "Flag --multi-org wired (serve); flag > env > default."},
	{Env: "TANPOPO_NODE_HEARTBEAT_INTERVAL", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_NODE_ID", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_OAUTH_REDIRECT_URI", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_OFFLINE", Class: ClassCLI, Flag: "offline", Command: "serve", Reason: "Flag --offline wired (serve); flag > env > default."},
	{Env: "TANPOPO_OFFLINE_MODE", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_ORG", Class: ClassCLI, Flag: "org", Command: "global", Reason: "Flag --org wired (global); flag > env > default."},
	{Env: "TANPOPO_OTLP_ALLOWED_CIDRS", Class: ClassCLI, Flag: "otlp-allowed-cidrs", Command: "serve", Reason: "Flag --otlp-allowed-cidrs wired (serve); flag > env > default."},
	{Env: "TANPOPO_OTLP_ALLOW_PRIVATE_IP", Class: ClassCLI, Flag: "otlp-allow-private-ip", Command: "serve", Reason: "Flag --otlp-allow-private-ip wired (serve); flag > env > default."},
	{Env: "TANPOPO_OTLP_ENDPOINT", Class: ClassCLI, Flag: "otlp-endpoint", Command: "serve", Reason: "Flag --otlp-endpoint wired (serve); flag > env > default."},
	{Env: "TANPOPO_OTLP_LOGS_ENDPOINT", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_OTLP_METRICS_ENDPOINT", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_OTLP_METRICS_EXPORT_INTERVAL", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_OTLP_TRACES_ENDPOINT", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_OUTPUT", Class: ClassCLI, Flag: "output", Command: "global", Reserved: true, Reason: "Flag --output wired (global); TANPOPO_OUTPUT env read deferred, flag-only today."},
	{Env: "TANPOPO_PG_DSN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_PG_DSN_FILE", Class: ClassCLI, Flag: "pg-dsn-file", Command: "doctor", FileVariantOf: "TANPOPO_PG_DSN", Reason: "Flag --pg-dsn-file wired (doctor); flag > env > default."},
	{Env: "TANPOPO_PLUGINS_DIR", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_PRESTOP_WAIT", Class: ClassCLI, Flag: "prestop-wait", Command: "serve", Reason: "Flag --prestop-wait wired (serve); flag > env > default."},
	{Env: "TANPOPO_PROFILE", Class: ClassCLI, Flag: "profile", Command: "global", Reason: "Flag --profile wired (global); flag > env > default."},
	{Env: "TANPOPO_PROJECT", Class: ClassCLI, Flag: "project", Command: "global", Reason: "Flag --project wired (global); flag > env > default."},
	{Env: "TANPOPO_PUBLIC_URL", Class: ClassInternal, Reason: "Env-only read by internal/admin/http (device-flow verification URI base override; unset derives from request scheme/host); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed)."},
	{Env: "TANPOPO_RELEASE_ROOT_PUBKEYS", Class: ClassInternal, Reason: "Env-only read by internal/extension/builtin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_RELEASE_SIGNATURES_PATH", Class: ClassInternal, Reason: "Env-only read by internal/extension/builtin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_RETRY_BUDGET_MAX_PER_WINDOW", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_RUNTIME_SIDECAR_ENABLED", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_S3_ACCESS_KEY", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_S3_REGION", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_S3_SECRET_KEY", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_SIDECAR_SOCKET_DIR", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_SPLUNK_HEC_TOKEN", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_STAGING_DIR", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_STALL_PROBE_ENABLED", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_STALL_PROBE_INTERVAL", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_STORAGE_ENGINE", Class: ClassCLI, Flag: "storage-engine", Command: "serve", Reason: "Flag --storage-engine wired (serve); flag > env > default."},
	{Env: "TANPOPO_TELEMETRY_SAMPLE_RATE_BPS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_TOMBSTONE_WITNESS_URI", Class: ClassInternal, Reason: "Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_TPMPACK_PUBLIC_KEYS_JSON", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_TRACE_RETENTION_DAYS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_TRUSTED_PROXY_CIDRS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_TRUST_ROOT_PUB", Class: ClassInternal, Reason: "Env-only read by internal/extension/builtin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_URL", Class: ClassCLI, Flag: "admin-url", Command: "global", Reason: "Flag --admin-url wired (global); flag > env > default."},
	{Env: "TANPOPO_VALKEY_ADDRS", Class: ClassCLI, Flag: "valkey-addrs", Command: "serve", Reason: "Flag --valkey-addrs wired (serve); flag > env > default."},
	{Env: "TANPOPO_VALKEY_PASSWORD", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_VALKEY_PASSWORD_FILE", Class: ClassInternal, FileVariantOf: "TANPOPO_VALKEY_PASSWORD", Reason: "Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_VALKEY_REPLICAS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_VALKEY_REQUIRE_TLS", Class: ClassCLI, Flag: "valkey-require-tls", Command: "serve", Reason: "Flag --valkey-require-tls wired (serve); flag > env > default."},
	{Env: "TANPOPO_VALKEY_USERNAME", Class: ClassCLI, Flag: "valkey-username", Command: "serve", Reason: "Flag --valkey-username wired (serve); flag > env > default."},
	{Env: "TANPOPO_VKEY_ROTATION_REAP_INTERVAL", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WAREHOUSE_ALLOWED_CIDRS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WAREHOUSE_ALLOW_PRIVATE_IP", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WAREHOUSE_ENDPOINT", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WAREHOUSE_KIND", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WAREHOUSE_S3_PREFIX", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WEBAUTHN_ORIGINS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WEBAUTHN_RP_ID", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WIF_ALLOWED_ROLE_ARNS", Class: ClassInternal, Reason: "Env-only read by internal/provider/catalog; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WIF_AMBIENT_TOKEN_FILE", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WIF_TOKEN_ROOTS", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_WITNESS_ANCHOR_URI", Class: ClassInternal, Reason: "Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WITNESS_DIR", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WITNESS_GENESIS_PUBKEYS", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WITNESS_INSTANCE_ID", Class: ClassInternal, Reason: "Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
	{Env: "TANPOPO_WITNESS_KEY_ID", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_WITNESS_SIGNING_SEED", Class: ClassInternal, Secret: true, Reason: "Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 \u00a72 parity not claimed."},
	{Env: "TANPOPO_WORM_DIR", Class: ClassInternal, Reason: "Env-only read by internal/admin/http; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 \u00a72 table parity not claimed)."},
}

// NonReadMentions lists env names that occur only inside error text or
// other non-read string literals, with the reason recorded.
var NonReadMentions = []Mention{
	{Env: "TANPOPO_ID_TOKEN", Reason: "Appears only in non-read literals (error text); no env read. First seen in internal/notification/agents.go."},
	{Env: "TANPOPO_TOKEN", Reason: "Appears only in non-read literals (error text); no env read. First seen in internal/notification/agents.go."},
}

// Lookup returns the registry entry for env, if registered.
func Lookup(env string) (Entry, bool) {
	for _, entry := range Entries {
		if entry.Env == env {
			return entry, true
		}
	}
	return Entry{}, false
}

// RegisteredEnvs returns the registered env set (doctor ghost checks).
func RegisteredEnvs() map[string]bool {
	out := make(map[string]bool, len(Entries))
	for _, entry := range Entries {
		out[entry.Env] = true
	}
	return out
}

// Allowlisted reports the exact DOC-12 §2 test-harness exemptions.
func Allowlisted(env string) bool {
	return strings.HasPrefix(env, "TANPOPO_TEST_") ||
		strings.HasPrefix(env, "TANPOPO_REQUIRE_") ||
		env == "TANPOPO_OS_NETNS_ISOLATED" ||
		env == "TANPOPO_SIDECAR_HELPER"
}

var (
	envExactRe = regexp.MustCompile(`^TANPOPO_[A-Z0-9_]+$`)
	envTokenRe = regexp.MustCompile(`TANPOPO_[A-Z0-9_]+`)
	flagNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

var flagVarFuncs = map[string]bool{
	"StringVar": true, "BoolVar": true, "IntVar": true, "Int64Var": true,
	"UintVar": true, "Uint64Var": true, "Float64Var": true,
	"StringArrayVar": true, "StringSliceVar": true, "DurationVar": true,
	"StringVarP": true, "BoolVarP": true, "IntVarP": true, "Int64VarP": true,
	"Float64VarP": true,
}

// Census is one AST walk result: env reads (first file wins), non-read
// mentions, and wired flag names.
type Census struct {
	Reads    map[string]string
	Mentions map[string]string
	Flags    map[string]bool
}

// Scan walks cmd/ and internal/ under root (non-test Go only).
func Scan(root string) (Census, error) {
	census := Census{
		Reads:    map[string]string{},
		Mentions: map[string]string{},
		Flags:    map[string]bool{},
	}
	for _, sub := range []string{"cmd", "internal"} {
		base := filepath.Join(root, sub)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				rel = path
			}
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/cli/envregistry/") {
				// The registry itself names every env in data literals;
				// counting them would mask genuine unregistered reads.
				return nil
			}
			fset := token.NewFileSet()
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", rel, perr)
			}
			ast.Inspect(file, func(node ast.Node) bool {
				switch typed := node.(type) {
				case *ast.BasicLit:
					if typed.Kind != token.STRING {
						return true
					}
					value, uerr := strconv.Unquote(typed.Value)
					if uerr != nil {
						return true
					}
					if envExactRe.MatchString(value) {
						if _, ok := census.Reads[value]; !ok {
							census.Reads[value] = rel
						}
					} else {
						for _, tok := range envTokenRe.FindAllString(value, -1) {
							if _, ok := census.Mentions[tok]; !ok {
								census.Mentions[tok] = rel
							}
						}
					}
				case *ast.CallExpr:
					sel, ok := typed.Fun.(*ast.SelectorExpr)
					if !ok || !flagVarFuncs[sel.Sel.Name] || len(typed.Args) < 2 {
						return true
					}
					lit, ok := typed.Args[1].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					name, uerr := strconv.Unquote(lit.Value)
					if uerr == nil && flagNameRe.MatchString(name) {
						census.Flags[name] = true
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			return Census{}, err
		}
	}
	return census, nil
}

func mentionSet() map[string]bool {
	out := make(map[string]bool, len(NonReadMentions))
	for _, mention := range NonReadMentions {
		out[mention.Env] = true
	}
	return out
}

// CheckParity returns sorted findings (empty means parity holds).
func CheckParity(root string) []string {
	census, err := Scan(root)
	if err != nil {
		return []string{err.Error()}
	}
	findings := []string{}
	registered := RegisteredEnvs()
	mentions := mentionSet()
	for env, file := range census.Reads {
		if !registered[env] && !Allowlisted(env) {
			findings = append(findings, fmt.Sprintf("unregistered env read: %s (%s)", env, file))
		}
	}
	for env, file := range census.Mentions {
		if _, isRead := census.Reads[env]; isRead {
			continue
		}
		if !mentions[env] && !Allowlisted(env) {
			findings = append(findings, fmt.Sprintf("unlisted non-read env mention: %s (%s)", env, file))
		}
	}
	for _, entry := range Entries {
		if entry.Class == ClassCLI && !census.Flags[entry.Flag] {
			findings = append(findings, fmt.Sprintf("CLI entry flag not wired: %s --%s", entry.Env, entry.Flag))
		}
		if !entry.Reserved {
			if _, ok := census.Reads[entry.Env]; !ok {
				findings = append(findings, fmt.Sprintf("registered env never read: %s", entry.Env))
			}
		}
	}
	sort.Strings(findings)
	return findings
}

// documentsEnv reports whether content mentions env as a whole token,
// so TANPOPO_FOO is not "documented" by a TANPOPO_FOO_BAR mention.
func documentsEnv(content, env string) bool {
	for offset := 0; offset < len(content); {
		idx := strings.Index(content[offset:], env)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(env)
		beforeOK := start == 0 || !isEnvTokenByte(content[start-1])
		afterOK := end == len(content) || !isEnvTokenByte(content[end])
		if beforeOK && afterOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func isEnvTokenByte(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// CheckDocs verifies relDoc documents every registered and read env.
func CheckDocs(root, relDoc string) []string {
	raw, err := os.ReadFile(filepath.Join(root, relDoc))
	if err != nil {
		return []string{fmt.Sprintf("registry doc unreadable: %s", relDoc)}
	}
	content := string(raw)
	findings := []string{}
	for _, entry := range Entries {
		if !documentsEnv(content, entry.Env) {
			findings = append(findings, fmt.Sprintf("undocumented env: %s", entry.Env))
		}
	}
	census, err := Scan(root)
	if err != nil {
		return []string{err.Error()}
	}
	for env := range census.Reads {
		if !Allowlisted(env) && !documentsEnv(content, env) {
			findings = append(findings, fmt.Sprintf("undocumented env read: %s", env))
		}
	}
	sort.Strings(findings)
	return findings
}
