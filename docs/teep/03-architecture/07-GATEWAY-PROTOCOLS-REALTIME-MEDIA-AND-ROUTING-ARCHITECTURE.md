# 07 — Universal AI Gateway Protocols, Realtime, Media Staging & Routing Architecture

- **Document ID:** `TEEP-03-DOC-07`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture` *(based on accepted `TEEP-02C` head `d29ddd4da579e5a43b91ead012811b692eff60c7`)*
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** *(All target `ADR-CAND-*` records have status **`PROPOSED`**; `QA-005` remains incomplete; `FND-*`, `DEF-*`, `PG-*`, and `RR-*` remain open; `GATE-REL-07` remains **`BLOCKED`**).*
- **Governed Domains & Features (`SCEN-E`):** `DOM-01` (`FEAT-001..008`), `DOM-02` (`FEAT-009..016`), `DOM-03` (`FEAT-017..023`), `DOM-04` (`FEAT-024..029`), `DOM-05` (`FEAT-030..036`), `DOM-07` (`FEAT-044..046`), `DOM-21` (`FEAT-125..129`), `DOM-22` (`FEAT-130, 132`)
- **Machine-Readable Companions:** [`data/protocol-capability-matrix.json`](./data/protocol-capability-matrix.json), [`data/protocol-capability-matrix.csv`](./data/protocol-capability-matrix.csv)
- **Cross-References:** [`00-ARCHITECTURE-INDEX.md`](./00-ARCHITECTURE-INDEX.md) · [`01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md`](./01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md) · [`02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md) · [`08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md`](./08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md) · [`09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md`](./09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md) · [`11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md`](./11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) · [`12-ADR-REGISTER/00-ADR-INDEX.md`](./12-ADR-REGISTER/00-ADR-INDEX.md) (`ADR-CAND-08`, `ADR-CAND-09`, `ADR-CAND-11`, `ADR-CAND-22`, `ADR-CAND-23`, `ADR-CAND-25` — **`PROPOSED`**) · [`13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md) (`SPIKE-T03-04`, `SPIKE-T03-05`, `SPIKE-T03-06`, `SPIKE-T03-07`) · [`19-TEEP-04-HANDOFF.md`](./19-TEEP-04-HANDOFF.md)

---

## 1. Multi-Dialect Ingress & Protocol Fidelity Architecture (`DOM-01, 02, 21, 22`)

Tanpopo `v1.0.0` (`SCEN-E`) serves as a **zero-silent-downgrade Universal AI Gateway** (`BRULE-001`) across Plane 1 (Unified & First-Party SDK Endpoints) and Plane 2 (Provider-Native Passthrough), keeping data-plane inference **stateless by default** (`DEC-CAND-06=A`, `BRULE-002`) while supporting opt-in Project-DEK encrypted threads (`FEAT-130`), capability-gated realtime voice/audio (`FEAT-127`, `DEC-CAND-07=B`), and in-boundary encrypted multimodal/batch staging (`FEAT-125..129`).

```mermaid
flowchart TB
    Caller["Client SDKs (OpenAI, Anthropic, Gemini, Azure, Bedrock, HTTP/WS)"]
    Edge["Plane 1 & Plane 2 Ingress Router (--listen)"]
    Auth["Credential & Bulkhead Gate (vk_tp_* PROVIDER Plane + Hierarchical Semaphores)"]
    Idem["Scoped Idempotency Guard (org, project, vkey, endpoint, key + Payload SHA-256)"]
    Parse["Dialect Parser / NativeInspector + Out-of-Sandbox BlobRef & StagingStore"]
    DLP["Mandatory Pre-Egress Gate (BRULE-026: MIME, Secret, PII, Residency — 0 Egress Bytes on Block)"]
    Cache["Exact & Opt-In Semantic Cache (BRULE-021, 022)"]
    Res["Governance-First 6-Step Resolver (BRULE-013) + SipHash Prefix Affinity (INN-07)"]
    Hold["Two-Phase Uint128Pico Budget Hold / Escrow (ADR-CAND-08, ADR-CAND-22)"]
    Broker["Pooled Keep-Alive BlindHostCredentialBroker + SSRFGuardDialer (DEC-004)"]
    Stream["UTF-8 Holdback & FMEA-01 SSE / EventStream / BiDi Pump"]
    Settle["Idempotent Settlement (ACTUAL | ESTIMATED | UNRECONCILED — BRULE-017, 018)"]

    Caller --> Edge --> Auth --> Idem --> Parse --> DLP
    DLP --> Cache
    Cache -- "Cache Miss / Bypass" --> Res --> Hold --> Broker --> Stream --> Settle
    Cache -- "Verified Hit" --> Caller
    Stream --> Caller
```

### 1.1 Ingress Surface & Remediation Specification (`FEAT-001..008, 130, 132`)

| Surface / Endpoint | RC9 Baseline Reality (`[SOURCE_VERIFIED]`) | Target `v1.0.0` Architecture (`[DESIGN_PROPOSAL]`) | Enforced Invariants & Targeted Debt |
|---|---|---|---|
| **`POST /v1/chat/completions`** (`FEAT-001`, `007`) | Complete for stateless OpenAI chat + `blob.Store` (`<= 32 MiB`) + `sse.Pump` (`FMEA-01`); restricts `reasoning_effort` to `[low, medium, high]`; `request_timeout_ms` & `X-Tanpopo-Timeout-Ms` unwired. | Widens `reasoning_effort` (`none`, `minimal`, `low`, `medium`, `high`, `xhigh`), automatically upward-translates `tools` + `reasoning_effort != "none"` onto `/v1/responses` for `gpt-5.4+`/`gpt-6.2-*` targets (`[VENDOR_CLAIM]`), and wires bounded per-route `request_timeout_ms` clamped by `X-Tanpopo-Timeout-Ms`. | `BRULE-001`, `BRULE-014`; targets `FND-004` (`#8` timeout wiring) and `DEF-083` (`Trailer: X-Tanpopo-Usage-Accuracy` regression lock). |
| **`POST /v1/responses`**, `GET/DELETE /v1/responses/{id}`, `/cancel`, `/input_tokens`, `/compact` & **`/v1/conversations`** (`FEAT-003, 005, 130`) | `responses.go:42-595` is a stateless single-turn shim that silently ignores `previous_response_id` / `conversation` / `background` on non-OpenAI targets, skips `responseCache`, and is unread by Tier-2 C Wasm adapters. | Three explicit project modes (`DEC-CAND-06=A`, `BRULE-002`):<br/>1. **`STATELESS_DEFAULT` (`store: false`):** Deterministically rejects `previous_response_id`, `conversation_id`, and `background: true` (`HTTP 400 stateful_mode_disabled`); supports stateless ZDR reasoning continuity via `include: ["reasoning.encrypted_content"]`.<br/>2. **`GATEWAY_ENCRYPTED_THREADS` (`FEAT-130`):** Hydrates prior turns from `conversation_threads` + `conversation_items` sealed under `Project DEK` (`AES-256-GCM`, AAD `(org_id, project_id, thread_id, turn_seq)`), enforcing deterministic `/compact` and rejecting cross-vendor switches carrying foreign opaque reasoning signatures (`400 cross_vendor_signature_incompatible`).<br/>3. **`GOVERNED_PROVIDER_PASSTHROUGH`:** Single-connection pinned upstream state permitted only when `DataRegion` and `ZDR` policies allow upstream retention. | `BRULE-001`, `BRULE-002`, `BRULE-026`, `BRULE-033` (subject erasure & tenant crypto-shredding purge `conversation_threads` & `conversation_items` via `Project DEK` / `subject_link_key`). |
| **Top-Level First-Party SDK Endpoints** (`FEAT-002`): `POST /v1/messages`, `/v1/messages/count_tokens`, `POST /v1beta/models/{model}:generateContent`, `:streamGenerateContent`, `POST /v1beta/interactions` | Missing at top level (`clients must rewrite paths onto /native/{dialect}/*`). | First-class top-level handlers enabling zero-code drop-in via `ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL`, and `GOOGLE_GEMINI_BASE_URL`. Preserves native Anthropic `thinking` (`signature`, `redacted_thinking`), `5m`/`1h` `cache_control`, `defer_loading: true`, and Gemini `thoughtSignature` multi-turn replay without lowest-common-denominator flattening. | `BRULE-001` (4-tier compatibility matrix: Tier-1 lossless native, Tier-2 lossless semantic translation, Tier-3 explicit policy-acknowledged lossy, Tier-4 fail-closed `400 capability_not_supported`). |
| **`/native/{dialect}/{upstreamPath}`** (`FEAT-004`) | `handler.go:1798` hardcodes query allowlist (`alt`, `beta`), blocking Azure `?api-version=`; `handler.go:300` requires `rawHints.Model != ""`, breaking `GET /v1/models`; `inspector.go:157` prepends `/` while `aws-bedrock/src/adapter.c:654` checks `"model/"`. | Dialect-manifest-driven method + query-parameter allowlist (`permitting Azure ?api-version=YYYY-MM-DD`, pagination cursors, and `GET`/`DELETE` collection routes via connection-scoped policy when model is absent from URL/body); canonicalizes `upstream_path` without duplicate leading `/` across Host and Guest ABI. | `BRULE-001`, `BRULE-003`; targets `FND-013` and `DEF-048` across both `--role all` and split `--role data-plane`. |
| **`POST /v1/embeddings`** (`FEAT-132`), **`POST /v1/rerank`**, **`POST /v1/fim/completions`**, **`POST /v1/moderations`** (`FEAT-001, 006`) | Embeddings & Rerank exist (`chat_completions.go:1174` omits `"rerank"` shorthand; `@tanpopo/gemini` lacks `/v1/embeddings`); FIM & Moderations absent. | Enforces **Embedding Vector-Space Compatibility Fence (`BRULE-042`)**: primary and fallback targets on an embedding route must match `(embedding_family, dimensions, normalization, encoding_format)` (`422 incompatible_embedding_space` at config time; `503` pre-egress if drifted). Adds Gemini `embedContent`, Cohere `/v2/embed` (`input_type`), `/v1/fim/completions`, and `/v1/moderations`. | `BRULE-001`, `BRULE-011` (`Idempotency-Key` payload-digest `409` conflict guard), `BRULE-042`; targets `FND-013`. |

### 1.2 Eliminating the Hot-Path Keep-Alive & Connection Churn Bottleneck (`[SOURCE_VERIFIED]`)

In frozen RC9, `internal/security/broker/blind_broker.go:872-890` allocates a fresh `http.Transport` with `DisableKeepAlives: true` on every outbound call (`56.86 req/s` 2-vCPU PG16 HA baseline `[HISTORICAL_QA005_OBSERVED]`). The target Data Plane replaces per-request transport allocation with a **Keyed Connection-Pool Ring** inside `BlindHostCredentialBroker`:
- Pools are keyed by immutable `PoolKey` `(org_id, connection_id, credential_version, egress_policy_digest, config_epoch, origin)` with `MaxIdleConnsPerHost: 32`, `IdleConnTimeout: 90s`, HTTP/2 multiplexing enabled, and `SSRFGuardDialer` bound at `DialContext` connect time (re-verifying DNS TTL expiry and `169.254.0.0/16` IMDS blocks on every new socket).
- Credentials (`Authorization`, `x-api-key`, `AWS_SIGV4` per-request headers, `RFC 8693` OBO tokens) are injected per HTTP request *above* the pooled TLS socket, while connection disable/shred/quarantine (`LC-01`, `LC-10`, `LC-18`) or `PoolKey` rotation deterministically calls `CloseIdleConnections()` and tears down active streams in `< 5s` (`[HYPOTHESIS]`, `BRULE-028`, `NFR-003`).

---

## 2. Dated Provider Capability, Wire & Billing Asymmetry Matrix (`Verified 2026-11-28`)

All provider capabilities below reflect primary-source verification as of `2026-11-28` (`[VENDOR_CLAIM]` for vendor API behaviors; `[SOURCE_VERIFIED]` for RC9 adapter gaps):

| Provider Family | Native Wire & Auth Surfaces (`BRULE-003`) | Critical Reasoning, Caching & Schema Mechanics (`2026-11`) | Token, Surcharge & Residency Hazards Enforced by Tanpopo |
|---|---|---|---|
| **OpenAI** (`@tanpopo/openai`) | `/v1/responses`, `/v1/conversations`, `/v1/chat/completions`, `WS /v1/realtime`, `/v1/realtime/client_secrets`, `/v1/{embeddings,batches,files,images,audio,videos,moderations}`; Bearer API key. | `gpt-5.4+` / `gpt-6.2-*` disallow `tools` + `reasoning_effort != "none"` on `/v1/chat/completions` (must use `/v1/responses`); `store: false` requires `reasoning.encrypted_content` round-trip; `prompt_cache_retention` (`24h` non-ZDR) + `prompt_cache_key`. | `prompt_tokens` **includes** `cached_tokens` + `audio_tokens`; `completion_tokens` **includes** `reasoning_tokens`. Built-in `web_search` / `code_interpreter` add per-tool surcharges; embedded remote `mcp` tools are blocked unless domain-allowlisted (`BR-057-02`). |
| **Anthropic** (`@tanpopo/anthropic`) | `/v1/messages`, `/v1/messages/count_tokens`, `/v1/messages/batches`, `/v1/files`, `GET /v1/models`; `x-api-key`. | Extended/interleaved `thinking` emits cryptographic `signature` and `redacted_thinking`; 4-slot `cache_control` supports `5m` (`1.25x` write) and **`1h` (`2.0x` write)** TTLs; `defer_loading: true` enables tool search without invalidating prompt cache. | **Additive Input Formula:** `total_input = input_tokens + cache_creation_input_tokens + cache_read_input_tokens` (`usage.input_tokens` is uncached tail only!). Remote `mcp_servers` connector is non-ZDR/non-HIPAA and fenced under `ZDR`/`BAA` policies. |
| **Google Gemini & Vertex AI** (`@tanpopo/gemini`, `@tanpopo/vertex-ai`) | `:generateContent`, `:streamGenerateContent?alt=sse`, `/v1beta/interactions`, `WSS BidiGenerateContent[Constrained]`, `:embedContent`; API key or GCP WIF (`RFC 8693` -> STS). | Gemini 2.5 uses `thinkingBudget`; Gemini 3 uses `thinkingLevel`; **Gemini 4 (`argon`/`hydrogen`) rejects `thinkingBudget` and `MINIMAL` (`HTTP 400`)**. Multi-turn tool calls **mandate unchanged base64 `thoughtSignature` replay** (`HTTP 400` if stripped). | `promptTokenCount` includes `cachedContentTokenCount`; `thoughtsTokenCount` bills at output rate; `> 200k` context enters higher rate tier; `googleSearch`/`googleMaps` grounding adds per-query surcharges; explicit `cachedContents` bills hourly storage. |
| **AWS Bedrock** (`@tanpopo/aws-bedrock`) | `bedrock-runtime.<region>` (`Converse`, `ConverseStream` binary `eventstream`, `InvokeModelWithBidirectionalStream`), `bedrock-mantle.<region>.api.aws` (native Messages/Responses); `AWS_SIGV4` + `IRSA` WIF. | `Converse` requires `cachePoint: {"type": "default"}` (rejects Anthropic `cache_control`); `bedrock-mantle` enforces separate IAM actions and quotas. Target Tier-2 Rust/Go Wasm adapter splices multimodal `BlobRef`s (`targeting FND-013`). | **Residency Fence:** Cross-Region Inference Profiles include `us.*`, `eu.*`, `apac.*`, and **`global.*`** — Tanpopo's Step-3 Residency Pruner unconditionally blocks `global.*` profiles whenever `DataRegion != GLOBAL` (`BRULE-013`). |
| **Microsoft Foundry / Azure OpenAI** (`@tanpopo/azure-openai`) | Modern GA `/openai/v1/*` (no `?api-version=`) + legacy `/openai/deployments/{slug}/*?api-version=YYYY-MM-DD` + `/anthropic/v1/messages`; `api-key` or **Entra ID** (`cognitiveservices.azure.com/.default`). | Body `model` carries customer deployment slug (`mapped to canonical_model_id via Layer-3 discovery FEAT-019`); Azure `RaiPolicy` can emit mid-stream `finish_reason: "content_filter"`. | Distinct residency & rate cards across `Global Standard`, `Data Zone Standard (EU/US)`, `Regional Standard`, and `PTU` (`BRULE-005`, `BRULE-006`). |
| **Self-Hosted & Sovereign Engines** (`vLLM`, `SGLang`, `NIM`, `llm-d`, `Ollama v0.40+`) | `/v1/*`, Ollama `/api/{chat,generate,embed,tags,show}`, `/v1/messages`; optional Bearer / mTLS. | Ollama `POST /api/show` exposes exact `capabilities[]` & `context_length`; `vLLM`/`SGLang`/`llm-d` benefit directly from Tanpopo's `SipHash` prefix affinity (`INN-07`). | **Ollama `*:cloud` Residency Fence (`targeting FND-013`):** Local Ollama daemons signed into `ollama.com` proxy `*:cloud` tags off-premises without a client key — blocked pre-egress under `ON_PREM` / regional policies (`BRULE-013`, `026`). |

### 2.1 Four-Layer Model Intelligence & Rate-Card Precedence (`BRULE-005..007`, `ADR-CAND-08` `PROPOSED`)

Effective model capabilities, deprecation metadata (`INN-02`, `FEAT-022`), and `Uint128Pico` (`10^-12 USD`) rate cards resolve prospectively in strict precedence without ever mutating historical `usage_settlements`:
1. **Layer 1 (Highest) — Sticky Negotiated Enterprise Override (`MANUAL_OVERRIDE`):** Per-org/connection EA discounts, PTU amortization, or explicit `custom_zero_cost = true` on-prem rates (`locked against feed overwrite`).
2. **Layer 2 — Account-Authenticated Entitlement Discovery (`PROVIDER_API`, `FEAT-019`):** Multi-step probes through `BlindHostCredentialBroker` establishing callable `ENTITLED` models (`BRULE-005`).
3. **Layer 3 — Signed Model Intelligence Pack & Opt-In `CATALOG_FEED` (`FEAT-018, 020`):** Offline Ed25519-signed baseline pack + optional `SSRFGuard` sync; unit-price swings `> ±25%` (`[DESIGN_PROPOSAL]`) or unexpected commercial `\$0` rates enter `QUARANTINED_PRICE_SWING` for FinOps review (`BRULE-007`).
4. **Layer 4 — Explicit Custom Admin Entry (`CUSTOM_ENTRY`):** Unpriced models fail closed (`422 model_pricing_unconfigured`) whenever enforced budgets apply (`BRULE-007`).

---

## 3. Bidirectional Realtime Architecture, Capability-Gated Admission & Rolling Drain (`FEAT-127, 036`, `DEC-CAND-07=B`, `DEC-CAND-23`, `ADR-CAND-23` `PROPOSED`)

### 3.1 Verified Provider Ephemeral-Token & Transport Asymmetry (`2026-11-28`)

Under `DEC-CAND-07=B` and `BRULE-008`, Tanpopo supports **both** `DIRECT_EPHEMERAL_BROKER` (`POST /v1/realtime/sessions`) and `GOVERNED_BIDI_PROXY` (`WSS /v1/realtime`), but **never promises inline security or duration controls that a direct client-to-provider socket cannot cryptographically enforce**:

| Enforcement Requirement | OpenAI Direct (`POST /v1/realtime/client_secrets`, `[VENDOR_CLAIM]`) | Gemini Live Direct (`v1beta auth_tokens`, `[VENDOR_CLAIM]`) | AWS Bedrock Direct (`InvokeModelWithBidirectionalStream`, `[VENDOR_CLAIM]`) | Tanpopo `GOVERNED_BIDI_PROXY` (`WSS /v1/realtime`, `[DESIGN_PROPOSAL]`) |
|---|---|---|---|---|
| **Browser-Safe Ephemeral Token Exists?** | **Yes** (`10..7200s` handshake TTL) | **Yes** (`new_session_expire_time`, `default 60s`) | **NO** (Requires AWS SigV4 / IAM credentials -> **`422` rejected**) | **Yes** (Authenticates via `vk_tp_*` / short-lived proxy ticket) |
| **Single-Use Handshake Enforcement (`uses = 1`)** | **No** (Secret can open **multiple sessions** until handshake TTL expires) | **Yes** (`uses = 1` supported natively) | N/A (`Unsupported`) | **Yes** (One-time atomic ticket consumption in Valkey/SQL) |
| **Hard Session Duration Cutoff** | **No** (Token expiry does **not** end established session; `60m` provider max) | **Yes** (`expire_time` bounds session, `default 30m`) | N/A (`Unsupported`) | **Yes** (Host timer severs socket at exact policy `max_session_ms`) |
| **Immutable Model, Instructions & Tool Lock** | **No** (Client can override via `session.update` frames!) | **Yes** (`live_connect_constraints` locks `setup` on `BidiGenerateContentConstrained`) | N/A (`Unsupported`) | **Yes** (Host intercepts & strips/rejects unauthorized `session.update` mutations) |
| **Inline Frame `BRULE-026` DLP, VPC Pinning & `< 5s` Kill-Switch Sever** | **No** (Media bypasses Tanpopo Data Plane) | **No** (Media bypasses Tanpopo Data Plane) | N/A (`Unsupported`) | **Yes** (All client/upstream frames traverse Tanpopo Host memory & `ActiveStreamRegistry`) |
| **Authoritative Mid-Session Metering** | **Delayed / Unguaranteed** (Client may disconnect without reporting usage) | **Delayed / Unguaranteed** | N/A (`Unsupported`) | **Yes** (Inline upstream usage events + host PCM millisecond/UTF-8 fallback `ESTIMATED`) |

**Deterministic Admission Rule (`BRULE-008`, `ADR-CAND-23` `PROPOSED`):**
- Requesting `mode = "DIRECT_EPHEMERAL_BROKER"` on AWS Bedrock (or any SigV4/static-key-only provider) fails closed with `HTTP 422 direct_broker_unsupported_by_provider`.
- Requesting `DIRECT_EPHEMERAL_BROKER` when route, project, or ancestor `ABAC` policy mandates **inline `BRULE-026` DLP**, **static VPC egress pinning**, **immediate `< 5s` mid-session revocation/kill-switch**, or **authoritative usage metering** fails closed (`HTTP 403 direct_broker_policy_violation`); on OpenAI, policies requiring **locked instructions/model/tools**, **single-use token binding**, or **session cutoff `< 60m`** likewise reject OpenAI direct mode (`422 direct_broker_constraint_unenforceable`) and instruct the caller to use `GOVERNED_BIDI_PROXY`.
- Allowed direct-broker issuances mint the shortest supported handshake TTL (`10..60s`), reserve worst-case `SESSION_ESCROW` (`60m` ceiling on OpenAI; `expire_time` ceiling on Gemini), and settle conservatively (`ACTUAL` if reconciled via provider usage API, else `UNRECONCILED` escrow retention until reconciliation per `BRULE-018`).

### 3.2 `GOVERNED_BIDI_PROXY` & Zero-Drop Rolling Drain (`FEAT-036, 127`, `RR-020`, `NFR-010`)

1. **Bidirectional Protocol Translation & Frame Holdback (`BRULE-026, 027`):**
   - Exposes `WSS /v1/realtime` (`OpenAI Realtime` & `Gemini Live` WebSocket dialects) and translates downstream WebSocket audio/event frames into AWS Bedrock HTTP/2 `InvokeModelWithBidirectionalStream` EventStream frames via `BlindHostCredentialBroker` `AWS_SIGV4` chunk signing.
   - Text/JSON tool-call arguments and transcript deltas pass through a UTF-8 rune-safe holdback buffer (`default 512 B` / turn-boundary gate). If a route policy mandates semantic/PII inspection on raw input audio and no local Tier-2/Tier-3 `GUARDRAIL_PROCESSOR` ASR gate is bound, admission fails closed (`422 audio_dlp_gate_required`) rather than streaming uninspected audio bytes (`BRULE-026`).
   - Bounded per-direction ring buffers (`64 KiB`) enforce TCP/WS read backpressure; `SESSION_ESCROW` renews in `60s` slices against `ADR-CAND-22` pod leases and severs the session (`TERMINATED_POLICY`, `LC-08`) immediately upon budget exhaustion, credential revocation, or extension quarantine.
2. **Zero-Drop `preStop` Readiness Fencing & Drain Protocol (`targeting RR-020`):**

```mermaid
sequenceDiagram
    participant K8s as "Orchestrator / SIGTERM"
    participant LB as "L4/L7 Load Balancer"
    participant PodA as "Draining DP Pod A"
    participant Client as "SSE / BiDi Client"
    participant PodB as "Healthy DP Pod B"

    K8s->>PodA: "SIGTERM received (t = 0s)"
    PodA->>PodA: "Flip /readyz -> 503 draining & cluster_nodes = MAINTENANCE_DRAINING"
    Note over PodA,LB: "--prestop-wait (5s default): --listen stays OPEN for LB propagation (fixes RR-020 1/575 race)"
    LB->>PodA: "Polls /readyz -> 503 (removes Pod A from pool)"
    Note over PodA,Client: "--drain-timeout (90s default): in-flight HTTP/SSE turns finish & settle Uint128Pico holds"
    PodA->>Client: "Long BiDi/MCP stream (> 80s): emit server.draining + resume_token"
    Client->>PodB: "Reconnects with resume_token / Last-Event-ID"
    PodA->>PodA: "Close --listen, then close --admin-listen, write STOPPED_TOMBSTONED (fixes FND-014)"
```

---

## 4. In-Boundary Tenant-Encrypted Staging & Multimodal Streaming (`DOM-21`, `FEAT-125, 126, 128, 129`, `DEC-CAND-25`, `ADR-CAND-25` `PROPOSED`, `ARCH-017`)

### 4.1 Zero-Outbound-Bytes Pre-Inspection Invariant (`BRULE-010, 026`)

Uploading to an external vendor's `/v1/files` API first and calling `DELETE` upon a guardrail hit is **unconditionally prohibited** (`BRULE-010`, `BRULE-026`). Every uploaded `/v1/files` object (`LC-07`, persisted in `tenant_staged_files`), `/v1/batches` input JSONL (`LC-06`), `/v1/ocr` document, and multimodal attachment `> 64 KiB` executes through Tanpopo's **`StagingStore`** (`ADR-CAND-25` `PROPOSED`):

```mermaid
flowchart LR
    Upload["Multipart / Stream Upload (/v1/files, /v1/ocr, /v1/audio)"]
    Scan["Streaming Boundary Inspector (Magic MIME, Zip-Bomb, 4KiB Cross-Chunk Overlap DLP/Canary, ICAP/Sidecar)"]
    AEAD["64 KiB (65,536 B) Chunked AES-256-GCM Sealer (Per-File DEK wrapped by Project DEK)"]
    Sink["tenant_staged_files + Staging Backend (Mode A Quota Dir | Mode C VPC Object Store)"]
    Quar["QUARANTINED_DLP (Zeroize File DEK, 0 External Bytes Sent, Redacted Incident)"]
    Ready["READY (fil_<26_base32> Handle Bound to org_id + project_id)"]
    Egress["Zero-Copy Decrypting Reader -> BlindHostCredentialBroker -> Provider"]

    Upload --> Scan
    Scan -- "Policy Violation" --> Quar
    Scan -- "Clean Chunks" --> AEAD --> Sink --> Ready --> Egress
```

1. **Chunked Envelope Encryption & Storage Backends (`ADR-CAND-25` `PROPOSED`):**
   - Incoming streams split into **`64 KiB` (`65,536`-byte) `AES-256-GCM` chunks** inspected across a **`4 KiB` cross-chunk overlap window** (catching split secrets/PII/canaries straddling chunk boundaries) and sealed in-flight with a unique `256`-bit `file_dek` (wrapped by the tenant's `Project DEK` in `tenant_staged_files`) with AAD `tanpopo:staging:v1 || org_id || project_id || file_id || chunk_seq || is_final_byte`, preventing cross-tenant swaps, chunk reordering, or silent truncation.
   - **`Mode A` Backend:** Local `0700` directory (`O_NOFOLLOW`, symlink-hardened like `internal/ops/backup`) enforcing per-project and global disk watermarks (`HTTP 507 staging_quota_exceeded`).
   - **`Mode C` Backend:** Customer-owned S3/GCS/MinIO bucket inside the authorized VPC boundary (never a third-party AI vendor bucket), retaining ciphertext only while keys stay in Tanpopo's KMS-backed Vault.
2. **Out-of-Sandbox `BlobRef` Splicing (`ARCH-017`, `runtime.proto`):**
   - Guest Tier-2 Wasm adapters (`<= 16 MiB` linear memory) receive compact `BlobRef` metadata (`blob_id`, `mime_type`, `byte_length`, `sha256_hex`) only; the Go host streams decrypted `StagingStore` / `blob.Store` bytes directly onto the `SSRFGuard`-verified socket.
3. **Batch & Multimodal Modality Completion (`BRULE-009, 018`):**
   - **`/v1/batches` (`FEAT-125`, `LC-06`):** Validates every JSONL line against route capabilities and `BRULE-026` *before* acquiring a durable `BATCH_ESCROW` (`ADR-CAND-22`) and dispatching upstream. Terminal states (`COMPLETED`, `FAILED`, `CANCELLED`, `EXPIRED`) idempotently settle **all incurred billable upstream work** (including non-cancellably continued or billed failed lines; conservative `SETTLED_UNRECONCILED` when upstream line usage is omitted) and release escrow **only** for verifiably zero-execution lines (`BRULE-018`).
   - **Image (`/v1/images/*`), Async Video (`/v1/videos/*`, `LC-08`), Speech/Audio (`/v1/audio/*`), and OCR (`/v1/ocr`) (`FEAT-128, 129`):** Independently gated by modality flags, metered in exact integer units (`image_pixels`, `audio_input_millis`, `audio_output_millis`, `video_duration_millis`, `tts_utf8_chars`, `search_grounding_queries`, `document_pages` — eliminating `runtime.proto:200-201` IEEE-754 `double` fields per `CONF-T03-03`), with post-response `BRULE-026` text redaction on STT transcripts and `/v1/ocr` markdown/layout blocks.

---

## 5. Governance-First Routing, Prefix Affinity, Resilience & Caching (`DOM-04, 05, 07`)

### 5.1 Deterministic 6-Step `Resolver` & Prefix Affinity (`BRULE-013, 024`, `INN-07`, `ADR-CAND-09` `PROPOSED`)

Live Data-Plane routing, `POST /admin/v1/routes/explain` (`FEAT-029`, targeting `DEF-028`), and historical `What-If` simulation (`INN-01`, `FEAT-139`) execute the **exact same pure-Go `Resolver.Resolve` kernel** over `atomic.Pointer[ConfigSnapshot]`:

| Step | Stage Type | Deterministic Evaluation Logic | Failure / Pruning Outcome |
|---:|---|---|---|
| **1** | **Hard Prune** | **Scope & Binding Ownership:** Verify `(org_id, project_id, env_id)` owns route and candidate deployments (`LC-03`). | Disqualify foreign/disabled bindings (`404 route_not_found` if none). |
| **2** | **Hard Prune** | **Health, Circuit & Quarantine Fence:** Exclude `QUARANTINED` extensions (`LC-18`), `DISABLED`/`DRAINING` connections (`LC-01`), and `OPEN` `SM-04` breakers (`unless half-open probe`). | Disqualify unhealthy targets (`targeting RR-018` quarantine failover precedence). |
| **3** | **Hard Prune** | **Data Residency, `ZDR` & `BAA` Fence:** Match deployment region & compliance flags against effective residency ceiling; block Bedrock `global.*` and Ollama `*:cloud` under regional/`ON_PREM` policies. | `403 residency_or_compliance_violation` if `0` targets survive. |
| **4** | **Hard Prune** | **Capability & Vector-Space Fence (`BRULE-001, 042`):** Require all request capabilities (`tools`, `strict_json_schema`, `vision`, `reasoning_signatures`, `embedding_space`). | `400 capability_not_supported` (`UI shows role-partitioned Primary vs Fallback warnings targeting DEF-050`). |
| **5** | **Hard Prune** | **Monotonic Hierarchical `ABAC` (`BRULE-029`, `ADR-CAND-09` `PROPOSED`):** Evaluate Turing-incomplete typed policy AST across `Enterprise -> Org -> OrgUnit -> Project -> Env -> Credential` (`FORBID > PERMIT`, target `< 0.5 ms p99` `[HYPOTHESIS]`). | `403 policy_forbid` with non-disclosing rule reference (`BRULE-030`). |
| **6** | **Dynamic Score** | **Preset / `SipHash` Affinity / SLO / Wasm Scorer:** Rank surviving governance-compliant targets via `COST_OPTIMIZED`, `LOWEST_TTFT`, `SWRR`, **Dual-Mode Prefix Affinity (`INN-07`, `FEAT-025`)**, or `ROUTING_STRATEGY` Tier-2 Wasm (`<= 1 ms`, `0` network, `FAIL_OPEN_TO_CORE_SCORER`). | Ordered `[Primary, Fallback_1, ..., Fallback_k]` execution plan. |

- **Privacy-Preserving Prefix/KV-Cache Affinity (`INN-07`, `FEAT-025, 046`, `BRULE-024`):** Normalizes system prompts + static tool definitions + leading `K` conversation blocks in RAM, computes `SipHash-2-4(tenant_ephemeral_salt, canonical_prefix)` (`0` prompt bytes persisted), and maps the 64-bit hash onto surviving deployments via **Bounded-Load Consistent Hashing** (`load cap c = 1.25`). Maximizes commercial prompt-cache hits (`Anthropic 5m/1h`, `OpenAI`, `Gemini`) and self-hosted `vLLM`/`SGLang`/`llm-d` KV-cache locality while spilling cleanly to secondary replicas when a GPU pool hits bulkhead limits.

### 5.2 Failover Fence, Retry Budgets, Budget-Held Hedging, Bulkheads & Caching (`FEAT-030..035, 044..046`)

1. **Pre-First-Token Failover & Cluster Retry-Storm Cap (`BRULE-014`):**
   - Cross-target failover executes **strictly before `1` content/tool delta byte is flushed** to the caller (`FMEA-01`). Once streaming begins, upstream drops emit a canonical SSE error event without synthetic `[DONE]` (`targeting DEF-027` 3-provider failover E2E).
   - Per-route and cluster-wide token-bucket **Retry Budgets** cap retry traffic at `<= 10%` (`[DESIGN_PROPOSAL]`) of base request volume (with `min_retries_per_sec` floor for low-RPS dev tenants) so upstream brownouts never trigger cascading retry amplification.
2. **Budget-Held `TTFT` Hedging & Shadow Canary (`FEAT-027, 035`, `BRULE-015`):**
   - Both are **disabled by default**. Enabling `TTFT` hedging reserves **both** primary and hedge leg `Uint128Pico` holds upfront; when the winning leg emits its first token, the loser leg socket is cancelled and settles **all incurred upstream tokens** (`ACTUAL` if reported, conservative `ESTIMATED`/`UNRECONCILED` if post-dispatch unknown, `RELEASED_ABORTED` **only** if hedge timer never fired or upstream verified zero execution per `BRULE-018`). Shadow traffic (`FEAT-027, 092`) debits a dedicated `max_shadow_budget` envelope and auto-halts cleanly on exhaustion.
3. **Hierarchical Noisy-Neighbor Bulkheads (`FEAT-034`, `BRULE-016`, `NFR-004`):**
   - Enforces concurrent stream, `RPM`, `TPM`, and `max_inflight_input_bytes` limits across `Org -> OrgUnit -> Project -> VirtualKey`, shedding `BATCH_BACKGROUND` and `EVAL_SHADOW` requests (`HTTP 429` + `Retry-After`) before impacting `INTERACTIVE_CRITICAL` traffic.
4. **Exact & Pluggable Semantic Response Caching (`FEAT-044..046`, `BRULE-021, 022`):**
   - **Exact Cache (`FEAT-044`):** Partitioned cryptographically by `(org_id, project_id, env_id, model, canonical_messages_sha256, tools_sha256, response_schema_sha256, residency_zone, policy_epoch)`, sealed with `Project DEK`, and updated to honor `X-Tanpopo-No-Cache` alongside `Cache-Control: no-store` (`remediating internal/ingress/cache/exact_cache.go:389` `[SOURCE_VERIFIED]`). Never caches tool-execution turns, stateful mutations, `ZDR` routes, or `temperature` above policy floor (`default 0.0`).
   - **Pluggable Semantic Cache (`FEAT-045`, `CACHE_STRATEGY` `#5`):** Opt-in per route; runs mandatory `BRULE-026` pre-egress secret/PII scrubbing **before** embedding generation or external vector lookup (`pgvector`, `Qdrant`, `Valkey-Search` via `BlindHostCredentialBroker` + `SSRFGuard`), enforces strict `(org_id, project_id)` index isolation (`0` cross-project sharing), verifies similarity floor + TTL + caller ACL compatibility on hit, and records `avoided_cost_pico_usd` and `avoided_latency_ms`.
