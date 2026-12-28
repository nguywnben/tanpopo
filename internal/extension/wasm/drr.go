// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package wasm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TP-IMP-0085 / DOM-17 §2.1 Deficit Round-Robin (DRR) multi-tenant
// scheduler (ARCH-014, NFR-004): when every warm pool slot for an
// extension is busy, waiting callers enqueue per tenant (orgID) and
// are serviced in rounds. Each visit credits the tenant Quantum
// (default 5000us) of wall-execution deficit; completed calls debit
// their elapsed wall time. A tenant whose deficit is exhausted waits
// for the next round while sibling tenants keep making progress, so
// one noisy tenant cannot starve siblings' pool slots. Queues shed
// load beyond maxWaitingPerOrg (default 128) with HTTP 429
// extension_sandbox_queue_saturated + Retry-After: 1.
//
// Idle fast-forward: when no call is in flight anywhere, deficits of
// queued tenants reset to zero before the next round. Deficit only
// throttles under contention — an otherwise idle system never stalls
// behind stale accounting.

const (
	// DefaultDRRQuantum is the per-round wall-execution credit.
	DefaultDRRQuantum = 5000 * time.Microsecond
	// DefaultDRRMaxWaitingPerOrg caps queued waiters per tenant.
	DefaultDRRMaxWaitingPerOrg = 128
	// drrMaxRoundsPerAdvance bounds scheduler passes per trigger.
	drrMaxRoundsPerAdvance = 10000
)

// ErrDRRQueueSaturated indicates a tenant queue exceeded its waiting cap.
var ErrDRRQueueSaturated = errors.New("extension: sandbox queue saturated")

// QueueSaturatedError is the canonical 429 DRR shedding error.
type QueueSaturatedError struct {
	OrgID string
}

func (e *QueueSaturatedError) Error() string {
	return fmt.Sprintf("%s: tenant %q waiting queue full", ErrDRRQueueSaturated.Error(), e.OrgID)
}

// Unwrap links to ErrDRRQueueSaturated for errors.Is checks.
func (e *QueueSaturatedError) Unwrap() error { return ErrDRRQueueSaturated }

// HTTPStatus returns canonical HTTP 429.
func (e *QueueSaturatedError) HTTPStatus() int { return http.StatusTooManyRequests }

// CanonicalCode returns extension_sandbox_queue_saturated.
func (e *QueueSaturatedError) CanonicalCode() string {
	return "extension_sandbox_queue_saturated"
}

// RetryAfter returns the canonical Retry-After hint (1s).
func (e *QueueSaturatedError) RetryAfter() time.Duration { return time.Second }

// DRRConfig configures a DRRScheduler. Zero fields take defaults.
type DRRConfig struct {
	Quantum          time.Duration
	MaxWaitingPerOrg int
}

// DRRScheduler admits pooled extension calls with per-tenant deficit
// round-robin fairness. Safe for concurrent use.
type DRRScheduler struct {
	quantum    time.Duration
	maxWaiting int

	mu       sync.Mutex
	order    []string // first-seen tenant order (round visit order)
	queues   map[string][]*drrTicket
	deficit  map[string]time.Duration
	inflight map[string]int
	visited  map[string]bool
}

type drrTicket struct {
	org       string
	ch        chan struct{}
	granted   bool
	cancelled bool
}

// NewDRRScheduler builds a scheduler with spec defaults (5000us
// quantum, 128 waiters per tenant) unless overridden.
func NewDRRScheduler(cfg DRRConfig) *DRRScheduler {
	quantum := cfg.Quantum
	if quantum <= 0 {
		quantum = DefaultDRRQuantum
	}
	maxWaiting := cfg.MaxWaitingPerOrg
	if maxWaiting <= 0 {
		maxWaiting = DefaultDRRMaxWaitingPerOrg
	}
	return &DRRScheduler{
		quantum:    quantum,
		maxWaiting: maxWaiting,
		queues:     make(map[string][]*drrTicket),
		deficit:    make(map[string]time.Duration),
		inflight:   make(map[string]int),
		visited:    make(map[string]bool),
	}
}

// normalizeOrg folds blank tenant IDs onto the shared default queue so
// unscoped internal calls still get fair, bounded admission.
func normalizeOrg(orgID string) string {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return "default"
	}
	return orgID
}

// Waiting reports queued (not yet granted) waiters for a tenant.
func (s *DRRScheduler) Waiting(orgID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queues[normalizeOrg(orgID)])
}

// Acquire blocks until the caller's tenant turn arrives or ctx ends.
// On grant it returns an idempotent release func; callers must invoke
// it with the call's wall-execution elapsed time so DRR accounting
// debits the tenant deficit. Saturation fails fast (never blocks).
func (s *DRRScheduler) Acquire(ctx context.Context, orgID string) (func(time.Duration), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	org := normalizeOrg(orgID)
	ticket := &drrTicket{org: org, ch: make(chan struct{})}

	s.mu.Lock()
	if len(s.queues[org]) >= s.maxWaiting {
		s.mu.Unlock()
		return nil, &QueueSaturatedError{OrgID: org}
	}
	if _, seen := s.deficit[org]; !seen {
		s.order = append(s.order, org)
		s.deficit[org] = 0
	}
	s.queues[org] = append(s.queues[org], ticket)
	s.advanceLocked()
	s.mu.Unlock()

	select {
	case <-ticket.ch:
	case <-ctx.Done():
		s.mu.Lock()
		if ticket.granted {
			s.mu.Unlock()
			break
		}
		ticket.cancelled = true
		s.removeTicketLocked(ticket)
		s.advanceLocked()
		s.mu.Unlock()
		return nil, ctx.Err()
	}

	var once sync.Once
	return func(elapsed time.Duration) {
		once.Do(func() {
			s.mu.Lock()
			s.inflight[org]--
			s.deficit[org] -= elapsed
			if len(s.queues[org]) == 0 {
				s.deficit[org] = 0
			}
			s.advanceLocked()
			s.mu.Unlock()
		})
	}, nil
}

func (s *DRRScheduler) removeTicketLocked(t *drrTicket) {
	q := s.queues[t.org]
	for i, queued := range q {
		if queued == t {
			s.queues[t.org] = append(q[:i], q[i+1:]...)
			return
		}
	}
}

// totalInflightLocked sums granted-not-released calls across tenants.
func (s *DRRScheduler) totalInflightLocked() int {
	total := 0
	for _, n := range s.inflight {
		total += n
	}
	return total
}

// anyQueueLocked reports whether any tenant has queued waiters.
func (s *DRRScheduler) anyQueueLocked() bool {
	for _, q := range s.queues {
		if len(q) > 0 {
			return true
		}
	}
	return false
}

// advanceLocked runs DRR rounds until no grant progress is possible
// without a future release trigger. Caller must hold s.mu.
func (s *DRRScheduler) advanceLocked() {
	for round := 0; round < drrMaxRoundsPerAdvance; round++ {
		grantedAny := false
		// One visit per queued tenant this round, in first-seen order.
		for _, org := range s.order {
			if s.visited[org] || len(s.queues[org]) == 0 {
				continue
			}
			s.visited[org] = true
			s.deficit[org] += s.quantum
			for len(s.queues[org]) > 0 && s.deficit[org] > 0 {
				ticket := s.queues[org][0]
				s.queues[org] = s.queues[org][1:]
				if ticket.cancelled {
					continue
				}
				ticket.granted = true
				s.inflight[org]++
				close(ticket.ch)
				grantedAny = true
			}
		}
		if !s.anyQueueLocked() {
			return
		}
		// Round complete. Start a new round while progress was made;
		// otherwise wait for a release to retrigger (or fast-forward
		// when the system is fully idle so accounting cannot stall).
		if !grantedAny && s.totalInflightLocked() > 0 {
			return
		}
		if !grantedAny {
			for org := range s.deficit {
				if len(s.queues[org]) > 0 {
					s.deficit[org] = 0
				}
			}
		}
		s.visited = make(map[string]bool)
	}
}
