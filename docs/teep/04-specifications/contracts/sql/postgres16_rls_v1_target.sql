-- =============================================================================
-- Tanpopo AI Gateway v1.0.0 (SCEN-E) — Canonical PostgreSQL 16+ FORCE RLS Target Schema
-- Mission      : TEEP-04 — Comprehensive Specification Engineering
-- Reconciled   : SPEC-RECON-01..05, ADR-CAND-08, ADR-CAND-12, ADR-CAND-22..27 (DEC-100)
-- Dialect      : PostgreSQL 16+ (pgx/v5, SCHEMA tanpopo, 5-Role Separation)
-- Base Tables  : Exact 129 Canonical Domain Tables (57 RC9 + 72 SCEN-E)
--                (Child monthly & _default partitions have relispartition = true)
-- Monetary Law : NUMERIC(38,0) *_picos + pg_catalog.div / pg_catalog.mod floor projection;
--                0 fractional SQL division, 0 SQL ROUND(), 0 IEEE-754 floats (SPEC-RECON-02..03).
-- =============================================================================

-- -----------------------------------------------------------------------------
-- 1. Five-Role Least-Privilege Topology (ADR-CAND-12 §4.1)
--    1) tanpopo_migrator      : DDL owner only (NOBYPASSRLS NOINHERIT; offline at serve time)
--    2) tanpopo_definer       : NOLOGIN BYPASSRLS NOINHERIT (0 role members!)
--    3) tanpopo_dp_app        : Data-Plane runtime pool (NOBYPASSRLS NOINHERIT)
--    4) tanpopo_cp_tenant_app : Control-Plane tenant/auth pool (NOBYPASSRLS NOINHERIT)
--    5) tanpopo_cp_ops_app    : Control-Plane MFA-verified SYSTEM operator pool (NOBYPASSRLS NOINHERIT)
-- -----------------------------------------------------------------------------
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_migrator') THEN
        CREATE ROLE tanpopo_migrator LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    ELSE
        ALTER ROLE tanpopo_migrator LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_definer') THEN
        CREATE ROLE tanpopo_definer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS;
    ELSE
        ALTER ROLE tanpopo_definer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_dp_app') THEN
        CREATE ROLE tanpopo_dp_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    ELSE
        ALTER ROLE tanpopo_dp_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    END IF;
    ALTER ROLE tanpopo_dp_app SET lock_timeout = '2000ms';
    ALTER ROLE tanpopo_dp_app SET idle_in_transaction_session_timeout = '15000ms';
    ALTER ROLE tanpopo_dp_app SET statement_timeout = '30000ms';

    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_cp_tenant_app') THEN
        CREATE ROLE tanpopo_cp_tenant_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    ELSE
        ALTER ROLE tanpopo_cp_tenant_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    END IF;
    ALTER ROLE tanpopo_cp_tenant_app SET lock_timeout = '2000ms';
    ALTER ROLE tanpopo_cp_tenant_app SET idle_in_transaction_session_timeout = '15000ms';
    ALTER ROLE tanpopo_cp_tenant_app SET statement_timeout = '30000ms';

    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'tanpopo_cp_ops_app') THEN
        CREATE ROLE tanpopo_cp_ops_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    ELSE
        ALTER ROLE tanpopo_cp_ops_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS;
    END IF;
    ALTER ROLE tanpopo_cp_ops_app SET lock_timeout = '2000ms';
    ALTER ROLE tanpopo_cp_ops_app SET idle_in_transaction_session_timeout = '15000ms';
    ALTER ROLE tanpopo_cp_ops_app SET statement_timeout = '30000ms';

    EXECUTE pg_catalog.format('REVOKE TEMP ON DATABASE %I FROM PUBLIC', pg_catalog.current_database());
END
$$;

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA IF NOT EXISTS tanpopo AUTHORIZATION tanpopo_migrator;
REVOKE ALL ON SCHEMA tanpopo FROM PUBLIC;
GRANT USAGE ON SCHEMA tanpopo TO tanpopo_migrator, tanpopo_definer, tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;
SET search_path = tanpopo, pg_catalog;

-- -----------------------------------------------------------------------------
-- 2. SPEC-RECON-02 & SPEC-RECON-03 Exact Integer Monetary Helper Functions
--    (SECURITY INVOKER, owned by tanpopo_migrator — never uses fractional '/' or ROUND())
-- -----------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION tanpopo.pico_floor_micros_safe(p NUMERIC)
RETURNS BIGINT
LANGUAGE sql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
    SELECT CASE WHEN p OPERATOR(pg_catalog.<=) 9223372036854775807999999::numeric
                THEN pg_catalog.div(p, 1000000::numeric)::bigint
                ELSE NULL
           END;
$$;
ALTER FUNCTION tanpopo.pico_floor_micros_safe(NUMERIC) OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.pico_floor_micros_safe(NUMERIC) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.pico_floor_micros_safe(NUMERIC) TO tanpopo_migrator, tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

CREATE OR REPLACE FUNCTION tanpopo.pico_mod_rem(p NUMERIC)
RETURNS INTEGER
LANGUAGE sql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog, pg_temp
AS $$
    SELECT pg_catalog.mod(p, 1000000::numeric)::integer;
$$;
ALTER FUNCTION tanpopo.pico_mod_rem(NUMERIC) OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.pico_mod_rem(NUMERIC) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.pico_mod_rem(NUMERIC) TO tanpopo_migrator, tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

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
ALTER FUNCTION tanpopo.db_unix_now_ms() OWNER TO tanpopo_migrator;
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
ALTER FUNCTION tanpopo.ed25519_modp_pow(NUMERIC, NUMERIC, NUMERIC) OWNER TO tanpopo_migrator;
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
ALTER FUNCTION tanpopo.ed25519_decompress_point(BYTEA) OWNER TO tanpopo_migrator;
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
ALTER FUNCTION tanpopo.ed25519_scalar_mult_inline(NUMERIC, NUMERIC, NUMERIC, NUMERIC, NUMERIC) OWNER TO tanpopo_migrator;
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
ALTER FUNCTION tanpopo.ed25519_pubkey_is_canonical_non_torsion(BYTEA) OWNER TO tanpopo_migrator;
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
ALTER FUNCTION tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA) OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.ed25519_verify_rfc8032(BYTEA, BYTEA, BYTEA) TO tanpopo_migrator, tanpopo_definer;

-- -----------------------------------------------------------------------------
-- 3. Shared Immutability & Master KEK Wrapping Guard Trigger Functions
-- -----------------------------------------------------------------------------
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
ALTER FUNCTION tanpopo.tanpopo_prevent_immutable_mutation() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_prevent_immutable_mutation() FROM PUBLIC;

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_kek_active_for_wrapping()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM tanpopo.vault_kek_registry k
        WHERE k.kek_key_id OPERATOR(pg_catalog.=) NEW.kek_key_id
          AND k.state OPERATOR(pg_catalog.=) 'ACTIVE_PRIMARY'
    ) THEN
        RAISE EXCEPTION 'kek_not_active_for_wrapping: %', NEW.kek_key_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
ALTER FUNCTION tanpopo.tanpopo_enforce_kek_active_for_wrapping() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_kek_active_for_wrapping() FROM PUBLIC;

-- -----------------------------------------------------------------------------
-- 4. Exact 129 Canonical Base Tables in SCHEMA tanpopo
-- -----------------------------------------------------------------------------

-- [001/129] (G1 | SCEN-E | RLS=ENT_ROOT) tanpopo.enterprises — Optional top-level Enterprise umbrella governing multiple Organizations (DOM-10, FEAT-066, LC-10)
CREATE TABLE tanpopo.enterprises (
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
ALTER TABLE tanpopo.enterprises OWNER TO tanpopo_migrator;

-- [002/129] (G1 | RC9 | RLS=ORG_ROOT) tanpopo.organizations — Root tenant isolation boundary (RC9 0001 + SCEN-E LC-10, FEAT-039, FEAT-051, FEAT-066, FEAT-074)
CREATE TABLE tanpopo.organizations (
    id                                   VARCHAR(40) NOT NULL,
    enterprise_id                        VARCHAR(40),
    slug                                 VARCHAR(64) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    status                               VARCHAR(40) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED', 'DELETING', 'PENDING_ERASURE')),
    default_data_region                  VARCHAR(32),
    min_plugin_trust                     VARCHAR(40) NOT NULL DEFAULT 'ANY_APPROVED' CHECK (min_plugin_trust IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED', 'OFFICIAL_ONLY', 'VERIFIED_OR_ENTERPRISE_SIGNED', 'VERIFIED_ONLY', 'ANY_APPROVED')),
    require_four_eyes_approval           BOOLEAN NOT NULL DEFAULT FALSE,
    billing_timezone                     VARCHAR(64) NOT NULL DEFAULT 'UTC',
    deletion_protection                  BOOLEAN NOT NULL DEFAULT FALSE,
    compliance_profile                   VARCHAR(32) NOT NULL DEFAULT 'STANDARD' CHECK (compliance_profile IN ('STANDARD', 'EU_AI_ACT_HIGH_RISK', 'HIPAA_COVERED', 'REGULATED_FINANCIAL')),
    retention_config_json                JSONB NOT NULL DEFAULT '{}'::jsonb,
    license_policy_json                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    witness_org_digest                   VARCHAR(80) NOT NULL CHECK (witness_org_digest ~ '^hmac-sha256:[0-9a-f]{64}$'),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (slug),
    UNIQUE (witness_org_digest),
    FOREIGN KEY (enterprise_id) REFERENCES tanpopo.enterprises(id) ON DELETE SET NULL
);
ALTER TABLE tanpopo.organizations OWNER TO tanpopo_migrator;

-- [003/129] (G1 | SCEN-E | RLS=TENANT) tanpopo.org_units — Nested organizational units with materialized ancestor path <= depth 6 (DOM-10, FEAT-066, LC-10)
CREATE TABLE tanpopo.org_units (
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
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, parent_org_unit_id) REFERENCES tanpopo.org_units(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.org_units OWNER TO tanpopo_migrator;

-- [004/129] (G1 | RC9 | RLS=TENANT) tanpopo.projects — Project workspace boundary under Organization / OrgUnit (RC9 0001 + SCEN-E FEAT-066, FEAT-130)
CREATE TABLE tanpopo.projects (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    org_unit_id                          VARCHAR(40),
    slug                                 VARCHAR(64) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    status                               VARCHAR(40) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('PROVISIONING', 'ACTIVE', 'SUSPENDED', 'EMERGENCY_HALTED', 'OFFBOARDING_SCOPED_HOLD_RETAINED', 'DELETING_FENCED', 'CRYPTO_SHREDDED_TOMBSTONED', 'DELETING', 'PENDING_ERASURE')),
    enforced_region                      VARCHAR(32),
    allow_stateful_threads               BOOLEAN NOT NULL DEFAULT FALSE,
    default_thread_ttl_ms                BIGINT NOT NULL DEFAULT 86400000 CHECK (default_thread_ttl_ms >= 60000),
    witness_project_digest               VARCHAR(80) NOT NULL CHECK (witness_project_digest ~ '^hmac-sha256:[0-9a-f]{64}$'),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, slug),
    UNIQUE (witness_project_digest),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, org_unit_id) REFERENCES tanpopo.org_units(org_id, id) ON DELETE SET NULL
);
ALTER TABLE tanpopo.projects OWNER TO tanpopo_migrator;

-- [005/129] (G1 | RC9 | RLS=TENANT) tanpopo.environments — Environment slice (dev/staging/prod) within a Project (RC9 0001 + 0025)
CREATE TABLE tanpopo.environments (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    slug                                 VARCHAR(32) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL DEFAULT '',
    require_tested_caps                  BOOLEAN NOT NULL DEFAULT FALSE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.environments OWNER TO tanpopo_migrator;

-- [006/129] (G1 | RC9 | RLS=HYBRID_SYS) tanpopo.principals — Administrative & workforce principals with decoupled SYSTEM operator scope (RC9 0005 + ADR-CAND-12 FND-007)
CREATE TABLE tanpopo.principals (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    scope_kind                           VARCHAR(16) NOT NULL DEFAULT 'TENANT' CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    kind                                 VARCHAR(32) NOT NULL CHECK (kind IN ('HUMAN_LOCAL', 'HUMAN_OIDC', 'HUMAN_SAML', 'SERVICE_ACCOUNT', 'ADMIN_SERVICE_TOKEN')),
    email_or_sub                         VARCHAR(255) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL DEFAULT '',
    password_argon2id                    TEXT,
    oidc_issuer                          TEXT,
    idp_federation_id                    VARCHAR(40),
    scim_external_id                     VARCHAR(128),
    mfa_required                         BOOLEAN NOT NULL DEFAULT FALSE,
    password_must_rotate                 BOOLEAN NOT NULL DEFAULT FALSE,
    status                               VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DISABLED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    last_login_at_ms                     BIGINT,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (id, scope_kind, org_key),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);
ALTER TABLE tanpopo.principals OWNER TO tanpopo_migrator;

-- [007/129] (G1 | RC9 | RLS=HYBRID_SYS) tanpopo.role_bindings — Multi-scope RBAC role bindings across 6 canonical roles (RC9 0005 + FEAT-066)
CREATE TABLE tanpopo.role_bindings (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    scope_kind                           VARCHAR(16) NOT NULL DEFAULT 'TENANT' CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    principal_id                         VARCHAR(40) NOT NULL,
    scope_type                           VARCHAR(24) NOT NULL CHECK (scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT')),
    scope_id                             VARCHAR(128) NOT NULL,
    role_name                            VARCHAR(32) NOT NULL CHECK (role_name IN ('OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER', 'DEVELOPER')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (principal_id, scope_type, scope_id, role_name),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES tanpopo.principals(id, scope_kind, org_key) ON DELETE CASCADE,
    CHECK (((scope_type IN ('INSTANCE', 'SYSTEM', 'ENTERPRISE') AND scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT') AND scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id)) AND (role_name <> 'OPERATOR' OR (scope_type IN ('INSTANCE', 'SYSTEM') AND scope_kind = 'SYSTEM' AND org_id IS NULL)))
);
ALTER TABLE tanpopo.role_bindings OWNER TO tanpopo_migrator;

-- [008/129] (G1 | RC9 | RLS=TENANT) tanpopo.member_enrollment_tokens — Single-use time-bounded member enrollment tokens (RC9 0023 / PG 0003)
CREATE TABLE tanpopo.member_enrollment_tokens (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    principal_id                         VARCHAR(40) NOT NULL,
    token_hash                           VARCHAR(64) NOT NULL,
    token_sha256                         BYTEA CHECK (token_sha256 IS NULL OR pg_catalog.octet_length(token_sha256) <= 32),
    issued_by                            VARCHAR(40) NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    used_at_ms                           BIGINT,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (token_hash),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id) REFERENCES tanpopo.principals(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.member_enrollment_tokens OWNER TO tanpopo_migrator;

-- [009/129] (G1 | RC9 | RLS=TENANT) tanpopo.virtual_keys — Data-plane Virtual Keys vk_tp_* with CIDR, plane & attribution controls (RC9 0005 + 0020 + FEAT-067, LC-04)
CREATE TABLE tanpopo.virtual_keys (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    owner_principal_id                   VARCHAR(40),
    active_key_recipient_principal_id    VARCHAR(40),
    previous_key_recipient_principal_id  VARCHAR(40),
    name                                 VARCHAR(128) NOT NULL,
    key_prefix                           VARCHAR(24) NOT NULL CHECK (key_prefix LIKE 'vk_tp_%'),
    last_four                            VARCHAR(4) NOT NULL CHECK (pg_catalog.length(last_four) = 4),
    active_key_hash                      BYTEA NOT NULL CHECK (pg_catalog.octet_length(active_key_hash) <= 32),
    previous_key_hash                    BYTEA CHECK (previous_key_hash IS NULL OR pg_catalog.octet_length(previous_key_hash) <= 32),
    grace_expires_at_ms                  BIGINT,
    state                                VARCHAR(32) NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID', 'QUOTA_PAUSED', 'SUSPENDED', 'REVOKED', 'EXPIRED', 'PURGED_METADATA_RETAINED')),
    allowed_planes                       VARCHAR(64) NOT NULL DEFAULT 'PROVIDER',
    allowed_models_json                  JSONB NOT NULL DEFAULT '["*"]'::jsonb,
    allowed_routes_json                  JSONB NOT NULL DEFAULT '["*"]'::jsonb,
    allowed_mcp_tools_json               JSONB NOT NULL DEFAULT '[]'::jsonb,
    cidr_allowlist_json                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    cost_center                          VARCHAR(64),
    attribution_tags_json                JSONB NOT NULL DEFAULT '{}'::jsonb,
    subject_pseudonym                    VARCHAR(40),
    rpm_limit                            INTEGER CHECK (rpm_limit IS NULL OR (rpm_limit >= 1)),
    tpm_limit                            INTEGER CHECK (tpm_limit IS NULL OR (tpm_limit >= 1)),
    max_concurrent_streams               INTEGER NOT NULL DEFAULT 50 CHECK (max_concurrent_streams >= 1),
    is_ephemeral_playground              BOOLEAN NOT NULL DEFAULT FALSE,
    expires_at_ms                        BIGINT,
    revoked_at_ms                        BIGINT,
    revocation_mode                      VARCHAR(24) CHECK (revocation_mode IS NULL OR revocation_mode IN ('STANDARD', 'EMERGENCY_SECURITY')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (active_key_hash),
    UNIQUE (previous_key_hash),
    FOREIGN KEY (owner_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES tanpopo.environments(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.virtual_keys OWNER TO tanpopo_migrator;

-- [010/129] (G1 | SCEN-E | RLS=LOGIN_DIR) tanpopo.principal_login_directory — Blind HMAC-SHA256 email login locator queried via tanpopo_lookup_login_candidates (ADR-CAND-12, FEAT-060)
CREATE TABLE tanpopo.principal_login_directory (
    email_hmac                           BYTEA NOT NULL CHECK (pg_catalog.octet_length(email_hmac) <= 32),
    principal_id                         VARCHAR(40) NOT NULL,
    scope_kind                           VARCHAR(16) NOT NULL CHECK (scope_kind IN ('TENANT', 'SYSTEM')),
    org_id                               VARCHAR(40),
    org_key                              VARCHAR(40) NOT NULL DEFAULT '__SYSTEM__',
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (email_hmac, org_key, principal_id),
    UNIQUE (email_hmac, org_key),
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES tanpopo.principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);
ALTER TABLE tanpopo.principal_login_directory OWNER TO tanpopo_migrator;

-- [011/129] (G1 | SCEN-E | RLS=HYBRID_SYS) tanpopo.admin_sessions — Cluster-persistent browser admin sessions __Host-tanpopo_session with CSRF & step-up MFA tracking (FEAT-060)
CREATE TABLE tanpopo.admin_sessions (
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
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES tanpopo.principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id)),
    CHECK (created_at_ms > 0 AND idle_expires_at_ms > created_at_ms AND expires_at_ms >= idle_expires_at_ms),
    CHECK ((scope_kind = 'SYSTEM' AND expires_at_ms <= created_at_ms + 28800000) OR (scope_kind = 'TENANT' AND expires_at_ms <= created_at_ms + 86400000)),
    CHECK ((mfa_verified = FALSE AND mfa_verified_at_ms IS NULL) OR (mfa_verified = TRUE AND mfa_verified_at_ms IS NOT NULL AND mfa_verified_at_ms >= created_at_ms AND mfa_verified_at_ms <= expires_at_ms))
);
ALTER TABLE tanpopo.admin_sessions OWNER TO tanpopo_migrator;

-- [012/129] (G1 | SCEN-E | RLS=HYBRID_SYS) tanpopo.mfa_enrollments — WebAuthn/Passkey COSE keys, AEAD-sealed RFC 6238 TOTP secrets & recovery code digests (FEAT-060)
CREATE TABLE tanpopo.mfa_enrollments (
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
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES tanpopo.principals(id, scope_kind, org_key) ON DELETE CASCADE,
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);
ALTER TABLE tanpopo.mfa_enrollments OWNER TO tanpopo_migrator;

-- [013/129] (G1 | SCEN-E | RLS=TENANT) tanpopo.idp_federations — Multi-tenant OIDC PKCE & hardened SAML 2.0 workforce SSO configurations (DOM-10, FEAT-061)
CREATE TABLE tanpopo.idp_federations (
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
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK (NOT (enforce_sso_only IS TRUE AND handshake_verified IS FALSE))
);
ALTER TABLE tanpopo.idp_federations OWNER TO tanpopo_migrator;

-- [014/129] (G1 | SCEN-E | RLS=TENANT) tanpopo.scim_tokens — SCIM 2.0 directory bearer tokens scim_tp_* isolated strictly to /scim/v2/* (DOM-10, FEAT-062, LC-04)
CREATE TABLE tanpopo.scim_tokens (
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
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (created_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL
);
ALTER TABLE tanpopo.scim_tokens OWNER TO tanpopo_migrator;

-- [015/129] (G1 | SCEN-E | RLS=TENANT) tanpopo.wif_trust_policies — Inbound secretless Workload Identity Federation trust policies for /v1/sts/token (DOM-10, FEAT-064)
CREATE TABLE tanpopo.wif_trust_policies (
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
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES tanpopo.environments(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.wif_trust_policies OWNER TO tanpopo_migrator;

-- [016/129] (G1 | SCEN-E | RLS=HYBRID_SYS) tanpopo.admin_api_tokens — Scoped Personal Access Tokens pat_tp_* and Service Account Keys sak_tp_* (DOM-10, FEAT-065, FND-012, LC-04)
CREATE TABLE tanpopo.admin_api_tokens (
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
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id, scope_kind, org_key) REFERENCES tanpopo.principals(id, scope_kind, org_key) ON DELETE CASCADE,
    CHECK ((scope_kind = 'SYSTEM' AND org_id IS NULL AND org_key = '__SYSTEM__') OR (scope_kind = 'TENANT' AND org_id IS NOT NULL AND org_key = org_id))
);
ALTER TABLE tanpopo.admin_api_tokens OWNER TO tanpopo_migrator;

-- [017/129] (G1 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.migration_principal_lineage — Reversible lineage audit map for FND-007 org_1 bootstrap OPERATOR decoupling (ADR-CAND-12, DOC-04 §6.3)
CREATE TABLE tanpopo.migration_principal_lineage (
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
ALTER TABLE tanpopo.migration_principal_lineage OWNER TO tanpopo_migrator;

-- [018/129] (G2 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.vault_kek_registry — Master KEK lifecycle & KMS provider registry enforcing trg_org_dek_kek_active (ADR-CAND-12, FEAT-059, FND-001, LC-09)
CREATE TABLE tanpopo.vault_kek_registry (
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
ALTER TABLE tanpopo.vault_kek_registry OWNER TO tanpopo_migrator;

-- [019/129] (G2 | RC9 | RLS=TENANT) tanpopo.org_encryption_keys — Organization DEK wrapped under active Master KEK (RC9 0002 + 0004 + FEAT-059, LC-09)
CREATE TABLE tanpopo.org_encryption_keys (
    org_id                               VARCHAR(40) NOT NULL,
    kek_key_id                           VARCHAR(128) NOT NULL,
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    wrapped_org_dek                      BYTEA NOT NULL CHECK (pg_catalog.octet_length(wrapped_org_dek) <= 512),
    dek_version                          BIGINT NOT NULL DEFAULT 1 CHECK (dek_version >= 1),
    key_generation                       BIGINT NOT NULL DEFAULT 1 CHECK (key_generation >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    byok_kms_uri                         TEXT,
    created_at_ms                        BIGINT NOT NULL,
    rotated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (kek_key_id) REFERENCES tanpopo.vault_kek_registry(kek_key_id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.org_encryption_keys OWNER TO tanpopo_migrator;

-- [020/129] (G2 | RC9 | RLS=TENANT) tanpopo.project_encryption_keys — Project DEK wrapped under Org DEK (RC9 0002 + 0004 + FEAT-059, LC-09)
CREATE TABLE tanpopo.project_encryption_keys (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    org_dek_version                      BIGINT NOT NULL DEFAULT 1 CHECK (org_dek_version >= 1),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    wrapped_project_dek                  BYTEA NOT NULL CHECK (pg_catalog.octet_length(wrapped_project_dek) <= 512),
    dek_version                          BIGINT NOT NULL DEFAULT 1 CHECK (dek_version >= 1),
    key_generation                       BIGINT NOT NULL DEFAULT 1 CHECK (key_generation >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    created_at_ms                        BIGINT NOT NULL,
    rotated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.org_encryption_keys(org_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.project_encryption_keys OWNER TO tanpopo_migrator;

-- [021/129] (G2 | RC9 | RLS=TENANT) tanpopo.secret_credentials — AEAD-sealed provider, webhook, OAuth, mTLS & OCI credentials (RC9 0002 + FEAT-015)
CREATE TABLE tanpopo.secret_credentials (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    owner_project_id                     VARCHAR(40),
    name                                 VARCHAR(128) NOT NULL,
    secret_kind                          VARCHAR(32) NOT NULL CHECK (secret_kind IN ('API_KEY', 'OAUTH2_TOKEN_SET', 'OAUTH_CLIENT', 'HMAC_SECRET', 'AWS_SIGV4_KEY', 'AWS_CREDENTIALS', 'MTLS_CLIENT_CERT', 'MTLS_KEYPAIR', 'WEBHOOK_HMAC_SECRET', 'WEBHOOK_HMAC', 'OCI_REGISTRY_AUTH', 'GIT_SOURCE_AUTH', 'TELEGRAM_BOT_TOKEN', 'SPOKE_ED25519_KEY')),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    ciphertext                           BYTEA NOT NULL,
    bound_audience                       TEXT,
    key_fingerprint                      VARCHAR(64) NOT NULL,
    secret_version                       BIGINT NOT NULL DEFAULT 1 CHECK (secret_version >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    rotation_schedule_cron               VARCHAR(64),
    next_rotation_at_ms                  BIGINT,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, owner_project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.secret_credentials OWNER TO tanpopo_migrator;

-- [022/129] (G2 | RC9 | RLS=TENANT) tanpopo.vault_key_generations — Monotonic generation counter for Org/Project DEK crypto-shredding fence (RC9 0004)
CREATE TABLE tanpopo.vault_key_generations (
    scope_key                            VARCHAR(160) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    last_generation                      BIGINT NOT NULL CHECK (last_generation >= 1),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (scope_key)
);
ALTER TABLE tanpopo.vault_key_generations OWNER TO tanpopo_migrator;

-- [023/129] (G2 | RC9 | RLS=TENANT) tanpopo.vault_shred_requests — Idempotent crypto-shredding request log (RC9 0004)
CREATE TABLE tanpopo.vault_shred_requests (
    org_id                               VARCHAR(40) NOT NULL,
    request_id                           VARCHAR(128) NOT NULL,
    scope_key                            VARCHAR(160) NOT NULL,
    project_id                           VARCHAR(40),
    target_generation                    BIGINT NOT NULL CHECK (target_generation >= 1),
    status                               VARCHAR(24) NOT NULL CHECK (status IN ('PENDING_CLEANUP', 'COMPLETED')),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, request_id)
);
ALTER TABLE tanpopo.vault_shred_requests OWNER TO tanpopo_migrator;

-- [024/129] (G2 | RC9 | RLS=TENANT) tanpopo.vault_pending_shred_cleanups — Crash-recovery outbox for asynchronous post-DEK-shred ciphertext cleanup (RC9 0003 + 0004)
CREATE TABLE tanpopo.vault_pending_shred_cleanups (
    scope_key                            VARCHAR(160) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    shred_epoch                          BIGINT NOT NULL CHECK (shred_epoch >= 1),
    target_generation                    BIGINT NOT NULL DEFAULT 1 CHECK (target_generation >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (scope_key)
);
ALTER TABLE tanpopo.vault_pending_shred_cleanups OWNER TO tanpopo_migrator;

-- [025/129] (G2 | RC9 | RLS=TENANT) tanpopo.oauth_authorization_sessions — OAuth 2.1 PKCE S256 & Device Code pending authorization sessions for Provider & MCP (RC9 0016 + FEAT-079)
CREATE TABLE tanpopo.oauth_authorization_sessions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    principal_id                         VARCHAR(40) NOT NULL,
    browser_session_hash                 VARCHAR(64) NOT NULL CHECK (pg_catalog.length(browser_session_hash) = 64),
    target_kind                          VARCHAR(24) NOT NULL CHECK (target_kind IN ('PROVIDER_CONNECTION', 'MCP_SERVER')),
    target_id                            VARCHAR(40) NOT NULL,
    grant_type                           VARCHAR(32) NOT NULL CHECK (grant_type IN ('AUTHORIZATION_CODE_PKCE', 'DEVICE_CODE', 'CLIENT_CREDENTIALS')),
    state                                VARCHAR(128) NOT NULL,
    code_challenge_method                VARCHAR(16) NOT NULL DEFAULT 'S256' CHECK (code_challenge_method IN ('S256')),
    sealed_code_verifier                 BYTEA,
    verifier_nonce                       BYTEA,
    device_code                          VARCHAR(255),
    user_code                            VARCHAR(64),
    verification_uri                     TEXT,
    poll_interval_ms                     INTEGER CHECK (poll_interval_ms IS NULL OR (poll_interval_ms >= 1)),
    last_poll_at_ms                      BIGINT,
    bound_resource_uri                   TEXT,
    session_status                       VARCHAR(24) NOT NULL DEFAULT 'PENDING' CHECK (session_status IN ('PENDING', 'POLLING', 'COMPLETED', 'EXPIRED', 'CONSUMED', 'FAILED')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (state),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id) REFERENCES tanpopo.principals(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms),
    CHECK (device_code IS NULL),
    CHECK ((grant_type IN ('AUTHORIZATION_CODE_PKCE', 'DEVICE_CODE') AND sealed_code_verifier IS NOT NULL AND verifier_nonce IS NOT NULL) OR (grant_type = 'CLIENT_CREDENTIALS' AND sealed_code_verifier IS NULL AND verifier_nonce IS NULL))
);
ALTER TABLE tanpopo.oauth_authorization_sessions OWNER TO tanpopo_migrator;

-- [026/129] (G2 | RC9 | RLS=TENANT) tanpopo.oauth_token_states — OAuth 2.1 & RFC 8693 OBO token lifecycle metadata (RC9 0016 + FEAT-013, FEAT-079)
CREATE TABLE tanpopo.oauth_token_states (
    org_id                               VARCHAR(40) NOT NULL,
    credential_id                        VARCHAR(40) NOT NULL,
    bound_principal_id                   VARCHAR(40),
    state                                VARCHAR(40) NOT NULL DEFAULT 'UNBOUND' CHECK (state IN ('UNBOUND', 'AUTHORIZING', 'TOKEN_VALID', 'REFRESHING_SINGLEFLIGHT', 'REFRESH_GRACE_DEGRADED', 'REAUTH_REQUIRED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'INVALIDATED_HOST_CHANGE', 'REVOKED')),
    granted_scopes                       TEXT NOT NULL,
    bound_resource_uri                   TEXT,
    access_expires_at_ms                 BIGINT,
    last_refresh_error                   VARCHAR(128),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, credential_id),
    FOREIGN KEY (bound_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.oauth_token_states OWNER TO tanpopo_migrator;

-- [027/129] (G2 | RC9 | RLS=TENANT) tanpopo.oauth_token_leases — Distributed single-flight refresh lease for OAuth 2.1 credentials (RC9 0016)
CREATE TABLE tanpopo.oauth_token_leases (
    org_id                               VARCHAR(40) NOT NULL,
    credential_id                        VARCHAR(40) NOT NULL,
    lease_owner_node_id                  VARCHAR(64) NOT NULL,
    lease_token                          VARCHAR(64) NOT NULL,
    acquired_at_ms                       BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, credential_id),
    FOREIGN KEY (org_id, credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > acquired_at_ms)
);
ALTER TABLE tanpopo.oauth_token_leases OWNER TO tanpopo_migrator;

-- [028/129] (G2 | SCEN-E | RLS=TENANT) tanpopo.subject_privacy_salts — Per-(org, project, subject) pseudonymization salts wrapped under Project DEK for O(1) GDPR erasure (ADR-CAND-24, FEAT-135, LC-10)
CREATE TABLE tanpopo.subject_privacy_salts (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    subject_pseudonym                    VARCHAR(40) NOT NULL,
    subject_lookup_hmac                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(subject_lookup_hmac) = 64),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    wrapped_subject_salt                 BYTEA NOT NULL CHECK (pg_catalog.octet_length(wrapped_subject_salt) <= 256),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, subject_pseudonym),
    UNIQUE (org_id, project_id, subject_lookup_hmac),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.subject_privacy_salts OWNER TO tanpopo_migrator;

-- [029/129] (G2 | SCEN-E | RLS=TENANT) tanpopo.hpke_debug_capsules — Recipient-HPKE-sealed (P-256 / MLKEM768-P256) <=72h failure debug capsules (DOM-23, FEAT-134, LC-13)
CREATE TABLE tanpopo.hpke_debug_capsules (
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
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms AND expires_at_ms <= created_at_ms + 259200000)
);
ALTER TABLE tanpopo.hpke_debug_capsules OWNER TO tanpopo_migrator;

-- [030/129] (G2 | SCEN-E | RLS=TENANT) tanpopo.data_classification_policies — Jurisdiction-aware PII classification & RAM-only reversible tokenization rules (DOM-23, FEAT-136)
CREATE TABLE tanpopo.data_classification_policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    jurisdiction_profile                 VARCHAR(32) NOT NULL CHECK (jurisdiction_profile IN ('GLOBAL_BASELINE', 'EU_GDPR', 'US_HIPAA_FINRA', 'APAC_PDPA_APPI', 'CUSTOM')),
    pii_action                           VARCHAR(32) NOT NULL CHECK (pii_action IN ('BLOCK_422', 'REDACT_IRREVERSIBLE', 'REVERSIBLE_TOKENIZE_RAM')),
    entity_detectors_jcs                 JSONB NOT NULL DEFAULT '[]'::jsonb,
    fail_closed_on_fault                 BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.data_classification_policies OWNER TO tanpopo_migrator;

-- [031/129] (G2 | SCEN-E | RLS=TENANT) tanpopo.legal_hold_matters — 5-Dimension Scoped WORM Legal-Hold Matters with Dual-Custody & Matter-HPKE (ADR-CAND-24, FEAT-137, LC-12)
CREATE TABLE tanpopo.legal_hold_matters (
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
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE RESTRICT,
    CHECK (window_to_ms >= window_from_ms),
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (release_approver_id IS NULL OR release_approver_id <> release_proposer_id),
    CHECK (proposer_ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(proposer_ed25519_sig_b64, 'base64')) = 64),
    CHECK (approver_ed25519_sig_b64 IS NULL OR (approver_ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(approver_ed25519_sig_b64, 'base64')) = 64)),
    CHECK (state NOT IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER', 'RELEASED_RETENTION_RESUMED') OR (approver_principal_id IS NOT NULL AND approver_ed25519_sig_b64 IS NOT NULL)),
    CHECK (state <> 'RELEASED_RETENTION_RESUMED' OR (release_proposer_id IS NOT NULL AND release_approver_id IS NOT NULL AND release_proposer_id <> release_approver_id AND release_token_jcs_json IS NOT NULL AND released_at_ms IS NOT NULL))
);
ALTER TABLE tanpopo.legal_hold_matters OWNER TO tanpopo_migrator;

-- [032/129] (G2 | SCEN-E | RLS=TENANT) tanpopo.legal_hold_custodians — Normalized per-(matter, project, custodian psu_*) scope bindings for O(1) non-blanket erasure checks (ADR-CAND-24)
CREATE TABLE tanpopo.legal_hold_custodians (
    org_id                               VARCHAR(40) NOT NULL,
    matter_id                            VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    custodian_pseudonym                  VARCHAR(48) NOT NULL,
    added_at_ms                          BIGINT NOT NULL,
    PRIMARY KEY (org_id, matter_id, project_id, custodian_pseudonym),
    FOREIGN KEY (org_id, matter_id) REFERENCES tanpopo.legal_hold_matters(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.legal_hold_custodians OWNER TO tanpopo_migrator;

-- [033/129] (G2 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.tombstone_witness_entries — Zero-PII 8-kind cryptographic erasure & revocation Tombstone Witness mirror (ADR-CAND-27, BRULE-055, GPT6-LUNA-T04-01)
CREATE TABLE tanpopo.tombstone_witness_entries (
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
ALTER TABLE tanpopo.tombstone_witness_entries OWNER TO tanpopo_migrator;

-- [034/129] (G7 | RC9 | RLS=GLOBAL_RO_CAT) tanpopo.extension_packages — Extension package catalog across 12 backend/declarative categories (RC9 0006 + FEAT-100, FEAT-105)
CREATE TABLE tanpopo.extension_packages (
    id                                   VARCHAR(40) NOT NULL,
    canonical_name                       VARCHAR(160) NOT NULL,
    extension_kind                       VARCHAR(32) NOT NULL DEFAULT 'PROVIDER_ADAPTER' CHECK (extension_kind IN ('PROVIDER_ADAPTER', 'AUTH_DRIVER', 'AUTH_PROVIDER', 'ROUTING_STRATEGY', 'GUARDRAIL_POLICY', 'GUARDRAIL_PROCESSOR', 'CACHE_STRATEGY', 'CONTEXT_TRANSFORMER', 'TELEMETRY_EXPORTER', 'NOTIFICATION_SINK', 'CATALOG_FEED', 'TOOL_CONNECTOR', 'AGENT_MIDDLEWARE', 'SOLUTION_PACK')),
    publisher_id                         VARCHAR(128) NOT NULL,
    origin_trust_tier                    VARCHAR(32) NOT NULL CHECK (origin_trust_tier IN ('official', 'verified', 'unverified_external', 'OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED')),
    spdx_license_id                      VARCHAR(64) NOT NULL DEFAULT 'Apache-2.0',
    nutrition_label_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (canonical_name)
);
ALTER TABLE tanpopo.extension_packages OWNER TO tanpopo_migrator;

-- [035/129] (G7 | RC9 | RLS=GLOBAL_RO_CAT) tanpopo.extension_versions — Immutable .tpkg versions with JCS File-Tree Merkle digests & ABI v1.1 metadata (RC9 0006 + 0008 + ADR-CAND-04, 11)
CREATE TABLE tanpopo.extension_versions (
    id                                   VARCHAR(40) NOT NULL,
    package_id                           VARCHAR(40) NOT NULL,
    semver                               VARCHAR(64) NOT NULL,
    contract_version                     VARCHAR(16) NOT NULL,
    abi_version                          VARCHAR(16) NOT NULL DEFAULT '1.1',
    min_gateway_version                  VARCHAR(64) NOT NULL DEFAULT '>=0.1.0',
    core_version_range                   VARCHAR(64) NOT NULL DEFAULT '>=0.1.0',
    execution_tier                       VARCHAR(32) NOT NULL CHECK (execution_tier IN ('DECLARATIVE_T1', 'WASM_SANDBOX_T2', 'ISOLATED_SIDECAR_T3')),
    bundle_sha256                        VARCHAR(64) NOT NULL CHECK (pg_catalog.length(bundle_sha256) = 64),
    tree_merkle_sha256                   VARCHAR(64) CHECK (tree_merkle_sha256 IS NULL OR pg_catalog.length(tree_merkle_sha256) = 64),
    signature_verified                   BOOLEAN NOT NULL DEFAULT FALSE,
    enterprise_signed                    BOOLEAN NOT NULL DEFAULT FALSE,
    yanked                               BOOLEAN NOT NULL DEFAULT FALSE,
    signing_key_fingerprint              VARCHAR(64),
    enterprise_key_fingerprint           VARCHAR(64),
    source_uri                           TEXT NOT NULL,
    manifest_json                        JSONB NOT NULL,
    sbom_digest                          VARCHAR(64) CHECK (sbom_digest IS NULL OR pg_catalog.length(sbom_digest) = 64),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (package_id, semver),
    UNIQUE (package_id, bundle_sha256),
    FOREIGN KEY (package_id) REFERENCES tanpopo.extension_packages(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.extension_versions OWNER TO tanpopo_migrator;

-- [036/129] (G7 | RC9 | RLS=GLOBAL_RO_CAT) tanpopo.extension_installations — Extension installation state machine LC-18 with staged_by_principal_id & Delta-P consent (RC9 0006 + FEAT-107)
CREATE TABLE tanpopo.extension_installations (
    id                                   VARCHAR(40) NOT NULL,
    package_id                           VARCHAR(40) NOT NULL,
    active_version_id                    VARCHAR(40),
    previous_pinned_version_id           VARCHAR(40),
    candidate_version_id                 VARCHAR(40),
    state                                VARCHAR(40) NOT NULL CHECK (state IN ('DISCOVERED', 'VERIFYING', 'REJECTED_INVALID', 'STAGED_PENDING_CONSENT', 'PENDING_PERMISSION_APPROVAL', 'CANARY_ACTIVE', 'CANCELLED', 'INSTALLED_DISABLED', 'ENABLED_ACTIVE', 'UPDATING_PENDING_RECONSENT', 'DRAINING', 'ROLLED_BACK', 'QUARANTINED', 'UNINSTALLED')),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    approved_permissions_json            JSONB NOT NULL DEFAULT '{}'::jsonb,
    approved_permissions_sha256          VARCHAR(64) CHECK (approved_permissions_sha256 IS NULL OR pg_catalog.length(approved_permissions_sha256) = 64),
    staged_by_principal_id               VARCHAR(40),
    approved_by_principal_id             VARCHAR(40),
    approved_at_ms                       BIGINT,
    quarantine_reason                    TEXT,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (package_id),
    FOREIGN KEY (package_id) REFERENCES tanpopo.extension_packages(id) ON DELETE RESTRICT,
    FOREIGN KEY (active_version_id) REFERENCES tanpopo.extension_versions(id),
    FOREIGN KEY (previous_pinned_version_id) REFERENCES tanpopo.extension_versions(id),
    FOREIGN KEY (candidate_version_id) REFERENCES tanpopo.extension_versions(id),
    FOREIGN KEY (staged_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL,
    FOREIGN KEY (approved_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL
);
ALTER TABLE tanpopo.extension_installations OWNER TO tanpopo_migrator;

-- [037/129] (G7 | SCEN-E | RLS=GLOBAL_RO_CAT) tanpopo.extension_ui_descriptors — Framework-independent tanpopo.ui.v1 declarative UI slot schemas rendered by TDS (ADR-CAND-15, FEAT-104)
CREATE TABLE tanpopo.extension_ui_descriptors (
    id                                   VARCHAR(40) NOT NULL,
    extension_version_id                 VARCHAR(40) NOT NULL,
    slot_name                            VARCHAR(64) NOT NULL,
    schema_version                       VARCHAR(24) NOT NULL DEFAULT 'tanpopo.ui.v1',
    descriptor_jcs_json                  JSONB NOT NULL,
    descriptor_sha256                    VARCHAR(64) NOT NULL CHECK (pg_catalog.length(descriptor_sha256) = 64),
    i18n_catalogs_jcs                    JSONB NOT NULL DEFAULT '{}'::jsonb,
    required_permission                  VARCHAR(64) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (extension_version_id, slot_name),
    FOREIGN KEY (extension_version_id) REFERENCES tanpopo.extension_versions(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.extension_ui_descriptors OWNER TO tanpopo_migrator;

-- [038/129] (G3 | RC9 | RLS=GLOBAL_RO_CAT) tanpopo.provider_adapters — Installed provider dialect adapters (RC9 0007 + FEAT-009, FEAT-010)
CREATE TABLE tanpopo.provider_adapters (
    id                                   VARCHAR(40) NOT NULL,
    installation_id                      VARCHAR(40) NOT NULL,
    adapter_slug                         VARCHAR(64) NOT NULL,
    native_prefix                        VARCHAR(64),
    supported_dialects_json              JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_hosts_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (installation_id, adapter_slug),
    FOREIGN KEY (installation_id) REFERENCES tanpopo.extension_installations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.provider_adapters OWNER TO tanpopo_migrator;

-- [039/129] (G3 | RC9 | RLS=TENANT) tanpopo.provider_connections — Tenant provider connections with residency, BAA, ZDR & LC-01 drain lifecycle (RC9 0007 + FEAT-013, 014, 069)
CREATE TABLE tanpopo.provider_connections (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    owner_project_id                     VARCHAR(40),
    adapter_id                           VARCHAR(40) NOT NULL,
    credential_id                        VARCHAR(40),
    name                                 VARCHAR(128) NOT NULL,
    endpoint_base_url                    TEXT NOT NULL,
    allow_private_ip                     BOOLEAN NOT NULL DEFAULT FALSE,
    allowed_cidrs_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    data_region                          VARCHAR(32) NOT NULL,
    baa_covered                          BOOLEAN NOT NULL DEFAULT FALSE,
    upstream_zdr_verified                BOOLEAN NOT NULL DEFAULT FALSE,
    billing_mode                         VARCHAR(24) NOT NULL CHECK (billing_mode IN ('COMMERCIAL_API', 'SELF_HOSTED_INFRA')),
    auth_mode                            VARCHAR(24) NOT NULL DEFAULT 'API_KEY' CHECK (auth_mode IN ('NONE', 'API_KEY', 'OAUTH2', 'AWS_SIGV4', 'WORKLOAD_IDENTITY', 'MTLS', 'CUSTOM_SIGN')),
    state                                VARCHAR(40) NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'UNVERIFIED', 'VALIDATING', 'ACTIVE', 'DEGRADED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'SUSPENDED_BY_ADMIN', 'REVOKED', 'ARCHIVED')),
    sub_state                            VARCHAR(32),
    drain_timeout_ms                     INTEGER NOT NULL DEFAULT 90000 CHECK (drain_timeout_ms >= 0 AND drain_timeout_ms <= 300000),
    shared_project_ids_json              JSONB NOT NULL DEFAULT '[]'::jsonb,
    config_json                          JSONB NOT NULL DEFAULT '{}'::jsonb,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (adapter_id) REFERENCES tanpopo.provider_adapters(id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, owner_project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.provider_connections OWNER TO tanpopo_migrator;

-- [040/129] (G2 | RC9 | RLS=TENANT) tanpopo.connection_secret_bindings — Multi-slot connection secret bindings for BlindHostCredentialBroker (RC9 0007)
CREATE TABLE tanpopo.connection_secret_bindings (
    org_id                               VARCHAR(40) NOT NULL,
    connection_id                        VARCHAR(40) NOT NULL,
    slot_name                            VARCHAR(64) NOT NULL,
    credential_id                        VARCHAR(40) NOT NULL,
    inject_mode                          VARCHAR(32) NOT NULL DEFAULT 'HOST_BLIND_INJECT' CHECK (inject_mode IN ('HOST_BLIND_INJECT', 'HOST_CRYPTO_SIGN', 'MTLS_HANDSHAKE')),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, connection_id, slot_name),
    FOREIGN KEY (org_id, connection_id) REFERENCES tanpopo.provider_connections(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.connection_secret_bindings OWNER TO tanpopo_migrator;

-- [041/129] (G3 | SCEN-E | RLS=GLOBAL_RO_CAT) tanpopo.model_intelligence_packs — Signed .tpmpack model intelligence bundles with Ed25519 provenance (DOM-03, FEAT-018)
CREATE TABLE tanpopo.model_intelligence_packs (
    id                                   VARCHAR(40) NOT NULL,
    pack_version                         VARCHAR(64) NOT NULL,
    source_kind                          VARCHAR(32) NOT NULL CHECK (source_kind IN ('EMBEDDED_BASELINE', 'SIGNED_COURIER_IMPORT', 'SCHEDULED_FEED')),
    manifest_jcs_json                    JSONB NOT NULL,
    manifest_sha256                      VARCHAR(64) NOT NULL CHECK (pg_catalog.length(manifest_sha256) = 64),
    ed25519_key_id                       VARCHAR(64) NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    model_count                          INTEGER NOT NULL DEFAULT 0 CHECK (model_count >= 0),
    imported_by_principal_id             VARCHAR(40),
    imported_at_ms                       BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (pack_version),
    UNIQUE (manifest_sha256),
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
ALTER TABLE tanpopo.model_intelligence_packs OWNER TO tanpopo_migrator;

-- [042/129] (G3 | RC9 | RLS=HYBRID_GLOBAL_CAT) tanpopo.logical_models — Logical model catalog with sunset radar & SPDX license gate metadata (RC9 0007 + 0025 + FEAT-021..023, LC-02)
CREATE TABLE tanpopo.logical_models (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    canonical_slug                       VARCHAR(128) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL DEFAULT '',
    modality_kind                        VARCHAR(32) NOT NULL CHECK (modality_kind IN ('CHAT', 'EMBEDDING', 'RERANK', 'MULTIMODAL', 'AUDIO', 'IMAGE', 'VIDEO', 'OCR', 'MODERATION', 'FIM')),
    context_window                       INTEGER NOT NULL CHECK (context_window >= 1),
    max_output_tokens                    INTEGER NOT NULL CHECK (max_output_tokens >= 0),
    base_capabilities_json               JSONB NOT NULL DEFAULT '{}'::jsonb,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    spdx_license_id                      VARCHAR(64),
    license_class                        VARCHAR(40) NOT NULL DEFAULT 'PROPRIETARY_COMMERCIAL' CHECK (license_class IN ('PROPRIETARY_COMMERCIAL', 'OPEN_PERMISSIVE', 'OPEN_RESTRICTED_JURISDICTION', 'NON_COMMERCIAL_RESEARCH')),
    restricted_jurisdictions_json        JSONB NOT NULL DEFAULT '[]'::jsonb,
    output_distillation_prohibited       BOOLEAN NOT NULL DEFAULT FALSE,
    sunset_at_ms                         BIGINT,
    replacement_model_slug               VARCHAR(128),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.logical_models OWNER TO tanpopo_migrator;

-- [043/129] (G3 | RC9 | RLS=TENANT) tanpopo.model_deployments — Concrete upstream model deployments with SM-04 breaker & LC-02 lifecycle (RC9 0007 + FEAT-019..021)
CREATE TABLE tanpopo.model_deployments (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    connection_id                        VARCHAR(40) NOT NULL,
    logical_model_id                     VARCHAR(40) NOT NULL,
    upstream_model_name                  VARCHAR(160) NOT NULL,
    native_dialect                       VARCHAR(32),
    capability_overrides_json            JSONB NOT NULL DEFAULT '{}'::jsonb,
    assurance_level                      VARCHAR(16) NOT NULL DEFAULT 'DECLARED' CHECK (assurance_level IN ('DECLARED', 'TESTED', 'VERIFIED')),
    availability_scope                   VARCHAR(32) NOT NULL DEFAULT 'ACCOUNT_ENTITLED' CHECK (availability_scope IN ('ACCOUNT_ENTITLED', 'REFERENCE_CATALOG', 'CUSTOM_DEPLOYMENT')),
    pricing_nano_usd_json                JSONB NOT NULL DEFAULT '{}'::jsonb,
    active_rate_card_version_id          VARCHAR(40),
    state                                VARCHAR(32) NOT NULL DEFAULT 'PROVISIONED' CHECK (state IN ('PROVISIONED', 'ACTIVE_HEALTHY', 'THROTTLED_COOLDOWN', 'CIRCUIT_OPEN_UNHEALTHY', 'HALF_OPEN_PROBING', 'DRAINING_MAINTENANCE', 'DISABLED', 'DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'RETIRED', 'DELETED')),
    lifecycle_state                      VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (lifecycle_state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    cooldown_until_ms                    BIGINT,
    connect_timeout_ms                   INTEGER NOT NULL DEFAULT 5000 CHECK (connect_timeout_ms >= 1),
    first_byte_timeout_ms                INTEGER NOT NULL DEFAULT 30000 CHECK (first_byte_timeout_ms >= 1),
    idle_chunk_timeout_ms                INTEGER NOT NULL DEFAULT 15000 CHECK (idle_chunk_timeout_ms >= 1),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (logical_model_id) REFERENCES tanpopo.logical_models(id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, connection_id) REFERENCES tanpopo.provider_connections(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.model_deployments OWNER TO tanpopo_migrator;

-- [044/129] (G3 | SCEN-E | RLS=HYBRID_GLOBAL_CAT) tanpopo.rate_card_versions — Immutable 4-layer precedence Rate Card v3 versions (ADR-CAND-08, FEAT-017, FEAT-020, BRULE-006)
CREATE TABLE tanpopo.rate_card_versions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    deployment_id                        VARCHAR(40),
    logical_model_id                     VARCHAR(40),
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    precedence_layer                     INTEGER NOT NULL CHECK (precedence_layer >= 1 AND precedence_layer <= 4),
    zero_cost_posture                    VARCHAR(32) NOT NULL DEFAULT 'NONE' CHECK (zero_cost_posture IN ('NONE', 'SELF_HOSTED_ZERO_COST', 'COMMERCIAL_ZERO_RATE')),
    contract_ref_memo                    VARCHAR(255),
    jcs_sha256                           VARCHAR(64) NOT NULL CHECK (pg_catalog.length(jcs_sha256) = 64),
    effective_from_ms                    BIGINT NOT NULL,
    effective_until_ms                   BIGINT,
    created_by_principal_id              VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (logical_model_id) REFERENCES tanpopo.logical_models(id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.rate_card_versions OWNER TO tanpopo_migrator;

-- [045/129] (G3 | SCEN-E | RLS=HYBRID_GLOBAL_CAT) tanpopo.rate_card_tiers — Multi-unit bracketed pico-USD rate tiers across 17 canonical meters (ADR-CAND-08, SPEC-RECON-05, FEAT-017)
CREATE TABLE tanpopo.rate_card_tiers (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    rate_card_version_id                 VARCHAR(40) NOT NULL,
    unit_kind                            VARCHAR(32) NOT NULL CHECK (unit_kind IN ('INPUT_TOKEN', 'OUTPUT_TOKEN', 'CACHE_READ_5M', 'CACHE_READ_1H', 'CACHE_WRITE', 'CACHE_WRITE_5M', 'CACHE_WRITE_1H', 'REASONING_TOKEN', 'AUDIO_IN_MS', 'AUDIO_OUT_MS', 'IMAGE_COUNT', 'IMAGE_MPX', 'VIDEO_MS', 'OCR_PAGE', 'TTS_UTF8_CHAR', 'SEARCH_GROUNDING_QUERY', 'RERANK_SEARCH', 'MCP_TOOL_CALL')),
    service_tier                         VARCHAR(24) NOT NULL DEFAULT 'STANDARD' CHECK (service_tier IN ('STANDARD', 'BATCH', 'PRIORITY', 'FLEX', 'PROVISIONED_PTU')),
    min_context_tokens                   INTEGER NOT NULL DEFAULT 0 CHECK (min_context_tokens >= 0),
    max_context_tokens                   INTEGER CHECK (max_context_tokens IS NULL OR (max_context_tokens >= 1)),
    rate_picos_per_unit                  NUMERIC(38, 0) NOT NULL CHECK (rate_picos_per_unit >= 0 AND rate_picos_per_unit <= 99999999999999999999999999999999999999::numeric),
    unit_denominator                     INTEGER NOT NULL DEFAULT 1000000,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (rate_card_version_id) REFERENCES tanpopo.rate_card_versions(id) ON DELETE CASCADE,
    CHECK (unit_denominator IN (1, 1000, 1000000))
);
ALTER TABLE tanpopo.rate_card_tiers OWNER TO tanpopo_migrator;

-- [046/129] (G3 | SCEN-E | RLS=HYBRID_GLOBAL_CAT) tanpopo.catalog_price_quarantines — Anti-poisoning quarantine queue for >25% feed price swings or unexpected 0-rate flips (FEAT-018, BRULE-007)
CREATE TABLE tanpopo.catalog_price_quarantines (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    deployment_id                        VARCHAR(40),
    pack_id                              VARCHAR(40),
    active_rate_card_version_id          VARCHAR(40) NOT NULL,
    candidate_rates_jcs                  JSONB NOT NULL,
    max_delta_bps                        INTEGER NOT NULL CHECK (max_delta_bps >= 0),
    quarantine_reason                    VARCHAR(255) NOT NULL,
    state                                VARCHAR(32) NOT NULL DEFAULT 'PENDING_FINOPS_REVIEW' CHECK (state IN ('PENDING_FINOPS_REVIEW', 'APPROVED_PROMOTED', 'REJECTED_PINNED')),
    reviewed_by_principal_id             VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    reviewed_at_ms                       BIGINT,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (active_rate_card_version_id) REFERENCES tanpopo.rate_card_versions(id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.catalog_price_quarantines OWNER TO tanpopo_migrator;

-- [047/129] (G3 | SCEN-E | RLS=TENANT) tanpopo.ptu_capacity_commitments — Provisioned Throughput Unit (PTU) capacity commitments & spillover thresholds (DOC-02 §3.3, FEAT-016, FEAT-040)
CREATE TABLE tanpopo.ptu_capacity_commitments (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    deployment_id                        VARCHAR(40) NOT NULL,
    committed_tpm                        INTEGER NOT NULL CHECK (committed_tpm >= 0),
    committed_rpm                        INTEGER NOT NULL CHECK (committed_rpm >= 0),
    hourly_commitment_picos              NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (hourly_commitment_picos >= 0 AND hourly_commitment_picos <= 9223372036854775807999999::numeric),
    hourly_commitment_micros             BIGINT NOT NULL DEFAULT 0 CHECK (hourly_commitment_micros >= 0),
    hourly_commitment_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (hourly_commitment_pico_rem >= 0 AND hourly_commitment_pico_rem <= 999999),
    soft_spillover_utilization_pct       INTEGER NOT NULL DEFAULT 90 CHECK (soft_spillover_utilization_pct >= 1 AND soft_spillover_utilization_pct <= 100),
    priority_headroom_pct                INTEGER NOT NULL DEFAULT 10 CHECK (priority_headroom_pct >= 0 AND priority_headroom_pct <= 50),
    disallow_payg_spillover              BOOLEAN NOT NULL DEFAULT FALSE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (deployment_id),
    FOREIGN KEY (org_id, deployment_id) REFERENCES tanpopo.model_deployments(org_id, id) ON DELETE CASCADE,
    CHECK (hourly_commitment_picos = (hourly_commitment_micros::numeric * 1000000) + hourly_commitment_pico_rem::numeric)
);
ALTER TABLE tanpopo.ptu_capacity_commitments OWNER TO tanpopo_migrator;

-- [048/129] (G3 | RC9 | RLS=TENANT) tanpopo.policies — Monotonic 6-scope ABAC, residency, rate-limit & guardrail policies (RC9 0010 + ADR-CAND-09, FEAT-063)
CREATE TABLE tanpopo.policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    scope_type                           VARCHAR(16) NOT NULL CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'VIRTUAL_KEY')),
    scope_id                             VARCHAR(128) NOT NULL,
    policy_type                          VARCHAR(32) NOT NULL CHECK (policy_type IN ('MODEL_ALLOWLIST', 'DATA_RESIDENCY', 'RATE_LIMIT', 'GUARDRAIL', 'MCP_GOVERNANCE', 'RESPONSE_CACHE', 'ABAC_EXPRESSION', 'LICENSE_COMPLIANCE')),
    failure_mode                         VARCHAR(16) NOT NULL DEFAULT 'FAIL_CLOSED' CHECK (failure_mode IN ('FAIL_CLOSED', 'FAIL_OPEN')),
    rules_json                           JSONB NOT NULL,
    expression_ast_jcs                   JSONB NOT NULL DEFAULT '{}'::jsonb,
    priority_rank                        INTEGER NOT NULL DEFAULT 100 CHECK (priority_rank >= 0),
    compliance_profile                   VARCHAR(32) NOT NULL DEFAULT 'STANDARD',
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.policies OWNER TO tanpopo_migrator;

-- [049/129] (G3 | RC9 | RLS=TENANT) tanpopo.route_policies — Intelligent routing policies with conditional AST, hedging & prompt-cache rules (RC9 0011 + 0015 + FEAT-024..035, LC-03)
CREATE TABLE tanpopo.route_policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    route_slug                           VARCHAR(128) NOT NULL,
    strategy                             VARCHAR(40) NOT NULL DEFAULT 'PRIORITY_FAILOVER' CHECK (strategy IN ('PRIORITY_FAILOVER', 'WEIGHTED_ROUND_ROBIN', 'WEIGHTED', 'LOWEST_COST', 'LOWEST_LATENCY_EWMA', 'PREFIX_AFFINITY_CONSISTENT_HASH', 'HYBRID_GPU_BURST', 'WASM_CUSTOM_SCORER')),
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DRAFT', 'SIMULATED', 'CANARY_ACTIVE', 'ACTIVE', 'DISABLED', 'SUPERSEDED', 'DELETED')),
    max_failover_hops                    INTEGER NOT NULL DEFAULT 3 CHECK (max_failover_hops >= 0 AND max_failover_hops <= 5),
    request_timeout_ms                   INTEGER NOT NULL DEFAULT 60000 CHECK (request_timeout_ms >= 500 AND request_timeout_ms <= 300000),
    required_region                      VARCHAR(32),
    conditional_rules_ast_jcs            JSONB NOT NULL DEFAULT '[]'::jsonb,
    hedging_config_json                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    context_overflow_policy              VARCHAR(32) NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (context_overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_SLIDING_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL')),
    upstream_prompt_cache_policy         VARCHAR(24) NOT NULL DEFAULT 'OFF' CHECK (upstream_prompt_cache_policy IN ('OFF', 'AUTO_5M_DEFAULT', 'EXTENDED_1H_OPT_IN')),
    semantic_cache_policy_json           JSONB NOT NULL DEFAULT '{}'::jsonb,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, env_id, route_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES tanpopo.environments(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.route_policies OWNER TO tanpopo_migrator;

-- [050/129] (G3 | RC9 | RLS=TENANT) tanpopo.route_targets — Ordered deployment targets & canary weights per route (RC9 0011 + FEAT-024)
CREATE TABLE tanpopo.route_targets (
    org_id                               VARCHAR(40) NOT NULL,
    route_id                             VARCHAR(40) NOT NULL,
    deployment_id                        VARCHAR(40) NOT NULL,
    priority_order                       INTEGER NOT NULL,
    weight                               INTEGER NOT NULL DEFAULT 100 CHECK (weight >= 0),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    is_spillover_fallback                BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (org_id, route_id, deployment_id),
    FOREIGN KEY (org_id, route_id) REFERENCES tanpopo.route_policies(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, deployment_id) REFERENCES tanpopo.model_deployments(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.route_targets OWNER TO tanpopo_migrator;

-- [051/129] (G3 | RC9 | RLS=HYBRID_SYS) tanpopo.config_changelog — Monotonic configuration delta journal driving O(k_mutated) Snapshot.Refresh (RC9 0001 + 0026 + ARCH-006)
CREATE TABLE tanpopo.config_changelog (
    config_epoch                         BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY CHECK (config_epoch >= 1),
    org_id                               VARCHAR(40),
    entity_kind                          VARCHAR(32) NOT NULL,
    entity_id                            VARCHAR(128) NOT NULL,
    mutation_type                        VARCHAR(24) NOT NULL CHECK (mutation_type IN ('UPSERT', 'DELETE', 'REVOKE', 'QUARANTINE', 'KEY_ROTATE', 'SHRED')),
    emergency                            BOOLEAN NOT NULL DEFAULT FALSE,
    created_at_ms                        BIGINT NOT NULL
);
ALTER TABLE tanpopo.config_changelog OWNER TO tanpopo_migrator;

-- [052/129] (G3 | RC9 | RLS=TENANT) tanpopo.response_cache_entries — Project-DEK AEAD-encrypted exact response cache entries (RC9 0021 + FEAT-044)
CREATE TABLE tanpopo.response_cache_entries (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    cache_key_sha256                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(cache_key_sha256) = 64),
    model_deployment_id                  VARCHAR(40) NOT NULL,
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    ciphertext                           BYTEA NOT NULL,
    policy_version                       BIGINT NOT NULL DEFAULT 1 CHECK (policy_version >= 1),
    residency_zone                       VARCHAR(32) NOT NULL DEFAULT 'GLOBAL',
    created_at_ms                        BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, cache_key_sha256),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES tanpopo.environments(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.response_cache_entries OWNER TO tanpopo_migrator;

-- [053/129] (G3 | SCEN-E | RLS=TENANT) tanpopo.semantic_cache_namespaces — Tenant-isolated pluggable CACHE_STRATEGY (#5) semantic cache partitions (DOM-07, FEAT-045)
CREATE TABLE tanpopo.semantic_cache_namespaces (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    extension_installation_id            VARCHAR(40) NOT NULL,
    mode                                 VARCHAR(24) NOT NULL DEFAULT 'OFF' CHECK (mode IN ('OFF', 'SHADOW_LOG_ONLY', 'LIVE_SERVE')),
    similarity_floor_bps                 INTEGER NOT NULL DEFAULT 9500 CHECK (similarity_floor_bps >= 9500 AND similarity_floor_bps <= 10000),
    ttl_ms                               BIGINT NOT NULL DEFAULT 3600000 CHECK (ttl_ms >= 1000),
    partition_salt_sha256                VARCHAR(64) NOT NULL CHECK (pg_catalog.length(partition_salt_sha256) = 64),
    entry_count                          BIGINT NOT NULL DEFAULT 0 CHECK (entry_count >= 0),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, env_id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (extension_installation_id) REFERENCES tanpopo.extension_installations(id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.semantic_cache_namespaces OWNER TO tanpopo_migrator;

-- [054/129] (G3 | RC9 | RLS=TENANT) tanpopo.idempotency_records — Payload-fingerprinted Idempotency-Key records sealed under Project DEK (RC9 0009 + FEAT-006)
CREATE TABLE tanpopo.idempotency_records (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40) NOT NULL,
    endpoint_path                        VARCHAR(128) NOT NULL DEFAULT '/v1/chat/completions',
    endpoint_family                      VARCHAR(64) NOT NULL DEFAULT 'chat_completions',
    idempotency_key                      VARCHAR(128) NOT NULL,
    payload_sha256                       VARCHAR(64) NOT NULL CHECK (pg_catalog.length(payload_sha256) = 64),
    reservation_id                       VARCHAR(40),
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('IN_FLIGHT', 'IN_PROGRESS', 'COMPLETED', 'INDETERMINATE_CONFLICT', 'INDETERMINATE_POST_DISPATCH')),
    http_status                          INTEGER,
    response_headers_json                JSONB,
    aead_nonce                           BYTEA CHECK (aead_nonce IS NULL OR pg_catalog.octet_length(aead_nonce) <= 32),
    response_body_aead                   BYTEA,
    response_body_bytes                  BYTEA,
    created_at_ms                        BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, virtual_key_id, idempotency_key),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, virtual_key_id) REFERENCES tanpopo.virtual_keys(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.idempotency_records OWNER TO tanpopo_migrator;

-- [055/129] (G4 | RC9 | RLS=TENANT) tanpopo.budget_ledgers — Hierarchical Uint128Pico budget ledgers conserving HardCap across 7 balance buckets (RC9 0012 + 0026 + ADR-CAND-08, 22)
CREATE TABLE tanpopo.budget_ledgers (
    id                                   VARCHAR(128) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    scope_type                           VARCHAR(16) NOT NULL CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'PRINCIPAL', 'VIRTUAL_KEY')),
    scope_id                             VARCHAR(128) NOT NULL,
    period_kind                          VARCHAR(16) NOT NULL CHECK (period_kind IN ('DAILY', 'WEEKLY', 'MONTHLY', 'QUARTERLY', 'TOTAL_LIFETIME')),
    period_start_ms                      BIGINT NOT NULL,
    period_end_ms                        BIGINT NOT NULL,
    billing_timezone                     VARCHAR(64) NOT NULL DEFAULT 'UTC',
    hard_limit_picos                     NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (hard_limit_picos >= 0 AND hard_limit_picos <= 9223372036854775807999999::numeric),
    hard_limit_micros                    BIGINT NOT NULL DEFAULT 0 CHECK (hard_limit_micros >= 0),
    hard_limit_pico_rem                  INTEGER NOT NULL DEFAULT 0 CHECK (hard_limit_pico_rem >= 0 AND hard_limit_pico_rem <= 999999),
    reserved_hold_picos                  NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (reserved_hold_picos >= 0 AND reserved_hold_picos <= 9223372036854775807999999::numeric),
    reserved_hold_micros                 BIGINT NOT NULL DEFAULT 0 CHECK (reserved_hold_micros >= 0),
    reserved_hold_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (reserved_hold_pico_rem >= 0 AND reserved_hold_pico_rem <= 999999),
    settled_actual_picos                 NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_actual_picos >= 0 AND settled_actual_picos <= 9223372036854775807999999::numeric),
    settled_exact_micros                 BIGINT NOT NULL DEFAULT 0 CHECK (settled_exact_micros >= 0),
    settled_actual_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (settled_actual_pico_rem >= 0 AND settled_actual_pico_rem <= 999999),
    settled_estimated_picos              NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_estimated_picos >= 0 AND settled_estimated_picos <= 9223372036854775807999999::numeric),
    settled_estimated_micros             BIGINT NOT NULL DEFAULT 0 CHECK (settled_estimated_micros >= 0),
    settled_estimated_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (settled_estimated_pico_rem >= 0 AND settled_estimated_pico_rem <= 999999),
    settled_unreconciled_picos           NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_unreconciled_picos >= 0 AND settled_unreconciled_picos <= 9223372036854775807999999::numeric),
    settled_unreconciled_micros          BIGINT NOT NULL DEFAULT 0 CHECK (settled_unreconciled_micros >= 0),
    settled_unreconciled_pico_rem        INTEGER NOT NULL DEFAULT 0 CHECK (settled_unreconciled_pico_rem >= 0 AND settled_unreconciled_pico_rem <= 999999),
    durable_escrow_picos                 NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (durable_escrow_picos >= 0 AND durable_escrow_picos <= 9223372036854775807999999::numeric),
    durable_escrow_micros                BIGINT NOT NULL DEFAULT 0 CHECK (durable_escrow_micros >= 0),
    durable_escrow_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (durable_escrow_pico_rem >= 0 AND durable_escrow_pico_rem <= 999999),
    quarantined_uncertain_picos          NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_picos >= 0 AND quarantined_uncertain_picos <= 9223372036854775807999999::numeric),
    quarantined_uncertain_micros         BIGINT NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_micros >= 0),
    quarantined_uncertain_pico_rem       INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_pico_rem >= 0 AND quarantined_uncertain_pico_rem <= 999999),
    negative_carryover_picos             NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (negative_carryover_picos >= 0 AND negative_carryover_picos <= 9223372036854775807999999::numeric),
    negative_carryover_micros            BIGINT NOT NULL DEFAULT 0 CHECK (negative_carryover_micros >= 0),
    negative_carryover_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (negative_carryover_pico_rem >= 0 AND negative_carryover_pico_rem <= 999999),
    soft_alert_thresholds_pct_json       JSONB NOT NULL DEFAULT '[50, 80, 100]'::jsonb,
    last_alerted_threshold_pct           INTEGER NOT NULL DEFAULT 0 CHECK (last_alerted_threshold_pct >= 0),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, scope_type, scope_id, period_kind, period_start_ms),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK (period_end_ms > period_start_ms),
    CHECK (hard_limit_picos = (hard_limit_micros::numeric * 1000000) + hard_limit_pico_rem::numeric),
    CHECK (reserved_hold_picos = (reserved_hold_micros::numeric * 1000000) + reserved_hold_pico_rem::numeric),
    CHECK (settled_actual_picos = (settled_exact_micros::numeric * 1000000) + settled_actual_pico_rem::numeric),
    CHECK (settled_estimated_picos = (settled_estimated_micros::numeric * 1000000) + settled_estimated_pico_rem::numeric),
    CHECK (settled_unreconciled_picos = (settled_unreconciled_micros::numeric * 1000000) + settled_unreconciled_pico_rem::numeric),
    CHECK (durable_escrow_picos = (durable_escrow_micros::numeric * 1000000) + durable_escrow_pico_rem::numeric),
    CHECK (quarantined_uncertain_picos = (quarantined_uncertain_micros::numeric * 1000000) + quarantined_uncertain_pico_rem::numeric),
    CHECK (negative_carryover_picos = (negative_carryover_micros::numeric * 1000000) + negative_carryover_pico_rem::numeric)
);
ALTER TABLE tanpopo.budget_ledgers OWNER TO tanpopo_migrator;

-- [056/129] (G4 | RC9 | RLS=TENANT) tanpopo.budget_reservations — Phase-1 rational-ceiling pre-holds stamped with billing_period_ref_ms (RC9 0012 + ADR-CAND-08, 22, FND-005)
CREATE TABLE tanpopo.budget_reservations (
    id                                   VARCHAR(40) NOT NULL,
    request_id                           VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40) NOT NULL,
    state                                VARCHAR(36) NOT NULL CHECK (state IN ('RESERVATION_HELD', 'ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED', 'RESERVED_HOLD', 'RELEASED_UNUSED', 'STREAMING_ACCRUING', 'SETTLED_EXACT', 'SETTLED_UNMETERED_FLAGGED', 'EXPIRED_RECLAIMED')),
    hold_picos                           NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (hold_picos >= 0 AND hold_picos <= 9223372036854775807999999::numeric),
    hold_micros                          BIGINT NOT NULL DEFAULT 0 CHECK (hold_micros >= 0),
    hold_pico_rem                        INTEGER NOT NULL DEFAULT 0 CHECK (hold_pico_rem >= 0 AND hold_pico_rem <= 999999),
    billing_period_ref_ms                BIGINT NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    holder_id                            VARCHAR(128),
    fencing_epoch                        BIGINT NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1),
    dispatched_upstream                  BOOLEAN NOT NULL DEFAULT FALSE,
    lease_expires_at_ms                  BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, request_id),
    CHECK (hold_picos = (hold_micros::numeric * 1000000) + hold_pico_rem::numeric)
);
ALTER TABLE tanpopo.budget_reservations OWNER TO tanpopo_migrator;

-- [057/129] (G4 | RC9 | RLS=TENANT) tanpopo.budget_reservation_ledgers — Join mapping reservations across ancestor/descendant budget ledgers (RC9 0012 + 0026)
CREATE TABLE tanpopo.budget_reservation_ledgers (
    org_id                               VARCHAR(40) NOT NULL,
    reservation_id                       VARCHAR(40) NOT NULL,
    ledger_id                            VARCHAR(128) NOT NULL,
    held_picos                           NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (held_picos >= 0 AND held_picos <= 9223372036854775807999999::numeric),
    held_micros                          BIGINT NOT NULL DEFAULT 0 CHECK (held_micros >= 0),
    held_pico_rem                        INTEGER NOT NULL DEFAULT 0 CHECK (held_pico_rem >= 0 AND held_pico_rem <= 999999),
    billing_period_ref_ms                BIGINT NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    PRIMARY KEY (org_id, reservation_id, ledger_id),
    FOREIGN KEY (org_id, reservation_id) REFERENCES tanpopo.budget_reservations(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, ledger_id) REFERENCES tanpopo.budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (held_picos = (held_micros::numeric * 1000000) + held_pico_rem::numeric)
);
ALTER TABLE tanpopo.budget_reservation_ledgers OWNER TO tanpopo_migrator;

-- [058/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.budget_lease_allocations — Epoch-fenced pod/cell/Valkey budget slice leases with EXPIRED_UNCERTAIN_QUARANTINED conservation (ADR-CAND-22, DOC-03 §2.2)
CREATE TABLE tanpopo.budget_lease_allocations (
    org_id                               VARCHAR(40) NOT NULL,
    ledger_id                            VARCHAR(128) NOT NULL,
    holder_kind                          VARCHAR(24) NOT NULL CHECK (holder_kind IN ('DP_POD', 'REGIONAL_CELL', 'VALKEY_LWM_POOL')),
    holder_id                            VARCHAR(128) NOT NULL,
    fencing_epoch                        BIGINT NOT NULL CHECK (fencing_epoch >= 1),
    valkey_run_id                        VARCHAR(64),
    parent_cell_id                       VARCHAR(64),
    granted_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (granted_picos >= 0 AND granted_picos <= 9223372036854775807999999::numeric),
    granted_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (granted_micros >= 0),
    granted_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (granted_pico_rem >= 0 AND granted_pico_rem <= 999999),
    settled_from_slice_picos             NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_from_slice_picos >= 0 AND settled_from_slice_picos <= 9223372036854775807999999::numeric),
    settled_from_slice_micros            BIGINT NOT NULL DEFAULT 0 CHECK (settled_from_slice_micros >= 0),
    settled_from_slice_rem               INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_rem >= 0 AND settled_from_slice_rem <= 999999),
    quarantined_picos                    NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (quarantined_picos >= 0 AND quarantined_picos <= 9223372036854775807999999::numeric),
    quarantined_micros                   BIGINT NOT NULL DEFAULT 0 CHECK (quarantined_micros >= 0),
    quarantined_pico_rem                 INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_pico_rem >= 0 AND quarantined_pico_rem <= 999999),
    state                                VARCHAR(36) NOT NULL CHECK (state IN ('ACTIVE', 'LWM_DRAINING', 'SURRENDERED', 'EXPIRED_UNCERTAIN_QUARANTINED', 'SETTLED_UNRECONCILED_EXPOSURE')),
    lease_expires_at_ms                  BIGINT NOT NULL,
    quarantine_deadline_ms               BIGINT,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, ledger_id, holder_kind, holder_id, fencing_epoch),
    FOREIGN KEY (org_id, ledger_id) REFERENCES tanpopo.budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (granted_picos = (granted_micros::numeric * 1000000) + granted_pico_rem::numeric),
    CHECK (settled_from_slice_picos = (settled_from_slice_micros::numeric * 1000000) + settled_from_slice_rem::numeric),
    CHECK (quarantined_picos = (quarantined_micros::numeric * 1000000) + quarantined_pico_rem::numeric)
);
ALTER TABLE tanpopo.budget_lease_allocations OWNER TO tanpopo_migrator;

-- [059/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.budget_escrows — Durable long-lived escrows for /v1/batches, /v1/realtime, async media, A2A trees & eval runs (ADR-CAND-22, BRULE-018, LC-05)
CREATE TABLE tanpopo.budget_escrows (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40),
    ledger_id                            VARCHAR(128) NOT NULL,
    escrow_kind                          VARCHAR(24) NOT NULL CHECK (escrow_kind IN ('BATCH_ESCROW', 'SESSION_ESCROW', 'TREE_ESCROW', 'MEDIA_ESCROW', 'EVAL_ESCROW')),
    owner_resource_id                    VARCHAR(64) NOT NULL,
    billing_period_ref_ms                BIGINT NOT NULL,
    escrowed_picos                       NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (escrowed_picos >= 0 AND escrowed_picos <= 9223372036854775807999999::numeric),
    escrowed_micros                      BIGINT NOT NULL DEFAULT 0 CHECK (escrowed_micros >= 0),
    escrowed_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_pico_rem >= 0 AND escrowed_pico_rem <= 999999),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settled_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    released_picos                       NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (released_picos >= 0 AND released_picos <= 9223372036854775807999999::numeric),
    released_micros                      BIGINT NOT NULL DEFAULT 0 CHECK (released_micros >= 0),
    released_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (released_pico_rem >= 0 AND released_pico_rem <= 999999),
    state                                VARCHAR(32) NOT NULL DEFAULT 'ESCROW_ACTIVE' CHECK (state IN ('ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES tanpopo.budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos = (escrowed_micros::numeric * 1000000) + escrowed_pico_rem::numeric),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric),
    CHECK (released_picos = (released_micros::numeric * 1000000) + released_pico_rem::numeric)
);
ALTER TABLE tanpopo.budget_escrows OWNER TO tanpopo_migrator;

-- [060/129] (G4 | RC9 | RLS=TENANT) tanpopo.valkey_hold_checkpoints — Periodic SQL checkpoints of Valkey LWM hold pools bound to valkey_run_id (RC9 0012 + 0026 + ADR-CAND-22)
CREATE TABLE tanpopo.valkey_hold_checkpoints (
    org_id                               VARCHAR(40) NOT NULL,
    ledger_id                            VARCHAR(128) NOT NULL,
    node_id                              VARCHAR(64) NOT NULL,
    valkey_run_id                        VARCHAR(64) NOT NULL DEFAULT '',
    fencing_epoch                        BIGINT NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1),
    active_hold_picos                    NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (active_hold_picos >= 0 AND active_hold_picos <= 9223372036854775807999999::numeric),
    active_hold_micro_usd                BIGINT NOT NULL DEFAULT 0 CHECK (active_hold_micro_usd >= 0),
    active_hold_pico_rem                 INTEGER NOT NULL DEFAULT 0 CHECK (active_hold_pico_rem >= 0 AND active_hold_pico_rem <= 999999),
    active_inflight_streams              INTEGER NOT NULL DEFAULT 0 CHECK (active_inflight_streams >= 0),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, ledger_id, node_id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES tanpopo.budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (active_hold_picos = (active_hold_micro_usd::numeric * 1000000) + active_hold_pico_rem::numeric)
);
ALTER TABLE tanpopo.valkey_hold_checkpoints OWNER TO tanpopo_migrator;

-- [061/129] (G4 | RC9 | RLS=TENANT) tanpopo.usage_settlements — Append-only immutable financial settlement ledger (monthly partitioned on PG16; RC9 0012 + ADR-CAND-08, BRULE-018, 020)
CREATE TABLE tanpopo.usage_settlements (
    id                                   VARCHAR(40) NOT NULL,
    settled_at_ms                        BIGINT NOT NULL,
    billing_period_ref_ms                BIGINT NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    request_id                           VARCHAR(40) NOT NULL,
    reservation_id                       VARCHAR(40),
    org_id                               VARCHAR(40) NOT NULL,
    org_unit_id                          VARCHAR(40),
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40) NOT NULL,
    subject_pseudonym                    VARCHAR(40),
    cost_center                          VARCHAR(64),
    causal_root_id                       VARCHAR(64),
    is_leaf_execution                    BOOLEAN NOT NULL DEFAULT TRUE,
    plane                                VARCHAR(16) NOT NULL CHECK (plane IN ('PROVIDER', 'MCP', 'A2A')),
    deployment_id                        VARCHAR(40),
    logical_model_slug                   VARCHAR(128),
    rate_card_version_id                 VARCHAR(40),
    capacity_tier                        VARCHAR(24) NOT NULL DEFAULT 'PAYG' CHECK (capacity_tier IN ('PAYG', 'PROVISIONED', 'PAYG_SPILLOVER', 'BATCH')),
    billing_mode                         VARCHAR(24) NOT NULL CHECK (billing_mode IN ('COMMERCIAL_API', 'SELF_HOSTED_INFRA')),
    usage_accuracy                       VARCHAR(24) NOT NULL CHECK (usage_accuracy IN ('EXACT', 'ACTUAL', 'ESTIMATED', 'UNMETERED_FLAGGED', 'UNRECONCILED')),
    input_tokens                         BIGINT NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens                        BIGINT NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens                    BIGINT NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cache_write_tokens                   BIGINT NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    reasoning_tokens                     BIGINT NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
    platform_fee_bps                     INTEGER NOT NULL DEFAULT 0 CHECK (platform_fee_bps >= 0 AND platform_fee_bps <= 10000),
    media_usage_json                     JSONB NOT NULL DEFAULT '{}'::jsonb,
    applied_pricing_snapshot_json        JSONB NOT NULL DEFAULT '{}'::jsonb,
    total_cost_picos                     NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (total_cost_picos >= 0 AND total_cost_picos <= 9223372036854775807999999::numeric),
    total_cost_micros                    BIGINT NOT NULL DEFAULT 0 CHECK (total_cost_micros >= 0),
    total_cost_pico_rem                  INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_pico_rem >= 0 AND total_cost_pico_rem <= 999999),
    PRIMARY KEY (org_id, id, settled_at_ms),
    UNIQUE (org_id, request_id, settled_at_ms),
    CHECK (total_cost_picos = (total_cost_micros::numeric * 1000000) + total_cost_pico_rem::numeric)
) PARTITION BY RANGE (settled_at_ms);
ALTER TABLE tanpopo.usage_settlements OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.usage_settlements_2026_11 PARTITION OF tanpopo.usage_settlements FOR VALUES FROM (1793491200000) TO (1796083200000);
ALTER TABLE tanpopo.usage_settlements_2026_11 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.usage_settlements_2026_12 PARTITION OF tanpopo.usage_settlements FOR VALUES FROM (1796083200000) TO (1798761600000);
ALTER TABLE tanpopo.usage_settlements_2026_12 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.usage_settlements_2027_01 PARTITION OF tanpopo.usage_settlements FOR VALUES FROM (1798761600000) TO (1801440000000);
ALTER TABLE tanpopo.usage_settlements_2027_01 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.usage_settlements_default PARTITION OF tanpopo.usage_settlements DEFAULT;
ALTER TABLE tanpopo.usage_settlements_default OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_usage_settlements_immutable
BEFORE UPDATE OR DELETE ON tanpopo.usage_settlements
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [062/129] (G4 | RC9 | RLS=TENANT) tanpopo.usage_rollups_hourly — Watermarked hourly FinOps rollups bounded by MaxDecimal38Picos with overflow-safe floor micros (RC9 0012 + SPEC-RECON-03)
CREATE TABLE tanpopo.usage_rollups_hourly (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40) NOT NULL,
    logical_model_slug                   VARCHAR(128) NOT NULL,
    bucket_start_ms                      BIGINT NOT NULL,
    request_count                        BIGINT NOT NULL DEFAULT 0 CHECK (request_count >= 0),
    exact_picos                          NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (exact_picos >= 0 AND exact_picos <= 99999999999999999999999999999999999999::numeric),
    exact_micro_usd                      BIGINT DEFAULT 0 CHECK (exact_micro_usd IS NULL OR (exact_micro_usd >= 0)),
    exact_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (exact_pico_rem >= 0 AND exact_pico_rem <= 999999),
    estimated_picos                      NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (estimated_picos >= 0 AND estimated_picos <= 99999999999999999999999999999999999999::numeric),
    estimated_micro_usd                  BIGINT DEFAULT 0 CHECK (estimated_micro_usd IS NULL OR (estimated_micro_usd >= 0)),
    estimated_pico_rem                   INTEGER NOT NULL DEFAULT 0 CHECK (estimated_pico_rem >= 0 AND estimated_pico_rem <= 999999),
    unreconciled_picos                   NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (unreconciled_picos >= 0 AND unreconciled_picos <= 99999999999999999999999999999999999999::numeric),
    unreconciled_micro_usd               BIGINT DEFAULT 0 CHECK (unreconciled_micro_usd IS NULL OR (unreconciled_micro_usd >= 0)),
    unreconciled_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (unreconciled_pico_rem >= 0 AND unreconciled_pico_rem <= 999999),
    total_cost_picos                     NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (total_cost_picos >= 0 AND total_cost_picos <= 99999999999999999999999999999999999999::numeric),
    total_floor_micros                   BIGINT DEFAULT 0 CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0)),
    total_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999),
    micros_projection_overflowed         BOOLEAN NOT NULL DEFAULT FALSE,
    unmetered_request_count              BIGINT NOT NULL DEFAULT 0 CHECK (unmetered_request_count >= 0),
    input_tokens_sum                     BIGINT NOT NULL DEFAULT 0 CHECK (input_tokens_sum >= 0),
    output_tokens_sum                    BIGINT NOT NULL DEFAULT 0 CHECK (output_tokens_sum >= 0),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.usage_rollups_hourly OWNER TO tanpopo_migrator;

-- [063/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.rollup_watermarks — Dirty-org watermark cursor for O(k_active_orgs) rollup.Aggregator folding (ARCH-003, SPEC-RECON-05, FEAT-039)
CREATE TABLE tanpopo.rollup_watermarks (
    org_id                               VARCHAR(40) NOT NULL,
    pipeline_name                        VARCHAR(32) NOT NULL DEFAULT 'HOURLY_FINOPS',
    last_settled_at_ms                   BIGINT NOT NULL DEFAULT 0 CHECK (last_settled_at_ms >= 0),
    last_settlement_id                   VARCHAR(40) NOT NULL DEFAULT '',
    dirty_since_ms                       BIGINT,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, pipeline_name),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.rollup_watermarks OWNER TO tanpopo_migrator;

-- [064/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.finops_period_seals — Cryptographically signed JCS+Ed25519 gateway-metered billing period seals (DOM-06, FEAT-042, SPEC-RECON-03, LC-05)
CREATE TABLE tanpopo.finops_period_seals (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    ledger_id                            VARCHAR(128) NOT NULL,
    period_start_ms                      BIGINT NOT NULL,
    period_end_ms                        BIGINT NOT NULL,
    billing_timezone                     VARCHAR(64) NOT NULL,
    settled_actual_picos                 NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_actual_picos >= 0 AND settled_actual_picos <= 99999999999999999999999999999999999999::numeric),
    settled_actual_floor_micros          BIGINT CHECK (settled_actual_floor_micros IS NULL OR (settled_actual_floor_micros >= 0)),
    settled_estimated_picos              NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_estimated_picos >= 0 AND settled_estimated_picos <= 99999999999999999999999999999999999999::numeric),
    settled_estimated_floor_micros       BIGINT CHECK (settled_estimated_floor_micros IS NULL OR (settled_estimated_floor_micros >= 0)),
    settled_unreconciled_picos           NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_unreconciled_picos >= 0 AND settled_unreconciled_picos <= 99999999999999999999999999999999999999::numeric),
    total_cost_picos                     NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (total_cost_picos >= 0 AND total_cost_picos <= 99999999999999999999999999999999999999::numeric),
    total_floor_micros                   BIGINT CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0)),
    total_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999),
    micros_projection_overflowed         BOOLEAN NOT NULL DEFAULT FALSE,
    settlement_row_count                 BIGINT NOT NULL DEFAULT 0 CHECK (settlement_row_count >= 0),
    state                                VARCHAR(36) NOT NULL DEFAULT 'PERIOD_SEALED_GATEWAY_METERED' CHECK (state IN ('PERIOD_SEALED_GATEWAY_METERED')),
    receipt_jcs_json                     JSONB NOT NULL,
    receipt_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(receipt_jcs_sha256) = 64),
    ed25519_key_id                       VARCHAR(64) NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    sealed_by_principal_id               VARCHAR(40) NOT NULL,
    sealed_at_ms                         BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, ledger_id, period_start_ms),
    FOREIGN KEY (org_id, ledger_id) REFERENCES tanpopo.budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
ALTER TABLE tanpopo.finops_period_seals OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_finops_period_seals_immutable
BEFORE UPDATE OR DELETE ON tanpopo.finops_period_seals
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [065/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.invoice_reconciliation_imports — Out-of-band external vendor invoice/CUR/FOCUS reconciliation imports (DOM-06, FEAT-043, SPEC-RECON-03, 05)
CREATE TABLE tanpopo.invoice_reconciliation_imports (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    vendor_kind                          VARCHAR(64) NOT NULL,
    invoice_period_start_ms              BIGINT NOT NULL,
    invoice_period_end_ms                BIGINT NOT NULL,
    maturity_window                      VARCHAR(24) NOT NULL CHECK (maturity_window IN ('PROVISIONAL_24H', 'FINAL_MATURE')),
    source_sha256                        VARCHAR(64) NOT NULL CHECK (pg_catalog.length(source_sha256) = 64),
    vendor_total_picos                   NUMERIC(38, 0) NOT NULL CHECK (vendor_total_picos >= 0 AND vendor_total_picos <= 99999999999999999999999999999999999999::numeric),
    vendor_total_floor_micros            BIGINT CHECK (vendor_total_floor_micros IS NULL OR (vendor_total_floor_micros >= 0)),
    gateway_total_picos                  NUMERIC(38, 0) NOT NULL CHECK (gateway_total_picos >= 0 AND gateway_total_picos <= 99999999999999999999999999999999999999::numeric),
    gateway_total_floor_micros           BIGINT CHECK (gateway_total_floor_micros IS NULL OR (gateway_total_floor_micros >= 0)),
    micros_projection_overflowed         BOOLEAN NOT NULL DEFAULT FALSE,
    variance_line_count                  INTEGER NOT NULL DEFAULT 0 CHECK (variance_line_count >= 0),
    flagged_line_count                   INTEGER NOT NULL DEFAULT 0 CHECK (flagged_line_count >= 0),
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PROVISIONAL', 'INVOICE_RECONCILED', 'INVOICE_VARIANCE_FLAGGED')),
    imported_by_principal_id             VARCHAR(40) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.invoice_reconciliation_imports OWNER TO tanpopo_migrator;

-- [066/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.invoice_variance_lines — Per-model/date signed Int128Pico variance lines enforcing canonical +0 (DOC-03 §2.2, SPEC-RECON-01, FEAT-043)
CREATE TABLE tanpopo.invoice_variance_lines (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    import_id                            VARCHAR(40) NOT NULL,
    connection_id                        VARCHAR(40) NOT NULL,
    logical_model_slug                   VARCHAR(128) NOT NULL,
    usage_date_utc                       VARCHAR(10) NOT NULL CHECK (pg_catalog.length(usage_date_utc) = 10),
    gateway_settled_picos                NUMERIC(38, 0) NOT NULL CHECK (gateway_settled_picos >= 0 AND gateway_settled_picos <= 99999999999999999999999999999999999999::numeric),
    vendor_billed_picos                  NUMERIC(38, 0) NOT NULL CHECK (vendor_billed_picos >= 0 AND vendor_billed_picos <= 99999999999999999999999999999999999999::numeric),
    variance_is_negative                 BOOLEAN NOT NULL DEFAULT FALSE,
    variance_picos_mag                   NUMERIC(38, 0) NOT NULL CHECK (variance_picos_mag >= 0 AND variance_picos_mag <= 99999999999999999999999999999999999999::numeric),
    variance_bps                         INTEGER NOT NULL,
    reconciliation_state                 VARCHAR(32) NOT NULL CHECK (reconciliation_state IN ('PROVISIONAL', 'INVOICE_RECONCILED', 'INVOICE_VARIANCE_FLAGGED')),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id, import_id) REFERENCES tanpopo.invoice_reconciliation_imports(org_id, id) ON DELETE CASCADE,
    CHECK (NOT (variance_is_negative IS TRUE AND variance_picos_mag = 0))
);
ALTER TABLE tanpopo.invoice_variance_lines OWNER TO tanpopo_migrator;

-- [067/129] (G4 | SCEN-E | RLS=TENANT) tanpopo.cost_anomalies — EWMA burn-rate spike & unmetered spend anomaly detections (DOM-06, FEAT-039)
CREATE TABLE tanpopo.cost_anomalies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    scope_type                           VARCHAR(16) NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'VIRTUAL_KEY', 'ROUTE')),
    scope_id                             VARCHAR(128) NOT NULL,
    anomaly_kind                         VARCHAR(32) NOT NULL CHECK (anomaly_kind IN ('BURN_RATE_SPIKE', 'UNMETERED_SPEND', 'QUARANTINED_LEASE_EXPOSURE', 'RETRY_AMPLIFICATION')),
    severity                             VARCHAR(16) NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    baseline_hourly_picos                NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (baseline_hourly_picos >= 0 AND baseline_hourly_picos <= 99999999999999999999999999999999999999::numeric),
    observed_hourly_picos                NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (observed_hourly_picos >= 0 AND observed_hourly_picos <= 99999999999999999999999999999999999999::numeric),
    spike_ratio_bps                      INTEGER NOT NULL CHECK (spike_ratio_bps >= 0),
    state                                VARCHAR(24) NOT NULL DEFAULT 'OPEN' CHECK (state IN ('OPEN', 'ACKNOWLEDGED', 'RESOLVED')),
    detected_at_ms                       BIGINT NOT NULL,
    acknowledged_by_principal_id         VARCHAR(40),
    acknowledged_at_ms                   BIGINT,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.cost_anomalies OWNER TO tanpopo_migrator;

-- [068/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.tenant_staged_files — In-boundary 64 KiB + 4 KiB-overlap AES-256-GCM staged /v1/files metadata (ADR-CAND-25, DOC-07 §1, FEAT-126, LC-07)
CREATE TABLE tanpopo.tenant_staged_files (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    pinned_connection_id                 VARCHAR(40),
    created_by_vkey_id                   VARCHAR(40),
    purpose                              VARCHAR(32) NOT NULL CHECK (purpose IN ('batch', 'batch_output', 'assistants', 'vision', 'audio', 'ocr', 'eval_cassette')),
    filename_sanitized                   VARCHAR(255) NOT NULL,
    detected_mime_type                   VARCHAR(128) NOT NULL,
    plaintext_size_bytes                 BIGINT NOT NULL CHECK (plaintext_size_bytes >= 0),
    ciphertext_size_bytes                BIGINT NOT NULL CHECK (ciphertext_size_bytes >= 0),
    chunk_count                          INTEGER NOT NULL CHECK (chunk_count >= 0),
    plaintext_sha256                     VARCHAR(64) CHECK (plaintext_sha256 IS NULL OR pg_catalog.length(plaintext_sha256) = 64),
    aead_suite                           VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_suite IN ('AES-256-GCM-RANDNONCE')),
    wrapped_file_dek                     BYTEA NOT NULL CHECK (pg_catalog.octet_length(wrapped_file_dek) <= 256),
    project_dek_generation               BIGINT NOT NULL CHECK (project_dek_generation >= 1),
    staging_backend                      VARCHAR(24) NOT NULL CHECK (staging_backend IN ('LOCAL_QUOTA_FS', 'OBJECT_STORE_S3', 'OBJECT_STORE_GCS', 'OBJECT_STORE_AZURE')),
    staging_object_key                   TEXT NOT NULL,
    dlp_verdict                          VARCHAR(32) NOT NULL CHECK (dlp_verdict IN ('PENDING', 'CLEAN_READY', 'REDACTED_READY', 'QUARANTINED_DLP', 'MALWARE_REJECTED')),
    state                                VARCHAR(24) NOT NULL CHECK (state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'QUARANTINED_DLP', 'EXPIRING', 'SHREDDED_DELETED')),
    upstream_provider_refs               JSONB NOT NULL DEFAULT '[]'::jsonb,
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.tenant_staged_files OWNER TO tanpopo_migrator;

-- [069/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.batch_jobs — Asynchronous /v1/batches & background /v1/responses jobs backed by BATCH_ESCROW (DOC-07 §1, FEAT-125, LC-06)
CREATE TABLE tanpopo.batch_jobs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    dialect                              VARCHAR(32) NOT NULL CHECK (dialect IN ('OPENAI_BATCH', 'ANTHROPIC_BATCH', 'GEMINI_BATCH', 'RESPONSES_BACKGROUND')),
    pinned_connection_id                 VARCHAR(40) NOT NULL,
    input_file_id                        VARCHAR(40),
    output_file_id                       VARCHAR(40),
    error_file_id                        VARCHAR(40),
    upstream_batch_id                    VARCHAR(128),
    escrow_id                            VARCHAR(40) NOT NULL,
    rate_card_version_id                 VARCHAR(40) NOT NULL,
    escrowed_picos                       NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (escrowed_picos >= 0 AND escrowed_picos <= 9223372036854775807999999::numeric),
    escrowed_micros                      BIGINT NOT NULL DEFAULT 0 CHECK (escrowed_micros >= 0),
    escrowed_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_pico_rem >= 0 AND escrowed_pico_rem <= 999999),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settled_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    settlement_state                     VARCHAR(24) NOT NULL DEFAULT 'ESCROW_ACTIVE' CHECK (settlement_state IN ('ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED')),
    total_items                          INTEGER NOT NULL DEFAULT 0 CHECK (total_items >= 0),
    succeeded_items                      INTEGER NOT NULL DEFAULT 0 CHECK (succeeded_items >= 0),
    billed_failed_items                  INTEGER NOT NULL DEFAULT 0 CHECK (billed_failed_items >= 0),
    unexecuted_items                     INTEGER NOT NULL DEFAULT 0 CHECK (unexecuted_items >= 0),
    state                                VARCHAR(24) NOT NULL CHECK (state IN ('VALIDATING', 'QUEUED', 'IN_PROGRESS', 'CANCELLING', 'FINALIZING', 'COMPLETED', 'FAILED', 'CANCELLED', 'EXPIRED')),
    completion_window_ms                 BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    settled_at_ms                        BIGINT,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES tanpopo.budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos = (escrowed_micros::numeric * 1000000) + escrowed_pico_rem::numeric),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric)
);
ALTER TABLE tanpopo.batch_jobs OWNER TO tanpopo_migrator;

-- [070/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.batch_job_items — Per-item execution & incurred-usage outcomes within a batch job (DOC-07 §1, SPEC-RECON-05, BRULE-018)
CREATE TABLE tanpopo.batch_job_items (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    batch_id                             VARCHAR(40) NOT NULL,
    custom_id                            VARCHAR(128) NOT NULL,
    line_index                           INTEGER NOT NULL CHECK (line_index >= 0),
    execution_outcome                    VARCHAR(32) NOT NULL CHECK (execution_outcome IN ('PENDING', 'SUCCEEDED', 'FAILED_BILLED', 'FAILED_UNEXECUTED', 'CANCELLED_UNEXECUTED', 'CONTINUED_POST_CANCEL')),
    input_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens                        INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    reasoning_tokens                     INTEGER NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
    item_cost_picos                      NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (item_cost_picos >= 0 AND item_cost_picos <= 9223372036854775807999999::numeric),
    PRIMARY KEY (org_id, project_id, batch_id, line_index),
    UNIQUE (org_id, project_id, batch_id, custom_id),
    FOREIGN KEY (org_id, project_id, batch_id) REFERENCES tanpopo.batch_jobs(org_id, project_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.batch_job_items OWNER TO tanpopo_migrator;

-- [071/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.realtime_sessions — Capability-gated /v1/realtime sessions separating connect_token TTL from max_session_end_ms (ADR-CAND-23, DOC-07 §1, LC-08)
CREATE TABLE tanpopo.realtime_sessions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40) NOT NULL,
    mode                                 VARCHAR(32) NOT NULL CHECK (mode IN ('DIRECT_EPHEMERAL_BROKER', 'GOVERNED_BIDI_PROXY')),
    connection_id                        VARCHAR(40) NOT NULL,
    escrow_id                            VARCHAR(40) NOT NULL,
    connect_token_expires_at_ms          BIGINT NOT NULL,
    max_session_end_ms                   BIGINT NOT NULL,
    resume_ticket_hmac                   VARCHAR(64) CHECK (resume_ticket_hmac IS NULL OR pg_catalog.length(resume_ticket_hmac) = 64),
    audio_input_millis                   BIGINT NOT NULL DEFAULT 0 CHECK (audio_input_millis >= 0),
    audio_output_millis                  BIGINT NOT NULL DEFAULT 0 CHECK (audio_output_millis >= 0),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settlement_accuracy                  VARCHAR(24) NOT NULL DEFAULT 'PROJECTED' CHECK (settlement_accuracy IN ('PROJECTED', 'ACTUAL', 'ESTIMATED', 'UNRECONCILED')),
    state                                VARCHAR(40) NOT NULL CHECK (state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING', 'COMPLETED', 'TERMINATED_POLICY', 'FAILED', 'CONNECT_TOKEN_EXPIRED_UNREDEEMED', 'ASSET_TTL_EXPIRED')),
    created_at_ms                        BIGINT NOT NULL,
    closed_at_ms                         BIGINT,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, escrow_id) REFERENCES tanpopo.budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_session_end_ms >= connect_token_expires_at_ms),
    CHECK (connect_token_expires_at_ms > created_at_ms AND connect_token_expires_at_ms <= created_at_ms + 60000)
);
ALTER TABLE tanpopo.realtime_sessions OWNER TO tanpopo_migrator;

-- [072/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.media_async_jobs — Asynchronous video generation & batch audio synthesis jobs (DOC-07 §1, FEAT-128, LC-08)
CREATE TABLE tanpopo.media_async_jobs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    modality                             VARCHAR(32) NOT NULL CHECK (modality IN ('VIDEO_GENERATION', 'AUDIO_BATCH_SYNTHESIS')),
    connection_id                        VARCHAR(40) NOT NULL,
    escrow_id                            VARCHAR(40) NOT NULL,
    staged_output_file_id                VARCHAR(40),
    rendered_duration_ms                 BIGINT NOT NULL DEFAULT 0 CHECK (rendered_duration_ms >= 0),
    resolution_tier                      VARCHAR(32) NOT NULL,
    state                                VARCHAR(40) NOT NULL CHECK (state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING', 'COMPLETED', 'TERMINATED_POLICY', 'FAILED', 'CONNECT_TOKEN_EXPIRED_UNREDEEMED', 'ASSET_TTL_EXPIRED')),
    asset_expires_at_ms                  BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, escrow_id) REFERENCES tanpopo.budget_escrows(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.media_async_jobs OWNER TO tanpopo_migrator;

-- [073/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.conversation_threads — Opt-in TTL-bounded Project-DEK encrypted conversation threads (DEC-CAND-06=A, DOC-07 §1, FEAT-130)
CREATE TABLE tanpopo.conversation_threads (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    owner_vkey_id                        VARCHAR(40) NOT NULL,
    subject_pseudonym                    VARCHAR(40),
    head_turn_seq                        INTEGER NOT NULL DEFAULT 0 CHECK (head_turn_seq >= 0),
    total_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.conversation_threads OWNER TO tanpopo_migrator;

-- [074/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.conversation_items — Encrypted turn items & opaque vendor reasoning signatures inside opt-in threads (DOC-07 §1, FEAT-130)
CREATE TABLE tanpopo.conversation_items (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    thread_id                            VARCHAR(40) NOT NULL,
    turn_seq                             INTEGER NOT NULL CHECK (turn_seq >= 1),
    response_id                          VARCHAR(40) NOT NULL,
    vendor_sig_family                    VARCHAR(32) NOT NULL DEFAULT 'NONE' CHECK (vendor_sig_family IN ('NONE', 'OPENAI_ENCRYPTED_REASONING', 'ANTHROPIC_THINKING_SIG', 'GEMINI_THOUGHT_SIG')),
    aead_ciphertext                      BYTEA NOT NULL,
    token_count                          INTEGER NOT NULL CHECK (token_count >= 0),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, thread_id, turn_seq),
    UNIQUE (org_id, project_id, response_id),
    FOREIGN KEY (org_id, project_id, thread_id) REFERENCES tanpopo.conversation_threads(org_id, project_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.conversation_items OWNER TO tanpopo_migrator;

-- [075/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.rag_knowledge_sources — Caller-ACL-governed external RAG vector connector configurations; 0 local unencrypted vectors (DOC-07 §1, FEAT-133, REJ-006)
CREATE TABLE tanpopo.rag_knowledge_sources (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    connector_ext_id                     VARCHAR(40) NOT NULL,
    backend_kind                         VARCHAR(32) NOT NULL CHECK (backend_kind IN ('PGVECTOR', 'QDRANT', 'WEAVIATE', 'OPENSEARCH', 'CUSTOM_CONNECTOR')),
    endpoint_url                         VARCHAR(512) NOT NULL,
    secret_slot_id                       VARCHAR(40) NOT NULL,
    embedding_family                     VARCHAR(64) NOT NULL,
    embedding_dimensions                 INTEGER NOT NULL CHECK (embedding_dimensions >= 1),
    require_caller_acl                   BOOLEAN NOT NULL DEFAULT TRUE,
    max_subrequests                      INTEGER NOT NULL DEFAULT 2 CHECK (max_subrequests >= 1 AND max_subrequests <= 5),
    timeout_ms                           INTEGER NOT NULL DEFAULT 100 CHECK (timeout_ms >= 10 AND timeout_ms <= 5000),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, secret_slot_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.rag_knowledge_sources OWNER TO tanpopo_migrator;

-- [076/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.rag_index_bindings — Route-to-RAG knowledge source grounding bindings (DOC-07 §1, FEAT-133)
CREATE TABLE tanpopo.rag_index_bindings (
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    route_id                             VARCHAR(40) NOT NULL,
    source_id                            VARCHAR(40) NOT NULL,
    top_k                                INTEGER NOT NULL DEFAULT 5 CHECK (top_k >= 1 AND top_k <= 50),
    min_similarity_bps                   INTEGER NOT NULL DEFAULT 7500 CHECK (min_similarity_bps >= 0 AND min_similarity_bps <= 10000),
    grounding_mode                       VARCHAR(24) NOT NULL DEFAULT 'STRICT_GROUNDING' CHECK (grounding_mode IN ('STRICT_GROUNDING', 'BEST_EFFORT_ENRICH')),
    PRIMARY KEY (org_id, project_id, route_id, source_id),
    FOREIGN KEY (org_id, route_id) REFERENCES tanpopo.route_policies(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, source_id) REFERENCES tanpopo.rag_knowledge_sources(org_id, project_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.rag_index_bindings OWNER TO tanpopo_migrator;

-- [077/129] (G5 | SCEN-E | RLS=TENANT) tanpopo.context_compaction_policies — Deterministic context-window overflow & compaction policies (DOC-07 §1, FEAT-131, BRULE-042)
CREATE TABLE tanpopo.context_compaction_policies (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    overflow_policy                      VARCHAR(32) NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL')),
    preserve_system_turns                BOOLEAN NOT NULL DEFAULT TRUE,
    preserve_tool_pairs                  BOOLEAN NOT NULL DEFAULT TRUE,
    target_utilization_bps               INTEGER NOT NULL DEFAULT 8000 CHECK (target_utilization_bps >= 2500 AND target_utilization_bps <= 9500),
    count_tokens_rpm_limit               INTEGER NOT NULL DEFAULT 120 CHECK (count_tokens_rpm_limit >= 1),
    PRIMARY KEY (org_id, project_id, id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.context_compaction_policies OWNER TO tanpopo_migrator;

-- [078/129] (G6 | RC9 | RLS=TENANT) tanpopo.mcp_servers — Dual-stack MCP servers supporting 2025-* stateful & 2026-07-28 stateless Streamable HTTP + stdio (RC9 0018 + FEAT-075..082, LC-14)
CREATE TABLE tanpopo.mcp_servers (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    server_slug                          VARCHAR(64) NOT NULL CHECK (server_slug NOT LIKE '%!_!_%' ESCAPE '!'),
    display_name                         VARCHAR(128) NOT NULL CHECK (pg_catalog.length(pg_catalog.btrim(display_name)) > 0),
    transport_kind                       VARCHAR(24) NOT NULL CHECK (transport_kind IN ('STREAMABLE_HTTP', 'STATELESS_HTTP_2026', 'SIDECAR_STDIO', 'TOOL_CONNECTOR_EXT')),
    protocol_version                     VARCHAR(16) NOT NULL DEFAULT '2026-07-28',
    endpoint_url                         TEXT NOT NULL,
    allow_private_ip                     BOOLEAN NOT NULL DEFAULT FALSE,
    allowed_cidrs_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    origin_allowlist_json                JSONB NOT NULL DEFAULT '[]'::jsonb,
    credential_id                        VARCHAR(40),
    obo_audience_uri                     TEXT,
    is_external_third_party              BOOLEAN NOT NULL DEFAULT FALSE,
    pinning_mode                         VARCHAR(32) NOT NULL DEFAULT 'STRICT_LOCK' CHECK (pinning_mode IN ('STRICT_LOCK', 'SHADOW_TWIN_CANARY', 'AUTO_REPIN_BENIGN_INTERNAL', 'WARN_ONLY')),
    status                               VARCHAR(32) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('REGISTERED_UNPROBED', 'ACTIVE_PINNED', 'DRIFT_DETECTED_SHADOW', 'DRIFT_QUARANTINED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'ACTIVE', 'SUSPENDED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, server_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT,
    CHECK (NOT (is_external_third_party IS TRUE AND pinning_mode = 'AUTO_REPIN_BENIGN_INTERNAL'))
);
ALTER TABLE tanpopo.mcp_servers OWNER TO tanpopo_migrator;

-- [079/129] (G6 | RC9 | RLS=TENANT) tanpopo.mcp_tools — MCP tool catalog defaulting unknown operations to mutating/restricted (RC9 0018 + FEAT-076, BRULE-037, 038)
CREATE TABLE tanpopo.mcp_tools (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    tool_name                            VARCHAR(128) NOT NULL,
    side_effect_class                    VARCHAR(24) NOT NULL DEFAULT 'mutating' CHECK (side_effect_class IN ('read_only', 'mutating', 'destructive', 'RESTRICTED')),
    admin_verified_read_only             BOOLEAN NOT NULL DEFAULT FALSE,
    approved_schema_sha256               VARCHAR(64) NOT NULL CHECK (pg_catalog.length(approved_schema_sha256) = 64),
    observed_schema_sha256               VARCHAR(64) NOT NULL CHECK (pg_catalog.length(observed_schema_sha256) = 64),
    schema_drift_locked                  BOOLEAN NOT NULL DEFAULT FALSE,
    tool_schema_json                     JSONB NOT NULL,
    output_schema_json                   JSONB NOT NULL DEFAULT '{}'::jsonb,
    annotations_json                     JSONB NOT NULL DEFAULT '{}'::jsonb,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, mcp_server_id, tool_name),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES tanpopo.mcp_servers(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.mcp_tools OWNER TO tanpopo_migrator;

-- [080/129] (G6 | RC9 | RLS=TENANT) tanpopo.mcp_tool_grants — Least-privilege per-VKey/env MCP tool grants (RC9 0018 + FEAT-080, BRULE-039)
CREATE TABLE tanpopo.mcp_tool_grants (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40),
    mcp_tool_id                          VARCHAR(40) NOT NULL,
    granted_by_principal_id              VARCHAR(40),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, env_id, virtual_key_id, mcp_tool_id),
    FOREIGN KEY (granted_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES tanpopo.environments(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, virtual_key_id) REFERENCES tanpopo.virtual_keys(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, mcp_tool_id) REFERENCES tanpopo.mcp_tools(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.mcp_tool_grants OWNER TO tanpopo_migrator;

-- [081/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.mcp_sessions — Pooled upstream 2025-* MCP session cache eliminating 4-RPC-per-call overhead (DOM-12, FEAT-075)
CREATE TABLE tanpopo.mcp_sessions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40),
    obo_subject_hash                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(obo_subject_hash) = 64),
    protocol_version                     VARCHAR(16) NOT NULL CHECK (protocol_version IN ('2025-03-26', '2025-06-18', '2025-11-25', '2026-07-28')),
    sealed_upstream_session_blob         BYTEA NOT NULL CHECK (pg_catalog.octet_length(sealed_upstream_session_blob) <= 4096),
    sealed_session_nonce                 BYTEA NOT NULL CHECK (pg_catalog.octet_length(sealed_session_nonce) <= 32),
    negotiated_capabilities_json         JSONB NOT NULL DEFAULT '{}'::jsonb,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'EXPIRED', 'INVALIDATED')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    last_used_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES tanpopo.mcp_servers(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.mcp_sessions OWNER TO tanpopo_migrator;

-- [082/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.mcp_tool_pins — RFC 8785 JCS cryptographic tool schema pins covering inputSchema, outputSchema & annotations (DOM-12, FEAT-076, LC-14)
CREATE TABLE tanpopo.mcp_tool_pins (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    tool_name                            VARCHAR(128) NOT NULL,
    schema_pin_sha256                    VARCHAR(64) NOT NULL CHECK (pg_catalog.length(schema_pin_sha256) = 64),
    canonical_tool_jcs                   JSONB NOT NULL,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE_PINNED' CHECK (state IN ('ACTIVE_PINNED', 'SUPERSEDED', 'REVOKED')),
    pinned_by_principal_id               VARCHAR(40) NOT NULL,
    approved_by_principal_id             VARCHAR(40),
    pinned_at_ms                         BIGINT NOT NULL,
    superseded_at_ms                     BIGINT,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES tanpopo.mcp_servers(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.mcp_tool_pins OWNER TO tanpopo_migrator;

-- [083/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.mcp_drift_reports — Shadow Twin AST drift classification & rug-pull detection reports (INN-11, FEAT-076, LC-14)
CREATE TABLE tanpopo.mcp_drift_reports (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    mcp_server_id                        VARCHAR(40) NOT NULL,
    tool_name                            VARCHAR(128) NOT NULL,
    expected_pin_sha256                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(expected_pin_sha256) = 64),
    observed_pin_sha256                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(observed_pin_sha256) = 64),
    drift_class                          VARCHAR(32) NOT NULL CHECK (drift_class IN ('BENIGN_ADDITIVE', 'BREAKING_CONTRACT', 'SUSPECTED_RUG_PULL_HIGH_RISK')),
    ast_diff_jcs                         JSONB NOT NULL DEFAULT '{}'::jsonb,
    affected_vkey_count                  INTEGER NOT NULL DEFAULT 0 CHECK (affected_vkey_count >= 0),
    resolution_state                     VARCHAR(24) NOT NULL DEFAULT 'OPEN_QUARANTINED' CHECK (resolution_state IN ('OPEN_QUARANTINED', 'SHADOW_CANARY', 'APPROVED_REPINNED', 'REJECTED_BLOCKED')),
    resolved_by_principal_id             VARCHAR(40),
    detected_at_ms                       BIGINT NOT NULL,
    resolved_at_ms                       BIGINT,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES tanpopo.mcp_servers(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.mcp_drift_reports OWNER TO tanpopo_migrator;

-- [084/129] (G6 | RC9 | RLS=HYBRID_SYS) tanpopo.approval_requests — SM-06 parameter-bound HITL approval requests (RC9 0019 + 0020 + FEAT-078, FEAT-115)
CREATE TABLE tanpopo.approval_requests (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    project_id                           VARCHAR(40),
    action_kind                          VARCHAR(32) NOT NULL CHECK (action_kind IN ('MCP_DESTRUCTIVE_CALL', 'EXTENSION_ESCALATION', 'BUDGET_OVERRIDE', 'DEBUG_CAPTURE_ENABLE', 'A2A_HIGH_RISK_DELEGATION')),
    requester_virtual_key_id             VARCHAR(40),
    requester_principal_id               VARCHAR(40),
    requester_credential_principal_id    VARCHAR(40),
    approved_mcp_server_id               VARCHAR(40),
    approved_mcp_tool_id                 VARCHAR(40),
    approved_schema_sha256               VARCHAR(64) CHECK (approved_schema_sha256 IS NULL OR pg_catalog.length(approved_schema_sha256) = 64),
    target_identifier                    VARCHAR(160) NOT NULL,
    payload_preview_json                 TEXT NOT NULL,
    params_jcs_sha256                    VARCHAR(64) NOT NULL CHECK (pg_catalog.length(params_jcs_sha256) = 64),
    state                                VARCHAR(24) NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING', 'APPROVED', 'CONSUMED', 'REJECTED', 'EXPIRED', 'CANCELLED')),
    pre_approval_token_hash              BYTEA CHECK (pre_approval_token_hash IS NULL OR pg_catalog.octet_length(pre_approval_token_hash) <= 32),
    decided_by_principal_id              VARCHAR(40),
    decision_reason                      TEXT,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    decided_at_ms                        BIGINT,
    consumed_at_ms                       BIGINT,
    PRIMARY KEY (id),
    UNIQUE (pre_approval_token_hash),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (requester_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL,
    FOREIGN KEY (decided_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, requester_virtual_key_id) REFERENCES tanpopo.virtual_keys(org_id, id) ON DELETE RESTRICT,
    CHECK (decided_by_principal_id IS NULL OR ((requester_principal_id IS NULL OR decided_by_principal_id <> requester_principal_id) AND (requester_credential_principal_id IS NULL OR decided_by_principal_id <> requester_credential_principal_id)))
);
ALTER TABLE tanpopo.approval_requests OWNER TO tanpopo_migrator;

-- [085/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.causal_trees — Cross-plane LLM <-> MCP <-> A2A causal execution trees & 1-click swarm abort fences (INN-10, FEAT-087, BRULE-020, 040)
CREATE TABLE tanpopo.causal_trees (
    id                                   VARCHAR(64) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    root_request_id                      VARCHAR(40) NOT NULL,
    root_plane                           VARCHAR(16) NOT NULL CHECK (root_plane IN ('PROVIDER', 'MCP', 'A2A')),
    initiator_vkey_id                    VARCHAR(40) NOT NULL,
    tree_escrow_id                       VARCHAR(40) NOT NULL,
    max_hops                             INTEGER NOT NULL DEFAULT 5 CHECK (max_hops >= 1 AND max_hops <= 5),
    max_tree_budget_picos                NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (max_tree_budget_picos >= 0 AND max_tree_budget_picos <= 9223372036854775807999999::numeric),
    max_tree_budget_micros               BIGINT NOT NULL DEFAULT 0 CHECK (max_tree_budget_micros >= 0),
    max_tree_budget_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (max_tree_budget_pico_rem >= 0 AND max_tree_budget_pico_rem <= 999999),
    settled_leaf_picos                   NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_leaf_picos >= 0 AND settled_leaf_picos <= 9223372036854775807999999::numeric),
    settled_leaf_micros                  BIGINT NOT NULL DEFAULT 0 CHECK (settled_leaf_micros >= 0),
    settled_leaf_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_leaf_pico_rem >= 0 AND settled_leaf_pico_rem <= 999999),
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'COMPLETED', 'SWARM_ABORTED', 'BUDGET_EXHAUSTED', 'DEADLINE_EXCEEDED')),
    deadline_at_ms                       BIGINT NOT NULL,
    aborted_by_principal_id              VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, tree_escrow_id) REFERENCES tanpopo.budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_tree_budget_picos = (max_tree_budget_micros::numeric * 1000000) + max_tree_budget_pico_rem::numeric),
    CHECK (settled_leaf_picos = (settled_leaf_micros::numeric * 1000000) + settled_leaf_pico_rem::numeric)
);
ALTER TABLE tanpopo.causal_trees OWNER TO tanpopo_migrator;

-- [086/129] (G6 | RC9 | RLS=TENANT) tanpopo.agent_endpoints — Official LF A2A v1.0.0 registered agent endpoints with JCS+JWS signed AgentCards & reversible RC9 backup (RC9 0022 + ADR-CAND-26A, FEAT-084)
CREATE TABLE tanpopo.agent_endpoints (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    agent_slug                           VARCHAR(64) NOT NULL,
    endpoint_url                         TEXT NOT NULL,
    allow_private_ip                     BOOLEAN NOT NULL DEFAULT FALSE,
    allowed_cidrs_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    credential_id                        VARCHAR(40),
    data_region                          VARCHAR(32) NOT NULL,
    a2a_spec_version                     VARCHAR(16) NOT NULL DEFAULT '1.0',
    agent_card_json                      JSONB NOT NULL,
    card_jcs_sha256                      VARCHAR(64) CHECK (card_jcs_sha256 IS NULL OR pg_catalog.length(card_jcs_sha256) = 64),
    card_jws_signatures_json             JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_callback_domains_json        JSONB NOT NULL DEFAULT '[]'::jsonb,
    legacy_rc9_agent_card_backup_json    TEXT,
    max_delegation_hops                  INTEGER NOT NULL DEFAULT 5 CHECK (max_delegation_hops >= 1 AND max_delegation_hops <= 5),
    status                               VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, agent_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.agent_endpoints OWNER TO tanpopo_migrator;

-- [087/129] (G6 | RC9 | RLS=TENANT) tanpopo.a2a_tasks — Official Linux Foundation A2A v1.0.0 delegated tasks across all 8 canonical TASK_STATE_* states (RC9 0022 + 0027 + ADR-CAND-26A, LC-15)
CREATE TABLE tanpopo.a2a_tasks (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    agent_endpoint_id                    VARCHAR(40) NOT NULL,
    caller_virtual_key_id                VARCHAR(40) NOT NULL,
    parent_task_id                       VARCHAR(40),
    context_id                           VARCHAR(64),
    trace_root_id                        VARCHAR(64) NOT NULL,
    causal_root_id                       VARCHAR(64),
    tree_escrow_id                       VARCHAR(40),
    hop_count                            INTEGER NOT NULL DEFAULT 1 CHECK (hop_count >= 1 AND hop_count <= 5),
    call_chain_ids_json                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    sub_budget_cap_picos                 NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (sub_budget_cap_picos >= 0 AND sub_budget_cap_picos <= 9223372036854775807999999::numeric),
    sub_budget_cap_micros                BIGINT NOT NULL DEFAULT 0 CHECK (sub_budget_cap_micros >= 0),
    sub_budget_cap_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (sub_budget_cap_pico_rem >= 0 AND sub_budget_cap_pico_rem <= 999999),
    settled_cost_picos                   NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_cost_picos >= 0 AND settled_cost_picos <= 9223372036854775807999999::numeric),
    settled_cost_micros                  BIGINT NOT NULL DEFAULT 0 CHECK (settled_cost_micros >= 0),
    settled_cost_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_cost_pico_rem >= 0 AND settled_cost_pico_rem <= 999999),
    reservation_id                       VARCHAR(40),
    enforced_region                      VARCHAR(32),
    artifacts_json                       JSONB NOT NULL DEFAULT '[]'::jsonb,
    history_messages_aead                BYTEA,
    downstream_cancel_status             VARCHAR(32) NOT NULL DEFAULT '',
    downstream_cancel_detail             TEXT NOT NULL DEFAULT '',
    state                                VARCHAR(36) NOT NULL DEFAULT 'TASK_STATE_SUBMITTED' CHECK (state IN ('TASK_STATE_SUBMITTED', 'TASK_STATE_WORKING', 'TASK_STATE_INPUT_REQUIRED', 'TASK_STATE_AUTH_REQUIRED', 'TASK_STATE_COMPLETED', 'TASK_STATE_CANCELED', 'TASK_STATE_FAILED', 'TASK_STATE_REJECTED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    completed_at_ms                      BIGINT,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES tanpopo.environments(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, agent_endpoint_id) REFERENCES tanpopo.agent_endpoints(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, caller_virtual_key_id) REFERENCES tanpopo.virtual_keys(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, parent_task_id) REFERENCES tanpopo.a2a_tasks(org_id, id) ON DELETE RESTRICT,
    CHECK (sub_budget_cap_picos = (sub_budget_cap_micros::numeric * 1000000) + sub_budget_cap_pico_rem::numeric),
    CHECK (settled_cost_picos = (settled_cost_micros::numeric * 1000000) + settled_cost_pico_rem::numeric)
);
ALTER TABLE tanpopo.a2a_tasks OWNER TO tanpopo_migrator;

-- [088/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.a2a_push_configs — SSRF-guarded LF A2A v1.0.0 pushNotificationConfigs bound to transactional outbox (ADR-CAND-26A, FEAT-086)
CREATE TABLE tanpopo.a2a_push_configs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    task_id                              VARCHAR(40) NOT NULL,
    callback_url                         TEXT NOT NULL,
    signing_secret_credential_id         VARCHAR(40) NOT NULL,
    auth_header_scheme                   VARCHAR(32) NOT NULL DEFAULT 'HMAC_SHA256',
    allow_private_ip                     BOOLEAN NOT NULL DEFAULT FALSE,
    allowed_cidrs_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    state                                VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'PAUSED', 'REVOKED')),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, task_id) REFERENCES tanpopo.a2a_tasks(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, signing_secret_credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.a2a_push_configs OWNER TO tanpopo_migrator;

-- [089/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.prompt_templates — Project-scoped native prompt registry templates (DOM-14, FEAT-088, LC-16)
CREATE TABLE tanpopo.prompt_templates (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    slug                                 VARCHAR(128) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    description                          TEXT NOT NULL DEFAULT '',
    latest_version_num                   INTEGER NOT NULL DEFAULT 0 CHECK (latest_version_num >= 0),
    state                                VARCHAR(32) NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'PUBLISHED_IMMUTABLE', 'ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED', 'ARCHIVED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by_principal_id              VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.prompt_templates OWNER TO tanpopo_migrator;

-- [090/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.prompt_versions — Append-only immutable Project-DEK encrypted prompt versions (DOM-14, FEAT-088, BRULE-041, LC-16)
CREATE TABLE tanpopo.prompt_versions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    template_id                          VARCHAR(40) NOT NULL,
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    content_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(content_jcs_sha256) = 64),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_template_aead              BYTEA NOT NULL,
    variables_schema_json                JSONB NOT NULL DEFAULT '{}'::jsonb,
    model_hints_json                     JSONB NOT NULL DEFAULT '{}'::jsonb,
    state                                VARCHAR(32) NOT NULL DEFAULT 'PUBLISHED_IMMUTABLE' CHECK (state IN ('PUBLISHED_IMMUTABLE', 'DEPRECATED', 'ARCHIVED')),
    published_by_principal_id            VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, template_id, version_num),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES tanpopo.prompt_templates(org_id, project_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.prompt_versions OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_prompt_versions_immutable
BEFORE UPDATE OR DELETE ON tanpopo.prompt_versions
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [091/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.prompt_aliases — O(1) mutable environment alias pointers (dev/staging/prod) over immutable prompt_versions (DOM-14, FEAT-090, LC-16)
CREATE TABLE tanpopo.prompt_aliases (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    template_id                          VARCHAR(40) NOT NULL,
    alias_slug                           VARCHAR(64) NOT NULL,
    version_id                           VARCHAR(40) NOT NULL,
    canary_version_id                    VARCHAR(40),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    eval_run_receipt_id                  VARCHAR(40),
    state                                VARCHAR(32) NOT NULL DEFAULT 'ALIAS_BOUND_ACTIVE' CHECK (state IN ('ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_by_principal_id              VARCHAR(40),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, template_id, alias_slug),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES tanpopo.prompt_templates(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, version_id) REFERENCES tanpopo.prompt_versions(org_id, project_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.prompt_aliases OWNER TO tanpopo_migrator;

-- [092/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.system_preambles — Non-security governance system preambles injected via CONTEXT_TRANSFORMER (DOM-14, FEAT-089, SPEC-RECON-05, BRULE-036)
CREATE TABLE tanpopo.system_preambles (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    scope_type                           VARCHAR(16) NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'ROUTE')),
    scope_id                             VARCHAR(128) NOT NULL,
    name                                 VARCHAR(128) NOT NULL,
    position                             VARCHAR(24) NOT NULL DEFAULT 'PREPEND_SYSTEM' CHECK (position IN ('PREPEND_SYSTEM', 'APPEND_SYSTEM')),
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_preamble_aead              BYTEA NOT NULL,
    content_sha256                       VARCHAR(64) NOT NULL CHECK (pg_catalog.length(content_sha256) = 64),
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    priority_order                       INTEGER NOT NULL DEFAULT 100 CHECK (priority_order >= 0),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.system_preambles OWNER TO tanpopo_migrator;

-- [093/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.eval_suites — Gateway-native budget-capped evaluation suite definitions (DEC-CAND-10=A, DOM-15, FEAT-091..094, LC-17)
CREATE TABLE tanpopo.eval_suites (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    slug                                 VARCHAR(128) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    eval_mode                            VARCHAR(32) NOT NULL CHECK (eval_mode IN ('DETERMINISTIC_CASSETTE', 'SHADOW_CANARY', 'ONLINE_STRUCTURAL', 'EXTERNAL_RED_TEAM')),
    target_route_id                      VARCHAR(40),
    default_max_budget_picos             NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (default_max_budget_picos >= 0 AND default_max_budget_picos <= 9223372036854775807999999::numeric),
    default_max_budget_micros            BIGINT NOT NULL DEFAULT 0 CHECK (default_max_budget_micros >= 0),
    default_max_budget_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (default_max_budget_pico_rem >= 0 AND default_max_budget_pico_rem <= 999999),
    pass_threshold_bps                   INTEGER NOT NULL DEFAULT 9500 CHECK (pass_threshold_bps >= 0 AND pass_threshold_bps <= 10000),
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    CHECK (default_max_budget_picos = (default_max_budget_micros::numeric * 1000000) + default_max_budget_pico_rem::numeric)
);
ALTER TABLE tanpopo.eval_suites OWNER TO tanpopo_migrator;

-- [094/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.eval_cases — Project-DEK encrypted golden test cases within an evaluation suite (DOM-15, FEAT-091, SPEC-RECON-05)
CREATE TABLE tanpopo.eval_cases (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    suite_id                             VARCHAR(40) NOT NULL,
    case_slug                            VARCHAR(128) NOT NULL,
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_case_aead                  BYTEA NOT NULL,
    expected_rubric_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    case_sha256                          VARCHAR(64) NOT NULL CHECK (pg_catalog.length(case_sha256) = 64),
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, suite_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, suite_id, case_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES tanpopo.eval_suites(org_id, project_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.eval_cases OWNER TO tanpopo_migrator;

-- [095/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.eval_runs — Budget-capped evaluation suite runs enforcing settled + active_reserved + next <= max_suite_budget (DOM-15, FEAT-091..094, LC-17)
CREATE TABLE tanpopo.eval_runs (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    suite_id                             VARCHAR(40) NOT NULL,
    candidate_deployment_id              VARCHAR(40),
    prompt_version_id                    VARCHAR(40),
    escrow_id                            VARCHAR(40) NOT NULL,
    max_suite_budget_picos               NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (max_suite_budget_picos >= 0 AND max_suite_budget_picos <= 9223372036854775807999999::numeric),
    max_suite_budget_micros              BIGINT NOT NULL DEFAULT 0 CHECK (max_suite_budget_micros >= 0),
    max_suite_budget_pico_rem            INTEGER NOT NULL DEFAULT 0 CHECK (max_suite_budget_pico_rem >= 0 AND max_suite_budget_pico_rem <= 999999),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settled_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    active_reserved_picos                NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (active_reserved_picos >= 0 AND active_reserved_picos <= 9223372036854775807999999::numeric),
    active_reserved_micros               BIGINT NOT NULL DEFAULT 0 CHECK (active_reserved_micros >= 0),
    active_reserved_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (active_reserved_pico_rem >= 0 AND active_reserved_pico_rem <= 999999),
    total_cases                          INTEGER NOT NULL DEFAULT 0 CHECK (total_cases >= 0),
    passed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (passed_cases >= 0),
    failed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (failed_cases >= 0),
    pass_rate_bps                        INTEGER NOT NULL DEFAULT 0 CHECK (pass_rate_bps >= 0 AND pass_rate_bps <= 10000),
    state                                VARCHAR(32) NOT NULL DEFAULT 'QUEUED' CHECK (state IN ('QUEUED', 'RUNNING_BUDGET_CAPPED', 'PASSED', 'FAILED_THRESHOLD', 'HALTED_BUDGET_CAP', 'ABORTED')),
    triggered_by_principal_id            VARCHAR(40),
    started_at_ms                        BIGINT NOT NULL,
    completed_at_ms                      BIGINT,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES tanpopo.eval_suites(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES tanpopo.budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_suite_budget_picos = (max_suite_budget_micros::numeric * 1000000) + max_suite_budget_pico_rem::numeric),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric),
    CHECK (active_reserved_picos = (active_reserved_micros::numeric * 1000000) + active_reserved_pico_rem::numeric)
);
ALTER TABLE tanpopo.eval_runs OWNER TO tanpopo_migrator;

-- [096/129] (G6 | SCEN-E | RLS=TENANT) tanpopo.eval_case_results — Per-case deterministic rubric & structural scoring results (DOM-15, FEAT-091..094, SPEC-RECON-05)
CREATE TABLE tanpopo.eval_case_results (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    run_id                               VARCHAR(40) NOT NULL,
    case_id                              VARCHAR(40) NOT NULL,
    request_id                           VARCHAR(40),
    verdict                              VARCHAR(24) NOT NULL CHECK (verdict IN ('PASS', 'FAIL', 'SKIPPED_BUDGET_CAP', 'ERROR_BLOCKED')),
    score_bps                            INTEGER NOT NULL DEFAULT 0 CHECK (score_bps >= 0 AND score_bps <= 10000),
    latency_ms                           INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    incurred_cost_picos                  NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (incurred_cost_picos >= 0 AND incurred_cost_picos <= 9223372036854775807999999::numeric),
    incurred_cost_micros                 BIGINT NOT NULL DEFAULT 0 CHECK (incurred_cost_micros >= 0),
    incurred_cost_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (incurred_cost_pico_rem >= 0 AND incurred_cost_pico_rem <= 999999),
    failure_diagnostic_code              VARCHAR(64),
    evaluated_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, run_id, id),
    FOREIGN KEY (org_id, project_id, run_id) REFERENCES tanpopo.eval_runs(org_id, project_id, id) ON DELETE CASCADE,
    CHECK (incurred_cost_picos = (incurred_cost_micros::numeric * 1000000) + incurred_cost_pico_rem::numeric)
);
ALTER TABLE tanpopo.eval_case_results OWNER TO tanpopo_migrator;

-- [097/129] (G7 | RC9 | RLS=TENANT) tanpopo.org_extension_policies — Per-organization extension enablement & 5-tier trust ceiling policies (RC9 0006 + 0008 + FEAT-108)
CREATE TABLE tanpopo.org_extension_policies (
    org_id                               VARCHAR(40) NOT NULL,
    package_id                           VARCHAR(40) NOT NULL,
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    org_owner_opt_in                     BOOLEAN NOT NULL DEFAULT FALSE,
    pinned_installation_id               VARCHAR(40),
    max_allowed_trust_tier               VARCHAR(32) NOT NULL DEFAULT 'UNVERIFIED' CHECK (max_allowed_trust_tier IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED')),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, package_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (package_id) REFERENCES tanpopo.extension_packages(id) ON DELETE CASCADE,
    FOREIGN KEY (pinned_installation_id) REFERENCES tanpopo.extension_installations(id) ON DELETE SET NULL
);
ALTER TABLE tanpopo.org_extension_policies OWNER TO tanpopo_migrator;

-- [098/129] (G7 | RC9 | RLS=GLOBAL_RO_CAT) tanpopo.extension_revocations — Signed TUF anti-rollback extension revocation records (RC9 0006 + FEAT-109)
CREATE TABLE tanpopo.extension_revocations (
    id                                   VARCHAR(40) NOT NULL,
    package_slug                         VARCHAR(160) NOT NULL,
    version_or_sha256                    VARCHAR(128) NOT NULL,
    severity                             VARCHAR(32) NOT NULL CHECK (severity IN ('CRITICAL', 'CRITICAL_MALICIOUS', 'HIGH', 'VULNERABILITY_HIGH', 'VULNERABLE_UPGRADE_ADVISED')),
    version_serial                       BIGINT NOT NULL CHECK (version_serial >= 1),
    reason                               TEXT NOT NULL,
    feed_expires_at_ms                   BIGINT NOT NULL,
    imported_at_ms                       BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (package_slug, version_or_sha256)
);
ALTER TABLE tanpopo.extension_revocations OWNER TO tanpopo_migrator;

-- [099/129] (G7 | RC9 | RLS=GLOBAL_OPS) tanpopo.extension_revocation_actions — Executed auto-quarantine actions triggered by extension revocations (RC9 0017 + FEAT-109)
CREATE TABLE tanpopo.extension_revocation_actions (
    id                                   VARCHAR(40) NOT NULL,
    installation_id                      VARCHAR(40) NOT NULL,
    package_slug                         VARCHAR(160) NOT NULL,
    version_or_sha256                    VARCHAR(128) NOT NULL,
    severity                             VARCHAR(32) NOT NULL CHECK (severity IN ('CRITICAL', 'CRITICAL_MALICIOUS')),
    reason                               TEXT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    completed_at_ms                      BIGINT,
    PRIMARY KEY (id),
    UNIQUE (installation_id, package_slug, version_or_sha256),
    FOREIGN KEY (installation_id) REFERENCES tanpopo.extension_installations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.extension_revocation_actions OWNER TO tanpopo_migrator;

-- [100/129] (G7 | RC9 | RLS=GLOBAL_OPS) tanpopo.marketplace_feed_cursors — TUF anti-freeze & anti-rollback monotonic marketplace feed cursors (RC9 0017 + FEAT-109, 111)
CREATE TABLE tanpopo.marketplace_feed_cursors (
    feed_kind                            VARCHAR(24) NOT NULL CHECK (feed_kind IN ('index', 'revocations', 'advisories')),
    version_serial                       BIGINT NOT NULL CHECK (version_serial >= 1),
    timestamp_version                    BIGINT NOT NULL DEFAULT 1 CHECK (timestamp_version >= 1),
    snapshot_version                     BIGINT NOT NULL DEFAULT 1 CHECK (snapshot_version >= 1),
    feed_expires_at_ms                   BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (feed_kind)
);
ALTER TABLE tanpopo.marketplace_feed_cursors OWNER TO tanpopo_migrator;

-- [101/129] (G7 | RC9 | RLS=GLOBAL_RO_CAT) tanpopo.marketplace_index_entries — Static curated marketplace index entries (RC9 0017 + FEAT-105, 106)
CREATE TABLE tanpopo.marketplace_index_entries (
    package_slug                         VARCHAR(160) NOT NULL,
    version                              VARCHAR(64) NOT NULL,
    digest                               VARCHAR(64) NOT NULL CHECK (pg_catalog.length(digest) = 64),
    oci_uri                              TEXT NOT NULL,
    trust_tier                           VARCHAR(32) NOT NULL DEFAULT 'OFFICIAL' CHECK (trust_tier IN ('OFFICIAL', 'VERIFIED_PARTNER', 'PRIVATE_ENTERPRISE', 'COMMUNITY_REVIEWED', 'UNVERIFIED')),
    yanked                               BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (package_slug, version)
);
ALTER TABLE tanpopo.marketplace_index_entries OWNER TO tanpopo_migrator;

-- [102/129] (G7 | RC9 | RLS=TENANT) tanpopo.request_traces_meta — Zero-prompt-byte 12-stage request waterfall metadata (monthly partitioned on PG16; RC9 0013 + FEAT-047, 048, BRULE-025)
CREATE TABLE tanpopo.request_traces_meta (
    request_id                           VARCHAR(40) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    started_at_ms                        BIGINT NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    env_id                               VARCHAR(40) NOT NULL,
    virtual_key_id                       VARCHAR(40),
    subject_pseudonym                    VARCHAR(40),
    causal_root_id                       VARCHAR(64),
    entry_point                          VARCHAR(24) NOT NULL CHECK (entry_point IN ('unified_http', 'native_http', 'mcp_http', 'a2a_http', 'playground', 'batch_worker', 'realtime_ws', 'eval_runner')),
    otel_trace_id                        VARCHAR(32) CHECK (otel_trace_id IS NULL OR pg_catalog.length(otel_trace_id) = 32),
    route_slug                           VARCHAR(128),
    selected_deployment_id               VARCHAR(40),
    connection_id                        VARCHAR(40),
    extension_installation_id            VARCHAR(40),
    extension_version_id                 VARCHAR(40),
    failover_attempts                    INTEGER NOT NULL DEFAULT 0 CHECK (failover_attempts >= 0),
    http_status                          INTEGER NOT NULL,
    canonical_error_code                 VARCHAR(64),
    proxy_overhead_us                    INTEGER NOT NULL CHECK (proxy_overhead_us >= 0),
    ttft_ms                              INTEGER,
    total_duration_ms                    INTEGER NOT NULL CHECK (total_duration_ms >= 0),
    settled_picos                        NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_picos >= 0 AND settled_picos <= 9223372036854775807999999::numeric),
    settled_micros                       BIGINT NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    cost_state                           VARCHAR(24) NOT NULL DEFAULT 'NONE' CHECK (cost_state IN ('NONE', 'ACTUAL', 'ESTIMATED', 'UNRECONCILED')),
    waterfall_stages_json                JSONB NOT NULL DEFAULT '[]'::jsonb,
    PRIMARY KEY (org_id, request_id, created_at_ms),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric)
) PARTITION BY RANGE (created_at_ms);
ALTER TABLE tanpopo.request_traces_meta OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.request_traces_meta_2026_11 PARTITION OF tanpopo.request_traces_meta FOR VALUES FROM (1793491200000) TO (1796083200000);
ALTER TABLE tanpopo.request_traces_meta_2026_11 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.request_traces_meta_2026_12 PARTITION OF tanpopo.request_traces_meta FOR VALUES FROM (1796083200000) TO (1798761600000);
ALTER TABLE tanpopo.request_traces_meta_2026_12 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.request_traces_meta_2027_01 PARTITION OF tanpopo.request_traces_meta FOR VALUES FROM (1798761600000) TO (1801440000000);
ALTER TABLE tanpopo.request_traces_meta_2027_01 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.request_traces_meta_default PARTITION OF tanpopo.request_traces_meta DEFAULT;
ALTER TABLE tanpopo.request_traces_meta_default OWNER TO tanpopo_migrator;

-- [103/129] (G7 | RC9 | RLS=TENANT) tanpopo.debug_payload_blobs — Legacy/Four-Eyes Project-DEK encrypted <=256 KiB <=72h debug blobs (RC9 0013 + FEAT-134)
CREATE TABLE tanpopo.debug_payload_blobs (
    request_id                           VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    aead_alg                             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BYTEA NOT NULL CHECK (pg_catalog.octet_length(nonce) <= 32),
    encrypted_payload_aead               BYTEA NOT NULL CHECK (pg_catalog.octet_length(encrypted_payload_aead) <= 262144),
    created_at_ms                        BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, request_id),
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    CHECK (expires_at_ms > created_at_ms AND expires_at_ms <= created_at_ms + 259200000)
);
ALTER TABLE tanpopo.debug_payload_blobs OWNER TO tanpopo_migrator;

-- [104/129] (G7 | SCEN-E | RLS=HYBRID_SYS) tanpopo.audit_chain_heads — O(1) row-locked per-org & SYSTEM JCS hash-chain tips eliminating O(M_partitions) scan (ARCH-010, FEAT-070)
CREATE TABLE tanpopo.audit_chain_heads (
    chain_key                            VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    last_seq_no                          BIGINT NOT NULL CHECK (last_seq_no >= 0),
    last_entry_hash                      VARCHAR(64) NOT NULL CHECK (pg_catalog.length(last_entry_hash) = 64),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (chain_key),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE RESTRICT,
    CHECK ((org_id IS NULL AND chain_key = 'SYSTEM') OR (org_id IS NOT NULL AND chain_key = org_id))
);
ALTER TABLE tanpopo.audit_chain_heads OWNER TO tanpopo_migrator;

-- [105/129] (G7 | SCEN-E | RLS=HYBRID_SYS) tanpopo.audit_partition_seals — Ed25519-signed terminal hash seals for detached/archived monthly audit_events partitions (ARCH-010, ADR-CAND-24, FEAT-051, 070)
CREATE TABLE tanpopo.audit_partition_seals (
    partition_name                       VARCHAR(64) NOT NULL,
    chain_key                            VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    window_from_ms                       BIGINT NOT NULL,
    window_to_ms                         BIGINT NOT NULL,
    first_seq_no                         BIGINT NOT NULL CHECK (first_seq_no >= 1),
    terminal_seq_no                      BIGINT NOT NULL CHECK (terminal_seq_no >= 1),
    prev_partition_terminal_hash         VARCHAR(64) NOT NULL CHECK (pg_catalog.length(prev_partition_terminal_hash) = 64),
    terminal_entry_hash                  VARCHAR(64) NOT NULL CHECK (pg_catalog.length(terminal_entry_hash) = 64),
    event_count                          BIGINT NOT NULL CHECK (event_count >= 1),
    ed25519_key_id                       VARCHAR(64) NOT NULL,
    ed25519_seal_sig_b64                 TEXT NOT NULL,
    sealed_at_ms                         BIGINT NOT NULL,
    PRIMARY KEY (partition_name, chain_key),
    CHECK (terminal_seq_no >= first_seq_no AND window_to_ms > window_from_ms),
    CHECK (ed25519_seal_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_seal_sig_b64, 'base64')) = 64)
);
ALTER TABLE tanpopo.audit_partition_seals OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_audit_partition_seals_immutable
BEFORE UPDATE OR DELETE ON tanpopo.audit_partition_seals
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [106/129] (G7 | RC9 | RLS=HYBRID_SYS) tanpopo.audit_events — Append-only immutable RFC 8785 JCS hash-chained ORG & SYSTEM audit log (monthly partitioned on PG16; RC9 0014 + 0026 + FEAT-070)
CREATE TABLE tanpopo.audit_events (
    id                                   VARCHAR(40) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    org_id                               VARCHAR(40),
    chain_key                            VARCHAR(40) NOT NULL,
    seq_no                               BIGINT NOT NULL CHECK (seq_no >= 1),
    actor_kind                           VARCHAR(24) NOT NULL,
    actor_id                             VARCHAR(64) NOT NULL,
    entry_point                          VARCHAR(24) NOT NULL CHECK (entry_point IN ('admin_api', 'cli', 'gitops_boot', 'system_reaper', 'data_plane_guard', 'scim_api', 'fleet_courier')),
    event_type                           VARCHAR(64) NOT NULL,
    target_type                          VARCHAR(32) NOT NULL,
    target_id                            VARCHAR(128) NOT NULL,
    request_id                           VARCHAR(40),
    metadata_json                        JSONB NOT NULL,
    prev_hash                            VARCHAR(64) NOT NULL CHECK (pg_catalog.length(prev_hash) = 64),
    entry_hash                           VARCHAR(64) NOT NULL CHECK (pg_catalog.length(entry_hash) = 64),
    PRIMARY KEY (chain_key, seq_no, created_at_ms),
    UNIQUE (id, created_at_ms),
    CHECK ((org_id IS NULL AND chain_key = 'SYSTEM') OR (org_id IS NOT NULL AND chain_key = org_id))
) PARTITION BY RANGE (created_at_ms);
ALTER TABLE tanpopo.audit_events OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.audit_events_2026_11 PARTITION OF tanpopo.audit_events FOR VALUES FROM (1793491200000) TO (1796083200000);
ALTER TABLE tanpopo.audit_events_2026_11 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.audit_events_2026_12 PARTITION OF tanpopo.audit_events FOR VALUES FROM (1796083200000) TO (1798761600000);
ALTER TABLE tanpopo.audit_events_2026_12 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.audit_events_2027_01 PARTITION OF tanpopo.audit_events FOR VALUES FROM (1798761600000) TO (1801440000000);
ALTER TABLE tanpopo.audit_events_2027_01 OWNER TO tanpopo_migrator;
CREATE TABLE tanpopo.audit_events_default PARTITION OF tanpopo.audit_events DEFAULT;
ALTER TABLE tanpopo.audit_events_default OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_audit_events_immutable
BEFORE UPDATE OR DELETE ON tanpopo.audit_events
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [107/129] (G7 | RC9 | RLS=HYBRID_SYS) tanpopo.admin_change_requests — Four-Eyes dual-approval change requests bound to JCS digest & target ETag (RC9 0021 + FEAT-068, LC-11)
CREATE TABLE tanpopo.admin_change_requests (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    action_type                          VARCHAR(64) NOT NULL,
    target_type                          VARCHAR(32) NOT NULL,
    target_id                            VARCHAR(64) NOT NULL,
    payload_jcs_json                     JSONB NOT NULL,
    payload_sha256                       VARCHAR(64) NOT NULL CHECK (pg_catalog.length(payload_sha256) = 64),
    base_etag                            VARCHAR(128),
    what_if_receipt_id                   VARCHAR(40),
    initiator_principal_id               VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    state                                VARCHAR(32) NOT NULL DEFAULT 'PENDING_APPROVAL' CHECK (state IN ('PENDING_APPROVAL', 'APPROVED_EXECUTING', 'EXECUTED', 'REJECTED', 'CANCELLED_BY_PROPOSER', 'EXPIRED_STALE_DIFF', 'PENDING_SECOND_APPROVER', 'APPROVED_APPLIED', 'EXPIRED', 'CANCELLED')),
    decision_reason                      TEXT,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    decided_at_ms                        BIGINT,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (initiator_principal_id) REFERENCES tanpopo.principals(id) ON DELETE RESTRICT,
    FOREIGN KEY (approver_principal_id) REFERENCES tanpopo.principals(id) ON DELETE RESTRICT,
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> initiator_principal_id)
);
ALTER TABLE tanpopo.admin_change_requests OWNER TO tanpopo_migrator;

-- [108/129] (G7 | RC9 | RLS=HYBRID_SYS) tanpopo.emergency_kill_switches — Atomic 4-tier emergency kill-switches severing streams in <5s (RC9 0014 + FEAT-058, FND-008)
CREATE TABLE tanpopo.emergency_kill_switches (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40),
    level                                VARCHAR(32) NOT NULL CHECK (level IN ('VIRTUAL_KEY', 'PROVIDER_CONNECTION', 'EXTENSION_INSTALLATION', 'PROJECT_OR_ORG_FREEZE', 'GLOBAL_INSTANCE')),
    target_id                            VARCHAR(64) NOT NULL,
    active                               BOOLEAN NOT NULL DEFAULT TRUE,
    abort_active_streams                 BOOLEAN NOT NULL DEFAULT TRUE,
    reason                               TEXT NOT NULL CHECK (pg_catalog.length(reason) >= 5),
    triggered_by_principal_id            VARCHAR(40) NOT NULL,
    cleared_by_principal_id              VARCHAR(40),
    clear_reason                         TEXT CHECK (clear_reason IS NULL OR pg_catalog.length(clear_reason) >= 5),
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    triggered_at_ms                      BIGINT NOT NULL,
    cleared_at_ms                        BIGINT,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (triggered_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE RESTRICT,
    FOREIGN KEY (cleared_by_principal_id) REFERENCES tanpopo.principals(id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.emergency_kill_switches OWNER TO tanpopo_migrator;

-- [109/129] (G7 | RC9 | RLS=TENANT) tanpopo.webhook_subscriptions — SSRF-guarded outbound webhook & notification channel subscriptions with dual-HMAC rotation (RC9 0019 + FEAT-114)
CREATE TABLE tanpopo.webhook_subscriptions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    name                                 VARCHAR(128) NOT NULL,
    target_url                           TEXT NOT NULL,
    target_url_credential_id             VARCHAR(40) NOT NULL,
    allow_private_ip                     BOOLEAN NOT NULL DEFAULT FALSE,
    allowed_cidrs_json                   JSONB NOT NULL DEFAULT '[]'::jsonb,
    signing_secret_credential_id         VARCHAR(40) NOT NULL,
    secondary_signing_credential_id      VARCHAR(40),
    event_types_json                     JSONB NOT NULL,
    enabled                              BOOLEAN NOT NULL DEFAULT TRUE,
    version                              BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, signing_secret_credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, target_url_credential_id) REFERENCES tanpopo.secret_credentials(org_id, id) ON DELETE RESTRICT
);
ALTER TABLE tanpopo.webhook_subscriptions OWNER TO tanpopo_migrator;

-- [110/129] (G7 | RC9 | RLS=TENANT) tanpopo.webhook_event_outbox — Deduplicated transactional notification outbox claimed via idx_outbox_org_pending (RC9 0019 + ARCH-016, FND-009, LC-19)
CREATE TABLE tanpopo.webhook_event_outbox (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    domain_event_id                      VARCHAR(64) NOT NULL DEFAULT '',
    subscription_id                      VARCHAR(40) NOT NULL DEFAULT '',
    correlation_key                      VARCHAR(128) NOT NULL DEFAULT '',
    severity                             VARCHAR(16) NOT NULL DEFAULT 'INFO' CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    event_type                           VARCHAR(64) NOT NULL,
    payload_json                         JSONB NOT NULL,
    state                                VARCHAR(32) NOT NULL DEFAULT 'ENQUEUED_TX' CHECK (state IN ('ENQUEUED_TX', 'DEDUPLICATED_OR_QUIET_HELD', 'DISPATCHING', 'DELIVERED_ACKED', 'RETRY_BACKOFF', 'DEAD_LETTERED', 'REPLAYED')),
    next_attempt_at_ms                   BIGINT NOT NULL DEFAULT 0 CHECK (next_attempt_at_ms >= 0),
    quiet_held_until_ms                  BIGINT,
    created_at_ms                        BIGINT NOT NULL,
    dispatched_at_ms                     BIGINT,
    PRIMARY KEY (id),
    UNIQUE (org_id, domain_event_id, subscription_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES tanpopo.projects(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.webhook_event_outbox OWNER TO tanpopo_migrator;

-- [111/129] (G7 | RC9 | RLS=TENANT) tanpopo.webhook_deliveries — Outbound webhook delivery attempts & DLQ replay ledger (RC9 0019 + FEAT-114, LC-19)
CREATE TABLE tanpopo.webhook_deliveries (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    subscription_id                      VARCHAR(40) NOT NULL,
    event_id                             VARCHAR(40) NOT NULL,
    event_type                           VARCHAR(64) NOT NULL,
    payload_json                         JSONB NOT NULL,
    attempt_count                        INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    status                               VARCHAR(32) NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'DELIVERED', 'RETRY_SCHEDULED', 'DEAD_LETTER', 'ENQUEUED_TX', 'DISPATCHING', 'DELIVERED_ACKED', 'RETRY_BACKOFF', 'DEAD_LETTERED', 'REPLAYED')),
    next_attempt_at_ms                   BIGINT NOT NULL,
    last_http_status                     INTEGER,
    last_error                           TEXT,
    response_snippet_redacted            VARCHAR(512),
    created_at_ms                        BIGINT NOT NULL,
    delivered_at_ms                      BIGINT,
    terminal_at_ms                       BIGINT,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, subscription_id, event_id),
    FOREIGN KEY (org_id, subscription_id) REFERENCES tanpopo.webhook_subscriptions(org_id, id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.webhook_deliveries OWNER TO tanpopo_migrator;

-- [112/129] (G7 | SCEN-E | RLS=TENANT) tanpopo.notifications_inbox — RBAC-scoped in-app Console notification inbox with storm coalescing (DOC-06 §4.1, FEAT-112, LC-19)
CREATE TABLE tanpopo.notifications_inbox (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    domain_event_id                      VARCHAR(64) NOT NULL,
    correlation_key                      VARCHAR(128) NOT NULL,
    severity                             VARCHAR(16) NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    category                             VARCHAR(48) NOT NULL,
    required_permission                  VARCHAR(64) NOT NULL,
    i18n_title_key                       VARCHAR(128) NOT NULL,
    i18n_body_key                        VARCHAR(128) NOT NULL,
    redacted_params_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    deep_link_path                       VARCHAR(256) NOT NULL,
    occurrence_count                     INTEGER NOT NULL DEFAULT 1 CHECK (occurrence_count >= 1),
    state                                VARCHAR(24) NOT NULL DEFAULT 'UNREAD' CHECK (state IN ('UNREAD', 'READ', 'ACKNOWLEDGED', 'SNOOZED')),
    snoozed_until_ms                     BIGINT,
    first_seen_at_ms                     BIGINT NOT NULL,
    last_seen_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, domain_event_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.notifications_inbox OWNER TO tanpopo_migrator;

-- [113/129] (G7 | SCEN-E | RLS=TENANT) tanpopo.notification_preferences — Per-principal & role-default quiet-hours and digest preferences; CRITICAL floor immutable (DOC-06 §4.1, FEAT-112)
CREATE TABLE tanpopo.notification_preferences (
    org_id                               VARCHAR(40) NOT NULL,
    principal_id                         VARCHAR(40) NOT NULL,
    channels_matrix_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    quiet_hours_start                    VARCHAR(5) CHECK (quiet_hours_start IS NULL OR pg_catalog.length(quiet_hours_start) = 5),
    quiet_hours_end                      VARCHAR(5) CHECK (quiet_hours_end IS NULL OR pg_catalog.length(quiet_hours_end) = 5),
    timezone_iana                        VARCHAR(64) NOT NULL DEFAULT 'UTC',
    digest_cadence                       VARCHAR(16) NOT NULL DEFAULT 'IMMEDIATE' CHECK (digest_cadence IN ('IMMEDIATE', 'HOURLY', 'DAILY')),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, principal_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.notification_preferences OWNER TO tanpopo_migrator;

-- [114/129] (G8 | RC9 | RLS=GLOBAL_OPS) tanpopo.cluster_nodes — Cluster node quorum, KEK ring inventory & STOPPED_TOMBSTONED lifecycle (RC9 0024 / PG 0004 + DOC-06 §1.2, FND-014, LC-21)
CREATE TABLE tanpopo.cluster_nodes (
    node_id                              VARCHAR(128) NOT NULL,
    role                                 VARCHAR(24) NOT NULL CHECK (role IN ('all', 'control-plane', 'data-plane')),
    state                                VARCHAR(32) NOT NULL DEFAULT 'READY_SERVING' CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST')),
    listen_addr                          VARCHAR(128) NOT NULL DEFAULT '',
    admin_listen_addr                    VARCHAR(128),
    tanpopo_version                      VARCHAR(64) NOT NULL DEFAULT '',
    crypto_profile                       VARCHAR(32) NOT NULL DEFAULT 'STANDARD_GO_STDLIB' CHECK (crypto_profile IN ('STANDARD_GO_STDLIB', 'GOFIPS140_V1_ON', 'GOFIPS140_V1_ONLY')),
    config_epoch                         BIGINT NOT NULL DEFAULT 0 CHECK (config_epoch >= 0),
    snapshot_age_ms                      BIGINT NOT NULL DEFAULT 0 CHECK (snapshot_age_ms >= 0),
    health                               VARCHAR(24) NOT NULL DEFAULT 'unknown',
    storage_engine                       VARCHAR(24) NOT NULL DEFAULT 'sqlite_wal',
    wal_bytes                            BIGINT NOT NULL DEFAULT 0 CHECK (wal_bytes >= 0),
    loaded_kek_ids_json                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    valkey_status                        VARCHAR(32) NOT NULL DEFAULT 'DISABLED_STANDALONE' CHECK (valkey_status IN ('DISABLED_STANDALONE', 'HEALTHY', 'DEGRADED_LOCAL_FALLBACK', 'DEGRADED_SQL_FALLBACK', 'DISCONNECTED')),
    valkey_checkpoint_lag_ms             BIGINT NOT NULL DEFAULT 0 CHECK (valkey_checkpoint_lag_ms >= 0),
    otlp_dropped_spans                   BIGINT NOT NULL DEFAULT 0 CHECK (otlp_dropped_spans >= 0),
    active_streams                       INTEGER NOT NULL DEFAULT 0 CHECK (active_streams >= 0),
    last_heartbeat_ms                    BIGINT NOT NULL DEFAULT 0 CHECK (last_heartbeat_ms >= 0),
    last_heartbeat_at_ms                 BIGINT NOT NULL DEFAULT 0 CHECK (last_heartbeat_at_ms >= 0),
    started_at_ms                        BIGINT NOT NULL,
    stopped_at_ms                        BIGINT,
    PRIMARY KEY (node_id)
);
ALTER TABLE tanpopo.cluster_nodes OWNER TO tanpopo_migrator;

-- [115/129] (G8 | RC9 | RLS=GLOBAL_OPS) tanpopo.distributed_leases — Fenced leader-election leases for PeriodRolloverWorker, PartitionManager & Reapers (RC9 0001)
CREATE TABLE tanpopo.distributed_leases (
    lease_name                           VARCHAR(64) NOT NULL,
    holder_node_id                       VARCHAR(64) NOT NULL,
    fencing_token                        BIGINT NOT NULL DEFAULT 1 CHECK (fencing_token >= 1),
    acquired_at_ms                       BIGINT NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (lease_name),
    CHECK (expires_at_ms > acquired_at_ms)
);
ALTER TABLE tanpopo.distributed_leases OWNER TO tanpopo_migrator;

-- [116/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.config_jcs_blobs — Secret-free content-addressed canonical RFC 8785 JCS configuration blobs (ADR-CAND-21, DOC-08 §1, BRULE-054)
CREATE TABLE tanpopo.config_jcs_blobs (
    org_id                               VARCHAR(40) NOT NULL,
    payload_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(payload_jcs_sha256) = 64),
    schema_version                       INTEGER NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    entity_kind                          VARCHAR(32) NOT NULL,
    payload_jcs_json                     JSONB NOT NULL,
    byte_length                          INTEGER NOT NULL CHECK (byte_length >= 1 AND byte_length <= 4194304),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, payload_jcs_sha256),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.config_jcs_blobs OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_config_jcs_blobs_immutable
BEFORE UPDATE OR DELETE ON tanpopo.config_jcs_blobs
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [117/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.config_entity_revisions — Append-only per-entity configuration revision lineage & non-resurrecting forward rollbacks (ADR-CAND-21, DOC-08 §1, LC-20)
CREATE TABLE tanpopo.config_entity_revisions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40),
    entity_kind                          VARCHAR(32) NOT NULL CHECK (entity_kind IN ('ORG_SETTINGS', 'EXTENSION_POLICY', 'PROVIDER_CONNECTION', 'LOGICAL_MODEL', 'MODEL_DEPLOYMENT', 'ROUTE', 'ABAC_POLICY', 'BUDGET_SPEC', 'RATE_BULKHEAD', 'GUARDRAIL_PIPELINE', 'MCP_SERVER', 'A2A_AGENT', 'PROMPT_TEMPLATE', 'PROMPT_ALIAS', 'NOTIFICATION_RULE', 'RETENTION_POLICY', 'REGIONAL_CELL_BINDING')),
    entity_id                            VARCHAR(64) NOT NULL,
    rev_seq                              BIGINT NOT NULL CHECK (rev_seq >= 1),
    prev_rev_seq                         BIGINT,
    origin_surface                       VARCHAR(24) NOT NULL CHECK (origin_surface IN ('CONSOLE', 'ADMIN_API', 'REMOTE_CLI', 'GITOPS_APPLY', 'FLEET_PROMOTE', 'SYSTEM_MIGRATION')),
    operation_kind                       VARCHAR(24) NOT NULL CHECK (operation_kind IN ('CREATE', 'UPDATE', 'STATE_TRANSITION', 'ROLLBACK_FORWARD', 'RETIRE', 'DELETE_TOMBSTONE')),
    rollback_from_rev_seq                BIGINT,
    restored_target_rev_seq              BIGINT,
    rebind_warnings_jcs                  JSONB NOT NULL DEFAULT '[]'::jsonb,
    payload_jcs_sha256                   VARCHAR(64) NOT NULL CHECK (pg_catalog.length(payload_jcs_sha256) = 64),
    semantic_diff_jcs                    JSONB NOT NULL DEFAULT '{}'::jsonb,
    author_principal_id                  VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    change_request_id                    VARCHAR(40),
    config_epoch                         BIGINT NOT NULL CHECK (config_epoch >= 1),
    etag                                 VARCHAR(128) NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, entity_kind, entity_id, rev_seq),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, payload_jcs_sha256) REFERENCES tanpopo.config_jcs_blobs(org_id, payload_jcs_sha256) ON DELETE RESTRICT,
    CHECK (prev_rev_seq IS NULL OR prev_rev_seq = rev_seq - 1)
);
ALTER TABLE tanpopo.config_entity_revisions OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_config_revisions_immutable
BEFORE UPDATE OR DELETE ON tanpopo.config_entity_revisions
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [118/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.config_workspace_revisions — Multi-entity workspace checkpoint manifests for GitOps apply, .tpsol & .tppromote (ADR-CAND-21, DOC-08 §1, LC-20)
CREATE TABLE tanpopo.config_workspace_revisions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL DEFAULT '',
    workspace_seq                        BIGINT NOT NULL CHECK (workspace_seq >= 1),
    label                                VARCHAR(128) NOT NULL,
    origin_surface                       VARCHAR(24) NOT NULL,
    lockfile_sha256                      VARCHAR(64) CHECK (lockfile_sha256 IS NULL OR pg_catalog.length(lockfile_sha256) = 64),
    items_jcs_json                       JSONB NOT NULL,
    manifest_merkle_root                 VARCHAR(64) NOT NULL CHECK (pg_catalog.length(manifest_merkle_root) = 64),
    what_if_receipt_jcs                  JSONB,
    author_principal_id                  VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, project_id, workspace_seq),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.config_workspace_revisions OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_config_workspace_revisions_immutable
BEFORE UPDATE OR DELETE ON tanpopo.config_workspace_revisions
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [119/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.solution_pack_deployments — Declarative SOLUTION_PACK (#12 .tpsol) installation tracking (DOC-08 §1, FEAT-147, LC-20)
CREATE TABLE tanpopo.solution_pack_deployments (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    project_id                           VARCHAR(40) NOT NULL,
    pack_id                              VARCHAR(128) NOT NULL,
    pack_version                         VARCHAR(48) NOT NULL,
    pack_tree_sha256                     VARCHAR(64) NOT NULL CHECK (pg_catalog.length(pack_tree_sha256) = 64),
    bound_variables_jcs                  JSONB NOT NULL,
    base_workspace_rev_id                VARCHAR(40) NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'UPGRADE_PLANNED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV', 'REMOVED')),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (org_id, project_id, pack_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.solution_pack_deployments OWNER TO tanpopo_migrator;

-- [120/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.regional_cells — Mode E Sovereign Regional Data-Plane Cells surviving >=4h WAN partition (DOC-07 §1, FEAT-138, NFR-008, LC-21)
CREATE TABLE tanpopo.regional_cells (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    region_code                          VARCHAR(32) NOT NULL,
    jurisdiction_zone                    VARCHAR(32) NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PREFLIGHT', 'READY_SERVING', 'WAN_PARTITIONED_AUTONOMOUS', 'RECONCILING', 'DEGRADED', 'MAINTENANCE_DRAINING', 'STOPPED_TOMBSTONED', 'STALE_LOST')),
    applied_snapshot_epoch               BIGINT NOT NULL DEFAULT 0 CHECK (applied_snapshot_epoch >= 0),
    rollup_watermark_seq                 BIGINT NOT NULL DEFAULT 0 CHECK (rollup_watermark_seq >= 0),
    max_autonomous_window_ms             BIGINT NOT NULL DEFAULT 14400000 CHECK (max_autonomous_window_ms >= 3600000),
    last_cp_sync_at_ms                   BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.regional_cells OWNER TO tanpopo_migrator;

-- [121/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.backup_verification_runs — Dual-engine backup, envelope-verify & isolated restore-drill receipts counted by tanpopo_count_kek_dependents (ADR-CAND-16, 27, DOC-08 §1)
CREATE TABLE tanpopo.backup_verification_runs (
    id                                   VARCHAR(40) NOT NULL,
    storage_engine                       VARCHAR(16) NOT NULL CHECK (storage_engine IN ('sqlite', 'postgres')),
    run_kind                             VARCHAR(32) NOT NULL CHECK (run_kind IN ('BACKUP_CREATE', 'ENVELOPE_VERIFY', 'ISOLATED_RESTORE_DRILL')),
    backup_uri                           TEXT NOT NULL,
    manifest_sha256                      VARCHAR(64) NOT NULL CHECK (pg_catalog.length(manifest_sha256) = 64),
    referenced_kek_ids_jcs               JSONB NOT NULL DEFAULT '[]'::jsonb,
    witness_seq_watermark                BIGINT NOT NULL CHECK (witness_seq_watermark >= 0),
    witness_anchor_mode                  VARCHAR(40) NOT NULL CHECK (witness_anchor_mode IN ('DUAL_DOMAIN_WORM_AND_ANCHOR', 'MODE_A_LOCAL_NON_BYZANTINE_WITNESS')),
    achieved_rpo_ms                      BIGINT CHECK (achieved_rpo_ms IS NULL OR (achieved_rpo_ms >= 0)),
    achieved_rto_ms                      BIGINT CHECK (achieved_rto_ms IS NULL OR (achieved_rto_ms >= 0)),
    verdict                              VARCHAR(16) NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    diagnostic_codes_jcs                 JSONB NOT NULL DEFAULT '[]'::jsonb,
    signed_receipt_jcs_json              JSONB NOT NULL,
    completed_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (id)
);
ALTER TABLE tanpopo.backup_verification_runs OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_backup_verification_runs_immutable
BEFORE UPDATE OR DELETE ON tanpopo.backup_verification_runs
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [122/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.chaos_drill_receipts — Hermetic zero-egress Chaos Studio drill receipts enforcing external_egress_bytes = 0 (DOC-08 §1, FEAT-141, BRULE-059)
CREATE TABLE tanpopo.chaos_drill_receipts (
    id                                   VARCHAR(40) NOT NULL,
    suite_name                           VARCHAR(64) NOT NULL,
    isolated_drill_scope                 VARCHAR(128) NOT NULL CHECK (isolated_drill_scope LIKE '__tanpopo_drill_%'),
    external_egress_bytes                BIGINT NOT NULL DEFAULT 0 CHECK (external_egress_bytes = 0),
    verdict                              VARCHAR(16) NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    signed_receipt_jcs_json              JSONB NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    executed_by_principal_id             VARCHAR(40) NOT NULL,
    completed_at_ms                      BIGINT NOT NULL,
    PRIMARY KEY (id),
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
ALTER TABLE tanpopo.chaos_drill_receipts OWNER TO tanpopo_migrator;
CREATE TRIGGER trg_chaos_drill_receipts_immutable
BEFORE UPDATE OR DELETE ON tanpopo.chaos_drill_receipts
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

-- [123/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.incident_dossiers — Signed forensic incident dossiers with online vs cold-partition boundary honesty (DOC-08 §1, FEAT-142, LC-22)
CREATE TABLE tanpopo.incident_dossiers (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    subject_entity_kind                  VARCHAR(32) NOT NULL,
    subject_entity_id                    VARCHAR(64) NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('DETECTED', 'CONTAINED', 'REMEDIATING', 'RECOVERY_VERIFIED', 'DOSSIER_SEALED')),
    coverage_status                      VARCHAR(32) NOT NULL CHECK (coverage_status IN ('COMPLETE_ONLINE', 'PARTIAL_COLD_BOUNDARY')),
    earliest_online_partition_ms         BIGINT NOT NULL,
    matched_invocation_count             BIGINT NOT NULL DEFAULT 0 CHECK (matched_invocation_count >= 0),
    dossier_jcs_json                     JSONB NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
ALTER TABLE tanpopo.incident_dossiers OWNER TO tanpopo_migrator;

-- [124/129] (G8 | SCEN-E | RLS=GLOBAL_RO_CAT) tanpopo.security_advisories — Signed OSV-compatible security advisories TANPOPO-SA-* (DOC-08 §1, FEAT-150, LC-22)
CREATE TABLE tanpopo.security_advisories (
    advisory_id                          VARCHAR(48) NOT NULL,
    severity                             VARCHAR(32) NOT NULL CHECK (severity IN ('LOW', 'MEDIUM', 'VULNERABILITY_HIGH', 'CRITICAL_MALICIOUS')),
    affected_component_kind              VARCHAR(24) NOT NULL CHECK (affected_component_kind IN ('CORE_BINARY', 'EXTENSION_TPKG', 'MODEL_PACK')),
    package_id                           VARCHAR(128) NOT NULL,
    affected_range_or_sha256             TEXT NOT NULL,
    fixed_version                        VARCHAR(48),
    osv_payload_jcs_json                 JSONB NOT NULL,
    feed_expires_at_ms                   BIGINT NOT NULL,
    ingested_at_ms                       BIGINT NOT NULL,
    PRIMARY KEY (advisory_id)
);
ALTER TABLE tanpopo.security_advisories OWNER TO tanpopo_migrator;

-- [125/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.fleet_spokes — Hub-side enrolled Fleet Spoke inventory & ack watermarks; 0 spoke secrets stored (ADR-CAND-26B, DOC-08 §1, FEAT-151, LC-22)
CREATE TABLE tanpopo.fleet_spokes (
    spoke_id                             VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    display_name                         VARCHAR(128) NOT NULL,
    environment_stage                    VARCHAR(24) NOT NULL CHECK (environment_stage IN ('DEV', 'STAGING', 'PROD', 'AIRGAP')),
    connectivity_mode                    VARCHAR(24) NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    spoke_ed25519_pub_b64                VARCHAR(128) NOT NULL,
    expected_manifest_sha256             VARCHAR(64) CHECK (expected_manifest_sha256 IS NULL OR pg_catalog.length(expected_manifest_sha256) = 64),
    reported_manifest_sha256             VARCHAR(64) CHECK (reported_manifest_sha256 IS NULL OR pg_catalog.length(reported_manifest_sha256) = 64),
    last_heartbeat_at_ms                 BIGINT,
    heartbeat_sla_ms                     BIGINT NOT NULL DEFAULT 300000 CHECK (heartbeat_sla_ms >= 10000),
    issued_promote_seq                   BIGINT NOT NULL DEFAULT 0 CHECK (issued_promote_seq >= 0),
    acked_promote_seq                    BIGINT NOT NULL DEFAULT 0 CHECK (acked_promote_seq >= 0),
    issued_revoke_seq                    BIGINT NOT NULL DEFAULT 0 CHECK (issued_revoke_seq >= 0),
    acked_revoke_seq                     BIGINT NOT NULL DEFAULT 0 CHECK (acked_revoke_seq >= 0),
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('ENROLLED_HEALTHY', 'DRIFT_DETECTED', 'DELAYED_HEARTBEAT', 'OFFLINE_AIRGAPPED', 'DIRECTIVE_PENDING_ACK', 'DIRECTIVE_ACKED', 'IDENTITY_REVOKED')),
    created_at_ms                        BIGINT NOT NULL,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, spoke_id),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK (spoke_ed25519_pub_b64 ~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$' AND pg_catalog.octet_length(pg_catalog.decode(spoke_ed25519_pub_b64, 'base64')) = 32)
);
ALTER TABLE tanpopo.fleet_spokes OWNER TO tanpopo_migrator;

-- [126/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.fleet_spoke_binding — Spoke-side Hub trust roots, local constitution ceiling & anti-replay sequence state (ADR-CAND-26B, DOC-08 §1)
CREATE TABLE tanpopo.fleet_spoke_binding (
    fleet_id                             VARCHAR(40) NOT NULL,
    spoke_id                             VARCHAR(40) NOT NULL,
    connectivity_mode                    VARCHAR(24) NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    hub_base_url                         TEXT,
    hub_trust_roots_jcs_json             JSONB NOT NULL,
    spoke_identity_secret_id             VARCHAR(40) NOT NULL,
    local_constitution_jcs_json          JSONB NOT NULL,
    last_promote_seq                     BIGINT NOT NULL DEFAULT 0 CHECK (last_promote_seq >= 0),
    last_revoke_seq                      BIGINT NOT NULL DEFAULT 0 CHECK (last_revoke_seq >= 0),
    last_inventory_seq                   BIGINT NOT NULL DEFAULT 0 CHECK (last_inventory_seq >= 0),
    enrollment_state                     VARCHAR(24) NOT NULL CHECK (enrollment_state IN ('ACTIVE', 'IDENTITY_REVOKED')),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (fleet_id)
);
ALTER TABLE tanpopo.fleet_spoke_binding OWNER TO tanpopo_migrator;

-- [127/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.fleet_promotions — Signed secret-free .tppromote staged environment promotion bundles (ADR-CAND-26B, DOC-08 §1, FEAT-152, LC-20)
CREATE TABLE tanpopo.fleet_promotions (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    target_spoke_id                      VARCHAR(40) NOT NULL,
    source_stage                         VARCHAR(24) NOT NULL CHECK (source_stage IN ('DEV', 'STAGING', 'PROD_CANARY')),
    target_stage                         VARCHAR(24) NOT NULL CHECK (target_stage IN ('STAGING', 'PROD_CANARY', 'PROD', 'AIRGAP')),
    monotonic_seq                        BIGINT NOT NULL CHECK (monotonic_seq >= 1),
    workspace_manifest_sha256            VARCHAR(64) NOT NULL CHECK (pg_catalog.length(workspace_manifest_sha256) = 64),
    slot_remappings_jcs                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    proposer_principal_id                VARCHAR(40) NOT NULL,
    approver_principal_id                VARCHAR(40),
    envelope_jcs_json                    JSONB NOT NULL,
    ed25519_sig_b64                      TEXT NOT NULL,
    state                                VARCHAR(32) NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV')),
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE,
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
ALTER TABLE tanpopo.fleet_promotions OWNER TO tanpopo_migrator;

-- [128/129] (G8 | SCEN-E | RLS=TENANT) tanpopo.fleet_directives — Co-signed restrictive-only .tprevoke emergency fleet directives (ADR-CAND-26B, DOC-08 §1, FEAT-153, LC-22)
CREATE TABLE tanpopo.fleet_directives (
    id                                   VARCHAR(40) NOT NULL,
    org_id                               VARCHAR(40) NOT NULL,
    target_spoke_id                      VARCHAR(40) NOT NULL,
    monotonic_seq                        BIGINT NOT NULL CHECK (monotonic_seq >= 1),
    directive_kind                       VARCHAR(32) NOT NULL CHECK (directive_kind IN ('QUARANTINE_EXTENSION', 'BLOCK_PROVIDER_HOST', 'APPLY_FORBID_POLICY', 'IMPORT_ADVISORY_SA', 'LIFT_DIRECTIVE', 'REVOKE_SPOKE_ENROLLMENT')),
    payload_jcs_json                     JSONB NOT NULL,
    cosignatures_jcs_json                JSONB NOT NULL,
    expires_at_ms                        BIGINT NOT NULL,
    created_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES tanpopo.organizations(id) ON DELETE CASCADE
);
ALTER TABLE tanpopo.fleet_directives OWNER TO tanpopo_migrator;

-- [129/129] (G8 | SCEN-E | RLS=GLOBAL_OPS) tanpopo.fleet_directive_watermarks — Persistent per-(fleet_id, spoke_id, stream_kind) anti-replay sequence watermarks (ADR-CAND-26B, DOC-08 §1)
CREATE TABLE tanpopo.fleet_directive_watermarks (
    fleet_id                             VARCHAR(40) NOT NULL,
    spoke_id                             VARCHAR(40) NOT NULL,
    stream_kind                          VARCHAR(16) NOT NULL CHECK (stream_kind IN ('PROMOTE', 'REVOKE', 'INVENTORY')),
    last_applied_hub_epoch               BIGINT NOT NULL DEFAULT 0 CHECK (last_applied_hub_epoch >= 0),
    last_applied_seq                     BIGINT NOT NULL DEFAULT 0 CHECK (last_applied_seq >= 0),
    last_envelope_sha256                 VARCHAR(64) NOT NULL CHECK (pg_catalog.length(last_envelope_sha256) = 64),
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (fleet_id, spoke_id, stream_kind)
);
ALTER TABLE tanpopo.fleet_directive_watermarks OWNER TO tanpopo_migrator;

CREATE TRIGGER trg_org_dek_kek_active
BEFORE INSERT OR UPDATE OF kek_key_id, wrapped_org_dek ON tanpopo.org_encryption_keys
FOR EACH ROW
EXECUTE FUNCTION tanpopo.tanpopo_enforce_kek_active_for_wrapping();

-- -----------------------------------------------------------------------------
-- 5. Partial Unique Constraints & 20 ARCH-011 + SCEN-E Query-Plan Indexes
-- -----------------------------------------------------------------------------
CREATE UNIQUE INDEX idx_principals_org_unique
    ON tanpopo.principals (org_id, kind, email_or_sub)
    WHERE org_id IS NOT NULL;
CREATE UNIQUE INDEX idx_principals_instance_operator_unique
    ON tanpopo.principals (kind, email_or_sub)
    WHERE org_id IS NULL;
CREATE UNIQUE INDEX idx_logical_models_global_slug
    ON tanpopo.logical_models (canonical_slug)
    WHERE org_id IS NULL;
CREATE UNIQUE INDEX idx_logical_models_org_slug
    ON tanpopo.logical_models (org_id, canonical_slug)
    WHERE org_id IS NOT NULL;
CREATE UNIQUE INDEX idx_killswitches_active_unique
    ON tanpopo.emergency_kill_switches (level, target_id, COALESCE(org_id, ''))
    WHERE active = TRUE;
CREATE UNIQUE INDEX idx_member_enroll_sha256
    ON tanpopo.member_enrollment_tokens (token_sha256)
    WHERE token_sha256 IS NOT NULL;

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
ALTER FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert() FROM PUBLIC;
CREATE TRIGGER trg_tombstone_witness_chain_insert
BEFORE INSERT ON tanpopo.tombstone_witness_entries
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_witness_chain_insert();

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
ALTER FUNCTION tanpopo.tanpopo_enforce_witness_immutability() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_witness_immutability() FROM PUBLIC;
CREATE TRIGGER trg_tombstone_witness_immutable
BEFORE UPDATE OR DELETE ON tanpopo.tombstone_witness_entries
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_witness_immutability();

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF OLD.witness_org_digest IS DISTINCT FROM NEW.witness_org_digest THEN
        RAISE EXCEPTION 'witness_org_digest_immutable' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END; $$;
ALTER FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable() FROM PUBLIC;
CREATE TRIGGER trg_org_witness_digest_immutable
BEFORE UPDATE OF witness_org_digest ON tanpopo.organizations
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_org_witness_digest_immutable();

CREATE OR REPLACE FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF OLD.witness_project_digest IS DISTINCT FROM NEW.witness_project_digest THEN
        RAISE EXCEPTION 'witness_project_digest_immutable' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END; $$;
ALTER FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable() FROM PUBLIC;
CREATE TRIGGER trg_project_witness_digest_immutable
BEFORE UPDATE OF witness_project_digest ON tanpopo.projects
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_project_witness_digest_immutable();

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
ALTER FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm() FROM PUBLIC;
CREATE TRIGGER trg_legal_hold_matters_worm
BEFORE UPDATE OR DELETE ON tanpopo.legal_hold_matters
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_legal_hold_worm();

CREATE TRIGGER trg_legal_hold_custodians_worm
BEFORE UPDATE OR DELETE ON tanpopo.legal_hold_custodians
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_prevent_immutable_mutation();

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
ALTER FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle() OWNER TO tanpopo_migrator;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle() FROM PUBLIC;
CREATE TRIGGER trg_vault_kek_registry_lifecycle
BEFORE UPDATE OR DELETE ON tanpopo.vault_kek_registry
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_enforce_kek_registry_lifecycle();

CREATE INDEX IF NOT EXISTS idx_org_encryption_keys_kek_id ON tanpopo.org_encryption_keys (kek_key_id);
CREATE INDEX IF NOT EXISTS idx_provider_connections_org_adapter ON tanpopo.provider_connections (org_id, adapter_id);
CREATE INDEX IF NOT EXISTS idx_org_ext_policies_pkg_pinned ON tanpopo.org_extension_policies (package_id, org_id, pinned_installation_id);
CREATE INDEX IF NOT EXISTS idx_killswitches_org_active_time ON tanpopo.emergency_kill_switches (org_id, active, triggered_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_role_bindings_org_scope_role ON tanpopo.role_bindings (org_id, scope_type, scope_id, role_name);
CREATE INDEX IF NOT EXISTS idx_outbox_org_pending ON tanpopo.webhook_event_outbox (org_id, next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');
CREATE INDEX IF NOT EXISTS idx_admin_change_requests_principals ON tanpopo.admin_change_requests (initiator_principal_id, approver_principal_id);
CREATE INDEX IF NOT EXISTS idx_audit_chain_target_time ON tanpopo.audit_events (chain_key, target_type, target_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_extension_installations_state ON tanpopo.extension_installations (state);
CREATE INDEX IF NOT EXISTS idx_org_extension_policies_org_enabled ON tanpopo.org_extension_policies (org_id, enabled);
CREATE INDEX IF NOT EXISTS idx_provider_connections_org_state ON tanpopo.provider_connections (org_id, state);
CREATE INDEX IF NOT EXISTS idx_connection_secret_bindings_cred ON tanpopo.connection_secret_bindings (org_id, credential_id);
CREATE INDEX IF NOT EXISTS idx_model_deployments_org_conn ON tanpopo.model_deployments (org_id, connection_id);
CREATE INDEX IF NOT EXISTS idx_model_deployments_org_model ON tanpopo.model_deployments (org_id, logical_model_id);
CREATE INDEX IF NOT EXISTS idx_idempotency_records_expires ON tanpopo.idempotency_records (expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_policies_scope ON tanpopo.policies (org_id, scope_type, scope_id, policy_type, enabled);
CREATE INDEX IF NOT EXISTS idx_route_targets_order ON tanpopo.route_targets (org_id, route_id, priority_order, deployment_id);
CREATE INDEX IF NOT EXISTS idx_response_cache_entries_expires ON tanpopo.response_cache_entries (org_id, project_id, expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_agent_endpoints_org_project ON tanpopo.agent_endpoints (org_id, project_id, status, agent_slug);
CREATE INDEX IF NOT EXISTS idx_a2a_tasks_org_project_state ON tanpopo.a2a_tasks (org_id, project_id, state, created_at_ms);
CREATE INDEX IF NOT EXISTS idx_vault_pending_shred_cleanups_org ON tanpopo.vault_pending_shred_cleanups (org_id, shred_epoch);
CREATE INDEX IF NOT EXISTS idx_vault_shred_requests_scope ON tanpopo.vault_shred_requests (org_id, scope_key, status);
CREATE INDEX IF NOT EXISTS idx_member_enrollment_principal ON tanpopo.member_enrollment_tokens (org_id, principal_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_vkeys_env_active ON tanpopo.virtual_keys (org_id, project_id, env_id) WHERE state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID');
CREATE INDEX IF NOT EXISTS idx_vkeys_expiry_reaper ON tanpopo.virtual_keys (expires_at_ms, org_id) WHERE expires_at_ms IS NOT NULL AND state NOT IN ('EXPIRED', 'REVOKED', 'PURGED_METADATA_RETAINED');
CREATE INDEX IF NOT EXISTS idx_vkeys_grace_expiry_reaper ON tanpopo.virtual_keys (grace_expires_at_ms, org_id) WHERE previous_key_hash IS NOT NULL AND grace_expires_at_ms IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_oauth_sessions_pending_expiry ON tanpopo.oauth_authorization_sessions (org_id, principal_id, expires_at_ms) WHERE session_status = 'PENDING';
CREATE INDEX IF NOT EXISTS idx_oauth_token_states_refresh ON tanpopo.oauth_token_states (state, access_expires_at_ms) WHERE state IN ('TOKEN_VALID', 'REFRESH_GRACE_DEGRADED');
CREATE INDEX IF NOT EXISTS idx_extension_revocation_actions_pending ON tanpopo.extension_revocation_actions (created_at_ms) WHERE completed_at_ms IS NULL;
CREATE INDEX IF NOT EXISTS idx_ledgers_scope_active ON tanpopo.budget_ledgers (org_id, scope_type, scope_id, period_start_ms, period_end_ms);
CREATE INDEX IF NOT EXISTS idx_rsv_orphan_lease ON tanpopo.budget_reservations (lease_expires_at_ms, org_id) WHERE state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING');
CREATE INDEX IF NOT EXISTS idx_rsv_ledgers_ledger ON tanpopo.budget_reservation_ledgers (org_id, ledger_id);
CREATE INDEX IF NOT EXISTS idx_hold_checkpoints_updated ON tanpopo.valkey_hold_checkpoints (org_id, ledger_id, updated_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_chargeback ON tanpopo.usage_settlements (org_id, project_id, usage_accuracy, settled_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_reservation ON tanpopo.usage_settlements (org_id, reservation_id) WHERE reservation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_settlements_rollup ON tanpopo.usage_settlements (settled_at_ms, org_id, project_id, env_id, virtual_key_id);
CREATE INDEX IF NOT EXISTS idx_settlements_period_seal ON tanpopo.usage_settlements (org_id, billing_period_ref_ms, settled_at_ms);
CREATE INDEX IF NOT EXISTS idx_traces_project_time ON tanpopo.request_traces_meta (org_id, project_id, env_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_traces_error_lookup ON tanpopo.request_traces_meta (org_id, canonical_error_code, created_at_ms DESC) WHERE canonical_error_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_ext ON tanpopo.request_traces_meta (extension_installation_id, created_at_ms DESC) WHERE extension_installation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_conn ON tanpopo.request_traces_meta (org_id, connection_id, created_at_ms DESC) WHERE connection_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_debug_blobs_ttl ON tanpopo.debug_payload_blobs (expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_audit_org_time ON tanpopo.audit_events (chain_key, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_audit_target_time ON tanpopo.audit_events (target_type, target_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_queue ON tanpopo.webhook_deliveries (status, next_attempt_at_ms) WHERE status IN ('PENDING', 'RETRY_SCHEDULED', 'RETRY_BACKOFF');
CREATE INDEX IF NOT EXISTS idx_webhook_event_outbox_pending ON tanpopo.webhook_event_outbox (next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');
CREATE INDEX IF NOT EXISTS idx_config_changelog_org_epoch ON tanpopo.config_changelog (org_id, config_epoch DESC);
CREATE INDEX IF NOT EXISTS idx_cluster_nodes_heartbeat ON tanpopo.cluster_nodes (last_heartbeat_ms DESC);
CREATE INDEX IF NOT EXISTS idx_provider_connections_adapter_active ON tanpopo.provider_connections (adapter_id) WHERE state <> 'DELETED';
CREATE INDEX IF NOT EXISTS idx_model_deployments_model_active ON tanpopo.model_deployments (logical_model_id) WHERE state <> 'DELETED';
CREATE INDEX IF NOT EXISTS idx_media_async_jobs_active ON tanpopo.media_async_jobs (state, asset_expires_at_ms, org_id) WHERE state IN ('CONNECT_TOKEN_ISSUED', 'ACTIVE_STREAMING_OR_RENDERING', 'CLOSING_SETTLING');
CREATE INDEX IF NOT EXISTS idx_org_units_path ON tanpopo.org_units (org_id, materialized_path);
CREATE INDEX IF NOT EXISTS idx_login_dir_principal ON tanpopo.principal_login_directory (principal_id);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_expiry ON tanpopo.admin_sessions (expires_at_ms) WHERE revoked_at_ms IS NULL;
CREATE INDEX IF NOT EXISTS idx_admin_api_tokens_expiry ON tanpopo.admin_api_tokens (expires_at_ms, org_id) WHERE state = 'ISSUED_ACTIVE';
CREATE INDEX IF NOT EXISTS idx_rate_card_versions_lookup ON tanpopo.rate_card_versions (org_id, deployment_id, precedence_layer, effective_from_ms DESC);
CREATE INDEX IF NOT EXISTS idx_rate_card_tiers_version ON tanpopo.rate_card_tiers (rate_card_version_id, unit_kind, service_tier, min_context_tokens);
CREATE INDEX IF NOT EXISTS idx_budget_leases_active_expiry ON tanpopo.budget_lease_allocations (state, lease_expires_at_ms, org_id) WHERE state IN ('ACTIVE', 'LWM_DRAINING', 'EXPIRED_UNCERTAIN_QUARANTINED');
CREATE INDEX IF NOT EXISTS idx_budget_escrows_active ON tanpopo.budget_escrows (org_id, billing_period_ref_ms, state) WHERE state = 'ESCROW_ACTIVE';
CREATE INDEX IF NOT EXISTS idx_rollup_watermarks_dirty ON tanpopo.rollup_watermarks (dirty_since_ms, org_id) WHERE dirty_since_ms IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_staged_files_ttl ON tanpopo.tenant_staged_files (state, expires_at_ms) WHERE state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'EXPIRING');
CREATE INDEX IF NOT EXISTS idx_batch_jobs_active ON tanpopo.batch_jobs (org_id, state, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_realtime_sessions_active ON tanpopo.realtime_sessions (org_id, state, max_session_end_ms);
CREATE INDEX IF NOT EXISTS idx_threads_ttl ON tanpopo.conversation_threads (expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_capsules_ttl ON tanpopo.hpke_debug_capsules (expires_at_ms) WHERE state = 'SEALED_STORED';
CREATE INDEX IF NOT EXISTS idx_legal_holds_active_window ON tanpopo.legal_hold_matters (org_id, state, window_from_ms, window_to_ms) WHERE state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER');
CREATE INDEX IF NOT EXISTS idx_legal_hold_custodians_lookup ON tanpopo.legal_hold_custodians (org_id, project_id, custodian_pseudonym);
CREATE INDEX IF NOT EXISTS idx_tombstone_witness_pending ON tanpopo.tombstone_witness_entries (state, witness_seq) WHERE state = 'PREPARED_PENDING_WITNESS';
CREATE INDEX IF NOT EXISTS idx_mcp_sessions_lookup ON tanpopo.mcp_sessions (org_id, project_id, mcp_server_id, virtual_key_id, obo_subject_hash) WHERE state = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_causal_trees_root ON tanpopo.causal_trees (org_id, root_request_id, state);
CREATE INDEX IF NOT EXISTS idx_eval_runs_project_state ON tanpopo.eval_runs (org_id, project_id, state, started_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_inbox_org_state ON tanpopo.notifications_inbox (org_id, state, last_seen_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_config_entity_rev_lookup ON tanpopo.config_entity_revisions (org_id, entity_kind, entity_id, rev_seq DESC);
CREATE INDEX IF NOT EXISTS idx_fleet_spokes_org_state ON tanpopo.fleet_spokes (org_id, state, last_heartbeat_at_ms);

-- -----------------------------------------------------------------------------
-- 6. Mandatory ENABLE + FORCE ROW LEVEL SECURITY & Role-Bound Policies
--    (Zero caller-spoofable app.is_instance_operator GUC on tenant/DP pools)
-- -----------------------------------------------------------------------------

ALTER TABLE tanpopo.enterprises ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.enterprises FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.enterprises FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY ent_tenant_read ON tanpopo.enterprises FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_enterprise_id', true));
CREATE POLICY ent_ops_manage ON tanpopo.enterprises FOR ALL TO tanpopo_cp_ops_app USING ((pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.organizations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.organizations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.organizations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY org_self_isolation ON tanpopo.organizations FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY org_ops_system_scope ON tanpopo.organizations FOR ALL TO tanpopo_cp_ops_app USING ((pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.org_units ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.org_units FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.org_units FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.org_units FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.projects ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.projects FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.projects FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.projects FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.environments ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.environments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.environments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.environments FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.principals ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.principals FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.principals FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.principals FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.principals FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.role_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.role_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.role_bindings FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.role_bindings FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.role_bindings FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.member_enrollment_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.member_enrollment_tokens FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.member_enrollment_tokens FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.member_enrollment_tokens FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.virtual_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.virtual_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.virtual_keys FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.virtual_keys FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.principal_login_directory ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.principal_login_directory FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.principal_login_directory FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.principal_login_directory FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.principal_login_directory FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.admin_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.admin_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.admin_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.admin_sessions FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.admin_sessions FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.mfa_enrollments ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mfa_enrollments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mfa_enrollments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.mfa_enrollments FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.mfa_enrollments FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.idp_federations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.idp_federations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.idp_federations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.idp_federations FOR ALL TO tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.scim_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.scim_tokens FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.scim_tokens FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.scim_tokens FOR ALL TO tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.wif_trust_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.wif_trust_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.wif_trust_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.wif_trust_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.admin_api_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.admin_api_tokens FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.admin_api_tokens FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.admin_api_tokens FOR ALL TO tanpopo_cp_tenant_app USING (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'TENANT' AND org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.admin_api_tokens FOR ALL TO tanpopo_cp_ops_app USING (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (scope_kind OPERATOR(pg_catalog.=) 'SYSTEM' AND org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.org_encryption_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.org_encryption_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.org_encryption_keys FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.org_encryption_keys FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.project_encryption_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.project_encryption_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.project_encryption_keys FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.project_encryption_keys FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.secret_credentials ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.secret_credentials FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.secret_credentials FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.secret_credentials FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.vault_key_generations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.vault_key_generations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.vault_key_generations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.vault_key_generations FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.vault_shred_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.vault_shred_requests FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.vault_shred_requests FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.vault_shred_requests FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.vault_pending_shred_cleanups ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.vault_pending_shred_cleanups FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.vault_pending_shred_cleanups FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.vault_pending_shred_cleanups FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.oauth_authorization_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.oauth_authorization_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.oauth_authorization_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.oauth_authorization_sessions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.oauth_token_states ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.oauth_token_states FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.oauth_token_states FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.oauth_token_states FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.oauth_token_leases ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.oauth_token_leases FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.oauth_token_leases FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.oauth_token_leases FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.subject_privacy_salts ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.subject_privacy_salts FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.subject_privacy_salts FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.subject_privacy_salts FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.hpke_debug_capsules ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.hpke_debug_capsules FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.hpke_debug_capsules FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.hpke_debug_capsules FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.data_classification_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.data_classification_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.data_classification_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.data_classification_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.legal_hold_matters ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.legal_hold_matters FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.legal_hold_matters FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.legal_hold_matters FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.legal_hold_custodians ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.legal_hold_custodians FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.legal_hold_custodians FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.legal_hold_custodians FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.provider_connections ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.provider_connections FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.provider_connections FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.provider_connections FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.connection_secret_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.connection_secret_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.connection_secret_bindings FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.connection_secret_bindings FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.logical_models ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.logical_models FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.logical_models FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON tanpopo.logical_models FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON tanpopo.logical_models FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON tanpopo.logical_models FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON tanpopo.logical_models FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON tanpopo.logical_models FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.model_deployments ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.model_deployments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.model_deployments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.model_deployments FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.rate_card_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.rate_card_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.rate_card_versions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON tanpopo.rate_card_versions FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON tanpopo.rate_card_versions FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON tanpopo.rate_card_versions FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON tanpopo.rate_card_versions FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON tanpopo.rate_card_versions FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.rate_card_tiers ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.rate_card_tiers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.rate_card_tiers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON tanpopo.rate_card_tiers FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON tanpopo.rate_card_tiers FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON tanpopo.rate_card_tiers FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON tanpopo.rate_card_tiers FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON tanpopo.rate_card_tiers FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.catalog_price_quarantines ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.catalog_price_quarantines FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.catalog_price_quarantines FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON tanpopo.catalog_price_quarantines FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON tanpopo.catalog_price_quarantines FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON tanpopo.catalog_price_quarantines FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON tanpopo.catalog_price_quarantines FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON tanpopo.catalog_price_quarantines FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.ptu_capacity_commitments ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.ptu_capacity_commitments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.ptu_capacity_commitments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.ptu_capacity_commitments FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.route_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.route_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.route_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.route_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.route_targets ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.route_targets FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.route_targets FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.route_targets FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.config_changelog ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.config_changelog FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.config_changelog FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.config_changelog FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.config_changelog FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.response_cache_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.response_cache_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.response_cache_entries FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.response_cache_entries FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.semantic_cache_namespaces ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.semantic_cache_namespaces FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.semantic_cache_namespaces FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.semantic_cache_namespaces FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.idempotency_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.idempotency_records FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.idempotency_records FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.idempotency_records FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.budget_ledgers ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.budget_ledgers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.budget_ledgers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.budget_ledgers FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.budget_reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.budget_reservations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.budget_reservations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.budget_reservations FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.budget_reservation_ledgers ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.budget_reservation_ledgers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.budget_reservation_ledgers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.budget_reservation_ledgers FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.budget_lease_allocations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.budget_lease_allocations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.budget_lease_allocations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.budget_lease_allocations FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.budget_escrows ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.budget_escrows FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.budget_escrows FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.budget_escrows FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.valkey_hold_checkpoints ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.valkey_hold_checkpoints FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.valkey_hold_checkpoints FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.valkey_hold_checkpoints FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.usage_settlements ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.usage_settlements FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.usage_settlements FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.usage_settlements FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.usage_settlements_2026_11 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.usage_settlements_2026_11 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.usage_settlements_2026_11 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.usage_settlements_2026_11 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.usage_settlements_2026_12 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.usage_settlements_2026_12 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.usage_settlements_2026_12 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.usage_settlements_2026_12 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.usage_settlements_2027_01 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.usage_settlements_2027_01 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.usage_settlements_2027_01 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.usage_settlements_2027_01 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.usage_settlements_default ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.usage_settlements_default FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.usage_settlements_default FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.usage_settlements_default FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.usage_rollups_hourly ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.usage_rollups_hourly FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.usage_rollups_hourly FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.usage_rollups_hourly FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.rollup_watermarks ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.rollup_watermarks FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.rollup_watermarks FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.rollup_watermarks FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.finops_period_seals ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.finops_period_seals FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.finops_period_seals FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.finops_period_seals FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.invoice_reconciliation_imports ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.invoice_reconciliation_imports FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.invoice_reconciliation_imports FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.invoice_reconciliation_imports FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.invoice_variance_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.invoice_variance_lines FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.invoice_variance_lines FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.invoice_variance_lines FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.cost_anomalies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.cost_anomalies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.cost_anomalies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.cost_anomalies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.tenant_staged_files ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.tenant_staged_files FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.tenant_staged_files FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.tenant_staged_files FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.batch_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.batch_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.batch_jobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.batch_jobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.batch_job_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.batch_job_items FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.batch_job_items FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.batch_job_items FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.realtime_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.realtime_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.realtime_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.realtime_sessions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.media_async_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.media_async_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.media_async_jobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.media_async_jobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.conversation_threads ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.conversation_threads FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.conversation_threads FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.conversation_threads FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.conversation_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.conversation_items FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.conversation_items FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.conversation_items FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.rag_knowledge_sources ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.rag_knowledge_sources FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.rag_knowledge_sources FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.rag_knowledge_sources FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.rag_index_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.rag_index_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.rag_index_bindings FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.rag_index_bindings FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.context_compaction_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.context_compaction_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.context_compaction_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.context_compaction_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.mcp_servers ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mcp_servers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mcp_servers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.mcp_servers FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.mcp_tools ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mcp_tools FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mcp_tools FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.mcp_tools FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.mcp_tool_grants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mcp_tool_grants FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mcp_tool_grants FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.mcp_tool_grants FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.mcp_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mcp_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mcp_sessions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.mcp_sessions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.mcp_tool_pins ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mcp_tool_pins FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mcp_tool_pins FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.mcp_tool_pins FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.mcp_drift_reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.mcp_drift_reports FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.mcp_drift_reports FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.mcp_drift_reports FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.approval_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.approval_requests FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.approval_requests FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.approval_requests FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.approval_requests FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.causal_trees ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.causal_trees FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.causal_trees FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.causal_trees FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.agent_endpoints ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.agent_endpoints FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.agent_endpoints FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.agent_endpoints FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.a2a_tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.a2a_tasks FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.a2a_tasks FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.a2a_tasks FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.a2a_push_configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.a2a_push_configs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.a2a_push_configs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.a2a_push_configs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.prompt_templates ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.prompt_templates FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.prompt_templates FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.prompt_templates FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.prompt_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.prompt_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.prompt_versions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.prompt_versions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.prompt_aliases ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.prompt_aliases FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.prompt_aliases FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.prompt_aliases FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.system_preambles ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.system_preambles FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.system_preambles FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.system_preambles FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.eval_suites ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.eval_suites FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.eval_suites FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.eval_suites FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.eval_cases ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.eval_cases FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.eval_cases FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.eval_cases FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.eval_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.eval_runs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.eval_runs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.eval_runs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.eval_case_results ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.eval_case_results FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.eval_case_results FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.eval_case_results FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.org_extension_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.org_extension_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.org_extension_policies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.org_extension_policies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.request_traces_meta ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.request_traces_meta FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.request_traces_meta FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.request_traces_meta FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.request_traces_meta_2026_11 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.request_traces_meta_2026_11 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.request_traces_meta_2026_11 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.request_traces_meta_2026_11 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.request_traces_meta_2026_12 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.request_traces_meta_2026_12 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.request_traces_meta_2026_12 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.request_traces_meta_2026_12 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.request_traces_meta_2027_01 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.request_traces_meta_2027_01 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.request_traces_meta_2027_01 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.request_traces_meta_2027_01 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
ALTER TABLE tanpopo.request_traces_meta_default ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.request_traces_meta_default FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.request_traces_meta_default FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.request_traces_meta_default FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.debug_payload_blobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.debug_payload_blobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.debug_payload_blobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.debug_payload_blobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.audit_chain_heads ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_chain_heads FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_chain_heads FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_chain_heads FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_chain_heads FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.audit_partition_seals ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_partition_seals FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_partition_seals FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_partition_seals FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_partition_seals FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.audit_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_events FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_events FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_events FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_events FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
ALTER TABLE tanpopo.audit_events_2026_11 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_events_2026_11 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_events_2026_11 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_events_2026_11 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_events_2026_11 FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
ALTER TABLE tanpopo.audit_events_2026_12 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_events_2026_12 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_events_2026_12 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_events_2026_12 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_events_2026_12 FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
ALTER TABLE tanpopo.audit_events_2027_01 ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_events_2027_01 FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_events_2027_01 FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_events_2027_01 FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_events_2027_01 FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
ALTER TABLE tanpopo.audit_events_default ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.audit_events_default FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.audit_events_default FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.audit_events_default FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.audit_events_default FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.admin_change_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.admin_change_requests FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.admin_change_requests FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.admin_change_requests FOR ALL TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.admin_change_requests FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.emergency_kill_switches ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.emergency_kill_switches FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.emergency_kill_switches FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON tanpopo.emergency_kill_switches FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON tanpopo.emergency_kill_switches FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));

ALTER TABLE tanpopo.webhook_subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.webhook_subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.webhook_subscriptions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.webhook_subscriptions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.webhook_event_outbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.webhook_event_outbox FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.webhook_event_outbox FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.webhook_event_outbox FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.webhook_deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.webhook_deliveries FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.webhook_deliveries FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.webhook_deliveries FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.notifications_inbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.notifications_inbox FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.notifications_inbox FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.notifications_inbox FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.notification_preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.notification_preferences FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.notification_preferences FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.notification_preferences FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.config_jcs_blobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.config_jcs_blobs FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.config_jcs_blobs FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.config_jcs_blobs FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.config_entity_revisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.config_entity_revisions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.config_entity_revisions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.config_entity_revisions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.config_workspace_revisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.config_workspace_revisions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.config_workspace_revisions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.config_workspace_revisions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.solution_pack_deployments ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.solution_pack_deployments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.solution_pack_deployments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.solution_pack_deployments FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.regional_cells ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.regional_cells FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.regional_cells FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.regional_cells FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.incident_dossiers ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.incident_dossiers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.incident_dossiers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.incident_dossiers FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.fleet_spokes ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.fleet_spokes FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.fleet_spokes FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.fleet_spokes FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.fleet_promotions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.fleet_promotions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.fleet_promotions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.fleet_promotions FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

ALTER TABLE tanpopo.fleet_directives ENABLE ROW LEVEL SECURITY;
ALTER TABLE tanpopo.fleet_directives FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON tanpopo.fleet_directives FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON tanpopo.fleet_directives FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));

-- -----------------------------------------------------------------------------
-- 7. Explicit Per-Role Table ACLs (No PUBLIC Grants; Least-Privilege Per Pool)
-- -----------------------------------------------------------------------------
REVOKE ALL ON TABLE tanpopo.enterprises FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.enterprises TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.enterprises TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.enterprises TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.organizations FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.organizations TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.organizations TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.organizations TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.org_units FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.org_units TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.org_units TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.projects FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.projects TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.projects TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.environments FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.environments TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.environments TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.principals FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.principals TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.principals TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.role_bindings FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.role_bindings TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.role_bindings TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.member_enrollment_tokens FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.member_enrollment_tokens TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.virtual_keys FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.virtual_keys TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.virtual_keys TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.principal_login_directory FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.principal_login_directory TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.principal_login_directory TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.admin_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.admin_sessions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.admin_sessions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.mfa_enrollments FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.mfa_enrollments TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.mfa_enrollments TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.idp_federations FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.idp_federations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.scim_tokens FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.scim_tokens TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.wif_trust_policies FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.wif_trust_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.wif_trust_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.admin_api_tokens FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.admin_api_tokens TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.admin_api_tokens TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.migration_principal_lineage FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.migration_principal_lineage TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.vault_kek_registry FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.vault_kek_registry TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.vault_kek_registry TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.vault_kek_registry TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.org_encryption_keys FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.org_encryption_keys TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.org_encryption_keys TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.project_encryption_keys FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.project_encryption_keys TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.project_encryption_keys TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.secret_credentials FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.secret_credentials TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.secret_credentials TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.vault_key_generations FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.vault_key_generations TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.vault_key_generations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.vault_shred_requests FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.vault_shred_requests TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.vault_pending_shred_cleanups FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.vault_pending_shred_cleanups TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.oauth_authorization_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.oauth_authorization_sessions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.oauth_token_states FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.oauth_token_states TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.oauth_token_states TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.oauth_token_leases FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.oauth_token_leases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.oauth_token_leases TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.subject_privacy_salts FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.subject_privacy_salts TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.subject_privacy_salts TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.hpke_debug_capsules FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.hpke_debug_capsules TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.hpke_debug_capsules TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.data_classification_policies FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.data_classification_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.data_classification_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.legal_hold_matters FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.legal_hold_matters TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.legal_hold_matters TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.legal_hold_custodians FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.legal_hold_custodians TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE tanpopo.legal_hold_custodians TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.tombstone_witness_entries FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.tombstone_witness_entries TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.extension_packages FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.extension_packages TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.extension_packages TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.extension_packages TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.extension_versions FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.extension_versions TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.extension_versions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.extension_versions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.extension_installations FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.extension_installations TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.extension_installations TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.extension_installations TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.extension_ui_descriptors FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.extension_ui_descriptors TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.extension_ui_descriptors TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.provider_adapters FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.provider_adapters TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.provider_adapters TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.provider_adapters TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.provider_connections FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.provider_connections TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.provider_connections TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.connection_secret_bindings FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.connection_secret_bindings TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.connection_secret_bindings TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.model_intelligence_packs FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.model_intelligence_packs TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.model_intelligence_packs TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.model_intelligence_packs TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.logical_models FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.logical_models TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.logical_models TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.logical_models TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.model_deployments FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.model_deployments TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.model_deployments TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.rate_card_versions FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.rate_card_versions TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rate_card_versions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rate_card_versions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.rate_card_tiers FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.rate_card_tiers TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rate_card_tiers TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rate_card_tiers TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.catalog_price_quarantines FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.catalog_price_quarantines TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.catalog_price_quarantines TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.ptu_capacity_commitments FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.ptu_capacity_commitments TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.ptu_capacity_commitments TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.policies FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.route_policies FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.route_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.route_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.route_targets FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.route_targets TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.route_targets TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.config_changelog FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.config_changelog TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE tanpopo.config_changelog TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE tanpopo.config_changelog TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.response_cache_entries FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.response_cache_entries TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.response_cache_entries TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.semantic_cache_namespaces FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.semantic_cache_namespaces TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.semantic_cache_namespaces TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.idempotency_records FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.idempotency_records TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.idempotency_records TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.budget_ledgers FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.budget_ledgers TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.budget_ledgers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.budget_reservations FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.budget_reservations TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.budget_reservations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.budget_reservation_ledgers FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.budget_reservation_ledgers TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.budget_reservation_ledgers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.budget_lease_allocations FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.budget_lease_allocations TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.budget_lease_allocations TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.budget_escrows FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.budget_escrows TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.budget_escrows TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.valkey_hold_checkpoints FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.valkey_hold_checkpoints TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.valkey_hold_checkpoints TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.usage_settlements, tanpopo.usage_settlements_2026_11, tanpopo.usage_settlements_2026_12, tanpopo.usage_settlements_2027_01, tanpopo.usage_settlements_default FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.usage_settlements, tanpopo.usage_settlements_2026_11, tanpopo.usage_settlements_2026_12, tanpopo.usage_settlements_2027_01, tanpopo.usage_settlements_default TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.usage_settlements, tanpopo.usage_settlements_2026_11, tanpopo.usage_settlements_2026_12, tanpopo.usage_settlements_2027_01, tanpopo.usage_settlements_default TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.usage_rollups_hourly FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.usage_rollups_hourly TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.usage_rollups_hourly TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.rollup_watermarks FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rollup_watermarks TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rollup_watermarks TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.finops_period_seals FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.finops_period_seals TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.invoice_reconciliation_imports FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.invoice_reconciliation_imports TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.invoice_variance_lines FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.invoice_variance_lines TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.cost_anomalies FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.cost_anomalies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.cost_anomalies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.tenant_staged_files FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.tenant_staged_files TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.tenant_staged_files TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.batch_jobs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.batch_jobs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.batch_jobs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.batch_job_items FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.batch_job_items TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.batch_job_items TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.realtime_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.realtime_sessions TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.realtime_sessions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.media_async_jobs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.media_async_jobs TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.media_async_jobs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.conversation_threads FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.conversation_threads TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.conversation_threads TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.conversation_items FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.conversation_items TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.conversation_items TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.rag_knowledge_sources FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.rag_knowledge_sources TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rag_knowledge_sources TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.rag_index_bindings FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.rag_index_bindings TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.rag_index_bindings TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.context_compaction_policies FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.context_compaction_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.context_compaction_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.mcp_servers FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.mcp_servers TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_servers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.mcp_tools FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.mcp_tools TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_tools TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.mcp_tool_grants FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.mcp_tool_grants TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_tool_grants TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.mcp_sessions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_sessions TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.mcp_sessions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.mcp_tool_pins FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.mcp_tool_pins TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_tool_pins TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.mcp_drift_reports FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_drift_reports TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.mcp_drift_reports TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.approval_requests FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.approval_requests TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.approval_requests TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.approval_requests TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.causal_trees FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.causal_trees TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.causal_trees TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.agent_endpoints FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.agent_endpoints TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.agent_endpoints TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.a2a_tasks FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.a2a_tasks TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.a2a_tasks TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.a2a_push_configs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.a2a_push_configs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.a2a_push_configs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.prompt_templates FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.prompt_templates TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.prompt_templates TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.prompt_versions FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.prompt_versions TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE tanpopo.prompt_versions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.prompt_aliases FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.prompt_aliases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.prompt_aliases TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.system_preambles FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.system_preambles TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.system_preambles TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.eval_suites FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.eval_suites TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.eval_suites TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.eval_cases FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.eval_cases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.eval_cases TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.eval_runs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.eval_runs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.eval_runs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.eval_case_results FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.eval_case_results TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.eval_case_results TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.org_extension_policies FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.org_extension_policies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.org_extension_policies TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.extension_revocations FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.extension_revocations TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.extension_revocations TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.extension_revocations TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.extension_revocation_actions FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.extension_revocation_actions TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.extension_revocation_actions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.extension_revocation_actions TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.marketplace_feed_cursors FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.marketplace_feed_cursors TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.marketplace_feed_cursors TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.marketplace_index_entries FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.marketplace_index_entries TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.marketplace_index_entries TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.request_traces_meta, tanpopo.request_traces_meta_2026_11, tanpopo.request_traces_meta_2026_12, tanpopo.request_traces_meta_2027_01, tanpopo.request_traces_meta_default FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.request_traces_meta, tanpopo.request_traces_meta_2026_11, tanpopo.request_traces_meta_2026_12, tanpopo.request_traces_meta_2027_01, tanpopo.request_traces_meta_default TO tanpopo_dp_app;
GRANT SELECT ON TABLE tanpopo.request_traces_meta, tanpopo.request_traces_meta_2026_11, tanpopo.request_traces_meta_2026_12, tanpopo.request_traces_meta_2027_01, tanpopo.request_traces_meta_default TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.debug_payload_blobs FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.debug_payload_blobs TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.debug_payload_blobs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.audit_chain_heads FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.audit_chain_heads TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.audit_chain_heads TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.audit_chain_heads TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.audit_partition_seals FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.audit_partition_seals TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE tanpopo.audit_partition_seals TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.audit_events, tanpopo.audit_events_2026_11, tanpopo.audit_events_2026_12, tanpopo.audit_events_2027_01, tanpopo.audit_events_default FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.audit_events, tanpopo.audit_events_2026_11, tanpopo.audit_events_2026_12, tanpopo.audit_events_2027_01, tanpopo.audit_events_default TO tanpopo_dp_app;
GRANT SELECT, INSERT ON TABLE tanpopo.audit_events, tanpopo.audit_events_2026_11, tanpopo.audit_events_2026_12, tanpopo.audit_events_2027_01, tanpopo.audit_events_default TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT ON TABLE tanpopo.audit_events, tanpopo.audit_events_2026_11, tanpopo.audit_events_2026_12, tanpopo.audit_events_2027_01, tanpopo.audit_events_default TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.admin_change_requests FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.admin_change_requests TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.admin_change_requests TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.emergency_kill_switches FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.emergency_kill_switches TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.emergency_kill_switches TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.emergency_kill_switches TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.webhook_subscriptions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.webhook_subscriptions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.webhook_event_outbox FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.webhook_event_outbox TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.webhook_event_outbox TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.webhook_deliveries FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.webhook_deliveries TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.notifications_inbox FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.notifications_inbox TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.notification_preferences FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.notification_preferences TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.cluster_nodes FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.cluster_nodes TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.cluster_nodes TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.distributed_leases FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.distributed_leases TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.distributed_leases TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.config_jcs_blobs FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.config_jcs_blobs TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.config_entity_revisions FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.config_entity_revisions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.config_workspace_revisions FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.config_workspace_revisions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.solution_pack_deployments FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.solution_pack_deployments TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.regional_cells FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.regional_cells TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.regional_cells TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.backup_verification_runs FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.backup_verification_runs TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.chaos_drill_receipts FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE tanpopo.chaos_drill_receipts TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.incident_dossiers FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE tanpopo.incident_dossiers TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.security_advisories FROM PUBLIC;
GRANT SELECT ON TABLE tanpopo.security_advisories TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.security_advisories TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.fleet_spokes FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.fleet_spokes TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.fleet_spoke_binding FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.fleet_spoke_binding TO tanpopo_cp_ops_app;
REVOKE ALL ON TABLE tanpopo.fleet_promotions FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.fleet_promotions TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.fleet_directives FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.fleet_directives TO tanpopo_cp_tenant_app;
REVOKE ALL ON TABLE tanpopo.fleet_directive_watermarks FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE tanpopo.fleet_directive_watermarks TO tanpopo_cp_ops_app;

-- Minimal table grants to 0-member NOLOGIN tanpopo_definer strictly for the 16 audited functions:
GRANT SELECT ON TABLE
    tanpopo.organizations,
    tanpopo.projects,
    tanpopo.principals,
    tanpopo.role_bindings,
    tanpopo.mfa_enrollments,
    tanpopo.admin_change_requests,
    tanpopo.vault_kek_registry,
    tanpopo.org_encryption_keys,
    tanpopo.project_encryption_keys,
    tanpopo.vault_shred_requests,
    tanpopo.legal_hold_matters,
    tanpopo.legal_hold_custodians,
    tanpopo.config_changelog,
    tanpopo.backup_verification_runs,
    tanpopo.principal_login_directory,
    tanpopo.admin_sessions,
    tanpopo.oauth_authorization_sessions,
    tanpopo.wif_trust_policies,
    tanpopo.idp_federations,
    tanpopo.member_enrollment_tokens,
    tanpopo.admin_api_tokens,
    tanpopo.scim_tokens,
    tanpopo.virtual_keys,
    tanpopo.emergency_kill_switches,
    tanpopo.org_extension_policies,
    tanpopo.provider_connections,
    tanpopo.model_deployments,
    tanpopo.webhook_event_outbox,
    tanpopo.rollup_watermarks,
    tanpopo.batch_jobs,
    tanpopo.media_async_jobs,
    tanpopo.budget_lease_allocations,
    tanpopo.tenant_staged_files,
    tanpopo.hpke_debug_capsules,
    tanpopo.budget_reservations,
    tanpopo.approval_requests,
    tanpopo.tombstone_witness_entries
TO tanpopo_definer;
GRANT INSERT, UPDATE ON TABLE tanpopo.tombstone_witness_entries TO tanpopo_definer;

GRANT USAGE, SELECT ON SEQUENCE tanpopo.config_changelog_config_epoch_seq TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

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
ALTER FUNCTION tanpopo.tanpopo_count_kek_dependents(VARCHAR) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_lookup_login_candidates(BYTEA) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_lookup_enrollment_org(BYTEA) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_list_active_global_killswitches() OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_count_extension_dependents(VARCHAR, VARCHAR) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_count_adapter_or_model_dependents(VARCHAR, VARCHAR) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_claim_pending_outbox_orgs(VARCHAR, BIGINT, INT) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_list_expired_rotation_orgs(BIGINT, INT) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_list_changelog_org_deltas(BIGINT, INT) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_resolve_admin_session(BYTEA) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_resolve_oauth_state(VARCHAR) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_resolve_wif_policy(TEXT, VARCHAR) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_resolve_saml_idp(VARCHAR, VARCHAR) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_stage_tenant_tombstone_witness(VARCHAR, VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_stage_system_tombstone_witness(VARCHAR, TEXT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, VARCHAR, BIGINT, VARCHAR, VARCHAR, BIGINT, TEXT, VARCHAR, TEXT, TEXT) OWNER TO tanpopo_definer;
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
ALTER FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT) OWNER TO tanpopo_definer;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_finalize_tombstone_witness_sync(VARCHAR, TEXT, BIGINT, VARCHAR, TEXT, BIGINT) TO tanpopo_cp_tenant_app, tanpopo_cp_ops_app;
