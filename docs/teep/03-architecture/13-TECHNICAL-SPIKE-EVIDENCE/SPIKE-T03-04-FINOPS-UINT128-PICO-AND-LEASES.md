# `SPIKE-T03-04` — `Uint128Pico` Fixed-Point Arithmetic, Incurred-Usage Settlement & Distributed Pod Budget Leases (`DEC-CAND-08`, `DEC-CAND-22`)

- **Spike ID:** `SPIKE-T03-04`
- **Evaluated Decisions & Rules:** [`ADR-CAND-08`](../12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-22`](../12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), `ARCH-002`, `NFR-006`, `NFR-008`, `BRULE-006, 007, 015, 017..020`
- **Raw Measured Output:** [`artifacts/spike04_finops_int128_and_leases.json`](./artifacts/spike04_finops_int128_and_leases.json) *(verified under both `CGO_ENABLED=0` and `go test -race`)*

---

## 1. Fixed-Point Overflow & Sub-Micro Precision Results (`DEC-CAND-08`)

| Metric / Scenario | `int64` Nano-USD/Token (`RC9`) | `int64` Pico-USD (`Rejected Alt`) | **`Uint128Pico` (`10^-12 USD`, `Proposed`)** |
|---|---|---|---|
| **Maximum Representable Spend** | `\$9.22T` (`micros`), but truncates sub-`\$0.001/1M` rates to `0` | **Overflows `math.MaxInt64` at `\$9,223,372.04` (`FAIL` for enterprise multi-year rollups!)** | **`±\$1.70 × 10^26`** (`0` overflow across `10^9` calls = `\$50,000,000.00` verified) |
| **`1,000` Cached Tokens @ `\$0.0075 / 1M` *(or `1` Token @ `\$7.50 / 1M`)*** | Truncates sub-`\$0.001/1M` rates or rounds sub-micro calls to `\$0` | `7,500` pico-USD | Exact **`7,500` pico-USD** (`CeilMicros` hold = `1 micro-USD`; `1,000` calls roll up to exact `\$0.0075`!) |
| **IEEE-754 Float Instructions** | `0` *(except `runtime.proto:200` `double` defect!)* | `0` | **`0`** (`math/bits.Add64` / `Mul64` / `Div64` only) |

---

## 2. Concurrent `8`-Pod Hard-Budget Ceiling & `BRULE-018` Settlement Verification (`DEC-CAND-22`)

1. **`200`-Goroutine Race Across `8` Simulated Data-Plane Pods (`\$5.00` = `5,000,000 micro-USD` Hard Cap, `\$0.05` per call, `\$0.25` Pod Slice, `\$0.50` Low-Water-Mark, `go test -race`):**
   - **Admitted Calls:** **`100`** (`exact \$5.00 / \$0.05` — **`0` stranded budget** after fragment reclamation at `LWM`!)
   - **Rejected Calls (`HTTP 429`):** **`100`**
   - **Local Pod-Slice Fast-Path Hits (`0` SQL/Valkey RTT):** **`90 / 100` (`90.0%`)**; final `10` calls seamlessly cut over to centralized `LWM` atomic grants.
   - **Unauthorized Hard-Cap Overrun:** **`0 micro-USD`**.
2. **`BRULE-018` Batch Escrow Incurred-Usage Accounting (`1,000` items @ `\$10.00` escrow):**
   - `700` succeeded (`\$7.00` `SETTLED_ACTUAL`) + `150` failed mid-generation with upstream token usage (`\$0.90` `SETTLED_ACTUAL`) = **`7,900,000 micro-USD`**.
   - `50` continued upstream after cancellation without final token report = **`500,000 micro-USD` (`SETTLED_UNRECONCILED` conservative retention — never released to `0`!)**.
   - `100` verifiably unexecuted pre-dispatch items + rate delta = **`1,600,000 micro-USD` (`RELEASED_ABORTED`)**.
3. **`4h` Sovereign Regional Cell WAN Partition (`FEAT-138`):** Pre-allocated disjoint cell envelopes (`\$40M` EU + `\$40M` US + `\$20M` central reserve <= `\$100M` cap) verified **`0 micro-USD` global overrun** without cross-region WAN traffic.
