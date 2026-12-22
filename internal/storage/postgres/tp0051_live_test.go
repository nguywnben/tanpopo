// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	postgresmigrations "github.com/nguywnben/tanpopo/db/migrations/postgres"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
)

// Live TP-IMP-0051 verification (Steps 4-8): requires a superuser admin DSN
// in TANPOPO_TEST_PG_ADMIN_DSN (CI Stage 2 provides one; local runs can use
// a throwaway postgres:16 container). Helpers are shared with the TP-IMP-0050
// live suite (same package). Each test provisions its own database.

func tp0051Bootstrap(t *testing.T, ctx context.Context, adminDSN string) *sql.DB {
	t.Helper()
	adminDB := tp0050AdminDB(t, adminDSN)
	bootstrapDSN := tp0050BootstrapDSN(t, adminDB, adminDSN)
	if err := postgres.BootstrapPostgresRoles(ctx, postgres.PostgresRolesConfig{AdminDSN: bootstrapDSN, Passwords: tp0050Passwords()}); err != nil {
		t.Fatalf("BootstrapPostgresRoles: %v", err)
	}
	return adminDB
}

func tp0051SuperConn(t *testing.T, ctx context.Context, adminDSN, dbName string) *sql.Conn {
	t.Helper()
	// Keep the admin credentials verbatim (superuser password differs from
	// the bootstrapped pool passwords tp0050RoleDSN would substitute).
	parsed, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("parse admin DSN: %v", err)
	}
	parsed.Path = "/" + dbName
	dsn := parsed.String()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("super open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("super conn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `SET search_path = tanpopo, pg_catalog`); err != nil {
		t.Fatalf("super search_path: %v", err)
	}
	return conn
}

func tp0051SuperDSN(t *testing.T, adminDSN, dbName string) string {
	t.Helper()
	parsed, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("parse admin DSN: %v", err)
	}
	parsed.Path = "/" + dbName
	return parsed.String()
}

func tp0051Exec(t *testing.T, ctx context.Context, conn *sql.Conn, stmt string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("exec %s: %v", stmt[:min(60, len(stmt))], err)
	}
}

// tp0051ParsePGFixtureColumns is a minimal ordered-column parser for the
// db/spec-check/postgres_schema.sql fixture (base tables only).
func tp0051ParsePGFixtureColumns(t *testing.T) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "spec-check", "postgres_schema.sql"))
	if err != nil {
		t.Fatalf("read pg fixture: %v", err)
	}
	s := string(raw)
	out := map[string][]string{}
	const marker = "CREATE TABLE tanpopo."
	for idx := 0; idx < len(s); {
		m := strings.Index(s[idx:], marker)
		if m < 0 {
			break
		}
		start := idx + m
		rest := s[start:]
		after := rest[len(marker):]
		nameEnd := len(after)
		for i, c := range after {
			if c == ' ' || c == '(' || c == '\n' || c == '\t' {
				nameEnd = i
				break
			}
		}
		name := after[:nameEnd]
		isChild := strings.HasSuffix(name, "_default")
		if len(name) > 8 {
			suf := name[len(name)-8:]
			if suf[0] == '_' && suf[5] == '_' {
				isDigits := func(x string) bool {
					for _, c := range x {
						if c < '0' || c > '9' {
							return false
						}
					}
					return true
				}
				isChild = isDigits(suf[1:5]) && isDigits(suf[6:8])
			}
		}
		open := strings.Index(rest, "(")
		if isChild || open < 0 {
			idx = start + len(marker) + len(name)
			continue
		}
		depth := 0
		end := -1
		inStr := false
		for i := open; i < len(rest); i++ {
			if inStr {
				if rest[i] == '\'' {
					inStr = false
				}
				continue
			}
			switch rest[i] {
			case '\'':
				inStr = true
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			break
		}
		body := rest[open+1 : end]
		// Strip whole-line comments (target blocks carry inline notes).
		{
			var kept []string
			for _, ln := range strings.Split(body, "\n") {
				if strings.HasPrefix(strings.TrimSpace(ln), "--") {
					continue
				}
				kept = append(kept, ln)
			}
			body = strings.Join(kept, "\n")
		}
		var cols []string
		depth = 0
		startPart := 0
		flush := func(part string) {
			f := strings.Fields(strings.TrimSpace(part))
			if len(f) == 0 {
				return
			}
			head := strings.Trim(f[0], `"`)
			switch strings.ToUpper(head) {
			case "PRIMARY", "UNIQUE", "CHECK", "CONSTRAINT", "FOREIGN", "EXCLUDE", "LIKE":
				return
			}
			cols = append(cols, head)
		}
		inStr = false
		for i := 0; i < len(body); i++ {
			if inStr {
				if body[i] == '\'' {
					inStr = false
				}
				continue
			}
			switch body[i] {
			case '\'':
				inStr = true
			case '(':
				depth++
			case ')':
				depth--
			case ',':
				if depth == 0 {
					flush(body[startPart:i])
					startPart = i + 1
				}
			}
		}
		flush(body[startPart:])
		out[name] = cols
		idx = start + end + 1
	}
	return out
}

func TestTP0051LiveFreshChainParity(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0051Bootstrap(t, ctx, adminDSN)
	dbName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")
	migratorDSN := tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("OpenMigratorStore (fresh TP-IMP-0051 chain as migrator): %v", err)
	}
	defer func() { _ = migrator.Close() }()

	// 130 base tables / 1,785 columns in SCHEMA tanpopo, set-equal to the
	// spec-check PG fixture (PG physical order is append-only; the ordered
	// cross-engine contract is pinned by --db-parity on SQLite + fixture).
	var baseTables, forceTables, totalCols int
	if err := migrator.DB().QueryRowContext(ctx, `
		SELECT
		  (SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		    WHERE n.nspname='tanpopo' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname<>'schema_migrations'),
		  (SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		    WHERE n.nspname='tanpopo' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname<>'schema_migrations' AND c.relforcerowsecurity),
		  (SELECT count(*) FROM information_schema.columns WHERE table_schema='tanpopo'
		    AND table_name IN (SELECT relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		      WHERE n.nspname='tanpopo' AND c.relkind IN ('r','p') AND NOT c.relispartition AND c.relname<>'schema_migrations'))`).
		Scan(&baseTables, &forceTables, &totalCols); err != nil {
		t.Fatalf("count fresh schema: %v", err)
	}
	if baseTables != 130 {
		t.Fatalf("base tables = %d, want 130", baseTables)
	}
	if forceTables != 110 {
		t.Fatalf("FORCE RLS base tables = %d, want 110", forceTables)
	}
	if totalCols != 1786 {
		t.Fatalf("total columns = %d, want 1786", totalCols)
	}

	fixture := tp0051ParsePGFixtureColumns(t)
	if len(fixture) != 130 {
		t.Fatalf("fixture parsed %d tables, want 130", len(fixture))
	}
	rows, err := migrator.DB().QueryContext(ctx, `
		SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema='tanpopo' ORDER BY table_name, ordinal_position`)
	if err != nil {
		t.Fatalf("list columns: %v", err)
	}
	live := map[string]map[string]bool{}
	for rows.Next() {
		var tbl, col string
		if err := rows.Scan(&tbl, &col); err != nil {
			rows.Close()
			t.Fatalf("scan column: %v", err)
		}
		if live[tbl] == nil {
			live[tbl] = map[string]bool{}
		}
		live[tbl][col] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("list columns: %v", err)
	}
	for tbl, wantCols := range fixture {
		got, ok := live[tbl]
		if !ok {
			t.Fatalf("live schema missing fixture table %s", tbl)
		}
		if len(got) != len(wantCols) {
			t.Fatalf("table %s: live %d columns vs fixture %d", tbl, len(got), len(wantCols))
		}
		for _, c := range wantCols {
			if !got[c] {
				t.Fatalf("table %s: live schema missing fixture column %s", tbl, c)
			}
		}
	}

	// Tuple-parity CHECK constraints landed on the picos backfill tables.
	var tupleChecks int
	if err := migrator.DB().QueryRowContext(ctx, `
		SELECT count(DISTINCT conname) FROM pg_constraint con
		JOIN pg_class c ON c.oid=con.conrelid JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='tanpopo' AND con.conname LIKE '%_picos_tuple_check'`).Scan(&tupleChecks); err != nil {
		t.Fatalf("count tuple checks: %v", err)
	}
	if tupleChecks < 11 {
		t.Fatalf("picos tuple CHECK constraints = %d, want >= 11", tupleChecks)
	}

	// a2a_tasks.state union (RC9 + TASK_STATE_*) and finops seal immutability,
	// exercised as superuser with FK/trigger replication bypass for seeding
	// only; the statements under test run under normal rules afterwards.
	super := tp0051SuperConn(t, ctx, adminDSN, dbName)
	tp0051Exec(t, ctx, super, `SET session_replication_role = replica`)
	tp0051Exec(t, ctx, super, `INSERT INTO organizations (id, slug, display_name, witness_org_digest, created_at_ms, updated_at_ms) VALUES ('org_51','tp0051','TP0051','hmac-sha256:`+strings.Repeat("a", 64)+`',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO projects (id, org_id, slug, display_name, witness_project_digest, created_at_ms, updated_at_ms) VALUES ('prj_51','org_51','tp0051','P','hmac-sha256:`+strings.Repeat("b", 64)+`',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO environments (id, org_id, project_id, slug, created_at_ms, updated_at_ms) VALUES ('env_51','org_51','prj_51','prod',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO secret_credentials (id, org_id, owner_project_id, name, secret_kind, aead_alg, nonce, ciphertext, bound_audience, key_fingerprint, created_at_ms, updated_at_ms) VALUES ('cred_51','org_51','prj_51','c1','API_KEY','AES-256-GCM',decode('0001','hex'),decode('0203','hex'),'aud','fp',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO agent_endpoints (id, org_id, project_id, agent_slug, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, data_region, agent_card_json, max_delegation_hops, status, created_at_ms, updated_at_ms) VALUES ('ep_51','org_51','prj_51','a1','https://example.com/a2a',false,'[]','cred_51','US','{}',5,'ACTIVE',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, created_at_ms, updated_at_ms) VALUES ('led_51','org_51','ORG','org_51','MONTHLY',0,100000,0,1700000000000,1700000000000)`)
	for _, state := range []string{"SUBMITTED", "TASK_STATE_WORKING"} {
		id := "task_" + state
		if _, err := super.ExecContext(ctx, `INSERT INTO a2a_tasks (id, org_id, project_id, env_id, agent_endpoint_id, caller_virtual_key_id, trace_root_id, hop_count, call_chain_ids_json, sub_budget_cap_micros, settled_cost_micros, state, created_at_ms, updated_at_ms)
			VALUES ($1,'org_51','prj_51','env_51','ep_51','vk_51','trace_51',1,'[]',0,0,$2,1700000000000,1700000000000)`, id, state); err != nil {
			t.Fatalf("a2a state %q must be accepted (RC9+TASK_STATE union): %v", state, err)
		}
	}
	if _, err := super.ExecContext(ctx, `INSERT INTO a2a_tasks (id, org_id, project_id, env_id, agent_endpoint_id, caller_virtual_key_id, trace_root_id, hop_count, call_chain_ids_json, sub_budget_cap_micros, settled_cost_micros, state, created_at_ms, updated_at_ms)
		VALUES ('task_bad','org_51','prj_51','env_51','ep_51','vk_51','trace_51',1,'[]',0,0,'BOGUS',1700000000000,1700000000000)`); err == nil {
		t.Fatalf("a2a state BOGUS must be rejected by widened CHECK")
	}

	tp0051Exec(t, ctx, super, `SET session_replication_role = origin`)
	sig := base64.StdEncoding.EncodeToString(make([]byte, 64))
	tp0051Exec(t, ctx, super, `INSERT INTO finops_period_seals (id, org_id, ledger_id, period_start_ms, period_end_ms, billing_timezone, receipt_jcs_json, receipt_jcs_sha256, ed25519_key_id, ed25519_sig_b64, sealed_by_principal_id, sealed_at_ms)
		VALUES ('seal_51','org_51','led_51',0,100000,'UTC','{}',$1,'key_51',$2,'prc_51',1700000000000)`, strings.Repeat("e", 64), sig)
	if _, err := super.ExecContext(ctx, `UPDATE finops_period_seals SET state = 'PERIOD_SEALED_GATEWAY_METERED' WHERE id = 'seal_51'`); err == nil ||
		!strings.Contains(err.Error(), "finops_period_seals_immutable") {
		t.Fatalf("finops_period_seals UPDATE must abort via immutability trigger, got %v", err)
	}
}

// TestTP0051LiveUpgradeBackfill proves the pre-0011 -> 0015 upgrade path
// with legacy rows: picos tuple backfills, RC9 a2a state preservation, and
// widened CHECK sets all hold on populated tables. Phase 1 applies
// 0001..0007 in SCHEMA public as the app role (RC9 runner shape, mirroring
// TestTP0050LiveLegacyPublicUpgrade), seeds pre-0008 rows, then the normal
// migrator Open applies 0008..0015.
func TestTP0051LiveUpgradeBackfill(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0051Bootstrap(t, ctx, adminDSN)
	legacyRole := fmt.Sprintf("tp0051_app_%d", time.Now().UnixNano()%100000000)
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, legacyRole))
	})
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE ROLE %s WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '%s'`, legacyRole, tp0050TestPassword)); err != nil {
		t.Fatalf("create legacy owner role: %v", err)
	}
	dbName := tp0050FreshDB(t, adminDB, legacyRole)
	appDSN := tp0050RoleDSN(t, adminDSN, dbName, legacyRole)

	pool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("app acquire: %v", err)
	}
	defer func() {
		conn.Release()
		pool.Close()
	}()
	entries, err := fs.ReadDir(postgresmigrations.FS, ".")
	if err != nil {
		t.Fatalf("read embed: %v", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasSuffix(name, ".sql") || name >= "0008_" {
			continue
		}
		raw, rerr := fs.ReadFile(postgresmigrations.FS, name)
		if rerr != nil {
			t.Fatalf("read %s: %v", name, rerr)
		}
		if _, err := conn.Conn().PgConn().Exec(ctx, string(raw)).ReadAll(); err != nil {
			t.Fatalf("legacy apply %s: %v", name, err)
		}
		sum := sha256Hex(raw)
		ver := parseVersion(t, name)
		short := strings.TrimSuffix(strings.TrimPrefix(name, fmt.Sprintf("%04d_", ver)), ".sql")
		ins := fmt.Sprintf(`INSERT INTO public.schema_migrations (version, name, checksum_sha256, dirty, applied_at_ms) VALUES (%d, '%s', '%s', false, 1700000000000) ON CONFLICT (version) DO NOTHING`, ver, short, sum)
		if _, err := conn.Conn().PgConn().Exec(ctx, ins).ReadAll(); err != nil {
			t.Fatalf("legacy ledger %s: %v", name, err)
		}
	}
	// Seed as superuser (replica mode bypasses FK/linked-row chains for the
	// legacy fixture; schema assertions run under normal rules post-upgrade).
	superDB, err := sql.Open("pgx", tp0051SuperDSN(t, adminDSN, dbName))
	if err != nil {
		t.Fatalf("seed super open: %v", err)
	}
	defer func() { _ = superDB.Close() }()
	seed := []string{
		`SET session_replication_role = replica`,
		`INSERT INTO public.organizations (id, slug, display_name, status, min_plugin_trust, require_four_eyes_approval, version, created_at_ms, updated_at_ms) VALUES ('org_52','tp0052','TP0052','ACTIVE','ANY_APPROVED',false,1,1700000000000,1700000000000)`,
		`INSERT INTO public.projects (id, org_id, slug, display_name, status, version, created_at_ms, updated_at_ms) VALUES ('prj_52','org_52','tp0052','P','ACTIVE',1,1700000000000,1700000000000)`,
		`INSERT INTO public.environments (id, org_id, project_id, slug, created_at_ms, updated_at_ms) VALUES ('env_52','org_52','prj_52','prod',1700000000000,1700000000000)`,
		`INSERT INTO public.secret_credentials (id, org_id, owner_project_id, name, secret_kind, aead_alg, nonce, ciphertext, bound_audience, key_fingerprint, created_at_ms, updated_at_ms) VALUES ('cred_52','org_52','prj_52','c1','API_KEY','AES-256-GCM',decode('0001','hex'),decode('0203','hex'),'aud','fp',1700000000000,1700000000000)`,
		`INSERT INTO public.agent_endpoints (id, org_id, project_id, agent_slug, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, data_region, agent_card_json, max_delegation_hops, status, created_at_ms, updated_at_ms) VALUES ('ep_52','org_52','prj_52','a1','https://example.com/a2a',false,'[]','cred_52','US','{}',5,'ACTIVE',1700000000000,1700000000000)`,
		`INSERT INTO public.a2a_tasks (id, org_id, project_id, env_id, agent_endpoint_id, caller_virtual_key_id, trace_root_id, hop_count, call_chain_ids_json, sub_budget_cap_micros, settled_cost_micros, state, created_at_ms, updated_at_ms) VALUES ('task_52','org_52','prj_52','env_52','ep_52','vk_52','trace_52',1,'[]',42,9,'SUBMITTED',1700000000000,1700000000000)`,
		`INSERT INTO public.budget_reservations (id, request_id, org_id, project_id, env_id, virtual_key_id, state, hold_micros, lease_expires_at_ms, created_at_ms, updated_at_ms) VALUES ('res_52','req_52','org_52','prj_52','env_52','vk_52','RESERVED_HOLD',33,1700003600000,1700000000000,1700000000000)`,
		`INSERT INTO public.budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, reserved_hold_micros, settled_exact_micros, settled_estimated_micros, negative_carryover_micros, soft_alert_thresholds_pct_json, created_at_ms, updated_at_ms) VALUES ('led_52','org_52','ORG','org_52','MONTHLY',0,100000,5000000,7000,11,13,17,'[]',1700000000000,1700000000000)`,
		`SET session_replication_role = origin`,
	}
	for _, stmt := range seed {
		if _, err := superDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("legacy seed: %v\n%s", err, stmt[:min(60, len(stmt))])
		}
	}
	conn.Release()
	pool.Close()

	// Phase 2: normal Open() upgrade as the owning app role (mirrors
	// TestTP0050LiveLegacyPublicUpgrade); assertions run as superuser.
	st, err := postgres.Open(ctx, postgres.Options{DSN: appDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("Open (upgrade through 0015): %v", err)
	}
	defer func() { _ = st.Close() }()
	reader := tp0051SuperConn(t, ctx, adminDSN, dbName)

	var hardPicos, actualPicos string
	if err := reader.QueryRowContext(ctx, `SELECT hard_limit_picos::text, settled_actual_picos::text FROM budget_ledgers WHERE id='led_52'`).Scan(&hardPicos, &actualPicos); err != nil {
		t.Fatalf("read upgraded ledger: %v", err)
	}
	if hardPicos != "5000000000000" || actualPicos != "11000000" {
		t.Fatalf("ledger picos backfill = (%s, %s), want (5000000000000, 11000000)", hardPicos, actualPicos)
	}
	var holdPicos string
	if err := reader.QueryRowContext(ctx, `SELECT hold_picos::text FROM budget_reservations WHERE id='res_52'`).Scan(&holdPicos); err != nil {
		t.Fatalf("read upgraded reservation: %v", err)
	}
	if holdPicos != "33000000" {
		t.Fatalf("hold_picos backfill = %s, want 33000000", holdPicos)
	}
	var state, capPicos string
	if err := reader.QueryRowContext(ctx, `SELECT state, sub_budget_cap_picos::text FROM a2a_tasks WHERE id='task_52'`).Scan(&state, &capPicos); err != nil {
		t.Fatalf("read upgraded a2a task: %v", err)
	}
	if state != "SUBMITTED" || capPicos != "42000000" {
		t.Fatalf("a2a upgrade = (%s, %s), want (SUBMITTED, 42000000)", state, capPicos)
	}
	// Widened CHECK set: target-only secret_kind now accepted.
	super := tp0051SuperConn(t, ctx, adminDSN, dbName)
	tp0051Exec(t, ctx, super, `UPDATE secret_credentials SET secret_kind = 'WEBHOOK_HMAC' WHERE id = 'cred_52'`)
}

// TestTP0051LivePartitionChildGrants proves PartitionManager emits FORCE
// RLS plus exact zero-DELETE grants on monthly children.
func TestTP0051LivePartitionChildGrants(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0051Bootstrap(t, ctx, adminDSN)
	dbName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")
	migratorDSN := tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("OpenMigratorStore: %v", err)
	}
	defer func() { _ = migrator.Close() }()

	month := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	if err := migrator.Partitions().EnsureMonth(ctx, month); err != nil {
		t.Fatalf("EnsureMonth: %v", err)
	}
	for parent, dpDeleteWant := range map[string]bool{
		"usage_settlements":   false,
		"request_traces_meta": false,
		"audit_events":        false,
	} {
		child := parent + "_2026_11"
		var forced bool
		if err := migrator.DB().QueryRowContext(ctx,
			`SELECT relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='tanpopo' AND c.relname=$1`, child).Scan(&forced); err != nil {
			t.Fatalf("child %s force lookup: %v", child, err)
		}
		if !forced {
			t.Fatalf("child %s is not FORCE ROW LEVEL SECURITY", child)
		}
		var dpDelete, dpInsert, opsInsert bool
		if err := migrator.DB().QueryRowContext(ctx, `
			SELECT has_table_privilege('tanpopo_dp_app', 'tanpopo.`+child+`', 'DELETE'),
			       has_table_privilege('tanpopo_dp_app', 'tanpopo.`+child+`', 'INSERT'),
			       has_table_privilege('tanpopo_cp_ops_app', 'tanpopo.`+child+`', 'INSERT')`).
			Scan(&dpDelete, &dpInsert, &opsInsert); err != nil {
			t.Fatalf("child %s privilege lookup: %v", child, err)
		}
		if dpDelete != dpDeleteWant || !dpInsert {
			t.Fatalf("child %s dp_app privileges delete=%v insert=%v, want delete=%v insert=true", child, dpDelete, dpInsert, dpDeleteWant)
		}
		if parent == "audit_events" && !opsInsert {
			t.Fatalf("audit_events child must grant INSERT to cp_ops_app (RW_NO_DELETE)")
		}
		if parent != "audit_events" && opsInsert {
			t.Fatalf("%s child must grant cp_ops_app nothing (NONE)", parent)
		}
	}

	// Negative: dp_app cannot DELETE from a usage_settlements child.
	dpDB, err := sql.Open("pgx", tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_dp_app"))
	if err != nil {
		t.Fatalf("dp open: %v", err)
	}
	defer func() { _ = dpDB.Close() }()
	if _, err := dpDB.ExecContext(ctx, `DELETE FROM tanpopo.usage_settlements_2026_11 WHERE true`); err == nil {
		t.Fatalf("dp_app DELETE on usage_settlements child must be denied (zero-DELETE)")
	}
}

// TestTP0051LiveDerivationTriggersOriginWrites pins HIGH-1/MEDIUM-3 from the
// Security Auditor review of 696be4a6: post-migration writes in ORIGIN mode
// (triggers enabled) on every derived table must derive *_picos from
// NEW.*_micros + NEW.*_pico_rem, and a tenant session spoofing the operator
// GUC must not widen config_changelog visibility.
func TestTP0051LiveDerivationTriggersOriginWrites(t *testing.T) {
	adminDSN, ok := tp0050AdminDSN(t)
	if !ok {
		return
	}
	ctx := context.Background()
	adminDB := tp0051Bootstrap(t, ctx, adminDSN)
	dbName := tp0050FreshDB(t, adminDB, "tanpopo_migrator")
	migratorDSN := tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_migrator")
	migrator, err := postgres.OpenMigratorStore(ctx, postgres.Options{DSN: migratorDSN, SkipMigrate: false, PartitionLookaheadMonths: -1})
	if err != nil {
		t.Fatalf("OpenMigratorStore: %v", err)
	}
	defer func() { _ = migrator.Close() }()

	super := tp0051SuperConn(t, ctx, adminDSN, dbName)
	// Seed FK parents under replica (fixture plumbing only); every write
	// under test below runs in ORIGIN mode with triggers live.
	tp0051Exec(t, ctx, super, `SET session_replication_role = replica`)
	tp0051Exec(t, ctx, super, `INSERT INTO organizations (id, slug, display_name, witness_org_digest, created_at_ms, updated_at_ms) VALUES ('org_53','tp0053','TP0053','hmac-sha256:`+strings.Repeat("a", 64)+`',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO organizations (id, slug, display_name, witness_org_digest, created_at_ms, updated_at_ms) VALUES ('org_54','tp0054','TP0054','hmac-sha256:`+strings.Repeat("b", 64)+`',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO projects (id, org_id, slug, display_name, witness_project_digest, created_at_ms, updated_at_ms) VALUES ('prj_53','org_53','tp0053','P','hmac-sha256:`+strings.Repeat("c", 64)+`',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO environments (id, org_id, project_id, slug, created_at_ms, updated_at_ms) VALUES ('env_53','org_53','prj_53','prod',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO virtual_keys (id, org_id, project_id, env_id, name, key_prefix, last_four, active_key_hash, state, created_at_ms, updated_at_ms) VALUES ('vk_53','org_53','prj_53','env_53','k1','vk_tp_prod_','1234',decode('aabb','hex'),'CREATED_ACTIVE',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO secret_credentials (id, org_id, owner_project_id, name, secret_kind, aead_alg, nonce, ciphertext, bound_audience, key_fingerprint, created_at_ms, updated_at_ms) VALUES ('cred_53','org_53','prj_53','c1','API_KEY','AES-256-GCM',decode('0001','hex'),decode('0203','hex'),'aud','fp',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO agent_endpoints (id, org_id, project_id, agent_slug, endpoint_url, allow_private_ip, allowed_cidrs_json, credential_id, data_region, agent_card_json, max_delegation_hops, status, created_at_ms, updated_at_ms) VALUES ('ep_53','org_53','prj_53','a1','https://example.com/a2a',false,'[]','cred_53','US','{}',5,'ACTIVE',1700000000000,1700000000000)`)
	tp0051Exec(t, ctx, super, `SET session_replication_role = origin`)

	assertPicos := func(query, want string) {
		t.Helper()
		var got string
		if err := super.QueryRowContext(ctx, query).Scan(&got); err != nil {
			t.Fatalf("read derived picos (%s): %v", query, err)
		}
		if got != want {
			t.Fatalf("derived picos = %s, want %s (%s)", got, want, query)
		}
	}

	// budget_ledgers: micros-only insert derives; rem survives; update re-derives.
	tp0051Exec(t, ctx, super, `INSERT INTO budget_ledgers (id, org_id, scope_type, scope_id, period_kind, period_start_ms, period_end_ms, hard_limit_micros, hard_limit_pico_rem, created_at_ms, updated_at_ms) VALUES ('led_53','org_53','ORG','org_53','MONTHLY',0,100000,5,7,1700000000000,1700000000000)`)
	assertPicos(`SELECT hard_limit_picos::text FROM budget_ledgers WHERE id='led_53'`, "5000007")
	tp0051Exec(t, ctx, super, `UPDATE budget_ledgers SET hard_limit_micros = 6 WHERE id='led_53'`)
	assertPicos(`SELECT hard_limit_picos::text FROM budget_ledgers WHERE id='led_53'`, "6000007")

	// budget_reservations + budget_reservation_ledgers.
	tp0051Exec(t, ctx, super, `INSERT INTO budget_reservations (id, request_id, org_id, project_id, env_id, virtual_key_id, state, hold_micros, hold_pico_rem, lease_expires_at_ms, created_at_ms, updated_at_ms) VALUES ('res_53','req_53','org_53','prj_53','env_53','vk_53','RESERVATION_HELD',3,2,1700003600000,1700000000000,1700000000000)`)
	assertPicos(`SELECT hold_picos::text FROM budget_reservations WHERE id='res_53'`, "3000002")
	tp0051Exec(t, ctx, super, `INSERT INTO budget_reservation_ledgers (org_id, reservation_id, ledger_id, held_micros, held_pico_rem) VALUES ('org_53','res_53','led_53',4,1)`)
	assertPicos(`SELECT held_picos::text FROM budget_reservation_ledgers WHERE reservation_id='res_53'`, "4000001")

	// usage_settlements (partitioned parent; default/month partition routing).
	tp0051Exec(t, ctx, super, `INSERT INTO usage_settlements (id, settled_at_ms, request_id, reservation_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_micros, total_cost_pico_rem) VALUES ('set_53',1796169600000,'req_53','res_53','org_53','prj_53','env_53','vk_53','PROVIDER','COMMERCIAL_API','EXACT',9,3)`)
	assertPicos(`SELECT total_cost_picos::text FROM usage_settlements WHERE id='set_53'`, "9000003")

	// usage_rollups_hourly.
	tp0051Exec(t, ctx, super, `INSERT INTO usage_rollups_hourly (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms, exact_micro_usd, exact_pico_rem, updated_at_ms) VALUES ('org_53','prj_53','env_53','vk_53','accept-chat',1796169600000,2,5,1700000000000)`)
	assertPicos(`SELECT exact_picos::text FROM usage_rollups_hourly WHERE org_id='org_53'`, "2000005")

	// valkey_hold_checkpoints.
	tp0051Exec(t, ctx, super, `INSERT INTO valkey_hold_checkpoints (org_id, ledger_id, node_id, active_hold_micro_usd, active_hold_pico_rem, updated_at_ms) VALUES ('org_53','led_53','node_1',8,4,1700000000000)`)
	assertPicos(`SELECT active_hold_picos::text FROM valkey_hold_checkpoints WHERE ledger_id='led_53'`, "8000004")

	// a2a_tasks: micros+rem insert derives both picos columns.
	tp0051Exec(t, ctx, super, `INSERT INTO a2a_tasks (id, org_id, project_id, env_id, agent_endpoint_id, caller_virtual_key_id, trace_root_id, hop_count, call_chain_ids_json, sub_budget_cap_micros, sub_budget_cap_pico_rem, settled_cost_micros, state, created_at_ms, updated_at_ms) VALUES ('task_53','org_53','prj_53','env_53','ep_53','vk_53','trace_53',1,'[]',42,6,0,'SUBMITTED',1700000000000,1700000000000)`)
	assertPicos(`SELECT sub_budget_cap_picos::text FROM a2a_tasks WHERE id='task_53'`, "42000006")

	// MEDIUM-3: tenant session spoofing the operator GUC must not see other
	// orgs' config_changelog rows (per-role policy applicability).
	tp0051Exec(t, ctx, super, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES ('org_53','policy','pol_a','UPSERT',false,1700000000000)`)
	tp0051Exec(t, ctx, super, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) VALUES ('org_54','policy','pol_b','UPSERT',false,1700000000000)`)
	tenantDB, err := sql.Open("pgx", tp0050RoleDSN(t, adminDSN, dbName, "tanpopo_cp_tenant_app"))
	if err != nil {
		t.Fatalf("tenant open: %v", err)
	}
	defer func() { _ = tenantDB.Close() }()
	tconn, err := tenantDB.Conn(ctx)
	if err != nil {
		t.Fatalf("tenant conn: %v", err)
	}
	defer func() { _ = tconn.Close() }()
	if _, err := tconn.ExecContext(ctx, `SELECT set_config('app.current_org_id', 'org_53', false), set_config('app.is_instance_operator', 'true', false)`); err != nil {
		t.Fatalf("tenant spoof GUCs: %v", err)
	}
	// Without the operator fence (session GUC spoof cleared), the tenant
	// session must still be fenced to its own org by the role policy.
	if _, err := tconn.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'false', false)`); err != nil {
		t.Fatalf("tenant clear fence: %v", err)
	}
	var otherOrgRows int
	if err := tconn.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.config_changelog WHERE org_id='org_54'`).Scan(&otherOrgRows); err != nil {
		t.Fatalf("tenant config_changelog count: %v", err)
	}
	if otherOrgRows != 0 {
		t.Fatalf("tenant session without operator fence leaked %d rows of org_54 (per-role fence broken)", otherOrgRows)
	}
	// With the operator fence set (the app-asserted WithOperatorTx path
	// tenancy writes run under, incl. CreateOrganization on the tenant
	// pool), cross-org visibility is the documented RC9 fence semantics.
	if _, err := tconn.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'true', false)`); err != nil {
		t.Fatalf("tenant set fence: %v", err)
	}
	if err := tconn.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.config_changelog WHERE org_id='org_54'`).Scan(&otherOrgRows); err != nil {
		t.Fatalf("tenant fenced config_changelog count: %v", err)
	}
	if otherOrgRows != 1 {
		t.Fatalf("operator-fenced tenant session must see org_54 row (documented fence semantics), got %d", otherOrgRows)
	}
	var ownRows int
	if err := tconn.QueryRowContext(ctx, `SELECT count(*) FROM tanpopo.config_changelog WHERE org_id='org_53'`).Scan(&ownRows); err != nil {
		t.Fatalf("tenant config_changelog own count: %v", err)
	}
	if ownRows < 1 {
		t.Fatalf("tenant must still see own-org changelog rows, got %d", ownRows)
	}
}
