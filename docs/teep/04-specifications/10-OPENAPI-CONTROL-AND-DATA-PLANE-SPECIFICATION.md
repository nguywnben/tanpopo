# 10 — OpenAPI `3.1` Control-Plane, Ops & Data-Plane HTTP/SSE/WebSocket Specification (`TEEP-04`)

- **Document ID:** `TEEP-04-DOC-10`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Branch:** `develop` *(synchronized via `--ff-only` from `origin/main` at merge commit `032e7d5d742134833abd0eb85aa262da8ea39d69` under `DEC-099`)*
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)**
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; frozen root `openapi/*.yaml` untouched so RC9 `check_drift.go` passes; `GATE-REL-07` remains **`BLOCKED`**).*
- **Machine-Readable OpenAPI `3.1.0` Contracts:**
  - [`contracts/openapi/admin-v1-target.yaml`](./contracts/openapi/admin-v1-target.yaml) — Control Plane (`/admin/v1/*`), SCIM `2.0` (`/scim/v2/*`), and Dedicated Ops Plane (`/metrics`, `/admin/v1/ops/*`)
  - [`contracts/openapi/dataplane-v1-target.yaml`](./contracts/openapi/dataplane-v1-target.yaml) — Multi-Dialect Inference, Async Batch & Media, Realtime Voice/Video, Dual-Stack MCP (`2025` + `2026-07-28`), and Official Linux Foundation `A2A v1.0.0`
- **Normative Upstream Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`), [`02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md`](../03-architecture/02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md), [`07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md`](../03-architecture/07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md), [`08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md`](../03-architecture/08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md), [`11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md`](../03-architecture/11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md), [`ADR-CAND-08`](../03-architecture/12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-12`](../03-architecture/12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), [`ADR-CAND-23`](../03-architecture/12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md), [`ADR-CAND-25`](../03-architecture/12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), and [`ADR-CAND-26A`](../03-architecture/12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md).

---

## 1. Four-Plane Wire Isolation & `--admin-listen` Binding Contract (`DEC-CAND-14=A`, `FND-019`)

Tanpopo `v1.0.0` enforces strict wire-level plane separation across unified standalone (`Mode A`) and split-listener/multi-pod (`Mode B..F`) deployments:

| Logical Plane / Listener | Listener Flag & Env Var | Mounted Path Prefixes & Web Console Assets | Default Network Posture |
|---|---|---|---|
| **Plane 1: Unified & Multimodal AI Ingress** | `--listen` / `TANPOPO_LISTEN_ADDR` (`default 127.0.0.1:8080`) | `/v1/chat/completions`, `/v1/responses`, `/v1/conversations`, `/v1/messages`, `/v1beta/models/*`, `/v1/embeddings`, `/v1/rerank`, `/v1/fim/completions`, `/v1/moderations`, `/v1/files`, `/v1/batches`, `/v1/realtime`, `/v1/images/*`, `/v1/audio/*`, `/v1/videos/*`, `/v1/ocr`, `/v1/models`, `/v1/sts/token` | Public/ingress-facing workload listener (`vk_tp_*` `PROVIDER` plane or `/v1/sts/token` WIF JWTs; Admin cookies/PATs/SAKs rejected `401`). |
| **Plane 2: Provider-Native Passthrough** | `--listen` / `TANPOPO_LISTEN_ADDR` | `/native/{dialect}/{upstreamPath}` (`GET`, `POST`, `DELETE` + allowlisted vendor query params e.g. `?api-version=`) | Public/ingress-facing workload listener (`vk_tp_*` `PROVIDER` plane; personal `Cookie` stripped/rejected `DEC-004`). |
| **Plane 3: Agentic Mesh (`MCP` + `LF A2A v1.0.0`)** | `--listen` / `TANPOPO_LISTEN_ADDR` | `POST/GET/DELETE /mcp`, `/.well-known/agent-card.json`, `/a2a/v1/*` *(plus `410 Gone` migration stubs on `/a2a/tasks*` & `/.well-known/agent.json`)* | Public/ingress-facing workload listener (`vk_tp_*` `MCP`/`A2A` plane or `RFC 8693` OBO tokens). **Whenever `--admin-listen` is set or `--role=data-plane`, `--listen` returns bare `HTTP 404` on `/admin/*`, `/scim/*`, `/setup`, `/login`, and Console SPA paths.** |
| **Plane 4: Control Plane, SCIM `2.0` & Console** | `--admin-listen` / `TANPOPO_ADMIN_LISTEN_ADDR` *(or co-mounted on `--listen` only when `--admin-listen` is unset in `Mode A` & `--role=all`)* | `/admin/v1/*`, `/scim/v2/*`, `/setup`, `/login`, and embedded `TDS` Web Console SPA static assets (`/` -> `internal/webui/dist/`) | Private admin VPC / Tailscale / localhost listener; `tanpopo doctor` probes `--admin-listen` directly when configured (`fixing FND-019`). |
| **Telemetry & Probe Listener (`OPS`)** | `--metrics-listen` / `TANPOPO_METRICS_LISTEN` (`default 127.0.0.1:9090`; `admin` shares `--admin-listen`; `off` disables) | `GET /metrics` (Bearer `--metrics-scrape-token-file` mandatory per `FEAT-049`), `/healthz`, `/readyz` | Fails closed (`403 metrics_token_unconfigured` / `401 metrics_unauthorized`) without valid scrape token (`PG-009`, `REQ-06`). *(Internal Tier-3 Extension IPC uses `0600` UDS / loopback mTLS per [`DOC-11`](./11-PROTOBUF-EXTENSION-HOST-ABI-V1.1-AND-TPKG-SPECIFICATION.md), never ingress HTTP.)* |

---

## 2. Authentication, CSRF, Step-Up MFA & Tenant Scope Resolution (`DOM-10`, `ADR-CAND-12`)

1. **Credential Families & Strict Prefix Isolation (`BRULE-028`, `BRULE-030`):**
   - **Browser Admin Session (`__Host-tanpopo_session`):** `HttpOnly; Secure; SameSite=Strict; Path=/` (`tanpopo_session` fallback only on `http://127.0.0.1` loopback dev). Every state-mutating request (`POST`, `PUT`, `PATCH`, `DELETE`) authenticated via session cookie **MUST** carry a matching `X-CSRF-Token` header (`HMAC-SHA256` bound to `admin_sessions.csrf_secret_sealed`) and pass `Origin` / `Sec-Fetch-Site` verification (`403 csrf_validation_failed`). Tenant SAML 2.0 routes (`/admin/v1/auth/saml/{orgSlug}/{idpSlug}/{login,acs,metadata}`) enforce `application/x-www-form-urlencoded` (`<= 256 KiB`) and mandatory `InResponseTo` correlation against `__Host-tanpopo_saml_state` (`SEC-T04-03`).
   - **Programmatic Control-Plane Tokens (`Authorization: Bearer pat_tp_* | sak_tp_*`):** Hashed via `SHA-256` in `admin_api_tokens`, enforcing mandatory `expires_at_ms`, optional CIDR allowlist (`403 token_ip_forbidden`), and monotonic RBAC/ABAC scope ceilings. Bearer tokens and pre-session RFC 8628 CLI device-code start/poll (`/admin/v1/auth/device/{authorize,token}`) do not use cookies and bypass CSRF while enforcing `If-Match`.
   - **SCIM Provisioning Bearer (`Authorization: Bearer scim_tp_*`):** Valid **exclusively** on `/scim/v2/*` (`pinned to ScimBearerToken in admin-v1-target.yaml`, negotiating `application/scim+json` and RFC 7644 `urn:ietf:params:scim:api:messages:2.0:Error` envelopes; rejected with `401 invalid_token_plane` on `/admin/v1/*` and `/v1/*`).
   - **Data-Plane Virtual Keys & Workload Identity (`Authorization: Bearer vk_tp_<env>_*` or `x-api-key` / `x-goog-api-key`, plus `POST /v1/sts/token` short-lived `<= 15m` WIF tokens):** Valid **exclusively** on Data-Plane endpoints (`rejected on /admin/v1/*`).
2. **Mandatory `SYSTEM` `OPERATOR` MFA & `<= 15m` Step-Up Re-Verification (`ADR-CAND-12`, `BRULE-032`):**
   - Principals holding `INSTANCE` roles (`OPERATOR`, `SECURITY_REVIEWER`) authenticate with `org_id IS NULL`, require enrolled `WebAuthn`/`TOTP` MFA (`403 operator_mfa_enrollment_required`), and must present `X-Tanpopo-Step-Up-Token` (`StepUpMfaHeader`) minted within `<= 900,000 ms` (`15m`) for Vault `KEK` rotation/retirement (`including preserved POST /admin/v1/ops/keys/retire`), tenant/project offboarding/shredding (`DELETE /admin/v1/organizations/{orgId}`, `DELETE /admin/v1/projects/{projectId}`), Legal-Hold release, Global Kill-Switch clear, and backup restore drills (`403 step_up_mfa_required`, `SEC-T04-06`).
3. **Deterministic Tenant Scope Binding (`FORCE RLS`):**
   - Data-Plane requests derive `(org_id, project_id, environment_id)` strictly from the verified `virtual_keys` snapshot entry (**never** from caller-supplied `X-Tanpopo-Org-Id` headers unless the caller is an authorized multi-project token narrowed within its own bound ceiling).
   - Control-Plane tenant handlers resolve pre-auth tokens/sessions/SSO states via the narrow `tanpopo_definer` locators (`#2, #3, #10..#13`) and then bind `SET LOCAL app.current_org_id = $1` on `tanpopo_cp_tenant_app` after verifying the principal's `role_bindings` membership in that organization (`returning 403 scope_forbidden / 404 without cross-tenant existence leakage`).

---

## 3. Concurrency (`ETag`/`If-Match`), Idempotency, Pagination & Monetary Wire Contract

1. **Universal Optimistic Concurrency (`Opaque Strong ETag` & `If-Match`, `ADR-CAND-21`):**
   - Every mutable Control-Plane resource response includes a strong RFC 9110 quoted `ETag` (`e.g., "rev:<KIND>:<ID>:<rev_seq>:<jcs8>"` on revision-tracked config entities and `"v<version>"` on non-revision stateful entities) alongside JSON `"version": <int64>`. Clients **MUST treat `ETag` as an opaque validator string** and echo it verbatim in `If-Match`.
   - Every `PUT`, `PATCH`, `DELETE` (where versioned), rollback, and Four-Eyes approval execution **MUST** include `If-Match` (`428 precondition_required` if omitted; `412 precondition_failed` / `409 optimistic_lock_conflict` on validator mismatch).
2. **Scoped Data-Plane `Idempotency-Key` (`FEAT-006`, `BRULE-011`):**
   - Supported on `POST /v1/chat/completions`, `/v1/responses`, `/v1/messages`, `/v1/batches`, `/v1/files`, `/v1/images/*`, `/v1/videos/*`, `/a2a/v1/message:send`, and `/mcp` tool calls.
   - Keyed in `idempotency_records` by `(org_id, project_id, virtual_key_id, idempotency_key)` with `endpoint_path` + `endpoint_family` bound inside `payload_sha256`:
     - Same key + identical `payload_sha256` (`COMPLETED`) -> replays cached status & response headers (`X-Tanpopo-Idempotent-Replay: true`, `0` duplicate billing hold).
     - Same key + different `payload_sha256` -> `HTTP 422 payload_mismatch`.
     - Same key while `IN_FLIGHT` / `IN_PROGRESS` -> `HTTP 409 idempotency_in_flight`.
     - Post-dispatch crash (`INDETERMINATE_CONFLICT` / `INDETERMINATE_POST_DISPATCH`) -> returns `HTTP 409 idempotency_indeterminate_conflict` while retaining `SETTLED_UNRECONCILED` debit (`BRULE-018`).
3. **Opaque Cursor Pagination & Time Windows:**
   - Collection `GET` endpoints accept `limit` (`1..200`, default `50`) and opaque HMAC-authenticated `cursor` (`400 invalid_cursor` on tamper), returning `{ "items": [...], "next_cursor": "..." | null }`.
   - All FinOps, Rollup, Trace, and Audit time-range filters (`from_ms`, `to_ms`) use **half-open UTC millisecond intervals `[from_ms, to_ms)`** (`fixing FND-005`).
4. **Dual `*_micros` + `*_pico_str` Zero-Float Monetary DTO Contract (`ADR-CAND-08`, `SPEC-RECON-02..03`):**
   - Zero IEEE-754 floating-point numbers appear in any financial request or response schema (`only FOCUS 1.1 export strings format exact 12-decimal fixed-point strings from Uint128Pico`).
   - Every monetary amount exposes:
     - `<field>_pico_str`: Canonical base-10 non-negative integer string matching `^(0|[1-9][0-9]{0,37})$` (`exact 10^-12 USD`, up to `MaxDecimal38Picos = 10^38 - 1`; e.g., `"7500000"` for `1,000` cached tokens at `\$0.0075 / 1M`). Signed variance fields (`variance_pico_signed_str` in `FEAT-043`) match `^(0|-?[1-9][0-9]{0,37})$` (`-0` forbidden).
     - `<field>_micros`: Legacy `int64` floor micro-USD (`div(picos, 1000000)` on balances/settlements; rational `CeilMicros >= 1` on holds). On multi-year rollup/aggregate responses where total spend can exceed `MaxRowMicrosBackedPicos` (`~\$9.223T`), `<field>_micros` is `integer | null` accompanied by `"micros_projection_overflowed": boolean`.

---

## 4. Streaming (`SSE` / `WebSocket`), Pre-Close Drain & Pre-Egress Staging Contracts

1. **Streaming Inference, Usage Trailers & Mid-Stream Containment (`DOM-01, 08, 09, 21`):**
   - SSE endpoints (`text/event-stream; charset=utf-8`, `X-Accel-Buffering: no`) emit dialect-native chunks (`OpenAI Chat/Responses`, `Anthropic Messages`, `Gemini streamGenerateContent`, `Bedrock EventStream`, `Cohere v2`).
   - If an upstream stream drops after `>= 1` dispatched byte without final token counters, Tanpopo emits structured error/termination metadata with `X-Tanpopo-Usage-Accuracy: ESTIMATED` (`or SSE summary event`) and commits `SETTLED_ESTIMATED` (`DEF-083`, `BRULE-018`).
   - Emergency Kill-Switch (`FEAT-058`) or tenant `DELETING_FENCED` (`FEAT-074`) aborts active SSE/WebSocket/MCP/A2A streams within `< 5 s` `[HYPOTHESIS]` (`emitting error code containment_kill_switch_active`).
2. **Graceful Pod Drain & Reconnect Signaling (`FEAT-036`, `ADR-CAND-23`, `TENS-T03-03`):**
   - On `SIGTERM`, `/readyz` immediately transitions to `HTTP 503 draining` (`--prestop-wait`, default `5s`), while bounded HTTP/SSE turns complete within `--drain-timeout` (`default 90s, max 300s`).
   - Long-lived sessions (`/v1/realtime` WebSocket, `GET /mcp` SSE, `GET /admin/v1/traces/stream`) approaching `--drain-timeout` (at `T_deadline - 15s` or next clean turn boundary) receive a structured pre-close control event (`{"type":"tanpopo.session.draining","reconnect_after_ms":0,"deadline_ms":...,"resume_ticket":"rst_<hmac_token>"}` on WebSocket; `event: server.draining` + `retry: 250` on SSE) before clean **WebSocket `1001 Going Away`** / SSE EOF.
3. **Capability-Gated `/v1/realtime` (`FEAT-127`, `ADR-CAND-23`, `BRULE-008`):**
   - `POST /v1/realtime/client_secrets` (`DIRECT_EPHEMERAL_BROKER`) separates `connect_token_expires_at_ms` (`<= 60,000 ms` handshake TTL) from `max_session_end_ms` (`durable SESSION_ESCROW`), and **rejects with `HTTP 422 realtime_direct_capability_unsupported` or `HTTP 403 policy_requires_governed_proxy`** whenever the target provider cannot enforce required model/instruction/tool/duration pins natively or when streaming output DLP / SigV4 / instant revocation is active on the project.
   - `GET /v1/realtime` (`GOVERNED_BIDI_PROXY` WebSocket) enforces bidirectional `4 KiB`-overlap frame holdback DLP, mid-session revocation, and live `audio_input_millis` / `audio_output_millis` settlement.
4. **In-Boundary Encrypted `/v1/files`, `/v1/batches` & `/v1/ocr` (`FEAT-125..129`, `ADR-CAND-25`, `BRULE-026`):**
   - `POST /v1/files` (`multipart/form-data`) streams uploads into `64 KiB` (`4 KiB` overlap) `AES-256-GCM` `StagingStore` chunks (`Mode A` disk quota enforced -> `413 payload_too_large` / `507 staging_quota_exceeded`). Malware/MIME/secret/PII hits transition `tenant_staged_files` to `QUARANTINED_DLP` (`HTTP 422 file_quarantined_dlp`) with **`0` bytes ever transmitted to any external provider**.

---

## 5. Dual-Stack MCP (`2025` + `2026-07-28`) & Official LF `A2A v1.0.0` Wire Contracts

1. **Dual-Stack MCP Endpoint (`POST /mcp`, `GET /mcp`, `DELETE /mcp` — `DOM-12`, `FEAT-075..082`):**
   - Supports `MCP-Protocol-Version: 2025-03-26`, `2025-06-18`, `2025-11-25`, and `2026-07-28` (`Stateless Capability Discovery`), plus RFC 9728 path-appended Protected Resource Metadata at `GET /.well-known/oauth-protected-resource`, `GET /.well-known/oauth-protected-resource/mcp`, and `GET /.well-known/oauth-protected-resource/mcp/{serverSlug}` (`REQ-02`).
   - Conflicting `MCP-Protocol-Version` / `Mcp-Method` / `Mcp-Name` headers vs JSON-RPC payload returns deterministic JSON-RPC error **`-32020` (`HeaderMismatch`)**.
   - Enforces `Shadow Twin` `approved_schema_sha256` pin (`-32024 ToolSchemaQuarantined`), `SM-06` `HITL` `approval_requests` JCS parameter digest (`202` / `approval_required`), `RFC 8693` OBO token exchange, indirect tool-result DLP, and leaf `Uint128Pico` tool pricing.
2. **Official Linux Foundation `A2A v1.0.0` Cutover (`DOM-13`, `FEAT-083..087`, `DEC-CAND-05=A`, `ADR-CAND-26A`):**
   - Active `v1.0.0` endpoints in `dataplane-v1-target.yaml`:
     - `GET /.well-known/agent-card.json` (`JCS` + `JWS`-signed LF `A2A v1.0.0` `AgentCard`)
     - `POST /a2a/v1/message:send` & `POST /a2a/v1/message:stream` (event-driven SSE via Valkey/PG `LISTEN` — **`0` SQL polling loops**)
     - `GET /a2a/v1/tasks/{id}` & `POST /a2a/v1/tasks/{id}:cancel` (`8` canonical states: `TASK_STATE_SUBMITTED`, `TASK_STATE_WORKING`, `TASK_STATE_INPUT_REQUIRED`, `TASK_STATE_AUTH_REQUIRED`, `TASK_STATE_COMPLETED`, `TASK_STATE_CANCELED`, `TASK_STATE_FAILED`, `TASK_STATE_REJECTED`)
     - `POST|GET|DELETE /a2a/v1/tasks/{id}/pushNotificationConfigs` (`SSRFGuardDialer` + BlindBroker HMAC)
   - Retired RC9 pre-standard routes (`/.well-known/agent.json`, `/a2a/tasks*`) return `HTTP 410 Gone` (`code: "a2a_pre_ga_endpoint_retired"`) with `Link: </a2a/v1/message:send>; rel="successor-version"`.

---

## 6. Complete OpenAPI `3.1.0` Contract Coverage Summary (`Validated via openapi-typescript 7.13.0`)

Both target specifications in [`contracts/openapi/`](./contracts/openapi/) compile cleanly to strict TypeScript ASTs with **`0` warnings/errors** and preserve `100%` of frozen RC9 operations (`plus clean LF A2A v1.0.0 cutover`):

| Contract File | OpenAPI Version | Frozen RC9 Baseline Ops | Target `v1.0.0` (`SCEN-E`) Surface | Key Schema Families Included |
|---|---|---:|---|---|
| [`admin-v1-target.yaml`](./contracts/openapi/admin-v1-target.yaml) | `3.1.0` | `100%` Preserved | Full `26`-Domain Control Plane, `/scim/v2/*` & `/admin/v1/ops/*` | `Enterprise`, `OrgUnit`, `MfaFactor`, `SamlIdp`, `ScimUser/Group`, `WifTrustPolicy`, `VaultKek`, `SubjectErasureReceipt`, `LegalHoldMatter` (`5D`), `HpkeDebugCapsule`, `ModelIntelligencePack`, `RateCardVersion` (`v3`), `BudgetLedger` (`Uint128Pico`), `BudgetLeaseAllocation`, `FinOpsPeriodSeal`, `InvoiceVarianceLine`, `RouteSimulationResult`, `BlastRadiusGraph`, `ChaosDrillReceipt`, `McpToolPin`, `CausalTree`, `PromptVersion`, `EvalRun`, `ExtensionUiDescriptor` (`tanpopo.ui.v1`), `ConfigRevision`, `SolutionPackDeployment`, `RegionalCell`, `SecurityAdvisory`, `FleetSpoke`, `FleetPromotion`, `FleetDirective`, `CanonicalError`. |
| [`dataplane-v1-target.yaml`](./contracts/openapi/dataplane-v1-target.yaml) | `3.1.0` | `100%` Preserved *(+ LF `A2A v1.0.0` cutover)* | Inference, Files, Batch, Realtime, Media, OCR, Rerank, STS, MCP & LF `A2A v1.0.0` | `ChatCompletionRequest/Response`, `ResponsesRequest/Response` (`stateless default + opt-in encrypted thread`), `AnthropicMessageRequest`, `GeminiGenerateContentRequest`, `StagedFile` (`LC-07`), `BatchJob` (`LC-06`), `RealtimeClientSecretResponse` (`connect_token_expires_at_ms != max_session_end_ms`), `ImageGenerationRequest`, `VideoAsyncJob`, `OcrRequest`, `RerankRequest`, `StsTokenExchangeResponse`, `McpJsonRpcEnvelope`, `A2AAgentCard`, `A2ATask` (`TASK_STATE_*`), `CanonicalError`. |
