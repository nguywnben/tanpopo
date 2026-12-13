---
unit_id: "TP-IMP-0057"
wave: "W0"
title: "Production Role-Split Kubernetes Helm Chart, Multi-Arch Rootless OCI Container Artifacts & Optional Pure-Go GOFIPS140=v1.0.0 Build Profile (ADR-CAND-16)"
status: PLANNED_UNSTARTED
owner_role: "Platform & Release"
secondary_roles: []
size: "M"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0056"
features:
  - "FEAT-097"
domains:
  - "DOM-16"
br_ids:
  - "BR-097-01"
  - "BR-097-02"
  - "BR-097-03"
brule_ids:
  - "BRULE-035"
  - "BRULE-056"
  - "BRULE-058"
  - "BRULE-060"
ac_ids:
  - "AC-097-01"
  - "AC-097-02"
  - "AC-097-03"
lifecycle_ids:
  - "LC-21"
adr_ids:
  - "ADR-CAND-16"
strategic_decision_ids:
  - "DEC-CAND-02"
arch_ids:
  - "ARCH-015"
nfr_ids:
  - "NFR-012"
  - "NFR-018"
inn_ids: []
direct_sql_tables: []
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "RR-003"
target_paths:
  - "deploy/helm/tanpopo/"
  - "deploy/docker/"
  - "deploy/compose/"
  - ".goreleaser.yaml"
  - ".github/workflows/release-dry-run.yml"
  - "scripts/release/"
production_runtime_verified: false
---

# `TP-IMP-0057` — Production Role-Split Kubernetes Helm Chart, Multi-Arch Rootless OCI Container Artifacts & Optional Pure-Go GOFIPS140=v1.0.0 Build Profile (ADR-CAND-16)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Platform & Release` · **Wave:** `W0` · **Size:** `M` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements `FEAT-097` (ADR-CAND-16): hardens the role-split Kubernetes Helm chart (Control Plane vs Data Plane, the `--admin-listen` NetworkPolicy/Service split from `TP-IMP-0056`, the preStop drain hook, and 5-role PG16 secret bindings), publishes multi-arch `linux/amd64` + `linux/arm64` rootless OCI images, adds the optional `CGO_ENABLED=0` `GOFIPS140=v1.0.0` `tanpopo-fips` build target with a runtime crypto-module self-test, and wires the deterministic CycloneDX SBOM / Cosign dry-run pipeline. Release machinery stays fail-closed: the dry-run pipeline signs nothing for publication and `GATE-REL-07` remains `BLOCKED` with `0` tags and `0` releases.

- Role-split chart: separate Control Plane and Data Plane deployments with distinct Services, the dedicated `--admin-listen` management plane reachable only through its own Service/NetworkPolicy (never via the data-plane ingress), a preStop drain hook that fences in-flight work before termination, and secret bindings for the 5-role PG16 model created by `TP-IMP-0050`/`TP-IMP-0051` — no chart value broadens any role beyond its definer-scoped grants.
- Multi-arch rootless artifacts: `deploy/docker/` builds `linux/amd64` and `linux/arm64` images running as a non-root UID with a read-only root filesystem and dropped capabilities; `.goreleaser.yaml` produces the same-arch binary artifacts deterministically (reproducible build inputs pinned, `CGO_ENABLED=0` pure-Go).
- Optional FIPS profile: a `GOFIPS140=v1.0.0` build target (`tanpopo-fips`) that self-tests the certified crypto module at startup and fails closed (refuses serving) when the module check fails; the default build is unchanged and the profile is opt-in per ADR-CAND-16.
- Dry-run supply-chain pipeline: `.github/workflows/release-dry-run.yml` generates CycloneDX SBOMs for every artifact and runs Cosign in dry-run/keyless-verify mode only; `scripts/release/` pre-publish machinery keeps its dry-run semantics (`GATE-REL-01..06` evaluated, exit `4` at the human gate).

- **Wave context:** Wave `W0` (Foundational Safety, Hardened 5-Role PG16 FORCE RLS, Uint128Pico Kernel, TDS Facade & Canonical .tpkg Packaging); exit gate is `TP-IMP-0058`
- **Secondary roles:** none
- **Downstream units unlocked by this unit:** `TP-IMP-0058`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No release publication under any circumstance in this unit: image pushes are to the dry-run/registry-verification path only, no tag is created, and `GATE-REL-07` stays `BLOCKED` until the human signing ceremony in `TP-IMP-0114`.
- No application behavior changes: chart, image, and build-profile work consumes the `TP-IMP-0056` admin-plane separation as-is and never edits `cmd/`/`internal/` serving logic.
- Downstream reservations: `TP-IMP-0058` (W0 exit gate) must not be claimed green until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-097` |
| Domains (`DOM-*`) | `DOM-16` |
| Business requirements (`BR-*`) | `BR-097-01`, `BR-097-02`, `BR-097-03` |
| Business rules (`BRULE-*`) | `BRULE-035`, `BRULE-056`, `BRULE-058`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-097-01`, `AC-097-02`, `AC-097-03` |
| Lifecycles (`LC-*`) | `LC-21` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-16` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-02` |
| Architecture enablers (`ARCH-*`) | `ARCH-015` |
| Non-functional requirements (`NFR-*`) | `NFR-012`, `NFR-018` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `RR-003` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Operations/release contract for this unit: [06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md](../06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md); verification strategy in [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependency (frontmatter `dependencies`: `TP-IMP-0056`) is the only entry prerequisite; wave `W0` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `deploy/helm/tanpopo/` |
| 2 | `deploy/docker/` |
| 3 | `deploy/compose/` |
| 4 | `.goreleaser.yaml` |
| 5 | `.github/workflows/release-dry-run.yml` |
| 6 | `scripts/release/` |

- Helm values must render the `--admin-listen` split as a hard boundary: the management Service is `ClusterIP`-only with a NetworkPolicy admitting only the operator namespace, and no value can fold the admin port into the data-plane Service.
- Docker/Goreleaser builds stay `CGO_ENABLED=0` pure-Go and reproducible: pinned base digests, pinned Go toolchain (`1.26.12`), and `-trimpath` deterministic flags; the `GOFIPS140=v1.0.0` variant is a separate named target, never a silent replacement of the default artifact.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned:** none. This unit creates no canonical table and no migration.

**Domain-scoped tables consumed:** `backup_verification_runs`, `cluster_nodes`, `distributed_leases`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit touches them only as rendered chart secret bindings and drain/lease wiring, never through new DDL.

**Lifecycle state machines:** `LC-21` — transitions follow the frozen lifecycle register exactly; the chart's preStop drain hook drives the data-plane drain transition and fail-closes termination when the drain cannot complete.

**Canonical errors owned:** none. Deployment and pipeline failures surface as CI/chart-render failures naming the owning artifact, never as new product error codes.

- Rootless invariant: every rendered object runs as the pinned non-root UID with `allowPrivilegeEscalation: false`, dropped `ALL` capabilities (plus only the documented NET_BIND_SERVICE exception if a privileged port is proven necessary), and a read-only root filesystem with explicit writable tmp mounts.
- Separation invariant: a rendered chart in which the admin port appears on a data-plane Service, or in which any 5-role PG16 secret is bound to a role that did not own it, fails `helm template` render assertions before any cluster test runs.
- FIPS invariant: the `tanpopo-fips` artifact refuses to serve unless the `GOFIPS140=v1.0.0` module self-test passes; a failed self-test exits non-zero with the module name in the log (never a secret value), and the default (non-FIPS) artifact is byte-unaffected by the profile's existence.
- `production_runtime_verified` stays `false` for every artifact and scenario here until the W6 certification unit (`TP-IMP-0111`) runs live evidence; at TEEP-05 exit the count remains `0/61` CTV and `0/480` AC.

## 5. Security, Trust Boundary & Failure Modes

- Trust boundary is the deployment plane: the Control Plane / Data Plane split, NetworkPolicies, and secret bindings are security controls, reviewed at `REQUIRES_STRONG_REVIEW` with the `security-auditor` pass mandatory; a chart change that widens any ingress or secret scope is a blocking finding, never a convenience default.
- Fail closed: missing secret, unrenderable chart, failed image provenance check, or failed FIPS self-test aborts the pipeline/deploy; the dry-run Cosign step verifies signatures and SBOMs but publishes nothing, creates no tag, and cannot be flipped to publish by a chart value.
- Images are built from pinned digests only, scanned before the dry-run attestation step, and carry CycloneDX SBOMs; a critical reachable finding blocks the dry-run attestation (it is recorded, never suppressed to reach green), consistent with the `DEC-101` disclosure posture for `GO-2026-7038`.
- Blind-host credential brokering stays explicit in deployment form: the chart never injects host credentials into the data plane; credentialed connections still require a wired `BlindHostCredentialBroker` `Config.PolicyResolver` in the application config, and unwired paths remain quarantined.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values in logs, values files, or SBOMs.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `DEC-102` (TEEP-04 formal acceptance; archived `RR-T04-REV-01` preserved), `DEC-103` (TEEP-05 planning authorization), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (`TP-IMP-0108` lock record excepted only at its own execution).

## 6. Verification Matrix & Prove-It Test Plan

- Chart proof: `helm lint deploy/helm/tanpopo` and `helm template tanpopo deploy/helm/tanpopo` render clean on `linux/amd64` and `linux/arm64` value sets; rendered-manifest assertions prove the `--admin-listen` Service/NetworkPolicy split, the preStop drain hook, non-root UID, dropped capabilities, read-only rootfs, and least-scope 5-role secret bindings (a fixture that folds the admin port into the data-plane Service must fail the assertion).
- Image proof: `deploy/docker/` builds both architectures rootless; the images run the binary's version/health surface inside the rootless sandbox, and a fixture adding a capability or root user fails the image assertion.
- FIPS proof: the `GOFIPS140=v1.0.0` target builds with `CGO_ENABLED=0`, its startup self-test passes on the certified module, and a deliberately broken module fixture makes the binary exit non-zero refusing to serve.
- Supply-chain proof: `.github/workflows/release-dry-run.yml` produces CycloneDX SBOMs and Cosign dry-run attestations for every artifact, verifies them back, and creates `0` tags/releases; `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run` still halts fail-closed at `GATE-REL-07`.
- Owned acceptance criteria: `AC-097-01`, `AC-097-02`, `AC-097-03` (3, frontmatter `ac_ids`). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). This unit delivers deployment artifacts; vector certification remains with their implementing units and `TP-IMP-0111`.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change.
- Negative cases (admin port on the data-plane Service, root user, missing secret binding, failed FIPS self-test, unsigned artifact) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-003` | Implementing owner for this residual risk (production deployment hardening); preserved status unchanged until live chart/image/pipeline evidence is recorded at this unit |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate, recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependency satisfied (`TP-IMP-0056`); Wave `W0` entry gate met; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `1` (`FEAT-097`), AC `3`, CTV `0`, errors `0`, obligations `1` mapped in §7).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass; dry-run pipeline attests `0` tags and `0` releases.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution; obligations in §7 remain open at preserved status.

**Rollback:** Revert the chart/image/pipeline commit as a whole on `develop`: the previous chart version re-renders, the `tanpopo-fips` target disappears (the default artifact was never altered by it), and `TP-IMP-0058` re-locks because its W0 exit evidence depended on this unit's artifacts. No production data migration is involved, so no reverse migration exists.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
