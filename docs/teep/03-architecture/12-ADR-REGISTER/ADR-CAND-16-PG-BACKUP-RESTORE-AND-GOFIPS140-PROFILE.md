# ADR-CAND-16: Dual-Engine Verified Backup/Restore Orchestration & Optional Pure-Go `GOFIPS140=v1.0.0` (`FIPS 140-3`) Build Profile

- **ADR ID:** `ADR-CAND-16`
- **Upstream Decision ID:** `DEC-CAND-16` (`OQ-16` — PostgreSQL Backup/Restore Envelope Verification & Optional `FIPS 140-3` Crypto Build Profile)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-13=A` (`RFC 9180 HPKE` Primary Debug Capture), paired with [`ADR-CAND-27`](./ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) (Hardened Out-of-Band Tombstone Witness & `WitnessTipAnchor` Replay)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`3` Primary + `3` Crypto/Erasure Companions):** `FEAT-059`, `FEAT-096`, `FEAT-097` *(plus `FEAT-074`, `FEAT-134`, `FEAT-135`)*
- **Architectural Enablers:** `ARCH-010` (`audit_chain_heads` & `audit_partition_seals`), `ARCH-011` (`tanpopo_definer` Envelope Counters), `ARCH-012` (Dual-Engine Operational Parity)
- **Non-Functional Requirements:** `NFR-007` (Erasure Without Chain Corruption), `NFR-011` (`KEK` Retirement Safety), `NFR-012` (Zero-Egress Air-Gap & Enclave DR Honesty), `NFR-017` (`CGO_ENABLED=0` Cross-OS Parity), `NFR-018` (`Apache-2.0` Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-001`, `FND-004` (`vault/kms` unwired), `FND-007` (`DEF-041` Cold-Backup Exposure), `FND-018` (`RR-015` PG PITR Runbook/Drill, `COND-PO-02`, `COND-PO-05`) *(all remain open pending post-gate implementation and runtime verification per `BRULE-060`)*
- **Preserved Business Rules:** `BRULE-032`, `BRULE-033`, `BRULE-035` (`[REGULATORY_ASSUMPTION]` & Evidence Honesty), `BRULE-049`, `BRULE-055`, `BRULE-060`
- **Phase Boundary:** Detailed `.tpop-pg.enc` & `backup-manifest.jcs.json` schemas, CLI flags, and `tanpopo-fips` build specifications belong to **`TEEP-04`** (detailed specification engineering); implementation wave sequencing and `TP-IMP-*` work-unit decomposition belong exclusively to **`TEEP-05`**.
- **Relationship to Historical ADRs:** Extends [`ADR-0001`](../../../architecture/adr/0001-core-runtime-and-modular-monolith.md) (`CGO_ENABLED=0` Go Runtime) and [`ADR-0003`](../../../architecture/adr/0003-dual-mode-persistence-and-cluster-state.md) (`Dual-Mode Persistence`) without modifying historical ADRs.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Regulated Enterprise Gaps

In frozen RC9 (`ac9ae87a`), [`internal/ops/backup/`](../../../../internal/ops/backup/) implements atomic `AES-256-GCM` + `zstd` `.tpop.enc` archive creation and crash-safe staging restore **exclusively for SQLite (`Mode A`)**, while [`internal/admin/http/ops_lifecycle.go`](../../../../internal/admin/http/ops_lifecycle.go) (`line 163`) explicitly reports `backup_supported: false` whenever `storage_engine == "postgres"` (`[SOURCE_VERIFIED]`). Two major `SCEN-E` enterprise gaps — plus second-order witness rollback and deployment-boundary realities (`ADR-CAND-27`) — must be resolved simultaneously:

1. **PostgreSQL `16` Backup Orchestration, Envelope Verification, Anti-Rollback Restore Gate & Isolated Drills (`FEAT-096`, `RR-015`, `BRULE-055`):**
   - Enterprise `Mode C` deployments rely on physical PITR (`pgBackRest`, `WAL-G`, `CloudNativePG`, AWS RDS / GCP CloudSQL / Azure PITR) or logical dumps, yet standard database backup tools verify **block checksums only** — they cannot verify whether `org_encryption_keys` and `project_encryption_keys` still unwrap under active KMS/Vault `KEK`s (`FND-001`), whether `audit_events` hash chains are intact (`NFR-007`), whether `budget_ledgers` match `usage_settlements` (`ADR-CAND-08` / `ADR-CAND-22`), or whether restoring a `T - 24h` PITR snapshot resurrects a tenant/subject/credential shredded at `T - 1h` — **including when an attacker or VM/snapshot revert presents a cryptographically valid-but-stale prefix of the tombstone log, deletes the freshness anchor, introduces a journal gap/fork, rotates keys, or crashes a pod between external witness write and DB commit (`ADR-CAND-27`)**!
2. **Optional `FIPS 140-3` Cryptographic Build Profile Under `CGO_ENABLED=0` (`FEAT-097`, `NFR-017`):**
   - Public-sector, defense, healthcare, and financial enterprises require an optional `FIPS 140-3` validated cryptographic module profile (`[REGULATORY_ASSUMPTION]` per customer compliance scope, `BRULE-035`). Historically, Go FIPS builds required `GOEXPERIMENT=boringcrypto` (`CGO_ENABLED=1`, Linux-only), violating `CONSTRAINTS.md` (`CGO_ENABLED=0`) and breaking macOS/Windows parity (`NFR-017`). Go's pure-Go `GOFIPS140=v1.0.0` module imposes strict runtime algorithm and nonce-generation rules on `AES-GCM`, `HPKE`, and `Ed25519`/`X25519` verified empirically on Linux in `SPIKE-T03-06`.

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Retain SQLite-Only `.tpop.enc` + Manual `pg_dump` Docs + CGo `boringcrypto` | Option B: Custom In-Binary PostgreSQL Block/WAL Engine + Strict `GODEBUG=fips140=only` | Option C: Logical `pg_dump` Wrapper Only + Third-Party OpenSSL Dynamic Shim | Option D (`PROPOSED`): Dual-Engine Orchestrator (`SQLite .tpop.enc` + Pluggable `PG16` Provider Hooks + `verify-pg` + Isolated Drill Runner + Hardened `ADR-CAND-27` `WitnessTipAnchor` Replay) + `CGO_ENABLED=0 GOFIPS140=v1.0.0` (`fips140=on`) |
|---|---|---|---|---|
| **Cryptographic, Audit & Anti-Rollback Restore Safety (`BRULE-055`)** | **Fails PG16:** unverified KEKs, unverified chains, PITR resurrects shredded orgs | High if custom WAL works; **`fips140=only` breaks RC9 `GCM.Seal` & `X25519`** | Slow `RTO`/`RPO` on `100+ GB` PG clusters | **Complete & Fail-Closed:** verifies KEK/DEK unwrap, JCS audit seals, `128`-bit ledger conservation, & `ADR-CAND-27` `WitnessTipAnchor` freshness/gap/fork/key-lineage before `/readyz` |
| **`CGO_ENABLED=0` & Cross-OS (`Linux/macOS/Windows`, `NFR-017`)** | **Fails (`boringcrypto` requires `CGO_ENABLED=1` & Linux)** | Pass on `CGO_ENABLED=0`, fails `fips140=only` runtime panics | **Fails (`dlopen` / CGo OpenSSL shim)** | **Pass (`CGO_ENABLED=0` pure-Go stdlib; Linux runtime-verified in `SPIKE-T03-06`, native macOS/Windows FIPS runtime execution marked `[UNVERIFIED]` until CI runner matrix)** |
| **Managed Cloud PG (`RDS`/`CNPG`), Standalone (`Mode A`) & Air-Gap (`Mode D`)** | Manual only | Fails on RDS (no raw PGDATA access) | Works on small DBs only | **Works across `pgBackRest`/`WAL-G`, `CNPG`/`RDS` hooks, `.tpop-pg.enc`, & air-gap sinks with explicit `Mode A/D` physical boundary disclosure** |
| **`Apache-2.0` & Dependency Hygiene (`NFR-018`)** | Adds C toolchain | High maintenance debt | External OpenSSL packaging risk | **`100%` Go stdlib (`crypto/fips140`, `crypto/hpke`, `crypto/tls`, `crypto/cipher`)** |
| **Verdict** | **Rejected** | **Rejected** | **Rejected** | **Recommended (`PROPOSED`)** |

---

## 3. Empirical Spike Evidence & Explicit Evidence Boundaries (`SPIKE-T03-06`)

In [`SPIKE-T03-06`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-06-FIPS140-HPKE-STREAM-DLP-LEGAL-HOLD.md) (`artifacts/spike06_security_fips_privacy_courier.json`), we compiled and executed subprocess cryptographic probes on Linux (`Ubuntu 24.04 x86_64`, Go `1.26.0`) with **`CGO_ENABLED=0 GOFIPS140=v1.0.0`** (Go Cryptographic Module `v1.0.0`, NIST CMVP Certificate `#5247` `[VENDOR_CLAIM]` / `[REGULATORY_ASSUMPTION]`) comparing `GODEBUG=fips140=on` vs `GODEBUG=fips140=only`, alongside in-process prototype verification of hardened witness restore gating:

| Cryptographic / Restore Verification Probe (`SPIKE-T03-06`) | Observed Result | Epistemic Classification |
|---|---|---|
| **`AES-256-GCM` via `cipher.NewGCMWithRandomNonce` (`fips140=on` & `fips140=only`)** | **`OK` / `OK`** (`module-internal SP 800-38D DRBG nonce`) | **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** *(native macOS/Windows execution `[UNVERIFIED]` in `TEEP-03`)* |
| **`AES-256-GCM` via `cipher.NewGCM` + Caller IV (`fips140=on` vs `fips140=only`)** | `OK` under `fips140=on`; **`ERR` under `fips140=only` (`arbitrary IVs not allowed`)** | **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** |
| **`Ed25519` (`FIPS 186-5`) Sign/Verify (`fips140=on` & `fips140=only`)** | **`OK` / `OK`** | **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** |
| **`X25519` ECDH / `HPKE DHKEM(X25519)` (`fips140=only`)** | **`ERR: crypto/ecdh: use of X25519 is not allowed in FIPS 140-only mode`** | **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** |
| **Stdlib `crypto/hpke` (`P-256` & `ML-KEM-768+P-256`) (`fips140=on` vs `fips140=only`)** | **`OK` under `fips140=on`**; `ERR` under `fips140=only` (`RFC 9180 XOR sequence IV`) | **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** |
| **Hardened Witness Anti-Rollback / Missing-Anchor / Gap / Fork / Key-Rotation / Crash Replay** | **`5/5` adversarial rollbacks/corruptions rejected; co-signed rotation + crash replay `0` resurrection** | **`[SIMULATED_IN_PROCESS_PROTOTYPE]`** *(live cloud PITR + S3 Object-Lock drill `[UNVERIFIED]` in `TEEP-03`)* |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Unified Dual-Engine Backup Manifest & Witness Watermark Pinning (`FEAT-096`)

1. **Scheduled Backup Policy Engine (`tanpopo.backup_schedules` & `tanpopo.backup_runs`):**
   - Configurable via Console (`Operations -> Backups & DR`), Admin API, CLI, and GitOps: `cron_expr`, `retention_count` / `retention_days`, target sink (`LOCAL_DIR`, `S3_COMPATIBLE` via `SSRFGuard` + `BlindHostCredentialBroker`, or `EXTERNAL_PG_PROVIDER_HOOK`), and `auto_verify_after_backup = true`.
2. **Engine Capture Adapters + Signed `backup-manifest.jcs.json`:**
   - **`Mode A` (`SQLite`):** `VACUUM INTO` / WAL-consistent snapshot -> `zstd` -> `AES-256-GCM` (`cipher.NewGCMWithRandomNonce` wrapped under Backup/Master `KEK`) producing `.tpop.enc` + Ed25519-signed `backup-manifest.jcs.json`.
   - **`Mode C` (`PostgreSQL 16`):**
     1. **Enterprise Physical PITR Adapter (`RECOMMENDED` for production HA):** Coordinates with `pgBackRest`, `WAL-G`, `CloudNativePG` `Backup` CRD, or cloud snapshot webhook (`recording exact LSN / recovery target timestamp`).
     2. **Built-In Encrypted Logical PG Snapshot (`tanpopo backup create --engine=pg-logical`):** Streams consistent `REPEATABLE READ` table snapshots (`COPY tanpopo.<tbl> TO STDOUT BINARY`) into a multi-stream `cipher.NewGCMWithRandomNonce` `.tpop-pg.enc` archive for small/mid-sized self-hosted PostgreSQL deployments.
   - **Mandatory Anti-Rollback Watermarks Inside Every `backup-manifest.jcs.json`:**
     - Active `kek_id` fingerprints (`0` secret material) + `tanpopo.backup_envelope_manifests` registration (`counted by tanpopo_count_kek_dependents in ADR-CAND-12 so an active backup's KEK is never prematurely retired!`);
     - `audit_chain_heads` & `audit_partition_seals` digest snapshot;
     - `128`-bit `budget_ledgers` conservation digest (`including NegativeCarryover & QuarantinedUncertainMicros per ADR-CAND-08 / ADR-CAND-22`);
     - **`witness_seq_watermark`, `witness_head_sha256`, and `active_witness_ed25519_pubkey_sha256` (`ADR-CAND-27`)** — establishing a cryptographic floor so even a backup manifest itself pins the minimum witness sequence and signing-key lineage known at backup creation time!

### 4.2 `tanpopo backup verify-pg` & `5`-Gate Fail-Closed Restore / Drill Pipeline (`BRULE-055`)

`tanpopo backup verify-pg --dsn <ephemeral_or_readonly_dsn> --manifest <path>` and scheduled `tanpopo backup drill` execute strictly against **ephemeral isolated targets** (never mutating live production clusters), and **every production restore (`SQLite` or `PG16`)** runs Gates `1..4` inside an isolated staging phase **before** `CheckServingReady()` (`/readyz`) can return `200 OK`:

1. **Gate 1 — Vault Envelope Unwrap Integrity (`FND-001` / `FEAT-059`):** Verifies `100%` AEAD tag authentication across `tanpopo.vault_kek_registry`, `tanpopo.org_encryption_keys`, `tanpopo.project_encryption_keys`, and sampled `tanpopo.secret_credentials` via external KMS (`AWS KMS`, `GCP KMS`, `Azure Key Vault`, `HashiCorp Vault Transit`, `PKCS#11` per `FND-004`), immediately zeroizing unwrapped `DEK` buffers in RAM (`0` plaintext persisted).
2. **Gate 2 — Tamper-Evident Audit Chain Continuity (`NFR-007`):** Executes `VerifyAuditChain` across `audit_partition_seals` and active `audit_events` partitions (`SYSTEM` + all non-shredded orgs), failing closed on any `1`-bit JCS or hash-link discrepancy.
3. **Gate 3 — `128`-Bit Financial Ledger & Uncertain-Lease Conservation (`ADR-CAND-08`, `ADR-CAND-22`):** Verifies carry-propagating `(micros, pico_rem)` ledger conservation across `usage_settlements`, `budget_ledgers`, and `budget_lease_allocations` — and transitions any restored in-flight pre-crash leases whose provider settlement outcome is unknown into **`EXPIRED_UNCERTAIN_QUARANTINED`** (**never** prematurely releasing uncertain restored holds back into spendable pool!).
4. **Gate 4 — Hardened `ADR-CAND-27` Pre-Readiness Witness & `WitnessTipAnchor` Verification + Replay (`0` Break-Glass Override):**
   - Verifies all **`6` `ADR-CAND-27 §4.2` invariants**: independent `WitnessTipAnchor` presence (`ERR_MISSING_WITNESS_FRESHNESS_ANCHOR`), anti-rollback high-water mark `journal.head_seq >= max(db_witness_applied_seq, manifest.witness_seq_watermark, tip_anchor.min_required_seq)` (`ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR`), contiguous gap-free chain `1..head_seq` (`ERR_WITNESS_SEQUENCE_GAP`), cross-mirror/local-DB fork freedom (`ERR_WITNESS_FORK_DETECTED`), and co-signed `WITNESS_KEY_ROTATED` key lineage (`ERR_INVALID_WITNESS_SIGNATURE`).
   - Replays every un-applied tombstone entry `(db_witness_applied_seq + 1 .. journal.head_seq)` **idempotently** (including any entry left in `PREPARED_PENDING_WITNESS` or crashed between external witness `PUT` and DB commit), re-shredding DEKs/salts, revoking credentials, checkpointing/VACUUMing free pages, and advancing `db_witness_applied_seq` before `/readyz` opens.
5. **Gate 5 — Signed Observed `RPO`/`RTO` Drill Receipt:** Emits an Ed25519/JCS-signed `restore-drill-receipt.jcs.json` recording `observed_rpo_ms` (`drill_now - backup_recovery_point_ms`), `observed_rto_ms` (`drill_start -> /readyz 200`), active witness anchor mode (`DUAL_DOMAIN_WORM_AND_ANCHOR` vs `MODE_A_LOCAL_NON_BYZANTINE_WITNESS`), and `5/5` gate verdicts (`surfaced in Console Operations & Compliance Evidence Packs FEAT-072`, `BRULE-035`).

### 4.3 Explicit Standalone (`Mode A`), Air-Gap (`Mode D`) & Cold-Archive Limitations (`BRULE-035`, `COND-PO-02`)

Aligned `1:1` with [`ADR-CAND-27 §4.4`](./ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md):
- **Single-Disk Standalone (`Mode A`):** Local `--tombstone-witness-dir` + `--witness-anchor-path` prevent accidental restoration of an older `.tpop.enc` via `tanpopo backup restore`, **but cannot prevent full-VM hypervisor disk-snapshot rollback, OS root tampering, or single-disk hardware loss** unless paired with an off-host S3 Object-Lock bucket or `Mode F` Fleet Hub anchor (`explicitly flagged by tanpopo doctor as MODE_A_LOCAL_NON_BYZANTINE_WITNESS`).
- **Air-Gapped Enclaves (`Mode D`, `NFR-012`):** Requires ZERO internet/cloud traffic; however, defeating insider rollback within an air-gapped facility requires placing the witness on a **separate internal Compliance-mode `WORM` storage domain** (`distinct storage-admin RBAC`) and wrapping `KEK`s in an on-prem HSM (`PKCS#11`).
- **Exfiltrated Cold Backup Ciphertext (`COND-PO-02`):** Witness replay protects **Tanpopo runtime restoration (`100%`)**, whereas rendering **previously exfiltrated cold `.tpop.enc` / `.tpop-pg.enc` / WAL files** undecipherable offline requires destroying/rotating the KMS `KEK` (`Mode C`) or executing `tanpopo vault rotate-kek` + `RetireKEK` and purging pre-rotation backup archives (`tracked via pending_kek_rotation_obligation` and surfaced via semantic `TDS` warning `Banner` `WARN_STATIC_KEK_POST_SHRED_ROTATION_REQUIRED`).

### 4.4 Optional Pure-Go `FIPS 140-3` Build & Runtime Profile (`FEAT-097`)

1. **Build Target (`Makefile` & Release Matrix):**
   - Standard build: `CGO_ENABLED=0 go build ./cmd/tanpopo`.
   - Regulated FIPS build (`tanpopo-fips`): **`CGO_ENABLED=0 GOFIPS140=v1.0.0 go build -tags=tanpopo_fips ./cmd/tanpopo`** embedding default **`GODEBUG=fips140=on`** (`CMVP #5247` `[VENDOR_CLAIM]` / `[REGULATORY_ASSUMPTION]`), targeting `linux/{amd64,arm64}`, `darwin/{amd64,arm64}`, and `windows/amd64` (`NFR-017`).
2. **Cryptographic Suite Alignment:**
   - **Vault, Staging & Backup AEAD (`v2`):** Uses `aes.NewCipher(key)` + **`cipher.NewGCMWithRandomNonce(block)`** (`12`-byte module-generated SP 800-38D nonce + full canonical AAD). Envelope `v1` reader remains supported under `fips140=on` for seamless RC9 upgrade + `tanpopo vault rewrap` to `v2`.
   - **`FEAT-134` Recipient-Key Debug Capsules & Matter Custody (`ADR-CAND-24`):** Uses stdlib `RFC 9180` `crypto/hpke` (`DHKEM(P-256)` or `MLKEM768-P256`, `HKDF-SHA256`, `AES-256-GCM`; `X25519` disabled) under `GODEBUG=fips140=on`, and switches automatically to one-shot **`ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce`** (`tanpopo.capsule.fips-only.v1`) when `GODEBUG=fips140=only` is active.
   - **Epistemic Honesty (`BRULE-035`):** Console (`Operations -> Security & Crypto Posture`), `tanpopo version --json`, and `tanpopo doctor` report exact `crypto/fips140.Enabled()`, `GOFIPS140=v1.0.0`, and `[REGULATORY_ASSUMPTION]` host OS / KMS boundary responsibilities.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Unifies `SQLite` and `PostgreSQL 16` backup verification, `128`-bit ledger/uncertain-lease restoration safety, hardened anti-rollback tombstone replay, and `CGO_ENABLED=0` `GOFIPS140=v1.0.0` cryptographic posture without introducing CGo/OpenSSL debt.
- **Trade-Offs & Residual Risks:**
  - **Fail-Closed Restore Hold (`BRULE-055`):** Restoring a backup while `TombstoneWitnessPort` or `WitnessTipAnchorPort` is unreachable or truncated intentionally holds `/readyz` closed (`503`) rather than risking post-erasure resurrection.
  - **Strict `fips140=only` Pre-Flight Requirement:** Enabling `GODEBUG=fips140=only` requires all RC9 `v1` Vault rows to be rewrapped to `v2` (`NewGCMWithRandomNonce`) first (`verified by tanpopo doctor --check-fips-readiness`).

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur during post-gate verification:

1. **Post-Erasure or Stale-Witness PITR Resurrection (`BRULE-033`, `055`):** Restoring a pre-shred SQLite `.tpop.enc` or PostgreSQL `16` PITR backup — including under stale witness prefix rollback, missing freshness anchor, journal gap, fork, or post-witness-write crash — opens `/readyz == 200` with `>= 1` resurrected org/project DEK, subject salt, or revoked credential, or prematurely releases an un-reconciled restored budget lease.
2. **Silent Corrupted Backup Pass:** Injecting a `1`-bit flip into a wrapped `org_encryption_keys` ciphertext, an `audit_events` hash, or a `budget_ledgers` `(micros, pico_rem)` balance fails to return a non-zero exit code / failed drill receipt in `tanpopo backup verify-pg`.
3. **`GOFIPS140` Cross-OS Build or Runtime Regression (`NFR-017`):** Native CI runner verification (`Linux, macOS, Windows`) of `CGO_ENABLED=0 GOFIPS140=v1.0.0` fails to build or fails the Vault `v2` + TLS + `HPKE(P-256 / ML-KEM-768+P-256)` + `Ed25519` runtime suite.
