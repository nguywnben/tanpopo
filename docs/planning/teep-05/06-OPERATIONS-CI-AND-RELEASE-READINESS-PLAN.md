# Tanpopo — TEEP-05 — Operations, CI & Release-Readiness Plan

| Attribute | Value |
|---|---|
| Document | `06` |
| Status | `PLANNED_UNSTARTED` (planning artifact; no production implementation) |
| Parent issue | `PAND-69` (`01a26e2f-15e8-7946-97ab-4e1bfb04ca76`) · Stage 5 (`PAND-73`) |
| Author (Stage 5) | Platform & Release (`ecebccba-4009-40ec-805d-e35bb8a89616`) |
| Verified baseline | `784a0c8e6f98ce467b1d809bec3e9aad6a0d2207` (accepted integration baseline; Stage 2 local commit `c0fec2b8b4d4c47ee21bbac30761153a6b0e62c8`, Stage 3 `ff30bca4b3d7b763a4e3ea6304cd5f12576e6ac9`, Stage 4 `c40e10f262308f719e3fc355a1898cac01b91fe3`, all on `develop`, unpushed at Stage 5 entry) |
| Blueprint | `TEEP-05-STAGE-1-ARCHITECTURE-BLUEPRINT-V2` (Product Architect Stage 1 package on `PAND-69`), §9 Stage 5 |
| Epistemic state | `production_runtime_verified: false` · `0/61` CTV and `0/480` AC runtime-verified · `GATE-REL-07: BLOCKED` · `visual_identity_locked: false` |

## 1. Purpose and authority

This document is the Stage 5 operations, CI, and release-readiness plan for the 67-unit TEEP-05 program (`TP-IMP-0048..TP-IMP-0114`): it owns the CI topology and staged gate activation, the operations surface (deployment, backup/restore drills, sovereign cells, fleet/DR rehearsals), the deterministic register generation contract, the governance/navigation sync, and the terminal release-readiness boundary. It is a planning artifact: it authorizes no production code change, no deployment, and no release.

- **Authority:** Founder authorization on `PAND-69` for TEEP-05 *planning and work-unit decomposition only*, recorded as `DEC-103`, following formal TEEP-04 acceptance under `DEC-102`. Executing any unit below requires the post-TEEP-05 implementation program and its own writer grant.
- **Companions:** [01-BASELINE-EVOLUTION-AND-RECONCILIATION.md](./01-BASELINE-EVOLUTION-AND-RECONCILIATION.md) (placement law), [02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md](./02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md) (waves, staged activation order), [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md) (DAG proof), [04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md](./04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md) (validator contract §6), and [05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md](./05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md) (TDS/W5B boundary). Program entry point: [00-IMPLEMENTATION-PROGRAM-INDEX.md](./00-IMPLEMENTATION-PROGRAM-INDEX.md).
- **Platform-owned units:** [`TP-IMP-0048`](./units/TP-IMP-0048.md) (W0 entry gate), [`TP-IMP-0057`](./units/TP-IMP-0057.md) (Helm/OCI/FIPS), [`TP-IMP-0102`](./units/TP-IMP-0102.md) (break-glass/backup/cells), [`TP-IMP-0105`](./units/TP-IMP-0105.md) (external IaC modules), [`TP-IMP-0113`](./units/TP-IMP-0113.md) (portal sync + DR rehearsals), and [`TP-IMP-0114`](./units/TP-IMP-0114.md) (GA dossier + terminal gate) — completing the 67/67 inventory (47 Software Engineer · 5 Frontend Engineer · 9 QA & Debugger · 6 Platform & Release).
- **Epistemic boundary:** planning operations and release machinery verifies nothing at runtime. `0/61` CTV and `0/480` AC stay unverified, every obligation keeps its preserved status, `visual_identity_locked` stays `false` in all planning artifacts, and `GATE-REL-07` stays `BLOCKED`.

## 2. Placement law and program shape (restated for operators)

All TEEP-05 artifacts live under `docs/planning/teep-05/` and nowhere else. This is a hard CI coexistence constraint, not a preference: the frozen TEEP-04 validator pins `docs/planning/units/` to exactly 47 RC9 files and `docs/teep/**/*.md` to exactly 140 files / 1456 links, so any TEEP-05 file placed in either tree (or any weakening of those validators) breaks Stage 2 CI irreversibly under the no-force-push ruleset on `develop`. Stage 5 therefore changes zero bytes under `docs/teep/01..04/` and `docs/planning/units/`; its only out-of-tree touches are the governance/navigation sync (§7) and the CI wiring (§3).

Program shape (proof in [03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md](./03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md)): 8 waves (`W0..W6` including `W5B`), 67 units, 108 dependency edges total (107 in-program plus the single external RC9 edge), exact 10/10 cross-wave parity with the ratified TEEP-03 milestone DAG, and a 41-unit critical path ending at `TP-IMP-0114`. The machine-readable form of this shape is generated, never hand-maintained (§6).

## 3. CI topology and staged gate activation

The pipeline keeps its three job stages; Stage 5 wires the TEEP-05 planning validator into **Stage 2 only** (`.github/workflows/ci.yml`, job `stage2-dual-db-postgres`), for two mechanical reasons: Stage 0 uses a depth-1 shallow checkout that cannot audit the identity range or the frozen-corpus diff, and Stage 2 already checks out with `fetch-depth: 0` and runs the TEEP-04 validators with `PYTHONDONTWRITEBYTECODE: "1"`. The wired step is:

```bash
PYTHONDONTWRITEBYTECODE=1 python3 docs/planning/teep-05/validation/validate_teep05.py
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest docs/planning/teep-05/validation/test_validate_teep05.py
```

Both steps run unconditionally on every Stage 2 execution (no `continue-on-error`, no path filters): a planning-package regression must be exactly as visible as a code regression. LF-only endings for `ci.yml` itself are enforced by the TEEP-04 consistency CRLF scan, which already covers this file.

Staged production-gate activation (owned by the implementation units, restated here so operators see the whole ladder):

| Gate | Activates at | Before activation |
|---|---|---|
| `--finops-no-float` | `TP-IMP-0048` | reports staged-inactive |
| `--openapi-router-parity` | `TP-IMP-0048` (progressive per-wave promotion) | n/a (active from entry) |
| `--db-parity` | `TP-IMP-0051` (129 expand-only tables + 5-role RLS live) | reports staged-inactive |
| `--tds-boundaries` | `TP-IMP-0055` (TDS facade exists, before first W0 UI) | reports staged-inactive |
| `validate_teep05.py` | wired by Stage 5 into CI Stage 2 (this planning package) | local runs only |

The ladder's invariant: no commit between `TP-IMP-0048` and W5B is red by construction — a gate activates only with the unit that makes it passable, and an inactive staged gate says so explicitly instead of reporting a vacuous green.

## 4. Operations surface (planned)

- **Deployment:** role-split Helm chart, multi-arch rootless OCI images, and the optional `GOFIPS140=v1.0.0` artifact (`TP-IMP-0057`); the `--admin-listen` management plane is a separately policed Service/NetworkPolicy boundary from `TP-IMP-0056`, and the release dry-run pipeline (SBOM + Cosign attestation) publishes nothing.
- **Backup/restore:** break-glass dual-engine CLI with 129-table copy + witness-Ed25519 parity, and `.tpop-pg.enc` PITR restore drills writing immutable `backup_verification_runs` receipts (`TP-IMP-0102`); a backup without a passed restore drill is never reported as success.
- **Sovereign cells:** signed per-region snapshots, autonomous regional budget envelopes, and epoch-fenced post-partition reconciliation (`TP-IMP-0102`, `NFR-008` evidence re-run at the W5 gate `TP-IMP-0107`).
- **External IaC:** Terraform/OpenTofu provider and optional Kubernetes operator as standalone modules consuming only the published OpenAPI surface with `If-Match` guards (`TP-IMP-0105`); the root module graph gains zero dependencies.
- **Recovery rehearsals:** timed N-1 upgrade and `DR-01..04` drills with an under-60-second canary rollback budget (`TP-IMP-0113`); overruns are recorded failures routed to owning units — budgets are never edited to fit observed timings.
- **Fleet/update operations:** offline-default update center, signed advisory feed, and courier/air-gap distribution (`TP-IMP-0106`) operate under the same fail-closed, append-only receipt discipline as backup drills.

## 5. Release-readiness boundary

Nothing in this program changes release status. `GATE-REL-07` remains `BLOCKED` at every gate, including after W6 certification executes: the GA dossier (`TP-IMP-0114`) assembles evidence for a future human signing ceremony and proves the publish path still refuses (`403 human_release_approval_required`, exit `4`) without a recorded Founder authorization in the governance record. `RR-002` (authorized live paid-provider smoke scope) and `RR-006` (human offline signing ceremony) are documented as binding policy; neither is executed by planning. Pre-publish machinery runs dry-run only (`--mode dry-run`, `GATE-REL-01..06` evaluated) throughout TEEP-05. `0` tags, `0` releases, and `0` merges into `main` are the required terminal counts for this stage; integration happens later, only via the unmerged-PR stage, independent reviews, and explicit Founder authorization under `DEC-099`.

## 6. Deterministic registers (generated, never hand-edited)

Stage 5 generates the following from the 67 finalized unit frontmatters (LF-only, sorted, byte-stable across re-runs). Hand-editing any generated file is a review-blocking defect; regeneration must be a no-op diff.

| Artifact | Content (SSOT = unit frontmatter) |
|---|---|
| [00-IMPLEMENTATION-PROGRAM-INDEX.md](./00-IMPLEMENTATION-PROGRAM-INDEX.md) | Program index: wave table, 67-unit adjacency table with links, register pointers, verification entry points |
| [data/work-units-registry.json](./data/work-units-registry.json) + `.csv` | One row per unit carrying the full frontmatter inventory; the validator's `REGISTRY` check pins `{unit_id, wave, title, owner_role, status, production_runtime_verified, dependencies}` equality plus the CSV `unit_id` set |
| [data/wave-dependency-dag.json](./data/wave-dependency-dag.json) + `.csv` | Wave list with `depends_on`/exit gates, the 107 in-program edges (from/to unit and wave, cross-wave flag), the exact 10 cross-wave edges, and the single external RC9 edge (`TP-IMP-0048 -> TP-IMP-0046`) — 108 edges total |
| [data/bidirectional-traceability.json](./data/bidirectional-traceability.json) + `.csv` | Per-class ID -> owning-units maps (features, domains, BR, BRULE, AC, LC, ADR, DEC, ARCH, NFR, INN, SQL tables, canonical errors, CTVs, obligations) with frozen totals |
| [data/assurance-obligation-closure-plan.json](./data/assurance-obligation-closure-plan.json) + `.csv` | Per-obligation plan rows: preserved status from the frozen ledger, mapped units, certifying gate, and the evidence required before any future status change — a plan, with `0` closures effected |
| [data/validation-summary.json](./data/validation-summary.json) | Recorded validator + check-matrix outcome for the frozen `SHA_1` (finding count `0`, coverage counts, identity-audit range) |

Generation is a pure function of the 67 frontmatters plus the frozen registers: same input tree, same bytes. The validator (`REGISTRY`, doc 04 §6 item 16) fails closed on any drift between registers and frontmatter, which is what makes hand-edits detectable in CI Stage 2.

## 7. Stage 5 execution protocol (this stage)

1. **Author the remainder:** this document, the 6 Platform unit specs, generated registers + index (§6), governance sync (`DEC-103` record in `docs/governance/decisions.md`; status sync in `docs/governance/execution-baseline.md`, `AGENTS.md` preserving all six verbatim markers, the top banner of `docs/planning/implementation-index.md`, and `docs/README.md`), and the Stage 2 CI wiring (§3).
2. **Full local check matrix, all green or no push:** TEEP-05 validator + its mutation suite; TEEP-04 consistency + e2e suites; `validate_teep04.py --check-summary-sync` in the PG16 CI-equivalent environment; `check.go --all`; `check_drift.go --skip-quickstart`; `pre_publish_check.go --mode dry-run`; hermetic Go tests (and `-race` where Go/SQL/contracts changed — Stage 5 changes no Go code, so the race suite is run for the record if the host supports it).
3. **Identity audit before push:** `git log --no-merges --format='%H | %an <%ae> | %cn <%ce>' 032e7d5d..HEAD` must show 100% `DEC-100` identity (`Nguyễn Công Ben <nben940665@gmail.com>`) for author and committer on every commit — irreversible once pushed under the no-force-push ruleset, so a single wrong identity stops the stage for remediation before any push.
4. **Exactly one push:** `git push origin develop` producing immutable `SHA_1`, with a clean tree (Multica runtime sidecars never staged; the pre-commit guard enforces this locally). No force-push, no auxiliary branches, no tags.
5. **Hand-off:** `SHA_1` + check-matrix evidence to the serialized read-only Stage 6 (Code Reviewer) and Stage 7 (Security Auditor) reviews against the exact SHA; a blocking verdict enters the conditional remediation stage and both reviews re-run fresh on the new SHA before any PR stage.

## 8. Reservations and open hand-offs

- **Founder acceptance pending:** this package is complete at `SHA_1` only as an *assembled, machine-verified planning package*. TEEP-05 formal acceptance is a separate Founder decision after Stage 6/7 reviews and the unmerged-PR CI collection; nothing here starts Wave `W0` implementation (`TP-IMP-0048` execution needs its own post-acceptance writer grant).
- **PG16 environment carry-forward:** full `validate_teep04.py` execution needs the PG16 CI-equivalent environment (Stages 2–4 recorded a PG18-only host); §7 step 2 requires it, and any host that cannot provide it records the affected checks as unevidenced rather than passed.
- **Blueprint parity is reviewer-checked:** the Stage 1 blueprint JSON is a Multica attachment, not a repository artifact; the validator's oracles are the frozen registers plus docs `01`–`05`. Independent Stage 6/7 reviews compare frontmatter against the blueprint attachment directly, including the six Platform units authored here.
- **No premature closure:** `0/61` CTV and `0/480` AC runtime-verified, `0` obligations change status at `SHA_1`, the archived `RR-T04-REV-01` record is preserved untouched, `visual_identity_locked: false` holds program-wide (sole lock path is the future Founder-gated `TP-IMP-0108` record), and `GATE-REL-07` remains `BLOCKED`.
