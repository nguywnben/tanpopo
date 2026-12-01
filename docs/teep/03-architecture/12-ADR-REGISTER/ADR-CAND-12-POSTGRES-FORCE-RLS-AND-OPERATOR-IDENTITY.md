# ADR-CAND-12: PostgreSQL `16` `FORCE RLS` Defense-in-Depth, `tanpopo_definer` Scoped `SECURITY DEFINER` Boundary & Decoupled `SYSTEM` Operator Identity

- **ADR ID:** `ADR-CAND-12`
- **Upstream Decision ID:** `DEC-CAND-12` (`OQ-12` — PostgreSQL `FORCE RLS` & Instance-Operator Identity Architecture (`ARCH-OBS-01` & `FND-001`))
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-02=SCEN-E` (`153/153` features)
- **Status:** **`PROPOSED — Awaiting Founder & Coordinator Approval at TEEP-03 Architecture Review Gate`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`5` Primary + `2` Companion):** `FEAT-059`, `FEAT-060`, `FEAT-070`, `FEAT-074`, `FEAT-095` *(plus `FEAT-058`, `FEAT-114`)*
- **Architectural Enablers:** `ARCH-006` (Incremental `ConfigSnapshot` Deltas), `ARCH-010` (`audit_chain_heads` & `audit_partition_seals`), `ARCH-011` (`tanpopo_definer` Scoped `SECURITY DEFINER` Functions & PG Index Pack), `ARCH-016` (Partitioned Outbox Claiming)
- **Non-Functional Requirements:** `NFR-001` (Cluster Throughput), `NFR-003` (`< 5s` Cluster Revocation), `NFR-007` (Erasure Without Chain Corruption), `NFR-009` (`10,000`-Org Scale `< 25 ms` Refresh `[HYPOTHESIS]`), `NFR-011` (`KEK` Retirement Safety), `NFR-016` (Dual-DB Parity)
- **Foundational Backlog & Historical QA Debt:** `FND-001` (`DEF-072`), `FND-002` (`ARCH-OBS-01`, `DEF-081`), `FND-007` (`DEF-041` `org_1` Operator FK Deadlock), `FND-008`, `FND-009`, `PG-009`, `PG-010`, `COND-PO-01`, `COND-PO-02`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-028`, `BRULE-030`, `BRULE-031`, `BRULE-032`, `BRULE-033`, `BRULE-048`, `BRULE-051`, `BRULE-055`
- **Relationship to Historical ADRs:** Extends and scales [`ADR-0003`](../../../architecture/adr/0003-dual-mode-persistence-and-cluster-state.md) (`PostgreSQL 16 FORCE RLS`) and [`ADR-0006`](../../../architecture/adr/0006-immutable-config-snapshots-and-fast-revocation.md) without weakening `NOBYPASSRLS` application isolation.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified & Runtime-Reproduced RC9 Defects

Frozen RC9 (`ac9ae87a`) enforces strict tenant isolation in PostgreSQL `16` by running all runtime SQL connections under an unprivileged `NOBYPASSRLS` role (`tanpopo_app`, verified at boot by `CheckNonPrivilegedRole`) against tenant tables configured with `ENABLE ROW LEVEL SECURITY` + `FORCE ROW LEVEL SECURITY` (`USING (org_id = current_setting('app.current_org_id', true))`). Forensic review (`TEEP-01`) and non-destructive ephemeral PostgreSQL `16` reproduction (`SPIKE-T03-01` & `SPIKE-T03-02`) confirmed three critical architectural defects:

1. **`FND-001` (`DEF-072`) — Silent `0`-Row `FORCE RLS` Blindness During Master `KEK` Retirement (`[SOURCE_VERIFIED]` + `[RUNTIME_VERIFIED_SCOPED]` in `SPIKE-T03-01`):**
   - [`internal/admin/http/ops_lifecycle.go`](../../../../internal/admin/http/ops_lifecycle.go) (`line 196`) executes `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = ?` inside `withOperatorReadTx`, which leaves `app.current_org_id = ''`. Because `org_encryption_keys` (`0001_full_schema_rls_partitions.sql:1363-1367`) enforces `FORCE ROW LEVEL SECURITY`, PostgreSQL silently filters out all tenant rows and returns **`0`**, allowing an operator to retire an active Master `KEK` while tenant `Org DEK`s (which in turn wrap `project_encryption_keys`) still depend on it! Compounding hazards: active backup envelope manifests referencing `kek_key_id` are not counted, no DB-level `KEK` state row prevents concurrent `CreateOrgDEK` TOCTOU writes during retirement, `serve.go:359` mislabels `TANPOPO_MASTER_KEY_PREVIOUS` as `"kek_prev_0"`, and `RetireKEK` zeroes RAM on only the local Control-Plane node (`BRULE-032`).
2. **`FND-002` (`ARCH-OBS-01`) — `18` Sequential `O(N_orgs)` `SetOrgRLSTx` Loops & Missing Indexes (`[SOURCE_VERIFIED]` + `[RUNTIME_VERIFIED_SCOPED]` in `SPIKE-T03-02`):**
   - Because `tanpopo_app` cannot query across tenants in a single statement, RC9 iterates sequentially across `SELECT id FROM organizations` (`18` loops across `snapshot/manager.go:857`, `iam/auth/local.go:815,1388`, webhook outbox workers, audit verifiers, and TTL cleaners). On `ConfigSnapshot.Refresh`, every Data-Plane pod executes **`2 + 7 * N_orgs` sequential SQL queries** — extrapolated at **`~10.03 seconds` (`1,003.28 ms` measured at `1,000` orgs; `70,002` round-trips at `10,000` orgs)** (`SPIKE-T03-02`), while email login scans up to `2 * N_orgs` transactions (`2,406.16 ms` measured at `10,000` orgs)!
3. **`FND-007` (`DEF-041`) — Bootstrap `org_1` Instance-Operator Foreign-Key Deadlock (`[SOURCE_VERIFIED]`):**
   - RC9 binds instance-level `OPERATOR` accounts to `principals.org_id = 'org_1'` (`NOT NULL` FK to `organizations`). Attempting to suspend or crypto-shred `org_1` either violates foreign-key constraints or destroys the instance operator's login identity, and `PG-009` forces `SYSTEM` audit views through tenant-scoped selectors.

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Patch `FND-001` with Another `O(N_orgs)` Loop & Keep RC9 Loops | Option B: Grant `BYPASSRLS` to `tanpopo_app` (or Add Second Live `BYPASSRLS` App Pool) | Option C: Remove `FORCE RLS` from `principals`, `org_encryption_keys`, & Config Tables | Option D (`PROPOSED`): Strict `NOBYPASSRLS` `tanpopo_app` + `NOLOGIN BYPASSRLS` `tanpopo_definer` Narrow `SECURITY DEFINER` Functions + `SYSTEM` Principal Decoupling + Incremental Deltas |
|---|---|---|---|---|
| **Tenant Isolation Defense-in-Depth (`BRULE-030`)** | Preserved, **except** TOCTOU gap on new org creation mid-loop | **SEVERE REGRESSION:** any missing `WHERE org_id = $1` leaks all `10,000` tenants | **SEVERE REGRESSION:** removes DB-enforced RLS from highest-value auth/key tables | **Maximum:** `tanpopo_app` stays `100%` `NOBYPASSRLS`; `tanpopo_definer` is `NOLOGIN` and exposes `0` raw secret/payload rows |
| **`FND-001` `KEK` Retirement Correctness (`BRULE-032`)** | **Fails TOCTOU** if `org_k` created concurrently during loop | Correct if locked, unsafe TCB | Correct if locked, unsafe TCB | **`100%` Atomic & Race-Free:** `vault_kek_registry` `FOR UPDATE` state lock + atomic cross-org `SECURITY DEFINER` count |
| **`10,000`-Org Snapshot Refresh & Login (`NFR-009`)** | **Fails:** `~10.03 s` refresh (`70,002` queries/pod); `2.41 s` login | `< 5 ms`, unsafe | `< 5 ms`, unsafe | **`2.46 ms` incremental refresh (`~4,085x` faster); `3,346x` faster blind-index login (`[RUNTIME_VERIFIED_SCOPED]`)** |
| **Dual-Engine (`SQLite` + `PG16`) Parity** | Identical loops | Divergent security posture | Divergent | **`1:1` Go repository port interface:** SQLite runs single-DB SQL; PG16 calls audited `tanpopo_*` SQL functions + same `SetOrgRLSTx` |
| **Managed Cloud PG (`RDS` / `CloudSQL` / `CNPG`) Compatibility** | Works | Often blocked or audited as finding | Works | **Works (`NOSUPERUSER NOLOGIN BYPASSRLS` supported on AWS RDS `rds_superuser`, GCP CloudSQL, Azure PG, & self-hosted PG16)** |
| **Verdict** | **Rejected** | **Rejected (`CONSTRAINTS.md` violation)** | **Rejected (`SPEC-SEC-03` violation)** | **Recommended (`PROPOSED`)** |

### 2.2 Detailed Evaluation of Options

1. **Option A — Keep `O(N_orgs)` Loops & Loop Over Orgs in `handleRetireMasterKEK`:**
   - *Analysis:* Even if `handleRetireMasterKEK` iterated over `organizations`, under PostgreSQL `READ COMMITTED` (or even `REPEATABLE READ` without table-level serialization) a concurrent `POST /admin/v1/organizations` transaction can commit a brand-new `org_new` + `org_encryption_keys` row wrapped under `kek_old` *after* the `organizations` list was read, resulting in permanent unrecoverable `DEK` loss when `kek_old` is retired! And `~10.03 s` snapshot refreshes make `NFR-009` impossible.
2. **Option B — Grant `BYPASSRLS` to an Active Application Connection Pool:**
   - *Analysis:* Violates `ADR-0003` and `CheckNonPrivilegedRole()`. Giving Go application handlers a live `BYPASSRLS` SQL pool turns every future SQL query into a single-point cross-tenant data-breach risk.
3. **Option C — Drop `FORCE RLS` on Auth, Key, and Routing Tables:**
   - *Analysis:* Surrenders PostgreSQL `FORCE RLS` on the exact tables (`org_encryption_keys`, `secret_credentials`, `principals`, `virtual_keys`) that `FORCE RLS` exists to protect.
4. **Option D (`PROPOSED`) — `NOBYPASSRLS` `tanpopo_app` + `NOLOGIN BYPASSRLS` `tanpopo_definer` Narrow `SECURITY DEFINER` Catalog + `SYSTEM` Principal Separation + Incremental Snapshot Deltas:**
   - *Analysis:* Uses PostgreSQL's canonical high-assurance security pattern: the login role (`tanpopo_app`) holds **`NOBYPASSRLS`** and **zero DDL privileges**, while DDL migrations create a **`NOLOGIN`** role (`tanpopo_definer`) owning `8` tiny, immutable, SQL-injection-proof `SECURITY DEFINER` functions that return **only** integer reference counts, global kill-switch IDs, or `(org_id)` routing locators — **never** returning secret ciphertexts, password hashes, prompts, or tenant business payloads! Every subsequent tenant data read/mutation continues to execute as `tanpopo_app` inside `SET LOCAL app.current_org_id = $1`.

---

## 3. Empirical Spike & Primary-Source Evidence (`SPIKE-T03-01` & `SPIKE-T03-02`)

Both spikes were executed non-destructively against isolated ephemeral PostgreSQL `16.15` instances (`0` touches to real/persistent data; full transcripts in [`SPIKE-T03-01`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-01-PG16-FORCE-RLS-KEK-RETIREMENT.md) and [`SPIKE-T03-02`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-02-PG16-10000-ORG-RLS-SCALABILITY.md)):

### 3.1 `SPIKE-T03-01` — Non-Destructive `FND-001` Reproduction & `tanpopo_definer` Verification (`[RUNTIME_VERIFIED_SCOPED]`)

1. **Confirmed `FND-001` Hazard:** Seeded `3` organizations (`org_fnd1_a` already on `kek_v2`, plus `org_fnd1_b` and `org_fnd1_c` with **`2`** active `org_encryption_keys` wrapped under `kek_v1`). Executing RC9's exact query (`SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = 'kek_v1'`) as `tanpopo_app` (`NOBYPASSRLS`, `app.current_org_id = ''`) returned **`0`** instead of **`2`**, confirming `[SUSPECTED_RUNTIME_RISK]` -> `[RUNTIME_VERIFIED_SCOPED]`! Also proved that a `SECURITY DEFINER` function owned by `tanpopo_owner` (`NOBYPASSRLS`) fails (`SQLSTATE 42501: permission denied to set parameter "row_security"`).
2. **Verified Remediation:** Provisioned `tanpopo_definer` (`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS`), `vault_kek_registry`, and `tanpopo_count_kek_dependents('kek_v1')`. Calling retirement under `tanpopo_app` returned exact count **`2`** (`HTTP 409 org_deks_not_rewrapped`) with `0` raw rows leaked, rejected direct tenant-session calls (`42501`), rejected concurrent `CreateOrgDEK` inserts referencing `DECRYPT_ONLY_REWRAPPING` `kek_v1` (`SQLSTATE 23514`), and returned **`0`** after rewrapping both remaining org DEKs to `kek_v2`!

### 3.2 `SPIKE-T03-02` — `10,000`-Organization Scale Benchmark (`[RUNTIME_VERIFIED_SCOPED]`)

| Operation at `N = 10,000` Seeded Organizations (`PG16.15`) | RC9 Sequential `SetOrgRLSTx` Baseline | `PROPOSED` `ADR-CAND-12` Architecture | Measured Speedup (`[RUNTIME_VERIFIED_SCOPED]`) |
|---|---:|---:|---:|
| **`Snapshot.Refresh` (`3` mutated orgs delta)** | `~10,032.8 ms` *(extrapolated from `1,003.28 ms` measured at `1,000` orgs)* | **`2.46 ms`** (`2,456 us` `config_changelog` delta + targeted `SetOrgRLSTx`) | **`~4,085x` faster** (`10x` under `< 25 ms` `NFR-009` target) |
| **Email / Principal Login Lookup** | `2,406.16 ms` (`O(N_orgs)` scan across `10,000` orgs) | **`0.72 ms`** (`tanpopo_lookup_login_candidates` over `principal_login_directory`; `Index Scan 0.023 ms, shared hit=4`) | **`3,346x` faster** |
| **Pending Outbox Org Claim (`5` active of `10,000` orgs)** | `O(N_orgs)` sequential poll | **`1.58 ms`** (`Index Only Scan` on `idx_outbox_org_pending`, `Heap Fetches: 0`) | Eliminates idle-tenant polling (`FND-009`) |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Role Topology & Startup Privilege Gate

1. **`tanpopo_migrator` (DDL Migration Execution Only):** Runs schema migrations (`tanpopo migrate up`), creates/updates `tanpopo_definer` functions, and disconnects before `CheckServingReady()`.
2. **`tanpopo_definer` (`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION BYPASSRLS`):** Cannot accept client TCP/socket logins (`NOLOGIN`). Owns **only** the `8` audited `SECURITY DEFINER` locator/counter functions below, each hardened with `SET search_path = pg_catalog, public`, `REVOKE ALL ON FUNCTION ... FROM PUBLIC`, and `GRANT EXECUTE ON FUNCTION ... TO tanpopo_app`.
3. **`tanpopo_app` (`LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS`):** Sole runtime pool identity used by Control-Plane and Data-Plane pods. `CheckNonPrivilegedRole` continues failing startup closed if `tanpopo_app` has `rolsuper` or `rolbypassrls`!

### 4.2 Canonical `8`-Function Audited `SECURITY DEFINER` Allowlist (`scripts/ci/check.go`)

Zero dynamic SQL (`EXECUTE format(...)` prohibited); zero secret, credential, prompt, or ledger payload columns returned:

1. **`tanpopo_count_kek_dependents(p_kek_id TEXT) RETURNS BIGINT`:**
   - Paired with `vault_kek_registry` `FOR UPDATE` state lock (`LC-09`: `'STAGED' -> 'ACTIVE_PRIMARY' -> 'DECRYPT_ONLY_REWRAPPING' -> 'RETIRED_SCRUBBED'`, blocking any new `org_encryption_keys` or `backup_envelope_manifests` inserts from binding a `DECRYPT_ONLY_REWRAPPING`/`RETIRED_SCRUBBED` KEK via trigger/FK check!), returns exact `COUNT(*)` across `org_encryption_keys(kek_key_id)` + active `backup_envelope_manifests(kek_key_id)` (`targeting FND-001 remediation`; `project_encryption_keys` are wrapped under `Org DEK` `org_dek_version` and inherit protection transitively). Also paired with `<kek_id>=<base64_key>` explicit ID parsing in `TANPOPO_MASTER_KEY_PREVIOUS` (`remediating serve.go:359`) and cluster-wide `config_changelog` + Valkey `KEY_RETIRE` broadcast (`NFR-011`).
2. **`tanpopo_lookup_login_candidates(p_identifier_hmac BYTEA) RETURNS TABLE(principal_id TEXT, scope_kind TEXT, org_id TEXT)`:**
   - Queries blind-indexed **`principal_login_directory (identifier_hmac, principal_id, scope_kind, org_id)`** (`HMAC-SHA256` keyed by instance pepper) returning bounded `(principal_id, scope_kind, org_id)` locators (`0` Argon2id password hashes or MFA secrets returned; subsequent verification runs inside `SetOrgRLSTx(org_id)` or `SYSTEM` scope with constant-time dummy-hash verification on `0` matches per `BRULE-030`).
3. **`tanpopo_lookup_enrollment_org(p_token_or_cert_sha256 BYTEA) RETURNS TABLE(org_id TEXT, credential_kind TEXT)`:**
   - Resolves incoming `pat_tp_*`, `sak_tp_*`, `scim_tp_*`, OAuth, or Fleet/WIF enrollment token digests to their owning `org_id` in `O(1)` (`targeting FND-012 remote CLI auth remediation without scanning orgs`).
4. **`tanpopo_claim_pending_outbox_orgs(p_queue_kind TEXT, p_now_ms BIGINT, p_limit INT) RETURNS TABLE(org_id TEXT)`:**
   - Uses partial indexes on `webhook_event_outbox`, `notification_outbox`, `async_batch_jobs`, and `ttl_expiry_queue` to return **only** `org_id`s with ready pending work (`<= p_limit`), after which workers claim rows strictly inside `SetOrgRLSTx(org_id)` (`FOR UPDATE SKIP LOCKED`, targeting `FND-009` remediation).
5. **`tanpopo_list_active_global_killswitches() RETURNS TABLE(target_kind TEXT, target_id TEXT, reason_code TEXT, updated_at_ms BIGINT)`:**
   - Enables `O(1)` cluster-wide global extension quarantine / emergency containment synchronization (`FND-008`, `BRULE-051`) across all pods without scanning `10,000` organizations.
6. **`tanpopo_count_extension_dependents(p_package_id TEXT, p_version TEXT) RETURNS BIGINT`:**
   - Returns cross-org reference count (`0` tenant names leaked!) before an instance `OPERATOR` purges an unreferenced global extension binary from host cache.
7. **`tanpopo_count_adapter_or_model_dependents(p_entity_kind TEXT, p_entity_id TEXT) RETURNS BIGINT`:**
   - Returns cross-org active binding count (`0` tenant details leaked!) before retiring a global catalog/adapter entry.
8. **`tanpopo_list_expired_rotation_orgs(p_now_ms BIGINT, p_limit INT) RETURNS TABLE(org_id TEXT)`:**
   - Locates `org_id`s with due automatic secret/DEK rotation schedules or expiring credentials (`FEAT-059`, `065`) so rotation workers execute inside `SetOrgRLSTx(org_id)` without idle `O(N_orgs)` polling; meanwhile `Snapshot.Refresh` reads global `config_changelog(config_epoch)` directly to reload only `O(k_changed)` modified `org_id`s (`2.46 ms` at `10,000` orgs!).

### 4.3 Decoupled `SYSTEM` Principal & Multi-Org Membership Schema (`FND-007` Remediation)

- **`principals` Table Evolution:** Allow `org_id TEXT NULL` governed by `CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL) OR (scope_kind = 'TENANT' AND org_id IS NOT NULL))`. Instance `OPERATOR` and `SECURITY_REVIEWER` principals created during `/setup` or CLI bootstrap live at `scope_kind = 'SYSTEM', org_id = NULL` (`RLS policy allows SYSTEM row access only inside explicit withSystemPrincipalTx`), completely decoupling instance operators from `org_1`!
- **`role_bindings` Table:** Maps `(principal_id, scope_type [SYSTEM | ENTERPRISE | ORG | ORG_UNIT | PROJECT], scope_id, role)` so an enterprise human or service account can hold `OPERATOR` at `SYSTEM` or `ORG_OWNER`/`TEAM_ADMIN` across multiple organizations/OrgUnits cleanly (`PG-009`, `PG-010`), and `org_1` can be suspended or crypto-shredded (`FEAT-074`) with `0` foreign-key deadlocks!

### 4.4 `audit_chain_heads`, `audit_partition_seals` (`ARCH-010`) & `20`-Index PG Pack (`1 + 7 + 12`, `ARCH-011`)

- **`audit_chain_heads (scope_key PRIMARY KEY, org_id NULL, last_seq BIGINT, last_event_id TEXT, last_hash BYTEA, updated_at_ms BIGINT)`:** Serializes per-org (and `SYSTEM` scope) JCS hash-chain appends in `O(1)` via single-row `INSERT ... ON CONFLICT (scope_key) DO UPDATE` instead of scanning monthly `audit_events` partitions backwards.
- **`audit_partition_seals`:** Records an Ed25519-signed Merkle/chain seal over each closed monthly partition `(org_id, partition_month, first_seq, last_seq, prev_seal_hash, terminal_hash, signature)` so old partitions can be archived to cold `WORM` storage (`ADR-CAND-24`) without breaking `VerifyAuditChain` (`NFR-007`).
- **`20`-Index PostgreSQL Remediation Pack (`1 + 7 + 12`, `DOC-04 §3.4`):** Provisions: (a) **`1` `FND-001` KEK reference index** (`idx_org_encryption_keys_kek_id` on `org_encryption_keys(kek_key_id)`), (b) **`7` `ARCH-OBS-01` missing hot-path partial/composite PG indexes** (`provider_connections(org_id, adapter_id)`, `org_extension_policies(package_id, org_id, pinned_installation_id)`, `emergency_kill_switches`, `role_bindings`, `webhook_event_outbox` pending partial index, `admin_change_requests`, `audit_events`), and (c) **`12` missing RC9 SQLite-parity PG indexes** (`extension_installations(state)` through `a2a_tasks(org_id, project_id, state, created_at_ms)`, exact DDL in `DOC-04:198-209`), while net-new `v1.0.0` tables (`principal_login_directory`, `config_changelog`, etc.) carry their own `1:1` SQLite/PG indexes — enforced by `scripts/ci/check.go --schema-parity` (`FND-011`).

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Architecturally addresses `FND-001` (`KEK` retirement `0`-count data-loss hazard + TOCTOU + single-node scrub), `FND-002` (`~10.03 s -> 2.46 ms` snapshot refresh at `10,000` orgs; `3,346x` login speedup), and `FND-007` (`org_1` FK deadlock) **without ever granting `BYPASSRLS` to `tanpopo_app`** (`all FND records remain open pending TEEP-04+ runtime certification per BRULE-060`).
- Keeps `SYSTEM` audit events (`scope_key = 'SYSTEM'`) cryptographically hash-chained independently of tenant crypto-shredding (`PG-009`).

### 5.2 Trade-Offs & Residual Risks
- **Managed PostgreSQL Bootstrap Permissions:** Provisioning `ROLE tanpopo_definer BYPASSRLS` during `tanpopo migrate up` requires the migration runner user (`tanpopo_migrator`) to hold `rds_superuser` (AWS RDS/Aurora), `cloudsqlsuperuser` (GCP), `azure_pg_admin` (Azure), or standard PG superuser during DDL execution. `tanpopo doctor` explicitly verifies `tanpopo_definer` ownership and `prosecdef = true` / `proconfig` `search_path` hygiene on boot, emitting localized remediation SQL if migrations were run under an under-privileged role.
- **Strict Review Gate on `SECURITY DEFINER` Additions:** Any future PR attempting to add a `9th` `SECURITY DEFINER` function outside the canonical `8`-function allowlist is blocked automatically by `scripts/ci/check.go --rls-definer-allowlist` unless accompanied by an approved ADR amendment.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur in `TEEP-04+`:

1. **Cross-Tenant Leakage via `SECURITY DEFINER`:** Penetration or fuzz testing demonstrates any input to the `8` `tanpopo_*` `SECURITY DEFINER` functions returning secret ciphertexts, password hashes, tenant names, or unauthorized cross-tenant resource existence (`BRULE-030`).
2. **`KEK` Retirement Race Failure (`NFR-011`):** Concurrent chaos test firing `50` parallel `CreateOrganization` / `RotateProjectDEK` requests during `POST /admin/v1/ops/kek/retire` allows even `1` DEK row to remain wrapped under a `RETIRED` KEK without `409` rejection.
3. **`10,000`-Org Scale Target Miss (`NFR-009`):** Incremental `Snapshot.Refresh` exceeds `25 ms` `p99` or global extension quarantine commit + broadcast (`FND-008`) exceeds `50 ms` `p99` on the documented `10,000`-org PG16 benchmark topology.
