// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tombstone

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// FileJournal is the Mode A local-disk TombstoneWitnessPort: one canonical
// JCS JSON file per sequence under <dir>/witness/{seq:020d}.jcs.json,
// created with O_EXCL conditional-put semantics mirroring the external
// PUT If-None-Match:"*" step. This boundary is non-Byzantine: it prevents
// accidental rollback of .tpop.enc/sqlite restores, not whole-disk snapshot
// reverts (ADR-CAND-27 Mode A disclosure; Mode D uses WORM storage).
type FileJournal struct {
	dir string // <root>/witness
}

// NewFileJournal constructs a file journal rooted at dir (created lazily on
// first Append; mkdir 0700).
func NewFileJournal(dir string) *FileJournal {
	return &FileJournal{dir: filepath.Join(dir, "witness")}
}

func entryFileName(seq int64) string {
	return fmt.Sprintf("%020d.jcs.json", seq)
}

func parseEntryFileName(name string) (int64, bool) {
	if !strings.HasSuffix(name, ".jcs.json") {
		return 0, false
	}
	stem := strings.TrimSuffix(name, ".jcs.json")
	seq, err := strconv.ParseInt(stem, 10, 64)
	if err != nil || seq < 1 {
		return 0, false
	}
	return seq, true
}

// Entries reads every journal file in sequence order. Unparseable files
// fail closed (a torn write must never read as a shorter valid journal).
func (j *FileJournal) Entries(_ context.Context) ([]Entry, error) {
	if _, err := os.Stat(j.dir); os.IsNotExist(err) {
		return nil, nil
	}
	des, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, fmt.Errorf("read witness journal dir: %w", err)
	}
	type located struct {
		seq int64
		e   Entry
	}
	var found []located
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		seq, ok := parseEntryFileName(de.Name())
		if !ok {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(j.dir, de.Name()))
		if err != nil {
			return nil, fmt.Errorf("read witness entry %s: %w", de.Name(), err)
		}
		e, err := entryFromMapBytes(raw)
		if err != nil {
			return nil, fmt.Errorf("parse witness entry %s: %w", de.Name(), err)
		}
		if e.Seq != seq {
			return nil, fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, seq)
		}
		found = append(found, located{seq: seq, e: e})
	}
	sort.Slice(found, func(i, k int) bool { return found[i].seq < found[k].seq })
	out := make([]Entry, len(found))
	for i, f := range found {
		out[i] = f.e
	}
	return out, nil
}

// Append conditionally writes e at its sequence file (O_EXCL).
func (j *FileJournal) Append(ctx context.Context, e Entry) error {
	entries, err := j.Entries(ctx)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		head := entries[len(entries)-1]
		if e.Seq == head.Seq {
			// Identical retry only: recompute the commitment so a copy
			// with mutated content but a stale EntrySHA256 field cannot
			// sneak past the idempotency check.
			if recomputed, cerr := ComputeEntrySHA256(e); cerr == nil && recomputed == head.EntrySHA256 {
				return nil
			}
			return fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, e.Seq)
		}
		if e.Seq != head.Seq+1 {
			return fmt.Errorf("%w: want %d got %d", ErrWitnessSequenceGap, head.Seq+1, e.Seq)
		}
	} else if e.Seq != 1 {
		return fmt.Errorf("%w: want 1 got %d", ErrWitnessSequenceGap, e.Seq)
	}
	if err := os.MkdirAll(j.dir, 0o700); err != nil {
		return fmt.Errorf("create witness journal dir: %w", err)
	}
	// EntrySHA256 cannot appear inside its own hash input (fullMap), so it
	// is persisted as a sibling field and restored by entryFromMap.
	persisted := fullMap(e)
	persisted["entry_sha256"] = e.EntrySHA256
	b, err := canonicalBytes(persisted)
	if err != nil {
		return fmt.Errorf("canonicalize witness entry: %w", err)
	}
	path := filepath.Join(j.dir, entryFileName(e.Seq))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, e.Seq)
		}
		return fmt.Errorf("create witness entry file: %w", err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write witness entry: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync witness entry: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close witness entry: %w", err)
	}
	return nil
}

func entryFromMapBytes(raw []byte) (Entry, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return Entry{}, err
	}
	return entryFromMap(m)
}

func entryFromMap(m map[string]any) (Entry, error) {
	e := Entry{
		Kind:            EntryKind(strAt(m, "kind")),
		InstanceID:      strAt(m, "instance_id"),
		SignerKeyID:     strAt(m, "signer_key_id"),
		SignatureB64:    strAt(m, "signature_b64"),
		NewKeyPoPSigB64: strAt(m, "new_key_pop_sig_b64"),
		PrevEntrySHA256: strAt(m, "prev_entry_sha256"),
	}
	e.Seq = int64At(m, "seq")
	e.OccurredAtMs = int64At(m, "occurred_at_ms")
	e.EntrySHA256 = strAt(m, "entry_sha256")
	if p, ok := m["payload"].(map[string]any); ok {
		e.Payload = normalizeNumbers(p).(map[string]any)
	}
	if cos, ok := m["cosigners"].([]any); ok {
		for _, ci := range cos {
			cm, ok := ci.(map[string]any)
			if !ok {
				continue
			}
			e.Cosigners = append(e.Cosigners, Cosignature{
				KeyID:     strAt(cm, "key_id"),
				PubKeyB64: strAt(cm, "pubkey_b64"),
				SigB64:    strAt(cm, "sig_b64"),
			})
		}
	}
	return e, nil
}

func strAt(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func int64At(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case json.Number:
		n, _ := v.Int64()
		return n
	default:
		return 0
	}
}

// normalizeNumbers rewrites integral float64 JSON numbers to int64 so
// re-canonicalization after a disk round-trip is byte-stable.
func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeNumbers(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeNumbers(val)
		}
		return t
	case float64:
		if t == float64(int64(t)) {
			return int64(t)
		}
		return t
	default:
		return v
	}
}

// FileAnchor is the Mode A local-file WitnessTipAnchorPort: a single JSON
// anchor file replaced atomically (tmp + rename + fsync) on each monotonic
// Advance.
type FileAnchor struct {
	path string
	mu   sync.Mutex
}

// NewFileAnchor constructs a file anchor at path (parent dir created on
// first Advance).
func NewFileAnchor(path string) *FileAnchor {
	return &FileAnchor{path: path}
}

// Load returns the stored anchor, or nil when absent.
func (a *FileAnchor) Load(_ context.Context) (*Anchor, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.loadLocked()
}

func (a *FileAnchor) loadLocked() (*Anchor, error) {
	raw, err := os.ReadFile(a.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read witness anchor: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse witness anchor: %w", err)
	}
	return &Anchor{
		MinRequiredSeq: int64At(m, "min_required_seq"),
		HeadSHA256:     strAt(m, "head_sha256"),
		UpdatedAtMs:    int64At(m, "updated_at_ms"),
	}, nil
}

// Advance applies the monotonic anchor rules and persists atomically.
func (a *FileAnchor) Advance(_ context.Context, minRequiredSeq int64, headSHA256 string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	current, err := a.loadLocked()
	if err != nil {
		return err
	}
	next, err := advanceAnchor(current, minRequiredSeq, headSHA256, DefaultNowMs())
	if err != nil {
		return err
	}
	if current != nil && next == current {
		return nil
	}
	if dir := filepath.Dir(a.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create witness anchor dir: %w", err)
		}
	}
	b, err := canonicalBytes(map[string]any{
		"min_required_seq": next.MinRequiredSeq,
		"head_sha256":      next.HeadSHA256,
		"updated_at_ms":    next.UpdatedAtMs,
	})
	if err != nil {
		return fmt.Errorf("canonicalize witness anchor: %w", err)
	}
	tmp := a.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create witness anchor tmp: %w", err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write witness anchor: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync witness anchor: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close witness anchor: %w", err)
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return fmt.Errorf("replace witness anchor: %w", err)
	}
	return nil
}
