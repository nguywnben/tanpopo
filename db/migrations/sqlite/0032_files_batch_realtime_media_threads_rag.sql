-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0051 Step 5 (SQLite 0032) — files_batch_realtime_media_threads_rag
-- Dual-Engine Storage Kernel Part 2 (DOC-09 section 4 Steps 4-8): table bodies
-- extracted from the live-verified TEEP-04 target contracts (frozen, read-only
-- source). Pre-existing tables are rebuilt to the exact target dictionary
-- (column order, CHECK sets) under PRAGMA foreign_keys=OFF +
-- legacy_alter_table=ON with foreign_key_check (hence -- tanpopo:no-tx; this
-- file owns its BEGIN IMMEDIATE block). *_picos backfills use
-- printf('%032d%06d', micros, rem) tuple parity (SPEC-RECON-01..03); new
-- columns without an explicit backfill take their target DEFAULT.
-- environments/vault_pending_shred_cleanups (Step 4) and approval_requests
-- (Step 6) are order-reconciliation rebuilds: column sets already matched
-- the target, but RC9 ADD COLUMN history left a different physical order.
-- =============================================================================
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;

ALTER TABLE idempotency_records RENAME TO _idempotency_records_legacy_0032;
-- [054/129] (G3 | RC9) idempotency_records — Payload-fingerprinted Idempotency-Key records sealed under Project DEK (RC9 0009 + FEAT-006)
CREATE TABLE idempotency_records (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    endpoint_path                        TEXT NOT NULL DEFAULT '/v1/chat/completions' CHECK (length(endpoint_path) <= 128),
    endpoint_family                      TEXT NOT NULL DEFAULT 'chat_completions' CHECK (length(endpoint_family) <= 64),
    idempotency_key                      TEXT NOT NULL CHECK (length(idempotency_key) <= 128),
    payload_sha256                       TEXT NOT NULL CHECK (typeof(payload_sha256) = 'text' AND length(payload_sha256) = 64),
    reservation_id                       TEXT CHECK (reservation_id IS NULL OR (length(reservation_id) <= 40)),
    state                                TEXT NOT NULL CHECK (state IN ('IN_FLIGHT', 'IN_PROGRESS', 'COMPLETED', 'INDETERMINATE_CONFLICT', 'INDETERMINATE_POST_DISPATCH')),
    http_status                          INTEGER,
    response_headers_json                TEXT CHECK (response_headers_json IS NULL OR json_valid(response_headers_json)),
    aead_nonce                           BLOB CHECK (aead_nonce IS NULL OR length(aead_nonce) <= 32),
    response_body_aead                   BLOB,
    response_body_bytes                  BLOB,
    created_at_ms                        INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, virtual_key_id, idempotency_key),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO idempotency_records (org_id, project_id, virtual_key_id, idempotency_key, payload_sha256, state, http_status, response_headers_json, response_body_bytes, created_at_ms, expires_at_ms)
SELECT org_id, project_id, virtual_key_id, idempotency_key, payload_sha256, state, http_status, response_headers_json, response_body_bytes, created_at_ms, expires_at_ms
FROM _idempotency_records_legacy_0032;
DROP TABLE _idempotency_records_legacy_0032;
CREATE INDEX IF NOT EXISTS idx_idempotency_records_expires ON idempotency_records (expires_at_ms);

-- [053/129] (G3 | SCEN-E) semantic_cache_namespaces — Tenant-isolated pluggable CACHE_STRATEGY (#5) semantic cache partitions (DOM-07, FEAT-045)
CREATE TABLE semantic_cache_namespaces (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    extension_installation_id            TEXT NOT NULL CHECK (length(extension_installation_id) <= 40),
    mode                                 TEXT NOT NULL DEFAULT 'OFF' CHECK (mode IN ('OFF', 'SHADOW_LOG_ONLY', 'LIVE_SERVE')),
    similarity_floor_bps                 INTEGER NOT NULL DEFAULT 9500 CHECK (similarity_floor_bps >= 9500 AND similarity_floor_bps <= 10000),
    ttl_ms                               INTEGER NOT NULL DEFAULT 3600000 CHECK (ttl_ms >= 1000),
    partition_salt_sha256                TEXT NOT NULL CHECK (typeof(partition_salt_sha256) = 'text' AND length(partition_salt_sha256) = 64),
    entry_count                          INTEGER NOT NULL DEFAULT 0 CHECK (entry_count >= 0),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, env_id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (extension_installation_id) REFERENCES extension_installations(id) ON DELETE RESTRICT
) STRICT;

-- [068/129] (G5 | SCEN-E) tenant_staged_files — In-boundary 64 KiB + 4 KiB-overlap AES-256-GCM staged /v1/files metadata (ADR-CAND-25, DOC-07 §1, FEAT-126, LC-07)
CREATE TABLE tenant_staged_files (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    pinned_connection_id                 TEXT CHECK (pinned_connection_id IS NULL OR (length(pinned_connection_id) <= 40)),
    created_by_vkey_id                   TEXT CHECK (created_by_vkey_id IS NULL OR (length(created_by_vkey_id) <= 40)),
    purpose                              TEXT NOT NULL CHECK (purpose IN ('batch', 'batch_output', 'assistants', 'vision', 'audio', 'ocr', 'eval_cassette')),
    filename_sanitized                   TEXT NOT NULL CHECK (length(filename_sanitized) <= 255),
    detected_mime_type                   TEXT NOT NULL CHECK (length(detected_mime_type) <= 128),
    plaintext_size_bytes                 INTEGER NOT NULL CHECK (plaintext_size_bytes >= 0),
    ciphertext_size_bytes                INTEGER NOT NULL CHECK (ciphertext_size_bytes >= 0),
    chunk_count                          INTEGER NOT NULL CHECK (chunk_count >= 0),
    plaintext_sha256                     TEXT CHECK (plaintext_sha256 IS NULL OR (typeof(plaintext_sha256) = 'text' AND length(plaintext_sha256) = 64)),
    aead_suite                           TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_suite IN ('AES-256-GCM-RANDNONCE')),
    wrapped_file_dek                     BLOB NOT NULL CHECK (length(wrapped_file_dek) <= 256),
    project_dek_generation               INTEGER NOT NULL CHECK (project_dek_generation >= 1),
    staging_backend                      TEXT NOT NULL CHECK (staging_backend IN ('LOCAL_QUOTA_FS', 'OBJECT_STORE_S3', 'OBJECT_STORE_GCS', 'OBJECT_STORE_AZURE')),
    staging_object_key                   TEXT NOT NULL,
    dlp_verdict                          TEXT NOT NULL CHECK (dlp_verdict IN ('PENDING', 'CLEAN_READY', 'REDACTED_READY', 'QUARANTINED_DLP', 'MALWARE_REJECTED')),
    state                                TEXT NOT NULL CHECK (state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'QUARANTINED_DLP', 'EXPIRING', 'SHREDDED_DELETED')),
    upstream_provider_refs               TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(upstream_provider_refs)),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_staged_files_ttl ON tenant_staged_files (state, expires_at_ms) WHERE state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'EXPIRING');

-- [069/129] (G5 | SCEN-E) batch_jobs — Asynchronous /v1/batches & background /v1/responses jobs backed by BATCH_ESCROW (DOC-07 §1, FEAT-125, LC-06)
CREATE TABLE batch_jobs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    dialect                              TEXT NOT NULL CHECK (dialect IN ('OPENAI_BATCH', 'ANTHROPIC_BATCH', 'GEMINI_BATCH', 'RESPONSES_BACKGROUND')),
    pinned_connection_id                 TEXT NOT NULL CHECK (length(pinned_connection_id) <= 40),
    input_file_id                        TEXT CHECK (input_file_id IS NULL OR (length(input_file_id) <= 40)),
    output_file_id                       TEXT CHECK (output_file_id IS NULL OR (length(output_file_id) <= 40)),
    error_file_id                        TEXT CHECK (error_file_id IS NULL OR (length(error_file_id) <= 40)),
    upstream_batch_id                    TEXT CHECK (upstream_batch_id IS NULL OR (length(upstream_batch_id) <= 128)),
    escrow_id                            TEXT NOT NULL CHECK (length(escrow_id) <= 40),
    rate_card_version_id                 TEXT NOT NULL CHECK (length(rate_card_version_id) <= 40),
    escrowed_picos                       TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(escrowed_picos) = 'text' AND length(escrowed_picos) = 38 AND escrowed_picos NOT GLOB '*[^0-9]*'),
    escrowed_micros                      INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_micros >= 0),
    escrowed_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_pico_rem >= 0 AND escrowed_pico_rem <= 999999),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settled_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    settlement_state                     TEXT NOT NULL DEFAULT 'ESCROW_ACTIVE' CHECK (settlement_state IN ('ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED')),
    total_items                          INTEGER NOT NULL DEFAULT 0 CHECK (total_items >= 0),
    succeeded_items                      INTEGER NOT NULL DEFAULT 0 CHECK (succeeded_items >= 0),
    billed_failed_items                  INTEGER NOT NULL DEFAULT 0 CHECK (billed_failed_items >= 0),
    unexecuted_items                     INTEGER NOT NULL DEFAULT 0 CHECK (unexecuted_items >= 0),
    state                                TEXT NOT NULL CHECK (state IN ('VALIDATING', 'QUEUED', 'IN_PROGRESS', 'CANCELLING', 'FINALIZING', 'COMPLETED', 'FAILED', 'CANCELLED', 'EXPIRED')),
    completion_window_ms                 INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    settled_at_ms                        INTEGER,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos <= '00000000000009223372036854775807999999' AND escrowed_picos = printf('%032d%06d', escrowed_micros, escrowed_pico_rem)),
    CHECK (settled_picos <= '00000000000009223372036854775807999999' AND settled_picos = printf('%032d%06d', settled_micros, settled_pico_rem))
) STRICT;
CREATE INDEX IF NOT EXISTS idx_batch_jobs_active ON batch_jobs (org_id, state, created_at_ms DESC);

-- [070/129] (G5 | SCEN-E) batch_job_items — Per-item execution & incurred-usage outcomes within a batch job (DOC-07 §1, SPEC-RECON-05, BRULE-018)
CREATE TABLE batch_job_items (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    batch_id                             TEXT NOT NULL CHECK (length(batch_id) <= 40),
    custom_id                            TEXT NOT NULL CHECK (length(custom_id) <= 128),
    line_index                           INTEGER NOT NULL CHECK (line_index >= 0),
    execution_outcome                    TEXT NOT NULL CHECK (execution_outcome IN ('PENDING', 'SUCCEEDED', 'FAILED_BILLED', 'FAILED_UNEXECUTED', 'CANCELLED_UNEXECUTED', 'CONTINUED_POST_CANCEL')),
    input_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens                        INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    reasoning_tokens                     INTEGER NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
    item_cost_picos                      TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(item_cost_picos) = 'text' AND length(item_cost_picos) = 38 AND item_cost_picos NOT GLOB '*[^0-9]*'),
    PRIMARY KEY (org_id, project_id, batch_id, line_index),
    UNIQUE (org_id, project_id, batch_id, custom_id),
    FOREIGN KEY (org_id, project_id, batch_id) REFERENCES batch_jobs(org_id, project_id, id) ON DELETE CASCADE
) STRICT;

-- [071/129] (G5 | SCEN-E) realtime_sessions — Capability-gated /v1/realtime sessions separating connect_token TTL from max_session_end_ms (ADR-CAND-23, DOC-07 §1, LC-08)
CREATE TABLE realtime_sessions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    mode                                 TEXT NOT NULL CHECK (mode IN ('DIRECT_EPHEMERAL_BROKER', 'GOVERNED_BIDI_PROXY')),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    escrow_id                            TEXT NOT NULL CHECK (length(escrow_id) <= 40),
    connect_token_expires_at_ms          INTEGER NOT NULL,
    max_session_end_ms                   INTEGER NOT NULL,
    resume_ticket_hmac                   TEXT CHECK (resume_ticket_hmac IS NULL OR (typeof(resume_ticket_hmac) = 'text' AND length(resume_ticket_hmac) = 64)),
    audio_input_millis                   INTEGER NOT NULL DEFAULT 0 CHECK (audio_input_millis >= 0),
    audio_output_millis                  INTEGER NOT NULL DEFAULT 0 CHECK (audio_output_millis >= 0),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settlement_accuracy                  TEXT NOT NULL DEFAULT 'PROJECTED' CHECK (settlement_accuracy IN ('PROJECTED', 'ACTUAL', 'ESTIMATED', 'UNRECONCILED')),
    state                                TEXT NOT NULL CHECK (state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING', 'COMPLETED', 'TERMINATED_POLICY', 'FAILED', 'CONNECT_TOKEN_EXPIRED_UNREDEEMED', 'ASSET_TTL_EXPIRED')),
    created_at_ms                        INTEGER NOT NULL,
    closed_at_ms                         INTEGER,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_session_end_ms >= connect_token_expires_at_ms),
    CHECK (connect_token_expires_at_ms > created_at_ms AND connect_token_expires_at_ms <= created_at_ms + 60000)
) STRICT;
CREATE INDEX IF NOT EXISTS idx_realtime_sessions_active ON realtime_sessions (org_id, state, max_session_end_ms);

-- [072/129] (G5 | SCEN-E) media_async_jobs — Asynchronous video generation & batch audio synthesis jobs (DOC-07 §1, FEAT-128, LC-08)
CREATE TABLE media_async_jobs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    modality                             TEXT NOT NULL CHECK (modality IN ('VIDEO_GENERATION', 'AUDIO_BATCH_SYNTHESIS')),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    escrow_id                            TEXT NOT NULL CHECK (length(escrow_id) <= 40),
    staged_output_file_id                TEXT CHECK (staged_output_file_id IS NULL OR (length(staged_output_file_id) <= 40)),
    rendered_duration_ms                 INTEGER NOT NULL DEFAULT 0 CHECK (rendered_duration_ms >= 0),
    resolution_tier                      TEXT NOT NULL CHECK (length(resolution_tier) <= 32),
    state                                TEXT NOT NULL CHECK (state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING', 'COMPLETED', 'TERMINATED_POLICY', 'FAILED', 'CONNECT_TOKEN_EXPIRED_UNREDEEMED', 'ASSET_TTL_EXPIRED')),
    asset_expires_at_ms                  INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT
) STRICT;
CREATE INDEX IF NOT EXISTS idx_media_async_jobs_active ON media_async_jobs (state, asset_expires_at_ms, org_id) WHERE state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING');

-- [073/129] (G5 | SCEN-E) conversation_threads — Opt-in TTL-bounded Project-DEK encrypted conversation threads (DEC-CAND-06=A, DOC-07 §1, FEAT-130)
CREATE TABLE conversation_threads (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    owner_vkey_id                        TEXT NOT NULL CHECK (length(owner_vkey_id) <= 40),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    head_turn_seq                        INTEGER NOT NULL DEFAULT 0 CHECK (head_turn_seq >= 0),
    total_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_threads_ttl ON conversation_threads (expires_at_ms);

-- [074/129] (G5 | SCEN-E) conversation_items — Encrypted turn items & opaque vendor reasoning signatures inside opt-in threads (DOC-07 §1, FEAT-130)
CREATE TABLE conversation_items (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    thread_id                            TEXT NOT NULL CHECK (length(thread_id) <= 40),
    turn_seq                             INTEGER NOT NULL CHECK (turn_seq >= 1),
    response_id                          TEXT NOT NULL CHECK (length(response_id) <= 40),
    vendor_sig_family                    TEXT NOT NULL DEFAULT 'NONE' CHECK (vendor_sig_family IN ('NONE', 'OPENAI_ENCRYPTED_REASONING', 'ANTHROPIC_THINKING_SIG', 'GEMINI_THOUGHT_SIG')),
    aead_ciphertext                      BLOB NOT NULL,
    token_count                          INTEGER NOT NULL CHECK (token_count >= 0),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, thread_id, turn_seq),
    UNIQUE (org_id, project_id, response_id),
    FOREIGN KEY (org_id, project_id, thread_id) REFERENCES conversation_threads(org_id, project_id, id) ON DELETE CASCADE
) STRICT;

-- [075/129] (G5 | SCEN-E) rag_knowledge_sources — Caller-ACL-governed external RAG vector connector configurations; 0 local unencrypted vectors (DOC-07 §1, FEAT-133, REJ-006)
CREATE TABLE rag_knowledge_sources (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    connector_ext_id                     TEXT NOT NULL CHECK (length(connector_ext_id) <= 40),
    backend_kind                         TEXT NOT NULL CHECK (backend_kind IN ('PGVECTOR', 'QDRANT', 'WEAVIATE', 'OPENSEARCH', 'CUSTOM_CONNECTOR')),
    endpoint_url                         TEXT NOT NULL CHECK (length(endpoint_url) <= 512),
    secret_slot_id                       TEXT NOT NULL CHECK (length(secret_slot_id) <= 40),
    embedding_family                     TEXT NOT NULL CHECK (length(embedding_family) <= 64),
    embedding_dimensions                 INTEGER NOT NULL CHECK (embedding_dimensions >= 1),
    require_caller_acl                   INTEGER NOT NULL DEFAULT 1 CHECK (require_caller_acl IN (0, 1)),
    max_subrequests                      INTEGER NOT NULL DEFAULT 2 CHECK (max_subrequests >= 1 AND max_subrequests <= 5),
    timeout_ms                           INTEGER NOT NULL DEFAULT 100 CHECK (timeout_ms >= 10 AND timeout_ms <= 5000),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, secret_slot_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [076/129] (G5 | SCEN-E) rag_index_bindings — Route-to-RAG knowledge source grounding bindings (DOC-07 §1, FEAT-133)
CREATE TABLE rag_index_bindings (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    route_id                             TEXT NOT NULL CHECK (length(route_id) <= 40),
    source_id                            TEXT NOT NULL CHECK (length(source_id) <= 40),
    top_k                                INTEGER NOT NULL DEFAULT 5 CHECK (top_k >= 1 AND top_k <= 50),
    min_similarity_bps                   INTEGER NOT NULL DEFAULT 7500 CHECK (min_similarity_bps >= 0 AND min_similarity_bps <= 10000),
    grounding_mode                       TEXT NOT NULL DEFAULT 'STRICT_GROUNDING' CHECK (grounding_mode IN ('STRICT_GROUNDING', 'BEST_EFFORT_ENRICH')),
    PRIMARY KEY (org_id, project_id, route_id, source_id),
    FOREIGN KEY (org_id, route_id) REFERENCES route_policies(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, source_id) REFERENCES rag_knowledge_sources(org_id, project_id, id) ON DELETE RESTRICT
) STRICT;

-- [077/129] (G5 | SCEN-E) context_compaction_policies — Deterministic context-window overflow & compaction policies (DOC-07 §1, FEAT-131, BRULE-042)
CREATE TABLE context_compaction_policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    overflow_policy                      TEXT NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL')),
    preserve_system_turns                INTEGER NOT NULL DEFAULT 1 CHECK (preserve_system_turns IN (0, 1)),
    preserve_tool_pairs                  INTEGER NOT NULL DEFAULT 1 CHECK (preserve_tool_pairs IN (0, 1)),
    target_utilization_bps               INTEGER NOT NULL DEFAULT 8000 CHECK (target_utilization_bps >= 2500 AND target_utilization_bps <= 9500),
    count_tokens_rpm_limit               INTEGER NOT NULL DEFAULT 120 CHECK (count_tokens_rpm_limit >= 1),
    PRIMARY KEY (org_id, project_id, id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
