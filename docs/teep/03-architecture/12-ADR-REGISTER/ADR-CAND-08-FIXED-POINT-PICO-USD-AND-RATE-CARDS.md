# ADR-CAND-08: Zero-Float `Uint128Pico` / `Int128Pico` (`10^-12 USD`) Fixed-Point Monetary Arithmetic, Multi-Unit Rate Cards, Sub-Pico Accumulation & Dual-ABI `MediaUsage` Bridge

- **ADR ID:** `ADR-CAND-08`
- **Upstream Decision ID:** `DEC-CAND-08` (`OQ-08` — High-Precision Monetary Representation, Multi-Unit Rate Cards & Sub-Micro Rounding)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-02=SCEN-E` (`153/153` features incl. Batch, Multimodal, Realtime, FinOps), `DEC-CAND-10=A` (Budget-Capped Native Evals)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` (reconciled at `TEEP-04` intake on `develop` per `DEC-100`)
- **Impacted Features (`11` Primary + `4` Downstream Rollup/Export):** `FEAT-017`, `FEAT-018`, `FEAT-020`, `FEAT-037`, `FEAT-040`, `FEAT-125`, `FEAT-127`, `FEAT-128`, `FEAT-129`, `FEAT-132`, `FEAT-139` *(plus `FEAT-039`, `FEAT-041`, `FEAT-042`, `FEAT-043`)*
- **Architectural Enablers:** `ARCH-002` (Distributed Budget Leases), `ARCH-003` (Watermarked FinOps Rollup Pipeline), `ARCH-012` (Dual-Engine Schema Parity)
- **Non-Functional Requirements:** `NFR-001` (Cluster Overhead), `NFR-002` (SQLite Throughput), `NFR-006` (`0 micro-USD` Hard-Cap Overrun), `NFR-016` (Fuzz & Dual-DB Parity), `NFR-017` (`CGO_ENABLED=0` Cross-OS)
- **Foundational Backlog & Historical QA Debt:** `FND-005` (`DEF-078`), `FND-011` (`DEF-086`), `CONF-T03-03` (`runtime.proto` float deprecation), `COND-PO-01`, `COND-PO-03`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-006`, `BRULE-007`, `BRULE-017`, `BRULE-018`, `BRULE-019`, `BRULE-020`
- **Relationship to Historical ADRs:** Evolves [`ADR-0005`](../../../architecture/adr/0005-two-phase-budget-ledger-and-commercial-billing-separation.md) (`Two-Phase Micro-USD Budget Ledger & Commercial Billing Separation`) while preserving `DEC-004` (`0` subscription/session-cookie pooling) and additive `micro-USD` OpenAPI backwards compatibility.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Precision/Overflow Tensions

Frozen RC9 (`ac9ae87a`, `[SOURCE_VERIFIED]`) stores rate cards in integer `nano-USD per token` (`10^-9 USD`, e.g., `input_cost_nano_usd_per_token INTEGER` in `internal/finops/pricing/calculator.go`) and stores budget reservations, settlements, and rollups in signed `int64` `micro-USD` (`10^-6 USD`, `1 USD = 1,000,000 micro-USD` in `db/migrations/sqlite/0012_budget_ledger.sql`). Expanding to `SCEN-E` (`153` features) exposes five concrete arithmetic, storage, and ABI hazards:

1. **Sub-Nano Per-Token Truncation & Per-Call Ceiling Overbilling (`[SOURCE_VERIFIED]`):**
   - Current frontier cached-input and economy embedding tiers price below `\$0.01 / 1M` tokens — for example, **Gemini 2.5 Flash Lite cached input at `\$0.0075 / 1,000,000` tokens**:
     $$\frac{\$0.0075}{1{,}000{,}000\text{ tokens}} = \$7.5 \times 10^{-9}\text{ / token} = 7.5\text{ nano-USD / token} = \mathbf{7{,}500\text{ pico-USD / token}}$$
   - An integer `nano-USD/token` column cannot represent `7.5` (`truncating to 7 or rounding to 8` introduces a permanent `6.67%` rate error!). Furthermore, `1` cached token costs **`7,500` pico-USD** (`0.0075 micro-USD`), **`1,000` cached tokens cost `7,500,000` pico-USD (`7.5 micro-USD` = `7 micro-USD + 500,000 pico_rem`)**, and `1,000,000` cached tokens cost **`7,500,000,000` pico-USD (`7,500 micro-USD` = `\$0.0075`)**. Rounding every `1`-token call up to `1 micro-USD` (`1,000,000` pico-USD) at settlement overbills `1`-token micro-calls by **`133.33x`**, whereas rounding `1,000`-token calls (`7.5 micro-USD`) up to `8 micro-USD` instead of tracking exact `pico_rem` drifts `\$500` across `10^9` calls!
2. **Sub-Pico Fractional Rates Across Streaming Chunks & Batch Items:**
   - Ultra-low-cost tiers (`e.g., \$0.0005 / 1,000,000` tokens = `500,000` pico-USD per `1M` = **`0.5` pico-USD / token**) yield fractional picos on `1`-token streaming deltas or batch items. Prematurely rounding each `1`-token delta via round-half-to-even (`0.5 -> 0`) loses `100%` of spend, while computing pre-request budget holds *after* rounding `0.5 -> 0` would permit `0 micro-USD` pre-holds on non-zero billable traffic (`violating BRULE-019`)!
3. **`int64` Pico-USD Overflow (`\$9.22M`) vs `Uint128` (`2^128 - 1`) vs `NUMERIC(38,0)` (`10^38 - 1`) vs `BIGINT` (`int64`) `*_micros` (`\$9.22T`) Bounds:**
   - Signed `int64` in `pico-USD` (`10^-12 USD`) overflows at `math.MaxInt64 = 9,223,372,036,854,775,807` picos (**`\$9,223,372.04`**) — unacceptable for enterprise annual rollups.
   - Conversely, raw unsigned `Uint128` (`2^128 - 1 = 340,282,366,920,938,463,463,374,607,431,768,211,455`, **`39` decimal digits**) exceeds PostgreSQL `NUMERIC(38,0)` and `SQLite STRICT TEXT` (`38`-digit zero-padded ASCII decimal, `max = 10^38 - 1`, **`38` decimal digits**, $\approx \$10^{26}$ USD; `SPEC-RECON-01`), and projecting `floor(picos / 1_000_000)` into a signed `64`-bit `BIGINT`/`INTEGER` `*_micros` column overflows `int64` above **`9,223,372,036,854,775,807,999,999` picos (`~\$9.223 trillion`)** — or panics `bits.Div64(hi, lo, 1_000_000)` if `hi >= 1_000_000` (`~\$18.44 trillion`) unless full `128`-by-`64` division and explicit domain ceilings are enforced!
4. **Multi-Dimensional & Tiered Modality Pricing (`FEAT-017`, `127..129`, `132`):**
   - `SCEN-E` requires exact integer pricing across text/audio/video tokens, long-context prompt brackets (`<= 200k` vs `> 200k`), batch discounts, priority multipliers, image tiles/megapixels, audio/video milliseconds, TTS UTF-8 characters, OCR pages, rerank search units, and web-search grounding queries.
5. **Existing IEEE-754 `double` Audio Fields in `runtime.proto:200-201` (`CONF-T03-03`, `[SOURCE_VERIFIED]`):**
   - `MediaUsage` in [`proto/tanpopo/extension/v1/runtime.proto`](../../../../proto/tanpopo/extension/v1/runtime.proto) (`lines 200–201`) contains `double audio_input_seconds = 3` and `double audio_output_seconds = 4`, conflicting with `CONSTRAINTS.md`'s zero-float FinOps rule while requiring a clean compatibility bridge for legacy `abi_version == "1.0"` third-party `.tpkg` plugins.

---

## 2. Evaluated Alternatives

| Evaluation Dimension | Option A: Retain RC9 `int64` Nano/Micro + Per-Call `CeilMicros` | Option B: Single `int64` `pico-USD` (`10^-12 USD`) | Option C: Heap-Allocated `math/big.Int` / `big.Rat` Everywhere | **Option D (`ACCEPTED_AT_TEEP_03_GATE`): Stack-Allocated `Uint128Pico` / `Int128Pico` (`192`-Bit `MulDiv`, `MaxDecimal38Picos = 10^38 - 1`), `SubPicoAccumulator`, Rational Pre-Hold Ceiling & Dual-ABI `MediaUsage` Bridge** |
|---|---|---|---|---|
| **Precision & Overflow Safety** | Truncates `7.5` nano/tok; overbills `1`-tok calls `133x` | **Fails:** overflows `int64` at **`\$9.22M`** | Exact, unbounded | **Exact to `10^-12 USD` (+ rational sub-pico accumulation); bounded cleanly at `10^38 - 1` picos (`NUMERIC(38,0)` / `SQLite STRICT TEXT(38)`) and `~\$9.22T` per `BIGINT`/`INTEGER` `*_micros` row** |
| **Hot-Path Allocations (`NFR-001`)** | `0 B/op` | `0 B/op` | Heap allocs per op (`GC churn at 10k RPS`) | **`0 B/op`, `0 allocs/op` (`2 x uint64` stack value + `[3]uint64` stack `MulDiv`)** |
| **Dual-Engine (`PG16` + `SQLite STRICT`) Parity** | Native `BIGINT` | Native `BIGINT` (`overflows \$9.22M`) | Custom `BLOB`/`TEXT` | **PG16 `NUMERIC(38,0)` + `div/mod` `BIGINT *_micros` + `INT *_pico_rem`; SQLite `STRICT` `TEXT` (`length=38` digit `CHECK`) + Go `Uint128Pico` folding (`100%` parity verified)** |
| **OpenAPI & `runtime.proto` Compatibility** | Existing | Breaks `int64` JSON expectations | String-only | **Preserves `int64 *_micros` + adds `*_pico_str`; deprecates `runtime.proto` `3..4` for tags `7..12` with deterministic `ABI v1.0` boundary bridge** |
| **Verdict** | **Rejected** | **Rejected (`\$9.22M` overflow)** | **Rejected (GC pressure)** | **Accepted (`DEC-100`)** |

---

## 3. Empirical Spike & Independent Oracle Verification (`SPIKE-T03-04`)

In [`SPIKE-T03-04`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md) ([`artifacts/spike04_finops_int128_and_leases.json`](../13-TECHNICAL-SPIKE-EVIDENCE/artifacts/spike04_finops_int128_and_leases.json)), all pricing, rounding, sub-pico accumulation, signed arithmetic, bounds, and dual-DB SQL aggregations were executed in Go (`CGO_ENABLED=0` and `go test -race`) and **independently cross-verified `1:1` by an external Python `3.12` `fractions.Fraction` + `decimal.Decimal(prec=80)` + `sqlite3 STRICT` + live `PostgreSQL 16.15 NUMERIC(38,0)` oracle** (`[RUNTIME_VERIFIED_LINUX_EPHEMERAL]` for SQLite/PG16/Go arithmetic):

| Verified Scenario (`SPIKE-T03-04` + Independent Python/SQLite/PG16 Oracle) | Exact Mathematical Value | Go `Uint128Pico` & Dual-DB Result |
|---|---|---|
| **`1` cached token @ `\$0.0075 / 1,000,000`** (`rate_pico = 7,500,000,000`, `denom = 10^6`) | `7,500` pico-USD (`0.0075 micro-USD`) | **`7,500` picos** (`floor_micros = 0`, `pico_rem = 7,500`, rational `ceil_hold = 1` micro-USD) |
| **`1,000` cached tokens @ `\$0.0075 / 1,000,000`** | **`7,500,000` pico-USD (`7.5 micro-USD`)** | **`7,500,000` picos** (`floor_micros = 7`, `pico_rem = 500,000`, `ceil_hold = 8`, `HalfEvenMicros = 8`; vs `6,500,000` picos `HalfEvenMicros = 6`) |
| **`1,000,000` cached tokens @ `\$0.0075 / 1,000,000`** | `7,500,000,000` pico-USD (`\$0.0075`) | **`7,500,000,000` picos** (`floor_micros = 7,500`, `pico_rem = 0`, `ceil_hold = 7,500`) |
| **Sub-Pico Fractional Rate (`1` tok vs `1,000` x `1` tok @ `\$0.0005 / 1M` = `0.5` pico/tok)** | `1` tok = `0.5` pico (`hold >= 1 micro`); `1,000` x `1` tok = `500` picos | Rational pre-hold = **`1` micro-USD** (`never 0!`); `SubPicoAccumulator` across `1,000` chunks = **`500` picos** (`0` truncation loss) |
| **`10^9` calls @ `\$0.05` (`\$50,000,000.00`) & `500`-Row Dual-DB Random Sum** | `50,000,000,000,000,000,000` picos (`> 5.4x` `int64` pico limit) | `0` overflow; **`500`-row sum `50,059,507,463,246,879,250` picos matched `100%`** across Go, Python `Decimal`, SQLite carry-`SUM`, and PG16 `SUM(NUMERIC(38,0))` |
| **Upper Bounds (`10^38 - 1` vs `10^38` vs `MaxInt64` `*_micros`) & Signed `+0`** | `NUMERIC(38,0)` max = `10^38 - 1` (`< 2^128 - 1`) | PG16 & Go accept `10^38 - 1` (`38` nines) and reject `10^38` (`SQLSTATE 22003`); `SplitBigIntMicrosAndRem` guards `> \$9.223T`; `(+A)+(-A) == +0` (`Neg=false`) |
| **SQLite `STRICT` Invalid Storage Rejection (`7` adversarial inputs)** | Reject len!=38, negative, alpha/hex, raw int type, `pico_rem >= 10^6` | **`7 / 7` rejected by SQLite `CHECK` constraints** |

---

## 4. Ratified Architecture Decision & Specification (`[DESIGN_PROPOSAL]`, `SPEC-RECON-01..03`)

### 4.1 Core Monetary Primitives, Exact Ceilings & `192`-Bit `MulDiv` (`internal/pkg/fixedpoint`)

1. **`Uint128Pico` & Signed `Int128Pico` (`1 USD = 10^6 micro-USD = 10^12 pico-USD`):**
   - `type Uint128Pico struct { Hi uint64; Lo uint64 }` and `type Int128Pico struct { Neg bool; Mag Uint128Pico }` (`constructor enforces canonical +0: Mag.IsZero() => Neg = false`).
   - **Three Explicit Domain Ceilings (`SPEC-RECON-03`):**
     - `MaxSingleCallPicos = 1_000_000_000_000_000_000` (`10^18` picos = `\$1,000,000.00` per single inference/batch item sanity ceiling).
     - `MaxRowMicrosBackedPicos = math.MaxInt64 * 1_000_000 + 999_999` (`9,223,372,036,854,775,807,999,999` picos $\approx \$9.223\text{ trillion}$): enforced on per-request settlements, reservations, escrows, and budget ledgers that maintain non-null projected `BIGINT`/`INTEGER` (`int64`) `*_micros` columns.
     - `MaxDecimal38Picos = 10^38 - 1` (`99,999,999,999,999,999,999,999,999,999,999,999,999` picos $\approx \$10^{26}\text{ USD}$): enforced by `AddPersistable` and `FormatZeroPadded38` so **no value in `[10^38, 2^128 - 1]` can ever reach PostgreSQL `NUMERIC(38,0)` or `SQLite STRICT TEXT` (`length=38`)** (`preventing SQLSTATE 22003`).
     - **Two-Step `128`-by-`64` `DivModU64` & `192`-Bit `MulDiv`:** `DivModU64(d)` divides `Hi` first (`bits.Div64(0, a.Hi, d)`) then `(remHi, a.Lo)` (`never panicking when a.Hi >= 1_000_000`), and `MulDivU128ByU64HalfEven` / `MulDivCeilMicros` compute exact `192`-bit (`[3]uint64`) intermediate products before dividing by `unit_denominator`.

### 4.2 Multi-Unit Rate Card Schema `v3`, Rational Pre-Hold Ceiling & `SubPicoAccumulator` (`BRULE-006`, `007`, `019`)

1. **Rate Card `v3` (`rate_pico_usd` + `unit_denominator` $\in \{1, 1{,}000, 1{,}000{,}000\}$):**
   - Eliminates all fractional rate strings at runtime (`e.g., \$0.0075 / 1M tokens -> rate_pico_usd = 7_500_000_000, unit_denominator = 1_000_000`; `\$0.0005 / 1M tokens -> rate_pico_usd = 500_000, unit_denominator = 1_000_000`), governed by `4`-layer precedence (`Immutable Historical Pin -> Org/Project Override -> Verified Model Pack -> Bundled Baseline`, quarantining `> 25%` pack price swings per `FEAT-020`).
2. **Dual-Boundary Rounding & `SubPicoAccumulator` Contract:**
   - **Pre-Dispatch Reservation Hold (`Reserve` / `Escrow` — Rational Ceiling Before Any Rounding):**
     $$\text{HoldMicros} = \sum_{k} \left\lceil \frac{\text{EstimatedUnits}_k \times \text{RatePicoUSD}_k}{\text{UnitDenominator}_k \times 1{,}000{,}000} \right\rceil$$
     Computed directly from the exact rational numerator *before* `HalfEven`, guaranteeing **`HoldMicros >= 1` (`1,000,000` picos) whenever `EstimatedUnits * RatePicoUSD > 0`** (even for `0.5`-pico calls, preventing `0`-hold hard-cap bypass!).
   - **Intra-Stream / Intra-Batch `SubPicoAccumulator` + Settlement `HalfEven`:**
     Within a streaming session or batch job, `SubPicoAccumulator` sums exact numerators `(WholePicos, RemNumerator < UnitDenominator)` across chunks/items per rate dimension and applies deterministic **round-half-to-even (`HalfEven`)** once at settlement line finalization, decomposing the settled `Uint128Pico` into `floor_micros = picos / 1_000_000` (`BIGINT`/`INTEGER`) + `pico_rem = picos % 1_000_000` (`INT`/`INTEGER` in `[0..999,999]`), satisfying $\text{picos} \equiv \text{floor\_micros} \times 10^6 + \text{pico\_rem}$.
   - **Display & `FOCUS 1.1` / Multi-Currency Isolation (`FEAT-041`):** Authoritative accounting executes `100%` in `USD` `Uint128Pico`; customer FX conversion (`integer rate_scaled * 10^-8`) applies strictly to read-time display/CSV columns (`display_currency_estimated`).

### 4.3 Dual-Engine SQL Validation, Overflow-Safe Rollups & Dual-ABI `MediaUsage` Migration (`CONF-T03-03`, `SPEC-RECON-01..03`)

1. **SQLite `STRICT` Storage Validation vs PostgreSQL `16` `NUMERIC(38,0)` (`SPEC-RECON-01`):**
   - **PostgreSQL `16`:** `cost_picos NUMERIC(38,0) NOT NULL CHECK (cost_picos >= 0)`, `cost_micros BIGINT NOT NULL CHECK (cost_micros >= 0)`, `cost_pico_rem INT NOT NULL CHECK (cost_pico_rem >= 0 AND cost_pico_rem <= 999999)`, plus cross-column invariant `CHECK (cost_picos = (cost_micros::numeric * 1000000) + cost_pico_rem::numeric)`.
   - **SQLite (`STRICT` Tables — `TEXT`/`INTEGER`/`BLOB` Only):** Because `SQLite STRICT` rejects `CHAR(38)`, `VARCHAR`, `BIGINT`, and `BOOLEAN` (`Parse error: unknown datatype`), `SQLite STRICT` DDL declares `cost_picos TEXT NOT NULL CHECK (typeof(cost_picos) = 'text' AND length(cost_picos) = 38 AND cost_picos NOT GLOB '*[^0-9]*')`, `cost_micros INTEGER NOT NULL CHECK (typeof(cost_micros) = 'integer' AND cost_micros >= 0)`, and `cost_pico_rem INTEGER NOT NULL CHECK (typeof(cost_pico_rem) = 'integer' AND cost_pico_rem >= 0 AND cost_pico_rem <= 999999)`.
   - **Exact Overflow-Safe Dual-Engine Rollup Aggregation (`SPEC-RECON-02`, `SPEC-RECON-03`):**
     - **PostgreSQL `16` (`div`/`mod` Floor Truncation — Never `(numeric / 1000000)::bigint`):** Because PostgreSQL `(picos / 1000000)::bigint` performs fractional `NUMERIC` division and rounds half-away-from-zero on `::bigint` cast (`turning 7,500,000 into 8 instead of 7!`) and PG `ROUND(numeric)` is half-away-from-zero rather than `HalfEven`, all `HalfEven`/`CeilMicros` arithmetic executes strictly in Go `internal/pkg/fixedpoint`, and PostgreSQL projections use **`CASE WHEN SUM(cost_picos) <= 9223372036854775807999999::numeric THEN div(SUM(cost_picos), 1000000::numeric)::bigint ELSE NULL END`** alongside `mod(SUM(cost_picos), 1000000::numeric)::integer` and `total_cost_picos NUMERIC(38,0)` (`surfacing micros_projection_overflowed = true above ~\$9.223T`).
     - **SQLite (`Go Uint128Pico` Folding Over `38`-Char `TEXT`):** While SQLite carry-propagating `(SUM(cost_micros) + (SUM(cost_pico_rem) / 1000000), SUM(cost_pico_rem) % 1000000)` matches PG16 `1:1` below `MaxRowMicrosBackedPicos` (`verified in SPIKE-T03-04`), multi-row `SUM(cost_micros)` overflows SQLite's `64`-bit signed `INTEGER` (`SQLITE_ERROR: integer overflow`) above `~\$9.223T`. Therefore, authoritative multi-row SQLite `rollup.Aggregator`, period-seal, and multi-year queries stream `cost_picos` (`38`-char `TEXT`) in keyset chunks and fold via `fixedpoint.Uint128Pico.AddPersistable` in Go before persisting `total_cost_picos TEXT` (`with nullable floor_micros when total > MaxRowMicrosBackedPicos`).
2. **Additive `runtime.proto` `v1.1` Integer `MediaUsage` & Legacy `ABI v1.0` Compatibility Bridge:**
   - `TEEP-04` contract specification marks `double audio_input_seconds = 3` and `double audio_output_seconds = 4` `[deprecated = true]` and appends contiguous integer/string tags `7..12`:
     ```protobuf
     uint64 audio_input_millis = 7;
     uint64 audio_output_millis = 8;
     uint64 video_duration_millis = 9;
     uint64 tts_utf8_chars = 10;
     uint64 search_grounding_queries = 11;
     string raw_cost_override_pico_str = 12;
     ```
   - **Host ABI Boundary Compatibility Rules (`verified in SPIKE-T03-04`):**
     - **`abi_version >= "1.1"` (all bundled `v1.0.0` adapters & new SDKs):** Must use integer fields `7..12` only; any non-zero or `-0.0`/`NaN`/`Inf` bits in deprecated fields `3..4` fail closed at the Host ABI boundary (`ErrDeprecatedFloatMediaUsage`).
     - **Legacy `abi_version == "1.0"` third-party `.tpkg` plugins:** Reject `NaN`, `±Inf`, `< 0.0`, `> 86,400s` (`24h`), or ambiguous simultaneous `audio_*_seconds > 0` + `audio_*_millis > 0`; otherwise convert finite `audio_*_seconds` **once** at the Host ABI boundary via fixed-precision decimal formatting (`strconv.FormatFloat(sec, 'f', 6, 64)` -> integer microseconds -> half-even `uint64` milliseconds), emit `DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE` telemetry + `Doctor` warning, and pass **exclusively integer `uint64` milliseconds** into `internal/finops/pricing` (`0` floating-point types in FinOps!).

---

## 5. Consequences, Residual Risks & Phase Boundaries

- **Positive Consequences:** Eliminates sub-micro truncation and `\$9.22M` `int64` pico overflow, closes the `0.5`-pico `0`-hold edge case, enforces strict `NUMERIC(38,0)` + `div/mod` / `SQLite STRICT TEXT(38)` + Go `Uint128Pico` folding bounds (`SPEC-RECON-01..03`), and preserves backward `ABI v1.0` `.tpkg` compatibility without allowing floats into FinOps.
- **Phase Boundaries:** `TEEP-04` (`docs/teep/04-specifications/`) locks the normative `fixedpoint` math specification, `admin-v1-target.yaml` `*_pico_str` schemas, `runtime_v1_1_target.proto`, and dual-DB DDL; `TEEP-05` decomposes implementation units (`TP-IMP-*`) and property-fuzz suites.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if during `TEEP-04` specification or post-`TEEP-05` verification:
1. Differential fuzzing (`>= 4h`, `NFR-016`) against an independent rational/decimal oracle detects `>= 1 pico-USD` divergence or unguarded `NUMERIC(38,0)` / `BIGINT` overflow across `SQLite` and `PostgreSQL 16`.
2. Any non-zero billable rate x non-zero estimated usage produces `HoldMicros == 0` (`violating BRULE-019`).
3. `scripts/ci/check.go --finops-no-float` detects any floating-point arithmetic inside `internal/finops/...`.
