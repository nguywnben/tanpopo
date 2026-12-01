# ADR-CAND-15: Astryx Neutral Console Layout Reconciliation, Lazy Bundle Budget (`<= 250 KB` Gzip) & Host-Rendered Declarative Extension UI (`tanpopo.ui.v1`)

- **ADR ID:** `ADR-CAND-15`
- **Upstream Decision ID:** `DEC-CAND-15` (`OQ-15` — Astryx Neutral Console Layout, Token & Declarative UI Rendering Architecture)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-14=A` (`--admin-listen` Isolation), `DEC-CAND-17=A` (`100%` Host-Rendered Declarative Extension UI, `0` 3P JS, `0` Iframes, `REJ-002`)
- **Status:** **`PROPOSED — Awaiting Founder & Coordinator Approval at TEEP-03 Architecture Review Gate`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`8` Primary + `4` Companion):** `FEAT-104`, `FEAT-112`, `FEAT-120`, `FEAT-121`, `FEAT-122`, `FEAT-124`, `FEAT-140`, `FEAT-143` *(plus `FEAT-098`, `FEAT-106`, `FEAT-119`, `FEAT-139`)*
- **Architectural Enablers:** `ARCH-018` (Host-Owned Declarative Astryx UI Schema Renderer & Route/Feature Chunk-Splitting Pipeline)
- **Non-Functional Requirements:** `NFR-012` (`0` External CDN/Font/Script Requests), `NFR-013` (`WCAG 2.2 AA`, `0` `axe-core` Violations, `0` Horizontal Overflow `320–1920 px`), `NFR-014` (`15`-Locale Offline Parity, `0` Raw Enum Leaks), `NFR-015` (`<= 250 KB` Gzip Initial JS), `NFR-018` (`Apache-2.0` / `OFL-1.1` Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-006` (`17` Missing UI Ops), `FND-017` (`PG-001..014`, incl. `PG-003` `vi` raw enum leaks & `PG-014` `403` empty-state leak), `FND-019` (`AGENTS.md` rule drift & unused font package), `FND-020` (Populated `320px`/`375px` localized E2E), `CONF-T03-01`, `CONF-T03-02`, `COND-PO-04`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-030`, `BRULE-034`, `BRULE-044`, `BRULE-045`, `BRULE-049`, `BRULE-050`
- **Relationship to Historical ADRs:** Reconciles and extends [`ADR-0007`](../../../architecture/adr/0007-tanpopo-console-v2-design-system.md) (`Tanpopo Console v2 & Astryx Neutral Integration`) without deleting `ADR-0007`.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Four Architectural Tensions

Frozen RC9 (`ac9ae87a`) ships Tanpopo Web Console v2 in [`web/console/`](../../../../web/console/) built on `React 19.3 + TypeScript 5.9 + Vite 7.3 + @astryxdesign/core@0.7.16 + @astryxdesign/theme-neutral@0.7.16` (`ADR-0007`, `[SOURCE_VERIFIED]`). Measuring and auditing `web/console/` against `SCEN-E`'s `153`-feature scope surfaced four concrete architectural problems:

1. **Rule Conflict Between Generic Astryx CLI Boilerplate & Operational `.tp-*` Layers (`FND-019`, `[SOURCE_VERIFIED]`):**
   - `AGENTS.md` contains both Tanpopo's `ADR-0007` operational guidance (authorizing `@layer reset, astryx-base, astryx-theme, tokens, base, layout, components` for `< 768 px` stacked mobile tables, sidebar rail, and metric strips) *and* an auto-appended `<!-- ASTRYX:START -->` block stating `"No <div> — components handle all layout and spacing"`. Without an explicit, machine-enforced boundary, engineers/agents either introduce unstyled raw HTML `<div>` soup across new `SCEN-E` screens or break `320 px` zero-horizontal-scroll guarantees trying to force desktop tables into unstacked primitives.
2. **Offline Font & Dependency Drift (`CONF-T03-02`, `FND-019`, `[SOURCE_VERIFIED]`):**
   - [`web/console/vite.config.ts`](../../../../web/console/vite.config.ts) (`line 13`) aliases `@astryxdesign/theme-neutral/fonts.css` to `assets/fonts/local-google-sans-fonts.css` (`5` self-hosted `GoogleSans-{latin,latin-ext,cyrillic,thai,vietnamese}-wght400-700.woff2` subsets licensed under `OFL-1.1-GoogleSans.txt`), whereas [`web/console/package.json`](../../../../web/console/package.json) (`line 29`) retains an unused `"@fontsource/figtree": "5.3.0"` dependency and `ADR-0007:32`/`AGENTS.md` reference `local-figtree-fonts.css`.
3. **Initial JS Bundle Headroom (`192.44 KB` vs `<= 250 KB` Gzip Ceiling, `NFR-015`):**
   - RC9's initial JS entry measures **`192.44 KB` gzip** (`[RUNTIME_VERIFIED_SCOPED]`), with `rollupOptions.output.manualChunks: undefined` (`vite.config.ts:27`) and all `15` locale dictionaries imported eagerly if not split. Adding `SCEN-E`'s Declarative Extension UI & Chart renderer (`FEAT-104`), `8`-Layer Topology DAG (`FEAT-140`), What-If Replay Studio (`FEAT-139`), Curated Marketplace (`FEAT-106`), Multi-Modal Playground (`FEAT-124`), Semantic Revision Diff (`FEAT-143`), Chaos Studio (`FEAT-141`), and Fleet Console (`FEAT-151..153`) into the eager entry chunk would exceed `250 KB` gzip immediately.
4. **Host-Rendered Declarative Extension UI (`DEC-CAND-17=A`, `BRULE-045`) & `15`-Locale Enum Safety (`CONF-T03-01`, `PG-003`):**
   - `DEC-CAND-17=A` prohibits third-party JavaScript and custom `<iframe>`s on the Admin origin (`REJ-002`), requiring a rich, accessible, `15`-locale declarative UI schema rendered `100%` by host `@astryxdesign/core` components, while closing `PG-003` (raw English DTO enums leaking into `vi` and other non-English locales) and `PG-014` (`403` empty-state card leaks).

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Monolithic Eager SPA + Ad-Hoc Page CSS | Option B: Pure Zero-CSS `<Layout>` Only (Ban All `.tp-*` Operational Primitives) | Option C: Sandboxed `<iframe>` / External Charting Library (`echarts`/`recharts`) | Option D (`PROPOSED`): Astryx-Primary + Sanctioned `7`-Primitive `.tp-*` Layer Contract + Route/Locale Lazy Chunking + Schema-Validated `tanpopo.ui.v1` Host Renderer |
|---|---|---|---|---|
| **Security & `DEC-CAND-17=A` Isolation** | Safe if no `eval`, high CSS drift risk | Safe | **Violates `DEC-CAND-17=A` / `REJ-002` (`0` iframes, `0` 3P JS)** | **Maximum:** `0` 3P JS, `0` iframes, strict JSON-Schema + CSP `script-src 'self'`, host CSRF/If-Match API proxy |
| **Initial JS Gzip Budget (`<= 250 KB`, `NFR-015`)** | **Fails (`> 420 KB` gzip projected)** | Passes if lazy-split | **Fails** if `recharts`/`d3` (`+65–140 KB` gzip) eager-loaded | **Passes (`~162–188 KB` gzip projected initial entry — lower than `192.44 KB` RC9 baseline!)** |
| **`320–1920 px` `0` Overflow & `WCAG 2.2 AA` (`NFR-013`)** | Fragile | **Fails `320 px` dense operational tables & `8`-layer DAG** | Breaks focus management & Light/Dark sync across iframe seam | **Pass (`0` horizontal overflow `320–1920 px`, `0` root `overflow-x: hidden`, `0` `axe` violations)** |
| **`Apache-2.0` & Air-Gap Font Hygiene (`NFR-012`, `018`)** | Carries unused `@fontsource/figtree` | Clean | Adds heavy charting transitive deps | **Removes unused `@fontsource/figtree`; keeps `OFL-1.1` `Google Sans` `.woff2` (`0` CDN calls)** |
| **Verdict** | **Rejected** | **Rejected** | **Rejected** | **Recommended (`PROPOSED`)** |

### 2.2 Detailed Evaluation of Options

1. **Option A — Eager Bundle + Unconstrained Custom CSS:** Fails `NFR-015` (`<= 250 KB` gzip) and causes visual fragmentation across `40+` `SCEN-E` screens.
2. **Option B — Eliminate All `.tp-*` Operational CSS Layers:** `@astryxdesign/core` provides `174` rich UI components, but operational AI-gateway surfaces at `320 px` mobile width require `< 768 px` stacked responsive key-value table rows (`responsive-table`), proportional multi-plane trace waterfalls, and an `8`-layer interactive `topology-canvas` (`FEAT-140`). Banning token-bridged `.tp-*` primitives would force unusable horizontal scrolling or root `overflow-x: hidden` clipping (`forbidden by CONSTRAINTS.md`).
3. **Option C — Third-Party Charting Libraries (`echarts` / `recharts`) or `<iframe>` Plugins:** `<iframe>` plugins are forbidden by `DEC-CAND-17=A` (`REJ-002`), and heavy charting libraries add `65–150 KB` gzip while often emitting inaccessible SVG trees lacking `WCAG 2.2 AA` keyboard/table fallbacks.
4. **Option D (`PROPOSED`) — Reconciled Astryx-Primary Architecture + Sanctioned `7`-Primitive Token-Bridged `.tp-*` Contract + Strict Async Chunk & Locale Splitting + Host `tanpopo.ui.v1` Renderer:** Gives every Core and Extension screen `100%` visual, accessibility, and localization parity while reducing the initial boot JS below RC9's `192.44 KB` gzip baseline.

---

## 3. Empirical Baseline & Primary-Source Evidence

1. **Measured RC9 Bundle Baseline (`[RUNTIME_VERIFIED_SCOPED]` & `[SOURCE_VERIFIED]`):**
   - `web/console/scripts/check-bundle-size.mjs` enforces `maximumBytes = 250_000` (`250 KB` gzip) across all `<script src="...">` tags in `dist/index.html`. Frozen RC9 measures **`192.44 KB` gzip** (`57.56 KB` below the hard gate), with all non-default locale dictionaries and route modules eligible for dynamic `import()` chunking once `manualChunks` and lazy route boundaries are configured.
2. **Verified Font & Locale Source Truth (`[SOURCE_VERIFIED]`, `CONF-T03-01` & `CONF-T03-02`):**
   - `web/console/assets/fonts/` contains `99,720` bytes total across `5` `GoogleSans-*.woff2` subsets (`latin`, `latin-ext`, `cyrillic`, `thai`, `vietnamese`) + `OFL-1.1-GoogleSans.txt`, aliased cleanly in `vite.config.ts:13` (`0` external requests). `@fontsource/figtree` (`package.json:29`) has `0` imports across `web/console/src/**`.
   - `web/console/src/i18n/locales.ts` and `scripts/ci/check.go:1457` enforce the `15` shipped locales: **`en`, `zh-Hans`, `zh-Hant`, `de`, `es`, `fr`, `id`, `it`, `ja`, `ko`, `pt`, `ru`, `th`, `tr`, `vi`** (with BCP-47 base-language fallback `pt-BR -> pt`, `zh-CN -> zh-Hans`, `zh-TW -> zh-Hant`).

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Reconciled Astryx Neutral Component & CSS Layer Governance (`FND-019`)

1. **Mandatory `@astryxdesign/core` Primary Components (`Zero Custom Re-Implementations`):**
   - All standard controls, overlays, feedback, and navigation blocks MUST use official `@astryxdesign/core` components mounted inside root `<Theme theme={themes[defaultThemeSlug]} mode={theme}>`: `Button`, `IconButton`, `TextInput`, `TextArea`, `CheckboxInput`, `Selector`, `MultiSelector`, `Typeahead`, `CommandPalette`, `MoreMenu`, `MetadataList`, `Banner`, `Badge` (**numeric counts only** via `CountPill`), `Token`, `TabList`/`Tab`, `SegmentedControl`, `Stepper`, `Dialog`/`AlertDialog`, `Drawer`, `CodeBlock`, `EmptyState`, `Skeleton`, and `Kbd`.
2. **Strictly Bounded `7`-Primitive `.tp-*` Operational Layout Whitelist (`web/console/src/styles/`):**
   - Custom `.tp-*` classes inside `@layer layout, components` are **permitted ONLY** for the canonical **`7` operational layout primitives** (`shell`, `rail`, `topbar`, `responsive-table`, `metric-strip`, `topology-canvas`, `diff-viewer`):
     1. **`shell` (`.tp-shell`):** Root responsive grid frame coordinating viewport landmarks (`0` horizontal overflow `320–1920 px`).
     2. **`rail` (`.tp-rail`):** Collapsible vertical sidebar navigation rail (`neutral active state` via `--color-neutral` / `--color-surface-*`, `0` horizontal nav bar, `0` orange/ochre active stripe per `BRULE-050`, mobile drawer `< 1024 px`).
     3. **`topbar` (`.tp-topbar`):** Sticky workspace context bar persisting Enterprise/Org/OrgUnit/Project/Env scope across `F5` reloads (`fixing PG-005`), search/CommandPalette trigger, and neutral notification/health indicators.
     4. **`responsive-table` (`.tp-responsive-table`):** Semantic `<table>` at `>= 768 px` automatically reflowing to stacked `<dl>`-style labeled rows at `320–767 px` (`0` horizontal page scroll).
     5. **`metric-strip` (`.tp-metric-strip`):** Hairline KPI strips (`tabular-nums` monospace for IDs, hashes, durations, `micro-USD`/`pico-USD` amounts), trace causal waterfalls (`FEAT-087`), and lightweight accessible SVG chart bars paired with toggleable data-table equivalents (`WCAG 2.2 AA`).
     6. **`topology-canvas` (`.tp-topology-canvas`, `FEAT-140`):** Deterministic `8`-layer DAG layout (`zero physics-simulation library bloat`) with full keyboard roving `tabindex` + `SPOF` cut-set summary list.
     7. **`diff-viewer` (`.tp-diff-viewer`, `FEAT-143`):** Side-by-side (`>= 768 px`) and unified (`< 768 px`) semantic JCS revision diff viewer.
   - **Automated CI Gate (`scripts/ci/check.go --ui-layout`):** Rejects `:root` color overrides, raw `#hex` literals, `overflow-x: hidden`/`clip` on `html`/`body`, dotted status pills (`StatusPill` remains unframed typographic text), and any `.tp-*` class family outside the `7` sanctioned primitives above.
3. **Font & Dependency Cleanup (`CONF-T03-02`):**
   - Remove unused `"@fontsource/figtree"` from `web/console/package.json`, retain the self-hosted `Google Sans` (`OFL-1.1`) `.woff2` bundle, and update `AGENTS.md` / `ADR-0007` cross-references during `TEEP-04+` to reflect `local-google-sans-fonts.css`.

### 4.2 Lazy Route & Locale Code-Splitting Budget (`<= 250 KB` Gzip Initial JS, `NFR-015`)

| Bundle / Async Chunk | Contents | Gzip Budget Target (`[HYPOTHESIS]`) | Loaded When |
|---|---|---:|---|
| **`entry-initial` (Sync Boot Critical)** | `react`, `react-dom`, `openapi-fetch` + CSRF/If-Match client, core `@astryxdesign/core` shell primitives, `en.json` fallback dictionary, `/login`, `/setup`, `ConsoleShell`, `<PermissionBoundary>` (`PG-014` compliant) | **`<= 195 KB` gzip** *(hard gate `<= 250 KB`)* | Initial page load |
| **`locale-{lang}` (`14` Async Chunks)** | Each non-English locale JSON (`zh-Hans` .. `vi`) | `~8–14 KB` gzip each | Only when active locale `!= en` |
| **`chunk-monitor-finops`** | Overview, Traces + Waterfall, FinOps Budgets/Rollups/Chargeback/Invoices (`FEAT-037..043`), `OperationalChartPrimitive` | `<= 45 KB` gzip | Navigating to **Monitor / FinOps** |
| **`chunk-gateway-routing`** | Connections + Sanitized Probe Banner (`PG-013`), Model Catalog, Routes + Conditional Builder, Deprecation Advisor (`FEAT-022`), Cache/Prompt/Eval | `<= 50 KB` gzip | Navigating to **Gateway / Agentic** |
| **`chunk-playground`** | Multi-Modal / MCP / Realtime Playground (`FEAT-124`, ephemeral auto-revoking session key `PG-006`) | `<= 35 KB` gzip | Navigating to **Playground** |
| **`chunk-marketplace-ext`** | Curated Marketplace (`FEAT-106`), Extension Installer, Delta-P Consent Modal, Solution Pack Wizard (`FEAT-147`) | `<= 40 KB` gzip | Navigating to **Ecosystem** |
| **`chunk-declarative-ui`** | `DeclarativeUIRenderer` (`tanpopo.ui.v1`) for `FEAT-104` extension pages, tabs, forms, widgets, & charts | `<= 30 KB` gzip | Mounting any extension `ui_contributions` surface |
| **`chunk-topology-whatif-diff`** | `8`-Layer `topology-canvas` (`FEAT-140`), What-If Replay Studio (`FEAT-139`), `diff-viewer` (`FEAT-143`), Chaos & Fleet | `<= 45 KB` gzip | Opening Topology, What-If, Revision Diff, Destructive Blast-Radius Modal, Chaos, or Fleet |

### 4.3 Host-Rendered Declarative Extension UI Schema (`tanpopo.ui.v1`, `DEC-CAND-17=A`)

Extensions declare `ui_contributions` in `manifest.yaml` pointing to `ui/*.json` validated at `tanpopo plugin pack` and install time against `schemas/tanpopo-ui-v1.schema.json`:
1. **Seven Supported Surface Slots:** `settings_form` (auto-generated or layout-annotated connection/plugin config), `standalone_page` (under Ecosystem / Extension nav), `entity_detail_tab` (Route, Connection, Model, Trace, or MCP Server drawer tab), `dashboard_widget` (KPI / chart card), `report_table` (paginated `responsive-table`), `chart_panel` (`line | bar | stacked_bar | distribution` rendered via `OperationalChartPrimitive`), and `contextual_action` (confirmation-gated POST action with `If-Match` + `X-CSRF-Token`).
2. **Zero-XSS / Zero-Exfiltration Security Contract (`BRULE-044`, `045`):**
   - **No script, HTML, CSS, or URL injection:** Schema supports typed data bindings (`$.data.items[*].latency_ms` strict JSONPath subset — zero JS expressions), typed formatters (`integer`, `pico_usd`, `duration_ms`, `timestamp_utc`, `status_enum`, `monospace_id`, `badge_count`), and `i18n_key` references resolved strictly against the extension's offline `locales/{15}.json` files (`validated for 15-locale completeness at pack time!`).
   - **Host-Proxied Data & Actions Only:** Data sources and action targets reference only declared relative extension proxy endpoints (**`/admin/v1/extensions/{id}/ui-data/{sourceId}`** and **`/admin/v1/extensions/{id}/ui-actions/{actionId}`**) gated by host RBAC (`BRULE-030`), `X-CSRF-Token`, `<= 1 MiB` JSON response cap, and `BlindHostCredentialBroker` (`0` direct browser-to-third-party fetches!).
3. **Eliminating Raw Enum Leaks (`PG-003`) & `403` Empty-State Leaks (`PG-014`):**
   - Add an exhaustive TypeScript `translateEnum(category, value)` helper checked by `npm run check:i18n` against all `openapi/admin-v1.yaml` `enum` arrays so adding a new OpenAPI enum without `15`-locale translations fails `npm run build`.
   - Wrap every authorized route/panel in **`<PermissionBoundary>`** rendering a clean localized permission-guidance view (`0` misleading `"0 routes"` empty-state cards, `0` metric counters, and `0` mutation CTAs when `403`, `BRULE-030`).

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Keeps initial Console JS well under `250 KB` gzip (`projected ~162–188 KB`) across all `153` `SCEN-E` features while maintaining `0` external CDN requests (`NFR-012`), `WCAG 2.2 AA` (`NFR-013`), and `320–1920 px` zero overflow.
- Gives extension authors (`PER-09`) instant Light/Dark, mobile-responsive, `WCAG 2.2 AA`, `15`-language Console UIs (`forms, tabs, pages, charts, tables, actions`) with **zero XSS or supply-chain JS risk** on the Admin origin (`DEC-CAND-17=A`).

### 5.2 Trade-Offs & Residual Risks
- **Expressiveness Ceiling of Declarative `tanpopo.ui.v1`:** Extensions cannot ship arbitrary bespoke WebGL canvases, custom rich-text code editors, or freeform pixel-positioned layouts (`by explicit Founder decision DEC-CAND-17=A / REJ-002`).
- **Async Route Chunk Loading UX:** First navigation to lazy chunks (e.g., Topology or Playground) incurs a `< 50 ms` local embedded `.gz` asset fetch; `<Suspense>` boundaries must render layout-stable Astryx `<Skeleton>` placeholders to prevent Cumulative Layout Shift (`CLS = 0`).

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur in `TEEP-04+`:

1. **Initial Bundle Ceiling Breach (`NFR-015`):** `npm run build` (`check-bundle-size.mjs`) exceeds `250,000` bytes (`250 KB` gzip) on `dist/index.html` initial JS entries or exceeds `50 KB` gzip on initial CSS.
2. **Viewport Overflow or Accessibility Violation (`NFR-013`, `COND-PO-04`):** Playwright verification across `Chromium`, `Firefox`, and `WebKit` at `320`, `375`, `768`, `1024`, `1440`, and `1920` px with **populated localized (`de`, `ru`, `th`, `vi`, `ja`) data** and mounted `tanpopo.ui.v1` extension widgets finds `scrollWidth > clientWidth` (`> 0` px overflow) or `> 0` critical/serious `axe-core` violations.
3. **Declarative UI XSS or Network Escape:** Security fuzzing of `tanpopo.ui.v1` descriptors triggers any DOM script execution, inline style injection, or outbound browser network request outside `/admin/v1/*`.
