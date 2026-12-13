---
unit_id: "TP-IMP-0109"
wave: "W5B"
title: "First-Party Tanpopo Design System (TDS) Native Cutover (src/ui/adapters/tanpopo-native/**), Complete @astryxdesign/* Removal, RR-T04-SC-02 Closure & Governance Amendment B (Incl. pre_publish_check & check_test)"
status: PLANNED_UNSTARTED
owner_role: "Frontend Engineer"
secondary_roles:
  - "Platform & Release"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0108"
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
  - "NFR-015"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "RR-T04-SC-02"
target_paths:
  - "web/console/src/ui/adapters/tanpopo-native/"
  - "web/console/src/ui/tokens/"
  - "web/console/src/ui/theme/"
  - "web/console/src/ui/primitives/"
  - "web/console/src/i18n/"
  - "web/console/package.json"
  - "web/console/package-lock.json"
  - "AGENTS.md"
  - "GEMINI.md"
  - "web/console/AGENTS.md"
  - "CONSTRAINTS.md"
  - "scripts/ci/check.go"
  - "scripts/ci/check_test.go"
  - "scripts/release/pre_publish_check.go"
  - "scripts/release/pre_publish_check_test.go"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0109` — First-Party Tanpopo Design System (TDS) Native Cutover (src/ui/adapters/tanpopo-native/**), Complete @astryxdesign/* Removal, RR-T04-SC-02 Closure & Governance Amendment B (Incl. pre_publish_check & check_test)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Frontend Engineer` · **Wave:** `W5B` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Executes the first-party TDS native cutover and complete `@astryxdesign/*` removal (`ADR-CAND-15`, DOC-13 §§4–5): atomically swaps `src/ui/adapters/astryx/**` for native Accessible-headless-ARIA + CSS `@layer` implementations in `src/ui/adapters/tanpopo-native/**` behind the unchanged Layer-3 primitive contracts, with `0` workspace-page (`src/pages/**`) or `tanpopo.ui.v1` declarative-UI rewrites. Removes `@astryxdesign/core`, `@astryxdesign/theme-neutral`, `@astryxdesign/cli`, and `web/console/src/astryx-themes.ts` — permanently purging the `RR-T04-SC-02` (`css-what`) advisory chain — and lands Governance Amendment B in the same atomic commit: Astryx blocks retired in `AGENTS.md`/`GEMINI.md`/`web/console/AGENTS.md`/`CONSTRAINTS.md`, `scripts/ci/check.go` + `check_test.go` updated, and `GATE-REL-05` in `scripts/release/pre_publish_check.go` (+ tests) repointed from `astryx-themes.ts` to the native TDS contract. Precondition is the `TP-IMP-0108` Founder lock; certification of the 8 cutover gates is owned by `TP-IMP-0110`.

- **Wave context:** Wave `W5B` (First-Party Tanpopo Design System (TDS) Native Cutover & Astryx Removal (Post-Core Google Stitch Visual Lock)); wave exit gate is `TP-IMP-0110`. Features owned here: none (infrastructure/gate unit)
- **Secondary roles:** `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0110`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0110` must not start until this unit's exit criteria (§8) are met.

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
| Non-functional requirements (`NFR-*`) | `NFR-012`, `NFR-013`, `NFR-015` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `RR-T04-SC-02` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- TDS specification [13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md](../../../teep/04-specifications/13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md) §§4–5 (quarantine, Amendment B, 8 cutover gates) and §2.2 (post-cutover `@layer` order).
- ADR [ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md](../../../teep/03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md) (Option D cutover consequences) and architecture contract [11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md](../../../teep/03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) §3.1.
- Frozen v1 schema (must remain byte-identical) `docs/teep/04-specifications/contracts/schemas/tds-semantic-tokens-v1.schema.json`; locked v2 schema from `TP-IMP-0108` `schemas/tds-semantic-tokens-v2-locked.schema.json`.
- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0108`) are the only entry prerequisites; wave `W5B` depends on wave(s) ['W5'] per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `web/console/src/ui/adapters/tanpopo-native/` |
| 2 | `web/console/src/ui/tokens/` |
| 3 | `web/console/src/ui/theme/` |
| 4 | `web/console/src/ui/primitives/` |
| 5 | `web/console/src/i18n/` |
| 6 | `web/console/package.json` |
| 7 | `web/console/package-lock.json` |
| 8 | `AGENTS.md` |
| 9 | `GEMINI.md` |
| 10 | `web/console/AGENTS.md` |
| 11 | `CONSTRAINTS.md` |
| 12 | `scripts/ci/check.go` |
| 13 | `scripts/ci/check_test.go` |
| 14 | `scripts/release/pre_publish_check.go` |
| 15 | `scripts/release/pre_publish_check_test.go` |
| 16 | `internal/webui/dist/` |

| Surface | Owned paths in this unit | Responsibility |
|---|---|---|
| Native backing | `web/console/src/ui/adapters/tanpopo-native/` | First-party implementations of the 25 Layer-3 primitive contracts (headless ARIA widgets + `--tp-*` CSS `@layer` sheets) consuming the `TP-IMP-0108` locked tokens; replaces `adapters/astryx/` behind the same barrel. |
| Tokens/theme/primitives | `web/console/src/ui/tokens/`, `web/console/src/ui/theme/`, `web/console/src/ui/primitives/` | Rewire the active-adapter injection to `tanpopo-native`; post-cutover cascade `@layer reset, tds-tokens, tds-base, tds-primitives, tds-patterns;` (Astryx layers deleted). Layer-4 `patterns/` needs no edits by design. |
| Dependency purge | `web/console/package.json`, `web/console/package-lock.json` | Remove `@astryxdesign/core`, `@astryxdesign/theme-neutral`, `@astryxdesign/cli` (+ transitive `css-what` chain, `RR-T04-SC-02`); `npm ci --ignore-scripts` clean-room install green. |
| Governance Amendment B | `AGENTS.md`, `GEMINI.md`, `web/console/AGENTS.md`, `CONSTRAINTS.md` | Retire the validated `<!-- ASTRYX:START -->` blocks and Astryx-Neutral prescriptions; record TDS-native baseline + `0`-CDN/`<= 250 KB`/WCAG rules. All 6 verbatim `validate_teep04.py` markers (incl. `TEEP-04 — SPECIFICATION REVIEW GATE` lineage substring) and LF-only endings preserved. |
| CI/release wiring | `scripts/ci/check.go`, `scripts/ci/check_test.go`, `scripts/release/pre_publish_check.go`, `scripts/release/pre_publish_check_test.go` | `--ui-layout`/`--tds-boundaries` expectations updated to the native adapter (zero `@astryxdesign`); `GATE-REL-05` no longer requires `astryx-themes.ts` (deleted in this commit) and instead asserts the native TDS contract. Same-commit coupling is mandatory (reconciliation R-11). |
| Localization + embed | `web/console/src/i18n/`, `internal/webui/dist/` | Locale catalogs semantically unchanged (parity re-proven); `npm run build && npm run sync:embed` ships the Astryx-free `go:embed` bundle. |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. After this unit no transitional adapter remains: `@astryxdesign/*` imports are `0` repo-wide in `web/console/`.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; see domain-scoped consumption below.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** none. This unit consumes canonical errors owned by other units and renders them exclusively through `tErrorCode(...)` (see §3); it introduces no new error code.

- Zero-churn swap: `git diff` for `web/console/src/pages/**` and `web/console/src/ui/declarative/**` in the cutover commit is empty (structural/prop rewrites = gate failure, DOC-13 gate 1); 100% of `tanpopo.ui.v1` descriptors render identically against native primitives with `0` schema changes (gate 2).
- Complete purge: `grep -rn "@astryxdesign" web/console/` returns `0` matches across `package.json`, `package-lock.json`, `src/`, `dist/` (gate 3) — including deletion of `web/console/src/astryx-themes.ts`.
- Atomic governance coupling: `pre_publish_check.go` (`GATE-REL-05`), `pre_publish_check_test.go`, `check_test.go`, and `check.go` expectations land in the same commit as the theme-file deletion; no intermediate commit may reference the deleted file (R-11).
- Accessibility/bundle floors carry over unchanged: dual-mode contrast from the locked contract, `0` axe violations, six-viewport zero overflow, `<= 250 KB` gzip initial JS (projected `~115–145 KB` post-purge is a hypothesis to measure, not a claim), `0` external requests.
- Marker preservation: Amendment B edits `AGENTS.md` without dropping any of the 6 `validate_teep04.py`-pinned substrings and keeps LF endings (Stage 5 governance sync re-verifies).
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Supply-chain closure: removing the Astryx CLI/core/theme packages deletes the `css-what` transitive chain (`RR-T04-SC-02`) from the lockfile; the cutover commit must show the lockfile shrink, not just manifest edits.
- No new runtime surface: native adapters are first-party code under the same CSP/`--tds-boundaries` regime; `check.go --ui-layout` rules for beige/ochre hexes, `overflow-x` hacks, and external URLs stay enforced (repointed, never removed).

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- cutover failures surface through the owning checks (`check.go`, `pre_publish_check.go` `GATE-REL-05`, bundle gate) with exact diagnostics; a red structural diff or any surviving `@astryxdesign` reference blocks the commit — there is no partial-purge state.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (this unit's own lock record excepted only at execution of `TP-IMP-0108`).

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Purge proofs: `grep -rn "@astryxdesign" web/console/` empty; `@fontsource/figtree` still absent; `npm ci --ignore-scripts` from clean `node_modules` green.
- Zero-churn proof: cutover-commit diff empty for `web/console/src/pages/**` + `web/console/src/ui/declarative/**`; declarative descriptor render tests (`TP-IMP-0087` suite) green against native primitives.
- Full console + CI matrix: `npm run typecheck && npm test && npm run check:i18n && npm run build && npm run sync:embed` in `web/console/`; `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`; `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`; `0` axe violations; six-viewport sweep; bundle-size gate output recorded (full 8-gate certification incl. Founder visual sign-off is `TP-IMP-0110`).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0110`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-T04-SC-02` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0108`); wave `W5B` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop` restores `adapters/astryx/**`, `astryx-themes.ts`, the three `@astryxdesign/*` dependencies, and the pre-Amendment-B governance/check wiring atomically (the coupling that makes the forward commit safe also makes revert safe). `RR-T04-SC-02` then reopens-pending and `TP-IMP-0108`'s lock record is amended to note the reversion; the frozen v1 schema is untouched either way.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
