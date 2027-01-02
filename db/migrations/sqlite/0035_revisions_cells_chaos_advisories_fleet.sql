-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0051 Step 8 (SQLite 0035) — revisions_cells_chaos_advisories_fleet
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

ALTER TABLE cluster_nodes RENAME TO _cluster_nodes_legacy_0035;
-- [114/129] (G8 | RC9) cluster_nodes — Cluster node quorum, KEK ring inventory & STOPPED_TOMBSTONED lifecycle (RC9 0024 / PG 0004 + DOC-06 §1.2, FND-014, LC-21)
CREATE TABLE cluster_nodes (
    node_id                              TEXT NOT NULL CHECK (length(node_id) <= 128),
    role                                 TEXT NOT NULL CHECK (role IN ('all', 'control-plane', 'data-plane')),
    state                                TEXT NOT NULL DEFAULT 'READY_SERVING' CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST')),
    listen_addr                          TEXT NOT NULL DEFAULT '' CHECK (length(listen_addr) <= 128),
    admin_listen_addr                    TEXT CHECK (admin_listen_addr IS NULL OR (length(admin_listen_addr) <= 128)),
    tanpopo_version                      TEXT NOT NULL DEFAULT '' CHECK (length(tanpopo_version) <= 64),
    crypto_profile                       TEXT NOT NULL DEFAULT 'STANDARD_GO_STDLIB' CHECK (crypto_profile IN ('STANDARD_GO_STDLIB', 'GOFIPS140_V1_ON', 'GOFIPS140_V1_ONLY')),
    config_epoch                         INTEGER NOT NULL DEFAULT 0 CHECK (config_epoch >= 0),
    snapshot_age_ms                      INTEGER NOT NULL DEFAULT 0 CHECK (snapshot_age_ms >= 0),
    health                               TEXT NOT NULL DEFAULT 'unknown' CHECK (length(health) <= 24),
    storage_engine                       TEXT NOT NULL DEFAULT 'sqlite_wal' CHECK (length(storage_engine) <= 24),
    wal_bytes                            INTEGER NOT NULL DEFAULT 0 CHECK (wal_bytes >= 0),
    loaded_kek_ids_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(loaded_kek_ids_json)),
    valkey_status                        TEXT NOT NULL DEFAULT 'DISABLED_STANDALONE' CHECK (valkey_status IN ('DISABLED_STANDALONE', 'HEALTHY', 'DEGRADED_LOCAL_FALLBACK', 'DEGRADED_SQL_FALLBACK', 'DISCONNECTED')),
    valkey_checkpoint_lag_ms             INTEGER NOT NULL DEFAULT 0 CHECK (valkey_checkpoint_lag_ms >= 0),
    otlp_dropped_spans                   INTEGER NOT NULL DEFAULT 0 CHECK (otlp_dropped_spans >= 0),
    active_streams                       INTEGER NOT NULL DEFAULT 0 CHECK (active_streams >= 0),
    last_heartbeat_ms                    INTEGER NOT NULL DEFAULT 0 CHECK (last_heartbeat_ms >= 0),
    last_heartbeat_at_ms                 INTEGER NOT NULL DEFAULT 0 CHECK (last_heartbeat_at_ms >= 0),
    started_at_ms                        INTEGER NOT NULL,
    stopped_at_ms                        INTEGER,
    PRIMARY KEY (node_id)
) STRICT;
INSERT INTO cluster_nodes (node_id, role, listen_addr, config_epoch, snapshot_age_ms, health, storage_engine, wal_bytes, loaded_kek_ids_json, last_heartbeat_ms, started_at_ms)
SELECT node_id, role, listen_addr, config_epoch, snapshot_age_ms, health, storage_engine, wal_bytes, loaded_kek_ids_json, last_heartbeat_ms, started_at_ms
FROM _cluster_nodes_legacy_0035;
DROP TABLE _cluster_nodes_legacy_0035;
CREATE INDEX IF NOT EXISTS idx_cluster_nodes_heartbeat ON cluster_nodes (last_heartbeat_ms DESC);

-- [116/129] (G8 | SCEN-E) config_jcs_blobs — Secret-free content-addressed canonical RFC 8785 JCS configuration blobs (ADR-CAND-21, DOC-08 §1, BRULE-054)
CREATE TABLE config_jcs_blobs (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    payload_jcs_sha256                   TEXT NOT NULL CHECK (typeof(payload_jcs_sha256) = 'text' AND length(payload_jcs_sha256) = 64),
    schema_version                       INTEGER NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    entity_kind                          TEXT NOT NULL CHECK (length(entity_kind) <= 32),
    payload_jcs_json                     TEXT NOT NULL CHECK (json_valid(payload_jcs_json)),
    byte_length                          INTEGER NOT NULL CHECK (byte_length >= 1 AND byte_length <= 4194304),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, payload_jcs_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
CREATE TRIGGER trg_config_jcs_blobs_immutable
BEFORE UPDATE ON config_jcs_blobs
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'config_jcs_blobs_immutable');
END;
CREATE TRIGGER trg_config_jcs_blobs_immutable_del
BEFORE DELETE ON config_jcs_blobs
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'config_jcs_blobs_immutable');
END;

-- [117/129] (G8 | SCEN-E) config_entity_revisions — Append-only per-entity configuration revision lineage & non-resurrecting forward rollbacks (ADR-CAND-21, DOC-08 §1, LC-20)
CREATE TABLE config_entity_revisions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    entity_kind                          TEXT NOT NULL CHECK (entity_kind IN ('ORG_SETTINGS', 'EXTENSION_POLICY', 'PROVIDER_CONNECTION', 'LOGICAL_MODEL', 'MODEL_DEPLOYMENT', 'ROUTE', 'ABAC_POLICY', 'BUDGET_SPEC', 'RATE_BULKHEAD', 'GUARDRAIL_PIPELINE', 'MCP_SERVER', 'A2A_AGENT', 'PROMPT_TEMPLATE', 'PROMPT_ALIAS', 'NOTIFICATION_RULE', 'RETENTION_POLICY', 'REGIONAL_CELL_BINDING')),
    entity_id                            TEXT NOT NULL CHECK (length(entity_id) <= 64),
    rev_seq                              INTEGER NOT NULL CHECK (rev_seq >= 1),
    prev_rev_seq                         INTEGER,
    origin_surface                       TEXT NOT NULL CHECK (origin_surface IN ('CONSOLE', 'ADMIN_API', 'REMOTE_CLI', 'GITOPS_APPLY', 'FLEET_PROMOTE', 'SYSTEM_MIGRATION')),
    operation_kind                       TEXT NOT NULL CHECK (operation_kind IN ('CREATE', 'UPDATE', 'STATE_TRANSITION', 'ROLLBACK_FORWARD', 'RETIRE', 'DELETE_TOMBSTONE')),
    rollback_from_rev_seq                INTEGER,
    restored_target_rev_seq              INTEGER,
    rebind_warnings_jcs                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(rebind_warnings_jcs)),
    payload_jcs_sha256                   TEXT NOT NULL CHECK (typeof(payload_jcs_sha256) = 'text' AND length(payload_jcs_sha256) = 64),
    semantic_diff_jcs                    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(semantic_diff_jcs)),
    author_principal_id                  TEXT NOT NULL CHECK (length(author_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    change_request_id                    TEXT CHECK (change_request_id IS NULL OR (length(change_request_id) <= 40)),
    config_epoch                         INTEGER NOT NULL CHECK (config_epoch >= 1),
    etag                                 TEXT NOT NULL CHECK (length(etag) <= 128),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, entity_kind, entity_id, rev_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, payload_jcs_sha256) REFERENCES config_jcs_blobs(org_id, payload_jcs_sha256) ON DELETE RESTRICT,
    CHECK (prev_rev_seq IS NULL OR prev_rev_seq = rev_seq - 1)
) STRICT;
CREATE TRIGGER trg_config_revisions_immutable
BEFORE UPDATE ON config_entity_revisions
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'config_entity_revisions_immutable');
END;
CREATE TRIGGER trg_config_revisions_immutable_del
BEFORE DELETE ON config_entity_revisions
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'config_entity_revisions_immutable');
END;
CREATE INDEX IF NOT EXISTS idx_config_entity_rev_lookup ON config_entity_revisions (org_id, entity_kind, entity_id, rev_seq DESC);

-- [118/129] (G8 | SCEN-E) config_workspace_revisions — Multi-entity workspace checkpoint manifests for GitOps apply, .tpsol & .tppromote (ADR-CAND-21, DOC-08 §1, LC-20)
CREATE TABLE config_workspace_revisions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL DEFAULT '' CHECK (length(project_id) <= 40),
    workspace_seq                        INTEGER NOT NULL CHECK (workspace_seq >= 1),
    label                                TEXT NOT NULL CHECK (length(label) <= 128),
    origin_surface                       TEXT NOT NULL CHECK (length(origin_surface) <= 24),
    lockfile_sha256                      TEXT CHECK (lockfile_sha256 IS NULL OR (typeof(lockfile_sha256) = 'text' AND length(lockfile_sha256) = 64)),
    items_jcs_json                       TEXT NOT NULL CHECK (json_valid(items_jcs_json)),
    manifest_merkle_root                 TEXT NOT NULL CHECK (typeof(manifest_merkle_root) = 'text' AND length(manifest_merkle_root) = 64),
    what_if_receipt_jcs                  TEXT CHECK (what_if_receipt_jcs IS NULL OR json_valid(what_if_receipt_jcs)),
    author_principal_id                  TEXT NOT NULL CHECK (length(author_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, project_id, workspace_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
CREATE TRIGGER trg_config_workspace_revisions_immutable
BEFORE UPDATE ON config_workspace_revisions
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'config_workspace_revisions_immutable');
END;
CREATE TRIGGER trg_config_workspace_revisions_immutable_del
BEFORE DELETE ON config_workspace_revisions
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'config_workspace_revisions_immutable');
END;

-- [119/129] (G8 | SCEN-E) solution_pack_deployments — Declarative SOLUTION_PACK (#12 .tpsol) installation tracking (DOC-08 §1, FEAT-147, LC-20)
CREATE TABLE solution_pack_deployments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    pack_id                              TEXT NOT NULL CHECK (length(pack_id) <= 128),
    pack_version                         TEXT NOT NULL CHECK (length(pack_version) <= 48),
    pack_tree_sha256                     TEXT NOT NULL CHECK (typeof(pack_tree_sha256) = 'text' AND length(pack_tree_sha256) = 64),
    bound_variables_jcs                  TEXT NOT NULL CHECK (json_valid(bound_variables_jcs)),
    base_workspace_rev_id                TEXT NOT NULL CHECK (length(base_workspace_rev_id) <= 40),
    state                                TEXT NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'UPGRADE_PLANNED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV', 'REMOVED')),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (org_id, project_id, pack_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [120/129] (G8 | SCEN-E) regional_cells — Mode E Sovereign Regional Data-Plane Cells surviving >=4h WAN partition (DOC-07 §1, FEAT-138, NFR-008, LC-21)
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

-- [121/129] (G8 | SCEN-E) backup_verification_runs — Dual-engine backup, envelope-verify & isolated restore-drill receipts counted by tanpopo_count_kek_dependents (ADR-CAND-16, 27, DOC-08 §1)
CREATE TABLE backup_verification_runs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    storage_engine                       TEXT NOT NULL CHECK (storage_engine IN ('sqlite', 'postgres')),
    run_kind                             TEXT NOT NULL CHECK (run_kind IN ('BACKUP_CREATE', 'ENVELOPE_VERIFY', 'ISOLATED_RESTORE_DRILL')),
    backup_uri                           TEXT NOT NULL,
    manifest_sha256                      TEXT NOT NULL CHECK (typeof(manifest_sha256) = 'text' AND length(manifest_sha256) = 64),
    referenced_kek_ids_jcs               TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(referenced_kek_ids_jcs)),
    witness_seq_watermark                INTEGER NOT NULL CHECK (witness_seq_watermark >= 0),
    witness_anchor_mode                  TEXT NOT NULL CHECK (witness_anchor_mode IN ('DUAL_DOMAIN_WORM_AND_ANCHOR', 'MODE_A_LOCAL_NON_BYZANTINE_WITNESS')),
    achieved_rpo_ms                      INTEGER CHECK (achieved_rpo_ms IS NULL OR (achieved_rpo_ms >= 0)),
    achieved_rto_ms                      INTEGER CHECK (achieved_rto_ms IS NULL OR (achieved_rto_ms >= 0)),
    verdict                              TEXT NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    diagnostic_codes_jcs                 TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(diagnostic_codes_jcs)),
    signed_receipt_jcs_json              TEXT NOT NULL CHECK (json_valid(signed_receipt_jcs_json)),
    completed_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (id)
) STRICT;
CREATE TRIGGER trg_backup_verification_runs_immutable
BEFORE UPDATE ON backup_verification_runs
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'backup_verification_runs_immutable');
END;
CREATE TRIGGER trg_backup_verification_runs_immutable_del
BEFORE DELETE ON backup_verification_runs
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'backup_verification_runs_immutable');
END;

-- [122/129] (G8 | SCEN-E) chaos_drill_receipts — Hermetic zero-egress Chaos Studio drill receipts enforcing external_egress_bytes = 0 (DOC-08 §1, FEAT-141, BRULE-059)
CREATE TABLE chaos_drill_receipts (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    suite_name                           TEXT NOT NULL CHECK (length(suite_name) <= 64),
    isolated_drill_scope                 TEXT NOT NULL CHECK ((length(isolated_drill_scope) <= 128) AND (isolated_drill_scope GLOB '__tanpopo_drill_*')),
    external_egress_bytes                INTEGER NOT NULL DEFAULT 0 CHECK (external_egress_bytes = 0),
    verdict                              TEXT NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    signed_receipt_jcs_json              TEXT NOT NULL CHECK (json_valid(signed_receipt_jcs_json)),
    ed25519_sig_b64                      TEXT NOT NULL,
    executed_by_principal_id             TEXT NOT NULL CHECK (length(executed_by_principal_id) <= 40),
    completed_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (id),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;
CREATE TRIGGER trg_chaos_drill_receipts_immutable
BEFORE UPDATE ON chaos_drill_receipts
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'chaos_drill_receipts_immutable');
END;
CREATE TRIGGER trg_chaos_drill_receipts_immutable_del
BEFORE DELETE ON chaos_drill_receipts
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'chaos_drill_receipts_immutable');
END;

-- [123/129] (G8 | SCEN-E) incident_dossiers — Signed forensic incident dossiers with online vs cold-partition boundary honesty (DOC-08 §1, FEAT-142, LC-22)
CREATE TABLE incident_dossiers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    subject_entity_kind                  TEXT NOT NULL CHECK (length(subject_entity_kind) <= 32),
    subject_entity_id                    TEXT NOT NULL CHECK (length(subject_entity_id) <= 64),
    state                                TEXT NOT NULL CHECK (state IN ('DETECTED', 'CONTAINED', 'REMEDIATING', 'RECOVERY_VERIFIED', 'DOSSIER_SEALED')),
    coverage_status                      TEXT NOT NULL CHECK (coverage_status IN ('COMPLETE_ONLINE', 'PARTIAL_COLD_BOUNDARY')),
    earliest_online_partition_ms         INTEGER NOT NULL,
    matched_invocation_count             INTEGER NOT NULL DEFAULT 0 CHECK (matched_invocation_count >= 0),
    dossier_jcs_json                     TEXT NOT NULL CHECK (json_valid(dossier_jcs_json)),
    ed25519_sig_b64                      TEXT NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

-- [124/129] (G8 | SCEN-E) security_advisories — Signed OSV-compatible security advisories TANPOPO-SA-* (DOC-08 §1, FEAT-150, LC-22)
CREATE TABLE security_advisories (
    advisory_id                          TEXT NOT NULL CHECK (length(advisory_id) <= 48),
    severity                             TEXT NOT NULL CHECK (severity IN ('LOW', 'MEDIUM', 'VULNERABILITY_HIGH', 'CRITICAL_MALICIOUS')),
    affected_component_kind              TEXT NOT NULL CHECK (affected_component_kind IN ('CORE_BINARY', 'EXTENSION_TPKG', 'MODEL_PACK')),
    package_id                           TEXT NOT NULL CHECK (length(package_id) <= 128),
    affected_range_or_sha256             TEXT NOT NULL,
    fixed_version                        TEXT CHECK (fixed_version IS NULL OR (length(fixed_version) <= 48)),
    osv_payload_jcs_json                 TEXT NOT NULL CHECK (json_valid(osv_payload_jcs_json)),
    feed_expires_at_ms                   INTEGER NOT NULL,
    ingested_at_ms                       INTEGER NOT NULL,
    PRIMARY KEY (advisory_id)
) STRICT;

-- [125/129] (G8 | SCEN-E) fleet_spokes — Hub-side enrolled Fleet Spoke inventory & ack watermarks; 0 spoke secrets stored (ADR-CAND-26B, DOC-08 §1, FEAT-151, LC-22)
CREATE TABLE fleet_spokes (
    spoke_id                             TEXT NOT NULL CHECK (length(spoke_id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    environment_stage                    TEXT NOT NULL CHECK (environment_stage IN ('DEV', 'STAGING', 'PROD', 'AIRGAP')),
    connectivity_mode                    TEXT NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    spoke_ed25519_pub_b64                TEXT NOT NULL CHECK (length(spoke_ed25519_pub_b64) <= 128),
    expected_manifest_sha256             TEXT CHECK (expected_manifest_sha256 IS NULL OR (typeof(expected_manifest_sha256) = 'text' AND length(expected_manifest_sha256) = 64)),
    reported_manifest_sha256             TEXT CHECK (reported_manifest_sha256 IS NULL OR (typeof(reported_manifest_sha256) = 'text' AND length(reported_manifest_sha256) = 64)),
    last_heartbeat_at_ms                 INTEGER,
    heartbeat_sla_ms                     INTEGER NOT NULL DEFAULT 300000 CHECK (heartbeat_sla_ms >= 10000),
    issued_promote_seq                   INTEGER NOT NULL DEFAULT 0 CHECK (issued_promote_seq >= 0),
    acked_promote_seq                    INTEGER NOT NULL DEFAULT 0 CHECK (acked_promote_seq >= 0),
    issued_revoke_seq                    INTEGER NOT NULL DEFAULT 0 CHECK (issued_revoke_seq >= 0),
    acked_revoke_seq                     INTEGER NOT NULL DEFAULT 0 CHECK (acked_revoke_seq >= 0),
    state                                TEXT NOT NULL CHECK (state IN ('ENROLLED_HEALTHY', 'DRIFT_DETECTED', 'DELAYED_HEARTBEAT', 'OFFLINE_AIRGAPPED', 'DIRECTIVE_PENDING_ACK', 'DIRECTIVE_ACKED', 'IDENTITY_REVOKED')),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, spoke_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (typeof(spoke_ed25519_pub_b64) = 'text' AND length(spoke_ed25519_pub_b64) = 44 AND substr(spoke_ed25519_pub_b64, 44, 1) = '=' AND substr(spoke_ed25519_pub_b64, 43, 1) IN ('A', 'E', 'I', 'M', 'Q', 'U', 'Y', 'c', 'g', 'k', 'o', 's', 'w', '0', '4', '8') AND trim(substr(spoke_ed25519_pub_b64, 1, 42), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;
CREATE INDEX IF NOT EXISTS idx_fleet_spokes_org_state ON fleet_spokes (org_id, state, last_heartbeat_at_ms);

-- [126/129] (G8 | SCEN-E) fleet_spoke_binding — Spoke-side Hub trust roots, local constitution ceiling & anti-replay sequence state (ADR-CAND-26B, DOC-08 §1)
CREATE TABLE fleet_spoke_binding (
    fleet_id                             TEXT NOT NULL CHECK (length(fleet_id) <= 40),
    spoke_id                             TEXT NOT NULL CHECK (length(spoke_id) <= 40),
    connectivity_mode                    TEXT NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    hub_base_url                         TEXT,
    hub_trust_roots_jcs_json             TEXT NOT NULL CHECK (json_valid(hub_trust_roots_jcs_json)),
    spoke_identity_secret_id             TEXT NOT NULL CHECK (length(spoke_identity_secret_id) <= 40),
    local_constitution_jcs_json          TEXT NOT NULL CHECK (json_valid(local_constitution_jcs_json)),
    last_promote_seq                     INTEGER NOT NULL DEFAULT 0 CHECK (last_promote_seq >= 0),
    last_revoke_seq                      INTEGER NOT NULL DEFAULT 0 CHECK (last_revoke_seq >= 0),
    last_inventory_seq                   INTEGER NOT NULL DEFAULT 0 CHECK (last_inventory_seq >= 0),
    enrollment_state                     TEXT NOT NULL CHECK (enrollment_state IN ('ACTIVE', 'IDENTITY_REVOKED')),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (fleet_id)
) STRICT;

-- [127/129] (G8 | SCEN-E) fleet_promotions — Signed secret-free .tppromote staged environment promotion bundles (ADR-CAND-26B, DOC-08 §1, FEAT-152, LC-20)
CREATE TABLE fleet_promotions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    target_spoke_id                      TEXT NOT NULL CHECK (length(target_spoke_id) <= 40),
    source_stage                         TEXT NOT NULL CHECK (source_stage IN ('DEV', 'STAGING', 'PROD_CANARY')),
    target_stage                         TEXT NOT NULL CHECK (target_stage IN ('STAGING', 'PROD_CANARY', 'PROD', 'AIRGAP')),
    monotonic_seq                        INTEGER NOT NULL CHECK (monotonic_seq >= 1),
    workspace_manifest_sha256            TEXT NOT NULL CHECK (typeof(workspace_manifest_sha256) = 'text' AND length(workspace_manifest_sha256) = 64),
    slot_remappings_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(slot_remappings_jcs)),
    proposer_principal_id                TEXT NOT NULL CHECK (length(proposer_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    envelope_jcs_json                    TEXT NOT NULL CHECK (json_valid(envelope_jcs_json)),
    ed25519_sig_b64                      TEXT NOT NULL,
    state                                TEXT NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

-- [128/129] (G8 | SCEN-E) fleet_directives — Co-signed restrictive-only .tprevoke emergency fleet directives (ADR-CAND-26B, DOC-08 §1, FEAT-153, LC-22)
CREATE TABLE fleet_directives (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    target_spoke_id                      TEXT NOT NULL CHECK (length(target_spoke_id) <= 40),
    monotonic_seq                        INTEGER NOT NULL CHECK (monotonic_seq >= 1),
    directive_kind                       TEXT NOT NULL CHECK (directive_kind IN ('QUARANTINE_EXTENSION', 'BLOCK_PROVIDER_HOST', 'APPLY_FORBID_POLICY', 'IMPORT_ADVISORY_SA', 'LIFT_DIRECTIVE', 'REVOKE_SPOKE_ENROLLMENT')),
    payload_jcs_json                     TEXT NOT NULL CHECK (json_valid(payload_jcs_json)),
    cosignatures_jcs_json                TEXT NOT NULL CHECK (json_valid(cosignatures_jcs_json)),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [129/129] (G8 | SCEN-E) fleet_directive_watermarks — Persistent per-(fleet_id, spoke_id, stream_kind) anti-replay sequence watermarks (ADR-CAND-26B, DOC-08 §1)
CREATE TABLE fleet_directive_watermarks (
    fleet_id                             TEXT NOT NULL CHECK (length(fleet_id) <= 40),
    spoke_id                             TEXT NOT NULL CHECK (length(spoke_id) <= 40),
    stream_kind                          TEXT NOT NULL CHECK (stream_kind IN ('PROMOTE', 'REVOKE', 'INVENTORY')),
    last_applied_hub_epoch               INTEGER NOT NULL DEFAULT 0 CHECK (last_applied_hub_epoch >= 0),
    last_applied_seq                     INTEGER NOT NULL DEFAULT 0 CHECK (last_applied_seq >= 0),
    last_envelope_sha256                 TEXT NOT NULL CHECK (typeof(last_envelope_sha256) = 'text' AND length(last_envelope_sha256) = 64),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (fleet_id, spoke_id, stream_kind)
) STRICT;

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
