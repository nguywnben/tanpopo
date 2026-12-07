# 04 — Data Architecture, Dual-Engine Storage, PostgreSQL `FORCE RLS` & Zero-Downtime Migrations

- **Document ID:** `TEEP-03-DOC-04`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `develop` *(consolidated from `planning/teep-03-architecture` and reconciled at `TEEP-04` intake per `DEC-100`)*
- **Machine-Readable Companions:** [`data/logical-data-entities.json`](./data/logical-data-entities.json), [`data/logical-data-entities.csv`](./data/logical-data-entities.csv)
- **Governance Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** (`QA-005` remains incomplete; `GATE-REL-07` remains **`BLOCKED`**; `0` `FND-*`, `DEF-*`, `PG-*`, or `RR-*` historical defects are claimed closed).
- **Related Architecture Documents & Accepted ADRs:** [`00-ARCHITECTURE-INDEX`](./00-ARCHITECTURE-INDEX.md), [`01-INTAKE-RECONCILIATION`](./01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md), [`02-SYSTEM-CONTEXT`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md), [`03-DOMAIN-BOUNDARIES`](./03-DOMAIN-BOUNDARIES-COMPONENT-OWNERSHIP-AND-RC9-EVOLUTION.md), [`05-SECURITY-PRIVACY-IAM-CRYPTO`](./05-SECURITY-PRIVACY-IAM-CRYPTO-AND-CONTAINMENT-ARCHITECTURE.md), [`06-FINOPS-ARITHMETIC-SETTLEMENT`](./06-FINOPS-ARITHMETIC-ADMISSION-SETTLEMENT-AND-RECONCILIATION.md), [`10-OBSERVABILITY-RESILIENCE-GITOPS-FLEET`](./10-OBSERVABILITY-RESILIENCE-GITOPS-BACKUP-AND-FLEET-ARCHITECTURE.md), [`00-ADR-INDEX`](./12-ADR-REGISTER/00-ADR-INDEX.md) ([`ADR-CAND-08`](./12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-12`](./12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), [`ADR-CAND-16`](./12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-21`](./12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md), [`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), [`ADR-CAND-24`](./12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md), [`ADR-CAND-25`](./12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26A`](./12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md), [`ADR-CAND-26B`](./12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md), [`ADR-CAND-27`](./12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md)), and [`00-SPIKE-INDEX`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md).
- **Governed Enablers, Rules & Risks:** `ARCH-001..003`, `ARCH-005`, `ARCH-006`, `ARCH-010..013`, `ARCH-016`, `ARCH-017` · `BRULE-002`, `006`, `010`, `011`, `017..021`, `025`, `030..035`, `041`, `053..055`, `060` · `LC-01..LC-22` · `NFR-001`, `002`, `006..012`, `016`, `017` · `FND-001`, `002`, `005`, `007..009`, `011`, `014`.

---

## 1. Dual-Engine Storage Architecture (`SQLite WAL` <-> `PostgreSQL 16+`, `ARCH-005`)

Tanpopo `v1.0.0` (`SCEN-E`, `100%` Apache-2.0 per `DEC-CAND-01=A`) maintains first-class operational and semantic parity across two relational storage engines behind `Tier 1` dialect-neutral repository ports (`internal/storage/port`), without requiring ClickHouse, Kafka, or external daemons in `Mode A` (`REJ-004`):

```mermaid
flowchart TB
    subgraph Domains["Tier 4-6 Callers (Control Plane, Hot-Path Snapshot & Settlement Workers)"]
        CP["Control-Plane Mutations (If-Match OCC + Transactional Outbox)"]
        Snap["Incremental ConfigSnapshot Delta Loader (ARCH-006)"]
        Batcher["Group-Commit Settlement & Trace Micro-Batcher (5-10ms / 256 rows, ARCH-005)"]
    end

    subgraph Ports["Tier 1: Dialect-Neutral Storage & Staging Ports (internal/storage/port)"]
        TxPort["TenantTx / OperatorTx / DefinerLocatorPort / CopyBatchPort"]
        StagePort["Chunked AES-256-GCM StagingStore & 5D WORMArchivePort (ADR-CAND-24, 25)"]
    end

    subgraph SQLiteEngine["Tier 2A: Mode A Embedded SQLite 3 Engine (modernc.org/sqlite, CGO_ENABLED=0)"]
        SRead["Concurrent WAL Reader Pool (MaxOpenConns = max(4, NumCPU), query_only=1)"]
        SWrite["Single Serialized Writer Pool (MaxOpenConns = 1, BEGIN IMMEDIATE, synchronous=NORMAL)"]
        SWAL[("Local SQLite DB + .db-wal + Tombstone Witness File")]
    end

    subgraph PGEngine["Tier 2B: Mode B/C/E PostgreSQL 16+ Engine (SCHEMA tanpopo, pgx/v5 pgxpool)"]
        PGApp["3 Least-Privilege NOBYPASSRLS NOINHERIT Pools (dp_app / cp_tenant_app / cp_ops_app)"]
        PGDef["8 Hardened SECURITY DEFINER Functions Owned by tanpopo_definer (0-Member NOLOGIN BYPASSRLS)"]
        PGPart[("PG 16+ SCHEMA tanpopo FORCE RLS Tables + Monthly Partitions + pgx.CopyFrom")]
    end

    CP & Snap & Batcher --> TxPort
    TxPort --> SRead & SWrite
    SRead & SWrite --> SWAL
    TxPort --> PGApp
    PGApp --> PGDef & PGPart
```

### 1.1 Engine Configuration & Hot-Path Write Batching (`ARCH-005`, `NFR-001`, `NFR-002`)

Frozen RC9 (`[SOURCE_VERIFIED]`) restricts `internal/storage/sqlite/store.go:104` to `SetMaxOpenConns(1)` for both reads and writes and executes per-request synchronous `INSERT` fsyncs on `usage_settlements` and `request_traces_meta` across both engines — contributing directly to the historical QA-005 baselines of `109.48 req/s` on single-node SQLite and `56.86 req/s` on 2-vCPU Docker PG16 HA (`[HISTORICAL_QA005_OBSERVED]`). The `v1.0.0` storage architecture (`[DESIGN_PROPOSAL]`) eliminates both bottlenecks:

| Architectural Dimension | `Mode A` — Embedded `SQLite 3 WAL` (`modernc.org/sqlite`) | `Mode B / C / D / E` — `PostgreSQL 16+` (`pgx/v5`, `SCHEMA tanpopo`) | Enforced Parity & Durability Invariant |
|---|---|---|---|
| **Connection Topology** | **Split Dual Pool:** `readerDB` (`MaxOpenConns = max(4, runtime.NumCPU())`, `_pragma=query_only(1)`) + `writerDB` (`MaxOpenConns = 1`, `_txlock=immediate`) eliminating intra-process `SQLITE_BUSY` contention (`NFR-002`). | **3 Role-Separated `pgxpool`s (`dp_app`, `cp_tenant_app`, `cp_ops_app`):** `AfterConnect` verifies `CheckNonPrivilegedRole` (`super=false`, `bypassrls=false`, `inherit=false`, `has_temp=false`, `member_of_definer=false`) and `AfterRelease` runs `DISCARD ALL` / `RESET ALL`. | `100%` `CGO_ENABLED=0` static Go binaries (`NFR-017`). |
| **PRAGMA / Session Guards** | `journal_mode=WAL`, `synchronous=NORMAL`, `foreign_keys=ON`, `busy_timeout=5000`, `wal_autocheckpoint=1000`, `journal_size_limit=67108864` (`64 MiB`), `temp_store=MEMORY`. | `REVOKE TEMP ON DATABASE` + `REVOKE CREATE ON SCHEMA public`; every tenant tx runs `SET LOCAL app.current_org_id = $1`, `SET LOCAL statement_timeout = '15s'`, `SET LOCAL idle_in_transaction_session_timeout = '30s'`. | Unscoped queries on tenant tables return `0` rows (`FORCE RLS`) or fail closed in port guard (`SQLite`). |
| **Settlement & Trace Group-Commit (`ARCH-005`)** | Bounded in-memory channel (`cap = 4096`) flushes every `5 ms` (`configurable 2–10 ms`) or `256` records inside **one** `BEGIN IMMEDIATE ... COMMIT` prepared statement batch. | Bounded channel flushes every `5 ms` or `512` records via `pgx.CopyFrom` (traces) + single multi-row pipelined CTE batch (`usage_settlements` + `budget_ledgers` delta). | **Durability-Before-Release:** Caller's pre-request budget hold is **never** released until the settlement batch `COMMIT` succeeds (`ARCH-005`); queue saturation sheds new admissions (`HTTP 503 storage_backpressure`) with `tanpopo_storage_batch_shed_total` telemetry rather than dropping committed settlements. |
| **Time-Series Partitioning** | Logical time-window indexing (`settled_at_ms`, `created_at_ms`) + incremental chunked `DELETE ... WHERE rowid IN (SELECT rowid ... LIMIT 1000)` reaper (`ttl.Cleaner`) + scheduled `PRAGMA optimize`. | Declarative monthly `PARTITION BY RANGE` on `usage_settlements`, `request_traces_meta`, `audit_events`, and `security_incidents`; `PartitionManager` pre-creates `T + 2` future months and detaches expired months after `AuditPartitionSeal` (`ARCH-010`) and `5D` Legal-Hold checks (`BRULE-033`). | Identical SQL query semantics; monthly partition boundaries align to UTC month starts (`BIGINT`/`INTEGER` epoch ms). |

### 1.2 Lossless Cross-Engine Data-Type Canonicalization Contract (`SPEC-RECON-01..03`)

To prevent dialect-skew defects such as `DEF-086` (`FND-011`, where SQLite `TEXT` accepted long budget IDs that PostgreSQL `VARCHAR(40)` rejected `[HISTORICAL_QA005_OBSERVED]`):

1. **Identifiers (`SQLite STRICT TEXT` <-> `PG16 VARCHAR`):** `<prefix>_<26_crockford_base32_uuidv7>` (`30` chars) stored in PostgreSQL `VARCHAR(40)` and `SQLite STRICT` `TEXT NOT NULL CHECK (length(col) <= 40)` for generated primary keys, and PostgreSQL `VARCHAR(128)` <-> `SQLite STRICT` `TEXT NOT NULL CHECK (length(col) <= 128)` uniformly across both engines for composite/operator-supplied identifiers (`budget_ledgers.id`, `scope_id`, `audit_events.target_id`, `config_changelog.entity_id`, `cluster_nodes.node_id`; `SPEC-RECON-01` — `SQLite STRICT` forbids `VARCHAR`, `CHAR`, `BIGINT`, and `BOOLEAN`).
2. **Timestamps:** `100%` UTC Unix epoch milliseconds (`BIGINT NOT NULL` in PG16 <-> `INTEGER NOT NULL` in `SQLite STRICT`), eliminating `TIMESTAMPTZ` timezone/microsecond rounding drift (`CT-32`).
3. **Monetary Amounts (`ADR-CAND-08`, `DEC-CAND-08`, `SPEC-RECON-01..03`):** Zero `REAL`, `FLOAT`, or `DOUBLE PRECISION` columns anywhere in the schema (`internal/pkg/fixedpoint`). `Uint128Pico` (`10^-12 USD`, bounded by `MaxDecimal38Picos = 10^38 - 1` and `MaxRowMicrosBackedPicos = 9,223,372,036,854,775,807,999,999` where `BIGINT`/`INTEGER` `*_micros` is projected) persists losslessly as exact `NUMERIC(38, 0)` `*_picos` in PostgreSQL (`CHECK (cost_picos = (cost_micros::numeric * 1000000) + cost_pico_rem::numeric)`, using `div(picos, 1000000::numeric)::bigint` and `mod(picos, 1000000::numeric)::integer` for floor projections rather than half-away-from-zero `::bigint` cast) and `38`-digit zero-padded ASCII decimal `TEXT` `*_picos` in SQLite **`STRICT` tables** (`CHECK (typeof(col) = 'text' AND length(col) = 38 AND col NOT GLOB '*[^0-9]*')` — rejecting non-digits, wrong lengths, and raw integers as verified in `SPIKE-T03-04`), paired with `INTEGER`/`BIGINT` `*_micros` (`floor(picos / 1,000,000)`) and `INTEGER`/`INT` `*_pico_rem` (`[0..999,999]`), folded across multi-row rollups via Go `Uint128Pico` (`preventing 64-bit SQLite SUM(*_micros) overflow above ~\$9.223T`).
4. **Structured Documents & Booleans:** PostgreSQL `JSONB` pairs `1:1` with `SQLite STRICT` `TEXT NOT NULL CHECK (json_valid(col))`; PostgreSQL `BOOLEAN` pairs `1:1` with `SQLite STRICT` `INTEGER NOT NULL CHECK (col IN (0, 1))` scanned via `port.FlexBool`; binary digests/ciphertexts use `BYTEA` <-> `BLOB`.

---

## 2. Complete `v1.0.0` Logical Entity Model (`RC9` Foundation + `SCEN-E` Expansion)

### 2.1 Domain Entity-Relationship Overview (`26` Functional Domains)

```mermaid
erDiagram
    ENTERPRISES ||--o{ ORGANIZATIONS : "governs (optional)"
    ORGANIZATIONS ||--o{ ORG_UNITS : "nests (0..N)"
    ORGANIZATIONS ||--o{ PROJECTS : "isolates (FORCE RLS)"
    ORG_UNITS ||--o{ PROJECTS : "delegates"
    PROJECTS ||--o{ ENVIRONMENTS : "slices (dev/staging/prod)"
    ORGANIZATIONS ||--|| ORG_ENCRYPTION_KEYS : "wraps Org DEK"
    VAULT_KEK_REGISTRY ||--o{ ORG_ENCRYPTION_KEYS : "guards KEK retirement"
    ORG_ENCRYPTION_KEYS ||--o{ PROJECT_ENCRYPTION_KEYS : "wraps Project DEK"
    ORGANIZATIONS ||--o{ PRINCIPALS : "owns (NULL for SYSTEM)"
    PRINCIPALS ||--|| PRINCIPAL_LOGIN_DIRECTORY : "blind HMAC locator"
    PROJECTS ||--o{ VIRTUAL_KEYS : "scopes vk_tp_*"
    PROJECTS ||--o{ ROUTE_POLICIES : "routes"
    ORGANIZATIONS ||--o{ BUDGET_LEDGERS : "caps Uint128Pico"
    BUDGET_LEDGERS ||--o{ BUDGET_LEASE_ALLOCATIONS : "slices to DP pods/cells/Valkey"
    BUDGET_LEDGERS ||--o{ BUDGET_ESCROWS : "holds batch/realtime"
    ORGANIZATIONS ||--o{ USAGE_SETTLEMENTS : "appends immutable spend"
    ORGANIZATIONS ||--o{ LEGAL_HOLD_MATTERS : "5D scoped WORM freeze"
    ORGANIZATIONS ||--o{ SUBJECT_PRIVACY_SALTS : "psu_* HMAC salt"
    ORGANIZATIONS ||--o{ AUDIT_CHAIN_HEADS : "O(1) JCS chain tip"
    AUDIT_CHAIN_HEADS ||--o{ AUDIT_EVENTS : "sequences"
    ORGANIZATIONS ||--o{ CONFIG_ENTITY_REVISIONS : "immutable secret-free diff"
    FLEET_SPOKES ||--o{ FLEET_DIRECTIVES : "pull/courier ack"
```

### 2.2 Evolution of Existing `39` RC9 Logical Entity Groups (`58` Physical Base Tables in `0001` .. `0007`)

All existing RC9 tables (`schema_migrations`, `organizations`, `projects`, `environments`, `org_encryption_keys`, `project_encryption_keys`, `vault_pending_shred_cleanups`, `vault_key_generations`, `vault_shred_requests`, `principals`, `member_enrollment_tokens`, `role_bindings`, `virtual_keys`, `secret_credentials`, `oauth_token_states`, `oauth_token_leases`, `oauth_authorization_sessions`, `extension_packages`, `extension_versions`, `extension_installations`, `org_extension_policies`, `extension_revocations`, `marketplace_feed_cursors`, `marketplace_index_entries`, `extension_revocation_actions`, `provider_adapters`, `provider_connections`, `connection_secret_bindings`, `logical_models`, `model_deployments`, `route_policies`, `route_targets`, `policies`, `idempotency_records`, `response_cache_entries`, `mcp_servers`, `mcp_tools`, `mcp_tool_grants`, `agent_endpoints`, `a2a_tasks`, `approval_requests`, `admin_change_requests`, `webhook_subscriptions`, `webhook_deliveries`, `webhook_event_outbox`, `budget_ledgers`, `budget_reservations`, `budget_reservation_ledgers`, `valkey_hold_checkpoints`, `usage_settlements`, `usage_rollups_hourly`, `request_traces_meta`, `debug_payload_blobs`, `audit_events`, `emergency_kill_switches`, `config_changelog`, `distributed_leases`, `cluster_nodes` `[SOURCE_VERIFIED]`) are preserved with targeted additive `Expand` evolutions:

1. **`organizations` & `projects`:** Add nullable `enterprise_id VARCHAR(40)` on `organizations`, nullable `org_unit_id VARCHAR(40)` on `projects`, `billing_timezone VARCHAR(64) NOT NULL DEFAULT 'UTC'` (`FEAT-039`), and `OFFBOARDING_SCOPED_HOLD_RETAINED` / `DELETING_FENCED` / `CRYPTO_SHREDDED_TOMBSTONED` states (`LC-10`).
2. **`extension_installations`:** Add `staged_by_principal_id VARCHAR(40) REFERENCES principals(id) ON DELETE SET NULL` (`resolving ARCH-OBS-01 Loop #10`) and `CANARY_ACTIVE` state (`LC-18`).
3. **`cluster_nodes`:** Add `state VARCHAR(32)` (`PREFLIGHT`, `READY_SERVING`, `DEGRADED`, `MAINTENANCE_DRAINING`, `STOPPED_TOMBSTONED`, `STALE_LOST`), `valkey_status VARCHAR(24)`, and `otlp_dropped_spans BIGINT`, replacing `DELETE FROM cluster_nodes` on shutdown with `STOPPED_TOMBSTONED` retention (`targeting FND-014`).
4. **`budget_ledgers`, `budget_reservations`, `usage_settlements` & `usage_rollups_hourly`:** Add `Uint128Pico` (`NUMERIC(38,0)` in PG / `SQLite STRICT TEXT(38)` in SQLite per `SPEC-RECON-01`) columns (`hard_limit_picos`, `settled_actual_picos`, `settled_estimated_picos`, `settled_unreconciled_picos`, `total_cost_picos`) + unsigned `INTEGER` `*_pico_rem` (`[0..999,999]`, paired with `floor(picos / 1,000,000)` `*_micros` via PG16 `div/mod`), `billing_period_ref_ms BIGINT NOT NULL` (`targeting FND-005`), `org_unit_id`, `principal_subject_token` (`psu_*`), `cost_center`, `causal_root_id`, and `is_leaf_execution BOOLEAN NOT NULL DEFAULT TRUE` (`INTEGER IN (0,1)` on `SQLite STRICT`; `BRULE-020`).
5. **In-Place `ALTER TABLE a2a_tasks` & `agent_endpoints` (`ADR-CAND-26A`, `DOM-13`):** Evolves `a2a_tasks` **in place** via `ALTER TABLE a2a_tasks` adding `context_id`, `causal_root_id`, `tree_escrow_id`, and `total_cost_picos` / `settled_cost_pico_rem`, migrating `state` to official Linux Foundation `A2A v1.0.0` canonical enums (`'TASK_STATE_SUBMITTED'` .. `'TASK_STATE_REJECTED'`), and adding `legacy_rc9_agent_card_backup_json` on `agent_endpoints` for lossless reversible rollback.

### 2.3 Net-New `SCEN-E` Logical Domain Tables (`v1.0.0` Target Schema — Reconciled to `129` Canonical Physical Tables in [`04-specifications/01-INTAKE`](../04-specifications/01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) `SPEC-RECON-05`)

| Logical Group & Canonical Domains (`02b-scope-lock`) | New Physical Table(s) | PK & Tenant Key (`FORCE RLS`) | Core Columns, Constraints & Cryptographic Bindings (`[DESIGN_PROPOSAL]`) |
|---|---|---|---|
| **1. Enterprise Hierarchy (`DOM-10`, `FEAT-066`)** | `enterprises`, `org_units` | `enterprises(id)` (hybrid); `org_units(org_id, id)` (`FORCE RLS`) | `org_units`: `parent_org_unit_id`, `materialized_path VARCHAR(512)` (`/<ou1>/<ou2>/`, max depth `<= 6`), `slug`, `display_name`, `version`. Enables `O(1)` ancestor ceiling lookup (`BRULE-029`). |
| **2. Login Locator & Sessions (`DOM-10`, `FEAT-060`)** | `principal_login_directory`, `admin_sessions` | `principal_login_directory(email_hmac, org_id_or_sys)` (`definer`-only); `admin_sessions(id)` | `email_hmac BYTEA` (`HMAC-SHA256(instance_directory_key, lower(email))`), `principal_id`, `org_id` (`NULL` for `SYSTEM`). `admin_sessions`: `session_token_sha256 BYTEA UNIQUE`, `principal_id`, `org_id`, `csrf_secret_sealed BYTEA`, `mfa_verified BOOLEAN`, `expires_at_ms`, `revoked_at_ms`. |
| **3. MFA, SAML, SCIM, WIF & Tokens (`DOM-10`, `FEAT-060..065`)** | `principal_mfa_factors`, `principal_webauthn_challenges`, `saml_identity_providers`, `idp_group_role_mappings`, `scim_directories`, `scim_tokens`, `wif_trust_policies`, `service_accounts`, `admin_api_tokens` | All `(org_id, id)` (`FORCE RLS`; `admin_api_tokens` & `principal_mfa_factors` hybrid nullable `org_id` for `OPERATOR`s) | `principal_mfa_factors`: `kind IN ('TOTP','WEBAUTHN','RECOVERY_CODES')`, Org-DEK sealed TOTP secret or COSE public key + sign counter. `saml_identity_providers`: pinned IdP X.509 cert fingerprints, `acs_url`, replay cache (`saml_assertion_jti_seen`). `scim_tokens`: `scim_tp_*` SHA-256 hash. `wif_trust_policies`: `issuer_url`, `jwks_cache_json`, `ast_claim_filter`, `max_ttl_ms <= 900000`. `admin_api_tokens`: `sak_tp_*` / `pat_tp_*` SHA-256 hash, `cidr_allowlist_json`, `expires_at_ms NOT NULL`. |
| **4. Vault KEK Registry & KMS (`DOM-09`, `FEAT-059`, `FND-001`)** | `vault_kek_registry`, `kms_provider_bindings` | `vault_kek_registry(kek_key_id)` (`OPERATOR` read, `definer` trigger); `kms_provider_bindings(org_id, id)` | `vault_kek_registry`: `provider_kind IN ('LOCAL_ENV','AWS_KMS','GCP_KMS','AZURE_KV','VAULT_TRANSIT','PKCS11')`, `state IN ('STAGED','ACTIVE_PRIMARY','DECRYPT_ONLY_REWRAPPING','RETIRED_SCRUBBED')`, `key_uri`, `version`, `retired_at_ms`. Enforces `trg_org_dek_kek_active` (`SPIKE-T03-01`). |
| **5. Privacy Salts, `5D` Holds, Tombstones & HPKE (`DOM-23` Privacy/HPKE/GDPR/PII/WORM/Sovereign Cells, `FEAT-134..137`)** | `subject_privacy_salts`, `legal_hold_matters`, `tombstone_witness_entries`, `hpke_debug_policies`, `hpke_debug_capsules` | All `(org_id, ...)` (`FORCE RLS`), except `tombstone_witness_entries` (`SYSTEM` + `definer` global non-resurrection mirror) | `subject_privacy_salts`: `(org_id, project_id, subject_locator_hmac) -> psu_id VARCHAR(40), wrapped_salt BYTEA` (Project-DEK sealed). `legal_hold_matters`: `matter_id`, `citation`, `custodian_psu_ids_json`, `project_ids_json`, `org_unit_ids_json`, `record_classes_json`, `window_from_ms`, `window_to_ms`, `review_due_at_ms`, `proposer_principal_id <> approver_principal_id`, `hold_public_key_hpke`, `state` (`LC-12`). `tombstone_witness_entries`: `witness_seq`, `tombstone_kind` (`8` types incl. `WITNESS_GENESIS_ANCHOR`, `WITNESS_KEY_ROTATED`, `WITNESS_KEY_EMERGENCY_RECOVERY`), `state IN ('PREPARED_PENDING_WITNESS','APPLIED_AND_SYNCED')`, `ed25519_sig_b64`, `new_key_pop_sig_b64` (`paired with independent WitnessTipAnchorPort per ADR-CAND-27`). `hpke_debug_capsules`: `kem_id`, `kdf_id`, `aead_id`, `encapped_key BYTEA`, `ciphertext BYTEA (<= 262144)`, `expires_at_ms <= created_at_ms + 259200000`. |
| **6. Tiered Rate Cards & PTUs (`DOM-02/03/06`, `FEAT-016..020`, `040`)** | `model_intelligence_packs`, `rate_card_versions`, `rate_card_tiers`, `catalog_price_quarantines`, `ptu_capacity_commitments` | Global (`org_id IS NULL`) or `(org_id, id)` (`FORCE RLS`) | `rate_card_versions`: immutable `precedence_layer IN (1,2,3,4)` (`BRULE-006`), `effective_from_ms`, `jcs_sha256`. `rate_card_tiers`: `unit_kind IN ('INPUT_TOKEN','OUTPUT_TOKEN','CACHE_READ_5M','CACHE_READ_1H','CACHE_WRITE','REASONING_TOKEN','AUDIO_IN_MS','AUDIO_OUT_MS','IMAGE_COUNT','IMAGE_MPX','VIDEO_MS','OCR_PAGE','TTS_UTF8_CHAR','SEARCH_GROUNDING_QUERY','RERANK_SEARCH','MCP_TOOL_CALL')`, `min_context_tokens`, `service_tier`, `rate_picos_per_unit`. `ptu_capacity_commitments`: reserved TPM/RPM, hourly amortized `picos`, spillover route target. |
| **7. Lease Allocations, Escrows, Seals & Invoice Variance (`DOM-06`, `FEAT-037..043`)** | `budget_lease_allocations`, `budget_escrows`, `rollup_watermarks`, `finops_period_seals`, `invoice_reconciliation_imports`, `invoice_variance_lines` | All `(org_id, ...)` (`FORCE RLS`) | `budget_lease_allocations`: `(org_id, ledger_id, holder_kind, holder_id, fencing_epoch)` (`holder_kind IN ('DP_POD','REGIONAL_CELL','VALKEY_LWM_POOL')`) `-> valkey_run_id, granted_picos, settled_from_slice_picos, quarantined_picos, state IN ('ACTIVE','LWM_DRAINING','SURRENDERED','EXPIRED_UNCERTAIN_QUARANTINED','SETTLED_UNRECONCILED_EXPOSURE')` (`ADR-CAND-22`). `budget_escrows`: `escrow_kind IN ('BATCH_ESCROW','SESSION_ESCROW','TREE_ESCROW')`. `finops_period_seals`: `state = 'PERIOD_SEALED_GATEWAY_METERED'`, `jcs_receipt_json`, `ed25519_sig`. `invoice_variance_lines`: external vendor `billed_picos` vs gateway `settled_actual_picos` (`Int128Pico` variance; never mutates `usage_settlements`). |
| **8. Opt-In Encrypted Threads (`DOM-22` Context/Memory/RAG/Vector, `FEAT-130`)** | `conversation_threads`, `conversation_items` | `(org_id, project_id, id)` (`FORCE RLS`) | `conversation_threads` + `conversation_items`: Project-DEK `AES-256-GCM` `encrypted_item_aead BYTEA` (`AAD = tanpopo:v1:proj:<org>:<proj>:conv_item:<id>`), `previous_response_id`, `reasoning_sig_cipher BYTEA`, mandatory `expires_at_ms` (`stateless default preserved per DEC-CAND-06=A`). |
| **9. Staged Files, Batches, Media & Realtime (`DOM-21` Async/Batch/Realtime/Media, `FEAT-125..129`)** | `tenant_staged_files`, `batch_jobs`, `batch_job_items`, `media_async_jobs`, `realtime_sessions` | `(org_id, project_id, id)` (`FORCE RLS`) | `tenant_staged_files`: `state` (`LC-07`), `dlp_verdict`, `staging_uri`, `64 KiB` streaming AEAD chunks + `chunk_manifest_sha256`, `wrapped_file_dek BYTEA` (`0` external bytes until `READY`, `ADR-CAND-25`). `batch_jobs`: `state` (`LC-06`), `escrow_id`, `input_file_id`, `incurred_actual_picos`, `incurred_unreconciled_picos`. `realtime_sessions`: `mode IN ('GOVERNED_BIDI_PROXY','DIRECT_EPHEMERAL_BROKER')`, `state` (`LC-08`), `connect_token_expires_at_ms` (explicitly distinct from `max_session_end_ms`), `escrow_id`. |
| **10. Dual-Stack MCP & Official LF `A2A v1.0.0` (`DOM-12/13`, `FEAT-075..087`)** | `mcp_sessions`, `mcp_shadow_twins`, `a2a_task_events`, `a2a_push_subscriptions` *(plus in-place `ALTER TABLE a2a_tasks` & `agent_endpoints`)* | `(org_id, project_id, id)` (`FORCE RLS`) | `mcp_sessions`: `protocol_version IN ('2025-03-26','2025-06-18','2026-07-28')`, pooled upstream session mapping. In-place `a2a_tasks`: `state IN ('TASK_STATE_SUBMITTED','TASK_STATE_WORKING','TASK_STATE_INPUT_REQUIRED','TASK_STATE_AUTH_REQUIRED','TASK_STATE_COMPLETED','TASK_STATE_CANCELED','TASK_STATE_FAILED','TASK_STATE_REJECTED')` (`LC-15`), `context_id`, `causal_root_id`, `hop_count <= 5`, `tree_escrow_id`; `agent_endpoints.legacy_rc9_agent_card_backup_json`. `a2a_push_subscriptions`: SSRF-guarded webhook URL + BlindBroker HMAC slot. |
| **11. Prompts & Budget-Capped Evals (`DOM-14/15`, `FEAT-088..094`)** | `prompt_templates`, `prompt_versions`, `prompt_aliases`, `system_preambles`, `eval_suites`, `eval_runs`, `eval_case_results` | `(org_id, project_id, id)` (`FORCE RLS`) | `prompt_versions`: append-only immutable (`trg_prompt_versions_immutable`), Project-DEK encrypted template body + `content_jcs_sha256`, `variables_schema_json`. `prompt_aliases`: `(org_id, project_id, template_id, env_slug) -> version_id` (`O(1)` atomic pointer swap `LC-16`). `eval_runs`: `max_suite_budget_picos`, `settled_picos`, `active_reserved_picos`, `state` (`LC-17`). |
| **12. Extension Sources & Declarative UI (`DOM-17/18`, `FEAT-104, 110`)** | `extension_sources`, `extension_ui_descriptors` | Instance / `(org_id, id)` | `extension_sources`: pinned Git commit SHA / OCI `@sha256` mirror config, `credential_id`. `extension_ui_descriptors`: framework-independent `tanpopo.ui.v1` JSON descriptor rendered via `Tanpopo Design System` (`TDS` `ADR-CAND-15`; `slot`, `form_schema`, `table_columns`, `i18n_bundle_json`; `0` executable JS / `0` iframes `DEC-CAND-17=A`). |
| **13. Multi-Channel Notifications (`DOM-19`, `FEAT-112..117`)** | `notifications_inbox`, `notification_preferences`, `notification_channels`, `notification_dedup_windows` *(paired with `webhook_event_outbox`)* | `(org_id, id)` (`FORCE RLS`; nullable `org_id` for `OPERATOR` alerts) | `notifications_inbox` + `webhook_event_outbox` + `notification_dedup_windows`: `(org_id_or_sys, correlation_key) -> occurrence_count, quiet_held_until_ms`. `CRITICAL` severity bypasses quiet hours (`BRULE-048`). |
| **14. Audit Heads, Seals, Revisions & Packs (`DOM-11`, `DOM-25` Revisions/GitOps/Terraform/Operator/Packs, `FEAT-070, 143..148`)** | `audit_chain_heads`, `audit_partition_seals`, `config_jcs_blobs`, `config_entity_revisions`, `config_workspace_revisions`, `solution_pack_installations` | `chain_key` / `(org_id, id)` (`FORCE RLS`) | `audit_chain_heads`: `(chain_key PRIMARY KEY, org_id, last_seq_no, last_entry_hash, updated_at_ms)` (`ARCH-010`). `audit_partition_seals`: detached partition terminal `seq_no`, `entry_hash`, `ed25519_signature`. `config_jcs_blobs` (content-addressed secret-free `JCS` blobs) + `config_entity_revisions` + `config_workspace_revisions` (`DEC-CAND-21`, `BRULE-053, 054`). |
| **15. Sovereign Cells, Resilience/Chaos & Fleet (`DOM-23` `FEAT-138`, `DOM-24` Resilience/Chaos/What-If `FEAT-139..142`, `DOM-26` Fleet & Release Lifecycle `FEAT-149..153`)** | `regional_cells`, `chaos_drill_runs`, `security_incidents`, `forensic_dossiers`, `fleet_spokes`, `fleet_promotions`, `fleet_directives`, `fleet_directive_acks`, `update_channels`, `security_advisories` | Instance (`OPERATOR`) or `(org_id, id)` (`FORCE RLS`) | `regional_cells`: `cell_id`, `jurisdiction`, `last_signed_epoch`, `partition_state` (`LC-21`). `fleet_spokes`: `spoke_id`, `ed25519_pubkey`, `last_inventory_seq`, `drift_digest` (`0` spoke KEKs/DEKs `BRULE-057`). `fleet_directives`: `monotonic_seq`, `hub_ed25519_sig`, `directive_kind` (`LC-22`). |

---

## 3. PostgreSQL 16 `FORCE RLS`, `5`-Role Separation & Hardened `SECURITY DEFINER` Architecture (`DEC-CAND-12`)

### 3.1 Empirical Verification from `SPIKE-T03-01` & `SPIKE-T03-02` (`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`)

Detailed execution logs in [`SPIKE-T03-01`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-01-PG16-FORCE-RLS-KEK-RETIREMENT.md) and [`SPIKE-T03-02`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-02-PG16-10000-ORG-RLS-SCALABILITY.md) against live PostgreSQL `16.15` (`Ubuntu 24.04`) established four hard architectural facts:

1. **Runtime Reproduction of `FND-001` (`ops_lifecycle.go:196`):** Seeding `org_fnd1_a` (`kek_v2`) and `org_fnd1_b`, `org_fnd1_c` (`kek_v1`) under `NOBYPASSRLS` + `FORCE ROW LEVEL SECURITY` caused RC9's `withOperatorReadTx` (`current_org_id=''`) + `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = $1` to return **`0`** (`[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`; `FND-001` remains open in RC9).
2. **Why Naive `NOBYPASSRLS` `SECURITY DEFINER` Fails:** Executing `SET LOCAL row_security = off` inside a `SECURITY DEFINER` function owned by a `NOBYPASSRLS` migration owner failed immediately (`SQLSTATE 42501`), because PostgreSQL `FORCE ROW LEVEL SECURITY` requires `BYPASSRLS` on the function owner.
3. **Hardened `SCHEMA tanpopo` + `3`-Login-Role + `tanpopo_definer` Pattern (`7 / 7` Adversarial Escalations Blocked):** Provisioning dedicated `SCHEMA tanpopo`, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`, `REVOKE TEMP ON DATABASE`, `0`-member `tanpopo_definer` (`NOLOGIN BYPASSRLS`, `SET search_path = pg_catalog, pg_temp`, `STRICT`, `OPERATOR(pg_catalog.=)`), and `3` least-privilege `NOBYPASSRLS NOINHERIT` login roles (`tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app`) returned exact count **`2`**, exposed **`0`** raw rows, blocked concurrent `DECRYPT_ONLY_REWRAPPING` inserts (`SQLSTATE 23514`), and rejected all **`7 / 7` adversarial negative cases** (`SET ROLE`, caller GUC spoof, DP role call, mixed tenant TX, `pg_temp` hijack, `public` DDL, `NULL`/SQLi inputs -> `SQLSTATE 42501`).
4. **Verified `10,000`-Organization Scale & `FND-007` Fix (`SPIKE-T03-02`):** Across `10,000` seeded organizations on local PG 16.15:
   - Email login lookup improved from **`2,406,164 us` (`2.41 s` measured)** to **`719 us` (`0.72 ms` — `3,346x` speedup; `Index Scan 0.023 ms, shared hit=4`)** via `principal_login_directory`.
   - `ConfigSnapshot` refresh measured **`2,456 us` (`2.46 ms`)** via `config_changelog` delta (`3` mutated orgs) vs **`1,003.28 ms` measured at `1,000` orgs** (`~10.03 s` `[HYPOTHESIS — linear extrapolation at 10,000 orgs]`).
   - Pending outbox claim completed in **`1,578 us` (`1.58 ms`; `Index Only Scan` on `idx_outbox_org_pending`, `Heap Fetches: 0`)**, and decoupling `SYSTEM` `OPERATOR` principals (`org_id IS NULL`) eliminated the `FND-007` `org_1` FK deadlock (`SQLSTATE 23503`).

### 3.2 Five-Role PostgreSQL Privilege Separation (`ADR-CAND-12` `PROPOSED`)

| PostgreSQL Role | Attributes | Connection Scope | Permitted Capabilities & Hard Boundaries |
|---|---|---|---|
| **`tanpopo_migrator`** | `LOGIN` *(DDL runner only; `rds_superuser` / PG admin during `migrate up`)* | `tanpopo migrate up` CLI / init job only (`disconnected before /readyz`) | Creates `SCHEMA tanpopo`, revokes `TEMP` on DB & `CREATE` on `public`, owns tables/partitions, provisions `tanpopo_definer` functions; **never** used by serving pods. |
| **`tanpopo_definer`** | **`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS` (`0` members)** | **Cannot log in (`NOLOGIN`)**; `0` roles granted membership (`SET ROLE` impossible) | Owns **only** the `16` audited `SECURITY DEFINER` functions in `SCHEMA tanpopo` (`SET search_path = pg_catalog, pg_temp`, `PARALLEL RESTRICTED`, `OPERATOR(pg_catalog.=)`), and is the **sole** role holding `INSERT, UPDATE` on `tombstone_witness_entries` (`0` roles hold `DELETE`). Returns **only** `BIGINT` counts/sequences, booleans, global kill-switch IDs, or `org_id` locators — **never** secrets, password hashes, prompts, or PII. |
| **`tanpopo_dp_app`** | `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS` | Data-Plane gateway pods (`CheckNonPrivilegedRole` enforced at boot) | Bound strictly to `FORCE RLS`; granted `EXECUTE` **only** on `#3, #4, #7, #9, #12` (`0` access to operator counters, login directory, or witness stagers). |
| **`tanpopo_cp_tenant_app`** | `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS` | Control-Plane tenant handlers, `/login`, & background tenant workers | Bound strictly to `FORCE RLS` (`TENANT`-only `principals` policy; `0` direct table privileges (`NONE`) on `tombstone_witness_entries` — blocking cross-tenant witness enumeration); granted `EXECUTE` **only** on `#2, #3, #4, #7, #8, #9, #10, #11, #12, #13, #14, #16` (**cannot** execute operator counters, internal `ed25519_*`/`db_unix_now_ms` helpers, or system witness stager even if `app.*` GUCs are spoofed!). |
| **`tanpopo_cp_ops_app`** | `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS` | Dedicated small pool (`max_conns = 8`) for MFA-verified `SYSTEM` `OPERATOR` / `SECURITY_REVIEWER` ops | Still `NOBYPASSRLS` (`cannot SELECT raw tenant rows`; `SELECT`-only on `tombstone_witness_entries`); holds `EXECUTE` on `#1, #2, #3, #4, #5, #6, #7, #8, #9, #10, #15, #16` + `SYSTEM`-scope tables (`requiring Argon2id + mandatory MFA & <= 15m step-up MFA for destructive/KEK/witness ops`). |

### 3.3 Elimination of All `18` Primary `ARCH-OBS-01` + `6` Secondary `O(N_orgs)` Loops

| Loop Group | RC9 `O(N_orgs)` Call Sites (`[SOURCE_VERIFIED]`) | Target `v1.0.0` Mechanism (`ADR-CAND-12` `PROPOSED`) | Complexity Change |
|---|---|---|---|
| **Hot Admin Auth & Login (`Loops #1..#4` + Sec `#24a`)** | `iam/auth/local.go:1393` (`loadBindings` on every Admin req), `local.go:819` (`LoginForOrg`), `enrollment.go:308`, `local.go:556`, `admin/http/auth.go:203` | Decouple `SYSTEM` `OPERATOR`s (`principals.org_id IS NULL`, `role_bindings.org_id IS NULL`) + `tanpopo_lookup_login_candidates(email_hmac BYTEA)` over `principal_login_directory` + `tanpopo_lookup_enrollment_org(token_hash)`. | `O(N_orgs)` -> **`O(1)`** (`0.72 ms` at `10^4` orgs) |
| **Cluster Snapshot Refresh (`Loop #5`, `ARCH-006`)** | `config/snapshot/manager.go:878` (`2 + 7 * N_orgs` queries per pod on every `config_epoch` bump) | `SELECT DISTINCT org_id, entity_kind, entity_id, mutation_type FROM config_changelog WHERE config_epoch > $1` + targeted `SetOrgRLSTx` reload of **only mutated `(org_id, entity)` tuples** into persistent copy-on-write snapshot map (`CheckServingReady()` preserved). | `O(7 * N_orgs)` -> **`O(k_mutated)`** (`2.46 ms` for `3` orgs) |
| **Kill-Switch & Extension Quarantine (`Loops #6..#10`, `#12`, `FND-008`)** | `killswitch/registry.go:373,1046,1214`, `installer/lifecycle.go:2807,3069` *(+ `:2864,2897,2938,3180,3235`)*, `admin/http/extensions.go:1399` | Persist `staged_by_principal_id` on `extension_installations`; `tanpopo_list_active_global_killswitches()` + `tanpopo_count_extension_dependents(package_id, installation_id)` return active global fences and exact bound-org counts/IDs without scanning idle tenants. | `O(N_orgs)` -> **`O(1)` / `O(k_bound)`** |
| **Webhook & Notification Outbox (`Loop #11`, `ARCH-016`, `FND-009`)** | `cmd/tanpopo/serve.go:1054` (duplicate outbox insert) & `:1104` (sequential org outbox poll) | Single transactional outbox insert + `tanpopo_claim_pending_outbox_orgs(limit_rows)` returning distinct `(org_id)`s with `dispatched_at_ms IS NULL` via `idx_outbox_org_pending`, followed by per-claimed-org `SetOrgRLSTx` `FOR UPDATE SKIP LOCKED` dispatch. | `O(N_orgs)` -> **`O(k_pending)`** (`1.58 ms`, `Heap Fetches: 0`) |
| **Ops, Tenancy Delete & Vault KEK (`Loops #13..#15`, Sec `#19`, `#24b`)** | `admin/http/ops.go:1469`, `tenancy.go:1444`, `vault/store.go:1182`, `catalog/repository.go:867,1839`, `ops/backup/archive_restore.go:321,376` | `tanpopo_count_kek_dependents(kek_id)` (`SPIKE-T03-01`); role-bound `tanpopo.organizations` cursor (`FOR ALL TO tanpopo_cp_ops_app USING (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')`, `0` spoofable `is_instance_operator` GUC) for staged rewrap; `tanpopo_count_adapter_or_model_dependents(entity_kind, entity_id)`; `SYSTEM` operator `org_id IS NULL` eliminates cross-org principal FK blocks on org deletion (`FND-007`). | `O(N_orgs)` -> **`O(1)`** count / **`O(k_refs)`** |
| **Reapers, Valkey Checkpoints, Rollups & Audit (`Loops #16..#18`, Sec `#20..#23`)** | `iam/vkey/service.go:1134`, `finops/rollup/aggregator.go:172`, `audit/{verifier.go:258,blastradius.go:242}`, `ledger/reaper.go:151`, `ttl/cleaner.go:191`, `budget_hold_lua.go:439`, `mcp/approval/workflow.go:323` | `tanpopo_list_expired_rotation_orgs(now_ms, limit_orgs)` over partial expiry indexes (`vkeys`, `reservations`, `approvals`, `ttl`); `rollup_watermarks` dirty-org set (`ARCH-003`); `audit_chain_heads` + `audit_partition_seals` (`ARCH-010`). | `O(N_orgs)` -> **`O(k_due_or_active)`** |

### 3.4 Complete PostgreSQL Index Remediation Pack (`1` `FND-001` + `7` `ARCH-OBS-01` + `12` SQLite-Parity = `20` PG Indexes, `ARCH-011`)

```sql
-- =============================================================================
-- Part A: 1 New FND-001 KEK Dependent Lookup Index
-- =============================================================================
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_encryption_keys_kek_id
    ON org_encryption_keys (kek_key_id);

-- =============================================================================
-- Part B: All 7 ARCH-OBS-01 Missing PostgreSQL Composite & Partial Indexes
-- =============================================================================
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_provider_connections_org_adapter
    ON provider_connections (org_id, adapter_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_ext_policies_pkg_pinned
    ON org_extension_policies (package_id, org_id, pinned_installation_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_killswitches_org_active_time
    ON emergency_kill_switches (org_id, active, triggered_at_ms DESC)
    INCLUDE (triggered_by_principal_id, cleared_by_principal_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_role_bindings_org_scope_role
    ON role_bindings (org_id, scope_type, scope_id, role_name);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_outbox_org_pending
    ON webhook_event_outbox (org_id, created_at_ms, id) WHERE dispatched_at_ms IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_admin_change_requests_principals
    ON admin_change_requests (initiator_principal_id, approver_principal_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_audit_chain_target_time
    ON audit_events (chain_key, target_type, target_id, created_at_ms DESC);

-- =============================================================================
-- Part C: All 12 Missing SQLite-Parity PostgreSQL Indexes
-- =============================================================================
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_extension_installations_state       ON extension_installations (state);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_extension_policies_org_enabled  ON org_extension_policies (org_id, enabled);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_provider_connections_org_state      ON provider_connections (org_id, state);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_connection_secret_bindings_cred     ON connection_secret_bindings (org_id, credential_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_model_deployments_org_conn          ON model_deployments (org_id, connection_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_model_deployments_org_model         ON model_deployments (org_id, logical_model_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_idempotency_records_expires         ON idempotency_records (expires_at_ms);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_policies_scope                      ON policies (org_id, scope_type, scope_id, policy_type, enabled);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_route_targets_order                 ON route_targets (org_id, route_id, priority_order, deployment_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_response_cache_entries_expires      ON response_cache_entries (org_id, project_id, expires_at_ms);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_endpoints_org_project         ON agent_endpoints (org_id, project_id, status, agent_slug);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_a2a_tasks_org_project_state         ON a2a_tasks (org_id, project_id, state, created_at_ms);
```

### 3.5 `O(1)` `audit_chain_heads` & `audit_partition_seals` (`ARCH-010`, `FEAT-051`, `FEAT-070`)

In RC9 (`[SOURCE_VERIFIED]`), `internal/security/audit/logger.go:237` holds `pg_advisory_xact_lock` while executing `SELECT seq_no, entry_hash FROM audit_events WHERE chain_key = $1 ORDER BY seq_no DESC LIMIT 1` across **every monthly partition** (`O(M_partitions)`), and `verifier.go` hardcodes `expectedSeq := 1` (causing `ALT-AUDIT-TAMPER` once aged monthly partitions are dropped). In `v1.0.0`:
- **`audit_chain_heads(chain_key PRIMARY KEY, org_id, last_seq_no BIGINT, last_entry_hash CHAR(64), updated_at_ms BIGINT)`:** Appending an event executes a single atomic `INSERT ... ON CONFLICT (chain_key) DO UPDATE SET last_seq_no = audit_chain_heads.last_seq_no + 1 ... RETURNING` row lock in **`O(1)`** (`0` partition scans), computing `entry_hash = SHA256(chain_key || ":" || seq_no || ":" || prev_hash || ":" || JCS(envelope))`.
- **`audit_partition_seals(partition_name, chain_key, first_seq_no, terminal_seq_no, prev_partition_terminal_hash, terminal_entry_hash, event_count, sealed_at_ms, ed25519_seal_sig)`:** Before `PartitionManager` detaches or drops any expired partition (after verifying `0` active `LC-12` `legal_hold_matters` cover that `[from_ms, to_ms)` window), it verifies the partition's internal chain and commits a signed `audit_partition_seals` anchor. `VerifyAuditChain` then validates active partitions seamlessly starting from `(terminal_seq_no + 1, terminal_entry_hash)` (`NFR-007`, `NFR-009`).

---

## 4. Transaction Boundaries, Canonical Lock Ordering & `If-Match` Concurrency

1. **Canonical Deadlock-Free Lock Hierarchy (`resolving FND-008`):** Any transaction touching multiple rows or chains acquires locks strictly in ascending order: **(1) `vault_kek_registry(kek_key_id)` -> (2) `extension_installations(id)` -> (3) `organizations(id)` (sorted lexicographically) -> (4) `projects(org_id, id)` -> (5) `budget_ledgers(org_id, id)` (sorted from `ENTERPRISE` down to `VIRTUAL_KEY`, then `id`) -> (6) `audit_chain_heads(chain_key)` (`'SYSTEM'` before `'org_*'`).**
2. **Mandatory Single-TX Atomic Control-Plane Mutations:** Every Control-Plane write commits **(a) domain state + `version = version + 1`, (b) secret-free `config_jcs_blobs` + `config_entity_revisions` / `config_workspace_revisions` snapshot (`LC-20`), (c) `config_changelog` epoch bump (`ARCH-006`), (d) `audit_chain_heads` + `audit_events` JCS link, and (e) deduplicated `webhook_event_outbox` / `notifications_inbox` row** inside **one ACID transaction**, followed immediately post-commit by Valkey `publishChange` (`FND-008`, `FND-009`).
3. **Universal `ETag` / `If-Match` Optimistic Concurrency:** All mutable Control-Plane resources emit `ETag: "v<version>"` and require matching `If-Match` on `PUT`/`PATCH`/rollback/Four-Eyes execution (`UPDATE ... WHERE org_id = $1 AND id = $2 AND version = $3`). Concurrent edits return deterministic `HTTP 412` / `409` and transition stale Four-Eyes requests to `EXPIRED_STALE_DIFF` (`LC-11`).

---

## 5. Complete Persistence Mapping of All `22` Resource Lifecycles (`LC-01` .. `LC-22`)

| Lifecycle ID | Primary Owning Table(s) | Persisted State Set (`CHECK` Enforced) | Concurrency / Fencing Guard | Terminal Non-Resurrection & Side-Effect Contract |
|---|---|---|---|---|
| **`LC-01` Provider Connection** | `provider_connections` | `DRAFT, UNVERIFIED, ACTIVE, DEGRADED, DRAINING, DISABLED, RETIRED, DELETED` | `version` (`If-Match`) + active `route_targets` FK/count check (`409`) | `DRAINING` evicts new routes while active streams finish; `DELETED` shreds unshared `secret_credentials` slots while preserving `usage_settlements`. |
| **`LC-02` Model & Deployment** | `logical_models`, `model_deployments` | `DISCOVERED, ACTIVE, DEPRECATED, DRAINING, DISABLED, RETIRED, DELETED` | `version` (`If-Match`) + `tanpopo_count_adapter_or_model_dependents` | Remediates `PG-004` (`FND-017`); immutable `logical_model_slug` & frozen `rate_card_version_id` preserved on historical settlements. |
| **`LC-03` Routing Policy** | `route_policies`, `route_targets` | `DRAFT, SIMULATED, CANARY_ACTIVE, ACTIVE, DISABLED, SUPERSEDED, DELETED` | `version` (`If-Match`) + `config_entity_revisions` forward pointer | Emits `config_changelog` delta (`ARCH-006`); rollback writes a new forward revision (`LC-20`). |
| **`LC-04` VKey, PAT & SAK** | `virtual_keys`, `admin_api_tokens`, `tombstone_witness_entries` | `ISSUED_ACTIVE, ROTATING_GRACE, SUSPENDED, EXPIRED, REVOKED` | `version` + read-time `expires_at_ms <= now_ms` projection (`PG-002`) | **`REVOKED` writes `tombstone_witness_entries` (`VIRTUAL_KEY`/`ADMIN_TOKEN`)** + Valkey broadcast (`< 5s` `[HYPOTHESIS]`); **never** un-revokable (`BRULE-053`). |
| **`LC-05` Budget, Escrow, Seal & Invoice** | `budget_reservations`, `budget_escrows`, `usage_settlements`, `finops_period_seals`, `invoice_variance_lines` | `RESERVATION_HELD, ESCROW_ACTIVE, RELEASED_ABORTED, SETTLED_ACTUAL, SETTLED_ESTIMATED, SETTLED_UNRECONCILED, PERIOD_SEALED_GATEWAY_METERED, INVOICE_RECONCILED, INVOICE_VARIANCE_FLAGGED` | `UNIQUE(org_id, request_id)` at-most-once settlement + `trg_usage_settlements_immutable` | `RELEASED_ABORTED` restricted strictly to `0`-byte pre-dispatch or verified zero-execution (`BRULE-018`); `FEAT-042` gateway seals stay strictly separate from `FEAT-043` vendor invoice variance. |
| **`LC-06` Async Batch Job** | `batch_jobs`, `batch_job_items`, `budget_escrows` | `VALIDATING, QUEUED, IN_PROGRESS, CANCELLING, FINALIZING, COMPLETED, FAILED, CANCELLED, EXPIRED` | Idempotent per-item settlement state + durable `BATCH_ESCROW` | Settles all incurred billable items (including failed/cancelled/continued items; `BRULE-018`) before releasing unexecuted escrow balance. |
| **`LC-07` Tenant Uploaded File** | `tenant_staged_files` + `StagingStore` | `UPLOADING_STAGED, DLP_SCANNING, READY, QUARANTINED_DLP, EXPIRING, SHREDDED_DELETED` | Per-file `wrapped_file_dek` (`64 KiB` AEAD chunks) + `dlp_verdict = 'CLEAN'` egress gate | `QUARANTINED_DLP` zeroes staged chunks with **`0` external provider bytes sent** (`BRULE-026`, `ADR-CAND-25`). |
| **`LC-08` Realtime & Async Media** | `realtime_sessions`, `media_async_jobs`, `budget_escrows` | `CONNECT_TOKEN_ISSUED, CONNECT_TOKEN_EXPIRED_UNREDEEMED, ACTIVE_STREAMING_OR_RENDERING, CLOSING_SETTLING, COMPLETED, TERMINATED_POLICY, FAILED, ASSET_TTL_EXPIRED` | Separate `connect_token_expires_at_ms` vs `max_session_end_ms` + `SESSION_ESCROW` | Capability-gates `DIRECT_EPHEMERAL_BROKER` (`BRULE-008`); settles incurred mid-render/session usage (`BRULE-018`). |
| **`LC-09` Vault KEK & DEK** | `vault_kek_registry`, `org_encryption_keys`, `project_encryption_keys` | `STAGED, ACTIVE_PRIMARY, DECRYPT_ONLY_REWRAPPING, RETIRED_SCRUBBED, CRYPTO_SHREDDED` | `tanpopo_count_kek_dependents(kek_id) == 0` + `trg_org_dek_kek_active` + `vault_key_generations` | `RETIRED_SCRUBBED` broadcasts cluster `KEY_RETIRE` RAM zeroization (`FND-001`); `CRYPTO_SHREDDED` writes irreversible tombstone. |
| **`LC-10` Org, OrgUnit & Subject Privacy** | `organizations`, `org_units`, `subject_privacy_salts`, `tombstone_witness_entries` | `PROVISIONING, ACTIVE, SUSPENDED, OFFBOARDING_SCOPED_HOLD_RETAINED, DELETING_FENCED, CRYPTO_SHREDDED_TOMBSTONED` | Scoped `legal_hold_matters` dependency check (`BRULE-033`) + Out-of-Band Tombstone Witness (`ADR-CAND-27`) | `SUSPENDED` always available regardless of holds; `DELETING_FENCED` drops sessions/VKeys immediately (`FND-007`); tombstones block any restore/rollback resurrection (`BRULE-055`). |
| **`LC-11` Four-Eyes Request** | `admin_change_requests` | `PENDING_APPROVAL, APPROVED_EXECUTING, EXECUTED, REJECTED, CANCELLED_BY_PROPOSER, EXPIRED_STALE_DIFF` | `CHECK (approver_principal_id <> proposer_principal_id)` + `mutation_jcs_sha256` + target `ETag` | Target `version` drift transitions request to `EXPIRED_STALE_DIFF` (`409`). |
| **`LC-12` Scoped `WORM` Legal Hold** | `legal_hold_matters` + `WORMArchivePort` | `PROPOSED_SCOPED, DUAL_CUSTODY_ACTIVE, PERIODIC_REVIEW_DUE, RELEASE_PENDING_SECOND_APPROVER, RELEASED_RETENTION_RESUMED, EXPIRED_PURGED` | Dual-custody placement & release (`BRULE-031`) + `5` mandatory scope dimensions (`ADR-CAND-24`) | Freezes **only** covered `(custodians, projects, record_classes, [from, to])` records without blocking unrelated subject/project erasures (`BRULE-033`). |
| **`LC-13` Failure Debug Capsule** | `hpke_debug_policies`, `hpke_debug_capsules` | `POLICY_ARMED, SEALED_STORED, EXPORTED_AUDITED, TTL_EXPIRED_PURGED, SHREDDED` | `octet_length <= 262144` + `expires_at_ms <= created_at_ms + 259200000` | Sealed in RAM to offline `HPKE` public key post-`BlindBroker` scrub; `ttl.Cleaner` purges deterministically. |
| **`LC-14` MCP Server & Pin** | `mcp_servers`, `mcp_tools`, `approval_requests` | `REGISTERED_UNPROBED, ACTIVE_PINNED, DRIFT_DETECTED_SHADOW, DRIFT_QUARANTINED, DRAINING, DISABLED, RETIRED, DELETED` | `approved_schema_sha256` vs `observed_schema_sha256` + `params_jcs_sha256` | Schema rug-pull auto-transitions to `DRIFT_DETECTED_SHADOW` / `DRIFT_QUARANTINED` (`BRULE-038`). |
| **`LC-15` LF A2A Task** | `agent_endpoints`, `a2a_tasks` | `TASK_STATE_SUBMITTED, TASK_STATE_WORKING, TASK_STATE_INPUT_REQUIRED, TASK_STATE_AUTH_REQUIRED, TASK_STATE_COMPLETED, TASK_STATE_CANCELED, TASK_STATE_FAILED, TASK_STATE_REJECTED` | `hop_count BETWEEN 1 AND 5` + `call_chain_ids_json` cycle check + `tree_escrow_id` | Swarm abort (`FEAT-087`) cancels descendant tasks and settles all incurred leaf spend (`BRULE-018, 020`). |
| **`LC-16` Prompt & Alias** | `prompt_templates`, `prompt_versions`, `prompt_aliases` | `DRAFT, PUBLISHED_IMMUTABLE, ALIAS_BOUND_CANARY, ALIAS_BOUND_ACTIVE, DEPRECATED, ARCHIVED` | `trg_prompt_versions_immutable` + `If-Match` on `prompt_aliases` | Alias rollback swaps `version_id` in `O(1)` without mutating published prompt blobs (`BRULE-041`). |
| **`LC-17` Evaluation Run** | `eval_suites`, `eval_runs`, `eval_case_results` | `QUEUED, RUNNING_BUDGET_CAPPED, PASSED, FAILED_THRESHOLD, HALTED_BUDGET_CAP, ABORTED` | Atomic `settled_picos + active_reserved_picos + next_hold_picos <= max_suite_budget_picos` | Halts unstarted cases cleanly on budget cap while settling in-flight evaluations (`BRULE-018`). |
| **`LC-18` Extension Installation** | `extension_installations`, `org_extension_policies` | `DISCOVERED, STAGED_PENDING_CONSENT, CANARY_ACTIVE, ENABLED_ACTIVE, INSTALLED_DISABLED, QUARANTINED, UNINSTALLED` | `Delta-P` capability diff + `0` active connection/route refs on `UNINSTALLED` | Clearing kill-switch leaves installation `QUARANTINED` (`DEF-082`); `INSTALLED_DISABLED` provides non-incident disable (`DEF-044`). |
| **`LC-19` Notification Outbox** | `webhook_event_outbox`, `webhook_deliveries`, `notifications_inbox` | `ENQUEUED_TX, DEDUPLICATED_OR_QUIET_HELD, DISPATCHING, DELIVERED_ACKED, RETRY_BACKOFF, DEAD_LETTERED, REPLAYED` | `UNIQUE(org_id, subscription_id, event_id)` + correlation dedup window | `CRITICAL` bypasses quiet hours; `DEAD_LETTERED` retains redacted payload for 1-click/CLI replay (`BRULE-048`). |
| **`LC-20` Config Revision & Pack** | `config_jcs_blobs`, `config_entity_revisions`, `config_workspace_revisions`, `solution_pack_installations` | `PLANNED_DIFFED, SIMULATED_WHAT_IF, APPROVAL_PENDING, APPLIED_COMMITTED, SUPERSEDED, ROLLED_BACK_FORWARD_REV` | Immutability triggers + `tombstone_witness_entries` non-resurrection filter | Rollback appends a new forward revision; missing shredded secret slots bind as `REQUIRES_REBIND` (`BRULE-053, 054`). |
| **`LC-21` Cluster Node & Regional Cell** | `cluster_nodes`, `regional_cells` | `PREFLIGHT, READY_SERVING, DEGRADED, WAN_PARTITIONED_AUTONOMOUS, RECONCILING, MAINTENANCE_DRAINING, STOPPED_TOMBSTONED, STALE_LOST` | Monotonic `config_epoch` + signed regional snapshot + regional budget lease | Retains `STOPPED_TOMBSTONED` (`FND-014`); cells serve autonomously up to `>= 4h` `[HYPOTHESIS]` during WAN partition (`NFR-008`). |
| **`LC-22` Fleet Spoke & Dossier** | `fleet_spokes`, `fleet_directives`, `forensic_dossiers` | `ENROLLED_HEALTHY, DRIFT_DETECTED, DELAYED_HEARTBEAT, OFFLINE_AIRGAPPED, DIRECTIVE_PENDING_ACK, DIRECTIVE_ACKED, IDENTITY_REVOKED` *(+ `DOSSIER_SEALED`)* | Monotonic `directive_seq` replay watermark + Hub `Ed25519` signature (`ADR-CAND-26B`) | `IDENTITY_REVOKED` fences spoke Hub token without touching spoke Vault `KEK`/`DEK`s (`BRULE-057`). |

---

## 6. Automated `SQLite <-> PG16` Parity Gate (`FND-011`, `ARCH-012`), `N-1` Rolling Skew & `RC9 -> v1.0.0` Migration

### 6.1 Automated Schema Catalog & AST Parity CI Gate (`scripts/ci/check.go --db-parity`, `FND-011`)

To prevent any recurrence of `DEF-086` (`FND-011`), `scripts/ci/check.go --db-parity` executes on every pull request:
1. Applies `db/migrations/sqlite/*.sql` to an ephemeral in-memory SQLite database and `db/migrations/postgres/*.sql` to an ephemeral PostgreSQL 16 test database (`or AST-parsed catalog projection when running unit-only local checks`).
2. Compares the normalized schema catalogs across **every table**: `(a) exact table set equality, (b) column name, nullability, default semantics, and maximum character width parity (blocking VARCHAR(N) < SQLite expected max length), (c) PRIMARY KEY, UNIQUE, FOREIGN KEY ON DELETE action, and CHECK enum-set parity, (d) logical secondary/partial index parity, and (e) mandatory ENABLE + FORCE ROW LEVEL SECURITY + tenant_isolation policy presence on 100% of tenant-scoped PostgreSQL tables`.

### 6.2 `N-1` Expand-and-Contract Rolling Upgrade Contract (`ARCH-012`, `NFR-010`)

Across any rolling upgrade where `v(N-1)` and `v(N)` pods serve traffic concurrently against the same PostgreSQL 16 cluster:

```mermaid
sequenceDiagram
    participant Mig as "tanpopo db migrate (tanpopo_migrator)"
    participant PG as "PostgreSQL 16+ Cluster"
    participant OldPod as "Running v(N-1) DP/CP Pods"
    participant NewPod as "Rolling v(N) DP/CP Pods"

    Note over Mig,PG: Phase 1 - EXPAND (Online, Non-Blocking, lock_timeout = 2s)
    Mig->>PG: ADD nullable/DEFAULT columns, new tables, triggers & SECURITY DEFINER functions
    Mig->>PG: CREATE INDEX CONCURRENTLY IF NOT EXISTS (outside transaction block)
    OldPod->>PG: Continues reading/writing v(N-1) columns cleanly (0 errors)
    Note over OldPod,NewPod: Phase 2 - DUAL-WRITE & ROLLING DRAIN (FEAT-036 preStop + drain)
    NewPod->>PG: Dual-writes v(N-1) micros + v(N) Uint128Pico; backfills lazy/batched rows
    OldPod-->>OldPod: SIGTERM -> /readyz=503 (5s preStop) -> drains active streams -> STOPPED_TOMBSTONED
    Note over Mig,PG: Phase 3 - CONTRACT (Deferred to Subsequent Major/Minor Release N+1)
    Mig->>PG: Validate NOT VALID constraints; drop superseded legacy structures only in N+1
```

- **Hard DDL Guardrails:** Every PostgreSQL migration sets `SET lock_timeout = '2s'`; `CREATE INDEX CONCURRENTLY` runs outside explicit `BEGIN...COMMIT` blocks (`flagged via -- tanpopo:no-tx` header); `ADD CONSTRAINT ... FOREIGN KEY / CHECK ... NOT VALID` precedes `VALIDATE CONSTRAINT`; and **zero** column drops, column renames, or type-narrowing casts are permitted within minor/patch releases.

### 6.3 Reversible `RC9` (`ac9ae87a`) -> `v1.0.0` Data & Engine Migration Plan

| RC9 Artifact / Defect State | Deterministic Forward Migration (`Expand` + Backfill) | Reversibility & Verification Invariant |
|---|---|---|
| **Bootstrap `SYSTEM` Operator Bound to `org_1` (`FND-007`)** | Migration locates `principals` holding `role_bindings.scope_type = 'INSTANCE' AND role_name = 'OPERATOR'`; if `principals.org_id IS NOT NULL` and the principal holds zero tenant-only bindings, sets `principals.org_id = NULL` (or splits a dedicated `prc_sys_*` operator principal and re-points `INSTANCE` bindings) and populates `principal_login_directory`. | Eliminates `23503` FK deadlock when deleting `org_1` (`verified in SPIKE-T03-02`); reversible via recorded `migration_principal_lineage` audit map. |
| **`org_encryption_keys` & `TANPOPO_MASTER_KEY_PREVIOUS` (`FND-001`)** | Seeds `vault_kek_registry` from distinct `org_encryption_keys.kek_key_id` values (`ACTIVE_PRIMARY` for active KEK, `DECRYPT_ONLY_REWRAPPING` for `<id>=<key>` previous KEKs) and attaches `trg_org_dek_kek_active` + `tanpopo_count_kek_dependents`. | Additive metadata table; `0` re-encryption of existing DEK ciphertexts required during DDL upgrade. |
| **`*_micros` -> `Uint128Pico` Monetary Precision (`ADR-CAND-08`, `SPEC-RECON-01..03`)** | Adds `*_picos` (`NUMERIC(38,0)` in PG / zero-padded `SQLite STRICT TEXT` `length=38` in SQLite) initialized via `micros_col * 1000000` ($1\text{ micro-USD} = 10^6\text{ pico-USD}$) and unsigned `*_pico_rem = 0` (`[0..999,999]`), and backfills `usage_settlements.billing_period_ref_ms` from matching `budget_ledgers` `[period_start_ms, period_end_ms)` (`FND-005`). | Dual-maintains projected `*_micros` (`div(picos, 1000000::numeric)::bigint` floor / `CeilMicros` on holds) + `*_pico_rem` (`mod(picos, 1000000::numeric)::integer`) alongside `*_picos` so `v(N-1)` readers and OpenAPI `*_micros` + `*_pico_str` fields remain `100%` intact. |
| **Pre-Standard `a2a_tasks` -> Official LF `A2A v1.0.0` (`ADR-CAND-26A`)** | Executes **in-place `ALTER TABLE a2a_tasks`** migrating `state` values (`'SUBMITTED' -> 'TASK_STATE_SUBMITTED'` .. `'CANCELED' -> 'TASK_STATE_CANCELED'`, adding `'TASK_STATE_AUTH_REQUIRED'` and `'TASK_STATE_REJECTED'`) and adds `agent_endpoints.legacy_rc9_agent_card_backup_json` preserving pre-cutover RC9 agent card JSON verbatim. | `100%` reversible `DOWN` migration restores RC9 state strings and `legacy_rc9_agent_card_backup_json` with `0` historical task or settlement records lost. |
| **Standalone `SQLite` -> `PostgreSQL 16` Upgrade (`tanpopo db migrate-engine`)** | Extends `internal/ops/migrate/sqlite_to_pg.go` to stream all `SCEN-E` tables, monthly partitions, `audit_chain_heads`, `vault_kek_registry`, and `tombstone_witness_entries` in keyset chunks using `pgx.CopyFrom`, followed by row-count, `Uint128Pico` ledger-sum, and full `VerifyAuditChain` cryptographic parity verification before cutover. | Source SQLite database is opened `query_only=1` and never mutated, providing instant fallback if pre-cutover verification fails. |
