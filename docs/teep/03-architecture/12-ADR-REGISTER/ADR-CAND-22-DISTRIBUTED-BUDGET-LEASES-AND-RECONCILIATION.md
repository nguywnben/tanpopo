# ADR-CAND-22 — Conserved Pod-Slice Budget Leases, Uncertain-Exposure Quarantine, Epoch-Fenced Failover & Sovereign Cell Envelopes

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-22` |
| **Upstream Decision ID** | `DEC-CAND-22` *(Distributed Hot-Path Budget Admission & Lease Reconciliation Algorithm)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-12-01` |
| **Mission / Branch** | `TEEP-03` (reconciled at `TEEP-04` intake on `develop` per `DEC-100`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-037`, `FEAT-087`, `FEAT-125`, `FEAT-127`, `FEAT-138` *(plus companion `FEAT-036`, `FEAT-038`, `FEAT-085`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-002`, `ARCH-003`, `ARCH-005`, `ARCH-013` · `LC-05`, `LC-06`, `LC-08`, `LC-21` *(harmonized with `ADR-CAND-08` `Uint128Pico` precision)* |
| **Impacted NFRs** | `NFR-001` (`>= 10,000 RPS` cluster `[HYPOTHESIS]`), `NFR-002` (`>= 1,500 RPS` SQLite `[HYPOTHESIS]`), `NFR-006` (`0 micro-USD` concurrent hard-cap overrun), `NFR-008` (`4h` Sovereign Cell WAN partition survivability `[HYPOTHESIS]`) |
| **Addressed Risks & QA Debt** | `FND-005` (`DEF-078`), `FND-011` (`DEF-086`), `FND-014` (`PG-007`, `RR-010`), `FND-018` (`COND-PO-01`, `COND-PO-03`, `COND-PO-05`) |
| **Preserved Business Rules** | `BRULE-010`, `BRULE-015`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-040`, `BRULE-058` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]` & `[RUNTIME_VERIFIED_LINUX_EPHEMERAL]`)
In frozen RC9 (`ac9ae87a`), `internal/finops/ledger/service.go` and `db/migrations/sqlite/0012_budget_ledger.sql` execute per-request synchronous SQL row-lock transactions on `budget_ledgers` (`56.86 req/s` on 2-vCPU Docker PG16 HA; `109.48 req/s` on SQLite), leave Valkey primary->replica failover reconciliation (`valkey_hold_checkpoints`) unverified (`COND-PO-03`, `RR-010`), and apply a `90s` `DefaultLeaseTTLMs` incompatible with `24h` `/v1/batches`, `60m` `/v1/realtime`, or `4h` Sovereign Cell WAN partitions (`FEAT-138`).

### 1.2 Recovery & Adversarial Distributed Failure Hazards That Must Be Solved
Proving `0` hard-cap overrun during happy-path concurrent admission is insufficient. A production distributed lease protocol must remain conservative across **six adversarial recovery hazards**:
1. **Uncheckpointed In-RAM Consumption Before Pod Crash (`Premature Reclamation Hazard`):** If Pod `P0` checks out a `\$2.00` slice, admits `\$1.50` of upstream LLM calls in RAM, dispatches them upstream, and suffers `SIGKILL` before flushing checkpoints to SQL, **reclaiming `P0`'s expired `\$2.00` slice back into `UnallocatedPool` would allow Pod `P1` to re-spend that same `\$2.00` while upstream providers bill `P0`'s `\$1.50` (`\$1.50` hard-cap breach!)**.
2. **Stale / Partitioned Lease Holders (`Zombie Pod & Clock Skew`):** A GC-paused or network-partitioned pod whose lease expired centrally might still attempt to admit requests locally (if wall clocks skew) or flush/renew/surrender using a superseded epoch.
3. **Valkey Primary -> Replica Asynchronous Failover (`COND-PO-03`):** In the Low-Water-Mark (`LWM`) tail, Valkey Lua holds recently granted on the old primary can vanish when an asynchronous replica promotes. If the new Valkey primary starts granting from an unfenced balance, lost holds cause hard-cap overruns.
4. **Provider-Continuing Execution After Client Cancel / Timeout (`BRULE-018`):** Upstream batch, video, or non-cancellable streaming work may continue consuming billable tokens *after* client disconnect, pod crash, or cancellation request.
5. **Delayed Settlement & Post-Hold Actual Overrun (`BRULE-017`):** Final usage (`ACTUAL` or `ESTIMATED`) may arrive minutes or hours later and may exceed the initial pre-hold estimate (e.g., tool-call/reasoning token expansion or surcharge).
6. **Multi-Hour Sovereign Regional Cell WAN Partitions (`FEAT-138`, `TENS-T03-01`):** Isolated regional cells must serve up to `4h` without central DB/Valkey contact while guaranteeing `0` global enterprise hard-cap breach.

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Per-Request Synchronous SQL Row Locks (`RC9`) | Option 2: Optimistic Gossip / Naive TTL Auto-Reclaim Back to `UnallocatedPool` | Option 3: Unfenced Centralized Valkey Token Buckets | **Option 4 (`PROPOSED`): Conserved Pod/Cell/Valkey Slices + Monotonic Fencing Epochs + Uncertain-Exposure Quarantine (`Never Prematurely Reclaim`) + Durable SQL Escrows** |
|---|---|---|---|---|
| **Admission + Crash/Failover Conservation (`BRULE-019`, `NFR-006`)** | Exact, slow | **FAILS ON CRASH:** Reclaiming uncheckpointed crashed slices double-spends in-flight upstream work! | **FAILS ON ASYNC FAILOVER:** Promoted Valkey replica loses un-replicated Lua holds! | **Provably Conserved Across Crash, Partition & Failover:** Uncertain expired slices transition to `EXPIRED_UNCERTAIN_QUARANTINED` (`never returned to UnallocatedPool without proof`). |
| **Stale / Zombie Holder Isolation** | SQL TX serialization | Vulnerable to wall-clock skew | Vulnerable without epoch fencing | **Monotonic local clock (`lease_ttl - safety_margin`) + mandatory SQL `fencing_epoch` CAS.** |
| **Provider Continuation & Delayed Over-Hold Settlement (`BRULE-017, 018`)** | Handled in 1 TX | Releases prematurely on error/expiry | Volatile RAM loses long escrows | **Debits `QuarantinedUncertainExposure -> SettledActual / SettledEstimated`; books post-dispatch excess to `NegativeCarryover`; unresolved exposure becomes `SETTLED_UNRECONCILED_EXPOSURE`.** |
| **Hot-Path Latency & `Mode A` Portability** | `5–25 ms` lock contention | Fast, unsafe | Requires Valkey daemon | **`< 5 us` local atomic CAS above `LWM` (`0` Valkey required in `Mode A`).** |

---

## 3. Empirical Spike Evidence & Scope Classification (`SPIKE-T03-04`)

- **Measured In-Process Prototype (`[SIMULATED_IN_PROCESS_PROTOTYPE]` in [`SPIKE-T03-04`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md) / [`spike04_finops_int128_and_leases.json`](../13-TECHNICAL-SPIKE-EVIDENCE/artifacts/spike04_finops_int128_and_leases.json), verified under `CGO_ENABLED=0` & `go test -race`):**
  1. **Concurrent Admission (`200` goroutines across `8` simulated pods vs `\$5.00` cap @ `\$0.05`/call):** Admitted exact `100 / 200`, rejected `100 / 200`, `90%` local fast-path hits, **`0 micro-USD` unauthorized pre-hold overrun**.
  2. **Six-Step Multi-Fault Recovery & Conservation Proof (`\$10.00` cap):** Verified the exact global conservation identity at every fault transition:
     - *Fault 1 (Uncheckpointed Pod Crash):* `dp-crash-0` checked out `\$2.00`, admitted `\$1.50` without checkpointing, and crashed -> coordinator transitioned all `\$2.00` into `EXPIRED_UNCERTAIN_QUARANTINED` (**`0 micro-USD` prematurely reclaimed into `UnallocatedPool`!**).
     - *Fault 2 (Partitioned Stale Holder):* `dp-stale-1` woke after lease expiry and attempted stale renewal and surrender -> **both rejected (`ERR_STALE_FENCING_EPOCH`)**.
     - *Fault 3 (Valkey Primary->Replica Async Failover):* `valkey-lwm` (`\$1.20` slice, `\$0.40` checkpointed, `\$0.50` lost in Valkey RAM on promotion to `valkey_run_B`) -> run-ID mismatch immediately fenced epoch `1`'s remaining `\$0.80` into `EXPIRED_UNCERTAIN_QUARANTINED` (`ERR_VALKEY_RUN_ID_CHANGED_FENCED`) and capped `valkey_run_B`'s new slice strictly at the remaining `\$0.30` SQL `UnallocatedPool` (`0` overrun even when all lost `\$0.50` holds execute!).
     - *Fault 4 (Delayed Post-Cancel Provider Continuation Overrun):* `dp-crash-0` delivered `\$1.50 + \$0.80 = \$2.30` incurred usage against its `\$2.00` quarantined slice -> `\$2.00` absorbed by quarantine + **`\$0.30` (`300,000` micros) booked deterministically to `NegativeCarryover`**, while unresolved uncertain slices finalized to `SETTLED_UNRECONCILED_EXPOSURE`.
- **Explicit Boundary (`[UNVERIFIED]` in `TEEP-03`):** `SPIKE-T03-04` models pods and Valkey failover in-process (`Go goroutines + mutexes`). Multi-container network partitions (`iptables`/`Toxiproxy`) and live `valkey-server` process `DEBUG SEGFAULT` / Sentinel promotion remain **`[UNVERIFIED]`** until post-`TEEP-05` distributed chaos certification (`COND-PO-03`).

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Global Monetary Conservation Law (Across Admission AND Crash/Failover Recovery)

For every budget ledger `L` over half-open period `[period_start_ms, period_end_ms)`, the authoritative SQL state (`matching DOC-04 & DOC-06`) satisfies at **every** committed transaction:

$$\text{SettledActual}(L) + \text{SettledEstimated}(L) + \text{SettledUnreconciled}(L) + \text{DurableEscrows}(L) + \sum_{h \in \text{Active}} \text{SliceRem}(L, h) + \sum_{q \in \text{Quarantined}} \text{UncertainExposure}(L, q) + \text{UnallocatedPool}(L) - \text{NegativeCarryover}(L) = \text{HardCap}(L)$$

1. **Zero Unauthorized Admission Overrun Guarantee:** New slices, LWM holds, and durable escrows draw **exclusively** from `UnallocatedPool(L) >= 0` (and before drawing from a new period or replenished pool, any `NegativeCarryover(L) > 0` from post-dispatch provider continuation / actual-vs-estimate overrun is deducted first!).
2. **Non-Reclamation Rule for Uncertain Exposure (`Hardening Finding 2`):**
   - Funds leave an allocated `DP_POD`, `REGIONAL_CELL`, or `VALKEY_LWM_POOL` slice back into `UnallocatedPool(L)` **ONLY** when:
     - **(a) Clean Epoch-Fenced Surrender (`SURRENDERED`):** Live holder presents current `fencing_epoch` with `in_flight_dispatched == 0` and `100%` of prior admissions flushed, **OR**
     - **(b) Signed / Durable Pre-Dispatch Non-Execution Proof:** During graceful recovery, the holder's local/SQL dispatch journal proves exact unused balance `granted_picos - sum(dispatched_or_settled_picos)` with `0` un-accounted sockets opened upstream.
   - **Absent proof (pod `SIGKILL`, host loss, prolonged partition, or Valkey async failover):** Expired un-settled slice balance `granted_picos - settled_from_slice_picos` transitions **`ACTIVE -> EXPIRED_UNCERTAIN_QUARANTINED`** (`0` picos returned to `UnallocatedPool`!). Late settlements carrying `(holder_id, fencing_epoch, request_id)` debit `QuarantinedUncertainExposure -> SettledActual` (or `SettledEstimated` for mid-stream byte/frame fallback settlements under `LC-05`, with any excess `> QuarantinedUncertainExposure` recorded to `NegativeCarryover`). Any residual unverified balance still remaining after `max_upstream_continuation_window + reconciliation_grace_sla` transitions **`EXPIRED_UNCERTAIN_QUARANTINED -> SETTLED_UNRECONCILED_EXPOSURE`** (`flagged in FinOps UI/audit for operator/invoice reconciliation per FEAT-043 & BRULE-018, never silently released`).

### 4.2 Monotonic Clock Fencing, `VALKEY_LWM_POOL` Epoch Isolation & Dual-Engine Schema

1. **Stale Lease Holder Fencing (Dual Monotonic + Epoch Guard):**
   - **Local Monotonic Guard (Wall-Clock Immune):** Upon receiving a lease grant with `ttl = 15_000 ms`, the pod records `grantedMono := time.Now()` (Go monotonic clock) and enforces **`localAdmissionDeadline = grantedMono.Add(ttl - 5_000*time.Millisecond)`** (`10s` admission window, `5s` safety buffer before coordinator expiry). Once `time.Since(grantedMono) >= 10s` without a confirmed renewal, the pod **immediately halts local slice admissions** even if NTP jumps wall time backward!
   - **Pre-Upstream Dispatch Re-Check:** Immediately before `BlindHostCredentialBroker` writes byte `1` to an upstream provider socket, it verifies the hold's `(holder_id, fencing_epoch)` has not been locally superseded/revoked; if aborted pre-socket-write (`0` bytes sent upstream), the local hold can be safely cancelled (`RELEASED_ABORTED`). Once `>= 1` byte is written to the upstream socket, the hold is **irrevocably `IN_FLIGHT_DISPATCHED`** and can **never** be released without a terminal usage/provider-rejection settlement (`BRULE-018`).
   - **Coordinator `fencing_epoch` Guard:** Every SQL `Renew`, `Surrender`, and `Checkpoint` executes `UPDATE budget_lease_allocations ... WHERE org_id = $1 AND ledger_id = $2 AND holder_id = $3 AND fencing_epoch = $4 AND state = 'ACTIVE'`, rejecting stale zombie pods deterministically (`ERR_STALE_FENCING_EPOCH`).
2. **Valkey Primary -> Replica Failover Fencing (`COND-PO-03`):**
   - Instead of treating Valkey as an unbounded source of truth, Valkey checks out a bounded `holder_kind = 'VALKEY_LWM_POOL'` row in `budget_lease_allocations` bound to `(fencing_epoch, valkey_run_id)` (`where valkey_run_id` is an immutable CSPRNG UUID written `SETNX` into Valkey RAM on initialization and verified inside every Lua hold script!).
   - If Valkey crashes and an async replica promotes (`missing or mismatched valkey_run_id`), Lua scripts fail closed immediately (`ERR_VALKEY_RUN_ID_CHANGED_FENCED`), Control-Plane/Data-Plane fences the old `VALKEY_LWM_POOL` row into `EXPIRED_UNCERTAIN_QUARANTINED` (`bounding worst-case un-replicated Lua loss strictly within that pre-deducted slice!`), surfaces degraded banner `PG-007`, and either checks out a fresh `fencing_epoch + 1` slice from remaining `UnallocatedPool` or routes LWM admissions directly to serialized SQL!

```sql
-- Canonical SQLite STRICT DDL (SPEC-RECON-01: TEXT / INTEGER only; 0 CHAR/VARCHAR/BIGINT in STRICT tables):
-- On PostgreSQL 16 (SCHEMA tanpopo), *_picos uses NUMERIC(38, 0) NOT NULL DEFAULT 0, *_micros / epochs / ms use BIGINT, and string keys use VARCHAR(N).
CREATE TABLE budget_lease_allocations (
    org_id                     TEXT    NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                  TEXT    NOT NULL CHECK (length(ledger_id) <= 128),
    holder_kind                TEXT    NOT NULL CHECK (holder_kind IN ('DP_POD', 'REGIONAL_CELL', 'VALKEY_LWM_POOL')),
    holder_id                  TEXT    NOT NULL CHECK (length(holder_id) <= 64),
    fencing_epoch              INTEGER NOT NULL CHECK (fencing_epoch >= 1),
    valkey_run_id              TEXT    CHECK (valkey_run_id IS NULL OR length(valkey_run_id) <= 64), -- Required when holder_kind = 'VALKEY_LWM_POOL'
    parent_cell_id             TEXT    CHECK (parent_cell_id IS NULL OR length(parent_cell_id) <= 64),
    granted_picos              TEXT    NOT NULL DEFAULT '00000000000000000000000000000000000000'
                               CHECK (length(granted_picos) = 38 AND granted_picos NOT GLOB '*[^0-9]*'),
    granted_micros             INTEGER NOT NULL DEFAULT 0 CHECK (granted_micros >= 0),
    granted_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (granted_pico_rem >= 0 AND granted_pico_rem <= 999999),
    settled_from_slice_picos   TEXT    NOT NULL DEFAULT '00000000000000000000000000000000000000'
                               CHECK (length(settled_from_slice_picos) = 38 AND settled_from_slice_picos NOT GLOB '*[^0-9]*'),
    settled_from_slice_micros  INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_micros >= 0),
    settled_from_slice_rem     INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_rem >= 0 AND settled_from_slice_rem <= 999999),
    quarantined_picos          TEXT    NOT NULL DEFAULT '00000000000000000000000000000000000000'
                               CHECK (length(quarantined_picos) = 38 AND quarantined_picos NOT GLOB '*[^0-9]*'),
    quarantined_micros         INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_micros >= 0),
    quarantined_pico_rem       INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_pico_rem >= 0 AND quarantined_pico_rem <= 999999),
    state                      TEXT    NOT NULL
                               CHECK (state IN (
                                   'ACTIVE', 'LWM_DRAINING', 'SURRENDERED',
                                   'EXPIRED_UNCERTAIN_QUARANTINED', 'SETTLED_UNRECONCILED_EXPOSURE'
                               )),
    lease_expires_at_ms        INTEGER NOT NULL,
    quarantine_deadline_ms     INTEGER,
    updated_at_ms              INTEGER NOT NULL,
    PRIMARY KEY (org_id, ledger_id, holder_kind, holder_id, fencing_epoch),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE
) STRICT;
```
*(Durable `budget_escrows` for `/v1/batches`, `/v1/realtime`, async video, `A2A`, and eval suites likewise uses `BIGINT`/`INTEGER` `*_micros` + `NUMERIC(38,0)`/`SQLite STRICT TEXT(38)` `*_picos` + `INT`/`INTEGER` `[0..999,999]` `*_pico_rem`, stamping `billing_period_ref_ms` at reservation time and never releasing escrow merely because a job failed or cancelled mid-execution per `BRULE-018`.)*

---

## 5. Trade-Offs, Phase Boundaries & `COND-PO-05` Falsification Criteria

- **Explicit Conservatism Trade-Off (`Availability vs Zero Overrun`):** Quarantining uncheckpointed crashed-pod or failed-over Valkey slices temporarily reduces available headroom (`up to slice_size`, e.g., `<= 2%` of budget per pod) until late settlements arrive or audited reconciliation runs. This intentionally chooses **strict financial non-overrun (`BRULE-019`)** over optimistic re-spending of uncertain exposure.
- **Phase Boundaries:** `TEEP-04` specifies the exact Lua scripts, SQL state transitions, and OpenAPI quarantine inspection fields; `TEEP-05` plans implementation units (`TP-IMP-*`) and multi-container Valkey/pod `SIGKILL` chaos suites.
- **`COND-PO-05` Trigger:** Halt and raise a Change Request if post-`TEEP-05` multi-process chaos testing (`8` pods + `SIGKILL` + `valkey-server` async failover + `Toxiproxy` partition) produces `>= 1 pico-USD` unauthorized pre-hold ceiling overrun or violates the `6`-term conservation identity.
