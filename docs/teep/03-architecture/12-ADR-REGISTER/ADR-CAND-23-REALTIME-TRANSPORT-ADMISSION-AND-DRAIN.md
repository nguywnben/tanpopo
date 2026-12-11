# ADR-CAND-23 — Dual-Mode Realtime Transport, Capability-Matrix Admission Gate & Two-Stage Rolling Drain

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-23` |
| **Upstream Decision ID** | `DEC-CAND-23` *(Bidirectional Realtime Proxy Transport, Capability-Based Direct-Broker Admission & Rolling-Drain Architecture — implementing `DEC-CAND-07=B`)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-036`, `FEAT-127` *(plus cross-cutting streaming governance on `FEAT-007`, `FEAT-053`, `FEAT-054`, `FEAT-058`, `FEAT-095`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-004`, `ARCH-008`, `ARCH-009`, `ARCH-012`, `ARCH-017` · `LC-04`, `LC-05`, `LC-08`, `LC-21` |
| **Impacted NFRs** | `NFR-001` (Gateway overhead), `NFR-003` (`p99 < 5.0 s` active-stream revocation), `NFR-010` (`0`-drop rolling upgrade for bounded turns), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `RR-020` (`1 / 575` = `0.17%` LB drain boundary drop), `FND-004`, `FND-013` (Bedrock `AWS_SIGV4` & binary EventStream), `FND-014` (`STOPPED_TOMBSTONED`), `FND-018`, `COND-PO-01`, `COND-PO-05` |
| **Preserved Business Rules** | `BRULE-001`, `BRULE-003`, `BRULE-008`, `BRULE-009`, `BRULE-018`, `BRULE-026`, `BRULE-027`, `BRULE-028` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline & Historical `QA-005` Evidence (`[SOURCE_VERIFIED]`)
In frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`):
1. **Absence of `/v1/realtime` Transport & Session Broker:** RC9 implements unidirectional HTTP Server-Sent Events (`internal/ingress/sse/`) for text streaming, but contains zero `RFC 6455` WebSocket bidirectional proxy, zero ephemeral realtime session-token broker, and zero AWS `application/vnd.amazon.eventstream` CRC32 binary frame codec (`ARCH-017`, `FND-013`, `[SOURCE_VERIFIED]`).
2. **Observed `0.17%` Rolling-Restart Drop (`RR-020`):** During historical `qa/qa-005-final-rc9` (`5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f`, `[SOURCE_VERIFIED]`) Round 6 HA rolling-upgrade testing, `1 / 575` (`0.17%`) active requests failed at the load-balancer endpoint removal boundary (`NFR-010`) because closing or rejecting new sockets immediately upon `SIGTERM` races against Kubernetes `Endpoints`/`EndpointSlice` and L7 load-balancer health-probe propagation (`typically 1–5 seconds`). Furthermore, stopped DP nodes deleted their `cluster_nodes` rows (`FND-014`), and long-lived `15–60 minute` realtime/MCP streams lacked an explicit drain-handoff protocol when exceeding finite pod `terminationGracePeriodSeconds`.

### 1.2 Locked `DEC-CAND-07=B` & `BRULE-008` Security Honesty Invariant
Under `DEC-CAND-07=B`, Tanpopo `v1.0.0` supports **both**:
1. **`DIRECT_EPHEMERAL_BROKER`:** Issuing constrained short-lived provider session tokens so latency-sensitive browser/mobile WebRTC/WebSocket clients connect directly to the upstream provider; and
2. **`GOVERNED_BIDI_PROXY`:** Full-duplex bidirectional WebSocket proxying through Tanpopo Data-Plane nodes.

However, **`BRULE-008` (`P0_SECURITY_HONESTY`)** locks a strict security boundary: **ephemeral connection-token expiration only bounds the initial handshake (`CONNECT_TOKEN_ISSUED`) and never terminates an already-established session**; moreover, providers differ sharply in whether direct tokens can lock model, system instructions, tool definitions, maximum session duration, or single-use consumption. Whenever an organization, project, or route policy requires inline DLP/guardrails (`BRULE-026`), VPC/CIDR egress pinning, mid-session revocation severing (`BRULE-028`), synchronous frame metering, or immutable model/instruction/tool constraints that the target provider cannot verifiably enforce in direct mode, Tanpopo **must deterministically reject `DIRECT_EPHEMERAL_BROKER` (`HTTP 422` / `403`)** rather than silently degrading security.

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Direct Ephemeral Token Broker Only (No BiDi Proxy) | Option 2: Governed WebSocket BiDi Proxy Only (Drop Direct Broker) | Option 3: Full In-Kernel WebRTC `ICE/DTLS/SRTP` Media Relay (`pion`) + WS Proxy | **Option 4 (`PROPOSED`): Capability-Gated Ephemeral Token Broker + `RFC 6455` WS -> Upstream WS / HTTP/2 EventStream BiDi Proxy + Two-Stage Rolling Drain** |
|---|---|---|---|---|
| **Security Honesty & `BRULE-008 / 026 / 028`** | **Fails:** Cannot support AWS Bedrock (`0` client token API), inline DLP, VPC egress pinning, or `< 5s` mid-session revocation (`NFR-003`). | Strong security, **violates `DEC-CAND-07=B`** product scope lock requiring constrained direct-broker support where policy permits. | Enforces inline controls, but introduces large UDP/DTLS/SRTP parser attack surface and audio codec transcoding complexity. | **100% Compliant:** Deterministic `RealtimeCapabilityMatrix` rejects unsafe direct requests (`422/403`); `GOVERNED_BIDI_PROXY` enforces `BlindHostCredentialBroker`, DLP windows, `< 5s` revoke severing, and Bedrock SigV4. |
| **Performance & Memory (`NFR-001`, `ARCH-017`)** | `0` DP media bandwidth after token issuance. | Low-overhead `32 KiB` frame forwarding (`~0.2–0.5 ms` LAN hop); adds `1` network leg for browser voice. | High CPU/RAM cost (`Opus <-> PCM16` transcoding per stream) degrades sibling LLM traffic (`NFR-004`). | **Optimal Dual Posture:** Sub-ms frame relay in `GOVERNED_BIDI_PROXY` (`<= 64 KiB` bounded per-socket ring buffers outside `16 MiB` Wasm arena); `0`-hop WebRTC available via `DIRECT_EPHEMERAL_BROKER` when policy allows. |
| **Dual-DB & `CGO_ENABLED=0` Portability (`NFR-017`)** | Portable. | Portable (`coder/websocket` or stdlib/x/net pure Go). | `Opus` audio transcoding typically requires `libopus` (`CGO`) or slow Wasm codecs, threatening `CGO_ENABLED=0`. | **100% `CGO_ENABLED=0` Pure Go:** `coder/websocket` (`MIT`) + pure-Go AWS `eventstream` CRC32 framing (`ARCH-017`) across Linux, macOS, and Windows. |
| **Rolling-Upgrade Survivability (`RR-020`, `NFR-010`)** | Handshake HTTP call only; active direct stream unaffected by pod restart (but unrevocable). | Naive `http.Server.Shutdown` drops LB race requests (`RR-020`) and abruptly kills `60m` sessions at timeout. | Complex UDP `ICE` restart choreography across K8s NATs. | **Zero-Drop Bounded Turns + Graceful Session Handoff:** `preStop` readiness fence (`5s`) fixes `RR-020` (`0` drops `<= drain_timeout`); structured `tanpopo.session.draining` + `resume_ticket` handles `15–60m` sessions cleanly. |
| **`Apache-2.0` Licensing (`NFR-018`)** | Clean. | Clean. | Clean (`MIT`), heavy dependency graph (`40+` transitive packages). | **Clean (`coder/websocket` `MIT` + Go stdlib `crypto/hmac`, `hash/crc32`).** |
| **Operational Complexity (`Mode A` vs `Mode C`/Air-Gap)** | Fails air-gapped on-prem voice models (`vLLM`/`Whisper` WS) that lack vendor token APIs. | Standard single TCP port (`--listen :8080`), L7 ingress compatible. | Requires public UDP port ranges (`10000–20000/udp`) and `STUN`/`TURN` servers (`breaks Mode A simplicity`). | **Zero Extra Ports:** Multiplexes cleanly over existing `--listen` HTTP/1.1 Upgrade & HTTP/2 listener in `Mode A..F`. |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

### 3.1 Dated Primary-Source Provider Protocol Audit (`Verified 2026-11-28`)
Direct primary-source verification across the three flagship realtime voice/multimodal providers confirms severe **capability asymmetry** (`[VENDOR_CLAIM]` / upstream API specifications as of `2026-11-28`):

| Capability Dimension | OpenAI Realtime (`POST /v1/realtime/client_secrets` -> WebRTC / WS) | Google Gemini Live (`auth_tokens` `v1beta` -> `BidiGenerateContentConstrained` WS) | AWS Bedrock Nova Sonic (`InvokeModelWithBidirectionalStream` HTTP/2 EventStream) |
|---|---|---|---|
| **Ephemeral Client Token API Exists?** | **Yes** (`ek_*` client secret, `expires_after.seconds <= 7200`). | **Yes** (`auth_tokens`, `v1alpha`/`v1beta` constrained endpoint). | **No (`0` client secret API; requires IAM `SigV4` signing over HTTP/2).** |
| **Single-Use Handshake Lock (`uses == 1`)?** | **No** — client can open **multiple** concurrent sessions until `expires_at` elapses! | **Yes** — `uses = 1` enforced server-side alongside `new_session_expire_time`. | N/A (`Proxy-only`). |
| **Server-Locked Model / Instructions / Tools?** | **No** — direct client can send `session.update` mutating `instructions`, `tools`, and `voice` post-connect! | **Yes** — `live_connect_constraints` + `bidi_generate_content_setup` locks model/system instructions/tools server-side. | **Yes (via Tanpopo `GOVERNED_BIDI_PROXY` filtering client setup frames).** |
| **Hard Server-Enforced Session Cutoff?** | Provider max cap (`60m`), **not** tied to `client_secret` handshake `expires_after`. | **Yes** — `expire_time` terminates established constrained session at deadline. | **Yes** — Tanpopo proxy enforces exact `max_session_duration_ms` & budget cutoff. |
| **Inline DLP (`BRULE-026`), VPC Pinning & `< 5s` Revoke (`BRULE-028`)?** | **Impossible in Direct Mode.** | **Impossible in Direct Mode.** | **Enforced in `GOVERNED_BIDI_PROXY`.** |
| **Authoritative Post-Session Usage Retrieval by Gateway?** | **Not guaranteed** on direct WebRTC without client cooperation (client owns data channel). | **Not guaranteed** on direct browser WS without proxy tap. | **Authoritative via Tanpopo proxy stream settlement.** |

### 3.2 `SPIKE-T03-06` Streaming Frame Holdback & `[DESIGN_PROPOSAL]` Capability-Gate Vectors ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md))
- Empirically verified in `SPIKE-T03-06` (`streaming_split_secret_outbound_bytes: 0`, `streaming_utf8_multibyte_split_preserved: true`, **`[RUNTIME_VERIFIED_IN_PROCESS_MODEL]`**) that a `24`-byte UTF-8 rune-safe holdback buffer intercepts secrets split across streaming chunk boundaries with **`0` leaked outbound bytes** (`powering GOVERNED_BIDI_PROXY frame inspection`; live Kubernetes rolling-restart LB drain validation remains **`[UNVERIFIED]`** until post-`TEEP-05` HA certification).
- Derived from `SPIKE-T03-07`'s primary-source provider matrix (`§3.1`), the deterministic `RealtimeCapabilityMatrix` (`§4.1` `[DESIGN_PROPOSAL]`, specified in `TEEP-04` and verified in post-`TEEP-05` E2E gates) rejects unsafe `DIRECT_EPHEMERAL_BROKER` requests (`HTTP 422 realtime_direct_mode_policy_incompatible`) whenever route/org policy mandates `require_inline_dlp`, `require_immutable_instructions` (`OpenAI session.update gap`), `require_single_use_token` (`OpenAI multi-use gap`), `require_mid_session_revocation`, `require_authoritative_metering`, `require_vpc_egress_pinning`, or AWS Bedrock (`HTTP 422 provider_lacks_ephemeral_token_api`).

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We select **Option 4**: a **Dual-Mode Realtime Engine** combining (1) a strictly gated `POST /v1/realtime/sessions` constrained token broker, (2) a full-duplex `GET /v1/realtime` (`RFC 6455` WebSocket) `GOVERNED_BIDI_PROXY` bridging upstream WebSockets and AWS HTTP/2 `eventstream` connections, (3) conservative `SESSION_ESCROW` accounting, and (4) a Two-Stage Rolling-Drain & Session-Handoff protocol (`resolving RR-020`).

### 4.1 Deterministic `BRULE-008` Capability-Matrix Admission Gate
Every adapter manifest (`extension.yaml`) declares a static, host-verified `realtime_capabilities` descriptor (never trusting dynamic client assertions):

```json
{
  "supports_direct_ephemeral_token": true,
  "direct_locks_single_use": false,
  "direct_locks_model": false,
  "direct_locks_instructions": false,
  "direct_locks_tools": false,
  "direct_enforces_session_cutoff": false,
  "direct_reports_server_side_usage": false,
  "supports_governed_bidi_proxy": true,
  "upstream_transport": "WEBSOCKET_JSON"
}
```

**Mandatory Host Gate (`internal/ingress/realtime/gate.go`):** `POST /v1/realtime/sessions` (`mode = "DIRECT_EPHEMERAL_BROKER"`) is permitted **if and only if**:
1. The route/org explicitly enables `allow_direct_ephemeral_broker = true` (default is `false` -> `GOVERNED_BIDI_PROXY`).
2. Active org/project/route policies have **`0` inline `BRULE-026` payload DLP/redaction rules**, **`0` mandatory system preambles (`FEAT-089`)** (unless `direct_locks_instructions == true`), **`0` pinned tool-grant restrictions** (unless `direct_locks_tools == true`), **`0` VPC CIDR-pinned private egress requirements**, and explicitly accept **`SESSION_ESCROW` ceiling settlement** when `direct_reports_server_side_usage == false`.
3. Otherwise, Tanpopo deterministically rejects direct brokering prior to upstream credential use with `HTTP 422 realtime_direct_mode_capability_mismatch` (returning the exact list of unsatisfied policy controls and advising `GOVERNED_BIDI_PROXY`).

### 4.2 `GOVERNED_BIDI_PROXY` Frame Pipeline, DLP Holdback & `SESSION_ESCROW`
1. **Transport & Protocol Normalization:**
   - Downstream clients connect via `wss://<gateway>/v1/realtime?model=<slug>` (`Authorization: Bearer vk_tp_*` or `Sec-WebSocket-Protocol` subprotocol bearer; `Origin` checked when browser cookies/headers are present).
   - Upstream leg dials exclusively via `SSRFGuardDialer` (`ARCH-009`) + `BlindHostCredentialBroker` (`ARCH-008`) — upgrading to upstream `RFC 6455` WebSocket (OpenAI, Gemini Live, vLLM) or opening an HTTP/2 `application/vnd.amazon.eventstream` bidirectional stream signed via host-side `AWS_SIGV4` (Bedrock Nova Sonic, `ARCH-017`).
   - Bounded backpressure: per-direction `64 KiB` pooled ring buffers (`clear(buf)` zeroized on close per `ARCH-007`); slow readers exceeding `write_stall_timeout_ms` (`10s` default) close cleanly (`1008 Policy Violation` / `1011`) rather than growing unbounded Go heap.
2. **Pre-Egress Confidentiality & Turn-Window Buffering (`BRULE-026`, `BRULE-027`):**
   - Client control frames (`session.update`, `realtimeInput` setup, `conversation.item.create`, `tool_result`) are parsed and validated **synchronously in host memory before `1` byte forwards upstream**: unauthorized `instructions`/`tools`/`model` overrides are rejected (`error` frame + audit event), and text/JSON payloads run full `BRULE-026` secret/PII inspection.
   - For raw PCM/Opus audio frames: if a route policy mandates content-level PII/secret redaction (`BRULE-026`) that cannot be verified on raw un-transcribed audio bytes prior to external egress, **admission fails closed (`HTTP 422 binary_audio_pre_egress_inspection_unsupported`) unless routed to an authorized in-boundary STT->LLM->TTS pipeline or a ZDR/BAA-compliant deployment explicitly authorized for raw audio** (`preserving BRULE-026 zero-prohibited-bytes honesty`). Output text/transcript deltas buffer in UTF-8 rune-safe windows (`BRULE-027`).
3. **Active Revocation (`BRULE-028`, `NFR-003`) & `SESSION_ESCROW` (`LC-08`, `BRULE-018`):**
   - Active proxy sockets register in a pod-local `ActiveStreamRegistry` indexed by `(org_id, principal_id, virtual_key_id, extension_id)`. Upon Valkey `REVOKE` / `KILL_SWITCH` / `SCIM_DEACTIVATE` broadcast, matching WebSockets send close code `4401 session_revoked` and sever both downstream and upstream TCP/TLS sockets in `< 5.0 s` `p99` (`[HYPOTHESIS]`).
   - `SESSION_ESCROW` (`ADR-CAND-22`) reserves an initial rolling `5`-minute worst-case audio/token tranche in `budget_escrows`, auto-extending per turn while budget remains (`terminating with 4429 budget_exhausted on cap`). For `DIRECT_EPHEMERAL_BROKER` sessions where upstream server-side usage cannot be queried post-session, Tanpopo settles conservative `SETTLED_ESTIMATED` / `SETTLED_UNRECONCILED` spend bounded by the issued token's max session envelope (never silently settling \$0 on redeemed tokens, per `BRULE-018`).

### 4.3 Two-Stage Zero-Drop Rolling Drain & Long-Session Handoff (`RR-020`, `NFR-010`)

```mermaid
sequenceDiagram
    autonumber
    participant K8s as Orchestrator / Load Balancer
    participant PodA as Draining DP Pod A
    participant Client as Streaming SSE / Realtime WS Client
    participant Store as Shared SQL / Valkey State
    participant PodB as Healthy DP Pod B

    K8s->>PodA: SIGTERM received (Rolling Upgrade)
    Note over PodA: Stage 1: Readiness Fence (--prestop-wait = 5s)<br/>1. /readyz -> HTTP 503 "draining"<br/>2. cluster_nodes.state -> 'MAINTENANCE_DRAINING'<br/>3. --listen KEEPS ACCEPTING in-flight LB race requests!
    K8s->>PodA: /readyz probe -> 503 (PodA removed from LB pool)
    Note over PodA: Stage 2: Bounded Turn Drain (--drain-timeout = 90s..300s)<br/>Stop accepting NEW connections on --listen;<br/>All HTTP / SSE / Batch turns <= drain_timeout finish 100% (0 drops)
    alt Long-Lived Realtime WS / MCP Stream Still Open at T_deadline - 15s (or Next Turn Boundary)
        PodA->>Store: Checkpoint encrypted session state + settle incurred turn spend (LC-08)
        PodA->>Client: Control Frame: {"type":"tanpopo.session.draining","resume_ticket":"rst_...","deadline_ms":...}
        Client->>PodB: Reconnect WSS /v1/realtime?resume_ticket=rst_...
        PodB->>Store: Claim single-use rst_... + attach remaining SESSION_ESCROW
        PodB-->>Client: Session Resumed Seamlessly (0 dropped audio turns, 0 double-charge)
        PodA->>Client: WS Close 1001 Going Away
    end
    PodA->>Store: Flush final settlement batch +valkey_hold_checkpoints + cluster_nodes = 'STOPPED_TOMBSTONED'
    PodA-->>K8s: Exit 0 (Clean Shutdown)
```

- **Why Both Stages Are Required (`Architectural Honesty`):**
  1. **Stage 1 (`--prestop-wait`, default `5s`):** Targets elimination of the historical `QA-005` `RR-020` `1 / 575` LB endpoint propagation race (`[SOURCE_VERIFIED]`, `[UNVERIFIED]` at multi-node K8s runtime in `TEEP-03`) by decoupling `/readyz -> 503` from `net.Listener.Close()`.
  2. **Stage 2 (`--drain-timeout`, default `90s`, configurable up to `300s` matching K8s `terminationGracePeriodSeconds`):** Guarantees **`0` dropped requests (`100.00%` completion, `NFR-010`) for all bounded HTTP, SSE, and batch turns `<= drain_timeout`**. Because `15–60 minute` interactive voice WebSockets and idle `/mcp` SSE streams can outlive any finite `90–300s` container drain budget, the explicit **`tanpopo.session.draining` + single-use HMAC `resume_ticket`** handoff at turn boundaries prevents mid-sentence truncation without wedging rolling deployments for `60` minutes.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Enforces `BRULE-008` and `BRULE-026` with zero security theater: operators and compliance auditors see exact machine-enforced distinctions between `DIRECT_EPHEMERAL_BROKER` and `GOVERNED_BIDI_PROXY`, and AWS Bedrock Nova Sonic works out-of-the-box via host-side `SigV4` HTTP/2 EventStream bridging (`FND-013`).
  - Eliminates the `RR-020` rolling-restart LB race drop while preventing stopped DP pods from producing false-green `0`-DP cluster readiness (`STOPPED_TOMBSTONED`, `FND-014`).
- **Explicit Trade-Offs & Residual Risks:**
  - *Added Network Hop in `GOVERNED_BIDI_PROXY`:* Proxying audio WebSockets adds `1` client-to-Tanpopo-to-provider hop (`typically +2–15 ms` regional RTT `[HYPOTHESIS]`) compared to browser-direct WebRTC; latency-critical consumer voice apps without inline DLP/revocation policies can explicitly opt into `DIRECT_EPHEMERAL_BROKER` on supported providers (e.g., Gemini Live constrained single-use tokens).
  - *Client Cooperation for `> drain_timeout` WebSocket Reconnect:* Standard OpenAI/Gemini raw WebSocket SDKs that ignore `tanpopo.session.draining` + `1001 Going Away` after `--drain-timeout` (`90–300s`) must use standard client auto-reconnect logic; Tanpopo's official SDK helpers and Playground handle `resume_ticket` transparently.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, engineering must **halt and escalate a formal Change Request** if any of the following falsification triggers occur:
1. **Rolling-Upgrade Drop Regression (`NFR-010`, `RR-020`):** A `4`-pod HA rolling restart under `2,000 RPS` mixed HTTP + bounded SSE streaming (`turns <= 60s`, `--prestop-wait=5s`, `--drain-timeout=90s`) records **`> 0` dropped requests** (`target: 0 / N drops`).
2. **Direct-Broker Policy Bypass (`BRULE-008`, `BRULE-026`):** Any policy combination requiring inline DLP, mandatory un-locked instructions/tools, VPC egress pinning, or `< 5s` revocation succeeds in minting a `DIRECT_EPHEMERAL_BROKER` token instead of returning `HTTP 422`/`403`.
3. **Revocation Latency Breach (`NFR-003`):** Revoking a Virtual Key or triggering `SCIM active=false` fails to sever an active `GOVERNED_BIDI_PROXY` WebSocket across a multi-pod cluster within `p99 < 5.0 s` (`[HYPOTHESIS]`).
4. **Memory / Goroutine Leak Under Stall:** Fuzzing or `1,000`-concurrent stalled-client WebSocket soak tests leak goroutines after `write_stall_timeout_ms` or exceed `128 KiB` host buffer memory per idle/proxied connection.
