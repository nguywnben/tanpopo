-- =============================================================================
-- TP-IMP-0051 Step 4 (PostgreSQL 0011) — rate_cards_v3_and_uint128_finops
-- Dual-Engine Storage Kernel Part 2 (DOC-09 section 4 Steps 4-8): table bodies,
-- RLS policies and per-role ACLs extracted from the live-verified TEEP-04
-- target contract (frozen, read-only source; sections 4/6/7, identifiers
-- preserved, tanpopo. qualification dropped for runner search_path parity
-- with 0009/0010, owner transfers privilege-guarded). Pre-existing tables
-- are expanded in place (ADD COLUMN appends in target-dictionary order per
-- step; PG physical column order is append-only by design, parity is
-- enforced on column-name sets — see TP-IMP-0051 live verification).
-- *_picos backfills compute micros*1000000+rem in SQL (SPEC-RECON-02/03;
-- never fractional division or ROUND).
-- environments/vault_pending_shred_cleanups need no PG expand (column sets
-- already match the target dictionary; SQLite-only order reconciliation).
-- =============================================================================
SET lock_timeout = '2s';

-- SPEC-RECON-02/03 exact integer monetary helpers (target section 2).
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
REVOKE ALL ON FUNCTION tanpopo.pico_mod_rem(NUMERIC) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tanpopo.pico_mod_rem(NUMERIC) TO tanpopo_migrator, tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app;

-- -----------------------------------------------------------------------------
DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.pico_floor_micros_safe(NUMERIC) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.pico_floor_micros_safe(NUMERIC)';
END;
BEGIN EXECUTE 'ALTER FUNCTION tanpopo.pico_mod_rem(NUMERIC) OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for tanpopo.pico_mod_rem(NUMERIC)';
END;
END $tanpopo_owner$;

-- Expand budget_ledgers to the DOC-09 target dictionary (+20 columns).
ALTER TABLE budget_ledgers ADD COLUMN billing_timezone VARCHAR(64) NOT NULL DEFAULT 'UTC';
ALTER TABLE budget_ledgers ADD COLUMN hard_limit_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (hard_limit_picos >= 0 AND hard_limit_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN hard_limit_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (hard_limit_pico_rem >= 0 AND hard_limit_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN reserved_hold_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (reserved_hold_picos >= 0 AND reserved_hold_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN reserved_hold_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (reserved_hold_pico_rem >= 0 AND reserved_hold_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN settled_actual_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_actual_picos >= 0 AND settled_actual_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN settled_actual_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (settled_actual_pico_rem >= 0 AND settled_actual_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN settled_estimated_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_estimated_picos >= 0 AND settled_estimated_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN settled_estimated_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (settled_estimated_pico_rem >= 0 AND settled_estimated_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN settled_unreconciled_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (settled_unreconciled_picos >= 0 AND settled_unreconciled_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN settled_unreconciled_micros BIGINT NOT NULL DEFAULT 0 CHECK (settled_unreconciled_micros >= 0);
ALTER TABLE budget_ledgers ADD COLUMN settled_unreconciled_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (settled_unreconciled_pico_rem >= 0 AND settled_unreconciled_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN durable_escrow_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (durable_escrow_picos >= 0 AND durable_escrow_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN durable_escrow_micros BIGINT NOT NULL DEFAULT 0 CHECK (durable_escrow_micros >= 0);
ALTER TABLE budget_ledgers ADD COLUMN durable_escrow_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (durable_escrow_pico_rem >= 0 AND durable_escrow_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN quarantined_uncertain_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_picos >= 0 AND quarantined_uncertain_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN quarantined_uncertain_micros BIGINT NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_micros >= 0);
ALTER TABLE budget_ledgers ADD COLUMN quarantined_uncertain_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_pico_rem >= 0 AND quarantined_uncertain_pico_rem <= 999999);
ALTER TABLE budget_ledgers ADD COLUMN negative_carryover_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (negative_carryover_picos >= 0 AND negative_carryover_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_ledgers ADD COLUMN negative_carryover_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (negative_carryover_pico_rem >= 0 AND negative_carryover_pico_rem <= 999999);
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE budget_ledgers DISABLE ROW LEVEL SECURITY;
UPDATE budget_ledgers SET hard_limit_picos = (hard_limit_micros)::numeric * 1000000 + hard_limit_pico_rem, reserved_hold_picos = (reserved_hold_micros)::numeric * 1000000 + reserved_hold_pico_rem, settled_actual_picos = (settled_exact_micros)::numeric * 1000000 + settled_actual_pico_rem, settled_estimated_picos = (settled_estimated_micros)::numeric * 1000000 + settled_estimated_pico_rem, negative_carryover_picos = (negative_carryover_micros)::numeric * 1000000 + negative_carryover_pico_rem;
ALTER TABLE budget_ledgers ENABLE ROW LEVEL SECURITY;
ALTER TABLE budget_ledgers FORCE ROW LEVEL SECURITY;
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_hard_limit_picos_tuple_check CHECK (hard_limit_picos = (hard_limit_micros::numeric * 1000000) + hard_limit_pico_rem::numeric);
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_reserved_hold_picos_tuple_check CHECK (reserved_hold_picos = (reserved_hold_micros::numeric * 1000000) + reserved_hold_pico_rem::numeric);
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_settled_actual_picos_tuple_check CHECK (settled_actual_picos = (settled_exact_micros::numeric * 1000000) + settled_actual_pico_rem::numeric);
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_settled_estimated_picos_tuple_check CHECK (settled_estimated_picos = (settled_estimated_micros::numeric * 1000000) + settled_estimated_pico_rem::numeric);
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_negative_carryover_picos_tuple_check CHECK (negative_carryover_picos = (negative_carryover_micros::numeric * 1000000) + negative_carryover_pico_rem::numeric);
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_budget_ledgers_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.hard_limit_picos := (NEW.hard_limit_micros)::numeric * 1000000 + NEW.hard_limit_pico_rem;
    NEW.reserved_hold_picos := (NEW.reserved_hold_micros)::numeric * 1000000 + NEW.reserved_hold_pico_rem;
    NEW.settled_actual_picos := (NEW.settled_exact_micros)::numeric * 1000000 + NEW.settled_actual_pico_rem;
    NEW.settled_estimated_picos := (NEW.settled_estimated_micros)::numeric * 1000000 + NEW.settled_estimated_pico_rem;
    NEW.negative_carryover_picos := (NEW.negative_carryover_micros)::numeric * 1000000 + NEW.negative_carryover_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_budget_ledgers_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_budget_ledgers_derive_picos ON budget_ledgers;
CREATE TRIGGER trg_budget_ledgers_derive_picos BEFORE INSERT OR UPDATE OF hard_limit_micros, hard_limit_pico_rem, hard_limit_picos, negative_carryover_micros, negative_carryover_pico_rem, negative_carryover_picos, reserved_hold_micros, reserved_hold_pico_rem, reserved_hold_picos, settled_actual_pico_rem, settled_actual_picos, settled_estimated_micros, settled_estimated_pico_rem, settled_estimated_picos, settled_exact_micros ON budget_ledgers
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_budget_ledgers_picos();
-- widen budget_ledgers_scope_type_check: target superset ['ENTERPRISE', 'ORG_UNIT', 'PRINCIPAL']
ALTER TABLE budget_ledgers DROP CONSTRAINT budget_ledgers_scope_type_check;
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_scope_type_check CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'PRINCIPAL', 'VIRTUAL_KEY'));
-- widen budget_ledgers_period_kind_check: target superset ['QUARTERLY', 'WEEKLY']
ALTER TABLE budget_ledgers DROP CONSTRAINT budget_ledgers_period_kind_check;
ALTER TABLE budget_ledgers ADD CONSTRAINT budget_ledgers_period_kind_check CHECK (period_kind IN ('DAILY', 'WEEKLY', 'MONTHLY', 'QUARTERLY', 'TOTAL_LIFETIME'));

-- Expand budget_reservations to the DOC-09 target dictionary (+6 columns).
ALTER TABLE budget_reservations ADD COLUMN hold_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (hold_picos >= 0 AND hold_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_reservations ADD COLUMN hold_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (hold_pico_rem >= 0 AND hold_pico_rem <= 999999);
ALTER TABLE budget_reservations ADD COLUMN billing_period_ref_ms BIGINT NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0);
ALTER TABLE budget_reservations ADD COLUMN holder_id VARCHAR(128);
ALTER TABLE budget_reservations ADD COLUMN fencing_epoch BIGINT NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1);
ALTER TABLE budget_reservations ADD COLUMN dispatched_upstream BOOLEAN NOT NULL DEFAULT FALSE;
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE budget_reservations DISABLE ROW LEVEL SECURITY;
UPDATE budget_reservations SET hold_picos = (hold_micros)::numeric * 1000000 + hold_pico_rem;
ALTER TABLE budget_reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE budget_reservations FORCE ROW LEVEL SECURITY;
ALTER TABLE budget_reservations ADD CONSTRAINT budget_reservations_hold_picos_tuple_check CHECK (hold_picos = (hold_micros::numeric * 1000000) + hold_pico_rem::numeric);
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_budget_reservations_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.hold_picos := (NEW.hold_micros)::numeric * 1000000 + NEW.hold_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_budget_reservations_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_budget_reservations_derive_picos ON budget_reservations;
CREATE TRIGGER trg_budget_reservations_derive_picos BEFORE INSERT OR UPDATE OF hold_micros, hold_pico_rem, hold_picos ON budget_reservations
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_budget_reservations_picos();
-- widen budget_reservations_state_check: target superset ['ESCROW_ACTIVE', 'RELEASED_ABORTED', 'RESERVATION_HELD', 'SETTLED_ACTUAL', 'SETTLED_UNRECONCILED']
ALTER TABLE budget_reservations DROP CONSTRAINT budget_reservations_state_check;
ALTER TABLE budget_reservations ADD CONSTRAINT budget_reservations_state_check CHECK (state IN ('RESERVATION_HELD', 'ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED', 'RESERVED_HOLD', 'RELEASED_UNUSED', 'STREAMING_ACCRUING', 'SETTLED_EXACT', 'SETTLED_UNMETERED_FLAGGED', 'EXPIRED_RECLAIMED'));

-- Expand budget_reservation_ledgers to the DOC-09 target dictionary (+3 columns).
ALTER TABLE budget_reservation_ledgers ADD COLUMN held_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (held_picos >= 0 AND held_picos <= 9223372036854775807999999::numeric);
ALTER TABLE budget_reservation_ledgers ADD COLUMN held_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (held_pico_rem >= 0 AND held_pico_rem <= 999999);
ALTER TABLE budget_reservation_ledgers ADD COLUMN billing_period_ref_ms BIGINT NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0);
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE budget_reservation_ledgers DISABLE ROW LEVEL SECURITY;
UPDATE budget_reservation_ledgers SET held_picos = (held_micros)::numeric * 1000000 + held_pico_rem;
ALTER TABLE budget_reservation_ledgers ENABLE ROW LEVEL SECURITY;
ALTER TABLE budget_reservation_ledgers FORCE ROW LEVEL SECURITY;
ALTER TABLE budget_reservation_ledgers ADD CONSTRAINT budget_reservation_ledgers_held_picos_tuple_check CHECK (held_picos = (held_micros::numeric * 1000000) + held_pico_rem::numeric);
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_budget_reservation_ledgers_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.held_picos := (NEW.held_micros)::numeric * 1000000 + NEW.held_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_budget_reservation_ledgers_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_budget_reservation_ledgers_derive_picos ON budget_reservation_ledgers;
CREATE TRIGGER trg_budget_reservation_ledgers_derive_picos BEFORE INSERT OR UPDATE OF held_micros, held_pico_rem, held_picos ON budget_reservation_ledgers
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_budget_reservation_ledgers_picos();

-- Expand usage_settlements to the DOC-09 target dictionary (+11 columns).
ALTER TABLE usage_settlements ADD COLUMN billing_period_ref_ms BIGINT NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0);
ALTER TABLE usage_settlements ADD COLUMN org_unit_id VARCHAR(40);
ALTER TABLE usage_settlements ADD COLUMN subject_pseudonym VARCHAR(40);
ALTER TABLE usage_settlements ADD COLUMN cost_center VARCHAR(64);
ALTER TABLE usage_settlements ADD COLUMN causal_root_id VARCHAR(64);
ALTER TABLE usage_settlements ADD COLUMN is_leaf_execution BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE usage_settlements ADD COLUMN rate_card_version_id VARCHAR(40);
ALTER TABLE usage_settlements ADD COLUMN capacity_tier VARCHAR(24) NOT NULL DEFAULT 'PAYG' CHECK (capacity_tier IN ('PAYG', 'PROVISIONED', 'PAYG_SPILLOVER', 'BATCH'));
ALTER TABLE usage_settlements ADD COLUMN platform_fee_bps INTEGER NOT NULL DEFAULT 0 CHECK (platform_fee_bps >= 0 AND platform_fee_bps <= 10000);
ALTER TABLE usage_settlements ADD COLUMN total_cost_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (total_cost_picos >= 0 AND total_cost_picos <= 9223372036854775807999999::numeric);
ALTER TABLE usage_settlements ADD COLUMN total_cost_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_pico_rem >= 0 AND total_cost_pico_rem <= 999999);
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE usage_settlements DISABLE ROW LEVEL SECURITY;
UPDATE usage_settlements SET total_cost_picos = (total_cost_micros)::numeric * 1000000 + total_cost_pico_rem;
ALTER TABLE usage_settlements ENABLE ROW LEVEL SECURITY;
ALTER TABLE usage_settlements FORCE ROW LEVEL SECURITY;
ALTER TABLE usage_settlements ADD CONSTRAINT usage_settlements_total_cost_picos_tuple_check CHECK (total_cost_picos = (total_cost_micros::numeric * 1000000) + total_cost_pico_rem::numeric);
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_usage_settlements_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.total_cost_picos := (NEW.total_cost_micros)::numeric * 1000000 + NEW.total_cost_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_usage_settlements_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_usage_settlements_derive_picos ON usage_settlements;
CREATE TRIGGER trg_usage_settlements_derive_picos BEFORE INSERT OR UPDATE OF total_cost_micros, total_cost_pico_rem, total_cost_picos ON usage_settlements
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_usage_settlements_picos();
-- widen usage_settlements_usage_accuracy_check: target superset ['ACTUAL', 'UNRECONCILED']
ALTER TABLE usage_settlements DROP CONSTRAINT usage_settlements_usage_accuracy_check;
ALTER TABLE usage_settlements ADD CONSTRAINT usage_settlements_usage_accuracy_check CHECK (usage_accuracy IN ('EXACT', 'ACTUAL', 'ESTIMATED', 'UNMETERED_FLAGGED', 'UNRECONCILED'));

-- Expand usage_rollups_hourly to the DOC-09 target dictionary (+11 columns).
ALTER TABLE usage_rollups_hourly ADD COLUMN exact_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (exact_picos >= 0 AND exact_picos <= 99999999999999999999999999999999999999::numeric);
ALTER TABLE usage_rollups_hourly ADD COLUMN exact_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (exact_pico_rem >= 0 AND exact_pico_rem <= 999999);
ALTER TABLE usage_rollups_hourly ADD COLUMN estimated_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (estimated_picos >= 0 AND estimated_picos <= 99999999999999999999999999999999999999::numeric);
ALTER TABLE usage_rollups_hourly ADD COLUMN estimated_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (estimated_pico_rem >= 0 AND estimated_pico_rem <= 999999);
ALTER TABLE usage_rollups_hourly ADD COLUMN unreconciled_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (unreconciled_picos >= 0 AND unreconciled_picos <= 99999999999999999999999999999999999999::numeric);
ALTER TABLE usage_rollups_hourly ADD COLUMN unreconciled_micro_usd BIGINT DEFAULT 0 CHECK (unreconciled_micro_usd IS NULL OR (unreconciled_micro_usd >= 0));
ALTER TABLE usage_rollups_hourly ADD COLUMN unreconciled_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (unreconciled_pico_rem >= 0 AND unreconciled_pico_rem <= 999999);
ALTER TABLE usage_rollups_hourly ADD COLUMN total_cost_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (total_cost_picos >= 0 AND total_cost_picos <= 99999999999999999999999999999999999999::numeric);
ALTER TABLE usage_rollups_hourly ADD COLUMN total_floor_micros BIGINT DEFAULT 0 CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0));
ALTER TABLE usage_rollups_hourly ADD COLUMN total_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999);
ALTER TABLE usage_rollups_hourly ADD COLUMN micros_projection_overflowed BOOLEAN NOT NULL DEFAULT FALSE;
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE usage_rollups_hourly DISABLE ROW LEVEL SECURITY;
UPDATE usage_rollups_hourly SET exact_picos = (COALESCE(exact_micro_usd, 0))::numeric * 1000000 + exact_pico_rem, estimated_picos = (COALESCE(estimated_micro_usd, 0))::numeric * 1000000 + estimated_pico_rem;
ALTER TABLE usage_rollups_hourly ENABLE ROW LEVEL SECURITY;
ALTER TABLE usage_rollups_hourly FORCE ROW LEVEL SECURITY;
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_usage_rollups_hourly_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.exact_picos := (COALESCE(NEW.exact_micro_usd, 0))::numeric * 1000000 + NEW.exact_pico_rem;
    NEW.estimated_picos := (COALESCE(NEW.estimated_micro_usd, 0))::numeric * 1000000 + NEW.estimated_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_usage_rollups_hourly_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_usage_rollups_hourly_derive_picos ON usage_rollups_hourly;
CREATE TRIGGER trg_usage_rollups_hourly_derive_picos BEFORE INSERT OR UPDATE OF estimated_micro_usd, estimated_pico_rem, estimated_picos, exact_micro_usd, exact_pico_rem, exact_picos ON usage_rollups_hourly
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_usage_rollups_hourly_picos();

-- Expand valkey_hold_checkpoints to the DOC-09 target dictionary (+4 columns).
ALTER TABLE valkey_hold_checkpoints ADD COLUMN valkey_run_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE valkey_hold_checkpoints ADD COLUMN fencing_epoch BIGINT NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1);
ALTER TABLE valkey_hold_checkpoints ADD COLUMN active_hold_picos NUMERIC(38, 0) NOT NULL DEFAULT 0 CHECK (active_hold_picos >= 0 AND active_hold_picos <= 9223372036854775807999999::numeric);
ALTER TABLE valkey_hold_checkpoints ADD COLUMN active_hold_pico_rem INTEGER NOT NULL DEFAULT 0 CHECK (active_hold_pico_rem >= 0 AND active_hold_pico_rem <= 999999);
-- Backfill under DISABLED row security (cf. 0009 principals).
ALTER TABLE valkey_hold_checkpoints DISABLE ROW LEVEL SECURITY;
UPDATE valkey_hold_checkpoints SET active_hold_picos = (active_hold_micro_usd)::numeric * 1000000 + active_hold_pico_rem;
ALTER TABLE valkey_hold_checkpoints ENABLE ROW LEVEL SECURITY;
ALTER TABLE valkey_hold_checkpoints FORCE ROW LEVEL SECURITY;
ALTER TABLE valkey_hold_checkpoints ADD CONSTRAINT valkey_hold_checkpoints_active_hold_picos_tuple_check CHECK (active_hold_picos = (active_hold_micro_usd::numeric * 1000000) + active_hold_pico_rem::numeric);
-- Derivation trigger: legacy micros-only writers converge to tuple parity.
CREATE OR REPLACE FUNCTION tanpopo.tanpopo_derive_valkey_hold_checkpoints_picos()
RETURNS TRIGGER LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    NEW.active_hold_picos := (NEW.active_hold_micro_usd)::numeric * 1000000 + NEW.active_hold_pico_rem;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION tanpopo.tanpopo_derive_valkey_hold_checkpoints_picos() FROM PUBLIC;
DROP TRIGGER IF EXISTS trg_valkey_hold_checkpoints_derive_picos ON valkey_hold_checkpoints;
CREATE TRIGGER trg_valkey_hold_checkpoints_derive_picos BEFORE INSERT OR UPDATE OF active_hold_micro_usd, active_hold_pico_rem, active_hold_picos ON valkey_hold_checkpoints
FOR EACH ROW EXECUTE FUNCTION tanpopo.tanpopo_derive_valkey_hold_checkpoints_picos();

-- Expand provider_connections to the DOC-09 target dictionary (+4 columns).
ALTER TABLE provider_connections ADD COLUMN baa_covered BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE provider_connections ADD COLUMN upstream_zdr_verified BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE provider_connections ADD COLUMN sub_state VARCHAR(32);
ALTER TABLE provider_connections ADD COLUMN drain_timeout_ms INTEGER NOT NULL DEFAULT 90000 CHECK (drain_timeout_ms >= 0 AND drain_timeout_ms <= 300000);
-- widen provider_connections_state_check: target superset ['DELETED', 'DISABLED', 'DRAINING', 'RETIRED', 'UNVERIFIED']
ALTER TABLE provider_connections DROP CONSTRAINT provider_connections_state_check;
ALTER TABLE provider_connections ADD CONSTRAINT provider_connections_state_check CHECK (state IN ('DRAFT', 'UNVERIFIED', 'VALIDATING', 'ACTIVE', 'DEGRADED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'SUSPENDED_BY_ADMIN', 'REVOKED', 'ARCHIVED'));

-- Expand logical_models to the DOC-09 target dictionary (+7 columns).
ALTER TABLE logical_models ADD COLUMN state VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED'));
ALTER TABLE logical_models ADD COLUMN spdx_license_id VARCHAR(64);
ALTER TABLE logical_models ADD COLUMN license_class VARCHAR(40) NOT NULL DEFAULT 'PROPRIETARY_COMMERCIAL' CHECK (license_class IN ('PROPRIETARY_COMMERCIAL', 'OPEN_PERMISSIVE', 'OPEN_RESTRICTED_JURISDICTION', 'NON_COMMERCIAL_RESEARCH'));
ALTER TABLE logical_models ADD COLUMN restricted_jurisdictions_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE logical_models ADD COLUMN output_distillation_prohibited BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE logical_models ADD COLUMN sunset_at_ms BIGINT;
ALTER TABLE logical_models ADD COLUMN replacement_model_slug VARCHAR(128);
-- widen logical_models_modality_kind_check: target superset ['AUDIO', 'FIM', 'IMAGE', 'MODERATION', 'OCR', 'VIDEO']
ALTER TABLE logical_models DROP CONSTRAINT logical_models_modality_kind_check;
ALTER TABLE logical_models ADD CONSTRAINT logical_models_modality_kind_check CHECK (modality_kind IN ('CHAT', 'EMBEDDING', 'RERANK', 'MULTIMODAL', 'AUDIO', 'IMAGE', 'VIDEO', 'OCR', 'MODERATION', 'FIM'));

-- Expand model_deployments to the DOC-09 target dictionary (+3 columns).
ALTER TABLE model_deployments ADD COLUMN availability_scope VARCHAR(32) NOT NULL DEFAULT 'ACCOUNT_ENTITLED' CHECK (availability_scope IN ('ACCOUNT_ENTITLED', 'REFERENCE_CATALOG', 'CUSTOM_DEPLOYMENT'));
ALTER TABLE model_deployments ADD COLUMN active_rate_card_version_id VARCHAR(40);
ALTER TABLE model_deployments ADD COLUMN lifecycle_state VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (lifecycle_state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED'));
-- widen model_deployments_state_check: target superset ['ACTIVE', 'DELETED', 'DEPRECATED', 'DISCOVERED', 'DRAINING', 'RETIRED']
ALTER TABLE model_deployments DROP CONSTRAINT model_deployments_state_check;
ALTER TABLE model_deployments ADD CONSTRAINT model_deployments_state_check CHECK (state IN ('PROVISIONED', 'ACTIVE_HEALTHY', 'THROTTLED_COOLDOWN', 'CIRCUIT_OPEN_UNHEALTHY', 'HALF_OPEN_PROBING', 'DRAINING_MAINTENANCE', 'DISABLED', 'DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'RETIRED', 'DELETED'));

-- Expand policies to the DOC-09 target dictionary (+3 columns).
ALTER TABLE policies ADD COLUMN expression_ast_jcs JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE policies ADD COLUMN priority_rank INTEGER NOT NULL DEFAULT 100 CHECK (priority_rank >= 0);
ALTER TABLE policies ADD COLUMN compliance_profile VARCHAR(32) NOT NULL DEFAULT 'STANDARD';
-- widen policies_scope_type_check: target superset ['ENTERPRISE', 'ORG_UNIT']
ALTER TABLE policies DROP CONSTRAINT policies_scope_type_check;
ALTER TABLE policies ADD CONSTRAINT policies_scope_type_check CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'VIRTUAL_KEY'));
-- widen policies_policy_type_check: target superset ['ABAC_EXPRESSION', 'LICENSE_COMPLIANCE']
ALTER TABLE policies DROP CONSTRAINT policies_policy_type_check;
ALTER TABLE policies ADD CONSTRAINT policies_policy_type_check CHECK (policy_type IN ('MODEL_ALLOWLIST', 'DATA_RESIDENCY', 'RATE_LIMIT', 'GUARDRAIL', 'MCP_GOVERNANCE', 'RESPONSE_CACHE', 'ABAC_EXPRESSION', 'LICENSE_COMPLIANCE'));

-- Expand route_policies to the DOC-09 target dictionary (+6 columns).
ALTER TABLE route_policies ADD COLUMN state VARCHAR(24) NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DRAFT', 'SIMULATED', 'CANARY_ACTIVE', 'ACTIVE', 'DISABLED', 'SUPERSEDED', 'DELETED'));
ALTER TABLE route_policies ADD COLUMN conditional_rules_ast_jcs JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE route_policies ADD COLUMN hedging_config_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE route_policies ADD COLUMN context_overflow_policy VARCHAR(32) NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (context_overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_SLIDING_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL'));
ALTER TABLE route_policies ADD COLUMN upstream_prompt_cache_policy VARCHAR(24) NOT NULL DEFAULT 'OFF' CHECK (upstream_prompt_cache_policy IN ('OFF', 'AUTO_5M_DEFAULT', 'EXTENDED_1H_OPT_IN'));
ALTER TABLE route_policies ADD COLUMN semantic_cache_policy_json JSONB NOT NULL DEFAULT '{}'::jsonb;
-- widen route_policies_strategy_check: target superset ['HYBRID_GPU_BURST', 'PREFIX_AFFINITY_CONSISTENT_HASH', 'WASM_CUSTOM_SCORER']
ALTER TABLE route_policies DROP CONSTRAINT route_policies_strategy_check;
ALTER TABLE route_policies ADD CONSTRAINT route_policies_strategy_check CHECK (strategy IN ('PRIORITY_FAILOVER', 'WEIGHTED_ROUND_ROBIN', 'WEIGHTED', 'LOWEST_COST', 'LOWEST_LATENCY_EWMA', 'PREFIX_AFFINITY_CONSISTENT_HASH', 'HYBRID_GPU_BURST', 'WASM_CUSTOM_SCORER'));

-- Expand route_targets to the DOC-09 target dictionary (+2 columns).
ALTER TABLE route_targets ADD COLUMN canary_weight_bps INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000);
ALTER TABLE route_targets ADD COLUMN is_spillover_fallback BOOLEAN NOT NULL DEFAULT FALSE;

-- Expand response_cache_entries to the DOC-09 target dictionary (+2 columns).
ALTER TABLE response_cache_entries ADD COLUMN policy_version BIGINT NOT NULL DEFAULT 1 CHECK (policy_version >= 1);
ALTER TABLE response_cache_entries ADD COLUMN residency_zone VARCHAR(32) NOT NULL DEFAULT 'GLOBAL';
-- widen response_cache_entries_aead_alg_check: target superset ['AES-256-GCM-RANDNONCE']
ALTER TABLE response_cache_entries DROP CONSTRAINT response_cache_entries_aead_alg_check;
ALTER TABLE response_cache_entries ADD CONSTRAINT response_cache_entries_aead_alg_check CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE'));

-- Expand member_enrollment_tokens to the DOC-09 target dictionary (+1 columns).
ALTER TABLE member_enrollment_tokens ADD COLUMN token_sha256 BYTEA CHECK (token_sha256 IS NULL OR pg_catalog.octet_length(token_sha256) <= 32);

-- Expand org_encryption_keys to the DOC-09 target dictionary (+2 columns).
ALTER TABLE org_encryption_keys ADD COLUMN envelope_version INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2);
ALTER TABLE org_encryption_keys ADD COLUMN byok_kms_uri TEXT;
-- widen org_encryption_keys_aead_alg_check: target superset ['AES-256-GCM-RANDNONCE']
ALTER TABLE org_encryption_keys DROP CONSTRAINT org_encryption_keys_aead_alg_check;
ALTER TABLE org_encryption_keys ADD CONSTRAINT org_encryption_keys_aead_alg_check CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE'));

-- Expand project_encryption_keys to the DOC-09 target dictionary (+1 columns).
ALTER TABLE project_encryption_keys ADD COLUMN envelope_version INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2);
-- widen project_encryption_keys_aead_alg_check: target superset ['AES-256-GCM-RANDNONCE']
ALTER TABLE project_encryption_keys DROP CONSTRAINT project_encryption_keys_aead_alg_check;
ALTER TABLE project_encryption_keys ADD CONSTRAINT project_encryption_keys_aead_alg_check CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE'));

-- Expand secret_credentials to the DOC-09 target dictionary (+4 columns).
ALTER TABLE secret_credentials ADD COLUMN secret_version BIGINT NOT NULL DEFAULT 1 CHECK (secret_version >= 1);
ALTER TABLE secret_credentials ADD COLUMN envelope_version INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2);
ALTER TABLE secret_credentials ADD COLUMN rotation_schedule_cron VARCHAR(64);
ALTER TABLE secret_credentials ADD COLUMN next_rotation_at_ms BIGINT;
-- widen secret_credentials_secret_kind_check: target superset ['AWS_CREDENTIALS', 'GIT_SOURCE_AUTH', 'MTLS_KEYPAIR', 'OAUTH_CLIENT', 'SPOKE_ED25519_KEY', 'TELEGRAM_BOT_TOKEN', 'WEBHOOK_HMAC']
ALTER TABLE secret_credentials DROP CONSTRAINT secret_credentials_secret_kind_check;
ALTER TABLE secret_credentials ADD CONSTRAINT secret_credentials_secret_kind_check CHECK (secret_kind IN ('API_KEY', 'OAUTH2_TOKEN_SET', 'OAUTH_CLIENT', 'HMAC_SECRET', 'AWS_SIGV4_KEY', 'AWS_CREDENTIALS', 'MTLS_CLIENT_CERT', 'MTLS_KEYPAIR', 'WEBHOOK_HMAC_SECRET', 'WEBHOOK_HMAC', 'OCI_REGISTRY_AUTH', 'GIT_SOURCE_AUTH', 'TELEGRAM_BOT_TOKEN', 'SPOKE_ED25519_KEY'));
-- widen secret_credentials_aead_alg_check: target superset ['AES-256-GCM-RANDNONCE']
ALTER TABLE secret_credentials DROP CONSTRAINT secret_credentials_aead_alg_check;
ALTER TABLE secret_credentials ADD CONSTRAINT secret_credentials_aead_alg_check CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE'));

-- Expand virtual_keys to the DOC-09 target dictionary (+4 columns).
ALTER TABLE virtual_keys ADD COLUMN cidr_allowlist_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE virtual_keys ADD COLUMN cost_center VARCHAR(64);
ALTER TABLE virtual_keys ADD COLUMN attribution_tags_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE virtual_keys ADD COLUMN subject_pseudonym VARCHAR(40);
-- widen virtual_keys_state_check: target superset ['ISSUED_ACTIVE', 'ROTATING_GRACE']
ALTER TABLE virtual_keys DROP CONSTRAINT virtual_keys_state_check;
ALTER TABLE virtual_keys ADD CONSTRAINT virtual_keys_state_check CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID', 'QUOTA_PAUSED', 'SUSPENDED', 'REVOKED', 'EXPIRED', 'PURGED_METADATA_RETAINED'));

-- config_changelog: enable target FORCE RLS + hybrid policies (RC9 gap).
-- Per-role TO clauses restored per target section 6 (Security Auditor
-- MEDIUM-3): policies apply only to the named serving roles, never
-- PUBLIC. The operator-fence policy covers all three serving roles
-- because tenancy writes (incl. CreateOrganization) run under the
-- operator fence on the control-tenant pool by design (RC9 legacy
-- fence semantics; an ops-only TO clause breaks that prod path).
-- DEVIATION (retained): hybrid_ops expression uses the fence the Go
-- pools actually set (app.is_instance_operator = true, driver.go
-- WithOperatorTx) and covers org-scoped operator writes
-- (CreateOrganization changelog append runs under the operator
-- fence with org_id set). The target expression
-- (app.system_principal_tx = on AND org_id IS NULL) is set by no
-- pool and would deny that write path.
-- DEVIATION: hybrid_owner_access policy scoped TO the table owner
-- (created dynamically below) so owner-run legacy harnesses
-- (CI tanpopo_app) keep working under FORCE; serving pools are
-- not the owner and remain fenced by the role policies above.
ALTER TABLE config_changelog ENABLE ROW LEVEL SECURITY;
ALTER TABLE config_changelog FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON config_changelog FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY hybrid_tenant_isolation ON config_changelog FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY hybrid_ops_system_isolation ON config_changelog FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app, tanpopo_cp_ops_app USING (pg_catalog.current_setting('app.is_instance_operator', true) OPERATOR(pg_catalog.=) 'true') WITH CHECK (pg_catalog.current_setting('app.is_instance_operator', true) OPERATOR(pg_catalog.=) 'true');
DO $tanpopo_cc_owner$
DECLARE owner_name text;
BEGIN
    SELECT c.relowner::pg_catalog.regrole::pg_catalog.text INTO owner_name FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = pg_catalog.current_schema() AND c.relname = 'config_changelog';
    IF owner_name IS NOT NULL THEN EXECUTE pg_catalog.format('CREATE POLICY hybrid_owner_access ON config_changelog FOR ALL TO %I USING (true) WITH CHECK (true)', owner_name); END IF;
END $tanpopo_cc_owner$;

-- New table model_intelligence_packs (target block, owner transfer guarded below).
-- [041/129] (G3 | SCEN-E | RLS=GLOBAL_RO_CAT) model_intelligence_packs — Signed .tpmpack model intelligence bundles with Ed25519 provenance (DOM-03, FEAT-018)
CREATE TABLE model_intelligence_packs (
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

REVOKE ALL ON TABLE model_intelligence_packs FROM PUBLIC;
GRANT SELECT ON TABLE model_intelligence_packs TO tanpopo_dp_app;
GRANT SELECT ON TABLE model_intelligence_packs TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE model_intelligence_packs TO tanpopo_cp_ops_app;

-- New table rate_card_versions (target block, owner transfer guarded below).
-- [044/129] (G3 | SCEN-E | RLS=HYBRID_GLOBAL_CAT) rate_card_versions — Immutable 4-layer precedence Rate Card v3 versions (ADR-CAND-08, FEAT-017, FEAT-020, BRULE-006)
CREATE TABLE rate_card_versions (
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
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (logical_model_id) REFERENCES logical_models(id) ON DELETE RESTRICT
);

ALTER TABLE rate_card_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE rate_card_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON rate_card_versions FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON rate_card_versions FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON rate_card_versions FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON rate_card_versions FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON rate_card_versions FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON rate_card_versions FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
REVOKE ALL ON TABLE rate_card_versions FROM PUBLIC;
GRANT SELECT ON TABLE rate_card_versions TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rate_card_versions TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rate_card_versions TO tanpopo_cp_ops_app;

-- New table rate_card_tiers (target block, owner transfer guarded below).
-- [045/129] (G3 | SCEN-E | RLS=HYBRID_GLOBAL_CAT) rate_card_tiers — Multi-unit bracketed pico-USD rate tiers across 17 canonical meters (ADR-CAND-08, SPEC-RECON-05, FEAT-017)
CREATE TABLE rate_card_tiers (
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
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (rate_card_version_id) REFERENCES rate_card_versions(id) ON DELETE CASCADE,
    CHECK (unit_denominator IN (1, 1000, 1000000))
);

ALTER TABLE rate_card_tiers ENABLE ROW LEVEL SECURITY;
ALTER TABLE rate_card_tiers FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON rate_card_tiers FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON rate_card_tiers FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON rate_card_tiers FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON rate_card_tiers FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON rate_card_tiers FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON rate_card_tiers FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
REVOKE ALL ON TABLE rate_card_tiers FROM PUBLIC;
GRANT SELECT ON TABLE rate_card_tiers TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rate_card_tiers TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rate_card_tiers TO tanpopo_cp_ops_app;

-- New table catalog_price_quarantines (target block, owner transfer guarded below).
-- [046/129] (G3 | SCEN-E | RLS=HYBRID_GLOBAL_CAT) catalog_price_quarantines — Anti-poisoning quarantine queue for >25% feed price swings or unexpected 0-rate flips (FEAT-018, BRULE-007)
CREATE TABLE catalog_price_quarantines (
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
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (active_rate_card_version_id) REFERENCES rate_card_versions(id) ON DELETE RESTRICT
);

ALTER TABLE catalog_price_quarantines ENABLE ROW LEVEL SECURITY;
ALTER TABLE catalog_price_quarantines FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON catalog_price_quarantines FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY catalog_tenant_read ON catalog_price_quarantines FOR SELECT TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id IS NULL OR org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_write ON catalog_price_quarantines FOR INSERT TO tanpopo_cp_tenant_app WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_update ON catalog_price_quarantines FOR UPDATE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_tenant_delete ON catalog_price_quarantines FOR DELETE TO tanpopo_cp_tenant_app USING (org_id IS NOT NULL AND org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
CREATE POLICY catalog_ops_manage ON catalog_price_quarantines FOR ALL TO tanpopo_cp_ops_app USING (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK (org_id IS NULL AND (pg_catalog.current_setting('app.system_principal_tx', true) OPERATOR(pg_catalog.=) 'on'));
REVOKE ALL ON TABLE catalog_price_quarantines FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE catalog_price_quarantines TO tanpopo_cp_tenant_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE catalog_price_quarantines TO tanpopo_cp_ops_app;

-- New table ptu_capacity_commitments (target block, owner transfer guarded below).
-- [047/129] (G3 | SCEN-E | RLS=TENANT) ptu_capacity_commitments — Provisioned Throughput Unit (PTU) capacity commitments & spillover thresholds (DOC-02 §3.3, FEAT-016, FEAT-040)
CREATE TABLE ptu_capacity_commitments (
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
    FOREIGN KEY (org_id, deployment_id) REFERENCES model_deployments(org_id, id) ON DELETE CASCADE,
    CHECK (hourly_commitment_picos = (hourly_commitment_micros::numeric * 1000000) + hourly_commitment_pico_rem::numeric)
);

ALTER TABLE ptu_capacity_commitments ENABLE ROW LEVEL SECURITY;
ALTER TABLE ptu_capacity_commitments FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON ptu_capacity_commitments FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON ptu_capacity_commitments FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE ptu_capacity_commitments FROM PUBLIC;
GRANT SELECT ON TABLE ptu_capacity_commitments TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE ptu_capacity_commitments TO tanpopo_cp_tenant_app;

-- New table budget_lease_allocations (target block, owner transfer guarded below).
-- [058/129] (G4 | SCEN-E | RLS=TENANT) budget_lease_allocations — Epoch-fenced pod/cell/Valkey budget slice leases with EXPIRED_UNCERTAIN_QUARANTINED conservation (ADR-CAND-22, DOC-03 §2.2)
CREATE TABLE budget_lease_allocations (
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
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (granted_picos = (granted_micros::numeric * 1000000) + granted_pico_rem::numeric),
    CHECK (settled_from_slice_picos = (settled_from_slice_micros::numeric * 1000000) + settled_from_slice_rem::numeric),
    CHECK (quarantined_picos = (quarantined_micros::numeric * 1000000) + quarantined_pico_rem::numeric)
);

ALTER TABLE budget_lease_allocations ENABLE ROW LEVEL SECURITY;
ALTER TABLE budget_lease_allocations FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON budget_lease_allocations FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON budget_lease_allocations FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE budget_lease_allocations FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE budget_lease_allocations TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE budget_lease_allocations TO tanpopo_cp_tenant_app;

-- New table budget_escrows (target block, owner transfer guarded below).
-- [059/129] (G4 | SCEN-E | RLS=TENANT) budget_escrows — Durable long-lived escrows for /v1/batches, /v1/realtime, async media, A2A trees & eval runs (ADR-CAND-22, BRULE-018, LC-05)
CREATE TABLE budget_escrows (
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
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos = (escrowed_micros::numeric * 1000000) + escrowed_pico_rem::numeric),
    CHECK (settled_picos = (settled_micros::numeric * 1000000) + settled_pico_rem::numeric),
    CHECK (released_picos = (released_micros::numeric * 1000000) + released_pico_rem::numeric)
);

ALTER TABLE budget_escrows ENABLE ROW LEVEL SECURITY;
ALTER TABLE budget_escrows FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON budget_escrows FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON budget_escrows FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE budget_escrows FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON TABLE budget_escrows TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE budget_escrows TO tanpopo_cp_tenant_app;

-- New table rollup_watermarks (target block, owner transfer guarded below).
-- [063/129] (G4 | SCEN-E | RLS=TENANT) rollup_watermarks — Dirty-org watermark cursor for O(k_active_orgs) rollup.Aggregator folding (ARCH-003, SPEC-RECON-05, FEAT-039)
CREATE TABLE rollup_watermarks (
    org_id                               VARCHAR(40) NOT NULL,
    pipeline_name                        VARCHAR(32) NOT NULL DEFAULT 'HOURLY_FINOPS',
    last_settled_at_ms                   BIGINT NOT NULL DEFAULT 0 CHECK (last_settled_at_ms >= 0),
    last_settlement_id                   VARCHAR(40) NOT NULL DEFAULT '',
    dirty_since_ms                       BIGINT,
    updated_at_ms                        BIGINT NOT NULL,
    PRIMARY KEY (org_id, pipeline_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE rollup_watermarks ENABLE ROW LEVEL SECURITY;
ALTER TABLE rollup_watermarks FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON rollup_watermarks FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON rollup_watermarks FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE rollup_watermarks FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rollup_watermarks TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE rollup_watermarks TO tanpopo_cp_tenant_app;

-- New table finops_period_seals (target block, owner transfer guarded below).
-- [064/129] (G4 | SCEN-E | RLS=TENANT) finops_period_seals — Cryptographically signed JCS+Ed25519 gateway-metered billing period seals (DOM-06, FEAT-042, SPEC-RECON-03, LC-05)
CREATE TABLE finops_period_seals (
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
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64)
);
CREATE TRIGGER trg_finops_period_seals_immutable
BEFORE UPDATE OR DELETE ON finops_period_seals
FOR EACH ROW
EXECUTE FUNCTION tanpopo_prevent_immutable_mutation();

ALTER TABLE finops_period_seals ENABLE ROW LEVEL SECURITY;
ALTER TABLE finops_period_seals FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON finops_period_seals FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON finops_period_seals FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE finops_period_seals FROM PUBLIC;
GRANT SELECT, INSERT ON TABLE finops_period_seals TO tanpopo_cp_tenant_app;

-- New table invoice_reconciliation_imports (target block, owner transfer guarded below).
-- [065/129] (G4 | SCEN-E | RLS=TENANT) invoice_reconciliation_imports — Out-of-band external vendor invoice/CUR/FOCUS reconciliation imports (DOM-06, FEAT-043, SPEC-RECON-03, 05)
CREATE TABLE invoice_reconciliation_imports (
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
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE invoice_reconciliation_imports ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoice_reconciliation_imports FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON invoice_reconciliation_imports FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON invoice_reconciliation_imports FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE invoice_reconciliation_imports FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE invoice_reconciliation_imports TO tanpopo_cp_tenant_app;

-- New table invoice_variance_lines (target block, owner transfer guarded below).
-- [066/129] (G4 | SCEN-E | RLS=TENANT) invoice_variance_lines — Per-model/date signed Int128Pico variance lines enforcing canonical +0 (DOC-03 §2.2, SPEC-RECON-01, FEAT-043)
CREATE TABLE invoice_variance_lines (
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
    FOREIGN KEY (org_id, import_id) REFERENCES invoice_reconciliation_imports(org_id, id) ON DELETE CASCADE,
    CHECK (NOT (variance_is_negative IS TRUE AND variance_picos_mag = 0))
);

ALTER TABLE invoice_variance_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoice_variance_lines FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON invoice_variance_lines FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON invoice_variance_lines FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE invoice_variance_lines FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE invoice_variance_lines TO tanpopo_cp_tenant_app;

-- New table cost_anomalies (target block, owner transfer guarded below).
-- [067/129] (G4 | SCEN-E | RLS=TENANT) cost_anomalies — EWMA burn-rate spike & unmetered spend anomaly detections (DOM-06, FEAT-039)
CREATE TABLE cost_anomalies (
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
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
);

ALTER TABLE cost_anomalies ENABLE ROW LEVEL SECURITY;
ALTER TABLE cost_anomalies FORCE ROW LEVEL SECURITY;
CREATE POLICY migrator_maintenance ON cost_anomalies FOR ALL TO tanpopo_migrator USING ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on')) WITH CHECK ((pg_catalog.current_setting('app.migration_tx', true) OPERATOR(pg_catalog.=) 'on'));
CREATE POLICY tenant_isolation ON cost_anomalies FOR ALL TO tanpopo_dp_app, tanpopo_cp_tenant_app USING (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)) WITH CHECK (org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true));
REVOKE ALL ON TABLE cost_anomalies FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE cost_anomalies TO tanpopo_dp_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE cost_anomalies TO tanpopo_cp_tenant_app;

-- Minimal SELECT grants to 0-member NOLOGIN tanpopo_definer for audited functions.
GRANT SELECT ON TABLE budget_lease_allocations TO tanpopo_definer;
GRANT SELECT ON TABLE rollup_watermarks TO tanpopo_definer;

DO $tanpopo_owner$
BEGIN
BEGIN EXECUTE 'ALTER TABLE model_intelligence_packs OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for model_intelligence_packs';
END;
BEGIN EXECUTE 'ALTER TABLE rate_card_versions OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for rate_card_versions';
END;
BEGIN EXECUTE 'ALTER TABLE rate_card_tiers OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for rate_card_tiers';
END;
BEGIN EXECUTE 'ALTER TABLE catalog_price_quarantines OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for catalog_price_quarantines';
END;
BEGIN EXECUTE 'ALTER TABLE ptu_capacity_commitments OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for ptu_capacity_commitments';
END;
BEGIN EXECUTE 'ALTER TABLE budget_lease_allocations OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for budget_lease_allocations';
END;
BEGIN EXECUTE 'ALTER TABLE budget_escrows OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for budget_escrows';
END;
BEGIN EXECUTE 'ALTER TABLE rollup_watermarks OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for rollup_watermarks';
END;
BEGIN EXECUTE 'ALTER TABLE finops_period_seals OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for finops_period_seals';
END;
BEGIN EXECUTE 'ALTER TABLE invoice_reconciliation_imports OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for invoice_reconciliation_imports';
END;
BEGIN EXECUTE 'ALTER TABLE invoice_variance_lines OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for invoice_variance_lines';
END;
BEGIN EXECUTE 'ALTER TABLE cost_anomalies OWNER TO tanpopo_migrator';
EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'tanpopo: owner transfer deferred to superuser bootstrap for cost_anomalies';
END;
END $tanpopo_owner$;

-- Target query-plan indexes for Step tables (plain CREATE INDEX; PG16
-- rejects CONCURRENTLY on partitioned parents, cf. TP-IMP-0050 deviation).
CREATE INDEX IF NOT EXISTS idx_budget_escrows_active ON budget_escrows (org_id, billing_period_ref_ms, state) WHERE state = 'ESCROW_ACTIVE';
CREATE INDEX IF NOT EXISTS idx_budget_leases_active_expiry ON budget_lease_allocations (state, lease_expires_at_ms, org_id) WHERE state IN ('ACTIVE', 'LWM_DRAINING', 'EXPIRED_UNCERTAIN_QUARANTINED');
CREATE UNIQUE INDEX IF NOT EXISTS idx_member_enroll_sha256
    ON member_enrollment_tokens (token_sha256)
    WHERE token_sha256 IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_rate_card_tiers_version ON rate_card_tiers (rate_card_version_id, unit_kind, service_tier, min_context_tokens);
CREATE INDEX IF NOT EXISTS idx_rate_card_versions_lookup ON rate_card_versions (org_id, deployment_id, precedence_layer, effective_from_ms DESC);
CREATE INDEX IF NOT EXISTS idx_rollup_watermarks_dirty ON rollup_watermarks (dirty_since_ms, org_id) WHERE dirty_since_ms IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_settlements_period_seal ON usage_settlements (org_id, billing_period_ref_ms, settled_at_ms);

