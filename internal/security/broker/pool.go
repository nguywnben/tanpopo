// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// Pooled epoch-fenced transports (TP-IMP-0053, ARCH-004). The legacy broker
// built a fresh DisableKeepAlives transport per call, forcing a TCP+TLS
// handshake per egress. Pooled clients are keyed by
// (org, connection, policy_digest, epoch) plus the behavioral dimensions
// that change client semantics (timeout, streaming, redirect policy):
// transports are shared only within that fence, so a credential rotation,
// CIDR/policy edit, or epoch advance can never reuse a socket authorized
// under the previous policy. Per-request reauthorization travels in the
// request context (dispatchState) and runs at dial time via the egress
// context hook; pooled requests without dispatch state fail closed.

type dispatchStateKey struct{}

type dispatchState struct {
	req        EgressRequest
	parsedURL  *url.URL
	rawURL     string
	plans      []brokerSlotPlan
	constraint HostEgressConstraint
	scrubber   *secretScrubber
}

func withDispatchState(ctx context.Context, st *dispatchState) context.Context {
	return context.WithValue(ctx, dispatchStateKey{}, st)
}

func dispatchStateFrom(ctx context.Context) *dispatchState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(dispatchStateKey{}).(*dispatchState)
	return st
}

// pooledDialHook is the egress context hook baked into pooled transports.
// It re-runs the same pre-connect authorization re-verification the legacy
// per-call transport performed, using the dispatch state carried by the
// dial context. Missing state (redirect to a fresh context, direct misuse)
// fails closed. Reused pooled sockets skip dial-time checks by design:
// the per-request pre-dispatch reverify already authorized the original
// URL, cross-origin redirects are denied by client policy, and epoch /
// policy-digest fences evict the socket after any authorization change.
func (b *BlindHostCredentialBroker) pooledDialHook(ctx context.Context, network, address string, c syscall.RawConn) error {
	st := dispatchStateFrom(ctx)
	if st == nil {
		return &Error{
			HTTPStatus: http.StatusForbidden,
			Code:       "egress_host_denied",
			Message:    "pooled broker transport requires dispatch-authorized request context",
			Err:        ErrInvalidEgressRequest,
		}
	}
	if rerr := b.reverifyAuthorizationBeforeDispatch(ctx, st.req, st.parsedURL, st.rawURL, st.plans, st.constraint, address); rerr != nil {
		reason := rerr.Error()
		if st.scrubber != nil {
			reason = st.scrubber.scrubString(reason)
		}
		b.recordAudit(ctx, st.req, "broker.egress_revoked_pre_connect", map[string]any{
			"target_host": st.parsedURL.Host,
			"dial_addr":   address,
			"reason":      reason,
		})
		return rerr
	}
	if b.controlHook != nil {
		return b.controlHook(network, address, c)
	}
	return nil
}

type poolKey struct {
	orgID           string
	connectionID    string
	policyDigest    string
	epoch           int64
	timeout         time.Duration
	streaming       bool
	denyCrossOrigin bool
	// mtlsFingerprint fences pooled transports by mTLS client certificate
	// (TP-IMP-0061): a byte-different certificate never reuses a transport
	// that handshook with another certificate.
	mtlsFP string
}

func (k poolKey) String() string {
	return strings.Join([]string{
		k.orgID, k.connectionID, k.policyDigest,
		strconv.FormatInt(k.epoch, 10),
		strconv.FormatInt(int64(k.timeout), 10),
		strconv.FormatBool(k.streaming),
		strconv.FormatBool(k.denyCrossOrigin),
		k.mtlsFP,
	}, "\x00")
}

type poolEntry struct {
	key      poolKey
	client   *http.Client
	lastUsed time.Time
}

// policyDigestFor canonically hashes the merged egress policy plus the
// credential identities bound into this request (slot secret IDs and
// injection coordinates), so any policy or credential-binding change
// yields a different pool fence.
func policyDigestFor(p egress.Policy, plans []brokerSlotPlan) string {
	h := sha256.New()
	hosts := append([]string(nil), p.AllowedHosts...)
	for i := range hosts {
		hosts[i] = strings.ToLower(strings.TrimSpace(hosts[i]))
	}
	sort.Strings(hosts)
	fmt.Fprintf(h, "hosts=%s\n", strings.Join(hosts, ","))
	cidrs := append([]string(nil), p.AllowedCIDRs...)
	sort.Strings(cidrs)
	fmt.Fprintf(h, "cidrs=%s\n", strings.Join(cidrs, ","))
	ports := append([]int(nil), p.AllowedPorts...)
	sort.Ints(ports)
	fmt.Fprintf(h, "ports=%v priv=%v tls=%v privhttp=%v\n", ports, p.AllowPrivateIP, p.RequireTLS, p.RequirePrivateForHTTP)
	sensitive := append([]string(nil), p.SensitiveHeaders...)
	sort.Strings(sensitive)
	fmt.Fprintf(h, "sensitive=%s\n", strings.Join(sensitive, ","))
	type slotLine struct{ secretID, field, mode string }
	lines := make([]slotLine, 0, len(plans))
	for _, pl := range plans {
		lines = append(lines, slotLine{pl.slot.SecretID, strings.TrimSpace(pl.inj.FieldName), string(pl.inj.Location) + ":" + pl.slot.InjectMode})
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].secretID != lines[j].secretID {
			return lines[i].secretID < lines[j].secretID
		}
		if lines[i].field != lines[j].field {
			return lines[i].field < lines[j].field
		}
		return lines[i].mode < lines[j].mode
	})
	for _, l := range lines {
		fmt.Fprintf(h, "slot=%s|%s|%s\n", l.secretID, l.field, l.mode)
	}
	return hex.EncodeToString(h.Sum(nil))
}

const defaultMaxPooledTransports = 128

func (b *BlindHostCredentialBroker) epochNow() int64 {
	if b.epochProvider == nil {
		return 0
	}
	return b.epochProvider()
}

func (b *BlindHostCredentialBroker) poolKeyFor(req EgressRequest, p egress.Policy, plans []brokerSlotPlan, timeout time.Duration, streaming bool, mtlsFP string) poolKey {
	return poolKey{
		orgID:           req.OrgID,
		connectionID:    req.ConnectionID,
		policyDigest:    policyDigestFor(p, plans),
		epoch:           b.epochNow(),
		timeout:         timeout,
		streaming:       streaming,
		denyCrossOrigin: !b.allowCrossOriginRedirects,
		mtlsFP:          mtlsFP,
	}
}

// acquirePooledClient returns the pooled guarded client for key, building
// it on first use. Same-fence predecessors (older epoch or different policy
// digest for the same org+connection) are evicted and idle-closed so an
// authorization change takes effect on the next dispatch.
func (b *BlindHostCredentialBroker) acquirePooledClient(key poolKey, policy egress.Policy, timeout time.Duration, streaming bool, mtlsCert *tls.Certificate) (*http.Client, error) {
	b.poolMu.Lock()
	defer b.poolMu.Unlock()
	if b.pool == nil {
		b.pool = make(map[poolKey]*poolEntry)
	}
	for k, e := range b.pool {
		if k == key {
			continue
		}
		if k.orgID == key.orgID && k.connectionID == key.connectionID &&
			(k.epoch != key.epoch || k.policyDigest != key.policyDigest || k.mtlsFP != key.mtlsFP) {
			e.client.CloseIdleConnections()
			delete(b.pool, k)
		}
	}
	if e, ok := b.pool[key]; ok {
		e.lastUsed = time.Now()
		return e.client, nil
	}
	clientCfg := egress.ClientConfig{
		Policy:                   policy,
		Timeout:                  timeout,
		DisableTotalTimeout:      streaming,
		DisableKeepAlives:        false,
		DenyCrossOriginRedirects: key.denyCrossOrigin,
		Resolver:                 b.hostResolver,
		ContextControlHook:       b.pooledDialHook,
		RootCAs:                  b.tlsRootCAs,
	}
	if mtlsCert != nil {
		clientCfg.ClientCertificates = []tls.Certificate{*mtlsCert}
	}
	if streaming {
		clientCfg.ResponseHeaderTimeout = timeout
	}
	client, err := egress.NewGuardedHTTPClient(clientCfg)
	if err != nil {
		return nil, err
	}
	b.pool[key] = &poolEntry{key: key, client: client, lastUsed: time.Now()}
	b.evictPoolOverflowLocked()
	return client, nil
}

func (b *BlindHostCredentialBroker) evictPoolOverflowLocked() {
	max := b.poolMaxEntries
	if max <= 0 {
		max = defaultMaxPooledTransports
	}
	for len(b.pool) > max {
		var oldestKey poolKey
		var oldest time.Time
		found := false
		for k, e := range b.pool {
			if !found || e.lastUsed.Before(oldest) {
				oldest, oldestKey, found = e.lastUsed, k, true
			}
		}
		if !found {
			return
		}
		b.pool[oldestKey].client.CloseIdleConnections()
		delete(b.pool, oldestKey)
	}
}

// EvictPooledTransports fences every pooled transport for one connection
// (credential rotation, connection disable, kill-switch). Returns the
// number of evicted entries. In-flight requests keep their client; idle
// sockets are closed immediately.
func (b *BlindHostCredentialBroker) EvictPooledTransports(orgID, connectionID string) int {
	b.poolMu.Lock()
	defer b.poolMu.Unlock()
	evicted := 0
	for k, e := range b.pool {
		if k.orgID == orgID && (connectionID == "" || k.connectionID == connectionID) {
			e.client.CloseIdleConnections()
			delete(b.pool, k)
			evicted++
		}
	}
	return evicted
}

// PooledTransportCount reports live pooled entries (tests/observability).
func (b *BlindHostCredentialBroker) PooledTransportCount() int {
	b.poolMu.Lock()
	defer b.poolMu.Unlock()
	return len(b.pool)
}

// ClosePooledTransports idle-closes and drops every pooled transport.
func (b *BlindHostCredentialBroker) ClosePooledTransports() {
	b.poolMu.Lock()
	defer b.poolMu.Unlock()
	for k, e := range b.pool {
		e.client.CloseIdleConnections()
		delete(b.pool, k)
	}
}
