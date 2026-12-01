# ADR-CAND-08: Zero-Float `Uint128Pico` / `Int128Pico` (`10^-12 USD`) Fixed-Point Monetary Arithmetic, Multi-Unit Rate Cards & Dual-Boundary Rounding

- **ADR ID:** `ADR-CAND-08`
- **Upstream Decision ID:** `DEC-CAND-08` (`OQ-08` — High-Precision Monetary Representation, Multi-Unit Rate Cards & Sub-Micro Rounding)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-02=SCEN-E` (`153/153` features incl. Batch, Multimodal, Realtime, FinOps), `DEC-CAND-10=A` (Budget-Capped Native Evals)
- **Status:** **`PROPOSED — Awaiting Founder & Coordinator Approval at TEEP-03 Architecture Review Gate`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`11` Primary + `4` Downstream Rollup/Export):** `FEAT-017`, `FEAT-018`, `FEAT-020`, `FEAT-037`, `FEAT-040`, `FEAT-125`, `FEAT-127`, `FEAT-128`, `FEAT-129`, `FEAT-132`, `FEAT-139` *(plus `FEAT-039`, `FEAT-041`, `FEAT-042`, `FEAT-043`)*
- **Architectural Enablers:** `ARCH-002` (Distributed Budget Leases), `ARCH-003` (Watermarked FinOps Rollup Pipeline), `ARCH-012` (Dual-Engine Schema Parity)
- **Non-Functional Requirements:** `NFR-001` (Cluster Overhead), `NFR-002` (SQLite Throughput), `NFR-006` (`0 micro-USD` Hard-Cap Overrun), `NFR-016` (Fuzz & Dual-DB Parity), `NFR-017` (`CGO_ENABLED=0` Cross-OS)
- **Foundational Backlog & Historical QA Debt:** `FND-005`, `FND-011`, `DEF-078`, `DEF-083`, `DEF-086`, `CONF-T03-03`, `COND-PO-01`, `COND-PO-03`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-006`, `BRULE-007`, `BRULE-009`, `BRULE-010`, `BRULE-015`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`, `BRULE-035`, `BRULE-052`
- **Relationship to Historical ADRs:** Evolves and extends [`ADR-0005`](../../../architecture/adr/0005-two-phase-budget-ledger-and-commercial-billing-separation.md) (`Micro-USD` Two-Phase Ledger & `DEC-004` Commercial-Only Separation) without deleting or weakening `ADR-0005`.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Precision/Overflow Tensions

Frozen RC9 (`ac9ae87a`) implements strict zero-float `int64` arithmetic in [`internal/finops/pricing/calculator.go`](../../../../internal/finops/pricing/calculator.go) (lines `23–89`, enforced by `TestNoFloatingPointInFinops` AST lint), storing `int64` `nano-USD` (`10^-9 USD`) rates and settling `int64` `micro-USD` (`10^-6 USD`) ledger entries via `CeilDiv`. Three concrete limitations require architectural resolution for `SCEN-E`:

1. **Sub-Nano Per-Unit Rates & Per-Call `CeilMicros` Overbilling (`[SOURCE_VERIFIED]`):**
   - Commercial economy, embedding, and prompt-cache read tiers routinely price tokens below `\$0.10 / 1M` tokens — e.g., `\$0.0075 / 1M` cached input tokens (`= 0.0075 nano-USD/token = 7.5 pico-USD/token`, or `7,500 pico-USD` for `1,000` tokens; `7.5` pico-USD for `1` token, and `\$0.015 / 1M = 15 pico-USD/token`). In RC9's `PricingSchemaVersion: 2` (`nano_usd_per_token`), rates `< 1 nano-USD/token` (`< \$1.00 / 1M`) cannot be expressed as integers per token, forcing fallback to `Per1MNanoUSD` (`10^-15 USD` implied scale) followed by per-call `CeilMicros` (`>= 1 micro-USD` minimum charge per call). On `1,000,000,000` (`10^9`) short embedding or cached-prefix calls costing `7,500 pico-USD` (`\$0.0000075`) or `7.5 pico-USD` each, rounding every call up to `1 micro-USD` (`\$0.000001`) distorts settled FinOps cost attribution (`FEAT-040`), chargeback invoices (`FEAT-042`), and vendor bill reconciliation (`FEAT-043`, `BRULE-017`) by orders of magnitude.
2. **Signed `64`-Bit Integer Overflow on `pico-USD` Rollups (`[RUNTIME_VERIFIED_SCOPED]`):**
   - Naively widening `int64` from `micro-USD` (`10^-6`) to `pico-USD` (`10^-12`) lowers the `math.MaxInt64` (`9,223,372,036,854,775,807`) ceiling to **`\$9,223,372.036854775807` (`~\$9.22M`)** — a fatal overflow hazard for enterprise multi-year organization ledgers, `10^9`-call analytical rollups, or large `BATCH_ESCROW` envelopes.
3. **Residual IEEE-754 `double` Audio Fields in Extension Protobuf (`CONF-T03-03`, `[SOURCE_VERIFIED]`):**
   - [`proto/tanpopo/extension/v1/runtime.proto`](../../../../proto/tanpopo/extension/v1/runtime.proto) (`MediaUsage`, lines `200–201`) declares `double audio_input_seconds = 3;` and `double audio_output_seconds = 4;`, violating the zero-IEEE-754-float invariant across Host↔Guest metering boundaries (`FEAT-127`, `FEAT-128`).
4. **Expanded Multimodal Unit Dimensions (`BRULE-009`):**
   - `SCEN-E` requires deterministic rate cards across `5` token dimensions (input, output, cache read, cache write, reasoning), plus images (count, megapixels, resolution/quality tiers), audio/realtime (`milliseconds`), video (`milliseconds` at resolution tier), TTS (`UTF-8 characters` / `codepoints`), document OCR (`pages`), rerank (`search units`), web-search/tool calls (`invocations`), and negotiated enterprise discounts/committed-use overrides (`FEAT-020`, `BRULE-006`).

### 1.2 Locked Business & Financial Invariants

- **Zero IEEE-754 Floating-Point Types (`ADR-0005`, `DEC-CAND-08`):** `0` `float32`/`float64` in Go pricing/ledger/rollup packages, SQL columns, or authoritative wire metering fields.
- **Zero Budget Bypass on Sub-Micro Calls (`BRULE-019`, `NFR-006`):** Pre-request hard-cap admission MUST never allow an attacker to send millions of sub-micro calls against `0 micro-USD` reservations.
- **Full Incurred-Usage Settlement & 4-State Cost Taxonomy (`BRULE-017`, `BRULE-018`):** Separate `ACTUAL`, `ESTIMATED`, `PROJECTED`, and `UNRECONCILED / UNMETERED_FLAGGED` usage-derived costs from external `INVOICE_RECONCILED` vendor costs (`FEAT-043`), and never release reservations/escrows solely due to failure.
- **Historical Settlement Immutability (`BRULE-006`):** Every reservation and settlement freezes an immutable canonical snapshot of the applied rate card (`applied_rate_snapshot_jcs`); future catalog refreshes never rewrite past ledger rows.

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Retain RC9 `int64` Nano/Micro + Per-Call `CeilMicros` | Option B: Single `int64` `pico-USD` (`10^-12 USD`) Everywhere | Option C: Heap-Allocated `math/big.Int` / `decimal.Decimal` Strings | Option D (`PROPOSED`): Zero-Alloc `Int128Pico` (`math/bits`) + `(micros, pico_rem)` / `NUMERIC(38,0)` Dual-Boundary Model |
|---|---|---|---|---|
| **Financial Precision & Overflow Ceiling** | Overbills sub-micro calls up to `133x`; max `\$9.22T` in micros | **Fails:** overflows `int64` at **`\$9,223,372.04`** | Unbounded precision, zero overflow | **Exact `10^-12 USD` (`pico-USD`)**; max `~1.70 × 10^26 USD` (`Int128Pico`); `0` sub-micro drift |
| **Hot-Path CPU & Heap Allocations (`NFR-001`)** | `0` allocs, `< 30 ns` | `0` allocs, `< 30 ns` (until overflow) | `4–12` heap allocs/op, GC pressure at `10k RPS` | **`0` heap allocs/op** (`2 × uint64` stack value via stdlib `math/bits`), `< 45 ns` |
| **Dual-DB (`SQLite` + `PG16`) Portability** | Native `BIGINT` / `INTEGER` | Native `BIGINT` (overflows!) | `NUMERIC` in PG; slow string parsing in SQLite | **PG16 `NUMERIC(38,0)` + SQLite `CHAR(38)` zero-padded `*_picos` + projected `INTEGER *_micros` (`floor`) + `INTEGER *_pico_rem`** |
| **RC9 OpenAPI / Ledger Migration Compatibility** | Zero change | Breaking scale change if reusing `*_micros` | Breaking string-only replacement | **`100%` backward-compatible:** preserves `int64 *_micros` + adds exact `*_pico_str` & `*_pico_rem` |
| **`Apache-2.0` & `CGO_ENABLED=0` Hygiene** | Stdlib only | Stdlib only | Adds `shopspring/decimal` or `cockroachdb/apd` | **100% Go stdlib `math/bits` (`0` external deps)** |
| **Pre-Hold Safety vs Settlement Honesty** | Safe holds, inaccurate settlement | Unsafe above `\$9.22M` | Requires explicit rounding policy | **Conservative `CeilMicros >= 1` pre-hold + exact `*_picos` (`floor *_micros + *_pico_rem`) settlement (`HalfEvenMicros` for rounded display/summary)** |
| **Verdict** | **Rejected** | **Rejected (Overflow)** | **Rejected (GC / SQLite indexing)** | **Recommended (`PROPOSED`)** |

### 2.2 Detailed Evaluation of Options

1. **Option A — Retain RC9 `int64` `nano-USD` Rates & Per-Call `CeilMicros` Settlement:**
   - *Analysis:* Preserves `budget_ledgers` simplicity, but violates `DEC-CAND-08` and `BRULE-017` whenever high-volume embeddings (`\$0.02/1M`), cached tokens (`\$0.0075–\$0.03/1M`), or per-character TTS calls execute individually — systematically inflating `ACTUAL` settled spend relative to provider invoices (`FEAT-043`).
2. **Option B — Uniform `int64` `pico-USD` (`10^-12 USD`):**
   - *Analysis:* `1 pico-USD = 10^-12 USD` cleanly represents `\$0.000001 / 1M` units (`1 pico-USD` per `1M` tokens = `10^-18 USD/token` when scaled per `1M`, or `1 pico-USD/unit` directly). However, `math.MaxInt64` (`9.22 × 10^18` pico-USD) equals **`\$9,223,372.04`**, which overflows on enterprise org/annual rollups, multi-year `usage_rollups_daily`, or `10^9`-request What-If simulations (`SPIKE-T03-04`).
3. **Option C — Arbitrary-Precision `big.Int` / `apd.Decimal` Across Hot Path & String Columns:**
   - *Analysis:* Eliminates overflow, but pointer-chasing `big.Int` limbs allocate on every token-component multiply/add in Data-Plane admission and `INN-01` What-If replay (`50,000+ traces/s`), and SQLite lacks a native fixed-point `DECIMAL` engine (storing unpadded `TEXT` breaks native lexicographic range comparisons, while custom C extensions are forbidden under `CGO_ENABLED=0`).
4. **Option D (`PROPOSED`) — Stack-Allocated `Int128Pico` / `Uint128Pico` (`10^-12 USD`) + Dual-Boundary Rounding + Additive Wire/SQL Contracts:**
   - *Analysis:* Uses a fixed-size `16`-byte stack value struct (`struct { hi int64; lo uint64 }` / `struct { hi, lo uint64 }`) implemented purely with Go stdlib `math/bits.Mul64`, `bits.Add64`, `bits.Sub64`, and `bits.Div64` (`0` heap allocations, `0` floats). Separates **budget reservation rounding** (strictly conservative `CeilMicros`, enforcing `>= 1 micro-USD` hold floor whenever any unit rate `> 0`) from **settlement accounting** (authoritative `*_picos` decomposed losslessly into projected `INTEGER *_micros = floor(picos / 1,000,000)` + unsigned `INTEGER *_pico_rem` `[0..999,999]`, reserving `HalfEvenMicros` strictly for rounded summary/display projections).

---

## 3. Empirical Spike & Primary-Source Evidence (`SPIKE-T03-04`)

[`SPIKE-T03-04`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md) (`[RUNTIME_VERIFIED_SCOPED]`) benchmarked and property-tested `Int128Pico` / `Uint128Pico` against `int64` pico-USD across boundary, micro-token, and enterprise-scale rollup workloads:

| Test Scenario (`SPIKE-T03-04`) | `int64` `pico-USD` Result | `PROPOSED` `Int128Pico` (`math/bits`) Result |
|---|---|---|
| **Overflow Threshold** | **Overflows `math.MaxInt64` at `\$9,223,372.04`** (`9,223,372,036,854,775,808` pico-USD) | Exact up to **`\$170,141,183,460,469,231,731,687,303.71`** (`~1.70 × 10^26 USD`), **`0` overflow** |
| **Sub-Micro Fixture (`1,000` Cached Tokens @ `\$0.0075 / 1M` = `7,500` pico-USD, or `1` Token @ `\$7.50 / 1M` = `7,500` pico-USD)** | Exact at small count (`7,500` pico-USD), overbills `133x` if rounded to `1 micro-USD` | **Exact `7,500` pico-USD (`settled_cost_micros = 0`, `settled_cost_pico_rem = 7500`), `0` underbilling, `>= 1 micro-USD` pre-hold enforced** |
| **Enterprise Rollup: `10^9` (`1` Billion) Calls Settling `\$50,000,000.00` (`5 × 10^19` pico-USD)** | **OVERFLOW (`ErrArithmeticOverflow` at `18.4%` of run)** | **`\$50,000,000.000000000000` settled (`50,000,000,000,000` micro-USD, `0` `pico_rem`), `0` overflow, `0` drift** |
| **Hot-Path Allocation & Latency** | `0 allocs/op` | **`0 B/op`, `0 allocs/op`** |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Core Monetary Primitives (`internal/pkg/fixedpoint`)

1. **`Uint128Pico` & `Int128Pico` (`1 USD = 1,000,000 micro-USD = 1,000,000,000,000 pico-USD`):**
   - Implemented in canonical package **`internal/pkg/fixedpoint`**: `type Uint128Pico struct { Hi uint64; Lo uint64 }` and signed `type Int128Pico struct { Neg bool; Mag Uint128Pico }` (for signed variance deltas in `INN-01` What-If and `FEAT-043` invoice reconciliation).
   - Arithmetic operations (`AddChecked`, `SubChecked`, `Mul64Checked`, `MulDivU64HalfEven`, `MulDivU64Ceil`, `SplitMicrosAndPicoRem`, `FormatZeroPadded38`) use `math/bits` exclusively (`0` `float32`/`float64`, `0` `math/big` heap allocs) and return `ErrMonetaryOverflow` on `> 128`-bit (`> 38` decimal digits) overflow.
   - CI AST gate (`scripts/ci/check.go --finops-no-float`) expands `TestNoFloatingPointInFinops` across `internal/finops/...`, `internal/admin/...`, `internal/ingress/...`, and `proto/...`.

### 4.2 Multi-Unit Rate Card Schema `v3` & `4`-Layer Precedence (`BRULE-006`)

Rate Card `v3` (`pricing_schema_version: 3`) represents every commercial unit rate as an unsigned integer `rate_pico_usd` paired with an explicit exact integer `unit_denominator` (`1`, `1_000`, or `1_000_000`):

$$\text{ComponentPico} = \operatorname{RoundMode}\!\left(\frac{\text{UsageUnits} \times \text{RatePicoUSD}}{\text{UnitDenominator}}\right)$$

computed via exact `192`-bit (`uint64 × uint128 / uint64`) intermediate division (`0` intermediate overflow):
- **Token Dimensions (`unit_denominator = 1_000_000`):** `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens` (with TTL tier `5m` vs `1h`), `reasoning_tokens`, plus optional context-length tier brackets (`<= 128k` vs `> 128k` tokens) and batch discount multiplier (`basis_points`, `10_000 = 100.00%`). For example, `1,000` cached tokens @ `\$0.0075 / 1M` (or `1` token @ `\$7.50 / 1M`) = exact `7,500` pico-USD.
- **Multimodal & Pass-Through Dimensions (`BRULE-009`):**
  - `audio_input_millis`, `audio_output_millis` (`unit_denominator = 1_000` ms/sec);
  - `video_duration_millis` by `(resolution_tier, fps_tier)` (`unit_denominator = 1_000` ms/sec);
  - `image_count` by `(quality_tier, size_bracket)` (`unit_denominator = 1`) and `image_pixels` (`unit_denominator = 1_000_000`);
  - `tts_utf8_chars` (`unit_denominator = 1_000_000` chars);
  - `document_pages` (`unit_denominator = 1` or `1_000`);
  - `rerank_search_units`, `search_grounding_queries`, `code_interpreter_sessions` (`unit_denominator = 1`), plus verified upstream pass-through cost override (`raw_cost_override_pico_str` when `BillingMode` authorizes upstream-reported exact cost).
- **Negotiated Overrides (`FEAT-020`, `BRULE-006`):** Sticky Layer-1 enterprise overrides support either explicit `RateCard v3` field overrides or integer basis-point discount (`0..10_000`, e.g., `8_850 = 11.50%` PPA discount) applied before settlement rounding, stamping `applied_rate_snapshot_jcs` onto the ledger record.
- **Display-Only Multi-Currency Isolation (`FEAT-041`):** Authoritative accounting, budgets, and settlements execute **`100%` in `USD` (`Int128Pico`)**. Optional Console/CSV local-currency rendering (`EUR`, `GBP`, `JPY`, `VND`, etc.) applies an operator-pinned static FX reference table strictly at the presentation/export edge, clearly labeled `DISPLAY_FX_ESTIMATE`.

### 4.3 Dual-Boundary Rounding Contract (Pre-Hold vs Settlement vs Rollup)

| Lifecycle Stage | Authoritative Representation | Rounding / Projection Rule | Rationale & Invariant |
|---|---|---|---|
| **1. Pre-Request Hold / `BATCH_ESCROW` (`FEAT-037`, `125`, `127`)** | `reserved_micros` (`int64 >= 0`) | **`CeilMicros(EstPico)` with `min 1 micro-USD` floor whenever `EstPico > 0` (or any target rate `> 0`)** | Prevents `0 micro-USD` reservation floods from bypassing hard budget caps (`BRULE-019`, `NFR-006`). |
| **2. Per-Request / Per-Job Settlement (`usage_settlements`)** | Authoritative `settled_cost_picos` (`NUMERIC(38,0)` / `CHAR(38)`) + projected `settled_cost_micros = floor(picos / 1,000,000)` + `settled_cost_pico_rem` (`[0..999,999]`) | **Exact `pico-USD` preserved** (`settled_cost_picos == settled_cost_micros * 1_000_000 + settled_cost_pico_rem`); component sub-pico divisions use deterministic **`HalfEven`** | Zero cumulative sub-micro drift across `10^9` calls; `*_micros + *_pico_rem` decomposes `*_picos` losslessly (`floor` quotient + unsigned remainder). |
| **3. Budget Spent Counter (`budget_ledgers`)** | `spent_picos` + `spent_micros` (`floor`) + `spent_pico_rem` (`[0..999,999]`) | Exact carry accumulation: whenever `spent_pico_rem >= 1_000_000`, `spent_micros += spent_pico_rem / 1_000_000` and `spent_pico_rem %= 1_000_000`; hard cap compares `(spent_picos + hold_micros * 10^6) <= limit_picos` | Eliminates both `133x` `CeilMicros` overcharge and `\$0` `FloorMicros` undercharge on real budgets! |
| **4. Rollups, `FOCUS 1.1` & OpenAPI DTOs** | Authoritative `*_picos` (`NUMERIC(38,0)` / `CHAR(38)`) + OpenAPI additive `*_pico_str` | OpenAPI preserves integer `*_micros` (`floor` on decomposed ledger rows; **`HalfEvenMicros` used strictly for rounded single-integer summary/display projections**) alongside additive exact decimal string **`*_pico_str`** (e.g., `"7500"`) and `12`-decimal `FOCUS 1.1` `BilledCost` / `EffectiveCost` | `100%` backward compatibility for RC9 API consumers + exact FinOps auditability (`FEAT-042`, `043`). |

### 4.4 Dual-Engine SQL Storage & Protobuf `runtime.proto` Remediation

1. **PostgreSQL `16` Storage:**
   - Authoritative `128`-bit columns use `NUMERIC(38, 0) NOT NULL DEFAULT 0` (`*_picos`, native base-`10000` fixed-point arithmetic supporting exact `SUM()`, `<`, `<=`, and B-tree indexing up to `10^38 - 1` pico-USD), paired with projected `*_micros BIGINT` (`floor(picos / 1,000,000)`) and unsigned `*_pico_rem INTEGER CHECK (*_pico_rem BETWEEN 0 AND 999999)` columns.
2. **SQLite `WAL` Storage (`CGO_ENABLED=0`):**
   - Stores **`CHAR(38)` zero-padded ASCII decimal `*_picos`** (e.g., `'00000000000000000000000000000000007500'`, matching PostgreSQL `NUMERIC(38,0)` B-tree sort and range-comparison order `1:1`!), paired with projected `INTEGER *_micros` (`floor(picos / 1,000,000)`, safe up to `\$9.22 trillion` in native `int64` `SUM()`) + unsigned `INTEGER *_pico_rem CHECK (*_pico_rem >= 0 AND *_pico_rem < 1000000)`.
3. **Protobuf `runtime.proto` `v1.1` Float Deprecation (`CONF-T03-03`):**
   - In `tanpopo.extension.v1.MediaUsage` (`runtime.proto:200-201`), mark `double audio_input_seconds = 3 [deprecated = true];` and `double audio_output_seconds = 4 [deprecated = true];`, and standardize tags `7..12`:
     ```protobuf
     uint64 audio_input_millis = 7;
     uint64 audio_output_millis = 8;
     uint64 video_duration_millis = 9;
     uint64 tts_utf8_chars = 10;
     uint64 search_grounding_queries = 11;
     string raw_cost_override_pico_str = 12;
     ```
     Host runtime rejects non-zero deprecated `double` fields from `abi_version >= "1.1"` guests with `ErrABIFloatForbidden`.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Achieves exact zero-float `10^-12 USD` (`pico-USD`) accounting across sub-micro cached tokens, embeddings, multimodal meters, negotiated basis-point overrides, and `\$50M+` / `10^9`-call enterprise rollups (`0` heap allocations on hot path).
- Preserves `100%` backward compatibility for RC9 `/admin/v1/*` `*_micros` fields via additive `*_pico_str` and `*_pico_rem` fields.
- Closes `CONF-T03-03` by eradicating the last IEEE-754 `double` fields from `runtime.proto`.

### 5.2 Trade-Offs & Residual Risks
- **Carry-Remainder Reconciliation Complexity:** Splitting `(spent_micros, spent_pico_rem)` across distributed pod leases (`ADR-CAND-22`) requires pods to lease budget slices in whole `micro-USD` (`CeilMicros`) and reconcile exact `pico_rem` deltas asynchronously upon lease flush/settlement; transient in-flight holds therefore remain rounded up to the next `1 micro-USD` (`\$0.000001`) until settlement completes (`documented transparently as PROJECTED hold headroom`).
- **SQLite `CHAR(38)` Multi-Year Rollup Aggregation:** On SQLite, exact range filters (`WHERE total_cost_picos >= '0000...'`) use native B-tree indexes directly via `CHAR(38)` zero-padding, while rollups exceeding `\$9.22 trillion` (`math.MaxInt64` micro-USD) combine `SUM(*_micros)` + `SUM(*_pico_rem)` or `fixedpoint.Uint128Pico` scan accumulators cleanly in `< 1 ms`.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur in `TEEP-04+`:

1. **Conservation or Overflow Violation:** Differential property/fuzz testing (`>= 4h` soak, `NFR-016`) between `Int128Pico` and arbitrary-precision `math/big.Rat` reference math shows `> 0 pico-USD` discrepancy on exact rate-card inputs or `> 1 pico-USD` rounding error on `HalfEven` basis-point divisions across `[0, 10^15]` units.
2. **Dual-Engine Rollup Drift:** Replaying `1,000,000` mixed-modality settlements (including cross-midnight streams and sub-micro cached calls) produces any mismatch (`!= 0 pico-USD`) between SQLite and PostgreSQL `16` `budget_ledgers`, `usage_rollups_hourly`, and `FOCUS 1.1` exports (`FND-005`, `FND-011`).
3. **Sub-Micro Budget Bypass:** Any concurrent multi-pod test (`NFR-006`) succeeds in dispatching billable upstream requests against an exhausted hard budget by exploiting sub-micro unit rates.
