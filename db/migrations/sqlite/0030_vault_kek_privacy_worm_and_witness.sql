-- tanpopo:no-tx
-- tanpopo:backfill witness-digests
-- =============================================================================
-- TP-IMP-0050 Step 3 (SQLite 0030) — vault_kek_privacy_worm_and_witness
-- organizations/projects rebuilt with witness digest columns + expansion
-- columns (foreign_keys=OFF rebuild pattern, hence -- tanpopo:no-tx).
-- SQLite has no SHA-256 builtin, so legacy rows are backfilled by the Go
-- runner hook named by the -- tanpopo:backfill marker above (registered by
-- sqlite.Open; computes port.WitnessOrgDigest/WitnessProjectDigest, then
-- recreates immutability triggers and UNIQUE digest indexes). Until the hook
-- runs the digest CHECK admits the '' placeholder for migration-in-flight
-- rows only; tenancy insert callers always write final digests.
-- G2 tables + witness-chain/legal-hold/KEK WORM triggers are extracted from
-- the STRICT target contract (Mode A: curve verification in the Go host,
-- canonical Base64 CHECKs in-database). DEFERRED to TP-IMP-0052:
-- trg_org_dek_kek_active (see PG 0010 header rationale).
-- =============================================================================
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;

ALTER TABLE organizations RENAME TO _organizations_legacy_0030;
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
    witness_org_digest                   TEXT NOT NULL DEFAULT '' CHECK (witness_org_digest = '' OR (length(witness_org_digest) = 76 AND substr(witness_org_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(witness_org_digest, 13), '0123456789abcdef') = '')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (slug),
    FOREIGN KEY (enterprise_id) REFERENCES enterprises(id) ON DELETE SET NULL
) STRICT;
INSERT INTO organizations (id, enterprise_id, slug, display_name, status, default_data_region, min_plugin_trust, require_four_eyes_approval, billing_timezone, deletion_protection, compliance_profile, retention_config_json, license_policy_json, witness_org_digest, version, created_at_ms, updated_at_ms)
SELECT id, NULL, slug, display_name, status, default_data_region, min_plugin_trust, require_four_eyes_approval,
    'UTC', 0, 'STANDARD', '{}', '{}', '', version, created_at_ms, updated_at_ms
FROM _organizations_legacy_0030;
DROP TABLE _organizations_legacy_0030;

ALTER TABLE projects RENAME TO _projects_legacy_0030;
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
    witness_project_digest               TEXT NOT NULL DEFAULT '' CHECK (witness_project_digest = '' OR (length(witness_project_digest) = 76 AND substr(witness_project_digest, 1, 12) = 'hmac-sha256:' AND trim(substr(witness_project_digest, 13), '0123456789abcdef') = '')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, org_unit_id) REFERENCES org_units(org_id, id) ON DELETE SET NULL
) STRICT;
INSERT INTO projects (id, org_id, org_unit_id, slug, display_name, status, enforced_region, allow_stateful_threads, default_thread_ttl_ms, witness_project_digest, version, created_at_ms, updated_at_ms)
SELECT id, org_id, NULL, slug, display_name, status, enforced_region, 0, 86400000, '',
    version, created_at_ms, updated_at_ms
FROM _projects_legacy_0030;
DROP TABLE _projects_legacy_0030;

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

CREATE INDEX IF NOT EXISTS idx_capsules_ttl ON hpke_debug_capsules (expires_at_ms) WHERE state = 'SEALED_STORED';
CREATE INDEX IF NOT EXISTS idx_legal_holds_active_window ON legal_hold_matters (org_id, state, window_from_ms, window_to_ms) WHERE state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER');
CREATE INDEX IF NOT EXISTS idx_legal_hold_custodians_lookup ON legal_hold_custodians (org_id, project_id, custodian_pseudonym);
CREATE INDEX IF NOT EXISTS idx_tombstone_witness_pending ON tombstone_witness_entries (state, witness_seq) WHERE state = 'PREPARED_PENDING_WITNESS';

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
