// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tombstone

import (
	"context"
	"fmt"
	"sync"
)

// MemoryJournal is an in-process Journal for tests and ephemeral instances.
// Append enforces the conditional-put contract: only head+1 (or an identical
// retry of the head) is accepted.
type MemoryJournal struct {
	mu      sync.Mutex
	entries []Entry
}

// NewMemoryJournal constructs an empty in-memory journal.
func NewMemoryJournal() *MemoryJournal { return &MemoryJournal{} }

// Entries returns a copy of the journal in append order.
func (j *MemoryJournal) Entries(_ context.Context) ([]Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Entry, len(j.entries))
	copy(out, j.entries)
	return out, nil
}

// Append conditionally appends e at head+1.
func (j *MemoryJournal) Append(_ context.Context, e Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.entries) > 0 {
		head := j.entries[len(j.entries)-1]
		if e.Seq == head.Seq {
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
	j.entries = append(j.entries, e)
	return nil
}

// MemoryAnchor is an in-process TipAnchorPort for tests.
type MemoryAnchor struct {
	mu sync.Mutex
	a  *Anchor
}

// NewMemoryAnchor constructs an empty in-memory anchor.
func NewMemoryAnchor() *MemoryAnchor { return &MemoryAnchor{} }

// Load returns the current anchor, or nil when absent.
func (a *MemoryAnchor) Load(_ context.Context) (*Anchor, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.a == nil {
		return nil, nil
	}
	cp := *a.a
	return &cp, nil
}

// Advance applies the monotonic anchor rules.
func (a *MemoryAnchor) Advance(_ context.Context, minRequiredSeq int64, headSHA256 string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next, err := advanceAnchor(a.a, minRequiredSeq, headSHA256, DefaultNowMs())
	if err != nil {
		return err
	}
	a.a = next
	return nil
}

// advanceAnchor is the shared monotonicity rule for every TipAnchorPort:
// never regress the sequence, never fork the hash at the same sequence,
// identical advances are idempotent.
func advanceAnchor(current *Anchor, minRequiredSeq int64, headSHA256 string, nowMs int64) (*Anchor, error) {
	if minRequiredSeq < 1 {
		return nil, fmt.Errorf("%w: anchor seq must be >= 1", ErrWitnessSequenceGap)
	}
	if current == nil {
		return &Anchor{MinRequiredSeq: minRequiredSeq, HeadSHA256: headSHA256, UpdatedAtMs: nowMs}, nil
	}
	switch {
	case minRequiredSeq < current.MinRequiredSeq:
		return nil, fmt.Errorf("%w: anchor regression %d < %d", ErrWitnessForkDetected, minRequiredSeq, current.MinRequiredSeq)
	case minRequiredSeq == current.MinRequiredSeq && headSHA256 != current.HeadSHA256:
		return nil, fmt.Errorf("%w at seq %d", ErrWitnessForkDetected, minRequiredSeq)
	case minRequiredSeq == current.MinRequiredSeq:
		return current, nil
	default:
		return &Anchor{MinRequiredSeq: minRequiredSeq, HeadSHA256: headSHA256, UpdatedAtMs: nowMs}, nil
	}
}
