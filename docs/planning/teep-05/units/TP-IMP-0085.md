---
unit_id: "TP-IMP-0085"
wave: "W3"
title: "12-Category Polyglot wazero Extension Host (ABI v1.1 + AllowedWASISymbolsV1_1 + Legacy ABI v1.0 MediaUsage Bridge + DRR Fair Queuing) & OS-Isolated Tier-3 Sidecar Supervisor (DOM-17 Part 1 — ADR-CAND-11)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles: []
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0074"
features:
  - "FEAT-100"
  - "FEAT-101"
domains:
  - "DOM-17"
br_ids:
  - "BR-100-01"
  - "BR-100-02"
  - "BR-100-03"
  - "BR-100-04"
  - "BR-101-01"
  - "BR-101-02"
  - "BR-101-03"
brule_ids:
  - "BRULE-007"
  - "BRULE-012"
  - "BRULE-013"
  - "BRULE-029"
  - "BRULE-031"
  - "BRULE-044"
  - "BRULE-049"
  - "BRULE-054"
  - "BRULE-060"
ac_ids:
  - "AC-100-01"
  - "AC-100-02"
  - "AC-100-03"
  - "AC-100-04"
  - "AC-101-01"
  - "AC-101-02"
  - "AC-101-03"
lifecycle_ids:
  - "LC-18"
adr_ids:
  - "ADR-CAND-04"
  - "ADR-CAND-11"
strategic_decision_ids:
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-008"
  - "ARCH-014"
  - "ARCH-015"
  - "ARCH-017"
nfr_ids:
  - "NFR-017"
inn_ids: []
direct_sql_tables:
  - "extension_installations"
  - "extension_packages"
  - "extension_versions"
migration_steps: []
ctv_ids:
  - "CTV-ABI-01"
  - "CTV-ABI-02"
  - "CTV-ABI-03"
  - "CTV-ABI-04"
  - "CTV-ABI-05"
error_codes:
  - "deprecated_float_media_usage"
  - "extension_abi_float_prohibited"
  - "invalid_legacy_audio_duration"
  - "ambiguous_dual_audio_fields"
  - "unauthorized_cost_override"
  - "wasm_unapproved_wasi_import"
  - "wasm_sandbox_fault_timeout_or_oom"
obligations:
  - "RR-023"
target_paths:
  - "internal/extension/port/"
  - "internal/extension/declarative/"
  - "internal/extension/wasm/"
  - "internal/extension/sidecar/"
production_runtime_verified: false
---

# `TP-IMP-0085` — 12-Category Polyglot wazero Extension Host (ABI v1.1 + AllowedWASISymbolsV1_1 + Legacy ABI v1.0 MediaUsage Bridge + DRR Fair Queuing) & OS-Isolated Tier-3 Sidecar Supervisor (DOM-17 Part 1 — ADR-CAND-11)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W3` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-100 & FEAT-101 (ADR-CAND-04/11, CONF-T03-03, DOC-11): all 12 backend/declarative extension host contracts without Core rebuilds, 13-symbol AllowedWASISymbolsV1_1 allowlist, NormalizeMediaUsageAtHostBoundary (CTV-ABI-01..05, unauthorized_cost_override guard, 0 floats in finops), DRR noisy-neighbor fair queuing + FaultGuard, and OS-isolated Tier-3 ConnectRPC UDS/mTLS sidecar supervisor with cgroup/JobObject resource quotas (RR-023).

- **Wave context:** Wave `W3` (Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX); wave exit gate is `TP-IMP-0094`. Features owned here: `FEAT-100`, `FEAT-101`
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0086`, `TP-IMP-0087`, `TP-IMP-0088`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0086`, `TP-IMP-0087`, `TP-IMP-0088` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-100`, `FEAT-101` |
| Domains (`DOM-*`) | `DOM-17` |
| Business requirements (`BR-*`) | `BR-100-01`, `BR-100-02`, `BR-100-03`, `BR-100-04`, `BR-101-01`, `BR-101-02`, `BR-101-03` |
| Business rules (`BRULE-*`) | `BRULE-007`, `BRULE-012`, `BRULE-013`, `BRULE-029`, `BRULE-031`, `BRULE-044`, `BRULE-049`, `BRULE-054`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-100-01`, `AC-100-02`, `AC-100-03`, `AC-100-04`, `AC-101-01`, `AC-101-02`, `AC-101-03` |
| Lifecycles (`LC-*`) | `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04`, `ADR-CAND-11` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-008`, `ARCH-014`, `ARCH-015`, `ARCH-017` |
| Non-functional requirements (`NFR-*`) | `NFR-017` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | `CTV-ABI-01`, `CTV-ABI-02`, `CTV-ABI-03`, `CTV-ABI-04`, `CTV-ABI-05` |
| Canonical errors | `deprecated_float_media_usage`, `extension_abi_float_prohibited`, `invalid_legacy_audio_duration`, `ambiguous_dual_audio_fields`, `unauthorized_cost_override`, `wasm_unapproved_wasi_import`, `wasm_sandbox_fault_timeout_or_oom` |
| Assurance obligations | `RR-023` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md](../../../teep/04-specifications/06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W3` depends on wave(s) `W1` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/extension/port/` |
| 2 | `internal/extension/declarative/` |
| 3 | `internal/extension/wasm/` |
| 4 | `internal/extension/sidecar/` |

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (3):** `extension_installations`, `extension_packages`, `extension_versions`.

**Domain-scoped tables consumed (4):** `extension_installations`, `extension_packages`, `extension_ui_descriptors`, `extension_versions`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `deprecated_float_media_usage`, `extension_abi_float_prohibited`, `invalid_legacy_audio_duration`, `ambiguous_dual_audio_fields`, `unauthorized_cost_override`, `wasm_unapproved_wasi_import`, `wasm_sandbox_fault_timeout_or_oom` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`deprecated_float_media_usage`, `extension_abi_float_prohibited`, `invalid_legacy_audio_duration`, `ambiguous_dual_audio_fields`, `unauthorized_cost_override`, `wasm_unapproved_wasi_import`, `wasm_sandbox_fault_timeout_or_oom`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 7 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 5 — `CTV-ABI-01`, `CTV-ABI-02`, `CTV-ABI-03`, `CTV-ABI-04`, `CTV-ABI-05`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/declarative/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/port/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/sidecar/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/wasm/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0094`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-023` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0074`); wave `W3` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `2`, AC `7`, CTV `5`, errors `7`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

