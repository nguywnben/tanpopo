---
unit_id: "TP-IMP-0112"
wave: "W6"
title: "Enterprise Security Hardening Certification: >=4h Continuous Multi-Target Fuzzing Soak (RR-004), Independent 5-Surface Grey-Box Pen-Test (RR-009), GOFIPS140 3-OS / Hardware HSM Verification (RR-005/017) & SBOM/SLSA/Vuln Audit"
status: PLANNED_UNSTARTED
owner_role: "QA & Debugger"
secondary_roles:
  - "Security Auditor"
  - "Platform & Release"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0110"
features: []
domains: []
br_ids: []
brule_ids: []
ac_ids: []
lifecycle_ids: []
adr_ids:
  - "ADR-CAND-04"
  - "ADR-CAND-11"
  - "ADR-CAND-12"
  - "ADR-CAND-16"
  - "ADR-CAND-27"
strategic_decision_ids: []
arch_ids:
  - "ARCH-009"
  - "ARCH-015"
nfr_ids:
  - "NFR-005"
  - "NFR-016"
  - "NFR-018"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "RR-003"
  - "RR-004"
  - "RR-005"
  - "RR-009"
  - "RR-017"
  - "COND-PO-04"
  - "FND-020"
target_paths:
  - "tests/security/"
  - "tests/fuzz/"
  - "docs/reviews/v1.0.0-security-certification.md"
production_runtime_verified: false
---

# `TP-IMP-0112` — Enterprise Security Hardening Certification: >=4h Continuous Multi-Target Fuzzing Soak (RR-004), Independent 5-Surface Grey-Box Pen-Test (RR-009), GOFIPS140 3-OS / Hardware HSM Verification (RR-005/017) & SBOM/SLSA/Vuln Audit

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `QA & Debugger` · **Wave:** `W6` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Executes >=4h continuous fuzzing soak across Wasm ABI, JCS, SSE, MCP, A2A, and FinOps Uint128Pico parsers (RR-004, NFR-016), independent 5-surface grey-box penetration test across Admin/Data Plane/MCP/A2A/Extensions with 0 open Critical/High findings (RR-009, COND-PO-04), native Linux/macOS/Windows runtime + GOFIPS140=v1.0.0 & PKCS#11/TPM2 boundary verification (RR-005, RR-017), and offline SLSA/SBOM/govulncheck/trivy audit including GO-2026-7038 disposition (RR-003, NFR-018). This is a QA-owned exit/certification gate: it executes live evidence against the implementing units of its wave and never implements production behavior itself (see [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) §2).

- Fuzz certification: `>= 4h` continuous multi-target fuzzing soak across Wasm ABI, JCS, SSE, MCP, A2A, and FinOps `Uint128Pico` parsers (`RR-004`, `NFR-016`), with corpus and crash triage recorded.
- Pen-test certification: independent 5-surface grey-box penetration test (Admin, Data Plane, MCP, A2A, Extensions) with `0` open Critical/High findings at certification (`RR-009`, `COND-PO-04`).
- Crypto/platform certification: native Linux/macOS/Windows runtime plus `GOFIPS140=v1.0.0` and PKCS#11/TPM2 HSM boundary verification (`RR-005`, `RR-017`).
- Supply-chain certification: offline SLSA/SBOM/govulncheck/trivy audit including the `GO-2026-7038` disposition (`RR-003`, `NFR-018`).

- **Wave context:** Wave `W6` (End-to-End Enterprise Certification, >=4h Fuzz Soak, 3-OS/3-Browser Matrix & Pentest Readiness); wave exit gate is `TP-IMP-0114`. Features owned here: none (verification/gate unit)
- **Secondary roles:** `Security Auditor`, `Platform & Release`
- **Downstream units unlocked by this unit:** `TP-IMP-0113`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the gate; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until this gate runs live (§6). Planning this gate is not evidence.
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2). This unit owns no features, BRs, or ACs — it certifies the wave's.
- Downstream reservations: `TP-IMP-0113` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | — (none owned by this unit) |
| Domains (`DOM-*`) | — (none owned by this unit) |
| Business requirements (`BR-*`) | — (none owned by this unit) |
| Business rules (`BRULE-*`) | — (none owned by this unit) |
| Acceptance criteria (`AC-*`) | — (none owned by this unit) |
| Lifecycles (`LC-*`) | — (none owned by this unit) |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-04`, `ADR-CAND-11`, `ADR-CAND-12`, `ADR-CAND-16`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | — (none owned by this unit) |
| Architecture enablers (`ARCH-*`) | `ARCH-009`, `ARCH-015` |
| Non-functional requirements (`NFR-*`) | `NFR-005`, `NFR-016`, `NFR-018` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `RR-003`, `RR-004`, `RR-005`, `RR-009`, `RR-017`, `COND-PO-04`, `FND-020` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Verification strategy: [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) (this unit is one gate in its catalogue; the validator contract is §6 there).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0110`) are the only entry prerequisites; wave `W6` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit. The gate harness is test-only: a red case is routed to the owning implementation unit, never fixed by editing production code inside this unit.

| # | Target path |
|---|---|
| 1 | `tests/security/` |
| 2 | `tests/fuzz/` |
| 3 | `docs/reviews/v1.0.0-security-certification.md` |

- Evidence artifacts produced at execution (gate report, receipts, verdict tables) are recorded with the exact binary/commit SHAs under test; a verdict without SHAs is not evidence.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; console verification here measures the shipped artifacts of the implementing units (see §6).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit owns no canonical table; it reads production-shaped state only through the harness fixtures of the implementing units.

**Domain-scoped tables consumed:** none declared.

**Lifecycle state machines:** none owned by this unit. This gate exercises the wave's lifecycles end-to-end and records verdicts; transitions remain owned by their implementing units.

**Canonical errors owned:** none. Denials observed by the gate must match the frozen canonical-error catalog exactly; a mismatched code fails the gate against its owning unit.

- Soak means soak: shortened or parallel-sharded fuzz windows are recorded as unevidenced time; only continuous per-target hours count toward `RR-004`.
- Severity is not self-assigned: Critical/High adjudication involves the independent Security Auditor role; the implementing team cannot downgrade its own finding to pass.
- Offline audit integrity: SBOM/SLSA verification runs with no network egress, so a green result obtained by fetching live advisories is invalid evidence for `RR-003`.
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

- Fuzz soak: `CGO_ENABLED=0 go test ./tests/fuzz/ -count=1` fuzz targets run for a continuous `>= 4h` window per target class on recorded hardware; any un-triaged crash is a certification failure, and minimized reproducers attach to the owning unit.
- Pen-test readiness: `CGO_ENABLED=0 go test ./tests/security/ -count=1` hardening suite green, followed by the independent grey-box exercise; findings are severity-adjudicated with the Security Auditor, and `0` Critical/High may remain open at exit.
- Platform/HSM matrix: native 3-OS runtime checks plus `GOFIPS140=v1.0.0` module verification and PKCS#11/TPM2 boundary cases (present, absent, and failing HSM each fail closed).
- Supply-chain audit: offline SBOM/SLSA provenance verification, `govulncheck` and `trivy` sweeps with `GO-2026-7038` explicitly dispositioned (fixed, waived with ratified rationale, or blocking) — silence on the advisory fails the audit.
- Evidence artifact: `docs/reviews/v1.0.0-security-certification.md` records fuzz windows/corpora, pen-test scope and adjudication, HSM matrix results, and SBOM/SLSA digests.
- Owned acceptance criteria: 0 (`AC-*` in frontmatter). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vectors are owned by their implementing units in `W0..W5`; this gate re-executes them live.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Negative cases (denied, expired, drifted, over-budget) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-003` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-004` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-005` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-009` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `RR-017` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `COND-PO-04` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |
| `FND-020` | Certifying gate for this obligation; preserved status unchanged until live evidence is recorded at this gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate named here, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0110`); wave `W6` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `0`, AC `0`, CTV `0`, errors `0`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution of this gate; obligations in §7 remain open at preserved status.

**Rollback:** Single-commit revert of the fuzz/security harness withdraws the hardening verdict and blocks `TP-IMP-0113`; published fuzz corpora and audit artifacts remain as history, but they certify nothing about the reverted harness. Re-certification re-runs the soak and audits against the exact SHAs.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
