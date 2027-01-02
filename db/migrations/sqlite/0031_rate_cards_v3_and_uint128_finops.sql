-- tanpopo:no-tx
-- =============================================================================
-- TP-IMP-0051 Step 4 (SQLite 0031) — rate_cards_v3_and_uint128_finops
-- Dual-Engine Storage Kernel Part 2 (DOC-09 section 4 Steps 4-8): table bodies
-- extracted from the live-verified TEEP-04 target contracts (frozen, read-only
-- source). Pre-existing tables are rebuilt to the exact target dictionary
-- (column order, CHECK sets) under PRAGMA foreign_keys=OFF +
-- legacy_alter_table=ON with foreign_key_check (hence -- tanpopo:no-tx; this
-- file owns its BEGIN IMMEDIATE block). *_picos backfills use
-- printf('%032d%06d', micros, rem) tuple parity (SPEC-RECON-01..03); new
-- columns without an explicit backfill take their target DEFAULT.
-- environments/vault_pending_shred_cleanups (Step 4) and approval_requests
-- (Step 6) are order-reconciliation rebuilds: column sets already matched
-- the target, but RC9 ADD COLUMN history left a different physical order.
-- =============================================================================
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;

-- DEVIATION: budget_ledgers tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
ALTER TABLE budget_ledgers RENAME TO _budget_ledgers_legacy_0031;
-- [055/129] (G4 | RC9) budget_ledgers — Hierarchical Uint128Pico budget ledgers conserving HardCap across 7 balance buckets (RC9 0012 + 0026 + ADR-CAND-08, 22)
CREATE TABLE budget_ledgers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 128),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'PRINCIPAL', 'VIRTUAL_KEY')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    period_kind                          TEXT NOT NULL CHECK (period_kind IN ('DAILY', 'WEEKLY', 'MONTHLY', 'QUARTERLY', 'TOTAL_LIFETIME')),
    period_start_ms                      INTEGER NOT NULL,
    period_end_ms                        INTEGER NOT NULL,
    billing_timezone                     TEXT NOT NULL DEFAULT 'UTC' CHECK (length(billing_timezone) <= 64),
    hard_limit_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(hard_limit_picos) = 'text' AND length(hard_limit_picos) = 38 AND hard_limit_picos NOT GLOB '*[^0-9]*'),
    hard_limit_micros                    INTEGER NOT NULL DEFAULT 0 CHECK (hard_limit_micros >= 0),
    hard_limit_pico_rem                  INTEGER NOT NULL DEFAULT 0 CHECK (hard_limit_pico_rem >= 0 AND hard_limit_pico_rem <= 999999),
    reserved_hold_picos                  TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(reserved_hold_picos) = 'text' AND length(reserved_hold_picos) = 38 AND reserved_hold_picos NOT GLOB '*[^0-9]*'),
    reserved_hold_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (reserved_hold_micros >= 0),
    reserved_hold_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (reserved_hold_pico_rem >= 0 AND reserved_hold_pico_rem <= 999999),
    settled_actual_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_actual_picos) = 'text' AND length(settled_actual_picos) = 38 AND settled_actual_picos NOT GLOB '*[^0-9]*'),
    settled_exact_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (settled_exact_micros >= 0),
    settled_actual_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (settled_actual_pico_rem >= 0 AND settled_actual_pico_rem <= 999999),
    settled_estimated_picos              TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_estimated_picos) = 'text' AND length(settled_estimated_picos) = 38 AND settled_estimated_picos NOT GLOB '*[^0-9]*'),
    settled_estimated_micros             INTEGER NOT NULL DEFAULT 0 CHECK (settled_estimated_micros >= 0),
    settled_estimated_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (settled_estimated_pico_rem >= 0 AND settled_estimated_pico_rem <= 999999),
    settled_unreconciled_picos           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_unreconciled_picos) = 'text' AND length(settled_unreconciled_picos) = 38 AND settled_unreconciled_picos NOT GLOB '*[^0-9]*'),
    settled_unreconciled_micros          INTEGER NOT NULL DEFAULT 0 CHECK (settled_unreconciled_micros >= 0),
    settled_unreconciled_pico_rem        INTEGER NOT NULL DEFAULT 0 CHECK (settled_unreconciled_pico_rem >= 0 AND settled_unreconciled_pico_rem <= 999999),
    durable_escrow_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(durable_escrow_picos) = 'text' AND length(durable_escrow_picos) = 38 AND durable_escrow_picos NOT GLOB '*[^0-9]*'),
    durable_escrow_micros                INTEGER NOT NULL DEFAULT 0 CHECK (durable_escrow_micros >= 0),
    durable_escrow_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (durable_escrow_pico_rem >= 0 AND durable_escrow_pico_rem <= 999999),
    quarantined_uncertain_picos          TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(quarantined_uncertain_picos) = 'text' AND length(quarantined_uncertain_picos) = 38 AND quarantined_uncertain_picos NOT GLOB '*[^0-9]*'),
    quarantined_uncertain_micros         INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_micros >= 0),
    quarantined_uncertain_pico_rem       INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_uncertain_pico_rem >= 0 AND quarantined_uncertain_pico_rem <= 999999),
    negative_carryover_picos             TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(negative_carryover_picos) = 'text' AND length(negative_carryover_picos) = 38 AND negative_carryover_picos NOT GLOB '*[^0-9]*'),
    negative_carryover_micros            INTEGER NOT NULL DEFAULT 0 CHECK (negative_carryover_micros >= 0),
    negative_carryover_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (negative_carryover_pico_rem >= 0 AND negative_carryover_pico_rem <= 999999),
    soft_alert_thresholds_pct_json       TEXT NOT NULL DEFAULT '[50, 80, 100]' CHECK (json_valid(soft_alert_thresholds_pct_json)),
    last_alerted_threshold_pct           INTEGER NOT NULL DEFAULT 0 CHECK (last_alerted_threshold_pct >= 0),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, scope_type, scope_id, period_kind, period_start_ms),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (period_end_ms > period_start_ms)
) STRICT;
INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_picos, hard_limit_micros, reserved_hold_picos, reserved_hold_micros, settled_actual_picos, settled_exact_micros, settled_estimated_picos, settled_estimated_micros, negative_carryover_picos, negative_carryover_micros, soft_alert_thresholds_pct_json, last_alerted_threshold_pct, version, created_at_ms, updated_at_ms)
SELECT id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, printf('%032d%06d', hard_limit_micros, 0), hard_limit_micros, printf('%032d%06d', reserved_hold_micros, 0), reserved_hold_micros, printf('%032d%06d', settled_exact_micros, 0), settled_exact_micros, printf('%032d%06d', settled_estimated_micros, 0), settled_estimated_micros, printf('%032d%06d', negative_carryover_micros, 0), negative_carryover_micros, soft_alert_thresholds_pct_json, last_alerted_threshold_pct, version, created_at_ms, updated_at_ms
FROM _budget_ledgers_legacy_0031;
DROP TABLE _budget_ledgers_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_ledgers_scope_active ON budget_ledgers (org_id, scope_type, scope_id, period_start_ms, period_end_ms);
CREATE TRIGGER trg_budget_ledgers_derive_picos_ins AFTER INSERT ON budget_ledgers BEGIN
    UPDATE budget_ledgers SET hard_limit_picos = printf('%032d%06d', hard_limit_micros, hard_limit_pico_rem), reserved_hold_picos = printf('%032d%06d', reserved_hold_micros, reserved_hold_pico_rem), settled_actual_picos = printf('%032d%06d', settled_exact_micros, settled_actual_pico_rem), settled_estimated_picos = printf('%032d%06d', settled_estimated_micros, settled_estimated_pico_rem), negative_carryover_picos = printf('%032d%06d', negative_carryover_micros, negative_carryover_pico_rem) WHERE rowid = NEW.rowid AND (hard_limit_picos <> (printf('%032d%06d', hard_limit_micros, hard_limit_pico_rem)) OR reserved_hold_picos <> (printf('%032d%06d', reserved_hold_micros, reserved_hold_pico_rem)) OR settled_actual_picos <> (printf('%032d%06d', settled_exact_micros, settled_actual_pico_rem)) OR settled_estimated_picos <> (printf('%032d%06d', settled_estimated_micros, settled_estimated_pico_rem)) OR negative_carryover_picos <> (printf('%032d%06d', negative_carryover_micros, negative_carryover_pico_rem)));
END;
CREATE TRIGGER trg_budget_ledgers_derive_picos_upd AFTER UPDATE OF hard_limit_micros, hard_limit_pico_rem, hard_limit_picos, negative_carryover_micros, negative_carryover_pico_rem, negative_carryover_picos, reserved_hold_micros, reserved_hold_pico_rem, reserved_hold_picos, settled_actual_pico_rem, settled_actual_picos, settled_estimated_micros, settled_estimated_pico_rem, settled_estimated_picos, settled_exact_micros ON budget_ledgers BEGIN
    UPDATE budget_ledgers SET hard_limit_picos = printf('%032d%06d', hard_limit_micros, hard_limit_pico_rem), reserved_hold_picos = printf('%032d%06d', reserved_hold_micros, reserved_hold_pico_rem), settled_actual_picos = printf('%032d%06d', settled_exact_micros, settled_actual_pico_rem), settled_estimated_picos = printf('%032d%06d', settled_estimated_micros, settled_estimated_pico_rem), negative_carryover_picos = printf('%032d%06d', negative_carryover_micros, negative_carryover_pico_rem) WHERE rowid = NEW.rowid AND (hard_limit_picos <> (printf('%032d%06d', hard_limit_micros, hard_limit_pico_rem)) OR reserved_hold_picos <> (printf('%032d%06d', reserved_hold_micros, reserved_hold_pico_rem)) OR settled_actual_picos <> (printf('%032d%06d', settled_exact_micros, settled_actual_pico_rem)) OR settled_estimated_picos <> (printf('%032d%06d', settled_estimated_micros, settled_estimated_pico_rem)) OR negative_carryover_picos <> (printf('%032d%06d', negative_carryover_micros, negative_carryover_pico_rem)));
END;

-- DEVIATION: budget_reservations tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
ALTER TABLE budget_reservations RENAME TO _budget_reservations_legacy_0031;
-- [056/129] (G4 | RC9) budget_reservations — Phase-1 rational-ceiling pre-holds stamped with billing_period_ref_ms (RC9 0012 + ADR-CAND-08, 22, FND-005)
CREATE TABLE budget_reservations (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    state                                TEXT NOT NULL CHECK (state IN ('RESERVATION_HELD', 'ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED', 'RESERVED_HOLD', 'RELEASED_UNUSED', 'STREAMING_ACCRUING', 'SETTLED_EXACT', 'SETTLED_UNMETERED_FLAGGED', 'EXPIRED_RECLAIMED')),
    hold_picos                           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(hold_picos) = 'text' AND length(hold_picos) = 38 AND hold_picos NOT GLOB '*[^0-9]*'),
    hold_micros                          INTEGER NOT NULL DEFAULT 0 CHECK (hold_micros >= 0),
    hold_pico_rem                        INTEGER NOT NULL DEFAULT 0 CHECK (hold_pico_rem >= 0 AND hold_pico_rem <= 999999),
    billing_period_ref_ms                INTEGER NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    holder_id                            TEXT CHECK (holder_id IS NULL OR (length(holder_id) <= 128)),
    fencing_epoch                        INTEGER NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1),
    dispatched_upstream                  INTEGER NOT NULL DEFAULT 0 CHECK (dispatched_upstream IN (0, 1)),
    lease_expires_at_ms                  INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, request_id)
) STRICT;
INSERT INTO budget_reservations (id, request_id, org_id, project_id, env_id, virtual_key_id, state, hold_picos, hold_micros, lease_expires_at_ms, created_at_ms, updated_at_ms)
SELECT id, request_id, org_id, project_id, env_id, virtual_key_id, state, printf('%032d%06d', hold_micros, 0), hold_micros, lease_expires_at_ms, created_at_ms, updated_at_ms
FROM _budget_reservations_legacy_0031;
DROP TABLE _budget_reservations_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_rsv_orphan_lease ON budget_reservations (lease_expires_at_ms, org_id) WHERE state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING');
CREATE TRIGGER trg_budget_reservations_derive_picos_ins AFTER INSERT ON budget_reservations BEGIN
    UPDATE budget_reservations SET hold_picos = printf('%032d%06d', hold_micros, hold_pico_rem) WHERE rowid = NEW.rowid AND (hold_picos <> (printf('%032d%06d', hold_micros, hold_pico_rem)));
END;
CREATE TRIGGER trg_budget_reservations_derive_picos_upd AFTER UPDATE OF hold_micros, hold_pico_rem, hold_picos ON budget_reservations BEGIN
    UPDATE budget_reservations SET hold_picos = printf('%032d%06d', hold_micros, hold_pico_rem) WHERE rowid = NEW.rowid AND (hold_picos <> (printf('%032d%06d', hold_micros, hold_pico_rem)));
END;

-- DEVIATION: budget_reservation_ledgers tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
ALTER TABLE budget_reservation_ledgers RENAME TO _budget_reservation_ledgers_legacy_0031;
-- [057/129] (G4 | RC9) budget_reservation_ledgers — Join mapping reservations across ancestor/descendant budget ledgers (RC9 0012 + 0026)
CREATE TABLE budget_reservation_ledgers (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    reservation_id                       TEXT NOT NULL CHECK (length(reservation_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    held_picos                           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(held_picos) = 'text' AND length(held_picos) = 38 AND held_picos NOT GLOB '*[^0-9]*'),
    held_micros                          INTEGER NOT NULL DEFAULT 0 CHECK (held_micros >= 0),
    held_pico_rem                        INTEGER NOT NULL DEFAULT 0 CHECK (held_pico_rem >= 0 AND held_pico_rem <= 999999),
    billing_period_ref_ms                INTEGER NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    PRIMARY KEY (org_id, reservation_id, ledger_id),
    FOREIGN KEY (org_id, reservation_id) REFERENCES budget_reservations(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO budget_reservation_ledgers (org_id, reservation_id, ledger_id, held_picos, held_micros)
SELECT org_id, reservation_id, ledger_id, printf('%032d%06d', held_micros, 0), held_micros
FROM _budget_reservation_ledgers_legacy_0031;
DROP TABLE _budget_reservation_ledgers_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_rsv_ledgers_ledger ON budget_reservation_ledgers (org_id, ledger_id);
CREATE TRIGGER trg_budget_reservation_ledgers_derive_picos_ins AFTER INSERT ON budget_reservation_ledgers BEGIN
    UPDATE budget_reservation_ledgers SET held_picos = printf('%032d%06d', held_micros, held_pico_rem) WHERE rowid = NEW.rowid AND (held_picos <> (printf('%032d%06d', held_micros, held_pico_rem)));
END;
CREATE TRIGGER trg_budget_reservation_ledgers_derive_picos_upd AFTER UPDATE OF held_micros, held_pico_rem, held_picos ON budget_reservation_ledgers BEGIN
    UPDATE budget_reservation_ledgers SET held_picos = printf('%032d%06d', held_micros, held_pico_rem) WHERE rowid = NEW.rowid AND (held_picos <> (printf('%032d%06d', held_micros, held_pico_rem)));
END;

-- DEVIATION: usage_settlements tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
ALTER TABLE usage_settlements RENAME TO _usage_settlements_legacy_0031;
-- [061/129] (G4 | RC9) usage_settlements — Append-only immutable financial settlement ledger (monthly partitioned on PG16; RC9 0012 + ADR-CAND-08, BRULE-018, 020)
CREATE TABLE usage_settlements (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    settled_at_ms                        INTEGER NOT NULL,
    billing_period_ref_ms                INTEGER NOT NULL DEFAULT 0 CHECK (billing_period_ref_ms >= 0),
    request_id                           TEXT NOT NULL CHECK (length(request_id) <= 40),
    reservation_id                       TEXT CHECK (reservation_id IS NULL OR (length(reservation_id) <= 40)),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    org_unit_id                          TEXT CHECK (org_unit_id IS NULL OR (length(org_unit_id) <= 40)),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    cost_center                          TEXT CHECK (cost_center IS NULL OR (length(cost_center) <= 64)),
    causal_root_id                       TEXT CHECK (causal_root_id IS NULL OR (length(causal_root_id) <= 64)),
    is_leaf_execution                    INTEGER NOT NULL DEFAULT 1 CHECK (is_leaf_execution IN (0, 1)),
    plane                                TEXT NOT NULL CHECK (plane IN ('PROVIDER', 'MCP', 'A2A')),
    deployment_id                        TEXT CHECK (deployment_id IS NULL OR (length(deployment_id) <= 40)),
    logical_model_slug                   TEXT CHECK (logical_model_slug IS NULL OR (length(logical_model_slug) <= 128)),
    rate_card_version_id                 TEXT CHECK (rate_card_version_id IS NULL OR (length(rate_card_version_id) <= 40)),
    capacity_tier                        TEXT NOT NULL DEFAULT 'PAYG' CHECK (capacity_tier IN ('PAYG', 'PROVISIONED', 'PAYG_SPILLOVER', 'BATCH')),
    billing_mode                         TEXT NOT NULL CHECK (billing_mode IN ('COMMERCIAL_API', 'SELF_HOSTED_INFRA')),
    usage_accuracy                       TEXT NOT NULL CHECK (usage_accuracy IN ('EXACT', 'ACTUAL', 'ESTIMATED', 'UNMETERED_FLAGGED', 'UNRECONCILED')),
    input_tokens                         INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens                        INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens                    INTEGER NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cache_write_tokens                   INTEGER NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    reasoning_tokens                     INTEGER NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
    platform_fee_bps                     INTEGER NOT NULL DEFAULT 0 CHECK (platform_fee_bps >= 0 AND platform_fee_bps <= 10000),
    media_usage_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(media_usage_json)),
    applied_pricing_snapshot_json        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(applied_pricing_snapshot_json)),
    total_cost_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(total_cost_picos) = 'text' AND length(total_cost_picos) = 38 AND total_cost_picos NOT GLOB '*[^0-9]*'),
    total_cost_micros                    INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_micros >= 0),
    total_cost_pico_rem                  INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_pico_rem >= 0 AND total_cost_pico_rem <= 999999),
    PRIMARY KEY (org_id, id, settled_at_ms),
    UNIQUE (org_id, request_id, settled_at_ms)
) STRICT;
INSERT INTO usage_settlements (id, settled_at_ms, request_id, reservation_id, org_id, project_id, env_id, virtual_key_id, plane, deployment_id, logical_model_slug, billing_mode, usage_accuracy, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, media_usage_json, applied_pricing_snapshot_json, total_cost_picos, total_cost_micros)
SELECT id, settled_at_ms, request_id, reservation_id, org_id, project_id, env_id, virtual_key_id, plane, deployment_id, logical_model_slug, billing_mode, usage_accuracy, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, media_usage_json, applied_pricing_snapshot_json, printf('%032d%06d', total_cost_micros, 0), total_cost_micros
FROM _usage_settlements_legacy_0031;
DROP TABLE _usage_settlements_legacy_0031;
CREATE TRIGGER trg_usage_settlements_no_update
BEFORE UPDATE ON usage_settlements
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'usage_settlements_immutable');
END;
CREATE TRIGGER trg_usage_settlements_no_delete
BEFORE DELETE ON usage_settlements
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'usage_settlements_immutable');
END;
CREATE TRIGGER trg_usage_settlements_immutable
BEFORE UPDATE ON usage_settlements
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'usage_settlements_immutable');
END;
CREATE TRIGGER trg_usage_settlements_immutable_del
BEFORE DELETE ON usage_settlements
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'usage_settlements_immutable');
END;
CREATE INDEX IF NOT EXISTS idx_settlements_chargeback ON usage_settlements (org_id, project_id, usage_accuracy, settled_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_reservation ON usage_settlements (org_id, reservation_id) WHERE reservation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_settlements_rollup ON usage_settlements (settled_at_ms, org_id, project_id, env_id, virtual_key_id);
CREATE INDEX IF NOT EXISTS idx_settlements_period_seal ON usage_settlements (org_id, billing_period_ref_ms, settled_at_ms);
-- NOTE: no derive-picos trigger here (immutability trigger would
-- abort the convergence UPDATE); see PG 0011 BEFORE derivation.

-- DEVIATION: usage_rollups_hourly tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
ALTER TABLE usage_rollups_hourly RENAME TO _usage_rollups_hourly_legacy_0031;
-- [062/129] (G4 | RC9) usage_rollups_hourly — Watermarked hourly FinOps rollups bounded by MaxDecimal38Picos with overflow-safe floor micros (RC9 0012 + SPEC-RECON-03)
CREATE TABLE usage_rollups_hourly (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT NOT NULL CHECK (length(virtual_key_id) <= 40),
    logical_model_slug                   TEXT NOT NULL CHECK (length(logical_model_slug) <= 128),
    bucket_start_ms                      INTEGER NOT NULL,
    request_count                        INTEGER NOT NULL DEFAULT 0 CHECK (request_count >= 0),
    exact_picos                          TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(exact_picos) = 'text' AND length(exact_picos) = 38 AND exact_picos NOT GLOB '*[^0-9]*'),
    exact_micro_usd                      INTEGER DEFAULT 0 CHECK (exact_micro_usd IS NULL OR (exact_micro_usd >= 0)),
    exact_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (exact_pico_rem >= 0 AND exact_pico_rem <= 999999),
    estimated_picos                      TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(estimated_picos) = 'text' AND length(estimated_picos) = 38 AND estimated_picos NOT GLOB '*[^0-9]*'),
    estimated_micro_usd                  INTEGER DEFAULT 0 CHECK (estimated_micro_usd IS NULL OR (estimated_micro_usd >= 0)),
    estimated_pico_rem                   INTEGER NOT NULL DEFAULT 0 CHECK (estimated_pico_rem >= 0 AND estimated_pico_rem <= 999999),
    unreconciled_picos                   TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(unreconciled_picos) = 'text' AND length(unreconciled_picos) = 38 AND unreconciled_picos NOT GLOB '*[^0-9]*'),
    unreconciled_micro_usd               INTEGER DEFAULT 0 CHECK (unreconciled_micro_usd IS NULL OR (unreconciled_micro_usd >= 0)),
    unreconciled_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (unreconciled_pico_rem >= 0 AND unreconciled_pico_rem <= 999999),
    total_cost_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(total_cost_picos) = 'text' AND length(total_cost_picos) = 38 AND total_cost_picos NOT GLOB '*[^0-9]*'),
    total_floor_micros                   INTEGER DEFAULT 0 CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0)),
    total_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999),
    micros_projection_overflowed         INTEGER NOT NULL DEFAULT 0 CHECK (micros_projection_overflowed IN (0, 1)),
    unmetered_request_count              INTEGER NOT NULL DEFAULT 0 CHECK (unmetered_request_count >= 0),
    input_tokens_sum                     INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens_sum >= 0),
    output_tokens_sum                    INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens_sum >= 0),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
INSERT INTO usage_rollups_hourly (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms, request_count, exact_picos, exact_micro_usd, estimated_picos, estimated_micro_usd, unmetered_request_count, input_tokens_sum, output_tokens_sum, updated_at_ms)
SELECT org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms, request_count, printf('%032d%06d', COALESCE(exact_micro_usd, 0), 0), exact_micro_usd, printf('%032d%06d', COALESCE(estimated_micro_usd, 0), 0), estimated_micro_usd, unmetered_request_count, input_tokens_sum, output_tokens_sum, updated_at_ms
FROM _usage_rollups_hourly_legacy_0031;
DROP TABLE _usage_rollups_hourly_legacy_0031;
CREATE TRIGGER trg_usage_rollups_hourly_derive_picos_ins AFTER INSERT ON usage_rollups_hourly BEGIN
    UPDATE usage_rollups_hourly SET exact_picos = printf('%032d%06d', COALESCE(exact_micro_usd, 0), exact_pico_rem), estimated_picos = printf('%032d%06d', COALESCE(estimated_micro_usd, 0), estimated_pico_rem) WHERE rowid = NEW.rowid AND (exact_picos <> (printf('%032d%06d', COALESCE(exact_micro_usd, 0), exact_pico_rem)) OR estimated_picos <> (printf('%032d%06d', COALESCE(estimated_micro_usd, 0), estimated_pico_rem)));
END;
CREATE TRIGGER trg_usage_rollups_hourly_derive_picos_upd AFTER UPDATE OF estimated_micro_usd, estimated_pico_rem, estimated_picos, exact_micro_usd, exact_pico_rem, exact_picos ON usage_rollups_hourly BEGIN
    UPDATE usage_rollups_hourly SET exact_picos = printf('%032d%06d', COALESCE(exact_micro_usd, 0), exact_pico_rem), estimated_picos = printf('%032d%06d', COALESCE(estimated_micro_usd, 0), estimated_pico_rem) WHERE rowid = NEW.rowid AND (exact_picos <> (printf('%032d%06d', COALESCE(exact_micro_usd, 0), exact_pico_rem)) OR estimated_picos <> (printf('%032d%06d', COALESCE(estimated_micro_usd, 0), estimated_pico_rem)));
END;

-- DEVIATION: valkey_hold_checkpoints tuple-parity CHECKs enforced by derivation triggers
-- (SQLite CHECKs evaluate before AFTER triggers; see file header).
ALTER TABLE valkey_hold_checkpoints RENAME TO _valkey_hold_checkpoints_legacy_0031;
-- [060/129] (G4 | RC9) valkey_hold_checkpoints — Periodic SQL checkpoints of Valkey LWM hold pools bound to valkey_run_id (RC9 0012 + 0026 + ADR-CAND-22)
CREATE TABLE valkey_hold_checkpoints (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    node_id                              TEXT NOT NULL CHECK (length(node_id) <= 64),
    valkey_run_id                        TEXT NOT NULL DEFAULT '' CHECK (length(valkey_run_id) <= 64),
    fencing_epoch                        INTEGER NOT NULL DEFAULT 1 CHECK (fencing_epoch >= 1),
    active_hold_picos                    TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(active_hold_picos) = 'text' AND length(active_hold_picos) = 38 AND active_hold_picos NOT GLOB '*[^0-9]*'),
    active_hold_micro_usd                INTEGER NOT NULL DEFAULT 0 CHECK (active_hold_micro_usd >= 0),
    active_hold_pico_rem                 INTEGER NOT NULL DEFAULT 0 CHECK (active_hold_pico_rem >= 0 AND active_hold_pico_rem <= 999999),
    active_inflight_streams              INTEGER NOT NULL DEFAULT 0 CHECK (active_inflight_streams >= 0),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, ledger_id, node_id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO valkey_hold_checkpoints (org_id, ledger_id, node_id, active_hold_picos, active_hold_micro_usd, active_inflight_streams, updated_at_ms)
SELECT org_id, ledger_id, node_id, printf('%032d%06d', active_hold_micro_usd, 0), active_hold_micro_usd, active_inflight_streams, updated_at_ms
FROM _valkey_hold_checkpoints_legacy_0031;
DROP TABLE _valkey_hold_checkpoints_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_hold_checkpoints_updated ON valkey_hold_checkpoints (org_id, ledger_id, updated_at_ms DESC);
CREATE TRIGGER trg_valkey_hold_checkpoints_derive_picos_ins AFTER INSERT ON valkey_hold_checkpoints BEGIN
    UPDATE valkey_hold_checkpoints SET active_hold_picos = printf('%032d%06d', active_hold_micro_usd, active_hold_pico_rem) WHERE rowid = NEW.rowid AND (active_hold_picos <> (printf('%032d%06d', active_hold_micro_usd, active_hold_pico_rem)));
END;
CREATE TRIGGER trg_valkey_hold_checkpoints_derive_picos_upd AFTER UPDATE OF active_hold_micro_usd, active_hold_pico_rem, active_hold_picos ON valkey_hold_checkpoints BEGIN
    UPDATE valkey_hold_checkpoints SET active_hold_picos = printf('%032d%06d', active_hold_micro_usd, active_hold_pico_rem) WHERE rowid = NEW.rowid AND (active_hold_picos <> (printf('%032d%06d', active_hold_micro_usd, active_hold_pico_rem)));
END;

ALTER TABLE provider_connections RENAME TO _provider_connections_legacy_0031;
-- [039/129] (G3 | RC9) provider_connections — Tenant provider connections with residency, BAA, ZDR & LC-01 drain lifecycle (RC9 0007 + FEAT-013, 014, 069)
CREATE TABLE provider_connections (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    owner_project_id                     TEXT CHECK (owner_project_id IS NULL OR (length(owner_project_id) <= 40)),
    adapter_id                           TEXT NOT NULL CHECK (length(adapter_id) <= 40),
    credential_id                        TEXT CHECK (credential_id IS NULL OR (length(credential_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    endpoint_base_url                    TEXT NOT NULL,
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    data_region                          TEXT NOT NULL CHECK (length(data_region) <= 32),
    baa_covered                          INTEGER NOT NULL DEFAULT 0 CHECK (baa_covered IN (0, 1)),
    upstream_zdr_verified                INTEGER NOT NULL DEFAULT 0 CHECK (upstream_zdr_verified IN (0, 1)),
    billing_mode                         TEXT NOT NULL CHECK (billing_mode IN ('COMMERCIAL_API', 'SELF_HOSTED_INFRA')),
    auth_mode                            TEXT NOT NULL DEFAULT 'API_KEY' CHECK (auth_mode IN ('NONE', 'API_KEY', 'OAUTH2', 'AWS_SIGV4', 'WORKLOAD_IDENTITY', 'MTLS', 'CUSTOM_SIGN')),
    state                                TEXT NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'UNVERIFIED', 'VALIDATING', 'ACTIVE', 'DEGRADED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'SUSPENDED_BY_ADMIN', 'REVOKED', 'ARCHIVED')),
    sub_state                            TEXT CHECK (sub_state IS NULL OR (length(sub_state) <= 32)),
    drain_timeout_ms                     INTEGER NOT NULL DEFAULT 90000 CHECK (drain_timeout_ms >= 0 AND drain_timeout_ms <= 300000),
    shared_project_ids_json              TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(shared_project_ids_json)),
    config_json                          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (adapter_id) REFERENCES provider_adapters(id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, owner_project_id) REFERENCES projects(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;
INSERT INTO provider_connections (id, org_id, owner_project_id, adapter_id, credential_id, name, endpoint_base_url, allow_private_ip, allowed_cidrs_json, data_region, billing_mode, auth_mode, state, shared_project_ids_json, config_json, version, created_at_ms, updated_at_ms)
SELECT id, org_id, owner_project_id, adapter_id, credential_id, name, endpoint_base_url, allow_private_ip, allowed_cidrs_json, data_region, billing_mode, auth_mode, state, shared_project_ids_json, config_json, version, created_at_ms, updated_at_ms
FROM _provider_connections_legacy_0031;
DROP TABLE _provider_connections_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_provider_connections_org_adapter ON provider_connections (org_id, adapter_id);
CREATE INDEX IF NOT EXISTS idx_provider_connections_org_state ON provider_connections (org_id, state);
CREATE INDEX IF NOT EXISTS idx_provider_connections_adapter_active ON provider_connections (adapter_id) WHERE state <> 'DELETED';
CREATE INDEX idx_provider_connections_adapter
    ON provider_connections (adapter_id);

ALTER TABLE logical_models RENAME TO _logical_models_legacy_0031;
-- [042/129] (G3 | RC9) logical_models — Logical model catalog with sunset radar & SPDX license gate metadata (RC9 0007 + 0025 + FEAT-021..023, LC-02)
CREATE TABLE logical_models (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    canonical_slug                       TEXT NOT NULL CHECK (length(canonical_slug) <= 128),
    display_name                         TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    modality_kind                        TEXT NOT NULL CHECK (modality_kind IN ('CHAT', 'EMBEDDING', 'RERANK', 'MULTIMODAL', 'AUDIO', 'IMAGE', 'VIDEO', 'OCR', 'MODERATION', 'FIM')),
    context_window                       INTEGER NOT NULL CHECK (context_window >= 1),
    max_output_tokens                    INTEGER NOT NULL CHECK (max_output_tokens >= 0),
    base_capabilities_json               TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(base_capabilities_json)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    spdx_license_id                      TEXT CHECK (spdx_license_id IS NULL OR (length(spdx_license_id) <= 64)),
    license_class                        TEXT NOT NULL DEFAULT 'PROPRIETARY_COMMERCIAL' CHECK (license_class IN ('PROPRIETARY_COMMERCIAL', 'OPEN_PERMISSIVE', 'OPEN_RESTRICTED_JURISDICTION', 'NON_COMMERCIAL_RESEARCH')),
    restricted_jurisdictions_json        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(restricted_jurisdictions_json)),
    output_distillation_prohibited       INTEGER NOT NULL DEFAULT 0 CHECK (output_distillation_prohibited IN (0, 1)),
    sunset_at_ms                         INTEGER,
    replacement_model_slug               TEXT CHECK (replacement_model_slug IS NULL OR (length(replacement_model_slug) <= 128)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
INSERT INTO logical_models (id, org_id, canonical_slug, display_name, modality_kind, context_window, max_output_tokens, base_capabilities_json, version, created_at_ms, updated_at_ms)
SELECT id, org_id, canonical_slug, display_name, modality_kind, context_window, max_output_tokens, base_capabilities_json, version, created_at_ms, updated_at_ms
FROM _logical_models_legacy_0031;
DROP TABLE _logical_models_legacy_0031;
CREATE UNIQUE INDEX IF NOT EXISTS idx_logical_models_global_slug ON logical_models (canonical_slug) WHERE org_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_logical_models_org_slug ON logical_models (org_id, canonical_slug) WHERE org_id IS NOT NULL;

ALTER TABLE model_deployments RENAME TO _model_deployments_legacy_0031;
-- [043/129] (G3 | RC9) model_deployments — Concrete upstream model deployments with SM-04 breaker & LC-02 lifecycle (RC9 0007 + FEAT-019..021)
CREATE TABLE model_deployments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    logical_model_id                     TEXT NOT NULL CHECK (length(logical_model_id) <= 40),
    upstream_model_name                  TEXT NOT NULL CHECK (length(upstream_model_name) <= 160),
    native_dialect                       TEXT CHECK (native_dialect IS NULL OR (length(native_dialect) <= 32)),
    capability_overrides_json            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(capability_overrides_json)),
    assurance_level                      TEXT NOT NULL DEFAULT 'DECLARED' CHECK (assurance_level IN ('DECLARED', 'TESTED', 'VERIFIED')),
    availability_scope                   TEXT NOT NULL DEFAULT 'ACCOUNT_ENTITLED' CHECK (availability_scope IN ('ACCOUNT_ENTITLED', 'REFERENCE_CATALOG', 'CUSTOM_DEPLOYMENT')),
    pricing_nano_usd_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(pricing_nano_usd_json)),
    active_rate_card_version_id          TEXT CHECK (active_rate_card_version_id IS NULL OR (length(active_rate_card_version_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'PROVISIONED' CHECK (state IN ('PROVISIONED', 'ACTIVE_HEALTHY', 'THROTTLED_COOLDOWN', 'CIRCUIT_OPEN_UNHEALTHY', 'HALF_OPEN_PROBING', 'DRAINING_MAINTENANCE', 'DISABLED', 'DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'RETIRED', 'DELETED')),
    lifecycle_state                      TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (lifecycle_state IN ('DISCOVERED', 'ACTIVE', 'DEPRECATED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    cooldown_until_ms                    INTEGER,
    connect_timeout_ms                   INTEGER NOT NULL DEFAULT 5000 CHECK (connect_timeout_ms >= 1),
    first_byte_timeout_ms                INTEGER NOT NULL DEFAULT 30000 CHECK (first_byte_timeout_ms >= 1),
    idle_chunk_timeout_ms                INTEGER NOT NULL DEFAULT 15000 CHECK (idle_chunk_timeout_ms >= 1),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (logical_model_id) REFERENCES logical_models(id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, connection_id) REFERENCES provider_connections(org_id, id) ON DELETE RESTRICT
) STRICT;
INSERT INTO model_deployments (id, org_id, connection_id, logical_model_id, upstream_model_name, native_dialect, capability_overrides_json, assurance_level, pricing_nano_usd_json, state, cooldown_until_ms, connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms, version, created_at_ms, updated_at_ms)
SELECT id, org_id, connection_id, logical_model_id, upstream_model_name, native_dialect, capability_overrides_json, assurance_level, pricing_nano_usd_json, state, cooldown_until_ms, connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms, version, created_at_ms, updated_at_ms
FROM _model_deployments_legacy_0031;
DROP TABLE _model_deployments_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_model_deployments_org_conn ON model_deployments (org_id, connection_id);
CREATE INDEX IF NOT EXISTS idx_model_deployments_org_model ON model_deployments (org_id, logical_model_id);
CREATE INDEX IF NOT EXISTS idx_model_deployments_model_active ON model_deployments (logical_model_id) WHERE state <> 'DELETED';

ALTER TABLE policies RENAME TO _policies_legacy_0031;
-- [048/129] (G3 | RC9) policies — Monotonic 6-scope ABAC, residency, rate-limit & guardrail policies (RC9 0010 + ADR-CAND-09, FEAT-063)
CREATE TABLE policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ENTERPRISE', 'ORG', 'ORG_UNIT', 'PROJECT', 'ENV', 'VIRTUAL_KEY')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    policy_type                          TEXT NOT NULL CHECK (policy_type IN ('MODEL_ALLOWLIST', 'DATA_RESIDENCY', 'RATE_LIMIT', 'GUARDRAIL', 'MCP_GOVERNANCE', 'RESPONSE_CACHE', 'ABAC_EXPRESSION', 'LICENSE_COMPLIANCE')),
    failure_mode                         TEXT NOT NULL DEFAULT 'FAIL_CLOSED' CHECK (failure_mode IN ('FAIL_CLOSED', 'FAIL_OPEN')),
    rules_json                           TEXT NOT NULL CHECK (json_valid(rules_json)),
    expression_ast_jcs                   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(expression_ast_jcs)),
    priority_rank                        INTEGER NOT NULL DEFAULT 100 CHECK (priority_rank >= 0),
    compliance_profile                   TEXT NOT NULL DEFAULT 'STANDARD' CHECK (length(compliance_profile) <= 32),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
INSERT INTO policies (id, org_id, scope_type, scope_id, policy_type, failure_mode, rules_json, enabled, version, created_at_ms, updated_at_ms)
SELECT id, org_id, scope_type, scope_id, policy_type, failure_mode, rules_json, enabled, version, created_at_ms, updated_at_ms
FROM _policies_legacy_0031;
DROP TABLE _policies_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_policies_scope ON policies (org_id, scope_type, scope_id, policy_type, enabled);

ALTER TABLE route_policies RENAME TO _route_policies_legacy_0031;
-- [049/129] (G3 | RC9) route_policies — Intelligent routing policies with conditional AST, hedging & prompt-cache rules (RC9 0011 + 0015 + FEAT-024..035, LC-03)
CREATE TABLE route_policies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    route_slug                           TEXT NOT NULL CHECK (length(route_slug) <= 128),
    strategy                             TEXT NOT NULL DEFAULT 'PRIORITY_FAILOVER' CHECK (strategy IN ('PRIORITY_FAILOVER', 'WEIGHTED_ROUND_ROBIN', 'WEIGHTED', 'LOWEST_COST', 'LOWEST_LATENCY_EWMA', 'PREFIX_AFFINITY_CONSISTENT_HASH', 'HYBRID_GPU_BURST', 'WASM_CUSTOM_SCORER')),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('DRAFT', 'SIMULATED', 'CANARY_ACTIVE', 'ACTIVE', 'DISABLED', 'SUPERSEDED', 'DELETED')),
    max_failover_hops                    INTEGER NOT NULL DEFAULT 3 CHECK (max_failover_hops >= 0 AND max_failover_hops <= 5),
    request_timeout_ms                   INTEGER NOT NULL DEFAULT 60000 CHECK (request_timeout_ms >= 500 AND request_timeout_ms <= 300000),
    required_region                      TEXT CHECK (required_region IS NULL OR (length(required_region) <= 32)),
    conditional_rules_ast_jcs            TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(conditional_rules_ast_jcs)),
    hedging_config_json                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(hedging_config_json)),
    context_overflow_policy              TEXT NOT NULL DEFAULT 'FAIL_CLOSED_400' CHECK (context_overflow_policy IN ('FAIL_CLOSED_400', 'EXPLICIT_SLIDING_COMPACT', 'FALLBACK_LONG_CONTEXT_MODEL')),
    upstream_prompt_cache_policy         TEXT NOT NULL DEFAULT 'OFF' CHECK (upstream_prompt_cache_policy IN ('OFF', 'AUTO_5M_DEFAULT', 'EXTENDED_1H_OPT_IN')),
    semantic_cache_policy_json           TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(semantic_cache_policy_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, env_id, route_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO route_policies (id, org_id, project_id, env_id, route_slug, strategy, max_failover_hops, request_timeout_ms, required_region, version, created_at_ms, updated_at_ms)
SELECT id, org_id, project_id, env_id, route_slug, strategy, max_failover_hops, request_timeout_ms, required_region, version, created_at_ms, updated_at_ms
FROM _route_policies_legacy_0031;
DROP TABLE _route_policies_legacy_0031;
CREATE INDEX idx_route_policies_lookup
    ON route_policies (org_id, env_id, route_slug);

ALTER TABLE route_targets RENAME TO _route_targets_legacy_0031;
-- [050/129] (G3 | RC9) route_targets — Ordered deployment targets & canary weights per route (RC9 0011 + FEAT-024)
CREATE TABLE route_targets (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    route_id                             TEXT NOT NULL CHECK (length(route_id) <= 40),
    deployment_id                        TEXT NOT NULL CHECK (length(deployment_id) <= 40),
    priority_order                       INTEGER NOT NULL,
    weight                               INTEGER NOT NULL DEFAULT 100 CHECK (weight >= 0),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    is_spillover_fallback                INTEGER NOT NULL DEFAULT 0 CHECK (is_spillover_fallback IN (0, 1)),
    PRIMARY KEY (org_id, route_id, deployment_id),
    FOREIGN KEY (org_id, route_id) REFERENCES route_policies(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, deployment_id) REFERENCES model_deployments(org_id, id) ON DELETE RESTRICT
) STRICT;
INSERT INTO route_targets (org_id, route_id, deployment_id, priority_order, weight)
SELECT org_id, route_id, deployment_id, priority_order, weight
FROM _route_targets_legacy_0031;
DROP TABLE _route_targets_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_route_targets_order ON route_targets (org_id, route_id, priority_order, deployment_id);

ALTER TABLE response_cache_entries RENAME TO _response_cache_entries_legacy_0031;
-- [052/129] (G3 | RC9) response_cache_entries — Project-DEK AEAD-encrypted exact response cache entries (RC9 0021 + FEAT-044)
CREATE TABLE response_cache_entries (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    cache_key_sha256                     TEXT NOT NULL CHECK (typeof(cache_key_sha256) = 'text' AND length(cache_key_sha256) = 64),
    model_deployment_id                  TEXT NOT NULL CHECK (length(model_deployment_id) <= 40),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    ciphertext                           BLOB NOT NULL,
    policy_version                       INTEGER NOT NULL DEFAULT 1 CHECK (policy_version >= 1),
    residency_zone                       TEXT NOT NULL DEFAULT 'GLOBAL' CHECK (length(residency_zone) <= 32),
    created_at_ms                        INTEGER NOT NULL,
    expires_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, cache_key_sha256),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO response_cache_entries (org_id, project_id, env_id, cache_key_sha256, model_deployment_id, aead_alg, nonce, ciphertext, created_at_ms, expires_at_ms)
SELECT org_id, project_id, env_id, cache_key_sha256, model_deployment_id, aead_alg, nonce, ciphertext, created_at_ms, expires_at_ms
FROM _response_cache_entries_legacy_0031;
DROP TABLE _response_cache_entries_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_response_cache_entries_expires ON response_cache_entries (org_id, project_id, expires_at_ms);

ALTER TABLE member_enrollment_tokens RENAME TO _member_enrollment_tokens_legacy_0031;
-- [008/129] (G1 | RC9) member_enrollment_tokens — Single-use time-bounded member enrollment tokens (RC9 0023 / PG 0003)
CREATE TABLE member_enrollment_tokens (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    principal_id                         TEXT NOT NULL CHECK (length(principal_id) <= 40),
    token_hash                           TEXT NOT NULL CHECK (length(token_hash) <= 64),
    token_sha256                         BLOB CHECK (token_sha256 IS NULL OR length(token_sha256) <= 32),
    issued_by                            TEXT NOT NULL CHECK (length(issued_by) <= 40),
    expires_at_ms                        INTEGER NOT NULL,
    used_at_ms                           INTEGER,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (token_hash),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (principal_id) REFERENCES principals(id) ON DELETE CASCADE
) STRICT;
INSERT INTO member_enrollment_tokens (id, org_id, principal_id, token_hash, issued_by, expires_at_ms, used_at_ms, created_at_ms)
SELECT id, org_id, principal_id, token_hash, issued_by, expires_at_ms, used_at_ms, created_at_ms
FROM _member_enrollment_tokens_legacy_0031;
DROP TABLE _member_enrollment_tokens_legacy_0031;
CREATE UNIQUE INDEX IF NOT EXISTS idx_member_enroll_sha256 ON member_enrollment_tokens (token_sha256) WHERE token_sha256 IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_member_enrollment_principal ON member_enrollment_tokens (org_id, principal_id, created_at_ms DESC);

-- DEVIATION (deferred to TP-IMP-0052): kek_key_id -> vault_kek_registry
-- FK and trg_org_dek_kek_active not created here (TP-IMP-0050 deferral;
-- established seeding flows insert org DEKs before registry rows).
ALTER TABLE org_encryption_keys RENAME TO _org_encryption_keys_legacy_0031;
-- [019/129] (G2 | RC9) org_encryption_keys — Organization DEK wrapped under active Master KEK (RC9 0002 + 0004 + FEAT-059, LC-09)
CREATE TABLE org_encryption_keys (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    kek_key_id                           TEXT NOT NULL CHECK (length(kek_key_id) <= 128),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    wrapped_org_dek                      BLOB NOT NULL CHECK (length(wrapped_org_dek) <= 512),
    dek_version                          INTEGER NOT NULL DEFAULT 1 CHECK (dek_version >= 1),
    key_generation                       INTEGER NOT NULL DEFAULT 1 CHECK (key_generation >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    byok_kms_uri                         TEXT,
    created_at_ms                        INTEGER NOT NULL,
    rotated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
INSERT INTO org_encryption_keys (org_id, kek_key_id, aead_alg, nonce, wrapped_org_dek, dek_version, key_generation, created_at_ms, rotated_at_ms)
SELECT org_id, kek_key_id, aead_alg, nonce, wrapped_org_dek, dek_version, key_generation, created_at_ms, rotated_at_ms
FROM _org_encryption_keys_legacy_0031;
DROP TABLE _org_encryption_keys_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_org_encryption_keys_kek_id ON org_encryption_keys (kek_key_id);

ALTER TABLE project_encryption_keys RENAME TO _project_encryption_keys_legacy_0031;
-- [020/129] (G2 | RC9) project_encryption_keys — Project DEK wrapped under Org DEK (RC9 0002 + 0004 + FEAT-059, LC-09)
CREATE TABLE project_encryption_keys (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    org_dek_version                      INTEGER NOT NULL DEFAULT 1 CHECK (org_dek_version >= 1),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    wrapped_project_dek                  BLOB NOT NULL CHECK (length(wrapped_project_dek) <= 512),
    dek_version                          INTEGER NOT NULL DEFAULT 1 CHECK (dek_version >= 1),
    key_generation                       INTEGER NOT NULL DEFAULT 1 CHECK (key_generation >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    created_at_ms                        INTEGER NOT NULL,
    rotated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id),
    FOREIGN KEY (org_id) REFERENCES org_encryption_keys(org_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO project_encryption_keys (org_id, project_id, org_dek_version, aead_alg, nonce, wrapped_project_dek, dek_version, key_generation, created_at_ms, rotated_at_ms)
SELECT org_id, project_id, org_dek_version, aead_alg, nonce, wrapped_project_dek, dek_version, key_generation, created_at_ms, rotated_at_ms
FROM _project_encryption_keys_legacy_0031;
DROP TABLE _project_encryption_keys_legacy_0031;

ALTER TABLE secret_credentials RENAME TO _secret_credentials_legacy_0031;
-- [021/129] (G2 | RC9) secret_credentials — AEAD-sealed provider, webhook, OAuth, mTLS & OCI credentials (RC9 0002 + FEAT-015)
CREATE TABLE secret_credentials (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    owner_project_id                     TEXT CHECK (owner_project_id IS NULL OR (length(owner_project_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    secret_kind                          TEXT NOT NULL CHECK (secret_kind IN ('API_KEY', 'OAUTH2_TOKEN_SET', 'OAUTH_CLIENT', 'HMAC_SECRET', 'AWS_SIGV4_KEY', 'AWS_CREDENTIALS', 'MTLS_CLIENT_CERT', 'MTLS_KEYPAIR', 'WEBHOOK_HMAC_SECRET', 'WEBHOOK_HMAC', 'OCI_REGISTRY_AUTH', 'GIT_SOURCE_AUTH', 'TELEGRAM_BOT_TOKEN', 'SPOKE_ED25519_KEY')),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM' CHECK (aead_alg IN ('AES-256-GCM', 'AES-256-GCM-RANDNONCE')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    ciphertext                           BLOB NOT NULL,
    bound_audience                       TEXT,
    key_fingerprint                      TEXT NOT NULL CHECK (length(key_fingerprint) <= 64),
    secret_version                       INTEGER NOT NULL DEFAULT 1 CHECK (secret_version >= 1),
    envelope_version                     INTEGER NOT NULL DEFAULT 2 CHECK (envelope_version >= 1 AND envelope_version <= 2),
    rotation_schedule_cron               TEXT CHECK (rotation_schedule_cron IS NULL OR (length(rotation_schedule_cron) <= 64)),
    next_rotation_at_ms                  INTEGER,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, owner_project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;
INSERT INTO secret_credentials (id, org_id, owner_project_id, name, secret_kind, aead_alg, nonce, ciphertext, bound_audience, key_fingerprint, version, created_at_ms, updated_at_ms)
SELECT id, org_id, owner_project_id, name, secret_kind, aead_alg, nonce, ciphertext, bound_audience, key_fingerprint, version, created_at_ms, updated_at_ms
FROM _secret_credentials_legacy_0031;
DROP TABLE _secret_credentials_legacy_0031;

ALTER TABLE virtual_keys RENAME TO _virtual_keys_legacy_0031;
-- [009/129] (G1 | RC9) virtual_keys — Data-plane Virtual Keys vk_tp_* with CIDR, plane & attribution controls (RC9 0005 + 0020 + FEAT-067, LC-04)
CREATE TABLE virtual_keys (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    owner_principal_id                   TEXT CHECK (owner_principal_id IS NULL OR (length(owner_principal_id) <= 40)),
    active_key_recipient_principal_id    TEXT CHECK (active_key_recipient_principal_id IS NULL OR (length(active_key_recipient_principal_id) <= 40)),
    previous_key_recipient_principal_id  TEXT CHECK (previous_key_recipient_principal_id IS NULL OR (length(previous_key_recipient_principal_id) <= 40)),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    key_prefix                           TEXT NOT NULL CHECK ((length(key_prefix) <= 24) AND (key_prefix LIKE 'vk_tp_%')),
    last_four                            TEXT NOT NULL CHECK (typeof(last_four) = 'text' AND length(last_four) = 4),
    active_key_hash                      BLOB NOT NULL CHECK (length(active_key_hash) <= 32),
    previous_key_hash                    BLOB CHECK (previous_key_hash IS NULL OR length(previous_key_hash) <= 32),
    grace_expires_at_ms                  INTEGER,
    state                                TEXT NOT NULL DEFAULT 'ISSUED_ACTIVE' CHECK (state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID', 'QUOTA_PAUSED', 'SUSPENDED', 'REVOKED', 'EXPIRED', 'PURGED_METADATA_RETAINED')),
    allowed_planes                       TEXT NOT NULL DEFAULT 'PROVIDER' CHECK (length(allowed_planes) <= 64),
    allowed_models_json                  TEXT NOT NULL DEFAULT '["*"]' CHECK (json_valid(allowed_models_json)),
    allowed_routes_json                  TEXT NOT NULL DEFAULT '["*"]' CHECK (json_valid(allowed_routes_json)),
    allowed_mcp_tools_json               TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_mcp_tools_json)),
    cidr_allowlist_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(cidr_allowlist_json)),
    cost_center                          TEXT CHECK (cost_center IS NULL OR (length(cost_center) <= 64)),
    attribution_tags_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(attribution_tags_json)),
    subject_pseudonym                    TEXT CHECK (subject_pseudonym IS NULL OR (length(subject_pseudonym) <= 40)),
    rpm_limit                            INTEGER CHECK (rpm_limit IS NULL OR (rpm_limit >= 1)),
    tpm_limit                            INTEGER CHECK (tpm_limit IS NULL OR (tpm_limit >= 1)),
    max_concurrent_streams               INTEGER NOT NULL DEFAULT 50 CHECK (max_concurrent_streams >= 1),
    is_ephemeral_playground              INTEGER NOT NULL DEFAULT 0 CHECK (is_ephemeral_playground IN (0, 1)),
    expires_at_ms                        INTEGER,
    revoked_at_ms                        INTEGER,
    revocation_mode                      TEXT CHECK (revocation_mode IS NULL OR revocation_mode IN ('STANDARD', 'EMERGENCY_SECURITY')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (active_key_hash),
    UNIQUE (previous_key_hash),
    FOREIGN KEY (owner_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO virtual_keys (id, org_id, project_id, env_id, owner_principal_id, active_key_recipient_principal_id, previous_key_recipient_principal_id, name, key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json, rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms)
SELECT id, org_id, project_id, env_id, owner_principal_id, active_key_recipient_principal_id, previous_key_recipient_principal_id, name, key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json, rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
FROM _virtual_keys_legacy_0031;
DROP TABLE _virtual_keys_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_vkeys_env_active ON virtual_keys (org_id, project_id, env_id) WHERE state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID');
CREATE INDEX IF NOT EXISTS idx_vkeys_expiry_reaper ON virtual_keys (expires_at_ms, org_id) WHERE expires_at_ms IS NOT NULL AND state NOT IN ('EXPIRED', 'REVOKED', 'PURGED_METADATA_RETAINED');
CREATE INDEX IF NOT EXISTS idx_vkeys_grace_expiry_reaper ON virtual_keys (grace_expires_at_ms, org_id) WHERE previous_key_hash IS NOT NULL AND grace_expires_at_ms IS NOT NULL;

ALTER TABLE environments RENAME TO _environments_legacy_0031;
-- [005/129] (G1 | RC9) environments — Environment slice (dev/staging/prod) within a Project (RC9 0001 + 0025)
CREATE TABLE environments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 32),
    display_name                         TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    require_tested_caps                  INTEGER NOT NULL DEFAULT 0 CHECK (require_tested_caps IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO environments (id, org_id, project_id, slug, display_name, require_tested_caps, version, created_at_ms, updated_at_ms)
SELECT id, org_id, project_id, slug, display_name, require_tested_caps, version, created_at_ms, updated_at_ms
FROM _environments_legacy_0031;
DROP TABLE _environments_legacy_0031;

ALTER TABLE vault_pending_shred_cleanups RENAME TO _vault_pending_shred_cleanups_legacy_0031;
-- [024/129] (G2 | RC9) vault_pending_shred_cleanups — Crash-recovery outbox for asynchronous post-DEK-shred ciphertext cleanup (RC9 0003 + 0004)
CREATE TABLE vault_pending_shred_cleanups (
    scope_key                            TEXT NOT NULL CHECK (length(scope_key) <= 160),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    shred_epoch                          INTEGER NOT NULL CHECK (shred_epoch >= 1),
    target_generation                    INTEGER NOT NULL DEFAULT 1 CHECK (target_generation >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (scope_key)
) STRICT;
INSERT INTO vault_pending_shred_cleanups (scope_key, org_id, project_id, shred_epoch, target_generation, created_at_ms, updated_at_ms)
SELECT scope_key, org_id, project_id, shred_epoch, target_generation, created_at_ms, updated_at_ms
FROM _vault_pending_shred_cleanups_legacy_0031;
DROP TABLE _vault_pending_shred_cleanups_legacy_0031;
CREATE INDEX IF NOT EXISTS idx_vault_pending_shred_cleanups_org ON vault_pending_shred_cleanups (org_id, shred_epoch);

-- [041/129] (G3 | SCEN-E) model_intelligence_packs — Signed .tpmpack model intelligence bundles with Ed25519 provenance (DOM-03, FEAT-018)
CREATE TABLE model_intelligence_packs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    pack_version                         TEXT NOT NULL CHECK (length(pack_version) <= 64),
    source_kind                          TEXT NOT NULL CHECK (source_kind IN ('EMBEDDED_BASELINE', 'SIGNED_COURIER_IMPORT', 'SCHEDULED_FEED')),
    manifest_jcs_json                    TEXT NOT NULL CHECK (json_valid(manifest_jcs_json)),
    manifest_sha256                      TEXT NOT NULL CHECK (typeof(manifest_sha256) = 'text' AND length(manifest_sha256) = 64),
    ed25519_key_id                       TEXT NOT NULL CHECK (length(ed25519_key_id) <= 64),
    ed25519_sig_b64                      TEXT NOT NULL,
    model_count                          INTEGER NOT NULL DEFAULT 0 CHECK (model_count >= 0),
    imported_by_principal_id             TEXT CHECK (imported_by_principal_id IS NULL OR (length(imported_by_principal_id) <= 40)),
    imported_at_ms                       INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (pack_version),
    UNIQUE (manifest_sha256),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

-- [044/129] (G3 | SCEN-E) rate_card_versions — Immutable 4-layer precedence Rate Card v3 versions (ADR-CAND-08, FEAT-017, FEAT-020, BRULE-006)
CREATE TABLE rate_card_versions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    deployment_id                        TEXT CHECK (deployment_id IS NULL OR (length(deployment_id) <= 40)),
    logical_model_id                     TEXT CHECK (logical_model_id IS NULL OR (length(logical_model_id) <= 40)),
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    precedence_layer                     INTEGER NOT NULL CHECK (precedence_layer >= 1 AND precedence_layer <= 4),
    zero_cost_posture                    TEXT NOT NULL DEFAULT 'NONE' CHECK (zero_cost_posture IN ('NONE', 'SELF_HOSTED_ZERO_COST', 'COMMERCIAL_ZERO_RATE')),
    contract_ref_memo                    TEXT CHECK (contract_ref_memo IS NULL OR (length(contract_ref_memo) <= 255)),
    jcs_sha256                           TEXT NOT NULL CHECK (typeof(jcs_sha256) = 'text' AND length(jcs_sha256) = 64),
    effective_from_ms                    INTEGER NOT NULL,
    effective_until_ms                   INTEGER,
    created_by_principal_id              TEXT CHECK (created_by_principal_id IS NULL OR (length(created_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (logical_model_id) REFERENCES logical_models(id) ON DELETE RESTRICT
) STRICT;
CREATE INDEX IF NOT EXISTS idx_rate_card_versions_lookup ON rate_card_versions (org_id, deployment_id, precedence_layer, effective_from_ms DESC);

-- [045/129] (G3 | SCEN-E) rate_card_tiers — Multi-unit bracketed pico-USD rate tiers across 17 canonical meters (ADR-CAND-08, SPEC-RECON-05, FEAT-017)
CREATE TABLE rate_card_tiers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    rate_card_version_id                 TEXT NOT NULL CHECK (length(rate_card_version_id) <= 40),
    unit_kind                            TEXT NOT NULL CHECK (unit_kind IN ('INPUT_TOKEN', 'OUTPUT_TOKEN', 'CACHE_READ_5M', 'CACHE_READ_1H', 'CACHE_WRITE', 'CACHE_WRITE_5M', 'CACHE_WRITE_1H', 'REASONING_TOKEN', 'AUDIO_IN_MS', 'AUDIO_OUT_MS', 'IMAGE_COUNT', 'IMAGE_MPX', 'VIDEO_MS', 'OCR_PAGE', 'TTS_UTF8_CHAR', 'SEARCH_GROUNDING_QUERY', 'RERANK_SEARCH', 'MCP_TOOL_CALL')),
    service_tier                         TEXT NOT NULL DEFAULT 'STANDARD' CHECK (service_tier IN ('STANDARD', 'BATCH', 'PRIORITY', 'FLEX', 'PROVISIONED_PTU')),
    min_context_tokens                   INTEGER NOT NULL DEFAULT 0 CHECK (min_context_tokens >= 0),
    max_context_tokens                   INTEGER CHECK (max_context_tokens IS NULL OR (max_context_tokens >= 1)),
    rate_picos_per_unit                  TEXT NOT NULL CHECK (typeof(rate_picos_per_unit) = 'text' AND length(rate_picos_per_unit) = 38 AND rate_picos_per_unit NOT GLOB '*[^0-9]*'),
    unit_denominator                     INTEGER NOT NULL DEFAULT 1000000,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (rate_card_version_id) REFERENCES rate_card_versions(id) ON DELETE CASCADE,
    CHECK (unit_denominator IN (1, 1000, 1000000))
) STRICT;
CREATE INDEX IF NOT EXISTS idx_rate_card_tiers_version ON rate_card_tiers (rate_card_version_id, unit_kind, service_tier, min_context_tokens);

-- [046/129] (G3 | SCEN-E) catalog_price_quarantines — Anti-poisoning quarantine queue for >25% feed price swings or unexpected 0-rate flips (FEAT-018, BRULE-007)
CREATE TABLE catalog_price_quarantines (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    deployment_id                        TEXT CHECK (deployment_id IS NULL OR (length(deployment_id) <= 40)),
    pack_id                              TEXT CHECK (pack_id IS NULL OR (length(pack_id) <= 40)),
    active_rate_card_version_id          TEXT NOT NULL CHECK (length(active_rate_card_version_id) <= 40),
    candidate_rates_jcs                  TEXT NOT NULL CHECK (json_valid(candidate_rates_jcs)),
    max_delta_bps                        INTEGER NOT NULL CHECK (max_delta_bps >= 0),
    quarantine_reason                    TEXT NOT NULL CHECK (length(quarantine_reason) <= 255),
    state                                TEXT NOT NULL DEFAULT 'PENDING_FINOPS_REVIEW' CHECK (state IN ('PENDING_FINOPS_REVIEW', 'APPROVED_PROMOTED', 'REJECTED_PINNED')),
    reviewed_by_principal_id             TEXT CHECK (reviewed_by_principal_id IS NULL OR (length(reviewed_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    reviewed_at_ms                       INTEGER,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (active_rate_card_version_id) REFERENCES rate_card_versions(id) ON DELETE RESTRICT
) STRICT;

-- [047/129] (G3 | SCEN-E) ptu_capacity_commitments — Provisioned Throughput Unit (PTU) capacity commitments & spillover thresholds (DOC-02 §3.3, FEAT-016, FEAT-040)
CREATE TABLE ptu_capacity_commitments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    deployment_id                        TEXT NOT NULL CHECK (length(deployment_id) <= 40),
    committed_tpm                        INTEGER NOT NULL CHECK (committed_tpm >= 0),
    committed_rpm                        INTEGER NOT NULL CHECK (committed_rpm >= 0),
    hourly_commitment_picos              TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(hourly_commitment_picos) = 'text' AND length(hourly_commitment_picos) = 38 AND hourly_commitment_picos NOT GLOB '*[^0-9]*'),
    hourly_commitment_micros             INTEGER NOT NULL DEFAULT 0 CHECK (hourly_commitment_micros >= 0),
    hourly_commitment_pico_rem           INTEGER NOT NULL DEFAULT 0 CHECK (hourly_commitment_pico_rem >= 0 AND hourly_commitment_pico_rem <= 999999),
    soft_spillover_utilization_pct       INTEGER NOT NULL DEFAULT 90 CHECK (soft_spillover_utilization_pct >= 1 AND soft_spillover_utilization_pct <= 100),
    priority_headroom_pct                INTEGER NOT NULL DEFAULT 10 CHECK (priority_headroom_pct >= 0 AND priority_headroom_pct <= 50),
    disallow_payg_spillover              INTEGER NOT NULL DEFAULT 0 CHECK (disallow_payg_spillover IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (deployment_id),
    FOREIGN KEY (org_id, deployment_id) REFERENCES model_deployments(org_id, id) ON DELETE CASCADE,
    CHECK (hourly_commitment_picos <= '00000000000009223372036854775807999999' AND hourly_commitment_picos = printf('%032d%06d', hourly_commitment_micros, hourly_commitment_pico_rem))
) STRICT;

-- [058/129] (G4 | SCEN-E) budget_lease_allocations — Epoch-fenced pod/cell/Valkey budget slice leases with EXPIRED_UNCERTAIN_QUARANTINED conservation (ADR-CAND-22, DOC-03 §2.2)
CREATE TABLE budget_lease_allocations (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    holder_kind                          TEXT NOT NULL CHECK (holder_kind IN ('DP_POD', 'REGIONAL_CELL', 'VALKEY_LWM_POOL')),
    holder_id                            TEXT NOT NULL CHECK (length(holder_id) <= 128),
    fencing_epoch                        INTEGER NOT NULL CHECK (fencing_epoch >= 1),
    valkey_run_id                        TEXT CHECK (valkey_run_id IS NULL OR (length(valkey_run_id) <= 64)),
    parent_cell_id                       TEXT CHECK (parent_cell_id IS NULL OR (length(parent_cell_id) <= 64)),
    granted_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(granted_picos) = 'text' AND length(granted_picos) = 38 AND granted_picos NOT GLOB '*[^0-9]*'),
    granted_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (granted_micros >= 0),
    granted_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (granted_pico_rem >= 0 AND granted_pico_rem <= 999999),
    settled_from_slice_picos             TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_from_slice_picos) = 'text' AND length(settled_from_slice_picos) = 38 AND settled_from_slice_picos NOT GLOB '*[^0-9]*'),
    settled_from_slice_micros            INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_micros >= 0),
    settled_from_slice_rem               INTEGER NOT NULL DEFAULT 0 CHECK (settled_from_slice_rem >= 0 AND settled_from_slice_rem <= 999999),
    quarantined_picos                    TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(quarantined_picos) = 'text' AND length(quarantined_picos) = 38 AND quarantined_picos NOT GLOB '*[^0-9]*'),
    quarantined_micros                   INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_micros >= 0),
    quarantined_pico_rem                 INTEGER NOT NULL DEFAULT 0 CHECK (quarantined_pico_rem >= 0 AND quarantined_pico_rem <= 999999),
    state                                TEXT NOT NULL CHECK (state IN ('ACTIVE', 'LWM_DRAINING', 'SURRENDERED', 'EXPIRED_UNCERTAIN_QUARANTINED', 'SETTLED_UNRECONCILED_EXPOSURE')),
    lease_expires_at_ms                  INTEGER NOT NULL,
    quarantine_deadline_ms               INTEGER,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, ledger_id, holder_kind, holder_id, fencing_epoch),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE CASCADE,
    CHECK (granted_picos <= '00000000000009223372036854775807999999' AND granted_picos = printf('%032d%06d', granted_micros, granted_pico_rem)),
    CHECK (settled_from_slice_picos <= '00000000000009223372036854775807999999' AND settled_from_slice_picos = printf('%032d%06d', settled_from_slice_micros, settled_from_slice_rem)),
    CHECK (quarantined_picos <= '00000000000009223372036854775807999999' AND quarantined_picos = printf('%032d%06d', quarantined_micros, quarantined_pico_rem))
) STRICT;
CREATE INDEX IF NOT EXISTS idx_budget_leases_active_expiry ON budget_lease_allocations (state, lease_expires_at_ms, org_id) WHERE state IN ('ACTIVE', 'LWM_DRAINING', 'EXPIRED_UNCERTAIN_QUARANTINED');

-- [059/129] (G4 | SCEN-E) budget_escrows — Durable long-lived escrows for /v1/batches, /v1/realtime, async media, A2A trees & eval runs (ADR-CAND-22, BRULE-018, LC-05)
CREATE TABLE budget_escrows (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    escrow_kind                          TEXT NOT NULL CHECK (escrow_kind IN ('BATCH_ESCROW', 'SESSION_ESCROW', 'TREE_ESCROW', 'MEDIA_ESCROW', 'EVAL_ESCROW')),
    owner_resource_id                    TEXT NOT NULL CHECK (length(owner_resource_id) <= 64),
    billing_period_ref_ms                INTEGER NOT NULL,
    escrowed_picos                       TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(escrowed_picos) = 'text' AND length(escrowed_picos) = 38 AND escrowed_picos NOT GLOB '*[^0-9]*'),
    escrowed_micros                      INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_micros >= 0),
    escrowed_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (escrowed_pico_rem >= 0 AND escrowed_pico_rem <= 999999),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settled_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    released_picos                       TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(released_picos) = 'text' AND length(released_picos) = 38 AND released_picos NOT GLOB '*[^0-9]*'),
    released_micros                      INTEGER NOT NULL DEFAULT 0 CHECK (released_micros >= 0),
    released_pico_rem                    INTEGER NOT NULL DEFAULT 0 CHECK (released_pico_rem >= 0 AND released_pico_rem <= 999999),
    state                                TEXT NOT NULL DEFAULT 'ESCROW_ACTIVE' CHECK (state IN ('ESCROW_ACTIVE', 'RELEASED_ABORTED', 'SETTLED_ACTUAL', 'SETTLED_ESTIMATED', 'SETTLED_UNRECONCILED')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (escrowed_picos <= '00000000000009223372036854775807999999' AND escrowed_picos = printf('%032d%06d', escrowed_micros, escrowed_pico_rem)),
    CHECK (settled_picos <= '00000000000009223372036854775807999999' AND settled_picos = printf('%032d%06d', settled_micros, settled_pico_rem)),
    CHECK (released_picos <= '00000000000009223372036854775807999999' AND released_picos = printf('%032d%06d', released_micros, released_pico_rem))
) STRICT;
CREATE INDEX IF NOT EXISTS idx_budget_escrows_active ON budget_escrows (org_id, billing_period_ref_ms, state) WHERE state = 'ESCROW_ACTIVE';

-- [063/129] (G4 | SCEN-E) rollup_watermarks — Dirty-org watermark cursor for O(k_active_orgs) rollup.Aggregator folding (ARCH-003, SPEC-RECON-05, FEAT-039)
CREATE TABLE rollup_watermarks (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    pipeline_name                        TEXT NOT NULL DEFAULT 'HOURLY_FINOPS' CHECK (length(pipeline_name) <= 32),
    last_settled_at_ms                   INTEGER NOT NULL DEFAULT 0 CHECK (last_settled_at_ms >= 0),
    last_settlement_id                   TEXT NOT NULL DEFAULT '' CHECK (length(last_settlement_id) <= 40),
    dirty_since_ms                       INTEGER,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, pipeline_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_rollup_watermarks_dirty ON rollup_watermarks (dirty_since_ms, org_id) WHERE dirty_since_ms IS NOT NULL;

-- [064/129] (G4 | SCEN-E) finops_period_seals — Cryptographically signed JCS+Ed25519 gateway-metered billing period seals (DOM-06, FEAT-042, SPEC-RECON-03, LC-05)
CREATE TABLE finops_period_seals (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    ledger_id                            TEXT NOT NULL CHECK (length(ledger_id) <= 128),
    period_start_ms                      INTEGER NOT NULL,
    period_end_ms                        INTEGER NOT NULL,
    billing_timezone                     TEXT NOT NULL CHECK (length(billing_timezone) <= 64),
    settled_actual_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_actual_picos) = 'text' AND length(settled_actual_picos) = 38 AND settled_actual_picos NOT GLOB '*[^0-9]*'),
    settled_actual_floor_micros          INTEGER CHECK (settled_actual_floor_micros IS NULL OR (settled_actual_floor_micros >= 0)),
    settled_estimated_picos              TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_estimated_picos) = 'text' AND length(settled_estimated_picos) = 38 AND settled_estimated_picos NOT GLOB '*[^0-9]*'),
    settled_estimated_floor_micros       INTEGER CHECK (settled_estimated_floor_micros IS NULL OR (settled_estimated_floor_micros >= 0)),
    settled_unreconciled_picos           TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_unreconciled_picos) = 'text' AND length(settled_unreconciled_picos) = 38 AND settled_unreconciled_picos NOT GLOB '*[^0-9]*'),
    total_cost_picos                     TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(total_cost_picos) = 'text' AND length(total_cost_picos) = 38 AND total_cost_picos NOT GLOB '*[^0-9]*'),
    total_floor_micros                   INTEGER CHECK (total_floor_micros IS NULL OR (total_floor_micros >= 0)),
    total_pico_rem                       INTEGER NOT NULL DEFAULT 0 CHECK (total_pico_rem >= 0 AND total_pico_rem <= 999999),
    micros_projection_overflowed         INTEGER NOT NULL DEFAULT 0 CHECK (micros_projection_overflowed IN (0, 1)),
    settlement_row_count                 INTEGER NOT NULL DEFAULT 0 CHECK (settlement_row_count >= 0),
    state                                TEXT NOT NULL DEFAULT 'PERIOD_SEALED_GATEWAY_METERED' CHECK (state IN ('PERIOD_SEALED_GATEWAY_METERED')),
    receipt_jcs_json                     TEXT NOT NULL CHECK (json_valid(receipt_jcs_json)),
    receipt_jcs_sha256                   TEXT NOT NULL CHECK (typeof(receipt_jcs_sha256) = 'text' AND length(receipt_jcs_sha256) = 64),
    ed25519_key_id                       TEXT NOT NULL CHECK (length(ed25519_key_id) <= 64),
    ed25519_sig_b64                      TEXT NOT NULL,
    sealed_by_principal_id               TEXT NOT NULL CHECK (length(sealed_by_principal_id) <= 40),
    sealed_at_ms                         INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, ledger_id, period_start_ms),
    FOREIGN KEY (org_id, ledger_id) REFERENCES budget_ledgers(org_id, id) ON DELETE RESTRICT,
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;
CREATE TRIGGER trg_finops_period_seals_immutable
BEFORE UPDATE ON finops_period_seals
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'finops_period_seals_immutable');
END;
CREATE TRIGGER trg_finops_period_seals_immutable_del
BEFORE DELETE ON finops_period_seals
FOR EACH ROW
BEGIN
    SELECT RAISE(ABORT, 'finops_period_seals_immutable');
END;

-- [065/129] (G4 | SCEN-E) invoice_reconciliation_imports — Out-of-band external vendor invoice/CUR/FOCUS reconciliation imports (DOM-06, FEAT-043, SPEC-RECON-03, 05)
CREATE TABLE invoice_reconciliation_imports (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    vendor_kind                          TEXT NOT NULL CHECK (length(vendor_kind) <= 64),
    invoice_period_start_ms              INTEGER NOT NULL,
    invoice_period_end_ms                INTEGER NOT NULL,
    maturity_window                      TEXT NOT NULL CHECK (maturity_window IN ('PROVISIONAL_24H', 'FINAL_MATURE')),
    source_sha256                        TEXT NOT NULL CHECK (typeof(source_sha256) = 'text' AND length(source_sha256) = 64),
    vendor_total_picos                   TEXT NOT NULL CHECK (typeof(vendor_total_picos) = 'text' AND length(vendor_total_picos) = 38 AND vendor_total_picos NOT GLOB '*[^0-9]*'),
    vendor_total_floor_micros            INTEGER CHECK (vendor_total_floor_micros IS NULL OR (vendor_total_floor_micros >= 0)),
    gateway_total_picos                  TEXT NOT NULL CHECK (typeof(gateway_total_picos) = 'text' AND length(gateway_total_picos) = 38 AND gateway_total_picos NOT GLOB '*[^0-9]*'),
    gateway_total_floor_micros           INTEGER CHECK (gateway_total_floor_micros IS NULL OR (gateway_total_floor_micros >= 0)),
    micros_projection_overflowed         INTEGER NOT NULL DEFAULT 0 CHECK (micros_projection_overflowed IN (0, 1)),
    variance_line_count                  INTEGER NOT NULL DEFAULT 0 CHECK (variance_line_count >= 0),
    flagged_line_count                   INTEGER NOT NULL DEFAULT 0 CHECK (flagged_line_count >= 0),
    state                                TEXT NOT NULL CHECK (state IN ('PROVISIONAL', 'INVOICE_RECONCILED', 'INVOICE_VARIANCE_FLAGGED')),
    imported_by_principal_id             TEXT NOT NULL CHECK (length(imported_by_principal_id) <= 40),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- [066/129] (G4 | SCEN-E) invoice_variance_lines — Per-model/date signed Int128Pico variance lines enforcing canonical +0 (DOC-03 §2.2, SPEC-RECON-01, FEAT-043)
CREATE TABLE invoice_variance_lines (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    import_id                            TEXT NOT NULL CHECK (length(import_id) <= 40),
    connection_id                        TEXT NOT NULL CHECK (length(connection_id) <= 40),
    logical_model_slug                   TEXT NOT NULL CHECK (length(logical_model_slug) <= 128),
    usage_date_utc                       TEXT NOT NULL CHECK (typeof(usage_date_utc) = 'text' AND length(usage_date_utc) = 10),
    gateway_settled_picos                TEXT NOT NULL CHECK (typeof(gateway_settled_picos) = 'text' AND length(gateway_settled_picos) = 38 AND gateway_settled_picos NOT GLOB '*[^0-9]*'),
    vendor_billed_picos                  TEXT NOT NULL CHECK (typeof(vendor_billed_picos) = 'text' AND length(vendor_billed_picos) = 38 AND vendor_billed_picos NOT GLOB '*[^0-9]*'),
    variance_is_negative                 INTEGER NOT NULL DEFAULT 0 CHECK (variance_is_negative IN (0, 1)),
    variance_picos_mag                   TEXT NOT NULL CHECK (typeof(variance_picos_mag) = 'text' AND length(variance_picos_mag) = 38 AND variance_picos_mag NOT GLOB '*[^0-9]*'),
    variance_bps                         INTEGER NOT NULL,
    reconciliation_state                 TEXT NOT NULL CHECK (reconciliation_state IN ('PROVISIONAL', 'INVOICE_RECONCILED', 'INVOICE_VARIANCE_FLAGGED')),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (org_id, import_id) REFERENCES invoice_reconciliation_imports(org_id, id) ON DELETE CASCADE,
    CHECK (NOT (variance_is_negative = 1 AND variance_picos_mag = '00000000000000000000000000000000000000'))
) STRICT;

-- [067/129] (G4 | SCEN-E) cost_anomalies — EWMA burn-rate spike & unmetered spend anomaly detections (DOM-06, FEAT-039)
CREATE TABLE cost_anomalies (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'VIRTUAL_KEY', 'ROUTE')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    anomaly_kind                         TEXT NOT NULL CHECK (anomaly_kind IN ('BURN_RATE_SPIKE', 'UNMETERED_SPEND', 'QUARANTINED_LEASE_EXPOSURE', 'RETRY_AMPLIFICATION')),
    severity                             TEXT NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'HIGH', 'CRITICAL')),
    baseline_hourly_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(baseline_hourly_picos) = 'text' AND length(baseline_hourly_picos) = 38 AND baseline_hourly_picos NOT GLOB '*[^0-9]*'),
    observed_hourly_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(observed_hourly_picos) = 'text' AND length(observed_hourly_picos) = 38 AND observed_hourly_picos NOT GLOB '*[^0-9]*'),
    spike_ratio_bps                      INTEGER NOT NULL CHECK (spike_ratio_bps >= 0),
    state                                TEXT NOT NULL DEFAULT 'OPEN' CHECK (state IN ('OPEN', 'ACKNOWLEDGED', 'RESOLVED')),
    detected_at_ms                       INTEGER NOT NULL,
    acknowledged_by_principal_id         TEXT CHECK (acknowledged_by_principal_id IS NULL OR (length(acknowledged_by_principal_id) <= 40)),
    acknowledged_at_ms                   INTEGER,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

PRAGMA foreign_key_check;
COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
