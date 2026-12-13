---
unit_id: "TP-IMP-0104"
wave: "W5"
title: "Immutable Config Revisions, Non-Resurrecting Rollback, DB-Reconciling GitOps, Portable .tpsol Solution Packs & CI PR Impact Gate (DOM-25 Core — ADR-CAND-21, ADR-CAND-04)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0102"
  - "TP-IMP-0103"
features:
  - "FEAT-143"
  - "FEAT-144"
  - "FEAT-147"
  - "FEAT-148"
domains:
  - "DOM-25"
br_ids:
  - "BR-143-01"
  - "BR-143-02"
  - "BR-143-03"
  - "BR-144-01"
  - "BR-144-02"
  - "BR-144-03"
  - "BR-147-01"
  - "BR-147-02"
  - "BR-147-03"
  - "BR-148-01"
  - "BR-148-02"
brule_ids:
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-033"
  - "BRULE-044"
  - "BRULE-045"
  - "BRULE-046"
  - "BRULE-047"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-052"
  - "BRULE-053"
  - "BRULE-054"
  - "BRULE-060"
ac_ids:
  - "AC-143-01"
  - "AC-143-02"
  - "AC-143-03"
  - "AC-144-01"
  - "AC-144-02"
  - "AC-144-03"
  - "AC-147-01"
  - "AC-147-02"
  - "AC-147-03"
  - "AC-148-01"
  - "AC-148-02"
  - "AC-148-03"
lifecycle_ids:
  - "LC-20"
adr_ids:
  - "ADR-CAND-04"
  - "ADR-CAND-15"
  - "ADR-CAND-21"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-03"
arch_ids:
  - "ARCH-006"
  - "ARCH-015"
nfr_ids: []
inn_ids:
  - "INN-01"
  - "INN-04"
direct_sql_tables:
  - "config_entity_revisions"
  - "config_jcs_blobs"
  - "config_workspace_revisions"
  - "solution_pack_deployments"
migration_steps: []
ctv_ids:
  - "CTV-SEC-11"
error_codes:
  - "immutable_revision_mutation_forbidden"
  - "gitops_secret_literal_detected"
  - "gitops_out_of_band_drift"
  - "rollback_resurrection_blocked"
obligations: []
target_paths:
  - "internal/ops/revision/"
  - "internal/ops/gitops/"
  - "internal/cli/ops/config.go"
  - "internal/admin/http/revision_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/operations/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0104` — Immutable Config Revisions, Non-Resurrecting Rollback, DB-Reconciling GitOps, Portable .tpsol Solution Packs & CI PR Impact Gate (DOM-25 Core — ADR-CAND-21, ADR-CAND-04)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W5` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-143, FEAT-144, FEAT-147, FEAT-148 (ADR-CAND-04/21, LC-20, BRULE-053/054/055): immutable JCS config_jcs_blobs / config_entity_revisions / config_workspace_revisions with side-by-side semantic diff and 7-gate non-resurrecting forward rollback, replaces RC9 internal/ops/gitops file-copy stub with DB-reconciling tanpopo config export|diff|plan|apply rejecting inline secret literals (CTV-SEC-11), signed portable .tpsol SOLUTION_PACK blueprints + Console wizard, and CI/CD PR policy/routing/FinOps impact gate.

- **Wave context:** Wave `W5` (Revisions, GitOps/IaC, Solution Packs, What-If, Blast-Radius, Chaos, Sovereign Cells & Fleet); wave exit gate is `TP-IMP-0107`. Features owned here: `FEAT-143`, `FEAT-144`, `FEAT-147`, `FEAT-148`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0105`, `TP-IMP-0106`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0105`, `TP-IMP-0106` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-143`, `FEAT-144`, `FEAT-147`, `FEAT-148` |
| Domains (`DOM-*`) | `DOM-25` |
| Business requirements (`BR-*`) | `BR-143-01`, `BR-143-02`, `BR-143-03`, `BR-144-01`, `BR-144-02`, `BR-144-03`, `BR-147-01`, `BR-147-02`, `BR-147-03`, `BR-148-01`, `BR-148-02` |
| Business rules (`BRULE-*`) | `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-033`, `BRULE-044`, `BRULE-045`, `BRULE-046`, `BRULE-047`, `BRULE-049`, `BRULE-050`, `BRULE-052`, `BRULE-053`, `BRULE-054`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-143-01`, `AC-143-02`, `AC-143-03`, `AC-144-01`, `AC-144-02`, `AC-144-03`, `AC-147-01`, `AC-147-02`, `AC-147-03`, `AC-148-01`, `AC-148-02`, `AC-148-03` |
| Lifecycles (`LC-*`) | `LC-20` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04`, `ADR-CAND-15`, `ADR-CAND-21` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-03` |
| Architecture enablers (`ARCH-*`) | `ARCH-006`, `ARCH-015` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | `INN-01`, `INN-04` |
| Conformance vectors (`CTV-*`) | `CTV-SEC-11` |
| Canonical errors | `immutable_revision_mutation_forbidden`, `gitops_secret_literal_detected`, `gitops_out_of_band_drift`, `rollback_resurrection_blocked` |
| Assurance obligations | — (none owned by this unit) |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md](../../../teep/04-specifications/08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W5` depends on wave(s) `W2`, `W3`, `W4` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/ops/revision/` |
| 2 | `internal/ops/gitops/` |
| 3 | `internal/cli/ops/config.go` |
| 4 | `internal/admin/http/revision_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `web/console/src/pages/operations/` |
| 7 | `web/console/src/i18n/` |
| 8 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/operations/` (revisions + GitOps) |
| TDS Layer 4 patterns | `WhatIfDiffViewer` (semantic diff), `AlertDialog`, `Banner`, `PermissionBoundary` |
| TDS Layer 3 primitives | `SegmentedControl`, `Dialog`, `StatusLabel`, `CodeBlock`, `StackedResponsiveTable` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `operations.revisions.*`, `operations.gitops.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned |

- Revision history is immutable chrome: side-by-side JCS semantic diffs with mono hashes; rollback is a forward-revision `AlertDialog` flow stating non-resurrection explicitly (`rollback_resurrection_blocked` copy path).
- GitOps drift (`gitops_out_of_band_drift`) and secret-literal detections (`gitops_secret_literal_detected`, value never echoed) render as danger banners with remediation links; `.tpsol` pack import/export shows provenance metadata before apply.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (4):** `config_entity_revisions`, `config_jcs_blobs`, `config_workspace_revisions`, `solution_pack_deployments`.

**Domain-scoped tables consumed (4):** `config_entity_revisions`, `config_jcs_blobs`, `config_workspace_revisions`, `solution_pack_deployments`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-20` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `immutable_revision_mutation_forbidden`, `gitops_secret_literal_detected`, `gitops_out_of_band_drift`, `rollback_resurrection_blocked` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`immutable_revision_mutation_forbidden`, `gitops_secret_literal_detected`, `gitops_out_of_band_drift`, `rollback_resurrection_blocked`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 12 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 1 — `CTV-SEC-11`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/cli/ops/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ops/gitops/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ops/revision/...` (plus 1 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0107`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

No assurance obligations are mapped to this unit.

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0102`, `TP-IMP-0103`); wave `W5` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `12`, CTV `1`, errors `4`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

