---
unit_id: "TP-IMP-0081"
wave: "W2"
title: "In-Boundary Encrypted StagingStore (64 KiB + 4 KiB Overlap AES-256-GCM), DLP-Scanned /v1/files Broker & Asynchronous /v1/batches / /v1/messages/batches with Durable BATCH_ESCROW (DOM-21 Part 1 — ADR-CAND-25)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles: []
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0077"
  - "TP-IMP-0078"
features:
  - "FEAT-125"
  - "FEAT-126"
domains:
  - "DOM-21"
br_ids:
  - "BR-125-01"
  - "BR-125-02"
  - "BR-125-03"
  - "BR-126-01"
  - "BR-126-02"
  - "BR-126-03"
brule_ids:
  - "BRULE-001"
  - "BRULE-002"
  - "BRULE-006"
  - "BRULE-009"
  - "BRULE-010"
  - "BRULE-011"
  - "BRULE-013"
  - "BRULE-017"
  - "BRULE-018"
  - "BRULE-019"
  - "BRULE-026"
  - "BRULE-028"
  - "BRULE-030"
  - "BRULE-033"
  - "BRULE-044"
  - "BRULE-048"
ac_ids:
  - "AC-125-01"
  - "AC-125-02"
  - "AC-125-03"
  - "AC-125-04"
  - "AC-125-05"
  - "AC-125-06"
  - "AC-126-01"
  - "AC-126-02"
  - "AC-126-03"
  - "AC-126-04"
lifecycle_ids:
  - "LC-06"
  - "LC-07"
adr_ids:
  - "ADR-CAND-08"
  - "ADR-CAND-22"
  - "ADR-CAND-25"
strategic_decision_ids:
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-017"
nfr_ids: []
inn_ids: []
direct_sql_tables:
  - "batch_job_items"
  - "batch_jobs"
  - "budget_escrows"
  - "tenant_staged_files"
migration_steps: []
ctv_ids: []
error_codes:
  - "dlp_unscanned_file_egress_blocked"
  - "quarantined_file_unusable"
obligations:
  - "TENS-T03-05"
target_paths:
  - "internal/storage/staging/"
  - "internal/ingress/files/"
  - "internal/ingress/batch/"
  - "internal/finops/ledger/"
  - "openapi/dataplane-v1.yaml"
production_runtime_verified: false
---

# `TP-IMP-0081` — In-Boundary Encrypted StagingStore (64 KiB + 4 KiB Overlap AES-256-GCM), DLP-Scanned /v1/files Broker & Asynchronous /v1/batches / /v1/messages/batches with Durable BATCH_ESCROW (DOM-21 Part 1 — ADR-CAND-25)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W2` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-125 & FEAT-126 (ADR-CAND-08/22/25, LC-06, LC-07): tenant-isolated 64 KiB + 4 KiB-overlap AES-256-GCM StagingStore with bounded disk quotas (413/429, TENS-T03-05), pre-egress DLP scanning on /v1/files (0 uninspected bytes egress; QUARANTINED_DLP wipe), and async /v1/batches & /v1/messages/batches + background responses with durable BATCH_ESCROW incurred-usage settlement (BRULE-018).

- **Wave context:** Wave `W2` (Pre-Egress Guardrails, Staged Files/Batch, Realtime/Media, HPKE Debugging & 5D Scoped WORM); wave exit gate is `TP-IMP-0084`. Features owned here: `FEAT-125`, `FEAT-126`
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0082`, `TP-IMP-0083`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0082`, `TP-IMP-0083` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-125`, `FEAT-126` |
| Domains (`DOM-*`) | `DOM-21` |
| Business requirements (`BR-*`) | `BR-125-01`, `BR-125-02`, `BR-125-03`, `BR-126-01`, `BR-126-02`, `BR-126-03` |
| Business rules (`BRULE-*`) | `BRULE-001`, `BRULE-002`, `BRULE-006`, `BRULE-009`, `BRULE-010`, `BRULE-011`, `BRULE-013`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-026`, `BRULE-028`, `BRULE-030`, `BRULE-033`, `BRULE-044`, `BRULE-048` |
| Acceptance criteria (`AC-*`) | `AC-125-01`, `AC-125-02`, `AC-125-03`, `AC-125-04`, `AC-125-05`, `AC-125-06`, `AC-126-01`, `AC-126-02`, `AC-126-03`, `AC-126-04` |
| Lifecycles (`LC-*`) | `LC-06`, `LC-07` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-08`, `ADR-CAND-22`, `ADR-CAND-25` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-017` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `dlp_unscanned_file_egress_blocked`, `quarantined_file_unusable` |
| Assurance obligations | `TENS-T03-05` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md](../../../teep/04-specifications/07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W2` depends on wave(s) `W1` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/storage/staging/` |
| 2 | `internal/ingress/files/` |
| 3 | `internal/ingress/batch/` |
| 4 | `internal/finops/ledger/` |
| 5 | `openapi/dataplane-v1.yaml` |

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (4):** `batch_job_items`, `batch_jobs`, `budget_escrows`, `tenant_staged_files`.

**Domain-scoped tables consumed (5):** `batch_job_items`, `batch_jobs`, `media_async_jobs`, `realtime_sessions`, `tenant_staged_files`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-06`, `LC-07` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `dlp_unscanned_file_egress_blocked`, `quarantined_file_unusable` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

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
- Failure modes are surfaced only through the canonical errors owned in §4 (`dlp_unscanned_file_egress_blocked`, `quarantined_file_unusable`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 10 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/finops/ledger/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/batch/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/files/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/storage/staging/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0084`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `TENS-T03-05` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0077`, `TP-IMP-0078`); wave `W2` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `2`, AC `10`, CTV `0`, errors `2`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

