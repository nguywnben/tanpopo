# 09 — Extension Host, Polyglot Guest SDKs, Declarative UI & Curated Marketplace Architecture

- **Document ID:** `TEEP-03-DOC-09`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture` *(based on accepted `TEEP-02C` head `d29ddd4da579e5a43b91ead012811b692eff60c7`)*
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** *(All target `ADR-CAND-*` records have status **`PROPOSED`**; `QA-005` remains incomplete; `FND-003` / `RR-001` and `GATE-REL-07` remain **`BLOCKED`**).*
- **Governed Domains & Features (`SCEN-E`):** `DOM-17` (`FEAT-100..104`), `DOM-18` (`FEAT-105..111`), `DOM-25` (`FEAT-147`), plus cross-domain extension hooks (`FEAT-009, 010, 013, 018, 020, 028, 045, 052, 054..056, 059, 064, 080..083, 087, 089, 094, 115, 117, 133, 136, 137`)
- **Cross-References:** [`00-ARCHITECTURE-INDEX.md`](./00-ARCHITECTURE-INDEX.md) · [`01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md`](./01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md) · [`07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md`](./07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md) · [`08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md`](./08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md) · [`11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md`](./11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) · [`12-ADR-REGISTER/00-ADR-INDEX.md`](./12-ADR-REGISTER/00-ADR-INDEX.md) (`ADR-CAND-04`, `ADR-CAND-11`, `ADR-CAND-15` — **`PROPOSED`**) · [`13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md) (`SPIKE-T03-03`, `SPIKE-T03-05`)

---

## 1. Six Placement Tiers, Twelve Categories & Seven Host Kernel Invariants (`REC-02B-04`, `BRULE-044`)

### 1.1 Six Core-vs-Extension Placement Tiers

To preserve a zero-daemon single binary (`Mode A`) while allowing first-party `@tanpopo/*`, partner ISV, and community packages to ship independently of Core binary releases (`BRULE-012`), every capability maps onto one of six explicit placement tiers:
1. **`CORE_DATA_PLANE`** — Ingress routers, 6-step `Resolver`, `Uint128Pico` ledger/leases, `BlindHostCredentialBroker`, `SSRFGuardDialer`, `StagingStore`, `wazero` host runtime, `sse.Pump`, and hierarchical bulkheads.
2. **`CORE_CONTROL_PLANE`** — IAM/RBAC/ABAC, 3-tier Envelope Vault & KMS, `RFC 8785 JCS` audit chains, Four-Eyes, `What-If`/`Blast-Radius` engines, First-Party `Tanpopo Design System` (`TDS`) SPA shell & Declarative UI renderer (`ADR-CAND-15`), CLI, and Fleet/Update controllers.
3. **`HYBRID_CORE_CONTRACT_PLUS_EXTENSION`** — Trusted host pipeline + baseline implementation paired with open `.tpkg` hooks (`Guardrails`, `Semantic Cache`, `Routing Scorers`, `Context Transformers`, `Notification Sinks`).
4. **`OFFICIAL_BUNDLED_EXTENSION`** — Embedded `builtin.Catalog` `@tanpopo/*` adapters, baseline PII/secret rules, signed Model Intelligence Pack, and starter Solution Packs executing with **zero privileged backdoors** (`BRULE-012`).
5. **`MARKETPLACE_OR_PRIVATE_EXTENSION`** — On-demand `.tpkg` packages from Public Marketplace, commit/signed-tag Git, private `OCI 1.1`, local `.tpkg`, or `.tpbundle` couriers.
6. **`EXTERNAL_TOOLING_AND_INTEGRATION`** — `terraform-provider-tanpopo`, `tanpopo-operator`, `tanpopo-sdk-{rust,go,ts}`, and static Marketplace CI validators.

### 1.2 Complete `12` Backend/Declarative Categories + Orthogonal `ui_contributions` (`REC-02B-04`)

In frozen RC9, only `PROVIDER_ADAPTER` executes at runtime while `3` other manifest kinds are `ENUM_OR_CONTRACT_ONLY` (`FND-004 #7` `[SOURCE_VERIFIED]`). Target `v1.0.0` wires all **`12` reconciled backend/declarative categories** plus **Framework-Independent Host-Rendered Declarative UI (`ui_contributions` via `tanpopo.ui.v1`, `DEC-CAND-17=A`, `ADR-CAND-15`)**:

| # | Category Identifier | Execution Tiers | Latency / Arena Budget (`[DESIGN_PROPOSAL]`) | Default Fault Posture & Host Enforcement (`BRULE-044`) |
|---:|---|---|---|---|
| **1** | `PROVIDER_ADAPTER` | `T1` YAML, `T2` Wasm, `T3` Sidecar | `<= 5 ms`/call (`<= 1 ms` stream chunk), `16 MiB` | `FAIL_CLOSED` on deployment (`pre-first-token failover if configured`); `BlobRef` > `64 KiB` stays in host RAM. |
| **2** | `AUTH_PROVIDER` | `T2` Wasm, `T3` Sidecar | `<= 10 ms`, `16 MiB` | `FAIL_CLOSED` (`401`/`503` — never falls open on IdP verification, WIF mapping, or HSM/KMS wrapping). |
| **3** | `ROUTING_STRATEGY` | `T2` Wasm (`0` network) | `<= 1 ms`, `8 MiB` | `FAIL_OPEN_TO_CORE_SCORER` (scores **only** targets surviving Core Steps 1..5 governance pruning; `BRULE-013`). |
| **4** | `GUARDRAIL_PROCESSOR` | `T1` Rules, `T2` Wasm, `T3` Sidecar | `<= 10 ms` (`T2`), `<= 50 ms` (`T3`), `16 MiB` | `FAIL_CLOSED` for mandatory `BRULE-026` confidentiality/blocking rules; `LOG_ONLY` allowed solely for shadow rules. |
| **5** | `CACHE_STRATEGY` | `T2` Wasm, `T3` Sidecar | `<= 15 ms`, `16 MiB` | `FAIL_OPEN_BYPASS_CACHE` (runs **after** `BRULE-026` scrub; enforces `(org_id, project_id)` partition `BRULE-022`). |
| **6** | `CONTEXT_TRANSFORMER` | `T1` Template, `T2` Wasm, `T3` Sidecar | `<= 15 ms`, `16 MiB` | `FAIL_CLOSED` when policy marks preamble (`FEAT-089`), tokenization (`FEAT-136`), or governed RAG (`FEAT-133`) mandatory. |
| **7** | `TELEMETRY_EXPORTER` | `T1` Map, `T2` Wasm, `T3` Sidecar | Async batch (`out of hot path`), `16 MiB` | `ASYNC_BUFFERED_RETRY` (`FAIL_CLOSED_STRICT` opt-in solely for dual-custody `WORM` archival `FEAT-137`). |
| **8** | `NOTIFICATION_SINK` | `T1` Template, `T2` Wasm | Async outbox (`<= 5 s` HTTP), `16 MiB` | `ASYNC_OUTBOX_RETRY` -> `DEAD_LETTERED` (`LC-19`) with `CRITICAL` multi-channel fallback (`BRULE-048`). |
| **9** | `CATALOG_FEED` | `T1` Signed Pack, `T2` Wasm | Background sync (`<= 30 s`), `32 MiB` | `QUARANTINE_ON_ANOMALY` (`> ±25%` price-swing quarantine `BRULE-007`; never mutates settled ledgers). |
| **10** | `TOOL_CONNECTOR` | `T1` OpenAPI/GQL, `T2` Wasm, `T3` Sidecar | `<= 10 ms` overhead, `16 MiB` | `FAIL_CLOSED`; defaults unknown operations to `MUTATING/RESTRICTED` (`0` blind retries, `BRULE-037`). |
| **11** | `AGENT_MIDDLEWARE` | `T2` Wasm, `T3` Sidecar | `<= 10 ms` (`A2A/Tree`), bounded eval suite | `FAIL_CLOSED` on `A2A`/delegation guards; enforces suite budget caps & `BRULE-026` on external evals (`FEAT-094`). |
| **12** | `SOLUTION_PACK` | `T1` Pure Declarative (`0` code) | Plan/Apply time (`<= 5 s`) | `ATOMIC_PLAN_ROLLBACK` (`If-Match` guarded, `@sha256` extension refs, `0` raw secrets `BRULE-054`). |
| **+ UI** | `ui_contributions` | `T1` `tanpopo.ui.v1` Schema + Host `TDS` (`src/ui/*`) | `<= 1 MiB` proxy JSON | `ISOLATED_UI_BOUNDARY` (`0` 3P JS, `0` `<iframe>`, `0` Astryx lock-in, Light/Dark, `WCAG 2.2 AA`, `15` locales `DEC-CAND-17=A`). |

**Seven Non-Overridable Host Invariants (`BRULE-044`):** Across all `12` categories + `ui_contributions`, no extension can ever (1) read raw Vault secrets, (2) open unguarded sockets bypassing `SSRFGuardDialer`, (3) widen ancestor residency/`RBAC`/`ABAC` ceilings, (4) mutate settled `Uint128Pico` ledgers, (5) bypass PostgreSQL `FORCE RLS` or `JCS` audit chains, (6) execute 3P JS/iframes in the Console origin, or (7) bypass `Delta-P` consent or `< 5s` (`[HYPOTHESIS]`) emergency quarantine.

---

## 2. Polyglot Guest SDKs, `wazero` Sandbox & Tier-3 Sidecar Architecture (`DEC-CAND-11`, `ADR-CAND-11` `PROPOSED`, `SPIKE-T03-05`)

### 2.1 Empirical Guest Runtime Evaluation (`SPIKE-T03-05` `[RUNTIME_VERIFIED_LINUX_WAZERO]` vs `[HYPOTHESIS]`)

Under `CGO_ENABLED=0`, `ADR-CAND-11` (`PROPOSED`) retains `wazero v1.11.0` linear-memory sandboxing (`internal/extension/wasm`) with additive `runtime.proto` `v1.1` envelopes (plus the deterministic legacy `ABI v1.0` `MediaUsage` `double -> uint64 ms` host-boundary bridge verified in `SPIKE-T03-04`). In [`SPIKE-T03-05`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-05-POLICY-ENGINE-AND-POLYGLOT-WASM.md), real `Rust 1.100.0` and `Go 1.26.0` guests were compiled and benchmarked on Linux (`x86_64`) (`including FaultGuard infinite-loop termination in 19.24 ms`), while native `macOS/Windows` `wazero` runs and live TypeScript `QuickJS-ng`/`AssemblyScript` compilation remain `[UNVERIFIED]` (`[HYPOTHESIS]` budgets gated by `COND-PO-05`):

| Guest SDK Toolchain | Compilation Target | Artifact & Linear Memory (`<= 16 MiB` Cap) | Per-Call Latency | Host Imports & Category Suitability Bounds |
|---|---|---|---|---|
| **Rust (`tanpopo-sdk-rust`)** | `wasm32-unknown-unknown` *(or `wasm32-wasip1`)* | **`14 KB`** `.wasm` · **`1.06 MiB`** linear mem (`[RUNTIME_VERIFIED_LINUX_WAZERO]`) | **`20.18 us`** `[RUNTIME_VERIFIED_LINUX_WAZERO]` | `0` WASI imports required on `wasm32-unknown-unknown` (`wasm32-wasip1` uses the shared `13`-symbol zero-ambient allowlist). **Unrestricted (`12/12` categories)** incl. `<= 1 ms` `ROUTING_STRATEGY` (`#3`) & streaming hooks. |
| **Go 1.26+ (`tanpopo-sdk-go`)** | `GOOS=wasip1 GOARCH=wasm -buildmode=c-shared` (`//go:wasmexport`) | **`1.83 MB`** `.wasm` · **`2.31 MiB`** linear mem (`[RUNTIME_VERIFIED_LINUX_WAZERO]`) | **`1.74 us`** `[RUNTIME_VERIFIED_LINUX_WAZERO]` | Uses the `13`-symbol Zero-Ambient-Authority `AllowedWASISymbolsV1_1` stub (`args_get`, `args_sizes_get`, `clock_time_get`, `environ_get`, `environ_sizes_get`, `fd_close`, `fd_fdstat_get`, `fd_read`, `fd_write`, clock-only `poll_oneoff`, `proc_exit`, `ChaCha8` `random_get`, `sched_yield` — **`0` FS, `0` sockets, `0` host env**). **Unrestricted (`12/12` categories)** via warm pooled reactor reuse. |
| **TypeScript (`tanpopo-sdk-ts`)** | **(a) AOT Typed Subset** (`<= 1 ms` hot hooks)<br/>**(b) Pre-Initialized `QuickJS-ng` Wasm Snapshot** (`full TS/JS`) | AOT: `< 64 KB` / `~1 MiB` `[HYPOTHESIS]`<br/>`QuickJS-ng`: `~1.1–1.3 MB` / `~4–8 MiB` `[HYPOTHESIS]` | AOT: `< 25 us` `[HYPOTHESIS]`<br/>`QuickJS-ng`: `~0.15–0.8 ms` `[HYPOTHESIS]` | **Explicit Category Suitability Bounds (`[DESIGN_PROPOSAL]`):** `QuickJS-ng` snapshot supports Categories `#1` (envelope), `#2`, `#4`..`#11`; sub-millisecond `#3 ROUTING_STRATEGY` (`<= 1 ms`) and per-chunk `TransformStreamChunk` require **TS AOT subset, Go, or Rust**. |

### 2.2 Per-Tenant `DRR` Sandbox Scheduling & Cross-OS Tier-3 Sidecar Supervisor (`FEAT-100, 101`, `NFR-004`, `RR-023`)

```mermaid
flowchart LR
    Req["Tenant Request (org_id)"]
    DRR["Deficit Round-Robin (DRR) Fair Scheduler (Per-Org Quantum)"]
    Pool["Pre-Warmed wazero Module Pool (<= 16 MiB Arena, Deadline Context)"]
    FG["Scoped FaultGuard Breaker (Traps/Timeouts Isolated per Org + Extension)"]
    T3["Tier-3 Sidecar Supervisor (ConnectRPC over UDS / Ephemeral mTLS)"]
    Proxy["Host BlindBroker + SSRFGuard Outbound Proxy (0 Raw Secrets in Guest/Sidecar)"]

    Req --> DRR --> Pool & T3
    Pool --> FG
    Pool & T3 --> Proxy
```

1. **Noisy-Neighbor `DRR` & `FaultGuard` Isolation (`ARCH-014`, `NFR-004`):**
   - Replaces FIFO pool contention with per-`org_id` **Deficit Round-Robin (`DRR`)** queues over pre-instantiated `wazero` modules and enforces per-org + global `FaultGuard` trip counters (`preserving DEF-082 invariant: clearing a kill-switch leaves QUARANTINED until explicit unquarantine + re-enable`).
2. **Tier-3 OS-Isolated Sidecar Portability Matrix (`FEAT-101`, `RR-023`):**
   - For heavy native/ONNX/Python workloads (`e.g., GLiNER neural PII`), Tanpopo supervises child sidecar processes communicating via ConnectRPC (`runtime.proto` `v1.1`) with **honest OS capability enforcement** (`native macOS/Windows runtime verification marked [UNVERIFIED] until post-TEEP-05 CI`):
     - **Linux (`linux/{amd64,arm64}`):** `cgroup v2` memory/CPU ceilings + unprivileged `CLONE_NEWNET` (loopback/UDS only; zero direct NIC routing), `CLONE_NEWNS` read-only rootfs, `CLONE_NEWPID`, and `seccomp-bpf`.
     - **macOS (`darwin/*`) & Windows (`windows/amd64`):** `setrlimit` / Windows Job Objects (`JOB_OBJECT_LIMIT_PROCESS_MEMORY`, `KILL_ON_JOB_CLOSE`) + ephemeral per-boot `mTLS` loopback/named-pipe credentials + mandatory `HTTP_PROXY` pointing to Host `SSRFGuard`. Because macOS and Windows lack unprivileged kernel `CLONE_NEWNET`, `tanpopo doctor` and Console **Security Nutrition Labels** explicitly warn operators to run untrusted Tier-3 binaries inside Linux containers/VMs when strict kernel network-namespace containment is required (`RR-023`).

---

## 3. Framework-Independent Host Declarative Extension UI (`DEC-CAND-17=A`, `ADR-CAND-15` `PROPOSED`, `ARCH-018`, `FEAT-104`)

1. **Zero 3P JS, Zero Iframes & Zero Astryx Schema Coupling (`BRULE-045`, `REJ-002`, `Finding 6`):**
   - Extensions declare `ui_contributions` in `manifest.yaml` + `ui/*.schema.json` (`tanpopo.ui.v1` — `100%` framework- and vendor-independent) + `locales/{en,zh-Hans,...}.json`. The Console lazy-loads `ExtensionDeclarativeRenderer` (`chunked separately to keep initial JS <= 250 KB gzip`) and maps semantic `tanpopo.ui.v1` widgets onto **First-Party `Tanpopo Design System` (`TDS`) primitives & patterns (`src/ui/{primitives,patterns}`)** (`backed transiently by src/ui/adapters/astryx during Waves W1..W5 and swapped seamlessly to native Google Stitch-informed TDS in Wave W5B with 0 extension package changes`).
2. **Write-Only Secret Slots & Bounded Admin Proxy:**
   - Fields marked `"x-tanpopo-secret-slot": "<slot_name>"` render write-only masked inputs routed directly to Vault (`0` secret read-back). Data reads and contextual actions invoke **`GET /admin/v1/extensions/{id}/ui-data/{sourceId}`** and **`POST /admin/v1/extensions/{id}/ui-actions/{actionId}`**, enforcing session RBAC, `X-CSRF-Token`, `If-Match`, `<= 1 MiB` JSON payload ceiling, and isolated React `ErrorBoundary` panels.

---

## 4. Canonical `RFC 8785 JCS` Merkle `.tpkg` Signing, Curated Marketplace & Governed Installer (`DEC-CAND-03=A`, `04`, `18=A`)

### 4.1 Canonical File-Tree Merkle `.tpkg` Provenance (`ADR-CAND-04` `PROPOSED`, `SPIKE-T03-03`, `targeting FND-003 / RR-001`)

To eliminate all four root causes of RC9's `.tpkg` digest mismatch (`dual packers`, `CRLF/LF drift`, `compress/gzip` Go-version variance, and unpinned `clang` — while keeping `FND-003`/`RR-001` open until post-`TEEP-05` native 3-OS CI certification and `GATE-REL-07` human ceremony), `ADR-CAND-04` (`PROPOSED`) standardizes **`internal/extension/tpkg`**:
1. **Single Canonical File Set & Normalization:** Both `builtin.NewCatalog` and `tanpopo plugin pack` invoke `internal/extension/tpkg` including strictly `{manifest.yaml, README.md, CHANGELOG.md, LICENSE, NOTICE, plugin.wasm, dist/*.wasm, declarative/*, schemas/*, ui/*, locales/*.json}` (supporting **both `plugin.wasm` and `dist/*.wasm`** entrypoints while excluding `src/`, `cassettes/`, `*_test.go`), normalizing `\r\n -> \n` in UTF-8 text files while preserving binary `.wasm` `0x0d 0x0a` sequences untouched, sorting POSIX `/` paths lexicographically, and normalizing tar headers (`uid=0, gid=0, mtime=0, mode=0644`).
2. **Go-Version-Invariant Merkle Signature (`manifest.sig.jcs.json`):**
   - Computes `tree_merkle_sha256 = SHA256("tanpopo:tpkg-tree:v1\x00" || RFC8785_JCS(tree_inventory))` and signs `"tanpopo:tpkg-sig:v1\x00" || hex(tree_merkle_sha256) || ...` with `Ed25519` (using null-byte domain separators).
   - Verified in **[`SPIKE-T03-03`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-03-TPKG-CANONICAL-MERKLE-SIGNING.md)** (`[RUNTIME_VERIFIED_LINUX_SIMULATED_OS_FIXTURES]`; native `macos-15` `APFS` and `windows-2022` `NTFS` runner verification marked `[UNVERIFIED]` in `TEEP-03`): produces **100% identical Merkle root digests (`bfe71240...`) and Ed25519 signatures** across simulated Linux `LF`, Windows `CRLF`, and macOS reordered/`.DS_Store` fixtures, while `tanpopo.lock` pins both **`tree_merkle_sha256`** and transport **`artifact_sha256`**.

### 4.2 Curated Static Marketplace, Multi-Source Installer & `SOLUTION_PACK`s (`FEAT-105..111, 147`)

```mermaid
flowchart TB
    Src1["Curated Static Public Marketplace (Signed JCS Index + TUF Timestamp + OCI 1.1)"]
    Src2["Direct Git Repo (Immutable 40-char Commit SHA or Verified Signed Tag)"]
    Src3["Private OCI 1.1 Registry (OCI_REGISTRY_AUTH) / Local .tpkg"]
    Src4["Offline Air-Gap .tpbundle Courier (SQLite + PostgreSQL 16 Dual-Engine)"]
    Gate["Host Installer Gate (0 Server-Side Compilers/Scripts — BRULE-046)"]
    Pol["5-Tier org_extension_policies + Security Nutrition Label + Delta-P Consent (LC-18)"]
    Lock["Immutable tanpopo.lock (@sha256 Merkle + Artifact Pin & 1-Click Rollback)"]

    Src1 & Src2 & Src3 & Src4 --> Gate --> Pol --> Lock
```

| Subsystem | Architectural Design (`DEC-CAND-03=A`, `18=A`, `20=A`, `BRULE-046, 047`) | Targeted Historical Gaps |
|---|---|---|
| **Curated Static Marketplace (`FEAT-105, 106, 109`)** | Static CDN/mirror-hosted `index.jcs.json` + TUF-style expiring `timestamp.jcs.json` (anti-freeze/anti-rollback) + `OCI 1.1` blobs (`0` stateful SaaS backend at GA). Automated 7-stage CI publisher check (`schema`, `Apache-2.0`/license check, reproducible Wasm build, conformance cassettes, `wazero` fuzzing, CycloneDX SBOM, `Ed25519`/Sigstore attestation) + **Security Nutrition Labels**. | `DEC-CAND-03=A`; gateway boot has `0` dependency on Marketplace uptime (`NFR-012`). |
| **Direct Git, OCI, Local & Dual-Engine `.tpbundle` (`FEAT-107..111`)** | Pure-Go Git smart-HTTP/archive & OCI fetcher via `SSRFGuardDialer` + `BlindHostCredentialBroker` rejecting mutable branch refs in production and **unconditionally blocking any server-side compilation (`go build`, `cargo`, `npm`, `pip`)**. Extends `.tpbundle` import/export (`internal/cli/bundle`) to **both SQLite and PostgreSQL 16**, and exposes `org_extension_policies` in Console + CLI (`tanpopo org trust-policy`). | Targets `FND-010` / `DEF-049` (unsigned Day-0 `403` catch-22), `DEF-036` (`409`/SemVer upgrade), `DEF-044` (`INSTALLED_DISABLED`), and `DEF-060` (`tanpopo.lock` rollback). |
| **`SOLUTION_PACK` Blueprints (`Category #12`, `INN-04`, `FEAT-147`)** | Pure-declarative `.tpkg` blueprints declaring JSON-Schema input variables (`region`, `monthly_budget_usd`, `secret_slots`), `@sha256` extension dependencies, and secret-free routes/policies/guardrails/prompts. Applied atomically via Console Wizard or `tanpopo pack plan \| apply \| upgrade \| remove`, emitting a workspace config revision (`LC-20`) for 1-click rollback. | `BRULE-046`, `BRULE-053`, `BRULE-054`. |
