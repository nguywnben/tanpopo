-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0050 Step 1 (PostgreSQL 0008) — schema_roles_definer_and_hot_indexes
-- SCHEMA public -> SCHEMA tanpopo idempotent upgrade, 5-role least-privilege
-- topology (ADR-CAND-12), authoritative db clock + bounded PL/pgSQL RFC 8032
-- Ed25519 verifier, 16 hardened tanpopo_definer functions, ARCH-011 hot
-- indexes (CONCURRENTLY, hence -- tanpopo:no-tx). Function bodies are
-- idx_outbox_org_pending deferred to TP-IMP-0051 (needs outbox.state +
-- next_attempt_at_ms from Step 7 expansion). Bodies extracted verbatim
-- from the live-verified TEEP-04 target contract
-- (docs/teep/04-specifications/contracts/sql/postgres16_rls_v1_target.sql
-- sections 1, 2A/2B, 5 (hot pack), 8); owner transfers are privilege-guarded
-- so the migration remains runnable by the DB owner in legacy isolated-test
-- contexts while the superuser bootstrap (internal/iam/bootstrap) performs
-- the authoritative role/schema provisioning in production-shaped flows.
-- =============================================================================
SET lock_timeout = '2s';

DO $tanpopo_roles$
BEGIN
    BEGIN
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_migrator') THEN
            CREATE ROLE tanpopo_migrator LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_definer') THEN
            CREATE ROLE tanpopo_definer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_dp_app') THEN
            CREATE ROLE tanpopo_dp_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_cp_tenant_app') THEN
            CREATE ROLE tanpopo_cp_tenant_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_cp_ops_app') THEN
            CREATE ROLE tanpopo_cp_ops_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
        END IF;
    EXCEPTION WHEN insufficient_privilege THEN
        RAISE NOTICE 'tanpopo: role creation deferred to superuser bootstrap (runner lacks CREATEROLE)';
    END;
    BEGIN
        ALTER ROLE tanpopo_dp_app SET lock_timeout = '2000ms';
        ALTER ROLE tanpopo_dp_app SET idle_in_transaction_session_timeout = '15000ms';
        ALTER ROLE tanpopo_dp_app SET statement_timeout = '30000ms';
        ALTER ROLE tanpopo_cp_tenant_app SET lock_timeout = '2000ms';
        ALTER ROLE tanpopo_cp_tenant_app SET idle_in_transaction_session_timeout = '15000ms';
        ALTER ROLE tanpopo_cp_tenant_app SET statement_timeout = '30000ms';
        ALTER ROLE tanpopo_cp_ops_app SET lock_timeout = '2000ms';
        ALTER ROLE tanpopo_cp_ops_app SET idle_in_transaction_session_timeout = '15000ms';
        ALTER ROLE tanpopo_cp_ops_app SET statement_timeout = '30000ms';
    EXCEPTION WHEN insufficient_privilege THEN
        RAISE NOTICE 'tanpopo: role timeout settings deferred to superuser bootstrap';
    END;
END $tanpopo_roles$;

DO $tanpopo_revoke_temp$
BEGIN
    EXECUTE pg_catalog.format('REVOKE TEMP ON DATABASE %I FROM PUBLIC', pg_catalog.current_database());
END $tanpopo_revoke_temp$;

DO $tanpopo_schema$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = 'tanpopo') THEN
        BEGIN
            EXECUTE 'CREATE SCHEMA tanpopo AUTHORIZATION tanpopo_migrator';
        EXCEPTION WHEN insufficient_privilege THEN
            EXECUTE 'CREATE SCHEMA tanpopo';
            RAISE NOTICE 'tanpopo: schema tanpopo created owner=runner; superuser bootstrap must transfer ownership to tanpopo_migrator';
        END;
    END IF;
END $tanpopo_schema$;

DO $tanpopo_schema_grants$
BEGIN
    BEGIN
        REVOKE ALL ON SCHEMA tanpopo FROM PUBLIC;
        GRANT USAGE ON SCHEMA tanpopo TO tanpopo_migrator, tanpopo_definer, tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;
    EXCEPTION WHEN insufficient_privilege THEN
        RAISE NOTICE 'tanpopo: schema grants deferred to superuser bootstrap (runner is not schema owner)';
    END;
END $tanpopo_schema_grants$;

-- Idempotent RC9 upgrade: move non-extension objects from SCHEMA public into
-- SCHEMA tanpopo. In isolated test schemas (search_path=<test schema>) public
-- holds no application objects, so this loop is naturally a no-op there.
DO $tanpopo_move$
DECLARE rec record;
BEGIN
    FOR rec IN
        SELECT c.relname AS name FROM pg_catalog.pg_class c
        JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
          AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
    LOOP
        EXECUTE pg_catalog.format('ALTER TABLE public.%I SET SCHEMA tanpopo', rec.name);
    END LOOP;
    FOR rec IN
        SELECT c.relname AS name FROM pg_catalog.pg_class c
        JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind = 'S'
          AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
    LOOP
        EXECUTE pg_catalog.format('ALTER SEQUENCE public.%I SET SCHEMA tanpopo', rec.name);
    END LOOP;
    FOR rec IN
        SELECT c.relname AS name, c.relkind AS kind FROM pg_catalog.pg_class c
        JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind IN ('v', 'm')
          AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
    LOOP
        IF rec.kind = 'v' THEN
            EXECUTE pg_catalog.format('ALTER VIEW public.%I SET SCHEMA tanpopo', rec.name);
        ELSE
            EXECUTE pg_catalog.format('ALTER MATERIALIZED VIEW public.%I SET SCHEMA tanpopo', rec.name);
        END IF;
    END LOOP;
    FOR rec IN
        SELECT p.proname AS name, pg_catalog.pg_get_function_identity_arguments(p.oid) AS args
        FROM pg_catalog.pg_proc p
        JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
        WHERE n.nspname = 'public'
          AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')
    LOOP
        EXECUTE pg_catalog.format('ALTER FUNCTION public.%I(%s) SET SCHEMA tanpopo', rec.name, rec.args);
    END LOOP;
END $tanpopo_move$;

DO $tanpopo_public$
BEGIN
    REVOKE CREATE ON SCHEMA public FROM PUBLIC;
EXCEPTION WHEN insufficient_privilege THEN
    RAISE NOTICE 'tanpopo: REVOKE CREATE ON SCHEMA public deferred to superuser bootstrap';
END $tanpopo_public$;

SET search_path = tanpopo, pg_catalog;


-- -----------------------------------------------------------------------------
-- 2A. Authoritative RDBMS Wall-Clock Millisecond Helper (AUDIT-P5-01)
--     Evaluates pg_catalog.clock_timestamp() directly inside the PostgreSQL kernel
--     with ZERO session GUC clock overrides and ZERO runtime-role EXECUTE grants.
-- -----------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION tanpopo.db_unix_now_ms()
RETURNS BIGINT
LANGUAGE sql
VOLATILE
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
AS $$
    SELECT pg_catalog.trunc(pg_catalog.extract('epoch', pg_catalog.clock_timestamp()) OPERATOR(pg_catalog.*) 1000::numeric)::bigint;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.db_unix_now_ms() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.db_unix_now_ms()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.db_unix_now_ms() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.db_unix_now_ms() TO tanpopo_migrator, tanpopo_definer;

-- -----------------------------------------------------------------------------
-- 2B. Pure Standard PL/pgSQL RFC 8032 §5.1.7 Ed25519 Cryptographic Verifier
--     (Zero C Extensions; Enforces Hard Domain/Step Bounds, Canonical S < L,
--      y < p, & [8]A != O Torsion Rejection; Restricted Strictly to tanpopo_definer
--      with ZERO Runtime-Role EXECUTE Grants; GPT6-LUNA-T04-01, AUDIT-P5-02)
-- -----------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION tanpopo.ed25519_modp_pow(p_base NUMERIC, p_exp NUMERIC, p_mod NUMERIC)
RETURNS NUMERIC
LANGUAGE plpgsql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    c_p     CONSTANT NUMERIC := 57896044618658097711785492504343953926634992332820282019728792003956564819949;
    v_res   NUMERIC := 1;
    v_b     NUMERIC;
    v_e     NUMERIC := p_exp;
    v_steps INT := 0;
BEGIN
    IF p_mod OPERATOR(pg_catalog.<>) c_p
       OR p_base OPERATOR(pg_catalog.<) 0 OR p_base OPERATOR(pg_catalog.>=) c_p
       OR p_exp OPERATOR(pg_catalog.<) 0 OR p_exp OPERATOR(pg_catalog.>=) c_p
       OR pg_catalog.scale(p_base) OPERATOR(pg_catalog.<>) 0
       OR pg_catalog.scale(p_exp) OPERATOR(pg_catalog.<>) 0 THEN
        RAISE EXCEPTION 'ed25519_modp_pow_domain_bound_exceeded' USING ERRCODE = 'numeric_value_out_of_range';
    END IF;
    v_b := p_base;
    WHILE v_e OPERATOR(pg_catalog.>) 0 LOOP
        v_steps := v_steps OPERATOR(pg_catalog.+) 1;
        IF v_steps OPERATOR(pg_catalog.>) 256 THEN
            RAISE EXCEPTION 'ed25519_modp_pow_step_budget_exceeded' USING ERRCODE = 'program_limit_exceeded';
        END IF;
        IF (v_e OPERATOR(pg_catalog.%) 2) OPERATOR(pg_catalog.=) 1 THEN
            v_res := (v_res OPERATOR(pg_catalog.*) v_b) OPERATOR(pg_catalog.%) c_p;
        END IF;
        v_e := pg_catalog.div(v_e, 2);
        IF v_e OPERATOR(pg_catalog.>) 0 THEN
            v_b := (v_b OPERATOR(pg_catalog.*) v_b) OPERATOR(pg_catalog.%) c_p;
        END IF;
    END LOOP;
    RETURN v_res;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.ed25519_modp_pow(NUMERIC, NUMERIC, NUMERIC) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.ed25519_modp_pow(NUMERIC, NUMERIC, NUMERIC)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.ed25519_modp_pow(NUMERIC, NUMERIC, NUMERIC) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.ed25519_modp_pow(NUMERIC, NUMERIC, NUMERIC) TO tanpopo_migrator, tanpopo_definer;

CREATE OR REPLACE FUNCTION tanpopo.ed25519_decompress_point(
    p_enc BYTEA,
    OUT r_ok BOOLEAN, OUT r_x NUMERIC, OUT r_y NUMERIC, OUT r_z NUMERIC, OUT r_t NUMERIC
)
LANGUAGE plpgsql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    c_p       CONSTANT NUMERIC := 57896044618658097711785492504343953926634992332820282019728792003956564819949;
    c_d       CONSTANT NUMERIC := 37095705934669439343138083508754565189542113879843219016388785533085940283555;
    c_sqrt_m1 CONSTANT NUMERIC := 19681161376707505956807079304988542015446066515923890162744021073123829784752;
    c_p58     CONSTANT NUMERIC := 7237005577332262213973186563042994240829374041602535252466099000494570602493;
    v_y       NUMERIC := 0;
    v_mul     NUMERIC := 1;
    v_b       INT;
    v_x_sign  INT;
    v_y2      NUMERIC;
    v_u       NUMERIC;
    v_v       NUMERIC;
    v_v3      NUMERIC;
    v_uv7     NUMERIC;
    v_x       NUMERIC;
    v_vxx     NUMERIC;
BEGIN
    r_ok := FALSE; r_x := 0; r_y := 1; r_z := 1; r_t := 0;
    IF pg_catalog.octet_length(p_enc) OPERATOR(pg_catalog.<>) 32 THEN
        RETURN;
    END IF;
    FOR i IN 0..31 LOOP
        v_b := pg_catalog.get_byte(p_enc, i);
        IF i OPERATOR(pg_catalog.=) 31 THEN
            v_x_sign := (v_b OPERATOR(pg_catalog.>>) 7) OPERATOR(pg_catalog.&) 1;
            v_b := v_b OPERATOR(pg_catalog.&) 127;
        END IF;
        v_y := v_y OPERATOR(pg_catalog.+) (v_b::numeric OPERATOR(pg_catalog.*) v_mul);
        v_mul := v_mul OPERATOR(pg_catalog.*) 256;
    END LOOP;
    IF v_y OPERATOR(pg_catalog.>=) c_p THEN
        RETURN;
    END IF;
    v_y2 := (v_y OPERATOR(pg_catalog.*) v_y) OPERATOR(pg_catalog.%) c_p;
    v_u := (v_y2 OPERATOR(pg_catalog.-) 1 OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
    v_v := (((c_d OPERATOR(pg_catalog.*) v_y2) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.+) 1) OPERATOR(pg_catalog.%) c_p;
    v_v3 := (((v_v OPERATOR(pg_catalog.*) v_v) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) v_v) OPERATOR(pg_catalog.%) c_p;
    v_uv7 := (((v_u OPERATOR(pg_catalog.*) v_v3) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) ((v_v3 OPERATOR(pg_catalog.*) v_v) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
    v_x := (((v_u OPERATOR(pg_catalog.*) v_v3) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) tanpopo.ed25519_modp_pow(v_uv7, c_p58, c_p)) OPERATOR(pg_catalog.%) c_p;
    v_vxx := (v_v OPERATOR(pg_catalog.*) ((v_x OPERATOR(pg_catalog.*) v_x) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
    IF v_vxx OPERATOR(pg_catalog.=) v_u THEN
        NULL;
    ELSIF v_vxx OPERATOR(pg_catalog.=) ((c_p OPERATOR(pg_catalog.-) v_u) OPERATOR(pg_catalog.%) c_p) THEN
        v_x := (v_x OPERATOR(pg_catalog.*) c_sqrt_m1) OPERATOR(pg_catalog.%) c_p;
    ELSE
        RETURN;
    END IF;
    IF v_x OPERATOR(pg_catalog.=) 0 AND v_x_sign OPERATOR(pg_catalog.=) 1 THEN
        RETURN;
    END IF;
    IF (v_x OPERATOR(pg_catalog.%) 2) OPERATOR(pg_catalog.<>) v_x_sign THEN
        v_x := c_p OPERATOR(pg_catalog.-) v_x;
    END IF;
    r_ok := TRUE;
    r_x := v_x;
    r_y := v_y;
    r_z := 1;
    r_t := (v_x OPERATOR(pg_catalog.*) v_y) OPERATOR(pg_catalog.%) c_p;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.ed25519_decompress_point(BYTEA) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.ed25519_decompress_point(BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.ed25519_decompress_point(BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.ed25519_decompress_point(BYTEA) TO tanpopo_migrator, tanpopo_definer;

CREATE OR REPLACE FUNCTION tanpopo.ed25519_scalar_mult_inline(
    p_k NUMERIC, p_px NUMERIC, p_py NUMERIC, p_pz NUMERIC, p_pt NUMERIC,
    OUT r_x NUMERIC, OUT r_y NUMERIC, OUT r_z NUMERIC, OUT r_t NUMERIC
)
LANGUAGE plpgsql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    c_p     CONSTANT NUMERIC := 57896044618658097711785492504343953926634992332820282019728792003956564819949;
    c_l     CONSTANT NUMERIC := 7237005577332262213973186563042994240857116359379907606001950938285454250989;
    c_2d    CONSTANT NUMERIC := 16295367250680780974490674513165176452449235426866156013048779062215315747161;
    v_qx    NUMERIC := p_px;
    v_qy    NUMERIC := p_py;
    v_qz    NUMERIC := p_pz;
    v_qt    NUMERIC := p_pt;
    v_k     NUMERIC := p_k;
    v_steps INT := 0;
    v_a NUMERIC; v_b NUMERIC; v_c NUMERIC; v_d NUMERIC;
    v_e NUMERIC; v_f NUMERIC; v_g NUMERIC; v_h NUMERIC; v_s NUMERIC;
BEGIN
    IF p_k OPERATOR(pg_catalog.<) 0 OR p_k OPERATOR(pg_catalog.>=) c_l
       OR pg_catalog.scale(p_k) OPERATOR(pg_catalog.<>) 0
       OR p_px OPERATOR(pg_catalog.<) 0 OR p_px OPERATOR(pg_catalog.>=) c_p
       OR p_py OPERATOR(pg_catalog.<) 0 OR p_py OPERATOR(pg_catalog.>=) c_p
       OR p_pz OPERATOR(pg_catalog.<) 0 OR p_pz OPERATOR(pg_catalog.>=) c_p
       OR p_pt OPERATOR(pg_catalog.<) 0 OR p_pt OPERATOR(pg_catalog.>=) c_p THEN
        RAISE EXCEPTION 'ed25519_scalar_mult_domain_bound_exceeded' USING ERRCODE = 'numeric_value_out_of_range';
    END IF;
    r_x := 0; r_y := 1; r_z := 1; r_t := 0;
    WHILE v_k OPERATOR(pg_catalog.>) 0 LOOP
        v_steps := v_steps OPERATOR(pg_catalog.+) 1;
        IF v_steps OPERATOR(pg_catalog.>) 253 THEN
            RAISE EXCEPTION 'ed25519_scalar_mult_step_budget_exceeded' USING ERRCODE = 'program_limit_exceeded';
        END IF;
        IF (v_k OPERATOR(pg_catalog.%) 2) OPERATOR(pg_catalog.=) 1 THEN
            v_a := (((r_y OPERATOR(pg_catalog.-) r_x OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) ((v_qy OPERATOR(pg_catalog.-) v_qx OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
            v_b := (((r_y OPERATOR(pg_catalog.+) r_x) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) ((v_qy OPERATOR(pg_catalog.+) v_qx) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
            v_c := (((r_t OPERATOR(pg_catalog.*) c_2d) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) v_qt) OPERATOR(pg_catalog.%) c_p;
            v_d := ((2 OPERATOR(pg_catalog.*) r_z) OPERATOR(pg_catalog.*) v_qz) OPERATOR(pg_catalog.%) c_p;
            v_e := (v_b OPERATOR(pg_catalog.-) v_a OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
            v_f := (v_d OPERATOR(pg_catalog.-) v_c OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
            v_g := (v_d OPERATOR(pg_catalog.+) v_c) OPERATOR(pg_catalog.%) c_p;
            v_h := (v_b OPERATOR(pg_catalog.+) v_a) OPERATOR(pg_catalog.%) c_p;
            r_x := (v_e OPERATOR(pg_catalog.*) v_f) OPERATOR(pg_catalog.%) c_p;
            r_y := (v_g OPERATOR(pg_catalog.*) v_h) OPERATOR(pg_catalog.%) c_p;
            r_t := (v_e OPERATOR(pg_catalog.*) v_h) OPERATOR(pg_catalog.%) c_p;
            r_z := (v_f OPERATOR(pg_catalog.*) v_g) OPERATOR(pg_catalog.%) c_p;
        END IF;
        v_k := pg_catalog.div(v_k, 2);
        IF v_k OPERATOR(pg_catalog.>) 0 THEN
            v_a := (v_qx OPERATOR(pg_catalog.*) v_qx) OPERATOR(pg_catalog.%) c_p;
            v_b := (v_qy OPERATOR(pg_catalog.*) v_qy) OPERATOR(pg_catalog.%) c_p;
            v_c := (2 OPERATOR(pg_catalog.*) ((v_qz OPERATOR(pg_catalog.*) v_qz) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
            v_h := (v_a OPERATOR(pg_catalog.+) v_b) OPERATOR(pg_catalog.%) c_p;
            v_s := (v_qx OPERATOR(pg_catalog.+) v_qy) OPERATOR(pg_catalog.%) c_p;
            v_e := (v_h OPERATOR(pg_catalog.-) ((v_s OPERATOR(pg_catalog.*) v_s) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
            v_g := (v_a OPERATOR(pg_catalog.-) v_b OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
            v_f := (v_c OPERATOR(pg_catalog.+) v_g) OPERATOR(pg_catalog.%) c_p;
            v_qx := (v_e OPERATOR(pg_catalog.*) v_f) OPERATOR(pg_catalog.%) c_p;
            v_qy := (v_g OPERATOR(pg_catalog.*) v_h) OPERATOR(pg_catalog.%) c_p;
            v_qt := (v_e OPERATOR(pg_catalog.*) v_h) OPERATOR(pg_catalog.%) c_p;
            v_qz := (v_f OPERATOR(pg_catalog.*) v_g) OPERATOR(pg_catalog.%) c_p;
        END IF;
    END LOOP;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.ed25519_scalar_mult_inline(NUMERIC, NUMERIC, NUMERIC, NUMERIC, NUMERIC) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.ed25519_scalar_mult_inline(NUMERIC, NUMERIC, NUMERIC, NUMERIC, NUMERIC)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.ed25519_scalar_mult_inline(NUMERIC, NUMERIC, NUMERIC, NUMERIC, NUMERIC) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.ed25519_scalar_mult_inline(NUMERIC, NUMERIC, NUMERIC, NUMERIC, NUMERIC) TO tanpopo_migrator, tanpopo_definer;

CREATE OR REPLACE FUNCTION tanpopo.ed25519_pubkey_is_canonical_non_torsion(p_pubkey BYTEA)
RETURNS BOOLEAN
LANGUAGE plpgsql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    c_p   CONSTANT NUMERIC := 57896044618658097711785492504343953926634992332820282019728792003956564819949;
    v_ok  BOOLEAN; v_ax NUMERIC; v_ay NUMERIC; v_az NUMERIC; v_at NUMERIC;
    v_8ax NUMERIC; v_8ay NUMERIC; v_8az NUMERIC; v_8at NUMERIC;
BEGIN
    IF pg_catalog.octet_length(p_pubkey) OPERATOR(pg_catalog.<>) 32 THEN
        RETURN FALSE;
    END IF;
    SELECT d.r_ok, d.r_x, d.r_y, d.r_z, d.r_t
      INTO v_ok, v_ax, v_ay, v_az, v_at
      FROM tanpopo.ed25519_decompress_point(p_pubkey) d;
    IF NOT v_ok THEN
        RETURN FALSE;
    END IF;
    SELECT m.r_x, m.r_y, m.r_z, m.r_t
      INTO v_8ax, v_8ay, v_8az, v_8at
      FROM tanpopo.ed25519_scalar_mult_inline(8, v_ax, v_ay, v_az, v_at) m;
    IF (v_8ax OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.=) 0
       AND ((v_8ay OPERATOR(pg_catalog.-) v_8az OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.=) 0 THEN
        RETURN FALSE;
    END IF;
    RETURN TRUE;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.ed25519_pubkey_is_canonical_non_torsion(BYTEA) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.ed25519_pubkey_is_canonical_non_torsion(BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.ed25519_pubkey_is_canonical_non_torsion(BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.ed25519_pubkey_is_canonical_non_torsion(BYTEA) TO tanpopo_migrator, tanpopo_definer;

CREATE OR REPLACE FUNCTION tanpopo.ed25519_verify_rfc8032(p_pubkey BYTEA, p_msg BYTEA, p_sig BYTEA)
RETURNS BOOLEAN
LANGUAGE plpgsql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    c_p  CONSTANT NUMERIC := 57896044618658097711785492504343953926634992332820282019728792003956564819949;
    c_l  CONSTANT NUMERIC := 7237005577332262213973186563042994240857116359379907606001950938285454250989;
    c_2d CONSTANT NUMERIC := 16295367250680780974490674513165176452449235426866156013048779062215315747161;
    c_bx CONSTANT NUMERIC := 15112221349535400772501151409588531511454012693041857206046113283949847762202;
    c_by CONSTANT NUMERIC := 46316835694926478169428394003475163141307993866256225615783033603165251855960;
    c_bt CONSTANT NUMERIC := 46827403850823179245072216630277197565144205554125654976674165829533817101731;
    v_r_bytes BYTEA;
    v_s_bytes BYTEA;
    v_s       NUMERIC := 0;
    v_mul     NUMERIC := 1;
    v_a_ok    BOOLEAN; v_ax NUMERIC; v_ay NUMERIC; v_az NUMERIC; v_at NUMERIC;
    v_r_ok    BOOLEAN; v_rx NUMERIC; v_ry NUMERIC; v_rz NUMERIC; v_rt NUMERIC;
    v_8ax     NUMERIC; v_8ay NUMERIC; v_8az NUMERIC; v_8at NUMERIC;
    v_hash    BYTEA;
    v_k       NUMERIC := 0;
    v_sbx     NUMERIC; v_sby NUMERIC; v_sbz NUMERIC; v_sbt NUMERIC;
    v_kax     NUMERIC; v_kay NUMERIC; v_kaz NUMERIC; v_kat NUMERIC;
    v_aa NUMERIC; v_bb NUMERIC; v_cc NUMERIC; v_dd NUMERIC;
    v_ee NUMERIC; v_ff NUMERIC; v_gg NUMERIC; v_hh NUMERIC;
    v_rhsx NUMERIC; v_rhsy NUMERIC; v_rhsz NUMERIC;
BEGIN
    IF pg_catalog.octet_length(p_pubkey) OPERATOR(pg_catalog.<>) 32
       OR pg_catalog.octet_length(p_sig) OPERATOR(pg_catalog.<>) 64
       OR pg_catalog.octet_length(p_msg) OPERATOR(pg_catalog.>) 8192 THEN
        RETURN FALSE;
    END IF;
    v_r_bytes := pg_catalog.substr(p_sig, 1, 32);
    v_s_bytes := pg_catalog.substr(p_sig, 33, 32);
    FOR i IN 0..31 LOOP
        v_s := v_s OPERATOR(pg_catalog.+) (pg_catalog.get_byte(v_s_bytes, i)::numeric OPERATOR(pg_catalog.*) v_mul);
        v_mul := v_mul OPERATOR(pg_catalog.*) 256;
    END LOOP;
    IF v_s OPERATOR(pg_catalog.>=) c_l THEN
        RETURN FALSE;
    END IF;
    SELECT d.r_ok, d.r_x, d.r_y, d.r_z, d.r_t
      INTO v_a_ok, v_ax, v_ay, v_az, v_at
      FROM tanpopo.ed25519_decompress_point(p_pubkey) d;
    IF NOT v_a_ok THEN
        RETURN FALSE;
    END IF;
    SELECT m.r_x, m.r_y, m.r_z, m.r_t
      INTO v_8ax, v_8ay, v_8az, v_8at
      FROM tanpopo.ed25519_scalar_mult_inline(8, v_ax, v_ay, v_az, v_at) m;
    IF (v_8ax OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.=) 0 AND ((v_8ay OPERATOR(pg_catalog.-) v_8az OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.=) 0 THEN
        RETURN FALSE;
    END IF;
    SELECT d.r_ok, d.r_x, d.r_y, d.r_z, d.r_t
      INTO v_r_ok, v_rx, v_ry, v_rz, v_rt
      FROM tanpopo.ed25519_decompress_point(v_r_bytes) d;
    IF NOT v_r_ok THEN
        RETURN FALSE;
    END IF;
    v_hash := pg_catalog.sha512(v_r_bytes OPERATOR(pg_catalog.||) p_pubkey OPERATOR(pg_catalog.||) p_msg);
    v_mul := 1;
    FOR i IN 0..63 LOOP
        v_k := (v_k OPERATOR(pg_catalog.+) ((pg_catalog.get_byte(v_hash, i)::numeric OPERATOR(pg_catalog.*) v_mul) OPERATOR(pg_catalog.%) c_l)) OPERATOR(pg_catalog.%) c_l;
        v_mul := (v_mul OPERATOR(pg_catalog.*) 256) OPERATOR(pg_catalog.%) c_l;
    END LOOP;
    SELECT m.r_x, m.r_y, m.r_z, m.r_t
      INTO v_sbx, v_sby, v_sbz, v_sbt
      FROM tanpopo.ed25519_scalar_mult_inline(v_s, c_bx, c_by, 1, c_bt) m;
    SELECT m.r_x, m.r_y, m.r_z, m.r_t
      INTO v_kax, v_kay, v_kaz, v_kat
      FROM tanpopo.ed25519_scalar_mult_inline(v_k, v_ax, v_ay, v_az, v_at) m;
    v_aa := (((v_ry OPERATOR(pg_catalog.-) v_rx OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) ((v_kay OPERATOR(pg_catalog.-) v_kax OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
    v_bb := (((v_ry OPERATOR(pg_catalog.+) v_rx) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) ((v_kay OPERATOR(pg_catalog.+) v_kax) OPERATOR(pg_catalog.%) c_p)) OPERATOR(pg_catalog.%) c_p;
    v_cc := (((v_rt OPERATOR(pg_catalog.*) c_2d) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.*) v_kat) OPERATOR(pg_catalog.%) c_p;
    v_dd := ((2 OPERATOR(pg_catalog.*) v_rz) OPERATOR(pg_catalog.*) v_kaz) OPERATOR(pg_catalog.%) c_p;
    v_ee := (v_bb OPERATOR(pg_catalog.-) v_aa OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
    v_ff := (v_dd OPERATOR(pg_catalog.-) v_cc OPERATOR(pg_catalog.+) c_p) OPERATOR(pg_catalog.%) c_p;
    v_gg := (v_dd OPERATOR(pg_catalog.+) v_cc) OPERATOR(pg_catalog.%) c_p;
    v_hh := (v_bb OPERATOR(pg_catalog.+) v_aa) OPERATOR(pg_catalog.%) c_p;
    v_rhsx := (v_ee OPERATOR(pg_catalog.*) v_ff) OPERATOR(pg_catalog.%) c_p;
    v_rhsy := (v_gg OPERATOR(pg_catalog.*) v_hh) OPERATOR(pg_catalog.%) c_p;
    v_rhsz := (v_ff OPERATOR(pg_catalog.*) v_gg) OPERATOR(pg_catalog.%) c_p;
    RETURN (((v_sbx OPERATOR(pg_catalog.*) v_rhsz) OPERATOR(pg_catalog.-) (v_rhsx OPERATOR(pg_catalog.*) v_sbz)) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.=) 0
       AND (((v_sby OPERATOR(pg_catalog.*) v_rhsz) OPERATOR(pg_catalog.-) (v_rhsy OPERATOR(pg_catalog.*) v_sbz)) OPERATOR(pg_catalog.%) c_p) OPERATOR(pg_catalog.=) 0;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA) TO tanpopo_migrator, tanpopo_definer;


-- Canonical immutable-mutation trigger function in SCHEMA tanpopo (RC9
-- created it in the migration schema; G2 table triggers reference it
-- tanpopo-qualified in every context).
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    RAISE EXCEPTION '%_immutable: UPDATE and DELETE are prohibited on append-only table %', TG_TABLE_NAME, TG_TABLE_NAME
        USING ERRCODE = 'integrity_constraint_violation';
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_prevent_immutable_mutation() OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_prevent_immutable_mutation()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_prevent_immutable_mutation() FROM PUBLIC;

-- 16 hardened SECURITY DEFINER functions (target section 8, verbatim bodies).
-- check_function_bodies=off: Definer 4 is LANGUAGE sql over tanpopo.* tables;
-- in legacy isolated-test schemas those tables live in per-test schemas, so
-- creation-time validation would false-fail; bodies are nonetheless the
-- live-verified target text and validate naturally in SCHEMA tanpopo.
SET check_function_bodies = off;
-- -----------------------------------------------------------------------------
-- 8. Hardened 16-Function SECURITY DEFINER Allowlist Owned by tanpopo_definer
--    Invariants (ADR-CAND-12 §4.2, AUDIT-P5-01..03, GPT6-LUNA-T04-01 & 04):
--      * Owned by NOLOGIN BYPASSRLS tanpopo_definer (0 members in pg_auth_members)
--      * SET search_path = pg_catalog, pg_temp + kernel-enforced lock_timeout (2s)
--        & statement_timeout (5s) in proconfig (cannot be disabled by caller session)
--      * PARALLEL RESTRICTED + 0 dynamic EXECUTE SQL
--      * 100% schema-qualified tables, OPERATOR(pg_catalog.=) & explicit COLLATE "C"
--      * Authoritative RDBMS clock tanpopo.db_unix_now_ms() (0 caller clock trust, 0 GUC override)
--      * Byte-exact UTF-8 RFC 8785 JCS TEXT verification + RFC 4648 §3.5 Base64 bijection
--      * REVOKE ALL FROM PUBLIC + granular per-role GRANT EXECUTE
-- -----------------------------------------------------------------------------

-- [Definer 1/16] Cross-tenant Master KEK & Backup Manifest Dependent Counter (FND-001)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_count_kek_dependents(p_kek_id VARCHAR)
RETURNS BIGINT
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_org_cnt    BIGINT := 0;
    v_backup_cnt BIGINT := 0;
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_operator_counter'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    SELECT pg_catalog.count(*)
      INTO v_org_cnt
      FROM tanpopo.org_encryption_keys o
     WHERE o.kek_key_id OPERATOR(pg_catalog.=) p_kek_id;

    SELECT pg_catalog.count(*)
      INTO v_backup_cnt
      FROM tanpopo.backup_verification_runs b
     WHERE b.verdict OPERATOR(pg_catalog.=) 'PASSED'
       AND pg_catalog.jsonb_exists(b.referenced_kek_ids_jcs, p_kek_id::text);

    RETURN v_org_cnt + v_backup_cnt;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_count_kek_dependents(VARCHAR) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_count_kek_dependents(VARCHAR)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_count_kek_dependents(VARCHAR) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_count_kek_dependents(VARCHAR) TO tanpopo_cp_ops_app;

-- [Definer 2/16] Plane-Scoped Blind HMAC Email Login Candidate Locator (O(1) at 10,000 Orgs; 0 Verifiers Returned)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_lookup_login_candidates(p_email_hmac BYTEA)
RETURNS TABLE(principal_id VARCHAR(40), scope_kind VARCHAR(16), org_id VARCHAR(40))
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
        SELECT d.principal_id, d.scope_kind, d.org_id
          FROM tanpopo.principal_login_directory d
          JOIN tanpopo.principals pr ON pr.id OPERATOR(pg_catalog.=) d.principal_id
         WHERE d.email_hmac OPERATOR(pg_catalog.=) p_email_hmac
           AND d.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
           AND pr.status OPERATOR(pg_catalog.=) 'ACTIVE'
         ORDER BY d.created_at_ms ASC, d.principal_id COLLATE "C" ASC
         LIMIT 16;
        RETURN;
    END IF;
    RETURN QUERY
    SELECT d.principal_id, d.scope_kind, d.org_id
      FROM tanpopo.principal_login_directory d
      JOIN tanpopo.principals pr ON pr.id OPERATOR(pg_catalog.=) d.principal_id
      JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) d.org_id
     WHERE d.email_hmac OPERATOR(pg_catalog.=) p_email_hmac
       AND d.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
       AND pr.status OPERATOR(pg_catalog.=) 'ACTIVE'
       AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
     ORDER BY d.created_at_ms ASC, d.principal_id COLLATE "C" ASC
     LIMIT 32;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_lookup_login_candidates(BYTEA) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_lookup_login_candidates(BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_lookup_login_candidates(BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_lookup_login_candidates(BYTEA) TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 3/16] O(1) Plane-Isolated Active & Unexpired Token / Enrollment Digest -> Org Locator (AUDIT-P5-01; 0 Secret Hashes Returned)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_lookup_enrollment_org(p_token_hash BYTEA)
RETURNS TABLE(org_id VARCHAR(40), credential_kind VARCHAR(32))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_db_now_ms BIGINT := tanpopo.db_unix_now_ms();
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_preauth_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_dp_app' THEN
        RETURN QUERY
        SELECT v.org_id, 'VIRTUAL_KEY'::varchar(32)
          FROM tanpopo.virtual_keys v
          JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) v.org_id
         WHERE (
                (v.active_key_hash OPERATOR(pg_catalog.=) p_token_hash
                 AND v.state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID'))
                OR
                (v.previous_key_hash OPERATOR(pg_catalog.=) p_token_hash
                 AND v.state IN ('ROTATING_GRACE', 'ROTATING_DUAL_VALID')
                 AND v.grace_expires_at_ms IS NOT NULL
                 AND v.grace_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms)
               )
           AND v.revoked_at_ms IS NULL
           AND (v.expires_at_ms IS NULL OR v.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms)
           AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
         LIMIT 1;
        RETURN;
    END IF;
    IF SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_cp_ops_app' THEN
        RETURN QUERY
        SELECT a.org_id, a.token_kind::varchar(32)
          FROM tanpopo.admin_api_tokens a
         WHERE a.token_sha256 OPERATOR(pg_catalog.=) p_token_hash
           AND a.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
           AND a.state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE')
           AND a.revoked_at_ms IS NULL
           AND a.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
         LIMIT 1;
        RETURN;
    END IF;
    RETURN QUERY
    (SELECT m.org_id, 'MEMBER_ENROLLMENT'::varchar(32)
       FROM tanpopo.member_enrollment_tokens m
       JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) m.org_id
      WHERE m.token_sha256 OPERATOR(pg_catalog.=) p_token_hash
        AND m.used_at_ms IS NULL
        AND m.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
        AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
      LIMIT 1)
    UNION ALL
    (SELECT a.org_id, a.token_kind::varchar(32)
       FROM tanpopo.admin_api_tokens a
       JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) a.org_id
      WHERE a.token_sha256 OPERATOR(pg_catalog.=) p_token_hash
        AND a.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
        AND a.state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE')
        AND a.revoked_at_ms IS NULL
        AND a.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
        AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
      LIMIT 1)
    UNION ALL
    (SELECT s.org_id, 'SCIM_TOKEN'::varchar(32)
       FROM tanpopo.scim_tokens s
       JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) s.org_id
      WHERE s.token_sha256 OPERATOR(pg_catalog.=) p_token_hash
        AND s.state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE')
        AND s.revoked_at_ms IS NULL
        AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
        AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
      LIMIT 1);
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_lookup_enrollment_org(BYTEA) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_lookup_enrollment_org(BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_lookup_enrollment_org(BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_lookup_enrollment_org(BYTEA) TO tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 4/16] Active Global Kill-Switch Fence Reader (BRULE-051 / FND-008)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_list_active_global_killswitches()
RETURNS TABLE(id VARCHAR(40), level VARCHAR(32), target_id VARCHAR(64), abort_active_streams BOOLEAN, triggered_at_ms BIGINT)
LANGUAGE sql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
    SELECT k.id, k.level, k.target_id, k.abort_active_streams, k.triggered_at_ms
      FROM tanpopo.emergency_kill_switches k
     WHERE k.org_id IS NULL
       AND k.active IS TRUE
     ORDER BY k.triggered_at_ms DESC, k.id COLLATE "C" ASC;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_list_active_global_killswitches() OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_list_active_global_killswitches()';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_list_active_global_killswitches() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_list_active_global_killswitches() TO tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 5/16] Cross-Org Extension Package/Installation Reference Counter
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_count_extension_dependents(p_package_id VARCHAR, p_installation_id VARCHAR)
RETURNS BIGINT
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_cnt BIGINT := 0;
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_operator_counter'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    SELECT pg_catalog.count(*)
      INTO v_cnt
      FROM tanpopo.org_extension_policies p
     WHERE p.package_id OPERATOR(pg_catalog.=) p_package_id
       AND (p.enabled IS TRUE OR p.pinned_installation_id OPERATOR(pg_catalog.=) p_installation_id);

    RETURN v_cnt;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_count_extension_dependents(VARCHAR, VARCHAR) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_count_extension_dependents(VARCHAR, VARCHAR)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_count_extension_dependents(VARCHAR, VARCHAR) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_count_extension_dependents(VARCHAR, VARCHAR) TO tanpopo_cp_ops_app;

-- [Definer 6/16] Cross-Org Provider Adapter / Logical Model Active Dependent Counter (REQ-05)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_count_adapter_or_model_dependents(p_entity_kind VARCHAR, p_entity_id VARCHAR)
RETURNS BIGINT
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_cnt BIGINT := 0;
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_operator_counter'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    IF p_entity_kind OPERATOR(pg_catalog.=) 'ADAPTER' THEN
        SELECT pg_catalog.count(*) INTO v_cnt
          FROM tanpopo.provider_connections c
         WHERE c.adapter_id OPERATOR(pg_catalog.=) p_entity_id
           AND c.state OPERATOR(pg_catalog.<>) 'DELETED';
    ELSIF p_entity_kind OPERATOR(pg_catalog.=) 'LOGICAL_MODEL' THEN
        SELECT pg_catalog.count(*) INTO v_cnt
          FROM tanpopo.model_deployments d
         WHERE d.logical_model_id OPERATOR(pg_catalog.=) p_entity_id
           AND d.state OPERATOR(pg_catalog.<>) 'DELETED';
    ELSE
        RAISE EXCEPTION 'unsupported_entity_kind: %', p_entity_kind
            USING ERRCODE = 'invalid_parameter_value';
    END IF;

    RETURN v_cnt;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_count_adapter_or_model_dependents(VARCHAR, VARCHAR) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_count_adapter_or_model_dependents(VARCHAR, VARCHAR)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_count_adapter_or_model_dependents(VARCHAR, VARCHAR) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_count_adapter_or_model_dependents(VARCHAR, VARCHAR) TO tanpopo_cp_ops_app;

-- [Definer 7/16] Starvation-Free Clock-Clamped Multi-Queue Background Worker Org Locator (ADR-CAND-12 / AUDIT-P5-01 & 03)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_claim_pending_outbox_orgs(p_queue_kind VARCHAR, p_now_ms BIGINT, p_limit INT)
RETURNS TABLE(org_id VARCHAR(40))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_lim        INT := GREATEST(1, LEAST(p_limit, 256));
    v_eff_now_ms BIGINT := LEAST(p_now_ms, tanpopo.db_unix_now_ms() OPERATOR(pg_catalog.+) 5000);
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_background_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    IF p_queue_kind OPERATOR(pg_catalog.=) 'WEBHOOK_OUTBOX' THEN
        RETURN QUERY
        SELECT w.org_id
          FROM tanpopo.webhook_event_outbox w
         WHERE w.dispatched_at_ms IS NULL
           AND w.state IN ('ENQUEUED_TX', 'RETRY_BACKOFF')
           AND w.next_attempt_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms
         GROUP BY w.org_id
         ORDER BY pg_catalog.min(w.next_attempt_at_ms) ASC, w.org_id COLLATE "C" ASC
         LIMIT v_lim;
    ELSIF p_queue_kind OPERATOR(pg_catalog.=) 'ROLLUP_DIRTY' THEN
        RETURN QUERY
        SELECT r.org_id
          FROM tanpopo.rollup_watermarks r
         WHERE r.dirty_since_ms IS NOT NULL
         GROUP BY r.org_id
         ORDER BY pg_catalog.min(r.dirty_since_ms) ASC, r.org_id COLLATE "C" ASC
         LIMIT v_lim;
    ELSIF p_queue_kind OPERATOR(pg_catalog.=) 'BATCH_JOBS' THEN
        RETURN QUERY
        SELECT b.org_id
          FROM tanpopo.batch_jobs b
         WHERE b.state IN ('VALIDATING', 'QUEUED', 'IN_PROGRESS', 'CANCELLING', 'FINALIZING')
         GROUP BY b.org_id
         ORDER BY pg_catalog.min(b.created_at_ms) ASC, b.org_id COLLATE "C" ASC
         LIMIT v_lim;
    ELSIF p_queue_kind OPERATOR(pg_catalog.=) 'MEDIA_JOBS' THEN
        RETURN QUERY
        SELECT m.org_id
          FROM tanpopo.media_async_jobs m
         WHERE m.state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING')
         GROUP BY m.org_id
         ORDER BY pg_catalog.min(m.asset_expires_at_ms) ASC, m.org_id COLLATE "C" ASC
         LIMIT v_lim;
    ELSIF p_queue_kind OPERATOR(pg_catalog.=) 'LEASE_QUARANTINE' THEN
        RETURN QUERY
        SELECT l.org_id
          FROM tanpopo.budget_lease_allocations l
         WHERE l.state OPERATOR(pg_catalog.=) 'EXPIRED_UNCERTAIN_QUARANTINED'
            OR (l.state IN ('ACTIVE', 'LWM_DRAINING') AND l.lease_expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms)
         GROUP BY l.org_id
         ORDER BY pg_catalog.min(l.lease_expires_at_ms) ASC, l.org_id COLLATE "C" ASC
         LIMIT v_lim;
    ELSIF p_queue_kind OPERATOR(pg_catalog.=) 'TTL_CLEANUP' THEN
        RETURN QUERY
        SELECT x.org_id
          FROM (
              SELECT f.org_id, f.expires_at_ms FROM tanpopo.tenant_staged_files f
               WHERE f.state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'EXPIRING')
                 AND f.expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms
              UNION ALL
              SELECT c.org_id, c.expires_at_ms FROM tanpopo.hpke_debug_capsules c
               WHERE c.state OPERATOR(pg_catalog.=) 'SEALED_STORED'
                 AND c.expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms
          ) AS x
         GROUP BY x.org_id
         ORDER BY pg_catalog.min(x.expires_at_ms) ASC, x.org_id COLLATE "C" ASC
         LIMIT v_lim;
    ELSE
        RAISE EXCEPTION 'unsupported_queue_kind: %', p_queue_kind
            USING ERRCODE = 'invalid_parameter_value';
    END IF;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_claim_pending_outbox_orgs(VARCHAR, BIGINT, INT) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_claim_pending_outbox_orgs(VARCHAR, BIGINT, INT)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_claim_pending_outbox_orgs(VARCHAR, BIGINT, INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_claim_pending_outbox_orgs(VARCHAR, BIGINT, INT) TO tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 8/16] Starvation-Free Clock-Clamped Expired Credential, Hold & Approval Reaper Org Locator (FND-002 / AUDIT-P5-01 & 03)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_list_expired_rotation_orgs(p_now_ms BIGINT, p_limit INT)
RETURNS TABLE(org_id VARCHAR(40))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_eff_now_ms BIGINT := LEAST(p_now_ms, tanpopo.db_unix_now_ms() OPERATOR(pg_catalog.+) 5000);
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_background_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN QUERY
    SELECT candidate.org_id
      FROM (
          SELECT v.org_id, COALESCE(v.expires_at_ms, v.grace_expires_at_ms) AS due_ms
            FROM tanpopo.virtual_keys v
           WHERE (v.expires_at_ms IS NOT NULL
                  AND v.state NOT IN ('EXPIRED', 'REVOKED', 'PURGED_METADATA_RETAINED')
                  AND v.expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms)
              OR (v.previous_key_hash IS NOT NULL
                  AND v.grace_expires_at_ms IS NOT NULL
                  AND v.grace_expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms)
          UNION ALL
          SELECT r.org_id, r.lease_expires_at_ms AS due_ms
            FROM tanpopo.budget_reservations r
           WHERE r.state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING')
             AND r.lease_expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms
          UNION ALL
          SELECT a.org_id, a.expires_at_ms AS due_ms
            FROM tanpopo.approval_requests a
           WHERE a.org_id IS NOT NULL
             AND a.state OPERATOR(pg_catalog.=) 'PENDING'
             AND a.expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms
          UNION ALL
          SELECT t.org_id, t.expires_at_ms AS due_ms
            FROM tanpopo.admin_api_tokens t
           WHERE t.org_id IS NOT NULL
             AND t.state OPERATOR(pg_catalog.=) 'ISSUED_ACTIVE'
             AND t.expires_at_ms OPERATOR(pg_catalog.<=) v_eff_now_ms
      ) AS candidate
     GROUP BY candidate.org_id
     ORDER BY pg_catalog.min(candidate.due_ms) ASC, candidate.org_id COLLATE "C" ASC
     LIMIT GREATEST(1, LEAST(p_limit, 256));
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_list_expired_rotation_orgs(BIGINT, INT) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_list_expired_rotation_orgs(BIGINT, INT)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_list_expired_rotation_orgs(BIGINT, INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_list_expired_rotation_orgs(BIGINT, INT) TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 9/16] Data-Plane ConfigSnapshot Bootstrap & Monotonic Epoch Delta Locator (ARCH-006 / CRITICAL-02)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_list_changelog_org_deltas(p_since_epoch BIGINT, p_limit INT)
RETURNS TABLE(config_epoch BIGINT, org_id VARCHAR(40), mutation_type VARCHAR(24))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_lim INT := GREATEST(1, LEAST(p_limit, 1024));
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_snapshot_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_since_epoch OPERATOR(pg_catalog.<=) 0 THEN
        RETURN QUERY
        SELECT 0::bigint, o.id, 'BOOTSTRAP'::varchar(24)
          FROM tanpopo.organizations o
         WHERE o.status NOT IN ('CRYPTO_SHREDDED_TOMBSTONED')
         ORDER BY o.id COLLATE "C" ASC
         LIMIT v_lim;
        RETURN;
    END IF;
    RETURN QUERY
    SELECT c.config_epoch, c.org_id, c.mutation_type
      FROM tanpopo.config_changelog c
     WHERE c.config_epoch OPERATOR(pg_catalog.>) p_since_epoch
     ORDER BY c.config_epoch ASC
     LIMIT v_lim;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_list_changelog_org_deltas(BIGINT, INT) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_list_changelog_org_deltas(BIGINT, INT)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_list_changelog_org_deltas(BIGINT, INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_list_changelog_org_deltas(BIGINT, INT) TO tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 10/16] Plane-Isolated Pre-Auth Active Browser Admin Session Digest Locator (SEC-T04-03 / AUDIT-P5-01; 0 CSRF Secrets Returned)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_resolve_admin_session(p_session_token_sha256 BYTEA)
RETURNS TABLE(session_id VARCHAR(40), scope_kind VARCHAR(16), org_id VARCHAR(40), principal_id VARCHAR(40))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_db_now_ms BIGINT := tanpopo.db_unix_now_ms();
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_preauth_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_cp_ops_app' THEN
        RETURN QUERY
        SELECT s.id, s.scope_kind, s.org_id, s.principal_id
          FROM tanpopo.admin_sessions s
          JOIN tanpopo.principals pr ON pr.id OPERATOR(pg_catalog.=) s.principal_id
         WHERE s.session_token_sha256 OPERATOR(pg_catalog.=) p_session_token_sha256
           AND s.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
           AND s.revoked_at_ms IS NULL
           AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
           AND s.idle_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
           AND pr.status OPERATOR(pg_catalog.=) 'ACTIVE'
         LIMIT 1;
        RETURN;
    END IF;
    RETURN QUERY
    SELECT s.id, s.scope_kind, s.org_id, s.principal_id
      FROM tanpopo.admin_sessions s
      JOIN tanpopo.principals pr ON pr.id OPERATOR(pg_catalog.=) s.principal_id
      JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) s.org_id
     WHERE s.session_token_sha256 OPERATOR(pg_catalog.=) p_session_token_sha256
       AND s.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
       AND s.revoked_at_ms IS NULL
       AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
       AND s.idle_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
       AND pr.status OPERATOR(pg_catalog.=) 'ACTIVE'
       AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
     LIMIT 1;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_resolve_admin_session(BYTEA) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_resolve_admin_session(BYTEA)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_resolve_admin_session(BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_resolve_admin_session(BYTEA) TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- [Definer 11/16] Pre-Auth Unexpired OIDC / SAML State Nonce -> Active Org Locator (SEC-T04-03 / AUDIT-P5-01; 0 PKCE Verifiers Returned)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_resolve_oauth_state(p_state VARCHAR)
RETURNS TABLE(session_id VARCHAR(40), org_id VARCHAR(40), target_kind VARCHAR(24), target_id VARCHAR(40))
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_db_now_ms BIGINT := tanpopo.db_unix_now_ms();
BEGIN
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) '' THEN
        RAISE EXCEPTION 'tenant_scoped_tx_forbidden_for_preauth_locator'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN QUERY
    SELECT o.id, o.org_id, o.target_kind, o.target_id
      FROM tanpopo.oauth_authorization_sessions o
      JOIN tanpopo.organizations org ON org.id OPERATOR(pg_catalog.=) o.org_id
     WHERE o.state OPERATOR(pg_catalog.=) p_state
       AND o.session_status IN ('PENDING', 'POLLING')
       AND o.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
       AND org.status OPERATOR(pg_catalog.=) 'ACTIVE'
     LIMIT 1;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_resolve_oauth_state(VARCHAR) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_resolve_oauth_state(VARCHAR)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_resolve_oauth_state(VARCHAR) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_resolve_oauth_state(VARCHAR) TO tanpopo_cp_tenant_app;

-- [Definer 12/16] Pre-Auth Inbound STS Workload Identity Active Org/Project Trust Policy Locator (SEC-T04-03)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_resolve_wif_policy(p_issuer_url TEXT, p_audience VARCHAR)
RETURNS TABLE(policy_id VARCHAR(40), org_id VARCHAR(40), project_id VARCHAR(40))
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
    RETURN QUERY
    SELECT w.id, w.org_id, w.project_id
      FROM tanpopo.wif_trust_policies w
      JOIN tanpopo.organizations o ON o.id OPERATOR(pg_catalog.=) w.org_id
      JOIN tanpopo.projects p ON p.org_id OPERATOR(pg_catalog.=) w.org_id AND p.id OPERATOR(pg_catalog.=) w.project_id
     WHERE w.issuer_url OPERATOR(pg_catalog.=) p_issuer_url
       AND w.audience OPERATOR(pg_catalog.=) p_audience
       AND w.enabled IS TRUE
       AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
       AND p.status OPERATOR(pg_catalog.=) 'ACTIVE'
     ORDER BY w.id COLLATE "C" ASC
     LIMIT 32;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_resolve_wif_policy(TEXT, VARCHAR) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_resolve_wif_policy(TEXT, VARCHAR)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_resolve_wif_policy(TEXT, VARCHAR) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_resolve_wif_policy(TEXT, VARCHAR) TO tanpopo_dp_app, tanpopo_cp_tenant_app;

-- [Definer 13/16] Tenant-Namespaced SAML 2.0 & Pre-Auth Org Slug Locator (SEC-T04-03 / SEC-T04-10)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_resolve_saml_idp(p_org_slug VARCHAR, p_idp_slug VARCHAR)
RETURNS TABLE(org_id VARCHAR(40), idp_id VARCHAR(40))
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
    IF p_idp_slug OPERATOR(pg_catalog.=) '' THEN
        RETURN QUERY
        SELECT o.id, ''::varchar(40)
          FROM tanpopo.organizations o
         WHERE o.slug OPERATOR(pg_catalog.=) p_org_slug
           AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
         LIMIT 1;
        RETURN;
    END IF;
    RETURN QUERY
    SELECT o.id, i.id
      FROM tanpopo.organizations o
      JOIN tanpopo.idp_federations i ON i.org_id OPERATOR(pg_catalog.=) o.id
     WHERE o.slug OPERATOR(pg_catalog.=) p_org_slug
       AND o.status OPERATOR(pg_catalog.=) 'ACTIVE'
       AND i.slug OPERATOR(pg_catalog.=) p_idp_slug
       AND i.protocol_kind OPERATOR(pg_catalog.=) 'SAML_2_0'
       AND i.enabled IS TRUE
     LIMIT 1;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_resolve_saml_idp(VARCHAR, VARCHAR) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_resolve_saml_idp(VARCHAR, VARCHAR)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_resolve_saml_idp(VARCHAR, VARCHAR) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_resolve_saml_idp(VARCHAR, VARCHAR) TO tanpopo_cp_tenant_app;

-- [Definer 14/16] Zero-Trust Tenant Tombstone Witness Stager (AUDIT-P5-01..03: DB Clock Authority + SHA-256 Preimage + Byte-Exact JCS TEXT + In-DB RFC 8032 Ed25519)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_stage_tenant_tombstone_witness(
    p_stage_mode VARCHAR,
    p_caller_auth_kind VARCHAR,
    p_caller_raw_token TEXT,
    p_actor_principal_id VARCHAR,
    p_target_id VARCHAR,
    p_project_id VARCHAR,
    p_change_request_id VARCHAR,
    p_witness_seq BIGINT,
    p_instance_id VARCHAR,
    p_prev_entry_sha256 VARCHAR,
    p_entry_jcs_sha256 VARCHAR,
    p_occurred_at_ms BIGINT,
    p_tombstone_kind VARCHAR,
    p_org_id_digest VARCHAR,
    p_project_id_digest VARCHAR,
    p_target_ref_digest VARCHAR,
    p_max_fenced_generation BIGINT,
    p_payload_jcs_text TEXT,
    p_ed25519_key_id VARCHAR,
    p_ed25519_sig_b64 TEXT
)
RETURNS TABLE(
    staged_witness_seq BIGINT,
    next_witness_seq BIGINT,
    head_entry_sha256 VARCHAR(64),
    witness_instance_id VARCHAR(64),
    active_ed25519_key_id VARCHAR(64),
    active_ed25519_pubkey_b64 TEXT
)
LANGUAGE plpgsql
SECURITY DEFINER
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_db_now_ms BIGINT := tanpopo.db_unix_now_ms();
    v_org_id VARCHAR(40);
    v_guc_principal VARCHAR(40);
    v_token_sha256 BYTEA;
    v_authed_org_id VARCHAR(40);
    v_authed_principal_id VARCHAR(40);
    v_authed_token_id VARCHAR(40);
    v_mfa_verified BOOLEAN := FALSE;
    v_mfa_at_ms BIGINT;
    v_has_stepup_mfa BOOLEAN := FALSE;
    v_token_proj_scopes JSONB := '[]'::jsonb;
    v_org_status VARCHAR(40);
    v_expected_org_digest VARCHAR(80);
    v_proj_status VARCHAR(40);
    v_expected_proj_digest VARCHAR(80);
    v_expected_gen BIGINT := 1;
    v_actor_is_admin BOOLEAN := FALSE;
    v_cred_authorized BOOLEAN := FALSE;
    v_genesis_instance_id VARCHAR(64);
    v_active_key_id VARCHAR(64);
    v_active_pubkey_b64 TEXT;
    v_locked_key_id VARCHAR(64);
    v_expected_target_digest VARCHAR(80);
    v_proj_json TEXT;
    v_unsigned_jcs TEXT;
    v_signed_jcs TEXT;
    v_domain_msg BYTEA;
    v_expected_entry_sha256 VARCHAR(64);
    v_head_seq BIGINT := 0;
    v_head_sha256 VARCHAR(64);
    v_head_occ_ms BIGINT := 0;
BEGIN
    IF SESSION_USER OPERATOR(pg_catalog.<>) 'tanpopo_cp_tenant_app' THEN
        RAISE EXCEPTION 'tenant_witness_stager_requires_cp_tenant_role'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_stage_mode IS NULL OR p_stage_mode NOT IN ('PREPARE_SLOT', 'STAGE_SIGNED') THEN
        RAISE EXCEPTION 'invalid_witness_stage_mode'
            USING ERRCODE = 'invalid_parameter_value';
    END IF;
    IF p_occurred_at_ms IS NULL OR p_occurred_at_ms OPERATOR(pg_catalog.<=) 0 THEN
        RAISE EXCEPTION 'invalid_witness_occurred_at_ms'
            USING ERRCODE = 'invalid_parameter_value';
    END IF;
    IF p_stage_mode OPERATOR(pg_catalog.=) 'STAGE_SIGNED'
       AND (p_occurred_at_ms OPERATOR(pg_catalog.<) (v_db_now_ms OPERATOR(pg_catalog.-) 300000)
            OR p_occurred_at_ms OPERATOR(pg_catalog.>) (v_db_now_ms OPERATOR(pg_catalog.+) 60000)) THEN
        RAISE EXCEPTION 'witness_occurred_at_ms_outside_authoritative_db_skew_window'
            USING ERRCODE = 'check_violation';
    END IF;

    -- Gate 1: Authoritative RDBMS Clock + SHA-256 Caller Credential Preimage + Step-Up MFA + Strict 3-Way Org/Principal GUC Binding
    v_org_id := COALESCE(pg_catalog.current_setting('app.current_org_id', true), '');
    IF v_org_id OPERATOR(pg_catalog.=) '' THEN
        RAISE EXCEPTION 'active_tenant_tx_required_for_witness_staging'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    v_guc_principal := COALESCE(pg_catalog.current_setting('app.current_principal_id', true), '');
    IF p_actor_principal_id IS NULL OR p_actor_principal_id OPERATOR(pg_catalog.=) ''
       OR v_guc_principal OPERATOR(pg_catalog.=) ''
       OR v_guc_principal OPERATOR(pg_catalog.<>) p_actor_principal_id THEN
        RAISE EXCEPTION 'actor_principal_mismatch_or_missing'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_caller_auth_kind IS NULL OR p_caller_raw_token IS NULL
       OR pg_catalog.octet_length(pg_catalog.convert_to(p_caller_raw_token, 'UTF8')) OPERATOR(pg_catalog.<) 32
       OR pg_catalog.octet_length(pg_catalog.convert_to(p_caller_raw_token, 'UTF8')) OPERATOR(pg_catalog.>) 512 THEN
        RAISE EXCEPTION 'caller_credential_preimage_required'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    v_token_sha256 := pg_catalog.sha256(pg_catalog.convert_to(p_caller_raw_token, 'UTF8'));
    IF p_caller_auth_kind OPERATOR(pg_catalog.=) 'ADMIN_SESSION' THEN
        SELECT s.id, s.org_id, s.principal_id, s.mfa_verified, s.mfa_verified_at_ms
          INTO v_authed_token_id, v_authed_org_id, v_authed_principal_id, v_mfa_verified, v_mfa_at_ms
          FROM tanpopo.admin_sessions s
         WHERE s.session_token_sha256 OPERATOR(pg_catalog.=) v_token_sha256
           AND s.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
           AND s.revoked_at_ms IS NULL
           AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
           AND s.idle_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'caller_credential_preimage_invalid_or_expired'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF v_authed_org_id IS DISTINCT FROM v_org_id OR v_authed_principal_id IS DISTINCT FROM p_actor_principal_id THEN
            RAISE EXCEPTION 'caller_credential_org_or_principal_spoof_detected'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_has_stepup_mfa := (
            v_mfa_verified IS TRUE
            AND v_mfa_at_ms IS NOT NULL
            AND v_mfa_at_ms OPERATOR(pg_catalog.<=) v_db_now_ms
            AND (v_db_now_ms OPERATOR(pg_catalog.-) v_mfa_at_ms) OPERATOR(pg_catalog.<=) 900000
            AND EXISTS (
                SELECT 1 FROM tanpopo.mfa_enrollments me
                 WHERE me.principal_id OPERATOR(pg_catalog.=) p_actor_principal_id
                   AND me.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
                   AND me.org_id OPERATOR(pg_catalog.=) v_org_id
                   AND me.verified IS TRUE
                   AND me.revoked_at_ms IS NULL
            )
        );
    ELSIF p_caller_auth_kind OPERATOR(pg_catalog.=) 'ADMIN_API_TOKEN' THEN
        IF p_tombstone_kind OPERATOR(pg_catalog.<>) 'CREDENTIAL_REVOKED' THEN
            RAISE EXCEPTION 'stepup_mfa_session_required_for_destructive_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT t.id, t.org_id, t.principal_id, t.scoped_project_ids_json
          INTO v_authed_token_id, v_authed_org_id, v_authed_principal_id, v_token_proj_scopes
          FROM tanpopo.admin_api_tokens t
         WHERE t.token_sha256 OPERATOR(pg_catalog.=) v_token_sha256
           AND t.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
           AND t.state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE')
           AND t.revoked_at_ms IS NULL
           AND t.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'caller_credential_preimage_invalid_or_expired'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF v_authed_org_id IS DISTINCT FROM v_org_id OR v_authed_principal_id IS DISTINCT FROM p_actor_principal_id THEN
            RAISE EXCEPTION 'caller_credential_org_or_principal_spoof_detected'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_project_id IS NOT NULL AND v_token_proj_scopes OPERATOR(pg_catalog.<>) '[]'::jsonb
           AND NOT (v_token_proj_scopes OPERATOR(pg_catalog.@>) pg_catalog.jsonb_build_array(p_project_id)) THEN
            RAISE EXCEPTION 'api_token_project_scope_violation'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
    ELSE
        RAISE EXCEPTION 'invalid_caller_auth_kind'
            USING ERRCODE = 'invalid_parameter_value';
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM tanpopo.principals pr
         WHERE pr.id OPERATOR(pg_catalog.=) p_actor_principal_id
           AND pr.org_id OPERATOR(pg_catalog.=) v_org_id
           AND pr.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
           AND pr.status OPERATOR(pg_catalog.=) 'ACTIVE'
    ) THEN
        RAISE EXCEPTION 'unauthorized_or_inactive_tenant_actor'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    SELECT o.status, o.witness_org_digest
      INTO v_org_status, v_expected_org_digest
      FROM tanpopo.organizations o
     WHERE o.id OPERATOR(pg_catalog.=) v_org_id;
    IF NOT FOUND OR p_org_id_digest IS DISTINCT FROM v_expected_org_digest THEN
        RAISE EXCEPTION 'cross_tenant_witness_digest_mismatch'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    -- Gate 2: Kind Allowlist, Step-Up MFA, RBAC, Four-Eyes DB-Clock Expiry/Participation, Exact Generation, Anti-Replay & 5D Legal Hold
    v_actor_is_admin := EXISTS (
        SELECT 1 FROM tanpopo.role_bindings rb
         WHERE rb.org_id OPERATOR(pg_catalog.=) v_org_id
           AND rb.principal_id OPERATOR(pg_catalog.=) p_actor_principal_id
           AND rb.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
           AND rb.role_name IN ('ORG_OWNER', 'SECURITY_REVIEWER', 'TEAM_ADMIN')
           AND (rb.scope_type OPERATOR(pg_catalog.=) 'ORG' OR (p_project_id IS NOT NULL AND rb.scope_type OPERATOR(pg_catalog.=) 'PROJECT' AND rb.scope_id OPERATOR(pg_catalog.=) p_project_id))
    );
    IF p_tombstone_kind IN ('ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED') AND NOT v_has_stepup_mfa THEN
        RAISE EXCEPTION 'stepup_mfa_required_for_destructive_witness'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_tombstone_kind OPERATOR(pg_catalog.=) 'ORG_CRYPTO_SHREDDED' THEN
        IF p_target_id IS DISTINCT FROM v_org_id OR p_project_id IS NOT NULL OR p_project_id_digest IS NOT NULL
           OR p_target_ref_digest IS DISTINCT FROM v_expected_org_digest THEN
            RAISE EXCEPTION 'org_shred_witness_target_digest_mismatch'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF v_org_status NOT IN ('DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED') THEN
            RAISE EXCEPTION 'org_not_fenced_for_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF NOT EXISTS (
            SELECT 1 FROM tanpopo.role_bindings rb
             WHERE rb.org_id OPERATOR(pg_catalog.=) v_org_id
               AND rb.principal_id OPERATOR(pg_catalog.=) p_actor_principal_id
               AND rb.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
               AND rb.scope_type OPERATOR(pg_catalog.=) 'ORG'
               AND rb.role_name OPERATOR(pg_catalog.=) 'ORG_OWNER'
        ) THEN
            RAISE EXCEPTION 'org_owner_role_required_for_org_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_change_request_id IS NULL OR NOT EXISTS (
            SELECT 1 FROM tanpopo.admin_change_requests c
             WHERE c.id OPERATOR(pg_catalog.=) p_change_request_id
               AND c.org_id OPERATOR(pg_catalog.=) v_org_id
               AND c.target_type OPERATOR(pg_catalog.=) 'ORGANIZATION'
               AND c.target_id OPERATOR(pg_catalog.=) v_org_id
               AND c.state IN ('APPROVED_EXECUTING', 'APPROVED_APPLIED', 'EXECUTED')
               AND c.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
               AND c.approver_principal_id IS NOT NULL
               AND c.approver_principal_id OPERATOR(pg_catalog.<>) c.initiator_principal_id
               AND p_actor_principal_id IN (c.initiator_principal_id, c.approver_principal_id)
               AND EXISTS (
                   SELECT 1 FROM tanpopo.role_bindings rbi
                    WHERE rbi.org_id OPERATOR(pg_catalog.=) v_org_id
                      AND rbi.principal_id OPERATOR(pg_catalog.=) c.initiator_principal_id
                      AND rbi.role_name IN ('ORG_OWNER', 'SECURITY_REVIEWER')
               )
               AND EXISTS (
                   SELECT 1 FROM tanpopo.role_bindings rba
                    WHERE rba.org_id OPERATOR(pg_catalog.=) v_org_id
                      AND rba.principal_id OPERATOR(pg_catalog.=) c.approver_principal_id
                      AND rba.role_name IN ('ORG_OWNER', 'SECURITY_REVIEWER')
               )
        ) THEN
            RAISE EXCEPTION 'four_eyes_approval_required_for_org_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF EXISTS (
            SELECT 1 FROM tanpopo.legal_hold_matters hm
             WHERE hm.org_id OPERATOR(pg_catalog.=) v_org_id
               AND hm.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
        ) THEN
            RAISE EXCEPTION 'legal_hold_blocks_org_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT COALESCE(pg_catalog.max(ok.key_generation), 1) INTO v_expected_gen
          FROM tanpopo.org_encryption_keys ok WHERE ok.org_id OPERATOR(pg_catalog.=) v_org_id;
        IF p_max_fenced_generation IS DISTINCT FROM v_expected_gen THEN
            RAISE EXCEPTION 'org_shred_max_fenced_generation_mismatch'
                USING ERRCODE = 'check_violation';
        END IF;
    ELSIF p_tombstone_kind OPERATOR(pg_catalog.=) 'PROJECT_CRYPTO_SHREDDED' THEN
        IF NOT v_actor_is_admin OR p_project_id IS NULL OR p_target_id IS DISTINCT FROM p_project_id THEN
            RAISE EXCEPTION 'unauthorized_or_invalid_project_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT p.status, p.witness_project_digest
          INTO v_proj_status, v_expected_proj_digest
          FROM tanpopo.projects p
         WHERE p.org_id OPERATOR(pg_catalog.=) v_org_id
           AND p.id OPERATOR(pg_catalog.=) p_project_id;
        IF NOT FOUND OR p_project_id_digest IS DISTINCT FROM v_expected_proj_digest
           OR p_target_ref_digest IS DISTINCT FROM v_expected_proj_digest
           OR v_proj_status NOT IN ('DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED') THEN
            RAISE EXCEPTION 'project_not_fenced_or_digest_mismatch_for_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_change_request_id IS NULL OR NOT EXISTS (
            SELECT 1 FROM tanpopo.admin_change_requests c
             WHERE c.id OPERATOR(pg_catalog.=) p_change_request_id
               AND c.org_id OPERATOR(pg_catalog.=) v_org_id
               AND c.target_type OPERATOR(pg_catalog.=) 'PROJECT'
               AND c.target_id OPERATOR(pg_catalog.=) p_project_id
               AND c.state IN ('APPROVED_EXECUTING', 'APPROVED_APPLIED', 'EXECUTED')
               AND c.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
               AND c.approver_principal_id IS NOT NULL
               AND c.approver_principal_id OPERATOR(pg_catalog.<>) c.initiator_principal_id
               AND p_actor_principal_id IN (c.initiator_principal_id, c.approver_principal_id)
               AND EXISTS (
                   SELECT 1 FROM tanpopo.role_bindings rbi
                    WHERE rbi.org_id OPERATOR(pg_catalog.=) v_org_id
                      AND rbi.principal_id OPERATOR(pg_catalog.=) c.initiator_principal_id
                      AND rbi.role_name IN ('ORG_OWNER', 'SECURITY_REVIEWER', 'TEAM_ADMIN')
               )
               AND EXISTS (
                   SELECT 1 FROM tanpopo.role_bindings rba
                    WHERE rba.org_id OPERATOR(pg_catalog.=) v_org_id
                      AND rba.principal_id OPERATOR(pg_catalog.=) c.approver_principal_id
                      AND rba.role_name IN ('ORG_OWNER', 'SECURITY_REVIEWER', 'TEAM_ADMIN')
               )
        ) THEN
            RAISE EXCEPTION 'four_eyes_approval_required_for_project_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF EXISTS (
            SELECT 1 FROM tanpopo.legal_hold_matters hm
             WHERE hm.org_id OPERATOR(pg_catalog.=) v_org_id
               AND hm.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
               AND (hm.scoped_project_ids_jcs OPERATOR(pg_catalog.=) '[]'::jsonb
                    OR hm.scoped_project_ids_jcs OPERATOR(pg_catalog.@>) pg_catalog.jsonb_build_array(p_project_id))
        ) THEN
            RAISE EXCEPTION 'legal_hold_blocks_project_shred_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT COALESCE(pg_catalog.max(pk.key_generation), 1) INTO v_expected_gen
          FROM tanpopo.project_encryption_keys pk
         WHERE pk.org_id OPERATOR(pg_catalog.=) v_org_id AND pk.project_id OPERATOR(pg_catalog.=) p_project_id;
        IF p_max_fenced_generation IS DISTINCT FROM v_expected_gen THEN
            RAISE EXCEPTION 'project_shred_max_fenced_generation_mismatch'
                USING ERRCODE = 'check_violation';
        END IF;
    ELSIF p_tombstone_kind OPERATOR(pg_catalog.=) 'SUBJECT_SALT_ERASED' THEN
        IF NOT v_actor_is_admin OR p_project_id IS NULL OR p_target_id IS NULL THEN
            RAISE EXCEPTION 'unauthorized_or_invalid_subject_erasure_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT p.witness_project_digest
          INTO v_expected_proj_digest
          FROM tanpopo.projects p
         WHERE p.org_id OPERATOR(pg_catalog.=) v_org_id
           AND p.id OPERATOR(pg_catalog.=) p_project_id;
        IF NOT FOUND OR p_project_id_digest IS DISTINCT FROM v_expected_proj_digest THEN
            RAISE EXCEPTION 'subject_erasure_project_digest_mismatch'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT s.target_generation INTO v_expected_gen
          FROM tanpopo.vault_shred_requests s
         WHERE s.org_id OPERATOR(pg_catalog.=) v_org_id
           AND s.project_id OPERATOR(pg_catalog.=) p_project_id
           AND s.scope_key OPERATOR(pg_catalog.=) ('SUBJECT:' OPERATOR(pg_catalog.||) p_target_id)
           AND s.status OPERATOR(pg_catalog.=) 'PENDING_CLEANUP'
         ORDER BY s.created_at_ms DESC, s.request_id COLLATE "C" ASC LIMIT 1;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'subject_shred_request_not_staged_in_org'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_max_fenced_generation IS DISTINCT FROM v_expected_gen THEN
            RAISE EXCEPTION 'subject_erasure_max_fenced_generation_mismatch'
                USING ERRCODE = 'check_violation';
        END IF;
        IF EXISTS (
            SELECT 1 FROM tanpopo.legal_hold_custodians hc
              JOIN tanpopo.legal_hold_matters hm
                ON hm.org_id OPERATOR(pg_catalog.=) hc.org_id
               AND hm.id OPERATOR(pg_catalog.=) hc.matter_id
             WHERE hc.org_id OPERATOR(pg_catalog.=) v_org_id
               AND hc.project_id OPERATOR(pg_catalog.=) p_project_id
               AND hc.custodian_pseudonym OPERATOR(pg_catalog.=) p_target_id
               AND hm.state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
        ) THEN
            RAISE EXCEPTION 'legal_hold_blocks_subject_salt_erasure_witness'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_expected_target_digest := 'hmac-sha256:' OPERATOR(pg_catalog.||) pg_catalog.encode(
            pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:psu:v1:' OPERATOR(pg_catalog.||) v_expected_org_digest OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) p_project_id OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) p_target_id, 'UTF8')),
            'hex'
        );
        IF p_target_ref_digest IS DISTINCT FROM v_expected_target_digest THEN
            RAISE EXCEPTION 'subject_target_ref_digest_mismatch'
                USING ERRCODE = 'check_violation';
        END IF;
    ELSIF p_tombstone_kind OPERATOR(pg_catalog.=) 'CREDENTIAL_REVOKED' THEN
        IF p_change_request_id IS NOT NULL OR p_target_id IS NULL THEN
            RAISE EXCEPTION 'invalid_credential_revocation_witness_params'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_project_id IS NOT NULL THEN
            SELECT p.witness_project_digest INTO v_expected_proj_digest
              FROM tanpopo.projects p
             WHERE p.org_id OPERATOR(pg_catalog.=) v_org_id
               AND p.id OPERATOR(pg_catalog.=) p_project_id;
            IF NOT FOUND OR p_project_id_digest IS DISTINCT FROM v_expected_proj_digest THEN
                RAISE EXCEPTION 'credential_project_digest_mismatch'
                    USING ERRCODE = 'insufficient_privilege';
            END IF;
        ELSIF p_project_id_digest IS NOT NULL THEN
            RAISE EXCEPTION 'unexpected_project_digest_on_org_credential'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_max_fenced_generation IS DISTINCT FROM 1::bigint THEN
            RAISE EXCEPTION 'credential_revocation_generation_must_equal_one'
                USING ERRCODE = 'check_violation';
        END IF;
        v_cred_authorized := (
            EXISTS (
                SELECT 1 FROM tanpopo.virtual_keys vk
                 WHERE vk.org_id OPERATOR(pg_catalog.=) v_org_id
                   AND vk.id OPERATOR(pg_catalog.=) p_target_id
                   AND (p_project_id IS NULL OR vk.project_id OPERATOR(pg_catalog.=) p_project_id)
                   AND vk.state OPERATOR(pg_catalog.=) 'REVOKED'
                   AND (v_actor_is_admin OR (
                        vk.owner_principal_id OPERATOR(pg_catalog.=) p_actor_principal_id
                        AND EXISTS (
                            SELECT 1 FROM tanpopo.role_bindings rbd
                             WHERE rbd.org_id OPERATOR(pg_catalog.=) v_org_id
                               AND rbd.principal_id OPERATOR(pg_catalog.=) p_actor_principal_id
                               AND rbd.role_name OPERATOR(pg_catalog.=) 'DEVELOPER'
                        )
                   ))
            )
            OR EXISTS (
                SELECT 1 FROM tanpopo.admin_api_tokens atok
                 WHERE atok.org_id OPERATOR(pg_catalog.=) v_org_id
                   AND atok.scope_kind OPERATOR(pg_catalog.=) 'TENANT'
                   AND atok.id OPERATOR(pg_catalog.=) p_target_id
                   AND atok.state OPERATOR(pg_catalog.=) 'REVOKED'
                   AND (v_actor_is_admin OR atok.principal_id OPERATOR(pg_catalog.=) p_actor_principal_id)
            )
            OR (v_actor_is_admin AND EXISTS (
                SELECT 1 FROM tanpopo.scim_tokens stok
                 WHERE stok.org_id OPERATOR(pg_catalog.=) v_org_id
                   AND stok.id OPERATOR(pg_catalog.=) p_target_id
                   AND stok.state OPERATOR(pg_catalog.=) 'REVOKED'
            ))
        );
        IF NOT v_cred_authorized THEN
            RAISE EXCEPTION 'credential_not_revoked_in_org_or_actor_unauthorized'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_expected_target_digest := 'hmac-sha256:' OPERATOR(pg_catalog.||) pg_catalog.encode(
            pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:cred:v1:' OPERATOR(pg_catalog.||) v_expected_org_digest OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) p_target_id, 'UTF8')),
            'hex'
        );
        IF p_target_ref_digest IS DISTINCT FROM v_expected_target_digest THEN
            RAISE EXCEPTION 'credential_target_ref_digest_mismatch'
                USING ERRCODE = 'check_violation';
        END IF;
    ELSE
        RAISE EXCEPTION 'system_tombstone_kind_forbidden_for_tenant_pool: %', p_tombstone_kind
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    IF EXISTS (
        SELECT 1 FROM tanpopo.tombstone_witness_entries d
         WHERE d.tombstone_kind OPERATOR(pg_catalog.=) p_tombstone_kind
           AND d.org_id_digest OPERATOR(pg_catalog.=) p_org_id_digest
           AND d.target_ref_digest OPERATOR(pg_catalog.=) p_target_ref_digest
           AND d.max_fenced_generation OPERATOR(pg_catalog.=) p_max_fenced_generation
    ) THEN
        RAISE EXCEPTION 'duplicate_tombstone_witness_target_replay'
            USING ERRCODE = 'unique_violation';
    END IF;

    -- Verify Genesis Anchor & Active 32-Byte Canonical Ed25519 Key Lineage Before Acquiring Terminal Leaf Lock
    SELECT g.instance_id
      INTO v_genesis_instance_id
      FROM tanpopo.tombstone_witness_entries g
     WHERE g.witness_seq OPERATOR(pg_catalog.=) 1
       AND g.tombstone_kind OPERATOR(pg_catalog.=) 'WITNESS_GENESIS_ANCHOR';
    IF NOT FOUND OR v_genesis_instance_id !~ '^[A-Za-z0-9_.:-]+$' THEN
        RAISE EXCEPTION 'missing_or_invalid_witness_genesis_anchor'
            USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    SELECT COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', k.ed25519_key_id),
           COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64', k.payload_jcs_json OPERATOR(pg_catalog.->>) 'ed25519_pubkey_b64', '')
      INTO v_active_key_id, v_active_pubkey_b64
      FROM tanpopo.tombstone_witness_entries k
     WHERE k.tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
     ORDER BY k.witness_seq DESC
     LIMIT 1;
    IF v_active_key_id !~ '^[A-Za-z0-9_.:-]+$' OR v_active_pubkey_b64 !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'
       OR pg_catalog.octet_length(pg_catalog.decode(v_active_pubkey_b64, 'base64')) OPERATOR(pg_catalog.<>) 32 THEN
        RAISE EXCEPTION 'invalid_active_witness_ed25519_pubkey_lineage'
            USING ERRCODE = 'integrity_constraint_violation';
    END IF;

    IF p_stage_mode OPERATOR(pg_catalog.=) 'PREPARE_SLOT' THEN
        PERFORM pg_catalog.pg_advisory_xact_lock(7482910455182901::bigint);
        SELECT w.witness_seq, w.entry_jcs_sha256
          INTO v_head_seq, v_head_sha256
          FROM tanpopo.tombstone_witness_entries w
         ORDER BY w.witness_seq DESC
         LIMIT 1;
        RETURN QUERY SELECT 0::bigint, (v_head_seq OPERATOR(pg_catalog.+) 1), v_head_sha256, v_genesis_instance_id, v_active_key_id, v_active_pubkey_b64;
        RETURN;
    END IF;

    -- Gate 3 (STAGE_SIGNED, Pre-Lock): Exact UTF-8 '{}' JCS TEXT, RFC 4648 Canonical Base64, In-DB RFC 8032 Ed25519 & JCS SHA-256
    IF p_payload_jcs_text IS NULL
       OR pg_catalog.convert_to(p_payload_jcs_text, 'UTF8') OPERATOR(pg_catalog.<>) pg_catalog.convert_to('{}', 'UTF8') THEN
        RAISE EXCEPTION 'non_empty_or_non_canonical_tenant_witness_payload_forbidden'
            USING ERRCODE = 'check_violation';
    END IF;
    IF p_instance_id IS DISTINCT FROM v_genesis_instance_id THEN
        RAISE EXCEPTION 'witness_instance_id_mismatch'
            USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF p_ed25519_key_id IS DISTINCT FROM v_active_key_id THEN
        RAISE EXCEPTION 'untrusted_or_retired_witness_key_id: %', p_ed25519_key_id
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_ed25519_sig_b64 IS NULL OR p_ed25519_sig_b64 !~ '^[A-Za-z0-9+/]{85}[AQgw]==$'
       OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(p_ed25519_sig_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) p_ed25519_sig_b64 COLLATE "C"
       OR pg_catalog.octet_length(pg_catalog.decode(p_ed25519_sig_b64, 'base64')) OPERATOR(pg_catalog.<>) 64 THEN
        RAISE EXCEPTION 'invalid_witness_ed25519_signature_encoding'
            USING ERRCODE = 'check_violation';
    END IF;
    IF p_witness_seq IS NULL OR p_witness_seq OPERATOR(pg_catalog.<) 2 OR p_max_fenced_generation IS NULL
       OR p_max_fenced_generation OPERATOR(pg_catalog.<) 1 OR p_prev_entry_sha256 IS NULL OR p_prev_entry_sha256 !~ '^[0-9a-f]{64}$' THEN
        RAISE EXCEPTION 'invalid_witness_numeric_or_hash_fields'
            USING ERRCODE = 'check_violation';
    END IF;
    v_proj_json := CASE WHEN p_project_id_digest IS NULL THEN 'null' ELSE '"' OPERATOR(pg_catalog.||) p_project_id_digest OPERATOR(pg_catalog.||) '"' END;
    v_unsigned_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
        OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
        OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
        OPERATOR(pg_catalog.||) ',"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
        OPERATOR(pg_catalog.||) ',"org_id_digest":"' OPERATOR(pg_catalog.||) p_org_id_digest
        OPERATOR(pg_catalog.||) '","payload_jcs":{},"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
        OPERATOR(pg_catalog.||) '","project_id_digest":' OPERATOR(pg_catalog.||) v_proj_json
        OPERATOR(pg_catalog.||) ',"target_ref_digest":"' OPERATOR(pg_catalog.||) p_target_ref_digest
        OPERATOR(pg_catalog.||) '","tombstone_kind":"' OPERATOR(pg_catalog.||) p_tombstone_kind
        OPERATOR(pg_catalog.||) '","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
    v_domain_msg := pg_catalog.decode('74616e706f706f3a746f6d6273746f6e652d7769746e6573733a763100', 'hex')
        OPERATOR(pg_catalog.||) pg_catalog.convert_to(v_unsigned_jcs, 'UTF8');
    IF NOT tanpopo.ed25519_verify_rfc8032(
        pg_catalog.decode(v_active_pubkey_b64, 'base64'),
        v_domain_msg,
        pg_catalog.decode(p_ed25519_sig_b64, 'base64')
    ) THEN
        RAISE EXCEPTION 'invalid_witness_ed25519_signature'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    v_signed_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
        OPERATOR(pg_catalog.||) '","ed25519_sig_b64":"' OPERATOR(pg_catalog.||) p_ed25519_sig_b64
        OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
        OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
        OPERATOR(pg_catalog.||) ',"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
        OPERATOR(pg_catalog.||) ',"org_id_digest":"' OPERATOR(pg_catalog.||) p_org_id_digest
        OPERATOR(pg_catalog.||) '","payload_jcs":{},"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
        OPERATOR(pg_catalog.||) '","project_id_digest":' OPERATOR(pg_catalog.||) v_proj_json
        OPERATOR(pg_catalog.||) ',"target_ref_digest":"' OPERATOR(pg_catalog.||) p_target_ref_digest
        OPERATOR(pg_catalog.||) '","tombstone_kind":"' OPERATOR(pg_catalog.||) p_tombstone_kind
        OPERATOR(pg_catalog.||) '","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
    v_expected_entry_sha256 := pg_catalog.encode(
        pg_catalog.sha256(pg_catalog.convert_to(v_signed_jcs, 'UTF8')),
        'hex'
    );
    IF p_entry_jcs_sha256 IS DISTINCT FROM v_expected_entry_sha256 THEN
        RAISE EXCEPTION 'witness_entry_jcs_sha256_mismatch'
            USING ERRCODE = 'check_violation';
    END IF;

    -- Gate 4: Sub-Millisecond Terminal Leaf Lock (Level 7: pg_advisory_xact_lock) & Race-Free Contiguous Append
    PERFORM pg_catalog.pg_advisory_xact_lock(7482910455182901::bigint);
    SELECT COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', k.ed25519_key_id)
      INTO v_locked_key_id
      FROM tanpopo.tombstone_witness_entries k
     WHERE k.tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
     ORDER BY k.witness_seq DESC LIMIT 1;
    IF p_ed25519_key_id IS DISTINCT FROM v_locked_key_id THEN
        RAISE EXCEPTION 'untrusted_or_retired_witness_key_id: %', p_ed25519_key_id
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    SELECT w.witness_seq, w.entry_jcs_sha256, w.occurred_at_ms
      INTO v_head_seq, v_head_sha256, v_head_occ_ms
      FROM tanpopo.tombstone_witness_entries w
     ORDER BY w.witness_seq DESC
     LIMIT 1;
    IF p_witness_seq OPERATOR(pg_catalog.<>) (v_head_seq OPERATOR(pg_catalog.+) 1) THEN
        RAISE EXCEPTION 'witness_sequence_gap_or_fork: expected %, got %', (v_head_seq + 1), p_witness_seq
            USING ERRCODE = 'serialization_failure';
    END IF;
    IF p_prev_entry_sha256 IS DISTINCT FROM v_head_sha256 THEN
        RAISE EXCEPTION 'witness_prev_entry_sha256_chain_mismatch'
            USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF p_occurred_at_ms OPERATOR(pg_catalog.<) (v_head_occ_ms OPERATOR(pg_catalog.-) 60000) THEN
        RAISE EXCEPTION 'witness_occurred_at_ms_monotonic_regression'
            USING ERRCODE = 'check_violation';
    END IF;
    INSERT INTO tanpopo.tombstone_witness_entries (
        witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms,
        tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation,
        payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state
    ) VALUES (
        p_witness_seq, p_instance_id, p_prev_entry_sha256, p_entry_jcs_sha256, p_occurred_at_ms,
        p_tombstone_kind, p_org_id_digest, p_project_id_digest, p_target_ref_digest, p_max_fenced_generation,
        '{}'::jsonb, p_ed25519_key_id, p_ed25519_sig_b64, 'PREPARED_PENDING_WITNESS'
    );
    RETURN QUERY SELECT p_witness_seq, (p_witness_seq OPERATOR(pg_catalog.+) 1), p_entry_jcs_sha256, v_genesis_instance_id, v_active_key_id, v_active_pubkey_b64;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_stage_tenant_tombstone_witness(VARCHAR, VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_stage_tenant_tombstone_witness(VARCHAR, VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_stage_tenant_tombstone_witness(VARCHAR, VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_stage_tenant_tombstone_witness(VARCHAR, VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT) TO tanpopo_cp_tenant_app;

-- [Definer 15/16] Zero-Trust System Tombstone Witness Stager (AUDIT-P5-01..03: DB Clock + Bounded Quorum <=8 + COLLATE "C" Set Hash + Byte-Exact JCS TEXT)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_stage_system_tombstone_witness(
    p_stage_mode VARCHAR,
    p_caller_raw_token TEXT,
    p_actor_principal_id VARCHAR,
    p_target_id VARCHAR,
    p_change_request_id VARCHAR,
    p_witness_seq BIGINT,
    p_instance_id VARCHAR,
    p_prev_entry_sha256 VARCHAR,
    p_entry_jcs_sha256 VARCHAR,
    p_occurred_at_ms BIGINT,
    p_tombstone_kind VARCHAR,
    p_target_ref_digest VARCHAR,
    p_max_fenced_generation BIGINT,
    p_payload_jcs_text TEXT,
    p_ed25519_key_id VARCHAR,
    p_ed25519_sig_b64 TEXT,
    p_new_key_pop_sig_b64 TEXT
)
RETURNS TABLE(
    staged_witness_seq BIGINT,
    next_witness_seq BIGINT,
    head_entry_sha256 VARCHAR(64),
    witness_instance_id VARCHAR(64),
    active_ed25519_key_id VARCHAR(64),
    active_ed25519_pubkey_b64 TEXT
)
LANGUAGE plpgsql
SECURITY DEFINER
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_db_now_ms BIGINT := tanpopo.db_unix_now_ms();
    v_token_sha256 BYTEA;
    v_authed_principal VARCHAR(40);
    v_mfa_verified BOOLEAN := FALSE;
    v_mfa_at_ms BIGINT;
    v_payload_parsed JSONB;
    v_genesis_instance_id VARCHAR(64);
    v_genesis_quorum_sha VARCHAR(64);
    v_genesis_quorum_pubs JSONB;
    v_genesis_recomputed_qpubs TEXT := '';
    v_active_key_id VARCHAR(64);
    v_active_pubkey_b64 TEXT;
    v_locked_key_id VARCHAR(64);
    v_kek_state VARCHAR(32);
    v_kek_deps BIGINT := 0;
    v_expected_target_digest VARCHAR(80);
    v_gen_pub_b64 TEXT;
    v_gen_qset_sha TEXT;
    v_gen_qpubs JSONB;
    v_qpub_elem JSONB;
    v_qpub_str TEXT;
    v_prev_qpub TEXT := NULL;
    v_qpubs_jcs TEXT := '';
    v_new_kid TEXT;
    v_new_pub_b64 TEXT;
    v_comp_kid TEXT;
    v_qcosigs JSONB;
    v_qcosigs_jcs TEXT := '';
    v_prev_cosig_pub TEXT := NULL;
    v_valid_quorum_signers TEXT[] := ARRAY[]::TEXT[];
    v_cosig_elem JSONB;
    v_cosig_pub TEXT;
    v_cosig_sig TEXT;
    v_payload_jcs TEXT;
    v_unsigned_jcs TEXT;
    v_signed_jcs TEXT;
    v_domain_msg BYTEA;
    v_expected_entry_sha256 VARCHAR(64);
    v_head_seq BIGINT := 0;
    v_head_sha256 VARCHAR(64) := '0000000000000000000000000000000000000000000000000000000000000000';
    v_head_occ_ms BIGINT := 0;
BEGIN
    IF SESSION_USER OPERATOR(pg_catalog.<>) 'tanpopo_cp_ops_app' THEN
        RAISE EXCEPTION 'system_witness_stager_requires_cp_ops_role'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) ''
       OR COALESCE(pg_catalog.current_setting('app.system_principal_tx', true), '') OPERATOR(pg_catalog.<>) 'on' THEN
        RAISE EXCEPTION 'system_principal_tx_required_for_system_witness'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_stage_mode IS NULL OR p_stage_mode NOT IN ('PREPARE_SLOT', 'STAGE_SIGNED') THEN
        RAISE EXCEPTION 'invalid_witness_stage_mode' USING ERRCODE = 'invalid_parameter_value';
    END IF;
    IF p_occurred_at_ms IS NULL OR p_occurred_at_ms OPERATOR(pg_catalog.<=) 0 THEN
        RAISE EXCEPTION 'invalid_witness_occurred_at_ms' USING ERRCODE = 'invalid_parameter_value';
    END IF;
    IF p_stage_mode OPERATOR(pg_catalog.=) 'STAGE_SIGNED'
       AND (p_occurred_at_ms OPERATOR(pg_catalog.<) (v_db_now_ms OPERATOR(pg_catalog.-) 300000)
            OR p_occurred_at_ms OPERATOR(pg_catalog.>) (v_db_now_ms OPERATOR(pg_catalog.+) 60000)) THEN
        RAISE EXCEPTION 'witness_occurred_at_ms_outside_authoritative_db_skew_window'
            USING ERRCODE = 'check_violation';
    END IF;
    IF p_actor_principal_id IS NULL OR p_actor_principal_id OPERATOR(pg_catalog.=) ''
       OR COALESCE(pg_catalog.current_setting('app.current_principal_id', true), '') OPERATOR(pg_catalog.<>) p_actor_principal_id THEN
        RAISE EXCEPTION 'system_actor_principal_mismatch_or_missing'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_caller_raw_token IS NULL
       OR pg_catalog.octet_length(pg_catalog.convert_to(p_caller_raw_token, 'UTF8')) OPERATOR(pg_catalog.<) 32
       OR pg_catalog.octet_length(pg_catalog.convert_to(p_caller_raw_token, 'UTF8')) OPERATOR(pg_catalog.>) 512 THEN
        RAISE EXCEPTION 'caller_credential_preimage_required' USING ERRCODE = 'insufficient_privilege';
    END IF;
    v_token_sha256 := pg_catalog.sha256(pg_catalog.convert_to(p_caller_raw_token, 'UTF8'));
    SELECT s.principal_id, s.mfa_verified, s.mfa_verified_at_ms
      INTO v_authed_principal, v_mfa_verified, v_mfa_at_ms
      FROM tanpopo.admin_sessions s
     WHERE s.session_token_sha256 OPERATOR(pg_catalog.=) v_token_sha256
       AND s.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
       AND s.org_id IS NULL
       AND s.revoked_at_ms IS NULL
       AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
       AND s.idle_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms;
    IF NOT FOUND OR v_authed_principal IS DISTINCT FROM p_actor_principal_id THEN
        RAISE EXCEPTION 'system_caller_session_preimage_invalid_or_spoofed'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF v_mfa_verified IS NOT TRUE OR v_mfa_at_ms IS NULL
       OR v_mfa_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
       OR (v_db_now_ms OPERATOR(pg_catalog.-) v_mfa_at_ms) OPERATOR(pg_catalog.>) 900000
       OR NOT EXISTS (
           SELECT 1 FROM tanpopo.mfa_enrollments me
            WHERE me.principal_id OPERATOR(pg_catalog.=) p_actor_principal_id
              AND me.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
              AND me.org_id IS NULL AND me.verified IS TRUE AND me.revoked_at_ms IS NULL
       ) THEN
        RAISE EXCEPTION 'system_stepup_mfa_required_for_witness_operation'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM tanpopo.principals pr
          JOIN tanpopo.role_bindings rb ON rb.principal_id OPERATOR(pg_catalog.=) pr.id
         WHERE pr.id OPERATOR(pg_catalog.=) p_actor_principal_id
           AND pr.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND pr.org_id IS NULL AND pr.status OPERATOR(pg_catalog.=) 'ACTIVE'
           AND rb.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND rb.role_name IN ('OPERATOR', 'SECURITY_REVIEWER')
    ) THEN
        RAISE EXCEPTION 'system_operator_or_security_reviewer_role_required'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    IF p_tombstone_kind OPERATOR(pg_catalog.=) 'WITNESS_GENESIS_ANCHOR' THEN
        IF p_stage_mode OPERATOR(pg_catalog.=) 'PREPARE_SLOT' THEN
            PERFORM pg_catalog.pg_advisory_xact_lock(7482910455182901::bigint);
            IF EXISTS (SELECT 1 FROM tanpopo.tombstone_witness_entries) THEN
                RAISE EXCEPTION 'witness_genesis_already_initialized' USING ERRCODE = 'unique_violation';
            END IF;
            RETURN QUERY SELECT 0::bigint, 1::bigint, v_head_sha256, p_instance_id::varchar(64), ''::varchar(64), ''::text;
            RETURN;
        END IF;
        IF p_payload_jcs_text IS NULL OR pg_catalog.octet_length(pg_catalog.convert_to(p_payload_jcs_text, 'UTF8')) OPERATOR(pg_catalog.>) 4096 THEN
            RAISE EXCEPTION 'invalid_witness_genesis_payload_size' USING ERRCODE = 'check_violation';
        END IF;
        v_payload_parsed := p_payload_jcs_text::jsonb;
        IF p_witness_seq IS DISTINCT FROM 1::bigint OR p_prev_entry_sha256 IS DISTINCT FROM v_head_sha256
           OR p_target_ref_digest IS DISTINCT FROM 'SYSTEM' OR p_new_key_pop_sig_b64 IS NOT NULL
           OR p_max_fenced_generation IS DISTINCT FROM 1::bigint
           OR p_instance_id IS NULL OR p_instance_id !~ '^[A-Za-z0-9_.:-]+$'
           OR p_ed25519_key_id IS NULL OR p_ed25519_key_id !~ '^[A-Za-z0-9_.:-]+$' THEN
            RAISE EXCEPTION 'invalid_witness_genesis_anchor_params' USING ERRCODE = 'check_violation';
        END IF;
        v_gen_pub_b64 := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'ed25519_pubkey_b64', '');
        v_gen_qset_sha := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'root_recovery_quorum_pubkey_set_sha256', '');
        v_gen_qpubs := v_payload_parsed OPERATOR(pg_catalog.->) 'root_recovery_quorum_pubkeys';
        IF v_gen_pub_b64 !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'
           OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(v_gen_pub_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) v_gen_pub_b64 COLLATE "C"
           OR NOT tanpopo.ed25519_pubkey_is_canonical_non_torsion(pg_catalog.decode(v_gen_pub_b64, 'base64'))
           OR v_gen_qset_sha !~ '^[0-9a-f]{64}$' THEN
            RAISE EXCEPTION 'invalid_witness_genesis_pubkey_or_quorum_hash' USING ERRCODE = 'check_violation';
        END IF;
        IF v_gen_qpubs IS NULL OR pg_catalog.jsonb_typeof(v_gen_qpubs) OPERATOR(pg_catalog.<>) 'array'
           OR pg_catalog.jsonb_array_length(v_gen_qpubs) OPERATOR(pg_catalog.<) 2
           OR pg_catalog.jsonb_array_length(v_gen_qpubs) OPERATOR(pg_catalog.>) 8 THEN
            RAISE EXCEPTION 'genesis_quorum_requires_between_two_and_eight_pubkeys' USING ERRCODE = 'check_violation';
        END IF;
        v_prev_qpub := NULL;
        v_qpubs_jcs := '[';
        FOR v_qpub_elem IN SELECT value FROM pg_catalog.jsonb_array_elements(v_gen_qpubs) LOOP
            IF pg_catalog.jsonb_typeof(v_qpub_elem) OPERATOR(pg_catalog.<>) 'string' THEN
                RAISE EXCEPTION 'genesis_quorum_pubkey_must_be_string' USING ERRCODE = 'check_violation';
            END IF;
            v_qpub_str := v_qpub_elem OPERATOR(pg_catalog.#>>) '{}';
            IF v_qpub_str !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'
               OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(v_qpub_str, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) v_qpub_str COLLATE "C"
               OR v_qpub_str COLLATE "C" OPERATOR(pg_catalog.=) v_gen_pub_b64 COLLATE "C"
               OR NOT tanpopo.ed25519_pubkey_is_canonical_non_torsion(pg_catalog.decode(v_qpub_str, 'base64')) THEN
                RAISE EXCEPTION 'invalid_or_overlapping_genesis_quorum_ed25519_pubkey' USING ERRCODE = 'check_violation';
            END IF;
            IF v_prev_qpub IS NOT NULL AND NOT (v_prev_qpub COLLATE "C" OPERATOR(pg_catalog.<) v_qpub_str COLLATE "C") THEN
                RAISE EXCEPTION 'genesis_quorum_pubkeys_not_strictly_sorted_ascii_unique' USING ERRCODE = 'check_violation';
            END IF;
            IF v_prev_qpub IS NOT NULL THEN
                v_qpubs_jcs := v_qpubs_jcs OPERATOR(pg_catalog.||) ',';
            END IF;
            v_qpubs_jcs := v_qpubs_jcs OPERATOR(pg_catalog.||) '"' OPERATOR(pg_catalog.||) v_qpub_str OPERATOR(pg_catalog.||) '"';
            v_prev_qpub := v_qpub_str;
        END LOOP;
        v_qpubs_jcs := v_qpubs_jcs OPERATOR(pg_catalog.||) ']';
        IF pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to(v_qpubs_jcs, 'UTF8')), 'hex') COLLATE "C" OPERATOR(pg_catalog.<>) v_gen_qset_sha COLLATE "C" THEN
            RAISE EXCEPTION 'genesis_quorum_pubkey_set_sha256_mismatch' USING ERRCODE = 'check_violation';
        END IF;
        v_payload_jcs := '{"ed25519_pubkey_b64":"' OPERATOR(pg_catalog.||) v_gen_pub_b64
            OPERATOR(pg_catalog.||) '","root_recovery_quorum_pubkey_set_sha256":"' OPERATOR(pg_catalog.||) v_gen_qset_sha
            OPERATOR(pg_catalog.||) '","root_recovery_quorum_pubkeys":' OPERATOR(pg_catalog.||) v_qpubs_jcs OPERATOR(pg_catalog.||) '}';
        IF pg_catalog.convert_to(p_payload_jcs_text, 'UTF8') OPERATOR(pg_catalog.<>) pg_catalog.convert_to(v_payload_jcs, 'UTF8') THEN
            RAISE EXCEPTION 'non_canonical_genesis_payload_jcs' USING ERRCODE = 'check_violation';
        END IF;
        v_unsigned_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":1,"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":' OPERATOR(pg_catalog.||) v_payload_jcs
            OPERATOR(pg_catalog.||) ',"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"SYSTEM","tombstone_kind":"WITNESS_GENESIS_ANCHOR","witness_seq":1}';
        v_domain_msg := pg_catalog.decode('74616e706f706f3a746f6d6273746f6e652d7769746e6573733a763100', 'hex')
            OPERATOR(pg_catalog.||) pg_catalog.convert_to(v_unsigned_jcs, 'UTF8');
        IF p_ed25519_sig_b64 IS NULL OR p_ed25519_sig_b64 !~ '^[A-Za-z0-9+/]{85}[AQgw]==$'
           OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(p_ed25519_sig_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) p_ed25519_sig_b64 COLLATE "C"
           OR NOT tanpopo.ed25519_verify_rfc8032(pg_catalog.decode(v_gen_pub_b64, 'base64'), v_domain_msg, pg_catalog.decode(p_ed25519_sig_b64, 'base64')) THEN
            RAISE EXCEPTION 'invalid_witness_genesis_ed25519_signature' USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_signed_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","ed25519_sig_b64":"' OPERATOR(pg_catalog.||) p_ed25519_sig_b64
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":1,"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":' OPERATOR(pg_catalog.||) v_payload_jcs
            OPERATOR(pg_catalog.||) ',"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"SYSTEM","tombstone_kind":"WITNESS_GENESIS_ANCHOR","witness_seq":1}';
        v_expected_entry_sha256 := pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to(v_signed_jcs, 'UTF8')), 'hex');
        IF p_entry_jcs_sha256 IS DISTINCT FROM v_expected_entry_sha256 THEN
            RAISE EXCEPTION 'witness_entry_jcs_sha256_mismatch' USING ERRCODE = 'check_violation';
        END IF;
        PERFORM pg_catalog.pg_advisory_xact_lock(7482910455182901::bigint);
        IF EXISTS (SELECT 1 FROM tanpopo.tombstone_witness_entries) THEN
            RAISE EXCEPTION 'witness_genesis_already_initialized' USING ERRCODE = 'unique_violation';
        END IF;
        INSERT INTO tanpopo.tombstone_witness_entries (
            witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms,
            tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation,
            payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state
        ) VALUES (
            1, p_instance_id, p_prev_entry_sha256, p_entry_jcs_sha256, p_occurred_at_ms,
            'WITNESS_GENESIS_ANCHOR', 'SYSTEM', NULL, 'SYSTEM', 1,
            v_payload_jcs::jsonb, p_ed25519_key_id, p_ed25519_sig_b64, 'PREPARED_PENDING_WITNESS'
        );
        RETURN QUERY SELECT 1::bigint, 2::bigint, p_entry_jcs_sha256, p_instance_id::varchar(64), p_ed25519_key_id::varchar(64), v_gen_pub_b64;
        RETURN;
    END IF;

    -- Non-Genesis System Kinds: Load Genesis & Active Key Lineage
    SELECT g.instance_id, g.payload_jcs_json OPERATOR(pg_catalog.->>) 'root_recovery_quorum_pubkey_set_sha256', g.payload_jcs_json OPERATOR(pg_catalog.->) 'root_recovery_quorum_pubkeys'
      INTO v_genesis_instance_id, v_genesis_quorum_sha, v_genesis_quorum_pubs
      FROM tanpopo.tombstone_witness_entries g
     WHERE g.witness_seq OPERATOR(pg_catalog.=) 1 AND g.tombstone_kind OPERATOR(pg_catalog.=) 'WITNESS_GENESIS_ANCHOR';
    IF NOT FOUND THEN
        RAISE EXCEPTION 'missing_or_invalid_witness_genesis_anchor' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    SELECT COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', k.ed25519_key_id),
           COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64', k.payload_jcs_json OPERATOR(pg_catalog.->>) 'ed25519_pubkey_b64', '')
      INTO v_active_key_id, v_active_pubkey_b64
      FROM tanpopo.tombstone_witness_entries k
     WHERE k.tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
     ORDER BY k.witness_seq DESC LIMIT 1;

    IF p_tombstone_kind OPERATOR(pg_catalog.=) 'MASTER_KEK_RETIRED' THEN
        IF p_target_id IS NULL OR p_new_key_pop_sig_b64 IS NOT NULL THEN
            RAISE EXCEPTION 'invalid_kek_retirement_witness_params' USING ERRCODE = 'check_violation';
        END IF;
        SELECT kr.state INTO v_kek_state FROM tanpopo.vault_kek_registry kr WHERE kr.kek_key_id OPERATOR(pg_catalog.=) p_target_id;
        IF NOT FOUND OR v_kek_state NOT IN ('DECRYPT_ONLY_REWRAPPING', 'RETIRED_SCRUBBED') THEN
            RAISE EXCEPTION 'kek_not_ready_for_retirement_witness' USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_kek_deps := tanpopo.tanpopo_count_kek_dependents(p_target_id);
        IF v_kek_deps OPERATOR(pg_catalog.>) 0 THEN
            RAISE EXCEPTION 'kek_still_has_active_dependents: %', v_kek_deps USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_expected_target_digest := 'hmac-sha256:' OPERATOR(pg_catalog.||) pg_catalog.encode(
            pg_catalog.sha256(pg_catalog.convert_to('tanpopo:witness:kek:v1:' OPERATOR(pg_catalog.||) v_genesis_instance_id OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) p_target_id, 'UTF8')),
            'hex'
        );
        IF p_target_ref_digest IS DISTINCT FROM v_expected_target_digest THEN
            RAISE EXCEPTION 'kek_target_ref_digest_mismatch' USING ERRCODE = 'check_violation';
        END IF;
        IF EXISTS (
            SELECT 1 FROM tanpopo.tombstone_witness_entries d
             WHERE d.tombstone_kind OPERATOR(pg_catalog.=) 'MASTER_KEK_RETIRED'
               AND d.org_id_digest OPERATOR(pg_catalog.=) 'SYSTEM'
               AND d.target_ref_digest OPERATOR(pg_catalog.=) p_target_ref_digest
               AND d.max_fenced_generation OPERATOR(pg_catalog.=) p_max_fenced_generation
        ) THEN
            RAISE EXCEPTION 'duplicate_tombstone_witness_target_replay' USING ERRCODE = 'unique_violation';
        END IF;
        v_payload_jcs := '{}';
    ELSIF p_tombstone_kind OPERATOR(pg_catalog.=) 'WITNESS_KEY_ROTATED' THEN
        IF p_target_ref_digest IS DISTINCT FROM 'SYSTEM' THEN
            RAISE EXCEPTION 'invalid_key_rotation_target_ref_digest' USING ERRCODE = 'check_violation';
        END IF;
    ELSIF p_tombstone_kind OPERATOR(pg_catalog.=) 'WITNESS_KEY_EMERGENCY_RECOVERY' THEN
        IF p_target_ref_digest IS DISTINCT FROM 'SYSTEM' OR p_change_request_id IS NULL OR NOT EXISTS (
            SELECT 1 FROM tanpopo.admin_change_requests c
             WHERE c.id OPERATOR(pg_catalog.=) p_change_request_id
               AND c.org_id IS NULL
               AND c.target_type OPERATOR(pg_catalog.=) 'WITNESS_SIGNING_KEY'
               AND c.state IN ('APPROVED_EXECUTING', 'APPROVED_APPLIED', 'EXECUTED')
               AND c.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
               AND c.approver_principal_id IS NOT NULL
               AND c.approver_principal_id OPERATOR(pg_catalog.<>) c.initiator_principal_id
               AND p_actor_principal_id IN (c.initiator_principal_id, c.approver_principal_id)
               AND EXISTS (
                   SELECT 1 FROM tanpopo.principals pri
                     JOIN tanpopo.role_bindings rbi ON rbi.principal_id OPERATOR(pg_catalog.=) pri.id
                    WHERE pri.id OPERATOR(pg_catalog.=) c.initiator_principal_id
                      AND pri.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND pri.org_id IS NULL AND pri.status OPERATOR(pg_catalog.=) 'ACTIVE'
                      AND rbi.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND rbi.role_name IN ('OPERATOR', 'SECURITY_REVIEWER')
               )
               AND EXISTS (
                   SELECT 1 FROM tanpopo.principals pra
                     JOIN tanpopo.role_bindings rba ON rba.principal_id OPERATOR(pg_catalog.=) pra.id
                    WHERE pra.id OPERATOR(pg_catalog.=) c.approver_principal_id
                      AND pra.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND pra.org_id IS NULL AND pra.status OPERATOR(pg_catalog.=) 'ACTIVE'
                      AND rba.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND rba.role_name IN ('OPERATOR', 'SECURITY_REVIEWER')
               )
        ) THEN
            RAISE EXCEPTION 'four_eyes_system_approval_required_for_emergency_witness_recovery'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
    ELSE
        RAISE EXCEPTION 'unsupported_system_tombstone_kind: %', p_tombstone_kind USING ERRCODE = 'insufficient_privilege';
    END IF;

    IF p_stage_mode OPERATOR(pg_catalog.=) 'PREPARE_SLOT' THEN
        PERFORM pg_catalog.pg_advisory_xact_lock(7482910455182901::bigint);
        SELECT w.witness_seq, w.entry_jcs_sha256 INTO v_head_seq, v_head_sha256
          FROM tanpopo.tombstone_witness_entries w ORDER BY w.witness_seq DESC LIMIT 1;
        RETURN QUERY SELECT 0::bigint, (v_head_seq OPERATOR(pg_catalog.+) 1), v_head_sha256, v_genesis_instance_id, v_active_key_id, v_active_pubkey_b64;
        RETURN;
    END IF;

    IF p_payload_jcs_text IS NULL OR pg_catalog.octet_length(pg_catalog.convert_to(p_payload_jcs_text, 'UTF8')) OPERATOR(pg_catalog.>) 4096 THEN
        RAISE EXCEPTION 'invalid_system_witness_payload_size' USING ERRCODE = 'check_violation';
    END IF;
    IF p_instance_id IS DISTINCT FROM v_genesis_instance_id OR p_witness_seq IS NULL OR p_witness_seq OPERATOR(pg_catalog.<) 2
       OR p_max_fenced_generation IS NULL OR p_max_fenced_generation OPERATOR(pg_catalog.<) 1
       OR p_prev_entry_sha256 IS NULL OR p_prev_entry_sha256 !~ '^[0-9a-f]{64}$'
       OR p_ed25519_sig_b64 IS NULL OR p_ed25519_sig_b64 !~ '^[A-Za-z0-9+/]{85}[AQgw]==$'
       OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(p_ed25519_sig_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) p_ed25519_sig_b64 COLLATE "C" THEN
        RAISE EXCEPTION 'invalid_system_witness_stage_fields' USING ERRCODE = 'check_violation';
    END IF;

    IF p_tombstone_kind OPERATOR(pg_catalog.=) 'MASTER_KEK_RETIRED' THEN
        IF pg_catalog.convert_to(p_payload_jcs_text, 'UTF8') OPERATOR(pg_catalog.<>) pg_catalog.convert_to('{}', 'UTF8') THEN
            RAISE EXCEPTION 'non_empty_or_non_canonical_kek_witness_payload_forbidden' USING ERRCODE = 'check_violation';
        END IF;
        IF p_ed25519_key_id IS DISTINCT FROM v_active_key_id THEN
            RAISE EXCEPTION 'untrusted_or_retired_witness_key_id: %', p_ed25519_key_id USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_unsigned_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
            OPERATOR(pg_catalog.||) ',"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":{},"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"' OPERATOR(pg_catalog.||) p_target_ref_digest
            OPERATOR(pg_catalog.||) '","tombstone_kind":"MASTER_KEK_RETIRED","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
        v_domain_msg := pg_catalog.decode('74616e706f706f3a746f6d6273746f6e652d7769746e6573733a763100', 'hex')
            OPERATOR(pg_catalog.||) pg_catalog.convert_to(v_unsigned_jcs, 'UTF8');
        IF NOT tanpopo.ed25519_verify_rfc8032(pg_catalog.decode(v_active_pubkey_b64, 'base64'), v_domain_msg, pg_catalog.decode(p_ed25519_sig_b64, 'base64')) THEN
            RAISE EXCEPTION 'invalid_witness_ed25519_signature' USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_signed_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","ed25519_sig_b64":"' OPERATOR(pg_catalog.||) p_ed25519_sig_b64
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
            OPERATOR(pg_catalog.||) ',"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":{},"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"' OPERATOR(pg_catalog.||) p_target_ref_digest
            OPERATOR(pg_catalog.||) '","tombstone_kind":"MASTER_KEK_RETIRED","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
    ELSIF p_tombstone_kind OPERATOR(pg_catalog.=) 'WITNESS_KEY_ROTATED' THEN
        IF p_ed25519_key_id IS DISTINCT FROM v_active_key_id THEN
            RAISE EXCEPTION 'untrusted_or_retired_witness_key_id: %', p_ed25519_key_id USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_payload_parsed := p_payload_jcs_text::jsonb;
        v_new_kid := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', '');
        v_new_pub_b64 := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64', '');
        IF v_new_kid !~ '^[A-Za-z0-9_.:-]+$'
           OR v_new_pub_b64 !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'
           OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(v_new_pub_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) v_new_pub_b64 COLLATE "C"
           OR NOT tanpopo.ed25519_pubkey_is_canonical_non_torsion(pg_catalog.decode(v_new_pub_b64, 'base64'))
           OR v_new_pub_b64 COLLATE "C" OPERATOR(pg_catalog.=) v_active_pubkey_b64 COLLATE "C"
           OR (v_genesis_quorum_pubs IS NOT NULL AND (v_genesis_quorum_pubs OPERATOR(pg_catalog.@>) pg_catalog.to_jsonb(v_new_pub_b64)))
           OR p_new_key_pop_sig_b64 IS NULL OR p_new_key_pop_sig_b64 !~ '^[A-Za-z0-9+/]{85}[AQgw]==$'
           OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(p_new_key_pop_sig_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) p_new_key_pop_sig_b64 COLLATE "C" THEN
            RAISE EXCEPTION 'invalid_witness_key_rotation_payload_or_pop_encoding' USING ERRCODE = 'check_violation';
        END IF;
        IF EXISTS (
            SELECT 1 FROM tanpopo.tombstone_witness_entries e
             WHERE e.ed25519_key_id OPERATOR(pg_catalog.=) v_new_kid
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id') OPERATOR(pg_catalog.=) v_new_kid
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'ed25519_pubkey_b64') OPERATOR(pg_catalog.=) v_new_pub_b64
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64') OPERATOR(pg_catalog.=) v_new_pub_b64
        ) THEN
            RAISE EXCEPTION 'witness_rotated_key_id_or_pubkey_reuse_forbidden' USING ERRCODE = 'integrity_constraint_violation';
        END IF;
        v_payload_jcs := '{"new_ed25519_key_id":"' OPERATOR(pg_catalog.||) v_new_kid
            OPERATOR(pg_catalog.||) '","new_ed25519_pubkey_b64":"' OPERATOR(pg_catalog.||) v_new_pub_b64 OPERATOR(pg_catalog.||) '"}';
        IF pg_catalog.convert_to(p_payload_jcs_text, 'UTF8') OPERATOR(pg_catalog.<>) pg_catalog.convert_to(v_payload_jcs, 'UTF8') THEN
            RAISE EXCEPTION 'non_canonical_key_rotation_payload_jcs' USING ERRCODE = 'check_violation';
        END IF;
        v_unsigned_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
            OPERATOR(pg_catalog.||) ',"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":' OPERATOR(pg_catalog.||) v_payload_jcs
            OPERATOR(pg_catalog.||) ',"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"SYSTEM","tombstone_kind":"WITNESS_KEY_ROTATED","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
        v_domain_msg := pg_catalog.decode('74616e706f706f3a746f6d6273746f6e652d7769746e6573733a763100', 'hex')
            OPERATOR(pg_catalog.||) pg_catalog.convert_to(v_unsigned_jcs, 'UTF8');
        IF NOT tanpopo.ed25519_verify_rfc8032(pg_catalog.decode(v_active_pubkey_b64, 'base64'), v_domain_msg, pg_catalog.decode(p_ed25519_sig_b64, 'base64')) THEN
            RAISE EXCEPTION 'invalid_witness_active_key_ed25519_signature' USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF NOT tanpopo.ed25519_verify_rfc8032(pg_catalog.decode(v_new_pub_b64, 'base64'), v_domain_msg, pg_catalog.decode(p_new_key_pop_sig_b64, 'base64')) THEN
            RAISE EXCEPTION 'invalid_witness_new_key_pop_ed25519_signature' USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_signed_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","ed25519_sig_b64":"' OPERATOR(pg_catalog.||) p_ed25519_sig_b64
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
            OPERATOR(pg_catalog.||) ',"new_key_pop_sig_b64":"' OPERATOR(pg_catalog.||) p_new_key_pop_sig_b64
            OPERATOR(pg_catalog.||) '","occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":' OPERATOR(pg_catalog.||) v_payload_jcs
            OPERATOR(pg_catalog.||) ',"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"SYSTEM","tombstone_kind":"WITNESS_KEY_ROTATED","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
    ELSE
        -- WITNESS_KEY_EMERGENCY_RECOVERY: 2..8 distinct COLLATE "C"-sorted Genesis-pinned Root Recovery Quorum Ed25519 cosignatures + new key PoP
        IF v_genesis_quorum_pubs IS NULL OR pg_catalog.jsonb_typeof(v_genesis_quorum_pubs) OPERATOR(pg_catalog.<>) 'array'
           OR pg_catalog.jsonb_array_length(v_genesis_quorum_pubs) OPERATOR(pg_catalog.<) 2
           OR pg_catalog.jsonb_array_length(v_genesis_quorum_pubs) OPERATOR(pg_catalog.>) 8 THEN
            RAISE EXCEPTION 'genesis_missing_or_invalid_quorum_pubkeys_for_emergency_recovery' USING ERRCODE = 'integrity_constraint_violation';
        END IF;
        SELECT '[' OPERATOR(pg_catalog.||) pg_catalog.string_agg('"' OPERATOR(pg_catalog.||) elem OPERATOR(pg_catalog.||) '"', ',' ORDER BY elem COLLATE "C" ASC) OPERATOR(pg_catalog.||) ']'
          INTO v_genesis_recomputed_qpubs
          FROM pg_catalog.jsonb_array_elements_text(v_genesis_quorum_pubs) AS elem;
        IF pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to(v_genesis_recomputed_qpubs, 'UTF8')), 'hex') COLLATE "C" OPERATOR(pg_catalog.<>) v_genesis_quorum_sha COLLATE "C" THEN
            RAISE EXCEPTION 'genesis_quorum_pubkey_set_sha256_integrity_mismatch' USING ERRCODE = 'integrity_constraint_violation';
        END IF;

        v_payload_parsed := p_payload_jcs_text::jsonb;
        v_comp_kid := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'compromised_key_id', '');
        v_new_kid := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', '');
        v_new_pub_b64 := COALESCE(v_payload_parsed OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64', '');
        v_qcosigs := v_payload_parsed OPERATOR(pg_catalog.->) 'quorum_cosignatures';
        IF v_comp_kid IS DISTINCT FROM v_active_key_id OR p_ed25519_key_id IS DISTINCT FROM v_active_key_id
           OR v_new_kid !~ '^[A-Za-z0-9_.:-]+$'
           OR v_new_pub_b64 !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'
           OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(v_new_pub_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) v_new_pub_b64 COLLATE "C"
           OR NOT tanpopo.ed25519_pubkey_is_canonical_non_torsion(pg_catalog.decode(v_new_pub_b64, 'base64'))
           OR v_new_pub_b64 COLLATE "C" OPERATOR(pg_catalog.=) v_active_pubkey_b64 COLLATE "C"
           OR (v_genesis_quorum_pubs OPERATOR(pg_catalog.@>) pg_catalog.to_jsonb(v_new_pub_b64))
           OR p_new_key_pop_sig_b64 IS NULL OR p_new_key_pop_sig_b64 !~ '^[A-Za-z0-9+/]{85}[AQgw]==$'
           OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(p_new_key_pop_sig_b64, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) p_new_key_pop_sig_b64 COLLATE "C"
           OR v_qcosigs IS NULL OR pg_catalog.jsonb_typeof(v_qcosigs) OPERATOR(pg_catalog.<>) 'array'
           OR pg_catalog.jsonb_array_length(v_qcosigs) OPERATOR(pg_catalog.<) 2
           OR pg_catalog.jsonb_array_length(v_qcosigs) OPERATOR(pg_catalog.>) 8 THEN
            RAISE EXCEPTION 'invalid_emergency_recovery_payload_or_quorum_count' USING ERRCODE = 'check_violation';
        END IF;
        IF EXISTS (
            SELECT 1 FROM tanpopo.tombstone_witness_entries e
             WHERE e.ed25519_key_id OPERATOR(pg_catalog.=) v_new_kid
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id') OPERATOR(pg_catalog.=) v_new_kid
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'ed25519_pubkey_b64') OPERATOR(pg_catalog.=) v_new_pub_b64
                OR (e.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_pubkey_b64') OPERATOR(pg_catalog.=) v_new_pub_b64
        ) THEN
            RAISE EXCEPTION 'witness_recovery_key_id_or_pubkey_reuse_forbidden' USING ERRCODE = 'integrity_constraint_violation';
        END IF;

        v_prev_cosig_pub := NULL;
        v_qcosigs_jcs := '[';
        FOR v_cosig_elem IN SELECT value FROM pg_catalog.jsonb_array_elements(v_qcosigs) LOOP
            IF pg_catalog.jsonb_typeof(v_cosig_elem) OPERATOR(pg_catalog.<>) 'object' THEN
                RAISE EXCEPTION 'invalid_emergency_quorum_cosignature_object' USING ERRCODE = 'check_violation';
            END IF;
            v_cosig_pub := COALESCE(v_cosig_elem OPERATOR(pg_catalog.->>) 'pubkey_b64', '');
            v_cosig_sig := COALESCE(v_cosig_elem OPERATOR(pg_catalog.->>) 'sig_b64', '');
            IF v_cosig_pub !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'
               OR v_cosig_sig !~ '^[A-Za-z0-9+/]{85}[AQgw]==$'
               OR pg_catalog.translate(pg_catalog.encode(pg_catalog.decode(v_cosig_sig, 'base64'), 'base64'), E'\n\r', '') COLLATE "C" OPERATOR(pg_catalog.<>) v_cosig_sig COLLATE "C"
               OR NOT (v_genesis_quorum_pubs OPERATOR(pg_catalog.@>) pg_catalog.to_jsonb(v_cosig_pub)) THEN
                RAISE EXCEPTION 'invalid_emergency_quorum_ed25519_cosignature' USING ERRCODE = 'insufficient_privilege';
            END IF;
            IF v_prev_cosig_pub IS NOT NULL AND NOT (v_prev_cosig_pub COLLATE "C" OPERATOR(pg_catalog.<) v_cosig_pub COLLATE "C") THEN
                RAISE EXCEPTION 'emergency_quorum_cosignatures_not_strictly_sorted_ascii_unique' USING ERRCODE = 'check_violation';
            END IF;
            IF NOT tanpopo.ed25519_verify_rfc8032(
                pg_catalog.decode(v_cosig_pub, 'base64'),
                pg_catalog.decode('74616e706f706f3a746f6d6273746f6e652d7769746e6573732d71756f72756d3a763100', 'hex')
                    OPERATOR(pg_catalog.||) pg_catalog.convert_to(
                        p_instance_id OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) p_witness_seq::text
                        OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) p_prev_entry_sha256
                        OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) v_comp_kid
                        OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) v_new_kid
                        OPERATOR(pg_catalog.||) ':' OPERATOR(pg_catalog.||) v_new_pub_b64,
                        'UTF8'
                    ),
                pg_catalog.decode(v_cosig_sig, 'base64')
            ) THEN
                RAISE EXCEPTION 'invalid_emergency_quorum_ed25519_cosignature' USING ERRCODE = 'insufficient_privilege';
            END IF;
            IF v_prev_cosig_pub IS NOT NULL THEN
                v_qcosigs_jcs := v_qcosigs_jcs OPERATOR(pg_catalog.||) ',';
            END IF;
            v_qcosigs_jcs := v_qcosigs_jcs OPERATOR(pg_catalog.||) '{"pubkey_b64":"' OPERATOR(pg_catalog.||) v_cosig_pub OPERATOR(pg_catalog.||) '","sig_b64":"' OPERATOR(pg_catalog.||) v_cosig_sig OPERATOR(pg_catalog.||) '"}';
            v_valid_quorum_signers := pg_catalog.array_append(v_valid_quorum_signers, v_cosig_pub);
            v_prev_cosig_pub := v_cosig_pub;
        END LOOP;
        v_qcosigs_jcs := v_qcosigs_jcs OPERATOR(pg_catalog.||) ']';

        v_payload_jcs := '{"compromised_key_id":"' OPERATOR(pg_catalog.||) v_comp_kid
            OPERATOR(pg_catalog.||) '","new_ed25519_key_id":"' OPERATOR(pg_catalog.||) v_new_kid
            OPERATOR(pg_catalog.||) '","new_ed25519_pubkey_b64":"' OPERATOR(pg_catalog.||) v_new_pub_b64
            OPERATOR(pg_catalog.||) '","quorum_cosignatures":' OPERATOR(pg_catalog.||) v_qcosigs_jcs OPERATOR(pg_catalog.||) '}';
        IF pg_catalog.convert_to(p_payload_jcs_text, 'UTF8') OPERATOR(pg_catalog.<>) pg_catalog.convert_to(v_payload_jcs, 'UTF8') THEN
            RAISE EXCEPTION 'non_canonical_emergency_recovery_payload_jcs' USING ERRCODE = 'check_violation';
        END IF;
        v_unsigned_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
            OPERATOR(pg_catalog.||) ',"occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":' OPERATOR(pg_catalog.||) v_payload_jcs
            OPERATOR(pg_catalog.||) ',"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"SYSTEM","tombstone_kind":"WITNESS_KEY_EMERGENCY_RECOVERY","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
        v_domain_msg := pg_catalog.decode('74616e706f706f3a746f6d6273746f6e652d7769746e6573733a763100', 'hex')
            OPERATOR(pg_catalog.||) pg_catalog.convert_to(v_unsigned_jcs, 'UTF8');
        IF pg_catalog.array_length(v_valid_quorum_signers, 1) OPERATOR(pg_catalog.<) 2
           OR NOT tanpopo.ed25519_verify_rfc8032(pg_catalog.decode(v_valid_quorum_signers[1], 'base64'), v_domain_msg, pg_catalog.decode(p_ed25519_sig_b64, 'base64'))
           OR NOT tanpopo.ed25519_verify_rfc8032(pg_catalog.decode(v_new_pub_b64, 'base64'), v_domain_msg, pg_catalog.decode(p_new_key_pop_sig_b64, 'base64')) THEN
            RAISE EXCEPTION 'invalid_emergency_recovery_ed25519_signature_or_pop' USING ERRCODE = 'insufficient_privilege';
        END IF;
        v_signed_jcs := '{"ed25519_key_id":"' OPERATOR(pg_catalog.||) p_ed25519_key_id
            OPERATOR(pg_catalog.||) '","ed25519_sig_b64":"' OPERATOR(pg_catalog.||) p_ed25519_sig_b64
            OPERATOR(pg_catalog.||) '","instance_id":"' OPERATOR(pg_catalog.||) p_instance_id
            OPERATOR(pg_catalog.||) '","max_fenced_generation":' OPERATOR(pg_catalog.||) p_max_fenced_generation::text
            OPERATOR(pg_catalog.||) ',"new_key_pop_sig_b64":"' OPERATOR(pg_catalog.||) p_new_key_pop_sig_b64
            OPERATOR(pg_catalog.||) '","occurred_at_ms":' OPERATOR(pg_catalog.||) p_occurred_at_ms::text
            OPERATOR(pg_catalog.||) ',"org_id_digest":"SYSTEM","payload_jcs":' OPERATOR(pg_catalog.||) v_payload_jcs
            OPERATOR(pg_catalog.||) ',"prev_entry_sha256":"' OPERATOR(pg_catalog.||) p_prev_entry_sha256
            OPERATOR(pg_catalog.||) '","project_id_digest":null,"target_ref_digest":"SYSTEM","tombstone_kind":"WITNESS_KEY_EMERGENCY_RECOVERY","witness_seq":' OPERATOR(pg_catalog.||) p_witness_seq::text OPERATOR(pg_catalog.||) '}';
    END IF;

    v_expected_entry_sha256 := pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to(v_signed_jcs, 'UTF8')), 'hex');
    IF p_entry_jcs_sha256 IS DISTINCT FROM v_expected_entry_sha256 THEN
        RAISE EXCEPTION 'witness_entry_jcs_sha256_mismatch' USING ERRCODE = 'check_violation';
    END IF;

    PERFORM pg_catalog.pg_advisory_xact_lock(7482910455182901::bigint);
    SELECT COALESCE(k.payload_jcs_json OPERATOR(pg_catalog.->>) 'new_ed25519_key_id', k.ed25519_key_id)
      INTO v_locked_key_id
      FROM tanpopo.tombstone_witness_entries k
     WHERE k.tombstone_kind IN ('WITNESS_GENESIS_ANCHOR', 'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY')
     ORDER BY k.witness_seq DESC LIMIT 1;
    IF p_ed25519_key_id IS DISTINCT FROM v_locked_key_id THEN
        RAISE EXCEPTION 'untrusted_or_retired_witness_key_id: %', p_ed25519_key_id USING ERRCODE = 'insufficient_privilege';
    END IF;
    SELECT w.witness_seq, w.entry_jcs_sha256, w.occurred_at_ms
      INTO v_head_seq, v_head_sha256, v_head_occ_ms
      FROM tanpopo.tombstone_witness_entries w ORDER BY w.witness_seq DESC LIMIT 1;
    IF p_witness_seq OPERATOR(pg_catalog.<>) (v_head_seq OPERATOR(pg_catalog.+) 1) THEN
        RAISE EXCEPTION 'witness_sequence_gap_or_fork: expected %, got %', (v_head_seq + 1), p_witness_seq USING ERRCODE = 'serialization_failure';
    END IF;
    IF p_prev_entry_sha256 IS DISTINCT FROM v_head_sha256 THEN
        RAISE EXCEPTION 'witness_prev_entry_sha256_chain_mismatch' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF p_occurred_at_ms OPERATOR(pg_catalog.<) (v_head_occ_ms OPERATOR(pg_catalog.-) 60000) THEN
        RAISE EXCEPTION 'witness_occurred_at_ms_monotonic_regression' USING ERRCODE = 'check_violation';
    END IF;
    INSERT INTO tanpopo.tombstone_witness_entries (
        witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms,
        tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation,
        payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state
    ) VALUES (
        p_witness_seq, p_instance_id, p_prev_entry_sha256, p_entry_jcs_sha256, p_occurred_at_ms,
        p_tombstone_kind, 'SYSTEM', NULL, p_target_ref_digest, p_max_fenced_generation,
        v_payload_jcs::jsonb, p_ed25519_key_id, p_ed25519_sig_b64, p_new_key_pop_sig_b64, 'PREPARED_PENDING_WITNESS'
    );
    RETURN QUERY SELECT p_witness_seq, (p_witness_seq OPERATOR(pg_catalog.+) 1), p_entry_jcs_sha256, v_genesis_instance_id,
        COALESCE(v_new_kid, v_active_key_id)::varchar(64), COALESCE(v_new_pub_b64, v_active_pubkey_b64);
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_stage_system_tombstone_witness(VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT, TEXT) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_stage_system_tombstone_witness(VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT, TEXT)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_stage_system_tombstone_witness(VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT, TEXT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_stage_system_tombstone_witness(VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT, TEXT) TO tanpopo_cp_ops_app;

-- [Definer 16/16] Step-3 Row-Scoped Tombstone Witness Sync Finalizer (AUDIT-P5-01: Authoritative DB Clock; 0 Global Witness Lock)
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(
    p_caller_auth_kind VARCHAR,
    p_caller_raw_token TEXT,
    p_witness_seq BIGINT,
    p_entry_jcs_sha256 VARCHAR,
    p_external_witness_uri TEXT,
    p_witness_synced_at_ms BIGINT
)
RETURNS BOOLEAN
LANGUAGE plpgsql
SECURITY DEFINER
STRICT
PARALLEL RESTRICTED
SET search_path = pg_catalog, pg_temp
SET lock_timeout = '2000ms'
SET statement_timeout = '5000ms'
AS $$
DECLARE
    v_db_now_ms BIGINT := tanpopo.db_unix_now_ms();
    v_token_sha256 BYTEA;
    v_guc_org VARCHAR(40);
    v_authed_org VARCHAR(40);
    v_expected_org_dig VARCHAR(80);
    v_row_org_dig VARCHAR(80);
    v_row_sha VARCHAR(64);
    v_row_state VARCHAR(32);
    v_row_uri TEXT;
    v_row_occ BIGINT;
BEGIN
    IF pg_catalog.octet_length(pg_catalog.convert_to(p_caller_raw_token, 'UTF8')) OPERATOR(pg_catalog.<) 32
       OR pg_catalog.octet_length(pg_catalog.convert_to(p_caller_raw_token, 'UTF8')) OPERATOR(pg_catalog.>) 512
       OR p_external_witness_uri !~ '^(s3|gs|azblob|file|https)://[^[:space:]]+$' THEN
        RAISE EXCEPTION 'invalid_witness_finalize_token_or_uri' USING ERRCODE = 'check_violation';
    END IF;
    IF p_witness_synced_at_ms OPERATOR(pg_catalog.<) (v_db_now_ms OPERATOR(pg_catalog.-) 300000)
       OR p_witness_synced_at_ms OPERATOR(pg_catalog.>) (v_db_now_ms OPERATOR(pg_catalog.+) 60000) THEN
        RAISE EXCEPTION 'witness_synced_at_ms_outside_authoritative_db_skew_window' USING ERRCODE = 'check_violation';
    END IF;
    v_token_sha256 := pg_catalog.sha256(pg_catalog.convert_to(p_caller_raw_token, 'UTF8'));
    IF SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_cp_ops_app' THEN
        IF COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.<>) ''
           OR COALESCE(pg_catalog.current_setting('app.system_principal_tx', true), '') OPERATOR(pg_catalog.<>) 'on'
           OR p_caller_auth_kind OPERATOR(pg_catalog.<>) 'ADMIN_SESSION'
           OR NOT EXISTS (
               SELECT 1 FROM tanpopo.admin_sessions s
                WHERE s.session_token_sha256 OPERATOR(pg_catalog.=) v_token_sha256
                  AND s.scope_kind OPERATOR(pg_catalog.=) 'SYSTEM'
                  AND s.org_id IS NULL AND s.revoked_at_ms IS NULL AND s.mfa_verified IS TRUE
                  AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
                  AND s.idle_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
           ) THEN
            RAISE EXCEPTION 'unauthorized_ops_witness_finalize' USING ERRCODE = 'insufficient_privilege';
        END IF;
    ELSIF SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_cp_tenant_app' THEN
        v_guc_org := COALESCE(pg_catalog.current_setting('app.current_org_id', true), '');
        IF v_guc_org OPERATOR(pg_catalog.=) '' THEN
            RAISE EXCEPTION 'active_tenant_tx_required_for_witness_finalize' USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF p_caller_auth_kind OPERATOR(pg_catalog.=) 'ADMIN_SESSION' THEN
            SELECT s.org_id INTO v_authed_org FROM tanpopo.admin_sessions s
             WHERE s.session_token_sha256 OPERATOR(pg_catalog.=) v_token_sha256
               AND s.scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND s.revoked_at_ms IS NULL
               AND s.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms
               AND s.idle_expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms;
        ELSIF p_caller_auth_kind OPERATOR(pg_catalog.=) 'ADMIN_API_TOKEN' THEN
            SELECT t.org_id INTO v_authed_org FROM tanpopo.admin_api_tokens t
             WHERE t.token_sha256 OPERATOR(pg_catalog.=) v_token_sha256
               AND t.scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND t.state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE')
               AND t.revoked_at_ms IS NULL AND t.expires_at_ms OPERATOR(pg_catalog.>) v_db_now_ms;
        ELSE
            RAISE EXCEPTION 'invalid_caller_auth_kind' USING ERRCODE = 'invalid_parameter_value';
        END IF;
        IF v_authed_org IS NULL THEN
            RAISE EXCEPTION 'caller_credential_preimage_invalid_or_expired' USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF v_authed_org IS DISTINCT FROM v_guc_org THEN
            RAISE EXCEPTION 'caller_credential_org_or_principal_spoof_detected' USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT o.witness_org_digest INTO v_expected_org_dig FROM tanpopo.organizations o WHERE o.id OPERATOR(pg_catalog.=) v_guc_org;
    ELSE
        RAISE EXCEPTION 'unauthorized_witness_finalize_role' USING ERRCODE = 'insufficient_privilege';
    END IF;

    SELECT w.org_id_digest, w.entry_jcs_sha256, w.state, w.external_witness_uri, w.occurred_at_ms
      INTO v_row_org_dig, v_row_sha, v_row_state, v_row_uri, v_row_occ
      FROM tanpopo.tombstone_witness_entries w
     WHERE w.witness_seq OPERATOR(pg_catalog.=) p_witness_seq;
    IF NOT FOUND OR (SESSION_USER OPERATOR(pg_catalog.=) 'tanpopo_cp_tenant_app' AND v_row_org_dig IS DISTINCT FROM v_expected_org_dig) THEN
        RAISE EXCEPTION 'witness_entry_not_found_or_cross_tenant_forbidden' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF v_row_sha IS DISTINCT FROM p_entry_jcs_sha256 OR p_witness_synced_at_ms OPERATOR(pg_catalog.<) v_row_occ THEN
        RAISE EXCEPTION 'witness_finalize_hash_or_timestamp_mismatch' USING ERRCODE = 'check_violation';
    END IF;
    IF v_row_state OPERATOR(pg_catalog.=) 'APPLIED_AND_SYNCED' THEN
        IF v_row_uri IS DISTINCT FROM p_external_witness_uri THEN
            RAISE EXCEPTION 'tombstone_witness_immutable_update_prohibited' USING ERRCODE = 'integrity_constraint_violation';
        END IF;
        RETURN TRUE;
    END IF;
    UPDATE tanpopo.tombstone_witness_entries
       SET state = 'APPLIED_AND_SYNCED',
           external_witness_uri = p_external_witness_uri,
           witness_synced_at_ms = p_witness_synced_at_ms
     WHERE witness_seq OPERATOR(pg_catalog.=) p_witness_seq;
    RETURN TRUE;
END;
$$;
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT) OWNER TO tanpopo_definer';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT)';
END;
END $tanpopo_owner$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT) TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

RESET check_function_bodies;


-- ARCH-011 hot-path indexes (CONCURRENTLY => -- tanpopo:no-tx).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_encryption_keys_kek_id ON org_encryption_keys (kek_key_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_provider_connections_org_adapter ON provider_connections (org_id, adapter_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_ext_policies_pkg_pinned ON org_extension_policies (package_id, org_id, pinned_installation_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_killswitches_org_active_time ON emergency_kill_switches (org_id, active, triggered_at_ms DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_role_bindings_org_scope_role ON role_bindings (org_id, scope_type, scope_id, role_name);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_admin_change_requests_principals ON admin_change_requests (initiator_principal_id, approver_principal_id);
CREATE INDEX IF NOT EXISTS idx_audit_chain_target_time ON audit_events (chain_key, target_type, target_id, created_at_ms DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_extension_installations_state ON extension_installations (state);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_extension_policies_org_enabled ON org_extension_policies (org_id, enabled);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_provider_connections_org_state ON provider_connections (org_id, state);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_connection_secret_bindings_cred ON connection_secret_bindings (org_id, credential_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_model_deployments_org_conn ON model_deployments (org_id, connection_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_model_deployments_org_model ON model_deployments (org_id, logical_model_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_idempotency_records_expires ON idempotency_records (expires_at_ms);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_policies_scope ON policies (org_id, scope_type, scope_id, policy_type, enabled);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_route_targets_order ON route_targets (org_id, route_id, priority_order, deployment_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_response_cache_entries_expires ON response_cache_entries (org_id, project_id, expires_at_ms);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_endpoints_org_project ON agent_endpoints (org_id, project_id, status, agent_slug);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_a2a_tasks_org_project_state ON a2a_tasks (org_id, project_id, state, created_at_ms);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_vault_pending_shred_cleanups_org ON vault_pending_shred_cleanups (org_id, shred_epoch);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_vault_shred_requests_scope ON vault_shred_requests (org_id, scope_key, status);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_member_enrollment_principal ON member_enrollment_tokens (org_id, principal_id, created_at_ms DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_vkeys_env_active ON virtual_keys (org_id, project_id, env_id) WHERE state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID');
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_vkeys_expiry_reaper ON virtual_keys (expires_at_ms, org_id) WHERE expires_at_ms IS NOT NULL AND state NOT IN ('EXPIRED', 'REVOKED', 'PURGED_METADATA_RETAINED');
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_vkeys_grace_expiry_reaper ON virtual_keys (grace_expires_at_ms, org_id) WHERE previous_key_hash IS NOT NULL AND grace_expires_at_ms IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_oauth_sessions_pending_expiry ON oauth_authorization_sessions (org_id, principal_id, expires_at_ms) WHERE session_status = 'PENDING';
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_oauth_token_states_refresh ON oauth_token_states (state, access_expires_at_ms) WHERE state IN ('TOKEN_VALID', 'REFRESH_GRACE_DEGRADED');
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_extension_revocation_actions_pending ON extension_revocation_actions (created_at_ms) WHERE completed_at_ms IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ledgers_scope_active ON budget_ledgers (org_id, scope_type, scope_id, period_start_ms, period_end_ms);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_rsv_orphan_lease ON budget_reservations (lease_expires_at_ms, org_id) WHERE state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING');
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_rsv_ledgers_ledger ON budget_reservation_ledgers (org_id, ledger_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_hold_checkpoints_updated ON valkey_hold_checkpoints (org_id, ledger_id, updated_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_chargeback ON usage_settlements (org_id, project_id, usage_accuracy, settled_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_reservation ON usage_settlements (org_id, reservation_id) WHERE reservation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_settlements_rollup ON usage_settlements (settled_at_ms, org_id, project_id, env_id, virtual_key_id);
CREATE INDEX IF NOT EXISTS idx_traces_project_time ON request_traces_meta (org_id, project_id, env_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_traces_error_lookup ON request_traces_meta (org_id, canonical_error_code, created_at_ms DESC) WHERE canonical_error_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_ext ON request_traces_meta (extension_installation_id, created_at_ms DESC) WHERE extension_installation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_conn ON request_traces_meta (org_id, connection_id, created_at_ms DESC) WHERE connection_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_debug_blobs_ttl ON debug_payload_blobs (expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_audit_org_time ON audit_events (chain_key, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_audit_target_time ON audit_events (target_type, target_id, created_at_ms DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_webhook_deliveries_queue ON webhook_deliveries (status, next_attempt_at_ms) WHERE status IN ('PENDING', 'RETRY_SCHEDULED', 'RETRY_BACKOFF');
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_config_changelog_org_epoch ON config_changelog (org_id, config_epoch DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cluster_nodes_heartbeat ON cluster_nodes (last_heartbeat_ms DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_provider_connections_adapter_active ON provider_connections (adapter_id) WHERE state <> 'DELETED';
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_model_deployments_model_active ON model_deployments (logical_model_id) WHERE state <> 'DELETED';
