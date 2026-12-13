---
unit_id: "TP-IMP-0060"
wave: "W1"
title: "Enterprise Workforce Federation & Compiled Monotonic ABAC (DOM-10 Part 2): Multi-Tenant OIDC + Hardened SAML 2.0 SSO, SCIM 2.0 Provisioning/Offboarding (<5s), Inbound WIF (/v1/sts/token) & Typed Policy-as-Code AST"
status: PLANNED_UNSTARTED
owner_role: "Software Engineer"
secondary_roles:
  - "Frontend Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0059"
features:
  - "FEAT-061"
  - "FEAT-062"
  - "FEAT-063"
  - "FEAT-064"
domains:
  - "DOM-10"
br_ids:
  - "BR-061-01"
  - "BR-061-02"
  - "BR-061-03"
  - "BR-062-01"
  - "BR-062-02"
  - "BR-062-03"
  - "BR-063-01"
  - "BR-063-02"
  - "BR-063-03"
  - "BR-064-01"
  - "BR-064-02"
  - "BR-064-03"
brule_ids:
  - "BRULE-013"
  - "BRULE-028"
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-033"
  - "BRULE-034"
  - "BRULE-049"
  - "BRULE-052"
  - "BRULE-054"
ac_ids:
  - "AC-061-01"
  - "AC-061-02"
  - "AC-061-03"
  - "AC-062-01"
  - "AC-062-02"
  - "AC-062-03"
  - "AC-063-01"
  - "AC-063-02"
  - "AC-063-03"
  - "AC-064-01"
  - "AC-064-02"
  - "AC-064-03"
lifecycle_ids:
  - "LC-03"
  - "LC-04"
  - "LC-10"
adr_ids:
  - "ADR-CAND-09"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-006"
  - "ARCH-009"
nfr_ids:
  - "NFR-003"
  - "NFR-005"
inn_ids: []
direct_sql_tables:
  - "idp_federations"
  - "policies"
  - "scim_tokens"
  - "wif_trust_policies"
migration_steps: []
ctv_ids:
  - "CTV-ABAC-01"
error_codes:
  - "permission_denied_rbac_or_abac"
  - "policy_relaxation_forbidden"
obligations:
  - "FND-004"
  - "HYP-NFR-003"
target_paths:
  - "internal/iam/oidc/"
  - "internal/iam/saml/"
  - "internal/iam/scim/"
  - "internal/iam/wif/"
  - "internal/policy/engine/"
  - "internal/admin/http/federation_handlers.go"
  - "openapi/admin-v1.yaml"
  - "openapi/dataplane-v1.yaml"
  - "web/console/src/pages/access/"
  - "web/console/src/i18n/"
  - "internal/webui/dist/"
production_runtime_verified: false
---

# `TP-IMP-0060` — Enterprise Workforce Federation & Compiled Monotonic ABAC (DOM-10 Part 2): Multi-Tenant OIDC + Hardened SAML 2.0 SSO, SCIM 2.0 Provisioning/Offboarding (<5s), Inbound WIF (/v1/sts/token) & Typed Policy-as-Code AST

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Software Engineer` · **Wave:** `W1` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements FEAT-061..064 (ADR-CAND-09): wires OIDC SSO + adds hardened SAML 2.0 XML-DSig/anti-XSW SSO with group-to-role mapping, SCIM 2.0 automated user/group provisioning & <5s cascading offboarding revocation, secretless inbound Workload Identity Federation (/v1/sts/token for K8s SA, SPIFFE, Cloud/CI OIDC), and zero-alloc compiled monotonic ABAC expression AST + reset-to-parent lifecycle.

- **Wave context:** Wave `W1` (Protocol Fidelity, Enterprise IAM/SSO/SCIM/ABAC, Routing & Epoch-Fenced Evidence-Gated FinOps Leases); wave exit gate is `TP-IMP-0074`. Features owned here: `FEAT-061`, `FEAT-062`, `FEAT-063`, `FEAT-064`
- **Secondary roles:** `Frontend Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0061`, `TP-IMP-0065`, `TP-IMP-0068`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No assurance-obligation closure: every obligation in §7 stays at its preserved status until its certifying gate runs (§6).
- No scope beyond the frontmatter inventories: requirements not listed in `features` / `br_ids` / `ac_ids` are owned by other units (see §2).
- Downstream reservations: `TP-IMP-0061`, `TP-IMP-0065`, `TP-IMP-0068` must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-061`, `FEAT-062`, `FEAT-063`, `FEAT-064` |
| Domains (`DOM-*`) | `DOM-10` |
| Business requirements (`BR-*`) | `BR-061-01`, `BR-061-02`, `BR-061-03`, `BR-062-01`, `BR-062-02`, `BR-062-03`, `BR-063-01`, `BR-063-02`, `BR-063-03`, `BR-064-01`, `BR-064-02`, `BR-064-03` |
| Business rules (`BRULE-*`) | `BRULE-013`, `BRULE-028`, `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-033`, `BRULE-034`, `BRULE-049`, `BRULE-052`, `BRULE-054` |
| Acceptance criteria (`AC-*`) | `AC-061-01`, `AC-061-02`, `AC-061-03`, `AC-062-01`, `AC-062-02`, `AC-062-03`, `AC-063-01`, `AC-063-02`, `AC-063-03`, `AC-064-01`, `AC-064-02`, `AC-064-03` |
| Lifecycles (`LC-*`) | `LC-03`, `LC-04`, `LC-10` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-09` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-006`, `ARCH-009` |
| Non-functional requirements (`NFR-*`) | `NFR-003`, `NFR-005` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | `CTV-ABAC-01` |
| Canonical errors | `permission_denied_rbac_or_abac`, `policy_relaxation_forbidden` |
| Assurance obligations | `FND-004`, `HYP-NFR-003` |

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
| 1 | `internal/iam/oidc/` |
| 2 | `internal/iam/saml/` |
| 3 | `internal/iam/scim/` |
| 4 | `internal/iam/wif/` |
| 5 | `internal/policy/engine/` |
| 6 | `internal/admin/http/federation_handlers.go` |
| 7 | `openapi/admin-v1.yaml` |
| 8 | `openapi/dataplane-v1.yaml` |
| 9 | `web/console/src/pages/access/` |
| 10 | `web/console/src/i18n/` |
| 11 | `internal/webui/dist/` |

**Console obligations (production-UI unit):** all user-visible copy goes through `web/console/src/i18n/locales/*.json` (15 locales, `en` canonical; zero hardcoded non-English copy in components) and the built output is synchronized to `internal/webui/dist/` via `npm run sync:embed`; initial JS stays `<= 250 KB` gzip with zero external runtime requests. Transitional Astryx usage stays quarantined under `web/console/src/ui/adapters/astryx/`; final visual identity remains unlocked (`visual_identity_locked: false`) until Wave `W5B`.

**Stage 3 UI enrichment (Frontend Engineer, `PAND-71`):** the generic console paragraph above is bound to this unit as follows (frontmatter unchanged):

| UI obligation | Binding for this unit |
|---|---|
| Console surface | `web/console/src/pages/access/` (federation section) |
| TDS Layer 4 patterns | `PermissionBoundary`, `Stepper` (IdP setup wizards) |
| TDS Layer 3 primitives | `Select`, `MultiSelect` (group→role mapping, empty-init), `TextInput`, `Banner`, `CodeBlock` (metadata/JWT snippets) |
| i18n namespace | `web/console/src/i18n/locales/*.json` — `access.federation.*`; ABAC/SCIM error codes only via `tErrorCode`; enums/errors only via `tEnum`/`tErrorCode` (15-locale parity, `en` canonical) |
| States contract | loading = `Skeleton`; empty = `EmptyState` (never on HTTP 403); error = `Banner` + `tErrorCode`; denied = `PermissionBoundary` chrome only (owned by `TP-IMP-0092`/`PG-014` consumption) |
| `PG-*` / obligation UI side | No `PG-*` owned; `CTV-ABAC-01` policy evaluation stays backend evidence (UI renders allow/deny + reasons, never re-evaluates policy client-side) |

- OIDC/SAML setup wizards show issuer/metadata URLs and certificate fingerprints in `tabular-nums` mono; SAML trust mistakes render as localized danger `Banner` (never raw XML/parser detail).
- SCIM provisioning/offboarding status (including `< 5s` cascade expectations) surfaces as `StatusLabel` states; deprovisioned principals lose shell chrome via `PermissionBoundary`, not blank pages.
- Compiled-ABAC policy preview is read-only display of the server-computed verdict; the console offers no client-side policy relaxation path (`policy_relaxation_forbidden`).

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (4):** `idp_federations`, `policies`, `scim_tokens`, `wif_trust_policies`.

**Domain-scoped tables consumed (17):** `admin_api_tokens`, `admin_sessions`, `enterprises`, `environments`, `idp_federations`, `member_enrollment_tokens`, `mfa_enrollments`, `migration_principal_lineage`, `org_units`, `organizations`, `principal_login_directory`, `principals`, `projects`, `role_bindings`, `scim_tokens`, `virtual_keys`, `wif_trust_policies`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model.

**Lifecycle state machines:** `LC-03`, `LC-04`, `LC-10` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed with the canonical errors in §5.

**Canonical errors owned:** `permission_denied_rbac_or_abac`, `policy_relaxation_forbidden` — exact HTTP status and code mapping per the frozen canonical-error catalog; no other unit may emit these codes for a different condition.

- Money is integer `Uint128Pico`/`Int128Pico` only: zero binary/decimal floating point in any pricing, ledger, lease, or rollup path (`--finops-no-float` gate).
- Tenant data is reachable only through org/project-scoped repositories under FORCE RLS (PostgreSQL) and the equivalent SQLite scoping; cross-tenant reads fail closed.
- `production_runtime_verified` stays `false` for every table and lifecycle here until the W6 certification unit (`TP-IMP-0111`) runs live evidence.

## 5. Security, Trust Boundary & Failure Modes

- Fail closed: missing permission, missing credential plane, malformed payload, or unavailable dependency denies the operation; no partial-success semantics.
- Admin-session routes keep `X-CSRF-Token` and optimistic-concurrency (`If-Match`) guards; Bearer-only provisioning routes (SCIM/API tokens) are exempt per `TP-IMP-0048`.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct.
- SCIM provisioning is Bearer-authenticated provisioning-plane traffic; admin-session CSRF rules do not apply to it (see `TP-IMP-0048`).
- Failure modes are surfaced only through the canonical errors owned in §4 (`permission_denied_rbac_or_abac`, `policy_relaxation_forbidden`); audit evidence records the denial without leaking payload secrets.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B`.

## 6. Verification Matrix & Prove-It Test Plan

- Owned acceptance criteria: 12 (`AC-*` in frontmatter). Each is `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 1 — `CTV-ABAC-01`. Implementing unit proves them in hermetic/CI runs; `TP-IMP-0111` re-certifies all `61/61` live.
- Package tests (pure Go, hermetic): `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/admin/http/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/oidc/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/saml/...`; `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./internal/iam/scim/...` (plus 3 more owned packages in §3).
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Wave exit verification is owned by `TP-IMP-0074`; this unit's tests must be green before that gate runs. Negative cases (denied, expired, drifted, over-budget) are first-class: every canonical error in §4 has a denying test.
- Console verification: `npm run typecheck && npm test && npm run build && npm run sync:embed` inside `web/console/`; `0` axe-core WCAG 2.2 AA violations; zero page-level horizontal scrollbar at 320/375/768/1024/1440/1920 CSS px.
- Stage 3 UI verification (in addition to the console line above): `node web/console/scripts/check-tds-boundaries.mjs` green (0 `@astryxdesign/*` imports in this unit's pages); `npm run check:i18n` green for the bound namespace; axe + six-viewport sweep executed on this unit's routes in `en` plus one expanded locale (`de`/`ru`/`vi`).

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `FND-004` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |
| `HYP-NFR-003` | Implemented/tracked by this unit; preserved status unchanged until its certifying gate |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future closure requires live evidence at the certifying gate named in the Stage 5 assurance register (generated from all 67 unit specs).

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0059`); wave `W1` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `4`, AC `12`, CTV `1`, errors `2`).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until `TP-IMP-0111`; obligations in §7 remain open at preserved status.

**Rollback:** single-commit revert on `develop`; no canonical schema change is owned here, so consumers roll back by reverting this unit's commit and re-running §6.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.

