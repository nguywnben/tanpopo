-- =============================================================================
-- TP-IMP-0051 Step 5 (PostgreSQL 0012) — files_batch_realtime_media_threads_rag
-- Dual-Engine Storage Kernel Part 2 (DOC-09 section 4 Steps 4-8): table bodies,
-- RLS policies and per-role ACLs extracted from the live-verified TEEP-04
-- target contract (frozen, read-only source; sections 4/6/7, identifiers
-- preserved, tanpopo. qualification dropped for runner search_path parity
-- with 0009/0010, owner transfers privilege-guarded). Pre-existing tables
-- are expanded in place (ADD COLUMN appends in target-dictionary order per
-- step; PG physical column order is append-only by design, parity is
-- enforced on column-name sets — see TP-IMP-0051 live verification).
-- *_picos backfills compute micros*1000000+rem in SQL (SPEC-RECON-02/03;
-- never fractional division or ROUND).
-- =============================================================================
SET lock_timeout = '2s';

-- Expand idempotency_records to the DOC-09 target dictionary (+5 columns).
ALTER TABLE idempotency_records ADD COLUMN endpoint_path VARCHAR(128) NOT NULL DEFAULT '/v1/chat/completions';
ALTER TABLE idempotency_records ADD COLUMN endpoint_family VARCHAR(64) NOT NULL DEFAULT 'chat_completions';
ALTER TABLE idempotency_records ADD COLUMN reservation_id VARCHAR(40);
ALTER TABLE idempotency_records ADD COLUMN aead_nonce BYTEA CHECK (aead_nonce IS NULL OR pg_catalog.octet_length(aead_nonce) <= 32);
ALTER TABLE idempotency_records ADD COLUMN response_body_aead BYTEA;
-- widen idempotency_records_state_check: target superset ['INDETERMINATE_CONFLICT', 'INDETERMINATE_POST_DISPATCH', 'IN_PROGRESS']
ALTER TABLE idempotency_records DROP CONSTRAINT idempotency_records_state_check;
ALTER TABLE idempotency_records ADD CONSTRAINT idempotency_records_state_check CHECK (state IN ('IN_FLIGHT', 'IN_PROGRESS', 'COMPLETED', 'INDETERMINATE_CONFLICT', 'INDETERMINATE_POST_DISPATCH'));

-- New table semantic_cache_namespaces (target block, owner transfer guarded below).
-- [053/129] (G3 | SCEN-E | RLS=TENANT) semantic_cache_namespaces — Tenant-isolated pluggable CACHE_STRATEGY (#5) semantic cache partitions (DOM-07, FEAT-045)
CREATE TABLE semantic_cache_namespaces (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    extension_installation_id            VARCHAR(40) NOT NULL,
    mode                                 VARCHAR(24) NOT NULL DEFAULT 'OFF' CHECK (mode IN ('OFF', 'SHADOW_LOG_ONLY', 'LIVE_SERVE')),
    similarity_floor_bps                 INTEGER NOT NULL DEFAULT 9500 CHECK (similarity_floor_bps >= 9500 AND similarity_floor_bps <= 10000),
    ttl_ms                               BIGINT NOT NULL DEFAULT 3600000 CHECK (ttl_ms >= 1000),
    partition_salt_sha256                VARCHAR(64) NOT NULL CHECK (pg_catalog.length(partition_salt_sha256) = 64),
    entry_count                          BIGINT NOT NULL DEFAULT 0 CHECK (entry_count >= 0),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, env_id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (extension_installation_id) REFERENCES extension_installations(id) ON DELETE RESTRICT
);

ALTER TABLE semantic_cache_namespaces ENABLE ROW LEVEL SECURITY;
ALTER TABLE semantic_cache_namespaces FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON semantic_cache_namespaces FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON semantic_cache_namespaces FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE semantic_cache_namespaces FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE semantic_cache_namespaces TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE semantic_cache_namespaces TO tanpopo_cp_tenant_app;

-- New table tenant_staged_files (target block, owner transfer guarded below).
-- [068/129] (G5 | SCEN-E | RLS=TENANT) tenant_staged_files — In-boundary 64 KiB + 4 KiB-overlap AES-256-GCM staged /v1/files metadata (ADR-CAND-25, DOC-07 §1, FEAT-126, LC-07)
CREATE TABLE tenant_staged_files (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    pinned_connection_id                 VARCHAR(40),
    created_by_vkey_id                   VARCHAR(40),
    purpose                              VARCHAR(32) NOT NULL CHECK (purpose IN ('batch', 'batch_output', 'assistants', 'vision', 'audio', 'ocr', 'eval_cassette')),
    filename_sanitized                   VARCHAR(255) NOT NULL,
    detected_mime_type                   VARCHAR(128) NOT NULL,
    plaintext_size_bytes                 BIGINT NOT NULL CHECK (plaintext_size_bytes >= 0),
    ciphertext_size_bytes                BIGINT NOT NULL CHECK (ciphertext_size_bytes >= 0),
    chunk_count                          INTEGER NOT NULL CHECK (chunk_count >= 0),
    plaintext_sha256                     VARCHAR(64) CHECK (plaintext_sha256 IS NULL OR pg_catalog.length(plaintext_sha256) = 64),
    aead_suite                           VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_suite IN ('AES-256-GCM-RANDNONCE')),
    wrapped_file_dek                     BYTEA NOT NULL CHECK (pg_catalog.octet_length(wrapped_file_dek) <= 256),
    project_dek_generation               BIGINT NOT NULL CHECK (project_dek_generation >= 1),
    staging_backend                      VARCHAR(24) NOT NULL CHECK (staging_backend IN ('LOCAL_QUOTA_FS', 'OBJECT_STORE_S3', 'OBJECT_STORE_GCS', 'OBJECT_STORE_AZURE')),
    staging_object_key                   TEXT NOT NULL,
    dlp_verdict                          VARCHAR(32) NOT NULL CHECK (dlp_verdict IN ('PENDING', 'CLEAN_READY', 'REDACTED_READY', 'QUARANTINED_DLP', 'MALWARE_REJECTED')),
    state                                VARCHAR(24) NOT NULL CHECK (state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'QUARANTINED_DLP', 'EXPIRING', 'SHREDDED_DELETED')),
    upstream_provider_refs               JSONB NOT NULL DEFAULT '[]'::jsonb,
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);

ALTER TABLE tenant_staged_files ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_staged_files FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tenant_staged_files FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tenant_staged_files FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE tenant_staged_files FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tenant_staged_files TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tenant_staged_files TO tanpopo_cp_tenant_app;

-- New table batch_jobs (target block, owner transfer guarded below).
-- [069/129] (G5 | SCEN-E | RLS=TENANT) batch_jobs — Asynchronous /v1/batches & background /v1/responses jobs backed by BATCH_ESCROW (DOC-07 §1, FEAT-125, LC-06)
CREATE TABLE batch_jobs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    dialect                              VARCHAR(32) NOT NULL CHECK (dialect IN ('OPENAI_BATCH', 'ANTHROPIC_BATCH', 'GEMINI_BATCH', 'RESPONSES_BACKGROUND')),
    pinned_connection_id                 VARCHAR(40) NOT NULL,
    input_file_id                        VARCHAR(40),
    output_file_id                       VARCHAR(40),
    error_file_id                        VARCHAR(40),
    upstream_batch_id                    VARCHAR(128),
    escrow_id                            VARCHAR(40) NOT NULL,
    rate_card_version_id                 VARCHAR(40) NOT NULL,
    escrowed_picos                       NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (escrowed_picos >= 0 AND escrowed_picos <= 9223372036854775807999999::numeric),
    escrowed_micros                      BIGINT NOT NULL DEFAULT 0 CHECK (escrowed_micros >= 0),
    escrowed_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_pico_rem >= 0 AND escrowed_pico_rem <= 999999),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settled_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    settlement_state                     VARCHAR(24) NOT NULL DEFAULT 'ESCROW_ACTIVE' CHECK (settlement_state IN ('ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED')),
    total_items                          INTEGER NOT NULL DEFAULT 0 CHECK (total_items >= 0),
    succeeded_items                      INTEGER NOT NULL DEFAULT 0 CHECK (succeeded_items >= 0),
    billed_failed_items                  INTEGER NOT NULL DEFAULT 0 CHECK (billed_failed_items >= 0),
    unexecuted_items                     INTEGER NOT NULL DEFAULT 0 CHECK (unexecuted_items >= 0),
    state                                VARCHAR(24) NOT NULL CHECK (state IN ('VALIDATING', 'QUEUED', 'IN_PROGRESS', 'CANCELLING', 'FINALIZING', 'COMPLETED', 'FAILED', 'CANCELLED', 'EXPIRED')),
    completion_window_ms                 BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    settled_at_ms                        BIGINT,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos = (escrowed_micros::numeric * 1000000) + escrowed_pico_rem::numeric),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric)
);

ALTER TABLE batch_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE batch_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON batch_jobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON batch_jobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE batch_jobs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE batch_jobs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE batch_jobs TO tanpopo_cp_tenant_app;

-- New table batch_job_items (target block, owner transfer guarded below).
-- [070/129] (G5 | SCEN-E | RLS=TENANT) batch_job_items — Per-item execution & incurred-usage outcomes within a batch job (DOC-07 §1, SPEC-RECON-05, BRULE-018)
CREATE TABLE batch_job_items (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    batch_id                             VARCHAR(40) NOT NULL,
    custom_id                            VARCHAR(128) NOT NULL,
    line_index                           INTEGER NOT NULL CHECK (line_index >= 0),
    execution_outcome                    VARCHAR(32) NOT NULL CHECK (execution_outcome IN ('PENDING', 'SUCCEEDED', 'FAILED_BILLED', 'FAILED_UNEXECUTED', 'CANCELLED_UNEXECUTED', 'CONTINUED_POST_CANCEL')),
    input_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens                        INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    reasoning_tokens                     INTEGER NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
    item_cost_picos                      NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (item_cost_picos >= 0 AND item_cost_picos <= 9223372036854775807999999::numeric),
    PRIMARY KEY (org_id, project_id, batch_id, line_index),
    UNIQUE (org_id, project_id, batch_id, custom_id),
    FOREIGN KEY (org_id, project_id, batch_id) REFERENCES batch_jobs(org_id, project_id, id) ON DELETE CASCADE
);

ALTER TABLE batch_job_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE batch_job_items FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON batch_job_items FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON batch_job_items FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE batch_job_items FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE batch_job_items TO tanpopo_dp_app;
GRANT SELECT ON TABLE batch_job_items TO tanpopo_cp_tenant_app;

-- New table realtime_sessions (target block, owner transfer guarded below).
-- [071/129] (G5 | SCEN-E | RLS=TENANT) realtime_sessions — Capability-gated /v1/realtime sessions separating connect_token TTL from max_session_end_ms (ADR-CAND-23, DOC-07 §1, LC-08)
CREATE TABLE realtime_sessions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40) NOT NULL,
    mode                                 VARCHAR(32) NOT NULL CHECK (mode IN ('DIRECT_EPHEMERAL_BROKER', 'GOVERNED_BIDI_PROXY')),
    connection_id                        VARCHAR(40) NOT NULL,
    escrow_id                            VARCHAR(40) NOT NULL,
    connect_token_expires_at_ms          BIGINT NOT NULL,
    max_session_end_ms                   BIGINT NOT NULL,
    resume_ticket_hmac                   VARCHAR(64) CHECK (resume_ticket_hmac IS NULL OR pg_catalog.length(resume_ticket_hmac) = 64),
    audio_input_millis                   BIGINT NOT NULL DEFAULT 0 CHECK (audio_input_millis >= 0),
    audio_output_millis                  BIGINT NOT NULL DEFAULT 0 CHECK (audio_output_millis >= 0),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settlement_accuracy                  VARCHAR(24) NOT NULL DEFAULT 'PROJECTED' CHECK (settlement_accuracy IN ('PROJECTED', 'ACTUAL', 'ESTIMATED', 'UNRECONCILED')),
    state                                VARCHAR(40) NOT NULL CHECK (state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING', 'COMPLETED', 'TERMINATED_POLICY', 'FAILED', 'CONNECT_TOKEN_EXPIRED_UNREDEEMED', 'ASSET_TTL_EXPIRED')),
    created_at_ms                        BIGINT NOT NULL,
    closed_at_ms                         BIGINT,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_session_end_ms >= connect_token_expires_at_ms),
    CHECK (connect_token_expires_at_ms > created_at_ms AND connect_token_expires_at_ms <= created_at_ms + 60000)
);

ALTER TABLE realtime_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE realtime_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON realtime_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON realtime_sessions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE realtime_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE realtime_sessions TO tanpopo_dp_app;
GRANT SELECT ON TABLE realtime_sessions TO tanpopo_cp_tenant_app;

-- New table media_async_jobs (target block, owner transfer guarded below).
-- [072/129] (G5 | SCEN-E | RLS=TENANT) media_async_jobs — Asynchronous video generation & batch audio synthesis jobs (DOC-07 §1, FEAT-128, LC-08)
CREATE TABLE media_async_jobs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    modality                             VARCHAR(32) NOT NULL CHECK (modality IN ('VIDEO_GENERATION', 'AUDIO_BATCH_SYNTHESIS')),
    connection_id                        VARCHAR(40) NOT NULL,
    escrow_id                            VARCHAR(40) NOT NULL,
    staged_output_file_id                VARCHAR(40),
    rendered_duration_ms                 BIGINT NOT NULL DEFAULT 0 CHECK (rendered_duration_ms >= 0),
    resolution_tier                      VARCHAR(32) NOT NULL,
    state                                VARCHAR(40) NOT NULL CHECK (state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING', 'COMPLETED', 'TERMINATED_POLICY', 'FAILED', 'CONNECT_TOKEN_EXPIRED_UNREDEEMED', 'ASSET_TTL_EXPIRED')),
    asset_expires_at_ms                  BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT
);

ALTER TABLE media_async_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE media_async_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON media_async_jobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON media_async_jobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE media_async_jobs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE media_async_jobs TO tanpopo_dp_app;
GRANT SELECT ON TABLE media_async_jobs TO tanpopo_cp_tenant_app;

-- New table conversation_threads (target block, owner transfer guarded below).
-- [073/129] (G5 | SCEN-E | RLS=TENANT) conversation_threads — Opt-in TTL-bounded Project-DEK encrypted conversation threads (DEC-CAND-06=A, DOC-07 §1, FEAT-130)
CREATE TABLE conversation_threads (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    owner_vkey_id                        VARCHAR(40) NOT NULL,
    subject_pseudonym                    VARCHAR(40),
    head_turn_seq                        INTEGER NOT NULL DEFAULT 0 CHECK (head_turn_seq >= 0),
    total_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);

ALTER TABLE conversation_threads ENABLE ROW LEVEL SECURITY;
ALTER TABLE conversation_threads FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON conversation_threads FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON conversation_threads FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE conversation_threads FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE conversation_threads TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE conversation_threads TO tanpopo_cp_tenant_app;

-- New table conversation_items (target block, owner transfer guarded below).
-- [074/129] (G5 | SCEN-E | RLS=TENANT) conversation_items — Encrypted turn items & opaque vendor reasoning signatures inside opt-in threads (DOC-07 §1, FEAT-130)
CREATE TABLE conversation_items (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    thread_id                            VARCHAR(40) NOT NULL,
    turn_seq                             INTEGER NOT NULL CHECK (turn_seq >= 1),
    response_id                          VARCHAR(40) NOT NULL,
    vendor_sig_family                    VARCHAR(32) NOT NULL DEFAULT 'NONE' CHECK (vendor_sig_family IN ('NONE', 'OPENAI_ENCRYPTED_REASONING', 'ANTHROPIC_THINKING_SIG', 'GEMINI_THOUGHT_SIG')),
    aead_ciphertext                      BYTEA NOT NULL,
    token_count                          INTEGER NOT NULL CHECK (token_count >= 0),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, thread_id, turn_seq),
    UNIQUE (org_id, project_id, response_id),
    FOREIGN KEY (org_id, project_id, thread_id) REFERENCES conversation_threads(org_id, project_id, id) ON DELETE CASCADE
);

ALTER TABLE conversation_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE conversation_items FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON conversation_items FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON conversation_items FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE conversation_items FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE conversation_items TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE conversation_items TO tanpopo_cp_tenant_app;

-- New table rag_knowledge_sources (target block, owner transfer guarded below).
-- [075/129] (G5 | SCEN-E | RLS=TENANT) rag_knowledge_sources — Caller-ACL-governed external RAG vector connector configurations; 0 local unencrypted vectors (DOC-07 §1, FEAT-133, REJ-006)
CREATE TABLE rag_knowledge_sources (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    connector_ext_id                     VARCHAR(40) NOT NULL,
    backend_kind                         VARCHAR(32) NOT NULL CHECK (backend_kind IN ('PGVECTOR', 'QDRANT', 'WEAVIATE', 'OPENSEARCH', 'CUSTOM_CONNECTOR')),
    endpoint_url                         VARCHAR(512) NOT NULL,
    secret_slot_id                       VARCHAR(40) NOT NULL,
    embedding_family                     VARCHAR(64) NOT NULL,
    embedding_dimensions                 INTEGER NOT NULL CHECK (embedding_dimensions >= 1),
    require_caller_acl                   BOOLEAN NOT NULL DEFAULT TRUE,
    max_subrequests                      INTEGER NOT NULL DEFAULT 2 CHECK (max_subrequests >= 1 AND max_subrequests <= 5),
    timeout_ms                           INTEGER NOT NULL DEFAULT 100 CHECK (timeout_ms >= 10 AND timeout_ms <= 5000),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, secret_slot_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
);

ALTER TABLE rag_knowledge_sources ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag_knowledge_sources FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON rag_knowledge_sources FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON rag_knowledge_sources FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE rag_knowledge_sources FROM PUBLIC;
GRANT SELECT ON TABLE rag_knowledge_sources TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rag_knowledge_sources TO tanpopo_cp_tenant_app;

-- New table rag_index_bindings (target block, owner transfer guarded below).
-- [076/129] (G5 | SCEN-E | RLS=TENANT) rag_index_bindings — Route-to-RAG knowledge source grounding bindings (DOC-07 §1, FEAT-133)
CREATE TABLE rag_index_bindings (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    route_id                             VARCHAR(40) NOT NULL,
    source_id                            VARCHAR(40) NOT NULL,
    top_k                                INTEGER NOT NULL DEFAULT 5 CHECK (top_k >= 1 AND top_k <= 50),
    min_similarity_bps                   INTEGER NOT NULL DEFAULT 7500 CHECK (min_similarity_bps >= 0 AND min_similarity_bps <= 10000),
    grounding_mode                       VARCHAR(24) NOT NULL DEFAULT 'STRICT_GROUNDING' CHECK (grounding_mode IN ('STRICT_GROUNDING', 'BEST_EFFORT_ENRICH')),
    PRIMARY KEY (org_id, project_id, route_id, source_id),
    FOREIGN KEY (org_id, route_id) REFERENCES route_policies(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, source_id) REFERENCES rag_knowledge_sources(org_id, project_id, id) ON DELETE RESTRICT
);

ALTER TABLE rag_index_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag_index_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON rag_index_bindings FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON rag_index_bindings FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE rag_index_bindings FROM PUBLIC;
GRANT SELECT ON TABLE rag_index_bindings TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rag_index_bindings TO tanpopo_cp_tenant_app;

-- New table context_compaction_policies (target block, owner transfer guarded below).
-- [077/129] (G5 | SCEN-E | RLS=TENANT) context_compaction_policies — Deterministic context-window overflow & compaction policies (DOC-07 §1, FEAT-131, BRULE-042)
CREATE TABLE context_compaction_policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    overflow_policy                      VARCHAR(32) NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL')),
    preserve_system_turns                BOOLEAN NOT NULL DEFAULT TRUE,
    preserve_tool_pairs                  BOOLEAN NOT NULL DEFAULT TRUE,
    target_utilization_bps               INTEGER NOT NULL DEFAULT 8000 CHECK (target_utilization_bps >= 2500 AND target_utilization_bps <= 9500),
    count_tokens_rpm_limit               INTEGER NOT NULL DEFAULT 120 CHECK (count_tokens_rpm_limit >= 1),
    PRIMARY KEY (org_id, project_id, id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
);

ALTER TABLE context_compaction_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE context_compaction_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON context_compaction_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON context_compaction_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE context_compaction_policies FROM PUBLIC;
GRANT SELECT ON TABLE context_compaction_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE context_compaction_policies TO tanpopo_cp_tenant_app;

-- Minimal SELECT grants to 0-member NOLOGIN tanpopo_definer for audited functions.
GRANT SELECT ON TABLE tenant_staged_files TO tanpopo_definer;
GRANT SELECT ON TABLE batch_jobs TO tanpopo_definer;
GRANT SELECT ON TABLE media_async_jobs TO tanpopo_definer;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE semantic_cache_namespaces OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for semantic_cache_namespaces';
END;
BEGIN EXECUTE 'ALTER TABLE tenant_staged_files OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tenant_staged_files';
END;
BEGIN EXECUTE 'ALTER TABLE batch_jobs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for batch_jobs';
END;
BEGIN EXECUTE 'ALTER TABLE batch_job_items OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for batch_job_items';
END;
BEGIN EXECUTE 'ALTER TABLE realtime_sessions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for realtime_sessions';
END;
BEGIN EXECUTE 'ALTER TABLE media_async_jobs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for media_async_jobs';
END;
BEGIN EXECUTE 'ALTER TABLE conversation_threads OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for conversation_threads';
END;
BEGIN EXECUTE 'ALTER TABLE conversation_items OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for conversation_items';
END;
BEGIN EXECUTE 'ALTER TABLE rag_knowledge_sources OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for rag_knowledge_sources';
END;
BEGIN EXECUTE 'ALTER TABLE rag_index_bindings OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for rag_index_bindings';
END;
BEGIN EXECUTE 'ALTER TABLE context_compaction_policies OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for context_compaction_policies';
END;
END $tanpopo_owner$;

-- Target query-plan indexes for Step tables (plain CREATE INDEX; PG16
-- rejects CONCURRENTLY on partitioned parents, cf. TP-IMP-0050 deviation).
CREATE INDEX IF NOT EXISTS idx_batch_jobs_active ON batch_jobs (org_id, state, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_media_async_jobs_active ON media_async_jobs (state, asset_expires_at_ms, org_id) WHERE state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING');
CREATE INDEX IF NOT EXISTS idx_realtime_sessions_active ON realtime_sessions (org_id, state, max_session_end_ms);
CREATE INDEX IF NOT EXISTS idx_staged_files_ttl ON tenant_staged_files (state, expires_at_ms) WHERE state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'EXPIRING');
CREATE INDEX IF NOT EXISTS idx_threads_ttl ON conversation_threads (expires_at_ms);

