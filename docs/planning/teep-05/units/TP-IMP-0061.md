---
unit_id: "TP-IMP-0061"
wave: "W1"
title: "Hardened Official & Expanded Cloud/Sovereign/GPU Provider Adapters, Multi-Mode Outbound Auth (SigV4, Entra ID, mTLS, OAuth 2.1, Outbound WIF) & Blind Two-Phase Connection Probing (DOM-02 Part 1)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0060"
features:
  - "FEAT-009"
  - "FEAT-010"
  - "FEAT-012"
  - "FEAT-013"
domains:
  - "DOM-02"
br_ids:
  - "BR-009-01"
  - "BR-009-02"
  - "BR-010-01"
  - "BR-010-02"
  - "BR-012-01"
  - "BR-012-02"
  - "BR-013-01"
  - "BR-013-02"
brule_ids:
  - "BRULE-001"
  - "BRULE-003"
  - "BRULE-004"
  - "BRULE-005"
  - "BRULE-012"
  - "BRULE-013"
  - "BRULE-017"
  - "BRULE-024"
  - "BRULE-026"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-044"
  - "BRULE-046"
  - "BRULE-050"
  - "BRULE-054"
ac_ids:
  - "AC-009-01"
  - "AC-009-02"
  - "AC-009-03"
  - "AC-010-01"
  - "AC-010-02"
  - "AC-010-03"
  - "AC-012-01"
  - "AC-012-02"
  - "AC-012-03"
  - "AC-013-01"
  - "AC-013-02"
  - "AC-013-03"
lifecycle_ids:
  - "LC-01"
  - "LC-18"
adr_ids:
  - "ADR-CAND-04"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-004"
  - "ARCH-008"
  - "ARCH-009"
  - "ARCH-014"
  - "ARCH-015"
  - "ARCH-017"
nfr_ids: []
inn_ids:
  - "INN-09"
direct_sql_tables:
  - "connection_secret_bindings"
  - "oauth_authorization_sessions"
  - "oauth_token_leases"
  - "oauth_token_states"
  - "provider_adapters"
  - "provider_connections"
migration_steps: []
ctv_ids: []
error_codes:
  - "ssrf_blocked_destination"
  - "upstream_provider_error"
obligations:
  - "FND-013"
  - "FND-016"
  - "DEF-048"
  - "PG-013"
  - "RR-022"
target_paths:
  - "extensions/official/"
  - "internal/security/broker/"
  - "internal/security/egress/"
  - "internal/security/oauth/"
  - "internal/provider/catalog/"
  - "internal/admin/http/connection_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/providers/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0061` — Hardened Official & Expanded Cloud/Sovereign/GPU Provider Adapters, Multi-Mode Outbound Auth (SigV4, Entra ID, mTLS, OAuth 2.1, Outbound WIF) & Blind Two-Phase Connection Probing (DOM-02 Part 1)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W1` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-009, FEAT-010, FEAT-012, FEAT-013: hardens all official first-party adapters (remediating Bedrock multimodal/probe/slash/SigV4 & Ollama :cloud defects — FND-013/DEF-048), adds expanded Cloud/Sovereign/GPU adapter suite (Vertex AI, Mistral, DeepSeek, xAI, Cohere, Groq, Together, vLLM/SGLang/TGI), wires multi-mode outbound auth (SigV4, Entra ID, mTLS, OAuth 2.1, outbound WIF), and adds blind 2-phase connection probing with actionable UI error banners and SSRF socket rejection telemetry (FND-016/PG-013/RR-022).

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: `FEAT-009`, `FEAT-010`, `FEAT-012`, `FEAT-013`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0062`, `TP-IMP-0065`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0062`, `TP-IMP-0065` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-009`, `FEAT-010`, `FEAT-012`, `FEAT-013` |
| Domains (`DOM-*`) | `DOM-02` |
| Business requirements (`BR-*`) | `BR-009-01`, `BR-009-02`, `BR-010-01`, `BR-010-02`, `BR-012-01`, `BR-012-02`, `BR-013-01`, `BR-013-02` |
| Business rules (`BRULE-*`) | `BRULE-001`, `BRULE-003`, `BRULE-004`, `BRULE-005`, `BRULE-012`, `BRULE-013`, `BRULE-017`, `BRULE-024`, `BRULE-026`, `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-044`, `BRULE-046`, `BRULE-050`, `BRULE-054` |
| Acceptance criteria (`AC-*`) | `AC-009-01`, `AC-009-02`, `AC-009-03`, `AC-010-01`, `AC-010-02`, `AC-010-03`, `AC-012-01`, `AC-012-02`, `AC-012-03`, `AC-013-01`, `AC-013-02`, `AC-013-03` |
| Lifecycles (`LC-*`) | `LC-01`, `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-004`, `ARCH-008`, `ARCH-009`, `ARCH-014`, `ARCH-015`, `ARCH-017` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | `INN-09` |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `ssrf_blocked_destination`, `upstream_provider_error` |
| Assurance obligations | `FND-013`, `FND-016`, `DEF-048`, `PG-013`, `RR-022` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [02-SPEC-DOM-01-TO-03-GATEWAY-PROVIDERS-AND-MODEL-INTELLIGENCE.md](../../../teep/04-specifications/02-SPEC-DOM-01-TO-03-GATEWAY-PROVIDERS-AND-MODEL-INTELLIGENCE.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W1` depends on wave(s) `W0` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `extensions/official/` |
| 2 | `internal/security/broker/` |
| 3 | `internal/security/egress/` |
| 4 | `internal/security/oauth/` |
| 5 | `internal/provider/catalog/` |
| 6 | `internal/admin/http/connection_handlers.go` |
| 7 | `openapi/admin-v1.yaml` |
| 8 | `web/console/src/pages/providers/` |
| 9 | `web/console/src/i18n/` |
| 10 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/providers/` (connection setup + probe) |
| TDS Layer 4 patterns | `Stepper` (blind two-phase probe), `Banner`, `StatusLabel`, `PermissionBoundary` |
| TDS Layer 3 primitives | `TextInput`, `Select`, `MultiSelect`, `CodeBlock`, `Dialog` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `providers.*`; probe `failure_code` values only via `tErrorCode` (never raw upstream payloads); enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | `PG-013` (probe-failure banner + `StatusLabel` + doctor hint) owned here |

- Two-phase probing is a `Stepper`: phase 1 validates reachability/structure with zero secret echo; phase 2 binds credentials through the write-only secret path (BlindBroker; no readback field ever renders a stored secret).
- `HTTP 200 {valid: false}` probe results render the localized danger `Banner` + `Probe failed` `StatusLabel` + doctor remediation hint (`PG-013`) — a silent success state is a defect.
- Adapter capability/limit differences (multimodal, SigV4, `:cloud` variants) display via `tEnum` capability labels; unsupported combinations disable submit with a localized explanation, never a silent downgrade.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (6):** `connection_secret_bindings`, `oauth_authorization_sessions`, `oauth_token_leases`, `oauth_token_states`, `provider_adapters`, `provider_connections`.

**Domain-scoped tables consumed (6):** `connection_secret_bindings`, `oauth_authorization_sessions`, `oauth_token_leases`, `oauth_token_states`, `provider_adapters`, `provider_connections`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-01`, `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `ssrf_blocked_destination`, `upstream_provider_error` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Egress SSRF guard: outbound connections use injected SSRF-guarded clients only; blocked destinations fail closed.
- Failure modes are surfaced only through the canonical errors owned in §4 (`ssrf_blocked_destination`, `upstream_provider_error`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 12 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/provider/catalog/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/security/broker/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/security/egress/...` (plus 2 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0074`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-013` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `FND-016` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-048` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-013` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-022` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0060`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `12`, CTV `0`, errors `2`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

