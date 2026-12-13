---
unit_id: "TP-IMP-0100"
wave: "W4"
title: "Context Governance, Vector-Space Embedding/Rerank Fencing & Caller-ACL RAG Connectors (DOM-22 Part 2): /count_tokens, Deterministic /compact, Dimension/Model Compatibility Fence & CONTEXT_TRANSFORMER"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles: []
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0096"
  - "TP-IMP-0098"
features:
  - "FEAT-131"
  - "FEAT-132"
  - "FEAT-133"
domains:
  - "DOM-22"
br_ids:
  - "BR-131-01"
  - "BR-131-02"
  - "BR-132-01"
  - "BR-132-02"
  - "BR-133-01"
  - "BR-133-02"
brule_ids:
  - "BRULE-001"
  - "BRULE-012"
  - "BRULE-013"
  - "BRULE-016"
  - "BRULE-017"
  - "BRULE-018"
  - "BRULE-019"
  - "BRULE-025"
  - "BRULE-026"
  - "BRULE-029"
  - "BRULE-036"
  - "BRULE-042"
  - "BRULE-043"
  - "BRULE-044"
  - "BRULE-047"
ac_ids:
  - "AC-131-01"
  - "AC-131-02"
  - "AC-131-03"
  - "AC-132-01"
  - "AC-132-02"
  - "AC-132-03"
  - "AC-133-01"
  - "AC-133-02"
  - "AC-133-03"
lifecycle_ids:
  - "LC-03"
  - "LC-18"
adr_ids:
  - "ADR-CAND-08"
  - "ADR-CAND-11"
strategic_decision_ids:
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-008"
  - "ARCH-009"
nfr_ids: []
inn_ids: []
direct_sql_tables:
  - "context_compaction_policies"
  - "rag_index_bindings"
  - "rag_knowledge_sources"
migration_steps: []
ctv_ids: []
error_codes:
  - "context_window_exceeded"
  - "context_length_exceeded"
obligations: []
target_paths:
  - "internal/conversation/"
  - "internal/ingress/http/"
  - "internal/extension/port/"
  - "internal/admin/http/rag_handlers.go"
  - "openapi/admin-v1.yaml"
  - "openapi/dataplane-v1.yaml"
production_runtime_verified: false
---

# `TP-IMP-0100` — Context Governance, Vector-Space Embedding/Rerank Fencing & Caller-ACL RAG Connectors (DOM-22 Part 2): /count_tokens, Deterministic /compact, Dimension/Model Compatibility Fence & CONTEXT_TRANSFORMER

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W4` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-131..133 (BRULE-026/042, ADR-CAND-08/11): pre-flight /count_tokens & /input_tokens plus deterministic /compact context compaction (context_compaction_policies), vector-space-locked embedding & /v1/rerank dimension/model compatibility fence across providers, and BlindBroker-mediated caller-ACL CONTEXT_TRANSFORMER RAG enrichment connectors enforcing pre-egress DLP.

- **Wave context:** Wave `W4` (Dual-Stack MCP (2025 + 2026-07-28), Official LF A2A v1.0.0, Prompts, Native Evals & Governed RAG); wave exit gate is `TP-IMP-0101`. Features owned here: `FEAT-131`, `FEAT-132`, `FEAT-133`
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0101`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0101` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-131`, `FEAT-132`, `FEAT-133` |
| Domains (`DOM-*`) | `DOM-22` |
| Business requirements (`BR-*`) | `BR-131-01`, `BR-131-02`, `BR-132-01`, `BR-132-02`, `BR-133-01`, `BR-133-02` |
| Business rules (`BRULE-*`) | `BRULE-001`, `BRULE-012`, `BRULE-013`, `BRULE-016`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-025`, `BRULE-026`, `BRULE-029`, `BRULE-036`, `BRULE-042`, `BRULE-043`, `BRULE-044`, `BRULE-047` |
| Acceptance criteria (`AC-*`) | `AC-131-01`, `AC-131-02`, `AC-131-03`, `AC-132-01`, `AC-132-02`, `AC-132-03`, `AC-133-01`, `AC-133-02`, `AC-133-03` |
| Lifecycles (`LC-*`) | `LC-03`, `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-08`, `ADR-CAND-11` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-008`, `ARCH-009` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `context_window_exceeded`, `context_length_exceeded` |
| Assurance obligations | — (none owned by this unit) |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md](../../../teep/04-specifications/07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W4` depends on wave(s) `W2`, `W3` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/conversation/` |
| 2 | `internal/ingress/http/` |
| 3 | `internal/extension/port/` |
| 4 | `internal/admin/http/rag_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `openapi/dataplane-v1.yaml` |

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (3):** `context_compaction_policies`, `rag_index_bindings`, `rag_knowledge_sources`.

**Domain-scoped tables consumed (5):** `context_compaction_policies`, `conversation_items`, `conversation_threads`, `rag_index_bindings`, `rag_knowledge_sources`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-03`, `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `context_window_exceeded`, `context_length_exceeded` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Pre-egress DLP: unscanned or blocked payloads never leave the trust boundary; scanner failure fails closed.
- Blind credential brokering: credentials are never exposed to the data plane; cookie/header smuggling and slot-target mismatch fail closed.
- Failure modes are surfaced only through the canonical errors owned in §4 (`context_window_exceeded`, `context_length_exceeded`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 9 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/conversation/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/port/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/http/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0101`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

No assurance obligations are mapped to this unit.

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0096`, `TP-IMP-0098`); wave `W4` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `3`, AC `9`, CTV `0`, errors `2`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

