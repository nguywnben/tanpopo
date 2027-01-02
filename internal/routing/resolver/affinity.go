// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package resolver

import (
	"sort"
	"strconv"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
)

// DeploymentSignal carries caller-observed per-deployment load at resolve
// time. Ingress supplies inflight/queue signals; zero means "unknown" and
// the resolver-tracked inflight counter is used instead.
type DeploymentSignal struct {
	Inflight   int64
	QueueDepth int64
}

// IncInflight tracks one started attempt against a deployment (bounded-load
// affinity and burst decisions). DecInflight releases it. Both are safe for
// concurrent use and tolerate unbalanced calls by clamping at zero.
func (r *Resolver) IncInflight(deploymentID string) {
	if deploymentID == "" {
		return
	}
	r.inflightMu.Lock()
	defer r.inflightMu.Unlock()
	if r.inflight == nil {
		r.inflight = make(map[string]int64)
	}
	r.inflight[deploymentID]++
}

// DecInflight releases one tracked attempt (see IncInflight).
func (r *Resolver) DecInflight(deploymentID string) {
	if deploymentID == "" {
		return
	}
	r.inflightMu.Lock()
	defer r.inflightMu.Unlock()
	if r.inflight == nil {
		return
	}
	if r.inflight[deploymentID] > 0 {
		r.inflight[deploymentID]--
	}
}

// InflightCount returns the resolver-tracked inflight attempts.
func (r *Resolver) InflightCount(deploymentID string) int64 {
	r.inflightMu.Lock()
	defer r.inflightMu.Unlock()
	return r.inflight[deploymentID]
}

func (r *Resolver) loadOf(deploymentID string, signals map[string]DeploymentSignal) int64 {
	if sig, ok := signals[deploymentID]; ok && (sig.Inflight > 0 || sig.QueueDepth > 0) {
		return sig.Inflight
	}
	return r.InflightCount(deploymentID)
}

const (
	defaultBoundedLoadMilli = 1250 // c = 1.25 (BR-025-02)
	defaultVirtualNodes     = 64
	maxVirtualNodes         = 256
)

// ringToken hashes a virtual node identity onto the consistent-hash ring.
func ringToken(key [16]byte, deploymentID string, vn int) uint64 {
	return sipHash24(key, []byte(deploymentID+"#vn="+strconv.Itoa(vn)))
}

// rankAffinity selects the SipHash ring owner for the request digest,
// spilling along the ring only while the owner's load exceeds the
// bounded-load factor times the mean candidate load (BR-025-02). Selection
// is subordinate to Steps 1-5 (callers pass survivors only) and mutates no
// state, so Explain reproduces live selection given equal signals.
func (r *Resolver) rankAffinity(routeKey, projectID string, cfg snapshot.AffinityRoutingConfig, items []rawCandidate, digest string, signals map[string]DeploymentSignal, dryRun bool) []rawCandidate {
	if len(items) <= 1 || digest == "" {
		return r.rankWeightedRR(routeKey+"|affinity-fallback", items, dryRun)
	}
	key := affinityKeyForProject(projectID)
	vnodes := cfg.VirtualNodes
	if vnodes <= 0 {
		vnodes = defaultVirtualNodes
	}
	if vnodes > maxVirtualNodes {
		vnodes = maxVirtualNodes
	}
	type node struct {
		token uint64
		dep   string
	}
	nodes := make([]node, 0, len(items)*vnodes)
	for _, it := range items {
		for vn := 0; vn < vnodes; vn++ {
			nodes = append(nodes, node{token: ringToken(key, it.deploymentID, vn), dep: it.deploymentID})
		}
	}
	sort.Slice(nodes, func(a, b int) bool {
		if nodes[a].token != nodes[b].token {
			return nodes[a].token < nodes[b].token
		}
		return nodes[a].dep < nodes[b].dep
	})
	target, ok := digestToUint64(digest)
	if !ok {
		return r.rankWeightedRR(routeKey+"|affinity-fallback", items, dryRun)
	}
	start := sort.Search(len(nodes), func(i int) bool { return nodes[i].token >= target })
	if start >= len(nodes) {
		start = 0
	}
	// Successor ring order over unique deployments.
	orderedDeps := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for k := 0; k < len(nodes); k++ {
		dep := nodes[(start+k)%len(nodes)].dep
		if _, dup := seen[dep]; dup {
			continue
		}
		seen[dep] = struct{}{}
		orderedDeps = append(orderedDeps, dep)
		if len(orderedDeps) == len(items) {
			break
		}
	}
	cMilli := cfg.MaxLoadFactorMilli
	if cMilli < 1000 {
		cMilli = defaultBoundedLoadMilli
	}
	var totalLoad int64
	loads := make(map[string]int64, len(items))
	for _, dep := range orderedDeps {
		loads[dep] = r.loadOf(dep, signals)
		totalLoad += loads[dep]
	}
	avg := float64(totalLoad) / float64(len(items))
	capLoad := float64(cMilli) * avg / 1000.0
	winner := orderedDeps[0]
	for _, dep := range orderedDeps {
		if float64(loads[dep]) <= capLoad {
			winner = dep
			break
		}
	}
	byDep := make(map[string]rawCandidate, len(items))
	for _, it := range items {
		byDep[it.deploymentID] = it
	}
	out := make([]rawCandidate, 0, len(items))
	out = append(out, byDep[winner])
	rest := make([]rawCandidate, 0, len(items)-1)
	for _, dep := range orderedDeps {
		if dep == winner {
			continue
		}
		rest = append(rest, byDep[dep])
	}
	sort.SliceStable(rest, func(a, b int) bool {
		if rest[a].priorityOrder != rest[b].priorityOrder {
			return rest[a].priorityOrder < rest[b].priorityOrder
		}
		return rest[a].deploymentID < rest[b].deploymentID
	})
	return append(out, rest...)
}
