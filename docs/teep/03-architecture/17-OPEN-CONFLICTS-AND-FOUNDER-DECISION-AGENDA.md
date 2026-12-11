# 17 — Open Architectural Conflicts, Trade-Offs & Founder Decision Agenda (`TEEP-03` Gate)

- **Document ID:** `TEEP-03-DOC-17`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs (`Targeted Architecture Remediation`)
- **Machine-Readable Companions:** [`data/open-conflicts-and-decisions.json`](./data/open-conflicts-and-decisions.json), [`data/open-conflicts-and-decisions.csv`](./data/open-conflicts-and-decisions.csv)
- **Gate Resolution Status (`DEC-100`, `2026-12-01`):** **`RATIFIED AT TEEP-03 — ARCHITECTURE REVIEW GATE`** (`CONF-T03-01..03`, `TENS-T03-01..05`, and all `15` `ADR-CAND-04..27` records formally approved by the Founder via `DEC-100`, governing [`../04-specifications/00-SPECIFICATION-INDEX.md`](../04-specifications/00-SPECIFICATION-INDEX.md)).
- **Governance Rule (`COND-PO-05`):** Surfaces every baseline code-vs-documentation discrepancy, physical distributed-systems trade-off (`CAP` / uncertain crash exposure / witness anti-rollback & enclave bounds / finite drain windows / cold-backup custody), and `TEEP-03` ADR ratified at the **`TEEP-03 — ARCHITECTURE REVIEW GATE`**. Zero silent requirement dilution or historical file edits were performed.

---

## 1. Baseline Code-vs-Documentation Discrepancies Ratified by Founder (`CONF-T03-01 .. 03`, `DEC-100`)

| Conflict ID | Source of Tension | Frozen RC9 Source Reality (`[SOURCE_VERIFIED]`) | Historical Doc Prose | Ratified `TEEP-03` / `DEC-100` Resolution (`APPROVED`) |
|---|---|---|---|---|
| **`CONF-T03-01`** | **Canonical `15`-Locale Code Set** | `web/console/src/i18n/locales.ts:1-17`, `internal/pkg/i18n/locales/`, `docs/guides/*`, `scripts/ci/check.go:1457`, and `BR-122-03` ship and CI-enforce **`zh-Hans, zh-Hant, de, en, es, fr, id, it, ja, ko, pt, ru, th, tr, vi`** (`Portuguese`, `Russian`, `Thai`). | `TEEP-02C-DOC-07:17` and `02a` `NFR-014` CSV text listed `pt-BR, nl, pl` (`Brazilian Portuguese`, `Dutch`, `Polish`). | **Ratified (`DEC-100`):** Shipped `pt, ru, th` `15`-locale set confirmed as canonical (adding automatic BCP-47 `pt-BR -> pt` fallback negotiation so Brazilian Portuguese browsers resolve seamlessly without dropping shipped `Russian` and `Thai` bundles). |
| **`CONF-T03-02`** | **Transitional Offline Font Asset vs Deferred Final `TDS` Font Selection** | `web/console/vite.config.ts:13` and `tokens.css:8` bundle self-hosted **`Google Sans` (`local-google-sans-fonts.css`, OFL-1.1 `.woff2` subsets)**, while `package.json:29` carries unused `@fontsource/figtree: 5.3.0`. | `AGENTS.md` references `local-figtree-fonts.css`; `FND-019` referenced unused `@fontsource-variable/inter`. | **Ratified (`DEC-100`):** Final `Tanpopo Design System` (`TDS`) font family selection, palette, and component aesthetics remain **explicitly DEFERRED / UNLOCKED** for the Founder's **Google Stitch** visual exploration (`Wave W5B`); keep existing offline `Google Sans` `.woff2` solely as a `0`-CDN transitional baseline during `Waves W0..W5`, drop unused `@fontsource/figtree`, and execute controlled `AGENTS.md` governance amendments in `W0` & `W5B` (`ADR-CAND-15`). |
| **`CONF-T03-03`** | **IEEE-754 `double` Audio Fields in Existing `runtime.proto:197-204`** | `MediaUsage` in `proto/tanpopo/extension/v1/runtime.proto:197-204` declares `double audio_input_seconds = 3; double audio_output_seconds = 4;`. | `ADR-0005` & `DEC-CAND-08` prohibit IEEE-754 floats in financial metering. | **Ratified (`DEC-100`):** Deprecate fields `3..4`, append non-float tags `7..12` (`audio_input_millis = 7`, `audio_output_millis = 8`, `video_duration_millis = 9`, `tts_utf8_chars = 10`, `search_grounding_queries = 11`, `raw_cost_override_pico_str = 12`), hard-reject floats on `abi_version >= "1.1"`, and normalize legacy `abi_version == "1.0"` finite `0..86400s` floats once at the Host ABI boundary to `uint64` `HalfEven` milliseconds (`0` floats in FinOps, `ADR-CAND-08, 11`). |

---

## 2. Five Physical & Distributed-Systems Trade-Offs Explicitly Formalized in `PROPOSED` ADRs (`TENS-T03-01 .. 05`)

Rather than hiding physical impossibilities behind optimistic prose, `TEEP-03` makes five engineering trade-offs explicit for Founder sign-off:

1. **`TENS-T03-01` — `CAP` Conservation & Uncertain Crash Quarantine vs Availability (`ADR-CAND-22`, `NFR-006` vs `NFR-008`):**
   - *Physics:* Guaranteeing **`0` unauthorized pre-hold ceiling overrun** (`NFR-006`) across `8` pods, crash-before-checkpoint windows, stale partitioned lease holders, Valkey async failovers (`COND-PO-03`), and `4h` Sovereign Regional Cell WAN partitions (`FEAT-138`, `NFR-008`) requires epoch-fenced disjoint slices **and forbidding reclamation of uncheckpointed crash exposure without deterministic non-execution proof**.
   - *Explicit Trade-Off:* Uncheckpointed slice balance on a crashed/unreachable pod is quarantined into **`EXPIRED_UNCERTAIN_QUARANTINED`** (`temporarily reducing spendable headroom until non-execution proof arrives or aging into SETTLED_UNRECONCILED_EXPOSURE`), provider-continuing work above pre-hold accrues `NegativeCarryover`, and an isolated Sovereign Cell exhausting its regional envelope fails closed (`HTTP 429 budget_partition_lease_exhausted`).
2. **`TENS-T03-02` — PITR Rewind, Stale-Witness Rollback & Standalone/Air-Gap Physical Boundaries (`ADR-CAND-16`, `ADR-CAND-27`, `BRULE-035`, `BRULE-055`, `COND-PO-02`):**
   - *Physics:* Restoring a `T - 24h` backup erases in-DB tombstones; an un-anchored external witness log can be rolled back to a valid-but-stale prefix; a single-disk `Mode A` VM snapshot revert rewinds both DB and local witness files simultaneously; and exfiltrated cold ciphertext under an un-rotated static `KEK` remains decryptable offline outside Tanpopo.
   - *Explicit Trade-Off:* `ADR-CAND-27` pairs the append-only `TombstoneWitnessPort` with an **independent monotonic `WitnessTipAnchorPort`**, co-signed key rotation, and a split-transaction 3-step crash-safe commit protocol (`sub-ms local advisory-lock staging -> zero-DB-lock external flush -> row-scoped local finalization`, blocking `/readyz` on missing anchor, stale prefix, gap, or fork with `0` break-glass override), while explicitly disclosing `MODE_A_LOCAL_NON_BYZANTINE_WITNESS` single-disk bounds, `Mode D` separate internal `WORM`/HSM fault-domain requirements, and `COND-PO-02` `KEK` rotation obligations.
3. **`TENS-T03-03` — Literal `0`-Drop Rolling Upgrades vs Finite Drain Windows on `15–60m` Realtime/MCP Sessions (`ADR-CAND-23`, `NFR-010`):**
   - *Physics:* `--prestop-wait` (`5s`) + `--drain-timeout` (`90s` default / `300s` max) targets **`0` dropped turns (`100.00%` completion)** for bounded HTTP/SSE inference turns (`targeting RR-020`), while `60m` WebSocket voice sessions, `/mcp` `subscriptions/listen`, and `/traces/tail` exceed any finite pod replacement deadline.
   - *Explicit Trade-Off:* Sessions exceeding `--drain-timeout` receive a structured pre-close drain/reconnect frame (`server.draining` + `Last-Event-ID` / Valkey-migrated `Mcp-Session-Id`) so clients resume cleanly on healthy pods without silent mid-frame truncation or lost billing settlement.
4. **`TENS-T03-04` — TypeScript Guest Ergonomics vs `<= 16 MiB` / Sub-Millisecond Hot-Path Sandbox Limits (`ADR-CAND-11`, `FEAT-102`):**
   - *Physics:* Embedding a full JS VM (`QuickJS-ng`) inside `.wasm` targets `~4–6.5 MiB` `[HYPOTHESIS]` for JSON-envelope categories (`PROVIDER_ADAPTER`, `TOOL_CONNECTOR`, `NOTIFICATION_SINK`), whereas JS GC/JSON serialization adds higher tail jitter than `14 KB` Rust (`20.18 us`) or `Go` (`1.74 us`) on `< 1 ms` `ROUTING_STRATEGY` scorers.
   - *Explicit Trade-Off:* `tanpopo-sdk-ts` provides **two compilation profiles**: (a) `Tier-TS-JSSnapshot` (`QuickJS-ng` snapshot) for general envelope categories, and (b) `Tier-TS-AOT` (`AssemblyScript`-compatible) for ultra-low-latency `ROUTING_STRATEGY` and per-chunk streaming hooks (`preserving the 16 MiB default cap`).
5. **`TENS-T03-05` — In-Boundary Pre-Egress File/Batch Staging vs `Mode A` Local Disk Bounds (`ADR-CAND-25`, `BRULE-026`):**
   - *Physics:* Completing `100%` MIME/malware/secret/PII inspection inside Tanpopo before `1` external byte leaves (`prohibiting upload-then-delete`) requires buffering uploaded `/v1/files`, batch `.jsonl`, and `/v1/ocr` documents in encrypted `64 KiB` (`4 KiB` overlap) `StagingStore` chunks.
   - *Explicit Trade-Off:* `Mode A` enforces bounded encrypted staging quotas (default `min(2 GiB, 25% free disk)`, max single upload `100 MiB` configurable; `512 MiB` in `Mode C` S3/GCS), failing closed with `HTTP 413`/`507` rather than exhausting standalone host disks or streaming uninspected bytes upstream.

---

## 3. Complete Founder & Coordinator Approval Agenda (`15` `PROPOSED` ADRs + `3` Baseline Confirmations)

At the **`TEEP-03 — ARCHITECTURE REVIEW GATE`**, the Founder and Coordinator are requested to review and issue `APPROVE` / `REVISE` rulings on:

1. **Confirm Baseline Reconciliations `CONF-T03-01` (`15` locales `pt, ru, th` + `pt-BR -> pt`), `CONF-T03-02` (`deferred final TDS font selection; transitional offline Google Sans baseline + drop unused @fontsource/figtree`), and `CONF-T03-03` (`runtime.proto` integer `MediaUsage` `7..12` + deterministic legacy `ABI v1.0` boundary bridge).**
2. **Review and Decide All `15` `PROPOSED` ADRs (`13` upstream `DEC-CAND-*` IDs -> `14` decomposed ADRs + `1` newly surfaced `ADR-CAND-27`):**
   - [`ADR-CAND-04`](./12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md) (`DEC-CAND-04` — Canonical `JCS` File-Tree Merkle `.tpkg` Signing)
   - [`ADR-CAND-08`](./12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md) (`DEC-CAND-08` — `Uint128Pico` `10^-12 USD` Fixed-Point FinOps Kernel & Dual-Engine Storage)
   - [`ADR-CAND-09`](./12-ADR-REGISTER/ADR-CAND-09-MONOTONIC-ABAC-AND-ROUTING-EXPRESSION-ENGINE.md) (`DEC-CAND-09` — Compiled Typed Monotonic `ABAC` & Routing Predicate AST)
   - [`ADR-CAND-11`](./12-ADR-REGISTER/ADR-CAND-11-POLYGLOT-WASM-GUEST-SDK-AND-ABI.md) (`DEC-CAND-11` — Polyglot `Go/Rust/TS` `wazero` Sandbox, ABI `v1.1` & Legacy `MediaUsage` Bridge)
   - [`ADR-CAND-12`](./12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md) (`DEC-CAND-12` — PostgreSQL `16` `FORCE RLS`, Hardened `tanpopo_definer`, `3`-Role Separation & `SYSTEM` MFA Identity)
   - [`ADR-CAND-15`](./12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md) (`DEC-CAND-15` — First-Party Tanpopo Design System `TDS`, Transitional Astryx Adapter, Deferred Google Stitch Visuals & `tanpopo.ui.v1`)
   - [`ADR-CAND-16`](./12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md) (`DEC-CAND-16` — Dual-Engine Backup/Restore Verification & `GOFIPS140=v1.0.0` Build Profile)
   - [`ADR-CAND-21`](./12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md) (`DEC-CAND-21` — Immutable Secret-Free JCS Config Revisions & Non-Resurrecting Rollback)
   - [`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md) (`DEC-CAND-22` — Epoch-Fenced Hierarchical Budget Leases, Evidence-Gated Quarantine & Regional Envelopes)
   - [`ADR-CAND-23`](./12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md) (`DEC-CAND-23` — Capability-Gated Realtime Broker vs BiDi Proxy & Rolling Drain)
   - [`ADR-CAND-24`](./12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md) (`DEC-CAND-24` — `5D` Scoped `WORM` Legal-Hold Adapter & Matter-HPKE Custody)
   - [`ADR-CAND-25`](./12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md) (`DEC-CAND-25` — In-Boundary Chunked `AES-256-GCM` Staging & Pre-Egress Inspection)
   - [`ADR-CAND-26A`](./12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md) (`DEC-CAND-26` — Clean Cutover to Official LF `A2A v1.0.0` & Reversible RC9 Migration)
   - [`ADR-CAND-26B`](./12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md) (`DEC-CAND-26` — Pull/Courier Fleet Governance & Monotonic Replay Watermarks)
   - [`ADR-CAND-27`](./12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) (`NEW-TEEP-03` — Hardened Out-of-Band Tombstone Witness & Independent `WitnessTipAnchor`)
