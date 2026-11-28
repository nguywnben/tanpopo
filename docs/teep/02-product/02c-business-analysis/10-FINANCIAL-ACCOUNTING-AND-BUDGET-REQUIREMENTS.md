# 10 — AI Financial Accounting, Cost Taxonomy & Budget Governance Requirements

- **Document ID:** `TEEP-02C-DOC-10`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governed Features:** `FEAT-006`, `FEAT-016`..`FEAT-018`, `FEAT-020`, `FEAT-027`, `FEAT-031`, `FEAT-033`, `FEAT-035`, `FEAT-037`..`FEAT-043`, `FEAT-075`, `FEAT-082`, `FEAT-083`, `FEAT-085`, `FEAT-087`, `FEAT-091`..`FEAT-094`, `FEAT-125`, `FEAT-127`..`FEAT-129`, `FEAT-138`, `FEAT-139`
- **Approved Strategic Decisions Embedded:** `DEC-CAND-01 = OPTION A` (`Apache-2.0` Enterprise FinOps), `DEC-CAND-02 = SCEN-E`, `DEC-CAND-07 = OPTION B` (Capability-gated Realtime Token Broker vs BiDi Proxy metering), `DEC-CAND-10 = OPTION A` (Budget-capped native evaluation)
- **Deferred `TEEP-03` Technical Decisions:** `DEC-CAND-08` (Monetary fixed-point representation & sub-micro rounding), `DEC-CAND-22` (Distributed hot-path budget admission & lease algorithm), `DEC-CAND-23` (Realtime capability admission & session drain), `DEC-CAND-25` (Batch/media staging)

---

## 1. Non-Conflated Four-State Usage Taxonomy & Separate Vendor Invoice Reconciliation (`BRULE-017`)

Every financial figure stored in Tanpopo ledgers, exposed in `/admin/v1/finops/*`, rendered in the Astryx Web Console, or exported in `FOCUS 1.1` / CSV / signed settlement receipts **must** carry an explicit, non-conflated accounting classification — AND must keep **usage-derived gateway-settled cost (`FEAT-042` `PERIOD_SEALED_GATEWAY_METERED`)** strictly separate from **invoice-reconciled external vendor cost (`FEAT-043` `INVOICE_RECONCILED` / `INVOICE_VARIANCE_FLAGGED`)**:

| Cost State | Definition & Provenance | When Produced | Permitted Aggregations & UI Treatment |
|---|---|---|---|
| **`ACTUAL`** | Usage-derived settled cost computed from **authoritative upstream usage counters** (`input_tokens`, `cached_tokens`, `output_tokens`, `reasoning_tokens`, `image_count`, `audio_seconds`, `video_seconds`, `ocr_pages`) multiplied by the frozen `RateCard` (`EXACT`). | Completed synchronous/streaming calls AND **failed, interrupted, cancelled, expired, or non-cancellably continued** upstream items/jobs that report billable upstream usage. | Included in gateway-settled spend, hard budget consumption, `FOCUS 1.1` usage-derived cost, and `FEAT-042` signed period receipts (`PERIOD_SEALED_GATEWAY_METERED`). |
| **`ESTIMATED`** | Usage-derived settled cost computed via **deterministic host fallback metering** (byte/tokenizer count, elapsed audio/video frames, or chunks emitted prior to client disconnect/upstream drop) when upstream omits authoritative counters. | Mid-stream client cancellation (`CT-10`), post-dispatch upstream socket drop/timeout with measurable prompt/partial output, or legacy/local endpoints lacking usage trailers. | Debited against budgets to prevent free-spend bypasses; explicitly column-separated from `ACTUAL` in UI and `FOCUS 1.1` (`X-Tanpopo-Usage-Accuracy = ESTIMATED`, `DEF-083`). |
| **`PROJECTED`** | Non-settled forward-looking exposure comprising (a) **active in-flight pre-request holds / `BATCH_ESCROW` / `SESSION_ESCROW` reservations** and (b) **rolling burn-rate period-end forecasts** (`FEAT-038`). | While requests, batches, async renders, or realtime sessions are in flight, or in FinOps forecast panels. | Active reserved holds count against available hard-budget headroom during admission (`avail = limit - actual - estimated - unreconciled - active_holds`); burn-rate forecasts are never mixed into settled ledger totals. |
| **`UNRECONCILED`** *(incl. `UNMETERED_FLAGGED`)* | Conservative usage-derived post-dispatch exposure where upstream usage metadata is unavailable/indeterminate (`ALT-UNMETERED-SPEND` — e.g., post-dispatch `504` timeout, peer `A2A`/`MCP` crash, unconfirmed direct realtime token, or failed batch missing usage counters). | Post-dispatch execution with unknown vendor billing or malformed adapter usage reports (`distinct from FEAT-043 vendor invoice variance`). | Conservatively debited/held against hard budgets until authoritative delayed usage arrives; blocks unannotated `FEAT-042` period sealing until reviewed, while external vendor bill comparison is tracked separately in `FEAT-043` (`INVOICE_RECONCILED` / `INVOICE_VARIANCE_FLAGGED`). |

---

## 2. Two-Phase Reservation, Full Incurred-Usage Settlement & Never-Release-On-Failure Rules (`BRULE-018`, `BRULE-019`)

1. **Pre-Request Worst-Case Hold & Idempotent At-Most-Once Settlement (`FEAT-037`, `LC-05`, `BRULE-019`):**
   - Before any upstream provider, priced MCP tool (`FEAT-082`), A2A child task (`FEAT-085`), or billable evaluation call (`FEAT-091`..`094`) leaves Tanpopo, the Data Plane reserves a deterministic upper-bound hold across **every** applicable scope (`Enterprise -> Org -> OrgUnit -> Project -> Environment -> User/Virtual Key`, plus regional envelopes on `FEAT-138`).
   - Insufficient headroom rejects **pre-dispatch** with `HTTP 429` (`project_budget_exceeded`, `0` upstream cost incurred).
   - Period attribution stamps `billing_period_ref_ms` at reservation creation using half-open intervals `[period_start_ms, period_end_ms)` uniformly across Budgets, Rollups, and Chargeback (targeting `FND-005` / `DEF-078` remediation), and enforces **idempotent at-most-once settlement** per reservation/job ID across concurrent stream-close, webhook, and crash-recovery workers (`AC-037-04`, `AC-125-05`).
2. **Never Release Escrow/Holds Solely Because a Job Failed (`BRULE-018`):**
   - Settlement **must account for all incurred billable upstream usage** across succeeded, failed, interrupted, timed-out, cancelled, expired, partially completed, and non-cancellably continued upstream work (`Batch FEAT-125`, `Realtime FEAT-127`, `Async Video / Media FEAT-128`, `OCR FEAT-129`, `MCP FEAT-082`, `A2A FEAT-083/085/087`, `Timeouts/Retries/Idempotency FEAT-006/031/033`).
   - `RELEASED_ABORTED` (`0` spend) is permitted **strictly** when a call/item was rejected **pre-dispatch (`0` bytes sent upstream)** or the provider verifiably confirmed zero billable execution. Whenever post-dispatch final usage is unavailable, Tanpopo **never** releases escrow to zero — preserving conservative `SETTLED_ESTIMATED` or `SETTLED_UNRECONCILED` accounting pending delayed reconciliation.
3. **Asynchronous Batch, Video & Capability-Gated Realtime Escrow (`FEAT-125`, `127`, `128`, `BRULE-008`, `BRULE-010`):**
   - Durable `BATCH_ESCROW` and `SESSION_ESCROW` holds are isolated from short-lived interactive orphan-hold reclamation (`DEC-CAND-22`).
   - On batch or video cancellation (`IN_PROGRESS -> CANCELLING`), Tanpopo retains escrow until upstream execution halts, settling both pre-cancel items and any in-flight items that continued non-cancellably upstream (`AC-125-06`, `AC-128-06`).
   - In `DIRECT_EPHEMERAL_BROKER` realtime mode (`DEC-CAND-07=B`), handshake token expiry (`CONNECT_TOKEN_ISSUED`) **does NOT terminate an active session**; `SESSION_ESCROW` is sized to the maximum enforceable session horizon and retained conservatively unless authoritative non-redemption or session usage is confirmed (`AC-127-04`).
4. **Speculative Hedging, Shadow Mirroring & Suite Evaluation Caps (`FEAT-027`, `035`, `091`..`094`, `BRULE-015`, `BRULE-041`):**
   - **Hedging (`FEAT-035`, disabled by default):** Reserves worst-case holds for all permitted legs upfront; aborting the slower leg upon first-token lock settles all incurred loser-leg prefill/decode usage (`or conservative ESTIMATED/UNRECONCILED if post-dispatch usage is unknown`, `AC-035-04`).
   - **Shadow & Eval Caps (`FEAT-027`, `091`..`094`):** Enforce atomic `settled_micros + active_reserved_micros + next_hold_micros <= cap_micros` (settling post-dispatch shadow/eval timeouts per `BRULE-018`) and halt unstarted shadow/eval calls cleanly on exhaustion (`0` primary caller impact).

---

## 3. Multi-Dimensional Attribution & Cross-Plane Non-Double-Counting (`BRULE-020`)

1. **Attribution Dimensions (`FEAT-041`):** Every settlement record attributes cost cleanly across `enterprise_id`, `org_id`, `org_unit_id`, `project_id`, `environment`, `principal_id` (human or workload `WIF` subject), `virtual_key_id` (preserving immutable `key_id` + `key_prefix` even when two keys share a display name — `targeting DEF-077`), `provider_id`, `connection_id`, `logical_model`, `upstream_model`, `modality`, and validated `cost_center` / custom FinOps tags.
2. **Pricing Precedence & Historical Immutability (`FEAT-017`, `FEAT-020`, `FEAT-040`, `BRULE-006`):**
   - Conditional pricing rules evaluate prompt-cache read/write multipliers (`5m` vs `1h` TTLs), long-context cliff tiers (e.g., `<= 200k` vs `> 200k`), batch/priority/flex service tiers, PTU/committed-capacity spillover (`FEAT-016`), and optional internal platform markups (`list_cost`, `negotiated_effective_cost`, `internal_chargeback_cost`).
   - Every `usage_settlements` row freezes the applied `rate_card_version_id` and unit rates at settlement time; subsequent catalog refreshes or negotiated override edits never retroactively mutate closed ledger rows.
3. **Cross-Plane (`LLM + MCP + A2A`) Lineage Without Double Counting (`FEAT-087`, `BRULE-020`):**
   - In multi-hop agent workflows (`Parent A2A Task -> LLM Call -> Metered MCP Tool -> Child A2A Sub-Task -> Child LLM Call`), each leaf execution records its own **Direct Execution Spend**, while the causal root trace/task computes **Aggregated Tree Spend** strictly as a read-time/tree-budget rollup over `causal_root_id`. Organizational and project financial totals sum **Direct Execution Spend only**, preventing `2x`/`3x` double-counting across parent and child spans.

---

## 4. Burn-Rate Forecasting, Gateway Period Sealing vs Vendor Invoice Reconciliation (`FEAT-038`, `042`, `043`)

- **Proactive Forecasting & Anomaly Detection (`BRULE-023`):** Rolling velocity models compute projected period exhaustion timestamps (`projected_exhaustion_at`) and detect sudden per-key/per-model spend spikes, firing deduplicated threshold (`50%`, `80%`, `95%`, `100%` projected) and velocity-anomaly notifications (`DOM-19`).
- **Gateway Period Sealing (`FEAT-042`) vs Vendor Invoice Reconciliation (`FEAT-043`, `AC-043-04`):**
  1. **`FEAT-042` (`PERIOD_SEALED_GATEWAY_METERED`):** Produces `RFC 8785 JCS` + `Ed25519`-signed internal chargeback receipts over **usage-derived gateway-settled spend** (`blocking unreviewed SETTLED_UNRECONCILED rows unless explicitly annotated`).
  2. **`FEAT-043` (`INVOICE_RECONCILED` / `INVOICE_VARIANCE_FLAGGED`):** Imports delayed external vendor billing feeds (`AWS CUR`, `GCP BigQuery`, `Azure Cost Management`, `OpenAI`/`Anthropic` usage/invoice exports) across configurable provisional/final lag windows to compute **invoice-reconciled vendor cost and variance** by connection/date/model **without mutating historical `usage_settlements` rows** (`BRULE-006`, `BRULE-017`).
- **Deferred `TEEP-03` Evaluations:** Exact fixed-point unit scale (`DEC-CAND-08`) and distributed pod budget lease / Valkey algorithm (`DEC-CAND-22`) remain open for `TEEP-03` benchmarking under zero-float and zero-unauthorized-hard-cap-overrun invariants (`NFR-006`).
