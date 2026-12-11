# 13 — Normative Specification: First-Party Tanpopo Design System (`TDS`), Transitional Astryx Adapter Quarantine (`Waves W0..W5`), Unlocked `Wave W5B` Design Contract (`Google Stitch`), Declarative Extension UI (`tanpopo.ui.v1`), `15`-Locale i18n, `WCAG 2.2 AA` & `<= 250 KB` Bundle Budget

- **Document ID:** `TEEP-04-DOC-13`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Branch:** `develop` *(synchronized via `--ff-only` from `origin/main` at merge commit `032e7d5d742134833abd0eb85aa262da8ea39d69` under `DEC-099`)*
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)** *(Ratifying `ADR-CAND-15`, `CONF-T03-01`, and `CONF-T03-02`)*
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TANPOPO-CONSOLE` & `ASTRYX` UI governance blocks in `AGENTS.md` / `GEMINI.md` preserved untouched in `TEEP-04`; `TEEP-05` wave planning, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**).*
- **Visual Identity & Typography Lock Status:** **`100% UNLOCKED (`visual_identity_locked: false`) — DEFERRED PENDING FOUNDER EXPLORATION IN GOOGLE STITCH AT WAVE W5B`**
- **Normative Anchors & Machine-Validated Schemas:**
  - [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`)
  - [`06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md`](./06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md) (`FEAT-098, 104, 112, 119..124`)
  - [`08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md`](./08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md) (`FEAT-139, 140, 143`)
  - [`ADR-CAND-15`](../03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md), `DEC-CAND-14=A`, `DEC-CAND-17=A`, `ARCH-018`, `NFR-012..015`, `NFR-018`, `BRULE-030, 034, 044, 045, 049, 050`
  - [`contracts/schemas/tds-semantic-tokens-v1.schema.json`](./contracts/schemas/tds-semantic-tokens-v1.schema.json) (`$id: https://schemas.tanpopo.dev/ui/tds-semantic-tokens-v1.schema.json`)
  - [`contracts/schemas/tanpopo-ui-v1.schema.json`](./contracts/schemas/tanpopo-ui-v1.schema.json) (`$id: https://schemas.tanpopo.dev/ui/tanpopo-ui-v1.schema.json`)

---

## 1. Executive Scope & `5`-Layer First-Party `TDS` Architecture (`web/console/src/ui/`)

Per `ADR-CAND-15` (`DEC-100`), `@astryxdesign/core` and `@astryxdesign/theme-neutral` are **strictly transitional RC9 baseline dependencies** (`Waves W0..W5`), **not** Tanpopo's permanent UI architecture. To guarantee that all `40+` `SCEN-E` enterprise workspaces and all third-party `.tpkg` UI contributions (`FEAT-104`) survive the planned post-core cutover to a Founder-directed native design language (`Wave W5B`) with **`0` feature-page rewrites and `0` `.tpkg` manifest breakages**, `web/console/src/ui/` is architected as a strict **five-layer semantic facade**:

```mermaid
flowchart TB
    L5["Layer 5: Host-Rendered Declarative Extension UI Engine (src/ui/declarative/ — tanpopo.ui.v1 JSON Schema, 0 3P JS, 0 Iframes)"]
    L4["Layer 4: Operational Domain Patterns (src/ui/patterns/ — WorkspaceShell, ScopeSwitcher, MetricStrip, StackedResponsiveTable, PermissionBoundary, FourEyesDiffBanner, PicoAmountDisplay, TraceWaterfall, WhatIfDiffViewer)"]
    L3["Layer 3: Headless & Accessible Primitives Facade (src/ui/primitives/ — 25 Owned Strict-TS Components)"]
    L2["Layer 2: Theme Mode, Contrast & Density Provider (src/ui/theme/ — Light/Dark/System, Zero-FOUC, Forced-Colors, Reduced-Motion)"]
    L1["Layer 1: Semantic Token Role Contract (src/ui/tokens/ — --tp-* Roles; visual_identity_locked: false)"]
    Bridge["Transitional Backing Adapter (Waves W0..W5 ONLY): src/ui/adapters/astryx/** (100% Quarantine of @astryxdesign/*)"]
    Native["Native First-Party Backing Implementation (Wave W5B Cutover): src/ui/adapters/tanpopo-native/** (Founder Google Stitch Lock; Drop @astryxdesign/*)"]

    L5 --> L4 --> L3 --> L2 --> L1
    L3 & L1 -. "Waves W0..W5" .-> Bridge
    Bridge ==>|"Wave W5B Atomic Swap (0 Page / Extension Rewrites)"| Native
```

### 1.1 Canonical Source-Tree Topology (`web/console/src/ui/`)

| Layer & Directory | Owned Files & Responsibilities | Allowed Upstream UI Imports |
|---|---|---|
| **Layer 1 (`src/ui/tokens/`)** | `tds-tokens.contract.json` (`validated against tds-semantic-tokens-v1.schema.json`), `layers.css` (`@layer` declaration order), `tokens.ts` (typed CSS variable helpers). | Zero runtime JS framework or `@astryxdesign/*` imports. |
| **Layer 2 (`src/ui/theme/`)** | `TanpopoThemeProvider.tsx`, `useThemeMode.ts`, `density.ts` (`default \| compact`), synchronized with `public/theme-init.js` for zero-FOUC boot across `/setup`, `/login`, and post-login routes. | Layer 1 (`tokens/`) + active adapter theme hook via dependency injection. |
| **Layer 3 (`src/ui/primitives/`)** | Public TypeScript prop contracts & accessibility wrappers for all **`25` canonical `TDS` primitives** (§3.1). | Layer 1–2 + active backing adapter (`adapters/astryx` in `W0..W5`; `adapters/tanpopo-native` in `W5B+`). |
| **Layer 4 (`src/ui/patterns/`)** | Domain-grade operational compositions (§3.2): `WorkspaceShell`, `ScopeSwitcher`, `MetricStrip`, `StackedResponsiveTable`, `PermissionBoundary`, `FourEyesDiffBanner`, `PicoAmountDisplay`, `TraceWaterfall`, `WhatIfDiffViewer`, `TopologyBlastRadiusCanvas`, `OperationalChart`. | **Exclusively** Layers 1–3 + `lucide-react` + `src/i18n/*` (`0` `@astryxdesign/*` imports). |
| **Layer 5 (`src/ui/declarative/`)** | `DeclarativeSlotHost.tsx`, `SemanticNodeRenderer.tsx`, `jsonPathBinding.ts`, `ExtensionErrorBoundary.tsx` implementing `contracts/schemas/tanpopo-ui-v1.schema.json` (§6). | **Exclusively** Layers 1–4 (`0` `@astryxdesign/*`, `0` `eval`, `0` `dangerouslySetInnerHTML`, `0` `<iframe>`). |
| **Adapter Quarantine (`src/ui/adapters/astryx/`)** | `token-bridge.css`, `AstryxThemeBridge.tsx`, `primitives-astryx.tsx`. **Sole directory permitted to import `@astryxdesign/core/*`, `@astryxdesign/theme-neutral`, or `astryx-themes.ts` during `Waves W0..W5`.** | `@astryxdesign/core`, `@astryxdesign/theme-neutral` (`deleted in Wave W5B`). |

---

## 2. Layer 1 & Layer 2 Specification: Semantic Token Role Contract (`tds-semantic-tokens-v1.schema.json`) & Theme Engine

### 2.1 `1:1` Alignment with `tds-semantic-tokens-v1.schema.json`

Every `TDS` token manifest MUST validate strictly against [`contracts/schemas/tds-semantic-tokens-v1.schema.json`](./contracts/schemas/tds-semantic-tokens-v1.schema.json) (`schema_version: "tanpopo.tds.tokens.v1"`, `design_system_id: "tanpopo-design-system"`):

1. **Top-Level Governance Locks:**
   - `visual_identity_locked`: **`false`** (`const: false` in `TEEP-04`; every `ColorRoleToken.locked_visual_value`, `ScaleRoleToken.locked_visual_value`, and `TypographyRoleToken.locked_font_family` MUST equal `null` so zero `#hex`, `rgb()`, `oklch()`, `px` corner radii, or permanent font-family strings are prematurely frozen prior to `Wave W5B`).
   - `wave_cutover`: **`"W5B"`**
   - `stitch_exploration_status`: **`"DEFERRED_PENDING_FOUNDER_GOOGLE_STITCH_APPROVAL"`**
2. **All `9` Required `token_roles` Groups (`^--tp-(surface|text|border|action|status|space|radius|font|z)-[a-z0-9-]+$`):**

| Token Group (`token_roles.*`) | Schema Minimum | Canonical `--tp-*` Custom Properties & Semantic Roles (`locked_visual_value: null` in `TEEP-04`) | Contrast / Structural Pairing Rule |
|---|---:|---|---|
| **`surface`** | `>= 5` | `--tp-surface-canvas` (root page background), `--tp-surface-raised` (primary panel/row container — zero nested cards), `--tp-surface-overlay` (dialogs, drawers, popovers, command palette), `--tp-surface-sunken` (code blocks, input wells, metric strip wells), `--tp-surface-selected` (neutral active sidebar rail item & selected table row). | Paired against `--tp-text-primary` (`>= 4.5:1` in both `light` and `dark`). |
| **`text`** | `>= 5` | `--tp-text-primary` (body & headings), `--tp-text-secondary` (supporting metadata & labels), `--tp-text-muted` (placeholders & disabled hints; active hints `>= 4.5:1`), `--tp-text-inverse` (tooltip/inverse surfaces), `--tp-text-on-accent` (foreground on primary/destructive solid actions). | Explicit `contrast_pair_var` required on every entry. |
| **`border`** | `>= 4` | `--tp-border-subtle` (hairline row dividers), `--tp-border-default` (resting form control & table borders `>= 3.0:1` when boundary-defining), `--tp-border-strong` (hovered/active control borders), `--tp-border-focus` (keyboard `:focus-visible` ring `>= 3.0:1` against adjacent surface). | Non-text UI boundary contrast `>= 3.0:1` (`WCAG 1.4.11`). |
| **`action`** | `>= 4` | `--tp-action-primary-bg`, `--tp-action-secondary-bg`, `--tp-action-ghost-bg`, `--tp-action-destructive-bg` *(plus paired `*-fg` and `*-hover-bg` tokens)*. | Destructive hue reserved strictly for irreversible/high-risk mutations (`delete`, `shred`, `kill-switch`, `revoke`). |
| **`status`** | `>= 5` | `--tp-status-neutral-fg`, `--tp-status-info-fg`, `--tp-status-success-fg`, `--tp-status-warning-fg`, `--tp-status-danger-fg` *(plus subtle banner background counterparts `--tp-status-{tone}-bg`)*. | `>= 4.5:1` text contrast on both `--tp-surface-canvas` and `--tp-surface-raised`; never used as decorative stripes. |
| **`spacing`** | `>= 6` | `--tp-space-0`, `--tp-space-1`, `--tp-space-2`, `--tp-space-3`, `--tp-space-4`, `--tp-space-6`, `--tp-space-8`, `--tp-space-12`. | Scales proportionally under `density="compact"` vs `density="default"`. |
| **`radius`** | `>= 5` | `--tp-radius-none`, `--tp-radius-sm`, `--tp-radius-md`, `--tp-radius-lg`, `--tp-radius-full`. | Final corner geometry unlocked for Google Stitch (`Wave W5B`). |
| **`typography`** | `>= 2` | `--tp-font-sans` (`font_role: "ui_sans"`, `requires_offline_ofl_or_apache2_woff2: true`, `tabular_nums_default: false`, `locked_font_family: null`) and `--tp-font-mono` (`font_role: "technical_monospace"`, `requires_offline_ofl_or_apache2_woff2: true`, `tabular_nums_default: true`, `locked_font_family: null`). | `font-variant-numeric: tabular-nums` enforced across `resource_ids`, `sha256_digests`, `durations_ms`, `monetary_pico_and_micro_usd`, and `utc_timestamps`. |
| **`z_index`** | `>= 5` | `--tp-z-base` (`0`), `--tp-z-sticky` (`100`), `--tp-z-drawer` (`400`), `--tp-z-modal` (`600`), `--tp-z-popover` (`700`), `--tp-z-toast` (`900`). | Deterministic stacking (`0..1000`); nested portals (`Select`/`Combobox` inside `Dialog`/`Drawer`) resolve via `--tp-z-popover > --tp-z-modal`. |

### 2.2 CSS Cascade `@layer` Contract & `<TanpopoThemeProvider>` (Layer 2)

1. **Deterministic CSS `@layer` Order:**
   - Transitional `Waves W0..W5`: `@layer reset, astryx-base, astryx-theme, tds-tokens, tds-bridge, base, layout, components;` (preserving existing RC9 layout sheets while routing all new/refactored components through `--tp-*` tokens).
   - Post-Cutover `Wave W5B`: `@layer reset, tds-tokens, tds-base, tds-primitives, tds-patterns;` (`astryx-base`, `astryx-theme`, and `tds-bridge` deleted cleanly).
2. **`<TanpopoThemeProvider>` Contract (`src/ui/theme/TanpopoThemeProvider.tsx`):**
   - Synchronizes `mode: "light" | "dark" | "system"` with `localStorage["tanpopo-console-theme"]` and pre-paint `public/theme-init.js` (`data-tp-theme="light|dark"` on `<html>`), covering `/setup`, `/login`, and all authenticated routes with `0` Flash of Unstyled/Wrong-Theme Content (`FOUC`).
   - Supports `density: "default" | "compact"` (`data-tp-density`), honors `@media (prefers-reduced-motion: reduce)` (collapsing transition/animation durations to `<= 0.01ms`), and maps `@media (forced-colors: active)` onto system `Canvas`, `CanvasText`, `ButtonText`, `Highlight`, and `LinkText` keywords.

---

## 3. Layer 3 & Layer 4 Specification: `25` Accessible Primitives & Enterprise Operational Patterns

### 3.1 Layer 3 — Headless/Accessible Primitives Facade (`web/console/src/ui/primitives/`)

Feature pages (`src/pages/**`), shell modules (`src/shell/**`), operational patterns (`src/ui/patterns/**`), and the declarative renderer (`src/ui/declarative/**`) MUST consume exclusively these **`25` first-party `TDS` primitives**:

| # | Primitive (`src/ui/primitives/`) | Core TypeScript Props (`Strict TS 5.9`) | Normative Semantic, Keyboard & `WCAG 2.2 AA` Rules |
|---:|---|---|---|
| `1` | **`Button`** | `tone?: "primary" \| "secondary" \| "ghost" \| "danger"`, `size?: "sm" \| "md"`, `loading?: boolean`, `disabled?: boolean`, `type?: "button" \| "submit"` | Minimum `24x24 CSS px` target (`WCAG 2.5.8`); `loading` sets `aria-busy="true"` without layout-width jump. |
| `2` | **`IconButton`** | `icon: LucideIcon`, `ariaLabel: string` *(required!)*, `tone?: "neutral" \| "ghost" \| "danger"` | Compile-time error if `ariaLabel` is omitted (`0` unlabeled icon buttons). |
| `3` | **`TextInput`** | `id`, `label`, `value`, `onChange`, `type?: "text" \| "password" \| "email" \| "url" \| "search"`, `monospace?: boolean`, `error?: string`, `helpText?: string` | Associates `<label htmlFor>`, `aria-invalid`, and `aria-describedby` (`helpId` + `errorId`) deterministically. |
| `4` | **`TextArea`** | `id`, `label`, `value`, `onChange`, `rows?: number`, `maxLength?: number`, `monospace?: boolean`, `error?: string` | Character counter announced politely near limit; horizontal resize disabled (`resize: vertical`) to preserve `320px` width. |
| `5` | **`Select`** | `id`, `label`, `options: ReadonlyArray<{value: string; label: string; disabled?: boolean}>`, `value: string \| null`, `placeholder?: string` | **Zero implicit preselection** when `value === null`; supports Arrow/Home/End/Typeahead/Escape inside portals. |
| `6` | **`MultiSelect`** | `id`, `label`, `options`, `values: ReadonlyArray<string>`, `onChange`, `emptyHint?: string` | Initializes to `[]` on security-grant modals (`remediating PG-001` role picker & `PG-012` plane picker). |
| `7` | **`Combobox`** | `id`, `label`, `items`, `value`, `onSelect`, `onQueryChange`, `groupBy?: string` | WAI-ARIA `1.2` `role="combobox"` + `aria-activedescendant` (`powers unified Route + LogicalModel Playground selector FEAT-124`). |
| `8` | **`Checkbox`** | `id`, `label`, `checked: boolean \| "indeterminate"`, `onChange`, `description?: string` | Native `<input type="checkbox">` semantics (`aria-checked="mixed"` on indeterminate). |
| `9` | **`Switch`** | `id`, `label`, `checked: boolean`, `onChange`, `disabled?: boolean` | `role="switch"` + visible state label/thumb geometry (`never color-only per WCAG 1.4.1`). |
| `10` | **`Tabs`** | `tabs: ReadonlyArray<{id: string; label: string; count?: number}>`, `activeId`, `onChange` | Roving `tabIndex` (`ArrowLeft`/`ArrowRight`/`Home`/`End`), automatic or manual activation, `role="tablist"`/`"tab"`/`"tabpanel"`. |
| `11` | **`SegmentedControl`** | `ariaLabel: string`, `options: ReadonlyArray<{value: T; label: string}>`, `value: T`, `onChange` | Powers `ORG` vs `SYSTEM` audit chain toggle (`PG-010`) and `UTC` vs `Local TZ` timestamp switch (`FEAT-122`). |
| `12` | **`Dialog`** | `open: boolean`, `onClose`, `title: string`, `description?: string`, `footer?: ReactNode` | `role="dialog"` `aria-modal="true"`, strict Tab focus trap, `Escape` dismissal, and deterministic focus restoration to trigger element on close. |
| `13` | **`AlertDialog`** | `open: boolean`, `onCancel`, `onConfirm`, `title`, `description`, `confirmLabel`, `tone: "warning" \| "danger"`, `confirmationSlug?: string` | `role="alertdialog"`; initial focus lands on safest (`Cancel` or slug input) control for destructive actions (`shred`, `kill-switch`, `delete`). |
| `14` | **`Drawer`** | `open: boolean`, `onClose`, `title: string`, `side?: "right"`, `width?: "md" \| "lg" \| "xl"` | Full-width `100vw` sheet at `< 768 px` (`0` horizontal overflow at `320 px`); trapped focus + `Escape` close. |
| `15` | **`Banner`** | `tone: "neutral" \| "info" \| "success" \| "warning" \| "danger"`, `title: string`, `children?: ReactNode`, `action?: ReactNode` | Semantic icon + localized prefix (`WCAG 1.4.1`); `role="alert"` on `danger`, `role="status"` otherwise (`remediating PG-007` & `PG-013`). |
| `16` | **`Badge`** | `count: number`, `max?: number` *(default `999`)* | **Strictly numeric counts only** (`count: number` — TypeScript rejects `string` children at compile time; neutral styling, `tabular-nums`). |
| `17` | **`StatusLabel`** | `tone: "neutral" \| "info" \| "success" \| "warning" \| "danger"`, `label: string`, `icon?: LucideIcon` | **Unframed semantic typographic label** (`0` colored pill backgrounds, `0` borders, `0` decorative dots; pairs `--tp-status-*-fg` with explicit localized status word + optional shape icon for `WCAG 1.4.1`). |
| `18` | **`Table`** | `columns`, `rows`, `rowKey`, `caption?: string`, `sortState?`, `onSort?` | Semantic `<table>`, `<th scope="col">`, `aria-sort`, neutral row hover/selection (`composed into StackedResponsiveTable for < 768 px`). |
| `19` | **`MetadataList`** | `items: ReadonlyArray<{term: string; description: ReactNode; monospace?: boolean}>` | Semantic `<dl>` / `<dt>` / `<dd>` wrapping cleanly at `320 px` (`overflow-wrap: anywhere` on long ARNs/hashes). |
| `20` | **`CodeBlock`** | `code: string`, `language: "json" \| "yaml" \| "cel" \| "bash" \| "typescript" \| "python" \| "go" \| "text"`, `copyable?: boolean` | Bounded internal `<pre>` scroll (`max-width: 100%; overflow-x: auto`) so long lines never widen `document.documentElement.scrollWidth`. |
| `21` | **`CommandPalette`** | `open: boolean`, `onOpenChange`, `commands`, `recentScopes` | Global `Cmd/Ctrl+K` shortcut (`FEAT-121`), RBAC-filtered actions/routes/docs, screen-reader result-count `aria-live` announcements. |
| `22` | **`EmptyState`** | `title: string`, `description: string`, `icon?: LucideIcon`, `primaryAction?: ReactNode` | **Never rendered on `HTTP 403`** (`guarded by <PermissionBoundary>`, `PG-014`). |
| `23` | **`Skeleton`** | `lines?: number`, `height?: "sm" \| "md" \| "lg"` | Respects `prefers-reduced-motion: reduce` (static subtle fill instead of shimmer animation). |
| `24` | **`Kbd`** | `keys: ReadonlyArray<string>` | Semantic `<kbd>` shortcut hint (`e.g., Ctrl + K`), hidden or collapsed cleanly on touch-only `320 px` viewports. |
| `25` | **`Stepper`** | `steps: ReadonlyArray<{id: string; label: string; status: "complete" \| "current" \| "upcoming"}>` | `aria-current="step"` (`powers 2-step /setup quickstart FEAT-119 & Solution Pack wizard FEAT-147`). |

### 3.2 Layer 4 — Operational Domain Patterns (`web/console/src/ui/patterns/`) & `PG-001..014` Remediation Contract

1. **`WorkspaceShell`:** Persistent vertical left navigation rail (`neutral active state — 0 horizontal top nav bars, 0 orange/decorative active stripes`), skip-to-main-content link (`<a href="#tp-main">`), single concise `<h1>` per route, and live SSE/Valkey badge synchronization for pending Four-Eyes / `SM-06` HITL approvals and unread notifications (`remediating DEF-020`). Collapses into an accessible `Drawer` toggle at `< 1024 px`.
2. **`ScopeSwitcher` (`PG-005`, `PG-011`, `BRULE-034`):** Synchronizes `(org, ou, project, env)` bidirectionally with URL search parameters (`?org=org_*&ou=ou_*&project=prj_*&env=env_*`) + `sessionStorage` fallback so `F5` reload preserves exact scope (`PG-005`), synchronously invalidates/clears scope-keyed query state on transition (`remediating PG-011` stale member rows), and progressively hides `Org`, `OrgUnit`, and `Environment` pickers on single-org/single-project Solo deployments (`BRULE-034`).
3. **`MetricStrip`:** Responsive CSS Grid (`auto-fit, minmax(min(100%, 11rem), 1fr)`) rendering operational KPIs without nested cards (`0` overflow at `320 px`).
4. **`StackedResponsiveTable`:** Renders semantic `Table` at `>= 768 px` and automatically pivots into stacked `<dl>` row blocks with localized field labels at `320–767 px`, guaranteeing `0` page-level horizontal scroll without `overflow-x: hidden/clip`.
5. **`PermissionBoundary` (`PG-014`, `DEF-080`, `BRULE-030`):** Wraps every workspace route, widget, and mutation CTA (`<PermissionBoundary required="security:killswitch:manage">`). On missing session capability or `HTTP 403`, renders **only** a concise localized access-restricted notice (or omits optional sub-widgets/CTAs cleanly) — **never** rendering `"0 items"` `MetricStrip`/`EmptyState` counters or ungated action buttons (`AC-121-02`).
6. **`FourEyesDiffBanner` (`FEAT-068`, `BRULE-031`):** Displays pending `admin_change_requests` state (`LC-11`), `payload_jcs_sha256`, `base_etag`, and enforces client + server `approver_principal_id !== proposer_principal_id` (`disabling self-approval with explicit localized explanation`).
7. **`PicoAmountDisplay` (`ADR-CAND-08`):** Formats `*_pico_str` (`"0"` .. `38`-digit ASCII integer) and `*_micros` using pure string/BigInt decimal placement (**zero `parseFloat` / `Number()` precision loss!**) inside `--tp-font-mono` `font-variant-numeric: tabular-nums`, honoring localized group separators and trimming trailing sub-cent zeros unless `precision="exact-pico"` is toggled.
8. **`TraceWaterfall` (`FEAT-047`, `FEAT-087`):** Keyboard-navigable `12`-stage horizontal latency waterfall + expandable Cross-Plane (`LLM` + `MCP` + `A2A`) Causal Tree view displaying `direct_leaf_spend` vs `rolled_up_tree_spend` (`0` payload bytes).
9. **`WhatIfDiffViewer` (`FEAT-076`, `139`, `143`):** Side-by-side / unified `320 px`-stacked JCS structural diff viewer that escapes invisible `GlassWorm` tags (`U+E0000..U+E007F`), zero-width joiners, and bidi overrides into explicit visible `[U+XXXX]` tokens (`preventing homograph/invisible-prompt-injection review deception`), paired with `TopologyBlastRadiusCanvas` (`8`-layer keyboard-focusable DAG `FEAT-140`) and `OperationalChart` (pure SVG + mandatory `accessible_table_fallback` toggle).

---

## 4. Transitional `@astryxdesign/*` Adapter Quarantine (`Waves W0..W5`) & Governance Amendments

### 4.1 Hard Adapter Isolation Boundary (`tds-semantic-tokens-v1.schema.json` `transitional_bridge`)

During implementation `Waves W0..W5`, `100%` of `@astryxdesign/core`, `@astryxdesign/theme-neutral`, and `astryx-themes.ts` usage is quarantined inside **`web/console/src/ui/adapters/astryx/`**:
- **Static AST Import Gate (`scripts/ci/check.go --ui-layout` + `web/console/scripts/check-tds-boundaries.mjs`):** Parses the TypeScript AST of every `.ts`/`.tsx` and `.css` file under `web/console/src/` and fails CI (`non-zero exit`) if:
  1. Any file outside `web/console/src/ui/adapters/astryx/**` contains an `import` / `export ... from` / `require` / `@import` referencing `@astryxdesign/*` or `astryx-themes`;
  2. Any file in `src/pages/**`, `src/shell/**`, `src/ui/patterns/**`, or `src/ui/declarative/**` hardcodes raw `#hex`, `rgb(`, `hsl(`, `oklch(` colors, or Astryx-specific `--color-*` CSS variables instead of `--tp-*` semantic tokens; or
  3. Any `tanpopo.ui.v1` schema or `.tpkg` descriptor contains Astryx prop/component names.
- **Transitional Offline Font Hygiene (`CONF-T03-02`, `FND-019`):**
  - Existing self-hosted `Google Sans` (`SIL OFL 1.1`) `.woff2` subsets in `web/console/assets/fonts/` (`latin`, `latin-ext`, `cyrillic`, `thai`, `vietnamese`) remain wired in `Waves W0..W5` **solely** as a zero-CDN air-gap transitional baseline (`transitional_font_family` in `tds-semantic-tokens-v1.schema.json`).
  - Reconciles `FND-019` font-drift audit: removes both historical `@fontsource-variable/inter` prose references in architecture/UI docs and the unused `@fontsource/figtree` `devDependency` in `web/console/package.json:29` (`remove_unused_figtree_in_w0: true`) in `Wave W0`.

### 4.2 Controlled Two-Step `AGENTS.md` / `GEMINI.md` UI Governance Amendments

Per `TEEP-04` boundaries, the `TANPOPO-CONSOLE` and `ASTRYX` UI blocks in [`AGENTS.md`](../../../AGENTS.md) and [`GEMINI.md`](../../../GEMINI.md) remain **100% untouched** during `TEEP-04`. Upon Founder gate approval, two controlled UI governance amendments execute in lockstep with code milestones:
1. **Governance Amendment A (`Wave W0` — Boundary Establishment):** Updates `AGENTS.md`, `GEMINI.md`, `web/console/AGENTS.md`, and `scripts/ci/check.go --ui-layout` to: (a) mandate `src/ui/{primitives,patterns}` imports across all `W1..W5` feature work while quarantining `@astryxdesign/*` inside `src/ui/adapters/astryx/**`, (b) scope the `<!-- ASTRYX:START -->` `"No <div>"` rule strictly to `adapters/astryx/**` so `TDS` semantic HTML (`<main>`, `<nav>`, `<section>`, `<table>`, `<dl>`) operates cleanly in Layers 3–5, (c) remove unused `@fontsource/figtree`, and (d) annotate `ADR-0007` as *Transitional Baseline (`Waves W0..W5`, Superseded at `Wave W5B`)*.
2. **Governance Amendment B (`Wave W5B` — Post-Google Stitch Cutover):** Records the Founder-approved `TDS` Visual Identity ADR, deletes `src/ui/adapters/astryx/**`, `astryx-themes.ts`, `@astryxdesign/core`, `@astryxdesign/theme-neutral`, and `@astryxdesign/cli` from `web/console/package.json`, and removes the `<!-- ASTRYX:START -->`..`<!-- ASTRYX:END -->` block from `AGENTS.md` and `GEMINI.md`.

---

## 5. `Wave W5B` Unlocked Design-Exploration Contract (`Google Stitch`) & Cutover Acceptance Criteria

### 5.1 Normative Declaration of Unlocked Design Dimensions (`TEEP-04` -> `Wave W5B`)

> [!IMPORTANT]
> **Founder Design Exploration Space Preserved (`100%` Unlocked in `TEEP-04`):**
> Final visual identity, brand expression, light & dark color palette values, typography / font family selection (`--tp-font-sans` & `--tp-font-mono`), typographic scale & weights, corner radii (`--tp-radius-*`), elevation/shadows/borders, spacing density (`--tp-space-*`), and micro-interaction/component aesthetics remain **`100%` UNLOCKED (`visual_identity_locked: false`)** throughout `TEEP-04` and `Waves W0..W5` pending the Founder's design exploration in **Google Stitch** and formal Founder design sign-off at **`Wave W5B`**.

No engineer or subagent in `Waves W0..W5` may treat transitional Astryx Neutral grays, corner radii, or the transitional `Google Sans` `.woff2` asset as permanent brand decisions, nor embed visual assumptions outside `src/ui/tokens/` and `src/ui/adapters/`.

### 5.2 `Wave W5B` Google Stitch Ingestion & Zero-Regression Cutover Acceptance Criteria

When the Founder approves the **Google Stitch** visual direction at `Wave W5B`, engineering ingests the locked Stitch token values and self-hosted `SIL OFL 1.1` / `Apache-2.0` `.woff2` font subsets into `src/ui/tokens/` + `src/ui/adapters/tanpopo-native/` and MUST pass all **`8` `Wave W5B` Cutover Gates**:

1. **Zero Workspace/Feature JSX Churn:** `git diff` across `web/console/src/pages/**` and `web/console/src/ui/declarative/**` during the `adapters/astryx` -> `adapters/tanpopo-native` swap requires **`0` structural or prop-signature rewrites**.
2. **Zero `.tpkg` Extension Breakage:** `100%` of `tanpopo.ui.v1` descriptors in `extension_ui_descriptors` render identically against native `TDS` primitives with `0` schema changes.
3. **Complete `@astryxdesign/*` Dependency Removal:** `grep -rn "@astryxdesign" web/console/` returns `0` matches across `package.json`, `package-lock.json`, `src/`, and `dist/`.
4. **Offline License & Zero-CDN Cleanliness (`NFR-012, 018`):** All Stitch-selected `.woff2` font files carry verified `SIL OFL 1.1` or `Apache-2.0` licenses in `THIRD_PARTY_NOTICES` and serve from local `go:embed` `/assets/*` (`0` Google Fonts / external CDN requests).
5. **Dual-Mode `WCAG 2.2 AA` Contrast & `axe-core` Zero-Violation Gate (`NFR-013`):** Every Stitch `ColorRoleToken` pair meets `>= 4.5:1` text contrast and `>= 3.0:1` UI control contrast in **both** Light and Dark modes, with `0` `axe-core` violations across Chromium, Firefox, and WebKit (`COND-PO-04`).
6. **`6`-Viewport Zero-Horizontal-Overflow Gate:** `document.documentElement.scrollWidth <= document.documentElement.clientWidth` holds across `320`, `375`, `768`, `1024`, `1440`, and `1920` CSS px across all `15` locales without `overflow-x: hidden/clip` on `html` or `body`.
7. **Initial JS Gzip Budget (`<= 250 KB`, `NFR-015`):** `node scripts/check-bundle-size.mjs` verifies initial synchronous JS `<= 250,000` bytes gzip (`projected ~115–145 KB gzip [HYPOTHESIS] after dropping @astryxdesign/*`).
8. **Founder Visual Sign-Off:** Visual regression snapshots across all core workspaces receive explicit Founder approval prior to `Wave W6` certification.

---

## 6. Host-Rendered Declarative Extension UI Specification (`tanpopo.ui.v1` — `DEC-CAND-17=A`, `BRULE-045`, `FEAT-104`)

### 6.1 Storage, Validation & `1:1` Alignment with `tanpopo-ui-v1.schema.json`

Third-party and built-in `.tpkg` extensions (`DOM-17`) contribute Console UI **exclusively** via static JSON descriptors (`ui/manifest.json` + `ui/locales/{15}.json`, hashed into `.tpkg` `tree_merkle_sha256` per `ADR-CAND-04`) validated at `tanpopo plugin pack`, `stage`, and Admin render time against [`contracts/schemas/tanpopo-ui-v1.schema.json`](./contracts/schemas/tanpopo-ui-v1.schema.json) (`schema_version: "tanpopo.ui.v1"`) and persisted in canonical Group `G7` table **`extension_ui_descriptors`** (`HTTP 422 invalid_declarative_ui_schema` on any violation, `AC-104-02`).

1. **Canonical `7` Extension Mount Slots (`UiSlotKind`):**
   - `settings_form` — Extension or connection configuration form (`bound to submit_action_id`).
   - `standalone_page` — Full workspace route mounted under `/extensions/{installationId}/{contributionId}`.
   - `entity_detail_tab` — Contextual sub-tab on `target_entity` in `{"PROVIDER_CONNECTION", "LOGICAL_MODEL", "ROUTE", "MCP_SERVER", "A2A_AGENT", "TRACE", "EVAL_RUN", "EXTENSION_INSTALLATION"}`.
   - `dashboard_widget` — Bounded summary panel on `OverviewPage` / `FinOpsPage`.
   - `report_table` — Paginated tabular report view.
   - `chart_panel` — Time-series/categorical chart with mandatory accessible data-table toggle.
   - `contextual_action` — RBAC-gated row/header action button (`e.g., TracesPage forensic export`).
2. **Canonical `14` Semantic Node Types (`SemanticNodeType`) -> `TDS` Mapping:**

| `SemanticNodeType` (`tanpopo-ui-v1.schema.json`) | Required Schema Properties | Host `TDS` Layer 3 / Layer 4 Component Mapping & Security Enforcement |
|---|---|---|
| `section` | `id`, `node_type`, `i18n_key`, `children` (`1..32`), `visible_when?` | Semantic `<section>` + heading + spacing stack (`max nesting depth <= 4`). |
| `field.text` | `id`, `node_type`, `i18n_key`, `bind_path`, `multiline?`, `min_length?`, `max_length?` (`<= 16384`) | `TextInput` (`multiline=false`) or `TextArea` (`multiline=true`). |
| `field.number` | `id`, `node_type`, `i18n_key`, `bind_path`, `integer_only?`, `minimum?`, `maximum?` | `TextInput` (`inputMode="numeric" \| "decimal"`, `tabular-nums`). |
| `field.boolean` | `id`, `node_type`, `i18n_key`, `bind_path`, `default_value?` | `Switch` or `Checkbox` (`explicit default_value, 0 silent truthy coercion`). |
| `field.select` | `id`, `node_type`, `i18n_key`, `bind_path`, `options` (`1..100` `{value, i18n_key}`) | `Select` (`localized via I18nKey`). |
| `field.multi_select` | `id`, `node_type`, `i18n_key`, `bind_path`, `options` (`1..100`), `min_selected?`, `max_selected?` | `MultiSelect` (`initialized empty unless bound data provides values`). |
| `field.secret_slot` | `id`, `node_type`, `i18n_key`, **`x-tanpopo-secret-slot`**, **`write_only: true`** | Write-only Vault Secret Picker/Creator bound to `secret_credentials` + `BlindHostCredentialBroker` (**`0` plaintext secret readback ever returned to browser or guest Wasm**). |
| `field.code` | `id`, `node_type`, `i18n_key`, `bind_path`, `language` (`json\|yaml\|cel\|text`), `read_only?`, `max_bytes?` (`<= 65536`) | `CodeBlock` / plain monospace `TextArea` (`0` syntax-highlighter HTML injection). |
| `key_value_list` | `id`, `node_type`, `i18n_key`, `items` (`1..32` `TableColumn`) | `MetadataList` (`formatting micro_usd / pico_usd_str via PicoAmountDisplay`). |
| `stat_group` | `id`, `node_type`, `i18n_key`, `stats` (`1..8` `StatItem`: `integer\|duration_ms\|micro_usd\|pico_usd_str\|percentage_bps`) | `MetricStrip` + `PicoAmountDisplay` (`tabular-nums`). |
| `data_table` | `id`, `node_type`, `i18n_key`, `rows_bind_path`, `row_key_field`, `columns` (`1..16`), `empty_i18n_key` | `StackedResponsiveTable` + `EmptyState` (`enum_i18n` & `status_tone` formatted via `StatusLabel`). |
| `chart` | `id`, `node_type`, `i18n_key`, `chart_kind` (`line\|bar\|stacked_bar\|area`), `series_bind_path`, `x_field`, `y_field`, **`accessible_table_fallback: true`** | `OperationalChart` (`pure host SVG + keyboard-accessible Table toggle`). |
| `alert` | `id`, `node_type`, `tone` (`neutral\|info\|success\|warning\|danger`), `i18n_key`, `body_i18n_key?` | `Banner`. |
| `action_button` | `id`, `node_type`, `i18n_key`, `action_id`, `tone` (`primary\|neutral\|danger`), `required_permission?` | `<PermissionBoundary>` + `Button` (`or AlertDialog when confirm_dialog_i18n_key is set`). |

### 6.2 Zero-JS Security Model, Strict `CSP`, Turing-Incomplete `RestrictedJsonPath` & Action Allowlist (`BRULE-044, 045`)

1. **Unconditional Code & Markup Prohibition (`DEC-CAND-17=A`):**
   - `0` third-party JavaScript bundles, `0` `<iframe>` / `<embed>` / `<object>` mounts, `0` `<script>` / `<style>` tags, `0` `dangerouslySetInnerHTML`, `0` Markdown-to-raw-HTML sinks, `0` `javascript:` / `data:text/html` URIs, and `0` external `https://` image/icon/font URLs (`icons resolve strictly against host-bundled SafeIconId ^[a-z][a-z0-9-]{1,47}$`).
2. **Enforced HTTP `Content-Security-Policy` on Console Responses:**
   ```http
   Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-src 'none'; frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'
   ```
3. **Turing-Incomplete Data, Prototype-Pollution Fence & Bounded Tree Depth (`F-SEC-06`):**
   - `RestrictedJsonPath` (`^\$(\.[a-zA-Z][a-zA-Z0-9_]{0,63}(\[[0-9]{1,3}\])?){1,8}$` + explicit `not` denylist `(^|\.)(__proto__|constructor|prototype)(\.|\[|$)` forbidding prototype pollution, `..` recursive descent, filter expressions `?()`, and script eval; `max_payload_bytes: 256..1048576`) and `VisibilityCondition` (`operator: "eq" | "neq"` against primitive `string | number | boolean`) execute via `Object.hasOwn` lookup in `O(depth <= 8)`. `SectionNode` nesting is structurally bounded to `<= 4` levels (`SectionNode` -> `SectionNodeD2..D4` -> `LeafSemanticNode`) and Host validation rejects any `SlotContribution` exceeding `256` total `SemanticNode`s.
4. **Strict Host Action Execution Allowlist & Fault Isolation (`AC-104-03`):**
   - Declarative UI triggers are restricted to **three** host-mediated behaviors:
     1. **`admin_api_mutation` (`ActionDescriptor` in `tanpopo-ui-v1.schema.json`):** Dispatches exclusively to `POST /admin/v1/extensions/{installationId}/ui-actions/{actionId}`, enforcing `required_permission` (`RBAC` + monotonic `ABAC`), PostgreSQL `FORCE RLS`, `X-CSRF-Token` (`requires_csrf: true`), `If-Match` (`requires_if_match: true`), Four-Eyes staging when `risk_class === "HIGH_RISK_FOUR_EYES"`, and `JCS` `audit_events`.
     2. **`copy_to_clipboard`:** Writes sanitized plain-text scalar values (`never Vault secrets`) via `navigator.clipboard.writeText`.
     3. **`navigate_internal`:** Navigates strictly to validated internal Console paths (`^/[a-z0-9/_-]+(\?[a-zA-Z0-9=&_-]+)?$`; external origins rejected).
   - Every `SlotContribution` mounts inside `<ExtensionErrorBoundary>` (`catching render exceptions, schema mismatches, or HTTP 5xx from GET /admin/v1/extensions/{id}/ui-data/{sourceId} and rendering an isolated localized TDS Banner without crashing WorkspaceShell`, `AC-104-03`).

---

## 7. `15`-Locale Offline Localization, `tEnum` AST Gate (`PG-003`) & Expansion Resilience (`CONF-T03-01`, `NFR-014`, `FEAT-122`)

1. **Canonical `15` Shipped Locales & Deterministic BCP-47 Fallback (`CONF-T03-01`):**
   - Exact shipped set (`1:1` across `web/console/src/i18n/locales/*.json`, `tanpopo-ui-v1.schema.json` `CanonicalLocale`, `tds-semantic-tokens-v1.schema.json` `shipped_locales`, CLI `--lang`, notifications, and `tanpopo doctor`):
     **`en` *(canonical source)*, `zh-Hans`, `zh-Hant`, `de`, `es`, `fr`, `id`, `it`, `ja`, `ko`, `pt`, `ru`, `th`, `tr`, `vi`**.
   - `parseLocaleTag` (`web/console/src/i18n/locales.ts`) normalizes BCP-47 / `Accept-Language` tags deterministically: `pt-BR / pt-PT -> pt`, `zh-CN / zh-SG / zh -> zh-Hans`, `zh-TW / zh-HK / zh-MO / zh-Hant -> zh-Hant`, legacy `in -> id`, and any unsupported tag -> `en`. Manual user override persists in `localStorage["tanpopo-console-locale"]`.
   - Extension `ui/locales/{locale}.json` dictionaries resolve `locale -> en` key-by-key (`never displaying raw dot-delimited key paths when a community locale omits an optional string`, `AC-122-03`).
2. **Exhaustive `tEnum` / `tErrorCode` Helpers & TypeScript AST Gate (`PG-003` / `FND-017`):**
   - All OpenAPI `3.1` enum types (`ScopeTier`, `BudgetPeriod`, `LifecycleState`, `TaskState`, `DriftTier`, `UsageAccuracy`, `DataRegion`, etc.) and `CanonicalError.code` identifiers map through exhaustive `Record<EnumType, I18nKey>` tables via `tEnum(category, value)` and `tErrorCode(code)`.
   - **`scripts/check-i18n.mjs` Static AST Gate (`AC-122-02`):** Uses the TypeScript compiler API (`ts.createProgram`) to verify: (a) `100%` keyset and `{placeholder}` parity across all `15` locale JSON files, (b) `0` hardcoded user-facing JSX text literals outside `locales/*.json`, and (c) **`0` direct JSX interpolation (`{row.status}`, `{item.scope_tier}`) of union/enum-typed OpenAPI DTO properties without `tEnum(...)`** — failing CI with exact `file:line:column` diagnostics.
3. **Multi-Script & `+35%` Text-Expansion Resilience:**
   - Layouts accommodate `+35%..+45%` horizontal label expansion (`de`, `ru`, `fr`, `id`, `vi`) using wrapping flex/grid headers (`min-width: 0`) rather than fixed pixel button widths or `text-overflow: ellipsis` truncation of critical status/action text, and maintain `line-height >= 1.5` (`>= 1.6` for `th` and `vi` stacked tone/vowel diacritics) plus CJK/Hangul/Thai/Cyrillic system fallback font stacks.
   - TopBar `SegmentedControl` provides a 1-click **`ISO-8601 UTC` (`2026-12-01T14:10:14Z`) <-> `Local TZ`** switch rendered in `tabular-nums` (`AC-122-03`).

---

## 8. Responsive Viewports (`320..1920 px`), `WCAG 2.2 AA`, `<= 250 KB` Bundle Budget & `--admin-listen` Serving

### 8.1 Six-Viewport Zero-Horizontal-Scroll Contract (`NFR-013`)

- Across **`320`, `375`, `768`, `1024`, `1440`, and `1920` CSS px** in all `15` locales and both Light/Dark modes, every pre-login (`/setup`, `/login`) and post-login workspace MUST satisfy:
  $$\texttt{document.documentElement.scrollWidth} \le \texttt{document.documentElement.clientWidth}$$
- **Strict Prohibition of Root Overflow Masking:** Setting `overflow-x: hidden` or `overflow-x: clip` on `html`, `body`, or `#root` is **statically forbidden** (`forbid_html_body_overflow_x_hidden_or_clip: true` in `tds-semantic-tokens-v1.schema.json`, enforced by `scripts/ci/check.go --ui-layout` and 3-browser Playwright computed-style assertions). Wide technical artifacts (`CodeBlock`, `TraceWaterfall` timeline bars) scroll strictly within their own bounded local container (`max-width: 100%; overflow-x: auto`).

### 8.2 `WCAG 2.2 AA` Accessibility Contract (`0` `axe-core` Violations, `COND-PO-04`)

- **Contrast:** `>= 4.5:1` normal text, `>= 3.0:1` large text (`>= 18pt` / `14pt bold`), and `>= 3.0:1` interactive control boundaries & `:focus-visible` indicators in both Light and Dark modes.
- **Non-Color Differentiation (`WCAG 1.4.1`):** `StatusLabel`, `Banner`, form errors, and `OperationalChart` series pair color with explicit localized text labels, icons, or stroke dash patterns.
- **Keyboard & Assistive Tech:** `100%` keyboard operability (`0` keyboard traps outside modal `Dialog`/`AlertDialog`/`Drawer`), `>= 24x24 CSS px` pointer targets (`WCAG 2.5.8`), focus not obscured by sticky headers (`WCAG 2.4.11`), and `0` `axe-core` (`wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`, `wcag22aa`) violations across **Chromium, Firefox, and WebKit**.

### 8.3 Route-Level Code Splitting & `<= 250 KB` Gzip Initial JS Budget (`NFR-012, 015`)

- `web/console/scripts/check-bundle-size.mjs` enforces **hard ceiling `<= 250,000` bytes (`250 KB` gzip)** across all synchronous `<script>` tags in `dist/index.html` (`192.44 KB` RC9 baseline):
  1. **Synchronous Entry Shell (`<= 195 KB` gzip in `W0..W5` bridge; `~115–145 KB` `[HYPOTHESIS]` post-`W5B`):** `react` + `react-dom` + `TDS` Layers 1–3 core + `WorkspaceShell` + `ScopeSwitcher` + `PermissionBoundary` + `openapi-fetch` + `/setup` & `/login` + canonical `en.json` fallback.
  2. **Async Local `go:embed` Chunks (`React.lazy()` / dynamic `import()`, `0` external runtime requests):**
     - `14` non-English locale catalogs (`locale-{code}.js`, `~8–14 KB` gzip each, loaded prior to first paint only when active locale `!= "en"`).
     - Domain workspace routes (`Overview`, `Providers`, `Models`, `Routes`, `Access`, `FinOps`, `Traces`, `McpHub`, `AgentsA2A`, `PromptsEvals`, `SecurityGovernance`, `ExtensionsMarketplace`, `Notifications`, `OperationsFleet`).
     - Heavy interactive studios (`DeclarativeSlotHost`, `PlaygroundStudio`, `WhatIfDiffViewer`, `TopologyBlastRadiusCanvas`, `ChaosStudio`).
- `scripts/compress-dist.mjs` pre-generates deterministic `.gz` siblings copied by `npm run sync:embed` into `internal/webui/dist/` so `go:embed` single-binary builds serve pre-compressed assets with `0` runtime CPU compression overhead.

### 8.4 `--admin-listen` Console Asset Isolation & `tanpopo doctor` Parity (`DEC-CAND-14=A`, `FEAT-098`, `FND-019`)

1. **Physical Listener Separation:**
   - When `--admin-listen` (`TANPOPO_ADMIN_LISTEN_ADDR`) is unset (`Mode A` default), `internal/webui/dist/` mounts on `--listen` alongside `/admin/v1/*`.
   - When `--admin-listen` is configured, `internal/webui/dist/` (`index.html`, `/assets/*`, `/setup`, `/login`, and all SPA client-side routes) mounts **exclusively** on `adminMux` (`--admin-listen`). Requests to `/`, `/login`, `/setup`, `/assets/*`, or `/admin/*` on `--listen` (`workloadMux`) return bare `HTTP 404` with `0` Console headers, cookies, or `CSP` hints (`AC-098-01`).
   - Studio Playground (`FEAT-124`) dispatches interactive test turns through same-origin `POST /admin/v1/playground/dispatch` on `--admin-listen` (`preserving __Host-tanpopo_session SameSite=Strict + X-CSRF-Token with 0 cross-port CORS relaxation`, `AC-098-02`, `AC-124-02`).
2. **`tanpopo doctor` Verification (`FND-019`, `AC-119-03`):**
   - `tanpopo doctor` inspects `TANPOPO_ADMIN_LISTEN_ADDR` / `--admin-listen` with `1:1` flag-env parity (`0` ghost env warnings), verifying TLS/mTLS listener configuration offline and probing `--listen` `404` non-disclosure + `--admin-listen` SPA asset integrity when `--live-probe` is supplied.

---

## 9. Cross-Feature UI Conformance Verification Summary

| Governed UI Feature | Verified `BR-*` & `AC-*` Obligations | Enforcing `TDS` / CI Gates |
|---|---|---|
| **`FEAT-104`** Declarative Extension UI (`tanpopo.ui.v1`) | `BR-104-01..03` · `AC-104-01..03` | `ajv` validation against `tanpopo-ui-v1.schema.json`, `422 invalid_declarative_ui_schema` on `<script>`/`<iframe>`/external URL/`#hex`, `<ExtensionErrorBoundary>`, CSRF + `If-Match` + RBAC proxy. |
| **`FEAT-119`** Guided `/setup` & Offline `Doctor` | `BR-119-01..03` · `AC-119-01..03` | `Stepper` 2-step quickstart (`builtin.Catalog` + unsigned trust opt-in `DEF-049`/`FND-010`), `410 Gone` post-bootstrap, `--admin-listen` `doctor` parity (`FND-019`). |
| **`FEAT-120`** Ordinary `7`-State Lifecycle Parity | `BR-120-01..03` · `AC-120-01..03` | `StackedResponsiveTable` cursor pagination (`> 500` rows), `Deprecate/Drain/Disable/Retire/Delete` modals + `If-Match` `409` conflict diff (`PG-004`, `FND-006`). |
| **`FEAT-121`** Enterprise `WorkspaceShell` & `403`-Safe UX | `BR-121-01..03` · `AC-121-01..03` | URL-synced `ScopeSwitcher` (`PG-005`, `PG-011`), `CommandPalette` (`Cmd+K`), `<PermissionBoundary>` (`PG-014`), empty-init `MultiSelect` (`PG-001`, `PG-012`), `Banner` (`PG-007`, `PG-013`). |
| **`FEAT-122`** `15`-Locale Offline i18n & `tEnum` Gate | `BR-122-01..03` · `AC-122-01..03` | `check-i18n.mjs` TypeScript AST enum-leak gate (`PG-003`), `14` lazy offline locale chunks, `PicoAmountDisplay` `tabular-nums`, `UTC`/`Local TZ` `SegmentedControl`. |
| **`FEAT-124`** Multi-Dialect Studio Playground | `BR-124-01..03` · `AC-124-01..03` | Unified `Route + LogicalModel` `Combobox`, `--admin-listen` same-origin dispatch, synchronous `End session` + `pagehide` `pg-...` VKey revocation (`PG-006`, `PG-002`). |
