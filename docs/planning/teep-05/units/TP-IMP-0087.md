---
unit_id: "TP-IMP-0087"
wave: "W3"
title: "Host-Rendered Declarative Extension UI Engine (tanpopo.ui.v1: 7 Slots, 14 Semantic Nodes, Turing-Incomplete RestrictedJsonPath Prototype-Pollution Fence, Strict CSP & ExtensionErrorBoundary — ADR-CAND-15)"
status: PLANNED_UNSTARTED
owner_role: "Frontend Engineer"
secondary_roles:
  - "Software Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0085"
features:
  - "FEAT-104"
domains:
  - "DOM-17"
br_ids:
  - "BR-104-01"
  - "BR-104-02"
  - "BR-104-03"
brule_ids:
  - "BRULE-025"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-044"
  - "BRULE-045"
  - "BRULE-050"
ac_ids:
  - "AC-104-01"
  - "AC-104-02"
  - "AC-104-03"
lifecycle_ids:
  - "LC-18"
adr_ids:
  - "ADR-CAND-15"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-17"
arch_ids:
  - "ARCH-018"
nfr_ids:
  - "NFR-013"
  - "NFR-014"
inn_ids: []
direct_sql_tables:
  - "extension_ui_descriptors"
migration_steps: []
ctv_ids:
  - "CTV-SEC-06"
  - "CTV-SEC-10"
error_codes:
  - "invalid_declarative_ui_schema"
obligations: []
target_paths:
  - "internal/extension/ui/"
  - "internal/admin/http/extension_ui_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/ui/declarative/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0087` — Host-Rendered Declarative Extension UI Engine (tanpopo.ui.v1: 7 Slots, 14 Semantic Nodes, Turing-Incomplete RestrictedJsonPath Prototype-Pollution Fence, Strict CSP & ExtensionErrorBoundary — ADR-CAND-15)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Frontend Engineer` · **Wave:** `W3` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements `FEAT-104` (`ADR-CAND-15`, `DEC-CAND-17=A`, `BRULE-044/045`, `LC-18`): the host-rendered declarative extension UI engine that lets `.tpkg` extensions contribute Console UI as static `tanpopo.ui.v1` JSON descriptors — validated server-side against `tanpopo-ui-v1.schema.json`, persisted in `extension_ui_descriptors`, and rendered exclusively by host TDS Layers 3–4 inside `web/console/src/ui/declarative/`. The engine provides 7 mount slots and 14 semantic node types (DOC-13 §6), a Turing-incomplete `RestrictedJsonPath` binder with an explicit `__proto__`/`constructor`/`prototype` denylist (`CTV-SEC-06`), a strict CSP on console responses, `field.secret_slot` write-only secret handling through the Vault/`BlindHostCredentialBroker` path (zero plaintext readback to browser or guest Wasm), a three-behaviour host action allowlist (`admin_api_mutation` with `CTV-SEC-10` sandboxing, `copy_to_clipboard`, `navigate_internal`), and `<ExtensionErrorBoundary>` fault isolation so a broken extension can never crash `WorkspaceShell`. Rendering inherits the `TP-IMP-0055` facade through the `W0`/`W1` exit gates; no extension code executes JavaScript on the console origin.

- **Wave context:** Wave `W3` (Polyglot (Go/Rust/TS) Extension Host, tanpopo.ui.v1 Declarative UI, Marketplace, Notifications & DX); wave exit gate is `TP-IMP-0094`. Features owned here: `FEAT-104`
- **Secondary roles:** `Software Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0088`, `TP-IMP-0090`, `TP-IMP-0092`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0088`, `TP-IMP-0090`, `TP-IMP-0092` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-104` |
| Domains (`DOM-*`) | `DOM-17` |
| Business requirements (`BR-*`) | `BR-104-01`, `BR-104-02`, `BR-104-03` |
| Business rules (`BRULE-*`) | `BRULE-025`, `BRULE-030`, `BRULE-031`, `BRULE-044`, `BRULE-045`, `BRULE-050` |
| Acceptance criteria (`AC-*`) | `AC-104-01`, `AC-104-02`, `AC-104-03` |
| Lifecycles (`LC-*`) | `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-15` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-17` |
| Architecture enablers (`ARCH-*`) | `ARCH-018` |
| Non-functional requirements (`NFR-*`) | `NFR-013`, `NFR-014` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | `CTV-SEC-06`, `CTV-SEC-10` |
| Canonical errors | `invalid_declarative_ui_schema` |
| Assurance obligations | — (none owned by this unit) |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Domain specification [06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md](../../../teep/04-specifications/06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md).
- TDS specification [13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md](../../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §6 (`tanpopo.ui.v1` slots/nodes, CSP, `RestrictedJsonPath`, action allowlist) and §1 Layer 5.
- Architecture contract [11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md](../../../teep/03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) §1.1 (`ui-data`/`ui-actions` endpoints) and §3 (Layer 5 boundary); ADR [ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md](../../../teep/03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md).
- Frozen UI schema `docs/teep/04-specifications/contracts/schemas/tanpopo-ui-v1.schema.json` (`tanpopo.ui.v1`; read-only in this unit).
- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0085`) are the only entry prerequisites; wave `W3` depends on wave(s) ['W1'] per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/extension/ui/` |
| 2 | `internal/admin/http/extension_ui_handlers.go` |
| 3 | `openapi/admin-v1.yaml` |
| 4 | `web/console/src/ui/declarative/` |
| 5 | `web/console/src/i18n/` |
| 6 | `internal/webui/dist/` |

| Surface | Owned paths in this unit | Responsibility |
|---|---|---|
| Descriptor validation + storage | `internal/extension/ui/` | Go authoritative validation of descriptors against `tanpopo-ui-v1.schema.json` at pack/stage/render time; persistence gateway for `extension_ui_descriptors`; `RestrictedJsonPath` + `VisibilityCondition` evaluation with bounded depth/payload. |
| Admin endpoints | `internal/admin/http/extension_ui_handlers.go`, `openapi/admin-v1.yaml` | `GET /admin/v1/extensions/{id}/ui-data/{sourceId}` (scoped, RLS-bound reads) and `POST /admin/v1/extensions/{id}/ui-actions/{actionId}` (CSRF + `If-Match` + RBAC/ABAC + Four-Eyes for `HIGH_RISK_FOUR_EYES` + JCS audit); invalid descriptors fail `422 invalid_declarative_ui_schema`. |
| Host renderer | `web/console/src/ui/declarative/` | `DeclarativeSlotHost`, `SemanticNodeRenderer` (14 node types mapped to TDS primitives/patterns per DOC-13 §6.1), `jsonPathBinding`, `ExtensionErrorBoundary`. Imports Layers 1–4 only: zero `@astryxdesign/*`, zero `eval`, zero `dangerouslySetInnerHTML`, zero `<iframe>`. |
| Localization + embed | `web/console/src/i18n/`, `internal/webui/dist/` | Host-side keys for renderer chrome (slot titles, error-boundary copy, action confirmations) in all 15 locales; extension dictionaries resolve `locale -> en` key-by-key; built output synced via `npm run sync:embed`. |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/` (the declarative renderer must never reach it); final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (1):** `extension_ui_descriptors`.

**Domain-scoped tables consumed (4):** `extension_installations`, `extension_packages`, `extension_ui_descriptors`, `extension_versions`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reaches them only through the scoped admin API/storage port under the 5-role PG16 FORCE RLS model (never direct SQL from the browser).

**Lifecycle state machines:** `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `invalid_declarative_ui_schema` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Descriptor bounds are structural: `section` nesting depth `<= 4`, `<= 256` semantic nodes per contribution, `RestrictedJsonPath` depth `<= 8` and payload `256 B..1 MiB`, `field.code` `<= 64 KiB`, `field.text` length `<= 16384` — enforced server-side (authoritative) and re-checked defensively in the host renderer.
- Prototype-pollution fence: paths matching `(^|\.)(__proto__|constructor|prototype)(\.|\[|$)` (and `..` descent, `?()` filters, eval) are rejected before binding (`CTV-SEC-06`); binding reads use `Object.hasOwn` semantics only.
- Zero-code fence: no third-party JS bundles, iframes/embeds/objects, `<script>`/`<style>` strings, raw-HTML sinks, `javascript:`/`data:text/html` URIs, or external `https://` assets; icons resolve only against host-bundled `SafeIconId` values.
- `field.secret_slot` is write-only (`x-tanpopo-secret-slot`, `write_only: true`): secret values flow browser → vault/broker only and are never returned in `ui-data` responses (`CTV-SEC-10`).
- Fault isolation: every `SlotContribution` mounts inside `<ExtensionErrorBoundary>`; render exceptions, schema mismatches, and `ui-data` 5xx degrade to an isolated localized `Banner` (DOC-13 §6.2) while `WorkspaceShell` and sibling slots keep working (`AC-104-03`).
- Charts are host-rendered `OperationalChart` with mandatory `accessible_table_fallback: true`; amounts inside descriptors format via `PicoAmountDisplay` (zero float paths).
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- This unit is the console-origin code-execution boundary (`BRULE-044` invariant 6): extension-supplied JSON is data, never code — the CSP (`default-src 'none'; script-src 'self'; … frame-src 'none'; object-src 'none'`) is asserted on console responses served with the renderer.
- Action dispatch is allowlist-only: `admin_api_mutation` (through the sandboxed `ui-actions` endpoint with CSRF/`If-Match`/FORCE RLS/Four-Eyes), `copy_to_clipboard` (sanitized scalars only, never secrets), `navigate_internal` (validated internal paths only). Any other `action_id` fails closed.
- `ui-data` reads are org/project-scoped under FORCE RLS; cross-tenant descriptor/data access returns the non-disclosing canonical denial, and the error boundary never echoes payload secrets or raw descriptor internals.

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- descriptor/schema/action failures surface as `422 invalid_declarative_ui_schema` (owned here) rendered inside `<ExtensionErrorBoundary>`; transport/permission failures consume their owning units' canonical errors via `tErrorCode`.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (this unit's own lock record excepted only at execution of `TP-IMP-0108`).

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 3 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: `CTV-SEC-06`, `CTV-SEC-10` — each is `PLANNED` at TEEP-05 exit (`0/61` CTV production-runtime verified program-wide; only `TP-IMP-0111` may claim `VERIFIED_IN_PRODUCTION_RUNTIME`).
- Schema/security suite: Go tests `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/extension/ui/... ./internal/admin/http/...` covering slot/node validation, depth/node/payload bounds, `__proto__`/`constructor`/`prototype` rejection (`CTV-SEC-06`), secret-slot write-only/no-readback (`CTV-SEC-10`), and action-allowlist denial.
- Renderer suite: `npm run typecheck && npm test` in `web/console/` with declarative-renderer tests — all 14 node types render to their TDS mapping, a throwing descriptor is caught by `<ExtensionErrorBoundary>`, clipboard/navigation actions honour their fences, and zero `@astryxdesign/*` imports exist under `src/ui/declarative/` (`check-tds-boundaries.mjs`).
- Console gate: `npm run check:i18n && npm run build && npm run sync:embed`; `0` axe-core WCAG 2.2 AA violations incl. chart accessible-table toggles; six-viewport zero-overflow sweep with a maximal (256-node) descriptor mounted.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0094`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.

## 7. Assurance Obligation & Defect Closure Mapping

No assurance obligation is owned by this unit.

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0085`); wave `W3` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `1`, AC `3`, CTV `2`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop` disables the declarative slots (contributions render nothing) and removes the renderer; `extension_ui_descriptors` rows written meanwhile stay inert because `TP-IMP-0088` (marketplace/installer consumption) has not started. No schema migration is owned here, so no data rollback is required.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
