---
unit_id: "TP-IMP-0107"
wave: "W5"
title: "Wave W5 Milestone Exit Gate Verification: 4h Sovereign Cell WAN-Partition Drill (NFR-008/RR-019), Non-Resurrecting Rollback E2E, Full OpenAPI==Target Parity, --network=none Courier Air-Gap Suite & PITR Receipts"
status: PLANNED_UNSTARTED
owner_role: "QA & Debugger"
secondary_roles:
  - "Platform & Release"
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0105"
  - "TP-IMP-0106"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-16"
  - "ADR-CAND-21"
  - "ADR-CAND-26B"
strategic_decision_ids: []
arch_ids:
  - "ARCH-012"
  - "ARCH-015"
nfr_ids:
  - "NFR-008"
  - "NFR-012"
  - "NFR-017"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "RR-015"
  - "RR-016"
  - "RR-019"
target_paths:
  - "tests/integration/w5_gate_test.go"
  - "tests/chaos/w5_sovereign_cell_partition_test.go"
  - "tests/integration/w5_airgap_courier_test.go"
production_runtime_verified: false
---

# `TP-IMP-0107` — Wave W5 Milestone Exit Gate Verification: 4h Sovereign Cell WAN-Partition Drill (NFR-008/RR-019), Non-Resurrecting Rollback E2E, Full OpenAPI==Target Parity, --network=none Courier Air-Gap Suite & PITR Receipts

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `QA & Debugger` · **Wave:** `W5` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Executes the Wave W5 objective exit gate prior to Wave W5B: verifies 100% live openapi/*.yaml == TEEP-04 target specs (389 Admin + 107 Data Plane ops = 496/496 implemented), 4h Sovereign Cell WAN-partition survivability & post-partition reconciliation drill (NFR-008/RR-019), non-resurrecting If-Match rollback E2E (BRULE-053), CTV-SEC-03/09/11 live runtime verification, --network=none packet-captured .tppromote/.tprevoke/advisory/pack air-gap suite (NFR-012), and isolated PG16 + SQLite PITR restore drill receipts. This is a QA-owned exit/certification gate: it executes live evidence against the implementing units of its wave and never implements production behavior itself (see [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) §2).

- Contract parity proof: live `openapi/*.yaml` equals the TEEP-04 target specs exactly (389 Admin + 107 Data Plane = 496/496 operations implemented, zero drift).
- Sovereign proof: 4-hour Sovereign Cell WAN-partition drill — cells keep serving under partition and reconcile deterministically after heal (`NFR-008`, `RR-019`).
- Rollback proof: non-resurrecting `If-Match` rollback E2E (`BRULE-053`) — a rolled-back revision cannot be resurrected by a stale writer or a replayed request.
- Air-gap proof: `--network=none` packet-captured suite over `.tppromote`/`.tprevoke/advisory/pack` courier flows (`NFR-012`), plus isolated PG16 + SQLite PITR restore receipts and live `CTV-SEC-03/09/11`.

- **Wave context:** Wave `W5` (Revisions, GitOps/IaC, Solution Packs, What-If, Blast-Radius, Chaos, Sovereign Cells & Fleet); wave exit gate is `TP-IMP-0107`. Features owned here: none (verification/gate unit)
- **Secondary roles:** `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0108`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the gate; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until this gate runs live (§6). Planning this gate is not evidence.
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2). This unit owns no features, BRs, or ACs — it certifies the wave's.
- Downstream reservations: `TP-IMP-0108` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-16`, `ADR-CAND-21`, `ADR-CAND-26B` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-012`, `ARCH-015` |
| Non-functional requirements (`NFR-*`) | `NFR-008`, `NFR-012`, `NFR-017` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `RR-015`, `RR-016`, `RR-019` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Verification strategy: [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) (this unit is one gate in its catalogue; the validator contract is §6 there).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0105`, `TP-IMP-0106`) are the only entry prerequisites; wave `W5` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit. The gate harness is test-only: a red case is routed to the owning implementation unit, never fixed by editing production code inside this unit.

| # | Target path |
|---|---|
| 1 | `tests/integration/w5_gate_test.go` |
| 2 | `tests/chaos/w5_sovereign_cell_partition_test.go` |
| 3 | `tests/integration/w5_airgap_courier_test.go` |

- Evidence artifacts produced at execution (gate report, receipts, verdict tables) are recorded with the exact binary/commit SHAs under test; a verdict without SHAs is not evidence.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; console verification here measures the shipped artifacts of the implementing units (see §6).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; it reads production-shaped state only through the harness fixtures of the implementing units.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit. This gate exercises the wave's lifecycles end-to-end and records verdicts; transitions remain owned by their implementing units.

**Canonical errors owned:** none. Denials observed by the gate must match the frozen canonical-error catalog exactly; a mismatched code fails the gate against its owning unit.

- 496/496 is an exact-set oracle: operation count alone cannot pass — method, path, and schema hash must match the target specs.
- Partition survival is measured at the cell boundary (client-observable availability during the soak), not from server self-report after heal.
- PITR receipts name the restore point, engine, and data checksum; a restore that replays past the receipted point fails the drill.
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

- Parity proof: `CGO_ENABLED=0 go run ./scripts/ci/check.go --openapi-router-parity` plus a full operation-set diff (496/496) recorded in the gate evidence; any added, removed, or drifted operation fails the gate.
- Partition drill: `CGO_ENABLED=0 go test ./tests/chaos/ -run TestW5SovereignCellPartition -count=1` holding partition for the full 4-hour soak window (accelerated clock cases supplement, never replace, the soak); post-heal reconciliation diff must be empty or exactly the specified conflict set.
- Gate suite: `CGO_ENABLED=0 go test ./tests/integration/ -run TestW5Gate -count=1` for rollback non-resurrection (`BRULE-053`), `CTV-SEC-03/09/11` live cases, and PITR receipts on both engines.
- Air-gap suite: `CGO_ENABLED=0 go test ./tests/integration/ -run TestW5AirgapCourier -count=1` under `--network=none` with packet capture; any outbound frame fails the gate regardless of application-level success.
- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vectors are owned by their implementing units in `W0..W5`; this gate re-executes them live.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Negative cases (denied, expired, drifted, over-budget) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-015` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-016` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-019` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate named here, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0105`, `TP-IMP-0106`); wave `W5` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution of this gate; obligations in §7 remain open at preserved status.

**Rollback:** Single-commit revert of the gate/drill/air-gap harness on `develop` re-locks Wave `W5B` (and therefore W6); W5 implementation units remain, but the exit verdict is withdrawn until the harness is restored and re-run green. Drills run on isolated cells and restore targets, so no production rollback exists.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
