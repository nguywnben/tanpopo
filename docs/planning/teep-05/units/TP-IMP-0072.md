---
unit_id: "TP-IMP-0072"
wave: "W1"
title: "FinOps Rollups, Chargeback & Reconciliation (DOM-06 Part 2): Watermarked usage_rollups_hourly, Cross-Midnight billing_period_ref_ms Rollover (FND-005), FOCUS 1.1 Export, Signed Period Seals & Cloud Invoice Variance"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0071"
features:
  - "FEAT-039"
  - "FEAT-041"
  - "FEAT-042"
  - "FEAT-043"
domains:
  - "DOM-06"
br_ids:
  - "BR-039-01"
  - "BR-039-02"
  - "BR-039-03"
  - "BR-041-01"
  - "BR-041-02"
  - "BR-041-03"
  - "BR-042-01"
  - "BR-042-02"
  - "BR-042-03"
  - "BR-043-01"
  - "BR-043-02"
  - "BR-043-03"
brule_ids:
  - "BRULE-006"
  - "BRULE-017"
  - "BRULE-018"
  - "BRULE-019"
  - "BRULE-020"
  - "BRULE-025"
  - "BRULE-030"
  - "BRULE-033"
  - "BRULE-034"
  - "BRULE-035"
  - "BRULE-044"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-056"
  - "BRULE-060"
ac_ids:
  - "AC-039-01"
  - "AC-039-02"
  - "AC-039-03"
  - "AC-041-01"
  - "AC-041-02"
  - "AC-041-03"
  - "AC-042-01"
  - "AC-042-02"
  - "AC-042-03"
  - "AC-043-01"
  - "AC-043-02"
  - "AC-043-03"
  - "AC-043-04"
lifecycle_ids:
  - "LC-05"
adr_ids: []
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-003"
  - "ARCH-008"
nfr_ids: []
inn_ids:
  - "INN-06"
direct_sql_tables:
  - "finops_period_seals"
  - "invoice_reconciliation_imports"
  - "invoice_variance_lines"
  - "rollup_watermarks"
  - "usage_rollups_hourly"
migration_steps: []
ctv_ids: []
error_codes:
  - "period_seal_immutable"
obligations:
  - "FND-005"
  - "DEF-077"
  - "DEF-078"
  - "RR-027"
target_paths:
  - "internal/finops/rollup/"
  - "internal/finops/reconcile/"
  - "internal/admin/http/finops_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/finops/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0072` — FinOps Rollups, Chargeback & Reconciliation (DOM-06 Part 2): Watermarked usage_rollups_hourly, Cross-Midnight billing_period_ref_ms Rollover (FND-005), FOCUS 1.1 Export, Signed Period Seals & Cloud Invoice Variance

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W1` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-039, FEAT-041, FEAT-042, FEAT-043: wires carry-propagating watermarked usage_rollups_hourly (SPEC-RECON-02/03), fixes Chargeback closed-interval skew and cross-midnight billing_period_ref_ms attribution (FND-005/DEF-078/RR-027), disambiguates duplicate VKey spend (DEF-077), delivers cost-center markups + FOCUS 1.1 export, Ed25519-signed immutable finops_period_seals (LC-05), and cloud invoice variance reconciliation.

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: `FEAT-039`, `FEAT-041`, `FEAT-042`, `FEAT-043`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0074`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0074` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-039`, `FEAT-041`, `FEAT-042`, `FEAT-043` |
| Domains (`DOM-*`) | `DOM-06` |
| Business requirements (`BR-*`) | `BR-039-01`, `BR-039-02`, `BR-039-03`, `BR-041-01`, `BR-041-02`, `BR-041-03`, `BR-042-01`, `BR-042-02`, `BR-042-03`, `BR-043-01`, `BR-043-02`, `BR-043-03` |
| Business rules (`BRULE-*`) | `BRULE-006`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-025`, `BRULE-030`, `BRULE-033`, `BRULE-034`, `BRULE-035`, `BRULE-044`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-056`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-039-01`, `AC-039-02`, `AC-039-03`, `AC-041-01`, `AC-041-02`, `AC-041-03`, `AC-042-01`, `AC-042-02`, `AC-042-03`, `AC-043-01`, `AC-043-02`, `AC-043-03`, `AC-043-04` |
| Lifecycles (`LC-*`) | `LC-05` |
| Ratified ADRs (`ADR-CAND-*`) | — (none owned by this unit) |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-003`, `ARCH-008` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | `INN-06` |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `period_seal_immutable` |
| Assurance obligations | `FND-005`, `DEF-077`, `DEF-078`, `RR-027` |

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
| 1 | `internal/finops/rollup/` |
| 2 | `internal/finops/reconcile/` |
| 3 | `internal/admin/http/finops_handlers.go` |
| 4 | `openapi/admin-v1.yaml` |
| 5 | `web/console/src/pages/finops/` |
| 6 | `web/console/src/i18n/` |
| 7 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/finops/` (rollups, chargeback, seals) |
| TDS Layer 4 patterns | `StackedResponsiveTable`, `MetricStrip`, `PermissionBoundary` |
| TDS Layer 3 primitives | `PicoAmountDisplay`, `SegmentedControl`, `Button` (FOCUS export), `StatusLabel`, `MetadataList` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `finops.rollups.*`, `finops.seals.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned |

- Hourly rollups and chargeback rows display attribution (`billing_period_ref_ms`) with UTC/Local toggle; duplicate-VKey spend disambiguation (`DEF-077`) shows both attributions distinctly instead of merging silently.
- Sealed periods render an immutable `StatusLabel` + seal metadata (signer, hash in mono); export actions (FOCUS 1.1, variance) are capability-gated and report row counts numerically.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (5):** `finops_period_seals`, `invoice_reconciliation_imports`, `invoice_variance_lines`, `rollup_watermarks`, `usage_rollups_hourly`.

**Domain-scoped tables consumed (13):** `budget_escrows`, `budget_lease_allocations`, `budget_ledgers`, `budget_reservation_ledgers`, `budget_reservations`, `cost_anomalies`, `finops_period_seals`, `invoice_reconciliation_imports`, `invoice_variance_lines`, `rollup_watermarks`, `usage_rollups_hourly`, `usage_settlements`, `valkey_hold_checkpoints`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-05` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `period_seal_immutable` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`period_seal_immutable`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 13 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/finops/reconcile/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/finops/rollup/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/webui/dist/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0074`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-005` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-077` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-078` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-027` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0071`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `13`, CTV `0`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

