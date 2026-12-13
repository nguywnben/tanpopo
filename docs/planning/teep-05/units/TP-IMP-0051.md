---
unit_id: "TP-IMP-0051"
wave: "W0"
title: "Dual-Engine Storage Kernel Part 2 (Steps 4-8: SQLite 0031..0035 / PG 0011..0015): 129-Table Expand-Only Parity, PartitionManager FORCE RLS, tools/spikes Sync & Live FND-011 --db-parity Gate Activation"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Platform & Release"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0050"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-08"
  - "ADR-CAND-12"
  - "ADR-CAND-21"
  - "ADR-CAND-22"
  - "ADR-CAND-25"
  - "ADR-CAND-26A"
  - "ADR-CAND-26B"
strategic_decision_ids: []
arch_ids:
  - "ARCH-005"
  - "ARCH-010"
  - "ARCH-011"
nfr_ids:
  - "NFR-005"
  - "NFR-016"
inn_ids: []
direct_sql_tables:
  - "a2a_push_configs"
  - "audit_chain_heads"
  - "audit_partition_seals"
  - "backup_verification_runs"
  - "batch_job_items"
  - "batch_jobs"
  - "budget_escrows"
  - "budget_lease_allocations"
  - "catalog_price_quarantines"
  - "causal_trees"
  - "chaos_drill_receipts"
  - "config_entity_revisions"
  - "config_jcs_blobs"
  - "config_workspace_revisions"
  - "context_compaction_policies"
  - "conversation_items"
  - "conversation_threads"
  - "cost_anomalies"
  - "eval_case_results"
  - "eval_cases"
  - "eval_runs"
  - "eval_suites"
  - "extension_ui_descriptors"
  - "finops_period_seals"
  - "fleet_directive_watermarks"
  - "fleet_directives"
  - "fleet_promotions"
  - "fleet_spoke_binding"
  - "fleet_spokes"
  - "incident_dossiers"
  - "invoice_reconciliation_imports"
  - "invoice_variance_lines"
  - "mcp_drift_reports"
  - "mcp_sessions"
  - "mcp_tool_pins"
  - "media_async_jobs"
  - "model_intelligence_packs"
  - "notification_preferences"
  - "notifications_inbox"
  - "prompt_aliases"
  - "prompt_templates"
  - "prompt_versions"
  - "ptu_capacity_commitments"
  - "rag_index_bindings"
  - "rag_knowledge_sources"
  - "rate_card_tiers"
  - "rate_card_versions"
  - "realtime_sessions"
  - "regional_cells"
  - "rollup_watermarks"
  - "security_advisories"
  - "semantic_cache_namespaces"
  - "solution_pack_deployments"
  - "system_preambles"
  - "tenant_staged_files"
migration_steps:
  - "SQLite 0031..0035"
  - "PG 0011..0015"
ctv_ids: []
error_codes: []
obligations:
  - "FND-011"
  - "DEF-086"
target_paths:
  - "internal/storage/postgres/partition_manager.go"
  - "scripts/ci/check.go"
  - "tools/spikes/"
  - "db/migrations/sqlite/0031_rate_cards_v3_and_uint128_finops.sql"
  - "db/migrations/sqlite/0032_files_batch_realtime_media_threads_rag.sql"
  - "db/migrations/sqlite/0033_mcp_dual_stack_lf_a2a_prompts_evals.sql"
  - "db/migrations/sqlite/0034_extensions_ui_audit_seals_notifications.sql"
  - "db/migrations/sqlite/0035_revisions_cells_chaos_advisories_fleet.sql"
  - "db/migrations/postgres/0011_rate_cards_v3_and_uint128_finops.sql"
  - "db/migrations/postgres/0012_files_batch_realtime_media_threads_rag.sql"
  - "db/migrations/postgres/0013_mcp_dual_stack_lf_a2a_prompts_evals.sql"
  - "db/migrations/postgres/0014_extensions_ui_audit_seals_notifications.sql"
  - "db/migrations/postgres/0015_revisions_cells_chaos_advisories_fleet.sql"
  - "db/spec-check/"
production_runtime_verified: false
---

# `TP-IMP-0051` — Dual-Engine Storage Kernel Part 2 (Steps 4-8: SQLite 0031..0035 / PG 0011..0015): 129-Table Expand-Only Parity, PartitionManager FORCE RLS, tools/spikes Sync & Live FND-011 --db-parity Gate Activation

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W0` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Materializes expand-only Migrations Steps 4-8 (Groups G3-G8) in strict DOC-09 §4 numbering using --tanpopo:no-tx rebuilds where needed, updates db/spec-check/ + tools/spikes/ schema contract tests (with witness_*_digest values), wires internal/storage/postgres/partition_manager.go automatic child-partition FORCE RLS + zero-DELETE grants, preserves RC9 N-1 compatibility (a2a_tasks.state widened to RC9+TASK_STATE_* until W4 contraction 0036/0016; *_picos dual-write defaults until W1 FinOps cutover), and activates live check.go --db-parity (129 == 129 tables, 1,776 columns).

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: none (infrastructure/gate unit)
- **Secondary roles:** `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0054`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0054` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-08`, `ADR-CAND-12`, `ADR-CAND-21`, `ADR-CAND-22`, `ADR-CAND-25`, `ADR-CAND-26A`, `ADR-CAND-26B` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-005`, `ARCH-010`, `ARCH-011` |
| Non-functional requirements (`NFR-*`) | `NFR-005`, `NFR-016` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `FND-011`, `DEF-086` |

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
| 1 | `internal/storage/postgres/partition_manager.go` |
| 2 | `scripts/ci/check.go` |
| 3 | `tools/spikes/` |
| 4 | `db/migrations/sqlite/0031_rate_cards_v3_and_uint128_finops.sql` |
| 5 | `db/migrations/sqlite/0032_files_batch_realtime_media_threads_rag.sql` |
| 6 | `db/migrations/sqlite/0033_mcp_dual_stack_lf_a2a_prompts_evals.sql` |
| 7 | `db/migrations/sqlite/0034_extensions_ui_audit_seals_notifications.sql` |
| 8 | `db/migrations/sqlite/0035_revisions_cells_chaos_advisories_fleet.sql` |
| 9 | `db/migrations/postgres/0011_rate_cards_v3_and_uint128_finops.sql` |
| 10 | `db/migrations/postgres/0012_files_batch_realtime_media_threads_rag.sql` |
| 11 | `db/migrations/postgres/0013_mcp_dual_stack_lf_a2a_prompts_evals.sql` |
| 12 | `db/migrations/postgres/0014_extensions_ui_audit_seals_notifications.sql` |
| 13 | `db/migrations/postgres/0015_revisions_cells_chaos_advisories_fleet.sql` |
| 14 | `db/spec-check/` |

**Migration files:** `SQLite 0031..0035`, `PG 0011..0015` — expand-only until the W4 contraction in `TP-IMP-0097` (see §4 and [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](../02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md)).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (55):** `a2a_push_configs`, `audit_chain_heads`, `audit_partition_seals`, `backup_verification_runs`, `batch_job_items`, `batch_jobs`, `budget_escrows`, `budget_lease_allocations`, `catalog_price_quarantines`, `causal_trees`, `chaos_drill_receipts`, `config_entity_revisions`, `config_jcs_blobs`, `config_workspace_revisions`, `context_compaction_policies`, `conversation_items`, `conversation_threads`, `cost_anomalies`, `eval_case_results`, `eval_cases`, `eval_runs`, `eval_suites`, `extension_ui_descriptors`, `finops_period_seals`, `fleet_directive_watermarks`, `fleet_directives`, `fleet_promotions`, `fleet_spoke_binding`, `fleet_spokes`, `incident_dossiers`, `invoice_reconciliation_imports`, `invoice_variance_lines`, `mcp_drift_reports`, `mcp_sessions`, `mcp_tool_pins`, `media_async_jobs`, `model_intelligence_packs`, `notification_preferences`, `notifications_inbox`, `prompt_aliases`, `prompt_templates`, `prompt_versions`, `ptu_capacity_commitments`, `rag_index_bindings`, `rag_knowledge_sources`, `rate_card_tiers`, `rate_card_versions`, `realtime_sessions`, `regional_cells`, `rollup_watermarks`, `security_advisories`, `semantic_cache_namespaces`, `solution_pack_deployments`, `system_preambles`, `tenant_staged_files`.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** none — existing error surface is reused unchanged.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- A2A trust boundary: delegation depth and sub-budget limits are enforced; terminal tasks reject further transitions.
- Failure modes are surfaced only through the canonical errors owned in §4; audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/storage/postgres/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0058`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-011` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-086` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0050`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** migrations are expand-only and reversible in reverse step order (the A2A contraction in `TP-IMP-0097` is explicitly reversible); rollback never resurrects tombstoned state and re-runs `--db-parity` after restore.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

