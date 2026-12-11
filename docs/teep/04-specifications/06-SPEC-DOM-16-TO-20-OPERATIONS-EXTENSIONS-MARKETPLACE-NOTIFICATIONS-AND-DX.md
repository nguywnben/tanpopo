# 06 — Normative Specification: Infrastructure Operations, Extension Platform & Polyglot SDK, Curated Marketplace, Notifications & Developer Experience (`DOM-16` .. `DOM-20`, `FEAT-095` .. `FEAT-124`)

- **Document ID:** `TEEP-04-DOC-06`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Governed Scope (`SCEN-E`, `30` Features):** `DOM-16` (`FEAT-095..099`), `DOM-17` (`FEAT-100..104`), `DOM-18` (`FEAT-105..111`), `DOM-19` (`FEAT-112..118`), `DOM-20` (`FEAT-119..124`)
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)** *(All `15` `ADR-CAND-*` records ratified: `PROPOSED` → `ACCEPTED_AT_TEEP_03_GATE`)*
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TEEP-05` wave decomposition, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**; all `20` `FND-*`, historical `DEF-*`, `PG-001..014`, `RR-001..029`, and `COND-PO-01..05` remain **`OPEN / UNVERIFIED_IN_PRODUCTION`** per `SPEC-RECON-04`).*
- **Normative Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`) · [`12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md`](./12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md) · [`13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md`](./13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) · [`ADR-CAND-04`](../03-architecture/12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md) · [`ADR-CAND-11`](../03-architecture/12-ADR-REGISTER/ADR-CAND-11-POLYGLOT-WASM-GUEST-SDK-AND-ABI.md) · [`ADR-CAND-15`](../03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md) · [`ADR-CAND-16`](../03-architecture/12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md) · [`ADR-CAND-23`](../03-architecture/12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md) · [`ADR-CAND-27`](../03-architecture/12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) · [`CONSTRAINTS.md`](../../../CONSTRAINTS.md)

---

## 1. Deployment Topologies (`Mode A..F`), Plane Isolation & Zero-Drop Drain (`DOM-16`, `FEAT-095..099`)

### 1.1 Normative Six-Mode Deployment Topology Contract (`BRULE-058`)

Every Control-Plane DTO, CLI command, Helm value validation rule, and Console workspace MUST maintain strict, non-conflated architectural boundaries across all six deployment modes (`BRULE-058`):

| Mode | Canonical Identifier | Process & Listener Topology | Persistence, Cache & Key Custody | Partition / Quorum Invariant |
|---|---|---|---|---|
| **`Mode A`** | `STANDALONE_SQLITE` | `1` process (`tanpopo serve --role=all`); shared `--listen` or optional `--admin-listen`. | Pure-Go `modernc.org/sqlite` (`WAL`, `STRICT` target DDL per `SPEC-RECON-01`), local quota `StagingStore`, env/file or KMS `KEK`, local Tombstone Witness + Anchor (`MODE_A_LOCAL_NON_BYZANTINE_WITNESS`). | Zero external daemons (`REJ-003, 004`); `< 90s` `[HYPOTHESIS]` `/setup` (`PER-01`). |
| **`Mode B`** | `COMPACT_HA_COMPOSE` | `2..4` unified `--role=all` nodes behind L4/L7 load balancer (`optional --admin-listen`). | Shared PostgreSQL `16+` (`SCHEMA tanpopo`, `5`-role `FORCE RLS`) + Valkey `8+` (`primary + replica`), Cloud KMS or Vault Transit. | `min_dataplane_nodes >= 1`; two-stage `--prestop-wait` + `--drain-timeout` (`RR-020`). |
| **`Mode C`** | `ENTERPRISE_SPLIT_HA` | Horizontally scaled `--role=data-plane` pods (`Planes 1..3` only) + isolated `--role=control-plane` pods (`Plane 4` on `--admin-listen`). | Partitioned PostgreSQL `16+` + Valkey Sentinel/Cluster + VPC S3/GCS `StagingStore` & `WORM` Object Lock + `2`-of-`2` independent `TombstoneWitness` + `WitnessTipAnchor`. | Target `>= 10,000 RPS` across `4+` DP pods `[HYPOTHESIS]` (`NFR-001`), `10,000` orgs (`NFR-009`). |
| **`Mode D`** | `AIRGAPPED_ENCLAVE` | `Mode A` or `Mode C` booted with `--offline` (`TANPOPO_OFFLINE=true`); external feeds disabled. | SQLite or internal PG16 + internal PKCS#11 HSM / Vault Transit + separate internal Compliance `WORM` witness domain. | **`0` outbound public DNS/TCP/HTTPS packets** (`NFR-012`); dual-engine `.tpbundle` courier sync (`FEAT-111`). |
| **`Mode E`** | `SOVEREIGN_REGIONAL_CELLS` | Shared Enterprise Control Plane + jurisdiction-pinned Regional Data-Plane Cells (`cel_*`, `FEAT-138` in [`07-SPEC-DOM-21-TO-23`](./07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md)). | Per-cell local DB, Valkey, `StagingStore`, and regional KMS `DEK`s; conserved `REGIONAL_CELL` `budget_lease_allocations`. | **`0` cross-border prompt/trace/capsule replication**; `>= 4h` `[HYPOTHESIS]` autonomous WAN partition survival (`NFR-008`, `TENS-T03-01`). |
| **`Mode F`** | `MULTI_INSTANCE_FLEET` | `1` Fleet Hub + `N` independent `Mode A..D` Spoke installations (`spk_*`, `FEAT-151..153` in [`08-SPEC-DOM-24-TO-26`](./08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md)). | **100% independent DB and Vault `KEK`/`DEK` per spoke** (`Hub stores 0 spoke root secrets`, `BRULE-057`). | Spoke outbound HTTPS pull or offline signed `.tpinventory` / `.tppromote` / `.tprevoke` couriers (`ADR-CAND-26B`). |

### 1.2 Cluster Node Quorum, Tombstones, KEK Inventory & Degradation Contracts (`FEAT-095`, `LC-21`)

1. **Dual-Engine Schema Evolution (`cluster_nodes` & `distributed_leases` — Group G8, `SPEC-RECON-01, 05`):**
   ```sql
   -- SQLite STRICT target DDL (1:1 mapped to PostgreSQL 16 SCHEMA tanpopo with VARCHAR/BIGINT/BOOLEAN/JSONB)
   CREATE TABLE cluster_nodes (
       node_id                              TEXT NOT NULL CHECK (length(node_id) <= 128),
       role                                 TEXT NOT NULL CHECK (role IN ('all', 'control-plane', 'data-plane')),
       state                                TEXT NOT NULL DEFAULT 'READY_SERVING' CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST')),
       listen_addr                          TEXT NOT NULL DEFAULT '' CHECK (length(listen_addr) <= 128),
       admin_listen_addr                    TEXT CHECK (admin_listen_addr IS NULL OR (length(admin_listen_addr) <= 128)),
       tanpopo_version                      TEXT NOT NULL DEFAULT '' CHECK (length(tanpopo_version) <= 64),
       crypto_profile                       TEXT NOT NULL DEFAULT 'STANDARD_GO_STDLIB' CHECK (crypto_profile IN ('STANDARD_GO_STDLIB', 'GOFIPS140_V1_ON', 'GOFIPS140_V1_ONLY')),
       config_epoch                         INTEGER NOT NULL DEFAULT 0 CHECK (config_epoch >= 0),
       snapshot_age_ms                      INTEGER NOT NULL DEFAULT 0 CHECK (snapshot_age_ms >= 0),
       health                               TEXT NOT NULL DEFAULT 'unknown' CHECK (length(health) <= 24),
       storage_engine                       TEXT NOT NULL DEFAULT 'sqlite_wal' CHECK (length(storage_engine) <= 24),
       wal_bytes                            INTEGER NOT NULL DEFAULT 0 CHECK (wal_bytes >= 0),
       loaded_kek_ids_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(loaded_kek_ids_json)),
       valkey_status                        TEXT NOT NULL DEFAULT 'DISABLED_STANDALONE' CHECK (valkey_status IN ('DISABLED_STANDALONE', 'HEALTHY', 'DEGRADED_LOCAL_FALLBACK', 'DEGRADED_SQL_FALLBACK', 'DISCONNECTED')),
       valkey_checkpoint_lag_ms             INTEGER NOT NULL DEFAULT 0 CHECK (valkey_checkpoint_lag_ms >= 0),
       otlp_dropped_spans                   INTEGER NOT NULL DEFAULT 0 CHECK (otlp_dropped_spans >= 0),
       active_streams                       INTEGER NOT NULL DEFAULT 0 CHECK (active_streams >= 0),
       last_heartbeat_ms                    INTEGER NOT NULL DEFAULT 0 CHECK (last_heartbeat_ms >= 0),
       last_heartbeat_at_ms                 INTEGER NOT NULL DEFAULT 0 CHECK (last_heartbeat_at_ms >= 0),
       started_at_ms                        INTEGER NOT NULL,
       stopped_at_ms                        INTEGER,
       PRIMARY KEY (node_id)
   ) STRICT;
   ```
2. **Truthful Quorum & Tombstone Rules (`FND-014`, `DEF-072`, `PG-007`, `RR-010`):**
   - Graceful node exit MUST `UPDATE cluster_nodes SET state = 'STOPPED_TOMBSTONED', active_streams = 0, stopped_at_ms = :now` (**never** `DELETE FROM cluster_nodes`).
   - Nodes missing `> 3 * heartbeat_interval_ms` (`default 3 * 5000ms = 15000ms`) transition automatically to `STALE_LOST`.
   - `GET /admin/v1/ops/cluster-status` (`OPERATOR`-only; `ORG_OWNER` receives non-disclosing `403` per `AC-095-04`) computes `live_dp_count = COUNT(*) WHERE role IN ('all', 'data-plane') AND state = 'READY_SERVING'`:
     - `live_dp_count == 0` → `overall_status = "CRITICAL_NO_DATAPLANE"` (`0` synthetic `primary` rows fabricated).
     - `0 < live_dp_count < min_dataplane_nodes` OR `valkey_status != 'HEALTHY'` (when configured) OR `otlp_dropped_spans_delta > 0` → `overall_status = "DEGRADED"` (triggering deduplicated `cluster.valkey_fallback` / `cluster.quorum_degraded` notification and `TDS` `AlertBanner` `PG-007`).
     - Otherwise → `overall_status = "HEALTHY"`.
   - **Per-Node `KEK` Ring Skew Fence (`BR-095-02`, `BRULE-032`):** `POST /admin/v1/vault/keks/{kekId}:retire` inspects `loaded_kek_ids_json` across all `READY_SERVING` and `MAINTENANCE_DRAINING` nodes; if any active node has not yet loaded the replacement primary `KEK` or still relies solely on `{kekId}`, retirement fails closed with `HTTP 409 kek_ring_skew_detected` listing the skewed `node_id`s (`AC-095-03`).
   - **Maintenance Lockout Guard (`BR-095-03`, `AC-095-04`):** `POST /admin/v1/ops/cluster-nodes/{nodeId}:maintenance` (`{"draining": true, "force_maintenance_outage": false}`) rejects with `HTTP 409 quorum_would_drop_to_zero` whenever `live_dp_count - 1 == 0` unless `force_maintenance_outage: true` is explicitly supplied.

### 1.3 Two-Stage Zero-Drop Rolling Drain & Long-Session Reconnect Notice (`ADR-CAND-23`, `TENS-T03-03`, `RR-020`)

1. **Stage 1 — `preStop` Readiness Fencing (`--prestop-wait` / `TANPOPO_PRESTOP_WAIT`, default `5s` in HA Helm/Compose, `0s` local CLI default, max `30s`):**
   - Immediately upon `SIGTERM` or `MAINTENANCE_DRAINING` toggle:
     1. Atomic `draining.Store(true)` flips `GET /readyz` to `HTTP 503 {"status":"draining"}` and updates `cluster_nodes.state = 'MAINTENANCE_DRAINING'`.
     2. `--listen` **remains open and accepts new connections** throughout `preStopWait` so in-flight L4/L7 load-balancer endpoint-removal races (`historical RR-020 1/575 = 0.17% drop`) are absorbed with `0` connection resets.
2. **Stage 2 — Bounded Turn Drain & Finite Reconnect Notice (`--drain-timeout` / `TANPOPO_DRAIN_TIMEOUT`, default `90s`, max `300s`, `TENS-T03-03`):**
   - After `preStopWait` elapses, `--listen` stops accepting new TCP sockets while all in-flight HTTP, SSE, and batch turns `<= drain_timeout` run to completion and commit `Uint128Pico` settlements (`targeting 0 dropped bounded streams [HYPOTHESIS]`, `NFR-010`).
   - **Finite Drain Trade-Off for Sessions `> drain_timeout` (`TENS-T03-03`):** At `T_deadline - 15s` (or at the next clean turn boundary once draining begins), active long-lived sessions (`15–60m` `/v1/realtime` WebSockets, `/mcp` `subscriptions/listen` streams, `/admin/v1/traces/tail`) receive a deterministic protocol drain notice before WebSocket `1001 Going Away` / clean SSE EOF:
     - Realtime WebSocket control frame: `{"type":"tanpopo.session.draining","reconnect_after_ms":0,"deadline_ms":1795916490000,"resume_ticket":"rst_<hmac_token>"}`.
     - SSE stream event: `event: server.draining\nretry: 250\ndata: {"reason":"node_draining","deadline_ms":1795916490000}\n\n`.
   - **Ordered Multi-Listener Shutdown (`BR-098-02`):** `serve.go` drains `--listen` completely **first**, flushes final `usage_settlements` and `valkey_hold_checkpoints`, then shuts down `--admin-listen`, then `--metrics-listen`, and writes `cluster_nodes.state = 'STOPPED_TOMBSTONED'`.

### 1.4 Physical `--admin-listen` Isolation (`FEAT-098`, `DEC-CAND-14=A`, `FND-019`)

- **CLI Flag & Env (`1:1` Parity):** `--admin-listen <host:port>` <-> `TANPOPO_ADMIN_LISTEN_ADDR` (`--admin-tls-cert`, `--admin-tls-key`, `--admin-tls-client-ca` <-> `TANPOPO_ADMIN_TLS_*`).
- **Dual-Mux Physical Separation (`BR-098-01..03`):**
  1. When `--admin-listen` is set, `cmd/tanpopo/serve.go` creates two independent `http.Server` + `http.ServeMux` instances:
     - `workloadMux` (`--listen`): mounts **only** Plane 1 (`/v1/*`), Plane 2 (`/native/*`), and Plane 3 (`/mcp`, `/.well-known/agent-card.json`, `/extendedAgentCard`, `/message:*`, `/tasks/*`, `/a2a/*`). Requests to `/admin/*`, `/scim/*`, `/setup`, `/login`, or SPA static paths hit bare `404 page not found` (`0` `WWW-Authenticate`, `0` `X-CSRF-Token`, `0` header hint that Admin exists).
     - `adminMux` (`--admin-listen`): mounts **only** Plane 4 (`/admin/v1/*`, `/scim/v2/*`, `/setup`, `/login`, embedded `TDS` Web Console SPA); workload `/v1/*` calls on `--admin-listen` return `404`.
  2. **Fail-Closed Bind (`AC-098-03`):** If `net.Listen("tcp", adminListenAddr)` fails (e.g., `EADDRINUSE`), `tanpopo serve` closes `--listen` immediately before serving a single packet and exits with code `30` (`ExitInternal`) / `2` (`ExitValidation` on malformed addr) — never falling back to single-port Admin exposure.
  3. **Same-Origin Playground Dispatch (`AC-098-02`):** Studio Playground on `--admin-listen` invokes `POST /admin/v1/playground/dispatch` (authenticated via `__Host-tanpopo_session` + `X-CSRF-Token` + short-lived `pg-*` server-minted VKey) which dispatches in-process to the Data-Plane handler (`or internal mTLS DP upstream in split Mode C`), preserving `SameSite=Strict` cookies with `0` browser CORS relaxation.
  4. **Doctor Alignment (`FND-019`):** `tanpopo doctor` inspects both live config and `TANPOPO_ADMIN_LISTEN_ADDR`, probing port availability pre-boot or verifying `404` non-disclosure on `--listen` + TLS/auth readiness on `--admin-listen` when `--live-probe` is requested.

### 1.5 Dual-Engine Break-Glass Ops, Verified Backups, Helm/FIPS & Live Diagnostics (`FEAT-096, 097, 099`)

1. **Dual-Engine Break-Glass & Verified Backup/PITR (`FEAT-096`, `ADR-CAND-16`, `ADR-CAND-27`):**
   - `storage.OpenAdminMaintenanceStore(ctx, dsnOrPath)` unifies SQLite (`--db`) and PostgreSQL `16` (`--pg-dsn-file` / `TANPOPO_PG_DSN_FILE`; inline DSN passwords or KEKs on `argv` abort immediately with exit code `14` `ExitSecurity`, `AC-096-04`). On PostgreSQL, maintenance commands verify `rolsuper = false AND rolbypassrls = false` on runtime app pools (`executing cross-org envelope checks exclusively via audited tanpopo_definer SECURITY DEFINER functions per ADR-CAND-12`).
   - `tanpopo backup create | verify | verify-pg | restore | drill` executes the **`5`-Gate Fail-Closed Verification Pipeline** (detailed DDL in [`08-SPEC-DOM-24-TO-26`](./08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md) §2.5 & CLI grammar in [`12-CLI-SPEC`](./12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md) §2): (1) `100%` Vault `KEK->OrgDEK->ProjectDEK->secret_credentials` AEAD tag verification (`zeroizing unwrapped bytes immediately`), (2) `VerifyAuditChain` across `audit_partition_seals` + `audit_events`, (3) `Uint128Pico` ledger & `EXPIRED_UNCERTAIN_QUARANTINED` lease conservation, (4) `6`-invariant `WitnessTipAnchor` + `TombstoneWitness` replay **before** `CheckServingReady()` opens `/readyz` (`0` break-glass resurrection flags, `BRULE-033, 055`), and (5) Ed25519-signed `restore-drill-receipt.jcs.json` with empirical `achieved_rpo_ms` and `achieved_rto_ms`.
2. **Production Helm Chart, Rootless Containers & `GOFIPS140=v1.0.0` Profile (`FEAT-097`, `ADR-CAND-16`):**
   - `charts/tanpopo` (`values.schema.json` strict Draft `2020-12`): validates `mode: standalone | compact-ha | split`, hard-rejecting `mode == "split" && storage.engine == "sqlite"` (`AC-097-03`). All PodSpecs enforce `securityContext.runAsNonRoot: true`, `runAsUser: 65532` (`omitted when openshift.arbitraryUid=true`), `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile.type: RuntimeDefault`, `PodDisruptionBudget`, `NetworkPolicy`, and `lifecycle.preStop` (`["/bin/tanpopo", "ops", "prestop-sleep", "--duration=5s"]` — zero `/bin/sh` needed in distroless!).
   - **`tanpopo-fips` Build Profile (`BR-097-03`):** Built via `CGO_ENABLED=0 GOFIPS140=v1.0.0 go build -tags=tanpopo_fips ./cmd/tanpopo` (`default GODEBUG=fips140=on`). At startup, verifies `crypto/fips140.Enabled() == true`, restricts TLS to `TLS 1.3` / `TLS 1.2` NIST ECDHE (`P-256`, `P-384`, `ML-KEM-768+P-256`) + `AES-GCM` (`rejecting ChaCha20-Poly1305 and X25519 when fips140=only`, `AC-097-03`), seals all `v2` Vault/Staging/Backup ciphertexts via `cipher.NewGCMWithRandomNonce`, and reports `crypto_profile` + `[REGULATORY_ASSUMPTION]` CMVP `#5247` (`[VENDOR_CLAIM]`) scope honestly (`BRULE-035`).
3. **Remediating All `4` RC9 `404` Admin Routes & Bidirectional OpenAPI Parity (`FEAT-099`, `FND-006`):**
   - **`GET /admin/v1/openapi.json`** (`and GET /v1/openapi.json` when enabled): serves embedded canonical OpenAPI `3.1.0` JSON (`ETag: "sha256:..."`, `0` external CDN URLs), rendered offline in Console `DevTools -> API Explorer` (`SCR-15`).
   - **`POST /admin/v1/diagnostics/smoke-test`** (`OPERATOR` / `ORG_OWNER` scoped): executes hermetic zero-egress checks (`db_rls_ping`, `vault_dek_roundtrip`, `snapshot_ready`, `wazero_canary_sandbox`, `valkey_ping`, `loopback_resolver_dryrun`) returning `200 OK` (`{"overall":"PASS","duration_ms":...,"checks":[...]}` target `< 500 ms` `[HYPOTHESIS]`, `0` external packets, `USD 0` vendor spend).
   - **`POST /admin/v1/diagnostics/support-bundle`**: streams `application/gzip` (`.tar.gz`, hard cap `<= 25 MiB` `MaxSupportBundleBytes`) containing `doctor.json`, sanitized `config_workspace_revisions` head (`SecretSlotRef`s only), `cluster-status.json`, redacted ring-buffer logs, and `redaction-manifest.jcs.json`. Identifiers hash via per-bundle ephemeral `HMAC-SHA256(bundle_salt, id)`; `CanaryScanner` inspects every tar entry pre-write (`aborting stream if >= 1 secret/prompt pattern matches`), `FORCE RLS` restricts `ORG_OWNER` bundles strictly to caller `org_id` (`403` if `include_system_internals: true` is requested by non-`OPERATOR`, `AC-099-03`), and `audit_events` appends `diagnostics.support_bundle_exported`.
   - **`PUT /admin/v1/settings/retention`** (`If-Match` guarded): persists per-org TTL windows (`traces_days`, `settlement_detail_days`, `debug_capsules_hours <= 72`, `staged_files_hours`) driving wired `ttl.NewCleaner` + `PartitionManager.DetachAndDropExpired` while consulting active `5D` `legal_hold_matters` (`FND-004 #3`, `FND-006`).
   - **Bidirectional CI Route Parity Gate:** `scripts/ci/check.go --openapi-parity` parses `openapi/admin-v1.yaml` and `openapi/dataplane-v1.yaml` and asserts exact two-way set equality `(Method, PathTemplate)` against registered `http.ServeMux` routes (`spec \ router == ∅ && router \ spec == ∅`, `AC-099-03`).

---

## 2. Polyglot Extension Platform, `ABI v1.1`, `.tpkg` Merkle Signing & Declarative UI (`DOM-17`, `FEAT-100..104`)

### 2.1 Twelve Backend/Declarative Categories & Seven Kernel Invariants (`FEAT-100`, `REC-02B-04`, `BRULE-044`)

All `12` backend/declarative extension categories plus orthogonal `ui_contributions` (`FEAT-104`) execute inside the `CGO_ENABLED=0` Host Kernel under **seven non-overridable invariants (`BRULE-044`)**: (1) `0` raw Vault secrets in guest/sidecar RAM, (2) `0` unguarded sockets bypassing `SSRFGuardDialer`, (3) `0` widening of ancestor residency/`RBAC`/`ABAC` ceilings, (4) `0` mutation of settled `Uint128Pico` ledgers, (5) `0` bypass of PostgreSQL `FORCE RLS` or `JCS` audit chains, (6) `0` 3P JS or `<iframe>` execution on the Console origin, and (7) `0` bypass of `Delta-P` consent or emergency quarantine.

| Cat # | `ExtensionKind` Enum | Allowed Tiers | `runtime.proto` `v1.1` RPCs / Artifacts | Default Arena / Deadline (`[DESIGN_PROPOSAL]`) | Fault Posture & Kernel Fence |
|---:|---|---|---|---|---|
| `1` | `PROVIDER_ADAPTER` | `T1`, `T2`, `T3` | `BuildValidationProbe`, `VerifyValidationResult`, `TransformRequest`, `TransformResponse`, `TransformStreamChunk`, `NormalizeError`, `ExtractUsage`, `InspectNativeRequest`, **`DiscoverModels`** | `16 MiB` / `5 ms` (`1 ms`/chunk) | `FAIL_CLOSED` (triggers pre-first-token route failover if configured; `BlobRef > 64 KiB` stays in Host RAM). |
| `2` | `AUTH_PROVIDER` | `T1`, `T2`, `T3` | **`EvaluateAuth`** (inbound IdP/WIF claim mapping + blind outbound `outbound_credential_injections` / `token_exchange_probe` via `BlindHostCredentialBroker`) | `16 MiB` / `10 ms` | `FAIL_CLOSED` (`401`/`503`; `0` raw secrets in guest; mapped claims intersected monotonically with parent `ABAC` ceiling `BRULE-029`). |
| `3` | `ROUTING_STRATEGY` | `T2` (`0` net) | **`ScoreCandidates`** (`Rust`, `Go`, or `Tier-TS-AOT` only) | `8 MiB` / `1 ms` | `FAIL_OPEN_TO_CORE_SCORER`; invoked **strictly after** Core `Resolver` Steps `1..5` hard governance/residency pruning (`AC-100-02`, `BRULE-013`). |
| `4` | `GUARDRAIL_PROCESSOR` | `T1`, `T2`, `T3` | `EvaluateGuardrail`, **`EvaluateStreamWindow`** | `16 MiB` / `10 ms` (`T2`), `50 ms` (`T3`) | `FAIL_CLOSED` on mandatory `BRULE-026` blocking/redacting rules (`AC-100-04`); `LOG_ONLY` permitted solely for shadow policies; `inspectRequestBody: false` strips body before entry. |
| `5` | `CACHE_STRATEGY` | `T2`, `T3` | **`LookupSemanticCache`**, **`StoreSemanticCache`** | `16 MiB` / `15 ms` | `FAIL_OPEN_BYPASS_CACHE`; executes **after** `BRULE-026` scrub; Host prefixes partition `(org_id, project_id)` (`BRULE-021, 022`). |
| `6` | `CONTEXT_TRANSFORMER` | `T1`, `T2`, `T3` | **`TransformContext`** (preambles `FEAT-089`, PII tokenization `FEAT-136`, RAG `FEAT-133`) | `16 MiB` / `15 ms` (`<= 100 ms` w/ RAG) | `FAIL_CLOSED` when policy marks transform mandatory; executes **before** Phase-1 `Uint128Pico` pre-hold so added tokens are reserved (`AC-100-03`). |
| `7` | `TELEMETRY_EXPORTER` | `T1`, `T2`, `T3` | **`ExportTelemetryBatch`** | `16 MiB` / async batch (`<= 10 s`) | `ASYNC_BUFFERED_RETRY` (`FAIL_CLOSED_STRICT` opt-in solely for `FEAT-137` `WORM` archival). |
| `8` | `NOTIFICATION_SINK` | `T1`, `T2` | **`FormatNotification`** | `16 MiB` / async outbox (`<= 5 s`) | `ASYNC_OUTBOX_RETRY` → `DEAD_LETTERED` (`LC-19`, `BRULE-048`). |
| `9` | `CATALOG_FEED` | `T1`, `T2` | **`ParseCatalogFeed`** | `32 MiB` / background (`<= 30 s`) | `QUARANTINE_ON_ANOMALY` (`> ±25%` unit-price delta enters `catalog_price_quarantines`, `BRULE-007`). |
| `10` | `TOOL_CONNECTOR` | `T1`, `T2`, `T3` | **`InvokeToolConnector`** (OpenAPI `3.1` / GraphQL / SaaS REST → MCP) | `16 MiB` / `10 ms` transform | `FAIL_CLOSED`; unknown operations default to `MUTATING/RESTRICTED` (`0` blind retries, `BRULE-037`). |
| `11` | `AGENT_MIDDLEWARE` | `T2`, `T3` | **`EvaluateAgentMiddleware`** (`A2A` task filter, external CI eval adapter `FEAT-094`) | `16 MiB` / `10 ms` (`A2A`) | `FAIL_CLOSED` on delegation/eval boundary; enforces `max_suite_budget` & `BRULE-026`. |
| `12` | `SOLUTION_PACK` | `T1` (`0` code) | Declarative `variables.schema.json` + `resources/*.yaml` (`FEAT-147`) | Plan/Apply (`<= 5 s`) | `ATOMIC_PLAN_ROLLBACK` (`If-Match`, `@sha256` pins, `0` raw secrets `BRULE-054`). |

### 2.2 `wazero` Persistent Reactor Pool, Per-Org `DRR` Scheduler & Additive `ABI v1.1` (`ADR-CAND-11`, `FEAT-100, 102`)

1. **`wazero v1.11.0` Sandbox & `DRR` Fair Queue (`internal/extension/wasm`, `NFR-004`):**
   - Wasm proposals enabled: `bulk-memory-operations`, `sign-extension-ops`, `nontrapping-float-to-int`, `reference-types`; `MaxWasmTables = 4`, `MaxWasmTableElements = 65536`, `MaxWasmMemories = 1`, `DefaultMemoryLimitPages = 256` (`16 MiB`; admin-consented enterprise override cap `<= 1024` pages = `64 MiB`), `WithCloseOnContextDone(true)`.
   - **Persistent Reactor Lifecycle:** Modules export `_initialize` (`rejected if _start is exported`), `tanpopo_abi_version() -> i32` (`returns 0x0001_0001 for v1.1`), `tanpopo_guest_alloc(size: u32) -> u32`, `tanpopo_guest_free(ptr: u32, size: u32)`, and `tanpopo_invoke(op_code: u32, req_ptr: u32, req_len: u32) -> u64` (`(resp_ptr << 32) | resp_len`). Slots remain warm across calls (`not reinstantiated merely for mutable __stack_pointer`), and are **immediately destroyed, zeroized (`clear(mem)`), and replaced** upon any Wasm trap, `FaultKindOOM`, `FaultKindTimeout`, `FaultKindABIViolation`, `proc_exit`, post-GC memory `> 12 MiB` (`192` pages), or `config_epoch` rotation.
   - **Deficit Round-Robin (`DRR`) Multi-Tenant Scheduler:** When all warm slots for an extension are busy, waiting callers enqueue into per-`org_id` sub-queues serviced with `Quantum = 5000 us` of wall execution time per round (`max_waiting_per_org = 128`, shedding excess noisy-neighbor callers with `HTTP 429 extension_sandbox_queue_saturated` + `Retry-After: 1` without starving sibling tenants).
   - **Scoped `FaultGuard` & `DEF-082` Quarantine Preservation:** Trips per-installation quarantine (`LC-18 -> QUARANTINED`) if `>= 5` traps/OOMs/timeouts occur within `60s` (`and global FaultGuard only if >= 3 distinct orgs trip simultaneously`). Clearing an `emergency_kill_switches` record leaves `extension_installations.state = 'QUARANTINED'` until explicit admin `POST /admin/v1/extensions/{id}:unquarantine` + `:enable` (`preserving DEF-082`).
2. **Thirteen-Symbol Zero-Ambient-Authority `wasi_snapshot_preview1` Allowlist (`AllowedWASISymbolsV1_1`):**
   - Modules with `abi_version == "1.1"` may import **only** from `tanpopo_host_v1` (`blind_http_egress`, `blob_read_range`, `emit_diagnostic_metric`) and the exact `13` `wasi_snapshot_preview1` symbols verified in `ADR-CAND-11 §4.2` (`args_get`, `args_sizes_get`, `clock_time_get`, `environ_get`, `environ_sizes_get`, `fd_close`, `fd_fdstat_get`, `fd_read`, `fd_write`, clock-only `poll_oneoff`, `proc_exit`, request-seeded `ChaCha8` `random_get`, `sched_yield`). Any other import (`path_open`, `sock_*`, `fd_prestat_*`, etc.) fails staging immediately (`HTTP 422 unapproved_wasi_import`, `AC-102-02`).
3. **Additive `runtime.proto` `v1.1` `MediaUsage` & Legacy `ABI v1.0` Host-Boundary Bridge (`CONF-T03-03`):**
   ```protobuf
   message MediaUsage {
     int32 image_count = 1;
     int64 image_pixels = 2;
     double audio_input_seconds = 3 [deprecated = true];  // Forbidden on abi_version >= "1.1"
     double audio_output_seconds = 4 [deprecated = true]; // Forbidden on abi_version >= "1.1"
     int32 document_pages = 5;
     int32 rerank_search_units = 6;
     // Additive ABI v1.1 exact integer & canonical pico-USD string fields (0 wire break):
     uint64 audio_input_millis = 7;
     uint64 audio_output_millis = 8;
     uint64 video_duration_millis = 9;
     uint64 tts_utf8_chars = 10;
     uint64 search_grounding_queries = 11;
     string raw_cost_override_pico_str = 12; // Pattern: "^(0|[1-9][0-9]{0,37})$" or empty
   }
   ```
   - **Normative `NormalizeMediaUsageAtHostBoundary(abiVersion, mu)` Vectors (`internal/extension/wasm`):**
     1. `abiVersion >= "1.1"` and `math.Float64bits(mu.AudioInputSeconds) != 0` (catches `-0.0`, `NaN`, `±Inf`, and any non-zero float) → **REJECT (`ErrDeprecatedFloatMediaUsage` / `FaultKindABIViolation`)**.
     2. `abiVersion == "1.0"` and (`NaN` | `±Inf` | `< 0.0` | `> 86400.0` | (`audio_input_seconds > 0 && audio_input_millis > 0`)) → **REJECT (`FaultKindABIViolation`)**.
     3. `abiVersion == "1.0"` and `audio_input_seconds == 1.2355` → `strconv.FormatFloat(1.2355, 'f', 6, 64)` (`"1.235500"`) → `1,235,500 us` → IEEE-754 `HalfEven` division by `1,000` → **`audio_input_millis = 1236`**, zero out field `3`, emit `DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE` counter (`1.2345s -> 1234ms`, `1.2355s -> 1236ms`; **`0` floats ever enter `internal/finops`**).

### 2.3 Polyglot SDK Profiles (`Go`, `Rust`, Dual-Tier `TS` — `TENS-T03-04`, `FEAT-102`) & Tier-3 Sidecar (`FEAT-101`)

1. **Polyglot Guest SDK Matrix (`Apache-2.0`, `tanpopo plugin init <name> --lang=rust|go|ts|ts-aot --category=<kind>`):**
   - **Rust (`sdk/rust/tanpopo-sdk`):** Compiles to `wasm32-unknown-unknown` / `wasm32-wasip1`; eligible for all `10` executable categories (`#1..#8, #10, #11`) + declarative `#9, #12, ui`.
   - **Go `1.26+` (`sdk/go`):** Compiles via standard `GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared`; eligible for all `10` executable categories.
   - **TypeScript Dual-Profile (`@tanpopo/sdk-ts`, `TENS-T03-04`):**
     - **`Tier-TS-AOT` (`@tanpopo/sdk-ts/aot` via `AssemblyScript`):** Required for `< 1 ms` `#3 ROUTING_STRATEGY` (`ScoreCandidates`) and per-chunk `TransformStreamChunk`.
     - **`Tier-TS-JSSnapshot` (`@tanpopo/sdk-ts` via pre-initialized `QuickJS-ng` Wasm bytecode snapshot with copy-on-write dirty-page reset, `0` runtime `eval`):** Supports Categories `#1` (non-chunk envelope), `#2`, `#4` (turn-level), `#5..#8`, `#10`, `#11` within `<= 16 MiB` arena; `tanpopo plugin validate` hard-rejects `Tier-TS-JSSnapshot` manifests binding `ROUTING_STRATEGY` or `TransformStreamChunk` (`HTTP 422 ts_snapshot_disallowed_on_hot_chunk_hook`).
   - **SemVer ABI Gate (`BR-102-03`, `AC-102-03`):** Every `manifest.yaml` requires `abi_version: "1.1"` (`or legacy "1.0"`) and `min_gateway_version` SemVer; staging fails closed (`HTTP 422 incompatible_extension_abi`) if `running_gateway_semver < min_gateway_version` or `abi_version` is unsupported.
2. **Supervised Tier-3 Sidecar Contract (`FEAT-101`, `RR-023`):**
   - Disabled by default (`--runtime-sidecar-enabled=false` / `TANPOPO_RUNTIME_SIDECAR_ENABLED=false`). Enabling a Tier-3 package requires `OPERATOR` + Four-Eyes approval (`BRULE-031`).
   - Transport: ConnectRPC (`runtime.proto` `v1.1`, max message `4 MiB` + out-of-band `StagingStore` range reader) over `0600` Unix Domain Socket (`--sidecar-socket-dir`) or ephemeral per-boot `SPIFFE mTLS` (`127.0.0.1` / K8s companion container).
   - **Candid Per-OS Confinement Preflight (`AC-101-01..03`):**
     - **Linux:** Spawns inside unprivileged `CLONE_NEWNET` (loopback-only; direct TCP `connect()` returns `ENETUNREACH`, `AC-101-01`), `CLONE_NEWNS` read-only rootfs, `CLONE_NEWPID`, `cgroup v2` `memory.max` / `cpu.max`, and `seccomp-bpf`.
     - **macOS & Windows:** Host-spawned subprocess preflight **fails closed with `ERR_SIDECAR_OS_CONFINEMENT_UNAVAILABLE`** (`AC-101-02`) unless the operator explicitly passes `--allow-unisolated-dev-sidecar` (`non-production warning banner`) or connects to an externally isolated container/pod via `--sidecar-mtls-endpoint`.
   - **Circuit Breaker:** `2` consecutive sidecar crashes/timeouts trip `SM-04` (`enforcing category FAIL_CLOSED -> HTTP 503`, `AC-101-03`) and trigger exponential-backoff supervisor restart (`100ms .. 30s`).

### 2.4 Local Extension Developer CLI & Canonical `JCS` File-Tree Merkle `.tpkg` (`FEAT-103`, `ADR-CAND-04`, `RR-001`)

1. **Unified Packer & `tanpopo.tpkg.manifest.v1.1` Signature (`internal/extension/tpkg`, `FND-003`, `AC-103-01`):**
   - Both `builtin.NewCatalog` and `tanpopo plugin pack` invoke `tpkg.CollectCanonicalTree` over the strict distributable allowlist `{manifest.yaml, plugin.wasm, dist/*.wasm, declarative/*.{yaml,json}, ui/*.json, locales/*.json, schemas/*.json, README.md, CHANGELOG.md, LICENSE, NOTICE}` (`excluding src/**, *.c, *.rs, *.go, *.ts, Makefile, node_modules/**, .DS_Store`).
   - `TEXT_UTF8_LF` files strip optional UTF-8 BOM, convert `\r\n -> \n` (`rejecting invalid UTF-8 or bare \r`), and ensure a single trailing `\n`; `BINARY_VERBATIM` (`.wasm`, `.bin`) hashes raw bytes untouched.
   - `tree_merkle_sha256 = SHA256("tanpopo:tpkg-tree:v1\x00" || JCS(unsigned_manifest))` and `Ed25519` signs `"tanpopo:tpkg-sig:v1\x00" || hex(tree_merkle_sha256) || "\x00" || role || "\x00" || key_id || "\x00" || signed_at_utc`.
   - Archive safety: `manifest.sig.jcs.json` (`<= 128 KiB`) MUST be tar entry `0`; verifier enforces `MaxCompressedArchiveBytes = 32 MiB`, `MaxTotalUncompressedBytes = 64 MiB`, `MaxRatio = 25:1`, `0` symlinks/`..`/`.`-segments, streaming `100%` of entries in memory before writing to disk.
2. **Conformance, Fuzzing, Profiling & Live Preview (`BR-103-01, 02`, `AC-103-02, 03`):**
   - `tanpopo plugin test --fuzz <duration>` runs offline mutation fuzzing across malformed UTF-8, truncated JSON, `17 MiB` allocation bombs, infinite loops, and synthetic `slot_ref_*` secret-echo traps (`writing minimal reproducers to testdata/fuzz/` with `0` outbound sockets).
   - `tanpopo plugin profile` outputs `p50/p95/p99` invocation microseconds and `wazero` linear-memory page high-water marks; `tanpopo plugin dev --watch` serves a loopback `TDS` preview linting all `15` locale catalogs and `tanpopo.ui.v1` constraints (`FEAT-104`, specified normatively in [`13-SEMANTIC-UI-TDS`](./13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §6).

---

## 3. Curated Static Marketplace, `LC-18` Lifecycle, `5`-Tier Trust & `.tpbundle` (`DOM-18`, `FEAT-105..111`)

### 3.1 Static Marketplace Index, Nutrition Labels & 7-Stage Publisher Pipeline (`FEAT-105, 106`, `DEC-CAND-03=A`)

1. **Zero-SaaS-Dependency Catalog & Security Nutrition Labels (`FEAT-105`, `AC-105-01..03`):**
   - Public web catalog and embedded Console Marketplace (`SCR-07`, `marketplace_index_entries`, `marketplace_feed_cursors`) consume static Ed25519-signed `index.jcs.json` + TUF `timestamp.jcs.json` (`0` browser-to-internet fetches; `100%` offline via `.tpbundle` in `Mode D`).
   - Staging recomputes the **Security Nutrition Label** directly from the `.wasm` `ImportSection` + `manifest.yaml` (`execution_tier`, `max_memory_mib`, `inspect_request_body`, `allowed_egress_hosts[]`, `secret_slots[]`, `ui_slots[]`, `spdx_license`, `cyclonedx_sbom_sha256`, `trust_tier`); any discrepancy against catalog metadata rejects fail-closed with `HTTP 422 provenance_nutrition_mismatch` (`AC-105-02`).
   - Non-admin roles (`DEVELOPER`, `SECURITY_REVIEWER`, `FINOPS_VIEWER`) browse `SCR-07` without `403` errors (`AC-105-03`); clicking `Request Org Owner Review` creates an RBAC-routed `notifications_inbox` item (`FEAT-112`) for `ORG_OWNER`s.
2. **Keyless OIDC Publisher Verification & 7-Stage CI Moderation (`FEAT-106`, `AC-106-01..03`):**
   - `@scope/*` namespaces verify via DNS TXT (`_tanpopo- challenge.<domain>`) or GitHub/GitLab OIDC (`Fulcio + Rekor` bundle; `@tanpopo/*` reserved strictly for offline Founder `OFFICIAL_ROOT` keys — `0` static PAT fallback, `AC-106-01`).
   - **7 Automated Stages:** (1) OIDC/namespace provenance, (2) `manifest.yaml` + `tanpopo.ui.v1` + `DEC-004` anti-cookie lint (`blocking chatgpt.com/claude.ai session scraping`), (3) SPDX permissive license scan, (4) reproducible container Wasm build matching `tree_merkle_sha256`, (5) `12`-category conformance cassettes, (6) `>= 30s` `wazero` ABI fuzzing + `CycloneDX 1.6` SBOM + `0` unwaived Critical/High CVEs, and (7) `alpha`/`rc`/`stable` promotion (`auto-promoting patch releases when Delta-P == empty`, `AC-106-03`). `tanpopo marketplace yank` marks versions `YANKED` in `index.jcs.json` without deleting `@sha256` OCI blobs referenced by existing `tanpopo.lock` files.

### 3.2 `LC-18` Extension Lifecycle, `Delta-P` Consent, `5`-Tier Trust & Multi-Source Sync (`FEAT-107..111`)

```mermaid
stateDiagram-v2
    [*] --> DISCOVERED: Catalog / Git / OCI / .tpkg / .tpbundle
    DISCOVERED --> STAGED_PENDING_CONSENT: Verified Signature + Trust Policy\n(Blocked here if Delta-P != empty)
    STAGED_PENDING_CONSENT --> CANARY_ACTIVE: ORG_OWNER / Four-Eyes Approves Delta-P (Pin tanpopo.lock)
    STAGED_PENDING_CONSENT --> ENABLED_ACTIVE: Delta-P == empty OR Explicit 100% Promote
    CANARY_ACTIVE --> ENABLED_ACTIVE: Promote 100%
    CANARY_ACTIVE --> INSTALLED_DISABLED: Rollback / Calm Disable
    ENABLED_ACTIVE --> INSTALLED_DISABLED: Calm Disable (0 Active Refs — DEF-044, 0 Security Alarms)
    INSTALLED_DISABLED --> ENABLED_ACTIVE: Re-Enable
    ENABLED_ACTIVE --> QUARANTINED: FaultGuard Trip / Kill-Switch / CRITICAL_MALICIOUS SA
    CANARY_ACTIVE --> QUARANTINED: FaultGuard Trip / Kill-Switch / CRITICAL_MALICIOUS SA
    QUARANTINED --> INSTALLED_DISABLED: Explicit Admin Unquarantine (DEF-082 — Never Auto-Enables)
    INSTALLED_DISABLED --> UNINSTALLED: Uninstall (0 Active Refs)
```

1. **`Delta-P` Upgrade Consent, Canary Rings & Calm Disable (`FEAT-107`, `DEF-036, 044, 060, 082`):**
   - `ComputeDeltaP(prevManifest, nextManifest)` diffs `categories`, `allowed_egress_hosts`, `inspect_request_body`, `max_memory_mib`, `secret_slots`, `execution_tier`, and `ui_contributions`. Non-empty `Delta-P` holds the upgrade in `STAGED_PENDING_CONSENT` until explicit `ORG_OWNER` (or Four-Eyes) approval stamps `approved_permissions_sha256` into `extension_installations` and `tanpopo.lock`.
   - `POST /admin/v1/extensions/{id}:disable` checks the `8`-layer dependency projection (`FEAT-140`): if referenced by active Connections, Routes, or Policies, returns `HTTP 409 extension_in_use_by_active_resources` listing blocking IDs (`AC-107-02`); otherwise transitions calmly to `INSTALLED_DISABLED` (`0` security incident/kill-switch alerts). Concurrent stale `If-Match` edits return `HTTP 409 optimistic_lock_conflict` (`DEF-036`, `AC-107-03`).
2. **Five-Tier Trust Policy & Day-0 Unsigned Inline Consent (`FEAT-108`, `FND-010`, `DEF-049`):**
   - Canonical ordered tiers: `OFFICIAL (1) < VERIFIED_PARTNER (2) < PRIVATE_ENTERPRISE (3) < COMMUNITY_REVIEWED (4) < UNVERIFIED (5)`.
   - Instance CLI flag `--max-relaxed-plugin-trust` (`default UNVERIFIED` in `Mode A`, configurable e.g. `PRIVATE_ENTERPRISE` in regulated `Mode C/D`) sets an immutable upper bound: `PUT /admin/v1/organizations/{orgId}/extension-policies` (`or environment override`) attempting to relax beyond the instance ceiling fails with `HTTP 403 instance_trust_ceiling_exceeded` (`AC-108-02`, `BRULE-029`).
   - **Unsigned Build Day-0 Remedy (`FND-010`, `AC-108-01`):** Embedded `@tanpopo/*` adapters carry compile-time `TrustedBuiltinTreeSHA256` pins, and when an `ORG_OWNER` stages a local unsigned `.tpkg` in `/setup` or `SCR-07`, the UI renders an inline `@sha256`-pinned trust-consent modal (`0` manual `curl` commands required). PostgreSQL indexes `idx_org_ext_policies_org_env ON tanpopo.org_extension_policies(org_id)` (`FND-002`).
3. **TUF Anti-Freeze/Anti-Rollback Revocations & Single-TX Quarantine (`FEAT-109`, `FND-008, 009`):**
   - Polling is **OFF by default** (`BRULE-056`, `AC-109-01`). On manual/scheduled sync or `.tpbundle` import, TUF verifier checks `root.jcs.json -> timestamp.jcs.json (expires_at > now, version >= cursor.timestamp_ver) -> snapshot.jcs.json -> revocations.jcs.json` (`rejecting stale/downgraded feeds with ALT-TUF-VERIFICATION-FAILED`).
   - Matching a `CRITICAL_MALICIOUS` advisory when `auto_quarantine_critical_sa == true` executes on `SystemOpsStore` (`tanpopo_cp_ops_app`) in **one atomic SQL transaction** (`INSERT emergency_kill_switches` + `UPDATE extension_installations SET state = 'QUARANTINED' WHERE active_version_id IN (SELECT id FROM extension_versions WHERE tree_merkle_sha256 = $1 OR bundle_sha256 = $1)` + `INSERT extension_revocation_actions` + `1` deduplicated `webhook_event_outbox` row per affected `org_id`, `AC-109-02`) followed by immediate Valkey `REVOKE` pub/sub broadcast (`< 5s` stream severing). `VULNERABILITY_HIGH` with `auto_quarantine_on_high_cve == false` blocks new staging (`403`) and alerts `SECURITY_REVIEWER` without interrupting live traffic (`AC-109-03`).
4. **Private Git/OCI/Local/Mirror Sources (`FEAT-110`) & Dual-Engine `.tpbundle` (`FEAT-111`):**
   - `POST /admin/v1/extensions:stage` accepts: (a) multipart `.tpkg`, (b) `git+https://<host>/<repo>.git//<subpath>?ref=<40-or-64-hex-commit-or-signed-tag>` (`rejecting branch refs like ?ref=main with HTTP 422 mutable_git_ref_prohibited`), (c) `oci://<registry>/<repo>@sha256:<digest>`, and (d) enterprise mirror URLs — all fetched via `SSRFGuardDialer` (`blocking 169.254.169.254` & non-allowlisted hosts `403 source_host_not_allowed`, `AC-110-03`) + Vault-sealed `GIT_SOURCE_AUTH` / `OCI_REGISTRY_AUTH`. Any source containing raw `.ts`/`.rs`/`.go`/`Makefile`/`package.json` without pre-built verified `.wasm`/declarative artifacts fails closed (`HTTP 422 prebuilt_or_declarative_artifact_required`, `0` `exec.Command` compilers ever spawned, `AC-110-02`).
   - `tanpopo bundle export | verify | import` (`--bundle-oci-mirror-root` / `TANPOPO_BUNDLE_OCI_MIRROR_ROOT`) supports **both SQLite and PostgreSQL `16` `FORCE RLS`**, plus Remote CLI and Console streaming upload with `--dry-run`, verifying tar bounds and monotonic `marketplace_feed_cursors.tuf_serial` **before** opening any DB transaction (`HTTP 409 bundle_rollback_detected`, `AC-111-01..03`).

---

## 4. Transactional Notification Outbox, Multi-Channel Sinks & Coding-Agent Onboarding (`DOM-19`, `FEAT-112..118`)

### 4.1 Deduplicated Outbox Schema & Storm/Quiet-Hours Engine (`FEAT-112..114`, `LC-19`, `FND-002, 009`)

```sql
-- Canonical Group G7 Tables (SQLite STRICT; 1:1 mapped to PostgreSQL 16 SCHEMA tanpopo FORCE RLS)
CREATE TABLE notifications_inbox (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    domain_event_id                      TEXT NOT NULL CHECK (length(domain_event_id) <= 64),
    correlation_key                      TEXT NOT NULL CHECK (length(correlation_key) <= 128),
    severity                             TEXT NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    category                             TEXT NOT NULL CHECK (length(category) <= 48),
    required_permission                  TEXT NOT NULL CHECK (length(required_permission) <= 64),
    i18n_title_key                       TEXT NOT NULL CHECK (length(i18n_title_key) <= 128),
    i18n_body_key                        TEXT NOT NULL CHECK (length(i18n_body_key) <= 128),
    redacted_params_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(redacted_params_jcs)),
    deep_link_path                       TEXT NOT NULL CHECK (length(deep_link_path) <= 256),
    occurrence_count                     INTEGER NOT NULL DEFAULT 1 CHECK (occurrence_count >= 1),
    state                                TEXT NOT NULL DEFAULT 'UNREAD' CHECK (state IN ('UNREAD', 'READ', 'ACKNOWLEDGED', 'SNOOZED')),
    snoozed_until_ms                     INTEGER,
    first_seen_at_ms                     INTEGER NOT NULL,
    last_seen_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, domain_event_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE notification_preferences (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    channels_matrix_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(channels_matrix_jcs)),
    quiet_hours_start                    TEXT CHECK (quiet_hours_start IS NULL OR (typeof(quiet_hours_start) = 'text' AND length(quiet_hours_start) = 5)),
    quiet_hours_end                      TEXT CHECK (quiet_hours_end IS NULL OR (typeof(quiet_hours_end) = 'text' AND length(quiet_hours_end) = 5)),
    timezone_iana                        TEXT NOT NULL DEFAULT 'UTC' CHECK (length(timezone_iana) <= 64),
    digest_cadence                       TEXT NOT NULL DEFAULT 'IMMEDIATE' CHECK (digest_cadence IN ('IMMEDIATE', 'HOURLY', 'DAILY')),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, principal_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
```

- **Fixing `FND-009` & `FND-002` on `webhook_event_outbox`:**
  1. Adds `UNIQUE (org_id, domain_event_id, subscription_id)` on `webhook_event_outbox` and removes the duplicate enqueue call at `cmd/tanpopo/serve.go:1046`.
  2. Adds PostgreSQL partial pending index: `CREATE INDEX idx_webhook_outbox_pending ON tanpopo.webhook_event_outbox (next_attempt_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');`.
  3. **Storm Coalescing (`AC-112-01`):** Repeated events matching `(org_id, correlation_key)` within `cooldown_window_ms` (`default 300,000 ms = 5m`) increment `occurrence_count = occurrence_count + 1` and update `last_seen_at_ms` rather than spamming external sinks.
  4. **Immutable `CRITICAL` Security Floor (`AC-112-02, 03`):** `CRITICAL` events unconditionally bypass `quiet_hours_*` and `HOURLY`/`DAILY` digest holding; any `PUT /admin/v1/notifications/preferences` attempting to disable `CRITICAL` security notifications returns `HTTP 422 critical_security_floor_immutable`.

### 4.2 SMTP/Email, Telegram, Webhooks, ChatOps `HITL` & SIEM/Warehouse Sinks (`FEAT-113..117`)

1. **Native Pure-Go Email & Telegram (`FEAT-113`, `AC-113-01..03`):**
   - **SMTP / Transactional HTTPS:** Supports `SMTP` + mandatory `STARTTLS` (`REQUIRE_STARTTLS` aborts before `AUTH` if `250-STARTTLS` is absent, `AC-113-02`), `SMTPS` (`465`), custom Root CA, narrowed RFC1918 relay CIDR consent, and SES/Resend/Postmark HTTPS APIs. Strips all `\r` and `\n` characters from `From`/`To`/`Subject`/display names (`preventing header injection`) and renders `15`-locale multipart `text/plain` + `text/html` templates with `0` external tracking pixels, images, or stylesheet links.
   - **Telegram Bot:** Vault-sealed `TELEGRAM_BOT_TOKEN` (`masked in GET responses`), supports `chat_id` + Supergroup Forum `message_thread_id`, deterministic `MarkdownV2` character escaping, and honors upstream `HTTP 429 {"parameters":{"retry_after":N}}` without dropping outbox items (`AC-113-03`).
2. **Outbound Webhooks & DLQ Replay (`FEAT-114`, `AC-114-01..03`):**
   - Accessible to both `OPERATOR` and `ORG_OWNER` (`fixing RC9 ORG_OWNER 403`), supporting `30+` CloudEvents-aligned event types, `PATCH /admin/v1/webhooks/{subscriptionId}`, connect-time `SSRFGuardDialer` (`blocking 127.0.0.0/8 & 169.254.169.254` even on `302` redirects, incrementing `tanpopo_ssrf_blocked_total`, `AC-114-03`), dual-secret zero-downtime `HMAC-SHA256` header `X-Tanpopo-Signature-256: t=<unix>,v1=<hex>[,v2=<hex>]`, `<= 512 B` redacted response-snippet history in `webhook_deliveries`, and idempotent `POST /admin/v1/webhooks/{subscriptionId}/deliveries/{deliveryId}/replay` (`DEAD_LETTERED -> REPLAYED -> DELIVERED_ACKED` preserving original `event_id`, `AC-114-02`).
3. **ChatOps, PagerDuty & Verified `SM-06` `HITL` Callbacks (`FEAT-115`, `AC-115-01..03`, `SEC-T04-10`):**
   - Official bundled `@tanpopo/notify-*` packages cover Slack (`Block Kit`), MS Teams (`Adaptive Cards`), Discord, PagerDuty (`Events API v2` stateful `trigger` + auto-`resolve` sharing `dedup_key`, `AC-115-01`), Opsgenie, Jira, Linear, and ServiceNow.
   - Inbound interactive `HITL` callbacks (`POST /admin/v1/callbacks/notifications/{orgSlug}/{provider}`, `provider IN ('slack','teams','discord')`, body `<= 64 KiB`, resolving `org_id` pre-auth via `tanpopo_resolve_saml_idp(orgSlug, '')` before setting `SET LOCAL app.current_org_id`) enforce **four mandatory checks**: (a) vendor cryptographic signature (`X-Webhook-Signature` / `X-Slack-Signature` / Teams JWS / Discord Ed25519) + `X-Webhook-Timestamp` `|now - timestamp| <= 300s`, (b) verified OIDC workforce principal mapping (`rejecting unlinked external chat guests`), (c) strict `approver_principal_id != proposer_principal_id` (`BRULE-031`), and (d) exact `5`-tuple `SHA256(JCS({principal_id, target_id, operation_name, schema_pin_sha256, arguments_jcs_sha256}))` match (`rejecting stale/tampered callbacks 403/409`, `AC-115-02, 03`), updating cards in-place and providing a zero-inbound-port `--admin-listen` Console deep-link fallback.
4. **Guided `18+` Integration Wizards (`FEAT-116`) & Async `OCSF` / `FOCUS 1.1` Sinks (`FEAT-117`):**
   - `FEAT-116` bundles `18+` offline `15`-locale 4-step setup wizards (`SMTP`, `Telegram`, `Slack`, `Teams`, `PagerDuty`, `Opsgenie`, `Jira`, `ServiceNow`, `Langfuse OTLP`, `Arize Phoenix`, `Datadog`, `Grafana Tempo`, `Splunk HEC`, `Sentinel`, `CrowdStrike`, `Snowflake`, `ClickHouse`, `S3 Parquet`) with `/32` CIDR consent helper (`PG-008`, keeping `169.254.169.254` blocked, `AC-116-02`), pre-save `Verify Integration` probe (`0` broken rows persisted on `401`, `AC-116-03`), and secret-free YAML/HCL export.
   - `FEAT-117` micro-batches `OCSF v1.3` security/audit events (carrying `entry_hash` proofs) and `FOCUS 1.1` FinOps rollups (`ACTUAL`, `ESTIMATED`, `UNRECONCILED`, `psu_*` pseudonyms, `0` prompts/secrets) asynchronously off the hot path (`AC-117-02`), advancing `(sink_id, last_exported_seq)` only after `2xx` ACK, raising `ALT-SINK-WATERMARK-LAG` on sustained outages, and supporting idempotent `[from_ms, to_ms)` historical backfills under `FORCE RLS` (`AC-117-01, 03`).

### 4.3 Developer Coding-Agent & CI Client Onboarding (`FEAT-118`, `LC-04`, `BRULE-003`)

- Ships verified Console Setup Cards + `tanpopo login --agent <profile>` + `tanpopo agent-config doctor` across **`claude-code`** (`ANTHROPIC_BASE_URL` -> `/v1/messages`, `/v1/messages/count_tokens`, `/mcp`), **`cursor`**, **`windsurf`**, **`cline`**, **`zed`**, **`codex`** (`OPENAI_BASE_URL` -> `/v1/responses` & `/v1/chat/completions`), and secretless **`github-actions` / `gitlab-ci`** (`POST /v1/sts/token` OIDC WIF exchange).
- **Mandatory Security Invariants (`AC-118-01..03`):**
  1. `100%` `DEC-004` / `BRULE-003` commercial & self-hosted credential compliance (`0` consumer session-cookie or web-token scraping).
  2. `POST /admin/v1/users/me/ide-keys` (`invoked after OAuth 2.1 Device-Code RFC 8628 auth`) checks `allow_developer_self_service_keys` and intersects requested models/budgets/TTLs monotonically against parent `USER` / `PROJECT` ceilings (`403` on violation, `AC-118-03`), backing up local agent config files (`*.tanpopo.bak`) before writing.
  3. SCIM `active=false` or principal suspension revokes all bound `vk_tp_*` keys (`LC-04 -> REVOKED`) and severs active IDE SSE/MCP streams cluster-wide in `< 5s` `[HYPOTHESIS]` (`AC-118-02`, `BRULE-028`).

---

## 5. Progressive Onboarding, Lifecycle Parity, `PG-001..014`, `15` Locales & Playground (`DOM-20`, `FEAT-119..124`)

### 5.1 `< 90s` Quickstart, Progressive `PER-01..10` Disclosure & `45+`-Check `Infrastructure Doctor` (`FEAT-119`, `INN-09`)

1. **Two-Step Atomic `/setup` & `tanpopo init` (`BR-119-01, 03`, `AC-119-01, 02`):**
   - Consumes `0600` `data/bootstrap.token` atomically in `POST /admin/v1/bootstrap/complete` (subsequent calls return `HTTP 410 Gone`, `AC-119-02`).
   - Step 1 creates initial `OPERATOR`/`ORG_OWNER` principal + default `Organization` & `Project`; Step 2 selects a built-in `@tanpopo/*` preset (`OpenAI`, `Anthropic`, `Gemini`, `Bedrock`, `Azure`, or zero-cost local `Ollama`/`vLLM` with `self_hosted_zero_rate: true` and `169.254.169.254` IMDS hard-blocked), surfaces inline unsigned-build trust consent (`FND-010`, `DEF-049`), runs live probe, and opens `FirstKeyDialog` streaming a live test token in `< 90s` `[HYPOTHESIS]`.
   - **Progressive Persona Disclosure (`PER-01..10`, `BRULE-034`):** Single-Org/single-Project installs (`PER-01`) hide `OrgSwitcher`, `OrgUnits`, `Four-Eyes`, `SAML/SCIM`, `Legal Holds`, `Regional Cells`, and `Fleet` menus until multi-org/enterprise capabilities are enabled (`PER-02` unlocks multi-project/budgets/prompts/evals/GitOps; `PER-03..10` unlock full enterprise governance).
2. **`45+`-Code Offline `Infrastructure Doctor` (`BR-119-02`, `AC-119-03`):**
   - Evaluates `45+` deterministic offline checks across `8` domains (`DOC-CLK-*` NTP skew, `DOC-NET-*` `--listen`/`--admin-listen` parity `FND-019` & Docker loopback SSRF, `DOC-DB-*` SQLite `WAL`/`STRICT` & PG16 `NOBYPASSRLS`/`FORCE RLS`, `DOC-KMS-*` `FND-001` KEK ring & FIPS readiness, `DOC-WIT-*` `ADR-CAND-27` witness/anchor mode, `DOC-VK-*` Valkey TLS & `run_id`, `DOC-EXT-*` `tanpopo.lock` Merkle pins & Sidecar OS confinement, `DOC-CFG-*` URL `/v1/v1` path-duplication lint), localized across all `15` shipped locales (`0` ghost env warnings).

### 5.2 Standardized `7`-State Ordinary Lifecycle Parity & `PG-001..014` Remediation Contracts (`FEAT-120..124`)

1. **Uniform `7`-State Resource Lifecycle (`FEAT-120`, `PG-004`, `FND-006`, `AC-120-01..03`):**
   - Across Connections (`LC-01`), Logical Models & Deployments (`LC-02`), Routes (`LC-03`), Policies, Budgets, MCP Servers (`LC-14`), A2A Agents (`LC-15`), Environments, and OrgUnits, all `4` ordinary surfaces (`Console`, `Admin API`, `Remote CLI`, `GitOps/Terraform`) expose `GET`, `PATCH` (`If-Match`), `:deprecate`, `:drain`, `:disable`, `:retire`, and `DELETE`:
     - Active downstream consumers block `:disable`/`:retire`/`DELETE` with `HTTP 409 resource_in_use` + `BlastRadiusSummary` (`FEAT-140`).
     - Entities referenced by historical `usage_settlements` or `audit_events` FKs block hard `DELETE` with `HTTP 409 historical_ledger_references_require_retire`, transitioning cleanly via `:retire` (`hiding from active /v1/models while keeping FOCUS 1.1 & audit history 100% intact`, `AC-120-01, 03`).
     - List endpoints enforce cursor pagination (`?limit=50&cursor=<opaque>&include_retired=false`) and `If-Match` conflicts return `HTTP 409`/`412` (`optimistic_lock_conflict`) with 3-way diff payload.
2. **Normative `PG-001 .. PG-014` Remediation Contract Matrix (`FEAT-121..124`, `FND-017`):**
   - Every historical `PG-*` gap is bound to a concrete API, CLI, or `TDS` UI invariant (`detailed UI component contracts in` [`13-SEMANTIC-UI-TDS`](./13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md)):
     - **`PG-001`:** `AccessPage` Add Member initializes `roles` `MultiSelect` to `[]` (`0` pre-selected `DEVELOPER` grant, `AC-121-02`).
     - **`PG-002`:** Virtual Key DTOs compute `effective_status = (expires_at_ms != null && expires_at_ms <= now_ms && status != 'REVOKED') ? 'EXPIRED' : status` + wired background reaper (`AC-124-03`).
     - **`PG-003`:** `100%` of DTO enums route through `tEnum(category, value)` across all `15` locales (`en, zh-Hans, zh-Hant, de, es, fr, id, it, ja, ko, pt, ru, th, tr, vi` per `CONF-T03-01`), enforced by TypeScript AST check in `npm run check:i18n` (`AC-122-01, 02`).
     - **`PG-004`:** Full `Deprecate / Drain / Disable / Retire / Delete` lifecycle wired on Models and MCP Servers (`AC-120-01, 03`).
     - **`PG-005`:** `ScopeContextBar` synchronizes `?org=<id>&ou=<id>&project=<id>&env=<id>` in URL search params + `sessionStorage` surviving `F5` reload (`AC-121-01`).
     - **`PG-006`:** Playground `End Session`, scope change, logout, and `pagehide` (`fetch(..., {keepalive: true})`) immediately invoke `POST /admin/v1/virtual-keys/{id}/revoke` (`subsequent curl with pg-* returns HTTP 401`, `AC-124-01`).
     - **`PG-007`:** `OperationsPage` renders `TDS` `AlertBanner` (`tone="warning|danger"`) on `valkey_status != 'HEALTHY'`, `live_dp_count < min_dataplane_nodes`, or `otlp_dropped_spans > 0` (`AC-095-02`).
     - **`PG-008` & `PG-009`:** `--otlp-allowed-cidrs` (`TANPOPO_OTLP_ALLOWED_CIDRS`) and `--metrics-scrape-token` (`TANPOPO_METRICS_SCRAPE_TOKEN`) registered on `tanpopo serve` and enforced by `scripts/ci/check.go --cli-env-parity` (`AC-123-02`, [`12-CLI-SPEC`](./12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md) §2).
     - **`PG-010`:** `SecurityPage` Audit Log exposes `Organization Chain` vs `Instance SYSTEM Chain` switcher for `OPERATOR` / `SECURITY_REVIEWER` (`AC-120-02`).
     - **`PG-011`:** Query caches key strictly by `(orgId, orgUnitId, projectId, envId)` and clear stale project member rows synchronously when switching to `No project` (`AC-121-01`).
     - **`PG-012`:** `Issue Virtual Key` modal initializes `allowed_planes` to `[]` requiring explicit selection of `PROVIDER`, `MCP`, and/or `A2A` (`AC-121-02`).
     - **`PG-013`:** Connection Probe returning `HTTP 200 {"valid": false, "failure_code": "..."}` renders a localized `danger` `AlertBanner` + `Probe failed` `StatusLabel` + `Doctor` remediation hint (`AC-116-03, AC-121-02`).
     - **`PG-014`:** `<PermissionBoundary>` short-circuits `HTTP 403` responses, suppressing `"0 items"` empty states, metric strips, and mutation CTAs (`AC-121-02`, `DEF-080`).
3. **Multi-Dialect Studio Playground (`FEAT-124`, `AC-124-01..03`):**
   - Supports `/v1/chat/completions`, `/v1/responses`, `/v1/messages`, `/v1beta/models/*`, `/v1/embeddings`, `/v1/rerank`, and governed `/mcp` tool attachment via unified `Route + LogicalModel` `Combobox`, side-by-side 2-target comparison (`tabular-nums` `TTFT`, `TPOT`, token breakdown, `Uint128Pico`/`micro-USD` `ACTUAL` vs `ESTIMATED`), inline Trace Waterfall, and live `curl`/Python/TS/Go/`Claude Code`/`Cursor` snippets (`0` server prompt persistence `BRULE-025`, `<= 15m` `pg-*` TTL ceiling, `0` horizontal scroll `320–1920 px`).

---

## 6. Authoritative Feature, Requirement (`BR-*`), Rule (`BRULE-*`) & Acceptance Criteria (`AC-*`) Conformance Matrix (`DOM-16 .. DOM-20`)

Every feature in `DOM-16` .. `DOM-20` (`FEAT-095` .. `FEAT-124`) is normatively bound to its exact upstream `TEEP-02C` requirements, business rules, lifecycle model, and positive/negative acceptance criteria:

| Feature ID & Domain | Lifecycle | Authoritative `BR-*` IDs | Enforced `BRULE-*` IDs | Verified By `AC-*` IDs (`POS` & `NEG`) |
|---|---|---|---|---|
| **`FEAT-095`** (`DOM-16` — Cluster Topology, Tombstones, KEK Inventory & Quorum) | `LC-21` | `BR-095-01`, `BR-095-02`, `BR-095-03`, `BR-095-04` | `BRULE-058`, `BRULE-032`, `BRULE-030`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-060` | `AC-095-01`, `AC-095-02`, `AC-095-03`, `AC-095-04` |
| **`FEAT-096`** (`DOM-16` — Dual-Engine Break-Glass CLI & Verified Backup/PITR) | `LC-21` | `BR-096-01`, `BR-096-02`, `BR-096-03` | `BRULE-055`, `BRULE-032`, `BRULE-033`, `BRULE-035`, `BRULE-049`, `BRULE-060` | `AC-096-01`, `AC-096-02`, `AC-096-03`, `AC-096-04` |
| **`FEAT-097`** (`DOM-16` — Production Helm Chart, Containers & `GOFIPS140` Profile) | `LC-21` | `BR-097-01`, `BR-097-02`, `BR-097-03` | `BRULE-058`, `BRULE-056`, `BRULE-035`, `BRULE-060` | `AC-097-01`, `AC-097-02`, `AC-097-03` |
| **`FEAT-098`** (`DOM-16` — Dedicated `--admin-listen` Network Plane Isolation) | `LC-21` | `BR-098-01`, `BR-098-02`, `BR-098-03` | `BRULE-030`, `BRULE-049`, `BRULE-050`, `BRULE-060` | `AC-098-01`, `AC-098-02`, `AC-098-03` |
| **`FEAT-099`** (`DOM-16` — Live Smoke-Test, Redacted Support-Bundle & OpenAPI Endpoint) | `LC-21` | `BR-099-01`, `BR-099-02`, `BR-099-03` | `BRULE-025`, `BRULE-030`, `BRULE-049`, `BRULE-050`, `BRULE-054`, `BRULE-060` | `AC-099-01`, `AC-099-02`, `AC-099-03` |
| **`FEAT-100`** (`DOM-17` — `12`-Category Extension Host Contracts & `7` Kernel Fences) | `LC-18` | `BR-100-01`, `BR-100-02`, `BR-100-03`, `BR-100-04` | `BRULE-044`, `BRULE-012`, `BRULE-013`, `BRULE-007`, `BRULE-029`, `BRULE-054`, `BRULE-060` | `AC-100-01`, `AC-100-02`, `AC-100-03`, `AC-100-04` |
| **`FEAT-101`** (`DOM-17` — Supervised Tier-3 Sidecar UDS / `SPIFFE mTLS` Runtime) | `LC-18` | `BR-101-01`, `BR-101-02`, `BR-101-03` | `BRULE-044`, `BRULE-031`, `BRULE-049`, `BRULE-054` | `AC-101-01`, `AC-101-02`, `AC-101-03` |
| **`FEAT-102`** (`DOM-17` — Official Polyglot Guest SDKs: `Go`, `Rust`, Dual-Tier `TS`) | `LC-18` | `BR-102-01`, `BR-102-02`, `BR-102-03` | `BRULE-044`, `BRULE-045`, `BRULE-046`, `BRULE-054` | `AC-102-01`, `AC-102-02`, `AC-102-03` |
| **`FEAT-103`** (`DOM-17` — Extension Dev CLI, Conformance, Profiler, Fuzzer & `.tpkg` Merkle) | `LC-18` | `BR-103-01`, `BR-103-02`, `BR-103-03` | `BRULE-044`, `BRULE-045`, `BRULE-046`, `BRULE-050`, `BRULE-060` | `AC-103-01`, `AC-103-02`, `AC-103-03` |
| **`FEAT-104`** (`DOM-17` — Safe Host-Rendered Declarative Extension UI `tanpopo.ui.v1`) | `LC-18` | `BR-104-01`, `BR-104-02`, `BR-104-03` | `BRULE-045`, `BRULE-044`, `BRULE-050`, `BRULE-030`, `BRULE-025`, `BRULE-031` | `AC-104-01`, `AC-104-02`, `AC-104-03` |
| **`FEAT-105`** (`DOM-18` — Public & Offline Embedded Marketplace + Nutrition Labels) | `LC-18` | `BR-105-01`, `BR-105-02`, `BR-105-03` | `BRULE-046`, `BRULE-056`, `BRULE-012`, `BRULE-030`, `BRULE-047`, `BRULE-048`, `BRULE-050` | `AC-105-01`, `AC-105-02`, `AC-105-03` |
| **`FEAT-106`** (`DOM-18` — Verified Publisher OIDC, 7-Stage Moderation & Yank/Channels) | `LC-18` | `BR-106-01`, `BR-106-02`, `BR-106-03` | `BRULE-046`, `BRULE-003`, `BRULE-044`, `BRULE-045`, `BRULE-047` | `AC-106-01`, `AC-106-02`, `AC-106-03` |
| **`FEAT-107`** (`DOM-18` — `Delta-P` Consent, Canary Rings, Calm Disable & Lockfile Rollback) | `LC-18` | `BR-107-01`, `BR-107-02`, `BR-107-03` | `BRULE-047`, `BRULE-046`, `BRULE-031`, `BRULE-049`, `BRULE-051` | `AC-107-01`, `AC-107-02`, `AC-107-03` |
| **`FEAT-108`** (`DOM-18` — `5`-Tier Extension Trust Policy & Day-0 Inline Opt-In) | `LC-18` | `BR-108-01`, `BR-108-02`, `BR-108-03` | `BRULE-029`, `BRULE-031`, `BRULE-046`, `BRULE-047`, `BRULE-049` | `AC-108-01`, `AC-108-02`, `AC-108-03` |
| **`FEAT-109`** (`DOM-18` — TUF Anti-Rollback Metadata & Single-TX Revocation Quarantine) | `LC-18` | `BR-109-01`, `BR-109-02`, `BR-109-03` | `BRULE-056`, `BRULE-051`, `BRULE-028`, `BRULE-048`, `BRULE-046` | `AC-109-01`, `AC-109-02`, `AC-109-03` |
| **`FEAT-110`** (`DOM-18` — Direct Commit-Pinned Git, OCI `1.1`, Local & Mirror Sources) | `LC-18` | `BR-110-01`, `BR-110-02`, `BR-110-03` | `BRULE-046`, `BRULE-044`, `BRULE-029`, `BRULE-054` | `AC-110-01`, `AC-110-02`, `AC-110-03` |
| **`FEAT-111`** (`DOM-18` — Dual-Engine Offline Air-Gap `.tpbundle` Courier Sync) | `LC-18` | `BR-111-01`, `BR-111-02`, `BR-111-03` | `BRULE-046`, `BRULE-056`, `BRULE-007`, `BRULE-031`, `BRULE-049` | `AC-111-01`, `AC-111-02`, `AC-111-03` |
| **`FEAT-112`** (`DOM-19` — In-App Notification Center, Preferences, Quiet Hours & Digests) | `LC-19` | `BR-112-01`, `BR-112-02`, `BR-112-03` | `BRULE-048`, `BRULE-050`, `BRULE-030`, `BRULE-025`, `BRULE-049` | `AC-112-01`, `AC-112-02`, `AC-112-03` |
| **`FEAT-113`** (`DOM-19` — Native Pure-Go `SMTP/STARTTLS` Email & Telegram Bot Channels) | `LC-19` | `BR-113-01`, `BR-113-02`, `BR-113-03` | `BRULE-048`, `BRULE-050`, `BRULE-054`, `BRULE-025`, `BRULE-049` | `AC-113-01`, `AC-113-02`, `AC-113-03` |
| **`FEAT-114`** (`DOM-19` — Deduplicated Outbound Webhooks, Dual-Secret Rotation & DLQ Replay) | `LC-19` | `BR-114-01`, `BR-114-02`, `BR-114-03` | `BRULE-048`, `BRULE-049`, `BRULE-051`, `BRULE-054`, `BRULE-025` | `AC-114-01`, `AC-114-02`, `AC-114-03` |
| **`FEAT-115`** (`DOM-19` — Slack/Teams/PagerDuty/ITSM Connectors & `SM-06` `HITL` Callbacks) | `LC-19` | `BR-115-01`, `BR-115-02`, `BR-115-03` | `BRULE-048`, `BRULE-031`, `BRULE-038`, `BRULE-044`, `BRULE-049`, `BRULE-054` | `AC-115-01`, `AC-115-02`, `AC-115-03` |
| **`FEAT-116`** (`DOM-19` — Offline `18+` Integration Preset Gallery & 4-Step Setup Wizards) | `LC-19` | `BR-116-01`, `BR-116-02`, `BR-116-03` | `BRULE-048`, `BRULE-004`, `BRULE-049`, `BRULE-050`, `BRULE-054`, `BRULE-025` | `AC-116-01`, `AC-116-02`, `AC-116-03` |
| **`FEAT-117`** (`DOM-19` — Enterprise `OCSF` SIEM/SOAR & `FOCUS 1.1` Warehouse Sinks) | `LC-19` | `BR-117-01`, `BR-117-02`, `BR-117-03` | `BRULE-044`, `BRULE-025`, `BRULE-017`, `BRULE-035`, `BRULE-048`, `BRULE-049`, `BRULE-054` | `AC-117-01`, `AC-117-02`, `AC-117-03` |
| **`FEAT-118`** (`DOM-19` — Coding-Agent & CI Client Onboarding Profiles + Device-Code Auth) | `LC-04` | `BR-118-01`, `BR-118-02`, `BR-118-03` | `BRULE-003`, `BRULE-028`, `BRULE-029`, `BRULE-049`, `BRULE-026`, `BRULE-054` | `AC-118-01`, `AC-118-02`, `AC-118-03` |
| **`FEAT-119`** (`DOM-20` — `< 90s` `/setup` & `tanpopo init` + `45+`-Check `Infrastructure Doctor`) | `LC-01` | `BR-119-01`, `BR-119-02`, `BR-119-03` | `BRULE-034`, `BRULE-003`, `BRULE-004`, `BRULE-007`, `BRULE-049`, `BRULE-050`, `BRULE-056` | `AC-119-01`, `AC-119-02`, `AC-119-03` |
| **`FEAT-120`** (`DOM-20` — Standardized `7`-State Ordinary Lifecycle & 4-Surface Parity) | `LC-01` | `BR-120-01`, `BR-120-02`, `BR-120-03` | `BRULE-049`, `BRULE-051`, `BRULE-031`, `BRULE-050`, `BRULE-060` | `AC-120-01`, `AC-120-02`, `AC-120-03` |
| **`FEAT-121`** (`DOM-20` — Progressive `TDS` Workspace Shell, `Cmd+K`, Scope Sync & `403` UX) | `LC-10` | `BR-121-01`, `BR-121-02`, `BR-121-03` | `BRULE-050`, `BRULE-030`, `BRULE-034`, `BRULE-029`, `BRULE-004` | `AC-121-01`, `AC-121-02`, `AC-121-03` |
| **`FEAT-122`** (`DOM-20` — `15`-Locale Offline Localization, `tEnum` AST Gate & `tabular-nums`) | `LC-10` | `BR-122-01`, `BR-122-02`, `BR-122-03` | `BRULE-050`, `BRULE-045`, `BRULE-048`, `BRULE-004` | `AC-122-01`, `AC-122-02`, `AC-122-03` |
| **`FEAT-123`** (`DOM-20` — Wired `TokenVerifier`, `tanpopo login` & `100%` Flag/Env Parity) | `LC-04` | `BR-123-01`, `BR-123-02`, `BR-123-03` | `BRULE-049`, `BRULE-051`, `BRULE-054`, `BRULE-028`, `BRULE-060` | `AC-123-01`, `AC-123-02`, `AC-123-03` |
| **`FEAT-124`** (`DOM-20` — Multi-Dialect Studio Playground, 2-Model Compare & `pg-*` Revoke) | `LC-04` | `BR-124-01`, `BR-124-02`, `BR-124-03` | `BRULE-028`, `BRULE-025`, `BRULE-017`, `BRULE-050`, `BRULE-029` | `AC-124-01`, `AC-124-02`, `AC-124-03` |
