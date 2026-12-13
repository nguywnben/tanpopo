---
unit_id: "TP-IMP-0059"
wave: "W1"
title: "Enterprise IAM Core (DOM-10 Part 1): Cluster-Persistent Admin Sessions, Local WebAuthn/TOTP MFA + Step-Up, Org-Disambiguated Login, Enterprise/OrgUnit Hierarchy, PAT/SAK & Plane-Scoped Virtual Keys"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0058"
features:
  - "FEAT-060"
  - "FEAT-065"
  - "FEAT-066"
  - "FEAT-067"
domains:
  - "DOM-10"
br_ids:
  - "BR-060-01"
  - "BR-060-02"
  - "BR-060-03"
  - "BR-065-01"
  - "BR-065-02"
  - "BR-065-03"
  - "BR-066-01"
  - "BR-066-02"
  - "BR-066-03"
  - "BR-067-01"
  - "BR-067-02"
  - "BR-067-03"
brule_ids:
  - "BRULE-020"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-034"
  - "BRULE-049"
  - "BRULE-050"
  - "BRULE-053"
  - "BRULE-054"
ac_ids:
  - "AC-060-01"
  - "AC-060-02"
  - "AC-060-03"
  - "AC-065-01"
  - "AC-065-02"
  - "AC-065-03"
  - "AC-066-01"
  - "AC-066-02"
  - "AC-066-03"
  - "AC-067-01"
  - "AC-067-02"
  - "AC-067-03"
lifecycle_ids:
  - "LC-04"
  - "LC-10"
adr_ids:
  - "ADR-CAND-12"
  - "ADR-CAND-27"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-011"
  - "ARCH-012"
nfr_ids: []
inn_ids: []
direct_sql_tables:
  - "admin_api_tokens"
  - "admin_sessions"
  - "enterprises"
  - "environments"
  - "member_enrollment_tokens"
  - "mfa_enrollments"
  - "migration_principal_lineage"
  - "org_units"
  - "organizations"
  - "principal_login_directory"
  - "principals"
  - "projects"
  - "role_bindings"
  - "virtual_keys"
migration_steps: []
ctv_ids: []
error_codes:
  - "unauthorized_missing_or_invalid_token"
  - "invalid_credential_plane"
  - "credential_revoked_irreversible"
  - "credential_expired_non_renewable"
  - "csrf_validation_failed"
  - "mfa_step_up_required"
obligations:
  - "PG-001"
  - "PG-002"
  - "PG-011"
  - "PG-012"
target_paths:
  - "internal/iam/auth/"
  - "internal/iam/rbac/"
  - "internal/iam/vkey/"
  - "internal/admin/http/iam_handlers.go"
  - "openapi/admin-v1.yaml"
  - "web/console/src/pages/auth/"
  - "web/console/src/pages/access/"
  - "web/console/src/pages/orgs/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0059` — Enterprise IAM Core (DOM-10 Part 1): Cluster-Persistent Admin Sessions, Local WebAuthn/TOTP MFA + Step-Up, Org-Disambiguated Login, Enterprise/OrgUnit Hierarchy, PAT/SAK & Plane-Scoped Virtual Keys

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W1` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-060, FEAT-065, FEAT-066, FEAT-067: SYSTEM operator org_id IS NULL decoupling + mandatory MFA (TOTP/WebAuthn + <=900s Step-Up), O(1) principal_login_directory org-disambiguated login, Enterprise/OrgUnit hierarchy & full member lifecycle, scoped sak_tp_*/pat_tp_* tokens, and Virtual Key CIDR allowlists, attribution tags, explicit plane scoping (remediating PG-001/002/011/012) & TombstoneWitness CREDENTIAL_REVOKED recording (LC-04).

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: `FEAT-060`, `FEAT-065`, `FEAT-066`, `FEAT-067`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0060`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0060` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-060`, `FEAT-065`, `FEAT-066`, `FEAT-067` |
| Domains (`DOM-*`) | `DOM-10` |
| Business requirements (`BR-*`) | `BR-060-01`, `BR-060-02`, `BR-060-03`, `BR-065-01`, `BR-065-02`, `BR-065-03`, `BR-066-01`, `BR-066-02`, `BR-066-03`, `BR-067-01`, `BR-067-02`, `BR-067-03` |
| Business rules (`BRULE-*`) | `BRULE-020`, `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-034`, `BRULE-049`, `BRULE-050`, `BRULE-053`, `BRULE-054` |
| Acceptance criteria (`AC-*`) | `AC-060-01`, `AC-060-02`, `AC-060-03`, `AC-065-01`, `AC-065-02`, `AC-065-03`, `AC-066-01`, `AC-066-02`, `AC-066-03`, `AC-067-01`, `AC-067-02`, `AC-067-03` |
| Lifecycles (`LC-*`) | `LC-04`, `LC-10` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-12`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-011`, `ARCH-012` |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | `unauthorized_missing_or_invalid_token`, `invalid_credential_plane`, `credential_revoked_irreversible`, `credential_expired_non_renewable`, `csrf_validation_failed`, `mfa_step_up_required` |
| Assurance obligations | `PG-001`, `PG-002`, `PG-011`, `PG-012` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json).
- Domain specification [04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md](../../../teep/04-specifications/04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`) are the only entry prerequisites; wave `W1` depends on wave(s) `W0` per the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/iam/auth/` |
| 2 | `internal/iam/rbac/` |
| 3 | `internal/iam/vkey/` |
| 4 | `internal/admin/http/iam_handlers.go` |
| 5 | `openapi/admin-v1.yaml` |
| 6 | `web/console/src/pages/auth/` |
| 7 | `web/console/src/pages/access/` |
| 8 | `web/console/src/pages/orgs/` |
| 9 | `web/console/src/i18n/` |
| 10 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/auth/`, `web/console/src/pages/access/`, `web/console/src/pages/orgs/` |
| TDS Layer 4 patterns | `PermissionBoundary`, `WorkspaceShell` (scope chrome from `TP-IMP-0092`), `ScopeSwitcher` consumption |
| TDS Layer 3 primitives | `MultiSelect` (empty-init), `Select` (empty-init), `Dialog`/`AlertDialog`, `TextInput`, `Banner` |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `auth.*`, `access.*`, `orgs.*`; credential-plane and lifecycle enums only via `tEnum`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | `PG-001` (role picker `[]`), `PG-012` (plane picker `[]`), `PG-011` (scope-change cache clear), `PG-002` (`effective_status` projection) |

- Grant/plane pickers initialise to `[]` with explicit-choice validation and live effective-permission preview; a preselected grant is a planning-level defect (`PG-001`/`PG-012`).
- MFA enrolment/step-up (TOTP/WebAuthn, `<= 900s` step-up) renders in `Dialog` flows with `aria-live` challenge/step states; step-up expiry returns to the gate, never loops silently.
- Org-disambiguated login and member-lifecycle tables key all query state by `(org, ou, project, env)`; switching to *No project* clears stale rows synchronously (`PG-011`). Expired virtual keys display `EXPIRED` from the server projection (`PG-002`).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (14):** `admin_api_tokens`, `admin_sessions`, `enterprises`, `environments`, `member_enrollment_tokens`, `mfa_enrollments`, `migration_principal_lineage`, `org_units`, `organizations`, `principal_login_directory`, `principals`, `projects`, `role_bindings`, `virtual_keys`.

**Domain-scoped tables consumed (17):** `admin_api_tokens`, `admin_sessions`, `enterprises`, `environments`, `idp_federations`, `member_enrollment_tokens`, `mfa_enrollments`, `migration_principal_lineage`, `org_units`, `organizations`, `principal_login_directory`, `principals`, `projects`, `role_bindings`, `scim_tokens`, `virtual_keys`, `wif_trust_policies`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-04`, `LC-10` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `unauthorized_missing_or_invalid_token`, `invalid_credential_plane`, `credential_revoked_irreversible`, `credential_expired_non_renewable`, `csrf_validation_failed`, `mfa_step_up_required` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- Failure modes are surfaced only through the canonical errors owned in §4 (`unauthorized_missing_or_invalid_token`, `invalid_credential_plane`, `credential_revoked_irreversible`, `credential_expired_non_renewable`, `csrf_validation_failed`, `mfa_step_up_required`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 12 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: none (vectors are owned by their implementing units in `W0..W5`).
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/auth/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/rbac/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/vkey/...` (plus 1 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0074`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `PG-001` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-002` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-011` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `PG-012` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0058`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `12`, CTV `0`, errors `6`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

