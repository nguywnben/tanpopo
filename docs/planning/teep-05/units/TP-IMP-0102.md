---
unit_id: "TP-IMP-0102"
wave: "W5"
title: "Dual-Engine Break-Glass CLI, Verified Backup/PITR Restore Drill Runner (ADR-CAND-16/27) & Sovereign Cell-Based Multi-Region Data Planes + Regional Budget Envelopes (ADR-CAND-22/26B)"
status: PLANNED_UNSTARTED
owner_role: "Platform & Release"
secondary_roles:
  - "Software Engineer"
size: "L"
review_tier: "REQUIRES_STRONG_REVIEW"
dependencies:
  - "TP-IMP-0084"
  - "TP-IMP-0101"
features:
  - "FEAT-096"
  - "FEAT-138"
domains:
  - "DOM-16"
  - "DOM-23"
br_ids:
  - "BR-096-01"
  - "BR-096-02"
  - "BR-096-03"
  - "BR-138-01"
  - "BR-138-02"
  - "BR-138-03"
brule_ids:
  - "BRULE-017"
  - "BRULE-019"
  - "BRULE-020"
  - "BRULE-025"
  - "BRULE-029"
  - "BRULE-032"
  - "BRULE-033"
  - "BRULE-034"
  - "BRULE-035"
  - "BRULE-049"
  - "BRULE-055"
  - "BRULE-058"
  - "BRULE-060"
ac_ids:
  - "AC-096-01"
  - "AC-096-02"
  - "AC-096-03"
  - "AC-096-04"
  - "AC-138-01"
  - "AC-138-02"
  - "AC-138-03"
lifecycle_ids:
  - "LC-21"
adr_ids:
  - "ADR-CAND-16"
  - "ADR-CAND-22"
  - "ADR-CAND-26B"
  - "ADR-CAND-27"
strategic_decision_ids:
  - "DEC-CAND-01"
  - "DEC-CAND-02"
  - "DEC-CAND-19"
arch_ids:
  - "ARCH-002"
  - "ARCH-006"
  - "ARCH-010"
  - "ARCH-011"
  - "ARCH-012"
nfr_ids:
  - "NFR-008"
inn_ids: []
direct_sql_tables:
  - "backup_verification_runs"
  - "budget_lease_allocations"
  - "regional_cells"
  - "tombstone_witness_entries"
migration_steps: []
ctv_ids: []
error_codes: []
obligations:
  - "RR-015"
  - "RR-016"
  - "RR-019"
  - "TENS-T03-01"
  - "TENS-T03-02"
target_paths:
  - "internal/ops/backup/"
  - "internal/ops/migrate/"
  - "internal/ops/cell/"
  - "internal/cli/admin/"
  - "internal/admin/http/cell_handlers.go"
  - "openapi/admin-v1.yaml"
production_runtime_verified: false
---

# `TP-IMP-0102` — Dual-Engine Break-Glass CLI, Verified Backup/PITR Restore Drill Runner (ADR-CAND-16/27) & Sovereign Cell-Based Multi-Region Data Planes + Regional Budget Envelopes (ADR-CAND-22/26B)

> **Status:** `PLANNED_UNSTARTED` · **Owner:** `Platform & Release` · **Wave:** `W5` · **Size:** `L` · **Review tier:** `REQUIRES_STRONG_REVIEW`
> **Epistemic state:** `production_runtime_verified: false` — planning this unit verifies nothing at runtime. `GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` (Wave `W5B` boundary) unless this unit is the Founder-gated lock itself.

## 1. Objective, Scope & Non-Goals

Implements `FEAT-096` (`DOM-16`) and `FEAT-138` (`DOM-23`): the dual-engine break-glass CLI (`--db` / `--pg-dsn`, `tanpopo db migrate-engine` with 129-table `pgx.CopyFrom` plus Witness Ed25519 parity), the automated `.tpop-pg.enc` PITR backup/restore drill runner writing immutable `backup_verification_runs` receipts (`RR-015`/`RR-016`), and Mode E Sovereign Regional Cells with signed cell snapshots, autonomous regional budget envelopes, and post-WAN-partition reconciliation (`RR-019`, `NFR-008`). This unit is also the program edge that carries the exact `W2->W5` cross-wave dependency (via `TP-IMP-0084`) alongside `W4->W5` (via `TP-IMP-0101`) in the ratified 10-edge wave DAG.

- Break-glass CLI: operator commands under `internal/cli/admin/` and `internal/ops/migrate/` that work against either engine identically — SQLite local file or PG16 DSN — including the cross-engine `migrate-engine` copy path for all 129 canonical tables with witness-chain Ed25519 parity verification (`tombstone_witness_entries` digests must match before and after the copy, or the operation fails and rolls back).
- Verified backup/PITR drills: `internal/ops/backup/` produces encrypted `.tpop-pg.enc` backups, runs scheduled restore drills into isolated target engines, and records every drill as an immutable `backup_verification_runs` receipt; a drill that cannot restore to the proven point-in-time fails closed and names the failing step — backup success without restore proof is never reported as success.
- Sovereign cells: `internal/ops/cell/` registers `regional_cells`, signs cell snapshots, enforces autonomous regional budget envelopes (`budget_lease_allocations` scoped per cell `region_id`), and reconciles diverged state after a WAN partition heals (last-writer-wins is prohibited for ledger/witness state; conflicts surface as reconciliation records under §4). Cell administration is exposed through `internal/admin/http/cell_handlers.go` and the `openapi/admin-v1.yaml` cell surface.
- Residency fence: a cell's data and budget envelopes never silently cross region boundaries; egress to another cell is an explicit, audited placement decision recorded on the cell snapshot.

- **Wave context:** Wave `W5` (Revisions, GitOps/IaC, Solution Packs, What-If, Blast-Radius, Chaos, Sovereign Cells & Fleet)
- **Secondary roles:** `Software Engineer`
- **Downstream units unlocked by this unit:** `TP-IMP-0104`

**Non-goals and explicit exclusions:**

- No production implementation in TEEP-05: this specification plans the unit; executing it requires the post-TEEP-05 implementation program and its own writer grant.
- No restore against a shared or production engine during drills: every drill target is an isolated engine instance, and a drill receipt records the isolated target identity.
- No ledger semantics changes: budget envelopes consume the FinOps lease model from `TP-IMP-0071` as-is; this unit scopes leases per region, it does not redefine lease conservation.
- Downstream reservations: `TP-IMP-0104` (immutable revisions/GitOps) must not start until this unit's exit criteria (§8) are met.

## 2. Normative Contract & Architecture Bindings

| Class | Owned IDs |
|---|---|
| Features (`FEAT-*`) | `FEAT-096`, `FEAT-138` |
| Domains (`DOM-*`) | `DOM-16`, `DOM-23` |
| Business requirements (`BR-*`) | `BR-096-01`, `BR-096-02`, `BR-096-03`, `BR-138-01`, `BR-138-02`, `BR-138-03` |
| Business rules (`BRULE-*`) | `BRULE-017`, `BRULE-019`, `BRULE-020`, `BRULE-025`, `BRULE-029`, `BRULE-032`, `BRULE-033`, `BRULE-034`, `BRULE-035`, `BRULE-049`, `BRULE-055`, `BRULE-058`, `BRULE-060` |
| Acceptance criteria (`AC-*`) | `AC-096-01`, `AC-096-02`, `AC-096-03`, `AC-096-04`, `AC-138-01`, `AC-138-02`, `AC-138-03` |
| Lifecycles (`LC-*`) | `LC-21` |
| Ratified ADRs (`ADR-CAND-*`) | `ADR-CAND-16`, `ADR-CAND-22`, `ADR-CAND-26B`, `ADR-CAND-27` |
| Strategic decisions (`DEC-CAND-*`) | `DEC-CAND-01`, `DEC-CAND-02`, `DEC-CAND-19` |
| Architecture enablers (`ARCH-*`) | `ARCH-002`, `ARCH-006`, `ARCH-010`, `ARCH-011`, `ARCH-012` |
| Non-functional requirements (`NFR-*`) | `NFR-008` |
| Innovations (`INN-*`) | — (none owned by this unit) |
| Conformance vectors (`CTV-*`) | — (none owned by this unit) |
| Canonical errors | — (none owned by this unit) |
| Assurance obligations | `RR-015`, `RR-016`, `RR-019`, `TENS-T03-01`, `TENS-T03-02` |

**Frozen normative sources (read-only; TEEP-05 never edits them):**

- Specification index [00-SPECIFICATION-INDEX.md](../../../teep/04-specifications/00-SPECIFICATION-INDEX.md) and traceability register [specification-traceability-matrix.json](../../../teep/04-specifications/data/specification-traceability-matrix.json) (153 FEAT · 26 DOM · 419 BR · 60 BRULE · 480 AC · 22 LC · 15 ADR · 13 DEC · 18 ARCH · 18 NFR · 12 INN · 129 SQL).
- Conformance register [conformance-test-vectors.json](../../../teep/04-specifications/data/conformance-test-vectors.json) (61 `CTV-*`), acceptance register [specification-acceptance-criteria.json](../../../teep/04-specifications/data/specification-acceptance-criteria.json) (480 `AC-*`), assurance ledger [residual-risks-and-assurance-ledger.json](../../../teep/04-specifications/data/residual-risks-and-assurance-ledger.json) (106 items: 105 open/blocked + archived `RR-T04-REV-01`), and canonical errors [canonical-error-catalog.json](../../../teep/04-specifications/data/canonical-error-catalog.json) (78).
- Wave DAG proof: [milestone-dependency-architecture.json](../../../teep/03-architecture/data/milestone-dependency-architecture.json) (exact 10/10 cross-wave edges) and program proof [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md).
- Wave migration/rollback sequencing: [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](../02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md); verification strategy in [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](../04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md).
- Repository quality bar: `CONSTRAINTS.md` (never weakened to make a change pass) and governance [decisions.md](../../../governance/decisions.md) / [execution-baseline.md](../../../governance/execution-baseline.md).
- This unit's dependencies (frontmatter `dependencies`: `TP-IMP-0084`, `TP-IMP-0101`) are the only entry prerequisites; wave `W5` entry follows the exact 10-edge TEEP-03 wave DAG (see [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](../03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)).

## 3. Exact Repository Delta & File Ownership

Delivery paths are owned exactly as listed in frontmatter `target_paths` (the machine-readable SSOT). This unit may create or modify only these paths plus their directly-imported test siblings; every other path belongs to another unit.

| # | Target path |
|---|---|
| 1 | `internal/ops/backup/` |
| 2 | `internal/ops/migrate/` |
| 3 | `internal/ops/cell/` |
| 4 | `internal/cli/admin/` |
| 5 | `internal/admin/http/cell_handlers.go` |
| 6 | `openapi/admin-v1.yaml` |

- The break-glass CLI is an operator surface, not a second serving plane: it reuses the storage port and definer functions of `TP-IMP-0050`/`TP-IMP-0051` and may not invent a privileged backdoor path around FORCE RLS.
- `openapi/admin-v1.yaml` changes are confined to the cell/backup admin surface; OpenAPI == router parity (`--openapi-router-parity`, active since `TP-IMP-0048`) must stay green on every commit.
- No production UI is delivered by this unit, so the `web/console/src/i18n/` + `internal/webui/dist/` production-UI ownership rule does not attach; any later console surface for cells is owned by its console unit with the Stage 3 enrichment recorded there.

## 4. Data, State Machine & Invariant Rules

**Direct SQL tables owned (4):** `backup_verification_runs`, `budget_lease_allocations`, `regional_cells`, `tombstone_witness_entries`.

**Domain-scoped tables consumed (10):** `backup_verification_runs`, `cluster_nodes`, `data_classification_policies`, `distributed_leases`, `hpke_debug_capsules`, `legal_hold_custodians`, `legal_hold_matters`, `regional_cells`, `subject_privacy_salts`, `tombstone_witness_entries`. Creation is owned by `TP-IMP-0050`/`TP-IMP-0051`; this unit reads/writes only through the storage port under the 5-role PG16 FORCE RLS model, and its `direct_sql_tables` above are the tables whose row semantics this unit owns.

**Lifecycle state machines:** `LC-21` — transitions follow the frozen lifecycle register exactly; illegal transitions fail closed.

**Canonical errors owned:** none. Denials and failures must match the frozen canonical-error catalog exactly (owned by their implementing units); a mismatched code fails this unit's gate evidence.

- Money is integer `Uint128Pico`/`Int128Pico` only: regional budget envelopes and lease allocations carry zero binary/decimal floating point (`--finops-no-float` gate), and a cell envelope can never authorize spend beyond its signed snapshot.
- Witness parity invariant: `migrate-engine` copies are accepted only when pre/post `tombstone_witness_entries` Ed25519 digests match exactly across engines; any mismatch aborts the copy and leaves both engines untouched.
- Receipt immutability: `backup_verification_runs` rows are append-only evidence (backup identity, restore target, point-in-time proven, digests, verdict); a failed drill still writes its receipt — absence of a receipt is itself a drill failure.
- Partition invariant: during a WAN partition each cell keeps serving only inside its signed regional envelope; on heal, divergent ledger/witness state reconciles through recorded reconciliation entries (epoch-fenced, `TP-IMP-0071` semantics), never through silent overwrite.
- `production_runtime_verified` stays `false` for every table and scenario here until the W6 certification unit (`TP-IMP-0111`) runs live evidence; at TEEP-05 exit the count remains `0/61` CTV and `0/480` AC.

## 5. Security, Trust Boundary & Failure Modes

- Break-glass is credentialed, audited, and narrow: CLI operations require operator credentials bound to the 5-role model, every invocation is recorded, and the CLI gains no path that bypasses FORCE RLS, definer scoping, or tenant isolation — dual-engine parity is a correctness property, never a privilege escalation.
- Backups are encrypted at rest (`.tpop-pg.enc`) with keys held outside the backup artifact; restore drills verify decryption, digest parity, and witness continuity before reporting the proven point-in-time, and a drill that fails any check records its receipt as failed — never as passed-with-warnings.
- Cell snapshots are signed; an unsigned or stale snapshot cannot widen a regional envelope, and snapshot verification failure fails closed (the cell stays in its last signed envelope).
- Fail closed: write-ahead-log gaps, digest mismatches, envelope breaches, and unreconciled divergence all deny the operation; no partial-success semantics in copy, restore, or reconcile paths.
- All egress routes through injected SSRF-guarded clients (`CONSTRAINTS.md` floor); no `http.DefaultClient`/`Transport` defaults, no secret values (DSNs, keys, tokens) in logs, receipts, or evidence artifacts.
- Blind-host credential brokering stays explicit: credentialed connections require a wired `BlindHostCredentialBroker` `Config.PolicyResolver`; unwired paths are quarantined, never direct — including operator tooling paths.
- Governance invariants: `DEC-099` (develop-only writer), `DEC-100` (git identity), `DEC-101` (frozen production baseline; only the scoped security-maintenance exception), `DEC-102` (TEEP-04 formal acceptance; archived `RR-T04-REV-01` preserved), `DEC-103` (TEEP-05 planning authorization), `GATE-REL-07` `BLOCKED`, `visual_identity_locked: false` until Wave `W5B` (`TP-IMP-0108` lock record excepted only at its own execution).

## 6. Verification Matrix & Prove-It Test Plan

- Cross-engine copy proof: `tanpopo db migrate-engine` copies a 129-table fixture SQLite -> PG16 and PG16 -> SQLite with `pgx.CopyFrom`; row counts and `tombstone_witness_entries` Ed25519 digests match pre/post, and a corrupted-digest fixture aborts with both engines untouched.
- Backup/PITR proof: `go test ./internal/ops/backup/ -run TestRestoreDrill -count=1` produces a `.tpop-pg.enc` backup, restores it into an isolated engine, and writes the `backup_verification_runs` receipt; a tampered-backup fixture fails the drill and still writes a failed receipt.
- Cell proof: sign/verify cell snapshots, enforce regional envelopes against `budget_lease_allocations` (over-envelope allocation denies), and run the WAN-partition drill (partition -> divergent writes inside envelopes -> heal -> reconciliation entries recorded, ledger conservation intact) mirroring the `NFR-008` evidence later re-run at `TP-IMP-0107`.
- CLI/admin proof: break-glass commands deny unauthenticated and under-privileged callers, record every invocation, and the `cell_handlers.go` surface matches `openapi/admin-v1.yaml` under `--openapi-router-parity`.
- Owned acceptance criteria: `AC-096-01`, `AC-096-02`, `AC-096-03`, `AC-096-04`, `AC-138-01`, `AC-138-02`, `AC-138-03` (7, frontmatter `ac_ids`). Each remains `PLANNED` at TEEP-05 exit; runtime proof distinguishes `PLANNED` from `VERIFIED_IN_PRODUCTION_RUNTIME`, and only `TP-IMP-0111` (W6) may claim the latter.
- Owned conformance vectors: 0 (`CTV-*` in frontmatter). Vector certification remains with their implementing units and `TP-IMP-0111`; this unit's drills are operational evidence, not vector claims.
- Mandatory local matrix for this unit's implementation PR: `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`, `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart`, `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`, plus `TANPOPO_TEST_HERMETIC=1 go test ./...` and `-race` on Linux/macOS where Go/SQL/contracts change, with `--db-parity` green (activated at `TP-IMP-0051`).
- Negative cases (digest mismatch, tampered backup, over-envelope allocation, unsigned snapshot, unauthenticated break-glass) are first-class: every case above names its denying oracle, and a case that cannot deny is recorded as unevidenced, never as passed.

## 7. Assurance Obligation & Defect Closure Mapping

| Obligation | Mapping (never closure) |
|---|---|
| `RR-015` | Implementing owner for the verified-restore drill slice of this risk; preserved status unchanged until live drill receipts are recorded at this unit |
| `RR-016` | Implementing owner for the PITR point-in-time proof slice of this risk; preserved status unchanged until live drill receipts are recorded at this unit |
| `RR-019` | Implementing owner for the sovereign-cell partition/reconciliation slice of this risk; preserved status unchanged until live partition-drill evidence is recorded at this unit |
| `TENS-T03-01` | Implementing owner for the regional-envelope trade-off slice; preserved status unchanged until live evidence is recorded |
| `TENS-T03-02` | Implementing owner for the cell-custody trade-off slice; preserved status unchanged until live evidence is recorded |

- Mapping is not closure: planning or implementing against an obligation changes nothing about its preserved status. Historical `RR-T04-REV-01` stays `CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE` as an archived record owned by no TEEP-05 unit.
- Premature closures at TEEP-05 exit: `0`. Runtime-verified counts stay `0/61` CTV and `0/480` AC. Any future status change requires live evidence at the certifying gate (`TP-IMP-0107` for W5 evidence), recorded at execution time.

## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate

**Entry criteria:** dependencies satisfied (`TP-IMP-0084`, `TP-IMP-0101`); Wave `W5` entry gates met on both the `W2->W5` and `W4->W5` edges; implementer has read §2 sources and `CONSTRAINTS.md`.

**Exit criteria (Definition of Done):**

1. All frontmatter inventories implemented exactly (features `2`, AC `7`, CTV `0`, errors `0`, obligations `5` mapped in §7).
2. §6 verification matrix green locally and in CI at the required review tier; no validator, check, or acceptance criterion weakened to pass.
3. Independent review recorded at tier `REQUIRES_STRONG_REVIEW` before merge to `develop`.
4. `production_runtime_verified` remains `false` in evidence until live execution; obligations in §7 remain open at preserved status.

**Rollback:** Revert the unit's commits on `develop`: break-glass/cell code and the admin surface disappear together, `TP-IMP-0104` re-locks, and existing `backup_verification_runs` receipts remain as historical evidence (append-only rows are never deleted by a rollback). No canonical migration is introduced by this unit, so no reverse migration exists; cross-engine copies already performed are undone only by an explicit operator restore drill, never by the revert.

**Review gate:** `REQUIRES_STRONG_REVIEW` — implementing agent is separated from the independent `code-reviewer` / `security-auditor` passes; `GATE-REL-07` stays `BLOCKED` regardless of this unit's verdict.
