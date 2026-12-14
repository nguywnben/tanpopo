-- =============================================================================
-- TP-IMP-0050 Step 3 (PostgreSQL 0010) — vault_kek_privacy_worm_and_witness
-- Immutable witness_org_digest / witness_project_digest population (FND-001
-- lineage): columns backfilled in-kernel as 'hmac-sha256:' || hex(sha256(
-- 'tanpopo:witness:org:v1:' || id)) resp. ('...project:v1:' || org_id || ':'
-- || id) — byte-identical to port.WitnessOrgDigest/WitnessProjectDigest —
-- then constrained NOT NULL + format CHECK + UNIQUE with BEFORE UPDATE
-- immutability triggers. G2 tables (KEK registry, privacy salts, HPKE
-- capsules, classification policies, legal-hold WORM pair, tombstone witness
-- chain) extracted from target sections 3/4/6/7 with privilege-guarded owner
-- transfers. Runtime roles hold ZERO direct writes on tombstone_witness_entries.
-- =============================================================================
SET lock_timeout = '2s';

-- Organizations expansion + witness digest.
ALTER TABLE organizations ADD COLUMN enterprise_id VARCHAR(40);
ALTER TABLE organizations ADD CONSTRAINT organizations_enterprise_id_fk FOREIGN KEY (enterprise_id) REFERENCES enterprises (id) ON DELETE SET NULL;
ALTER TABLE organizations ALTER COLUMN status TYPE VARCHAR(40);
DO $tanpopo_dropchecks$
DECLARE r record;
BEGIN
    FOR r IN SELECT conname FROM pg_catalog.pg_constraint WHERE conrelid = 'organizations'::regclass AND contype = 'c' AND EXISTS (SELECT 1 FROM pg_catalog.unnest(conkey) AS k(attnum) JOIN pg_catalog.pg_attribute a ON a.attrelid = conrelid AND a.attnum = k.attnum WHERE a.attname = 'status') LOOP
        EXECUTE pg_catalog.format('ALTER TABLE organizations DROP CONSTRAINT %I', r.conname);
    END LOOP;
    FOR r IN SELECT conname FROM pg_catalog.pg_constraint WHERE conrelid = 'organizations'::regclass AND contype = 'c' AND EXISTS (SELECT 1 FROM pg_catalog.unnest(conkey) AS k(attnum) JOIN pg_catalog.pg_attribute a ON a.attrelid = conrelid AND a.attnum = k.attnum WHERE a.attname = 'min_plugin_trust') LOOP
        EXECUTE pg_catalog.format('ALTER TABLE organizations DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $tanpopo_dropchecks$;
ALTER TABLE organizations ADD CONSTRAINT organizations_status_check CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED', 'DELETING', 'PENDING_ERASURE'));
ALTER TABLE organizations ADD CONSTRAINT organizations_min_plugin_trust_check CHECK (min_plugin_trust IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED', 'OFFICIAL_ONLY', 'VERIFIED_OR_ENTERPRISE_SIGNED', 'VERIFIED_ONLY', 'ANY_APPROVED'));
ALTER TABLE organizations ADD COLUMN billing_timezone VARCHAR(64) NOT NULL DEFAULT 'UTC';
ALTER TABLE organizations ADD COLUMN deletion_protection BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE organizations ADD COLUMN compliance_profile VARCHAR(32) NOT NULL DEFAULT 'STANDARD' CHECK (compliance_profile IN ('STANDARD', 'EU_AI_ACT_HIGH_RISK', 'HIPAA_COVERED', 'REGULATED_FINANCIAL'));
ALTER TABLE organizations ADD COLUMN retention_config_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE organizations ADD COLUMN license_policy_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE organizations ADD COLUMN witness_org_digest VARCHAR(80);
ALTER TABLE organizations DISABLE ROW LEVEL SECURITY;
UPDATE organizations SET witness_org_digest = 'hmac-sha256:' || pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:org:v1:' || id, 'UTF8')), 'hex');
ALTER TABLE organizations ALTER COLUMN witness_org_digest SET NOT NULL;
ALTER TABLE organizations ADD CONSTRAINT organizations_witness_org_digest_format CHECK (witness_org_digest ~ '^hmac-sha256:[0-9a-f]{64}$');
ALTER TABLE organizations ADD CONSTRAINT organizations_witness_org_digest_uq UNIQUE (witness_org_digest);

-- Projects expansion + witness digest.
ALTER TABLE projects ADD COLUMN org_unit_id VARCHAR(40);
ALTER TABLE projects ADD CONSTRAINT projects_org_unit_fk FOREIGN KEY (org_id, org_unit_id) REFERENCES org_units (org_id, id) ON DELETE SET NULL;
ALTER TABLE projects ALTER COLUMN status TYPE VARCHAR(40);
DO $tanpopo_dropchecks$
DECLARE r record;
BEGIN
    FOR r IN SELECT conname FROM pg_catalog.pg_constraint WHERE conrelid = 'projects'::regclass AND contype = 'c' AND EXISTS (SELECT 1 FROM pg_catalog.unnest(conkey) AS k(attnum) JOIN pg_catalog.pg_attribute a ON a.attrelid = conrelid AND a.attnum = k.attnum WHERE a.attname = 'status') LOOP
        EXECUTE pg_catalog.format('ALTER TABLE projects DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $tanpopo_dropchecks$;
ALTER TABLE projects ADD CONSTRAINT projects_status_check CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'EMERGENCY_HALTED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED', 'DELETING', 'PENDING_ERASURE'));
ALTER TABLE projects ADD COLUMN allow_stateful_threads BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE projects ADD COLUMN default_thread_ttl_ms BIGINT NOT NULL DEFAULT 86400000 CHECK (default_thread_ttl_ms >= 60000);
ALTER TABLE projects ADD COLUMN witness_project_digest VARCHAR(80);
ALTER TABLE projects DISABLE ROW LEVEL SECURITY;
UPDATE projects SET witness_project_digest = 'hmac-sha256:' || pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:project:v1:' || org_id || ':' || id, 'UTF8')), 'hex');
ALTER TABLE projects ALTER COLUMN witness_project_digest SET NOT NULL;
ALTER TABLE projects ADD CONSTRAINT projects_witness_project_digest_format CHECK (witness_project_digest ~ '^hmac-sha256:[0-9a-f]{64}$');
ALTER TABLE projects ADD CONSTRAINT projects_witness_project_digest_uq UNIQUE (witness_project_digest);
ALTER TABLE organizations ENABLE ROW LEVEL SECURITY;
ALTER TABLE organizations FORCE ROW LEVEL SECURITY;
ALTER TABLE projects ENABLE ROW LEVEL SECURITY;
ALTER TABLE projects FORCE ROW LEVEL SECURITY;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF OLD.witness_org_digest IS DISTINCT FROM NEW.witness_org_digest THEN
        RAISE EXCEPTION 'witness_org_digest_immutable' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END; $$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_enforce_org_witness_digest_immutable()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable() FROM PUBLIC;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF OLD.witness_project_digest IS DISTINCT FROM NEW.witness_project_digest THEN
        RAISE EXCEPTION 'witness_project_digest_immutable' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END; $$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_enforce_project_witness_digest_immutable()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable() FROM PUBLIC;

CREATE TRIGGER trg_org_witness_digest_immutable
BEFORE UPDATE OF witness_org_digest ON organizations
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable();
CREATE TRIGGER trg_project_witness_digest_immutable
BEFORE UPDATE OF witness_project_digest ON projects
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable();

-- Digest derivation for legacy raw-SQL inserters (CI Stage 2 line-2 test
-- seeds and operator tooling) that do not populate the digest columns:
-- BEFORE INSERT fills the canonical in-kernel digest when the caller
-- supplies NULL/'', byte-identical to the backfill above and to
-- port.WitnessOrgDigest/WitnessProjectDigest. Production repositories
-- always supply the digest, so this is a no-op on the serving path;
-- format CHECK + UNIQUE + immutability still govern the stored value.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_org_witness_digest()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF NEW.witness_org_digest IS NULL OR NEW.witness_org_digest = '' THEN
        NEW.witness_org_digest := 'hmac-sha256:' || pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:org:v1:' || NEW.id, 'UTF8')), 'hex');
    END IF;
    RETURN NEW;
END; $$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_derive_org_witness_digest() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_derive_org_witness_digest()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_org_witness_digest() FROM PUBLIC;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_project_witness_digest()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF NEW.witness_project_digest IS NULL OR NEW.witness_project_digest = '' THEN
        NEW.witness_project_digest := 'hmac-sha256:' || pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:project:v1:' || NEW.org_id || ':' || NEW.id, 'UTF8')), 'hex');
    END IF;
    RETURN NEW;
END; $$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_derive_project_witness_digest() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_derive_project_witness_digest()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_project_witness_digest() FROM PUBLIC;

CREATE TRIGGER trg_org_witness_digest_derive
BEFORE INSERT ON organizations
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_org_witness_digest();
CREATE TRIGGER trg_project_witness_digest_derive
BEFORE INSERT ON projects
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_project_witness_digest();

-- [018/129] (G2 | SCEN-E | RLS=GLOBAL_OPS) vault_kek_registry — Master KEK lifecycle & KMS provider registry enforcing trg_org_dek_kek_active (ADR-CAND-12, FEAT-059, FND-001, LC-09)
CREATE TABLE vault_kek_registry (
    kek_key_id                           VARCHAR(128) NOT NULL,
    provider_kind                        VARCHAR(32) NOT NULL CHECK (provider_kind IN ('LOCAL_ENV', 'AWS_KMS', 'GCP_KMS', 'AZURE_KV', 'VAULT_TRANSIT', 'PKCS11')),
    key_uri                              TEXT NOT NULL,
    state                                VARCHAR(32) NOT NULL DEFAULT 'STAGED' CHECK (state IN ('STAGED', 'ACTIVE_PRIMARY', 'DECRYPT_ONLY_REWRAPPING', 'RETIRED_SCRUBBED', 'CRYPTO_SHREDDED')),
    envelope_format_version              INTEGER NOT NULL DEFAULT 2 CHECK (envelope_format_version >= 1 AND envelope_format_version <= 2),
    is_primary_wrap_key                  BOOLEAN NOT NULL DEFAULT FALSE,
    pending_rotation_obligation          BOOLEAN NOT NULL DEFAULT FALSE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    activated_at_ms                      BIGINT,
    retired_at_ms                        BIGINT,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (kek_key_id)
);

-- [028/129] (G2 | SCEN-E | RLS=TENANT) subject_privacy_salts — Per-(org, project, subject) pseudonymization salts wrapped under Project DEK for O(1) GDPR erasure (ADR-CAND-24, FEAT-135, LC-10)
CREATE TABLE subject_privacy_salts (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    subject_pseudonym                    VARCHAR(40) NOT NULL,
    subject_lookup_hmac                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(subject_lookup_hmac) = 64),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    wrapped_subject_salt                 BYTEA NOT NULL CHECK (pg_catalog.octet_length(wrapped_subject_salt) <= 256),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, subject_pseudonym),
    UNIQUE (org_id, project_id, subject_lookup_hmac),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);

-- [029/129] (G2 | SCEN-E | RLS=TENANT) hpke_debug_capsules — Recipient-HPKE-sealed (P-256 / MLKEM768-P256) <=72h failure debug capsules (DOM-23, FEAT-134, LC-13)
CREATE TABLE hpke_debug_capsules (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    request_id                           VARCHAR(64) NOT NULL,
    subject_pseudonym                    VARCHAR(40),
    custody_mode                         VARCHAR(32) NOT NULL CHECK (custody_mode IN ('RECIPIENT_HPKE_PRIMARY', 'FOUR_EYES_VAULT_SESSION')),
    hpke_kem_suite                       VARCHAR(40) NOT NULL CHECK (hpke_kem_suite IN ('DHKEM_P256_HKDF_SHA256', 'MLKEM768_P256_HKDF_SHA256', 'FIPS_ONLY_ECDH_P256_GCM', 'PROJECT_DEK_SESSION')),
    recipient_key_id                     VARCHAR(64) NOT NULL,
    hpke_enc_blob                        BYTEA NOT NULL CHECK (pg_catalog.octet_length(hpke_enc_blob) <= 4096),
    sealed_payload_blob                  BYTEA NOT NULL CHECK (pg_catalog.octet_length(sealed_payload_blob) <= 262144),
    state                                VARCHAR(24) NOT NULL CHECK (state IN ('POLICY_ARMED', 'SEALED_STORED', 'EXPORTED_AUDITED', 'TTL_EXPIRED_PURGED', 'SHREDDED')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms AND expires_at_ms <= created_at_ms + 259200000)
);

-- [030/129] (G2 | SCEN-E | RLS=TENANT) data_classification_policies — Jurisdiction-aware PII classification & RAM-only reversible tokenization rules (DOM-23, FEAT-136)
CREATE TABLE data_classification_policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    jurisdiction_profile                 VARCHAR(32) NOT NULL CHECK (jurisdiction_profile IN ('GLOBAL_BASELINE', 'EU_GDPR', 'US_HIPAA_FINRA', 'APAC_PDPA_APPI', 'CUSTOM')),
    pii_action                           VARCHAR(32) NOT NULL CHECK (pii_action IN ('BLOCK_422', 'REDACT_IRREVERSIBLE', 'REVERSIBLE_TOKENIZE_RAM')),
    entity_detectors_jcs                 JSONB NOT NULL DEFAULT '[]'::jsonb,
    fail_closed_on_fault                 BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
);

-- [031/129] (G2 | SCEN-E | RLS=TENANT) legal_hold_matters — 5-Dimension Scoped WORM Legal-Hold Matters with Dual-Custody & Matter-HPKE (ADR-CAND-24, FEAT-137, LC-12)
CREATE TABLE legal_hold_matters (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    matter_external_ref                  VARCHAR(128) NOT NULL,
    legal_citation_note                  TEXT NOT NULL,
    scoped_project_ids_jcs               JSONB NOT NULL DEFAULT '[]'::jsonb,
    scoped_record_classes_jcs            JSONB NOT NULL DEFAULT '[]'::jsonb,
    window_from_ms                       BIGINT NOT NULL,
    window_to_ms                         BIGINT NOT NULL,
    periodic_review_due_at_ms            BIGINT NOT NULL,
    enforcement_mode                     VARCHAR(24) NOT NULL DEFAULT 'ASYNC_VERIFIED' CHECK (enforcement_mode IN ('ASYNC_VERIFIED', 'FAIL_CLOSED_STRICT')),
    worm_backend_mode                    VARCHAR(32) NOT NULL CHECK (worm_backend_mode IN ('CLOUD_OBJECT_LOCK_COMPLIANCE', 'CLOUD_OBJECT_LOCK_GOVERNANCE', 'LOCAL_SEALED_HASH_CHAIN')),
    worm_manifest_head_jcs               JSONB NOT NULL DEFAULT '{}'::jsonb,
    hpke_kem_suite                       VARCHAR(40) NOT NULL DEFAULT 'DHKEM_P256_HKDF_SHA256' CHECK (hpke_kem_suite IN ('DHKEM_P256_HKDF_SHA256', 'MLKEM768_P256_HKDF_SHA256', 'FIPS_ONLY_ECDH_P256_GCM')),
    matter_hpke_public_key_b64           VARCHAR(4096) NOT NULL,
    matter_hpke_key_id                   VARCHAR(64) NOT NULL,
    scope_jcs_sha256                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(scope_jcs_sha256) = 64),
    proposer_principal_id                VARCHAR(40) NOT NULL,
    proposer_ed25519_sig_b64             TEXT NOT NULL,
    approver_principal_id                VARCHAR(40),
    approver_ed25519_sig_b64             TEXT,
    release_proposer_id                  VARCHAR(40),
    release_approver_id                  VARCHAR(40),
    release_token_jcs_json               JSONB,
    state                                VARCHAR(36) NOT NULL CHECK (state IN ('PROPOSED_SCOPED', 'DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER', 'RELEASED_RETENTION_RESUMED', 'EXPIRED_PURGED')),
    created_at_ms                        BIGINT NOT NULL,
    activated_at_ms                      BIGINT,
    released_at_ms                       BIGINT,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE RESTRICT,
    CHECK (window_to_ms >= window_from_ms),
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (release_approver_id IS NULL OR release_approver_id <> release_proposer_id),
    CHECK (proposer_ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(proposer_ed25519_sig_b64, 'base64')) = 64),
    CHECK (approver_ed25519_sig_b64 IS NULL OR (approver_ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(approver_ed25519_sig_b64, 'base64')) = 64)),
    CHECK (state NOT IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER', 'RELEASED_RETENTION_RESUMED') OR (approver_principal_id IS NOT NULL AND approver_ed25519_sig_b64 IS NOT NULL)),
    CHECK (state <> 'RELEASED_RETENTION_RESUMED' OR (release_proposer_id IS NOT NULL AND release_approver_id IS NOT NULL AND release_proposer_id <> release_approver_id AND release_token_jcs_json IS NOT NULL AND released_at_ms IS NOT NULL))
);

-- [032/129] (G2 | SCEN-E | RLS=TENANT) legal_hold_custodians — Normalized per-(matter, project, custodian psu_*) scope bindings for O(1) non-blanket erasure checks (ADR-CAND-24)
CREATE TABLE legal_hold_custodians (
    org_id                               VARCHAR(40) NOT NULL,
    matter_id                            VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    custodian_pseudonym                  VARCHAR(48) NOT NULL,
    added_at_ms                          BIGINT NOT NULL,
    PRIMARY KEY (org_id, matter_id, project_id, custodian_pseudonym),
    FOREIGN KEY (org_id, matter_id) REFERENCES legal_hold_matters(org_id, id) ON DELETE RESTRICT
);

-- [033/129] (G2 | SCEN-E | RLS=GLOBAL_OPS) tombstone_witness_entries — Zero-PII 8-kind cryptographic erasure & revocation Tombstone Witness mirror (ADR-CAND-27, BRULE-055, GPT6-LUNA-T04-01)
CREATE TABLE tombstone_witness_entries (
    witness_seq                          BIGINT NOT NULL CHECK (witness_seq >= 1),
    instance_id                          VARCHAR(64) NOT NULL,
    prev_entry_sha256                    VARCHAR(64) NOT NULL CHECK (pg_catalog.length(prev_entry_sha256) = 64),
    entry_jcs_sha256                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(entry_jcs_sha256) = 64),
    occurred_at_ms                       BIGINT NOT NULL,
    tombstone_kind                       VARCHAR(40) NOT NULL CHECK (tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED', 'MASTER_KEK_RETIRED', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')),
    org_id_digest                        VARCHAR(80) NOT NULL,
    project_id_digest                    VARCHAR(80),
    target_ref_digest                    VARCHAR(80) NOT NULL,
    max_fenced_generation                BIGINT NOT NULL DEFAULT 1 CHECK (max_fenced_generation >= 1),
    payload_jcs_json                     JSONB NOT NULL DEFAULT '{}'::jsonb,
    ed25519_key_id                       VARCHAR(64) NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    new_key_pop_sig_b64                  TEXT,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PREPARED_PENDING_WITNESS', 'APPLIED_AND_SYNCED')),
    external_witness_uri                 TEXT,
    witness_synced_at_ms                 BIGINT,
    PRIMARY KEY (witness_seq),
    UNIQUE (entry_jcs_sha256),
    CHECK (org_id_digest ~ '^(SYSTEM|hmac-sha256:[0-9a-f]{64})$'),
    CHECK (project_id_digest IS NULL OR project_id_digest ~ '^hmac-sha256:[0-9a-f]{64}$'),
    CHECK (target_ref_digest ~ '^(SYSTEM|hmac-sha256:[0-9a-f]{64})$'),
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64),
    CHECK (new_key_pop_sig_b64 IS NULL OR (new_key_pop_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(new_key_pop_sig_b64, 'base64')) = 64)),
    CHECK ((witness_seq = 1 AND tombstone_kind = 'WITNESS_GENESIS_ANCHOR' AND prev_entry_sha256 = '0000000000000000000000000000000000000000000000000000000000000000') OR (witness_seq >= 2 AND tombstone_kind <> 'WITNESS_GENESIS_ANCHOR' AND prev_entry_sha256 <> '0000000000000000000000000000000000000000000000000000000000000000')),
    CHECK ((tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'MASTER_KEK_RETIRED', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') AND org_id_digest = 'SYSTEM' AND project_id_digest IS NULL) OR (tombstone_kind IN ('ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED') AND org_id_digest <> 'SYSTEM' AND target_ref_digest <> 'SYSTEM' AND payload_jcs_json = '{}'::jsonb AND new_key_pop_sig_b64 IS NULL)),
    CHECK ((tombstone_kind IN ('WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') AND target_ref_digest = 'SYSTEM' AND new_key_pop_sig_b64 IS NOT NULL) OR (tombstone_kind NOT IN ('WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') AND new_key_pop_sig_b64 IS NULL)),
    CHECK ((state = 'PREPARED_PENDING_WITNESS' AND external_witness_uri IS NULL AND witness_synced_at_ms IS NULL) OR (state = 'APPLIED_AND_SYNCED' AND external_witness_uri IS NOT NULL AND external_witness_uri ~ '^(s3|gs|azblob|file|https)://[^[:space:]]+$' AND witness_synced_at_ms IS NOT NULL AND witness_synced_at_ms >= occurred_at_ms))
);

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_max_seq   BIGINT := 0;
    v_prev_sha  VARCHAR(64);
    v_gen_inst  VARCHAR(64);
    v_act_kid   VARCHAR(64);
    v_new_kid   VARCHAR(64);
    v_new_pub   TEXT;
BEGIN
    SELECT COALESCE(pg_catalog.max(w.witness_seq), 0) INTO v_max_seq FROM tanpopo.tombstone_witness_entries w;
    IF NEW.witness_seq OPERATOR(pg_catalog.<>) (v_max_seq OPERATOR(pg_catalog.+) 1) THEN
        RAISE EXCEPTION 'witness_sequence_gap_or_fork: expected %, got %', (v_max_seq + 1), NEW.witness_seq
            USING ERRCODE = 'serialization_failure';
    END IF;
    IF NEW.witness_seq OPERATOR(pg_catalog.>=) 2 THEN
        SELECT g.instance_id INTO v_gen_inst FROM tanpopo.tombstone_witness_entries g WHERE g.witness_seq OPERATOR(pg_catalog.=) 1;
        IF NOT FOUND OR NEW.instance_id IS DISTINCT FROM v_gen_inst THEN
            RAISE EXCEPTION 'witness_instance_id_mismatch' USING ERRCODE = 'integrity_constraint_violation';
        END IF;
        SELECT p.entry_jcs_sha256 INTO v_prev_sha FROM tanpopo.tombstone_witness_entries p WHERE p.witness_seq OPERATOR(pg_catalog.=) (NEW.witness_seq OPERATOR(pg_catalog.-) 1);
        IF NOT FOUND OR NEW.prev_entry_sha256 IS DISTINCT FROM v_prev_sha THEN
            RAISE EXCEPTION 'witness_prev_entry_sha256_chain_mismatch' USING ERRCODE = 'integrity_constraint_violation';
        END IF;
        SELECT COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', k.ed25519_key_id)
          INTO v_act_kid
          FROM tanpopo.tombstone_witness_entries k
         WHERE k.tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
         ORDER BY k.witness_seq DESC LIMIT 1;
        IF NEW.tombstone_kind OPERATOR(pg_catalog.<>) 'WITNESS_KEY_EMERGENCY_RECOVERY' AND NEW.ed25519_key_id IS DISTINCT FROM v_act_kid THEN
            RAISE EXCEPTION 'untrusted_or_retired_witness_key_id: %', NEW.ed25519_key_id USING ERRCODE = 'insufficient_privilege';
        END IF;
    END IF;
    IF NEW.tombstone_kind IN ('WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY') THEN
        v_new_kid := COALESCE(NEW.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', '');
        v_new_pub := COALESCE(NEW.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64', '');
        IF v_new_kid OPERATOR(pg_catalog.=) '' OR v_new_pub OPERATOR(pg_catalog.=) '' OR EXISTS (
            SELECT 1 FROM tanpopo.tombstone_witness_entries e
             WHERE e.ed25519_key_id OPERATOR(pg_catalog.=) v_new_kid
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id') OPERATOR(pg_catalog.=) v_new_kid
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'ed25519_pubkey_b64') OPERATOR(pg_catalog.=) v_new_pub
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64') OPERATOR(pg_catalog.=) v_new_pub
        ) THEN
            RAISE EXCEPTION 'witness_rotated_key_id_or_pubkey_reuse_forbidden' USING ERRCODE = 'integrity_constraint_violation';
        END IF;
    END IF;
    IF NEW.tombstone_kind IN ('ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED', 'MASTER_KEK_RETIRED')
       AND EXISTS (
           SELECT 1 FROM tanpopo.tombstone_witness_entries d
            WHERE d.tombstone_kind OPERATOR(pg_catalog.=) NEW.tombstone_kind
              AND d.org_id_digest OPERATOR(pg_catalog.=) NEW.org_id_digest
              AND d.target_ref_digest OPERATOR(pg_catalog.=) NEW.target_ref_digest
              AND d.max_fenced_generation OPERATOR(pg_catalog.=) NEW.max_fenced_generation
       ) THEN
        RAISE EXCEPTION 'duplicate_tombstone_witness_target_replay' USING ERRCODE = 'unique_violation';
    END IF;
    RETURN NEW;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_enforce_witness_chain_insert()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert() FROM PUBLIC;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_witness_immutability()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF TG_OP OPERATOR(pg_catalog.=) 'DELETE' THEN
        RAISE EXCEPTION 'tombstone_witness_immutable_delete_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF NOT (OLD.state OPERATOR(pg_catalog.=) 'PREPARED_PENDING_WITNESS'
            AND NEW.state OPERATOR(pg_catalog.=) 'APPLIED_AND_SYNCED'
            AND NEW.external_witness_uri IS NOT NULL
            AND NEW.external_witness_uri ~ '^(s3|gs|azblob|file|https)://[^[:space:]]+$'
            AND NEW.witness_synced_at_ms IS NOT NULL
            AND NEW.witness_synced_at_ms OPERATOR(pg_catalog.>=) OLD.occurred_at_ms
            AND OLD.witness_seq OPERATOR(pg_catalog.=) NEW.witness_seq
            AND OLD.instance_id OPERATOR(pg_catalog.=) NEW.instance_id
            AND OLD.prev_entry_sha256 OPERATOR(pg_catalog.=) NEW.prev_entry_sha256
            AND OLD.entry_jcs_sha256 OPERATOR(pg_catalog.=) NEW.entry_jcs_sha256
            AND OLD.occurred_at_ms OPERATOR(pg_catalog.=) NEW.occurred_at_ms
            AND OLD.tombstone_kind OPERATOR(pg_catalog.=) NEW.tombstone_kind
            AND OLD.org_id_digest OPERATOR(pg_catalog.=) NEW.org_id_digest
            AND OLD.project_id_digest IS NOT DISTINCT FROM NEW.project_id_digest
            AND OLD.target_ref_digest OPERATOR(pg_catalog.=) NEW.target_ref_digest
            AND OLD.max_fenced_generation OPERATOR(pg_catalog.=) NEW.max_fenced_generation
            AND OLD.payload_jcs_json OPERATOR(pg_catalog.=) NEW.payload_jcs_json
            AND OLD.ed25519_key_id OPERATOR(pg_catalog.=) NEW.ed25519_key_id
            AND OLD.ed25519_sig_b64 OPERATOR(pg_catalog.=) NEW.ed25519_sig_b64
            AND OLD.new_key_pop_sig_b64 IS NOT DISTINCT FROM NEW.new_key_pop_sig_b64) THEN
        RAISE EXCEPTION 'tombstone_witness_immutable_update_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_enforce_witness_immutability() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_enforce_witness_immutability()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_witness_immutability() FROM PUBLIC;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_OP OPERATOR(pg_catalog.=) 'DELETE' THEN
        RAISE EXCEPTION 'legal_hold_matter_worm_delete_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.id IS DISTINCT FROM NEW.id
       OR OLD.org_id IS DISTINCT FROM NEW.org_id
       OR OLD.scope_jcs_sha256 IS DISTINCT FROM NEW.scope_jcs_sha256
       OR OLD.window_from_ms IS DISTINCT FROM NEW.window_from_ms
       OR OLD.window_to_ms IS DISTINCT FROM NEW.window_to_ms
       OR OLD.proposer_principal_id IS DISTINCT FROM NEW.proposer_principal_id
       OR OLD.proposer_ed25519_sig_b64 IS DISTINCT FROM NEW.proposer_ed25519_sig_b64
       OR OLD.created_at_ms IS DISTINCT FROM NEW.created_at_ms THEN
        RAISE EXCEPTION 'legal_hold_matter_immutable_scope_mutation_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
       AND NEW.state OPERATOR(pg_catalog.=) 'PROPOSED_SCOPED' THEN
        RAISE EXCEPTION 'legal_hold_matter_state_downgrade_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
       AND NEW.state OPERATOR(pg_catalog.=) 'EXPIRED_PURGED' THEN
        RAISE EXCEPTION 'legal_hold_matter_unreleased_purge_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF NEW.state OPERATOR(pg_catalog.=) 'RELEASED_RETENTION_RESUMED'
       AND (NEW.release_proposer_id IS NULL
            OR NEW.release_approver_id IS NULL
            OR NEW.release_proposer_id OPERATOR(pg_catalog.=) NEW.release_approver_id
            OR NEW.release_token_jcs_json IS NULL
            OR NEW.released_at_ms IS NULL) THEN
        RAISE EXCEPTION 'legal_hold_dual_custody_release_required' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END; $$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_enforce_legal_hold_worm()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm() FROM PUBLIC;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_OP OPERATOR(pg_catalog.=) 'DELETE' THEN
        RAISE EXCEPTION 'vault_kek_registry_delete_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.kek_key_id IS DISTINCT FROM NEW.kek_key_id
       OR OLD.provider_kind IS DISTINCT FROM NEW.provider_kind
       OR OLD.created_at_ms IS DISTINCT FROM NEW.created_at_ms THEN
        RAISE EXCEPTION 'vault_kek_registry_identity_immutable' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.state IN ('RETIRED_SCRUBBED', 'CRYPTO_SHREDDED')
       AND NEW.state NOT IN ('RETIRED_SCRUBBED', 'CRYPTO_SHREDDED') THEN
        RAISE EXCEPTION 'vault_kek_resurrection_prohibited' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END; $$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_enforce_kek_registry_lifecycle()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle() FROM PUBLIC;

CREATE TRIGGER trg_tombstone_witness_chain_insert
BEFORE INSERT ON tombstone_witness_entries
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert();
CREATE TRIGGER trg_tombstone_witness_immutable
BEFORE UPDATE OR DELETE ON tombstone_witness_entries
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_witness_immutability();
CREATE TRIGGER trg_legal_hold_matters_worm
BEFORE UPDATE OR DELETE ON legal_hold_matters
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm();
CREATE TRIGGER trg_legal_hold_custodians_worm
BEFORE UPDATE OR DELETE ON legal_hold_custodians
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();
CREATE TRIGGER trg_vault_kek_registry_lifecycle
BEFORE UPDATE OR DELETE ON vault_kek_registry
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle();

-- FORCE RLS policies for G2-new tables (target section 6; GLOBAL_OPS tables are ACL-only).

ALTER TABLE subject_privacy_salts ENABLE ROW LEVEL SECURITY;
ALTER TABLE subject_privacy_salts FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON subject_privacy_salts FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON subject_privacy_salts FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE hpke_debug_capsules ENABLE ROW LEVEL SECURITY;
ALTER TABLE hpke_debug_capsules FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON hpke_debug_capsules FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON hpke_debug_capsules FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE data_classification_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE data_classification_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON data_classification_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON data_classification_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE legal_hold_matters ENABLE ROW LEVEL SECURITY;
ALTER TABLE legal_hold_matters FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON legal_hold_matters FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON legal_hold_matters FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE legal_hold_custodians ENABLE ROW LEVEL SECURITY;
ALTER TABLE legal_hold_custodians FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON legal_hold_custodians FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON legal_hold_custodians FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

-- Per-role grants (target section 7) for G2-new tables.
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
REVOKE ALL ON TABLE vault_kek_registry FROM PUBLIC;
GRANT SELECT ON TABLE vault_kek_registry TO tanpopo_dp_app;
GRANT SELECT ON TABLE vault_kek_registry TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE vault_kek_registry TO tanpopo_cp_ops_app;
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
REVOKE ALL ON TABLE subject_privacy_salts FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE subject_privacy_salts TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subject_privacy_salts TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE hpke_debug_capsules FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE hpke_debug_capsules TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE hpke_debug_capsules TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE data_classification_policies FROM PUBLIC;
GRANT SELECT ON TABLE data_classification_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE data_classification_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE legal_hold_matters FROM PUBLIC;
GRANT SELECT ON TABLE legal_hold_matters TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE legal_hold_matters TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE legal_hold_custodians FROM PUBLIC;
GRANT SELECT ON TABLE legal_hold_custodians TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE legal_hold_custodians TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tombstone_witness_entries FROM PUBLIC;
GRANT SELECT ON TABLE tombstone_witness_entries TO tanpopo_cp_ops_app;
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
GRANT SELECT ON TABLE vault_kek_registry TO tanpopo_definer;
GRANT SELECT ON TABLE org_encryption_keys TO tanpopo_definer;
GRANT SELECT ON TABLE project_encryption_keys TO tanpopo_definer;
GRANT SELECT ON TABLE vault_shred_requests TO tanpopo_definer;
GRANT SELECT ON TABLE legal_hold_matters TO tanpopo_definer;
GRANT SELECT ON TABLE legal_hold_custodians TO tanpopo_definer;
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
GRANT SELECT ON TABLE hpke_debug_capsules TO tanpopo_definer;
GRANT SELECT ON TABLE budget_reservations TO tanpopo_definer;
GRANT SELECT ON TABLE approval_requests TO tanpopo_definer;
GRANT SELECT ON TABLE tombstone_witness_entries TO tanpopo_definer;
GRANT INSERT, UPDATE ON TABLE tombstone_witness_entries TO tanpopo_definer;

-- Zero direct runtime writes on the witness chain (CTV-SEC-08), asserted explicitly.
REVOKE ALL ON TABLE tombstone_witness_entries FROM tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app, PUBLIC;
GRANT SELECT ON TABLE tombstone_witness_entries TO tanpopo_cp_ops_app;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE vault_kek_registry OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for vault_kek_registry';
END;
BEGIN EXECUTE 'ALTER TABLE subject_privacy_salts OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for subject_privacy_salts';
END;
BEGIN EXECUTE 'ALTER TABLE hpke_debug_capsules OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for hpke_debug_capsules';
END;
BEGIN EXECUTE 'ALTER TABLE data_classification_policies OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for data_classification_policies';
END;
BEGIN EXECUTE 'ALTER TABLE legal_hold_matters OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for legal_hold_matters';
END;
BEGIN EXECUTE 'ALTER TABLE legal_hold_custodians OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for legal_hold_custodians';
END;
BEGIN EXECUTE 'ALTER TABLE tombstone_witness_entries OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tombstone_witness_entries';
END;
END $tanpopo_owner$;

-- ARCH-011 deferred indexes on Step-3 tables.
CREATE INDEX IF NOT EXISTS idx_capsules_ttl ON hpke_debug_capsules (expires_at_ms) WHERE state = 'SEALED_STORED';
CREATE INDEX IF NOT EXISTS idx_legal_holds_active_window ON legal_hold_matters (org_id, state, window_from_ms, window_to_ms) WHERE state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER');
CREATE INDEX IF NOT EXISTS idx_legal_hold_custodians_lookup ON legal_hold_custodians (org_id, project_id, custodian_pseudonym);
CREATE INDEX IF NOT EXISTS idx_tombstone_witness_pending ON tombstone_witness_entries (state, witness_seq) WHERE state = 'PREPARED_PENDING_WITNESS';
