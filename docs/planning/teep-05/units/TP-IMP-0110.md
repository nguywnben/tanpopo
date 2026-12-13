---
unit_id: "TP-IMP-0110"
wave: "W5B"
title: "Wave W5B Milestone Exit Gate Verification: All 8 Native TDS Cutover Gates (0 Page Churn, 0 @astryxdesign, <=250 KB Gzip, 3-Browser WCAG 2.2 AA, 6-Viewport 15-Locale Zero-Overflow, Lighthouse/CWV & Founder Visual Sign-Off)"
status: PLANNED_UNSTARTED
owner_role: "QA & Debugger"
secondary_roles:
  - "Frontend Engineer"
size: "M"
review_tier: "MANDATORY_FOUNDER_GATE"
dependencies:
  - "TP-IMP-0109"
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
  - "NFR-015"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "HYP-W5B-TDS"
  - "RR-008"
  - "RR-011"
  - "RR-012"
  - "COND-PO-04"
target_paths:
  - "web/console/e2e/"
  - "web/console/scripts/check-bundle-size.mjs"
production_runtime_verified: false
---

# `TP-IMP-0110` — Wave W5B Milestone Exit Gate Verification: All 8 Native TDS Cutover Gates (0 Page Churn, 0 @astryxdesign, <=250 KB Gzip, 3-Browser WCAG 2.2 AA, 6-Viewport 15-Locale Zero-Overflow, Lighthouse/CWV & Founder Visual Sign-Off)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `QA & Debugger` · **Wave:** `W5B` · **Size:** `M` · **Review tier:** `MANDATORY_FOUNDER_GATE`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Verifies all 8 normative DOC-13 §5.2 Wave W5B cutover gates: 0 src/pages/** & declarative UI churn, 0 .tpkg UI regressions, 0 @astryxdesign references repo-wide, verified offline font licenses & 0 external requests, 0 axe-core WCAG 2.2 AA violations in Light+Dark across Chromium/Firefox/WebKit, 0 horizontal overflow across 320-1920px in all 15 locales, <=250 KB gzip initial JS + Lighthouse/CWV audit (RR-008), and explicit Founder visual snapshot sign-off prior to W6. This is a QA-owned exit/certification gate: it executes live evidence against the implementing units of its wave and never implements production behavior itself (see [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) §2).

- Cutover-gate proof (all 8 DOC-13 §5.2 gates, `HYP-W5B-TDS`): `0` `src/pages/**` and declarative-UI churn from the cutover, `0` `.tpkg` UI regressions, `0` `@astryxdesign` references repo-wide, verified offline font licenses with `0` external requests.
- Accessibility proof: `0` axe-core WCAG 2.2 AA violations in Light and Dark across Chromium, Firefox, and WebKit (`RR-008` Lighthouse/CWV audit included).
- Layout proof: `0` horizontal overflow across 320–1920px in all 15 locales on every migrated surface.
- Budget proof: initial JS `<= 250 KB` gzip on the native (Astryx-free) build via `web/console/scripts/check-bundle-size.mjs`.
- Founder proof: explicit Founder visual snapshot sign-off against the `TP-IMP-0108` lock record — without that artifact this gate cannot exit, regardless of automated results.

- **Wave context:** Wave `W5B` (First-Party Tanpopo Design System (TDS) Native Cutover & Astryx Removal (Post-Core Google Stitch Visual Lock)); wave exit gate is `TP-IMP-0110`. Features owned here: none (verification/gate unit)
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0111`, `TP-IMP-0112`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the gate; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until this gate runs live (§6). Planning this gate is not evidence.
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2). This unit owns no features, BRs, or ACs — it certifies the wave's.
- Downstream reservations: `TP-IMP-0111`, `TP-IMP-0112` must not start until this unit's exit criteria (§8) are met.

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
| Non-functional requirements (`NFR-*`) | `NFR-012`, `NFR-013`, `NFR-014`, `NFR-015` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `HYP-W5B-TDS`, `RR-008`, `RR-011`, `RR-012`, `COND-PO-04` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Verification strategy: [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) (this unit is one gate in its catalogue; the validator contract is §6 there).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0109`) are the only entry prerequisites; wave `W5B` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit. The gate harness is test-only: a red case is routed to the owning implementation unit, never fixed by editing production code inside this unit.

| # | Target path |
|---|---|
| 1 | `web/console/e2e/` |
| 2 | `web/console/scripts/check-bundle-size.mjs` |

- Evidence artifacts produced at execution (gate report, receipts, verdict tables) are recorded with the exact binary/commit SHAs under test; a verdict without SHAs is not evidence.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; console verification here measures the shipped artifacts of the implementing units (see §6).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; it reads production-shaped state only through the harness fixtures of the implementing units.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit. This gate exercises the wave's lifecycles end-to-end and records verdicts; transitions remain owned by their implementing units.

**Canonical errors owned:** none. Denials observed by the gate must match the frozen canonical-error catalog exactly; a mismatched code fails the gate against its owning unit.

- No engineer-side substitute for the Founder sign-off exists: screenshots, Lighthouse scores, or reviewer approval cannot close gate 8.
- Zero means zero at repo scope: one surviving `@astryxdesign` reference in shipped code fails the purge gate even if every screen renders correctly.
- The lock is consumed, never manufactured here: this unit verifies `visual_identity_locked` semantics from the `TP-IMP-0108` record; flipping any lock value in this unit is a gate failure.
- `production_runtime_verified` stays `false` for every vector and scenario here until this gate executes live evidence in the implementation program; at TEEP-05 exit the count remains `0/61` CTV and `0/480` AC.

## 5. Security, Trust Boundary & Failure Modes

- Gate independence is the trust boundary: the QA-owned gate executor is separated from the implementing units' authors, so a wave cannot self-certify. Findings route back to owners; the gate never patches production code to reach green.
- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics in any gate case.
- Admin-session routes exercised by the gate keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs or evidence artifacts.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Destructive drills (partition, kill, restore) run only against isolated harness instances/cells; no drill may touch a shared or production data plane.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `DEC-102` (TEEP-04 formal acceptance; archived `RR-T04-REV-01` preserved), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (`TP-IMP-0108` lock record excepted only at its own execution).

## 6. Verification Matrix & Prove-It Test Plan

- Eight-gate suite: `npm run typecheck && npm test && npm run check:i18n && npm run build && npm run sync:embed` inside `web/console/` on the native build, then `node web/console/scripts/check-bundle-size.mjs` within `<= 250 KB` gzip.
- Browser matrix: Playwright/axe-core E2E in `web/console/e2e/` on Chromium, Firefox, and WebKit, Light + Dark, six viewports (320/375/768/1024/1440/1920), 15 locales — `0` violations, `0` page-level horizontal overflow (`document.documentElement.scrollWidth <= clientWidth`).
- Purge proof: repo-wide reference sweep shows `0` `@astryxdesign` references (imports, tokens, docs claims) outside the historical record, and the offline font-license audit (`THIRD_PARTY_NOTICES`) matches the bundled `.woff2` set with `0` external runtime requests.
- Churn proof: diff of `src/pages/**` and declarative descriptors against the pre-cutover baseline is empty; `.tpkg` UI packages re-render byte-identical snapshots.
- Founder gate: the signed visual snapshot record from `TP-IMP-0108` is attached to the gate evidence; automated green without it is recorded as `BLOCKED_PENDING_FOUNDER`, never as pass.
- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vectors are owned by their implementing units in `W0..W5`; this gate re-executes them live.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Negative cases (denied, expired, drifted, over-budget) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `HYP-W5B-TDS` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-008` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-011` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-012` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `COND-PO-04` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate named here, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0109`); wave `W5B` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `MANDATORY_FOUNDER_GATE` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution of this gate; obligations in §7 remain open at preserved status.

**Rollback:** Single-commit revert of the verification harness withdraws the W5B exit verdict and re-locks Wave `W6`; the Founder lock record (`TP-IMP-0108`) and native cutover (`TP-IMP-0109`) remain, but certification may not start on a withdrawn verdict. Reverting the harness changes no shipped UI, so no visual rollback is needed.

**Review gate:** `MANDATORY_FOUNDER_GATE` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

**Founder gate:** exit additionally requires the explicit Founder visual sign-off recorded against the `TP-IMP-0108` lock record. Automated green without that artifact is `BLOCKED_PENDING_FOUNDER`, not pass.
