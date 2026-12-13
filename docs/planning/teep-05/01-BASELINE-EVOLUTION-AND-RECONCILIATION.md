# Tanpopo — TEEP-05 — Baseline Evolution & Reconciliation

| Attribute | Value |
|---|---|
| Document | `01` |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 2 (`PAND-70`) |
| Author (Stage 2) | Software Engineer (`4e5d6e08-6e28-4c49-b17a-c10a8b58fb96`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (`HEAD == origin/main == origin/develop` at Stage 1 verification) |
| Blueprint | `TEEP-05-STAGE-1-ARCHITECTURE-BLUEPRINT-V2` (Product Architect Stage 1 package on `PAND-69`) |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Purpose and authority

This document reconciles the frozen RC9 production baseline with the ratified enterprise-expansion scope (SCEN-E) and records every placement, sequencing, and compatibility decision that the 67-unit TEEP-05 program (`TP-IMP-0048..TP-IMP-0114`) depends on. It is a planning artifact: it authorizes no production code change.

- **Authority:** Founder authorization on `PAND-69` for TEEP-05 *planning and work-unit decomposition only*, following formal TEEP-04 acceptance under `DEC-102`. Starting Wave `W0` production implementation, merging any PR, tagging, or releasing remains unauthorized.
- **Companions:** [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) (waves, migrations, gate activation) and [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) (DAG proof). Unit specifications live in [`units/`](./units/) and own requirements at unit granularity; this document owns only cross-program reconciliation.
- **Deferred to Stage 5 (Platform & Release):** `00-IMPLEMENTATION-PROGRAM-INDEX.md`, `data/*.{json,csv}` registers, `docs/README.md` navigation, governance sync (`DEC-103`), and `.github/workflows/ci.yml` wiring. Stage 2 deliberately creates none of them, so no dangling links or register drift can form before all 67 specs exist.

## 2. Verified baseline lineage

| Commit | Meaning | Evidence |
|---|---|---|
| `ac9ae87a68f095203de82968ac5d08729e33a531` | RC9 implementation baseline (`BASELINE_STABLE`; `TP-IMP-0001..0046` DONE, `0047` `READY_FOR_GATE_REL_07`) | [`implementation-index.md`](../implementation-index.md); [`execution-baseline.md`](../../governance/execution-baseline.md) |
| `032e7d5d742134833abd0eb85aa262da8ea39d69` | DEC-099 protected two-branch workflow (PR #52 `--no-ff` merge into `main`) | [`decisions.md` DEC-099](../../governance/decisions.md) |
| `9baa8ca6adb5e2a94a4d16a88bb872bd5aef8bdb` | TEEP-01..03 ratified under `DEC-100` | [`decisions.md`](../../governance/decisions.md) |
| `cc6bedb7a0d2eeba61d57634fcb77a0e0081407c` | TEEP-04 Pass 18 independent APPROVE (audited SHA) | [`formal-acceptance-record.json`](../../teep/04-specifications/data/formal-acceptance-record.json) |
| `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` | DEC-102 formal acceptance integrated (PR #53); TEEP-05 execution baseline | [`decisions.md` DEC-102](../../governance/decisions.md) |

Ancestry `ac9ae87a -> 032e7d5d -> 9baa8ca6 -> cc6bedb7 -> 784a0c8e` was verified with `git merge-base --is-ancestor` during Stage 1 and re-verified at Stage 2 start (clean tree, `develop`, DEC-100 repo-local identity `Nguyễn Công Ben <nben940665@gmail.com>`).

## 3. Frozen corpora and the placement law

All TEEP-05 artifacts live under `docs/planning/teep-05/` because the frozen TEEP-04 validator pins both neighbouring corpora byte-exactly:

1. **`docs/planning/units/` is count-pinned to 47** (`validate_teep04.py` asserts `len(docs/planning/units/TP-IMP-*.md) == 47`). New units therefore cannot live there without breaking required CI Stage 2.
2. **`docs/teep/` is corpus-pinned to 140 Markdown files** (recursive glob plus summary sync). A `docs/teep/05-*` tree would break `--check-summary-sync`; editing frozen `docs/teep/01..04/` data is prohibited.
3. **Frozen production prefixes stay frozen:** the TEEP-04 validator rejects working-tree or committed modifications under `cmd/`, `internal/`, `pkg/`, `web/console/`, `db/`, `openapi/`, `proto/`, `sdk/`, `deploy/` outside the single DEC-101 scoped exception. TEEP-05 planning touches none of them.
4. **Identity is irreversible once pushed:** the validator checks DEC-100 author/committer identity on every non-merge commit in `032e7d5d..HEAD`, and `develop` forbids force-push. Stages 2–4 therefore commit locally only; Stage 5 audits the full range before the single authorized push.
5. **`AGENTS.md` markers are hard-pinned:** all 6 verbatim markers (three section markers, both `git config --local user.*` lines, and the historical `TEEP-04 — SPECIFICATION REVIEW GATE` substring) plus LF-only endings must survive any Stage 5 governance sync.

Consequence: `docs/teep/01..04/` (140 files) and `docs/planning/units/` (47 RC9 units) remain byte-identical for the whole program, with zero validator weakening (see [`CONSTRAINTS.md`](../../../CONSTRAINTS.md): “Do not weaken rules … to make a change pass”).

## 4. Capability delta: RC9 baseline to SCEN-E program

| Scope class | Ratified total | Mapped in TEEP-05 | Owning mechanism |
|---|---:|---:|---|
| Work units | 67 (`TP-IMP-0048..0114`) | 67 | 8 waves `W0..W6` (incl. `W5B`); unit specs in `units/` |
| Features (`FEAT-*`) | 153 | 153/153 | Disjoint partition, ≤5 per unit |
| Domains (`DOM-*`) | 26 | 26/26 | Per-unit `domains` frontmatter |
| Business requirements (`BR-*`) | 419 | 419/419 | Per-unit `br_ids` |
| Business rules (`BRULE-*`) | 60 | 60/60 | Per-unit `brule_ids` |
| Acceptance criteria (`AC-*`) | 480 | 480/480 | Per-unit `ac_ids`, ≤16 per unit; `0/480` runtime-verified |
| Lifecycles (`LC-*`) | 22 | 22/22 | Per-unit `lifecycle_ids` |
| ADRs (`ADR-CAND-*`) | 15 | 15/15 | Per-unit `adr_ids` (incl. non-feature units) |
| Strategic decisions (`DEC-CAND-*`) | 13 | 13/13 | Per-unit `strategic_decision_ids` |
| Architecture enablers (`ARCH-*`) | 18 | 18/18 | Per-unit `arch_ids` |
| Non-functional requirements (`NFR-*`) | 18 | 18/18 | Per-unit `nfr_ids` |
| Innovations (`INN-*`) | 12 | 12/12 | Per-unit `inn_ids` |
| Canonical SQL tables | 129 | 129/129 | Created in `TP-IMP-0050..0051`; scoped per unit thereafter |
| Canonical errors | 78 | 78/78 | Exact 1-to-1 ownership partition |
| Conformance vectors (`CTV-*`) | 61 | 61/61 implementing + 61/61 certifying (`TP-IMP-0111`) | `0/61` production-runtime verified |
| Assurance obligations | 106 | 105/105 open-or-blocked mapped + 1/1 archived (`RR-T04-REV-01`) | `0` premature closures |

The Stage 2 subset (47 Software Engineer units) alone carries 143 features, 390 BR, 449 AC, all 129 SQL tables, 59 CTV, and 77 canonical errors; the remaining 20 units (Frontend 5, QA 9, Platform 6) complete every total above. Frontmatter in each unit spec is the machine-readable SSOT for these counts; Stage 5 generates registers from them deterministically.

## 5. Reconciliation decisions (cross-program)

| ID | Decision | Owning unit(s) | Why it must hold |
|---|---|---|---|
| R-01 | Dual-engine kernel split: Steps 1–3 in `TP-IMP-0050`, expand-only Steps 4–8 in `TP-IMP-0051`, preserving DOC-09 §4 numbering exactly | `0050`, `0051` | W0 needs `audit_chain_heads` and `STOPPED_TOMBSTONED` before W1 without renumbering the frozen migration sequence |
| R-02 | `-- tanpopo:no-tx` runner directive for both engines (SQLite FK-off rebuilds, PG `CREATE INDEX CONCURRENTLY`) | `0050` | Steps 1–3 cannot execute inside a single transaction on either engine |
| R-03 | RC9 `SCHEMA public -> SCHEMA tanpopo` plus 5-role bootstrap and CI Stage 2 provisioning | `0050` | FORCE RLS with least-privilege roles requires the dedicated schema before any tenant table lands |
| R-04 | `a2a_tasks.state` widened (RC9 + `TASK_STATE_*`) until W4 contraction (`0036`/`0016`) | `0051` -> `0097` | Narrowing in W0 would break RC9 callers; contraction is reversible in W4 |
| R-05 | Staged CI gate activation: `--finops-no-float` + progressive `--openapi-router-parity` in `0048`; `--db-parity` in `0051`; `--tds-boundaries` in `0055` (before `0056` UI) | `0048`, `0051`, `0055` | Activating every gate in `0048` guarantees red CI from `0048` through W5 |
| R-06 | `generate-api-policy.mjs` exempts Bearer-only SCIM/API-token routes from `X-CSRF-Token` | `0048` | Promoting SCIM routes without the exemption crashes `npm run build` |
| R-07 | All net-new `internal/*` packages registered in `check.go` `packageTier()` | `0048` | Unregistered packages fail `--dag` immediately |
| R-08 | Scoped `CONSTRAINTS.md` Exception `E5` for `sdk/ts/package-lock.json` only | `0086` | Single-lockfile rule otherwise forbids the TS SDK lockfile; yarn/pnpm/bun stay banned repo-wide |
| R-09 | TDS facade (`TP-IMP-0055`) sequenced before W0 console UI (`TP-IMP-0056`); every production-UI unit owns `web/console/src/i18n/` + `internal/webui/dist/` | `0055`, `0056` + 30 hybrid units | Prevents new raw Astryx imports in W0..W5 and keeps embed sync machine-enforceable |
| R-10 | Additive `schemas/tds-semantic-tokens-v2-locked.schema.json`; frozen v1 schema (`visual_identity_locked: const: false`) untouched | `0108` (Stage 3) | Setting the v1 const to `true` would fail frozen-schema validation |
| R-11 | `pre_publish_check.go`/`check_test.go` updated in the same atomic commit that deletes `astryx-themes.ts` | `0109` (Stage 3) | Deleting the theme file first breaks GATE-REL-05 and CI tests |
| R-12 | Exact 10/10 cross-wave DAG parity with TEEP-03; W2 and W3 stay parallel siblings unlocked by `TP-IMP-0074` | Program-wide | Any extra/missing cross-wave edge invalidates milestone sequencing |

## 6. Epistemic boundaries preserved at TEEP-05 exit

- `0/61` CTV and `0/480` AC are production-runtime verified. Implementing or certifying units *plan* verification; only W6 live runs (`TP-IMP-0111`/`0112`) can change these counts, after TEEP-05 acceptance.
- `0` premature obligation closures. `105/105` open/blocked obligations remain at preserved status; `RR-T04-REV-01` remains the single archived `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` record and is owned by no TEEP-05 unit.
- `GATE-REL-07` remains `BLOCKED`: no tags, no releases, no autonomous merge into `main` at any stage.
- `visual_identity_locked: false` throughout Stages 2–5 and Waves `W0..W5`. Wave `W5B` is Founder-gated exploration (`TP-IMP-0108`); Astryx stays transitional under `src/ui/adapters/astryx/` quarantine.
- DEC-101 frozen-production-baseline exception stays byte-exact and scoped (`GO-2026-7038` disclosed; `RR-T04-SC-01..03` tracked to `TP-IMP-0048`/`0109`). TEEP-05 modifies no production file, so the exception is neither widened nor consumed.
- Multi-wave obligations span waves deliberately (`FND-004` across W0/W1/W2, `FND-007` across W0/W2, `FND-020` across W3/W6) with closure gated at their final wave — never at first mention.

## 7. Serialized stage pipeline (materialization order)

| Stage | Writer | Deliverables | Push |
|---|---|---|---|
| 1 | Product Architect | Architecture package + blueprint JSON (this program's SSOT) | — (read-only) |
| 2 | Software Engineer (this stage) | Docs `01`–`03` + 47 unit specs in `units/` | Local commit only |
| 3 | Frontend Engineer | Doc `05` + 5 units (`0055, 0087, 0092, 0108, 0109`) + UI enrichment of 30 hybrid units | Local commit only |
| 4 | QA & Debugger | Doc `04` + 9 units + `validation/validate_teep05.py` + negative-mutation tests | Local commit only |
| 5 | Platform & Release | Doc `06` + 6 units, `00` index + `data/*` generation, governance/CI wiring, full check matrix | Single push (`SHA_1`) after identity audit |
| 6–7 | Code Reviewer / Security Auditor | Independent read-only verdicts on immutable `SHA_1` | None (read-only) |
| 8 | Owning specialist (conditional) | Remediation + mandatory fresh Stage 6/7 re-runs on `SHA_k` | Only if 6/7 block |
| 9A | Platform & Release | Unmerged `develop -> main` PR + explicit 6/6 CI collection | Never merge |
| 9B | Tech Lead | Final acceptance dossier on `PAND-69` | — |

## 8. Source register inventory (frozen inputs)

- Architecture registers: `docs/teep/03-architecture/data/milestone-dependency-architecture.json` (wave DAG + feature sequencing), `adr-register.json`, `architecture-traceability-matrix.json`, `logical-data-entities.json`, `nfr-and-assurance-architecture.json`, `protocol-capability-matrix.json`, `component-evolution-map.json`, `open-conflicts-and-decisions.json`, `technical-spike-results.json` (each with a `.csv` sibling).
- Specification registers: `docs/teep/04-specifications/data/specification-traceability-matrix.json`, `specification-acceptance-criteria.json`, `canonical-error-catalog.json`, `conformance-test-vectors.json`, `lifecycle-state-machines.json`, `residual-risks-and-assurance-ledger.json`, `formal-acceptance-record.json` (each with a `.csv` sibling where applicable).
- Validators: `docs/teep/04-specifications/validation/validate_teep04.py` and `check_teep04_consistency.py` — read-only during TEEP-05; the new `validate_teep05.py` is authored in Stage 4 without altering either.

## 9. Reservations and open hand-offs

- 20 of 67 unit specs, docs `04`/`05`/`06`, the index/registers, and the TEEP-05 validator do not exist yet; §4 totals describe the *program*, and Stage 5 generation — not this document — is the proof point.
- Stage 3 may enrich UI subsections of the 30 hybrid Stage 2 units without altering frontmatter ownership or IDs; any inventory change there must be reconciled before Stage 5 generation.
- No production implementation is authorized by this document. The recommended post-acceptance entry point is the W0 entry gate (`TP-IMP-0048`, Stage 5-owned spec) under a separate Founder decision.

