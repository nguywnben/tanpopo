// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0070 / FEAT-032: Valkey-backed cluster coordination for SM-04
// breakers — shared trips with Retry-After cooldowns, the single-pod
// HALF_OPEN probe slot, and the <=10% cluster retry-storm budget. Every
// key lives under tp:v1:{<org_id>}:breaker:* so each Lua script stays on
// one cluster slot (CR-07). A nil client or any Valkey error makes the
// caller degrade to its node-local RAM breaker.
package valkey

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/nguywnben/tanpopo/internal/routing/breaker"
)

// BreakerStore implements breaker.SharedBreakerStore on Valkey Cluster.
type BreakerStore struct {
	client *Client
	now    func() time.Time
}

// NewBreakerStore constructs a Valkey-backed breaker store.
func NewBreakerStore(c *Client) *BreakerStore {
	nowFn := time.Now
	if c != nil && c.now != nil {
		nowFn = c.now
	}
	return &BreakerStore{client: c, now: nowFn}
}

var _ breaker.SharedBreakerStore = (*BreakerStore)(nil)

func breakerKey(orgID, deploymentID string) (string, error) {
	return Key(orgID, "breaker", "dep:"+deploymentID)
}

// KEYS[1]=key ARGV[1]=state_code(1 throttle,2 open) ARGV[2]=until_ms ARGV[3]=ttl_ms
// Returns {1}.
const luaBreakerTripScript = `
redis.call('HSET', KEYS[1], 'state_code', ARGV[1], 'until_ms', ARGV[2])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return {1}
`

// KEYS[1]=key ARGV[1]=now_ms
// Returns {state_code, until_ms, probe_seq, probe_until_ms, probe_in_flight}
// or {0,0,0,0,0}. Expired rows are returned as-is: the caller elects
// the single HALF_OPEN probe via AcquireProbe when until_ms has passed.
const luaBreakerGetScript = `
local vals = redis.call('HMGET', KEYS[1], 'state_code', 'until_ms', 'probe_seq', 'probe_until_ms', 'probe_owner')
if not vals[1] then return {0, 0, 0, 0, 0} end
local untilMs = tonumber(vals[2]) or 0
local probeUntilMs = tonumber(vals[4]) or 0
local inFlight = (vals[5] and probeUntilMs > tonumber(ARGV[1])) and 1 or 0
return {tonumber(vals[1]) or 0, untilMs, tonumber(vals[3]) or 0, probeUntilMs, inFlight}
`

// KEYS[1]=key ARGV[1]=now_ms ARGV[2]=owner ARGV[3]=ttl_ms
// Returns {1, seq} when the probe slot is acquired, else {0, 0}.
const luaBreakerAcquireProbeScript = `
local vals = redis.call('HMGET', KEYS[1], 'probe_owner', 'probe_until_ms', 'probe_seq')
local untilMs = tonumber(vals[2]) or 0
local nowMs = tonumber(ARGV[1])
if vals[1] and untilMs > nowMs then
  return {0, 0}
end
local seq = redis.call('HINCRBY', KEYS[1], 'probe_seq', 1)
redis.call('HSET', KEYS[1], 'probe_owner', ARGV[2], 'probe_until_ms', tostring(nowMs + tonumber(ARGV[3])))
redis.call('PEXPIRE', KEYS[1], math.max(tonumber(ARGV[3]), 60000))
return {1, seq}
`

// KEYS[1]=key ARGV[1]=owner ARGV[2]=seq
// Returns {1} when the caller's probe slot was cleared.
const luaBreakerReleaseProbeScript = `
local vals = redis.call('HMGET', KEYS[1], 'probe_owner', 'probe_seq')
if vals[1] == ARGV[1] and tonumber(vals[2]) == tonumber(ARGV[2]) then
  redis.call('HDEL', KEYS[1], 'probe_owner', 'probe_until_ms')
  return {1}
end
return {0}
`

func (s *BreakerStore) ready() error {
	if s == nil || s.client == nil || s.client.raw == nil {
		return errors.New("valkey: breaker store unavailable")
	}
	return nil
}

// GetTrip reads the shared trip for a deployment.
func (s *BreakerStore) GetTrip(ctx context.Context, orgID, deploymentID string) (breaker.SharedTrip, bool, error) {
	if err := s.ready(); err != nil {
		return breaker.SharedTrip{}, false, err
	}
	key, err := breakerKey(orgID, deploymentID)
	if err != nil {
		return breaker.SharedTrip{}, false, err
	}
	res, err := s.client.EvalLua(ctx, luaBreakerGetScript, []string{key}, strconv.FormatInt(s.now().UnixMilli(), 10))
	if err != nil {
		return breaker.SharedTrip{}, false, err
	}
	arr, err := res.AsIntSlice()
	if err != nil || len(arr) < 5 {
		return breaker.SharedTrip{}, false, fmt.Errorf("valkey: unexpected breaker get reply")
	}
	if arr[0] == 0 {
		return breaker.SharedTrip{}, false, nil
	}
	state := breaker.StateCircuitOpenUnhealthy
	if arr[0] == 1 {
		state = breaker.StateThrottledCooldown
	}
	return breaker.SharedTrip{
		State:         state,
		UntilUnixMs:   arr[1],
		ProbeSeq:      uint64(arr[2]),
		ProbeUntilMs:  arr[3],
		ProbeInFlight: arr[4] == 1,
	}, true, nil
}

// Trip records a shared trip/cooldown with a TTL covering the cooldown.
func (s *BreakerStore) Trip(ctx context.Context, orgID, deploymentID string, trip breaker.SharedTrip) error {
	if err := s.ready(); err != nil {
		return err
	}
	key, err := breakerKey(orgID, deploymentID)
	if err != nil {
		return err
	}
	code := int64(2)
	if trip.State == breaker.StateThrottledCooldown {
		code = 1
	}
	ttlMs := trip.UntilUnixMs - s.now().UnixMilli()
	if ttlMs < 1000 {
		ttlMs = 1000
	}
	_, err = s.client.EvalLua(ctx, luaBreakerTripScript, []string{key},
		strconv.FormatInt(code, 10),
		strconv.FormatInt(trip.UntilUnixMs, 10),
		strconv.FormatInt(ttlMs+5000, 10))
	return err
}

// AcquireProbe atomically claims the single cluster HALF_OPEN probe slot.
func (s *BreakerStore) AcquireProbe(ctx context.Context, orgID, deploymentID, nodeID string, ttl time.Duration) (uint64, bool, error) {
	if err := s.ready(); err != nil {
		return 0, false, err
	}
	if nodeID == "" {
		nodeID = "unknown-node"
	}
	key, err := breakerKey(orgID, deploymentID)
	if err != nil {
		return 0, false, err
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 30000
	}
	res, err := s.client.EvalLua(ctx, luaBreakerAcquireProbeScript, []string{key},
		strconv.FormatInt(s.now().UnixMilli(), 10), nodeID, strconv.FormatInt(ttlMs, 10))
	if err != nil {
		return 0, false, err
	}
	arr, err := res.AsIntSlice()
	if err != nil || len(arr) < 2 {
		return 0, false, fmt.Errorf("valkey: unexpected breaker probe reply")
	}
	if arr[0] != 1 {
		return 0, false, nil
	}
	return uint64(arr[1]), true, nil
}

// ReleaseProbe clears the caller's probe slot (owner+seq checked in Lua).
func (s *BreakerStore) ReleaseProbe(ctx context.Context, orgID, deploymentID, nodeID string, seq uint64) error {
	if err := s.ready(); err != nil {
		return err
	}
	key, err := breakerKey(orgID, deploymentID)
	if err != nil {
		return err
	}
	_, err = s.client.EvalLua(ctx, luaBreakerReleaseProbeScript, []string{key},
		nodeID, strconv.FormatUint(seq, 10))
	return err
}

// Clear deletes the shared trip (probe success / manual reset).
func (s *BreakerStore) Clear(ctx context.Context, orgID, deploymentID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	key, err := breakerKey(orgID, deploymentID)
	if err != nil {
		return err
	}
	_, err = s.client.EvalLua(ctx, "return redis.call('DEL', KEYS[1])", []string{key})
	return err
}

// KEYS[1]=key ARGV[1]=now_ms. Deletes only when until_ms has passed,
// so a re-trip landing between GetTrip and clear is never wiped.
const luaBreakerClearExpiredScript = `
local untilMs = tonumber(redis.call('HGET', KEYS[1], 'until_ms'))
if untilMs and untilMs <= tonumber(ARGV[1]) then
  redis.call('DEL', KEYS[1])
  return {1}
end
return {0}
`

// ClearExpired conditionally deletes an expired shared trip.
func (s *BreakerStore) ClearExpired(ctx context.Context, orgID, deploymentID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	key, err := breakerKey(orgID, deploymentID)
	if err != nil {
		return err
	}
	_, err = s.client.EvalLua(ctx, luaBreakerClearExpiredScript, []string{key}, strconv.FormatInt(s.now().UnixMilli(), 10))
	return err
}

// KEYS[1]=key ARGV[1]=max_retries ARGV[2]=window_ms
// Returns {1, count} when the retry is admitted, else {0, count}.
const luaRetryBudgetScript = `
local cur = redis.call('INCR', KEYS[1])
if cur == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
if cur <= tonumber(ARGV[1]) then
  return {1, cur}
end
return {0, cur}
`

// RetryBudget is the cluster-shared <=10% retry-storm ceiling
// (BR-032-02) backed by one Valkey counter per org per window.
type RetryBudget struct {
	client       *Client
	maxPerWindow int64
	window       time.Duration
	fallback     breaker.RetryBudget
}

// NewRetryBudget constructs the Valkey-backed retry budget. On Valkey
// outage it degrades to a node-local proportional share
// (maxPerWindow/replicas, minimum 1) instead of failing open.
func NewRetryBudget(c *Client, maxPerWindow int64, window time.Duration, replicas int64) *RetryBudget {
	if window <= 0 {
		window = time.Minute
	}
	if replicas < 1 {
		replicas = 1
	}
	localMax := maxPerWindow / replicas
	if maxPerWindow > 0 && localMax < 1 {
		localMax = 1
	}
	return &RetryBudget{
		client:       c,
		maxPerWindow: maxPerWindow,
		window:       window,
		fallback:     breaker.NewLocalRetryBudget(localMax, window, nil),
	}
}

var _ breaker.RetryBudget = (*RetryBudget)(nil)

// AllowRetry consumes one cluster retry token when budget remains.
func (r *RetryBudget) AllowRetry(ctx context.Context, orgID string) (bool, error) {
	if r == nil || r.maxPerWindow <= 0 {
		return false, nil
	}
	key, err := Key(orgID, "breaker", "retrybudget")
	if err != nil {
		return false, err
	}
	if r.client == nil || r.client.raw == nil {
		return r.fallback.AllowRetry(ctx, orgID)
	}
	res, err := r.client.EvalLua(ctx, luaRetryBudgetScript, []string{key},
		strconv.FormatInt(r.maxPerWindow, 10),
		strconv.FormatInt(r.window.Milliseconds(), 10))
	if err != nil {
		if IsCrossSlotError(err) {
			return false, fmt.Errorf("%w: %v", ErrCrossOrgKeyViolation, err)
		}
		return r.fallback.AllowRetry(ctx, orgID)
	}
	arr, err := res.AsIntSlice()
	if err != nil || len(arr) < 1 {
		return r.fallback.AllowRetry(ctx, orgID)
	}
	return arr[0] == 1, nil
}
