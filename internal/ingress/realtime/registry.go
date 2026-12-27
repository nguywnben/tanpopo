// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

import "sync"

// WebSocket close codes used by the governed proxy (application
// range 4000-4999, ADR-CAND-23 §4.2).
const (
	CloseSessionRevoked     = 4401
	CloseBudgetExhausted    = 4429
	CloseSessionDraining    = 1001
	ClosePolicyViolation    = 1008
	CloseSessionMaxDuration = 4428
)

// ActiveEntry is one pod-local active governed session registration
// (ActiveStreamRegistry, LC-08 fencing mechanism).
type ActiveEntry struct {
	SessionID     string
	OrgID         string
	ProjectID     string
	PrincipalID   string
	VirtualKeyID  string
	ConnectionID  string
	Mode          string
	EscrowID      string
	LastTrancheMs int64
	// Sever closes the downstream socket with code/reason; wired by
	// the proxy pump at registration time.
	Sever func(code int, reason string)
}

// ActiveStreamRegistry indexes ACTIVE_STREAMING_OR_RENDERING governed
// sessions on this pod by (org, principal, virtual key, connection)
// so revocation broadcasts sever matching sockets in <5s (BRULE-028).
type ActiveStreamRegistry struct {
	mu      sync.Mutex
	byID    map[string]*ActiveEntry
	byOrg   map[string]map[string]*ActiveEntry
	byVKey  map[string][]*ActiveEntry
	byCon   map[string][]*ActiveEntry
	byPrinc map[string][]*ActiveEntry
}

func NewActiveStreamRegistry() *ActiveStreamRegistry {
	return &ActiveStreamRegistry{
		byID:    map[string]*ActiveEntry{},
		byOrg:   map[string]map[string]*ActiveEntry{},
		byVKey:  map[string][]*ActiveEntry{},
		byCon:   map[string][]*ActiveEntry{},
		byPrinc: map[string][]*ActiveEntry{},
	}
}

func (r *ActiveStreamRegistry) Register(e *ActiveEntry) {
	if e == nil || e.SessionID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.byID[e.SessionID]; ok {
		r.removeLocked(old)
	}
	r.byID[e.SessionID] = e
	if r.byOrg[e.OrgID] == nil {
		r.byOrg[e.OrgID] = map[string]*ActiveEntry{}
	}
	r.byOrg[e.OrgID][e.SessionID] = e
	if e.VirtualKeyID != "" {
		r.byVKey[e.VirtualKeyID] = append(r.byVKey[e.VirtualKeyID], e)
	}
	if e.ConnectionID != "" {
		r.byCon[e.ConnectionID] = append(r.byCon[e.ConnectionID], e)
	}
	if e.PrincipalID != "" {
		r.byPrinc[e.PrincipalID] = append(r.byPrinc[e.PrincipalID], e)
	}
}

func (r *ActiveStreamRegistry) Unregister(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.byID[sessionID]; ok {
		r.removeLocked(e)
	}
}

func (r *ActiveStreamRegistry) removeLocked(e *ActiveEntry) {
	delete(r.byID, e.SessionID)
	if m, ok := r.byOrg[e.OrgID]; ok {
		delete(m, e.SessionID)
	}
	drop := func(list []*ActiveEntry) []*ActiveEntry {
		out := list[:0]
		for _, x := range list {
			if x.SessionID != e.SessionID {
				out = append(out, x)
			}
		}
		return out
	}
	r.byVKey[e.VirtualKeyID] = drop(r.byVKey[e.VirtualKeyID])
	r.byCon[e.ConnectionID] = drop(r.byCon[e.ConnectionID])
	r.byPrinc[e.PrincipalID] = drop(r.byPrinc[e.PrincipalID])
}

func (r *ActiveStreamRegistry) Get(sessionID string) (*ActiveEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[sessionID]
	return e, ok
}

// Len reports registered active sessions on this pod.
func (r *ActiveStreamRegistry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byID)
}

func (r *ActiveStreamRegistry) severAll(entries []*ActiveEntry, code int, reason string) int {
	n := 0
	for _, e := range entries {
		r.mu.Lock()
		sever := e.Sever
		r.mu.Unlock()
		if sever != nil {
			sever(code, reason)
			n++
		}
	}
	return n
}

// SetSever installs the sever hook for a registered session.
func (r *ActiveStreamRegistry) SetSever(sessionID string, sever func(code int, reason string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.byID[sessionID]; ok {
		e.Sever = sever
	}
}

// LastTrancheMs returns the rolling-tranche clock for a session.
func (r *ActiveStreamRegistry) LastTrancheMs(sessionID string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[sessionID]
	if !ok {
		return 0, false
	}
	return e.LastTrancheMs, true
}

// SetLastTrancheMs advances the rolling-tranche clock.
func (r *ActiveStreamRegistry) SetLastTrancheMs(sessionID string, ms int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.byID[sessionID]; ok {
		e.LastTrancheMs = ms
	}
}

// RevokeVirtualKey severs every active session authenticated with the
// given virtual key (close 4401). Empty scope strings never match.
func (r *ActiveStreamRegistry) RevokeVirtualKey(orgID, virtualKeyID string) int {
	if orgID == "" || virtualKeyID == "" {
		return 0
	}
	r.mu.Lock()
	var hits []*ActiveEntry
	for _, e := range r.byVKey[virtualKeyID] {
		if e.OrgID == orgID {
			hits = append(hits, e)
		}
	}
	r.mu.Unlock()
	return r.severAll(hits, CloseSessionRevoked, "session_revoked")
}

// RevokePrincipal severs every active session of a principal within
// an org (SCIM deactivation / kill-switch, close 4401).
func (r *ActiveStreamRegistry) RevokePrincipal(orgID, principalID string) int {
	if orgID == "" || principalID == "" {
		return 0
	}
	r.mu.Lock()
	var hits []*ActiveEntry
	for _, e := range r.byPrinc[principalID] {
		if e.OrgID == orgID {
			hits = append(hits, e)
		}
	}
	r.mu.Unlock()
	return r.severAll(hits, CloseSessionRevoked, "session_revoked")
}

// SeverSession severs one active session with an explicit close code
// (4401 revocation, 4429 budget exhaustion, 4428 max duration).
func (r *ActiveStreamRegistry) SeverSession(sessionID string, code int, reason string) bool {
	r.mu.Lock()
	e, ok := r.byID[sessionID]
	var sever func(code int, reason string)
	if ok {
		sever = e.Sever
	}
	r.mu.Unlock()
	if !ok || sever == nil {
		return false
	}
	sever(code, reason)
	return true
}
