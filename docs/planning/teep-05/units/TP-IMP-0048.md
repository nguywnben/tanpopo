---
unit_id: "TP-IMP-0048"
wave: "W0"
title: "Wave W0 Entry Gate, Governance Amendment A, Additive Proto/Schema Promotion, DAG Tier Registration, Staged CI Gates & Supply-Chain Patch (RR-T04-SC-01..03)"
status: PLANNED_UNSTARTED
owner_role: "Platform & Release"
secondary_roles:
  - "Software Engineer"
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0046"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-08"
  - "ADR-CAND-11"
  - "ADR-CAND-15"
strategic_decision_ids: []
arch_ids:
  - "ARCH-012"
  - "ARCH-018"
nfr_ids:
  - "NFR-016"
  - "NFR-018"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "RR-T04-SC-01"
  - "RR-T04-SC-02"
  - "RR-T04-SC-03"
  - "FND-006"
  - "FND-011"
  - "COND-PO-05"
target_paths:
  - "AGENTS.md"
  - "GEMINI.md"
  - "web/console/AGENTS.md"
  - "CONSTRAINTS.md"
  - "scripts/ci/check.go"
  - "scripts/ci/check_test.go"
  - ".github/workflows/ci.yml"
  - "proto/tanpopo/extension/v1/runtime.proto"
  - "schemas/"
  - "web/console/scripts/generate-api-policy.mjs"
  - "web/console/package.json"
  - "web/console/package-lock.json"
production_runtime_verified: false
---

# `TP-IMP-0048` — Wave W0 Entry Gate, Governance Amendment A, Additive Proto/Schema Promotion, DAG Tier Registration, Staged CI Gates & Supply-Chain Patch (RR-T04-SC-01..03)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Platform & Release` · **Wave:** `W0` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Executes the post-TEEP-05 Founder-unlocked Wave W0 entry gate while preserving the archived RC9 `TP-IMP-0047` record and the `DEC-102` TEEP-04 formal-acceptance evidence: Governance Amendment A scopes every Astryx rule to `web/console/src/ui/adapters/astryx/`; all net-new `internal/*` DAG packages (conversation, guardrail, notification, prompt, eval, and the remaining expansion packages) are registered in `scripts/ci/check.go` `packageTier()` so the DAG floor guard sees them; staged CI checks are activated (`--finops-no-float` active immediately, `--openapi-router-parity` active immediately with progressive per-wave OpenAPI promotion so OpenAPI == router stays 100% green on every commit, `--db-parity` deferred to `TP-IMP-0051`, `--tds-boundaries` deferred to `TP-IMP-0055`); additive `runtime.proto` v1.1 plus the five JSON Schemas are promoted without breaking the frozen v1 surface; `generate-api-policy.mjs` is fixed to require `X-CSRF-Token` strictly on AdminSessionCookie routes, exempting the eight Bearer-only SCIM/API-token routes so `npm run build` never crashes; the Stage 2 CI job transitions from the frozen-TEEP-04 diff lock while retaining the TEEP-04 contract tests; and the web-console devDependency supply-chain obligations `RR-T04-SC-01` and `RR-T04-SC-03` are patched, evaluating the `RR-T04-SC-02` `css-what` lockfile override (if the `@astryxdesign/cli@0.7.16` pin blocks it, `RR-T04-SC-02` stays open for permanent resolution in Wave W5B `TP-IMP-0109`) while `GO-2026-7038` stays disclosed. This unit owns no features: it is the program entry gate that makes every later unit buildable and checkable.

- Governance Amendment A: root `AGENTS.md`, `GEMINI.md`, and `web/console/AGENTS.md` scope Astryx component rules to the adapter layer only, so `W0..W5` production UI consumes the TDS facade from `TP-IMP-0055` and never imports Astryx directly. The six verbatim `AGENTS.md` governance markers required by the TEEP-04 validator and LF-only endings are preserved byte-for-byte.
- DAG tier registration: every net-new `internal/*` package that later waves will create is pre-registered in `packageTier()` at its correct tier, so the first commit that creates any of them passes `--dag` instead of tripping the floor guard mid-wave.
- Staged gate activation in the ratified order only: `--finops-no-float` and `--openapi-router-parity` now; `--db-parity` at `TP-IMP-0051` once the 129 expand-only tables exist; `--tds-boundaries` at `TP-IMP-0055` before the first W0 UI unit. No gate is activated before its implementing unit lands, so no commit between `TP-IMP-0048` and W5B is red by construction.
- Additive contract promotion: `runtime.proto` v1.1 additions and the schema set under `schemas/` are additive-only against the frozen v1 contracts; the frozen TEEP-04 validator corpus is never edited to accommodate them.
- CSRF policy fix: `web/console/scripts/generate-api-policy.mjs` requires `X-CSRF-Token` only where the route actually uses `AdminSessionCookie`; the eight Bearer-only SCIM/API-token routes are exempt, matching the runtime guard exactly (no guard is weakened).
- Supply-chain patch: `web/console/package.json` / `package-lock.json` remediate `RR-T04-SC-01` and `RR-T04-SC-03`; the `RR-T04-SC-02` override is evaluated against the Astryx CLI pin and either lands here or is explicitly carried open to `TP-IMP-0109` with the reason recorded — never silently dropped.

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); this unit is the wave entry gate anchored on the frozen RC9 baseline (`TP-IMP-0046` `DONE`; `TP-IMP-0047` archived history, never a dependency)
- **Secondary roles:** `Software Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0049`, `TP-IMP-0055`

**Non-goals and explicit exclusions:**

- No production feature implementation in TEEP-05: this specification plans the entry gate; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until live evidence is recorded at execution (§6). Planning this gate is not evidence, and patching a dependency version here does not by itself change any preserved status.
- No mutation of frozen artifacts: `docs/teep/01..04/`, the 47 RC9 units under `docs/planning/units/`, and the frozen v1 `runtime.proto` surface stay byte-identical; promotion is additive only.
- Downstream reservations: `TP-IMP-0049` and `TP-IMP-0055` must not start until this unit's exit criteria (§8) are met; the deferred gates `--db-parity` (`TP-IMP-0051`) and `--tds-boundaries` (`TP-IMP-0055`) must not be activated early.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-08`, `ADR-CAND-11`, `ADR-CAND-15` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-012`, `ARCH-018` |
| Non-functional requirements (`NFR-*`) | `NFR-016`, `NFR-018` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `RR-T04-SC-01`, `RR-T04-SC-02`, `RR-T04-SC-03`, `FND-006`, `FND-011`, `COND-PO-05` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Staged activation order and entry-gate shape: [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](../02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) and the CI/verification contract in [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's sole dependency `TP-IMP-0046` is the frozen RC9 `DONE` baseline unit; `TP-IMP-0047` (`READY_FOR_GATE_REL_07`) is archived history and is never a dependency (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `AGENTS.md` |
| 2 | `GEMINI.md` |
| 3 | `web/console/AGENTS.md` |
| 4 | `CONSTRAINTS.md` |
| 5 | `scripts/ci/check.go` |
| 6 | `scripts/ci/check_test.go` |
| 7 | `.github/workflows/ci.yml` |
| 8 | `proto/tanpopo/extension/v1/runtime.proto` |
| 9 | `schemas/` |
| 10 | `web/console/scripts/generate-api-policy.mjs` |
| 11 | `web/console/package.json` |
| 12 | `web/console/package-lock.json` |

- `AGENTS.md` / `GEMINI.md` / `web/console/AGENTS.md` edits are Governance Amendment A only: Astryx rules are scoped to `web/console/src/ui/adapters/astryx/`, the six verbatim governance markers are preserved, and endings stay LF-only (`check_teep04_consistency.py` CRLF scan covers `AGENTS.md`).
- `scripts/ci/check.go` gains the `packageTier()` registrations and the `--finops-no-float` / `--openapi-router-parity` activations with their tests in `scripts/ci/check_test.go`; `--db-parity` and `--tds-boundaries` are registered as staged (inactive) until their owning units activate them.
- `proto/tanpopo/extension/v1/runtime.proto` changes are additive v1.1 only (new fields/messages reserved, nothing removed or renumbered); new JSON Schemas land under `schemas/` without touching the frozen TEEP-04 v1 schema set.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; the console deliverables here are `generate-api-policy.mjs` and the dependency manifests only.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This entry gate introduces no canonical table and no migration; the dual-engine storage kernel that creates tables is `TP-IMP-0050`/`TP-IMP-0051`.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit.

**Canonical errors owned:** none. The CSRF policy correction must reproduce the runtime guard exactly: AdminSessionCookie routes without a valid `X-CSRF-Token` keep failing with the frozen `csrf_validation_failed` mapping owned elsewhere in the program; the eight Bearer-only routes were never cookie-guarded and gain no new failure mode here.

- Additive-only invariant: every `runtime.proto` and `schemas/` change is a pure addition against the frozen v1 surface; a diff that removes, renames, or renumbers any frozen field or schema fails this unit's review regardless of test status.
- Staged-gate invariant: `--finops-no-float` and `--openapi-router-parity` are active from this commit; `--db-parity` and `--tds-boundaries` flags may exist but must refuse to pass vacuously before their activation units — an inactive staged gate reports itself inactive, never green-by-absence.
- Marker invariant: all six `AGENTS.md` governance substrings pinned by `validate_teep04.py` survive Amendment A byte-for-byte, including the historical `TEEP-04 — SPECIFICATION REVIEW GATE` lineage line.
- `production_runtime_verified` stays `false` for every obligation and vector touched here until execution evidence exists in the implementation program; at TEEP-05 exit the count remains `0/61` CTV and `0/480` AC.

## 5. Security, Trust Boundary & Failure Modes

- The CSRF correction is a precision fix, not a relaxation: the exemption list is derived from the actual Bearer-only route set (the eight SCIM/API-token routes) and is enforced by a test that fails if any AdminSessionCookie route loses its `X-CSRF-Token` requirement or if any Bearer-only route gains a cookie requirement that would break its clients.
- Dependency patches land through the lockfile only (`npm ci --ignore-scripts` reproducibility preserved); no lifecycle script is enabled, no new registry source is introduced, and `GO-2026-7038` remains disclosed in `SECURITY.md` — activated gates never suppress a scanner finding to reach green.
- Governance edits fail closed: if Amendment A cannot preserve all six markers or LF-only endings, the commit does not land; the TEEP-04 validator and CRLF scan are part of this unit's own exit evidence (§6).
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; nothing in this gate wires or unwires a resolver, and unwired paths remain quarantined, never direct.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs or evidence artifacts.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `DEC-102` (TEEP-04 formal acceptance; archived `RR-T04-REV-01` preserved), `DEC-103` (TEEP-05 planning authorization), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (`TP-IMP-0108` lock record excepted only at its own execution).

## 6. Verification Matrix & Prove-It Test Plan

- Marker/LF proof: `PYTHONDONTWRITEBYTECODE=1 python3 docs/teep/04-specifications/validation/validate_teep04.py --check-summary-sync` in the PG16 CI-equivalent environment plus the `check_teep04_consistency.py` CRLF scan over `AGENTS.md` and `.github/workflows/ci.yml` — all six markers present, zero CR bytes.
- DAG proof: `CGO_ENABLED=0 go run ./scripts/ci/check.go --dag` green with the new `packageTier()` registrations, including a mutation case in `check_test.go` proving an unregistered new package fails the floor guard.
- Staged gates proof: `--finops-no-float` flags a planted float-money fixture and `--openapi-router-parity` flags a planted router/OpenAPI drift fixture; `--db-parity` and `--tds-boundaries` report staged-inactive (never silent green) before `TP-IMP-0051`/`TP-IMP-0055`.
- Contract proof: `buf lint` on the additive `runtime.proto` v1.1 plus frozen-v1 compatibility tests; the five new schemas validate against their fixtures while every frozen TEEP-04 schema stays byte-identical.
- CSRF policy proof: `npm run build` inside `web/console/` succeeds with the corrected generator (the original crash on the eight SCIM routes is reproduced first, then shown fixed), and the generated policy still requires `X-CSRF-Token` on every AdminSessionCookie route.
- Supply-chain proof: `npm ci --ignore-scripts` from the patched lockfile, `npm audit` output recorded for `RR-T04-SC-01`/`RR-T04-SC-03` (and the recorded disposition of `RR-T04-SC-02`), with `GO-2026-7038` still listed as disclosed — no finding suppressed.
- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vectors are owned by their implementing units in `W0..W5`; this gate re-executes the frozen contract suites live.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change, and `npm run typecheck && npm test && npm run build` inside `web/console/` for the generator and manifest changes.
- Negative cases (unregistered package, planted float, planted drift, missing marker, CRLF) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-T04-SC-01` | Implementing owner for this supply-chain obligation; preserved status unchanged until live remediation evidence (patched lockfile, clean reinstall, recorded audit) is produced at this unit |
| `RR-T04-SC-02` | Implementing owner for evaluation of this obligation; either the override lands here with evidence or the obligation stays open at preserved status for `TP-IMP-0109` with the pin conflict recorded |
| `RR-T04-SC-03` | Implementing owner for this supply-chain obligation; preserved status unchanged until live remediation evidence is produced at this unit |
| `FND-006` | Implementing owner for the entry-gate slice of this obligation (support/smoke prerequisites); preserved status unchanged until live evidence is recorded |
| `FND-011` | Implementing owner for the staged `--db-parity` prerequisite slice; preserved status unchanged until `TP-IMP-0051` activates the gate live |
| `COND-PO-05` | Implementing owner for the Wave W0 entry slice of this condition; preserved status unchanged until live evidence is recorded |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** frozen RC9 baseline satisfied (`TP-IMP-0046` `DONE`); `TEEP-05` execution unlocked by its Founder authorization (`DEC-103`); implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`, obligations `6` mapped in §7).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass; Amendment A preserves all six markers with LF-only endings, proven by the TEEP-04 validators at the PG16 environment.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution of this gate; obligations in §7 remain open at preserved status (with `RR-T04-SC-02` explicitly open if the pin blocks the override).

**Rollback:** Single-commit revert of the entry gate on `develop` re-locks Wave `W0` (no `TP-IMP-0049`/`TP-IMP-0055` start on a reverted gate) and restores the pre-Amendment governance text byte-for-byte; the dependency patches revert with the lockfile, returning `RR-T04-SC-01`/`03` to their pre-unit state. No production data migration is involved, so no reverse migration exists.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
