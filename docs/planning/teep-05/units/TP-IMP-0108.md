---
unit_id: "TP-IMP-0108"
wave: "W5B"
title: "Wave W5B Entry Gate: Founder Google Stitch Visual Identity Lock ADR, tds-semantic-tokens-v2-locked.schema.json, Offline Font Licensing Audit & TDS Token Contract Lock"
status: PLANNED_UNSTARTED
owner_role: "Frontend Engineer"
secondary_roles:
  - "Product Architect"
size: "S"
review_tier: "MANDATORY_FOUNDER_GATE"
dependencies:
  - "TP-IMP-0107"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-15"
strategic_decision_ids: []
arch_ids:
  - "ARCH-018"
nfr_ids:
  - "NFR-012"
  - "NFR-013"
  - "NFR-014"
  - "NFR-018"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "HYP-W5B-TDS"
target_paths:
  - "docs/architecture/adr/"
  - "schemas/tds-semantic-tokens-v2-locked.schema.json"
  - "web/console/src/ui/tokens/tds-tokens.contract.json"
  - "web/console/assets/fonts/"
  - "THIRD_PARTY_NOTICES"
production_runtime_verified: false
---

# `TP-IMP-0108` — Wave W5B Entry Gate: Founder Google Stitch Visual Identity Lock ADR, tds-semantic-tokens-v2-locked.schema.json, Offline Font Licensing Audit & TDS Token Contract Lock

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Frontend Engineer` · **Wave:** `W5B` · **Size:** `S` · **Review tier:** `MANDATORY_FOUNDER_GATE`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Wave `W5B` entry gate (`MANDATORY_FOUNDER_GATE`): ingests the Founder-approved Google Stitch visual identity — palette roles, typography (offline `.woff2` covering Latin/Cyrillic/CJK/Thai/Vietnamese), spacing, radii, elevation, and component aesthetics — and locks the TDS token contract without touching the frozen v1 schema. Authors the additive `schemas/tds-semantic-tokens-v2-locked.schema.json` (validating `visual_identity_locked: true` plus non-null, contrast-verified Light/Dark role values) while the TEEP-04 v1 schema (`visual_identity_locked: const: false`) stays byte-identical; audits SIL OFL 1.1 / Apache-2.0 font licenses into `THIRD_PARTY_NOTICES`; and sets `web/console/src/ui/tokens/tds-tokens.contract.json` to the locked values only upon explicit written Founder visual approval recorded as an ADR in `docs/architecture/adr/` (`ADR-CAND-15`, `CONF-T03-02`, DOC-13 §5). Until that approval artifact exists this unit cannot exit — there is no engineer-side path to `visual_identity_locked: true`. `TP-IMP-0109` (native cutover) and the QA-owned `TP-IMP-0110` exit gate both depend on it.

- **Wave context:** Wave `W5B` (First-Party Tanpopo Design System (TDS) Native Cutover & Astryx Removal (Post-Core Google Stitch Visual Lock)); wave exit gate is `TP-IMP-0110`. Features owned here: none (infrastructure/gate unit)
- **Secondary roles:** `Product Architect`
- **Downstream units unlocked by this unit:** `TP-IMP-0109`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0109` must not start until this unit's exit criteria (§8) are met.
- No component implementation in this unit: native adapters are `TP-IMP-0109`; cutover certification is `TP-IMP-0110` (QA & Debugger, Stage 4 spec). This unit locks values and licenses only.
- No editing of the frozen v1 schema's `const: false`: lock semantics live exclusively in the additive v2 schema + locked contract instance.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-15` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-018` |
| Non-functional requirements (`NFR-*`) | `NFR-012`, `NFR-013`, `NFR-014`, `NFR-018` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `HYP-W5B-TDS` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- TDS specification [13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md](../../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §5 (unlocked dimensions, Stitch ingestion, 8 cutover gates) and §2 (v1 token-role contract).
- ADR [ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md](../../../teep/03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md) (transitional-bridge decision, deferred visual identity) and architecture contract [11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md](../../../teep/03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) §3.1.
- Frozen v1 schema `docs/teep/04-specifications/contracts/schemas/tds-semantic-tokens-v1.schema.json` (byte-identical constraint; the v2-locked schema is a new additive file under `schemas/`).
- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0107`) are the only entry prerequisites; wave `W5B` depends on wave(s) ['W5'] per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `docs/architecture/adr/` |
| 2 | `schemas/tds-semantic-tokens-v2-locked.schema.json` |
| 3 | `web/console/src/ui/tokens/tds-tokens.contract.json` |
| 4 | `web/console/assets/fonts/` |
| 5 | `THIRD_PARTY_NOTICES` |

| Artifact | Owned paths in this unit | Responsibility |
|---|---|---|
| Founder lock record | `docs/architecture/adr/` | ADR recording the Founder Google Stitch approval (date, approved mockup/token source, font selections, scope of lock) — the sole authority that permits `visual_identity_locked: true` in the v2 contract instance. |
| Locked schema | `schemas/tds-semantic-tokens-v2-locked.schema.json` | Additive v2 schema: same role groups/pairing rules as v1, but requires `visual_identity_locked: true` and non-null `locked_visual_value` entries with Light/Dark contrast evidence. |
| Locked token instance | `web/console/src/ui/tokens/tds-tokens.contract.json` | Founder-approved role values (surfaces, text, borders, actions, status, spacing, radii, fonts, z-index) validating against the v2 schema; every text pair `>= 4.5:1`, boundary/focus pairs `>= 3.0:1` in both modes. |
| Font assets + licenses | `web/console/assets/fonts/`, `THIRD_PARTY_NOTICES` | Self-hosted offline `.woff2` subsets (Latin/Cyrillic/CJK/Thai/Vietnamese coverage) with verified SIL OFL 1.1 / Apache-2.0 licences recorded; zero CDN/font-service URLs. |

**Console obligations:** this unit changes token values and font assets only — zero page, shell, pattern, or declarative-renderer edits. The build must stay green throughout (`npm run build` with the locked contract) and `internal/webui/dist/` is re-synced by `TP-IMP-0109`/`TP-IMP-0110` evidence runs; transitional Astryx quarantine remains in force until `TP-IMP-0109` deletes it. `visual_identity_locked` flips to `true` only inside the v2-locked contract instance upon the ADR-recorded Founder approval; every TEEP-05 planning artifact keeps recording `false` (planning-time epistemic state).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; see domain-scoped consumption below.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** none. This unit consumes canonical errors owned by other units and renders them exclusively through `tErrorCode(...)` (see §3); it introduces no new error code.

- Frozen-schema integrity: `docs/teep/04-specifications/contracts/schemas/tds-semantic-tokens-v1.schema.json` is byte-identical before/after (empty `git diff`); setting its `const: false` to `true` would fail frozen validation and is prohibited.
- Lock completeness: the v2 instance carries non-null values for every required role group (surface `>= 5`, text `>= 5`, border `>= 4`, action `>= 4`, status `>= 5`, spacing `>= 6`, radius `>= 5`, typography `>= 2`, z-index `>= 5` per DOC-13 §2.1) with explicit `contrast_pair_var` pairing.
- Contrast proof is dual-mode: every foreground/background pair meets `>= 4.5:1` (text) / `>= 3.0:1` (non-text boundaries, focus) in Light and Dark, including forced-colors fallback keywords (DOC-13 §2.2).
- Offline licence cleanliness: every shipped font file traces to a `THIRD_PARTY_NOTICES` entry with SIL OFL 1.1 or Apache-2.0 terms; `0` external font/CDN requests at runtime (`NFR-012`/`NFR-018`).
- No scope creep: zero diffs under `web/console/src/pages/**`, `web/console/src/ui/declarative/**`, or `web/console/src/ui/patterns/**` in this unit — the `0`-churn cutover claim starts here.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- The Founder gate is the control: token lock without the ADR-recorded approval is a boundary violation, reviewable as a blocking finding regardless of visual quality.
- Font supply chain: `.woff2` binaries enter only with verifiable licences and local serving (`go:embed` `/assets/*`); no remote font fetching, no licence-ambiguous assets.

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- schema-validation or licence-audit failures fail the gate closed (unit does not exit); there is no partial lock — either the full v2 contract validates with approval on record, or `visual_identity_locked` stays `false`.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (this unit's own lock record excepted only at execution of `TP-IMP-0108`).

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Schema proof: `tds-tokens.contract.json` validates against `schemas/tds-semantic-tokens-v2-locked.schema.json` (fail-closed check in the `TP-IMP-0055` boundary tooling/`check.go --tds-boundaries` token-contract segment); frozen v1 schema diff is empty.
- Licence audit: every file under `web/console/assets/fonts/` has a matching `THIRD_PARTY_NOTICES` entry (SIL OFL 1.1 / Apache-2.0) and `grep` finds `0` external font/CDN URLs in `web/console/src/` + build output.
- Contrast evidence: computed Light/Dark ratios for every `contrast_pair_var` pair recorded with the ADR (`>= 4.5:1` text, `>= 3.0:1` boundaries) — full 3-browser axe/visual certification is deferred to `TP-IMP-0110`.
- Build sanity: `npm run typecheck && npm test && npm run build` in `web/console/` stays green with the locked contract (visual regression sign-off itself is `TP-IMP-0110` gate 8).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0110`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `HYP-W5B-TDS` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0107`); wave `W5B` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.
**Founder-approval entry evidence:** the Google Stitch approval artifact (mockups + written sign-off) must be on record before implementation starts; absent it, this unit remains `PLANNED_UNSTARTED` and `TP-IMP-0109` stays blocked.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `MANDATORY_FOUNDER_GATE` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop` un-locks the contract (v2 schema + locked instance + fonts removed together, transitional unlocked contract restored); the ADR is amended, never rewritten, to record the reversion. The frozen v1 schema is untouched in both directions.

**Review gate:** `MANDATORY_FOUNDER_GATE` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
