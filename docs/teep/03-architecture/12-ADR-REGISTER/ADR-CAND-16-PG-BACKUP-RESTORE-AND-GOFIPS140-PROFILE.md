# ADR-CAND-16: Dual-Engine Verified Backup/Restore Orchestration & Optional Pure-Go `GOFIPS140=v1.0.0` (`FIPS 140-3`) Build Profile

- **ADR ID:** `ADR-CAND-16`
- **Upstream Decision ID:** `DEC-CAND-16` (`OQ-16` — PostgreSQL Backup/Restore Envelope Verification & Optional `FIPS 140-3` Crypto Build Profile)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-13=A` (`RFC 9180 HPKE` Primary Debug Capture), paired with [`ADR-CAND-27`](./ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) (Out-of-Band Tombstone Witness Replay)
- **Status:** **`PROPOSED — Awaiting Founder & Coordinator Approval at TEEP-03 Architecture Review Gate`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`3` Primary + `3` Crypto/Erasure Companions):** `FEAT-059`, `FEAT-096`, `FEAT-097` *(plus `FEAT-074`, `FEAT-134`, `FEAT-135`)*
- **Architectural Enablers:** `ARCH-010` (`audit_chain_heads` & `audit_partition_seals`), `ARCH-011` (`tanpopo_definer` Envelope Counters), `ARCH-012` (Dual-Engine Operational Parity)
- **Non-Functional Requirements:** `NFR-007` (Erasure Without Chain Corruption), `NFR-011` (`KEK` Retirement Safety), `NFR-012` (Zero-Egress Air-Gap), `NFR-017` (`CGO_ENABLED=0` Cross-OS Parity), `NFR-018` (`Apache-2.0` Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-001`, `FND-004` (`vault/kms` unwired), `FND-007` (`DEF-041` Cold-Backup Exposure), `FND-018` (`RR-015` PG PITR Runbook/Drill, `COND-PO-02`, `COND-PO-05`)
- **Preserved Business Rules:** `BRULE-032`, `BRULE-033`, `BRULE-035` (`[REGULATORY_ASSUMPTION]` & Evidence Honesty), `BRULE-049`, `BRULE-055`, `BRULE-060`
- **Relationship to Historical ADRs:** Extends [`ADR-0001`](../../../architecture/adr/0001-core-runtime-and-modular-monolith.md) (`CGO_ENABLED=0` Go Runtime) and [`ADR-0003`](../../../architecture/adr/0003-dual-mode-persistence-and-cluster-state.md) (`Dual-Mode Persistence`) without modifying historical ADRs.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Regulated Enterprise Gaps

In frozen RC9 (`ac9ae87a`), [`internal/ops/backup/`](../../../../internal/ops/backup/) implements atomic `AES-256-GCM` + `zstd` `.tpop.enc` archive creation and crash-safe staging restore **exclusively for SQLite (`Mode A`)**, while [`internal/admin/http/ops_lifecycle.go`](../../../../internal/admin/http/ops_lifecycle.go) (`line 163`) explicitly reports `backup_supported: false` whenever `storage_engine == "postgres"` (`[SOURCE_VERIFIED]`). Two major `SCEN-E` enterprise gaps must be resolved simultaneously:

1. **PostgreSQL `16` Backup Orchestration, Envelope Verification & Isolated Restore Drills (`FEAT-096`, `RR-015`, `BRULE-055`):**
   - Enterprise `Mode C` deployments rely on physical PITR (`pgBackRest`, `WAL-G`, `CloudNativePG`, AWS RDS / GCP CloudSQL / Azure PITR) or logical dumps, yet standard database backup tools verify **block checksums only** — they cannot verify whether `org_encryption_keys` and `project_encryption_keys` still unwrap under active KMS/Vault `KEK`s (`FND-001`), whether `audit_events` hash chains are intact (`NFR-007`), whether `budget_ledgers` match `usage_settlements`, or whether restoring a `T - 2h` PITR snapshot resurrects a tenant/subject crypto-shredded at `T - 30m` (`FND-007`, `BRULE-033`, `BRULE-055`)!
2. **Optional `FIPS 140-3` Cryptographic Build Profile Under `CGO_ENABLED=0` (`FEAT-097`, `NFR-017`):**
   - Public-sector, defense, healthcare, and financial enterprises require an optional `FIPS 140-3` validated cryptographic module profile (`[REGULATORY_ASSUMPTION]` per customer compliance scope, `BRULE-035`). Historically, Go FIPS builds required `GOEXPERIMENT=boringcrypto` (`CGO_ENABLED=1`, Linux-only), which directly violates `CONSTRAINTS.md` (`CGO_ENABLED=0`) and breaks macOS/Windows parity (`NFR-017`). Furthermore, Go's pure-Go `GOFIPS140` module imposes strict runtime algorithm and nonce-generation rules on `AES-GCM`, `HPKE`, and `Ed25519`/`X25519` that had to be empirically spiked (`SPIKE-T03-06`).

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Retain SQLite-Only `.tpop.enc` + Manual `pg_dump` Docs + CGo `boringcrypto` | Option B: Custom In-Binary PostgreSQL Block/WAL Engine + Strict `GODEBUG=fips140=only` | Option C: Logical `pg_dump` Wrapper Only + Third-Party OpenSSL Dynamic Shim | Option D (`PROPOSED`): Dual-Engine Orchestrator (`SQLite .tpop.enc` + Pluggable `PG16` Provider Hooks + `verify-pg` + Ephemeral Drill Runner + `ADR-CAND-27` Witness Replay) + `CGO_ENABLED=0 GOFIPS140=v1.0.0` (`fips140=on`) |
|---|---|---|---|---|
| **Cryptographic, Audit & Erasure Restore Safety (`BRULE-055`)** | **Fails PG16:** unverified KEKs, unverified chains, PITR resurrects shredded orgs | High if custom WAL works; **`fips140=only` breaks existing `GCM.Seal` & `X25519`** | Slow `RTO`/`RPO` on `100+ GB` PG clusters | **Complete:** verifies KEK/DEK unwrap, JCS audit seals, ledger conservation, & replays `ADR-CAND-27` tombstones pre-`/readyz` |
| **`CGO_ENABLED=0` & Cross-OS (`Linux/macOS/Windows`, `NFR-017`)** | **Fails (`boringcrypto` requires `CGO_ENABLED=1` & Linux)** | Pass on `CGO_ENABLED=0`, fails `fips140=only` runtime panics | **Fails (`dlopen` / CGo OpenSSL shim)** | **Pass (`100%` `CGO_ENABLED=0` static pure-Go binary across Linux, macOS, & Windows; CMVP `#5247`)** |
| **Managed Cloud PG (`RDS`/`CNPG`) & Air-Gap (`NFR-012`)** | Manual only | Fails on RDS (no raw PGDATA filesystem access) | Works on small DBs only | **Works across `pgBackRest`/`WAL-G`, `CNPG`/`RDS` hooks, logical PG archives, & air-gap S3/local sinks** |
| **`Apache-2.0` & Dependency Hygiene (`NFR-018`)** | Adds C toolchain | High maintenance debt | External OpenSSL packaging risk | **`100%` Go stdlib (`crypto/fips140`, `crypto/hpke`, `crypto/tls`, `crypto/cipher`)** |
| **Verdict** | **Rejected** | **Rejected** | **Rejected** | **Recommended (`PROPOSED`)** |

### 2.2 Detailed Evaluation of Options

1. **Option A — Keep SQLite-Only Backup & Use Linux CGo `boringcrypto`:** Fails `FEAT-096` (`PG16` backup/restore verification), fails `BRULE-055` (`non-resurrection`), and violates `CONSTRAINTS.md` (`CGO_ENABLED=0`).
2. **Option B — Build Custom PG Block/WAL Copier & Enforce `GODEBUG=fips140=only`:** Managed PostgreSQL services (RDS, CloudSQL, Azure) never expose raw PGDATA block files to gateway pods, and `SPIKE-T03-06` proved that `fips140=only` hard-rejects caller-nonce `gcm.Seal` (breaking decryption/compatibility flows if not migrated carefully) and rejects `X25519` key exchange.
3. **Option C — Logical `pg_dump` Only + OpenSSL Shim:** Cannot meet `< 5 min PITR RPO` `[HYPOTHESIS]` on high-throughput multi-tenant clusters and introduces native C library supply-chain fragility.
4. **Option D (`PROPOSED`) — Pluggable Dual-Engine Verified Backup/Drill Pipeline + `CGO_ENABLED=0 GOFIPS140=v1.0.0` (`GODEBUG=fips140=on`) with `NewGCMWithRandomNonce` & `P-256`/`ML-KEM-768+P-256` HPKE:** Leverages battle-tested PG PITR transports for byte movement while making **Tanpopo itself** the cryptographic, financial, audit-chain, and tombstone-replay verifier — and ships a `100%` pure-Go `CGO_ENABLED=0` FIPS 140-3 build profile verified in `SPIKE-T03-06`.

---

## 3. Empirical Spike & Primary-Source Evidence (`SPIKE-T03-06`)

In [`SPIKE-T03-06`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-06-FIPS140-HPKE-STREAM-DLP-LEGAL-HOLD.md) (`[RUNTIME_VERIFIED_SCOPED]`), we compiled and executed cryptographic suites under Go `1.26` with **`CGO_ENABLED=0 GOFIPS140=v1.0.0`** (Go Cryptographic Module `v1.0.0`, NIST CMVP Certificate `#5247` `[VENDOR_CLAIM]` / `[REGULATORY_ASSUMPTION]`) comparing `GODEBUG=fips140=on` vs `GODEBUG=fips140=only`:

| Cryptographic Primitive (`CGO_ENABLED=0 GOFIPS140=v1.0.0`) | `GODEBUG=fips140=on` Result (`[RUNTIME_VERIFIED_SCOPED]`) | `GODEBUG=fips140=only` Result (`[RUNTIME_VERIFIED_SCOPED]`) | Architectural Consequence in `ADR-CAND-16` |
|---|---|---|---|
| **`AES-256-GCM` via `cipher.NewGCMWithRandomNonce`** | **PASS** (Module-internal SP 800-38D DRBG nonce) | **PASS** | **Adopt `cipher.NewGCMWithRandomNonce` for all Vault KEK/DEK/Secret/Backup `v2` seals!** |
| **`AES-256-GCM` via `cipher.NewGCM` + Caller `nonce` `Seal`** | Works (outside strict service indicator) | **REJECTED (`crypto/cipher: use of GCM with arbitrary IVs is not allowed in FIPS 140-only mode`)** | Migrating to `NewGCMWithRandomNonce` makes all new Vault seals `100%` FIPS-service-approved while keeping `gcm.Open` backward-compatible with RC9 rows! |
| **`ECDSA P-256` (`SHA-256`) & `Ed25519` (`FIPS 186-5`)** | **PASS (`100%` inside FIPS module)** | **PASS (`100%` inside FIPS module)** | JCS audit chains, `.tpkg` Merkle signatures (`ADR-CAND-04`), & OIDC/JWT `ES256`/`EdDSA` are natively FIPS-approved! |
| **`X25519` ECDH / `HPKE DHKEM(X25519)`** | Allowed as non-FIPS fallback | **REJECTED (`X25519` is not FIPS-approved)** | **`FEAT-134` HPKE debug capsules MUST disable `X25519` under FIPS profile in favor of `P-256` / `ML-KEM-768+P-256`!** |
| **Stdlib `crypto/hpke` (`P-256` & `ML-KEM-768 + P-256` + `HKDF-SHA256` + `AES-256-GCM`)** | **PASS (`CMVP #5247` production mode)** | **REJECTED (`ERR: crypto/cipher: use of GCM with arbitrary IVs is not allowed in FIPS 140-only mode, use NewGCMWithRandomNonce` — RFC 9180 XORs sequence counters into IVs)** | **Use `GODEBUG=fips140=on` + stdlib `crypto/hpke` for standard `tanpopo-fips` builds; fall back to `ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce` envelope if strict `fips140=only` is enabled!** |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Unified Dual-Engine Backup & Retention Orchestration (`FEAT-096`)

1. **Scheduled Backup Policy Engine (`backup_schedules` & `backup_runs`):**
   - Configurable via Console (`Operations -> Backups & DR`), Admin API, CLI, and GitOps: `cron_expr`, `retention_count` / `retention_days`, target sink (`LOCAL_DIR`, `S3_COMPATIBLE` via `SSRFGuard` + `BlindHostCredentialBroker`, or `EXTERNAL_PG_PROVIDER_HOOK`), and `auto_verify_after_backup = true`.
2. **Engine-Specific Capture Adapters + Unified Sidecar Manifest (`backup-manifest.jcs.json`):**
   - **`Mode A` (`SQLite`):** Uses `VACUUM INTO` / online WAL-consistent snapshot -> `zstd` -> `AES-256-GCM` (`cipher.NewGCMWithRandomNonce` wrapped under Backup/Master `KEK`) producing `.tpop.enc` + signed `backup-manifest.jcs.json`.
   - **`Mode C` (`PostgreSQL 16`):** Supports two modes:
     1. **Enterprise Physical PITR Adapter (`RECOMMENDED` for production HA):** Coordinates with `pgBackRest`, `WAL-G`, `CloudNativePG` `Backup` CRD, or cloud snapshot webhook (`recording exact LSN / recovery target timestamp`), and writes a signed `backup-manifest.jcs.json` capturing active `kek_id` fingerprints (`0` secret material), `audit_chain_heads` snapshot digests, `budget_ledgers` conservation hash, and latest `ADR-CAND-27` Tombstone Witness sequence watermark!
     2. **Built-In Encrypted Logical PG Snapshot (`tanpopo backup create --engine=pg-logical`):** Streams consistent `REPEATABLE READ` table snapshots (`COPY ... TO STDOUT BINARY`) into a multi-stream encrypted `.tpop-pg.enc` archive for small/mid-sized self-hosted PostgreSQL deployments without `pgBackRest`.

### 4.2 `tanpopo backup verify-pg` & Automated Isolated Restore-Drill Runner (`BRULE-055`)

`tanpopo backup verify-pg --dsn <readonly_or_ephemeral_dsn> --manifest <path>` and scheduled `tanpopo backup drill` execute strictly against **ephemeral isolated targets** (never mutating live production clusters) across `5` mandatory gates:

1. **Gate 1 — Vault Envelope Unwrap Integrity (`FND-001` / `FEAT-059`):** Iterates through `vault_kek_registry`, `org_encryption_keys`, `project_encryption_keys`, and sampled `secret_credentials` using `tanpopo_definer` read-only cursors + external KMS (`AWS KMS`, `GCP KMS`, `Azure Key Vault`, `HashiCorp Vault Transit`, `PKCS#11` wired per `FND-004`), verifying `100%` AEAD tag authentication and immediately zeroizing unwrapped `DEK` buffers in RAM (`0` plaintext written anywhere).
2. **Gate 2 — Tamper-Evident Audit Chain Continuity (`NFR-007`):** Runs `VerifyAuditChain` across `audit_partition_seals` and active `audit_events` partitions (`SYSTEM` + all non-shredded orgs), failing on any `1`-bit JCS or hash-link discrepancy.
3. **Gate 3 — Financial Ledger Conservation (`ADR-CAND-08`):** Verifies `SUM(usage_settlements)` == `budget_ledgers` / `usage_rollups` watermarks within active half-open periods.
4. **Gate 4 — Mandatory Pre-Readiness Tombstone Witness Replay (`ADR-CAND-27`, `BRULE-033`, `BRULE-055`):**
   - Before any restored SQLite or PostgreSQL instance can pass `CheckServingReady()` (`/readyz`), the startup boot sequence **unconditionally fetches and replays** the durable out-of-band Tombstone Witness Journal (`ADR-CAND-27`), re-shredding any tenant `DEK`, subject pseudonym salt (`psu_*`), or revoked `VirtualKey`/`PAT`/`SAK`/`KEK` whose destruction occurred *after* the backup's recovery timestamp (`LSN`). **Zero `--skip-tombstones` or break-glass resurrection flag exists anywhere in code or CLI.**
5. **Gate 5 — Signed Observed `RPO`/`RTO` Drill Receipt:** Emits an Ed25519/JCS-signed `restore-drill-receipt.jcs.json` recording `observed_rpo_ms` (`now - backup_recovery_point_ms`), `observed_rto_ms` (`drill_start -> /readyz 200`), and `5/5` gate verdicts (`surfaced in Console Operations & Compliance Evidence Packs FEAT-072`, `BRULE-035`).

### 4.3 Optional Pure-Go `FIPS 140-3` Build & Runtime Profile (`FEAT-097`)

1. **Build Target (`Makefile` & Release Matrix):**
   - Standard build: `CGO_ENABLED=0 go build ./cmd/tanpopo` (`supports X25519, ChaCha20-Poly1305, AES-GCM, Ed25519, ML-KEM`).
   - Regulated FIPS build (`tanpopo-fips`): **`CGO_ENABLED=0 GOFIPS140=v1.0.0 go build -tags=tanpopo_fips ./cmd/tanpopo`** embedding default **`GODEBUG=fips140=on`** (`CMVP #5247` production mode), cross-compiled cleanly for `linux/{amd64,arm64}`, `darwin/{amd64,arm64}`, and `windows/amd64` (`NFR-017`).
2. **Cryptographic Suite Alignment Across Subsystems:**
   - **Vault & Backup AEAD (`internal/security/vault`, `internal/ops/backup`):** Envelope version `v2` uses `aes.NewCipher(key)` + **`cipher.NewGCMWithRandomNonce(block)`** (`12`-byte module-generated nonce prepended to ciphertext, full canonical AAD preserved from `envelope.go:56-102`). Envelope `v1` reader remains supported under `fips140=on` for seamless RC9 upgrade + background `rewrap` to `v2`.
   - **`FEAT-134` Recipient-Key Debug Capsules & Matter Custody (`ADR-CAND-24`):** Under standard `tanpopo-fips` (`GODEBUG=fips140=on`), capsules use stdlib `RFC 9180` `crypto/hpke` with **`DHKEM(P-256, HKDF-SHA256)` (`0x0010`) or hybrid `MLKEM768-P256`, `HKDF-SHA256` (`0x0001`), and `AES-256-GCM` (`0x0002`)** (`X25519` disabled). Because RFC 9180's deterministic XOR sequence-nonce construction is rejected if an operator manually forces `GODEBUG=fips140=only`, Tanpopo provides an explicit **`ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce`** one-shot envelope suite (`tanpopo.capsule.fips-only.v1`) when `fips140=only` enforcement is detected.
   - **TLS (`Ingress` & `SSRFGuard` Outbound):** Restricts cipher suites and curves in FIPS mode to `TLS 1.3` (`TLS_AES_256_GCM_SHA384`, `TLS_AES_128_GCM_SHA256`) / `TLS 1.2` ECDHE-ECDSA/RSA-AES-GCM with `CurveP256`, `CurveP384`, and post-quantum hybrid `SecP256r1MLKEM768` (`disabling X25519MLKEM768 whenever strict fips140=only enforcement is active`).
   - **Epistemic Honesty (`BRULE-035`):** Console (`Operations -> Security & Crypto Posture`), `tanpopo version --json`, and `tanpopo doctor` display exact `crypto/fips140.Enabled()`, `GOFIPS140=v1.0.0` (`CMVP #5247`), and active `fips140=on|only` mode with an explicit `[REGULATORY_ASSUMPTION]` notice clarifying cryptographic module validation vs customer host OS / KMS boundary responsibilities.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Architecturally addresses `RR-015` and `FND-004` (`vault/kms`) across both SQLite and PostgreSQL `16` with cryptographic proof of unwrappability, audit-chain integrity, financial conservation, and `0`-resurrection tombstone enforcement (`BRULE-055`; `RR-015` and `FND-004` remain open pending `TEEP-04+` runtime certification).
- Delivers an optional `FIPS 140-3` build target (`tanpopo-fips`) across Linux, macOS, and Windows **with `CGO_ENABLED=0`** (`0` OpenSSL/BoringCrypto CGo lock-in).

### 5.2 Trade-Offs & Residual Risks
- **Strict `fips140=only` Override Caveat (`SPIKE-T03-06`):** `GODEBUG=fips140=on` is the canonical supported FIPS production mode (`CMVP #5247`). If an operator overrides runtime env to `GODEBUG=fips140=only`, stdlib `RFC 9180` `crypto/hpke` (`deterministic XOR IV`), upstream servers offering only `ChaCha20-Poly1305` / `X25519`, and un-rewrapped RC9 `v1` Vault rows are rejected by Go's strict `fips140=only` gate — requiring `tanpopo vault rewrap` to `v2` and automatic selection of the `ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce` capsule profile (`caught pre-switch by tanpopo doctor --check-fips-readiness`).
- **External Tombstone Witness Availability on Restore (`ADR-CAND-27`):** In `Mode C` regulated deployments configured with `tombstone_witness_mode = REQUIRED`, restoring a PostgreSQL backup while the Tombstone Witness store is unreachable intentionally holds `/readyz` closed (`503 tombstone_witness_unreachable`) rather than risking post-erasure data resurrection (`BRULE-055`).

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur in `TEEP-04+`:

1. **Post-Erasure PITR Resurrection (`BRULE-033`, `055`):** Restoring a pre-shred SQLite `.tpop.enc` or PostgreSQL `16` PITR backup in E2E drill testing permits *any* request, admin read, or CLI command to access an organization, subject salt, or credential recorded in the `ADR-CAND-27` Tombstone Witness Journal.
2. **Silent Corrupted Backup Pass:** Injecting a `1`-bit flip into a wrapped `org_encryption_keys` ciphertext, an `audit_events` hash, or a `budget_ledgers` balance fails to return a non-zero exit code / failed drill receipt in `tanpopo backup verify-pg`.
3. **`GOFIPS140` Cross-OS Build or Runtime Regression (`NFR-017`):** Building `CGO_ENABLED=0 GOFIPS140=v1.0.0` fails on any of `linux/{amd64,arm64}`, `darwin/{amd64,arm64}`, or `windows/amd64`, or running the full Vault `v2` + TLS + `HPKE(P-256 / ML-KEM-768+P-256)` + `Ed25519` E2E suite under `GOFIPS140=v1.0.0` (`GODEBUG=fips140=on`) — or the `ECDH(P-256)+NewGCMWithRandomNonce` + Vault `v2` suite under `GODEBUG=fips140=only` — triggers any runtime panic or cryptographic failure.
