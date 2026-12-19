-- =============================================================================
-- TP-IMP-0060 (DEC-106 migration refinement) — SCIM 2.0 group directory rows.
-- Mirror of SQLite 0037: the frozen 129-table canonical schema has no SCIM
-- group resource table, and FEAT-062 groups are first-class RFC 7643
-- resources synced by IdPs. Expand-only addition under the tenant FORCE RLS
-- model (cp_tenant_app isolation + migrator maintenance + legacy
-- single-pool mirror when tanpopo_app exists, per 0018 precedent).
-- PG 0016 remains reserved for the TP-IMP-0097 contraction.
-- =============================================================================
SET lock_timeout = '2s';

CREATE TABLE IF NOT EXISTS scim_groups (
    id              VARCHAR(40) NOT NULL,
    org_id          VARCHAR(40) NOT NULL,
    external_id     VARCHAR(128),
    display_name    VARCHAR(128) NOT NULL,
    members_json    TEXT NOT NULL DEFAULT '[]',
    version         BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms   BIGINT NOT NULL,
    updated_at_ms   BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, display_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_scim_groups_org_external
    ON scim_groups (org_id, external_id);

ALTER TABLE scim_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE scim_groups FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON scim_groups FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON scim_groups FOR ALL TO tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

REVOKE ALL ON TABLE scim_groups FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE scim_groups TO tanpopo_cp_tenant_app;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE scim_groups OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for scim_groups';
END;
END $tanpopo_owner$;

DO $tanpopo_legacy_app_scim_groups$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_app') THEN
        EXECUTE 'CREATE POLICY legacy_app_tenant_isolation ON scim_groups FOR ALL TO tanpopo_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE scim_groups TO tanpopo_app';
    END IF;
END $tanpopo_legacy_app_scim_groups$;
