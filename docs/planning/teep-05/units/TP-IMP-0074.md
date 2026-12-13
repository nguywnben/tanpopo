---
unit_id: "TP-IMP-0074"
wave: "W1"
title: "Wave W1 Milestone Exit Gate Verification: 8-Pod SIGKILL + Toxiproxy Partition + Live Valkey Async Failover Lease Chaos (COND-PO-03), <5s SCIM/Kill-Switch Severing, Mode A/C Throughput Baselines & Ledger==Rollup Parity"
status: PLANNED_UNSTARTED
owner_role: "QA & Debugger"
secondary_roles:
  - "Platform & Release"
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0066"
  - "TP-IMP-0067"
  - "TP-IMP-0072"
  - "TP-IMP-0073"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-08"
  - "ADR-CAND-09"
  - "ADR-CAND-22"
  - "ADR-CAND-23"
strategic_decision_ids: []
arch_ids:
  - "ARCH-001"
  - "ARCH-002"
  - "ARCH-003"
  - "ARCH-007"
  - "ARCH-013"
nfr_ids:
  - "NFR-001"
  - "NFR-002"
  - "NFR-003"
  - "NFR-006"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "FND-004"
  - "FND-005"
  - "FND-013"
  - "FND-016"
  - "COND-PO-03"
  - "RR-010"
  - "RR-014"
  - "RR-020"
  - "RR-022"
  - "RR-024"
  - "RR-027"
  - "HYP-NFR-001"
  - "HYP-NFR-002"
  - "HYP-NFR-003"
target_paths:
  - "tests/chaos/w1_budget_lease_chaos_test.go"
  - "tests/integration/w1_gate_test.go"
  - "tests/perf/w1_throughput_bench_test.go"
production_runtime_verified: false
---

# `TP-IMP-0074` — Wave W1 Milestone Exit Gate Verification: 8-Pod SIGKILL + Toxiproxy Partition + Live Valkey Async Failover Lease Chaos (COND-PO-03), <5s SCIM/Kill-Switch Severing, Mode A/C Throughput Baselines & Ledger==Rollup Parity

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `QA & Debugger` · **Wave:** `W1` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Executes the Wave W1 objective exit gate prior to unlocking sibling Waves W2 & W3: multi-container 8-pod SIGKILL + Toxiproxy partition + live valkey-server async replica failover proving 0 premature reclaim & 0 ceiling overrun (CTV-LSE-01..04, COND-PO-03, RR-010), <5s SCIM/kill-switch active stream termination (HYP-NFR-003), SSE trailers/native passthrough/drain/cross-midnight verification (RR-014/020/022/024/027), Mode A & Mode C throughput harness benchmarks, and 100% ledger == rollup parity. This is a QA-owned exit/certification gate: it executes live evidence against the implementing units of its wave and never implements production behavior itself (see [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) §2).

- Chaos proof of epoch-fenced FinOps leases: 8-pod `SIGKILL` + Toxiproxy partition + live Valkey async-replica failover, proving `0` premature reclaim and `0` ceiling overrun (`CTV-LSE-01..04`, `COND-PO-03`, `RR-010`).
- Revocation latency: SCIM deprovisioning and kill-switch stream severing each terminate active streams in `< 5s` (`HYP-NFR-003`), measured from trigger to last byte.
- Streaming fidelity: SSE trailers, native passthrough, drain, and cross-midnight boundary behavior (`RR-014`/`RR-020`/`RR-022`/`RR-024`/`RR-027`) against real gateway binaries.
- Throughput and money integrity: Mode A and Mode C harness baselines recorded, and `100%` ledger == rollup parity across the chaos run (no orphan hold, no double-settle).

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: none (verification/gate unit)
- **Secondary roles:** `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0075`, `TP-IMP-0077`, `TP-IMP-0085`, `TP-IMP-0090`, `TP-IMP-0092`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the gate; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until this gate runs live (§6). Planning this gate is not evidence.
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2). This unit owns no features, BRs, or ACs — it certifies the wave's.
- Downstream reservations: `TP-IMP-0075`, `TP-IMP-0077`, `TP-IMP-0085`, `TP-IMP-0090`, `TP-IMP-0092` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-08`, `ADR-CAND-09`, `ADR-CAND-22`, `ADR-CAND-23` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-001`, `ARCH-002`, `ARCH-003`, `ARCH-007`, `ARCH-013` |
| Non-functional requirements (`NFR-*`) | `NFR-001`, `NFR-002`, `NFR-003`, `NFR-006` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `FND-004`, `FND-005`, `FND-013`, `FND-016`, `COND-PO-03`, `RR-010`, `RR-014`, `RR-020`, `RR-022`, `RR-024`, `RR-027`, `HYP-NFR-001`, `HYP-NFR-002`, `HYP-NFR-003` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Verification strategy: [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) (this unit is one gate in its catalogue; the validator contract is §6 there).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0066`, `TP-IMP-0067`, `TP-IMP-0072`, `TP-IMP-0073`) are the only entry prerequisites; wave `W1` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit. The gate harness is test-only: a red case is routed to the owning implementation unit, never fixed by editing production code inside this unit.

| # | Target path |
|---|---|
| 1 | `tests/chaos/w1_budget_lease_chaos_test.go` |
| 2 | `tests/integration/w1_gate_test.go` |
| 3 | `tests/perf/w1_throughput_bench_test.go` |

- Evidence artifacts produced at execution (gate report, receipts, verdict tables) are recorded with the exact binary/commit SHAs under test; a verdict without SHAs is not evidence.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; console verification here measures the shipped artifacts of the implementing units (see §6).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; it reads production-shaped state only through the harness fixtures of the implementing units.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit. This gate exercises the wave's lifecycles end-to-end and records verdicts; transitions remain owned by their implementing units.

**Canonical errors owned:** none. Denials observed by the gate must match the frozen canonical-error catalog exactly; a mismatched code fails the gate against its owning unit.

- Failover ambiguity fails closed: if the harness cannot prove which side held a lease during partition, the case is red — `0` premature reclaim must be demonstrated, never assumed from a quiet log.
- Time is an oracle: severing latency is measured externally (wall clock at the client socket), so server-side timestamps alone cannot pass `HYP-NFR-003`.
- Chaos blast radius is confined to the harness: injected faults never touch a shared or production Valkey/PG16 instance.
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

- Chaos suite: `CGO_ENABLED=0 go test ./tests/chaos/ -run TestW1BudgetLeaseChaos -count=1` in the multi-container harness (8 pods, Toxiproxy, Valkey primary + async replica); post-partition reconciliation must show every lease exactly once.
- Gate integration suite: `CGO_ENABLED=0 go test ./tests/integration/ -run TestW1Gate -count=1` covering severing latency (< 5s, timed), SSE trailer/drain/cross-midnight cases, and ledger == rollup equality over the full run ledger.
- Throughput baselines: `go test ./tests/perf/ -run TestW1Throughput -count=1 -bench .` for Mode A and Mode C; results recorded as baselines for `TP-IMP-0111`, not as production SLO claims.
- Negative cases are first-class: premature reclaim, ceiling overrun, severing at/over 5s, split-brain double-hold, and ledger/rollup drift each fail the gate independently.
- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vectors are owned by their implementing units in `W0..W5`; this gate re-executes them live.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Negative cases (denied, expired, drifted, over-budget) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-004` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-005` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-013` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-016` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `COND-PO-03` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-010` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-014` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-020` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-022` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-024` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-027` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `HYP-NFR-001` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `HYP-NFR-002` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `HYP-NFR-003` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate named here, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0066`, `TP-IMP-0067`, `TP-IMP-0072`, `TP-IMP-0073`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution of this gate; obligations in §7 remain open at preserved status.

**Rollback:** Single-commit revert of the chaos/gate harness on `develop` re-locks sibling Waves `W2` and `W3`; the W1 implementation units remain, but their exit verdict is withdrawn until the harness is restored and re-run green. No production schema or data change is involved.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
