-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0051 Step 7 (SQLite 0034) — extensions_ui_audit_seals_notifications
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

ALTER TABLE extension_installations RENAME TO _extension_installations_legacy_0034;
-- [036/129] (G7 | RC9) extension_installations — Extension installation state machine LC-18 with staged_by_principal_id & Delta-P consent (RC9 0006 + FEAT-107)
CREATE TABLE extension_installations (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    package_id                           TEXT NOT NULL CHECK (length(package_id) <= 40),
    active_version_id                    TEXT CHECK (active_version_id IS NULL OR (length(active_version_id) <= 40)),
    previous_pinned_version_id           TEXT CHECK (previous_pinned_version_id IS NULL OR (length(previous_pinned_version_id) <= 40)),
    candidate_version_id                 TEXT CHECK (candidate_version_id IS NULL OR (length(candidate_version_id) <= 40)),
    state                                TEXT NOT NULL CHECK (state IN ('DISCOVERED', 'VERIFYING', 'REJECTED_INVALID', 'STAGED_PENDING_CONSENT', 'PENDING_PERMISSION_APPROVAL', 'CANARY_ACTIVE', 'CANCELLED', 'INSTALLED_DISABLED', 'ENABLED_ACTIVE', 'UPDATING_PENDING_RECONSENT', 'DRAINING', 'ROLLED_BACK', 'QUARANTINED', 'UNINSTALLED')),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    approved_permissions_json            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(approved_permissions_json)),
    approved_permissions_sha256          TEXT CHECK (approved_permissions_sha256 IS NULL OR (typeof(approved_permissions_sha256) = 'text' AND length(approved_permissions_sha256) = 64)),
    staged_by_principal_id               TEXT CHECK (staged_by_principal_id IS NULL OR (length(staged_by_principal_id) <= 40)),
    approved_by_principal_id             TEXT CHECK (approved_by_principal_id IS NULL OR (length(approved_by_principal_id) <= 40)),
    approved_at_ms                       INTEGER,
    quarantine_reason                    TEXT,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (package_id),
    FOREIGN KEY (package_id) REFERENCES extension_packages(id) ON DELETE RESTRICT,
    FOREIGN KEY (active_version_id) REFERENCES extension_versions(id),
    FOREIGN KEY (previous_pinned_version_id) REFERENCES extension_versions(id),
    FOREIGN KEY (candidate_version_id) REFERENCES extension_versions(id),
    FOREIGN KEY (staged_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (approved_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL
) STRICT;
INSERT INTO extension_installations (id, package_id, active_version_id, previous_pinned_version_id, candidate_version_id, state, approved_permissions_json, approved_by_principal_id, approved_at_ms, quarantine_reason, version, created_at_ms, updated_at_ms)
SELECT id, package_id, active_version_id, previous_pinned_version_id, candidate_version_id, state, approved_permissions_json, approved_by_principal_id, approved_at_ms, quarantine_reason, version, created_at_ms, updated_at_ms
FROM _extension_installations_legacy_0034;
DROP TABLE _extension_installations_legacy_0034;
CREATE INDEX IF NOT EXISTS idx_extension_installations_state ON extension_installations (state);

ALTER TABLE extension_packages RENAME TO _extension_packages_legacy_0034;
-- [034/129] (G7 | RC9) extension_packages — Extension package catalog across 12 backend/declarative categories (RC9 0006 + FEAT-100, FEAT-105)
CREATE TABLE extension_packages (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    canonical_name                       TEXT NOT NULL CHECK (length(canonical_name) <= 160),
    extension_kind                       TEXT NOT NULL DEFAULT 'PROVIDER_ADAPTER' CHECK (extension_kind IN ('PROVIDER_ADAPTER', 'AUTH_DRIVER', 'AUTH_PROVIDER', 'ROUTING_STRATEGY', 'GUARDRAIL_POLICY', 'GUARDRAIL_PROCESSOR', 'CACHE_STRATEGY', 'CONTEXT_TRANSFORMER', 'TELEMETRY_EXPORTER', 'NOTIFICATION_SINK', 'CATALOG_FEED', 'TOOL_CONNECTOR', 'AGENT_MIDDLEWARE', 'SOLUTION_PACK')),
    publisher_id                         TEXT NOT NULL CHECK (length(publisher_id) <= 128),
    origin_trust_tier                    TEXT NOT NULL CHECK (origin_trust_tier IN ('official', 'verified', 'unverified_external', 'OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED')),
    spdx_license_id                      TEXT NOT NULL DEFAULT 'Apache-2.0' CHECK (length(spdx_license_id) <= 64),
    nutrition_label_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(nutrition_label_jcs)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (canonical_name)
) STRICT;
INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms)
SELECT id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms
FROM _extension_packages_legacy_0034;
DROP TABLE _extension_packages_legacy_0034;

ALTER TABLE extension_versions RENAME TO _extension_versions_legacy_0034;
-- [035/129] (G7 | RC9) extension_versions — Immutable .tpkg versions with JCS File-Tree Merkle digests & ABI v1.1 metadata (RC9 0006 + 0008 + ADR-CAND-04, 11)
CREATE TABLE extension_versions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    package_id                           TEXT NOT NULL CHECK (length(package_id) <= 40),
    semver                               TEXT NOT NULL CHECK (length(semver) <= 64),
    contract_version                     TEXT NOT NULL CHECK (length(contract_version) <= 16),
    abi_version                          TEXT NOT NULL DEFAULT '1.1' CHECK (length(abi_version) <= 16),
    min_gateway_version                  TEXT NOT NULL DEFAULT '>=0.1.0' CHECK (length(min_gateway_version) <= 64),
    core_version_range                   TEXT NOT NULL DEFAULT '>=0.1.0' CHECK (length(core_version_range) <= 64),
    execution_tier                       TEXT NOT NULL CHECK (execution_tier IN ('DECLARATIVE_T1', 'WASM_SANDBOX_T2', 'ISOLATED_SIDECAR_T3')),
    bundle_sha256                        TEXT NOT NULL CHECK (typeof(bundle_sha256) = 'text' AND length(bundle_sha256) = 64),
    tree_merkle_sha256                   TEXT CHECK (tree_merkle_sha256 IS NULL OR (typeof(tree_merkle_sha256) = 'text' AND length(tree_merkle_sha256) = 64)),
    signature_verified                   INTEGER NOT NULL DEFAULT 0 CHECK (signature_verified IN (0, 1)),
    enterprise_signed                    INTEGER NOT NULL DEFAULT 0 CHECK (enterprise_signed IN (0, 1)),
    yanked                               INTEGER NOT NULL DEFAULT 0 CHECK (yanked IN (0, 1)),
    signing_key_fingerprint              TEXT CHECK (signing_key_fingerprint IS NULL OR (length(signing_key_fingerprint) <= 64)),
    enterprise_key_fingerprint           TEXT CHECK (enterprise_key_fingerprint IS NULL OR (length(enterprise_key_fingerprint) <= 64)),
    source_uri                           TEXT NOT NULL,
    manifest_json                        TEXT NOT NULL CHECK (json_valid(manifest_json)),
    sbom_digest                          TEXT CHECK (sbom_digest IS NULL OR (typeof(sbom_digest) = 'text' AND length(sbom_digest) = 64)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (package_id, semver),
    UNIQUE (package_id, bundle_sha256),
    FOREIGN KEY (package_id) REFERENCES extension_packages(id) ON DELETE CASCADE
) STRICT;
INSERT INTO extension_versions (id, package_id, semver, contract_version, core_version_range, execution_tier, bundle_sha256, signature_verified, enterprise_signed, signing_key_fingerprint, enterprise_key_fingerprint, source_uri, manifest_json, sbom_digest, created_at_ms)
SELECT id, package_id, semver, contract_version, core_version_range, execution_tier, bundle_sha256, signature_verified, enterprise_signed, signing_key_fingerprint, enterprise_key_fingerprint, source_uri, manifest_json, sbom_digest, created_at_ms
FROM _extension_versions_legacy_0034;
DROP TABLE _extension_versions_legacy_0034;

ALTER TABLE org_extension_policies RENAME TO _org_extension_policies_legacy_0034;
-- [097/129] (G7 | RC9) org_extension_policies — Per-organization extension enablement & 5-tier trust ceiling policies (RC9 0006 + 0008 + FEAT-108)
CREATE TABLE org_extension_policies (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    package_id                           TEXT NOT NULL CHECK (length(package_id) <= 40),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    org_owner_opt_in                     INTEGER NOT NULL DEFAULT 0 CHECK (org_owner_opt_in IN (0, 1)),
    pinned_installation_id               TEXT CHECK (pinned_installation_id IS NULL OR (length(pinned_installation_id) <= 40)),
    max_allowed_trust_tier               TEXT NOT NULL DEFAULT 'UNVERIFIED' CHECK (max_allowed_trust_tier IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, package_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (package_id) REFERENCES extension_packages(id) ON DELETE CASCADE,
    FOREIGN KEY (pinned_installation_id) REFERENCES extension_installations(id) ON DELETE SET NULL
) STRICT;
INSERT INTO org_extension_policies (org_id, package_id, enabled, org_owner_opt_in, pinned_installation_id, version, created_at_ms, updated_at_ms)
SELECT org_id, package_id, enabled, org_owner_opt_in, pinned_installation_id, version, created_at_ms, updated_at_ms
FROM _org_extension_policies_legacy_0034;
DROP TABLE _org_extension_policies_legacy_0034;
CREATE INDEX IF NOT EXISTS idx_org_ext_policies_pkg_pinned ON org_extension_policies (package_id, org_id, pinned_installation_id);
CREATE INDEX IF NOT EXISTS idx_org_extension_policies_org_enabled ON org_extension_policies (org_id, enabled);

ALTER TABLE marketplace_feed_cursors RENAME TO _marketplace_feed_cursors_legacy_0034;
-- [100/129] (G7 | RC9) marketplace_feed_cursors — TUF anti-freeze & anti-rollback monotonic marketplace feed cursors (RC9 0017 + FEAT-109, 111)
CREATE TABLE marketplace_feed_cursors (
    feed_kind                            TEXT NOT NULL CHECK (feed_kind IN ('index', 'revocations', 'advisories')),
    version_serial                       INTEGER NOT NULL CHECK (version_serial >= 1),
    timestamp_version                    INTEGER NOT NULL DEFAULT 1 CHECK (timestamp_version >= 1),
    snapshot_version                     INTEGER NOT NULL DEFAULT 1 CHECK (snapshot_version >= 1),
    feed_expires_at_ms                   INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (feed_kind)
) STRICT;
INSERT INTO marketplace_feed_cursors (feed_kind, version_serial, feed_expires_at_ms, updated_at_ms)
SELECT feed_kind, version_serial, feed_expires_at_ms, updated_at_ms
FROM _marketplace_feed_cursors_legacy_0034;
DROP TABLE _marketplace_feed_cursors_legacy_0034;

ALTER TABLE marketplace_index_entries RENAME TO _marketplace_index_entries_legacy_0034;
-- [101/129] (G7 | RC9) marketplace_index_entries — Static curated marketplace index entries (RC9 0017 + FEAT-105, 106)
CREATE TABLE marketplace_index_entries (
    package_slug                         TEXT NOT NULL CHECK (length(package_slug) <= 160),
    version                              TEXT NOT NULL CHECK (length(version) <= 64),
    digest                               TEXT NOT NULL CHECK (typeof(digest) = 'text' AND length(digest) = 64),
    oci_uri                              TEXT NOT NULL,
    trust_tier                           TEXT NOT NULL DEFAULT 'OFFICIAL' CHECK (trust_tier IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED')),
    yanked                               INTEGER NOT NULL DEFAULT 0 CHECK (yanked IN (0, 1)),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (package_slug, version)
) STRICT;
INSERT INTO marketplace_index_entries (package_slug, version, digest, oci_uri, updated_at_ms)
SELECT package_slug, version, digest, oci_uri, updated_at_ms
FROM _marketplace_index_entries_legacy_0034;
DROP TABLE _marketplace_index_entries_legacy_0034;

ALTER TABLE request_traces_meta RENAME TO _request_traces_meta_legacy_0034;
-- [102/129] (G7 | RC9) request_traces_meta — Zero-prompt-byte 12-stage request waterfall metadata (monthly partitioned on PG16; RC9 0013 + FEAT-047, 048, BRULE-025)
CREATE TABLE request_traces_meta (
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 40),
    created_at_ms                        INTEGER NOT NULL,
    started_at_ms                        INTEGER NOT NULL,
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    causal_root_id                       TEXT CHECK (causal_root_id IS NULL OR (length(causal_root_id) <= 64)),
    entry_point                          TEXT NOT NULL CHECK (entry_point IN ('unified_http', 'native_http', 'mcp_http', 'a2a_http', 'playground', 'batch_worker', 'realtime_ws', 'eval_runner')),
    otel_trace_id                        TEXT CHECK (otel_trace_id IS NULL OR (typeof(otel_trace_id) = 'text' AND length(otel_trace_id) = 32)),
    route_slug                           TEXT CHECK (route_slug IS NULL OR (length(route_slug) <= 128)),
    selected_deployment_id               TEXT CHECK (selected_deployment_id IS NULL OR (length(selected_deployment_id) <= 40)),
    connection_id                        TEXT CHECK (connection_id IS NULL OR (length(connection_id) <= 40)),
    extension_installation_id            TEXT CHECK (extension_installation_id IS NULL OR (length(extension_installation_id) <= 40)),
    extension_version_id                 TEXT CHECK (extension_version_id IS NULL OR (length(extension_version_id) <= 40)),
    failover_attempts                    INTEGER NOT NULL DEFAULT 0 CHECK (failover_attempts >= 0),
    http_status                          INTEGER NOT NULL,
    canonical_error_code                 TEXT CHECK (canonical_error_code IS NULL OR (length(canonical_error_code) <= 64)),
    proxy_overhead_us                    INTEGER NOT NULL CHECK (proxy_overhead_us >= 0),
    ttft_ms                              INTEGER,
    total_duration_ms                    INTEGER NOT NULL CHECK (total_duration_ms >= 0),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settled_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    cost_state                           TEXT NOT NULL DEFAULT 'NONE' CHECK (cost_state IN ('NONE', 'ACTUAL', 'ESTIMATED', 'UNRECONCILED')),
    waterfall_stages_json                TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(waterfall_stages_json)),
    PRIMARY KEY (org_id, request_id, created_at_ms),
    CHECK (settled_picos <= '00000000000009223372036854775807999999' AND settled_picos = printf('%032d%06d', settled_micros, settled_pico_rem))
) STRICT;
INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, virtual_key_id, entry_point, otel_trace_id, route_slug, selected_deployment_id, connection_id, extension_installation_id, extension_version_id, failover_attempts, http_status, canonical_error_code, proxy_overhead_us, ttft_ms, total_duration_ms, waterfall_stages_json)
SELECT request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, virtual_key_id, entry_point, otel_trace_id, route_slug, selected_deployment_id, connection_id, extension_installation_id, extension_version_id, failover_attempts, http_status, canonical_error_code, proxy_overhead_us, ttft_ms, total_duration_ms, waterfall_stages_json
FROM _request_traces_meta_legacy_0034;
DROP TABLE _request_traces_meta_legacy_0034;
CREATE INDEX IF NOT EXISTS idx_traces_project_time ON request_traces_meta (org_id, project_id, env_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_traces_error_lookup ON request_traces_meta (org_id, canonical_error_code, created_at_ms DESC) WHERE canonical_error_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_ext ON request_traces_meta (extension_installation_id, created_at_ms DESC) WHERE extension_installation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_conn ON request_traces_meta (org_id, connection_id, created_at_ms DESC) WHERE connection_id IS NOT NULL;
CREATE INDEX idx_traces_created_at_ms
    ON request_traces_meta (created_at_ms);

ALTER TABLE admin_change_requests RENAME TO _admin_change_requests_legacy_0034;
-- [107/129] (G7 | RC9) admin_change_requests — Four-Eyes dual-approval change requests bound to JCS digest & target ETag (RC9 0021 + FEAT-068, LC-11)
CREATE TABLE admin_change_requests (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    action_type                          TEXT NOT NULL CHECK (length(action_type) <= 64),
    target_type                          TEXT NOT NULL CHECK (length(target_type) <= 32),
    target_id                            TEXT NOT NULL CHECK (length(target_id) <= 64),
    payload_jcs_json                     TEXT NOT NULL CHECK (json_valid(payload_jcs_json)),
    payload_sha256                       TEXT NOT NULL CHECK (typeof(payload_sha256) = 'text' AND length(payload_sha256) = 64),
    base_etag                            TEXT CHECK (base_etag IS NULL OR (length(base_etag) <= 128)),
    what_if_receipt_id                   TEXT CHECK (what_if_receipt_id IS NULL OR (length(what_if_receipt_id) <= 40)),
    initiator_principal_id               TEXT NOT NULL CHECK (length(initiator_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'PENDING_APPROVAL' CHECK (state IN ('PENDING_APPROVAL', 'APPROVED_EXECUTING', 'EXECUTED', 'REJECTED', 'CANCELLED_BY_PROPOSER', 'EXPIRED_STALE_DIFF', 'PENDING_SECOND_APPROVER', 'APPROVED_APPLIED', 'EXPIRED', 'CANCELLED')),
    decision_reason                      TEXT,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    decided_at_ms                        INTEGER,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (initiator_principal_id) REFERENCES principals(id) ON DELETE RESTRICT,
    FOREIGN KEY (approver_principal_id) REFERENCES principals(id) ON DELETE RESTRICT,
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> initiator_principal_id)
) STRICT;
INSERT INTO admin_change_requests (id, org_id, action_type, target_type, target_id, payload_jcs_json, payload_sha256, initiator_principal_id, approver_principal_id, state, decision_reason, version, expires_at_ms, created_at_ms, decided_at_ms)
SELECT id, org_id, action_type, target_type, target_id, payload_jcs_json, payload_sha256, initiator_principal_id, approver_principal_id, state, decision_reason, version, expires_at_ms, created_at_ms, decided_at_ms
FROM _admin_change_requests_legacy_0034;
DROP TABLE _admin_change_requests_legacy_0034;
CREATE INDEX IF NOT EXISTS idx_admin_change_requests_principals ON admin_change_requests (initiator_principal_id, approver_principal_id);
CREATE INDEX idx_admin_change_requests_org_state
    ON admin_change_requests (org_id, state, created_at_ms DESC);

ALTER TABLE webhook_subscriptions RENAME TO _webhook_subscriptions_legacy_0034;
-- [109/129] (G7 | RC9) webhook_subscriptions — SSRF-guarded outbound webhook & notification channel subscriptions with dual-HMAC rotation (RC9 0019 + FEAT-114)
CREATE TABLE webhook_subscriptions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    target_url                           TEXT NOT NULL,
    target_url_credential_id             TEXT NOT NULL CHECK (length(target_url_credential_id) <= 40),
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    signing_secret_credential_id         TEXT NOT NULL CHECK (length(signing_secret_credential_id) <= 40),
    secondary_signing_credential_id      TEXT CHECK (secondary_signing_credential_id IS NULL OR (length(secondary_signing_credential_id) <= 40)),
    event_types_json                     TEXT NOT NULL CHECK (json_valid(event_types_json)),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, signing_secret_credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, target_url_credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;
INSERT INTO webhook_subscriptions (id, org_id, project_id, name, target_url, target_url_credential_id, allow_private_ip, allowed_cidrs_json, signing_secret_credential_id, event_types_json, enabled, version, created_at_ms, updated_at_ms)
SELECT id, org_id, project_id, name, target_url, target_url_credential_id, allow_private_ip, allowed_cidrs_json, signing_secret_credential_id, event_types_json, enabled, version, created_at_ms, updated_at_ms
FROM _webhook_subscriptions_legacy_0034;
DROP TABLE _webhook_subscriptions_legacy_0034;

-- DEVIATION: target UNIQUE (org_id, domain_event_id, subscription_id)
-- deferred to W7 webhook rewrite (legacy enqueue defaults collide).
ALTER TABLE webhook_event_outbox RENAME TO _webhook_event_outbox_legacy_0034;
-- [110/129] (G7 | RC9) webhook_event_outbox — Deduplicated transactional notification outbox claimed via idx_outbox_org_pending (RC9 0019 + ARCH-016, FND-009, LC-19)
CREATE TABLE webhook_event_outbox (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    domain_event_id                      TEXT NOT NULL DEFAULT '' CHECK (length(domain_event_id) <= 64),
    subscription_id                      TEXT NOT NULL DEFAULT '' CHECK (length(subscription_id) <= 40),
    correlation_key                      TEXT NOT NULL DEFAULT '' CHECK (length(correlation_key) <= 128),
    severity                             TEXT NOT NULL DEFAULT 'INFO' CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    event_type                           TEXT NOT NULL CHECK (length(event_type) <= 64),
    payload_json                         TEXT NOT NULL CHECK (json_valid(payload_json)),
    state                                TEXT NOT NULL DEFAULT 'ENQUEUED_TX' CHECK (state IN ('ENQUEUED_TX', 'DEDUPLICATED_OR_QUIET_HELD', 'DISPATCHING', 'DELIVERED_ACKED', 'RETRY_BACKOFF', 'DEAD_LETTERED', 'REPLAYED')),
    next_attempt_at_ms                   INTEGER NOT NULL DEFAULT 0 CHECK (next_attempt_at_ms >= 0),
    quiet_held_until_ms                  INTEGER,
    created_at_ms                        INTEGER NOT NULL,
    dispatched_at_ms                     INTEGER,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO webhook_event_outbox (id, org_id, project_id, event_type, payload_json, created_at_ms, dispatched_at_ms)
SELECT id, org_id, project_id, event_type, payload_json, created_at_ms, dispatched_at_ms
FROM _webhook_event_outbox_legacy_0034;
DROP TABLE _webhook_event_outbox_legacy_0034;
CREATE INDEX IF NOT EXISTS idx_outbox_org_pending ON webhook_event_outbox (org_id, next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');
CREATE INDEX IF NOT EXISTS idx_webhook_event_outbox_pending ON webhook_event_outbox (next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');

ALTER TABLE webhook_deliveries RENAME TO _webhook_deliveries_legacy_0034;
-- [111/129] (G7 | RC9) webhook_deliveries — Outbound webhook delivery attempts & DLQ replay ledger (RC9 0019 + FEAT-114, LC-19)
CREATE TABLE webhook_deliveries (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    subscription_id                      TEXT NOT NULL CHECK (length(subscription_id) <= 40),
    event_id                             TEXT NOT NULL CHECK (length(event_id) <= 40),
    event_type                           TEXT NOT NULL CHECK (length(event_type) <= 64),
    payload_json                         TEXT NOT NULL CHECK (json_valid(payload_json)),
    attempt_count                        INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    status                               TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'DELIVERED', 'RETRY_SCHEDULED', 'DEAD_LETTER', 'ENQUEUED_TX', 'DISPATCHING', 'DELIVERED_ACKED', 'RETRY_BACKOFF', 'DEAD_LETTERED', 'REPLAYED')),
    next_attempt_at_ms                   INTEGER NOT NULL,
    last_http_status                     INTEGER,
    last_error                           TEXT,
    response_snippet_redacted            TEXT CHECK (response_snippet_redacted IS NULL OR (length(response_snippet_redacted) <= 512)),
    created_at_ms                        INTEGER NOT NULL,
    delivered_at_ms                      INTEGER,
    terminal_at_ms                       INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, subscription_id, event_id),
    FOREIGN KEY (org_id, subscription_id) REFERENCES webhook_subscriptions(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO webhook_deliveries (id, org_id, subscription_id, event_id, event_type, payload_json, attempt_count, status, next_attempt_at_ms, last_http_status, last_error, created_at_ms, delivered_at_ms, terminal_at_ms)
SELECT id, org_id, subscription_id, event_id, event_type, payload_json, attempt_count, status, next_attempt_at_ms, last_http_status, last_error, created_at_ms, delivered_at_ms, terminal_at_ms
FROM _webhook_deliveries_legacy_0034;
DROP TABLE _webhook_deliveries_legacy_0034;
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_queue ON webhook_deliveries (status, next_attempt_at_ms) WHERE status IN ('PENDING', 'RETRY_SCHEDULED', 'RETRY_BACKOFF');
CREATE UNIQUE INDEX idx_webhook_delivery_event_subscription
    ON webhook_deliveries (org_id, subscription_id, event_id);

-- [037/129] (G7 | SCEN-E) extension_ui_descriptors — Framework-independent tanpopo.ui.v1 declarative UI slot schemas rendered by TDS (ADR-CAND-15, FEAT-104)
CREATE TABLE extension_ui_descriptors (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    extension_version_id                 TEXT NOT NULL CHECK (length(extension_version_id) <= 40),
    slot_name                            TEXT NOT NULL CHECK (length(slot_name) <= 64),
    schema_version                       TEXT NOT NULL DEFAULT 'tanpopo.ui.v1' CHECK (length(schema_version) <= 24),
    descriptor_jcs_json                  TEXT NOT NULL CHECK (json_valid(descriptor_jcs_json)),
    descriptor_sha256                    TEXT NOT NULL CHECK (typeof(descriptor_sha256) = 'text' AND length(descriptor_sha256) = 64),
    i18n_catalogs_jcs                    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(i18n_catalogs_jcs)),
    required_permission                  TEXT NOT NULL CHECK (length(required_permission) <= 64),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (extension_version_id, slot_name),
    FOREIGN KEY (extension_version_id) REFERENCES extension_versions(id) ON DELETE CASCADE
) STRICT;

-- [104/129] (G7 | SCEN-E) audit_chain_heads — O(1) row-locked per-org & SYSTEM JCS hash-chain tips eliminating O(M_partitions) scan (ARCH-010, FEAT-070)
CREATE TABLE audit_chain_heads (
    chain_key                            TEXT NOT NULL CHECK (length(chain_key) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    last_seq_no                          INTEGER NOT NULL CHECK (last_seq_no >= 0),
    last_entry_hash                      TEXT NOT NULL CHECK (typeof(last_entry_hash) = 'text' AND length(last_entry_hash) = 64),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (chain_key),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE RESTRICT,
    CHECK ((org_id IS NULL AND chain_key = 'SYSTEM') OR (org_id IS NOT NULL AND chain_key = org_id))
) STRICT;

-- [105/129] (G7 | SCEN-E) audit_partition_seals — Ed25519-signed terminal hash seals for detached/archived monthly audit_events partitions (ARCH-010, ADR-CAND-24, FEAT-051, 070)
CREATE TABLE audit_partition_seals (
    partition_name                       TEXT NOT NULL CHECK (length(partition_name) <= 64),
    chain_key                            TEXT NOT NULL CHECK (length(chain_key) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    window_from_ms                       INTEGER NOT NULL,
    window_to_ms                         INTEGER NOT NULL,
    first_seq_no                         INTEGER NOT NULL CHECK (first_seq_no >= 1),
    terminal_seq_no                      INTEGER NOT NULL CHECK (terminal_seq_no >= 1),
    prev_partition_terminal_hash         TEXT NOT NULL CHECK (typeof(prev_partition_terminal_hash) = 'text' AND length(prev_partition_terminal_hash) = 64),
    terminal_entry_hash                  TEXT NOT NULL CHECK (typeof(terminal_entry_hash) = 'text' AND length(terminal_entry_hash) = 64),
    event_count                          INTEGER NOT NULL CHECK (event_count >= 1),
    ed25519_key_id                       TEXT NOT NULL CHECK (length(ed25519_key_id) <= 64),
    ed25519_seal_sig_b64                 TEXT NOT NULL,
    sealed_at_ms                         INTEGER NOT NULL,
    PRIMARY KEY (partition_name, chain_key),
    CHECK (terminal_seq_no >= first_seq_no AND window_to_ms > window_from_ms),
    CHECK (typeof(ed25519_seal_sig_b64) = 'text' AND length(ed25519_seal_sig_b64) = 88 AND substr(ed25519_seal_sig_b64, 87, 2) = '==' AND substr(ed25519_seal_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_seal_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;
CREATE TRIGGER trg_audit_partition_seals_immutable
BEFORE UPDATE ON audit_partition_seals
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'audit_partition_seals_immutable');
END;
CREATE TRIGGER trg_audit_partition_seals_immutable_del
BEFORE DELETE ON audit_partition_seals
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'audit_partition_seals_immutable');
END;

-- [112/129] (G7 | SCEN-E) notifications_inbox — RBAC-scoped in-app Console notification inbox with storm coalescing (DOC-06 §4.1, FEAT-112, LC-19)
CREATE TABLE notifications_inbox (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    domain_event_id                      TEXT NOT NULL CHECK (length(domain_event_id) <= 64),
    correlation_key                      TEXT NOT NULL CHECK (length(correlation_key) <= 128),
    severity                             TEXT NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    category                             TEXT NOT NULL CHECK (length(category) <= 48),
    required_permission                  TEXT NOT NULL CHECK (length(required_permission) <= 64),
    i18n_title_key                       TEXT NOT NULL CHECK (length(i18n_title_key) <= 128),
    i18n_body_key                        TEXT NOT NULL CHECK (length(i18n_body_key) <= 128),
    redacted_params_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(redacted_params_jcs)),
    deep_link_path                       TEXT NOT NULL CHECK (length(deep_link_path) <= 256),
    occurrence_count                     INTEGER NOT NULL DEFAULT 1 CHECK (occurrence_count >= 1),
    state                                TEXT NOT NULL DEFAULT 'UNREAD' CHECK (state IN ('UNREAD', 'READ', 'ACKNOWLEDGED', 'SNOOZED')),
    snoozed_until_ms                     INTEGER,
    first_seen_at_ms                     INTEGER NOT NULL,
    last_seen_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, domain_event_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_notifications_inbox_org_state ON notifications_inbox (org_id, state, last_seen_at_ms DESC);

-- [113/129] (G7 | SCEN-E) notification_preferences — Per-principal & role-default quiet-hours and digest preferences; CRITICAL floor immutable (DOC-06 §4.1, FEAT-112)
CREATE TABLE notification_preferences (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    channels_matrix_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(channels_matrix_jcs)),
    quiet_hours_start                    TEXT CHECK (quiet_hours_start IS NULL OR (typeof(quiet_hours_start) = 'text' AND length(quiet_hours_start) = 5)),
    quiet_hours_end                      TEXT CHECK (quiet_hours_end IS NULL OR (typeof(quiet_hours_end) = 'text' AND length(quiet_hours_end) = 5)),
    timezone_iana                        TEXT NOT NULL DEFAULT 'UTC' CHECK (length(timezone_iana) <= 64),
    digest_cadence                       TEXT NOT NULL DEFAULT 'IMMEDIATE' CHECK (digest_cadence IN ('IMMEDIATE', 'HOURLY', 'DAILY')),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, principal_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- audit_events immutability triggers (PG parity; RC9 SQLite gap).
CREATE TRIGGER IF NOT EXISTS trg_audit_events_immutable
BEFORE UPDATE ON audit_events
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'audit_events_immutable');
END;
CREATE TRIGGER IF NOT EXISTS trg_audit_events_immutable_del
BEFORE DELETE ON audit_events
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'audit_events_immutable');
END;

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
