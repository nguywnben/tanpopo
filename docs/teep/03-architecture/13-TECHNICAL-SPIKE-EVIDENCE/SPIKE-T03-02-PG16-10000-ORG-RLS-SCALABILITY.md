# `SPIKE-T03-02` — `10,000`-Organization PostgreSQL 16.15 `FORCE RLS` Scalability & `FND-007` Deadlock (`ARCH-OBS-01`)

- **Spike ID:** `SPIKE-T03-02`
- **Evaluated Decisions & Risks:** [`ADR-CAND-12`](../12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), `ARCH-OBS-01`, `FND-002` (`DEF-081`), `FND-007` (`DEF-041`), `ARCH-006`, `ARCH-010`, `ARCH-011`, `NFR-009`
- **Raw Measured Output:** [`artifacts/spike02_arch_obs_01_10000_orgs.json`](./artifacts/spike02_arch_obs_01_10000_orgs.json)
- **Epistemic Classification:** **`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`** *(Single-host local TCP `127.0.0.1:15432` on `2 vCPU Intel Xeon @ 2.30 GHz`, `7.8 GiB RAM`, `PostgreSQL 16.15` `shared_buffers=256MB`, `fsync=on`. The `~10,032.8 ms` RC9 `10,000`-org baseline figure is `[HYPOTHESIS — linear extrapolation from 1,003.28 ms measured at 1,000 orgs]`; multi-AZ network RTT and concurrent multi-pod load on `PG16` remain `[UNVERIFIED]` in `TEEP-03`.)*
- **Seeded Dataset:** `10,000` organizations, `10,000` projects, `10,000` principals, and `20,025` `webhook_event_outbox` rows (`20,000` dispatched + `25` pending across `5` orgs).

---

## 1. Measured Latency & Scalability Comparison (`10,000` Organizations)

| Operation (`10,000` Seeded Orgs) | RC9 Sequential `SetOrgRLSTx` Baseline | Candidate `O(1)` / `O(k_changed)` Architecture | Measured Speedup & `NFR-009` Fit |
|---|---|---|---|
| **1. Tenant Email Login Lookup (`auth/local.go:815`)** | **`2,406,164 us` (`2.41 s` measured at `10,000` orgs)** across `10,000` sequential `set_config` + `SELECT` calls | **`719 us` (`0.72 ms` measured)** (`tanpopo_lookup_login_candidates(email_hmac)` + `1` `SetOrgRLSTx` verification) | **`3,346.5x` faster** (`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`) |
| **2. `ConfigSnapshot.Refresh` (`snapshot/manager.go:857`)** | **`1,003.28 ms` measured at `1,000` orgs** (`~10,032.8 ms` / `10.03 s` `[HYPOTHESIS — linear extrapolation at 10,000 orgs]` = `70,002` queries/pod) | **`2,456 us` (`2.46 ms` measured at `10,000` orgs)** via `config_changelog WHERE config_epoch > $last` hydrating `3` mutated orgs | **`~4,085x` projected speedup** vs `10k` extrapolation (`2.46 ms` local vs `< 25 ms` `NFR-009` `[HYPOTHESIS]` target) |
| **3. Pending Outbox Org Poll (`webhook_event_outbox`)** | `O(10,000)` sequential per-org polling | **`1,578 us` (`1.58 ms` measured)** claiming exact `5` pending orgs via `tanpopo_claim_pending_outbox_orgs(50)` | Constant-time `O(k_pending)` (`Heap Fetches: 0`) |

---

## 2. Captured `PostgreSQL 16.15` `EXPLAIN (ANALYZE, BUFFERS)` Plans

### 2.1 Blind HMAC Login Directory Locator (`principal_login_directory`)
```text
Limit  (cost=0.41..8.43 rows=1 width=44) (actual time=0.012..0.013 rows=1 loops=1)
  Buffers: shared hit=4
  ->  Index Scan using principal_login_directory_pkey on principal_login_directory d  (cost=0.41..8.43 rows=1 width=44) (actual time=0.011..0.012 rows=1 loops=1)
        Index Cond: (email_hmac = 'b9543bb96c8f2f97f3d3093f61c50ba7aef073121cb475ee6806db0787304986'::bpchar)
        Buffers: shared hit=4
Planning Time: 0.200 ms
Execution Time: 0.023 ms
```

### 2.2 Partial Composite Outbox Pending Index (`idx_outbox_org_pending`)
```text
Limit  (cost=9.53..9.59 rows=25 width=32) (actual time=0.022..0.024 rows=5 loops=1)
  Buffers: shared hit=2
  ->  Sort  (cost=9.53..9.59 rows=25 width=32) (actual time=0.022..0.022 rows=5 loops=1)
        Sort Key: (min(created_at_ms))
        Sort Method: quicksort  Memory: 25kB
        Buffers: shared hit=2
        ->  GroupAggregate  (cost=0.14..8.95 rows=25 width=32) (actual time=0.011..0.017 rows=5 loops=1)
              Group Key: org_id
              Buffers: shared hit=2
              ->  Index Only Scan using idx_outbox_org_pending on webhook_event_outbox w  (cost=0.14..8.51 rows=25 width=24) (actual time=0.005..0.008 rows=25 loops=1)
                    Heap Fetches: 0
                    Buffers: shared hit=2
Planning Time: 0.175 ms
Execution Time: 0.043 ms
```

---

## 3. `FND-007` Bootstrap `org_1` Erasure Deadlock Reproduction & Negative RLS Suite

1. **Bootstrap `org_1` FK Deadlock Reproduced:** Seeding `org_bootstrap_1` with an initial `OPERATOR` principal (`org_id = 'org_bootstrap_1'`) who triggered a global `emergency_kill_switches` row caused `DELETE FROM organizations WHERE id = 'org_bootstrap_1'` to fail deterministically with:
   `ERROR: update or delete on table "principals" violates foreign key constraint "emergency_kill_switches_triggered_by_principal_id_fkey" on table "emergency_kill_switches" (SQLSTATE 23503)`.
   Decoupling `OPERATOR` principals to `SYSTEM` scope (`principals.org_id IS NULL` + explicit `role_bindings` tenant memberships) allowed `DELETE FROM organizations WHERE id = 'org_bootstrap_1'` to **`PASS`** cleanly while preserving immutable incident attribution!
2. **Negative Cross-Tenant RLS Verification (`tanpopo_app`):** Under `current_org_id = 'org_scale_00001'` (`is_instance_operator = 'false'`), `SELECT COUNT(*) FROM projects` returned **`1`** out of `10,000` seeded projects, and attempting `INSERT INTO projects (org_id = 'org_scale_00002', ...)` failed closed with **`ERROR: new row violates row-level security policy for table "projects" (SQLSTATE 42501)`**.
