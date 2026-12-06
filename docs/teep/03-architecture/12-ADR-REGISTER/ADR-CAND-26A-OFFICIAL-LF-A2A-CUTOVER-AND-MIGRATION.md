# ADR-CAND-26A — Clean Cutover to Official Linux Foundation `A2A v1.0.0` Standard, Event-Driven SSE & Reversible RC9 Migration

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-26A` |
| **Upstream Decision ID** | `DEC-CAND-26` *(Parent Technical Decision ID, decomposed into `ADR-CAND-26A` & `ADR-CAND-26B` — implementing locked Strategic Decision `DEC-CAND-05=A`)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-083`, `FEAT-085` *(plus protocol & lineage alignment across `FEAT-084`, `FEAT-086`, `FEAT-087`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-002`, `ARCH-004`, `ARCH-008`, `ARCH-009`, `ARCH-012`, `ARCH-016` · `LC-05`, `LC-15` |
| **Impacted NFRs** | `NFR-001` (Cluster throughput & event-driven SSE), `NFR-003` (`< 5 s` stream revocation), `NFR-012` (Air-gap), `NFR-016` (`OpenAPI == router` & dual-DB parity), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `DEF-085` (Zero-hold `A2A` sub-budget carving regression guard), `PG-012` (`A2A` plane Virtual Key preselect/scoping), `FND-011`, `COND-PO-05` |
| **Preserved Business Rules** | `BRULE-018`, `BRULE-020`, `BRULE-026`, `BRULE-030`, `BRULE-040` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]`)
Inspection of frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`) in `internal/ingress/a2a/task_coordinator.go`, `internal/ingress/a2a/registry.go`, and `db/migrations/sqlite/0022_a2a_plane.sql` (`[SOURCE_VERIFIED]`) reveals four pre-standard experimental artifacts:
1. **Experimental Pre-Standard Wire Paths & Payloads:** `task_coordinator.go:381-384` mounts `/.well-known/agent.json`, `POST /a2a/tasks`, `GET /a2a/tasks/{id}`, `POST /a2a/tasks/{id}/cancel`, `POST /a2a/tasks/{id}/resume`, and `POST /a2a/tasks/{id}/transition` using custom bespoke DTOs (`TaskCreateRequest`, `ResumeTaskRequest`, `input_parts`) incompatible with official Linux Foundation `A2A` SDKs (`a2a-python`, `a2a-js`, `a2a-go`, `a2a-java`).
2. **`1`-Second SQL Polling Loop Per Open Stream:** `task_coordinator.go:658` executes `poll := time.NewTicker(1 * time.Second)` issuing repeated relational `SELECT` queries for every connected SSE task watcher (`O(N_streams)` SQL queries/second).
3. **Incomplete Task Lifecycle & Unsigned Agent Cards:** `0022_a2a_plane.sql:46-54` constrains `a2a_tasks.state` to `('SUBMITTED', 'WORKING', 'INPUT_REQUIRED', 'COMPLETED', 'FAILED', 'CANCELED')`, omitting official `TASK_STATE_AUTH_REQUIRED` and `TASK_STATE_REJECTED`, lacking `context_id` multi-turn session grouping, and serving unsigned `agent_card_json` blobs without `RFC 8785 JCS + JWS` `signatures[]`.
4. **Preserved RC9 Security & Financial Strengths:** RC9 already enforces hop-count bounds (`1..5`), `call_chain_ids_json` cycle detection, `DEF-085` rejection of zero-hold sub-budget carving (`round5_def_regressions_test.go`), residency matching (`enforced_region`), and `BlindHostCredentialBroker` + `SSRFGuardDialer` mediation — all of which **must be preserved 100%** across the wire cutover.

### 1.2 Locked `DEC-CAND-05=A` & `BRULE-040` Mandate
Under `DEC-CAND-05=A` (*Clean Cutover to Official A2A Standard Before v1.0.0 GA*), Tanpopo `v1.0.0` must:
- Eliminate `100%` of pre-GA `/a2a/tasks` and `/.well-known/agent.json` protocol debt before `v1.0.0` GA;
- Revalidate and pin the exact normative Linux Foundation `A2A` specification version and wire bindings; and
- Provide a **deterministic, reversible data migration** for pre-GA `agent_endpoints` and `a2a_tasks` rows (including historical `usage_settlements` and backup-restore drill reversibility).

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Retain RC9 `/a2a/tasks` + `/.well-known/agent.json` | Option 2: Dual-Serve Legacy `/a2a/tasks` Alongside Official LF `A2A` Indefinitely | Option 3: Official LF `A2A v1.0.0` gRPC-Only Binding | **Option 4 (`PROPOSED`): Clean Cutover to Official LF `A2A v1.0.0` (`HTTP+JSON/REST` + `JSON-RPC 2.0` + `SSE`) + Event-Driven Wakeup + Reversible Expand-Migrate-Contract** |
|---|---|---|---|---|
| **Standards Interoperability & `DEC-CAND-05=A`** | **Violates `DEC-CAND-05=A`:** Incompatible with every official LF `A2A` client SDK. | **Violates `DEC-CAND-05=A`:** Carries permanent pre-GA route/OpenAPI/auth maintenance debt into `v1.0.0`. | Partial: browser/JS and lightweight HTTP agents frequently lack gRPC/HTTP2 trailers across L7 proxies. | **100% Interoperable & Debt-Free:** Implements normative LF `A2A v1.0.0` `HTTP+JSON` + `JSON-RPC 2.0` + `SSE` + `/.well-known/agent-card.json` (`A2A-Version: 1.0`); legacy paths return clean `410 Gone` pointer. |
| **Security, Provenance & `BRULE-026, 040`** | Unsigned `agent.json`; custom `resume`/`transition` surface widens state-forgery attack surface. | Doubled ingress surface to fuzz and audit (`NFR-016`). | Strong typing, complex L7 WAF/DLP inspection. | **Signed `JCS+JWS` Agent Cards + Pre-Egress `BRULE-026` DLP:** Reuses Tanpopo `RFC 8785 JCS` kernel for `AgentCardSignature`, enforces `A2A` plane VKeys (`PG-012`), `SSRFGuard` push webhooks (`FEAT-086`), and signed causal tree budgets (`FEAT-087`). |
| **Performance & Scalability (`NFR-001`)** | `1s` SQL polling loop (`task_coordinator.go:658`) hammers DB at `1,000+` active tasks. | Same `1s` polling unless rewritten. | Streaming HTTP/2, requires separate gRPC mux framing. | **Zero-Poll Event-Driven SSE:** Valkey Pub/Sub + PG `LISTEN/NOTIFY` + in-process `Mode A` broker wakes `SubscribeToTask` / `message:stream` in `< 2 ms` (`[HYPOTHESIS]`, `0` idle SQL polls). |
| **Migration & Backup Reversibility (`ARCH-012`)** | None. | Messy dual-state translation. | Drops HTTP semantics. | **Deterministic & Reversible:** Lossless `0022` -> `v1.0.0` column expansion preserving `legacy_rc9_agent_card_backup_json` and `100%` of `settled_cost_micros` / `usage_settlements` FK integrity. |
| **`CGO_ENABLED=0` & `Apache-2.0` (`NFR-017, 018`)** | Clean. | Clean. | Clean (`grpc-go` `Apache-2.0`), adds binary weight. | **Clean (`100%` Go stdlib `net/http` + internal `jcs`/`jws`, `0` extra runtime dependencies).** |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **Dated Primary-Source Normative Revalidation (`Verified 2026-11-28`, `[EXTERNAL_PRIMARY_VERIFIED]` — [`SPIKE-T03-07`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-07-DATED-PROTOCOL-AND-PROVIDER-VERIFICATION.md)):**
   - Inspected the official Linux Foundation `a2aproject/A2A` specification repository (`specification/a2a.proto`, JSON Schema, and `HTTP+JSON` / `JSON-RPC` transport bindings):
     - **Authoritative Stable Release Version:** **`A2A v1.0.0`** (`A2A-Version: 1.0` HTTP header; no `v1.0.1` normative tag published as of `2026-11-28`; minor `1.0.x` additive revisions remain header-compatible under `A2A-Version: 1.0`).
     - **Discovery Contract:** `/.well-known/agent-card.json` (replacing RC`0.2` `/.well-known/agent.json`), plus authenticated `GET /extendedAgentCard` (`GetAuthenticatedExtendedCard`). `AgentCard.signatures[]` specifies `JWS` (`RFC 7515`) over **`RFC 8785` (`JCS`) canonicalized `AgentCard` JSON** (with `signatures` omitted during canonicalization).
     - **Unified Content Model:** Replaces distinct `TextPart`/`FilePart`/`DataPart` wrapper classes with a unified `Part` object (`oneof content { text, raw, url, data }` + `mediaType`, `filename`, `metadata`).
     - **Canonical `TaskState` Enum (`SCREAMING_SNAKE_CASE`):** `TASK_STATE_UNSPECIFIED`, `TASK_STATE_SUBMITTED`, `TASK_STATE_WORKING`, `TASK_STATE_COMPLETED`, `TASK_STATE_FAILED`, `TASK_STATE_CANCELED`, `TASK_STATE_INPUT_REQUIRED`, `TASK_STATE_REJECTED`, `TASK_STATE_AUTH_REQUIRED`.
     - **Multi-Turn Continuation:** Replaces custom `/a2a/tasks/{id}/resume` with standard `SendMessage` / `SendStreamingMessage` supplying the existing `taskId` and `contextId` while the task is in `TASK_STATE_INPUT_REQUIRED` or `TASK_STATE_AUTH_REQUIRED`.

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We select **Option 4**: a **Clean Cutover to Official Linux Foundation `A2A v1.0.0`** supporting both **HTTP+JSON/REST** and **JSON-RPC 2.0** wire bindings over a single event-driven `TaskCoordinator` kernel.

### 4.1 Normative `A2A v1.0.0` Wire Surface Mounted on Plane 3 (`--listen`)
All Plane 3 `A2A` routes require an `A2A`-plane-authorized Virtual Key (`vk_tp_*`, `PG-012`) or `RFC 8693` OBO delegated JWT and validate `A2A-Version: 1.0` (defaulting to `1.0` when omitted; rejecting unsupported major versions with `HTTP 400 VersionNotSupportedError`). Matching `DOC-08`, Tanpopo supports **both**:
1. **Multi-Agent Scoped Base URLs:** `/a2a/{projectSlug}/{agentSlug}/message:send` (`...`, advertised explicitly as the canonical `supportedInterfaces[].url` inside each agent's `/.well-known/agent-card.json`), **AND**
2. **Root & Tenant-Default Bindings:** Root `/message:send` (`/message:stream`, `/tasks/{id}`, `/tasks/{id}:cancel`, `/extendedAgentCard`, `/.well-known/agent-card.json`) and tenant-prefixed `/{tenant}/message:send` whenever a default gateway-level or project/tenant-bound `vk_tp_*` default agent is configured, so zero-prefix LF `A2A v1.0.0` clients interoperate without custom URL path rewriting:

| Official `A2A v1.0.0` Operation | `HTTP+JSON/REST` Binding (`Root / /{tenant} / /a2a/{projectSlug}/{agentSlug}`) | `JSON-RPC 2.0` Method (`POST <interfaceUrl>`) | Security, FinOps & Governance Enforcement |
|---|---|---|---|
| **Public / Scoped Agent Card** | `GET /.well-known/agent-card.json` & `GET /a2a/{projectSlug}/{agentSlug}/.well-known/agent-card.json` | N/A (HTTPS GET discovery) | Returns `AgentCard` (`supportedInterfaces[].url` pointing to the bound root, `/{tenant}`, or `/a2a/{projectSlug}/{agentSlug}` interface) signed with org/instance `Ed25519` `JWS` (`alg: "EdDSA"`) over `RFC 8785 JCS` bytes; non-disclosing `404` across tenants (`BRULE-030`). |
| **Extended Agent Card** | `GET /extendedAgentCard` *(or scoped `.../extendedAgentCard`)* | `GetAuthenticatedExtendedCard` | Requires `A2A` plane credential + `ABAC` grant (`FEAT-084`). |
| **Send Message (Sync / Poll / Multi-Turn Resume)** | `POST /message:send` *(or `/{tenant}/message:send`, `/a2a/{projectSlug}/{agentSlug}/message:send`)* | `SendMessage` | Runs `BRULE-026` pre-egress DLP on all `Part`s (`url` parts obey `RemoteMediaPolicy` / `SSRFGuardDialer`), enforces hop ceiling & cycle check (`BRULE-040`), reserves carved `A2A_TREE_ESCROW` (`DEF-085` zero-hold rejected `400`), and mediates upstream auth via `BlindHostCredentialBroker`. |
| **Send Streaming Message (SSE)** | `POST /message:stream` *(or scoped `.../message:stream`)* | `SendStreamingMessage` | Streams `StreamResponse` (`task` \| `message` \| `statusUpdate` \| `artifactUpdate`) via event-driven Pub/Sub + `BRULE-027` UTF-8 window guardrails; severs in `< 5s` on revoke (`BRULE-028`). |
| **Get / List Tasks** | `GET /tasks/{id}`, `GET /tasks` *(or scoped `.../tasks*`)* | `GetTask`, `ListTasks` | Strict `(org_id, project_id, caller_scope)` IDOR fence (`preserving a2a_test.go:336`). |
| **Cancel Task & Descendant Tree** | `POST /tasks/{id}:cancel` *(or scoped `.../tasks/{id}:cancel`)* | `CancelTask` | Propagates cancellation down `parent_task_id` descendant tree (`0027_a2a_cancel_propagation.sql` + `FEAT-087`), settling **all incurred billable upstream work** (`ACTUAL`/`ESTIMATED`/`UNRECONCILED`, `BRULE-018`). |
| **Subscribe To Active Task (SSE)** | `POST` or `GET /tasks/{id}:subscribe` *(or scoped `.../tasks/{id}:subscribe`)* | `SubscribeToTask` | Event-driven Valkey/PG `LISTEN` subscription (`0` `1s` SQL polling). |
| **Push Notification Webhooks** | `POST/GET/DELETE /tasks/{id}/pushNotificationConfigs` *(or scoped)* | `Create/Get/List/DeleteTaskPushNotificationConfig` | Validates callback domain against `allowed_a2a_callback_domains` (`FEAT-086`), `SSRFGuardDialer`, `BRULE-026` payload DLP, and dispatches via `ARCH-016` HMAC-signed transactional outbox. |

- **Retirement of Legacy RC9 Endpoints:** Requests to `/a2a/tasks*` or `/.well-known/agent.json` return `HTTP 410 Gone` (`application/problem+json` / `google.rpc.Status` code `FAILED_PRECONDITION`, reason `a2a_pre_ga_endpoint_retired`) with no legacy handler execution.

### 4.2 Signed Causal Hop-Lineage Envelope (`BRULE-020`, `BRULE-040`, `FEAT-087`)
Across `LLM <-> MCP <-> A2A` hops, Tanpopo attaches and verifies an HMAC/Ed25519-authenticated `X-Tanpopo-Causal-Envelope` header (plus W3C `traceparent`):
```json
{
  "causal_root_id": "trc_01j8x9...",
  "parent_span_kind": "A2A_TASK",
  "parent_task_id": "tsk_01j8x9...",
  "visited_agent_ids": ["agt_alpha", "agt_beta"],
  "hop_count": 2,
  "max_hops_remaining": 3,
  "deadline_epoch_ms": 1795920060000,
  "remaining_tree_budget_picos": "00000000000000000000000001500000000000",
  "remaining_tree_budget_micros": 1500000
}
```
Any hop where `target_agent_id` is already in `visited_agent_ids` (`cycle`), `max_hops_remaining == 0`, `now >= deadline_epoch_ms`, or `carved_sub_budget > remaining_tree_budget` fails deterministically before egress (`HTTP 400 delegation_depth_exceeded` / `429 tree_budget_exhausted`), and `usage_settlements` tags `is_leaf_execution` vs `causal_root_id` so FinOps invoices never double-count parent and child tasks (`BRULE-020`).

### 4.3 Deterministic, Reversible RC9 Data Migration (`ARCH-012`, `DEC-CAND-05=A`)

```sql
-- Expand-Migrate-Contract Migration (SQLite WAL & PostgreSQL 16 FORCE RLS)
ALTER TABLE agent_endpoints
    ADD COLUMN a2a_spec_version VARCHAR(16) NOT NULL DEFAULT '1.0';
ALTER TABLE agent_endpoints
    ADD COLUMN card_jcs_sha256 CHAR(64);
ALTER TABLE agent_endpoints
    ADD COLUMN card_jws_signatures_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agent_endpoints
    ADD COLUMN allowed_callback_domains_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agent_endpoints
    ADD COLUMN legacy_rc9_agent_card_backup_json TEXT; -- Preserves exact pre-cutover JSON for reversible backup drills

ALTER TABLE a2a_tasks
    ADD COLUMN context_id VARCHAR(64);
ALTER TABLE a2a_tasks
    ADD COLUMN causal_root_id VARCHAR(64);
ALTER TABLE a2a_tasks
    ADD COLUMN history_messages_aead BLOB; -- Optional TTL-bounded encrypted multi-turn context when project opts in (DEC-CAND-06=A)

-- Canonical TaskState widening & deterministic 1:1 backfill:
-- 'SUBMITTED'      <-> 'TASK_STATE_SUBMITTED'
-- 'WORKING'        <-> 'TASK_STATE_WORKING'
-- 'INPUT_REQUIRED' <-> 'TASK_STATE_INPUT_REQUIRED'
-- 'AUTH_REQUIRED'  <-- (net-new v1.0.0 state)
-- 'COMPLETED'      <-> 'TASK_STATE_COMPLETED'
-- 'FAILED'         <-> 'TASK_STATE_FAILED'
-- 'CANCELED'       <-> 'TASK_STATE_CANCELED'
-- 'REJECTED'       <-- (net-new v1.0.0 state)
```

1. **Forward Migration Determinism:** Existing `agent_endpoints.agent_card_json` is copied verbatim to `legacy_rc9_agent_card_backup_json`, normalized to LF `A2A v1.0.0` `AgentCard` schema (`supportedInterfaces[]`, `capabilities`, `skills[]`), canonicalized via `RFC 8785 JCS`, and signed on first Control-Plane boot. Existing `a2a_tasks` rows map `state -> 'TASK_STATE_' || state`, `context_id = COALESCE(context_id, id)`, and `causal_root_id = trace_root_id` with **`0` modifications to `settled_cost_micros`, `reservation_id`, or `usage_settlements`**.
2. **Backup-Drill Reversibility:** Because `legacy_rc9_agent_card_backup_json` and the bijective `TASK_STATE_*` mapping retain `100%` of pre-cutover metadata, `tanpopo migrate down-drill` in isolated backup verification harnesses deterministically reconstructs pre-cutover RC9 rows byte-for-byte.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Ships `v1.0.0` with zero experimental `/a2a/tasks` technical debt, native compatibility with standard Linux Foundation `A2A v1.0.0` SDKs, cryptographic `JCS+JWS` Agent Card authenticity, and `O(1)` event-driven SSE streaming (`eliminating the 1s SQL polling bottleneck`).
  - Preserves `100%` of RC9's `DEF-085`, IDOR, hop-limit, residency, and `BRULE-018` settlement guarantees.
- **Explicit Trade-Offs & Residual Risks:**
  - *Breaking Wire Change for Pre-GA RC9 Experimenters:* Pre-GA RC9 test scripts calling `POST /a2a/tasks` or `GET /.well-known/agent.json` receive `HTTP 410 Gone` and must switch to `/message:send` and `/.well-known/agent-card.json` — explicitly authorized and mandated by Founder decision `DEC-CAND-05=A`.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, engineering must **halt and file a formal Change Request** if any of the following occur:
1. **Official `A2A` SDK Interoperability Failure:** Conformance integration tests using the official Linux Foundation `A2A v1.0` reference client schemas (`SendMessage`, `SendStreamingMessage`, `GetTask`, `CancelTask`, `/.well-known/agent-card.json` `JCS+JWS` verification) fail schema or state-transition validation.
2. **Migration Data Loss or Settlement Drift (`DEC-CAND-05=A`, `BRULE-018`):** Running forward + reverse migration drills on a populated RC9 database (`1,000` `agent_endpoints` + `10,000` historical `a2a_tasks` across all `6` RC9 states) alters `>= 1` `settled_cost_micros` / `usage_settlements` value or fails byte-exact restoration of `legacy_rc9_agent_card_backup_json`.
3. **SSE Polling Regression (`NFR-001`):** `500` idle open `SubscribeToTask` SSE connections generate `> 0` per-second SQL polling queries while Valkey / PG `LISTEN` is healthy.
4. **Push-Webhook SSRF or DLP Bypass (`BRULE-026`, `FEAT-086`):** Any `pushNotificationConfigs` callback succeeds in dialing a private/IMDS IP blocked by `SSRFGuardDialer` or transmitting unredacted `BRULE-026` canary secrets.
