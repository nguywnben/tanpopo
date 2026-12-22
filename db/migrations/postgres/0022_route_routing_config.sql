-- Copyright 2026 The Tanpopo Authors.
-- Licensed under the Apache License, Version 2.0.
-- TP-IMP-0068 (PAND-106) — expand-only routing_config_json on route_policies
-- carrying the DOM-04 Part 1 runtime configuration (allowed_data_regions,
-- affinity, scoring, burst) consumed by the deterministic 6-step resolver.
-- Default '{}' keeps every pre-existing route on legacy behavior.
-- Paired with SQLite 0040_route_routing_config (DB parity).

ALTER TABLE route_policies
    ADD COLUMN routing_config_json JSONB NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(routing_config_json) = 'object');
