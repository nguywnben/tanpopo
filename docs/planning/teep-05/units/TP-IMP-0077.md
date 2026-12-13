---
unit_id: "TP-IMP-0077"
wave: "W2"
title: "Pre-Egress AI Security & Guardrail Pipeline (DOM-09 Part 2 + FEAT-136): Parallel Guardrail Hooks, Rune-Safe Streaming PII/Secret/GlassWorm Scanner, External Neural Connectors, Tool-Injection Shield & Reversible PII Tokenization"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0074"
features:
  - "FEAT-054"
  - "FEAT-055"
  - "FEAT-056"
  - "FEAT-057"
  - "FEAT-136"
domains:
  - "DOM-09"
  - "DOM-23"
br_ids:
  - "BR-054-01"
  - "BR-054-02"
  - "BR-054-03"
  - "BR-055-01"
  - "BR-055-02"
  - "BR-055-03"
  - "BR-056-01"
  - "BR-056-02"
  - "BR-056-03"
  - "BR-057-01"
  - "BR-057-02"
  - "BR-057-03"
  - "BR-136-01"
  - "BR-136-02"
  - "BR-136-03"
brule_ids:
  - "BRULE-004"
  - "BRULE-013"
  - "BRULE-018"
  - "BRULE-025"
  - "BRULE-026"
  - "BRULE-027"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-034"
  - "BRULE-035"
  - "BRULE-036"
  - "BRULE-038"
  - "BRULE-044"
  - "BRULE-046"
ac_ids:
  - "AC-054-01"
  - "AC-054-02"
  - "AC-054-03"
  - "AC-054-04"
  - "AC-055-01"
  - "AC-055-02"
  - "AC-055-03"
  - "AC-056-01"
  - "AC-056-02"
  - "AC-056-03"
  - "AC-057-01"
  - "AC-057-02"
  - "AC-057-03"
  - "AC-136-01"
  - "AC-136-02"
  - "AC-136-03"
lifecycle_ids:
  - "LC-03"
  - "LC-18"
adr_ids:
  - "ADR-CAND-25"
strategic_decision_ids:
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-008"
  - "ARCH-009"
  - "ARCH-014"
  - "ARCH-017"
nfr_ids: []
inn_ids: []
direct_sql_tables:
  - "data_classification_policies"
  - "policies"
migration_steps: []
ctv_ids: []
error_codes:
  - "dlp_pre_egress_blocked"
obligations:
  - "FND-004"
target_paths:
  - "internal/guardrail/"
  - "internal/policy/engine/"
  - "internal/ingress/http/"
  - "internal/admin/http/guardrail_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/security/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0077` — Pre-Egress AI Security & Guardrail Pipeline (DOM-09 Part 2 + FEAT-136): Parallel Guardrail Hooks, Rune-Safe Streaming PII/Secret/GlassWorm Scanner, External Neural Connectors, Tool-Injection Shield & Reversible PII Tokenization

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W2` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-054..057 & FEAT-136 (BRULE-026/027, ADR-CAND-25): wires multi-stage parallel GuardrailHooks into ingress (FND-004), UTF-8 rune-safe streaming holdback PII/secret/GlassWorm (U+E0000..U+E007F) scanner with 0 outbound bytes on block, external/sidecar neural guardrail connectors (ONNX GLiNER, NeMo, Bedrock, Azure, ModelArmor, Lakera), indirect tool-output injection & remote-MCP bypass firewall, and ephemeral in-memory reversible PII tokenization/rehydration.

- **Wave context:** Wave `W2` (Pre-Egress Guardrails, Staged Files/Batch, Realtime/Media, HPKE Debugging & 5D Scoped WORM); wave exit gate is `TP-IMP-0084`. Features owned here: `FEAT-054`, `FEAT-055`, `FEAT-056`, `FEAT-057`, `FEAT-136`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0078`, `TP-IMP-0081`, `TP-IMP-0082`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0078`, `TP-IMP-0081`, `TP-IMP-0082` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-054`, `FEAT-055`, `FEAT-056`, `FEAT-057`, `FEAT-136` |
| Domains (`DOM-*`) | `DOM-09`, `DOM-23` |
| Business requirements (`BR-*`) | `BR-054-01`, `BR-054-02`, `BR-054-03`, `BR-055-01`, `BR-055-02`, `BR-055-03`, `BR-056-01`, `BR-056-02`, `BR-056-03`, `BR-057-01`, `BR-057-02`, `BR-057-03`, `BR-136-01`, `BR-136-02`, `BR-136-03` |
| Business rules (`BRULE-*`) | `BRULE-004`, `BRULE-013`, `BRULE-018`, `BRULE-025`, `BRULE-026`, `BRULE-027`, `BRULE-029`, `BRULE-030`, `BRULE-034`, `BRULE-035`, `BRULE-036`, `BRULE-038`, `BRULE-044`, `BRULE-046` |
| Acceptance criteria (`AC-*`) | `AC-054-01`, `AC-054-02`, `AC-054-03`, `AC-054-04`, `AC-055-01`, `AC-055-02`, `AC-055-03`, `AC-056-01`, `AC-056-02`, `AC-056-03`, `AC-057-01`, `AC-057-02`, `AC-057-03`, `AC-136-01`, `AC-136-02`, `AC-136-03` |
| Lifecycles (`LC-*`) | `LC-03`, `LC-18` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-25` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-008`, `ARCH-009`, `ARCH-014`, `ARCH-017` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `dlp_pre_egress_blocked` |
| Assurance obligations | `FND-004` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md](../../../teep/04-specifications/04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md).
- Domain specification [07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md](../../../teep/04-specifications/07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W2` depends on wave(s) `W1` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/guardrail/` |
| 2 | `internal/policy/engine/` |
| 3 | `internal/ingress/http/` |
| 4 | `internal/admin/http/guardrail_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `web/console/src/pages/security/` |
| 7 | `web/console/src/i18n/` |
| 8 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/security/` (guardrails) |
| TDS Layer 4 patterns | `Banner`, `StatusLabel`, `PermissionBoundary`, `StackedResponsiveTable` |
| TDS Layer 3 primitives | `Switch`, `Select`, `MultiSelect`, `TextInput`, `CodeBlock` (policy snippets) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `security.guardrails.*`; DLP/guardrail error codes via `tErrorCode`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned |

- Guardrail hook/policy editors render pipeline stages with per-stage enablement; blocked-request evidence shows redacted metadata only (0 outbound bytes on block is backend truth the UI must not contradict with payload echoes).
- GlassWorm/invisible-run detections render escaped visible `[U+XXXX]` tokens in evidence views — evidence text is never injected as raw HTML.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (2):** `data_classification_policies`, `policies`.

**Domain-scoped tables consumed (13):** `data_classification_policies`, `emergency_kill_switches`, `hpke_debug_capsules`, `legal_hold_custodians`, `legal_hold_matters`, `org_encryption_keys`, `project_encryption_keys`, `regional_cells`, `secret_credentials`, `subject_privacy_salts`, `tombstone_witness_entries`, `vault_kek_registry`, `vault_key_generations`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-03`, `LC-18` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `dlp_pre_egress_blocked` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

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
- Failure modes are surfaced only through the canonical errors owned in §4 (`dlp_pre_egress_blocked`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 16 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/guardrail/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ingress/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/policy/engine/...` (plus 1 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0084`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-004` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0074`); wave `W2` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `5`, AC `16`, CTV `0`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

