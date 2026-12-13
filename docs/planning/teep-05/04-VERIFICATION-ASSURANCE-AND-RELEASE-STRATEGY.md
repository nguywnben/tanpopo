# Tanpopo — TEEP-05 — Verification, Assurance & Release Strategy

| Attribute | Value |
|---|---|
| Document | `04` |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 4 (`PAND-72`) |
| Author (Stage 4) | QA & Debugger (`68a835d6-e39f-4869-8190-bf9146aea8a0`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (`HEAD == origin/main == origin/develop` at Stage 1 verification; Stage 2/3 local commits sit on top, unpushed) |
| Blueprint | `TEEP-05-STAGE-1-ARCHITECTURE-BLUEPRINT-V2` (Product Architect Stage 1 package on `PAND-69`), §9 Stage 4 |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Purpose and authority

This document owns the verification strategy for the 67-unit TEEP-05 implementation program (`TP-IMP-0048..TP-IMP-0114`): the wave exit gates, the W6 certification units, the assurance/traceability proof rules, and the fail-closed planning validator (`validate_teep05.py`) that keeps the program internally consistent before any production code exists. It is a planning artifact: it authorizes no production change and verifies nothing at runtime.

- **Authority:** Founder authorization on `PAND-69` for TEEP-05 *planning and work-unit decomposition only*, following formal TEEP-04 acceptance under `DEC-102`. Executing any gate, starting Wave `W0` production implementation, merging any PR, tagging, or releasing remains unauthorized.
- **Companions:** [01-BASELINE-EVOLUTION-AND-RECONCILIATION.md](./01-BASELINE-EVOLUTION-AND-RECONCILIATION.md) (placement law, epistemic boundaries), [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) (waves, staged CI gates, entry/exit rules), [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) (DAG proof and the §5 validation contract this stage implements), and [05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md](./05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md) (console verification surface). The 9 QA-owned unit specs under [`units/`](./units/) own gate execution at unit granularity.
- **Deferred to Stage 5 (Platform & Release):** `00-IMPLEMENTATION-PROGRAM-INDEX.md`, `06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md`, `data/*.{json,csv}` registers (generated from the 67 frontmatters), governance/navigation sync, and `.github/workflows/ci.yml` wiring of the validator into CI Stage 2 (§6). Stage 4 deliberately creates none of them.

## 2. Verification doctrine

1. **Planning is not verification.** Authoring a gate, implementing a unit, or mapping an obligation changes no preserved status. At TEEP-05 exit, runtime-verified counts remain `0/61` CTV and `0/480` AC, premature obligation closures remain `0`, and the only closed ledger item is the historical archived `RR-T04-REV-01` (`CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE`, owned by no TEEP-05 unit).
2. **Gates are independent and QA-owned.** Every wave exit gate (`TP-IMP-0058`, `0074`, `0084`, `0094`, `0101`, `0107`, `0110`) and both W6 certification units (`TP-IMP-0111`, `0112`) are owned by `QA & Debugger`, separated from the implementing units' authors. A wave cannot self-certify; a red gate routes findings to the owning implementation unit, and the gate harness never patches production code to reach green.
3. **Fail closed, negative-first.** Every gate case names its denying oracle (denied role, zero captured bytes, budget exceeded, parity drift). A case that cannot deny is recorded as unevidenced, never as passed. Missing evidence, missing credentials, and unavailable dependencies deny — there are no partial-success semantics (`CONSTRAINTS.md` floor).
4. **Oracles are external and frozen.** Verdicts rest on frozen registers (traceability matrix, conformance vectors, acceptance criteria, assurance ledger, canonical errors, milestone DAG — §5) and on client-observable measurement (packet captures, wall-clock latency, shipped-artifact bundle size), never on server self-report alone.
5. **Evidence names exact SHAs.** A gate verdict without the binary/commit SHAs under test is not evidence. Published evidence history is never rewritten; a reverted harness withdraws the verdict it produced (§3 rollbacks in each unit spec).
6. **No weakening to pass.** Validators, checks, budgets, and acceptance criteria are never edited down to reach green — a finding against the plan is remediated in the plan or routed as a blocking finding to the Tech Lead (cf. [05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md](./05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md) §10).

## 3. Gate catalogue (the 9 QA-owned units)

| Unit | Wave | Gate executed | Unlocks |
|---|---|---|---|
| [`TP-IMP-0058`](./units/TP-IMP-0058.md) | `W0` | Live PG16 5-role/16-definer negative suite, 10,000-org snapshot harness, 3-OS `.tpkg` Merkle parity, `Uint128Pico` oracle, TDS boundary audit | `W1` |
| [`TP-IMP-0074`](./units/TP-IMP-0074.md) | `W1` | 8-pod SIGKILL + Toxiproxy + Valkey failover lease chaos, `<5s` SCIM/kill-switch severing, Mode A/C baselines, ledger == rollup parity | `W2`, `W3` |
| [`TP-IMP-0084`](./units/TP-IMP-0084.md) | `W2` | `0`-outbound-byte pre-egress DLP suite, `BRULE-018` settlement E2E, broker negative capability, `WitnessTipAnchor` restore/fork drill | `W4`, `W5` (W2 edge) |
| [`TP-IMP-0094`](./units/TP-IMP-0094.md) | `W3` | 3-OS polyglot sandbox/DRR benchmark, `<=250 KB` gzip + 15-locale AST + 3-browser axe-core suite, real-binary Remote CLI + unsigned Console E2E | `W4`, `W5` (W3 edge) |
| [`TP-IMP-0101`](./units/TP-IMP-0101.md) | `W4` | Official MCP SDK dual-revision smuggling matrix, LF A2A v1.0.0 conformance + reversible migration drill, causal-tree abort, budget-capped eval/RAG gates | `W5` (W4 edge) |
| [`TP-IMP-0107`](./units/TP-IMP-0107.md) | `W5` | 496/496 OpenAPI parity, 4h sovereign-cell partition drill, non-resurrecting rollback E2E, `--network=none` air-gap suite, PITR receipts | `W5B` |
| [`TP-IMP-0110`](./units/TP-IMP-0110.md) | `W5B` | All 8 DOC-13 §5.2 native-TDS cutover gates, including explicit Founder visual sign-off (`MANDATORY_FOUNDER_GATE`) | `W6` |
| [`TP-IMP-0111`](./units/TP-IMP-0111.md) | `W6` | Full certification: `61/61` CTV + `480/480` AC live, multi-node k6 SLO soak, FND/DEF/PG regression sweep | `TP-IMP-0113` |
| [`TP-IMP-0112`](./units/TP-IMP-0112.md) | `W6` | Security certification: `>=4h` fuzz soak, independent 5-surface pen-test readiness, GOFIPS140/HSM matrix, SBOM/SLSA audit | `TP-IMP-0113` |

Exact dependency edges are frontmatter-owned ([03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) §3); this table summarizes scope only. `TP-IMP-0113`/`TP-IMP-0114` (Platform & Release, Stage 5 specs) assemble the GA dossier downstream of `0111`/`0112` — W6 certifies, never implements ([02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) §5).

## 4. Per-wave verification matrix

Each implementing unit's §6 binds its own unit/integration proof; the wave gate re-executes the wave end-to-end. The mandatory local matrix for every implementation PR is: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change, and for console-touching units `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/` with `0` axe-core WCAG 2.2 AA violations and zero page-level horizontal overflow at 320/375/768/1024/1440/1920 CSS px.

| Wave | Gate unit | Primary proof classes (planned) |
|---|---|---|
| `W0` | `TP-IMP-0058` | integration (PG16 RLS/definer negatives), perf (10k-org snapshot), conformance (`CTV-RLS/SEC/WIT/TPKG/FIN`), parity (OpenAPI==router), boundary (TDS AST) |
| `W1` | `TP-IMP-0074` | chaos (SIGKILL/partition/failover), integration (severing latency, SSE/drain), perf (Mode A/C baselines), parity (ledger==rollup) |
| `W2` | `TP-IMP-0084` | security (egress packet capture, broker negatives), integration (`BRULE-018` settlement), chaos (witness restore/fork, WORM lock) |
| `W3` | `TP-IMP-0094` | conformance (`CTV-ABI/SEC` live, 3-OS), console E2E (Playwright/axe 3-browser, 15-locale AST), bundle gate, real-binary CLI/Console |
| `W4` | `TP-IMP-0101` | interop (official MCP SDK ×2 revisions, LF A2A v1.0.0), migration drill (reversible RC9 round-trip), integration (causal-tree abort, budget caps) |
| `W5` | `TP-IMP-0107` | parity (496/496 OpenAPI exact-set), chaos/soak (4h sovereign partition), integration (non-resurrecting rollback, PITR), air-gap (`--network=none` capture) |
| `W5B` | `TP-IMP-0110` | cutover gates ×8 (churn/purge/licenses/axe/viewports/bundle/Lighthouse + Founder sign-off) |
| `W6` | `TP-IMP-0111`, `TP-IMP-0112` | certification (`61/61` CTV, `480/480` AC, k6 SLO, ARM64/K8s), fuzz soak `>=4h`, pen-test readiness, GOFIPS140/HSM, SBOM/SLSA |

Staged CI gate activation (owned by [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) §4, restated for the verification reader): `--finops-no-float` and `--openapi-router-parity` activate in `TP-IMP-0048`; `--db-parity` in `TP-IMP-0051`; `--tds-boundaries` in `TP-IMP-0055` before first W0 UI; `validate_teep05.py` is wired by Stage 5 into CI **Stage 2 only** (`fetch-depth: 0`, `PYTHONDONTWRITEBYTECODE=1`, LF-only) — never Stage 0 (shallow checkout cannot audit the identity range, §6).

## 5. Traceability and assurance proof rules (planned)

Bidirectional coverage is proven against the frozen registers — never against the blueprint attachment, which is not a repository artifact. The validator (§6) derives every expected set from these files at run time:

| Class | Count | Frozen oracle (read-only) |
|---|---:|---|
| Features `FEAT-*` | 153 | [specification-traceability-matrix.json](../../teep/04-specifications/data/specification-traceability-matrix.json) `features[].feature_id` |
| Domains `DOM-*` | 26 | same register, `features[].domain_id` |
| Business requirements `BR-*` | 419 | same register, union of `br_ids` |
| Business rules `BRULE-*` | 60 | same register, union of `brule_ids` |
| Acceptance criteria `AC-*` | 480 | same register, union of `ac_ids` (245 POS + 235 NEG per [specification-acceptance-criteria.json](../../teep/04-specifications/data/specification-acceptance-criteria.json)) |
| Lifecycles `LC-*` | 22 | same register, union of `lifecycle_ids` |
| ADRs `ADR-CAND-*` | 15 | same register, union of `adr_ids` |
| Decisions `DEC-CAND-*` | 13 | same register, union of `strategic_decision_ids` |
| Architecture `ARCH-*` | 18 | same register, union of `arch_ids` |
| NFR `NFR-*` | 18 | same register, union of `nfr_ids` |
| Innovations `INN-*` | 12 | same register, union of `inn_ids` |
| SQL tables | 129 | same register, union of `sql_tables` |
| Canonical errors | 78 | [canonical-error-catalog.json](../../teep/04-specifications/data/canonical-error-catalog.json) `errors[].error_code` |
| Conformance `CTV-*` | 61 | [conformance-test-vectors.json](../../teep/04-specifications/data/conformance-test-vectors.json) `vectors[].vector_id`; implementing ownership in `W0..W5` + certifying `TP-IMP-0111` |
| Obligations | 105 + 1 | [residual-risks-and-assurance-ledger.json](../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) `items[].id` minus archived `RR-T04-REV-01` |
| Wave DAG | 8 waves / 10 edges | [milestone-dependency-architecture.json](../../teep/03-architecture/data/milestone-dependency-architecture.json) `waves[].depends_on` + `feature_ids` |

Ownership shape matters as much as coverage: `FEAT`/`BR`/`AC`/canonical errors form a disjoint single-owner partition (each ID in exactly one unit; `<= 5` FEAT and `<= 16` AC per unit; a unit's features must belong to its own wave per the milestone register); `CTV` implementing ownership is disjoint in `W0..W5` with the full 61-set certified by `TP-IMP-0111` and owned nowhere in `W5B`/`W6` besides `0111`; `DOM`/`BRULE`/`LC`/`ADR`/`DEC`/`ARCH`/`NFR`/`INN`/SQL/obligations are multi-owner by design and are checked for exact union coverage. Multi-wave obligations (`FND-004`, `FND-007`, `FND-020`) map to several implementing units with closure strictly gated at their final wave — mapping never closes them (§2).

## 6. `validate_teep05.py` contract (Stage 4 delivers, Stage 5 wires)

Stdlib-only, fail-closed validator at [`validation/validate_teep05.py`](./validation/validate_teep05.py) with negative-mutation suite [`validation/test_validate_teep05.py`](./validation/test_validate_teep05.py). Run locally from the repository root:

```bash
PYTHONDONTWRITEBYTECODE=1 python3 docs/planning/teep-05/validation/validate_teep05.py
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest docs/planning/teep-05/validation/test_validate_teep05.py
```

Exit code `0` means every check passed; any finding exits `1` and prints `CODE path: message` lines plus counts. Checks (implementing [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) §5 and the Stage 1 §9 Stage 4 list):

1. `UNIT-SET` — exactly `TP-IMP-0048..TP-IMP-0114` contiguous (67 files, filename == frontmatter `unit_id`); core docs `01`–`05` present.
2. `FRONTMATTER` — the machine-parsed frontmatter keys of the 9-section unit contract (Stage 1 package §6, as materialized by Stages 2–3) present with list/bool types; `status: PLANNED_UNSTARTED`; `production_runtime_verified: false`; `size`/`review_tier` from the closed enums used by Stages 2–3.
3. `WAVE` — frontmatter wave matches the unit-number range (`W0` 0048–0058 … `W6` 0111–0114).
4. `DAG-MONOTONIC` / `DAG-CYCLE` — every dependency is a known unit (the sole external dependency is RC9 `TP-IMP-0046` from `TP-IMP-0048`), numerically smaller than its dependent, deduplicated; the graph is acyclic (Kahn).
5. `DAG-CROSSWAVE` — the derived cross-wave edge set equals the milestone register's `depends_on` set exactly (10/10: `W0->W1`, `W1->W2`, `W1->W3`, `W2->W4`, `W2->W5`, `W3->W4`, `W3->W5`, `W4->W5`, `W5->W5B`, `W5B->W6`).
6. `DOC03-ADJACENCY` — [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) §3 rows (wave, owner, dependencies per unit, 67 rows) equal frontmatter exactly; owner counts match the blueprint distribution (47 Software Engineer · 5 Frontend Engineer · 9 QA & Debugger · 6 Platform & Release).
7. `CRITICAL-PATH` — doc 03 §4's documented 41-unit chain is a valid dependency path and no longer path exists in the DAG.
8. `COVERAGE` / `DISJOINT` / `CAPS` / `FEAT-WAVE` / `CTV-CERT` — §5 rules: exact frozen-set unions per class (unknown IDs fail), disjoint partitions where required, per-unit caps, per-wave feature assignment, CTV implementing/certifying split, and `RR-T04-REV-01` owned by no unit.
9. `LOCKS` — `visual_identity_locked: false` asserted in every unit and core doc; the locked-true assignment occurs only inside `TP-IMP-0108` (the future Founder lock record); `GATE-REL-07` asserted `BLOCKED` in every unit and never asserted otherwise; the runtime-verified-true assignment occurs nowhere under `docs/planning/teep-05/`.
10. `STRUCTURE` — every unit carries the 8 contract sections (§1 Objective … §8 Entry/Exit/Rollback/Review).
11. `UI-OWNERSHIP` — every production-UI unit (target paths under `web/console/src/pages/`, `shell/`, `ui/primitives/`, `ui/patterns/`, `ui/declarative/`, or `src/declarative/`) owns both `web/console/src/i18n/` and `internal/webui/dist/` in frontmatter `target_paths`.
12. `ENRICHMENT` — every unit listed in [05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md](./05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md) §7 contains its Stage 3 UI enrichment block.
13. `CLOSURE-CLAIMS` — no §7 obligation row asserts a closed status (the archived `RR-T04-REV-01` line is the sole exception and is owned by no unit).
14. `LF` / `LINKS` — LF-only endings across `docs/planning/teep-05/**/*.md|py`; every relative Markdown link resolves (paths to not-yet-authored Stage 5 units are plain text, never links).
15. `FROZEN-CORPUS` — `docs/planning/units/` holds exactly `TP-IMP-0001..0047.md` (47) and `docs/teep/**/*.md` holds exactly 140 files.
16. `REGISTRY` — when Stage 5's `data/work-units-registry.json` exists, its `{unit_id, wave, title, owner_role, status, production_runtime_verified, dependencies}` entries (sorted by `unit_id`) equal frontmatter exactly, and the CSV sibling's `unit_id` column matches; absence is a finding (Stage 5 deliverable, §8).
17. `GIT-FROZEN` / `GIT-IDENTITY` — when run inside the real git checkout: `git diff <baseline 784a0c8e…> -- docs/teep docs/planning/units` is empty, and every non-merge commit in `032e7d5d..HEAD` carries the `DEC-100` author/committer identity (`Nguyễn Công Ben <nben940665@gmail.com>`). Both checks skip with an explicit note only where git/baseline objects are genuinely unavailable (test fixtures).

The test suite builds a synthetic complete 67-unit fixture tree from the frozen registers (independent of the real units), proves the positive case green, then proves each rule above fails closed under a targeted mutation (missing unit, cycle, cross-wave deviation, coverage gap/unknown ID, partition duplication, cap breach, runtime-verified flip, early visual lock, gate unblocking, §7 closure claim, dropped i18n path, dropped enrichment block, CRLF ending, broken link, frozen-corpus tampering, registry drift, doc-03 adjacency drift, critical-path break, CTV-cert shrink, wrong-identity commit).

## 7. Release-readiness boundary

Nothing in this program changes release status. `GATE-REL-07` remains **`BLOCKED`** at every gate, including after W6 certification executes: the GA dossier (`TP-IMP-0114`, Stage 5 spec) assembles evidence for a future human signing ceremony, and no unit in this program may tag, publish, or merge to `main`. Pre-publish machinery (`pre_publish_check.go --mode dry-run`) is an implementation-program concern inherited from RC9, not a TEEP-05 planning deliverable. Likewise `visual_identity_locked: false` holds program-wide; the sole lock path is the Founder-gated `TP-IMP-0108` record consumed by `TP-IMP-0110` — no stage can manufacture the Founder's Stitch approval.

## 8. Reservations and open hand-offs

- **Stage 5 pending, by design:** the 6 Platform & Release unit specs (`TP-IMP-0048`, `0057`, `0102`, `0105`, `0113`, `0114`), doc `06`, `00-IMPLEMENTATION-PROGRAM-INDEX.md`, and `data/*` registers do not exist at Stage 4 exit. The validator therefore correctly exits `1` on the real tree at Stage 4 with exactly the Stage 5 remainder as findings (19 at Stage 4 exit, verified by running it): 6 missing units (`UNIT-SET`), their coverage remainder (5 FEAT · 14 BR · 16 AC · 6 obligations), 5 dangling-dependency findings on present units pointing at the missing Platform specs, the missing `W2->W5` cross-wave edge (owned by `TP-IMP-0102`'s dependencies), 2 critical-path findings (longest path 37 until the spine's Platform units land), and the missing registry. Stage 5 closes these by authoring its units and generating registers to the §6 `REGISTRY` shape — never by weakening a check; the synthetic complete-fixture suite (§6) proves the same validator exits `0` on a complete tree.
- **Blueprint parity is reviewer-checked, not validator-checked:** the Stage 1 blueprint JSON is a Multica attachment, not a repository artifact, so the validator's oracles are the frozen registers plus docs `01`–`03`/`05` (including doc 03 §3 adjacency/owners and doc 05 §7 enrichment list). Independent Stage 6/7 reviews compare frontmatter against the blueprint attachment directly.
- **Carry-forward from Stage 2:** full `validate_teep04.py` execution needs the PG16 CI-equivalent environment (Stage 2 recorded PG18-only host availability); Stage 5 runs the full local check matrix in the CI-equivalent environment before the single push.
- **No production implementation is authorized by this document.** The recommended post-acceptance entry point remains the W0 entry gate (`TP-IMP-0048`, Stage 5-owned spec) under a separate Founder decision, with `TP-IMP-0058` as its certifying exit gate.

