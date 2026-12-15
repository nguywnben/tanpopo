// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package snapshot

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

var pgDeltaSchemaSeq atomic.Int64

// TP-IMP-0053 CR C1 regression (live PG): an org-scoped epoch delta and a
// global provider_adapter delta must not drop untouched organizations'
// provider connections/deployments from the refreshed snapshot. The PG
// RLS-scoped provider loaders only return the GUC org's rows, so the
// delta reload must hydrate the fresh provider view for ALL orgs.
func TestEpochDeltaPostgresPreservesUntouchedOrgProviders(t *testing.T) {
	baseDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_DSN"))
	if baseDSN == "" {
		if os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatalf("TANPOPO_TEST_PG_DSN required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		t.Log("TANPOPO_TEST_PG_DSN not set; skipping live Postgres epoch-delta tests")
		return
	}
	ctx := context.Background()
	schemaName := fmt.Sprintf("tp_snap_delta_%d_%d", time.Now().UnixNano(), pgDeltaSchemaSeq.Add(1))
	baseDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open base pg: %v", err)
	}
	if _, err := baseDB.ExecContext(ctx, `CREATE SCHEMA `+schemaName); err != nil {
		_ = baseDB.Close()
		t.Fatalf("create schema: %v", err)
	}
	_ = baseDB.Close()
	t.Cleanup(func() {
		cleanDB, cerr := sql.Open("pgx", baseDSN)
		if cerr == nil {
			_, _ = cleanDB.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schemaName+` CASCADE`)
			_ = cleanDB.Close()
		}
	})
	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse pg url: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schemaName)
	u.RawQuery = q.Encode()

	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	nowMs := func() int64 { return fk.Now().UTC().UnixMilli() }
	st, err := postgres.Open(ctx, postgres.Options{DSN: u.String(), NowMs: nowMs})
	if err != nil {
		t.Fatalf("postgres.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db := st.RawDB()
	now := nowMs()

	orgA, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "snap-delta-a", DisplayName: "Snap Delta A"})
	if err != nil {
		t.Fatalf("create orgA: %v", err)
	}
	orgB, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "snap-delta-b", DisplayName: "Snap Delta B"})
	if err != nil {
		t.Fatalf("create orgB: %v", err)
	}
	projA, err := st.Tenancy().CreateProject(ctx, orgA.ID, port.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	if err != nil {
		t.Fatalf("create projA: %v", err)
	}
	envA, err := st.Tenancy().CreateEnvironment(ctx, orgA.ID, projA.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("create envA: %v", err)
	}
	projB, err := st.Tenancy().CreateProject(ctx, orgB.ID, port.CreateProjectParams{Slug: "p1", DisplayName: "P1"})
	if err != nil {
		t.Fatalf("create projB: %v", err)
	}
	envB, err := st.Tenancy().CreateEnvironment(ctx, orgB.ID, projB.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("create envB: %v", err)
	}

	// Global adapter chain under operator RLS.
	pkgID, instID, adapterID := "pkg_pg_delta", "ins_pg_delta", "ad_pg_delta"
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := port.SetOperatorRLSTx(ctx, tx, port.DialectPostgres); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES ($1, '@acme/delta-adapter', 'PROVIDER_ADAPTER', 'pub_acme', 'official', $2)`, []any{pkgID, now}},
		{`INSERT INTO extension_installations (id, package_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES ($1, $2, 'ENABLED_ACTIVE', '{}', 1, $3, $3)`, []any{instID, pkgID, now}},
		{`INSERT INTO provider_adapters (id, installation_id, adapter_slug, native_prefix, supported_dialects_json, allowed_hosts_json, version, created_at_ms) VALUES ($1, $2, 'delta-adapter', 'openai', '["openai-chat"]', '["api.example.com"]', 1, $3)`, []any{adapterID, instID, now}},
	} {
		if _, err := tx.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			_ = tx.Rollback()
			t.Fatalf("global seed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	seedOrg := func(orgID, projID, envID, keyID, connID, modelID, deplID string, keyHash []byte) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := port.SetOrgRLSTx(ctx, tx, port.DialectPostgres, orgID); err != nil {
			t.Fatal(err)
		}
		stmts := []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO virtual_keys (id, org_id, project_id, env_id, name, key_prefix, last_four, active_key_hash, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json, max_concurrent_streams, version, created_at_ms, updated_at_ms) VALUES ($1,$2,$3,$4,'K','vk_tp_','0001',$6,'CREATED_ACTIVE','PROVIDER','["*"]','["*"]','[]',10,1,$5,$5)`, []any{keyID, orgID, projID, envID, now, keyHash}},
			{`INSERT INTO provider_connections (id, org_id, adapter_id, name, endpoint_base_url, data_region, billing_mode, auth_mode, state, allowed_cidrs_json, shared_project_ids_json, config_json, version, created_at_ms, updated_at_ms) VALUES ($1,$2,$3,'Conn','https://api.example.com','GLOBAL','COMMERCIAL_API','API_KEY','ACTIVE','[]','[]','{}',1,$4,$4)`, []any{connID, orgID, adapterID, now}},
			{`INSERT INTO logical_models (id, org_id, canonical_slug, display_name, modality_kind, context_window, max_output_tokens, base_capabilities_json, state, version, created_at_ms, updated_at_ms) VALUES ($1,$2,'gpt-4o','GPT-4o','CHAT',128000,4096,'{}','ACTIVE',1,$3,$3)`, []any{modelID, orgID, now}},
			{`INSERT INTO model_deployments (id, org_id, connection_id, logical_model_id, upstream_model_name, capability_overrides_json, pricing_nano_usd_json, state, lifecycle_state, version, created_at_ms, updated_at_ms) VALUES ($1,$2,$3,$4,'gpt-4o','{}','{}','ACTIVE_HEALTHY','ACTIVE',1,$5,$5)`, []any{deplID, orgID, connID, modelID, now}},
			{`INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES ($1,'virtual_key',$2,'UPSERT',false,$3)`, []any{orgID, keyID, now}},
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
				t.Fatalf("seed org %s: %v", orgID, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit seed org %s: %v", orgID, err)
		}
	}
	seedOrg(orgA.ID, projA.ID, envA.ID, "vky_pg_delta_a", "con_pg_delta_a", "lm_pg_delta_a", "dep_pg_delta_a", []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"))
	seedOrg(orgB.ID, projB.ID, envB.ID, "vky_pg_delta_b", "con_pg_delta_b", "lm_pg_delta_b", "dep_pg_delta_b", []byte("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"))

	mgr, err := NewManager(ctx, ManagerConfig{DB: db})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	assertProvidersPresent := func(label string) {
		t.Helper()
		snap := mgr.Current()
		if _, ok := snap.LookupProviderConnection(orgB.ID, "con_pg_delta_b"); !ok {
			t.Fatalf("%s: orgB provider connection lost after refresh", label)
		}
		if _, ok := snap.LookupModelDeployment(orgB.ID, "dep_pg_delta_b"); !ok {
			t.Fatalf("%s: orgB model deployment lost after refresh", label)
		}
		if _, ok := snap.LookupProviderConnection(orgA.ID, "con_pg_delta_a"); !ok {
			t.Fatalf("%s: orgA provider connection lost after refresh", label)
		}
	}
	assertProvidersPresent("initial load")

	// (a) Single-org virtual_key delta.
	tx2, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := port.SetOrgRLSTx(ctx, tx2, port.DialectPostgres, orgA.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.ExecContext(ctx, `UPDATE virtual_keys SET state = 'REVOKED' WHERE id = $1`, "vky_pg_delta_a"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES ($1,'virtual_key','vky_pg_delta_a','REVOKE',true,$2)`, orgA.ID, now+1); err != nil {
		t.Fatal(err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("Refresh org delta: %v", err)
	}
	assertProvidersPresent("org-scoped delta")
	if kv, ok := mgr.Current().LookupVirtualKeyByID("vky_pg_delta_a"); !ok || kv.State != "REVOKED" {
		t.Fatalf("orgA key delta not applied: ok=%v view=%+v", ok, kv)
	}

	// (b) Global provider_adapter delta (no org row).
	tx3, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := port.SetOperatorRLSTx(ctx, tx3, port.DialectPostgres); err != nil {
		t.Fatal(err)
	}
	if _, err := tx3.ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES (NULL,'provider_adapter',$1,'UPSERT',false,$2)`, adapterID, now+2); err != nil {
		t.Fatal(err)
	}
	if err := tx3.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("Refresh global delta: %v", err)
	}
	assertProvidersPresent("global provider delta")
}
