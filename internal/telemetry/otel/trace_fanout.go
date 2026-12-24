// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package otel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
)

// TraceFrame is the metadata-only live-tail unit (FEAT-053). It carries no
// prompt, completion, tool-argument, or payload bytes: only the recorded
// request metadata and the normalized canonical waterfall stages.
type TraceFrame struct {
	NodeID          string           `json:"node_id,omitempty"`
	OrgID           string           `json:"org_id"`
	ProjectID       string           `json:"project_id"`
	EnvID           string           `json:"env_id,omitempty"`
	RequestID       string           `json:"request_id"`
	EntryPoint      string           `json:"entry_point,omitempty"`
	RouteSlug       string           `json:"route_slug,omitempty"`
	HTTPStatus      int              `json:"http_status"`
	ErrorCode       string           `json:"error_code,omitempty"`
	TTFTMs          *int64           `json:"ttft_ms,omitempty"`
	DurationMs      int64            `json:"duration_ms"`
	CreatedAtMs     int64            `json:"created_at_ms"`
	WaterfallStages []WaterfallStage `json:"waterfall_stages,omitempty"`
}

// FanoutEvent is one delivery on a trace subscription. Dropped frames are
// reported separately via TraceSubscription.Dropped so the SSE layer can
// emit a coalesced count frame instead of blocking the publisher.
type FanoutEvent struct {
	Frame *TraceFrame
}

// traceSubscriptionBuffer bounds each subscriber queue; publishers never
// block on a slow consumer (FEAT-053 BR-053-02).
const traceSubscriptionBuffer = 64

// TraceSubscription is a handle on one fanout subscription.
type TraceSubscription struct {
	Events      <-chan FanoutEvent
	dropped     *atomic.Int64
	unsubscribe func()
	closeOnce   sync.Once
}

// Dropped returns and resets the count of frames coalesced (dropped)
// because this subscriber's buffer was full.
func (s *TraceSubscription) Dropped() int64 {
	if s == nil || s.dropped == nil {
		return 0
	}
	return s.dropped.Swap(0)
}

// Close idempotently detaches the subscription.
func (s *TraceSubscription) Close() {
	if s == nil || s.unsubscribe == nil {
		return
	}
	s.closeOnce.Do(s.unsubscribe)
}

// TraceFanout publishes recorded trace frames to live-tail subscribers.
// PublishTrace must never block the recording hot path.
type TraceFanout interface {
	PublishTrace(ctx context.Context, frame TraceFrame)
	Subscribe(orgID string) *TraceSubscription
	// LocalOnly reports whether delivery is confined to this process
	// (no cross-node relay). The SSE layer emits a
	// degraded_local_node_only frame in that mode.
	LocalOnly() bool
}

// TraceFanoutChannel returns the Valkey Pub/Sub channel for one org's
// trace frames. Org IDs are validated to a conservative segment alphabet
// so a crafted org ID cannot inject channel separators.
func TraceFanoutChannel(orgID string) (string, bool) {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" || len(orgID) > 64 {
		return "", false
	}
	for _, r := range orgID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return "", false
		}
	}
	return "tanpopo:traces:v1:" + orgID, true
}

func newTraceNodeID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "local"
	}
	return hex.EncodeToString(b[:])
}

type traceHubSubscriber struct {
	ch      chan FanoutEvent
	dropped atomic.Int64
}

// traceHub is the shared in-process subscriber registry. Delivery is
// non-blocking under a read lock; unsubscribe takes the write lock before
// closing the channel, so sends never race a close.
type traceHub struct {
	mu   sync.RWMutex
	subs map[string]map[*traceHubSubscriber]struct{}
}

func newTraceHub() *traceHub {
	return &traceHub{subs: make(map[string]map[*traceHubSubscriber]struct{})}
}

func (h *traceHub) deliver(frame TraceFrame) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for sub := range h.subs[frame.OrgID] {
		cp := frame
		select {
		case sub.ch <- FanoutEvent{Frame: &cp}:
		default:
			sub.dropped.Add(1)
		}
	}
}

func (h *traceHub) subscribe(orgID string) *traceHubSubscriber {
	sub := &traceHubSubscriber{ch: make(chan FanoutEvent, traceSubscriptionBuffer)}
	h.mu.Lock()
	if h.subs[orgID] == nil {
		h.subs[orgID] = make(map[*traceHubSubscriber]struct{})
	}
	h.subs[orgID][sub] = struct{}{}
	h.mu.Unlock()
	return sub
}

func (h *traceHub) unsubscribe(orgID string, sub *traceHubSubscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs[orgID], sub)
	close(sub.ch)
}

func (h *traceHub) subscription(orgID string, extraCleanup func()) *TraceSubscription {
	sub := h.subscribe(orgID)
	return &TraceSubscription{
		Events:  sub.ch,
		dropped: &sub.dropped,
		unsubscribe: func() {
			h.unsubscribe(orgID, sub)
			if extraCleanup != nil {
				extraCleanup()
			}
		},
	}
}

// LocalTraceFanout is the in-process fanout. It delivers frames only to
// subscribers of the same process, so SSE consumers receive a
// degraded_local_node_only notice (single-node posture).
type LocalTraceFanout struct {
	hub *traceHub
}

func NewLocalTraceFanout() *LocalTraceFanout {
	return &LocalTraceFanout{hub: newTraceHub()}
}

func (f *LocalTraceFanout) LocalOnly() bool { return true }

func (f *LocalTraceFanout) PublishTrace(_ context.Context, frame TraceFrame) {
	if f == nil {
		return
	}
	f.hub.deliver(frame)
}

func (f *LocalTraceFanout) Subscribe(orgID string) *TraceSubscription {
	if f == nil {
		return nil
	}
	return f.hub.subscription(orgID, nil)
}

// ValkeyPubSub is the minimal cluster relay surface the fanout needs; the
// composition root adapts internal/cluster/valkey.Client to it.
type ValkeyPubSub interface {
	Publish(ctx context.Context, channel, payload string) error
	Subscribe(ctx context.Context, channel string, handler func(payload string)) error
}

// ValkeyTraceFanout relays frames across nodes via Valkey Pub/Sub while
// also delivering locally-originated frames to same-process subscribers.
// Frames carry the publisher node ID so a node's own Valkey echo is not
// delivered twice. When the relay subscribe loop ends (Valkey loss), the
// subscription channel closes; the SSE layer surfaces a
// degraded_local_node_only frame in that posture.
type ValkeyTraceFanout struct {
	relay    ValkeyPubSub
	nodeID   string
	hub      *traceHub
	replay   map[string]context.CancelFunc
	subs     map[string]int
	replayMu sync.Mutex
}

func NewValkeyTraceFanout(relay ValkeyPubSub) *ValkeyTraceFanout {
	if relay == nil {
		return nil
	}
	return &ValkeyTraceFanout{
		relay:  relay,
		nodeID: newTraceNodeID(),
		hub:    newTraceHub(),
		replay: make(map[string]context.CancelFunc),
		subs:   make(map[string]int),
	}
}

func (f *ValkeyTraceFanout) LocalOnly() bool { return false }

func (f *ValkeyTraceFanout) PublishTrace(ctx context.Context, frame TraceFrame) {
	if f == nil {
		return
	}
	frame.NodeID = f.nodeID
	f.hub.deliver(frame)
	channel, ok := TraceFanoutChannel(frame.OrgID)
	if !ok {
		return
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_ = f.relay.Publish(ctx, channel, string(payload))
}

func (f *ValkeyTraceFanout) Subscribe(orgID string) *TraceSubscription {
	if f == nil {
		return nil
	}
	channel, ok := TraceFanoutChannel(orgID)
	if !ok {
		return nil
	}
	f.ensureRelay(orgID, channel)
	f.replayMu.Lock()
	f.subs[orgID]++
	f.replayMu.Unlock()
	return f.hub.subscription(orgID, func() {
		f.replayMu.Lock()
		f.subs[orgID]--
		if f.subs[orgID] <= 0 {
			delete(f.subs, orgID)
			if cancel, ok := f.replay[orgID]; ok {
				cancel()
			}
		}
		f.replayMu.Unlock()
	})
}

// ensureRelay starts one shared Valkey subscription loop per org channel.
// The loop feeds the local hub; frames echoed from this node are dropped
// because PublishTrace already delivered them locally. Subscription
// attaches asynchronously: frames published before the loop subscribes
// are missed, matching standard Pub/Sub semantics.
func (f *ValkeyTraceFanout) ensureRelay(orgID, channel string) {
	f.replayMu.Lock()
	if _, exists := f.replay[orgID]; exists {
		f.replayMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.replay[orgID] = cancel
	f.replayMu.Unlock()
	go func() {
		defer func() {
			f.replayMu.Lock()
			delete(f.replay, orgID)
			f.replayMu.Unlock()
		}()
		_ = f.relay.Subscribe(ctx, channel, func(payload string) {
			var frame TraceFrame
			if err := json.Unmarshal([]byte(payload), &frame); err != nil {
				return
			}
			if frame.NodeID == f.nodeID || frame.OrgID != orgID {
				return
			}
			f.hub.deliver(frame)
		})
	}()
}
