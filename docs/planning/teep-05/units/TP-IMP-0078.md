---
unit_id: "TP-IMP-0078"
wave: "W2"
title: "Cryptographic Custody & Privacy Engineering (DOM-23 Core): RFC 9180 HPKE Failure Flight Recorder (FND-004), GDPR Art. 17 psu_* Subject Salt-Shredding Erasure & Dual-Custody 5D Scoped WORM Legal-Hold Archiver"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0076"
  - "TP-IMP-0077"
features:
  - "FEAT-134"
  - "FEAT-135"
  - "FEAT-137"
domains:
  - "DOM-23"
br_ids:
  - "BR-134-01"
  - "BR-134-02"
  - "BR-134-03"
  - "BR-135-01"
  - "BR-135-02"
  - "BR-135-03"
  - "BR-137-01"
  - "BR-137-02"
  - "BR-137-03"
brule_ids:
  - "BRULE-025"
  - "BRULE-028"
  - "BRULE-031"
  - "BRULE-033"
  - "BRULE-035"
  - "BRULE-048"
  - "BRULE-053"
  - "BRULE-054"
  - "BRULE-055"
ac_ids:
  - "AC-134-01"
  - "AC-134-02"
  - "AC-134-03"
  - "AC-135-01"
  - "AC-135-02"
  - "AC-135-03"
  - "AC-137-01"
  - "AC-137-02"
  - "AC-137-03"
lifecycle_ids:
  - "LC-10"
  - "LC-12"
  - "LC-13"
adr_ids:
  - "ADR-CAND-24"
  - "ADR-CAND-27"
strategic_decision_ids:
  - "DEC-CAND-02"
  - "DEC-CAND-13"
arch_ids:
  - "ARCH-008"
  - "ARCH-010"
nfr_ids:
  - "NFR-007"
inn_ids:
  - "INN-08"
direct_sql_tables:
  - "debug_payload_blobs"
  - "hpke_debug_capsules"
  - "legal_hold_custodians"
  - "legal_hold_matters"
  - "subject_privacy_salts"
  - "tombstone_witness_entries"
migration_steps: []
ctv_ids: []
error_codes:
  - "legal_hold_scoped_retention_active"
  - "legal_hold_single_actor_release_forbidden"
  - "debug_capsule_shredded"
obligations:
  - "FND-004"
  - "RR-026"
target_paths:
  - "internal/security/vault/"
  - "internal/security/tombstone/"
  - "internal/storage/worm/"
  - "internal/telemetry/privacy/"
  - "internal/admin/http/privacy_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/security/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0078` — Cryptographic Custody & Privacy Engineering (DOM-23 Core): RFC 9180 HPKE Failure Flight Recorder (FND-004), GDPR Art. 17 psu_* Subject Salt-Shredding Erasure & Dual-Custody 5D Scoped WORM Legal-Hold Archiver

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W2` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-134, FEAT-135, FEAT-137 (ADR-CAND-24/27, LC-12, LC-13): replaces uncalled symmetric debug stub with RFC 9180 HPKE recipient-key-encrypted Failure Flight Recorder (<=72h TTL, post-BlindBroker scrub — FND-004), GDPR Art. 17 per-subject HMAC pseudonymization (psu_*) + non-blanket salt-shredding erasure recorded in TombstoneWitness, and dual-custody 5D scoped WORM legal-hold archiver (S3/GCS/MinIO Object-Lock — RR-026).

- **Wave context:** Wave `W2` (Pre-Egress Guardrails, Staged Files/Batch, Realtime/Media, HPKE Debugging & 5D Scoped WORM); wave exit gate is `TP-IMP-0084`. Features owned here: `FEAT-134`, `FEAT-135`, `FEAT-137`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0079`, `TP-IMP-0081`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0079`, `TP-IMP-0081` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-134`, `FEAT-135`, `FEAT-137` |
| Domains (`DOM-*`) | `DOM-23` |
| Business requirements (`BR-*`) | `BR-134-01`, `BR-134-02`, `BR-134-03`, `BR-135-01`, `BR-135-02`, `BR-135-03`, `BR-137-01`, `BR-137-02`, `BR-137-03` |
| Business rules (`BRULE-*`) | `BRULE-025`, `BRULE-028`, `BRULE-031`, `BRULE-033`, `BRULE-035`, `BRULE-048`, `BRULE-053`, `BRULE-054`, `BRULE-055` |
| Acceptance criteria (`AC-*`) | `AC-134-01`, `AC-134-02`, `AC-134-03`, `AC-135-01`, `AC-135-02`, `AC-135-03`, `AC-137-01`, `AC-137-02`, `AC-137-03` |
| Lifecycles (`LC-*`) | `LC-10`, `LC-12`, `LC-13` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-24`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02`, `DEC-CAND-13` |
| Architecture enablers (`ARCH-*`) | `ARCH-008`, `ARCH-010` |
| Non-functional requirements (`NFR-*`) | `NFR-007` |
| Innovations (`INN-*`) | `INN-08` |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `legal_hold_scoped_retention_active`, `legal_hold_single_actor_release_forbidden`, `debug_capsule_shredded` |
| Assurance obligations | `FND-004`, `RR-026` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md](../../../teep/04-specifications/07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W2` depends on wave(s) `W1` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/security/vault/` |
| 2 | `internal/security/tombstone/` |
| 3 | `internal/storage/worm/` |
| 4 | `internal/telemetry/privacy/` |
| 5 | `internal/admin/http/privacy_handlers.go` |
| 6 | `openapi/admin-v1.yaml` |
| 7 | `web/console/src/pages/security/` |
| 8 | `web/console/src/i18n/` |
| 9 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/security/` (privacy + legal holds) |
| TDS Layer 4 patterns | `AlertDialog`, `StatusLabel`, `Banner`, `PermissionBoundary`, `MetadataList` |
| TDS Layer 3 primitives | `Button`, `TextInput`, `Checkbox`, `CodeBlock` (custody metadata) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `security.privacy.*`, `security.legalholds.*`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned |

- Erasure (GDPR Art. 17) and dual-custody release flows use `AlertDialog` slug confirmation with pseudonymised subject refs (`psu_*`) — raw subject identifiers never render beyond the scoped admin API allowance.
- `legal_hold_single_actor_release_forbidden` renders as an explanatory dual-custody state (two distinct principals required), not a generic error; HPKE capsule lists show TTL/recipient metadata only (no plaintext paths).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (6):** `debug_payload_blobs`, `hpke_debug_capsules`, `legal_hold_custodians`, `legal_hold_matters`, `subject_privacy_salts`, `tombstone_witness_entries`.

**Domain-scoped tables consumed (7):** `data_classification_policies`, `hpke_debug_capsules`, `legal_hold_custodians`, `legal_hold_matters`, `regional_cells`, `subject_privacy_salts`, `tombstone_witness_entries`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-10`, `LC-12`, `LC-13` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `legal_hold_scoped_retention_active`, `legal_hold_single_actor_release_forbidden`, `debug_capsule_shredded` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Blind credential brokering: credentials are never exposed to the data plane; cookie/header smuggling and slot-target mismatch fail closed.
- HPKE debug custody: failure capsules are encrypted at rest and shredding is dual-custody.
- WORM/legal-hold: retention locks are append-only; single-actor release is forbidden.
- Failure modes are surfaced only through the canonical errors owned in §4 (`legal_hold_scoped_retention_active`, `legal_hold_single_actor_release_forbidden`, `debug_capsule_shredded`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 9 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/security/tombstone/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/security/vault/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/storage/worm/...` (plus 2 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0084`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-004` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `RR-026` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0076`, `TP-IMP-0077`); wave `W2` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `3`, AC `9`, CTV `0`, errors `3`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

