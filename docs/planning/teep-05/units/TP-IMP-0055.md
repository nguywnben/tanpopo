---
unit_id: "TP-IMP-0055"
wave: "W0"
title: "First-Party Tanpopo Design System (TDS) 5-Layer Facade (src/ui/{tokens,theme,primitives,patterns}), Strict @astryxdesign/* Quarantine (adapters/astryx/), --tds-boundaries Activation & Unused @fontsource/figtree Removal"
status: PLANNED_UNSTARTED
owner_role: "Frontend Engineer"
secondary_roles: []
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0048"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-15"
strategic_decision_ids: []
arch_ids:
  - "ARCH-018"
nfr_ids:
  - "NFR-012"
  - "NFR-013"
  - "NFR-014"
  - "NFR-015"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "FND-019"
  - "HYP-W5B-TDS"
target_paths:
  - "web/console/src/ui/tokens/"
  - "web/console/src/ui/theme/"
  - "web/console/src/ui/primitives/"
  - "web/console/src/ui/patterns/"
  - "web/console/src/ui/adapters/astryx/"
  - "web/console/scripts/check-tds-boundaries.mjs"
  - "web/console/package.json"
  - "web/console/package-lock.json"
  - "web/console/src/pages/"
  - "web/console/src/shell/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
  - "scripts/ci/check.go"
production_runtime_verified: false
---

# `TP-IMP-0055` — First-Party Tanpopo Design System (TDS) 5-Layer Facade (src/ui/{tokens,theme,primitives,patterns}), Strict @astryxdesign/* Quarantine (adapters/astryx/), --tds-boundaries Activation & Unused @fontsource/figtree Removal

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Frontend Engineer` · **Wave:** `W0` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Establishes the five-layer First-Party Tanpopo Design System (TDS) facade over the frozen RC9 console (`ADR-CAND-15`, [DOC-13](../../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §1) so Waves `W0..W5` build exclusively on semantic contracts while `@astryxdesign/*` survives only as a quarantined transitional adapter. Sequenced before the first W0 operations UI (`TP-IMP-0056`) to eliminate Astryx rework: semantic `--tp-*` tokens validated against the frozen `tds-semantic-tokens-v1.schema.json` (`visual_identity_locked: false` preserved, every `locked_visual_value` stays `null`), the `TanpopoThemeProvider` light/dark/system + density engine, 25 Layer-3 primitives with strict TypeScript props, and Layer-4 operational patterns (`WorkspaceShell`, `ScopeSwitcher`, `MetricStrip`, `StackedResponsiveTable`, `PermissionBoundary`, `FourEyesDiffBanner`, `PicoAmountDisplay`, `TraceWaterfall`, `WhatIfDiffViewer`, `TopologyBlastRadiusCanvas`, `OperationalChart`). Existing RC9 pages and shell migrate onto `src/ui/*`; 100% of `@astryxdesign/*` imports end up inside `src/ui/adapters/astryx/**`; `scripts/ci/check.go --tds-boundaries` activates here (before `TP-IMP-0056`, per reconciliation R-05); the unused `@fontsource/figtree` devDependency is removed (`FND-019`/`CONF-T03-02`); `internal/webui/dist/` re-syncs at `<= 250 KB` gzip. Governance Amendment A file edits themselves are owned by `TP-IMP-0048`; this unit consumes that amendment and owns only the code-level quarantine migration.

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); wave exit gate is `TP-IMP-0058`. Features owned here: none (infrastructure/gate unit)
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0056`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0056` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-15` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-018` |
| Non-functional requirements (`NFR-*`) | `NFR-012`, `NFR-013`, `NFR-014`, `NFR-015` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `FND-019`, `HYP-W5B-TDS` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- TDS specification [13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md](../../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §§1–4 (five layers, token contract, 25 primitives, 11 patterns, adapter quarantine).
- Architecture contract [11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md](../../../teep/03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) §3 (TDS layers, bundle tiers, `PG-001..014` remediation architecture) and ADR [ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md](../../../teep/03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md).
- Frozen token schema `docs/teep/04-specifications/contracts/schemas/tds-semantic-tokens-v1.schema.json` (`visual_identity_locked: const: false`; read-only in this unit).
- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0048`) are the only entry prerequisites; wave `W0` depends on wave(s) the frozen RC9 baseline (`TP-IMP-0046`) per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `web/console/src/ui/tokens/` |
| 2 | `web/console/src/ui/theme/` |
| 3 | `web/console/src/ui/primitives/` |
| 4 | `web/console/src/ui/patterns/` |
| 5 | `web/console/src/ui/adapters/astryx/` |
| 6 | `web/console/scripts/check-tds-boundaries.mjs` |
| 7 | `web/console/package.json` |
| 8 | `web/console/package-lock.json` |
| 9 | `web/console/src/pages/` |
| 10 | `web/console/src/shell/` |
| 11 | `web/console/src/i18n/` |
| 12 | `internal/webui/dist/` |
| 13 | `scripts/ci/check.go` |

| TDS layer | Owned paths in this unit | Responsibility |
|---|---|---|---|
| Layer 1 — tokens | `web/console/src/ui/tokens/` | `tds-tokens.contract.json` validated against the frozen v1 schema; `@layer` order declaration; typed CSS-variable helpers. Zero framework imports. |
| Layer 2 — theme | `web/console/src/ui/theme/` | `TanpopoThemeProvider` + `useThemeMode` + density; `localStorage` + pre-paint init with zero FOUC across `/setup`, `/login`, authenticated routes; `prefers-reduced-motion` and `forced-colors` handling. |
| Layer 3 — primitives | `web/console/src/ui/primitives/` | All 25 canonical primitives (DOC-13 §3.1) with strict TS 5.9 props; the only layer (besides `tokens/`) allowed to depend on the active backing adapter. |
| Layer 4 — patterns | `web/console/src/ui/patterns/` | The 11 operational patterns (DOC-13 §3.2); imports Layers 1–3 + `lucide-react` + `src/i18n/*` only — zero `@astryxdesign/*` imports. |
| Adapter quarantine | `web/console/src/ui/adapters/astryx/` | Token bridge, Astryx theme bridge, Astryx-backed primitives. Sole directory permitted to import `@astryxdesign/core/*`, `@astryxdesign/theme-neutral`, `astryx-themes.ts` during `W0..W5`. |
| Boundary gate | `web/console/scripts/check-tds-boundaries.mjs`, `scripts/ci/check.go` | TypeScript-AST import gate + `--tds-boundaries` flag: fails on any `@astryxdesign/*` import outside `adapters/astryx/**`, raw `#hex`/`rgb(`/`hsl(`/`oklch(` or Astryx `--color-*` variables in `pages/**`/`shell/**`/`patterns/**`/`declarative/**`, or Astryx names in `tanpopo.ui.v1` descriptors. |
| RC9 migration | `web/console/src/pages/`, `web/console/src/shell/` | Existing RC9 screens/shell re-pointed to `src/ui/*` prop contracts with zero visual-identity change (`visual_identity_locked: false`); flat legacy `src/ui/*.tsx` files are absorbed into the layered directories. |
| Hygiene + embed | `web/console/package.json`, `web/console/package-lock.json`, `web/console/src/i18n/`, `internal/webui/dist/` | Remove unused `@fontsource/figtree`; locale catalogs untouched semantically (key parity preserved); `npm run build && npm run sync:embed` keeps `go:embed` output lossless-synced. |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; see domain-scoped consumption below.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** none. This unit consumes canonical errors owned by other units and renders them exclusively through `tErrorCode(...)` (see §3); it introduces no new error code.

- Import direction is one-way: `pages/**` and `shell/**` consume Layers 3–4 only; Layer 4 consumes Layers 1–3; Layer 3 consumes Layers 1–2 plus the injected adapter; Layers 1–2 import no adapter and no `@astryxdesign/*`. Page/pattern code must never import `adapters/astryx/**` directly.
- Token contract: `tds-tokens.contract.json` validates against frozen `tds-semantic-tokens-v1.schema.json`; `visual_identity_locked` stays `false` and every `locked_visual_value`/`locked_font_family` stays `null` — zero `#hex`, radii, or font-family values are frozen in this unit.
- Primitive accessibility contracts are compile-time where DOC-13 requires it (e.g. `IconButton` requires `ariaLabel`; `Badge` accepts `count: number` only; `Select` has zero implicit preselection when `value === null`; `EmptyState` is never rendered on HTTP 403 — that is `PermissionBoundary`'s job).
- Money/number display uses `PicoAmountDisplay` (string/BigInt decimal placement, zero `parseFloat`/`Number()` precision loss, `tabular-nums` mono); IDs, hashes, durations, and timestamps render `tabular-nums`.
- Bundle: synchronous entry shell `<= 195 KB` gzip target inside the hard `<= 250 KB` ceiling; 14 non-English locale catalogs and domain routes stay lazy `go:embed` chunks (DOC-13 §8.3).
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Quarantine is a trust boundary, not style: the AST gate failing closed is what prevents third-party/Astryx prop leakage into first-party pages and `tanpopo.ui.v1` descriptors before the `W5B` swap.
- No new network surface: the facade adds zero external runtime requests, zero CDN fonts/scripts, and zero `dangerouslySetInnerHTML` sinks; offline `Google Sans` `.woff2` remains the sole transitional font asset (`CONF-T03-02`).

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- failure modes surface through the existing canonical-error rendering path (`tErrorCode`) owned by consuming units; this unit owns no error code and adds no new failure string outside `locales/*.json`.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (this unit's own lock record excepted only at execution of `TP-IMP-0108`).

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Boundary proof: `node web/console/scripts/check-tds-boundaries.mjs` and `CGO_ENABLED=0 go run ./scripts/ci/check.go --ui-layout --tds-boundaries` both green; a deliberately misplaced `@astryxdesign/*` import fixture (outside `adapters/astryx/**`) fails the gate (planned negative test).
- Token-contract proof: `tds-tokens.contract.json` validates against frozen `docs/teep/04-specifications/contracts/schemas/tds-semantic-tokens-v1.schema.json` with `visual_identity_locked: false` and all `locked_visual_value: null`.
- Console suite: `npm run typecheck && npm test && npm run check:i18n && npm run build && npm run sync:embed` inside `web/console/`; `node web/console/scripts/check-bundle-size.mjs` within `<= 250 KB` gzip; `0` axe-core WCAG 2.2 AA violations; six-viewport (`320/375/768/1024/1440/1920`) zero-horizontal-overflow sweep across migrated RC9 pages.
- Package hygiene: `grep` shows `@fontsource/figtree` absent from `web/console/package.json`/`package-lock.json` while `@fontsource` transitional assets actually imported by the build remain declared.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0058`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-019` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `HYP-W5B-TDS` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0048`); wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop` restores the RC9 direct-Astryx wiring and the pre-facade `src/ui/*` layout; because `TP-IMP-0056` is the first consumer and has not started, no downstream page depends on the facade yet. The `--tds-boundaries` flag is removed or left dormant-green in `check.go` by the same revert — never weakened to pass.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
