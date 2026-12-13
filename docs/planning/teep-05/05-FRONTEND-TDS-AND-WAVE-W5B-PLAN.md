# Tanpopo — TEEP-05 — Frontend, TDS & Wave W5B Plan

| Attribute | Value |
|---|---|
| Document | `05` |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 3 (`PAND-71`) |
| Author (Stage 3) | Frontend Engineer (`9ae32403-0ea6-46f1-862d-3f00c946a103`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (Stage 1 verification; Stage 2 local commit `c0fec2b8b4d4c47ee21bbac30761153a6b0e62c8` on `develop`) |
| Blueprint | `TEEP-05-STAGE-1-ARCHITECTURE-BLUEPRINT-V2` (Product Architect Stage 1 package on `PAND-69`, §9 Stage 3) |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Purpose and authority

This document is the Stage 3 frontend plan for the 67-unit TEEP-05 program (`TP-IMP-0048..TP-IMP-0114`): it owns the first-party Tanpopo Design System (TDS) facade, the host-rendered declarative extension UI engine, the enterprise console experience (shell, lifecycle parity, 15-locale i18n, Studio Playground), and the Founder-gated Wave `W5B` visual-lock + native-cutover contract. It is a planning artifact: it authorizes no production code change, no visual-identity lock, and no TDS cutover.

- **Authority:** Founder authorization on `PAND-69` for TEEP-05 *planning and work-unit decomposition only*, following formal TEEP-04 acceptance under `DEC-102`. Executing any unit below requires the post-TEEP-05 implementation program and its own writer grant.
- **Companions:** [01-BASELINE-EVOLUTION-AND-RECONCILIATION.md](./01-BASELINE-EVOLUTION-AND-RECONCILIATION.md) (placement law, reconciliations R-05/R-09/R-10/R-11), [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) (waves, staged gate activation), and [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) (DAG proof, validator contract). Frontend-owned unit specifications are [`TP-IMP-0055`](./units/TP-IMP-0055.md), [`TP-IMP-0087`](./units/TP-IMP-0087.md), [`TP-IMP-0092`](./units/TP-IMP-0092.md), [`TP-IMP-0108`](./units/TP-IMP-0108.md), and [`TP-IMP-0109`](./units/TP-IMP-0109.md); §7 of this document binds UI obligations into the 30 hybrid Stage 2 units without altering their frontmatter.
- **Deferred (not this stage):** `04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md` + `validation/validate_teep05.py` (Stage 4), `06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md`, the 9 QA and 6 Platform unit specs, `00-IMPLEMENTATION-PROGRAM-INDEX.md`, `data/*.{json,csv}` registers, `docs/README.md`, and `.github/workflows/ci.yml` wiring (Stage 5). Stage 3 deliberately creates none of them, so Stage 5 generation has no drift to reconcile.
- **Epistemic boundary:** planning a frontend unit verifies nothing at runtime. `0/61` CTV and `0/480` AC stay unverified, every obligation in §7 keeps its preserved status, `visual_identity_locked` stays `false` in all planning artifacts, and `GATE-REL-07` stays `BLOCKED`.

## 2. Five-layer TDS topology and the Astryx quarantine migration

Authority: [13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md](../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §§1–4 (`ADR-CAND-15`, `DEC-CAND-14=A`, `DEC-CAND-17=A`, `ARCH-018`) and [11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md](../../teep/03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) §3. `@astryxdesign/core` + `@astryxdesign/theme-neutral` (v0.7.16) are strictly transitional RC9-baseline dependencies for Waves `W0..W5`, never couples to feature code.

```mermaid
flowchart TB
    L5["Layer 5: Declarative Extension UI (src/ui/declarative/ — tanpopo.ui.v1, 0 3P JS)"]
    L4["Layer 4: Operational Patterns (src/ui/patterns/)"]
    L3["Layer 3: Accessible Primitives (src/ui/primitives/ — 25)"]
    L2["Layer 2: Theme Engine (src/ui/theme/)"]
    L1["Layer 1: Semantic Tokens (src/ui/tokens/ — --tp-*, locked: false)"]
    Bridge["W0..W5 adapter: src/ui/adapters/astryx/ (100% quarantine)"]
    Native["W5B adapter: src/ui/adapters/tanpopo-native/ (Founder lock)"]
    L5 --> L4 --> L3 --> L2 --> L1
    L3 & L1 -.-> Bridge
    Bridge ==>|"W5B atomic swap"| Native
```

| Layer | Directory | Contract | May import |
|---|---|---|---|
| L1 tokens | `web/console/src/ui/tokens/` | `tds-tokens.contract.json` vs frozen `tds-semantic-tokens-v1.schema.json`; `@layer` order; typed helpers | nothing (zero framework/Astryx) |
| L2 theme | `web/console/src/ui/theme/` | Light/dark/system + density, zero-FOUC boot, reduced-motion, forced-colors | L1 + injected adapter hook |
| L3 primitives | `web/console/src/ui/primitives/` | 25 owned primitives (DOC-13 §3.1), strict TS props | L1–L2 + active adapter |
| L4 patterns | `web/console/src/ui/patterns/` | 11 operational patterns (DOC-13 §3.2) | L1–L3 + `lucide-react` + `src/i18n/*` only |
| L5 declarative | `web/console/src/ui/declarative/` | `tanpopo.ui.v1` host renderer ([`TP-IMP-0087`](./units/TP-IMP-0087.md)) | L1–L4 only (0 Astryx, 0 eval, 0 iframe) |
| Quarantine (W0..W5) | `web/console/src/ui/adapters/astryx/` | Sole importer of `@astryxdesign/*` + `astryx-themes.ts` | the Astryx packages (deleted in `TP-IMP-0109`) |
| Native (W5B+) | `web/console/src/ui/adapters/tanpopo-native/` | First-party headless-ARIA + `@layer` backing | L1 locked tokens (created in [`TP-IMP-0109`](./units/TP-IMP-0109.md)) |

**Migration from the RC9 starting point** (owned by [`TP-IMP-0055`](./units/TP-IMP-0055.md), sequenced before `TP-IMP-0056`): flat legacy files under `web/console/src/ui/` and direct page/shell Astryx imports are absorbed into the layered directories; existing RC9 `src/styles/*` layout sheets are preserved under the transitional cascade `@layer reset, astryx-base, astryx-theme, tds-tokens, tds-bridge, base, layout, components;` while all new/refactored surfaces consume `--tp-*` tokens. The AST boundary gate (`web/console/scripts/check-tds-boundaries.mjs` + `scripts/ci/check.go --tds-boundaries`) activates in `TP-IMP-0055` and fails on: any `@astryxdesign/*` import outside `adapters/astryx/**`; raw `#hex`/`rgb(`/`hsl(`/`oklch(`/Astryx `--color-*` in `pages/**`/`shell/**`/`patterns/**`/`declarative/**`; Astryx names inside `tanpopo.ui.v1` descriptors. Governance Amendment A text edits are owned by `TP-IMP-0048` (W0 entry); Amendment B text edits are owned by [`TP-IMP-0109`](./units/TP-IMP-0109.md) in the cutover commit. The unused `@fontsource/figtree` devDependency (`FND-019`) is removed in `TP-IMP-0055`; offline Google Sans `.woff2` stays the transitional font baseline (`CONF-T03-02`) with zero CDN requests throughout.

## 3. Layer 3 primitives and Layer 4 patterns (binding catalog)

Full normative props and WCAG rules: DOC-13 §§3.1–3.2. The tables below are the binding summary every frontend/hybrid unit must consume — pages import primitives/patterns, never adapters or Astryx directly.

| # | Primitive (L3) | Load-bearing rule |
|---:|---|---|
| 1 | `Button` | `>= 24x24px` target (`WCAG 2.5.8`); loading = `aria-busy` without width jump |
| 2 | `IconButton` | `ariaLabel` required at compile time (0 unlabeled icon buttons) |
| 3 | `TextInput` | `label htmlFor` + `aria-invalid`/`aria-describedby` (help + error ids) |
| 4 | `TextArea` | polite char counter near limit; `resize: vertical` (320px safe) |
| 5 | `Select` | zero implicit preselection when `value === null`; full keyboard model |
| 6 | `MultiSelect` | initialises `[]` on grant modals (fixes `PG-001`/`PG-012` class) |
| 7 | `Combobox` | `role=combobox` + `aria-activedescendant` (Route/Model pickers) |
| 8 | `Checkbox` | native semantics; `aria-checked=mixed` when indeterminate |
| 9 | `Switch` | `role=switch`; never color-only state (`WCAG 1.4.1`) |
| 10 | `Tabs` | roving tabindex, `tablist/tab/tabpanel` roles |
| 11 | `SegmentedControl` | ORG vs SYSTEM chains (`PG-010`); UTC vs Local TZ (`FEAT-122`) |
| 12 | `Dialog` | `aria-modal`, focus trap, Escape, focus restoration |
| 13 | `AlertDialog` | initial focus on safest control (destructive slug confirmations) |
| 14 | `Drawer` | `100vw` sheet `< 768px`; trapped focus + Escape |
| 15 | `Banner` | icon + localized prefix; `role=alert` on danger (`PG-007`/`PG-013`) |
| 16 | `Badge` | numeric counts only (`count: number`); neutral, `tabular-nums` |
| 17 | `StatusLabel` | unframed typographic label; text/icon always pair with color |
| 18 | `Table` | semantic `<table>`, `th scope`, `aria-sort` |
| 19 | `MetadataList` | semantic `<dl>`; wraps anywhere at 320px |
| 20 | `CodeBlock` | bounded local scroll only (never widens the page) |
| 21 | `CommandPalette` | `Cmd/Ctrl+K`; capability-filtered; live result announcements |
| 22 | `EmptyState` | never on HTTP 403 (`PermissionBoundary` owns denial chrome) |
| 23 | `Skeleton` | static fill under `prefers-reduced-motion` |
| 24 | `Kbd` | semantic shortcut hints, collapsible on touch viewports |
| 25 | `Stepper` | `aria-current=step` (`/setup`, pack wizards) |

| Pattern (L4) | Binding contract |
|---|---|
| `WorkspaceShell` | rail nav (neutral active, no decorative stripes), skip link, one `<h1>`, live HITL/notification badges (`DEF-020`); drawer below 1024px |
| `ScopeSwitcher` | `(org, ou, project, env)` ↔ URL params + `sessionStorage`; survives F5 (`PG-005`); sync cache clear (`PG-011`); Solo progressive hiding (`BRULE-034`) |
| `MetricStrip` | responsive grid, no nested cards, 0 overflow at 320px |
| `StackedResponsiveTable` | semantic table `>= 768px`, stacked `<dl>` rows below; 0 page scroll without overflow masking |
| `PermissionBoundary` | 403-safe chrome: notice or omission only — no `0 items` counters/CTAs (`PG-014`/`DEF-080`) |
| `FourEyesDiffBanner` | pending-change state, JCS hash/ETag, proposer ≠ approver enforced client + server |
| `PicoAmountDisplay` | string/BigInt decimal placement, zero float, `tabular-nums`, localized separators |
| `TraceWaterfall` | keyboard-navigable 12-stage waterfall + causal tree (0 payload bytes) |
| `WhatIfDiffViewer` | side-by-side/unified JCS diff; invisible/bidi runes escaped to visible `[U+XXXX]` |
| `TopologyBlastRadiusCanvas` | 8-layer keyboard-focusable DAG preview (`FEAT-140`) |
| `OperationalChart` | host SVG only, mandatory accessible-table fallback toggle |

## 4. Host-rendered declarative extension UI (`tanpopo.ui.v1`, TP-IMP-0087)

Owned by [`TP-IMP-0087`](./units/TP-IMP-0087.md) (`FEAT-104`, `LC-18`, `CTV-SEC-06`/`CTV-SEC-10` planned). Extensions contribute static JSON (manifest `ui/*.json` + per-locale dictionaries, hashed into the `.tpkg` Merkle tree), validated at pack/stage/render time against the frozen `tanpopo-ui-v1.schema.json`, persisted in `extension_ui_descriptors`, and rendered only by the host renderer in `web/console/src/ui/declarative/`.

- **7 slots:** `settings_form`, `standalone_page`, `entity_detail_tab`, `dashboard_widget`, `report_table`, `chart_panel`, `contextual_action`.
- **14 node types** each map to one TDS primitive/pattern (DOC-13 §6.1): `section`, `field.text/number/boolean/select/multi_select/secret_slot/code`, `key_value_list`, `stat_group`, `data_table`, `chart`, `alert`, `action_button`. `field.secret_slot` is write-only into the vault/broker path — zero plaintext readback to browser or guest Wasm.
- **Security fence (fail-closed):** 0 third-party JS, 0 iframes/embeds/objects, 0 raw-HTML sinks, 0 external URLs; console CSP (`default-src 'none'` … `frame-src 'none'`); `RestrictedJsonPath` depth `<= 8` with `__proto__`/`constructor`/`prototype` denylist and `Object.hasOwn` reads; `section` nesting `<= 4`, `<= 256` nodes/contribution.
- **Actions are an allowlist of three:** `admin_api_mutation` via `POST /admin/v1/extensions/{id}/ui-actions/{actionId}` (CSRF + `If-Match` + RBAC/ABAC + FORCE RLS + Four-Eyes + JCS audit), `copy_to_clipboard` (sanitized scalars only), `navigate_internal` (validated internal paths only). Invalid descriptors fail `422 invalid_declarative_ui_schema`.
- **Fault isolation:** every contribution mounts in `<ExtensionErrorBoundary>`; failures degrade to an isolated localized `Banner` and never crash `WorkspaceShell` (`AC-104-03`).

## 5. Enterprise console experience (TP-IMP-0092, hybrid consumption)

Owned by [`TP-IMP-0092`](./units/TP-IMP-0092.md) (`FEAT-120/121/122/124`, `LC-01`/`LC-04`/`LC-10`): `WorkspaceShell` + `ScopeSwitcher` + `CommandPalette`, 7-state lifecycle surfaces, the `tEnum` AST i18n gate, and the multi-dialect Studio Playground. Hybrid units (§7) own their backend endpoints and page content; `TP-IMP-0092` owns the shell/pattern/gate/playground composition they plug into. It depends on `TP-IMP-0074` (W1 exit), `TP-IMP-0087` (declarative engine), `TP-IMP-0088` (marketplace), and `TP-IMP-0090` (notifications).

### 5.1 `PG-001..014` remediation matrix (UI side)

Backend halves live in the hybrid units named; closure is never claimed by planning (certification at wave/W6 gates).

| Gap | Console contract | Owning/companion units |
|---|---|---|
| `PG-001` | Add-member role `MultiSelect` initialises `[]` (no preselected `DEVELOPER`) | `TP-IMP-0092` pattern; `TP-IMP-0059` access pages |
| `PG-002` | Expired playground keys render `EXPIRED` via `effective_status` projection + reaper | `TP-IMP-0059` (projection); `TP-IMP-0092` (display) |
| `PG-003` | All DTO enums via `tEnum(...)`; TS-AST gate in `check:i18n` fails CI on raw interpolation | `TP-IMP-0092` (gate); all hybrids (consumption) |
| `PG-004` | Deprecate/Drain/Disable/Retire/Delete UI + `409` diffs for Models, MCP servers, connections, routes | `TP-IMP-0092` surfaces; `TP-IMP-0062`/`0064`/`0095` backends |
| `PG-005` | Scope in URL params + `sessionStorage`, survives F5, session-validated | `TP-IMP-0092` (`ScopeSwitcher`) |
| `PG-006` | Playground End Session/scope-change/logout/`pagehide` revoke `pg-*` server-side (`keepalive`) | `TP-IMP-0092` |
| `PG-007` | Operations `Banner` on Valkey/unhealthy quorum signals | `TP-IMP-0056` pages; `TP-IMP-0092` Banner contract |
| `PG-008` | `--otlp-allowed-cidrs` documented + `--cli-env-parity` | `TP-IMP-0076` (non-UI; recorded for completeness) |
| `PG-009` | `--metrics-scrape-token` documented + doctor check | `TP-IMP-0075` (non-UI; recorded for completeness) |
| `PG-010` | Audit log ORG vs SYSTEM chain `SegmentedControl` | `TP-IMP-0080` pages; `TP-IMP-0092` pattern |
| `PG-011` | Scope-keyed query cache, synchronous clear on scope change | `TP-IMP-0092`; `TP-IMP-0059` consumption |
| `PG-012` | Issue-key plane picker initialises `[]`, `>= 1` plane required | `TP-IMP-0059` pages; `TP-IMP-0092` pattern |
| `PG-013` | Failed probe (`valid: false`) → danger `Banner` + `StatusLabel` + doctor hint | `TP-IMP-0061` pages |
| `PG-014` | `<PermissionBoundary>` suppresses counters/empty-states/CTAs on 403 | `TP-IMP-0092` (pattern); all hybrids (consumption) |

### 5.2 Internationalization (15 locales, offline)

Shipped set (exact): `en` (canonical source), `zh-Hans`, `zh-Hant`, `de`, `es`, `fr`, `id`, `it`, `ja`, `ko`, `pt`, `ru`, `th`, `tr`, `vi` — bundled local catalogs, `en` fallback, BCP-47 normalisation (`pt-BR→pt`, `zh-CN→zh-Hans`, `zh-TW→zh-Hant`, legacy `in→id`). Rules: zero hardcoded non-English copy in components; exhaustive `Record<Enum, I18nKey>` tables behind `tEnum`/`tErrorCode`; TS-AST gate (`check-i18n.mjs`) enforces keyset/placeholder parity + no raw enum JSX with `file:line:column` diagnostics; extension dictionaries fall back `locale → en` per key (never raw key paths). Layouts must absorb `+35%..45%` text expansion (`de`/`ru`/`fr`/`id`/`vi`) with wrapping (`min-width: 0`), `line-height >= 1.5` (`>= 1.6` for `th`/`vi`), CJK/Thai/Cyrillic fallback stacks, and a UTC ↔ Local TZ switcher in `tabular-nums`.

### 5.3 Accessibility, viewports, and bundle (applies to every UI unit)

- **WCAG 2.2 AA:** contrast `>= 4.5:1` text / `>= 3.0:1` boundaries + focus in Light and Dark; non-color differentiation (text/icon/pattern) everywhere (`1.4.1`); 100% keyboard operability, `>= 24x24px` targets (`2.5.8`), focus not obscured (`2.4.11`); `0` axe-core violations across Chromium/Firefox/WebKit at certification gates.
- **Viewports:** `scrollWidth <= clientWidth` at `320/375/768/1024/1440/1920` CSS px in all 15 locales and both modes; `overflow-x: hidden/clip` on `html`/`body`/`#root` is forbidden (statically gated) — wide artifacts scroll only inside bounded containers.
- **Bundle/air-gap:** hard `<= 250 KB` gzip synchronous initial JS (`check-bundle-size.mjs`); entry shell carries React + TDS L1–L3 core + shell/scope/permission + `en` fallback; the other 14 locales, domain routes, and heavy studios (`DeclarativeSlotHost`, Playground, What-If, Topology, Chaos) load as lazy local `go:embed` chunks; `.gz` siblings pre-generated; `0` external runtime requests; every production-UI unit re-syncs `internal/webui/dist/` (`npm run sync:embed`) and keeps `X-CSRF-Token`/`If-Match` guards intact.

## 6. Wave W5B contract: Founder lock, then native cutover

`visual_identity_locked: false` holds for all of TEEP-05 planning and Waves `W0..W5`. Final palette, typography/font families, radii, elevation, spacing density, and component aesthetics stay unlocked pending Founder Google Stitch exploration; no unit below prescribes hex values, brand fonts, or styling.

| Step | Unit | Contract |
|---|---|---|
| Entry gate | [`TP-IMP-0108`](./units/TP-IMP-0108.md) (`MANDATORY_FOUNDER_GATE`, deps `TP-IMP-0107`) | Founder Stitch approval recorded as ADR → additive `schemas/tds-semantic-tokens-v2-locked.schema.json` (locked values + dual-mode contrast) → `tds-tokens.contract.json` locked → offline OFL/Apache font audit (`THIRD_PARTY_NOTICES`). Frozen v1 schema (`const: false`) byte-identical. No approval on record = no lock, no exceptions. |
| Cutover | [`TP-IMP-0109`](./units/TP-IMP-0109.md) (deps `TP-IMP-0108`) | Atomic `adapters/astryx → adapters/tanpopo-native` swap behind unchanged L3 contracts; purge `@astryxdesign/*` + `astryx-themes.ts` (`RR-T04-SC-02` chain deleted); Amendment B + `check.go`/`check_test.go` + `pre_publish_check.go` (`GATE-REL-05`) in the same commit. 0 page/declarative rewrites. |
| Exit gate | `TP-IMP-0110` (QA & Debugger, Stage 4 spec) | Certifies the 8 cutover gates below; Founder visual sign-off required before W6. |

**The 8 W5B cutover gates** (DOC-13 §5.2; implemented by `TP-IMP-0108`/`0109`, certified by `TP-IMP-0110`): (1) zero `src/pages/**` + `src/ui/declarative/**` churn; (2) zero `tanpopo.ui.v1` breakage; (3) zero `@astryxdesign` matches in `web/console/`; (4) offline licence + zero-CDN cleanliness; (5) dual-mode WCAG contrast + 3-browser axe zero violations; (6) six-viewport zero-overflow across 15 locales; (7) `<= 250 KB` gzip initial JS; (8) Founder visual sign-off on regression snapshots. Staged-gate note (R-05): `--tds-boundaries` activates in [`TP-IMP-0055`](./units/TP-IMP-0055.md) *before* `TP-IMP-0056` — never in `TP-IMP-0048` — so no commit between `0048` and `W5B` can go red on a gate whose precondition does not exist yet.


## 7. Hybrid enrichment contract (30 Stage 2 units)

Stage 2 authored the 30 hybrid units below with `Frontend Engineer` as secondary role, owning `web/console/src/i18n/` + `internal/webui/dist/` in frontmatter, but with only the generic console paragraph. Stage 3 enriches each unit's §3 with an explicit **Stage 3 UI enrichment** block (and the matching §6 console bullet) binding: exact `src/pages/**` surface, Layer-4 patterns and Layer-3 primitives consumed, i18n key namespace, `PG-*` UI obligations where the blueprint maps them, and the loading/empty/error/403 state contract. **Frontmatter is frozen** — no ownership, dependency, feature, or path changes (per [01-BASELINE-EVOLUTION-AND-RECONCILIATION.md](./01-BASELINE-EVOLUTION-AND-RECONCILIATION.md) §9); Stage 5 register generation therefore sees no drift from this stage.

Common enrichment tail (stated per unit, never assumed): imports only via `src/ui/primitives` + `src/ui/patterns` (0 raw `@astryxdesign/*` outside `adapters/astryx/`); enums/errors only via `tEnum`/`tErrorCode`; amounts via `PicoAmountDisplay` (0 float) in `tabular-nums`; denial chrome only via `PermissionBoundary` (owned by `TP-IMP-0092`/`PG-014`); six-viewport zero-overflow; `0` axe violations; lazy chunk + `<= 250 KB` gzip; `npm run sync:embed` before exit.

| Unit (link) | Wave | Console surface (`src/pages/**`) | Layer-4 patterns bound | UI-side obligations |
|---|---|---|---|---|
| [`TP-IMP-0056`](./units/TP-IMP-0056.md) | `W0` | `operations/` | `WorkspaceShell`, `MetricStrip`, `PermissionBoundary` | `PG-007` banners; admin-listen serving (`FND-019`); smoke/OpenAPI views |
| [`TP-IMP-0059`](./units/TP-IMP-0059.md) | `W1` | `auth/`, `access/`, `orgs/` | `PermissionBoundary`, `ScopeSwitcher` | `PG-001`/`PG-012` empty-init pickers; `PG-011` cache clear; MFA step-up dialogs |
| [`TP-IMP-0060`](./units/TP-IMP-0060.md) | `W1` | `access/` | `PermissionBoundary` | federation wizards (OIDC/SAML/SCIM/WIF); `tErrorCode` denials |
| [`TP-IMP-0061`](./units/TP-IMP-0061.md) | `W1` | `providers/` | `Stepper`, `Banner`, `StatusLabel` | `PG-013` probe-failure rendering; blind two-phase wizard |
| [`TP-IMP-0062`](./units/TP-IMP-0062.md) | `W1` | `providers/` | `StackedResponsiveTable`, `AlertDialog` | LC-01 lifecycle modals; `409 resource_in_use` diff |
| [`TP-IMP-0063`](./units/TP-IMP-0063.md) | `W1` | `models/` | `PicoAmountDisplay`, `Banner` | tiered rate display; `>25%` swing quarantine warning |
| [`TP-IMP-0064`](./units/TP-IMP-0064.md) | `W1` | `models/` | `WhatIfDiffViewer`, `AlertDialog` | `PG-004` (Models half); bulk onboarding; migration advisor |
| [`TP-IMP-0068`](./units/TP-IMP-0068.md) | `W1` | `routes/` | `Combobox`, `MetricStrip` | routing policy editors; TTFT/TPOT readouts |
| [`TP-IMP-0069`](./units/TP-IMP-0069.md) | `W1` | `routes/` | `WhatIfDiffViewer`, `Banner` | Explain == Select diff; silent-downgrade warnings |
| [`TP-IMP-0071`](./units/TP-IMP-0071.md) | `W1` | `finops/` | `PicoAmountDisplay`, `StatusLabel`, `Banner` | lease/budget states; `CTV-LSE-*` only as backend evidence |
| [`TP-IMP-0072`](./units/TP-IMP-0072.md) | `W1` | `finops/` | `StackedResponsiveTable`, `PicoAmountDisplay` | rollup/chargeback tables; sealed-period immutability label |
| [`TP-IMP-0073`](./units/TP-IMP-0073.md) | `W1` | `routes/` | `Switch`, `PermissionBoundary` | cache controls incl. `X-Tanpopo-No-Cache` |
| [`TP-IMP-0075`](./units/TP-IMP-0075.md) | `W2` | `traces/` | `TraceWaterfall`, `StackedResponsiveTable` | faceted search; CSV/JSONL export actions (0 payload bytes) |
| [`TP-IMP-0076`](./units/TP-IMP-0076.md) | `W2` | `operations/` | `Banner`, `Select` | retention forms; legal-hold conflict rendering |
| [`TP-IMP-0077`](./units/TP-IMP-0077.md) | `W2` | `security/` | `Banner`, `StatusLabel` | guardrail policy editors; block-evidence (redacted) views |
| [`TP-IMP-0078`](./units/TP-IMP-0078.md) | `W2` | `security/` | `AlertDialog`, `StatusLabel` | erasure/legal-hold dual-custody confirmations |
| [`TP-IMP-0079`](./units/TP-IMP-0079.md) | `W2` | `security/` | `FourEyesDiffBanner`, `WhatIfDiffViewer` | approval queue; self-approval disabled explanation |
| [`TP-IMP-0080`](./units/TP-IMP-0080.md) | `W2` | `security/` | `SegmentedControl`, `AlertDialog` | `PG-010` ORG/SYSTEM chains; bundle export; shred confirmations |
| [`TP-IMP-0088`](./units/TP-IMP-0088.md) | `W3` | `extensions/` | `StackedResponsiveTable`, `Dialog`, `Badge` | marketplace + nutrition labels; Delta-P consent; rollback |
| [`TP-IMP-0090`](./units/TP-IMP-0090.md) | `W3` | `notifications/` | `WorkspaceShell` badges, `Banner` | Notification Center; quiet-hours forms; DLQ replay |
| [`TP-IMP-0091`](./units/TP-IMP-0091.md) | `W3` | `notifications/`, `overview/` | `Stepper`, `PermissionBoundary` | integration wizards; HITL callback surfaces |
| [`TP-IMP-0093`](./units/TP-IMP-0093.md) | `W3` | `setup/` | `Stepper`, `Dialog` | 2-step quickstart + `FirstKeyDialog` (shell from `TP-IMP-0092`) |
| [`TP-IMP-0095`](./units/TP-IMP-0095.md) | `W4` | `mcp/` | `Banner`, `StatusLabel`, `AlertDialog` | `PG-004` (MCP half); drift-quarantine warnings |
| [`TP-IMP-0096`](./units/TP-IMP-0096.md) | `W4` | `mcp/` | `Dialog`, `Combobox` | delegated-OAuth consent; tool-search/compaction previews |
| [`TP-IMP-0097`](./units/TP-IMP-0097.md) | `W4` | `agents/` | `StatusLabel`, `StackedResponsiveTable` | LF A2A states (incl. widened pre-contraction set); causal trees |
| [`TP-IMP-0098`](./units/TP-IMP-0098.md) | `W4` | `prompts/` | `SegmentedControl`, `CodeBlock`, `WhatIfDiffViewer` | env-alias switching; GitOps diff/preview |
| [`TP-IMP-0099`](./units/TP-IMP-0099.md) | `W4` | `evals/` | `Dialog`, `Banner`, `OperationalChart` | run launchers; budget-cap halt rendering; accessible results |
| [`TP-IMP-0103`](./units/TP-IMP-0103.md) | `W5` | `operations/` | `WhatIfDiffViewer`, `TopologyBlastRadiusCanvas` | What-If replay; blast-radius preview; Chaos Studio forms |
| [`TP-IMP-0104`](./units/TP-IMP-0104.md) | `W5` | `operations/` | `WhatIfDiffViewer`, `AlertDialog`, `Banner` | revision diffs; non-resurrecting rollback; drift banners |
| [`TP-IMP-0106`](./units/TP-IMP-0106.md) | `W5` | `operations/` | `StackedResponsiveTable`, `StatusLabel` | Update Center; advisory feed; fleet enrollment forms |

## 8. Verification summary (planned, never claimed)

Each frontend unit's §6 binds executable proof for its implementation PR: boundary/AST gates (`--tds-boundaries`, `check:i18n`), `npm run typecheck && npm test && npm run build && npm run sync:embed`, bundle-size gate, axe zero-violation runs, six-viewport sweeps, and unit-specific negative tests (misplaced Astryx import, raw enum interpolation, prototype-pollution path, 403 chrome leak, surviving `@astryxdesign` reference). Wave certification stays with the QA exit gates (`TP-IMP-0058` incl. TDS-boundary audit, `TP-IMP-0094` incl. `<= 250 KB` + 15-locale axe suite, `TP-IMP-0110` W5B gates, `TP-IMP-0111` full CTV/AC live certification). At TEEP-05 exit every frontend verification item is `PLANNED`; `production_runtime_verified` remains `false` everywhere.

## 9. Sequencing and hand-offs

- **Within Stage 3:** [`TP-IMP-0055`](./units/TP-IMP-0055.md) (`W0`, deps `TP-IMP-0048`) must land before `TP-IMP-0056` UI work in the implementation program; [`TP-IMP-0087`](./units/TP-IMP-0087.md) (`W3`, deps `TP-IMP-0085`) gates `TP-IMP-0088`/`0090`/`0092`; [`TP-IMP-0092`](./units/TP-IMP-0092.md) gates `TP-IMP-0093` setup UI; [`TP-IMP-0108`](./units/TP-IMP-0108.md) (`W5B`, deps `TP-IMP-0107`) gates [`TP-IMP-0109`](./units/TP-IMP-0109.md), which gates QA-owned `TP-IMP-0110`. All dependency IDs above satisfy the monotonic acyclic DAG in [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) (108 edges, 41-unit critical path includes `0055` as `0056` prerequisite and `0108 → 0109 → 0110`).
- **To Stage 4 (QA & Debugger):** `validate_teep05.py` must enforce the UI-completeness rule (doc 03 §5.5: production-UI units own `i18n/` + `internal/webui/dist/`) plus: frontend frontmatter parity with the blueprint, the 30 enrichment blocks present, `visual_identity_locked: false` in every Stage 3 artifact except the `TP-IMP-0108` lock-record semantics, and negative mutations (drop an enrichment block, flip the lock early, strip an i18n path) failing closed.
- **To Stage 5 (Platform & Release):** registers/`00` index generate from frontmatter only — Stage 3 changes no frontmatter inventory, so generated `data/*` needs no enrichment reconciliation. `--tds-boundaries` CI expectations in `check.go` are an implementation-program concern (`TP-IMP-0055` execution), not TEEP-05 planning wiring; Stage 5 wires only `validate_teep05.py` into CI Stage 2.
- **Reservations:** `TP-IMP-0110`'s own spec (Stage 4) certifies §6's 8 gates — this document does not pre-certify them; founder Stitch approval is an external human input that no stage can manufacture; projected post-cutover bundle size (`~115–145 KB`) remains a hypothesis until `TP-IMP-0110` measures it.

## 10. Reservations and open hand-offs

- 15 of 67 unit specs (9 QA + 6 Platform), docs `04`/`06`, the index/registers, and the TEEP-05 validator do not exist yet; §5 totals describe the program, and Stage 5 generation — not this document — is the proof point.
- Hybrid enrichment is body-only by design (§7): if Stage 4/6 review finds a UI obligation that needs frontmatter (new path or owner), it must be raised as a blocking finding for Tech Lead routing, never silently edited here — frontmatter is the Stage 5 SSOT.
- No production implementation, visual lock, or Astryx removal is authorized by this document. The W5B entry point remains `TP-IMP-0108` under its `MANDATORY_FOUNDER_GATE` after Waves `W0..W5` complete in the implementation program.
