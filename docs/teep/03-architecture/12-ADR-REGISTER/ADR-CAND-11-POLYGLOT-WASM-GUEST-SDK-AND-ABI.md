# ADR-CAND-11: Polyglot Tier-2 `wazero` Guest SDK & ABI `v1.1` Architecture (`Rust`, `Go 1.26+`, Dual-Tier `TypeScript`)

- **ADR ID:** `ADR-CAND-11`
- **Upstream Decision ID:** `DEC-CAND-11` (`OQ-11` — Polyglot Extension SDK Guest Runtime & ABI Architecture (`Go`, `Rust`, `TypeScript`))
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-02=SCEN-E` (`REC-02B-04`: `12` backend/declarative extension categories + `ui_contributions`), `DEC-CAND-17=A` (`100%` Host-Rendered Declarative Extension UI, `0` 3P JS)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`6` Core SDK/Runtime + `6` Category Consumers):** `FEAT-028`, `FEAT-045`, `FEAT-100`, `FEAT-102`, `FEAT-103`, `FEAT-133` *(plus `FEAT-009`, `FEAT-010`, `FEAT-054`, `FEAT-055`, `FEAT-077`, `FEAT-114`)*
- **Architectural Enablers:** `ARCH-014` (Polyglot Tier-2 `wazero` Sandbox & DRR Scheduler), `ARCH-008` (`BlindHostCredentialBroker`), `ARCH-017` (Out-of-Band `blob.Store` Streaming Handle)
- **Non-Functional Requirements:** `NFR-001` (Cluster Latency Overhead), `NFR-004` (Multi-Tenant Noisy-Neighbor & Wasm `DRR` Isolation), `NFR-012` (Zero-Egress Air-Gap), `NFR-016` (Continuous ABI Fuzzing), `NFR-017` (`CGO_ENABLED=0` Cross-OS Parity), `NFR-018` (`Apache-2.0` Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-004` (`8` unwired non-provider `ExtensionKind`s), `FND-013`, `FND-018` (`RR-018`), `FND-020`, `CONF-T03-03`, `COND-PO-01`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-012`, `BRULE-026`, `BRULE-027`, `BRULE-043`, `BRULE-044` (`7` Non-Overridable Host Invariants), `BRULE-045`, `BRULE-046`, `BRULE-047`, `BRULE-051`
- **Relationship to Historical ADRs:** Evolves [`ADR-0002`](../../../architecture/adr/0002-three-tier-extension-sandbox-and-blind-broker.md) (`3-Tier Extension Sandbox & Blind Broker`) to full polyglot `v1.1` support while preserving `ADR-0002` untouched.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Polyglot Compiler Blockers

Frozen RC9 (`ac9ae87a`) ships a pure-Go `wazero v1.11.0` (`CGO_ENABLED=0`) Tier-2 Wasm sandbox in [`internal/extension/wasm/runtime.go`](../../../../internal/extension/wasm/runtime.go) (`16 MiB` `DefaultMemoryLimitPages = 256`, `50 ms` `DefaultCallTimeout`, `5 ms` pool watchdog, `FaultGuard` auto-quarantine). However, static inspection of `runtime.go` and `sdk/templates/` surfaced four concrete blockers preventing Go, Rust, and TypeScript authoring (`[SOURCE_VERIFIED]`):

1. **Total `wasi_snapshot_preview1` Import Ban (`runtime.go:122`):**
   - `ErrUnapprovedWASIImport` rejects *any* module importing `wasi_snapshot_preview1`. Standard `Go 1.26+` (`GOOS=wasip1 GOARCH=wasm`) unconditionally emits minimal `wasi_snapshot_preview1` imports (`fd_write`, `args_sizes_get`, `environ_sizes_get`, `clock_time_get`, `random_get`, `proc_exit`) in its runtime startup preamble — even for pure in-memory JSON transformations that touch zero files or sockets.
2. **Over-Restrictive Wasm Binary Section Caps (`runtime.go:70`):**
   - `MaxWasmTables = 1` and disabled `reference-types` reject modern `rustc`/`LLVM 19+` and `Go 1.26+` `.wasm` outputs that emit secondary `externref`/`funcref` indirect call tables by default.
3. **Destructive `reinstantiateAfterCall` on Mutable `__stack_pointer` Globals (`[SOURCE_VERIFIED]`):**
   - RC9 forces full module re-instantiation after *every* call whenever a module declares any mutable global (`Section 6`). Because virtually every LLVM-based C, Rust, Go, and QuickJS compiler emits a mutable `i32` `__stack_pointer` global (`global[0]`), RC9 inadvertently disables warm instance pooling for standard compiled guests and destroys Go's initialized runtime heap (`_initialize`).
4. **C-Only Templates & Unwired Categories (`FND-004`, `REC-02B-04`):**
   - `sdk/templates/` provides only YAML and hand-written C pointer skeletons (`0` Go, Rust, or TypeScript SDKs), and only `#1 PROVIDER_ADAPTER` is wired in Data-Plane execution (`#2 AUTH_PROVIDER`, `#3 ROUTING_STRATEGY`, `#4 GUARDRAIL_PROCESSOR`, `#5 CACHE_STRATEGY`, `#6 CONTEXT_TRANSFORMER`, `#7 TELEMETRY_EXPORTER`, `#8 NOTIFICATION_SINK`, `#9 CATALOG_FEED`, `#10 TOOL_CONNECTOR`, `#11 AGENT_MIDDLEWARE`, and `#12 SOLUTION_PACK` remain unwired or declarative-only in RC9).

### 1.2 Locked Security & Product Invariants

- **Host Kernel Supremacy (`BRULE-044`):** Across all `12` extension categories and `ui_contributions` (`BRULE-045`), guests can never read raw Vault secrets, open unguarded sockets, bypass `SSRFGuardDialer`, widen `ABAC`/residency ceilings, mutate settled ledgers, or execute JS in the Console.
- **Strict Sandbox Envelope (`DEC-CAND-11`, `NFR-017`):** `100%` `CGO_ENABLED=0` host binary, `<= 16 MiB` (`256` pages) default guest linear memory (`<= 64 MiB` explicit admin-approved cap for heavy enterprise packs), `0` ambient filesystem/env/socket authority, preemptive timeout containment, and Deficit Round-Robin (`DRR`) multi-tenant fairness (`NFR-004`).

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Retain RC9 Raw Wasm `1.0` ABI (`0` WASI Stubs, `MaxTables=1`, Reinstantiate-Per-Call) | Option B: WASI Preview 2 (`wasip2`) Component Model + `WIT` Canonical ABI Host | Option C: Native CGo `wasmtime-go` / `v8go` Host Embed | Option D (`PROPOSED`): `wazero v1.11.0` ABI `v1.1` Persistent Reactor Pool + `13`-Symbol `AllowedWASISymbolsV1_1` Zero-Authority Stub + `Rust` / `Go 1.26+` / Dual-Tier `TS` SDKs |
|---|---|---|---|---|
| **Security & Zero-Ambient-Authority** | High, but unusable by standard Go/TS | High (capability-typed WIT) | **Regression:** C++/Rust FFI memory-safety TCB inside host | **Identical Zero-Ambient-Authority (`0` FS, `0` env, `0` sockets; deterministic stubs only)** |
| **`CGO_ENABLED=0` & Cross-OS Parity (`NFR-017`)** | Pass | **Fails in pure Go today:** `wazero` lacks native Component Model host runtime | **Fails `CONSTRAINTS.md` (`CGO_ENABLED=1` required)** | **Pass (`100%` pure Go `wazero v1.11.0` across Linux/macOS/Windows, `amd64`/`arm64`)** |
| **Go Authoring Experience** | Broken for official `Go 1.26+`; forces fragile TinyGo workarounds | Experimental in standard `gc` toolchain | Works | **Official `Go 1.26+` (`GOOS=wasip1 GOARCH=wasm -buildmode=c-shared`) works out-of-the-box (`1.74 us`/call!)** |
| **Rust & TypeScript Authoring Experience** | Rust requires custom flags; TS unsupported | Good via `wit-bindgen` / `ComponentizeJS` (`30–45 MiB` `SpiderMonkey` exceeds `16 MiB`!) | Fast V8 JS, breaks CGo ban | **Rust (`14 KB`, `20.18 us`); TS Dual-Tier: `TS-AOT` (`< 64 KB`) + `QuickJS-ng` Wasm Snapshot (`<= 16 MiB`)** |
| **Memory & Per-Call Latency (`<= 16 MiB` cap)** | Slow when `reinstantiateAfterCall` fires (`> 1 ms`) | `ComponentizeJS` SpiderMonkey (`> 32 MiB`) breaches `16 MiB` cap | High native RSS | **`1.06–6.5 MiB` RSS per slot (`<= 16 MiB`), `1.74–20.18 us` native Wasm calls** |
| **`Apache-2.0` Licensing (`NFR-018`)** | `wazero` (`Apache-2.0`) | `wazero` (`Apache-2.0`) | `wasmtime` (`Apache-2.0`), `v8` (`BSD`) | **`wazero` (`Apache-2.0`) + `QuickJS-ng` (`MIT`) + `AssemblyScript` (`Apache-2.0`)** |
| **Verdict** | **Rejected** | **Rejected for `v1.0.0`** *(WIT-aligned SDK types kept forward-compatible)* | **Rejected (`CONSTRAINTS.md` CGo violation)** | **Recommended (`PROPOSED`)** |

### 2.2 Detailed Evaluation of Options

1. **Option A — Retain RC9 Raw Wasm `1.0` Restrictions:**
   - *Analysis:* Incompatible with official Go `GOOS=wasip1` (`Go 1.24–1.26+` standard compiler), incompatible with TypeScript, and penalizes every LLVM/Rust guest with per-call re-instantiation because `__stack_pointer` is a mutable global.
2. **Option B — Full WASI Preview 2 (`wasip2`) Component Model Host:**
   - *Analysis:* Pure-Go `wazero v1.11.0` executes Core WebAssembly `1.0/2.0` modules rather than multi-module `wasip2` Component containers, and Bytecode Alliance's `ComponentizeJS` bundles `SpiderMonkey`, whose baseline linear-memory footprint (`> 30 MiB`) violates Tanpopo's `16 MiB` (`256`-page) default sandbox ceiling. By designing our `v1.1` SDK interfaces cleanly around typed Protobuf/JSON envelopes, Tanpopo preserves forward source compatibility if a future Go `v2.x` ecosystem adopts pure-Go `wasip2`.
3. **Option C — CGo `wasmtime` / `v8go`:**
   - *Analysis:* Violates `ADR-0001` and `CONSTRAINTS.md` (`CGO_ENABLED=0` static single-binary build across `linux`, `darwin`, and `windows`).
4. **Option D (`PROPOSED`) — `wazero v1.11.0` ABI `v1.1` Reactor Pool + `13`-Symbol `AllowedWASISymbolsV1_1` Zero-Authority Stub + Polyglot SDKs:**
   - *Analysis:* Keeps `100%` of `ADR-0002`'s security boundary while unlocking idiomatic `Rust`, standard `Go 1.26+` (`-buildmode=c-shared` reactor), and `TypeScript` within `<= 16 MiB` linear memory and microsecond latency.

---

## 3. Empirical Spike & Primary-Source Evidence (`SPIKE-T03-05` & `SPIKE-T03-04`)

[`SPIKE-T03-05`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-05-POLICY-ENGINE-AND-POLYGLOT-WASM.md) (**`[RUNTIME_VERIFIED_LINUX_WAZERO]`**) compiled real guest artifacts on Linux (`ubuntu-24.04 x86_64`) using official toolchains (`rustc` + `Go 1.26.0` `GOOS=wasip1 GOARCH=wasm -buildmode=c-shared`), executed them inside `wazero v1.11.0` (`CGO_ENABLED=0`) wired with the `13`-symbol Zero-Ambient-Authority `AllowedWASISymbolsV1_1` stub, and tested `FaultGuard` infinite-loop preemption, while [`SPIKE-T03-04`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-04-FINOPS-UINT128-PICO-AND-LEASES.md) verified the `ABI v1.0 -> v1.1` `MediaUsage` integer millisecond bridge. **Explicit Boundaries (`[UNVERIFIED]` / `[HYPOTHESIS]` in `TEEP-03`):** Native `wazero` execution on `macos-15` and `windows-2022` runners and live `QuickJS-ng` / `AssemblyScript` TypeScript SDK compilation remain **`[UNVERIFIED]`** (memory/latency budgets for TS tiers are `[HYPOTHESIS]` engineering targets enforced via `COND-PO-05` in §6):

| Guest / Safety Benchmark (`SPIKE-T03-05`, Linux `x86_64`) | Binary Size (`.wasm`) | Peak Linear Memory (`<= 16 MiB` Default Cap) | Warm Reactor Call Latency | Security / Containment Result (`[RUNTIME_VERIFIED_LINUX_WAZERO]`) |
|---|---:|---:|---:|---|
| **Rust Guest (`wasm32-unknown-unknown` / `wasm32-wasip1`)** | **`14 KB`** | **`1.06 MiB`** (`17` pages) | **`20.18 us / call`** | `0` host FS/env/socket access; persistent reactor reuse verified |
| **Go `1.26+` Official Reactor (`GOOS=wasip1 GOARCH=wasm -buildmode=c-shared`)** | **`1.83 MB`** | **`2.31 MiB`** (`37` pages) | **`1.74 us / call`** | **`7x` below `16 MiB` ceiling**; `_initialize` runs once per slot, `0` memory growth across `1,000` measured warm calls |
| **`FaultGuard` Infinite-Loop Guest (`for {}` CPU Spin)** | `4 KB` | `64 KiB` (`1` page) | Terminated in **`19.24 ms`** (`15 ms` context deadline + async close check) | Slot cleanly destroyed, `FaultKindTimeout` (`502`) emitted, sibling pool slots unaffected (`0` goroutine leak) |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 `wazero` Sandbox Configuration & Persistent Reactor Lifecycle (`ABI v1.1`)

1. **Updated Wasm Section & Proposal Policy (`internal/extension/wasm`):**
   - Enable deterministic Core Wasm `2.0` features supported natively by `wazero v1.11.0`: `bulk-memory-operations`, `sign-extension-ops`, `nontrapping-float-to-int`, and `reference-types`; raise `MaxWasmTables` from `1` to `4` (keeping `MaxWasmTableElements = 65536` and `MaxWasmMemories = 1` capped at `256` pages = `16 MiB` default).
   - Keep `SIMD` disabled by default on untrusted community plugins (optional allowlist flag for verified `CACHE_STRATEGY` vector similarity plugins) to bound worst-case JIT compilation time.
2. **Persistent WASI Reactor Lifecycle (Replacing Naive `reinstantiateAfterCall`):**
   - Pooled instances initialize **once** on slot creation by invoking `_initialize()` (bounded by `DefaultInitTimeout = 2s`). Invoking `_start()` (command-style process exit) is rejected at validation time in favor of Reactor modules.
   - Between calls on a healthy slot, the host invokes `tanpopo_guest_free(ptr, len)` (and optional `tanpopo_guest_reset_scratch()`) rather than tearing down the instance simply because `__stack_pointer` is mutable.
   - **Mandatory Slot Destruction & Fresh Replacement Triggers:** A pooled instance is **immediately closed and replaced** whenever: (a) any Wasm `trap`, `FaultKindOOM`, `FaultKindTimeout`, or `FaultKindABIViolation` occurs; (b) `proc_exit` is called; (c) linear memory grows past a soft high-water recycling mark (`12 MiB` of `16 MiB`) after GC; or (d) the tenant/connection `config_epoch` rotates.
   - **Tenant-Partitioned Slot Usage (`BRULE-021`, `NFR-004`):** Guests are statistically/contractually stateless across calls (`per-stream scratch state <= 64 KiB` is passed explicitly in `StreamChunkInput.session_state` and encrypted/authenticated or held in host stream memory), and multi-tenant Data-Plane schedulers dispatch extension calls through per-tenant **Deficit Round-Robin (`DRR`)** queues (`ARCH-014`) so one noisy tenant cannot starve sibling tenants' pool slots.

### 4.2 Thirteen-Symbol Zero-Ambient-Authority `wasi_snapshot_preview1` Allowlist (`AllowedWASISymbolsV1_1`)

As proven in `SPIKE-T03-05`, standard `Go 1.26` (`GOOS=wasip1 -buildmode=c-shared`) emits imports for `poll_oneoff`, `random_get` (for Go runtime `map` hash-seed initialization), and `sched_yield`. Modules declaring `abi_version: "1.1"` may import **only** from `tanpopo_host_v1` and the canonical **`13`-symbol `AllowedWASISymbolsV1_1` allowlist** below (any other WASI import — such as `path_open`, `fd_prestat_get`, `fd_prestat_dir_name`, `fd_readdir`, `path_create_directory`, `sock_accept`, `sock_recv`, or `sock_send` — fails module validation immediately with `ErrUnapprovedWASIImport`):

| # | `wasi_snapshot_preview1` Symbol | Deterministic Host Stub Behavior | Ambient Authority Exposed |
|---:|---|---|---|
| `1` | `args_get` | No-op; returns `ERRNO_SUCCESS (0)`. | **`0`** |
| `2` | `args_sizes_get` | Writes `argc = 0`, `argv_buf_size = 0`; returns `ERRNO_SUCCESS (0)`. | **`0`** |
| `3` | `clock_time_get` | Returns deterministic request-anchored monotonic nanoseconds (`base + bounded_step`, `0` sub-microsecond timing side-channel). | **`0` timing oracle** |
| `4` | `environ_get` | No-op; returns `ERRNO_SUCCESS (0)`. | **`0` host env vars** |
| `5` | `environ_sizes_get` | Writes `environ_count = 0`, `environ_buf_size = 0`; returns `ERRNO_SUCCESS (0)`. | **`0` host env vars** |
| `6` | `fd_close` | Always returns `ERRNO_BADF (8)` (`fd_prestat_get` NOT exported so `libc`/`os` never probes directories). | **`0`** |
| `7` | `fd_fdstat_get` | Returns standard character-device flags for `fd ∈ {1, 2}` only; `ERRNO_BADF (8)` for all other FDs. | **`0` files/dirs** |
| `8` | `fd_read` | Returns `0` bytes (`EOF`) on `fd == 0`; `ERRNO_BADF (8)` on all other FDs. | **`0` host FS reads** |
| `9` | `fd_write` | For `fd == 2` (`stderr`), captures up to `4 KiB/call` into a secret-scrubbed ring buffer surfaced *only* on guest panic/trap diagnostics; `fd == 1` discards; all other FDs return `ERRNO_BADF (8)`. | **`0` host FS writes** |
| `10` | `poll_oneoff` | Clock-only deadline-clamped tick (bounded strictly by remaining call `context.Context` deadline); immediately rejects any `FD_READ`/`FD_WRITE` subscription with `ERRNO_BADF (8)`. | **`0` socket/FS I/O** |
| `11` | `proc_exit` | Aborts current call cleanly as `FaultKindTrap` and recycles the pooled slot. | **`0` host exit** |
| `12` | `random_get` | Fills up to `4 KiB/call` from a per-instance request-seeded `ChaCha8` CSPRNG (satisfying Go runtime `map` hash-seed init with `0` OS `/dev/urandom` syscall blocking or host entropy side-channel). | **`0` host entropy** |
| `13` | `sched_yield` | Cooperative no-op returning `ERRNO_SUCCESS (0)` (honoring `WithCloseOnContextDone` preemption check). | **`0`** |

### 4.3 Host Capability ABI (`tanpopo_host_v1`) & Out-of-Band `BlobRef` Handles (`ARCH-017`)

Guests export `tanpopo_abi_version() -> i32`, `tanpopo_guest_alloc(size: u32) -> u32`, `tanpopo_guest_free(ptr: u32, size: u32)`, and category-specific entrypoints (`tanpopo_invoke(op_code: u32, req_ptr: u32, req_len: u32) -> u64` packed `(resp_ptr << 32) | resp_len`). Host imports in `tanpopo_host_v1`:
1. `blind_http_egress`: Executes outbound HTTP exclusively through `BlindHostCredentialBroker` + `SSRFGuardDialer` + `manifest.yaml` `egress_allowlist` (`BRULE-044`), injecting Vault secrets on the wire (`0` raw secrets ever enter guest memory).
2. `blob_read_range(handle_ptr, handle_len, offset_u64, max_bytes_u32, dst_ptr) -> i32`: Allows `GUARDRAIL_PROCESSOR`, `PROVIDER_ADAPTER`, `CONTEXT_TRANSFORMER`, and `TOOL_CONNECTOR` guests to inspect bounded `<= 64 KiB` sliding windows of staged multimodal/file payloads (`ADR-CAND-25`) without copying `50 MiB` PDFs/audio into the `16 MiB` Wasm heap (`BRULE-026`, `027`).
3. `emit_diagnostic_metric(code_u32, val_i64)`: Emits sanitized extension health counters (`0` string/PII exfiltration channel).

### 4.4 Polyglot SDK Matrix (`Rust`, `Go 1.26+`, Dual-Tier `TypeScript`)

| Language | Official SDK Package & Scaffold (`tanpopo plugin init --lang=...`) | Compilation Target | Supported Extension Categories (`REC-02B-04` `#1..#12` + `ui_contributions`) |
|---|---|---|---|
| **Rust** | `sdk/rust/tanpopo-sdk` (`Apache-2.0`) | `cargo build --target wasm32-unknown-unknown --release` (or `wasm32-wasip1`) | **All `10` executable categories (`#1..#8, #10, #11`)** + declarative `#9 CATALOG_FEED`, `#12 SOLUTION_PACK`, & `ui/*.json` |
| **Go (`1.26+`)** | `sdk/go` (standalone external Go module, `Apache-2.0`) | `GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm` | **All `10` executable categories (`#1..#8, #10, #11`)** (`zero TinyGo lock-in; full stdlib encoding/json, bytes, unicode/utf8`) + declarative `#9`, `#12`, & `ui/*.json` |
| **TypeScript (`Tier-TS-AOT`)** | `@tanpopo/sdk-ts/aot` (`AssemblyScript` compiler in devDependencies, `Apache-2.0`) | `asc src/index.ts -o plugin.wasm -O3 --runtime stub` | Hot-path `< 1 ms` categories: **`#3 ROUTING_STRATEGY`, per-chunk `TransformStreamChunk`**, and lightweight `#4 GUARDRAIL_PROCESSOR` |
| **TypeScript (`Tier-TS-JSSnapshot`)** | `@tanpopo/sdk-ts` (`QuickJS-ng` Wasm base + build-time bytecode snapshot packager, `MIT`/`Apache-2.0`) | `tanpopo plugin build-ts` (compiles TS -> ES2023 -> pre-initialized QuickJS-ng `.wasm` snapshot with copy-on-write dirty-page reset between calls, `0` `eval` at runtime) | General envelope categories (`#1 PROVIDER_ADAPTER`, `#2 AUTH_PROVIDER`, `#4 GUARDRAIL_PROCESSOR` turn-level, `#5 CACHE_STRATEGY`, `#6 CONTEXT_TRANSFORMER`, `#7 TELEMETRY_EXPORTER`, `#8 NOTIFICATION_SINK`, `#10 TOOL_CONNECTOR`, `#11 AGENT_MIDDLEWARE`) within `<= 16 MiB` arena (`5–50 ms` deadline budget) |

*(Note: Categories `#9 CATALOG_FEED`, `#12 SOLUTION_PACK`, and `ui_contributions` — plus declarative profiles under `#4 GUARDRAIL_PROCESSOR` / `#8` compliance templates — are pure-declarative Tier-1 artifacts requiring `0` `.wasm` code in any language!)*

### 4.5 Additive Integer `MediaUsage` (`Tags 7..12`) & Deterministic Legacy `ABI v1.0` Host-Boundary Bridge (`CONF-T03-03`)

Frozen RC9's [`proto/tanpopo/extension/v1/runtime.proto`](../../../../proto/tanpopo/extension/v1/runtime.proto) (`lines 197-204`) defines `MediaUsage.audio_input_seconds = 3` and `audio_output_seconds = 4` as IEEE-754 `double`, which conflicts with `BRULE-017` (`0` floating-point arithmetic anywhere in FinOps billing paths, [`ADR-CAND-08`](./ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md)). To preserve backward wire compatibility for existing `ABI v1.0` `.tpkg` adapters while eliminating floats from FinOps:

1. **Wire-Safe Additive Protobuf Evolution (`0` Tag Reuse, `0` Wire Break — Identical to `ADR-CAND-08 §4.3`):**
   - Preserve tags `1..6` (`int32 image_count = 1`, `int64 image_pixels = 2`, `double audio_input_seconds = 3 [deprecated = true]`, `double audio_output_seconds = 4 [deprecated = true]`, `int32 document_pages = 5`, `int32 rerank_search_units = 6`).
   - Append contiguous tags **`7..12`**: **`uint64 audio_input_millis = 7`**, **`uint64 audio_output_millis = 8`**, **`uint64 video_duration_millis = 9`**, **`uint64 tts_utf8_chars = 10`**, **`uint64 search_grounding_queries = 11`**, and **`string raw_cost_override_pico_str = 12`**. All `8` bundled `@tanpopo/*` adapters and all `ABI v1.1` SDKs (`Rust`, `Go 1.26+`, `TS`) emit exclusively non-float tags `1, 2, 5..12`.
2. **Deterministic Host-Boundary Normalization (`NormalizeMediaUsageAtHostBoundary`, Verified in `SPIKE-T03-04`):**
   - **`abi_version >= "1.1"` (`Strict Integer Enforcement`):** Any non-zero or `-0.0`/`NaN`/`Inf` bits in deprecated float tags `3..4` (`audio_input_seconds` / `audio_output_seconds`) fail closed at the Wasm host boundary (`ErrDeprecatedFloatMediaUsage` -> `FaultKindABIViolation`, verified in `spike04_finops_int128_and_leases.json`).
   - **`abi_version == "1.0"` (`Legacy Compatibility Bridge`):** Reject `NaN`, `±Inf`, `< 0.0`, `> 86,400.0` (`24h`), or simultaneous ambiguous `audio_*_seconds > 0` + `audio_*_millis > 0` fail-closed (`FaultKindABIViolation`). Otherwise convert finite `audio_*_seconds` **once inside `internal/extension/wasm`** before constructing the FinOps `UsageRecord` via canonical `strconv.FormatFloat(sec, 'f', 6, 64)` -> integer microseconds -> `HalfEven` `uint64` milliseconds (`matching ADR-CAND-08 §4.3`; e.g., `1.2355s -> 1,236ms`, verified in `SPIKE-T03-04`), emit `DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE` telemetry + `Doctor` warning, and zero out the deprecated float fields so **`0` floating-point values ever enter `internal/finops`!**

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Unlocks standard `Go 1.26+` (`1.74 us/call`), `Rust` (`20.18 us/call`), and `TypeScript` across all `12` extension categories under `100%` `CGO_ENABLED=0` host safety and `<= 16 MiB` default sandbox memory (`FND-004`, `FND-013`, `RR-018` remain open pending post-`TEEP-05` implementation and fuzz certification per `BRULE-060`).
- Eliminates RC9's per-call re-instantiation bottleneck on standard `__stack_pointer` modules and bridges legacy `ABI v1.0` `MediaUsage` floats to exact `uint64` milliseconds at the sandbox perimeter.

### 5.2 Trade-Offs & Residual Risks
- **Go Reactor Binary Size (`~1.8 MB` uncompressed, `~480 KB` `.tpkg` compressed) & Heap Discipline:** Go's `wasip1` runtime embeds its garbage collector, using `~2.3 MiB` baseline linear memory (`vs 1.06 MiB` in Rust). Authors allocating `> 13 MiB` of live objects in a single Go plugin call will hit the `16 MiB` ceiling (`FaultKindOOM` -> `502`), which `tanpopo plugin test --mem-profile` surfaces deterministically during local authoring.
- **Dual-Tier TypeScript Distinction (`[HYPOTHESIS]` Budgets):** Idiomatic `Tier-TS-JSSnapshot` (`QuickJS-ng` inside Wasm) targets `~0.15–0.6 ms` `[HYPOTHESIS]` per-call JS interpretation overhead and `~4.5–6.5 MiB` `[HYPOTHESIS]` linear memory, making it unsuitable for sub-`100 us` `ROUTING_STRATEGY` scoring or high-frequency `1,000 chunks/s` SSE token loops — hence `tanpopo plugin validate` requires `Tier-TS-AOT` (or Rust/Go) for `ROUTING_STRATEGY` and streaming chunk hooks.

---

## 6. Phase Boundaries, Falsification Criteria & `COND-PO-05` Change-Request Trigger

- **Phase Boundaries:** `TEEP-04` specifies the exact `runtime.proto` `v1.1` messages, `tanpopo_host_v1` binary ABI layout, and `NormalizeMediaUsageAtHostBoundary` test vectors; `TEEP-05` plans implementation waves and `TP-IMP-*` work-unit decomposition.

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur during post-`TEEP-05` verification:

1. **Sandbox Escape or Ambient Leakage:** Fuzzing (`>= 4h`, `NFR-016`) or security audit across native `Linux`, `macOS`, and `Windows` runners demonstrates *any* `.wasm` guest reading host files, host environment variables, raw Vault secret bytes, cross-tenant scratch state, or sub-microsecond host clock jitter through the `wasip1` stub, or passing a float `MediaUsage` value past the host boundary.
2. **Go Reactor Memory Leak Under Sustained Load:** Running `1,000,000` sequential invocations against a `Go 1.26+` `wasip1` reactor plugin causes monotonic linear-memory growth breaching `16 MiB` without recycling cleanly.
3. **TypeScript `QuickJS-ng` Snapshot Exceeding `16 MiB` Default Arena:** Standard reference `PROVIDER_ADAPTER` or `TOOL_CONNECTOR` built with `@tanpopo/sdk-ts` exceeds `16 MiB` (`256` pages) or `5 ms` `p99` envelope transform time on documented hardware.
