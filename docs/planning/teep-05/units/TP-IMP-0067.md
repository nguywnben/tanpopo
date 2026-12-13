---
unit_id: "TP-IMP-0067"
wave: "W1"
title: "Agentic /v1/responses Upward Adaptation & Opt-In Encrypted Gateway Thread Hydration (/v1/conversations, previous_response_id & Stateless Default Guard — DEC-CAND-06=A)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles: []
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0065"
features:
  - "FEAT-003"
  - "FEAT-130"
domains:
  - "DOM-01"
  - "DOM-22"
br_ids:
  - "BR-003-01"
  - "BR-003-02"
  - "BR-130-01"
  - "BR-130-02"
brule_ids:
  - "BRULE-001"
  - "BRULE-002"
  - "BRULE-012"
  - "BRULE-013"
  - "BRULE-014"
  - "BRULE-019"
  - "BRULE-021"
  - "BRULE-026"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-033"
  - "BRULE-036"
  - "BRULE-042"
ac_ids:
  - "AC-003-01"
  - "AC-003-02"
  - "AC-003-03"
  - "AC-003-04"
  - "AC-130-01"
  - "AC-130-02"
  - "AC-130-03"
lifecycle_ids:
  - "LC-05"
  - "LC-10"
adr_ids: []
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-06"
arch_ids:
  - "ARCH-004"
nfr_ids: []
inn_ids: []
direct_sql_tables:
  - "conversation_items"
  - "conversation_threads"
migration_steps: []
ctv_ids: []
error_codes:
  - "stateful_mode_disabled"
  - "stateful_thread_disabled"
obligations: []
target_paths:
  - "internal/ingress/http/responses.go"
  - "internal/conversation/"
  - "internal/admin/http/conversation_handlers.go"
  - "openapi/dataplane-v1.yaml"
  - "openapi/admin-v1.yaml"
production_runtime_verified: false
---

# `TP-IMP-0067` — Agentic /v1/responses Upward Adaptation & Opt-In Encrypted Gateway Thread Hydration (/v1/conversations, previous_response_id & Stateless Default Guard — DEC-CAND-06=A)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W1` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-003 (DOM-01) and FEAT-130 (DOM-22): full agentic /v1/responses plane with upward reasoning+tools adaptation, Project-DEK AES-256-GCM encrypted opt-in conversation_threads/conversation_items storage for /v1/conversations & previous_response_id, and fail-closed 400 stateful_mode_disabled / stateful_thread_disabled under STATELESS_DEFAULT posture (DEC-CAND-06=A).

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: `FEAT-003`, `FEAT-130`
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0074`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0074` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-003`, `FEAT-130` |
| Domains (`DOM-*`) | `DOM-01`, `DOM-22` |
| Business requirements (`BR-*`) | `BR-003-01`, `BR-003-02`, `BR-130-01`, `BR-130-02` |
| Business rules (`BRULE-*`) | `BRULE-001`, `BRULE-002`, `BRULE-012`, `BRULE-013`, `BRULE-014`, `BRULE-019`, `BRULE-021`, `BRULE-026`, `BRULE-029`, `BRULE-030`, `BRULE-033`, `BRULE-036`, `BRULE-042` |
| Acceptance criteria (`AC-*`) | `AC-003-01`, `AC-003-02`, `AC-003-03`, `AC-003-04`, `AC-130-01`, `AC-130-02`, `AC-130-03` |
| Lifecycles (`LC-*`) | `LC-05`, `LC-10` |
| Ratified ADRs (`ADR-CAND-*`) | — (none owned by this unit) |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-06` |
| Architecture enablers (`ARCH-*`) | `ARCH-004` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `stateful_mode_disabled`, `stateful_thread_disabled` |
| Assurance obligations | — (none owned by this unit) |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [02-SPEC-DOM-01-TO-03-GATEWAY-PROVIDERS-AND-MODEL-INTELLIGENCE.md](../../../teep/04-specifications/02-SPEC-DOM-01-TO-03-GATEWAY-PROVIDERS-AND-MODEL-INTELLIGENCE.md).
- Domain specification [07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md](../../../teep/04-specifications/07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W1` depends on wave(s) `W0` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/ingress/http/responses.go` |
| 2 | `internal/conversation/` |
| 3 | `internal/admin/http/conversation_handlers.go` |
| 4 | `openapi/dataplane-v1.yaml` |
| 5 | `openapi/admin-v1.yaml` |

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (2):** `conversation_items`, `conversation_threads`.

**Domain-scoped tables consumed (9):** `context_compaction_policies`, `conversation_items`, `conversation_threads`, `idempotency_records`, `logical_models`, `model_deployments`, `rag_index_bindings`, `rag_knowledge_sources`, `route_policies`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-05`, `LC-10` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `stateful_mode_disabled`, `stateful_thread_disabled` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`stateful_mode_disabled`, `stateful_thread_disabled`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 7 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/conversation/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/http/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0074`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

No assurance obligations are mapped to this unit.

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0065`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `2`, AC `7`, CTV `0`, errors `2`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

