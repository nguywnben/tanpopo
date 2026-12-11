# 09 — Dual-Engine Data Storage, `129`-Table Physical Schema, PostgreSQL `16` `5`-Role `FORCE RLS` & Zero-Downtime Migration Specification (`TEEP-04`)

- **Document ID:** `TEEP-04-DOC-09`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Branch:** `develop` *(synchronized via `--ff-only` from `origin/main` at merge commit `032e7d5d742134833abd0eb85aa262da8ea39d69` under `DEC-099`)*
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)**
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; frozen `db/migrations/**` untouched; `GATE-REL-07` remains **`BLOCKED`**).*
- **Live-Verified Machine-Readable SQL Contracts:**
   - [`contracts/sql/sqlite_strict_v1_target.sql`](./contracts/sql/sqlite_strict_v1_target.sql) — `129` `STRICT` tables (`1,776` columns, `TEXT`/`INTEGER`/`BLOB` only + `printf('%032d%06d', ...)` tuple parity; `74` explicit secondary indexes; `27` structural/immutability/chain triggers; verified via Python `sqlite3` `STRICT` oracle)
  - [`contracts/sql/postgres16_rls_v1_target.sql`](./contracts/sql/postgres16_rls_v1_target.sql) — `129` base tables (`1,776` identical column names in `SCHEMA tanpopo`, `5` roles, `109` `FORCE RLS` base tables + `100%` `FORCE RLS` child partitions, `16` `tanpopo_definer` functions + pure `PL/pgSQL` `tanpopo.ed25519_verify_rfc8032`; verified on live `PostgreSQL 16`)
- **Normative Upstream Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`), [`04-DATA-ARCHITECTURE-DUAL-ENGINE-STORAGE-AND-MIGRATIONS.md`](../03-architecture/04-DATA-ARCHITECTURE-DUAL-ENGINE-STORAGE-AND-MIGRATIONS.md), [`ADR-CAND-08`](../03-architecture/12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-12`](../03-architecture/12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), [`ADR-CAND-16`](../03-architecture/12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-21`](../03-architecture/12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md), [`ADR-CAND-22`](../03-architecture/12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), [`ADR-CAND-24`](../03-architecture/12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md), [`ADR-CAND-25`](../03-architecture/12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26A`](../03-architecture/12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md), [`ADR-CAND-26B`](../03-architecture/12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md), and [`ADR-CAND-27`](../03-architecture/12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md).

---

## 1. Dual-Engine Storage Invariants & `SPEC-RECON-01..05` Type Canonicalization

| Logical Type Class | `SQLite 3 STRICT` (`contracts/sql/sqlite_strict_v1_target.sql`) | `PostgreSQL 16+` (`SCHEMA tanpopo`, `contracts/sql/postgres16_rls_v1_target.sql`) | Enforced Invariant & Rationale |
|---|---|---|---|
| **Primary / Scoped IDs** | `TEXT NOT NULL CHECK (length(col) <= 40)` *(or `<= 128` for composite IDs)* | `VARCHAR(40) NOT NULL` *(or `VARCHAR(128)`)* | Prevents `DEF-086` (`FND-011`) width skew while satisfying `SPEC-RECON-01` (`SQLite STRICT` rejects `VARCHAR`/`CHAR`). |
| **UTC Epoch Milliseconds** | `INTEGER NOT NULL` | `BIGINT NOT NULL` | `100%` integer UTC epoch ms (`0` `TIMESTAMPTZ` rounding drift; `CT-32`). |
| **Exact `Uint128Pico` (`10^-12 USD`)** | `TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(col) = 'text' AND length(col) = 38 AND col NOT GLOB '*[^0-9]*')` | `NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (col >= 0)` | Bounds `MaxDecimal38Picos = 10^38 - 1`; lexicographical ASCII order in SQLite matches numerical `NUMERIC(38,0)` order `1:1` (`SPEC-RECON-01, 03`). |
| **Projected `*_micros` & `*_pico_rem`** | `INTEGER` (`>= 0`) + `INTEGER NOT NULL CHECK (rem BETWEEN 0 AND 999999)` + `CHECK (picos <= '00000000000009223372036854775807999999' AND picos = printf('%032d%06d', micros, rem))` | `BIGINT` + `INT NOT NULL CHECK (rem BETWEEN 0 AND 999999)` + `CHECK (picos = (micros::numeric * 1000000) + rem::numeric)` | PG16 floor projection uses `tanpopo.pico_floor_micros_safe(p)` (`pg_catalog.div` guarded by `<= 9,223,372,036,854,775,807,999,999`, **never** half-away-from-zero `(p / 1000000)::bigint`; `SPEC-RECON-02, 03`). SQLite `printf` enforces identical tuple decomposition (`OPT-01`) while multi-row rollups fold `TEXT` `*_picos` in Go `Uint128Pico`. |
| **Booleans** | `INTEGER NOT NULL DEFAULT 0 CHECK (col IN (0, 1))` | `BOOLEAN NOT NULL DEFAULT FALSE` | Scanned uniformly via `port.FlexBool` (`SPEC-RECON-01`). |
| **Structured JSON & Ciphertexts** | `TEXT CHECK (json_valid(col))` / `BLOB` | `JSONB` / `BYTEA` | Secret-free JCS config blobs (`ADR-CAND-21`) and `AES-256-GCM` / `HPKE` ciphertexts (`ADR-CAND-16, 24, 25`). |
| **Composite IAM Scope Integrity** | `UNIQUE (id, scope_kind, org_key)` on `principals` + composite FKs `(principal_id, scope_kind, org_key)` | Identical `UNIQUE` + composite FKs on `role_bindings`, `admin_sessions`, `mfa_enrollments`, `admin_api_tokens` | Mathematically blocks cross-scope session, MFA, or PAT binding (`SYSTEM` principal cannot bind a `TENANT` token/session or vice versa). |
| **Ed25519 Signature & Witness Integrity** | Canonical `RFC 4648 §3.5` zero-trailing-bit `CHECK`s (`64`-byte sig `85 + [AQgw] + '=='`; `32`-byte pubkey `42 + [AEIMQUYcgkosw048] + '='`) across all `8` Ed25519-bearing tables + `trg_tombstone_witness_chain_insert`, `trg_tombstone_witness_immutable`, `trg_legal_hold_matters_worm`, `trg_legal_hold_custodians_worm`, & `trg_vault_kek_registry_worm` (`in-process Mode A SQLite trust boundary; curve verify in Go host`) | Canonical `RFC 4648 §3.5` Base64 bijection + `COLLATE "C"` quorum/cosig sorting + byte-exact `p_payload_jcs_text TEXT` + **private `tanpopo_definer`-only `tanpopo.ed25519_verify_rfc8032(pubkey, msg, sig)`** (`0` runtime `EXECUTE` grants, `<= 256`/`253`-step bounded loops, `RFC 8032 §5.1.7` strict `S < L` + cofactor `[8]A != O`) + authoritative `tanpopo.db_unix_now_ms()` (`clock_timestamp()`) + `SHA-256` caller credential preimage (`0` direct runtime write grants) | Guarantees temporal, cryptographic, resource-governance, and cross-locale canonicalization invariants at the networked PostgreSQL `16` RDBMS trust boundary (`GPT6-LUNA-T04-01`, `AUDIT-P5-01..03`) while documenting `Mode A` embedded SQLite physical trust boundaries transparently (`BRULE-035`). |

---

## 2. PostgreSQL `16` `5`-Role Privilege Matrix & `16` Hardened `SECURITY DEFINER` Functions (`ADR-CAND-12`, `ADR-CAND-27`)

### 2.1 Five-Role Separation, Zero Direct Runtime Witness Writes, Kernel Timeouts & WORM `DELETE` Revocation

1. **Schema & Public Lockdown:** All `129` base tables, child partitions, triggers, and functions reside in `SCHEMA tanpopo`; `REVOKE CREATE ON SCHEMA public FROM PUBLIC` and `REVOKE TEMP ON DATABASE <db> FROM PUBLIC` block `pg_temp` / `public` Trojan-operator shadowing.
2. **Role Matrix (`Live-Verified in PostgreSQL 16 Across LC_COLLATE=C & en_US.UTF-8`):**
   - `tanpopo_migrator`: `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS` — DDL migration and partition maintenance runner only (`never` used by serving pods). Its `migrator_maintenance` RLS policy requires **both** `current_user = 'tanpopo_migrator'` **and** an explicit per-transaction fence `current_setting('app.migration_tx', true) = 'on'`.
   - `tanpopo_definer`: `NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS` (`0` granted members) — owns **only** the `16` hardened locator/counter/witness functions in §2.2 (`each pinned with SET lock_timeout = '2000ms' and SET statement_timeout = '5000ms'`) plus private `0`-runtime-grant helper primitives (`tanpopo.db_unix_now_ms()` and `tanpopo.ed25519_*`). It is the **sole** role holding `INSERT, UPDATE` on `tanpopo.tombstone_witness_entries` (`0` runtime roles hold `DELETE` across `20` WORM/lifecycle/audit/identity tables).
   - `tanpopo_dp_app`: `LOGIN ... NOINHERIT NOBYPASSRLS` (`ALTER ROLE` `lock_timeout=2000ms`, `idle_in_transaction_session_timeout=15000ms`, `statement_timeout=30000ms`) — Data-Plane pool (`CheckNonPrivilegedRole` enforced at startup; `FORCE RLS` active via `SET LOCAL app.current_org_id = $1`; `0` `DELETE` privileges on `budget_ledgers`, `budget_lease_allocations`, `budget_escrows`, `usage_settlements`, `request_traces_meta`, `subject_privacy_salts`, `approval_requests`, `audit_chain_heads`, `audit_events`, `cluster_nodes`, `distributed_leases`, and `regional_cells`).
   - `tanpopo_cp_tenant_app`: `LOGIN ... NOINHERIT NOBYPASSRLS` (`ALTER ROLE` `lock_timeout=2000ms`, `idle_in_transaction_session_timeout=15000ms`, `statement_timeout=30000ms`) — Control-Plane tenant & `/login` pool (`FORCE RLS` active; `SET LOCAL app.current_org_id = $1`). Holds **`0` `INSERT`/`UPDATE`/`DELETE` privileges on EVERY non-RLS (`relrowsecurity = false`) table** (`extension_packages`, `extension_versions`, `extension_installations`, `extension_ui_descriptors`, `provider_adapters`, `model_intelligence_packs`, and `security_advisories` are `SELECT`-only), holds **`0` direct privileges (`NONE`) on `tombstone_witness_entries`** (blocking cross-tenant witness enumeration; tenant erasures/revocations stage exclusively via `tanpopo_stage_tenant_tombstone_witness` and finalize exclusively via `tanpopo_finalize_tombstone_witness_sync`), and holds **`0` `DELETE` privileges** on `admin_sessions`, `legal_hold_matters`, `legal_hold_custodians`, `finops_period_seals`, `prompt_versions`, `approval_requests`, `audit_chain_heads`, `audit_events`, `admin_change_requests`, `emergency_kill_switches`, `config_jcs_blobs`, `config_entity_revisions`, and `config_workspace_revisions`.
   - `tanpopo_cp_ops_app`: `LOGIN ... NOINHERIT NOBYPASSRLS` (`ALTER ROLE` `lock_timeout=2000ms`, `idle_in_transaction_session_timeout=15000ms`, `statement_timeout=30000ms`) — MFA-verified `SYSTEM` `OPERATOR` pool (`max_conns = 8`). Holds **`0` table privileges (`NONE` -> `SQLSTATE 42501 permission denied`) on all `TENANT` tables** (`projects`, `org_units`, `environments`, `virtual_keys`, `secret_credentials`, `usage_settlements`, etc.), **`SELECT`-only (`RO`) on `tombstone_witness_entries`** (`0` direct `INSERT`/`UPDATE`/`DELETE` — system genesis, KEK retirement, co-signed key rotation, and `2-of-N` quorum emergency recovery stage exclusively via `tanpopo_stage_system_tombstone_witness`), and **`0` `DELETE` privileges** on `organizations`, `admin_sessions`, `vault_kek_registry`, `extension_packages/versions/installations/ui_descriptors`, `approval_requests`, `audit_chain_heads`, `audit_partition_seals`, `audit_events`, `admin_change_requests`, `emergency_kill_switches`, `backup_verification_runs`, and `chaos_drill_receipts`.
3. **Authoritative RDBMS Temporal Boundary, Bounded Private `RFC 8032 Ed25519` & Cross-Locale `COLLATE "C"` Canonicalization (`GPT6-LUNA-T04-01, 04`, `AUDIT-P5-01..03`):**
   - Both `postgres16_rls_v1_target.sql` and the runtime `PartitionManager` explicitly emit `ALTER TABLE tanpopo.<child_part> ENABLE ROW LEVEL SECURITY; ALTER TABLE tanpopo.<child_part> FORCE ROW LEVEL SECURITY;` plus exact role `GRANT`s (`with 0 DELETE grants on usage_settlements, request_traces_meta, and audit_events partitions`) inside the same DDL transaction before attaching or serving any monthly/daily partition.
   - `organizations.witness_org_digest` and `projects.witness_project_digest` store immutable `UNIQUE` `'hmac-sha256:' || <64-lowercase-hex>` digests protected by `BEFORE UPDATE` triggers (`trg_org_witness_digest_immutable`, `trg_project_witness_digest_immutable`).
   - All time-sensitive security predicates across Definers `#3, #7, #8, #10, #11, #14, #15, #16` evaluate against `tanpopo.db_unix_now_ms()` (`pg_catalog.clock_timestamp()`, `0` runtime `EXECUTE` grants), **never** trusting caller-supplied `p_occurred_at_ms` or `p_now_ms` for credential expiry, `<= 900s` Step-Up MFA (`0 <= (v_db_now_ms - mfa_verified_at_ms) <= 900000`), or Four-Eyes `admin_change_requests.expires_at_ms`; `admin_sessions` further enforces `expires_at_ms <= created_at_ms + 28800000` (`SYSTEM` `8h`) / `86400000` (`TENANT` `24h`) and `idle_expires_at_ms <= created_at_ms + 1800000` (`30m`), while witness staging enforces `p_occurred_at_ms IN [v_db_now_ms - 300000, v_db_now_ms + 60000]` and monotonic `>= head.occurred_at_ms - 60000`.
   - Definers `#14, #15, #16` hash `p_caller_raw_token` (`32..512` UTF-8 bytes) via `pg_catalog.sha256` against `admin_sessions.session_token_sha256` / `admin_api_tokens.token_sha256`, accept `p_payload_jcs_text TEXT` verified byte-for-byte (`convert_to(..., 'UTF8')`) against deterministic `COLLATE "C"`-sorted canonical reconstruction (`blocking whitespace, reordered keys, and duplicate JSON keys`), enforce `2..8` strictly ascending `COLLATE "C"` Genesis `root_recovery_quorum_pubkeys` and `prev_entry_sha256`-bound emergency `quorum_cosignatures`, and verify all `Ed25519` signatures **pre-lock** via private `tanpopo.ed25519_verify_rfc8032` (`0` runtime `EXECUTE` grants, `<= 256`/`253`-step domain bounds, canonical `[8]A != O` non-torsion check) before acquiring `< 2 ms` Level-`7` `pg_advisory_xact_lock(7482910455182901)`.

### 2.2 The `16` Hardened `tanpopo_definer` Functions (`SET search_path = pg_catalog, pg_temp`, `lock_timeout = 2000ms`, `statement_timeout = 5000ms`, `PARALLEL RESTRICTED`)

| # | Function Signature (`SCHEMA tanpopo`) | Return Type | Authorized Caller Role(s) | Purpose & Security Fence (`ADR-CAND-12`, `CRITICAL-02`, `SEC-T04-02/03`, `GPT6-LUNA-T04-01`, `AUDIT-P5-01..03`) |
|---:|---|---|---|---|
| 1 | `tanpopo_count_kek_dependents(p_kek_id VARCHAR)` | `BIGINT` | `tanpopo_cp_ops_app` | Counts `org_encryption_keys` + `backup_verification_runs` bound to `p_kek_id` before KEK retirement (`FND-001`; `0` tenant IDs returned). |
| 2 | `tanpopo_lookup_login_candidates(p_email_hmac BYTEA)` | `TABLE(principal_id VARCHAR(40), scope_kind VARCHAR(16), org_id VARCHAR(40))` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Plane-isolated `O(1)` blind-index login locator (`cp_ops_app` sees active `SYSTEM` only; `cp_tenant_app` sees active `TENANT` + `ACTIVE` orgs only; `0` verifiers returned). |
| 3 | `tanpopo_lookup_enrollment_org(p_token_hash BYTEA)` | `TABLE(org_id VARCHAR(40), credential_kind VARCHAR(32))` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Plane-isolated active token digest locator gated by authoritative `tanpopo.db_unix_now_ms()` (`expires_at_ms > v_db_now_ms`). |
| 4 | `tanpopo_list_active_global_killswitches()` | `TABLE(id VARCHAR(40), level VARCHAR(32), target_id VARCHAR(64), abort_active_streams BOOLEAN, triggered_at_ms BIGINT)` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Evaluates active `SYSTEM` (`org_id IS NULL`) emergency kill-switches in `O(1)`. |
| 5 | `tanpopo_count_extension_dependents(p_package_id VARCHAR, p_installation_id VARCHAR)` | `BIGINT` | `tanpopo_cp_ops_app` | Counts cross-org `org_extension_policies` pins before `SYSTEM` `OPERATOR` uninstall/quarantine cleanup (`0` tenant enumeration). |
| 6 | `tanpopo_count_adapter_or_model_dependents(p_entity_kind VARCHAR, p_entity_id VARCHAR)` | `BIGINT` | `tanpopo_cp_ops_app` | Counts non-`DELETED` tenant `provider_connections` / `model_deployments` via leading partial indexes (`REQ-05`). |
| 7 | `tanpopo_claim_pending_outbox_orgs(p_queue_kind VARCHAR, p_now_ms BIGINT, p_limit INT)` | `TABLE(org_id VARCHAR(40))` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Clamps `p_now_ms` within `[-300s, +60s]` of `tanpopo.db_unix_now_ms()`; starvation-free `O(k_due)` org locator (`CRITICAL-02`). |
| 8 | `tanpopo_list_expired_rotation_orgs(p_now_ms BIGINT, p_limit INT)` | `TABLE(org_id VARCHAR(40))` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Clamps `p_now_ms` within `[-300s, +60s]` of `tanpopo.db_unix_now_ms()`; starvation-free reaper locator (`CRITICAL-02`, `FND-002`). |
| 9 | `tanpopo_list_changelog_org_deltas(p_since_epoch BIGINT, p_limit INT)` | `TABLE(config_epoch BIGINT, org_id VARCHAR(40), mutation_type VARCHAR(24))` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Cold-boot `organizations` bootstrap (`p_since_epoch <= 0`) + monotonic `config_changelog` delta feed including `org_id IS NULL` global epochs (`CRITICAL-02`, `ARCH-006`). |
| 10 | `tanpopo_resolve_admin_session(p_session_token_sha256 BYTEA)` | `TABLE(session_id VARCHAR(40), scope_kind VARCHAR(16), org_id VARCHAR(40), principal_id VARCHAR(40))` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Plane-isolated pre-auth `__Host-tanpopo_session` digest resolver enforcing `expires_at_ms > db_unix_now_ms() AND idle_expires_at_ms > db_unix_now_ms()` (`0` CSRF secrets returned; `AUDIT-P5-01`). |
| 11 | `tanpopo_resolve_oauth_state(p_state VARCHAR)` | `TABLE(session_id VARCHAR(40), org_id VARCHAR(40), target_kind VARCHAR(24), target_id VARCHAR(40))` | `tanpopo_cp_tenant_app` | Pre-auth pending OIDC / SAML `state` / `InResponseTo` -> active `org_id` resolver enforcing `expires_at_ms > db_unix_now_ms()` (`0` PKCE verifiers returned). |
| 12 | `tanpopo_resolve_wif_policy(p_issuer_url TEXT, p_audience VARCHAR)` | `TABLE(policy_id VARCHAR(40), org_id VARCHAR(40), project_id VARCHAR(40))` | `tanpopo_dp_app`, `tanpopo_cp_tenant_app` | Pre-auth `/v1/sts/token` enabled Workload Identity trust-policy locator over active org/project (`SEC-T04-03`). |
| 13 | `tanpopo_resolve_saml_idp(p_org_slug VARCHAR, p_idp_slug VARCHAR)` | `TABLE(org_id VARCHAR(40), idp_id VARCHAR(40))` | `tanpopo_cp_tenant_app` | Pre-auth tenant-namespaced `/admin/v1/auth/saml/{orgSlug}/{idpSlug}/*` & `{orgSlug}` (`p_idp_slug = ''`) callback locator (`SEC-T04-03`, `SEC-T04-10`). |
| 14 | `tanpopo_stage_tenant_tombstone_witness(p_stage_mode VARCHAR, p_caller_auth_kind VARCHAR, p_caller_raw_token TEXT, p_actor_principal_id VARCHAR, ..., p_payload_jcs_text TEXT, ...)` | `TABLE(staged_witness_seq BIGINT, next_witness_seq BIGINT, head_entry_sha256 VARCHAR(64), witness_instance_id VARCHAR(64), active_ed25519_key_id VARCHAR(64), active_ed25519_pubkey_b64 TEXT)` | `tanpopo_cp_tenant_app` | Zero-trust tenant witness stager enforcing authoritative `db_unix_now_ms()` session/idle/PAT/Four-Eyes expiry & `<= 900s` Step-Up MFA, `[-300s, +60s]` skew, `SHA-256` caller preimage + 3-way `(org_id, principal_id)` match, RBAC, exact `max_fenced_generation`, `5D` Legal-Hold exclusion, byte-exact `'{}'` `p_payload_jcs_text`, canonical `RFC 4648 §3.5` Base64, **pre-lock private `tanpopo.ed25519_verify_rfc8032`**, and `< 2 ms` Level-`7` `pg_advisory_xact_lock(7482910455182901)` (`0` seq consumed on failure). |
| 15 | `tanpopo_stage_system_tombstone_witness(p_stage_mode VARCHAR, p_caller_raw_token TEXT, p_actor_principal_id VARCHAR, ..., p_payload_jcs_text TEXT, ...)` | `TABLE(staged_witness_seq BIGINT, next_witness_seq BIGINT, head_entry_sha256 VARCHAR(64), witness_instance_id VARCHAR(64), active_ed25519_key_id VARCHAR(64), active_ed25519_pubkey_b64 TEXT)` | `tanpopo_cp_ops_app` | Zero-trust `SYSTEM` witness stager enforcing authoritative `db_unix_now_ms()` `SYSTEM` session/idle + `<= 900s` Step-Up MFA + `OPERATOR`/`SECURITY_REVIEWER` role, byte-exact `p_payload_jcs_text TEXT`, canonical `[8]A != O` pubkeys, `2..8` `COLLATE "C"` Genesis `root_recovery_quorum_pubkeys`, dual-signed `WITNESS_KEY_ROTATED`, and `2..8` `COLLATE "C"` `prev_entry_sha256`-bound `WITNESS_KEY_EMERGENCY_RECOVERY` cosignatures + PoP. |
| 16 | `tanpopo_finalize_tombstone_witness_sync(p_caller_auth_kind VARCHAR, p_caller_raw_token TEXT, p_witness_seq BIGINT, p_entry_jcs_sha256 VARCHAR, p_external_witness_uri TEXT, p_witness_synced_at_ms BIGINT)` | `BOOLEAN` | `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` | Step-3 row-scoped witness sync finalizer (`0` global witness lock): verifies `SHA-256` caller preimage against `db_unix_now_ms()`, enforces `p_witness_synced_at_ms` skew & `>= occurred_at_ms`, isolates tenant callers to `org_id_digest == witness_org_digest`, and transitions `'PREPARED_PENDING_WITNESS' -> 'APPLIED_AND_SYNCED'`. |

---

## 3. Complete `129`-Table Canonical Physical Dictionary (`57` RC9 + `72` `SCEN-E` — `100%` Column Parity)

| # | Canonical Physical Table | Group | Origin | Cols | Primary Key | RLS Class (`PG16`) | Role ACL (`DP/Tenant/Ops`) | Partition / Trigger |
|---:|---|---|---|---:|---|---|---|---|
| 1 | `enterprises` | `G1` | `SCEN-E` | 9 | `(id)` | `ENT_ROOT` | `RO/RO/RW` | — |
| 2 | `organizations` | `G1` | `RC9` | 17 | `(id)` | `ORG_ROOT` | `RO/RW/RW_NO_DELETE` | `trg_org_witness_digest_immutable` |
| 3 | `org_units` | `G1` | `SCEN-E` | 11 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 4 | `projects` | `G1` | `RC9` | 13 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | `trg_project_witness_digest_immutable` |
| 5 | `environments` | `G1` | `RC9` | 9 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 6 | `principals` | `G1` | `RC9` | 18 | `(id)` | `HYBRID_SYS` | `NONE/RW/RW` | — |
| 7 | `role_bindings` | `G1` | `RC9` | 10 | `(id)` | `HYBRID_SYS` | `NONE/RW/RW` | — |
| 8 | `member_enrollment_tokens` | `G1` | `RC9` | 9 | `(id)` | `TENANT` | `NONE/RW/NONE` | — |
| 9 | `virtual_keys` | `G1` | `RC9` | 32 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 10 | `principal_login_directory` | `G1` | `SCEN-E` | 7 | `(email_hmac, org_key, principal_id)` | `LOGIN_DIR` | `NONE/RW/RW` | — |
| 11 | `admin_sessions` | `G1` | `SCEN-E` | 16 | `(id)` | `HYBRID_SYS` | `NONE/RW_NO_DELETE/RW_NO_DELETE` | — |
| 12 | `mfa_enrollments` | `G1` | `SCEN-E` | 15 | `(id)` | `HYBRID_SYS` | `NONE/RW/RW` | — |
| 13 | `idp_federations` | `G1` | `SCEN-E` | 18 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 14 | `scim_tokens` | `G1` | `SCEN-E` | 12 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 15 | `wif_trust_policies` | `G1` | `SCEN-E` | 19 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 16 | `admin_api_tokens` | `G1` | `SCEN-E` | 20 | `(id)` | `HYBRID_SYS` | `NONE/RW/RW` | — |
| 17 | `migration_principal_lineage` | `G1` | `SCEN-E` | 7 | `(migration_id)` | `GLOBAL_OPS` | `NONE/NONE/RW` | — |
| 18 | `vault_kek_registry` | `G2` | `SCEN-E` | 12 | `(kek_key_id)` | `GLOBAL_OPS` | `RO/RO/RW_NO_DELETE` | `trg_vault_kek_registry_worm` |
| 19 | `org_encryption_keys` | `G2` | `RC9` | 11 | `(org_id)` | `TENANT` | `RO/RW/NONE` | `trg_org_dek_kek_active` |
| 20 | `project_encryption_keys` | `G2` | `RC9` | 11 | `(org_id, project_id)` | `TENANT` | `RO/RW/NONE` | — |
| 21 | `secret_credentials` | `G2` | `RC9` | 17 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 22 | `vault_key_generations` | `G2` | `RC9` | 5 | `(scope_key)` | `TENANT` | `RO/RW/NONE` | — |
| 23 | `vault_shred_requests` | `G2` | `RC9` | 8 | `(org_id, request_id)` | `TENANT` | `NONE/RW/NONE` | — |
| 24 | `vault_pending_shred_cleanups` | `G2` | `RC9` | 7 | `(scope_key)` | `TENANT` | `NONE/RW/NONE` | — |
| 25 | `oauth_authorization_sessions` | `G2` | `RC9` | 21 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 26 | `oauth_token_states` | `G2` | `RC9` | 10 | `(org_id, credential_id)` | `TENANT` | `RW/RW/NONE` | — |
| 27 | `oauth_token_leases` | `G2` | `RC9` | 6 | `(org_id, credential_id)` | `TENANT` | `RW/RW/NONE` | — |
| 28 | `subject_privacy_salts` | `G2` | `SCEN-E` | 7 | `(org_id, project_id, subject_pseudonym)` | `TENANT` | `RW_NO_DELETE/RW/NONE` | — |
| 29 | `hpke_debug_capsules` | `G2` | `SCEN-E` | 13 | `(org_id, project_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 30 | `data_classification_policies` | `G2` | `SCEN-E` | 8 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 31 | `legal_hold_matters` | `G2` | `SCEN-E` | 27 | `(org_id, id)` | `TENANT` | `RO/RW_NO_DELETE/NONE` | `trg_legal_hold_matters_worm` |
| 32 | `legal_hold_custodians` | `G2` | `SCEN-E` | 5 | `(org_id, matter_id, project_id, custodian_pseudonym)` | `TENANT` | `RO/RW_NO_DELETE/NONE` | `trg_legal_hold_custodians_worm` |
| 33 | `tombstone_witness_entries` | `G2` | `SCEN-E` | 17 | `(witness_seq)` | `GLOBAL_OPS` | `NONE/NONE/RO` | `trg_tombstone_witness_chain_insert`, `trg_tombstone_witness_immutable` |
| 34 | `extension_packages` | `G7` | `RC9` | 8 | `(id)` | `GLOBAL_RO_CAT` | `RO/RO/RW_NO_DELETE` | — |
| 35 | `extension_versions` | `G7` | `RC9` | 19 | `(id)` | `GLOBAL_RO_CAT` | `RO/RO/RW_NO_DELETE` | — |
| 36 | `extension_installations` | `G7` | `RC9` | 16 | `(id)` | `GLOBAL_RO_CAT` | `RO/RO/RW_NO_DELETE` | — |
| 37 | `extension_ui_descriptors` | `G7` | `SCEN-E` | 9 | `(id)` | `GLOBAL_RO_CAT` | `NONE/RO/RW_NO_DELETE` | — |
| 38 | `provider_adapters` | `G3` | `RC9` | 8 | `(id)` | `GLOBAL_RO_CAT` | `RO/RO/RW` | — |
| 39 | `provider_connections` | `G3` | `RC9` | 22 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 40 | `connection_secret_bindings` | `G2` | `RC9` | 6 | `(org_id, connection_id, slot_name)` | `TENANT` | `RO/RW/NONE` | — |
| 41 | `model_intelligence_packs` | `G3` | `SCEN-E` | 10 | `(id)` | `GLOBAL_RO_CAT` | `RO/RO/RW` | — |
| 42 | `logical_models` | `G3` | `RC9` | 18 | `(id)` | `HYBRID_GLOBAL_CAT` | `RO/RW/RW` | — |
| 43 | `model_deployments` | `G3` | `RC9` | 20 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 44 | `rate_card_versions` | `G3` | `SCEN-E` | 13 | `(id)` | `HYBRID_GLOBAL_CAT` | `RO/RW/RW` | — |
| 45 | `rate_card_tiers` | `G3` | `SCEN-E` | 10 | `(id)` | `HYBRID_GLOBAL_CAT` | `RO/RW/RW` | — |
| 46 | `catalog_price_quarantines` | `G3` | `SCEN-E` | 12 | `(id)` | `HYBRID_GLOBAL_CAT` | `NONE/RW/RW` | — |
| 47 | `ptu_capacity_commitments` | `G3` | `SCEN-E` | 13 | `(id)` | `TENANT` | `RO/RW/NONE` | — |
| 48 | `policies` | `G3` | `RC9` | 14 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 49 | `route_policies` | `G3` | `RC9` | 18 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 50 | `route_targets` | `G3` | `RC9` | 7 | `(org_id, route_id, deployment_id)` | `TENANT` | `RO/RW/NONE` | — |
| 51 | `config_changelog` | `G3` | `RC9` | 7 | `()` | `HYBRID_SYS` | `RO/RW/RW` | — |
| 52 | `response_cache_entries` | `G3` | `RC9` | 12 | `(org_id, project_id, cache_key_sha256)` | `TENANT` | `RW/RW/NONE` | — |
| 53 | `semantic_cache_namespaces` | `G3` | `SCEN-E` | 13 | `(org_id, project_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 54 | `idempotency_records` | `G3` | `RC9` | 16 | `(org_id, project_id, virtual_key_id, idempotency_key)` | `TENANT` | `RW/RO/NONE` | — |
| 55 | `budget_ledgers` | `G4` | `RC9` | 37 | `(org_id, id)` | `TENANT` | `RW_NO_DELETE/RW/NONE` | — |
| 56 | `budget_reservations` | `G4` | `RC9` | 17 | `(org_id, id)` | `TENANT` | `RW/RO/NONE` | — |
| 57 | `budget_reservation_ledgers` | `G4` | `RC9` | 7 | `(org_id, reservation_id, ledger_id)` | `TENANT` | `RW/RO/NONE` | — |
| 58 | `budget_lease_allocations` | `G4` | `SCEN-E` | 20 | `(org_id, ledger_id, holder_kind, holder_id, fencing_epoch)` | `TENANT` | `RW_NO_DELETE/RW/NONE` | — |
| 59 | `budget_escrows` | `G4` | `SCEN-E` | 22 | `(org_id, id)` | `TENANT` | `RW_NO_DELETE/RW/NONE` | — |
| 60 | `valkey_hold_checkpoints` | `G4` | `RC9` | 10 | `(org_id, ledger_id, node_id)` | `TENANT` | `RW/RO/NONE` | — |
| 61 | `usage_settlements` | `G4` | `RC9` | 32 | `(org_id, id, settled_at_ms)` | `TENANT` | `RW_NO_DELETE/RO/NONE` | `RANGE(settled_at_ms)`, `trg_usage_settlements_immutable` |
| 62 | `usage_rollups_hourly` | `G4` | `RC9` | 24 | `(org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms)` | `TENANT` | `RO/RW/NONE` | — |
| 63 | `rollup_watermarks` | `G4` | `SCEN-E` | 6 | `(org_id, pipeline_name)` | `TENANT` | `RW/RW/NONE` | — |
| 64 | `finops_period_seals` | `G4` | `SCEN-E` | 23 | `(org_id, id)` | `TENANT` | `NONE/RW_NO_DELETE/NONE` | `trg_finops_period_seals_immutable` |
| 65 | `invoice_reconciliation_imports` | `G4` | `SCEN-E` | 17 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 66 | `invoice_variance_lines` | `G4` | `SCEN-E` | 13 | `(id)` | `TENANT` | `NONE/RW/NONE` | — |
| 67 | `cost_anomalies` | `G4` | `SCEN-E` | 14 | `(org_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 68 | `tenant_staged_files` | `G5` | `SCEN-E` | 23 | `(org_id, project_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 69 | `batch_jobs` | `G5` | `SCEN-E` | 27 | `(org_id, project_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 70 | `batch_job_items` | `G5` | `SCEN-E` | 10 | `(org_id, project_id, batch_id, line_index)` | `TENANT` | `RW/RO/NONE` | — |
| 71 | `realtime_sessions` | `G5` | `SCEN-E` | 17 | `(org_id, project_id, id)` | `TENANT` | `RW/RO/NONE` | — |
| 72 | `media_async_jobs` | `G5` | `SCEN-E` | 12 | `(org_id, project_id, id)` | `TENANT` | `RW/RO/NONE` | — |
| 73 | `conversation_threads` | `G5` | `SCEN-E` | 9 | `(org_id, project_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 74 | `conversation_items` | `G5` | `SCEN-E` | 9 | `(org_id, project_id, thread_id, turn_seq)` | `TENANT` | `RW/RW/NONE` | — |
| 75 | `rag_knowledge_sources` | `G5` | `SCEN-E` | 13 | `(org_id, project_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 76 | `rag_index_bindings` | `G5` | `SCEN-E` | 7 | `(org_id, project_id, route_id, source_id)` | `TENANT` | `RO/RW/NONE` | — |
| 77 | `context_compaction_policies` | `G5` | `SCEN-E` | 8 | `(org_id, project_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 78 | `mcp_servers` | `G6` | `RC9` | 19 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 79 | `mcp_tools` | `G6` | `RC9` | 15 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 80 | `mcp_tool_grants` | `G6` | `RC9` | 9 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 81 | `mcp_sessions` | `G6` | `SCEN-E` | 14 | `(org_id, id)` | `TENANT` | `RW/RO/NONE` | — |
| 82 | `mcp_tool_pins` | `G6` | `SCEN-E` | 12 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 83 | `mcp_drift_reports` | `G6` | `SCEN-E` | 14 | `(org_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 84 | `approval_requests` | `G6` | `RC9` | 22 | `(id)` | `HYBRID_SYS` | `RW_NO_DELETE/RW_NO_DELETE/RW_NO_DELETE` | — |
| 85 | `causal_trees` | `G6` | `SCEN-E` | 19 | `(org_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 86 | `agent_endpoints` | `G6` | `RC9` | 20 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 87 | `a2a_tasks` | `G6` | `RC9` | 30 | `(org_id, id)` | `TENANT` | `RW/RO/NONE` | — |
| 88 | `a2a_push_configs` | `G6` | `SCEN-E` | 12 | `(org_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 89 | `prompt_templates` | `G6` | `SCEN-E` | 12 | `(org_id, project_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 90 | `prompt_versions` | `G6` | `SCEN-E` | 14 | `(org_id, project_id, id)` | `TENANT` | `RO/RW_NO_DELETE/NONE` | `trg_prompt_versions_immutable` |
| 91 | `prompt_aliases` | `G6` | `SCEN-E` | 13 | `(org_id, project_id, template_id, alias_slug)` | `TENANT` | `RO/RW/NONE` | — |
| 92 | `system_preambles` | `G6` | `SCEN-E` | 16 | `(org_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 93 | `eval_suites` | `G6` | `SCEN-E` | 15 | `(org_id, project_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 94 | `eval_cases` | `G6` | `SCEN-E` | 13 | `(org_id, project_id, suite_id, id)` | `TENANT` | `RO/RW/NONE` | — |
| 95 | `eval_runs` | `G6` | `SCEN-E` | 24 | `(org_id, project_id, id)` | `TENANT` | `RW/RW/NONE` | — |
| 96 | `eval_case_results` | `G6` | `SCEN-E` | 14 | `(org_id, project_id, run_id, id)` | `TENANT` | `RW/RO/NONE` | — |
| 97 | `org_extension_policies` | `G7` | `RC9` | 9 | `(org_id, package_id)` | `TENANT` | `RO/RW/NONE` | — |
| 98 | `extension_revocations` | `G7` | `RC9` | 8 | `(id)` | `GLOBAL_RO_CAT` | `RO/RO/RW` | — |
| 99 | `extension_revocation_actions` | `G7` | `RC9` | 8 | `(id)` | `GLOBAL_OPS` | `RO/RO/RW` | — |
| 100 | `marketplace_feed_cursors` | `G7` | `RC9` | 6 | `(feed_kind)` | `GLOBAL_OPS` | `NONE/RO/RW` | — |
| 101 | `marketplace_index_entries` | `G7` | `RC9` | 7 | `(package_slug, version)` | `GLOBAL_RO_CAT` | `NONE/RO/RW` | — |
| 102 | `request_traces_meta` | `G7` | `RC9` | 27 | `(org_id, request_id, created_at_ms)` | `TENANT` | `RW_NO_DELETE/RO/NONE` | `RANGE(created_at_ms)` |
| 103 | `debug_payload_blobs` | `G7` | `RC9` | 8 | `(org_id, project_id, request_id)` | `TENANT` | `RW/RW/NONE` | — |
| 104 | `audit_chain_heads` | `G7` | `SCEN-E` | 5 | `(chain_key)` | `HYBRID_SYS` | `RW_NO_DELETE/RW_NO_DELETE/RW_NO_DELETE` | — |
| 105 | `audit_partition_seals` | `G7` | `SCEN-E` | 13 | `(partition_name, chain_key)` | `HYBRID_SYS` | `NONE/RO/RW_NO_DELETE` | `trg_audit_partition_seals_immutable` |
| 106 | `audit_events` | `G7` | `RC9` | 15 | `(chain_key, seq_no, created_at_ms)` | `HYBRID_SYS` | `RW_NO_DELETE/RW_NO_DELETE/RW_NO_DELETE` | `RANGE(created_at_ms)`, `trg_audit_events_immutable` |
| 107 | `admin_change_requests` | `G7` | `RC9` | 17 | `(id)` | `HYBRID_SYS` | `NONE/RW_NO_DELETE/RW_NO_DELETE` | — |
| 108 | `emergency_kill_switches` | `G7` | `RC9` | 13 | `(id)` | `HYBRID_SYS` | `RO/RW_NO_DELETE/RW_NO_DELETE` | — |
| 109 | `webhook_subscriptions` | `G7` | `RC9` | 15 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 110 | `webhook_event_outbox` | `G7` | `RC9` | 14 | `(id)` | `TENANT` | `RW/RW/NONE` | — |
| 111 | `webhook_deliveries` | `G7` | `RC9` | 15 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 112 | `notifications_inbox` | `G7` | `SCEN-E` | 17 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 113 | `notification_preferences` | `G7` | `SCEN-E` | 8 | `(org_id, principal_id)` | `TENANT` | `NONE/RW/NONE` | — |
| 114 | `cluster_nodes` | `G8` | `RC9` | 21 | `(node_id)` | `GLOBAL_OPS` | `RW_NO_DELETE/NONE/RW` | — |
| 115 | `distributed_leases` | `G8` | `RC9` | 5 | `(lease_name)` | `GLOBAL_OPS` | `RW_NO_DELETE/NONE/RW` | — |
| 116 | `config_jcs_blobs` | `G8` | `SCEN-E` | 7 | `(org_id, payload_jcs_sha256)` | `TENANT` | `NONE/RW_NO_DELETE/NONE` | `trg_config_jcs_blobs_immutable` |
| 117 | `config_entity_revisions` | `G8` | `SCEN-E` | 20 | `(org_id, id)` | `TENANT` | `NONE/RW_NO_DELETE/NONE` | `trg_config_revisions_immutable` |
| 118 | `config_workspace_revisions` | `G8` | `SCEN-E` | 13 | `(org_id, id)` | `TENANT` | `NONE/RW_NO_DELETE/NONE` | `trg_config_workspace_revisions_immutable` |
| 119 | `solution_pack_deployments` | `G8` | `SCEN-E` | 10 | `(org_id, project_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 120 | `regional_cells` | `G8` | `SCEN-E` | 9 | `(org_id, id)` | `TENANT` | `RW_NO_DELETE/RW/NONE` | — |
| 121 | `backup_verification_runs` | `G8` | `SCEN-E` | 14 | `(id)` | `GLOBAL_OPS` | `NONE/NONE/RW_NO_DELETE` | `trg_backup_verification_runs_immutable` |
| 122 | `chaos_drill_receipts` | `G8` | `SCEN-E` | 9 | `(id)` | `GLOBAL_OPS` | `NONE/NONE/RW_NO_DELETE` | `trg_chaos_drill_receipts_immutable` |
| 123 | `incident_dossiers` | `G8` | `SCEN-E` | 12 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 124 | `security_advisories` | `G8` | `SCEN-E` | 9 | `(advisory_id)` | `GLOBAL_RO_CAT` | `NONE/RO/RW` | — |
| 125 | `fleet_spokes` | `G8` | `SCEN-E` | 17 | `(org_id, spoke_id)` | `TENANT` | `NONE/RW/NONE` | — |
| 126 | `fleet_spoke_binding` | `G8` | `SCEN-E` | 12 | `(fleet_id)` | `GLOBAL_OPS` | `NONE/NONE/RW` | — |
| 127 | `fleet_promotions` | `G8` | `SCEN-E` | 15 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 128 | `fleet_directives` | `G8` | `SCEN-E` | 9 | `(org_id, id)` | `TENANT` | `NONE/RW/NONE` | — |
| 129 | `fleet_directive_watermarks` | `G8` | `SCEN-E` | 7 | `(fleet_id, spoke_id, stream_kind)` | `GLOBAL_OPS` | `NONE/NONE/RW` | — |

---

## 4. Canonical `7`-Level Lock Ordering & Zero-Downtime `N-1` Migration Sequence (`SQLite 0028..0035` / `PostgreSQL 0008..0015`)

1. **Deadlock-Free `7`-Level Lock Acquisition Order (`resolving FND-008 & GPT6-LUNA-T04-04`):**
   `(1) vault_kek_registry(kek_key_id)` -> `(2) extension_installations(id)` -> `(3) organizations(id)` *(lexicographical)* -> `(4) projects(org_id, id)` -> `(5) budget_ledgers(org_id, id)` *(`ENTERPRISE` -> `ORG` -> `ORG_UNIT` -> `PROJECT` -> `ENVIRONMENT` -> `VIRTUAL_KEY`, then `id`)* -> `(6) audit_chain_heads(chain_key)` *(`'SYSTEM'` before `'org_*'`)* -> `(7) pg_advisory_xact_lock(7482910455182901)` *(`tanpopo:witness_seq` — **Terminal Leaf Lock** on PostgreSQL, paired with `BEGIN IMMEDIATE` on SQLite; acquired **last** inside Step 1's `< 2 ms` local staging transaction only after all row locks `(1)..(6)`, pre-insert authorization gates, and pre-lock `tanpopo.ed25519_verify_rfc8032` cryptographic verification succeed, never followed by another table/row lock, and released immediately upon Step 1 `COMMIT` before Step 2's zero-DB-lock external witness/anchor I/O)*.
2. **Ordered `Expand -> Dual-Write -> Contract` Migration Sequence *(Anchored Directly Above Frozen RC9 `db/migrations/sqlite/0001..0027` & `db/migrations/postgres/0001..0007`)*:**
   - **Step 1 (`SQLite 0028` / `PG 0008` — `schema_roles_definer_and_hot_indexes`):** On PG16, provision `SCHEMA tanpopo`, the `5` least-privilege roles (`0` tenant-table grants to `tanpopo_cp_ops_app`; `0` direct runtime write grants to `tombstone_witness_entries`), `REVOKE TEMP/CREATE`, pure `PL/pgSQL` `tanpopo.ed25519_verify_rfc8032`, `16` `tanpopo_definer` functions, and `ARCH-011` hot-path composite/partial indexes (`-- tanpopo:no-tx` `CREATE INDEX CONCURRENTLY`, `SET lock_timeout = '2s'`); on SQLite, create matching `STRICT`-safe hot-path composite/partial indexes.
   - **Step 2 (`SQLite 0029` / `PG 0009` — `system_operator_lineage_and_iam`):** Decouple `SYSTEM` `OPERATOR` (`principals.org_id IS NULL`, `UNIQUE (id, scope_kind, org_key)`, `migration_principal_lineage`, `principal_login_directory` — resolving `FND-007`), and create `enterprises`, `org_units`, `admin_sessions`, `mfa_enrollments`, `idp_federations`, `scim_tokens`, `wif_trust_policies`, and `admin_api_tokens` with composite `(principal_id, scope_kind, org_key)` FKs.
   - **Step 3 (`SQLite 0030` / `PG 0010` — `vault_kek_privacy_worm_and_witness`):** Populate immutable `organizations.witness_org_digest` & `projects.witness_project_digest` (`trg_org_witness_digest_immutable`, `trg_project_witness_digest_immutable`), and create `vault_kek_registry` (`trg_org_dek_kek_active` — `FND-001`), `subject_privacy_salts`, `hpke_debug_capsules`, `legal_hold_matters` (`64`-byte `Ed25519` Dual-Custody `CHECK`s), `legal_hold_custodians`, `tombstone_witness_entries` (`64`-byte `Ed25519` Base64 `CHECK`, `trg_tombstone_witness_chain_insert`, `trg_tombstone_witness_immutable` locking all `14` witness columns + keyed `hmac-sha256:` `org_id_digest`), and `data_classification_policies`.
   - **Step 4 (`SQLite 0031` / `PG 0011` — `rate_cards_v3_and_uint128_finops`):** Expand `budget_ledgers`, `budget_reservations`, `usage_settlements` (`BIGINT` token counters), and `usage_rollups_hourly` with `*_picos` + `*_pico_rem` + `billing_period_ref_ms` (`FND-005`), add PG16 `pico_floor_micros_safe` / `pico_mod_rem`, and create `model_intelligence_packs`, `rate_card_versions`, `rate_card_tiers` (`18` `unit_kind`s, `5` `service_tier`s), `catalog_price_quarantines`, `ptu_capacity_commitments`, `budget_lease_allocations`, `budget_escrows`, `rollup_watermarks`, `finops_period_seals`, `invoice_reconciliation_imports`, `invoice_variance_lines`, and `cost_anomalies`.
   - **Step 5 (`SQLite 0032` / `PG 0012` — `files_batch_realtime_media_threads_rag`):** Expand `idempotency_records` (`endpoint_path`, `endpoint_family`) and create `tenant_staged_files`, `batch_jobs`, `batch_job_items`, `realtime_sessions` (`<= 60s` handshake `CHECK`), `media_async_jobs`, `conversation_threads`, `conversation_items`, `rag_knowledge_sources`, `rag_index_bindings`, `context_compaction_policies`, and `semantic_cache_namespaces`.
   - **Step 6 (`SQLite 0033` / `PG 0013` — `mcp_dual_stack_lf_a2a_prompts_evals`):** Reversible `ALTER TABLE a2a_tasks` (`TASK_STATE_SUBMITTED..TASK_STATE_REJECTED`, `hop_count <= 5`) + `agent_endpoints.legacy_rc9_agent_card_backup_json` (`max_delegation_hops <= 5`, `ADR-CAND-26A`), plus `mcp_sessions`, `mcp_tool_pins`, `mcp_drift_reports`, `a2a_push_configs`, `causal_trees`, `prompt_templates`, `prompt_versions` (`trg_prompt_versions_immutable`), `prompt_aliases`, `system_preambles`, `eval_suites`, `eval_cases`, `eval_runs`, and `eval_case_results`.
   - **Step 7 (`SQLite 0034` / `PG 0014` — `extensions_ui_audit_seals_notifications`):** Expand `extension_installations.staged_by_principal_id` & `webhook_event_outbox` (`NOT NULL DEFAULT ''` `domain_event_id`, `subscription_id`), and create `extension_ui_descriptors`, `audit_chain_heads`, `audit_partition_seals` (`64`-byte `Ed25519` Base64 `CHECK`), `notifications_inbox`, and `notification_preferences`.
   - **Step 8 (`SQLite 0035` / `PG 0015` — `revisions_cells_chaos_advisories_fleet`):** Expand `cluster_nodes` (`STOPPED_TOMBSTONED` — `FND-014`), and create `config_jcs_blobs`, `config_entity_revisions`, `config_workspace_revisions`, `solution_pack_deployments`, `regional_cells`, `backup_verification_runs`, `chaos_drill_receipts`, `incident_dossiers`, `security_advisories`, `fleet_spokes`, `fleet_spoke_binding`, `fleet_promotions`, `fleet_directives`, and `fleet_directive_watermarks`.
3. **Standalone `SQLite -> PostgreSQL 16` Engine Migration (`tanpopo db migrate-engine`):** Opens source SQLite `query_only=1`, streams all `129` tables in keyset chunks via `pgx.CopyFrom` under `SET LOCAL app.migration_tx = 'on'`, and verifies exact row counts, `Uint128Pico` ledger conservation, `VerifyAuditChain`, and `TombstoneWitness` (`including tanpopo.ed25519_verify_rfc8032 across 100% of migrated witness entries`) parity before traffic cutover.
