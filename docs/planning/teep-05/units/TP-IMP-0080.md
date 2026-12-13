---
unit_id: "TP-IMP-0080"
wave: "W2"
title: "Audit Evidence, EU AI Act & Immediate-Fence Offboarding (DOM-11 Part 2): Tamper-Evident ORG+SYSTEM Audit Explorer & WORM Seals (PG-010), EU AI Act Provenance, Signed Compliance Bundles & Tenant Crypto-Shredding (FND-007)"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0079"
features:
  - "FEAT-070"
  - "FEAT-071"
  - "FEAT-072"
  - "FEAT-074"
domains:
  - "DOM-11"
br_ids:
  - "BR-070-01"
  - "BR-070-02"
  - "BR-070-03"
  - "BR-071-01"
  - "BR-071-02"
  - "BR-071-03"
  - "BR-072-01"
  - "BR-072-02"
  - "BR-072-03"
  - "BR-074-01"
  - "BR-074-02"
  - "BR-074-03"
brule_ids:
  - "BRULE-025"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-033"
  - "BRULE-034"
  - "BRULE-035"
  - "BRULE-048"
  - "BRULE-049"
  - "BRULE-053"
  - "BRULE-054"
  - "BRULE-055"
  - "BRULE-060"
ac_ids:
  - "AC-070-01"
  - "AC-070-02"
  - "AC-070-03"
  - "AC-071-01"
  - "AC-071-02"
  - "AC-071-03"
  - "AC-072-01"
  - "AC-072-02"
  - "AC-072-03"
  - "AC-074-01"
  - "AC-074-02"
  - "AC-074-03"
  - "AC-074-04"
lifecycle_ids:
  - "LC-03"
  - "LC-10"
  - "LC-12"
adr_ids:
  - "ADR-CAND-12"
  - "ADR-CAND-24"
  - "ADR-CAND-27"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-010"
  - "ARCH-011"
nfr_ids:
  - "NFR-007"
inn_ids: []
direct_sql_tables:
  - "audit_chain_heads"
  - "audit_events"
  - "audit_partition_seals"
  - "organizations"
  - "projects"
  - "tombstone_witness_entries"
migration_steps: []
ctv_ids: []
error_codes:
  - "tenant_crypto_shredded_tombstoned"
obligations:
  - "FND-007"
  - "DEF-041"
  - "PG-010"
target_paths:
  - "internal/security/audit/"
  - "internal/ops/compliance/"
  - "internal/admin/http/audit_handlers.go"
  - "internal/admin/http/offboarding_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/security/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0080` — Audit Evidence, EU AI Act & Immediate-Fence Offboarding (DOM-11 Part 2): Tamper-Evident ORG+SYSTEM Audit Explorer & WORM Seals (PG-010), EU AI Act Provenance, Signed Compliance Bundles & Tenant Crypto-Shredding (FND-007)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W2` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-070, FEAT-071, FEAT-072, FEAT-074 (LC-10, ADR-CAND-12/24/27): ORG + SYSTEM audit chain explorer with partition seals & external WORM witness (PG-010), EU AI Act provenance headers & high-risk logging profile, signed compliance evidence bundle exporter (EU AI Act, ISO 42001, SOC 2, HIPAA), and immediate DELETING_FENCED tenant offboarding eliminating org_1 FK deadlock & crypto-shred partial-state window with verifiable erasure certificates (FND-007/DEF-041).

- **Wave context:** Wave `W2` (Pre-Egress Guardrails, Staged Files/Batch, Realtime/Media, HPKE Debugging & 5D Scoped WORM); wave exit gate is `TP-IMP-0084`. Features owned here: `FEAT-070`, `FEAT-071`, `FEAT-072`, `FEAT-074`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0084`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0084` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-070`, `FEAT-071`, `FEAT-072`, `FEAT-074` |
| Domains (`DOM-*`) | `DOM-11` |
| Business requirements (`BR-*`) | `BR-070-01`, `BR-070-02`, `BR-070-03`, `BR-071-01`, `BR-071-02`, `BR-071-03`, `BR-072-01`, `BR-072-02`, `BR-072-03`, `BR-074-01`, `BR-074-02`, `BR-074-03` |
| Business rules (`BRULE-*`) | `BRULE-025`, `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-033`, `BRULE-034`, `BRULE-035`, `BRULE-048`, `BRULE-049`, `BRULE-053`, `BRULE-054`, `BRULE-055`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-070-01`, `AC-070-02`, `AC-070-03`, `AC-071-01`, `AC-071-02`, `AC-071-03`, `AC-072-01`, `AC-072-02`, `AC-072-03`, `AC-074-01`, `AC-074-02`, `AC-074-03`, `AC-074-04` |
| Lifecycles (`LC-*`) | `LC-03`, `LC-10`, `LC-12` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-12`, `ADR-CAND-24`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-010`, `ARCH-011` |
| Non-functional requirements (`NFR-*`) | `NFR-007` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `tenant_crypto_shredded_tombstoned` |
| Assurance obligations | `FND-007`, `DEF-041`, `PG-010` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md](../../../teep/04-specifications/04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W2` depends on wave(s) `W1` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/security/audit/` |
| 2 | `internal/ops/compliance/` |
| 3 | `internal/admin/http/audit_handlers.go` |
| 4 | `internal/admin/http/offboarding_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `web/console/src/pages/security/` |
| 7 | `web/console/src/i18n/` |
| 8 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/security/` (audit + compliance + offboarding) |
| TDS Layer 4 patterns | `SegmentedControl` (ORG vs SYSTEM), `StackedResponsiveTable`, `AlertDialog`, `PermissionBoundary` |
| TDS Layer 3 primitives | `Button` (bundle export), `StatusLabel`, `MetadataList`, `CodeBlock`, `Dialog` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `security.audit.*`, `security.compliance.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | `PG-010` (ORG/SYSTEM chain switcher) owned here |

- Chain toggle (`Organization Chain` vs `Instance SYSTEM Chain`) is visible only to `OPERATOR`/`SECURITY_REVIEWER` sessions and switches partition seals/witness metadata without mixing chains (`PG-010`).
- Compliance bundle export lists frameworks (EU AI Act, ISO 42001, SOC 2, HIPAA) with signer metadata; tenant offboarding/shred flows are slug-confirmed `AlertDialog`s showing fencing/erasure-certificate states (`tenant_crypto_shredded_tombstoned` terminal label).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (6):** `audit_chain_heads`, `audit_events`, `audit_partition_seals`, `organizations`, `projects`, `tombstone_witness_entries`.

**Domain-scoped tables consumed (8):** `admin_change_requests`, `approval_requests`, `audit_chain_heads`, `audit_events`, `audit_partition_seals`, `policies`, `vault_pending_shred_cleanups`, `vault_shred_requests`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-03`, `LC-10`, `LC-12` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `tenant_crypto_shredded_tombstoned` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- WORM/legal-hold: retention locks are append-only; single-actor release is forbidden.
- Failure modes are surfaced only through the canonical errors owned in §4 (`tenant_crypto_shredded_tombstoned`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 13 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/ops/compliance/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/security/audit/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/webui/dist/...`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0084`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-007` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `DEF-041` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-010` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0079`); wave `W2` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `13`, CTV `0`, errors `1`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

