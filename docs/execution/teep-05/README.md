# TEEP-05 Active Implementation Execution State

Live, machine-verifiable execution state for the authorized
`W0–W5` program (`TP-IMP-0048..TP-IMP-0107`, `DEC-105`, `PAND-84`).
This directory is the **only** place active lifecycle state lives.
The accepted planning baseline under `docs/planning/teep-05/`
(core docs `00..06`, `units/`, `data/`) remains byte-identical to
`57b20aaa` and is never edited to record progress.

## Files

| File | Contents |
|---|---|
| `program-state.json` | Program phase, lifecycle-transition gate, boundaries (`visual_identity_locked: false`, `GATE-REL-07: BLOCKED`, `W5B`/`W6` unstarted, `0` tags), verification coverage counters, per-wave status, `path_refinements[]`, `migration_refinements[]`, cumulative integration PR record |
| `unit-lifecycle-ledger.json` | One row per unit `TP-IMP-0048..0114` (67): frozen parity fields (wave, owner, tier, dependencies, feature/AC/CTV/obligation counts) plus live `lifecycle_state`, checkpoint SHAs, writer grant, verification evidence, review ids |
| `assurance-disposition-ledger.json` | All 106 obligations (105 live + archived `RR-T04-REV-01`) with eligibility class, preserved TEEP-04 status, mapped units, and the capped `active_status` permitted during `W0–W5` |
| `review-and-checkpoint-ledger.json` | Historical checkpoints, lifecycle `transitions[]`, independent Multica `reviews[]`, append-only `findings[]`, `wave_gates[]`, and `validator_amendments[]` |

Initial contents were materialized deterministically from the
accepted `57b20aaa` planning oracle (Section 3, `S3-1`); every field
is re-derived and checked by
`scripts/validation/validate_active_implementation.py`.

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

At most one unit may occupy any in-flight state
(`IMPLEMENTATION_IN_PROGRESS` … `BLOCKED_OR_FAILED`) repo-wide.
Acceptance is a standalone metadata-only commit touching only this
directory, after the reviewed implementation commit; the validator
derives both SHAs from git history and rejects any non-execution
diff in between (zero self-referencing SHAs).

## Coverage counter definitions

Recomputed live by the validator from the unit ledger:

- `*_unit_verified` — summed over units that reached
  `IMPLEMENTATION_COMPLETED` or beyond (implementation commit frozen).
- `*_integration_verified` — summed over
  `TECHNICALLY_ACCEPTED_DELEGATED` units.
- `*_wave_gate_qualified` — summed over waves whose QA exit gate
  unit is `TECHNICALLY_ACCEPTED_DELEGATED` (whole-wave feature/AC/CTV totals).
- `ac_w6_enterprise_certified` / `ctv_w6_enterprise_certified` —
  pinned `0` throughout `W0–W5` (Wave `W6` only).

## Conditional checks (activation note)

Two `validate_active_implementation.py` obligations activate when
`lifecycle_transition_gate.transition_sha` is recorded (the S3-2
push): `DEC-104`/`DEC-105` markers in committed `AGENTS.md`, and the
CI Stage-2 step substrings wired in S3-2. Before that recording they
would falsely fail the S3-1 landing state, whose scope is exactly
this directory plus the validators. All other checks (including CI
zero-weakening against the `57b20aaa` baseline) are always enforced.

## Writers

Single-writer on `develop` (`DEC-099`). Validators:
`scripts/validation/validate_active_implementation.py` (this state),
`scripts/validation/verify_historical_checkpoints.py` (frozen
`784a0c8e`/`57b20aaa` replay), and the hardened
`docs/planning/teep-05/validation/validate_teep05.py` (planning oracle).
