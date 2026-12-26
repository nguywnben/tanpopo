-- =============================================================================
-- TP-IMP-0051 Step 7 (PostgreSQL 0014) — extensions_ui_audit_seals_notifications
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

-- Expand extension_installations to the DOC-09 target dictionary (+3 columns).
ALTER TABLE extension_installations ADD COLUMN canary_weight_bps INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000);
ALTER TABLE extension_installations ADD COLUMN approved_permissions_sha256 VARCHAR(64) CHECK (approved_permissions_sha256 IS NULL OR pg_catalog.length(approved_permissions_sha256) = 64);
ALTER TABLE extension_installations ADD COLUMN staged_by_principal_id VARCHAR(40);
-- widen extension_installations_state_check: target superset ['CANARY_ACTIVE', 'STAGED_PENDING_CONSENT']
ALTER TABLE extension_installations DROP CONSTRAINT extension_installations_state_check;
ALTER TABLE extension_installations ADD CONSTRAINT extension_installations_state_check CHECK (state IN ('DISCOVERED', 'VERIFYING', 'REJECTED_INVALID', 'STAGED_PENDING_CONSENT', 'PENDING_PERMISSION_APPROVAL', 'CANARY_ACTIVE', 'CANCELLED', 'INSTALLED_DISABLED', 'ENABLED_ACTIVE', 'UPDATING_PENDING_RECONSENT', 'DRAINING', 'ROLLED_BACK', 'QUARANTINED', 'UNINSTALLED'));

-- Expand extension_packages to the DOC-09 target dictionary (+2 columns).
ALTER TABLE extension_packages ADD COLUMN spdx_license_id VARCHAR(64) NOT NULL DEFAULT 'Apache-2.0';
ALTER TABLE extension_packages ADD COLUMN nutrition_label_jcs JSONB NOT NULL DEFAULT '{}'::jsonb;
-- widen extension_packages_extension_kind_check: target superset ['AGENT_MIDDLEWARE', 'AUTH_PROVIDER', 'CACHE_STRATEGY', 'CATALOG_FEED', 'CONTEXT_TRANSFORMER', 'GUARDRAIL_PROCESSOR', 'NOTIFICATION_SINK', 'ROUTING_STRATEGY', 'SOLUTION_PACK', 'TOOL_CONNECTOR']
ALTER TABLE extension_packages DROP CONSTRAINT extension_packages_extension_kind_check;
ALTER TABLE extension_packages ADD CONSTRAINT extension_packages_extension_kind_check CHECK (extension_kind IN ('PROVIDER_ADAPTER', 'AUTH_DRIVER', 'AUTH_PROVIDER', 'ROUTING_STRATEGY', 'GUARDRAIL_POLICY', 'GUARDRAIL_PROCESSOR', 'CACHE_STRATEGY', 'CONTEXT_TRANSFORMER', 'TELEMETRY_EXPORTER', 'NOTIFICATION_SINK', 'CATALOG_FEED', 'TOOL_CONNECTOR', 'AGENT_MIDDLEWARE', 'SOLUTION_PACK'));
-- widen extension_packages_origin_trust_tier_check: target superset ['COMMUNITY_REVIEWED', 'OFFICIAL', 'PRIVATE_ENTERPRISE', 'UNVERIFIED', 'VERIFIED_PARTNER']
ALTER TABLE extension_packages DROP CONSTRAINT extension_packages_origin_trust_tier_check;
ALTER TABLE extension_packages ADD CONSTRAINT extension_packages_origin_trust_tier_check CHECK (origin_trust_tier IN ('official', 'verified', 'unverified_external', 'OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED'));

-- Expand extension_versions to the DOC-09 target dictionary (+4 columns).
ALTER TABLE extension_versions ADD COLUMN abi_version VARCHAR(16) NOT NULL DEFAULT '1.1';
ALTER TABLE extension_versions ADD COLUMN min_gateway_version VARCHAR(64) NOT NULL DEFAULT '>=0.1.0';
ALTER TABLE extension_versions ADD COLUMN tree_merkle_sha256 VARCHAR(64) CHECK (tree_merkle_sha256 IS NULL OR pg_catalog.length(tree_merkle_sha256) = 64);
ALTER TABLE extension_versions ADD COLUMN yanked BOOLEAN NOT NULL DEFAULT FALSE;

-- Expand org_extension_policies to the DOC-09 target dictionary (+1 columns).
ALTER TABLE org_extension_policies ADD COLUMN max_allowed_trust_tier VARCHAR(32) NOT NULL DEFAULT 'UNVERIFIED' CHECK (max_allowed_trust_tier IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED'));

-- Expand marketplace_feed_cursors to the DOC-09 target dictionary (+2 columns).
ALTER TABLE marketplace_feed_cursors ADD COLUMN timestamp_version BIGINT NOT NULL DEFAULT 1 CHECK (timestamp_version >= 1);
ALTER TABLE marketplace_feed_cursors ADD COLUMN snapshot_version BIGINT NOT NULL DEFAULT 1 CHECK (snapshot_version >= 1);
-- widen marketplace_feed_cursors_feed_kind_check: target superset ['advisories']
ALTER TABLE marketplace_feed_cursors DROP CONSTRAINT marketplace_feed_cursors_feed_kind_check;
ALTER TABLE marketplace_feed_cursors ADD CONSTRAINT marketplace_feed_cursors_feed_kind_check CHECK (feed_kind IN ('index', 'revocations', 'advisories'));

-- Expand marketplace_index_entries to the DOC-09 target dictionary (+2 columns).
ALTER TABLE marketplace_index_entries ADD COLUMN trust_tier VARCHAR(32) NOT NULL DEFAULT 'OFFICIAL' CHECK (trust_tier IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED'));
ALTER TABLE marketplace_index_entries ADD COLUMN yanked BOOLEAN NOT NULL DEFAULT FALSE;

-- Expand request_traces_meta to the DOC-09 target dictionary (+6 columns).
ALTER TABLE request_traces_meta ADD COLUMN subject_pseudonym VARCHAR(40);
ALTER TABLE request_traces_meta ADD COLUMN causal_root_id VARCHAR(64);
ALTER TABLE request_traces_meta ADD COLUMN settled_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric);
ALTER TABLE request_traces_meta ADD COLUMN settled_micros BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0);
ALTER TABLE request_traces_meta ADD COLUMN settled_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999);
ALTER TABLE request_traces_meta ADD COLUMN cost_state VARCHAR(24) NOT NULL DEFAULT 'NONE' CHECK (cost_state IN ('NONE', 'ACTUAL', 'ESTIMATED', 'UNRECONCILED'));
-- widen request_traces_meta_entry_point_check: target superset ['batch_worker', 'eval_runner', 'realtime_ws']
ALTER TABLE request_traces_meta DROP CONSTRAINT request_traces_meta_entry_point_check;
ALTER TABLE request_traces_meta ADD CONSTRAINT request_traces_meta_entry_point_check CHECK (entry_point IN ('unified_http', 'native_http', 'mcp_http', 'a2a_http', 'playground', 'batch_worker', 'realtime_ws', 'eval_runner'));

-- Expand admin_change_requests to the DOC-09 target dictionary (+2 columns).
ALTER TABLE admin_change_requests ADD COLUMN base_etag VARCHAR(128);
ALTER TABLE admin_change_requests ADD COLUMN what_if_receipt_id VARCHAR(40);
-- widen admin_change_requests_state_check: target superset ['APPROVED_EXECUTING', 'CANCELLED_BY_PROPOSER', 'EXECUTED', 'EXPIRED_STALE_DIFF', 'PENDING_APPROVAL']
ALTER TABLE admin_change_requests DROP CONSTRAINT admin_change_requests_state_check;
ALTER TABLE admin_change_requests ADD CONSTRAINT admin_change_requests_state_check CHECK (state IN ('PENDING_APPROVAL', 'APPROVED_EXECUTING', 'EXECUTED', 'REJECTED', 'CANCELLED_BY_PROPOSER', 'EXPIRED_STALE_DIFF', 'PENDING_SECOND_APPROVER', 'APPROVED_APPLIED', 'EXPIRED', 'CANCELLED'));

-- Expand webhook_subscriptions to the DOC-09 target dictionary (+1 columns).
ALTER TABLE webhook_subscriptions ADD COLUMN secondary_signing_credential_id VARCHAR(40);

-- Expand webhook_event_outbox to the DOC-09 target dictionary (+7 columns).
ALTER TABLE webhook_event_outbox ADD COLUMN domain_event_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE webhook_event_outbox ADD COLUMN subscription_id VARCHAR(40) NOT NULL DEFAULT '';
ALTER TABLE webhook_event_outbox ADD COLUMN correlation_key VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE webhook_event_outbox ADD COLUMN severity VARCHAR(16) NOT NULL DEFAULT 'INFO' CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL'));
ALTER TABLE webhook_event_outbox ADD COLUMN state VARCHAR(32) NOT NULL DEFAULT 'ENQUEUED_TX' CHECK (state IN ('ENQUEUED_TX', 'DEDUPLICATED_OR_QUIET_HELD', 'DISPATCHING', 'DELIVERED_ACKED', 'RETRY_BACKOFF', 'DEAD_LETTERED', 'REPLAYED'));
ALTER TABLE webhook_event_outbox ADD COLUMN next_attempt_at_ms BIGINT NOT NULL DEFAULT 0 CHECK (next_attempt_at_ms >= 0);
ALTER TABLE webhook_event_outbox ADD COLUMN quiet_held_until_ms BIGINT;

-- Expand webhook_deliveries to the DOC-09 target dictionary (+1 columns).
ALTER TABLE webhook_deliveries ADD COLUMN response_snippet_redacted VARCHAR(512);
-- widen webhook_deliveries_status_check: target superset ['DEAD_LETTERED', 'DELIVERED_ACKED', 'DISPATCHING', 'ENQUEUED_TX', 'REPLAYED', 'RETRY_BACKOFF']
ALTER TABLE webhook_deliveries DROP CONSTRAINT webhook_deliveries_status_check;
ALTER TABLE webhook_deliveries ADD CONSTRAINT webhook_deliveries_status_check CHECK (status IN ('PENDING', 'DELIVERED', 'RETRY_SCHEDULED', 'DEAD_LETTER', 'ENQUEUED_TX', 'DISPATCHING', 'DELIVERED_ACKED', 'RETRY_BACKOFF', 'DEAD_LETTERED', 'REPLAYED'));

-- New table extension_ui_descriptors (target block, owner transfer guarded below).
-- [037/129] (G7 | SCEN-E | RLS=GLOBAL_RO_CAT) extension_ui_descriptors — Framework-independent ui.v1 declarative UI slot schemas rendered by TDS (ADR-CAND-15, FEAT-104)
CREATE TABLE extension_ui_descriptors (
    id                                   VARCHAR(40) NOT NULL,
    extension_version_id                 VARCHAR(40) NOT NULL,
    slot_name                            VARCHAR(64) NOT NULL,
    schema_version                       VARCHAR(24) NOT NULL DEFAULT 'ui.v1',
    descriptor_jcs_json                  JSONB NOT NULL,
    descriptor_sha256                    VARCHAR(64) NOT NULL CHECK (pg_catalog.length(descriptor_sha256) = 64),
    i18n_catalogs_jcs                    JSONB NOT NULL DEFAULT '{}'::jsonb,
    required_permission                  VARCHAR(64) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (extension_version_id, slot_name),
    FOREIGN KEY (extension_version_id) REFERENCES extension_versions(id) ON DELETE CASCADE
);

REVOKE ALL ON TABLE extension_ui_descriptors FROM PUBLIC;
GRANT SELECT ON TABLE extension_ui_descriptors TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE extension_ui_descriptors TO tanpopo_cp_ops_app;

-- New table audit_chain_heads (target block, owner transfer guarded below).
-- [104/129] (G7 | SCEN-E | RLS=HYBRID_SYS) audit_chain_heads — O(1) row-locked per-org & SYSTEM JCS hash-chain tips eliminating O(M_partitions) scan (ARCH-010, FEAT-070)
CREATE TABLE audit_chain_heads (
    chain_key                            VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    last_seq_no                          BIGINT NOT NULL CHECK (last_seq_no >= 0),
    last_entry_hash                      VARCHAR(64) NOT NULL CHECK (pg_catalog.length(last_entry_hash) = 64),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (chain_key),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE RESTRICT,
    CHECK ((org_id IS NULL AND chain_key = 'SYSTEM') OR (org_id IS NOT NULL AND chain_key = org_id))
);

ALTER TABLE audit_chain_heads ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_chain_heads FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON audit_chain_heads FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON audit_chain_heads FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON audit_chain_heads FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
REVOKE ALL ON TABLE audit_chain_heads FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE audit_chain_heads TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE audit_chain_heads TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE audit_chain_heads TO tanpopo_cp_ops_app;

-- New table audit_partition_seals (target block, owner transfer guarded below).
-- [105/129] (G7 | SCEN-E | RLS=HYBRID_SYS) audit_partition_seals — Ed25519-signed terminal hash seals for detached/archived monthly audit_events partitions (ARCH-010, ADR-CAND-24, FEAT-051, 070)
CREATE TABLE audit_partition_seals (
    partition_name                       VARCHAR(64) NOT NULL,
    chain_key                            VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    window_from_ms                       BIGINT NOT NULL,
    window_to_ms                         BIGINT NOT NULL,
    first_seq_no                         BIGINT NOT NULL CHECK (first_seq_no >= 1),
    terminal_seq_no                      BIGINT NOT NULL CHECK (terminal_seq_no >= 1),
    prev_partition_terminal_hash         VARCHAR(64) NOT NULL CHECK (pg_catalog.length(prev_partition_terminal_hash) = 64),
    terminal_entry_hash                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(terminal_entry_hash) = 64),
    event_count                          BIGINT NOT NULL CHECK (event_count >= 1),
    ed25519_key_id                       VARCHAR(64) NOT NULL,
    ed25519_seal_sig_b64                 TEXT NOT NULL,
    sealed_at_ms                         BIGINT NOT NULL,
    PRIMARY KEY (partition_name, chain_key),
    CHECK (terminal_seq_no >= first_seq_no AND window_to_ms > window_from_ms),
    CHECK (ed25519_seal_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_seal_sig_b64, 'base64')) = 64)
);
CREATE TRIGGER trg_audit_partition_seals_immutable
BEFORE UPDATE OR DELETE ON audit_partition_seals
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

ALTER TABLE audit_partition_seals ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_partition_seals FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON audit_partition_seals FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON audit_partition_seals FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON audit_partition_seals FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
REVOKE ALL ON TABLE audit_partition_seals FROM PUBLIC;
GRANT SELECT ON TABLE audit_partition_seals TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE audit_partition_seals TO tanpopo_cp_ops_app;

-- New table notifications_inbox (target block, owner transfer guarded below).
-- [112/129] (G7 | SCEN-E | RLS=TENANT) notifications_inbox — RBAC-scoped in-app Console notification inbox with storm coalescing (DOC-06 §4.1, FEAT-112, LC-19)
CREATE TABLE notifications_inbox (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    domain_event_id                      VARCHAR(64) NOT NULL,
    correlation_key                      VARCHAR(128) NOT NULL,
    severity                             VARCHAR(16) NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    category                             VARCHAR(48) NOT NULL,
    required_permission                  VARCHAR(64) NOT NULL,
    i18n_title_key                       VARCHAR(128) NOT NULL,
    i18n_body_key                        VARCHAR(128) NOT NULL,
    redacted_params_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    deep_link_path                       VARCHAR(256) NOT NULL,
    occurrence_count                     INTEGER NOT NULL DEFAULT 1 CHECK (occurrence_count >= 1),
    state                                VARCHAR(24) NOT NULL DEFAULT 'UNREAD' CHECK (state IN ('UNREAD', 'READ', 'ACKNOWLEDGED', 'SNOOZED')),
    snoozed_until_ms                     BIGINT,
    first_seen_at_ms                     BIGINT NOT NULL,
    last_seen_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, domain_event_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE notifications_inbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications_inbox FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON notifications_inbox FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON notifications_inbox FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE notifications_inbox FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE notifications_inbox TO tanpopo_cp_tenant_app;

-- New table notification_preferences (target block, owner transfer guarded below).
-- [113/129] (G7 | SCEN-E | RLS=TENANT) notification_preferences — Per-principal & role-default quiet-hours and digest preferences; CRITICAL floor immutable (DOC-06 §4.1, FEAT-112)
CREATE TABLE notification_preferences (
    org_id                               VARCHAR(40) NOT NULL,
    principal_id                         VARCHAR(40) NOT NULL,
    channels_matrix_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    quiet_hours_start                    VARCHAR(5) CHECK (quiet_hours_start IS NULL OR pg_catalog.length(quiet_hours_start) = 5),
    quiet_hours_end                      VARCHAR(5) CHECK (quiet_hours_end IS NULL OR pg_catalog.length(quiet_hours_end) = 5),
    timezone_iana                        VARCHAR(64) NOT NULL DEFAULT 'UTC',
    digest_cadence                       VARCHAR(16) NOT NULL DEFAULT 'IMMEDIATE' CHECK (digest_cadence IN ('IMMEDIATE', 'HOURLY', 'DAILY')),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, principal_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE notification_preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE notification_preferences FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON notification_preferences FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON notification_preferences FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE notification_preferences FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE notification_preferences TO tanpopo_cp_tenant_app;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE extension_ui_descriptors OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for extension_ui_descriptors';
END;
BEGIN EXECUTE 'ALTER TABLE audit_chain_heads OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for audit_chain_heads';
END;
BEGIN EXECUTE 'ALTER TABLE audit_partition_seals OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for audit_partition_seals';
END;
BEGIN EXECUTE 'ALTER TABLE notifications_inbox OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for notifications_inbox';
END;
BEGIN EXECUTE 'ALTER TABLE notification_preferences OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for notification_preferences';
END;
END $tanpopo_owner$;

-- Target query-plan indexes for Step tables (plain CREATE INDEX; PG16
-- rejects CONCURRENTLY on partitioned parents, cf. TP-IMP-0050 deviation).
CREATE INDEX IF NOT EXISTS idx_notifications_inbox_org_state ON notifications_inbox (org_id, state, last_seen_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_outbox_org_pending ON webhook_event_outbox (org_id, next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');

