# `SPIKE-T03-01` — Live PostgreSQL 16.15 `FORCE RLS` `KEK` Retirement Reproduction & Remediation (`FND-001` / `DEF-072`)

- **Spike ID:** `SPIKE-T03-01`
- **Evaluated Decisions & Risks:** [`ADR-CAND-12`](../12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), `FND-001` (`DEF-072`), `NFR-011`, `BRULE-032`
- **Raw Measured Output:** [`artifacts/spike01_fnd001_pg16_rls.json`](./artifacts/spike01_fnd001_pg16_rls.json)
- **Isolation & Safety:** Executed inside an ephemeral user-owned `PostgreSQL 16.15 (Ubuntu 16.15-0ubuntu0.24.04.1)` cluster (`127.0.0.1:15432`) initialized via `initdb` in disposable scratch storage with all `7` RC9 migrations (`db/migrations/postgres/0001..0007.sql`) applied verbatim under `tanpopo_app` (`NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS`). Zero production data or repository code was touched.

---

## 1. Hypothesis & Objective

Static source inspection in `TEEP-01`/`02A` (`[SOURCE_VERIFIED]` + `[SUSPECTED_RUNTIME_RISK]`) predicted that `(*Server).handleRetireMasterKEK` (`internal/admin/http/ops_lifecycle.go:196`) would return `remainingDEKs = 0` on PostgreSQL 16 even when active tenant `org_encryption_keys` rows remained wrapped under the retiring `KEK`, because `withOperatorReadTx` sets `app.current_org_id = ''` and `app.is_instance_operator = 'true'` while `org_encryption_keys` (`0001_full_schema_rls_partitions.sql:1363-1367`) enforces `FORCE ROW LEVEL SECURITY` with `USING (org_id = current_setting('app.current_org_id', true))` only.

This spike tested:
1. Whether `FND-001` reproduces at runtime on real PostgreSQL 16.15 under `NOBYPASSRLS`.
2. Whether a `SECURITY DEFINER` function owned by a `NOBYPASSRLS` schema owner can count across `FORCE RLS` via `SET LOCAL row_security = off`, or whether PostgreSQL 16 requires a dedicated `NOLOGIN BYPASSRLS` definer role.
3. Whether `vault_kek_registry` state locking (`DECRYPT_ONLY_REWRAPPING`) prevents concurrent `INSERT/UPDATE` races during multi-org `KEK` rotation without leaking raw `wrapped_org_dek` ciphertexts to operator sessions.

---

## 2. Empirical Results (`2026-11-28`)

| Test Step | Executed SQL / Condition (`tanpopo_app`, `rolsuper=false`, `rolbypassrls=false`) | Observed Result | Verdict |
|---|---|---|---|
| **1. Seed Multi-Org State** | `org_fnd1_a` wrapped under `kek_v2`; **`org_fnd1_b` and `org_fnd1_c` (`2` orgs) still wrapped under `kek_v1`**. | `2` active `kek_v1` rows committed. | Baseline ready |
| **2. RC9 Operator Check (`ops_lifecycle.go:196`)** | `SELECT set_config('app.current_org_id', '', true), set_config('app.is_instance_operator', 'true', true)` -> `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = 'kek_v1'` | **`0`** (`rc9_operator_read_tx_observed_count = 0`) | **`FND-001` RUNTIME REPRODUCED** (prematurely bypasses `409 org_deks_not_rewrapped`!) |
| **3. RC9 Single-Org Context Check** | `current_org_id = 'org_fnd1_a'` (already rewrapped to `kek_v2`) -> same `COUNT(*)` query | **`0`** (`rc9_single_org_tx_observed_count = 0`) | Confirms single-org context also hides sibling org dependencies |
| **4. `NOBYPASSRLS` Schema-Owner `SECURITY DEFINER`** | Function owned by `tanpopo_owner` (`NOBYPASSRLS`) executing `SET LOCAL row_security = off; SELECT COUNT(*) ...` | **`ERROR: query would be affected by row-level security policy for table "org_encryption_keys" (SQLSTATE 42501)`** | **CRITICAL FINDING:** On `FORCE RLS` tables, `NOBYPASSRLS` owners cannot disable RLS even inside `SECURITY DEFINER`! |
| **5. `NOLOGIN BYPASSRLS` `tanpopo_definer` Reference Counter** | `tanpopo_count_kek_dependents('kek_v1')` owned by `tanpopo_definer` (`NOLOGIN NOSUPERUSER BYPASSRLS`, `SET search_path = pg_catalog, public`, checking `is_instance_operator = 'true'`) | **`2`** (`nologin_bypassrls_definer_count = 2`); direct `SELECT COUNT(*) FROM org_encryption_keys` in same TX = **`0`** (`0` ciphertext leakage) | **PASS** (exact count returned; `0` raw DEK row exposure) |
| **6. Negative Tenant Enumeration Guard** | Normal tenant session (`current_org_id = 'org_fnd1_a'`, `is_instance_operator = 'false'`) calls `tanpopo_count_kek_dependents('kek_v1')` | **`ERROR: operator_scope_required (SQLSTATE 42501)`** | **PASS** (`0` cross-tenant oracle) |
| **7. Concurrent Rewrap Race Guard** | `UPDATE vault_kek_registry SET state = 'DECRYPT_ONLY_REWRAPPING' WHERE kek_key_id = 'kek_v1'`; concurrent TX attempts `INSERT INTO org_encryption_keys (org_id='org_fnd1_d', kek_key_id='kek_v1', ...)` | **`ERROR: kek_not_active_for_wrapping: kek_v1 (state=DECRYPT_ONLY_REWRAPPING) (SQLSTATE 23514)`** | **PASS** (closes TOCTOU new-tenant wrap race) |
| **8. Post-Rewrap Retirement** | Rewrap `org_fnd1_b` & `org_fnd1_c` -> `kek_v2`; re-run `tanpopo_count_kek_dependents('kek_v1')` | **`0`** -> `vault_kek_registry.state = 'RETIRED_SCRUBBED'` | **PASS** |

---

## 3. Architectural Impact on `ADR-CAND-12`

1. **Do NOT weaken `org_encryption_keys` RLS with `OR is_instance_operator = 'true'`:** Doing so would expose `wrapped_org_dek` and `nonce` across all tenants to any operator read query.
2. **Provision `tanpopo_definer` (`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS`) in PostgreSQL migrations:** Keep `tanpopo_app` strictly `NOBYPASSRLS` (`CheckNonPrivilegedRole` unchanged), and restrict `tanpopo_definer` to tightly audited `SECURITY DEFINER` scalar/locator functions (`SET search_path = pg_catalog, public`) paired with `idx_org_encryption_keys_kek_id` and `vault_kek_registry` state-lock triggers.
3. **Remediate All 4 Compounding `FND-001` Issues Together in `TEEP-04+`:** (a) PG `tanpopo_count_kek_dependents` + backup/snapshot envelope registry check, (b) `<id>=<base64>` `TANPOPO_MASTER_KEY_PREVIOUS` AAD-preserving parser in `cmd/tanpopo/serve.go:352`, (c) dual-engine `tanpopo vault rotate-kek` + Admin API orchestration, and (d) `config_changelog` + Valkey Pub/Sub `KEY_RETIRE` broadcast scrubbing retired `KEK` bytes across all CP and DP pods (`NFR-011`).
