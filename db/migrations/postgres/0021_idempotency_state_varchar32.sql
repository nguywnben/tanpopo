-- Copyright 2026 The Tanpopo Authors.
-- Licensed under the Apache License, Version 2.0.
-- TP-IMP-0065 (Tech Lead sanction, PAND-103) — expand-only widening of
-- idempotency_records.state from VARCHAR(16) to the frozen DOC-09 target
-- VARCHAR(32). Migration 0001 created VARCHAR(16) and 0012 widened only
-- the CHECK constraint to the target superset, so the 22-char
-- INDETERMINATE_CONFLICT and 27-char INDETERMINATE_POST_DISPATCH states
-- admitted by the CHECK could not be stored on PostgreSQL. No CHECK
-- change: the 0012 superset already allows both long states.

ALTER TABLE idempotency_records ALTER COLUMN state TYPE VARCHAR(32);
