---
unit_id: "TP-IMP-0097"
wave: "W4"
title: "Official Linux Foundation A2A v1.0.0 Clean Cutover, Reversible RC9 Migration (SQLite 0036 / PG 0016 Contraction), SM-09 Non-Zero Sub-Budget Carving (DEF-085), Push Notifications & Cross-Plane Causal Lineage Trees (DOM-13)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0095"
features:
  - "FEAT-083"
  - "FEAT-084"
  - "FEAT-085"
  - "FEAT-086"
  - "FEAT-087"
domains:
  - "DOM-13"
br_ids:
  - "BR-083-01"
  - "BR-083-02"
  - "BR-083-03"
  - "BR-084-01"
  - "BR-084-02"
  - "BR-085-01"
  - "BR-085-02"
  - "BR-085-03"
  - "BR-086-01"
  - "BR-086-02"
  - "BR-087-01"
  - "BR-087-02"
  - "BR-087-03"
brule_ids:
  - "BRULE-004"
  - "BRULE-017"
  - "BRULE-018"
  - "BRULE-019"
  - "BRULE-020"
  - "BRULE-025"
  - "BRULE-026"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-036"
  - "BRULE-039"
  - "BRULE-040"
  - "BRULE-044"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-051"
  - "BRULE-053"
ac_ids:
  - "AC-083-01"
  - "AC-083-02"
  - "AC-083-03"
  - "AC-084-01"
  - "AC-084-02"
  - "AC-084-03"
  - "AC-085-01"
  - "AC-085-02"
  - "AC-085-03"
  - "AC-086-01"
  - "AC-086-02"
  - "AC-086-03"
  - "AC-087-01"
  - "AC-087-02"
  - "AC-087-03"
lifecycle_ids:
  - "LC-15"
  - "LC-19"
adr_ids:
  - "ADR-CAND-22"
  - "ADR-CAND-26A"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-05"
arch_ids:
  - "ARCH-004"
  - "ARCH-008"
  - "ARCH-009"
  - "ARCH-013"
  - "ARCH-016"
nfr_ids: []
inn_ids:
  - "INN-10"
direct_sql_tables:
  - "a2a_push_configs"
  - "a2a_tasks"
  - "agent_endpoints"
  - "budget_escrows"
  - "causal_trees"
migration_steps:
  - "SQLite 0036 (W4 Contract)"
  - "PG 0016 (W4 Contract)"
ctv_ids:
  - "CTV-A2A-01"
  - "CTV-A2A-02"
error_codes:
  - "a2a_pre_ga_endpoint_retired"
  - "a2a_version_not_supported"
  - "delegation_depth_exceeded"
  - "zero_sub_budget_hold_forbidden"
  - "a2a_task_already_terminal"
obligations:
  - "DEF-085"
  - "RR-013"
target_paths:
  - "internal/ingress/a2a/"
  - "db/migrations/sqlite/0036_a2a_lf_v1_state_contract.sql"
  - "db/migrations/postgres/0016_a2a_lf_v1_state_contract.sql"
  - "internal/admin/http/a2a_handlers.go"
  - "openapi/admin-v1.yaml"
  - "openapi/dataplane-v1.yaml"
  - "web/console/src/pages/agents/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0097` — Official Linux Foundation A2A v1.0.0 Clean Cutover, Reversible RC9 Migration (SQLite 0036 / PG 0016 Contraction), SM-09 Non-Zero Sub-Budget Carving (DEF-085), Push Notifications & Cross-Plane Causal Lineage Trees (DOM-13)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W4` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-083..087 (ADR-CAND-26A, LC-15, BRULE-040): replaces experimental RC9 /a2a/tasks & /.well-known/agent.json with 410 a2a_pre_ga_endpoint_retired (CTV-A2A-01) and Official Linux Foundation A2A v1.0.0 signed Agent Cards + event-driven streaming, executes reversible RC9 row migration & contracts a2a_tasks.state strictly to TASK_STATE_* (0036/0016), enforces hop<=5 + cycle rejection + non-zero sub-budget holds (CTV-A2A-02, DEF-085), SSRF-guarded push notifications, and cross-plane (LLM+MCP+A2A) X-Tanpopo-Trace-Root causal trees with 1-click swarm containment & multi-hop cancel propagation (RR-013).

- **Wave context:** Wave `W4` (Dual-Stack MCP (2025 + 2026-07-28), Official LF A2A v1.0.0, Prompts, Native Evals & Governed RAG); wave exit gate is `TP-IMP-0101`. Features owned here: `FEAT-083`, `FEAT-084`, `FEAT-085`, `FEAT-086`, `FEAT-087`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0101`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0101` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-083`, `FEAT-084`, `FEAT-085`, `FEAT-086`, `FEAT-087` |
| Domains (`DOM-*`) | `DOM-13` |
| Business requirements (`BR-*`) | `BR-083-01`, `BR-083-02`, `BR-083-03`, `BR-084-01`, `BR-084-02`, `BR-085-01`, `BR-085-02`, `BR-085-03`, `BR-086-01`, `BR-086-02`, `BR-087-01`, `BR-087-02`, `BR-087-03` |
| Business rules (`BRULE-*`) | `BRULE-004`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-025`, `BRULE-026`, `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-036`, `BRULE-039`, `BRULE-040`, `BRULE-044`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-051`, `BRULE-053` |
| Acceptance criteria (`AC-*`) | `AC-083-01`, `AC-083-02`, `AC-083-03`, `AC-084-01`, `AC-084-02`, `AC-084-03`, `AC-085-01`, `AC-085-02`, `AC-085-03`, `AC-086-01`, `AC-086-02`, `AC-086-03`, `AC-087-01`, `AC-087-02`, `AC-087-03` |
| Lifecycles (`LC-*`) | `LC-15`, `LC-19` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-22`, `ADR-CAND-26A` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-05` |
| Architecture enablers (`ARCH-*`) | `ARCH-004`, `ARCH-008`, `ARCH-009`, `ARCH-013`, `ARCH-016` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | `INN-10` |
| Conformance vectors (`CTV-*`) | `CTV-A2A-01`, `CTV-A2A-02` |
| Canonical errors | `a2a_pre_ga_endpoint_retired`, `a2a_version_not_supported`, `delegation_depth_exceeded`, `zero_sub_budget_hold_forbidden`, `a2a_task_already_terminal` |
| Assurance obligations | `DEF-085`, `RR-013` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [05-SPEC-DOM-12-TO-15-MCP-A2A-PROMPTS-AND-EVALUATIONS.md](../../../teep/04-specifications/05-SPEC-DOM-12-TO-15-MCP-A2A-PROMPTS-AND-EVALUATIONS.md).
- Migration sequence: [09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md](../../../teep/04-specifications/09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md) §4 (Steps 1–8, `SQLite 0028..0035` / `PostgreSQL 0008..0015`).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W4` depends on wave(s) `W2`, `W3` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/ingress/a2a/` |
| 2 | `db/migrations/sqlite/0036_a2a_lf_v1_state_contract.sql` |
| 3 | `db/migrations/postgres/0016_a2a_lf_v1_state_contract.sql` |
| 4 | `internal/admin/http/a2a_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `openapi/dataplane-v1.yaml` |
| 7 | `web/console/src/pages/agents/` |
| 8 | `web/console/src/i18n/` |
| 9 | `internal/webui/dist/` |

**Migration files:** `SQLite 0036 (W4 Contract)`, `PG 0016 (W4 Contract)` — expand-only until the W4 contraction in `TP-IMP-0097` (see §4 and [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](../02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md)).

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/agents/` (A2A) |
| TDS Layer 4 patterns | `StatusLabel`, `StackedResponsiveTable`, `PermissionBoundary`, `TraceWaterfall` (causal trees) |
| TDS Layer 3 primitives | `PicoAmountDisplay` (sub-budgets), `Dialog`, `Select`, `TextInput`, `Banner` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `agents.*`, `a2a.*` (existing catalog namespace retained); enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned |

- Task states render the full widened set (RC9 + `TASK_STATE_*`) via `tEnum` until the W4 contraction lands in this unit; terminal states are read-only labels and `a2a_task_already_terminal` denials explain the race instead of refreshing silently.
- Causal lineage trees reuse `TraceWaterfall` tree mode (keyboard navigable); sub-budget carve-outs show parent/child pico amounts with zero-sub-budget denials (`zero_sub_budget_hold_forbidden`) as inline form errors.
- Agent Card viewer shows signed-card metadata (endpoint, capabilities, expiry) in `MetadataList`; retired pre-GA endpoints surface the `410` migration notice copy from the catalog.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (5):** `a2a_push_configs`, `a2a_tasks`, `agent_endpoints`, `budget_escrows`, `causal_trees`.

**Domain-scoped tables consumed (4):** `a2a_push_configs`, `a2a_tasks`, `agent_endpoints`, `causal_trees`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-15`, `LC-19` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `a2a_pre_ga_endpoint_retired`, `a2a_version_not_supported`, `delegation_depth_exceeded`, `zero_sub_budget_hold_forbidden`, `a2a_task_already_terminal` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- MCP trust boundary: schema drift quarantines the tool; header/method mismatch is denied before dispatch.
- A2A trust boundary: delegation depth and sub-budget limits are enforced; terminal tasks reject further transitions.
- Egress SSRF guard: outbound connections use injected SSRF-guarded clients only; blocked destinations fail closed.
- Failure modes are surfaced only through the canonical errors owned in §4 (`a2a_pre_ga_endpoint_retired`, `a2a_version_not_supported`, `delegation_depth_exceeded`, `zero_sub_budget_hold_forbidden`, `a2a_task_already_terminal`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 15 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 2 — `CTV-A2A-01`, `CTV-A2A-02`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/a2a/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/webui/dist/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0101`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `DEF-085` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-013` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0095`); wave `W4` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `5`, AC `15`, CTV `2`, errors `5`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** migrations are expand-only and reversible in reverse step order (the A2A contraction in `TP-IMP-0097` is explicitly reversible); rollback never resurrects tombstoned state and re-runs `--db-parity` after restore.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

