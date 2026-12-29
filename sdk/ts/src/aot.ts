// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.
//
// Tier-TS-AOT entrypoint ("@tanpopo/sdk-ts/aot"): compiled ahead-of-time
// (AssemblyScript) for the hot hooks the JS-snapshot tier must not bind
// — ROUTING_STRATEGY ScoreCandidates (< 1 ms) and per-chunk
// TransformStreamChunk (DOM-17 §2.3, TENS-T03-04). The sources here are
// erasable-syntax TypeScript so they also typecheck/run under Node for
// SDK self-tests; production guests compile them with the AssemblyScript
// toolchain in the author's own CI (never on the gateway, BRULE-046).

export interface CandidateDeploymentTelemetry {
  deployment_id: string;
  connection_id: string;
  logical_model: string;
  data_region: string;
  ewma_ttft_ms: number;
  ewma_tpot_ms: number;
  inflight_streams: number;
  estimated_call_cost_pico_str: string;
  prefix_affinity_hash: number;
}

export interface ScoreCandidatesInput {
  request_id: string;
  strategy_config_json: string;
  estimated_input_tokens: number;
  max_output_tokens: number;
  request_tags?: Record<string, string>;
  governance_approved_candidates: CandidateDeploymentTelemetry[];
}

export interface ScoredCandidate {
  deployment_id: string;
  score_millipoints: number;
  rationale_code?: string;
}

export interface ScoreCandidatesOutput {
  ranked_candidates: ScoredCandidate[];
}

export interface StreamChunkInput {
  request_id: string;
  session_state?: string;
  raw_upstream_chunk?: string;
  is_eof: boolean;
}

export interface StreamChunkOutput {
  next_session_state?: string;
  normalized_sse_frames?: string[];
  stream_completed: boolean;
}

/**
 * Worked-example scorer: deterministic integer millipoint ranking by
 * ascending EWMA TTFT, then inflight streams. Authors replace this with
 * their policy; the host still enforces governance-approved candidates
 * and FAIL_OPEN_TO_CORE_SCORER on any guest fault.
 */
export function rankByLatency(input: ScoreCandidatesInput): ScoreCandidatesOutput {
  const sorted = [...input.governance_approved_candidates].sort((a, b) => {
    if (a.ewma_ttft_ms !== b.ewma_ttft_ms) return a.ewma_ttft_ms - b.ewma_ttft_ms;
    if (a.inflight_streams !== b.inflight_streams) return a.inflight_streams - b.inflight_streams;
    return a.deployment_id < b.deployment_id ? -1 : 1;
  });
  const n = sorted.length;
  return {
    ranked_candidates: sorted.map((c, i) => ({
      deployment_id: c.deployment_id,
      score_millipoints: n === 0 ? 0 : Math.round((1000 * (n - i)) / n),
      rationale_code: "ewma_ttft_rank",
    })),
  };
}

/** Pass-through chunk starter: frames are echoed as one SSE data line. */
export function echoStreamChunk(input: StreamChunkInput): StreamChunkOutput {
  return {
    next_session_state: input.session_state,
    normalized_sse_frames: input.raw_upstream_chunk ? [`data: ${input.raw_upstream_chunk}\n\n`] : [],
    stream_completed: input.is_eof,
  };
}
