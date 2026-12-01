# `SPIKE-T03-05` — Monotonic Policy Engine & Polyglot (`Rust`, `Go 1.26`, `TypeScript`) `wazero` Sandbox (`DEC-CAND-09`, `DEC-CAND-11`)

- **Spike ID:** `SPIKE-T03-05`
- **Evaluated Decisions & Enablers:** [`ADR-CAND-09`](../12-ADR-REGISTER/ADR-CAND-09-MONOTONIC-ABAC-AND-ROUTING-EXPRESSION-ENGINE.md), [`ADR-CAND-11`](../12-ADR-REGISTER/ADR-CAND-11-POLYGLOT-WASM-GUEST-SDK-AND-ABI.md), `ARCH-014`, `NFR-001`, `NFR-004`, `BRULE-029, 044`
- **Raw Measured Output:** [`artifacts/spike05_policy_and_polyglot_wasm.json`](./artifacts/spike05_policy_and_polyglot_wasm.json)
- **Epistemic Classification:**
  - **`[RUNTIME_VERIFIED_LINUX_IN_PROCESS_BENCHMARK]`:** `6`-level monotonic Policy AST (`80 ns/op`, `0 B/op`).
  - **`[RUNTIME_VERIFIED_LINUX_WAZERO]`:** Real `Rust 1.100.0` (`wasm32-unknown-unknown`) and `Go 1.26.0` (`GOOS=wasip1 -buildmode=c-shared`) guests compiled and benchmarked inside `wazero v1.11.0` on `Ubuntu 24.04 x86_64` + `FaultGuard` infinite-loop termination.
  - **`[HYPOTHESIS]` / `[UNVERIFIED]` in `TEEP-03`:** TypeScript `AssemblyScript` (`Tier-TS-AOT`) and `QuickJS-ng` (`Tier-TS-JSSnapshot`) size/latency/memory numbers are architectural target estimates (`[HYPOTHESIS]`, not compiled in `SPIKE-T03-05`), and native `macos-15` / `windows-2022` `wazero` execution remains **`[UNVERIFIED]`**.

---

## 1. `DEC-CAND-09` Policy Engine Evaluation (`80 ns/op`, `[RUNTIME_VERIFIED_LINUX_IN_PROCESS_BENCHMARK]`)

Evaluating a `6`-level (`Enterprise -> Org -> OrgUnit -> Project -> Env -> VirtualKey`) monotonic `FORBID > PERMIT` policy chain over `100,000` iterations on `2 vCPU Xeon @ 2.30 GHz` measured **`80 ns/op` (`0.00008 ms`)** with `0` heap allocations per evaluation — >`6,000x` below the `< 0.5 ms` `p99` `[HYPOTHESIS]` target, while guaranteeing static AST inspectability for `INN-01` What-If simulation and `INN-03` Blast-Radius cut-sets (`unlike opaque Rego/Wasm policies`).

---

## 2. `DEC-CAND-11` Polyglot Guest Wasm Measurements Inside `wazero v1.11.0` (`256` Pages = `16 MiB` Hard Cap)

### 2.1 Critical Source Discovery in RC9 `internal/extension/wasm/runtime.go` (`[SOURCE_VERIFIED]`)
Static + empirical inspection revealed **four exact reasons** standard `Go`, `Rust`, and `TypeScript` toolchains fail RC9's `inspectWasmBinary` (`runtime.go:426, 455, 791, 801`):
1. RC9 blocks `100%` of `wasi_snapshot_preview1` imports (`ErrUnapprovedWASIImport`), whereas `Go 1.26` (`GOOS=wasip1`) imports `10` WASI syscalls (`args_get`, `args_sizes_get`, `clock_time_get`, `environ_get`, `environ_sizes_get`, `fd_write`, `poll_oneoff`, `proc_exit`, `random_get`, `sched_yield` — a strict subset of the `13`-symbol `AllowedWASISymbolsV1_1` allowlist in `ADR-CAND-11`).
2. Building Go Wasm without `-buildmode=c-shared` omits `_initialize` reactor startup and traps (`wasm error: unreachable`) on `//go:wasmexport` entrypoints!
3. RC9 sets `MaxWasmTables = 1` and disables `CoreFeatureReferenceTypes`, which modern `rustc` (`1.82+`) and `Go 1.26` emit unless configured.
4. RC9 sets `reinstantiateAfterCall = true` whenever a module has mutable globals (`__stack_pointer`), which would force `6.49 ms` cold Go runtime reinstantiation per call instead of **`1.74 us` warm pooled reactor execution**!

### 2.2 Measured Runtime Metrics vs `[HYPOTHESIS]` Targets (`CGO_ENABLED=0`, `wazero v1.11.0`, Linux `x86_64`)

| Guest Language & Toolchain | Binary Size | Compile Time (`1x` at Install) | Cold Instantiate | Warm Per-Call Latency (`1,000` iters) | Linear Memory Used (`Cap: 16.00 MiB`) | Evidence Class & Verdict |
|---|---:|---:|---:|---:|---:|---|
| **`Rust 1.100.0`** (`wasm32-unknown-unknown`, `-Oz -C lto`) | **`14,050 B` (`13.7 KB`)** | `14.63 ms` | `3.29 ms` | **`20.18 us`** (`alloc + write + regex/scan + dealloc`) | **`1.06 MiB`** (`1,114,112 B`) | **`[RUNTIME_VERIFIED_LINUX_WAZERO]` — PASS** |
| **`Go 1.26.0`** (`GOOS=wasip1 GOARCH=wasm -buildmode=c-shared -ldflags="-s -w"` + `AllowedWASISymbolsV1_1` zero-ambient stub) | **`1,825,548 B` (`1.74 MiB`)** | `1,141.32 ms` *(disk-cached)* | `6.49 ms` | **`1.74 us`** (`tp_score_candidate`) | **`2.31 MiB`** (`2,424,832 B`, `0` growth after `1,000` calls) | **`[RUNTIME_VERIFIED_LINUX_WAZERO]` — PASS** (`pooled reactor`) |
| **`TypeScript`** (`AOT AssemblyScript` vs `QuickJS-ng` Pre-Initialized Wasm Snapshot) | `~25 KB` / `~1.3 MiB` `[HYPOTHESIS]` | `~15–400 ms` `[HYPOTHESIS]` | `~3–8 ms` `[HYPOTHESIS]` | `< 25 us` / `~150–600 us` `[HYPOTHESIS]` | `~1–6 MiB` `[HYPOTHESIS]` (`<= 16 MiB` cap) | **`[DESIGN_PROPOSAL]` / `[UNVERIFIED]` in `TEEP-03`** (`gated by COND-PO-05`) |

- **`FaultGuard` Infinite-Loop Containment:** Calling `tp_infinite_loop()` with a `15 ms` context deadline cleanly terminated the runaway Wasm instance in **`19.24 ms`** (`module closed with context deadline exceeded`) with `0` host goroutine leaks.
