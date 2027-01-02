-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0050 Step 2 (SQLite 0029) — system_operator_lineage_and_iam
-- SYSTEM/OPERATOR decoupling (FND-007) via table rebuilds under
-- PRAGMA foreign_keys=OFF + legacy_alter_table=ON with foreign_key_check
-- (hence -- tanpopo:no-tx; the file owns its BEGIN IMMEDIATE block).
-- principals/role_bindings gain scope_kind + org_key with composite
-- UNIQUE/FK integrity; 10 G1 IAM tables created STRICT (target contract).
-- DEVIATION (documented, Mode A): SQLite CHECKs cannot be deferred, so the
-- scope-consistency CHECK is enforced by AFTER triggers (derive-from-
-- principal + RAISE guard) instead of a table CHECK, and the role_bindings
-- composite FK is DEFERRABLE INITIALLY DEFERRED so legacy insert callers
-- (internal/iam/auth, internal/iam/oidc, internal/admin/http) keep working
-- while derivation triggers fix scope columns within the same transaction.
-- =============================================================================
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;

ALTER TABLE principals RENAME TO _principals_legacy_0029;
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
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
INSERT INTO principals (id, org_id, org_key, scope_kind, kind, email_or_sub, display_name, password_argon2id, oidc_issuer, idp_federation_id, scim_external_id, mfa_required, password_must_rotate, status, version, last_login_at_ms, created_at_ms, updated_at_ms)
SELECT id, org_id,
    CASE WHEN org_id IS NULL THEN '__SYSTEM__' ELSE org_id END,
    CASE WHEN org_id IS NULL THEN 'SYSTEM' ELSE 'TENANT' END,
    kind, email_or_sub, '', password_argon2id, oidc_issuer, NULL, NULL, 0, 0,
    status, version, last_login_at_ms, created_at_ms, updated_at_ms
FROM _principals_legacy_0029;
DROP TABLE _principals_legacy_0029;

-- Recreate RC9 partial-unique indexes dropped by the rebuild (Step 2).
CREATE UNIQUE INDEX IF NOT EXISTS idx_principals_org_unique
    ON principals (org_id, kind, email_or_sub)
    WHERE org_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_principals_instance_operator_unique
    ON principals (kind, email_or_sub)
    WHERE org_id IS NULL;

CREATE TRIGGER trg_principals_derive_scope_ins
AFTER INSERT ON principals
BEGIN
    UPDATE principals SET
        scope_kind = CASE WHEN NEW.org_id IS NULL THEN 'SYSTEM' ELSE 'TENANT' END,
        org_key = CASE WHEN NEW.org_id IS NULL THEN '__SYSTEM__' ELSE NEW.org_id END
    WHERE id = NEW.id
      AND ((NEW.org_id IS NULL AND (NEW.scope_kind <> 'SYSTEM' OR NEW.org_key <> '__SYSTEM__'))
        OR (NEW.org_id IS NOT NULL AND (NEW.scope_kind <> 'TENANT' OR NEW.org_key <> NEW.org_id)));
    SELECT RAISE(ABORT, 'principals_scope_inconsistent')
    WHERE EXISTS (SELECT 1 FROM principals WHERE id = NEW.id
      AND ((org_id IS NULL AND (scope_kind <> 'SYSTEM' OR org_key <> '__SYSTEM__'))
        OR (org_id IS NOT NULL AND (scope_kind <> 'TENANT' OR org_key <> org_id))));
END;
CREATE TRIGGER trg_principals_derive_scope_upd
AFTER UPDATE OF org_id, scope_kind, org_key ON principals
WHEN (NEW.org_id IS NULL AND (NEW.scope_kind <> 'SYSTEM' OR NEW.org_key <> '__SYSTEM__'))
  OR (NEW.org_id IS NOT NULL AND (NEW.scope_kind <> 'TENANT' OR NEW.org_key <> NEW.org_id))
BEGIN
    UPDATE principals SET
        scope_kind = CASE WHEN NEW.org_id IS NULL THEN 'SYSTEM' ELSE 'TENANT' END,
        org_key = CASE WHEN NEW.org_id IS NULL THEN '__SYSTEM__' ELSE NEW.org_id END
    WHERE id = NEW.id;
    SELECT RAISE(ABORT, 'principals_scope_inconsistent')
    WHERE EXISTS (SELECT 1 FROM principals WHERE id = NEW.id
      AND ((org_id IS NULL AND (scope_kind <> 'SYSTEM' OR org_key <> '__SYSTEM__'))
        OR (org_id IS NOT NULL AND (scope_kind <> 'TENANT' OR org_key <> org_id))));
END;

ALTER TABLE role_bindings RENAME TO _role_bindings_legacy_0029;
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
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
) STRICT;
INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
SELECT rb.id, CASE WHEN rb.scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') THEN NULL ELSE p.org_id END, p.org_key, p.scope_kind, rb.principal_id,
    CASE WHEN p.org_id IS NULL AND rb.scope_type IN ('ORG', 'PROJECT') THEN 'SYSTEM'
         WHEN p.org_id IS NOT NULL AND rb.scope_type = 'INSTANCE' THEN 'ORG'
         ELSE rb.scope_type END,
    CASE WHEN p.org_id IS NOT NULL AND rb.scope_type = 'INSTANCE' THEN p.org_id ELSE rb.scope_id END,
    rb.role_name, rb.version, rb.created_at_ms
FROM _role_bindings_legacy_0029 rb JOIN principals p ON p.id = rb.principal_id;
DROP TABLE _role_bindings_legacy_0029;

CREATE TRIGGER trg_role_bindings_derive_scope_ins
AFTER INSERT ON role_bindings
WHEN EXISTS (SELECT 1 FROM principals p WHERE p.id = NEW.principal_id AND (NEW.scope_kind <> p.scope_kind OR NEW.org_key <> p.org_key OR NEW.org_id IS NOT p.org_id))
BEGIN
    UPDATE role_bindings SET
        scope_kind = (SELECT scope_kind FROM principals WHERE id = NEW.principal_id),
        org_key = (SELECT org_key FROM principals WHERE id = NEW.principal_id),
        org_id = CASE WHEN NEW.scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') THEN NULL ELSE (SELECT org_id FROM principals WHERE id = NEW.principal_id) END
    WHERE id = NEW.id;
END;
CREATE TRIGGER trg_role_bindings_derive_scope_upd
AFTER UPDATE OF principal_id ON role_bindings
WHEN EXISTS (SELECT 1 FROM principals p WHERE p.id = NEW.principal_id AND (NEW.scope_kind <> p.scope_kind OR NEW.org_key <> p.org_key OR NEW.org_id IS NOT p.org_id))
BEGIN
    UPDATE role_bindings SET
        scope_kind = (SELECT scope_kind FROM principals WHERE id = NEW.principal_id),
        org_key = (SELECT org_key FROM principals WHERE id = NEW.principal_id),
        org_id = CASE WHEN NEW.scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') THEN NULL ELSE (SELECT org_id FROM principals WHERE id = NEW.principal_id) END
    WHERE id = NEW.id;
END;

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

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
