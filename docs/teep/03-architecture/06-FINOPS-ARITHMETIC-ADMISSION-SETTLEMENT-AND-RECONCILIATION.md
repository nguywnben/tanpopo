# 06 — AI FinOps Architecture: `Uint128Pico` Fixed-Point Arithmetic, Conserved Leases, Incurred-Usage Settlement & Invoice Reconciliation

- **Document ID:** `TEEP-03-DOC-06`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture`
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** (All target ADRs carry status **`PROPOSED`** pending Founder & Coordinator review at `TEEP-03 — ARCHITECTURE REVIEW GATE`; `QA-005` remains incomplete; `GATE-REL-07` remains **`BLOCKED`**; `0` `FND-*`, `DEF-*`, `PG-*`, or `RR-*` historical defects are claimed closed).
- **Related Architecture Documents & Proposed ADRs:** [`00-ARCHITECTURE-INDEX`](./00-ARCHITECTURE-INDEX.md), [`01-INTAKE-RECONCILIATION`](./01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md), [`02-SYSTEM-CONTEXT`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md), [`04-DATA-ARCHITECTURE`](./04-DATA-ARCHITECTURE-DUAL-ENGINE-STORAGE-AND-MIGRATIONS.md), [`07-GATEWAY-PROTOCOLS`](./07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md), [`08-AGENTIC-INFRASTRUCTURE`](./08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md), [`17-OPEN-CONFLICTS`](./17-OPEN-CONFLICTS-AND-FOUNDER-DECISION-AGENDA.md), [`00-ADR-INDEX`](./12-ADR-REGISTER/00-ADR-INDEX.md) ([`ADR-CAND-08`](./12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), [`ADR-CAND-23`](./12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md), [`ADR-CAND-25`](./12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26A`](./12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md)), and [`SPIKE-T03-04`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md).
- **Governed Domains, Enablers, Rules & Risks:** `DOM-02`, `DOM-03`, `DOM-05`, `DOM-06`, `DOM-12`, `DOM-13`, `DOM-15`, `DOM-21` (`FEAT-125..129` Async/Batch/Realtime/Media), `DOM-22` (`FEAT-130..133` Context/Memory/RAG/Vector), `DOM-23` (`FEAT-134..138` Privacy/HPKE/GDPR/PII/WORM/Sovereign Cells), `DOM-24` (`FEAT-139..142` Resilience/Chaos/What-If) · `ARCH-002`, `ARCH-003`, `ARCH-005`, `ARCH-013` · `BRULE-006..010`, `015`, `017..020`, `023`, `035`, `040`, `041`, `060` · `LC-05`, `LC-06`, `LC-08`, `LC-15`, `LC-17` · `NFR-001`, `002`, `006`, `008`, `009` · `FND-004`, `005`, `011`, `014`, `015` (`DEF-077`, `078`), `COND-PO-03`, `CONF-T03-03`, `TENS-T03-01`.

---

## 1. Zero-Float `Uint128Pico` / `Int128Pico` (`10^-12 USD`) Fixed-Point Kernel (`DEC-CAND-08`)

### 1.1 Empirical Disproof of `int64` Nano/Pico Scales & Verification of `Uint128Pico` (`SPIKE-T03-04`)

Benchmarking and numerical boundary analysis in [`SPIKE-T03-04`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md) (`[RUNTIME_VERIFIED_SCOPED]`) proved why neither RC9's `int64` `nano-USD` (`10^-9 USD`) nor a `64`-bit `int64` `pico-USD` (`10^-12 USD`) satisfies enterprise AI FinOps (`DEC-CAND-08`, [`ADR-CAND-08`](./12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md) `PROPOSED`):

| Candidate Representation | Unit Resolution | Sub-Micro Rate Fidelity (`\$0.0075 / 1M` Cached Token) | Maximum Cumulative Balance | `TEEP-03` Evaluation Verdict |
|---|---|---|---|---|
| **RC9 `int64` Micros + Nano Rates** (`[SOURCE_VERIFIED]`) | `10^-9 USD` (rate) / `10^-6 USD` (ledger) | **FAILS (`6.67%` error):** `\$0.0075 / 10^6 = \$0.0000000075 = 7.5` nano-USD -> truncates to `7` or `8` nano-USD per token. | `\$9,223,372,036,854.77` (`micros`) | **Rejected:** Sub-nano cached/embedding/character rates truncate; sub-micro single-call settlements lose fractional micro-USD remainders. |
| **64-Bit `int64` Pico-USD** | `10^-12 USD` | Exact (`7,500` pico-USD) | **FAILS (`\$9,223,372.04` ceiling):** `math.MaxInt64 / 10^12 = 9,223,372.036854... USD`. | **Rejected:** Overflows on annual/lifetime holding-company ledgers and `10^9`-call rollups (`\$50M+`). |
| **`Uint128Pico` / `Int128Pico` (`ADR-CAND-08` `PROPOSED`)** | **`10^-12 USD` (`1 USD = 10^12 picos`)** | **Exact (`7,500` pico-USD; supports down to `\$0.000001 / 1M` = `1` pico/token)** | **$\approx \$3.40 \times 10^{26}$ (`Uint128`)** (`settled 10^9 calls = \$50,000,000.00 with 0 overflow in SPIKE-T03-04`) | **Selected (`PROPOSED`):** `0` heap allocations (`struct { Hi, Lo uint64 }` via `math/bits`), `CGO_ENABLED=0`, `0` IEEE-754 floats. |

### 1.2 Arithmetic Primitives, `runtime.proto` Float Deprecation (`CONF-T03-03`) & Remainder Conservation

1. **Core `internal/pkg/fixedpoint` (`Tier 0`) Types:**
   - `Uint128Pico { Hi, Lo uint64 }`: Unsigned non-negative monetary amounts (`rates`, `holds`, `escrows`, `settlements`, `rollups`) implemented via stdlib `math/bits.Add64`, `Sub64`, `Mul64` (`128x64 -> 192`-bit intermediate checked against overflow), and `Div64` (`0` heap allocations).
   - `Int128Pico { Neg bool; Mag Uint128Pico }`: Signed exact amounts for `FEAT-043` vendor invoice variances (`billed - gateway_settled`) and signed reconciliation adjustments.
2. **Deprecation of `runtime.proto:200-201` `double` Audio Fields & Canonical `v1.1` Tags `7..12` (`CONF-T03-03`, `ADR-CAND-08`):**
   - Forensic source audit (`[SOURCE_VERIFIED]`) found `double audio_input_seconds = 3; double audio_output_seconds = 4;` in `proto/tanpopo/extension/v1/runtime.proto:200-201` (following `image_count = 1`, `image_pixels = 2`, `document_pages = 5`, `rerank_search_units = 6`).
   - Additive `runtime.proto` `v1.1` marks fields `3` and `4` `[deprecated = true]` and standardizes `MediaUsage` tags `7..12`: **`uint64 audio_input_millis = 7; uint64 audio_output_millis = 8; uint64 video_duration_millis = 9; uint64 tts_utf8_chars = 10; uint64 search_grounding_queries = 11; string raw_cost_override_pico_str = 12;`**. Host FinOps pricing computes audio cost purely in integer arithmetic:
     $$\text{Cost}_{\text{audio,picos}} = \left\lfloor \frac{\text{audio\_millis} \times \text{rate\_picos\_per\_second} + 500}{1000} \right\rfloor_{\text{half-even}}$$
     and rejects non-zero legacy `double` fields once bundled adapters migrate.
3. **Dual-Engine Persistence, Unsigned `*_pico_rem` Decomposition & OpenAPI `*_pico_str` Contract:**
   - **Authoritative Storage Conservation:** PostgreSQL stores exact `NUMERIC(38,0)` `*_picos`; SQLite stores `38`-digit zero-padded ASCII decimal `CHAR(38)` `*_picos`, paired across both engines with projected `INTEGER`/`BIGINT` `*_micros` (`floor(picos / 1,000,000)`) and unsigned `INTEGER` `*_pico_rem` (`picos % 1,000,000`, range `[0..999,999]`), preserving the exact lossless identity $\text{picos} = \text{micros} \times 1{,}000{,}000 + \text{pico\_rem}$ (`0` drift across `10^9` calls).
   - **Hold Ceiling vs Summary Rounding:**
     - *Phase-1 Legacy Hold Projection (`CeilMicros`):* $\text{Hold}_{\text{micros}} = \lceil \text{Hold}_{\text{picos}} / 10^6 \rceil = (\text{Hold}_{\text{picos}} + 999{,}999) \div 1{,}000{,}000$, ensuring micro-projected holds **never** under-reserve.
     - *Summary / Display Rounding (`HalfEvenMicros`):* Banker's `HalfEvenMicros` (`round-half-to-even` at `500,000` picos) is used **strictly** for rounded micro-USD summary/display projections — never for mutating stored `*_picos` or `*_micros + *_pico_rem` ledger rows.
   - **Backward-Compatible OpenAPI DTO Evolution:** Preserves every existing `int64` `*_micros` field while adding exact canonical integer string fields suffixed **`*_pico_str`** (safe for 53-bit browser `JSON.parse`, e.g., `"7500"`), rendered in Astryx Neutral monospace `tabular-nums`.

---

## 2. Four-Layer Rate-Card Precedence, `>25%` Quarantine, Multimodal Meters & FX Isolation

### 2.1 Deterministic 4-Layer Precedence (`BRULE-006`) & `>25%` Price-Swing Quarantine (`BRULE-007`)

1. **Strict Precedence Order (`FEAT-020`, `BRULE-006`):** Effective model capabilities and `rate_card_versions` resolve deterministically per `(org_id, connection_id, logical_model_id, timestamp_ms)` as:
   - **Layer 1 (`STICKY_ENTERPRISE_OVERRIDE`):** Negotiated org/connection PPA or custom enterprise rate override (`sticky across catalog syncs until explicitly unpinned`).
   - **Layer 2 (`LIVE_AUTHENTICATED_DISCOVERY`):** Provider-reported account-entitled metadata (`FEAT-019`, separated strictly from public unentitled catalog entries per `BRULE-005`).
   - **Layer 3 (`SIGNED_MODEL_INTELLIGENCE_PACK`):** Offline `.tpmpack` or opt-in sanitized remote catalog feed verified via `Ed25519` (`FEAT-018`, `NFR-012`).
   - **Layer 4 (`CUSTOM_ADMIN_DECLARATION`):** Administrator-authored model/rate card (including explicit `SELF_HOSTED_ZERO_COST` for on-prem GPUs without chargeback).
   - **Unpriced Fail-Closed Invariant (`BRULE-007`):** If a target deployment resolves to **zero rate card** and is **not** explicitly flagged `SELF_HOSTED_ZERO_COST`, pre-request admission fails closed (`HTTP 422 model_pricing_unconfigured`) whenever any budget scope applies (`0` silent free-spend bypasses).
2. **`>25%` Catalog Price-Swing Quarantine (`BRULE-007`):** When Layer 2 or Layer 3 sync observes $|R_{\text{candidate}} - R_{\text{active}}| \times 10{,}000 > 2{,}500 \times R_{\text{active}}$ (`default 25% threshold [DESIGN_PROPOSAL], configurable per org`), the candidate version is staged in `catalog_price_quarantines` (`PENDING_FINOPS_REVIEW`) and emits a deduplicated FinOps notification (`BRULE-048`) while live traffic continues settling against the prior approved `rate_card_version_id`. Every `usage_settlements` row freezes `rate_card_version_id` and applied unit rates at settlement time (`100%` historical immutability).

### 2.2 Tiered Multimodal Unit Pricing & PTU Formulas (`FEAT-016`, `017`, `040`, `128`, `129`)

| Metered Dimension | Canonical Integer Input Unit (`runtime.proto` `v1.1`) | Exact `Uint128Pico` Settlement Formula (`Tiered & Service-Multiplier Aware`) |
|---|---|---|
| **Text, Cache & Reasoning Tokens** (`FEAT-001..005, 040`) | `input_tokens`, `output_tokens`, `cache_read_tokens` (`5m`/`1h`), `cache_write_tokens` (`5m`/`1h`), `reasoning_tokens` | Selects context cliff tier (`e.g., total_prompt_tokens <= 200,000` vs `> 200,000`) and service multiplier (`BATCH=0.5x`, `FLEX`, `STANDARD=1.0x`, `PRIORITY`): $\sum_{u} N_u \times R_{u,\text{tier},\text{svc}}$ |
| **Speech & Realtime Audio** (`FEAT-127, 128`) | `audio_input_millis` (`= 7`), `audio_output_millis` (`= 8`) + audio tokens where applicable | $\text{RoundHalfEven}\big((\text{audio\_in\_ms} \times R_{\text{in\_sec}} + \text{audio\_out\_ms} \times R_{\text{out\_sec}}) / 1000\big) + \text{TokenCost}$ |
| **Image Generation & Editing** (`FEAT-128`) | `image_count` (`= 1`), `image_pixels` (`= 2`, `width * height`), `quality_tier` (`standard`/`hd`) | $N_{\text{img}} \times R_{\text{img},\text{res},\text{qual}} + \lceil \text{image\_pixels} \times R_{\text{megapixel}} / 10^6 \rceil_{\text{half-even}}$ |
| **Async Video Generation** (`FEAT-128`) | `video_duration_millis` (`= 9`), `resolution_tier` (`720p`/`1080p`), `fps` | $\text{RoundHalfEven}(\text{video\_duration\_millis} \times R_{\text{video\_sec},\text{res}} / 1000)$ |
| **OCR, TTS, Search Grounding, Rerank & Priced MCP** (`FEAT-082, 128, 129, 132`) | `document_pages` (`= 5`), `tts_utf8_chars` (`= 10`), `search_grounding_queries` (`= 11`), `rerank_search_units` (`= 6`), `raw_cost_override_pico_str` (`= 12`), `mcp_tool_calls` | $N_{\text{pages}} \times R_{\text{page}} + N_{\text{chars}} \times R_{\text{char}} + N_{\text{ground}} \times R_{\text{ground}} + N_{\text{rerank}} \times R_{\text{rerank}} + N_{\text{tool}} \times R_{\text{tool}}$ *(or validated exact `Uint128Pico` parse of `raw_cost_override_pico_str` when authoritative upstream per-call cost is returned)* |
| **PTU / Committed Capacity & Spillover** (`FEAT-016`) | Reserved `PTU` units (`hourly_commit_picos`) + spillover PAYG deployment | Calls routed to a `PTU` deployment settle `list_cost_picos` (shadow reference) and `0` marginal `negotiated_effective_cost_picos` within committed quota while `ptu_capacity_commitments` accrues hourly fixed amortization; excess traffic bursting to PAYG settles at PAYG rates (`FEAT-030`). |
| **Three Cost Perspectives & Display-Only FX** (`FEAT-040, 041`) | `list_cost_picos`, `negotiated_effective_cost_picos`, `internal_chargeback_cost_picos` | $\text{Chargeback}_{\text{picos}} = \text{Effective}_{\text{picos}} + \text{RoundHalfEven}(\text{Effective}_{\text{picos}} \times \text{markup\_bps} / 10{,}000) + \text{flat\_fee\_picos}$. Optional FX (`EUR`, `JPY`, `GBP`, `VND`) multiplies read-time presentation DTOs only — **never** stored or compared in budget enforcement. |

---

## 3. Distributed Hot-Path Budget Admission, `LWM` Cutover & Sovereign Cell Envelopes (`DEC-CAND-22`)

### 3.1 Hierarchical Conserved Pod-Slice Lease Architecture ([`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md) `PROPOSED`, `ARCH-002`)

To eliminate per-request SQL row locks (`56.86 req/s` RC9 PG16 bottleneck `[RUNTIME_VERIFIED_SCOPED]`) while mathematically guaranteeing **`0 micro-USD` unauthorized hard-cap overrun** (`NFR-006`, `COND-PO-03`), `ADR-CAND-22` enforces a strict global conservation law across every budget ledger (`Enterprise -> Org -> OrgUnit -> Project -> Env -> VirtualKey`):

$$\text{Settled}_{\text{Actual+Est+Unrec}} + \text{Escrows}_{\text{Batch+Session+Tree}} + \sum_{c \in \text{Cells}} \text{CellEnvelope}_c + \sum_{p \in \text{Pods}} \text{PodLease}_p + \text{CentralUnallocated} = \text{HardLimit}_{\text{Picos}}$$

```mermaid
flowchart TD
    Req["Incoming Request (Worst-Case Hold H_picos)"] --> CheckMode{"Remaining Global Pool > LWM (15%)?"}
    CheckMode -- "Regime 1: Ample Headroom (~90% Traffic)" --> LocalCAS["In-Process Pod-Slice Atomic CAS (< 500 ns, 0 Network/SQL Lock)"]
    LocalCAS -- "Slice Sufficient" --> Admit["ADMITTED: Stamp billing_period_ref_ms & Dispatch"]
    LocalCAS -- "Pod Slice Low" --> Refill["Refill Bounded Lease Slice from Valkey Lua / Regional Cell Pool (TTL=15s)"]
    Refill -- "Granted" --> LocalCAS
    Refill -- "Pool Crossed LWM" --> CentralLua
    CheckMode -- "Regime 2: Near Exhaustion (<= LWM 15%)" --> CentralLua["Flush Pod Slack -> Centralized Valkey Lua Multi-Scope Hold (or SQL in Mode A)"]
    CentralLua -- "Headroom >= H_picos Across All 6 Scopes" --> Admit
    CentralLua -- "Insufficient Headroom (or Isolated Cell Slice = 0)" --> Reject429["HTTP 429 project_budget_exceeded / budget_partition_lease_exhausted (0 Bytes Sent)"]
```

1. **Empirical Verification (`SPIKE-T03-04`, `[RUNTIME_VERIFIED_SCOPED]`):** Across `200` concurrent goroutines distributed over `8` simulated Data-Plane pods racing `\$0.05` holds against a `\$5.00` hard project cap under `go test -race`, **`90%`** of admissions completed on the lock-free local pod-slice fast path, `LWM` (`85%` consumed) cleanly revoked unused pod slack into central coordination for the final penny boundary, and **exactly `100 / 200` callers were admitted (`\$5.000000` total, `0 micro-USD` overrun, `0` false `429` starvation before exhaustion)**.
2. **Valkey Primary Failover & `valkey_hold_checkpoints` Recovery (`ARCH-013`, `COND-PO-03`, `FND-014`):**
   - Every DP pod writes periodic checkpoints (`every 2s` + on LWM flush) to `valkey_hold_checkpoints(org_id, ledger_id, node_id, lease_epoch, active_hold_picos, active_inflight_streams)`.
   - If Valkey restarts or promotes a replica (`detected via changed Valkey run_id / missing epoch key`), a single distributed-lease leader (`distributed_leases`) increments `lease_epoch` (fencing stale Lua scripts), reconstructs authoritative Valkey state from `SQL budget_ledgers + budget_escrows + active valkey_hold_checkpoints` before opening new slice grants, and if Valkey remains unreachable, falls back deterministically to direct PostgreSQL transactional holds while setting `valkey_status = DEGRADED_SQL_FALLBACK` in `/ops/cluster-status` and rendering a visible Astryx Console warning `Banner` (`resolving PG-007 / FND-014`).
   - Crashed DP pods whose heartbeats expire (`now_ms > updated_at_ms + 15000`) have their un-settled interactive holds audited by `OrphanReaper` (`transitioning post-dispatch unknown streams to SETTLED_UNRECONCILED per BRULE-018 rather than silently zeroing potential spend`).
3. **Sovereign Regional Cell WAN-Partition Envelopes & Explicit `CAP` Trade-Off (`FEAT-138`, `NFR-008`, `TENS-T03-01`):**
   - In `Mode E` (`Sovereign Regional Cells`), the Enterprise Control Plane allocates conserved `regional_budget_envelopes` (`e.g., EU Cell = 45%, US Cell = 45%, Central Rebalance Reserve = 10%`) embedded inside each cell's `Ed25519`-signed regional snapshot.
   - During a `>= 4h` WAN partition (`LC-21` `WAN_PARTITIONED_AUTONOMOUS`), each regional cell serves local traffic autonomously (`>= 99.99%` `[HYPOTHESIS]` availability, `0` cross-region egress) by sub-leasing its pods strictly out of its local regional envelope and reconciling settled deltas upon WAN restoration (`RECONCILING`).
   - **Documented `CAP` Trade-Off (`TENS-T03-01`):** Because global hard-cap conservation (`NFR-006`: `0 micro-USD` overrun) cannot be violated during a network partition, if an isolated regional cell exhausts `100%` of its pre-allocated regional envelope before WAN recovery, that cell **must reject further hard-capped calls fail-closed (`HTTP 429 budget_partition_lease_exhausted`)** even if another region still holds unused quota.

---

## 4. Full Incurred-Usage Settlement, Durable Escrows, Period Sealing & Invoice Reconciliation

### 4.1 Complete Financial State Machine (`LC-05`, `BRULE-017`, `BRULE-018`, `BRULE-019`)

```mermaid
stateDiagram-v2
    [*] --> RESERVATION_HELD: Phase-1 Atomic 6-Scope Hold (billing_period_ref_ms Stamped)
    [*] --> ESCROW_ACTIVE: Durable BATCH_ESCROW / SESSION_ESCROW / TREE_ESCROW
    RESERVATION_HELD --> RELEASED_ABORTED: Strictly Pre-Dispatch Reject (0 Upstream Bytes) or Provider-Verified 0-Execution
    RESERVATION_HELD --> STREAMING_ACCRUING: First Upstream Byte Dispatched (+ Optional StreamDelta Top-Up)
    STREAMING_ACCRUING --> SETTLED_ACTUAL: Upstream Usage Counters Verified (Succeeded, Failed, Cancelled, or Partial)
    STREAMING_ACCRUING --> SETTLED_ESTIMATED: Mid-Stream Drop/Cancel Without Counters (Host Byte/Frame Fallback)
    STREAMING_ACCRUING --> SETTLED_UNRECONCILED: Post-Dispatch Timeout / Crash / Indeterminate Conflict (Conservative Debit Retained)
    ESCROW_ACTIVE --> SETTLED_ACTUAL: Item/Session Incurred Usage Settled + Unexecuted Remainder Released
    ESCROW_ACTIVE --> SETTLED_UNRECONCILED: Post-Dispatch Unknown Continuation / Unconfirmed Direct Session
    SETTLED_ACTUAL --> PERIOD_SEALED_GATEWAY_METERED: FEAT-042 JCS + Ed25519 Gateway Period Seal
    SETTLED_ESTIMATED --> PERIOD_SEALED_GATEWAY_METERED: FEAT-042 Gateway Period Seal (Accuracy Separated)
    SETTLED_UNRECONCILED --> PERIOD_SEALED_GATEWAY_METERED: Resolved via Append-Only Adjustment or Explicit FinOps Annotation

    state "Separate Out-of-Band Vendor Track (FEAT-043 — Never Mutates usage_settlements)" as VendorTrack {
        VENDOR_FEED_IMPORTED --> INVOICE_RECONCILED: Variance Within Threshold
        VENDOR_FEED_IMPORTED --> INVOICE_VARIANCE_FLAGGED: Drift Exceeds Threshold (Alert + Drill-Down)
    }
```

### 4.2 Workload-Specific Escrow, Hedging, Shadow, Lineage & Failure Rules (`BRULE-015..020`)

| Execution Regime | Reservation / Escrow Mechanics | Cancellation, Failure & Indeterminate Settlement Contract (`BRULE-018`) |
|---|---|---|
| **Interactive Sync & SSE (`FEAT-001..007, 037`)** | Pre-flight worst-case `RESERVATION_HELD` across all ancestor scopes; long reasoning/tool streams issue bounded `StreamDelta` top-up holds before exceeding initial `max_output_tokens` estimate (`aborting stream cleanly if hard cap refuses top-up`). | **Never releases to zero post-dispatch:** `4xx/5xx`/timeout/cancel after `>= 1` byte reaches upstream settles authoritative upstream usage (`SETTLED_ACTUAL`), host byte/tokenizer/chunk fallback (`SETTLED_ESTIMATED` + `Trailer: X-Tanpopo-Usage-Accuracy: ESTIMATED`, `DEF-083`), or conservative `SETTLED_UNRECONCILED` (`retaining hold debit`). |
| **Durable `BATCH_ESCROW` & Async Media (`FEAT-125, 128`, `LC-06/08`)** | Persists `budget_escrows` (`BATCH_ESCROW`) isolated from short-lived interactive `OrphanReaper`. | On `FAILED`, `EXPIRED`, or `IN_PROGRESS -> CANCELLING`, Tanpopo retains escrow until upstream execution halts, settling **every** succeeded, failed-billable, and non-cancellably continued upstream item/frame (`releasing escrow strictly for verified unstarted items`). |
| **Realtime `SESSION_ESCROW` (`FEAT-127`, `LC-08`, `BRULE-008`)** | Sizes `SESSION_ESCROW` to `max_session_duration_ms` (`distinct from connect_token_expires_at_ms`). | `GOVERNED_BIDI_PROXY` meters live audio ms + tokens continuously; `DIRECT_EPHEMERAL_BROKER` (admitted only when provider capabilities satisfy `BRULE-008`) retains `SESSION_ESCROW` until authoritative session usage arrives or `connect_token_expires_at_ms` passes with provider-verified non-redemption (`otherwise SETTLED_UNRECONCILED`). |
| **Speculative Hedging (`FEAT-035`, `BRULE-015`)** | **Disabled by default.** When enabled on a route, reserves worst-case holds for **all** `K` hedged legs upfront (`K * worst_case_hold`). | Cancelling the `K - 1` loser legs upon winner first-token lock settles all incurred loser-leg prefill/decode usage (`ACTUAL` if reported, else `ESTIMATED`/`UNRECONCILED`; `100%` release only if a delayed hedge leg never dispatched). |
| **Shadow Traffic & Eval Suites (`FEAT-027, 091..094`, `BRULE-041`)** | Dedicated `max_shadow_budget_picos` / `max_suite_budget_picos` enforcing atomic `settled + active_reserved + next_hold <= cap`. | Exhaustion halts unstarted shadow/eval calls (`HALTED_BUDGET_CAP`) with **`0` impact on primary caller traffic** while settling in-flight post-dispatch shadow/eval work (`BRULE-018`). |
| **Causal Agent Trees (`LLM + MCP + A2A`, `FEAT-085, 087`, `BRULE-020`)** | Parent `A2A` task carves monotonic `TREE_ESCROW` (`rejecting 0-hold carving when positive sub-budget requested`, `DEF-085`). | Each leaf LLM, Media, OCR, or priced MCP call commits `is_leaf_execution = TRUE` (**Direct Execution Spend**); parent A2A tasks aggregate **Causal Tree Spend** over `causal_root_id` without inserting duplicate settlement rows (`0` parent+child double counting on org/project invoices). |
| **Idempotency & `INDETERMINATE_CONFLICT` (`FEAT-006`, `BRULE-011`)** | Scoped to `(org_id, project_id, virtual_key_id, endpoint, idempotency_key)` + `payload_sha256` (`409/422` on mismatched payload). | If an `IN_FLIGHT` idempotent request crashes post-dispatch (`INDETERMINATE_CONFLICT`), reservation transitions to `SETTLED_UNRECONCILED` (never double-charging on replay nor releasing potential upstream spend to zero). |

### 4.3 Half-Open `[period_start_ms, period_end_ms)` Windows, Rollover Worker & Watermarked Rollups (`FND-005`, `ARCH-003`)

To remediate all three root causes of `FND-005` (`DEF-078` `[SOURCE_VERIFIED]`):
1. **Reservation-Stamped `billing_period_ref_ms` (`Cross-Midnight Stream Fix`):** A request admitted at `23:59:58 UTC` on `2026-11-30` that finishes streaming at `00:00:12 UTC` on `2026-12-01` stamps `billing_period_ref_ms = 2026-11-01T00:00:00Z` at reservation time and settles against the **exact** November `budget_ledgers` row that held its reservation (`eliminating cross-period orphan holds and negative balance drift`).
2. **Timezone-Safe `PeriodRolloverWorker` (`FEAT-039`):** Runs under a cluster `distributed_leases` leader lock, computing half-open `[period_start_ms, period_end_ms)` boundaries in each organization's configured IANA `billing_timezone`, pre-creating upcoming `DAILY`/`MONTHLY` ledger rows (`T - 1h`), and carrying forward `negative_carryover_picos` if a streaming overrun occurred.
3. **Wired Watermarked `rollup.Aggregator` (`ARCH-003`, `FND-004`):** Wired in `cmd/tanpopo/serve.go`, advancing per-dirty-org `rollup_watermarks` (`O(k_active_orgs)`) to maintain `usage_rollups_hourly` with separate `actual_picos`, `estimated_picos`, `unreconciled_picos`, `actual_req_count`, `estimated_req_count`, and `unreconciled_req_count` columns. All Budget, Rollup, Chargeback, and Console Explorer queries enforce **unified half-open `[from_ms, to_ms)` predicates** (`replacing finops.go:853 closed <= toMs`) so `Budget Ledger == Hourly Rollups + Live Tail == Raw Settlements` holds with `0` pico-USD discrepancy.

### 4.4 Gateway Period Sealing (`FEAT-042`) vs Vendor Invoice Reconciliation (`FEAT-043`) & `FOCUS 1.1` (`FEAT-041`)

1. **Strict Non-Conflation Contract (`BRULE-017`, `LC-05`):**
   - **`FEAT-042` — Gateway Period Seal (`PERIOD_SEALED_GATEWAY_METERED`):** Seals an organization's closed billing window over **usage-derived gateway-settled spend** (`ACTUAL` + `ESTIMATED`, blocking unreviewed `SETTLED_UNRECONCILED` rows unless explicitly dispositioned via append-only compensating adjustment or FinOps sign-off) and emits an `RFC 8785 JCS` + `Ed25519`-signed receipt (`finops_period_seals`) verifiable offline via `tanpopo finops verify-receipt` (`BRULE-035`).
   - **`FEAT-043` — Out-of-Band Vendor Invoice Reconciliation (`INVOICE_RECONCILED` / `INVOICE_VARIANCE_FLAGGED`):** Imports external cloud/vendor billing files (`AWS CUR`, `GCP BigQuery`, `Azure Cost Management`, `OpenAI`/`Anthropic` usage/invoice CSV/JSON) across configurable provisional (`T + 24h`) and final (`T + 5d`) lag windows into `invoice_reconciliation_imports` and `invoice_variance_lines`. Variances (`Int128Pico` `billed_picos - gateway_settled_picos`, `variance_bps`) flag anomalies per `(connection_id, date, logical_model)` **without ever mutating `usage_settlements` or relabeling gateway-metered numbers as vendor-invoiced**.
2. **`FOCUS 1.1` Chargeback Export & Duplicate-Name VKey Disambiguation (`FEAT-041`, `DEF-077`):**
   - Exports standard FinOps Foundation **`FOCUS 1.1`** (`CSV` / `JSONL` / warehouse sink `FEAT-117`) mapping `BilledCost` / `EffectiveCost` / `ListCost` (`12`-decimal USD strings from `Uint128Pico`), `ChargeCategory = "Usage"`, `x_TanpopoCostState IN ("ACTUAL", "ESTIMATED", "UNRECONCILED")`, `x_TanpopoEnterpriseId`, `SubAccountId` (`org_id`), `x_TanpopoOrgUnitId`, `x_TanpopoProjectId`, `x_TanpopoVirtualKeyId` + `x_TanpopoVirtualKeyPrefix` (**guaranteeing unambiguous non-zero spend attribution even when two Virtual Keys share an identical display name**, targeting `DEF-077`), `x_TanpopoSubjectPseudonym` (`psu_*`), and `Tags` (`cost_center`).
