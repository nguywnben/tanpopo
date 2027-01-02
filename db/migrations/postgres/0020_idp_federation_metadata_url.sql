-- =============================================================================
-- TP-IMP-0060 (DEC-106 migration refinement) — PostgreSQL mirror of SQLite
-- 0038: nullable metadata_url on idp_federations for SAML IdP metadata
-- fetch + certificate fingerprint pinning. Existing FORCE RLS policies
-- cover the new column (row-level, column-agnostic). PG 0016 remains
-- reserved for TP-IMP-0097; 0017/0018 (TP-IMP-0059) and 0019 (TP-IMP-0060
-- scim_groups) precede this expansion.
-- =============================================================================
SET lock_timeout = '2s';

ALTER TABLE idp_federations ADD COLUMN IF NOT EXISTS metadata_url VARCHAR(1024);
