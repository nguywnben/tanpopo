-- =============================================================================
-- TP-IMP-0051 Step 6 (PostgreSQL 0013) — mcp_dual_stack_lf_a2a_prompts_evals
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

-- Expand a2a_tasks to the DOC-09 target dictionary (+8 columns).
ALTER TABLE a2a_tasks ADD COLUMN context_id VARCHAR(64);
ALTER TABLE a2a_tasks ADD COLUMN causal_root_id VARCHAR(64);
ALTER TABLE a2a_tasks ADD COLUMN tree_escrow_id VARCHAR(40);
ALTER TABLE a2a_tasks ADD COLUMN sub_budget_cap_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (sub_budget_cap_picos >= 0 AND sub_budget_cap_picos <= 9223372036854775807999999::numeric);
ALTER TABLE a2a_tasks ADD COLUMN sub_budget_cap_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (sub_budget_cap_pico_rem >= 0 AND sub_budget_cap_pico_rem <= 999999);
ALTER TABLE a2a_tasks ADD COLUMN settled_cost_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_cost_picos >= 0 AND settled_cost_picos <= 9223372036854775807999999::numeric);
ALTER TABLE a2a_tasks ADD COLUMN settled_cost_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (settled_cost_pico_rem >= 0 AND settled_cost_pico_rem <= 999999);
ALTER TABLE a2a_tasks ADD COLUMN history_messages_aead BYTEA;
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE a2a_tasks DISABLE ROW LEVEL SECURITY;
UPDATE a2a_tasks SET sub_budget_cap_picos = (sub_budget_cap_micros)::numeric * 1000000 + sub_budget_cap_pico_rem, settled_cost_picos = (settled_cost_micros)::numeric * 1000000 + settled_cost_pico_rem;
ALTER TABLE a2a_tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE a2a_tasks FORCE ROW LEVEL SECURITY;
ALTER TABLE a2a_tasks ADD CONSTRAINT a2a_tasks_sub_budget_cap_picos_tuple_check CHECK (sub_budget_cap_picos = (sub_budget_cap_micros::numeric * 1000000) + sub_budget_cap_pico_rem::numeric);
ALTER TABLE a2a_tasks ADD CONSTRAINT a2a_tasks_settled_cost_picos_tuple_check CHECK (settled_cost_picos = (settled_cost_micros::numeric * 1000000) + settled_cost_pico_rem::numeric);
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_a2a_tasks_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.sub_budget_cap_picos := (NEW.sub_budget_cap_micros)::numeric * 1000000 + NEW.sub_budget_cap_pico_rem;
    NEW.settled_cost_picos := (NEW.settled_cost_micros)::numeric * 1000000 + NEW.settled_cost_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_a2a_tasks_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_a2a_tasks_derive_picos ON a2a_tasks;
CREATE TRIGGER trg_a2a_tasks_derive_picos BEFORE INSERT OR UPDATE OF settled_cost_micros, settled_cost_pico_rem, settled_cost_picos, sub_budget_cap_micros, sub_budget_cap_pico_rem, sub_budget_cap_picos ON a2a_tasks
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_a2a_tasks_picos();

-- Expand agent_endpoints to the DOC-09 target dictionary (+5 columns).
ALTER TABLE agent_endpoints ADD COLUMN a2a_spec_version VARCHAR(16) NOT NULL DEFAULT '1.0';
ALTER TABLE agent_endpoints ADD COLUMN card_jcs_sha256 VARCHAR(64) CHECK (card_jcs_sha256 IS NULL OR pg_catalog.length(card_jcs_sha256) = 64);
ALTER TABLE agent_endpoints ADD COLUMN card_jws_signatures_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE agent_endpoints ADD COLUMN allowed_callback_domains_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE agent_endpoints ADD COLUMN legacy_rc9_agent_card_backup_json TEXT;
-- widen agent_endpoints_status_check: target superset ['DELETED', 'DRAINING', 'RETIRED']
ALTER TABLE agent_endpoints DROP CONSTRAINT agent_endpoints_status_check;
ALTER TABLE agent_endpoints ADD CONSTRAINT agent_endpoints_status_check CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED'));

-- Expand mcp_servers to the DOC-09 target dictionary (+4 columns).
ALTER TABLE mcp_servers ADD COLUMN protocol_version VARCHAR(16) NOT NULL DEFAULT '2026-07-28';
ALTER TABLE mcp_servers ADD COLUMN origin_allowlist_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE mcp_servers ADD COLUMN obo_audience_uri TEXT;
ALTER TABLE mcp_servers ADD COLUMN is_external_third_party BOOLEAN NOT NULL DEFAULT FALSE;
-- widen mcp_servers_transport_kind_check: target superset ['STATELESS_HTTP_2026', 'TOOL_CONNECTOR_EXT']
ALTER TABLE mcp_servers DROP CONSTRAINT mcp_servers_transport_kind_check;
ALTER TABLE mcp_servers ADD CONSTRAINT mcp_servers_transport_kind_check CHECK (transport_kind IN ('STREAMABLE_HTTP', 'STATELESS_HTTP_2026', 'SIDECAR_STDIO', 'TOOL_CONNECTOR_EXT'));
-- widen mcp_servers_pinning_mode_check: target superset ['AUTO_REPIN_BENIGN_INTERNAL', 'SHADOW_TWIN_CANARY']
ALTER TABLE mcp_servers DROP CONSTRAINT mcp_servers_pinning_mode_check;
ALTER TABLE mcp_servers ADD CONSTRAINT mcp_servers_pinning_mode_check CHECK (pinning_mode IN ('STRICT_LOCK', 'SHADOW_TWIN_CANARY', 'AUTO_REPIN_BENIGN_INTERNAL', 'WARN_ONLY'));
-- widen mcp_servers_status_check: target superset ['ACTIVE_PINNED', 'DELETED', 'DRAINING', 'DRIFT_DETECTED_SHADOW', 'DRIFT_QUARANTINED', 'REGISTERED_UNPROBED', 'RETIRED']
ALTER TABLE mcp_servers DROP CONSTRAINT mcp_servers_status_check;
ALTER TABLE mcp_servers ADD CONSTRAINT mcp_servers_status_check CHECK (status IN ('REGISTERED_UNPROBED', 'ACTIVE_PINNED', 'DRIFT_DETECTED_SHADOW', 'DRIFT_QUARANTINED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'ACTIVE', 'SUSPENDED'));

-- Expand mcp_tools to the DOC-09 target dictionary (+3 columns).
ALTER TABLE mcp_tools ADD COLUMN admin_verified_read_only BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE mcp_tools ADD COLUMN output_schema_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE mcp_tools ADD COLUMN annotations_json JSONB NOT NULL DEFAULT '{}'::jsonb;
-- widen mcp_tools_side_effect_class_check: target superset ['RESTRICTED']
ALTER TABLE mcp_tools DROP CONSTRAINT mcp_tools_side_effect_class_check;
ALTER TABLE mcp_tools ADD CONSTRAINT mcp_tools_side_effect_class_check CHECK (side_effect_class IN ('read_only', 'mutating', 'destructive', 'RESTRICTED'));

-- a2a_tasks.state widened to RC9+TASK_STATE_* union (TP-IMP-0051 objective,
-- N-1 compatibility until W4 contraction 0016; target contract carries
-- TASK_STATE_* only — documented deviation, mirrors SQLite 0033).
ALTER TABLE a2a_tasks DROP CONSTRAINT a2a_tasks_state_check;
ALTER TABLE a2a_tasks ADD CONSTRAINT a2a_tasks_state_check CHECK (state IN ('SUBMITTED', 'WORKING', 'INPUT_REQUIRED', 'COMPLETED', 'FAILED', 'CANCELED', 'TASK_STATE_SUBMITTED', 'TASK_STATE_WORKING', 'TASK_STATE_INPUT_REQUIRED', 'TASK_STATE_AUTH_REQUIRED', 'TASK_STATE_COMPLETED', 'TASK_STATE_CANCELED', 'TASK_STATE_FAILED', 'TASK_STATE_REJECTED'));

-- New table mcp_sessions (target block, owner transfer guarded below).
-- [081/129] (G6 | SCEN-E | RLS=TENANT) mcp_sessions — Pooled upstream 2025-* MCP session cache eliminating 4-RPC-per-call overhead (DOM-12, FEAT-075)
CREATE TABLE mcp_sessions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40),
    obo_subject_hash                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(obo_subject_hash) = 64),
    protocol_version                     VARCHAR(16) NOT NULL CHECK (protocol_version IN ('2025-03-26', '2025-06-18', '2025-11-25', '2026-07-28')),
    sealed_upstream_session_blob         BYTEA NOT NULL CHECK (pg_catalog.octet_length(sealed_upstream_session_blob) <= 4096),
    sealed_session_nonce                 BYTEA NOT NULL CHECK (pg_catalog.octet_length(sealed_session_nonce) <= 32),
    negotiated_capabilities_json         JSONB NOT NULL DEFAULT '{}'::jsonb,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'EXPIRED', 'INVALIDATED')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    last_used_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);

ALTER TABLE mcp_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE mcp_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON mcp_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON mcp_sessions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE mcp_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_sessions TO tanpopo_dp_app;
GRANT SELECT ON TABLE mcp_sessions TO tanpopo_cp_tenant_app;

-- New table mcp_tool_pins (target block, owner transfer guarded below).
-- [082/129] (G6 | SCEN-E | RLS=TENANT) mcp_tool_pins — RFC 8785 JCS cryptographic tool schema pins covering inputSchema, outputSchema & annotations (DOM-12, FEAT-076, LC-14)
CREATE TABLE mcp_tool_pins (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    tool_name                            VARCHAR(128) NOT NULL,
    schema_pin_sha256                    VARCHAR(64) NOT NULL CHECK (pg_catalog.length(schema_pin_sha256) = 64),
    canonical_tool_jcs                   JSONB NOT NULL,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE_PINNED' CHECK (state IN ('ACTIVE_PINNED', 'SUPERSEDED', 'REVOKED')),
    pinned_by_principal_id               VARCHAR(40) NOT NULL,
    approved_by_principal_id             VARCHAR(40),
    pinned_at_ms                         BIGINT NOT NULL,
    superseded_at_ms                     BIGINT,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
);

ALTER TABLE mcp_tool_pins ENABLE ROW LEVEL SECURITY;
ALTER TABLE mcp_tool_pins FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON mcp_tool_pins FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON mcp_tool_pins FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE mcp_tool_pins FROM PUBLIC;
GRANT SELECT ON TABLE mcp_tool_pins TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_tool_pins TO tanpopo_cp_tenant_app;

-- New table mcp_drift_reports (target block, owner transfer guarded below).
-- [083/129] (G6 | SCEN-E | RLS=TENANT) mcp_drift_reports — Shadow Twin AST drift classification & rug-pull detection reports (INN-11, FEAT-076, LC-14)
CREATE TABLE mcp_drift_reports (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    tool_name                            VARCHAR(128) NOT NULL,
    expected_pin_sha256                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(expected_pin_sha256) = 64),
    observed_pin_sha256                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(observed_pin_sha256) = 64),
    drift_class                          VARCHAR(32) NOT NULL CHECK (drift_class IN ('BENIGN_ADDITIVE', 'BREAKING_CONTRACT', 'SUSPECTED_RUG_PULL_HIGH_RISK')),
    ast_diff_jcs                         JSONB NOT NULL DEFAULT '{}'::jsonb,
    affected_vkey_count                  INTEGER NOT NULL DEFAULT 0 CHECK (affected_vkey_count >= 0),
    resolution_state                     VARCHAR(24) NOT NULL DEFAULT 'OPEN_QUARANTINED' CHECK (resolution_state IN ('OPEN_QUARANTINED', 'SHADOW_CANARY', 'APPROVED_REPINNED', 'REJECTED_BLOCKED')),
    resolved_by_principal_id             VARCHAR(40),
    detected_at_ms                       BIGINT NOT NULL,
    resolved_at_ms                       BIGINT,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
);

ALTER TABLE mcp_drift_reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE mcp_drift_reports FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON mcp_drift_reports FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON mcp_drift_reports FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE mcp_drift_reports FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_drift_reports TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_drift_reports TO tanpopo_cp_tenant_app;

-- New table causal_trees (target block, owner transfer guarded below).
-- [085/129] (G6 | SCEN-E | RLS=TENANT) causal_trees — Cross-plane LLM <-> MCP <-> A2A causal execution trees & 1-click swarm abort fences (INN-10, FEAT-087, BRULE-020, 040)
CREATE TABLE causal_trees (
    id                                   VARCHAR(64) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    root_request_id                      VARCHAR(40) NOT NULL,
    root_plane                           VARCHAR(16) NOT NULL CHECK (root_plane IN ('PROVIDER', 'MCP', 'A2A')),
    initiator_vkey_id                    VARCHAR(40) NOT NULL,
    tree_escrow_id                       VARCHAR(40) NOT NULL,
    max_hops                             INTEGER NOT NULL DEFAULT 5 CHECK (max_hops >= 1 AND max_hops <= 5),
    max_tree_budget_picos                NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (max_tree_budget_picos >= 0 AND max_tree_budget_picos <= 9223372036854775807999999::numeric),
    max_tree_budget_micros               BIGINT NOT NULL DEFAULT 0 CHECK (max_tree_budget_micros >= 0),
    max_tree_budget_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (max_tree_budget_pico_rem >= 0 AND max_tree_budget_pico_rem <= 999999),
    settled_leaf_picos                   NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_leaf_picos >= 0 AND settled_leaf_picos <= 9223372036854775807999999::numeric),
    settled_leaf_micros                  BIGINT NOT NULL DEFAULT 0 CHECK (settled_leaf_micros >= 0),
    settled_leaf_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_leaf_pico_rem >= 0 AND settled_leaf_pico_rem <= 999999),
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'COMPLETED', 'SWARM_ABORTED', 'BUDGET_EXHAUSTED', 'DEADLINE_EXCEEDED')),
    deadline_at_ms                       BIGINT NOT NULL,
    aborted_by_principal_id              VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, tree_escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_tree_budget_picos = (max_tree_budget_micros::numeric * 1000000) + max_tree_budget_pico_rem::numeric),
    CHECK (settled_leaf_picos = (settled_leaf_micros::numeric * 1000000) + settled_leaf_pico_rem::numeric)
);

ALTER TABLE causal_trees ENABLE ROW LEVEL SECURITY;
ALTER TABLE causal_trees FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON causal_trees FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON causal_trees FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE causal_trees FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE causal_trees TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE causal_trees TO tanpopo_cp_tenant_app;

-- New table a2a_push_configs (target block, owner transfer guarded below).
-- [088/129] (G6 | SCEN-E | RLS=TENANT) a2a_push_configs — SSRF-guarded LF A2A v1.0.0 pushNotificationConfigs bound to transactional outbox (ADR-CAND-26A, FEAT-086)
CREATE TABLE a2a_push_configs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    task_id                              VARCHAR(40) NOT NULL,
    callback_url                         TEXT NOT NULL,
    signing_secret_credential_id         VARCHAR(40) NOT NULL,
    auth_header_scheme                   VARCHAR(32) NOT NULL DEFAULT 'HMAC_SHA256',
    allow_private_ip                     BOOLEAN NOT NULL DEFAULT FALSE,
    allowed_cidrs_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'PAUSED', 'REVOKED')),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, task_id) REFERENCES a2a_tasks(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, signing_secret_credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
);

ALTER TABLE a2a_push_configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE a2a_push_configs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON a2a_push_configs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON a2a_push_configs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE a2a_push_configs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE a2a_push_configs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE a2a_push_configs TO tanpopo_cp_tenant_app;

-- New table prompt_templates (target block, owner transfer guarded below).
-- [089/129] (G6 | SCEN-E | RLS=TENANT) prompt_templates — Project-scoped native prompt registry templates (DOM-14, FEAT-088, LC-16)
CREATE TABLE prompt_templates (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    slug                                 VARCHAR(128) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    description                          TEXT NOT NULL DEFAULT '',
    latest_version_num                   INTEGER NOT NULL DEFAULT 0 CHECK (latest_version_num >= 0),
    state                                VARCHAR(32) NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'PUBLISHED_IMMUTABLE', 'ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED', 'ARCHIVED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by_principal_id              VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
);

ALTER TABLE prompt_templates ENABLE ROW LEVEL SECURITY;
ALTER TABLE prompt_templates FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON prompt_templates FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON prompt_templates FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE prompt_templates FROM PUBLIC;
GRANT SELECT ON TABLE prompt_templates TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE prompt_templates TO tanpopo_cp_tenant_app;

-- New table prompt_versions (target block, owner transfer guarded below).
-- [090/129] (G6 | SCEN-E | RLS=TENANT) prompt_versions — Append-only immutable Project-DEK encrypted prompt versions (DOM-14, FEAT-088, BRULE-041, LC-16)
CREATE TABLE prompt_versions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    template_id                          VARCHAR(40) NOT NULL,
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    content_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(content_jcs_sha256) = 64),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_template_aead              BYTEA NOT NULL,
    variables_schema_json                JSONB NOT NULL DEFAULT '{}'::jsonb,
    model_hints_json                     JSONB NOT NULL DEFAULT '{}'::jsonb,
    state                                VARCHAR(32) NOT NULL DEFAULT 'PUBLISHED_IMMUTABLE' CHECK (state IN ('PUBLISHED_IMMUTABLE', 'DEPRECATED', 'ARCHIVED')),
    published_by_principal_id            VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, template_id, version_num),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES prompt_templates(org_id, project_id, id) ON DELETE RESTRICT
);
CREATE TRIGGER trg_prompt_versions_immutable
BEFORE UPDATE OR DELETE ON prompt_versions
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

ALTER TABLE prompt_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE prompt_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON prompt_versions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON prompt_versions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE prompt_versions FROM PUBLIC;
GRANT SELECT ON TABLE prompt_versions TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE prompt_versions TO tanpopo_cp_tenant_app;

-- New table prompt_aliases (target block, owner transfer guarded below).
-- [091/129] (G6 | SCEN-E | RLS=TENANT) prompt_aliases — O(1) mutable environment alias pointers (dev/staging/prod) over immutable prompt_versions (DOM-14, FEAT-090, LC-16)
CREATE TABLE prompt_aliases (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    template_id                          VARCHAR(40) NOT NULL,
    alias_slug                           VARCHAR(64) NOT NULL,
    version_id                           VARCHAR(40) NOT NULL,
    canary_version_id                    VARCHAR(40),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    eval_run_receipt_id                  VARCHAR(40),
    state                                VARCHAR(32) NOT NULL DEFAULT 'ALIAS_BOUND_ACTIVE' CHECK (state IN ('ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_by_principal_id              VARCHAR(40),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, template_id, alias_slug),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES prompt_templates(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, version_id) REFERENCES prompt_versions(org_id, project_id, id) ON DELETE RESTRICT
);

ALTER TABLE prompt_aliases ENABLE ROW LEVEL SECURITY;
ALTER TABLE prompt_aliases FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON prompt_aliases FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON prompt_aliases FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE prompt_aliases FROM PUBLIC;
GRANT SELECT ON TABLE prompt_aliases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE prompt_aliases TO tanpopo_cp_tenant_app;

-- New table system_preambles (target block, owner transfer guarded below).
-- [092/129] (G6 | SCEN-E | RLS=TENANT) system_preambles — Non-security governance system preambles injected via CONTEXT_TRANSFORMER (DOM-14, FEAT-089, SPEC-RECON-05, BRULE-036)
CREATE TABLE system_preambles (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    scope_type                           VARCHAR(16) NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'ROUTE')),
    scope_id                             VARCHAR(128) NOT NULL,
    name                                 VARCHAR(128) NOT NULL,
    position                             VARCHAR(24) NOT NULL DEFAULT 'PREPEND_SYSTEM' CHECK (position IN ('PREPEND_SYSTEM', 'APPEND_SYSTEM')),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_preamble_aead              BYTEA NOT NULL,
    content_sha256                       VARCHAR(64) NOT NULL CHECK (pg_catalog.length(content_sha256) = 64),
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    priority_order                       INTEGER NOT NULL DEFAULT 100 CHECK (priority_order >= 0),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE system_preambles ENABLE ROW LEVEL SECURITY;
ALTER TABLE system_preambles FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON system_preambles FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON system_preambles FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE system_preambles FROM PUBLIC;
GRANT SELECT ON TABLE system_preambles TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE system_preambles TO tanpopo_cp_tenant_app;

-- New table eval_suites (target block, owner transfer guarded below).
-- [093/129] (G6 | SCEN-E | RLS=TENANT) eval_suites — Gateway-native budget-capped evaluation suite definitions (DEC-CAND-10=A, DOM-15, FEAT-091..094, LC-17)
CREATE TABLE eval_suites (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    slug                                 VARCHAR(128) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    eval_mode                            VARCHAR(32) NOT NULL CHECK (eval_mode IN ('DETERMINISTIC_CASSETTE', 'SHADOW_CANARY', 'ONLINE_STRUCTURAL', 'EXTERNAL_RED_TEAM')),
    target_route_id                      VARCHAR(40),
    default_max_budget_picos             NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (default_max_budget_picos >= 0 AND default_max_budget_picos <= 9223372036854775807999999::numeric),
    default_max_budget_micros            BIGINT NOT NULL DEFAULT 0 CHECK (default_max_budget_micros >= 0),
    default_max_budget_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (default_max_budget_pico_rem >= 0 AND default_max_budget_pico_rem <= 999999),
    pass_threshold_bps                   INTEGER NOT NULL DEFAULT 9500 CHECK (pass_threshold_bps >= 0 AND pass_threshold_bps <= 10000),
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    CHECK (default_max_budget_picos = (default_max_budget_micros::numeric * 1000000) + default_max_budget_pico_rem::numeric)
);

ALTER TABLE eval_suites ENABLE ROW LEVEL SECURITY;
ALTER TABLE eval_suites FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON eval_suites FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON eval_suites FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE eval_suites FROM PUBLIC;
GRANT SELECT ON TABLE eval_suites TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE eval_suites TO tanpopo_cp_tenant_app;

-- New table eval_cases (target block, owner transfer guarded below).
-- [094/129] (G6 | SCEN-E | RLS=TENANT) eval_cases — Project-DEK encrypted golden test cases within an evaluation suite (DOM-15, FEAT-091, SPEC-RECON-05)
CREATE TABLE eval_cases (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    suite_id                             VARCHAR(40) NOT NULL,
    case_slug                            VARCHAR(128) NOT NULL,
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_case_aead                  BYTEA NOT NULL,
    expected_rubric_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    case_sha256                          VARCHAR(64) NOT NULL CHECK (pg_catalog.length(case_sha256) = 64),
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, suite_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, suite_id, case_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES eval_suites(org_id, project_id, id) ON DELETE CASCADE
);

ALTER TABLE eval_cases ENABLE ROW LEVEL SECURITY;
ALTER TABLE eval_cases FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON eval_cases FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON eval_cases FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE eval_cases FROM PUBLIC;
GRANT SELECT ON TABLE eval_cases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE eval_cases TO tanpopo_cp_tenant_app;

-- New table eval_runs (target block, owner transfer guarded below).
-- [095/129] (G6 | SCEN-E | RLS=TENANT) eval_runs — Budget-capped evaluation suite runs enforcing settled + active_reserved + next <= max_suite_budget (DOM-15, FEAT-091..094, LC-17)
CREATE TABLE eval_runs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    suite_id                             VARCHAR(40) NOT NULL,
    candidate_deployment_id              VARCHAR(40),
    prompt_version_id                    VARCHAR(40),
    escrow_id                            VARCHAR(40) NOT NULL,
    max_suite_budget_picos               NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (max_suite_budget_picos >= 0 AND max_suite_budget_picos <= 9223372036854775807999999::numeric),
    max_suite_budget_micros              BIGINT NOT NULL DEFAULT 0 CHECK (max_suite_budget_micros >= 0),
    max_suite_budget_pico_rem            INTEGER NOT NULL DEFAULT 0 CHECK (max_suite_budget_pico_rem >= 0 AND max_suite_budget_pico_rem <= 999999),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settled_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    active_reserved_picos                NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (active_reserved_picos >= 0 AND active_reserved_picos <= 9223372036854775807999999::numeric),
    active_reserved_micros               BIGINT NOT NULL DEFAULT 0 CHECK (active_reserved_micros >= 0),
    active_reserved_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (active_reserved_pico_rem >= 0 AND active_reserved_pico_rem <= 999999),
    total_cases                          INTEGER NOT NULL DEFAULT 0 CHECK (total_cases >= 0),
    passed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (passed_cases >= 0),
    failed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (failed_cases >= 0),
    pass_rate_bps                        INTEGER NOT NULL DEFAULT 0 CHECK (pass_rate_bps >= 0 AND pass_rate_bps <= 10000),
    state                                VARCHAR(32) NOT NULL DEFAULT 'QUEUED' CHECK (state IN ('QUEUED', 'RUNNING_BUDGET_CAPPED', 'PASSED', 'FAILED_THRESHOLD', 'HALTED_BUDGET_CAP', 'ABORTED')),
    triggered_by_principal_id            VARCHAR(40),
    started_at_ms                        BIGINT NOT NULL,
    completed_at_ms                      BIGINT,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES eval_suites(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_suite_budget_picos = (max_suite_budget_micros::numeric * 1000000) + max_suite_budget_pico_rem::numeric),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric),
    CHECK (active_reserved_picos = (active_reserved_micros::numeric * 1000000) + active_reserved_pico_rem::numeric)
);

ALTER TABLE eval_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE eval_runs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON eval_runs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON eval_runs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE eval_runs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE eval_runs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE eval_runs TO tanpopo_cp_tenant_app;

-- New table eval_case_results (target block, owner transfer guarded below).
-- [096/129] (G6 | SCEN-E | RLS=TENANT) eval_case_results — Per-case deterministic rubric & structural scoring results (DOM-15, FEAT-091..094, SPEC-RECON-05)
CREATE TABLE eval_case_results (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    run_id                               VARCHAR(40) NOT NULL,
    case_id                              VARCHAR(40) NOT NULL,
    request_id                           VARCHAR(40),
    verdict                              VARCHAR(24) NOT NULL CHECK (verdict IN ('PASS', 'FAIL', 'SKIPPED_BUDGET_CAP', 'ERROR_BLOCKED')),
    score_bps                            INTEGER NOT NULL DEFAULT 0 CHECK (score_bps >= 0 AND score_bps <= 10000),
    latency_ms                           INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    incurred_cost_picos                  NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (incurred_cost_picos >= 0 AND incurred_cost_picos <= 9223372036854775807999999::numeric),
    incurred_cost_micros                 BIGINT NOT NULL DEFAULT 0 CHECK (incurred_cost_micros >= 0),
    incurred_cost_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (incurred_cost_pico_rem >= 0 AND incurred_cost_pico_rem <= 999999),
    failure_diagnostic_code              VARCHAR(64),
    evaluated_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, run_id, id),
    FOREIGN KEY (org_id, project_id, run_id) REFERENCES eval_runs(org_id, project_id, id) ON DELETE CASCADE,
    CHECK (incurred_cost_picos = (incurred_cost_micros::numeric * 1000000) + incurred_cost_pico_rem::numeric)
);

ALTER TABLE eval_case_results ENABLE ROW LEVEL SECURITY;
ALTER TABLE eval_case_results FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON eval_case_results FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON eval_case_results FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE eval_case_results FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE eval_case_results TO tanpopo_dp_app;
GRANT SELECT ON TABLE eval_case_results TO tanpopo_cp_tenant_app;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE mcp_sessions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for mcp_sessions';
END;
BEGIN EXECUTE 'ALTER TABLE mcp_tool_pins OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for mcp_tool_pins';
END;
BEGIN EXECUTE 'ALTER TABLE mcp_drift_reports OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for mcp_drift_reports';
END;
BEGIN EXECUTE 'ALTER TABLE causal_trees OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for causal_trees';
END;
BEGIN EXECUTE 'ALTER TABLE a2a_push_configs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for a2a_push_configs';
END;
BEGIN EXECUTE 'ALTER TABLE prompt_templates OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for prompt_templates';
END;
BEGIN EXECUTE 'ALTER TABLE prompt_versions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for prompt_versions';
END;
BEGIN EXECUTE 'ALTER TABLE prompt_aliases OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for prompt_aliases';
END;
BEGIN EXECUTE 'ALTER TABLE system_preambles OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for system_preambles';
END;
BEGIN EXECUTE 'ALTER TABLE eval_suites OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for eval_suites';
END;
BEGIN EXECUTE 'ALTER TABLE eval_cases OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for eval_cases';
END;
BEGIN EXECUTE 'ALTER TABLE eval_runs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for eval_runs';
END;
BEGIN EXECUTE 'ALTER TABLE eval_case_results OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for eval_case_results';
END;
END $tanpopo_owner$;

-- Target query-plan indexes for Step tables (plain CREATE INDEX; PG16
-- rejects CONCURRENTLY on partitioned parents, cf. TP-IMP-0050 deviation).
CREATE INDEX IF NOT EXISTS idx_causal_trees_root ON causal_trees (org_id, root_request_id, state);
CREATE INDEX IF NOT EXISTS idx_eval_runs_project_state ON eval_runs (org_id, project_id, state, started_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_mcp_sessions_lookup ON mcp_sessions (org_id, project_id, mcp_server_id, virtual_key_id, obo_subject_hash) WHERE state = 'ACTIVE';

