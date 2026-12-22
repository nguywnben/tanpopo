-- Copyright 2026 The Tanpopo Authors.
-- Licensed under the Apache License, Version 2.0.
-- TP-IMP-0068 (PAND-106) — expand-only routing_config_json on route_policies
-- carrying the DOM-04 Part 1 runtime configuration (allowed_data_regions,
-- affinity, scoring, burst) consumed by the deterministic 6-step resolver.
-- Default '{}' keeps every pre-existing route on legacy behavior.
-- Paired with PostgreSQL 0022_route_routing_config (DB parity).

ALTER TABLE route_policies
    ADD COLUMN routing_config_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(routing_config_json) AND json_type(routing_config_json) = 'object');
