// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 (FEAT-051, FND-004/FND-006): PostgreSQL partition lifecycle
// for audit_events. The lifecycle pre-creates partitions at T+2 months,
// seals expired monthly partitions into audit_partition_seals (Ed25519
// over the terminal chain state, via an injected SealSigner), and only
// then detaches+drops them. An unsealed expired partition is never
// dropped: RunOnce reports it under SkippedUnsealed and continues
// (fail-closed per partition, never partial-success-by-destruction).
package ttl

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// DefaultAuditRetentionDays is the audit partition retention floor
// (matches the FND-006 audit_ledger_ttl_days >= 365 floor).
const DefaultAuditRetentionDays = 365

// AuditPartitionParent is the only parent table this lifecycle drops.
const AuditPartitionParent = "audit_events"

var auditPartitionNameRe = regexp.MustCompile(`^audit_events_(\d{4})_(\d{2})$`)

// PartitionLister abstracts storage/postgres.PartitionManager (avoids an
// import cycle; *postgres.PartitionManager satisfies it structurally).
type PartitionLister interface {
	ListPartitions(ctx context.Context, parentTable string) ([]string, error)
	EnsureLookahead(ctx context.Context, ref time.Time, aheadMonths int) error
}

// SealSigner signs a canonical audit partition seal payload, returning the
// signing key ID and base64 signature. In serve wiring this is backed by
// the vault KEK provider's domain-separated Ed25519 signer
// (SignDomainEd25519 with domain "audit-partition-seal").
type SealSigner func(payload []byte) (keyID string, sigB64 string, err error)

// PartitionLifecycleConfig configures the audit partition lifecycle.
type PartitionLifecycleConfig struct {
	DB                 *sql.DB
	Partitions         PartitionLister
	Signer             SealSigner
	AuditRetentionDays int
	Interval           time.Duration
	NowMs              func() int64
	OnError            func(error)
}

// PartitionRunSummary reports one lifecycle pass.
type PartitionRunSummary struct {
	Sealed          []string `json:"sealed"`
	Dropped         []string `json:"dropped"`
	WouldDrop       []string `json:"would_drop,omitempty"`
	SkippedUnsealed []string `json:"skipped_unsealed"`
}

// PartitionLifecycle manages audit_events partition sealing and dropping.
type PartitionLifecycle struct {
	db               *sql.DB
	dialect          port.Dialect
	partitions       PartitionLister
	signer           SealSigner
	auditRetentionMs int64
	interval         time.Duration
	nowMs            func() int64
	onError          func(error)
}

// NewPartitionLifecycle validates configuration.
func NewPartitionLifecycle(cfg PartitionLifecycleConfig) (*PartitionLifecycle, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("ttl: partition lifecycle requires non-nil *sql.DB")
	}
	days := cfg.AuditRetentionDays
	if days <= 0 {
		days = DefaultAuditRetentionDays
	}
	if days < DefaultAuditRetentionDays {
		return nil, fmt.Errorf("ttl: audit retention days %d below 365d compliance floor", days)
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = time.Hour
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &PartitionLifecycle{
		db:               cfg.DB,
		dialect:          port.DetectDialect(context.Background(), cfg.DB),
		partitions:       cfg.Partitions,
		signer:           cfg.Signer,
		auditRetentionMs: int64(days) * 24 * 60 * 60 * 1000,
		interval:         interval,
		nowMs:            nowFn,
		onError:          cfg.OnError,
	}, nil
}

// MonthWindowMs returns [startMs, endMs) for a UTC year-month.
func MonthWindowMs(year int, month time.Month) (int64, int64) {
	start := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	return start.UnixMilli(), end.UnixMilli()
}

// ParseAuditPartitionWindow parses audit_events_YYYY_MM into its window.
func ParseAuditPartitionWindow(partition string) (fromMs, toMs int64, ok bool) {
	m := auditPartitionNameRe.FindStringSubmatch(strings.TrimSpace(partition))
	if m == nil {
		return 0, 0, false
	}
	var year, month int
	if _, err := fmt.Sscanf(m[1], "%d", &year); err != nil {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(m[2], "%d", &month); err != nil || month < 1 || month > 12 {
		return 0, 0, false
	}
	fromMs, toMs = MonthWindowMs(year, time.Month(month))
	return fromMs, toMs, true
}

type chainSealRow struct {
	chainKey     string
	firstSeq     int64
	terminalSeq  int64
	terminalHash string
	prevTermHash string
	eventCount   int64
}

var errNoSealSigner = fmt.Errorf("ttl: no audit partition seal signer configured")

// withChainTx runs fn in a transaction scoped for one audit chain:
// PostgreSQL org chains use SetOrgRLSTx (tenant policy), the SYSTEM chain
// uses the system-principal context required by the ops policy on
// audit_partition_seals. SQLite runs context-free. Role grants may still
// deny the seal writes on split-role deployments; callers fail closed
// (skip the drop) on any error here.
func (l *PartitionLifecycle) withChainTx(ctx context.Context, chainKey string, fn func(tx *sql.Tx) error) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if l.dialect == port.DialectPostgres {
		if chainKey == "SYSTEM" {
			if err := setSystemRLSTx(ctx, tx); err != nil {
				return err
			}
		} else if err := port.SetOrgRLSTx(ctx, tx, l.dialect, chainKey); err != nil {
			return err
		}
		// The frozen migrator_maintenance policy requires
		// app.migration_tx='on'; tenant/ops roles ignore the flag (their
		// policies key on org/system context), so a migrator-owned pool
		// (single-binary serve) can seal instead of silently seeing no rows.
		if _, err := tx.ExecContext(ctx, `SELECT set_config('app.migration_tx', 'on', true)`); err != nil {
			return fmt.Errorf("ttl: set migration tx context for audit seal: %w", err)
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func setSystemRLSTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.system_principal_tx', 'on', true), set_config('app.is_instance_operator', 'false', true), set_config('app.current_org_id', '', true)`); err != nil {
		return fmt.Errorf("ttl: set system RLS context: %w", err)
	}
	return nil
}

func (l *PartitionLifecycle) listOrgIDs(ctx context.Context) ([]string, error) {
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("ttl: begin list orgs tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return port.ListOrgIDsTx(ctx, tx, l.dialect)
}

// chainsWithEvents enumerates audit chains present in [fromMs,toMs),
// probing each chain inside its own RLS context. Enumeration requires a
// pool role able to list organizations and read the SYSTEM chain in
// system context (ops/superuser); any probe error fails closed.
func (l *PartitionLifecycle) chainsWithEvents(ctx context.Context, fromMs, toMs int64) ([]string, error) {
	orgs, err := l.listOrgIDs(ctx)
	if err != nil {
		return nil, err
	}
	var chains []string
	probe := func(chainKey string) (bool, error) {
		found := false
		err := l.withChainTx(ctx, chainKey, func(tx *sql.Tx) error {
			q := port.Rebind(l.dialect, `SELECT COUNT(*) FROM audit_events WHERE chain_key = ? AND created_at_ms >= ? AND created_at_ms < ?`)
			var n int64
			if err := tx.QueryRowContext(ctx, q, chainKey, fromMs, toMs).Scan(&n); err != nil {
				return fmt.Errorf("ttl: probe audit chain %s events: %w", chainKey, err)
			}
			found = n > 0
			return nil
		})
		return found, err
	}
	for _, org := range orgs {
		has, err := probe(org)
		if err != nil {
			return nil, err
		}
		if has {
			chains = append(chains, org)
		}
	}
	hasSystem, err := probe("SYSTEM")
	if err != nil {
		return nil, err
	}
	if hasSystem {
		chains = append(chains, "SYSTEM")
	}
	sort.Strings(chains)
	return chains, nil
}

type chainWindowStats struct {
	firstSeq     int64
	terminalSeq  int64
	terminalHash string
	prevTermHash string
	eventCount   int64
}

func chainStatsInTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, chainKey string, fromMs, toMs int64) (chainWindowStats, bool, error) {
	var st chainWindowStats
	q := port.Rebind(dialect, `SELECT MIN(seq_no), MAX(seq_no), COUNT(*) FROM audit_events WHERE chain_key = ? AND created_at_ms >= ? AND created_at_ms < ?`)
	var first, term sql.NullInt64
	var count int64
	if err := tx.QueryRowContext(ctx, q, chainKey, fromMs, toMs).Scan(&first, &term, &count); err != nil {
		return st, false, fmt.Errorf("ttl: aggregate audit chain %s window: %w", chainKey, err)
	}
	if !first.Valid || count == 0 {
		return st, false, nil
	}
	st.firstSeq, st.terminalSeq, st.eventCount = first.Int64, term.Int64, count
	hq := port.Rebind(dialect, `SELECT entry_hash FROM audit_events WHERE chain_key = ? AND seq_no = ? LIMIT 1`)
	if err := tx.QueryRowContext(ctx, hq, chainKey, st.terminalSeq).Scan(&st.terminalHash); err != nil {
		return st, false, fmt.Errorf("ttl: read terminal entry hash %s#%d: %w", chainKey, st.terminalSeq, err)
	}
	pq := port.Rebind(dialect, `SELECT entry_hash FROM audit_events WHERE chain_key = ? AND created_at_ms < ? ORDER BY seq_no DESC LIMIT 1`)
	err := tx.QueryRowContext(ctx, pq, chainKey, fromMs).Scan(&st.prevTermHash)
	if err == sql.ErrNoRows {
		sum := sha256.Sum256([]byte("tanpopo:audit:genesis:v1:" + chainKey))
		st.prevTermHash = hex.EncodeToString(sum[:])
	} else if err != nil {
		return st, false, fmt.Errorf("ttl: read previous partition terminal hash %s: %w", chainKey, err)
	}
	return st, true, nil
}

func sealPayload(partition string, chainKey string, st chainWindowStats, fromMs, toMs int64) []byte {
	return []byte(fmt.Sprintf("tanpopo:audit-partition-seal:v1|%s|%s|%d|%d|%d|%d|%s|%s|%d",
		partition, chainKey, fromMs, toMs, st.firstSeq, st.terminalSeq,
		st.prevTermHash, st.terminalHash, st.eventCount))
}

// SealAuditPartition writes Ed25519-sealed audit_partition_seals rows for
// every chain present in the partition window, each inside its chain-scoped
// transaction (SA M2). It is idempotent per chain: chains already sealed
// are skipped. A mid-way failure leaves earlier chains sealed; completeness
// (sealsComplete) still gates the drop, so a partial seal can never drop
// the partition (SA M1). Without a signer it fails closed.
func (l *PartitionLifecycle) SealAuditPartition(ctx context.Context, partition string) error {
	if l == nil || l.db == nil {
		return fmt.Errorf("ttl: partition lifecycle not initialized")
	}
	partition = strings.TrimSpace(partition)
	fromMs, toMs, ok := ParseAuditPartitionWindow(partition)
	if !ok {
		return fmt.Errorf("ttl: invalid audit partition name %q", partition)
	}
	if l.signer == nil {
		return errNoSealSigner
	}
	chains, err := l.chainsWithEvents(ctx, fromMs, toMs)
	if err != nil {
		return err
	}
	for _, chainKey := range chains {
		if err := l.sealChain(ctx, partition, chainKey, fromMs, toMs); err != nil {
			return err
		}
	}
	return nil
}

func (l *PartitionLifecycle) sealChain(ctx context.Context, partition, chainKey string, fromMs, toMs int64) error {
	return l.withChainTx(ctx, chainKey, func(tx *sql.Tx) error {
		st, has, err := chainStatsInTx(ctx, tx, l.dialect, chainKey, fromMs, toMs)
		if err != nil {
			return err
		}
		if !has {
			return nil
		}
		eq := port.Rebind(l.dialect, `SELECT partition_name FROM audit_partition_seals WHERE partition_name = ? AND chain_key = ? LIMIT 1`)
		var existing string
		err = tx.QueryRowContext(ctx, eq, partition, chainKey).Scan(&existing)
		if err == nil {
			return nil // already sealed (idempotent)
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("ttl: check existing seal %s/%s: %w", partition, chainKey, err)
		}
		keyID, sigB64, err := l.signer(sealPayload(partition, chainKey, st, fromMs, toMs))
		if err != nil {
			return fmt.Errorf("ttl: sign audit partition seal %s/%s: %w", partition, chainKey, err)
		}
		if strings.TrimSpace(keyID) == "" || strings.TrimSpace(sigB64) == "" {
			return fmt.Errorf("ttl: seal signer returned empty key/signature for %s/%s", partition, chainKey)
		}
		var orgID any
		if chainKey != "SYSTEM" {
			orgID = chainKey
		}
		ins := port.Rebind(l.dialect, `
			INSERT INTO audit_partition_seals (
				partition_name, chain_key, org_id, window_from_ms, window_to_ms,
				first_seq_no, terminal_seq_no, prev_partition_terminal_hash,
				terminal_entry_hash, event_count, ed25519_key_id,
				ed25519_seal_sig_b64, sealed_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if _, err := tx.ExecContext(ctx, ins, partition, chainKey, orgID,
			fromMs, toMs, st.firstSeq, st.terminalSeq, st.prevTermHash,
			st.terminalHash, st.eventCount, keyID, sigB64, l.nowMs()); err != nil {
			return fmt.Errorf("ttl: insert audit partition seal %s/%s: %w", partition, chainKey, err)
		}
		return nil
	})
}

// sealsComplete reports whether every chain with events in the partition
// window has a seal row. An empty window is never complete (fail-closed):
// there is nothing to seal, so the partition is never dropped by this path.
func (l *PartitionLifecycle) sealsComplete(ctx context.Context, partition string) (bool, error) {
	fromMs, toMs, ok := ParseAuditPartitionWindow(partition)
	if !ok {
		return false, fmt.Errorf("ttl: invalid audit partition name %q", partition)
	}
	chains, err := l.chainsWithEvents(ctx, fromMs, toMs)
	if err != nil {
		return false, err
	}
	if len(chains) == 0 {
		return false, nil
	}
	for _, chainKey := range chains {
		found := false
		err := l.withChainTx(ctx, chainKey, func(tx *sql.Tx) error {
			q := port.Rebind(l.dialect, `SELECT partition_name FROM audit_partition_seals WHERE partition_name = ? AND chain_key = ? LIMIT 1`)
			var name string
			err := tx.QueryRowContext(ctx, q, partition, chainKey).Scan(&name)
			if err == sql.ErrNoRows {
				return nil
			}
			if err != nil {
				return fmt.Errorf("ttl: check seal %s/%s: %w", partition, chainKey, err)
			}
			found = name == partition
			return nil
		})
		if err != nil {
			return false, err
		}
		if !found {
			return false, nil
		}
	}
	return true, nil
}

// RunOnce ensures T+2 lookahead partitions, seals expired audit
// partitions, and drops (or, in dry-run, reports) fully-sealed expired
// ones. Dry-run is read-only: it never writes seals (SA M2). Unsealed or
// partially-sealed expired partitions are skipped fail-closed (SA M1).
func (l *PartitionLifecycle) RunOnce(ctx context.Context, dryRun bool) (PartitionRunSummary, error) {
	var sum PartitionRunSummary
	if l == nil || l.db == nil {
		return sum, fmt.Errorf("ttl: partition lifecycle not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if l.partitions == nil {
		return sum, fmt.Errorf("ttl: partition lifecycle requires a PostgreSQL PartitionManager")
	}
	nowMs := l.nowMs()
	now := time.UnixMilli(nowMs).UTC()
	if !dryRun {
		if err := l.partitions.EnsureLookahead(ctx, now, 2); err != nil {
			return sum, fmt.Errorf("ttl: ensure T+2 partition lookahead: %w", err)
		}
	}
	children, err := l.partitions.ListPartitions(ctx, AuditPartitionParent)
	if err != nil {
		return sum, fmt.Errorf("ttl: list audit partitions: %w", err)
	}
	cutoffMs := nowMs - l.auditRetentionMs
	var firstErr error
	for _, child := range children {
		_, endMs, ok := ParseAuditPartitionWindow(child)
		if !ok || endMs > cutoffMs {
			continue
		}
		if dryRun {
			complete, cerr := l.sealsComplete(ctx, child)
			if cerr != nil {
				if firstErr == nil {
					firstErr = cerr
				}
				sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
				continue
			}
			if complete {
				sum.WouldDrop = append(sum.WouldDrop, child)
			} else {
				sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
			}
			continue
		}
		wasComplete, cerr := l.sealsComplete(ctx, child)
		if cerr != nil {
			if firstErr == nil {
				firstErr = cerr
			}
			sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
			continue
		}
		if !wasComplete && l.signer != nil {
			if serr := l.SealAuditPartition(ctx, child); serr != nil {
				if firstErr == nil {
					firstErr = serr
				}
				sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
				continue
			}
		}
		complete, cerr := l.sealsComplete(ctx, child)
		if cerr != nil {
			if firstErr == nil {
				firstErr = cerr
			}
			sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
			continue
		}
		if !complete {
			sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
			continue
		}
		if !wasComplete {
			sum.Sealed = append(sum.Sealed, child)
		}
		if err := l.dropPartition(ctx, child); err != nil {
			return sum, fmt.Errorf("ttl: drop sealed audit partition %s: %w", child, err)
		}
		sum.Dropped = append(sum.Dropped, child)
	}
	return sum, firstErr
}

func (l *PartitionLifecycle) dropPartition(ctx context.Context, partition string) error {
	if l.dialect != port.DialectPostgres {
		return fmt.Errorf("ttl: partition drop requires PostgreSQL dialect")
	}
	if _, _, ok := ParseAuditPartitionWindow(partition); !ok {
		return fmt.Errorf("ttl: refusing to drop invalid partition name %q", partition)
	}
	quotedParent := quoteIdent(AuditPartitionParent)
	quotedChild := quoteIdent(partition)
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s DETACH PARTITION %s`, quotedParent, quotedChild)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS %s`, quotedChild)); err != nil {
		return err
	}
	return tx.Commit()
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// Start launches the periodic lifecycle loop until ctx is canceled.
func (l *PartitionLifecycle) Start(ctx context.Context) (stop func()) {
	if l == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(l.interval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if _, err := l.RunOnce(loopCtx, false); err != nil && loopCtx.Err() == nil && l.onError != nil {
					l.onError(err)
				}
			}
		}
	}()
	return func() {
		cancel()
		wg.Wait()
	}
}
