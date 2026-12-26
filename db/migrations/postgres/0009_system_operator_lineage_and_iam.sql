-- =============================================================================
-- TP-IMP-0050 Step 2 (PostgreSQL 0009) — system_operator_lineage_and_iam
-- SYSTEM/OPERATOR decoupling (FND-007): principals/role_bindings gain
-- scope_kind + org_key with composite UNIQUE/FK integrity; 10 G1 IAM tables
-- created with FORCE RLS policies and per-role grants (target sections 4/6/7,
-- table identities preserved, owner transfers privilege-guarded).
-- Derivation rule: scope_kind/org_key always come from the principal;
-- org_id is NULL for system-scope binding types (INSTANCE/SYSTEM/
-- ENTERPRISE, preserving the RC9 bootstrap OPERATOR binding shape) and
-- the principal org otherwise. Legacy insert callers that do not set scope columns (pre-0050 code in
-- internal/iam/auth, internal/iam/oidc, internal/admin/http) are covered by
-- BEFORE INSERT derivation triggers that authoritatively derive scope from
-- the principal row (scope is a function of the principal, never caller input).
-- DEVIATION (documented): the target role_bindings scope-consistency CHECK is
-- not yet enforced because the RC9 bootstrap OPERATOR binding legitimately
-- attaches a SYSTEM-scope binding to the first tenant principal; the CHECK is
-- scheduled with the IAM wiring in TP-IMP-0052+. Composite FK + derivation
-- triggers enforce referential scope integrity from this step.
-- =============================================================================
SET lock_timeout = '2s';

-- Principals: scope expansion + backfill (org_id NULL => SYSTEM/__SYSTEM__).
ALTER TABLE principals ADD COLUMN org_key VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__';
ALTER TABLE principals ADD COLUMN scope_kind VARCHAR(16) NOT NULL DEFAULT 'TENANT' CHECK (scope_kind IN ('TENANT', 'SYSTEM'));
ALTER TABLE principals ADD COLUMN display_name VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE principals ADD COLUMN idp_federation_id VARCHAR(40);
ALTER TABLE principals ADD COLUMN scim_external_id VARCHAR(128);
ALTER TABLE principals ADD COLUMN mfa_required BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE principals ADD COLUMN password_must_rotate BOOLEAN NOT NULL DEFAULT FALSE;
-- Backfill under DISABLED row security: FORCE RLS would filter the UPDATE
-- to zero rows for an unfenced owner/migrator session (legacy upgrades run
-- as table owner; see 0008 header). Re-enabled with FORCE below.
ALTER TABLE principals DISABLE ROW LEVEL SECURITY;
UPDATE principals SET scope_kind = 'SYSTEM', org_key = '__SYSTEM__' WHERE org_id IS NULL;
UPDATE principals SET scope_kind = 'TENANT', org_key = org_id WHERE org_id IS NOT NULL;
DO $tanpopo_dropchecks$
DECLARE r record;
BEGIN
    FOR r IN SELECT conname FROM pg_catalog.pg_constraint WHERE conrelid = 'principals'::regclass AND contype = 'c' AND EXISTS (SELECT 1 FROM pg_catalog.unnest(conkey) AS k(attnum) JOIN pg_catalog.pg_attribute a ON a.attrelid = conrelid AND a.attnum = k.attnum WHERE a.attname = 'kind') LOOP
        EXECUTE pg_catalog.format('ALTER TABLE principals DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $tanpopo_dropchecks$;
ALTER TABLE principals ADD CONSTRAINT principals_kind_check CHECK (kind IN ('HUMAN_LOCAL', 'HUMAN_OIDC', 'HUMAN_SAML', 'SERVICE_ACCOUNT', 'ADMIN_SERVICE_TOKEN'));
ALTER TABLE principals ADD CONSTRAINT principals_scope_orgkey_uq UNIQUE (id, scope_kind, org_key);
ALTER TABLE principals ADD CONSTRAINT principals_scope_consistency_check CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id));

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_principal_scope()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF NEW.org_id IS NULL THEN
        NEW.scope_kind := 'SYSTEM'; NEW.org_key := '__SYSTEM__';
    ELSE
        NEW.scope_kind := 'TENANT'; NEW.org_key := NEW.org_id;
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_principals_derive_scope ON principals;
CREATE TRIGGER trg_principals_derive_scope BEFORE INSERT OR UPDATE OF org_id ON principals
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_principal_scope();

-- Role bindings: scope expansion + backfill from principal + composite FK.
ALTER TABLE role_bindings ADD COLUMN org_key VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__';
ALTER TABLE role_bindings ADD COLUMN scope_kind VARCHAR(16) NOT NULL DEFAULT 'TENANT' CHECK (scope_kind IN ('TENANT', 'SYSTEM'));
ALTER TABLE role_bindings ALTER COLUMN scope_id TYPE VARCHAR(128);
ALTER TABLE role_bindings DROP CONSTRAINT IF EXISTS role_bindings_check;
ALTER TABLE role_bindings DISABLE ROW LEVEL SECURITY;
UPDATE role_bindings rb SET scope_kind = p.scope_kind, org_key = p.org_key, org_id = CASE WHEN rb.scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') THEN NULL ELSE p.org_id END
FROM principals p WHERE p.id = rb.principal_id;
UPDATE role_bindings rb SET scope_type = 'SYSTEM'
FROM principals p WHERE p.id = rb.principal_id AND p.org_id IS NULL AND rb.scope_type IN ('ORG', 'PROJECT');
DO $tanpopo_dropchecks$
DECLARE r record;
BEGIN
    FOR r IN SELECT conname FROM pg_catalog.pg_constraint WHERE conrelid = 'role_bindings'::regclass AND contype = 'c' AND EXISTS (SELECT 1 FROM pg_catalog.unnest(conkey) AS k(attnum) JOIN pg_catalog.pg_attribute a ON a.attrelid = conrelid AND a.attnum = k.attnum WHERE a.attname = 'scope_type') LOOP
        EXECUTE pg_catalog.format('ALTER TABLE role_bindings DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $tanpopo_dropchecks$;
ALTER TABLE role_bindings ADD CONSTRAINT role_bindings_scope_type_check CHECK (scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT'));
ALTER TABLE role_bindings DROP CONSTRAINT IF EXISTS role_bindings_principal_id_fkey;
ALTER TABLE role_bindings ADD CONSTRAINT role_bindings_principal_scope_fk FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals (id, scope_kind, org_key) ON DELETE CASCADE;
ALTER TABLE role_bindings ADD CONSTRAINT role_bindings_principal_scope_role_uq UNIQUE (principal_id, scope_type, scope_id, role_name);
-- Re-enable enforcement only after composite-FK validation: RI lookups on
-- principals run under the caller's policies and would false-fail while
-- FORCE RLS hides referenced rows from an unfenced migration session.
ALTER TABLE principals ENABLE ROW LEVEL SECURITY;
ALTER TABLE principals FORCE ROW LEVEL SECURITY;
ALTER TABLE role_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE role_bindings FORCE ROW LEVEL SECURITY;
-- Operator transactions must be able to read tenant principals: bootstrap
-- Complete inserts the OPERATOR binding inside an operator-tenancy tx
-- (app.current_org_id=''), and the derivation trigger below reads the
-- principal row to derive binding scope. The RC9 tenant_isolation USING
-- clause hid tenant principals from operator txs (system rows only),
-- which broke that flow with a composite-FK violation. Narrowing (SA
-- delta Medium): tenant_isolation stays org-only for every role; a
-- separate SELECT policy grants operator visibility only to
-- operator/migrator/legacy handles, so a cp_tenant session gains nothing
-- from spoofing is_instance_operator (spoof-negative proven live in the
-- TP-IMP-0050 suite). WITH CHECK is unchanged from RC9.
DROP POLICY IF EXISTS tenant_isolation ON principals;
CREATE POLICY tenant_isolation ON principals
    USING (
        org_id = current_setting('app.current_org_id', true)
    )
    WITH CHECK (
        org_id = current_setting('app.current_org_id', true)
        OR (org_id IS NULL AND current_setting('app.is_instance_operator', true) = 'true')
    );
DROP POLICY IF EXISTS operator_principal_read ON principals;
DO $tanpopo_operator_policy$
DECLARE v_roles text;
BEGIN
    SELECT pg_catalog.string_agg(pg_catalog.quote_ident(rolname), ', ' ORDER BY rolname)
      INTO v_roles
      FROM pg_catalog.pg_roles
     WHERE rolname IN ('tanpopo_cp_ops_app', 'tanpopo_migrator', 'tanpopo_app');
    IF v_roles IS NOT NULL THEN
        EXECUTE pg_catalog.format(
            'CREATE POLICY operator_principal_read ON principals FOR SELECT TO %s USING (current_setting(''app.is_instance_operator'', true) = ''true'')',
            v_roles);
    ELSE
        RAISE NOTICE 'tanpopo: operator principal-read policy deferred to superuser bootstrap (no operator roles exist yet)';
    END IF;
END $tanpopo_operator_policy$;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_role_binding_scope()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE v_scope VARCHAR(16); v_key VARCHAR(40); v_org VARCHAR(40);
BEGIN
    -- TG_TABLE_SCHEMA (never the caller's search_path) locates the
    -- principals table beside the triggering role_bindings table: the
    -- production tanpopo schema and legacy isolated-test schemas both
    -- resolve correctly under the pinned search_path above. Operator
    -- transactions read the principal via the tenant_isolation USING
    -- expansion above.
    EXECUTE pg_catalog.format('SELECT scope_kind, org_key, org_id FROM %I.principals WHERE id = $1', TG_TABLE_SCHEMA)
        INTO v_scope, v_key, v_org USING NEW.principal_id;
    -- EXECUTE INTO does not set FOUND; scope_kind is NOT NULL on every
    -- principals row, so its presence is the found signal.
    IF v_scope IS NOT NULL THEN
        NEW.scope_kind := v_scope; NEW.org_key := v_key;
        NEW.org_id := CASE WHEN NEW.scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') THEN NULL ELSE v_org END;
    END IF;
    RETURN NEW;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_derive_role_binding_scope() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_derive_role_binding_scope()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_role_binding_scope() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_role_bindings_derive_scope ON role_bindings;
CREATE TRIGGER trg_role_bindings_derive_scope BEFORE INSERT OR UPDATE OF principal_id ON role_bindings
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_role_binding_scope();

-- [001/129] (G1 | SCEN-E | RLS=ENT_ROOT) enterprises — Optional top-level Enterprise umbrella governing multiple Organizations (DOM-10, FEAT-066, LC-10)
CREATE TABLE enterprises (
    id                                   VARCHAR(40) NOT NULL,
    slug                                 VARCHAR(64) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    status                               VARCHAR(40) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED')),
    domicile_jurisdiction                VARCHAR(32),
    governance_ceiling_jcs               JSONB NOT NULL DEFAULT '{}'::jsonb,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (slug)
);

-- [003/129] (G1 | SCEN-E | RLS=TENANT) org_units — Nested organizational units with materialized ancestor path <= depth 6 (DOM-10, FEAT-066, LC-10)
CREATE TABLE org_units (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    parent_org_unit_id                   VARCHAR(40),
    slug                                 VARCHAR(64) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    materialized_path                    VARCHAR(512) NOT NULL,
    depth                                INTEGER NOT NULL DEFAULT 1 CHECK (depth >= 1 AND depth <= 6),
    status                               VARCHAR(40) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, parent_org_unit_id) REFERENCES org_units(org_id, id) ON DELETE RESTRICT
);

-- [010/129] (G1 | SCEN-E | RLS=LOGIN_DIR) principal_login_directory — Blind HMAC-SHA256 email login locator queried via tanpopo_lookup_login_candidates (ADR-CAND-12, FEAT-060)
CREATE TABLE principal_login_directory (
    email_hmac                           BYTEA NOT NULL CHECK (pg_catalog.octet_length(email_hmac) <= 32),
    principal_id                         VARCHAR(40) NOT NULL,
    scope_kind                           VARCHAR(16) NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (email_hmac, org_key, principal_id),
    UNIQUE (email_hmac, org_key),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);

-- [011/129] (G1 | SCEN-E | RLS=HYBRID_SYS) admin_sessions — Cluster-persistent browser admin sessions __Host-tanpopo_session with CSRF & step-up MFA tracking (FEAT-060)
CREATE TABLE admin_sessions (
    id                                   VARCHAR(40) NOT NULL,
    session_token_sha256                 BYTEA NOT NULL CHECK (pg_catalog.octet_length(session_token_sha256) = 32),
    principal_id                         VARCHAR(40) NOT NULL,
    scope_kind                           VARCHAR(16) NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    csrf_secret_sealed                   BYTEA NOT NULL CHECK (pg_catalog.octet_length(csrf_secret_sealed) <= 256),
    csrf_nonce                           BYTEA NOT NULL CHECK (pg_catalog.octet_length(csrf_nonce) <= 32),
    mfa_verified                         BOOLEAN NOT NULL DEFAULT FALSE,
    mfa_verified_at_ms                   BIGINT,
    ip_prefix                            VARCHAR(64),
    user_agent_sha256                    VARCHAR(64) CHECK (user_agent_sha256 IS NULL OR pg_catalog.length(user_agent_sha256) = 64),
    idle_expires_at_ms                   BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    revoked_at_ms                        BIGINT,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (session_token_sha256),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id)),
    CHECK (created_at_ms > 0 AND idle_expires_at_ms > created_at_ms AND expires_at_ms >= idle_expires_at_ms),
    CHECK ((scope_kind = 'SYSTEM' AND expires_at_ms <= created_at_ms + 28800000) OR (scope_kind = 'TENANT' AND expires_at_ms <= created_at_ms + 86400000)),
    CHECK ((mfa_verified = FALSE AND mfa_verified_at_ms IS NULL) OR (mfa_verified = TRUE AND mfa_verified_at_ms IS NOT NULL AND mfa_verified_at_ms >= created_at_ms AND mfa_verified_at_ms <= expires_at_ms))
);

-- [012/129] (G1 | SCEN-E | RLS=HYBRID_SYS) mfa_enrollments — WebAuthn/Passkey COSE keys, AEAD-sealed RFC 6238 TOTP secrets & recovery code digests (FEAT-060)
CREATE TABLE mfa_enrollments (
    id                                   VARCHAR(40) NOT NULL,
    principal_id                         VARCHAR(40) NOT NULL,
    scope_kind                           VARCHAR(16) NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    factor_kind                          VARCHAR(24) NOT NULL CHECK (factor_kind IN ('WEBAUTHN_PASSKEY', 'TOTP_SHA1', 'RECOVERY_CODE_SET')),
    label                                VARCHAR(128) NOT NULL,
    sealed_secret_or_cose_key            BYTEA NOT NULL CHECK (pg_catalog.octet_length(sealed_secret_or_cose_key) <= 4096),
    aead_nonce                           BYTEA CHECK (aead_nonce IS NULL OR pg_catalog.octet_length(aead_nonce) <= 32),
    webauthn_credential_id               VARCHAR(255),
    sign_count                           BIGINT NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
    verified                             BOOLEAN NOT NULL DEFAULT FALSE,
    last_used_at_ms                      BIGINT,
    revoked_at_ms                        BIGINT,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);

-- [013/129] (G1 | SCEN-E | RLS=TENANT) idp_federations — Multi-tenant OIDC PKCE & hardened SAML 2.0 workforce SSO configurations (DOM-10, FEAT-061)
CREATE TABLE idp_federations (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    protocol_kind                        VARCHAR(16) NOT NULL CHECK (protocol_kind IN ('OIDC_PKCE', 'SAML_2_0')),
    slug                                 VARCHAR(64) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    issuer_url                           TEXT NOT NULL,
    sso_url                              TEXT NOT NULL,
    acs_url                              TEXT NOT NULL,
    client_id                            VARCHAR(255),
    secret_credential_id                 VARCHAR(40),
    pinned_cert_sha256s_json             JSONB NOT NULL DEFAULT '[]'::jsonb,
    group_role_mappings_json             JSONB NOT NULL DEFAULT '[]'::jsonb,
    enforce_sso_only                     BOOLEAN NOT NULL DEFAULT FALSE,
    handshake_verified                   BOOLEAN NOT NULL DEFAULT FALSE,
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (NOT (enforce_sso_only IS TRUE AND handshake_verified IS FALSE))
);

-- [014/129] (G1 | SCEN-E | RLS=TENANT) scim_tokens — SCIM 2.0 directory bearer tokens scim_tp_* isolated strictly to /scim/v2/* (DOM-10, FEAT-062, LC-04)
CREATE TABLE scim_tokens (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    name                                 VARCHAR(128) NOT NULL,
    token_prefix                         VARCHAR(24) NOT NULL CHECK (token_prefix LIKE 'scim_tp_%'),
    token_sha256                         BYTEA NOT NULL CHECK (pg_catalog.octet_length(token_sha256) <= 32),
    created_by_principal_id              VARCHAR(40),
    state                                VARCHAR(24) NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'SUSPENDED', 'EXPIRED', 'REVOKED')),
    expires_at_ms                        BIGINT NOT NULL,
    last_used_at_ms                      BIGINT,
    revoked_at_ms                        BIGINT,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (token_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (created_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL
);

-- [015/129] (G1 | SCEN-E | RLS=TENANT) wif_trust_policies — Inbound secretless Workload Identity Federation trust policies for /v1/sts/token (DOM-10, FEAT-064)
CREATE TABLE wif_trust_policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    name                                 VARCHAR(128) NOT NULL,
    issuer_url                           TEXT NOT NULL,
    audience                             VARCHAR(255) NOT NULL,
    subject_pin_expr                     VARCHAR(512) NOT NULL,
    claim_filter_ast_jcs                 TEXT NOT NULL DEFAULT '{}',
    allowed_planes                       VARCHAR(64) NOT NULL CHECK (pg_catalog.length(pg_catalog.btrim(allowed_planes)) > 0),
    allowed_models_json                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_routes_json                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    max_ttl_ms                           INTEGER NOT NULL DEFAULT 900000 CHECK (max_ttl_ms >= 60000 AND max_ttl_ms <= 900000),
    jwks_cache_json                      JSONB NOT NULL DEFAULT '{}'::jsonb,
    jwks_cached_at_ms                    BIGINT,
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
);

-- [016/129] (G1 | SCEN-E | RLS=HYBRID_SYS) admin_api_tokens — Scoped Personal Access Tokens pat_tp_* and Service Account Keys sak_tp_* (DOM-10, FEAT-065, FND-012, LC-04)
CREATE TABLE admin_api_tokens (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    principal_id                         VARCHAR(40) NOT NULL,
    scope_kind                           VARCHAR(16) NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    token_kind                           VARCHAR(16) NOT NULL CHECK (token_kind IN ('PAT', 'SAK')),
    name                                 VARCHAR(128) NOT NULL,
    token_prefix                         VARCHAR(24) NOT NULL CHECK (token_prefix LIKE 'pat_tp_%' OR token_prefix LIKE 'sak_tp_%'),
    last_four                            VARCHAR(4) NOT NULL CHECK (pg_catalog.length(last_four) = 4),
    token_sha256                         BYTEA NOT NULL CHECK (pg_catalog.octet_length(token_sha256) <= 32),
    scoped_roles_json                    JSONB NOT NULL DEFAULT '[]'::jsonb,
    scoped_project_ids_json              JSONB NOT NULL DEFAULT '[]'::jsonb,
    cidr_allowlist_json                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'SUSPENDED', 'EXPIRED', 'REVOKED')),
    expires_at_ms                        BIGINT NOT NULL,
    last_used_at_ms                      BIGINT,
    revoked_at_ms                        BIGINT,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (token_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES principals(id, scope_kind, org_key) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);

-- [017/129] (G1 | SCEN-E | RLS=GLOBAL_OPS) migration_principal_lineage — Reversible lineage audit map for FND-007 org_1 bootstrap OPERATOR decoupling (ADR-CAND-12, DOC-04 §6.3)
CREATE TABLE migration_principal_lineage (
    migration_id                         VARCHAR(40) NOT NULL,
    legacy_principal_id                  VARCHAR(40) NOT NULL,
    legacy_org_id                        VARCHAR(40) NOT NULL,
    new_system_principal_id              VARCHAR(40) NOT NULL,
    repointed_role_binding_ids_json      JSONB NOT NULL DEFAULT '[]'::jsonb,
    reversible_backup_jcs                JSONB NOT NULL DEFAULT '{}'::jsonb,
    migrated_at_ms                       BIGINT NOT NULL,
    PRIMARY KEY (migration_id),
    UNIQUE (legacy_principal_id, new_system_principal_id)
);

-- FORCE RLS policies for G1-new tables (target section 6).
ALTER TABLE enterprises ENABLE ROW LEVEL SECURITY;
ALTER TABLE enterprises FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON enterprises FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY ent_tenant_read ON enterprises FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_enterprise_id', true));
CREATE POLICY ent_ops_manage ON enterprises FOR ALL TO tanpopo_cp_ops_app USING ((pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE org_units ENABLE ROW LEVEL SECURITY;
ALTER TABLE org_units FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON org_units FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON org_units FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE principal_login_directory ENABLE ROW LEVEL SECURITY;
ALTER TABLE principal_login_directory FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON principal_login_directory FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON principal_login_directory FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON principal_login_directory FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE admin_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE admin_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON admin_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON admin_sessions FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON admin_sessions FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE mfa_enrollments ENABLE ROW LEVEL SECURITY;
ALTER TABLE mfa_enrollments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON mfa_enrollments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON mfa_enrollments FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON mfa_enrollments FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE idp_federations ENABLE ROW LEVEL SECURITY;
ALTER TABLE idp_federations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON idp_federations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON idp_federations FOR ALL TO tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE scim_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE scim_tokens FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON scim_tokens FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON scim_tokens FOR ALL TO tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE wif_trust_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE wif_trust_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON wif_trust_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON wif_trust_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE admin_api_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE admin_api_tokens FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON admin_api_tokens FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON admin_api_tokens FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON admin_api_tokens FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

-- Per-role grants (target section 7) for G1-new + expanded tables.
REVOKE ALL ON TABLE enterprises FROM PUBLIC;
GRANT SELECT ON TABLE enterprises TO tanpopo_dp_app;
GRANT SELECT ON TABLE enterprises TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE enterprises TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE organizations FROM PUBLIC;
GRANT SELECT ON TABLE organizations TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE organizations TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE organizations TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE org_units FROM PUBLIC;
GRANT SELECT ON TABLE org_units TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE org_units TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE projects FROM PUBLIC;
GRANT SELECT ON TABLE projects TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE projects TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE environments FROM PUBLIC;
GRANT SELECT ON TABLE environments TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE environments TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE principals FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE principals TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE principals TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE role_bindings FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE role_bindings TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE role_bindings TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE member_enrollment_tokens FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE member_enrollment_tokens TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE virtual_keys FROM PUBLIC;
GRANT SELECT ON TABLE virtual_keys TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE virtual_keys TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE principal_login_directory FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE principal_login_directory TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE principal_login_directory TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE admin_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE admin_sessions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE admin_sessions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE mfa_enrollments FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE mfa_enrollments TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE mfa_enrollments TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE idp_federations FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE idp_federations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE scim_tokens FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE scim_tokens TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE wif_trust_policies FROM PUBLIC;
GRANT SELECT ON TABLE wif_trust_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE wif_trust_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE admin_api_tokens FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE admin_api_tokens TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE admin_api_tokens TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE migration_principal_lineage FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE migration_principal_lineage TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE org_encryption_keys FROM PUBLIC;
GRANT SELECT ON TABLE org_encryption_keys TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE org_encryption_keys TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE project_encryption_keys FROM PUBLIC;
GRANT SELECT ON TABLE project_encryption_keys TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE project_encryption_keys TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE secret_credentials FROM PUBLIC;
GRANT SELECT ON TABLE secret_credentials TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE secret_credentials TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE vault_key_generations FROM PUBLIC;
GRANT SELECT ON TABLE vault_key_generations TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE vault_key_generations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE vault_shred_requests FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE vault_shred_requests TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE vault_pending_shred_cleanups FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE vault_pending_shred_cleanups TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE oauth_authorization_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE oauth_authorization_sessions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE oauth_token_states FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE oauth_token_states TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE oauth_token_states TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE oauth_token_leases FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE oauth_token_leases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE oauth_token_leases TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE extension_packages FROM PUBLIC;
GRANT SELECT ON TABLE extension_packages TO tanpopo_dp_app;
GRANT SELECT ON TABLE extension_packages TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE extension_packages TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE extension_versions FROM PUBLIC;
GRANT SELECT ON TABLE extension_versions TO tanpopo_dp_app;
GRANT SELECT ON TABLE extension_versions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE extension_versions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE extension_installations FROM PUBLIC;
GRANT SELECT ON TABLE extension_installations TO tanpopo_dp_app;
GRANT SELECT ON TABLE extension_installations TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE extension_installations TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE provider_adapters FROM PUBLIC;
GRANT SELECT ON TABLE provider_adapters TO tanpopo_dp_app;
GRANT SELECT ON TABLE provider_adapters TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE provider_adapters TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE provider_connections FROM PUBLIC;
GRANT SELECT ON TABLE provider_connections TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE provider_connections TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE connection_secret_bindings FROM PUBLIC;
GRANT SELECT ON TABLE connection_secret_bindings TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE connection_secret_bindings TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE logical_models FROM PUBLIC;
GRANT SELECT ON TABLE logical_models TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE logical_models TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE logical_models TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE model_deployments FROM PUBLIC;
GRANT SELECT ON TABLE model_deployments TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE model_deployments TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE policies FROM PUBLIC;
GRANT SELECT ON TABLE policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE route_policies FROM PUBLIC;
GRANT SELECT ON TABLE route_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE route_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE route_targets FROM PUBLIC;
GRANT SELECT ON TABLE route_targets TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE route_targets TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE config_changelog FROM PUBLIC;
GRANT SELECT ON TABLE config_changelog TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE config_changelog TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE config_changelog TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE response_cache_entries FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE response_cache_entries TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE response_cache_entries TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE idempotency_records FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE idempotency_records TO tanpopo_dp_app;
GRANT SELECT ON TABLE idempotency_records TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE budget_ledgers FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE budget_ledgers TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE budget_ledgers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE budget_reservations FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE budget_reservations TO tanpopo_dp_app;
GRANT SELECT ON TABLE budget_reservations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE budget_reservation_ledgers FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE budget_reservation_ledgers TO tanpopo_dp_app;
GRANT SELECT ON TABLE budget_reservation_ledgers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE valkey_hold_checkpoints FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE valkey_hold_checkpoints TO tanpopo_dp_app;
GRANT SELECT ON TABLE valkey_hold_checkpoints TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE usage_settlements FROM PUBLIC;
REVOKE ALL ON TABLE usage_settlements_2026_11 FROM PUBLIC;
REVOKE ALL ON TABLE usage_settlements_2026_12 FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE usage_settlements TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE usage_settlements_2026_11 TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE usage_settlements_2026_12 TO tanpopo_dp_app;
GRANT SELECT ON TABLE usage_settlements TO tanpopo_cp_tenant_app;
GRANT SELECT ON TABLE usage_settlements_2026_11 TO tanpopo_cp_tenant_app;
GRANT SELECT ON TABLE usage_settlements_2026_12 TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE usage_rollups_hourly FROM PUBLIC;
GRANT SELECT ON TABLE usage_rollups_hourly TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE usage_rollups_hourly TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE mcp_servers FROM PUBLIC;
GRANT SELECT ON TABLE mcp_servers TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_servers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE mcp_tools FROM PUBLIC;
GRANT SELECT ON TABLE mcp_tools TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_tools TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE mcp_tool_grants FROM PUBLIC;
GRANT SELECT ON TABLE mcp_tool_grants TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE mcp_tool_grants TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE approval_requests FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE approval_requests TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE approval_requests TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE approval_requests TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE agent_endpoints FROM PUBLIC;
GRANT SELECT ON TABLE agent_endpoints TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE agent_endpoints TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE a2a_tasks FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE a2a_tasks TO tanpopo_dp_app;
GRANT SELECT ON TABLE a2a_tasks TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE org_extension_policies FROM PUBLIC;
GRANT SELECT ON TABLE org_extension_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE org_extension_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE extension_revocations FROM PUBLIC;
GRANT SELECT ON TABLE extension_revocations TO tanpopo_dp_app;
GRANT SELECT ON TABLE extension_revocations TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE extension_revocations TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE extension_revocation_actions FROM PUBLIC;
GRANT SELECT ON TABLE extension_revocation_actions TO tanpopo_dp_app;
GRANT SELECT ON TABLE extension_revocation_actions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE extension_revocation_actions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE marketplace_feed_cursors FROM PUBLIC;
GRANT SELECT ON TABLE marketplace_feed_cursors TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE marketplace_feed_cursors TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE marketplace_index_entries FROM PUBLIC;
GRANT SELECT ON TABLE marketplace_index_entries TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE marketplace_index_entries TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE request_traces_meta FROM PUBLIC;
REVOKE ALL ON TABLE request_traces_meta_2026_11 FROM PUBLIC;
REVOKE ALL ON TABLE request_traces_meta_2026_12 FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE request_traces_meta TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE request_traces_meta_2026_11 TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE request_traces_meta_2026_12 TO tanpopo_dp_app;
GRANT SELECT ON TABLE request_traces_meta TO tanpopo_cp_tenant_app;
GRANT SELECT ON TABLE request_traces_meta_2026_11 TO tanpopo_cp_tenant_app;
GRANT SELECT ON TABLE request_traces_meta_2026_12 TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE debug_payload_blobs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE debug_payload_blobs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE debug_payload_blobs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE audit_events FROM PUBLIC;
REVOKE ALL ON TABLE audit_events_2026_11 FROM PUBLIC;
REVOKE ALL ON TABLE audit_events_2026_12 FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE audit_events TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE audit_events_2026_11 TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE audit_events_2026_12 TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE audit_events TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE audit_events_2026_11 TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE audit_events_2026_12 TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE audit_events TO tanpopo_cp_ops_app;
GRANT SELECT, INSERT ON TABLE audit_events_2026_11 TO tanpopo_cp_ops_app;
GRANT SELECT, INSERT ON TABLE audit_events_2026_12 TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE admin_change_requests FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE admin_change_requests TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE admin_change_requests TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE emergency_kill_switches FROM PUBLIC;
GRANT SELECT ON TABLE emergency_kill_switches TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE emergency_kill_switches TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE emergency_kill_switches TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE webhook_subscriptions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE webhook_subscriptions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE webhook_event_outbox FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE webhook_event_outbox TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE webhook_event_outbox TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE webhook_deliveries FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE webhook_deliveries TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE cluster_nodes FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE cluster_nodes TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE cluster_nodes TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE distributed_leases FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE distributed_leases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE distributed_leases TO tanpopo_cp_ops_app;
GRANT SELECT ON TABLE organizations TO tanpopo_definer;
GRANT SELECT ON TABLE projects TO tanpopo_definer;
GRANT SELECT ON TABLE principals TO tanpopo_definer;
GRANT SELECT ON TABLE role_bindings TO tanpopo_definer;
GRANT SELECT ON TABLE mfa_enrollments TO tanpopo_definer;
GRANT SELECT ON TABLE admin_change_requests TO tanpopo_definer;
GRANT SELECT ON TABLE org_encryption_keys TO tanpopo_definer;
GRANT SELECT ON TABLE project_encryption_keys TO tanpopo_definer;
GRANT SELECT ON TABLE vault_shred_requests TO tanpopo_definer;
GRANT SELECT ON TABLE config_changelog TO tanpopo_definer;
GRANT SELECT ON TABLE principal_login_directory TO tanpopo_definer;
GRANT SELECT ON TABLE admin_sessions TO tanpopo_definer;
GRANT SELECT ON TABLE oauth_authorization_sessions TO tanpopo_definer;
GRANT SELECT ON TABLE wif_trust_policies TO tanpopo_definer;
GRANT SELECT ON TABLE idp_federations TO tanpopo_definer;
GRANT SELECT ON TABLE member_enrollment_tokens TO tanpopo_definer;
GRANT SELECT ON TABLE admin_api_tokens TO tanpopo_definer;
GRANT SELECT ON TABLE scim_tokens TO tanpopo_definer;
GRANT SELECT ON TABLE virtual_keys TO tanpopo_definer;
GRANT SELECT ON TABLE emergency_kill_switches TO tanpopo_definer;
GRANT SELECT ON TABLE org_extension_policies TO tanpopo_definer;
GRANT SELECT ON TABLE provider_connections TO tanpopo_definer;
GRANT SELECT ON TABLE model_deployments TO tanpopo_definer;
GRANT SELECT ON TABLE webhook_event_outbox TO tanpopo_definer;
GRANT SELECT ON TABLE budget_reservations TO tanpopo_definer;
GRANT SELECT ON TABLE approval_requests TO tanpopo_definer;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE enterprises OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for enterprises';
END;
BEGIN EXECUTE 'ALTER TABLE org_units OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for org_units';
END;
BEGIN EXECUTE 'ALTER TABLE principal_login_directory OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for principal_login_directory';
END;
BEGIN EXECUTE 'ALTER TABLE admin_sessions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for admin_sessions';
END;
BEGIN EXECUTE 'ALTER TABLE mfa_enrollments OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for mfa_enrollments';
END;
BEGIN EXECUTE 'ALTER TABLE idp_federations OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for idp_federations';
END;
BEGIN EXECUTE 'ALTER TABLE scim_tokens OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for scim_tokens';
END;
BEGIN EXECUTE 'ALTER TABLE wif_trust_policies OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for wif_trust_policies';
END;
BEGIN EXECUTE 'ALTER TABLE admin_api_tokens OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for admin_api_tokens';
END;
BEGIN EXECUTE 'ALTER TABLE migration_principal_lineage OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for migration_principal_lineage';
END;
END $tanpopo_owner$;

-- ARCH-011 deferred indexes on Step-2 tables.
CREATE INDEX IF NOT EXISTS idx_org_units_path ON org_units (org_id, materialized_path);
CREATE INDEX IF NOT EXISTS idx_login_dir_principal ON principal_login_directory (principal_id);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_expiry ON admin_sessions (expires_at_ms) WHERE revoked_at_ms IS NULL;
CREATE INDEX IF NOT EXISTS idx_admin_api_tokens_expiry ON admin_api_tokens (expires_at_ms, org_id) WHERE state = 'ISSUED_ACTIVE';
