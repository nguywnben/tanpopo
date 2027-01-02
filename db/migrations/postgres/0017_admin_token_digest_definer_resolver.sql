-- =============================================================================
-- TP-IMP-0059 (PostgreSQL 0017; numbered above the TP-IMP-0097 contraction reservation) — admin token digest definer resolver
-- Plane-isolated pre-auth locator for scoped admin API tokens
-- (pat_tp_*/sak_tp_*), mirroring tanpopo_resolve_admin_session (0008):
-- O(1) digest -> (token_id, scope_kind, org_id, principal_id) resolution
-- without a per-organization RLS scan on the bearer-auth hot path.
-- The locator is a pure identity map (no state/expiry filtering):
-- revocation, expiry, CIDR, and owner-status fences remain in the
-- application loader/verifier so error semantics are unchanged.
-- =============================================================================
SET lock_timeout = '2s';

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_resolve_admin_token(p_token_sha256 BYTEA)
RETURNS TABLE(token_id VARCHAR(40), scope_kind VARCHAR(16), org_id VARCHAR(40), principal_id VARCHAR(40))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_preauth_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_cp_ops_app' THEN
        RETURN QUERY
        SELECT t.id, t.scope_kind, t.org_id, t.principal_id
          FROM tanpopo.admin_api_tokens t
         WHERE t.token_sha256 OPERATOR(pg_catalog.=) p_token_sha256
           AND t.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
         LIMIT 1;
        RETURN;
    END IF;
    RETURN QUERY
    SELECT t.id, t.scope_kind, t.org_id, t.principal_id
      FROM tanpopo.admin_api_tokens t
     WHERE t.token_sha256 OPERATOR(pg_catalog.=) p_token_sha256
       AND t.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
     LIMIT 1;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_resolve_admin_token(BYTEA) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_resolve_admin_token(BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_resolve_admin_token(BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_resolve_admin_token(BYTEA) TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;
