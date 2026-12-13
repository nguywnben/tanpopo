---
unit_id: "TP-IMP-0088"
wave: "W3"
title: "Curated Marketplace Discovery, Publisher Validation & Installation Lifecycle (DOM-18 Part 1): Nutrition Labels, 7-Stage Publisher Validation Portal & Delta-P Consent / Canary / Non-Incident Disable / Rollback (DEF-036/044/060)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0085"
  - "TP-IMP-0087"
features:
  - "FEAT-105"
  - "FEAT-106"
  - "FEAT-107"
domains:
  - "DOM-18"
br_ids:
  - "BR-105-01"
  - "BR-105-02"
  - "BR-105-03"
  - "BR-106-01"
  - "BR-106-02"
  - "BR-106-03"
  - "BR-107-01"
  - "BR-107-02"
  - "BR-107-03"
brule_ids:
  - "BRULE-003"
  - "BRULE-012"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-044"
  - "BRULE-045"
  - "BRULE-046"
  - "BRULE-047"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-051"
  - "BRULE-056"
ac_ids:
  - "AC-105-01"
  - "AC-105-02"
  - "AC-105-03"
  - "AC-106-01"
  - "AC-106-02"
  - "AC-106-03"
  - "AC-107-01"
  - "AC-107-02"
  - "AC-107-03"
lifecycle_ids:
  - "LC-18"
adr_ids:
  - "ADR-CAND-04"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
  - "DEC-CAND-03"
arch_ids:
  - "ARCH-006"
  - "ARCH-015"
  - "ARCH-018"
nfr_ids:
  - "NFR-018"
inn_ids: []
direct_sql_tables:
  - "extension_installations"
  - "extension_packages"
  - "extension_versions"
  - "marketplace_feed_cursors"
  - "marketplace_index_entries"
migration_steps: []
ctv_ids: []
error_codes:
  - "delta_p_consent_required"
obligations:
  - "DEF-036"
  - "DEF-044"
  - "DEF-060"
target_paths:
  - "internal/extension/registry/"
  - "internal/extension/installer/"
  - "internal/extension/lockfile/"
  - "internal/admin/http/marketplace_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/extensions/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0088` — Curated Marketplace Discovery, Publisher Validation & Installation Lifecycle (DOM-18 Part 1): Nutrition Labels, 7-Stage Publisher Validation Portal & Delta-P Consent / Canary / Non-Incident Disable / Rollback (DEF-036/044/060)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W3` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-105, FEAT-106, FEAT-107 (LC-18, ADR-CAND-04, BRULE-046/047): public & embedded Marketplace browser with compatibility filters & security nutrition labels, publisher domain verification & 7-stage automated validation workflow, and full installation lifecycle (Delta-P escalation consent, canary rings, non-incident disable guidance, concurrent install 409 & v1->v2->v1 lockfile rollback — DEF-036/044/060).

- **Wave context:** Wave `W3` (Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX); wave exit gate is `TP-IMP-0094`. Features owned here: `FEAT-105`, `FEAT-106`, `FEAT-107`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0089`, `TP-IMP-0092`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0089`, `TP-IMP-0092` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-105`, `FEAT-106`, `FEAT-107` |
| Domains (`DOM-*`) | `DOM-18` |
| Business requirements (`BR-*`) | `BR-105-01`, `BR-105-02`, `BR-105-03`, `BR-106-01`, `BR-106-02`, `BR-106-03`, `BR-107-01`, `BR-107-02`, `BR-107-03` |
| Business rules (`BRULE-*`) | `BRULE-003`, `BRULE-012`, `BRULE-030`, `BRULE-031`, `BRULE-044`, `BRULE-045`, `BRULE-046`, `BRULE-047`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-051`, `BRULE-056` |
| Acceptance criteria (`AC-*`) | `AC-105-01`, `AC-105-02`, `AC-105-03`, `AC-106-01`, `AC-106-02`, `AC-106-03`, `AC-107-01`, `AC-107-02`, `AC-107-03` |
| Lifecycles (`LC-*`) | `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02`, `DEC-CAND-03` |
| Architecture enablers (`ARCH-*`) | `ARCH-006`, `ARCH-015`, `ARCH-018` |
| Non-functional requirements (`NFR-*`) | `NFR-018` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `delta_p_consent_required` |
| Assurance obligations | `DEF-036`, `DEF-044`, `DEF-060` |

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
| 1 | `internal/extension/registry/` |
| 2 | `internal/extension/installer/` |
| 3 | `internal/extension/lockfile/` |
| 4 | `internal/admin/http/marketplace_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `web/console/src/pages/extensions/` |
| 7 | `web/console/src/i18n/` |
| 8 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/extensions/` (marketplace) |
| TDS Layer 4 patterns | `StackedResponsiveTable`, `Dialog`, `PermissionBoundary`, `MetricStrip` (catalog stats) |
| TDS Layer 3 primitives | `TextInput` (search), `Select`/`MultiSelect` (filters), `Badge` (counts), `StatusLabel`, `Banner`, `AlertDialog` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `extensions.marketplace.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned; declarative slots consume `TP-IMP-0087` (ADR-dictated: renderer never reaches Astryx adapter) |

- Nutrition labels render fixed security attributes with `StatusLabel` tones + text (never color-only); publisher verification (domain/7-stage) progress is a `Stepper` state list, not a single pass/fail badge.
- Install/Delta-P consent, canary-ring, and rollback flows are explicit dialogs; concurrent-install `409` and lockfile-version conflicts show diffs — no silent overwrite of `tanpopo.lock`.
- Compatibility filters (ABI/host versions) disable incompatible installs with localized reasons; air-gap bundle import surfaces courier provenance metadata via `MetadataList`.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (5):** `extension_installations`, `extension_packages`, `extension_versions`, `marketplace_feed_cursors`, `marketplace_index_entries`.

**Domain-scoped tables consumed (5):** `extension_revocation_actions`, `extension_revocations`, `marketplace_feed_cursors`, `marketplace_index_entries`, `org_extension_policies`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `delta_p_consent_required` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`delta_p_consent_required`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 9 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/installer/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/lockfile/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/registry/...` (plus 1 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0094`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `DEF-036` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-044` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-060` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0085`, `TP-IMP-0087`); wave `W3` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `3`, AC `9`, CTV `0`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

