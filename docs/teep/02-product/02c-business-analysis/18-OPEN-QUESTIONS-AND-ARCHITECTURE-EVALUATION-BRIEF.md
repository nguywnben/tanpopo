# 18 — Open Questions & `TEEP-03` Architecture Evaluation Brief

- **Document ID:** `TEEP-02C-DOC-18`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governance Rule:** Per Section 9 of the Founder directive, `TEEP-02C` **does not resolve** any of the `9` deferred technical architecture decisions (`DEC-CAND-04`, `08`, `09`, `11`, `12`, `15`, `16`, `21`, `22`) and **registers `4` additional architectural evaluation items (`DEC-CAND-23` .. `DEC-CAND-26`)** surfaced during `SCEN-E` comprehensive business analysis rather than prematurely picking technologies or schemas.

---

## 1. Nine Preserved Technical Decisions Deferred to `TEEP-03` (`DEC-CAND-04..22`)

| ID | Technical Decision Topic | Locked Business & Security Guarantees Required from `TEEP-03` | Required `TEEP-03` Spike / Benchmark Evidence |
|---|---|---|---|
| **`DEC-CAND-04`** | **Canonical `.tpkg` Package Signing & Reproducibility (`RR-001`)** | Identical signature verification across Linux, macOS, and Windows for built-in, CLI-packed, Git, OCI, and `.tpbundle` packages without online key dependencies; keeps `GATE-REL-07` human-gated. | Cross-OS reproducibility spike comparing `tanpopo:tpkg-tree:v1` Merkle manifest vs pinned deterministic archive bytes across Go upgrades (`FEAT-103`, `108`, `FND-003`). |
| **`DEC-CAND-08`** | **Monetary Representation & Sub-Micro Rounding** | Zero IEEE-754 floats; accurate metering of sub-micro-USD token prices, multimodal units (seconds/pixels/pages/chars), negotiated overrides, and historical settlement immutability (`BRULE-006`, `017`). | Overflow & rounding-drift proof across `10M+` token batches and `10^9` request rollups on SQLite + PostgreSQL (`FEAT-017`, `037`, `040`). |
| **`DEC-CAND-09`** | **Policy-as-Code (`ABAC`) & Conditional Routing Engine** | Strict monotonic narrowing (`FORBID > PERMIT`, `BRULE-029`), Turing-incomplete bounded evaluation (`< 0.5 ms p99` `[HYPOTHESIS]`), and static inspectability for What-If & Blast-Radius (`CGO_ENABLED=0`). | Memory/latency benchmark across `cedar-go`, `cel-go`, `OPA Rego`, and typed native AST (`FEAT-027`, `063`, `139`). |
| **`DEC-CAND-11`** | **Polyglot Extension SDK Guest Runtime (`Go`, `Rust`, `TypeScript`)** | First-class authoring ergonomics across all `12` extension categories under `CGO_ENABLED=0` host safety, `16 MiB` memory cap, `0` ambient sockets/FS, and deterministic `FaultGuard` containment. | Instantiation, binary-size, and latency benchmarks for TinyGo/Rust `wasm32` and TypeScript (`QuickJS-ng` Wasm snapshot vs WIT/Tier-3) (`FEAT-100`, `102`, `ARCH-014`). |
| **`DEC-CAND-12`** | **PostgreSQL `FORCE RLS` & Instance-Operator Schema (`ARCH-OBS-01`, `FND-001`)** | Eliminate all `18` `O(N_orgs)` sequential RLS loops and remediate the `org_encryption_keys` `KEK`-retirement count hazard (`FND-001`) while preserving non-bypassable `NOBYPASSRLS` tenant isolation. | Non-destructive ephemeral PG16 reproduction of `FND-001` + `10,000`-org benchmark (`FEAT-059`, `060`, `070`, `FND-001`, `002`). |
| **`DEC-CAND-15`** | **Astryx Neutral Layout, Token & Declarative UI Architecture** | `100%` host-rendered Astryx Neutral core & extension UI (`DEC-CAND-17=A`), Light/Dark parity, `WCAG 2.2 AA`, `15` locales, `0` horizontal overflow (`320–1920` px), and `<= 250 KB` gzip initial JS. | Component composition ADR + Vite chunk-splitting & `astryx doctor` / `axe-core` verification (`FEAT-104`, `121`, `NFR-013`..`015`). |
| **`DEC-CAND-16`** | **PostgreSQL Backup Envelope Verification & `FIPS 140-3` Profile** | Scheduled verified backups, isolated restore drills enforcing erasure/revocation tombstones (`BRULE-055`), and an optional `CGO_ENABLED=0` `FIPS 140-3` crypto build target. | Ephemeral PG16 PITR + Vault unwrap drill & Go native `GOFIPS140` cross-OS build verification (`FEAT-096`, `097`). |
| **`DEC-CAND-21`** | **Configuration Revision Storage & Non-Resurrecting Rollback Schema** | Secret-free immutable revisions, semantic diff, and rollback that never resurrects destroyed secrets, revoked credentials, erased tenants, or settled ledgers (`BRULE-053`, `054`). | Dual-DB schema & compaction design + rollback non-resurrection invariant tests (`FEAT-143`, `144`). |
| **`DEC-CAND-22`** | **Distributed Hot-Path Budget Admission & Lease Reconciliation** | Remove per-request SQL row-lock bottlenecks while guaranteeing `0 micro-USD` unauthorized hard-cap overrun across multi-pod races and Valkey failovers (`COND-PO-03`, `NFR-006`). | Formal state-machine specification + Valkey chaos failover benchmark (`FEAT-037`, `ARCH-002`, `013`). |

---

## 2. Four Newly Surfaced Technical Decisions Registered for `TEEP-03` (`DEC-CAND-23` .. `DEC-CAND-26`)

Expanding `SCEN-E` to `153 / 153` features (including `DEC-CAND-07 = OPTION B` full BiDi Realtime proxying, `FEAT-094`, `FEAT-133`, `FEAT-137`, and Coordinator `G1`..`G6` refinements) surfaced four concrete architectural questions that are **registered here for `TEEP-03` evaluation rather than prematurely selected**:

| ID | Surfaced In | Technical Architecture Question for `TEEP-03` | Required Business & Invariant Constraints |
|---|---|---|---|
| **`DEC-CAND-23`** | `FEAT-127` (`DEC-CAND-07=B`), `FEAT-036` | **Bidirectional Realtime WebSocket Proxy Transport, Frame-Window DLP & Rolling-Drain Architecture** | Must support long-lived full-duplex audio/event WebSockets without exhausting Go goroutine/buffer pools, enforce bounded audio/transcript guardrail windows and `SESSION_ESCROW` top-ups/cuts in proxied mode, and drain cleanly during rolling upgrades (`BRULE-008`, `NFR-010`). |
| **`DEC-CAND-24`** | `FEAT-137`, `FEAT-135`, `FEAT-074` | **`WORM` Legal-Hold Storage Adapter & Dual-Custody Cryptographic Hold-Token Design** | Must enforce statutory `GDPR Art. 17(3)(e)` hold precedence over TTL/erasure for covered records (`BRULE-033`) across both cloud Object-Lock (`S3 Object Lock` / `GCS Bucket Lock` / `Azure Immutable Blob`) and self-hosted append-only/air-gap targets without requiring proprietary hardware in `Mode A`. |
| **`DEC-CAND-25`** | `FEAT-125`, `FEAT-126`, `FEAT-128`, `FEAT-129` | **Tenant-Encrypted Staging Blob Store Abstraction for `/v1/files`, Async Batch & Async Video Assets** | Must stream multi-megabyte uploads/outputs outside `16 MiB` Wasm linear memory (`ARCH-017`), encrypt at rest under Project DEKs, enforce pre-ready DLP/MIME gates (`LC-07`), and work seamlessly on local disk (`Mode A`) and S3-compatible object storage (`Mode C`). |
| **`DEC-CAND-26`** | `FEAT-083` (`DEC-CAND-05=A`), `FEAT-151`..`153` (`DEC-CAND-19=A`) | **Protocol Revalidation & Cryptographic Envelope Specification for Official `A2A` Cutover and Fleet Spoke/Courier Directives** | Must revalidate the latest official Linux Foundation `A2A` wire spec version + RC9 registry migration path, and specify spoke mTLS/Ed25519 enrollment, monotonic directive replay watermarks, and `.tppromote` offline courier verification without Hub access to spoke Vault secrets (`BRULE-040`, `057`). |

---

## 3. Scope-Boundary Audit of Coordinator `G1` .. `G6` Refinements (`0` Unapproved Feature Additions)

Every Coordinator review requirement in `TEEP-02B`/`02C` §7 was evaluated against [`../02b-scope-lock/06-SCOPE-CHANGE-CONTROL.md`](../02b-scope-lock/06-SCOPE-CHANGE-CONTROL.md):
- **Result:** `100%` of the `G1`..`G6` review requirements constitute direct functional, security, financial, lifecycle, and UX elaborations of the existing approved `FEAT-001`..`FEAT-153` capabilities (`0` unapproved `FEAT-154+` features added; `0` approved features deferred or weakened).
- **Explicit Out-of-Scope Confirmation (`0` `SCR-CAND` Escalations Needed for Scope Lock):** General-purpose human-annotation SaaS platforms (`DEC-CAND-10=A`), native vector database / document ETL engines (`FEAT-133` boundary), stateful Marketplace build-farm SaaS (`DEC-CAND-03=A`), custom Console `<iframe>` / 3P JS plugins (`DEC-CAND-17=A`), consumer-subscription credential pooling (`DEC-004`), and Uchuusen corporate/commercial service workstreams remain explicitly excluded per Founder instruction.
