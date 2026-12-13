# Tanpopo — TEEP-05 — Implementation Program Index

| Attribute | Value |
|---|---|
| Document | `00` (Stage 5 generated index; regenerate, never hand-edit) |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 5 (`PAND-73`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (accepted integration baseline) |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Purpose and authority

This index is the generated entry point to the complete 67-unit TEEP-05 implementation program (`TP-IMP-0048..TP-IMP-0114`, 8 waves `W0..W6` including `W5B`). It is a planning artifact generated deterministically from the 67 unit frontmatters: it authorizes no production implementation, closes no assurance obligation, and changes no release status. Companion documents: [01-BASELINE-EVOLUTION-AND-RECONCILIATION.md](./01-BASELINE-EVOLUTION-AND-RECONCILIATION.md), [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md), [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md), [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](./04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md), [05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md](./05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md), [06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md](./06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md).

## 2. Wave structure

| Wave | Title | Units | Features | Exit gate |
|---|---|---:|---:|---|
| `W0` | Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging | 11 | 7 | [`TP-IMP-0058`](./units/TP-IMP-0058.md) |
| `W1` | Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases | 16 | 55 | [`TP-IMP-0074`](./units/TP-IMP-0074.md) |
| `W2` | Pre-Egress Guardrails, Staged Files/Batch, Realtime/Media, HPKE Debugging & 5D Scoped WORM | 10 | 27 | [`TP-IMP-0084`](./units/TP-IMP-0084.md) |
| `W3` | Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX | 10 | 24 | [`TP-IMP-0094`](./units/TP-IMP-0094.md) |
| `W4` | Dual-Stack MCP (2025 + 2026-07-28), Official LF A2A v1.0.0, Prompts, Native Evals & Governed RAG | 7 | 23 | [`TP-IMP-0101`](./units/TP-IMP-0101.md) |
| `W5` | Revisions, GitOps/IaC, Solution Packs, What-If, Blast-Radius, Chaos, Sovereign Cells & Fleet | 6 | 17 | [`TP-IMP-0107`](./units/TP-IMP-0107.md) |
| `W5B` | First-Party Tanpopo Design System (TDS) Native Cutover & Astryx Removal (Post-Core Google Stitch Visual Lock) | 3 | 0 | [`TP-IMP-0110`](./units/TP-IMP-0110.md) |
| `W6` | End-to-End Enterprise Certification, >=4h Fuzz Soak, 3-OS/3-Browser Matrix & Pentest Readiness | 4 | 0 | [`TP-IMP-0114`](./units/TP-IMP-0114.md) |

Program totals: 67 units · 8 waves · 108 dependency edges total (107 in-program + 1 external RC9) · 10 cross-wave edges (exact TEEP-03 parity) · 41-unit critical path.

## 3. Unit inventory (adjacency = frontmatter `dependencies`)

| Unit | Wave | Owner | Size | Review tier | Dependencies | Features |
|---|---|---|---|---|---|---:|
| [`TP-IMP-0048`](./units/TP-IMP-0048.md) | `W0` | Platform & Release | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0046` | 0 |
| [`TP-IMP-0049`](./units/TP-IMP-0049.md) | `W0` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0048` | 0 |
| [`TP-IMP-0050`](./units/TP-IMP-0050.md) | `W0` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0049` | 0 |
| [`TP-IMP-0051`](./units/TP-IMP-0051.md) | `W0` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0050` | 0 |
| [`TP-IMP-0052`](./units/TP-IMP-0052.md) | `W0` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0050`, `TP-IMP-0051` | 1 |
| [`TP-IMP-0053`](./units/TP-IMP-0053.md) | `W0` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0051`, `TP-IMP-0052` | 1 |
| [`TP-IMP-0054`](./units/TP-IMP-0054.md) | `W0` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0049`, `TP-IMP-0051`, `TP-IMP-0053` | 1 |
| [`TP-IMP-0055`](./units/TP-IMP-0055.md) | `W0` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0048` | 0 |
| [`TP-IMP-0056`](./units/TP-IMP-0056.md) | `W0` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0055` | 3 |
| [`TP-IMP-0057`](./units/TP-IMP-0057.md) | `W0` | Platform & Release | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0056` | 1 |
| [`TP-IMP-0058`](./units/TP-IMP-0058.md) | `W0` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0054`, `TP-IMP-0057` | 0 |
| [`TP-IMP-0059`](./units/TP-IMP-0059.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0058` | 4 |
| [`TP-IMP-0060`](./units/TP-IMP-0060.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0059` | 4 |
| [`TP-IMP-0061`](./units/TP-IMP-0061.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0060` | 4 |
| [`TP-IMP-0062`](./units/TP-IMP-0062.md) | `W1` | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0061` | 4 |
| [`TP-IMP-0063`](./units/TP-IMP-0063.md) | `W1` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0062` | 3 |
| [`TP-IMP-0064`](./units/TP-IMP-0064.md) | `W1` | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0063` | 4 |
| [`TP-IMP-0065`](./units/TP-IMP-0065.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0060`, `TP-IMP-0061`, `TP-IMP-0063` | 4 |
| [`TP-IMP-0066`](./units/TP-IMP-0066.md) | `W1` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0065` | 3 |
| [`TP-IMP-0067`](./units/TP-IMP-0067.md) | `W1` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0065` | 2 |
| [`TP-IMP-0068`](./units/TP-IMP-0068.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0060`, `TP-IMP-0064`, `TP-IMP-0065` | 4 |
| [`TP-IMP-0069`](./units/TP-IMP-0069.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0068` | 4 |
| [`TP-IMP-0070`](./units/TP-IMP-0070.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0069` | 5 |
| [`TP-IMP-0071`](./units/TP-IMP-0071.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0063`, `TP-IMP-0070` | 3 |
| [`TP-IMP-0072`](./units/TP-IMP-0072.md) | `W1` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0071` | 4 |
| [`TP-IMP-0073`](./units/TP-IMP-0073.md) | `W1` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0065`, `TP-IMP-0068`, `TP-IMP-0071` | 3 |
| [`TP-IMP-0074`](./units/TP-IMP-0074.md) | `W1` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0066`, `TP-IMP-0067`, `TP-IMP-0072`, `TP-IMP-0073` | 0 |
| [`TP-IMP-0075`](./units/TP-IMP-0075.md) | `W2` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074` | 4 |
| [`TP-IMP-0076`](./units/TP-IMP-0076.md) | `W2` | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0075` | 3 |
| [`TP-IMP-0077`](./units/TP-IMP-0077.md) | `W2` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074` | 5 |
| [`TP-IMP-0078`](./units/TP-IMP-0078.md) | `W2` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0076`, `TP-IMP-0077` | 3 |
| [`TP-IMP-0079`](./units/TP-IMP-0079.md) | `W2` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0078` | 3 |
| [`TP-IMP-0080`](./units/TP-IMP-0080.md) | `W2` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0079` | 4 |
| [`TP-IMP-0081`](./units/TP-IMP-0081.md) | `W2` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0077`, `TP-IMP-0078` | 2 |
| [`TP-IMP-0082`](./units/TP-IMP-0082.md) | `W2` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0077`, `TP-IMP-0081` | 1 |
| [`TP-IMP-0083`](./units/TP-IMP-0083.md) | `W2` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0081` | 2 |
| [`TP-IMP-0084`](./units/TP-IMP-0084.md) | `W2` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0080`, `TP-IMP-0082`, `TP-IMP-0083` | 0 |
| [`TP-IMP-0085`](./units/TP-IMP-0085.md) | `W3` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074` | 2 |
| [`TP-IMP-0086`](./units/TP-IMP-0086.md) | `W3` | Software Engineer | `L` | `STANDARD_REVIEW` | `TP-IMP-0085` | 2 |
| [`TP-IMP-0087`](./units/TP-IMP-0087.md) | `W3` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0085` | 1 |
| [`TP-IMP-0088`](./units/TP-IMP-0088.md) | `W3` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0085`, `TP-IMP-0087` | 3 |
| [`TP-IMP-0089`](./units/TP-IMP-0089.md) | `W3` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0088` | 3 |
| [`TP-IMP-0090`](./units/TP-IMP-0090.md) | `W3` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074`, `TP-IMP-0087` | 3 |
| [`TP-IMP-0091`](./units/TP-IMP-0091.md) | `W3` | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0090` | 4 |
| [`TP-IMP-0092`](./units/TP-IMP-0092.md) | `W3` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0074`, `TP-IMP-0087`, `TP-IMP-0088`, `TP-IMP-0090` | 4 |
| [`TP-IMP-0093`](./units/TP-IMP-0093.md) | `W3` | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0089`, `TP-IMP-0092` | 2 |
| [`TP-IMP-0094`](./units/TP-IMP-0094.md) | `W3` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0086`, `TP-IMP-0091`, `TP-IMP-0093` | 0 |
| [`TP-IMP-0095`](./units/TP-IMP-0095.md) | `W4` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0084`, `TP-IMP-0094` | 4 |
| [`TP-IMP-0096`](./units/TP-IMP-0096.md) | `W4` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0095` | 4 |
| [`TP-IMP-0097`](./units/TP-IMP-0097.md) | `W4` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0095` | 5 |
| [`TP-IMP-0098`](./units/TP-IMP-0098.md) | `W4` | Software Engineer | `M` | `STANDARD_REVIEW` | `TP-IMP-0084`, `TP-IMP-0094` | 3 |
| [`TP-IMP-0099`](./units/TP-IMP-0099.md) | `W4` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0098` | 4 |
| [`TP-IMP-0100`](./units/TP-IMP-0100.md) | `W4` | Software Engineer | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0096`, `TP-IMP-0098` | 3 |
| [`TP-IMP-0101`](./units/TP-IMP-0101.md) | `W4` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0096`, `TP-IMP-0097`, `TP-IMP-0099`, `TP-IMP-0100` | 0 |
| [`TP-IMP-0102`](./units/TP-IMP-0102.md) | `W5` | Platform & Release | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0084`, `TP-IMP-0101` | 2 |
| [`TP-IMP-0103`](./units/TP-IMP-0103.md) | `W5` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0094`, `TP-IMP-0101` | 4 |
| [`TP-IMP-0104`](./units/TP-IMP-0104.md) | `W5` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0102`, `TP-IMP-0103` | 4 |
| [`TP-IMP-0105`](./units/TP-IMP-0105.md) | `W5` | Platform & Release | `L` | `STANDARD_REVIEW` | `TP-IMP-0104` | 2 |
| [`TP-IMP-0106`](./units/TP-IMP-0106.md) | `W5` | Software Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0104` | 5 |
| [`TP-IMP-0107`](./units/TP-IMP-0107.md) | `W5` | QA & Debugger | `M` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0105`, `TP-IMP-0106` | 0 |
| [`TP-IMP-0108`](./units/TP-IMP-0108.md) | `W5B` | Frontend Engineer | `S` | `MANDATORY_FOUNDER_GATE` | `TP-IMP-0107` | 0 |
| [`TP-IMP-0109`](./units/TP-IMP-0109.md) | `W5B` | Frontend Engineer | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0108` | 0 |
| [`TP-IMP-0110`](./units/TP-IMP-0110.md) | `W5B` | QA & Debugger | `M` | `MANDATORY_FOUNDER_GATE` | `TP-IMP-0109` | 0 |
| [`TP-IMP-0111`](./units/TP-IMP-0111.md) | `W6` | QA & Debugger | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0110` | 0 |
| [`TP-IMP-0112`](./units/TP-IMP-0112.md) | `W6` | QA & Debugger | `L` | `REQUIRES_STRONG_REVIEW` | `TP-IMP-0110` | 0 |
| [`TP-IMP-0113`](./units/TP-IMP-0113.md) | `W6` | Platform & Release | `M` | `STANDARD_REVIEW` | `TP-IMP-0111`, `TP-IMP-0112` | 0 |
| [`TP-IMP-0114`](./units/TP-IMP-0114.md) | `W6` | Platform & Release | `S` | `MANDATORY_FOUNDER_GATE` | `TP-IMP-0113` | 0 |

## 4. Machine-readable registers (generated)

- [data/work-units-registry.json](./data/work-units-registry.json) · [data/work-units-registry.csv](./data/work-units-registry.csv) — full frontmatter inventory per unit.
- [data/wave-dependency-dag.json](./data/wave-dependency-dag.json) · [data/wave-dependency-dag.csv](./data/wave-dependency-dag.csv) — waves, 107 in-program edges (+1 external RC9 = 108 total), 10 cross-wave edges.
- [data/bidirectional-traceability.json](./data/bidirectional-traceability.json) · [data/bidirectional-traceability.csv](./data/bidirectional-traceability.csv) — per-class ID -> owning-units maps.
- [data/assurance-obligation-closure-plan.json](./data/assurance-obligation-closure-plan.json) · [data/assurance-obligation-closure-plan.csv](./data/assurance-obligation-closure-plan.csv) — obligation plan rows at preserved status (0 closures).
- [data/validation-summary.json](./data/validation-summary.json) — recorded Stage 5 freeze verification outcome.

## 5. Verification entry points

```bash
PYTHONDONTWRITEBYTECODE=1 python3 docs/planning/teep-05/validation/validate_teep05.py
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest docs/planning/teep-05/validation/test_validate_teep05.py
```

The validator is wired into CI Stage 2 only (full history checkout); see [06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md](./06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md) §3. Independent Stage 6/7 reviews target the exact pushed SHA recorded in [data/validation-summary.json](./data/validation-summary.json).

## 6. Reservations

- Planning is not verification: `0/61` CTV and `0/480` AC runtime-verified at this index's freeze; every obligation keeps its preserved status; the archived `RR-T04-REV-01` record is preserved untouched and owned by no unit.
- `visual_identity_locked: false` holds program-wide; the sole lock path is the future Founder-gated `TP-IMP-0108` record. `GATE-REL-07` remains `BLOCKED`; this program creates no tag, release, or merge.
- Frozen corpora untouched: `docs/teep/01..04/` (140 files) and RC9 `docs/planning/units/` (47 files) are byte-identical to the accepted baseline.
