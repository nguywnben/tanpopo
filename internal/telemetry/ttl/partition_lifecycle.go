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

// SealAuditPartition writes Ed25519-sealed audit_partition_seals rows for
// every chain present in the partition window. It is idempotent: chains
// already sealed are skipped. Without a signer it fails closed.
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
	chains, err := l.chainSealsInWindow(ctx, fromMs, toMs)
	if err != nil {
		return err
	}
	nowMs := l.nowMs()
	for _, ch := range chains {
		// Idempotency: skip chains already sealed for this partition.
		var existing string
		q := port.Rebind(l.dialect, `SELECT partition_name FROM audit_partition_seals WHERE partition_name = ? AND chain_key = ? LIMIT 1`)
		err := l.db.QueryRowContext(ctx, q, partition, ch.chainKey).Scan(&existing)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("ttl: check existing seal %s/%s: %w", partition, ch.chainKey, err)
		}
		payload := sealPayload(partition, ch, fromMs, toMs)
		keyID, sigB64, err := l.signer(payload)
		if err != nil {
			return fmt.Errorf("ttl: sign audit partition seal %s/%s: %w", partition, ch.chainKey, err)
		}
		if strings.TrimSpace(keyID) == "" || strings.TrimSpace(sigB64) == "" {
			return fmt.Errorf("ttl: seal signer returned empty key/signature for %s/%s", partition, ch.chainKey)
		}
		var orgID any
		if ch.chainKey != "SYSTEM" {
			orgID = ch.chainKey
		}
		ins := port.Rebind(l.dialect, `
			INSERT INTO audit_partition_seals (
				partition_name, chain_key, org_id, window_from_ms, window_to_ms,
				first_seq_no, terminal_seq_no, prev_partition_terminal_hash,
				terminal_entry_hash, event_count, ed25519_key_id,
				ed25519_seal_sig_b64, sealed_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if _, err := l.db.ExecContext(ctx, ins, partition, ch.chainKey, orgID,
			fromMs, toMs, ch.firstSeq, ch.terminalSeq, ch.prevTermHash,
			ch.terminalHash, ch.eventCount, keyID, sigB64, nowMs); err != nil {
			return fmt.Errorf("ttl: insert audit partition seal %s/%s: %w", partition, ch.chainKey, err)
		}
	}
	return nil
}

func sealPayload(partition string, ch chainSealRow, fromMs, toMs int64) []byte {
	return []byte(fmt.Sprintf("tanpopo:audit-partition-seal:v1|%s|%s|%d|%d|%d|%d|%s|%s|%d",
		partition, ch.chainKey, fromMs, toMs, ch.firstSeq, ch.terminalSeq,
		ch.prevTermHash, ch.terminalHash, ch.eventCount))
}

func (l *PartitionLifecycle) chainSealsInWindow(ctx context.Context, fromMs, toMs int64) ([]chainSealRow, error) {
	q := port.Rebind(l.dialect, `
		SELECT chain_key, MIN(seq_no), MAX(seq_no), COUNT(*)
		FROM audit_events
		WHERE created_at_ms >= ? AND created_at_ms < ?
		GROUP BY chain_key`)
	rows, err := l.db.QueryContext(ctx, q, fromMs, toMs)
	if err != nil {
		return nil, fmt.Errorf("ttl: aggregate audit partition chains: %w", err)
	}
	defer rows.Close()
	var out []chainSealRow
	for rows.Next() {
		var ch chainSealRow
		if err := rows.Scan(&ch.chainKey, &ch.firstSeq, &ch.terminalSeq, &ch.eventCount); err != nil {
			return nil, fmt.Errorf("ttl: scan audit chain aggregate: %w", err)
		}
		out = append(out, ch)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ttl: iterate audit chain aggregates: %w", err)
	}
	_ = rows.Close()
	sort.Slice(out, func(i, j int) bool { return out[i].chainKey < out[j].chainKey })
	for i := range out {
		termHash, err := l.entryHashAtSeq(ctx, out[i].chainKey, out[i].terminalSeq)
		if err != nil {
			return nil, err
		}
		out[i].terminalHash = termHash
		prevHash, err := l.prevPartitionTerminalHash(ctx, out[i].chainKey, fromMs)
		if err != nil {
			return nil, err
		}
		out[i].prevTermHash = prevHash
	}
	return out, nil
}

func (l *PartitionLifecycle) entryHashAtSeq(ctx context.Context, chainKey string, seq int64) (string, error) {
	q := port.Rebind(l.dialect, `SELECT entry_hash FROM audit_events WHERE chain_key = ? AND seq_no = ? LIMIT 1`)
	var h string
	if err := l.db.QueryRowContext(ctx, q, chainKey, seq).Scan(&h); err != nil {
		return "", fmt.Errorf("ttl: read terminal entry hash %s#%d: %w", chainKey, seq, err)
	}
	return h, nil
}

func (l *PartitionLifecycle) prevPartitionTerminalHash(ctx context.Context, chainKey string, fromMs int64) (string, error) {
	q := port.Rebind(l.dialect, `SELECT entry_hash FROM audit_events WHERE chain_key = ? AND created_at_ms < ? ORDER BY seq_no DESC LIMIT 1`)
	var h string
	err := l.db.QueryRowContext(ctx, q, chainKey, fromMs).Scan(&h)
	if err == sql.ErrNoRows {
		sum := sha256.Sum256([]byte("tanpopo:audit:genesis:v1:" + chainKey))
		return hex.EncodeToString(sum[:]), nil
	}
	if err != nil {
		return "", fmt.Errorf("ttl: read previous partition terminal hash %s: %w", chainKey, err)
	}
	return h, nil
}

// RunOnce ensures T+2 lookahead partitions, seals expired audit
// partitions, and drops (or, in dry-run, reports) sealed expired ones.
// Unsealed expired partitions are skipped fail-closed.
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
	if err := l.partitions.EnsureLookahead(ctx, now, 2); err != nil {
		return sum, fmt.Errorf("ttl: ensure T+2 partition lookahead: %w", err)
	}
	children, err := l.partitions.ListPartitions(ctx, AuditPartitionParent)
	if err != nil {
		return sum, fmt.Errorf("ttl: list audit partitions: %w", err)
	}
	cutoffMs := nowMs - l.auditRetentionMs
	cleaner := &Cleaner{db: l.db, dialect: l.dialect}
	for _, child := range children {
		_, endMs, ok := ParseAuditPartitionWindow(child)
		if !ok || endMs > cutoffMs {
			continue
		}
		sealed, err := cleaner.sealExists(ctx, child)
		if err != nil {
			return sum, err
		}
		if !sealed {
			// Seal first if a signer is configured; otherwise skip.
			if l.signer != nil {
				if serr := l.SealAuditPartition(ctx, child); serr == nil {
					sealed, _ = cleaner.sealExists(ctx, child)
					if sealed {
						sum.Sealed = append(sum.Sealed, child)
					}
				}
			}
		}
		if !sealed {
			sum.SkippedUnsealed = append(sum.SkippedUnsealed, child)
			continue
		}
		if dryRun {
			sum.WouldDrop = append(sum.WouldDrop, child)
			continue
		}
		if err := l.dropPartition(ctx, child); err != nil {
			return sum, fmt.Errorf("ttl: drop sealed audit partition %s: %w", child, err)
		}
		sum.Dropped = append(sum.Dropped, child)
	}
	return sum, nil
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
