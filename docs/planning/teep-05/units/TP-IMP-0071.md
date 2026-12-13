---
unit_id: "TP-IMP-0071"
wave: "W1"
title: "Uint128Pico FinOps Admission & Lease Conservation (DOM-06 Part 1): Epoch-Fenced Budget Leases, EXPIRED_UNCERTAIN_QUARANTINED Recovery, valkey_run_id Failover Fencing, Hierarchical Budgets & Tiered Pricing"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0063"
  - "TP-IMP-0070"
features:
  - "FEAT-037"
  - "FEAT-038"
  - "FEAT-040"
domains:
  - "DOM-06"
br_ids:
  - "BR-037-01"
  - "BR-037-02"
  - "BR-037-03"
  - "BR-038-01"
  - "BR-038-02"
  - "BR-038-03"
  - "BR-040-01"
  - "BR-040-02"
  - "BR-040-03"
brule_ids:
  - "BRULE-006"
  - "BRULE-007"
  - "BRULE-010"
  - "BRULE-017"
  - "BRULE-018"
  - "BRULE-019"
  - "BRULE-020"
  - "BRULE-023"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-033"
  - "BRULE-034"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-052"
  - "BRULE-053"
  - "BRULE-060"
ac_ids:
  - "AC-037-01"
  - "AC-037-02"
  - "AC-037-03"
  - "AC-037-04"
  - "AC-038-01"
  - "AC-038-02"
  - "AC-038-03"
  - "AC-040-01"
  - "AC-040-02"
  - "AC-040-03"
lifecycle_ids:
  - "LC-02"
  - "LC-05"
adr_ids:
  - "ADR-CAND-08"
  - "ADR-CAND-22"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-002"
  - "ARCH-003"
  - "ARCH-005"
  - "ARCH-013"
nfr_ids:
  - "NFR-001"
  - "NFR-002"
  - "NFR-006"
inn_ids:
  - "INN-06"
direct_sql_tables:
  - "budget_escrows"
  - "budget_lease_allocations"
  - "budget_ledgers"
  - "budget_reservation_ledgers"
  - "budget_reservations"
  - "cost_anomalies"
  - "usage_settlements"
  - "valkey_hold_checkpoints"
migration_steps: []
ctv_ids:
  - "CTV-LSE-01"
  - "CTV-LSE-02"
  - "CTV-LSE-03"
  - "CTV-LSE-04"
error_codes:
  - "project_budget_exceeded"
  - "stale_budget_lease_fencing_epoch"
  - "valkey_run_id_changed_fenced"
  - "post_dispatch_escrow_release_forbidden"
obligations:
  - "COND-PO-03"
  - "RR-010"
  - "TENS-T03-01"
target_paths:
  - "internal/finops/ledger/"
  - "internal/finops/pricing/"
  - "internal/cluster/valkey/"
  - "internal/admin/http/finops_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/finops/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0071` — Uint128Pico FinOps Admission & Lease Conservation (DOM-06 Part 1): Epoch-Fenced Budget Leases, EXPIRED_UNCERTAIN_QUARANTINED Recovery, valkey_run_id Failover Fencing, Hierarchical Budgets & Tiered Pricing

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W1` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-037, FEAT-038, FEAT-040 (ADR-CAND-08/22, LC-05): full Uint128Pico two-phase reservation & streaming delta holds, epoch-fenced pod/Valkey budget leases with EXPIRED_UNCERTAIN_QUARANTINED recovery, valkey_run_id failover fencing (CTV-LSE-01..04), NegativeCarryover conservation, hierarchical multi-scope budgets with burn-rate forecasting & delete lifecycle, and conditional multi-tier pricing.

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: `FEAT-037`, `FEAT-038`, `FEAT-040`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0072`, `TP-IMP-0073`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0072`, `TP-IMP-0073` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-037`, `FEAT-038`, `FEAT-040` |
| Domains (`DOM-*`) | `DOM-06` |
| Business requirements (`BR-*`) | `BR-037-01`, `BR-037-02`, `BR-037-03`, `BR-038-01`, `BR-038-02`, `BR-038-03`, `BR-040-01`, `BR-040-02`, `BR-040-03` |
| Business rules (`BRULE-*`) | `BRULE-006`, `BRULE-007`, `BRULE-010`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-023`, `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-033`, `BRULE-034`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-052`, `BRULE-053`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-037-01`, `AC-037-02`, `AC-037-03`, `AC-037-04`, `AC-038-01`, `AC-038-02`, `AC-038-03`, `AC-040-01`, `AC-040-02`, `AC-040-03` |
| Lifecycles (`LC-*`) | `LC-02`, `LC-05` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-08`, `ADR-CAND-22` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-002`, `ARCH-003`, `ARCH-005`, `ARCH-013` |
| Non-functional requirements (`NFR-*`) | `NFR-001`, `NFR-002`, `NFR-006` |
| Innovations (`INN-*`) | `INN-06` |
| Conformance vectors (`CTV-*`) | `CTV-LSE-01`, `CTV-LSE-02`, `CTV-LSE-03`, `CTV-LSE-04` |
| Canonical errors | `project_budget_exceeded`, `stale_budget_lease_fencing_epoch`, `valkey_run_id_changed_fenced`, `post_dispatch_escrow_release_forbidden` |
| Assurance obligations | `COND-PO-03`, `RR-010`, `TENS-T03-01` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [03-SPEC-DOM-04-TO-07-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md](../../../teep/04-specifications/03-SPEC-DOM-04-TO-07-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W1` depends on wave(s) `W0` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/finops/ledger/` |
| 2 | `internal/finops/pricing/` |
| 3 | `internal/cluster/valkey/` |
| 4 | `internal/admin/http/finops_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `web/console/src/pages/finops/` |
| 7 | `web/console/src/i18n/` |
| 8 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/finops/` (budgets + leases) |
| TDS Layer 4 patterns | `MetricStrip`, `StatusLabel`, `Banner`, `PermissionBoundary`, `StackedResponsiveTable` |
| TDS Layer 3 primitives | `PicoAmountDisplay`, `Dialog`, `Select`, `TextInput` (integer pico) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `finops.budgets.*`, `finops.leases.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned; `COND-PO-03` lease-chaos evidence stays backend (UI shows fenced/quarantined states honestly) |

- Every monetary value (holds, leases, burn forecasts) renders via `PicoAmountDisplay`; epoch/fencing identifiers in mono `tabular-nums`; `EXPIRED_UNCERTAIN_QUARANTINED` recovery states are `StatusLabel`s with localized next-action copy — never auto-resolved in the client.
- `project_budget_exceeded` and fencing denials render via `tErrorCode` banners with scope context; budget editors enforce integer/pico validation and `If-Match` conflict diffs.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (8):** `budget_escrows`, `budget_lease_allocations`, `budget_ledgers`, `budget_reservation_ledgers`, `budget_reservations`, `cost_anomalies`, `usage_settlements`, `valkey_hold_checkpoints`.

**Domain-scoped tables consumed (13):** `budget_escrows`, `budget_lease_allocations`, `budget_ledgers`, `budget_reservation_ledgers`, `budget_reservations`, `cost_anomalies`, `finops_period_seals`, `invoice_reconciliation_imports`, `invoice_variance_lines`, `rollup_watermarks`, `usage_rollups_hourly`, `usage_settlements`, `valkey_hold_checkpoints`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-02`, `LC-05` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `project_budget_exceeded`, `stale_budget_lease_fencing_epoch`, `valkey_run_id_changed_fenced`, `post_dispatch_escrow_release_forbidden` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`project_budget_exceeded`, `stale_budget_lease_fencing_epoch`, `valkey_run_id_changed_fenced`, `post_dispatch_escrow_release_forbidden`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 10 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 4 — `CTV-LSE-01`, `CTV-LSE-02`, `CTV-LSE-03`, `CTV-LSE-04`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/cluster/valkey/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/finops/ledger/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/finops/pricing/...` (plus 1 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0074`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `COND-PO-03` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-010` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `TENS-T03-01` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0063`, `TP-IMP-0070`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `3`, AC `10`, CTV `4`, errors `4`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

