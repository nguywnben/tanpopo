// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/declarative"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/sse"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"go.opentelemetry.io/otel/attribute"
)

type streamTargetContextKey struct{}

type affinityKeyContextKey struct{}

// affinityKeyFromContext returns the opaque resolver affinity key bound for
// the current attempt (TP-IMP-0068), or "" when affinity is not engaged.
func affinityKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(affinityKeyContextKey{}).(string); ok {
		return v
	}
	return ""
}

type streamTargetBinding struct {
	KeyID            string
	OrgID            string
	ProjectID        string
	SnapshotHandleID uint64
	KSHandleID       uint64

	mu              sync.RWMutex
	ConnectionID    string
	PluginInstallID string
}

func (b *streamTargetBinding) setTargetCoords(connID, installID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.ConnectionID = connID
	b.PluginInstallID = installID
	b.mu.Unlock()
}

func (b *streamTargetBinding) targetCoords() (string, string) {
	if b == nil {
		return "", ""
	}
	b.mu.RLock()
	connID, installID := b.ConnectionID, b.PluginInstallID
	b.mu.RUnlock()
	return connID, installID
}

func withStreamTargetBinding(ctx context.Context, b *streamTargetBinding) context.Context {
	return context.WithValue(ctx, streamTargetContextKey{}, b)
}

func streamTargetBindingFromContext(ctx context.Context) (*streamTargetBinding, bool) {
	if ctx == nil {
		return nil, false
	}
	b, ok := ctx.Value(streamTargetContextKey{}).(*streamTargetBinding)
	return b, ok && b != nil
}

func (s *Server) writeStreamCancelError(w http.ResponseWriter, ctx context.Context, reqID, defaultMsg string) {
	if s != nil && s.killSwitch != nil {
		if b, ok := streamTargetBindingFromContext(ctx); ok {
			connID, installID := b.targetCoords()
			if ks, blocked := s.killSwitch.CheckAdmission(killswitch.AdmissionQuery{
				OrgID:           b.OrgID,
				ProjectID:       b.ProjectID,
				VirtualKeyID:    b.KeyID,
				ConnectionID:    connID,
				PluginInstallID: installID,
			}); blocked {
				writeKillSwitchError(w, reqID, ks)
				return
			}
		}
	}
	writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", defaultMsg, false)
}

func (s *Server) abortedStreamCancelAttemptResult(w http.ResponseWriter, ctx context.Context, reqID, defaultMsg string) failover.AttemptResult {
	status := http.StatusUnauthorized
	var matchedKS *killswitch.KillSwitch
	if s != nil && s.killSwitch != nil {
		if b, ok := streamTargetBindingFromContext(ctx); ok {
			connID, installID := b.targetCoords()
			if ks, blocked := s.killSwitch.CheckAdmission(killswitch.AdmissionQuery{
				OrgID:           b.OrgID,
				ProjectID:       b.ProjectID,
				VirtualKeyID:    b.KeyID,
				ConnectionID:    connID,
				PluginInstallID: installID,
			}); blocked {
				ksCopy := *ks
				matchedKS = &ksCopy
				if ks.Level != killswitch.LevelVirtualKey {
					status = http.StatusServiceUnavailable
				}
			}
		}
	}
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  false,
		Outcome:    breaker.OutcomeCallerError,
		HTTPStatus: status,
		FlushFinal: func() {
			if matchedKS != nil {
				writeKillSwitchError(w, reqID, matchedKS)
				return
			}
			writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", defaultMsg, false)
		},
	}
}

func writeKillSwitchError(w http.ResponseWriter, reqID string, ks *killswitch.KillSwitch) {
	if ks == nil {
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "kill_switch_active", "api_error", "Request blocked by emergency kill switch.", false)
		return
	}
	switch ks.Level {
	case killswitch.LevelVirtualKey:
		writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", "Virtual Key is suspended by emergency kill switch.", false)
	case killswitch.LevelExtensionInstallation:
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "extension_quarantined", "extension_error", "Target provider adapter extension is halted by emergency kill switch.", false)
	case killswitch.LevelProviderConnection:
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "provider_connection_killed", "upstream_error", "Target provider connection is halted by emergency kill switch.", false)
	case killswitch.LevelProjectOrOrgFreeze:
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "tenant_traffic_frozen", "api_error", "Traffic for this organization or project is frozen by emergency kill switch.", false)
	default:
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "kill_switch_active", "api_error", "Request blocked by emergency kill switch.", false)
	}
}

func targetKillSwitchCoords(target *snapshot.ResolvedTarget) (connID, installID string) {
	if target == nil {
		return "", ""
	}
	if target.Connection != nil {
		connID = target.Connection.ID
	}
	if target.Adapter != nil {
		installID = target.Adapter.InstallationID
	}
	return connID, installID
}

func (s *Server) filterCandidatesByKillSwitch(
	w http.ResponseWriter,
	reqID string,
	key *snapshot.VirtualKeyView,
	candidates []*resolver.RankedTarget,
) ([]*resolver.RankedTarget, bool) {
	if s == nil || s.killSwitch == nil || key == nil || len(candidates) == 0 {
		return candidates, true
	}
	filtered := make([]*resolver.RankedTarget, 0, len(candidates))
	var firstBlocked *killswitch.KillSwitch
	for _, cand := range candidates {
		if cand == nil || cand.Target == nil {
			continue
		}
		connID, installID := targetKillSwitchCoords(cand.Target)
		if ks, blocked := s.killSwitch.CheckAdmission(killswitch.AdmissionQuery{
			OrgID:           key.OrgID,
			ProjectID:       key.ProjectID,
			VirtualKeyID:    key.ID,
			ConnectionID:    connID,
			PluginInstallID: installID,
		}); blocked {
			if firstBlocked == nil {
				firstBlocked = ks
			}
			continue
		}
		filtered = append(filtered, cand)
	}
	if len(filtered) == 0 && firstBlocked != nil {
		writeKillSwitchError(w, reqID, firstBlocked)
		return nil, false
	}
	return filtered, true
}

func (s *Server) bindHopTargetAndCheckKillSwitch(
	hopCtx context.Context,
	w http.ResponseWriter,
	reqID string,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
) (failover.AttemptResult, bool) {
	if s == nil || key == nil || target == nil {
		return failover.AttemptResult{}, true
	}
	connID, installID := targetKillSwitchCoords(target)
	if binding, ok := streamTargetBindingFromContext(hopCtx); ok {
		binding.setTargetCoords(connID, installID)
		if s.snapshots != nil && s.snapshots.Streams() != nil {
			s.snapshots.Streams().BindTarget(binding.KeyID, binding.SnapshotHandleID, connID, installID)
		}
		if s.killSwitch != nil && binding.KSHandleID != 0 {
			s.killSwitch.UpdateStreamTarget(binding.KSHandleID, connID, installID)
		}
	}
	if s.killSwitch != nil {
		if ks, blocked := s.killSwitch.CheckAdmission(killswitch.AdmissionQuery{
			OrgID:           key.OrgID,
			ProjectID:       key.ProjectID,
			VirtualKeyID:    key.ID,
			ConnectionID:    connID,
			PluginInstallID: installID,
		}); blocked {
			retryable := ks.Level == killswitch.LevelProviderConnection || ks.Level == killswitch.LevelExtensionInstallation
			status := http.StatusServiceUnavailable
			if ks.Level == killswitch.LevelVirtualKey {
				status = http.StatusUnauthorized
			}
			ksCopy := *ks
			return failover.AttemptResult{
				Succeeded:  false,
				Retryable:  retryable,
				Outcome:    breaker.OutcomeCallerError,
				HTTPStatus: status,
				FlushFinal: func() {
					writeKillSwitchError(w, reqID, &ksCopy)
				},
			}, false
		}
	}
	return failover.AttemptResult{}, true
}

func extractChatCapabilities(req *chatCompletionIngressRequest) []string {
	var caps []string
	if req == nil {
		return caps
	}
	if req.Stream {
		caps = append(caps, "streaming")
	}
	if len(req.Tools) > 0 {
		caps = append(caps, "tool_calling")
	}
	caps = appendResponseFormatCaps(caps, req.ResponseFormat)
	if effort := strings.TrimSpace(req.ReasoningEffort); effort != "" && effort != "none" {
		caps = append(caps, "reasoning")
	}
	hasVision, hasAudio, hasDoc := detectMultimodalParts(req.Messages)
	caps = appendMultimodalCaps(caps, hasVision, hasAudio, hasDoc)
	return caps
}

func extractResponsesCapabilities(req *responsesIngressRequest, inputItems []any) []string {
	var caps []string
	if req == nil {
		return caps
	}
	if req.Stream {
		caps = append(caps, "streaming")
	}
	if len(req.Tools) > 0 {
		caps = append(caps, "tool_calling")
	}
	if req.Text != nil && req.Text.Format != nil {
		caps = appendResponseFormatCaps(caps, req.Text.Format)
	}
	if req.Reasoning != nil && strings.TrimSpace(req.Reasoning.Effort) != "" {
		caps = append(caps, "reasoning")
	}
	if len(inputItems) > 0 {
		hasVision, hasAudio, hasDoc := detectMultimodalParts(inputItems)
		caps = appendMultimodalCaps(caps, hasVision, hasAudio, hasDoc)
	}
	return caps
}

func extractEmbeddingCapabilities(req *embeddingIngressRequest) []string {
	caps := []string{"embeddings"}
	if req != nil && req.Dimensions != nil {
		caps = append(caps, "custom_dimensions")
	}
	return caps
}

func appendResponseFormatCaps(caps []string, rf *responseFormat) []string {
	if rf == nil {
		return caps
	}
	switch strings.ToLower(strings.TrimSpace(rf.Type)) {
	case "json_schema":
		isStrict := (rf.Strict != nil && *rf.Strict) || (rf.JSONSchema != nil && rf.JSONSchema.Strict)
		if isStrict {
			caps = append(caps, "strict_json_schema")
		} else {
			caps = append(caps, "json_schema_loose")
		}
	case "json_object":
		caps = append(caps, "json_object")
	}
	return caps
}

func appendMultimodalCaps(caps []string, hasVision, hasAudio, hasDoc bool) []string {
	if hasVision {
		caps = append(caps, "vision")
	}
	if hasAudio {
		caps = append(caps, "audio_input")
	}
	if hasDoc {
		caps = append(caps, "document_input")
	}
	return caps
}

func (s *Server) executeRoutedPreStreamFailover(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	modelSlug string,
	candidates []*resolver.RankedTarget,
	attemptFn failover.AttemptFunc,
) failover.ExecutionResult {
	// TP-IMP-0070 adoption: client timeout clamp (FEAT-033) becomes the
	// executor request deadline; cluster breaker coordinates trips;
	// retry hops pass the cluster retry-storm budget (FEAT-032).
	reqCtxInfo, hasReqCtx := ingressRequestContextFromContext(clientCtx)
	// FEAT-033 monotonic ceiling: the client clamp (300s default at
	// admission) is re-clamped by the route request_timeout_ms carried
	// on the ranked target HERE, at failover time (QA defect 1 fix).
	var routeTimeoutMs *int64
	if len(candidates) > 0 && candidates[0] != nil {
		routeTimeoutMs = candidates[0].RequestTimeoutMs
	}
	effectiveTimeout := effectiveRequestTimeout(reqCtxInfo.ClientTimeout, routeTimeoutMs)
	var requestDeadline time.Time
	if effectiveTimeout > 0 {
		requestDeadline = time.UnixMilli(s.nowMs()).UTC().Add(effectiveTimeout)
	}
	// TTFT bound (defect 2 remedy): executor-level bound from the
	// route ttft_timeout_ms carried on the primary candidate, with
	// deployment first-byte fallback (ttftBoundForCandidate).
	var ttftTimeout time.Duration
	if len(candidates) > 0 {
		ttftTimeout = ttftBoundForCandidate(candidates[0])
	}
	// Bound the stream context so the hedged path honors the same
	// deadline (sequential path uses Config.RequestDeadline).
	if effectiveTimeout > 0 {
		var cancel context.CancelFunc
		streamCtx, cancel = context.WithTimeout(streamCtx, effectiveTimeout)
		defer cancel()
	}
	// TP-IMP-0070/FEAT-035: speculative hedging adoption. Eligible only
	// when the route opted in (hedging_policy enabled) AND the handler
	// supplied dual-hold budget coverage estimates. All mechanism
	// gates (mutating, budget, brownout cap) re-apply inside
	// ExecuteHedged; disabled-by-policy routes never reach here.
	if s.hedgeEligible(streamCtx, candidates) {
		return s.executeHedgedPreStreamFailover(w, clientCtx, streamCtx, reqID, modelSlug, candidates, attemptFn, reqCtxInfo)
	}
	execRes := failover.Execute(streamCtx, failover.Config{
		Breaker:         s.breaker,
		ClusterBreaker:  s.clusterBreaker,
		RequestDeadline: requestDeadline,
		TTFTTimeout:     ttftTimeout,
		Now:             func() time.Time { return time.UnixMilli(s.nowMs()).UTC() },
	}, candidates, func(hopCtx context.Context, attemptIdx int, cand *resolver.RankedTarget) failover.AttemptResult {
		if attemptIdx >= 2 && s.retryBudget != nil {
			orgID := ""
			if hasReqCtx {
				orgID = reqCtxInfo.OrgID
			}
			if allowed, berr := s.retryBudget.AllowRetry(hopCtx, orgID); berr == nil && !allowed {
				return failover.AttemptResult{
					Succeeded:  false,
					Retryable:  false,
					Outcome:    breaker.OutcomeCallerError,
					HTTPStatus: http.StatusServiceUnavailable,
					FlushFinal: func() {
						writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "no_compliant_deployment_available", "residency_unavailable_error", "Cluster retry budget exhausted for this window.", true)
					},
				}
			}
		}
		reqTel := telemetryFromContext(hopCtx)
		var targetID, adpID, region string
		if cand != nil && cand.Target != nil {
			reqTel.recordRouteAttempt(cand.Target, modelSlug)
			adpID, region, _ = targetTelemetryLabels(cand.Target)
			if cand.Target.Deployment != nil {
				targetID = cand.Target.Deployment.ID
			}
			if s.telemetry != nil && s.telemetry.Metrics != nil && cand.Target.Adapter != nil {
				stateStr := "ACTIVE_HEALTHY"
				var cooldownUntil *int64
				if cand.Target.Deployment != nil {
					if cand.Target.Deployment.State != "" {
						stateStr = cand.Target.Deployment.State
					}
					cooldownUntil = cand.Target.Deployment.CooldownUntilMs
				}
				if s.breaker != nil && targetID != "" {
					stateStr = s.breaker.PeekState(targetID, stateStr, cooldownUntil).State
				}
				s.telemetry.Metrics.SetDeploymentCircuitState(adpID, region, stateStr)
			}
		}
		hopSpanCtx, endHopStage := reqTel.startStage(hopCtx, "RouteAttempt",
			attribute.Int("attempt", attemptIdx+1),
			attribute.String("adapter_id", adpID),
			attribute.String("deployment_id", targetID),
			attribute.String("data_region", region),
		)
		// DOM-04 Part 1 (TP-IMP-0068): track per-deployment in-flight load
		// for bounded-load affinity/burst decisions and carry the opaque
		// affinity key to egress header assembly via context.
		attemptCtx := hopSpanCtx
		if cand != nil && cand.AffinityKey != "" {
			attemptCtx = context.WithValue(attemptCtx, affinityKeyContextKey{}, cand.AffinityKey)
		}
		if s.routeResolver != nil && targetID != "" {
			s.routeResolver.IncInflight(targetID)
		}
		attemptStart := time.UnixMilli(s.nowMs())
		res := attemptFn(attemptCtx, attemptIdx, cand)
		if s.routeResolver != nil && targetID != "" {
			s.routeResolver.DecInflight(targetID)
		}
		// TP-IMP-0070/FEAT-033: per-candidate TTFT bound resolved
		// through ttftBoundForCandidate (route value primary,
		// deployment fallback; R-1 fix — the closure previously
		// read the deployment bound only, bypassing route
		// precedence). Pre-stream overruns are upstream stalls;
		// caller errors keep their classification.
		if cand != nil && !res.StreamStarted && !res.Succeeded && res.Outcome != breaker.OutcomeCallerError && res.Outcome != breaker.OutcomeClientCanceled {
			if bound := ttftBoundForCandidate(cand); bound > 0 {
				if elapsed := time.UnixMilli(s.nowMs()).Sub(attemptStart); elapsed > bound {
					res.Outcome = breaker.OutcomeSystemFault
				}
			}
		}
		st := "ok"
		var err error
		if !res.Succeeded {
			st = fmt.Sprintf("http_%d", res.HTTPStatus)
			if res.HTTPStatus >= 500 || res.HTTPStatus == 0 {
				err = fmt.Errorf("route attempt ended with status %d", res.HTTPStatus)
			}
		}
		endHopStage(st, targetID, err)
		return res
	})
	// DOM-04 Part 2 shadow (TP-IMP-0069, FEAT-027): the resolver plan
	// rides the selected targets and Explain surfaces it, but NO spend
	// is charged here — duplicate upstream dispatch is residual
	// TPIMP0069-RES-SHADOW-DISPATCH (handler-owned writers), and the
	// latch must never drain on phantom spend. RecordShadowSpend is
	// called only when that dispatch lands and settles.

	if execRes.ClientCanceled && !execRes.StreamStarted && clientCtx != nil && clientCtx.Err() == nil && streamCtx != nil && streamCtx.Err() != nil {
		s.writeStreamCancelError(w, streamCtx, reqID, "Virtual Key was revoked or suspended before dispatch.")
		return execRes
	}
	if execRes.AttemptCount == 0 {
		if execRes.DeadlineExceeded {
			if s.closed.Load() {
				writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "server_draining_abort", "server_error", "Server is draining; request aborted before dispatch.", true)
				return execRes
			}
			if hasReqCtx && reqCtxInfo.ClientTimeout > 0 {
				writeCanonicalError(w, reqID, http.StatusGatewayTimeout, "client_deadline_exceeded", "upstream_error", "Client deadline exceeded.", true)
				return execRes
			}
			writeCanonicalError(w, reqID, http.StatusGatewayTimeout, "upstream_timeout", "upstream_error", "Upstream failover deadline exceeded.", true)
			return execRes
		}
		if execRes.ExhaustedBreaker {
			writeCanonicalError(
				w,
				reqID,
				http.StatusServiceUnavailable,
				"no_compliant_deployment_available",
				"residency_unavailable_error",
				fmt.Sprintf("No healthy compliant deployment is available for model %q.", modelSlug),
				true,
			)
		}
	}
	return execRes
}

func (s *Server) makeNormalizedUpstreamAttemptError(
	ctx context.Context,
	w http.ResponseWriter,
	reqID string,
	rt port.ProviderRuntime,
	upstreamStatus int,
	rawHdrs http.Header,
	body []byte,
) failover.AttemptResult {
	flatHdrs := flattenHTTPHeaders(rawHdrs)
	httpStatus := mapUpstreamHTTPStatus(upstreamStatus)

	code := "upstream_error"
	errType := "upstream_error"
	msg := fmt.Sprintf("Upstream provider returned HTTP %d.", upstreamStatus)
	retryableFlag := upstreamStatus == http.StatusTooManyRequests || upstreamStatus == 529 || upstreamStatus >= 500

	if rt != nil {
		if normErr, nerr := rt.NormalizeError(ctx, port.NormalizeErrorInput{
			RequestID:        reqID,
			HTTPStatus:       int32(upstreamStatus),
			SanitizedHeaders: flatHdrs,
			SanitizedBody:    body,
		}); nerr == nil {
			code = sanitizeErrorToken(normErr.CanonicalCode, "upstream_error")
			errType = sanitizeErrorToken(normErr.ErrorType, "upstream_error")
			if sMsg := sanitizePublicErrorMessage(normErr.SanitizedPublicMessage, 512); sMsg != "" {
				msg = sMsg
			}
			retryableFlag = normErr.RetryablePreStream
		}
	}

	var outcome breaker.OutcomeKind
	var retryFailover bool
	var retryAfterRaw string
	switch {
	case upstreamStatus == http.StatusTooManyRequests || upstreamStatus == 529:
		outcome = breaker.OutcomeThrottle429
		retryFailover = true
		if rawHdrs != nil {
			retryAfterRaw = strings.TrimSpace(rawHdrs.Get("Retry-After"))
		}
	case upstreamStatus >= 500 || upstreamStatus == http.StatusRequestTimeout:
		outcome = breaker.OutcomeSystemFault
		retryFailover = true
	default:
		outcome = breaker.OutcomeCallerError
		retryFailover = false
	}

	return failover.AttemptResult{
		Succeeded:     false,
		Retryable:     retryFailover,
		Outcome:       outcome,
		HTTPStatus:    upstreamStatus,
		RetryAfterRaw: retryAfterRaw,
		FlushFinal: func() {
			writeCanonicalError(w, reqID, httpStatus, code, errType, msg, retryableFlag)
		},
	}
}

func (s *Server) classifyBrokerAttemptError(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	err error,
	beforeStream bool,
) failover.AttemptResult {
	if errors.Is(err, context.Canceled) {
		if clientCtx != nil && clientCtx.Err() == nil && streamCtx != nil && streamCtx.Err() != nil {
			msg := "Virtual Key was revoked or suspended before response dispatch."
			if !beforeStream {
				msg = "Virtual Key was revoked or suspended before stream dispatch."
			}
			return s.abortedStreamCancelAttemptResult(w, streamCtx, reqID, msg)
		}
		return failover.AttemptResult{
			Succeeded: false,
			Retryable: false,
			Outcome:   breaker.OutcomeClientCanceled,
		}
	}

	var bErr *broker.Error
	if errors.As(err, &bErr) {
		if bErr.HTTPStatus >= 400 && bErr.HTTPStatus < 500 {
			return failover.AttemptResult{
				Succeeded:  false,
				Retryable:  false,
				Outcome:    breaker.OutcomeCallerError,
				HTTPStatus: bErr.HTTPStatus,
				FlushFinal: func() {
					s.writeBrokerOrEgressError(w, reqID, err)
				},
			}
		}
		st := bErr.HTTPStatus
		if st <= 0 {
			st = http.StatusBadGateway
		}
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: st,
			FlushFinal: func() {
				s.writeBrokerOrEgressError(w, reqID, err)
			},
		}
	}

	var eErr *egress.Error
	if errors.As(err, &eErr) {
		st := eErr.HTTPStatus
		if st <= 0 {
			st = http.StatusForbidden
		}
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  false,
			Outcome:    breaker.OutcomeCallerError,
			HTTPStatus: st,
			FlushFinal: func() {
				s.writeBrokerOrEgressError(w, reqID, err)
			},
		}
	}

	st := http.StatusBadGateway
	if errors.Is(err, context.DeadlineExceeded) {
		st = http.StatusGatewayTimeout
	}
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  true,
		Outcome:    breaker.OutcomeSystemFault,
		HTTPStatus: st,
		FlushFinal: func() {
			s.writeBrokerOrEgressError(w, reqID, err)
		},
	}
}

func (s *Server) classifyPreparedAttemptError(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	err error,
) failover.AttemptResult {
	if errors.Is(err, context.Canceled) {
		if clientCtx != nil && clientCtx.Err() == nil && streamCtx != nil && streamCtx.Err() != nil {
			return s.abortedStreamCancelAttemptResult(w, streamCtx, reqID, "Virtual Key was revoked or suspended before dispatch.")
		}
		return failover.AttemptResult{
			Succeeded: false,
			Retryable: false,
			Outcome:   breaker.OutcomeClientCanceled,
		}
	}
	var pErr *preparedRequestErr
	if errors.As(err, &pErr) {
		if pErr.cause != nil {
			var bErr *broker.Error
			var eErr *egress.Error
			if errors.As(pErr.cause, &bErr) || errors.As(pErr.cause, &eErr) {
				status := http.StatusBadGateway
				if bErr != nil {
					if bErr.HTTPStatus > 0 {
						status = bErr.HTTPStatus
					}
				} else if eErr != nil {
					if eErr.HTTPStatus > 0 {
						status = eErr.HTTPStatus
					} else {
						status = http.StatusForbidden
					}
				}
				return failover.AttemptResult{
					Succeeded:  false,
					Retryable:  false,
					Outcome:    breaker.OutcomeCallerError,
					HTTPStatus: status,
					FlushFinal: func() {
						s.writePreparedRequestError(w, reqID, err)
					},
				}
			}
		} else if pErr.httpStatus >= 400 && pErr.httpStatus < 500 {
			return failover.AttemptResult{
				Succeeded:  false,
				Retryable:  false,
				Outcome:    breaker.OutcomeCallerError,
				HTTPStatus: pErr.httpStatus,
				FlushFinal: func() {
					s.writePreparedRequestError(w, reqID, err)
				},
			}
		}
	}
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  true,
		Outcome:    breaker.OutcomeSystemFault,
		HTTPStatus: http.StatusBadGateway,
		FlushFinal: func() {
			s.writePreparedRequestError(w, reqID, err)
		},
	}
}

func classifyMidStreamPumpOutcome(clientCtx, streamCtx context.Context, pumpRes sse.PumpResult, pumpErr error) breaker.OutcomeKind {
	if pumpRes.ClientDisconnected || errors.Is(pumpErr, context.Canceled) {
		if clientCtx != nil && clientCtx.Err() == nil && streamCtx != nil && streamCtx.Err() != nil {
			return breaker.OutcomeCallerError
		}
		return breaker.OutcomeClientCanceled
	}
	return breaker.OutcomeSystemFault
}

func (s *Server) classifyTransformResponseError(
	w http.ResponseWriter,
	clientCtx context.Context,
	ctx context.Context,
	reqID string,
	err error,
	malformedMsg string,
) failover.AttemptResult {
	if errors.Is(err, context.Canceled) {
		if clientCtx != nil && clientCtx.Err() == nil && ctx != nil && ctx.Err() != nil {
			return s.abortedStreamCancelAttemptResult(w, ctx, reqID, "Virtual Key was revoked or suspended before response dispatch.")
		}
		return failover.AttemptResult{
			Succeeded: false,
			Retryable: false,
			Outcome:   breaker.OutcomeClientCanceled,
		}
	}
	if errors.Is(err, declarative.ErrUpstreamMalformedResponse) {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusBadGateway,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_malformed_response", "upstream_error", malformedMsg, false)
			},
		}
	}
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  true,
		Outcome:    breaker.OutcomeSystemFault,
		HTTPStatus: http.StatusBadGateway,
		FlushFinal: func() {
			s.writeRuntimeFaultError(w, reqID, err)
		},
	}
}

// drainingAbortResult is the zero-drop drain fence terminal for
// pre-stream attempts aborted by server shutdown (TP-IMP-0070/
// FEAT-036): client-canceled classification (never penalizes SM-04)
// with the server_draining_abort wire code. Mid-stream emission rides
// the handler SSE pumps (addendum files).
func (s *Server) drainingAbortResult(w http.ResponseWriter, reqID string) failover.AttemptResult {
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  false,
		Outcome:    breaker.OutcomeClientCanceled,
		HTTPStatus: http.StatusServiceUnavailable,
		FlushFinal: func() {
			writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "server_draining_abort", "server_error", "Server is draining; stream aborted.", true)
		},
	}
}

func (s *Server) classifyPreStreamPumpAttemptError(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	pumpErr error,
) failover.AttemptResult {
	if s != nil && s.closed.Load() {
		return s.drainingAbortResult(w, reqID)
	}
	if errors.Is(pumpErr, sse.ErrLineTooLarge) {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  false,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusBadGateway,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_malformed_response", "upstream_error", "Upstream SSE stream exceeded maximum line byte limit.", false)
			},
		}
	}
	if errors.Is(pumpErr, context.DeadlineExceeded) || errors.Is(pumpErr, sse.ErrIdleChunkTimeout) {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusGatewayTimeout,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusGatewayTimeout, "upstream_timeout", "upstream_error", "Upstream SSE stream timed out before emitting first frame.", true)
			},
		}
	}
	if errors.Is(pumpErr, context.Canceled) {
		if clientCtx != nil && clientCtx.Err() == nil && streamCtx != nil && streamCtx.Err() != nil {
			return s.abortedStreamCancelAttemptResult(w, streamCtx, reqID, "Virtual Key was revoked or suspended before stream dispatch.")
		}
		return failover.AttemptResult{
			Succeeded: false,
			Retryable: false,
			Outcome:   breaker.OutcomeClientCanceled,
		}
	}
	if errors.Is(pumpErr, port.ErrExecutionFault) {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusBadGateway,
			FlushFinal: func() {
				s.writeRuntimeFaultError(w, reqID, pumpErr)
			},
		}
	}
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  true,
		Outcome:    breaker.OutcomeSystemFault,
		HTTPStatus: http.StatusBadGateway,
		FlushFinal: func() {
			writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_malformed_response", "upstream_error", "Upstream stream terminated before emitting a valid SSE frame.", false)
		},
	}
}

func classifyRuntimeLoadAttemptError(w http.ResponseWriter, s *Server, reqID string, rtErr error) failover.AttemptResult {
	var fault *wasm.ExecutionFaultError
	if errors.As(rtErr, &fault) && fault.Kind == wasm.FaultKindQuarantined {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusServiceUnavailable,
			FlushFinal: func() {
				s.writeRuntimeFaultError(w, reqID, rtErr)
			},
		}
	}
	return failover.AttemptResult{
		Succeeded:  false,
		Retryable:  true,
		Outcome:    breaker.OutcomeSystemFault,
		HTTPStatus: http.StatusBadGateway,
		FlushFinal: func() {
			s.writeRuntimeFaultError(w, reqID, rtErr)
		},
	}
}

// --- TP-IMP-0070 speculative hedging adoption (FEAT-035) ---

type hedgeBudgetContextKey struct{}

type hedgeBudgetContext struct {
	primaryHold int64
	hedgeHold   int64
	covers      func(primaryHold, hedgeHold int64) bool
}

func hedgeBudgetFromContext(ctx context.Context) (hedgeBudgetContext, bool) {
	if ctx == nil {
		return hedgeBudgetContext{}, false
	}
	hb, ok := ctx.Value(hedgeBudgetContextKey{}).(hedgeBudgetContext)
	return hb, ok
}

type legWriterContextKey struct{}

// legWriterFromContext returns the per-leg capture writer installed by
// the hedged executor. Streaming handlers resolve it at hop entry so
// legacy sequential calls (no value) keep writing to the real writer.
func legWriterFromContext(ctx context.Context) (http.ResponseWriter, bool) {
	if ctx == nil {
		return nil, false
	}
	lw, ok := ctx.Value(legWriterContextKey{}).(http.ResponseWriter)
	return lw, ok && lw != nil
}

// hedgeEligible reports whether the hedged race may run for this
// request: route hedging_policy enabled on the primary candidate and
// handler-supplied dual-hold budget estimates present.
func (s *Server) hedgeEligible(streamCtx context.Context, candidates []*resolver.RankedTarget) bool {
	if len(candidates) < 2 || candidates[0] == nil || candidates[0].Hedging == nil || !candidates[0].Hedging.Enabled {
		return false
	}
	_, ok := hedgeBudgetFromContext(streamCtx)
	return ok
}

func (s *Server) hedgeGateFor(pct int) *failover.HedgeRateGate {
	s.hedgeGatesMu.Lock()
	defer s.hedgeGatesMu.Unlock()
	if s.hedgeGates == nil {
		s.hedgeGates = make(map[int]*failover.HedgeRateGate)
	}
	g, ok := s.hedgeGates[pct]
	if !ok {
		g = failover.NewHedgeRateGate(pct, nil)
		s.hedgeGates[pct] = g
	}
	return g
}

// hedgeCaptureWriter buffers headers/status per leg and streams body
// writes as ChunkEvents. The first write (or flush) carries the header
// snapshot + status on the FirstToken event; the consumer commits them
// to the client writer only for the winning leg. Loser writes are
// drained by the executor and never reach the client.
type hedgeCaptureWriter struct {
	out         chan<- failover.ChunkEvent
	mu          sync.Mutex
	header      http.Header
	status      int
	wroteHeader bool
	firstSent   bool
}

func newHedgeCaptureWriter(out chan<- failover.ChunkEvent) *hedgeCaptureWriter {
	return &hedgeCaptureWriter{out: out, header: make(http.Header), status: http.StatusOK}
}

func (w *hedgeCaptureWriter) Header() http.Header { return w.header }

func (w *hedgeCaptureWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
}

func (w *hedgeCaptureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	ev := failover.ChunkEvent{Data: append([]byte(nil), p...), Executed: true}
	if !w.firstSent {
		w.firstSent = true
		ev.FirstToken = true
		ev.Header = maps.Clone(w.header)
		ev.Status = w.status
	}
	w.out <- ev
	return len(p), nil
}

func (w *hedgeCaptureWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	if !w.firstSent {
		w.firstSent = true
		w.out <- failover.ChunkEvent{FirstToken: true, Header: maps.Clone(w.header), Status: w.status, Executed: true}
	}
}

// executeHedgedPreStreamFailover races the primary against the next
// ranked candidate under the FEAT-035 mechanism gates. Breaker
// acquire/record and telemetry run per leg exactly as in the
// sequential wrapper; the winner's captured stream is the only bytes
// committed to the client writer.
func (s *Server) executeHedgedPreStreamFailover(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	modelSlug string,
	candidates []*resolver.RankedTarget,
	attemptFn failover.AttemptFunc,
	reqCtxInfo ingressRequestContext,
) failover.ExecutionResult {
	policy := candidates[0].Hedging
	hb, _ := hedgeBudgetFromContext(streamCtx)
	cfg := failover.HedgingConfig{
		Policy: failover.HedgingPolicy{
			Enabled:         policy.Enabled,
			HedgeDelay:      time.Duration(policy.HedgeAfterMs) * time.Millisecond,
			MaxHedgeRatePct: int(policy.MaxHedgeRatePct),
		},
		Gate:         s.hedgeGateFor(int(policy.MaxHedgeRatePct)),
		BudgetCovers: hb.covers,
	}
	req := failover.HedgeRequest{
		Mutating:    reqCtxInfo.Mutating,
		Stateful:    reqCtxInfo.Stateful,
		PrimaryHold: hb.primaryHold,
		HedgeHold:   hb.hedgeHold,
	}

	type legState struct {
		res          failover.AttemptResult
		ran          bool
		breakerState string
	}
	states := make([]legState, 2)
	var statesMu sync.Mutex

	makeLeg := func(leg int) failover.LegFunc {
		return func(ctx context.Context, _ int, out chan<- failover.ChunkEvent) {
			cand := candidates[leg]
			dep := cand.Target.Deployment
			if rt := telemetryFromContext(ctx); rt != nil {
				rt.recordRouteAttempt(cand.Target, modelSlug)
			}

			var allowed bool
			var brState string
			var isProbe bool
			var release func()
			if s.clusterBreaker != nil {
				allowed, brState, isProbe, release = s.clusterBreaker.AcquireAttempt(ctx, dep.OrgID, dep.ID, dep.State, dep.CooldownUntilMs)
			} else {
				allowed, brState, isProbe, release = s.breaker.AcquireAttempt(dep.ID, dep.State, dep.CooldownUntilMs)
			}
			if !allowed {
				oc := breaker.OutcomeSystemFault
				if brState == breaker.StateThrottledCooldown {
					oc = breaker.OutcomeThrottle429
				}
				statesMu.Lock()
				states[leg] = legState{
					res:          failover.AttemptResult{Succeeded: false, Retryable: true, Outcome: oc, HTTPStatus: http.StatusServiceUnavailable},
					breakerState: brState,
				}
				statesMu.Unlock()
				out <- failover.ChunkEvent{Done: true, Err: fmt.Errorf("breaker %s", brState), Executed: false}
				return
			}
			if release != nil {
				defer release()
			}

			cw := newHedgeCaptureWriter(out)
			legCtx := context.WithValue(ctx, legWriterContextKey{}, http.ResponseWriter(cw))
			legStart := time.Now()
			res := attemptFn(legCtx, leg+1, cand)
			// FEAT-033 TTFT classification per leg (defect 2 remedy,
			// hedged path): pre-stream overrun past the route TTFT
			// bound (deployment fallback) is an upstream stall.
			if !res.StreamStarted && !res.Succeeded && res.Outcome != breaker.OutcomeCallerError && res.Outcome != breaker.OutcomeClientCanceled {
				if bound := ttftBoundForCandidate(cand); bound > 0 && time.Since(legStart) > bound {
					res.Outcome = breaker.OutcomeSystemFault
				}
			}

			outcome := breaker.AttemptOutcome{Kind: res.Outcome, IsProbe: isProbe}
			if s.clusterBreaker != nil {
				s.clusterBreaker.RecordOutcome(ctx, dep.OrgID, dep.ID, outcome)
			} else {
				s.breaker.RecordOutcome(dep.ID, outcome)
			}
			post := s.breaker.PeekState(dep.ID, dep.State, dep.CooldownUntilMs)
			statesMu.Lock()
			states[leg] = legState{res: res, ran: true, breakerState: post.State}
			statesMu.Unlock()

			acc := ""
			if res.StreamStarted || res.HTTPStatus != 0 {
				// Executed loser settles UNRECONCILED in production until
				// TP-IMP-0071 persistence lands (never RELEASED_ABORTED).
				acc = failover.SettlementUnreconciled
			}
			var legErr error
			if !res.Succeeded {
				legErr = fmt.Errorf("attempt outcome=%v status=%d", res.Outcome, res.HTTPStatus)
			}
			out <- failover.ChunkEvent{Done: true, Err: legErr, Executed: true, UsageAccuracy: acc}
		}
	}

	outChan := make(chan failover.ChunkEvent, 64)
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		headersWritten := false
		flusher, _ := w.(http.Flusher)
		for ev := range outChan {
			if ev.Header != nil && !headersWritten {
				for k, vs := range ev.Header {
					for _, v := range vs {
						w.Header().Add(k, v)
					}
				}
				status := ev.Status
				if status == 0 {
					status = http.StatusOK
				}
				w.WriteHeader(status)
				headersWritten = true
			}
			if len(ev.Data) > 0 {
				_, _ = w.Write(ev.Data)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
	}()

	hedgeRes, _ := failover.ExecuteHedged(streamCtx, cfg, req, makeLeg(0), makeLeg(1), outChan)
	close(outChan)
	<-consumerDone

	execRes := failover.ExecutionResult{AttemptCount: 0}
	for leg := 0; leg < 2; leg++ {
		st := states[leg]
		dep := candidates[leg].Target.Deployment
		if st.ran {
			execRes.AttemptCount++
		}
		execRes.Traces = append(execRes.Traces, failover.RouteAttemptTrace{
			AttemptIndex:  leg + 1,
			DeploymentID:  dep.ID,
			DataRegion:    dep.DataRegion,
			BreakerState:  st.breakerState,
			HTTPStatus:    st.res.HTTPStatus,
			Outcome:       st.res.Outcome,
			StreamStarted: st.res.StreamStarted,
		})
	}
	if hedgeRes.WinnerLeg >= 0 && hedgeRes.WinnerLeg < len(candidates) {
		wres := states[hedgeRes.WinnerLeg].res
		execRes.Winner = candidates[hedgeRes.WinnerLeg]
		execRes.Succeeded = wres.Succeeded || wres.StreamStarted
		execRes.StreamStarted = wres.StreamStarted
	}
	return execRes
}

// writeServerDrainingAbortFrame emits the FEAT-036 mid-stream drain
// abort exactly once per drained stream (handler pump error branches
// call it single-threaded): an SSE error event with no [DONE] after it.
func writeServerDrainingAbortFrame(w http.ResponseWriter, reqID string) {
	payload, err := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":       "server_draining_abort",
			"type":       "server_error",
			"message":    "Server is draining; stream aborted.",
			"request_id": reqID,
			"retryable":  false,
		},
	})
	if err != nil {
		payload = []byte(`{"error":{"code":"server_draining_abort","type":"server_error","message":"Server is draining; stream aborted.","retryable":false}}`)
	}
	_, _ = w.Write([]byte("event: error\ndata: "))
	_, _ = w.Write(payload)
	_, _ = w.Write([]byte("\n\n"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// withHedgeBudgetContext installs dual-hold budget estimates and the
// upfront coverage probe for hedged execution (TP-IMP-0070/FEAT-035).
// The probe reserves the hedge hold and immediately releases it: a
// successful probe proves hold(Primary)+hold(Hedge) fits remaining
// balance without placing a second durable hold (placement and loser
// settlement persistence ride TP-IMP-0071). Any failure leaves the
// context untouched, so hedging stays ineligible and the sequential
// path runs unchanged.
func (s *Server) withHedgeBudgetContext(streamCtx, clientCtx context.Context, budgetSess *requestBudgetSession, candidates []*resolver.RankedTarget) context.Context {
	if budgetSess == nil || budgetSess.svc == nil || len(candidates) < 2 ||
		candidates[0] == nil || candidates[0].Hedging == nil || !candidates[0].Hedging.Enabled {
		return streamCtx
	}
	hP, eP := budgetSess.estimateHold(candidates[0].Target)
	hH, eH := budgetSess.estimateHold(candidates[1].Target)
	if eP != nil || eH != nil || hP <= 0 || hH <= 0 {
		return streamCtx
	}
	hb := hedgeBudgetContext{
		primaryHold: hP,
		hedgeHold:   hH,
		covers: func(a, b int64) bool {
			if a != hP || b != hH {
				return false
			}
			probe, perr := budgetSess.svc.Reserve(clientCtx, ledger.ReserveRequest{
				OrgID:        budgetSess.orgID,
				ProjectID:    budgetSess.projectID,
				EnvID:        budgetSess.envID,
				VirtualKeyID: budgetSess.vkeyID,
				RequestID:    budgetSess.ledgerReqID + ":hedge-probe",
				HoldMicros:   b,
			})
			if perr != nil {
				return false
			}
			_, _ = budgetSess.svc.Release(clientCtx, budgetSess.orgID, probe.ID)
			return true
		},
	}
	return context.WithValue(streamCtx, hedgeBudgetContextKey{}, hb)
}

// ttftBoundForCandidate resolves the FEAT-033 TTFT bound for a
// candidate: the route ttft_timeout_ms carried on RankedTarget
// wins (AC-033-01 route value); the deployment
// first_byte_timeout_ms is the fallback when the route sets no
// bound. Zero means unbounded.
func ttftBoundForCandidate(cand *resolver.RankedTarget) time.Duration {
	if cand == nil {
		return 0
	}
	if cand.TTFTTimeoutMs != nil && *cand.TTFTTimeoutMs > 0 {
		return time.Duration(*cand.TTFTTimeoutMs) * time.Millisecond
	}
	if cand.Target != nil && cand.Target.Deployment != nil {
		if fb := cand.Target.Deployment.FirstByteTimeoutMs; fb > 0 {
			return time.Duration(fb) * time.Millisecond
		}
	}
	return 0
}

// effectiveRequestTimeout applies the FEAT-033 monotonic ceiling:
// the effective deadline is the tighter of the admission-clamped
// client timeout and the route request_timeout_ms (QA defect 1 fix).
// A zero client timeout defers to the route bound alone; a nil route
// bound leaves the client clamp unchanged.
func effectiveRequestTimeout(clientTimeout time.Duration, routeTimeoutMs *int64) time.Duration {
	eff := clientTimeout
	if routeTimeoutMs != nil && *routeTimeoutMs > 0 {
		routeBound := time.Duration(*routeTimeoutMs) * time.Millisecond
		if eff <= 0 || routeBound < eff {
			eff = routeBound
		}
	}
	return eff
}
