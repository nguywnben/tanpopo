// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// chainTip is the O(1) audit_chain_heads row for one chain_key (TP-IMP-0053,
// FND-002/ARCH-010): appends read and advance this single row instead of
// scanning audit_events for MAX(seq_no) on every append. Legacy chains
// without a head row are seeded once from the events tip inside the first
// append transaction that observes the missing row.
type chainTip struct {
	seqNo     int64
	entryHash string
	headsOK   bool // false when audit_chain_heads is absent (minimal schemas): legacy MAX-scan fallback
}

// isHeadsRLSDenied reports a PostgreSQL RLS rejection (42501) of a
// head-row read/write. The frozen audit_chain_heads policies grant the
// dp/cp serving roles; connections authenticated as the legacy
// tanpopo_app role (single-pool deployments and the live-PG test DSN)
// hold no policy on the table. Those appends transparently fall back
// to the events-tip scan under the same per-chain advisory lock, so
// correctness never depends on the connecting role, while cp/dp-role
// deployments get the O(1) path.
func isHeadsRLSDenied(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "violates row-level security policy") ||
		strings.Contains(msg, "42501")
}

// isHeadsFKError reports a foreign-key rejection of a head-row write,
// which happens when an organization erasure appends its terminal audit
// receipt after deleting the organization row in the same transaction.
// The append then continues on the legacy tip-scan path (the org, and
// therefore its chain, no longer exists).
func isHeadsFKError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "foreign key") || strings.Contains(msg, "violates foreign key")
}

func isMissingHeadsTableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "audit_chain_heads") &&
		(strings.Contains(msg, "no such table") ||
			strings.Contains(msg, "does not exist") ||
			strings.Contains(msg, "undefined table"))
}

// loadChainTipTx returns the current tip for chainKey inside tx. PostgreSQL
// callers already hold the per-chain advisory lock (see appendWithTx); the
// head row is additionally row-locked FOR UPDATE so the tip read is
// serialized against concurrent appenders on other connections.
// headsAccessibleOnPG probes, without touching audit_chain_heads, whether
// the frozen RLS policies cover the connecting role AND the transaction
// GUCs match this chain. Any failed head write aborts a PostgreSQL
// transaction outright, so accessibility must be established before the
// first heads statement; when it is absent the caller falls back to the
// events-tip scan under the same advisory lock.
func (l *Logger) headsAccessibleOnPG(ctx context.Context, tx *sql.Tx, chainKey string) bool {
	var policyCount int
	err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM pg_policies
		WHERE schemaname = current_schema() AND tablename = 'audit_chain_heads'
		  AND current_user = ANY (roles)`).Scan(&policyCount)
	if err != nil || policyCount == 0 {
		return false
	}
	if chainKey == SystemChainKey {
		var guc string
		if err := tx.QueryRowContext(ctx, `SELECT current_setting('app.system_principal_tx', true)`).Scan(&guc); err != nil {
			return false
		}
		return guc == "on"
	}
	var guc string
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('app.current_org_id', true)`).Scan(&guc); err != nil {
		return false
	}
	return guc == chainKey
}

func (l *Logger) loadChainTipTx(ctx context.Context, tx *sql.Tx, chainKey string) (chainTip, error) {
	genesis := GenesisHash(chainKey)
	if l.dialect == port.DialectPostgres && !l.headsAccessibleOnPG(ctx, tx, chainKey) {
		tip, lerr := l.loadEventTipTx(ctx, tx, chainKey)
		if lerr != nil {
			return chainTip{}, lerr
		}
		tip.headsOK = false
		return tip, nil
	}
	var seq sql.NullInt64
	var hash sql.NullString
	q := `SELECT last_seq_no, last_entry_hash FROM audit_chain_heads WHERE chain_key = ?`
	if l.dialect == port.DialectPostgres {
		q = `SELECT last_seq_no, last_entry_hash FROM audit_chain_heads WHERE chain_key = $1 FOR UPDATE`
	}
	err := tx.QueryRowContext(ctx, port.Rebind(l.dialect, q), chainKey).Scan(&seq, &hash)
	if err == nil {
		if !seq.Valid || seq.Int64 <= 0 {
			return chainTip{seqNo: 0, entryHash: genesis, headsOK: true}, nil
		}
		return chainTip{seqNo: seq.Int64, entryHash: hash.String, headsOK: true}, nil
	}
	if isMissingHeadsTableErr(err) {
		tip, lerr := l.loadEventTipTx(ctx, tx, chainKey)
		if lerr != nil {
			return chainTip{}, lerr
		}
		tip.headsOK = false
		return tip, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return chainTip{}, fmt.Errorf("audit: read chain head for %q: %w", chainKey, err)
	}

	// First append for this chain against a heads-capable schema: seed the
	// head row from the legacy events tip (0/genesis for a fresh chain) in
	// the same transaction so concurrent appenders observe the row.
	tip, lerr := l.loadEventTipTx(ctx, tx, chainKey)
	if lerr != nil {
		return chainTip{}, lerr
	}
	var orgArg any
	if chainKey != SystemChainKey {
		orgArg = chainKey
	}
	seedHash := tip.entryHash
	if seedHash == "" {
		seedHash = genesis
	}
	if _, serr := tx.ExecContext(ctx, port.Rebind(l.dialect, `
		INSERT INTO audit_chain_heads (chain_key, org_id, last_seq_no, last_entry_hash, updated_at_ms)
		VALUES (?, ?, ?, ?, ?)`), chainKey, orgArg, tip.seqNo, seedHash, l.nowMs()); serr != nil {
		if isMissingHeadsTableErr(serr) || isHeadsFKError(serr) || isHeadsRLSDenied(serr) || isAuditSeqUniqueErr(serr) {
			// Unique-conflict here means a head row exists but is not
			// visible/writable under this connection's RLS role: fall
			// back to the events-tip scan for this append.
			tip.headsOK = false
			return tip, nil
		}
		return chainTip{}, fmt.Errorf("audit: seed chain head for %q: %w", chainKey, serr)
	}
	tip.headsOK = true
	return tip, nil
}

func (l *Logger) loadEventTipTx(ctx context.Context, tx *sql.Tx, chainKey string) (chainTip, error) {
	var lastSeq sql.NullInt64
	var lastHash sql.NullString
	err := tx.QueryRowContext(ctx, port.Rebind(l.dialect, `
		SELECT seq_no, entry_hash
		FROM audit_events
		WHERE chain_key = ?
		ORDER BY seq_no DESC
		LIMIT 1`),
		chainKey,
	).Scan(&lastSeq, &lastHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return chainTip{}, fmt.Errorf("audit: read chain tip for %q: %w", chainKey, err)
	}
	tip := chainTip{seqNo: 0, entryHash: GenesisHash(chainKey)}
	if lastSeq.Valid {
		tip.seqNo = lastSeq.Int64
		tip.entryHash = lastHash.String
	}
	return tip, nil
}

// advanceChainHeadTx moves the chain head to the just-inserted event inside
// the same transaction. No-op on the legacy fallback path (heads table
// absent), where correctness continues to come from the MAX(seq_no) scan.
func (l *Logger) advanceChainHeadTx(ctx context.Context, tx *sql.Tx, chainKey string, tip chainTip, nextSeq int64, entryHash string) error {
	if !tip.headsOK {
		return nil
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(l.dialect, `
		UPDATE audit_chain_heads
		SET last_seq_no = ?, last_entry_hash = ?, updated_at_ms = ?
		WHERE chain_key = ?`), nextSeq, entryHash, l.nowMs(), chainKey); err != nil {
		if isMissingHeadsTableErr(err) {
			return nil
		}
		return fmt.Errorf("audit: advance chain head for %q: %w", chainKey, err)
	}
	return nil
}

// readChainHeadTx exposes the O(1) chain tip for in-package callers
// running inside their own transaction. It never scans audit_events
// (except the documented one-time seed of a missing head row).
func (l *Logger) readChainHeadTx(ctx context.Context, tx *sql.Tx, chainKey string) (seqNo int64, entryHash string, err error) {
	tip, err := l.loadChainTipTx(ctx, tx, chainKey)
	if err != nil {
		return 0, "", err
	}
	return tip.seqNo, tip.entryHash, nil
}

// isAuditSeqUniqueErr detects the (chain_key, seq_no) uniqueness fork caused
// by a writer that bypassed the heads-tracked logger.
func isAuditSeqUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed: audit_events") ||
		strings.Contains(msg, "duplicate key value violates unique constraint")
}
