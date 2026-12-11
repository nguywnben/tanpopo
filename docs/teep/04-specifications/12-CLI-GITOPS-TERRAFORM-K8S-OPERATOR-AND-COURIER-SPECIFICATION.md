# 12 — Normative Specification: Unified `tanpopo` CLI, `100%` Flag/Env Parity, GitOps Reconciler, OpenTofu/Terraform Provider, Kubernetes Operator CRDs & Signed Courier Envelopes

- **Document ID:** `TEEP-04-DOC-12`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Governed Surfaces (`SCEN-E`):** Unified `tanpopo` CLI (`FEAT-096, 103, 111, 118, 119, 120, 123`), Declarative GitOps (`FEAT-144, 148`), `terraform-provider-tanpopo` (`FEAT-145`), `tanpopo-operator` (`apiVersion: gateway.tanpopo.io/v1alpha1`, `FEAT-146`), Portable `.tpsol` Packs (`FEAT-147`), & Offline/Fleet Couriers (`.tpbundle`, `.tpinventory`, `.tppromote`, `.tprevoke`, `FEAT-111, 151..153`)
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)** *(All `15` `ADR-CAND-*` records ratified: `PROPOSED` → `ACCEPTED_AT_TEEP_03_GATE`)*
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TEEP-05` wave decomposition, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**; historical `FND-*`, `DEF-*`, `PG-*`, `RR-*`, and `COND-PO-*` obligations remain **`OPEN / UNVERIFIED_IN_PRODUCTION`** per `SPEC-RECON-04`).*
- **Normative Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) · [`06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md`](./06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md) · [`08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md`](./08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md) · [`ADR-CAND-04`](../03-architecture/12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md) · [`ADR-CAND-16`](../03-architecture/12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md) · [`ADR-CAND-21`](../03-architecture/12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md) · [`ADR-CAND-26B`](../03-architecture/12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md) · [`ADR-CAND-27`](../03-architecture/12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) · [`CONSTRAINTS.md`](../../../CONSTRAINTS.md)

---

## 1. Normative `tanpopo` CLI Command Grammar, Exit Codes & Terminal Safety (`FEAT-120, 123`)

### 1.1 Global Persistent Flags & Terminal Output Hygiene

Every command in `cmd/tanpopo` inherits four global persistent flags and terminal-sanitization invariants:
- `--output <table|json|yaml>` (default `table`; `TANPOPO_OUTPUT`): emits deterministic JSON (`SetEscapeHTML(true)`), YAML (`2`-space indent), or aligned TSV/tabular output. Every string rendered to `table` or `stderr` passes through `testharness.SanitizeTerminalText` (`stripping ANSI CSI, OSC-52 clipboard-write sequences, C0/DEL, and UTF-8 C1 0x80..0x9F control characters`).
- `--lang <auto|en|zh-Hans|zh-Hant|de|es|fr|id|it|ja|ko|pt|ru|th|tr|vi>` (default `auto`; `TANPOPO_LANG`): pre-scanned prior to Cobra flag parsing so `--help`, usage templates, and error messages localize offline across all `15` shipped languages (`CONF-T03-01`).
- `--profile <name>` (`TANPOPO_PROFILE`, default `default`): selects named context in `$XDG_CONFIG_HOME/tanpopo/config.yaml`.
- `--admin-url <url>` (`TANPOPO_URL`), `--org <org_id>` (`TANPOPO_ORG`), `--project <prj_id>` (`TANPOPO_PROJECT`), `--env <env_id>` (`TANPOPO_ENV`): remote Control-Plane targeting flags (`rejecting plain http:// for non-loopback hosts with exit code 14`).

### 1.2 Canonical CLI Exit Code Table (`internal/extension/testharness` & `internal/storage/migrate`)

Per `docs/governance/execution-baseline.md:95`, **only the seven canonical exit codes `{0, 2, 10, 14, 22, 30, 31}` are permitted** (`inventing ad-hoc exit codes such as 3 or 4 is strictly prohibited`):

| Exit Code | Constant | Normative Trigger Conditions |
|---:|---|---|
| **`0`** | `ExitOK` | Command succeeded (`or dry-run plan had 0 threshold violations and --exit-code was unset / had 0 diff`). |
| **`2`** | `ExitValidation` | Malformed CLI arguments/flags, invalid `--output`/`--lang`, schema/YAML validation failure, or CI `--fail-on-*` plan gate breach. |
| **`10`** | `ExitNetwork` | TCP/TLS dial failure, DNS failure, context deadline exceeded, or upstream connection reset before HTTP status. |
| **`14`** | `ExitSecurity` | HTTP `401`/`403` (`RBAC`, `ABAC`, `MFA`, `Four-Eyes`), missing token, `http://` on non-loopback host, `0644` world/group-readable credential file (`AC-123-03`), bare secret/DSN password on `argv` (`AC-096-04`, `AC-123-02`), PostgreSQL `SUPERUSER`/`BYPASSRLS` runtime pool violation, or `CanaryScanner` secret leak detection. |
| **`22`** | `ExitContract` | Cryptographic/contract/drift failure: invalid `Ed25519` signature, `.tpkg` `tree_merkle_sha256` mismatch, TUF freeze/rollback (`409 bundle_rollback_detected`), `If-Match` `409`/`412` conflict, `422` semantic constraint rejection, `tanpopo config diff --exit-code` when valid desired-vs-live drift exists (`AC-144-02`, distinguishing drift `[22]` from syntax/schema error `[2]`), `TANPOPO-SA-*` vulnerability match (`scan-lockfile`), or `upgrade preflight` incompatibility. |
| **`30`** | `ExitInternal` | Unhandled HTTP `5xx` Control-Plane error, listener bind failure (`EADDRINUSE`), or local filesystem/SQL I/O failure. |
| **`31`** | `ExitCodeDirtyMigration` | Dirty `schema_migrations` row (`port.ErrDirtyMigration`) OR failed/unreconciled `ADR-CAND-27` `WitnessTipAnchor` / `TombstoneWitness` pre-readiness verification. |

### 1.3 Complete `25`-Group CLI Subcommand Grammar & RC9 Backward-Compatible Aliases

*(Backward-Compatibility Guarantee: All frozen RC9 top-level commands and plural/singular Cobra `Aliases` are preserved verbatim — including `tanpopo admin reset-local-owner` [`alias: reset-owner`], top-level `tanpopo audit` & `tanpopo killswitch` [`mirrored under admin/security`], `tanpopo config show` & `tanpopo config reconcile`, `tanpopo budget inspect`, and singular/plural noun pairs `org/orgs`, `project/projects`, `vkey/vkeys/key/keys`, `provider/providers`, `model/models`, `route/routes`, `policy/policies`, `budget/budgets`, `prompt/prompts`, `eval/evals`, and `plugin/plugins`.)*

| Command Group *(+ Cobra Aliases)* | Execution Plane | Normative Subcommands & Required Flags |
|---|---|---|
| **`tanpopo serve`** | Local Daemon | `tanpopo serve [--role all\|data-plane\|control-plane] [--listen <addr>] [--admin-listen <addr>] [--metrics-listen <addr>] [--offline] ...` (see §2 for full `1:1` flag table) |
| **`tanpopo init`** | Local / Loopback | `tanpopo init [--non-interactive] [--provider <preset>] [--secret-stdin] [--ollama-url <url>]` (`< 90s` `[HYPOTHESIS]` headless Day-0 setup `FEAT-119`) |
| **`tanpopo login`** | Remote Auth | `tanpopo login [--admin-url <https-url>] [--method oidc-device\|pat\|sak] [--token-stdin] [--agent claude-code\|cursor\|windsurf\|cline\|zed\|codex\|github-actions] [--profile <name>]` + `tanpopo logout` + `tanpopo whoami` |
| **`tanpopo admin`** *(+ top-level `audit`, `killswitch`, `security`)* | **Local Break-Glass** *(+ Remote CRs)* | *Local Break-Glass (`0` HTTP API):* `reset-local-owner` *(alias: `reset-owner`)* `--email <addr> --password-stdin [--db <path> \| --pg-dsn-file <file>]`, `verify-state [--db \| --pg-dsn-file]`<br/>*Remote Governance:* `approvals list\|approve\|reject --id <apr_*> --if-match <etag>`, `killswitch list\|trigger\|clear` *(also top-level `tanpopo killswitch` & `tanpopo security killswitch`)*, `audit list\|verify [--chain org\|system]` *(also top-level `tanpopo audit`)*, `forensics export --entity-kind <k> --entity-id <id>` |
| **`tanpopo org`** *(alias: `orgs`)* | Remote API | `list`, `get <org_*>`, `create --name <n>`, `update <org_*> --if-match <etag>`, `suspend <org_*>`, `trust-policy get\|set --tier <OFFICIAL..UNVERIFIED> --if-match <etag>`, `trust-keys list\|add\|revoke`, `ou list\|create\|update\|delete`, `idp list\|create\|delete`, `scim-token create\|revoke` |
| **`tanpopo project`** *(alias: `projects`)* | Remote API | `list`, `get <prj_*>`, `create --name <n> [--ou <ou_*> ]`, `update <prj_*> --if-match <etag>`, `env list\|create\|delete`, `retire <prj_*>`, `delete <prj_*>` |
| **`tanpopo vkey`** *(aliases: `key`, `vkeys`, `keys`)* | Remote API | `list [--include-expired]`, `get <id>`, `create --name <n> --planes <PROVIDER,MCP,A2A> [--ttl <dur>] [--models <csv>]`, `rotate <id> --grace <dur>`, `suspend <id>`, `revoke <id>` |
| **`tanpopo provider`** *(alias: `providers`)* | Remote API | `list` *(adapters)*, `adapters list`, `connections list\|get\|create\|update\|probe\|deprecate\|drain\|disable\|retire\|delete` (`secrets bound via --secret-slot <sec_*>`; `secret create --name <n> --from-stdin\|--from-file <p>`) |
| **`tanpopo model`** *(alias: `models`)* | Remote API | `list`, `get <mdl_*>`, `create`, `update --if-match <etag>`, `discover --connection <con_*>`, `deployments list\|create\|update\|drain\|disable\|retire\|delete`, `deprecate`, `retire`, `delete`, `import-pack --file <pack.jcs.json>` |
| **`tanpopo route`** *(alias: `routes`)* | Remote API | `list`, `get <rte_*>`, `create --file <spec.yaml>`, `update <rte_*> --file <spec.yaml> --if-match <etag>`, `explain --payload <json\|@file>`, `revisions <rte_*>`, `rollback <rte_*> --to-rev <k> --if-match <etag>`, `deprecate`, `drain`, `disable`, `retire`, `delete` |
| **`tanpopo policy`** *(alias: `policies`)* | Remote API | `list`, `get <pol_*>`, `create --file <policy.yaml>`, `update <pol_*> --file <policy.yaml> --if-match <etag>`, `evaluate --payload <json\|@file>`, `what-if --file <candidate.yaml> [--window 7d]`, `disable`, `retire`, `delete` |
| **`tanpopo budget`** *(alias: `budgets`)* | Remote API | `list`, `inspect`, `get <bdg_*>`, `create --scope <ENTERPRISE\|ORG\|ORG_UNIT\|PROJECT\|ENVIRONMENT\|VIRTUAL_KEY\|USER> --limit-pico-str <int> --period <HOURLY\|DAILY\|WEEKLY\|MONTHLY\|QUARTERLY\|ANNUAL\|TOTAL\|CUSTOM>`, `update <bdg_*> --if-match <etag>`, `regional-envelopes set <bdg_*> --file <slices.json>`, `leases inspect <bdg_*>`, `retire`, `delete` |
| **`tanpopo finops`** | Remote API | `summary [--from <ts>] [--to <ts>] [--group-by model,project]`, `export-focus --period <YYYY-MM> --out <focus.jsonl.gz>`, `seal-period --period <YYYY-MM>`, `verify-invoice --file <vendor.csv>`, `price-quarantines list\|approve\|reject`, `anomalies list\|ack` |
| **`tanpopo mcp`** | Remote API | `servers list\|get\|create\|update\|probe\|deprecate\|drain\|disable\|retire\|delete`, `tools list --server <mcp_*>`, `pins verify\|approve-drift --server <mcp_*> --if-match <etag>`, `grants list\|create\|delete`, `approvals list\|approve\|reject` |
| **`tanpopo a2a`** | Remote API | `agents list\|get\|create\|update\|verify-card\|deprecate\|drain\|disable\|retire\|delete`, `tasks list\|get\|cancel`, `trees get <cst_*>`, `trees abort <cst_*>` |
| **`tanpopo prompt`** *(alias: `prompts`)* | Remote API | `list`, `get <prm_*>`, `publish <prm_*> --file <prompt.yaml>`, `diff <prm_*> --from <v1> --to <v2>`, `alias set <prm_*> --env <dev\|staging\|prod> --version <pvr_*> --if-match <etag>`, `preambles list\|set`, `deprecate`, `archive` |
| **`tanpopo eval`** *(alias: `evals`)* | Remote / CI | `suites list\|create\|delete`, `run --suite <evs_*\|@cassette.jsonl> --target <rte_*\|mdl_*> --max-budget-micros <n> [--fail-below <score>]`, `runs list\|get <evr_*>`, `shadow start\|stop --route <rte_*> --max-budget-micros <n>` |
| **`tanpopo plugin`** *(alias: `plugins`)* | Local SDK & Remote | *Authoring:* `init <name> --lang <rust\|go\|ts\|ts-aot> --category <kind>`, `build-ts [dir]`, `validate [dir]`, `test [dir] [--cassette <p>] [--fuzz <dur>]`, `profile [dir]`, `dev [dir] [--watch]`, `pack [dir] [-o <out.tpkg>]`, `verify <file.tpkg>`, `migrate-check [dir]`, `release-sign`, `release-verify`<br/>*Cluster:* `list`, `stage <src>`, `approve-delta-p <ext_*>`, `enable <ext_*> [--canary-pct <n>]`, `disable <ext_*>`, `unquarantine <ext_*>`, `uninstall <ext_*>` |
| **`tanpopo pack`** | Remote / Local | `build [dir] [-o <out.tpsol>]`, `verify <file.tpsol>`, `plan <src.tpsol> [--vars <vars.yaml>]`, `apply <src.tpsol> [--vars <vars.yaml>] [--if-match <etag>]`, `upgrade <sol_*> <next.tpsol>`, `remove <sol_*>` |
| **`tanpopo config`** | Remote & Local | `show`, `export [--format yaml\|hcl] [--include-imports] [-o <path>]`, `validate [--offline] -f <path>`, `diff [-f <path>] [--exit-code]`, `plan [-f <path>] [--dry-run] [--what-if <7d\|30d>] [--fail-on-spof] [--fail-on-newly-blocked-pct <p>] [--max-monthly-delta-micros <n>]`, `apply -f <path> [--prune] [--if-match <etag>]`, `revisions`, `rollback --to-workspace-seq <n> --if-match <etag>`, *(preserved RC9 subcommand: `reconcile`)* |
| **`tanpopo vault`** | **Local Break-Glass** & Remote | `status`, `keks list`, `rotate-kek --new-kek-id <id> --new-key-file <0600-path> [--db <p> \| --pg-dsn-file <p>] [--offline]`, `rewrap [--db \| --pg-dsn-file]`, `retire-kek <kek_*>` |
| **`tanpopo backup`** | **Local Ops** & Remote | `create [--engine sqlite\|pg-logical\|pg-hook] --output-dir <dir>`, `verify --archive <file.tpop.enc>`, `verify-pg --pg-dsn-file <ephemeral-dsn-file> --manifest <manifest.jcs.json>`, `restore --archive <p> --destination <dir> --witness-dir <dir> --witness-anchor <p>`, `drill --archive <p> --sandbox-dsn-file <p>`, `verify-receipt <receipt.jcs.json>` |
| **`tanpopo bundle`** | Offline Courier | `export --lockfile <tanpopo.lock> [--include-model-pack] [--include-advisories] --signing-key-file <0600-key> -o <out.tpbundle>`, `verify [in.tpbundle] --trust-root <pub>`, `import [in.tpbundle] [--dry-run] [--bundle-oci-mirror-root <dir>] [--db <p> \| --pg-dsn-file <p> \| --admin-url <u>]` |
| **`tanpopo fleet`** | Hub & Spoke | *Spoke:* `enroll --token-file <bundle.json> [--mode connected\|courier]`, `export-inventory -o <spoke.tpinventory>`, `import-courier <file.tppromote\|file.tprevoke>`<br/>*Hub:* `spokes list\|create-slot\|revoke <spk_*>`, `import-inventory <spoke.tpinventory>`, `promote plan\|create\|export-courier <fpr_*>`, `directive create\|cosign\|export-courier <fdr_*>` |
| **`tanpopo chaos`** | Remote / Local (`OPERATOR`) | `suites list`, `run --suite <dora-v1\|...>`, `runs list\|get <id>`, `verify-receipt <receipt.jcs.json>` |
| **`tanpopo doctor`** | Offline / Loopback | `tanpopo doctor [--root <dir>] [--pg-dsn-file <p>] [--live-probe] [--check-fips-readiness]` (+ companion `tanpopo support-bundle`, `tanpopo security scan-lockfile`, `tanpopo debug decrypt-capsule`, `tanpopo tenant shred`, `tanpopo db migrate-engine`, `tanpopo upgrade preflight`, `tanpopo agent-config doctor`) |

---

## 2. `100%` `1:1` CLI Flag <-> `TANPOPO_*` Environment Variable Registry (`PG-008`, `PG-009`, `FND-019`)

Per `BR-123-02` and `AC-123-02`, **every production `TANPOPO_*` environment variable read anywhere in `cmd/` or `internal/` (`including 100% of preserved RC9 env vars`) MUST map `1:1` to a documented Cobra CLI flag** (`precedence: explicit CLI flag > TANPOPO_* env var > config file > compiled default`). Secret-bearing inputs accept `*_FILE` (`0600` regular non-symlink file via `os.OpenRoot`) or stdin, **never** bare secret literals on `argv`:

| Cobra Flag (`tanpopo serve` / Global / CLI) | Canonical `TANPOPO_*` Env Var *(+ Preserved RC9 Alias)* | Type & Default | Normative Purpose & Targeted Debt |
|---|---|---|---|
| `--output` | `TANPOPO_OUTPUT` | `string` (`"table"`) | Global CLI output format (`table \| json \| yaml`). |
| `--lang` | `TANPOPO_LANG` | `string` (`"auto"`) | Offline `15`-locale CLI language selector. |
| `--profile` | `TANPOPO_PROFILE` | `string` (`"default"`) | Named CLI auth/target context profile. |
| `--admin-url` | `TANPOPO_URL` | `string` (`""`) | Target Control-Plane base URL (`https://` required off-loopback). |
| `--admin-token-file` / *(env)* | `TANPOPO_ADMIN_TOKEN_FILE` / `TANPOPO_ADMIN_TOKEN` | `path/secret` (`""`) | Service-account or PAT bearer token for headless CLI / Terraform automation. |
| `--org` / `--project` / `--env` | `TANPOPO_ORG` / `TANPOPO_PROJECT` / `TANPOPO_ENV` | `string` (`""`) | Default tenant scope selectors for remote CLI commands. |
| `--role` | `TANPOPO_ROLE` | `string` (`"all"`) | Node execution role (`all \| data-plane \| control-plane`). |
| `--listen` | `TANPOPO_LISTEN_ADDR` | `string` (`"127.0.0.1:8080"`) | Workload Planes `1..3` (`and Plane 4 when --admin-listen unset`) TCP bind address. |
| `--admin-listen` | `TANPOPO_ADMIN_LISTEN_ADDR` | `string` (`""`) | Dedicated Plane 4 physical listener (`FEAT-098`, `FND-019`). |
| `--trusted-proxy-cidrs` | `TANPOPO_TRUSTED_PROXY_CIDRS` | `csv` (`""`) | Trusted reverse-proxy CIDRs permitted to supply `X-Forwarded-For` / `Forwarded` client IP headers. |
| `--metrics-listen` | `TANPOPO_METRICS_LISTEN` | `string` (`"127.0.0.1:9090"`) | Dedicated `/metrics`, `/healthz`, `/readyz` probe listener (`or "off"`). |
| `--metrics-scrape-token-file` / *(env)* | `TANPOPO_METRICS_SCRAPE_TOKEN_FILE` / `TANPOPO_METRICS_SCRAPE_TOKEN` | `path/secret` (`""`) | Bearer token gating `/metrics` scrape access (**remediates `PG-009`**). |
| `--metrics-allow-unauthenticated` | `TANPOPO_METRICS_ALLOW_UNAUTHENTICATED` | `bool` (`false`) | Explicit opt-in permitting unauthenticated `/metrics` on loopback/isolated mesh listeners. |
| `--metrics-include-tenant-labels` | `TANPOPO_METRICS_INCLUDE_TENANT_LABELS` | `bool` (`false`) | Controls bounded per-org Prometheus label emission (`guarded by cardinality budget`). |
| `--otel-enabled` | `TANPOPO_OTEL_ENABLED` | `bool` (`false`) | Master switch enabling outbound OpenTelemetry export pipelines. |
| `--otlp-endpoint` | `TANPOPO_OTLP_ENDPOINT` | `string` (`""`) | Unified outbound OpenTelemetry `gen_ai.*` collector endpoint (`fallback: OTEL_EXPORTER_OTLP_ENDPOINT`). |
| `--otlp-traces-endpoint` | `TANPOPO_OTLP_TRACES_ENDPOINT` | `string` (`""`) | Signal-specific OTLP trace collector endpoint override. |
| `--otlp-metrics-endpoint` | `TANPOPO_OTLP_METRICS_ENDPOINT` | `string` (`""`) | Signal-specific OTLP metrics collector endpoint override. |
| `--otlp-logs-endpoint` | `TANPOPO_OTLP_LOGS_ENDPOINT` | `string` (`""`) | Signal-specific OTLP log/audit collector endpoint override. |
| `--otlp-allow-private-ip` | `TANPOPO_OTLP_ALLOW_PRIVATE_IP` | `bool` (`false`) | Permits RFC1918 collector dial when paired with `--otlp-allowed-cidrs` (`IMDS 169.254.0.0/16 stays blocked`). |
| `--otlp-allowed-cidrs` | `TANPOPO_OTLP_ALLOWED_CIDRS` | `csv` (`""`) | Explicit CIDR allowlist for private OTLP collectors (**remediates `PG-008`**). |
| `--otlp-metrics-export-interval` | `TANPOPO_OTLP_METRICS_EXPORT_INTERVAL` | `duration` (`"15s"`) | Periodic OTLP histogram/counter export cadence. |
| `--prestop-wait` | `TANPOPO_PRESTOP_WAIT` | `duration` (`"0s"`, HA `"5s"`) | Stage-1 `/readyz -> 503` LB propagation window (`0s..30s`, `RR-020`). |
| `--drain-timeout` | `TANPOPO_DRAIN_TIMEOUT` | `duration` (`"90s"`) | Stage-2 graceful stream/turn drain deadline (`0s..300s`, `TENS-T03-03`). |
| `--storage-engine` | `TANPOPO_STORAGE_ENGINE` | `string` (`"auto"`) | `sqlite \| postgres \| auto`. |
| `--data-dir` | `TANPOPO_DATA_DIR` | `path` (`"data"`) | Local state directory (`SQLite, StagingStore, lockfile`). |
| `--db` | `TANPOPO_DB_PATH` | `path` (`"data/tanpopo.db"`) | SQLite WAL database file path. |
| `--pg-dsn-file` / *(env)* | `TANPOPO_PG_DSN_FILE` / `TANPOPO_PG_DSN` | `path/dsn` (`""`) | PostgreSQL `16` runtime connection string (`inline password on --pg-dsn argv rejected code 14`). |
| `--valkey-addrs` | `TANPOPO_VALKEY_ADDRS` | `csv` (`""`) | Valkey `8+` primary/Sentinel/Cluster addresses. |
| `--valkey-replicas` | `TANPOPO_VALKEY_REPLICAS` | `csv` (`""`) | Optional Valkey read/failover replica addresses. |
| `--valkey-require-tls` | `TANPOPO_VALKEY_REQUIRE_TLS` | `bool` (`false`) | Enforces TLS `1.2+` on all Valkey sockets. |
| `--valkey-username` | `TANPOPO_VALKEY_USERNAME` | `string` (`""`) | Valkey ACL username. |
| `--valkey-password-file` / *(env)* | `TANPOPO_VALKEY_PASSWORD_FILE` / `TANPOPO_VALKEY_PASSWORD` | `path/secret` (`""`) | Valkey ACL secret (`never accepted as raw argv value`). |
| `--disable-valkey-pubsub` | `TANPOPO_DISABLE_VALKEY_PUBSUB` | `bool` (`false`) | Forces polling-only cluster snapshot/revocation sync. |
| `--bootstrap-token-file` | `TANPOPO_BOOTSTRAP_TOKEN_FILE` | `path` (`""`) | Headless Day-0 `/setup` bootstrap token file (`0600`). |
| `--master-key-id` | `TANPOPO_MASTER_KEY_ID` | `string` (`"kek_v1"`) | Active primary Master `KEK` identifier. |
| `--master-key-file` / *(env)* | `TANPOPO_MASTER_KEY_FILE` / `TANPOPO_MASTER_KEY` | `path/secret` (`""`) | Static `256`-bit Master `KEK` (`Mode A/B`; `KMS` URI via `--kms-uri` / `TANPOPO_KMS_URI` in `Mode C`). |
| `--master-key-previous-file` / *(env)* | `TANPOPO_MASTER_KEY_PREVIOUS_FILE` / `TANPOPO_MASTER_KEY_PREVIOUS` | `path/secret` (`""`) | Previous `KEK` ring material accepted for decrypt-only during online `rotate-kek` rewrap. |
| `--master-key-next-file` / *(env)* | `TANPOPO_MASTER_KEY_NEXT_FILE` / `TANPOPO_MASTER_KEY_NEXT` | `path/secret` (`""`) | Staged next `KEK` ring material during two-phase cluster `KEK` rotation. |
| `--canary-api-key-file` / *(env)* | `TANPOPO_CANARY_API_KEY_FILE` / `TANPOPO_CANARY_API_KEY` | `path/secret` (`""`) | Synthetic canary token registered with `CanaryScanner` to detect accidental secret egress/logging. |
| `--tombstone-witness-uri` | `TANPOPO_TOMBSTONE_WITNESS_URI` | `string` (`"file://data/witness"`) | Out-of-band `TombstoneWitnessPort` (`s3://` WORM or local dir, `ADR-CAND-27`). |
| `--witness-anchor-uri` | `TANPOPO_WITNESS_ANCHOR_URI` | `string` (`"file://data/witness.anchor"`) | Independent monotonic `WitnessTipAnchorPort` (`kms://`, `vault://`, `s3://`, or file). |
| `--config` | `TANPOPO_CONFIG_FILE` *(alias: `TANPOPO_CONFIG`)* | `path` (`""`) | Optional startup YAML configuration file. |
| `--plugins-dir` | `TANPOPO_PLUGINS_DIR` | `path` (`"data/plugins"`) | Local verified `.tpkg` installation cache directory. |
| `--lockfile` | `TANPOPO_LOCK_FILE` | `path` (`"data/tanpopo.lock"`) | Immutable `@sha256` extension & Merkle lockfile. |
| `--trust-root-pub` | `TANPOPO_TRUST_ROOT_PUB` | `path/hex` (`""`) | Custom/enterprise Ed25519 trust root public key override for `.tpbundle` / `.tpkg` verification. |
| `--marketplace-archive-root` | `TANPOPO_MARKETPLACE_ARCHIVE_ROOT` | `path` (`""`) | Local static marketplace `.tpkg` archive root directory. |
| `--marketplace-index-url` | `TANPOPO_MARKETPLACE_INDEX_URL` | `string` (`""`) | Curated static marketplace TUF index URL (`disabled when --offline`). |
| `--marketplace-revocations-url` | `TANPOPO_MARKETPLACE_REVOCATIONS_URL` | `string` (`""`) | Curated static marketplace revocation feed URL (`disabled when --offline`). |
| `--marketplace-feed-public-keys` | `TANPOPO_MARKETPLACE_FEED_PUBLIC_KEYS` | `csv` (`""`) | Pinned Ed25519 public keys verifying marketplace index & revocation feeds. |
| `--bundle-oci-mirror-root` | `TANPOPO_BUNDLE_OCI_MIRROR_ROOT` | `path` (`""`) | Air-gap local OCI `1.1` layout mirror directory (`FEAT-111`). |
| `--max-relaxed-plugin-trust` | `TANPOPO_MAX_RELAXED_PLUGIN_TRUST` | `string` (`"UNVERIFIED"`) | Instance-wide monotonic extension trust ceiling (`FEAT-108`). |
| `--runtime-sidecar-enabled` | `TANPOPO_RUNTIME_SIDECAR_ENABLED` | `bool` (`false`) | Enables supervised Tier-3 ConnectRPC sidecars (`FEAT-101`). |
| `--sidecar-socket-dir` / `--helper-uds` | `TANPOPO_SIDECAR_SOCKET_DIR` / `TANPOPO_HELPER_UDS` | `path` (`""`) | `0700` directory / UDS path for `0600` Tier-3 Unix Domain Sockets. |
| `--a2a-enabled` | `TANPOPO_A2A_ENABLED` | `bool` (`true`) | Enables Plane-3 official LF `A2A v1.0.0` routes. |
| `--multi-org` | `TANPOPO_MULTI_ORG_ENABLED` | `bool` (`true`) | Enables multi-organization Control-Plane endpoints. |
| `--offline` | `TANPOPO_OFFLINE` *(alias: `TANPOPO_OFFLINE_MODE`)* | `bool` (`false`) | Hard zero-public-egress enclave fence (`Mode D`, `NFR-012`). |
| `--allowed-origins` | `TANPOPO_ALLOWED_ORIGINS` *(alias: `TANPOPO_CORS_ALLOWED_ORIGINS`)* | `csv` (`""`) | Allowed browser `Origin` allowlist for Plane-3 `/mcp` & WS. |
| `--oauth-redirect-uri` | `TANPOPO_OAUTH_REDIRECT_URI` | `string` (`""`) | Canonical callback base URI for workforce OIDC / MCP OAuth. |
| `--max-concurrent-streams` | `TANPOPO_MAX_CONCURRENT_STREAMS` | `int` (`4096`) | Per-node active SSE/WS/MCP stream ceiling. |
| `--min-dataplane-nodes` | `TANPOPO_MIN_DATAPLANE_NODES` | `int` (`1`) | Quorum threshold for `GET /admin/v1/ops/cluster-status` (`FEAT-095`). |
| `--node-id` | `TANPOPO_NODE_ID` | `string` (`auto`) | Deterministic `cluster_nodes.node_id` override. |
| `--node-heartbeat-interval` | `TANPOPO_NODE_HEARTBEAT_INTERVAL` | `duration` (`"5s"`) | `cluster_nodes` liveness heartbeat cadence. |
| `--vkey-rotation-reap-interval` | `TANPOPO_VKEY_ROTATION_REAP_INTERVAL` | `duration` (`"30s"`) | Background `ROTATING_GRACE` / `EXPIRED` VKey reaper interval (`PG-002`). |
| `--log-out` | `TANPOPO_LOG_OUT` | `string` (`"stderr"`) | Structured JSON log destination (`stderr \| stdout`). |
| `--expected-time` *(doctor only)* | `TANPOPO_EXPECTED_TIME` | `rfc3339` (`""`) | Offline clock-skew reference timestamp in `tanpopo doctor`. |
| `--release-root-pubkeys` / `--release-signatures-path` / `--po-approval-pubkey-hex` / `--po-release-approval-file` *(release-sign/verify)* | `TANPOPO_RELEASE_ROOT_PUBKEYS`, `TANPOPO_RELEASE_SIGNATURES_PATH`, `TANPOPO_PO_APPROVAL_PUBKEY_HEX`, `TANPOPO_PO_RELEASE_APPROVAL_FILE` *(+ `TANPOPO_PO_RELEASE_APPROVAL_JSON`)* | `string/path` (`""`) | `GATE-REL-07` human-gated release signature & Founder approval verification inputs (`tanpopo plugin release-sign` / `release-verify`). |

- **CI AST Enforcement (`scripts/ci/check.go --cli-env-parity`):** Walks the Go AST across `cmd/**` and `internal/**` (excluding `*_test.go`, where `TANPOPO_TEST_*`, `TANPOPO_REQUIRE_*`, `TANPOPO_OS_NETNS_ISOLATED`, and `TANPOPO_SIDECAR_HELPER` are allowlisted exclusively for test harnesses) and fails the build if any `os.Getenv("TANPOPO_...")` or `os.LookupEnv("TANPOPO_...")` lacks a `1:1` registered entry in `internal/cli/envregistry/registry.go` + `docs/reference/cli-and-env.md` (`AC-123-02`).

---

## 3. `tanpopo login` Credential Custody & Ordinary vs Break-Glass Boundary (`BRULE-033, 049, 055`)

### 3.1 `tanpopo login` Keyring & `0600` File Specification (`FEAT-118, 123`)

1. **Authentication Flows:**
   - `--method oidc-device` (`default` when server advertises OIDC): executes OAuth `2.1` Device Authorization Grant (`RFC 8628`) + `PKCE` (`S256`, `RFC 7636`), polling `/admin/v1/auth/device/token` to mint a Principal-bound `pat_tp_*` (`or vk_tp_* when --agent <profile> is passed`).
   - `--method pat | sak`: reads `pat_tp_*` or `sak_tp_*` from interactive TTY masked prompt or `--token-stdin` (`passing a token on argv aborts immediately with exit code 14`).
2. **Storage & Permission Enforcement (`AC-123-03`):**
   - Primary store: OS native credential vault (`D-Bus Secret Service` on Linux, `Keychain` on macOS, `Credential Manager` on Windows) keyed by `("tanpopo-cli", profile_name)`.
   - Headless fallback: `$XDG_CONFIG_HOME/tanpopo/credentials.json` created atomically via `os.OpenRoot` with mode `0600` (`Windows: explicit owner-only DACL Sid S-1-5-21-* removing Users/Everyone ACEs`). Before reading `credentials.json` on any command, the CLI calls `f.Stat()`: on POSIX, if `fi.Mode().Perm() & 0o077 != 0`, the CLI **refuses to read the file and exits with code `14` (`ExitSecurity`: `"refusing insecure credential file with permissions 0644; run chmod 0600"`)**.

### 3.2 Ordinary 4-Surface Parity vs Local Break-Glass Boundary (`BRULE-033, 049, 055`)

| Boundary Dimension | Ordinary Lifecycle & Governance (`Console == Admin API == Remote CLI == GitOps/IaC`) | Local Authenticated Host Break-Glass (`Local CLI Only — 0 HTTP Endpoints`) |
|---|---|---|
| **Operations Covered** | Full CRUD + `Deprecate -> Drain -> Disable -> Retire -> Delete` across Orgs, Projects, Connections, Models, Routes, Policies, Budgets, VKeys, Prompts, Evals, MCP, A2A, Extensions, Notifications, Fleet. | `tanpopo admin reset-local-owner` *(alias: `reset-owner`)*, `tanpopo admin verify-state`, `tanpopo vault rotate-kek --offline`, `tanpopo backup verify`, `tanpopo backup restore`, `tanpopo tenant shred`. |
| **Auth & Audit** | `__Host-tanpopo_session` + `X-CSRF-Token`, `pat_tp_*`, `sak_tp_*`, `If-Match`, Four-Eyes (`BRULE-031`), tenant `JCS` `audit_events`. | Requires OS file/socket access to local DB (`--db` / `--pg-dsn-file`) + Master `KEK`/HSM; appends `SYSTEM`-chain `JCS` `audit_events` entry. |
| **Hard Non-Resurrection Law (`BRULE-033, 055`)** | `7`-Gate Forward Rollback blocks resurrection of shredded secrets, `REVOKED` keys, and erased orgs/subjects (`HTTP 410`). | **`0` flags, `0` SQL commands, and `0` code paths exist** to un-shred `CRYPTO_SHREDDED` orgs/projects, recreate erased `subject_privacy_salts`, un-revoke `REVOKED` credentials, or bypass `VerifyAndReplayWitness` (`exit code 31`). |

---

## 4. Declarative GitOps Reconciliation Algorithm (`FEAT-144`, `ADR-CAND-21`)

1. **Canonical Workspace Document (`apiVersion: config.tanpopo.io/v1`, `kind: WorkspaceConfig` — [`contracts/schemas/gitops-workspace-v1.schema.json`](./contracts/schemas/gitops-workspace-v1.schema.json)):**
   - Contains `metadata` (`org_slug`, optional `project_slug`, `label`, `expected_workspace_etag`, `lockfile_sha256`), `reconcilePolicy` (`drift_mode`, `allow_credential_resurrection: false`), and `spec` (`org_units`, `projects`, `environments`, `secret_slots` [`logical metadata only`], `extensions`, `connections`, `logical_models`, `deployments`, `policies`, `guardrails`, `budgets`, `prompts`, `routes`, `mcp_servers`, `a2a_agents`, `notification_rules`).
   - **Parse-Time Secret Fence (`AC-144-03`):** Any field matching raw credential patterns (`sk-*`, `vk_tp_*`, `pat_tp_*`, `sak_tp_*`, `scim_tp_*`, `Bearer ...`, or `-----BEGIN * PRIVATE KEY-----`) aborts locally with exit code `14` (`HTTP 422` server-side) before network transmission.
2. **Deterministic `6`-Step Reconciler (`POST /admin/v1/gitops/plans` & `POST /admin/v1/gitops/applies`, aliased at `/admin/v1/config/plan` & `/admin/v1/config/apply`):**
   1. **Canonicalize:** Lower each desired entity into its `RFC 8785 JCS` AST (`computing desired_jcs_sha256`).
   2. **Load 3-Way Baseline:** Fetch live relational projections (`live_jcs_sha256`) and the last `GITOPS_APPLY` `config_workspace_revisions` baseline (`base_jcs_sha256`).
   3. **3-Way Drift & Conflict Classification:**
      - `desired == live`: **`NO_OP`** (`0` DB writes, `0` `config_epoch` bump on idempotent re-apply, `AC-144-01`).
      - `live != base && desired != live`: out-of-band Console/API drift detected → under `--drift-mode=FAIL_ON_DRIFT` (`default`), aborts with `409 gitops_out_of_band_drift` (`exit code 22`; `diff --exit-code` also returns `22` `ExitContract` on valid drift vs `2` `ExitValidation` on schema/syntax errors, `AC-144-02`) and renders 3-way `SemanticDiffOp`s.
   4. **`12`-Stage Topological Ordering:** Creates/updates run top-down (`OrgSettings -> OrgUnits -> Projects -> Environments -> SecretSlots -> Extensions -> Connections/MCP/A2A -> LogicalModels/Deployments -> Policies/Guardrails/Budgets -> Prompts -> Routes -> NotificationRules`); `--prune` retirements/deletions run in **strict reverse topological order (`12 -> 1`)** (`omitted entities are untouched when --prune is false`, `AC-144-03`).
   5. **Pre-Commit Safety Gates:** Runs `7`-Gate Non-Resurrection Validator (`ADR-CAND-21`), monotonic `ABAC` ceiling check (`BRULE-029`), `8`-layer SPOF check (`FEAT-140`), and optional `What-If` (`FEAT-139`).
   6. **Single ACID Transaction:** Commits relational upserts + `config_jcs_blobs` + `config_entity_revisions` + `config_workspace_revisions` + `audit_events` + `1` single `config_changelog` epoch bump.

---

## 5. OpenTofu / Terraform Provider Specification (`terraform-provider-tanpopo`, `FEAT-145`)

Built on `hashicorp/terraform-plugin-framework` (`Apache-2.0`, `CGO_ENABLED=0`, Terraform `1.8+` & OpenTofu `1.7+` protocol `v6`). Provider configuration accepts `endpoint` (`TANPOPO_URL`), `service_account_key` (`TANPOPO_ADMIN_TOKEN` or OIDC workload token), and default `org_id` (`TANPOPO_ORG`). **Zero raw secret values are ever stored in `terraform.tfstate`** (`credentials use symbolic secret_slot_id = "sec_..." or write-only ephemeral attributes`, `BR-145-02`, `AC-145-01`). Every resource stores Computed `etag` and sends `If-Match` on `Update`/`Delete`:

| Resource Type | Import ID Grammar | Normative HCL Schema Attributes (`Required` / `Optional` / `Computed`) |
|---|---|---|
| **`tanpopo_organization`** | `org_<id>` | **Req:** `name`, `slug`. **Opt:** `default_data_region` (`GLOBAL\|EU\|US\|APAC\|ON_PREM`), `billing_timezone`, `extension_trust_tier`, `require_four_eyes_prod` (`bool`). **Comp:** `id` (`org_*`), `etag`, `state`. |
| **`tanpopo_project`** | `org_<id>/prj_<id>` | **Req:** `org_id`, `name`, `slug`. **Opt:** `org_unit_id` (`ou_*`), `stateful_thread_mode` (`STATELESS_DEFAULT\|GATEWAY_ENCRYPTED_THREADS\|GOVERNED_PROVIDER_PASSTHROUGH`), `thread_ttl_hours`, `zdr_enforced` (`bool`). **Comp:** `id` (`prj_*`), `etag`. |
| **`tanpopo_connection`** | `org_<id>/con_<id>` | **Req:** `org_id`, `adapter_id` (`@tanpopo/*`), `name`, `auth_mode` (`API_KEY\|AWS_SIGV4\|WORKLOAD_IDENTITY\|MTLS_CLIENT_CERT\|OAUTH2`). **Opt:** `project_id`, `base_url`, `data_region`, `secret_slot_bindings` (`map(string)` mapping slot name → `sec_*` Vault ID; **0 raw keys**), `ephemeral_secret_value_wo` (`write_only = true`, `ephemeral = true` + `secret_value_wo_version` integer), `baa_covered` (`bool`), `upstream_zdr_verified` (`bool`). **Comp:** `id` (`con_*`), `etag`, `effective_state`. |
| **`tanpopo_route`** | `org_<id>/prj_<id>/rte_<id>` | **Req:** `org_id`, `project_id`, `name`, `slug`, `strategy` (`PRIORITY_FAILOVER\|WEIGHTED\|ROUND_ROBIN\|LOWEST_LATENCY\|LOWEST_TTFT\|COST_OPTIMIZED\|PREFIX_AFFINITY_SIPHASH\|CUSTOM_WASM`), `targets` (`list(object({deployment_id, priority, weight, role}))`). **Opt:** `environment_id`, `data_region_ceiling`, `context_overflow_policy` (`FAIL_CLOSED_400\|EXPLICIT_SLIDING_COMPACT\|FALLBACK_LONG_CONTEXT_MODEL`), `realtime_mode` (`GOVERNED_BIDI_PROXY\|DIRECT_EPHEMERAL_BROKER`), `request_timeout_ms`, `enable_exact_cache`, `semantic_cache_namespace_id`, `guardrail_ids` (`list(string)`). **Comp:** `id` (`rte_*`), `rev_seq`, `etag`. |
| **`tanpopo_policy`** | `org_<id>/pol_<id>` | **Req:** `org_id`, `name`, `scope_level` (`ENTERPRISE\|ORG\|ORG_UNIT\|PROJECT\|ENVIRONMENT`), `scope_target_id`, `effect` (`FORBID\|PERMIT`), `ast_expression` (compiled monotonic ABAC AST; child widening returns `HTTP 422`, `AC-145-03`). **Opt:** `restricted_jurisdictions` (`set(string)`), `allowed_modalities` (`set(string)`), `require_inline_dlp` (`bool`). **Comp:** `id` (`pol_*`), `etag`. |
| **`tanpopo_budget`** | `org_<id>/bdg_<id>` | **Req:** `org_id`, `scope_type` (`ENTERPRISE\|ORG\|ORG_UNIT\|PROJECT\|ENVIRONMENT\|VIRTUAL_KEY\|USER`), `scope_id`, `period` (`HOURLY\|DAILY\|WEEKLY\|MONTHLY\|QUARTERLY\|ANNUAL\|TOTAL\|CUSTOM`), `hard_limit_pico_str` (`string` matching `^(0\|[1-9][0-9]{0,37})$`). **Opt:** `hard_limit_micros` (`int64`), `alert_thresholds_bps` (`list(int64)`), `regional_envelopes` (`list(object({cell_id, granted_pico_str}))`). **Comp:** `id` (`bdg_*`), `etag`. |
| **`tanpopo_mcp_server`** | `org_<id>/prj_<id>/mcp_<id>` | **Req:** `org_id`, `project_id`, `name`, `transport` (`STREAMABLE_HTTP_2026\|STREAMABLE_HTTP_2025\|SIDECAR_STDIO\|TOOL_CONNECTOR`), `endpoint_or_command`. **Opt:** `secret_slot_id` (`sec_*`), `obo_token_exchange_enabled` (`bool`), `drift_posture` (`QUARANTINE_ON_DRIFT\|SHADOW_TWIN`), `pinned_tools_sha256` (`map(string)`). **Comp:** `id` (`mcp_*`), `etag`. |
| **`tanpopo_a2a_agent`** | `org_<id>/prj_<id>/agt_<id>` | **Req:** `org_id`, `project_id`, `slug`, `display_name`, `protocol_binding` (`HTTP+JSON\|JSONRPC\|GRPC`), `upstream_url`. **Opt:** `secret_slot_id` (`sec_*`), `max_delegation_hops` (`1..5`, default `5`), `max_tree_budget_pico_str`, `allowed_callback_domains` (`set(string)`). **Comp:** `id` (`agt_*`), `agent_card_jws_sha256`, `etag`. |
| **`tanpopo_prompt_alias`** | `org_<id>/prj_<id>/prm_<id>/<alias>` | **Req:** `org_id`, `project_id`, `prompt_id` (`prm_*`), `alias_name` (`dev\|staging\|prod`), `target_version_id` (`pvr_*`). **Opt:** `canary_version_id`, `canary_weight_bps`, `required_eval_run_id` (`evr_*`). **Comp:** `etag`. |

*(Companion resources `tanpopo_org_unit`, `tanpopo_secret_slot`, `tanpopo_logical_model`, `tanpopo_model_deployment`, and `tanpopo_workload_trust_policy` follow identical `If-Match` and `ImportState` semantics.)*

---

## 6. Kubernetes Operator & CRD Specification (`apiVersion: gateway.tanpopo.io/v1alpha1`, `FEAT-146`)

`tanpopo-operator` is an optional out-of-tree `Apache-2.0` controller (`zero k8s.io/* imports inside Core cmd/tanpopo`, `REJ-003`).

1. **Strict Namespace-to-Project Multi-Tenant Fence (`AC-146-01..03`):**
   - Cluster administrators bind a Kubernetes Namespace `ns-alpha` to exactly one `(org_id, project_id)` via a cluster-scoped **`TanpopoProjectBinding`** resource (`spec.namespace = "ns-alpha"`, `spec.orgId = "org_..."`, `spec.projectId = "prj_..."`).
   - Every namespaced CRD (`TanpopoConnection`, `TanpopoRoute`, `TanpopoPolicy`, `TanpopoBudget`, `TanpopoMCPServer`, `TanpopoA2AAgent`, `TanpopoPromptAlias`, `TanpopoWorkloadBinding`) reconciles **exclusively** within its bound `TanpopoProjectBinding`. Referencing any resource owned by another project (`e.g., proj_beta`) or attempting to relax a parent Organization `FORBID` policy sets `.status.conditions[type="Ready"] = {status: "False", reason: "NamespaceScopeDenied"}` with `0` mutations on `proj_beta` (`AC-146-02`).
   - OpenAPI v3 `x-kubernetes-validations` CEL rules reject any manifest containing inline credential fields (`only spec.secretSlotRef.slotId or write-only K8s SecretRef synced via Vault CSI/slot binder is valid`, `AC-146-03`).
2. **Canonical CRD Inventory & Status Contract (`apiVersion: gateway.tanpopo.io/v1alpha1`):**
   - **`TanpopoGateway`** *(Cluster/Infra ops)*: Manages split CP/DP `Deployment`s, `--admin-listen` `Service`, `PodDisruptionBudget`, `NetworkPolicy`, and `preStop` `--prestop-wait=5s` + `terminationGracePeriodSeconds: 120` hooks.
   - **Domain CRDs (`TanpopoConnection`, `TanpopoRoute`, `TanpopoPolicy`, `TanpopoBudget`, `TanpopoMCPServer`, `TanpopoA2AAgent`, `TanpopoPromptAlias`, `TanpopoWorkloadBinding`):** Mirror the exact declarative fields of §5 in `camelCase` Kubernetes convention, reporting uniform `.status`:
     ```yaml
     status:
       resourceId: "rte_01j9x8k2m4n6p8q0r2s4t6v8w0"
       observedGeneration: 4
       appliedRevSeq: 12
       appliedConfigEpoch: 1084
       etag: "\"rev:ROUTE:rte_01j9...:12:9f82a1c0\""
       conditions:
         - type: Ready
           status: "True" # or "False" (Reason: NamespaceScopeDenied | ValidationFailed | DriftDetected | ApprovalPending)
           reason: Reconciled
           lastTransitionTime: "2026-12-01T12:00:00Z"
     ```

---

## 7. Offline & Fleet Courier Binary and `RFC 8785 JCS` Envelope Specifications (`FEAT-111, 147, 151..153`)

### 7.1 Shared Pre-Extraction Archive Framing & Safety Bounds (`internal/cli/bundle` & `internal/fleet/courier`)

All portable archive/envelope formats enforce strict pre-allocation `io.LimitReader` + `os.OpenRoot` (`0` symlinks, `0` `.` or `..` segments, `0` absolute paths, constant-time `subtle.ConstantTimeCompare` SHA-256 verification) **before** touching disk or opening a database transaction:

| Courier Format | Outer Container | Entry-`0` Manifest Requirement | Hard Size & Ratio Caps | `Ed25519` Signing Domain Prefix (Null-Terminated) |
|---|---|---|---|---|
| **`.tpkg`** *(Extension)* | `.tar.gz` / `.tar.zst` | `manifest.sig.jcs.json` (`<= 128 KiB`) | `32 MiB` comp / `64 MiB` uncomp / `25:1` / `<= 256` files | `"tanpopo:tpkg-sig:v1\x00"` (over `"tanpopo:tpkg-tree:v1\x00"`) |
| **`.tpsol`** *(Solution Pack)* | `.tar.zst` | `manifest.sig.jcs.json` (`category: SOLUTION_PACK`) | `16 MiB` comp / `32 MiB` uncomp / `25:1` / `<= 128` files (`0` `.wasm`/`.sh`/`.js`) | `"tanpopo:solution-pack:v1\x00"` |
| **`.tpbundle`** *(Air-Gap Sync)* | `.tar.zst` | `bundle-manifest.jcs.json` + `bundle-manifest.sig` | `512 MiB` comp / `1 GiB` uncomp / `60:1` / `<= 512` files | `"tanpopo:airgap-bundle:v1\x00"` |
| **`.tpinventory`** *(Spoke → Hub)* | Standalone `.jcs.json` *(or `.zst`)* | Root `tanpopo.fleet.inventory.v1` JSON | `<= 4 MiB` (`0` secrets, `0` prompts, `0` PII) | `"tanpopo:fleet-inventory:v1\x00"` |
| **`.tppromote`** *(Hub → Spoke)* | `.tar.zst` *(with optional `.tpkg` blobs)* | `promote-envelope.jcs.json` (`<= 4 MiB`) | `512 MiB` comp / `1 GiB` uncomp / `60:1` / `<= 256` files | `"tanpopo:fleet-promote:v1\x00"` |
| **`.tprevoke`** *(Hub → Spoke)* | Standalone `.jcs.json` | Root `tanpopo.fleet.revoke.v1` JSON | `<= 1 MiB` (`strictly restrictive-only`, `>= 2` M-of-N cosigs) | `"tanpopo:fleet-revoke:v1\x00"` |

### 7.2 Normative Fleet Courier `RFC 8785 JCS` Schemas & Watermark Verification (`ADR-CAND-26B`, [`contracts/schemas/rate-card-v3-and-courier-v1.schema.json`](./contracts/schemas/rate-card-v3-and-courier-v1.schema.json))

1. **`.tpinventory` (`FleetInventoryCourierV1` — `Spoke -> Hub`, Signed by Spoke Vault `Ed25519` Private Key):**
   ```json
   {
     "envelope_kind": "tanpopo.fleet.inventory.v1",
     "domain_separator": "tanpopo:fleet-inventory:v1",
     "fleet_id": "flt_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "spoke_id": "spk_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "hub_epoch": 3,
     "inventory_seq": 84,
     "captured_at_ms": 1795916400000,
     "tanpopo_version": "1.0.0",
     "crypto_profile": "GOFIPS140_V1_ON",
     "storage_engine": "postgres16",
     "config_manifest_merkle_root": "9a1f000000000000000000000000000000000000000000000000000000000001",
     "lockfile_sha256": "bfe7000000000000000000000000000000000000000000000000000000000002",
     "advisory_watermark_id": "TANPOPO-SA-2026-0014",
     "acked_promote_seq": 12,
     "acked_revoke_seq": 5,
     "health_summary": { "overall": "HEALTHY", "ready_dataplane_nodes": 4, "valkey_status": "HEALTHY" },
     "signature": { "key_id": "spk_key_01", "alg": "Ed25519", "sig_b64": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==" }
   }
   ```
2. **`.tppromote` (`FleetPromoteCourierV1` — `promote-envelope.jcs.json`, `Hub -> Spoke`, Signed by Hub `hub_promote_pub` + Four-Eyes Approval for `PROD_CANARY`/`PROD`/`AIRGAP`):**
   ```json
   {
     "envelope_kind": "tanpopo.fleet.promote.v1",
     "domain_separator": "tanpopo:fleet-promote:v1",
     "promotion_id": "fpr_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "fleet_id": "flt_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "hub_epoch": 3,
     "target_spoke_id": "spk_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "source_stage": "STAGING",
     "target_stage": "PROD",
     "monotonic_seq": 13,
     "issued_at_ms": 1795916400000,
     "expires_at_ms": 1796175600000,
     "four_eyes_approval_id": "apr_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "workspace_manifest_merkle_root": "7d2a000000000000000000000000000000000000000000000000000000000003",
     "secret_slot_refs": [{ "logical_slot_name": "primary_openai", "expected_secret_kind": "API_KEY" }],
     "slot_remappings": { "primary_openai": "sec_01jc8x9p2m4n6q8r0s2t4v6w8y" },
     "lockfile_sha256": "bfe7000000000000000000000000000000000000000000000000000000000002",
     "bundled_artifacts": [{ "path": "artifacts/guard.tpkg", "tree_merkle_sha256": "bfe7000000000000000000000000000000000000000000000000000000000004", "size_bytes": 18432 }],
     "signature": { "key_id": "hub_promote_2026", "alg": "Ed25519", "sig_b64": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==" }
   }
   ```
3. **`.tprevoke` (`FleetRevokeCourierV1` — `Hub -> Spoke`, Mandatory M-of-N Dual-Custody Co-Signed by `SECURITY_REVIEWER` + `OPERATOR`, `F-SEC-03`):**
   ```json
   {
     "envelope_kind": "tanpopo.fleet.revoke.v1",
     "domain_separator": "tanpopo:fleet-revoke:v1",
     "directive_id": "fdr_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "fleet_id": "flt_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "hub_epoch": 3,
     "target_spoke_id": "spk_01jc8x9p2m4n6q8r0s2t4v6w8y",
     "monotonic_seq": 6,
     "issued_at_ms": 1795916400000,
     "expires_at_ms": 1798508400000,
     "directive_kind": "QUARANTINE_EXTENSION",
     "directive_payload": {
       "package_id": "@vendor/jira-sync",
       "tree_merkle_sha256": "11ab000000000000000000000000000000000000000000000000000000000005",
       "enforce_fleet_floor": true,
       "reason": "Emergency CVE quarantine across all enrolled spokes"
     },
     "cosignatures": [
       { "key_id": "hub_ciso_root_1", "role": "SECURITY_REVIEWER", "alg": "Ed25519", "sig_b64": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==" },
       { "key_id": "hub_sre_root_2", "role": "OPERATOR", "alg": "Ed25519", "sig_b64": "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA==" }
     ]
   }
   ```
4. **Deterministic Spoke Verification & Monotonic Watermark Algorithm:**
   1. Verify `Ed25519` signature(s): for `.tpinventory` and `.tppromote`, verify over `domain_separator || "\x00" || key_id || "\x00" || JCS(unsigned_envelope)`; for `.tprevoke` (including `LIFT_DIRECTIVE`), require `>= 2` distinct trusted emergency root keys (`HubTrustRootSetV1`, disjoint `hub_ciso_root_*`/`sec_root_*` vs `hub_sre_root_*`/`ops_root_*`) spanning both `SECURITY_REVIEWER` and `OPERATOR` verified over `"tanpopo:fleet-revoke:v1\x00" || role || "\x00" || key_id || "\x00" || JCS(unsigned_envelope)` (`on failure: HTTP 422 invalid_promotion_signature / ExitContract 22 + CRITICAL SYSTEM audit alert`, `SEC-T04-04`, `AC-152-02, AC-153-02`).
   2. Verify `envelope.fleet_id == self.fleet_id && envelope.target_spoke_id == self.spoke_id` (`rejecting cross-spoke substitution 422 cross_spoke_audience_mismatch`) and `now_ms < envelope.expires_at_ms`.
   3. Lock `fleet_directive_watermarks` row `(fleet_id, spoke_id, stream_kind)` and verify `(hub_epoch > last_applied_hub_epoch) || (hub_epoch == last_applied_hub_epoch && monotonic_seq > last_applied_seq)` (`rejecting replays/out-of-order envelopes across Hub key epochs with HTTP 409 replay_watermark_rejected`).
   4. Intersect against `local_constitution_jcs_json` (`rejecting any .tppromote widening local residency/ZDR/trust ceilings, and rejecting any .tprevoke carrying non-restrictive PERMIT/route/secret-read fields`).
   5. Commit state changes + advance `(last_applied_hub_epoch, last_applied_seq) = (hub_epoch, monotonic_seq)` atomically in `1` SQL transaction, and emit a signed `.tpinventory` receipt (`acked_*_seq = monotonic_seq`).
