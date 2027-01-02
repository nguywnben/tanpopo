-- =============================================================================
-- Tanpopo — Canonical SQLite STRICT Reference Schema (130 tables / 1,786 columns)
-- Unit Ref     : TP-IMP-0051 (FND-011 --db-parity fixture; supersedes the TP-IMP-0003
--                RC9-era 57-table reference). Body extracted verbatim from the frozen
--                live-verified TEEP-04 target contract
--                (docs/teep/04-specifications/contracts/sql/sqlite_strict_v1_target.sql,
--                read-only source) at TP-IMP-0051, with ONE documented deviation:
--                a2a_tasks.state CHECK carries the RC9+TASK_STATE_* union (TP-IMP-0051
--                objective, N-1 compatibility until W4 contraction 0036/0016) instead
--                of the contract's TASK_STATE_*-only list — identical to the migrated
--                chain (db/migrations/sqlite/0033) so fixture and migrations agree.
--                TP-IMP-0060 (DEC-106) adds scim_groups (0037, 8 columns) and
--                idp_federations.metadata_url (0038) — 130 tables / 1,785 columns.
--                TP-IMP-0068 (DEC-106) adds route_policies.routing_config_json
--                (0040) — 130 tables / 1,786 columns.
-- Ledger       : schema_migrations is runner-managed and intentionally outside this
--                129-table catalog (parity is over domain tables only).
-- Dialect      : SQLite 3.37+ STRICT (TEXT/INTEGER/BLOB only, SPEC-RECON-01).
-- Execution    : tools/spikes TestPhysicalSQLiteAndPostgresSchemaParityAndConstraints
--                executes this file live on modernc.org/sqlite;
--                scripts/ci/check.go --db-parity compares its ordered inventory
--                against the live migration chain and db/spec-check/postgres_schema.sql.
-- =============================================================================

-- =============================================================================
-- Tanpopo AI Gateway v1.0.0 (SCEN-E) — Canonical SQLite STRICT Target Schema
-- Mission      : TEEP-04 — Comprehensive Specification Engineering
-- Reconciled   : SPEC-RECON-01..05 (DEC-100, 2026-12-01)
-- Dialect      : SQLite 3.37+ STRICT Mode (modernc.org/sqlite, CGO_ENABLED=0)
-- Base Tables  : Exact 129 Canonical Domain Tables (57 RC9 + 72 SCEN-E)
-- Migration Ldg: Runner-managed schema_migrations table is created by internal/storage/migrate
--                outside the 129 domain table catalog for exact 1:1 parity.
-- Storage Rules: 100% STRICT tables using ONLY TEXT, INTEGER, BLOB (SPEC-RECON-01).
--                Zero IEEE-754 floats; *_picos stored as 38-digit zero-padded ASCII TEXT.
-- =============================================================================

PRAGMA foreign_keys = ON;

-- [001/129] (G1 | SCEN-E) enterprises — Optional top-level Enterprise umbrella governing multiple Organizations (DOM-10, FEAT-066, LC-10)
CREATE TABLE enterprises (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 64),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED')),
    domicile_jurisdiction                TEXT CHECK (domicile_jurisdiction IS NULL OR (length(domicile_jurisdiction) <= 32)),
    governance_ceiling_jcs               TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(governance_ceiling_jcs)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (slug)
) STRICT;

-- [002/129] (G1 | RC9) organizations — Root tenant isolation boundary (RC9 0001 + SCEN-E LC-10, FEAT-039, FEAT-051, FEAT-066, FEAT-074)
CREATE TABLE organizations (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    enterprise_id                        TEXT CHECK (enterprise_id IS NULL OR (length(enterprise_id) <= 40)),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 64),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED', 'DELETING', 'PENDING_ERASURE')),
    default_data_region                  TEXT CHECK (default_data_region IS NULL OR (length(default_data_region) <= 32)),
    min_plugin_trust                     TEXT NOT NULL DEFAULT 'ANY_APPROVED' CHECK (min_plugin_trust IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED', 'OFFICIAL_ONLY', 'VERIFIED_OR_ENTERPRISE_SIGNED', 'VERIFIED_ONLY', 'ANY_APPROVED')),
    require_four_eyes_approval           INTEGER NOT NULL DEFAULT 0 CHECK (require_four_eyes_approval IN (0, 1)),
    billing_timezone                     TEXT NOT NULL DEFAULT 'UTC' CHECK (length(billing_timezone) <= 64),
    deletion_protection                  INTEGER NOT NULL DEFAULT 0 CHECK (deletion_protection IN (0, 1)),
    compliance_profile                   TEXT NOT NULL DEFAULT 'STANDARD' CHECK (compliance_profile IN ('STANDARD', 'EU_AI_ACT_HIGH_RISK', 'HIPAA_COVERED', 'REGULATED_FINANCIAL')),
    retention_config_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(retention_config_json)),
    license_policy_json                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(license_policy_json)),
    witness_org_digest                   TEXT NOT NULL CHECK ((length(witness_org_digest) <= 80) AND (length(witness_org_digest) = 76 AND substr(witness_org_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(witness_org_digest, 13), '0123456789abcdef') = '')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (slug),
    UNIQUE (witness_org_digest),
    FOREIGN KEY (enterprise_id) REFERENCES enterprises(id) ON DELETE SET NULL
) STRICT;

-- [003/129] (G1 | SCEN-E) org_units — Nested organizational units with materialized ancestor path <= depth 6 (DOM-10, FEAT-066, LC-10)
CREATE TABLE org_units (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    parent_org_unit_id                   TEXT CHECK (parent_org_unit_id IS NULL OR (length(parent_org_unit_id) <= 40)),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 64),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    materialized_path                    TEXT NOT NULL CHECK (length(materialized_path) <= 512),
    depth                                INTEGER NOT NULL DEFAULT 1 CHECK (depth >= 1 AND depth <= 6),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, parent_org_unit_id) REFERENCES org_units(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [004/129] (G1 | RC9) projects — Project workspace boundary under Organization / OrgUnit (RC9 0001 + SCEN-E FEAT-066, FEAT-130)
CREATE TABLE projects (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    org_unit_id                          TEXT CHECK (org_unit_id IS NULL OR (length(org_unit_id) <= 40)),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 64),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'EMERGENCY_HALTED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED', 'DELETING', 'PENDING_ERASURE')),
    enforced_region                      TEXT CHECK (enforced_region IS NULL OR (length(enforced_region) <= 32)),
    allow_stateful_threads               INTEGER NOT NULL DEFAULT 0 CHECK (allow_stateful_threads IN (0, 1)),
    default_thread_ttl_ms                INTEGER NOT NULL DEFAULT 86400000 CHECK (default_thread_ttl_ms >= 60000),
    witness_project_digest               TEXT NOT NULL CHECK ((length(witness_project_digest) <= 80) AND (length(witness_project_digest) = 76 AND substr(witness_project_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(witness_project_digest, 13), '0123456789abcdef') = '')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    UNIQUE (witness_project_digest),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, org_unit_id) REFERENCES org_units(org_id, id) ON DELETE SET NULL
) STRICT;

-- [005/129] (G1 | RC9) environments — Environment slice (dev/staging/prod) within a Project (RC9 0001 + 0025)
CREATE TABLE environments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 32),
    display_name                         TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    require_tested_caps                  INTEGER NOT NULL DEFAULT 0 CHECK (require_tested_caps IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

-- [006/129] (G1 | RC9) principals — Administrative & workforce principals with decoupled SYSTEM operator scope (RC9 0005 + ADR-CAND-12 FND-007)
CREATE TABLE principals (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    org_key                              TEXT NOT NULL DEFAULT '__SYSTEM__' CHECK (length(org_key) <= 40),
    scope_kind                           TEXT NOT NULL DEFAULT 'TENANT' CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    kind                                 TEXT NOT NULL CHECK (kind IN ('HUMAN_LOCAL', 'HUMAN_OIDC', 'HUMAN_SAML', 'SERVICE_ACCOUNT', 'ADMIN_SERVICE_TOKEN')),
    email_or_sub                         TEXT NOT NULL CHECK (length(email_or_sub) <= 255),
    display_name                         TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    password_argon2id                    TEXT,
    oidc_issuer                          TEXT,
    idp_federation_id                    TEXT CHECK (idp_federation_id IS NULL OR (length(idp_federation_id) <= 40)),
    scim_external_id                     TEXT CHECK (scim_external_id IS NULL OR (length(scim_external_id) <= 128)),
    mfa_required                         INTEGER NOT NULL DEFAULT 0 CHECK (mfa_required IN (0, 1)),
    password_must_rotate                 INTEGER NOT NULL DEFAULT 0 CHECK (password_must_rotate IN (0, 1)),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DISABLED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    last_login_at_ms                     INTEGER,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (id, scope_kind, org_key),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
) STRICT;

-- [007/129] (G1 | RC9) role_bindings — Multi-scope RBAC role bindings across 6 canonical roles (RC9 0005 + FEAT-066)
CREATE TABLE role_bindings (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    org_key                              TEXT NOT NULL DEFAULT '__SYSTEM__' CHECK (length(org_key) <= 40),
    scope_kind                           TEXT NOT NULL DEFAULT 'TENANT' CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    role_name                            TEXT NOT NULL CHECK (role_name IN ('OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER', 'DEVELOPER')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (principal_id, scope_type, scope_id, role_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    CHECK (((scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') AND scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT') AND scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id)) AND (role_name <> 'OPERATOR' OR (scope_type IN ('INSTANCE', 'SYSTEM') AND scope_kind = 'SYSTEM' AND org_id IS NULL)))
) STRICT;

-- [008/129] (G1 | RC9) member_enrollment_tokens — Single-use time-bounded member enrollment tokens (RC9 0023 / PG 0003)
CREATE TABLE member_enrollment_tokens (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    token_hash                           TEXT NOT NULL CHECK (length(token_hash) <= 64),
    token_sha256                         BLOB CHECK (token_sha256 IS NULL OR length(token_sha256) <= 32),
    issued_by                            TEXT NOT NULL CHECK (length(issued_by) <= 40),
    expires_at_ms                        INTEGER NOT NULL,
    used_at_ms                           INTEGER,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (token_hash),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id) REFERENCES principals(id) ON DELETE CASCADE
) STRICT;

-- [009/129] (G1 | RC9) virtual_keys — Data-plane Virtual Keys vk_tp_* with CIDR, plane & attribution controls (RC9 0005 + 0020 + FEAT-067, LC-04)
CREATE TABLE virtual_keys (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    owner_principal_id                   TEXT CHECK (owner_principal_id IS NULL OR (length(owner_principal_id) <= 40)),
    active_key_recipient_principal_id    TEXT CHECK (active_key_recipient_principal_id IS NULL OR (length(active_key_recipient_principal_id) <= 40)),
    previous_key_recipient_principal_id  TEXT CHECK (previous_key_recipient_principal_id IS NULL OR (length(previous_key_recipient_principal_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    key_prefix                           TEXT NOT NULL CHECK ((length(key_prefix) <= 24) AND (key_prefix LIKE 'vk_tp_%')),
    last_four                            TEXT NOT NULL CHECK (typeof(last_four) = 'text' AND length(last_four) = 4),
    active_key_hash                      BLOB NOT NULL CHECK (length(active_key_hash) <= 32),
    previous_key_hash                    BLOB CHECK (previous_key_hash IS NULL OR length(previous_key_hash) <= 32),
    grace_expires_at_ms                  INTEGER,
    state                                TEXT NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID', 'QUOTA_PAUSED', 'SUSPENDED', 'REVOKED', 'EXPIRED', 'PURGED_METADATA_RETAINED')),
    allowed_planes                       TEXT NOT NULL DEFAULT 'PROVIDER' CHECK (length(allowed_planes) <= 64),
    allowed_models_json                  TEXT NOT NULL DEFAULT '["*"]' CHECK (json_valid(allowed_models_json)),
    allowed_routes_json                  TEXT NOT NULL DEFAULT '["*"]' CHECK (json_valid(allowed_routes_json)),
    allowed_mcp_tools_json               TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_mcp_tools_json)),
    cidr_allowlist_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(cidr_allowlist_json)),
    cost_center                          TEXT CHECK (cost_center IS NULL OR (length(cost_center) <= 64)),
    attribution_tags_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(attribution_tags_json)),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    rpm_limit                            INTEGER CHECK (rpm_limit IS NULL OR (rpm_limit >= 1)),
    tpm_limit                            INTEGER CHECK (tpm_limit IS NULL OR (tpm_limit >= 1)),
    max_concurrent_streams               INTEGER NOT NULL DEFAULT 50 CHECK (max_concurrent_streams >= 1),
    is_ephemeral_playground              INTEGER NOT NULL DEFAULT 0 CHECK (is_ephemeral_playground IN (0, 1)),
    expires_at_ms                        INTEGER,
    revoked_at_ms                        INTEGER,
    revocation_mode                      TEXT CHECK (revocation_mode IS NULL OR revocation_mode IN ('STANDARD', 'EMERGENCY_SECURITY')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (active_key_hash),
    UNIQUE (previous_key_hash),
    FOREIGN KEY (owner_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;

-- [010/129] (G1 | SCEN-E) principal_login_directory — Blind HMAC-SHA256 email login locator queried via tanpopo_lookup_login_candidates (ADR-CAND-12, FEAT-060)
CREATE TABLE principal_login_directory (
    email_hmac                           BLOB NOT NULL CHECK (length(email_hmac) <= 32),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    scope_kind                           TEXT NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    org_key                              TEXT NOT NULL DEFAULT '__SYSTEM__' CHECK (length(org_key) <= 40),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (email_hmac, org_key, principal_id),
    UNIQUE (email_hmac, org_key),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
) STRICT;

-- [011/129] (G1 | SCEN-E) admin_sessions — Cluster-persistent browser admin sessions __Host-tanpopo_session with CSRF & step-up MFA tracking (FEAT-060)
CREATE TABLE admin_sessions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    session_token_sha256                 BLOB NOT NULL CHECK (length(session_token_sha256) = 32),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    scope_kind                           TEXT NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    org_key                              TEXT NOT NULL DEFAULT '__SYSTEM__' CHECK (length(org_key) <= 40),
    csrf_secret_sealed                   BLOB NOT NULL CHECK (length(csrf_secret_sealed) <= 256),
    csrf_nonce                           BLOB NOT NULL CHECK (length(csrf_nonce) <= 32),
    mfa_verified                         INTEGER NOT NULL DEFAULT 0 CHECK (mfa_verified IN (0, 1)),
    mfa_verified_at_ms                   INTEGER,
    ip_prefix                            TEXT CHECK (ip_prefix IS NULL OR (length(ip_prefix) <= 64)),
    user_agent_sha256                    TEXT CHECK (user_agent_sha256 IS NULL OR (typeof(user_agent_sha256) = 'text' AND length(user_agent_sha256) = 64)),
    idle_expires_at_ms                   INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    revoked_at_ms                        INTEGER,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (session_token_sha256),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id)),
    CHECK (created_at_ms > 0 AND idle_expires_at_ms > created_at_ms AND expires_at_ms >= idle_expires_at_ms),
    CHECK ((scope_kind = 'SYSTEM' AND expires_at_ms <= created_at_ms + 28800000) OR (scope_kind = 'TENANT' AND expires_at_ms <= created_at_ms + 86400000)),
    CHECK ((mfa_verified = 0 AND mfa_verified_at_ms IS NULL) OR (mfa_verified = 1 AND mfa_verified_at_ms IS NOT NULL AND mfa_verified_at_ms >= created_at_ms AND mfa_verified_at_ms <= expires_at_ms))
) STRICT;

-- [012/129] (G1 | SCEN-E) mfa_enrollments — WebAuthn/Passkey COSE keys, AEAD-sealed RFC 6238 TOTP secrets & recovery code digests (FEAT-060)
CREATE TABLE mfa_enrollments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    scope_kind                           TEXT NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    org_key                              TEXT NOT NULL DEFAULT '__SYSTEM__' CHECK (length(org_key) <= 40),
    factor_kind                          TEXT NOT NULL CHECK (factor_kind IN ('WEBAUTHN_PASSKEY', 'TOTP_SHA1', 'RECOVERY_CODE_SET')),
    label                                TEXT NOT NULL CHECK (length(label) <= 128),
    sealed_secret_or_cose_key            BLOB NOT NULL CHECK (length(sealed_secret_or_cose_key) <= 4096),
    aead_nonce                           BLOB CHECK (aead_nonce IS NULL OR length(aead_nonce) <= 32),
    webauthn_credential_id               TEXT CHECK (webauthn_credential_id IS NULL OR (length(webauthn_credential_id) <= 255)),
    sign_count                           INTEGER NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
    verified                             INTEGER NOT NULL DEFAULT 0 CHECK (verified IN (0, 1)),
    last_used_at_ms                      INTEGER,
    revoked_at_ms                        INTEGER,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
) STRICT;

-- [013/129] (G1 | SCEN-E) idp_federations — Multi-tenant OIDC PKCE & hardened SAML 2.0 workforce SSO configurations (DOM-10, FEAT-061)
CREATE TABLE idp_federations (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    protocol_kind                        TEXT NOT NULL CHECK (protocol_kind IN ('OIDC_PKCE', 'SAML_2_0')),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 64),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    issuer_url                           TEXT NOT NULL,
    sso_url                              TEXT NOT NULL,
    acs_url                              TEXT NOT NULL,
    client_id                            TEXT CHECK (client_id IS NULL OR (length(client_id) <= 255)),
    secret_credential_id                 TEXT CHECK (secret_credential_id IS NULL OR (length(secret_credential_id) <= 40)),
    pinned_cert_sha256s_json             TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(pinned_cert_sha256s_json)),
    group_role_mappings_json             TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(group_role_mappings_json)),
    enforce_sso_only                     INTEGER NOT NULL DEFAULT 0 CHECK (enforce_sso_only IN (0, 1)),
    handshake_verified                   INTEGER NOT NULL DEFAULT 0 CHECK (handshake_verified IN (0, 1)),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    metadata_url                         TEXT CHECK (metadata_url IS NULL OR length(metadata_url) <= 1024),
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (NOT (enforce_sso_only = 1 AND handshake_verified = 0))
) STRICT;

-- [014/129] (G1 | SCEN-E) scim_tokens — SCIM 2.0 directory bearer tokens scim_tp_* isolated strictly to /scim/v2/* (DOM-10, FEAT-062, LC-04)
CREATE TABLE scim_tokens (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    token_prefix                         TEXT NOT NULL CHECK ((length(token_prefix) <= 24) AND (token_prefix LIKE 'scim_tp_%')),
    token_sha256                         BLOB NOT NULL CHECK (length(token_sha256) <= 32),
    created_by_principal_id              TEXT CHECK (created_by_principal_id IS NULL OR (length(created_by_principal_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'SUSPENDED', 'EXPIRED', 'REVOKED')),
    expires_at_ms                        INTEGER NOT NULL,
    last_used_at_ms                      INTEGER,
    revoked_at_ms                        INTEGER,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (token_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (created_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL
) STRICT;

-- [015/129] (G1 | SCEN-E) wif_trust_policies — Inbound secretless Workload Identity Federation trust policies for /v1/sts/token (DOM-10, FEAT-064)
CREATE TABLE wif_trust_policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    issuer_url                           TEXT NOT NULL,
    audience                             TEXT NOT NULL CHECK (length(audience) <= 255),
    subject_pin_expr                     TEXT NOT NULL CHECK (length(subject_pin_expr) <= 512),
    claim_filter_ast_jcs                 TEXT NOT NULL DEFAULT '{}',
    allowed_planes                       TEXT NOT NULL CHECK ((length(allowed_planes) <= 64) AND (length(trim(allowed_planes)) > 0)),
    allowed_models_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_models_json)),
    allowed_routes_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_routes_json)),
    max_ttl_ms                           INTEGER NOT NULL DEFAULT 900000 CHECK (max_ttl_ms >= 60000 AND max_ttl_ms <= 900000),
    jwks_cache_json                      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(jwks_cache_json)),
    jwks_cached_at_ms                    INTEGER,
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;

-- [016/129] (G1 | SCEN-E) admin_api_tokens — Scoped Personal Access Tokens pat_tp_* and Service Account Keys sak_tp_* (DOM-10, FEAT-065, FND-012, LC-04)
CREATE TABLE admin_api_tokens (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    org_key                              TEXT NOT NULL DEFAULT '__SYSTEM__' CHECK (length(org_key) <= 40),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    scope_kind                           TEXT NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    token_kind                           TEXT NOT NULL CHECK (token_kind IN ('PAT', 'SAK')),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    token_prefix                         TEXT NOT NULL CHECK ((length(token_prefix) <= 24) AND (token_prefix LIKE 'pat_tp_%' OR token_prefix LIKE 'sak_tp_%')),
    last_four                            TEXT NOT NULL CHECK (typeof(last_four) = 'text' AND length(last_four) = 4),
    token_sha256                         BLOB NOT NULL CHECK (length(token_sha256) <= 32),
    scoped_roles_json                    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scoped_roles_json)),
    scoped_project_ids_json              TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scoped_project_ids_json)),
    cidr_allowlist_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(cidr_allowlist_json)),
    state                                TEXT NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'SUSPENDED', 'EXPIRED', 'REVOKED')),
    expires_at_ms                        INTEGER NOT NULL,
    last_used_at_ms                      INTEGER,
    revoked_at_ms                        INTEGER,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (token_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
) STRICT;

-- [017/129] (G1 | SCEN-E) migration_principal_lineage — Reversible lineage audit map for FND-007 org_1 bootstrap OPERATOR decoupling (ADR-CAND-12, DOC-04 §6.3)
CREATE TABLE migration_principal_lineage (
    migration_id                         TEXT NOT NULL CHECK (length(migration_id) <= 40),
    legacy_principal_id                  TEXT NOT NULL CHECK (length(legacy_principal_id) <= 40),
    legacy_org_id                        TEXT NOT NULL CHECK (length(legacy_org_id) <= 40),
    new_system_principal_id              TEXT NOT NULL CHECK (length(new_system_principal_id) <= 40),
    repointed_role_binding_ids_json      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(repointed_role_binding_ids_json)),
    reversible_backup_jcs                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(reversible_backup_jcs)),
    migrated_at_ms                       INTEGER NOT NULL,
    PRIMARY KEY (migration_id),
    UNIQUE (legacy_principal_id, new_system_principal_id)
) STRICT;

-- [018/129] (G2 | SCEN-E) vault_kek_registry — Master KEK lifecycle & KMS provider registry enforcing trg_org_dek_kek_active (ADR-CAND-12, FEAT-059, FND-001, LC-09)
CREATE TABLE vault_kek_registry (
    kek_key_id                           TEXT NOT NULL CHECK (length(kek_key_id) <= 128),
    provider_kind                        TEXT NOT NULL CHECK (provider_kind IN ('LOCAL_ENV', 'AWS_KMS', 'GCP_KMS', 'AZURE_KV', 'VAULT_TRANSIT', 'PKCS11')),
    key_uri                              TEXT NOT NULL,
    state                                TEXT NOT NULL DEFAULT 'STAGED' CHECK (state IN ('STAGED', 'ACTIVE_PRIMARY', 'DECRYPT_ONLY_REWRAPPING', 'RETIRED_SCRUBBED', 'CRYPTO_SHREDDED')),
    envelope_format_version              INTEGER NOT NULL DEFAULT 2 CHECK (envelope_format_version >= 1 AND envelope_format_version <= 2),
    is_primary_wrap_key                  INTEGER NOT NULL DEFAULT 0 CHECK (is_primary_wrap_key IN (0, 1)),
    pending_rotation_obligation          INTEGER NOT NULL DEFAULT 0 CHECK (pending_rotation_obligation IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    activated_at_ms                      INTEGER,
    retired_at_ms                        INTEGER,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (kek_key_id)
) STRICT;

-- [019/129] (G2 | RC9) org_encryption_keys — Organization DEK wrapped under active Master KEK (RC9 0002 + 0004 + FEAT-059, LC-09)
CREATE TABLE org_encryption_keys (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    kek_key_id                           TEXT NOT NULL CHECK (length(kek_key_id) <= 128),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    wrapped_org_dek                      BLOB NOT NULL CHECK (length(wrapped_org_dek) <= 512),
    dek_version                          INTEGER NOT NULL DEFAULT 1 CHECK (dek_version >= 1),
    key_generation                       INTEGER NOT NULL DEFAULT 1 CHECK (key_generation >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    byok_kms_uri                         TEXT,
    created_at_ms                        INTEGER NOT NULL,
    rotated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (kek_key_id) REFERENCES vault_kek_registry(kek_key_id) ON DELETE RESTRICT
) STRICT;

-- [020/129] (G2 | RC9) project_encryption_keys — Project DEK wrapped under Org DEK (RC9 0002 + 0004 + FEAT-059, LC-09)
CREATE TABLE project_encryption_keys (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    org_dek_version                      INTEGER NOT NULL DEFAULT 1 CHECK (org_dek_version >= 1),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    wrapped_project_dek                  BLOB NOT NULL CHECK (length(wrapped_project_dek) <= 512),
    dek_version                          INTEGER NOT NULL DEFAULT 1 CHECK (dek_version >= 1),
    key_generation                       INTEGER NOT NULL DEFAULT 1 CHECK (key_generation >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    created_at_ms                        INTEGER NOT NULL,
    rotated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id),
    FOREIGN KEY (org_id) REFERENCES org_encryption_keys(org_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

-- [021/129] (G2 | RC9) secret_credentials — AEAD-sealed provider, webhook, OAuth, mTLS & OCI credentials (RC9 0002 + FEAT-015)
CREATE TABLE secret_credentials (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    owner_project_id                     TEXT CHECK (owner_project_id IS NULL OR (length(owner_project_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    secret_kind                          TEXT NOT NULL CHECK (secret_kind IN ('API_KEY', 'OAUTH2_TOKEN_SET', 'OAUTH_CLIENT', 'HMAC_SECRET', 'AWS_SIGV4_KEY', 'AWS_CREDENTIALS', 'MTLS_CLIENT_CERT', 'MTLS_KEYPAIR', 'WEBHOOK_HMAC_SECRET', 'WEBHOOK_HMAC', 'OCI_REGISTRY_AUTH', 'GIT_SOURCE_AUTH', 'TELEGRAM_BOT_TOKEN', 'SPOKE_ED25519_KEY')),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    ciphertext                           BLOB NOT NULL,
    bound_audience                       TEXT,
    key_fingerprint                      TEXT NOT NULL CHECK (length(key_fingerprint) <= 64),
    secret_version                       INTEGER NOT NULL DEFAULT 1 CHECK (secret_version >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    rotation_schedule_cron               TEXT CHECK (rotation_schedule_cron IS NULL OR (length(rotation_schedule_cron) <= 64)),
    next_rotation_at_ms                  INTEGER,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, owner_project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;

-- [022/129] (G2 | RC9) vault_key_generations — Monotonic generation counter for Org/Project DEK crypto-shredding fence (RC9 0004)
CREATE TABLE vault_key_generations (
    scope_key                            TEXT NOT NULL CHECK (length(scope_key) <= 160),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    last_generation                      INTEGER NOT NULL CHECK (last_generation >= 1),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (scope_key)
) STRICT;

-- [023/129] (G2 | RC9) vault_shred_requests — Idempotent crypto-shredding request log (RC9 0004)
CREATE TABLE vault_shred_requests (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 128),
    scope_key                            TEXT NOT NULL CHECK (length(scope_key) <= 160),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    target_generation                    INTEGER NOT NULL CHECK (target_generation >= 1),
    status                               TEXT NOT NULL CHECK (status IN ('PENDING_CLEANUP', 'COMPLETED')),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, request_id)
) STRICT;

-- [024/129] (G2 | RC9) vault_pending_shred_cleanups — Crash-recovery outbox for asynchronous post-DEK-shred ciphertext cleanup (RC9 0003 + 0004)
CREATE TABLE vault_pending_shred_cleanups (
    scope_key                            TEXT NOT NULL CHECK (length(scope_key) <= 160),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    shred_epoch                          INTEGER NOT NULL CHECK (shred_epoch >= 1),
    target_generation                    INTEGER NOT NULL DEFAULT 1 CHECK (target_generation >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (scope_key)
) STRICT;

-- [025/129] (G2 | RC9) oauth_authorization_sessions — OAuth 2.1 PKCE S256 & Device Code pending authorization sessions for Provider & MCP (RC9 0016 + FEAT-079)
CREATE TABLE oauth_authorization_sessions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    browser_session_hash                 TEXT NOT NULL CHECK (typeof(browser_session_hash) = 'text' AND length(browser_session_hash) = 64),
    target_kind                          TEXT NOT NULL CHECK (target_kind IN ('PROVIDER_CONNECTION', 'MCP_SERVER')),
    target_id                            TEXT NOT NULL CHECK (length(target_id) <= 40),
    grant_type                           TEXT NOT NULL CHECK (grant_type IN ('AUTHORIZATION_CODE_PKCE', 'DEVICE_CODE', 'CLIENT_CREDENTIALS')),
    state                                TEXT NOT NULL CHECK (length(state) <= 128),
    code_challenge_method                TEXT NOT NULL DEFAULT 'S256' CHECK (code_challenge_method IN ('S256')),
    sealed_code_verifier                 BLOB,
    verifier_nonce                       BLOB,
    device_code                          TEXT CHECK (device_code IS NULL OR (length(device_code) <= 255)),
    user_code                            TEXT CHECK (user_code IS NULL OR (length(user_code) <= 64)),
    verification_uri                     TEXT,
    poll_interval_ms                     INTEGER CHECK (poll_interval_ms IS NULL OR (poll_interval_ms >= 1)),
    last_poll_at_ms                      INTEGER,
    bound_resource_uri                   TEXT,
    session_status                       TEXT NOT NULL DEFAULT 'PENDING' CHECK (session_status IN ('PENDING', 'POLLING', 'COMPLETED', 'EXPIRED', 'CONSUMED', 'FAILED')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (state),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id) REFERENCES principals(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms),
    CHECK (device_code IS NULL),
    CHECK ((grant_type IN ('AUTHORIZATION_CODE_PKCE', 'DEVICE_CODE') AND sealed_code_verifier IS NOT NULL AND verifier_nonce IS NOT NULL) OR (grant_type = 'CLIENT_CREDENTIALS' AND sealed_code_verifier IS NULL AND verifier_nonce IS NULL))
) STRICT;

-- [026/129] (G2 | RC9) oauth_token_states — OAuth 2.1 & RFC 8693 OBO token lifecycle metadata (RC9 0016 + FEAT-013, FEAT-079)
CREATE TABLE oauth_token_states (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    credential_id                        TEXT NOT NULL CHECK (length(credential_id) <= 40),
    bound_principal_id                   TEXT CHECK (bound_principal_id IS NULL OR (length(bound_principal_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'UNBOUND' CHECK (state IN ('UNBOUND', 'AUTHORIZING', 'TOKEN_VALID', 'REFRESHING_SINGLEFLIGHT', 'REFRESH_GRACE_DEGRADED', 'REAUTH_REQUIRED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'INVALIDATED_HOST_CHANGE', 'REVOKED')),
    granted_scopes                       TEXT NOT NULL,
    bound_resource_uri                   TEXT,
    access_expires_at_ms                 INTEGER,
    last_refresh_error                   TEXT CHECK (last_refresh_error IS NULL OR (length(last_refresh_error) <= 128)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, credential_id),
    FOREIGN KEY (bound_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE CASCADE
) STRICT;

-- [027/129] (G2 | RC9) oauth_token_leases — Distributed single-flight refresh lease for OAuth 2.1 credentials (RC9 0016)
CREATE TABLE oauth_token_leases (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    credential_id                        TEXT NOT NULL CHECK (length(credential_id) <= 40),
    lease_owner_node_id                  TEXT NOT NULL CHECK (length(lease_owner_node_id) <= 64),
    lease_token                          TEXT NOT NULL CHECK (length(lease_token) <= 64),
    acquired_at_ms                       INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, credential_id),
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > acquired_at_ms)
) STRICT;

-- [028/129] (G2 | SCEN-E) subject_privacy_salts — Per-(org, project, subject) pseudonymization salts wrapped under Project DEK for O(1) GDPR erasure (ADR-CAND-24, FEAT-135, LC-10)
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

-- [029/129] (G2 | SCEN-E) hpke_debug_capsules — Recipient-HPKE-sealed (P-256 / MLKEM768-P256) <=72h failure debug capsules (DOM-23, FEAT-134, LC-13)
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

-- [030/129] (G2 | SCEN-E) data_classification_policies — Jurisdiction-aware PII classification & RAM-only reversible tokenization rules (DOM-23, FEAT-136)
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

-- [031/129] (G2 | SCEN-E) legal_hold_matters — 5-Dimension Scoped WORM Legal-Hold Matters with Dual-Custody & Matter-HPKE (ADR-CAND-24, FEAT-137, LC-12)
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

-- [032/129] (G2 | SCEN-E) legal_hold_custodians — Normalized per-(matter, project, custodian psu_*) scope bindings for O(1) non-blanket erasure checks (ADR-CAND-24)
CREATE TABLE legal_hold_custodians (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    matter_id                            TEXT NOT NULL CHECK (length(matter_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    custodian_pseudonym                  TEXT NOT NULL CHECK (length(custodian_pseudonym) <= 48),
    added_at_ms                          INTEGER NOT NULL,
    PRIMARY KEY (org_id, matter_id, project_id, custodian_pseudonym),
    FOREIGN KEY (org_id, matter_id) REFERENCES legal_hold_matters(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [033/129] (G2 | SCEN-E) tombstone_witness_entries — Zero-PII 8-kind cryptographic erasure & revocation Tombstone Witness mirror (ADR-CAND-27, BRULE-055, GPT6-LUNA-T04-01)
CREATE TABLE tombstone_witness_entries (
    witness_seq                          INTEGER NOT NULL CHECK (witness_seq >= 1),
    instance_id                          TEXT NOT NULL CHECK (length(instance_id) <= 64),
    prev_entry_sha256                    TEXT NOT NULL CHECK (typeof(prev_entry_sha256) = 'text' AND length(prev_entry_sha256) = 64),
    entry_jcs_sha256                     TEXT NOT NULL CHECK (typeof(entry_jcs_sha256) = 'text' AND length(entry_jcs_sha256) = 64),
    occurred_at_ms                       INTEGER NOT NULL,
    tombstone_kind                       TEXT NOT NULL CHECK (tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED', 'MASTER_KEK_RETIRED', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')),
    org_id_digest                        TEXT NOT NULL CHECK (length(org_id_digest) <= 80),
    project_id_digest                    TEXT CHECK (project_id_digest IS NULL OR (length(project_id_digest) <= 80)),
    target_ref_digest                    TEXT NOT NULL CHECK (length(target_ref_digest) <= 80),
    max_fenced_generation                INTEGER NOT NULL DEFAULT 1 CHECK (max_fenced_generation >= 1),
    payload_jcs_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload_jcs_json)),
    ed25519_key_id                       TEXT NOT NULL CHECK (length(ed25519_key_id) <= 64),
    ed25519_sig_b64                      TEXT NOT NULL,
    new_key_pop_sig_b64                  TEXT,
    state                                TEXT NOT NULL CHECK (state IN ('PREPARED_PENDING_WITNESS', 'APPLIED_AND_SYNCED')),
    external_witness_uri                 TEXT,
    witness_synced_at_ms                 INTEGER,
    PRIMARY KEY (witness_seq),
    UNIQUE (entry_jcs_sha256),
    CHECK (org_id_digest = 'SYSTEM' OR (length(org_id_digest) = 76 AND substr(org_id_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(org_id_digest, 13), '0123456789abcdef') = '')),
    CHECK (project_id_digest IS NULL OR (length(project_id_digest) = 76 AND substr(project_id_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(project_id_digest, 13), '0123456789abcdef') = '')),
    CHECK (target_ref_digest = 'SYSTEM' OR (length(target_ref_digest) = 76 AND substr(target_ref_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(target_ref_digest, 13), '0123456789abcdef') = '')),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = ''),
    CHECK (new_key_pop_sig_b64 IS NULL OR (typeof(new_key_pop_sig_b64) = 'text' AND length(new_key_pop_sig_b64) = 88 AND substr(new_key_pop_sig_b64, 87, 2) = '==' AND substr(new_key_pop_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(new_key_pop_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')),
    CHECK ((witness_seq = 1 AND tombstone_kind = 'WITNESS_GENESIS_ANCHOR' AND prev_entry_sha256 = '0000000000000000000000000000000000000000000000000000000000000000') OR (witness_seq >= 2 AND tombstone_kind <> 'WITNESS_GENESIS_ANCHOR' AND prev_entry_sha256 <> '0000000000000000000000000000000000000000000000000000000000000000')),
    CHECK ((tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'MASTER_KEK_RETIRED', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') AND org_id_digest = 'SYSTEM' AND project_id_digest IS NULL) OR (tombstone_kind IN ('ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED') AND org_id_digest <> 'SYSTEM' AND target_ref_digest <> 'SYSTEM' AND payload_jcs_json = '{}' AND new_key_pop_sig_b64 IS NULL)),
    CHECK ((tombstone_kind IN ('WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') AND target_ref_digest = 'SYSTEM' AND new_key_pop_sig_b64 IS NOT NULL) OR (tombstone_kind NOT IN ('WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') AND new_key_pop_sig_b64 IS NULL)),
    CHECK ((state = 'PREPARED_PENDING_WITNESS' AND external_witness_uri IS NULL AND witness_synced_at_ms IS NULL) OR (state = 'APPLIED_AND_SYNCED' AND external_witness_uri IS NOT NULL AND instr(external_witness_uri, '://') > 1 AND witness_synced_at_ms IS NOT NULL AND witness_synced_at_ms >= occurred_at_ms))
) STRICT;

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

-- [038/129] (G3 | RC9) provider_adapters — Installed provider dialect adapters (RC9 0007 + FEAT-009, FEAT-010)
CREATE TABLE provider_adapters (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    installation_id                      TEXT NOT NULL CHECK (length(installation_id) <= 40),
    adapter_slug                         TEXT NOT NULL CHECK (length(adapter_slug) <= 64),
    native_prefix                        TEXT CHECK (native_prefix IS NULL OR (length(native_prefix) <= 64)),
    supported_dialects_json              TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(supported_dialects_json)),
    allowed_hosts_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_hosts_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (installation_id, adapter_slug),
    FOREIGN KEY (installation_id) REFERENCES extension_installations(id) ON DELETE CASCADE
) STRICT;

-- [039/129] (G3 | RC9) provider_connections — Tenant provider connections with residency, BAA, ZDR & LC-01 drain lifecycle (RC9 0007 + FEAT-013, 014, 069)
CREATE TABLE provider_connections (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    owner_project_id                     TEXT CHECK (owner_project_id IS NULL OR (length(owner_project_id) <= 40)),
    adapter_id                           TEXT NOT NULL CHECK (length(adapter_id) <= 40),
    credential_id                        TEXT CHECK (credential_id IS NULL OR (length(credential_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    endpoint_base_url                    TEXT NOT NULL,
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    data_region                          TEXT NOT NULL CHECK (length(data_region) <= 32),
    baa_covered                          INTEGER NOT NULL DEFAULT 0 CHECK (baa_covered IN (0, 1)),
    upstream_zdr_verified                INTEGER NOT NULL DEFAULT 0 CHECK (upstream_zdr_verified IN (0, 1)),
    billing_mode                         TEXT NOT NULL CHECK (billing_mode IN ('COMMERCIAL_API', 'SELF_HOSTED_INFRA')),
    auth_mode                            TEXT NOT NULL DEFAULT 'API_KEY' CHECK (auth_mode IN ('NONE', 'API_KEY', 'OAUTH2', 'AWS_SIGV4', 'WORKLOAD_IDENTITY', 'MTLS', 'CUSTOM_SIGN')),
    state                                TEXT NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'UNVERIFIED', 'VALIDATING', 'ACTIVE', 'DEGRADED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'SUSPENDED_BY_ADMIN', 'REVOKED', 'ARCHIVED')),
    sub_state                            TEXT CHECK (sub_state IS NULL OR (length(sub_state) <= 32)),
    drain_timeout_ms                     INTEGER NOT NULL DEFAULT 90000 CHECK (drain_timeout_ms >= 0 AND drain_timeout_ms <= 300000),
    shared_project_ids_json              TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(shared_project_ids_json)),
    config_json                          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (adapter_id) REFERENCES provider_adapters(id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, owner_project_id) REFERENCES projects(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [040/129] (G2 | RC9) connection_secret_bindings — Multi-slot connection secret bindings for BlindHostCredentialBroker (RC9 0007)
CREATE TABLE connection_secret_bindings (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    slot_name                            TEXT NOT NULL CHECK (length(slot_name) <= 64),
    credential_id                        TEXT NOT NULL CHECK (length(credential_id) <= 40),
    inject_mode                          TEXT NOT NULL DEFAULT 'HOST_BLIND_INJECT' CHECK (inject_mode IN ('HOST_BLIND_INJECT', 'HOST_CRYPTO_SIGN', 'MTLS_HANDSHAKE')),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, connection_id, slot_name),
    FOREIGN KEY (org_id, connection_id) REFERENCES provider_connections(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [041/129] (G3 | SCEN-E) model_intelligence_packs — Signed .tpmpack model intelligence bundles with Ed25519 provenance (DOM-03, FEAT-018)
CREATE TABLE model_intelligence_packs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    pack_version                         TEXT NOT NULL CHECK (length(pack_version) <= 64),
    source_kind                          TEXT NOT NULL CHECK (source_kind IN ('EMBEDDED_BASELINE', 'SIGNED_COURIER_IMPORT', 'SCHEDULED_FEED')),
    manifest_jcs_json                    TEXT NOT NULL CHECK (json_valid(manifest_jcs_json)),
    manifest_sha256                      TEXT NOT NULL CHECK (typeof(manifest_sha256) = 'text' AND length(manifest_sha256) = 64),
    ed25519_key_id                       TEXT NOT NULL CHECK (length(ed25519_key_id) <= 64),
    ed25519_sig_b64                      TEXT NOT NULL,
    model_count                          INTEGER NOT NULL DEFAULT 0 CHECK (model_count >= 0),
    imported_by_principal_id             TEXT CHECK (imported_by_principal_id IS NULL OR (length(imported_by_principal_id) <= 40)),
    imported_at_ms                       INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (pack_version),
    UNIQUE (manifest_sha256),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

-- [042/129] (G3 | RC9) logical_models — Logical model catalog with sunset radar & SPDX license gate metadata (RC9 0007 + 0025 + FEAT-021..023, LC-02)
CREATE TABLE logical_models (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    canonical_slug                       TEXT NOT NULL CHECK (length(canonical_slug) <= 128),
    display_name                         TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    modality_kind                        TEXT NOT NULL CHECK (modality_kind IN ('CHAT', 'EMBEDDING', 'RERANK', 'MULTIMODAL', 'AUDIO', 'IMAGE', 'VIDEO', 'OCR', 'MODERATION', 'FIM')),
    context_window                       INTEGER NOT NULL CHECK (context_window >= 1),
    max_output_tokens                    INTEGER NOT NULL CHECK (max_output_tokens >= 0),
    base_capabilities_json               TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(base_capabilities_json)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    spdx_license_id                      TEXT CHECK (spdx_license_id IS NULL OR (length(spdx_license_id) <= 64)),
    license_class                        TEXT NOT NULL DEFAULT 'PROPRIETARY_COMMERCIAL' CHECK (license_class IN ('PROPRIETARY_COMMERCIAL', 'OPEN_PERMISSIVE', 'OPEN_RESTRICTED_JURISDICTION', 'NON_COMMERCIAL_RESEARCH')),
    restricted_jurisdictions_json        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(restricted_jurisdictions_json)),
    output_distillation_prohibited       INTEGER NOT NULL DEFAULT 0 CHECK (output_distillation_prohibited IN (0, 1)),
    sunset_at_ms                         INTEGER,
    replacement_model_slug               TEXT CHECK (replacement_model_slug IS NULL OR (length(replacement_model_slug) <= 128)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [043/129] (G3 | RC9) model_deployments — Concrete upstream model deployments with SM-04 breaker & LC-02 lifecycle (RC9 0007 + FEAT-019..021)
CREATE TABLE model_deployments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    logical_model_id                     TEXT NOT NULL CHECK (length(logical_model_id) <= 40),
    upstream_model_name                  TEXT NOT NULL CHECK (length(upstream_model_name) <= 160),
    native_dialect                       TEXT CHECK (native_dialect IS NULL OR (length(native_dialect) <= 32)),
    capability_overrides_json            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(capability_overrides_json)),
    assurance_level                      TEXT NOT NULL DEFAULT 'DECLARED' CHECK (assurance_level IN ('DECLARED', 'TESTED', 'VERIFIED')),
    availability_scope                   TEXT NOT NULL DEFAULT 'ACCOUNT_ENTITLED' CHECK (availability_scope IN ('ACCOUNT_ENTITLED', 'REFERENCE_CATALOG', 'CUSTOM_DEPLOYMENT')),
    pricing_nano_usd_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(pricing_nano_usd_json)),
    active_rate_card_version_id          TEXT CHECK (active_rate_card_version_id IS NULL OR (length(active_rate_card_version_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'PROVISIONED' CHECK (state IN ('PROVISIONED', 'ACTIVE_HEALTHY', 'THROTTLED_COOLDOWN', 'CIRCUIT_OPEN_UNHEALTHY', 'HALF_OPEN_PROBING', 'DRAINING_MAINTENANCE', 'DISABLED', 'DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'RETIRED', 'DELETED')),
    lifecycle_state                      TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (lifecycle_state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    cooldown_until_ms                    INTEGER,
    connect_timeout_ms                   INTEGER NOT NULL DEFAULT 5000 CHECK (connect_timeout_ms >= 1),
    first_byte_timeout_ms                INTEGER NOT NULL DEFAULT 30000 CHECK (first_byte_timeout_ms >= 1),
    idle_chunk_timeout_ms                INTEGER NOT NULL DEFAULT 15000 CHECK (idle_chunk_timeout_ms >= 1),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (logical_model_id) REFERENCES logical_models(id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, connection_id) REFERENCES provider_connections(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [044/129] (G3 | SCEN-E) rate_card_versions — Immutable 4-layer precedence Rate Card v3 versions (ADR-CAND-08, FEAT-017, FEAT-020, BRULE-006)
CREATE TABLE rate_card_versions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    deployment_id                        TEXT CHECK (deployment_id IS NULL OR (length(deployment_id) <= 40)),
    logical_model_id                     TEXT CHECK (logical_model_id IS NULL OR (length(logical_model_id) <= 40)),
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    precedence_layer                     INTEGER NOT NULL CHECK (precedence_layer >= 1 AND precedence_layer <= 4),
    zero_cost_posture                    TEXT NOT NULL DEFAULT 'NONE' CHECK (zero_cost_posture IN ('NONE', 'SELF_HOSTED_ZERO_COST', 'COMMERCIAL_ZERO_RATE')),
    contract_ref_memo                    TEXT CHECK (contract_ref_memo IS NULL OR (length(contract_ref_memo) <= 255)),
    jcs_sha256                           TEXT NOT NULL CHECK (typeof(jcs_sha256) = 'text' AND length(jcs_sha256) = 64),
    effective_from_ms                    INTEGER NOT NULL,
    effective_until_ms                   INTEGER,
    created_by_principal_id              TEXT CHECK (created_by_principal_id IS NULL OR (length(created_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (logical_model_id) REFERENCES logical_models(id) ON DELETE RESTRICT
) STRICT;

-- [045/129] (G3 | SCEN-E) rate_card_tiers — Multi-unit bracketed pico-USD rate tiers across 17 canonical meters (ADR-CAND-08, SPEC-RECON-05, FEAT-017)
CREATE TABLE rate_card_tiers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    rate_card_version_id                 TEXT NOT NULL CHECK (length(rate_card_version_id) <= 40),
    unit_kind                            TEXT NOT NULL CHECK (unit_kind IN ('INPUT_TOKEN', 'OUTPUT_TOKEN', 'CACHE_READ_5M', 'CACHE_READ_1H', 'CACHE_WRITE', 'CACHE_WRITE_5M', 'CACHE_WRITE_1H', 'REASONING_TOKEN', 'AUDIO_IN_MS', 'AUDIO_OUT_MS', 'IMAGE_COUNT', 'IMAGE_MPX', 'VIDEO_MS', 'OCR_PAGE', 'TTS_UTF8_CHAR', 'SEARCH_GROUNDING_QUERY', 'RERANK_SEARCH', 'MCP_TOOL_CALL')),
    service_tier                         TEXT NOT NULL DEFAULT 'STANDARD' CHECK (service_tier IN ('STANDARD', 'BATCH', 'PRIORITY', 'FLEX', 'PROVISIONED_PTU')),
    min_context_tokens                   INTEGER NOT NULL DEFAULT 0 CHECK (min_context_tokens >= 0),
    max_context_tokens                   INTEGER CHECK (max_context_tokens IS NULL OR (max_context_tokens >= 1)),
    rate_picos_per_unit                  TEXT NOT NULL CHECK (typeof(rate_picos_per_unit) = 'text' AND length(rate_picos_per_unit) = 38 AND rate_picos_per_unit NOT GLOB '*[^0-9]*'),
    unit_denominator                     INTEGER NOT NULL DEFAULT 1000000,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (rate_card_version_id) REFERENCES rate_card_versions(id) ON DELETE CASCADE,
    CHECK (unit_denominator IN (1, 1000, 1000000))
) STRICT;

-- [046/129] (G3 | SCEN-E) catalog_price_quarantines — Anti-poisoning quarantine queue for >25% feed price swings or unexpected 0-rate flips (FEAT-018, BRULE-007)
CREATE TABLE catalog_price_quarantines (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    deployment_id                        TEXT CHECK (deployment_id IS NULL OR (length(deployment_id) <= 40)),
    pack_id                              TEXT CHECK (pack_id IS NULL OR (length(pack_id) <= 40)),
    active_rate_card_version_id          TEXT NOT NULL CHECK (length(active_rate_card_version_id) <= 40),
    candidate_rates_jcs                  TEXT NOT NULL CHECK (json_valid(candidate_rates_jcs)),
    max_delta_bps                        INTEGER NOT NULL CHECK (max_delta_bps >= 0),
    quarantine_reason                    TEXT NOT NULL CHECK (length(quarantine_reason) <= 255),
    state                                TEXT NOT NULL DEFAULT 'PENDING_FINOPS_REVIEW' CHECK (state IN ('PENDING_FINOPS_REVIEW', 'APPROVED_PROMOTED', 'REJECTED_PINNED')),
    reviewed_by_principal_id             TEXT CHECK (reviewed_by_principal_id IS NULL OR (length(reviewed_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    reviewed_at_ms                       INTEGER,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (active_rate_card_version_id) REFERENCES rate_card_versions(id) ON DELETE RESTRICT
) STRICT;

-- [047/129] (G3 | SCEN-E) ptu_capacity_commitments — Provisioned Throughput Unit (PTU) capacity commitments & spillover thresholds (DOC-02 §3.3, FEAT-016, FEAT-040)
CREATE TABLE ptu_capacity_commitments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    deployment_id                        TEXT NOT NULL CHECK (length(deployment_id) <= 40),
    committed_tpm                        INTEGER NOT NULL CHECK (committed_tpm >= 0),
    committed_rpm                        INTEGER NOT NULL CHECK (committed_rpm >= 0),
    hourly_commitment_picos              TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(hourly_commitment_picos) = 'text' AND length(hourly_commitment_picos) = 38 AND hourly_commitment_picos NOT GLOB '*[^0-9]*'),
    hourly_commitment_micros             INTEGER NOT NULL DEFAULT 0 CHECK (hourly_commitment_micros >= 0),
    hourly_commitment_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (hourly_commitment_pico_rem >= 0 AND hourly_commitment_pico_rem <= 999999),
    soft_spillover_utilization_pct       INTEGER NOT NULL DEFAULT 90 CHECK (soft_spillover_utilization_pct >= 1 AND soft_spillover_utilization_pct <= 100),
    priority_headroom_pct                INTEGER NOT NULL DEFAULT 10 CHECK (priority_headroom_pct >= 0 AND priority_headroom_pct <= 50),
    disallow_payg_spillover              INTEGER NOT NULL DEFAULT 0 CHECK (disallow_payg_spillover IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (deployment_id),
    FOREIGN KEY (org_id, deployment_id) REFERENCES model_deployments(org_id, id) ON DELETE CASCADE,
    CHECK (hourly_commitment_picos <= '00000000000009223372036854775807999999' AND hourly_commitment_picos = printf('%032d%06d', hourly_commitment_micros, hourly_commitment_pico_rem))
) STRICT;

-- [048/129] (G3 | RC9) policies — Monotonic 6-scope ABAC, residency, rate-limit & guardrail policies (RC9 0010 + ADR-CAND-09, FEAT-063)
CREATE TABLE policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'VIRTUAL_KEY')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    policy_type                          TEXT NOT NULL CHECK (policy_type IN ('MODEL_ALLOWLIST', 'DATA_RESIDENCY', 'RATE_LIMIT', 'GUARDRAIL', 'MCP_GOVERNANCE', 'RESPONSE_CACHE', 'ABAC_EXPRESSION', 'LICENSE_COMPLIANCE')),
    failure_mode                         TEXT NOT NULL DEFAULT 'FAIL_CLOSED' CHECK (failure_mode IN ('FAIL_CLOSED', 'FAIL_OPEN')),
    rules_json                           TEXT NOT NULL CHECK (json_valid(rules_json)),
    expression_ast_jcs                   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(expression_ast_jcs)),
    priority_rank                        INTEGER NOT NULL DEFAULT 100 CHECK (priority_rank >= 0),
    compliance_profile                   TEXT NOT NULL DEFAULT 'STANDARD' CHECK (length(compliance_profile) <= 32),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [049/129] (G3 | RC9) route_policies — Intelligent routing policies with conditional AST, hedging & prompt-cache rules (RC9 0011 + 0015 + FEAT-024..035, LC-03)
CREATE TABLE route_policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    route_slug                           TEXT NOT NULL CHECK (length(route_slug) <= 128),
    strategy                             TEXT NOT NULL DEFAULT 'PRIORITY_FAILOVER' CHECK (strategy IN ('PRIORITY_FAILOVER', 'WEIGHTED_ROUND_ROBIN', 'WEIGHTED', 'LOWEST_COST', 'LOWEST_LATENCY_EWMA', 'PREFIX_AFFINITY_CONSISTENT_HASH', 'HYBRID_GPU_BURST', 'WASM_CUSTOM_SCORER')),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DRAFT', 'SIMULATED', 'CANARY_ACTIVE', 'ACTIVE', 'DISABLED', 'SUPERSEDED', 'DELETED')),
    max_failover_hops                    INTEGER NOT NULL DEFAULT 3 CHECK (max_failover_hops >= 0 AND max_failover_hops <= 5),
    request_timeout_ms                   INTEGER NOT NULL DEFAULT 60000 CHECK (request_timeout_ms >= 500 AND request_timeout_ms <= 300000),
    required_region                      TEXT CHECK (required_region IS NULL OR (length(required_region) <= 32)),
    conditional_rules_ast_jcs            TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(conditional_rules_ast_jcs)),
    hedging_config_json                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(hedging_config_json)),
    context_overflow_policy              TEXT NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (context_overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_SLIDING_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL')),
    upstream_prompt_cache_policy         TEXT NOT NULL DEFAULT 'OFF' CHECK (upstream_prompt_cache_policy IN ('OFF', 'AUTO_5M_DEFAULT', 'EXTENDED_1H_OPT_IN')),
    semantic_cache_policy_json           TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(semantic_cache_policy_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    routing_config_json                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(routing_config_json) AND json_type(routing_config_json) = 'object'),
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, env_id, route_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;

-- [050/129] (G3 | RC9) route_targets — Ordered deployment targets & canary weights per route (RC9 0011 + FEAT-024)
CREATE TABLE route_targets (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    route_id                             TEXT NOT NULL CHECK (length(route_id) <= 40),
    deployment_id                        TEXT NOT NULL CHECK (length(deployment_id) <= 40),
    priority_order                       INTEGER NOT NULL,
    weight                               INTEGER NOT NULL DEFAULT 100 CHECK (weight >= 0),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    is_spillover_fallback                INTEGER NOT NULL DEFAULT 0 CHECK (is_spillover_fallback IN (0, 1)),
    PRIMARY KEY (org_id, route_id, deployment_id),
    FOREIGN KEY (org_id, route_id) REFERENCES route_policies(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, deployment_id) REFERENCES model_deployments(org_id, id) ON DELETE RESTRICT
) STRICT;

-- [051/129] (G3 | RC9) config_changelog — Monotonic configuration delta journal driving O(k_mutated) Snapshot.Refresh (RC9 0001 + 0026 + ARCH-006)
CREATE TABLE config_changelog (
    config_epoch                         INTEGER PRIMARY KEY CHECK (config_epoch >= 1),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    entity_kind                          TEXT NOT NULL CHECK (length(entity_kind) <= 32),
    entity_id                            TEXT NOT NULL CHECK (length(entity_id) <= 128),
    mutation_type                        TEXT NOT NULL CHECK (mutation_type IN ('UPSERT', 'DELETE', 'REVOKE', 'QUARANTINE', 'KEY_ROTATE', 'SHRED')),
    emergency                            INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1)),
    created_at_ms                        INTEGER NOT NULL
) STRICT;

-- [052/129] (G3 | RC9) response_cache_entries — Project-DEK AEAD-encrypted exact response cache entries (RC9 0021 + FEAT-044)
CREATE TABLE response_cache_entries (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    cache_key_sha256                     TEXT NOT NULL CHECK (typeof(cache_key_sha256) = 'text' AND length(cache_key_sha256) = 64),
    model_deployment_id                  TEXT NOT NULL CHECK (length(model_deployment_id) <= 40),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    ciphertext                           BLOB NOT NULL,
    policy_version                       INTEGER NOT NULL DEFAULT 1 CHECK (policy_version >= 1),
    residency_zone                       TEXT NOT NULL DEFAULT 'GLOBAL' CHECK (length(residency_zone) <= 32),
    created_at_ms                        INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, cache_key_sha256),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;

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

-- [055/129] (G4 | RC9) budget_ledgers — Hierarchical Uint128Pico budget ledgers conserving HardCap across 7 balance buckets (RC9 0012 + 0026 + ADR-CAND-08, 22)
CREATE TABLE budget_ledgers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 128),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'PRINCIPAL', 'VIRTUAL_KEY')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    period_kind                          TEXT NOT NULL CHECK (period_kind IN ('DAILY', 'WEEKLY', 'MONTHLY', 'QUARTERLY', 'TOTAL_LIFETIME')),
    period_start_ms                      INTEGER NOT NULL,
    period_end_ms                        INTEGER NOT NULL,
    billing_timezone                     TEXT NOT NULL DEFAULT 'UTC' CHECK (length(billing_timezone) <= 64),
    hard_limit_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(hard_limit_picos) = 'text' AND length(hard_limit_picos) = 38 AND hard_limit_picos NOT GLOB '*[^0-9]*'),
    hard_limit_micros                    INTEGER NOT NULL DEFAULT 0 CHECK (hard_limit_micros >= 0),
    hard_limit_pico_rem                  INTEGER NOT NULL DEFAULT 0 CHECK (hard_limit_pico_rem >= 0 AND hard_limit_pico_rem <= 999999),
    reserved_hold_picos                  TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(reserved_hold_picos) = 'text' AND length(reserved_hold_picos) = 38 AND reserved_hold_picos NOT GLOB '*[^0-9]*'),
    reserved_hold_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (reserved_hold_micros >= 0),
    reserved_hold_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (reserved_hold_pico_rem >= 0 AND reserved_hold_pico_rem <= 999999),
    settled_actual_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_actual_picos) = 'text' AND length(settled_actual_picos) = 38 AND settled_actual_picos NOT GLOB '*[^0-9]*'),
    settled_exact_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (settled_exact_micros >= 0),
    settled_actual_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (settled_actual_pico_rem >= 0 AND settled_actual_pico_rem <= 999999),
    settled_estimated_picos              TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_estimated_picos) = 'text' AND length(settled_estimated_picos) = 38 AND settled_estimated_picos NOT GLOB '*[^0-9]*'),
    settled_estimated_micros             INTEGER NOT NULL DEFAULT 0 CHECK (settled_estimated_micros >= 0),
    settled_estimated_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (settled_estimated_pico_rem >= 0 AND settled_estimated_pico_rem <= 999999),
    settled_unreconciled_picos           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_unreconciled_picos) = 'text' AND length(settled_unreconciled_picos) = 38 AND settled_unreconciled_picos NOT GLOB '*[^0-9]*'),
    settled_unreconciled_micros          INTEGER NOT NULL DEFAULT 0 CHECK (settled_unreconciled_micros >= 0),
    settled_unreconciled_pico_rem        INTEGER NOT NULL DEFAULT 0 CHECK (settled_unreconciled_pico_rem >= 0 AND settled_unreconciled_pico_rem <= 999999),
    durable_escrow_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(durable_escrow_picos) = 'text' AND length(durable_escrow_picos) = 38 AND durable_escrow_picos NOT GLOB '*[^0-9]*'),
    durable_escrow_micros                INTEGER NOT NULL DEFAULT 0 CHECK (durable_escrow_micros >= 0),
    durable_escrow_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (durable_escrow_pico_rem >= 0 AND durable_escrow_pico_rem <= 999999),
    quarantined_uncertain_picos          TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(quarantined_uncertain_picos) = 'text' AND length(quarantined_uncertain_picos) = 38 AND quarantined_uncertain_picos NOT GLOB '*[^0-9]*'),
    quarantined_uncertain_micros         INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_micros >= 0),
    quarantined_uncertain_pico_rem       INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_pico_rem >= 0 AND quarantined_uncertain_pico_rem <= 999999),
    negative_carryover_picos             TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(negative_carryover_picos) = 'text' AND length(negative_carryover_picos) = 38 AND negative_carryover_picos NOT GLOB '*[^0-9]*'),
    negative_carryover_micros            INTEGER NOT NULL DEFAULT 0 CHECK (negative_carryover_micros >= 0),
    negative_carryover_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (negative_carryover_pico_rem >= 0 AND negative_carryover_pico_rem <= 999999),
    soft_alert_thresholds_pct_json       TEXT NOT NULL DEFAULT '[50, 80, 100]' CHECK (json_valid(soft_alert_thresholds_pct_json)),
    last_alerted_threshold_pct           INTEGER NOT NULL DEFAULT 0 CHECK (last_alerted_threshold_pct >= 0),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, scope_type, scope_id, period_kind, period_start_ms),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (period_end_ms > period_start_ms),
    CHECK (hard_limit_picos <= '00000000000009223372036854775807999999' AND hard_limit_picos = printf('%032d%06d', hard_limit_micros, hard_limit_pico_rem)),
    CHECK (reserved_hold_picos <= '00000000000009223372036854775807999999' AND reserved_hold_picos = printf('%032d%06d', reserved_hold_micros, reserved_hold_pico_rem)),
    CHECK (settled_actual_picos <= '00000000000009223372036854775807999999' AND settled_actual_picos = printf('%032d%06d', settled_exact_micros, settled_actual_pico_rem)),
    CHECK (settled_estimated_picos <= '00000000000009223372036854775807999999' AND settled_estimated_picos = printf('%032d%06d', settled_estimated_micros, settled_estimated_pico_rem)),
    CHECK (settled_unreconciled_picos <= '00000000000009223372036854775807999999' AND settled_unreconciled_picos = printf('%032d%06d', settled_unreconciled_micros, settled_unreconciled_pico_rem)),
    CHECK (durable_escrow_picos <= '00000000000009223372036854775807999999' AND durable_escrow_picos = printf('%032d%06d', durable_escrow_micros, durable_escrow_pico_rem)),
    CHECK (quarantined_uncertain_picos <= '00000000000009223372036854775807999999' AND quarantined_uncertain_picos = printf('%032d%06d', quarantined_uncertain_micros, quarantined_uncertain_pico_rem)),
    CHECK (negative_carryover_picos <= '00000000000009223372036854775807999999' AND negative_carryover_picos = printf('%032d%06d', negative_carryover_micros, negative_carryover_pico_rem))
) STRICT;

-- [056/129] (G4 | RC9) budget_reservations — Phase-1 rational-ceiling pre-holds stamped with billing_period_ref_ms (RC9 0012 + ADR-CAND-08, 22, FND-005)
CREATE TABLE budget_reservations (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    state                                TEXT NOT NULL CHECK (state IN ('RESERVATION_HELD', 'ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED', 'RESERVED_HOLD', 'RELEASED_UNUSED', 'STREAMING_ACCRUING', 'SETTLED_EXACT', 'SETTLED_UNMETERED_FLAGGED', 'EXPIRED_RECLAIMED')),
    hold_picos                           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(hold_picos) = 'text' AND length(hold_picos) = 38 AND hold_picos NOT GLOB '*[^0-9]*'),
    hold_micros                          INTEGER NOT NULL DEFAULT 0 CHECK (hold_micros >= 0),
    hold_pico_rem                        INTEGER NOT NULL DEFAULT 0 CHECK (hold_pico_rem >= 0 AND hold_pico_rem <= 999999),
    billing_period_ref_ms                INTEGER NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    holder_id                            TEXT CHECK (holder_id IS NULL OR (length(holder_id) <= 128)),
    fencing_epoch                        INTEGER NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1),
    dispatched_upstream                  INTEGER NOT NULL DEFAULT 0 CHECK (dispatched_upstream IN (0, 1)),
    lease_expires_at_ms                  INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, request_id),
    CHECK (hold_picos <= '00000000000009223372036854775807999999' AND hold_picos = printf('%032d%06d', hold_micros, hold_pico_rem))
) STRICT;

-- [057/129] (G4 | RC9) budget_reservation_ledgers — Join mapping reservations across ancestor/descendant budget ledgers (RC9 0012 + 0026)
CREATE TABLE budget_reservation_ledgers (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    reservation_id                       TEXT NOT NULL CHECK (length(reservation_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    held_picos                           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(held_picos) = 'text' AND length(held_picos) = 38 AND held_picos NOT GLOB '*[^0-9]*'),
    held_micros                          INTEGER NOT NULL DEFAULT 0 CHECK (held_micros >= 0),
    held_pico_rem                        INTEGER NOT NULL DEFAULT 0 CHECK (held_pico_rem >= 0 AND held_pico_rem <= 999999),
    billing_period_ref_ms                INTEGER NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    PRIMARY KEY (org_id, reservation_id, ledger_id),
    FOREIGN KEY (org_id, reservation_id) REFERENCES budget_reservations(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (held_picos <= '00000000000009223372036854775807999999' AND held_picos = printf('%032d%06d', held_micros, held_pico_rem))
) STRICT;

-- [058/129] (G4 | SCEN-E) budget_lease_allocations — Epoch-fenced pod/cell/Valkey budget slice leases with EXPIRED_UNCERTAIN_QUARANTINED conservation (ADR-CAND-22, DOC-03 §2.2)
CREATE TABLE budget_lease_allocations (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    holder_kind                          TEXT NOT NULL CHECK (holder_kind IN ('DP_POD', 'REGIONAL_CELL', 'VALKEY_LWM_POOL')),
    holder_id                            TEXT NOT NULL CHECK (length(holder_id) <= 128),
    fencing_epoch                        INTEGER NOT NULL CHECK (fencing_epoch >= 1),
    valkey_run_id                        TEXT CHECK (valkey_run_id IS NULL OR (length(valkey_run_id) <= 64)),
    parent_cell_id                       TEXT CHECK (parent_cell_id IS NULL OR (length(parent_cell_id) <= 64)),
    granted_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(granted_picos) = 'text' AND length(granted_picos) = 38 AND granted_picos NOT GLOB '*[^0-9]*'),
    granted_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (granted_micros >= 0),
    granted_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (granted_pico_rem >= 0 AND granted_pico_rem <= 999999),
    settled_from_slice_picos             TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_from_slice_picos) = 'text' AND length(settled_from_slice_picos) = 38 AND settled_from_slice_picos NOT GLOB '*[^0-9]*'),
    settled_from_slice_micros            INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_micros >= 0),
    settled_from_slice_rem               INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_rem >= 0 AND settled_from_slice_rem <= 999999),
    quarantined_picos                    TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(quarantined_picos) = 'text' AND length(quarantined_picos) = 38 AND quarantined_picos NOT GLOB '*[^0-9]*'),
    quarantined_micros                   INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_micros >= 0),
    quarantined_pico_rem                 INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_pico_rem >= 0 AND quarantined_pico_rem <= 999999),
    state                                TEXT NOT NULL CHECK (state IN ('ACTIVE', 'LWM_DRAINING', 'SURRENDERED', 'EXPIRED_UNCERTAIN_QUARANTINED', 'SETTLED_UNRECONCILED_EXPOSURE')),
    lease_expires_at_ms                  INTEGER NOT NULL,
    quarantine_deadline_ms               INTEGER,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, ledger_id, holder_kind, holder_id, fencing_epoch),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (granted_picos <= '00000000000009223372036854775807999999' AND granted_picos = printf('%032d%06d', granted_micros, granted_pico_rem)),
    CHECK (settled_from_slice_picos <= '00000000000009223372036854775807999999' AND settled_from_slice_picos = printf('%032d%06d', settled_from_slice_micros, settled_from_slice_rem)),
    CHECK (quarantined_picos <= '00000000000009223372036854775807999999' AND quarantined_picos = printf('%032d%06d', quarantined_micros, quarantined_pico_rem))
) STRICT;

-- [059/129] (G4 | SCEN-E) budget_escrows — Durable long-lived escrows for /v1/batches, /v1/realtime, async media, A2A trees & eval runs (ADR-CAND-22, BRULE-018, LC-05)
CREATE TABLE budget_escrows (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    escrow_kind                          TEXT NOT NULL CHECK (escrow_kind IN ('BATCH_ESCROW', 'SESSION_ESCROW', 'TREE_ESCROW', 'MEDIA_ESCROW', 'EVAL_ESCROW')),
    owner_resource_id                    TEXT NOT NULL CHECK (length(owner_resource_id) <= 64),
    billing_period_ref_ms                INTEGER NOT NULL,
    escrowed_picos                       TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(escrowed_picos) = 'text' AND length(escrowed_picos) = 38 AND escrowed_picos NOT GLOB '*[^0-9]*'),
    escrowed_micros                      INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_micros >= 0),
    escrowed_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_pico_rem >= 0 AND escrowed_pico_rem <= 999999),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settled_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    released_picos                       TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(released_picos) = 'text' AND length(released_picos) = 38 AND released_picos NOT GLOB '*[^0-9]*'),
    released_micros                      INTEGER NOT NULL DEFAULT 0 CHECK (released_micros >= 0),
    released_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (released_pico_rem >= 0 AND released_pico_rem <= 999999),
    state                                TEXT NOT NULL DEFAULT 'ESCROW_ACTIVE' CHECK (state IN ('ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos <= '00000000000009223372036854775807999999' AND escrowed_picos = printf('%032d%06d', escrowed_micros, escrowed_pico_rem)),
    CHECK (settled_picos <= '00000000000009223372036854775807999999' AND settled_picos = printf('%032d%06d', settled_micros, settled_pico_rem)),
    CHECK (released_picos <= '00000000000009223372036854775807999999' AND released_picos = printf('%032d%06d', released_micros, released_pico_rem))
) STRICT;

-- [060/129] (G4 | RC9) valkey_hold_checkpoints — Periodic SQL checkpoints of Valkey LWM hold pools bound to valkey_run_id (RC9 0012 + 0026 + ADR-CAND-22)
CREATE TABLE valkey_hold_checkpoints (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    node_id                              TEXT NOT NULL CHECK (length(node_id) <= 64),
    valkey_run_id                        TEXT NOT NULL DEFAULT '' CHECK (length(valkey_run_id) <= 64),
    fencing_epoch                        INTEGER NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1),
    active_hold_picos                    TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(active_hold_picos) = 'text' AND length(active_hold_picos) = 38 AND active_hold_picos NOT GLOB '*[^0-9]*'),
    active_hold_micro_usd                INTEGER NOT NULL DEFAULT 0 CHECK (active_hold_micro_usd >= 0),
    active_hold_pico_rem                 INTEGER NOT NULL DEFAULT 0 CHECK (active_hold_pico_rem >= 0 AND active_hold_pico_rem <= 999999),
    active_inflight_streams              INTEGER NOT NULL DEFAULT 0 CHECK (active_inflight_streams >= 0),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, ledger_id, node_id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (active_hold_picos <= '00000000000009223372036854775807999999' AND active_hold_picos = printf('%032d%06d', active_hold_micro_usd, active_hold_pico_rem))
) STRICT;

-- [061/129] (G4 | RC9) usage_settlements — Append-only immutable financial settlement ledger (monthly partitioned on PG16; RC9 0012 + ADR-CAND-08, BRULE-018, 020)
CREATE TABLE usage_settlements (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    settled_at_ms                        INTEGER NOT NULL,
    billing_period_ref_ms                INTEGER NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 40),
    reservation_id                       TEXT CHECK (reservation_id IS NULL OR (length(reservation_id) <= 40)),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    org_unit_id                          TEXT CHECK (org_unit_id IS NULL OR (length(org_unit_id) <= 40)),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    cost_center                          TEXT CHECK (cost_center IS NULL OR (length(cost_center) <= 64)),
    causal_root_id                       TEXT CHECK (causal_root_id IS NULL OR (length(causal_root_id) <= 64)),
    is_leaf_execution                    INTEGER NOT NULL DEFAULT 1 CHECK (is_leaf_execution IN (0, 1)),
    plane                                TEXT NOT NULL CHECK (plane IN ('PROVIDER', 'MCP', 'A2A')),
    deployment_id                        TEXT CHECK (deployment_id IS NULL OR (length(deployment_id) <= 40)),
    logical_model_slug                   TEXT CHECK (logical_model_slug IS NULL OR (length(logical_model_slug) <= 128)),
    rate_card_version_id                 TEXT CHECK (rate_card_version_id IS NULL OR (length(rate_card_version_id) <= 40)),
    capacity_tier                        TEXT NOT NULL DEFAULT 'PAYG' CHECK (capacity_tier IN ('PAYG', 'PROVISIONED', 'PAYG_SPILLOVER', 'BATCH')),
    billing_mode                         TEXT NOT NULL CHECK (billing_mode IN ('COMMERCIAL_API', 'SELF_HOSTED_INFRA')),
    usage_accuracy                       TEXT NOT NULL CHECK (usage_accuracy IN ('EXACT', 'ACTUAL', 'ESTIMATED', 'UNMETERED_FLAGGED', 'UNRECONCILED')),
    input_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens                        INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens                    INTEGER NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cache_write_tokens                   INTEGER NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    reasoning_tokens                     INTEGER NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
    platform_fee_bps                     INTEGER NOT NULL DEFAULT 0 CHECK (platform_fee_bps >= 0 AND platform_fee_bps <= 10000),
    media_usage_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(media_usage_json)),
    applied_pricing_snapshot_json        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(applied_pricing_snapshot_json)),
    total_cost_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(total_cost_picos) = 'text' AND length(total_cost_picos) = 38 AND total_cost_picos NOT GLOB '*[^0-9]*'),
    total_cost_micros                    INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_micros >= 0),
    total_cost_pico_rem                  INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_pico_rem >= 0 AND total_cost_pico_rem <= 999999),
    PRIMARY KEY (org_id, id, settled_at_ms),
    UNIQUE (org_id, request_id, settled_at_ms),
    CHECK (total_cost_picos <= '00000000000009223372036854775807999999' AND total_cost_picos = printf('%032d%06d', total_cost_micros, total_cost_pico_rem))
) STRICT;

CREATE TRIGGER trg_usage_settlements_immutable
BEFORE UPDATE ON usage_settlements
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'usage_settlements_immutable');
END;

CREATE TRIGGER trg_usage_settlements_immutable_del
BEFORE DELETE ON usage_settlements
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'usage_settlements_immutable');
END;

-- [062/129] (G4 | RC9) usage_rollups_hourly — Watermarked hourly FinOps rollups bounded by MaxDecimal38Picos with overflow-safe floor micros (RC9 0012 + SPEC-RECON-03)
CREATE TABLE usage_rollups_hourly (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    logical_model_slug                   TEXT NOT NULL CHECK (length(logical_model_slug) <= 128),
    bucket_start_ms                      INTEGER NOT NULL,
    request_count                        INTEGER NOT NULL DEFAULT 0 CHECK (request_count >= 0),
    exact_picos                          TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(exact_picos) = 'text' AND length(exact_picos) = 38 AND exact_picos NOT GLOB '*[^0-9]*'),
    exact_micro_usd                      INTEGER DEFAULT 0 CHECK (exact_micro_usd IS NULL OR (exact_micro_usd >= 0)),
    exact_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (exact_pico_rem >= 0 AND exact_pico_rem <= 999999),
    estimated_picos                      TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(estimated_picos) = 'text' AND length(estimated_picos) = 38 AND estimated_picos NOT GLOB '*[^0-9]*'),
    estimated_micro_usd                  INTEGER DEFAULT 0 CHECK (estimated_micro_usd IS NULL OR (estimated_micro_usd >= 0)),
    estimated_pico_rem                   INTEGER NOT NULL DEFAULT 0 CHECK (estimated_pico_rem >= 0 AND estimated_pico_rem <= 999999),
    unreconciled_picos                   TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(unreconciled_picos) = 'text' AND length(unreconciled_picos) = 38 AND unreconciled_picos NOT GLOB '*[^0-9]*'),
    unreconciled_micro_usd               INTEGER DEFAULT 0 CHECK (unreconciled_micro_usd IS NULL OR (unreconciled_micro_usd >= 0)),
    unreconciled_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (unreconciled_pico_rem >= 0 AND unreconciled_pico_rem <= 999999),
    total_cost_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(total_cost_picos) = 'text' AND length(total_cost_picos) = 38 AND total_cost_picos NOT GLOB '*[^0-9]*'),
    total_floor_micros                   INTEGER DEFAULT 0 CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0)),
    total_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999),
    micros_projection_overflowed         INTEGER NOT NULL DEFAULT 0 CHECK (micros_projection_overflowed IN (0, 1)),
    unmetered_request_count              INTEGER NOT NULL DEFAULT 0 CHECK (unmetered_request_count >= 0),
    input_tokens_sum                     INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens_sum >= 0),
    output_tokens_sum                    INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens_sum >= 0),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [063/129] (G4 | SCEN-E) rollup_watermarks — Dirty-org watermark cursor for O(k_active_orgs) rollup.Aggregator folding (ARCH-003, SPEC-RECON-05, FEAT-039)
CREATE TABLE rollup_watermarks (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    pipeline_name                        TEXT NOT NULL DEFAULT 'HOURLY_FINOPS' CHECK (length(pipeline_name) <= 32),
    last_settled_at_ms                   INTEGER NOT NULL DEFAULT 0 CHECK (last_settled_at_ms >= 0),
    last_settlement_id                   TEXT NOT NULL DEFAULT '' CHECK (length(last_settlement_id) <= 40),
    dirty_since_ms                       INTEGER,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, pipeline_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [064/129] (G4 | SCEN-E) finops_period_seals — Cryptographically signed JCS+Ed25519 gateway-metered billing period seals (DOM-06, FEAT-042, SPEC-RECON-03, LC-05)
CREATE TABLE finops_period_seals (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    period_start_ms                      INTEGER NOT NULL,
    period_end_ms                        INTEGER NOT NULL,
    billing_timezone                     TEXT NOT NULL CHECK (length(billing_timezone) <= 64),
    settled_actual_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_actual_picos) = 'text' AND length(settled_actual_picos) = 38 AND settled_actual_picos NOT GLOB '*[^0-9]*'),
    settled_actual_floor_micros          INTEGER CHECK (settled_actual_floor_micros IS NULL OR (settled_actual_floor_micros >= 0)),
    settled_estimated_picos              TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_estimated_picos) = 'text' AND length(settled_estimated_picos) = 38 AND settled_estimated_picos NOT GLOB '*[^0-9]*'),
    settled_estimated_floor_micros       INTEGER CHECK (settled_estimated_floor_micros IS NULL OR (settled_estimated_floor_micros >= 0)),
    settled_unreconciled_picos           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_unreconciled_picos) = 'text' AND length(settled_unreconciled_picos) = 38 AND settled_unreconciled_picos NOT GLOB '*[^0-9]*'),
    total_cost_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(total_cost_picos) = 'text' AND length(total_cost_picos) = 38 AND total_cost_picos NOT GLOB '*[^0-9]*'),
    total_floor_micros                   INTEGER CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0)),
    total_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999),
    micros_projection_overflowed         INTEGER NOT NULL DEFAULT 0 CHECK (micros_projection_overflowed IN (0, 1)),
    settlement_row_count                 INTEGER NOT NULL DEFAULT 0 CHECK (settlement_row_count >= 0),
    state                                TEXT NOT NULL DEFAULT 'PERIOD_SEALED_GATEWAY_METERED' CHECK (state IN ('PERIOD_SEALED_GATEWAY_METERED')),
    receipt_jcs_json                     TEXT NOT NULL CHECK (json_valid(receipt_jcs_json)),
    receipt_jcs_sha256                   TEXT NOT NULL CHECK (typeof(receipt_jcs_sha256) = 'text' AND length(receipt_jcs_sha256) = 64),
    ed25519_key_id                       TEXT NOT NULL CHECK (length(ed25519_key_id) <= 64),
    ed25519_sig_b64                      TEXT NOT NULL,
    sealed_by_principal_id               TEXT NOT NULL CHECK (length(sealed_by_principal_id) <= 40),
    sealed_at_ms                         INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, ledger_id, period_start_ms),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

CREATE TRIGGER trg_finops_period_seals_immutable
BEFORE UPDATE ON finops_period_seals
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'finops_period_seals_immutable');
END;

CREATE TRIGGER trg_finops_period_seals_immutable_del
BEFORE DELETE ON finops_period_seals
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'finops_period_seals_immutable');
END;

-- [065/129] (G4 | SCEN-E) invoice_reconciliation_imports — Out-of-band external vendor invoice/CUR/FOCUS reconciliation imports (DOM-06, FEAT-043, SPEC-RECON-03, 05)
CREATE TABLE invoice_reconciliation_imports (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    vendor_kind                          TEXT NOT NULL CHECK (length(vendor_kind) <= 64),
    invoice_period_start_ms              INTEGER NOT NULL,
    invoice_period_end_ms                INTEGER NOT NULL,
    maturity_window                      TEXT NOT NULL CHECK (maturity_window IN ('PROVISIONAL_24H', 'FINAL_MATURE')),
    source_sha256                        TEXT NOT NULL CHECK (typeof(source_sha256) = 'text' AND length(source_sha256) = 64),
    vendor_total_picos                   TEXT NOT NULL CHECK (typeof(vendor_total_picos) = 'text' AND length(vendor_total_picos) = 38 AND vendor_total_picos NOT GLOB '*[^0-9]*'),
    vendor_total_floor_micros            INTEGER CHECK (vendor_total_floor_micros IS NULL OR (vendor_total_floor_micros >= 0)),
    gateway_total_picos                  TEXT NOT NULL CHECK (typeof(gateway_total_picos) = 'text' AND length(gateway_total_picos) = 38 AND gateway_total_picos NOT GLOB '*[^0-9]*'),
    gateway_total_floor_micros           INTEGER CHECK (gateway_total_floor_micros IS NULL OR (gateway_total_floor_micros >= 0)),
    micros_projection_overflowed         INTEGER NOT NULL DEFAULT 0 CHECK (micros_projection_overflowed IN (0, 1)),
    variance_line_count                  INTEGER NOT NULL DEFAULT 0 CHECK (variance_line_count >= 0),
    flagged_line_count                   INTEGER NOT NULL DEFAULT 0 CHECK (flagged_line_count >= 0),
    state                                TEXT NOT NULL CHECK (state IN ('PROVISIONAL', 'INVOICE_RECONCILED', 'INVOICE_VARIANCE_FLAGGED')),
    imported_by_principal_id             TEXT NOT NULL CHECK (length(imported_by_principal_id) <= 40),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [066/129] (G4 | SCEN-E) invoice_variance_lines — Per-model/date signed Int128Pico variance lines enforcing canonical +0 (DOC-03 §2.2, SPEC-RECON-01, FEAT-043)
CREATE TABLE invoice_variance_lines (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    import_id                            TEXT NOT NULL CHECK (length(import_id) <= 40),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    logical_model_slug                   TEXT NOT NULL CHECK (length(logical_model_slug) <= 128),
    usage_date_utc                       TEXT NOT NULL CHECK (typeof(usage_date_utc) = 'text' AND length(usage_date_utc) = 10),
    gateway_settled_picos                TEXT NOT NULL CHECK (typeof(gateway_settled_picos) = 'text' AND length(gateway_settled_picos) = 38 AND gateway_settled_picos NOT GLOB '*[^0-9]*'),
    vendor_billed_picos                  TEXT NOT NULL CHECK (typeof(vendor_billed_picos) = 'text' AND length(vendor_billed_picos) = 38 AND vendor_billed_picos NOT GLOB '*[^0-9]*'),
    variance_is_negative                 INTEGER NOT NULL DEFAULT 0 CHECK (variance_is_negative IN (0, 1)),
    variance_picos_mag                   TEXT NOT NULL CHECK (typeof(variance_picos_mag) = 'text' AND length(variance_picos_mag) = 38 AND variance_picos_mag NOT GLOB '*[^0-9]*'),
    variance_bps                         INTEGER NOT NULL,
    reconciliation_state                 TEXT NOT NULL CHECK (reconciliation_state IN ('PROVISIONAL', 'INVOICE_RECONCILED', 'INVOICE_VARIANCE_FLAGGED')),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id, import_id) REFERENCES invoice_reconciliation_imports(org_id, id) ON DELETE CASCADE,
    CHECK (NOT (variance_is_negative = 1 AND variance_picos_mag = '00000000000000000000000000000000000000'))
) STRICT;

-- [067/129] (G4 | SCEN-E) cost_anomalies — EWMA burn-rate spike & unmetered spend anomaly detections (DOM-06, FEAT-039)
CREATE TABLE cost_anomalies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'VIRTUAL_KEY', 'ROUTE')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    anomaly_kind                         TEXT NOT NULL CHECK (anomaly_kind IN ('BURN_RATE_SPIKE', 'UNMETERED_SPEND', 'QUARANTINED_LEASE_EXPOSURE', 'RETRY_AMPLIFICATION')),
    severity                             TEXT NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    baseline_hourly_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(baseline_hourly_picos) = 'text' AND length(baseline_hourly_picos) = 38 AND baseline_hourly_picos NOT GLOB '*[^0-9]*'),
    observed_hourly_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(observed_hourly_picos) = 'text' AND length(observed_hourly_picos) = 38 AND observed_hourly_picos NOT GLOB '*[^0-9]*'),
    spike_ratio_bps                      INTEGER NOT NULL CHECK (spike_ratio_bps >= 0),
    state                                TEXT NOT NULL DEFAULT 'OPEN' CHECK (state IN ('OPEN', 'ACKNOWLEDGED', 'RESOLVED')),
    detected_at_ms                       INTEGER NOT NULL,
    acknowledged_by_principal_id         TEXT CHECK (acknowledged_by_principal_id IS NULL OR (length(acknowledged_by_principal_id) <= 40)),
    acknowledged_at_ms                   INTEGER,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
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

-- [080/129] (G6 | RC9) mcp_tool_grants — Least-privilege per-VKey/env MCP tool grants (RC9 0018 + FEAT-080, BRULE-039)
CREATE TABLE mcp_tool_grants (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    mcp_tool_id                          TEXT NOT NULL CHECK (length(mcp_tool_id) <= 40),
    granted_by_principal_id              TEXT CHECK (granted_by_principal_id IS NULL OR (length(granted_by_principal_id) <= 40)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, env_id, virtual_key_id, mcp_tool_id),
    FOREIGN KEY (granted_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, mcp_tool_id) REFERENCES mcp_tools(org_id, id) ON DELETE CASCADE
) STRICT;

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
    FOREIGN KEY (org_id, parent_task_id) REFERENCES a2a_tasks(org_id, id) ON DELETE RESTRICT,
    CHECK (sub_budget_cap_picos <= '00000000000009223372036854775807999999' AND sub_budget_cap_picos = printf('%032d%06d', sub_budget_cap_micros, sub_budget_cap_pico_rem)),
    CHECK (settled_cost_picos <= '00000000000009223372036854775807999999' AND settled_cost_picos = printf('%032d%06d', settled_cost_micros, settled_cost_pico_rem))
) STRICT;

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

-- [098/129] (G7 | RC9) extension_revocations — Signed TUF anti-rollback extension revocation records (RC9 0006 + FEAT-109)
CREATE TABLE extension_revocations (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    package_slug                         TEXT NOT NULL CHECK (length(package_slug) <= 160),
    version_or_sha256                    TEXT NOT NULL CHECK (length(version_or_sha256) <= 128),
    severity                             TEXT NOT NULL CHECK (severity IN ('CRITICAL', 'CRITICAL_MALICIOUS', 'HIGH', 'VULNERABILITY_HIGH', 'VULNERABLE_UPGRADE_ADVISED')),
    version_serial                       INTEGER NOT NULL CHECK (version_serial >= 1),
    reason                               TEXT NOT NULL,
    feed_expires_at_ms                   INTEGER NOT NULL,
    imported_at_ms                       INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (package_slug, version_or_sha256)
) STRICT;

-- [099/129] (G7 | RC9) extension_revocation_actions — Executed auto-quarantine actions triggered by extension revocations (RC9 0017 + FEAT-109)
CREATE TABLE extension_revocation_actions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    installation_id                      TEXT NOT NULL CHECK (length(installation_id) <= 40),
    package_slug                         TEXT NOT NULL CHECK (length(package_slug) <= 160),
    version_or_sha256                    TEXT NOT NULL CHECK (length(version_or_sha256) <= 128),
    severity                             TEXT NOT NULL CHECK (severity IN ('CRITICAL', 'CRITICAL_MALICIOUS')),
    reason                               TEXT NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    completed_at_ms                      INTEGER,
    PRIMARY KEY (id),
    UNIQUE (installation_id, package_slug, version_or_sha256),
    FOREIGN KEY (installation_id) REFERENCES extension_installations(id) ON DELETE CASCADE
) STRICT;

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

-- [103/129] (G7 | RC9) debug_payload_blobs — Legacy/Four-Eyes Project-DEK encrypted <=256 KiB <=72h debug blobs (RC9 0013 + FEAT-134)
CREATE TABLE debug_payload_blobs (
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_payload_aead               BLOB NOT NULL CHECK (length(encrypted_payload_aead) <= 262144),
    created_at_ms                        INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, request_id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms AND expires_at_ms <= created_at_ms + 259200000)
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

-- [106/129] (G7 | RC9) audit_events — Append-only immutable RFC 8785 JCS hash-chained ORG & SYSTEM audit log (monthly partitioned on PG16; RC9 0014 + 0026 + FEAT-070)
CREATE TABLE audit_events (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    created_at_ms                        INTEGER NOT NULL,
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    chain_key                            TEXT NOT NULL CHECK (length(chain_key) <= 40),
    seq_no                               INTEGER NOT NULL CHECK (seq_no >= 1),
    actor_kind                           TEXT NOT NULL CHECK (length(actor_kind) <= 24),
    actor_id                             TEXT NOT NULL CHECK (length(actor_id) <= 64),
    entry_point                          TEXT NOT NULL CHECK (entry_point IN ('admin_api', 'cli', 'gitops_boot', 'system_reaper', 'data_plane_guard', 'scim_api', 'fleet_courier')),
    event_type                           TEXT NOT NULL CHECK (length(event_type) <= 64),
    target_type                          TEXT NOT NULL CHECK (length(target_type) <= 32),
    target_id                            TEXT NOT NULL CHECK (length(target_id) <= 128),
    request_id                           TEXT CHECK (request_id IS NULL OR (length(request_id) <= 40)),
    metadata_json                        TEXT NOT NULL CHECK (json_valid(metadata_json)),
    prev_hash                            TEXT NOT NULL CHECK (typeof(prev_hash) = 'text' AND length(prev_hash) = 64),
    entry_hash                           TEXT NOT NULL CHECK (typeof(entry_hash) = 'text' AND length(entry_hash) = 64),
    PRIMARY KEY (chain_key, seq_no, created_at_ms),
    UNIQUE (id, created_at_ms),
    CHECK ((org_id IS NULL AND chain_key = 'SYSTEM') OR (org_id IS NOT NULL AND chain_key = org_id))
) STRICT;

CREATE TRIGGER trg_audit_events_immutable
BEFORE UPDATE ON audit_events
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'audit_events_immutable');
END;

CREATE TRIGGER trg_audit_events_immutable_del
BEFORE DELETE ON audit_events
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'audit_events_immutable');
END;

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

-- [108/129] (G7 | RC9) emergency_kill_switches — Atomic 4-tier emergency kill-switches severing streams in <5s (RC9 0014 + FEAT-058, FND-008)
CREATE TABLE emergency_kill_switches (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    level                                TEXT NOT NULL CHECK (level IN ('VIRTUAL_KEY', 'PROVIDER_CONNECTION', 'EXTENSION_INSTALLATION', 'PROJECT_OR_ORG_FREEZE', 'GLOBAL_INSTANCE')),
    target_id                            TEXT NOT NULL CHECK (length(target_id) <= 64),
    active                               INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    abort_active_streams                 INTEGER NOT NULL DEFAULT 1 CHECK (abort_active_streams IN (0, 1)),
    reason                               TEXT NOT NULL CHECK (length(reason) >= 5),
    triggered_by_principal_id            TEXT NOT NULL CHECK (length(triggered_by_principal_id) <= 40),
    cleared_by_principal_id              TEXT CHECK (cleared_by_principal_id IS NULL OR (length(cleared_by_principal_id) <= 40)),
    clear_reason                         TEXT CHECK (clear_reason IS NULL OR length(clear_reason) >= 5),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    triggered_at_ms                      INTEGER NOT NULL,
    cleared_at_ms                        INTEGER,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (triggered_by_principal_id) REFERENCES principals(id) ON DELETE RESTRICT,
    FOREIGN KEY (cleared_by_principal_id) REFERENCES principals(id) ON DELETE RESTRICT
) STRICT;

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
    UNIQUE (org_id, domain_event_id, subscription_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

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

-- [115/129] (G8 | RC9) distributed_leases — Fenced leader-election leases for PeriodRolloverWorker, PartitionManager & Reapers (RC9 0001)
CREATE TABLE distributed_leases (
    lease_name                           TEXT NOT NULL CHECK (length(lease_name) <= 64),
    holder_node_id                       TEXT NOT NULL CHECK (length(holder_node_id) <= 64),
    fencing_token                        INTEGER NOT NULL DEFAULT 1 CHECK (fencing_token >= 1),
    acquired_at_ms                       INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (lease_name),
    CHECK (expires_at_ms > acquired_at_ms)
) STRICT;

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

-- =============================================================================
-- Partial Unique Constraints, KEK State Guard Trigger & Secondary Indexes
-- =============================================================================

CREATE UNIQUE INDEX idx_principals_org_unique
    ON principals (org_id, kind, email_or_sub)
    WHERE org_id IS NOT NULL;

CREATE UNIQUE INDEX idx_principals_instance_operator_unique
    ON principals (kind, email_or_sub)
    WHERE org_id IS NULL;

CREATE UNIQUE INDEX idx_logical_models_global_slug
    ON logical_models (canonical_slug)
    WHERE org_id IS NULL;

CREATE UNIQUE INDEX idx_logical_models_org_slug
    ON logical_models (org_id, canonical_slug)
    WHERE org_id IS NOT NULL;

CREATE UNIQUE INDEX idx_killswitches_active_unique
    ON emergency_kill_switches (level, target_id, COALESCE(org_id, ''))
    WHERE active = 1;

CREATE UNIQUE INDEX idx_member_enroll_sha256
    ON member_enrollment_tokens (token_sha256)
    WHERE token_sha256 IS NOT NULL;

-- Tombstone Witness Chain Continuity, Key Lineage, Clock Authority, Authorization & Immutability Triggers (ADR-CAND-27 / AUDIT-P5-01..03)
CREATE TRIGGER trg_tombstone_witness_chain_insert
BEFORE INSERT ON tombstone_witness_entries
FOR EACH ROW
BEGIN
    SELECT CASE
        WHEN NEW.witness_seq <> COALESCE((SELECT MAX(witness_seq) FROM tombstone_witness_entries), 0) + 1
            THEN RAISE(ABORT, 'witness_sequence_gap_or_fork')
        WHEN NEW.occurred_at_ms < (CAST(unixepoch('subsec') * 1000 AS INTEGER) - 300000)
             OR NEW.occurred_at_ms > (CAST(unixepoch('subsec') * 1000 AS INTEGER) + 60000)
            THEN RAISE(ABORT, 'witness_occurred_at_clock_skew_exceeded')
        WHEN NEW.witness_seq >= 2 AND NEW.occurred_at_ms < (SELECT occurred_at_ms FROM tombstone_witness_entries WHERE witness_seq = NEW.witness_seq - 1)
            THEN RAISE(ABORT, 'witness_occurred_at_non_monotonic')
        WHEN NEW.witness_seq >= 2 AND NEW.instance_id <> (SELECT instance_id FROM tombstone_witness_entries WHERE witness_seq = 1)
            THEN RAISE(ABORT, 'witness_instance_id_mismatch')
        WHEN NEW.witness_seq >= 2 AND NEW.prev_entry_sha256 <> (SELECT entry_jcs_sha256 FROM tombstone_witness_entries WHERE witness_seq = NEW.witness_seq - 1)
            THEN RAISE(ABORT, 'witness_prev_entry_sha256_chain_mismatch')
        WHEN NEW.tombstone_kind = 'WITNESS_GENESIS_ANCHOR'
             AND (json_type(NEW.payload_jcs_json, '$.root_recovery_quorum_pubkeys') <> 'array'
                  OR json_array_length(NEW.payload_jcs_json, '$.root_recovery_quorum_pubkeys') NOT BETWEEN 2 AND 8
                  OR EXISTS (
                      SELECT 1 FROM json_each(NEW.payload_jcs_json, '$.root_recovery_quorum_pubkeys') q1
                      JOIN json_each(NEW.payload_jcs_json, '$.root_recovery_quorum_pubkeys') q2 ON q2.key = q1.key + 1
                      WHERE CAST(q2.value AS TEXT) COLLATE BINARY <= CAST(q1.value AS TEXT) COLLATE BINARY
                  )
                  OR EXISTS (
                      SELECT 1 FROM json_each(NEW.payload_jcs_json, '$.root_recovery_quorum_pubkeys') q
                      WHERE CAST(q.value AS TEXT) = COALESCE(json_extract(NEW.payload_jcs_json, '$.ed25519_pubkey_b64'), '')
                  ))
            THEN RAISE(ABORT, 'invalid_witness_genesis_quorum_pubkeys')
        WHEN NEW.witness_seq >= 2 AND NEW.tombstone_kind <> 'WITNESS_KEY_EMERGENCY_RECOVERY'
             AND NEW.ed25519_key_id <> (
                 SELECT COALESCE(json_extract(payload_jcs_json, '$.new_ed25519_key_id'), ed25519_key_id)
                 FROM tombstone_witness_entries
                 WHERE tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
                 ORDER BY witness_seq DESC LIMIT 1
             )
            THEN RAISE(ABORT, 'untrusted_or_retired_witness_key_id')
        WHEN NEW.tombstone_kind IN ('WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
             AND (json_extract(NEW.payload_jcs_json, '$.new_ed25519_key_id') IS NULL
                  OR json_extract(NEW.payload_jcs_json, '$.new_ed25519_pubkey_b64') IS NULL
                  OR EXISTS (
                      SELECT 1 FROM tombstone_witness_entries
                      WHERE ed25519_key_id = json_extract(NEW.payload_jcs_json, '$.new_ed25519_key_id')
                         OR json_extract(payload_jcs_json, '$.new_ed25519_key_id') = json_extract(NEW.payload_jcs_json, '$.new_ed25519_key_id')
                         OR json_extract(payload_jcs_json, '$.ed25519_pubkey_b64') = json_extract(NEW.payload_jcs_json, '$.new_ed25519_pubkey_b64')
                         OR json_extract(payload_jcs_json, '$.new_ed25519_pubkey_b64') = json_extract(NEW.payload_jcs_json, '$.new_ed25519_pubkey_b64')
                  )
                  OR EXISTS (
                      SELECT 1 FROM tombstone_witness_entries g, json_each(g.payload_jcs_json, '$.root_recovery_quorum_pubkeys') q
                      WHERE g.witness_seq = 1 AND CAST(q.value AS TEXT) = json_extract(NEW.payload_jcs_json, '$.new_ed25519_pubkey_b64')
                  ))
            THEN RAISE(ABORT, 'witness_rotated_key_id_or_pubkey_reuse_forbidden')
        WHEN NEW.tombstone_kind = 'WITNESS_KEY_EMERGENCY_RECOVERY'
             AND (json_type(NEW.payload_jcs_json, '$.quorum_cosignatures') <> 'array'
                  OR json_array_length(NEW.payload_jcs_json, '$.quorum_cosignatures') NOT BETWEEN 2 AND 8)
            THEN RAISE(ABORT, 'emergency_recovery_quorum_threshold_not_met')
        WHEN NEW.tombstone_kind IN ('ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED', 'MASTER_KEK_RETIRED')
             AND EXISTS (
                 SELECT 1 FROM tombstone_witness_entries
                 WHERE tombstone_kind = NEW.tombstone_kind
                   AND org_id_digest = NEW.org_id_digest
                   AND target_ref_digest = NEW.target_ref_digest
                   AND max_fenced_generation = NEW.max_fenced_generation
             )
            THEN RAISE(ABORT, 'duplicate_tombstone_witness_target_replay')
        WHEN NEW.org_id_digest <> 'SYSTEM' AND NOT EXISTS (SELECT 1 FROM organizations WHERE witness_org_digest = NEW.org_id_digest)
            THEN RAISE(ABORT, 'cross_tenant_witness_digest_mismatch')
        WHEN NEW.tombstone_kind = 'ORG_CRYPTO_SHREDDED' AND (
             NEW.project_id_digest IS NOT NULL OR NEW.target_ref_digest <> NEW.org_id_digest
             OR NOT EXISTS (
                 SELECT 1 FROM organizations o
                 WHERE o.witness_org_digest = NEW.org_id_digest
                   AND o.status IN ('DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED')
                   AND EXISTS (
                       SELECT 1 FROM admin_change_requests c
                       WHERE c.org_id = o.id AND c.target_type = 'ORGANIZATION' AND c.target_id = o.id
                         AND c.state IN ('APPROVED_EXECUTING', 'APPROVED_APPLIED', 'EXECUTED')
                         AND c.approver_principal_id IS NOT NULL AND c.approver_principal_id <> c.initiator_principal_id
                         AND c.expires_at_ms > CAST(unixepoch('subsec') * 1000 AS INTEGER)
                   )
                   AND NOT EXISTS (
                       SELECT 1 FROM legal_hold_matters hm
                       WHERE hm.org_id = o.id AND hm.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
                   )
             ))
            THEN RAISE(ABORT, 'org_shred_witness_unauthorized_or_held')
        WHEN NEW.tombstone_kind = 'PROJECT_CRYPTO_SHREDDED' AND (
             NEW.project_id_digest IS NULL OR NEW.target_ref_digest <> NEW.project_id_digest
             OR NOT EXISTS (
                 SELECT 1 FROM projects p JOIN organizations o ON o.id = p.org_id
                 WHERE o.witness_org_digest = NEW.org_id_digest
                   AND p.witness_project_digest = NEW.project_id_digest
                   AND p.status IN ('DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED')
                   AND EXISTS (
                       SELECT 1 FROM admin_change_requests c
                       WHERE c.org_id = o.id AND c.target_type = 'PROJECT' AND c.target_id = p.id
                         AND c.state IN ('APPROVED_EXECUTING', 'APPROVED_APPLIED', 'EXECUTED')
                         AND c.approver_principal_id IS NOT NULL AND c.approver_principal_id <> c.initiator_principal_id
                         AND c.expires_at_ms > CAST(unixepoch('subsec') * 1000 AS INTEGER)
                   )
                   AND NOT EXISTS (
                       SELECT 1 FROM legal_hold_matters hm
                       WHERE hm.org_id = o.id AND hm.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
                         AND (hm.scoped_project_ids_jcs = '[]' OR EXISTS (SELECT 1 FROM json_each(hm.scoped_project_ids_jcs) je WHERE je.value = p.id))
                   )
             ))
            THEN RAISE(ABORT, 'project_shred_witness_unauthorized_or_held')
    END;
END;

CREATE TRIGGER trg_tombstone_witness_no_delete
BEFORE DELETE ON tombstone_witness_entries
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'tombstone_witness_immutable_delete_prohibited');
END;

CREATE TRIGGER trg_tombstone_witness_sync_only_update
BEFORE UPDATE ON tombstone_witness_entries
FOR EACH ROW
WHEN NOT (OLD.state = 'PREPARED_PENDING_WITNESS' AND NEW.state = 'APPLIED_AND_SYNCED'
          AND NEW.external_witness_uri IS NOT NULL
          AND instr(NEW.external_witness_uri, '://') > 1
          AND NEW.witness_synced_at_ms IS NOT NULL
          AND NEW.witness_synced_at_ms >= OLD.occurred_at_ms
          AND NEW.witness_synced_at_ms <= (CAST(unixepoch('subsec') * 1000 AS INTEGER) + 60000)
          AND OLD.witness_seq = NEW.witness_seq
          AND OLD.instance_id = NEW.instance_id
          AND OLD.prev_entry_sha256 = NEW.prev_entry_sha256
          AND OLD.entry_jcs_sha256 = NEW.entry_jcs_sha256
          AND OLD.occurred_at_ms = NEW.occurred_at_ms
          AND OLD.tombstone_kind = NEW.tombstone_kind
          AND OLD.org_id_digest = NEW.org_id_digest
          AND OLD.project_id_digest IS NEW.project_id_digest
          AND OLD.target_ref_digest = NEW.target_ref_digest
          AND OLD.max_fenced_generation = NEW.max_fenced_generation
          AND OLD.payload_jcs_json = NEW.payload_jcs_json
          AND OLD.ed25519_key_id = NEW.ed25519_key_id
          AND OLD.ed25519_sig_b64 = NEW.ed25519_sig_b64
          AND OLD.new_key_pop_sig_b64 IS NEW.new_key_pop_sig_b64)
BEGIN
    SELECT RAISE(ABORT, 'tombstone_witness_immutable_update_prohibited');
END;

-- Legal Hold WORM & Dual-Custody Release Enforcement Triggers (AUDIT-P5-02)
CREATE TRIGGER trg_legal_hold_matters_no_delete
BEFORE DELETE ON legal_hold_matters
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'legal_hold_matter_worm_delete_prohibited');
END;

CREATE TRIGGER trg_legal_hold_matters_worm_update
BEFORE UPDATE ON legal_hold_matters
FOR EACH ROW
BEGIN
    SELECT CASE
        WHEN OLD.id <> NEW.id OR OLD.org_id <> NEW.org_id OR OLD.scope_jcs_sha256 <> NEW.scope_jcs_sha256
             OR OLD.window_from_ms <> NEW.window_from_ms OR OLD.window_to_ms <> NEW.window_to_ms
             OR OLD.proposer_principal_id <> NEW.proposer_principal_id
             OR OLD.proposer_ed25519_sig_b64 <> NEW.proposer_ed25519_sig_b64
             OR OLD.created_at_ms <> NEW.created_at_ms
            THEN RAISE(ABORT, 'legal_hold_matter_immutable_scope_mutation_prohibited')
        WHEN OLD.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
             AND NEW.state = 'PROPOSED_SCOPED'
            THEN RAISE(ABORT, 'legal_hold_matter_state_downgrade_prohibited')
        WHEN OLD.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
             AND NEW.state = 'EXPIRED_PURGED'
            THEN RAISE(ABORT, 'legal_hold_matter_unreleased_purge_prohibited')
        WHEN NEW.state = 'RELEASED_RETENTION_RESUMED'
             AND (NEW.release_proposer_id IS NULL OR NEW.release_approver_id IS NULL
                  OR NEW.release_proposer_id = NEW.release_approver_id
                  OR NEW.release_token_jcs_json IS NULL OR NEW.released_at_ms IS NULL)
            THEN RAISE(ABORT, 'legal_hold_dual_custody_release_required')
    END;
END;

CREATE TRIGGER trg_legal_hold_custodians_no_update
BEFORE UPDATE ON legal_hold_custodians
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'legal_hold_custodians_immutable');
END;

CREATE TRIGGER trg_legal_hold_custodians_no_delete
BEFORE DELETE ON legal_hold_custodians
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'legal_hold_custodians_immutable');
END;

-- Master KEK Registry Non-Deletion & Non-Resurrection Lifecycle Triggers (AUDIT-P5-02)
CREATE TRIGGER trg_vault_kek_registry_no_delete
BEFORE DELETE ON vault_kek_registry
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'vault_kek_registry_delete_prohibited');
END;

CREATE TRIGGER trg_vault_kek_registry_lifecycle_update
BEFORE UPDATE ON vault_kek_registry
FOR EACH ROW
BEGIN
    SELECT CASE
        WHEN OLD.kek_key_id <> NEW.kek_key_id OR OLD.provider_kind <> NEW.provider_kind OR OLD.created_at_ms <> NEW.created_at_ms
            THEN RAISE(ABORT, 'vault_kek_registry_identity_immutable')
        WHEN OLD.state IN ('RETIRED_SCRUBBED', 'CRYPTO_SHREDDED')
             AND NEW.state NOT IN ('RETIRED_SCRUBBED', 'CRYPTO_SHREDDED')
            THEN RAISE(ABORT, 'vault_kek_resurrection_prohibited')
    END;
END;

-- Master KEK Active-Wrapping Enforcement Trigger (SPIKE-T03-01 / FND-001)
CREATE TRIGGER trg_org_dek_kek_active
BEFORE INSERT ON org_encryption_keys
FOR EACH ROW
WHEN NOT EXISTS (
    SELECT 1 FROM vault_kek_registry
    WHERE kek_key_id = NEW.kek_key_id AND state = 'ACTIVE_PRIMARY'
)
BEGIN
    SELECT RAISE(ABORT, 'kek_not_active_for_wrapping');
END;

CREATE TRIGGER trg_org_dek_kek_active_upd
BEFORE UPDATE OF kek_key_id, wrapped_org_dek ON org_encryption_keys
FOR EACH ROW
WHEN NOT EXISTS (
    SELECT 1 FROM vault_kek_registry
    WHERE kek_key_id = NEW.kek_key_id AND state = 'ACTIVE_PRIMARY'
)
BEGIN
    SELECT RAISE(ABORT, 'kek_not_active_for_wrapping');
END;

-- Immutable Tenant & Project Witness Digest Binding Triggers (GPT6-LUNA-T04-01)
CREATE TRIGGER trg_org_witness_digest_immutable
BEFORE UPDATE OF witness_org_digest ON organizations
FOR EACH ROW
WHEN OLD.witness_org_digest <> NEW.witness_org_digest
BEGIN
    SELECT RAISE(ABORT, 'witness_org_digest_immutable');
END;

CREATE TRIGGER trg_project_witness_digest_immutable
BEFORE UPDATE OF witness_project_digest ON projects
FOR EACH ROW
WHEN OLD.witness_project_digest <> NEW.witness_project_digest
BEGIN
    SELECT RAISE(ABORT, 'witness_project_digest_immutable');
END;

CREATE INDEX idx_org_encryption_keys_kek_id ON org_encryption_keys (kek_key_id);
CREATE INDEX idx_provider_connections_org_adapter ON provider_connections (org_id, adapter_id);
CREATE INDEX idx_org_ext_policies_pkg_pinned ON org_extension_policies (package_id, org_id, pinned_installation_id);
CREATE INDEX idx_killswitches_org_active_time ON emergency_kill_switches (org_id, active, triggered_at_ms DESC);
CREATE INDEX idx_role_bindings_org_scope_role ON role_bindings (org_id, scope_type, scope_id, role_name);
CREATE INDEX idx_outbox_org_pending ON webhook_event_outbox (org_id, next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');
CREATE INDEX idx_admin_change_requests_principals ON admin_change_requests (initiator_principal_id, approver_principal_id);
CREATE INDEX idx_audit_chain_target_time ON audit_events (chain_key, target_type, target_id, created_at_ms DESC);
CREATE INDEX idx_extension_installations_state ON extension_installations (state);
CREATE INDEX idx_org_extension_policies_org_enabled ON org_extension_policies (org_id, enabled);
CREATE INDEX idx_provider_connections_org_state ON provider_connections (org_id, state);
CREATE INDEX idx_connection_secret_bindings_cred ON connection_secret_bindings (org_id, credential_id);
CREATE INDEX idx_model_deployments_org_conn ON model_deployments (org_id, connection_id);
CREATE INDEX idx_model_deployments_org_model ON model_deployments (org_id, logical_model_id);
CREATE INDEX idx_idempotency_records_expires ON idempotency_records (expires_at_ms);
CREATE INDEX idx_policies_scope ON policies (org_id, scope_type, scope_id, policy_type, enabled);
CREATE INDEX idx_route_targets_order ON route_targets (org_id, route_id, priority_order, deployment_id);
CREATE INDEX idx_response_cache_entries_expires ON response_cache_entries (org_id, project_id, expires_at_ms);
CREATE INDEX idx_agent_endpoints_org_project ON agent_endpoints (org_id, project_id, status, agent_slug);
CREATE INDEX idx_a2a_tasks_org_project_state ON a2a_tasks (org_id, project_id, state, created_at_ms);
CREATE INDEX idx_vault_pending_shred_cleanups_org ON vault_pending_shred_cleanups (org_id, shred_epoch);
CREATE INDEX idx_vault_shred_requests_scope ON vault_shred_requests (org_id, scope_key, status);
CREATE INDEX idx_member_enrollment_principal ON member_enrollment_tokens (org_id, principal_id, created_at_ms DESC);
CREATE INDEX idx_vkeys_env_active ON virtual_keys (org_id, project_id, env_id) WHERE state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID');
CREATE INDEX idx_vkeys_expiry_reaper ON virtual_keys (expires_at_ms, org_id) WHERE expires_at_ms IS NOT NULL AND state NOT IN ('EXPIRED', 'REVOKED', 'PURGED_METADATA_RETAINED');
CREATE INDEX idx_vkeys_grace_expiry_reaper ON virtual_keys (grace_expires_at_ms, org_id) WHERE previous_key_hash IS NOT NULL AND grace_expires_at_ms IS NOT NULL;
CREATE INDEX idx_oauth_sessions_pending_expiry ON oauth_authorization_sessions (org_id, principal_id, expires_at_ms) WHERE session_status = 'PENDING';
CREATE INDEX idx_oauth_token_states_refresh ON oauth_token_states (state, access_expires_at_ms) WHERE state IN ('TOKEN_VALID', 'REFRESH_GRACE_DEGRADED');
CREATE INDEX idx_extension_revocation_actions_pending ON extension_revocation_actions (created_at_ms) WHERE completed_at_ms IS NULL;
CREATE INDEX idx_ledgers_scope_active ON budget_ledgers (org_id, scope_type, scope_id, period_start_ms, period_end_ms);
CREATE INDEX idx_rsv_orphan_lease ON budget_reservations (lease_expires_at_ms, org_id) WHERE state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING');
CREATE INDEX idx_rsv_ledgers_ledger ON budget_reservation_ledgers (org_id, ledger_id);
CREATE INDEX idx_hold_checkpoints_updated ON valkey_hold_checkpoints (org_id, ledger_id, updated_at_ms DESC);
CREATE INDEX idx_settlements_chargeback ON usage_settlements (org_id, project_id, usage_accuracy, settled_at_ms DESC);
CREATE INDEX idx_settlements_reservation ON usage_settlements (org_id, reservation_id) WHERE reservation_id IS NOT NULL;
CREATE INDEX idx_settlements_rollup ON usage_settlements (settled_at_ms, org_id, project_id, env_id, virtual_key_id);
CREATE INDEX idx_settlements_period_seal ON usage_settlements (org_id, billing_period_ref_ms, settled_at_ms);
CREATE INDEX idx_traces_project_time ON request_traces_meta (org_id, project_id, env_id, created_at_ms DESC);
CREATE INDEX idx_traces_error_lookup ON request_traces_meta (org_id, canonical_error_code, created_at_ms DESC) WHERE canonical_error_code IS NOT NULL;
CREATE INDEX idx_traces_blast_radius_ext ON request_traces_meta (extension_installation_id, created_at_ms DESC) WHERE extension_installation_id IS NOT NULL;
CREATE INDEX idx_traces_blast_radius_conn ON request_traces_meta (org_id, connection_id, created_at_ms DESC) WHERE connection_id IS NOT NULL;
CREATE INDEX idx_debug_blobs_ttl ON debug_payload_blobs (expires_at_ms);
CREATE INDEX idx_audit_org_time ON audit_events (chain_key, created_at_ms DESC);
CREATE INDEX idx_audit_target_time ON audit_events (target_type, target_id, created_at_ms DESC);
CREATE INDEX idx_webhook_deliveries_queue ON webhook_deliveries (status, next_attempt_at_ms) WHERE status IN ('PENDING', 'RETRY_SCHEDULED', 'RETRY_BACKOFF');
CREATE INDEX idx_webhook_event_outbox_pending ON webhook_event_outbox (next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');
CREATE INDEX idx_config_changelog_org_epoch ON config_changelog (org_id, config_epoch DESC);
CREATE INDEX idx_cluster_nodes_heartbeat ON cluster_nodes (last_heartbeat_ms DESC);
CREATE INDEX idx_provider_connections_adapter_active ON provider_connections (adapter_id) WHERE state <> 'DELETED';
CREATE INDEX idx_model_deployments_model_active ON model_deployments (logical_model_id) WHERE state <> 'DELETED';
CREATE INDEX idx_media_async_jobs_active ON media_async_jobs (state, asset_expires_at_ms, org_id) WHERE state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING');
CREATE INDEX idx_org_units_path ON org_units (org_id, materialized_path);
CREATE INDEX idx_login_dir_principal ON principal_login_directory (principal_id);
CREATE INDEX idx_admin_sessions_expiry ON admin_sessions (expires_at_ms) WHERE revoked_at_ms IS NULL;
CREATE INDEX idx_admin_api_tokens_expiry ON admin_api_tokens (expires_at_ms, org_id) WHERE state = 'ISSUED_ACTIVE';
CREATE INDEX idx_rate_card_versions_lookup ON rate_card_versions (org_id, deployment_id, precedence_layer, effective_from_ms DESC);
CREATE INDEX idx_rate_card_tiers_version ON rate_card_tiers (rate_card_version_id, unit_kind, service_tier, min_context_tokens);
CREATE INDEX idx_budget_leases_active_expiry ON budget_lease_allocations (state, lease_expires_at_ms, org_id) WHERE state IN ('ACTIVE', 'LWM_DRAINING', 'EXPIRED_UNCERTAIN_QUARANTINED');
CREATE INDEX idx_budget_escrows_active ON budget_escrows (org_id, billing_period_ref_ms, state) WHERE state = 'ESCROW_ACTIVE';
CREATE INDEX idx_rollup_watermarks_dirty ON rollup_watermarks (dirty_since_ms, org_id) WHERE dirty_since_ms IS NOT NULL;
CREATE INDEX idx_staged_files_ttl ON tenant_staged_files (state, expires_at_ms) WHERE state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'EXPIRING');
CREATE INDEX idx_batch_jobs_active ON batch_jobs (org_id, state, created_at_ms DESC);
CREATE INDEX idx_realtime_sessions_active ON realtime_sessions (org_id, state, max_session_end_ms);
CREATE INDEX idx_threads_ttl ON conversation_threads (expires_at_ms);
CREATE INDEX idx_capsules_ttl ON hpke_debug_capsules (expires_at_ms) WHERE state = 'SEALED_STORED';
CREATE INDEX idx_legal_holds_active_window ON legal_hold_matters (org_id, state, window_from_ms, window_to_ms) WHERE state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER');
CREATE INDEX idx_legal_hold_custodians_lookup ON legal_hold_custodians (org_id, project_id, custodian_pseudonym);
CREATE INDEX idx_tombstone_witness_pending ON tombstone_witness_entries (state, witness_seq) WHERE state = 'PREPARED_PENDING_WITNESS';
CREATE INDEX idx_mcp_sessions_lookup ON mcp_sessions (org_id, project_id, mcp_server_id, virtual_key_id, obo_subject_hash) WHERE state = 'ACTIVE';
CREATE INDEX idx_causal_trees_root ON causal_trees (org_id, root_request_id, state);
CREATE INDEX idx_eval_runs_project_state ON eval_runs (org_id, project_id, state, started_at_ms DESC);
CREATE INDEX idx_notifications_inbox_org_state ON notifications_inbox (org_id, state, last_seen_at_ms DESC);
CREATE INDEX idx_config_entity_rev_lookup ON config_entity_revisions (org_id, entity_kind, entity_id, rev_seq DESC);
CREATE INDEX idx_fleet_spokes_org_state ON fleet_spokes (org_id, state, last_heartbeat_at_ms);

-- =============================================================================
-- TP-IMP-0060 (DEC-106) — SCIM 2.0 group directory rows (migration 0037).
-- =============================================================================
CREATE TABLE scim_groups (
    id              TEXT NOT NULL CHECK (length(id) <= 40),
    org_id          TEXT NOT NULL CHECK (length(org_id) <= 40),
    external_id     TEXT CHECK (external_id IS NULL OR length(external_id) <= 128),
    display_name    TEXT NOT NULL CHECK (length(display_name) <= 128),
    members_json    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(members_json)),
    version         INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms   INTEGER NOT NULL,
    updated_at_ms   INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, display_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

CREATE INDEX idx_scim_groups_org_external ON scim_groups (org_id, external_id);
