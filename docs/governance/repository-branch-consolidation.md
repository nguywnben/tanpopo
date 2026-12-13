# Repository Consolidation Record (`DEC-098`) & Protected `main` / `develop` Workflow (`DEC-099`)

- **Active Workflow Governance Record:** `DEC-099` ([`decisions.md`](./decisions.md) — **supersedes `DEC-098`'s branch policy**)
- **Historical Consolidation Record:** `DEC-098` ([`decisions.md`](./decisions.md) — **consolidation & commit reachability preserved permanently**)
- **Effective Date:** `2026-12-01`
- **Protected Integration Baseline:** `main` (`origin/main` — **protected accepted baseline; zero direct commits or pushes**)
- **Sole Active Development Branch:** `develop` (`origin/develop` — **created from verified `main` at `4fc41ce99a382ea75dcc45ea4a8d686c95cc374c`**)
- **Archival DAG Anchor Commit:** `d499b5b8e913e2cec847aa8d954aa44cda299101` (`-s ours` merge commit preserving `100%` reachability of all divergent historical QA & signing evidence branches with `0` working-tree diff against `9baa8ca6adb5e2a94a4d16a88bb872bd5aef8bdb`)

---

> **DEC-106 Policy Amendment (`TP-IMP-0050` onward):** `pand-*` slice branches off `develop`, merged into `develop` with `--no-ff --delete-branch`, supersede Rule 2's *"0 temporary branches"* and Rule 3's *"single-writer on `develop`"* from `TP-IMP-0050` onward, while `develop` and `main` themselves remain permanent (`delete_branch_on_merge=false` at repo level) and Ruleset `#28474043` pins explicitly to `refs/heads/main`.

## 1. Authoritative Protected Two-Branch Workflow Rules (`DEC-099`)

> **Policy Supersession Note:** `DEC-098` (`4fc41ce99a382ea75dcc45ea4a8d686c95cc374c`) consolidated all `14` historical branches onto `main` and briefly established a single-`main` policy. **`DEC-099` supersedes `DEC-098`'s single-`main` branch policy** with the permanent protected `main` + `develop` workflow below while preserving `100%` of `DEC-098`'s repository consolidation, frozen baselines, and historical evidence reachability.

All human contributors and AI agents operating in `https://github.com/nguywnben/tanpopo` **MUST** follow these eight rules:

1. **Protected Integration Baseline (`main`):** `main` (`refs/heads/main` tracking `origin/main`) is the **protected, accepted integration baseline**. Never commit or push directly to `main`.
2. **Sole Active Development Branch (`develop`):** `develop` (`refs/heads/develop` tracking `origin/develop`) is the **only** active working branch. All future agents perform implementation, planning, specification, documentation, and remediation work exclusively on `develop`. Never create or push `feature/*`, `fix/*`, `planning/*`, `qa/*`, `signing/*`, or temporary working branches.
3. **Single-Writer Coordination on `develop`:** Only one active writer may advance `develop` at any time. Before starting work and before every push, run `git fetch origin` and verify local `develop` is strictly fast-forward aligned with both `origin/develop` and `origin/main` (`git merge-base --is-ancestor origin/main develop`). Never accumulate overlapping unmerged workstreams on `develop`.
4. **Mandatory Pre-Push & Pre-PR Validation:** Run all applicable validation gates locally **before every push** to `origin/develop` and before opening or updating any Pull Request:
   - `CGO_ENABLED=0 go run ./scripts/ci/check.go --all`
   - `CGO_ENABLED=0 go run ./scripts/docs/check_drift.go --skip-quickstart` (or full `check_drift.go` when CLI/OpenAPI/docs change)
   - `CGO_ENABLED=0 go run ./scripts/release/pre_publish_check.go --mode dry-run`
   - When Go code or SQL/contracts change: `CGO_ENABLED=0 TANPOPO_TEST_HERMETIC=1 go test ./...` and `TANPOPO_TEST_HERMETIC=1 go test -race ./...`
   - When `web/console/` changes: `npm ci --ignore-scripts && npm run typecheck && npm run check:i18n && npm test && npm run build && npm run sync:embed` (plus `npx astryx doctor --built ../../internal/webui/dist`)
5. **Pull Request Integration via `--no-ff` Merge Commits Only:** Accepted checkpoints integrate from `develop` into `main` **exclusively through Pull Requests merged with a merge commit (`--no-ff` / `gh pr merge <N> --merge`)**, preserving every original commit and `40`-character SHA in `main`'s ancestry.
6. **Prohibited Operations (`Zero Squash / Rebase / Force-Push / Branch Deletion`):**
   - **Never** use squash merges (`--squash`) or rebase merges (`--rebase`).
   - **Never** rewrite published history (`git rebase`, `git commit --amend` after push) or force-push (`git push --force` / `--force-with-lease`) on `main` or `develop`.
   - **Never** delete `develop` locally or remotely (`never pass --delete-branch` on `gh pr merge`, and keep GitHub `delete_branch_on_merge = false`).
7. **Mandatory Post-Merge Fast-Forward Synchronization of `develop`:** Immediately after every approved Pull Request is merged into `main` via `--no-ff`, synchronize `develop` with `origin/main` strictly by fast-forward so `develop` incorporates the merge commit on `main` without diverging:
   ```bash
   git fetch origin
   git checkout develop
   git merge --ff-only origin/main
   git push origin develop
   ```
8. **Preserved Stage Gates, Independent Reviews, Explicit Founder Approval & Release Block:** Using `develop` → `main` Pull Requests does **not** relax any governance gate. Stage gates (`TEEP-03 — ARCHITECTURE REVIEW GATE`, `TEEP-04`, `TEEP-05`, `Gate G4`, `GATE-REL-07`), fresh-context independent adversarial reviews (`code-reviewer`, `security-auditor`), immutable commit SHA checkpoints, and explicit human Founder approval requirements remain `100%` mandatory. **Governance Reconciliation (`required_approving_review_count = 0`):** GitHub Ruleset `#28474043` configures `required_approving_review_count = 0` solely because GitHub prohibits self-approval on a single-owner personal repository (`nguywnben/tanpopo`). **`required_approving_review_count = 0` NEVER waives explicit Founder approval or independent agent review** — agents must **never** merge a Pull Request into `main` autonomously (`even when mergeStateStatus = CLEAN`) without explicit Founder authorization/delegation, and must **never** create Git tags or publish GitHub/OCI/npm releases (`GATE-REL-07` remains **`BLOCKED`**).

---

## 2. Preserved Historical Branch Tips & Immutable Checkpoint Ledger (`DEC-098`)

Every branch tip that existed prior to `DEC-098` repository consolidation remains **permanently reachable in both `main` and `develop`** (`git merge-base --is-ancestor <sha> main` and `git merge-base --is-ancestor <sha> develop` exit `0` for all `14` original branches plus consolidation commit `4fc41ce99a382ea75dcc45ea4a8d686c95cc374c`):

| Former Branch / Milestone | Original Tip Commit SHA (`40`-char) | Merge-Base with `ac9ae87a` | Unique Commits | Consolidation Strategy onto `main` | Preserved Content / Inspection Scope |
|---|---|---|---:|---|---|
| `main` *(Pre-TEEP Frozen Baseline)* | `ac9ae87a68f095203de82968ac5d08729e33a531` | `ac9ae87a68f0...` | `0` | First-parent ancestor of `main` | Unsigned RC9 (`BASELINE_STABLE`, `TP-IMP-0001..0046` `DONE`, `0047` `READY_FOR_GATE_REL_07` under `DEC-097`; `extensions/official/release-signatures.json` unactivated). |
| `develop` *(Pre-Consolidation)* | `ac9ae87a68f095203de82968ac5d08729e33a531` | `ac9ae87a68f0...` | `0` | Identical SHA to `ac9ae87a` (`re-branched from 4fc41ce9 under DEC-099`) | Exact same commit as pre-TEEP `main` (`PR #51`); active `develop` re-established from `4fc41ce99a382ea75dcc45ea4a8d686c95cc374c` under `DEC-099`. |
| `planning/teep-01-intelligence` | `a9f8467ddfd10f2a7962aae8f213e7f3277f2bdd` | `ac9ae87a68f0...` | `1` | Fast-forward linear chain (`docs/teep/01-intelligence/`) | Initial `TEEP-01` Product & Technology Intelligence package (`reconciled in f266695f`). |
| `planning/teep-02a-feature-catalog` | `164a2f751266257c1da7f2379dc90063fd1df2f2` | `ac9ae87a68f0...` | `3` | Fast-forward linear chain (`docs/teep/02-product/02a-feature-catalog/`) | Proposed Master Feature Catalog (`170` evaluated candidates across `26` domains). |
| `TEEP-02B` Scope Lock *(Milestone SHA)* | `1e64d87cc555c72ecf7d21412cadab9e07d78c3f` | `ac9ae87a68f0...` | `4` | Fast-forward linear chain (`docs/teep/02-product/02b-scope-lock/`) | Founder-approved `SCEN-E` Scope Lock (`153` `v1.0.0` features, `26` domains, `13` strategic decisions). |
| `planning/teep-02b-02c-product-requirements` | `d29ddd4da579e5a43b91ead012811b692eff60c7` | `ac9ae87a68f0...` | `6` | Fast-forward linear chain (`docs/teep/02-product/02c-business-analysis/`) | Accepted `TEEP-02C` Business Analysis remediation (`419` BRs, `60` BRULEs, `480` ACs; prior checkpoint `f36e952f`). |
| `planning/teep-03-architecture` | `9baa8ca6adb5e2a94a4d16a88bb872bd5aef8bdb` | `ac9ae87a68f0...` | `8` | Fast-forward linear chain (`docs/teep/03-architecture/`) | Remediated `TEEP-03` System Architecture, `7` spikes + reproducibility guide, `6` JSON measurements, & `15` `PROPOSED` ADRs (`prior checkpoint 7b35cdea`). |
| `qa/qa-001-handoff-cp65` | `d994f82128f0e78a4e7bb7dd4ecd705cee60d85f` | `a771311107c4...` | `1` | `-s ours` DAG parent (`d499b5b8`) | Historical `QA-001` CP65 handoff (`404` files under `qa/`; tree not imported into `main`). |
| `qa/qa-002-regression` | `1052ecb25a51e7ea94045946ede865ee062d4419` | `40bba5b55c2d...` | `109` | `-s ours` DAG parent (`d499b5b8`) | Historical `QA-002` regression campaign (`1,249` files under `qa-002/`). |
| `qa/qa-003-regression` | `a691f2480e54690e2d06d3082bb5e6068971d1fd` | `3423d4f523ef...` | `60` | `-s ours` DAG parent (`d499b5b8`) | Historical `QA-003` RC5 regression campaign (`721` files under `qa-003/`). |
| `qa/qa-004-regression` | `733787cde21d64e9e6acb7837c7843984e896b9b` | `2eb7f6f6e5ba...` | `135` | `-s ours` DAG parent (`d499b5b8`) | Historical `QA-004` RC6 regression campaign (`1,203` files under `qa-004/`). |
| `qa/qa-005-baseline-stabilization` | `5cfb12896b6cf0d81a1fdd82dd75ba5518f38b44` | `737079ddb847...` | `73` | `-s ours` DAG parent (`d499b5b8`) | Historical `QA-005` RC7 baseline stabilization campaign (`4,469` files under `qa-005/`). |
| `qa/qa-005-closeout-rc8` | `7073e2fecfdabf45f5a8d445d8d4b3b4c1f22889` | `3fb156bb51ab...` | `2` | Reachable parent of `5ee28dc0` (`d499b5b8`) | Historical `QA-005` RC8 closeout (`4,513` files under `qa-005/`). |
| `qa/qa-005-final-rc9` | `5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f` | `3fb156bb51ab...` | `3` | `-s ours` DAG parent (`d499b5b8`) | Authoritative historical `QA-005` Round 6 RC9 evidence (`4,543` files under `qa-005/`). |
| `signing/rc7-owner-manifest` | `7503607c2188e7a314d355864e813960244f6c15` | `737079ddb847...` | `1` | `-s ours` DAG parent (`d499b5b8`) | Historical RC7 owner adapter signature manifest (`preserved in Git DAG without activating signatures on main`). |
| `DEC-098` Consolidation Checkpoint | `4fc41ce99a382ea75dcc45ea4a8d686c95cc374c` | `ac9ae87a68f0...` | `10` | Base commit from which `develop` was created under `DEC-099` | Complete consolidated `main` baseline prior to `DEC-099` two-branch governance update. |

---

## 3. Read-Only Inspection of Historical Divergent Evidence (Zero Branch Creation)

To inspect historical QA or signing evidence without creating branches or modifying the working tree, read directly from the immutable commit SHAs above:

```bash
# List or read files from historical QA-005 Round 6 RC9 evidence
git ls-tree --name-only 5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f:qa-005/
git show 5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f:qa-005/BASELINE-ASSURANCE-REPORT.md

# Read historical RC7 signing manifest without activating it in extensions/official/
git show 7503607c2188e7a314d355864e813960244f6c15:extensions/official/release-signatures.json
```

---

## 4. Verified Live Repository Merge Settings & Active Branch Rulesets (`DEC-099`)

> **Enforcement Mechanism Note:** Branch protection on `nguywnben/tanpopo` is enforced via modern **GitHub Repository Rulesets** (`/repos/nguywnben/tanpopo/rulesets` — `bypass_actors: []`, `current_user_can_bypass: "never"`), while legacy classic `/branches/*/protection` endpoints return `404` by design.

| GitHub Setting / Active Ruleset | Required Policy under `DEC-099` | Verified Live GitHub Value (`2026-12-01`) | Compliance & Governance Status |
|---|---|---|---|
| `default_branch` | `"main"` | `"main"` | **ACTIVE & VERIFIED** |
| `allow_merge_commit` | `true` (`--no-ff` merge commits enabled) | `true` (`merge_commit_title="MERGE_MESSAGE"`, `merge_commit_message="PR_TITLE"`) | **ACTIVE & VERIFIED** |
| `allow_squash_merge` | `false` (prevent SHA-collapsing squash merges) | `false` | **ACTIVE & VERIFIED** |
| `allow_rebase_merge` | `false` (prevent SHA-rewriting rebase merges) | `false` | **ACTIVE & VERIFIED** |
| `delete_branch_on_merge` | `false` (`develop` never auto-deleted on merge) | `false` | **ACTIVE & VERIFIED** |
| `allow_auto_merge` | `false` (no implicit unattended milestone merges) | `false` | **ACTIVE & VERIFIED** |
| `allow_update_branch` | Keep `develop` linearly ahead of `main` via post-merge `--ff-only` sync | `true` | **COMPATIBLE WITH OPERATIONAL RULE:** Never click GitHub UI "Update branch" (which creates reverse merges); maintain linear alignment via Rule 7 (`git merge --ff-only origin/main`). |
| **Ruleset `#28474043` (`Main Branch Protection`)** | Protect `~DEFAULT_BRANCH` (`main`): require PR, `--no-ff` merge only, thread resolution, strict `6` status checks, zero force-push/deletion, zero bypass | `enforcement="active"`, `bypass_actors=[]`, `current_user_can_bypass="never"`, rules: `deletion`, `non_fast_forward`, `pull_request` (`allowed_merge_methods=["merge"]`, `required_review_thread_resolution=true`, `require_extra_approval_for_unattributed_changes=true`, `required_approving_review_count=0`), `required_status_checks` (`strict=true`, `6` checks) | **ACTIVE & VERIFIED (`RECONCILED`):** `required_approving_review_count=0` avoids GitHub's single-owner self-approval deadlock on `nguywnben/tanpopo` while **project governance (`DEC-010`/`DEC-099`) strictly mandates recorded independent review AND explicit human Founder authorization before any merge**. |
| **Ruleset `#28475512` (`Develop Branch Protection`)** | Protect `refs/heads/develop`: block force-pushes and branch deletion while permitting single-writer fast-forward pushes | `enforcement="active"`, `bypass_actors=[]`, `current_user_can_bypass="never"`, rules: `deletion`, `non_fast_forward` | **ACTIVE & VERIFIED** |

### Six Required GitHub Status Checks Enforced by Ruleset `#28474043` (`strict_required_status_checks_policy = true`)

1. `Stage 0 — Contract, Floor Guard, Astryx & License Gate`
2. `Stage 1 — Pure-Go Build & Small Tests (ubuntu-24.04)`
3. `Stage 1 — Pure-Go Build & Small Tests (macos-15)`
4. `Stage 1 — Pure-Go Build & Small Tests (windows-2022)`
5. `Stage 2 — Dual-DB PostgreSQL 16+ & CT-32 Parity`
6. `Cross-platform, OCI, SBOM & signing dry run`
