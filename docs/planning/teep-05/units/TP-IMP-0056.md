---
unit_id: "TP-IMP-0056"
wave: "W0"
title: "Dedicated --admin-listen Management Plane Isolation, Cluster Topology Health & STOPPED_TOMBSTONED Nodes, Wired TokenVerifier (FND-012) & Smoke-Test / Support-Bundle / Interactive OpenAPI (FND-006)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0052"
  - "TP-IMP-0053"
  - "TP-IMP-0055"
features:
  - "FEAT-095"
  - "FEAT-098"
  - "FEAT-099"
domains:
  - "DOM-16"
br_ids:
  - "BR-095-01"
  - "BR-095-02"
  - "BR-095-03"
  - "BR-095-04"
  - "BR-098-01"
  - "BR-098-02"
  - "BR-098-03"
  - "BR-099-01"
  - "BR-099-02"
  - "BR-099-03"
brule_ids:
  - "BRULE-025"
  - "BRULE-030"
  - "BRULE-032"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-054"
  - "BRULE-058"
  - "BRULE-060"
ac_ids:
  - "AC-095-01"
  - "AC-095-02"
  - "AC-095-03"
  - "AC-095-04"
  - "AC-098-01"
  - "AC-098-02"
  - "AC-098-03"
  - "AC-099-01"
  - "AC-099-02"
  - "AC-099-03"
lifecycle_ids:
  - "LC-21"
adr_ids:
  - "ADR-CAND-12"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-14"
arch_ids:
  - "ARCH-008"
  - "ARCH-011"
  - "ARCH-012"
  - "ARCH-013"
nfr_ids:
  - "NFR-002"
  - "NFR-009"
  - "NFR-012"
  - "NFR-016"
inn_ids: []
direct_sql_tables:
  - "cluster_nodes"
  - "distributed_leases"
  - "vault_kek_registry"
migration_steps: []
ctv_ids: []
error_codes:
  - "invalid_request_payload"
  - "optimistic_lock_conflict"
  - "resource_not_found"
obligations:
  - "FND-006"
  - "FND-012"
  - "FND-014"
  - "FND-019"
  - "DEF-004"
  - "DEF-072"
  - "PG-007"
target_paths:
  - "cmd/tanpopo/serve.go"
  - "internal/admin/http/"
  - "internal/ops/doctor/"
  - "internal/cli/support/"
  - "internal/webui/"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/operations/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0056` — Dedicated --admin-listen Management Plane Isolation, Cluster Topology Health & STOPPED_TOMBSTONED Nodes, Wired TokenVerifier (FND-012) & Smoke-Test / Support-Bundle / Interactive OpenAPI (FND-006)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W0` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-095, FEAT-098, FEAT-099 directly atop the TDS facade (TP-IMP-0055): physical --admin-listen / TANPOPO_ADMIN_LISTEN_ADDR listener isolation (404 zero-disclosure on workload port, same-origin Playground dispatch, doctor 1:1 flag/env parity — FND-019), STOPPED_TOMBSTONED cluster_nodes retention + Valkey/OTLP degradation quorum visibility (FND-014/PG-007), ServerConfig.TokenVerifier wiring fixing Remote CLI 401 (FND-012/DEF-004), fixing all 4 HTTP 404 OpenAPI admin routes & CanonicalError HTTP envelope standardization (FND-006), built-in smoke-test runner, redacted support-bundle, and interactive OpenAPI spec endpoint.

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: `FEAT-095`, `FEAT-098`, `FEAT-099`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0057`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0057` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-095`, `FEAT-098`, `FEAT-099` |
| Domains (`DOM-*`) | `DOM-16` |
| Business requirements (`BR-*`) | `BR-095-01`, `BR-095-02`, `BR-095-03`, `BR-095-04`, `BR-098-01`, `BR-098-02`, `BR-098-03`, `BR-099-01`, `BR-099-02`, `BR-099-03` |
| Business rules (`BRULE-*`) | `BRULE-025`, `BRULE-030`, `BRULE-032`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-054`, `BRULE-058`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-095-01`, `AC-095-02`, `AC-095-03`, `AC-095-04`, `AC-098-01`, `AC-098-02`, `AC-098-03`, `AC-099-01`, `AC-099-02`, `AC-099-03` |
| Lifecycles (`LC-*`) | `LC-21` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-12` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-14` |
| Architecture enablers (`ARCH-*`) | `ARCH-008`, `ARCH-011`, `ARCH-012`, `ARCH-013` |
| Non-functional requirements (`NFR-*`) | `NFR-002`, `NFR-009`, `NFR-012`, `NFR-016` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `invalid_request_payload`, `optimistic_lock_conflict`, `resource_not_found` |
| Assurance obligations | `FND-006`, `FND-012`, `FND-014`, `FND-019`, `DEF-004`, `DEF-072`, `PG-007` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md](../../../teep/04-specifications/06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W0` depends on wave(s) the frozen RC9 baseline (`TP-IMP-0046`) per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `cmd/tanpopo/serve.go` |
| 2 | `internal/admin/http/` |
| 3 | `internal/ops/doctor/` |
| 4 | `internal/cli/support/` |
| 5 | `internal/webui/` |
| 6 | `openapi/admin-v1.yaml` |
| 7 | `web/console/src/pages/operations/` |
| 8 | `web/console/src/i18n/` |
| 9 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/operations/` (cluster topology, smoke-test, support-bundle, interactive OpenAPI views) |
| TDS Layer 4 patterns | `WorkspaceShell`, `MetricStrip`, `PermissionBoundary` |
| TDS Layer 3 primitives | `Banner`, `StatusLabel`, `CodeBlock`, `Table`/`StackedResponsiveTable`, `Badge` (counts only) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `operations.*` (plus shared `errors.*` via `tErrorCode`); enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | `PG-007` (Valkey/quorum degradation banners) owned here; `FND-019` listener parity surfaced in doctor/smoke views |

- Topology/health readouts render `STOPPED_TOMBSTONED` nodes with `StatusLabel` (never hidden, never resurrectable actions); degraded Valkey/OTLP quorum shows warning/danger `Banner` with localized remediation copy (`PG-007`).
- Smoke-test and support-bundle actions are `PermissionBoundary`-gated mutations with `X-CSRF-Token` + `If-Match`; bundle download is a blob link with localized filename/labels — no secret values in rendered redacted bundles.
- Interactive OpenAPI view renders spec JSON in bounded `CodeBlock` (local scroll only) so long schemas never widen the page at 320px.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (3):** `cluster_nodes`, `distributed_leases`, `vault_kek_registry`.

**Domain-scoped tables consumed (3):** `backup_verification_runs`, `cluster_nodes`, `distributed_leases`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-21` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `invalid_request_payload`, `optimistic_lock_conflict`, `resource_not_found` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`invalid_request_payload`, `optimistic_lock_conflict`, `resource_not_found`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 10 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./cmd/tanpopo/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/cli/support/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ops/doctor/...` (plus 2 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0058`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-006` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-012` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-014` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-019` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-004` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-072` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-007` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0052`, `TP-IMP-0053`, `TP-IMP-0055`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `3`, AC `10`, CTV `0`, errors `3`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

