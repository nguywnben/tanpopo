# ADR-CAND-15: First-Party Tanpopo Design System (`TDS`) Architecture, Transitional Astryx Bridge, Bundle Budget (`<= 250 KB` Gzip) & Framework-Independent Host Declarative UI (`tanpopo.ui.v1`)

- **ADR ID:** `ADR-CAND-15`
- **Upstream Decision ID:** `DEC-CAND-15` (`OQ-15` — Console Design-System Architecture, Layout/Token Boundaries & Declarative Extension UI Rendering; revised per Founder First-Party Design System Directive)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-14=A` (`--admin-listen` Isolation), `DEC-CAND-17=A` (`100%` Host-Rendered Declarative Extension UI, `0` 3P JS, `0` Iframes, `REJ-002`)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Visual Identity & Font Selection Status:** **`INTENTIONALLY DEFERRED TO FOUNDER EXPLORATION IN GOOGLE STITCH`** *(This ADR architects the semantic token, component, theme, pattern, and declarative-UI contracts without locking final visual identity, color palette, typography/font family, or component aesthetics.)*
- **Impacted Features (`8` Primary + `4` Companion):** `FEAT-104`, `FEAT-112`, `FEAT-120`, `FEAT-121`, `FEAT-122`, `FEAT-124`, `FEAT-140`, `FEAT-143` *(plus `FEAT-098`, `FEAT-106`, `FEAT-119`, `FEAT-139`)*
- **Architectural Enablers:** `ARCH-018` (Reconciled onto Framework-Independent `tanpopo.ui.v1` Host Schema Renderer & First-Party `TDS` Semantic UI Layer + Lazy Chunk Pipeline)
- **Non-Functional Requirements:** `NFR-012` (`0` External CDN/Font/Script Requests), `NFR-013` (`WCAG 2.2 AA`, `0` `axe-core` Violations, Light/Dark Parity, `0` Horizontal Overflow `320–1920 px`), `NFR-014` (`15`-Locale Offline Parity, `0` Raw Enum Leaks), `NFR-015` (`<= 250 KB` Gzip Initial JS), `NFR-018` (`100%` `Apache-2.0` / `OFL-1.1` Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-006` (`17` Missing UI Ops), `FND-017` (`PG-001..014`, incl. `PG-003` `vi` raw enum leaks & `PG-014` `403` empty-state leak), `FND-019` (`AGENTS.md` rule reconciliation & unused `@fontsource/figtree`), `FND-020` (Populated `320px`/`375px` localized E2E), `CONF-T03-01`, `CONF-T03-02`, `COND-PO-04`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-030`, `BRULE-034`, `BRULE-044`, `BRULE-045`, `BRULE-049`, `BRULE-050`
- **Relationship to Historical ADRs:** Preserves [`ADR-0007`](../../../architecture/adr/0007-tanpopo-console-v2-design-system.md) as historical record, reclassifies `@astryxdesign/*` as a **transitional baseline adapter**, and plans clean post-core replacement by the first-party **Tanpopo Design System (`TDS`)**.

---

## 1. Context, Founder Strategic Direction & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Strategic Evolution
Frozen RC9 (`ac9ae87a`, `[SOURCE_VERIFIED]`) ships `web/console/` on `React 19.3 + TypeScript 5.9 + Vite 7.3` coupled directly across pages and `AGENTS.md` to `@astryxdesign/core@0.7.16` and `@astryxdesign/theme-neutral@0.7.16`, measuring **`192.44 KB` / `250.00 KB` gzip** (`76.98%` of budget, `[RUNTIME_VERIFIED_LINUX_EPHEMERAL]`), bundling `15` offline locales (`en, zh-Hans, zh-Hant, de, es, fr, id, it, ja, ko, pt, ru, th, tr, vi` in `locales.ts` & `check.go:1457`, `CONF-T03-01`), and serving self-hosted `Google Sans` `.woff2` subsets (`while retaining an unused @fontsource/figtree dependency in package.json:29`, `CONF-T03-02`).

**Founder Design-System Directive (`TEEP-03` Remediation):**
- The Founder intends to **replace Astryx with an original, first-party Tanpopo Design System (`TDS`)** after core `SCEN-E` product implementation, and is independently exploring visual directions in **Google Stitch**.
- If `SCEN-E`'s `40+` new enterprise Console workspaces (`MCP`, `A2A`, `Prompts`, `Evals`, `Staging/Batch`, `Realtime`, `Legal Holds`, `What-If Replay`, `Topology DAG`, `Revision Diff`, `Marketplace`, `Fleet`) and third-party `tanpopo.ui.v1` extension descriptors (`FEAT-104`) coupled directly to `@astryxdesign/core` component APIs, prop names, or CSS tokens, replacing Astryx post-core would trigger a massive, high-risk rewrite of every screen and break third-party extension manifests!

---

## 2. Evaluated Alternatives

| Evaluation Dimension | Option A: Permanent Direct `@astryxdesign/*` Coupling Across `SCEN-E` Pages & `tanpopo.ui.v1` | Option B: Halt Core `SCEN-E` Engineering Until Final Visual Identity & Custom Design System Are Built From Scratch | Option C: Adopt Another Third-Party UI Kit (`MUI` / `AntD` / `Radix+Tailwind`) | **Option D (`PROPOSED`): Five-Layer First-Party `TDS` Semantic Boundary (`Tokens -> Theme -> Primitives -> Patterns -> Framework-Independent tanpopo.ui.v1`) + Isolated Transitional Astryx Adapter -> Planned Post-Core Native `TDS` Cutover** |
|---|---|---|---|---|
| **Alignment with Founder Direction & Google Stitch Exploration** | **Fails:** Locks `153` features & ecosystem extensions to Astryx | Blocks parallel core platform delivery while visual exploration is active | Replaces one external design language with another | **Exact Fit:** Decouples `100%` of feature & extension code immediately while keeping visual identity, palette, & font unlocked for Stitch |
| **Extension Ecosystem Longevity (`FEAT-104`, `DEC-CAND-17=A`)** | Breaks `.tpkg` UI schemas when Astryx is removed | Delayed | External schema leakage | **`0` `.tpkg` Breakage on Cutover:** `tanpopo.ui.v1` is `100%` framework- and vendor-independent JSON (`0` 3P JS, `0` iframes) |
| **Post-Core Migration Blast Radius** | Rewrite `40+` workspaces (`thousands of call sites`) | N/A | High | **Contained strictly inside `web/console/src/ui/{tokens,theme,primitives}/` (`0` feature-page or `.tpkg` rewrites!)** |
| **Initial JS Gzip Budget (`<= 250 KB`, `NFR-015`) & Air-Gap (`NFR-012`)** | `~185 KB` gzip | Unknown | Heavy (`MUI/AntD > 250 KB`) | **Transitional: `~162–188 KB` gzip; Native First-Party `TDS`: projected `~115–145 KB` gzip after dropping `@astryxdesign/*`!** |
| **Verdict** | **Rejected** | **Rejected** | **Rejected** | **Recommended (`PROPOSED`)** |

---

## 3. Proposed Five-Layer First-Party `TDS` Architecture (`[DESIGN_PROPOSAL]`)

```mermaid
flowchart TB
    subgraph L5["Layer 5: Framework-Independent Declarative Extension UI Contract (tanpopo.ui.v1 JSON Schema)"]
        ExtDesc["Extension ui/*.json + locales/{15}.json (0 3P JS, 0 Iframes, 0 CSS/HTML, 0 Astryx Props)"]
    end
    subgraph L4["Layer 4: First-Party Operational Domain Patterns (src/ui/patterns/)"]
        Pat["AppShell · NavRail · ScopeContextBar · PermissionBoundary · ResponsiveDataTable · MetricStrip · TopologyGraphCanvas · SemanticDiffViewer · OperationalChart"]
    end
    subgraph L3["Layer 3: First-Party Tanpopo Primitive Facade (src/ui/primitives/ — React 19 + Strict TS 5.9)"]
        Prim["Button · IconButton · TextField · Select · MultiSelect · Combobox · CommandMenu · ActionMenu · BadgeCount · StatusLabel · AlertBanner · Tabs · Dialog · Drawer · CodeView · EmptyView · Skeleton"]
    end
    subgraph L2["Layer 2: Theme & Accessibility Mode Engine (src/ui/theme/)"]
        Thm["Light / Dark / System Sync · Zero-FOUC Boot · High-Contrast / Forced-Colors · Reduced-Motion"]
    end
    subgraph L1["Layer 1: First-Party Semantic Design-Token Contract (src/ui/tokens/ — Visual Identity Unlocked)"]
        Tok["--tp-surface-* · --tp-text-* · --tp-border-* · --tp-action-* · --tp-status-* · --tp-space-* · --tp-radius-* · --tp-font-{sans,mono}"]
    end
    subgraph Impl["Swappable Backing Implementation (Isolated Behind ESLint Boundary)"]
        Trans["Core Waves W0..W5: Transitional Astryx Bridge (src/ui/adapters/astryx/)"]
        Native["Post-Core Wave W5B: Native First-Party Tanpopo Design System (Google Stitch Direction — Astryx Removed)"]
    end

    ExtDesc --> Pat
    Pat --> Prim
    Prim --> Thm --> Tok
    Prim & Tok --> Trans
    Trans -.->|"Planned Post-Core Cutover (0 Page / Extension Rewrites)"| Native
```

### 3.1 Layer-by-Layer Contract Specification (Without Locking Visual Aesthetics)

1. **Layer 1 — Semantic Design-Token Contract (`web/console/src/ui/tokens/`):**
   - Defines **role- and intent-based semantic tokens** (`--tp-surface-{canvas,raised,overlay,sunken,selected}`, `--tp-text-{primary,secondary,muted,inverse,on-accent}`, `--tp-border-{subtle,default,strong,focus}`, `--tp-action-{primary,secondary,ghost,destructive}-*`, `--tp-status-{neutral,info,success,warning,danger}-*`, `--tp-space-{0..12}`, `--tp-radius-{none,sm,md,lg,full}`, `--tp-font-sans`, `--tp-font-mono`).
   - **Deferred Visual Identity & Font Selection (`Findings 6 & 7`):** Zero hex values, brand hues, corner radii, or permanent font choices are locked in `TEEP-03`. During `W0..W5`, `src/ui/adapters/astryx/token-bridge.css` maps `--tp-*` onto the shipped neutral variables and retains the existing self-hosted `Google Sans` `.woff2` (`CONF-T03-02`, removing unused `@fontsource/figtree`) strictly as a zero-CDN transitional font; final `TDS` typography (`requiring 100% offline SIL OFL 1.1 / Apache-2.0 .woff2 coverage across all 15 shipped locales`) and palette will be populated from the Founder's approved **Google Stitch** design direction in `Wave W5B`.
2. **Layer 2 — Theme & Accessibility Mode Engine (`web/console/src/ui/theme/`):**
   - `<TanpopoThemeProvider>` owns Light/Dark/System mode persistence (`covering /setup, /login, and all post-login workspaces`), `prefers-reduced-motion`, `forced-colors` (`Windows High Contrast`), and `>= 4.5:1` (`AA`) contrast invariants.
3. **Layer 3 — First-Party Primitive Component Facade (`web/console/src/ui/primitives/`):**
   - Exports Tanpopo-owned TypeScript prop interfaces (`e.g., <Button tone="primary|neutral|danger" density="compact|default">`, `<BadgeCount value={number}>` strictly for numeric counts, `<StatusLabel tone="...">` for semantic status, `<Dialog>`, `<Drawer>`, `<Tabs>`, `<Select>`, `<MultiSelect>`, `<Combobox>`, `<CommandMenu>`).
   - **Hard Import Firewall (`check.go --ui-layout` + ESLint `no-restricted-imports`):** Direct imports of `@astryxdesign/core/*` or `@astryxdesign/theme-neutral` are **statically forbidden** everywhere in `web/console/src/` *except* `web/console/src/ui/adapters/astryx/**`!
4. **Layer 4 — First-Party Operational Domain Patterns (`web/console/src/ui/patterns/`):**
   - Built `100%` on Layers 1–3 with **zero Astryx imports**: `AppShell`, `NavRail`, `ScopeContextBar` (`URL ?org=&project=&env= sync fixing PG-005`), `<PermissionBoundary>` (`short-circuiting 403 empty-state/CTA leaks fixing PG-014`), `ResponsiveDataTable` (`semantic <table> >= 768 px -> stacked <dl> rows 320–767 px; 0 horizontal page scroll without root overflow-x: hidden/clip`), `MetricStrip` (`tabular-nums` monospace for IDs, hashes, latencies, `Uint128Pico`/`micro-USD` amounts), `TopologyGraphCanvas` (`8`-layer keyboard-navigable DAG `FEAT-140`), `SemanticDiffViewer` (`JCS diff `FEAT-143`), and `OperationalChartPrimitive` (`accessible SVG + toggleable data-table equivalent`).
5. **Layer 5 — Framework-Independent Semantic Declarative Extension UI (`tanpopo.ui.v1`, `FEAT-104`, `DEC-CAND-17=A`):**
   - Validated against `schemas/tanpopo-ui-v1.schema.json` (`100%` independent of React, Astryx, HTML, or CSS). Supports `7` slots (`settings_form`, `standalone_page`, `entity_detail_tab`, `dashboard_widget`, `report_table`, `chart_panel`, `contextual_action`), semantic node descriptors (`section`, `form`, `field.{text,number,boolean,select,multi_select,secret_slot,code}`, `key_value_list`, `stat_group`, `data_table`, `chart`, `alert`, `action_button`), restricted JSONPath data bindings (`0` JS expressions), write-only `x-tanpopo-secret-slot` Vault bindings, `15`-locale `i18n_key` dictionaries, and RBAC/CSRF/`If-Match`-guarded `/admin/v1/extensions/{id}/ui-{data,actions}/*` host proxies (`0` 3P JS, `0` iframes, `0` direct external fetches).

### 3.2 Canonical `15` Locales, Enum-Leak Gate (`PG-003`) & `<= 250 KB` Gzip Chunk Budget

- **Canonical Shipped `15`-Locale Set (`CONF-T03-01`, Finding 7):** Preserves **`en` (canonical), `zh-Hans`, `zh-Hant`, `de`, `es`, `fr`, `id`, `it`, `ja`, `ko`, `pt`, `ru`, `th`, `tr`, `vi`** (`100%` offline-bundled, `pt-BR -> pt`, `zh-CN -> zh-Hans`, `zh-TW/HK -> zh-Hant` negotiation) + exhaustive `translateEnum(category, value)` AST lint gate closing `PG-003`.
- **Bundle Budget (`NFR-015`):** Initial synchronous entry chunk (`React 19 + TDS shell + en.json + /login + /setup`) stays **`<= 195 KB` gzip** during the transitional Astryx bridge (`hard CI gate <= 250.00 KB`) and drops further once `@astryxdesign/*` is uninstalled in `Wave W5B`; the `14` non-English locales (`~8–14 KB` gzip each), domain workspaces, `DeclarativeUIRenderer`, `TopologyGraphCanvas`, `WhatIfStudio`, and `Playground` load as local `go:embed` async chunks.

---

## 4. Phased Astryx -> First-Party `TDS` Migration Plan & Required Governance Amendments

### 4.1 Three-Phase Migration Roadmap (Planned Now, Executed Post-`TEEP-03` Approval)

| Phase | Target Program Stage | Scope & Exit Criteria |
|---|---|---|
| **Stage 1: Boundary Fence** | `TEEP-04` (Spec) -> `TEEP-05` Wave `W0` | Specify `TDS` token/primitive TypeScript & JSON schemas (`TEEP-04`); establish `src/ui/{tokens,theme,primitives,patterns,adapters/astryx}` + ESLint `no-restricted-imports` gate (`W0`). |
| **Stage 2: Core `SCEN-E` Delivery on `TDS` Facade** | `TEEP-05` Waves `W1 .. W5` | Implement all `SCEN-E` workspaces & `tanpopo.ui.v1` renderer exclusively against `src/ui/*` (`0` direct `@astryxdesign/*` imports in pages/features). |
| **Stage 3: First-Party `TDS` Visual Cutover & Astryx Removal** | **Dedicated Wave `W5B` (Post-Core `W5`, Pre-`W6` Certification)** | Ingest Founder-locked **Google Stitch** visual tokens, palette, offline `.woff2` font(s), and component specs; replace `src/ui/adapters/astryx/*` with zero-dependency first-party `WCAG 2.2 AA` primitives; remove `@astryxdesign/core`, `@astryxdesign/theme-neutral`, `astryx-themes.ts`, and `astryx` CLI; certify in `W6` across Chromium/Firefox/WebKit (`320–1920 px`, `15` locales, `0` `axe` violations, `<= 250 KB` gzip). |

### 4.2 Required Governance & Policy Amendments (Recorded for Post-Gate Execution — Historical Files Preserved)

Upon Founder ratification at the `TEEP-03` Architecture Review Gate, `TEEP-04` / `TEEP-05` will execute two controlled governance amendments without altering historical `ADR-0004`/`ADR-0007`/`TEEP-01`/`TEEP-02` records:
1. **Amendment A (`TEEP-04` / `W0`):** Update `AGENTS.md`, `GEMINI.md`, `web/console/AGENTS.md`, and `scripts/ci/check.go --ui-layout` to: (a) enforce `src/ui/*` facade imports and ban new direct `@astryxdesign/*` page imports, (b) reconcile the `<!-- ASTRYX:START -->` `"No <div>"` rule in favor of `src/ui/patterns/*`, (c) ratify the shipped `15`-locale list (`pt, ru, th`) and transitional font status (`dropping unused @fontsource/figtree`), and (d) mark `ADR-0007` as *Transitional Baseline (Pending `TDS` Supersession)*.
2. **Amendment B (`Wave W5B` — Post-Stitch Lock):** Record the Founder's Stitch Visual Identity ADR superseding `ADR-0007`, remove the `<!-- ASTRYX:START -->` CLI block from `AGENTS.md`/`GEMINI.md`, and run `--ui-layout` natively against `TDS` tokens and primitives.
3. **Upstream Requirement Reconciliation (`DOC-22` Alignment):** All upstream `TEEP-02` mentions of `Astryx` (`e.g., ARCH-018, FEAT-104, FEAT-120..124, BRULE-050`) were already classified in `TEEP-02C` `DOC-22` as `CANDIDATE_TECHNICAL_MECHANISM`; their durable `FOUNDER_APPROVED_PRODUCT_OUTCOME` invariants (`host-owned declarative extension UI, 0 3P JS/iframes, Light/Dark parity, 15 offline locales, WCAG 2.2 AA, 320–1920 px 0 overflow, <= 250 KB gzip, tabular-nums monospace`) are `100%` preserved by `TDS`.

---

## 5. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if:
1. Any `W1..W5` workspace or `tanpopo.ui.v1` schema leaks Astryx-specific component/token identifiers outside `src/ui/adapters/astryx/**`, blocking clean `Wave W5B` removal.
2. Either the transitional build or the `Wave W5B` native `TDS` build breaches `<= 250,000` bytes (`250 KB` gzip) initial JS (`NFR-015`), introduces `> 0` external runtime requests (`NFR-012`), fails `320–1920 px` zero-horizontal-scroll without `html/body overflow-x: hidden|clip`, or produces `> 0` `axe-core` `WCAG 2.2 AA` violations across Chromium, Firefox, and WebKit (`NFR-013`, `COND-PO-04`).
