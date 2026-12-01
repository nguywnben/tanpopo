# `SPIKE-T03-07` — Dated Primary-Source Protocol & Provider Capability Verification (`2026-11-28`)

- **Spike ID:** `SPIKE-T03-07`
- **Verification Date:** `2026-11-28`
- **Evaluated Decisions & Rules:** [`ADR-CAND-23`](../12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md), [`ADR-CAND-26A`](../12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md), `DEC-CAND-05=A`, `07=B`, `BRULE-001, 008, 038, 040`
- **Epistemic Classification:** **`[PRIMARY_SOURCE_SPEC_VERIFIED]`** / **`[VENDOR_CLAIM]`** *(Grounded in dated official protocol specifications and provider API reference documentation inspected `2026-11-28`. Zero live paid external network calls were made to OpenAI, Google Gemini, AWS Bedrock, or Anthropic endpoints during `TEEP-03`; live wire cassette recording/verification against upstream provider accounts remains **`[UNVERIFIED]`** until post-`TEEP-05` provider adapter conformance testing.)*

---

## 1. Model Context Protocol (`MCP`) Specification Verification (`2026-11-28`)

- **Primary Sources Inspected (`2026-11-28`):**
  - `https://modelcontextprotocol.io/specification/versioning`
  - `https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http`
  - `https://modelcontextprotocol.io/specification/2026-07-28/changelog`
- **Verified Findings (`[VENDOR_CLAIM]` / Normative Protocol Spec):**
  1. **Released Protocol Revisions (`5`):** `2024-11-05` (`HTTP+SSE` formally **`Deprecated`** under `SEP-2596`), `2025-03-26`, `2025-06-18`, `2025-11-25`, and current **`2026-07-28`**.
  2. **Stateless Streamable HTTP (`2026-07-28`):** Eliminates stateful `initialize`, `GET` server-stream, and `Mcp-Session-Id` in favor of stateless `POST`-only requests carrying mandatory `MCP-Protocol-Version: 2026-07-28`, `Mcp-Method` (`e.g., tools/call`), `Mcp-Name` (`RFC 2047` `=?base64?...?=` when non-ASCII), and `Mcp-Param-{Name}` (`x-mcp-header` tool args).
  3. **Mandatory Anti-Smuggling & Origin Guards:** Servers/gateways **MUST** verify `Mcp-Method`, `Mcp-Name`, and `Mcp-Param-*` headers match the JSON-RPC body byte-for-byte, rejecting mismatches with **`HTTP 400` + JSON-RPC error `-32020` (`HeaderMismatch`)**, and **MUST** validate `Origin` on browser/CORS requests (`HTTP 403`).
  4. **Multi-Roundtrip Tool Requests (`MRTR`, `SEP-2322`) & Subscriptions:** Replaces session-bound server-to-client requests with `InputRequiredResult` (`elicitation`/`sampling` roundtrips) and dedicated `POST` `subscriptions/listen` (`X-Accel-Buffering: no`).
  5. **Architectural Consequence:** Tanpopo's MCP Hub (`DOC-08`) implements a **Dual-Stack `2025-03-26/2025-11-25` (pooled stateful sessions) + `2026-07-28` (stateless header-validated `POST`)** gateway, eliminating RC9's `4`-HTTP-call-per-`tools/call` bottleneck (`upstream_client.go:124-167`).

---

## 2. Linux Foundation Agent2Agent (`A2A`) Standard Verification (`2026-11-28`)

- **Primary Sources Inspected (`2026-11-28`):**
  - `https://github.com/a2aproject/A2A/blob/main/docs/whats-new-v1.md`
  - `https://a2a-protocol.org/latest/specification/`
- **Verified Findings (Official LF `A2A v1.0.0` GA Specification):**
  1. **Discovery & Signed Agent Cards:** Served at **`/.well-known/agent-card.json`** (replacing RC9's `/.well-known/agent.json`) with `supportedInterfaces[]` (`url`, `protocolBinding`: `"JSONRPC" | "HTTP+JSON" | "GRPC"`, `protocolVersion: "1.0"`, optional `tenant`), `capabilities.extendedAgentCard`, and `RFC 8785 JCS` + `RFC 7515 JWS` `signatures[]`.
  2. **Normative HTTP+JSON Paths (No `/v1` Prefix; Replaces RC9 `/a2a/tasks`):** `POST /message:send`, `POST /message:stream`, `GET /tasks/{id}`, `GET /tasks` (`pageSize`/`pageToken` cursor pagination), `POST /tasks/{id}:cancel`, `POST /tasks/{id}:subscribe`, `GET /extendedAgentCard`, and `/tasks/{id}/pushNotificationConfigs` (plus `/{tenant}/...` multi-tenant path variants).
  3. **Wire Schema Breaking Changes vs `v0.x` / RC9:** Unified `Part` (`text`, `raw`, `url`, `data`, `mediaType`, `filename` — `kind` discriminator removed), `StreamResponse` oneof wrapper (`task`, `message`, `statusUpdate`, `artifactUpdate` — `final` boolean removed), `SCREAMING_SNAKE_CASE` enums (`TASK_STATE_SUBMITTED`, `TASK_STATE_WORKING`, `TASK_STATE_INPUT_REQUIRED`, `TASK_STATE_AUTH_REQUIRED`, `TASK_STATE_COMPLETED`, `TASK_STATE_CANCELED`, `TASK_STATE_FAILED`, `TASK_STATE_REJECTED`), `A2A-Version: 1.0` & `A2A-Extensions` headers, and `google.rpc.Status` + `google.rpc.ErrorInfo` (`domain: "a2a-protocol.org"`).

---

## 3. Provider Realtime, Batch, Files & Multimodal Capability Matrix (`2026-11-28`)

| Provider & Primary Reference (`2026-11-28`) | Realtime Transport & Ephemeral Token Semantics (`DEC-CAND-23` / `BRULE-008`) | Batch, Files & Multimodal Wire Notes (`DEC-CAND-25`) | Direct-Broker Admission Consequence |
|---|---|---|---|
| **OpenAI** (`developers.openai.com/api/reference/resources/realtime/subresources/client_secrets/methods/create/`) | WebRTC + WebSocket (`/v1/realtime`). `POST /v1/realtime/client_secrets` (`expires_after.seconds`: `10..7200`, default `600`): **expiration bounds new handshakes only (`established sessions continue up to 60m max`), one secret can open multiple sessions until expiry, and clients CAN override attached `session` config via `session.update`!** | `/v1/files` (`multipart`), `/v1/batches` (`24h` JSONL), `/v1/images/*`, `/v1/audio/*`, `/v1/videos` (Sora async jobs). | `DIRECT_EPHEMERAL_BROKER` **REJECTED (`422/403`)** whenever route/org policy requires immutable model/instructions/tools, inline DLP, hard `< 60m` session cutoff, or mid-session kill-switch! |
| **Google Gemini** (`aistudio.google.com/docs/live-api/ephemeral-tokens`) | WebSocket `BidiGenerateContent` (`v1beta`). `auth_tokens.create` supports `uses` (default `1`), `new_session_expire_time` (`1m` default), `expire_time` (`30m` message cutoff), and `live_connect_constraints` (server-locks `model`/`config` when `lock_additional_fields` omitted; `sessionResumption` extends across `~10m` socket cycles). | Files API (`resumable upload`), Batch API, Imagen/Veo async operations, native audio/video/PDF tokens. | `DIRECT_EPHEMERAL_BROKER` permitted **only** when `v1beta` `uses=1` + `live_connect_constraints` + `expire_time` satisfy policy AND inline DLP/VPC-pinning/mid-session sever are not required. |
| **AWS Bedrock** (`docs.aws.amazon.com/bedrock/latest/userguide/models-api-compatibility.html`) | HTTP/2 binary `application/vnd.amazon.eventstream` `InvokeModelWithBidirectionalStream` (Nova 2 / 2.5 Sonic) & `ConverseStream`. **Requires AWS SigV4 / IAM credentials (cannot use Bedrock API keys; `0` browser ephemeral token API exists).** | S3-backed `ModelInvocationJob` batching; `Converse` document/image/video blocks. | `DIRECT_EPHEMERAL_BROKER` **`UNSUPPORTED` (`422`)** -> `GOVERNED_BIDI_PROXY` (`Host SigV4 + EventStream framing ARCH-017`) is mandatory! |
| **Anthropic** (`docs.anthropic.com/en/api/messages-batch-examples`) | Streaming SSE `/v1/messages` (`message_start`, `content_block_delta` incl. `thinking_delta` + `signature_delta`, `message_delta`); no direct browser voice WebRTC broker. | `/v1/messages/batches` (`<= 100,000` requests or `256 MB`, `24h` window), `/v1/files` (`anthropic-beta: files-api-2025-04-14`), native PDF/citations. | Routed via Plane 1 `/v1/messages` & `/v1/batches` with full `thinking`/`signature` fidelity (`FEAT-002, 005`) and `BATCH_ESCROW` incurred-usage settlement. |
