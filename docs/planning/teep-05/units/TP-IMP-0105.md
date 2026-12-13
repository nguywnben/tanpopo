---
unit_id: "TP-IMP-0105"
wave: "W5"
title: "External IaC Ecosystem Modules (DOM-25 External): Official OpenTofu / Terraform Provider (tools/terraform-provider-tanpopo) & Optional Kubernetes Operator / CRDs (tools/tanpopo-operator)"
status: PLANNED_UNSTARTED
owner_role: "Platform & Release"
secondary_roles:
  - "Software Engineer"
size: "L"
review_tier: "STANDARD_REVIEW"
dependencies:
  - "TP-IMP-0104"
features:
  - "FEAT-145"
  - "FEAT-146"
domains:
  - "DOM-25"
br_ids:
  - "BR-145-01"
  - "BR-145-02"
  - "BR-145-03"
  - "BR-146-01"
  - "BR-146-02"
brule_ids:
  - "BRULE-029"
  - "BRULE-030"
  - "BRULE-031"
  - "BRULE-049"
  - "BRULE-053"
  - "BRULE-054"
  - "BRULE-060"
ac_ids:
  - "AC-145-01"
  - "AC-145-02"
  - "AC-145-03"
  - "AC-146-01"
  - "AC-146-02"
  - "AC-146-03"
lifecycle_ids:
  - "LC-20"
adr_ids: []
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
arch_ids: []
nfr_ids: []
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations: []
target_paths:
  - "tools/terraform-provider-tanpopo/"
  - "tools/tanpopo-operator/"
production_runtime_verified: false
---

# `TP-IMP-0105` — External IaC Ecosystem Modules (DOM-25 External): Official OpenTofu / Terraform Provider (tools/terraform-provider-tanpopo) & Optional Kubernetes Operator / CRDs (tools/tanpopo-operator)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Platform & Release` · **Wave:** `W5` · **Size:** `L` · **Review tier:** `STANDARD_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements `FEAT-145` and `FEAT-146` (`DOM-25` External, blueprint DOC-12 §§5-6): the official OpenTofu/Terraform provider under `tools/terraform-provider-tanpopo/` and the optional Kubernetes operator under `tools/tanpopo-operator/`. Both are standalone Go module roots outside `cmd/` and `internal/` — zero Terraform/Kubernetes dependency bloat in the root module. The provider offers full CRUD + import over the OpenAPI 3.1 admin surface with `If-Match` ETag optimistic concurrency; the operator reconciles `gateway.tanpopo.io/v1alpha1` CRDs (including `SecretSlotRef` custody references) against the same admin API and GitOps revision model landed by `TP-IMP-0104`.

- Terraform/OpenTofu provider: resources mirroring the immutable-revision/GitOps entities of `TP-IMP-0104` (`config_entity_revisions`, `config_workspace_revisions`, `config_jcs_blobs`, `solution_pack_deployments`), with plan/apply/import semantics driven by stable server IDs and ETags. Every mutating call sends `If-Match`; a `412` optimistic-lock conflict surfaces as a provider diagnostic, never a silent overwrite. The module pins its own `go.mod` (provider SDK) and is excluded from the root DAG tiers by design — it consumes the published OpenAPI contract, not internal packages.
- Kubernetes operator: optional controller reconciling `gateway.tanpopo.io/v1alpha1` CRDs into admin-API revisions. Secrets are referenced, never embedded: `SecretSlotRef` names a vault slot; the operator holds no plaintext secret material beyond the reconciler's transient, redacted handling, and CRDs carry no secret values in etcd.
- Air-gap posture: both modules build and test fully offline from vendored/pinned dependencies; no module downloads at plan/apply/reconcile time beyond the operator's own pinned image set.

- **Wave context:** Wave `W5` (Revisions, GitOps/IaC, Solution Packs, What-If, Blast-Radius, Chaos, Sovereign Cells & Fleet)
- **Secondary roles:** `Software Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0107`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No root-module dependency changes: neither module may add a Terraform SDK or controller-runtime dependency to the root `go.mod`, and neither may import `internal/` packages — the OpenAPI 3.1 contract is the only coupling.
- No GitOps semantics of its own: the provider and operator drive the `TP-IMP-0104` revision model; out-of-band drift detection and non-resurrecting rollback remain owned by `TP-IMP-0104`.
- Downstream reservations: `TP-IMP-0107` (W5 exit gate) must not be claimed green until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-145`, `FEAT-146` |
| Domains (`DOM-*`) | `DOM-25` |
| Business requirements (`BR-*`) | `BR-145-01`, `BR-145-02`, `BR-145-03`, `BR-146-01`, `BR-146-02` |
| Business rules (`BRULE-*`) | `BRULE-029`, `BRULE-030`, `BRULE-031`, `BRULE-049`, `BRULE-053`, `BRULE-054`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-145-01`, `AC-145-02`, `AC-145-03`, `AC-146-01`, `AC-146-02`, `AC-146-03` |
| Lifecycles (`LC-*`) | `LC-20` |
| Ratified ADRs (`ADR-CAND-*`) | — (none owned by this unit) |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | — (none owned by this unit) |
| Non-functional requirements (`NFR-*`) | — (none owned by this unit) |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | — (none owned by this unit) |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- External IaC contract: frozen `DOC-12` §§5-6 via the specification index above; wave DAG proof [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- GitOps core owned by the dependency: `TP-IMP-0104` (immutable revisions, DB-reconciling GitOps) — this unit consumes its API surface exactly as specified there.
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependency (frontmatter `dependencies`: `TP-IMP-0104`) is the only entry prerequisite; wave `W5` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `tools/terraform-provider-tanpopo/` |
| 2 | `tools/tanpopo-operator/` |

- Each module root carries its own `go.mod`; CI builds them as separate modules and asserts the root `go.mod` gains zero new dependencies from this unit (a root-diff fixture fails the gate).
- Provider schemas are generated/checked against `openapi/admin-v1.yaml` from `TP-IMP-0104`; schema drift against the OpenAPI contract fails the module's conformance test.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. Both modules are external clients; they create no canonical table and no migration.

**Domain-scoped tables consumed (4):** `config_entity_revisions`, `config_jcs_blobs`, `config_workspace_revisions`, `solution_pack_deployments`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051` and revision semantics by `TP-IMP-0104`; this unit reads/writes them only through the admin OpenAPI surface.

**Lifecycle state machines:** `LC-20` — transitions follow the frozen lifecycle register exactly, driven through the `TP-IMP-0104` revision lifecycle; the provider/operator never performs a transition the admin API would reject.

**Canonical errors owned:** none. Provider diagnostics and operator conditions map the frozen canonical-error catalog exactly (including the optimistic-lock conflict mapping); a new client-side error string for a server condition fails conformance.

- Optimistic-concurrency invariant: every mutating provider/operator call carries `If-Match` with the last-read ETag; a conflict surfaces as an explicit diagnostic/condition and a re-read, never as a blind retry-overwrite.
- Custody invariant: `SecretSlotRef` carries a reference (slot identity + vault binding), never secret bytes; no CR, state file, plan output, or log produced by either module may contain a secret value.
- Idempotence invariant: re-applying an unchanged configuration is a no-op at the revision layer (no new `config_workspace_revisions` row for zero drift), matching the `TP-IMP-0104` GitOps semantics.
- `production_runtime_verified` stays `false` for every scenario here until the W6 certification unit (`TP-IMP-0111`) runs live evidence; at TEEP-05 exit the count remains `0/61` CTV and `0/480` AC.

## 5. Security, Trust Boundary & Failure Modes

- Trust boundary is the admin API token: both modules authenticate with scoped admin credentials (`X-CSRF-Token` rules of `TP-IMP-0048` apply to cookie sessions; provider/operator service tokens are Bearer-scoped to the exact config surface, never cluster-admin by default) and least-privilege scoping is a reviewable chart/module value, not a constant.
- Fail closed: ETag conflicts, schema drift, missing `SecretSlotRef` targets, and CRD validation failures deny the mutation; the operator marks the CR `Degraded` with the canonical condition and leaves the last-good revision serving.
- Supply-chain hygiene: both modules pin dependencies in their own lockfiles, build offline-reproducibly (`GOFLAGS=-mod=mod` network-off test in §6), and the root module's `--lockfiles` discipline (no yarn/pnpm/bun) is unaffected — Terraform/Kubernetes SDKs never enter the root module graph.
- Blind-host credential brokering stays explicit: modules never broker host credentials themselves; any credentialed upstream connection still requires the application's wired `BlindHostCredentialBroker` `Config.PolicyResolver`, and unwired paths remain quarantined.
- All egress routes through injected SSRF-guarded clients (in-module HTTP clients configured with the same deny-private/resolver policy the application enforces); no `http.DefaultClient`/`Transport` defaults, no secret values in diagnostics, state, or logs.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `DEC-102` (TEEP-04 formal acceptance; archived `RR-T04-REV-01` preserved), `DEC-103` (TEEP-05 planning authorization), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (`TP-IMP-0108` lock record excepted only at its own execution).

## 6. Verification Matrix & Prove-It Test Plan

- Provider proof: acceptance tests against a hermetic fake admin server — create/read/update/delete/import for each resource, `If-Match` conflict diagnostic on a stale ETag (no overwrite), and no-op plan on zero drift; schema conformance test derives resources from `openapi/admin-v1.yaml` and fails on planted drift.
- Operator proof: envtest-style reconcile tests — CR create/update/delete drives the expected admin revisions, `SecretSlotRef` resolves by reference with zero secret bytes in the CR/etcd fixture, invalid CR fails validation closed, and a server rejection marks the CR `Degraded` keeping the last-good revision.
- Module-isolation proof: `go build`/`go vet` inside each module with network off (`GOPROXY=off`, vendored/pinned cache), plus a root-diff assertion that the root `go.mod`/`go.sum` are byte-unchanged by this unit.
- Owned acceptance criteria: `AC-145-01`, `AC-145-02`, `AC-145-03`, `AC-146-01`, `AC-146-02`, `AC-146-03` (6, frontmatter `ac_ids`). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vector certification remains with their implementing units and `TP-IMP-0111`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change, and per-module `go test ./...` with `GOPROXY=off` inside each `tools/` module.
- Negative cases (stale ETag overwrite attempt, secret bytes in a CR/state fixture, root `go.mod` mutation, drifted provider schema) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| — (none owned by this unit) | This unit maps no assurance obligation; obligations it touches transitively remain owned by their implementing units at preserved status |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependency satisfied (`TP-IMP-0104`); implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `2`, AC `6`, CTV `0`, errors `0`, obligations `0` mapped in §7).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass; root `go.mod` byte-unchanged.
3. Independent review recorded at tier `STANDARD_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution; obligations remain open at preserved status.

**Rollback:** Remove the two `tools/` module roots in a single revert on `develop`: the root module was never coupled to them, `TP-IMP-0107` re-locks, and any infrastructure already applied through the provider is left running under its last applied revision (removal of the client never tears down server state). No canonical migration is involved, so no reverse migration exists.

**Review gate:** `STANDARD_REVIEW` — implementing agent is separated from the independent `code-reviewer` pass (`security-auditor` consulted on the custody/token surface); `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
