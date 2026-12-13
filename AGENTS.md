# AGENTS.md

Project-specific guidance for AI coding agents.

<!-- TANPOPO-CONSOLE:START -->
## Tanpopo Web Console v2 — Astryx Neutral (`ADR-0007`, `DEC-086`, `DEC-087`)

- **Stack:** React 19 + TypeScript 5.9 (strict) + Vite 7 + official `@astryxdesign/core` & `@astryxdesign/theme-neutral` (`web/console/src/astryx-themes.ts`, generated via `astryx theme add neutral`) + Astryx Neutral token-bridged layered layout CSS (`@layer reset, astryx-base, astryx-theme, tokens, base, layout, components` under `web/console/src/styles/`) + `lucide-react` icons + OpenAPI-typed `openapi-fetch` client (`src/api/`).
- **Visual Direction:** Astryx Neutral (restrained neutral light & dark modes synchronized via root `<Theme theme={themes[defaultThemeSlug]} mode={theme}>` covering both pre-login `/setup`/`/login` and post-login workspaces). Zero beige/ochre surfaces and zero decorative colored stripes/bars; neutral selected states; semantic colors reserved for warnings, errors, success states, and destructive actions.
- **Rules:**
  - Prefer official `@astryxdesign/core/*` components (`Button`, `IconButton`, `TextInput`, `TextArea`, `CheckboxInput`, `Selector`, `MultiSelector`, `Typeahead`, `CommandPalette`, `MoreMenu`, `MetadataList`, `Banner`, `Badge`, `Token`, `TabList`/`Tab`, `SegmentedControl`, `Stepper`, `Dialog`/`AlertDialog`, `Drawer`, `CodeBlock`, `EmptyState`, `Skeleton`, `Kbd`) over custom duplicates; build specialized operational patterns (responsive stacked mobile tables, sidebar rail, metric strip) strictly on Astryx Neutral CSS tokens. **Governance Amendment A (`TP-IMP-0048`): every Astryx rule in this file is scoped to the transitional adapter layer `web/console/src/ui/adapters/astryx/` only — production UI outside that directory must consume the Tanpopo Design System (TDS) facade (from `TP-IMP-0055`) and must never import `@astryxdesign/*` directly; the final visual identity stays unlocked until Wave W5B.**
  - Zero nested cards, zero decorative badges (`CountPill` renders unified neutral Astryx `Badge` for numeric counts; `StatusPill` renders compact unframed typographic status/severity labels without dots, borders, or colored backgrounds using Astryx Neutral semantic text tokens), concise single `<h1>` per page, and `tabular-nums` monospace for IDs, hashes, durations, and integer micro-USD / nano-USD amounts.
  - **Zero horizontal scrollbar at page level** (`document.documentElement.scrollWidth <= document.documentElement.clientWidth`) across `320`, `375`, `768`, `1024`, `1440`, and `1920` CSS px. **Never** use `overflow-x: hidden` or `overflow-x: clip` on `html` or `body` (enforced by `scripts/ci/check.go --ui-layout`).
  - **Air-Gap / Offline:** Alias `@astryxdesign/theme-neutral/fonts.css` to local `web/console/assets/fonts/local-figtree-fonts.css` in `vite.config.ts` and `vitest.config.ts`, and bundle tree-shaken SVG icons; `0` external runtime requests or CDN URLs.
  - **15-Language i18n (`en` canonical source, offline-bundled) & Strict Accessibility:** All UI copy lives in `web/console/src/i18n/locales/*.json` (zero hardcoded non-English copy in component/page files, enforced by `npm run check:i18n` and `scripts/ci/check.go --ui-layout`), meet `WCAG 2.2 AA` (`0` `axe-core` violations), preserve all CSRF (`X-CSRF-Token`) and optimistic concurrency (`If-Match`) API guards, and keep initial JS bundle `<= 250 KB` gzip.
- **Commands (inside `web/console/` after `npm ci --ignore-scripts`):**
  - `npm run typecheck` — strict TypeScript check (`tsc --noEmit`)
  - `npm test` — Vitest + Testing Library + `axe-core` accessibility suite
  - `npm run build` — regenerate OpenAPI types/policy, Vite build, generate `.gz` siblings, and verify `<= 250 KB` gzip initial JS budget
  - `npm run sync:embed` — copy `web/console/dist/` into `internal/webui/dist/` for `go:embed` single-binary builds
<!-- TANPOPO-CONSOLE:END -->

<!-- TANPOPO-HANDOFF:START -->
## Tanpopo Cold-Start Agent Navigation & Protected `main` / `develop` Governance Gate (`DEC-099`, `DEC-100`, `DEC-103`, `DEC-104`, `DEC-105`)

**Current Product Owner & Governance Directives (`DEC-097`, `DEC-098`, `DEC-099`, `DEC-100`, `DEC-103`, `DEC-104`, `DEC-105`):**
- **Mandatory Repository-Local Git Identity (`DEC-005`, `DEC-100`):** Before creating **any** commit in a fresh session or VM, configure and verify repository-local Git identity (`never rewrite existing historical commits`):
  ```bash
  git config --local user.name "Nguyễn Công Ben"
  git config --local user.email "nben940665@gmail.com"
  git var GIT_AUTHOR_IDENT && git var GIT_COMMITTER_IDENT
  ```
  Every future agent-created commit MUST use this exact author and committer identity (`Nguyễn Công Ben <nben940665@gmail.com>`).
- **Protected `main` & `develop` Two-Branch Workflow (`DEC-099`, merged via PR `#52` at `032e7d5d742134833abd0eb85aa262da8ea39d69`):** **`main` (`origin/main`) is the protected, accepted integration baseline** (`Ruleset #28474043`: `0` direct commits/pushes, `allowed_merge_methods=["merge"]`, `6` strict required status checks, `0` force-push/deletion), and **`develop` (`origin/develop`) is the sole active development branch** (`Ruleset #28475512`: `0` force-push/deletion, `0` `feature/*`, `fix/*`, `planning/*`, `qa/*`, `signing/*`, or temporary branches). All agents perform implementation, planning, specification, documentation, and remediation work on `develop` under **single-writer coordination** (`git fetch origin` + fast-forward alignment before starting and pushing), integrate accepted checkpoints into `main` exclusively via Pull Requests (`develop` → `main`) using **`--no-ff` merge commits** (`never squash, rebase, rewrite history, force-push, click UI "Update branch", or delete develop`), and **fast-forward synchronize `develop` from `origin/main`** (`git merge --ff-only origin/main`) immediately after every integration. **Explicit Founder Approval Invariant:** Ruleset `#28474043` sets GitHub `required_approving_review_count=0` solely to avoid GitHub's single-owner self-approval deadlock on `nguywnben/tanpopo` — **agents must NEVER merge a PR into `main` autonomously (`even when mergeStateStatus=CLEAN`) without recorded independent review AND explicit Founder authorization**, and must never merge unapproved milestones or authorize releases implicitly.
- **Consolidated Baseline, Transitional Astryx / `Wave W5B` `TDS` Boundary & Active Stage Gate (`DEC-098`, `DEC-100`, `DEC-102`, `DEC-103`):** Pre-expansion implementation baseline `ac9ae87a68f095203de82968ac5d08729e33a531` (`Unsigned RC9 — BASELINE_STABLE`, `TP-IMP-0001`..`0046` `DONE`, `0047` `READY_FOR_GATE_REL_07`), ratified `TEEP-01`..`TEEP-03` (`9baa8ca6adb5e2a94a4d16a88bb872bd5aef8bdb`, `DEC-100`), and `TEEP-04` Comprehensive Specification Engineering under [`docs/teep/04-specifications/`](./docs/teep/04-specifications/00-SPECIFICATION-INDEX.md) preserve `Wave W5B` for the first-party **Tanpopo Design System (`TDS`)** (`treating @astryxdesign/* strictly as transitional during W0..W5 and keeping final visual identity, typography, palette, and component aesthetics UNLOCKED pending Founder Google Stitch approval`). **Execution stopped after formal acceptance at `TEEP-04 — SPECIFICATION REVIEW GATE` (APPROVED via `DEC-102` on Pass 18 independent APPROVE at `cc6bedb7a0d2eeba61d57634fcb77a0e0081407c`; `RR-T04-REV-01` closed under machine guard — see [`docs/teep/04-specifications/data/formal-acceptance-record.json`](./docs/teep/04-specifications/data/formal-acceptance-record.json))** — `TEEP-05` is **APPROVED under `DEC-104`** (Founder acceptance on `PAND-69`, `2026-12-13`; accepted planning SHA `6d13799b74c9114ccf7dd3fe3fc97cfa1f2acce0`, PR #54 `--no-ff` merge `57b20aaa57233522eea63be796d2314323629c66`, `6/6` required CI green; the 67-unit planning package under [`docs/planning/teep-05/`](./docs/planning/teep-05/00-IMPLEMENTATION-PROGRAM-INDEX.md) remains byte-frozen at `57b20aaa`), and **Waves `W0–W5` implementation is AUTHORIZED under `DEC-105`** (Founder authorization on `PAND-84`, `2026-12-13`; `TP-IMP-0048..0107`, 60 units). The **Section 3 lifecycle transition is ACTIVE**: live execution state under [`docs/execution/teep-05/`](./docs/execution/teep-05/README.md) + [`scripts/validation/`](./scripts/validation/validate_active_implementation.py), historical `784a0c8e`/`57b20aaa` corpora frozen byte-identical and replayed hermetically in CI Stage 2, and one unmerged cumulative PR (`develop` → `main`, auto-merge off) carrying the program — **production implementation begins at `TP-IMP-0048` only after Section 3.4 independent qualification** (serialized Code Reviewer + Security Auditor on the exact transition SHA); `Wave W5B`/`W6` (`TP-IMP-0108..0114`) remain excluded and unstarted with `visual_identity_locked: false`, and **never** create tags or publish releases (`GATE-REL-07` **`BLOCKED`**).

If you are starting a fresh session with no prior chat context:
1. **Read [`docs/governance/execution-baseline.md`](./docs/governance/execution-baseline.md) and [`docs/governance/repository-branch-consolidation.md`](./docs/governance/repository-branch-consolidation.md) FIRST** (`EXEC-BL-001-APPROVED`, `DEC-098`, `DEC-099`, `DEC-100`).
   - Preserve stage gates (`TEEP-04 -> TEEP-05`, `Gate G4`, `GATE-REL-07`), independent fresh-context reviews (`code-reviewer`, `security-auditor`), immutable commit SHA checkpoints, `snapshot.Manager` `CheckServingReady()`, and explicit `BlindHostCredentialBroker` `Config.PolicyResolver` wiring for credentialed connections.
   - Never tag or publish releases (`GATE-REL-07`).
2. **TEEP Expansion Packages (`TEEP-01..03 Ratified via DEC-100; TEEP-04 APPROVED via DEC-102; TEEP-05 APPROVED via DEC-104; W0–W5 AUTHORIZED via DEC-105 — Section 3 Transition Active`):** [`docs/teep/01-intelligence/`](./docs/teep/01-intelligence/00-RESEARCH-INDEX.md), [`docs/teep/02-product/`](./docs/teep/02-product/02b-scope-lock/00-SCOPE-LOCK-INDEX.md), [`docs/teep/03-architecture/00-ARCHITECTURE-INDEX.md`](./docs/teep/03-architecture/00-ARCHITECTURE-INDEX.md) (`15` ratified `ADR-CAND-*` records), and [`docs/teep/04-specifications/00-SPECIFICATION-INDEX.md`](./docs/teep/04-specifications/00-SPECIFICATION-INDEX.md) (`153` features across `26` domains + validated contracts), plus the `TEEP-05` planning package [`docs/planning/teep-05/00-IMPLEMENTATION-PROGRAM-INDEX.md`](./docs/planning/teep-05/00-IMPLEMENTATION-PROGRAM-INDEX.md) (`DEC-104` APPROVED via `PAND-69`/PR #54 `57b20aaa`, byte-frozen planning baseline; 67 units `TP-IMP-0048..0114` + registers) and the active execution state [`docs/execution/teep-05/`](./docs/execution/teep-05/README.md) + [`scripts/validation/`](./scripts/validation/validate_active_implementation.py) (`DEC-105` via `PAND-84`; production execution at `TP-IMP-0048` only after Section 3.4 qualification).
3. **RC9 Implementation Index & Contracts (`M0`–`M5`):** [`docs/planning/implementation-index.md`](./docs/planning/implementation-index.md) → `docs/planning/units/TP-IMP-xxxx.md`, [`proto/tanpopo/extension/v1/runtime.proto`](./proto/tanpopo/extension/v1/runtime.proto), [`openapi/`](./openapi), [`db/spec-check/`](./db/spec-check), and [`docs/architecture/spike-results.md`](./docs/architecture/spike-results.md).
4. **Audit, Gap & Documentation Hubs:** [`docs/reviews/execution-readiness.md`](./docs/reviews/execution-readiness.md), [`docs/reviews/unresolved-gaps.md`](./docs/reviews/unresolved-gaps.md), [`README.md`](./README.md) & [`docs/README.md`](./docs/README.md).
<!-- TANPOPO-HANDOFF:END -->

## Repository Workspace Paths, Pre-Push Validation & Quality Contract (`TP-IMP-0005`, `ADR-0007`, `DEC-099`, `DEC-100`)

- Read [`CONSTRAINTS.md`](./CONSTRAINTS.md) before writing code. Do not weaken it to make a change pass.
- **Verify Repository-Local Git Identity Before Every Commit (`DEC-005`, `DEC-100`):** Always ensure `git config --local user.name` is `"Nguyễn Công Ben"` and `git config --local user.email` is `"nben940665@gmail.com"` (`verified via git var GIT_AUTHOR_IDENT && git var GIT_COMMITTER_IDENT`; never rewrite existing commits).
- **Work on `develop` & Integrate via `--no-ff` Pull Requests into `main` (`DEC-099`):** Perform all authorized work (atomic Conventional Commits) on `develop` (`origin/develop`) with zero auxiliary branches, integrate accepted checkpoints into `main` strictly via Pull Requests using `--no-ff` merge commits after all `6` required GitHub status checks pass and explicit Founder approval is granted (`never squash, rebase, force-push, click UI "Update branch", or delete develop`), and fast-forward `develop` from `origin/main` (`git merge --ff-only origin/main`) after each merged PR. Before **every** push to `origin/develop`, run all applicable checks: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test -v ./...` and `TANPOPO_TEST_HERMETIC=1 go test -v -race ./...` (on `ubuntu-24.04` / `macos-15`) whenever Go code or SQL/contracts change.
- Web Console package root: [`web/console/`](./web/console/) (`package.json`, `package-lock.json`, `AGENTS.md`, `GEMINI.md`, `assets/fonts/`, `scripts/`, `src/`). Always run `npm ci --ignore-scripts`, keep `0` external runtime requests, and run `npm run typecheck && npm test && npm run build && npm run sync:embed` before committing/pushing UI updates so `internal/webui/dist/` stays synchronized with `web/console/src/`.

<!-- ASTRYX:START -->
Astryx v0.7.16 · 174 components
CLI: run every command as `npx astryx <cmd>` (shown below as `astryx ...`).

SETUP (once, in app entry e.g. main.tsx) — without these, components render unstyled:
  import "@astryxdesign/core/reset.css";
  import "@astryxdesign/core/astryx.css";

WORKFLOW — start every page from a template, never from scratch:
1. `astryx build "<idea>"` — names the template to scaffold from and the parts it lacks.
2. `astryx template <name> <path>` — scaffold it; keep its frame, gap and padding; replace the content.
3. `astryx template <Block>` for parts it lacks; `astryx component <Name>` to read props before using one.
Changing an existing page? Keep it: skip step 2 and add blocks/components inside its sections.
Before you deliver a build, run `astryx doctor --built <dir>`; don't deliver it if it fails.

RULES:
- **Adapter quarantine (Governance Amendment A, `TP-IMP-0048`):** Astryx components may be imported only under `web/console/src/ui/adapters/astryx/` (transitional); production UI elsewhere consumes the TDS facade and never imports `@astryxdesign/*` directly. Within the adapter layer:
- No <div> — components handle all layout and spacing.
- Read `astryx docs layout` before changing a template's frame.
- Dense data = rows (Table, List/Item), not Card-wrapped lists. Badge = counts only.
- Style with component props first, then tokens (var(--color-*|--spacing-*|--radius-*)). No raw hex/px. No StyleX/Tailwind compiler here — don't use xstyle/utility classes directly. Some templates use StyleX and need a compiler plugin; see `astryx docs styling-overview`.
- THEMES: palettes and custom colors go through the theme, never :root overrides. To make or change a theme (colors, fonts, corners, spacing, a look from a picture), prefer the experimental theme editor over hand-written theme files: `astryx experimental theme editor new <name> --like neutral`, then `editor set <name> <thing> <value>` or `editor how "<what you want>"`; wire it with `astryx theme add <name>`; after each change look at it with `astryx experimental theme editor show <name> --png` and open the PNGs it writes (changes nothing in the app); a theme change is not done until you have looked at the pictures. In code, extend an imported theme to customize it; `theme eject <slug>` only forks source. See `astryx docs theme`.
- SELF-CHECK: re-read the file; replace any raw <div>/<span>, imported .css/@apply, or hardcoded #hex/px with the component or a token.

`astryx help` lists every command. Key ones beyond the workflow:
  search "<query>"   find any component / hook / doc / template
  discover <words>   integrations you could add
  docs <topic>       getting-started, principles, tokens, theme … (`astryx docs` lists all)
  docs cli           commands and API reference
  docs authoring     build an integration package, and every field it holds
  upgrade --from <old version> --apply   run after a dependency bump
<!-- ASTRYX:END -->
