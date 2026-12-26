// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/ingress/blob"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/sse"
	"github.com/nguywnben/tanpopo/internal/routing/breaker"
	"github.com/nguywnben/tanpopo/internal/routing/failover"
	"github.com/nguywnben/tanpopo/internal/routing/resolver"
	"github.com/nguywnben/tanpopo/internal/security/broker"
)

// FEAT-008 (TP-IMP-0066): specialized endpoints POST /v1/fim/completions,
// POST /v1/decisions, POST /v1/moderations. Each is capability-gated
// (fim_completion / structured_decisions / moderation) and priced-or-attested
// before egress; FIM bodies are forwarded to the adapter modality verbatim
// and are never rewritten into chat prompts (AC-008-03). Adapters whose
// TransformRequest silently targets a chat-completions URL (Tier-1
// declarative default) are rejected pre-egress with capability_unsupported
// so the no-rewrite invariant holds for every adapter tier.

type specializedReject struct {
	status  int
	code    string
	message string
}

type fimIngressRequest struct {
	Model  string
	Stream bool
}

type decisionsIngressRequest struct {
	Model string
}

type moderationsIngressRequest struct {
	Model string
}

func parseFIMRequest(raw []byte) (*fimIngressRequest, *specializedReject) {
	obj, err := blob.DecodeStrictJSONObject(raw)
	if err != nil {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Malformed JSON request body."}
	}
	req := &fimIngressRequest{}
	model, ok := obj["model"].(string)
	if !ok || strings.TrimSpace(model) == "" {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'model' is required and must be a non-empty string."}
	}
	req.Model = strings.TrimSpace(model)
	prompt, present := obj["prompt"]
	if !present || !validFIMTextOrTokens(prompt) {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'prompt' is required (string or token array) for /v1/fim/completions."}
	}
	if suffix, present := obj["suffix"]; present && suffix != nil && !validFIMTextOrTokens(suffix) {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'suffix' must be a string or token array when present."}
	}
	if stop, present := obj["stop"]; present && stop != nil {
		switch v := stop.(type) {
		case string:
		case []any:
			for _, elem := range v {
				if _, ok := elem.(string); !ok {
					return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'stop' must be a string or array of strings."}
				}
			}
		default:
			return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'stop' must be a string or array of strings."}
		}
	}
	if v, present := obj["max_tokens"]; present && v != nil {
		num, ok := v.(json.Number)
		if !ok {
			return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'max_tokens' must be a positive integer."}
		}
		iv, err := num.Int64()
		if err != nil || iv <= 0 {
			return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'max_tokens' must be a positive integer."}
		}
	}
	if v, present := obj["stream"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'stream' must be a boolean."}
		}
		req.Stream = b
	}
	return req, nil
}

func validFIMTextOrTokens(v any) bool {
	switch value := v.(type) {
	case string:
		return len(value) > 0
	case []any:
		return len(value) > 0
	default:
		return false
	}
}

func parseDecisionsRequest(raw []byte) (*decisionsIngressRequest, *specializedReject) {
	obj, err := blob.DecodeStrictJSONObject(raw)
	if err != nil {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Malformed JSON request body."}
	}
	model, ok := obj["model"].(string)
	if !ok || strings.TrimSpace(model) == "" {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'model' is required and must be a non-empty string."}
	}
	input, present := obj["input"]
	if !present || !validDecisionsInput(input) {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'input' is required (non-empty string or array) for /v1/decisions."}
	}
	options, present := obj["options"]
	if !present {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_decision_options", "Field 'options' is required with 1..64 entries for /v1/decisions."}
	}
	arr, ok := options.([]any)
	if !ok || len(arr) < 1 || len(arr) > 64 {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_decision_options", "Field 'options' must contain between 1 and 64 entries."}
	}
	if v, present := obj["calibration_temp"]; present && v != nil {
		if _, ok := v.(json.Number); !ok {
			return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'calibration_temp' must be a number when present."}
		}
	}
	return &decisionsIngressRequest{Model: strings.TrimSpace(model)}, nil
}

func validDecisionsInput(v any) bool {
	switch value := v.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case []any:
		return len(value) > 0
	default:
		return false
	}
}

func parseModerationsRequest(raw []byte) (*moderationsIngressRequest, *specializedReject) {
	obj, err := blob.DecodeStrictJSONObject(raw)
	if err != nil {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Malformed JSON request body."}
	}
	model, ok := obj["model"].(string)
	if !ok || strings.TrimSpace(model) == "" {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'model' is required and must be a non-empty string."}
	}
	input, present := obj["input"]
	if !present || !validModerationsInput(input) {
		return nil, &specializedReject{http.StatusBadRequest, "invalid_request_error", "Field 'input' is required (text or non-empty array) for /v1/moderations."}
	}
	return &moderationsIngressRequest{Model: strings.TrimSpace(model)}, nil
}

func (s *Server) handleFIMCompletions(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/fim/completions")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST is required on /v1/fim/completions.", false)
		return
	}
	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/fim/completions")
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
	req, reject := parseFIMRequest(rawBody)
	if reject != nil {
		writeCanonicalError(w, meta.RequestID, reject.status, reject.code, "invalid_request_error", reject.message, false)
		return
	}
	s.executeSpecialized(w, r, "/v1/fim/completions", "fim_completion", req.Model, req.Stream, rawBody, streamCtx, match, meta)
}

func (s *Server) handleDecisions(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/decisions")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST is required on /v1/decisions.", false)
		return
	}
	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/decisions")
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
	req, reject := parseDecisionsRequest(rawBody)
	if reject != nil {
		writeCanonicalError(w, meta.RequestID, reject.status, reject.code, "invalid_request_error", reject.message, false)
		return
	}
	s.executeSpecialized(w, r, "/v1/decisions", "structured_decisions", req.Model, false, rawBody, streamCtx, match, meta)
}

func (s *Server) handleModerations(w http.ResponseWriter, r *http.Request) {
	telemetryFromContext(r.Context()).setRoutePattern("/v1/moderations")
	meta := ingressFromContext(r.Context())
	if r.Method != http.MethodPost {
		writeCanonicalError(w, meta.RequestID, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "POST is required on /v1/moderations.", false)
		return
	}
	streamCtx, cancelStream, match, handleID, ok := s.authenticateProviderRequest(w, r, meta.RequestID, "/v1/moderations")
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
	req, reject := parseModerationsRequest(rawBody)
	if reject != nil {
		writeCanonicalError(w, meta.RequestID, reject.status, reject.code, "invalid_request_error", reject.message, false)
		return
	}
	s.executeSpecialized(w, r, "/v1/moderations", "moderation", req.Model, false, rawBody, streamCtx, match, meta)
}

// executeSpecialized runs the shared FEAT-008 pipeline: capability pre-check
// (spec code capability_unsupported), pre-admission policy + guardrails,
// idempotency/rate admission, capability-aware routing, pricing gate
// (422 model_pricing_unconfigured unless priced or zero-attested), then
// failover dispatch. Pre-admission evaluation carries the same pre-egress
// secret-scan guardrail hooks as every other Data Plane endpoint.
func (s *Server) executeSpecialized(w http.ResponseWriter, r *http.Request, routePath, capability, modelSlug string, stream bool, rawBody []byte, streamCtx context.Context, match snapshot.KeyMatchResult, meta ingressContext) {
	// TP-IMP-0077 (QA F3): FIM/decisions/moderations inputs are
	// free-text provider egress; guard before capability/admission.
	if !s.enforceGuardrailAllStrings(w, r, meta.RequestID, match.Key, rawBody) {
		return
	}
	if !s.specializedCapabilityPrecheck(w, meta.RequestID, match, modelSlug, capability) {
		return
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
		claim, rejected := s.beginIdempotency(w, r, meta.RequestID, match.Key, routePath, rawBody)
		if rejected {
			return
		}
		idemClaim = claim
		if idemClaim != nil {
			defer idemClaim.AbortOrMarkIndeterminate(context.Background())
		}
		lease, admitted := s.acquirePostIdempotencyTPM(w, r, meta.RequestID, match, preAdm)
		if !admitted {
			return
		}
		admLease = lease
	} else {
		lease, admitted := s.acquireRateLimits(w, r, meta.RequestID, match, preAdm, stream)
		if !admitted {
			return
		}
		admLease = lease
	}
	defer admLease.Release()

	candidates, ok := s.resolveTargetsWithPolicy(r.Context(), w, meta.RequestID, match, preAdm, modelSlug, []string{capability})
	if !ok {
		return
	}
	candidates, priced := specializedPricingGate(candidates)
	if !priced {
		writeCanonicalError(w, meta.RequestID, http.StatusUnprocessableEntity, "model_pricing_unconfigured", "invalid_request_error", fmt.Sprintf("Model %q has no configured pricing and no explicit zero-rate attestation.", modelSlug), false)
		return
	}
	budgetSess := s.newRequestBudgetSession(r.Context(), match.Key, meta.RequestID, modelSlug, rawBody, preAdm, nil)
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
		return s.executeSpecializedHop(hopW, r.Context(), hopCtx, streamCtx, meta, routePath, capability, match.Key, cand.Target, rawBody, modelSlug, stream, idemClaim, admLease, budgetSess)
	})
}

// specializedCapabilityPrecheck fails closed with the FEAT-008 spec code
// (400 capability_unsupported) when no candidate deployment for the model
// advertises the capability. Unknown models defer to resolver errors.
func (s *Server) specializedCapabilityPrecheck(w http.ResponseWriter, reqID string, match snapshot.KeyMatchResult, modelSlug, capability string) bool {
	snap := s.snapshots.Current()
	if snap == nil || match.Key == nil {
		return true
	}
	targets := snap.ListCandidateTargets(match.Key.OrgID, modelSlug)
	if len(targets) == 0 {
		return true
	}
	requireTested := match.Config != nil && match.Config.RequireTestedCaps
	for _, target := range targets {
		if snapshot.DeploymentSupportsCapability(target, requireTested, capability) {
			return true
		}
	}
	writeCanonicalError(w, reqID, http.StatusBadRequest, "capability_unsupported", "invalid_request_error", fmt.Sprintf("Model %q does not support required capability %q.", modelSlug, capability), false)
	return false
}

// specializedPricingGate (BR-008-02) keeps only priced or explicitly
// zero-attested candidates and normalizes attested clones so settlement
// records SETTLED_ACTUAL at 0 picos (EXACT header) with no unmetered alert.
// ok=false means every candidate is unpriced -> caller fails 422 pre-egress.
func specializedPricingGate(candidates []*resolver.RankedTarget) ([]*resolver.RankedTarget, bool) {
	filtered := make([]*resolver.RankedTarget, 0, len(candidates))
	for _, cand := range candidates {
		if cand == nil || cand.Target == nil {
			continue
		}
		rate := rateCardForTarget(cand.Target)
		attested := deploymentZeroAttested(cand.Target)
		if !rate.HasConfiguredRates() && !attested {
			continue
		}
		if attested && !rate.HasNumericRates() {
			normalizeZeroAttestedTarget(cand.Target)
		}
		filtered = append(filtered, cand)
	}
	if len(filtered) == 0 {
		return nil, false
	}
	return filtered, true
}

// deploymentZeroAttested reports an explicit zero-cost attestation visible to
// ingress: SELF_HOSTED_INFRA + self_hosted_zero_rate pricing, or a
// commercial_zero_rate / self_hosted_zero_cost flag or zero_cost_posture
// recorded in pricing_nano_usd_json (BR-017-02 postures).
func deploymentZeroAttested(target *snapshot.ResolvedTarget) bool {
	if target == nil || target.Deployment == nil {
		return false
	}
	billingMode := ""
	if target.Connection != nil {
		billingMode = target.Connection.BillingMode
	}
	if target.Deployment.Pricing.SelfHostedZeroRate && strings.EqualFold(strings.TrimSpace(billingMode), "SELF_HOSTED_INFRA") {
		return true
	}
	raw := strings.TrimSpace(target.Deployment.PricingJSON)
	if raw == "" {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return false
	}
	if v, ok := obj["commercial_zero_rate"].(bool); ok && v {
		return true
	}
	if v, ok := obj["self_hosted_zero_cost"].(bool); ok && v {
		return true
	}
	if v, ok := obj["zero_cost_posture"].(string); ok {
		switch strings.ToUpper(strings.TrimSpace(v)) {
		case "COMMERCIAL_ZERO_RATE", "SELF_HOSTED_ZERO_COST":
			return true
		}
	}
	return false
}

// normalizeZeroAttestedTarget rewrites the (cloned) target so the legacy
// RateCard settles EXACT 0 instead of UNMETERED_FLAGGED for attested zeros.
func normalizeZeroAttestedTarget(target *snapshot.ResolvedTarget) {
	if target == nil || target.Deployment == nil {
		return
	}
	target.Deployment.Pricing.SelfHostedZeroRate = true
	if target.Connection != nil {
		target.Connection.BillingMode = "SELF_HOSTED_INFRA"
	}
}

func validModerationsInput(v any) bool {
	switch value := v.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case []any:
		if len(value) == 0 {
			return false
		}
		for _, elem := range value {
			switch elem.(type) {
			case string:
				if strings.TrimSpace(elem.(string)) == "" {
					return false
				}
			case map[string]any:
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (s *Server) executeSpecializedHop(
	w http.ResponseWriter,
	clientCtx, hopCtx, streamCtx context.Context,
	meta ingressContext,
	routePath, capability string,
	key *snapshot.VirtualKeyView,
	target *snapshot.ResolvedTarget,
	rawBody []byte,
	modelSlug string,
	stream bool,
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
	cachedRT, rtErr := s.getOrLoadAdapterRuntime(hopCtx, target)
	if rtErr != nil {
		if errors.Is(rtErr, context.Canceled) {
			return s.classifyBrokerAttemptError(w, clientCtx, hopCtx, meta.RequestID, rtErr, true)
		}
		return classifyRuntimeLoadAttemptError(w, s, meta.RequestID, rtErr)
	}
	defer cachedRT.release()

	offloadRes, offloadErr := blob.OffloadEndpointMultimodalRequest(
		hopCtx, meta.RequestID, rawBody, target.Deployment.UpstreamModelName, false,
		s.maxReqBodyBytes, s.remoteMediaPolicy, "none",
	)
	if offloadErr != nil {
		return failover.AttemptResult{
			Succeeded: false, Retryable: false, Outcome: breaker.OutcomeCallerError,
			HTTPStatus: http.StatusBadRequest,
			FlushFinal: func() { s.writeBlobError(w, meta.RequestID, offloadErr) },
		}
	}
	defer offloadRes.Scrub()

	_, egressReq, constraint, err := s.transformAndBuildEgress(
		hopCtx, meta, key, target, cachedRT,
		offloadRes.NormalizedJSON, offloadRes.BlobRefs, offloadRes.HostBlobs, capability,
	)
	if err != nil {
		return s.classifyPreparedAttemptError(w, clientCtx, hopCtx, meta.RequestID, err)
	}
	defer clear(egressReq.BodyBytes)

	// AC-008-03 no-rewrite invariant: an adapter that maps a specialized
	// modality onto a chat-completions URL would silently downgrade the call;
	// reject pre-egress (broker never dialed) with capability_unsupported.
	if specializedTargetLooksLikeChat(egressReq.TargetURL) {
		return failover.AttemptResult{
			Succeeded: false, Retryable: false, Outcome: breaker.OutcomeCallerError,
			HTTPStatus: http.StatusBadRequest,
			FlushFinal: func() {
				writeCanonicalError(w, meta.RequestID, http.StatusBadRequest, "capability_unsupported", "invalid_request_error", fmt.Sprintf("Deployment %q does not support specialized modality %q without chat rewriting.", target.Deployment.ID, capability), false)
			},
		}
	}

	if stream {
		return s.executeStreamingSpecializedAttempt(w, clientCtx, streamCtx, meta.RequestID, cachedRT.rt, egressReq, constraint, target, modelSlug, routePath, idemClaim, admLease, budgetSess)
	}
	return s.executeSyncSpecializedAttempt(w, clientCtx, hopCtx, meta.RequestID, cachedRT.rt, egressReq, constraint, target, modelSlug, routePath, capability, idemClaim, admLease, budgetSess)
}

func specializedTargetLooksLikeChat(targetURL string) bool {
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.Contains(p, "/chat/completions") || strings.HasSuffix(p, "chat/completions")
}

func (s *Server) executeSyncSpecializedAttempt(
	w http.ResponseWriter,
	clientCtx, ctx context.Context,
	reqID string,
	rt port.ProviderRuntime,
	egressReq broker.EgressRequest,
	constraint broker.HostEgressConstraint,
	target *snapshot.ResolvedTarget,
	modelSlug, routePath, capability string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
) failover.AttemptResult {
	upResp, err := s.executeBrokerSync(ctx, egressReq, constraint, target, modelSlug)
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
	normResp, err := s.transformResponseWithStage(ctx, rt, port.TransformResponseInput{
		RequestID:        reqID,
		HTTPStatus:       int32(upResp.StatusCode),
		SanitizedHeaders: flattenHTTPHeaders(upResp.SanitizedHeaders),
		RawResponseBody:  upResp.Body,
		Modality:         strings.ToUpper(capability),
	}, target)
	if err != nil {
		return s.classifyTransformResponseError(w, clientCtx, ctx, reqID, err, "Upstream provider returned an invalid specialized response.")
	}
	finalBody, err := finalizeSpecializedJSON(routePath, modelSlug, normResp)
	if err != nil {
		return failover.AttemptResult{
			Succeeded: false, Retryable: true, Outcome: breaker.OutcomeSystemFault,
			HTTPStatus: http.StatusBadGateway,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusBadGateway, "upstream_malformed_response", "upstream_error", "Normalized specialized payload failed schema validation.", false)
			},
		}
	}
	headerUsage, serr := budgetSess.settleSync(ctx, target, modelSlug, normResp.Usage, finalBody)
	if serr != nil {
		budgetSess.releaseIfUnsettled()
		return failover.AttemptResult{
			Succeeded: false, Retryable: false, Outcome: breaker.OutcomeCallerError,
			HTTPStatus: http.StatusServiceUnavailable,
			FlushFinal: func() {
				writeCanonicalError(w, reqID, http.StatusServiceUnavailable, "budget_ledger_unavailable", "api_error", "Budget ledger settlement failed; failing closed to prevent unbilled response delivery.", false)
			},
		}
	}
	if headerUsage != nil {
		s.reconcileAdmissionUsage(admLease, headerUsage)
		s.recordSettledUsageTelemetry(ctx, modelSlug, headerUsage)
		if s.usageObserver != nil {
			s.usageObserver(UsageRecord{RequestID: reqID, Route: routePath, Model: modelSlug, Stream: false, Usage: headerUsage})
		}
	}
	writeSettledJSONResponse(w, ctx, reqID, headerUsage, finalBody, idemClaim)
	return failover.AttemptResult{Succeeded: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: http.StatusOK}
}

func (s *Server) executeStreamingSpecializedAttempt(
	w http.ResponseWriter,
	clientCtx, streamCtx context.Context,
	reqID string,
	rt port.ProviderRuntime,
	egressReq broker.EgressRequest,
	constraint broker.HostEgressConstraint,
	target *snapshot.ResolvedTarget,
	modelSlug, routePath string,
	idemClaim *idempotency.Claim,
	admLease *admissionLease,
	budgetSess *requestBudgetSession,
) failover.AttemptResult {
	reqTel := telemetryFromContext(streamCtx)
	adpID, region, extTier := targetTelemetryLabels(target)
	eCtx, endEgressStage := reqTel.startStage(streamCtx, "Egress",
		attribute.String("adapter_id", adpID),
		attribute.String("logical_model", modelSlug),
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
			s.telemetry.Metrics.RecordUpstreamCall(adpID, modelSlug, region, http.StatusBadGateway, "total", dur)
		}
		endEgressStage("error", "", err)
		return s.classifyBrokerAttemptError(w, clientCtx, streamCtx, reqID, err, false)
	}
	defer func() { _ = upStream.Body.Close() }()
	if upStream.StatusCode < 200 || upStream.StatusCode >= 300 {
		if idemClaim != nil && upStream.StatusCode >= 500 {
			idemClaim.MarkDispatched()
		}
		errBody, _ := io.ReadAll(io.LimitReader(upStream.Body, 1<<20))
		dur := time.Since(egressStart)
		reqTel.addUpstreamDuration(dur)
		if s.telemetry != nil && s.telemetry.Metrics != nil {
			s.telemetry.Metrics.RecordUpstreamCall(adpID, modelSlug, region, upStream.StatusCode, "total", dur)
		}
		endEgressStage("upstream_error", "", nil)
		return s.makeNormalizedUpstreamAttemptError(streamCtx, w, reqID, rt, upStream.StatusCode, upStream.SanitizedHeaders, errBody)
	}
	if idemClaim != nil {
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
		onChunkRelayed = func(relayDuration time.Duration) { tel.Metrics.RecordSSEChunkRelay(extTier, relayDuration) }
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
				s.telemetry.Metrics.RecordUpstreamCall(adpID, modelSlug, region, upStream.StatusCode, "ttft", ttft)
			}
			budgetSess.markStreaming(streamCtx)
		},
	})
	totalDur := time.Since(egressStart)
	reqTel.addUpstreamDuration(totalDur)
	if s.telemetry != nil && s.telemetry.Metrics != nil {
		s.telemetry.Metrics.RecordUpstreamCall(adpID, modelSlug, region, upStream.StatusCode, "total", totalDur)
	}
	stageStatus := "ok"
	if pumpErr != nil {
		stageStatus = "error"
	}
	endEgressStage(stageStatus, "", pumpErr)
	observedUsage := pumpRes.Usage
	if pumpRes.StreamStarted {
		settledUsage, serr := budgetSess.settleStream(streamCtx, target, modelSlug, pumpRes, pumpErr)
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
		s.recordSettledUsageTelemetry(streamCtx, modelSlug, observedUsage)
	}
	if s.usageObserver != nil && observedUsage != nil {
		s.usageObserver(UsageRecord{RequestID: reqID, Route: routePath, Model: modelSlug, Stream: true, Usage: observedUsage})
	}
	if pumpErr != nil {
		if pumpRes.StreamStarted {
			// TP-IMP-0070/FEAT-036: zero-drop drain fence — emit the
			// abort frame exactly once, never a [DONE] after it.
			if s.closed.Load() {
				writeServerDrainingAbortFrame(w, reqID)
				return failover.AttemptResult{
					Succeeded: false, StreamStarted: true, Retryable: false,
					Outcome:    breaker.OutcomeClientCanceled,
					HTTPStatus: upStream.StatusCode,
				}
			}
			if ec, ok := w.(interface{ SetCanonicalErrorCode(string) }); ok {
				ec.SetCanonicalErrorCode("mid_stream_abort")
			}
			return failover.AttemptResult{
				Succeeded: false, StreamStarted: true, Retryable: false,
				Outcome:    classifyMidStreamPumpOutcome(clientCtx, streamCtx, pumpRes, pumpErr),
				HTTPStatus: upStream.StatusCode,
			}
		}
		return s.classifyPreStreamPumpAttemptError(w, clientCtx, streamCtx, reqID, pumpErr)
	}
	if idemClaim != nil {
		idemClaim.CompleteStream(context.Background())
	}
	return failover.AttemptResult{Succeeded: true, StreamStarted: true, Outcome: breaker.OutcomeSuccess, HTTPStatus: upStream.StatusCode}
}

// finalizeSpecializedJSON validates the adapter-normalized payload host-side:
// it must be a JSON object, must not be a chat.completion downgrade, and
// moderations results (when present) must be an array.
func finalizeSpecializedJSON(routePath, requestedModel string, norm port.NormalizedInferenceResponse) ([]byte, error) {
	if !json.Valid(norm.NormalizedResponseJSON) {
		return nil, fmt.Errorf("invalid JSON response")
	}
	dec := json.NewDecoder(strings.NewReader(string(norm.NormalizedResponseJSON)))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	if objType, _ := obj["object"].(string); objType == "chat.completion" {
		return nil, fmt.Errorf("adapter normalized specialized response as chat.completion")
	}
	if routePath == "/v1/moderations" {
		if results, present := obj["results"]; present && results != nil {
			if _, ok := results.([]any); !ok {
				return nil, fmt.Errorf("moderations results must be an array")
			}
		}
	}
	if m, ok := obj["model"].(string); !ok || strings.TrimSpace(m) == "" {
		if strings.TrimSpace(norm.UpstreamModelID) != "" {
			obj["model"] = norm.UpstreamModelID
		} else {
			obj["model"] = requestedModel
		}
	}
	if norm.Usage != nil {
		isZeroUnmetered := norm.Usage.Accuracy == port.UsageAccuracyUnmeteredFlagged &&
			norm.Usage.InputTokens == 0 && norm.Usage.OutputTokens == 0
		if !isZeroUnmetered {
			obj["usage"] = map[string]any{
				"prompt_tokens": norm.Usage.InputTokens,
				"total_tokens":  norm.Usage.InputTokens + norm.Usage.OutputTokens,
			}
		}
	}
	return json.Marshal(obj)
}
