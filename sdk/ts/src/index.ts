// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.
//
// @tanpopo/sdk-ts — official TypeScript guest SDK (FEAT-102, TP-IMP-0086).
// Dual-tier: this entrypoint targets Tier-TS-JSSnapshot (pre-initialized
// QuickJS-ng Wasm bytecode snapshot, <= 16 MiB arena, 0 runtime eval).
// Hot chunk hooks (ROUTING_STRATEGY / TransformStreamChunk) must use the
// "@tanpopo/sdk-ts/aot" entrypoint instead; `tanpopo plugin validate`
// rejects JS-snapshot manifests binding them. Zero imports: guests get
// no ambient socket, filesystem, or process authority, and secret slots
// are referenced by name only (raw values never enter guest memory).

export const SDK_VERSION = "1.1.0";
export const ABI_VERSION = "1.1";

export const CATEGORIES = [
  "PROVIDER_ADAPTER",
  "AUTH_PROVIDER",
  "ROUTING_STRATEGY",
  "GUARDRAIL_PROCESSOR",
  "CACHE_STRATEGY",
  "CONTEXT_TRANSFORMER",
  "TELEMETRY_EXPORTER",
  "NOTIFICATION_SINK",
  "CATALOG_FEED",
  "TOOL_CONNECTOR",
  "AGENT_MIDDLEWARE",
  "SOLUTION_PACK",
] as const;

export const HOT_CHUNK_OPS = ["score_candidates", "transform_stream_chunk"] as const;

export interface BlobRef {
  blob_id: string;
  uri: string;
  mime_type: string;
  byte_length: number;
  sha256_hex: string;
}

export interface HostCryptoSignSpec {
  algorithm: string;
  canonical_payload?: string;
  output_encoding: string;
  aws_region?: string;
  aws_service?: string;
  signing_timestamp_epoch_sec?: number;
  signed_headers?: string[];
}

export interface CredentialInjectInstruction {
  secret_slot_name: string;
  target_location: string;
  field_name: string;
  value_prefix?: string;
  crypto_sign?: HostCryptoSignSpec;
}

export interface UpstreamHttpSpec {
  method: string;
  target_url: string;
  safe_headers?: Record<string, string>;
  body_bytes?: string;
  outbound_blob_splices?: BlobRef[];
  credential_injections?: CredentialInjectInstruction[];
  timeout_override_ms?: number;
}

export interface MediaUsage {
  audio_input_millis?: number;
  audio_output_millis?: number;
  video_duration_millis?: number;
  tts_utf8_chars?: number;
  search_grounding_queries?: number;
  raw_cost_override_pico_str?: string;
  image_count?: number;
  image_pixels?: number;
  document_pages?: number;
  rerank_search_units?: number;
}

export interface NormalizedUsage {
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  reasoning_tokens: number;
  accuracy: string;
  media_usage?: MediaUsage;
}

export interface TransformRequestInput {
  request_id: string;
  config_json: string;
  normalized_request_json?: string;
  blob_refs?: BlobRef[];
  secret_slot_refs?: Record<string, string>;
}

export interface GuardrailInput {
  request_id: string;
  stage: string;
  payload_json?: string;
}

export interface GuardrailVerdict {
  allowed: boolean;
  violation_code?: string;
  redacted_payload_json?: string;
  sanitized_reason?: string;
}

/** A vault secret slot referenced by name only (no value field exists). */
export interface HostSecretRef {
  readonly slot_name: string;
}

export function secretRef(slotName: string): HostSecretRef {
  if (slotName.trim() === "") {
    throw new Error("secret slot name is required");
  }
  return Object.freeze({ slot_name: slotName });
}

const HTTP_TOKEN_RE = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
const FRAMING_HEADERS = new Set([
  "host",
  "connection",
  "transfer-encoding",
  "te",
  "trailer",
  "upgrade",
  "content-length",
  "keep-alive",
  "proxy-connection",
  "proxy-authorization",
]);

function assertHeaderField(fieldName: string): void {
  const lower = fieldName.toLowerCase();
  if (lower === "cookie" || lower === "set-cookie") {
    throw new Error(`header "${fieldName}" is forbidden by DEC-004`);
  }
  // SEC-0086-L3: mirror the Go/host token + framing-header rules.
  if (!HTTP_TOKEN_RE.test(fieldName) || FRAMING_HEADERS.has(lower)) {
    throw new Error(`invalid or prohibited HTTP header field_name "${fieldName}"`);
  }
}

export function headerInjection(
  ref: HostSecretRef,
  fieldName: string,
  valuePrefix: string,
): CredentialInjectInstruction {
  assertHeaderField(fieldName);
  return {
    secret_slot_name: ref.slot_name,
    target_location: "CREDENTIAL_TARGET_LOCATION_HEADER",
    field_name: fieldName,
    value_prefix: valuePrefix,
  };
}

export function cryptoSignInjection(
  ref: HostSecretRef,
  fieldName: string,
  spec: HostCryptoSignSpec,
): CredentialInjectInstruction {
  assertHeaderField(fieldName);
  return {
    secret_slot_name: ref.slot_name,
    target_location: "CREDENTIAL_TARGET_LOCATION_HOST_CRYPTO_SIGN",
    field_name: fieldName,
    crypto_sign: spec,
  };
}

export type OpHandler = (input: unknown) => unknown;
export type HandlerTable = Partial<Record<string, OpHandler>>;

/**
 * Dispatches one canonical envelope payload (bare input JSON for a
 * dedicated export, or {"op": "...", "input": {...}} for the shared
 * "transform" export) to the registered handler. Unknown operations
 * fail closed.
 */
export function handleEnvelope(
  handlers: HandlerTable,
  op: string,
  payloadJson: string,
): string {
  let payload: unknown = payloadJson === "" ? {} : JSON.parse(payloadJson);
  if (
    typeof payload === "object" &&
    payload !== null &&
    "op" in payload &&
    "input" in payload
  ) {
    const env = payload as { op: string; input: unknown };
    op = env.op;
    payload = env.input;
  }
  const handler = handlers[op];
  if (handler === undefined) {
    throw new Error(`unsupported operation: ${op}`);
  }
  return JSON.stringify(handler(payload));
}
