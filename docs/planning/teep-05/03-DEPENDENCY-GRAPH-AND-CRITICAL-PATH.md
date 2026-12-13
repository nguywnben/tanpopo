# Tanpopo — TEEP-05 — Dependency Graph & Critical Path

| Attribute | Value |
|---|---|
| Document | `03` |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 2 (`PAND-70`) |
| Author (Stage 2) | Software Engineer (`4e5d6e08-6e28-4c49-b17a-c10a8b58fb96`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (`HEAD == origin/main == origin/develop` at Stage 1 verification) |
| Blueprint | `TEEP-05-STAGE-1-ARCHITECTURE-BLUEPRINT-V2` (Product Architect Stage 1 package on `PAND-69`) |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Graph rules

- **Monotonic:** every dependency ID is strictly smaller than its dependent (`dep < unit`). No forward or same-unit edges exist.
- **Acyclic:** topological order is numeric unit order; strongly-connected components are singletons (verified by DP below and re-verified by the Stage 4 validator).
- **Anchored:** the only edge leaving the program is `TP-IMP-0048 -> TP-IMP-0046` (frozen RC9 `DONE` baseline). `TP-IMP-0047` (`READY_FOR_GATE_REL_07`) is archived history and is never a dependency.
- **Sized:** 108 edges total; ≤5 features and ≤16 AC per unit (heavy-unit ceiling). `owner_role == stage_author` on every unit, so graph ownership and spec authorship never diverge.

## 2. Cross-wave edges: exact 10/10 TEEP-03 parity

Source of truth: [milestone-dependency-architecture.json](../../teep/03-architecture/data/milestone-dependency-architecture.json) `waves[].depends_on`. Deriving cross-wave edges from the 67 frontmatter dependency lists yields exactly:

| # | Edge | Witness unit dependency (example) |
|---|---|---|
| 1 | `W0->W1` | `TP-IMP-0059 -> TP-IMP-0058` |
| 2 | `W1->W2` | `TP-IMP-0075 -> TP-IMP-0074` |
| 3 | `W1->W3` | `TP-IMP-0085 -> TP-IMP-0074` |
| 4 | `W2->W4` | `TP-IMP-0095 -> TP-IMP-0084` |
| 5 | `W2->W5` | `TP-IMP-0102 -> TP-IMP-0084` |
| 6 | `W3->W4` | `TP-IMP-0095 -> TP-IMP-0094` |
| 7 | `W3->W5` | `TP-IMP-0103 -> TP-IMP-0094` |
| 8 | `W4->W5` | `TP-IMP-0102 -> TP-IMP-0101` |
| 9 | `W5->W5B` | `TP-IMP-0108 -> TP-IMP-0107` |
| 10 | `W5B->W6` | `TP-IMP-0111 -> TP-IMP-0110` |

No other cross-wave edges exist — in particular there is no `W2 -> W3` edge: `W2` and `W3` are parallel siblings both unlocked by the W1 exit gate `TP-IMP-0074`, and both feed `W4` and (`W3` directly, `W2` directly) `W5`. Wave inventories and exit gates are in [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) §2/§5.

## 3. Full adjacency list (67 units)

`S2` rows link to specs in this commit. `S3/S4/S5` rows are program-complete here; their specs are authored by later serialized stages, and Stage 5 generation must reproduce this table from their frontmatter byte-for-byte (IDs only).

| Unit | Wave | Owner | Dependencies | Downstream | Spec stage |
|---|---|---|---|---|---|
| `TP-IMP-0048` | `W0` | Platform & Release | `TP-IMP-0046` | `TP-IMP-0049`, `TP-IMP-0055` | S5 |
| [`TP-IMP-0049`](./units/TP-IMP-0049.md) | `W0` | Software Engineer | `TP-IMP-0048` | `TP-IMP-0050`, `TP-IMP-0054` | S2 |
| [`TP-IMP-0050`](./units/TP-IMP-0050.md) | `W0` | Software Engineer | `TP-IMP-0049` | `TP-IMP-0051`, `TP-IMP-0052` | S2 |
| [`TP-IMP-0051`](./units/TP-IMP-0051.md) | `W0` | Software Engineer | `TP-IMP-0050` | `TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0054` | S2 |
| [`TP-IMP-0052`](./units/TP-IMP-0052.md) | `W0` | Software Engineer | `TP-IMP-0050`, `TP-IMP-0051` | `TP-IMP-0053`, `TP-IMP-0056` | S2 |
| [`TP-IMP-0053`](./units/TP-IMP-0053.md) | `W0` | Software Engineer | `TP-IMP-0051`, `TP-IMP-0052` | `TP-IMP-0054`, `TP-IMP-0056` | S2 |
| [`TP-IMP-0054`](./units/TP-IMP-0054.md) | `W0` | Software Engineer | `TP-IMP-0049`, `TP-IMP-0051`, `TP-IMP-0053` | `TP-IMP-0058` | S2 |
| `TP-IMP-0055` | `W0` | Frontend Engineer | `TP-IMP-0048` | `TP-IMP-0056` | S3 |
| [`TP-IMP-0056`](./units/TP-IMP-0056.md) | `W0` | Software Engineer | `TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0055` | `TP-IMP-0057` | S2 |
| `TP-IMP-0057` | `W0` | Platform & Release | `TP-IMP-0056` | `TP-IMP-0058` | S5 |
| `TP-IMP-0058` | `W0` | QA & Debugger | `TP-IMP-0054`, `TP-IMP-0057` | `TP-IMP-0059` | S4 |
| [`TP-IMP-0059`](./units/TP-IMP-0059.md) | `W1` | Software Engineer | `TP-IMP-0058` | `TP-IMP-0060` | S2 |
| [`TP-IMP-0060`](./units/TP-IMP-0060.md) | `W1` | Software Engineer | `TP-IMP-0059` | `TP-IMP-0061`, `TP-IMP-0065`, `TP-IMP-0068` | S2 |
| [`TP-IMP-0061`](./units/TP-IMP-0061.md) | `W1` | Software Engineer | `TP-IMP-0060` | `TP-IMP-0062`, `TP-IMP-0065` | S2 |
| [`TP-IMP-0062`](./units/TP-IMP-0062.md) | `W1` | Software Engineer | `TP-IMP-0061` | `TP-IMP-0063` | S2 |
| [`TP-IMP-0063`](./units/TP-IMP-0063.md) | `W1` | Software Engineer | `TP-IMP-0062` | `TP-IMP-0064`, `TP-IMP-0065`, `TP-IMP-0071` | S2 |
| [`TP-IMP-0064`](./units/TP-IMP-0064.md) | `W1` | Software Engineer | `TP-IMP-0063` | `TP-IMP-0068` | S2 |
| [`TP-IMP-0065`](./units/TP-IMP-0065.md) | `W1` | Software Engineer | `TP-IMP-0060`, `TP-IMP-0061`, `TP-IMP-0063` | `TP-IMP-0066`, `TP-IMP-0067`, `TP-IMP-0068`, `TP-IMP-0073` | S2 |
| [`TP-IMP-0066`](./units/TP-IMP-0066.md) | `W1` | Software Engineer | `TP-IMP-0065` | `TP-IMP-0074` | S2 |
| [`TP-IMP-0067`](./units/TP-IMP-0067.md) | `W1` | Software Engineer | `TP-IMP-0065` | `TP-IMP-0074` | S2 |
| [`TP-IMP-0068`](./units/TP-IMP-0068.md) | `W1` | Software Engineer | `TP-IMP-0060`, `TP-IMP-0064`, `TP-IMP-0065` | `TP-IMP-0069`, `TP-IMP-0073` | S2 |
| [`TP-IMP-0069`](./units/TP-IMP-0069.md) | `W1` | Software Engineer | `TP-IMP-0068` | `TP-IMP-0070` | S2 |
| [`TP-IMP-0070`](./units/TP-IMP-0070.md) | `W1` | Software Engineer | `TP-IMP-0069` | `TP-IMP-0071` | S2 |
| [`TP-IMP-0071`](./units/TP-IMP-0071.md) | `W1` | Software Engineer | `TP-IMP-0063`, `TP-IMP-0070` | `TP-IMP-0072`, `TP-IMP-0073` | S2 |
| [`TP-IMP-0072`](./units/TP-IMP-0072.md) | `W1` | Software Engineer | `TP-IMP-0071` | `TP-IMP-0074` | S2 |
| [`TP-IMP-0073`](./units/TP-IMP-0073.md) | `W1` | Software Engineer | `TP-IMP-0065`, `TP-IMP-0068`, `TP-IMP-0071` | `TP-IMP-0074` | S2 |
| `TP-IMP-0074` | `W1` | QA & Debugger | `TP-IMP-0066`, `TP-IMP-0067`, `TP-IMP-0072`, `TP-IMP-0073` | `TP-IMP-0075`, `TP-IMP-0077`, `TP-IMP-0085`, `TP-IMP-0090`, `TP-IMP-0092` | S4 |
| [`TP-IMP-0075`](./units/TP-IMP-0075.md) | `W2` | Software Engineer | `TP-IMP-0074` | `TP-IMP-0076` | S2 |
| [`TP-IMP-0076`](./units/TP-IMP-0076.md) | `W2` | Software Engineer | `TP-IMP-0075` | `TP-IMP-0078` | S2 |
| [`TP-IMP-0077`](./units/TP-IMP-0077.md) | `W2` | Software Engineer | `TP-IMP-0074` | `TP-IMP-0078`, `TP-IMP-0081`, `TP-IMP-0082` | S2 |
| [`TP-IMP-0078`](./units/TP-IMP-0078.md) | `W2` | Software Engineer | `TP-IMP-0076`, `TP-IMP-0077` | `TP-IMP-0079`, `TP-IMP-0081` | S2 |
| [`TP-IMP-0079`](./units/TP-IMP-0079.md) | `W2` | Software Engineer | `TP-IMP-0078` | `TP-IMP-0080` | S2 |
| [`TP-IMP-0080`](./units/TP-IMP-0080.md) | `W2` | Software Engineer | `TP-IMP-0079` | `TP-IMP-0084` | S2 |
| [`TP-IMP-0081`](./units/TP-IMP-0081.md) | `W2` | Software Engineer | `TP-IMP-0077`, `TP-IMP-0078` | `TP-IMP-0082`, `TP-IMP-0083` | S2 |
| [`TP-IMP-0082`](./units/TP-IMP-0082.md) | `W2` | Software Engineer | `TP-IMP-0077`, `TP-IMP-0081` | `TP-IMP-0084` | S2 |
| [`TP-IMP-0083`](./units/TP-IMP-0083.md) | `W2` | Software Engineer | `TP-IMP-0081` | `TP-IMP-0084` | S2 |
| `TP-IMP-0084` | `W2` | QA & Debugger | `TP-IMP-0080`, `TP-IMP-0082`, `TP-IMP-0083` | `TP-IMP-0095`, `TP-IMP-0098`, `TP-IMP-0102` | S4 |
| [`TP-IMP-0085`](./units/TP-IMP-0085.md) | `W3` | Software Engineer | `TP-IMP-0074` | `TP-IMP-0086`, `TP-IMP-0087`, `TP-IMP-0088` | S2 |
| [`TP-IMP-0086`](./units/TP-IMP-0086.md) | `W3` | Software Engineer | `TP-IMP-0085` | `TP-IMP-0094` | S2 |
| `TP-IMP-0087` | `W3` | Frontend Engineer | `TP-IMP-0085` | `TP-IMP-0088`, `TP-IMP-0090`, `TP-IMP-0092` | S3 |
| [`TP-IMP-0088`](./units/TP-IMP-0088.md) | `W3` | Software Engineer | `TP-IMP-0085`, `TP-IMP-0087` | `TP-IMP-0089`, `TP-IMP-0092` | S2 |
| [`TP-IMP-0089`](./units/TP-IMP-0089.md) | `W3` | Software Engineer | `TP-IMP-0088` | `TP-IMP-0093` | S2 |
| [`TP-IMP-0090`](./units/TP-IMP-0090.md) | `W3` | Software Engineer | `TP-IMP-0074`, `TP-IMP-0087` | `TP-IMP-0091`, `TP-IMP-0092` | S2 |
| [`TP-IMP-0091`](./units/TP-IMP-0091.md) | `W3` | Software Engineer | `TP-IMP-0090` | `TP-IMP-0094` | S2 |
| `TP-IMP-0092` | `W3` | Frontend Engineer | `TP-IMP-0074`, `TP-IMP-0087`, `TP-IMP-0088`, `TP-IMP-0090` | `TP-IMP-0093` | S3 |
| [`TP-IMP-0093`](./units/TP-IMP-0093.md) | `W3` | Software Engineer | `TP-IMP-0089`, `TP-IMP-0092` | `TP-IMP-0094` | S2 |
| `TP-IMP-0094` | `W3` | QA & Debugger | `TP-IMP-0086`, `TP-IMP-0091`, `TP-IMP-0093` | `TP-IMP-0095`, `TP-IMP-0098`, `TP-IMP-0103` | S4 |
| [`TP-IMP-0095`](./units/TP-IMP-0095.md) | `W4` | Software Engineer | `TP-IMP-0084`, `TP-IMP-0094` | `TP-IMP-0096`, `TP-IMP-0097` | S2 |
| [`TP-IMP-0096`](./units/TP-IMP-0096.md) | `W4` | Software Engineer | `TP-IMP-0095` | `TP-IMP-0100`, `TP-IMP-0101` | S2 |
| [`TP-IMP-0097`](./units/TP-IMP-0097.md) | `W4` | Software Engineer | `TP-IMP-0095` | `TP-IMP-0101` | S2 |
| [`TP-IMP-0098`](./units/TP-IMP-0098.md) | `W4` | Software Engineer | `TP-IMP-0084`, `TP-IMP-0094` | `TP-IMP-0099`, `TP-IMP-0100` | S2 |
| [`TP-IMP-0099`](./units/TP-IMP-0099.md) | `W4` | Software Engineer | `TP-IMP-0098` | `TP-IMP-0101` | S2 |
| [`TP-IMP-0100`](./units/TP-IMP-0100.md) | `W4` | Software Engineer | `TP-IMP-0096`, `TP-IMP-0098` | `TP-IMP-0101` | S2 |
| `TP-IMP-0101` | `W4` | QA & Debugger | `TP-IMP-0096`, `TP-IMP-0097`, `TP-IMP-0099`, `TP-IMP-0100` | `TP-IMP-0102`, `TP-IMP-0103` | S4 |
| `TP-IMP-0102` | `W5` | Platform & Release | `TP-IMP-0084`, `TP-IMP-0101` | `TP-IMP-0104` | S5 |
| [`TP-IMP-0103`](./units/TP-IMP-0103.md) | `W5` | Software Engineer | `TP-IMP-0094`, `TP-IMP-0101` | `TP-IMP-0104` | S2 |
| [`TP-IMP-0104`](./units/TP-IMP-0104.md) | `W5` | Software Engineer | `TP-IMP-0102`, `TP-IMP-0103` | `TP-IMP-0105`, `TP-IMP-0106` | S2 |
| `TP-IMP-0105` | `W5` | Platform & Release | `TP-IMP-0104` | `TP-IMP-0107` | S5 |
| [`TP-IMP-0106`](./units/TP-IMP-0106.md) | `W5` | Software Engineer | `TP-IMP-0104` | `TP-IMP-0107` | S2 |
| `TP-IMP-0107` | `W5` | QA & Debugger | `TP-IMP-0105`, `TP-IMP-0106` | `TP-IMP-0108` | S4 |
| `TP-IMP-0108` | `W5B` | Frontend Engineer | `TP-IMP-0107` | `TP-IMP-0109` | S3 |
| `TP-IMP-0109` | `W5B` | Frontend Engineer | `TP-IMP-0108` | `TP-IMP-0110` | S3 |
| `TP-IMP-0110` | `W5B` | QA & Debugger | `TP-IMP-0109` | `TP-IMP-0111`, `TP-IMP-0112` | S4 |
| `TP-IMP-0111` | `W6` | QA & Debugger | `TP-IMP-0110` | `TP-IMP-0113` | S4 |
| `TP-IMP-0112` | `W6` | QA & Debugger | `TP-IMP-0110` | `TP-IMP-0113` | S4 |
| `TP-IMP-0113` | `W6` | Platform & Release | `TP-IMP-0111`, `TP-IMP-0112` | `TP-IMP-0114` | S5 |
| `TP-IMP-0114` | `W6` | Platform & Release | `TP-IMP-0113` | — | S5 |

## 4. Critical path (41 units)

Computed by longest-path dynamic programming over the adjacency list above (topological order = numeric order). The result equals the blueprint critical path exactly:

```text
TP-IMP-0048 -> TP-IMP-0049 -> TP-IMP-0050 -> TP-IMP-0051 -> TP-IMP-0052 -> TP-IMP-0053 -> TP-IMP-0056 -> TP-IMP-0057 -> TP-IMP-0058 -> TP-IMP-0059 -> TP-IMP-0060 -> TP-IMP-0061 -> TP-IMP-0062 -> TP-IMP-0063 -> TP-IMP-0064 -> TP-IMP-0068 -> TP-IMP-0069 -> TP-IMP-0070 -> TP-IMP-0071 -> TP-IMP-0072 -> TP-IMP-0074 -> TP-IMP-0075 -> TP-IMP-0076 -> TP-IMP-0078 -> TP-IMP-0079 -> TP-IMP-0080 -> TP-IMP-0084 -> TP-IMP-0095 -> TP-IMP-0096 -> TP-IMP-0100 -> TP-IMP-0101 -> TP-IMP-0102 -> TP-IMP-0104 -> TP-IMP-0105 -> TP-IMP-0107 -> TP-IMP-0108 -> TP-IMP-0109 -> TP-IMP-0110 -> TP-IMP-0111 -> TP-IMP-0113 -> TP-IMP-0114
```

| Segment | Units | Binding constraint |
|---|---|---|
| W0 foundation | `0048 -> 0049 -> 0050 -> 0051 -> 0052 -> 0053 -> 0056 -> 0057 -> 0058` | Storage kernel and vault/snapshot chain; `0055` (TDS facade) is off-path but gates `0056` |
| W1 gateway core | `0059 -> 0060 -> 0061 -> 0062 -> 0063 -> 0064 -> 0068 -> 0069 -> 0070 -> 0071 -> 0072 -> 0074` | IAM -> providers -> catalog -> routing -> FinOps leases -> W1 exit gate |
| W2 privacy chain | `0075 -> 0076 -> 0078 -> 0079 -> 0080 -> 0084` | Observability -> custody -> governance -> offboarding -> W2 exit gate |
| W4 protocols | `0095 -> 0096 -> 0100 -> 0101` | MCP core -> MCP infra -> context/RAG -> W4 exit gate |
| W5 + W5B + W6 | `0102 -> 0104 -> 0105 -> 0107 -> 0108 -> 0109 -> 0110 -> 0111 -> 0113 -> 0114` | Cells/GitOps -> Founder visual lock -> native cutover -> certification -> GA dossier |

Shorter parallel branches (not on the critical path): W3 extension chain (`0085..0094`, rejoins at `0095` via `0094`), `0065..0067` protocol endpoints (rejoin at `0074`), `0073` caching (rejoins at `0074`), `0077/0081..0083` async/media (rejoin at `0084`), `0097..0099` A2A/prompts/evals (rejoin at `0101`), `0103/0106` resilience/fleet (rejoin at `0107`). Delay on any critical-path unit delays `TP-IMP-0114` day-for-day; delay elsewhere is absorbed until the branch rejoins its gate.

## 5. Validation contract (Stage 4 `validate_teep05.py` must enforce)

1. Exactly `TP-IMP-0048..TP-IMP-0114` contiguous (67 files); frontmatter `dependencies` reproduce §3 adjacency exactly.
2. Monotonic (`dep < unit`), acyclic, and cross-wave edge set equals §2 (10/10 TEEP-03 parity); longest path equals §4 (41 units).
3. Coverage unions equal ratified totals: 153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL · 78 CanonicalError · 61 CTV implementing + 61 certifying · 105 open/blocked obligations + archived `RR-T04-REV-01`.
4. Boundaries: `production_runtime_verified: false` everywhere; `0` premature closures; `visual_identity_locked: false` outside the `TP-IMP-0108` lock record; `GATE-REL-07` = `BLOCKED`; `docs/teep/01..04/` and `docs/planning/units/` untouched; LF-only; DEC-100 identity on `032e7d5d..HEAD`.
5. UI completeness: every unit whose `target_paths` touch `web/console/` production UI also owns `web/console/src/i18n/` and `internal/webui/dist/` paths.

Negative-mutation tests (Stage 4) must prove each rule fails closed: remove an edge, add a cycle, flip `production_runtime_verified`, claim an obligation closure, lock the visual identity early, or drop an i18n path — each must turn the validator red.

