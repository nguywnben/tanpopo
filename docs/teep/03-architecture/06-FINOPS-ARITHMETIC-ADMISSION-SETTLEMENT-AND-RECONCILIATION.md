# 06 — AI FinOps Architecture: `Uint128Pico` Fixed-Point Arithmetic, Conserved Leases, Incurred-Usage Settlement & Invoice Reconciliation

- **Document ID:** `TEEP-03-DOC-06`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `develop` *(consolidated from `planning/teep-03-architecture` and reconciled at `TEEP-04` intake per `DEC-100`)*
- **Governance Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** (`QA-005` remains incomplete; `GATE-REL-07` remains **`BLOCKED`**; `0` `FND-*`, `DEF-*`, `PG-*`, or `RR-*` historical defects are claimed closed).
- **Related Architecture Documents & Accepted ADRs:** [`00-ARCHITECTURE-INDEX`](./00-ARCHITECTURE-INDEX.md), [`01-INTAKE-RECONCILIATION`](./01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md), [`02-SYSTEM-CONTEXT`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md), [`04-DATA-ARCHITECTURE`](./04-DATA-ARCHITECTURE-DUAL-ENGINE-STORAGE-AND-MIGRATIONS.md), [`07-GATEWAY-PROTOCOLS`](./07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md), [`08-AGENTIC-INFRASTRUCTURE`](./08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md), [`17-OPEN-CONFLICTS`](./17-OPEN-CONFLICTS-AND-FOUNDER-DECISION-AGENDA.md), [`00-ADR-INDEX`](./12-ADR-REGISTER/00-ADR-INDEX.md) ([`ADR-CAND-08`](./12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), [`ADR-CAND-23`](./12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md), [`ADR-CAND-25`](./12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26A`](./12-ADR-REGISTER/ADR-CAND-26A-OFFICIAL-LF-A2A-CUTOVER-AND-MIGRATION.md)), and [`SPIKE-T03-04`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md).
- **Governed Domains, Enablers, Rules & Risks:** `DOM-02`, `DOM-03`, `DOM-05`, `DOM-06`, `DOM-12`, `DOM-13`, `DOM-15`, `DOM-21` (`FEAT-125..129` Async/Batch/Realtime/Media), `DOM-22` (`FEAT-130..133` Context/Memory/RAG/Vector), `DOM-23` (`FEAT-134..138` Privacy/HPKE/GDPR/PII/WORM/Sovereign Cells), `DOM-24` (`FEAT-139..142` Resilience/Chaos/What-If) · `ARCH-002`, `ARCH-003`, `ARCH-005`, `ARCH-013` · `BRULE-006..010`, `015`, `017..020`, `023`, `035`, `040`, `041`, `060` · `LC-05`, `LC-06`, `LC-08`, `LC-15`, `LC-17` · `NFR-001`, `002`, `006`, `008`, `009` · `FND-004`, `005`, `011`, `014`, `015` (`DEF-077`, `078`), `COND-PO-03`, `CONF-T03-03`, `TENS-T03-01`.

---

## 1. Zero-Float `Uint128Pico` / `Int128Pico` (`10^-12 USD`) Fixed-Point Kernel (`DEC-CAND-08`)

### 1.1 Empirical Disproof of `int64` Nano/Pico Scales & Verification of `Uint128Pico` (`SPIKE-T03-04`)

Benchmarking and independent Python (`fractions.Fraction` + `decimal.Decimal(prec=80)`) + live `SQLite STRICT` + live `PostgreSQL 16.15` oracle verification in [`SPIKE-T03-04`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md) (`[RUNTIME_VERIFIED_DUAL_DB_ORACLE]`) proved why neither RC9's `int64` `nano-USD` (`10^-9 USD`) nor a `64`-bit `int64` `pico-USD` (`10^-12 USD`) satisfies enterprise AI FinOps (`DEC-CAND-08`, [`ADR-CAND-08`](./12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md) `ACCEPTED_AT_TEEP_03_GATE`):

| Candidate Representation | Unit Resolution | Cached-Token Fidelity (`@ \$0.0075 / 1M` Tokens = `7,500,000,000` picos / `1M`) | Maximum Cumulative Balance & Storage Bounds | `TEEP-03` Evaluation Verdict |
|---|---|---|---|---|
| **RC9 `int64` Micros + Nano Rates** (`[SOURCE_VERIFIED]`) | `10^-9 USD` (rate) / `10^-6 USD` (ledger) | **FAILS (`6.67%` error):** `1` token = `\$0.0000000075` = `7.5` nano-USD -> truncates to `7` or `8` nano-USD; `1,000` tokens (`\$0.0000075`) lose `0.5` micro-USD (`500,000` picos) remainder. | `\$9,223,372,036,854.77` (`BIGINT` micros) | **Rejected:** Sub-nano rates truncate and sub-micro remainders drift. |
| **64-Bit `int64` Pico-USD** | `10^-12 USD` | Exact (`1` token = `7,500` picos; **`1,000` tokens = `7,500,000` picos**) | **FAILS (`\$9,223,372.04` ceiling):** `math.MaxInt64 / 10^12 = 9,223,372.036854775807 USD`. | **Rejected:** Overflows on annual/lifetime holding-company ledgers and `10^9`-call rollups (`\$50M+`). |
| **`Uint128Pico` / `Int128Pico` (`ADR-CAND-08` `ACCEPTED_AT_TEEP_03_GATE`)** | **`10^-12 USD` (`1 USD = 10^12 picos`)** | **Exact:** `1` token = **`7,500` picos**; **`1,000` tokens = `7,500,000` picos (`7` floor micros + `500,000` `pico_rem`, `CeilMicros = 8`)**; `1M` tokens = **`7,500,000,000` picos** | **`MaxDecimal38Picos = 10^38 - 1` (`~\$10^26`)** on `NUMERIC(38,0)` / `SQLite STRICT TEXT(38)` rollups; **`~\$9.223T` (`MaxRowMicrosBackedPicos`)** on rows projecting `BIGINT`/`INTEGER` `*_micros` | **Accepted (`DEC-100`):** `0` heap allocs (`192`-bit `MulDiv` + two-step `DivModU64`), `0` floats, `1:1` `SQLite <-> PG16` parity (`50,059,507,463,246,879,250` picos across `500`-row oracle). |

### 1.2 Arithmetic Primitives, `SubPicoAccumulator`, `runtime.proto` Float Bridge (`CONF-T03-03`) & Dual-Engine Storage (`SPEC-RECON-01..03`)

1. **Core `internal/pkg/fixedpoint` (`Tier 0`) Types & Overflow Bounds:**
   - `Uint128Pico { Hi, Lo uint64 }`: Unsigned non-negative monetary amounts (`rates`, `holds`, `escrows`, `settlements`, `rollups`) using `192`-bit `MulDiv` (`3 x uint64` stack words) and two-step `128-by-64` `DivModU64` (`avoiding single-step bits.Div64 quotient overflow when Hi >= denominator`). Enforces **`MaxSingleCallPicos = 10^18`** (`\$1M` per-call sanity bound), **`MaxDecimal38Picos = 10^38 - 1`** (`38` decimal digits — because raw $2^{128}-1$ has `39` digits and overflows `NUMERIC(38,0)` / `SQLite STRICT TEXT(38)`), and **`MaxRowMicrosBackedPicos = 9,223,372,036,854,775,807,999,999`** on tables maintaining `BIGINT`/`INTEGER` `*_micros`.
   - `Int128Pico { Neg bool; Mag Uint128Pico }`: Signed exact amounts for `FEAT-043` vendor invoice variances (`billed - gateway_settled`) enforcing canonical `+0` (`Neg = false` whenever `Mag == 0`).
   - `SubPicoAccumulator`: Accumulates exact `(WholePicos, RemNumerator < UnitDenominator)` across streaming chunks or batch items per rate dimension before applying `HalfEven` once at settlement finalization (`preserving 1,000 x 0.5 pico = 500 picos instead of 0`).
2. **Deprecation of `runtime.proto:197-204` `double` Audio Fields & Legacy `ABI v1.0` Host-Boundary Bridge (`CONF-T03-03`, `ADR-CAND-08`, `ADR-CAND-11`):**
   - Marks `double audio_input_seconds = 3` and `double audio_output_seconds = 4` `[deprecated = true]` and standardizes integer/string `MediaUsage` tags `7..12`: **`uint64 audio_input_millis = 7; uint64 audio_output_millis = 8; uint64 video_duration_millis = 9; uint64 tts_utf8_chars = 10; uint64 search_grounding_queries = 11; string raw_cost_override_pico_str = 12;`**.
   - **Host ABI Boundary Enforcement (`SPIKE-T03-04`):** `abi_version >= "1.1"` adapters reject any non-zero or `-0.0`/`NaN`/`Inf` bits in deprecated fields `3..4` fail-closed (`ErrDeprecatedFloatMediaUsage`). Legacy `abi_version == "1.0"` third-party `.tpkg` adapters convert finite `0 <= sec <= 86,400` **once at the Wasm host boundary** to `uint64` milliseconds (`HalfEven`, e.g., `1.2355s -> 1236ms`) so **`0` floats ever enter `internal/finops`**.
3. **Dual-Engine `SQLite STRICT` <-> `PG16 NUMERIC(38,0)` Validation, Overflow-Safe Rollups & Rational Pre-Hold Ceiling (`SPEC-RECON-01..03`):**
   - **Storage Invariants:** PostgreSQL enforces `NUMERIC(38,0)` + `CHECK (cost_picos = (cost_micros::numeric * 1000000) + cost_pico_rem::numeric)` and projects floor micros via `div(picos, 1000000::numeric)::bigint` + `mod(picos, 1000000::numeric)::integer` (`guarded by <= MaxRowMicrosBackedPicos`, never `(picos / 1000000)::bigint` which rounds half-away-from-zero). SQLite uses **`STRICT` tables** (`TEXT`/`INTEGER`/`BLOB` only) enforcing `cost_picos TEXT NOT NULL CHECK (typeof(cost_picos) = 'text' AND length(cost_picos) = 38 AND cost_picos NOT GLOB '*[^0-9]*')` and `cost_pico_rem BETWEEN 0 AND 999999` (`7/7` malformed inputs rejected in `SPIKE-T03-04`), folding multi-row `cost_picos` (`38`-char `TEXT`) in Go `Uint128Pico` (`preventing 64-bit SQLite SUM(cost_micros) overflow above ~\$9.223T`, while matching PG16 `SUM(cost_picos)` `1:1`).
   - **Rational Pre-Hold Ceiling (`MulDivCeilMicros` *Before* `HalfEven`):** Computed directly from the exact rational numerator $\lceil (N \times R_{\text{pico}}) / (D \times 10^6) \rceil$ *before* sub-pico rounding, guaranteeing **`HoldMicros >= 1` whenever `N * R_pico > 0`** (even for `0.5`-pico calls where `HalfEven(0.5) == 0`!).
   - **Backward-Compatible OpenAPI DTO Evolution:** Preserves every `int64` `*_micros` field (`nullable with micros_projection_overflowed = true on multi-year aggregates > ~\$9.223T`) while adding exact canonical integer string fields suffixed **`*_pico_str`** (e.g., `"7500000"` for `1,000` cached tokens `@ \$0.0075/1M`), rendered in `Tanpopo Design System` (`TDS`) monospace `tabular-nums`.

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
| **Image Generation & Editing** (`FEAT-128`) | `image_count` (`= 1`), `image_pixels` (`= 2`, `width * height`), `quality_tier` (`standard`/`hd`) | $N_{\text{img}} \times R_{\text{img},\text{res},\text{qual}} + \text{RoundHalfEven}(\text{image\_pixels} \times R_{\text{megapixel}} / 10^6)$ |
| **Async Video Generation** (`FEAT-128`) | `video_duration_millis` (`= 9`), `resolution_tier` (`720p`/`1080p`), `fps` | $\text{RoundHalfEven}(\text{video\_duration\_millis} \times R_{\text{video\_sec},\text{res}} / 1000)$ |
| **OCR, TTS, Search Grounding, Rerank & Priced MCP** (`FEAT-082, 128, 129, 132`) | `document_pages` (`= 5`), `tts_utf8_chars` (`= 10`), `search_grounding_queries` (`= 11`), `rerank_search_units` (`= 6`), `raw_cost_override_pico_str` (`= 12`), `mcp_tool_calls` | $N_{\text{pages}} \times R_{\text{page}} + N_{\text{chars}} \times R_{\text{char}} + N_{\text{ground}} \times R_{\text{ground}} + N_{\text{rerank}} \times R_{\text{rerank}} + N_{\text{tool}} \times R_{\text{tool}}$ *(or validated exact `Uint128Pico` parse of `raw_cost_override_pico_str` when authoritative upstream per-call cost is returned)* |
| **PTU / Committed Capacity & Spillover** (`FEAT-016`) | Reserved `PTU` units (`hourly_commit_picos`) + spillover PAYG deployment | Calls routed to a `PTU` deployment settle `list_cost_picos` (shadow reference) and `0` marginal `negotiated_effective_cost_picos` within committed quota while `ptu_capacity_commitments` accrues hourly fixed amortization; excess traffic bursting to PAYG settles at PAYG rates (`FEAT-030`). |
| **Three Cost Perspectives & Display-Only FX** (`FEAT-040, 041`) | `list_cost_picos`, `negotiated_effective_cost_picos`, `internal_chargeback_cost_picos` | $\text{Chargeback}_{\text{picos}} = \text{Effective}_{\text{picos}} + \text{RoundHalfEven}(\text{Effective}_{\text{picos}} \times \text{markup\_bps} / 10{,}000) + \text{flat\_fee\_picos}$. Optional FX (`EUR`, `JPY`, `GBP`, `VND`) multiplies read-time presentation DTOs only — **never** stored or compared in budget enforcement. |

---

## 3. Distributed Hot-Path Budget Admission, `LWM` Cutover & Sovereign Cell Envelopes (`DEC-CAND-22`)

### 3.1 Hierarchical Conserved Pod-Slice Lease Architecture ([`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md) `PROPOSED`, `ARCH-002`)

To eliminate per-request SQL row locks (`56.86 req/s` RC9 PG16 bottleneck `[HISTORICAL_QA005_OBSERVED]`) while guaranteeing **`0` unauthorized pre-hold ceiling overrun across crashes, partitions, and Valkey failovers** (`NFR-006`, `COND-PO-03`), `ADR-CAND-22` enforces a global conservation identity across every budget ledger (`Enterprise -> Org -> OrgUnit -> Project -> Env -> VirtualKey`):

$$\text{Settled}_{\text{Actual+Est+Unrec}} + \text{Quarantined}_{\text{Uncertain}} + \text{Escrows}_{\text{Durable}} + \sum_{c \in \text{Cells}} \text{CellEnvelope}_c + \sum_{p \in \text{Pods}} \text{ActivePodRemaining}_p + \text{CentralUnallocated} = \text{HardLimit}_{\text{Picos}} + \text{NegativeCarryover}_{\text{Picos}}$$

where `SpendableCentralPool = max(0, HardLimit - (Settled + QuarantinedUncertain + Escrows + CellEnvelopes + ActivePodRemaining))` (`0` spendable inflation even when provider-continuing work creates `NegativeCarryover > 0`).

```mermaid
flowchart TD
    Req["Incoming Request (Rational Pre-Hold Ceiling H_picos >= 1 micro)"] --> CheckMode{"SpendableCentralPool > LWM (15%)?"}
    CheckMode -- "Regime 1: Ample Headroom (~90% Traffic)" --> LocalCAS["In-Process Epoch-Fenced Pod-Slice CAS (< 500 ns, 0 Network/SQL Lock)"]
    LocalCAS -- "Slice Sufficient & Lease Unexpired" --> Admit["ADMITTED: Stamp (lease_id, fencing_epoch, billing_period_ref_ms)"]
    LocalCAS -- "Slice Low" --> Refill["Refill Bounded Lease Slice from Valkey Lua / Cell Pool (fencing_epoch, valkey_run_id)"]
    Refill -- "Granted" --> LocalCAS
    Refill -- "Pool Crossed LWM" --> CentralLua
    CheckMode -- "Regime 2: Near Exhaustion (<= LWM 15%)" --> CentralLua["Recall Cooperative Slack -> Centralized Valkey Lua / SQL Multi-Scope Hold"]
    CentralLua -- "Headroom >= H_picos Across All 6 Scopes" --> Admit
    CentralLua -- "Insufficient Headroom (or QuarantinedUncertain Exhausted Pool)" --> Reject429["HTTP 429 project_budget_exceeded / budget_partition_lease_exhausted (0 Bytes Sent)"]
```

1. **Empirical Verification (`SPIKE-T03-04`, `[SIMULATED_IN_PROCESS_PROTOTYPE]` — multi-container Valkey/network chaos `[UNVERIFIED]` in `TEEP-03`):**
   - **Concurrent Admission (`200` goroutines, `8` simulated pods, `go test -race`):** `90%` local fast-path hits, `100` admitted / `100` rejected at `\$5.00` cap, **`0 micro-USD` overrun**.
   - **`6`-Step Multi-Fault Recovery Conservation:** Verified `0` premature reclamation on uncheckpointed pod crash (`2,800,000` micros quarantined into `EXPIRED_UNCERTAIN_QUARANTINED`), deterministic `ERR_STALE_FENCING_EPOCH` rejection of partitioned stale holders, `ERR_VALKEY_RUN_ID_CHANGED_FENCED` rejection on Valkey async failover, and `300,000` micros `NegativeCarryover` capture when cancelled upstream work continues on provider.
2. **Evidence-Gated Lease Recovery, Monotonic `fencing_epoch` & Valkey Failover (`ADR-CAND-22`, `COND-PO-03`, `FND-014`):**
   - **Never Reclaim Uncertain Exposure Without Proof:** When a DP pod crashes or misses lease renewal (`TTL = 15s` + clock-skew guard `2s`), any uncheckpointed slice remainder `granted_picos - checkpointed_settled_picos` may have already been admitted and dispatched upstream! The authority increments `fencing_epoch` (fencing late commits from the stale holder with `ERR_STALE_FENCING_EPOCH`) and moves the entire uncertain remainder into **`EXPIRED_UNCERTAIN_QUARANTINED`** (**`0` picos returned to `SpendableCentralPool`**). Exposure returns to spendable budget **only** for amounts proven un-dispatched via signed clean-drain surrender or verified `0`-upstream-egress receipts; unresolved quarantine ages into `SETTLED_UNRECONCILED_EXPOSURE`.
   - **Valkey Async Failover Fencing (`valkey_run_id`):** Every Valkey primary stamps a unique `valkey_run_id` paired with SQL `budget_lease_allocations`. If Valkey promotes an async replica (`changed valkey_run_id` or missing epoch key), Lua scripts immediately fence slice grants (`ERR_VALKEY_RUN_ID_CHANGED_FENCED`) until a `distributed_leases` leader reconstructs authoritative state from SQL `budget_ledgers + budget_escrows + budget_lease_allocations` (`quarantining any un-surrendered pre-failover slices`); if Valkey stays down, DP pods degrade cleanly to PostgreSQL transactional holds while setting `valkey_status = DEGRADED_SQL_FALLBACK` and rendering a semantic `TDS` warning `Banner` (`targeting PG-007 / FND-014`).
   - **Provider-Continuing Work & Delayed Settlement:** If an upstream batch/realtime/streaming call continues after client cancel or timeout and settles above its pre-hold (`actual_picos > held_picos`), `usage_settlements` records `100%` of incurred cost (`BRULE-018`) and adds the excess to `NegativeCarryover` (`deducted immediately from remaining period headroom and rolled into the next period if capped`).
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
