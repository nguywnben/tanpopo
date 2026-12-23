// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/ratelimit"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"go.opentelemetry.io/otel/attribute"
)

type preAdmissionDecision struct {
	snap            *snapshot.ConfigSnapshot
	effPolicy       policyengine.EffectivePolicy
	estTokens       int64
	estBaseIn       int64
	estMaxOut       int64
	completionCount int64
	reqRegion       string
	// prefixTexts carries bounded affinity prefix material (system,
	// tools, leading turns) extracted in-RAM at admission (TP-IMP-0068).
	prefixTexts []string
	// DOM-04 Part 2 enrichment (TP-IMP-0069): conditional-rule inputs
	// and the shadow mutating fence, extracted in-RAM at admission.
	requestTags map[string]string
	hasTools    bool
	stateful    bool
	mutating    bool
	stream      bool
	// TP-IMP-0070 (FEAT-033/034): clamped client timeout, scheduling
	// priority, and raw body size for the byte bulkhead.
	bodyBytes     int64
	clientTimeout time.Duration
	priority      ratelimit.Priority
}

type admissionLease struct {
	streamLease *ratelimit.StreamLease
	snap        *snapshot.ConfigSnapshot
	scope       ratelimit.LimitScope
	limits      ratelimit.Limits
	effPolicy   policyengine.EffectivePolicy
	estTokens   int64
	reqRegion   string
	// TP-IMP-0070/FEAT-034 hierarchy adoption: per-level leases and
	// scopes. streamLease stays set for single-level compatibility.
	streamLeases    []*ratelimit.StreamLease
	byteLeases      []*ratelimit.StreamLease
	hierarchyLevels []ratelimit.HierarchyLevel
}

func (a *admissionLease) Release() {
	if a == nil {
		return
	}
	if a.streamLease != nil {
		a.streamLease.Release()
	}
	for _, lease := range a.streamLeases {
		if lease != nil {
			lease.Release()
		}
	}
	for _, lease := range a.byteLeases {
		if lease != nil {
			lease.Release()
		}
	}
}

// ingressRequestContextKey carries TP-IMP-0070 request-scoped adoption
// state (client timeout clamp, priority, route lookup keys) from
// admission to the failover layer via the request context.
type ingressRequestContextKey struct{}

type ingressRequestContext struct {
	ClientTimeout time.Duration
	Priority      ratelimit.Priority
	OrgID         string
	EnvID         string
	ModelSlug     string
	Mutating      bool
	Stateful      bool
}

func ingressRequestContextFromContext(ctx context.Context) (ingressRequestContext, bool) {
	if ctx == nil {
		return ingressRequestContext{}, false
	}
	rc, ok := ctx.Value(ingressRequestContextKey{}).(ingressRequestContext)
	return rc, ok
}

func resolveRequestedDataRegion(r *http.Request) (string, bool) {
	if r == nil {
		return "", true
	}
	var resolved string
	for _, hdr := range r.Header.Values("X-Tanpopo-Data-Region") {
		for _, part := range strings.Split(hdr, ",") {
			tok := strings.ToUpper(strings.TrimSpace(part))
			if tok == "" {
				continue
			}
			if resolved != "" && resolved != tok {
				return "", false
			}
			resolved = tok
		}
	}
	return resolved, true
}

func (s *Server) evaluatePreAdmissionPolicy(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	match snapshot.KeyMatchResult,
	modelSlug string,
	rawBody []byte,
	estTokens int64,
	estBaseIn int64,
	estMaxOut int64,
) (*preAdmissionDecision, bool) {
	reqTel := telemetryFromContext(r.Context())
	_, endStage := reqTel.startStage(r.Context(), "Policy", attribute.String("entry_point", "unified_http"))
	stageStatus := "ok"
	var stageErr error
	defer func() {
		endStage(stageStatus, "", stageErr)
	}()

	snap := s.snapshots.Current()
	eff, pErr := s.policyEval.ResolveEffective(snap, match.Config, match.Key)
	if pErr != nil {
		stageStatus = "error"
		stageErr = pErr
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, policyengine.DenialCodeEngineUnavailable, "api_error", "Policy engine snapshot is corrupted or unavailable; failing closed.", true)
		return nil, false
	}

	if !modelAllowlistPermits(match.Key.AllowedModels, modelSlug) {
		stageStatus = "denied"
		writeCanonicalError(w, reqID, http.StatusForbidden, "scope_or_plane_denied", "permission_error", fmt.Sprintf("Virtual Key model allowlist denies %q.", modelSlug), false)
		return nil, false
	}

	reqRegion, regionOK := resolveRequestedDataRegion(r)
	if !regionOK {
		stageStatus = "invalid"
		writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Conflicting X-Tanpopo-Data-Region header values.", false)
		return nil, false
	}
	principalID := ""
	if match.Key.OwnerPrincipalID != nil {
		principalID = *match.Key.OwnerPrincipalID
	}
	dec := s.policyEval.EvaluateEffectiveWithABAC(eff, policyengine.EvalRequest{
		OrgID:                match.Key.OrgID,
		ProjectID:            match.Key.ProjectID,
		EnvID:                match.Key.EnvID,
		ModelSlug:            modelSlug,
		RequestedDataRegion:  reqRegion,
		RequestBodyBytes:     int64(len(rawBody)),
		EstimatedTotalTokens: estTokens,
		Ctx:                  r.Context(),
		PrincipalID:          principalID,
		CredentialID:         match.Key.ID,
		Plane:                "PROVIDER",
		Action:               "model.invoke",
		ClientIP:             snapshot.ClientIPFromRequest(r.RemoteAddr),
	})
	// Live WIF narrowing: plane/model ceilings come from the CURRENT
	// trust policy (verified at admission), not the snapshot row minted
	// at exchange time, so narrowing edits sever immediately.
	if dec.Allowed {
		if id := wstIdentityFromContext(r.Context()); id != nil {
			if !id.AllowsPlane("PROVIDER") || !id.ModelAllowed(modelSlug) || !id.RouteAllowed(r.URL.Path) {
				stageStatus = "denied"
				writeCanonicalError(w, reqID, http.StatusForbidden, "scope_or_plane_denied", "permission_error", "Workload trust policy does not authorize this plane or model.", false)
				return nil, false
			}
		}
	}
	if !dec.Allowed {
		stageStatus = "denied"
		if dec.DenialCode == policyengine.DenialCodeRegionDenied {
			writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "no_compliant_deployment_available", "residency_unavailable_error", dec.DenialReason+" ("+policyengine.DenialCodeRegionDenied+")", true)
			return nil, false
		}
		writeCanonicalError(w, reqID, dec.HTTPStatus, dec.DenialCode, dec.ErrorType, dec.DenialReason, false)
		return nil, false
	}

	// TP-IMP-0070/FEAT-033: monotonic X-Tanpopo-Timeout-Ms clamp
	// (400 invalid_timeout_header on malformed values). Admission
	// clamps to the 300s global ceiling; routing_failover re-clamps
	// by the route request_timeout_ms (effectiveRequestTimeout).
	clientTimeout, terr := failover.ParseClientTimeoutMs(r.Header.Get("X-Tanpopo-Timeout-Ms"), failover.DeadlinePolicy{})
	if terr != nil {
		stageStatus = "invalid"
		stageErr = terr
		writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_timeout_header", "invalid_request_error", "Invalid X-Tanpopo-Timeout-Ms header.", false)
		return nil, false
	}
	// TP-IMP-0070/FEAT-034: optional scheduling priority class.
	priority := ratelimit.PriorityInteractive
	if rawPriority := strings.TrimSpace(r.Header.Get("X-Tanpopo-Priority")); rawPriority != "" {
		switch ratelimit.Priority(strings.ToUpper(rawPriority)) {
		case ratelimit.PriorityMissionCritical, ratelimit.PriorityInteractive, ratelimit.PriorityBatchBackfill:
			priority = ratelimit.Priority(strings.ToUpper(rawPriority))
		default:
			stageStatus = "invalid"
			writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Invalid X-Tanpopo-Priority header.", false)
			return nil, false
		}
	}
	_, _, _, completionCount := estimateIngressTokensAndCountFromJSON(rawBody)
	reqTags, hasTools, stateful, stream := extractDynamicRoutingInputs(r, rawBody)
	*r = *r.WithContext(context.WithValue(r.Context(), ingressRequestContextKey{}, ingressRequestContext{
		ClientTimeout: clientTimeout,
		Priority:      priority,
		OrgID:         match.Key.OrgID,
		EnvID:         match.Key.EnvID,
		ModelSlug:     modelSlug,
		Mutating:      hasTools || stateful,
		Stateful:      stateful,
	}))
	return &preAdmissionDecision{
		snap:            snap,
		effPolicy:       eff,
		estTokens:       estTokens,
		estBaseIn:       estBaseIn,
		estMaxOut:       estMaxOut,
		completionCount: completionCount,
		reqRegion:       reqRegion,
		prefixTexts:     extractAffinityPrefixTexts(rawBody),
		requestTags:     reqTags,
		hasTools:        hasTools,
		stateful:        stateful,
		// Conservative shadow fence (AC-027-04): any tool-carrying or
		// stateful request is treated as mutating and never mirrored.
		mutating:      hasTools || stateful,
		stream:        stream,
		bodyBytes:     int64(len(rawBody)),
		clientTimeout: clientTimeout,
		priority:      priority,
	}, true
}

// truncateRunes caps s at maxRunes runes without splitting a
// multi-byte character (header tag values).
func truncateRunes(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// extractDynamicRoutingInputs pulls bounded RouteRule.When inputs
// (TP-IMP-0069): x-tanpopo-* header tags (capped), tools presence,
// Responses-API statefulness (previous_response_id), and stream flag.
// Fail-soft like affinity extraction: malformed bodies degrade to
// absent attributes, and conditional rules simply do not match.
func extractDynamicRoutingInputs(r *http.Request, raw []byte) (tags map[string]string, hasTools, stateful, stream bool) {
	if r != nil {
		// Deterministic cap: sort candidate header names before
		// applying the 32-entry bound (map iteration is randomized).
		names := make([]string, 0, len(r.Header))
		for name := range r.Header {
			if lower := strings.ToLower(name); strings.HasPrefix(lower, "x-tanpopo-") {
				names = append(names, lower)
			}
		}
		sort.Strings(names)
		for _, lower := range names {
			values := r.Header.Values(lower)
			if len(values) == 0 {
				continue
			}
			if tags == nil {
				tags = make(map[string]string)
			}
			if len(tags) >= 32 {
				break
			}
			tags[lower] = truncateRunes(strings.TrimSpace(values[0]), 256)
		}
	}
	if len(raw) == 0 {
		return tags, false, false, false
	}
	var doc struct {
		Tools              json.RawMessage `json:"tools"`
		Stream             bool            `json:"stream"`
		PreviousResponseID string          `json:"previous_response_id"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return tags, false, false, false
	}
	if len(doc.Tools) > 0 && string(doc.Tools) != "null" {
		var arr []json.RawMessage
		if err := json.Unmarshal(doc.Tools, &arr); err == nil && len(arr) > 0 {
			hasTools = true
		}
	}
	return tags, hasTools, strings.TrimSpace(doc.PreviousResponseID) != "", doc.Stream
}

// hierarchyLevelsForRequest builds the Org -> Project -> VirtualKey
// bulkhead chain (TP-IMP-0070/FEAT-034). Per-level ceilings are the
// merged effective policy values: every tier enforces the same merged
// ceiling over its own aggregate, so a 15-key project flood is bounded
// at the project tier (AC-034-01). The OrgUnit tier activates when the
// snapshot carries an org-unit id on the key (VirtualKeyView has none
// today, so the tier is omitted rather than aliased).
func hierarchyLevelsForRequest(match snapshot.KeyMatchResult, pre *preAdmissionDecision) []ratelimit.HierarchyLevel {
	eff := pre.effPolicy
	limits := ratelimit.Limits{
		RPMLimit:              eff.RPMLimit,
		TPMLimit:              eff.TPMLimit,
		MaxConcurrentStreams:  eff.MaxConcurrentStreams,
		MaxInflightInputBytes: eff.MaxRequestBodyBytes,
	}
	orgID := match.Key.OrgID
	return []ratelimit.HierarchyLevel{
		{Name: "org", Scope: ratelimit.LimitScope{OrgID: orgID, ProjectID: "__org__", EnvID: "__org__", VirtualKeyID: "org:" + orgID}, Limits: limits},
		{Name: "project", Scope: ratelimit.LimitScope{OrgID: orgID, ProjectID: match.Key.ProjectID, EnvID: "__project__", VirtualKeyID: "project:" + match.Key.ProjectID}, Limits: limits},
		{Name: "virtual_key", Scope: ratelimit.LimitScope{OrgID: orgID, ProjectID: match.Key.ProjectID, EnvID: match.Key.EnvID, VirtualKeyID: match.Key.ID}, Limits: limits},
	}
}

// hierarchyShedLevel reports the bounding level when priority shedding
// applies at current stream utilization (BATCH before INTERACTIVE).
// Shedding yields while capacity remains for higher priorities; at a
// hard-zero remaining count the bulkhead denial owns the response.
func (s *Server) hierarchyShedLevel(ctx context.Context, levels []ratelimit.HierarchyLevel, priority ratelimit.Priority) string {
	var worstUtil int64
	worstLevel := ""
	for _, lv := range levels {
		if lv.Limits.MaxConcurrentStreams == nil {
			continue
		}
		res, err := s.rateLimiter.Remaining(ctx, lv.Scope, lv.Limits)
		if err != nil {
			continue
		}
		if res.RemainingStreams <= 0 {
			return ""
		}
		maxStreams := *lv.Limits.MaxConcurrentStreams
		active := maxStreams - res.RemainingStreams
		if util := ratelimit.StreamUtilizationPermille(active, maxStreams); util > worstUtil || worstLevel == "" {
			worstUtil = util
			worstLevel = lv.Name
		}
	}
	if worstLevel != "" && ratelimit.ShedForPriority(worstUtil, priority, ratelimit.HierarchyConfig{}) {
		return worstLevel
	}
	return ""
}

// allowHierarchyTokens deducts RPM/TPM level by level. On a deeper
// denial, prior TPM deductions are refunded via ReconcileTokens; RPM
// tokens already consumed are not refundable through the port and leak
// conservatively (over-denial direction only).
func (s *Server) allowHierarchyTokens(ctx context.Context, levels []ratelimit.HierarchyLevel, estTokens int64, dimRPM, dimTPM bool) (string, ratelimit.CheckResult, error) {
	var lastRes ratelimit.CheckResult
	var done []ratelimit.HierarchyLevel
	for _, lv := range levels {
		lim := ratelimit.Limits{}
		if dimRPM {
			lim.RPMLimit = lv.Limits.RPMLimit
		}
		if dimTPM {
			lim.TPMLimit = lv.Limits.TPMLimit
		}
		if lim.RPMLimit == nil && lim.TPMLimit == nil {
			done = append(done, lv)
			continue
		}
		est := estTokens
		if !dimTPM {
			est = 0
		}
		res, err := s.rateLimiter.AllowRequest(ctx, lv.Scope, est, lim)
		lastRes = res
		if err != nil {
			if errors.Is(err, ratelimit.ErrRateLimitExceeded) && dimTPM {
				for _, dl := range done {
					_ = s.rateLimiter.ReconcileTokens(ctx, dl.Scope, estTokens, 0, dl.Limits)
				}
				res.DenialScope = lv.Name
				if res.DenialCode == "" {
					res.DenialCode = "rate_limit_exceeded"
				}
				return lv.Name, res, err
			}
			return lv.Name, res, err
		}
		done = append(done, lv)
	}
	return "", lastRes, nil
}

func writeHierarchyDenial(w http.ResponseWriter, reqID, level, code string, retryAfterSec int) {
	if level != "" {
		w.Header().Set("X-Tanpopo-RateLimit-Scope", level)
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, retryAfterSec)))
	switch code {
	case "priority_load_shed":
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "priority_load_shed", "rate_limit_error", "Request shed by priority load shedding; retry when capacity recovers.", true)
	case "tenant_bulkhead_exceeded":
		writeCanonicalError(w, reqID, http.StatusTooManyRequests, "tenant_bulkhead_exceeded", "rate_limit_error", "Tenant byte bulkhead exceeded for this scope.", true)
	case "concurrency_limit_exceeded":
		// Legacy TP-0019 wire code for stream-cap denials at any tier;
		// the bounding tier rides X-Tanpopo-RateLimit-Scope.
		writeCanonicalError(w, reqID, http.StatusTooManyRequests, "concurrency_limit_exceeded", "rate_limit_error", "Maximum concurrent active streams limit reached for this scope.", true)
	default:
		writeCanonicalError(w, reqID, http.StatusTooManyRequests, "rate_limit_exceeded", "rate_limit_error", "Rate limit exceeded for Virtual Key or parent policy scope.", true)
	}
}

func (s *Server) acquirePreIdempotencyRPM(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	match snapshot.KeyMatchResult,
	pre *preAdmissionDecision,
) bool {
	levels := hierarchyLevelsForRequest(match, pre)
	if lvl := s.hierarchyShedLevel(r.Context(), levels, pre.priority); lvl != "" {
		writeHierarchyDenial(w, reqID, lvl, "priority_load_shed", 5)
		return false
	}
	_, rlRes, rlErr := s.allowHierarchyTokens(r.Context(), levels, 0, true, false)
	writeRateLimitHeaders(w, rlRes, false)
	if rlErr != nil {
		if errors.Is(rlErr, ratelimit.ErrRateLimitExceeded) {
			writeHierarchyDenial(w, reqID, rlRes.DenialScope, "rate_limit_exceeded", rlRes.RetryAfterSec)
			return false
		}
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "rate_limiter_unavailable", "api_error", "Rate limiter backend unavailable; failing closed.", true)
		return false
	}
	return true
}

func (s *Server) acquirePostIdempotencyTPM(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	match snapshot.KeyMatchResult,
	pre *preAdmissionDecision,
) (*admissionLease, bool) {
	levels := hierarchyLevelsForRequest(match, pre)
	scope := ratelimit.LimitScope{
		OrgID:        match.Key.OrgID,
		ProjectID:    match.Key.ProjectID,
		EnvID:        match.Key.EnvID,
		VirtualKeyID: match.Key.ID,
	}
	limits := ratelimit.Limits{
		RPMLimit:             pre.effPolicy.RPMLimit,
		TPMLimit:             pre.effPolicy.TPMLimit,
		MaxConcurrentStreams: pre.effPolicy.MaxConcurrentStreams,
	}
	if lvl := s.hierarchyShedLevel(r.Context(), levels, pre.priority); lvl != "" {
		writeHierarchyDenial(w, reqID, lvl, "priority_load_shed", 5)
		return nil, false
	}
	_, rlRes, rlErr := s.allowHierarchyTokens(r.Context(), levels, pre.estTokens, false, true)
	writeRateLimitHeaders(w, rlRes, false)
	if rlErr != nil {
		if errors.Is(rlErr, ratelimit.ErrRateLimitExceeded) {
			writeHierarchyDenial(w, reqID, rlRes.DenialScope, "rate_limit_exceeded", rlRes.RetryAfterSec)
			return nil, false
		}
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "rate_limiter_unavailable", "api_error", "Rate limiter backend unavailable; failing closed.", true)
		return nil, false
	}
	return &admissionLease{
		snap:            pre.snap,
		scope:           scope,
		limits:          limits,
		effPolicy:       pre.effPolicy,
		estTokens:       pre.estTokens,
		reqRegion:       pre.reqRegion,
		hierarchyLevels: levels,
	}, true
}

func (s *Server) acquireRateLimits(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	match snapshot.KeyMatchResult,
	pre *preAdmissionDecision,
	stream bool,
) (*admissionLease, bool) {
	levels := hierarchyLevelsForRequest(match, pre)
	scope := ratelimit.LimitScope{
		OrgID:        match.Key.OrgID,
		ProjectID:    match.Key.ProjectID,
		EnvID:        match.Key.EnvID,
		VirtualKeyID: match.Key.ID,
	}
	limits := ratelimit.Limits{
		RPMLimit:             pre.effPolicy.RPMLimit,
		TPMLimit:             pre.effPolicy.TPMLimit,
		MaxConcurrentStreams: pre.effPolicy.MaxConcurrentStreams,
	}

	if lvl := s.hierarchyShedLevel(r.Context(), levels, pre.priority); lvl != "" {
		writeHierarchyDenial(w, reqID, lvl, "priority_load_shed", 5)
		return nil, false
	}

	var streamLeases []*ratelimit.StreamLease
	releaseAll := func() {
		for _, lease := range streamLeases {
			if lease != nil {
				lease.Release()
			}
		}
	}
	if stream {
		for _, lv := range levels {
			if lv.Limits.MaxConcurrentStreams == nil {
				continue
			}
			lease, sRes, sErr := s.rateLimiter.AcquireStreamSlot(r.Context(), lv.Scope, *lv.Limits.MaxConcurrentStreams)
			if sErr != nil {
				releaseAll()
				if errors.Is(sErr, ratelimit.ErrConcurrencyLimitExceeded) {
					w.Header().Set("X-RateLimit-Remaining-Streams", "0")
					writeHierarchyDenial(w, reqID, lv.Name, "concurrency_limit_exceeded", sRes.RetryAfterSec)
					return nil, false
				}
				writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "rate_limiter_unavailable", "api_error", "Rate limiter backend unavailable; failing closed.", true)
				return nil, false
			}
			streamLeases = append(streamLeases, lease)
			w.Header().Set("X-RateLimit-Remaining-Streams", strconv.FormatInt(sRes.RemainingStreams, 10))
		}
	}

	// Byte bulkhead (TP-IMP-0070/FEAT-034): enforced wherever the
	// backend supports inflight-byte leases (memory limiter and its
	// scaled fallback); Valkey Lua byte buckets are a follow-on.
	var byteLeases []*ratelimit.StreamLease
	if pre.bodyBytes > 0 {
		if bl, ok := s.rateLimiter.(interface {
			AcquireBytes(ratelimit.LimitScope, int64, int64) (*ratelimit.StreamLease, ratelimit.CheckResult, error)
		}); ok {
			for _, lv := range levels {
				if lv.Limits.MaxInflightInputBytes == nil {
					continue
				}
				lease, _, bErr := bl.AcquireBytes(lv.Scope, pre.bodyBytes, *lv.Limits.MaxInflightInputBytes)
				if bErr != nil {
					for _, acquired := range byteLeases {
						acquired.Release()
					}
					releaseAll()
					if errors.Is(bErr, ratelimit.ErrBulkheadExceeded) {
						writeHierarchyDenial(w, reqID, lv.Name, "tenant_bulkhead_exceeded", 1)
						return nil, false
					}
					writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "rate_limiter_unavailable", "api_error", "Rate limiter backend unavailable; failing closed.", true)
					return nil, false
				}
				byteLeases = append(byteLeases, lease)
			}
		}
	}

	_, rlRes, rlErr := s.allowHierarchyTokens(r.Context(), levels, pre.estTokens, true, true)
	writeRateLimitHeaders(w, rlRes, len(streamLeases) > 0)
	if rlErr != nil {
		for _, lease := range byteLeases {
			lease.Release()
		}
		releaseAll()
		if errors.Is(rlErr, ratelimit.ErrRateLimitExceeded) {
			writeHierarchyDenial(w, reqID, rlRes.DenialScope, "rate_limit_exceeded", rlRes.RetryAfterSec)
			return nil, false
		}
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "rate_limiter_unavailable", "api_error", "Rate limiter backend unavailable; failing closed.", true)
		return nil, false
	}

	adm := &admissionLease{
		snap:            pre.snap,
		scope:           scope,
		limits:          limits,
		effPolicy:       pre.effPolicy,
		estTokens:       pre.estTokens,
		reqRegion:       pre.reqRegion,
		streamLeases:    streamLeases,
		byteLeases:      byteLeases,
		hierarchyLevels: levels,
	}
	if len(streamLeases) == 1 {
		adm.streamLease = streamLeases[0]
	}
	return adm, true
}

func writeRateLimitHeaders(w http.ResponseWriter, res ratelimit.CheckResult, streamHeaderWritten bool) {
	if res.HasRPM {
		w.Header().Set("X-RateLimit-Remaining-Requests", strconv.FormatInt(res.RemainingRequests, 10))
	}
	if res.HasTPM {
		w.Header().Set("X-RateLimit-Remaining-Tokens", strconv.FormatInt(res.RemainingTokens, 10))
	}
	if res.HasStreams && !streamHeaderWritten {
		w.Header().Set("X-RateLimit-Remaining-Streams", strconv.FormatInt(res.RemainingStreams, 10))
	}
	if res.DenialScope != "" {
		w.Header().Set("X-Tanpopo-RateLimit-Scope", res.DenialScope)
	}
}

func (s *Server) reconcileAdmissionUsage(adm *admissionLease, usage *port.NormalizedUsage) {
	if s == nil || s.rateLimiter == nil || adm == nil || usage == nil {
		return
	}
	actual := max(int64(0), usage.InputTokens) +
		max(int64(0), usage.OutputTokens) +
		max(int64(0), usage.ReasoningTokens) +
		max(int64(0), usage.CacheWriteTokens)
	if usage.Accuracy == port.UsageAccuracyUnmeteredFlagged && actual == 0 {
		return
	}
	if len(adm.hierarchyLevels) > 0 {
		for _, lv := range adm.hierarchyLevels {
			_ = s.rateLimiter.ReconcileTokens(context.Background(), lv.Scope, adm.estTokens, actual, lv.Limits)
		}
		return
	}
	_ = s.rateLimiter.ReconcileTokens(context.Background(), adm.scope, adm.estTokens, actual, adm.limits)
}

func (s *Server) resolveTargetsWithPolicy(
	ctx context.Context,
	w http.ResponseWriter,
	reqID string,
	match snapshot.KeyMatchResult,
	pre *preAdmissionDecision,
	modelSlug string,
	requiredCaps []string,
) ([]*resolver.RankedTarget, bool) {
	var snap *snapshot.ConfigSnapshot
	if pre != nil && pre.snap != nil {
		snap = pre.snap
	} else {
		snap = s.snapshots.Current()
	}
	if snap == nil {
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "snapshot_not_ready", "api_error", "Configuration snapshot unavailable.", true)
		return nil, false
	}

	requireTested := match.Config != nil && match.Config.RequireTestedCaps
	// DOM-04 Part 2 (TP-IMP-0069): single evaluation carries the
	// shadow plan on the selected targets for the failover layer.
	// CanarySeed is minted server-side per request (SA M-1): the
	// client-honored RequestID must never seed the canary bucket, or
	// header grinding selects the canary side deterministically.
	var canarySeed [16]byte
	seedText := ""
	if _, serr := rand.Read(canarySeed[:]); serr == nil {
		seedText = hex.EncodeToString(canarySeed[:])
	} else {
		// crypto/rand exhaustion is effectively unreachable; degrade
		// to time-nanos so the seed is never a grindable constant.
		seedText = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	candidates, rej, _ := s.routeResolver.ResolveWithExplain(resolver.ResolveRequest{
		RequestID:            reqID,
		Snapshot:             snap,
		OrgID:                match.Key.OrgID,
		ProjectID:            match.Key.ProjectID,
		EnvID:                match.Key.EnvID,
		TargetModel:          modelSlug,
		EffectivePolicy:      pre.effPolicy,
		RequestedDataRegion:  pre.reqRegion,
		RequiredCapabilities: requiredCaps,
		EstimatedInputTokens: pre.estBaseIn,
		MaxOutputTokens:      pre.estMaxOut,
		RequireTestedCaps:    requireTested,
		Breaker:              s.breaker,
		PrefixTexts:          pre.prefixTexts,
		Context:              ctx,
		CanarySeed:           seedText,
		RequestTags:          pre.requestTags,
		HasTools:             pre.hasTools,
		Stateful:             pre.stateful,
		Mutating:             pre.mutating,
		Stream:               pre.stream,
	})
	if rej != nil {
		writeCanonicalError(w, reqID, rej.HTTPStatus, rej.Code, rej.ErrorType, rej.Message, rej.Retryable)
		return nil, false
	}
	if len(candidates) > 0 {
		var ok bool
		candidates, ok = s.filterCandidatesByKillSwitch(w, reqID, match.Key, candidates)
		if !ok {
			return nil, false
		}
	}
	if len(candidates) > 0 {
		telemetryFromContext(ctx).recordValidatedModel(modelSlug)
	}
	return candidates, true
}

// extractAffinityPrefixTexts pulls bounded prefix material (system texts,
// tool signatures, leading turns) from the raw client JSON for SipHash
// affinity selection (TP-IMP-0068, BR-025-01). Extraction is fail-soft:
// malformed bodies yield nil and affinity simply does not engage. Texts
// never leave process memory.
func extractAffinityPrefixTexts(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		System       json.RawMessage `json:"system"`
		Instructions json.RawMessage `json:"instructions"`
		Input        json.RawMessage `json:"input"`
		Messages     []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Function    *struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	var out []string
	appendText := func(rawMsg json.RawMessage) {
		if t := contentRawToText(rawMsg); t != "" {
			out = append(out, t)
		}
	}
	appendText(doc.System)
	appendText(doc.Instructions)
	// Responses API: input may be a single string or message-like array.
	if len(doc.Input) > 0 {
		if t := contentRawToText(doc.Input); t != "" {
			out = append(out, t)
		} else {
			var inMsgs []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			}
			if err := json.Unmarshal(doc.Input, &inMsgs); err == nil {
				for _, m := range inMsgs {
					role := strings.ToLower(strings.TrimSpace(m.Role))
					if role == "system" || role == "developer" {
						appendText(m.Content)
					}
				}
				turns := 0
				for _, m := range inMsgs {
					role := strings.ToLower(strings.TrimSpace(m.Role))
					if role == "system" || role == "developer" || role == "tool" {
						continue
					}
					appendText(m.Content)
					turns++
					if turns >= 8 {
						break
					}
				}
			}
		}
	}
	for _, m := range doc.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" || role == "developer" {
			appendText(m.Content)
		}
	}
	for _, tool := range doc.Tools {
		name, desc := tool.Name, tool.Description
		if tool.Function != nil {
			name, desc = tool.Function.Name, tool.Function.Description
		}
		if name != "" {
			out = append(out, "tool:"+name+":"+desc)
		}
		if len(out) >= 24 {
			break
		}
	}
	turns := 0
	for _, m := range doc.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" || role == "developer" || role == "tool" {
			continue
		}
		appendText(m.Content)
		turns++
		if turns >= 8 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func contentRawToText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return ""
	}
	var sb strings.Builder
	for _, part := range parts {
		switch part.Type {
		case "text", "input_text", "output_text", "":
			if part.Text != "" {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.WriteString(part.Text)
			}
		}
	}
	return sb.String()
}

// recordRoutingTTFT/Timing feed the resolver TTFT/TPOT EWMA scoring trackers
// (TP-IMP-0068, FEAT-026). Nil-safe; aborted/degenerate streams are dropped
// inside the resolver guards.
func (s *Server) recordRoutingTTFT(target *snapshot.ResolvedTarget, ttft time.Duration) {
	if s == nil || s.routeResolver == nil || target == nil || target.Deployment == nil {
		return
	}
	s.routeResolver.RecordTTFTSample(target.Deployment.ID, ttft)
}

func (s *Server) recordRoutingTPOT(target *snapshot.ResolvedTarget, total, ttft time.Duration, outputTokens int64, clientAborted bool) {
	if s == nil || s.routeResolver == nil || target == nil || target.Deployment == nil {
		return
	}
	s.routeResolver.RecordTPOTSample(target.Deployment.ID, total, ttft, outputTokens, clientAborted)
}

func estimateIngressTokensFromJSON(raw []byte) (estTotal, baseIn, maxOut int64) {
	estTotal, baseIn, maxOut, _ = estimateIngressTokensAndCountFromJSON(raw)
	return estTotal, baseIn, maxOut
}

func estimateIngressTokensAndCountFromJSON(raw []byte) (estTotal, baseIn, maxOut, completionCount int64) {
	completionCount = 1
	rawLen := int64(len(raw))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		b := max(int64(1), (rawLen+3)/4)
		return b, b, 0, 1
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		b := max(int64(1), (rawLen+3)/4)
		return b, b, 0, 1
	}

	var excessMediaBytes int64
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			break
		}
		key, ok := keyTok.(string)
		if !ok {
			break
		}
		switch key {
		case "max_completion_tokens", "max_tokens", "max_output_tokens":
			valTok, err := dec.Token()
			if err != nil {
				break
			}
			if num, ok := valTok.(json.Number); ok {
				if parsed, ok := parsePositiveJSONNumberCeiling(num); ok && parsed > maxOut {
					maxOut = parsed
				}
			} else if d, ok := valTok.(json.Delim); ok {
				excessMediaBytes += skipJSONCompositeCountMedia(dec, d, key, false)
			}
		case "n", "candidateCount", "candidate_count":
			valTok, err := dec.Token()
			if err != nil {
				break
			}
			if num, ok := valTok.(json.Number); ok {
				if parsed, ok := parsePositiveJSONNumberCeiling(num); ok && parsed > completionCount {
					completionCount = parsed
				}
			} else if d, ok := valTok.(json.Delim); ok {
				excessMediaBytes += skipJSONCompositeCountMedia(dec, d, key, false)
			}
		default:
			valTok, err := dec.Token()
			if err != nil {
				break
			}
			if v, ok := valTok.(json.Delim); ok {
				excessMediaBytes += skipJSONCompositeCountMedia(dec, v, key, isHTTPMultimodalRootKey(key))
			}
		}
	}

	effBytes := rawLen - excessMediaBytes
	if effBytes < 1 {
		effBytes = 1
	}
	baseIn = max(int64(1), (effBytes+3)/4)
	if maxOut > 0 {
		if completionCount > 1 {
			maxOut = mulCapInt64(maxOut, completionCount, 1<<62)
		}
		if maxOut >= (1<<62) || baseIn > (1<<62)-maxOut {
			return 1 << 62, baseIn, maxOut, completionCount
		}
		return baseIn + maxOut, baseIn, maxOut, completionCount
	}
	if completionCount > 1 {
		scaledDefaultOut := mulCapInt64(pricing.DefaultHoldOutputTokens, completionCount, 1<<62)
		if scaledDefaultOut >= (1<<62) || baseIn > (1<<62)-scaledDefaultOut {
			return 1 << 62, baseIn, 0, completionCount
		}
		return baseIn + scaledDefaultOut, baseIn, 0, completionCount
	}
	return baseIn, baseIn, 0, completionCount
}

func mulCapInt64(a, b, capVal int64) int64 {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a >= capVal || b >= capVal {
		return capVal
	}
	if a > capVal/b {
		return capVal
	}
	return a * b
}

func isHTTPMultimodalRootKey(key string) bool {
	return key == "messages" || key == "input"
}

func skipJSONCompositeCountMedia(dec *json.Decoder, open json.Delim, parentKey string, inMediaRoot bool) int64 {
	type frame struct {
		isObject            bool
		expectKey           bool
		curKey              string
		objName             string
		inMediaRoot         bool
		disallowedMedia     bool
		pendingBase64Excess int64
	}
	stack := []frame{{
		isObject:    open == '{',
		expectKey:   open == '{',
		curKey:      parentKey,
		objName:     parentKey,
		inMediaRoot: inMediaRoot,
	}}
	var excess int64
	for len(stack) > 0 {
		tok, err := dec.Token()
		if err != nil {
			for i := len(stack) - 1; i >= 0; i-- {
				f := stack[i]
				if f.pendingBase64Excess > 0 && !f.disallowedMedia {
					excess += f.pendingBase64Excess
				}
			}
			return excess
		}
		top := &stack[len(stack)-1]
		if d, ok := tok.(json.Delim); ok {
			nextObjName := top.objName
			if top.isObject {
				nextObjName = top.curKey
			}
			switch d {
			case '{':
				stack = append(stack, frame{isObject: true, expectKey: true, objName: nextObjName, inMediaRoot: top.inMediaRoot})
			case '[':
				stack = append(stack, frame{isObject: false, expectKey: false, curKey: top.curKey, objName: nextObjName, inMediaRoot: top.inMediaRoot})
			case '}', ']':
				if top.pendingBase64Excess > 0 && !top.disallowedMedia {
					excess += top.pendingBase64Excess
				}
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].isObject {
					stack[len(stack)-1].expectKey = true
				}
			}
			continue
		}
		if top.isObject && top.expectKey {
			if k, ok := tok.(string); ok {
				top.curKey = k
			}
			top.expectKey = false
			continue
		}
		if s, ok := tok.(string); ok {
			if top.isObject {
				switch strings.ToLower(strings.TrimSpace(top.curKey)) {
				case "mimetype", "mime_type", "media_type":
					if dm := strings.ToLower(strings.TrimSpace(s)); dm != "" && !isDiscountedMediaMIME(dm) {
						top.disallowedMedia = true
					}
				case "type":
					if dt := strings.ToLower(strings.TrimSpace(s)); strings.Contains(dt, "video") {
						top.disallowedMedia = true
					}
				}
			}
			imm, pend := mediaBlobExcessBytes(top.inMediaRoot, top.objName, top.curKey, s)
			excess += imm
			if pend > 0 {
				top.pendingBase64Excess += pend
			}
		}
		if top.isObject {
			top.expectKey = true
		}
	}
	return excess
}

func isDiscountedMediaMIME(mimeType string) bool {
	slash := strings.IndexByte(mimeType, '/')
	if slash <= 0 || slash == len(mimeType)-1 {
		return false
	}
	major := mimeType[:slash]
	switch {
	case major == "image" || major == "audio":
		return true
	case mimeType == "application/pdf" || mimeType == "application/octet-stream":
		return true
	default:
		return false
	}
}

func mediaBlobExcessBytes(inMediaRoot bool, parentObjKey, key, s string) (immediate, pendingRawBase64 int64) {
	const cappedBlobBytes = 1024
	if !inMediaRoot || len(s) <= cappedBlobBytes {
		return 0, 0
	}
	k := strings.ToLower(strings.TrimSpace(key))
	pk := strings.ToLower(strings.TrimSpace(parentObjKey))
	switch k {
	case "url", "image_url", "file_url":
		if isMediaURLParentKey(pk) && isStrictMultimodalBase64DataURI(s) {
			return int64(len(s) - cappedBlobBytes), 0
		}
	case "file_data", "image_base64", "audio_base64", "b64_json":
		if isMediaPayloadParentKey(pk) {
			if isStrictMultimodalBase64DataURI(s) {
				return int64(len(s) - cappedBlobBytes), 0
			}
			if isStrictBase64Payload(s) {
				return 0, int64(len(s) - cappedBlobBytes)
			}
		}
	case "data":
		if isMediaContainerKey(pk) {
			if isStrictMultimodalBase64DataURI(s) {
				return int64(len(s) - cappedBlobBytes), 0
			}
			if isStrictBase64Payload(s) {
				return 0, int64(len(s) - cappedBlobBytes)
			}
		}
	}
	return 0, 0
}

func isMediaURLParentKey(pk string) bool {
	switch pk {
	case "image_url", "image", "input_image", "file", "input_file", "document", "source", "input_audio", "audio", "content", "parts", "messages", "input":
		return true
	default:
		return false
	}
}

func isMediaPayloadParentKey(pk string) bool {
	switch pk {
	case "file", "input_file", "document", "image", "image_url", "input_image", "audio", "input_audio", "source", "inlinedata", "inline_data", "content", "parts", "messages", "input":
		return true
	default:
		return false
	}
}

func isMediaContainerKey(pk string) bool {
	switch pk {
	case "source", "input_audio", "inlinedata", "inline_data", "image", "audio", "file", "input_file", "document", "image_url":
		return true
	default:
		return false
	}
}

func isStrictMultimodalBase64DataURI(s string) bool {
	if len(s) < 12 || !strings.EqualFold(s[:5], "data:") {
		return false
	}
	headLimit := min(len(s), 128)
	headLower := strings.ToLower(s[5:headLimit])
	semiIdx := strings.Index(headLower, ";base64,")
	if semiIdx <= 0 {
		return false
	}
	mimeType := strings.SplitN(headLower[:semiIdx], ";", 2)[0]
	slash := strings.IndexByte(mimeType, '/')
	if slash <= 0 || slash == len(mimeType)-1 {
		return false
	}
	major := mimeType[:slash]
	subtype := mimeType[slash+1:]
	switch {
	case major == "image" || major == "audio":
	case mimeType == "application/pdf" || mimeType == "application/octet-stream":
	default:
		return false
	}
	for i := 0; i < len(subtype); i++ {
		c := subtype[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '+' || c == '-') {
			return false
		}
	}
	payloadStart := 5 + semiIdx + len(";base64,")
	return isStrictBase64Payload(s[payloadStart:])
}

func isStrictBase64Payload(s string) bool {
	if len(s) == 0 || len(s)%4 != 0 {
		return false
	}
	strictEnc := base64.StdEncoding.Strict()
	var src [4096]byte
	var dst [3072]byte
	n := len(s)
	for off := 0; off < n; off += len(src) {
		end := min(off+len(src), n)
		chunkLen := end - off
		if end < n {
			// Ensure padding '=' never appears outside the very end of the full string.
			for i := off; i < end; i++ {
				if s[i] == '=' {
					return false
				}
			}
		}
		copy(src[:chunkLen], s[off:end])
		if _, err := strictEnc.Decode(dst[:], src[:chunkLen]); err != nil {
			return false
		}
	}
	return true
}

func parsePositiveJSONNumberCeiling(num json.Number) (int64, bool) {
	if iv, err := num.Int64(); err == nil {
		if iv <= 0 {
			return 0, false
		}
		if iv >= (1 << 62) {
			return 1 << 62, true
		}
		return iv, true
	}
	fv, err := strconv.ParseFloat(num.String(), 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) && !math.IsNaN(fv) && fv > 0 {
			return 1 << 62, true
		}
		return 0, false
	}
	if math.IsNaN(fv) || fv <= 0 {
		return 0, false
	}
	if math.IsInf(fv, 1) || fv >= float64(1<<62) {
		return 1 << 62, true
	}
	return int64(math.Ceil(fv)), true
}
