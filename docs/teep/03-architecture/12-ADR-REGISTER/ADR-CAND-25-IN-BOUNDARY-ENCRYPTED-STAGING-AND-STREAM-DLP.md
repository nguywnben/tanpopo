# ADR-CAND-25 — In-Boundary Chunked `AES-256-GCM` Ephemeral Staging Store & Streaming Pre-Egress DLP Pipeline

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-25` |
| **Upstream Decision ID** | `DEC-CAND-25` *(In-Boundary Tenant-Encrypted Staging & Streaming Inspection Abstraction for `/v1/files`, Batch & Multimodal Assets)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-125`, `FEAT-126`, `FEAT-128`, `FEAT-129` *(plus pre-egress confidentiality enforcement for `FEAT-054`, `FEAT-055`, `FEAT-056`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-007`, `ARCH-008`, `ARCH-009`, `ARCH-014`, `ARCH-017` · `LC-06`, `LC-07`, `LC-08` |
| **Impacted NFRs** | `NFR-001` (Gateway overhead), `NFR-004` (Noisy-neighbor containment), `NFR-012` (Air-gap parity), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `FND-004` (`GuardrailHooks` & `ttl.NewCleaner` runtime wiring), `FND-013` (Multimodal native/unified parity), `COND-PO-01`, `COND-PO-05` |
| **Preserved Business Rules** | `BRULE-009`, `BRULE-010`, `BRULE-016`, `BRULE-026`, `BRULE-027`, `BRULE-044` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]`)
In frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`), `internal/ingress/blob/store.go:31-43,100-120` (`[SOURCE_VERIFIED]`) implements synchronous per-request base64 attachment offloading (`MaxInlineBlobBytes = 64 KiB`, `DefaultMaxBlobBytes = 32 MiB`) by holding raw attachment bytes in an in-memory `HostBlobs map[string][]byte` for the duration of one JSON request so Wasm extensions stay below their `16 MiB` linear memory ceiling (`ARCH-014`). However:
1. **No Multipart or Persistent Staging Store:** RC9 lacks `multipart/form-data` streaming ingress for `/v1/files` (`FEAT-126`), `/v1/batches` JSONL manifests (`FEAT-125`, often `50–512 MiB`), `/v1/audio/transcriptions` (`FEAT-128`), and `/v1/ocr` (`FEAT-129`). Buffering `100` concurrent `100 MiB` uploads in Go heap would consume `10 GiB` RAM and OOM-kill Data-Plane pods (`violating NFR-004`).
2. **Prohibition on Stream-Through / "Upload-Then-Delete" (`BRULE-010`, `BRULE-026`):** Naive reverse-proxy designs stream `multipart/form-data` bytes directly to OpenAI/Anthropic/Vertex `/v1/files` while scanning in parallel — or issue pre-signed cloud bucket URLs and delete offending files asynchronously after scanning. **`BRULE-026` (`P0_SECURITY_INVARIANT`) unconditionally forbids this:** *zero prohibited payload bytes may cross Tanpopo's authorized trust boundary; mandatory confidentiality, secret-leak, PII-redaction/tokenization, and residency gates must complete inside the authorized boundary BEFORE a single byte is transmitted to any external provider (`upload-then-delete is never acceptable`).*

### 1.2 Core Architectural Tension
Tanpopo must inspect multi-megabyte JSONL batch files, PDFs, Office/archive documents, images, and audio uploads **100% inside Tanpopo's trust boundary** with bounded constant RAM (`O(1)` per concurrent upload, outside `16 MiB` Wasm memory `ARCH-014`), encrypt every staged byte at rest under tenant-isolated `Project DEK` keys (`BRULE-010`), prevent `Mode A` local disk exhaustion, and work identically across `Mode A` (zero external daemons) and `Mode C` (stateless multi-pod K8s HA with S3/GCS/OCI/shared storage).

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Extend RC9 In-Memory `HostBlobs` Map to `512 MiB` | Option 2: Direct Upstream Cut-Through Streaming + Post-Upload `DELETE` on Violation | Option 3: Unencrypted Temp Files (`os.CreateTemp`) + Full-File Re-Read Into Wasm DLP | **Option 4 (`PROPOSED`): Chunked `AES-256-GCM` `StagingStore` Port (`64 KiB` AEAD Chunks Under `Project DEK`) + Overlap-Window Streaming Pre-Egress Inspector** |
|---|---|---|---|---|
| **Pre-Egress Confidentiality (`BRULE-010, 026`)** | In-boundary, but crashes pod under concurrency. | **Violates `BRULE-010` & `BRULE-026`:** Leaks secrets/PII to external vendor servers before detection occurs. | Leaves plaintext tenant files on local/shared disk (`violates Project DEK encryption at rest`) and crashes `16 MiB` Wasm arena (`ARCH-014`). | **Zero-Byte Leak Guarantee:** `100%` of MIME, bomb, malware, and `BRULE-026` secret/PII inspection completes before state transitions from `DLP_SCANNING` to `READY`; `QUARANTINED_DLP` transmits `0` external bytes. |
| **Memory & Noisy-Neighbor Isolation (`NFR-004`, `ARCH-017`)** | Fatal OOM (`O(N_uploads * file_size)` heap). | Low RAM, security violation. | Wasm OOM on `> 16 MiB` files. | **`<= 256 KiB` Bounded Host RAM Per Active Stream:** `64 KiB` chunk buffer + `4 KiB` cross-chunk overlap window, pooled & zeroized (`clear(buf)`, `ARCH-007`). |
| **Cryptographic Tenant Isolation (`BRULE-010`)** | Process RAM only; lost on pod restart before `/v1/batches` executes. | Vendor-held storage. | Plaintext temp files risk cross-tenant forensics residue on crash. | **Per-Upload Ephemeral `FileDEK` Wrapped by `Project DEK`:** Every `64 KiB` chunk binds `(org_id, project_id, file_id, chunk_index, is_final)` in `AES-256-GCM` AAD; destroying `FileDEK`/`Project DEK` crypto-shreds staged chunks instantly. |
| **Dual-Mode Portability (`Mode A` vs `Mode C` / Air-Gap)** | Fails both at scale. | N/A. | Local disk breaks multi-pod `Mode C` when `/v1/batches` worker runs on Pod B after upload on Pod A. | **Clean `StagingStore` Port:** Quota-bounded local directory (`0600`, `os.OpenRoot`) in `Mode A`; S3/GCS/Azure/OCI multipart object store or shared PVC in `Mode C` (`0` premature vendor lock). |
| **`CGO_ENABLED=0` & `Apache-2.0` (`NFR-017, 018`)** | Clean. | Clean. | Clean. | **100% `CGO_ENABLED=0` & `Apache-2.0`:** Pure-Go `crypto/aes`, `crypto/cipher`, MIME magic, zip/gzip/PDF structural bounds, and optional `ICAP`/Tier-3 malware sidecar hook. |
| **Disk Exhaustion & Orphan Recovery** | RAM OOM. | Orphans on upstream vendor account. | Unbounded `/tmp` fill wedges SQLite WAL on `Mode A`. | **Hard Quota Backpressure (`413` / `507`) + `ttl.Cleaner` GC:** Per-tenant & global staging byte quotas reserve disk space *before* chunk write, reserving guaranteed free headroom for SQLite WAL. |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **`SPIKE-T03-06` — Multi-Chunk `64 KiB` AEAD Staging, `4 KiB` Cross-Chunk DLP Quarantine, AAD Tamper Rejection & `NewGCMWithRandomNonce` ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md)):**
   - Empirically verified in `SPIKE-T03-06` (`spike06_security_fips_privacy_courier.json`, **`[SIMULATED_IN_PROCESS_PROTOTYPE]`** + **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** for `GOFIPS140=v1.0.0`):
     1. **Zero-Leak Multi-Chunk `64 KiB` + `4 KiB` Overlap Pre-Egress DLP (`BRULE-026`):** Sealing a `150 KiB` (`3`-chunk) payload under `cipher.NewGCMWithRandomNonce` with a secret split directly across the `65,536`-byte chunk `0 -> 1` boundary (`chunked_64kib_random_nonce_4kib_overlap_dlp_block: true`) and single-buffer staged quarantine (`in_boundary_staging_dlp_external_bytes: 0`) blocked egress with **`0` bytes sent upstream**.
     2. **Chunk-Swap & Missing-`:final` Truncation AAD Rejection:** Swapping chunk `0` and chunk `1` (`chunked_64kib_swap_aad_rejected: "cipher: message authentication failed"`) and truncating the terminal `:final` chunk (`chunked_64kib_truncation_aad_rejected: "cipher: message authentication failed"`) failed closed deterministically.
     3. **Cross-Boundary Split-Secret & Multi-Byte UTF-8 Holdback (`BRULE-027`):** Verified `24`-byte rune-safe sliding holdback (`streaming_split_secret_outbound_bytes: 0`, `streaming_utf8_multibyte_split_preserved: true`).
     4. **`GOFIPS140=v1.0.0` `fips140=only` Nonce Constraint (`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`):** Proved caller-supplied `GCM.Seal` IVs fail under `GODEBUG=fips140=only`, whereas **`cipher.NewGCMWithRandomNonce`** passes under both `fips140=on` and `fips140=only`.
     5. **Explicit `[UNVERIFIED]` Boundary:** Live external S3/GCS/OCI multipart object-store staging and `Mode A` disk-full (`ENOSPC` -> `HTTP 507`) OS fault injection remain **`[UNVERIFIED]`** until post-`TEEP-05` integration suites (`specified in TEEP-04`).
2. **Cryptographic Construction Reference (`Primary Standard`):**
   - **Authenticated Chunked Streaming (`NIST SP 800-38D` + STREAM-style AAD Domain Binding, Hoang et al., *CRYPTO 2015*):** Under a fresh per-file `256`-bit `FileDEK` (`<= 8,192` chunks for `512 MiB` max file size — five orders of magnitude below NIST SP 800-38D's $2^{32}$ random-IV limit), sealing each chunk via `cipher.NewGCMWithRandomNonce` while binding `(org_id, project_id, file_id, chunk_index, final_flag)` in `chunk_aad` prevents chunk reordering, duplication, cross-file splice, and silent truncation in `O(1)` memory under **both** `GODEBUG=fips140=on` and `GODEBUG=fips140=only`.

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We select **Option 4**: a unified **`StagingStore` Port + Streaming Pre-Egress Inspection Pipeline** integrated with `blob.Store` (`ARCH-017`) and `LC-07` (`/v1/files` & `/v1/batches` lifecycle).

### 4.1 `LC-07` State Machine & Pre-Egress Trust-Boundary Fence

```mermaid
stateDiagram-v2
    [*] --> UPLOADING_STAGED: Quota Reserved (BRULE-016) + Ephemeral FileDEK Generated
    UPLOADING_STAGED --> DLP_SCANNING: Stream Chunks Sealed (64 KiB AES-256-GCM) +\nInline MIME Magic / Bomb / Overlap-DLP Pipeline Running
    DLP_SCANNING --> QUARANTINED_DLP: Secret / PII / Malware / Archive-Bomb / Uninspectable Binary Violation
    QUARANTINED_DLP --> [*]: Zeroize FileDEK + Unlink Staged Chunks + Redacted Audit Incident\n(0 Bytes Ever Sent Upstream — BRULE-026)
    DLP_SCANNING --> READY: 100% In-Boundary Checks Passed + Content SHA-256 Sealed
    READY --> READY: Consumed by /v1/batches, /v1/responses, /v1/ocr, or Upstream Provider Sync\n(Streamed via blob.Store Reader Outside 16 MiB Wasm RAM)
    READY --> EXPIRING: TTL Reached or DELETE /v1/files/{id} (Subject to Scoped Hold LC-12)
    EXPIRING --> SHREDDED_DELETED: Shred FileDEK + Delete Staged & Upstream Provider Handles
```

### 4.2 Chunked `AES-256-GCM` Envelope Format (`tstage/v1`, `FIPS 140-3` Compatible)
For every uploaded artifact `file_id` (`fil_<26_base32>`):
1. **Key Hierarchy:** Host generates a unique 256-bit CSPRNG `FileDEK`, wrapping `FileDEK` via `cipher.NewGCMWithRandomNonce` under the tenant's `Project DEK` (`project_encryption_keys`, `AAD = "tanpopo:v1:proj:" + org_id + ":" + project_id + ":staged_file_dek:" + file_id`).
2. **Per-Chunk Sealing (`Plaintext Chunk <= 65,536 Bytes` via `cipher.NewGCMWithRandomNonce`):**
   - Each chunk (`<= 8,192` chunks at `512 MiB` hard policy cap, well within NIST SP 800-38D's $2^{32}$ random-IV invocation bound per fresh `FileDEK`) is sealed with **`cipher.NewGCMWithRandomNonce(aesBlock)`** (`compatible with both GODEBUG=fips140=on and strict fips140=only per DOC-05 §3.2`).
   - `chunk_aad = "tanpopo:v1:stage:" + org_id + ":" + project_id + ":" + file_id + ":chunk:" + strconv.FormatUint(chunk_index, 10) + ":final=" + ("1" | "0")` binds exact tenant, file, monotonic sequence, and end-of-stream finality.
   - Each sealed frame writes `[uint32_be(plaintext_len)][12B_module_nonce || ciphertext || 16B_gcm_tag]`.

### 4.3 Five-Stage Streaming Pre-Egress Inspection Pipeline (`<= 256 KiB` RAM)
As plaintext bytes arrive on `POST /v1/files` or inline multimodal/OCR ingress, an `io.TeeReader` pipes chunks simultaneously through the **5-Stage In-Boundary Inspector** and the `AES-256-GCM` chunk sealer:
1. **Stage 1 — True MIME Sniffing & Declared-Purpose Alignment:** Inspects leading `512` magic bytes + structural container headers (`JSONL` line-schema check for `purpose="batch"`, `PNG/JPEG/WebP/WAV/MP3/PDF` magic verification), rejecting extension-spoofed executables (`HTTP 415 unsupported_media_type`).
2. **Stage 2 — Decompression & Structural Bomb Guard:** Enforces bounded compression ratio (`<= 60:1`, matching `bundle.go:49`), max archive entries (`<= 1,000`), max JSONL line length (`<= 1 MiB`), and PDF object-stream inflation bounds in streaming memory without extracting to disk.
3. **Stage 3 — Sliding-Window `BRULE-026` / `BRULE-027` Secret & PII Scanner:** Scans extracted UTF-8 text (`JSONL` prompts, `CSV`/`TXT`/`Markdown`, native `PDF`/`DOCX` text streams) across `64 KiB` windows with a **`4 KiB` carried overlap prefix** so no regex, `CanaryScanner` token, API key, credit card, or SSN pattern can evade detection by straddling chunk boundaries.
   - **Uninspectable Binary Honesty Rule (`BRULE-026`):** When a project/route policy mandates strict content-level PII/secret redaction on opaque raster images, scanned image-only PDFs, or audio uploads, Tanpopo either runs an explicitly configured **in-boundary** Tier-3 local OCR/STT preprocessor *inside* `TB-04` before egress, or **fails closed pre-egress (`HTTP 422 binary_pre_egress_inspection_required`)** — never forwarding uninspected binary bytes to an external cloud provider when policy forbids uninspected egress.
4. **Stage 4 — Optional Malware Scanner Hook (`Tier-3` / `ICAP` / Local Engine):** Streams chunks over loopback/Unix-socket to an optional operator-configured `ICAP` (`RFC 3507`) or OS-isolated Tier-3 scanner (`0` external cloud calls in air-gap `Mode D`).
5. **Stage 5 — Tier-2 Wasm Metadata & Text-Window Hook (`ARCH-014`, `ARCH-017`):** Custom `GUARDRAIL` extensions receive bounded `<= 64 KiB` text windows + `blob_ref://` metadata (`mime_type`, `byte_size`, `sha256`), preserving the `<= 16 MiB` Wasm sandbox ceiling.

### 4.4 Dual-Engine Metadata Schema & `StagingStore` Port

```sql
CREATE TABLE tenant_staged_files (
    id                      VARCHAR(40)  NOT NULL, -- 'fil_<26_base32>'
    org_id                  VARCHAR(40)  NOT NULL,
    project_id              VARCHAR(40)  NOT NULL,
    created_by_vkey_id      VARCHAR(40),
    purpose                 VARCHAR(32)  NOT NULL CHECK (purpose IN ('batch', 'batch_output', 'assistants', 'vision', 'audio', 'ocr', 'eval_cassette')),
    filename_sanitized      VARCHAR(255) NOT NULL,
    detected_mime_type      VARCHAR(128) NOT NULL,
    plaintext_size_bytes    BIGINT       NOT NULL CHECK (plaintext_size_bytes >= 0),
    ciphertext_size_bytes   BIGINT       NOT NULL CHECK (ciphertext_size_bytes >= 0),
    chunk_count             INTEGER      NOT NULL CHECK (chunk_count >= 0),
    plaintext_sha256        CHAR(64),
    aead_suite              VARCHAR(32)  NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE',
    wrapped_file_dek        BLOB         NOT NULL, -- [12B_module_nonce || wrapped_dek || 16B_tag] under Project DEK
    project_dek_generation  BIGINT       NOT NULL,
    staging_backend         VARCHAR(24)  NOT NULL CHECK (staging_backend IN ('LOCAL_QUOTA_FS', 'OBJECT_STORE_S3', 'OBJECT_STORE_GCS', 'OBJECT_STORE_AZURE')),
    staging_object_key      TEXT         NOT NULL,
    dlp_verdict             VARCHAR(32)  NOT NULL CHECK (dlp_verdict IN ('PENDING', 'CLEAN_READY', 'REDACTED_READY', 'QUARANTINED_DLP', 'MALWARE_REJECTED')),
    state                   VARCHAR(24)  NOT NULL
                            CHECK (state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'QUARANTINED_DLP', 'EXPIRING', 'SHREDDED_DELETED')),
    upstream_provider_refs  TEXT         NOT NULL DEFAULT '[]', -- Populated ONLY after state == 'READY' and outbound route dispatches
    expires_at_ms           BIGINT       NOT NULL,
    created_at_ms           BIGINT       NOT NULL,
    updated_at_ms           BIGINT       NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (id),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);

CREATE INDEX idx_staged_files_ttl
    ON tenant_staged_files (state, expires_at_ms)
    WHERE state IN ('UPLOADING_STAGED', 'DLP_SCANNING', 'READY', 'EXPIRING');
```

- **`Mode A` Disk-Safety Guard:** `LocalQuotaStagingStore` confines chunks via `os.OpenRoot` (`preventing symlink traversal`, matching `archive_restore.go:114`) and enforces `min_free_fs_bytes >= max(512 MiB, 10% filesystem)` via `statfs` / Windows `GetDiskFreeSpaceExW` (`pure syscall, CGO_ENABLED=0`) so file uploads can never wedge SQLite WAL commits.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Provably enforces `BRULE-010` and `BRULE-026` (`0` external bytes on violation) while keeping Data-Plane RAM flat (`<= 256 KiB` per active upload) and Wasm modules strictly `<= 16 MiB` (`ARCH-014`).
  - Enables `/v1/batches` (`FEAT-125`) to fan out or translate a single `READY` staged JSONL file across multiple provider dialects (`OpenAI Batch`, `Anthropic Message Batches`, `Bedrock`, or Gateway-managed throttled worker pool for self-hosted `vLLM`) without re-uploading from the client.
- **Explicit Trade-Offs & Residual Risks:**
  - *Store-and-Forward Upload Latency vs Cut-Through:* Completing full in-boundary inspection before external provider upload adds `1` staging pass (`~25–80 ms` for a `10 MiB` file over NVMe/LAN S3 `[HYPOTHESIS]`) compared to unsafe cut-through proxying. This latency is an intentional, non-negotiable consequence of `BRULE-026` (`upload-then-delete prohibited`).
  - *Upstream Provider File Cleanup Best-Effort Retry:* Once a `READY` file is synced to an upstream provider (`upstream_provider_refs`), subsequent TTL expiry (`EXPIRING -> SHREDDED_DELETED`) immediately shreds Tanpopo's local `FileDEK`/chunks and enqueues an idempotent upstream `DELETE /v1/files/{providerFileId}` outbox task (retrying transient upstream `5xx` errors with dead-letter alerting).

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, engineering must **halt and escalate a formal Change Request** if any of the following occur:
1. **Pre-Egress Byte Leakage (`BRULE-026`):** Packet/mock-server capture detects **`>= 1` outbound TCP/HTTP payload byte** sent to an external provider, vector store, or guardrail SaaS for an upload containing a canary secret or disallowed PII pattern.
2. **Boundary-Split Evasion (`BRULE-027`):** Property-based fuzzing placing secrets/PII across arbitrary chunk boundaries (`chunk_size - k .. chunk_size + k`) achieves `> 0` false negatives compared to contiguous in-memory scanning.
3. **Heap / Sandbox Ceiling Breach (`NFR-004`, `ARCH-014`):** `50` concurrent `100 MiB` `/v1/files` uploads (`5 GiB` aggregate ingress) grow Data-Plane resident heap (`RSS`) by `> 64 MiB` (`[HYPOTHESIS]`) or pass `> 64 KiB` inline slices into Wasm linear memory.
4. **`Mode A` SQLite Starvation:** Filling `LocalQuotaStagingStore` to its configured quota causes SQLite WAL transactions (`usage_settlements` or `audit_events`) to fail with `ENOSPC` instead of cleanly shedding uploads with `HTTP 507`/`413`.
