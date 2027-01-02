# TEEP-05 Active Implementation Execution State (Sharded v2, DEC-106)

Live, machine-verifiable execution state for the authorized
`W0–W5` program (`TP-IMP-0048..TP-IMP-0107`, `DEC-105`/`DEC-106`,
`PAND-84`). This directory is the **only** place active lifecycle
state lives. The accepted planning baseline under
`docs/planning/teep-05/` (core docs `00..06`, `units/`, `data/`)
remains byte-identical to `57b20aaa` and is never edited to record
progress.

## Files (sharded v2 layout, DEC-106)

| Path | Contents |
|---|---|
| `program-state.json` | Program phase, Section 3 lifecycle-transition gate, boundaries (`visual_identity_locked: false`, `GATE-REL-07: BLOCKED`, `W5B`/`W6` unstarted, `0` tags), `path_refinements[]`, `migration_refinements[]`, cumulative integration PR record. Coverage counters and per-wave statuses are **derived live by the validator** from the shards below (stored values are checked against the derivation, never trusted). |
| `program-checkpoints.json` | Program-level historical checkpoints, Section 3 gate `program_reviews`/`program_findings`, `wave_gates[]`, and dual-approved `validator_amendments[]` (incl. `S3-FIXTURE-SEED`, `DEC-106-NATIVE-MULTICA`) |
| `units/TP-IMP-XXXX.json` | One shard per unit `TP-IMP-0048..0114` (67): frozen parity fields (wave, owner, tier, dependencies, feature/AC/CTV/obligation counts) plus live `lifecycle_state`, checkpoint SHAs, slice fields (`slice_branch`, `slice_pr_number` from `TP-IMP-0050`), verification evidence, review ids. Legacy `TP-IMP-0048`/`0049` shards preserve pre-DEC-106 history verbatim (incl. writer grants). |
| `reviews/TP-IMP-XXXX.json` | Per-unit independent review records bound to exact SHAs (empty until the unit reaches review) |
| `assurance/<OBL_ID>.json` | One shard per obligation (106: 105 live + archived `RR-T04-REV-01`): eligibility class, preserved TEEP-04 status, mapped units, capped `active_status` permitted during `W0–W5` |

The monolithic v1 ledgers (`unit-lifecycle-ledger.json`,
`review-and-checkpoint-ledger.json`,
`assurance-disposition-ledger.json`) were retired by the lossless
v1→v2 migration in `C_dec106` (DEC-106 Step 2A/2B); stray or
reintroduced monoliths fail validation. Every field is re-derived
and checked by `scripts/validation/validate_active_implementation.py`.

## Lifecycle (closed 10-state FSM)

`OUT_OF_SCOPE_UNSTARTED` (`0108..0114`) ·
`AUTHORIZED_BLOCKED_ON_DEPS` · `READY_FOR_EXECUTION` ·
`IMPLEMENTATION_IN_PROGRESS` · `IMPLEMENTATION_COMPLETED` ·
`VERIFICATION_PENDING` · `INDEPENDENT_REVIEW_PENDING` ·
`BLOCKED_OR_FAILED` · `TECHNICALLY_ACCEPTED_DELEGATED`
(`acceptance_authority: DELEGATED_ENGINEERING_TEAM_DEC_105`,
`founder_final_acceptance: false`) ·
`FOUNDER_ACCEPTED` (human Founder decision only; rejected by the
validator while `founder_final_acceptance_granted` is `false`).

Since DEC-106, units `TP-IMP-0050..0107` execute as parallel
per-slice PRs (`pand-*` branches off `develop`): multiple units may
be in flight concurrently on disjoint slice branches (no repo-wide
single-writer lock; `writer_grant_id` is retired for `>= 0050` in
favor of `slice_branch`/`multica_issue_key`). Legacy units
`0048`/`0049` keep their historical writer-grant records verbatim.
Acceptance remains a standalone metadata-only commit touching only
this directory (`SLICE-ISOLATION`: only the unit's own shards),
after the reviewed implementation commit; the validator derives
both SHAs from git history (unique-transition zero-drift) and
rejects any non-execution diff in between.

## Coverage counter definitions

Derived live by the validator from the unit shards:

- `*_unit_verified` — summed over units that reached
  `IMPLEMENTATION_COMPLETED` or beyond (implementation commit frozen).
- `*_integration_verified` — summed over
  `TECHNICALLY_ACCEPTED_DELEGATED` units.
- `*_wave_gate_qualified` — summed over waves whose QA exit gate
  unit is `TECHNICALLY_ACCEPTED_DELEGATED` (whole-wave feature/AC/CTV totals).
- `ac_w6_enterprise_certified` / `ctv_w6_enterprise_certified` —
  pinned `0` throughout `W0–W5` (Wave `W6` only).

## Validator modes

- `--strict-integration-branch` (CI Stage 2): fails any slice that
  is not yet `TECHNICALLY_ACCEPTED_DELEGATED` (`UNACCEPTED-SLICE`),
  so an unaccepted PR can never go green on `develop`.
- `--allow-in-flight` (local implementer/reviewer runs): verifies
  all other pillars while a slice is legitimately in progress.

## Writers

Per-slice writers on `pand-*` branches under DEC-106 (serialized
single-writer on the shared `develop` checkout only through
`TP-IMP-0049`). Validators:
`scripts/validation/validate_active_implementation.py` (this state),
`scripts/validation/verify_historical_checkpoints.py` (frozen
`784a0c8e`/`57b20aaa` replay), and the hardened
`docs/planning/teep-05/validation/validate_teep05.py` (planning oracle).
