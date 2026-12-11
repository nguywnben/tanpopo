# 11 — Protobuf Extension Host `ABI v1.1`, Polyglot `wazero` SDK & Canonical `.tpkg` Merkle Specification (`TEEP-04`)

- **Document ID:** `TEEP-04-DOC-11`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Branch:** `develop` *(synchronized via `--ff-only` from `origin/main` at merge commit `032e7d5d742134833abd0eb85aa262da8ea39d69` under `DEC-099`)*
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)**
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; frozen root `proto/tanpopo/extension/v1/runtime.proto` untouched; `GATE-REL-07` remains **`BLOCKED`**).*
- **Machine-Readable Contracts:**
  - [`contracts/proto/runtime_v1_1_target.proto`](./contracts/proto/runtime_v1_1_target.proto) — Canonical Protobuf `v1.1` Host-Guest & Sidecar Runtime Contract (`100%` field-tag backward compatible with frozen RC9 `runtime.proto`)
  - [`contracts/schemas/tpkg-merkle-manifest-v1.1.schema.json`](./contracts/schemas/tpkg-merkle-manifest-v1.1.schema.json) — Canonical `RFC 8785 JCS` File-Tree Merkle `.tpkg` Manifest (`manifest.sig.jcs.json`)
  - [`contracts/schemas/tanpopo-ui-v1.schema.json`](./contracts/schemas/tanpopo-ui-v1.schema.json) — Framework-Independent Declarative Extension UI Descriptor (`tanpopo.ui.v1`)
- **Normative Upstream Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md), [`09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md`](../03-architecture/09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md), [`ADR-CAND-04`](../03-architecture/12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md), [`ADR-CAND-08`](../03-architecture/12-ADR-REGISTER/ADR-CAND-08-FIXED-POINT-PICO-USD-AND-RATE-CARDS.md), [`ADR-CAND-11`](../03-architecture/12-ADR-REGISTER/ADR-CAND-11-POLYGLOT-WASM-GUEST-SDK-AND-ABI.md), and [`ADR-CAND-15`](../03-architecture/12-ADR-REGISTER/ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md).

---

## 1. Twelve Canonical Extension Categories, Exact `runtime.proto` `v1.1` RPCs & Blind-Injection Pinning (`REC-02B-04`, `ADR-CAND-11`)

### 1.1 Canonical `12`-Category Execution Matrix (`1:1` With `ExtensionCategory` & `tpkg-merkle-manifest-v1.1.schema.json`)

Every Tanpopo `.tpkg` package declares exactly **one** primary `category` from the `12` canonical `REC-02B-04` categories (`plus optional declarative ui_contributions[] under tanpopo.ui.v1`):

| # | Canonical `category` Enum | Allowed Execution Tiers | Exact `ExtensionRuntimeService` RPC(s) (`runtime_v1_1_target.proto`) | Default Sandbox Memory & Timeout | Secret & Isolation Posture (`BRULE-044`) |
|---:|---|---|---|---|---|
| 1 | `PROVIDER_ADAPTER` | `TIER_1_DECLARATIVE`, `TIER_2_WASM`, `TIER_3_SIDECAR` | `BuildValidationProbe`, `VerifyValidationResult`, `TransformRequest`, `TransformResponse`, `TransformStreamChunk`, `NormalizeError`, `ExtractUsage`, `InspectNativeRequest`, `DiscoverModels`, `CancelExecution` | `<= 16 MiB` Wasm; `5 ms` sync transform | **Zero raw secrets in guest:** emits `CredentialInjectInstruction` pinned `1:1` to manifest `secret_slots[]`, executed exclusively by `BlindHostCredentialBroker`. |
| 2 | `AUTH_PROVIDER` | `TIER_1_DECLARATIVE`, `TIER_2_WASM`, `TIER_3_SIDECAR` | `EvaluateAuth` *(inbound IdP/WIF claim mapping + blind outbound `outbound_credential_injections` / `token_exchange_probe`)* | `<= 8 MiB` Wasm; `<= 2 ms` | `FAIL_CLOSED`; `0` raw secrets in guest; verified IdP/SAML/WIF claims **cannot** widen ancestor RBAC/ABAC ceilings (`BRULE-029`). |
| 3 | `ROUTING_STRATEGY` | `TIER_2_WASM` *(Rust / Go / `TS_AOT`; `TS_JS_SNAPSHOT` prohibited)* | `ScoreCandidates` | `<= 8 MiB` Wasm; **`<= 1 ms` budget** | **`0` `allowed_hosts`, `0` `secret_slots`** (`enforced by JSON Schema + Host loader`); deterministic pure scorer (`FAIL_OPEN_TO_CORE_SCORER`; cannot bypass `BRULE-013/029`). |
| 4 | `GUARDRAIL_PROCESSOR` | `TIER_1_DECLARATIVE`, `TIER_2_WASM`, `TIER_3_SIDECAR` | `EvaluateGuardrail`, `EvaluateStreamWindow`, `CancelExecution` | `<= 16 MiB` Wasm (`Tier 3` for neural ONNX/GPU); `15 ms` | Zero secrets in Tier 1/2; UTF-8 rune-safe sliding stream windows (`BRULE-027`); Tier 3 over UDS/mTLS + BlindBroker. |
| 5 | `CACHE_STRATEGY` | `TIER_2_WASM`, `TIER_3_SIDECAR` | `LookupSemanticCache`, `StoreSemanticCache` | `<= 16 MiB` Wasm / `Tier 3` UDS | Tenant-partitioned `(org_id, project_id, model, policy_hash)` enforced by Host pre-call (`BRULE-021`, `BRULE-022`; `FAIL_OPEN_BYPASS_CACHE`). |
| 6 | `CONTEXT_TRANSFORMER` | `TIER_1_DECLARATIVE`, `TIER_2_WASM`, `TIER_3_SIDECAR` | `TransformContext` | `<= 16 MiB` Wasm; `<= 10 ms` | System preamble injection (`FEAT-089`), token compaction, and caller-ACL-filtered governed RAG splicing (`FEAT-133`). |
| 7 | `TELEMETRY_EXPORTER` | `TIER_2_WASM`, `TIER_3_SIDECAR` | `ExportTelemetryBatch` | `<= 16 MiB` Wasm; async batch | Receives privacy-scrubbed metadata spans & integer `Uint128Pico` strings (`psu_*` pseudonyms, `0` raw prompts/keys per `BRULE-025`, `0` settlement mutation per `BRULE-017`). |
| 8 | `NOTIFICATION_SINK` | `TIER_1_DECLARATIVE`, `TIER_2_WASM` | `FormatNotification` | `<= 8 MiB` Wasm; `<= 10 ms` | Formats transactional outbox alerts; Host dispatches via `SSRFGuardDialer` + BlindBroker HMAC/Bearer. |
| 9 | `CATALOG_FEED` | `TIER_2_WASM`, `TIER_3_SIDECAR` | `ParseCatalogFeed` | `<= 16 MiB` Wasm; `<= 250 ms` | Parses upstream/signed model & pricing feeds into Rate Card `v3` candidates (`subject to Host >25% swing quarantine`, `BRULE-007`). |
| 10 | `TOOL_CONNECTOR` | `TIER_2_WASM`, `TIER_3_SIDECAR` | `InvokeToolConnector`, `CancelExecution` | `<= 16 MiB` Wasm; `<= 10 s` | Translates `MCP` `tools/call` into bounded `UpstreamHttpSpec` (`defaulting unknown risk to MUTATING`, `BRULE-037`) via `BlindHostCredentialBroker` (`Config.PolicyResolver` mandatory). |
| 11 | `AGENT_MIDDLEWARE` | `TIER_2_WASM`, `TIER_3_SIDECAR` | `EvaluateAgentMiddleware` | `<= 16 MiB` Wasm; `<= 50 ms` | Enforces `A2A` delegation guards, causal tree invariants (`FEAT-085..087`), and budget-capped eval/red-team hooks (`FEAT-091..094`, `BRULE-041`). |
| 12 | `SOLUTION_PACK` | `TIER_1_DECLARATIVE` (`.tpsol`) | *None (`0` runtime code — declarative blueprint validated against `gitops-workspace-v1.schema.json`)* | `0` runtime memory | Secret-free `SecretSlotRef` bindings + dry-run diff (`FEAT-147`, `BRULE-054`). |

### 1.2 `BlindHostCredentialBroker` Pinning & RFC 9110 Smuggling-Header Rejection (`DEC-004`, `BRULE-044`)

Whenever an extension returns `UpstreamHttpSpec`:
1. **Exact Manifest Slot Pinning:** Every `CredentialInjectInstruction` MUST match a pre-declared entry in `manifest.sig.jcs.json` `permissions.secret_slots[]` on `(secret_slot_name == slot_name, target_location == target_location, field_name == header_or_param_name)`. A guest **cannot** redirect a bound secret slot to a different header, query parameter, or host at runtime (`403 credential_slot_target_mismatch`).
2. **RFC 9110 Token Grammar & Forbidden Header Denylist:** Both `CredentialInjectInstruction.field_name` (when `target_location == HEADER`) and every key in `UpstreamHttpSpec.safe_headers` MUST match strict RFC 9110 `tchar` syntax (`^[!#$%&'*+.^_` + "`" + `|~0-9A-Za-z-]{1,64}$`, `0` CR/LF/NUL/whitespace) and MUST NOT match (case-insensitively) any smuggling, framing, or cookie header: `Cookie`, `Cookie2`, `Set-Cookie`, `Set-Cookie2`, `Host`, `Transfer-Encoding`, `Content-Length`, `Connection`, `Keep-Alive`, `Upgrade`, `TE`, `Trailer`, or `Proxy-*` (`400 forbidden_outbound_header`). Inbound `Set-Cookie` / `Set-Cookie2` headers from upstreams are unconditionally stripped before `ValidationResultInput` or `TransformResponseInput`.

---

## 2. Protobuf `v1.1` Backward Compatibility & `MediaUsage` Zero-Float Bridge (`CONF-T03-03`, `ADR-CAND-08`)

### 2.1 Strict Wire Compatibility Invariant

[`contracts/proto/runtime_v1_1_target.proto`](./contracts/proto/runtime_v1_1_target.proto) preserves **`100%` of RPC names, message names, enum values, and numeric field tags** from frozen RC9 [`proto/tanpopo/extension/v1/runtime.proto`](../../../proto/tanpopo/extension/v1/runtime.proto) (`verified programmatically by validate_teep04.py`), while appending `http_method = 7` and `raw_query = 8` on `NativeRequestInput` (`resolving FND-013 / DEF-048 for GET /v1/models and ?api-version=`).

### 2.2 Normative `MediaUsage` Evolution & `NormalizeMediaUsageAtHostBoundary` Algorithm

In RC9 `runtime.proto:197-204`, `MediaUsage` declared `double audio_input_seconds = 3` and `double audio_output_seconds = 4`. In `runtime_v1_1_target.proto`:
- Tags `3` and `4` are retained on the wire strictly with `[deprecated = true]`.
- Contiguous non-float tags `7..12` are appended:
  - `uint64 audio_input_millis = 7;`
  - `uint64 audio_output_millis = 8;`
  - `uint64 video_duration_millis = 9;`
  - `uint64 tts_utf8_chars = 10;`
  - `uint64 search_grounding_queries = 11;`
  - `string raw_cost_override_pico_str = 12;` *(canonical `^(0|[1-9][0-9]{0,37})$`, permitted only when `manifest.permissions.allow_authoritative_upstream_cost_override == true`)*

**Host ABI Boundary Normalization (`internal/extension/wasmhost/media_bridge.go` — `0` floats enter `internal/finops`):**

1. **Case A — Guest `abi_version >= "1.1"` (`all bundled v1.0.0 adapters & new SDKs`):**
   - Inspect raw IEEE-754 bits `math.Float64bits(m.AudioInputSeconds)` and `math.Float64bits(m.AudioOutputSeconds)`.
   - If **either** field has `bits != 0` (including `-0.0 = 0x8000000000000000`, `NaN`, `±Inf`, or any positive/negative float), **reject immediately fail-closed** with `ErrDeprecatedFloatMediaUsage` (`CanonicalError: extension_abi_float_prohibited`).
   - Validate `raw_cost_override_pico_str` (if non-empty): requires `manifest.permissions.allow_authoritative_upstream_cost_override == true` (`otherwise 403 unauthorized_cost_override`), `^(0|[1-9][0-9]{0,37})$`, and `<= MaxSingleCallPicos` (`10^18`).
2. **Case B — Legacy Third-Party `.tpkg` with `abi_version == "1.0"`:**
   - Reject `math.IsNaN(sec)`, `math.IsInf(sec, 0)`, `sec < 0.0`, `math.Signbit(sec)` (`-0.0` rejected), or `sec > 86400.0` (`24h` ceiling) with `ErrInvalidLegacyAudioDuration` (`CanonicalError: invalid_legacy_audio_duration`).
   - Reject simultaneous non-zero `audio_input_seconds > 0 && audio_input_millis > 0` (or output) with `ErrAmbiguousDualAudioFields` (`CanonicalError: ambiguous_dual_audio_fields`).
   - Convert `sec > 0` **once at the Host ABI boundary** via canonical decimal formatting `s := strconv.FormatFloat(sec, 'f', 6, 64)` -> exact integer microseconds `us` -> deterministic round-half-to-even `ms` (`with tie us % 1000 == 500 rounding to even ms`, e.g., `1.2355s -> 1,235,500 us -> 1,236 ms`; `1.2345s -> 1,234,500 us -> 1,234 ms`), zero out the float field, emit `DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE` counter + `tanpopo doctor` warning, and pass only integer `NormalizedMediaUsage` into `internal/finops/pricing`.

---

## 3. Zero-Ambient-Authority `wazero v1.11.0` Host ABI `v1.1` & `BlobRef` Streaming (`ADR-CAND-11`)

1. **Exact `13`-Symbol `AllowedWASISymbolsV1_1` + `3`-Symbol `tanpopo_host_v1` Import Allowlists:**
   - At `.tpkg` load/install time, Tanpopo inspects the Wasm module import table and **rejects installation fail-closed (`422 wasm_forbidden_import`)** if any import falls outside:
     - **`wasi_snapshot_preview1` (`13` symbols — `AllowedWASISymbolsV1_1`):**
       1. `args_get` *(no-op -> `ERRNO_SUCCESS`)*
       2. `args_sizes_get` *(`argc = 0, argv_buf_size = 0`)*
       3. `clock_time_get` *(request-anchored monotonic nanoseconds `base + bounded_step`, `0` sub-microsecond timing oracle)*
       4. `environ_get` *(no-op -> `ERRNO_SUCCESS`)*
       5. `environ_sizes_get` *(`environ_count = 0, environ_buf_size = 0`, `0` host env leakage)*
       6. `fd_close` *(`ERRNO_BADF`)*
       7. `fd_fdstat_get` *(char-device flags for `fd ∈ {1, 2}` only; `ERRNO_BADF` otherwise)*
       8. `fd_read` *(`0` bytes `EOF` on `fd == 0`; `ERRNO_BADF` on all other FDs — `0` host filesystem reads)*
       9. `fd_write` *(`<= 4 KiB/call` secret-scrubbed trap diagnostic ring buffer on `fd == 2`, discard on `fd == 1`, `ERRNO_BADF` otherwise)*
       10. `poll_oneoff` *(clock-only deadline-clamped tick required by `Go 1.26 GOOS=wasip1`; immediately rejects any `FD_READ`/`FD_WRITE` subscription with `ERRNO_BADF`)*
       11. `proc_exit` *(aborts current call as `FaultKindTrap` and recycles pooled slot)*
       12. `random_get` *(`<= 4 KiB/call` per-instance request-seeded `ChaCha8` CSPRNG for Go `map` hash-seed init, `0` OS entropy blocking)*
       13. `sched_yield` *(cooperative no-op honoring `WithCloseOnContextDone` preemption)*
     - **`tanpopo_host_v1` (`3` capability symbols):**
       1. `blind_http_egress` *(executes outbound HTTP exclusively via `BlindHostCredentialBroker` + `SSRFGuardDialer` + manifest `allowed_hosts`)*
       2. `blob_read_range(handle_ptr, handle_len, offset_u64, max_bytes_u32, dst_ptr) -> i32` *(reads bounded `<= 64 KiB` windows of staged `BlobRef` handles)*
       3. `emit_diagnostic_metric(code_u32, val_i64)` *(emits sanitized numeric health counters; `0` string/PII channel)*
   - **Unconditionally Prohibited Imports (`0` Ambient Authority):** `path_open`, `fd_prestat_get`, `fd_prestat_dir_name`, `fd_readdir`, `path_create_directory`, `sock_open`, `sock_connect`, `sock_accept`, `sock_recv`, `sock_send`, and Wasm threads/shared-memory.
2. **Required Guest Exports (Persistent WASI Reactor Lifecycle — `ADR-CAND-11 §4.3`):**
   - `_initialize() -> ()` *(WASI reactor init; `_start` command modules rejected for `abi_version == "1.1"`)*
   - `tanpopo_abi_version() -> i32` *(`returns 0x0001_0001`)*
   - `tanpopo_guest_alloc(size: u32) -> u32` and `tanpopo_guest_free(ptr: u32, size: u32) -> ()`
   - `tanpopo_invoke(op_code: u32, req_ptr: u32, req_len: u32) -> u64` *(`packs (resp_ptr << 32) | resp_len`, with error bit signaled per SDK envelope)*
3. **Out-of-Band `BlobRef` (`> 64 KiB`) Multimodal & Batch Payload Contract (`ARCH-017`):**
   - Payloads `> 64 KiB` (images, audio, PDFs, batch `.jsonl`) **never** enter the `<= 16 MiB` Wasm linear memory as contiguous buffers; the Host passes an unforgeable per-call capability handle `blob_ref://<request_id>/<part_index>` and guests stream `<= 64 KiB` slices via `tanpopo_host_v1.blob_read_range`.
4. **`FaultGuard` Preemption, `DRR` Fairness & Circuit Isolation (`NFR-004`, `ARCH-014`):**
   - `wazero.NewRuntimeConfig().WithCloseOnContextDone(true)` enforces hard per-hook deadlines (`1 ms..50 s`) across per-tenant **Deficit Round-Robin (`DRR`)** slot queues; `3` consecutive guest traps/timeouts trip the per-installation circuit breaker without crashing or leaking memory in the Go host process (`verified 19.24 ms spin-loop kill in SPIKE-T03-05`).

---

## 4. Polyglot Guest SDK Profiles (`Go`, `Rust`, Dual-Tier `TypeScript` — `FEAT-102`, `TENS-T03-04`)

| SDK Package | Target Toolchain & Build Flag | Supported `REC-02B-04` Categories | Binary & Latency Envelope (`SPIKE-T03-05`) |
|---|---|---|---|
| **`sdk/rust` (`tanpopo-sdk`)** | `rustc --target wasm32-wasip1 -C opt-level=s` | **All `11` code categories (`#1..#11`)** (`incl. < 1 ms ROUTING_STRATEGY`) | `~14–120 KB` `.wasm`, `~20 us/call` |
| **`sdk/go` (`github.com/nguywnben/tanpopo/sdk/go`)** | Official `Go 1.26+` `GOOS=wasip1 GOARCH=wasm -buildmode=c-shared` (`0` TinyGo requirement) | **All `11` code categories (`#1..#11`)** | `~2.3 MiB` `.wasm`, `~1.74 us/call` |
| **`sdk/ts` Profile A (`TS_AOT`)** | `AssemblyScript`-compatible strict typed subset -> native Wasm | `ROUTING_STRATEGY`, `AUTH_PROVIDER`, `GUARDRAIL_PROCESSOR`, `CONTEXT_TRANSFORMER` | `~35–150 KB` `.wasm`, `< 50 us/call` |
| **`sdk/ts` Profile B (`TS_JS_SNAPSHOT`)** | `QuickJS-ng` pre-initialized Wizer bytecode snapshot inside `.wasm` | `PROVIDER_ADAPTER`, `TOOL_CONNECTOR`, `NOTIFICATION_SINK`, `CATALOG_FEED`, `TELEMETRY_EXPORTER`, `AGENT_MIDDLEWARE` | `~4.0–6.5 MiB` `[HYPOTHESIS]` (`<= 16 MiB` cap preserved; **prohibited** on `< 1 ms` `ROUTING_STRATEGY` per `TENS-T03-04`) |

---

## 5. Canonical `RFC 8785 JCS` File-Tree Merkle `.tpkg` Signing (`ADR-CAND-04`, `FND-003`)

Governed by [`contracts/schemas/tpkg-merkle-manifest-v1.1.schema.json`](./contracts/schemas/tpkg-merkle-manifest-v1.1.schema.json) (`resolving FND-003 / DEF-043 / RR-001`):

1. **Deterministic File Inventory & Pre-Extraction Archive Bomb Fence (`internal/extension/tpkg`):**
   - Single canonical tree collector (`tpkg.CollectCanonicalTree`) shared across `tanpopo plugin pack`, `builtin.NewCatalog`, OCI `1.1` artifact layers, commit-pinned Git trees, and `.tpbundle` couriers (`including plugin.wasm and dist/*.wasm`).
   - Outer `.tpkg` archives use POSIX `.tar.gz` / `.tar.zst` transport streams wrapped in a hard `io.LimitReader` pre-allocation bomb fence (`<= 256` regular files, `total_uncompressed_bytes <= 67,108,864` / `64 MiB`, `0` symlinks/hardlinks/FIFOs/devices, `0` case-colliding sibling paths).
   - Every `MerkleFileEntry.path` MUST match `^(?!\/)(?!.*(?:^|\/)\.\.?(?:\/|$))(?!.*\/\/)[A-Za-z0-9._-]+(\/[A-Za-z0-9._-]+)*$` (unconditionally rejecting leading `/`, empty `//`, `.` segments like `./plugin.wasm` or `a/./b`, and `..` traversal).
   - Text manifests/locales/descriptors (`mode: "TEXT_UTF8_LF"`) strip optional UTF-8 BOM and normalize `\r\n -> \n` before hashing so Windows/macOS/Linux Git checkouts produce **byte-identical** digests; binary `.wasm` files (`mode: "BINARY_VERBATIM"`) hash raw bytes verbatim (`built inside @sha256-pinned reproducible Wasm container`).
2. **Canonical Tree Digest & Domain-Separated `Ed25519` Signature (`manifest.sig.jcs.json`):**
   - `files[]` is sorted bytewise lexicographically by UTF-8 `path`: each entry records `(path, mode, size_bytes, sha256)`.
   - **Canonical Tree Digest (`tree_merkle_sha256`):**
     $$\texttt{tree\_merkle\_sha256} = \text{SHA256}(\texttt{"tanpopo:tpkg-tree:v1\textbackslash x00"} \parallel \text{JCS}(\texttt{unsigned\_manifest\_payload}))$$
     where `unsigned_manifest_payload` is the complete `manifest.sig.jcs.json` object with `tree_merkle_sha256` and `signatures` omitted.
   - **Domain-Separated `Ed25519` Signing Input:**
     $$\texttt{sig\_input} = \texttt{"tanpopo:tpkg-sig:v1\textbackslash x00"} \parallel \text{hex}(\texttt{tree\_merkle\_sha256}) \parallel \texttt{"\textbackslash x00"} \parallel \texttt{role} \parallel \texttt{"\textbackslash x00"} \parallel \texttt{key\_id} \parallel \texttt{"\textbackslash x00"} \parallel \texttt{signed\_at\_utc}$$
     verifiable `100%` offline in air-gapped enclaves with `0` network calls (`GATE-REL-07` production `OFFICIAL_ROOT` signing remains strictly human-gated).
