---
unit_id: "TP-IMP-0058"
wave: "W0"
title: "Wave W0 Milestone Exit Gate Verification: Live PG16 5-Role / 16-Definer Negative Suite, 10,000-Org Snapshot Scale Harness, 3-OS .tpkg Merkle Parity, Uint128Pico Oracle & TDS Boundary Audit"
status: PLANNED_UNSTARTED
owner_role: "QA & Debugger"
secondary_roles:
  - "Platform & Release"
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0054"
  - "TP-IMP-0057"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-04"
  - "ADR-CAND-08"
  - "ADR-CAND-12"
  - "ADR-CAND-15"
  - "ADR-CAND-16"
  - "ADR-CAND-27"
strategic_decision_ids: []
arch_ids:
  - "ARCH-004"
  - "ARCH-005"
  - "ARCH-006"
  - "ARCH-010"
  - "ARCH-011"
  - "ARCH-012"
  - "ARCH-018"
nfr_ids:
  - "NFR-009"
  - "NFR-015"
  - "NFR-016"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "FND-001"
  - "FND-002"
  - "FND-003"
  - "FND-006"
  - "FND-008"
  - "FND-010"
  - "FND-011"
  - "FND-012"
  - "FND-014"
  - "FND-019"
target_paths:
  - "tests/integration/w0_gate_test.go"
  - "tests/perf/snapshot_10k_bench_test.go"
  - "web/console/src/ui/tds_boundary.test.tsx"
production_runtime_verified: false
---

# `TP-IMP-0058` — Wave W0 Milestone Exit Gate Verification: Live PG16 5-Role / 16-Definer Negative Suite, 10,000-Org Snapshot Scale Harness, 3-OS .tpkg Merkle Parity, Uint128Pico Oracle & TDS Boundary Audit

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `QA & Debugger` · **Wave:** `W0` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Executes the Wave W0 objective exit gate prior to unlocking W1: live PG16 7/7 SECURITY DEFINER + 5-role RLS negative tests (CTV-RLS-01..07, CTV-SEC-01/02/04/07/08, CTV-WIT-01..14), 10,000-org incremental ConfigSnapshot benchmark, native 3-OS .tpkg JCS Merkle parity (CTV-TPKG-01..04), SQLite STRICT <-> PG16 Uint128Pico parity (CTV-FIN-01..10), OpenAPI==router parity, and 0 @astryxdesign/* imports outside adapters/astryx/. This is a QA-owned exit/certification gate: it executes live evidence against the implementing units of its wave and never implements production behavior itself (see [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) §2).

- Live PG16 proof of the hardened storage kernel: 7/7 `SECURITY DEFINER` functions and the 5-role FORCE RLS model exercised with negative cross-tenant and privilege-escalation cases (`CTV-RLS-01..07`, `CTV-SEC-01/02/04/07/08`, `CTV-WIT-01..14` as implementing-unit evidence, re-run live here).
- Scale proof: 10,000-organization incremental `ConfigSnapshot` benchmark with a recorded budget; regression against budget fails the gate.
- Packaging and money parity: native 3-OS `.tpkg` JCS Merkle-root parity (`CTV-TPKG-01..04`), SQLite STRICT <-> PG16 `Uint128Pico` integer parity (`CTV-FIN-01..10`), and OpenAPI == router parity on the W0 surface.
- TDS boundary audit: `0` `@astryxdesign/*` imports outside `web/console/src/ui/adapters/astryx/**` after `TP-IMP-0055`, proven by the AST boundary gate rather than by inspection.

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: none (verification/gate unit)
- **Secondary roles:** `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0059`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the gate; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until this gate runs live (§6). Planning this gate is not evidence.
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2). This unit owns no features, BRs, or ACs — it certifies the wave's.
- Downstream reservations: `TP-IMP-0059` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04`, `ADR-CAND-08`, `ADR-CAND-12`, `ADR-CAND-15`, `ADR-CAND-16`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-004`, `ARCH-005`, `ARCH-006`, `ARCH-010`, `ARCH-011`, `ARCH-012`, `ARCH-018` |
| Non-functional requirements (`NFR-*`) | `NFR-009`, `NFR-015`, `NFR-016` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `FND-001`, `FND-002`, `FND-003`, `FND-006`, `FND-008`, `FND-010`, `FND-011`, `FND-012`, `FND-014`, `FND-019` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Verification strategy: [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) (this unit is one gate in its catalogue; the validator contract is §6 there).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0054`, `TP-IMP-0057`) are the only entry prerequisites; wave `W0` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit. The gate harness is test-only: a red case is routed to the owning implementation unit, never fixed by editing production code inside this unit.

| # | Target path |
|---|---|
| 1 | `tests/integration/w0_gate_test.go` |
| 2 | `tests/perf/snapshot_10k_bench_test.go` |
| 3 | `web/console/src/ui/tds_boundary.test.tsx` |

- Evidence artifacts produced at execution (gate report, receipts, verdict tables) are recorded with the exact binary/commit SHAs under test; a verdict without SHAs is not evidence.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; console verification here measures the shipped artifacts of the implementing units (see §6).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; it reads production-shaped state only through the harness fixtures of the implementing units.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit. This gate exercises the wave's lifecycles end-to-end and records verdicts; transitions remain owned by their implementing units.

**Canonical errors owned:** none. Denials observed by the gate must match the frozen canonical-error catalog exactly; a mismatched code fails the gate against its owning unit.

- The gate verifies; it never fixes forward. A red case routes back to the owning implementation unit (`TP-IMP-0049..0057`); this unit may not weaken a case, budget, or parity oracle to pass.
- Budgets are evidence, not aspirations: benchmark inputs (org count, snapshot size, hardware class) are recorded with the result so a later W6 re-run (`TP-IMP-0111`) can compare like-for-like.
- No counters, tables, or error codes are introduced: harness failures surface as test failures naming the implementing unit and vector, never as new production behavior.
- `production_runtime_verified` stays `false` for every vector and scenario here until this gate executes live evidence in the implementation program; at TEEP-05 exit the count remains `0/61` CTV and `0/480` AC.

## 5. Security, Trust Boundary & Failure Modes

- Gate independence is the trust boundary: the QA-owned gate executor is separated from the implementing units' authors, so a wave cannot self-certify. Findings route back to owners; the gate never patches production code to reach green.
- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics in any gate case.
- Admin-session routes exercised by the gate keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs or evidence artifacts.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Destructive drills (partition, kill, restore) run only against isolated harness instances/cells; no drill may touch a shared or production data plane.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `DEC-102` (TEEP-04 formal acceptance; archived `RR-T04-REV-01` preserved), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (`TP-IMP-0108` lock record excepted only at its own execution).

## 6. Verification Matrix & Prove-It Test Plan

- RLS/definer suite: `CGO_ENABLED=0 go test ./tests/integration/ -run TestW0Gate -count=1` against a live PG16 service container; every role/tenant negative case must deny (cross-org read, cross-project write, definer-context leak) — a single allow fails the gate.
- Snapshot scale harness: `go test ./tests/perf/ -run TestSnapshot10kBench -count=1 -bench .` with the 10,000-org fixture; wall-clock and allocation results recorded against the budget in §2, regression fails closed.
- Packaging/money parity oracles: `CTV-TPKG-01..04` Merkle roots recomputed natively on Linux/macOS/Windows and compared byte-exact; `CTV-FIN-01..10` Pico amounts compared across SQLite STRICT and PG16 with zero float tolerance; `--finops-no-float` and `--openapi-router-parity` green.
- TDS boundary proof: `node web/console/scripts/check-tds-boundaries.mjs` plus `CGO_ENABLED=0 go run ./scripts/ci/check.go --tds-boundaries`; the planned misplaced-import fixture (outside `adapters/astryx/**`) must fail the boundary gate.
- Console proof for the boundary test file: `npm run typecheck && npm test` inside `web/console/` for `web/console/src/ui/tds_boundary.test.tsx`.
- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vectors are owned by their implementing units in `W0..W5`; this gate re-executes them live.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Negative cases (denied, expired, drifted, over-budget) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-001` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-002` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-003` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-006` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-008` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-010` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-011` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-012` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-014` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-019` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate named here, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0054`, `TP-IMP-0057`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution of this gate; obligations in §7 remain open at preserved status.

**Rollback:** Single-commit revert of the gate harness on `develop` re-locks Wave `W1` (no W1 unit may start on a reverted gate); implementing units keep their code, but the exit verdict is withdrawn until the harness is restored and re-run green. No production data migration is involved, so no reverse migration exists.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
