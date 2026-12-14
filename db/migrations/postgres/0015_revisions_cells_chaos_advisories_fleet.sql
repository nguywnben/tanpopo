-- =============================================================================
-- TP-IMP-0051 Step 8 (PostgreSQL 0015) — revisions_cells_chaos_advisories_fleet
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

-- Expand cluster_nodes to the DOC-09 target dictionary (+10 columns).
ALTER TABLE cluster_nodes ADD COLUMN state VARCHAR(32) NOT NULL DEFAULT 'READY_SERVING' CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST'));
ALTER TABLE cluster_nodes ADD COLUMN admin_listen_addr VARCHAR(128);
ALTER TABLE cluster_nodes ADD COLUMN tanpopo_version VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE cluster_nodes ADD COLUMN crypto_profile VARCHAR(32) NOT NULL DEFAULT 'STANDARD_GO_STDLIB' CHECK (crypto_profile IN ('STANDARD_GO_STDLIB', 'GOFIPS140_V1_ON', 'GOFIPS140_V1_ONLY'));
ALTER TABLE cluster_nodes ADD COLUMN valkey_status VARCHAR(32) NOT NULL DEFAULT 'DISABLED_STANDALONE' CHECK (valkey_status IN ('DISABLED_STANDALONE', 'HEALTHY', 'DEGRADED_LOCAL_FALLBACK', 'DEGRADED_SQL_FALLBACK', 'DISCONNECTED'));
ALTER TABLE cluster_nodes ADD COLUMN valkey_checkpoint_lag_ms BIGINT NOT NULL DEFAULT 0 CHECK (valkey_checkpoint_lag_ms >= 0);
ALTER TABLE cluster_nodes ADD COLUMN otlp_dropped_spans BIGINT NOT NULL DEFAULT 0 CHECK (otlp_dropped_spans >= 0);
ALTER TABLE cluster_nodes ADD COLUMN active_streams INTEGER NOT NULL DEFAULT 0 CHECK (active_streams >= 0);
ALTER TABLE cluster_nodes ADD COLUMN last_heartbeat_at_ms BIGINT NOT NULL DEFAULT 0 CHECK (last_heartbeat_at_ms >= 0);
ALTER TABLE cluster_nodes ADD COLUMN stopped_at_ms BIGINT;

-- New table config_jcs_blobs (target block, owner transfer guarded below).
-- [116/129] (G8 | SCEN-E | RLS=TENANT) config_jcs_blobs — Secret-free content-addressed canonical RFC 8785 JCS configuration blobs (ADR-CAND-21, DOC-08 §1, BRULE-054)
CREATE TABLE config_jcs_blobs (
    org_id                               VARCHAR(40) NOT NULL,
    payload_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(payload_jcs_sha256) = 64),
    schema_version                       INTEGER NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    entity_kind                          VARCHAR(32) NOT NULL,
    payload_jcs_json                     JSONB NOT NULL,
    byte_length                          INTEGER NOT NULL CHECK (byte_length >= 1 AND byte_length <= 4194304),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, payload_jcs_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);
CREATE TRIGGER trg_config_jcs_blobs_immutable
BEFORE UPDATE OR DELETE ON config_jcs_blobs
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

ALTER TABLE config_jcs_blobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE config_jcs_blobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON config_jcs_blobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON config_jcs_blobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE config_jcs_blobs FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE config_jcs_blobs TO tanpopo_cp_tenant_app;

-- New table config_entity_revisions (target block, owner transfer guarded below).
-- [117/129] (G8 | SCEN-E | RLS=TENANT) config_entity_revisions — Append-only per-entity configuration revision lineage & non-resurrecting forward rollbacks (ADR-CAND-21, DOC-08 §1, LC-20)
CREATE TABLE config_entity_revisions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    entity_kind                          VARCHAR(32) NOT NULL CHECK (entity_kind IN ('ORG_SETTINGS', 'EXTENSION_POLICY', 'PROVIDER_CONNECTION', 'LOGICAL_MODEL', 'MODEL_DEPLOYMENT', 'ROUTE', 'ABAC_POLICY', 'BUDGET_SPEC', 'RATE_BULKHEAD', 'GUARDRAIL_PIPELINE', 'MCP_SERVER', 'A2A_AGENT', 'PROMPT_TEMPLATE', 'PROMPT_ALIAS', 'NOTIFICATION_RULE', 'RETENTION_POLICY', 'REGIONAL_CELL_BINDING')),
    entity_id                            VARCHAR(64) NOT NULL,
    rev_seq                              BIGINT NOT NULL CHECK (rev_seq >= 1),
    prev_rev_seq                         BIGINT,
    origin_surface                       VARCHAR(24) NOT NULL CHECK (origin_surface IN ('CONSOLE', 'ADMIN_API', 'REMOTE_CLI', 'GITOPS_APPLY', 'FLEET_PROMOTE', 'SYSTEM_MIGRATION')),
    operation_kind                       VARCHAR(24) NOT NULL CHECK (operation_kind IN ('CREATE', 'UPDATE', 'STATE_TRANSITION', 'ROLLBACK_FORWARD', 'RETIRE', 'DELETE_TOMBSTONE')),
    rollback_from_rev_seq                BIGINT,
    restored_target_rev_seq              BIGINT,
    rebind_warnings_jcs                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    payload_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(payload_jcs_sha256) = 64),
    semantic_diff_jcs                    JSONB NOT NULL DEFAULT '{}'::jsonb,
    author_principal_id                  VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    change_request_id                    VARCHAR(40),
    config_epoch                         BIGINT NOT NULL CHECK (config_epoch >= 1),
    etag                                 VARCHAR(128) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, entity_kind, entity_id, rev_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, payload_jcs_sha256) REFERENCES config_jcs_blobs(org_id, payload_jcs_sha256) ON DELETE RESTRICT,
    CHECK (prev_rev_seq IS NULL OR prev_rev_seq = rev_seq - 1)
);
CREATE TRIGGER trg_config_revisions_immutable
BEFORE UPDATE OR DELETE ON config_entity_revisions
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

ALTER TABLE config_entity_revisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE config_entity_revisions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON config_entity_revisions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON config_entity_revisions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE config_entity_revisions FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE config_entity_revisions TO tanpopo_cp_tenant_app;

-- New table config_workspace_revisions (target block, owner transfer guarded below).
-- [118/129] (G8 | SCEN-E | RLS=TENANT) config_workspace_revisions — Multi-entity workspace checkpoint manifests for GitOps apply, .tpsol & .tppromote (ADR-CAND-21, DOC-08 §1, LC-20)
CREATE TABLE config_workspace_revisions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL DEFAULT '',
    workspace_seq                        BIGINT NOT NULL CHECK (workspace_seq >= 1),
    label                                VARCHAR(128) NOT NULL,
    origin_surface                       VARCHAR(24) NOT NULL,
    lockfile_sha256                      VARCHAR(64) CHECK (lockfile_sha256 IS NULL OR pg_catalog.length(lockfile_sha256) = 64),
    items_jcs_json                       JSONB NOT NULL,
    manifest_merkle_root                 VARCHAR(64) NOT NULL CHECK (pg_catalog.length(manifest_merkle_root) = 64),
    what_if_receipt_jcs                  JSONB,
    author_principal_id                  VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, project_id, workspace_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);
CREATE TRIGGER trg_config_workspace_revisions_immutable
BEFORE UPDATE OR DELETE ON config_workspace_revisions
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

ALTER TABLE config_workspace_revisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE config_workspace_revisions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON config_workspace_revisions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON config_workspace_revisions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE config_workspace_revisions FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE config_workspace_revisions TO tanpopo_cp_tenant_app;

-- New table solution_pack_deployments (target block, owner transfer guarded below).
-- [119/129] (G8 | SCEN-E | RLS=TENANT) solution_pack_deployments — Declarative SOLUTION_PACK (#12 .tpsol) installation tracking (DOC-08 §1, FEAT-147, LC-20)
CREATE TABLE solution_pack_deployments (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    pack_id                              VARCHAR(128) NOT NULL,
    pack_version                         VARCHAR(48) NOT NULL,
    pack_tree_sha256                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(pack_tree_sha256) = 64),
    bound_variables_jcs                  JSONB NOT NULL,
    base_workspace_rev_id                VARCHAR(40) NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'UPGRADE_PLANNED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV', 'REMOVED')),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (org_id, project_id, pack_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE solution_pack_deployments ENABLE ROW LEVEL SECURITY;
ALTER TABLE solution_pack_deployments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON solution_pack_deployments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON solution_pack_deployments FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE solution_pack_deployments FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE solution_pack_deployments TO tanpopo_cp_tenant_app;

-- New table regional_cells (target block, owner transfer guarded below).
-- [120/129] (G8 | SCEN-E | RLS=TENANT) regional_cells — Mode E Sovereign Regional Data-Plane Cells surviving >=4h WAN partition (DOC-07 §1, FEAT-138, NFR-008, LC-21)
CREATE TABLE regional_cells (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    region_code                          VARCHAR(32) NOT NULL,
    jurisdiction_zone                    VARCHAR(32) NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST')),
    applied_snapshot_epoch               BIGINT NOT NULL DEFAULT 0 CHECK (applied_snapshot_epoch >= 0),
    rollup_watermark_seq                 BIGINT NOT NULL DEFAULT 0 CHECK (rollup_watermark_seq >= 0),
    max_autonomous_window_ms             BIGINT NOT NULL DEFAULT 14400000 CHECK (max_autonomous_window_ms >= 3600000),
    last_cp_sync_at_ms                   BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE regional_cells ENABLE ROW LEVEL SECURITY;
ALTER TABLE regional_cells FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON regional_cells FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON regional_cells FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE regional_cells FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE regional_cells TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE regional_cells TO tanpopo_cp_tenant_app;

-- New table backup_verification_runs (target block, owner transfer guarded below).
-- [121/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) backup_verification_runs — Dual-engine backup, envelope-verify & isolated restore-drill receipts counted by tanpopo_count_kek_dependents (ADR-CAND-16, 27, DOC-08 §1)
CREATE TABLE backup_verification_runs (
    id                                   VARCHAR(40) NOT NULL,
    storage_engine                       VARCHAR(16) NOT NULL CHECK (storage_engine IN ('sqlite', 'postgres')),
    run_kind                             VARCHAR(32) NOT NULL CHECK (run_kind IN ('BACKUP_CREATE', 'ENVELOPE_VERIFY', 'ISOLATED_RESTORE_DRILL')),
    backup_uri                           TEXT NOT NULL,
    manifest_sha256                      VARCHAR(64) NOT NULL CHECK (pg_catalog.length(manifest_sha256) = 64),
    referenced_kek_ids_jcs               JSONB NOT NULL DEFAULT '[]'::jsonb,
    witness_seq_watermark                BIGINT NOT NULL CHECK (witness_seq_watermark >= 0),
    witness_anchor_mode                  VARCHAR(40) NOT NULL CHECK (witness_anchor_mode IN ('DUAL_DOMAIN_WORM_AND_ANCHOR', 'MODE_A_LOCAL_NON_BYZANTINE_WITNESS')),
    achieved_rpo_ms                      BIGINT CHECK (achieved_rpo_ms IS NULL OR (achieved_rpo_ms >= 0)),
    achieved_rto_ms                      BIGINT CHECK (achieved_rto_ms IS NULL OR (achieved_rto_ms >= 0)),
    verdict                              VARCHAR(16) NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    diagnostic_codes_jcs                 JSONB NOT NULL DEFAULT '[]'::jsonb,
    signed_receipt_jcs_json              JSONB NOT NULL,
    completed_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (id)
);
CREATE TRIGGER trg_backup_verification_runs_immutable
BEFORE UPDATE OR DELETE ON backup_verification_runs
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

REVOKE ALL ON TABLE backup_verification_runs FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE backup_verification_runs TO tanpopo_cp_ops_app;

-- New table chaos_drill_receipts (target block, owner transfer guarded below).
-- [122/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) chaos_drill_receipts — Hermetic zero-egress Chaos Studio drill receipts enforcing external_egress_bytes = 0 (DOC-08 §1, FEAT-141, BRULE-059)
CREATE TABLE chaos_drill_receipts (
    id                                   VARCHAR(40) NOT NULL,
    suite_name                           VARCHAR(64) NOT NULL,
    isolated_drill_scope                 VARCHAR(128) NOT NULL CHECK (isolated_drill_scope LIKE '__tanpopo_drill_%'),
    external_egress_bytes                BIGINT NOT NULL DEFAULT 0 CHECK (external_egress_bytes = 0),
    verdict                              VARCHAR(16) NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    signed_receipt_jcs_json              JSONB NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    executed_by_principal_id             VARCHAR(40) NOT NULL,
    completed_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (id),
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
CREATE TRIGGER trg_chaos_drill_receipts_immutable
BEFORE UPDATE OR DELETE ON chaos_drill_receipts
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

REVOKE ALL ON TABLE chaos_drill_receipts FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE chaos_drill_receipts TO tanpopo_cp_ops_app;

-- New table incident_dossiers (target block, owner transfer guarded below).
-- [123/129] (G8 | SCEN-E | RLS=TENANT) incident_dossiers — Signed forensic incident dossiers with online vs cold-partition boundary honesty (DOC-08 §1, FEAT-142, LC-22)
CREATE TABLE incident_dossiers (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    subject_entity_kind                  VARCHAR(32) NOT NULL,
    subject_entity_id                    VARCHAR(64) NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('DETECTED', 'CONTAINED', 'REMEDIATING', 'RECOVERY_VERIFIED', 'DOSSIER_SEALED')),
    coverage_status                      VARCHAR(32) NOT NULL CHECK (coverage_status IN ('COMPLETE_ONLINE', 'PARTIAL_COLD_BOUNDARY')),
    earliest_online_partition_ms         BIGINT NOT NULL,
    matched_invocation_count             BIGINT NOT NULL DEFAULT 0 CHECK (matched_invocation_count >= 0),
    dossier_jcs_json                     JSONB NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);

ALTER TABLE incident_dossiers ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_dossiers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON incident_dossiers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON incident_dossiers FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE incident_dossiers FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE incident_dossiers TO tanpopo_cp_tenant_app;

-- New table security_advisories (target block, owner transfer guarded below).
-- [124/129] (G8 | SCEN-E | RLS=GLOBAL_RO_CAT) security_advisories — Signed OSV-compatible security advisories TANPOPO-SA-* (DOC-08 §1, FEAT-150, LC-22)
CREATE TABLE security_advisories (
    advisory_id                          VARCHAR(48) NOT NULL,
    severity                             VARCHAR(32) NOT NULL CHECK (severity IN ('LOW', 'MEDIUM', 'VULNERABILITY_HIGH', 'CRITICAL_MALICIOUS')),
    affected_component_kind              VARCHAR(24) NOT NULL CHECK (affected_component_kind IN ('CORE_BINARY', 'EXTENSION_TPKG', 'MODEL_PACK')),
    package_id                           VARCHAR(128) NOT NULL,
    affected_range_or_sha256             TEXT NOT NULL,
    fixed_version                        VARCHAR(48),
    osv_payload_jcs_json                 JSONB NOT NULL,
    feed_expires_at_ms                   BIGINT NOT NULL,
    ingested_at_ms                       BIGINT NOT NULL,
    PRIMARY KEY (advisory_id)
);

REVOKE ALL ON TABLE security_advisories FROM PUBLIC;
GRANT SELECT ON TABLE security_advisories TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE security_advisories TO tanpopo_cp_ops_app;

-- New table fleet_spokes (target block, owner transfer guarded below).
-- [125/129] (G8 | SCEN-E | RLS=TENANT) fleet_spokes — Hub-side enrolled Fleet Spoke inventory & ack watermarks; 0 spoke secrets stored (ADR-CAND-26B, DOC-08 §1, FEAT-151, LC-22)
CREATE TABLE fleet_spokes (
    spoke_id                             VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    environment_stage                    VARCHAR(24) NOT NULL CHECK (environment_stage IN ('DEV', 'STAGING', 'PROD', 'AIRGAP')),
    connectivity_mode                    VARCHAR(24) NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    spoke_ed25519_pub_b64                VARCHAR(128) NOT NULL,
    expected_manifest_sha256             VARCHAR(64) CHECK (expected_manifest_sha256 IS NULL OR pg_catalog.length(expected_manifest_sha256) = 64),
    reported_manifest_sha256             VARCHAR(64) CHECK (reported_manifest_sha256 IS NULL OR pg_catalog.length(reported_manifest_sha256) = 64),
    last_heartbeat_at_ms                 BIGINT,
    heartbeat_sla_ms                     BIGINT NOT NULL DEFAULT 300000 CHECK (heartbeat_sla_ms >= 10000),
    issued_promote_seq                   BIGINT NOT NULL DEFAULT 0 CHECK (issued_promote_seq >= 0),
    acked_promote_seq                    BIGINT NOT NULL DEFAULT 0 CHECK (acked_promote_seq >= 0),
    issued_revoke_seq                    BIGINT NOT NULL DEFAULT 0 CHECK (issued_revoke_seq >= 0),
    acked_revoke_seq                     BIGINT NOT NULL DEFAULT 0 CHECK (acked_revoke_seq >= 0),
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('ENROLLED_HEALTHY', 'DRIFT_DETECTED', 'DELAYED_HEARTBEAT', 'OFFLINE_AIRGAPPED', 'DIRECTIVE_PENDING_ACK', 'DIRECTIVE_ACKED', 'IDENTITY_REVOKED')),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, spoke_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (spoke_ed25519_pub_b64 ~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$' AND pg_catalog.octet_length(pg_catalog.decode(spoke_ed25519_pub_b64, 'base64')) = 32)
);

ALTER TABLE fleet_spokes ENABLE ROW LEVEL SECURITY;
ALTER TABLE fleet_spokes FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON fleet_spokes FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON fleet_spokes FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE fleet_spokes FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE fleet_spokes TO tanpopo_cp_tenant_app;

-- New table fleet_spoke_binding (target block, owner transfer guarded below).
-- [126/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) fleet_spoke_binding — Spoke-side Hub trust roots, local constitution ceiling & anti-replay sequence state (ADR-CAND-26B, DOC-08 §1)
CREATE TABLE fleet_spoke_binding (
    fleet_id                             VARCHAR(40) NOT NULL,
    spoke_id                             VARCHAR(40) NOT NULL,
    connectivity_mode                    VARCHAR(24) NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    hub_base_url                         TEXT,
    hub_trust_roots_jcs_json             JSONB NOT NULL,
    spoke_identity_secret_id             VARCHAR(40) NOT NULL,
    local_constitution_jcs_json          JSONB NOT NULL,
    last_promote_seq                     BIGINT NOT NULL DEFAULT 0 CHECK (last_promote_seq >= 0),
    last_revoke_seq                      BIGINT NOT NULL DEFAULT 0 CHECK (last_revoke_seq >= 0),
    last_inventory_seq                   BIGINT NOT NULL DEFAULT 0 CHECK (last_inventory_seq >= 0),
    enrollment_state                     VARCHAR(24) NOT NULL CHECK (enrollment_state IN ('ACTIVE', 'IDENTITY_REVOKED')),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (fleet_id)
);

REVOKE ALL ON TABLE fleet_spoke_binding FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE fleet_spoke_binding TO tanpopo_cp_ops_app;

-- New table fleet_promotions (target block, owner transfer guarded below).
-- [127/129] (G8 | SCEN-E | RLS=TENANT) fleet_promotions — Signed secret-free .tppromote staged environment promotion bundles (ADR-CAND-26B, DOC-08 §1, FEAT-152, LC-20)
CREATE TABLE fleet_promotions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    target_spoke_id                      VARCHAR(40) NOT NULL,
    source_stage                         VARCHAR(24) NOT NULL CHECK (source_stage IN ('DEV', 'STAGING', 'PROD_CANARY')),
    target_stage                         VARCHAR(24) NOT NULL CHECK (target_stage IN ('STAGING', 'PROD_CANARY', 'PROD', 'AIRGAP')),
    monotonic_seq                        BIGINT NOT NULL CHECK (monotonic_seq >= 1),
    workspace_manifest_sha256            VARCHAR(64) NOT NULL CHECK (pg_catalog.length(workspace_manifest_sha256) = 64),
    slot_remappings_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    proposer_principal_id                VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    envelope_jcs_json                    JSONB NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);

ALTER TABLE fleet_promotions ENABLE ROW LEVEL SECURITY;
ALTER TABLE fleet_promotions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON fleet_promotions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON fleet_promotions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE fleet_promotions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE fleet_promotions TO tanpopo_cp_tenant_app;

-- New table fleet_directives (target block, owner transfer guarded below).
-- [128/129] (G8 | SCEN-E | RLS=TENANT) fleet_directives — Co-signed restrictive-only .tprevoke emergency fleet directives (ADR-CAND-26B, DOC-08 §1, FEAT-153, LC-22)
CREATE TABLE fleet_directives (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    target_spoke_id                      VARCHAR(40) NOT NULL,
    monotonic_seq                        BIGINT NOT NULL CHECK (monotonic_seq >= 1),
    directive_kind                       VARCHAR(32) NOT NULL CHECK (directive_kind IN ('QUARANTINE_EXTENSION', 'BLOCK_PROVIDER_HOST', 'APPLY_FORBID_POLICY', 'IMPORT_ADVISORY_SA', 'LIFT_DIRECTIVE', 'REVOKE_SPOKE_ENROLLMENT')),
    payload_jcs_json                     JSONB NOT NULL,
    cosignatures_jcs_json                JSONB NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE fleet_directives ENABLE ROW LEVEL SECURITY;
ALTER TABLE fleet_directives FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON fleet_directives FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON fleet_directives FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE fleet_directives FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE fleet_directives TO tanpopo_cp_tenant_app;

-- New table fleet_directive_watermarks (target block, owner transfer guarded below).
-- [129/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) fleet_directive_watermarks — Persistent per-(fleet_id, spoke_id, stream_kind) anti-replay sequence watermarks (ADR-CAND-26B, DOC-08 §1)
CREATE TABLE fleet_directive_watermarks (
    fleet_id                             VARCHAR(40) NOT NULL,
    spoke_id                             VARCHAR(40) NOT NULL,
    stream_kind                          VARCHAR(16) NOT NULL CHECK (stream_kind IN ('PROMOTE', 'REVOKE', 'INVENTORY')),
    last_applied_hub_epoch               BIGINT NOT NULL DEFAULT 0 CHECK (last_applied_hub_epoch >= 0),
    last_applied_seq                     BIGINT NOT NULL DEFAULT 0 CHECK (last_applied_seq >= 0),
    last_envelope_sha256                 VARCHAR(64) NOT NULL CHECK (pg_catalog.length(last_envelope_sha256) = 64),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (fleet_id, spoke_id, stream_kind)
);


-- -----------------------------------------------------------------------------
REVOKE ALL ON TABLE fleet_directive_watermarks FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE fleet_directive_watermarks TO tanpopo_cp_ops_app;

-- Minimal SELECT grants to 0-member NOLOGIN tanpopo_definer for audited functions.
GRANT SELECT ON TABLE backup_verification_runs TO tanpopo_definer;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE config_jcs_blobs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for config_jcs_blobs';
END;
BEGIN EXECUTE 'ALTER TABLE config_entity_revisions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for config_entity_revisions';
END;
BEGIN EXECUTE 'ALTER TABLE config_workspace_revisions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for config_workspace_revisions';
END;
BEGIN EXECUTE 'ALTER TABLE solution_pack_deployments OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for solution_pack_deployments';
END;
BEGIN EXECUTE 'ALTER TABLE regional_cells OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for regional_cells';
END;
BEGIN EXECUTE 'ALTER TABLE backup_verification_runs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for backup_verification_runs';
END;
BEGIN EXECUTE 'ALTER TABLE chaos_drill_receipts OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for chaos_drill_receipts';
END;
BEGIN EXECUTE 'ALTER TABLE incident_dossiers OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for incident_dossiers';
END;
BEGIN EXECUTE 'ALTER TABLE security_advisories OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for security_advisories';
END;
BEGIN EXECUTE 'ALTER TABLE fleet_spokes OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for fleet_spokes';
END;
BEGIN EXECUTE 'ALTER TABLE fleet_spoke_binding OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for fleet_spoke_binding';
END;
BEGIN EXECUTE 'ALTER TABLE fleet_promotions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for fleet_promotions';
END;
BEGIN EXECUTE 'ALTER TABLE fleet_directives OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for fleet_directives';
END;
BEGIN EXECUTE 'ALTER TABLE fleet_directive_watermarks OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for fleet_directive_watermarks';
END;
END $tanpopo_owner$;

-- Target query-plan indexes for Step tables (plain CREATE INDEX; PG16
-- rejects CONCURRENTLY on partitioned parents, cf. TP-IMP-0050 deviation).
CREATE INDEX IF NOT EXISTS idx_config_entity_rev_lookup ON config_entity_revisions (org_id, entity_kind, entity_id, rev_seq DESC);
CREATE INDEX IF NOT EXISTS idx_fleet_spokes_org_state ON fleet_spokes (org_id, state, last_heartbeat_at_ms);

