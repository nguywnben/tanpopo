// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0080 (FEAT-070, PG-010): JSONL chain export and offline
// verification (`tanpopo audit verify-file` semantics). An export is
// one canonical-envelope-carrying JSON object per line in ascending
// seq_no order. Verification recomputes every RFC 8785 JCS entry hash
// exactly as the live verifier does, and — when an anchor is supplied
// (audit_chain_heads tip or a partition-seal terminal) — fails closed
// on tail truncation: the exported terminal (seq_no, entry_hash) must
// equal the anchor terminal (AC-070-03). Exports that begin after
// genesis (sealed+detached prefix partitions) carry an anchor start
// (seq_no, prev_hash) that the first exported row must match.

package audit

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TamperAnchorMismatch reports an exported chain whose terminal or
// starting point disagrees with the supplied witness anchor.
const TamperAnchorMismatch TamperKind = "ANCHOR_MISMATCH"

// ExportedEvent is one JSONL export record. Metadata is the parsed
// audit metadata object (never a re-serialized string), so offline
// verification recomputes the identical JCS envelope.
type ExportedEvent struct {
	ID          string          `json:"id"`
	CreatedAtMs int64           `json:"created_at_ms"`
	OrgID       *string         `json:"org_id,omitempty"`
	ChainKey    string          `json:"chain_key"`
	SeqNo       int64           `json:"seq_no"`
	ActorKind   string          `json:"actor_kind"`
	ActorID     string          `json:"actor_id"`
	EntryPoint  string          `json:"entry_point"`
	EventType   string          `json:"event_type"`
	TargetType  string          `json:"target_type"`
	TargetID    string          `json:"target_id"`
	RequestID   *string         `json:"request_id,omitempty"`
	Metadata    json.RawMessage `json:"metadata"`
	PrevHash    string          `json:"prev_hash"`
	EntryHash   string          `json:"entry_hash"`
}

// ToExportedEvent converts a stored row into its export record form.
func ToExportedEvent(ev StoredEvent) ExportedEvent {
	meta := strings.TrimSpace(ev.MetadataJSON)
	if meta == "" {
		meta = "{}"
	}
	return ExportedEvent{
		ID: ev.ID, CreatedAtMs: ev.CreatedAtMs, OrgID: ev.OrgID,
		ChainKey: ev.ChainKey, SeqNo: ev.SeqNo, ActorKind: ev.ActorKind,
		ActorID: ev.ActorID, EntryPoint: ev.EntryPoint, EventType: ev.EventType,
		TargetType: ev.TargetType, TargetID: ev.TargetID, RequestID: ev.RequestID,
		Metadata: json.RawMessage(meta), PrevHash: ev.PrevHash, EntryHash: ev.EntryHash,
	}
}

// ChainAnchor pins an exported chain to externally witnessed chain
// state. Terminal fields detect tail truncation; Start fields (when
// set) anchor a post-genesis export prefix to the seal that covers
// the detached prefix. Zero TerminalSeqNo disables the terminal pin.
type ChainAnchor struct {
	ChainKey      string `json:"chain_key"`
	StartSeqNo    int64  `json:"start_seq_no,omitempty"`
	StartPrevHash string `json:"start_prev_hash,omitempty"`
	TerminalSeqNo int64  `json:"terminal_seq_no"`
	TerminalHash  string `json:"terminal_entry_hash"`
	Source        string `json:"source,omitempty"` // e.g. "audit_chain_heads" or a partition name
	SealedAtMs    int64  `json:"sealed_at_ms,omitempty"`
	Ed25519KeyID  string `json:"ed25519_key_id,omitempty"`
}

// WriteExportJSONL streams events (ascending seq_no) as JSONL records.
func WriteExportJSONL(w io.Writer, events []StoredEvent) error {
	enc := json.NewEncoder(w)
	for _, ev := range events {
		if err := enc.Encode(ToExportedEvent(ev)); err != nil {
			return fmt.Errorf("audit: encode exported event seq_no=%d: %w", ev.SeqNo, err)
		}
	}
	return nil
}

// ListExportEvents loads one full chain in ascending seq_no order for
// export. Dialect-aware; PostgreSQL runs under the chain's RLS scope.
func ListExportEvents(ctx context.Context, db *sql.DB, chainKey string) ([]StoredEvent, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	chainKey = strings.TrimSpace(chainKey)
	if chainKey == "" {
		return nil, fmt.Errorf("%w: chain_key is required for audit export", port.ErrInvalidInput)
	}
	dialect := port.DetectDialect(ctx, db)
	query := port.Rebind(dialect, `
		SELECT id, created_at_ms, org_id, chain_key, seq_no,
		       actor_kind, actor_id, entry_point, event_type, target_type, target_id,
		       request_id, metadata_json, prev_hash, entry_hash
		FROM audit_events
		WHERE chain_key = ?
		ORDER BY seq_no ASC`)
	var rows *sql.Rows
	var tx *sql.Tx
	var err error
	if dialect == port.DialectPostgres {
		tx, err = db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, fmt.Errorf("audit: begin export tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		if serr := setAuditRLSTx(ctx, tx, chainKey); serr != nil {
			return nil, serr
		}
		rows, err = tx.QueryContext(ctx, query, chainKey)
	} else {
		rows, err = db.QueryContext(ctx, query, chainKey)
	}
	if err != nil {
		return nil, fmt.Errorf("audit: query export chain %q: %w", chainKey, err)
	}
	defer func() { _ = rows.Close() }()
	var events []StoredEvent
	for rows.Next() {
		ev, serr := scanStoredEvent(rows)
		if serr != nil {
			return nil, serr
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audit: iterate export chain %q: %w", chainKey, err)
	}
	return events, nil
}

// LoadChainAnchorTx resolves the O(1) witness anchor for a chain
// inside tx: the audit_chain_heads tip when present, otherwise the
// events tip. PG callers must already hold the chain RLS scope.
func LoadChainAnchorTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, chainKey string) (ChainAnchor, error) {
	anchor := ChainAnchor{ChainKey: chainKey, Source: "audit_events_tip"}
	var seq sql.NullInt64
	var hash sql.NullString
	q := port.Rebind(dialect, `SELECT last_seq_no, last_entry_hash FROM audit_chain_heads WHERE chain_key = ?`)
	if err := tx.QueryRowContext(ctx, q, chainKey).Scan(&seq, &hash); err == nil && seq.Valid && seq.Int64 > 0 {
		anchor.TerminalSeqNo = seq.Int64
		anchor.TerminalHash = hash.String
		anchor.Source = "audit_chain_heads"
		return anchor, nil
	}
	q = port.Rebind(dialect, `SELECT seq_no, entry_hash FROM audit_events WHERE chain_key = ? ORDER BY seq_no DESC LIMIT 1`)
	if err := tx.QueryRowContext(ctx, q, chainKey).Scan(&seq, &hash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return anchor, nil
		}
		return ChainAnchor{}, fmt.Errorf("audit: read chain anchor tip for %q: %w", chainKey, err)
	}
	if seq.Valid {
		anchor.TerminalSeqNo = seq.Int64
		anchor.TerminalHash = hash.String
	}
	return anchor, nil
}

// VerifyExportedChain is the offline verify-file core (AC-070-03):
// it recomputes every entry hash from the exported envelopes, checks
// gapless sequence and hash-link continuity from genesis (or from
// the anchor start for post-genesis exports), and pins the terminal
// row to the anchor when one is supplied. Any failure returns a
// report carrying ALT-AUDIT-TAMPER findings plus ErrAuditTampered.
func VerifyExportedChain(r io.Reader, anchor *ChainAnchor) (*ChainReport, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: non-nil export reader is required", port.ErrInvalidInput)
	}
	br := bufio.NewReader(r)
	var events []ExportedEvent
	lineNo := 0
	for {
		line, err := br.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			lineNo++
			var ev ExportedEvent
			if jerr := json.Unmarshal([]byte(trimmed), &ev); jerr != nil {
				return nil, fmt.Errorf("audit: export line %d: %w", lineNo, jerr)
			}
			events = append(events, ev)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("audit: read export: %w", err)
		}
	}
	if len(events) == 0 {
		return nil, fmt.Errorf("%w: export contains no events", port.ErrInvalidInput)
	}

	chainKey := events[0].ChainKey
	cr := ChainReport{ChainKey: chainKey, Valid: true}
	emit := func(f TamperFinding) {
		f.AlertCode = AlertAuditTamper
		cr.Valid = false
		cr.Findings = append(cr.Findings, f)
	}

	expectedSeq := int64(1)
	expectedPrev := GenesisHash(chainKey)
	if anchor != nil && anchor.StartSeqNo > 1 {
		expectedSeq = anchor.StartSeqNo
		expectedPrev = anchor.StartPrevHash
	}
	broken := false
	for _, ev := range events {
		if ev.ChainKey != chainKey {
			if !broken {
				emit(TamperFinding{ChainKey: chainKey, SeqNo: ev.SeqNo, EventID: ev.ID, Kind: TamperMalformedRecord,
					Detail: fmt.Sprintf("mixed chain_key %q in export for chain %q at seq_no=%d", ev.ChainKey, chainKey, ev.SeqNo)})
				broken = true
			}
			continue
		}
		if ev.SeqNo != expectedSeq && !broken {
			emit(TamperFinding{ChainKey: chainKey, SeqNo: expectedSeq, EventID: ev.ID, Kind: TamperMissingSequence,
				Detail: fmt.Sprintf("gap in exported chain %q: expected seq_no=%d before observed seq_no=%d", chainKey, expectedSeq, ev.SeqNo)})
			broken = true
		}
		if !broken && ev.PrevHash != expectedPrev {
			kind := TamperPrevHashMismatch
			if ev.SeqNo == 1 {
				kind = TamperGenesisMismatch
			}
			if anchor != nil && anchor.StartSeqNo > 1 && ev.SeqNo == anchor.StartSeqNo {
				kind = TamperAnchorMismatch
			}
			emit(TamperFinding{ChainKey: chainKey, SeqNo: ev.SeqNo, EventID: ev.ID, Kind: kind,
				Detail:       fmt.Sprintf("prev_hash mismatch at exported chain %q seq_no=%d", chainKey, ev.SeqNo),
				ExpectedHash: expectedPrev, ActualHash: ev.PrevHash})
			broken = true
		}
		metaRaw := strings.TrimSpace(string(ev.Metadata))
		if metaRaw == "" {
			metaRaw = "{}"
		}
		parsedMeta, derr := decodeStrictJSONValue([]byte(metaRaw))
		if derr != nil {
			if !broken {
				emit(TamperFinding{ChainKey: chainKey, SeqNo: ev.SeqNo, EventID: ev.ID, Kind: TamperMalformedRecord,
					Detail: fmt.Sprintf("invalid exported metadata at seq_no=%d: %v", ev.SeqNo, derr)})
				broken = true
			}
			expectedSeq = ev.SeqNo + 1
			expectedPrev = ev.EntryHash
			continue
		}
		portEv := port.AuditEvent{
			ID: ev.ID, CreatedAtMs: ev.CreatedAtMs, OrgID: ev.OrgID,
			ActorKind: ev.ActorKind, ActorID: ev.ActorID, EntryPoint: ev.EntryPoint,
			EventType: ev.EventType, TargetType: ev.TargetType, TargetID: ev.TargetID,
			RequestID: ev.RequestID, MetadataJSON: metaRaw,
		}
		envBytes, cerr := CanonicalEnvelopeBytes(portEv, parsedMeta)
		if cerr != nil {
			if !broken {
				emit(TamperFinding{ChainKey: chainKey, SeqNo: ev.SeqNo, EventID: ev.ID, Kind: TamperMalformedRecord,
					Detail: fmt.Sprintf("canonicalization failure at exported seq_no=%d: %v", ev.SeqNo, cerr)})
				broken = true
			}
			expectedSeq = ev.SeqNo + 1
			expectedPrev = ev.EntryHash
			continue
		}
		computed := ComputeEntryHash(ev.ChainKey, ev.SeqNo, ev.PrevHash, envBytes)
		if computed != ev.EntryHash {
			if !broken {
				emit(TamperFinding{ChainKey: chainKey, SeqNo: ev.SeqNo, EventID: ev.ID, Kind: TamperEntryHashMismatch,
					Detail:       fmt.Sprintf("entry_hash mismatch at exported chain %q seq_no=%d", chainKey, ev.SeqNo),
					ExpectedHash: computed, ActualHash: ev.EntryHash})
				broken = true
			}
		} else if !broken {
			cr.VerifiedCount++
		}
		cr.LastSeqNo = ev.SeqNo
		cr.LastHash = ev.EntryHash
		expectedSeq = ev.SeqNo + 1
		expectedPrev = ev.EntryHash
	}

	if anchor != nil && anchor.TerminalSeqNo > 0 {
		if anchor.ChainKey != "" && anchor.ChainKey != chainKey {
			emit(TamperFinding{ChainKey: chainKey, SeqNo: cr.LastSeqNo, Kind: TamperAnchorMismatch,
				Detail: fmt.Sprintf("anchor chain %q does not match exported chain %q", anchor.ChainKey, chainKey)})
		} else if cr.LastSeqNo != anchor.TerminalSeqNo || cr.LastHash != anchor.TerminalHash {
			emit(TamperFinding{ChainKey: chainKey, SeqNo: anchor.TerminalSeqNo, Kind: TamperAnchorMismatch,
				Detail:       fmt.Sprintf("exported terminal (seq_no=%d, hash=%s) does not match witness anchor (seq_no=%d, hash=%s): tail truncated or diverged", cr.LastSeqNo, cr.LastHash, anchor.TerminalSeqNo, anchor.TerminalHash),
				ExpectedHash: anchor.TerminalHash, ActualHash: cr.LastHash})
		}
	}

	if !cr.Valid {
		return &cr, fmt.Errorf("%w: exported chain %q failed verification with %d finding(s)", ErrAuditTampered, chainKey, len(cr.Findings))
	}
	return &cr, nil
}
