---
unit_id: "TP-IMP-0092"
wave: "W3"
title: "Enterprise TDS Console Experience, 15-Locale AST i18n Gate, PG-003/005/006/014 Closure & Multi-Dialect Studio Playground (DOM-20 UI Part: FEAT-120, 121, 122, 124)"
status: PLANNED_UNSTARTED
owner_role: "Frontend Engineer"
secondary_roles:
  - "Software Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0074"
  - "TP-IMP-0087"
  - "TP-IMP-0088"
  - "TP-IMP-0090"
features:
  - "FEAT-120"
  - "FEAT-121"
  - "FEAT-122"
  - "FEAT-124"
domains:
  - "DOM-20"
br_ids:
  - "BR-120-01"
  - "BR-120-02"
  - "BR-120-03"
  - "BR-121-01"
  - "BR-121-02"
  - "BR-121-03"
  - "BR-122-01"
  - "BR-122-02"
  - "BR-122-03"
  - "BR-124-01"
  - "BR-124-02"
  - "BR-124-03"
brule_ids:
  - "BRULE-004"
  - "BRULE-017"
  - "BRULE-025"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-034"
  - "BRULE-045"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-051"
  - "BRULE-060"
ac_ids:
  - "AC-120-01"
  - "AC-120-02"
  - "AC-120-03"
  - "AC-121-01"
  - "AC-121-02"
  - "AC-121-03"
  - "AC-122-01"
  - "AC-122-02"
  - "AC-122-03"
  - "AC-124-01"
  - "AC-124-02"
  - "AC-124-03"
lifecycle_ids:
  - "LC-01"
  - "LC-04"
  - "LC-10"
adr_ids:
  - "ADR-CAND-15"
  - "ADR-CAND-21"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-14"
arch_ids: []
nfr_ids:
  - "NFR-013"
  - "NFR-014"
  - "NFR-015"
inn_ids: []
direct_sql_tables:
  - "virtual_keys"
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "FND-015"
  - "FND-017"
  - "DEF-020"
  - "DEF-080"
  - "PG-003"
  - "PG-005"
  - "PG-006"
  - "PG-014"
  - "RR-012"
target_paths:
  - "web/console/src/shell/"
  - "web/console/src/i18n/"
  - "web/console/scripts/check-i18n.mjs"
  - "web/console/src/pages/playground/"
  - "web/console/src/pages/"
  - "internal/admin/http/playground_handlers.go"
  - "openapi/admin-v1.yaml"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0092` — Enterprise TDS Console Experience, 15-Locale AST i18n Gate, PG-003/005/006/014 Closure & Multi-Dialect Studio Playground (DOM-20 UI Part: FEAT-120, 121, 122, 124)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Frontend Engineer` · **Wave:** `W3` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements the DOM-20 console-experience part of `FEAT-120`, `FEAT-121`, `FEAT-122`, and `FEAT-124` (`ADR-CAND-15`, `CONF-T03-01`): the enterprise TDS workspace shell, the 15-locale AST i18n gate, the `PG-003/005/006/014` remediation contracts (within the full `PG-001..014` matrix owned jointly with the hybrid units), and the multi-dialect Studio Playground. Delivers `WorkspaceShell` with `Cmd/Ctrl+K` `CommandPalette` and live HITL/approval badges (`DEF-020`), URL-synced `ScopeSwitcher` `(org, ou, project, env)` surviving `F5` (`PG-005`/`RR-012`) with scope-keyed cache invalidation (`PG-011` consumption), `<PermissionBoundary>` 403-safe chrome (`PG-014`/`DEF-080`: no `0`-item metric strips, empty states, or ungated CTAs on denial), uniform 7-state lifecycle controls (`Deprecate`/`Drain`/`Disable`/`Retire`/`Delete` with `If-Match` 409 conflict diffs, `PG-004` console side), the exhaustive `tEnum`/`tErrorCode` TypeScript-AST i18n gate (`PG-003`/`FND-017`), and the Studio Playground (unified Route + LogicalModel `Combobox`, side-by-side comparison, live SDK snippets, inline trace waterfall, server-side ephemeral `pg-*` key revocation on End Session/`pagehide` — `PG-006`). Backend lifecycle endpoints are owned by the hybrid units; this unit owns the shell/pattern/i18n/playground surfaces they compose into.

- **Wave context:** Wave `W3` (Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX); wave exit gate is `TP-IMP-0094`. Features owned here: `FEAT-120`, `FEAT-121`, `FEAT-122`, `FEAT-124`
- **Secondary roles:** `Software Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0093`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0093` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-120`, `FEAT-121`, `FEAT-122`, `FEAT-124` |
| Domains (`DOM-*`) | `DOM-20` |
| Business requirements (`BR-*`) | `BR-120-01`, `BR-120-02`, `BR-120-03`, `BR-121-01`, `BR-121-02`, `BR-121-03`, `BR-122-01`, `BR-122-02`, `BR-122-03`, `BR-124-01`, `BR-124-02`, `BR-124-03` |
| Business rules (`BRULE-*`) | `BRULE-004`, `BRULE-017`, `BRULE-025`, `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-034`, `BRULE-045`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-051`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-120-01`, `AC-120-02`, `AC-120-03`, `AC-121-01`, `AC-121-02`, `AC-121-03`, `AC-122-01`, `AC-122-02`, `AC-122-03`, `AC-124-01`, `AC-124-02`, `AC-124-03` |
| Lifecycles (`LC-*`) | `LC-01`, `LC-04`, `LC-10` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-15`, `ADR-CAND-21` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-14` |
| Architecture enablers (`ARCH-*`) | — (none owned by this unit) |
| Non-functional requirements (`NFR-*`) | `NFR-013`, `NFR-014`, `NFR-015` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `FND-015`, `FND-017`, `DEF-020`, `DEF-080`, `PG-003`, `PG-005`, `PG-006`, `PG-014`, `RR-012` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Domain specification [06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md](../../../teep/04-specifications/06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md).
- Domain specification [06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md](../../../teep/04-specifications/06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md) §5 (`FEAT-119..124`, `PG-001..014` matrix, playground contract).
- TDS specification [13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md](../../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §§3.2, 7, 8 (patterns, 15-locale `tEnum` gate, viewport/bundle contracts).
- Architecture contract [11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md](../../../teep/03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) §§1.1, 3.2–3.4 (lifecycle parity endpoints, bundle tiers, `PG-001..014` architecture, progressive disclosure).
- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0074`, `TP-IMP-0087`, `TP-IMP-0088`, `TP-IMP-0090`) are the only entry prerequisites; wave `W3` depends on wave(s) ['W1'] per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `web/console/src/shell/` |
| 2 | `web/console/src/i18n/` |
| 3 | `web/console/scripts/check-i18n.mjs` |
| 4 | `web/console/src/pages/playground/` |
| 5 | `web/console/src/pages/` |
| 6 | `internal/admin/http/playground_handlers.go` |
| 7 | `openapi/admin-v1.yaml` |
| 8 | `internal/webui/dist/` |

| Surface | Owned paths in this unit | Responsibility |
|---|---|---|---|
| Workspace shell | `web/console/src/shell/` | `WorkspaceShell` composition (rail, skip link, single `<h1>`, live approval/notification badges), `ScopeSwitcher` URL + `sessionStorage` sync, `CommandPalette` wiring, UTC ↔ Local TZ `SegmentedControl`. Consumes Layer-4 patterns from `TP-IMP-0055`; owns no raw Astryx imports. |
| Lifecycle + overview pages | `web/console/src/pages/` | 7-state lifecycle action surfaces (modals/menus with `409` diffs) and progressive `PER-01..10` disclosure (Solo hides enterprise menus per `BRULE-034`) composed into hybrid-unit pages without owning their backend deltas. |
| i18n gate | `web/console/src/i18n/`, `web/console/scripts/check-i18n.mjs` | 15-locale catalogs (`en` canonical) + BCP-47 fallback; TS-AST gate enforcing keyset/`{placeholder}` parity, zero hardcoded JSX copy, and zero raw enum interpolation without `tEnum(...)` (`AC-122-02`). |
| Studio Playground | `web/console/src/pages/playground/`, `internal/admin/http/playground_handlers.go`, `openapi/admin-v1.yaml` | Multi-dialect dispatch UI (`/v1/chat/completions`, `/v1/responses`, `/v1/messages`, `/v1beta/models/*`, embeddings/rerank, governed `/mcp` attachment), 2-target compare, SDK snippets, same-origin `--admin-listen` dispatch, ephemeral-key lifecycle. |
| Embed sync | `internal/webui/dist/` | `npm run build && npm run sync:embed` output for shell/playground chunks; lazy route/locale chunking preserved. |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Shell/playground code imports only TDS Layers 3–4 (`src/ui/primitives`, `src/ui/patterns`) plus this unit's `shell/`/`pages/playground/`; transitional Astryx stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (1):** `virtual_keys`.

**Domain-scoped tables consumed (4):** `admin_sessions`, `organizations`, `projects`, `virtual_keys`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reaches them only through the scoped admin API/storage port under the 5-role PG16 FORCE RLS model (never direct SQL from the browser).

**Lifecycle state machines:** `LC-01`, `LC-04`, `LC-10` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** none. This unit consumes canonical errors owned by other units and renders them exclusively through `tErrorCode(...)` (see §3); it introduces no new error code.

- 7-state parity is a UI contract, not just API shape: every lifecycle-bearing page exposes `GET`/`PATCH` (`If-Match`)/`:deprecate`/`:drain`/`:disable`/`:retire`/`DELETE` with `409` conflict diffs and `409 resource_in_use` blast-radius summaries (`FEAT-120`, consuming `TP-IMP-0062`/`0064`/`0095` backends); `MultiSelect`/`Select` grant pickers initialise empty (`PG-001`/`PG-012` consumption — never a silent preselected grant).
- `PermissionBoundary` short-circuits HTTP 403: on denial it renders only the localized access-restricted notice (or omits the widget) — never `0 items` `MetricStrip`/`EmptyState` counters or mutation CTAs (`PG-014`, `AC-121-02`).
- Scope is URL truth: `(org, ou, project, env)` lives in search params + `sessionStorage` fallback, survives `F5`, validates against the authorized session scopes, and synchronously clears scope-keyed query state on change (`PG-005`/`PG-011`/`RR-012`).
- i18n gate is fail-closed: 100% keyset and placeholder parity across all 15 locales, `0` hardcoded JSX text, `0` direct enum interpolation without `tEnum(category, value)` / `tErrorCode(code)` — `npm run check:i18n` reports exact `file:line:column` (`PG-003`).
- Playground keys are ephemeral and server-revoked: End Session, scope change, logout, and `pagehide` (`fetch keepalive`) all `POST /admin/v1/virtual-keys/{id}/revoke` before client state clears (`PG-006`, `AC-124-01`); expired keys render `EXPIRED` via the `effective_status` projection consumed from `TP-IMP-0059` (`PG-002`); zero server prompt persistence (`BRULE-025`).
- All amounts/latencies/tokens in shell + playground render via `PicoAmountDisplay`/string-integer paths in `tabular-nums` (zero float), with `UTC`/`Local TZ` switching per `FEAT-122`.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- The shell is a privilege boundary: `CommandPalette` actions/routes filter by session capability server-side (client filtering is UX only), and every mutation CTA sits inside `PermissionBoundary` so a 403 can never leak counts, rows, or enabled-looking actions (`DEF-080`).
- Playground dispatch stays same-origin on `--admin-listen` (`__Host-` session cookie `SameSite=Strict` + `X-CSRF-Token`, zero cross-port CORS relaxation); ephemeral `pg-*` keys are plane-scoped and revocable, never long-lived `vk_tp_*` substitutes.
- Locale/AST gate prevents information leakage through untranslated or raw-enum error surfaces: canonical errors render only via `tErrorCode` localized strings.

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- shell/playground failures consume owning units' canonical errors via `tErrorCode` (this unit owns no new error code); 403 chrome collapses through `PermissionBoundary` with no partial data rendering.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (this unit's own lock record excepted only at execution of `TP-IMP-0108`).

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 12 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- i18n gate proof: `npm run check:i18n` green (15-locale parity, zero hardcoded copy, zero raw enum interpolation) plus a planted raw-enum fixture fails with `file:line:column` (planned negative test).
- Shell/playground suite: `npm run typecheck && npm test` in `web/console/` covering scope URL sync + `F5` restore, empty-init grant pickers, `PermissionBoundary` 403 rendering (no counters/CTAs), lifecycle `409` diff dialogs, `Cmd+K` filtering, and playground End Session/`pagehide` revoke calls.
- Go handlers: `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...` for playground dispatch/revoke scoping.
- Console gate: `npm run build && npm run sync:embed`; bundle `<= 250 KB` gzip; `0` axe violations (3-browser Playwright certification itself is owned by the `TP-IMP-0094` W3 exit gate); six-viewport zero-overflow sweep in `en` + expanded locales (`de`/`ru`/`vi` text growth).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0094`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-015` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-017` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-020` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-080` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-003` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-005` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-006` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-014` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-012` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0074`, `TP-IMP-0087`, `TP-IMP-0088`, `TP-IMP-0090`); wave `W3` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `12`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop` restores the pre-`0092` shell/playground and relaxes no gate permanently — `check-i18n.mjs` AST rules revert with the commit and must be re-landed before `TP-IMP-0093` onboarding UI merges. Hybrid-unit pages keep their backend contracts; only shell composition is lost.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
