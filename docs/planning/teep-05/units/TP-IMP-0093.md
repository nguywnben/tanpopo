---
unit_id: "TP-IMP-0093"
wave: "W3"
title: "Guided First-Time Quickstart (/setup & tanpopo init), Self-Healing Infrastructure Doctor & Complete Authenticated Remote CLI (DOM-20 CLI/Onboarding Part: FEAT-119, 123)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "M"
review_tier: "STANDARD_REVIEW"
dependencies:
  - "TP-IMP-0089"
  - "TP-IMP-0092"
features:
  - "FEAT-119"
  - "FEAT-123"
domains:
  - "DOM-20"
br_ids:
  - "BR-119-01"
  - "BR-119-02"
  - "BR-119-03"
  - "BR-123-01"
  - "BR-123-02"
  - "BR-123-03"
brule_ids:
  - "BRULE-003"
  - "BRULE-004"
  - "BRULE-007"
  - "BRULE-028"
  - "BRULE-034"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-051"
  - "BRULE-054"
  - "BRULE-056"
  - "BRULE-060"
ac_ids:
  - "AC-119-01"
  - "AC-119-02"
  - "AC-119-03"
  - "AC-123-01"
  - "AC-123-02"
  - "AC-123-03"
lifecycle_ids:
  - "LC-01"
  - "LC-04"
adr_ids:
  - "ADR-CAND-04"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-14"
arch_ids: []
nfr_ids: []
inn_ids:
  - "INN-09"
direct_sql_tables:
  - "admin_api_tokens"
  - "organizations"
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "FND-020"
target_paths:
  - "internal/cli/remote/"
  - "internal/cli/ops/"
  - "internal/ops/doctor/"
  - "web/console/src/pages/setup/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0093` — Guided First-Time Quickstart (/setup & tanpopo init), Self-Healing Infrastructure Doctor & Complete Authenticated Remote CLI (DOM-20 CLI/Onboarding Part: FEAT-119, 123)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W3` · **Size:** `M` · **Review tier:** `STANDARD_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-119 & FEAT-123 (DOC-12 §§1-3, BRULE-049): guided 2-step /setup & tanpopo init quickstart (<90s [HYPOTHESIS]) with deterministic self-healing tanpopo doctor (1:1 flag/env registry, --admin-listen parity), and complete authenticated Remote CLI (tanpopo login keyring/0600 storage, all 25 CLI noun-verb groups, full read/write parity & real-binary CLI E2E — FND-020).

- **Wave context:** Wave `W3` (Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX); wave exit gate is `TP-IMP-0094`. Features owned here: `FEAT-119`, `FEAT-123`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0094`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0094` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-119`, `FEAT-123` |
| Domains (`DOM-*`) | `DOM-20` |
| Business requirements (`BR-*`) | `BR-119-01`, `BR-119-02`, `BR-119-03`, `BR-123-01`, `BR-123-02`, `BR-123-03` |
| Business rules (`BRULE-*`) | `BRULE-003`, `BRULE-004`, `BRULE-007`, `BRULE-028`, `BRULE-034`, `BRULE-049`, `BRULE-050`, `BRULE-051`, `BRULE-054`, `BRULE-056`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-119-01`, `AC-119-02`, `AC-119-03`, `AC-123-01`, `AC-123-02`, `AC-123-03` |
| Lifecycles (`LC-*`) | `LC-01`, `LC-04` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-14` |
| Architecture enablers (`ARCH-*`) | — (none owned by this unit) |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | `INN-09` |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `FND-020` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md](../../../teep/04-specifications/06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W3` depends on wave(s) `W1` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/cli/remote/` |
| 2 | `internal/cli/ops/` |
| 3 | `internal/ops/doctor/` |
| 4 | `web/console/src/pages/setup/` |
| 5 | `web/console/src/i18n/` |
| 6 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/setup/` (guided quickstart) |
| TDS Layer 4 patterns | `Stepper` (2-step), `Dialog` (`FirstKeyDialog`), `PermissionBoundary` consumption (pre-login shell from `TP-IMP-0092`) |
| TDS Layer 3 primitives | `Select` (preset), `Switch` (trust opt-in), `Button`, `StatusLabel`, `Banner`, `CodeBlock` (doctor hints) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `setup.*`, `doctor.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned; consumes `TP-IMP-0092` shell/scope/i18n contracts (dependency `TP-IMP-0092`) |

- Quickstart is a strict 2-step `Stepper` (principal/org/project → preset + probe + first key) with `< 90s` as a labelled hypothesis in copy review, never a hard-coded progress claim; post-bootstrap `410 Gone` renders a localized already-bootstrapped state.
- Unsigned-build trust consent (`FND-010`/`DEF-049`) is an explicit unchecked `Switch` with consequence copy in all 15 locales; doctor check results render grouped by domain with `tErrorCode` remediation hints and 1:1 `--admin-listen` parity states.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (2):** `admin_api_tokens`, `organizations`.

**Domain-scoped tables consumed (4):** `admin_sessions`, `organizations`, `projects`, `virtual_keys`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-01`, `LC-04` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** none — existing error surface is reused unchanged.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4; audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 6 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/cli/ops/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/cli/remote/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ops/doctor/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/webui/dist/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0094`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-020` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0089`, `TP-IMP-0092`); wave `W3` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `2`, AC `6`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `STANDARD_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `STANDARD_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

