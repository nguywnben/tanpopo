-- =============================================================================
-- TP-IMP-0059 (PostgreSQL 0018) — legacy single-pool role access for slice IAM tables
-- The 0009 G1 tables (admin_sessions, principal_login_directory,
-- mfa_enrollments, admin_api_tokens, enterprises, org_units) carry
-- role-scoped FORCE RLS policies and per-role grants for the three
-- serving-pool roles only. The legacy single-pool handle (tanpopo_app,
-- still prefixed operator/migrator/legacy handles in 0009) therefore has
-- no applicable policy (and, in migrator-owned schemas, no grant) on
-- those tables: DB-backed session minting during bootstrap login fails
-- with SQLSTATE 42501 under the single-pool topology. This migration
-- mirrors the existing hybrid policy expressions and the per-table
-- serving grants to tanpopo_app when that role exists, gated by the
-- same app.* GUCs, so single-pool deployments get identical row
-- visibility semantics to the pool roles. No expression is widened.
-- =============================================================================
SET lock_timeout = '2s';

DO $tanpopo_legacy_app_policies$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_app') THEN
        -- admin_sessions: hybrid tenant/system policies + serving grants.
        EXECUTE 'CREATE POLICY legacy_app_tenant_isolation ON admin_sessions FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true))';
        EXECUTE 'CREATE POLICY legacy_app_ops_system_isolation ON admin_sessions FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on'')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on''))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE ON TABLE admin_sessions TO tanpopo_app';

        -- principal_login_directory: hybrid tenant/system policies + serving grants.
        EXECUTE 'CREATE POLICY legacy_app_tenant_isolation ON principal_login_directory FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true))';
        EXECUTE 'CREATE POLICY legacy_app_ops_system_isolation ON principal_login_directory FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on'')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on''))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE principal_login_directory TO tanpopo_app';

        -- mfa_enrollments: hybrid tenant/system policies + serving grants.
        EXECUTE 'CREATE POLICY legacy_app_tenant_isolation ON mfa_enrollments FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true))';
        EXECUTE 'CREATE POLICY legacy_app_ops_system_isolation ON mfa_enrollments FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on'')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on''))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE ON TABLE mfa_enrollments TO tanpopo_app';

        -- admin_api_tokens: hybrid tenant/system policies + serving grants.
        EXECUTE 'CREATE POLICY legacy_app_tenant_isolation ON admin_api_tokens FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''TENANT'' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true))';
        EXECUTE 'CREATE POLICY legacy_app_ops_system_isolation ON admin_api_tokens FOR ALL TO tanpopo_app USING (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on'')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) ''SYSTEM'' AND org_id IS NULL AND (pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on''))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE ON TABLE admin_api_tokens TO tanpopo_app';

        -- enterprises: tenant read + ops manage policies + serving grants.
        EXECUTE 'CREATE POLICY legacy_app_tenant_read ON enterprises FOR SELECT TO tanpopo_app USING (id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_enterprise_id'', true))';
        EXECUTE 'CREATE POLICY legacy_app_ops_manage ON enterprises FOR ALL TO tanpopo_app USING ((pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on'')) WITH CHECK ((pg_catalog.current_setting(''app.system_principal_tx'', true) OPERATOR(pg_catalog.=) ''on''))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE ON TABLE enterprises TO tanpopo_app';

        -- org_units: tenant isolation policy + serving grants.
        EXECUTE 'CREATE POLICY legacy_app_tenant_isolation ON org_units FOR ALL TO tanpopo_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting(''app.current_org_id'', true))';
        EXECUTE 'GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE org_units TO tanpopo_app';
    END IF;
END $tanpopo_legacy_app_policies$;
