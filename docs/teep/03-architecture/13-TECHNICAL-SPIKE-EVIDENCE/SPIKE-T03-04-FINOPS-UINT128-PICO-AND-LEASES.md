# `SPIKE-T03-04` — `Uint128Pico` / `Int128Pico` Independent Arithmetic Oracle, Dual-Engine Storage Parity & Multi-Fault Budget Lease Recovery (`ADR-CAND-08`, `ADR-CAND-22`, `ADR-CAND-11`)

- **Spike ID:** `SPIKE-T03-04`
- **Evaluated Decisions & Rules:** [`ADR-CAND-08`](../12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-22`](../12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), [`ADR-CAND-11`](../12-ADR-REGISTER/ADR-CAND-11-POLYGLOT-WASM-GUEST-SDK-AND-ABI.md), `ARCH-002`, `NFR-006`, `NFR-008`, `BRULE-006, 007, 015, 017..020`
- **Raw Measured Output:** [`artifacts/spike04_finops_int128_and_leases.json`](./artifacts/spike04_finops_int128_and_leases.json) *(verified under `CGO_ENABLED=0`, `go test -race`, and independent Python `3.12` `fractions.Fraction` + `decimal.Decimal(prec=80)` + live `SQLite 3 STRICT` + live `PostgreSQL 16.15` oracle)*
- **Epistemic Classification:**
  - **`[RUNTIME_VERIFIED_DUAL_DB_ORACLE]`:** `128`-bit fixed-point arithmetic, `SubPicoAccumulator`, `SQLite STRICT TEXT` (`length=38` zero-padded digit `CHECK`) validation & carry-propagating `SUM`, and `PostgreSQL 16.15 NUMERIC(38,0)` `500`-row aggregation parity.
  - **`[SIMULATED_IN_PROCESS_PROTOTYPE]`:** `8`-pod `200`-goroutine concurrent lease admission and `6`-step crash/stale-holder/Valkey-failover/delayed-settlement lease conservation state machine (`in-process Go goroutines + mutexes`).
  - **`[UNVERIFIED]` in `TEEP-03`:** Multi-container network partitions (`Toxiproxy`/`iptables`) and live `valkey-server` process `DEBUG SEGFAULT` / Sentinel failover (`scheduled post-TEEP-05 per COND-PO-03`).

---

## 1. Corrected Monetary Arithmetic & Independent Python/Dual-DB Oracle (`Finding 1`, `ADR-CAND-08`)

### 1.1 Exact Pricing Verification (`1 USD = 10^12 pico-USD = 10^6 micro-USD`)

At a cached-token rate of **`\$0.0075` per `1,000,000` tokens** (`rate_pico = 7,500,000,000` pico-USD per `denominator = 1,000,000` tokens; **`7,500` pico-USD per `1` single token**):

| Quantity (`units`) | Exact Rational Calculation `(units * 7,500,000,000) / 1,000,000` | Exact `Uint128Pico` (`go_half_even_picos`) | Projected `floor_micros` + `pico_rem` | Rational Pre-Hold `CeilMicros` | `38`-Digit Zero-Padded `SQLite STRICT TEXT` |
|---:|---|---:|---|---:|---|
| **`1` token** | `7,500` pico-USD (`\$0.0000000075`) | **`7,500`** | `0` micros + `7,500` `pico_rem` | **`1`** micro-USD | `00000000000000000000000000000000007500` |
| **`1,000` tokens** | **`7,500,000` pico-USD (`\$0.0000075`)** | **`7,500,000`** *(remediating prior `7,500` error)* | **`7` micros + `500,000` `pico_rem`** | **`8`** micro-USD | `00000000000000000000000000000007500000` |
| **`1,000,000` tokens** | `7,500,000,000` pico-USD (`\$0.0075`) | **`7,500,000,000`** | `7,500` micros + `0` `pico_rem` | **`7,500`** micro-USD | `00000000000000000000000000007500000000` |
| **`1` token @ `\$0.0005/1M`** | `0.5` pico-USD (`exact tie -> even 0`) | **`0`** (`HalfEven`) | `0` micros + `0` `pico_rem` | **`1`** micro-USD *(rational ceiling before rounding!)* | `00000000000000000000000000000000000000` |

### 1.2 Bounds, Sub-Pico Accumulation, Signed Arithmetic, `MediaUsage` Bridge & `500`-Row Dual-DB Parity

1. **`Uint128` vs `NUMERIC(38,0)` vs `BIGINT *_micros` Bounds (`Verified`):**
   - `int64` pico-USD overflows at `\$9,223,372.036854775807` (`REJECTED`).
   - Raw $2^{128}-1$ has `39` digits and overflows `NUMERIC(38,0)` / `SQLite STRICT TEXT(38)`; `Uint128Pico` enforces **`MaxDecimal38Picos = 10^38 - 1`** (`pg16_numeric38_max_10e38_minus_1_accepted: true`; `10^38` rejected with `ERROR: numeric field overflow` and `uint128_overflow_above_10e38_rejected: true`) and **`MaxRowMicrosBackedPicos = 9,223,372,036,854,775,807,999,999`** (`~\$9.223T`) on rows projecting `BIGINT`/`INTEGER` `*_micros`.
   - Two-step `128-by-64` `DivModU64` and `192`-bit `MulDiv` settled `10^9` calls (`\$50,000,000.00` = `50,000,000,000,000` micro-USD) with `0` overflow and `0` `bits.Div64` quotient panics.
2. **Fractional-Pico Accumulation & Signed `Int128Pico`:** Streaming `1,000` tokens one-by-one at `0.5` pico/token via `SubPicoAccumulator` accumulated exact **`500` pico-USD** (`vs 0` under naive per-chunk rounding), and signed `Int128Pico` canonicalized `-0 -> +0` (`signed_int128_zero_canonical_pass: true`).
3. **Legacy `ABI v1.0` `MediaUsage` Bridge (`Finding 7`):** Converted legacy `ABI v1.0` `audio_input_seconds = 1.2355` (`runtime.proto:200`) via canonical `strconv.FormatFloat(sec, 'f', 6, 64)` -> integer microseconds -> `HalfEven` `uint64` milliseconds (`matching ADR-CAND-08 §4.3`) to **`1,236 ms`** (`media_usage_abi_v1_0_float_to_millis_bridge_ms: 1236`) and hard-rejected float fields on `ABI v1.1` (`deprecated_float_media_usage_rejected_in_abi_v1_1`).
4. **Live `SQLite STRICT` Validation & `500`-Row `SQLite <-> PostgreSQL 16.15` Aggregation Parity:**
   - `SQLite STRICT` `CHECK` constraints rejected **`7 / 7`** malformed inputs (`short_len`, `long_len_39`, `negative_str`, `hex_alpha`, `raw_int_type`, `rem_ge_1m`, `neg_rem`).
   - Across `500` deterministic rows (`seed = 20261130` + boundary extremes), Python `Decimal(prec=80)`, `SQLite` carry-propagating `(SUM(cost_micros) + SUM(cost_pico_rem)/1000000, SUM(cost_pico_rem)%1000000)`, and `PostgreSQL 16.15` `SUM(cost_picos)` all produced exact **`50,059,507,463,246,879,250` pico-USD** (`sqlite_carry_sum_matches_pg16_numeric38: true`, `sqlite_char38_range_filter_matches_pg16: true`).

---

## 2. Concurrent Admission & `6`-Step Multi-Fault Lease Recovery Conservation (`Finding 2`, `ADR-CAND-22`)

1. **`200`-Goroutine Concurrent Admission Race (`8` Simulated Pods, `\$5.00` Hard Cap, `go test -race`):**
   - `100` calls admitted (`90%` local pod-slice fast path + `10%` LWM central grants), `100` rejected (`HTTP 429`), **`0 micro-USD` overrun**.
2. **`6`-Step Crash, Stale-Holder, Valkey-Failover & Provider-Continuation Conservation Suite (`\$10.00` = `10,000,000 micro-USD` Hard Cap):**
   - **Step 1 (Uncheckpointed Crash Exposure):** Pod `A` holds `3,000,000` micros (`epoch = 1`), checkpoints `200,000` settled micros, admits `1,500,000` uncheckpointed work locally, and crashes before flush. Upon TTL expiry, coordinator transitions the remaining `2,800,000` micros into **`EXPIRED_UNCERTAIN_QUARANTINED`** — **prematurely reclaimed amount = `0` (`recovery_uncheckpointed_crash_premature_reclaim: 0`)**!
   - **Step 2 (Stale Partitioned Holder Fenced):** Partitioned Pod `A` wakes up with `epoch = 1` and attempts a late commit -> rejected deterministically with **`ERR_STALE_FENCING_EPOCH`**.
   - **Step 3 (Valkey Async Replica Promotion Split-Brain Fence):** Simulated Valkey primary loses un-replicated slice state on promotion (`new valkey_run_id`) -> Pod `B` rejected with **`ERR_VALKEY_RUN_ID_CHANGED_FENCED`** until authority rebuilds monotonic state from SQL.
   - **Step 4 (Provider-Continuing Work Beyond Pre-Hold):** Cancelled upstream batch/stream continues on provider and reports `800,000` actual micros against a `500,000` micro pre-hold -> all `800,000` settled (`0` spendable underflow) and **`300,000` micros recorded as `NegativeCarryover`** (`deducted from spendable pool & rolled forward`).
   - **Step 5 (Evidence-Gated Quarantine Resolution):** Unreconciled `2,800,000` uncertain exposure transitions after reconciliation window to **`SETTLED_UNRECONCILED_EXPOSURE = 2,800,000`** (`never silently credited back without non-execution proof`).
   - **Step 6 (Global Conservation Identity):** `recovery_global_conservation_verified_all_6_steps: true` across every fault transition (`0` ceiling breach).
