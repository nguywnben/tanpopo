// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
)

// TP-IMP-0065 (Tech Lead sanction, PAND-103): PG-backed indeterminate
// round-trip. Migration 0001 created idempotency_records.state
// VARCHAR(16) while 0012 widened only the CHECK; the 22-char
// INDETERMINATE_CONFLICT state therefore failed to persist on PostgreSQL
// until 0021 widened the column to VARCHAR(32). This test fails against
// the pre-0021 schema (retry surfaces OutcomeInFlight) and passes after.
func TestTPIMP0065PostgresIndeterminateRoundTrip(t *testing.T) {
	baseDSN := livePostgresDSN(t)
	if baseDSN == "" {
		return
	}
	ctx := context.Background()
	dsn := isolatedPGSchemaDSN(t, baseDSN)
	nowMs := func() int64 { return time.Now().UTC().UnixMilli() }

	st, err := postgres.Open(ctx, postgres.Options{DSN: dsn, NowMs: nowMs})
	if err != nil {
		t.Fatalf("postgres.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "tp0065-org", DisplayName: "TP0065 Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "tp0065-proj", DisplayName: "TP0065 Proj"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatal(err)
	}

	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, port.DialectPostgres, org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, name, key_prefix, last_four,
			active_key_hash, state, version, created_at_ms, updated_at_ms
		) VALUES ($1, $2, $3, $4, 'k', 'vk_tp_test', '1234', $5, 'CREATED_ACTIVE', 1, $6, $7)
	`, "vk_tp0065", org.ID, proj.ID, env.ID, []byte("0123456789abcdef0123456789abcdef"), nowMs(), nowMs()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	scope := idempotency.ScopeKey{OrgID: org.ID, ProjectID: proj.ID, VirtualKeyID: "vk_tp0065", IdempotencyKey: "k-pg-indet"}
	digest := idempotency.ComputePayloadSHA256("POST", "/v1/chat/completions", []byte(`{"model":"m"}`))

	guard := idempotency.NewGuard(idempotency.Config{DB: st.DB(), TTL: 24 * time.Hour, NowMs: nowMs})
	res, err := guard.Begin(ctx, scope, digest)
	if err != nil || res.Outcome != idempotency.OutcomeAcquired {
		t.Fatalf("pg begin: outcome=%v err=%v", res.Outcome, err)
	}
	res.Claim.MarkDispatched()
	res.Claim.AbortOrMarkIndeterminate(ctx)

	readTx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = readTx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, readTx, port.DialectPostgres, org.ID); err != nil {
		t.Fatal(err)
	}
	var storedState string
	if err := readTx.QueryRowContext(ctx, `SELECT state FROM idempotency_records WHERE org_id = $1 AND idempotency_key = $2`, org.ID, scope.IdempotencyKey).Scan(&storedState); err != nil {
		t.Fatalf("stored state readback (pre-0021 VARCHAR(16) rejects the 22-char state): %v", err)
	}
	if storedState != "INDETERMINATE_CONFLICT" {
		t.Fatalf("stored state = %q, want INDETERMINATE_CONFLICT", storedState)
	}

	restarted := idempotency.NewGuard(idempotency.Config{DB: st.DB(), TTL: 24 * time.Hour, NowMs: nowMs})
	retry, err := restarted.Begin(ctx, scope, digest)
	if err != nil || retry.Outcome != idempotency.OutcomeIndeterminate {
		t.Fatalf("restarted guard must surface OutcomeIndeterminate, got %v err=%v", retry.Outcome, err)
	}
}
