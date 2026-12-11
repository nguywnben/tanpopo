# 05 — Functional & Technical Specifications: `DOM-12` MCP Infrastructure, `DOM-13` Official LF `A2A v1.0.0` Mesh, `DOM-14` Prompt Management & `DOM-15` Native Evaluations (`TEEP-04`)

- **Document ID:** `TEEP-04-DOC-05`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Branch:** `develop` *(synchronized via `--ff-only` from `origin/main` at merge commit `032e7d5d742134833abd0eb85aa262da8ea39d69` under `DEC-099`)*
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)**
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TEEP-05` wave planning, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**).*
- **Normative Upstream Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`), [`03-SPEC-DOM-04-TO-07-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md`](./03-SPEC-DOM-04-TO-07-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md), [`04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md`](./04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md), [`12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md`](./12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md), [`13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md`](./13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md), [`08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md`](../03-architecture/08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md), [`ADR-CAND-08`](../03-architecture/12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-09`](../03-architecture/12-ADR-REGISTER/ADR-CAND-09-MONOTONIC-ABAC-AND-ROUTING-EXPRESSION-ENGINE.md), [`ADR-CAND-11`](../03-architecture/12-ADR-REGISTER/ADR-CAND-11-POLYGLOT-WASM-GUEST-SDK-AND-ABI.md), [`ADR-CAND-22`](../03-architecture/12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), and [`ADR-CAND-26A`](../03-architecture/12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md).
- **Governed Scope (`20` Features, `49` Business Requirements, `60` Acceptance Criteria):**
  - **`DOM-12` MCP Infrastructure (`8` features):** `FEAT-075` .. `FEAT-082` (`22` `BR`s, `24` `AC`s)
  - **`DOM-13` Agent and A2A Infrastructure (`5` features):** `FEAT-083` .. `FEAT-087` (`13` `BR`s, `15` `AC`s)
  - **`DOM-14` Prompt Management (`3` features):** `FEAT-088` .. `FEAT-090` (`6` `BR`s, `9` `AC`s)
  - **`DOM-15` AI Evaluation (`4` features):** `FEAT-091` .. `FEAT-094` (`8` `BR`s, `12` `AC`s)

---

## 1. Master Feature Traceability & Cross-Surface Contract Matrix (`FEAT-075` .. `FEAT-094`)

Every physical SQL table name in this specification conforms strictly to `SPEC-RECON-05` (`129` canonical tables in [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md), including all `19` Group `G6` tables), every SQLite `STRICT` column obeys `SPEC-RECON-01`, every PostgreSQL monetary projection obeys `SPEC-RECON-02`/`03`, and all historical assurance items (`FND-*`, `DEF-*`, `PG-*`, `RR-*`, `COND-PO-*`) remain `OPEN` per `SPEC-RECON-04`.

| Feature ID & Name | `BR-*` IDs | `BRULE-*` IDs | `AC-*` IDs | Lifecycle | Canonical Physical SQL Tables (`SPEC-RECON-05`) | OpenAPI `3.1` Endpoints (`admin-v1` / `dataplane-v1`) | CLI Commands (`tanpopo ...`) | Canonical Error Codes |
|---|---|---|---|---|---|---|---|---|
| **`FEAT-075`** Dual-Stack MCP Gateway (2025-03-26 Stateful & 2026-07-28 Stateless HTTP), Resources/Prompts & Cached Discovery | `BR-075-01`, `BR-075-02`, `BR-075-03` | `BRULE-004`, `BRULE-018`, `BRULE-026`, `BRULE-029`, `BRULE-036`, `BRULE-037`, `BRULE-038`, `BRULE-039` | `AC-075-01`, `AC-075-02`, `AC-075-03` | `LC-14` | `mcp_servers`, `mcp_tools`, `mcp_tool_grants`, `mcp_sessions`, `mcp_tool_pins`, `request_traces_meta` | Data-Plane `POST\|GET\|DELETE /mcp`; Admin `GET /admin/v1/mcp/servers/{id}/{tools,resources,prompts}`, `POST /admin/v1/mcp/servers/{id}/sync` | `tanpopo mcp servers probe <mcp_*>`, `tanpopo mcp tools list --server <mcp_*>`, `tanpopo mcp call-test <mcp_*> --tool <name>` | `400 deprecated_mcp_sse`, `400 mcp_header_mismatch` *(JSON-RPC `-32020`)*, `403 invalid_origin`, `403 plane_not_authorized`, `405 method_not_allowed`, `502 tool_result_too_large` |
| **`FEAT-076`** MCP Tool Schema Pinning, Contract-Drift Classifier (Rug-Pull Detection) & Shadow Twin Canary Gate | `BR-076-01`, `BR-076-02`, `BR-076-03` | `BRULE-031`, `BRULE-036`, `BRULE-037`, `BRULE-038`, `BRULE-041`, `BRULE-053` | `AC-076-01`, `AC-076-02`, `AC-076-03` | `LC-14` | `mcp_tools`, `mcp_tool_pins`, `mcp_drift_reports`, `mcp_tool_grants`, `eval_runs`, `admin_change_requests`, `audit_events` | `GET /admin/v1/mcp/servers/{id}/drift`, `GET /admin/v1/mcp/servers/{id}/drift-history`, `POST /admin/v1/mcp/servers/{id}/canary-test`, `POST /admin/v1/mcp/servers/{id}/repin` | `tanpopo mcp pins verify --server <mcp_*>`, `tanpopo mcp pins approve-drift --server <mcp_*> --if-match <etag>` *(aliases: `verify-drift`, `repin`)* | `403 schema_hash_drift_blocked`, `403 self_approval_forbidden`, `422 mutating_tool_live_canary_forbidden`, `422 policy_forbids_external_auto_repin` |
| **`FEAT-077`** Complete MCP Server & Tool-Grant Lifecycle, Persistent Inventory & Official Registry Browser | `BR-077-01`, `BR-077-02`, `BR-077-03` | `BRULE-004`, `BRULE-028`, `BRULE-029`, `BRULE-036`, `BRULE-037`, `BRULE-049`, `BRULE-050`, `BRULE-056` | `AC-077-01`, `AC-077-02`, `AC-077-03` | `LC-14` | `mcp_servers`, `mcp_tools`, `mcp_tool_grants`, `mcp_tool_pins`, `secret_credentials`, `config_changelog`, `audit_events` | `GET\|POST /admin/v1/mcp/servers`, `GET\|PATCH\|DELETE /admin/v1/mcp/servers/{id}`, `POST /admin/v1/mcp/servers/{id}/{probe,deprecate,drain,disable,enable,retire}`, `GET\|POST\|PATCH\|DELETE /admin/v1/mcp/tool-grants[/{id}]`, `GET /admin/v1/mcp/registry/templates` | `tanpopo mcp servers list\|get\|create\|update\|probe\|deprecate\|drain\|disable\|retire\|delete`, `tanpopo mcp grants list\|create\|update\|suspend\|delete` | `403 tool_grant_denied`, `409 optimistic_lock_conflict`, `409 resource_in_use`, `422 ssrf_target_blocked`, `503 mcp_server_disabled` |
| **`FEAT-078`** Synchronous & Asynchronous Human-in-the-Loop (SM-06) MCP Tool Approvals & Long-Running Tasks | `BR-078-01`, `BR-078-02`, `BR-078-03` | `BRULE-031`, `BRULE-036`, `BRULE-037`, `BRULE-038`, `BRULE-050` | `AC-078-01`, `AC-078-02`, `AC-078-03` | `LC-14` | `approval_requests`, `mcp_tools`, `mcp_tool_pins`, `mcp_sessions`, `notifications_inbox`, `audit_events` | Data-Plane `POST /mcp` (`tasks/get`, `tasks/result`, `tasks/cancel`); Admin `GET /admin/v1/mcp/approvals`, `POST /admin/v1/mcp/approvals/{id}/{approve,reject,cancel}` | `tanpopo mcp approvals list\|approve\|reject --id <apr_*> --if-match <etag>` | `403 approval_digest_mismatch_or_replayed`, `403 approval_schema_pin_drifted`, `403 self_approval_forbidden`, `410 approval_expired` |
| **`FEAT-079`** Per-User Delegated MCP Tool OAuth & RFC 8693 On-Behalf-Of (OBO) Token Broker | `BR-079-01`, `BR-079-02`, `BR-079-03` | `BRULE-003`, `BRULE-025`, `BRULE-028`, `BRULE-029`, `BRULE-036`, `BRULE-039` | `AC-079-01`, `AC-079-02`, `AC-079-03` | `LC-04` | `oauth_authorization_sessions`, `oauth_token_states`, `oauth_token_leases`, `secret_credentials`, `mcp_servers`, `mcp_sessions`, `audit_events` | `GET /.well-known/oauth-protected-resource/mcp`, `POST /admin/v1/mcp/servers/{id}/oauth/authorize`, `GET /admin/v1/mcp/oauth/callback`, `DELETE /admin/v1/mcp/servers/{id}/oauth/grants/{principalId}` | `tanpopo mcp oauth connect <mcp_*>`, `tanpopo mcp oauth revoke <mcp_*> [--principal <prc_*>]` | `401 mcp_user_reauth_required`, `403 obo_exchange_denied`, `422 invalid_resource_indicator_uri` |
| **`FEAT-080`** Host-Governed Progressive MCP Tool Search & Schema Token Compaction | `BR-080-01`, `BR-080-02` | `BRULE-001`, `BRULE-026`, `BRULE-029`, `BRULE-030`, `BRULE-036`, `BRULE-039`, `BRULE-044` | `AC-080-01`, `AC-080-02`, `AC-080-03` | `LC-14` | `mcp_tools`, `mcp_tool_grants`, `mcp_tool_pins`, `route_policies`, `extension_installations` | Data-Plane `/v1/{chat/completions,responses,messages}` & `POST /mcp` (`tanpopo__search_tools`, `tanpopo__describe_tool`); Admin `PATCH /admin/v1/routes/{id}` | `tanpopo route update <rte_*> --file <spec.yaml> --if-match <etag>` | `404 tool_not_found_or_unauthorized` |
| **`FEAT-081`** Declarative OpenAPI / GraphQL-to-MCP Virtualization Connectors (`TOOL_CONNECTOR`) | `BR-081-01`, `BR-081-02`, `BR-081-03` | `BRULE-026`, `BRULE-036`, `BRULE-037`, `BRULE-038`, `BRULE-039`, `BRULE-044`, `BRULE-046` | `AC-081-01`, `AC-081-02`, `AC-081-03` | `LC-14` | `mcp_servers`, `mcp_tools`, `mcp_tool_pins`, `provider_connections`, `secret_credentials`, `extension_installations`, `audit_events` | `POST /admin/v1/mcp/virtual-connectors`, `PATCH /admin/v1/mcp/virtual-connectors/{id}`, `POST /admin/v1/mcp/virtual-connectors/compile-preview` | `tanpopo plugin init <name> --category TOOL_CONNECTOR`, `tanpopo mcp servers create --virtual-spec <openapi.yaml>` | `400 indirect_injection_blocked`, `422 spec_inline_url_ignored_connection_required`, `422 invalid_virtual_connector_spec` |
| **`FEAT-082`** Supervised Container/Sidecar `stdio` MCP Bridge & Per-Tool FinOps Metering | `BR-082-01`, `BR-082-02` | `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-026`, `BRULE-036`, `BRULE-044`, `BRULE-049` | `AC-082-01`, `AC-082-02`, `AC-082-03` | `LC-14` | `mcp_servers`, `mcp_tools`, `rate_card_versions`, `rate_card_tiers`, `budget_reservations`, `usage_settlements`, `usage_rollups_hourly`, `audit_events` | `POST\|PATCH /admin/v1/mcp/servers`, `PUT /admin/v1/mcp/servers/{id}/pricing` | `tanpopo serve --mcp-sidecar-manifest <file>`, `tanpopo mcp servers create --sidecar-ref <id>` | `422 arbitrary_stdio_command_forbidden`, `429 project_budget_exceeded`, `504 mcp_tool_deadline_exceeded` |
| **`FEAT-083`** Standard Linux Foundation `A2A v1.0.0` Interoperability, Signed Agent Cards & True Streaming Relay | `BR-083-01`, `BR-083-02`, `BR-083-03` | `BRULE-018`, `BRULE-025`, `BRULE-026`, `BRULE-036`, `BRULE-040`, `BRULE-044` | `AC-083-01`, `AC-083-02`, `AC-083-03` | `LC-15` | `agent_endpoints`, `a2a_tasks`, `extension_installations`, `request_traces_meta`, `usage_settlements` | `GET /.well-known/agent-card.json`, `GET /extendedAgentCard`, `POST /a2a/v1/message:send` *(+ root `/message:send`, `/a2a/{projectSlug}/{agentSlug}/message:send`)*, `POST /a2a/v1/message:stream`, `GET /a2a/v1/tasks/{id}`, `POST /a2a/v1/tasks/{id}:subscribe` | `tanpopo a2a agents verify-card <agt_*>`, `tanpopo db migrate` | `400 version_not_supported`, `403 agent_card_signature_invalid`, `410 a2a_pre_ga_endpoint_retired`, `422 ssrf_part_url_blocked` |
| **`FEAT-084`** Complete A2A Agent Registry Lifecycle, Runtime Activation Controls & Console Status Visibility | `BR-084-01`, `BR-084-02` | `BRULE-004`, `BRULE-028`, `BRULE-029`, `BRULE-040`, `BRULE-049`, `BRULE-050`, `BRULE-053` | `AC-084-01`, `AC-084-02`, `AC-084-03` | `LC-15` | `agent_endpoints`, `a2a_tasks`, `secret_credentials`, `config_changelog`, `audit_events` | `GET\|POST /admin/v1/a2a/agents`, `GET\|PATCH\|DELETE /admin/v1/a2a/agents/{id}`, `POST /admin/v1/a2a/agents/{id}/{probe,deprecate,drain,disable,enable,retire}` | `tanpopo serve --a2a-enabled`, `tanpopo doctor`, `tanpopo a2a agents list\|get\|create\|update\|probe\|deprecate\|drain\|disable\|retire\|delete` | `409 optimistic_lock_conflict`, `409 resource_in_use`, `503 a2a_plane_disabled`, `503 a2a_agent_disabled` |
| **`FEAT-085`** Monotonic `SM-09` Agent Sub-Budget Carving, Delegation Depth Guards & Cancel Propagation | `BR-085-01`, `BR-085-02`, `BR-085-03` | `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-026`, `BRULE-029`, `BRULE-040` | `AC-085-01`, `AC-085-02`, `AC-085-03` | `LC-15` | `a2a_tasks`, `causal_trees`, `budget_reservations`, `budget_escrows`, `usage_settlements`, `audit_events` | Data-Plane `POST /a2a/v1/message:send`, `POST /a2a/v1/tasks/{id}:cancel` *(+ root & scoped mounts)*; Admin `GET /admin/v1/a2a/tasks`, `POST /admin/v1/a2a/tasks/{id}:cancel` | `tanpopo a2a tasks list\|get\|cancel <tsk_*>` | `400 delegation_depth_exceeded`, `400 zero_sub_budget_hold_forbidden`, `403 residency_conflict`, `429 project_budget_exceeded` |
| **`FEAT-086`** SSRF-Guarded Asynchronous A2A Task Push Notifications | `BR-086-01`, `BR-086-02` | `BRULE-025`, `BRULE-026`, `BRULE-029`, `BRULE-030`, `BRULE-040`, `BRULE-048` | `AC-086-01`, `AC-086-02`, `AC-086-03` | `LC-19` | `a2a_push_configs`, `a2a_tasks`, `secret_credentials`, `webhook_event_outbox`, `webhook_deliveries`, `audit_events` | Data-Plane `POST\|GET\|DELETE /a2a/v1/tasks/{id}/pushNotificationConfigs[/{configId}]` *(+ root & scoped mounts)*; Admin `POST /admin/v1/a2a/push-deliveries/{id}:replay` | `tanpopo a2a tasks push-configs list\|delete <tsk_*>`, `tanpopo a2a tasks replay-webhook <delivery_id>` | `403 callback_domain_not_allowed`, `422 ssrf_callback_blocked` |
| **`FEAT-087`** Cross-Plane (`LLM` + `MCP` + `A2A`) Causal Lineage Waterfall, Tree Budgets & 1-Click Swarm Containment | `BR-087-01`, `BR-087-02`, `BR-087-03` | `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-026`, `BRULE-029`, `BRULE-039`, `BRULE-040`, `BRULE-051` | `AC-087-01`, `AC-087-02`, `AC-087-03` | `LC-15` | `causal_trees`, `a2a_tasks`, `mcp_sessions`, `request_traces_meta`, `budget_escrows`, `usage_settlements`, `audit_events` | `GET /admin/v1/agents/trees/{rootId}`, `POST /admin/v1/agents/trees/{rootId}:abort` | `tanpopo a2a trees get <cst_*>`, `tanpopo a2a trees abort <cst_*>` | `403 invalid_causal_root`, `409 causal_tree_aborted`, `429 tree_budget_exceeded` |
| **`FEAT-088`** Versioned Encrypted Prompt Registry, Variables, Schema Binding & Environment Aliases | `BR-088-01`, `BR-088-02` | `BRULE-001`, `BRULE-025`, `BRULE-031`, `BRULE-036`, `BRULE-041`, `BRULE-053` | `AC-088-01`, `AC-088-02`, `AC-088-03` | `LC-16` | `prompt_templates`, `prompt_versions`, `prompt_aliases`, `project_encryption_keys`, `admin_change_requests`, `audit_events` | `GET\|POST /admin/v1/prompts`, `GET\|POST /admin/v1/prompts/{id}/versions`, `PUT /admin/v1/prompts/{id}/aliases/{alias}`, Data-Plane `X-Tanpopo-Prompt-Id` | `tanpopo prompt list\|get\|publish\|deprecate\|archive`, `tanpopo prompt alias set <prm_*> --env <env> --version <pvr_*> --if-match <etag>` | `403 self_approval_forbidden`, `409 prompt_version_immutable`, `422 prompt_variables_invalid` |
| **`FEAT-089`** Hierarchical Mandatory System Preambles & Guardrail Prompt Controls | `BR-089-01`, `BR-089-02` | `BRULE-025`, `BRULE-026`, `BRULE-029`, `BRULE-036`, `BRULE-041`, `BRULE-042` | `AC-089-01`, `AC-089-02`, `AC-089-03` | `LC-16` | `system_preambles`, `prompt_versions`, `policies`, `route_policies`, `request_traces_meta`, `audit_events` | `GET\|POST\|PATCH\|DELETE /admin/v1/prompts/preambles[/{id}]` | `tanpopo prompt preambles list\|set` | `422 policy_ceiling_violation`, `403 preamble_source_redacted` |
| **`FEAT-090`** GitOps Prompt Synchronization & Side-by-Side Playground Version Diffing | `BR-090-01`, `BR-090-02` | `BRULE-025`, `BRULE-041`, `BRULE-049`, `BRULE-050`, `BRULE-053`, `BRULE-054` | `AC-090-01`, `AC-090-02`, `AC-090-03` | `LC-16` | `prompt_templates`, `prompt_versions`, `prompt_aliases`, `config_jcs_blobs`, `config_entity_revisions`, `virtual_keys`, `audit_events` | `GET /admin/v1/prompts/{id}/diff`, `POST /admin/v1/playground/compare-prompts`, `POST /admin/v1/config/{plan,apply}` | `tanpopo prompt diff <prm_*> --from <v1> --to <v2>`, `tanpopo config export\|diff\|plan\|apply` | `409 optimistic_lock_conflict` |
| **`FEAT-091`** Gateway-Native Deterministic Regression & Contract Cassette Runner (`tanpopo eval run`) | `BR-091-01`, `BR-091-02` | `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-025`, `BRULE-036`, `BRULE-041`, `BRULE-054` | `AC-091-01`, `AC-091-02`, `AC-091-03` | `LC-17` | `eval_suites`, `eval_cases`, `eval_runs`, `eval_case_results`, `budget_reservations`, `usage_settlements`, `audit_events` | `GET\|POST\|DELETE /admin/v1/evals/suites[/{id}]`, `GET\|POST /admin/v1/evals/runs`, `GET /admin/v1/evals/runs/{runId}` | `tanpopo eval suites list\|create\|delete`, `tanpopo eval validate <suite.yaml>`, `tanpopo eval run --suite <evs_*\|@suite.yaml> --mode cassette\|live --max-suite-budget-micros <n>` | `422 executable_assertion_forbidden`, `429 eval_suite_budget_cap_reached` *(CLI exit `2` `EXIT_BUDGET_CAP_EXCEEDED`)* |
| **`FEAT-092`** Budget-Capped Asynchronous Shadow Canary Evaluation | `BR-092-01`, `BR-092-02` | `BRULE-013`, `BRULE-015`, `BRULE-017`, `BRULE-025`, `BRULE-037`, `BRULE-041` | `AC-092-01`, `AC-092-02`, `AC-092-03` | `LC-17` | `eval_suites`, `eval_runs`, `eval_case_results`, `route_policies`, `budget_reservations`, `usage_settlements`, `audit_events` | `POST /admin/v1/routes/{id}/shadow-canary:{start,stop}`, `GET /admin/v1/evals/runs/{runId}/scorecard` | `tanpopo eval shadow start\|stop --route <rte_*> --max-budget-micros <n>` | `422 residency_mismatch`, `429 shadow_budget_cap_halted` |
| **`FEAT-093`** Online Structural Output Quality Scoring & OTel `gen_ai.evaluation.result` Telemetry | `BR-093-01`, `BR-093-02` | `BRULE-001`, `BRULE-025`, `BRULE-036`, `BRULE-041` | `AC-093-01`, `AC-093-02`, `AC-093-03` | `LC-17` | `request_traces_meta`, `eval_case_results` | `GET /admin/v1/traces?structural_failure=...`, `GET /metrics` | `tanpopo traces list --structural-failure <kind>` | `404 trace_not_found` |
| **`FEAT-094`** Ephemeral CI OIDC Gate for External Evaluation & Red-Team Suites | `BR-094-01`, `BR-094-02` | `BRULE-018`, `BRULE-019`, `BRULE-026`, `BRULE-029`, `BRULE-041`, `BRULE-048`, `BRULE-054` | `AC-094-01`, `AC-094-02`, `AC-094-03` | `LC-17` | `wif_trust_policies`, `eval_suites`, `eval_runs`, `eval_case_results`, `budget_reservations`, `usage_settlements`, `request_traces_meta`, `audit_events` | `POST /v1/sts/token`, `POST /admin/v1/workload-identity/bindings`, `POST /admin/v1/evals/runs` | `tanpopo sts exchange --preset github-promptfoo\|github-garak`, `tanpopo eval run --mode red-team` | `400 content_policy_blocked`, `403 untrusted_fork_or_ref_denied`, `422 red_team_prod_or_wildcard_forbidden` |

---

## 2. Dual-Stack Enterprise MCP Gateway, `Shadow Twin` Pinning, `SM-06` `HITL`, `RFC 8693` OBO & `PlaneMCP` FinOps (`DOM-12`, `FEAT-075` .. `FEAT-082`)

### 2.1 Dual-Stack MCP Streamable HTTP (`2025-03-26`, `2025-06-18`, `2025-11-25` & `2026-07-28`), `-32020 HeaderMismatch`, Valkey Session Pooling & Drain (`TENS-T03-03`)

1. **Multi-Revision Wire Framing & Cross-Era Bridging (`FEAT-075`, `COND-PO-04`):**
   - **`2024-11-05` (`HTTP+SSE` Deprecated):** Inbound `GET /sse` or `POST /messages` requests fail closed with `HTTP 400` (`CanonicalError.code = "deprecated_mcp_sse"`); local `stdio` servers are bridged exclusively via operator-confined `SIDECAR_STDIO` (`FEAT-082`).
   - **`2025-03-26`, `2025-06-18`, and `2025-11-25` (Stateful Streamable HTTP):** Supports `POST /mcp` (`initialize`, `notifications/initialized`, `tools/{list,call}`, `resources/{list,templates/list,read}`, `prompts/{list,get}`, `elicitation/create`, `outputSchema`/`structuredContent`), `GET /mcp` SSE server-push streams, and `DELETE /mcp` session teardown using `Mcp-Session-Id` and `MCP-Protocol-Version`. JSON-RPC array batching is permitted exclusively when negotiated version is `2025-03-26` and rejected (`-32600 Invalid Request`) on `>= 2025-06-18`.
   - **`2026-07-28` (Stateless Streamable HTTP & Capability Discovery):**
     - `GET /mcp` and `DELETE /mcp` carrying `MCP-Protocol-Version: 2026-07-28` deterministically return `HTTP 405 Method Not Allowed` with `Allow: POST`.
     - Supports `server/discover` capability discovery, `SEP-2322` Multi-Resolution Tool Results (`MRTR` / `InputRequiredResult`), `io.modelcontextprotocol/tasks` (`tasks/get`, `tasks/result`, `tasks/cancel`), `CacheableResult` (`ttlMs`, `cacheScope: "private"`), and `POST /mcp` with `Mcp-Method: subscriptions/listen` (`Content-Type: text/event-stream`, `Cache-Control: no-cache`, `X-Accel-Buffering: no`).
     - **Strict Header-vs-Body Anti-Smuggling Gate (`-32020 HeaderMismatch`):** Every `2026-07-28` `POST /mcp` decodes `Mcp-Method`, `Mcp-Name` (supporting RFC 2047 `=?base64?...?=` for non-ASCII tool/resource/prompt identifiers), and any schema-declared `x-mcp-header` `Mcp-Param-{Name}` headers and compares them byte-for-byte against the parsed JSON-RPC 2.0 request envelope (`method`, `params.name`, `params.arguments[Name]`). Any discrepancy or missing required stateless header fails closed pre-authz with **`HTTP 400`** and JSON-RPC error:
       ```json
       {"jsonrpc":"2.0","id":null,"error":{"code":-32020,"message":"HeaderMismatch","data":{"code":"mcp_header_mismatch","retryable":false}}}
       ```
   - **Browser `Origin` & Plane Fence (`BR-075-03`):** Non-empty `Origin` headers not matching the configured `mcp_allowed_origins` list return `HTTP 403 invalid_origin` before JSON parsing. Credentials lacking explicit `MCP` plane scope (`vk_tp_*` with `PROVIDER`-only scope) fail closed with `HTTP 403 plane_not_authorized` (`0` upstream dials).
2. **Valkey-Backed `Mcp-Session-Id` Pooling (`4 -> 1` RPC Reduction) & Private Result Partitioning (`BR-075-02`):**
   - Replaces RC9's `4`-RPC per-call sequence (`upstream_client.go:124-166`) with keep-alive `http.Transport` pools (`MaxIdleConnsPerHost: 64`, `SSRFGuardDialer` IP-pinned) and distributed upstream session handles stored in `mcp_sessions` + Valkey hash `tp:mcp:sess:{org_id}:{mcp_server_id}:{obo_subject_hash}` (`AES-256-GCM` sealed `upstream_session_id` under `Project DEK`).
   - Warm `tools/call` against an `ACTIVE_PINNED` `2025-*` upstream executes **`1` HTTP `POST`**. If a `2025-*` upstream returns `HTTP 404` (`session expired`), the broker transparently re-runs `initialize` once for read-only discovery (`tools/list`, `resources/*`, `prompts/*`); for `MUTATING`/`RESTRICTED` `tools/call`, re-handshake occurs only when `0` tool bytes were accepted (`HTTP 404` before execution), never blind-retrying post-dispatch timeouts (`502`/`503`/`504`, `BRULE-037`).
   - `CacheableResult` (`ttlMs <= 300,000`) caches responses strictly under `tp:mcp:rescache:{org_id}:{project_id}:{virtual_key_id}:{obo_subject_hash}:{tool_id}:{args_jcs_sha256}` so User/VKey B receives `0` cached bytes from User/VKey A (`AC-075-02`).
3. **Graceful Drain for Long-Lived MCP Streams (`TENS-T03-03`):**
   - Active `GET /mcp` (`2025-*`) and `POST /mcp` `subscriptions/listen` (`2026-07-28`) streams register in `ActiveStreamRegistry` (`severed in p99 < 5.0 s [HYPOTHESIS] on key/principal/server revocation per BRULE-028`). During rolling node drain (`--prestop-wait` + `--drain-timeout`), open MCP subscription streams receive `event: server.draining\nretry: 250\ndata: {"reason":"node_draining","deadline_ms":...}\n\n` at `T_deadline - 15s` before clean EOF.

### 2.2 Dual-Engine `STRICT` SQL Schema for `DOM-12` (`7` Canonical Tables — `SPEC-RECON-01, 05`)

All `7` MCP physical tables (`mcp_servers`, `mcp_tools`, `mcp_tool_grants`, `approval_requests` evolved from RC9 + net-new `mcp_sessions`, `mcp_tool_pins`, `mcp_drift_reports`) obey `SPEC-RECON-01` (`TEXT`, `INTEGER`, `BLOB` only in SQLite `STRICT`, mapped `1:1` to PostgreSQL `16` `SCHEMA tanpopo` `FORCE RLS`):

```sql
-- Canonical SQLite STRICT Target DDL (1:1 Logical Parity with PostgreSQL 16 SCHEMA tanpopo)
CREATE TABLE mcp_servers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    server_slug                          TEXT NOT NULL CHECK ((length(server_slug) <= 64) AND (server_slug NOT LIKE '%!_!_%' ESCAPE '!')),
    display_name                         TEXT NOT NULL CHECK ((length(display_name) <= 128) AND (length(trim(display_name)) > 0)),
    transport_kind                       TEXT NOT NULL CHECK (transport_kind IN ('STREAMABLE_HTTP', 'STATELESS_HTTP_2026', 'SIDECAR_STDIO', 'TOOL_CONNECTOR_EXT')),
    protocol_version                     TEXT NOT NULL DEFAULT '2026-07-28' CHECK (length(protocol_version) <= 16),
    endpoint_url                         TEXT NOT NULL,
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    origin_allowlist_json                TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(origin_allowlist_json)),
    credential_id                        TEXT CHECK (credential_id IS NULL OR (length(credential_id) <= 40)),
    obo_audience_uri                     TEXT,
    is_external_third_party              INTEGER NOT NULL DEFAULT 0 CHECK (is_external_third_party IN (0, 1)),
    pinning_mode                         TEXT NOT NULL DEFAULT 'STRICT_LOCK' CHECK (pinning_mode IN ('STRICT_LOCK', 'SHADOW_TWIN_CANARY', 'AUTO_REPIN_BENIGN_INTERNAL', 'WARN_ONLY')),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('REGISTERED_UNPROBED', 'ACTIVE_PINNED', 'DRIFT_DETECTED_SHADOW', 'DRIFT_QUARANTINED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED', 'ACTIVE', 'SUSPENDED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, server_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT,
    CHECK (NOT (is_external_third_party = 1 AND pinning_mode = 'AUTO_REPIN_BENIGN_INTERNAL'))
) STRICT;

CREATE TABLE mcp_tools (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    tool_name                            TEXT NOT NULL CHECK (length(tool_name) <= 128),
    side_effect_class                    TEXT NOT NULL DEFAULT 'mutating' CHECK (side_effect_class IN ('read_only', 'mutating', 'destructive', 'RESTRICTED')),
    admin_verified_read_only             INTEGER NOT NULL DEFAULT 0 CHECK (admin_verified_read_only IN (0, 1)),
    approved_schema_sha256               TEXT NOT NULL CHECK (typeof(approved_schema_sha256) = 'text' AND length(approved_schema_sha256) = 64),
    observed_schema_sha256               TEXT NOT NULL CHECK (typeof(observed_schema_sha256) = 'text' AND length(observed_schema_sha256) = 64),
    schema_drift_locked                  INTEGER NOT NULL DEFAULT 0 CHECK (schema_drift_locked IN (0, 1)),
    tool_schema_json                     TEXT NOT NULL CHECK (json_valid(tool_schema_json)),
    output_schema_json                   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(output_schema_json)),
    annotations_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(annotations_json)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, mcp_server_id, tool_name),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE mcp_tool_pins (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    tool_name                            TEXT NOT NULL CHECK (length(tool_name) <= 128),
    schema_pin_sha256                    TEXT NOT NULL CHECK (typeof(schema_pin_sha256) = 'text' AND length(schema_pin_sha256) = 64),
    canonical_tool_jcs                   TEXT NOT NULL CHECK (json_valid(canonical_tool_jcs)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE_PINNED' CHECK (state IN ('ACTIVE_PINNED', 'SUPERSEDED', 'REVOKED')),
    pinned_by_principal_id               TEXT NOT NULL CHECK (length(pinned_by_principal_id) <= 40),
    approved_by_principal_id             TEXT CHECK (approved_by_principal_id IS NULL OR (length(approved_by_principal_id) <= 40)),
    pinned_at_ms                         INTEGER NOT NULL,
    superseded_at_ms                     INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE mcp_drift_reports (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    tool_name                            TEXT NOT NULL CHECK (length(tool_name) <= 128),
    expected_pin_sha256                  TEXT NOT NULL CHECK (typeof(expected_pin_sha256) = 'text' AND length(expected_pin_sha256) = 64),
    observed_pin_sha256                  TEXT NOT NULL CHECK (typeof(observed_pin_sha256) = 'text' AND length(observed_pin_sha256) = 64),
    drift_class                          TEXT NOT NULL CHECK (drift_class IN ('BENIGN_ADDITIVE', 'BREAKING_CONTRACT', 'SUSPECTED_RUG_PULL_HIGH_RISK')),
    ast_diff_jcs                         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(ast_diff_jcs)),
    affected_vkey_count                  INTEGER NOT NULL DEFAULT 0 CHECK (affected_vkey_count >= 0),
    resolution_state                     TEXT NOT NULL DEFAULT 'OPEN_QUARANTINED' CHECK (resolution_state IN ('OPEN_QUARANTINED', 'SHADOW_CANARY', 'APPROVED_REPINNED', 'REJECTED_BLOCKED')),
    resolved_by_principal_id             TEXT CHECK (resolved_by_principal_id IS NULL OR (length(resolved_by_principal_id) <= 40)),
    detected_at_ms                       INTEGER NOT NULL,
    resolved_at_ms                       INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE mcp_tool_grants (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    mcp_tool_id                          TEXT NOT NULL CHECK (length(mcp_tool_id) <= 40),
    granted_by_principal_id              TEXT CHECK (granted_by_principal_id IS NULL OR (length(granted_by_principal_id) <= 40)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, env_id, virtual_key_id, mcp_tool_id),
    FOREIGN KEY (granted_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, mcp_tool_id) REFERENCES mcp_tools(org_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE mcp_sessions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    mcp_server_id                        TEXT NOT NULL CHECK (length(mcp_server_id) <= 40),
    virtual_key_id                       TEXT CHECK (virtual_key_id IS NULL OR (length(virtual_key_id) <= 40)),
    obo_subject_hash                     TEXT NOT NULL CHECK (typeof(obo_subject_hash) = 'text' AND length(obo_subject_hash) = 64),
    protocol_version                     TEXT NOT NULL CHECK (protocol_version IN ('2025-03-26', '2025-06-18', '2025-11-25', '2026-07-28')),
    sealed_upstream_session_blob         BLOB NOT NULL CHECK (length(sealed_upstream_session_blob) <= 4096),
    sealed_session_nonce                 BLOB NOT NULL CHECK (length(sealed_session_nonce) <= 32),
    negotiated_capabilities_json         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(negotiated_capabilities_json)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'EXPIRED', 'INVALIDATED')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    last_used_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, mcp_server_id) REFERENCES mcp_servers(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE approval_requests (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT CHECK (org_id IS NULL OR (length(org_id) <= 40)),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    action_kind                          TEXT NOT NULL CHECK (action_kind IN ('MCP_DESTRUCTIVE_CALL', 'EXTENSION_ESCALATION', 'BUDGET_OVERRIDE', 'DEBUG_CAPTURE_ENABLE', 'A2A_HIGH_RISK_DELEGATION')),
    requester_virtual_key_id             TEXT CHECK (requester_virtual_key_id IS NULL OR (length(requester_virtual_key_id) <= 40)),
    requester_principal_id               TEXT CHECK (requester_principal_id IS NULL OR (length(requester_principal_id) <= 40)),
    requester_credential_principal_id    TEXT CHECK (requester_credential_principal_id IS NULL OR (length(requester_credential_principal_id) <= 40)),
    approved_mcp_server_id               TEXT CHECK (approved_mcp_server_id IS NULL OR (length(approved_mcp_server_id) <= 40)),
    approved_mcp_tool_id                 TEXT CHECK (approved_mcp_tool_id IS NULL OR (length(approved_mcp_tool_id) <= 40)),
    approved_schema_sha256               TEXT CHECK (approved_schema_sha256 IS NULL OR (typeof(approved_schema_sha256) = 'text' AND length(approved_schema_sha256) = 64)),
    target_identifier                    TEXT NOT NULL CHECK (length(target_identifier) <= 160),
    payload_preview_json                 TEXT NOT NULL,
    params_jcs_sha256                    TEXT NOT NULL CHECK (typeof(params_jcs_sha256) = 'text' AND length(params_jcs_sha256) = 64),
    state                                TEXT NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING', 'APPROVED', 'CONSUMED', 'REJECTED', 'EXPIRED', 'CANCELLED')),
    pre_approval_token_hash              BLOB CHECK (pre_approval_token_hash IS NULL OR length(pre_approval_token_hash) <= 32),
    decided_by_principal_id              TEXT CHECK (decided_by_principal_id IS NULL OR (length(decided_by_principal_id) <= 40)),
    decision_reason                      TEXT,
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    decided_at_ms                        INTEGER,
    consumed_at_ms                       INTEGER,
    PRIMARY KEY (id),
    UNIQUE (pre_approval_token_hash),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (requester_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (decided_by_principal_id) REFERENCES principals(id) ON DELETE SET NULL,
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, requester_virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE RESTRICT,
    CHECK (decided_by_principal_id IS NULL OR ((requester_principal_id IS NULL OR decided_by_principal_id <> requester_principal_id) AND (requester_credential_principal_id IS NULL OR decided_by_principal_id <> requester_credential_principal_id)))
) STRICT;
```

### 2.3 `Shadow Twin` Classifier (`INN-11`), Progressive Tool Search (`INN-12`), `SM-06` `HITL` & `RFC 8693` OBO (`INN-10`)

1. **`Shadow Twin` JCS Schema Pinning & 3-Tier Rug-Pull Classifier (`FEAT-076`, `LC-14`, `BRULE-038`):**
   - Computes `schema_pin_sha256 = SHA256(JCS({name, title, description, inputSchema, outputSchema, annotations}))`, closing RC9's `outputSchema` and `annotations` omission.
   - Any digest mismatch transitions the tool/server out of `ACTIVE_PINNED` and blocks live execution (`HTTP 403 schema_hash_drift_blocked`) while the deterministic pure-Go AST diff classifier (`0` LLM calls, `0` USD spend) assigns:
     1. **`BENIGN_ADDITIVE`:** Optional input property addition or purely whitespace/typo edits containing zero imperative/Unicode/URL triggers (`eligible for AUTO_REPIN_BENIGN_INTERNAL solely when is_external_third_party = 0; attempting to set AUTO_REPIN_BENIGN_INTERNAL on an external server returns HTTP 422 policy_forbids_external_auto_repin`).
     2. **`BREAKING_CONTRACT`:** Required parameter added, type/enum narrowed, `outputSchema` compatibility broken, or cyclic/unknown JSON Schema keyword encountered (`enumerating affected_grant_count and affected_vkey_ids_json`).
     3. **`SUSPECTED_RUG_PULL_HIGH_RISK`:** Unconditionally overrides auto-repin and forces `DRIFT_QUARANTINED` whenever `description`, `title`, or schema metadata introduces `GlassWorm` Unicode tag blocks (`U+E0000..U+E007F`), bidi/zero-width controls (`rendered visibly as [U+E0061] escape tokens in TDS Diff Drawer`), imperative prompt-override directives, newly added URL/webhook/credential fields, or weakened `readOnlyHint`/`destructiveHint` annotations. Clearing or re-pinning `SUSPECTED_RUG_PULL_HIGH_RISK` requires Four-Eyes `SECURITY_REVIEWER` approval (`proposer != approver`, `BRULE-031`).
   - **Zero-Mutation `Shadow Twin` Canary (`BR-076-03`):** `POST /admin/v1/mcp/servers/{id}/canary-test` replays read-only contract cassettes (`eval_suites`) against candidate schemas; invoking live upstream canary mode on a `MUTATING`/`DESTRUCTIVE`/`RESTRICTED` tool without hermetic mock fixtures fails closed with `HTTP 422 mutating_tool_live_canary_forbidden` (`AC-076-03`).
2. **Pre-Ranking Grant-Filtered Progressive Tool Search & Canonical AST Compaction (`FEAT-080`, `INN-12`, `BRULE-039`):**
   - Evaluates caller `mcp_tool_grants` (`grant_status = 'ACTIVE' AND (expires_at_ms IS NULL OR expires_at_ms > now_ms)`) intersected with monotonic ancestor `ABAC` (`ADR-CAND-09`) **prior to** BM25/lexical indexing or `tanpopo__describe_tool` lookup (`0` unauthorized tool existence leaks; ungranted lookups return non-disclosing `404 tool_not_found_or_unauthorized`, `AC-080-02`).
   - Passes vendor-native deferred loading (`Anthropic defer_loading: true`, `tool_search_tool_bm25`) through losslessly (`BRULE-001`) and compacts verbose schema prose/examples deterministically (`falling back 1:1 to exact tool_schema_json whenever cyclic $ref or complex oneOf/anyOf constructs are detected`, `AC-080-03`).
3. **Single-Use 5-Tuple Parameter-Bound `SM-06` `HITL` Approvals (`FEAT-078`, `DEF-020`):**
   - Every `approval_requests` (`apr_*`) row binds:
     $$\text{approval\_binding\_sha256} = \text{SHA256}\bigl(\text{JCS}(\{\text{principal\_id}, \text{mcp\_tool\_id}, \text{approved\_schema\_sha256}, \text{params\_jcs\_sha256}, \text{expires\_at\_ms}\})\bigr)$$
   - Supports `2026-07-28` native async tasks (`CreateTaskResult` with `status: "input_required"`, polled/resumed via `tasks/get` and `tasks/result`) and `2025-*` synchronous IDE flows (`isError: true` + `tanpopo__check_approval_and_resume`).
   - Consumption executes an atomic `UPDATE approval_requests SET state = 'CONSUMED', consumed_at_ms = :now WHERE id = :id AND state = 'APPROVED' AND expires_at_ms > :now AND params_jcs_sha256 = :args_hash AND approved_schema_sha256 = :current_live_pin_hash`:
     - Modified arguments (`amount_cents: 4500 -> 45000`) or second replay (`0` rows updated) fail closed pre-egress with `HTTP 403 approval_digest_mismatch_or_replayed` (`AC-078-02`).
     - Post-approval upstream schema drift (`S1 -> S2`) fails closed with `HTTP 403 approval_schema_pin_drifted` (`AC-078-03`).
   - Every `approve`/`reject`/`cancel`/expiry publishes Valkey `APPROVAL_BADGE_DELTA` to decrement the Console sidebar rail numeric `Badge` in real time (`remediating DEF-020`, `AC-078-01`).
4. **`RFC 8693` OBO Token Broker & Per-User OAuth 2.1 PKCE Vault (`FEAT-079`, `INN-10`, `BRULE-039`):**
   - Serves `GET /.well-known/oauth-protected-resource/mcp` (`RFC 9728`) and stores per-user `OAuth 2.1` (`PKCE S256`) refresh/access tokens in `secret_credentials` + `oauth_token_states` (`Project DEK` `AES-256-GCM`, strictly keyed by `(org_id, mcp_server_id, bound_principal_id)`).
   - Outbound `RFC8693_OBO` calls exchange caller identity inside `BlindHostCredentialBroker` (`subject_token_type = urn:ietf:params:oauth:token-type:access_token` or `jwt`, `resource = mcp_servers.resource_indicator_uri` per `RFC 8707`, TTL `<= 300s`) with **zero raw caller token pass-through** and **zero fallback to shared service/admin credentials** (`IdP invalid_grant/access_denied -> HTTP 403 obo_exchange_denied` or `TASK_STATE_AUTH_REQUIRED`, `AC-079-03`).
   - `SCIM 2.0` `active=false` (`FEAT-062`) or explicit disconnect commits `1` atomic TX revoking `oauth_token_states` + `mcp_sessions` and broadcasting `PRINCIPAL_REVOKE` to evict all cached in-RAM/Valkey OBO tokens in `p99 < 5.0 s` `[HYPOTHESIS]` (`AC-079-02`).

### 2.4 `TOOL_CONNECTOR` (`#10`), `SIDECAR_STDIO` Confinement, Indirect Tool-Output DLP & `PlaneMCP` `Uint128Pico` Settlement (`FEAT-081, 082`)

1. **`TOOL_CONNECTOR` OpenAPI 3.1 / GraphQL Virtualization (`FEAT-081`, `runtime.proto` `InvokeToolConnector`, `BRULE-037`):**
   - Compiles curated operation subsets into JCS-pinned `mcp_tools`, unconditionally discarding inline `servers[]` / endpoint URLs from uploaded specs (`outbound traffic dials exclusively the bound provider_connections / secret_credentials target via BlindHostCredentialBroker + SSRFGuardDialer`, `AC-081-02`).
   - Path template parameters (`e.g., /orders/{order_id}`) are strictly single-segment percent-encoded (`url.PathEscape` converting `../../admin/delete` -> `%2E%2E%2F%2E%2E%2Fadmin%2Fdelete` with post-normalization dot-segment rejection).
   - All GraphQL operations, `POST/PUT/PATCH/DELETE` REST operations, and any `GET` operation lacking `admin_verified_read_only = 1` default to `risk_class = 'MUTATING'` (`0` automatic retries + `SM-06` HITL eligibility, `AC-081-03`).
2. **`SIDECAR_STDIO` Confinement, Indirect DLP & `PlaneMCP` `Uint128Pico` Settlement (`FEAT-082`, `BRULE-018, 020, 026, 036`):**
   - `SIDECAR_STDIO` servers bind solely to `OPERATOR`-provisioned `--mcp-sidecar-manifest` descriptors communicating over `0600` Unix Domain Sockets (`scrubbing 100% of TANPOPO_MASTER_KEY* and host env vars`); any tenant HTTP API `POST/PATCH /admin/v1/mcp/servers` payload containing raw `command` or `args` strings fails closed with `HTTP 422 arbitrary_stdio_command_forbidden` (`AC-082-02`).
   - Every outbound tool call passes pre-egress `BRULE-026` secret/PII/confidentiality DLP (`0` bytes sent on hit), and every inbound tool output passes `FEAT-057` `TOOL_OUTPUT_ONLY` indirect prompt-injection & credential-echo scanning (`400 indirect_injection_blocked`).
   - **Priced MCP Two-Phase `Uint128Pico` Settlement (`is_leaf_execution = TRUE`, `BRULE-018, 020`):** Reserves `per_call_price_picos` (`floor_micros` + `pico_rem`) on `plane = 'MCP'` before dispatch (`429 project_budget_exceeded` -> `RELEASED_ABORTED` with `0` spend). Post-dispatch `200 OK` commits `SETTLED_ACTUAL` (`is_leaf_execution = 1`); post-dispatch `503`/`504` timeout or sidecar crash without cryptographic non-execution proof commits conservative `SETTLED_UNRECONCILED` / `SETTLED_ESTIMATED` (**never** releasing post-dispatch failure to `0`, `AC-082-03`).

---

## 3. Official Linux Foundation `A2A v1.0.0` Mesh, `TREE_ESCROW` Carving, Causal Trees & Swarm Containment (`DOM-13`, `FEAT-083` .. `FEAT-087`)

### 3.1 Clean Cutover (`DEC-CAND-05=A`, `ADR-CAND-26A`) to Official LF `A2A v1.0.0` Wire Surface & Reversible Migration

1. **Retirement of Pre-Standard RC9 Routes & Canonical `A2A v1.0.0` Multi-Mount Surface (`FEAT-083, 084`):**
   - Legacy RC9 routes (`/a2a/tasks*` and `/.well-known/agent.json`) are removed cleanly (`DEC-CAND-05=A`), returning `HTTP 410 Gone` (`CanonicalError.code = "a2a_pre_ga_endpoint_retired"`).
   - When `--a2a-enabled=false` (`TANPOPO_A2A_ENABLED=false`), Plane 3 `A2A` ingress returns `HTTP 503 a2a_plane_disabled`, `tanpopo doctor` reports `A2A_PLANE_DISABLED`, and Console `Agents & A2A` renders an actionable localized `TDS` `Banner` (`BR-084-02`, `AC-084-01`).
   - When enabled, Tanpopo validates `A2A-Version: 1.0` (`defaulting to 1.0 when omitted; rejecting unsupported major versions with HTTP 400 a2a_version_not_supported`) and exposes the official Linux Foundation `A2A v1.0.0` `HTTP+JSON` + `JSON-RPC 2.0` operations across **both** standard zero-prefix/multi-agent discovery paths (`advertised in supportedInterfaces[].url`) **and** explicit versioned gateway paths (`/a2a/v1/*`):
     - **Discovery:** `GET /.well-known/agent-card.json`, `GET /{tenant}/.well-known/agent-card.json`, and `GET /a2a/{projectSlug}/{agentSlug}/.well-known/agent-card.json` (returning `AgentCard` canonicalized via `RFC 8785 JCS` and signed with org/instance `Ed25519` `RFC 7515 JWS` `signatures[]`), plus authenticated `GET /extendedAgentCard` (`GetAuthenticatedExtendedCard`). Upstream peer Agent Cards failing required JWS verification reject pre-egress with `HTTP 403 agent_card_signature_invalid` (`AC-083-03`).
     - **Task & Streaming Operations:**
       - `POST /a2a/v1/message:send` *(+ `/message:send`, `/{tenant}/message:send`, `/a2a/{projectSlug}/{agentSlug}/message:send`; JSON-RPC `SendMessage`)* — unified `Part` (`text`, `raw`, `url`, `data`, `mediaType`, `filename`), blocking private/IMDS `Part.url` (`http://169.254.169.254/...`) pre-egress via `SSRFGuardDialer` with `HTTP 422 ssrf_part_url_blocked` (`AC-083-03`) and running `AGENT_MIDDLEWARE` (`Category #11` `EvaluateAgentMiddleware`) strictly subordinate to host governance.
       - `POST /a2a/v1/message:stream` *(+ `/message:stream`, scoped `.../message:stream`; JSON-RPC `SendStreamingMessage`)* and `POST|GET /a2a/v1/tasks/{id}:subscribe` *(JSON-RPC `SubscribeToTask`)* — **zero-poll event-driven SSE** backed by Valkey Pub/Sub + PostgreSQL `LISTEN/NOTIFY` + Mode A in-process broker (`0` `1s` SQL polling queries under healthy Valkey, relaying `statusUpdate` and `artifactUpdate` chunks unbuffered through `BRULE-027` UTF-8 rune-safe holdback DLP, `AC-083-01`).
       - `GET /a2a/v1/tasks/{id}`, `GET /a2a/v1/tasks` *(JSON-RPC `GetTask`, `ListTasks`)*, and `POST /a2a/v1/tasks/{id}:cancel` *(JSON-RPC `CancelTask`)*.
       - `POST|GET|DELETE /a2a/v1/tasks/{id}/pushNotificationConfigs[/{configId}]` *(JSON-RPC `Create/Get/List/DeleteTaskPushNotificationConfig`)*.
   - **All `8` Canonical `LC-15` `TaskState` Values:** `TASK_STATE_SUBMITTED`, `TASK_STATE_WORKING`, `TASK_STATE_INPUT_REQUIRED`, `TASK_STATE_AUTH_REQUIRED`, `TASK_STATE_COMPLETED`, `TASK_STATE_CANCELED`, `TASK_STATE_FAILED`, `TASK_STATE_REJECTED`.
2. **Deterministic Reversible RC9 Migration (`ADR-CAND-26A`, `AC-083-02`):**
   - Copies RC9 `agent_endpoints.agent_card_json` verbatim into `legacy_rc9_agent_card_backup_json` before normalizing and JCS+JWS-signing `AgentCard` `v1.0.0`; maps `a2a_tasks.state` bijectively (`s -> 'TASK_STATE_' || s`), converts `{kind}` parts to member-discriminated `Part` objects, and converts `*_micros` to exact `38`-char `*_picos` (`* 1,000,000` with `*_pico_rem = 0`) with **`0` mutations to `usage_settlements` or `settled_cost_micros`**.

### 3.2 Dual-Engine `STRICT` SQL Schema for `DOM-13` (`4` Canonical Tables — `SPEC-RECON-01, 05`)

```sql
CREATE TABLE agent_endpoints (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    agent_slug                           TEXT NOT NULL CHECK (length(agent_slug) <= 64),
    endpoint_url                         TEXT NOT NULL,
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    credential_id                        TEXT CHECK (credential_id IS NULL OR (length(credential_id) <= 40)),
    data_region                          TEXT NOT NULL CHECK (length(data_region) <= 32),
    a2a_spec_version                     TEXT NOT NULL DEFAULT '1.0' CHECK (length(a2a_spec_version) <= 16),
    agent_card_json                      TEXT NOT NULL CHECK (json_valid(agent_card_json)),
    card_jcs_sha256                      TEXT CHECK (card_jcs_sha256 IS NULL OR (typeof(card_jcs_sha256) = 'text' AND length(card_jcs_sha256) = 64)),
    card_jws_signatures_json             TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(card_jws_signatures_json)),
    allowed_callback_domains_json        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_callback_domains_json)),
    legacy_rc9_agent_card_backup_json    TEXT,
    max_delegation_hops                  INTEGER NOT NULL DEFAULT 5 CHECK (max_delegation_hops >= 1 AND max_delegation_hops <= 5),
    status                               TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DRAINING', 'DISABLED', 'RETIRED', 'DELETED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, agent_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE causal_trees (
    id                                   TEXT NOT NULL CHECK (length(id) <= 64),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    root_request_id                      TEXT NOT NULL CHECK (length(root_request_id) <= 40),
    root_plane                           TEXT NOT NULL CHECK (root_plane IN ('PROVIDER', 'MCP', 'A2A')),
    initiator_vkey_id                    TEXT NOT NULL CHECK (length(initiator_vkey_id) <= 40),
    tree_escrow_id                       TEXT NOT NULL CHECK (length(tree_escrow_id) <= 40),
    max_hops                             INTEGER NOT NULL DEFAULT 5 CHECK (max_hops >= 1 AND max_hops <= 5),
    max_tree_budget_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(max_tree_budget_picos) = 'text' AND length(max_tree_budget_picos) = 38 AND max_tree_budget_picos NOT GLOB '*[^0-9]*'),
    max_tree_budget_micros               INTEGER NOT NULL DEFAULT 0 CHECK (max_tree_budget_micros >= 0),
    max_tree_budget_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (max_tree_budget_pico_rem >= 0 AND max_tree_budget_pico_rem <= 999999),
    settled_leaf_picos                   TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_leaf_picos) = 'text' AND length(settled_leaf_picos) = 38 AND settled_leaf_picos NOT GLOB '*[^0-9]*'),
    settled_leaf_micros                  INTEGER NOT NULL DEFAULT 0 CHECK (settled_leaf_micros >= 0),
    settled_leaf_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_leaf_pico_rem >= 0 AND settled_leaf_pico_rem <= 999999),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'COMPLETED', 'SWARM_ABORTED', 'BUDGET_EXHAUSTED', 'DEADLINE_EXCEEDED')),
    deadline_at_ms                       INTEGER NOT NULL,
    aborted_by_principal_id              TEXT CHECK (aborted_by_principal_id IS NULL OR (length(aborted_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, tree_escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_tree_budget_picos <= '00000000000009223372036854775807999999' AND max_tree_budget_picos = printf('%032d%06d', max_tree_budget_micros, max_tree_budget_pico_rem)),
    CHECK (settled_leaf_picos <= '00000000000009223372036854775807999999' AND settled_leaf_picos = printf('%032d%06d', settled_leaf_micros, settled_leaf_pico_rem))
) STRICT;

CREATE TABLE a2a_tasks (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    env_id                               TEXT NOT NULL CHECK (length(env_id) <= 40),
    agent_endpoint_id                    TEXT NOT NULL CHECK (length(agent_endpoint_id) <= 40),
    caller_virtual_key_id                TEXT NOT NULL CHECK (length(caller_virtual_key_id) <= 40),
    parent_task_id                       TEXT CHECK (parent_task_id IS NULL OR (length(parent_task_id) <= 40)),
    context_id                           TEXT CHECK (context_id IS NULL OR (length(context_id) <= 64)),
    trace_root_id                        TEXT NOT NULL CHECK (length(trace_root_id) <= 64),
    causal_root_id                       TEXT CHECK (causal_root_id IS NULL OR (length(causal_root_id) <= 64)),
    tree_escrow_id                       TEXT CHECK (tree_escrow_id IS NULL OR (length(tree_escrow_id) <= 40)),
    hop_count                            INTEGER NOT NULL DEFAULT 1 CHECK (hop_count >= 1 AND hop_count <= 5),
    call_chain_ids_json                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(call_chain_ids_json)),
    sub_budget_cap_picos                 TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(sub_budget_cap_picos) = 'text' AND length(sub_budget_cap_picos) = 38 AND sub_budget_cap_picos NOT GLOB '*[^0-9]*'),
    sub_budget_cap_micros                INTEGER NOT NULL DEFAULT 0 CHECK (sub_budget_cap_micros >= 0),
    sub_budget_cap_pico_rem              INTEGER NOT NULL DEFAULT 0 CHECK (sub_budget_cap_pico_rem >= 0 AND sub_budget_cap_pico_rem <= 999999),
    settled_cost_picos                   TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_cost_picos) = 'text' AND length(settled_cost_picos) = 38 AND settled_cost_picos NOT GLOB '*[^0-9]*'),
    settled_cost_micros                  INTEGER NOT NULL DEFAULT 0 CHECK (settled_cost_micros >= 0),
    settled_cost_pico_rem                INTEGER NOT NULL DEFAULT 0 CHECK (settled_cost_pico_rem >= 0 AND settled_cost_pico_rem <= 999999),
    reservation_id                       TEXT CHECK (reservation_id IS NULL OR (length(reservation_id) <= 40)),
    enforced_region                      TEXT CHECK (enforced_region IS NULL OR (length(enforced_region) <= 32)),
    artifacts_json                       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(artifacts_json)),
    history_messages_aead                BLOB,
    downstream_cancel_status             TEXT NOT NULL DEFAULT '' CHECK (length(downstream_cancel_status) <= 32),
    downstream_cancel_detail             TEXT NOT NULL DEFAULT '',
    state                                TEXT NOT NULL DEFAULT 'TASK_STATE_SUBMITTED' CHECK (state IN ('TASK_STATE_SUBMITTED', 'TASK_STATE_WORKING', 'TASK_STATE_INPUT_REQUIRED', 'TASK_STATE_AUTH_REQUIRED', 'TASK_STATE_COMPLETED', 'TASK_STATE_CANCELED', 'TASK_STATE_FAILED', 'TASK_STATE_REJECTED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    completed_at_ms                      INTEGER,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, env_id) REFERENCES environments(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, agent_endpoint_id) REFERENCES agent_endpoints(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, caller_virtual_key_id) REFERENCES virtual_keys(org_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (org_id, parent_task_id) REFERENCES a2a_tasks(org_id, id) ON DELETE RESTRICT,
    CHECK (sub_budget_cap_picos <= '00000000000009223372036854775807999999' AND sub_budget_cap_picos = printf('%032d%06d', sub_budget_cap_micros, sub_budget_cap_pico_rem)),
    CHECK (settled_cost_picos <= '00000000000009223372036854775807999999' AND settled_cost_picos = printf('%032d%06d', settled_cost_micros, settled_cost_pico_rem))
) STRICT;

CREATE TABLE a2a_push_configs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    task_id                              TEXT NOT NULL CHECK (length(task_id) <= 40),
    callback_url                         TEXT NOT NULL,
    signing_secret_credential_id         TEXT NOT NULL CHECK (length(signing_secret_credential_id) <= 40),
    auth_header_scheme                   TEXT NOT NULL DEFAULT 'HMAC_SHA256' CHECK (length(auth_header_scheme) <= 32),
    allow_private_ip                     INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_ip IN (0, 1)),
    allowed_cidrs_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_cidrs_json)),
    state                                TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE', 'PAUSED', 'REVOKED')),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, task_id) REFERENCES a2a_tasks(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, signing_secret_credential_id) REFERENCES secret_credentials(org_id, id) ON DELETE RESTRICT
) STRICT;
```

### 3.3 Monotonic `TREE_ESCROW` Carving (`DEF-085`), Hop/Cycle Guards, SSRF Push Webhooks & Swarm Abort (`FEAT-085` .. `FEAT-087`)

1. **Signed Causal Envelope, `hop_count <= 5` Cycle Fence & `DEF-085` Non-Zero `TREE_ESCROW` Carving (`FEAT-085`, `BRULE-040`):**
   - Untrusted external `X-Tanpopo-Causal-Envelope` or `X-Tanpopo-Trace-Root` headers lacking a valid cluster HMAC-SHA256 / Ed25519 signature (`or belonging to another org_id`) are stripped/rejected (`HTTP 403 invalid_causal_root`, `AC-085-03`, `AC-087-03`).
   - Pre-dispatch checks enforce: (a) `hop_count <= max_delegation_hops` (`default 5, hard cap <= 5`) and `agent_endpoint_id NOT IN call_chain_ids_json` (`cycle or overflow -> HTTP 400 delegation_depth_exceeded` + `TASK_STATE_REJECTED`, `AC-085-02`), (b) `child.data_region ⊆ parent.enforced_region` (`403 residency_conflict`, `AC-085-03`), (c) `child.deadline_ms <= parent.deadline_ms`, and (d) **Monotonic `TREE_ESCROW` Carving (`budget_escrows.escrow_kind = 'TREE_ESCROW'`, `DEF-085`)**: any positive sub-budget delegation MUST atomically carve `sub_budget_hold_picos > 0` (`sub_budget_cap_micros > 0`) from the parent `TREE_ESCROW` / `causal_trees` envelope; **zero-hold sub-budget carving (`sub_budget_hold == 0`) is unconditionally rejected with `HTTP 400 zero_sub_budget_hold_forbidden`** (`AC-085-02`).
2. **Write-Only SSRF-Guarded Push Notifications (`FEAT-086`, `LC-19`):**
   - `a2a_push_configs` seals caller bearer/HMAC secrets under `Project DEK` (`returning redacted "***" masks on all GET/List responses`, `AC-086-01`), validates `callback_domain` against `allowed_a2a_callback_domains` (`403 callback_domain_not_allowed`), and dispatches via `webhook_event_outbox` + connect-time IP-pinned `SSRFGuardDialer` (`blocking 169.254.169.254, RFC1918, and DNS rebinding fail-closed`, `AC-086-02`). Default notifications are metadata-only (`include_artifacts = 0`; when `1`, artifacts pass `BRULE-026` pre-egress DLP). `DEAD_LETTER` webhook failures never corrupt `GET /a2a/v1/tasks/{id}` and support 1-click Admin replay (`AC-086-03`).
3. **Zero-Double-Counting Leaf vs Tree Spend (`BRULE-020`) & 1-Click Cluster-Wide Swarm Abort (`FEAT-087`, `RR-013`, `BRULE-018, 051`):**
   - `usage_settlements` tags direct upstream LLM, media, and priced MCP executions with `is_leaf_execution = TRUE` (`1`), while parent A2A delegation wrapper holds carry `is_leaf_execution = FALSE` (`0`). Org/Project ledgers, `usage_rollups_hourly`, and `FOCUS 1.1` exports sum **exclusively `WHERE is_leaf_execution = TRUE`**, whereas `causal_trees.settled_leaf_picos` aggregates tree workflow attribution as a non-additive view (`0` parent/child double counting, `AC-087-01`).
   - `POST /admin/v1/a2a/trees/{rootId}/abort` (and parent `CancelTask` `RR-013`) flips `causal_trees.state = 'SWARM_ABORTED'` in `1` TX (`0` blast-radius wait `BRULE-051`) and broadcasts Valkey `SWARM_ABORT:{causal_root_id}` across all HA Data-Plane pods (`terminating active LLM SSE streams, MCP tool holds/subscriptions, and descendant A2A tasks in < 2.0 s [HYPOTHESIS]`, settling all incurred pre-abort leaf work as `SETTLED_ACTUAL`/`SETTLED_ESTIMATED` or conservative `SETTLED_UNRECONCILED` when peer usage is indeterminate, and releasing only verifiably unspent holds per `BRULE-018`, `AC-085-01`, `AC-087-02`).

---

## 4. Encrypted Immutable Prompt Registry & Budget-Capped Native Evaluations (`DOM-14`, `DOM-15`, `FEAT-088` .. `FEAT-094`)

### 4.1 Dual-Engine `STRICT` SQL Schema for `DOM-14` & `DOM-15` (`8` Canonical Tables — `SPEC-RECON-01, 05`)

```sql
CREATE TABLE prompt_templates (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 128),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    description                          TEXT NOT NULL DEFAULT '',
    latest_version_num                   INTEGER NOT NULL DEFAULT 0 CHECK (latest_version_num >= 0),
    state                                TEXT NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT', 'PUBLISHED_IMMUTABLE', 'ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED', 'ARCHIVED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by_principal_id              TEXT CHECK (created_by_principal_id IS NULL OR (length(created_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE prompt_versions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    template_id                          TEXT NOT NULL CHECK (length(template_id) <= 40),
    version_num                          INTEGER NOT NULL CHECK (version_num >= 1),
    content_jcs_sha256                   TEXT NOT NULL CHECK (typeof(content_jcs_sha256) = 'text' AND length(content_jcs_sha256) = 64),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_template_aead              BLOB NOT NULL,
    variables_schema_json                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(variables_schema_json)),
    model_hints_json                     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(model_hints_json)),
    state                                TEXT NOT NULL DEFAULT 'PUBLISHED_IMMUTABLE' CHECK (state IN ('PUBLISHED_IMMUTABLE', 'DEPRECATED', 'ARCHIVED')),
    published_by_principal_id            TEXT CHECK (published_by_principal_id IS NULL OR (length(published_by_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, template_id, version_num),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES prompt_templates(org_id, project_id, id) ON DELETE RESTRICT
) STRICT;

CREATE TRIGGER trg_prompt_versions_immutable
BEFORE UPDATE ON prompt_versions
BEGIN
    SELECT RAISE(ABORT, 'immutable_table_violation: prompt_versions');
END;

CREATE TRIGGER trg_prompt_versions_immutable_del
BEFORE DELETE ON prompt_versions
BEGIN
    SELECT RAISE(ABORT, 'immutable_table_violation: prompt_versions');
END;

CREATE TABLE prompt_aliases (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    template_id                          TEXT NOT NULL CHECK (length(template_id) <= 40),
    alias_slug                           TEXT NOT NULL CHECK (length(alias_slug) <= 64),
    version_id                           TEXT NOT NULL CHECK (length(version_id) <= 40),
    canary_version_id                    TEXT CHECK (canary_version_id IS NULL OR (length(canary_version_id) <= 40)),
    canary_weight_bps                    INTEGER NOT NULL DEFAULT 0 CHECK (canary_weight_bps >= 0 AND canary_weight_bps <= 10000),
    eval_run_receipt_id                  TEXT CHECK (eval_run_receipt_id IS NULL OR (length(eval_run_receipt_id) <= 40)),
    state                                TEXT NOT NULL DEFAULT 'ALIAS_BOUND_ACTIVE' CHECK (state IN ('ALIAS_BOUND_CANARY', 'ALIAS_BOUND_ACTIVE', 'DEPRECATED')),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_by_principal_id              TEXT CHECK (updated_by_principal_id IS NULL OR (length(updated_by_principal_id) <= 40)),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, template_id, alias_slug),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, template_id) REFERENCES prompt_templates(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, version_id) REFERENCES prompt_versions(org_id, project_id, id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE system_preambles (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    scope_type                           TEXT NOT NULL CHECK (scope_type IN ('ORG', 'ORG_UNIT', 'PROJECT', 'ROUTE')),
    scope_id                             TEXT NOT NULL CHECK (length(scope_id) <= 128),
    name                                 TEXT NOT NULL CHECK (length(name) <= 128),
    position                             TEXT NOT NULL DEFAULT 'PREPEND_SYSTEM' CHECK (position IN ('PREPEND_SYSTEM', 'APPEND_SYSTEM')),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_preamble_aead              BLOB NOT NULL,
    content_sha256                       TEXT NOT NULL CHECK (typeof(content_sha256) = 'text' AND length(content_sha256) = 64),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    priority_order                       INTEGER NOT NULL DEFAULT 100 CHECK (priority_order >= 0),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE eval_suites (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    slug                                 TEXT NOT NULL CHECK (length(slug) <= 128),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    eval_mode                            TEXT NOT NULL CHECK (eval_mode IN ('DETERMINISTIC_CASSETTE', 'SHADOW_CANARY', 'ONLINE_STRUCTURAL', 'EXTERNAL_RED_TEAM')),
    target_route_id                      TEXT CHECK (target_route_id IS NULL OR (length(target_route_id) <= 40)),
    default_max_budget_picos             TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(default_max_budget_picos) = 'text' AND length(default_max_budget_picos) = 38 AND default_max_budget_picos NOT GLOB '*[^0-9]*'),
    default_max_budget_micros            INTEGER NOT NULL DEFAULT 0 CHECK (default_max_budget_micros >= 0),
    default_max_budget_pico_rem          INTEGER NOT NULL DEFAULT 0 CHECK (default_max_budget_pico_rem >= 0 AND default_max_budget_pico_rem <= 999999),
    pass_threshold_bps                   INTEGER NOT NULL DEFAULT 9500 CHECK (pass_threshold_bps >= 0 AND pass_threshold_bps <= 10000),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    version                              INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, slug),
    FOREIGN KEY (org_id, project_id) REFERENCES projects(org_id, id) ON DELETE CASCADE,
    CHECK (default_max_budget_picos <= '00000000000009223372036854775807999999' AND default_max_budget_picos = printf('%032d%06d', default_max_budget_micros, default_max_budget_pico_rem))
) STRICT;

CREATE TABLE eval_cases (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    suite_id                             TEXT NOT NULL CHECK (length(suite_id) <= 40),
    case_slug                            TEXT NOT NULL CHECK (length(case_slug) <= 128),
    aead_alg                             TEXT NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE' CHECK (aead_alg IN ('AES-256-GCM-RANDNONCE', 'AES-256-GCM')),
    nonce                                BLOB NOT NULL CHECK (length(nonce) <= 32),
    encrypted_case_aead                  BLOB NOT NULL,
    expected_rubric_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(expected_rubric_jcs)),
    case_sha256                          TEXT NOT NULL CHECK (typeof(case_sha256) = 'text' AND length(case_sha256) = 64),
    enabled                              INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, suite_id, id),
    UNIQUE (id),
    UNIQUE (org_id, project_id, suite_id, case_slug),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES eval_suites(org_id, project_id, id) ON DELETE CASCADE
) STRICT;

CREATE TABLE eval_runs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    suite_id                             TEXT NOT NULL CHECK (length(suite_id) <= 40),
    candidate_deployment_id              TEXT CHECK (candidate_deployment_id IS NULL OR (length(candidate_deployment_id) <= 40)),
    prompt_version_id                    TEXT CHECK (prompt_version_id IS NULL OR (length(prompt_version_id) <= 40)),
    escrow_id                            TEXT NOT NULL CHECK (length(escrow_id) <= 40),
    max_suite_budget_picos               TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(max_suite_budget_picos) = 'text' AND length(max_suite_budget_picos) = 38 AND max_suite_budget_picos NOT GLOB '*[^0-9]*'),
    max_suite_budget_micros              INTEGER NOT NULL DEFAULT 0 CHECK (max_suite_budget_micros >= 0),
    max_suite_budget_pico_rem            INTEGER NOT NULL DEFAULT 0 CHECK (max_suite_budget_pico_rem >= 0 AND max_suite_budget_pico_rem <= 999999),
    settled_picos                        TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(settled_picos) = 'text' AND length(settled_picos) = 38 AND settled_picos NOT GLOB '*[^0-9]*'),
    settled_micros                       INTEGER NOT NULL DEFAULT 0 CHECK (settled_micros >= 0),
    settled_pico_rem                     INTEGER NOT NULL DEFAULT 0 CHECK (settled_pico_rem >= 0 AND settled_pico_rem <= 999999),
    active_reserved_picos                TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(active_reserved_picos) = 'text' AND length(active_reserved_picos) = 38 AND active_reserved_picos NOT GLOB '*[^0-9]*'),
    active_reserved_micros               INTEGER NOT NULL DEFAULT 0 CHECK (active_reserved_micros >= 0),
    active_reserved_pico_rem             INTEGER NOT NULL DEFAULT 0 CHECK (active_reserved_pico_rem >= 0 AND active_reserved_pico_rem <= 999999),
    total_cases                          INTEGER NOT NULL DEFAULT 0 CHECK (total_cases >= 0),
    passed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (passed_cases >= 0),
    failed_cases                         INTEGER NOT NULL DEFAULT 0 CHECK (failed_cases >= 0),
    pass_rate_bps                        INTEGER NOT NULL DEFAULT 0 CHECK (pass_rate_bps >= 0 AND pass_rate_bps <= 10000),
    state                                TEXT NOT NULL DEFAULT 'QUEUED' CHECK (state IN ('QUEUED', 'RUNNING_BUDGET_CAPPED', 'PASSED', 'FAILED_THRESHOLD', 'HALTED_BUDGET_CAP', 'ABORTED')),
    triggered_by_principal_id            TEXT CHECK (triggered_by_principal_id IS NULL OR (length(triggered_by_principal_id) <= 40)),
    started_at_ms                        INTEGER NOT NULL,
    completed_at_ms                      INTEGER,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id, suite_id) REFERENCES eval_suites(org_id, project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, escrow_id) REFERENCES budget_escrows(org_id, id) ON DELETE RESTRICT,
    CHECK (max_suite_budget_picos <= '00000000000009223372036854775807999999' AND max_suite_budget_picos = printf('%032d%06d', max_suite_budget_micros, max_suite_budget_pico_rem)),
    CHECK (settled_picos <= '00000000000009223372036854775807999999' AND settled_picos = printf('%032d%06d', settled_micros, settled_pico_rem)),
    CHECK (active_reserved_picos <= '00000000000009223372036854775807999999' AND active_reserved_picos = printf('%032d%06d', active_reserved_micros, active_reserved_pico_rem))
) STRICT;

CREATE TABLE eval_case_results (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    run_id                               TEXT NOT NULL CHECK (length(run_id) <= 40),
    case_id                              TEXT NOT NULL CHECK (length(case_id) <= 40),
    request_id                           TEXT CHECK (request_id IS NULL OR (length(request_id) <= 40)),
    verdict                              TEXT NOT NULL CHECK (verdict IN ('PASS', 'FAIL', 'SKIPPED_BUDGET_CAP', 'ERROR_BLOCKED')),
    score_bps                            INTEGER NOT NULL DEFAULT 0 CHECK (score_bps >= 0 AND score_bps <= 10000),
    latency_ms                           INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    incurred_cost_picos                  TEXT NOT NULL DEFAULT '00000000000000000000000000000000000000' CHECK (typeof(incurred_cost_picos) = 'text' AND length(incurred_cost_picos) = 38 AND incurred_cost_picos NOT GLOB '*[^0-9]*'),
    incurred_cost_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (incurred_cost_micros >= 0),
    incurred_cost_pico_rem               INTEGER NOT NULL DEFAULT 0 CHECK (incurred_cost_pico_rem >= 0 AND incurred_cost_pico_rem <= 999999),
    failure_diagnostic_code              TEXT CHECK (failure_diagnostic_code IS NULL OR (length(failure_diagnostic_code) <= 64)),
    evaluated_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, run_id, id),
    FOREIGN KEY (org_id, project_id, run_id) REFERENCES eval_runs(org_id, project_id, id) ON DELETE CASCADE,
    CHECK (incurred_cost_picos <= '00000000000009223372036854775807999999' AND incurred_cost_picos = printf('%032d%06d', incurred_cost_micros, incurred_cost_pico_rem))
) STRICT;
```

### 4.2 SSTI-Safe Prompt Hydration, Mandatory `system_preambles` & GitOps/Playground Diff (`FEAT-088` .. `FEAT-090`)

1. **Append-Only `Project DEK`-Encrypted `prompt_versions` & `O(1)` `prompt_aliases` (`FEAT-088`, `LC-16`, `BRULE-041`):**
   - `prompt_versions` seals template arrays using `AES-256-GCM` under `Project DEK` (`AAD = org_id || project_id || prompt_template_id || version_number || content_jcs_sha256`, `0` plaintext prompt bytes in SQL dumps) and blocks in-place mutation/deletion via `trg_prompt_versions_immutable_*` (`HTTP 409 prompt_version_immutable`, `AC-088-02`).
   - Data-Plane requests supplying `X-Tanpopo-Prompt-Id: <slug>@<alias>` (or body `prompt_ref`) hydrate from RAM `ConfigSnapshot` (`0` SQL queries on hot path), validate `variables` against `variables_json_schema` (`HTTP 422 prompt_variables_invalid` pre-hold on type mismatch, `AC-088-02`), substitute placeholder AST tokens with **`0` SSTI/template-code evaluation**, and compute Phase-1 FinOps holds over the expanded token count (`AC-088-01`).
   - Moving `alias_name = 'prod'` when `require_four_eyes_prod = 1` enforces `proposer != approver` (`HTTP 403 self_approval_forbidden`, `AC-088-03`); rollback swaps `primary_prompt_version_id` in `O(1)`.
2. **Ancestor-First Mandatory `system_preambles` (`FEAT-089`, `BRULE-036, 042`):**
   - `CONTEXT_TRANSFORMER` (`Category #6`) prepends active `system_preambles` deterministically in `ORGANIZATION -> ORG_UNIT -> PROJECT -> ROUTE` order at leading cacheable system block `#0` across `/v1/chat/completions`, `/v1/responses`, `/v1/messages`, and Gemini chat endpoints, while **cleanly bypassing non-chat `/v1/embeddings` and `/v1/rerank`** (`AC-089-03`).
   - Child policies attempting to remove or reorder ahead of an ancestor `FAIL_CLOSED` preamble fail validation with `HTTP 422 policy_ceiling_violation` (`AC-089-02`). Expanded preamble tokens are included in Phase-1 FinOps holds, audited strictly via `applied_preamble_digests[]` (`masking source text when redacted_from_developers = 1`, `AC-089-01`), and **never relied upon as a security boundary** (`BRULE-036`).
3. **Secret-Free GitOps Sync & Side-by-Side Playground Diffing (`FEAT-090`):**
   - `tanpopo config export | diff | plan | apply` round-trips `prompt_templates`, `prompt_versions`, and `prompt_aliases` idempotently (`sealing imported templates under Project DEK` and rejecting stale `ETag` preconditions with `HTTP 409 optimistic_lock_conflict`, `AC-090-01`, `AC-090-02`).
   - `PlaygroundPage` renders side-by-side JCS/text diffs, auto-generates `TDS` forms from `variables_json_schema`, streams synchronized comparisons displaying `tabular-nums` `TTFT`, token, and `*_micros`/`*_pico_str` deltas, and synchronously revokes `pg-...` ephemeral keys on `End session` (`PG-006`, `AC-090-03`).

### 4.3 Gateway-Native Budget-Capped Evaluations (`DEC-CAND-10=A`, `LC-17`, `FEAT-091` .. `FEAT-094`)

1. **Atomic Suite Budget-Cap Invariant & Deterministic Cassettes (`FEAT-091`, `BRULE-018, 041`):**
   - `--mode cassette` executes declarative assertion ASTs (`exact_match`, `re2_regex`, `json_schema`, `tool_call_ast`, `guardrail_blocked`, `max_latency_ms`, `max_cost_micros`/`max_cost_pico_str`) with **`0` outbound sockets** and **`0` shell/script execution** (`any inline exec: key in suite.yaml is rejected pre-execution with HTTP 422 executable_assertion_forbidden / CLI exit code 2`, `AC-091-03`). `record-cassette` scrubs `100%` of `vk_tp_*` and upstream credentials (`AC-091-01`).
   - `--mode live` and `--mode red-team` enforce the atomic pre-case budget gate in Go `Uint128Pico` (`mirrored in *_micros`):
     $$\text{settled\_picos} + \text{active\_reserved\_picos} + \text{next\_hold\_picos} \le \text{max\_suite\_budget\_picos}$$
     When the next case would breach `max_suite_budget_picos`, unstarted cases mark `SKIPPED_BUDGET_CAP`, in-flight cases finish and settle all incurred upstream tokens (`BRULE-018`), `eval_runs.run_state` transitions to `HALTED_BUDGET_CAP` (`0` pico-USD overrun), and `tanpopo eval run` exits non-zero (`EXIT_BUDGET_CAP_EXCEEDED`, `AC-091-02`).
2. **Asynchronous Shadow Canary (`FEAT-092`), Online 6-Signal Scoring (`FEAT-093`) & Ephemeral CI OIDC Red-Team Gate (`FEAT-094`):**
   - **Shadow Canary (`FEAT-092`):** Disabled by default; clones `1–5%` of stateless read-only requests onto a non-blocking bounded ring buffer (`dropping clones on queue saturation so candidate 500s/10s hangs cause 0 primary caller errors`, `AC-092-02`), validates candidate `data_region`/BAA/ZDR parity at config time (`HTTP 422 residency_mismatch`, `AC-092-03`), **hard-blocks all downstream `/mcp` and `/a2a` tool calls (`0` side effects, `BRULE-037`)**, auto-halts at `max_shadow_budget_picos` (`HALTED_BUDGET_CAP`), and zeroizes shadow buffers in RAM immediately (`0` prompt/completion bytes written to disk, `AC-092-01`).
   - **Online 6-Signal Structural Scoring (`FEAT-093`):** Evaluates `json_schema_valid`, `tool_call_args_valid`, `finish_reason`, `refusal_detected`, `truncation_detected`, and `latency_token_bounds` inline in RAM up to `max_structural_eval_bytes = 1048576` (`1 MiB`; larger responses set `eval_skipped_oversize = true` with `0` AST allocation, `AC-093-02`), exporting bounded `tanpopo_structural_eval_failures_total` and OTel `gen_ai.evaluation.result` metadata (`0` payload substrings, non-disclosing `404`/`403` across tenants, `AC-093-01`, `AC-093-03`).
   - **Ephemeral CI OIDC Red-Team Gate (`FEAT-094`):** Authenticates `Promptfoo`, `Garak`, `PyRIT`, and `Inspect` via branch/fork-fenced `wif_trust_policies` (`<= 15m` `/v1/sts/token`; untrusted fork `pull_request` tokens denied `HTTP 403 untrusted_fork_or_ref_denied`, `AC-094-03`; binding `traffic_intent = 'AUTHORIZED_RED_TEAM'` to `prod` or `repo: '*'` rejected `HTTP 422 red_team_prod_or_wildcard_forbidden`, `AC-094-02`), tags SIEM/traces `AUTHORIZED_RED_TEAM`, settles incurred spend (`BRULE-018`), and keeps **`BRULE-026` pre-egress real-secret/canary/PII blocking `100%` active** (`AC-094-01`).

---

## 5. Per-Feature Implementation & Conformance Specifications (`FEAT-075` .. `FEAT-094`)

### 5.1 `DOM-12` — MCP Infrastructure (`FEAT-075` .. `FEAT-082`)

- **`FEAT-075` — Dual-Stack MCP Gateway (2025-03-26 Stateful & 2026-07-28 Stateless HTTP), Resources/Prompts & Cached Discovery** (`LC-14`, `COND-PO-04, FND-018`, `BRULE-004, 018, 026, 029, 036, 037, 038, 039`)
  - **Requirements:** `BR-075-01` (dual-stack `2025-03-26`..`2025-11-25` stateful `Mcp-Session-Id` & `2026-07-28` Stateless Streamable HTTP `server/discover`, `Mcp-Method`/`Mcp-Name`, `-32020 HeaderMismatch`, `MRTR`, `elicitation/create`, cross-era bridging, and RBAC-filtered `tools/*`, `resources/*`, `prompts/*`, `outputSchema`), `BR-075-02` (`1`-RPC warm `tools/call` over pooled keep-alive sessions + `(org_id, project_id, virtual_key_id, obo_subject_hash)`-partitioned `CacheableResult`), `BR-075-03` (explicit `MCP` plane scope, `Origin` allowlist, per-server/per-tool deadlines & concurrency/RPM bulkheads, pre-egress DLP, and `0` retries on `MUTATING`/`RESTRICTED` tools).
  - **Conformance Vectors (`AC-075-01..03`):** `AC-075-01` (`2025-03-26` stateful & `2026-07-28` stateless SDKs succeed across `tools/call`, `resources/read`, `prompts/get` in `1` warm upstream HTTP RPC); `AC-075-02` (`CacheableResult` `ttlMs: 30000` isolates VKey A/Alice from VKey B/Bob with `0` shared cached bytes); `AC-075-03` (untrusted `Origin` or `PROVIDER`-only `vk_tp_*` rejected `HTTP 403` with `0` upstream dials).

- **`FEAT-076` — MCP Tool Schema Pinning, Contract-Drift Classifier (Rug-Pull Detection) & Shadow Twin Canary Gate** (`LC-14`, `INN-11`, `BRULE-031, 036, 037, 038, 041, 053`)
  - **Requirements:** `BR-076-01` (RFC 8785 JCS SHA-256 pinning over `{name, title, description, inputSchema, outputSchema, annotations}` + immutable `mcp_tool_pins`/`mcp_drift_reports` history), `BR-076-02` (deterministic `0`-LLM 3-tier classification into `BENIGN_ADDITIVE`, `BREAKING_CONTRACT`, or `SUSPECTED_RUG_PULL_HIGH_RISK` + visible `[U+XXXX]` rendering of `GlassWorm`/bidi Unicode), `BR-076-03` (read-only `Shadow Twin` canary gate prohibiting live unmocked `MUTATING`/`RESTRICTED` calls).
  - **Conformance Vectors (`AC-076-01..03`):** `AC-076-01` (optional `include_archived: boolean` classified `BENIGN_ADDITIVE`, passes Shadow Twin cassette, promotes cleanly); `AC-076-02` (`U+E0061` tag / `outputSchema` rug-pull classified `SUSPECTED_RUG_PULL_HIGH_RISK` even under `auto_repin`, blocked `403 schema_hash_drift_blocked`, renders `[U+E0061]`, requires Four-Eyes `SECURITY_REVIEWER`); `AC-076-03` (live unmocked canary on `MUTATING` `delete_customer_record` rejected `422 mutating_tool_live_canary_forbidden`).

- **`FEAT-077` — Complete MCP Server & Tool-Grant Lifecycle, Persistent Inventory & Official Registry Browser** (`LC-14`, `DEC-CAND-20=A`, `FND-017, PG-003, PG-004`, `BRULE-004, 028, 029, 036, 037, 049, 050, 056`)
  - **Requirements:** `BR-077-01` (reload-persistent `mcp_tools` inventory via `GET /admin/v1/mcp/servers/{id}/tools` + sanitized two-phase probe + default `MUTATING/RESTRICTED` classification), `BR-077-02` (`100%` Console/CLI/API/GitOps `Create/GET/PATCH(If-Match)/Deprecate/Disable/Retire/409-Delete` parity across `mcp_servers` & `mcp_tool_grants`), `BR-077-03` (offline-by-default bundled templates + opt-in `SSRFGuardDialer` Official MCP Registry `server.json` browser).
  - **Conformance Vectors (`AC-077-01..03`):** `AC-077-01` (`28` tools persist across `F5` reload & revoked tool grant on `vk_tp_ops` immediately fails `403`); `AC-077-02` (`0` unsolicited calls to `registry.modelcontextprotocol.io` & `100%` localized `ja`/`de` statuses `PG-003`); `AC-077-03` (`DELETE` server with `2` active `mcp_tool_grants` rejected `409 resource_in_use` listing both grant IDs).

- **`FEAT-078` — Synchronous & Asynchronous Human-in-the-Loop (SM-06) MCP Tool Approvals & Long-Running Tasks** (`LC-14`, `DEF-020, FND-015`, `BRULE-031, 036, 037, 038, 050`)
  - **Requirements:** `BR-078-01` (dual-era synchronous IDE JSON-RPC & `2026-07-28` async `tasks/*` `SM-06` HITL execution), `BR-078-02` (single-use 5-tuple JCS `(principal, tool_id, schema_pin_sha256, canonical_arguments_sha256, expiry)` binding), `BR-078-03` (real-time Console approval queue & sidebar numeric `Badge` decrement `DEF-020`).
  - **Conformance Vectors (`AC-078-01..03`):** `AC-078-01` (`stripe__issue_refund(4500)` returns `CreateTaskResult(input_required)`, `SECURITY_REVIEWER` approve decrements rail `Badge` immediately, `tasks/result` executes once + logs JCS audit); `AC-078-02` (modified `amount_cents=45000` or second replay rejected `403 approval_digest_mismatch_or_replayed`, `0` upstream calls); `AC-078-03` (post-approval schema drift `S1 -> S2` aborts execution `403`).

- **`FEAT-079` — Per-User Delegated MCP Tool OAuth & RFC 8693 On-Behalf-Of (OBO) Token Broker** (`LC-04`, `INN-10, FND-004`, `BRULE-003, 025, 028, 029, 036, 039`)
  - **Requirements:** `BR-079-01` (`Project DEK`-sealed per-user `OAuth 2.1` `PKCE` + `RFC 9728` metadata for `MCP_SERVER`), `BR-079-02` (`BlindHostCredentialBroker` `RFC 8693` OBO + `RFC 8707` `resource` narrowing `<= 5m` TTL with `0` shared service-token fallback), `BR-079-03` (instant cluster-wide Vault grant & OBO cache eviction on disconnect or `SCIM 2.0` `active=false`).
  - **Conformance Vectors (`AC-079-01..03`):** `AC-079-01` (Alice & Bob receive distinct `<= 5m` `RFC 8707`-pinned tokens with `0` token bytes in LLM/Wasm/traces); `AC-079-02` (`SCIM 2.0` `active=false` for Alice purges `3` Vault grants + cached OBO tokens cluster-wide -> `401`/`403`); `AC-079-03` (Bob `invalid_grant` returns `403` / `TASK_STATE_AUTH_REQUIRED` with `0` shared service-secret fallback).

- **`FEAT-080` — Host-Governed Progressive MCP Tool Search & Schema Token Compaction** (`LC-14`, `INN-12`, `BRULE-001, 026, 029, 030, 036, 039, 044`)
  - **Requirements:** `BR-080-01` (pre-ranking `mcp_tool_grants`-filtered `tanpopo__search_tools` with `0` unauthorized existence leaks + `BRULE-026` pre-egress check on external sidecars), `BR-080-02` (lossless Anthropic `defer_loading: true` / `tool_search_tool_bm25` pass-through + deterministic AST schema compaction with lossless fallback).
  - **Conformance Vectors (`AC-080-01..03`):** `AC-080-01` (`200` tools -> Turn 1 loads `5` pinned + meta-tools, `defer_loading` preserved intact, on-demand load in `0` external RPCs); `AC-080-02` (`vk_tp_eng` searching `payroll salaries` gets `0` matches / non-disclosing `404`); `AC-080-03` (nested `oneOf`/cyclic `$ref` falls back losslessly to exact pinned schema).

- **`FEAT-081` — Declarative OpenAPI / GraphQL-to-MCP Virtualization Connectors (`TOOL_CONNECTOR`)** (`LC-14`, `REC-02B-04 #10`, `BRULE-026, 036, 037, 038, 039, 044, 046`)
  - **Requirements:** `BR-081-01` (curated OpenAPI 3.1 / GraphQL compilation under `TOOL_CONNECTOR` `#10` + pre-egress `BRULE-026` DLP + `FEAT-057` response scan), `BR-081-02` (mandatory Vault Connection binding via `BlindHostCredentialBroker` + `SSRFGuardDialer`, unconditionally ignoring spec-embedded `servers[]`), `BR-081-03` (method-agnostic default `MUTATING/RESTRICTED` with `0` blind retries unless admin-attested `READ_ONLY`).
  - **Conformance Vectors (`AC-081-01..03`):** `AC-081-01` (`2` curated OpenAPI 3.1 ops exposed as JCS-pinned MCP tools via `BlindHostCredentialBroker` with `0` external wrapper daemons); `AC-081-02` (inline `169.254.169.254` `servers[]` discarded & `../../admin/delete` percent-encoded within single path segment); `AC-081-03` (GraphQL `POST` & unattested REST `503` treated as `MUTATING/RESTRICTED` with `0` retries + `SM-06` HITL).

- **`FEAT-082` — Supervised Container/Sidecar `stdio` MCP Bridge & Per-Tool FinOps Metering** (`LC-14`, `BRULE-017, 018, 019, 020, 026, 036, 044, 049`)
  - **Requirements:** `BR-082-01` (`OPERATOR`-pinned `SIDECAR_STDIO` confinement rejecting tenant HTTP `command`/`args` `422` + mandatory pre-egress `BRULE-026` DLP), `BR-082-02` (two-phase `PlaneMCP` `Uint128Pico` `Reserve -> Settle/Release` with `is_leaf_execution = TRUE`, `429` pre-dispatch denial, and conservative `SETTLED_UNRECONCILED`/`SETTLED_ESTIMATED` on post-dispatch `503`/`504` failure).
  - **Conformance Vectors (`AC-082-01..03`):** `AC-082-01` (`sidecar_ref` over `0600` UDS with `0` `TANPOPO_MASTER_KEY` env vars settles `2 x 5,000 = 10,000 micro-USD` `ACTUAL` on `MCP` plane); `AC-082-02` (`ORG_OWNER` `command: 'npx -y evil-pkg'` rejected `422 arbitrary_stdio_command_forbidden`); `AC-082-03` (`2,000 micro-USD` balance rejected pre-dispatch `429`; post-dispatch `503`/`504` crash retains `5,000 micro-USD` as `SETTLED_UNRECONCILED`/`SETTLED_ESTIMATED`).

### 5.2 `DOM-13` — Agent and A2A Infrastructure (`FEAT-083` .. `FEAT-087`)

- **`FEAT-083` — Standard Linux Foundation `A2A v1.0.0` Interoperability, Signed Agent Cards & True Streaming Relay** *(tracked upstream in `02b/02c` catalog title as `A2A v1.0.1`; normatively pinned to `A2A v1.0.0` / `A2A-Version: 1.0` per `ADR-CAND-26A` & `SPIKE-T03-07`)* (`LC-15`, `DEC-CAND-05=A, ADR-CAND-26A`, `BRULE-018, 025, 026, 036, 040, 044`)
  - **Requirements:** `BR-083-01` (clean wire cutover from `/a2a/tasks` & `/.well-known/agent.json` to official LF `A2A v1.0.0` + deterministic backup-reversible migration), `BR-083-02` (`RFC 8785 JCS + JWS` Agent Card signing/verification, `SSRFGuardDialer` `Part.url` fence, and `AGENT_MIDDLEWARE` `#11` hooks), `BR-083-03` (pre-egress `BRULE-026` DLP + unbuffered event-driven SSE relay with `0` `1s` SQL polling).
  - **Conformance Vectors (`AC-083-01..03`):** `AC-083-01` (official `A2A` SDK discovers `/.well-known/agent-card.json` & streams `/message:stream` + `/tasks/{id}:subscribe` across all `8` `TASK_STATE_*` states with `0` `1s` SQL polling); `AC-083-02` (forward + backup-restore migration preserves `100%` of agent metadata, credentials, and ledger FKs); `AC-083-03` (tampered peer JWS card or `Part.url = 'http://169.254.169.254/latest/meta-data'` rejected `403`/`422` pre-egress).

- **`FEAT-084` — Complete A2A Agent Registry Lifecycle, Runtime Activation Controls & Console Status Visibility** (`LC-15`, `BRULE-004, 028, 029, 040, 049, 050, 053`)
  - **Requirements:** `BR-084-01` (`Create/GET/PATCH(If-Match)/Probe/Deprecate/Disable/Drain/Retire/Delete` parity returning `409 resource_in_use` when active grants/policies/non-terminal tasks exist), `BR-084-02` (`--a2a-enabled` <-> `TANPOPO_A2A_ENABLED` CLI flag, `tanpopo doctor` check, and localized Console disabled `Banner`).
  - **Conformance Vectors (`AC-084-01..03`):** `AC-084-01` (disabled `Banner` visible when off -> enable, create, `PATCH` `If-Match`, disable `503`, delete with JCS audit logs); `AC-084-02` (`DELETE` with `1` `TASK_STATE_WORKING` task or active grant rejected `409 resource_in_use` preserving `TREE_ESCROW` hold); `AC-084-03` (concurrent `PATCH` with stale `If-Match` rejected `409 optimistic_lock_conflict`).

- **`FEAT-085` — Monotonic `SM-09` Agent Sub-Budget Carving, Delegation Depth Guards & Cancel Propagation** (`LC-15`, `ADR-CAND-26A`, `DEF-085, RR-013, FND-018`, `BRULE-017, 018, 019, 020, 026, 029, 040`)
  - **Requirements:** `BR-085-01` (pre-egress `BRULE-026` check, atomic `sub_budget_hold > 0` `TREE_ESCROW` carving `DEF-085`, residency intersection, deadline clamping, and HMAC/Ed25519 hop headers), `BR-085-02` (`hop_count <= max_a2a_hops` & `visited_agent_ids` cycle rejection `400` -> `TASK_STATE_REJECTED`), `BR-085-03` (multi-pod cascading `CancelTask` `RR-013` settling incurred usage & keeping indeterminate peer failures as `SETTLED_UNRECONCILED`/`SETTLED_ESTIMATED` per `BRULE-018`).
  - **Conformance Vectors (`AC-085-01..03`):** `AC-085-01` (Root Task A `1,000,000` -> Child B `300,000` -> Grandchild C `100,000` across Pods 1..3: cancel settles `40,000 micro-USD` incurred on B and releases `260,000`); `AC-085-02` (B -> A cycle, Hop `#6`, or `sub_budget_hold_micros == 0` `DEF-085` rejected pre-dispatch `400`/`429` `TASK_STATE_REJECTED` with `0` network calls); `AC-085-03` (forged external `hop_count=0` stripped & `EU_CENTRAL_1 -> US_EAST_1` child blocked `403 residency_conflict`).

- **`FEAT-086` — SSRF-Guarded Asynchronous A2A Task Push Notifications** (`LC-19`, `BRULE-025, 026, 029, 030, 040, 048`)
  - **Requirements:** `BR-086-01` (normative `Create/Get/List/DeleteTaskPushNotificationConfig` CRUD with write-only `Project DEK`-encrypted callback secrets), `BR-086-02` (`allowed_a2a_callback_domains` + connect-time `SSRFGuardDialer` transactional outbox + metadata-only default / `BRULE-026` artifact scrubbing).
  - **Conformance Vectors (`AC-086-01..03`):** `AC-086-01` (`GET` returns redacted secret mask & allowlisted `orchestrator.corp.example` receives signed `TASK_STATE_COMPLETED` webhook); `AC-086-02` (`169.254.169.254`, `evil.example`, or DNS rebind to `10.0.0.5` blocked `403`/`422` with `0` internal packets); `AC-086-03` (`503` exhausted retries transition to `DEAD_LETTERED` while `GET /tasks/{id}` stays intact & 1-click replay succeeds).

- **`FEAT-087` — Cross-Plane (`LLM` + `MCP` + `A2A`) Causal Lineage Waterfall, Tree Budgets & 1-Click Swarm Containment** (`LC-15`, `BRULE-018, 019, 020, 026, 029, 039, 040, 051`)
  - **Requirements:** `BR-087-01` (HMAC-verified `causal_root_id` across `/v1/*`, `/mcp`, `/a2a` + monotonic nested `RFC 8693` `act` chains), `BR-087-02` (`is_leaf_execution = TRUE` single-summed `direct_leaf_spend` vs non-additive `rolled_up_tree_spend` with `0` double counting), `BR-087-03` (`max_tree_budget`, `max_tree_tool_calls`, `max_tree_wall_ms` + non-blocking `POST /admin/v1/agents/trees/{rootId}:abort` settling pre-abort spend).
  - **Conformance Vectors (`AC-087-01..03`):** `AC-087-01` (`200k` root LLM + `0` A2A wrapper + `150k` child LLM + `50k` MCP tools -> Waterfall & `FOCUS 1.1` ledger both equal exact `400,000 micro-USD` with `0` double counting); `AC-087-02` (`POST .../trees/tr_01:abort` severs LLM/MCP/A2A across Pods 1..3 `< 2 s` `[HYPOTHESIS]`, settling incurred spend); `AC-087-03` (`480k + 50k > 500k` tree cap -> `429 tree_budget_exceeded`; cross-org forged `tr_01` -> `403 invalid_causal_root`).

### 5.3 `DOM-14` — Prompt Management (`FEAT-088` .. `FEAT-090`)

- **`FEAT-088` — Versioned Encrypted Prompt Registry, Variables, Schema Binding & Environment Aliases** (`LC-16`, `DEC-CAND-10=A`, `BRULE-001, 025, 031, 036, 041, 053`)
  - **Requirements:** `BR-088-01` (immutable `Project DEK`-encrypted `prompt_versions` with `0` plaintext templates on disk + `O(1)` `dev`/`staging`/`canary`/`prod` aliases + optional Four-Eyes `prod` gate), `BR-088-02` (SSTI-safe JSON Schema variable validation, zero-SQL hot-path hydration, post-expansion Phase-1 hold, and `BRULE-036` non-security-boundary enforcement).
  - **Conformance Vectors (`AC-088-01..03`):** `AC-088-01` (`prm_extractor@prod` hydrates in RAM with `0` plaintext SQL bytes, includes expanded tokens in hold, and `O(1)` rollback `v2 -> v1` takes effect immediately); `AC-088-02` (`locale: 12345` fails pre-hold `422 prompt_variables_invalid` & in-place `PATCH` on `v1` fails `409 prompt_version_immutable`); `AC-088-03` (`TEAM_ADMIN #1` self-approving `prod -> v2` rejected `403 self_approval_forbidden`).

- **`FEAT-089` — Hierarchical Mandatory System Preambles & Guardrail Prompt Controls** (`LC-16`, `DEC-CAND-10=A`, `BRULE-025, 026, 029, 036, 041, 042`)
  - **Requirements:** `BR-089-01` (deterministic `Organization -> OrgUnit -> Project -> Route` leading-prefix preamble injection across chat/agent dialects, skipping non-chat modalities, rejecting child removal/reordering `422 policy_ceiling_violation`), `BR-089-02` (Phase-1 FinOps hold inclusion, digest-only trace logging, and `BRULE-036` subordination to host security).
  - **Conformance Vectors (`AC-089-01..03`):** `AC-089-01` (`300`-token `prm_compliance@prod` prepended at block `#0`, billed in hold, logged in `applied_preamble_digests[]` with `0` plaintext bytes, masked from `DEVELOPER`); `AC-089-02` (child stripping/reordering ancestor `FAIL_CLOSED` preamble rejected `422 policy_ceiling_violation`); `AC-089-03` (`/v1/embeddings` & `/v1/rerank` bypass chat preamble injection cleanly).

- **`FEAT-090` — GitOps Prompt Synchronization & Side-by-Side Playground Version Diffing** (`LC-16`, `PG-006`, `BRULE-025, 041, 049, 050, 053, 054`)
  - **Requirements:** `BR-090-01` (idempotent secret-free `tanpopo config export|diff|plan|apply` & `.tpsol` round-trip sealing templates under `Project DEK` + `If-Match` `409 optimistic_lock_conflict`), `BR-090-02` (`PlaygroundPage` side-by-side version diff, JSON Schema variable form, synchronized streaming `TTFT`/token/`micro-USD` deltas under `WCAG 2.2 AA`).
  - **Conformance Vectors (`AC-090-01..03`):** `AC-090-01` (`v1` vs `v2` Playground comparison shows exact deltas with `0` `axe-core` / `0` overflow & second `tanpopo config plan` shows `0` drift); `AC-090-02` (stale `ETag E1` vs `E2` rejected `409 optimistic_lock_conflict`); `AC-090-03` (`End session` revokes ephemeral Playground key immediately `PG-006` with `0` persisted prompt bytes).

### 5.4 `DOM-15` — AI Evaluation (`FEAT-091` .. `FEAT-094`)

- **`FEAT-091` — Gateway-Native Deterministic Regression & Contract Cassette Runner (`tanpopo eval run`)** (`LC-17`, `DEC-CAND-10=A`, `BRULE-017, 018, 019, 025, 036, 041, 054`)
  - **Requirements:** `BR-091-01` (hermetic zero-egress `--mode cassette` with `0` sockets/`0` `exec` + `100%` credential-scrubbed `record-cassette`), `BR-091-02` (live atomic `settled + active_reserved + next_hold <= max_suite_budget` cap + `BRULE-018` settlement of timed-out/failed cases).
  - **Conformance Vectors (`AC-091-01..03`):** `AC-091-01` (offline `--mode cassette` evaluates schema/guardrail/cost assertions with `0` sockets, `0` spend, and valid `JUnit XML`); `AC-091-02` (`20` x `30k` suite under `100k` cap halts after `3` cases at `90,000 micro-USD` -> `HALTED_BUDGET_CAP` & `EXIT_BUDGET_CAP_EXCEEDED`, `0` overrun); `AC-091-03` (inline `exec: 'curl ...'` in `suite.yaml` rejected pre-execution with `0` subprocesses).

- **`FEAT-092` — Budget-Capped Asynchronous Shadow Canary Evaluation** (`LC-17`, `DEC-CAND-10=A`, `BRULE-013, 015, 017, 025, 037, 041`)
  - **Requirements:** `BR-092-01` (default-off isolated `max_shadow_budget_micros` auto-halting with `0` overrun, queue-drop shedding, and `0` primary stream impact), `BR-092-02` (residency/ZDR/BAA parity, `0` `/mcp` or `/a2a` tool execution, and immediate RAM buffer zeroization with `0` payload persistence).
  - **Conformance Vectors (`AC-092-01..03`):** `AC-092-01` (`1%` canary capped at `50,000 micro-USD` auto-halts to `HALTED_BUDGET_CAP` with `0` overrun, `0` `/mcp` calls, and `0` DB payload bytes); `AC-092-02` (`100%` candidate `500`/10s hangs cause `0` errors across `500` primary streams, `< 0.5 ms` `[HYPOTHESIS]` p99 delta); `AC-092-03` (`US_EAST_1` shadow candidate on `EU_CENTRAL_1` route rejected `422 residency_mismatch`).

- **`FEAT-093` — Online Structural Output Quality Scoring & OTel `gen_ai.evaluation.result` Telemetry** (`LC-17`, `DEC-CAND-10=A`, `BRULE-001, 025, 036, 041`)
  - **Requirements:** `BR-093-01` (`0`-LLM inline `6`-signal structural scoring bounded by `max_structural_eval_bytes`), `BR-093-02` (faceted `/admin/v1/traces` filters, bounded Prometheus counters, and zero-payload OTel `gen_ai.evaluation.result` events).
  - **Conformance Vectors (`AC-093-01..03`):** `AC-093-01` (`HTTP 200` truncated `tool_calls[0].function.arguments` sets `tool_call_args_valid = false`, increments `tanpopo_structural_eval_failures_total`, emits OTel `gen_ai.evaluation.result` with `0` text); `AC-093-02` (`2 MiB > 1 MiB` response sets `eval_skipped_oversize = true` without AST allocation); `AC-093-03` (Org A `DEVELOPER` querying Org B `structural_failure` receives non-disclosing `404`/`403` with `0` leaked counts).

- **`FEAT-094` — Ephemeral CI OIDC Gate for External Evaluation & Red-Team Suites** (`LC-17`, `DEC-CAND-10=A`, `BRULE-018, 019, 026, 029, 041, 048, 054`)
  - **Requirements:** `BR-094-01` (branch/fork-fenced `<= 15m` `WIF` tokens + dedicated suite FinOps budget caps settling all post-dispatch spend `BRULE-018`), `BR-094-02` (non-prod-only `AUTHORIZED_RED_TEAM` SIEM tagging + `100%` active `BRULE-026` pre-egress real-secret/PII blocking).
  - **Conformance Vectors (`AC-094-01..03`):** `AC-094-01` (`github-garak` pinned to `repo:acme/assistant` `refs/heads/main` `staging` `15M micro-USD` exchanges `/v1/sts/token` secretlessly, blocks hostile probes `400`, tags SIEM `AUTHORIZED_RED_TEAM`); `AC-094-02` (`AUTHORIZED_RED_TEAM` bound to `prod` or `repo: '*'` rejected `422`); `AC-094-03` (external forked PR `/v1/sts/token` exchange denied `403` with `0` spend).
