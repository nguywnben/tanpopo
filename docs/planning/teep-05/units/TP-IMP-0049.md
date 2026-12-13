---
unit_id: "TP-IMP-0049"
wave: "W0"
title: "Tier-0 Zero-Dependency Primitives: Uint128Pico / Int128Pico / SubPicoAccumulator Fixed-Point Kernel (ADR-CAND-08), Shared RFC 8785 JCS Canonicalizer & Extended UUIDv7 Registry"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles: []
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0048"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-04"
  - "ADR-CAND-08"
strategic_decision_ids: []
arch_ids:
  - "ARCH-001"
  - "ARCH-003"
nfr_ids:
  - "NFR-001"
  - "NFR-016"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids:
  - "CTV-FIN-01"
  - "CTV-FIN-02"
  - "CTV-FIN-03"
  - "CTV-FIN-04"
  - "CTV-FIN-05"
  - "CTV-FIN-06"
  - "CTV-FIN-07"
  - "CTV-FIN-08"
  - "CTV-FIN-09"
  - "CTV-FIN-10"
error_codes:
  - "monetary_bound_exceeded"
obligations:
  - "DEF-086"
target_paths:
  - "internal/pkg/fixedpoint/"
  - "internal/pkg/jcs/"
  - "internal/pkg/idgen/"
  - "internal/pkg/i18n/"
production_runtime_verified: false
---

# `TP-IMP-0049` — Tier-0 Zero-Dependency Primitives: Uint128Pico / Int128Pico / SubPicoAccumulator Fixed-Point Kernel (ADR-CAND-08), Shared RFC 8785 JCS Canonicalizer & Extended UUIDv7 Registry

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W0` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements 100% float-free Uint128Pico, Int128Pico (canonical +0, -0 forbidden), 192-bit MulDiv HalfEven & CeilMicros, SubPicoAccumulator streaming folding, SPEC-RECON-03 3-tier overflow bounds (MaxSingleCallPicos, MaxRowMicrosBackedPicos, MaxDecimal38Picos), shared RFC 8785 JCS canonicalizer, and extended UUIDv7 prefix registry.

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: none (infrastructure/gate unit)
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0050`, `TP-IMP-0054`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0050`, `TP-IMP-0054` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04`, `ADR-CAND-08` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-001`, `ARCH-003` |
| Non-functional requirements (`NFR-*`) | `NFR-001`, `NFR-016` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | `CTV-FIN-01`, `CTV-FIN-02`, `CTV-FIN-03`, `CTV-FIN-04`, `CTV-FIN-05`, `CTV-FIN-06`, `CTV-FIN-07`, `CTV-FIN-08`, `CTV-FIN-09`, `CTV-FIN-10` |
| Canonical errors | `monetary_bound_exceeded` |
| Assurance obligations | `DEF-086` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W0` depends on wave(s) the frozen RC9 baseline (`TP-IMP-0046`) per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/pkg/fixedpoint/` |
| 2 | `internal/pkg/jcs/` |
| 3 | `internal/pkg/idgen/` |
| 4 | `internal/pkg/i18n/` |

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none — this unit creates no canonical tables.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** `monetary_bound_exceeded` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`monetary_bound_exceeded`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 10 — `CTV-FIN-01`, `CTV-FIN-02`, `CTV-FIN-03`, `CTV-FIN-04`, `CTV-FIN-05`, `CTV-FIN-06`, `CTV-FIN-07`, `CTV-FIN-08`, `CTV-FIN-09`, `CTV-FIN-10`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/pkg/fixedpoint/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/pkg/i18n/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/pkg/idgen/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/pkg/jcs/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0058`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `DEF-086` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0048`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `10`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

