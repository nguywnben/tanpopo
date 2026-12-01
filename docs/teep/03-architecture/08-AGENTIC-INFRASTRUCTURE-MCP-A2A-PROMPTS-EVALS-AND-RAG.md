# 08 — Agentic Infrastructure: Dual-Stack MCP, LF A2A v1.0, Prompts, Evaluation & Governed RAG

- **Document ID:** `TEEP-03-DOC-08`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture` *(based on accepted `TEEP-02C` head `d29ddd4da579e5a43b91ead012811b692eff60c7`)*
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** *(All target `ADR-CAND-*` records have status **`PROPOSED`**; `QA-005` remains incomplete; `FND-*`, `DEF-*`, `PG-*`, and `RR-*` remain open; `GATE-REL-07` remains **`BLOCKED`**).*
- **Governed Domains & Features (`SCEN-E`):** `DOM-12` (`FEAT-075..082`), `DOM-13` (`FEAT-083..087`), `DOM-14` (`FEAT-088..090`), `DOM-15` (`FEAT-091..094`), `DOM-22` (`FEAT-131..133`)
- **Cross-References:** [`00-ARCHITECTURE-INDEX.md`](./00-ARCHITECTURE-INDEX.md) · [`02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md) · [`07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md`](./07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md) · [`09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md`](./09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md) · [`11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md`](./11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) · [`12-ADR-REGISTER/00-ADR-INDEX.md`](./12-ADR-REGISTER/00-ADR-INDEX.md) (`ADR-CAND-08`, `ADR-CAND-09`, `ADR-CAND-11`, `ADR-CAND-22`, `ADR-CAND-26A` — **`PROPOSED`**) · [`13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md) ([`SPIKE-T03-07`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-07-DATED-PROTOCOL-AND-PROVIDER-VERIFICATION.md))

---

## 1. Dual-Stack Enterprise MCP Gateway Architecture (`DOM-12`, `FEAT-075..082`)

### 1.1 Primary-Source MCP Protocol Revision Matrix (`Verified 2026-11-28`)

Primary verification against `https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http` establishes five released protocol revisions (`[SOURCE_VERIFIED]` against RC9 `internal/ingress/mcp/`):

| MCP Spec Revision | Upstream Lifecycle Status (`2026-11`) | Transport & Wire Framing Mechanics | Tanpopo `v1.0.0` Plane-3 Support Posture (`[DESIGN_PROPOSAL]`) |
|---|---|---|---|
| `2024-11-05` | **Deprecated (`SEP-2596`)** | Dual-endpoint `HTTP+SSE` (`GET /sse` + `POST /messages`) and `stdio`. | Inbound `HTTP+SSE` rejected (`400 deprecated_mcp_sse`); local `stdio` servers bridged via supervised `SIDECAR_STDIO` (`FEAT-082`). |
| `2025-03-26` | Legacy Streamable HTTP *(RC9 Baseline)* | Single `/mcp` endpoint, stateful `initialize` + `Mcp-Session-Id`, `GET /mcp` SSE, JSON-RPC batching. | Supported inbound & outbound via **Pooled Upstream Session Manager** (eliminating RC9's `4`-RPC-per-call bottleneck). |
| `2025-06-18` | Stable | Removes JSON-RPC batching; adds `MCP-Protocol-Version` header, `outputSchema`/`structuredContent`, `elicitation/create`, and `RFC 9728`/`8707` OAuth 2.1 RS. | Full support; `outputSchema` incorporated into `RFC 8785 JCS` `schema_pin_sha256` (`BRULE-038`). |
| `2025-11-25` | Widely Deployed v1 | Adds `CIMD` client metadata, JSON Schema `2020-12`, URL elicitation, and mandatory `HTTP 403` on invalid `Origin`. | Full support; SSRF-guarded `CIMD` verification + strict `Origin` allowlist (`403 Forbidden`). |
| **`2026-07-28`** | **Current Latest ("Stateless MCP")** | **POST-only Stateless Streamable HTTP:**<br/>• Removes `initialize`, `Mcp-Session-Id`, `Last-Event-ID`, `GET /mcp`, and `DELETE /mcp` (`HTTP 405`).<br/>• Mandates `MCP-Protocol-Version: 2026-07-28`, `Mcp-Method`, `Mcp-Name` (`=?base64?...?=` for non-ASCII), and `Mcp-Param-{Name}` (`x-mcp-header`) with **strict header-vs-JSON-body validation (`HTTP 400` + JSON-RPC `-32020 HeaderMismatch`)**.<br/>• Adds `server/discover`, `CacheableResult` (`ttlMs`, `cacheScope`), **`SEP-2322` `MRTR` (`InputRequiredResult`)**, `io.modelcontextprotocol/tasks`, and **`POST subscriptions/listen` (`X-Accel-Buffering: no`)**. | **First-class native ingress & egress**, plus transparent cross-version bridging (`2026-07-28` stateless callers <-> `2025-*` stateful or `stdio` upstreams and vice versa). |

### 1.2 Eliminating RC9's 4-RPC Bottleneck & Stateless `2026-07-28` Pipeline

In frozen RC9, `BrokerClient.VerifyAndCallTool` (`internal/ingress/mcp/hub/upstream_client.go:124-166` `[SOURCE_VERIFIED]`) executes **four sequential upstream HTTP calls** (`initialize` -> `notifications/initialized` -> `tools/list` -> `tools/call`) over `DisableKeepAlives: true` on every single tool invocation. Target architecture reduces steady-state `tools/call` egress to **`1` pooled Keep-Alive HTTP POST**:

```mermaid
flowchart TB
    Client["MCP Caller (2025-03-26..11-25 Stateful OR 2026-07-28 Stateless)"]
    Gate["Plane 3 /mcp Edge Gate (Origin 403, MCP-Protocol-Version, -32020 HeaderMismatch)"]
    Auth["MCP Plane VKey + Caller RBAC / mcp_tool_grants Filter (BRULE-039)"]
    Pin["JCS Schema-Pin & Shadow-Twin Drift Verifier (INN-11, BRULE-038)"]
    Risk["Operation Risk Gate (Default MUTATING/RESTRICTED — BRULE-037) + SM-06 Parameter-Bound HITL"]
    DLP["Pre-Egress Argument DLP Gate (BRULE-026 — 0 Outbound Bytes on Block)"]
    OBO["BlindHostCredentialBroker + RFC 8693 OBO Token Exchange (INN-10) + SSRFGuard"]
    Pool25["2025-* Pooled Session & TTL Catalog Cache"]
    Post26["2026-07-28 Native Stateless POST + subscriptions/listen (X-Accel-Buffering: no)"]
    Stdio["Supervised OS-Isolated SIDECAR_STDIO & OpenAPI/GraphQL TOOL_CONNECTOR (#10)"]

    Client --> Gate --> Auth --> Pin --> Risk --> DLP --> OBO
    OBO --> Pool25 & Post26 & Stdio
```

1. **Strict `2026-07-28` Header-vs-Body & `Origin` Enforcement:**
   - On `MCP-Protocol-Version: 2026-07-28`, `GET /mcp` and `DELETE /mcp` deterministically return `HTTP 405 Method Not Allowed` (`Allow: POST`).
   - Browser/non-empty `Origin` headers failing the configured origin allowlist return `HTTP 403 Forbidden` prior to JSON parsing.
   - `POST /mcp` decodes `Mcp-Name` (supporting RFC 2047 `=?base64?...?=` for non-ASCII identifiers) and verifies exact equality of `Mcp-Method`, `Mcp-Name`, and every declared `x-mcp-header` `Mcp-Param-{Name}` against the JSON-RPC payload; any mismatch fails closed with **`HTTP 400`** and JSON-RPC error **`-32020` (`HeaderMismatch`)** to defeat header-smuggling / split-view policy bypasses.
   - `POST /mcp` carrying `Mcp-Method: subscriptions/listen` sets `Content-Type: text/event-stream`, `Cache-Control: no-cache`, and **`X-Accel-Buffering: no`**, registering the stream in `ActiveStreamRegistry` for `< 5s` (`[HYPOTHESIS]`) revocation severing (`BRULE-028`).
2. **Pooled `2025-*` Session Reuse & Complete MCP Primitive Coverage (`FEAT-075, 081, 082`):**
   - For `2025-03-26`..`2025-11-25` upstreams, Tanpopo caches negotiated `Mcp-Session-Id` handles (keyed by `(org_id, server_id, obo_subject_hash)` in Valkey/RAM) and verified `server/discover` / `tools/list` / `resources/list` / `prompts/list` catalogs within bounded TTLs (`respecting 2026-07-28 CacheableResult.ttlMs`), re-running `initialize` transparently once on upstream `404` session expiry.
   - Implements `resources/list`, `resources/templates/list`, `resources/read`, `prompts/list`, and `prompts/get` (`fixing RC9 -32601 rejections`), plus supervised `SIDECAR_STDIO` bridges (`FEAT-082`) and zero-code OpenAPI 3.1 / GraphQL `TOOL_CONNECTOR` (`Category #10`, `FEAT-081`) that **defaults unknown operations to `MUTATING/RESTRICTED`** (`BRULE-037`, `0` blind retries).

### 1.3 `Shadow Twin` Drift Classifier (`INN-11`), Progressive Search (`INN-12`), `HITL` & `RFC 8693` OBO

| Capability | Architectural Mechanism (`[DESIGN_PROPOSAL]`) | Enforced Security Invariants & Targeted Debt |
|---|---|---|
| **`Shadow Twin` JCS Drift Classifier (`INN-11`, `FEAT-076`, `LC-14`)** | Computes `schema_pin_sha256 = SHA256(JCS({name, description, inputSchema, outputSchema, annotations}))`. On mismatch, blocks unapproved live calls (`DRIFT_DETECTED_SHADOW` / `DRIFT_QUARANTINED`) and classifies the AST diff into: (1) `BENIGN_ADDITIVE`, (2) `BREAKING_CONTRACT` (with downstream VKey blast radius), or (3) **`SUSPECTED_RUG_PULL_HIGH_RISK`** (imperative override tokens, hidden `GlassWorm` Unicode tag blocks `U+E0000..E007F`, or new external URLs), allowing read-only cassette canary checks prior to Four-Eyes re-pinning. | `BRULE-036`, `BRULE-038`; closes RC9 `outputSchema` pin omission (`[SOURCE_VERIFIED]`) and targets `PG-004` (`DELETE`/retire MCP servers). |
| **RBAC-Filtered Progressive Tool Search & Compaction (`INN-12`, `FEAT-080`)** | Evaluates caller `mcp_tool_grants` + monotonic `ABAC` **before** indexing or scoring candidate tools (`0` unauthorized tool leakage), exposes `tanpopo__search_tools` (and native Anthropic `defer_loading: true` pass-through), and strips redundant prose examples from JSON Schemas while preserving types/enums/constraints `1:1`. | `BRULE-039`; eliminates `30k–50k` input-token tool bloat without executing untrusted LLM-generated glue code. |
| **Parameter-Bound `SM-06` `HITL` (`FEAT-078`)** | Approval requests bind `hmac_or_sig(principal_id, server_id, tool_name, schema_pin_sha256, jcs_arguments_sha256, expires_at_ms)`. Surfaces natively as `2026-07-28` `SEP-2322` `InputRequiredResult` / `io.modelcontextprotocol/tasks` (`TASK_WAITING_APPROVAL`) and `2025-*` `tanpopo__check_approval_and_resume`. | `BRULE-038`; blocks confused-deputy argument tampering and broadcasts instant Console rail `CountBadge` decrement (`targeting DEF-020`). |
| **`RFC 8693` OBO & Per-User OAuth Vault (`INN-10`, `FEAT-079`)** | Extends `oauth.Service` to `MCP_SERVER` (`fixing RC9 'PROVIDER_CONNECTION'-only check`), serves `RFC 9728` metadata + `RFC 8707` `resource` audience binding, and exchanges human/workload tokens inside `BlindHostCredentialBroker` into hop-scoped `RFC 8693` tokens (`sub = human`, nested `act = agent_chain`) narrowed at each hop. | `BRULE-039`, `BRULE-003`, `BRULE-029` (`0` shared over-privileged service tokens across distinct end users). |

---

## 2. Official Linux Foundation `A2A v1.0.0` Architecture (`DOM-13`, `FEAT-083..087`, `DEC-CAND-05=A`, `ADR-CAND-26A` `PROPOSED`)

### 2.1 Normative LF `A2A v1.0.0` Wire Cutover (`Verified 2026-11-28`)

Per `DEC-CAND-05=A` and primary verification against `https://github.com/a2aproject/A2A` (`normative a2a.proto`), Tanpopo `v1.0.0` removes RC9's pre-standard `/a2a/tasks` and `/.well-known/agent.json` routes cleanly (`0` legacy wire debt in GA) and serves compliant **`A2A v1.0.0` (`protocolVersion: "1.0"`)**:

1. **Signed Agent Card Discovery (`FEAT-084`):**
   - Public/unauthenticated metadata at **`GET /.well-known/agent-card.json`** (for a bound default agent, plus `GET /{tenant}/.well-known/agent-card.json` and per-agent **`GET /a2a/{projectSlug}/{agentSlug}/.well-known/agent-card.json`**) alongside authenticated **`GET /extendedAgentCard`** (`/{tenant}/extendedAgentCard` and `/a2a/{projectSlug}/{agentSlug}/extendedAgentCard`), advertising `supportedInterfaces[]` (`url` — e.g., `https://<gateway>/a2a/{projectSlug}/{agentSlug}` — `protocolBinding` in `{"HTTP+JSON", "JSONRPC", "GRPC"}`, `protocolVersion: "1.0"`) and verifiable **`RFC 8785 JCS` + `RFC 7515 JWS` `signatures[]`** signed by the tenant/instance key.
2. **Normative `HTTP+JSON` & `JSONRPC` Wire Bindings (Zero `/v1` Path Prefix):**
   - Multi-agent gateway routing binds **`/a2a/{projectSlug}/{agentSlug}/message:send`** (`+ :stream`, `/tasks/{id}`, `/tasks`, `/tasks/{id}:cancel`, `/tasks/{id}:subscribe`, advertised directly in `supportedInterfaces[].url` of `/.well-known/agent-card.json`) alongside root **`POST /message:send`** (`+ POST /{tenant}/message:send`) when a default agent is bound (`matching ADR-CAND-26A`).
   - `POST /message:stream`, `POST /{tenant}/message:stream`, and `POST /a2a/{projectSlug}/{agentSlug}/message:stream` — real-time SSE stream emitting member-discriminated `statusUpdate` and `artifactUpdate` events (`replacing RC9's 1-second SQL polling loop with direct SSE streaming + Valkey Pub/Sub fan-out`).
   - `GET /tasks/{id}`, `GET /tasks`, `POST /tasks/{id}:cancel`, `POST /tasks/{id}:subscribe`, and SSRF-guarded push-notification endpoints `POST|GET|DELETE /tasks/{id}/pushNotificationConfigs[/{configId}]` (plus `/{tenant}/...` and `/a2a/{projectSlug}/{agentSlug}/...` multi-agent equivalents, validated against `allowed_a2a_callback_domains` + `BRULE-026`).
   - Enforces `A2A-Version: 1.0` and `A2A-Extensions: https://tanpopo.dev/extensions/governance/v1`, unified `Part` (`text`, `raw`, `url`, `data`, `mediaType`, `filename`), `google.rpc.Status` errors, and all **8 `SCREAMING_SNAKE_CASE` states (`LC-15`)**: `TASK_STATE_SUBMITTED`, `TASK_STATE_WORKING`, `TASK_STATE_INPUT_REQUIRED`, `TASK_STATE_AUTH_REQUIRED`, `TASK_STATE_COMPLETED`, `TASK_STATE_CANCELED`, `TASK_STATE_FAILED`, `TASK_STATE_REJECTED`.

### 2.2 Deterministic Reversible RC9 `a2a_tasks` & `agent_endpoints` Data Migration (`ADR-CAND-26A` `PROPOSED`)

| RC9 Table & Column (`0022_a2a_plane.sql` `[SOURCE_VERIFIED]`) | Forward Migration to `A2A v1.0.0` (`Up`) | Reversible Backup-Drill Down-Migration (`Down`) |
|---|---|---|
| `agent_endpoints.agent_card_json` | Transforms RC9 card keys into LF `A2A v1.0.0` `AgentCard` (`supportedInterfaces[]`, `capabilities`, `skills[]`, JCS+JWS `signatures[]`) while preserving original bytes in nullable `legacy_rc9_agent_card_backup_json`. | Restores exact `legacy_rc9_agent_card_backup_json` when non-null, else projects primary `HTTP+JSON` URL back to RC9 `endpoint_url` schema. |
| `a2a_tasks.state` (`6` bare values: `SUBMITTED..CANCELED`) | Deterministic prefix map `s -> 'TASK_STATE_' \|\| s`, widening `VARCHAR(24)` -> `VARCHAR(36)` and `CHECK` constraint to all `8` `TASK_STATE_*` values (`adding TASK_STATE_AUTH_REQUIRED, TASK_STATE_REJECTED`). | Maps `TASK_STATE_AUTH_REQUIRED -> INPUT_REQUIRED`, `TASK_STATE_REJECTED -> FAILED`, and strips `'TASK_STATE_'` prefix losslessly for original `6` states. |
| `a2a_tasks.artifacts_json` (`kind`-tagged parts) | Converts legacy `{kind: "text"\|"file"\|"data"}` items into normative member-discriminated `Artifact.parts[]` (`{text}`, `{raw, mediaType, filename}`, `{url, mediaType}`, `{data}`). | Re-emits `{kind}` tags from member discriminator (`1:1` bijection). |
| `a2a_tasks.sub_budget_cap_micros` / `settled_cost_micros` | Migrates into exact fixed-point pico-USD (`* 1_000_000` pico-USD, preserving `BIGINT *_micros` + `*_pico_rem = 0` in dual-DB storage and `Uint128Pico` in memory per `ADR-CAND-08`) while preserving `DEF-085` zero-hold sub-budget carving rejection invariant. | Exact integer conversion (`ceiling to micro-USD on any non-zero sub-micro *_pico_rem remainder`). |

### 2.3 Cross-Plane Causal Lineage, Carved Budgets & Swarm Containment (`INN-10`, `FEAT-087`, `BRULE-020, 040`)

```mermaid
sequenceDiagram
    participant Root as "Caller / Root Orchestrator"
    participant LLM as "Plane 1 (/v1/responses)"
    participant MCP as "Plane 3 (/mcp)"
    participant A2A as "Plane 3 (A2A /message:stream)"
    participant Admin as "Plane 4 (POST /agents/trees/{rootId}:abort)"

    Root->>LLM: "Request (Mints X-Tanpopo-Trace-Root: hop=1/5, tree_cap=USD 2.00)"
    LLM->>MCP: "Tool Call (Propagates signed Trace-Root: hop=2/5, OBO act chain)"
    MCP->>A2A: "Sub-Agent Task (Carves child slice from tree_cap, hop=3/5 <= 5, EU residency)"
    Note over A2A: "Cycle or hop > 5 -> HTTP 400 delegation_depth_exceeded (BRULE-040)"
    Admin-->>LLM: "1-Click Swarm Abort (BRULE-051 atomic Valkey broadcast)"
    Admin-->>MCP: "Severs active subscriptions/listen & tools/call"
    Admin-->>A2A: "Transitions descendant tasks -> TASK_STATE_CANCELED & settles incurred leaf work (BRULE-018)"
```

- **No Cross-Plane Double Counting (`BRULE-020`):** Every settlement row records both `direct_leaf_cost_pico` (the actual upstream LLM/media/tool spend of that span — summed for Org/Project/FOCUS 1.1 billing) and `causal_tree_root_id` (used strictly for workflow-level tree attribution rollups and `max_tree_budget` enforcement).

---

## 3. Native Prompt Management, Evaluation & Governed RAG (`DOM-14, 15, 22`, `DEC-CAND-10=A`)

### 3.1 Immutable Prompt Registry & Non-Security Preambles (`FEAT-088..090`, `LC-16`, `BRULE-036, 041`)

1. **Content-Addressed Encrypted Prompts (`FEAT-088, 090`):**
   - Published prompt versions (`LC-16` `PUBLISHED_IMMUTABLE`) seal template bodies and few-shot messages with `Project DEK` (`AES-256-GCM`), keyed by `prompt_version_sha256 = SHA256(JCS({messages_template, variables_schema, model_hints}))`.
   - Mutable environment aliases (`dev`, `staging`, `prod`) re-point in `O(1)` (`with optional passing Eval Run receipt + Four-Eyes approval required for prod`). Secret-free GitOps (`tanpopo config export`) exports prompt metadata/templates when authorized (`or hash-pinned external refs under strict ZDR`).
2. **Mandatory Governance Preambles (`FEAT-089`, `BRULE-036`):**
   - `CONTEXT_TRANSFORMER` (`Category #6`) injects organization/project system preambles deterministically before egress, while enforcing `BRULE-036`: **system prompts and tool JSON Schemas are never relied upon for auth, RBAC/ABAC, tenant isolation, Vault custody, SSRF, or budget enforcement**.

### 3.2 Gateway-Native SQLite/PG Evaluation Suite (`FEAT-091..094`, `LC-17`, `DEC-CAND-10=A`, `BRULE-041`)

Delivered `100%` natively on SQLite and PostgreSQL 16 (`zero mandatory ClickHouse/Kafka daemons per REJ-004`):

| Eval Mode | Feature & Trigger | Execution, Privacy & Financial Mechanics (`BRULE-015, 018, 025, 026, 041`) |
|---|---|---|
| **1. Deterministic Regression Cassettes** | `FEAT-091` (`tanpopo eval run`, CI/Console) | Executes versioned golden datasets (`JSONL` sealed in `Project DEK` or local CLI file) against candidate routes/prompts using deterministic evaluators (`exact/regex match`, `JSON-Schema validity`, `tool-call AST match`, `latency/cost delta`). |
| **2. Budget-Capped Shadow Canary** | `FEAT-092` (`1–5%` sampled live read-only routes, `INN-02`) | Mirrors eligible stateless, zero-side-effect requests asynchronously to a candidate replacement model under a dedicated `max_shadow_budget` cap (`auto-halting to HALTED_BUDGET_CAP with 0 primary traffic impact`). Never persists plaintext prompts (`BRULE-025`). |
| **3. Online Structural Quality Scoring** | `FEAT-093` (In-band / async post-response worker) | Computes zero-LLM structural signals in RAM (`schema_valid`, `finish_reason`, `citation_count`, `refusal_detected`, `ttft_ms`, `tpot_ms`) and emits standard OpenTelemetry `gen_ai.evaluation.result` events (`0` prompt/completion retention). |
| **4. External Red-Team & CI Runner API** | `FEAT-094` (`Promptfoo`, `Garak`, `PyRIT`, `Inspect` via `AGENT_MIDDLEWARE` `#11`) | Dedicated `/admin/v1/evals/runs` harness enforcing `settled + active_reserved + next_hold <= max_suite_budget` (`settling all incurred upstream tokens per BRULE-018`) while keeping **`BRULE-026` real-secret/Canary/PII pre-egress blocks 100% active** so red-team harnesses never exfiltrate live tenant secrets. |

### 3.3 Context Overflow Policies & Governed RAG Connectors (`FEAT-131, 133`, `BRULE-042, 043`)

1. **Deterministic Context-Window Overflow (`FEAT-131`, `BRULE-042`):**
   - Never silently drops middle turns or mandatory preambles. Per-route `context_overflow_policy` selects: (a) **`FAIL_CLOSED_400`** (`default`, returning `token_count` vs `max_context_tokens`), (b) **`EXPLICIT_SLIDING_COMPACT`** (retains `system`/preamble + pinned tool definitions + newest turns, setting response header `X-Tanpopo-Context-Compacted: true`), or (c) **`FALLBACK_LONG_CONTEXT_MODEL`** (re-invoking Step-4 `Resolver` with elevated `min_context_window`).
2. **Caller-Scoped Governed RAG `CONTEXT_TRANSFORMER` (`FEAT-133`, `BRULE-043`, `REJ-006`):**
   - Tanpopo Core **never** stores unencrypted document vector indexes (`REJ-006`). Instead, `CONTEXT_TRANSFORMER` (`#6`) connectors query external enterprise stores (`pgvector`, `Qdrant`, `Weaviate`, `OpenSearch`, `SharePoint/Kendra`) through four strict gates:
     1. **Outbound Query Scrubbing (`BRULE-026`):** Scrubs secrets/PII from the search query *before* embedding or vector-DB egress.
     2. **Caller ACL Propagation:** Passes caller principal/group/tenant filter predicates + `RFC 8693` OBO / `BlindHostCredentialBroker` credentials so users retrieve only documents they are authorized to read.
     3. **Inbound Indirect-Injection Scan:** Runs `GUARDRAIL_PROCESSOR` (`#4`) over retrieved chunks before splicing into context.
     4. **Structured Provenance:** Emits `X-Tanpopo-RAG-Provenance` / response metadata (`source_id`, `uri_hash`, `chunk_id`, `score`) without persisting chunk text in `request_traces_meta` (`BRULE-025`).
