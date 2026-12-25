// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/ingress/blob"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/sse"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"go.opentelemetry.io/otel/attribute"
)

type responsesIngressRequest struct {
	Model     string
	Input     any
	Stream    bool
	Tools     []any
	Reasoning *struct {
		Effort string
	}
	Text *struct {
		Format *responseFormat
	}
	// Stateful references (TP-IMP-0067, DEC-CAND-06=A). All are
	// rejected pre-dispatch under STATELESS_DEFAULT posture.
	PreviousResponseID string
	ConversationID     string
	Background         bool
	Store              *bool
	Include            []string
}

func parseStrictResponsesRequest(raw []byte) (*responsesIngressRequest, error) {
	obj, err := blob.DecodeStrictJSONObject(raw)
	if err != nil {
		return nil, err
	}
	req := &responsesIngressRequest{}
	if v, ok := obj["model"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("field 'model' must be a string")
		}
		req.Model = s
	}
	if v, ok := obj["input"]; ok {
		req.Input = v
	}
	if v, ok := obj["stream"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("field 'stream' must be a boolean")
		}
		req.Stream = b
	}
	if v, ok := obj["tools"]; ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("field 'tools' must be an array")
		}
		req.Tools = arr
	}
	if v, ok := obj["reasoning"]; ok && v != nil {
		rm, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("field 'reasoning' must be an object")
		}
		req.Reasoning = &struct{ Effort string }{}
		if eff, ok := rm["effort"]; ok && eff != nil {
			s, ok := eff.(string)
			if !ok {
				return nil, fmt.Errorf("field 'reasoning.effort' must be a string")
			}
			req.Reasoning.Effort = s
		}
	}
	if v, ok := obj["previous_response_id"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("field 'previous_response_id' must be a string")
		}
		req.PreviousResponseID = s
	}
	if v, ok := obj["conversation"]; ok && v != nil {
		switch cv := v.(type) {
		case string:
			req.ConversationID = cv
		case map[string]any:
			idv, present := cv["id"]
			if !present || idv == nil {
				return nil, fmt.Errorf("field 'conversation.id' is required when 'conversation' is an object")
			}
			s, ok := idv.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return nil, fmt.Errorf("field 'conversation.id' must be a non-empty string")
			}
			req.ConversationID = s
		default:
			return nil, fmt.Errorf("field 'conversation' must be a string or object")
		}
	}
	if v, ok := obj["conversation_id"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("field 'conversation_id' must be a string")
		}
		if req.ConversationID == "" {
			req.ConversationID = s
		}
	}
	if v, ok := obj["background"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("field 'background' must be a boolean")
		}
		req.Background = b
	}
	if v, ok := obj["store"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("field 'store' must be a boolean")
		}
		req.Store = &b
	}
	if v, ok := obj["include"]; ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("field 'include' must be an array")
		}
		for _, elem := range arr {
			s, ok := elem.(string)
			if !ok {
				return nil, fmt.Errorf("field 'include' entries must be strings")
			}
			req.Include = append(req.Include, s)
		}
	}
	if v, ok := obj["text"]; ok && v != nil {
		tm, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("field 'text' must be an object")
		}
		req.Text = &struct{ Format *responseFormat }{}
		if f, ok := tm["format"]; ok && f != nil {
			rf, err := parseStrictResponseFormat(f)
			if err != nil {
				return nil, err
			}
			req.Text.Format = rf
		}
	}
	return req, nil
}

func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/responses")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST is required on /v1/responses.", false)
		return
	}

	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/responses")
	if !ok {
		return
	}
	defer cancelStream()
	defer s.snapshots.Streams().Unregister(match.Key.ID, handleID)

	rawBody, ok := s.readBoundedBody(w, r, meta.RequestID)
	if !ok {
		return
	}
	defer clear(rawBody)

	reqEnvelope, err := parseStrictResponsesRequest(rawBody)
	if err != nil {
		writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
		return
	}
	modelSlug := strings.TrimSpace(reqEnvelope.Model)
	inputItems, validInput := parseResponsesInput(reqEnvelope.Input)
	if modelSlug == "" || !validInput {
		writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Both 'model' and valid non-empty 'input' are required.", false)
		return
	}
	// BR-003-02 remote-MCP firewall: unapproved hosted MCP tools are
	// rejected pre-egress with 0 outbound bytes (AC-003-03).
	if deniedURL := deniedRemoteMCPServerURL(reqEnvelope.Tools, match.Key); deniedURL != "" {
		s.recordResponsesSecurityDenial(r.Context(), match.Key, meta.RequestID, "remote_mcp_bypass_denied", deniedURL)
		writeCanonicalError(w, meta.RequestID, http.StatusForbidden, "remote_mcp_bypass_denied", "permission_error", "Hosted remote MCP tools are not allowlisted for this Virtual Key.", false)
		return
	}
	// TP-IMP-0077 (FEAT-054/055/057): pre-egress guardrail pipeline
	// (see chat_completions.go wiring note; AC-054-01/AC-057-01).
	// Under REVERSIBLE_TOKENIZE_RAM the body is tokenized and
	// re-parsed so capability/thread logic sees placeholders only.
	tokenizedBody, guardTok, guardOK := s.enforceGuardrailPreEgress(w, r, meta.RequestID, match.Key, rawBody)
	if !guardOK {
		return
	}
	if guardTok != nil {
		defer guardTok.Close()
		streamCtx = withGuardrailTokenizer(streamCtx, guardTok)
		rawBody = tokenizedBody
		reparsed, perr := parseStrictResponsesRequest(rawBody)
		if perr != nil {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
			return
		}
		reqEnvelope = reparsed
		inputItems, validInput = parseResponsesInput(reqEnvelope.Input)
		if !validInput {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Both 'model' and valid non-empty 'input' are required.", false)
			return
		}
	}
	// DEC-CAND-06=A stateless-default guard + opt-in encrypted-thread
	// hydration (TP-IMP-0067). Unwired store = stateless posture.
	effectiveBody := rawBody
	var threadBinding *responsesThreadBinding
	effectiveInputItems := inputItems
	if reqEnvelope.PreviousResponseID != "" || reqEnvelope.ConversationID != "" || reqEnvelope.Background {
		binding, rewritten, ok := s.resolveResponsesThreadBinding(r.Context(), w, meta.RequestID, match.Key, reqEnvelope, inputItems, rawBody)
		if !ok {
			return
		}
		threadBinding = binding
		effectiveBody = rewritten
		effectiveInputItems = binding.effectiveInputItems
	} else {
		forced, ferr := forceResponsesStoreFalse(rawBody)
		if ferr != nil {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
			return
		}
		effectiveBody = forced
	}
	estTokens, estBaseIn, estMaxOut := estimateIngressTokensFromJSON(rawBody)
	preAdm, ok := s.evaluatePreAdmissionPolicy(w, r.WithContext(streamCtx), meta.RequestID, match, modelSlug, rawBody, estTokens, estBaseIn, estMaxOut)
	if !ok {
		return
	}

	var idemClaim *idempotency.Claim
	var admLease *admissionLease
	if len(r.Header.Values("Idempotency-Key")) > 0 {
		if !s.acquirePreIdempotencyRPM(w, r, meta.RequestID, match, preAdm) {
			return
		}
		claim, replayedOrRejected := s.beginIdempotency(w, r, meta.RequestID, match.Key, "/v1/responses", rawBody)
		if replayedOrRejected {
			return
		}
		idemClaim = claim
		if idemClaim != nil {
			defer idemClaim.AbortOrMarkIndeterminate(context.Background())
		}
		lease, ok := s.acquirePostIdempotencyTPM(w, r, meta.RequestID, match, preAdm)
		if !ok {
			return
		}
		admLease = lease
	} else {
		lease, ok := s.acquireRateLimits(w, r, meta.RequestID, match, preAdm, reqEnvelope.Stream)
		if !ok {
			return
		}
		admLease = lease
	}
	defer admLease.Release()

	requiredCaps := extractResponsesCapabilities(reqEnvelope, inputItems)
	candidates, ok := s.resolveTargetsWithPolicy(r.Context(), w, meta.RequestID, match, preAdm, modelSlug, requiredCaps)
	if !ok {
		return
	}

	budgetSess := s.newRequestBudgetSession(r.Context(), match.Key, meta.RequestID, modelSlug, rawBody, preAdm, effectiveInputItems)
	if !budgetSess.reserveInitial(r.Context(), w, candidates) {
		return
	}
	defer budgetSess.releaseIfUnsettled()

	streamCtx = s.withHedgeBudgetContext(streamCtx, r.Context(), budgetSess, candidates)
	s.executeRoutedPreStreamFailover(w, r.Context(), streamCtx, meta.RequestID, modelSlug, candidates, func(hopCtx context.Context, _ int, cand *resolver.RankedTarget) failover.AttemptResult {
		// TP-IMP-0070/FEAT-035: hedged legs write to a capture writer
		// resolved from the hop context; sequential hops see the real w.
		hopW := w
		if lw, ok := legWriterFromContext(hopCtx); ok {
			hopW = lw
		}
		return s.executeResponsesHop(hopW, r.Context(), hopCtx, meta, match.Key, cand.Target, effectiveBody, reqEnvelope, modelSlug, idemClaim, admLease, budgetSess, threadBinding)
	})
}

func (s *Server) executeResponsesHop(
	w http.ResponseWriter,
	clientCtx context.Context,
	hopCtx context.Context,
	meta ingressContext,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
	rawBody []byte,
	reqEnvelope *responsesIngressRequest,
	modelSlug string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
	threadBinding *responsesThreadBinding,
) failover.AttemptResult {
	if crossVendorSignatureMismatch(threadBinding, target) {
		// R4 (DOM-22 §3.1): opaque encrypted reasoning sealed by one
		// vendor family must never replay to an incompatible vendor.
		// Fail closed pre-egress; /compact stripping is out of scope.
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  false,
			Outcome:    breaker.OutcomeCallerError,
			HTTPStatus: http.StatusBadRequest,
			FlushFinal: func() {
				writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "cross_vendor_signature_incompatible", "invalid_request_error", "Conversation history contains encrypted reasoning from an incompatible vendor; resend without previous_response_id.", false)
			},
		}
	}
	if abortRes, ok := s.bindHopTargetAndCheckKillSwitch(hopCtx, w, meta.RequestID, key, target); !ok {
		return abortRes
	}
	if abortRes, ok := budgetSess.ensureHoldForTarget(hopCtx, w, target); !ok {
		return abortRes
	}
	cachedRT, rtErr := s.getOrLoadAdapterRuntime(hopCtx, target)
	if rtErr != nil {
		if errors.Is(rtErr, context.Canceled) {
			return s.classifyBrokerAttemptError(w, clientCtx, hopCtx, meta.RequestID, rtErr, true)
		}
		return classifyRuntimeLoadAttemptError(w, s, meta.RequestID, rtErr)
	}
	defer cachedRT.release()

	offloadRes, offloadErr := blob.OffloadEndpointMultimodalRequest(
		hopCtx,
		meta.RequestID,
		rawBody,
		target.Deployment.UpstreamModelName,
		reqEnvelope.Stream,
		s.maxReqBodyBytes,
		s.remoteMediaPolicy,
		"input",
	)
	if offloadErr != nil {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  false,
			Outcome:    breaker.OutcomeCallerError,
			HTTPStatus: http.StatusBadRequest,
			FlushFinal: func() {
				s.writeBlobError(w, meta.RequestID, offloadErr)
			},
		}
	}
	defer offloadRes.Scrub()

	_, egressReq, constraint, err := s.transformAndBuildEgress(
		hopCtx,
		meta,
		key,
		target,
		cachedRT,
		offloadRes.NormalizedJSON,
		offloadRes.BlobRefs,
		offloadRes.HostBlobs,
		"responses",
	)
	if err != nil {
		return s.classifyPreparedAttemptError(w, clientCtx, hopCtx, meta.RequestID, err)
	}
	defer clear(egressReq.BodyBytes)

	rt := cachedRT.rt
	if threadBinding != nil {
		// Thread-bound turns surface the minted tpr_* handle as the
		// response id so the client can chain previous_response_id.
		rt = &responsesThreadIDRuntime{ProviderRuntime: rt, responseID: threadBinding.responseID}
	}
	if reqEnvelope.Stream {
		return s.executeStreamingResponsesAttempt(w, clientCtx, hopCtx, meta.RequestID, rt, egressReq, constraint, target, modelSlug, idemClaim, admLease, budgetSess, threadBinding)
	}
	return s.executeSyncResponsesAttempt(w, clientCtx, hopCtx, meta.RequestID, rt, egressReq, constraint, target, modelSlug, idemClaim, admLease, budgetSess, threadBinding)
}

func (s *Server) executeSyncResponsesAttempt(
	w http.ResponseWriter,
	clientCtx context.Context,
	ctx context.Context,
	reqID string,
	rt port.ProviderRuntime,
	egressReq broker.EgressRequest,
	constraint broker.HostEgressConstraint,
	target *snapshot.ResolvedTarget,
	requestedModel string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
	threadBinding *responsesThreadBinding,
) failover.AttemptResult {
	upResp, err := s.executeBrokerSync(ctx, egressReq, constraint, target, requestedModel)
	if err != nil {
		if idemClaim != nil && isIndeterminateDispatchError(err) {
			idemClaim.MarkDispatched()
		}
		return s.classifyBrokerAttemptError(w, clientCtx, ctx, reqID, err, true)
	}
	if idemClaim != nil && (upResp.StatusCode >= 500 || (upResp.StatusCode >= 200 && upResp.StatusCode < 300)) {
		idemClaim.MarkDispatched()
	}

	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		return s.makeNormalizedUpstreamAttemptError(ctx, w, reqID, rt, upResp.StatusCode, upResp.SanitizedHeaders, upResp.Body)
	}

	sanitizedHdrs := flattenHTTPHeaders(upResp.SanitizedHeaders)
	normResp, err := s.transformResponseWithStage(ctx, rt, port.TransformResponseInput{
		RequestID:        reqID,
		HTTPStatus:       int32(upResp.StatusCode),
		SanitizedHeaders: sanitizedHdrs,
		RawResponseBody:  upResp.Body,
		Modality:         "RESPONSES",
	}, target)
	if err != nil {
		return s.classifyTransformResponseError(w, clientCtx, ctx, reqID, err, "Upstream provider returned an invalid or truncated responses payload.")
	}

	forcedID := ""
	if threadBinding != nil {
		forcedID = threadBinding.responseID
	}
	finalBody, err := finalizeResponsesJSON(reqID, requestedModel, normResp, s.nowMs(), forcedID)
	if err != nil {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusBadGateway,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_malformed_response", "upstream_error", "Normalized responses payload failed OpenAI schema validation.", false)
			},
		}
	}

	defer clear(finalBody)

	headerUsage, serr := budgetSess.settleSync(ctx, target, requestedModel, normResp.Usage, finalBody)
	if serr != nil {
		budgetSess.releaseIfUnsettled()
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  false,
			Outcome:    breaker.OutcomeCallerError,
			HTTPStatus: http.StatusServiceUnavailable,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "budget_ledger_unavailable", "api_error", "Budget ledger settlement failed; failing closed to prevent unbilled response delivery.", false)
			},
		}
	}
	if headerUsage != nil {
		s.reconcileAdmissionUsage(admLease, headerUsage)
		s.recordSettledUsageTelemetry(ctx, requestedModel, headerUsage)
	}
	if threadBinding != nil {
		if aerr := threadBinding.appendTurn(ctx, responsesOutputItemsFromFinalBody(finalBody), usageTotalTokens(normResp.Usage)); aerr != nil {
			return failover.AttemptResult{
				Succeeded:  false,
				Retryable:  false,
				Outcome:    breaker.OutcomeSystemFault,
				HTTPStatus: http.StatusServiceUnavailable,
				FlushFinal: func() {
					writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Encrypted thread persistence failed; failing closed.", true)
				},
			}
		}
	}
	writeSettledJSONResponse(w, ctx, reqID, headerUsage, rehydrateGuardrailBytes(ctx, finalBody), idemClaim)
	return failover.AttemptResult{
		Succeeded:  true,
		Outcome:    breaker.OutcomeSuccess,
		HTTPStatus: http.StatusOK,
	}
}

func (s *Server) executeStreamingResponsesAttempt(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	rt port.ProviderRuntime,
	egressReq broker.EgressRequest,
	constraint broker.HostEgressConstraint,
	target *snapshot.ResolvedTarget,
	requestedModel string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
	threadBinding *responsesThreadBinding,
) failover.AttemptResult {
	reqTel := telemetryFromContext(streamCtx)
	adpID, region, extTier := targetTelemetryLabels(target)
	eCtx, endEgressStage := reqTel.startStage(streamCtx, "Egress",
		attribute.String("adapter_id", adpID),
		attribute.String("logical_model", requestedModel),
		attribute.String("data_region", region),
		attribute.Bool("stream", true),
	)
	egressStart := time.Now()

	upCtx, cancelUp := context.WithCancel(eCtx)
	defer cancelUp()

	upStream, err := s.broker.ExecuteStreamWithHostConstraint(upCtx, egressReq, constraint)
	if err != nil {
		if idemClaim != nil && isIndeterminateDispatchError(err) {
			idemClaim.MarkDispatched()
		}
		dur := time.Since(egressStart)
		reqTel.addUpstreamDuration(dur)
		if s.telemetry != nil && s.telemetry.Metrics != nil {
			s.telemetry.Metrics.RecordUpstreamCall(adpID, requestedModel, region, http.StatusBadGateway, "total", dur)
		}
		endEgressStage("error", "", err)
		return s.classifyBrokerAttemptError(w, clientCtx, streamCtx, reqID, err, false)
	}
	defer func() { _ = upStream.Body.Close() }()

	if upStream.StatusCode < 200 || upStream.StatusCode >= 300 {
		if idemClaim != nil && upStream.StatusCode >= 500 {
			// QA-1/AC-006-03: post-dispatch upstream 5xx (incl. 504) before
			// stream start retains the claim as indeterminate, never released.
			idemClaim.MarkDispatched()
		}
		errBody, _ := io.ReadAll(io.LimitReader(upStream.Body, 1<<20))
		dur := time.Since(egressStart)
		reqTel.addUpstreamDuration(dur)
		if s.telemetry != nil && s.telemetry.Metrics != nil {
			s.telemetry.Metrics.RecordUpstreamCall(adpID, requestedModel, region, upStream.StatusCode, "total", dur)
		}
		endEgressStage("upstream_error", "", nil)
		return s.makeNormalizedUpstreamAttemptError(streamCtx, w, reqID, rt, upStream.StatusCode, upStream.SanitizedHeaders, errBody)
	}

	if idemClaim != nil {
		// Stream established (M-2): any later pre-frame drop retains the claim
		// as indeterminate instead of releasing it for re-dispatch.
		idemClaim.MarkDispatched()
	}

	var idleChunkTimeout time.Duration
	if target != nil && target.Deployment != nil && target.Deployment.IdleChunkTimeoutMs > 0 {
		idleChunkTimeout = time.Duration(target.Deployment.IdleChunkTimeoutMs) * time.Millisecond
	}

	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)

	var onChunkRelayed func(time.Duration)
	if s.telemetry != nil && s.telemetry.Metrics != nil {
		s.telemetry.Metrics.AddActiveStream("unified_http", 1)
		defer s.telemetry.Metrics.AddActiveStream("unified_http", -1)
		tel := s.telemetry
		onChunkRelayed = func(relayDuration time.Duration) {
			tel.Metrics.RecordSSEChunkRelay(extTier, relayDuration)
		}
	}

	var completedCapture *responsesCompletedCapture
	pumpCfgFrame := func(frame []byte) {}
	if threadBinding != nil {
		completedCapture = &responsesCompletedCapture{}
		pumpCfgFrame = completedCapture.observe
	}
	guardState := s.newStreamGuardState(streamCtx)
	var firstTokenLatency time.Duration
	pumpRes, pumpErr := sse.Pump(eCtx, sse.PumpConfig{
		RequestID:           reqID,
		Upstream:            upStream.Body,
		CancelUpstream:      cancelUp,
		Runtime:             rt,
		Writer:              w,
		MaxLineBytes:        sse.DefaultMaxLineBytes,
		HeartbeatInterval:   s.heartbeatInterval,
		IdleChunkTimeout:    idleChunkTimeout,
		RequireDoneSentinel: true,
		TransformFrame:      guardState.transform,
		FlushFrame:          guardState.flush,
		ClientCtx:           clientCtx,
		OnFrameEmitted:      pumpCfgFrame,
		OnChunkRelayed:      onChunkRelayed,
		OnStreamStarted: func() {
			if idemClaim != nil {
				idemClaim.MarkDispatched()
			}
			ttft := time.Since(egressStart)
			firstTokenLatency = ttft
			s.recordRoutingTTFT(target, ttft)
			reqTel.setTTFTMs(ttft.Milliseconds())
			if s.telemetry != nil && s.telemetry.Metrics != nil {
				s.telemetry.Metrics.RecordUpstreamCall(adpID, requestedModel, region, upStream.StatusCode, "ttft", ttft)
			}
			budgetSess.markStreaming(streamCtx)
		},
	})
	totalDur := time.Since(egressStart)
	reqTel.addUpstreamDuration(totalDur)
	if s.telemetry != nil && s.telemetry.Metrics != nil {
		s.telemetry.Metrics.RecordUpstreamCall(adpID, requestedModel, region, upStream.StatusCode, "total", totalDur)
	}
	stageStatus := "ok"
	if pumpErr != nil {
		stageStatus = "error"
	}
	endEgressStage(stageStatus, "", pumpErr)

	observedUsage := pumpRes.Usage
	if pumpRes.StreamStarted {
		settledUsage, serr := budgetSess.settleStream(streamCtx, target, requestedModel, pumpRes, pumpErr)
		if serr == nil && settledUsage != nil {
			observedUsage = settledUsage
		}
		acc := formatUsageAccuracyHeader(port.UsageAccuracyUnmeteredFlagged)
		if observedUsage != nil && observedUsage.Accuracy != "" {
			acc = formatUsageAccuracyHeader(observedUsage.Accuracy)
		}
		w.Header().Set("X-Tanpopo-Usage-Accuracy", acc)
	}
	if pumpRes.StreamStarted && observedUsage != nil {
		s.recordRoutingTPOT(target, totalDur, firstTokenLatency, observedUsage.OutputTokens, clientCtx.Err() != nil)
	}
	if observedUsage != nil {
		s.reconcileAdmissionUsage(admLease, observedUsage)
		s.recordSettledUsageTelemetry(streamCtx, requestedModel, observedUsage)
	}
	if pumpErr != nil {
		if pumpRes.StreamStarted {
			// TP-IMP-0070/FEAT-036: zero-drop drain fence — emit the
			// abort frame exactly once, never a [DONE] after it.
			if s.closed.Load() {
				writeServerDrainingAbortFrame(w, reqID)
				return failover.AttemptResult{
					Succeeded:     false,
					StreamStarted: true,
					Retryable:     false,
					Outcome:       breaker.OutcomeClientCanceled,
					HTTPStatus:    upStream.StatusCode,
				}
			}
			if ec, ok := w.(interface{ SetCanonicalErrorCode(string) }); ok {
				ec.SetCanonicalErrorCode("mid_stream_abort")
			}
			return failover.AttemptResult{
				Succeeded:     false,
				StreamStarted: true,
				Retryable:     false,
				Outcome:       classifyMidStreamPumpOutcome(clientCtx, streamCtx, pumpRes, pumpErr),
				HTTPStatus:    upStream.StatusCode,
			}
		}
		return s.classifyPreStreamPumpAttemptError(w, clientCtx, streamCtx, reqID, pumpErr)
	}
	if threadBinding != nil && completedCapture != nil {
		// Frames already reached the client; persistence failure
		// cannot rewind the stream, but the attempt is reported
		// failed (StreamStarted blocks failover retry) and the
		// next chained turn will 404 rather than hydrate partials.
		if aerr := threadBinding.appendTurn(streamCtx, completedCapture.outputItems, completedCapture.totalTokens(observedUsage)); aerr != nil {
			return failover.AttemptResult{
				Succeeded:     false,
				StreamStarted: true,
				Retryable:     false,
				Outcome:       breaker.OutcomeSystemFault,
				HTTPStatus:    upStream.StatusCode,
			}
		}
	}
	if idemClaim != nil {
		idemClaim.CompleteStream(context.Background())
	}
	return failover.AttemptResult{
		Succeeded:     true,
		StreamStarted: true,
		Outcome:       breaker.OutcomeSuccess,
		HTTPStatus:    upStream.StatusCode,
	}
}

func parseResponsesInput(raw any) ([]any, bool) {
	if raw == nil {
		return nil, false
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, false
		}
		return nil, true
	case []any:
		if len(v) == 0 {
			return nil, false
		}
		for _, elem := range v {
			obj, ok := elem.(map[string]any)
			if !ok || obj == nil {
				return nil, false
			}
		}
		return v, true
	default:
		return nil, false
	}
}

func finalizeResponsesJSON(reqID, requestedModel string, norm port.NormalizedInferenceResponse, nowMs int64, forcedID string) ([]byte, error) {
	if !json.Valid(norm.NormalizedResponseJSON) {
		return nil, fmt.Errorf("invalid JSON response")
	}
	dec := json.NewDecoder(bytes.NewReader(norm.NormalizedResponseJSON))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	if strings.TrimSpace(forcedID) != "" {
		obj["id"] = forcedID
	} else if id, ok := obj["id"].(string); !ok || strings.TrimSpace(id) == "" {
		obj["id"] = strings.Replace(reqID, "req_", "resp_", 1)
	}
	obj["object"] = "response"
	if _, ok := obj["created_at"]; !ok {
		obj["created_at"] = nowMs / 1000
	}
	if m, ok := obj["model"].(string); !ok || strings.TrimSpace(m) == "" {
		if strings.TrimSpace(norm.UpstreamModelID) != "" {
			obj["model"] = norm.UpstreamModelID
		} else {
			obj["model"] = requestedModel
		}
	}
	if s, ok := obj["status"].(string); !ok || strings.TrimSpace(s) == "" {
		obj["status"] = "completed"
	}
	outputRaw, hasOutput := obj["output"].([]any)
	if !hasOutput || len(outputRaw) == 0 {
		return nil, fmt.Errorf("missing output array")
	}
	if norm.Usage != nil {
		isZeroUnmetered := norm.Usage.Accuracy == port.UsageAccuracyUnmeteredFlagged &&
			norm.Usage.InputTokens == 0 &&
			norm.Usage.OutputTokens == 0 &&
			norm.Usage.CacheReadTokens == 0 &&
			norm.Usage.CacheWriteTokens == 0 &&
			norm.Usage.ReasoningTokens == 0
		if !isZeroUnmetered {
			usageMap := map[string]any{
				"input_tokens":      norm.Usage.InputTokens,
				"output_tokens":     norm.Usage.OutputTokens,
				"prompt_tokens":     norm.Usage.InputTokens,
				"completion_tokens": norm.Usage.OutputTokens,
				"total_tokens":      norm.Usage.InputTokens + norm.Usage.OutputTokens,
			}
			if norm.Usage.CacheReadTokens > 0 {
				usageMap["cache_read_tokens"] = norm.Usage.CacheReadTokens
			}
			if norm.Usage.CacheWriteTokens > 0 {
				usageMap["cache_write_tokens"] = norm.Usage.CacheWriteTokens
			}
			if norm.Usage.ReasoningTokens > 0 {
				usageMap["reasoning_tokens"] = norm.Usage.ReasoningTokens
			}
			obj["usage"] = usageMap
		} else {
			delete(obj, "usage")
		}
	}
	return json.Marshal(obj)
}

// --- TP-IMP-0067: stateless guard, encrypted-thread hydration, upward adaptation ---

// responsesThreadBinding carries one thread-bound /v1/responses turn:
// the sealed thread handle, this turn's client input items, and the
// minted tpr_* response id surfaced to the client.
type responsesThreadBinding struct {
	store               *conversation.Store
	orgID               string
	projectID           string
	ownerVKeyID         string
	threadID            string
	responseID          string
	inputItems          []any
	effectiveInputItems []any
	storedFamilies      map[string]bool
}

func (b *responsesThreadBinding) appendTurn(ctx context.Context, outputItems []any, tokenCount int64) error {
	payload, err := json.Marshal(map[string]any{
		"input_items":  b.inputItems,
		"output_items": outputItems,
	})
	if err != nil {
		return fmt.Errorf("marshal thread turn payload: %w", err)
	}
	defer clear(payload)
	_, _, err = b.store.AppendItem(ctx, b.orgID, b.projectID, b.threadID, b.ownerVKeyID,
		payload, b.responseID, vendorSigFamilyFromOutputs(outputItems), tokenCount)
	return err
}

// vendorFamilyOf normalizes a stored vendor_sig_family to its vendor
// family ("" for none/empty).
func vendorFamilyOf(sigFamily string) string {
	switch strings.ToUpper(strings.TrimSpace(sigFamily)) {
	case "", "NONE":
		return ""
	case "OPENAI_ENCRYPTED_REASONING", "OPENAI":
		return "OPENAI"
	case "ANTHROPIC":
		return "ANTHROPIC"
	case "GOOGLE", "GEMINI", "VERTEX":
		return "GOOGLE"
	default:
		return strings.ToUpper(strings.TrimSpace(sigFamily))
	}
}

// targetVendorFamily derives the vendor family for a resolved target
// from its adapter slug (OpenAI and Azure OpenAI share the OpenAI
// encrypted-reasoning family).
func targetVendorFamily(target *snapshot.ResolvedTarget) string {
	if target == nil {
		return ""
	}
	slug := ""
	if target.Connection != nil {
		slug = strings.TrimSpace(target.Connection.AdapterSlug)
	}
	if slug == "" && target.Adapter != nil {
		slug = strings.TrimSpace(target.Adapter.AdapterSlug)
	}
	low := strings.ToLower(slug)
	switch {
	case strings.Contains(low, "openai") || strings.Contains(low, "azure"):
		return "OPENAI"
	case strings.Contains(low, "anthropic"):
		return "ANTHROPIC"
	case strings.Contains(low, "google"), strings.Contains(low, "gemini"), strings.Contains(low, "vertex"):
		return "GOOGLE"
	case strings.Contains(low, "bedrock"):
		return "BEDROCK"
	case slug != "":
		return strings.ToUpper(slug)
	default:
		return ""
	}
}

// crossVendorSignatureMismatch reports whether the binding's sealed
// history contains opaque reasoning from a vendor family incompatible
// with this hop's target (unknown target family fails closed).
func crossVendorSignatureMismatch(binding *responsesThreadBinding, target *snapshot.ResolvedTarget) bool {
	if binding == nil || len(binding.storedFamilies) == 0 {
		return false
	}
	return !binding.storedFamilies[targetVendorFamily(target)]
}

func vendorSigFamilyFromOutputs(outputs []any) string {
	for _, raw := range outputs {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t == "reasoning" {
			if enc, ok := m["encrypted_content"].(string); ok && enc != "" {
				return "OPENAI_ENCRYPTED_REASONING"
			}
			if _, ok := m["summary"]; ok {
				return "OPENAI_ENCRYPTED_REASONING"
			}
		}
	}
	return "NONE"
}

func usageTotalTokens(u *port.NormalizedUsage) int64 {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.OutputTokens + u.ReasoningTokens
}

func responsesOutputItemsFromFinalBody(finalBody []byte) []any {
	var obj map[string]any
	if err := json.Unmarshal(finalBody, &obj); err != nil {
		return nil
	}
	out, _ := obj["output"].([]any)
	return out
}

// deniedRemoteMCPServerURL returns the first tools[] entry with
// type=="mcp" and a server_url not allowlisted on the Virtual Key
// (exact URL match against AllowedMCPTools), or "" when clean.
func deniedRemoteMCPServerURL(tools []any, key *snapshot.VirtualKeyView) string {
	for _, raw := range tools {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["type"].(string)
		if typ != "mcp" {
			continue
		}
		serverURL, _ := m["server_url"].(string)
		if strings.TrimSpace(serverURL) == "" {
			continue
		}
		allowed := false
		if key != nil {
			for _, allow := range key.AllowedMCPTools {
				if strings.TrimSpace(allow) == serverURL {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			return serverURL
		}
	}
	return ""
}

func (s *Server) recordResponsesSecurityDenial(ctx context.Context, key *snapshot.VirtualKeyView, reqID, code, serverURL string) {
	if s.audit == nil || key == nil {
		return
	}
	// Redacted security event: hash the URL, never log egress payloads.
	sum := sha256.Sum256([]byte(serverURL))
	orgID := key.OrgID
	_ = s.audit.Append(ctx, storageport.AuditEvent{
		ID: idgen.MustNew(idgen.PrefixAudit), CreatedAtMs: s.nowMs(), OrgID: &orgID,
		ActorKind: "virtual_key", ActorID: key.ID, EntryPoint: "unified_http",
		EventType: code, TargetType: "remote_mcp_tool", TargetID: "",
		RequestID:    &reqID,
		MetadataJSON: fmt.Sprintf(`{"server_url_sha256":%q}`, hex.EncodeToString(sum[:])),
	})
}

// resolveResponsesThreadBinding enforces DEC-CAND-06=A for a request
// carrying stateful references. On ok=false the canonical error has
// already been written (400 stateful_*, 404 non-disclosing, or 503).
func (s *Server) resolveResponsesThreadBinding(
	ctx context.Context,
	w http.ResponseWriter,
	reqID string,
	key *snapshot.VirtualKeyView,
	req *responsesIngressRequest,
	inputItems []any,
	rawBody []byte,
) (*responsesThreadBinding, []byte, bool) {
	backgroundOnly := req.PreviousResponseID == "" && req.ConversationID == ""
	rejectStateless := func() (*responsesThreadBinding, []byte, bool) {
		if backgroundOnly {
			// background:true without a thread handle: mode gate.
			writeCanonicalError(w, reqID, http.StatusBadRequest, "stateful_mode_disabled", "invalid_request_error", "Stateful mode is disabled for this project (STATELESS_DEFAULT); background responses require opt-in encrypted threads.", false)
		} else {
			writeCanonicalError(w, reqID, http.StatusBadRequest, "stateful_thread_disabled", "invalid_request_error", "Stateful thread references are disabled for this project (STATELESS_DEFAULT). Enable gateway encrypted threads or resend without previous_response_id/conversation.", false)
		}
		return nil, nil, false
	}
	if s.conversationStore == nil {
		return rejectStateless()
	}
	posture, _, err := s.conversationStore.ProjectPosture(ctx, key.OrgID, key.ProjectID)
	if err != nil {
		if errors.Is(err, conversation.ErrNotFound) {
			return rejectStateless()
		}
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation posture unavailable; failing closed.", true)
		return nil, nil, false
	}
	if posture != conversation.PostureGatewayEncryptedThreads {
		return rejectStateless()
	}
	if req.Background {
		// Background execution is unsupported in this slice
		// (FEAT-125 scope): reject background-only and combined
		// thread+background requests alike instead of silently
		// downgrading to synchronous completion (R3).
		writeCanonicalError(w, reqID, http.StatusBadRequest, "stateful_mode_disabled", "invalid_request_error", "Background responses are not enabled; resend without background:true.", false)
		return nil, nil, false
	}
	var th *conversation.Thread
	if req.ConversationID != "" {
		th, err = s.conversationStore.GetThread(ctx, key.OrgID, key.ProjectID, req.ConversationID, key.ID)
	} else {
		th, err = s.conversationStore.GetThreadByResponseID(ctx, key.OrgID, key.ProjectID, req.PreviousResponseID, key.ID)
	}
	if err != nil {
		if errors.Is(err, conversation.ErrNotFound) {
			writeCanonicalError(w, reqID, http.StatusNotFound, "resource_not_found", "not_found_error", "Conversation thread not found.", false)
			return nil, nil, false
		}
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation thread lookup failed; failing closed.", true)
		return nil, nil, false
	}
	items, err := s.conversationStore.HydrateItems(ctx, key.OrgID, key.ProjectID, th.ID, key.ID)
	if err != nil {
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation hydration failed; failing closed.", true)
		return nil, nil, false
	}
	defer func() {
		for _, it := range items {
			clear(it.Payload)
		}
	}()
	priorItems := make([]any, 0, len(items)*2)
	storedFamilies := map[string]bool{}
	for _, it := range items {
		var payload struct {
			InputItems  []any `json:"input_items"`
			OutputItems []any `json:"output_items"`
		}
		if err := json.Unmarshal(it.Payload, &payload); err != nil {
			// R2: never silently shrink history — a corrupted or
			// tampered sealed turn fails the turn closed.
			writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation hydration failed; failing closed.", true)
			return nil, nil, false
		}
		priorItems = append(priorItems, payload.InputItems...)
		priorItems = append(priorItems, payload.OutputItems...)
		if fam := vendorFamilyOf(it.VendorSigFamily); fam != "" {
			storedFamilies[fam] = true
		}
	}
	currentItems := normalizeResponsesCurrentInputItems(req, inputItems)
	effective := append(append([]any{}, priorItems...), currentItems...)
	rewritten, err := rewriteResponsesBodyForThread(rawBody, effective)
	if err != nil {
		writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
		return nil, nil, false
	}
	responseID, err := conversation.NewResponseID()
	if err != nil {
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Response handle minting failed; failing closed.", true)
		return nil, nil, false
	}
	return &responsesThreadBinding{
		store: s.conversationStore, orgID: key.OrgID, projectID: key.ProjectID,
		ownerVKeyID: key.ID, threadID: th.ID, responseID: responseID,
		inputItems: currentItems, effectiveInputItems: effective,
		storedFamilies: storedFamilies,
	}, rewritten, true
}

func normalizeResponsesCurrentInputItems(req *responsesIngressRequest, inputItems []any) []any {
	if len(inputItems) > 0 {
		return inputItems
	}
	if text, ok := req.Input.(string); ok && strings.TrimSpace(text) != "" {
		return []any{map[string]any{"role": "user", "content": text}}
	}
	return nil
}

func decodeResponsesJSONObject(raw []byte) (map[string]any, error) {
	obj, err := blob.DecodeStrictJSONObject(raw)
	if err != nil {
		return nil, err
	}
	return obj, nil
}

func forceResponsesStoreFalse(raw []byte) ([]byte, error) {
	obj, err := decodeResponsesJSONObject(raw)
	if err != nil {
		return nil, err
	}
	obj["store"] = false
	return json.Marshal(obj)
}

func rewriteResponsesBodyForThread(raw []byte, effectiveInput []any) ([]byte, error) {
	obj, err := decodeResponsesJSONObject(raw)
	if err != nil {
		return nil, err
	}
	delete(obj, "previous_response_id")
	delete(obj, "conversation")
	delete(obj, "conversation_id")
	delete(obj, "background")
	obj["store"] = false
	obj["input"] = effectiveInput
	return json.Marshal(obj)
}

// responsesCompletedCapture observes pumped SSE frames and retains the
// response.completed output items + usage for thread persistence.
type responsesCompletedCapture struct {
	outputItems  []any
	inputTokens  int64
	outputTokens int64
	sawCompleted bool
}

func (c *responsesCompletedCapture) observe(frame []byte) {
	data := sseFrameData(frame)
	if len(data) == 0 || string(data) == "[DONE]" {
		return
	}
	var ev map[string]any
	if err := json.Unmarshal(data, &ev); err != nil {
		return
	}
	if t, _ := ev["type"].(string); t != "response.completed" {
		return
	}
	resp, _ := ev["response"].(map[string]any)
	if resp == nil {
		return
	}
	if out, ok := resp["output"].([]any); ok {
		c.outputItems = out
	}
	if usage, ok := resp["usage"].(map[string]any); ok {
		c.inputTokens = jsonNumberInt64(usage["input_tokens"])
		c.outputTokens = jsonNumberInt64(usage["output_tokens"])
	}
	c.sawCompleted = true
}

func (c *responsesCompletedCapture) totalTokens(fallback *port.NormalizedUsage) int64 {
	if c != nil && c.sawCompleted && (c.inputTokens+c.outputTokens) > 0 {
		return c.inputTokens + c.outputTokens
	}
	return usageTotalTokens(fallback)
}

func sseFrameData(frame []byte) []byte {
	for _, line := range strings.Split(string(frame), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "data:") {
			return []byte(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	return nil
}

func jsonNumberFloat64(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case json.Number:
		f, _ := n.Float64()
		return f
	case int64:
		return float64(n)
	case int:
		return float64(n)
	}
	return 0
}

func jsonNumberInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

// responsesThreadIDRuntime rewrites the surfaced response id to the
// minted tpr_* handle on sync and streaming transforms.
type responsesThreadIDRuntime struct {
	port.ProviderRuntime
	responseID string
}

func (r *responsesThreadIDRuntime) TransformResponse(ctx context.Context, in port.TransformResponseInput) (port.NormalizedInferenceResponse, error) {
	out, err := r.ProviderRuntime.TransformResponse(ctx, in)
	if err != nil {
		return out, err
	}
	if rewritten, rerr := rewriteResponsesIDInJSON(out.NormalizedResponseJSON, r.responseID); rerr == nil {
		out.NormalizedResponseJSON = rewritten
	}
	return out, nil
}

func (r *responsesThreadIDRuntime) TransformStreamChunk(ctx context.Context, in port.StreamChunkInput) (port.StreamChunkOutput, error) {
	out, err := r.ProviderRuntime.TransformStreamChunk(ctx, in)
	if err != nil {
		return out, err
	}
	for i, frame := range out.NormalizedSSEFrames {
		if rewritten, rerr := rewriteResponsesIDInSSEFrame(frame, r.responseID); rerr == nil {
			out.NormalizedSSEFrames[i] = rewritten
		}
	}
	return out, nil
}

func rewriteResponsesIDInJSON(body []byte, responseID string) ([]byte, error) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, err
	}
	obj["id"] = responseID
	return json.Marshal(obj)
}

func rewriteResponsesIDInSSEFrame(frame []byte, responseID string) ([]byte, error) {
	data := sseFrameData(frame)
	if len(data) == 0 || string(data) == "[DONE]" {
		return frame, nil
	}
	var ev map[string]any
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, err
	}
	resp, ok := ev["response"].(map[string]any)
	if !ok {
		return frame, nil
	}
	resp["id"] = responseID
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	evName, _ := ev["type"].(string)
	var b bytes.Buffer
	if evName != "" {
		b.WriteString("event: ")
		b.WriteString(evName)
		b.WriteString("\n")
	}
	b.WriteString("data: ")
	b.Write(payload)
	b.WriteString("\n\n")
	return b.Bytes(), nil
}

// --- Upward adaptation (AC-003-01, BR-003-01) ---

// deploymentRequiresResponses reports whether the resolved deployment
// metadata flags requires_responses_for_reasoning_tools (DEV-D):
// capability maps carry assurance tiers only (DECLARED/TESTED/
// VERIFIED), so flag presence at any tier — deployment override first,
// then logical-model base capabilities, mirroring
// DeploymentSupportsCapability resolution — enables adaptation.
func deploymentRequiresResponses(target *snapshot.ResolvedTarget) bool {
	if target == nil || target.Deployment == nil {
		return false
	}
	v, ok := target.Deployment.CapabilityOverrides["requires_responses_for_reasoning_tools"]
	if !ok && target.LogicalModel != nil {
		v, ok = target.LogicalModel.BaseCapabilities["requires_responses_for_reasoning_tools"]
	}
	if !ok {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "DECLARED", "TESTED", "VERIFIED":
		return true
	}
	return false
}

func chatRequestNeedsUpwardAdaptation(req *chatCompletionIngressRequest, target *snapshot.ResolvedTarget) bool {
	if req == nil || !deploymentRequiresResponses(target) {
		return false
	}
	if len(req.Tools) == 0 {
		return false
	}
	effort := strings.TrimSpace(req.ReasoningEffort)
	return effort != "" && !strings.EqualFold(effort, "none")
}

// buildUpwardResponsesBody translates a normalized chat-completions
// body into a /v1/responses body (store:false forced) for deployments
// flagged requires_responses_for_reasoning_tools.
func buildUpwardResponsesBody(chatBody []byte, upstreamModel string) ([]byte, error) {
	obj, err := decodeResponsesJSONObject(chatBody)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	out["model"] = upstreamModel
	messages, _ := obj["messages"].([]any)
	out["input"] = convertChatMessagesToResponsesInput(messages)
	if tools, ok := obj["tools"]; ok {
		out["tools"] = tools
	}
	if effort, ok := obj["reasoning_effort"].(string); ok && effort != "" {
		out["reasoning"] = map[string]any{"effort": effort}
	}
	out["store"] = false
	if stream, ok := obj["stream"]; ok {
		out["stream"] = stream
	}
	for _, src := range []string{"max_completion_tokens", "max_tokens"} {
		if v, ok := obj[src]; ok {
			out["max_output_tokens"] = v
			break
		}
	}
	for _, passthrough := range []string{"temperature", "top_p", "seed", "tool_choice", "parallel_tool_calls"} {
		if v, ok := obj[passthrough]; ok {
			out[passthrough] = v
		}
	}
	if stopRaw, present := obj["stop"]; present && stopRaw != nil {
		if arr, isArr := stopRaw.([]any); !isArr || len(arr) > 0 {
			return nil, fmt.Errorf("upward adaptation: 'stop' is not supported by the Responses API")
		}
	}
	for _, penalty := range []string{"presence_penalty", "frequency_penalty"} {
		if v, present := obj[penalty]; present && v != nil && jsonNumberFloat64(v) != 0 {
			return nil, fmt.Errorf("upward adaptation: %q is not supported by the Responses API", penalty)
		}
	}
	if rf, ok := obj["response_format"]; ok {
		out["text"] = map[string]any{"format": rf}
	}
	return json.Marshal(out)
}

func convertChatMessagesToResponsesInput(messages []any) []any {
	items := make([]any, 0, len(messages))
	for _, raw := range messages {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "tool":
			callID, _ := m["tool_call_id"].(string)
			items = append(items, map[string]any{
				"type":    "function_call_output",
				"call_id": callID,
				"output":  chatContentToString(m["content"]),
			})
			continue
		}
		if role == "assistant" {
			if tcs, ok := m["tool_calls"].([]any); ok {
				for _, rawTC := range tcs {
					tc, _ := rawTC.(map[string]any)
					fn, _ := tc["function"].(map[string]any)
					items = append(items, map[string]any{
						"type":      "function_call",
						"call_id":   tc["id"],
						"name":      fn["name"],
						"arguments": fn["arguments"],
					})
				}
			}
		}
		content := convertChatContentForRole(role, m["content"])
		if content != nil {
			items = append(items, map[string]any{"role": role, "content": content})
		}
	}
	return items
}

func chatContentToString(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, part := range c {
			if pm, ok := part.(map[string]any); ok {
				if text, ok := pm["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String()
	default:
		return ""
	}
}

func convertChatContentForRole(role string, content any) any {
	if content == nil {
		return nil
	}
	parts, ok := content.([]any)
	if !ok {
		return content
	}
	out := make([]any, 0, len(parts))
	for _, part := range parts {
		pm, ok := part.(map[string]any)
		if !ok {
			out = append(out, part)
			continue
		}
		p := make(map[string]any, len(pm))
		for k, v := range pm {
			p[k] = v
		}
		switch p["type"] {
		case "text":
			if role == "assistant" {
				p["type"] = "output_text"
			} else {
				p["type"] = "input_text"
			}
		}
		out = append(out, p)
	}
	return out
}

// translateResponsesJSONToChatBody converts a normalized Responses
// JSON payload into chat.completion shape for upward-adapted sync
// responses. Usage stays on NormalizedInferenceResponse.Usage.
func translateResponsesJSONToChatBody(body []byte) ([]byte, error) {
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	var textParts []string
	var toolCalls []any
	hasToolCall := false
	if outputs, ok := resp["output"].([]any); ok {
		for _, raw := range outputs {
			item, _ := raw.(map[string]any)
			switch item["type"] {
			case "message":
				if content, ok := item["content"].([]any); ok {
					for _, cp := range content {
						cm, _ := cp.(map[string]any)
						if t, _ := cm["text"].(string); t != "" {
							textParts = append(textParts, t)
						}
					}
				}
			case "function_call":
				hasToolCall = true
				toolCalls = append(toolCalls, map[string]any{
					"id":   item["call_id"],
					"type": "function",
					"function": map[string]any{
						"name":      item["name"],
						"arguments": item["arguments"],
					},
				})
			}
		}
	}
	message := map[string]any{"role": "assistant", "content": strings.Join(textParts, "")}
	if hasToolCall {
		message["tool_calls"] = toolCalls
	}
	finishReason := "stop"
	if hasToolCall {
		finishReason = "tool_calls"
	}
	out := map[string]any{
		"id":     resp["id"],
		"object": "chat.completion",
		"model":  resp["model"],
		"choices": []any{map[string]any{
			"index":         0,
			"message":       message,
			"finish_reason": finishReason,
		}},
	}
	if usage, ok := resp["usage"]; ok {
		out["usage"] = usage
	}
	return json.Marshal(out)
}

// upwardChatRuntime decorates a RESPONSES-modality adapter runtime so
// chat-completions callers observe standard chat.completion.chunk SSE
// frames (AC-003-01). Sync transforms translate Responses JSON to
// chat shape; stream chunks translate response.* events to chat
// deltas, terminating with finish_reason, an optional usage chunk,
// and the [DONE] sentinel the pump requires.
type upwardChatRuntime struct {
	port.ProviderRuntime
	requestID string
	// per-stream translation state (single goroutine pump-owned)
	roleEmitted bool
	finished    bool
	toolCallIdx map[string]int
	nextToolIdx int
	sawToolCall bool
	model       string
	responseID  string
	created     int64
}

func newUpwardChatRuntime(inner port.ProviderRuntime, requestID string) *upwardChatRuntime {
	return &upwardChatRuntime{ProviderRuntime: inner, requestID: requestID, toolCallIdx: map[string]int{}}
}

func (r *upwardChatRuntime) TransformResponse(ctx context.Context, in port.TransformResponseInput) (port.NormalizedInferenceResponse, error) {
	in.Modality = "RESPONSES"
	out, err := r.ProviderRuntime.TransformResponse(ctx, in)
	if err != nil {
		return out, err
	}
	translated, terr := translateResponsesJSONToChatBody(out.NormalizedResponseJSON)
	if terr != nil {
		return out, fmt.Errorf("upward adaptation: translate responses payload: %w", terr)
	}
	out.NormalizedResponseJSON = translated
	return out, nil
}

func (r *upwardChatRuntime) TransformStreamChunk(ctx context.Context, in port.StreamChunkInput) (port.StreamChunkOutput, error) {
	out, err := r.ProviderRuntime.TransformStreamChunk(ctx, in)
	if err != nil {
		return out, err
	}
	var frames [][]byte
	for _, frame := range out.NormalizedSSEFrames {
		translated := r.translateFrame(frame, out.IncrementalUsage)
		frames = append(frames, translated...)
	}
	out.NormalizedSSEFrames = frames
	return out, nil
}

func (r *upwardChatRuntime) chatChunk(delta map[string]any, finishReason any) []byte {
	choice := map[string]any{"index": 0, "delta": delta}
	if finishReason != nil {
		choice["finish_reason"] = finishReason
	} else {
		choice["finish_reason"] = nil
	}
	chunk := map[string]any{
		"id":      r.chunkID(),
		"object":  "chat.completion.chunk",
		"created": r.createdAt(),
		"model":   r.modelName(),
		"choices": []any{choice},
	}
	payload, err := json.Marshal(chunk)
	if err != nil {
		return nil
	}
	return append([]byte("data: "), append(payload, []byte("\n\n")...)...)
}

func (r *upwardChatRuntime) chunkID() string {
	if strings.TrimSpace(r.responseID) != "" {
		return "chatcmpl-" + strings.TrimPrefix(r.responseID, "resp_")
	}
	return strings.Replace(r.requestID, "req_", "chatcmpl-", 1)
}

func (r *upwardChatRuntime) createdAt() int64 {
	if r.created > 0 {
		return r.created
	}
	return time.Now().Unix()
}

func (r *upwardChatRuntime) modelName() string {
	if strings.TrimSpace(r.model) != "" {
		return r.model
	}
	return "unknown"
}

func (r *upwardChatRuntime) emitRole(frames *[][]byte) {
	if r.roleEmitted {
		return
	}
	r.roleEmitted = true
	if f := r.chatChunk(map[string]any{"role": "assistant", "content": ""}, nil); f != nil {
		*frames = append(*frames, f)
	}
}

func (r *upwardChatRuntime) translateFrame(frame []byte, incremental *port.NormalizedUsage) [][]byte {
	data := sseFrameData(frame)
	if len(data) == 0 {
		return nil
	}
	if string(data) == "[DONE]" {
		return nil
	}
	var ev map[string]any
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil
	}
	evType, _ := ev["type"].(string)
	if resp, ok := ev["response"].(map[string]any); ok {
		if id, _ := resp["id"].(string); id != "" {
			r.responseID = id
		}
		if m, _ := resp["model"].(string); m != "" {
			r.model = m
		}
		if ca := jsonNumberInt64(resp["created_at"]); ca > 0 {
			r.created = ca
		}
	}
	var frames [][]byte
	switch evType {
	case "response.created", "response.in_progress":
		r.emitRole(&frames)
	case "response.output_text.delta":
		r.emitRole(&frames)
		delta, _ := ev["delta"].(string)
		if f := r.chatChunk(map[string]any{"content": delta}, nil); f != nil {
			frames = append(frames, f)
		}
	case "response.output_item.added":
		r.emitRole(&frames)
		item, _ := ev["item"].(map[string]any)
		if item != nil && item["type"] == "function_call" {
			callID, _ := item["call_id"].(string)
			idx := r.toolIndex(callID)
			r.sawToolCall = true
			delta := map[string]any{"tool_calls": []any{map[string]any{
				"index": idx, "id": callID, "type": "function",
				"function": map[string]any{"name": item["name"], "arguments": ""},
			}}}
			if f := r.chatChunk(delta, nil); f != nil {
				frames = append(frames, f)
			}
		}
	case "response.function_call_arguments.delta":
		r.emitRole(&frames)
		callID, _ := ev["call_id"].(string)
		if callID == "" {
			if itemID, _ := ev["item_id"].(string); itemID != "" {
				callID = itemID
			}
		}
		idx := r.toolIndex(callID)
		deltaText, _ := ev["delta"].(string)
		delta := map[string]any{"tool_calls": []any{map[string]any{
			"index":    idx,
			"function": map[string]any{"arguments": deltaText},
		}}}
		if f := r.chatChunk(delta, nil); f != nil {
			frames = append(frames, f)
		}
	case "response.completed":
		r.emitRole(&frames)
		if !r.finished {
			r.finished = true
			finishReason := "stop"
			if r.sawToolCall {
				finishReason = "tool_calls"
			}
			if f := r.chatChunk(map[string]any{}, finishReason); f != nil {
				frames = append(frames, f)
			}
			if usageFrame := r.usageChunkFrame(ev, incremental); usageFrame != nil {
				frames = append(frames, usageFrame)
			}
			frames = append(frames, []byte("data: [DONE]\n\n"))
		}
	case "response.failed", "error":
		// Surface provider failure frames unchanged; pump/error
		// classification owns terminal handling.
		frames = append(frames, frame)
	default:
		// Unknown response.* lifecycle events carry no chat delta.
		return nil
	}
	return frames
}

func (r *upwardChatRuntime) toolIndex(callID string) int {
	if idx, ok := r.toolCallIdx[callID]; ok {
		return idx
	}
	idx := r.nextToolIdx
	r.nextToolIdx++
	r.toolCallIdx[callID] = idx
	return idx
}

func (r *upwardChatRuntime) usageChunkFrame(ev map[string]any, incremental *port.NormalizedUsage) []byte {
	var usage map[string]any
	if resp, ok := ev["response"].(map[string]any); ok {
		if u, ok := resp["usage"].(map[string]any); ok {
			usage = map[string]any{
				"prompt_tokens":     jsonNumberInt64(u["input_tokens"]),
				"completion_tokens": jsonNumberInt64(u["output_tokens"]),
				"total_tokens":      jsonNumberInt64(u["input_tokens"]) + jsonNumberInt64(u["output_tokens"]),
			}
		}
	}
	if usage == nil && incremental != nil {
		usage = map[string]any{
			"prompt_tokens":     incremental.InputTokens,
			"completion_tokens": incremental.OutputTokens,
			"total_tokens":      incremental.InputTokens + incremental.OutputTokens,
		}
	}
	if usage == nil {
		return nil
	}
	chunk := map[string]any{
		"id":      r.chunkID(),
		"object":  "chat.completion.chunk",
		"created": r.createdAt(),
		"model":   r.modelName(),
		"choices": []any{},
		"usage":   usage,
	}
	payload, err := json.Marshal(chunk)
	if err != nil {
		return nil
	}
	return append([]byte("data: "), append(payload, []byte("\n\n")...)...)
}

// --- /v1/conversations data-plane handlers (TP-IMP-0067, FEAT-130) ---

func conversationThreadResource(th *conversation.Thread) map[string]any {
	return map[string]any{
		"id":                th.ID,
		"object":            "conversation",
		"encrypted_at_rest": true,
		"expires_at":        th.ExpiresAtMs / 1000,
		"created_at":        th.CreatedAtMs / 1000,
	}
}

func writeConversationJSON(w http.ResponseWriter, reqID string, status int, payload map[string]any) {
	body, err := json.Marshal(payload)
	if err != nil {
		writeCanonicalError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Failed to encode conversation response.", false)
		return
	}
	defer clear(body)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// conversationPostureGate resolves posture for conversation CRUD.
// Returns ("", 0, false) after writing the canonical error.
func (s *Server) conversationPostureGate(w http.ResponseWriter, r *http.Request, reqID string, key *snapshot.VirtualKeyView) (conversation.Posture, int64, bool) {
	if s.conversationStore == nil {
		writeCanonicalError(w, reqID, http.StatusBadRequest, "stateful_thread_disabled", "invalid_request_error", "Stateful threads are disabled for this project (STATELESS_DEFAULT).", false)
		return "", 0, false
	}
	posture, ttlMs, err := s.conversationStore.ProjectPosture(r.Context(), key.OrgID, key.ProjectID)
	if err != nil {
		if errors.Is(err, conversation.ErrNotFound) {
			writeCanonicalError(w, reqID, http.StatusBadRequest, "stateful_thread_disabled", "invalid_request_error", "Stateful threads are disabled for this project (STATELESS_DEFAULT).", false)
			return "", 0, false
		}
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation posture unavailable; failing closed.", true)
		return "", 0, false
	}
	if posture != conversation.PostureGatewayEncryptedThreads {
		writeCanonicalError(w, reqID, http.StatusBadRequest, "stateful_thread_disabled", "invalid_request_error", "Stateful threads are disabled for this project (STATELESS_DEFAULT). Enable gateway encrypted threads to create conversations.", false)
		return "", 0, false
	}
	return posture, ttlMs, true
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/conversations")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST is required on /v1/conversations.", false)
		return
	}
	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/conversations")
	if !ok {
		return
	}
	defer cancelStream()
	defer s.snapshots.Streams().Unregister(match.Key.ID, handleID)
	r = r.WithContext(streamCtx)

	_, defaultTTLMs, ok := s.conversationPostureGate(w, r, meta.RequestID, match.Key)
	if !ok {
		return
	}
	rawBody, ok := s.readBoundedBody(w, r, meta.RequestID)
	if !ok {
		return
	}
	defer clear(rawBody)
	var ttlMs int64 = defaultTTLMs
	var subjectPseudonym *string
	if len(rawBody) > 0 {
		obj, err := decodeResponsesJSONObject(rawBody)
		if err != nil {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
			return
		}
		if v, present := obj["ttl_seconds"]; present && v != nil {
			secs := jsonNumberInt64(v)
			if secs < 60 || secs > 2592000 {
				writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "'ttl_seconds' must be between 60 and 2592000.", false)
				return
			}
			ttlMs = secs * 1000
		}
		if md, ok := obj["metadata"].(map[string]any); ok {
			if ps, ok := md["subject_pseudonym"].(string); ok && ps != "" {
				if len(ps) > 40 {
					writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "'metadata.subject_pseudonym' exceeds 40 characters.", false)
					return
				}
				v := ps
				subjectPseudonym = &v
			}
		}
	}
	th, err := s.conversationStore.CreateThread(r.Context(), match.Key.OrgID, match.Key.ProjectID, match.Key.ID, subjectPseudonym, ttlMs)
	if err != nil {
		writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation creation failed; failing closed.", true)
		return
	}
	writeConversationJSON(w, meta.RequestID, http.StatusOK, conversationThreadResource(th))
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/conversations/{conversationId}")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET or DELETE is required on /v1/conversations/{conversationId}.", false)
		return
	}
	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/conversations/{conversationId}")
	if !ok {
		return
	}
	defer cancelStream()
	defer s.snapshots.Streams().Unregister(match.Key.ID, handleID)
	r = r.WithContext(streamCtx)
	threadID := r.PathValue("conversationId")
	if _, _, ok := s.conversationPostureGate(w, r, meta.RequestID, match.Key); !ok {
		return
	}
	th, err := s.conversationStore.GetThread(r.Context(), match.Key.OrgID, match.Key.ProjectID, threadID, match.Key.ID)
	if err != nil {
		if errors.Is(err, conversation.ErrNotFound) {
			writeCanonicalError(w, meta.RequestID, http.StatusNotFound, "resource_not_found", "not_found_error", "Conversation thread not found.", false)
			return
		}
		writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation lookup failed; failing closed.", true)
		return
	}
	if r.Method == http.MethodDelete {
		if err := s.conversationStore.DeleteThreadForOwner(r.Context(), match.Key.OrgID, match.Key.ProjectID, threadID, match.Key.ID); err != nil {
			writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation shred failed; failing closed.", true)
			return
		}
		writeConversationJSON(w, meta.RequestID, http.StatusOK, map[string]any{
			"id": th.ID, "object": "conversation", "deleted": true,
		})
		return
	}
	writeConversationJSON(w, meta.RequestID, http.StatusOK, conversationThreadResource(th))
}

func conversationItemResources(items []conversation.Item) ([]any, error) {
	out := make([]any, 0, len(items))
	for _, it := range items {
		var payload struct {
			InputItems  []any `json:"input_items"`
			OutputItems []any `json:"output_items"`
		}
		if err := json.Unmarshal(it.Payload, &payload); err != nil {
			return nil, err
		}
		parts := append(append([]any{}, payload.InputItems...), payload.OutputItems...)
		role := "user"
		if len(payload.OutputItems) > 0 {
			role = "assistant"
		} else if len(payload.InputItems) > 0 {
			if m, ok := payload.InputItems[0].(map[string]any); ok {
				if rr, ok := m["role"].(string); ok && rr != "" {
					role = rr
				}
			}
		}
		if parts == nil {
			parts = []any{}
		}
		out = append(out, map[string]any{
			"id":            fmt.Sprintf("%s-%d", it.ResponseID, it.TurnSeq),
			"turn_seq":      it.TurnSeq,
			"role":          role,
			"content_parts": parts,
		})
	}
	return out, nil
}

func (s *Server) handleConversationItems(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/conversations/{conversationId}/items")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "GET or POST is required on /v1/conversations/{conversationId}/items.", false)
		return
	}
	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/conversations/{conversationId}/items")
	if !ok {
		return
	}
	defer cancelStream()
	defer s.snapshots.Streams().Unregister(match.Key.ID, handleID)
	r = r.WithContext(streamCtx)
	threadID := r.PathValue("conversationId")
	if _, _, ok := s.conversationPostureGate(w, r, meta.RequestID, match.Key); !ok {
		return
	}
	if _, err := s.conversationStore.GetThread(r.Context(), match.Key.OrgID, match.Key.ProjectID, threadID, match.Key.ID); err != nil {
		if errors.Is(err, conversation.ErrNotFound) {
			writeCanonicalError(w, meta.RequestID, http.StatusNotFound, "resource_not_found", "not_found_error", "Conversation thread not found.", false)
			return
		}
		writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation lookup failed; failing closed.", true)
		return
	}
	if r.Method == http.MethodPost {
		rawBody, ok := s.readBoundedBody(w, r, meta.RequestID)
		if !ok {
			return
		}
		defer clear(rawBody)
		obj, err := decodeResponsesJSONObject(rawBody)
		if err != nil {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
			return
		}
		rawItems, ok := obj["items"].([]any)
		if !ok || len(rawItems) == 0 || len(rawItems) > 100 {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "'items' must be a non-empty array of at most 100 entries.", false)
			return
		}
		// TP-IMP-0077 (QA F3): conversation items are stored prompt
		// content replayed into later egress; scan before append.
		if !s.enforceGuardrailAllStrings(w, r, meta.RequestID, match.Key, rawBody) {
			return
		}
		for _, rawItem := range rawItems {
			if _, isObj := rawItem.(map[string]any); !isObj {
				writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Each item must be a JSON object.", false)
				return
			}
			payload, merr := json.Marshal(map[string]any{"input_items": []any{rawItem}, "output_items": []any{}})
			if merr != nil {
				writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed conversation item.", false)
				return
			}
			if _, _, aerr := s.conversationStore.AppendItem(r.Context(), match.Key.OrgID, match.Key.ProjectID, threadID, match.Key.ID, payload, "", "NONE", 0); aerr != nil {
				clear(payload)
				writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation item append failed; failing closed.", true)
				return
			}
			clear(payload)
		}
	}
	items, err := s.conversationStore.HydrateItems(r.Context(), match.Key.OrgID, match.Key.ProjectID, threadID, match.Key.ID)
	if err != nil {
		writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation hydration failed; failing closed.", true)
		return
	}
	defer func() {
		for _, it := range items {
			clear(it.Payload)
		}
	}()
	resources, rerr := conversationItemResources(items)
	if rerr != nil {
		writeCanonicalError(w, meta.RequestID, http.StatusServiceUnavailable, "upstream_error", "api_error", "Conversation hydration failed; failing closed.", true)
		return
	}
	writeConversationJSON(w, meta.RequestID, http.StatusOK, map[string]any{
		"object":   "list",
		"data":     resources,
		"has_more": false,
	})
}
