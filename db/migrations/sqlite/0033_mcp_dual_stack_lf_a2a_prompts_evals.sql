-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0051 Step 6 (SQLite 0033) — mcp_dual_stack_lf_a2a_prompts_evals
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

-- DEVIATION: a2a_tasks tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
-- DEVIATION (TP-IMP-0051 objective): a2a_tasks.state CHECK widened to
-- RC9+TASK_STATE_* union for N-1 compatibility until W4 contraction
-- 0036/0016; target contracts carry TASK_STATE_* only.
ALTER TABLE a2a_tasks RENAME TO _a2a_tasks_legacy_0033;
-- [087/129] (G6 | RC9) a2a_tasks — Official Linux Foundation A2A v1.0.0 delegated tasks across all 8 canonical TASK_STATE_* states (RC9 0022 + 0027 + ADR-CAND-26A, LC-15)
CREATE TABLE a2a_tasks (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    agent_endpoint_id                    TEXT NOT NULL CHECK (length(agent_endpoint_id) <= 40),
    caller_virtual_key_id                TEXT NOT NULL CHECK (length(caller_virtual_key_id) <= 40),
    parent_task_id                       TEXT CHECK (parent_task_id IS NULL OR (length(parent_task_id) <= 40)),
    context_id                           TEXT CHECK (context_id IS NULL OR (length(context_id) <= 64)),
    trace_root_id                        TEXT NOT NULL CHECK (length(trace_root_id) <= 64),
    causal_root_id                       TEXT CHECK (causal_root_id IS NULL OR (length(causal_root_id) <= 64)),
    tree_escrow_id                       TEXT CHECK (tree_escrow_id IS NULL OR (length(tree_escrow_id) <= 40)),
    hop_count                            INTEGER NOT NULL DEFAULT 1 CHECK (hop_count >= 1 AND hop_count <= 5),
    call_chain_ids_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(call_chain_ids_json)),
    sub_budget_cap_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(sub_budget_cap_picos) = 'text' AND length(sub_budget_cap_picos) = 38 AND sub_budget_cap_picos NOT GLOB '*[^0-9]*'),
    sub_budget_cap_micros                INTEGER NOT NULL DEFAULT 0 CHECK (sub_budget_cap_micros >= 0),
    sub_budget_cap_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (sub_budget_cap_pico_rem >= 0 AND sub_budget_cap_pico_rem <= 999999),
    settled_cost_picos                   TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_cost_picos) = 'text' AND length(settled_cost_picos) = 38 AND settled_cost_picos NOT GLOB '*[^0-9]*'),
    settled_cost_micros                  INTEGER NOT NULL DEFAULT 0 CHECK (settled_cost_micros >= 0),
    settled_cost_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_cost_pico_rem >= 0 AND settled_cost_pico_rem <= 999999),
    reservation_id                       TEXT CHECK (reservation_id IS NULL OR (length(reservation_id) <= 40)),
    enforced_region                      TEXT CHECK (enforced_region IS NULL OR (length(enforced_region) <= 32)),
    artifacts_json                       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(artifacts_json)),
    history_messages_aead                BLOB,
    downstream_cancel_status             TEXT NOT NULL DEFAULT '' CHECK (length(downstream_cancel_status) <= 32),
    downstream_cancel_detail             TEXT NOT NULL DEFAULT '',
    state                                TEXT NOT NULL DEFAULT 'TASK_STATE_SUBMITTED' CHECK (state IN ('SUBMITTED', 'WORKING', 'INPUT_REQUIRED', 'COMPLETED', 'FAILED', 'CANCELED', 'TASK_STATE_SUBMITTED', 'TASK_STATE_WORKING', 'TASK_STATE_INPUT_REQUIRED', 'TASK_STATE_AUTH_REQUIRED', 'TASK_STATE_COMPLETED', 'TASK_STATE_CANCELED', 'TASK_STATE_FAILED', 'TASK_STATE_REJECTED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    completed_at_ms                      INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, agent_endpoint_id) REFERENCES agent_endpoints(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, caller_virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, parent_task_id) REFERENCES a2a_tasks(org_id, id) ON DELETE RESTRICT
) STRICT;
INSERT INTO a2a_tasks (id, org_id, project_id, env_id, agent_endpoint_id, caller_virtual_key_id, parent_task_id, trace_root_id, hop_count, call_chain_ids_json, sub_budget_cap_picos, sub_budget_cap_micros, settled_cost_picos, settled_cost_micros, reservation_id, enforced_region, artifacts_json, downstream_cancel_status, downstream_cancel_detail, state, version, created_at_ms, updated_at_ms, completed_at_ms)
SELECT id, org_id, project_id, env_id, agent_endpoint_id, caller_virtual_key_id, parent_task_id, trace_root_id, hop_count, call_chain_ids_json, printf('%032d%06d', sub_budget_cap_micros, 0), sub_budget_cap_micros, printf('%032d%06d', settled_cost_micros, 0), settled_cost_micros, reservation_id, enforced_region, artifacts_json, downstream_cancel_status, downstream_cancel_detail, state, version, created_at_ms, updated_at_ms, completed_at_ms
FROM _a2a_tasks_legacy_0033;
DROP TABLE _a2a_tasks_legacy_0033;
CREATE INDEX IF NOT EXISTS idx_a2a_tasks_org_project_state ON a2a_tasks (org_id, project_id, state, created_at_ms);
CREATE TRIGGER trg_a2a_tasks_derive_picos_ins AFTER INSERT ON a2a_tasks BEGIN
    UPDATE a2a_tasks SET sub_budget_cap_picos = printf('%032d%06d', sub_budget_cap_micros, sub_budget_cap_pico_rem), settled_cost_picos = printf('%032d%06d', settled_cost_micros, settled_cost_pico_rem) WHERE rowid = NEW.rowid AND (sub_budget_cap_picos <> (printf('%032d%06d', sub_budget_cap_micros, sub_budget_cap_pico_rem)) OR settled_cost_picos <> (printf('%032d%06d', settled_cost_micros, settled_cost_pico_rem)));
END;
CREATE TRIGGER trg_a2a_tasks_derive_picos_upd AFTER UPDATE OF settled_cost_micros, settled_cost_pico_rem, settled_cost_picos, sub_budget_cap_micros, sub_budget_cap_pico_rem, sub_budget_cap_picos ON a2a_tasks BEGIN
    UPDATE a2a_tasks SET sub_budget_cap_picos = printf('%032d%06d', sub_budget_cap_micros, sub_budget_cap_pico_rem), settled_cost_picos = printf('%032d%06d', settled_cost_micros, settled_cost_pico_rem) WHERE rowid = NEW.rowid AND (sub_budget_cap_picos <> (printf('%032d%06d', sub_budget_cap_micros, sub_budget_cap_pico_rem)) OR settled_cost_picos <> (printf('%032d%06d', settled_cost_micros, settled_cost_pico_rem)));
END;

ALTER TABLE agent_endpoints RENAME TO _agent_endpoints_legacy_0033;
-- [086/129] (G6 | RC9) agent_endpoints — Official LF A2A v1.0.0 registered agent endpoints with JCS+JWS signed AgentCards & reversible RC9 backup (RC9 0022 + ADR-CAND-26A, FEAT-084)
CREATE TABLE agent_endpoints (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    agent_slug                           TEXT NOT NULL CHECK (length(agent_slug) <= 64),
    endpoint_url                         TEXT NOT NULL,
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    credential_id                        TEXT CHECK (credential_id IS NULL OR (length(credential_id) <= 40)),
    data_region                          TEXT NOT NULL CHECK (length(data_region) <= 32),
    a2a_spec_version                     TEXT NOT NULL DEFAULT '1.0' CHECK (length(a2a_spec_version) <= 16),
    agent_card_json                      TEXT NOT NULL CHECK (json_valid(agent_card_json)),
    card_jcs_sha256                      TEXT CHECK (card_jcs_sha256 IS NULL OR (typeof(card_jcs_sha256) = 'text' AND length(card_jcs_sha256) = 64)),
    card_jws_signatures_json             TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(card_jws_signatures_json)),
    allowed_callback_domains_json        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_callback_domains_json)),
    legacy_rc9_agent_card_backup_json    TEXT,
    max_delegation_hops                  INTEGER NOT NULL DEFAULT 5 CHECK (max_delegation_hops >= 1 AND max_delegation_hops <= 5),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, agent_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;
INSERT INTO agent_endpoints (id, org_id, project_id, agent_slug, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, data_region, agent_card_json, max_delegation_hops, status, version, created_at_ms, updated_at_ms)
SELECT id, org_id, project_id, agent_slug, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, data_region, agent_card_json, max_delegation_hops, status, version, created_at_ms, updated_at_ms
FROM _agent_endpoints_legacy_0033;
DROP TABLE _agent_endpoints_legacy_0033;
CREATE INDEX IF NOT EXISTS idx_agent_endpoints_org_project ON agent_endpoints (org_id, project_id, status, agent_slug);

ALTER TABLE mcp_servers RENAME TO _mcp_servers_legacy_0033;
-- [078/129] (G6 | RC9) mcp_servers — Dual-stack MCP servers supporting 2025-* stateful & 2026-07-28 stateless Streamable HTTP + stdio (RC9 0018 + FEAT-075..082, LC-14)
CREATE TABLE mcp_servers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    server_slug                          TEXT NOT NULL CHECK ((length(server_slug) <= 64) AND (server_slug NOT LIKE '%!_!_%' ESCAPE '!')),
    display_name                         TEXT NOT NULL CHECK ((length(display_name) <= 128) AND (length(trim(display_name)) > 0)),
    transport_kind                       TEXT NOT NULL CHECK (transport_kind IN ('STREAMABLE_HTTP', 'STATELESS_HTTP_2026', 'SIDECAR_STDIO', 'TOOL_CONNECTOR_EXT')),
    protocol_version                     TEXT NOT NULL DEFAULT '2026-07-28' CHECK (length(protocol_version) <= 16),
    endpoint_url                         TEXT NOT NULL,
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    origin_allowlist_json                TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(origin_allowlist_json)),
    credential_id                        TEXT CHECK (credential_id IS NULL OR (length(credential_id) <= 40)),
    obo_audience_uri                     TEXT,
    is_external_third_party              INTEGER NOT NULL DEFAULT 0 CHECK (is_external_third_party IN (0, 1)),
    pinning_mode                         TEXT NOT NULL DEFAULT 'STRICT_LOCK' CHECK (pinning_mode IN ('STRICT_LOCK', 'SHADOW_TWIN_CANARY', 'AUTO_REPIN_BENIGN_INTERNAL', 'WARN_ONLY')),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('REGISTERED_UNPROBED', 'ACTIVE_PINNED', 'DRIFT_DETECTED_SHADOW', 'DRIFT_QUARANTINED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'ACTIVE', 'SUSPENDED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, server_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT,
    CHECK (NOT (is_external_third_party = 1 AND pinning_mode = 'AUTO_REPIN_BENIGN_INTERNAL'))
) STRICT;
INSERT INTO mcp_servers (id, org_id, project_id, server_slug, display_name, transport_kind, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, pinning_mode, status, version, created_at_ms, updated_at_ms)
SELECT id, org_id, project_id, server_slug, display_name, transport_kind, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, pinning_mode, status, version, created_at_ms, updated_at_ms
FROM _mcp_servers_legacy_0033;
DROP TABLE _mcp_servers_legacy_0033;

ALTER TABLE mcp_tools RENAME TO _mcp_tools_legacy_0033;
-- [079/129] (G6 | RC9) mcp_tools — MCP tool catalog defaulting unknown operations to mutating/restricted (RC9 0018 + FEAT-076, BRULE-037, 038)
CREATE TABLE mcp_tools (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    tool_name                            TEXT NOT NULL CHECK (length(tool_name) <= 128),
    side_effect_class                    TEXT NOT NULL DEFAULT 'mutating' CHECK (side_effect_class IN ('read_only', 'mutating', 'destructive', 'RESTRICTED')),
    admin_verified_read_only             INTEGER NOT NULL DEFAULT 0 CHECK (admin_verified_read_only IN (0, 1)),
    approved_schema_sha256               TEXT NOT NULL CHECK (typeof(approved_schema_sha256) = 'text' AND length(approved_schema_sha256) = 64),
    observed_schema_sha256               TEXT NOT NULL CHECK (typeof(observed_schema_sha256) = 'text' AND length(observed_schema_sha256) = 64),
    schema_drift_locked                  INTEGER NOT NULL DEFAULT 0 CHECK (schema_drift_locked IN (0, 1)),
    tool_schema_json                     TEXT NOT NULL CHECK (json_valid(tool_schema_json)),
    output_schema_json                   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(output_schema_json)),
    annotations_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(annotations_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, mcp_server_id, tool_name),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO mcp_tools (id, org_id, mcp_server_id, tool_name, side_effect_class, approved_schema_sha256, observed_schema_sha256, schema_drift_locked, tool_schema_json, version, created_at_ms, updated_at_ms)
SELECT id, org_id, mcp_server_id, tool_name, side_effect_class, approved_schema_sha256, observed_schema_sha256, schema_drift_locked, tool_schema_json, version, created_at_ms, updated_at_ms
FROM _mcp_tools_legacy_0033;
DROP TABLE _mcp_tools_legacy_0033;
CREATE INDEX idx_mcp_tools_org_server
    ON mcp_tools (org_id, mcp_server_id, tool_name);

ALTER TABLE approval_requests RENAME TO _approval_requests_legacy_0033;
-- [084/129] (G6 | RC9) approval_requests — SM-06 parameter-bound HITL approval requests (RC9 0019 + 0020 + FEAT-078, FEAT-115)
CREATE TABLE approval_requests (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    action_kind                          TEXT NOT NULL CHECK (action_kind IN ('MCP_DESTRUCTIVE_CALL', 'EXTENSION_ESCALATION', 'BUDGET_OVERRIDE', 'DEBUG_CAPTURE_ENABLE', 'A2A_HIGH_RISK_DELEGATION')),
    requester_virtual_key_id             TEXT CHECK (requester_virtual_key_id IS NULL OR (length(requester_virtual_key_id) <= 40)),
    requester_principal_id               TEXT CHECK (requester_principal_id IS NULL OR (length(requester_principal_id) <= 40)),
    requester_credential_principal_id    TEXT CHECK (requester_credential_principal_id IS NULL OR (length(requester_credential_principal_id) <= 40)),
    approved_mcp_server_id               TEXT CHECK (approved_mcp_server_id IS NULL OR (length(approved_mcp_server_id) <= 40)),
    approved_mcp_tool_id                 TEXT CHECK (approved_mcp_tool_id IS NULL OR (length(approved_mcp_tool_id) <= 40)),
    approved_schema_sha256               TEXT CHECK (approved_schema_sha256 IS NULL OR (typeof(approved_schema_sha256) = 'text' AND length(approved_schema_sha256) = 64)),
    target_identifier                    TEXT NOT NULL CHECK (length(target_identifier) <= 160),
    payload_preview_json                 TEXT NOT NULL,
    params_jcs_sha256                    TEXT NOT NULL CHECK (typeof(params_jcs_sha256) = 'text' AND length(params_jcs_sha256) = 64),
    state                                TEXT NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING', 'APPROVED', 'CONSUMED', 'REJECTED', 'EXPIRED', 'CANCELLED')),
    pre_approval_token_hash              BLOB CHECK (pre_approval_token_hash IS NULL OR length(pre_approval_token_hash) <= 32),
    decided_by_principal_id              TEXT CHECK (decided_by_principal_id IS NULL OR (length(decided_by_principal_id) <= 40)),
    decision_reason                      TEXT,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    decided_at_ms                        INTEGER,
    consumed_at_ms                       INTEGER,
    PRIMARY KEY (id),
    UNIQUE (pre_approval_token_hash),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (requester_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (decided_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, requester_virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE RESTRICT,
    CHECK (decided_by_principal_id IS NULL OR ((requester_principal_id IS NULL OR decided_by_principal_id <> requester_principal_id) AND (requester_credential_principal_id IS NULL OR decided_by_principal_id <> requester_credential_principal_id)))
) STRICT;
INSERT INTO approval_requests (id, org_id, project_id, action_kind, requester_virtual_key_id, requester_principal_id, requester_credential_principal_id, approved_mcp_server_id, approved_mcp_tool_id, approved_schema_sha256, target_identifier, payload_preview_json, params_jcs_sha256, state, pre_approval_token_hash, decided_by_principal_id, decision_reason, version, expires_at_ms, created_at_ms, decided_at_ms, consumed_at_ms)
SELECT id, org_id, project_id, action_kind, requester_virtual_key_id, requester_principal_id, requester_credential_principal_id, approved_mcp_server_id, approved_mcp_tool_id, approved_schema_sha256, target_identifier, payload_preview_json, params_jcs_sha256, state, pre_approval_token_hash, decided_by_principal_id, decision_reason, version, expires_at_ms, created_at_ms, decided_at_ms, consumed_at_ms
FROM _approval_requests_legacy_0033;
DROP TABLE _approval_requests_legacy_0033;

-- [081/129] (G6 | SCEN-E) mcp_sessions — Pooled upstream 2025-* MCP session cache eliminating 4-RPC-per-call overhead (DOM-12, FEAT-075)
CREATE TABLE mcp_sessions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    obo_subject_hash                     TEXT NOT NULL CHECK (typeof(obo_subject_hash) = 'text' AND length(obo_subject_hash) = 64),
    protocol_version                     TEXT NOT NULL CHECK (protocol_version IN ('2025-03-26', '2025-06-18', '2025-11-25', '2026-07-28')),
    sealed_upstream_session_blob         BLOB NOT NULL CHECK (length(sealed_upstream_session_blob) <= 4096),
    sealed_session_nonce                 BLOB NOT NULL CHECK (length(sealed_session_nonce) <= 32),
    negotiated_capabilities_json         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(negotiated_capabilities_json)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'EXPIRED', 'INVALIDATED')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    last_used_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_mcp_sessions_lookup ON mcp_sessions (org_id, project_id, mcp_server_id, virtual_key_id, obo_subject_hash) WHERE state = 'ACTIVE';

-- [082/129] (G6 | SCEN-E) mcp_tool_pins — RFC 8785 JCS cryptographic tool schema pins covering inputSchema, outputSchema & annotations (DOM-12, FEAT-076, LC-14)
CREATE TABLE mcp_tool_pins (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    tool_name                            TEXT NOT NULL CHECK (length(tool_name) <= 128),
    schema_pin_sha256                    TEXT NOT NULL CHECK (typeof(schema_pin_sha256) = 'text' AND length(schema_pin_sha256) = 64),
    canonical_tool_jcs                   TEXT NOT NULL CHECK (json_valid(canonical_tool_jcs)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE_PINNED' CHECK (state IN ('ACTIVE_PINNED', 'SUPERSEDED', 'REVOKED')),
    pinned_by_principal_id               TEXT NOT NULL CHECK (length(pinned_by_principal_id) <= 40),
    approved_by_principal_id             TEXT CHECK (approved_by_principal_id IS NULL OR (length(approved_by_principal_id) <= 40)),
    pinned_at_ms                         INTEGER NOT NULL,
    superseded_at_ms                     INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
) STRICT;

-- [083/129] (G6 | SCEN-E) mcp_drift_reports — Shadow Twin AST drift classification & rug-pull detection reports (INN-11, FEAT-076, LC-14)
CREATE TABLE mcp_drift_reports (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    tool_name                            TEXT NOT NULL CHECK (length(tool_name) <= 128),
    expected_pin_sha256                  TEXT NOT NULL CHECK (typeof(expected_pin_sha256) = 'text' AND length(expected_pin_sha256) = 64),
    observed_pin_sha256                  TEXT NOT NULL CHECK (typeof(observed_pin_sha256) = 'text' AND length(observed_pin_sha256) = 64),
    drift_class                          TEXT NOT NULL CHECK (drift_class IN ('BENIGN_ADDITIVE', 'BREAKING_CONTRACT', 'SUSPECTED_RUG_PULL_HIGH_RISK')),
    ast_diff_jcs                         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(ast_diff_jcs)),
    affected_vkey_count                  INTEGER NOT NULL DEFAULT 0 CHECK (affected_vkey_count >= 0),
    resolution_state                     TEXT NOT NULL DEFAULT 'OPEN_QUARANTINED' CHECK (resolution_state IN ('OPEN_QUARANTINED', 'SHADOW_CANARY', 'APPROVED_REPINNED', 'REJECTED_BLOCKED')),
    resolved_by_principal_id             TEXT CHECK (resolved_by_principal_id IS NULL OR (length(resolved_by_principal_id) <= 40)),
    detected_at_ms                       INTEGER NOT NULL,
    resolved_at_ms                       INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
) STRICT;

-- [085/129] (G6 | SCEN-E) causal_trees — Cross-plane LLM <-> MCP <-> A2A causal execution trees & 1-click swarm abort fences (INN-10, FEAT-087, BRULE-020, 040)
CREATE TABLE causal_trees (
    id                                   TEXT NOT NULL CHECK (length(id) <= 64),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    root_request_id                      TEXT NOT NULL CHECK (length(root_request_id) <= 40),
    root_plane                           TEXT NOT NULL CHECK (root_plane IN ('PROVIDER', 'MCP', 'A2A')),
    initiator_vkey_id                    TEXT NOT NULL CHECK (length(initiator_vkey_id) <= 40),
    tree_escrow_id                       TEXT NOT NULL CHECK (length(tree_escrow_id) <= 40),
    max_hops                             INTEGER NOT NULL DEFAULT 5 CHECK (max_hops >= 1 AND max_hops <= 5),
    max_tree_budget_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(max_tree_budget_picos) = 'text' AND length(max_tree_budget_picos) = 38 AND max_tree_budget_picos NOT GLOB '*[^0-9]*'),
    max_tree_budget_micros               INTEGER NOT NULL DEFAULT 0 CHECK (max_tree_budget_micros >= 0),
    max_tree_budget_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (max_tree_budget_pico_rem >= 0 AND max_tree_budget_pico_rem <= 999999),
    settled_leaf_picos                   TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_leaf_picos) = 'text' AND length(settled_leaf_picos) = 38 AND settled_leaf_picos NOT GLOB '*[^0-9]*'),
    settled_leaf_micros                  INTEGER NOT NULL DEFAULT 0 CHECK (settled_leaf_micros >= 0),
    settled_leaf_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_leaf_pico_rem >= 0 AND settled_leaf_pico_rem <= 999999),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'COMPLETED', 'SWARM_ABORTED', 'BUDGET_EXHAUSTED', 'DEADLINE_EXCEEDED')),
    deadline_at_ms                       INTEGER NOT NULL,
    aborted_by_principal_id              TEXT CHECK (aborted_by_principal_id IS NULL OR (length(aborted_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, tree_escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_tree_budget_picos <= '00000000000009223372036854775807999999' AND max_tree_budget_picos = printf('%032d%06d', max_tree_budget_micros, max_tree_budget_pico_rem)),
    CHECK (settled_leaf_picos <= '00000000000009223372036854775807999999' AND settled_leaf_picos = printf('%032d%06d', settled_leaf_micros, settled_leaf_pico_rem))
) STRICT;
CREATE INDEX IF NOT EXISTS idx_causal_trees_root ON causal_trees (org_id, root_request_id, state);

-- [088/129] (G6 | SCEN-E) a2a_push_configs — SSRF-guarded LF A2A v1.0.0 pushNotificationConfigs bound to transactional outbox (ADR-CAND-26A, FEAT-086)
CREATE TABLE a2a_push_configs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    task_id                              TEXT NOT NULL CHECK (length(task_id) <= 40),
    callback_url                         TEXT NOT NULL,
    signing_secret_credential_id         TEXT NOT NULL CHECK (length(signing_secret_credential_id) <= 40),
    auth_header_scheme                   TEXT NOT NULL DEFAULT 'HMAC_SHA256' CHECK (length(auth_header_scheme) <= 32),
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'PAUSED', 'REVOKED')),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, task_id) REFERENCES a2a_tasks(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, signing_secret_credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [089/129] (G6 | SCEN-E) prompt_templates — Project-scoped native prompt registry templates (DOM-14, FEAT-088, LC-16)
CREATE TABLE prompt_templates (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 128),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    description                          TEXT NOT NULL DEFAULT '',
    latest_version_num                   INTEGER NOT NULL DEFAULT 0 CHECK (latest_version_num >= 0),
    state                                TEXT NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'PUBLISHED_IMMUTABLE', 'ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED', 'ARCHIVED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by_principal_id              TEXT CHECK (created_by_principal_id IS NULL OR (length(created_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

-- [090/129] (G6 | SCEN-E) prompt_versions — Append-only immutable Project-DEK encrypted prompt versions (DOM-14, FEAT-088, BRULE-041, LC-16)
CREATE TABLE prompt_versions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    template_id                          TEXT NOT NULL CHECK (length(template_id) <= 40),
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    content_jcs_sha256                   TEXT NOT NULL CHECK (typeof(content_jcs_sha256) = 'text' AND length(content_jcs_sha256) = 64),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_template_aead              BLOB NOT NULL,
    variables_schema_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(variables_schema_json)),
    model_hints_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(model_hints_json)),
    state                                TEXT NOT NULL DEFAULT 'PUBLISHED_IMMUTABLE' CHECK (state IN ('PUBLISHED_IMMUTABLE', 'DEPRECATED', 'ARCHIVED')),
    published_by_principal_id            TEXT CHECK (published_by_principal_id IS NULL OR (length(published_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, template_id, version_num),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES prompt_templates(org_id, project_id, id) ON DELETE RESTRICT
) STRICT;
CREATE TRIGGER trg_prompt_versions_immutable
BEFORE UPDATE ON prompt_versions
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'prompt_versions_immutable');
END;
CREATE TRIGGER trg_prompt_versions_immutable_del
BEFORE DELETE ON prompt_versions
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'prompt_versions_immutable');
END;

-- [091/129] (G6 | SCEN-E) prompt_aliases — O(1) mutable environment alias pointers (dev/staging/prod) over immutable prompt_versions (DOM-14, FEAT-090, LC-16)
CREATE TABLE prompt_aliases (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    template_id                          TEXT NOT NULL CHECK (length(template_id) <= 40),
    alias_slug                           TEXT NOT NULL CHECK (length(alias_slug) <= 64),
    version_id                           TEXT NOT NULL CHECK (length(version_id) <= 40),
    canary_version_id                    TEXT CHECK (canary_version_id IS NULL OR (length(canary_version_id) <= 40)),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    eval_run_receipt_id                  TEXT CHECK (eval_run_receipt_id IS NULL OR (length(eval_run_receipt_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'ALIAS_BOUND_ACTIVE' CHECK (state IN ('ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_by_principal_id              TEXT CHECK (updated_by_principal_id IS NULL OR (length(updated_by_principal_id) <= 40)),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, template_id, alias_slug),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES prompt_templates(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, version_id) REFERENCES prompt_versions(org_id, project_id, id) ON DELETE RESTRICT
) STRICT;

-- [092/129] (G6 | SCEN-E) system_preambles — Non-security governance system preambles injected via CONTEXT_TRANSFORMER (DOM-14, FEAT-089, SPEC-RECON-05, BRULE-036)
CREATE TABLE system_preambles (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'ROUTE')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    position                             TEXT NOT NULL DEFAULT 'PREPEND_SYSTEM' CHECK (position IN ('PREPEND_SYSTEM', 'APPEND_SYSTEM')),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_preamble_aead              BLOB NOT NULL,
    content_sha256                       TEXT NOT NULL CHECK (typeof(content_sha256) = 'text' AND length(content_sha256) = 64),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    priority_order                       INTEGER NOT NULL DEFAULT 100 CHECK (priority_order >= 0),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [093/129] (G6 | SCEN-E) eval_suites — Gateway-native budget-capped evaluation suite definitions (DEC-CAND-10=A, DOM-15, FEAT-091..094, LC-17)
CREATE TABLE eval_suites (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 128),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    eval_mode                            TEXT NOT NULL CHECK (eval_mode IN ('DETERMINISTIC_CASSETTE', 'SHADOW_CANARY', 'ONLINE_STRUCTURAL', 'EXTERNAL_RED_TEAM')),
    target_route_id                      TEXT CHECK (target_route_id IS NULL OR (length(target_route_id) <= 40)),
    default_max_budget_picos             TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(default_max_budget_picos) = 'text' AND length(default_max_budget_picos) = 38 AND default_max_budget_picos NOT GLOB '*[^0-9]*'),
    default_max_budget_micros            INTEGER NOT NULL DEFAULT 0 CHECK (default_max_budget_micros >= 0),
    default_max_budget_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (default_max_budget_pico_rem >= 0 AND default_max_budget_pico_rem <= 999999),
    pass_threshold_bps                   INTEGER NOT NULL DEFAULT 9500 CHECK (pass_threshold_bps >= 0 AND pass_threshold_bps <= 10000),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    CHECK (default_max_budget_picos <= '00000000000009223372036854775807999999' AND default_max_budget_picos = printf('%032d%06d', default_max_budget_micros, default_max_budget_pico_rem))
) STRICT;

-- [094/129] (G6 | SCEN-E) eval_cases — Project-DEK encrypted golden test cases within an evaluation suite (DOM-15, FEAT-091, SPEC-RECON-05)
CREATE TABLE eval_cases (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    suite_id                             TEXT NOT NULL CHECK (length(suite_id) <= 40),
    case_slug                            TEXT NOT NULL CHECK (length(case_slug) <= 128),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_case_aead                  BLOB NOT NULL,
    expected_rubric_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(expected_rubric_jcs)),
    case_sha256                          TEXT NOT NULL CHECK (typeof(case_sha256) = 'text' AND length(case_sha256) = 64),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, suite_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, suite_id, case_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES eval_suites(org_id, project_id, id) ON DELETE CASCADE
) STRICT;

-- [095/129] (G6 | SCEN-E) eval_runs — Budget-capped evaluation suite runs enforcing settled + active_reserved + next <= max_suite_budget (DOM-15, FEAT-091..094, LC-17)
CREATE TABLE eval_runs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    suite_id                             TEXT NOT NULL CHECK (length(suite_id) <= 40),
    candidate_deployment_id              TEXT CHECK (candidate_deployment_id IS NULL OR (length(candidate_deployment_id) <= 40)),
    prompt_version_id                    TEXT CHECK (prompt_version_id IS NULL OR (length(prompt_version_id) <= 40)),
    escrow_id                            TEXT NOT NULL CHECK (length(escrow_id) <= 40),
    max_suite_budget_picos               TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(max_suite_budget_picos) = 'text' AND length(max_suite_budget_picos) = 38 AND max_suite_budget_picos NOT GLOB '*[^0-9]*'),
    max_suite_budget_micros              INTEGER NOT NULL DEFAULT 0 CHECK (max_suite_budget_micros >= 0),
    max_suite_budget_pico_rem            INTEGER NOT NULL DEFAULT 0 CHECK (max_suite_budget_pico_rem >= 0 AND max_suite_budget_pico_rem <= 999999),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settled_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    active_reserved_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(active_reserved_picos) = 'text' AND length(active_reserved_picos) = 38 AND active_reserved_picos NOT GLOB '*[^0-9]*'),
    active_reserved_micros               INTEGER NOT NULL DEFAULT 0 CHECK (active_reserved_micros >= 0),
    active_reserved_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (active_reserved_pico_rem >= 0 AND active_reserved_pico_rem <= 999999),
    total_cases                          INTEGER NOT NULL DEFAULT 0 CHECK (total_cases >= 0),
    passed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (passed_cases >= 0),
    failed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (failed_cases >= 0),
    pass_rate_bps                        INTEGER NOT NULL DEFAULT 0 CHECK (pass_rate_bps >= 0 AND pass_rate_bps <= 10000),
    state                                TEXT NOT NULL DEFAULT 'QUEUED' CHECK (state IN ('QUEUED', 'RUNNING_BUDGET_CAPPED', 'PASSED', 'FAILED_THRESHOLD', 'HALTED_BUDGET_CAP', 'ABORTED')),
    triggered_by_principal_id            TEXT CHECK (triggered_by_principal_id IS NULL OR (length(triggered_by_principal_id) <= 40)),
    started_at_ms                        INTEGER NOT NULL,
    completed_at_ms                      INTEGER,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES eval_suites(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_suite_budget_picos <= '00000000000009223372036854775807999999' AND max_suite_budget_picos = printf('%032d%06d', max_suite_budget_micros, max_suite_budget_pico_rem)),
    CHECK (settled_picos <= '00000000000009223372036854775807999999' AND settled_picos = printf('%032d%06d', settled_micros, settled_pico_rem)),
    CHECK (active_reserved_picos <= '00000000000009223372036854775807999999' AND active_reserved_picos = printf('%032d%06d', active_reserved_micros, active_reserved_pico_rem))
) STRICT;
CREATE INDEX IF NOT EXISTS idx_eval_runs_project_state ON eval_runs (org_id, project_id, state, started_at_ms DESC);

-- [096/129] (G6 | SCEN-E) eval_case_results — Per-case deterministic rubric & structural scoring results (DOM-15, FEAT-091..094, SPEC-RECON-05)
CREATE TABLE eval_case_results (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    run_id                               TEXT NOT NULL CHECK (length(run_id) <= 40),
    case_id                              TEXT NOT NULL CHECK (length(case_id) <= 40),
    request_id                           TEXT CHECK (request_id IS NULL OR (length(request_id) <= 40)),
    verdict                              TEXT NOT NULL CHECK (verdict IN ('PASS', 'FAIL', 'SKIPPED_BUDGET_CAP', 'ERROR_BLOCKED')),
    score_bps                            INTEGER NOT NULL DEFAULT 0 CHECK (score_bps >= 0 AND score_bps <= 10000),
    latency_ms                           INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    incurred_cost_picos                  TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(incurred_cost_picos) = 'text' AND length(incurred_cost_picos) = 38 AND incurred_cost_picos NOT GLOB '*[^0-9]*'),
    incurred_cost_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (incurred_cost_micros >= 0),
    incurred_cost_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (incurred_cost_pico_rem >= 0 AND incurred_cost_pico_rem <= 999999),
    failure_diagnostic_code              TEXT CHECK (failure_diagnostic_code IS NULL OR (length(failure_diagnostic_code) <= 64)),
    evaluated_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, run_id, id),
    FOREIGN KEY (org_id, project_id, run_id) REFERENCES eval_runs(org_id, project_id, id) ON DELETE CASCADE,
    CHECK (incurred_cost_picos <= '00000000000009223372036854775807999999' AND incurred_cost_picos = printf('%032d%06d', incurred_cost_micros, incurred_cost_pico_rem))
) STRICT;

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
