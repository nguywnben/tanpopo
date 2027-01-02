# CLI flags and environment variables

Single human-readable companion to `internal/cli/envregistry` (DOC-12 §2,
TP-IMP-0093). Precedence is always **flag > env > default**. The gate
`go run ./scripts/ci/check.go --cli-env-parity` (also in `--all`) fails
deterministically when a `TANPOPO_*` read in `cmd/`+`internal/` is
unregistered, a non-read mention is unlisted, a `CLI` entry's flag is not
wired, or this document drifts from the registry. Claim scope per Tech
Lead ruling Q1: AC-123-02 is claimed on its GWT (unregistered-env gate +
argv-secret refusal), not as completed DOC-12 §2 table parity; deferred
flags are recorded per entry below.

Test-harness allowlist (exact DOC-12 §2): `TANPOPO_TEST_*`,
`TANPOPO_REQUIRE_*`, `TANPOPO_OS_NETNS_ISOLATED`, `TANPOPO_SIDECAR_HELPER`.
Secret-bearing envs stay env/file/stdin only — never bare argv flags.

| Environment variable | Class | Flag | Scope | Secret | File variant of | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| `TANPOPO_A2A_ENABLED` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_ADMIN_LISTEN_ADDR` | ClassCLI | `--admin-listen` | serve | no | — | Flag --admin-listen wired (serve); flag > env > default. |
| `TANPOPO_ADMIN_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_ALLOWED_ORIGINS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_API_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/cli/bundle: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_AUDIT_RETENTION_DAYS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_BOOTSTRAP_TOKEN_FILE` | ClassCLI | `--bootstrap-token-file` | init | no | — | Flag --bootstrap-token-file wired (init); flag > env > default. |
| `TANPOPO_BUNDLE_OCI_MIRROR_ROOT` | ClassCLI | `--bundle-oci-mirror-root` | serve | no | — | Flag --bundle-oci-mirror-root wired (serve); flag > env > default. |
| `TANPOPO_CAPSULE_RECIPIENT_KEM_SUITE` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_CAPSULE_RECIPIENT_KEY_ID` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_CAPSULE_RECIPIENT_PUBLIC_KEY_B64` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/admin/http: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_CHATOPS_SLACK_SIGNING_SECRET` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/admin/http: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_CHATOPS_TEAMS_APP_ID` | ClassInternal | — | — | no | — | Env-only read by internal/notification (TeamsVerifierFromEnv Bot Framework audience/app id; unset leaves Teams verifier unwired and callbacks fail closed); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_CHATOPS_TEAMS_JWKS_URI` | ClassInternal | — | — | no | — | Env-only read by internal/notification (TeamsVerifierFromEnv https JWKS override; defaults to Microsoft discovery keys); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_CHATOPS_TEAMS_TENANT_ID` | ClassInternal | — | — | no | — | Env-only read by internal/notification (TeamsVerifierFromEnv tenant issuer/JWKS derivation when JWKS URI unset); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_CONFIG` | ClassCLI | `--config` | cli | no | — | Flag --config wired (cli); flag > env > default. |
| `TANPOPO_CONFIG_DIR` | ClassInternal | — | — | no | — | Env-only read by internal/cli/remote; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_CONFIG_FILE` | ClassInternal | — | — | no | `TANPOPO_CONFIG` | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_DATA_DIR` | ClassCLI | `--data-dir` | serve | no | — | Flag --data-dir wired (serve); flag > env > default. |
| `TANPOPO_DB_PATH` | ClassCLI | `--db` | serve | no | — | Flag --db wired (serve); flag > env > default. |
| `TANPOPO_DISABLE_VALKEY_PUBSUB` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_DRAIN_TIMEOUT` | ClassCLI | `--drain-timeout` | serve | no | — | Flag --drain-timeout wired (serve); flag > env > default. |
| `TANPOPO_ENTRA_ALLOWED_TOKEN_ENDPOINTS` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/broker: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_ENTRA_TOKEN_ENDPOINT` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_ENV` | ClassCLI | `--env` | global | no | — | Flag --env wired (global); flag > env > default. |
| `TANPOPO_EU_AI_ACT_HIGH_RISK` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_EXPECTED_TIME` | ClassCLI | `--expected-time` | doctor | no | — | Flag --expected-time wired (doctor); flag > env > default. |
| `TANPOPO_EXTENSION_SOURCE_HOSTS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_HOST` | ClassInternal | — | — | no | — | Env-only read by internal/ingress/realtime; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_KMS_AWS_ACCESS_KEY_ID` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_KMS_AWS_REGION` | ClassInternal | — | — | no | — | Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_KMS_AWS_SECRET_ACCESS_KEY` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_KMS_AWS_SESSION_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_KMS_GCP_ACCESS_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_KMS_URI` | ClassInternal | — | — | no | — | Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_KMS_VAULT_ADDR` | ClassInternal | — | — | no | — | Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_KMS_VAULT_MOUNT` | ClassInternal | — | — | no | — | Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_KMS_VAULT_NAMESPACE` | ClassInternal | — | — | no | — | Env-only read by internal/security/vault/kms; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_KMS_VAULT_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_LANG` | ClassCLI | `--lang` | global | no | — | Flag --lang wired (global); flag > env > default. |
| `TANPOPO_LISTEN_ADDR` | ClassCLI | `--listen` | serve | no | — | Flag --listen wired (serve); flag > env > default. |
| `TANPOPO_LOCK_FILE` | ClassCLI | `--lockfile` | doctor | no | — | Flag --lockfile wired (doctor); flag > env > default. |
| `TANPOPO_LOGIN_HMAC_KEY` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_LOGIN_HMAC_KEY_FILE` | ClassInternal | — | — | no | `TANPOPO_LOGIN_HMAC_KEY` | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_LOG_OUT` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MARKETPLACE_ARCHIVE_ROOT` | ClassInternal | — | — | no | — | Env-only read by internal/extension/installer; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MARKETPLACE_FEED_PUBLIC_KEYS` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_MARKETPLACE_INDEX_URL` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MARKETPLACE_REVOCATIONS_URL` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MASTER_KEY` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/cli/admin: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_MASTER_KEY_FILE` | ClassInternal | — | — | no | `TANPOPO_MASTER_KEY` | Env-only read by internal/cli/admin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MASTER_KEY_ID` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_MASTER_KEY_NEXT` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/cli/ops: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_MASTER_KEY_PREVIOUS` | ClassInternal | — | — | yes | — | Secret-bearing env read by internal/security/vault/kms: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_MAX_CONCURRENT_STREAMS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MAX_RELAXED_PLUGIN_TRUST` | ClassInternal | — | — | no | — | Env-only read by internal/admin/http; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_METRICS_ALLOW_UNAUTHENTICATED` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_METRICS_INCLUDE_TENANT_LABELS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_METRICS_LISTEN` | ClassCLI | `--metrics-listen` | serve | no | — | Flag --metrics-listen wired (serve); flag > env > default. |
| `TANPOPO_METRICS_SCRAPE_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_METRICS_SCRAPE_TOKEN_FILE` | ClassCLI | `--metrics-scrape-token-file` | serve | no | `TANPOPO_METRICS_SCRAPE_TOKEN` | Flag --metrics-scrape-token-file wired (serve); flag > env > default. |
| `TANPOPO_MIN_DATAPLANE_NODES` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_MULTI_ORG_ENABLED` | ClassCLI | `--multi-org` | serve | no | — | Flag --multi-org wired (serve); flag > env > default. |
| `TANPOPO_NODE_HEARTBEAT_INTERVAL` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_NODE_ID` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_OAUTH_REDIRECT_URI` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_OFFLINE` | ClassCLI | `--offline` | serve | no | — | Flag --offline wired (serve); flag > env > default. |
| `TANPOPO_OFFLINE_MODE` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_ORG` | ClassCLI | `--org` | global | no | — | Flag --org wired (global); flag > env > default. |
| `TANPOPO_OTLP_ALLOWED_CIDRS` | ClassCLI | `--otlp-allowed-cidrs` | serve | no | — | Flag --otlp-allowed-cidrs wired (serve); flag > env > default. |
| `TANPOPO_OTLP_ALLOW_PRIVATE_IP` | ClassCLI | `--otlp-allow-private-ip` | serve | no | — | Flag --otlp-allow-private-ip wired (serve); flag > env > default. |
| `TANPOPO_OTLP_ENDPOINT` | ClassCLI | `--otlp-endpoint` | serve | no | — | Flag --otlp-endpoint wired (serve); flag > env > default. |
| `TANPOPO_OTLP_LOGS_ENDPOINT` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_OTLP_METRICS_ENDPOINT` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_OTLP_METRICS_EXPORT_INTERVAL` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_OTLP_TRACES_ENDPOINT` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_OUTPUT` | ClassCLI | `--output` | global | no | — | Flag --output wired (global); TANPOPO_OUTPUT env read deferred, flag-only today. |
| `TANPOPO_PG_DSN` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_PG_DSN_FILE` | ClassCLI | `--pg-dsn-file` | doctor | no | `TANPOPO_PG_DSN` | Flag --pg-dsn-file wired (doctor); flag > env > default. |
| `TANPOPO_PLUGINS_DIR` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_PRESTOP_WAIT` | ClassCLI | `--prestop-wait` | serve | no | — | Flag --prestop-wait wired (serve); flag > env > default. |
| `TANPOPO_PROFILE` | ClassCLI | `--profile` | global | no | — | Flag --profile wired (global); flag > env > default. |
| `TANPOPO_PROJECT` | ClassCLI | `--project` | global | no | — | Flag --project wired (global); flag > env > default. |
| `TANPOPO_PUBLIC_URL` | ClassInternal | — | — | no | — | Env-only read by internal/admin/http (device-flow verification URI base override; unset derives from request scheme/host); CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_RELEASE_ROOT_PUBKEYS` | ClassInternal | — | — | no | — | Env-only read by internal/extension/builtin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_RELEASE_SIGNATURES_PATH` | ClassInternal | — | — | no | — | Env-only read by internal/extension/builtin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_RETRY_BUDGET_MAX_PER_WINDOW` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_RUNTIME_SIDECAR_ENABLED` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_S3_ACCESS_KEY` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_S3_REGION` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_S3_SECRET_KEY` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_SIDECAR_SOCKET_DIR` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_SPLUNK_HEC_TOKEN` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_STAGING_DIR` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_STALL_PROBE_ENABLED` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_STALL_PROBE_INTERVAL` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_STORAGE_ENGINE` | ClassCLI | `--storage-engine` | serve | no | — | Flag --storage-engine wired (serve); flag > env > default. |
| `TANPOPO_TELEMETRY_SAMPLE_RATE_BPS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_TOMBSTONE_WITNESS_URI` | ClassInternal | — | — | no | — | Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_TPMPACK_PUBLIC_KEYS_JSON` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_TRACE_RETENTION_DAYS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_TRUSTED_PROXY_CIDRS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_TRUST_ROOT_PUB` | ClassInternal | — | — | no | — | Env-only read by internal/extension/builtin; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_URL` | ClassCLI | `--admin-url` | global | no | — | Flag --admin-url wired (global); flag > env > default. |
| `TANPOPO_VALKEY_ADDRS` | ClassCLI | `--valkey-addrs` | serve | no | — | Flag --valkey-addrs wired (serve); flag > env > default. |
| `TANPOPO_VALKEY_PASSWORD` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_VALKEY_PASSWORD_FILE` | ClassInternal | — | — | no | `TANPOPO_VALKEY_PASSWORD` | Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_VALKEY_REPLICAS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_VALKEY_REQUIRE_TLS` | ClassCLI | `--valkey-require-tls` | serve | no | — | Flag --valkey-require-tls wired (serve); flag > env > default. |
| `TANPOPO_VALKEY_USERNAME` | ClassCLI | `--valkey-username` | serve | no | — | Flag --valkey-username wired (serve); flag > env > default. |
| `TANPOPO_VKEY_ROTATION_REAP_INTERVAL` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WAREHOUSE_ALLOWED_CIDRS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WAREHOUSE_ALLOW_PRIVATE_IP` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WAREHOUSE_ENDPOINT` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WAREHOUSE_KIND` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WAREHOUSE_S3_PREFIX` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WEBAUTHN_ORIGINS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WEBAUTHN_RP_ID` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WIF_ALLOWED_ROLE_ARNS` | ClassInternal | — | — | no | — | Env-only read by internal/provider/catalog; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WIF_AMBIENT_TOKEN_FILE` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WIF_TOKEN_ROOTS` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_WITNESS_ANCHOR_URI` | ClassInternal | — | — | no | — | Env-only read by internal/cli/ops; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WITNESS_DIR` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WITNESS_GENESIS_PUBKEYS` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WITNESS_INSTANCE_ID` | ClassInternal | — | — | no | — | Env-only read by cmd/tanpopo; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |
| `TANPOPO_WITNESS_KEY_ID` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_WITNESS_SIGNING_SEED` | ClassInternal | — | — | yes | — | Secret-bearing env read by cmd/tanpopo: env/file/stdin only, never a bare argv flag (ruling Q1); flag deferred, DOC-12 §2 parity not claimed. |
| `TANPOPO_WORM_DIR` | ClassInternal | — | — | no | — | Env-only read by internal/admin/http; CLI flag deferred per Tech Lead ruling Q1 (DOC-12 §2 table parity not claimed). |

## Non-read mentions

- `TANPOPO_ID_TOKEN` — appears only in non-read literals (first seen in `internal/notification/agents.go`); no env read.
- `TANPOPO_TOKEN` — appears only in non-read literals (first seen in `internal/notification/agents.go`); no env read.
