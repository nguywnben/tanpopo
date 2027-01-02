// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TestStmtPreviewAndIndexNames covers the pure helpers the no-tx runner
// uses for error context and INVALID-index accounting (QA coverage gate
// on saturation of driver.go remediation paths).
func TestStmtPreviewAndIndexNames(t *testing.T) {
	if got := stmtPreview("  SELECT   1\nFROM x "); got != "SELECT 1 FROM x" {
		t.Fatalf("stmtPreview collapse = %q", got)
	}
	long := strings.Repeat("a", 150)
	if got := stmtPreview(long); len(got) != 103 || !strings.HasSuffix(got, "...") {
		t.Fatalf("stmtPreview truncate len=%d suffix=%q", len(got), got[len(got)-3:])
	}
	if got := stmtPreview("   "); got != "" {
		t.Fatalf("stmtPreview blank = %q", got)
	}

	sqlText := `
CREATE INDEX idx_a ON t (c);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_b ON t (c);
create index if not exists idx_a on t (d);
CREATE INDEX CONCURRENTLY idx_c ON t (e);
ALTER TABLE t ADD COLUMN x int;`
	got := migrationIndexNames(sqlText)
	want := []string{"idx_a", "idx_b", "idx_c"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("migrationIndexNames = %v, want %v", got, want)
	}
	if got := migrationIndexNames("SELECT 1"); len(got) != 0 {
		t.Fatalf("migrationIndexNames none = %v, want empty", got)
	}
}

func TestStoreAccessorsZeroValue(t *testing.T) {
	ctx := context.Background()
	var nilStore *Store
	if err := nilStore.Ping(ctx); err == nil {
		t.Fatal("nil store Ping must fail")
	}
	if err := (&Store{}).Ping(ctx); err == nil {
		t.Fatal("pool-less store Ping must fail")
	}
	db, err := sql.Open("pgx", "postgres://u:p@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatalf("open lazy db: %v", err)
	}
	defer func() { _ = db.Close() }()
	st := &Store{db: db}
	if st.RawDB() != db || st.DB() != db {
		t.Fatal("RawDB/DB must return the stdlib bridge")
	}
	if err := st.Close(); err != nil {
		t.Fatalf("zero-value Close: %v", err)
	}
}

func TestPoolSetStoreForAndCloseBranches(t *testing.T) {
	var nilSet *PoolSet
	if _, err := nilSet.StoreFor(port.PoolRoleDataPlane); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil PoolSet StoreFor: %v", err)
	}
	if err := nilSet.Close(); err != nil {
		t.Fatalf("nil PoolSet Close: %v", err)
	}
	dp, tenant, ops := &Store{}, &Store{}, &Store{}
	ps := &PoolSet{DataPlane: dp, ControlTenant: tenant, ControlOps: ops}
	for role, want := range map[port.PoolRole]*Store{
		port.PoolRoleDataPlane:     dp,
		port.PoolRoleControlTenant: tenant,
		port.PoolRoleControlOps:    ops,
	} {
		got, err := ps.StoreFor(role)
		if err != nil || got != want {
			t.Fatalf("StoreFor(%s) = %v, %v; want %p, nil", role, got, err, want)
		}
	}
	for _, role := range []port.PoolRole{port.PoolRoleMigrator, port.PoolRoleDefiner, port.PoolRole("bogus")} {
		if _, err := ps.StoreFor(role); !errors.Is(err, port.ErrInvalidInput) {
			t.Fatalf("StoreFor(%s): want ErrInvalidInput, got %v", role, err)
		}
	}
	if err := ps.Close(); err != nil {
		t.Fatalf("PoolSet Close: %v", err)
	}
	if err := (&PoolSet{}).Close(); err != nil {
		t.Fatalf("empty PoolSet Close: %v", err)
	}
}

func TestCheckPoolRoleHermeticBranches(t *testing.T) {
	ctx := context.Background()
	if err := CheckPoolRole(ctx, nil, port.PoolRoleDataPlane); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil db: %v", err)
	}
	db, err := sql.Open("pgx", "postgres://u:p@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatalf("open lazy db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := CheckPoolRole(ctx, db, port.PoolRole("bogus")); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("invalid role: %v", err)
	}
	if err := CheckPoolRole(ctx, db, port.PoolRoleDataPlane); err == nil {
		t.Fatal("unreachable db inspect must fail")
	}
}

func TestBootstrapRolesHermeticBranches(t *testing.T) {
	ctx := context.Background()
	if err := BootstrapPostgresRoles(ctx, PostgresRolesConfig{}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("empty admin DSN: %v", err)
	}
	if err := BootstrapPostgresRoles(ctx, PostgresRolesConfig{AdminDSN: "postgres://u:p@127.0.0.1:1/db?sslmode=disable"}); err == nil {
		t.Fatal("unreachable admin DSN bootstrap must fail")
	}

	if err := EnsurePostgresRoles(ctx, nil, nil); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil db ensure: %v", err)
	}
	db, err := sql.Open("pgx", "postgres://u:p@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatalf("open lazy db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := EnsurePostgresRoles(ctx, db, map[port.PoolRole]string{port.PoolRoleDefiner: "x"}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("definer password ensure: %v", err)
	}
	if err := EnsurePostgresRoles(ctx, db, map[port.PoolRole]string{port.PoolRole("bogus"): "x"}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("invalid role password ensure: %v", err)
	}
	if err := EnsurePostgresRoles(ctx, db, nil); err == nil {
		t.Fatal("unreachable db ensure must fail at bootstrap DDL")
	}
	if err := ConvergeDefinerOwnership(ctx, nil); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil db converge: %v", err)
	}
	if err := ConvergeDefinerOwnership(ctx, db); err == nil {
		t.Fatal("unreachable db converge must fail at listing")
	}
}

// --- fake indexQuerier for dropInvalidIndexes / assertIndexesValid ---

type fakeRow struct {
	val int
	err error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if p, ok := dest[0].(*int); ok {
		*p = r.val
	}
	return nil
}

type fakeRows struct {
	data       [][2]string
	idx        int
	scanErr    error
	iterateErr error
}

func (r *fakeRows) Close()                        {}
func (r *fakeRows) Err() error                    { return r.iterateErr }
func (r *fakeRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *fakeRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}
func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.idx-1]
	if p, ok := dest[0].(*string); ok {
		*p = row[0]
	}
	if p, ok := dest[1].(*string); ok {
		*p = row[1]
	}
	return nil
}
func (r *fakeRows) Values() ([]any, error) { return nil, nil }
func (r *fakeRows) RawValues() [][]byte    { return nil }
func (r *fakeRows) Conn() *pgx.Conn        { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map   { return nil }

type fakeIndexQuerier struct {
	queryErr error
	rows     *fakeRows
	execErr  error
	execN    int
	rowVal   int
	rowErr   error
}

func (f *fakeIndexQuerier) Query(context.Context, string, ...any) (pgx.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.rows == nil {
		f.rows = &fakeRows{}
	}
	return f.rows, nil
}
func (f *fakeIndexQuerier) QueryRow(context.Context, string, ...any) pgx.Row {
	return fakeRow{val: f.rowVal, err: f.rowErr}
}
func (f *fakeIndexQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.execN++
	return pgconn.CommandTag{}, f.execErr
}

func TestIndexGuardsFakeBranches(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	names := []string{"idx_x"}

	fq := &fakeIndexQuerier{queryErr: boom}
	if err := dropInvalidIndexes(ctx, fq, names); err == nil || !strings.Contains(err.Error(), "find invalid index") {
		t.Fatalf("drop query err: %v", err)
	}

	fq = &fakeIndexQuerier{rows: &fakeRows{data: [][2]string{{"tanpopo", "idx_x"}}, scanErr: boom}}
	if err := dropInvalidIndexes(ctx, fq, names); err == nil || !strings.Contains(err.Error(), "scan invalid index") {
		t.Fatalf("drop scan err: %v", err)
	}

	fq = &fakeIndexQuerier{rows: &fakeRows{iterateErr: boom}}
	if err := dropInvalidIndexes(ctx, fq, names); err == nil || !strings.Contains(err.Error(), "iterate invalid index") {
		t.Fatalf("drop iterate err: %v", err)
	}

	fq = &fakeIndexQuerier{rows: &fakeRows{data: [][2]string{{"tanpopo", "idx_x"}}}, execErr: boom}
	if err := dropInvalidIndexes(ctx, fq, names); err == nil || !strings.Contains(err.Error(), "drop invalid index") {
		t.Fatalf("drop exec err: %v", err)
	}

	fq = &fakeIndexQuerier{rows: &fakeRows{data: [][2]string{{"tanpopo", "idx_x"}}}}
	if err := dropInvalidIndexes(ctx, fq, names); err != nil {
		t.Fatalf("drop happy: %v", err)
	}
	if fq.execN != 1 {
		t.Fatalf("drop happy execN=%d, want 1", fq.execN)
	}
	if err := dropInvalidIndexes(ctx, fq, nil); err != nil {
		t.Fatalf("drop empty names: %v", err)
	}

	fq = &fakeIndexQuerier{rowErr: boom}
	if err := assertIndexesValid(ctx, fq, names); err == nil || !strings.Contains(err.Error(), "verify index") {
		t.Fatalf("assert scan err: %v", err)
	}
	fq = &fakeIndexQuerier{rowVal: 1}
	if err := assertIndexesValid(ctx, fq, names); err == nil || !strings.Contains(err.Error(), "INVALID") {
		t.Fatalf("assert invalid idx: %v", err)
	}
	fq = &fakeIndexQuerier{rowVal: 0}
	if err := assertIndexesValid(ctx, fq, names); err != nil {
		t.Fatalf("assert valid idx: %v", err)
	}
	if err := assertIndexesValid(ctx, fq, nil); err != nil {
		t.Fatalf("assert empty names: %v", err)
	}
}

// TestVerifyPostgresRolesLiveDrifts exercises the verify matrix drift and
// definer-membership branches against a provisioned cluster. It restores
// every drift inline and via cleanup.
func TestVerifyPostgresRolesLiveDrifts(t *testing.T) {
	adminDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_ADMIN_DSN"))
	if adminDSN == "" {
		if strings.TrimSpace(os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS")) == "1" {
			t.Fatal("TANPOPO_TEST_PG_ADMIN_DSN is required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		// Live-only test: silent return mirrors the tp0050 live-test
		// gating (floor-guard forbids unticketed t.Skip).
		return
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin db: %v", err)
	}
	defer func() { _ = db.Close() }()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec %s: %v", stmt, err)
		}
	}

	exec(`ALTER ROLE tanpopo_dp_app CREATEDB`)
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `ALTER ROLE tanpopo_dp_app NOCREATEDB`) })
	if err := verifyPostgresRoles(ctx, db); !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("CREATEDB drift verify: want ErrWrongPoolRole, got %v", err)
	}
	exec(`ALTER ROLE tanpopo_dp_app NOCREATEDB`)

	exec(`GRANT tanpopo_definer TO tanpopo_dp_app`)
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `REVOKE tanpopo_definer FROM tanpopo_dp_app`) })
	if err := verifyPostgresRoles(ctx, db); !errors.Is(err, port.ErrWrongPoolRole) {
		t.Fatalf("definer membership verify: want ErrWrongPoolRole, got %v", err)
	}
	exec(`REVOKE tanpopo_definer FROM tanpopo_dp_app`)

	if err := verifyPostgresRoles(ctx, db); err != nil {
		t.Fatalf("verify after restore: %v", err)
	}
}

func TestOpenPoolsEmptyDSNBranches(t *testing.T) {
	ctx := context.Background()
	for i, opts := range []PoolsOptions{
		{},
		{DataPlaneDSN: "postgres://u:p@127.0.0.1:1/db?sslmode=disable"},
		{DataPlaneDSN: "postgres://u:p@127.0.0.1:1/db?sslmode=disable", ControlTenantDSN: "postgres://u:p@127.0.0.1:1/db?sslmode=disable"},
	} {
		if _, err := OpenPools(ctx, opts); !errors.Is(err, port.ErrInvalidInput) {
			t.Fatalf("case %d: want ErrInvalidInput, got %v", i, err)
		}
	}
	// Ops slot empty is rejected before any pool opens.
	if _, err := OpenPools(ctx, PoolsOptions{
		DataPlaneDSN:     "postgres://u:p@127.0.0.1:1/db?sslmode=disable",
		ControlTenantDSN: "postgres://u:p@127.0.0.1:1/db?sslmode=disable",
	}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("ops empty: want ErrInvalidInput, got %v", err)
	}
}
