# 12 — Extension Platform, Declarative UI, Curated Marketplace & Publisher Requirements

- **Document ID:** `TEEP-02C-DOC-12`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governed Features:** `FEAT-009`, `FEAT-010`, `FEAT-028`, `FEAT-045`, `FEAT-052`, `FEAT-055`, `FEAT-056`, `FEAT-081`, `FEAT-082`, `FEAT-094`, `FEAT-100`..`FEAT-111`, `FEAT-115`, `FEAT-117`, `FEAT-133`, `FEAT-147`
- **Approved Strategic Decisions Embedded:** `DEC-CAND-01 = OPTION A` (`Apache-2.0`), `DEC-CAND-03 = OPTION A` (Curated signed Marketplace without complex stateful SaaS backend), `DEC-CAND-17 = OPTION A` (`100%` host-rendered Astryx Declarative UI; `0` 3P JS; `0` custom iframe escape hatch in `v1.0.0`), `DEC-CAND-18 = OPTION A` (Direct commit/signed-tag Git, local, OCI & mirror sources without server-side build execution)
- **Deferred `TEEP-03` Technical Decisions:** `DEC-CAND-04` (Canonical `.tpkg` signature target), `DEC-CAND-11` (Polyglot guest SDK runtime), `DEC-CAND-15` (Astryx layout/token architecture)

---

## 1. Twelve Reconciled Extension Capability Categories + Host-Rendered UI (`BRULE-044`)

`TEEP-02B`/`02C` locks **12 explicit backend/declarative extension capability categories** (reconciling `TOOL_CONNECTOR` and `AGENT_MIDDLEWARE` as distinct first-class capabilities) plus **Host-Rendered Declarative UI Contributions**:

| # | Category Code | Permitted Execution Tiers | Primary Business Responsibility | Default Fault Posture |
|---:|---|---|---|---|
| **1** | `PROVIDER_ADAPTER` | `T1` Declarative, `T2` Wasm, `T3` Sidecar | Model, multimodal, realtime, batch, embedding, rerank & OCR wire translation, probe validation, usage extraction & model discovery. | **`FAIL_CLOSED`** on target deployment (route resolver fails over pre-first-token to healthy fallback if configured). |
| **2** | `AUTH_PROVIDER` | `T2` Wasm, `T3` Sidecar | Custom IdP token verifiers, regional HSM / KMS key-wrapping adapters, and custom workload STS claim mappers. | **`FAIL_CLOSED`** (`401`/`503` — never falls open on authentication or key custody). |
| **3** | `ROUTING_STRATEGY` | `T2` Wasm (`0` network) | Deterministic candidate scoring over targets that have *already passed* Core residency, capability, health & ABAC pruning. | **`FAIL_OPEN_TO_CORE_SCORER`** (falls back to deterministic Core SWRR/preset scorer on timeout/trap while incrementing `FaultGuard`). |
| **4** | `GUARDRAIL_PROCESSOR` | `T1` Rules, `T2` Wasm, `T3` Sidecar | Pre-request, streaming-window, tool-output & post-response PII/secret/content/injection inspection, redaction & tokenization. | **`FAIL_CLOSED`** for mandatory confidentiality/blocking policies (`BRULE-026`); configurable `LOG_ONLY` for advisory shadow rules. |
| **5** | `CACHE_STRATEGY` | `T2` Wasm, `T3` Sidecar | Tenant-partitioned semantic vector similarity lookup/store and domain canonicalization hooks. | **`FAIL_OPEN_BYPASS_CACHE`** (treats extension fault/timeout as clean cache miss; never leaks cross-tenant hits). |
| **6** | `CONTEXT_TRANSFORMER` | `T1` Template, `T2` Wasm, `T3` Sidecar | Mandatory system preambles, MCP schema prose compaction, reversible PII tokenization hooks, and caller-scoped RAG enrichment (`FEAT-133`). | **`FAIL_CLOSED`** when policy marks preamble/RAG/tokenization mandatory; configurable bypass only for optional enrichment. |
| **7** | `TELEMETRY_EXPORTER` | `T1` Map, `T2` Wasm, `T3` Sidecar | Out-of-hot-path async export to warehouses (`ClickHouse`, `Iceberg`/`Parquet`), SIEM (`Splunk`, `Sentinel`), `WORM` archives, and billing reconcilers. | **`ASYNC_BUFFERED_RETRY`** (never blocks inference hot path; dead-letters + alerts on sustained sink failure; `WORM` strict mode configurable). |
| **8** | `NOTIFICATION_SINK` | `T1` Template, `T2` Wasm | Custom chat, paging, ticketing & IM formatters plus cryptographically verified `HITL` approval callback handlers. | **`ASYNC_OUTBOX_RETRY`** with dead-letter persistence (`LC-19`) and multi-channel fallback for `CRITICAL` alerts. |
| **9** | `CATALOG_FEED` | `T1` Signed Pack, `T2` Parser | Signed Model Intelligence Packs and custom FinOps rate-sheet parsers subject to `±25%` price-swing quarantine (`BRULE-007`). | **`QUARANTINE_ON_ANOMALY`** (retains prior verified active catalog snapshot on parse/signature/swing error). |
| **10** | `TOOL_CONNECTOR` | `T1` OpenAPI/GraphQL, `T2` Wasm, `T3` Sidecar | Virtualizes curated REST/GraphQL specs (`FEAT-081`) and supervised `stdio` bridges (`FEAT-082`) into governed MCP tools. | **`FAIL_CLOSED`** (`0` blind retries on `MUTATING`/`RESTRICTED` operations per `BRULE-037`). |
| **11** | `AGENT_MIDDLEWARE` | `T2` Wasm, `T3` Sidecar | Official `A2A` task/artifact inspection, delegation context filtering, and external evaluation/red-team runner adapters (`FEAT-094`). | **`FAIL_CLOSED`** on security/delegation guards; budget-capped abort on eval runs. |
| **12** | `SOLUTION_PACK` | `T1` Pure Declarative | Zero-code signed portable blueprints (`FEAT-147`) bundling routes, policies, guardrails, prompts, notifications & `@sha256` extension refs. | **`ATOMIC_PLAN_ROLLBACK`** (dry-run `plan` required; rejects unresolved variables or untrusted dependencies before `apply`). |
| **+ UI** | `ui_contributions` | `T1` Declarative Descriptor + Host Proxy | Localized configuration forms, standalone pages, entity tabs, dashboard widgets, charts, reports, tables & contextual row actions (`FEAT-104`). | **`ISOLATED_UI_BOUNDARY`** (schema/data error renders bounded Astryx Neutral error panel without crashing Console shell). |

---

## 2. Host-Rendered Declarative Extension UI Contract (`DEC-CAND-17 = OPTION A`, `BRULE-045`)

1. **Zero Arbitrary Third-Party JS & Zero Iframe Escape Hatch in `v1.0.0`:**
   - Extensions contribute Console UI **solely** through schema-validated declarative manifest descriptors (`ui_contributions`) rendered by host-owned `@astryxdesign/core` components under the `neutral` theme.
   - No third-party `<script>` bundles, `eval()`, Web Components, or custom `<iframe>` escape hatches may execute on the Admin origin in `v1.0.0`.
2. **Supported Declarative UI Surfaces (`FEAT-104`):**
   - **Typed Configuration & Secret-Slot Forms:** Auto-rendered setup/edit forms binding secret inputs directly into Vault write-only slots (`BlindHostCredentialBroker`) without round-tripping secret values back to browser state.
   - **Standalone Extension Pages & Entity Detail Tabs:** Read/action workspaces under Extensions or attached as tabs on Providers, Models, Routes, Traces, MCP Servers, or Agents.
   - **Dashboard Metric Strips, Charts, Tables & Reports:** Host-rendered Astryx tables, tabular-nums metric strips, and neutral operational charts/reports (e.g., guardrail block breakdowns, FinOps variance tables, warehouse sync lag).
   - **Contextual Row Actions:** RBAC-gated action triggers on supported entity rows with confirmation dialogs and `X-CSRF-Token` enforcement.
3. **Mandatory Design & 15-Locale Compliance (`BRULE-050`):**
   - Every extension UI descriptor ships localized string catalogs (`en` mandatory canonical source + up to all `15` supported locales, with deterministic fallback to `en` and CI validation warnings for missing translations), inherits Light/Dark mode automatically, obeys `Badge = numeric counts only` (zero dotted badges/frames, zero orange sidebar indicators), and maintains `0` `axe-core` violations and `0` horizontal overflow (`320–1920` px).

---

## 3. Authoring SDKs, Curated Marketplace & Governed Distribution (`DEC-CAND-03=A`, `DEC-CAND-18=A`)

1. **Developer Authoring & Local Preview Experience (`FEAT-102`, `FEAT-103`):**
   - Official `Apache-2.0` SDKs, starter templates, API reference docs, and worked examples for **Go, Rust, and TypeScript** across all applicable categories.
   - `tanpopo plugin dev | validate | test --fuzz --profile | ui-preview | pack` gives authors hot local iteration, offline cassette testing, `wazero` memory/latency profiling, ABI fuzzing, local Astryx Light/Dark/`15`-locale UI preview, and compatibility matrix validation before publishing.
2. **Curated Public & Embedded Marketplace (`FEAT-105`, `FEAT-106`, `DEC-CAND-03 = OPTION A`):**
   - Backed by cryptographically signed registry metadata, automated 7-stage CI publisher validation (manifest/UI schema lint, license scan, deterministic build/digest check, conformance cassettes, sandbox fuzzing, SBOM generation, Ed25519/Sigstore attestation), and independently distributed `OCI 1.1` artifacts — **requiring zero complex stateful Marketplace SaaS backend at GA**.
   - Supports verified publisher profiles (`@org/*` DNS/GitHub OIDC namespace verification), version compatibility matrices, **Security Nutrition Labels** (sandbox tier, exact outbound hosts, payload read/mutate flags, secret-slot types, UI slots), structured community/operator issue links & governed deprecation/advisory notices, version deprecation, and emergency cryptographic revocation.
3. **Direct Private & Offline Sources (`FEAT-107`..`111`, `DEC-CAND-18 = OPTION A`, `BRULE-046`, `BRULE-047`):**
   - Supports installation from (a) curated Public Marketplace, (b) **commit-SHA or verified signed-tag Git repositories** (`git+https` / SSH via Vault), (c) local `.tpkg` upload/directory bootstrap, (d) private `OCI 1.1` registries (`OCI_REGISTRY_AUTH` supported in Console/CLI/GitOps), (e) enterprise mirrors, and (f) dual-engine (`SQLite` & `PostgreSQL`) offline `.tpbundle` couriers.
   - **Hard Production Node Prohibition:** Gateway nodes accept only verifiable pre-built `.tpkg`/`.wasm` packages or pure Tier-1 declarative manifests/Solution Packs; running `go build`, `cargo`, `npm`/`pnpm`, `pip`, `make`, or arbitrary post-install scripts on Gateway nodes is unconditionally rejected.
   - **Lifecycle Governance:** Dependency resolution pins exact `@sha256` transitive digests in `tanpopo.lock`; upgrades surface a visual & CLI **`Delta-P` Permission Diff** blocking auto-upgrade whenever capabilities expand; operators can transition active packages to `INSTALLED_DISABLED` without triggering false security incidents (`DEF-044`), roll back to prior locked digests (`DEF-060`), and inspect live per-extension latency, trap rate, memory watermark, and trust status.
