# 04 — Approved Strategic Product Decisions (`13`) & Deferred `TEEP-03` Technical Decisions (`9`)

- **Document ID:** `TEEP-02B-DOC-04`
- **Machine-Readable Companions:** [`data/approved-and-deferred-decisions.json`](./data/approved-and-deferred-decisions.json), [`data/approved-and-deferred-decisions.csv`](./data/approved-and-deferred-decisions.csv)

---

## 1. Thirteen Authoritative Founder-Approved Strategic Decisions (`LOCKED`)

### `DEC-CAND-01` — Open-Source (Apache-2.0) vs Commercial Enterprise Licensing Boundary
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-01`)
- **Approved Option:** **OPTION A — Commercial Open Source Strategy (100% Apache-2.0 Self-Hosted Platform)**
- **Binding Product Ruling:** All first-party Tanpopo self-hosted product capabilities — including Enterprise IAM, OIDC/SAML SSO, SCIM 2.0, hierarchical ABAC, AI FinOps, compliance evidence tooling, sovereign multi-region cells, multi-instance fleet management, polyglot extension SDKs, and offline air-gap bundles — shall be distributed under Apache-2.0. Zero commercial-license feature gating, zero proprietary 'Enterprise Edition' fork, and zero mandatory paid Uchuusen cloud dependency are permitted for approved self-hosted capabilities.
- **Guardrails & Prohibited Interpretations:** Must respect compatible permissive third-party dependency licenses (Apache-2.0, MIT, BSD, ISC; zero copyleft GPL/AGPL/SSPL in Core/Console) and preserve independently published community extension licenses in Marketplace metadata. Future managed hosting, professional services, support, and SLA offerings under Uchuusen are separate out-of-scope commercial workstreams.
- **Remaining `TEEP-03` Architecture Scope:** CI license-gate rules (scripts/ci/check.go --license) and third-party dependency SBOM verification carry forward as mandatory constraints.
- **Impacted Features & Cross-Cutting Items:** `FEAT-013`, `FEAT-038`, `FEAT-041`, `FEAT-061`, `FEAT-062`, `FEAT-063`, `FEAT-064`, `FEAT-066`, `FEAT-068`, `FEAT-071`, `FEAT-072`, `FEAT-079`, `FEAT-105`, `FEAT-138` *(+2 more)* · Enablers/NFRs/Risks: `NFR-018`

### `DEC-CAND-02` — v1.0.0 Release Scope Ambition vs Staged Multi-Release Horizon
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-02`)
- **Approved Option:** **SCEN-E — Complete Enterprise Flagship (153/153 Approved Features in v1.0.0)**
- **Binding Product Ruling:** All 153 product features (FEAT-001 through FEAT-153) across all 26 functional domains (G1: 28/28, G2: 23/23, G3: 33/33, G4: 24/24, G5: 25/25, G6: 20/20) are approved for Tanpopo v1.0.0 under SCEN-E, superseding SCEN-A..D (which are preserved as historical alternatives). Unlike SCEN-A, SCEN-E explicitly includes FEAT-094 (External Evaluation & Red-Team Integration), FEAT-133 (RAG Context Enrichment Connectors), and FEAT-137 (WORM Legal-Hold Archiver) in v1.0.0. Priority labels (P0/P1/P2/P3) govern internal dependency sequencing and assurance emphasis only and never authorize post-GA deferral.
- **Guardrails & Prohibited Interpretations:** Execution uses internally phased, dependency-driven development with independently gated milestones. Official extensions, SDKs, integrations, IaC providers, and Solution Packs are encouraged to maintain independent versioning and distribution cadences, provided every approved v1.0.0 capability is available, compatible, documented, and certified as part of the GA product ecosystem. Any material scope change requires explicit documented Founder approval.
- **Remaining `TEEP-03` Architecture Scope:** Internal milestone architecture sequencing and component boundaries are refined in TEEP-03/TEEP-04 without dropping any of the 153 features.
- **Impacted Features & Cross-Cutting Items:** `FEAT-001`, `FEAT-002`, `FEAT-003`, `FEAT-004`, `FEAT-005`, `FEAT-006`, `FEAT-007`, `FEAT-008`, `FEAT-009`, `FEAT-010`, `FEAT-011`, `FEAT-012`, `FEAT-013`, `FEAT-014` *(+139 more)* · Enablers/NFRs/Risks: None

### `DEC-CAND-03` — Curated Public Marketplace Hosting & Distribution Topology
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-03`)
- **Approved Option:** **OPTION A — Curated Public Marketplace via Signed Metadata, CI Validation & OCI Artifacts**
- **Binding Product Ruling:** Deliver a curated public Marketplace discovery experience and embedded Console Marketplace backed by signed registry metadata, automated CI-based publisher validation, independently distributed OCI artifacts, and governed private distribution — without requiring a complex stateful Marketplace SaaS backend at GA. Must support publisher profiles, documentation, compatibility matrices, security nutrition labels, namespace registration, publishing, updates, deprecation, revocation, and actionable validation feedback.
- **Guardrails & Prohibited Interpretations:** Gateway instances must never depend on live public Marketplace uptime to boot or serve traffic; offline mirrors and air-gap bundles remain first-class.
- **Remaining `TEEP-03` Architecture Scope:** Final technical index topology, static hosting/CDN cache verification, and CI moderation workflow mechanics remain subject to TEEP-03 evaluation.
- **Impacted Features & Cross-Cutting Items:** `FEAT-105`, `FEAT-106`, `FEAT-109`, `FEAT-110`, `FEAT-147` · Enablers/NFRs/Risks: None

### `DEC-CAND-05` — Legacy Custom /a2a/tasks Surface Disposition vs Clean LF A2A v1.0.1 Cutover
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-05`)
- **Approved Option:** **OPTION A — Clean Cutover to Official A2A Standard Before v1.0.0 GA**
- **Binding Product Ruling:** Replace the experimental RC9 pre-standard /a2a/tasks and /.well-known/agent.json wire contract with the official Linux Foundation A2A standard before v1.0.0 GA so zero unnecessary pre-GA protocol debt is carried into v1.0.0, while preserving existing registered agent/task metadata through a documented migration path.
- **Guardrails & Prohibited Interpretations:** Data migration for pre-GA agent registry rows must be deterministic, reversible in backup drills, and explicitly documented for RC upgraders.
- **Remaining `TEEP-03` Architecture Scope:** Exact applicable official A2A specification version (e.g., v1.0.1+) and wire-level JSON-RPC/HTTP+SSE/gRPC binding details must be revalidated during TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-083` · Enablers/NFRs/Risks: None

### `DEC-CAND-06` — Stateful /v1/responses (previous_response_id) & /v1/conversations Default Posture
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-06`)
- **Approved Option:** **OPTION A — Stateless Gateway Default with Explicit Per-Project Opt-In Encrypted Thread Storage**
- **Binding Product Ruling:** Gateway operation is stateless and zero-prompt-persistence by default. Projects may explicitly opt in to TTL-bounded, tenant-isolated, encrypted gateway conversation/thread storage, or explicitly permit governed provider-native stateful passthrough where compatible with residency and ZDR policies. Unsupported conversation identifiers, encrypted reasoning state, or required protocol fields must never be silently discarded.
- **Guardrails & Prohibited Interpretations:** When stateful mode is disabled, stateful parameters (such as previous_response_id or conversation_id) must fail deterministically with an actionable error rather than silently dropping conversation history.
- **Remaining `TEEP-03` Architecture Scope:** Thread state storage schema, Project-DEK envelope encryption layout, and compaction mechanics are deferred to TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-003`, `FEAT-005`, `FEAT-130` · Enablers/NFRs/Risks: None

### `DEC-CAND-07` — Realtime Voice/Audio Gateway Scope (Ephemeral Token Broker vs Full WebSocket BiDi Proxy)
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-07`)
- **Approved Option:** **OPTION B — Support Both Constrained Ephemeral Session Token Brokering AND Governed BiDi Realtime Proxying**
- **Binding Product Ruling:** Tanpopo v1.0.0 supports both (1) constrained ephemeral realtime session token brokering for low-latency direct client-to-provider WebRTC/WebSocket connections and (2) fully governed bidirectional realtime WebSocket proxying through Tanpopo Data Plane nodes. Product UX, policies, and documentation must unambiguously distinguish which security, DLP, metering, mid-session cancellation, and residency controls apply to proxied sessions versus direct-provider brokered sessions, and must never promise inline controls that cannot be enforced on direct-provider connections.
- **Guardrails & Prohibited Interpretations:** Direct-provider brokered sessions enforce pre-issuance policy/residency checks, constrained token TTL/model/modality scopes, and bounded escrow reservation + post-session reconciliation, whereas inline frame guardrails and immediate socket-sever cancellation require Governed BiDi Proxy mode.
- **Remaining `TEEP-03` Architecture Scope:** WebSocket/WebRTC transport architecture, frame-buffering backpressure, and cluster session routing are deferred to TEEP-03 (see DEC-CAND-23).
- **Impacted Features & Cross-Cutting Items:** `FEAT-127` · Enablers/NFRs/Risks: None

### `DEC-CAND-10` — Built-In Prompt & Evaluation Depth vs External Observability Integration
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-10`)
- **Approved Option:** **OPTION A — Gateway-Native Prompt Management & Evaluation + External Platform Interoperability**
- **Binding Product Ruling:** Deliver all approved prompt management and evaluation capabilities (FEAT-088..FEAT-094) — versioned encrypted prompts, mandatory preambles, GitOps sync, deterministic regression cassettes, budget-capped shadow evaluation, online structural quality scoring, and external CI/red-team evaluation integration — natively on SQLite/PostgreSQL without building a general-purpose human-annotation SaaS suite or requiring a mandatory analytical warehouse (REJ-004). Specialized external observability/evaluation platforms remain optional OTel/API integrations.
- **Guardrails & Prohibited Interpretations:** Shadow and CI evaluation runs must obey explicit tenant/project FinOps budget caps and zero-silent-PII-leakage telemetry defaults.
- **Remaining `TEEP-03` Architecture Scope:** Cassette storage format, online evaluator worker isolation, and OTel gen_ai.evaluation.* span mapping details are deferred to TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-022`, `FEAT-050`, `FEAT-052`, `FEAT-088`, `FEAT-089`, `FEAT-090`, `FEAT-091`, `FEAT-092`, `FEAT-093`, `FEAT-094`, `FEAT-117` · Enablers/NFRs/Risks: None

### `DEC-CAND-13` — Failure Payload Debugging Default (Recipient-Key HPKE vs Vault Project-DEK)
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-13`)
- **Approved Option:** **OPTION A — Metadata-Only Observability Default; Bounded Recipient-Public-Key Debug Capture Primary**
- **Binding Product Ruling:** Observability is strictly metadata-only by default and payload debugging is disabled by default. When explicitly enabled under bounded TTL, sampling, byte-size, and approval controls, recipient-public-key encryption is the primary debug-capture posture (so gateway operators/DBAs do not hold private decryption keys at rest), complemented by optional governed Four-Eyes Vault-based debug capture sessions. Documentation must never claim that encrypted stored capsules protect plaintext against every form of live host/memory runtime compromise.
- **Guardrails & Prohibited Interpretations:** All debug capture modes must run after BlindHostCredentialBroker credential scrubbing, enforce hard TTL expiration, record JCS audit trail entries, and respect GDPR erasure / legal-hold policies.
- **Remaining `TEEP-03` Architecture Scope:** Exact cryptographic encapsulation suite (RFC 9180 HPKE vs equivalent vetted public-key construction) and complete runtime threat model are evaluated in TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-134` · Enablers/NFRs/Risks: None

### `DEC-CAND-14` — Dedicated Admin Plane Network Listener (--admin-listen / TANPOPO_ADMIN_LISTEN_ADDR)
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `OQ-14`)
- **Approved Option:** **OPTION A — Support Optional Dedicated Admin Plane Network Listener & Interface Isolation**
- **Binding Product Ruling:** Support optional physical network listener and interface separation (--admin-listen / TANPOPO_ADMIN_LISTEN_ADDR) for /admin/v1/* and the Web Console while preserving both zero-config unified single-port single-process deployment and distributed --role control-plane / --role data-plane deployment.
- **Guardrails & Prohibited Interpretations:** When --admin-listen is configured, Data-Plane listener ports must reject /admin/v1/* and Console routes at the router boundary without leaking admin endpoint existence, and tanpopo doctor must accurately report listener isolation state (resolving FND-019).
- **Remaining `TEEP-03` Architecture Scope:** TLS certificate binding per listener and graceful reload semantics are specified in TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-049`, `FEAT-098`, `FEAT-119`, `FEAT-123`, `FEAT-124` · Enablers/NFRs/Risks: `FND-019`

### `DEC-CAND-17` — Extension-Contributed Console UI Isolation Model (Declarative Schema Only vs Sandboxed Iframe)
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `NEW-TEEP-02A`)
- **Approved Option:** **OPTION A — 100% Host-Rendered Declarative Extension UI Using Astryx Neutral (Zero 3P JS, Zero Iframe Escape Hatch in v1.0.0)**
- **Binding Product Ruling:** Extension-contributed Console UI runs exclusively via host-rendered declarative descriptors built on the Astryx Design System (Neutral theme, Light/Dark parity, 15 locales, WCAG 2.2 AA), supporting localized configuration forms, standalone pages, entity detail tabs, dashboard widgets, charts, reports, tables, and contextual actions. Arbitrary third-party JavaScript execution on the Admin origin is prohibited (REJ-002), and no custom iframe escape hatch is included in v1.0.0.
- **Guardrails & Prohibited Interpretations:** All extension UI data fetches and action invocations traverse host-authenticated, RBAC-gated, CSRF-protected Admin API proxies with strict response-size and rate bounds; zero external CDN/font/script requests.
- **Remaining `TEEP-03` Architecture Scope:** Declarative UI JSON/YAML schema grammar, chart/report primitive catalog, and DEC-CAND-15 Astryx layout token rules are designed in TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-104` · Enablers/NFRs/Risks: `ARCH-018`, `REJ-002`

### `DEC-CAND-18` — Direct Git Repository Extension Source Execution Policy
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `NEW-TEEP-02A`)
- **Approved Option:** **OPTION A — Governed Direct Git (Immutable Commit / Verified Signed Tag), Local, OCI & Mirror Sources Without Server-Side Compilation**
- **Binding Product Ruling:** Support direct extension and Solution Pack installation from immutable commit-pinned or verified signed-tag Git repositories, local .tpkg packages, OCI registries, and enterprise mirrors across public and private sources under explicit organization trust and permission policies. Require verifiable pre-built artifacts or pure declarative packages; arbitrary server-side source compilation, build scripts, or package-manager dependency installation on production Gateway nodes are strictly prohibited.
- **Guardrails & Prohibited Interpretations:** Git and OCI fetches must traverse SSRFGuardDialer + BlindHostCredentialBroker (Vault-sealed deploy tokens / SSH keys / OCI_REGISTRY_AUTH), reject mutable unpinned branch refs in production policies, and lock resolved content digests in tanpopo.lock.
- **Remaining `TEEP-03` Architecture Scope:** Git packfile/archive fetch protocol implementation (pure-Go git smart-HTTP/SSH subset vs archive API) and DEC-CAND-04 signature verification are evaluated in TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-110` · Enablers/NFRs/Risks: None

### `DEC-CAND-19` — Multi-Instance Fleet Management Control Topology (Pull/Courier vs Central Push)
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `NEW-TEEP-02A`)
- **Approved Option:** **OPTION A — Pull-Based & Signed-Courier Fleet Governance Without Hub Possession of Spoke Root Secrets**
- **Binding Product Ruling:** Govern multi-instance fleets through pull-based synchronization and signed offline courier bundles (.tppromote), cryptographically verified emergency/policy directives, and authenticated spoke health/drift reporting. The Fleet Hub must never require unrestricted administrative root credentials or spoke Vault KEK/DEK secrets. Must support connected and air-gapped spokes, staged environment promotion pipelines, signed emergency directives, spoke enrollment/revocation, explicit command acknowledgment, replay protection, and transparent reporting of offline, delayed, and unacknowledged spoke states.
- **Guardrails & Prohibited Interpretations:** Compromise of a Fleet Hub must not grant silent plaintext decryption of spoke Vault secrets or unverified arbitrary secret exfiltration from spoke instances.
- **Remaining `TEEP-03` Architecture Scope:** Spoke identity mTLS/Ed25519 enrollment protocol, monotonic directive sequence watermarks, and drift digest canonicalization are deferred to TEEP-03 (see DEC-CAND-26).
- **Impacted Features & Cross-Cutting Items:** `FEAT-138`, `FEAT-151`, `FEAT-152`, `FEAT-153` · Enablers/NFRs/Risks: None

### `DEC-CAND-20` — Product Update Center & Security Advisory Network Check Default
- **Status:** **`APPROVED`** (`TEEP-02B` · Origins: `NEW-TEEP-02A`)
- **Approved Option:** **OPTION A — Offline-by-Default Product Update & Security Advisory Posture with Zero-Telemetry Opt-In**
- **Binding Product Ruling:** Product Update Center and Security Advisory feeds are offline-by-default (zero unsolicited outbound calls on boot). Onboarding (/setup and Operations settings) provides a prominent, explicit opt-in toggle to retrieve signed static release/advisory metadata with zero usage analytics, prompt disclosure, or installation telemetry, alongside first-class offline manifest/advisory file import. Tanpopo must never automatically replace binaries or restart production instances, and automatic extension quarantine on critical advisories remains strictly governed by explicit admin-configured trust policies.
- **Guardrails & Prohibited Interpretations:** Preserves NFR-012 zero-egress air-gap compliance out of the box while giving connected operators frictionless 1-toggle signed update and TANPOPO-SA-* vulnerability visibility.
- **Remaining `TEEP-03` Architecture Scope:** Signed advisory feed schema (OSV/CSAF-compatible JCS JSON) and Ed25519 offline root rotation mechanics are specified in TEEP-03.
- **Impacted Features & Cross-Cutting Items:** `FEAT-077`, `FEAT-109`, `FEAT-149`, `FEAT-150` · Enablers/NFRs/Risks: `NFR-012`

---

## 2. Nine Technical Architecture Decisions Explicitly Deferred to `TEEP-03` (`UNRESOLVED BY DESIGN`)

Neither `TEEP-02B` nor `TEEP-02C` resolves the nine technical architecture decisions below. Instead, `TEEP-02B` locks the **required product outcome and non-negotiable business/security invariants**, leaving formal benchmarking, prototyping, and ADR selection to **`TEEP-03`**:

| Decision ID | Source | Deferred Technical Topic | Locked Product Outcome & Invariants | Architectural Evaluation Questions for `TEEP-03` |
|---|---|---|---|---|
| **`DEC-CAND-04`** | `OQ-04` | **Canonical .tpkg Package Signature Target & Cross-OS Reproducibility Format (RR-001)** | Identical cryptographic verification results across Linux, macOS, and Windows for built-in, CLI-packed, OCI-pulled, Git-pinned, and air-gap .tpbundle extensions without weakening offline Ed25519 provenance. | Evaluate Canonical File-Tree Merkle Manifest (tanpopo:tpkg-tree:v1) vs deterministic uncompressed/pinned-gzip archive byte signing across Go compiler upgrades. \| Reproduce and document exact byte-level sensitivities across builtin.NewCatalog, tanpopo plugin pack, POSIX LF vs Windows CRLF checkouts, and containerized Wasm compilation. \| Define migration/re-signing ceremony requirements for official @tanpopo/* packages while keeping GATE-REL-07 human-gated. |
| **`DEC-CAND-08`** | `OQ-08` | **High-Precision Monetary Representation, Multi-Unit Rate Cards & Sub-Micro Rounding** | Deterministic, zero-IEEE-754-float financial accounting supporting sub-micro-USD token rates (e.g., USD 0.01–0.15 per 1M tokens), per-second/pixel/page/character multimodal units, negotiated overrides, and transparent rounding rules with zero silent \$0 underbilling. | Compare int64 nano-USD per 1M units + sub-micro carry accumulator vs 1 micro-USD per-request ceiling floor vs scaled u128 fixed-point decimals. \| Define deterministic rounding direction (half-even vs ceiling) at reservation vs settlement boundaries and multi-currency display conversion isolation. \| Prove overflow safety across 10M+ token batch jobs and multi-year enterprise rollups on both SQLite and PostgreSQL. |
| **`DEC-CAND-09`** | `OQ-09` | **Policy-as-Code (ABAC) & Conditional Routing Expression Engine** | Deterministic, bounded-latency (< 0.5 ms p99 target hypothesis), Turing-incomplete policy and routing predicate evaluation enforcing strict monotonic parent-to-child narrowing (forbid overrides permit; child cannot widen parent ceiling). | Benchmark cedar-policy/cedar-go + cel-go vs unified CEL vs embedded OPA Rego vs typed native AST under CGO_ENABLED=0. \| Verify compile-time validation, memory allocation per request, and static analyzability for What-If simulation and Blast-Radius cut-set previews. |
| **`DEC-CAND-11`** | `OQ-11` | **Polyglot Extension SDK Guest Runtime & ABI Architecture (Go, Rust, TypeScript)** | First-class documented SDKs, templates, and local conformance tooling for Go, Rust, and TypeScript authors across all 12 backend/declarative extension categories while preserving CGO_ENABLED=0 host safety and strict memory/deadline isolation. | Evaluate wazero Wasm 1.0 custom ABI vs WASI Preview 2 / WIT component lowering vs QuickJS-ng Wasm snapshot compilation for TypeScript. \| Measure cold-instantiation time, binary size, and per-call serialization latency against the 16 MiB arena and category deadline budgets. |
| **`DEC-CAND-12`** | `OQ-12` | **PostgreSQL FORCE RLS & Instance-Operator Identity Architecture (ARCH-OBS-01 & FND-001)** | Eliminate all 18 O(N_orgs) sequential RLS loops and remediate the FND-001 org_encryption_keys KEK-retirement count visibility hazard while preserving strict non-bypassable tenant isolation under NOBYPASSRLS application roles. | Reproduce FND-001 non-destructively against ephemeral PostgreSQL 16 with populated multi-org org_encryption_keys under FORCE RLS. \| Compare decoupled SYSTEM principals (org_id IS NULL + explicit tenant membership bindings) vs narrowly scoped SECURITY DEFINER lookup functions/views audited under least-privilege threat modeling. |
| **`DEC-CAND-15`** | `OQ-15` | **Astryx Neutral Console Layout, Token & Declarative UI Rendering Architecture** | Zero raw unstyled HTML drift, consistent Astryx Neutral Light/Dark parity, zero horizontal page overflow (320–1920 px), WCAG 2.2 AA compliance (0 axe violations), <= 250 KB gzip initial JS bundle, and unified rendering for core and declarative extension UIs. | Reconcile AGENTS.md Astryx component composition rules with token-bridged operational patterns (responsive mobile stacked tables, metric strips, topology/diff views). \| Define lazy chunk-splitting boundaries so Marketplace, What-If, Topology Graph, Playground, and Declarative UI renderers stay within the <= 250 KB gzip initial bundle ceiling. |
| **`DEC-CAND-16`** | `OQ-16` | **PostgreSQL Backup/Restore Envelope Verification & Optional FIPS 140-3 Crypto Build Profile** | Scheduled/automated backup orchestration, retention, cryptographic envelope verification, and isolated restore drills across SQLite (.tpop.enc) and PostgreSQL (PITR + Vault envelope validation), plus an optional FIPS 140-3 compliant build profile for regulated deployments. | Design tanpopo backup verify-pg / isolated restore-drill harness verifying KEK/DEK unwrap integrity without mutating live production clusters. \| Evaluate Go 1.26+ native fips140=on GOFIPS140 pure-Go cryptographic module compatibility with CGO_ENABLED=0 across Linux/macOS/Windows. |
| **`DEC-CAND-21`** | `NEW-02A` | **Immutable Configuration Revision History, Semantic Diff & Rollback Storage Schema** | Secret-free immutable revision history per resource and workspace checkpoint, semantic field-level diffing, dry-run What-If preview, and safe If-Match rollback that never resurrects destroyed secrets, revoked credentials, erased tenants, or settled financial ledgers. | Compare normalized per-entity revision tables + workspace manifest pointers vs content-addressed canonical JCS blobs in SQLite/PostgreSQL. \| Define compaction/retention watermarks and tombstoned-reference validation rules during rollback planning. |
| **`DEC-CAND-22`** | `NEW-02A` | **Distributed Hot-Path Budget Admission & Lease Reconciliation Algorithm** | Remove per-request relational row-lock serialization during normal budget headroom while enforcing hard budget ceilings near exhaustion, surviving Valkey failovers/restarts (COND-PO-03), and reclaiming crashed-pod holds deterministically. | Benchmark hierarchical pod budget leases with Low-Water-Mark cutover to centralized Valkey Lua/SQL vs sharded Valkey Lua token buckets. \| Prove worst-case concurrent overrun bounds (= 0 micro-USD under hard-cap mode) across pod crashes, network partitions, and Valkey primary failover. |
