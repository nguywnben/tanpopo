---
unit_id: "TP-IMP-0050"
wave: "W0"
title: "Dual-Engine Storage Kernel Part 1 (Steps 1-3: SQLite 0028..0030 / PG 0008..0010): --tanpopo:no-tx Runner, SCHEMA public->tanpopo Upgrade, 5-Role Bootstrap, 16 Definers, In-DB Ed25519 & 3-Pool Port"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Platform & Release"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0049"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-12"
  - "ADR-CAND-24"
  - "ADR-CAND-27"
strategic_decision_ids: []
arch_ids:
  - "ARCH-005"
  - "ARCH-010"
  - "ARCH-011"
nfr_ids:
  - "NFR-002"
  - "NFR-005"
  - "NFR-009"
inn_ids: []
direct_sql_tables:
  - "admin_api_tokens"
  - "admin_sessions"
  - "data_classification_policies"
  - "enterprises"
  - "environments"
  - "hpke_debug_capsules"
  - "idp_federations"
  - "legal_hold_custodians"
  - "legal_hold_matters"
  - "member_enrollment_tokens"
  - "mfa_enrollments"
  - "migration_principal_lineage"
  - "org_encryption_keys"
  - "org_units"
  - "organizations"
  - "principal_login_directory"
  - "principals"
  - "project_encryption_keys"
  - "projects"
  - "role_bindings"
  - "scim_tokens"
  - "secret_credentials"
  - "subject_privacy_salts"
  - "tombstone_witness_entries"
  - "vault_kek_registry"
  - "vault_key_generations"
  - "vault_pending_shred_cleanups"
  - "vault_shred_requests"
  - "virtual_keys"
  - "wif_trust_policies"
migration_steps:
  - "SQLite 0028..0030"
  - "PG 0008..0010"
ctv_ids:
  - "CTV-RLS-01"
  - "CTV-RLS-02"
  - "CTV-RLS-03"
  - "CTV-RLS-04"
  - "CTV-RLS-05"
  - "CTV-RLS-06"
  - "CTV-RLS-07"
  - "CTV-SEC-01"
  - "CTV-SEC-02"
  - "CTV-SEC-04"
  - "CTV-SEC-07"
  - "CTV-SEC-08"
  - "CTV-WIT-07"
  - "CTV-WIT-08"
  - "CTV-WIT-09"
  - "CTV-WIT-10"
  - "CTV-WIT-11"
  - "CTV-WIT-12"
  - "CTV-WIT-13"
  - "CTV-WIT-14"
error_codes:
  - "restore_tombstone_witness_invalid"
obligations:
  - "FND-001"
  - "FND-002"
  - "DEF-081"
target_paths:
  - "internal/storage/port/"
  - "internal/storage/sqlite/"
  - "internal/storage/postgres/"
  - "internal/storage/migrate/"
  - "internal/iam/bootstrap/"
  - ".github/workflows/ci.yml"
  - "db/migrations/sqlite/0028_schema_roles_definer_and_hot_indexes.sql"
  - "db/migrations/sqlite/0029_system_operator_lineage_and_iam.sql"
  - "db/migrations/sqlite/0030_vault_kek_privacy_worm_and_witness.sql"
  - "db/migrations/postgres/0008_schema_roles_definer_and_hot_indexes.sql"
  - "db/migrations/postgres/0009_system_operator_lineage_and_iam.sql"
  - "db/migrations/postgres/0010_vault_kek_privacy_worm_and_witness.sql"
production_runtime_verified: false
---

# `TP-IMP-0050` — Dual-Engine Storage Kernel Part 1 (Steps 1-3: SQLite 0028..0030 / PG 0008..0010): --tanpopo:no-tx Runner, SCHEMA public->tanpopo Upgrade, 5-Role Bootstrap, 16 Definers, In-DB Ed25519 & 3-Pool Port

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W0` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Adds -- tanpopo:no-tx execution mode to both internal/storage/migrate/migrate.go (supporting SQLite PRAGMA foreign_keys=OFF table rebuilds + PRAGMA foreign_key_check outside transactions) and internal/storage/postgres/driver.go (supporting CREATE INDEX CONCURRENTLY); adds superuser role-bootstrap command + CI Stage 2 5-role provisioning & idempotent RC9 SCHEMA public -> SCHEMA tanpopo migration; implements 3-pool storage/port split, SQLite reader/writer micro-batcher (ARCH-005), 16 hardened tanpopo_definer functions + private bounded PL/pgSQL RFC 8032 Ed25519 + db_unix_now_ms(), Migrations Steps 1-3 (G1-G2), and witness_org_digest / witness_project_digest population across all RC9 org/project insert callers.

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: none (infrastructure/gate unit)
- **Secondary roles:** `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0051`, `TP-IMP-0052`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0051`, `TP-IMP-0052` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-12`, `ADR-CAND-24`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-005`, `ARCH-010`, `ARCH-011` |
| Non-functional requirements (`NFR-*`) | `NFR-002`, `NFR-005`, `NFR-009` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | `CTV-RLS-01`, `CTV-RLS-02`, `CTV-RLS-03`, `CTV-RLS-04`, `CTV-RLS-05`, `CTV-RLS-06`, `CTV-RLS-07`, `CTV-SEC-01`, `CTV-SEC-02`, `CTV-SEC-04`, `CTV-SEC-07`, `CTV-SEC-08`, `CTV-WIT-07`, `CTV-WIT-08`, `CTV-WIT-09`, `CTV-WIT-10`, `CTV-WIT-11`, `CTV-WIT-12`, `CTV-WIT-13`, `CTV-WIT-14` |
| Canonical errors | `restore_tombstone_witness_invalid` |
| Assurance obligations | `FND-001`, `FND-002`, `DEF-081` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Migration sequence: [09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md](../../../teep/04-specifications/09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md) §4 (Steps 1–8, `SQLite 0028..0035` / `PostgreSQL 0008..0015`).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W0` depends on wave(s) the frozen RC9 baseline (`TP-IMP-0046`) per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/storage/port/` |
| 2 | `internal/storage/sqlite/` |
| 3 | `internal/storage/postgres/` |
| 4 | `internal/storage/migrate/` |
| 5 | `internal/iam/bootstrap/` |
| 6 | `.github/workflows/ci.yml` |
| 7 | `db/migrations/sqlite/0028_schema_roles_definer_and_hot_indexes.sql` |
| 8 | `db/migrations/sqlite/0029_system_operator_lineage_and_iam.sql` |
| 9 | `db/migrations/sqlite/0030_vault_kek_privacy_worm_and_witness.sql` |
| 10 | `db/migrations/postgres/0008_schema_roles_definer_and_hot_indexes.sql` |
| 11 | `db/migrations/postgres/0009_system_operator_lineage_and_iam.sql` |
| 12 | `db/migrations/postgres/0010_vault_kek_privacy_worm_and_witness.sql` |

**Migration files:** `SQLite 0028..0030`, `PG 0008..0010` — expand-only until the W4 contraction in `TP-IMP-0097` (see §4 and [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](../02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md)).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (30):** `admin_api_tokens`, `admin_sessions`, `data_classification_policies`, `enterprises`, `environments`, `hpke_debug_capsules`, `idp_federations`, `legal_hold_custodians`, `legal_hold_matters`, `member_enrollment_tokens`, `mfa_enrollments`, `migration_principal_lineage`, `org_encryption_keys`, `org_units`, `organizations`, `principal_login_directory`, `principals`, `project_encryption_keys`, `projects`, `role_bindings`, `scim_tokens`, `secret_credentials`, `subject_privacy_salts`, `tombstone_witness_entries`, `vault_kek_registry`, `vault_key_generations`, `vault_pending_shred_cleanups`, `vault_shred_requests`, `virtual_keys`, `wif_trust_policies`.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** `restore_tombstone_witness_invalid` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`restore_tombstone_witness_invalid`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 20 — `CTV-RLS-01`, `CTV-RLS-02`, `CTV-RLS-03`, `CTV-RLS-04`, `CTV-RLS-05`, `CTV-RLS-06`, `CTV-RLS-07`, `CTV-SEC-01`, `CTV-SEC-02`, `CTV-SEC-04`, `CTV-SEC-07`, `CTV-SEC-08`, `CTV-WIT-07`, `CTV-WIT-08`, `CTV-WIT-09`, `CTV-WIT-10`, `CTV-WIT-11`, `CTV-WIT-12`, `CTV-WIT-13`, `CTV-WIT-14`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/bootstrap/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/storage/migrate/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/storage/port/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/storage/postgres/...` (plus 1 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0058`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-001` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-002` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-081` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0049`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `20`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** migrations are expand-only and reversible in reverse step order (the A2A contraction in `TP-IMP-0097` is explicitly reversible); rollback never resurrects tombstoned state and re-runs `--db-parity` after restore.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

