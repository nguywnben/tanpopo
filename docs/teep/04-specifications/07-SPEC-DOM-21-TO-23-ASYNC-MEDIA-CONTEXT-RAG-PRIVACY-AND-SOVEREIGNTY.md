# 07 — Normative Specification: Async Batch, Staged Files, Realtime, Multimodal Media, Context/RAG, Privacy Engineering & Sovereign Regional Cells (`DOM-21` .. `DOM-23`, `FEAT-125` .. `FEAT-138`)

- **Document ID:** `TEEP-04-DOC-07`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Governed Scope (`SCEN-E`, `14` Features):** `DOM-21` (`FEAT-125..129`), `DOM-22` (`FEAT-130..133`), `DOM-23` (`FEAT-134..138`)
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)** *(All `15` `ADR-CAND-*` records ratified: `PROPOSED` → `ACCEPTED_AT_TEEP_03_GATE`)*
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TEEP-05` wave decomposition, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**; all `20` `FND-*`, historical `DEF-*`, `PG-001..014`, `RR-001..029`, and `COND-PO-01..05` remain **`OPEN / UNVERIFIED_IN_PRODUCTION`** per `SPEC-RECON-04`).*
- **Normative Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`) · [`06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md`](./06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md) · [`08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md`](./08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md) · [`ADR-CAND-22`](../03-architecture/12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md) · [`ADR-CAND-23`](../03-architecture/12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md) · [`ADR-CAND-24`](../03-architecture/12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md) · [`ADR-CAND-25`](../03-architecture/12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md) · [`ADR-CAND-27`](../03-architecture/12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) · [`CONSTRAINTS.md`](../../../CONSTRAINTS.md)

---

## 1. Canonical Dual-Engine Relational DDL (`Group G5` + `Group G2` Privacy/Hold + `Group G8` Regional Cells, `SPEC-RECON-01..05`)

Every table below uses the exact canonical physical table names locked in `SPEC-RECON-05` and adheres strictly to `SPEC-RECON-01` (`SQLite STRICT` types `TEXT`, `INTEGER`, `BLOB` only, with `38`-digit zero-padded `TEXT` `*_picos` mapped `1:1` to `PostgreSQL 16` `NUMERIC(38,0)` inside `SCHEMA tanpopo` under `5`-role `FORCE ROW LEVEL SECURITY`):

```sql
-- ============================================================================
-- GROUP G5: STAGED FILES, BATCHES, REALTIME, MEDIA, THREADS & RAG (10 TABLES)
-- ============================================================================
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

-- ============================================================================
-- GROUP G2 PRIVACY / CAPSULES / LEGAL HOLDS & GROUP G8 REGIONAL CELLS
-- ============================================================================
CREATE TABLE subject_privacy_salts (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    subject_pseudonym                    TEXT NOT NULL CHECK (length(subject_pseudonym) <= 40),
    subject_lookup_hmac                  TEXT NOT NULL CHECK (typeof(subject_lookup_hmac) = 'text' AND length(subject_lookup_hmac) = 64),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    wrapped_subject_salt                 BLOB NOT NULL CHECK (length(wrapped_subject_salt) <= 256),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, subject_pseudonym),
    UNIQUE (org_id, project_id, subject_lookup_hmac),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE hpke_debug_capsules (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 64),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    custody_mode                         TEXT NOT NULL CHECK (custody_mode IN ('RECIPIENT_HPKE_PRIMARY', 'FOUR_EYES_VAULT_SESSION')),
    hpke_kem_suite                       TEXT NOT NULL CHECK (hpke_kem_suite IN ('DHKEM_P256_HKDF_SHA256', 'MLKEM768_P256_HKDF_SHA256', 'FIPS_ONLY_ECDH_P256_GCM', 'PROJECT_DEK_SESSION')),
    recipient_key_id                     TEXT NOT NULL CHECK (length(recipient_key_id) <= 64),
    hpke_enc_blob                        BLOB NOT NULL CHECK (length(hpke_enc_blob) <= 4096),
    sealed_payload_blob                  BLOB NOT NULL CHECK (length(sealed_payload_blob) <= 262144),
    state                                TEXT NOT NULL CHECK (state IN ('POLICY_ARMED', 'SEALED_STORED', 'EXPORTED_AUDITED', 'TTL_EXPIRED_PURGED', 'SHREDDED')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms AND expires_at_ms <= created_at_ms + 259200000)
) STRICT;

CREATE TABLE data_classification_policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    jurisdiction_profile                 TEXT NOT NULL CHECK (jurisdiction_profile IN ('GLOBAL_BASELINE', 'EU_GDPR', 'US_HIPAA_FINRA', 'APAC_PDPA_APPI', 'CUSTOM')),
    pii_action                           TEXT NOT NULL CHECK (pii_action IN ('BLOCK_422', 'REDACT_IRREVERSIBLE', 'REVERSIBLE_TOKENIZE_RAM')),
    entity_detectors_jcs                 TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(entity_detectors_jcs)),
    fail_closed_on_fault                 INTEGER NOT NULL DEFAULT 1 CHECK (fail_closed_on_fault IN (0, 1)),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE legal_hold_matters (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    matter_external_ref                  TEXT NOT NULL CHECK (length(matter_external_ref) <= 128),
    legal_citation_note                  TEXT NOT NULL,
    scoped_project_ids_jcs               TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scoped_project_ids_jcs)),
    scoped_record_classes_jcs            TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scoped_record_classes_jcs)),
    window_from_ms                       INTEGER NOT NULL,
    window_to_ms                         INTEGER NOT NULL,
    periodic_review_due_at_ms            INTEGER NOT NULL,
    enforcement_mode                     TEXT NOT NULL DEFAULT 'ASYNC_VERIFIED' CHECK (enforcement_mode IN ('ASYNC_VERIFIED', 'FAIL_CLOSED_STRICT')),
    worm_backend_mode                    TEXT NOT NULL CHECK (worm_backend_mode IN ('CLOUD_OBJECT_LOCK_COMPLIANCE', 'CLOUD_OBJECT_LOCK_GOVERNANCE', 'LOCAL_SEALED_HASH_CHAIN')),
    worm_manifest_head_jcs               TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(worm_manifest_head_jcs)),
    hpke_kem_suite                       TEXT NOT NULL DEFAULT 'DHKEM_P256_HKDF_SHA256' CHECK (hpke_kem_suite IN ('DHKEM_P256_HKDF_SHA256', 'MLKEM768_P256_HKDF_SHA256', 'FIPS_ONLY_ECDH_P256_GCM')),
    matter_hpke_public_key_b64           TEXT NOT NULL CHECK (length(matter_hpke_public_key_b64) <= 4096),
    matter_hpke_key_id                   TEXT NOT NULL CHECK (length(matter_hpke_key_id) <= 64),
    scope_jcs_sha256                     TEXT NOT NULL CHECK (typeof(scope_jcs_sha256) = 'text' AND length(scope_jcs_sha256) = 64),
    proposer_principal_id                TEXT NOT NULL CHECK (length(proposer_principal_id) <= 40),
    proposer_ed25519_sig_b64             TEXT NOT NULL,
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    approver_ed25519_sig_b64             TEXT,
    release_proposer_id                  TEXT CHECK (release_proposer_id IS NULL OR (length(release_proposer_id) <= 40)),
    release_approver_id                  TEXT CHECK (release_approver_id IS NULL OR (length(release_approver_id) <= 40)),
    release_token_jcs_json               TEXT CHECK (release_token_jcs_json IS NULL OR json_valid(release_token_jcs_json)),
    state                                TEXT NOT NULL CHECK (state IN ('PROPOSED_SCOPED', 'DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER', 'RELEASED_RETENTION_RESUMED', 'EXPIRED_PURGED')),
    created_at_ms                        INTEGER NOT NULL,
    activated_at_ms                      INTEGER,
    released_at_ms                       INTEGER,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE RESTRICT,
    CHECK (window_to_ms >= window_from_ms),
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (release_approver_id IS NULL OR release_approver_id <> release_proposer_id),
    CHECK (typeof(proposer_ed25519_sig_b64) = 'text' AND length(proposer_ed25519_sig_b64) = 88 AND substr(proposer_ed25519_sig_b64, 87, 2) = '==' AND substr(proposer_ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(proposer_ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = ''),
    CHECK (approver_ed25519_sig_b64 IS NULL OR (typeof(approver_ed25519_sig_b64) = 'text' AND length(approver_ed25519_sig_b64) = 88 AND substr(approver_ed25519_sig_b64, 87, 2) = '==' AND substr(approver_ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(approver_ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')),
    CHECK (state NOT IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER', 'RELEASED_RETENTION_RESUMED') OR (approver_principal_id IS NOT NULL AND approver_ed25519_sig_b64 IS NOT NULL)),
    CHECK (state <> 'RELEASED_RETENTION_RESUMED' OR (release_proposer_id IS NOT NULL AND release_approver_id IS NOT NULL AND release_proposer_id <> release_approver_id AND release_token_jcs_json IS NOT NULL AND released_at_ms IS NOT NULL))
) STRICT;

CREATE TABLE legal_hold_custodians (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    matter_id                            TEXT NOT NULL CHECK (length(matter_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    custodian_pseudonym                  TEXT NOT NULL CHECK (length(custodian_pseudonym) <= 48),
    added_at_ms                          INTEGER NOT NULL,
    PRIMARY KEY (org_id, matter_id, project_id, custodian_pseudonym),
    FOREIGN KEY (org_id, matter_id) REFERENCES legal_hold_matters(org_id, id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE regional_cells (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    region_code                          TEXT NOT NULL CHECK (length(region_code) <= 32),
    jurisdiction_zone                    TEXT NOT NULL CHECK (length(jurisdiction_zone) <= 32),
    state                                TEXT NOT NULL CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST')),
    applied_snapshot_epoch               INTEGER NOT NULL DEFAULT 0 CHECK (applied_snapshot_epoch >= 0),
    rollup_watermark_seq                 INTEGER NOT NULL DEFAULT 0 CHECK (rollup_watermark_seq >= 0),
    max_autonomous_window_ms             INTEGER NOT NULL DEFAULT 14400000 CHECK (max_autonomous_window_ms >= 3600000),
    last_cp_sync_at_ms                   INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
```

*(Note: `tombstone_witness_entries` in Group G2 follows the exact `8`-kind zero-PII DDL in `ADR-CAND-27 §4.3`, substituting `INTEGER`/`TEXT` storage classes on SQLite `STRICT` per `SPEC-RECON-01`.)*

---

## 2. Staged `/v1/files`, Async `/v1/batches`, Realtime & Multimodal Media (`DOM-21`, `FEAT-125..129`)

### 2.1 `64 KiB` + `4 KiB`-Overlap `AES-256-GCM` `StagingStore` (`FEAT-126`, `ADR-CAND-25`, `BRULE-010, 026`, `TENS-T03-05`)

1. **Pre-Egress Zero-Outbound-Bytes Law (`BRULE-010`, `BRULE-026`):**
   - `POST /v1/files` (multipart & resumable chunked upload `POST /v1/uploads`), `/v1/batches` input JSONL, `/v1/audio/*`, and `/v1/ocr` **MUST complete `100%` of in-boundary inspection (`UPLOADING_STAGED -> DLP_SCANNING -> READY`) BEFORE a single byte is transmitted to any external provider**. Stream-through or `upload-then-delete` is unconditionally forbidden (`AC-126-02`).
2. **Cryptographic Chunk Framing (`tstage/v1`, `FIPS 140-3` Compatible):**
   - Mints unpredictable `fil_<26_base32>` handle bound to `(org_id, project_id, pinned_connection_id)` (`non-disclosing 404/403 on cross-project access`, `AC-126-04`; subsequent `/v1/responses` or `/v1/batches` calls referencing `fil_*` pin routing deterministically to `pinned_connection_id`, `AC-126-01`).
   - Generates unique `256`-bit CSPRNG `FileDEK`, wrapped under `Project DEK` via `cipher.NewGCMWithRandomNonce` (`AAD = "tanpopo:v1:proj:" + org_id + ":" + project_id + ":staged_file_dek:" + file_id`).
   - Plaintext splits into **`64 KiB` (`65,536`-byte) chunks** (`<= 8,192` chunks at `512 MiB` ceiling), each sealed via `cipher.NewGCMWithRandomNonce` with `chunk_aad = "tanpopo:v1:stage:" + org_id + ":" + project_id + ":" + file_id + ":chunk:" + chunk_index + ":final=" + ("1"|"0")`, preventing chunk swap, replay, or silent tail truncation.
3. **Five-Stage Constant-RAM (`<= 256 KiB`) Streaming Inspector:**
   - **Stage 1:** `512`-byte MIME magic + container verification (`rejecting disguised executables renamed .pdf with HTTP 415/422`, `AC-126-02`).
   - **Stage 2:** Archive/PDF structural bomb guard (`compression ratio <= 60:1`, `entries <= 1,000`, `JSONL line <= 1 MiB`).
   - **Stage 3:** Sliding-window `BRULE-026` secret/`CanaryScanner`/PII scanner carrying a **`4,096`-byte (`4 KiB`) cross-chunk overlap buffer** + UTF-8 rune boundary alignment (`BRULE-027`). Violations zeroize `FileDEK`, unlink staged chunks, transition to `QUARANTINED_DLP`, and return `HTTP 422 staged_file_dlp_quarantined` (`0` external bytes sent).
   - **Stage 4 & 5:** Optional loopback `ICAP`/Tier-3 malware scan + Tier-2 Wasm `GUARDRAIL_PROCESSOR` window (`<= 64 KiB` text + `BlobRef` metadata).
4. **Bounded Disk Quotas (`TENS-T03-05`) & Verifiable Upstream Purge (`AC-126-03`):**
   - `LocalQuotaStagingStore` (`Mode A`, `os.OpenRoot` `0600`) reserves quota pre-write and checks `statfs` / `GetDiskFreeSpaceExW` `free_bytes >= max(512 MiB, 10% volume)`, shedding excess uploads cleanly with `HTTP 507 staging_quota_exceeded` so SQLite `WAL` commits are never starved.
   - Upon `expires_at_ms`, `DELETE /v1/files/{id}`, or non-held offboarding (`FEAT-074`), `ttl.Cleaner` shreds `FileDEK`, deletes local/VPC chunks, invokes upstream `DELETE` via `BlindHostCredentialBroker`, transitions to `SHREDDED_DELETED`, and appends a `JCS` audit event.

### 2.2 Async `/v1/batches`, Background `/v1/responses` & Incurred-Usage `BATCH_ESCROW` (`FEAT-125`, `LC-06`, `BRULE-018`)

- **Supported Wire Endpoints:** `POST/GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`, `POST/GET /v1/messages/batches`, Gemini batch equivalents, and `POST /v1/responses` (`"background": true` + `GET /v1/responses/{id}` + `POST /v1/responses/{id}/cancel`), bound to `bat_<26_base32>` (`AC-125-04`).
- **Pre-Dispatch & Durable `BATCH_ESCROW` (`ADR-CAND-22`, `AC-125-01`):**
  1. Rejects non-`READY` input files (`HTTP 422 file_not_ready`, `AC-125-04`), re-validates every JSONL item against target route capabilities & `BRULE-026` (`0` external bytes on violation), freezes `rate_card_version_id` (`BRULE-006`), and acquires a durable `budget_escrows` row (`esc_*`, `billing_period_ref_ms = now_ms`) **completely exempt from the `90s` interactive hold reaper** so multi-hour/24h jobs survive pod restarts (`AC-125-01`).
- **Idempotent Incurred-Usage Settlement Law (`BRULE-018`, `AC-125-02..06`):**
  - Terminal transition (`FINALIZING -> COMPLETED | FAILED | CANCELLED | EXPIRED`) executes under `SELECT ... FOR UPDATE` / serializable SQLite CAS (`settled_at_ms IS NULL`, guaranteeing `0` duplicate ledger rows under webhook + poller + restart races, `AC-125-05`):
    1. **Settles `100%` of Incurred Billable Work:** Debits `SETTLED_ACTUAL` across **all** items that consumed billable upstream compute — `succeeded_items` **PLUS** `billed_failed_items` **PLUS** `CONTINUED_POST_CANCEL` items that executed non-cancellably upstream after `POST .../cancel` (`AC-125-02, 03, 06`).
    2. **Never Releases Escrow Merely Due to Failure:** Escrow returns to `UnallocatedPool` **exclusively** for verifiably unexecuted zero-usage items (`unexecuted_items`, or `100%` `RELEASED_ABORTED` on pre-dispatch rejection). If an upstream batch fails/expires post-dispatch and omits item usage counters, Tanpopo retains/books conservative `SETTLED_UNRECONCILED` / `SETTLED_ESTIMATED` exposure pending reconciliation (`never settling USD 0`, `AC-125-05`).

### 2.3 Capability-Gated `/v1/realtime` (`ADR-CAND-23`, `FEAT-127`, `LC-08`, `BRULE-008`)

1. **Wire Separation of Handshake TTL vs Session Horizon (`POST /v1/realtime/sessions`, `rts_*`):**
   ```json
   {
     "id": "rts_01j9x8k2m4n6p8q0r2s4t6v8w0",
     "mode": "DIRECT_EPHEMERAL_BROKER",
     "connect_token_expires_at_ms": 1795916460000,
     "max_session_end_ms": 1795920000000,
     "max_session_end_enforced_by": "PROVIDER_HARD_CAP_ONLY",
     "escrow_id": "esc_01j9...",
     "client_secret": { "value": "ek_...", "expires_at": 1795916460 }
   }
   ```
   - **`connect_token_expires_at_ms`** (`10..60s`) bounds **only** the initial `CONNECT_TOKEN_ISSUED` WebRTC/WS handshake; it **never** terminates an already-connected session (`AC-127-04`).
   - **`max_session_end_ms`** bounds the established session (`enforced to the millisecond by Tanpopo Host in GOVERNED_BIDI_PROXY, by Gemini expire_time in Gemini constrained direct mode, or sized to OpenAI's 60m ceiling in OpenAI direct mode`).
2. **Deterministic `RealtimeCapabilityMatrix` Admission Gate (`AC-127-01, 03`):**
   - `mode == "DIRECT_EPHEMERAL_BROKER"` is rejected pre-egress with:
     - `HTTP 422 direct_broker_unsupported_by_provider` on AWS Bedrock Nova Sonic (or any SigV4/static-key provider).
     - `HTTP 422 direct_broker_cannot_enforce_inline_controls` / `403` whenever route/project/org policy requires inline `BRULE-026` frame DLP, VPC CIDR pinning, `< 5s` mid-call revocation/kill-switch, or synchronous frame metering (`AC-127-03`).
     - `HTTP 422 direct_broker_capability_insufficient` when policy mandates locked `model`/`instructions`/`tools`, single-use handshake (`uses == 1`), or hard cutoff `< 60m` on an adapter (`such as OpenAI client_secrets`) whose direct mode permits client `session.update` overrides (`AC-127-01`).
   - Elapsing `connect_token_expires_at_ms` without verified non-redemption proof **never** auto-releases `SESSION_ESCROW` to `0` (`retaining conservative SESSION_ESCROW / SETTLED_UNRECONCILED until authoritative usage or FEAT-043 reconciliation`, `AC-127-04`).
3. **`GOVERNED_BIDI_PROXY` (`WSS /v1/realtime`, `AC-127-02`):**
   - Dials upstream WS or AWS HTTP/2 `InvokeModelWithBidirectionalStream` (`AWS_SIGV4` EventStream) via `BlindHostCredentialBroker` + `SSRFGuardDialer` with `64 KiB` pooled ring buffers (`clear()` zeroized on close), blocks unauthorized client `session.update` mutations, enforces UTF-8 rune-safe text/transcript holdback (`failing closed 422 audio_dlp_gate_required if raw audio DLP is mandated without an in-boundary STT gate`), renews `SESSION_ESCROW` in rolling `30s` tranches (`DeltaReserve`), severs sockets in `< 1s` target (`< 5s` hard `NFR-003` `[HYPOTHESIS]`) on VKey revocation (`close 4401`) or budget exhaustion (`close 4429`), and emits `server.draining` + `resume_ticket` during rolling pod drains (`§1.3` of [`06-SPEC`](./06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md)).

### 2.4 Multimodal Images, Async Video, Speech/STT & Metered `/v1/ocr` (`FEAT-128, 129`, `BRULE-009, 018, 026`)

1. **Independent Modality Capability Grants (`AC-128-05`):** Virtual Keys and Policies gate `image_generation`, `image_edit`, `video_generation`, `audio_speech_tts`, `audio_transcription_stt`, and `document_ocr` independently (`missing grant fails closed pre-egress with HTTP 403 modality_forbidden and 0 pico-USD spend`).
2. **Image, Async Video (`media_async_jobs`) & Audio/TTS (`FEAT-128`, `AC-128-01..06`):**
   - `POST /v1/images/{generations,edits}` streams `> 64 KiB` masks/images via `StagingStore`/`blob.Store` (`<= 16 MiB` Wasm RAM), meters `image_count` + `image_pixels` resolution tiers, and attaches opt-in `X-Tanpopo-Synthetic-Provenance` headers (`EU AI Act Art. 50` `[REGULATORY_ASSUMPTION]`, `BRULE-035`).
   - `POST /v1/videos` (`+ GET /v1/videos/{id}, POST .../cancel, GET .../content`): holds durable `ESCROW_ACTIVE`, settles `video_duration_millis` across `COMPLETED`, mid-render `FAILED`, or non-cancellable continuation (`never releasing escrow to 0 on post-dispatch failure`, `AC-128-06`), and purges staged assets at `asset_expires_at_ms` (`LC-08 -> ASSET_TTL_EXPIRED`, `AC-128-02`).
   - `POST /v1/audio/speech` scans synthesis script text via `BRULE-026` pre-egress and meters exact `tts_utf8_chars` (`AC-128-03`). `POST /v1/audio/{transcriptions,translations}` streams audio out-of-sandbox, enforces binary trust-boundary policy (`failing closed 422/403 with 0 outbound bytes if route requires pre-egress PII blocking toward an untrusted non-BAA/non-local endpoint`, `AC-128-04`), applies post-STT PII redaction, and settles `audio_input_millis`.
3. **Per-Page Metered `/v1/ocr` (`FEAT-129`, `AC-129-01..04`):**
   - Enforces `max_ocr_pages_per_request` pre-dispatch (`HTTP 422 ocr_page_limit_exceeded` with `0` spend, `AC-129-02`), blocks remote `document_url` by default (`allow_remote_document_urls: false` → `HTTP 400 remote_document_url_disabled`, blocking `169.254.169.254` SSRF, `AC-129-03`), fails closed pre-egress on rasterized/scanned PDFs when `CONFIDENTIALITY_BLOCKING` is set without an in-boundary OCR engine (`AC-129-04`), redacts extracted Markdown/JSON layout blocks post-OCR, and settles `document_pages * (base_page_rate_picos + schema_annotation_rate_picos)` (`AC-129-01`).

---

## 3. Encrypted Threads, Context Compaction, Vector Fence & Governed RAG (`DOM-22`, `FEAT-130..133`)

### 3.1 Stateless Default vs Project-DEK `/v1/conversations` Threads (`FEAT-130`, `DEC-CAND-06=A`, `BRULE-002`)

1. **`STATELESS_DEFAULT` (`AC-130-01`):** Persists `0` prompt/response bytes; any request supplying `previous_response_id`, `conversation` / `conversation_id`, or stateful thread references rejects pre-egress with **`HTTP 400 stateful_thread_disabled`** (`0` silent history dropping).
2. **`GATEWAY_ENCRYPTED_THREADS` (`conversation_threads` `cnv_*` + `conversation_items`, `AC-130-02, 03`):**
   - Seals each turn via `cipher.NewGCMWithRandomNonce` under `Project DEK` with `AAD = "tanpopo:v1:thread:" + org_id + ":" + project_id + ":" + thread_id + ":" + turn_seq` (`0` plaintext bytes in SQL), enforcing upstream `"store": false` under ZDR and enabling seamless Turn-2 failover (`e.g., OpenAI 503 -> Azure`) with full hydrated context (`rejecting incompatible cross-vendor opaque reasoning signatures with HTTP 400 cross_vendor_signature_incompatible` unless `/compact` strips/summarizes them explicitly).
   - Non-owner VKey probes return non-disclosing `HTTP 404` (`BRULE-030`), and `FEAT-135` `psu_*` erasure or `FEAT-074` `Project DEK` shredding permanently destroys matching threads (`AC-130-03`).

### 3.2 Pre-Flight Token Counting, Context-Overflow Guards & Trajectory `/compact` (`FEAT-131`, `BRULE-042`)

- **Endpoints & Bulkhead (`AC-131-01, 03`):** Exposes `POST /v1/messages/count_tokens`, `POST /v1/responses/input_tokens`, `POST /v1beta/models/{model}:countTokens`, and `POST /v1/tokens/count`, gated by dedicated per-project `count_tokens_rpm_limit` (`shedding floods with HTTP 429 + Retry-After without starving inference quotas`, `AC-131-03`), running `BRULE-026` pre-egress checks whenever upstream vendor tokenizers are called, and returning `input_tokens`, `rate_tier_cliff_crossed`, and `projected_cost_pico_str` / `projected_cost_micros`.
- **Context-Overflow Policies & Safe `/v1/responses/compact` (`AC-131-01, 02`):**
  1. `FAIL_CLOSED_400` (`default`): rejects oversized contexts pre-egress with `HTTP 400 context_length_exceeded` (`0` silent middle-message truncation, `AC-131-02`).
  2. `EXPLICIT_COMPACT`: prunes oldest non-pinned turns atomically (`never splitting tool_use / tool_result pairs, never dropping mandatory system preambles FEAT-089, and preserving active-turn reasoning signatures`), setting response header `X-Tanpopo-Context-Compacted: true`.
  3. `FALLBACK_LONG_CONTEXT_MODEL`: re-runs `Resolver` Step 4 requiring `context_window >= token_count`.

### 3.3 Vector-Space Equivalence Fence (`FEAT-132`) & Governed RAG Connectors (`FEAT-133`, `BRULE-042, 043`)

1. **Embedding Vector-Space Equivalence Fence (`FEAT-132`, `AC-132-01..03`):**
   - Every embedding `model_deployments` entry declares `(embedding_family, dimensions, normalization, output_dtype)`. Saving a `RoutePolicy` whose primary and fallback targets differ in any of those `4` fields fails closed with **`HTTP 422 incompatible_embedding_space`** (`blocking e.g. OpenAI text-embedding-3-large 1536d -> Cohere embed-v4 1536d`, `AC-132-02`, while permitting OpenAI <-> Azure Foundry identical weights, `AC-132-01`). Runtime requests passing mismatched Matryoshka `dimensions` fail pre-egress with `HTTP 400 invalid_embedding_dimensions` (`AC-132-03`). Fixes `chat_completions.go:1174` so `'rerank'` VKey capabilities authorize `/v1/rerank` across Cohere v2, Bedrock, Vertex, Azure, and TEI (`AC-132-01`).
2. **Four-Gate Governed RAG `CONTEXT_TRANSFORMER` (`FEAT-133`, `AC-133-01..03`, `REJ-006`):**
   - Zero unencrypted corpus vectors are stored inside Tanpopo Core. Bound `rag_knowledge_sources` execute:
     1. **Pre-Egress Query Scrub (`BRULE-026` + `FEAT-136`):** Scans/tokenizes user search queries *before* embedding or vector-DB egress (`0` bytes sent to Qdrant/pgvector/OpenSearch on secret block, `AC-133-01`).
     2. **Bounded Caller-ACL Subrequests:** Enforces `max_subrequests <= 2` and `timeout_ms <= 100 ms` (`[HYPOTHESIS]` default; aborting stalls/3rd call with `HTTP 503` on `STRICT_GROUNDING`, `AC-133-03`) via `BlindHostCredentialBroker` + `SSRFGuardDialer` + mandatory caller principal/group ACL filter predicates.
     3. **Pre-Splice Indirect-Injection Gate:** Scans retrieved chunks via `FEAT-057` + `FEAT-055` before prompt splicing (`blocking poisoned chunks with HTTP 400 rag_indirect_injection_blocked`, `AC-133-02`).
     4. **Provenance & Enriched Phase-1 Hold:** Attaches `X-Tanpopo-RAG-Provenance` (`source_id`, `doc_uri_sha256`, `chunk_id`, `score_bps`; `0` chunk text in `request_traces_meta`) and computes Phase-1 `Uint128Pico` budget pre-hold over query embedding + enriched prompt tokens (`AC-133-01`).

---

## 4. `HPKE` Debug Capsules, `< 15s` `psu_*` Salt-Shredding, Reversible PII, `5D` `WORM` Holds & `Mode E` Sovereign Cells (`DOM-23`, `FEAT-134..138`)

### 4.1 Dual-Suite `RFC 9180 HPKE` (`GOFIPS140=v1.0.0`) Failure Flight Recorder (`FEAT-134`, `LC-13`, `DEC-CAND-13=A`)

1. **Disabled-by-Default & Cryptographic Suite Selection (`hpke_debug_capsules`, `AC-134-01, 02`):**
   - Disabled by default (`BRULE-025`). When armed (`capsule_ttl_hours <= 72`; `> 72h` rejected with `HTTP 422 capsule_ttl_exceeds_hard_cap`, `AC-134-02`), payloads are scrubbed by `BlindHostCredentialBroker` (`+ FEAT-136 PII placeholders if active`, `AC-136-03`) and sealed immediately in RAM (`clear(plaintext)` zeroized before DB write):
     - **Standard & `GOFIPS140=v1.0.0` (`GODEBUG=fips140=on`) Primary Mode:** Go `1.26` stdlib `crypto/hpke` (`RFC 9180`) using **`DHKEM(P-256, HKDF-SHA256)`** or PQ-hybrid **`MLKEM768-P256`** + `HKDF-SHA256` + `AES-256-GCM` (`X25519` prohibited for FIPS parity) to the offline Project Triage Public Key (`undecryptable by Master KEK, Org DEK, Project DEK, or DBAs`, `AC-134-01`).
     - **Strict `GODEBUG=fips140=only` Mode:** Automatically uses one-shot **`ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce`** (`FIPS_ONLY_ECDH_P256_GCM`) because `RFC 9180` XOR sequence nonces are disallowed in `fips140=only`.
     - **Optional Four-Eyes Vault Session:** Requires `proposer != approver` (`BRULE-031`), hard cap `<= 1h` (`> 1h` rejected `422`), persistent Console warning banner, and `audit_events` logging on every read/export.
   - **Honest Threat-Model Disclosure (`BRULE-025, 035`):** UI and docs explicitly state that stored capsules protect data at rest against DB/backup/KEK compromise, **never** against active host-RAM compromise at capture time.

### 4.2 `< 15s` `GDPR` Subject `psu_*` Salt-Shredding (`FEAT-135`, `NFR-007`) & Ephemeral Reversible PII (`FEAT-136`)

1. **Per-Subject Keyed HMAC Pseudonymization & Salt-Shredding (`FEAT-135`, `AC-135-01..03`):**
   - `audit_events`, `usage_settlements`, `request_traces_meta`, and exports store `psu_<32_hex> = "psu_" + hex(HMAC_SHA256(subject_salt, canonical_subject_id))[0:32]` (`0` raw emails/employee IDs).
   - `DELETE /admin/v1/privacy/subjects/{subjectId}` checks `legal_hold_custodians` (`LC-12`):
     - For every non-held `(org_id, project_id)`, executes the `ADR-CAND-27` 3-step commit (`appending SUBJECT_SALT_ERASED to TombstoneWitnessPort + WitnessTipAnchorPort`, `AC-135-03`), deletes `subject_privacy_salts`, shreds `conversation_threads`, `hpke_debug_capsules` (`AC-134-03`), caches, and subject VKeys/streams (`< 15s` target `[HYPOTHESIS]`, `NFR-007`), leaving `100%` of `VerifyAuditChain` hashes and `Uint128Pico` financial totals unchanged, and returns an `Ed25519`-signed `ErasureReceipt` (`AC-135-01`).
     - If `(org_id, project_id, psu_*)` is covered by an active `DUAL_CUSTODY_ACTIVE` hold (`[REGULATORY_ASSUMPTION]`), **only** that held slice defers (`HTTP 409 subject_under_legal_hold` citing `matter_id`) while unrelated subjects (`e.g., Carol`) shred immediately and orthogonal `SCIM` suspension/revocation of the held subject proceeds unimpeded (`AC-135-02`, `BRULE-033`).
2. **Regional PII Classification & Ephemeral RAM-Only Reversible Tokenization (`FEAT-136`, `AC-136-01..03`):**
   - `data_classification_policies` configures jurisdiction detectors (`IBAN`, `SSN`, `Fiscal Code`, `NHS`, `MyNumber`, optional local Tier-3 `GLiNER` NER). Under `REVERSIBLE_TOKENIZE_RAM`, detected spans map in a request-scoped Go `map[string]string` (`0` SQL/Valkey/disk writes; `clear()` on request defer) to coreference-preserving `<PERSON_01>`, `<IBAN_01>` tokens **before** external guardrails, semantic cache, RAG, debug capsules, or LLM egress.
   - Streaming response & tool-argument rehydration uses a `32`-byte UTF-8 rune-safe state machine handling `1`-byte split SSE chunks (`"<"`, `"PER"`, `"SON_01>"` -> `"Maria Rossi"`) while passing unknown/hallucinated `<PERSON_99>` tokens through untouched (`AC-136-01`). Mandatory detector/sidecar failure aborts pre-egress with `HTTP 503 guardrail_unavailable` (`0` external bytes sent, `AC-136-02`), and Console/docs disclose that unmasked surrounding semantic context is still transmitted (`BRULE-035`).

### 4.3 Five-Dimension Scoped `WORM` Legal-Hold Adapter & Matter-HPKE Dual Custody (`FEAT-137`, `ADR-CAND-24`, `LC-12`)

- **Five Mandatory Scope Dimensions (`legal_hold_matters` `lhm_*` + `legal_hold_custodians`, `[REGULATORY_ASSUMPTION]`):** (1) `matter_external_ref` + `legal_citation_note`, (2) explicit `custodian_pseudonym` list (`or explicit ALL_IN_PROJECT`), (3) explicit `scoped_project_ids_jcs`, (4) explicit `scoped_record_classes_jcs` (`AUDIT_EVENTS`, `USAGE_SETTLEMENTS`, `TRACE_METADATA`, `CONFIG_REVISIONS`, `DEBUG_CAPSULES`, `PROMPT_VERSIONS`), and (5) bounded `[window_from_ms, window_to_ms]` + `periodic_review_due_at_ms`.
- **Dual-Custody Signatures & Matter-`HPKE` Decoupling (`AC-137-01..03`, `BRULE-031, 033`):**
  - Both placement (`"tanpopo:legal-hold-place:v1\x00" || JCS(Scope)`) and release (`"tanpopo:legal-hold-release:v1\x00" || JCS(Release)`) require **two distinct principals (`proposer_principal_id != approver_principal_id`)**; unilateral lift returns `HTTP 403 dual_custody_approval_required` / `202 RELEASE_PENDING_SECOND_APPROVER` (`AC-137-03`).
  - Covered records seal via `DHKEM(P-256)` / `MLKEM768-P256` (`or FIPS_ONLY_ECDH_P256_GCM`) to offline `matter_hpke_public_key_b64` (`undecryptable by Master KEK / Org DEK / Project DEK`, `AC-137-01`) and stream to `WormArchivePort` (`S3/GCS/Azure Object Lock` or `.tpworm` chained directory), decoupling held evidence from operational `DEK`s so non-held projects/orgs can offboard (`OFFBOARDING_SCOPED_HOLD_RETAINED`). Under `enforcement_mode = 'FAIL_CLOSED_STRICT'`, `WORM` sink `5xx`/unavailability blocks completion delivery with `HTTP 503 compliance_archive_unavailable` + `CRITICAL` alert (`AC-137-02`).

### 4.4 `Mode E` Sovereign Regional Cells & `TENS-T03-01` Partition Budget Conservation (`FEAT-138`, `ADR-CAND-22`, `NFR-008`)

1. **Jurisdiction-Pinned Regional Data-Plane Cells (`regional_cells` `cel_*`, `AC-138-01..03`):**
   - Each cell (`e.g., cell_eu, cell_us, cell_apac`) operates its own regional DB, Valkey, `StagingStore`, and regional KMS `DEK`s, replicating **`0` prompts, `0` `request_traces_meta` rows, and `0` `hpke_debug_capsules` across borders** (`exporting watermarked anonymized hourly Uint128Pico rollups only`, `BR-138-02`) and rejecting downgraded `ConfigSnapshot` epochs (`epoch < applied_snapshot_epoch`, `AC-138-03`).
2. **Mathematically Conserved Regional Envelopes & `>= 4h` Autonomous WAN Partition (`TENS-T03-01`):**
   - `PUT /admin/v1/budgets/{id}/regional-envelopes` allocates `holder_kind = 'REGIONAL_CELL'` rows in `budget_lease_allocations` enforcing:
     $$\sum_{c \in \text{Cells}} \text{GrantedPicos}(L, c) + \text{UnallocatedReservePicos}(L) \le \text{HardCapPicos}(L)$$
     Allocations summing `> 100%` fail closed with **`HTTP 422 envelope_conservation_violated`** (`AC-138-03`).
   - During a `>= 4h` WAN partition from the central Enterprise Control Plane (`state = 'WAN_PARTITIONED_AUTONOMOUS'`, `NFR-008`), each cell serves `100%` of compliant local traffic from its signed regional snapshot and pre-allocated regional budget slice (`AC-138-01`).
   - **`TENS-T03-01` CAP Trade-Off Invariant:** If a partitioned cell exhausts its local regional lease slice while the central CP is unreachable to rebalance `UnallocatedReservePicos`, the cell **deterministically fails closed with `HTTP 429 budget_partition_lease_exhausted`** (`alias detail: regional_budget_exhausted`, `retryable: true`) rather than risking even `1 pico-USD` (`0 micro-USD`) global hard-cap overrun (`AC-138-02`), reconciling watermarked `rollup_watermarks` idempotently (`0` double-counting) once WAN connectivity heals.

---

## 5. Authoritative Feature, Requirement (`BR-*`), Rule (`BRULE-*`) & Acceptance Criteria (`AC-*`) Conformance Matrix (`DOM-21 .. DOM-23`)

| Feature ID & Domain | Lifecycle | Authoritative `BR-*` IDs | Enforced `BRULE-*` IDs | Verified By `AC-*` IDs (`POS` & `NEG`) |
|---|---|---|---|---|
| **`FEAT-125`** (`DOM-21` — Async `/v1/batches`, Background `/v1/responses` & `BATCH_ESCROW`) | `LC-06` | `BR-125-01`, `BR-125-02`, `BR-125-03` | `BRULE-001`, `BRULE-002`, `BRULE-006`, `BRULE-009`, `BRULE-010`, `BRULE-011`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-026`, `BRULE-028`, `BRULE-030`, `BRULE-048` | `AC-125-01`, `AC-125-02`, `AC-125-03`, `AC-125-04`, `AC-125-05`, `AC-125-06` |
| **`FEAT-126`** (`DOM-21` — `64 KiB` + `4 KiB`-Overlap Encrypted `/v1/files` `StagingStore`) | `LC-07` | `BR-126-01`, `BR-126-02`, `BR-126-03` | `BRULE-002`, `BRULE-009`, `BRULE-010`, `BRULE-013`, `BRULE-026`, `BRULE-030`, `BRULE-033`, `BRULE-044`, `BRULE-048` | `AC-126-01`, `AC-126-02`, `AC-126-03`, `AC-126-04` |
| **`FEAT-127`** (`DOM-21` — Capability-Gated `/v1/realtime`: `DIRECT_EPHEMERAL_BROKER` vs `GOVERNED_BIDI_PROXY`) | `LC-08` | `BR-127-01`, `BR-127-02`, `BR-127-03` | `BRULE-001`, `BRULE-003`, `BRULE-008`, `BRULE-009`, `BRULE-013`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-026`, `BRULE-028`, `BRULE-029`, `BRULE-044` | `AC-127-01`, `AC-127-02`, `AC-127-03`, `AC-127-04` |
| **`FEAT-128`** (`DOM-21` — Multimodal Images, Async Video, TTS & Audio STT Endpoints) | `LC-08` | `BR-128-01`, `BR-128-02`, `BR-128-03`, `BR-128-04` | `BRULE-001`, `BRULE-006`, `BRULE-007`, `BRULE-009`, `BRULE-010`, `BRULE-013`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-026`, `BRULE-027`, `BRULE-029`, `BRULE-030`, `BRULE-035`, `BRULE-044` | `AC-128-01`, `AC-128-02`, `AC-128-03`, `AC-128-04`, `AC-128-05`, `AC-128-06` |
| **`FEAT-129`** (`DOM-21` — Per-Page Metered Document `/v1/ocr` & Layout Extraction) | `LC-05` | `BR-129-01`, `BR-129-02` | `BRULE-001`, `BRULE-007`, `BRULE-009`, `BRULE-010`, `BRULE-013`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-026`, `BRULE-044` | `AC-129-01`, `AC-129-02`, `AC-129-03`, `AC-129-04` |
| **`FEAT-130`** (`DOM-22` — Stateless Default & Opt-In Project-DEK `/v1/conversations` Threads) | `LC-10` | `BR-130-01`, `BR-130-02` | `BRULE-002`, `BRULE-001`, `BRULE-014`, `BRULE-029`, `BRULE-030`, `BRULE-033`, `BRULE-042` | `AC-130-01`, `AC-130-02`, `AC-130-03` |
| **`FEAT-131`** (`DOM-22` — Pre-Flight Token Counting, Context-Overflow Policy & `/compact`) | `LC-03` | `BR-131-01`, `BR-131-02` | `BRULE-042`, `BRULE-001`, `BRULE-016`, `BRULE-017`, `BRULE-018`, `BRULE-025`, `BRULE-026`, `BRULE-036` | `AC-131-01`, `AC-131-02`, `AC-131-03` |
| **`FEAT-132`** (`DOM-22` — Vector-Space Equivalence Fence & Multi-Provider Embeddings/Rerank) | `LC-03` | `BR-132-01`, `BR-132-02` | `BRULE-042`, `BRULE-001`, `BRULE-012`, `BRULE-013`, `BRULE-017`, `BRULE-025` | `AC-132-01`, `AC-132-02`, `AC-132-03` |
| **`FEAT-133`** (`DOM-22` — BlindBroker-Mediated Governed RAG `CONTEXT_TRANSFORMER` Connectors) | `LC-18` | `BR-133-01`, `BR-133-02` | `BRULE-043`, `BRULE-019`, `BRULE-025`, `BRULE-026`, `BRULE-029`, `BRULE-036`, `BRULE-044`, `BRULE-047` | `AC-133-01`, `AC-133-02`, `AC-133-03` |
| **`FEAT-134`** (`DOM-23` — Recipient-Key `RFC 9180 HPKE` Failure Flight Recorder) | `LC-13` | `BR-134-01`, `BR-134-02`, `BR-134-03` | `BRULE-025`, `BRULE-031`, `BRULE-033`, `BRULE-035`, `BRULE-054` | `AC-134-01`, `AC-134-02`, `AC-134-03` |
| **`FEAT-135`** (`DOM-23` — `GDPR Art. 17` `psu_*` Pseudonymization & `< 15s` Salt-Shredding) | `LC-10` | `BR-135-01`, `BR-135-02`, `BR-135-03` | `BRULE-033`, `BRULE-025`, `BRULE-028`, `BRULE-031`, `BRULE-035`, `BRULE-053`, `BRULE-055` | `AC-135-01`, `AC-135-02`, `AC-135-03` |
| **`FEAT-136`** (`DOM-23` — Regional PII Classification & Ephemeral RAM Reversible Tokenization) | `LC-03` | `BR-136-01`, `BR-136-02`, `BR-136-03` | `BRULE-026`, `BRULE-027`, `BRULE-025`, `BRULE-029`, `BRULE-035` | `AC-136-01`, `AC-136-02`, `AC-136-03` |
| **`FEAT-137`** (`DOM-23` — `5D` Scoped `WORM` Legal-Hold Adapter & Matter-HPKE Dual Custody) | `LC-12` | `BR-137-01`, `BR-137-02`, `BR-137-03` | `BRULE-033`, `BRULE-031`, `BRULE-025`, `BRULE-035`, `BRULE-048`, `BRULE-054` | `AC-137-01`, `AC-137-02`, `AC-137-03` |
| **`FEAT-138`** (`DOM-23` — `Mode E` Sovereign Regional Cells & `>= 4h` Conserved Partition Leases) | `LC-21` | `BR-138-01`, `BR-138-02`, `BR-138-03` | `BRULE-058`, `BRULE-017`, `BRULE-019`, `BRULE-020`, `BRULE-025`, `BRULE-029`, `BRULE-034` | `AC-138-01`, `AC-138-02`, `AC-138-03` |
