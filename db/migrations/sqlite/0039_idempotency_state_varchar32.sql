-- Copyright 2026 The Tanpopo Authors.
-- Licensed under the Apache License, Version 2.0.
-- Expand-Only marker migration matching PostgreSQL 0021_idempotency_state_varchar32
-- (TP-IMP-0065, Tech Lead sanction PAND-103). SQLite TEXT affinity does not enforce
-- VARCHAR length, and the 0032 table recreation already carries the widened CHECK
-- superset, so no DDL change is required on SQLite.

SELECT 1;
