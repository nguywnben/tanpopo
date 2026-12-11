# 01 — `TEEP-03` Architecture Gate Closure, Specification Reconciliations (`SPEC-RECON-01..05`) & Canonical Contract Dictionary (`TEEP-04`)

- **Document ID:** `TEEP-04-DOC-01`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Branch:** `develop` *(synchronized via `--ff-only` from `origin/main` at merge commit `032e7d5d742134833abd0eb85aa262da8ea39d69` under `DEC-099`)*
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)**
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TEEP-05` wave decomposition, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**).*

---

## 1. `TEEP-03` Architecture Intake & Formal Gate Ratification (`DEC-100`)

Following verified `--no-ff` integration of `DEC-099` (`PR #52` -> `origin/main` `032e7d5d742134833abd0eb85aa262da8ea39d69`, preserving `5a95842b226082dc69ee63d78e3946b736d5fed9` and `c509529e0d93f7b3b050ed3e590b2ca944e26f78`), the Founder and Product & Strategy Coordinator formally ratified the `TEEP-03` Architecture Review Gate (`DEC-100`):

1. **All `15` `TEEP-03` Architecture Decision Records Ratified (`PROPOSED` → `ACCEPTED_AT_TEEP_03_GATE`):**
   - `ADR-CAND-04` (Canonical `RFC 8785 JCS` File-Tree Merkle `.tpkg` Signing)
   - `ADR-CAND-08` (Zero-Float `Uint128Pico` / `Int128Pico` `10^-12 USD` Fixed-Point Kernel, Rate Card `v3`, `SubPicoAccumulator` & Dual-ABI `MediaUsage` Bridge — *subject to normative specification reconciliations `SPEC-RECON-01..03` below*)
   - `ADR-CAND-09` (Compiled Typed Monotonic `ABAC` & Routing Expression AST)
   - `ADR-CAND-11` (Polyglot `Go`/`Rust`/`TS` [`Tier-TS-JSSnapshot` & `Tier-TS-AOT`] `wazero` Sandbox, `ABI v1.1` & `DRR` Fair Queuing)
   - `ADR-CAND-12` (PostgreSQL `16` `SCHEMA tanpopo`, `5`-Role `FORCE RLS`, `0`-Member `tanpopo_definer`, & `SYSTEM` Operator `org_id IS NULL` + Mandatory MFA)
   - `ADR-CAND-15` (5-Layer First-Party **Tanpopo Design System (`TDS`)**, Isolated Transitional Astryx Adapter for `W0..W5`, **Wave `W5B` Native `TDS` Cutover with Visual Identity/Palette/Typography/Component Aesthetics Unlocked Pending Founder Google Stitch Approval**, `<= 250 KB` Gzip Budget, & Framework-Independent `tanpopo.ui.v1`)
   - `ADR-CAND-16` (Dual-Engine Verified Backup/PITR/Restore & Pure-Go `GOFIPS140=v1.0.0` Cryptographic Profile)
   - `ADR-CAND-21` (Immutable Secret-Free `JCS` Config Revisions & Forward Non-Resurrecting Rollback)
   - `ADR-CAND-22` (Epoch-Fenced Hierarchical Budget Leases, Evidence-Gated `EXPIRED_UNCERTAIN_QUARANTINED` Recovery, `valkey_run_id` Failover Fencing & Sovereign Regional Envelopes)
   - `ADR-CAND-23` (Capability-Gated Realtime `DIRECT_EPHEMERAL_BROKER` vs `GOVERNED_BIDI_PROXY` & Zero-Drop Rolling Drain)
   - `ADR-CAND-24` (`5D` Scoped `WORM` Legal-Hold Adapter & Dual-Custody Matter-HPKE)
   - `ADR-CAND-25` (In-Boundary `64 KiB` + `4 KiB`-Overlap `AES-256-GCM` Staging & Rune-Safe Streaming DLP)
   - `ADR-CAND-26A` (Clean Cutover to Official Linux Foundation `A2A v1.0.0` & Reversible `a2a_tasks` / `agent_endpoints` Migration)
   - `ADR-CAND-26B` (Pull/Courier Multi-Instance Fleet Governance `.tpinventory` / `.tppromote` / `.tprevoke` & Monotonic Watermarks)
   - `ADR-CAND-27` (Hardened Out-of-Band Erasure `TombstoneWitnessPort` & Independent Monotonic `WitnessTipAnchorPort`)
2. **Baseline Reconciliations & Physical Trade-Offs Ratified:**
   - **`CONF-T03-01`:** Shipped `15`-locale set **`en, zh-Hans, zh-Hant, de, es, fr, id, it, ja, ko, pt, ru, th, tr, vi`** is canonical, with automatic BCP-47 fallback (`pt-BR -> pt`, `zh-CN -> zh-Hans`, `zh-TW/zh-HK -> zh-Hant`).
   - **`CONF-T03-02`:** Final `TDS` font family, palette, radii, elevation, and component aesthetics remain **explicitly unlocked** pending Founder exploration in **Google Stitch** (`Wave W5B`); existing offline `Google Sans` OFL-1.1 `.woff2` assets serve solely as a zero-CDN transitional baseline during `Waves W0..W5`, and unused `@fontsource/figtree` is slated for removal in `W0`.
   - **`CONF-T03-03`:** `runtime.proto` `MediaUsage` deprecates `double` fields `3..4`, appends integer/string fields `7..12`, hard-rejects non-zero/negative-zero/`NaN`/`Inf` float bits on `abi_version >= "1.1"`, and normalizes legacy `abi_version == "1.0"` finite `0..86400s` floats once at the Host ABI boundary to `uint64` `HalfEven` milliseconds (`0` floats in `internal/finops`).
   - **`TENS-T03-01..05`:** All five physical distributed-systems trade-offs (`CAP` partition `429` vs `0` overrun, `Mode A`/`Mode D` physical witness fault domains + `COND-PO-02` `KEK` rotation, finite drain reconnect notices for `>300s` sessions, dual-profile `TS` SDK, and bounded encrypted `StagingStore` disk quotas) are ratified as normative specification invariants.

---

## 2. Normative Resolution of Material Specification Inconsistencies (`SPEC-RECON-01 .. 05`)

### 2.1 `SPEC-RECON-01` — SQLite `STRICT` Table Storage Types & Constraint Discipline

- **Inconsistency Identified in `TEEP-03` Prose:** Certain `TEEP-03` summary tables (`DOC-04:108,296`, `ADR-CAND-08:45,75,95`, `logical-data-entities.json`) used SQL shorthand `CHAR(38)`, `VARCHAR(N)`, `BIGINT`, or `BOOLEAN` when describing SQLite `STRICT` columns. In SQLite `3.37+` (`verified on SQLite 3.50.6`), `CREATE TABLE ... STRICT` **rejects any type name outside `{INT, INTEGER, REAL, TEXT, BLOB, ANY}` with `Parse error: unknown datatype`**.
- **Normative `TEEP-04` Rule (`Mandatory Across All SQLite STRICT DDL`):**
  1. Every new and migrated SQLite table created under `STRICT` mode MUST declare columns **exclusively** with `INTEGER`, `TEXT`, `BLOB`, `REAL` *(never used for money)*, or `INT`:
     - **`Uint128Pico` (`10^-12 USD`) Unsigned Columns (`*_picos`):** `TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(col) = 'text' AND length(col) = 38 AND col NOT GLOB '*[^0-9]*')` (canonical `38`-character zero-padded ASCII decimal string `'00000000000000000000000000000000000000'` .. `'99999999999999999999999999999999999999'`, preserving lexicographical `ORDER BY` / `<` / `<=` / `>` / `>=` equivalence with numeric order!).
     - **`Int128Pico` Signed Variance Columns (`variance_picos_signed`):** Separate `variance_is_negative INTEGER NOT NULL DEFAULT 0 CHECK (variance_is_negative IN (0, 1))` + `variance_picos_mag TEXT NOT NULL CHECK (length(variance_picos_mag) = 38 AND variance_picos_mag NOT GLOB '*[^0-9]*' AND NOT (variance_is_negative = 1 AND variance_picos_mag = '00000000000000000000000000000000000000'))` (`enforcing canonical +0 at the SQLite constraint layer`).
     - **64-Bit Signed Integer Micros, Timestamps & Counters (`*_micros`, `*_ms`, `version`, `seq_no`):** `INTEGER NOT NULL` (`64`-bit two's-complement signed integer in SQLite `STRICT`).
     - **Sub-Micro Remainder (`*_pico_rem`):** `INTEGER NOT NULL DEFAULT 0 CHECK (col >= 0 AND col <= 999999)`.
     - **Booleans (`is_*`, `enabled`, `revoked`):** `INTEGER NOT NULL DEFAULT 0 CHECK (col IN (0, 1))` (mapped `1:1` to `BOOLEAN` in PostgreSQL `16` by `check.go --db-parity`).
     - **Bounded Identifiers & Strings (`id`, `org_id`, `slug`, `sha256`):** `TEXT NOT NULL CHECK (length(col) <= N)` (mapped `1:1` to `VARCHAR(N)` / `CHAR(64)` / `TEXT` in PostgreSQL `16`).
     - **Ciphertexts, Nonces, Keys & Binary Hashes:** `BLOB NOT NULL` (mapped `1:1` to `BYTEA NOT NULL` in PostgreSQL `16`).
  2. Existing `57` RC9 SQLite tables (`created prior to STRICT`) migrate cleanly under expand-only `ALTER TABLE ADD COLUMN` using `TEXT` / `INTEGER` / `BLOB` with explicit `typeof(col)` + `length(col)` + `NOT GLOB` `CHECK` constraints, while `tanpopo db migrate-engine` and fresh `v1.0.0` `STRICT` bootstrap tables enforce `STRICT` natively (`contracts/sql/sqlite_strict_v1_target.sql`).

### 2.2 `SPEC-RECON-02` — PostgreSQL `16` Exact Integer Division (`div`/`mod`) & Prohibition of SQL Monetary Rounding

- **Inconsistency Identified in `TEEP-03` Prose:** `ADR-CAND-08:95` wrote `(SUM(cost_picos) / 1000000)::bigint` as shorthand for deriving `floor_micros` in PostgreSQL. In PostgreSQL `16`:
  - `NUMERIC / INTEGER` performs **fractional `NUMERIC` division** (`7500000::numeric / 1000000 = 7.5000000000000000`), and casting fractional `NUMERIC` to `::bigint` **rounds half-away-from-zero (`7.5 -> 8`, NOT `floor = 7`!)**.
  - Similarly, PostgreSQL `ROUND(numeric)` rounds **half-away-from-zero** (`6.5 -> 7`, `7.5 -> 8`), violating `ADR-CAND-08`'s mandatory IEEE-754 / banker's **`HalfEven`** (`6.5 -> 6`, `7.5 -> 8`) settlement rule!
- **Normative `TEEP-04` Rule (`Mandatory Across All PostgreSQL SQL & Go FinOps Code`):**
  1. **Zero SQL Fractional Division or `ROUND()` on Monetary Columns:** `NUMERIC / INTEGER`, `(picos / 1000000)::bigint`, `ROUND(numeric)`, and `FLOAT`/`DOUBLE PRECISION` casts are **statically forbidden** on monetary expressions (`enforced by scripts/ci/check.go --finops-no-float`).
  2. **Exact Integer Quotient & Remainder in PostgreSQL:** Whenever SQL projects `(floor_micros, pico_rem)` from `NUMERIC(38,0)` `picos`, it MUST use PostgreSQL's exact integer quotient and remainder functions:
     - `div(picos_col, 1000000::numeric)::bigint` (`exact truncated/floor quotient for non-negative picos: div(7500000, 1000000) == 7`, `div(6500000, 1000000) == 6`)
     - `mod(picos_col, 1000000::numeric)::integer` (`exact remainder in [0..999,999]: mod(7500000, 1000000) == 500000`)
  3. **Exclusive Go `fixedpoint` Authority for `HalfEven` & `CeilMicros`:** All rate-card multiplication, `SubPicoAccumulator` chunk/item folding, `HalfEven` settlement rounding, and rational pre-hold ceiling (`MulDivCeilMicros >= 1`) execute **exclusively** inside Go `internal/pkg/fixedpoint` (`Tier 0`) before persisting already-integer `picos`, `floor_micros`, and `pico_rem`.

### 2.3 `SPEC-RECON-03` — Three-Tier Monetary Aggregation & Overflow Bounds

- **Inconsistency Identified in `TEEP-03` Prose:** `ADR-CAND-08:95` and `DOC-06:34` described SQLite carry-propagating SQL `SUM(cost_micros) + SUM(cost_pico_rem) / 1000000` without bounding multi-row `SUM(INTEGER)` overflow (`SQLite raises runtime error "integer overflow" if SUM(cost_micros) > 9,223,372,036,854,775,807` or `SUM(cost_pico_rem) > 9.223e18`), and PG `div(SUM(cost_picos), 1000000)::bigint` throws `SQLSTATE 22003 (bigint out of range)` if multi-year cumulative spend exceeds `MaxRowMicrosBackedPicos` (`~\$9.223T`).
- **Normative `TEEP-04` Three-Tier Bound Contract:**
  1. **Tier B1 — Single-Event / Per-Period `*_micros`-Backed Row Bound (`MaxRowMicrosBackedPicos`):**
     $$\text{MaxRowMicrosBackedPicos} = (2^{63} - 1) \times 10^6 + 999{,}999 = \mathbf{9{,}223{,}372{,}036{,}854{,}775{,}807{,}999{,}999\text{ picos}} \approx \$9.223\text{T USD}$$
     Enforced on `budget_reservations`, `usage_settlements`, `budget_escrows`, and single-period `budget_ledgers` where legacy `int64` `*_micros` (`floor_micros`) + `*_pico_rem` (`[0..999,999]`) are stored alongside `*_picos`. Any input exceeding `MaxRowMicrosBackedPicos` fails closed at admission/validation (`HTTP 422 monetary_bound_exceeded`).
  2. **Tier B2 — Multi-Year / Enterprise Rollup & Persistable `128`-Bit Bound (`MaxDecimal38Picos`):**
     $$\text{MaxDecimal38Picos} = 10^{38} - 1 = \mathbf{99{,}999{,}999{,}999{,}999{,}999{,}999{,}999{,}999{,}999{,}999{,}999{,}999\text{ picos}} \approx \$10^{26}\text{ USD}$$
     Enforced by `Uint128Pico.AddPersistable(b)` prior to writing `usage_rollups_hourly`, `finops_period_seals`, `invoice_reconciliation_imports`, or multi-year summaries (`guaranteeing 0 values in [10^38, 2^128 - 1] ever hit PG NUMERIC(38,0) or SQLite 38-char TEXT`).
  3. **Tier B3 — Safe Dual-Engine Aggregation Contract (Zero `SUM` Overflow):**
     - **SQLite Aggregation:** `rollup.Aggregator` and FinOps Explorer queries **NEVER** execute raw unbounded `SUM(cost_micros)` across arbitrary multi-row ranges. Instead, SQLite queries stream `cost_picos` (`38`-char `TEXT`) rows (or bounded batches `<= 1,000` rows checked in Go) and fold exact sums via `Uint128Pico.AddPersistable` in Go (`0` heap allocs, `0` `SQLite integer overflow` risk up to `10^38 - 1` picos!).
     - **PostgreSQL `16` Aggregation:** Queries compute `COALESCE(SUM(cost_picos), 0)::numeric(38,0) AS total_picos` (`checked <= MaxDecimal38Picos`) and guard legacy `int64` micro projection via:
       ```sql
       CASE
         WHEN COALESCE(SUM(cost_picos), 0) <= 9223372036854775807999999::numeric
         THEN div(COALESCE(SUM(cost_picos), 0), 1000000::numeric)::bigint
         ELSE NULL
       END AS total_floor_micros,
       mod(COALESCE(SUM(cost_picos), 0), 1000000::numeric)::integer AS total_pico_rem,
       (COALESCE(SUM(cost_picos), 0) > 9223372036854775807999999::numeric) AS micros_projection_overflowed
       ```
       OpenAPI `3.1` Rollup/Summary DTOs always populate exact `total_cost_pico_str` (`"0"` .. `38` digits); when `micros_projection_overflowed == true`, `total_cost_micros` is `null` (nullable `int64`) and `micros_projection_overflowed: true` signals callers to read `total_cost_pico_str`.

### 2.4 `SPEC-RECON-04` — Preservation of Open Historical Assurance & Epistemic Obligations

- **Normative `TEEP-04` Rule:** Specification engineering does **not** close runtime defects, performance hypotheses, or release gates:
  - All **`20 / 20` Foundational Risks (`FND-001..020`)**, all historical **`DEF-*`** defects (`DEF-004, 041, 043, 044, 048, 049, 072, 077, 078, 080, 081, 082, 083, 085, 086`, etc.), all **`14` Product Gaps (`PG-001..014`)**, all **`RR-001..029`** release-readiness items, and all **`5` Product Owner Conditions (`COND-PO-01..05`)** remain **`OPEN / UNVERIFIED_IN_PRODUCTION`** (`recorded in data/residual-risks-and-assurance-ledger.json`).
  - `QA-005` remains historical/incomplete for `SCEN-E`, and **`GATE-REL-07` remains `BLOCKED`** (`0` tags, `0` releases, `UNSIGNED_INTERNAL_RC`).

### 2.5 `SPEC-RECON-05` — Unified `129`-Table Physical Schema Dictionary (`RC9` `57` Tables + `SCEN-E` `72` New Tables, Zero Synonym Drift)

To eliminate prose table-name synonyms between `TEEP-03` `DOC-04` and `logical-data-entities.json` while preserving `100%` of the `57` frozen RC9 SQL tables for `N-1` expand-only upgrades, **every `TEEP-04` document, SQL DDL file, and traceability row MUST use exclusively the `129` canonical physical table names below**:

- **Synonym Canonicalizations Locked:**
  - `rate_card_tiers` *(replaces `model_rate_tiers` synonym; paired with `rate_card_versions` and `catalog_price_quarantines`)*
  - `model_intelligence_packs` *(replaces `catalog_packs` synonym)*
  - `batch_job_items` *(replaces `batch_items` synonym)*
  - `eval_cases` (suite test-case definitions) + `eval_case_results` (per-run execution results) — **both** retained as distinct normalized tables
  - `rollup_watermarks`, `invoice_reconciliation_imports`, and `system_preambles` — explicitly included as first-class physical tables

| Group | Canonical Physical Tables (`129` Total = `57` Preserved/Evolved RC9 + `72` New `SCEN-E`) |
|---|---|
| **G1. Tenancy, Hierarchy & IAM (`17` tables)** | *RC9 (`7`):* `organizations`, `projects`, `environments`, `principals`, `role_bindings`, `member_enrollment_tokens`, `virtual_keys` · *New `SCEN-E` (`10`):* `enterprises`, `org_units`, `principal_login_directory`, `admin_sessions`, `mfa_enrollments`, `idp_federations`, `scim_tokens`, `wif_trust_policies`, `admin_api_tokens`, `migration_principal_lineage` |
| **G2. Vault, KMS, OAuth, Privacy & Legal Holds (`17` tables)** | *RC9 (`10`):* `org_encryption_keys`, `project_encryption_keys`, `secret_credentials`, `connection_secret_bindings`, `vault_key_generations`, `vault_shred_requests`, `vault_pending_shred_cleanups`, `oauth_authorization_sessions`, `oauth_token_states`, `oauth_token_leases` · *New `SCEN-E` (`7`):* `vault_kek_registry`, `subject_privacy_salts`, `hpke_debug_capsules`, `legal_hold_matters`, `legal_hold_custodians`, `tombstone_witness_entries`, `data_classification_policies` |
| **G3. Providers, Models, Rate Cards, Routing, Policy & Cache (`16` tables)** | *RC9 (`10`):* `provider_adapters`, `provider_connections`, `logical_models`, `model_deployments`, `policies`, `route_policies`, `route_targets`, `config_changelog`, `response_cache_entries`, `idempotency_records` · *New `SCEN-E` (`6`):* `model_intelligence_packs`, `rate_card_versions`, `rate_card_tiers`, `catalog_price_quarantines`, `ptu_capacity_commitments`, `semantic_cache_namespaces` |
| **G4. FinOps `Uint128Pico` Ledgers, Leases, Rollups & Invoices (`13` tables)** | *RC9 (`6`):* `budget_ledgers`, `budget_reservations`, `budget_reservation_ledgers`, `usage_settlements`, `usage_rollups_hourly`, `valkey_hold_checkpoints` · *New `SCEN-E` (`7`):* `budget_lease_allocations`, `budget_escrows`, `rollup_watermarks`, `finops_period_seals`, `invoice_reconciliation_imports`, `invoice_variance_lines`, `cost_anomalies` |
| **G5. Staged Files, Batches, Realtime, Media, Threads & RAG (`10` tables)** | *New `SCEN-E` (`10`):* `tenant_staged_files`, `batch_jobs`, `batch_job_items`, `realtime_sessions`, `media_async_jobs`, `conversation_threads`, `conversation_items`, `rag_knowledge_sources`, `rag_index_bindings`, `context_compaction_policies` |
| **G6. MCP, Official LF `A2A v1.0.0`, Prompts & Evaluations (`19` tables)** | *RC9 (`6`):* `mcp_servers`, `mcp_tools`, `mcp_tool_grants`, `approval_requests`, `agent_endpoints`, `a2a_tasks` · *New `SCEN-E` (`13`):* `mcp_sessions`, `mcp_tool_pins`, `mcp_drift_reports`, `a2a_push_configs`, `causal_trees`, `prompt_templates`, `prompt_versions`, `prompt_aliases`, `system_preambles`, `eval_suites`, `eval_cases`, `eval_runs`, `eval_case_results` |
| **G7. Extensions, Marketplace, Telemetry, Audit & Notifications (`21` tables)** | *RC9 (`16`):* `extension_packages`, `extension_versions`, `extension_installations`, `extension_revocations`, `extension_revocation_actions`, `org_extension_policies`, `marketplace_feed_cursors`, `marketplace_index_entries`, `request_traces_meta`, `debug_payload_blobs`, `audit_events`, `admin_change_requests`, `emergency_kill_switches`, `webhook_subscriptions`, `webhook_event_outbox`, `webhook_deliveries` · *New `SCEN-E` (`5`):* `extension_ui_descriptors`, `audit_chain_heads`, `audit_partition_seals`, `notifications_inbox`, `notification_preferences` |
| **G8. Config Revisions, Sovereign Cells, Chaos, Ops & Fleet (`16` tables)** | *RC9 (`2`):* `cluster_nodes`, `distributed_leases` · *New `SCEN-E` (`14`):* `config_jcs_blobs`, `config_entity_revisions`, `config_workspace_revisions`, `solution_pack_deployments`, `regional_cells`, `backup_verification_runs`, `chaos_drill_receipts`, `incident_dossiers`, `security_advisories`, `fleet_spokes`, `fleet_spoke_binding`, `fleet_promotions`, `fleet_directives`, `fleet_directive_watermarks` |

*(Exact union: **`57` preserved/evolved RC9 tables + `72` new `SCEN-E` tables = `129` canonical physical tables**, `100%` identical in table name and logical column set between `contracts/sql/sqlite_strict_v1_target.sql` and `contracts/sql/postgres16_rls_v1_target.sql`!)*

---

## 3. Canonical Cross-Surface Wire & Error Conventions

1. **Primary Key & Resource ID Prefix Registry (`UUIDv7` + Crockford Base32 `<= 32` chars in `VARCHAR(40)` / `TEXT`):**
   - `ent_*` (Enterprise), `org_*` (Organization), `ou_*` (OrgUnit), `prj_*` (Project), `env_*` (Environment), `prc_*` (`prc_sys_*` System Operator / Tenant Principal), `ses_*` (Admin Session), `pat_tp_*` (Personal Admin Token), `sak_tp_*` (Service Admin Key), `scim_tp_*` (SCIM Bearer), `vk_tp_<env>_*` (Virtual Key), `psu_*` (Subject Privacy Pseudonym), `kek_*` (Vault KEK), `lhm_*` (Legal Hold Matter), `adp_*` (Adapter), `con_*` (Connection), `mdl_*` (Logical Model), `dep_*` (Deployment), `rcv_*` (Rate Card Version), `pol_*` (Policy), `rte_*` (Route), `bdg_*` (Budget Ledger), `bls_*` (Budget Lease Slice), `brv_*` (Reservation), `esc_*` (Durable Escrow), `stl_*` (Settlement), `fps_*` (FinOps Period Seal), `fil_*` (Staged File), `bat_*` (Batch Job), `rts_*` (Realtime Session), `cnv_*` (Conversation Thread), `mcp_*` (MCP Server), `apr_*` (Approval Request), `agt_*` (A2A Agent), `tsk_*` (A2A Task), `cst_*` (Causal Tree), `prm_*` (Prompt Template), `pvr_*` (Prompt Version), `evs_*` (Eval Suite), `evr_*` (Eval Run), `ext_*` (Extension Installation), `rev_*` (Config Revision), `sol_*` (Solution Pack), `cel_*` (Regional Cell), `spk_*` (Fleet Spoke), `fpr_*` (Fleet Promotion), `fdr_*` (Fleet Directive).
2. **Canonical Error Envelope (`CanonicalError` Across All HTTP Planes):**
   ```json
   {
     "error": {
       "code": "project_budget_exceeded",
       "message": "Request pre-hold exceeds available project budget.",
       "request_id": "req_01j...",
       "retryable": false,
       "details": {}
     }
   }
   ```
   - Mapped deterministically to JSON-RPC `2.0` (`-32020 HeaderMismatch`, `-32001 Unauthorized`, `-32029 BudgetOrRateLimited`, `-32602 InvalidParams`), LF `A2A v1.0.0` Problem/JSON-RPC errors, and CLI exit codes (`0` OK, `2` Validation/Args/PlanDiff, `10` Network/Timeout, `14` Auth/RBAC/ABAC/MFA/CanaryLeak, `22` Hash/Signature/Merkle/Witness/Schema Integrity Failure, `30` Internal, `31` Dirty Migration / Unreconciled Tombstone Fence).
3. **Monetary DTO Wire Convention (`OpenAPI 3.1` & `GitOps`):**
   - Every monetary field exposes **both** legacy `int64` `*_micros` (`nullable` only on multi-year aggregate rollups where `micros_projection_overflowed == true`) **and** canonical non-negative ASCII integer string `*_pico_str` (`pattern: "^(0|[1-9][0-9]{0,37})$"`, signed `^-(0|[1-9][0-9]{0,37})$` only on `variance_pico_signed_str` where `-0` is forbidden).
4. **First-Party `Tanpopo Design System` (`TDS`) & `Wave W5B` Contract Guard:**
   - All `TEEP-04` UI specifications target `web/console/src/ui/{tokens,theme,primitives,patterns}` and `contracts/schemas/tanpopo-ui-v1.schema.json`.
   - `@astryxdesign/*` is strictly isolated inside `web/console/src/ui/adapters/astryx/**` as a **transitional `Waves W0..W5` bridge**.
   - **Final visual identity, color palette, typography/font family, corner radii, elevation, and component aesthetics remain UNLOCKED** pending Founder approval in **`Wave W5B`** (`Google Stitch` design exploration).
