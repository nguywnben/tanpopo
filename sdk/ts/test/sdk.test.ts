import assert from "node:assert/strict";
import { describe, test } from "node:test";

import {
  ABI_VERSION,
  CATEGORIES,
  HOT_CHUNK_OPS,
  handleEnvelope,
  headerInjection,
  secretRef,
  type TransformRequestInput,
} from "../src/index.js";
import { rankByLatency } from "../src/aot.js";

describe("@tanpopo/sdk-ts", () => {
  test("exports canonical categories and ABI", () => {
    assert.equal(ABI_VERSION, "1.1");
    assert.equal(CATEGORIES.length, 12);
    assert.ok(HOT_CHUNK_OPS.includes("transform_stream_chunk"));
  });

  test("secretRef carries a slot name only, never a value", () => {
    const ref = secretRef("api_key");
    assert.deepEqual(Object.keys(ref), ["slot_name"]);
    assert.equal(ref.slot_name, "api_key");
    assert.ok(Object.isFrozen(ref));
  });

  test("headerInjection rejects Cookie (DEC-004)", () => {
    assert.throws(() => headerInjection(secretRef("api_key"), "Cookie", ""), /DEC-004/);
    assert.throws(() => headerInjection(secretRef("api_key"), "Host", ""), /prohibited/);
    assert.throws(() => headerInjection(secretRef("api_key"), "Bad Header", ""), /prohibited/);
    const inj = headerInjection(secretRef("api_key"), "Authorization", "Bearer ");
    assert.equal(inj.secret_slot_name, "api_key");
    assert.equal(inj.value_prefix, "Bearer ");
  });

  test("handleEnvelope dispatches bare and envelope payloads", () => {
    const handlers = {
      transform_request: (input: unknown) => {
        const req = input as TransformRequestInput;
        return { method: "POST", target_url: "https://api.example.com/v1/chat", body: req.normalized_request_json };
      },
    };
    const bare = handleEnvelope(handlers, "transform_request", JSON.stringify({ request_id: "r1", normalized_request_json: "{}" }));
    assert.match(bare, /api\.example\.com/);
    const env = handleEnvelope(handlers, "transform", JSON.stringify({ op: "transform_request", input: { request_id: "r2", normalized_request_json: "{}" } }));
    assert.match(env, /api\.example\.com/);
    assert.throws(() => handleEnvelope(handlers, "nope", "{}"), /unsupported operation/);
  });

  test("AOT rankByLatency is deterministic integer millipoints", () => {
    const out = rankByLatency({
      request_id: "r",
      strategy_config_json: "{}",
      estimated_input_tokens: 10,
      max_output_tokens: 5,
      governance_approved_candidates: [
        { deployment_id: "b", connection_id: "c2", logical_model: "m", data_region: "eu", ewma_ttft_ms: 50, ewma_tpot_ms: 1, inflight_streams: 0, estimated_call_cost_pico_str: "1", prefix_affinity_hash: 2 },
        { deployment_id: "a", connection_id: "c1", logical_model: "m", data_region: "eu", ewma_ttft_ms: 10, ewma_tpot_ms: 1, inflight_streams: 0, estimated_call_cost_pico_str: "1", prefix_affinity_hash: 1 },
      ],
    });
    assert.equal(out.ranked_candidates[0]?.deployment_id, "a");
    assert.equal(out.ranked_candidates[0]?.score_millipoints, 1000);
    assert.equal(out.ranked_candidates[1]?.score_millipoints, 500);
  });
});
