# 10 — AI Financial Accounting, Cost Taxonomy & Budget Governance Requirements

- **Document ID:** `TEEP-02C-DOC-10`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governed Features:** `FEAT-016`..`FEAT-018`, `FEAT-020`, `FEAT-027`, `FEAT-035`, `FEAT-037`..`FEAT-043`, `FEAT-082`, `FEAT-087`, `FEAT-091`..`FEAT-094`, `FEAT-125`, `FEAT-127`..`FEAT-129`, `FEAT-138`, `FEAT-139`
- **Approved Strategic Decisions Embedded:** `DEC-CAND-01 = OPTION A` (`Apache-2.0` Enterprise FinOps), `DEC-CAND-02 = SCEN-E`, `DEC-CAND-07 = OPTION B` (Realtime Token Broker vs BiDi Proxy metering), `DEC-CAND-10 = OPTION A` (Budget-capped native evaluation)
- **Deferred `TEEP-03` Technical Decisions:** `DEC-CAND-08` (Monetary fixed-point representation & sub-micro rounding), `DEC-CAND-22` (Distributed hot-path budget admission & lease algorithm)

---

## 1. Non-Conflated Four-State Financial Cost Taxonomy (`BRULE-017`)

Every financial figure stored in Tanpopo ledgers, exposed in `/admin/v1/finops/*`, rendered in the Astryx Web Console, or exported in `FOCUS 1.1` / CSV / signed settlement receipts **must** carry an explicit, non-conflated accounting classification:

| Cost State | Definition & Provenance | When Produced | Permitted Aggregations & UI Treatment |
|---|---|---|---|
| **`ACTUAL`** | Settled cost computed from **authoritative upstream usage counters** (`input_tokens`, `cached_tokens`, `output_tokens`, `reasoning_tokens`, `image_count`, `audio_seconds`, `video_seconds`, `ocr_pages`) multiplied by a verified active `RateCard` (`EXACT`). | Normal completed synchronous, streaming (`include_usage`), batch, or multimodal requests. | Included in settled spend, hard budget consumption, `FOCUS 1.1` billed/effective cost, and signed chargeback receipts. |
| **`ESTIMATED`** | Settled cost computed via **deterministic host fallback metering** (byte/tokenizer count, elapsed audio frame duration, or output chunks emitted prior to client disconnect/upstream stream drop) when upstream omits final usage counters. | Mid-stream client cancellation (`CT-10`), upstream socket drop after partial SSE stream, or legacy/local endpoints lacking usage trailers. | Debited against budgets to prevent free-spend bypasses; explicitly badged/column-separated from `ACTUAL` in UI and `FOCUS 1.1` (`x_tanpopo_usage_accuracy = ESTIMATED`). |
| **`PROJECTED`** | Non-settled forward-looking exposure comprising (a) **active in-flight pre-request holds / `BATCH_ESCROW` reservations** and (b) **rolling burn-rate period-end forecasts** (`FEAT-038`). | While requests/batches/realtime sessions are in flight, or in FinOps forecast panels. | Reserved holds count against available hard-budget headroom during admission (`avail = limit - actual - estimated - active_holds`); burn-rate forecasts are never mixed into settled ledger totals. |
| **`UNRECONCILED`** *(incl. `UNMETERED_FLAGGED`)* | Settled execution where either (a) usage/rate metadata was missing/anomalous (`ALT-UNMETERED-SPEND`), or (b) settled gateway cost awaits or diverges beyond tolerance from an imported **upstream cloud billing statement** (`FEAT-043`). | Unpriced custom deployments without explicit zero-cost policy, malformed adapter usage reports, or monthly AWS CUR / GCP BigQuery / Azure / OpenAI invoice reconciliation variances. | Highlighted in FinOps variance & exception queues; blocks marking a monthly chargeback receipt `RECONCILED_FINAL` until reviewed or explained. |

---

## 2. Two-Phase Reservation, Escrow, Hedging, Shadow & Cancellation Rules

1. **Pre-Request Worst-Case Hold (`FEAT-037`, `LC-05`, `BRULE-019`):**
   - Before any upstream provider, paid MCP tool (`FEAT-082`), or billable evaluation call leaves Tanpopo, the Data Plane reserves a deterministic upper-bound hold (`max_input + max_output_cap` + modality fees) across **every** applicable scope in the hierarchy (`Enterprise -> Org -> OrgUnit -> Project -> Environment -> User/Virtual Key`).
   - If any hard-capped scope lacks sufficient headroom, admission rejects **before upstream egress** with `HTTP 429 project_budget_exceeded` (`0` upstream cost incurred).
   - Period attribution stamps `billing_period_ref_ms` at reservation creation and evaluates half-open intervals `[period_start_ms, period_end_ms)` uniformly across Budgets, Rollups, and Chargeback (`FND-005` / `DEF-078` closed).
2. **Asynchronous Batch & Realtime Escrow (`FEAT-125`, `FEAT-127`, `BRULE-008`, `BRULE-010`):**
   - Long-running `/v1/batches`, async video generation (`FEAT-128`), and constrained ephemeral realtime tokens (`DEC-CAND-07=B`) allocate a dedicated `BATCH_ESCROW` / `SESSION_ESCROW` hold bounded by batch manifest size or token `max_duration_seconds * max_rate`, settling actual/estimated usage on completion or token expiry + webhook reconciliation without starving short-lived request lease pools.
3. **Speculative Hedging & Shadow Traffic Caps (`FEAT-027`, `FEAT-035`, `BRULE-015`):**
   - **Hedging is disabled by default.** When explicitly enabled on a route, pre-request admission reserves worst-case holds for **all** permitted hedge legs upfront; cancelling the slower leg upon first-byte win releases only the unbilled portion and settles any upstream tokens already generated before socket teardown.
   - **Shadow mirroring & shadow canary evals (`FEAT-027`, `FEAT-092`)** require an explicit, separate `shadow_budget_cap`. Exhausting the shadow cap immediately disables shadow mirroring (`0` impact on primary caller traffic) and emits a `WARN` FinOps notification.
4. **Honest Cancellation & Mid-Stream Abort Accounting (`BRULE-018`):**
   - Cancelling an in-flight stream, batch job, A2A task, or realtime session **immediately aborts downstream sockets/tasks** to stop *future* spend, settles pre-abort consumed prompt + generated tokens (`ACTUAL` or `ESTIMATED`), and releases only the unused remainder of the reservation. Tanpopo **never** claims or implies that client cancellation reverses compute charges already incurred at the upstream provider.

---

## 3. Multi-Dimensional Attribution & Cross-Plane Non-Double-Counting (`BRULE-020`)

1. **Attribution Dimensions (`FEAT-041`):** Every settlement record attributes cost cleanly across `enterprise_id`, `org_id`, `org_unit_id`, `project_id`, `environment`, `principal_id` (human or workload `WIF` subject), `virtual_key_id` (preserving immutable `key_id` + `key_prefix` even when two keys share a display name — `DEF-077`), `provider_id`, `connection_id`, `logical_model`, `upstream_model`, `modality`, and validated `cost_center` / custom FinOps tags.
2. **Pricing Precedence & Historical Immutability (`FEAT-017`, `FEAT-020`, `FEAT-040`, `BRULE-006`):**
   - Conditional pricing rules evaluate prompt-cache read/write multipliers (`5m` vs `1h` TTLs), long-context cliff tiers (e.g., `<= 200k` vs `> 200k`), batch/priority/flex service tiers, PTU/committed-capacity spillover (`FEAT-016`), and optional internal platform markups (`list_cost`, `negotiated_effective_cost`, `internal_chargeback_cost`).
   - Every `usage_settlements` row freezes the applied `rate_card_version_id` and unit rates at settlement time; subsequent catalog refreshes or negotiated override edits never retroactively mutate closed ledger rows.
3. **Cross-Plane (`LLM + MCP + A2A`) Lineage Without Double Counting (`FEAT-087`, `BRULE-020`):**
   - In multi-hop agent workflows (`Parent A2A Task -> LLM Call -> Metered MCP Tool -> Child A2A Sub-Task -> Child LLM Call`), each leaf execution records its own **Direct Execution Spend**, while the causal root trace/task computes **Aggregated Tree Spend** strictly as a read-time/tree-budget rollup over `causal_root_id`. Organizational and project financial totals sum **Direct Execution Spend only**, preventing `2x`/`3x` double-counting across parent and child spans.

---

## 4. Burn-Rate Forecasting, Anomaly Detection & Invoice Reconciliation (`FEAT-038`, `042`, `043`)

- **Proactive Forecasting & Anomaly Detection (`BRULE-023`):** Rolling velocity models compute projected period exhaustion timestamps (`projected_exhaustion_at`) and detect sudden per-key/per-model spend spikes (e.g., runaway agent loops or unexpected cache-miss regressions), firing deduplicated threshold (`50%`, `80%`, `95%`, `100%` projected) and velocity-anomaly notifications (`DOM-19`).
- **Tamper-Evident Receipts & Cloud Billing Variance (`FEAT-042`, `FEAT-043`, `BRULE-035`):** Monthly close generates JCS canonical `FOCUS 1.1` exports and Ed25519-signed chargeback summaries; importing upstream vendor billing exports (`AWS CUR`, `GCP BigQuery`, `Azure Cost Management`, `OpenAI`/`Anthropic` usage CSV/JSON) reconciles gateway-settled totals against vendor-billed totals by connection/date/model and flags `UNRECONCILED` drift (`> configured % / USD threshold`) for FinOps review.
- **Deferred `TEEP-03` Evaluations:** Exact fixed-point unit scale (`nano-USD per 1M` + carry vs per-request ceiling vs `u128` decimal — `DEC-CAND-08`) and exact high-RPS pod budget lease vs Valkey Lua algorithm (`DEC-CAND-22`) remain open for `TEEP-03` benchmarking under zero-float and zero-unauthorized-hard-cap-overrun invariants (`NFR-006`).
