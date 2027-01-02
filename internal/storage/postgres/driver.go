// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package postgres implements the PostgreSQL 16+ dual-mode persistence backend
// using pgx/v5 with pgxpool connection pooling, cluster-safe advisory-locked
// migrations, non-privileged role enforcement, per-transaction FORCE RLS org
// scoping, and monthly RANGE partition lifecycle management (TP-IMP-0039).
package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	postgresmigrations "github.com/nguywnben/tanpopo/db/migrations/postgres"
	"github.com/nguywnben/tanpopo/internal/storage/migrate"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const pgMigrationLockKey int64 = 6075498448399230769 // "TPPGMIG1"

var (
	migrationFileRe    = regexp.MustCompile(`^(\d+)_([A-Za-z0-9_]+)\.sql$`)
	kwPasswordRedacRe  = regexp.MustCompile(`(?i)(\b(?:ssl)?password\s*=\s*)('(?:\\'|[^'])*'|[^\s']+)`)
	urlUserinfoRedacRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^:/@\s]+:)[^\s]+(@[^/@\s]+)`)
	urlQueryPassRe     = regexp.MustCompile(`(?i)([?&](?:ssl)?password=)[^&\s#]*`)
)

// Options configures a PostgreSQL 16+ Store instance.
type Options struct {
	DSN                      string
	NowMs                    func() int64
	AuditSink                port.AuditSink
	MaxConns                 int32
	MinConns                 int32
	SkipMigrate              bool
	PartitionLookaheadMonths int           // 0 defaults to 3 months; < 0 disables lookahead during Open
	PartitionRefreshInterval time.Duration // Optional background EnsureLookahead interval (defaults to 6h when lookahead > 0 && !SkipMigrate; < 0 disables)
}

// Store implements port.Store over PostgreSQL 16+ via pgxpool + stdlib *sql.DB.
type Store struct {
	pool        *pgxpool.Pool
	db          *sql.DB
	nowMs       func() int64
	auditMu     sync.RWMutex
	auditSink   port.AuditSink
	partitions  *PartitionManager
	maintCancel context.CancelFunc
	maintWG     sync.WaitGroup

	closeOnce sync.Once
}

// Open connects to PostgreSQL using pgxpool, verifies the authenticated role has
// neither SUPERUSER nor BYPASSRLS, runs embedded migrations under a PostgreSQL
// advisory lock, and ensures current + 3-month lookahead RANGE partitions exist.
func Open(ctx context.Context, opts Options) (*Store, error) {
	if strings.TrimSpace(opts.DSN) == "" {
		return nil, fmt.Errorf("%w: empty PostgreSQL DSN", port.ErrInvalidInput)
	}
	if opts.AuditSink != nil {
		if _, ok := opts.AuditSink.(port.TxAuditSink); !ok {
			return nil, fmt.Errorf("%w: AuditSink must implement port.TxAuditSink", port.ErrInvalidInput)
		}
	}
	nowFn := opts.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}

	cfg, err := pgxpool.ParseConfig(opts.DSN)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse DSN (%s): %s", RedactDSN(opts.DSN), RedactDSN(err.Error()))
	}
	if opts.MaxConns > 0 {
		cfg.MaxConns = opts.MaxConns
	} else if cfg.MaxConns <= 0 {
		cfg.MaxConns = 16
	}
	// Pin the application search_path to SCHEMA tanpopo (TP-IMP-0050 Step 1
	// upgrade) unless the DSN already selects one (isolated test schemas,
	// explicit operator configuration). pg_catalog stays second so operator
	// functions remain resolvable without qualifying every call site.
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	if _, ok := cfg.ConnConfig.RuntimeParams["search_path"]; !ok {
		cfg.ConnConfig.RuntimeParams["search_path"] = "tanpopo, pg_catalog"
	}
	if opts.MinConns >= 0 {
		cfg.MinConns = opts.MinConns
	}
	if cfg.MinConns > cfg.MaxConns {
		cfg.MinConns = cfg.MaxConns
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: connect (%s): %w", RedactDSN(opts.DSN), err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping (%s): %w", RedactDSN(opts.DSN), err)
	}

	db := stdlib.OpenDBFromPool(pool)

	if err := CheckNonPrivilegedRole(ctx, db); err != nil {
		_ = db.Close()
		pool.Close()
		return nil, err
	}

	if !opts.SkipMigrate {
		if err := RunMigrations(ctx, pool, nowFn); err != nil {
			_ = db.Close()
			pool.Close()
			return nil, err
		}
	}

	pm := NewPartitionManager(db)
	lookahead := opts.PartitionLookaheadMonths
	if lookahead == 0 {
		lookahead = 3
	}
	if lookahead > 0 {
		ref := time.UnixMilli(nowFn()).UTC()
		if err := pm.EnsureLookahead(ctx, ref, lookahead); err != nil {
			_ = db.Close()
			pool.Close()
			return nil, fmt.Errorf("postgres: ensure lookahead partitions: %w", err)
		}
	}

	st := &Store{
		pool:       pool,
		db:         db,
		nowMs:      nowFn,
		auditSink:  opts.AuditSink,
		partitions: pm,
	}
	refreshInterval := opts.PartitionRefreshInterval
	if refreshInterval == 0 && !opts.SkipMigrate && lookahead > 0 {
		refreshInterval = 6 * time.Hour
	}
	if refreshInterval > 0 && lookahead > 0 {
		mctx, cancel := context.WithCancel(context.Background())
		st.maintCancel = cancel
		st.maintWG.Add(1)
		go func() {
			defer st.maintWG.Done()
			ticker := time.NewTicker(refreshInterval)
			defer ticker.Stop()
			for {
				select {
				case <-mctx.Done():
					return
				case <-ticker.C:
					runCtx, runCancel := context.WithTimeout(mctx, 15*time.Second)
					_ = pm.EnsureLookahead(runCtx, time.UnixMilli(nowFn()).UTC(), lookahead)
					runCancel()
				}
			}
		}()
	}
	return st, nil
}

// SetAuditSink attaches a fail-closed transactional AuditSink after store creation.
func (s *Store) SetAuditSink(sink port.AuditSink) error {
	if sink == nil {
		return fmt.Errorf("%w: non-nil port.TxAuditSink is required", port.ErrInvalidInput)
	}
	if _, ok := sink.(port.TxAuditSink); !ok {
		return fmt.Errorf("%w: AuditSink must implement port.TxAuditSink", port.ErrInvalidInput)
	}
	s.auditMu.Lock()
	s.auditSink = sink
	s.auditMu.Unlock()
	return nil
}

func (s *Store) getAuditSink() port.AuditSink {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	return s.auditSink
}

// RedactDSN strips credential material from URL or keyword/value PostgreSQL DSNs
// (including malformed URLs, query password/sslpassword, and escaped quotes)
// before emitting diagnostics or wrapped errors.
func RedactDSN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil {
			if u.User != nil {
				username := u.User.Username()
				if _, hasPass := u.User.Password(); hasPass {
					u.User = url.UserPassword(username, "***")
				}
			}
			if u.RawQuery != "" {
				u.RawQuery = urlQueryPassRe.ReplaceAllString(trimmed[strings.Index(trimmed, "?"):], "${1}***")
				u.RawQuery = strings.TrimPrefix(u.RawQuery, "?")
				if frag := strings.Index(u.RawQuery, "#"); frag >= 0 {
					u.RawQuery = u.RawQuery[:frag]
				}
			}
			return u.String()
		}
		redacted := urlUserinfoRedacRe.ReplaceAllString(trimmed, "${1}***${2}")
		redacted = urlQueryPassRe.ReplaceAllString(redacted, "${1}***")
		return kwPasswordRedacRe.ReplaceAllString(redacted, `${1}***`)
	}
	return kwPasswordRedacRe.ReplaceAllString(trimmed, `${1}***`)
}

// RowQuerier abstracts *sql.DB, *sql.Tx, or *sql.Conn for CheckNonPrivilegedRole.
type RowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// CheckNonPrivilegedRole verifies that the active PostgreSQL role is neither
// SUPERUSER nor BYPASSRLS so ENGINE-level FORCE ROW LEVEL SECURITY cannot be bypassed.
func CheckNonPrivilegedRole(ctx context.Context, q RowQuerier) error {
	if q == nil {
		return fmt.Errorf("%w: nil PostgreSQL query handle", port.ErrInvalidInput)
	}
	var (
		roleName       string
		rolSuper       bool
		rolBypassRLS   bool
		isSuperSetting string
	)
	const query = `
		SELECT
			current_user,
			r.rolsuper,
			r.rolbypassrls,
			COALESCE(current_setting('is_superuser', true), 'off')
		FROM pg_roles r
		WHERE r.rolname = current_user
	`
	if err := q.QueryRowContext(ctx, query).Scan(&roleName, &rolSuper, &rolBypassRLS, &isSuperSetting); err != nil {
		return fmt.Errorf("postgres: inspect current_user privileges: %w", err)
	}
	if rolSuper || rolBypassRLS || strings.EqualFold(isSuperSetting, "on") {
		return fmt.Errorf(
			"%w: authenticated role %q has rolsuper=%t rolbypassrls=%t is_superuser=%s",
			port.ErrPrivilegedRole, roleName, rolSuper, rolBypassRLS, isSuperSetting,
		)
	}
	return nil
}

type pgMigration struct {
	Version  int64
	Name     string
	SQL      string
	Checksum string
	// NoTx reports whether the file declared "-- tanpopo:no-tx" (TP-IMP-0050):
	// it executes outside a transaction so CREATE INDEX CONCURRENTLY works.
	NoTx bool
}

// RunMigrations applies all embedded PostgreSQL DDL migrations atomically under
// pg_advisory_lock so concurrent cluster startups serialize cleanly (FMEA-06).
func RunMigrations(ctx context.Context, pool *pgxpool.Pool, nowMs func() int64) error {
	if pool == nil {
		return fmt.Errorf("%w: nil pgxpool", port.ErrInvalidInput)
	}
	if nowMs == nil {
		nowMs = func() int64 { return time.Now().UTC().UnixMilli() }
	}

	migrations, err := loadEmbeddedMigrations()
	if err != nil {
		return err
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("postgres: acquire migration connection: %w", err)
	}
	defer func() {
		// Session state set mid-file (check_function_bodies=off, legacy
		// search_path switches) must not persist on the released backend.
		resetCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(resetCtx, "RESET ALL")
		conn.Release()
	}()

	// Poll with pg_try_advisory_lock instead of one blocking
	// pg_advisory_lock call: CREATE INDEX CONCURRENTLY (TP-IMP-0050 0008)
	// waits for every pre-existing snapshot, so waiters parked inside a
	// single long-running SELECT would deadlock against the index build
	// (FMEA-06 concurrent cluster Open). Short try-lock polls hold snapshots
	// only transiently, letting concurrent builds proceed between polls.
	for {
		var acquired bool
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", pgMigrationLockKey).Scan(&acquired); err != nil {
			return fmt.Errorf("postgres: acquire migration advisory lock: %w", err)
		}
		if acquired {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("postgres: acquire migration advisory lock: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", pgMigrationLockKey)
	}()

	// Ensure SCHEMA tanpopo exists before the ledger DDL resolves through a
	// pinned search_path (TP-IMP-0050). No-op when present; in isolated test
	// schemas the shared tanpopo schema is simply ensured alongside.
	if _, err := conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS tanpopo`); err != nil {
		return fmt.Errorf("postgres: ensure schema tanpopo: %w", err)
	}

	// Legacy-upgrade continuity: a pre-TP-IMP-0050 database has its ledger in
	// SCHEMA public. When this connection's search_path is pinned to tanpopo
	// (the Open default) and only the public ledger exists, run the migration
	// session against public so applied versions 1..7 are honoured; migration
	// 0008 then moves every object (ledger included) into tanpopo and sets
	// search_path=tanpopo for the remaining files. Isolated test schemas
	// (search_path=<test schema>) never trigger this switch.
	var searchPath string
	if err := conn.QueryRow(ctx, `SELECT COALESCE(current_setting('search_path', true), '')`).Scan(&searchPath); err != nil {
		return fmt.Errorf("postgres: read search_path: %w", err)
	}
	if first := strings.TrimSpace(strings.Split(searchPath, ",")[0]); strings.EqualFold(first, "tanpopo") {
		var legacyLedger, modernLedger sql.NullString
		if err := conn.QueryRow(ctx, `SELECT to_regclass('public.schema_migrations')::text, to_regclass('tanpopo.schema_migrations')::text`).Scan(&legacyLedger, &modernLedger); err != nil {
			return fmt.Errorf("postgres: detect legacy schema_migrations ledger: %w", err)
		}
		if legacyLedger.Valid && !modernLedger.Valid {
			if _, err := conn.Exec(ctx, `SET search_path = public, pg_catalog`); err != nil {
				return fmt.Errorf("postgres: switch migration search_path to legacy public: %w", err)
			}
		}
	}

	const createLedgerSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version         BIGINT PRIMARY KEY,
    name            VARCHAR(128) NOT NULL,
    checksum_sha256 CHAR(64) NOT NULL,
    dirty           BOOLEAN NOT NULL DEFAULT FALSE,
    applied_at_ms   BIGINT NOT NULL
)`
	if _, err := conn.Exec(ctx, createLedgerSQL); err != nil {
		return fmt.Errorf("postgres: ensure schema_migrations ledger: %w", err)
	}

	rows, err := conn.Query(ctx, `SELECT version, name, checksum_sha256, dirty FROM schema_migrations ORDER BY version ASC`)
	if err != nil {
		return fmt.Errorf("postgres: read schema_migrations: %w", err)
	}
	applied := make(map[int64]struct {
		name     string
		checksum string
		dirty    bool
	})
	for rows.Next() {
		var (
			ver      int64
			name     string
			checksum string
			dirty    bool
		)
		if err := rows.Scan(&ver, &name, &checksum, &dirty); err != nil {
			rows.Close()
			return fmt.Errorf("postgres: scan schema_migrations: %w", err)
		}
		if dirty {
			rows.Close()
			return fmt.Errorf("%w: migration %d (%s) is marked dirty", port.ErrDirtyMigration, ver, name)
		}
		applied[ver] = struct {
			name     string
			checksum string
			dirty    bool
		}{name: name, checksum: checksum, dirty: dirty}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("postgres: iterate schema_migrations: %w", err)
	}
	rows.Close()

	for _, mig := range migrations {
		if existing, ok := applied[mig.Version]; ok {
			if existing.checksum != mig.Checksum {
				return fmt.Errorf(
					"%w: checksum mismatch for version %d (%s): recorded=%s embedded=%s",
					port.ErrDirtyMigration, mig.Version, mig.Name, existing.checksum, mig.Checksum,
				)
			}
			continue
		}

		if mig.NoTx {
			// Execute outside a transaction (CREATE INDEX CONCURRENTLY in
			// TP-IMP-0050 Step 1), mirroring the SQLite runner's dirty-state
			// contract: pre-record dirty=TRUE so a mid-file crash fails
			// closed on the next run (ErrDirtyMigration) instead of retrying
			// blindly, and clear it only after every statement succeeds.
			if _, err := conn.Exec(
				ctx,
				`INSERT INTO schema_migrations (version, name, checksum_sha256, dirty, applied_at_ms)
				 VALUES ($1, $2, $3, TRUE, $4)
				 ON CONFLICT (version) DO NOTHING`,
				mig.Version, mig.Name, mig.Checksum, nowMs(),
			); err != nil {
				return fmt.Errorf("postgres: record migration %04d_%s dirty (no-tx): %w", mig.Version, mig.Name, err)
			}
			// A previously killed CONCURRENTLY build can leave an INVALID
			// index whose name would make CREATE INDEX IF NOT EXISTS skip
			// the rebuild forever. Drop same-name invalid indexes first,
			// then assert none remain invalid after execution.
			indexNames := migrationIndexNames(mig.SQL)
			if err := dropInvalidIndexes(ctx, conn, indexNames); err != nil {
				return fmt.Errorf("postgres: apply migration %04d_%s (no-tx): %w", mig.Version, mig.Name, err)
			}
			// Execute statement-by-statement in autocommit: a single simple-
			// protocol multi-statement string runs in an implicit transaction
			// block, which CREATE INDEX CONCURRENTLY rejects (SQLSTATE 25001).
			for i, stmt := range splitSQLStatements(mig.SQL) {
				// In an isolated custom schema (search_path=<test schema>),
				// a migration's SET search_path = tanpopo would strand later
				// unqualified statements (indexes) away from the tables that
				// 0001..0007 created in the test schema. Skip the switch there;
				// fresh (pinned tanpopo) and legacy (switched to public, then
				// moved by 0008) contexts execute it as written.
				if isTanpopoSearchPathSet(stmt) {
					skip, serr := customSearchPathSession(ctx, conn)
					if serr != nil {
						return fmt.Errorf("postgres: apply migration %04d_%s (no-tx) statement %d [%s]: %w", mig.Version, mig.Name, i+1, stmtPreview(stmt), serr)
					}
					if skip {
						continue
					}
				}
				if _, execErr := conn.Exec(ctx, stmt); execErr != nil {
					return fmt.Errorf("postgres: apply migration %04d_%s (no-tx) statement %d [%s]: %w", mig.Version, mig.Name, i+1, stmtPreview(stmt), execErr)
				}
			}
			if err := assertIndexesValid(ctx, conn, indexNames); err != nil {
				return fmt.Errorf("postgres: apply migration %04d_%s (no-tx): %w", mig.Version, mig.Name, err)
			}
			if _, err := conn.Exec(
				ctx,
				`UPDATE schema_migrations SET dirty = FALSE WHERE version = $1`,
				mig.Version,
			); err != nil {
				return fmt.Errorf("postgres: clear migration %04d_%s dirty (no-tx): %w", mig.Version, mig.Name, err)
			}
			continue
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("postgres: begin migration tx %d: %w", mig.Version, err)
		}
		_, execErr := tx.Conn().PgConn().Exec(ctx, mig.SQL).ReadAll()
		if execErr != nil {
			_ = tx.Rollback(context.Background())
			return fmt.Errorf("postgres: apply migration %04d_%s: %w", mig.Version, mig.Name, execErr)
		}
		if _, err := tx.Exec(
			ctx,
			`INSERT INTO schema_migrations (version, name, checksum_sha256, dirty, applied_at_ms)
			 VALUES ($1, $2, $3, FALSE, $4)
			 ON CONFLICT (version) DO NOTHING`,
			mig.Version, mig.Name, mig.Checksum, nowMs(),
		); err != nil {
			_ = tx.Rollback(context.Background())
			return fmt.Errorf("postgres: record migration %04d_%s: %w", mig.Version, mig.Name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("postgres: commit migration %04d_%s: %w", mig.Version, mig.Name, err)
		}
	}

	return nil
}

func loadEmbeddedMigrations() ([]pgMigration, error) {
	entries, err := fs.ReadDir(postgresmigrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("postgres: read embedded migrations: %w", err)
	}
	var out []pgMigration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		m := migrationFileRe.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("%w: invalid migration filename %q", port.ErrDirtyMigration, e.Name())
		}
		ver, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || ver <= 0 {
			return nil, fmt.Errorf("%w: invalid migration version in %q", port.ErrDirtyMigration, e.Name())
		}
		raw, err := fs.ReadFile(postgresmigrations.FS, e.Name())
		if err != nil {
			return nil, fmt.Errorf("postgres: read migration %q: %w", e.Name(), err)
		}
		normalized := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		noTx := false
		for _, line := range strings.Split(string(normalized), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == migrate.NoTxDirective {
				noTx = true
				continue
			}
			if strings.HasPrefix(trimmed, migrate.BackfillDirectivePrefix) {
				return nil, fmt.Errorf("%w: migration %s declares a Go backfill hook, which PostgreSQL migrations do not support (backfill in-kernel in SQL instead)", port.ErrInvalidInput, e.Name())
			}
		}
		sum := sha256.Sum256(normalized)
		out = append(out, pgMigration{
			Version:  ver,
			Name:     m[2],
			SQL:      string(normalized),
			Checksum: hex.EncodeToString(sum[:]),
			NoTx:     noTx,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Pool returns the underlying pgxpool.Pool.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// DB returns a database/sql *sql.DB backed by the Store's pgxpool.
func (s *Store) DB() *sql.DB { return s.db }

// RawDB returns the database/sql *sql.DB bridge for Store consumers expecting RawDB().
func (s *Store) RawDB() *sql.DB { return s.db }

// Partitions returns the monthly RANGE partition lifecycle manager.
func (s *Store) Partitions() *PartitionManager { return s.partitions }

// Ping verifies PostgreSQL connectivity.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return errors.New("postgres: store is closed")
	}
	return s.pool.Ping(ctx)
}

// Close stops background partition maintenance, releases the stdlib bridge, and closes pgxpool.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		if s.maintCancel != nil {
			s.maintCancel()
			s.maintWG.Wait()
		}
		if s.db != nil {
			closeErr = s.db.Close()
		}
		if s.pool != nil {
			s.pool.Close()
		}
	})
	return closeErr
}

// WithOrgTx executes fn inside a *sql.Tx pinned via SET LOCAL app.current_org_id.
func (s *Store) WithOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	if strings.TrimSpace(orgID) == "" {
		return fmt.Errorf("%w: org_id is required for RLS-scoped transaction", port.ErrInvalidInput)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.is_instance_operator', 'false', true), set_config('app.current_org_id', $1, true)`, orgID); err != nil {
		return fmt.Errorf("postgres: set app.current_org_id: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// WithOperatorTx executes fn inside a *sql.Tx pinned with app.is_instance_operator='true'.
func (s *Store) WithOperatorTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.current_org_id', '', true), set_config('app.is_instance_operator', 'true', true)`); err != nil {
		return fmt.Errorf("postgres: set app.is_instance_operator: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// splitSQLStatements splits a PostgreSQL script into top-level statements
// for autocommit execution (TP-IMP-0050 no-tx migrations). The scanner is
// aware of single-quoted strings (including E” escapes), line and (nested)
// block comments, and dollar-quoted bodies ($$...$$, $tag$...$tag$), while
// positional parameters ($1) are not mistaken for quote openers. Semicolons
// inside any quoted/comment region do not split. Returned statements keep
// their terminating semicolons; whitespace-only fragments are dropped.
func splitSQLStatements(script string) []string {
	var out []string
	start := 0
	i := 0
	n := len(script)
	for i < n {
		c := script[i]
		switch {
		case c == '\'':
			// Determine E'' escape-string mode: preceding E/e token.
			escape := false
			j := i - 1
			for j >= 0 && (script[j] == ' ' || script[j] == '\t' || script[j] == '\n') {
				j--
			}
			if j >= 0 && (script[j] == 'E' || script[j] == 'e') && (j == 0 || !isSQLIdentByte(script[j-1])) {
				escape = true
			}
			i++
			for i < n {
				if escape && script[i] == '\\' {
					i += 2
					continue
				}
				if script[i] == '\'' {
					if i+1 < n && script[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
		case c == '-' && i+1 < n && script[i+1] == '-':
			for i < n && script[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && script[i+1] == '*':
			depth := 0
			for i < n {
				if script[i] == '/' && i+1 < n && script[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if script[i] == '*' && i+1 < n && script[i+1] == '/' {
					depth--
					i += 2
					if depth == 0 {
						break
					}
					continue
				}
				i++
			}
		case c == '$':
			tag, ok := scanDollarTag(script, i)
			if !ok {
				i++
				continue
			}
			end := strings.Index(script[i+len(tag):], tag)
			if end < 0 {
				i = n
				break
			}
			i += len(tag) + end + len(tag)
		case c == ';':
			stmt := strings.TrimSpace(script[start : i+1])
			if stmt != "" && stmt != ";" {
				out = append(out, stmt)
			}
			i++
			start = i
		default:
			i++
		}
	}
	if tail := strings.TrimSpace(script[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func isSQLIdentByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// scanDollarTag returns the dollar-quote tag starting at i (e.g. "$$" or
// "$fn$"), or false when the $ introduces a positional parameter ($1) or
// plain text.
func scanDollarTag(s string, i int) (string, bool) {
	j := i + 1
	if j < len(s) && s[j] == '$' {
		return "$$", true
	}
	if j >= len(s) || !(s[j] == '_' || (s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z')) {
		return "", false
	}
	for j < len(s) && isSQLIdentByte(s[j]) {
		j++
	}
	if j < len(s) && s[j] == '$' {
		return s[i : j+1], true
	}
	return "", false
}

// isTanpopoSearchPathSet reports whether stmt is exactly a
// `SET search_path = tanpopo, pg_catalog` statement (comment-tolerant).
func isTanpopoSearchPathSet(stmt string) bool {
	normalized := strings.Join(strings.Fields(stmt), " ")
	return strings.EqualFold(normalized, "SET search_path = tanpopo, pg_catalog;") ||
		strings.EqualFold(normalized, "SET search_path = tanpopo,pg_catalog;")
}

// customSearchPathSession reports whether the migration connection's
// search_path is pinned to a custom (non-tanpopo, non-public) first schema,
// i.e. an isolated per-test schema.
func customSearchPathSession(ctx context.Context, conn *pgxpool.Conn) (bool, error) {
	var searchPath string
	if err := conn.QueryRow(ctx, `SELECT COALESCE(current_setting('search_path', true), '')`).Scan(&searchPath); err != nil {
		return false, fmt.Errorf("read search_path: %w", err)
	}
	first := strings.TrimSpace(strings.Split(searchPath, ",")[0])
	return !strings.EqualFold(first, "tanpopo") && !strings.EqualFold(first, "public"), nil
}

// stmtPreview truncates a statement for error context (first line, 100 chars).
func stmtPreview(stmt string) string {
	oneLine := strings.Join(strings.Fields(stmt), " ")
	if len(oneLine) > 100 {
		return oneLine[:100] + "..."
	}
	return oneLine
}

var migrationIndexNameRe = regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)`)

// migrationIndexNames extracts index names a migration file creates.
func migrationIndexNames(sqlText string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range migrationIndexNameRe.FindAllStringSubmatch(sqlText, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

type indexQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// dropInvalidIndexes drops same-name INVALID indexes (leftovers of killed
// CONCURRENTLY builds) so CREATE INDEX IF NOT EXISTS can rebuild them.
func dropInvalidIndexes(ctx context.Context, conn indexQuerier, names []string) error {
	for _, name := range names {
		rows, err := conn.Query(ctx, `
			SELECT n.nspname, c.relname
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE NOT i.indisvalid AND c.relname = $1`, name)
		if err != nil {
			return fmt.Errorf("find invalid index %s: %w", name, err)
		}
		type target struct{ schema, index string }
		var targets []target
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.schema, &t.index); err != nil {
				rows.Close()
				return fmt.Errorf("scan invalid index %s: %w", name, err)
			}
			targets = append(targets, t)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("iterate invalid index %s: %w", name, err)
		}
		rows.Close()
		for _, t := range targets {
			if _, err := conn.Exec(ctx, fmt.Sprintf(`DROP INDEX CONCURRENTLY IF EXISTS %s.%s`, pgx.Identifier{t.schema}.Sanitize(), pgx.Identifier{t.index}.Sanitize())); err != nil {
				return fmt.Errorf("drop invalid index %s.%s: %w", t.schema, t.index, err)
			}
		}
	}
	return nil
}

// assertIndexesValid fails when any named index exists but is INVALID.
func assertIndexesValid(ctx context.Context, conn indexQuerier, names []string) error {
	for _, name := range names {
		var invalid int
		if err := conn.QueryRow(ctx, `
			SELECT count(*) FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			WHERE NOT i.indisvalid AND c.relname = $1`, name).Scan(&invalid); err != nil {
			return fmt.Errorf("verify index %s validity: %w", name, err)
		}
		if invalid > 0 {
			return fmt.Errorf("%w: index %s is INVALID after migration", port.ErrDirtyMigration, name)
		}
	}
	return nil
}
