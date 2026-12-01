# 14 — NFR Latency/Resource Budgets, Validation Plans & Foundational Assurance Closure

- **Document ID:** `TEEP-03-DOC-14`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Machine-Readable Companions:** [`data/nfr-and-assurance-architecture.json`](./data/nfr-and-assurance-architecture.json), [`data/nfr-and-assurance-architecture.csv`](./data/nfr-and-assurance-architecture.csv)
- **Epistemic Governance (`COND-PO-01`, `BRULE-035`, `BRULE-060`):** Measured `TEEP-03` spike figures carry explicit Linux single-host / simulated-fixture / in-process-prototype tags (`2 vCPU Intel Xeon @ 2.30 GHz, 7.8 GiB RAM`; see [`REPRODUCIBILITY-AND-EVIDENCE-BOUNDARIES.md`](./13-TECHNICAL-SPIKE-EVIDENCE/REPRODUCIBILITY-AND-EVIDENCE-BOUNDARIES.md)); all end-to-end cluster SLOs, `< 90s` onboarding times, native macOS/Windows CI parity, multi-node Valkey chaos, and `RPO`/`RTO` targets remain classified as **`[HYPOTHESIS]`** / **`[UNVERIFIED]`** until certified on full target topologies in post-`TEEP-05` QA gates (`after TEEP-04 specification engineering and TEEP-05 TP-IMP-* unit decomposition`). Zero `FND-*`, `DEF-*`, `PG-*`, or `RR-*` records are closed in `TEEP-03` (`QA-005` remains incomplete; `GATE-REL-07` remains **`BLOCKED`**).

---

## 1. End-to-End Internal Data-Plane Hot-Path Latency Budget (`NFR-001`: `p95 < 2.5 ms`, `p99 < 8.0 ms` `[HYPOTHESIS]`)

To lift Data-Plane throughput from RC9's `[HISTORICAL_QA005_OBSERVED]` `56.86 req/s` (`PG16 HA`) and `109.48 req/s` (`SQLite`) to `>= 2,500 RPS / 4-vCPU DP pod` (`>= 10,000 RPS` cluster `[HYPOTHESIS]`), every per-request synchronous SQL lock and per-call TCP/TLS handshake is removed from the steady-state hot path:

| Pipeline Stage | RC9 Bottleneck (`[SOURCE_VERIFIED]`) | Target Architectural Mechanism | `p95` Budget | `p99` Budget | `TEEP-03` Spike Evidence |
|---|---|---|---:|---:|---|
| **1. Ingress Parse & Auth Lookup** | Lock-free `ConfigSnapshot` VKey lookup (`fast`) | Lock-free `atomic.Pointer[ConfigSnapshot]` + `sync.Pool` buffers (`ARCH-007`) | `0.12 ms` | `0.35 ms` | Preserved RC9 `< 0.1 ms` |
| **2. `6`-Level Monotonic `ABAC` + `Resolver`** | Static merge (`fast`), no `ABAC` AST | Compiled zero-alloc typed Policy AST (`ADR-CAND-09`) + 6-step `Resolver` | `0.08 ms` | `0.25 ms` | **`80 ns` (`0.00008 ms`)** (`SPIKE-T03-05`) |
| **3. Rate Bulkhead & Pod Budget Lease** | Synchronous per-request SQL `Reserve` row lock! | Epoch-fenced Pod-Slice Lease (`90%` fast path; `LWM` Valkey Lua cutover, `ADR-CAND-22`) | `0.05 ms` | `0.90 ms` | **`90%` local hits, `0` overrun** (`SPIKE-T03-04` in-process) |
| **4. Pre-Egress Deterministic Guardrail** | Unwired (`FND-004`) | Host/Tier-2 `wazero` pooled Wasm UTF-8 rune-safe scanner (`ADR-CAND-11`) | `0.35 ms` | `1.50 ms` | **`20.18 us` Rust / `1.74 us` Go** (`SPIKE-T03-05` Linux) |
| **5. Adapter Transform & Pooled Egress** | **`DisableKeepAlives: true` (`blind_broker.go:876`)** -> new TCP+TLS handshake per call! | `(org, conn, policy_digest, epoch)`-keyed HTTP/1.1 & HTTP/2 keep-alive pool (`ARCH-004`) + `SSRFGuard` IP cache (`TTL <= 30s`) | `0.30 ms` | `1.40 ms` | Eliminates `15–60 ms` TLS handshake |
| **6. Response / Stream Chunk Framing** | Heap allocations per SSE chunk | Pooled `sse.Pump` + UTF-8 rune-safe holdback (`BRULE-027`) | `0.20 ms` | `0.80 ms` | Verified `0`-byte split leak (`SPIKE-T03-06`) |
| **7. Async Micro-Batched Settle & Trace** | Synchronous per-request `INSERT` fsync (`SetMaxOpenConns(1)` on SQLite!) | Pod lease debit reconciliation + `5–10 ms` group-commit `pgx.CopyFrom` / single SQLite WAL writer (`ARCH-005`) | `0.25 ms` *(enqueue)* | `1.20 ms` *(backpressure)* | Decouples per-call fsync |
| **Total Internal Gateway Overhead** | `~18–35 ms/req` under concurrency | **Target End-to-End Internal Budget (`excluding upstream LLM TTFT`)** | **`1.35 ms`** (`< 2.5 ms`) | **`6.40 ms`** (`< 8.0 ms`) | `[HYPOTHESIS]` until full load suite |

---

## 2. Web Console Initial Bundle Budget (`NFR-015`: `<= 250.00 KB` Gzip Standing Ceiling)

Frozen RC9 (`internal/webui/dist/`) consumes **`192.44 KB` / `250.00 KB` gzip (`76.98%`)** on initial load. [`ADR-CAND-15`](./12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md) enforces strict lazy chunk isolation across both transitional `W0..W5` (`src/ui/adapters/astryx`) and native `Wave W5B` (`Tanpopo Design System` `TDS`) builds so initial payload stays **`<= 195 KB` gzip** during `W0..W5` (`~145–188 KB` gzip post-`W5B`, beneath the **`<= 250.00 KB` gzip** hard CI ceiling):

| Bundle / Chunk Tier | Loaded On `/login`, `/setup`, or Initial Shell? | Target Gzip Ceiling | Architectural Enforcement Mechanism (`ADR-CAND-15`) |
|---|---|---:|---|
| **`theme-init.js` + Core Entry (`index.js`)** | **Yes (`Critical Path`)** | `<= 195.0 KB` (`W0..W5`) / `~145–188 KB` (`W5B`, hard gate `<= 250.00 KB`) | Move `TanpopoBrand` heavy SVG/illustrations & workspace modals out of eager imports; remove unused `@fontsource/figtree` (`FND-019`); keep route table metadata-only with `React.lazy()`. |
| **Per-Locale Catalog (`15` offline locales)** | `1` active locale chunk (`async`) | `~8–14 KB` each | Dynamic `import('./locales/${locale}.json')` (`0` unused locale payloads in initial bundle). |
| **Declarative Extension UI (`tanpopo.ui.v1`, `FEAT-104`)** | **No (`Lazy Chunk`)** | `~28 KB` *(async)* | Loaded only when navigating to an extension page/tab/widget or report screen. |
| **Topology DAG (`FEAT-140`) & What-If (`FEAT-139`)** | **No (`Lazy Chunk`)** | `~24 KB` *(async)* | Loaded on `/ops/topology`, `/ops/what-if`, or when opening a destructive Blast-Radius drawer. |
| **Playground, Prompt/Eval Studio, Marketplace & Fleet** | **No (`Lazy Per-Route Chunks`)** | `~15–30 KB` each *(async)* | Zero bytes added to initial `/login` or `/overview` bundle; enforced by `check-bundle-size.mjs` in CI. |

---

## 3. Complete `NFR-001 .. NFR-018` Architectural Realization & Verification Plan

| NFR ID | Target Bar (`[HYPOTHESIS]` / Standing Contract) | Realizing ADRs & Enablers | Required Post-`TEEP-05` Certification Gate Before GA |
|---|---|---|---|
| **`NFR-001`** | `>= 10,000 RPS` (`>= 2,500 RPS / 4-vCPU DP pod`), `p95 < 2.5 ms`, `p99 < 8.0 ms`, `0.00%` internal `5xx` `[HYPOTHESIS]` | `ADR-CAND-09, 11, 22` · `ARCH-002, 004, 005, 007` | Hardware-pinned `4`-pod K8s/Docker PG16+Valkey load test against `20 ms` loopback upstream (`COND-PO-01`). |
| **`NFR-002`** | `>= 1,500 RPS` single-binary `Mode A` SQLite WAL on `2 vCPU / 2 GiB`, `p95 < 15 ms`, `0` `SQLITE_BUSY` `[HYPOTHESIS]` | `ARCH-004, 005` (split reader pool + micro-batch writer) | Hermetic `2 vCPU / 2 GiB` cgroup-pinned `Mode A` load benchmark. |
| **`NFR-003`** | `< 5.0 s` `p99` cluster-wide session, VKey, PAT, OAuth & active SSE/WS/MCP stream revocation `[HYPOTHESIS]` | `ADR-CAND-12, 23` · `FND-008` (1-TX quarantine + Valkey Pub/Sub + `ActiveStreamRegistry`) | Multi-pod live SSE/WebSocket/MCP kill-switch & `SCIM active=false` E2E test. |
| **`NFR-004`** | `< 0.5 ms` `p99` sibling-tenant latency delta under `20,000 RPS` single-tenant burst `[HYPOTHESIS]` | `ADR-CAND-11` · `ARCH-014` (`DRR` Wasm fair queuing + hierarchical bulkheads `FEAT-034`) | Multi-tenant noisy-neighbor & runaway-Wasm load-shedding suite. |
| **`NFR-005`** | `100%` cached JWKS/WIF continuity during `10m` upstream IdP `503` at `p95 < 0.15 ms`; unknown `kid` fails closed `[HYPOTHESIS]` | `DOC-05` (`FEAT-064` stale-while-revalidate JWKS cache) | Fault-injected IdP `503` outage + unknown-`kid` negative test. |
| **`NFR-006`** | `0` unauthorized pre-hold ceiling overrun across `100` callers / `8` pods, pod crashes, partitions & Valkey async failover `[HYPOTHESIS]` | `ADR-CAND-08, 22` · `ARCH-002, 013` *(in-process `6`-step recovery verified in `SPIKE-T03-04`; multi-node `[UNVERIFIED]`)* | Multi-container `8`-pod `SIGKILL` + `Toxiproxy` partition + live `valkey-server` async failover chaos suite (`COND-PO-03`). |
| **`NFR-007`** | `< 15 s` subject salt-shredding across `10,000` records with `100%` `VerifyAuditChain` integrity `[HYPOTHESIS]` | `ADR-CAND-24, 27` · `ARCH-010` (`per-(org,proj,subj)` `psu_*` salts) | Dual-DB `10,000`-row erasure + `VerifyAuditChain` + ledger sum parity E2E. |
| **`NFR-008`** | `>= 99.99%` Sovereign Regional Cell availability during `4h` WAN partition with `0` cross-region egress `[HYPOTHESIS]` | `ADR-CAND-22, 26B` · `ARCH-006, 013` (`FEAT-138` regional snapshot + conserved lease) | `iptables` / Toxiproxy `4h`-simulated WAN partition + packet-capture egress check + post-heal resync test. |
| **`NFR-009`** | `< 50 ms` `p99` global quarantine & `< 25 ms` `p99` incremental `Snapshot.Refresh` at `10,000` orgs `[HYPOTHESIS]` | `ADR-CAND-12` · `ARCH-006, 010, 011` *(measured `2.46 ms` local delta refresh in `SPIKE-T03-02`)* | Full `10,000`-org seeded `tanpopo serve` PG16 multi-pod network benchmark. |
| **`NFR-010`** | `0` dropped bounded turns (`<= drain_timeout`) across `4`-pod rolling restart under `2,000 RPS` SSE `[HYPOTHESIS]` | `ADR-CAND-23` · `ARCH-012` (`--prestop-wait` readiness fence + reconnect notices for `>300s` sessions) | `4`-replica rolling restart load test targeting `RR-020` (`1/575` drop). |
| **`NFR-011`** | Deterministic `409 org_deks_not_rewrapped` under PG16 `FORCE RLS`; `< 5.0 s` cluster `KEK` RAM scrub `[HYPOTHESIS]` | `ADR-CAND-12, 16` · `FND-001` *(live PG16 `7/7` adversarial suite verified in `SPIKE-T03-01`)* | Multi-pod PG16 `3`-role `NOBYPASSRLS` KEK rotation/retirement + memory-scrub verification test. |
| **`NFR-012`** | `0` outbound DNS/TCP/HTTPS packets in `--offline` air-gap mode across SQLite & PG16 | `ADR-CAND-04, 15, 26B` · `DEC-CAND-20=A` (`offline-by-default`) | `unshare --net` / `--network=none` + `tcpdump` E2E across Console, CLI, `.tpbundle`, `.tppromote`, and Model Packs. |
| **`NFR-013`** | `WCAG 2.2 AA` (`0` `axe-core` violations), Light/Dark parity, `0` horizontal overflow (`320–1920 px`) | `ADR-CAND-15` · `ARCH-018` (First-Party `TDS` + `tanpopo.ui.v1` host renderer, `DEC-CAND-17=A`) | `check.go --ui-layout` + Chromium/Firefox/WebKit Playwright `axe-core` suite across both `W3` & `Wave W5B` (`COND-PO-04`). |
| **`NFR-014`** | `15`-locale (`zh-Hans..vi` incl. `pt, ru, th`) `100%` key parity & `0` raw English DTO enum leaks | `ADR-CAND-15` (`typed enum formatters + TS AST enum-leak lint`) | `npm run check:i18n` + AST enum-leak gate + populated `vi`/`ja`/`de` Playwright E2E (`closing PG-003`). |
| **`NFR-015`** | Initial route-critical Console JS `<= 250 KB` gzip (`0` CDN requests) | `ADR-CAND-15` (`route + tanpopo.ui.v1 + Topology/What-If lazy chunks` + `W5B` native `TDS`) | `npm run build` gzip budget gate + offline Lighthouse CWV audit (`COND-PO-01`). |
| **`NFR-016`** | `>= 4h` fuzz soak (`0` crashes), bidirectional `OpenAPI == router`, `SQLite <-> PG16` parity, unsigned Day-0 E2E | `ARCH-012` · `FND-006, 010, 011, 020` | Scheduled CI `>= 4h` fuzz workflow + dual-DB schema/E2E gates + unsigned-binary `/setup` E2E. |
| **`NFR-017`** | `100%` `CGO_ENABLED=0` static binary + identical `.tpkg` verification on Linux/macOS/Windows | `ADR-CAND-04, 11` · `ARCH-014, 015` *(Linux + simulated OS fixtures verified in `SPIKE-T03-03, 05`; native macOS/Windows `[UNVERIFIED]`)* | Native 3-OS (`ubuntu-24.04`, `macos-15`, `windows-2022`) CI build, `GOFIPS140`, Tier-3 degradation, and `.tpkg` JCS Merkle parity matrix. |
| **`NFR-018`** | `100%` permissive `Apache-2.0`-compatible dependency graph (`0` copyleft `GPL/AGPL/SSPL/ELv2`) | `DEC-CAND-01=A` (`0` proprietary self-hosted gates) | `scripts/ci/check.go --license` + CycloneDX SBOM license attestation. |

---

## 4. Architectural Closure Mapping for `FND-001 .. FND-020`, `DEF`, `PG`, `RR` & `COND-PO`

Every historical assurance obligation from [`../02-product/02c-business-analysis/17-FOUNDATIONAL-RISK-AND-ASSURANCE-TRACEABILITY.md`](../02-product/02c-business-analysis/17-FOUNDATIONAL-RISK-AND-ASSURANCE-TRACEABILITY.md) has a concrete target architecture in `TEEP-03` while remaining **explicitly open** until post-`TEEP-05` runtime verification:

- **`FND-001` (`DEF-072`) & `FND-002` (`ARCH-OBS-01`, `DEF-081`):** Targeted by [`ADR-CAND-12`](./12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md) (`SCHEMA tanpopo`, `REVOKE TEMP/CREATE`, `0`-member `tanpopo_definer` `search_path = pg_catalog, pg_temp`, `3` `NOBYPASSRLS NOINHERIT` pools, `vault_kek_registry`, `<id>=<key>` parser, cluster `KEY_RETIRE` Pub/Sub, `SYSTEM` operator MFA decoupling, incremental `config_changelog` deltas, `audit_chain_heads`/`seals`, and `20` PG indexes — validated on local PG16.15 in `SPIKE-T03-01` & `02`).
- **`FND-003` (`RR-001`, `DEF-043`, `GATE-REL-07`):** Targeted by [`ADR-CAND-04`](./12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md) (`unified packer + JCS File-Tree Merkle manifest + pinned Wasm container incl. aws-bedrock`, validated on Linux simulated OS fixtures in `SPIKE-T03-03`); `GATE-REL-07` remains human-gated for Founder offline signing ceremony at GA.
- **`FND-004` (`9` unwired subsystems), `FND-005` (`DEF-078` rollups/periods), `FND-006` (`4` `404` OpenAPI ops & `16` UI gaps), `FND-012` (`DEF-004` CLI `401`):** Targeted in [`DOC-03`](./03-DOMAIN-BOUNDARIES-COMPONENT-OWNERSHIP-AND-RC9-EVOLUTION.md), [`DOC-06`](./06-FINOPS-ARITHMETIC-ADMISSION-SETTLEMENT-AND-RECONCILIATION.md), and [`DOC-11`](./11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) with mandatory real-process (`tanpopo serve` subprocess) E2E gates (`FND-020`).
- **`FND-007` (`DEF-041`, `COND-PO-02` erasure & cold backups):** Targeted by immediate `DELETING_FENCED` barrier (`DOC-05`), `SYSTEM` operator decoupling (`ADR-CAND-12`), external KMS wiring (`ADR-CAND-16`), and the hardened Out-of-Band Tombstone Witness + `WitnessTipAnchor` ([`ADR-CAND-27`](./12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md)).
- **`FND-008` (`1`-TX quarantine + Valkey broadcast), `FND-009` (deduplicated outbox + `ORG_OWNER` RBAC), `FND-010` (`DEF-049` Day-0 unsigned `403` & adapters), `FND-011` (`DEF-086` dual-DB parity), `FND-013` (`DEF-048` native/Bedrock/Gemini/Ollama bugs), `FND-014` (`cluster_nodes` tombstones & Valkey banner), `FND-015` (`8` historical `PARTIAL`s), `FND-016` (`PG-013` probe banner & `RR-022` SSRF metrics), `FND-017` (`PG-001..014`), `FND-018` (`RR-002..029` & `COND-PO-01..05`), `FND-019` (`--admin-listen` & transitional font cleanup), `FND-020` (`>=4h` fuzz & unsigned/CLI E2E):** Mapped `100%` into Wave `W0..W5 -> W5B -> W6` gates ([`DOC-15`](./15-DEPENDENCY-WAVES-AND-MILESTONE-ARCHITECTURE.md)).
