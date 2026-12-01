# ADR-CAND-22 — Conserved Pod-Slice Budget Leases, LWM Cutover, Failover Reconciliation & Sovereign Cell Partition Envelopes

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-22` |
| **Upstream Decision ID** | `DEC-CAND-22` *(Distributed Hot-Path Budget Admission & Lease Reconciliation Algorithm)* |
| **Status** | **`PROPOSED — Awaiting Founder & Coordinator Approval at TEEP-03 Architecture Review Gate`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-037`, `FEAT-087`, `FEAT-125`, `FEAT-127`, `FEAT-138` *(plus companion `FEAT-036`, `FEAT-038`, `FEAT-085`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-002`, `ARCH-003`, `ARCH-005`, `ARCH-013` · `LC-05`, `LC-06`, `LC-08`, `LC-21` *(harmonized with `ADR-CAND-08` `Uint128Pico` precision)* |
| **Impacted NFRs** | `NFR-001` (`>= 10,000 RPS` cluster), `NFR-002` (`>= 1,500 RPS` SQLite), `NFR-006` (`0 micro-USD` concurrent hard-cap overrun), `NFR-008` (`4h` Sovereign Cell WAN partition survivability) |
| **Addressed Risks & QA Debt** | `FND-005` (`DEF-078`), `FND-011` (`DEF-086`), `FND-014` (`PG-007`, `RR-010`), `FND-018` (`COND-PO-01`, `COND-PO-03`, `COND-PO-05`) |
| **Preserved Business Rules** | `BRULE-010`, `BRULE-015`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-040`, `BRULE-058` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]` & `[RUNTIME_VERIFIED_SCOPED]`)
In frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`), `internal/finops/ledger/service.go` and `db/migrations/sqlite/0012_budget_ledger.sql` implement a two-phase integer `micro-USD` reservation and settlement ledger (`RESERVED_HOLD -> STREAMING_ACCRUING -> SETTLED_EXACT / SETTLED_ESTIMATED / SETTLED_UNMETERED_FLAGGED`, `0012_budget_ledger.sql:28-52`). Direct source and benchmark inspection confirms three architectural bottlenecks:
1. **Per-Request Synchronous Relational Row-Lock Serialization (`ARCH-002`):** Every Data-Plane request under an active Org, Project, Environment, or Virtual Key budget executes a synchronous SQL transaction acquiring row locks on `budget_ledgers` and inserting `budget_reservations` + `budget_reservation_ledgers` before upstream dispatch, followed by a second synchronous SQL transaction on stream completion. Combined with `sqlite/store.go:104` (`SetMaxOpenConns(1)`) and unpooled upstream transports, this serialized hot-path design limited measured RC9 throughput to `109.48 req/s` on single-node SQLite (`NFR-002`) and `56.86 req/s` on 2-vCPU Docker PG16 HA (`NFR-001`, `[RUNTIME_VERIFIED_SCOPED]`).
2. **Unverified Valkey Primary Failover Reconciliation (`COND-PO-03`, `RR-010`, `ARCH-013`):** Although `valkey_hold_checkpoints` exists in `0012_budget_ledger.sql:64-73` (`[SOURCE_VERIFIED]`), automated Valkey primary-to-replica promotion under live multi-pod race conditions — where asynchronous Valkey replication can drop recently acknowledged Lua `INCRBY` holds — remains unverified (`[RUNTIME_VERIFIED_SCOPED]`), and Valkey local fallback lacks degraded-state operator surfacing (`PG-007`, `FND-014`).
3. **Incompatible Short-Lived Pod Leases vs Long-Horizon Jobs & WAN Partitions:** `DefaultLeaseTTLMs = 90_000` (`service.go:56`) cannot hold funds for `24h` `/v1/batches` jobs (`FEAT-125`), `15–60m` `/v1/realtime` voice sessions (`FEAT-127`), or `4h` Sovereign Regional Cell WAN partitions (`FEAT-138`, `NFR-008`, where standard DP nodes trip `ADR-0006` stale-snapshot circuit breakers after `10s`).

### 1.2 Locked `TEEP-02B` / `TEEP-02C` Financial Invariants & Core Tension
Any distributed budget admission architecture must uphold four non-negotiable financial invariants:
- **Zero Unauthorized Pre-Hold Hard-Cap Overrun (`BRULE-019`, `NFR-006`):** `100`+ concurrent callers across `8`+ Data-Plane pods racing against \$5.00 remaining hard budget must produce **`0 micro-USD` (`0 pico-USD`) unauthorized pre-hold ceiling overrun**, even across pod crashes, Valkey failovers (`COND-PO-03`), and Sovereign Cell WAN partitions (`FEAT-138`).
- **Multi-Scope Atomic Hierarchy (`BRULE-019`):** Requests must atomically pass all applicable hard caps across `Enterprise -> Org -> OrgUnit -> Project -> Environment -> Principal/Virtual Key` and stamp `billing_period_ref_ms` at reservation time (`remediating DEF-078 / FND-005` over half-open `[period_start_ms, period_end_ms)` windows).
- **Full Incurred-Usage Settlement & Zero Failure-Only Release (`BRULE-017`, `BRULE-018`):** Settlement must account for **all incurred billable upstream usage** across succeeded, failed, timed-out, cancelled, expired, or non-cancellably continued work (`ACTUAL`, `ESTIMATED`, or `UNRECONCILED`), releasing `100%` (`RELEASED_ABORTED`) **only** on pre-dispatch rejections (`0` bytes sent upstream) or provider-verified zero-execution rejections.
- **Sub-Millisecond Hot-Path Latency (`NFR-001`, `NFR-002`):** Sustain `>= 10,000 RPS` (`Mode C`) and `>= 1,500 RPS` (`Mode A`) (`[HYPOTHESIS]`) without per-request SQL `UPDATE` lock contention when ample budget headroom exists.

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Retain RC9 Synchronous Per-Request SQL Row Locks | Option 2: Optimistic Async Gossip / CRDT Spend Counters (`AP`) | Option 3: Per-Request Centralized Valkey Lua Token Buckets Only | **Option 4 (`PROPOSED`): Conserved Pod-Slice Leases + Low-Water-Mark (`LWM`) Cutover + Epoch-Fenced `valkey_hold_checkpoints` + Regional Cell Envelopes + Durable SQL Escrows** |
|---|---|---|---|---|
| **Hard-Cap Exactness (`BRULE-019`, `NFR-006`)** | Exact (`0` overrun), serialized in DB. | **Fails `BRULE-019`:** Concurrent pods overrun hard caps by `O(N_pods * burst)` before gossip converges. | Vulnerable during async Valkey primary->replica failover (`lost holds allow temporary overrun`). | **Mathematically Conserved (`0` Overrun):** Sum of pod slices + cell envelopes + durable escrows + settled + unallocated pool `== hard_cap` at every instant. |
| **Hot-Path Latency & Throughput (`NFR-001, 002`)** | Poor: `5–25 ms` row-lock contention on hot org/project ledgers (`56–109 RPS` baseline). | `< 5 us` in-memory, but financially unsafe. | `~0.3–0.8 ms` Valkey RTT on every single request (`8,000+` network RPCs/s per scope). | **`< 5 us` in-memory CAS (`~90%+` of traffic above `LWM`, `0` network hops)**; cuts over to serialized central coordination only in final `<= 15%` `LWM` tail. |
| **Sovereign Cell `4h` WAN Survivability (`FEAT-138`, `NFR-008`)** | Fails immediately if central DB unreachable across WAN. | Serves unboundedly, violating global enterprise hard cap during `4h` split. | Fails immediately when central Valkey is unreachable across WAN. | **Survives `4h` WAN Partition Safely:** Cell serves autonomously from its pre-allocated conserved `RegionalCellEnvelope`, failing closed (`429`) only if that cell's local slice exhausts. |
| **Dual-DB & `Mode A` Portability (`NFR-017, REJ-004`)** | Works in `Mode A`, hits `SQLITE_BUSY` / single-writer bottleneck at high RPS. | Portable, unsafe. | Requires mandatory external Valkey daemon (`violates REJ-004` in `Mode A`) or falls back to slow SQL. | **Zero-Daemon `Mode A` Native:** Single process checks out a conserved slice from local SQLite into Go RAM (`0` Valkey needed) and flushes settlements via `5–10 ms` group-commit batcher (`ARCH-005`). |
| **Long-Horizon Jobs (`/v1/batches`, `/v1/realtime`)** | `90s` `lease_expires_at_ms` reaps valid `24h` batches prematurely unless special-cased. | Cannot track durable multi-hour escrows across restarts. | Volatile Valkey memory is unsuitable as sole record of `24h` financial escrows. | **Clean Separation:** Short-lived requests (`<= 120s`) use RAM/Valkey pod slices; long-horizon jobs (`FEAT-125, 127, 128, 087`) write durable SQL `budget_escrows` (`LC-05`). |
| **`Apache-2.0` Licensing (`NFR-018`)** | Clean (`Apache-2.0`). | Clean (`Apache-2.0`). | Clean (`valkey-io/valkey-go` `Apache-2.0`). | **Clean (`100%` `Apache-2.0` pure-Go `valkey-go` + `pgx/v5` + `modernc.org/sqlite`).** |
| **Valkey Failover & Pod Crash Recovery (`COND-PO-03`)** | Immune to Valkey loss; slow `90s` SQL orphan scan on pod crash. | Loses un-gossiped increments on pod crash. | Async failover loses recent Valkey holds without SQL fencing. | **Epoch-Fenced Recovery:** SQL `budget_lease_allocations` bounds maximum exposure per pod/cell; `valkey_hold_checkpoints` (`2s` cadence) + `15s` pod-lease TTL reclaims crashed pod slices deterministically. |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **`SPIKE-T03-04` — Conserved Pod-Slice Lease Coordinator & Concurrent Race Verification ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md)):**
   - Executed deterministic concurrency and race-detector harness (`CGO_ENABLED=1 go test -race` on `ubuntu-24.04` + `CGO_ENABLED=0` build parity):
     - **Workload:** `200` concurrent goroutines distributed across `8` simulated Data-Plane pods simultaneously requesting \$0.05 (`50,000 micro-USD` = `50,000,000,000 pico-USD`) holds against a shared hard project ceiling of \$5.00 (`5,000,000 micro-USD` = `5,000,000,000,000 pico-USD`).
     - **Observed Results (`[RUNTIME_VERIFIED_SCOPED]` on `TEEP-03` spike prototype):**
       - **Admitted Requests:** Exact **`100` / `200`** (\$5.00 total reserved); **`100` / `200`** deterministically rejected with `HTTP 429 project_budget_exceeded`.
       - **Hard-Cap Overrun:** **`0 micro-USD` (`0 pico-USD`)** across `100%` of trials, including mid-flight simulated pod death and LWM cutover.
       - **Fast-Path Hit Ratio:** **`90.0%`** (`90 / 100` admitted requests satisfied purely in pod-local atomic memory without synchronous central coordinator round-trips; final `10%` below `15%` LWM coordinated centrally with zero stranded pennies).
2. **CAP Theorem & Distributed Lease Literature (`Primary Principles`):**
   - **Gray & Cheriton (SOSP 1989, *Leases: An Efficient Fault-Tolerant Mechanism for Distributed File Cache Consistency*) & Brewer's CAP Theorem (PODC 2000):** Under network partition (`P`), a bounded numeric resource cannot simultaneously permit unbounded independent partition writes (`A`) and guarantee a strict global sum ceiling (`C`). Pre-allocating **disjoint, conserved quota slices** achieves sub-millisecond local availability *while* local slice balance `> 0`, and preserves global consistency (`0` ceiling violation) by failing closed within any isolated partition once its conserved slice reaches `0`.

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We select **Option 4**: a three-tier **Conserved Hierarchical Budget Lease & Durable Escrow Engine** unified on `internal/pkg/fixedpoint` `Uint128Pico` (`ADR-CAND-08`, `10^-12 USD`; `1 micro-USD = 1,000,000 pico-USD`) exact integer arithmetic.

### 4.1 Global Monetary Conservation Invariant
For every active budget ledger `L` over half-open period `[period_start_ms, period_end_ms)`, the system maintains the exact invariant at every committed state transition:

$$\text{Settled}(L) + \text{NegativeCarryover}(L) + \text{DurableEscrows}(L) + \sum_{c \in \text{Cells}} \text{CellEnvelope}(L, c) + \sum_{p \in \text{Pods}} \text{PodSlice}(L, p) + \text{UnallocatedPool}(L) = \text{HardCap}(L)$$

Because every `PodSlice(L, p)` and `CellEnvelope(L, c)` is **subtracted upfront** from `UnallocatedPool(L)` in durable SQL (`budget_lease_allocations`) before any node can spend from it, **even simultaneous crash or network isolation of every pod and regional cell can never cause aggregate committed + in-flight spend to exceed `HardCap(L)`**.

### 4.2 Dual-Engine Schema Evolution (`SQLite WAL` & `PostgreSQL 16 FORCE RLS`)
Per `ADR-CAND-08` and `DOC-04`/`DOC-06`, Go hot-path arithmetic uses stack-allocated `internal/pkg/fixedpoint.Uint128Pico`, PostgreSQL 16 persists authoritative `NUMERIC(38, 0)` `*_picos` columns alongside `64`-bit **`BIGINT`** `*_micros` (`up to \$9.22 trillion; never 32-bit INT4`) and `INTEGER` `*_pico_rem` (`[0..999,999]`), while SQLite WAL persists order-preserving `38`-digit zero-padded ASCII decimal `CHAR(38)` `*_picos` alongside `64`-bit signed `BIGINT`/`INTEGER` `*_micros` and `INTEGER` `*_pico_rem` (`pre-holds/escrows reserve conservative CeilMicros >= 1 so reserved_pico_rem = 0, while settled actuals record exact picos = micros * 1_000_000 + pico_rem`):

```sql
-- 1. Conserved Pod & Sovereign Regional Cell Lease Allocations (logical alias: budget_pod_leases / regional_cell_leases)
-- Note: On PostgreSQL 16, CHAR(38) *_picos columns below use native NUMERIC(38, 0) NOT NULL DEFAULT 0, and BIGINT is 64-bit INT8.
CREATE TABLE budget_lease_allocations (
    org_id                 VARCHAR(40) NOT NULL,
    ledger_id              VARCHAR(40) NOT NULL,
    holder_kind            VARCHAR(16) NOT NULL CHECK (holder_kind IN ('DP_POD', 'REGIONAL_CELL')),
    holder_id              VARCHAR(64) NOT NULL, -- pod node_id or sovereign cell_id ('cell-eu-frankfurt')
    parent_cell_id         VARCHAR(64),          -- Non-NULL when a DP_POD draws from a REGIONAL_CELL envelope
    fencing_epoch          BIGINT      NOT NULL CHECK (fencing_epoch >= 1),
    granted_picos          CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    granted_micros         BIGINT      NOT NULL DEFAULT 0 CHECK (granted_micros >= 0),
    granted_pico_rem       INTEGER     NOT NULL DEFAULT 0 CHECK (granted_pico_rem >= 0 AND granted_pico_rem <= 999999),
    consumed_picos         CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    consumed_micros        BIGINT      NOT NULL DEFAULT 0 CHECK (consumed_micros >= 0),
    consumed_pico_rem      INTEGER     NOT NULL DEFAULT 0 CHECK (consumed_pico_rem >= 0 AND consumed_pico_rem <= 999999),
    active_holds_picos     CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    active_holds_micros    BIGINT      NOT NULL DEFAULT 0 CHECK (active_holds_micros >= 0),
    active_holds_pico_rem  INTEGER     NOT NULL DEFAULT 0 CHECK (active_holds_pico_rem >= 0 AND active_holds_pico_rem <= 999999),
    state                  VARCHAR(24) NOT NULL
                           CHECK (state IN ('ACTIVE', 'LWM_DRAINING', 'SURRENDERED', 'EXPIRED_RECLAIMED')),
    lease_expires_at_ms    BIGINT      NOT NULL, -- 15_000 ms for DP_POD; configurable >= 14_400_000 ms (4h+) for REGIONAL_CELL
    updated_at_ms          BIGINT      NOT NULL,
    PRIMARY KEY (org_id, ledger_id, holder_kind, holder_id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE
);

-- 2. Durable Long-Horizon Escrows (/v1/batches, /v1/realtime, Async Video, A2A Sub-Budgets)
CREATE TABLE budget_escrows (
    id                       VARCHAR(40) NOT NULL, -- 'esc_<26_base32>'
    org_id                   VARCHAR(40) NOT NULL,
    project_id               VARCHAR(40) NOT NULL,
    env_id                   VARCHAR(40) NOT NULL,
    virtual_key_id           VARCHAR(40) NOT NULL,
    escrow_kind              VARCHAR(24) NOT NULL
                             CHECK (escrow_kind IN ('BATCH_ESCROW', 'SESSION_ESCROW', 'MEDIA_JOB_ESCROW', 'A2A_TREE_ESCROW', 'EVAL_SUITE_ESCROW')),
    owner_resource_id        VARCHAR(64) NOT NULL, -- batch_id, realtime_session_id, video_job_id, a2a_task_id, eval_run_id
    billing_period_ref_ms    BIGINT      NOT NULL, -- Stamped at reservation time (BRULE-019 / FND-005)
    reserved_picos           CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    reserved_micros          BIGINT      NOT NULL DEFAULT 0 CHECK (reserved_micros >= 0),
    reserved_pico_rem        INTEGER     NOT NULL DEFAULT 0 CHECK (reserved_pico_rem >= 0 AND reserved_pico_rem <= 999999),
    settled_actual_picos     CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    settled_actual_micros    BIGINT      NOT NULL DEFAULT 0 CHECK (settled_actual_micros >= 0),
    settled_actual_pico_rem  INTEGER     NOT NULL DEFAULT 0 CHECK (settled_actual_pico_rem >= 0 AND settled_actual_pico_rem <= 999999),
    settled_est_picos        CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    settled_est_micros       BIGINT      NOT NULL DEFAULT 0 CHECK (settled_est_micros >= 0),
    settled_est_pico_rem     INTEGER     NOT NULL DEFAULT 0 CHECK (settled_est_pico_rem >= 0 AND settled_est_pico_rem <= 999999),
    unreconciled_picos       CHAR(38)    NOT NULL DEFAULT '00000000000000000000000000000000000000',
    unreconciled_micros      BIGINT      NOT NULL DEFAULT 0 CHECK (unreconciled_micros >= 0),
    unreconciled_pico_rem    INTEGER     NOT NULL DEFAULT 0 CHECK (unreconciled_pico_rem >= 0 AND unreconciled_pico_rem <= 999999),
    state                    VARCHAR(32) NOT NULL
                             CHECK (state IN (
                                 'ESCROW_ACTIVE', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED',
                                 'SETTLED_UNRECONCILED', 'RELEASED_ABORTED'
                             )),
    expires_at_ms            BIGINT      NOT NULL,
    created_at_ms            BIGINT      NOT NULL,
    updated_at_ms            BIGINT      NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, escrow_kind, owner_resource_id)
);
```

### 4.3 Hot-Path Two-Regime Admission & Low-Water-Mark (`LWM`) Cutover

```mermaid
stateDiagram-v2
    [*] --> NormalHeadroom: UnallocatedPool > 15% HardCap
    NormalHeadroom --> NormalHeadroom: Pod Atomic CAS Hold (< 5 us, 0 DB/Valkey RTT)\nAsync Refill at 25% PodSlice Remaining
    NormalHeadroom --> LWMCutover: UnallocatedPool <= 15% HardCap (Low-Water Mark)
    LWMCutover --> LWMCutover: Pods Surrender Idle Quantum;\nStrict Central Valkey/SQL Atomic Hold Per Request
    LWMCutover --> Exhausted429: UnallocatedPool == 0 AND All Idle Slices Surrendered
    Exhausted429 --> NormalHeadroom: Period Rollover [period_start_ms, period_end_ms) or Admin Top-Up
    NormalHeadroom --> ValkeyReconciling: Valkey Primary Failover / Restart Detected (COND-PO-03)
    ValkeyReconciling --> NormalHeadroom: Bump fencing_epoch + Reconcile valkey_hold_checkpoints
```

1. **Multi-Scope Lock Ordering & Deadlock Freedom (`BRULE-019`):** When a request matches `k` active ledgers (`Enterprise`, `Org`, `OrgUnit`, `Project`, `Env`, `VirtualKey`), ledgers are sorted canonically by `(scope_rank ASC, ledger_id ASC)`. Pod-local CAS acquires holds in canonical order; if scope `i` fails (`insufficient headroom`), holds `1 .. i-1` roll back immediately in memory (`0` leaked micro-USD) while triggering a single batched slice refill RPC for scope `i`.
2. **Adaptive Pod Slice Sizing & `LWM` Recall (`[DESIGN_PROPOSAL]`):**
   - `target_slice = clamp(rolling_5s_burn * 3, min_slice = $0.10, max_slice = min(2% * UnallocatedPool, $50.00))`.
   - When `UnallocatedPool(L) <= 0.15 * HardCap(L)` (`LWM = 15%`), the central coordinator sets `lwm_active = true` in the Valkey lease hash / Pub/Sub channel, recalls unheld idle capacity from all DP pods (`SURRENDER_IDLE_SLICE`), and processes the remaining `<= 15%` tail via serialized central reservations so **zero budget is stranded on low-traffic pods** while heavy pods still have legitimate requests.
3. **Settlement Group-Commit & `BRULE-018` Accounting (`ARCH-005`):**
   - When a request finishes (`ACTUAL`, `ESTIMATED`, or `UNRECONCILED`), the unused portion `max(0, hold - incurred)` returns immediately to the pod's local slice (if within the same `fencing_epoch` and `billing_period_ref_ms`), while the settlement record queues into the `5 ms / 128-row` group-commit writer (`ARCH-005`), acknowledging durability before releasing the reservation (`never releasing on post-dispatch failure without accounting for incurred work per BRULE-018`).
   - If `incurred > hold` (e.g., tokenizer fallback variance), the delta debits the pod slice first and, if exceeded, records exact `negative_carryover` atomically on `budget_ledgers` (`preserving AC-3`).

### 4.4 Valkey Primary Failover (`COND-PO-03`) & Sovereign Cell `4h` WAN Partition (`FEAT-138`)
- **Epoch-Fenced Valkey Failover Recovery (`ARCH-013`, `PG-007`):**
  1. Every DP pod writes its per-ledger `(fencing_epoch, active_hold_pico, consumed_since_sync_pico, active_inflight_streams)` to SQL `valkey_hold_checkpoints` every `2s` (batched per pod, `O(k_active_ledgers_on_pod)` rows, `0` `O(N_orgs)` scan) and on graceful `preStop` drain.
  2. If Valkey Sentinel/Cluster promotes a replica whose `valkey_fencing_epoch` lags SQL or whose keyspace restarted empty, CP/DP lease coordinators acquire a PostgreSQL advisory / SQLite immediate lock on `budget_lease_reconcile`, increment `fencing_epoch = fencing_epoch + 1`, reconstruct conservative upper-bound pod usage as `MAX(sql_consumed, checkpoint_consumed) + checkpoint_active_holds`, re-hydrate Valkey atomically via `MULTI/EXEC` Lua script, and broadcast `BUDGET_EPOCH_FENCE`.
  3. If Valkey remains unreachable beyond `3s`, pods switch automatically to direct SQL conserved pod-slice renewals (`1` SQL batch every `5–15s` per active pod rather than per request!) and flip cluster status to `DEGRADED` (`valkey_status = 'FALLBACK_SQL_LEASES'`), rendering the localized Astryx Neutral degradation `Banner` in the Console (`resolving PG-007 / FND-014`).
- **Explicit CAP Theorem Contract for Sovereign Regional Cells (`Mode E`, `FEAT-138`, `NFR-008`):**
  - Central Enterprise Control Plane allocates each regional cell (`cell-eu-frankfurt`, `cell-us-east`) a conserved `REGIONAL_CELL` envelope sized for `>= 6h` of projected regional burn (`auto-topped-up every 5m while WAN is healthy`).
  - Inside the cell, regional DP pods draw `DP_POD` sub-slices from the cell's local PG/Valkey store (`0` cross-region WAN calls on the hot path; `0` prompt/PII egress).
  - **During a `4h` WAN Partition (`LC-21: WAN_PARTITIONED_AUTONOMOUS`):** The cell continues serving regional traffic at `>= 99.99%` availability (`[HYPOTHESIS]`) as long as `CellEnvelope` headroom remains. **If regional traffic spikes and exhausts `CellEnvelope` while the WAN link is still severed, the cell deterministically fails closed with `HTTP 429 budget_partition_lease_exhausted` (`Retry-After: 30`)** — explicitly choosing **Global Financial Consistency (`C`) + Partition Tolerance (`P`)** over unbounded overspend (`BRULE-019`). Upon WAN restoration (`RECONCILING`), the cell transmits signed aggregate settlement deltas (`0` prompts/PII) and replenishes its regional envelope.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Eliminates per-request relational row locks for `~90%+` of steady-state traffic (`SPIKE-T03-04`), unblocking both `NFR-001` (`>= 10,000 RPS` `Mode C`) and `NFR-002` (`>= 1,500 RPS` `Mode A`) `[HYPOTHESIS]` targets without requiring Valkey in `Mode A` (`REJ-004`).
  - Provably satisfies `NFR-006` (`0 micro-USD` pre-hold hard-cap overrun) across multi-pod races, Valkey primary failovers (`COND-PO-03`), and `4h` Sovereign Cell WAN partitions (`NFR-008`).
  - Cleanly isolates long-horizon `24h` batch/session escrows (`budget_escrows`) from `15s` volatile pod leases while enforcing `billing_period_ref_ms` reservation stamping (`resolving DEF-078 / FND-005`).
- **Explicit Trade-Offs & Residual Risks:**
  - *Temporary Conservative Capacity Lock on Abrupt Pod `SIGKILL`:* If a DP pod suffers an ungraceful kernel panic (`SIGKILL`), the unspent portion of its `15s` conserved pod slice (`bounded to <= max_slice`, e.g., \$0.10–\$50.00) remains conservatively locked until `lease_expires_at_ms` (`<= 15s`) expires and the orphan reaper returns un-checkpointed headroom to `UnallocatedPool` (while retaining `checkpoint_active_holds` until stream timeout). This briefly errs on the side of temporary `429` conservatism near exhaustion rather than risking hard-cap overrun.
  - *Regional Cell Partition Exhaustion:* Under `Mode E` WAN partition, an under-provisioned regional budget slice can exhaust before `4h` if regional demand spikes `5x` unexpectedly; operators configure cell reserve percentages (`e.g., 40% EU / 40% US / 20% Central Buffer`) with proactive `BRULE-023` burn-rate ETA alerts.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, engineering must **halt and file a formal Change Request** if any of the following occur during `TEEP-04+` verification:
1. **Hard-Cap Violation (`NFR-006`, `COND-PO-03`):** Any run of the `8`-pod concurrent exhaustion chaos suite — including forced `SIGKILL` of `2` DP pods and live Valkey primary `DEBUG SLEEP` / Sentinel failover — admits `> 0 pico-USD` (`> 0 micro-USD`) of pre-hold reservations above `HardCap(L)`.
2. **LWM Stranding Starvation:** In single-remaining-slot boundary tests (`available == 1 request hold`), idle pod slices fail to surrender within `<= 250 ms` (`[HYPOTHESIS]`), causing false `HTTP 429` rejections when global budget remains available on a healthy cluster.
3. **Throughput / Latency Disproof (`NFR-001`, `NFR-002`):** Pod-local lease admission + `ARCH-005` group-commit settlement fails to sustain `>= 1,500 RPS` on `2 vCPU / 2 GiB` `Mode A` SQLite WAL or `>= 2,500 RPS` per `4-vCPU` `Mode C` DP pod at `p95 < 2.5 ms` internal gateway overhead on documented hardware (`COND-PO-01`).
4. **Ledger-to-Rollup Drift (`FND-005`, `BRULE-019`):** End-of-period sum across `usage_settlements` (filtered by `billing_period_ref_ms`) diverges by `!= 0 pico-USD` from `budget_ledgers` settled totals or `usage_rollups_hourly`.
