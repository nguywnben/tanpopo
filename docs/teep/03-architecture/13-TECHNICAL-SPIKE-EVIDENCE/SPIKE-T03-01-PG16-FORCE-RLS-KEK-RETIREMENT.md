# `SPIKE-T03-01` — Live PostgreSQL 16.15 `FORCE RLS` `KEK` Retirement Reproduction, `3`-Role Separation & `SECURITY DEFINER` Adversarial Suite (`FND-001` / `ADR-CAND-12`)

- **Spike ID:** `SPIKE-T03-01`
- **Evaluated Decisions & Risks:** [`ADR-CAND-12`](../12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), `FND-001` (`DEF-072`), `NFR-011`, `BRULE-030`, `BRULE-032`
- **Raw Measured Output:** [`artifacts/spike01_fnd001_pg16_rls.json`](./artifacts/spike01_fnd001_pg16_rls.json)
- **Epistemic Classification:** **`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`** *(Executed on live `PostgreSQL 16.15 (Ubuntu 16.15-0ubuntu0.24.04.1)` TCP cluster `127.0.0.1:15432` initialized via `initdb` in disposable scratch storage and cleanly shut down post-run. Managed cloud PG bootstrap on AWS RDS / GCP CloudSQL / Azure PG remains `[UNVERIFIED]` at runtime in `TEEP-03`.)*

---

## 1. Hypothesis & Security Hardening Objectives

1. **Runtime `FND-001` Reproduction:** Confirm whether `(*Server).handleRetireMasterKEK` (`internal/admin/http/ops_lifecycle.go:196`) returns `remainingDEKs = 0` on real PostgreSQL 16.15 when `2` active tenant `org_encryption_keys` rows remain wrapped under `kek_v1` under `FORCE ROW LEVEL SECURITY`.
2. **Eliminate `SECURITY DEFINER` Privilege-Escalation Vectors (`Finding 4`):** Verify that hardening `tanpopo_definer` with dedicated `SCHEMA tanpopo`, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`, `REVOKE TEMP ON DATABASE`, `0` role memberships, **`SET search_path = pg_catalog, pg_temp`**, `STRICT`, `OPERATOR(pg_catalog.=)`, and **three least-privilege `NOBYPASSRLS NOINHERIT` login roles** (`tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app`) blocks every GUC-spoofing, `SET ROLE`, `pg_temp` table-shadowing, and `public` schema-injection attack at the PostgreSQL kernel level.

---

## 2. Empirical Results (`PostgreSQL 16.15`, `2026-12-01`)

| # | Test Case Executed on Live `PostgreSQL 16.15` | Observed Result (`spike01_fnd001_pg16_rls.json`) | Verdict |
|---|---|---|---|
| `1` | **Seed State (`3` Orgs)** | `org_fnd1_a` wrapped under `kek_v2`; **`org_fnd1_b` & `org_fnd1_c` (`2` orgs) wrapped under `kek_v1`** (`seeded_active_kek_v1_dependents: 2`). | Baseline seeded |
| `2` | **RC9 `ops_lifecycle.go:196` Query Under `NOBYPASSRLS` (`current_org_id = ''`)** | Returned **`0`** (`fnd001_runtime_reproduced: true`); direct `SELECT` under `FORCE RLS` leaked **`0`** rows (`direct_select_under_force_rls_row_leak_cnt: 0`). | **`FND-001` Confirmed** |
| `3` | **Role Privilege & Membership Audit (`pg_roles`, `pg_auth_members`)** | `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` all `NOBYPASSRLS NOINHERIT` (`all_login_roles_nobypassrls_noinherit: true`); `tanpopo_definer` (`NOLOGIN BYPASSRLS`) has **`0` members** (`tanpopo_definer_member_count: 0`). | **PASS** |
| `4` | **Hardened `tanpopo.tanpopo_count_kek_dependents('kek_v1')` as `tanpopo_cp_ops_app`** | Returned exact count **`2`** (`hardened_definer_exact_count: 2`) using `SET search_path = pg_catalog, pg_temp`, `STRICT`, and `OPERATOR(pg_catalog.=)`. | **PASS** |
| `5` | **Concurrent `CreateOrgDEK` Race During `DECRYPT_ONLY_REWRAPPING`** | `INSERT INTO tanpopo.org_encryption_keys (... kek_key_id='kek_v1')` rejected with **`ERROR: kek_not_active_for_wrapping: kek_v1 (SQLSTATE 23514)`**. | **PASS** |
| `6` | **Adversarial #1 — `SET ROLE tanpopo_definer`** | **`ERROR: permission denied to set role "tanpopo_definer" (SQLSTATE 42501)`** | **BLOCKED** |
| `7` | **Adversarial #2 — Tenant Pool Caller GUC Spoof (`set_config('app.is_instance_operator','true',true)`)** | `tanpopo_cp_tenant_app` calling `tanpopo_count_kek_dependents('kek_v1')` rejected with **`ERROR: permission denied for function tanpopo_count_kek_dependents (SQLSTATE 42501)`**. | **BLOCKED** |
| `8` | **Adversarial #3 — Data-Plane Pool (`tanpopo_dp_app`) Function Call** | **`ERROR: permission denied for function tanpopo_count_kek_dependents (SQLSTATE 42501)`** | **BLOCKED** |
| `9` | **Adversarial #4 — Mixed Tenant TX Inside Ops Pool (`current_org_id = 'org_fnd1_a'`)** | **`ERROR: tenant_scoped_tx_forbidden_for_operator_counter (SQLSTATE 42501)`** | **BLOCKED** |
| `10` | **Adversarial #5 — `pg_temp` Shadow Table Hijack (`CREATE TEMP TABLE org_encryption_keys`)** | **`ERROR: permission denied to create temporary tables in database "tanpopo_rc9_repro" (SQLSTATE 42501)`** (`REVOKE TEMP ON DATABASE`). | **BLOCKED** |
| `11` | **Adversarial #6 — `public` Schema Shadow Creation (`CREATE TABLE public.exploit`)** | **`ERROR: permission denied for schema public (SQLSTATE 42501)`** (`REVOKE CREATE ON SCHEMA public FROM PUBLIC`). | **BLOCKED** |
| `12` | **Adversarial #7 — `NULL` & SQLi Metacharacter Inputs (`'kek_v1'' OR 1=1--'`)** | `adv_strict_null_and_metachar_safe: true` (`STRICT` short-circuits `NULL` to `NULL`; typed parameter returns `0`). | **BLOCKED** |

---

## 3. Architectural Impact on `ADR-CAND-12`

- Eliminates reliance on caller-settable `app.is_instance_operator` GUCs by enforcing PostgreSQL native `GRANT EXECUTE` ACLs across separate `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, and `tanpopo_cp_ops_app` (`NOBYPASSRLS NOINHERIT`) pools.
- Eliminates `CVE-2018-1058`-class `search_path` / `pg_temp` hijacking by combining `REVOKE TEMP ON DATABASE`, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`, dedicated `SCHEMA tanpopo`, `SET search_path = pg_catalog, pg_temp`, `STRICT`, and `OPERATOR(pg_catalog.=)`.
