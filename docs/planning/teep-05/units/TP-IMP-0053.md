---
unit_id: "TP-IMP-0053"
wave: "W0"
title: "Incremental ConfigSnapshot Epoch-Delta Hydration (ARCH-006), Pooled BlindHostCredentialBroker (ARCH-004), Audit Chain Heads & Atomic 4-Tier Emergency Kill-Switch / Global Quarantine"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles: []
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0051"
  - "TP-IMP-0052"
features:
  - "FEAT-058"
domains:
  - "DOM-09"
br_ids:
  - "BR-058-01"
  - "BR-058-02"
  - "BR-058-03"
brule_ids:
  - "BRULE-018"
  - "BRULE-028"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-048"
  - "BRULE-051"
ac_ids:
  - "AC-058-01"
  - "AC-058-02"
  - "AC-058-03"
lifecycle_ids:
  - "LC-18"
adr_ids:
  - "ADR-CAND-12"
strategic_decision_ids:
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-004"
  - "ARCH-006"
  - "ARCH-008"
  - "ARCH-010"
  - "ARCH-011"
  - "ARCH-016"
nfr_ids:
  - "NFR-001"
  - "NFR-003"
  - "NFR-009"
inn_ids: []
direct_sql_tables:
  - "audit_chain_heads"
  - "audit_events"
  - "config_changelog"
  - "emergency_kill_switches"
  - "extension_installations"
  - "webhook_event_outbox"
migration_steps: []
ctv_ids: []
error_codes:
  - "blind_broker_cookie_header_forbidden"
  - "forbidden_outbound_header"
  - "credential_slot_target_mismatch"
  - "quarantined_direct_enable_forbidden"
obligations:
  - "FND-002"
  - "FND-008"
  - "FND-009"
  - "DEF-081"
  - "DEF-082"
  - "HYP-NFR-009"
target_paths:
  - "internal/config/snapshot/"
  - "internal/security/broker/"
  - "internal/security/audit/"
  - "internal/security/killswitch/"
  - "internal/cluster/valkey/"
  - "internal/admin/http/killswitch_handlers.go"
  - "openapi/admin-v1.yaml"
  - "cmd/tanpopo/serve.go"
production_runtime_verified: false
---

# `TP-IMP-0053` — Incremental ConfigSnapshot Epoch-Delta Hydration (ARCH-006), Pooled BlindHostCredentialBroker (ARCH-004), Audit Chain Heads & Atomic 4-Tier Emergency Kill-Switch / Global Quarantine

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W0` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-058: replaces O(N_orgs) full snapshot reload with incremental config_changelog delta hydration (ARCH-006), replaces per-call DisableKeepAlives with (org, conn, policy_digest, epoch)-keyed HTTP/2 transport pools (ARCH-004) enforcing DEC-004 cookie/smuggling/slot-pin guards, introduces O(1) audit_chain_heads (FND-002), collapses global extension quarantine into 1 atomic TX + immediate Valkey broadcast (FND-008) keeping QUARANTINED state across kill-switch clear (DEF-082), and deduplicates quarantine outbox emission + restores ORG_OWNER webhook RBAC (FND-009).

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: `FEAT-058`
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0054`, `TP-IMP-0056`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0054`, `TP-IMP-0056` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-058` |
| Domains (`DOM-*`) | `DOM-09` |
| Business requirements (`BR-*`) | `BR-058-01`, `BR-058-02`, `BR-058-03` |
| Business rules (`BRULE-*`) | `BRULE-018`, `BRULE-028`, `BRULE-030`, `BRULE-031`, `BRULE-048`, `BRULE-051` |
| Acceptance criteria (`AC-*`) | `AC-058-01`, `AC-058-02`, `AC-058-03` |
| Lifecycles (`LC-*`) | `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-12` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-004`, `ARCH-006`, `ARCH-008`, `ARCH-010`, `ARCH-011`, `ARCH-016` |
| Non-functional requirements (`NFR-*`) | `NFR-001`, `NFR-003`, `NFR-009` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `blind_broker_cookie_header_forbidden`, `forbidden_outbound_header`, `credential_slot_target_mismatch`, `quarantined_direct_enable_forbidden` |
| Assurance obligations | `FND-002`, `FND-008`, `FND-009`, `DEF-081`, `DEF-082`, `HYP-NFR-009` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md](../../../teep/04-specifications/04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W0` depends on wave(s) the frozen RC9 baseline (`TP-IMP-0046`) per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/config/snapshot/` |
| 2 | `internal/security/broker/` |
| 3 | `internal/security/audit/` |
| 4 | `internal/security/killswitch/` |
| 5 | `internal/cluster/valkey/` |
| 6 | `internal/admin/http/killswitch_handlers.go` |
| 7 | `openapi/admin-v1.yaml` |
| 8 | `cmd/tanpopo/serve.go` |

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (6):** `audit_chain_heads`, `audit_events`, `config_changelog`, `emergency_kill_switches`, `extension_installations`, `webhook_event_outbox`.

**Domain-scoped tables consumed (6):** `emergency_kill_switches`, `org_encryption_keys`, `project_encryption_keys`, `secret_credentials`, `vault_kek_registry`, `vault_key_generations`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `blind_broker_cookie_header_forbidden`, `forbidden_outbound_header`, `credential_slot_target_mismatch`, `quarantined_direct_enable_forbidden` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Blind credential brokering: credentials are never exposed to the data plane; cookie/header smuggling and slot-target mismatch fail closed.
- Failure modes are surfaced only through the canonical errors owned in §4 (`blind_broker_cookie_header_forbidden`, `forbidden_outbound_header`, `credential_slot_target_mismatch`, `quarantined_direct_enable_forbidden`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 3 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./cmd/tanpopo/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/cluster/valkey/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/config/snapshot/...` (plus 3 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0058`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-002` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-008` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-009` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-081` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-082` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `HYP-NFR-009` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0051`, `TP-IMP-0052`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `1`, AC `3`, CTV `0`, errors `4`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

