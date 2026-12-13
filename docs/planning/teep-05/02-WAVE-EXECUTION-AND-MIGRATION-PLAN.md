# Tanpopo — TEEP-05 — Wave Execution & Migration Plan

| Attribute | Value |
|---|---|
| Document | `02` |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 2 (`PAND-70`) |
| Author (Stage 2) | Software Engineer (`4e5d6e08-6e28-4c49-b17a-c10a8b58fb96`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (`HEAD == origin/main == origin/develop` at Stage 1 verification) |
| Blueprint | `TEEP-05-STAGE-1-ARCHITECTURE-BLUEPRINT-V2` (Product Architect Stage 1 package on `PAND-69`) |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Wave architecture (8 waves, 67 units, 108 edges)

Companions: [01-BASELINE-EVOLUTION-AND-RECONCILIATION.md](./01-BASELINE-EVOLUTION-AND-RECONCILIATION.md) for placement law and [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) for the DAG proof. Stage column: `S2` specs exist in this commit; `S3/S4/S5` specs are authored by later serialized stages and are shown here so wave sequencing is complete.

```mermaid
flowchart LR
  RC9["RC9 Frozen Baseline<br/>TP-IMP-0001..0046 DONE<br/>0047 Archived"] --> W0
  W0["Wave W0: Foundation<br/>TP-IMP-0048..0058 (11 units, 7 FEAT)<br/>Exit: TP-IMP-0058"] --> W1
  W1["Wave W1: Core Gateway & FinOps<br/>TP-IMP-0059..0074 (16 units, 55 FEAT)<br/>Exit: TP-IMP-0074"]
  W1 --> W2["Wave W2: Security, Privacy & Async<br/>TP-IMP-0075..0084 (10 units, 27 FEAT)<br/>Exit: TP-IMP-0084"]
  W1 --> W3["Wave W3: Extensions, Marketplace & DX<br/>TP-IMP-0085..0094 (10 units, 24 FEAT)<br/>Exit: TP-IMP-0094"]
  W2 --> W4["Wave W4: MCP, A2A, Prompts & RAG<br/>TP-IMP-0095..0101 (7 units, 23 FEAT)<br/>Exit: TP-IMP-0101"]
  W3 --> W4
  W2 --> W5["Wave W5: GitOps, Chaos & Fleet<br/>TP-IMP-0102..0107 (6 units, 17 FEAT)<br/>Exit: TP-IMP-0107"]
  W3 --> W5
  W4 --> W5
  W5 --> W5B["Wave W5B: First-Party TDS Cutover<br/>TP-IMP-0108..0110 (3 units, 0 FEAT)<br/>Founder Stitch Lock -> Astryx Purge"]
  W5B --> W6["Wave W6: Enterprise GA Certification<br/>TP-IMP-0111..0114 (4 units, 0 FEAT)<br/>GATE-REL-07 BLOCKED"]
```

| Wave | Units | Features | Depends on | Exit gate |
|---|---:|---:|---|---|
| `W0` | 11 (`TP-IMP-0048..TP-IMP-0058`) | 7 | RC9 | `TP-IMP-0058` |
| `W1` | 16 (`TP-IMP-0059..TP-IMP-0074`) | 55 | `W0` | `TP-IMP-0074` |
| `W2` | 10 (`TP-IMP-0075..TP-IMP-0084`) | 27 | `W1` | `TP-IMP-0084` |
| `W3` | 10 (`TP-IMP-0085..TP-IMP-0094`) | 24 | `W1` | `TP-IMP-0094` |
| `W4` | 7 (`TP-IMP-0095..TP-IMP-0101`) | 23 | `W2`, `W3` | `TP-IMP-0101` |
| `W5` | 6 (`TP-IMP-0102..TP-IMP-0107`) | 17 | `W2`, `W3`, `W4` | `TP-IMP-0107` |
| `W5B` | 3 (`TP-IMP-0108..TP-IMP-0110`) | 0 | `W5` | `TP-IMP-0110` |
| `W6` | 4 (`TP-IMP-0111..TP-IMP-0114`) | 0 | `W5B` | `TP-IMP-0114` |

Sequencing law: every dependency ID is strictly smaller than its dependent (monotonic), the graph is acyclic, and cross-wave edges are exactly the 10 ratified TEEP-03 edges. Waves `W2` and `W3` run as parallel siblings after the `TP-IMP-0074` W1 exit gate; no `W2 -> W3` edge exists.

## 2. Wave unit inventories

### Wave `W0` — Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging

Depends on wave(s): RC9 frozen baseline (`TP-IMP-0046`). Exit gate: `TP-IMP-0058`. Features: 7. Units: 11.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| `TP-IMP-0048` | Platform & Release | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0046` | 0 | 0 | S5 |
| [`TP-IMP-0049`](./units/TP-IMP-0049.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0048` | 0 | 0 | S2 |
| [`TP-IMP-0050`](./units/TP-IMP-0050.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0049` | 0 | 0 | S2 |
| [`TP-IMP-0051`](./units/TP-IMP-0051.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0050` | 0 | 0 | S2 |
| [`TP-IMP-0052`](./units/TP-IMP-0052.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0050`, `TP-IMP-0051` | 1 | 3 | S2 |
| [`TP-IMP-0053`](./units/TP-IMP-0053.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0051`, `TP-IMP-0052` | 1 | 3 | S2 |
| [`TP-IMP-0054`](./units/TP-IMP-0054.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0049`, `TP-IMP-0051`, `TP-IMP-0053` | 1 | 3 | S2 |
| `TP-IMP-0055` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0048` | 0 | 0 | S3 |
| [`TP-IMP-0056`](./units/TP-IMP-0056.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0055` | 3 | 10 | S2 |
| `TP-IMP-0057` | Platform & Release | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0056` | 1 | 3 | S5 |
| `TP-IMP-0058` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0054`, `TP-IMP-0057` | 0 | 0 | S4 |

### Wave `W1` — Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases

Depends on wave(s): `W0`. Exit gate: `TP-IMP-0074`. Features: 55. Units: 16.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| [`TP-IMP-0059`](./units/TP-IMP-0059.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0058` | 4 | 12 | S2 |
| [`TP-IMP-0060`](./units/TP-IMP-0060.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0059` | 4 | 12 | S2 |
| [`TP-IMP-0061`](./units/TP-IMP-0061.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0060` | 4 | 12 | S2 |
| [`TP-IMP-0062`](./units/TP-IMP-0062.md) | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0061` | 4 | 12 | S2 |
| [`TP-IMP-0063`](./units/TP-IMP-0063.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0062` | 3 | 9 | S2 |
| [`TP-IMP-0064`](./units/TP-IMP-0064.md) | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0063` | 4 | 12 | S2 |
| [`TP-IMP-0065`](./units/TP-IMP-0065.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0060`, `TP-IMP-0061`, `TP-IMP-0063` | 4 | 13 | S2 |
| [`TP-IMP-0066`](./units/TP-IMP-0066.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0065` | 3 | 9 | S2 |
| [`TP-IMP-0067`](./units/TP-IMP-0067.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0065` | 2 | 7 | S2 |
| [`TP-IMP-0068`](./units/TP-IMP-0068.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0060`, `TP-IMP-0064`, `TP-IMP-0065` | 4 | 13 | S2 |
| [`TP-IMP-0069`](./units/TP-IMP-0069.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0068` | 4 | 13 | S2 |
| [`TP-IMP-0070`](./units/TP-IMP-0070.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0069` | 5 | 16 | S2 |
| [`TP-IMP-0071`](./units/TP-IMP-0071.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0063`, `TP-IMP-0070` | 3 | 10 | S2 |
| [`TP-IMP-0072`](./units/TP-IMP-0072.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0071` | 4 | 13 | S2 |
| [`TP-IMP-0073`](./units/TP-IMP-0073.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0065`, `TP-IMP-0068`, `TP-IMP-0071` | 3 | 9 | S2 |
| `TP-IMP-0074` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0066`, `TP-IMP-0067`, `TP-IMP-0072`, `TP-IMP-0073` | 0 | 0 | S4 |

### Wave `W2` — Pre-Egress Guardrails, Staged Files/Batch, Realtime/Media, HPKE Debugging & 5D Scoped WORM

Depends on wave(s): `W1`. Exit gate: `TP-IMP-0084`. Features: 27. Units: 10.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| [`TP-IMP-0075`](./units/TP-IMP-0075.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074` | 4 | 12 | S2 |
| [`TP-IMP-0076`](./units/TP-IMP-0076.md) | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0075` | 3 | 9 | S2 |
| [`TP-IMP-0077`](./units/TP-IMP-0077.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074` | 5 | 16 | S2 |
| [`TP-IMP-0078`](./units/TP-IMP-0078.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0076`, `TP-IMP-0077` | 3 | 9 | S2 |
| [`TP-IMP-0079`](./units/TP-IMP-0079.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0078` | 3 | 9 | S2 |
| [`TP-IMP-0080`](./units/TP-IMP-0080.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0079` | 4 | 13 | S2 |
| [`TP-IMP-0081`](./units/TP-IMP-0081.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0077`, `TP-IMP-0078` | 2 | 10 | S2 |
| [`TP-IMP-0082`](./units/TP-IMP-0082.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0077`, `TP-IMP-0081` | 1 | 4 | S2 |
| [`TP-IMP-0083`](./units/TP-IMP-0083.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0081` | 2 | 10 | S2 |
| `TP-IMP-0084` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0080`, `TP-IMP-0082`, `TP-IMP-0083` | 0 | 0 | S4 |

### Wave `W3` — Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX

Depends on wave(s): `W1`. Exit gate: `TP-IMP-0094`. Features: 24. Units: 10.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| [`TP-IMP-0085`](./units/TP-IMP-0085.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074` | 2 | 7 | S2 |
| [`TP-IMP-0086`](./units/TP-IMP-0086.md) | Software Engineer | `L` | `STANDARD_REVIEW` | `TP-IMP-0085` | 2 | 6 | S2 |
| `TP-IMP-0087` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0085` | 1 | 3 | S3 |
| [`TP-IMP-0088`](./units/TP-IMP-0088.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0085`, `TP-IMP-0087` | 3 | 9 | S2 |
| [`TP-IMP-0089`](./units/TP-IMP-0089.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0088` | 3 | 9 | S2 |
| [`TP-IMP-0090`](./units/TP-IMP-0090.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074`, `TP-IMP-0087` | 3 | 9 | S2 |
| [`TP-IMP-0091`](./units/TP-IMP-0091.md) | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0090` | 4 | 12 | S2 |
| `TP-IMP-0092` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074`, `TP-IMP-0087`, `TP-IMP-0088`, `TP-IMP-0090` | 4 | 12 | S3 |
| [`TP-IMP-0093`](./units/TP-IMP-0093.md) | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0089`, `TP-IMP-0092` | 2 | 6 | S2 |
| `TP-IMP-0094` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0086`, `TP-IMP-0091`, `TP-IMP-0093` | 0 | 0 | S4 |

### Wave `W4` — Dual-Stack MCP (2025 + 2026-07-28), Official LF A2A v1.0.0, Prompts, Native Evals & Governed RAG

Depends on wave(s): `W2`, `W3`. Exit gate: `TP-IMP-0101`. Features: 23. Units: 7.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| [`TP-IMP-0095`](./units/TP-IMP-0095.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0084`, `TP-IMP-0094` | 4 | 12 | S2 |
| [`TP-IMP-0096`](./units/TP-IMP-0096.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0095` | 4 | 12 | S2 |
| [`TP-IMP-0097`](./units/TP-IMP-0097.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0095` | 5 | 15 | S2 |
| [`TP-IMP-0098`](./units/TP-IMP-0098.md) | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0084`, `TP-IMP-0094` | 3 | 9 | S2 |
| [`TP-IMP-0099`](./units/TP-IMP-0099.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0098` | 4 | 12 | S2 |
| [`TP-IMP-0100`](./units/TP-IMP-0100.md) | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0096`, `TP-IMP-0098` | 3 | 9 | S2 |
| `TP-IMP-0101` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0096`, `TP-IMP-0097`, `TP-IMP-0099`, `TP-IMP-0100` | 0 | 0 | S4 |

### Wave `W5` — Revisions, GitOps/IaC, Solution Packs, What-If, Blast-Radius, Chaos, Sovereign Cells & Fleet

Depends on wave(s): `W2`, `W3`, `W4`. Exit gate: `TP-IMP-0107`. Features: 17. Units: 6.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| `TP-IMP-0102` | Platform & Release | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0084`, `TP-IMP-0101` | 2 | 7 | S5 |
| [`TP-IMP-0103`](./units/TP-IMP-0103.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0094`, `TP-IMP-0101` | 4 | 12 | S2 |
| [`TP-IMP-0104`](./units/TP-IMP-0104.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0102`, `TP-IMP-0103` | 4 | 12 | S2 |
| `TP-IMP-0105` | Platform & Release | `L` | `STANDARD_REVIEW` | `TP-IMP-0104` | 2 | 6 | S5 |
| [`TP-IMP-0106`](./units/TP-IMP-0106.md) | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0104` | 5 | 15 | S2 |
| `TP-IMP-0107` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0105`, `TP-IMP-0106` | 0 | 0 | S4 |

### Wave `W5B` — First-Party Tanpopo Design System (TDS) Native Cutover & Astryx Removal (Post-Core Google Stitch Visual Lock)

Depends on wave(s): `W5`. Exit gate: `TP-IMP-0110`. Features: 0. Units: 3.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| `TP-IMP-0108` | Frontend Engineer | `S` | `MANDATORY_FOUNDER_GATE` | `TP-IMP-0107` | 0 | 0 | S3 |
| `TP-IMP-0109` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0108` | 0 | 0 | S3 |
| `TP-IMP-0110` | QA & Debugger | `M` | `MANDATORY_FOUNDER_GATE` | `TP-IMP-0109` | 0 | 0 | S4 |

### Wave `W6` — End-to-End Enterprise Certification, >=4h Fuzz Soak, 3-OS/3-Browser Matrix & Pentest Readiness

Depends on wave(s): `W5B`. Exit gate: `TP-IMP-0114`. Features: 0. Units: 4.

| Unit | Owner | Size | Review tier | Dependencies | FEAT | AC | Stage |
|---|---|---|---|---|---:|---:|---:|
| `TP-IMP-0111` | QA & Debugger | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0110` | 0 | 0 | S4 |
| `TP-IMP-0112` | QA & Debugger | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0110` | 0 | 0 | S4 |
| `TP-IMP-0113` | Platform & Release | `M` | `STANDARD_REVIEW` | `TP-IMP-0111`, `TP-IMP-0112` | 0 | 0 | S5 |
| `TP-IMP-0114` | Platform & Release | `S` | `MANDATORY_FOUNDER_GATE` | `TP-IMP-0113` | 0 | 0 | S5 |

## 3. Dual-engine migration plan (DOC-09 §4 Steps 1–8)

Frozen sequence: [09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md](../../teep/04-specifications/09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md) §4 — `SQLite 0028..0035` / `PostgreSQL 0008..0015`, with the 7-level lock ordering (vault KEK -> extension installations -> organizations -> projects -> budget ledgers -> audit chain heads -> terminal witness leaf lock). TEEP-05 splits execution without renumbering:

| DOC-09 step | SQLite / PG | Executing unit | Content |
|---|---|---|---|
| Step 1 | `0028` / `0008` | `TP-IMP-0050` | `schema_roles_definer_and_hot_indexes`: `SCHEMA tanpopo`, 5 roles, 16 definers, in-DB Ed25519, hot indexes (`-- tanpopo:no-tx` for `CREATE INDEX CONCURRENTLY`) |
| Step 2 | `0029` / `0009` | `TP-IMP-0050` | `system_operator_lineage_and_iam`: SYSTEM/OPERATOR decoupling, enterprises/org-units/sessions/MFA/federation tables |
| Step 3 | `0030` / `0010` | `TP-IMP-0050` | `vault_kek_privacy_worm_and_witness`: witness digests, KEK registry, privacy salts, HPKE capsules, legal-hold, witness chain |
| Step 4 | `0031` / `0011` | `TP-IMP-0051` | `rate_cards_v3_and_uint128_finops`: `*_picos` expansion, rate-card/lease/escrow/seal tables (expand-only) |
| Step 5 | `0032` / `0012` | `TP-IMP-0051` | `files_batch_realtime_media_threads_rag`: staged files, batch, realtime, media, conversations, RAG bindings |
| Step 6 | `0033` / `0013` | `TP-IMP-0051` | `mcp_dual_stack_lf_a2a_prompts_evals`: reversible `a2a_tasks` widening, MCP/A2A/prompt/eval tables |
| Step 7 | `0034` / `0014` | `TP-IMP-0051` | `extensions_ui_audit_seals_notifications`: `audit_chain_heads`, partition seals, extension UI, notifications |
| Step 8 | `0035` / `0015` | `TP-IMP-0051` | `revisions_cells_chaos_advisories_fleet`: `STOPPED_TOMBSTONED`, revisions, cells, chaos, advisories, fleet |
| W4 contraction | `0036` / `0016` | `TP-IMP-0097` | Reversible A2A LF v1.0.0 state contraction after widened-state soak |

Rules for every migration unit:

- **Expand before contract.** Steps 4–8 only add/widen; nothing is dropped or narrowed until `TP-IMP-0097`. RC9 `SCHEMA public` objects migrate idempotently; `witness_org_digest`/`witness_project_digest` are backfilled at every RC9 insert caller.
- **Runner directive.** Both engines support `-- tanpopo:no-tx` (SQLite `PRAGMA foreign_keys=OFF` rebuilds with `foreign_key_check`; PG concurrent indexes). Default transactional mode stays for all other migrations.
- **Parity is gated live.** `--db-parity` activates in `TP-IMP-0051` only after all 129 expand-only tables and the 5-role FORCE RLS model exist on both engines; partition management ships as `internal/storage/postgres/partition_manager.go`.
- **Rollback.** Reverse step order, never resurrecting tombstones; A2A contraction rollback restores the widened state and re-runs parity (see unit §8).

## 4. Staged CI gate activation (zero red commits `0048`..`W5B`)

| Gate | Activates in | Green condition from activation onward |
|---|---|---|
| `--finops-no-float` | `TP-IMP-0048` (Stage 5 spec) | No float/decimal money paths in any new code |
| `--openapi-router-parity` | `TP-IMP-0048`, progressive per wave | OpenAPI == router on every commit; contracts promote wave-by-wave, never big-bang |
| `--db-parity` | `TP-IMP-0051` | SQLite/PostgreSQL schema parity after Steps 1–8 |
| `--tds-boundaries` | `TP-IMP-0055` (Stage 3 spec), before `TP-IMP-0056` | Zero new raw `@astryxdesign/*` imports outside `adapters/astryx/` quarantine |
| `validate_teep05.py` (TEEP-05 program gate) | Wired in Stage 5, CI Stage 2 only (`fetch-depth: 0`, `PYTHONDONTWRITEBYTECODE=1`) | 67-unit DAG/traceability/boundary invariants (Stage 4 authors the validator) |

Supporting `TP-IMP-0048` fixes land in the same commit: `packageTier()` registration for all net-new `internal/*` packages, `generate-api-policy.mjs` Bearer-only SCIM exemption, additive `runtime.proto v1.1` + `schemas/` promotion, and `RR-T04-SC-01..03` devDependency patching (`RR-T04-SC-02` permanently purged in `TP-IMP-0109` if the Astryx CLI pin blocks it).

## 5. Entry, exit, and parallelism rules

- **Wave entry:** previous wave exit-gate unit green (`W0` entry is the frozen RC9 baseline via `TP-IMP-0048 -> TP-IMP-0046`). A unit starts only when every frontmatter dependency is done; wave membership alone never unlocks work.
- **Wave exit:** the exit-gate unit (`0058`, `0074`, `0084`, `0094`, `0101`, `0107`, `0110`, `0114`) re-verifies the wave end-to-end (negative suites, chaos/scale harnesses, parity). Feature units do not self-certify their wave.
- **Parallelism:** `W2` and `W3` proceed in parallel after `TP-IMP-0074`. Within a wave, units with disjoint dependency subtrees may run concurrently under separate writer grants; on the shared `develop` checkout writers serialize (DEC-099 single-writer law).
- **W5B is not a normal wave:** `TP-IMP-0108` is a `MANDATORY_FOUNDER_GATE` (Google Stitch visual lock). Until it fires, `visual_identity_locked: false` and no unit may prescribe final palette/typography. `TP-IMP-0110` is likewise Founder-gated exit.
- **W6 certifies, never implements:** `TP-IMP-0111` re-runs all `61/61` CTV and `480/480` AC live; `TP-IMP-0112` runs fuzz soak/pentest readiness; `TP-IMP-0114` assembles the GA dossier with `GATE-REL-07` still `BLOCKED` pending human signing ceremony.

## 6. Compatibility and rollback principles

- Wire compatibility: additive-only proto/OpenAPI promotion (`runtime.proto v1.1`, targets promoted per wave); breaking dialect changes travel as new endpoints (`/native/{dialect}/*`, dual-stack MCP), never as silent mutation.
- Data compatibility: expand/contract with N−1 support (DOC-09 §4); reversible A2A migration; non-resurrecting rollback (`TP-IMP-0104`); GitOps drift detection instead of overwrite (`gitops_out_of_band_drift`).
- Console compatibility: TDS facade isolates Astryx (`adapters/astryx/`) so the `W5B` native cutover swaps one adapter directory; frozen v1 token schema stays valid until the additive v2-locked schema lands in `TP-IMP-0108`.
- Every unit rollback is a single-commit revert on `develop` (plus reverse migrations where owned); no unit may require editing a frozen `docs/teep/01..04/` file to roll back.

