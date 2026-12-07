# ADR-CAND-12: PostgreSQL `16` `FORCE RLS` Defense-in-Depth, Hardened `tanpopo_definer` `SECURITY DEFINER` Boundary, Role-Separated Pools & Decoupled `SYSTEM` Operator Identity

- **ADR ID:** `ADR-CAND-12`
- **Upstream Decision ID:** `DEC-CAND-12` (`OQ-12` — PostgreSQL `FORCE RLS` & Instance-Operator Identity Architecture (`ARCH-OBS-01` & `FND-001`))
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-02=SCEN-E` (`153/153` features)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`5` Primary + `2` Companion):** `FEAT-059`, `FEAT-060`, `FEAT-070`, `FEAT-074`, `FEAT-095` *(plus `FEAT-058`, `FEAT-114`)*
- **Architectural Enablers:** `ARCH-006` (Incremental `ConfigSnapshot` Deltas), `ARCH-010` (`audit_chain_heads` & `audit_partition_seals`), `ARCH-011` (`tanpopo_definer` Hardened `SECURITY DEFINER` Functions, Role-Separated Pools & PG Index Pack), `ARCH-016` (Partitioned Outbox Claiming)
- **Non-Functional Requirements:** `NFR-001` (Cluster Throughput), `NFR-003` (`< 5s` Cluster Revocation `[HYPOTHESIS]`), `NFR-007` (Erasure Without Chain Corruption), `NFR-009` (`10,000`-Org Scale `< 25 ms` Refresh `[HYPOTHESIS]`), `NFR-011` (`KEK` Retirement Safety), `NFR-016` (Dual-DB Parity)
- **Foundational Backlog & Historical QA Debt:** `FND-001` (`DEF-072`), `FND-002` (`ARCH-OBS-01`, `DEF-081`), `FND-007` (`DEF-041` `org_1` Operator FK Deadlock), `FND-008`, `FND-009`, `PG-009`, `PG-010`, `COND-PO-01`, `COND-PO-02`, `COND-PO-05` *(all remain open pending post-gate implementation and runtime verification per `BRULE-060`)*
- **Preserved Business Rules:** `BRULE-028`, `BRULE-030`, `BRULE-031`, `BRULE-032`, `BRULE-033`, `BRULE-048`, `BRULE-051`, `BRULE-055`, `BRULE-060`
- **Phase Boundary:** Detailed SQL DDL, role-ACL migration specs, and OpenAPI operator step-up auth contracts belong to **`TEEP-04`** (detailed specification engineering); implementation wave scheduling and `TP-IMP-*` work-unit decomposition belong exclusively to **`TEEP-05`**.
- **Relationship to Historical ADRs:** Extends and hardens [`ADR-0003`](../../../architecture/adr/0003-dual-mode-persistence-and-cluster-state.md) (`PostgreSQL 16 FORCE RLS`) and [`ADR-0006`](../../../architecture/adr/0006-immutable-config-snapshots-and-fast-revocation.md) without weakening `NOBYPASSRLS` application isolation or modifying historical ADR files.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified & Runtime-Reproduced RC9 Defects, Plus `SECURITY DEFINER` Escalation Threat Model

Frozen RC9 (`ac9ae87a`) enforces tenant isolation in PostgreSQL `16` by running runtime SQL connections under an unprivileged `NOBYPASSRLS` role (`tanpopo_app`, verified at boot by `CheckNonPrivilegedRole`) against tenant tables configured with `ENABLE ROW LEVEL SECURITY` + `FORCE ROW LEVEL SECURITY` (`USING (org_id = current_setting('app.current_org_id', true))`). Forensic review (`TEEP-01`) and non-destructive ephemeral PostgreSQL `16.15` testing (`SPIKE-T03-01` & `SPIKE-T03-02`) identified three RC9 architectural defects **plus** a critical PostgreSQL `SECURITY DEFINER` privilege-escalation threat surface that must be closed simultaneously:

1. **`FND-001` (`DEF-072`) — Silent `0`-Row `FORCE RLS` Blindness During Master `KEK` Retirement (`[SOURCE_VERIFIED]` + `[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]` in `SPIKE-T03-01`):**
   - [`internal/admin/http/ops_lifecycle.go`](../../../../internal/admin/http/ops_lifecycle.go) (`line 196`) executes `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = ?` inside `withOperatorReadTx`, which leaves `app.current_org_id = ''`. Because `org_encryption_keys` (`0001_full_schema_rls_partitions.sql:1363-1367`) enforces `FORCE ROW LEVEL SECURITY`, PostgreSQL silently filters out all tenant rows and returns **`0`**, allowing an operator to retire an active Master `KEK` while tenant `Org DEK`s (which wrap `project_encryption_keys`) still depend on it. Compounding hazards: active backup envelope manifests referencing `kek_key_id` are uncounted, no DB-level `KEK` state lock prevents concurrent `CreateOrgDEK` TOCTOU writes during retirement, `serve.go:359` mislabels `TANPOPO_MASTER_KEY_PREVIOUS` as `"kek_prev_0"`, and `RetireKEK` zeroes RAM on only the local Control-Plane node (`BRULE-032`).
2. **`FND-002` (`ARCH-OBS-01`) — `18` Sequential `O(N_orgs)` `SetOrgRLSTx` Loops & Missing Indexes (`[SOURCE_VERIFIED]` + `[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]` in `SPIKE-T03-02`):**
   - Because `NOBYPASSRLS` cannot query across tenants in one statement, RC9 iterates sequentially across `SELECT id FROM organizations` (`18` loops across `snapshot/manager.go:857`, `iam/auth/local.go:815,1388`, webhook outbox workers, audit verifiers, and TTL cleaners). On `ConfigSnapshot.Refresh`, every Data-Plane pod executes **`2 + 7 * N_orgs` sequential SQL queries** — measured at **`1,003.28 ms` at `1,000` orgs** on local ephemeral PG16 and linearly extrapolated at **`~10,032.8 ms` (`70,002` round-trips/pod) at `10,000` orgs (`[HYPOTHESIS — linear extrapolation from 1,000-org measurement]`)**, while email login scans up to `2 * N_orgs` transactions (**`2,406.16 ms` measured at `10,000` orgs**, `[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`).
3. **`FND-007` (`DEF-041`) — Bootstrap `org_1` Instance-Operator Foreign-Key Deadlock (`[SOURCE_VERIFIED]`):**
   - RC9 binds instance-level `OPERATOR` accounts to `principals.org_id = 'org_1'` (`NOT NULL` FK to `organizations`). Suspending or crypto-shredding `org_1` either violates foreign-key constraints or destroys the instance operator's login identity, and `PG-009` forces `SYSTEM` audit views through tenant-scoped selectors.
4. **PostgreSQL `SECURITY DEFINER` Privilege-Escalation Threat Vectors (`CVE-2018-1058` / PG16 Security Guidance):**
   - Introducing `SECURITY DEFINER` functions owned by a `BYPASSRLS` role (`tanpopo_definer`) creates four classic PostgreSQL escalation hazards if naively configured:
     1. **Untrusted `search_path` / `public` & `pg_temp` Object Shadowing:** Placing a writable schema (`public`) in `search_path`, omitting `pg_temp` at the *tail* of `search_path`, allowing temporary-table creation (`TEMP` privilege on database), or leaving table/operator references unqualified lets an attacker create shadowed functions, tables, or `=` operators in `pg_temp` or `public` that execute with `tanpopo_definer`'s `BYPASSRLS` privileges.
     2. **Caller-Controlled Session GUC Spoofing on a Shared `tanpopo_app` Pool:** If a single `tanpopo_app` role holds `EXECUTE` on operator-only `SECURITY DEFINER` functions and those functions rely on `current_setting('app.is_instance_operator', true) = 'true'` for authorization, any SQL injection or bug on a Data-Plane or tenant Control-Plane connection can run `SELECT set_config('app.is_instance_operator', 'true', true)` and invoke cross-tenant operator functions!
     3. **Role Membership / `INHERIT` / `SET ROLE` Escalation:** Any role granted membership in `tanpopo_definer` (directly or transitively) could `SET ROLE tanpopo_definer` and bypass `FORCE RLS` across the entire database.
     4. **Pooled Connection State Bleed:** If `pgxpool` returns a connection to the pool without resetting session GUCs/state, residual `app.*` settings or prepared statements could leak across requests.

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Patch `FND-001` with `O(N_orgs)` Loop & Keep RC9 Loops | Option B: Grant `BYPASSRLS` to Application Pool | Option C: Single `tanpopo_app` Pool + `search_path = pg_catalog, public` + GUC-Checked `SECURITY DEFINER` | Option D (`PROPOSED`): Dedicated `SCHEMA tanpopo` + `REVOKE TEMP/CREATE` + `0`-Member `NOLOGIN` `tanpopo_definer` (`search_path = pg_catalog, pg_temp`) + **`3` Least-Privilege `NOBYPASSRLS NOINHERIT` Runtime Roles** + `SYSTEM` Principal MFA |
|---|---|---|---|---|
| **Tenant Isolation Defense-in-Depth (`BRULE-030`)** | Preserved except mid-loop org-creation TOCTOU | **CRITICAL REGRESSION:** missing `WHERE org_id` leaks `10,000` tenants | **VULNERABLE** to `public`/`pg_temp` shadowing & caller `set_config` GUC spoofing | **Maximum:** `3` runtime roles all `NOBYPASSRLS NOINHERIT`; PG native ACLs block DP/tenant pools from operator functions; `REVOKE TEMP` + `pg_catalog, pg_temp` blocks shadowing |
| **`FND-001` `KEK` Retirement Safety (`BRULE-032`)** | **Fails TOCTOU** on concurrent org creation | Correct if locked, unsafe TCB | Correct if unspoofed, weak boundary | **Atomic & Race-Free:** `tanpopo.vault_kek_registry` `FOR UPDATE` lock + `tanpopo_cp_ops_app`-only `SECURITY DEFINER` counter |
| **`10,000`-Org Refresh & Login (`NFR-009`)** | **Fails:** `2,406.16 ms` login; `~10.03 s` `[HYPOTHESIS]` refresh | `< 5 ms`, unsafe | Fast, weak security boundary | **`2.46 ms` incremental delta refresh & `0.72 ms` blind-index login (`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`)** |
| **Dual-Engine (`SQLite` + `PG16`) Parity** | Identical loops | Divergent | `1:1` Go repository ports | **`1:1` Go repository ports (`DataPlaneStore`, `TenantAdminStore`, `SystemOpsStore`)** |
| **Managed Cloud PG (`RDS` / `CloudSQL` / `CNPG`)** | Works | Audited as finding | Works | **`NOSUPERUSER NOLOGIN BYPASSRLS` supported on self-hosted PG16 (`[RUNTIME_VERIFIED]`); RDS/CloudSQL/Azure compatibility documented (`[UNVERIFIED]` at runtime in `TEEP-03`)** |
| **Verdict** | **Rejected** | **Rejected (`CONSTRAINTS.md`)** | **Rejected (Privilege-Escalation Surface)** | **Recommended (`PROPOSED`)** |

---

## 3. Empirical Spike Evidence & Explicit Evidence Boundaries (`SPIKE-T03-01` & `SPIKE-T03-02`)

### 3.1 `SPIKE-T03-01` — Hardened `tanpopo_definer`, Role Separation & `7/7` Adversarial Negative Suite (`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`)

Executed against an isolated ephemeral **`PostgreSQL 16.15 (Ubuntu 16.15-0ubuntu0.24.04.1)`** instance (`artifacts/spike01_fnd001_pg16_rls.json`):

1. **Baseline `FND-001` Reproduction:** Seeded `3` organizations (`org_fnd1_a` on `kek_v2`; `org_fnd1_b` and `org_fnd1_c` with **`2`** active `org_encryption_keys` wrapped under `kek_v1`). Running RC9's `SELECT COUNT(*) FROM tanpopo.org_encryption_keys WHERE kek_key_id = 'kek_v1'` under `NOBYPASSRLS` with `app.current_org_id = ''` returned **`0`** (`fnd001_runtime_reproduced: true`), and `SELECT` under `FORCE RLS` leaked **`0`** rows (`direct_select_under_force_rls_row_leak_cnt: 0`).
2. **Hardened Positive Verification:** Provisioned dedicated `SCHEMA tanpopo`, `tanpopo_definer` (`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS`, **`tanpopo_definer_member_count: 0`**), and three `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS` runtime roles (`tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app`, **`all_login_roles_nobypassrls_noinherit: true`**). Invoking `tanpopo.tanpopo_count_kek_dependents('kek_v1')` as `tanpopo_cp_ops_app` returned exact count **`2`** (`hardened_definer_exact_count: 2`), and concurrent `INSERT INTO tanpopo.org_encryption_keys` referencing `DECRYPT_ONLY_REWRAPPING` `kek_v1` failed deterministically with **`ERROR: kek_not_active_for_wrapping: kek_v1 (SQLSTATE 23514)`**.
3. **Adversarial Negative Suite (`7 / 7` Attacks Blocked Closed):**

| # | Adversarial Escalation Vector Tested on Live `PG 16.15` | Observed PostgreSQL Result (`spike01_fnd001_pg16_rls.json`) |
|---|---|---|
| `1` | `SET ROLE tanpopo_definer` from any login role | **`ERROR: permission denied to set role "tanpopo_definer" (SQLSTATE 42501)`** (`0` role members) |
| `2` | Compromised `tanpopo_cp_tenant_app` spoofs `set_config('app.is_instance_operator','true',true)` then calls `tanpopo_count_kek_dependents('kek_v1')` | **`ERROR: permission denied for function tanpopo_count_kek_dependents (SQLSTATE 42501)`** (native PG ACL blocks before body runs) |
| `3` | Compromised `tanpopo_dp_app` (Data-Plane) calls `tanpopo_count_kek_dependents('kek_v1')` | **`ERROR: permission denied for function tanpopo_count_kek_dependents (SQLSTATE 42501)`** |
| `4` | `tanpopo_cp_ops_app` invokes operator counter inside a mixed tenant-scoped tx (`app.current_org_id = 'org_fnd1_a'`) | **`ERROR: tenant_scoped_tx_forbidden_for_operator_counter (SQLSTATE 42501)`** |
| `5` | Attacker attempts `CREATE TEMP TABLE org_encryption_keys (...)` to hijack `pg_temp` resolution | **`ERROR: permission denied to create temporary tables in database "tanpopo_rc9_repro" (SQLSTATE 42501)`** (`REVOKE TEMP ON DATABASE`) |
| `6` | Attacker attempts `CREATE TABLE public.exploit (...)` or function shadowing in `public` | **`ERROR: permission denied for schema public (SQLSTATE 42501)`** (`REVOKE CREATE ON SCHEMA public FROM PUBLIC`) |
| `7` | `NULL` argument & SQL metacharacter payload (`'kek_v1'' OR 1=1--'`) passed to `STRICT` function | **`adv_strict_null_and_metachar_safe: true`** (`NULL -> NULL` without body execution; metacharacter returns `0` via typed `TEXT` + `OPERATOR(pg_catalog.=)`) |

### 3.2 `SPIKE-T03-02` — `10,000`-Organization Scale Benchmark & Epistemic Classification

| Operation (`PG 16.15`, Single-Node Local Linux VM) | RC9 Sequential Baseline | `PROPOSED` `ADR-CAND-12` Architecture | Evidence Classification |
|---|---:|---:|---|
| **`Snapshot.Refresh` (`3` mutated orgs at `10,000` seeded orgs)** | `1,003.28 ms` measured at `1,000` orgs; **`~10,032.8 ms` (`[HYPOTHESIS — linear extrapolation to 10,000 orgs]`)** | **`2.46 ms`** (`2,456 µs` `config_changelog` delta + `3` targeted `SetOrgRLSTx`) | **`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`** *(single-node local socket; multi-AZ network RTT `[UNVERIFIED]`)* |
| **Email / Principal Login Lookup (`10,000` seeded orgs)** | **`2,406.16 ms`** (`O(N_orgs)` scan) | **`0.72 ms`** (`tanpopo_lookup_login_candidates`; `Index Scan 0.023 ms, shared hit=4`) | **`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`** |
| **Pending Outbox Org Claim (`5` active of `10,000` orgs)** | `O(N_orgs)` sequential poll | **`1.58 ms`** (`Index Only Scan` on `idx_outbox_org_pending`, `Heap Fetches: 0`) | **`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`** |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Hardened Schema, Database Lockdown & `5`-Role Topology

1. **Dedicated Schema & Database-Level Surface Lockdown (`tanpopo migrate up`):**
   ```sql
   REVOKE CREATE ON SCHEMA public FROM PUBLIC;
   REVOKE TEMP ON DATABASE tanpopo FROM PUBLIC;
   CREATE SCHEMA IF NOT EXISTS tanpopo AUTHORIZATION tanpopo_migrator;
   REVOKE ALL ON SCHEMA tanpopo FROM PUBLIC;
   ```
   - All Tanpopo tables, views, sequences, types, and functions live inside **`SCHEMA tanpopo`** (never `public`). Revoking `TEMP` on the database prevents any runtime connection from creating `pg_temp` tables, views, operators, or functions!
2. **`5`-Role Least-Privilege PostgreSQL Topology:**
   - **`tanpopo_migrator` (DDL Migration Runner Only):** Executes `tanpopo migrate up`, provisions `SCHEMA tanpopo` and `tanpopo_definer` functions, and **never** runs in serving pods (`disconnected before CheckServingReady()`).
   - **`tanpopo_definer` (`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS`):** Owns **only** the `16` audited `SECURITY DEFINER` functions in `SCHEMA tanpopo` plus internal `0`-runtime-grant helper primitives (`tanpopo.db_unix_now_ms()` authoritative RDBMS `clock_timestamp()` and `tanpopo.ed25519_*` bounded curve helpers), and is the **sole** role holding `INSERT, UPDATE` on `tanpopo.tombstone_witness_entries` (`0` runtime roles hold `DELETE` across `20` WORM/lifecycle/audit/identity tables including `tombstone_witness_entries`, `legal_hold_matters`, `legal_hold_custodians`, `vault_kek_registry`, `admin_sessions`, `admin_change_requests`, `audit_chain_heads`, `audit_partition_seals`, and `audit_events`). **`0` roles are ever `GRANT`ed membership in `tanpopo_definer`** (`verified at boot via SELECT COUNT(*) FROM pg_catalog.pg_auth_members WHERE roleid = 'tanpopo_definer'::regrole`).
   - **`tanpopo_dp_app` (`LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS`):** Used exclusively by Data-Plane gateway pods (`SELECT/INSERT/UPDATE` on Data-Plane ledger/outbox/snapshot tables under `FORCE RLS`; `EXECUTE` **only** on `#3, #4, #7, #9, #12` below; `0` `EXECUTE` grants on `ed25519_*` or `db_unix_now_ms()`).
   - **`tanpopo_cp_tenant_app` (`LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS`):** Used by Control-Plane tenant-scoped API handlers, auth flows, and background tenant workers (`FORCE RLS` enforced via `SET LOCAL app.current_org_id = $1`; `0` direct table privileges (`NONE`) on `tombstone_witness_entries` — preventing cross-tenant witness enumeration; `EXECUTE` **only** on `#2, #3, #4, #7, #8, #9, #10, #11, #12, #13, #14, #16`; `0` `EXECUTE` grants on `ed25519_*` or `db_unix_now_ms()`).
   - **`tanpopo_cp_ops_app` (`LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS`):** Dedicated small pool (`max_conns = 8`) inside Control-Plane pods reachable **exclusively** through `SystemOpsStore` after cryptographic verification of a `SYSTEM`-scope principal (`OPERATOR` / `SECURITY_REVIEWER`) session token (`Argon2id` + mandatory MFA; step-up `mfa_age_sec <= 900` verified against authoritative RDBMS `tanpopo.db_unix_now_ms()` for `KEK` retirement, backup restore/drill, witness genesis/rotation/recovery, or Four-Eyes approvals). Holds `EXECUTE` on `#1, #2, #3, #4, #5, #6, #7, #8, #9, #10, #15, #16` + `SYSTEM`-scope tables (`SELECT`-only on `tombstone_witness_entries` — `0` direct witness writes; `0` `EXECUTE` grants on `ed25519_*` or `db_unix_now_ms()`), and **remains `NOBYPASSRLS`** so it still cannot `SELECT *` raw tenant rows across `FORCE RLS` tables!
3. **Startup Privilege, Kernel Role/Definer Timeouts & Pool Hygiene Gate (`CheckNonPrivilegedRole` v2 + `pgxpool` Reset):**
   - At startup (`before CheckServingReady()`), every configured pool (`dp`, `cp_tenant`, `cp_ops`) fails closed if `rolsuper`, `rolbypassrls`, `rolcreaterole`, `rolcreatedb`, or `rolinherit` is `true`, if `has_database_privilege(current_user, current_database(), 'TEMP')` is `true`, if `pg_has_role(current_user, 'tanpopo_definer', 'MEMBER')` is `true`, or if `tanpopo_definer.rolcanlogin` is `true`.
   - All `3` runtime login roles enforce database-kernel `ALTER ROLE ... SET lock_timeout = '2000ms'`, `idle_in_transaction_session_timeout = '15000ms'`, and `statement_timeout = '30000ms'`, and every `pgxpool.Config` registers `AfterRelease` executing `DISCARD ALL` (or `RESET ALL; DEALLOCATE ALL` under transaction-pooled proxies), guaranteeing `0` residual `app.*` GUCs across pooled borrows.

### 4.2 Mandatory `SECURITY DEFINER` Function Hardening Contract (`16`-Function Allowlist)

Every function in the `16`-function allowlist MUST satisfy **all `9` compile-time & CI-checked invariants** (`enforced by scripts/ci/check.go --rls-definer-allowlist` and `validate_teep04.py`):
1. Explicit schema placement (`CREATE FUNCTION tanpopo.tanpopo_<name>(...)`).
2. **`SECURITY DEFINER`** owned by `tanpopo_definer` (`NOLOGIN BYPASSRLS`).
3. **`SET search_path = pg_catalog, pg_temp`** plus mandatory **`SET lock_timeout = '2000ms'`** and **`SET statement_timeout = '5000ms'`** in `pg_proc.proconfig` (preventing both `public`/`pg_temp` shadowing and unbounded CPU/lock amplification).
4. **100% Schema-Qualified Identifiers, `COLLATE "C"` Canonical Ordering & Operators:** Every table is referenced as `tanpopo.<table_name>`, every built-in function as `pg_catalog.<fn>`, every security-critical lexicographical comparison under explicit `COLLATE "C"`, and every comparison operator inside predicates as **`OPERATOR(pg_catalog.=)`** / `OPERATOR(pg_catalog.<=)`.
5. **`PARALLEL RESTRICTED`** (`and STRICT on all non-nullable-arg locators/counters/finalizers; explicit NOT NULL validation on nullable-arg witness stagers #14 & #15`).
6. **Zero Dynamic SQL & Bounded Internal Crypto Primitives:** `LANGUAGE sql` or static `LANGUAGE plpgsql` **without** `EXECUTE` string interpolation; internal `tanpopo.ed25519_*` helpers enforce `0` runtime `EXECUTE` grants and hard `<= 256`/`253`-step domain bounds (`SQLSTATE 22003` on out-of-range inputs).
7. **`REVOKE ALL ON FUNCTION ... FROM PUBLIC`** followed by explicit per-role `GRANT EXECUTE` solely to the minimum required role(s) below (**never** relying on caller-settable `app.is_instance_operator` GUCs for privilege gating!).
8. **Authoritative RDBMS Temporal Boundary:** Every time-sensitive check (session absolute/idle expiry, `<= 900s` Step-Up MFA freshness, PAT/enrollment/OIDC state/Four-Eyes `expires_at_ms`, and witness `[-300s, +60s]` skew) evaluates against `tanpopo.db_unix_now_ms()` (`pg_catalog.clock_timestamp()`), **never** trusting caller-supplied `p_occurred_at_ms` or `p_now_ms` for authorization freshness.
9. **Zero Secret or Payload Columns Returned:** Returns **only** `BIGINT` counts/sequences, booleans, global kill-switch metadata, or `(org_id)` / scope routing locators.

| # | Audited Function (`SCHEMA tanpopo`) | Granted Runtime Role(s) | Exact Return Signature & Security Invariant |
|---|---|---|---|
| `1` | `tanpopo_count_kek_dependents(p_kek_id VARCHAR)` | **`tanpopo_cp_ops_app` ONLY** | Asserts empty `app.current_org_id`; returns `BIGINT` count across `tanpopo.org_encryption_keys` + passed `tanpopo.backup_verification_runs` (`0` rows leaked; `FND-001`). |
| `2` | `tanpopo_lookup_login_candidates(p_email_hmac BYTEA)` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Plane-isolated `HMAC-SHA256` blind-index locator (`cp_ops_app` -> active `SYSTEM` only; `cp_tenant_app` -> active `TENANT` + `ACTIVE` orgs only; `0` Argon2id/MFA secrets returned). |
| `3` | `tanpopo_lookup_enrollment_org(p_token_hash BYTEA)` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Plane-isolated active digest locator (`dp_app` -> `VIRTUAL_KEY`; `cp_ops_app` -> `SYSTEM` `PAT`/`SAK`; `cp_tenant_app` -> unused `MEMBER_ENROLLMENT`, `TENANT` `PAT`/`SAK`, `SCIM_TOKEN`; `0` verifiers returned). |
| `4` | `tanpopo_list_active_global_killswitches()` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Returns active `SYSTEM` (`org_id IS NULL`) emergency kill-switches (`FND-008`, `BRULE-051`). |
| `5` | `tanpopo_count_extension_dependents(p_package_id VARCHAR, p_installation_id VARCHAR)` | **`tanpopo_cp_ops_app` ONLY** | Asserts empty `app.current_org_id`; returns `BIGINT` cross-org reference count (`0` tenant names leaked). |
| `6` | `tanpopo_count_adapter_or_model_dependents(p_entity_kind VARCHAR, p_entity_id VARCHAR)` | **`tanpopo_cp_ops_app` ONLY** | Asserts empty `app.current_org_id`; counts non-`DELETED` bindings via leading partial indexes before retiring global catalog/adapter entries. |
| `7` | `tanpopo_claim_pending_outbox_orgs(p_queue_kind VARCHAR, p_now_ms BIGINT, p_limit INT)` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Clamps `p_limit <= 256`; starvation-free locator across `'WEBHOOK_OUTBOX'`, `'ROLLUP_DIRTY'`, `'BATCH_JOBS'`, `'MEDIA_JOBS'`, `'LEASE_QUARANTINE'`, and `'TTL_CLEANUP'` (`FND-005`, `FND-009`). |
| `8` | `tanpopo_list_expired_rotation_orgs(p_now_ms BIGINT, p_limit INT)` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Clamps `p_limit <= 256`; starvation-free reaper locator filtering out terminal `EXPIRED`/`REVOKED` `virtual_keys` (`FND-002`). |
| `9` | `tanpopo_list_changelog_org_deltas(p_since_epoch BIGINT, p_limit INT)` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Cold-boot active `organizations` bootstrap (`p_since_epoch <= 0`) + monotonic `config_changelog` delta feed including `org_id IS NULL` global epochs (`ARCH-006`). |
| `10` | `tanpopo_resolve_admin_session(p_session_token_sha256 BYTEA)` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Plane-isolated pre-auth `__Host-tanpopo_session` digest -> `(session_id, scope_kind, org_id, principal_id)` locator (`cp_ops_app` -> `SYSTEM` only; `cp_tenant_app` -> active `TENANT` only; `0` CSRF secrets returned). |
| `11` | `tanpopo_resolve_oauth_state(p_state VARCHAR)` | `tanpopo_cp_tenant_app` | Pre-auth pending OIDC / SAML `state` / `InResponseTo` -> active `(session_id, org_id, target_kind, target_id)` locator (`0` PKCE verifiers returned). |
| `12` | `tanpopo_resolve_wif_policy(p_issuer_url TEXT, p_audience VARCHAR)` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app` | Pre-auth `/v1/sts/token` enabled Workload Identity trust-policy `(policy_id, org_id, project_id)` locator over active org/project. |
| `13` | `tanpopo_resolve_saml_idp(p_org_slug VARCHAR, p_idp_slug VARCHAR)` | `tanpopo_cp_tenant_app` | Pre-auth tenant-namespaced `/admin/v1/auth/saml/{orgSlug}/{idpSlug}/*` `(org_id, idp_id)` locator. |
| `14` | `tanpopo_stage_tenant_tombstone_witness(...)` | `tanpopo_cp_tenant_app` | Zero-trust tenant `PREPARED_PENDING_WITNESS` stager enforcing `SHA-256` caller session/token preimage, `<= 900s` Step-Up MFA, RBAC/Four-Eyes/Legal-Hold/generation gates, **pre-lock in-DB `tanpopo.ed25519_verify_rfc8032`**, and `< 2 ms` Level-`7` `pg_advisory_xact_lock(7482910455182901)`. |
| `15` | `tanpopo_stage_system_tombstone_witness(...)` | **`tanpopo_cp_ops_app` ONLY** | Zero-trust `SYSTEM` witness stager enforcing `SYSTEM` `SHA-256` MFA session preimage + `OPERATOR`/`SECURITY_REVIEWER` role + **in-DB `tanpopo.ed25519_verify_rfc8032`** for `WITNESS_GENESIS_ANCHOR`, `MASTER_KEK_RETIRED`, dual-signed `WITNESS_KEY_ROTATED`, and `2-of-N` quorum `WITNESS_KEY_EMERGENCY_RECOVERY`. |
| `16` | `tanpopo_finalize_tombstone_witness_sync(...)` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Step-3 row-scoped `'PREPARED_PENDING_WITNESS' -> 'APPLIED_AND_SYNCED'` finalizer (`0` global witness lock; caller preimage + tenant `org_id_digest` isolation). |

### 4.3 Decoupled `SYSTEM` Principal Identity, Strong Operator Auth & Multi-Org `role_bindings` (`FND-007`)

1. **`principals` Schema & `FORCE RLS` Policy:**
   - `org_id TEXT NULL` governed by `CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL) OR (scope_kind = 'TENANT' AND org_id IS NOT NULL))`.
   - `FORCE RLS` policy on `tanpopo.principals`:
     - Under `tanpopo_cp_tenant_app`: `USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true))` (`cannot read or mutate SYSTEM principals!`).
     - Under `tanpopo_cp_ops_app`: `USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')` (`cannot read TENANT principals unless switching to tenant pool!`).
2. **Mandatory `SYSTEM` Operator Authentication Strength:**
   - Every `SYSTEM`-scope `OPERATOR` or `SECURITY_REVIEWER` principal enforces **`Argon2id` (`m=65536 KiB, t=3, p=4`)** (or OIDC federation bound to hardware-backed `acr` claim) **plus mandatory phishing-resistant `WebAuthn/Passkey` or `TOTP` MFA (`FEAT-060`)**, short session lifetime (`<= 8h` idle `<= 30m`), IP/UA binding audit logging, and fresh MFA step-up (`<= 15 min`) before invoking `tanpopo_cp_ops_app` destructive or key-lifecycle operations.
   - `org_1` has `0` foreign-key ties to `SYSTEM` principals and can be suspended or crypto-shredded (`FEAT-074`) cleanly (`targeting FND-007`).
3. **Multi-Scope `role_bindings` (`PG-009`, `PG-010`):** Maps `(principal_id, scope_type [SYSTEM | ENTERPRISE | ORG | ORG_UNIT | PROJECT], scope_id, role)` cleanly without overloading `org_1`.

### 4.4 `audit_chain_heads`, `audit_partition_seals` (`ARCH-010`) & `20`-Index PG Pack (`1 + 7 + 12`, `ARCH-011`)

- **`tanpopo.audit_chain_heads` & `tanpopo.audit_partition_seals`:** Serialize per-org and `SYSTEM`-scope JCS hash-chain appends in `O(1)` and seal closed monthly partitions with `Ed25519` signatures so cold `WORM` archival (`ADR-CAND-24`) never breaks `VerifyAuditChain` (`NFR-007`).
- **`20`-Index PostgreSQL Remediation Pack (`1 + 7 + 12`, `DOC-04 §3.4`):** Provisions `1` `FND-001` KEK index (`idx_org_encryption_keys_kek_id`), `7` `ARCH-OBS-01` hot-path partial/composite PG indexes, and `12` missing RC9 SQLite-parity PG indexes, enforced by `scripts/ci/check.go --schema-parity` (`FND-011`).

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Closes `FND-001` (`KEK` retirement `0`-count hazard + TOCTOU), `FND-002` (`10,000`-org login & refresh scalability), and `FND-007` (`org_1` FK deadlock) **while eliminating `SECURITY DEFINER` `search_path`/`pg_temp` shadowing and caller GUC spoofing via PostgreSQL-enforced 3-role separation** (`verified across 7/7 adversarial negative cases in SPIKE-T03-01`).

### 5.2 Trade-Offs & Residual Risks (`[UNVERIFIED]` External Boundaries Disclosed)
- **Managed PostgreSQL Migration Bootstrap (`[UNVERIFIED]` at runtime on AWS RDS / GCP CloudSQL / Azure PG in `TEEP-03`):** Creating `ROLE tanpopo_definer BYPASSRLS` and `3` login roles during `tanpopo migrate up` requires `tanpopo_migrator` to hold `rds_superuser`, `cloudsqlsuperuser`, `azure_pg_admin`, or standard PG superuser during migration execution. Compatibility is grounded in vendor documentation (`[VENDOR_CLAIM]`), while runtime CI verification against live cloud-managed PG instances remains `[UNVERIFIED]` until post-gate infrastructure testing. `tanpopo doctor` verifies all role flags, `0` `tanpopo_definer` memberships, `REVOKE TEMP`, and `proconfig` `search_path = pg_catalog, pg_temp` before serving.
- **Connection Pool Footprint (`3` Logical Pools):** Splitting into `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, and `tanpopo_cp_ops_app` adds a small dedicated `cp_ops` pool (`2..8` connections per Control-Plane pod) — negligible overhead (`<= 16` connections across a 2-pod HA Control Plane) in exchange for kernel-grade PostgreSQL ACL isolation.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur during post-gate verification:

1. **`SECURITY DEFINER` Escalation or Cross-Tenant Leakage (`BRULE-030`):** Any adversarial test under `tanpopo_dp_app` or `tanpopo_cp_tenant_app` executes an operator-only `SECURITY DEFINER` function, hijacks `pg_temp`/`public` resolution, assumes `tanpopo_definer`, bleeds `app.*` GUCs across `pgxpool` borrows, or extracts secret ciphertexts, password hashes, tenant names, or unauthorized cross-tenant rows.
2. **`KEK` Retirement Race Failure (`NFR-011`):** Concurrent chaos test firing `50` parallel `CreateOrganization` / `RotateProjectDEK` requests during `POST /admin/v1/ops/kek/retire` allows `>= 1` DEK or backup manifest row to remain wrapped under a `RETIRED_SCRUBBED` KEK without `409` rejection.
3. **`10,000`-Org Scale Target Miss (`NFR-009`):** Multi-node runtime benchmark (`currently [UNVERIFIED] across network hops`) exceeds `25 ms` `p99` for incremental `Snapshot.Refresh` or `50 ms` `p99` for global extension quarantine commit + broadcast (`FND-008`).
