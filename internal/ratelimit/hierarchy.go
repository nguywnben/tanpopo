// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0070 / FEAT-034 (DOM-05, NFR-004): hierarchical tenant
// bulkheads Org -> OrgUnit -> Project -> VirtualKey over RPM, TPM,
// concurrent streams, and inflight input bytes, with monotonic-ceiling
// validation (422 monotonic_ceiling_violation) and priority concurrency
// load shedding: BATCH_BACKFILL sheds first, then INTERACTIVE, while
// MISSION_CRITICAL is only ever stopped by hard limits (AC-034-01..03).
package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Canonical hierarchy errors (FEAT-034 wire codes).
var (
	ErrMonotonicCeilingViolation = errors.New("ratelimit: monotonic_ceiling_violation")
	ErrPriorityLoadShed          = errors.New("ratelimit: priority_load_shed")
)

// Priority is a request scheduling class for load shedding.
type Priority string

const (
	PriorityBatchBackfill   Priority = "BATCH_BACKFILL"
	PriorityInteractive     Priority = "INTERACTIVE"
	PriorityMissionCritical Priority = "MISSION_CRITICAL"
)

// Rank orders priorities: higher is more important.
func (p Priority) Rank() int {
	switch strings.ToUpper(strings.TrimSpace(string(p))) {
	case string(PriorityMissionCritical):
		return 3
	case string(PriorityInteractive):
		return 2
	case string(PriorityBatchBackfill):
		return 1
	default:
		return 0
	}
}

// HierarchyLevel is one bulkhead tier: Org, OrgUnit, Project, or
// VirtualKey. Name is reported as DenialScope on denial.
type HierarchyLevel struct {
	Name   string
	Scope  LimitScope
	Limits Limits
}

// HierarchyConfig tunes priority shedding thresholds (permille of the
// tightest stream bulkhead). Zero values use 700 / 900.
type HierarchyConfig struct {
	BatchShedPermille       int64
	InteractiveShedPermille int64
}

func (c HierarchyConfig) normalized() (batch, interactive int64) {
	batch = c.BatchShedPermille
	if batch <= 0 {
		batch = 700
	}
	interactive = c.InteractiveShedPermille
	if interactive <= 0 {
		interactive = 900
	}
	return batch, interactive
}

// ValidateMonotonicCeiling rejects a child limit above its parent
// (BR-034 / AC-034-03): nil means unbounded, so a bounded child under an
// unbounded parent is fine, but an unbounded child under a bounded
// parent violates the ceiling.
func ValidateMonotonicCeiling(childName, parentName string, child, parent Limits) error {
	check := func(dim string, c, p *int64) error {
		if p == nil {
			return nil
		}
		if c == nil || *c > *p {
			return fmt.Errorf("%w: %s %s exceeds %s %s ceiling", ErrMonotonicCeilingViolation, childName, dim, parentName, dim)
		}
		return nil
	}
	for _, d := range []struct {
		name       string
		child, par *int64
	}{
		{"rpm_limit", child.RPMLimit, parent.RPMLimit},
		{"tpm_limit", child.TPMLimit, parent.TPMLimit},
		{"max_concurrent_streams", child.MaxConcurrentStreams, parent.MaxConcurrentStreams},
		{"max_inflight_input_bytes", child.MaxInflightInputBytes, parent.MaxInflightInputBytes},
	} {
		if err := check(d.name, d.child, d.par); err != nil {
			return err
		}
	}
	return nil
}

// ValidateHierarchyMonotonic checks every consecutive parent->child pair.
func ValidateHierarchyMonotonic(levels []HierarchyLevel) error {
	for i := 1; i < len(levels); i++ {
		if err := ValidateMonotonicCeiling(levels[i].Name, levels[i-1].Name, levels[i].Limits, levels[i-1].Limits); err != nil {
			return err
		}
	}
	return nil
}

// shedForPriority reports whether priority must yield at the given
// stream utilization (permille). MISSION_CRITICAL never sheds.
func shedForPriority(utilPermille int64, p Priority, cfg HierarchyConfig) bool {
	batch, interactive := cfg.normalized()
	switch p.Rank() {
	case 1:
		return utilPermille >= batch
	case 2:
		return utilPermille >= interactive
	default:
		return false
	}
}

// streamUtilizationPermille returns the tightest stream-bulkhead
// utilization across levels (1000 = saturated).
func (m *MemoryLimiter) streamUtilizationPermille(levels []HierarchyLevel) (int64, string) {
	var worst int64
	worstLevel := ""
	now := m.now()
	for _, lv := range levels {
		if lv.Limits.MaxConcurrentStreams == nil {
			continue
		}
		maxStreams := *lv.Limits.MaxConcurrentStreams
		st, err := m.getOrCreateScope(lv.Scope)
		if err != nil {
			continue
		}
		st.mu.Lock()
		st.lastSeenUnixNano.Store(now.UnixNano())
		active := st.activeStreams
		st.mu.Unlock()
		var util int64
		if maxStreams <= 0 {
			util = 1000
		} else {
			util = active * 1000 / maxStreams
			if util > 1000 {
				util = 1000
			}
		}
		if util > worst || worstLevel == "" {
			worst = util
			worstLevel = lv.Name
		}
	}
	return worst, worstLevel
}

// AllowHierarchy atomically checks RPM/TPM/stream/byte headroom at every
// hierarchy level and deducts RPM+TPM at every level, or denies without
// deducting anywhere. Priority shedding is evaluated first
// (BATCH_BACKFILL before INTERACTIVE).
func (m *MemoryLimiter) AllowHierarchy(_ context.Context, cfg HierarchyConfig, levels []HierarchyLevel, estTokens, estBytes int64, priority Priority) (CheckResult, error) {
	if len(levels) == 0 {
		return CheckResult{}, fmt.Errorf("%w: hierarchy levels required", ErrInvalidScope)
	}
	if estTokens < 0 {
		estTokens = 0
	}
	if estBytes < 0 {
		estBytes = 0
	}
	if util, level := m.streamUtilizationPermille(levels); shedForPriority(util, priority, cfg) {
		return CheckResult{
			Allowed:       false,
			DenialCode:    "priority_load_shed",
			DenialScope:   level,
			RetryAfterSec: 5,
			HasStreams:    true,
		}, fmt.Errorf("%w: util_permille=%d priority=%s", ErrPriorityLoadShed, util, priority)
	}

	now := m.now()
	type peek struct {
		level     HierarchyLevel
		state     *scopeState
		rpmOK     bool
		tpmOK     bool
		streamOK  bool
		byteOK    bool
		rpmRem    int64
		tpmRem    int64
		streamRem int64
		byteRem   int64
		retrySec  int
	}
	peeks := make([]peek, 0, len(levels))
	var failIdx = -1
	var failCode string
	for _, lv := range levels {
		st, err := m.getOrCreateScope(lv.Scope)
		if err != nil {
			return CheckResult{}, err
		}
		pk := peek{level: lv, state: st, rpmOK: true, tpmOK: true, streamOK: true, byteOK: true}
		st.mu.Lock()
		st.lastSeenUnixNano.Store(now.UnixNano())
		if lv.Limits.RPMLimit != nil {
			capRPM := float64(*lv.Limits.RPMLimit)
			refillBucket(&st.rpm, now, capRPM)
			if capRPM <= 0 || st.rpm.tokens < 1.0 {
				pk.rpmOK = false
				pk.retrySec = retryForDeficit(1.0-st.rpm.tokens, capRPM)
			} else {
				pk.rpmRem = int64(math.Floor(st.rpm.tokens - 1.0))
			}
		}
		if lv.Limits.TPMLimit != nil {
			capTPM := float64(*lv.Limits.TPMLimit)
			refillBucket(&st.tpm, now, capTPM)
			reqTok := float64(estTokens)
			if capTPM <= 0 || reqTok > capTPM || st.tpm.tokens < reqTok {
				pk.tpmOK = false
				deficit := reqTok - st.tpm.tokens
				if deficit < 1 {
					deficit = 1
				}
				pk.retrySec = maxRetry(pk.retrySec, retryForDeficit(deficit, capTPM))
			} else {
				pk.tpmRem = int64(math.Floor(st.tpm.tokens - reqTok))
			}
		}
		if lv.Limits.MaxConcurrentStreams != nil {
			rem := *lv.Limits.MaxConcurrentStreams - st.activeStreams
			if rem < 0 {
				rem = 0
			}
			pk.streamRem = rem
			if st.activeStreams >= *lv.Limits.MaxConcurrentStreams {
				pk.streamOK = false
			}
		}
		if lv.Limits.MaxInflightInputBytes != nil {
			remB := *lv.Limits.MaxInflightInputBytes - st.activeBytes
			if remB < 0 {
				remB = 0
			}
			pk.byteRem = remB
			if estBytes > 0 && st.activeBytes+estBytes > *lv.Limits.MaxInflightInputBytes {
				pk.byteOK = false
			}
		}
		st.mu.Unlock()

		if failIdx == -1 {
			switch {
			case !pk.rpmOK || !pk.tpmOK:
				failIdx = len(peeks)
				failCode = "rate_limit_exceeded"
			case !pk.streamOK || !pk.byteOK:
				failIdx = len(peeks)
				failCode = "tenant_bulkhead_exceeded"
			}
		}
		peeks = append(peeks, pk)
	}

	agg := CheckResult{Allowed: true}
	// Aggregate remaining = minimum across bounded levels.
	hasRPM, hasTPM, hasStreams, hasBytes := false, false, false, false
	var minRPM, minTPM, minStreams, minBytes int64
	for _, pk := range peeks {
		if pk.level.Limits.RPMLimit != nil {
			if !hasRPM || pk.rpmRem < minRPM {
				minRPM = pk.rpmRem
			}
			hasRPM = true
		}
		if pk.level.Limits.TPMLimit != nil {
			if !hasTPM || pk.tpmRem < minTPM {
				minTPM = pk.tpmRem
			}
			hasTPM = true
		}
		if pk.level.Limits.MaxConcurrentStreams != nil {
			if !hasStreams || pk.streamRem < minStreams {
				minStreams = pk.streamRem
			}
			hasStreams = true
		}
		if pk.level.Limits.MaxInflightInputBytes != nil {
			if !hasBytes || pk.byteRem < minBytes {
				minBytes = pk.byteRem
			}
			hasBytes = true
		}
	}
	agg.HasRPM, agg.RemainingRequests = hasRPM, minRPM
	agg.HasTPM, agg.RemainingTokens = hasTPM, minTPM
	agg.HasStreams, agg.RemainingStreams = hasStreams, minStreams
	agg.HasBytes, agg.RemainingBytes = hasBytes, minBytes

	if failIdx >= 0 {
		agg.Allowed = false
		agg.DenialCode = failCode
		agg.DenialScope = peeks[failIdx].level.Name
		agg.RetryAfterSec = max(1, peeks[failIdx].retrySec)
		if failCode == "tenant_bulkhead_exceeded" {
			agg.RetryAfterSec = 1
			return agg, fmt.Errorf("%w: level=%s", ErrBulkheadExceeded, agg.DenialScope)
		}
		return agg, fmt.Errorf("%w: level=%s", ErrRateLimitExceeded, agg.DenialScope)
	}

	// Deduct phase with rollback on concurrent drain.
	deducted := make([]peek, 0, len(peeks))
	for _, pk := range peeks {
		st := pk.state
		st.mu.Lock()
		nowLocked := m.now()
		ok := true
		if pk.level.Limits.RPMLimit != nil {
			refillBucket(&st.rpm, nowLocked, float64(*pk.level.Limits.RPMLimit))
			if st.rpm.tokens < 1.0 {
				ok = false
			}
		}
		if ok && pk.level.Limits.TPMLimit != nil && estTokens > 0 {
			refillBucket(&st.tpm, nowLocked, float64(*pk.level.Limits.TPMLimit))
			if st.tpm.tokens < float64(estTokens) {
				ok = false
			}
		}
		if !ok {
			st.mu.Unlock()
			for _, done := range deducted {
				done.state.mu.Lock()
				if done.level.Limits.RPMLimit != nil {
					done.state.rpm.tokens += 1.0
					if capRPM := float64(*done.level.Limits.RPMLimit); done.state.rpm.tokens > capRPM {
						done.state.rpm.tokens = capRPM
					}
				}
				if done.level.Limits.TPMLimit != nil && estTokens > 0 {
					done.state.tpm.tokens += float64(estTokens)
					if capTPM := float64(*done.level.Limits.TPMLimit); done.state.tpm.tokens > capTPM {
						done.state.tpm.tokens = capTPM
					}
				}
				done.state.mu.Unlock()
			}
			return CheckResult{Allowed: false, DenialCode: "rate_limit_exceeded", DenialScope: pk.level.Name, RetryAfterSec: 1},
				fmt.Errorf("%w: level=%s (concurrent drain)", ErrRateLimitExceeded, pk.level.Name)
		}
		if pk.level.Limits.RPMLimit != nil {
			st.rpm.tokens -= 1.0
		}
		if pk.level.Limits.TPMLimit != nil && estTokens > 0 {
			st.tpm.tokens -= float64(estTokens)
		}
		st.mu.Unlock()
		deducted = append(deducted, pk)
	}
	return agg, nil
}

func retryForDeficit(deficit, capPerMinute float64) int {
	if capPerMinute <= 0 {
		return 60
	}
	return ceilSecondsClamped(deficit, capPerMinute/60.0)
}

func maxRetry(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// AcquireHierarchyStreams acquires one stream slot at every bounded
// level or none (rolling back partial acquisitions). Priority shedding
// applies before acquisition.
func (m *MemoryLimiter) AcquireHierarchyStreams(ctx context.Context, cfg HierarchyConfig, levels []HierarchyLevel, priority Priority) ([]*StreamLease, CheckResult, error) {
	if len(levels) == 0 {
		return nil, CheckResult{}, fmt.Errorf("%w: hierarchy levels required", ErrInvalidScope)
	}
	if util, level := m.streamUtilizationPermille(levels); shedForPriority(util, priority, cfg) {
		return nil, CheckResult{Allowed: false, DenialCode: "priority_load_shed", DenialScope: level, RetryAfterSec: 5, HasStreams: true},
			fmt.Errorf("%w: util_permille=%d priority=%s", ErrPriorityLoadShed, util, priority)
	}
	leases := make([]*StreamLease, 0, len(levels))
	for _, lv := range levels {
		if lv.Limits.MaxConcurrentStreams == nil {
			continue
		}
		lease, res, err := m.AcquireStreamSlot(ctx, lv.Scope, *lv.Limits.MaxConcurrentStreams)
		if err != nil {
			for _, acquired := range leases {
				acquired.Release()
			}
			res.DenialScope = lv.Name
			res.DenialCode = "tenant_bulkhead_exceeded"
			return nil, res, err
		}
		leases = append(leases, lease)
	}
	return leases, CheckResult{Allowed: true, HasStreams: true}, nil
}

// ReleaseHierarchyStreams releases every lease exactly once (StreamLease
// Release is idempotent).
func ReleaseHierarchyStreams(leases []*StreamLease) {
	for _, lease := range leases {
		if lease != nil {
			lease.Release()
		}
	}
}

// ShedForPriority is the exported priority-shedding predicate used by
// admission layers that enforce hierarchy over RateLimiterPort
// (TP-IMP-0070/FEAT-034 adoption in ingress).
func ShedForPriority(utilPermille int64, p Priority, cfg HierarchyConfig) bool {
	return shedForPriority(utilPermille, p, cfg)
}

// StreamUtilizationPermille converts (active, max) stream occupancy to
// permille, clamped to [0,1000]; max<=0 means saturated.
func StreamUtilizationPermille(active, maxStreams int64) int64 {
	if maxStreams <= 0 {
		return 1000
	}
	if active < 0 {
		active = 0
	}
	util := active * 1000 / maxStreams
	if util > 1000 {
		return 1000
	}
	return util
}
