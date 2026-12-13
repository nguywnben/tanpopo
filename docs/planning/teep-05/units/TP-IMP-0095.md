---
unit_id: "TP-IMP-0095"
wave: "W4"
title: "Dual-Stack MCP Governance Hub Core (DOM-12 Part 1): Stateful 2025-03-26 + Stateless 2026-07-28 HTTP (-32020/405), JCS schema_hash Pinning & Shadow Twin Rug-Pull Classifier (INN-11), Lifecycle (PG-004) & SM-06 HITL"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0084"
  - "TP-IMP-0094"
features:
  - "FEAT-075"
  - "FEAT-076"
  - "FEAT-077"
  - "FEAT-078"
domains:
  - "DOM-12"
br_ids:
  - "BR-075-01"
  - "BR-075-02"
  - "BR-075-03"
  - "BR-076-01"
  - "BR-076-02"
  - "BR-076-03"
  - "BR-077-01"
  - "BR-077-02"
  - "BR-077-03"
  - "BR-078-01"
  - "BR-078-02"
  - "BR-078-03"
brule_ids:
  - "BRULE-004"
  - "BRULE-018"
  - "BRULE-026"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-031"
  - "BRULE-036"
  - "BRULE-037"
  - "BRULE-038"
  - "BRULE-039"
  - "BRULE-041"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-053"
  - "BRULE-056"
ac_ids:
  - "AC-075-01"
  - "AC-075-02"
  - "AC-075-03"
  - "AC-076-01"
  - "AC-076-02"
  - "AC-076-03"
  - "AC-077-01"
  - "AC-077-02"
  - "AC-077-03"
  - "AC-078-01"
  - "AC-078-02"
  - "AC-078-03"
lifecycle_ids:
  - "LC-14"
adr_ids: []
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-20"
arch_ids:
  - "ARCH-004"
  - "ARCH-008"
  - "ARCH-009"
nfr_ids: []
inn_ids:
  - "INN-11"
direct_sql_tables:
  - "approval_requests"
  - "mcp_drift_reports"
  - "mcp_servers"
  - "mcp_sessions"
  - "mcp_tool_grants"
  - "mcp_tool_pins"
  - "mcp_tools"
migration_steps: []
ctv_ids:
  - "CTV-MCP-01"
  - "CTV-MCP-02"
  - "CTV-MCP-03"
error_codes:
  - "mcp_header_mismatch"
  - "mcp_method_not_allowed_stateless"
  - "mcp_schema_drift_quarantined"
  - "mcp_schema_drift_unapproved"
obligations:
  - "PG-004"
  - "COND-PO-04"
  - "RR-028"
target_paths:
  - "internal/ingress/mcp/"
  - "internal/admin/http/mcp_handlers.go"
  - "openapi/admin-v1.yaml"
  - "openapi/dataplane-v1.yaml"
  - "web/console/src/pages/mcp/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0095` — Dual-Stack MCP Governance Hub Core (DOM-12 Part 1): Stateful 2025-03-26 + Stateless 2026-07-28 HTTP (-32020/405), JCS schema_hash Pinning & Shadow Twin Rug-Pull Classifier (INN-11), Lifecycle (PG-004) & SM-06 HITL

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W4` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-075..078 (LC-14, INN-11, BRULE-038): pooled 2025-03-26 + stateless 2026-07-28 POST-only MCP (-32020 HeaderMismatch, 405 GET/DELETE — CTV-MCP-01/02), JCS schema_hash pinning + Shadow Twin rug-pull/GlassWorm drift quarantine (CTV-MCP-03), full MCP server/grant lifecycle & Official Registry browser (closing MCP half of PG-004), and sync/async SM-06 HITL approvals + long-running MCP tasks.

- **Wave context:** Wave `W4` (Dual-Stack MCP (2025 + 2026-07-28), Official LF A2A v1.0.0, Prompts, Native Evals & Governed RAG); wave exit gate is `TP-IMP-0101`. Features owned here: `FEAT-075`, `FEAT-076`, `FEAT-077`, `FEAT-078`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0096`, `TP-IMP-0097`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0096`, `TP-IMP-0097` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-075`, `FEAT-076`, `FEAT-077`, `FEAT-078` |
| Domains (`DOM-*`) | `DOM-12` |
| Business requirements (`BR-*`) | `BR-075-01`, `BR-075-02`, `BR-075-03`, `BR-076-01`, `BR-076-02`, `BR-076-03`, `BR-077-01`, `BR-077-02`, `BR-077-03`, `BR-078-01`, `BR-078-02`, `BR-078-03` |
| Business rules (`BRULE-*`) | `BRULE-004`, `BRULE-018`, `BRULE-026`, `BRULE-028`, `BRULE-029`, `BRULE-031`, `BRULE-036`, `BRULE-037`, `BRULE-038`, `BRULE-039`, `BRULE-041`, `BRULE-049`, `BRULE-050`, `BRULE-053`, `BRULE-056` |
| Acceptance criteria (`AC-*`) | `AC-075-01`, `AC-075-02`, `AC-075-03`, `AC-076-01`, `AC-076-02`, `AC-076-03`, `AC-077-01`, `AC-077-02`, `AC-077-03`, `AC-078-01`, `AC-078-02`, `AC-078-03` |
| Lifecycles (`LC-*`) | `LC-14` |
| Ratified ADRs (`ADR-CAND-*`) | — (none owned by this unit) |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-20` |
| Architecture enablers (`ARCH-*`) | `ARCH-004`, `ARCH-008`, `ARCH-009` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | `INN-11` |
| Conformance vectors (`CTV-*`) | `CTV-MCP-01`, `CTV-MCP-02`, `CTV-MCP-03` |
| Canonical errors | `mcp_header_mismatch`, `mcp_method_not_allowed_stateless`, `mcp_schema_drift_quarantined`, `mcp_schema_drift_unapproved` |
| Assurance obligations | `PG-004`, `COND-PO-04`, `RR-028` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [05-SPEC-DOM-12-TO-15-MCP-A2A-PROMPTS-AND-EVALUATIONS.md](../../../teep/04-specifications/05-SPEC-DOM-12-TO-15-MCP-A2A-PROMPTS-AND-EVALUATIONS.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W4` depends on wave(s) `W2`, `W3` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/ingress/mcp/` |
| 2 | `internal/admin/http/mcp_handlers.go` |
| 3 | `openapi/admin-v1.yaml` |
| 4 | `openapi/dataplane-v1.yaml` |
| 5 | `web/console/src/pages/mcp/` |
| 6 | `web/console/src/i18n/` |
| 7 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/mcp/` (governance hub) |
| TDS Layer 4 patterns | `Banner`, `StatusLabel`, `AlertDialog`, `PermissionBoundary`, `StackedResponsiveTable` |
| TDS Layer 3 primitives | `Dialog`, `Select`, `Switch`, `TextInput`, `CodeBlock` (schema hash/meta) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `mcp.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | `PG-004` (MCP server half) owned here |

- `LC-14` lifecycle (deprecate/drain/disable/retire/delete) mirrors the `TP-IMP-0062` dialog discipline with grant/blast-radius summaries; schema-hash pinning state and shadow-twin drift quarantine render as warning banners with diff entry points (never auto-approve).
- Dual-stack transport state (2025 stateful vs 2026-07-28 stateless) shows per-server `StatusLabel`s; header-mismatch/method denials render via `tErrorCode` without leaking upstream internals.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (7):** `approval_requests`, `mcp_drift_reports`, `mcp_servers`, `mcp_sessions`, `mcp_tool_grants`, `mcp_tool_pins`, `mcp_tools`.

**Domain-scoped tables consumed (7):** `approval_requests`, `mcp_drift_reports`, `mcp_servers`, `mcp_sessions`, `mcp_tool_grants`, `mcp_tool_pins`, `mcp_tools`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-14` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `mcp_header_mismatch`, `mcp_method_not_allowed_stateless`, `mcp_schema_drift_quarantined`, `mcp_schema_drift_unapproved` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- MCP trust boundary: schema drift quarantines the tool; header/method mismatch is denied before dispatch.
- WORM/legal-hold: retention locks are append-only; single-actor release is forbidden.
- Failure modes are surfaced only through the canonical errors owned in §4 (`mcp_header_mismatch`, `mcp_method_not_allowed_stateless`, `mcp_schema_drift_quarantined`, `mcp_schema_drift_unapproved`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 12 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 3 — `CTV-MCP-01`, `CTV-MCP-02`, `CTV-MCP-03`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/mcp/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/webui/dist/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0101`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `PG-004` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `COND-PO-04` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-028` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0084`, `TP-IMP-0094`); wave `W4` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `12`, CTV `3`, errors `4`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

