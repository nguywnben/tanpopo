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
// (default 5000us); each grant debits one quantum immediately and
// completion refunds it net of elapsed wall time, so fast calls cost
// ~0 and slow calls push the tenant deficit negative. A tenant whose
// deficit is exhausted waits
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
	s.advanceLocked(false)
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
		s.pruneTenantLocked(ticket.org)
		s.advanceLocked(false)
		s.mu.Unlock()
		return nil, ctx.Err()
	}

	var once sync.Once
	return func(elapsed time.Duration) {
		once.Do(func() {
			s.mu.Lock()
			s.inflight[org]--
			// Grant-time debit is refunded net of actual elapsed:
			// fast calls return most of the quantum, slow calls push
			// the tenant deficit negative so siblings catch up.
			s.deficit[org] += s.quantum - elapsed
			if len(s.queues[org]) == 0 {
				s.deficit[org] = 0
			}
			s.pruneTenantLocked(org)
			s.advanceLocked(true)
			s.mu.Unlock()
		})
	}, nil
}

// pruneTenantLocked drops bookkeeping for a fully drained tenant
// (empty queue, zero inflight) so org churn cannot grow maps forever.
// Caller must hold s.mu; safe to call repeatedly.
func (s *DRRScheduler) pruneTenantLocked(org string) {
	if len(s.queues[org]) > 0 || s.inflight[org] > 0 {
		return
	}
	delete(s.queues, org)
	delete(s.deficit, org)
	delete(s.inflight, org)
	delete(s.visited, org)
	for i, o := range s.order {
		if o == org {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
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

// visitRoundLocked credits +quantum to each queued tenant not yet
// visited this round (first-seen order) and grants queued tickets
// while the tenant deficit covers one quantum, debiting one quantum
// per grant. Caller must hold s.mu.
func (s *DRRScheduler) visitRoundLocked() {
	for _, org := range s.order {
		if s.visited[org] || len(s.queues[org]) == 0 {
			continue
		}
		s.visited[org] = true
		s.deficit[org] += s.quantum
		for len(s.queues[org]) > 0 && s.deficit[org] >= s.quantum {
			ticket := s.queues[org][0]
			s.queues[org] = s.queues[org][1:]
			if ticket.cancelled {
				continue
			}
			s.deficit[org] -= s.quantum
			ticket.granted = true
			s.inflight[org]++
			close(ticket.ch)
		}
	}
}

// roundCompleteLocked reports whether every queued tenant was
// visited this round. Caller must hold s.mu.
func (s *DRRScheduler) roundCompleteLocked() bool {
	for org, q := range s.queues {
		if len(q) > 0 && !s.visited[org] {
			return false
		}
	}
	return true
}

// advanceLocked drives DRR admission after an enqueue/cancel
// (fromRelease=false) or a completion release (fromRelease=true).
// Rounds never mint credit inside a single trigger beyond one visit
// per tenant: a fresh round begins only on a release event (exactly
// one per release) or via the idle fast-forward below. Caller must
// hold s.mu.
func (s *DRRScheduler) advanceLocked(fromRelease bool) {
	s.visitRoundLocked()
	if !s.anyQueueLocked() || !s.roundCompleteLocked() {
		return
	}
	if s.totalInflightLocked() == 0 {
		// Idle fast-forward: stale (possibly negative) deficits must
		// not stall an otherwise empty system. Reset queued deficits
		// and run one fresh round; further grants await releases.
		for org := range s.deficit {
			if len(s.queues[org]) > 0 {
				s.deficit[org] = 0
			}
		}
		s.visited = make(map[string]bool)
		s.visitRoundLocked()
		return
	}
	if fromRelease {
		s.visited = make(map[string]bool)
		s.visitRoundLocked()
	}
}
