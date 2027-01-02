// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/extension/wasm"
	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/ingress/blob"
	"github.com/nguywnben/tanpopo/internal/ingress/cache"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/sse"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/killswitch"
	"go.opentelemetry.io/otel/attribute"
)

// MaxInlineBlobBytes enforces CR-05's 64 KiB boundary above which inline multimodal
// payloads are offloaded to Host buffers and passed across extension runtimes via blob_ref://.
const MaxInlineBlobBytes = blob.MaxInlineBlobBytes

type chatCompletionIngressRequest struct {
	Model                string
	Messages             []any
	Stream               bool
	CallerRequestedUsage bool
	ResponseFormat       *responseFormat
	Tools                []any
	ReasoningEffort      string
}

type responseFormat struct {
	Type       string              `json:"type"`
	Name       string              `json:"name,omitempty"`
	Strict     *bool               `json:"strict,omitempty"`
	JSONSchema *responseSchemaSpec `json:"json_schema,omitempty"`
}

type responseSchemaSpec struct {
	Name   string `json:"name"`
	Strict bool   `json:"strict"`
}

func parseStrictChatCompletionRequest(raw []byte) (*chatCompletionIngressRequest, error) {
	obj, err := blob.DecodeStrictJSONObject(raw)
	if err != nil {
		return nil, err
	}
	req := &chatCompletionIngressRequest{}
	if v, ok := obj["model"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("field 'model' must be a string")
		}
		req.Model = s
	}
	if v, ok := obj["messages"]; ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("field 'messages' must be an array")
		}
		req.Messages = arr
	}
	if v, ok := obj["stream"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("field 'stream' must be a boolean")
		}
		req.Stream = b
	}
	if v, ok := obj["stream_options"]; ok && v != nil {
		soMap, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("field 'stream_options' must be an object")
		}
		if inc, hasInc := soMap["include_usage"]; hasInc && inc != nil {
			b, ok := inc.(bool)
			if !ok {
				return nil, fmt.Errorf("field 'stream_options.include_usage' must be a boolean")
			}
			req.CallerRequestedUsage = b
		}
	}
	if v, ok := obj["tools"]; ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("field 'tools' must be an array")
		}
		req.Tools = arr
	}
	if v, ok := obj["reasoning_effort"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("field 'reasoning_effort' must be a string")
		}
		if !validReasoningEffort(s) {
			return nil, fmt.Errorf("field 'reasoning_effort' must be one of none, minimal, low, medium, high, xhigh, max")
		}
		req.ReasoningEffort = s
	}
	if v, ok := obj["response_format"]; ok && v != nil {
		rf, err := parseStrictResponseFormat(v)
		if err != nil {
			return nil, err
		}
		req.ResponseFormat = rf
	}
	return req, nil
}

func parseStrictResponseFormat(v any) (*responseFormat, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("response format must be an object")
	}
	rf := &responseFormat{}
	if t, ok := m["type"]; ok && t != nil {
		s, ok := t.(string)
		if !ok {
			return nil, fmt.Errorf("response format 'type' must be a string")
		}
		rf.Type = s
	}
	if n, ok := m["name"]; ok && n != nil {
		s, ok := n.(string)
		if !ok {
			return nil, fmt.Errorf("response format 'name' must be a string")
		}
		rf.Name = s
	}
	if st, ok := m["strict"]; ok && st != nil {
		b, ok := st.(bool)
		if !ok {
			return nil, fmt.Errorf("response format 'strict' must be a boolean")
		}
		rf.Strict = &b
	}
	if js, ok := m["json_schema"]; ok && js != nil {
		jsMap, ok := js.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("response format 'json_schema' must be an object")
		}
		spec := &responseSchemaSpec{}
		if jn, ok := jsMap["name"]; ok && jn != nil {
			s, ok := jn.(string)
			if !ok {
				return nil, fmt.Errorf("json_schema 'name' must be a string")
			}
			spec.Name = s
		}
		if jst, ok := jsMap["strict"]; ok && jst != nil {
			b, ok := jst.(bool)
			if !ok {
				return nil, fmt.Errorf("json_schema 'strict' must be a boolean")
			}
			spec.Strict = b
		}
		rf.JSONSchema = spec
	}
	return rf, nil
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/chat/completions")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST is required on /v1/chat/completions.", false)
		return
	}

	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/chat/completions")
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

	reqEnvelope, err := parseStrictChatCompletionRequest(rawBody)
	if err != nil {
		writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
		return
	}
	modelSlug := strings.TrimSpace(reqEnvelope.Model)
	if modelSlug == "" || len(reqEnvelope.Messages) == 0 {
		writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Both 'model' and non-empty 'messages' are required.", false)
		return
	}
	// BR-003-02 remote-MCP firewall applies to chat tools forwarded
	// (incl. upward-adapted) egress: unapproved hosted MCP tools never
	// leave the gateway (TP-IMP-0067, AC-003-03 family).
	if deniedURL := deniedRemoteMCPServerURL(reqEnvelope.Tools, match.Key); deniedURL != "" {
		s.recordResponsesSecurityDenial(r.Context(), match.Key, meta.RequestID, "remote_mcp_bypass_denied", deniedURL)
		writeCanonicalError(w, meta.RequestID, http.StatusForbidden, "remote_mcp_bypass_denied", "permission_error", "Hosted remote MCP tools are not allowlisted for this Virtual Key.", false)
		return
	}
	if sigErr := validateReasoningSignatureEnvelope(reqEnvelope.Messages); sigErr != nil {
		writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, sigErr.Code, "invalid_request_error", sigErr.Message, false)
		return
	}
	// TP-IMP-0077 (FEAT-054/055/057): pre-egress guardrail pipeline —
	// deterministic secret/PII/GlassWorm scan + TOOL_OUTPUT_ONLY
	// injection shield + Anthropic mcp_servers firewall. Runs before
	// admission so a block spends 0 and egresses 0 bytes (AC-054-01).
	// Under REVERSIBLE_TOKENIZE_RAM the returned body is tokenized
	// and re-parsed so translation/admission see placeholders only.
	tokenizedBody, guardTok, guardOK := s.enforceGuardrailPreEgress(w, r, meta.RequestID, match.Key, rawBody)
	if !guardOK {
		return
	}
	if guardTok != nil {
		defer guardTok.Close()
		streamCtx = withGuardrailTokenizer(streamCtx, guardTok)
		rawBody = tokenizedBody
		reparsed, perr := parseStrictChatCompletionRequest(rawBody)
		if perr != nil {
			writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Malformed JSON request body.", false)
			return
		}
		reqEnvelope = reparsed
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
		claim, replayedOrRejected := s.beginIdempotency(w, r, meta.RequestID, match.Key, "/v1/chat/completions", rawBody)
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

	requiredCaps := extractChatCapabilities(reqEnvelope)
	candidates, ok := s.resolveTargetsWithPolicy(r.Context(), w, meta.RequestID, match, preAdm, modelSlug, requiredCaps)
	if !ok {
		return
	}

	budgetSess := s.newRequestBudgetSession(r.Context(), match.Key, meta.RequestID, modelSlug, rawBody, preAdm, reqEnvelope.Messages)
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
		return s.executeChatCompletionHop(hopW, r.Context(), hopCtx, meta, r.Header, preAdm.effPolicy, match.Key, cand.Target, cand, rawBody, reqEnvelope, modelSlug, idemClaim, admLease, budgetSess)
	})
}

func (s *Server) executeChatCompletionHop(
	w http.ResponseWriter,
	clientCtx context.Context,
	hopCtx context.Context,
	meta ingressContext,
	reqHeaders http.Header,
	effPolicy policyengine.EffectivePolicy,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
	cand *resolver.RankedTarget,
	rawBody []byte,
	reqEnvelope *chatCompletionIngressRequest,
	modelSlug string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
) failover.AttemptResult {
	if abortRes, ok := s.bindHopTargetAndCheckKillSwitch(hopCtx, w, meta.RequestID, key, target); !ok {
		return abortRes
	}
	if abortRes, ok := budgetSess.ensureHoldForTarget(hopCtx, w, target); !ok {
		return abortRes
	}
	if abortRes, ok := s.checkCrossVendorReasoningSignature(w, meta.RequestID, reqEnvelope, target); !ok {
		return abortRes
	}

	// Evaluate opt-in Response Cache BEFORE upstream egress / WASM transformation on deterministic sync requests.
	// TP-IMP-0073: 9-tuple key (logical model + residency zone +
	// policy revision) and HIT_L1|HIT_L2 tier header (FEAT-044).
	var cacheEligibility cache.EligibilityResult
	if !reqEnvelope.Stream && s.responseCache != nil && key != nil && target != nil && target.Deployment != nil {
		el, elErr := s.responseCache.EvaluateEligibility(reqHeaders, effPolicy, cache.KeyInput{
			OrgID:             key.OrgID,
			ProjectID:         key.ProjectID,
			EnvID:             key.EnvID,
			PolicyRevision:    cache.ComputePolicyRevision(effPolicy),
			ModelDeploymentID: target.Deployment.ID,
			Model:             modelSlug,
			ResidencyZone:     target.Deployment.DataRegion,
			// ZDR OR semantics (item 9): authoritative connection
			// attestation OR client X-Tanpopo-ZDR attestation.
			ZDR:         (cand != nil && cand.ZDRVerified) || cache.HasZDRAttestation(reqHeaders),
			RequestBody: rawBody,
		})
		if elErr == nil {
			cacheEligibility = el
			if el.Eligible {
				if cachedBody, tier, hitErr := s.responseCache.LookupWithTier(hopCtx, key.OrgID, key.ProjectID, key.EnvID, el.CacheKeySHA256); hitErr == nil && len(cachedBody) > 0 {
					s.responseCache.RecordAvoidedCostMicros(budgetSess.currentHoldMicros())
					budgetSess.releaseIfUnsettled()
					w.Header().Set("X-Tanpopo-Cache", tier)
					writeSettledJSONResponse(w, hopCtx, meta.RequestID, nil, rehydrateGuardrailBytes(hopCtx, cachedBody), idemClaim)
					return failover.AttemptResult{
						Succeeded:  true,
						Outcome:    breaker.OutcomeSuccess,
						HTTPStatus: http.StatusOK,
					}
				}
			}
		}
	}

	// TP-IMP-0073 (FEAT-045): tenant-isolated semantic cache lookup
	// after exact miss, before upstream egress. Fail-open: any
	// plugin/partition fault is a MISS, never a request error. The
	// persisted namespace mode is authoritative; the route policy is
	// the per-route opt-in gate.
	var semHop *semanticHopContext
	// Bypass parity (ruling item 5, CR Required 2): X-Tanpopo-No-Cache,
	// Cache-Control no-store/no-cache, and stateful requests perform
	// no semantic read and no semantic write (semHop stays nil).
	semanticBypassed := cache.HasTanpopoNoCache(reqHeaders) || cache.HasNoStoreCacheControl(reqHeaders) || cache.IsStatefulRequestBody(rawBody) ||
		(cand != nil && cand.ZDRVerified) || cache.HasZDRAttestation(reqHeaders)
	if !semanticBypassed && !reqEnvelope.Stream && s.responseCache != nil && key != nil && target != nil && target.Deployment != nil && cand != nil && cand.SemanticCache != nil {
		if semMode := strings.ToUpper(strings.TrimSpace(cand.SemanticCache.Mode)); semMode == "LIVE_SERVE" || semMode == "SHADOW_LOG_ONLY" {
			if part, prompt, aclFP, ok := semanticPartitionForHop(key, target, modelSlug, effPolicy, rawBody, reqEnvelope); ok {
				semCache := cache.SharedSemanticCacheFor(s.responseCache)
				semHop = &semanticHopContext{sc: semCache, partition: part, prompt: prompt, aclFP: aclFP, hasTools: len(reqEnvelope.Tools) > 0}
				if semRes, semErr := semCache.LookupSemantic(hopCtx, part, prompt, aclFP, len(reqEnvelope.Tools) > 0, cache.SemanticMode(semMode)); semErr == nil && semRes.Outcome == "HIT_SEMANTIC" && len(semRes.Body) > 0 {
					s.responseCache.RecordAvoidedCostMicros(budgetSess.currentHoldMicros())
					budgetSess.releaseIfUnsettled()
					w.Header().Set("X-Tanpopo-Cache", "HIT_SEMANTIC")
					writeSettledJSONResponse(w, hopCtx, meta.RequestID, nil, rehydrateGuardrailBytes(hopCtx, semRes.Body), idemClaim)
					return failover.AttemptResult{
						Succeeded:  true,
						Outcome:    breaker.OutcomeSuccess,
						HTTPStatus: http.StatusOK,
					}
				}
			}
		}
	}

	cachedRT, rtErr := s.getOrLoadAdapterRuntime(hopCtx, target)
	if rtErr != nil {
		if errors.Is(rtErr, context.Canceled) {
			return s.classifyBrokerAttemptError(w, clientCtx, hopCtx, meta.RequestID, rtErr, true)
		}
		return classifyRuntimeLoadAttemptError(w, s, meta.RequestID, rtErr)
	}
	defer cachedRT.release()

	effectiveBody := rawBody
	rehydrated, changed, conflictVendor := s.rehydrateReasoningSignatures(key, target, rawBody)
	if conflictVendor != "" {
		// H-1: bridged signatures bound to another vendor (or unclassified)
		// must fail closed before any bridged bytes reach egress.
		return crossVendorSignatureAttempt(w, meta.RequestID)
	}
	if changed {
		effectiveBody = rehydrated
		defer clear(rehydrated)
	}

	offloadRes, offloadErr := blob.OffloadEndpointMultimodalRequest(
		hopCtx,
		meta.RequestID,
		effectiveBody,
		target.Deployment.UpstreamModelName,
		reqEnvelope.Stream,
		s.maxReqBodyBytes,
		s.remoteMediaPolicy,
		"messages",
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

	transformBody := offloadRes.NormalizedJSON

	// TP-IMP-0073 (FEAT-046): upstream prompt-cache canonicalization +
	// breakpoint injection for this route's policy, before stream
	// usage injection and modality adaptation. Fail-open on optimizer
	// errors: the unmodified body proceeds (injection is an
	// optimization, never a correctness gate); an invalid stored
	// policy is skipped the same way (snapshot parse already rejects
	// invalid values fail-closed).
	if cand != nil && cand.UpstreamPromptCache != nil {
		if pol, perr := cache.ValidatePromptCachePolicy(cand.UpstreamPromptCache.Policy); perr == nil && pol.Enabled() {
			if optRes, oerr := cache.InjectPromptCacheBreakpoints(transformBody, pol, promptCacheCachingTarget(cand, target)); oerr == nil && (optRes.Injected > 0 || optRes.Canonicalized) {
				transformBody = optRes.Body
				defer clear(optRes.Body)
			}
		}
	}

	if reqEnvelope.Stream {
		// BR-001-02: host normalization unconditionally requests upstream usage
		// counters; downstream elision is governed by CallerRequestedUsage.
		// Injection failure fails the request closed instead of silently
		// dispatching without upstream usage counters.
		injected, injErr := injectStreamOptionsIncludeUsage(offloadRes.NormalizedJSON)
		if injErr != nil {
			return failover.AttemptResult{
				Succeeded:  false,
				Retryable:  false,
				Outcome:    breaker.OutcomeCallerError,
				HTTPStatus: http.StatusBadRequest,
				FlushFinal: func() {
					writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Streaming request normalization failed.", false)
				},
			}
		}
		transformBody = injected
		defer clear(injected)
	}

	// Upward adaptation (TP-IMP-0067, AC-003-01): deployments flagged
	// requires_responses_for_reasoning_tools receive a Responses-shaped
	// egress body (store:false) and responses-modality transform, with
	// host-side translation back to chat shapes.
	modality := "chat"
	upward := chatRequestNeedsUpwardAdaptation(reqEnvelope, target)
	if upward {
		built, berr := buildUpwardResponsesBody(transformBody, target.Deployment.UpstreamModelName)
		if berr != nil {
			return failover.AttemptResult{
				Succeeded:  false,
				Retryable:  false,
				Outcome:    breaker.OutcomeCallerError,
				HTTPStatus: http.StatusBadRequest,
				FlushFinal: func() {
					writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Upward Responses adaptation failed.", false)
				},
			}
		}
		transformBody = built
		defer clear(built)
		modality = "responses"
	}

	_, egressReq, constraint, err := s.transformAndBuildEgress(
		hopCtx,
		meta,
		key,
		target,
		cachedRT,
		transformBody,
		offloadRes.BlobRefs,
		offloadRes.HostBlobs,
		modality,
	)
	if err != nil {
		return s.classifyPreparedAttemptError(w, clientCtx, hopCtx, meta.RequestID, err)
	}
	defer clear(egressReq.BodyBytes)

	attemptRT := cachedRT.rt
	if upward {
		attemptRT = newUpwardChatRuntime(cachedRT.rt, meta.RequestID)
	}
	if reqEnvelope.Stream {
		return s.executeStreamingChatCompletionAttempt(w, clientCtx, hopCtx, meta.RequestID, attemptRT, egressReq, constraint, key, target, modelSlug, !reqEnvelope.CallerRequestedUsage, idemClaim, admLease, budgetSess)
	}
	return s.executeSyncChatCompletionAttempt(w, clientCtx, hopCtx, meta.RequestID, attemptRT, egressReq, constraint, key, target, modelSlug, idemClaim, admLease, budgetSess, cacheEligibility, semHop)
}

func (s *Server) executeSyncChatCompletionAttempt(
	w http.ResponseWriter,
	clientCtx context.Context,
	ctx context.Context,
	reqID string,
	rt port.ProviderRuntime,
	egressReq broker.EgressRequest,
	constraint broker.HostEgressConstraint,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
	requestedModel string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
	cacheEligibility cache.EligibilityResult,
	semHop *semanticHopContext,
) failover.AttemptResult {
	upResp, err := s.executeBrokerSync(ctx, egressReq, constraint, target, requestedModel)
	if err != nil {
		if idemClaim != nil && isIndeterminateDispatchError(err) {
			idemClaim.MarkDispatched()
		}
		return s.classifyBrokerAttemptError(w, clientCtx, ctx, reqID, err, true)
	}
	if idemClaim != nil && (upResp.StatusCode >= 500 || (upResp.StatusCode >= 200 && upResp.StatusCode < 300)) {
		// Post-egress outcome (M-2): any later transform/settle failure must
		// retain the claim as indeterminate instead of releasing it for a
		// double-spending retry. Clean 4xx responses release normally.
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
		Modality:         "CHAT",
	}, target)
	if err != nil {
		return s.classifyTransformResponseError(w, clientCtx, ctx, reqID, err, "Upstream provider returned an invalid or truncated chat completion payload.")
	}

	finalBody, err := finalizeChatCompletionJSON(reqID, requestedModel, normResp, s.nowMs())
	if err != nil {
		return failover.AttemptResult{
			Succeeded:  false,
			Retryable:  true,
			Outcome:    breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusBadGateway,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_malformed_response", "upstream_error", "Normalized chat completion payload failed OpenAI schema validation.", false)
			},
		}
	}

	s.captureReasoningSignaturesFromJSON(key, target, finalBody)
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
	if s.usageObserver != nil && headerUsage != nil {
		s.usageObserver(UsageRecord{
			RequestID: reqID,
			Route:     "/v1/chat/completions",
			Model:     requestedModel,
			Stream:    false,
			Usage:     headerUsage,
		})
	}
	if s.responseCache != nil {
		stored := false
		if cacheEligibility.Eligible && key != nil && target != nil && target.Deployment != nil && cache.IsCacheableResponse(http.StatusOK, finalBody, cacheEligibility.MaxEntryBytes) {
			// Persist the true residency partition (SA L3); the int
			// policy_version column has no authoritative int source in
			// EffectivePolicy (the key binds the revision string), so
			// it keeps the column default 1.
			_ = s.responseCache.StoreWithMeta(ctx, key.OrgID, key.ProjectID, key.EnvID, target.Deployment.ID, cacheEligibility.CacheKeySHA256, finalBody, cacheEligibility.TTLSeconds, cache.StoreMeta{ResidencyZone: target.Deployment.DataRegion})
			stored = true
		}
		// TP-IMP-0073 (FEAT-045): index the upstream response into the
		// tenant semantic partition on a clean 200 (best-effort like
		// the exact store; a store fault never fails the response).
		maxSemanticBytes := cacheEligibility.MaxEntryBytes
		if maxSemanticBytes <= 0 {
			maxSemanticBytes = 1 << 20
		}
		// Storing is allowed under LIVE_SERVE and SHADOW_LOG_ONLY
		// namespaces alike (CR Required 1: shadow must be able to
		// populate entries to observe would-hits); SERVING stays
		// gated by the route∧namespace LIVE conjunction at lookup
		// (SA H3). Negated/tool-bearing stores are refused inside
		// StoreSemantic (SA H2/M2).
		if semHop != nil && semHop.sc != nil && !semHop.hasTools && cache.IsCacheableResponse(http.StatusOK, finalBody, maxSemanticBytes) {
			if ns, found, nErr := semHop.sc.GetNamespace(ctx, semHop.partition.OrgID, semHop.partition.ProjectID, semHop.partition.EnvID); nErr == nil && found && ns.Mode != cache.SemanticOff {
				if _, sErr := semHop.sc.StoreSemantic(ctx, ns, semHop.partition, semHop.prompt, semHop.aclFP, semHop.hasTools, finalBody); sErr == nil {
					stored = true
				}
			}
		}
		if stored {
			w.Header().Set("X-Tanpopo-Cache", "MISS")
		} else {
			w.Header().Set("X-Tanpopo-Cache", "BYPASS")
		}
	}
	// QA R1 (TP-IMP-0077): rehydrate tokenized placeholders on the
	// client-visible sync body, exactly like the cache-hit sites
	// above and responses.go. Cache/idempotency stores above keep
	// the raw upstream body; only the egress write is rehydrated.
	writeSettledJSONResponse(w, ctx, reqID, headerUsage, rehydrateGuardrailBytes(ctx, finalBody), idemClaim)
	return failover.AttemptResult{
		Succeeded:  true,
		Outcome:    breaker.OutcomeSuccess,
		HTTPStatus: http.StatusOK,
	}
}

// currentHoldMicros returns the budget session's current hold
// estimate (micro-USD) for avoided-cost analytics on cache hits
// (BR-044-03): the spend that would have been settled upstream.
func (b *requestBudgetSession) currentHoldMicros() int64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.currentHold
}

// semanticHopContext carries the precomputed semantic-cache lookup
// dimensions from hop evaluation to the sync attempt store
// (TP-IMP-0073/FEAT-045). Nil means semantic caching is not in play
// for this hop.
type semanticHopContext struct {
	sc        *cache.SemanticCache
	partition cache.SemanticPartition
	prompt    string
	aclFP     string
	hasTools  bool
}

// semanticPartitionForHop derives the strict semantic partition plus
// the last-user prompt text and ACL fingerprint for one hop. ok=false
// when no usable prompt exists (semantic caching skipped fail-open).
func semanticPartitionForHop(key *snapshot.VirtualKeyView, target *snapshot.ResolvedTarget, modelSlug string, effPolicy policyengine.EffectivePolicy, rawBody []byte, reqEnvelope *chatCompletionIngressRequest) (cache.SemanticPartition, string, string, bool) {
	prompt := semanticLastUserText(reqEnvelope)
	if strings.TrimSpace(prompt) == "" {
		return cache.SemanticPartition{}, "", "", false
	}
	toolsSHA, schemaSHA, err := cache.PartitionDigests(rawBody)
	if err != nil {
		return cache.SemanticPartition{}, "", "", false
	}
	residency := ""
	if target != nil && target.Deployment != nil {
		residency = target.Deployment.DataRegion
	}
	part := cache.SemanticPartition{
		OrgID:         key.OrgID,
		ProjectID:     key.ProjectID,
		EnvID:         key.EnvID,
		Model:         modelSlug,
		ToolsSHA256:   toolsSHA,
		SchemaSHA256:  schemaSHA,
		ResidencyZone: residency,
		PolicyVersion: cache.ComputePolicyRevision(effPolicy),
	}
	return part, prompt, cache.ACLFingerprintSHA256("virtual_key:" + key.ID), true
}

// semanticLastUserText extracts the last user message text (string
// content or text parts) for semantic embedding. Host-side only: the
// prompt never leaves this process in plaintext form beyond the
// request dispatch itself.
func semanticLastUserText(reqEnvelope *chatCompletionIngressRequest) string {
	if reqEnvelope == nil {
		return ""
	}
	for i := len(reqEnvelope.Messages) - 1; i >= 0; i-- {
		msg, ok := reqEnvelope.Messages[i].(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "" && role != "user" {
			continue
		}
		switch content := msg["content"].(type) {
		case string:
			if strings.TrimSpace(content) != "" {
				return content
			}
		case []any:
			var sb strings.Builder
			for _, part := range content {
				pm, ok := part.(map[string]any)
				if !ok {
					continue
				}
				if t, _ := pm["type"].(string); t == "text" || t == "input_text" {
					if txt, _ := pm["text"].(string); txt != "" {
						sb.WriteString(txt)
						sb.WriteString(" ")
					}
				}
			}
			if strings.TrimSpace(sb.String()) != "" {
				return sb.String()
			}
		}
	}
	return ""
}

// promptCacheCachingTarget decides whether the selected deployment's
// provider honors upstream prompt-cache breakpoints (FEAT-046): an
// explicit route override wins; otherwise Anthropic/Bedrock adapters
// (by slug/canonical name) are caching targets and all others are not
// (AC-046-03 zero markers on non-caching targets).
func promptCacheCachingTarget(cand *resolver.RankedTarget, target *snapshot.ResolvedTarget) bool {
	if cand != nil && cand.UpstreamPromptCache != nil && cand.UpstreamPromptCache.CachingTarget != nil {
		return *cand.UpstreamPromptCache.CachingTarget
	}
	if target == nil || target.Adapter == nil {
		return false
	}
	name := strings.ToLower(target.Adapter.AdapterSlug + " " + target.Adapter.CanonicalName)
	return strings.Contains(name, "anthropic") || strings.Contains(name, "bedrock")
}

func (s *Server) executeStreamingChatCompletionAttempt(
	w http.ResponseWriter,
	clientCtx context.Context,
	streamCtx context.Context,
	reqID string,
	rt port.ProviderRuntime,
	egressReq broker.EgressRequest,
	constraint broker.HostEgressConstraint,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
	requestedModel string,
	elideUsageChunk bool,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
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

	// Preserve egressReq.TimeoutOverride so BlindBroker.ExecuteStreamWithHostConstraint
	// enforces FirstByteTimeoutMs (clamped by spec.TimeoutOverrideMs) as ResponseHeaderTimeout
	// while keeping total stream duration open-ended.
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

	// TP-IMP-0077 (ruling items 1+2d): streaming egress passes the
	// rune-safe holdback (+ rehydration when tokenizing) frame hook.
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
		ElideUsageChunk:     elideUsageChunk,
		TransformFrame:      guardState.transform,
		FlushFrame:          guardState.flush,
		ClientCtx:           clientCtx,
		OnChunkRelayed:      onChunkRelayed,
		OnFrameEmitted: func(frame []byte) {
			s.captureReasoningSignaturesFromJSON(key, target, frame)
		},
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
	if s.usageObserver != nil && observedUsage != nil {
		s.usageObserver(UsageRecord{
			RequestID: reqID,
			Route:     "/v1/chat/completions",
			Model:     requestedModel,
			Stream:    true,
			Usage:     observedUsage,
		})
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

func sanitizeErrorToken(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 64 {
		return fallback
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			continue
		}
		return fallback
	}
	return trimmed
}

func sanitizePublicErrorMessage(raw string, maxBytes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), maxBytes))
	for _, r := range trimmed {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		} else if r < 0x20 || r == 0x7f {
			continue
		}
		rLen := utf8.RuneLen(r)
		if rLen < 0 {
			continue
		}
		if b.Len()+rLen > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func mapUpstreamHTTPStatus(status int) int {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity,
		http.StatusTooManyRequests:
		return status
	case http.StatusGatewayTimeout, http.StatusRequestTimeout:
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

func (s *Server) writeSnapshotAuthError(w http.ResponseWriter, reqID string, err error) {
	switch {
	case errors.Is(err, snapshot.ErrSnapshotNotLoaded),
		errors.Is(err, snapshot.ErrSnapshotStale),
		errors.Is(err, snapshot.ErrSnapshotWatcherStopped):
		writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "snapshot_not_ready", "api_error", "Gateway configuration snapshot is stale or unavailable.", true)
	case errors.Is(err, snapshot.ErrKeyQuotaPaused):
		writeCanonicalError(w, reqID, http.StatusTooManyRequests, "rate_limit_exceeded", "rate_limit_error", "Virtual Key is temporarily quota-paused.", true)
	case errors.Is(err, snapshot.ErrKeySuspended),
		errors.Is(err, snapshot.ErrEnvironmentScopeDenied),
		errors.Is(err, snapshot.ErrTenantSuspended):
		writeCanonicalError(w, reqID, http.StatusForbidden, "scope_or_plane_denied", "permission_error", "Virtual Key or tenant scope is inactive or denied.", false)
	default:
		writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", "Virtual Key is invalid, expired, or revoked.", false)
	}
}

func (s *Server) writeRuntimeFaultError(w http.ResponseWriter, reqID string, err error) {
	var fault *wasm.ExecutionFaultError
	if errors.As(err, &fault) {
		if fault.Kind == wasm.FaultKindQuarantined {
			writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "extension_quarantined", "extension_error", "The backing provider adapter extension is quarantined.", false)
			return
		}
		writeCanonicalError(w, reqID, fault.HTTPStatus(), fault.CanonicalCode(), fault.ErrorType(), "Provider adapter runtime encountered an isolated execution fault.", true)
		return
	}
	writeCanonicalError(w, reqID, http.StatusBadGateway, "extension_execution_fault", "extension_error", "Provider adapter runtime failed during request or response transform.", true)
}

func (s *Server) writeBrokerOrEgressError(w http.ResponseWriter, reqID string, err error) {
	var bErr *broker.Error
	if errors.As(err, &bErr) {
		status := bErr.HTTPStatus
		if status <= 0 {
			status = http.StatusBadGateway
		}
		errType := "upstream_error"
		if status == http.StatusForbidden || status == http.StatusUnprocessableEntity {
			errType = "permission_error"
		}
		writeCanonicalError(w, reqID, status, bErr.Code, errType, "Outbound provider request rejected or failed at host broker.", false)
		return
	}
	var eErr *egress.Error
	if errors.As(err, &eErr) {
		status := eErr.HTTPStatus
		if status <= 0 {
			status = http.StatusForbidden
		}
		writeCanonicalError(w, reqID, status, eErr.Code, "invalid_request_error", "Outbound target failed host SSRF/egress policy enforcement.", false)
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		writeCanonicalError(w, reqID, http.StatusGatewayTimeout, "upstream_timeout", "upstream_error", "Upstream provider timed out.", true)
		return
	}
	writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_connection_failed", "upstream_error", "Failed to reach upstream provider.", true)
}

type preparedRequestErr struct {
	httpStatus int
	code       string
	errType    string
	message    string
	cause      error
}

func (e *preparedRequestErr) Error() string { return e.message }
func (e *preparedRequestErr) Unwrap() error { return e.cause }

type wstIdentityContextKey struct{}

func wstIdentityFromContext(ctx context.Context) *wif.WSTIdentity {
	if ctx == nil {
		return nil
	}
	id, _ := ctx.Value(wstIdentityContextKey{}).(*wif.WSTIdentity)
	return id
}

func (s *Server) authenticateProviderRequest(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	routePath string,
) (context.Context, context.CancelFunc, snapshot.KeyMatchResult, uint64, bool) {
	// AUTH-07: Admin session cookies are strictly forbidden on /v1/* Data Plane routes.
	if hasAdminSessionCookie(r) {
		writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "Admin session cookies are prohibited on /v1/* inference endpoints; authenticate with a Virtual Key Bearer token.", false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}

	rawKey, ok := extractBearerToken(r.Header.Get("Authorization"))
	if !ok {
		writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", "Missing or malformed Bearer Virtual Key.", false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}
	// TP-IMP-0060: wst_tp_* workload tokens authenticate through the same
	// snapshot VK path via their ephemeral virtual_keys backing rows
	// (hash-resolved); plane/model/route ceilings come from the live row.
	if !strings.HasPrefix(rawKey, "vk_tp_") && !strings.HasPrefix(rawKey, "wst_tp_") {
		writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_credential_plane", "authentication_error", "Presented credential is not a Data Plane Virtual Key.", false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}

	// DEC-019: Authenticate strictly via snapshot.Manager APIs enforcing CheckServingReady()
	// and register active cancellation handle atomically before admitting any work.
	streamCtx, cancelRaw := context.WithCancel(r.Context())
	targetEnvID := strings.TrimSpace(r.Header.Get("X-Tanpopo-Env-Id"))
	match, handleID, authErr := s.snapshots.RegisterAuthenticatedStream(rawKey, targetEnvID, cancelRaw)
	if authErr != nil {
		cancelRaw()
		s.writeSnapshotAuthError(w, reqID, authErr)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}
	// TP-IMP-0060 review remediation: wst_tp_* tokens are live-verified
	// against their trust policy at admission (signature, expiry, policy
	// still enabled) so suspension severs them immediately instead of at
	// snapshot refresh. The verified identity rides the stream context
	// for live plane/model narrowing in pre-admission policy evaluation.
	if strings.HasPrefix(rawKey, "wst_tp_") && s.wstVerifier == nil {
		// Enforcement must never downgrade silently: a workload token
		// presented to a data plane without a live verifier is denied.
		s.snapshots.Streams().Unregister(match.Key.ID, handleID)
		cancelRaw()
		writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", "Workload token verification is unavailable on this data plane.", false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}
	if strings.HasPrefix(rawKey, "wst_tp_") && s.wstVerifier != nil {
		id, verr := s.wstVerifier(streamCtx, rawKey)
		if verr != nil {
			s.snapshots.Streams().Unregister(match.Key.ID, handleID)
			cancelRaw()
			writeCanonicalError(w, reqID, http.StatusUnauthorized, "invalid_virtual_key", "authentication_error", "Workload token is revoked, expired, or its trust policy is disabled.", false)
			return nil, nil, snapshot.KeyMatchResult{}, 0, false
		}
		streamCtx = context.WithValue(streamCtx, wstIdentityContextKey{}, id)
	}

	var ksHandleID uint64
	if s.killSwitch != nil {
		q := killswitch.AdmissionQuery{
			OrgID:        match.Key.OrgID,
			ProjectID:    match.Key.ProjectID,
			VirtualKeyID: match.Key.ID,
		}
		if ks, blocked := s.killSwitch.CheckAdmission(q); blocked {
			s.snapshots.Streams().Unregister(match.Key.ID, handleID)
			cancelRaw()
			writeKillSwitchError(w, reqID, ks)
			return nil, nil, snapshot.KeyMatchResult{}, 0, false
		}
		ksHandleID = s.killSwitch.RegisterStream(killswitch.StreamRegistration{
			OrgID:        match.Key.OrgID,
			ProjectID:    match.Key.ProjectID,
			VirtualKeyID: match.Key.ID,
			Cancel:       cancelRaw,
		})
		if ks, blocked := s.killSwitch.CheckAdmission(q); blocked {
			s.killSwitch.UnregisterStream(ksHandleID)
			s.snapshots.Streams().Unregister(match.Key.ID, handleID)
			cancelRaw()
			writeKillSwitchError(w, reqID, ks)
			return nil, nil, snapshot.KeyMatchResult{}, 0, false
		}
	}

	cancelStream := func() {
		if s.killSwitch != nil && ksHandleID != 0 {
			s.killSwitch.UnregisterStream(ksHandleID)
		}
		cancelRaw()
	}

	if !planePermitsProvider(match.Key.AllowedPlanes) {
		s.snapshots.Streams().Unregister(match.Key.ID, handleID)
		cancelStream()
		writeCanonicalError(w, reqID, http.StatusForbidden, "scope_or_plane_denied", "permission_error", "Virtual Key is not authorized for the PROVIDER plane.", false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}
	if !match.Key.CIDRAllows(snapshot.ClientIPFromRequest(r.RemoteAddr)) {
		s.snapshots.Streams().Unregister(match.Key.ID, handleID)
		cancelStream()
		writeCanonicalError(w, reqID, http.StatusForbidden, "key_cidr_denied", "permission_error", "Virtual Key CIDR allowlist denies this source.", false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}
	if !routeAllowlistPermits(match.Key.AllowedRoutes, routePath) {
		s.snapshots.Streams().Unregister(match.Key.ID, handleID)
		cancelStream()
		writeCanonicalError(w, reqID, http.StatusForbidden, "scope_or_plane_denied", "permission_error", fmt.Sprintf("Virtual Key route allowlist denies %s.", routePath), false)
		return nil, nil, snapshot.KeyMatchResult{}, 0, false
	}
	streamCtx = withStreamTargetBinding(streamCtx, &streamTargetBinding{
		KeyID:            match.Key.ID,
		OrgID:            match.Key.OrgID,
		ProjectID:        match.Key.ProjectID,
		SnapshotHandleID: handleID,
		KSHandleID:       ksHandleID,
	})
	telemetryFromContext(r.Context()).recordAuth(match)
	return streamCtx, cancelStream, match, handleID, true
}

func (s *Server) readBoundedBody(w http.ResponseWriter, r *http.Request, reqID string) ([]byte, bool) {
	// Bounded JSON body read (default 32 MiB ceiling per SPEC-EXT-06).
	r.Body = http.MaxBytesReader(w, r.Body, s.maxReqBodyBytes)
	rawBody, readErr := io.ReadAll(r.Body)
	if readErr != nil {
		clear(rawBody)
		var maxErr *http.MaxBytesError
		if errors.As(readErr, &maxErr) {
			writeCanonicalError(w, reqID, http.StatusRequestEntityTooLarge, "payload_too_large", "invalid_request_error", fmt.Sprintf("Request body exceeds %d byte limit.", s.maxReqBodyBytes), false)
			return nil, false
		}
		writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Failed to read request body.", false)
		return nil, false
	}
	telemetryFromContext(r.Context()).captureDebugPayloadIfAuthorized(rawBody)
	return rawBody, true
}

// isIndeterminateDispatchError reports whether a broker dispatch error leaves
// the upstream outcome unknowable (timeout / gateway timeout after dispatch),
// so the idempotency claim must be retained as INDETERMINATE_CONFLICT instead
// of released for a retry that could double-spend (FEAT-006, BR-006-02).
func isIndeterminateDispatchError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var bErr *broker.Error
	if errors.As(err, &bErr) && bErr.HTTPStatus >= 500 {
		return true
	}
	return false
}

func (s *Server) beginIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	key *snapshot.VirtualKeyView,
	routePath string,
	rawBody []byte,
) (*idempotency.Claim, bool) {
	rawIdem := r.Header.Values("Idempotency-Key")
	if len(rawIdem) == 0 || s.idempotency == nil {
		return nil, false
	}
	if len(rawIdem) > 1 {
		writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Multiple Idempotency-Key headers are prohibited.", false)
		return nil, true
	}
	idemKey, err := idempotency.ValidateKey(rawIdem[0])
	if err != nil {
		writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Idempotency-Key must be 1..128 printable non-whitespace ASCII characters.", false)
		return nil, true
	}

	digest := idempotency.ComputePayloadSHA256WithQuery(r.Method, routePath, idempotency.CanonicalQuery(r.URL.Query()), rawBody)
	scope := idempotency.ScopeKey{
		OrgID:          key.OrgID,
		ProjectID:      key.ProjectID,
		VirtualKeyID:   key.ID,
		IdempotencyKey: idemKey,
	}
	res, berr := s.idempotency.Begin(r.Context(), scope, digest)
	if berr != nil {
		writeCanonicalError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Failed to claim idempotency key.", true)
		return nil, true
	}
	switch res.Outcome {
	case idempotency.OutcomeAcquired:
		return res.Claim, false
	case idempotency.OutcomeReplay:
		for k, v := range res.Replay.Headers {
			if k != "" {
				w.Header().Set(k, v)
			}
		}
		w.Header().Set("X-Tanpopo-Request-Id", reqID)
		w.Header().Set("X-Tanpopo-Idempotent-Replay", "true")
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(res.Replay.StatusCode)
		_, _ = w.Write(res.Replay.Body)
		return nil, true
	case idempotency.OutcomeInFlight:
		writeCanonicalError(w, reqID, http.StatusConflict, "idempotency_in_flight", "conflict_error", "A request with this Idempotency-Key is currently in progress.", true)
		return nil, true
	case idempotency.OutcomeIndeterminate:
		writeCanonicalError(w, reqID, http.StatusConflict, "idempotency_indeterminate_conflict", "conflict_error", "A prior request with this Idempotency-Key ended with an indeterminate outcome; retrying is blocked to prevent duplicate dispatch.", false)
		return nil, true
	case idempotency.OutcomeMismatch:
		writeCanonicalError(w, reqID, http.StatusUnprocessableEntity, "payload_mismatch", "invalid_request_error", "Idempotency-Key was reused with a modified request payload.", false)
		return nil, true
	default:
		writeCanonicalError(w, reqID, http.StatusInternalServerError, "internal_error", "api_error", "Unexpected idempotency state.", true)
		return nil, true
	}
}

func writeSettledJSONResponse(
	w http.ResponseWriter,
	ctx context.Context,
	reqID string,
	usage *port.NormalizedUsage,
	finalBody []byte,
	idemClaim *idempotency.Claim,
) {
	replayHdrs := map[string]string{
		"Content-Type":  "application/json; charset=utf-8",
		"Cache-Control": "no-store",
	}
	if usage != nil && usage.Accuracy != "" {
		acc := formatUsageAccuracyHeader(usage.Accuracy)
		w.Header().Set("X-Tanpopo-Usage-Accuracy", acc)
		replayHdrs["X-Tanpopo-Usage-Accuracy"] = acc
	}
	if idemClaim != nil {
		baseCtx := ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		completeCtx, cancelComplete := context.WithTimeout(context.WithoutCancel(baseCtx), 2*time.Second)
		cerr := idemClaim.Complete(completeCtx, http.StatusOK, replayHdrs, finalBody)
		cancelComplete()
		if cerr != nil {
			// M-2: never release a dispatched claim on completion-store failure;
			// retain it as indeterminate so a retry cannot double-spend. The
			// settled response is still delivered to this caller below.
			idemClaim.MarkIndeterminate(context.Background())
		}
	}
	w.Header().Set("Content-Type", replayHdrs["Content-Type"])
	w.Header().Set("Cache-Control", replayHdrs["Cache-Control"])
	w.Header().Set("X-Tanpopo-Request-Id", reqID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(finalBody)
}

func (s *Server) writeBlobError(w http.ResponseWriter, reqID string, err error) {
	var bErr *blob.Error
	if errors.As(err, &bErr) {
		status := bErr.HTTPStatus
		if status <= 0 {
			status = http.StatusBadRequest
		}
		errType := bErr.ErrType
		if errType == "" {
			errType = "invalid_request_error"
		}
		writeCanonicalError(w, reqID, status, bErr.Code, errType, bErr.Message, false)
		return
	}
	writeCanonicalError(w, reqID, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "Invalid multimodal request payload.", false)
}

func (s *Server) transformAndBuildEgress(
	streamCtx context.Context,
	meta ingressContext,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
	cachedRT *cachedAdapterEntry,
	normReqBytes []byte,
	blobRefs []port.BlobRef,
	hostBlobs map[string][]byte,
	modality string,
) (port.UpstreamHttpSpec, broker.EgressRequest, broker.HostEgressConstraint, error) {
	connCfgJSON, err := buildAdapterConfigJSONWithModality(target.Connection, modality)
	if err != nil {
		return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{
			httpStatus: http.StatusInternalServerError,
			code:       "internal_error",
			errType:    "api_error",
			message:    "Invalid connection configuration JSON.",
		}
	}

	secretRefs := make(map[string]string, len(target.Connection.SecretBindings))
	for slotName := range target.Connection.SecretBindings {
		secretRefs[slotName] = "slot_ref_" + slotName
	}

	narrowPolicy := buildHostNarrowPolicy(cachedRT.perms, target.Adapter, target.Connection)
	wasmCtx := wasm.WithEgressScope(streamCtx, wasm.EgressScope{
		OrgID:        key.OrgID,
		ConnectionID: target.Connection.ID,
		ActorKind:    "virtual_key",
		ActorID:      key.ID,
		EntryPoint:   wasm.DefaultAuditEntryPoint,
		RequestID:    meta.RequestID,
		NarrowPolicy: &narrowPolicy,
	})

	adpID, _, extTier := targetTelemetryLabels(target)
	hookCtx, endHook := telemetryFromContext(streamCtx).startStage(wasmCtx, "ExtensionHook",
		attribute.String("hook", "transform_request"),
		attribute.String("adapter_id", adpID),
		attribute.String("extension_tier", extTier),
	)
	spec, err := cachedRT.rt.TransformRequest(hookCtx, port.TransformRequestInput{
		RequestID:             meta.RequestID,
		ConfigJSON:            connCfgJSON,
		NormalizedRequestJSON: normReqBytes,
		BlobRefs:              blobRefs,
		SecretSlotRefs:        secretRefs,
	})
	hookStatus := "ok"
	if err != nil {
		hookStatus = "error"
	}
	endHook(hookStatus, "transform_request", err)
	if err != nil {
		return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{cause: err}
	}

	outboundBody, err := blob.SpliceHostBlobs(spec.BodyBytes, hostBlobs, s.maxReqBodyBytes)
	if err != nil {
		return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{
			httpStatus: http.StatusBadGateway,
			code:       "extension_execution_fault",
			errType:    "extension_error",
			message:    "Failed to reconstruct outbound request payload from Host blob references.",
		}
	}

	var credInjections []broker.CredentialInjection
	authMode := strings.TrimSpace(target.Connection.AuthMode)
	if authMode != "" && !strings.EqualFold(authMode, "NONE") {
		if len(target.Connection.SecretBindings) == 0 {
			clear(outboundBody)
			return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{
				httpStatus: http.StatusBadGateway,
				code:       "extension_execution_fault",
				errType:    "extension_error",
				message:    "Authenticated provider connection has no bound secret slots.",
			}
		}
		if len(spec.CredentialInjections) == 0 {
			clear(outboundBody)
			return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{
				httpStatus: http.StatusBadGateway,
				code:       "extension_execution_fault",
				errType:    "extension_error",
				message:    "Provider adapter omitted required credential injection instructions for authenticated connection.",
			}
		}
	}
	credInjections, err = mapCredentialInjections(spec.CredentialInjections, target.Connection.SecretBindings)
	if err != nil {
		clear(outboundBody)
		return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{
			httpStatus: http.StatusBadGateway,
			code:       "extension_execution_fault",
			errType:    "extension_error",
			message:    "Provider adapter requested an invalid or unauthorized credential injection.",
		}
	}

	// Merge W3C trace context & correlation headers into sanitized SafeHeaders without allowing
	// extension-returned case or whitespace variants to overwrite Gateway correlation headers.
	safeHeaders := make(map[string]string, len(spec.SafeHeaders)+2)
	for k, v := range spec.SafeHeaders {
		tk := strings.TrimSpace(k)
		if tk == "" || strings.EqualFold(tk, "X-Tanpopo-Request-Id") || strings.EqualFold(tk, "Traceparent") {
			continue
		}
		safeHeaders[tk] = v
	}
	safeHeaders["X-Tanpopo-Request-Id"] = meta.RequestID
	safeHeaders["Traceparent"] = meta.Traceparent
	// DOM-04 Part 1 (TP-IMP-0068): carry the resolver's opaque project-salted
	// affinity digest upstream when the adapter did not already declare the
	// broker prefix-hash placeholder (broker replacement then wins).
	if ak := affinityKeyFromContext(streamCtx); ak != "" {
		if _, present := safeHeaders[broker.PrefixAffinityHeader]; !present {
			safeHeaders[broker.PrefixAffinityHeader] = ak
		}
	}

	firstByteTimeout := s.firstByteTimeout
	if target.Deployment.FirstByteTimeoutMs > 0 {
		firstByteTimeout = time.Duration(target.Deployment.FirstByteTimeoutMs) * time.Millisecond
	}
	timeoutOverride := firstByteTimeout
	if spec.TimeoutOverrideMs > 0 {
		ov := time.Duration(spec.TimeoutOverrideMs) * time.Millisecond
		if ov < timeoutOverride {
			timeoutOverride = ov
		}
	}

	egressReq := broker.EgressRequest{
		OrgID:                key.OrgID,
		ConnectionID:         target.Connection.ID,
		Method:               spec.Method,
		TargetURL:            spec.TargetURL,
		SafeHeaders:          safeHeaders,
		BodyBytes:            outboundBody,
		CredentialInjections: credInjections,
		TimeoutOverride:      timeoutOverride,
		ActorKind:            "virtual_key",
		ActorID:              key.ID,
		EntryPoint:           wasm.DefaultAuditEntryPoint,
		RequestID:            meta.RequestID,
	}
	constraint := broker.HostEgressConstraint{
		NarrowPolicy: &narrowPolicy,
	}
	if _, cerr := narrowPolicy.ValidateTargetURL(spec.TargetURL); cerr != nil {
		clear(outboundBody)
		return port.UpstreamHttpSpec{}, broker.EgressRequest{}, broker.HostEgressConstraint{}, &preparedRequestErr{cause: cerr}
	}
	return spec, egressReq, constraint, nil
}

func (s *Server) writePreparedRequestError(w http.ResponseWriter, reqID string, err error) {
	var pErr *preparedRequestErr
	if errors.As(err, &pErr) {
		if pErr.cause != nil {
			var bErr *broker.Error
			var eErr *egress.Error
			if errors.As(pErr.cause, &bErr) || errors.As(pErr.cause, &eErr) {
				s.writeBrokerOrEgressError(w, reqID, pErr.cause)
				return
			}
			s.writeRuntimeFaultError(w, reqID, pErr.cause)
			return
		}
		writeCanonicalError(w, reqID, pErr.httpStatus, pErr.code, pErr.errType, pErr.message, false)
		return
	}
	s.writeRuntimeFaultError(w, reqID, err)
}

func hasAdminSessionCookie(r *http.Request) bool {
	for _, c := range r.Cookies() {
		name := strings.ToLower(strings.TrimSpace(c.Name))
		switch name {
		case "tanpopo_session", "__host-tanpopo_session", "tanpopo_admin_session", "__host-tanpopo_admin_session":
			if strings.TrimSpace(c.Value) != "" {
				return true
			}
		}
	}
	return false
}

func extractBearerToken(authHdr string) (string, bool) {
	if authHdr == "" {
		return "", false
	}
	const prefix = "Bearer "
	if len(authHdr) <= len(prefix) || !strings.EqualFold(authHdr[:len(prefix)], prefix) {
		return "", false
	}
	tok := strings.TrimSpace(authHdr[len(prefix):])
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

func planePermitsProvider(allowedPlanes string) bool {
	trimmed := strings.TrimSpace(allowedPlanes)
	if trimmed == "" {
		return false
	}
	if trimmed == "*" {
		return true
	}
	for _, part := range strings.Split(trimmed, ",") {
		p := strings.ToUpper(strings.TrimSpace(part))
		if p == "*" || p == "PROVIDER" || p == "DATA" || p == "ALL" {
			return true
		}
	}
	return false
}

func routeAllowlistPermits(allowedRoutes []string, path string) bool {
	for _, r := range allowedRoutes {
		tr := strings.TrimSpace(r)
		if tr == "*" || tr == "/v1/*" || tr == path {
			return true
		}
		switch path {
		case "/v1/chat/completions":
			if tr == "chat.completions" {
				return true
			}
		case "/v1/responses":
			if tr == "responses" {
				return true
			}
		case "/v1/embeddings":
			if tr == "embeddings" {
				return true
			}
		case "/v1/models":
			if tr == "models" {
				return true
			}
		}
	}
	return false
}

func modelAllowlistPermits(allowedModels []string, model string) bool {
	for _, m := range allowedModels {
		tr := strings.TrimSpace(m)
		if tr == "*" || tr == model {
			return true
		}
	}
	return false
}

func detectMultimodalParts(items []any) (vision, audio, doc bool) {
	inspectPart := func(part map[string]any) {
		if part == nil {
			return
		}
		ptype := strings.ToLower(strings.TrimSpace(stringField(part["type"])))
		if ptype == "image_url" || ptype == "input_image" || ptype == "image" || part["image_url"] != nil || part["image"] != nil {
			vision = true
		}
		if ptype == "input_audio" || ptype == "audio" || part["input_audio"] != nil || part["audio"] != nil {
			audio = true
		}
		if ptype == "file" || ptype == "input_file" || ptype == "document" || part["file"] != nil || part["input_file"] != nil || part["document"] != nil {
			doc = true
		}
	}

	for _, rawItem := range items {
		itemObj, ok := rawItem.(map[string]any)
		if !ok || itemObj == nil {
			continue
		}
		inspectPart(itemObj)
		parts, ok := itemObj["content"].([]any)
		if !ok {
			continue
		}
		for _, rawPart := range parts {
			if part, ok := rawPart.(map[string]any); ok {
				inspectPart(part)
			}
		}
	}
	return vision, audio, doc
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}

func buildAdapterConfigJSON(conn *snapshot.ProviderConnectionView) (string, error) {
	return buildAdapterConfigJSONWithModality(conn, "")
}

func buildAdapterConfigJSONWithModality(conn *snapshot.ProviderConnectionView, modality string) (string, error) {
	merged := make(map[string]any)
	raw := strings.TrimSpace(conn.ConfigJSON)
	if raw != "" && raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &merged); err != nil || merged == nil {
			return "", fmt.Errorf("decode connection config_json: %w", err)
		}
	}
	merged["endpoint_base_url"] = conn.EndpointBaseURL
	if strings.TrimSpace(modality) != "" {
		merged["_tanpopo_modality"] = strings.ToLower(strings.TrimSpace(modality))
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func endpointEffectivePort(rawURL string) int {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return 0
	}
	if pStr := u.Port(); pStr != "" {
		if pNum, perr := strconv.Atoi(pStr); perr == nil && pNum >= 1 && pNum <= 65535 {
			return pNum
		}
		return 0
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return 443
	case "http":
		return 80
	default:
		return 0
	}
}

type hostAllowEntry struct {
	host    string
	port    string
	hasPort bool
}

func parseNormalizedHostAllowEntry(raw string) (hostAllowEntry, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return hostAllowEntry{}, false
	}
	if addr, err := netip.ParseAddr(strings.Trim(trimmed, "[]")); err == nil {
		return hostAllowEntry{host: strings.ToLower(addr.String())}, true
	}
	if strings.Contains(trimmed, ":") {
		if h, p, err := net.SplitHostPort(trimmed); err == nil {
			nh := strings.ToLower(strings.Trim(strings.TrimSpace(h), "[]"))
			np := strings.TrimSpace(p)
			if nh == "" || np == "" {
				return hostAllowEntry{}, false
			}
			return hostAllowEntry{host: nh, port: np, hasPort: true}, true
		}
	}
	return hostAllowEntry{host: strings.ToLower(trimmed)}, true
}

func formatHostAllowEntry(e hostAllowEntry) string {
	if e.hasPort {
		return net.JoinHostPort(e.host, e.port)
	}
	if strings.Contains(e.host, ":") {
		return "[" + e.host + "]"
	}
	return e.host
}

// intersectAllowedHosts requires non-empty approved manifest allowed_hosts (fail-closed)
// and narrows against non-empty adapter allowed_hosts using canonical (host, port) matching.
func intersectAllowedHosts(permHosts, adpHosts []string) []string {
	normalize := func(in []string) []hostAllowEntry {
		if len(in) == 0 {
			return nil
		}
		seen := make(map[string]struct{}, len(in))
		out := make([]hostAllowEntry, 0, len(in))
		for _, raw := range in {
			e, ok := parseNormalizedHostAllowEntry(raw)
			if !ok {
				continue
			}
			key := formatHostAllowEntry(e)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, e)
		}
		return out
	}

	np := normalize(permHosts)
	if len(np) == 0 {
		// Fail closed: zero approved manifest hosts means zero permitted outbound hosts.
		return nil
	}
	na := normalize(adpHosts)
	if len(na) == 0 {
		out := make([]string, len(np))
		for i, e := range np {
			out[i] = formatHostAllowEntry(e)
		}
		sort.Strings(out)
		return out
	}

	seen := make(map[string]struct{})
	var out []string
	for _, pe := range np {
		for _, ae := range na {
			if pe.host != ae.host {
				continue
			}
			var narrowed hostAllowEntry
			switch {
			case pe.hasPort && ae.hasPort:
				if pe.port != ae.port {
					continue
				}
				narrowed = pe
			case pe.hasPort:
				narrowed = pe
			case ae.hasPort:
				narrowed = ae
			default:
				narrowed = pe
			}
			k := formatHostAllowEntry(narrowed)
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

func buildHostNarrowPolicy(perms installer.PermissionSet, adp *snapshot.ProviderAdapterView, conn *snapshot.ProviderConnectionView) egress.Policy {
	var adpHosts []string
	if adp != nil {
		adpHosts = adp.AllowedHosts
	}
	hosts := intersectAllowedHosts(perms.AllowedHosts, adpHosts)
	if conn != nil && adp != nil && len(perms.EndpointHostSuffixes) > 0 {
		if endpoint, err := url.Parse(strings.TrimSpace(conn.EndpointBaseURL)); err == nil && endpoint.Hostname() != "" {
			hostname := strings.ToLower(endpoint.Hostname())
			if endpointHostMatchesSuffix(hostname, perms.EndpointHostSuffixes) {
				// A suffix in a signed adapter manifest never becomes an egress wildcard:
				// it only lifts the manifest's fixture host when both the operator-created
				// adapter and this connection name the same exact endpoint authority.
				if exact := intersectAllowedHosts([]string{strings.ToLower(endpoint.Host)}, adpHosts); len(exact) > 0 {
					hosts = append(hosts, exact...)
					sort.Strings(hosts)
				}
			}
		}
	}

	var allowedPorts []int
	var allowPriv bool
	var allowedCIDRs []string
	if conn != nil {
		if port := endpointEffectivePort(conn.EndpointBaseURL); port > 0 {
			allowedPorts = []int{port}
		}
		allowPriv = conn.AllowPrivateIP
		allowedCIDRs = append([]string(nil), conn.AllowedCIDRs...)
	}
	if adp != nil && !perms.AllowPrivateIP {
		// If extension manifest permissions did not approve private IP egress, keep allow_private_ip false.
		allowPriv = false
	}

	return egress.Policy{
		AllowedHosts:   hosts,
		AllowedPorts:   allowedPorts,
		AllowPrivateIP: allowPriv,
		AllowedCIDRs:   allowedCIDRs,
		RequireTLS:     perms.RequireTLS,
	}
}

func endpointHostMatchesSuffix(host string, suffixes []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, suffix := range suffixes {
		if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
			return true
		}
	}
	return false
}

func mapCredentialInjections(specs []port.CredentialInjectInstruction, bindings map[string]*snapshot.ConnectionSecretBindingView) ([]broker.CredentialInjection, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if len(bindings) == 0 {
		return nil, fmt.Errorf("authenticated connection lacks required secret bindings")
	}
	out := make([]broker.CredentialInjection, 0, len(specs))
	for _, s := range specs {
		b, bound := bindings[s.SecretSlotName]
		if !bound || b == nil {
			continue
		}
		if b.InjectMode == broker.InjectModeHostCryptoSign {
			if s.TargetLocation != port.CredentialTargetLocationHostCryptoSign {
				return nil, fmt.Errorf("slot %q requires HOST_CRYPTO_SIGN binding mode", s.SecretSlotName)
			}
		}
		var loc broker.TargetLocation
		switch s.TargetLocation {
		case port.CredentialTargetLocationHeader:
			loc = broker.TargetHeader
		case port.CredentialTargetLocationQueryParam:
			loc = broker.TargetQueryParam
		case port.CredentialTargetLocationHostCryptoSign:
			loc = broker.TargetHostCryptoSign
		default:
			return nil, fmt.Errorf("unsupported credential target_location %q", s.TargetLocation)
		}
		inj := broker.CredentialInjection{
			SecretSlotName: s.SecretSlotName,
			Location:       loc,
			FieldName:      s.FieldName,
			ValuePrefix:    s.ValuePrefix,
		}
		if s.CryptoSign != nil {
			inj.CryptoSign = &broker.CryptoSignSpec{
				Algorithm:                broker.SigningAlgorithm(strings.TrimPrefix(string(s.CryptoSign.Algorithm), "SIGNING_ALGORITHM_")),
				CanonicalPayload:         append([]byte(nil), s.CryptoSign.CanonicalPayload...),
				OutputEncoding:           broker.SignatureEncoding(strings.TrimPrefix(string(s.CryptoSign.OutputEncoding), "SIGNATURE_ENCODING_")),
				AWSRegion:                s.CryptoSign.AWSRegion,
				AWSService:               s.CryptoSign.AWSService,
				SigningTimestampEpochSec: s.CryptoSign.SigningTimestampEpochSec,
				SignedHeaders:            append([]string(nil), s.CryptoSign.SignedHeaders...),
			}
		}
		out = append(out, inj)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no adapter credential slots match connection secret bindings")
	}
	return out, nil
}

func finalizeChatCompletionJSON(reqID, requestedModel string, norm port.NormalizedInferenceResponse, nowMs int64) ([]byte, error) {
	if !json.Valid(norm.NormalizedResponseJSON) {
		return nil, fmt.Errorf("invalid JSON response")
	}
	dec := json.NewDecoder(bytes.NewReader(norm.NormalizedResponseJSON))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	if id, ok := obj["id"].(string); !ok || strings.TrimSpace(id) == "" {
		obj["id"] = reqID
	}
	obj["object"] = "chat.completion"
	if _, ok := obj["created"]; !ok {
		obj["created"] = nowMs / 1000
	}
	if m, ok := obj["model"].(string); !ok || strings.TrimSpace(m) == "" {
		if strings.TrimSpace(norm.UpstreamModelID) != "" {
			obj["model"] = norm.UpstreamModelID
		} else {
			obj["model"] = requestedModel
		}
	}
	choicesRaw, hasChoices := obj["choices"].([]any)
	if !hasChoices || len(choicesRaw) == 0 {
		return nil, fmt.Errorf("missing choices array")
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

func flattenHTTPHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}

func formatUsageAccuracyHeader(acc port.UsageAccuracy) string {
	switch acc {
	case port.UsageAccuracyExact:
		return "EXACT"
	case port.UsageAccuracyUnmeteredFlagged:
		return "UNMETERED_FLAGGED"
	default:
		return "ESTIMATED"
	}
}
